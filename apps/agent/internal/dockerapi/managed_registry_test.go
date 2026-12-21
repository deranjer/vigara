package dockerapi

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/deranjer/vigara/internal/protocol"
)

func TestRegistryManageRequiresLocalOptIn(t *testing.T) {
	t.Setenv("VIGARA_MANAGED_REGISTRIES", "ghcr.io")
	for _, image := range []string{"evil.example/owner/image:1", "ghcr.io.evil.example/owner/image:1"} {
		if got := ManageRegistryCredential(context.Background(), protocol.RegistryCredentialRequest{Action: "save", Image: image}).State; got != "not_enabled" {
			t.Fatalf("unapproved registry: %s", got)
		}
	}
	t.Setenv("DOCKER_CONFIG", t.TempDir())
	if got := ManageRegistryCredential(context.Background(), protocol.RegistryCredentialRequest{Action: "save", Image: "ghcr.io/owner/image:1"}).State; got != "helper_required" {
		t.Fatalf("must not fall back to plaintext: %s", got)
	}
}

func TestConfiguredRegistryHelper(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	for _, tt := range []struct {
		config, want string
	}{
		{`{"auths":{"ghcr.io":{"auth":"test"}}}`, ""},
		{`{"credsStore":"pass"}`, "pass"},
		{`{"credsStore":"pass","credHelpers":{"ghcr.io":"secretservice"}}`, "secretservice"},
		{`{"credsStore":"pass","credHelpers":{"ghcr.io":"untrusted-command"}}`, ""},
	} {
		if err := os.WriteFile(p, []byte(tt.config), 0600); err != nil {
			t.Fatal(err)
		}
		got, ok := configuredRegistryHelper(p, "ghcr.io", "ghcr.io")
		if got != tt.want || ok != (tt.want != "") {
			t.Fatalf("got %q/%t; want %q", got, ok, tt.want)
		}
	}
}
