package containers

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/deranjer/vigara/apps/api/internal/auth"
	"github.com/deranjer/vigara/apps/api/internal/telemetry"
	"github.com/deranjer/vigara/internal/protocol"
)

func TestResourceHistory(t *testing.T) {
	pool := logValueTestPool(t)
	a := api{Config: Config{Pool: pool}}
	ctx := context.Background()
	store := telemetry.NewPostgresStore(pool)
	now := time.Now().UTC().Truncate(time.Second)
	var snapshots []protocol.TelemetrySnapshot
	for i, id := range []string{"a", "b", "c"} {
		at := now.Add(time.Duration(i-2) * time.Minute)
		s := protocol.TelemetrySnapshot{ID: id, AgentID: agentDocker, ObservedAt: at, Host: protocol.HostSummary{LogicalCPUs: 8}, Cores: []int{20, 30},
			Processes: &protocol.ProcessSample{ObservedAt: at, Spike: i == 1, Rows: []protocol.Process{{PID: i + 1, Name: "worker"}}},
			Metrics:   []protocol.TelemetryMetric{{Name: "cpu_used_percent", Value: []float64{30, 90, 55}[i]}}}
		for j, c := range []string{"aaaaaaaaaaaa", "bbbbbbbbbbbb"} {
			s.DockerContainers = append(s.DockerContainers, protocol.DockerContainer{ID: c, Name: c, Project: "api"})
			v := float64(5)
			if i == j {
				v = 25
			}
			for _, name := range []string{"docker_cpu_capacity_used_percent", "docker_memory_usage_bytes"} {
				s.Metrics = append(s.Metrics, protocol.TelemetryMetric{Name: name, Value: v, Labels: map[string]string{"container_id": c}})
			}
		}
		snapshots = append(snapshots, s)
	}
	if err := store.Ingest(ctx, agentDocker, snapshots, now); err != nil {
		t.Fatal(err)
	}
	u, err := a.readUsage(ctx, agentDocker, now.Add(-time.Hour), now.Add(time.Second), true, false)
	if err != nil {
		t.Fatal(err)
	}
	if u.Samples != 3 || len(u.Consumers) != 1 || len(u.AtPeak) != 1 || *u.AtPeak[0].CPU != 30 || u.Consumers[0].CPU.Peak != 30 || u.Processes == nil || u.Processes.Rows[0].PID != 2 || u.Cores != 8 || len(u.Spikes) != 1 {
		t.Fatalf("%+v", u)
	}
	u, err = a.readUsage(ctx, agentDocker, time.Time{}, time.Time{}, false, false)
	if err != nil || u.Samples != 1 || len(u.Consumers) != 2 || u.DockerCPU.Last != 10 {
		t.Fatalf("%+v %v", u, err)
	}
	var n int
	if err = pool.QueryRow(ctx, `SELECT count(*) FROM agent_telemetry WHERE payload ? 'processes'`).Scan(&n); err != nil || n != 0 {
		t.Fatal("leaked processes", err)
	}
	if _, err = pool.Exec(ctx, `INSERT INTO telemetry_metric_rollups(agent_id,metric_name,labels,bucket_start,sample_count,sum_value,min_value,max_value) VALUES($1,'docker_memory_usage_bytes','{"container_id":"aaaaaaaaaaaa"}',now()-interval '1 day',1,42,42,42)`, agentDocker); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	a.weekly(w, ctx, agentDocker)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "42") {
		t.Fatal(w.Body.String())
	}
	if err = store.Retain(ctx, telemetry.RetentionConfig{RawAge: 25 * time.Hour, RollupAge: 90 * 24 * time.Hour}, now.Add(8*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err = pool.QueryRow(ctx, "SELECT count(*) FROM process_samples").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if err = store.Retain(ctx, telemetry.RetentionConfig{RawAge: 25 * time.Hour, RollupAge: 90 * 24 * time.Hour}, now.Add(31*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err = pool.QueryRow(ctx, "SELECT count(*) FROM process_samples").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestProcessAccess(t *testing.T) {
	f := newFixture(t)
	agent := f.connectAgent(agentDocker)
	agent.serve(func(call protocol.ChannelFrame) protocol.ChannelFrame {
		if call.Method != protocol.MethodProcesses {
			t.Errorf("unexpected method %s", call.Method)
		}
		return protocol.ChannelFrame{Result: json.RawMessage(`{"rows":[{"pid":4,"cpu":10,"rss":12},{"pid":8,"cpu":25,"rss":1}]}`)}
	})
	path := "/api/containers/" + agentDocker
	for _, suffix := range []string{"/processes", "/usage"} {
		resp := f.get(path+suffix, auth.RoleRestricted)
		resp.Body.Close()
		if resp.StatusCode != 403 {
			t.Fatalf("restricted %s = %d", suffix, resp.StatusCode)
		}
	}
	resp := f.get(path+"/processes?top=50", auth.RoleViewer)
	defer resp.Body.Close()
	var sample protocol.ProcessSample
	if err := json.NewDecoder(resp.Body).Decode(&sample); err != nil || len(sample.Rows) != 2 || sample.Rows[0].PID != 8 {
		t.Fatalf("processes %d %+v %v", resp.StatusCode, sample, err)
	}
	if resp := f.get(path+"/usage?since=2026-01-01T00:00:00Z&until=2026-01-03T00:00:00Z", auth.RoleViewer); resp.StatusCode != 400 {
		t.Fatal("unbounded interval")
	}
}
