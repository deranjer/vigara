package telemetry

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/deranjer/vigara/internal/protocol"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Handler struct {
	pool  *pgxpool.Pool
	store Store
}

func NewHandler(pool *pgxpool.Pool, stores ...Store) *Handler {
	var store Store = postgresStore{pool: pool}
	if len(stores) > 0 && stores[0] != nil {
		store = stores[0]
	}
	return &Handler{pool: pool, store: store}
}

func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/agent/telemetry", h.ingest)
}

func (h *Handler) ingest(w http.ResponseWriter, r *http.Request) {
	var batch protocol.TelemetrySnapshotBatch
	if !decode(w, r, &batch) {
		return
	}
	if batch.ProtocolVersion != protocol.CurrentVersion || batch.AgentID == "" || len(batch.Snapshots) == 0 || len(batch.Snapshots) > 10 {
		http.Error(w, "invalid telemetry batch", http.StatusBadRequest)
		return
	}
	agentID, ok := h.authenticatedAgent(w, r)
	if !ok {
		return
	}
	reply := func(status int, message string) {
		h.recordDelivery(r.Context(), agentID, status)
		if status == http.StatusAccepted {
			w.WriteHeader(status)
		} else {
			http.Error(w, message, status)
		}
	}
	if batch.AgentID != agentID {
		reply(http.StatusForbidden, "credential does not belong to this agent")
		return
	}
	seen := make(map[string]bool, len(batch.Snapshots))
	now := time.Now().UTC()
	for _, snapshot := range batch.Snapshots {
		if err := validate(snapshot, agentID, now); err != nil {
			reply(http.StatusBadRequest, "invalid telemetry snapshot: "+err.Error())
			return
		}
		if seen[snapshot.ID] {
			reply(http.StatusBadRequest, "duplicate telemetry snapshot id")
			return
		}
		seen[snapshot.ID] = true
	}
	err := h.store.Ingest(r.Context(), agentID, batch.Snapshots, now)
	if errors.Is(err, ErrRateLimited) {
		w.Header().Set("Retry-After", "60")
		reply(http.StatusTooManyRequests, "telemetry ingestion rate exceeded")
		return
	}
	if errors.Is(err, ErrSeriesLimit) {
		reply(http.StatusUnprocessableEntity, "telemetry metric series limit exceeded")
		return
	}
	if errors.Is(err, pgx.ErrNoRows) {
		reply(http.StatusUnauthorized, "invalid or revoked agent credential")
		return
	}
	if err != nil {
		reply(http.StatusInternalServerError, "could not store telemetry")
		return
	}
	reply(http.StatusAccepted, "")
}

func (h *Handler) authenticatedAgent(w http.ResponseWriter, r *http.Request) (string, bool) {
	header := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(header, "Bearer ") || len(header) > 256 {
		http.Error(w, "agent credential required", http.StatusUnauthorized)
		return "", false
	}
	credential := strings.TrimPrefix(header, "Bearer ")
	sum := sha256.Sum256([]byte(credential))
	var id string
	err := h.pool.QueryRow(r.Context(), `SELECT id::text FROM agent_identities WHERE credential_hash=$1 AND revoked_at IS NULL`, sum[:]).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "invalid or revoked agent credential", http.StatusUnauthorized)
		return "", false
	}
	if err != nil {
		http.Error(w, "could not authenticate agent", http.StatusInternalServerError)
		return "", false
	}
	return id, true
}

func decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, protocol.MaxTelemetryRequestBytes)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		http.Error(w, "invalid JSON request", http.StatusBadRequest)
		return false
	}
	if d.Decode(new(any)) != io.EOF {
		http.Error(w, "request must contain one JSON value", http.StatusBadRequest)
		return false
	}
	return true
}

