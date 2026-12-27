package stacks

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/deranjer/vigara/apps/api/internal/channel"
	"github.com/deranjer/vigara/apps/api/internal/containers"
	"github.com/deranjer/vigara/internal/protocol"
)

type ServiceStatus struct {
	State      string     `json:"state" enum:"host_offline,unknown,missing,stopped,starting,degraded,running"`
	Health     string     `json:"health" enum:"healthy,unhealthy,starting,unknown"`
	Reason     string     `json:"reason"`
	ObservedAt *time.Time `json:"observedAt,omitempty"`
}

type runtimeKey struct{ project, service string }
type hostObservation struct {
	observed time.Time
	reason   string
	services map[runtimeKey]ServiceStatus
}

func (o hostObservation) status(key runtimeKey, now time.Time) ServiceStatus {
	result := ServiceStatus{State: "unknown", Health: "unknown", Reason: o.reason}
	if !o.observed.IsZero() {
		result.ObservedAt = &o.observed
	}
	switch {
	case o.reason == "agent_offline":
		result.State = "host_offline"
	case o.reason != "":
	case o.observed.IsZero() || now.Sub(o.observed) >= 90*time.Second:
		result.Reason = "inventory_stale"
	default:
		if status, ok := o.services[key]; ok {
			status.ObservedAt = result.ObservedAt
			return status
		}
		result.State = "missing"
		result.Reason = "no_containers"
	}
	return result
}

func summarizeReplicas(items []protocol.DockerContainerInfo) ServiceStatus {
	s := ServiceStatus{State: "unknown", Health: "unknown", Reason: "ambiguous_state"}
	var ready, stopped, pending, failed, healthy, starting, unhealthy int
	for _, item := range items {
		switch item.Health {
		case "healthy":
			healthy++
		case "starting":
			starting++
		case "unhealthy":
			unhealthy++
		}
		switch item.State {
		case "stopped", "exited":
			stopped++
		case "dead":
			failed++
		case "starting", "restarting":
			pending++
		case "running":
			if item.Health == "starting" {
				pending++
			} else if item.Health != "unhealthy" {
				ready++
			}
		default:
			if item.State == "paused" || item.State == "created" {
				s.Reason = item.State
			}
		}
	}
	n := len(items)
	switch {
	case unhealthy > 0:
		s.Health = "unhealthy"
	case starting > 0:
		s.Health = "starting"
	case healthy == n:
		s.Health = "healthy"
	}
	switch {
	case stopped == n:
		s.State, s.Reason = "stopped", "all_exited"
	case ready == 0 && pending > 0 && pending+stopped+failed == n:
		s.State, s.Reason = "starting", "no_ready_replica"
	case unhealthy > 0:
		s.State, s.Reason = "degraded", "unhealthy"
	case ready > 0 && stopped+failed > 0:
		s.State, s.Reason = "degraded", "mixed_replicas"
	case ready == n:
		s.State, s.Reason = "running", "all_running"
	}
	return s
}

// Keep only normalized observations, never Docker labels, ports or names.
func observe(list protocol.DockerListResult, err error, now, last time.Time) hostObservation {
	o := hostObservation{observed: last}
	switch {
	case errors.Is(err, channel.ErrAgentOffline), errors.Is(err, channel.ErrAgentDisconnected):
		o.reason = "agent_offline"
	case err != nil:
		o.reason = "inventory_failed"
	case list.Truncated || list.Containers == nil || len(list.Containers) > protocol.MaxDockerContainers:
		o.reason = "inventory_incomplete"
	default:
		o.observed = now
		groups := map[runtimeKey][]protocol.DockerContainerInfo{}
		for _, item := range list.Containers {
			if item.OneOff || item.Project == "" || item.Service == "" {
				continue
			}
			k := runtimeKey{item.Project, item.Service}
			groups[k] = append(groups[k], item)
		}
		o.services = make(map[runtimeKey]ServiceStatus, len(groups))
		for key, items := range groups {
			o.services[key] = summarizeReplicas(items)
		}
	}
	return o
}

type hostCacheEntry struct {
	connected, refreshed time.Time
	value                hostObservation
	loading              chan struct{}
}
type inventoryCache struct {
	mu    sync.Mutex
	hosts map[string]*hostCacheEntry
	read  func(context.Context, string) (protocol.DockerListResult, error)
	now   func() time.Time
}

func (a *API) newInventoryCache() *inventoryCache {
	return &inventoryCache{hosts: map[string]*hostCacheEntry{}, now: time.Now, read: func(ctx context.Context, id string) (protocol.DockerListResult, error) {
		return containers.ReadInventory(ctx, a.Hub, id)
	}}
}

// A reconnect invalidates even fresh data. Offline and collection failures
// never promote the previous observation into a current state.
func (c *inventoryCache) get(ctx context.Context, id string, agent channel.AgentInfo) hostObservation {
	c.mu.Lock()
	entry := c.hosts[id]
	if agent.AgentID == "" {
		o := hostObservation{reason: "agent_offline"}
		if entry != nil {
			o.observed = entry.value.observed
			entry.refreshed = time.Time{}
		}
		c.mu.Unlock()
		return o
	}
	if entry == nil {
		if len(c.hosts) >= 256 {
			var oldest string
			for key, e := range c.hosts {
				if e.loading == nil && (oldest == "" || e.refreshed.Before(c.hosts[oldest].refreshed)) {
					oldest = key
				}
			}
			if oldest == "" {
				c.mu.Unlock()
				return hostObservation{reason: "inventory_busy"}
			}
			delete(c.hosts, oldest)
		}
		entry = &hostCacheEntry{}
		c.hosts[id] = entry
	}
	if wait := entry.loading; wait != nil {
		c.mu.Unlock()
		select {
		case <-wait:
			return c.get(ctx, id, agent)
		case <-ctx.Done():
			return hostObservation{reason: "inventory_failed"}
		}
	}
	if entry.connected.Equal(agent.ConnectedAt) && c.now().Sub(entry.refreshed) < 30*time.Second {
		value := entry.value
		c.mu.Unlock()
		return value
	}
	entry.loading = make(chan struct{})
	last := entry.value.observed
	c.mu.Unlock()

	// One disconnected HTTP consumer must not cancel a shared collection.
	list, err := c.read(context.WithoutCancel(ctx), id)
	now := c.now().UTC()
	value := observe(list, err, now, last)
	c.mu.Lock()
	entry.value, entry.refreshed, entry.connected = value, now, agent.ConnectedAt
	close(entry.loading)
	entry.loading = nil
	c.mu.Unlock()
	return value
}
