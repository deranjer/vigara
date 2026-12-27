package stacks

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/deranjer/vigara/apps/api/internal/channel"
	"github.com/deranjer/vigara/internal/protocol"
)

func TestServiceStates(t *testing.T) {
	type row = protocol.DockerContainerInfo
	running := row{State: "running", Health: "healthy"}
	stopped := row{State: "exited"}
	pending := row{State: "running", Health: "starting"}
	key := runtimeKey{"demo", "app"}
	now := time.Now()
	for _, tc := range []struct {
		items         []row
		state, health string
	}{
		{[]row{}, "missing", "unknown"},
		{[]row{{OneOff: true, State: "running"}}, "missing", "unknown"},
		{[]row{{State: "running"}}, "running", "unknown"},
		{[]row{running, running}, "running", "healthy"},
		{[]row{running, {State: "running"}}, "running", "unknown"},
		{[]row{stopped, {State: "stopped"}}, "stopped", "unknown"},
		{[]row{pending}, "starting", "starting"},
		{[]row{{State: "restarting"}}, "starting", "unknown"},
		{[]row{running, stopped}, "degraded", "unknown"},
		{[]row{{State: "running", Health: "unhealthy"}}, "degraded", "unhealthy"},
		{[]row{{State: "paused"}}, "unknown", "unknown"},
		{[]row{{State: "created"}}, "unknown", "unknown"},
		{[]row{running, pending}, "unknown", "starting"},
	} {
		for i := range tc.items {
			tc.items[i].Project = key.project
			tc.items[i].Service = key.service
		}
		list := protocol.DockerListResult{Containers: append(tc.items, row{Project: "other", Service: "app", State: "exited"}, row{Project: "demo", Service: "db", State: "running"})}
		o := observe(list, nil, now, time.Time{})
		if s := o.status(key, now); s.State != tc.state || s.Health != tc.health || s.Reason == "" {
			t.Errorf("%v: %+v", tc.items, s)
		}
		if s := o.status(key, now.Add(90*time.Second)); s.State != "unknown" || !s.ObservedAt.Equal(now) {
			t.Fatal(s)
		}
		list.Truncated = true
		if s := observe(list, nil, now, time.Time{}).status(key, now); s.State != "unknown" || s.ObservedAt != nil {
			t.Fatal(s)
		}
	}
}

func TestShareInventoryAndRecover(t *testing.T) {
	now := time.Now()
	c := (&API{}).newInventoryCache()
	c.now = func() time.Time { return now }
	var calls atomic.Int32
	var fail bool
	c.read = func(ctx context.Context, id string) (protocol.DockerListResult, error) {
		calls.Add(1)
		if fail {
			return protocol.DockerListResult{}, errors.New("private agent error")
		}
		return protocol.DockerListResult{Containers: []protocol.DockerContainerInfo{{Project: "demo", Service: "app", State: "running", ID: id}}}, nil
	}
	online := channel.AgentInfo{AgentID: "host", ConnectedAt: now}
	get := func(agent channel.AgentInfo) ServiceStatus {
		return c.get(t.Context(), "host", agent).status(runtimeKey{"demo", "app"}, now)
	}
	var wg sync.WaitGroup
	for range 100 {
		wg.Go(func() {
			if get(online).State != "running" {
				t.Error("expected running")
			}
		})
	}
	wg.Wait()
	first := now
	now = now.Add(29 * time.Second)
	if s := get(online); calls.Load() != 1 || !s.ObservedAt.Equal(first) {
		t.Fatal(calls.Load(), s)
	}
	fail = true
	now = now.Add(time.Second)
	if s := get(online); s.State != "unknown" || s.Reason != "inventory_failed" || calls.Load() != 2 || !s.ObservedAt.Equal(first) {
		t.Fatal(s)
	}
	if s := get(channel.AgentInfo{}); s.State != "host_offline" || !s.ObservedAt.Equal(first) {
		t.Fatal(s)
	}
	fail = false
	online.ConnectedAt = now
	if s := get(online); s.State != "running" || calls.Load() != 3 {
		t.Fatal(s)
	}
}