var metricUnits = map[string]string{
	"cpu_user_percent": "%", "cpu_system_percent": "%", "cpu_iowait_percent": "%", "cpu_steal_percent": "%",
	"cpu_load_1m": "1", "cpu_load_5m": "1", "cpu_load_15m": "1",
	"memory_anonymous_bytes": "By", "memory_cache_bytes": "By", "memory_buffers_bytes": "By", "memory_slab_bytes": "By", "memory_kernel_stack_bytes": "By",
	"memory_swap_used_bytes": "By", "memory_swap_total_bytes": "By", "memory_swap_in_bytes_per_second": "By/s", "memory_swap_out_bytes_per_second": "By/s",
	"memory_pressure_10s_percent": "%", "memory_oom_kills_total": "1",
	"cpu_used_percent":   "%",
	"memory_total_bytes": "By", "memory_available_bytes": "By",
	"memory_used_percent": "%", "uptime_seconds": "s",
	"filesystem_total_bytes": "By", "filesystem_free_bytes": "By",
	"disk_read_bytes_per_second": "By/s", "disk_write_bytes_per_second": "By/s",
	"network_receive_bytes_per_second": "By/s", "network_send_bytes_per_second": "By/s",
	"network_check_success": "1", "network_check_latency_milliseconds": "ms",
	"tplink_poll_success": "1", "tplink_wan_uptime_seconds": "s", "tplink_wired_clients": "1",
	"tplink_wifi_clients": "1", "tplink_guest_clients": "1", "tplink_mesh_connected_nodes": "1",
	"docker_memory_usage_bytes": "By", "docker_memory_limit_bytes": "By", "docker_memory_used_percent": "%",
	"docker_cpu_capacity_used_percent": "%", "docker_processes": "1",
	"docker_network_receive_bytes_per_second": "By/s", "docker_network_transmit_bytes_per_second": "By/s",
	"synology_system_status": "1", "synology_temperature_celsius": "Cel",
	"synology_disk_status": "1", "synology_disk_temperature_celsius": "Cel",
}

// MetricUnit returns the unit accepted for a telemetry measurement.
func MetricUnit(name string) (string, bool) {
	unit, ok := metricUnits[name]
	return unit, ok
}

var dockerIDPattern = regexp.MustCompile(`^[a-f0-9]{12,128}$`)

