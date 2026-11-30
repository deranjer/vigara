package inventoryview

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/deranjer/vigara/apps/api/internal/auth"
	"github.com/deranjer/vigara/apps/api/internal/db"
	"github.com/deranjer/vigara/apps/api/internal/snmpmonitor"
	"github.com/deranjer/vigara/apps/api/internal/telemetry"
	"github.com/deranjer/vigara/internal/protocol"
)

func TestSynologyMonitorInventoryAndHistory(t *testing.T) {
	const community = "fixture-private-community"
	exposesCredential := func(body string) bool {
		for _, value := range []string{community, "fixture-v3-user", "fixture-v3-auth", "fixture-v3-privacy"} {
			if strings.Contains(body, value) {
				return true
			}
		}
		return false
	}
	pool := inventoryTestPool(t)
	ctx := context.Background()
	authService := auth.NewService(pool, db.New(pool))
	session, err := authService.CreateFirstUser(ctx, "nas-admin", "NAS Admin", "correct horse battery", "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	monitors, err := snmpmonitor.New(pool, authService, base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	NewHandler(pool, authService).Register(mux)
	monitors.Register(mux)
	request := func(method, path, body, origin string, signedIn bool, want int) []byte {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if signedIn {
			r.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: session.Token})
		}
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != want || exposesCredential(w.Body.String()) {
			t.Fatalf("%s %s returned %d, want %d. Response leaked community: %v", method, path, w.Code, want, strings.Contains(w.Body.String(), community))
		}
		return w.Body.Bytes()
	}
	const endpoint = "/api/inventory/synology"
	body := `{"name":"Lab NAS","address":"192.168.1.23","community":"` + community + `"}`
	request(http.MethodPost, endpoint, body, "", false, http.StatusUnauthorized)
	request(http.MethodPost, endpoint, body, "https://other.example", true, http.StatusForbidden)
	request(http.MethodPost, endpoint, strings.Replace(body, "192.168.1.23", "127.0.0.1", 1), "", true, http.StatusBadRequest)
	var created struct{ ID string }
	if err := json.Unmarshal(request(http.MethodPost, endpoint, body, "", true, http.StatusCreated), &created); err != nil || created.ID == "" {
		t.Fatalf("monitor creation did not return an ID: %v", err)
	}
	request(http.MethodPost, endpoint, body, "", true, http.StatusConflict)
	request(http.MethodPut, endpoint+"/"+created.ID, `{"name":"Renamed NAS","address":"192.168.1.23"}`, "", true, http.StatusOK)
	request(http.MethodPut, endpoint+"/"+created.ID, `{"name":"Renamed NAS","address":"192.168.1.24"}`, "", true, http.StatusBadRequest)

	var sealed []byte
	if err := pool.QueryRow(ctx, `SELECT credentials FROM synology_monitors WHERE device_id=$1`, created.ID).Scan(&sealed); err != nil || len(sealed) <= len(community) || strings.Contains(string(sealed), community) {
		t.Fatal("the monitor community was not stored as ciphertext")
	}
	var identities int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM agent_identities WHERE device_id=$1`, created.ID).Scan(&identities); err != nil || identities != 0 {
		t.Fatalf("monitor got an agent identity: %d, %v", identities, err)
	}

	inventoryDevice := func() Device {
		t.Helper()
		var page DevicePage
		if err := json.Unmarshal(request(http.MethodGet, "/api/inventory/devices", "", "", true, http.StatusOK), &page); err != nil || len(page.Devices) != 1 {
			t.Fatalf("decode inventory: %v, %d rows", err, len(page.Devices))
		}
		return page.Devices[0]
	}
	recordSuccess := func(snapshot protocol.TelemetrySnapshot) {
		t.Helper()
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		if err := telemetry.RecordServerPoll(ctx, tx, created.ID, snapshot, true); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if device := inventoryDevice(); device.AgentID != nil || device.SNMPVersion != "2c" || device.Source != "synology-snmp" || device.Name != "Renamed NAS" || device.Target != "192.168.1.23" || device.Status != "stale" {
		t.Fatalf("unexpected pending monitor: %+v", device)
	}
	observed := time.Now().UTC().Add(-2 * time.Minute)
	recordSuccess(protocol.TelemetrySnapshot{
		ID: "good-poll", ObservedAt: observed,
		Synology: &protocol.SynologyInventory{Model: "fixture-model", Disks: []protocol.SynologyDisk{{Index: "0", Type: "SATA"}}},
		Metrics: []protocol.TelemetryMetric{
			{Name: "synology_temperature_celsius", Value: 42, Unit: "Cel", Labels: map[string]string{"nas_target": "192.168.1.23"}},
			{Name: "cpu_used_percent", Value: 0, Unit: "%"},
			{Name: "memory_used_percent", Value: 25, Unit: "%"},
		},
	})
	healthy := inventoryDevice()
	if healthy.Status != "healthy" || healthy.LastSeenAt == nil || !strings.Contains(string(healthy.Latest), "fixture-model") {
		t.Fatalf("successful poll did not make the NAS healthy: %+v", healthy)
	}
	// Start the real worker with a changed key. It must persist a safe error,
	// advance the schedule, and keep the last successful check-in.
	changedKey := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	worker, err := snmpmonitor.New(pool, authService, changedKey)
	if err != nil {
		t.Fatal(err)
	}
	workerCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go worker.Run(workerCtx, slog.Default())
	deadline := time.Now().Add(3 * time.Second)
	failed := inventoryDevice()
	for failed.Status != "failed" && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
		failed = inventoryDevice()
	}
	cancel()
	var next time.Time
	if err := pool.QueryRow(ctx, "SELECT next_poll_at FROM synology_monitors WHERE device_id=$1", created.ID).Scan(&next); err != nil || !next.After(time.Now()) {
		t.Fatalf("worker did not advance the poll schedule: %v, %v", next, err)
	}
	if failed.Status != "failed" || failed.LastSeenAt == nil || !failed.LastSeenAt.Equal(*healthy.LastSeenAt) {
		t.Fatalf("failed poll changed last success or did not set failed status: %+v", failed)
	}
	for _, expected := range []struct {
		name, unit string
		value      float64
	}{
		{"synology_temperature_celsius", "Cel", 42},
		{"cpu_used_percent", "%", 0},
		{"memory_used_percent", "%", 25},
	} {
		var history History
		query := "/api/inventory/devices/" + created.ID + "/history?range=1h&metrics=" + expected.name
		if err := json.Unmarshal(request(http.MethodGet, query, "", "", true, http.StatusOK), &history); err != nil || len(history.Series) != 1 {
			t.Fatalf("%s missing from NAS history: %+v, %v", expected.name, history, err)
		}
		series := history.Series[0]
		points := series.Points
		if series.Unit != expected.unit || len(points) != 1 || points[0].Value == nil || *points[0].Value != expected.value {
			t.Fatalf("unexpected NAS history for %s: %+v", expected.name, series)
		}
	}

	monitorPath := endpoint + "/" + created.ID
	request(http.MethodPut, monitorPath, `{"name":"Renamed NAS","address":"192.168.1.23","version":"3"}`, "", true, http.StatusBadRequest)
	request(http.MethodPut, monitorPath, `{"name":"Renamed NAS","address":"192.168.1.23","version":"3","v3":{"username":"fixture-v3-user","authProtocol":"sha256","authPassword":"fixture-v3-auth","privacyPassword":"fixture-v3-privacy"}}`, "", true, http.StatusOK)
	if got := inventoryDevice().SNMPVersion; got != "3" {
		t.Fatalf("wrong SNMP version %q", got)
	}
	request(http.MethodPut, monitorPath, `{"name":"Retained NAS","address":"192.168.1.23","version":"3"}`, "", true, http.StatusOK)
	request(http.MethodPost, monitorPath+"/browse", `{"root":"1.3.6.1","after":"1.3.7.0"}`, "", true, http.StatusBadRequest)
	request(http.MethodPost, monitorPath+"/browse", `{}`, "", false, http.StatusUnauthorized)

	if _, err := pool.Exec(ctx, `DELETE FROM devices WHERE id=$1`, created.ID); err != nil {
		t.Fatal(err)
	}
	var remaining bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM telemetry_sources WHERE id=$1) OR EXISTS(SELECT 1 FROM agent_telemetry WHERE agent_id=$1)`, created.ID).Scan(&remaining); err != nil || remaining {
		t.Fatalf("device deletion left telemetry: %v, %v", remaining, err)
	}
}
