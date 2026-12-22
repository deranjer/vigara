package dockerapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/deranjer/vigara/apps/agent/internal/registry"
	"github.com/deranjer/vigara/internal/protocol"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
)

// Managed registry credentials are stored by the local OS credential helper,
// never in a stack, in the server database, or in Docker's plaintext auths.
// The device operator explicitly allowlists registries eligible for management.
var registryVaultMu sync.Mutex

func ManageRegistryCredential(ctx context.Context, p protocol.RegistryCredentialRequest) protocol.RegistryCredentialResult {
	result := manageRegistryCredential(ctx, p)
	if result.State == "saved" || result.State == "removed" || result.State == "verified" {
		registry.Default.Invalidate(p.Image)
	}
	return result
}

func manageRegistryCredential(ctx context.Context, p protocol.RegistryCredentialRequest) protocol.RegistryCredentialResult {
	result := func(state string) protocol.RegistryCredentialResult {
		return protocol.RegistryCredentialResult{State: state}
	}
	v := currentRegistryVault()
	if p.Action == "list" {
		if p.Image != "" || p.Username != "" || p.Token != "" {
			return result("invalid")
		}
		if v == nil {
			return result("legacy")
		}
		registryVaultMu.Lock()
		defer registryVaultMu.Unlock()
		return protocol.RegistryCredentialResult{State: "listed", Registries: v.list(), Allowed: v.Allowed}
	}
	if !protocol.ValidResourceRef(protocol.KindImage, p.Image) {
		return result("invalid")
	}
	ref, err := name.ParseReference(p.Image)
	if err != nil || ref.Context().Registry.Scheme() != "https" {
		return result("invalid")
	}
	registry := ref.Context().RegistryStr()
	if v != nil {
		registryVaultMu.Lock()
		defer registryVaultMu.Unlock()
		return manageVaultRegistry(ctx, v, ref, p)
	}
	if !registryAllowed(registry, os.Getenv("VIGARA_MANAGED_REGISTRIES")) {
		return result("not_enabled")
	}
	key := registry
	if registry == "index.docker.io" {
		key = "https://index.docker.io/v1/"
	}
	dir := os.Getenv("DOCKER_CONFIG")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return result("helper_required")
		}
		dir = filepath.Join(home, ".docker")
	}
	helper, ok := configuredRegistryHelper(filepath.Join(dir, "config.json"), registry, key)
	if !ok {
		return result("helper_required")
	}
	path, err := exec.LookPath("docker-credential-" + helper)
	if err != nil {
		return result("helper_required")
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	switch p.Action {
	case "save":
		if p.Username == "" || p.Token == "" || len(p.Username) > 256 || len(p.Token) > 4096 ||
			strings.ContainsAny(p.Username, "\r\n\x00") || strings.ContainsAny(p.Token, "\r\n\x00") {
			return result("invalid")
		}
		// Check the actual requested private image without changing host state.
		if !registryManifestAccessible(ctx, ref, &authn.Basic{Username: p.Username, Password: p.Token}) {
			return result("access_denied")
		}
		data, err := json.Marshal(struct {
			ServerURL string
			Username  string
			Secret    string
		}{key, p.Username, p.Token})
		if err != nil {
			return result("invalid")
		}
		defer clear(data)
		if !runRegistryHelper(ctx, path, "store", data) {
			return result("helper_failed")
		}
		return result("saved")
	case "test":
		if p.Username != "" || p.Token != "" {
			return result("invalid")
		}
		credential, err := authn.Resolve(ctx, authn.DefaultKeychain, ref.Context())
		if err != nil {
			return result("helper_failed")
		}
		cfg, err := credential.Authorization()
		if err != nil || cfg == nil || (cfg.Username == "" && cfg.Password == "" && cfg.Auth == "" && cfg.IdentityToken == "" && cfg.RegistryToken == "") {
			return result("not_configured")
		}
		if !registryManifestAccessible(ctx, ref, credential) {
			return result("access_denied")
		}
		return result("verified")
	case "remove":
		if p.Username != "" || p.Token != "" {
			return result("invalid")
		}
		if !runRegistryHelper(ctx, path, "erase", []byte(key)) {
			return result("helper_failed")
		}
		return result("removed")
	default:
		return result("invalid")
	}
}

