// Package registry resolves image references using the agent account's Docker credentials.
package registry

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
)

const acceptManifest = "application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json"
const maxManifest = 2 << 20

var digestPattern = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

type cachedHead struct {
	digest  string
	expires time.Time
}

type Platform struct {
	OS           string `json:"os"`
	Architecture string `json:"architecture"`
	Variant      string `json:"variant"`
}

type cachedClient struct {
	client  *http.Client
	expires time.Time
}

// Resolver shares immutable manifest metadata and rate-limit cooldowns between
// monitoring and Compose previews. Mutable tags are checked with HEAD.
type Resolver struct {
	mu            sync.Mutex
	heads         map[string]cachedHead
	manifests     map[string][]byte
	manifestBytes int
	platforms     map[string]Platform
	blocked       map[string]time.Time
	clients       map[string]cachedClient
}

var Default = New()

func New() *Resolver {
	return &Resolver{
		heads: make(map[string]cachedHead), manifests: make(map[string][]byte), blocked: make(map[string]time.Time),
		clients: make(map[string]cachedClient), platforms: make(map[string]Platform),
	}
}

// Error exposes only validated image references and fixed diagnostics; raw
// registry responses can contain credentials or signed URLs.
type Error struct{ Reference, Reason string }

func (e *Error) Error() string {
	return fmt.Sprintf("Registry lookup for %s: %s", e.Reference, e.Reason)
}

func authenticatedClient(ctx context.Context, repo name.Repository) (*http.Client, error) {
	auth, err := authn.Resolve(ctx, authn.DefaultKeychain, repo)
	if err != nil {
		return nil, err
	}
	rt, err := transport.NewWithContext(ctx, repo.Registry, auth, http.DefaultTransport, []string{repo.Scope(transport.PullScope)})
	if err != nil {
		return nil, err
	}
	return &http.Client{Transport: rt, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, nil
}

// Resolve pins a tag with HEAD. An already immutable reference does not need
// registry access: the digest is the release identity and Docker verifies it.
func (r *Resolver) Resolve(ctx context.Context, reference string) (string, error) {
	ref, err := name.ParseReference(reference)
	if err != nil {
		return "", errors.New("invalid image reference")
	}
	if d, ok := ref.(name.Digest); ok {
		if !digestPattern.MatchString(d.DigestStr()) {
			return "", errors.New("unsupported image digest")
		}
		return reference, nil
	}
	// A user-requested preview must see a newly published tag immediately.
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.heads, ref.Name())
	digest, err := r.head(ctx, ref)
	if err != nil {
		return "", err
	}
	return reference + "@" + digest, nil
}

// Invalidate clears cached authentication and rate-limit state after the user
// updates or removes registry credentials through Vigara's credential manager.
func (r *Resolver) Invalidate(reference string) {
	ref, err := name.ParseReference(reference)
	if err != nil {
		return
	}
	host := ref.Context().RegistryStr()
	if host == "registry-1.docker.io" {
		host = name.DefaultRegistry
	}
	matches := func(key string) bool {
		return strings.HasPrefix(key, host+"/") || host == name.DefaultRegistry && strings.HasPrefix(key, "registry-1.docker.io/")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.blocked, host)
	for key := range r.heads {
		if matches(key) {
			delete(r.heads, key)
		}
	}
	for key := range r.clients {
		if matches(key) {
			delete(r.clients, key)
		}
	}
	for key := range r.platforms {
		if matches(key) {
			delete(r.platforms, key)
		}
	}
	for key, data := range r.manifests {
		if matches(key) {
			r.manifestBytes -= len(data)
			delete(r.manifests, key)
		}
	}
}

