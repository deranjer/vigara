package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/deranjer/vigara/apps/api/internal/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type instructionsAccounts struct {
	Accounts
	role string
}

func (a instructionsAccounts) UserFromRequest(*http.Request) (auth.User, bool) {
	return auth.User{Role: a.role}, a.role != ""
}

type memoryInstructions struct {
	text string
}

func (s *memoryInstructions) load(context.Context) (string, error) {
	return s.text, nil
}

func (s *memoryInstructions) save(_ context.Context, text string) error {
	s.text = text
	return nil
}

func TestDeploymentInstructionsAccessAndValidation(t *testing.T) {
	const endpoint = "/api/mcp/deployment-instructions"
	for _, tc := range []struct {
		name, role, origin, body string
		want                     int
	}{
		{"anonymous", "", "", `{"instructions":"update"}`, 401},
		{"operator", auth.RoleOperator, "", `{"instructions":"update"}`, 403},
		{"cross-origin", auth.RoleAdmin, "https://other.example", `{"instructions":"update"}`, 403},
		{"missing text", auth.RoleAdmin, "", `{}`, 400},
		{"null text", auth.RoleAdmin, "", `{"instructions":null}`, 400},
		{"oversized text", auth.RoleAdmin, "", `{"instructions":"` + strings.Repeat("é", 4001) + `"}`, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &memoryInstructions{text: "existing"}
			handler := deploymentInstructionsHandler(instructionsAccounts{role: tc.role}, store)
			w := request(handler, "PUT", endpoint, tc.body, map[string]string{"Origin": tc.origin})
			if w.Code != tc.want || store.text != "existing" {
				t.Fatalf("status=%d store=%q response=%s", w.Code, store.text, w.Body)
			}
			if tc.name == "anonymous" || tc.name == "operator" {
				w = request(handler, "GET", endpoint, "", nil)
				if w.Code != tc.want || strings.Contains(w.Body.String(), store.text) {
					t.Fatalf("unauthorized read: %d %s", w.Code, w.Body)
				}
			}
		})
	}
}

func TestStackMCPReceivesCurrentDeploymentInstructions(t *testing.T) {
	const endpoint = "/api/mcp/deployment-instructions"
	store := &memoryInstructions{}
	editor := deploymentInstructionsHandler(instructionsAccounts{role: auth.RoleAdmin}, store)
	save := func(text string) {
		t.Helper()
		body, err := json.Marshal(map[string]string{"instructions": text})
		if err != nil {
			t.Fatal(err)
		}
		w := request(editor, "PUT", endpoint, string(body), map[string]string{"Origin": "https://vigara.example"})
		if w.Code != 200 {
			t.Fatalf("save instructions: %d %s", w.Code, w.Body)
		}
	}
	h, _ := testHandler(t)
	h.deploymentInstructions = store
	h.management = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/stacks/setup" {
			t.Fatalf("unexpected management path %s", r.URL.Path)
		}
		jsonResponse(w, 200, map[string][]string{"devices": {"test host"}})
	})
	stackUser := principal{User: auth.User{Role: auth.RoleAdmin}, Scopes: []string{"stacks.deploy"}}
	transport := managementTransport(h, stackUser)
	init := func(transport http.Handler) string {
		t.Helper()
		w := rpc(transport, "", "initialize", &mcp.InitializeParams{
			ProtocolVersion: "2025-11-25",
			ClientInfo:      &mcp.Implementation{Name: "test", Version: "1"},
		})
		var message struct {
			Result mcp.InitializeResult `json:"result"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &message); err != nil || w.Code != 200 || message.Result.Instructions == "" {
			t.Fatalf("initialize: %d %s (%v)", w.Code, w.Body, err)
		}
		return message.Result.Instructions
	}

	const original = "Use descriptive container names.\nKeep existing data paths."
	save(original)
	w := request(editor, "GET", endpoint, "", nil)
	var saved struct{ Instructions string }
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil || w.Code != 200 || saved.Instructions != original {
		t.Fatalf("read instructions: %d %s (%v)", w.Code, w.Body, err)
	}
	if guidance := init(transport); !strings.Contains(guidance, original) || !strings.Contains(guidance, "get_stack_setup") {
		t.Fatalf("missing instructions in initialize: %q", guidance)
	}
	for _, user := range []principal{
		{User: stackUser.User, Scopes: []string{"devices.read"}},
		{User: auth.User{Role: auth.RoleViewer}, Scopes: stackUser.Scopes},
	} {
		if guidance := init(managementTransport(h, user)); strings.Contains(guidance, original) {
			t.Fatalf("instructions disclosed without stack access: %q", guidance)
		}
	}

	for _, tc := range []struct{ text, want string }{
		{"Use /mnt/data for new bind mounts.", "Use /mnt/data for new bind mounts."},
		{"  \n", ""},
	} {
		save(tc.text)
		w := rpc(transport, "", "tools/call", map[string]any{"name": "get_stack_setup", "arguments": map[string]any{}})
		var message struct {
			Result struct {
				StructuredContent struct {
					DeploymentInstructions *string `json:"deploymentInstructions"`
					Result                 struct{ Devices []string }
				} `json:"structuredContent"`
			}
		}
		if err := json.Unmarshal(w.Body.Bytes(), &message); err != nil || w.Code != 200 {
			t.Fatalf("stack setup: %d %s (%v)", w.Code, w.Body, err)
		}
		output := message.Result.StructuredContent
		if output.DeploymentInstructions == nil || *output.DeploymentInstructions != tc.want ||
			len(output.Result.Devices) != 1 || output.Result.Devices[0] != "test host" {
			t.Fatalf("stack setup did not return current guidance and devices: %s", w.Body)
		}
	}
}

func TestDeploymentInstructionsPersistInPostgres(t *testing.T) {
	f := newFixture(t)
	const endpoint = "/api/mcp/deployment-instructions"
	cookie := &http.Cookie{Name: auth.SessionCookieName, Value: f.session.Token}
	editor := DeploymentInstructionsHandler(f.accounts, f.pool)
	for _, text := range []string{"", "Use /mnt/data for new bind mounts.", ""} {
		body, err := json.Marshal(map[string]string{"instructions": text})
		if err != nil {
			t.Fatal(err)
		}
		w := request(editor, "PUT", endpoint, string(body), nil, cookie)
		if w.Code != 200 {
			t.Fatalf("save instructions: %d %s", w.Code, w.Body)
		}
		if saved, err := f.h.deploymentInstructions.load(context.Background()); err != nil || saved != text {
			t.Fatalf("saved instructions = %q, want %q (error %v)", saved, text, err)
		}
	}
}
