package dockerapi

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/deranjer/vigara/internal/protocol"
)

func TestRegistryVaultPolicy(t *testing.T) {
	v := registryVault{Allowed: defaultRegistryPolicy("", false)}
	for _, host := range []string{"ghcr.io", "index.docker.io"} {
		if !v.allowed(host) {
			t.Fatalf("missing default %s", host)
		}
	}
	for _, host := range []string{"ghcr.io.evil.example", "localhost", "evil.example"} {
		if v.allowed(host) {
			t.Fatalf("unexpected allowed host %s", host)
		}
	}
	v.Allowed = defaultRegistryPolicy("private.example,*.example,ghcr*.io,https://evil.example,private.example,private.example:5443,private.example:99999,private.example:abc,private..example,foo_bar.example", true)
	if len(v.Allowed) != 2 || !v.allowed("private.example:5443") || !v.allowed("private.example") || v.allowed("ghcr.io") {
		t.Fatalf("unexpected explicit policy: %v", v.Allowed)
	}
	if len(defaultRegistryPolicy("", true)) != 0 {
		t.Fatal("empty explicit policy must disable defaults")
	}
}

func TestRegistryVaultLifecycle(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("native Linux vault")
	}
	root := t.TempDir()
	t.Setenv("DOCKER_CONFIG", filepath.Join(root, "original"))
	t.Setenv("PATH", os.Getenv("PATH"))
	t.Setenv("VIGARA_MANAGED_REGISTRIES", "ghcr.io")
	if err := InitRegistryVault(filepath.Join(root, "agent.json")); err != nil {
		t.Fatal(err)
	}
	v := currentRegistryVault()
	if v == nil {
		t.Fatal("vault missing")
	}
	record := registryVaultRecord{Registry: "ghcr.io", Username: "synthetic-user", Token: "synthetic-registry-secret", Image: "ghcr.io/fixture/image:1", VerifiedAt: registryTimestamp(), Status: "verified"}
	if err := v.save(record); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"config.json", "policy.json", registryRecordName(record.Registry)} {
		data, err := os.ReadFile(filepath.Join(v.Dir, file))
		if err != nil || bytes.Contains(data, []byte(record.Token)) {
			t.Fatalf("plaintext or unreadable %s", file)
		}
	}
	if got, err := v.read(record.Registry); err != nil || got != record {
		t.Fatal("record round trip failed")
	}
	got := ManageRegistryCredential(context.Background(), protocol.RegistryCredentialRequest{Action: "list"})
	data, _ := json.Marshal(got)
	if got.State != "listed" || len(got.Registries) != 1 || bytes.Contains(data, []byte(record.Token)) {
		t.Fatal("inventory must contain metadata only")
	}
	if bad := ManageRegistryCredential(context.Background(), protocol.RegistryCredentialRequest{Action: "list", Token: record.Token}); bad.State != "invalid" {
		t.Fatal("list accepted secret")
	}
	var out bytes.Buffer
	if err := ServeRegistryHelper([]string{"get"}, strings.NewReader(record.Registry), &out); err != nil {
		t.Fatal(err)
	}
	var auth struct{ Username, Secret string }
	if json.Unmarshal(out.Bytes(), &auth) != nil || auth.Username != record.Username || auth.Secret != record.Token {
		t.Fatal("helper did not resolve stored credential")
	}
	out.Reset()
	if err := ServeRegistryHelper([]string{"store"}, strings.NewReader(record.Registry), &out); err == nil || out.Len() != 0 {
		t.Fatal("helper must be read-only")
	}
	if got := ManageRegistryCredential(context.Background(), protocol.RegistryCredentialRequest{Action: "remove", Image: record.Image}); got.State != "removed" {
		t.Fatal(got.State)
	}
	if len(v.list()) != 0 {
		t.Fatal("removed credential still listed")
	}
	if _, err := v.read(record.Registry); !os.IsNotExist(err) {
		t.Fatal("removed credential still resolves")
	}
}
