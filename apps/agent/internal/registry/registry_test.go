package registry

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-containerregistry/pkg/name"
)

func TestHeadAndImmutableManifestCache(t *testing.T) {
	body := `{"schemaVersion":2,"config":{"digest":"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}}`
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(body)))
	var heads, gets int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path == "/v2/" {
			return
		}
		w.Header().Set("Docker-Content-Digest", digest)
		w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
		switch q.Method {
		case http.MethodHead:
			heads++
		case http.MethodGet:
			gets++
			if !strings.HasSuffix(q.URL.Path, "/"+digest) {
				t.Errorf("GET mutable reference: %s", q.URL.Path)
			}
			fmt.Fprint(w, body)
		default:
			t.Errorf("unexpected method: %s", q.Method)
		}
	}))
	defer server.Close()
	r := New()
	ref := strings.TrimPrefix(server.URL, "http://") + "/example/app:latest"
	ctx := context.Background()
	pinned, err := r.Resolve(ctx, ref)
	if err != nil || pinned != ref+"@"+digest || heads != 1 || gets != 0 {
		t.Fatalf("pinned=%q err=%v HEAD=%d GET=%d", pinned, err, heads, gets)
	}
	for i := 0; i < 2; i++ {
		data, id, err := r.Manifest(ctx, ref)
		if string(data) != body || id != digest || err != nil {
			t.Fatalf("manifest: %q %q %v", data, id, err)
		}
	}
	parsed, _ := name.ParseReference(ref)
	delete(r.heads, parsed.Name()) // next scheduled scan
	if _, _, err = r.Manifest(ctx, ref); err != nil {
		t.Fatal(err)
	}
	if _, err = r.Resolve(ctx, pinned); err != nil {
		t.Fatal(err)
	}
	if heads != 2 || gets != 1 {
		t.Fatalf("unchanged scan made a GET: HEAD=%d GET=%d", heads, gets)
	}
	body = `{"schemaVersion":2,"annotations":{"changed":"true"}}`
	digest = fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(body)))
	delete(r.heads, parsed.Name())
	if data, id, err := r.Manifest(ctx, ref); string(data) != body || id != digest || err != nil {
		t.Fatalf("new manifest: %q %q %v", data, id, err)
	}
	if heads != 3 || gets != 2 {
		t.Fatalf("changed manifest: HEAD=%d GET=%d", heads, gets)
	}
}

func TestRateLimitIsRegistryScopedAndHonorsRetryAfter(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path == "/v2/" {
			return
		}
		calls++
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer server.Close()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path != "/v2/" {
			w.Header().Set("Docker-Content-Digest", "sha256:"+strings.Repeat("a", 64))
		}
	}))
	defer other.Close()
	r := New()
	ctx := context.Background()
	host := strings.TrimPrefix(server.URL, "http://")
	for _, ref := range []string{host + "/example/first:latest", host + "/example/second:latest"} {
		_, err := r.Head(ctx, ref)
		if err == nil || !strings.Contains(err.Error(), "rate limit") || !strings.Contains(err.Error(), ref) {
			t.Fatalf("missing registry/image error: %v", err)
		}
	}
	if calls != 1 {
		t.Fatalf("rate limited registry contacted %d times", calls)
	}
	if until := r.blocked[host]; time.Until(until) < 119*time.Second || time.Until(until) > 120*time.Second {
		t.Fatal(until)
	}
	if _, err := r.Head(ctx, strings.TrimPrefix(other.URL, "http://")+"/example/other:latest"); err != nil {
		t.Fatal(err)
	}
	r.Invalidate(host + "/example/first:latest")
	if _, err := r.Head(ctx, host+"/example/first:latest"); err == nil || calls != 2 {
		t.Fatalf("retry after cooldown: %v calls=%d", err, calls)
	}
}

func TestManifestRejectsDigestMismatches(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path == "/v2/" {
			return
		}
		w.Header().Set("Docker-Content-Digest", "sha256:"+strings.Repeat("a", 64))
		fmt.Fprint(w, `{"unexpected":"data"}`)
	}))
	defer server.Close()
	r := New()
	ref := strings.TrimPrefix(server.URL, "http://") + "/example/app@sha256:" + strings.Repeat("a", 64)
	if _, _, err := r.Manifest(context.Background(), ref); err == nil || !strings.Contains(err.Error(), "different manifest digest") {
		t.Fatal(err)
	}
}

func TestPrivateRegistryHeadUsesDockerCredentials(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		user, pass, ok := q.BasicAuth()
		if !ok || user != "test-user" || pass != "test-password" {
			w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if q.URL.Path != "/v2/" {
			if q.Method != http.MethodHead {
				t.Errorf("unexpected private manifest request %s", q.Method)
			}
			w.Header().Set("Docker-Content-Digest", digest)
		}
	}))
	defer server.Close()
	host := strings.TrimPrefix(server.URL, "http://")
	dir := t.TempDir()
	config, _ := json.Marshal(map[string]any{"auths": map[string]any{host: map[string]string{"auth": base64.StdEncoding.EncodeToString([]byte("test-user:test-password"))}}})
	if err := os.WriteFile(filepath.Join(dir, "config.json"), config, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DOCKER_CONFIG", dir)
	ref := host + "/private/app:stable"
	if got, err := New().Resolve(context.Background(), ref); err != nil || got != ref+"@"+digest {
		t.Fatalf("%s %v", got, err)
	}
}

func TestExplicitPreviewChecksTagDespiteCachedHead(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	var heads int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path == "/v2/" {
			return
		}
		heads++
		w.Header().Set("Docker-Content-Digest", digest)
	}))
	defer server.Close()
	r := New()
	ref := strings.TrimPrefix(server.URL, "http://") + "/example/app:stable"
	if _, err := r.Head(context.Background(), ref); err != nil {
		t.Fatal(err)
	}
	digest = "sha256:" + strings.Repeat("b", 64)
	if pinned, err := r.Resolve(context.Background(), ref); err != nil || pinned != ref+"@"+digest || heads != 2 {
		t.Fatalf("stale preview %s %v HEAD=%d", pinned, err, heads)
	}
}

func TestImagePlatformReadsConfigOnlyOnceWithoutFetchingManifest(t *testing.T) {
	config := `{"os":"linux","architecture":"arm64","variant":"v8","config":{"Env":["SECRET=example"]}}`
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(config)))
	gets := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path == "/v2/" {
			return
		}
		if !strings.HasSuffix(q.URL.Path, "/blobs/"+digest) || q.Method != http.MethodGet {
			t.Errorf("unexpected registry request: %s %s", q.Method, q.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		gets++
		fmt.Fprint(w, config)
	}))
	defer server.Close()
	r := New()
	ref := strings.TrimPrefix(server.URL, "http://") + "/example/app:stable"
	for range 2 {
		p, err := r.ImagePlatform(context.Background(), ref, digest)
		if err != nil || p.OS != "linux" || p.Architecture != "arm64" || p.Variant != "v8" {
			t.Fatalf("%+v %v", p, err)
		}
	}
	if gets != 1 {
		t.Fatal(gets)
	}
}
