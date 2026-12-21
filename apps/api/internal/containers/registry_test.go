package containers

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/deranjer/vigara/internal/protocol"
)

func TestRegistryCredentialRequiresAdministratorAndHTTPSOrigin(t *testing.T) {
	f := newFixture(t)
	endpoint := f.server.URL + "/api/docker/" + agentManage + "/registry/credential"
	request := func(role, origin string) *http.Response {
		req, err := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(`{"action":"save","image":"ghcr.io/owner/image:1","username":"fixture-user","token":"synthetic-secret"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", origin)
		req.AddCookie(&http.Cookie{Name: "role", Value: role})
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { resp.Body.Close() })
		return resp
	}
	secureOrigin := "https" + strings.TrimPrefix(f.server.URL, "http")
	for _, role := range []string{"operator", "viewer", "restricted"} {
		if resp := request(role, secureOrigin); resp.StatusCode != http.StatusForbidden {
			t.Fatalf("role %s was not denied: %d", role, resp.StatusCode)
		}
	}
	if resp := request("admin", f.server.URL); resp.StatusCode != http.StatusForbidden {
		t.Fatal("insecure origin was not denied")
	}
	agent := f.connectAgent(agentManage)
	agent.serve(func(call protocol.ChannelFrame) protocol.ChannelFrame {
		if call.Method != protocol.MethodDockerRegistryCredential {
			t.Error("unexpected agent operation")
		}
		var p protocol.RegistryCredentialRequest
		if json.Unmarshal(call.Params, &p) != nil || p.Token != "synthetic-secret" || p.Action != "save" {
			t.Error("invalid device operation")
		}
		return protocol.ChannelFrame{Result: json.RawMessage(`{"state":"saved"}`)}
	})
	resp := request("admin", secureOrigin)
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || strings.Contains(string(body), "synthetic-secret") || !strings.Contains(string(body), "saved") {
		t.Fatal("expected write-only result")
	}
	f.audit.mu.Lock()
	defer f.audit.mu.Unlock()
	events, _ := json.Marshal(f.audit.events)
	if strings.Contains(string(events), "synthetic-secret") || strings.Contains(string(events), "fixture-user") || !strings.Contains(string(events), "registry.save") {
		t.Fatal("unexpected audit contents")
	}
}

func TestRegistryInventoryIsAdminOnlyAndMetadataOnly(t *testing.T) {
	f := newFixture(t)
	endpoint := f.server.URL + "/api/docker/" + agentManage + "/registry/credential"
	request := func(role, payload string) *http.Response {
		req, err := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "https"+strings.TrimPrefix(f.server.URL, "http"))
		req.AddCookie(&http.Cookie{Name: "role", Value: role})
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { resp.Body.Close() })
		return resp
	}
	if resp := request("viewer", `{"action":"list","image":""}`); resp.StatusCode != http.StatusForbidden {
		t.Fatal("viewer inventory allowed")
	}
	if resp := request("admin", `{"action":"list","image":"","token":"synthetic-secret"}`); resp.StatusCode != http.StatusBadRequest {
		t.Fatal("list accepted token")
	}
	agent := f.connectAgent(agentManage)
	agent.serve(func(call protocol.ChannelFrame) protocol.ChannelFrame {
		var p protocol.RegistryCredentialRequest
		if call.Method != protocol.MethodDockerRegistryCredential || json.Unmarshal(call.Params, &p) != nil || p.Action != "list" || p.Token != "" || p.Image != "" {
			t.Error("unexpected inventory request")
		}
		return protocol.ChannelFrame{Result: json.RawMessage(`{"state":"listed","allowed":["ghcr.io"],"registries":[{"registry":"ghcr.io","username":"fixture","image":"ghcr.io/owner/image:1","verifiedAt":"2026-01-01T00:00:00Z","status":"verified","token":"synthetic-secret"}]}`)}
	})
	resp := request("admin", `{"action":"list","image":""}`)
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || strings.Contains(string(body), "synthetic-secret") || !strings.Contains(string(body), "ghcr.io") {
		t.Fatalf("unexpected metadata result: %d", resp.StatusCode)
	}
}