func registryAllowed(registry, allowed string) bool {
	for _, value := range strings.Split(allowed, ",") {
		if strings.TrimSpace(value) == registry {
			return true
		}
	}
	return false
}

// A configured helper must be a known encrypted credential store, not an
// arbitrary executable selected through the API or a base64 auths fallback.
func configuredRegistryHelper(file, registry, key string) (string, bool) {
	f, err := os.Open(file)
	if err != nil {
		return "", false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 1<<20+1))
	defer clear(data)
	if err != nil || len(data) > 1<<20 {
		return "", false
	}
	var config struct {
		CredsStore  string            `json:"credsStore"`
		CredHelpers map[string]string `json:"credHelpers"`
	}
	if json.Unmarshal(data, &config) != nil {
		return "", false
	}
	helper := config.CredsStore
	if value, ok := config.CredHelpers[registry]; ok {
		helper = value
	}
	if value, ok := config.CredHelpers[key]; ok {
		helper = value
	}
	switch helper {
	case "pass", "secretservice", "osxkeychain", "wincred", "desktop":
		return helper, true
	default:
		return "", false
	}
}

func runRegistryHelper(ctx context.Context, path, action string, data []byte) bool {
	// Helpers receive their JSON or registry key through stdin; never command
	// arguments. Output may contain credentials, so discard it.
	cmd := exec.CommandContext(ctx, path, action)
	cmd.Stdin = bytes.NewReader(data)
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	cmd.WaitDelay = time.Second
	return cmd.Run() == nil
}

func registryManifestAccessible(ctx context.Context, ref name.Reference, credential authn.Authenticator) bool {
	repo := ref.Context()
	rt, err := transport.NewWithContext(ctx, repo.Registry, credential, http.DefaultTransport, []string{repo.Scope(transport.PullScope)})
	if err != nil {
		return false
	}
	u := url.URL{Scheme: "https", Host: repo.RegistryStr(), Path: "/v2/" + repo.RepositoryStr() + "/manifests/" + ref.Identifier()}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, u.String(), nil)
	if err != nil {
		return false
	}
	req.Header.Set("Accept", "application/vnd.oci.image.index.v1+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.docker.distribution.manifest.v2+json")
	client := &http.Client{Transport: rt, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(req)
	if err != nil {
		return false
	}
	defer response.Body.Close()
	return response.StatusCode == http.StatusOK
}

func manageVaultRegistry(ctx context.Context, v *registryVault, ref name.Reference, p protocol.RegistryCredentialRequest) protocol.RegistryCredentialResult {
	result := func(state string) protocol.RegistryCredentialResult {
		return protocol.RegistryCredentialResult{State: state}
	}
	registry := ref.Context().RegistryStr()
	if !v.allowed(registry) {
		return result("not_enabled")
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	switch p.Action {
	case "save":
		if p.Username == "" || p.Token == "" || len(p.Username) > 256 || len(p.Token) > 4096 ||
			strings.ContainsAny(p.Username, "\r\n\x00") || strings.ContainsAny(p.Token, "\r\n\x00") {
			return result("invalid")
		}
		if !registryManifestAccessible(ctx, ref, &authn.Basic{Username: p.Username, Password: p.Token}) {
			return result("access_denied")
		}
		if v.save(registryVaultRecord{Registry: registry, Username: p.Username, Token: p.Token, Image: p.Image, VerifiedAt: registryTimestamp(), Status: "verified"}) != nil {
			return result("helper_failed")
		}
		return result("saved")
	case "test":
		if p.Username != "" || p.Token != "" {
			return result("invalid")
		}
		record, err := v.read(registry)
		if os.IsNotExist(err) {
			return result("not_configured")
		}
		if err != nil {
			return result("helper_failed")
		}
		state := "access_denied"
		if registryManifestAccessible(ctx, ref, &authn.Basic{Username: record.Username, Password: record.Token}) {
			state = "verified"
			record.Image = p.Image
			record.VerifiedAt = registryTimestamp()
		}
		record.Status = state
		if v.save(record) != nil {
			return result("helper_failed")
		}
		return result(state)
	case "remove":
		if p.Username != "" || p.Token != "" {
			return result("invalid")
		}
		if v.remove(registry) != nil {
			return result("helper_failed")
		}
		return result("removed")
	default:
		return result("invalid")
	}
}
