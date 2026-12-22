package dockerapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/deranjer/vigara/apps/agent/internal/registry"
	"github.com/deranjer/vigara/internal/protocol"
)

type updateTransport func(*http.Request) (*http.Response, error)

func (f updateTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestImageCheckComparesRunningConfigAndSelectsPlatform(t *testing.T) {
	old := "sha256:" + strings.Repeat("a", 64)
	next := "sha256:" + strings.Repeat("b", 64)
	manifest := "sha256:" + strings.Repeat("c", 64)
	for _, tc := range []struct{ name, ref, remote, want string }{
		{"tag-retained-in-pin", "app:stable@" + manifest, next, "available"},
		{"unchanged", "app:stable", old, "current"}, {"changed", "app:1.2.3", next, "available"}, {"pinned", "app@" + manifest, next, "pinned"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, _ := New("http://127.0.0.1", &http.Client{Transport: updateTransport(func(req *http.Request) (*http.Response, error) {
				var data []byte
				switch req.URL.Path {
				case "/v1.44/containers/web/json":
					data, _ = json.Marshal(map[string]any{"Id": "web", "Image": old, "Name": "/web", "Config": map[string]any{"Image": tc.ref}})
				case "/v1.44/images/" + old + "/json":
					data = []byte(`{"Os":"linux","Architecture":"amd64"}`)
				default:
					t.Fatal("unexpected request", req.URL)
					return nil, fmt.Errorf("unexpected request")
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(data)))}, nil
			})})
			calls := 0
			result, err := client.imageCheck(context.Background(), protocol.DockerImageCheckParams{ID: "web"}, nil, func(_ context.Context, ref string) ([]byte, error) {
				calls++
				if calls == 1 {
					return []byte(`{"manifests":[{"digest":"sha256:` + strings.Repeat("d", 64) + `","platform":{"os":"linux","architecture":"arm64"}},{"digest":"` + manifest + `","platform":{"os":"linux","architecture":"amd64"}}]}`), nil
				}
				if ref != "app@"+manifest {
					t.Fatal("selected wrong platform", ref)
				}
				return []byte(`{"config":{"digest":"` + tc.remote + `"}}`), nil
			}, nil)
			if err != nil || result.Status != tc.want {
				t.Fatalf("result=%+v err=%v", result, err)
			}
			if tc.want == "pinned" && calls != 0 {
				t.Fatal("pinned image queried registry")
			}
		})
	}
}
func TestManagedTrackingTagAndRegistryFailures(t *testing.T) {
	old := "sha256:" + strings.Repeat("a", 64)
	client, _ := New("http://127.0.0.1", &http.Client{Transport: updateTransport(func(req *http.Request) (*http.Response, error) {
		data := `{"Os":"linux","Architecture":"amd64"}`
		if strings.Contains(req.URL.Path, "containers") {
			data = `{"Id":"web","Image":"` + old + `","Config":{"Image":"app@` + old + `"}}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(data))}, nil
	})})
	result, err := client.imageCheck(context.Background(), protocol.DockerImageCheckParams{ID: "web", Ref: "app:17"}, nil, func(_ context.Context, ref string) ([]byte, error) {
		if ref != "app:17" {
			t.Fatal(ref)
		}
		return nil, fmt.Errorf("registry unavailable")
	}, nil)
	if err != nil || result.Image != "app:17" || result.Status != "unknown" {
		t.Fatalf("%+v %v", result, err)
	}
	if _, err = client.imageCheck(context.Background(), protocol.DockerImageCheckParams{ID: "../bad"}, nil, nil, nil); err != ErrBadRequest {
		t.Fatal("invalid container reference accepted")
	}
}

func TestImageCheckUsesHeadOnlyForMatchingLocalDigest(t *testing.T) {
	current := "sha256:" + strings.Repeat("a", 64)
	digest := "sha256:" + strings.Repeat("b", 64)
	client, _ := New("http://127.0.0.1", &http.Client{Transport: updateTransport(func(req *http.Request) (*http.Response, error) {
		data := `{"Os":"linux","Architecture":"amd64","RepoDigests":["docker.io/library/postgres@` + digest + `"]}`
		if strings.Contains(req.URL.Path, "containers") {
			data = `{"Id":"db","Image":"` + current + `","Config":{"Image":"postgres:17"}}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(data))}, nil
	})})
	for _, ref := range []string{"postgres:17", "docker.io/library/postgres:17"} {
		result, err := client.imageCheck(context.Background(), protocol.DockerImageCheckParams{ID: "db", Ref: ref}, func(_ context.Context, ref string) (string, error) { return digest, nil }, func(context.Context, string) ([]byte, error) {
			t.Fatal("unchanged image made a manifest GET")
			return nil, nil
		}, nil)
		if err != nil || result.Status != "current" || result.Available != current || result.Manifest != digest {
			t.Fatalf("%+v %v", result, err)
		}
	}
	if matchesRepoDigest("ghcr.io/example/postgres:17", digest, []string{"postgres@" + digest}) {
		t.Fatal("matched a different registry")
	}
}

