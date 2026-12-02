package inventoryview

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/deranjer/vigara/apps/api/internal/auth"
	"github.com/deranjer/vigara/apps/api/internal/db"
	"github.com/deranjer/vigara/apps/api/internal/networkmonitor"
)

func TestTPLinkPasswordStoredEncryptedAndBoundToEndpoint(t *testing.T) {
	pool := inventoryTestPool(t)
	ctx := context.Background()
	authService := auth.NewService(pool, db.New(pool))
	session, err := authService.CreateFirstUser(ctx, "tplink-admin", "TP-Link Admin", "correct horse battery", "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	key := bytes.Repeat([]byte{1}, 32)
	setup := func(key []byte) *http.ServeMux {
		t.Helper()
		monitors := networkmonitor.New(pool, authService)
		mux := http.NewServeMux()
		monitors.Register(mux)
		if err := monitors.RegisterTPLink(mux, base64.StdEncoding.EncodeToString(key)); err != nil {
			t.Fatal(err)
		}
		return mux
	}
	mux := setup(key)
	const password = "router fixture password"
	request := func(handler http.Handler, method, path, body string, signedIn bool, origin string, want int) []byte {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if signedIn {
			r.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: session.Token})
		}
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want || strings.Contains(w.Body.String(), password) {
			t.Fatalf("%s %s: got status %d, want %d, exposed password: %v", method, path, w.Code, want, strings.Contains(w.Body.String(), password))
		}
		return w.Body.Bytes()
	}
	const route = "/api/inventory/network"
	const router = `{"name":"Fixture router","address":"192.168.50.1","port":80}`
	var created struct{ ID string }
	if err := json.Unmarshal(request(mux, "POST", route, router, true, "", 201), &created); err != nil || created.ID == "" {
		t.Fatalf("create network monitor: %v", err)
	}
	device := route + "/" + created.ID
	credentials := device + "/tplink-credentials"
	test := device + "/tplink-test"
	checkStatus := func(handler http.Handler, configured, saved bool) {
		t.Helper()
		var result struct {
			Configured *bool
			Saved      bool
		}
		if err := json.Unmarshal(request(handler, "GET", credentials, "", true, "", 200), &result); err != nil ||
			result.Configured == nil || *result.Configured != configured || result.Saved != saved {
			t.Fatalf("credential status: %+v, %v", result, err)
		}
	}
	disabled := setup(nil)
	request(disabled, "GET", credentials, "", false, "", 401)
	checkStatus(disabled, false, false)
	checkStatus(mux, true, false)
	input := `{"password":"` + password + `"}`
	request(disabled, "PUT", credentials, input, true, "", 405)
	request(mux, "POST", test, "", true, "", 409)
	request(mux, "PUT", credentials, input, false, "", 401)
	request(mux, "PUT", credentials, input, true, "https://unrelated.example", 403)
	request(mux, "PUT", credentials, input, true, "", 204)

	var sealed []byte
	if err := pool.QueryRow(ctx, `SELECT tplink_credential FROM network_monitors WHERE device_id=$1`, created.ID).Scan(&sealed); err != nil ||
		len(sealed) <= len(password) || bytes.Contains(sealed, []byte(password)) {
		t.Fatal("router password was not stored as ciphertext")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	sealer, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		t.Fatal(err)
	}
	opened, err := sealer.Open(nil, nil, sealed, []byte("vigara/tplink/"+created.ID+"/192.168.50.1:80"))
	if err != nil || !bytes.Equal(opened, []byte(password)) {
		t.Fatal("saved router password did not decrypt with its expected endpoint")
	}
	if _, err = sealer.Open(nil, nil, sealed, []byte("vigara/tplink/"+created.ID+"/192.168.50.1:443")); err == nil {
		t.Fatal("credential decrypted for a different port")
	}
	checkStatus(setup(key), true, true)
	checkStatus(disabled, false, true)
	var due bool
	if err := pool.QueryRow(ctx, `SELECT tplink_due_at <= now() FROM network_monitors WHERE device_id=$1`, created.ID).Scan(&due); err != nil || !due {
		t.Fatalf("saving the password did not schedule the initial poll: %v, %v", due, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE network_monitors SET tplink_snapshot='{"router":{"wiredClients":3}}',tplink_snapshot_at=now() WHERE device_id=$1`, created.ID); err != nil {
		t.Fatal(err)
	}
	request(setup(bytes.Repeat([]byte{2}, 32)), "POST", test, "", true, "", 422)
	var report struct {
		Snapshot    json.RawMessage
		AttemptedAt *time.Time
		NextAt      *time.Time
		Issue       string
	}
	if err := json.Unmarshal(request(mux, "GET", device+"/tplink-telemetry", "", true, "", 200), &report); err != nil ||
		!bytes.Contains(report.Snapshot, []byte("wiredClients")) || report.AttemptedAt == nil || report.NextAt != nil || report.Issue == "" {
		t.Fatalf("failed authenticated poll should preserve the last snapshot and pause the schedule: %+v, %v", report, err)
	}
	var latestCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM agent_telemetry_latest WHERE agent_id=$1`, created.ID).Scan(&latestCount); err != nil || latestCount != 0 {
		t.Fatalf("TP-Link polling replaced the dedicated TCP latest snapshot: %d, %v", latestCount, err)
	}
	var metric string
	if err := pool.QueryRow(ctx, `SELECT metric_name FROM telemetry_metric_series WHERE agent_id=$1`, created.ID).Scan(&metric); err != nil || metric != "tplink_poll_success" {
		t.Fatalf("TP-Link polling did not record a history series: %q, %v", metric, err)
	}
	request(mux, "PUT", device, strings.Replace(router, "Fixture router", "Renamed router", 1), true, "", 200)
	checkStatus(mux, true, true)
	request(mux, "PUT", device, strings.Replace(router, ":80", ":443", 1), true, "", 200)
	checkStatus(mux, true, false)
	request(mux, "PUT", credentials, input, true, "", 204)
	request(mux, "DELETE", credentials, "", true, "", 204)
	checkStatus(mux, true, false)
}
