package collector

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/deranjer/vigara/internal/protocol"
)

func TestProcStat(t *testing.T) {
	data := fmt.Sprintf("1 (name) x) R 0 0 0 0 0 0 0 0 0 0 %d 10 0 0 0 0 0 0 20 0 5", hz)
	p, _, ok := parseStat(data, 1, 100, ticks{20, 10}, 2)
	if !ok || p.Name != "name) x" || p.CPU == nil || *p.CPU != 50 || p.RSS == 0 {
		t.Fatal(p)
	}
	if p, _, _ := parseStat(data, 1, 100, ticks{19, 10}, 2); p.CPU != nil {
		t.Fatal("reused PID")
	}
	if !containerPattern.MatchString("0::/system.slice/docker-" + strings.Repeat("a", 64) + ".scope") {
		t.Fatal("docker cgroup")
	}
}
func TestResourceLimits(t *testing.T) {
	t.Setenv("VIGARA_PROCESSES_ENABLED", "true")
	var r resourceSampler
	now := time.Now().UTC()
	for i := range 3 {
		s := protocol.TelemetrySnapshot{ObservedAt: now.Add(time.Duration(i) * 30 * time.Second), Metrics: []protocol.TelemetryMetric{{Name: "cpu_used_percent", Value: 100}}}
		r.collect(context.Background(), &s)
		if s.Processes == nil || s.Processes.Spike != (i == 0) || len(s.Processes.Rows) > 60 || len(s.Cores) > 256 {
			t.Fatal(s.Processes)
		}
		data, _ := json.Marshal(s.Processes)
		t.Logf("%d processes scanned, %d bytes in sample", len(r.processes.previous), len(data))
	}
}
func BenchmarkResourceCollection(b *testing.B) {
	var r resourceSampler
	now := time.Now()
	for i := 0; i < b.N; i++ {
		s := protocol.TelemetrySnapshot{ObservedAt: now.Add(time.Duration(i) * time.Minute)}
		r.collect(context.Background(), &s)
	}
}

func TestProcessOptOutAndLeaders(t *testing.T) {
	t.Setenv("VIGARA_PROCESSES_ENABLED", "false")
	var r resourceSampler
	s := protocol.TelemetrySnapshot{ObservedAt: time.Now()}
	r.collect(context.Background(), &s)
	if s.Processes != nil || len(s.Metrics) == 0 {
		t.Fatal("opt-out must only suppress processes")
	}
	if _, err := LiveProcesses(context.Background()); err == nil {
		t.Fatal("live list was not disabled")
	}
	var rows []protocol.Process
	for i := 1; i <= 100; i++ {
		cpu := float64(i)
		rows = append(rows, protocol.Process{PID: i, CPU: &cpu, RSS: uint64(101 - i)})
	}
	top := leaders(rows, 10)
	if len(top) != 20 || top[0].PID != 100 || top[10].PID != 1 {
		t.Fatal(top)
	}
}