func TestImageCheckSkipsChildManifestWhenLocalPlatformDigestMatches(t *testing.T) {
	current := "sha256:" + strings.Repeat("a", 64)
	index := "sha256:" + strings.Repeat("b", 64)
	child := "sha256:" + strings.Repeat("c", 64)
	client, _ := New("http://127.0.0.1", &http.Client{Transport: updateTransport(func(req *http.Request) (*http.Response, error) {
		data := `{"Os":"linux","Architecture":"amd64","RepoDigests":["postgres@` + child + `"]}`
		if strings.Contains(req.URL.Path, "containers") {
			data = `{"Id":"db","Image":"` + current + `","Config":{"Image":"postgres:17"}}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(data))}, nil
	})})
	calls := 0
	result, err := client.imageCheck(context.Background(), protocol.DockerImageCheckParams{ID: "db"}, func(context.Context, string) (string, error) { return index, nil }, func(_ context.Context, ref string) ([]byte, error) {
		calls++
		if ref != "postgres:17" {
			t.Fatal("unnecessary child manifest GET", ref)
		}
		return []byte(`{"digest":"` + index + `","manifests":[{"digest":"` + child + `","platform":{"os":"linux","architecture":"amd64"}}]}`), nil
	}, nil)
	if err != nil || result.Status != "current" || result.Manifest != child || calls != 1 {
		t.Fatalf("result=%+v err=%v GET=%d", result, err, calls)
	}
}

func TestSingleManifestWrongPlatformIsNotAnAvailableUpdate(t *testing.T) {
	current := "sha256:" + strings.Repeat("a", 64)
	next := "sha256:" + strings.Repeat("b", 64)
	client, _ := New("http://127.0.0.1", &http.Client{Transport: updateTransport(func(req *http.Request) (*http.Response, error) {
		data := `{"Os":"linux","Architecture":"amd64"}`
		if strings.Contains(req.URL.Path, "containers") {
			data = `{"Id":"db","Image":"` + current + `","Config":{"Image":"postgres:17"}}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(data))}, nil
	})})
	result, err := client.imageCheck(context.Background(), protocol.DockerImageCheckParams{ID: "db"}, nil, func(context.Context, string) ([]byte, error) {
		return []byte(`{"config":{"digest":"` + next + `"}}`), nil
	}, func(_ context.Context, ref, digest string) (registry.Platform, error) {
		if ref != "postgres:17" || digest != next {
			t.Fatal(ref, digest)
		}
		return registry.Platform{OS: "linux", Architecture: "arm64"}, nil
	})
	if err != nil || result.Status != "unknown" || !strings.Contains(result.Message, "platform does not match") {
		t.Fatalf("%+v %v", result, err)
	}
}
