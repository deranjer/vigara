package inventoryview

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/deranjer/vigara/apps/api/internal/alerts"
	"github.com/deranjer/vigara/apps/api/internal/auth"
	"github.com/deranjer/vigara/apps/api/internal/db"
	"github.com/deranjer/vigara/apps/api/internal/networkmonitor"
	"github.com/deranjer/vigara/apps/api/internal/telemetry"
	"github.com/deranjer/vigara/internal/protocol"
)

func TestNetworkMonitorInventoryHistoryAndAlert(t *testing.T) {
	pool := inventoryTestPool(t, "000010_alert_inbox.up.sql")
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `UPDATE alert_rules SET enabled=false`); err != nil {
		t.Fatal(err)
	}
	authService := auth.NewService(pool, db.New(pool))
	session, err := authService.CreateFirstUser(ctx, "network-admin", "Network Admin", "correct horse battery", "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	NewHandler(pool, authService).Register(mux)
	networkmonitor.New(pool, authService).Register(mux)
	alerts.NewHandler(pool, authService).Register(mux)
	request := func(method, path, body string, signedIn bool, want int) []byte {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if signedIn {
			r.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: session.Token})
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s returned %d, want %d: %s", method, path, w.Code, want, w.Body.String())
		}
		return w.Body.Bytes()
	}
	const endpoint = "/api/inventory/network"
	const router = `{"name":"Archer BE550","address":"192.168.1.1","port":80}`
	request(http.MethodPost, endpoint, router, false, http.StatusUnauthorized)
	request(http.MethodPost, endpoint, strings.Replace(router, "192.168.1.1", "127.0.0.1", 1), true, http.StatusBadRequest)
	request(http.MethodPost, endpoint, strings.Replace(router, "192.168.1.1", "router.lan", 1), true, http.StatusBadRequest)
	var created struct{ ID string }
	if err := json.Unmarshal(request(http.MethodPost, endpoint, router, true, http.StatusCreated), &created); err != nil || created.ID == "" {
		t.Fatalf("monitor creation did not return an ID: %v", err)
	}
	request(http.MethodPost, endpoint, router, true, http.StatusConflict)
	inventoryDevice := func() Device {
		t.Helper()
		var page DevicePage
		if err := json.Unmarshal(request(http.MethodGet, "/api/inventory/devices", "", true, http.StatusOK), &page); err != nil || len(page.Devices) != 1 {
			t.Fatalf("decode inventory: %v, %d rows", err, len(page.Devices))
		}
		return page.Devices[0]
	}
	if device := inventoryDevice(); device.Source != "network-tcp" || device.AgentID != nil || device.Target != "192.168.1.1" || device.Port == nil || *device.Port != 80 || device.Status != "stale" {
		t.Fatalf("unexpected pending network monitor: %+v", device)
	}

	request(http.MethodPost, "/api/alerts/rules", `{"name":"Router port unreachable","kind":"threshold","config":{"deviceId":"`+created.ID+
		`","metric":"network_check_success","operator":"lt","threshold":1,"exactLabels":true,"labels":{"check_name":"management-port","check_type":"tcp"}}}`,
		true, http.StatusOK)
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	snapshot := protocol.TelemetrySnapshot{
		ID: "failed-tcp-poll", ObservedAt: time.Now().UTC().Add(-time.Minute),
		Errors: []protocol.CollectionError{{Capability: "network_checks", Message: "TCP connection failed."}},
		Metrics: []protocol.TelemetryMetric{{Name: "network_check_success", Unit: "1", Value: 0,
			Labels: map[string]string{"check_name": "management-port", "check_type": "tcp"}}},
	}
	if err = telemetry.RecordServerPoll(ctx, tx, created.ID, snapshot, false); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if device := inventoryDevice(); device.Status != "failed" || device.TelemetryObservedAt == nil || device.LastSeenAt != nil {
		t.Fatalf("unexpected failed network monitor: %+v", device)
	}
	var history History
	historyPath := "/api/inventory/devices/" + created.ID + "/history?range=6h&metrics=network_check_success"
	if err = json.Unmarshal(request(http.MethodGet, historyPath, "", true, http.StatusOK), &history); err != nil ||
		len(history.Series) != 1 || len(history.Series[0].Points) != 1 || history.Series[0].Points[0].Value == nil || *history.Series[0].Points[0].Value != 0 {
		t.Fatalf("failed poll missing from history: %+v, %v", history, err)
	}
	if err = alerts.Evaluate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	var firing int
	if err = pool.QueryRow(ctx, `SELECT count(*) FROM alert_incidents WHERE status='firing'`).Scan(&firing); err != nil || firing != 1 {
		t.Fatalf("network failure did not fire the alert: %d, %v", firing, err)
	}

	request(http.MethodPut, endpoint+"/"+created.ID, strings.Replace(router, ":80", ":443", 1), true, http.StatusOK)
	if device := inventoryDevice(); device.TelemetryObservedAt != nil || device.Port == nil || *device.Port != 443 {
		t.Fatalf("monitor still shows the prior endpoint or its latest poll: %+v", device)
	}

	rollback, err := os.ReadFile(filepath.Join("..", "..", "migrations", "000019_network_monitoring.down.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, string(rollback)); err != nil {
		t.Fatal(err)
	}
	var remains bool
	if err = pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM devices WHERE id=$1)
		OR EXISTS(SELECT 1 FROM active_device_telemetry_sources WHERE id=$1)
		OR EXISTS(SELECT 1 FROM agent_telemetry WHERE agent_id=$1)`, created.ID).Scan(&remains); err != nil || remains {
		t.Fatalf("migration rollback left the network device, source, or history: %v, %v", remains, err)
	}
}
