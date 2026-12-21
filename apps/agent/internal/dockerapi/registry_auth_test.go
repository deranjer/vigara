package dockerapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/deranjer/vigara/internal/protocol"
)

func configureAnonymousRegistry(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("DOCKER_CONFIG", dir)
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("REGISTRY_AUTH_FILE", filepath.Join(dir, "absent"))
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"auths":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
}

func configureTestRegistry(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("DOCKER_CONFIG", dir)
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("REGISTRY_AUTH_FILE", filepath.Join(dir, "absent"))
	data := fmt.Sprintf(`{"auths":{"ghcr.io":{"auth":%q}}}`, base64.StdEncoding.EncodeToString([]byte("fixture-user:fixture-token")))
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestRegistryPullUsesScopedAuthAndRedactsErrors(t *testing.T) {
	configureTestRegistry(t)
	for _, image := range []string{"ghcr.io/owner/private:sha-123", "other.example/owner/public:1"} {
		t.Run(image, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1.44/images/create" || r.URL.Query().Get("fromImage") != image {
					t.Error("wrong engine request")
				}
				header := r.Header.Get("X-Registry-Auth")
				if strings.HasPrefix(image, "ghcr.io/") {
					data, err := base64.URLEncoding.DecodeString(header)
					var payload map[string]string
					if err != nil || json.Unmarshal(data, &payload) != nil || payload["username"] != "fixture-user" || payload["password"] != "fixture-token" || payload["serveraddress"] != "ghcr.io" {
						t.Error("expected scoped registry authentication")
					}
					w.WriteHeader(http.StatusUnauthorized)
					_, _ = w.Write([]byte(`{"message":"fixture-token"}`))
				} else {
					if header != "" {
						t.Error("credential leaked to unrelated registry")
					}
					_, _ = w.Write([]byte("{\"status\":\"Status: Downloaded\"}\n"))
				}
			}))
			defer server.Close()
			client, err := New(server.URL, server.Client())
			if err != nil {
				t.Fatal(err)
			}
			err = client.PullImage(context.Background(), image, func(ev protocol.DockerPullEvent) {
				if strings.Contains(ev.Message, "fixture-token") {
					t.Error("credential leaked in event")
				}
			})
			if strings.HasPrefix(image, "ghcr.io/") {
				if err == nil || strings.Contains(err.Error(), "fixture-token") || !strings.Contains(err.Error(), "permission") {
					t.Error("expected safe authentication error")
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRegistryPullDoesNotFollowRedirectWithCredential(t *testing.T) {
	configureTestRegistry(t)
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("authenticated engine request followed redirect")
	}))
	defer destination.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destination.URL, http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	client, err := New(server.URL, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	if err := client.PullImage(context.Background(), "ghcr.io/owner/private:1", nil); err == nil {
		t.Fatal("redirect should fail")
	}
}
