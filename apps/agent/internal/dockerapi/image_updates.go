package dockerapi

import (
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"strings"

	"github.com/deranjer/vigara/apps/agent/internal/registry"
	"github.com/deranjer/vigara/internal/imageupdates"
	"github.com/deranjer/vigara/internal/protocol"
	"github.com/google/go-containerregistry/pkg/name"
)

var updateRefPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/@-]{0,511}$`)
var updateDigestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

type imagePlatform struct {
	OS           string `json:"os"`
	Architecture string `json:"architecture"`
	Variant      string `json:"variant"`
}
type imageManifest struct {
	Digest   string        `json:"digest,omitempty"`
	Platform imagePlatform `json:"platform,omitempty"`
	Config   struct {
		Digest string `json:"digest"`
	} `json:"config"`
	Manifests []struct {
		Digest   string        `json:"digest"`
		Platform imagePlatform `json:"platform"`
	} `json:"manifests"`
}

// ImageCheck reads the running image ID, then checks the registry's manifest
// digest. A manifest already associated with this local image needs no GET.
func (c *Client) ImageCheck(ctx context.Context, p protocol.DockerImageCheckParams) (protocol.DockerImageCheck, error) {
	return c.imageCheck(ctx, p, registry.Default.Head, registryManifest, registry.Default.ImagePlatform)
}

func registryManifest(ctx context.Context, ref string) ([]byte, error) {
	data, digest, err := registry.Default.Manifest(ctx, ref)
	if err != nil {
		return nil, err
	}
	var manifest imageManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, err
	}
	manifest.Digest = digest
	return json.Marshal(manifest)
}

func matchesRepoDigest(ref, digest string, repoDigests []string) bool {
	parsed, err := name.ParseReference(ref)
	if err != nil {
		return false
	}
	for _, local := range repoDigests {
		p, err := name.NewDigest(local)
		if err == nil && p.Context().Name() == parsed.Context().Name() && p.DigestStr() == digest {
			return true
		}
	}
	return false
}
func (c *Client) imageCheck(ctx context.Context, p protocol.DockerImageCheckParams, head func(context.Context, string) (string, error), fetch func(context.Context, string) ([]byte, error), configPlatform func(context.Context, string, string) (registry.Platform, error)) (protocol.DockerImageCheck, error) {
	if checkRef(p.ID) != nil {
		return protocol.DockerImageCheck{}, ErrBadRequest
	}
	var raw inspectResponse
	if err := c.getJSON(ctx, "/containers/"+url.PathEscape(p.ID)+"/json", nil, maxInspectBytes, &raw); err != nil {
		return protocol.DockerImageCheck{}, err
	}
	r := protocol.DockerImageCheck{ID: raw.ID, Name: strings.TrimPrefix(raw.Name, "/"), Image: raw.Config.Image, RunningImage: raw.Config.Image, Current: raw.Image, Project: raw.Config.Labels["com.docker.compose.project"], Service: raw.Config.Labels["com.docker.compose.service"], Status: "unknown"}
	ref := raw.Config.Image
	if p.Ref != "" {
		ref = p.Ref
	}
	r.Image = ref
	if !updateRefPattern.MatchString(ref) || strings.HasPrefix(ref, "sha256:") {
		r.Message = "No registry tag is available for this image."
		return r, nil
	}
	monitor := imageupdates.MonitoringReference(ref)
	if monitor == "" && strings.Contains(ref, "@") {
		r.Status = "pinned"
		r.Message = "No tracking tag is available. Set a monitoring tag to check this pinned image. Its deployed digest will stay unchanged."
		return r, nil
	}
	if monitor == "" {
		r.Message = "No registry tag is available for this image."
		return r, nil
	}
	ref = monitor
	r.Image = ref
	var platform struct {
		imagePlatform
		RepoDigests []string
	}
	if err := c.getJSON(ctx, "/images/"+url.PathEscape(raw.Image)+"/json", nil, maxInspectBytes, &platform); err != nil {
		r.Message = "The running image platform could not be read."
		return r, nil
	}
	if platform.OS == "" || platform.Architecture == "" || !updateDigestPattern.MatchString(raw.Image) {
		r.Message = "The running image identity is unavailable."
		return r, nil
	}
	r.Platform = platform.OS + "/" + platform.Architecture
	if platform.Variant != "" {
		r.Platform += "/" + platform.Variant
	}
	if head != nil && len(platform.RepoDigests) > 0 {
		digest, err := head(ctx, ref)
		if err != nil {
			r.Message = err.Error()
			return r, nil
		}
		if matchesRepoDigest(ref, digest, platform.RepoDigests) {
			r.Manifest, r.Available, r.Status = digest, r.Current, "current"
			return r, nil
		}
	}
	data, err := fetch(ctx, ref)
	if err != nil {
		r.Message = err.Error()
		return r, nil
	}
	var manifest imageManifest
	if json.Unmarshal(data, &manifest) != nil {
		r.Message = "Registry returned an unsupported manifest."
		return r, nil
	}
	r.Manifest = manifest.Digest
	indexed := len(manifest.Manifests) > 0
	if indexed {
		digest := ""
		for _, m := range manifest.Manifests {
			if m.Platform.OS == platform.OS && m.Platform.Architecture == platform.Architecture && (m.Platform.Variant == platform.Variant || platform.Variant == "" && m.Platform.Variant == "v8" && platform.Architecture == "arm64") {
				if digest != "" {
					r.Message = "Registry platform selection is ambiguous."
					return r, nil
				}
				digest = m.Digest
			}
		}
		if !updateDigestPattern.MatchString(digest) {
			r.Message = "No matching platform manifest is available."
			return r, nil
		}
		r.Manifest = digest
		// Some engines record only the selected child digest locally. An
		// updated index can still reference exactly that same platform image.
		if matchesRepoDigest(ref, digest, platform.RepoDigests) {
			r.Available, r.Status = r.Current, "current"
			return r, nil
		}
		repository := ref
		if i := strings.LastIndex(repository, ":"); i > strings.LastIndex(repository, "/") {
			repository = repository[:i]
		}
		data, err = fetch(ctx, repository+"@"+digest)
		if err != nil {
			r.Message = err.Error()
			return r, nil
		}
		if json.Unmarshal(data, &manifest) != nil {
			r.Message = "Registry returned an invalid platform manifest."
			return r, nil
		}
		if manifest.Digest != "" && manifest.Digest != digest {
			r.Message = "Registry returned a different platform manifest."
			return r, nil
		}
	}
	if !updateDigestPattern.MatchString(manifest.Config.Digest) {
		r.Message = "Registry image identity is unavailable."
		return r, nil
	}
	if !indexed && manifest.Config.Digest != r.Current && configPlatform != nil {
		remote, err := configPlatform(ctx, ref, manifest.Config.Digest)
		if err != nil {
			r.Message = err.Error()
			return r, nil
		}
		manifest.Platform = imagePlatform{OS: remote.OS, Architecture: remote.Architecture, Variant: remote.Variant}
	}
	if manifest.Platform.OS != "" && (manifest.Platform.OS != platform.OS || manifest.Platform.Architecture != platform.Architecture || manifest.Platform.Variant != platform.Variant && !(platform.Architecture == "arm64" && platform.Variant == "" && manifest.Platform.Variant == "v8")) {
		r.Message = "The registry image platform does not match the running image."
		return r, nil
	}
	r.Available = manifest.Config.Digest
	r.Status = "current"
	if r.Current != r.Available {
		r.Status = "available"
	}
	return r, nil
}
