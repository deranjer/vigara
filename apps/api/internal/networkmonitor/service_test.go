package networkmonitor

import (
	"context"
	"testing"
)

func TestInterruptedPollRecordsFailedReachability(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	snapshot, reachable := collect(ctx, "192.168.1.1", 80)
	if reachable || len(snapshot.Errors) != 1 || len(snapshot.Metrics) != 1 {
		t.Fatalf("interrupted poll returned reachable=%v, snapshot=%+v", reachable, snapshot)
	}
	metric := snapshot.Metrics[0]
	if metric.Name != "network_check_success" || metric.Value != 0 || metric.Labels["check_type"] != "tcp" {
		t.Fatalf("interrupted poll returned unexpected metric: %+v", metric)
	}
}