func (r *Resolver) Head(ctx context.Context, reference string) (string, error) {
	ref, err := name.ParseReference(reference)
	if err != nil {
		return "", errors.New("invalid image reference")
	}
	if d, ok := ref.(name.Digest); ok {
		return d.DigestStr(), nil
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.head(ctx, ref)
}

func (r *Resolver) head(ctx context.Context, ref name.Reference) (string, error) {
	if cached, ok := r.heads[ref.Name()]; ok && time.Now().Before(cached.expires) {
		return cached.digest, nil
	}
	resp, err := r.request(ctx, ref, http.MethodHead, "manifests")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusNotImplemented {
		// Some registries lack HEAD. Use a bounded GET and retain the immutable
		// body so the caller never needs to fetch the same manifest again.
		body, digest, err := r.get(ctx, ref)
		if err != nil {
			return "", err
		}
		r.remember(ref.Context().Digest(digest).Name(), body)
		r.rememberHead(ref.Name(), digest)
		return digest, nil
	}
	if err := responseError(ref, resp); err != nil {
		return "", err
	}
	digest := resp.Header.Get("Docker-Content-Digest")
	if !digestPattern.MatchString(digest) {
		return "", &Error{ref.Name(), "registry did not provide a valid manifest digest"}
	}
	r.rememberHead(ref.Name(), digest)
	return digest, nil
}

func (r *Resolver) rememberHead(ref, digest string) {
	if len(r.heads) >= 1024 {
		clear(r.heads)
	}
	r.heads[ref] = cachedHead{digest, time.Now().Add(time.Minute)}
}

func (r *Resolver) remember(ref string, data []byte) {
	// Cap retained metadata; a restart or eviction only costs an initial GET.
	if _, exists := r.manifests[ref]; exists {
		return
	}
	if len(r.manifests) >= 512 || r.manifestBytes+len(data) > 32<<20 {
		clear(r.manifests)
		r.manifestBytes = 0
	}
	r.manifests[ref] = data
	r.manifestBytes += len(data)
}

// Manifest checks a tag with HEAD, then retrieves immutable bytes only if the
// digest was not previously seen. Child platform manifests are cached by digest.
func (r *Resolver) Manifest(ctx context.Context, reference string) ([]byte, string, error) {
	ref, err := name.ParseReference(reference)
	if err != nil {
		return nil, "", errors.New("invalid image reference")
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	r.mu.Lock()
	defer r.mu.Unlock()
	digest, pinned := ref.(name.Digest)
	if !pinned {
		id, err := r.head(ctx, ref)
		if err != nil {
			return nil, "", err
		}
		digest = ref.Context().Digest(id)
	}
	if !digestPattern.MatchString(digest.DigestStr()) {
		return nil, "", errors.New("unsupported image digest")
	}
	if data, ok := r.manifests[digest.Name()]; ok {
		return data, digest.DigestStr(), nil
	}
	data, _, err := r.get(ctx, digest)
	if err != nil {
		return nil, "", err
	}
	r.remember(digest.Name(), data)
	return data, digest.DigestStr(), nil
}

// ImagePlatform downloads only the small config blob for an unfamiliar
// single-platform manifest whose platform cannot be inferred from an index.
// It never fetches the manifest again or retains image environment values.
func (r *Resolver) ImagePlatform(ctx context.Context, reference, configDigest string) (Platform, error) {
	var platform Platform
	ref, err := name.ParseReference(reference)
	if err != nil || !digestPattern.MatchString(configDigest) {
		return platform, errors.New("invalid image config digest")
	}
	config := ref.Context().Digest(configDigest)
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	r.mu.Lock()
	defer r.mu.Unlock()
	if known, ok := r.platforms[config.Name()]; ok {
		return known, nil
	}
	resp, err := r.request(ctx, config, http.MethodGet, "blobs")
	if err != nil {
		return platform, err
	}
	defer resp.Body.Close()
	if err = responseError(ref, resp); err != nil {
		return platform, err
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxManifest+1))
	defer clear(data)
	hash := sha256.Sum256(data)
	if err != nil || len(data) > maxManifest || "sha256:"+hex.EncodeToString(hash[:]) != configDigest || json.Unmarshal(data, &platform) != nil || platform.OS == "" || platform.Architecture == "" || len(platform.OS) > 64 || len(platform.Architecture) > 64 || len(platform.Variant) > 64 {
		return Platform{}, &Error{ref.Name(), "image config platform could not be verified"}
	}
	if len(r.platforms) >= 512 {
		clear(r.platforms)
	}
	r.platforms[config.Name()] = platform
	return platform, nil
}

func (r *Resolver) get(ctx context.Context, ref name.Reference) ([]byte, string, error) {
	resp, err := r.request(ctx, ref, http.MethodGet, "manifests")
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if err = responseError(ref, resp); err != nil {
		return nil, "", err
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxManifest+1))
	if err != nil || len(data) > maxManifest {
		return nil, "", &Error{ref.Name(), "manifest could not be read within the size limit"}
	}
	hash := sha256.Sum256(data)
	digest := "sha256:" + hex.EncodeToString(hash[:])
	if pinned, ok := ref.(name.Digest); ok && pinned.DigestStr() != digest {
		return nil, "", &Error{ref.Name(), "registry returned a different manifest digest"}
	}
	if header := resp.Header.Get("Docker-Content-Digest"); header != "" && header != digest {
		return nil, "", &Error{ref.Name(), "registry returned a different manifest digest"}
	}
	return data, digest, nil
}