func validate(s protocol.TelemetrySnapshot, agentID string, now time.Time) error {
	if s.Synology != nil {
		return errors.New("Synology inventory is only available for server-polled monitors")
	}
	if s.ProtocolVersion != protocol.CurrentVersion || s.ID == "" || len(s.ID) > 128 || s.AgentID != agentID {
		return errors.New("invalid identity")
	}
	if s.ObservedAt.IsZero() || s.ObservedAt.After(now.Add(5*time.Minute)) {
		return errors.New("observation time must not be in the future")
	}
	if s.Host.OS == "" || len(s.Host.OS) > 64 || s.Host.Architecture == "" || len(s.Host.Architecture) > 64 || s.Host.AgentVersion == "" || len(s.Host.AgentVersion) > 64 || len(s.Host.OSVersion) > 256 || len(s.Host.CPUModel) > 256 || s.Host.LogicalCPUs < 0 {
		return errors.New("invalid host summary")
	}
	if len(s.Metrics) > maxMetricsPerSnapshot || len(s.Capabilities) > 128 || len(s.Errors) > 128 {
		return errors.New("snapshot exceeds item limits")
	}
	if err := s.Host.HardwareInventory.Validate(now); err != nil {
		return err
	}
	if len(s.Cores) > 256 {
		return errors.New("too many cores")
	}
	for _, v := range s.Cores {
		if v < 0 || v > 100 {
			return errors.New("invalid core usage")
		}
	}
	if sample := s.Processes; sample != nil {
		limit := 20
		if sample.Spike {
			limit = 60
		}
		if len(sample.Rows) > limit || !sample.ObservedAt.Equal(s.ObservedAt) {
			return errors.New("invalid process sample")
		}
		for _, p := range sample.Rows {
			if p.PID <= 0 || p.Started < 0 || len(p.Name) > 64 || len(p.User) > 64 || (p.Container != "" && (len(p.Container) != 12 || !dockerIDPattern.MatchString(p.Container))) || (p.CPU != nil && (*p.CPU < 0 || *p.CPU > 1000000)) {
				return errors.New("invalid process")
			}
		}
		if data, err := json.Marshal(sample); err != nil || len(data) > 32768 {
			return errors.New("oversized process sample")
		}
	}
	seenDocker := make(map[string]bool, len(s.DockerContainers))
	for _, c := range s.DockerContainers {
		if !dockerIDPattern.MatchString(c.ID) || seenDocker[c.ID] || len(c.Project) > 128 || len(c.Name) > 128 || len(c.Image) > 128 || len(c.State) > 32 {
			return errors.New("invalid Docker container inventory")
		}
		if c.State != "created" && c.State != "restarting" && c.State != "running" && c.State != "removing" && c.State != "paused" && c.State != "exited" && c.State != "dead" {
			return errors.New("invalid Docker container state")
		}
		seenDocker[c.ID] = true
	}
	seenCaps := map[string]bool{}
	for _, cap := range s.Capabilities {
		if cap == "" || len(cap) > 128 || seenCaps[cap] {
			return errors.New("invalid capability")
		}
		seenCaps[cap] = true
	}
	for _, item := range s.Errors {
		if item.Capability == "" || len(item.Capability) > 128 || item.Message == "" || len(item.Message) > 256 {
			return errors.New("invalid collection error")
		}
	}
	for _, metric := range s.Metrics {
		if strings.HasPrefix(metric.Name, "tplink_") {
			return errors.New("TP-Link metrics are only available for server-polled monitors")
		}
		unit, ok := MetricUnit(metric.Name)
		if !ok || metric.Unit != unit || math.IsNaN(metric.Value) || math.IsInf(metric.Value, 0) || metric.Value < 0 {
			return errors.New("invalid metric name, unit, or value")
		}
		if strings.HasSuffix(metric.Name, "percent") && metric.Value > 100 {
			return errors.New("percentage outside 0..100")
		}
		if strings.HasPrefix(metric.Name, "synology_") {
			if metric.Labels["nas_target"] == "" {
				return errors.New("Synology metric requires a NAS target label")
			}
			for key := range metric.Labels {
				if key != "nas_target" && key != "disk_index" {
					return errors.New("invalid Synology metric label")
				}
			}
			if strings.HasPrefix(metric.Name, "synology_disk_") {
				if metric.Labels["disk_index"] == "" {
					return errors.New("Synology disk metric requires a disk index")
				}
				if len(metric.Labels["disk_index"]) > 16 || !decimalMetricLabel(metric.Labels["disk_index"]) {
					return errors.New("invalid Synology disk index")
				}
			} else if _, ok := metric.Labels["disk_index"]; ok {
				return errors.New("unexpected Synology disk index")
			}
			if (metric.Name == "synology_system_status" && (metric.Value < 1 || metric.Value > 2 || math.Trunc(metric.Value) != metric.Value)) || (metric.Name == "synology_disk_status" && (metric.Value < 1 || metric.Value > 5 || math.Trunc(metric.Value) != metric.Value)) {
				return errors.New("invalid Synology status value")
			}
			if strings.Contains(metric.Name, "temperature") && metric.Value > 150 {
				return errors.New("invalid Synology temperature")
			}
		}
		if len(metric.Labels) > 8 {
			return errors.New("too many metric labels")
		}
		for key, value := range metric.Labels {
			if key == "" || len(key) > 64 || len(value) > 256 {
				return errors.New("invalid metric label")
			}
		}
	}
	return nil
}

func decimalMetricLabel(value string) bool {
	return value != "" && strings.Trim(value, "0123456789") == ""
}
