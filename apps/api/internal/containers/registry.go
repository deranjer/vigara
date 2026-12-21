package containers

import (
	"context"
	"net/http"
	"time"

	"github.com/deranjer/vigara/apps/api/internal/audit"
	"github.com/deranjer/vigara/apps/api/internal/auth"
	"github.com/deranjer/vigara/internal/protocol"
)

// Registry credentials are deliberately a browser-admin-only operation. No
// route or tool permits reading the credential. Never audit the request body.
func (a *api) registryCredential(w http.ResponseWriter, r *http.Request) {
	user, ok := a.Authz.Authorize(w, r, auth.PermHostsManage)
	if !ok {
		return
	}
	// SameOrigin is checked by Authorize. Require a secure browser origin even
	// for a server behind an HTTPS-terminating reverse proxy.
	if r.Header.Get("Origin") != "https://"+r.Host {
		http.Error(w, "registry credentials require a secure browser origin", http.StatusForbidden)
		return
	}
	agent := r.PathValue("agent")
	if !uuidPattern.MatchString(agent) {
		http.Error(w, "unknown device", http.StatusNotFound)
		return
	}
	var p protocol.RegistryCredentialRequest
	if !decodeBody(w, r, &p) {
		return
	}
	if (p.Action != "save" && p.Action != "test" && p.Action != "remove" && p.Action != "list") ||
		(p.Action == "list" && p.Image != "") || (p.Action != "list" && !protocol.ValidResourceRef(protocol.KindImage, p.Image)) ||
		len(p.Username) > 256 || len(p.Token) > 4096 || (p.Action != "save" && (p.Username != "" || p.Token != "")) {
		http.Error(w, "invalid registry operation", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 55*time.Second)
	defer cancel()
	var result protocol.RegistryCredentialResult
	err := a.Hub.Call(ctx, agent, protocol.MethodDockerRegistryCredential, p, &result)
	event := resourceEvent(user, "registry."+p.Action, "registry", "", agent)
	event.Outcome = audit.OutcomeFailure
	if err != nil {
		a.record(r.Context(), event)
		http.Error(w, "Registry management is unavailable on this device; check its agent version, connection and capability.", statusFor(err))
		return
	}
	switch result.State {
	case "saved", "verified", "removed", "listed":
		event.Outcome = audit.OutcomeSuccess
	case "invalid", "not_enabled", "helper_required", "helper_failed", "not_configured", "access_denied", "https_required", "legacy":
	default:
		result.State = "invalid"
	}
	if p.Action != "list" || result.State != "listed" {
		result.Registries, result.Allowed = nil, nil
	} else if len(result.Registries) > 32 || len(result.Allowed) > 32 {
		result = protocol.RegistryCredentialResult{State: "invalid"}
		event.Outcome = audit.OutcomeFailure
	}
	a.record(r.Context(), event)
	respond(w, http.StatusOK, result)
}