func (r *Resolver) request(ctx context.Context, ref name.Reference, method, resource string) (*http.Response, error) {
	host := ref.Context().RegistryStr()
	key := host
	if key == "registry-1.docker.io" {
		key = name.DefaultRegistry
	}
	if until := r.blocked[key]; time.Now().Before(until) {
		return nil, &Error{ref.Name(), "registry is rate limited; retry after " + until.UTC().Format(time.RFC3339)}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	client, err := r.clientFor(ctx, ref.Context())
	if err != nil {
		return nil, r.requestError(ref, key, err)
	}
	u := url.URL{Scheme: ref.Context().Scheme(), Host: host, Path: "/v2/" + ref.Context().RepositoryStr() + "/" + resource + "/" + ref.Identifier()}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), nil)
	if err != nil {
		return nil, err
	}
	if resource == "manifests" {
		req.Header.Set("Accept", acceptManifest)
	} else {
		// Registries can redirect config blobs to signed object storage URLs.
		// Only secure redirects may leave the registry, and the scoped auth
		// transport must never forward registry credentials to that destination.
		blobClient := *client
		blobClient.CheckRedirect = func(next *http.Request, via []*http.Request) error {
			if len(via) >= 5 || next.URL.Scheme != "https" && (next.URL.Scheme != "http" || via[0].URL.Scheme != "http" || next.URL.Host != via[0].URL.Host) {
				return http.ErrUseLastResponse
			}
			if next.URL.Host != via[0].URL.Host {
				next.Header.Del("Authorization")
				next.Host = ""
			}
			return nil
		}
		client = &blobClient
	}
	resp, err := client.Do(req)
	if err != nil {
		delete(r.clients, ref.Context().Name())
		return nil, r.requestError(ref, key, err)
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		delete(r.clients, ref.Context().Name())
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		r.blocked[key] = retryTime(resp.Header, time.Now())
		resp.Body.Close()
		return nil, &Error{ref.Name(), "registry rate limit reached; retry after " + r.blocked[key].UTC().Format(time.RFC3339)}
	}
	return resp, nil
}

// Reuse scoped authentication transports briefly, so checking an index and its
// platform manifest does not repeat the registry authentication handshake.
func (r *Resolver) clientFor(ctx context.Context, repo name.Repository) (*http.Client, error) {
	if entry, ok := r.clients[repo.Name()]; ok && time.Now().Before(entry.expires) {
		return entry.client, nil
	}
	client, err := authenticatedClient(ctx, repo)
	if err != nil {
		return nil, err
	}
	if len(r.clients) >= 256 {
		clear(r.clients)
	}
	r.clients[repo.Name()] = cachedClient{client, time.Now().Add(5 * time.Minute)}
	return client, nil
}

func (r *Resolver) requestError(ref name.Reference, key string, err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var registryErr *transport.Error
	if errors.As(err, &registryErr) && registryErr.StatusCode == http.StatusTooManyRequests {
		r.blocked[key] = time.Now().Add(time.Hour)
		return &Error{ref.Name(), "registry rate limit reached; retry after " + r.blocked[key].UTC().Format(time.RFC3339)}
	}
	return &Error{ref.Name(), "could not authenticate or connect; check registry credentials and device connectivity"}
}

func retryTime(headers http.Header, now time.Time) time.Time {
	if value := headers.Get("Retry-After"); value != "" {
		if seconds, err := strconv.Atoi(value); err == nil && seconds > 0 && seconds <= 86400 {
			return now.Add(time.Duration(seconds) * time.Second)
		}
		if until, err := http.ParseTime(value); err == nil && until.After(now) && until.Before(now.Add(24*time.Hour)) {
			return until
		}
	}
	// Docker Hub provides the quota window as w=<seconds>. Avoid repeatedly
	// probing an exhausted quota even when Retry-After is absent.
	for _, part := range strings.Split(headers.Get("RateLimit-Limit"), ";") {
		if value, ok := strings.CutPrefix(strings.TrimSpace(part), "w="); ok {
			if seconds, err := strconv.Atoi(value); err == nil && seconds > 0 && seconds <= 86400 {
				return now.Add(time.Duration(seconds) * time.Second)
			}
		}
	}
	return now.Add(time.Hour)
}

func responseError(ref name.Reference, resp *http.Response) error {
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	reason := fmt.Sprintf("registry returned HTTP %d", resp.StatusCode)
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		reason = "access denied; check the agent account's Docker registry credentials"
	case http.StatusNotFound:
		reason = "manifest not found; check the image tag or digest"
	}
	return &Error{ref.Name(), reason}
}
