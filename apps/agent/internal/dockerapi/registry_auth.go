package dockerapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
)

// Resolve against the parsed repository's own registry, not a caller-provided
// authentication endpoint. Docker's default keychain reads the agent account's
// Docker config and credential helpers (including Docker Hub normalization).
func registryPullAuth(ctx context.Context, image string) (string, error) {
	ref, err := name.ParseReference(image)
	if err != nil {
		return "", ErrBadRequest
	}
	auth, err := authn.Resolve(ctx, authn.DefaultKeychain, ref.Context())
	if err != nil {
		return "", errors.New("could not read registry credentials for the agent account")
	}
	cfg, err := auth.Authorization()
	if err != nil || cfg == nil {
		return "", errors.New("could not read registry credentials for the agent account")
	}
	if cfg.Username == "" && cfg.Password == "" && cfg.Auth == "" && cfg.IdentityToken == "" && cfg.RegistryToken == "" {
		return "", nil
	}
	// Docker Engine expects a base64url-encoded AuthConfig; encoding is not
	// encryption. This header is sent only over the configured local engine.
	payload := struct {
		Username      string `json:"username,omitempty"`
		Password      string `json:"password,omitempty"`
		Auth          string `json:"auth,omitempty"`
		IdentityToken string `json:"identitytoken,omitempty"`
		RegistryToken string `json:"registrytoken,omitempty"`
		ServerAddress string `json:"serveraddress"`
	}{cfg.Username, cfg.Password, cfg.Auth, cfg.IdentityToken, cfg.RegistryToken, ref.Context().RegistryStr()}
	data, err := json.Marshal(payload)
	if err != nil {
		return "", errors.New("could not encode registry credentials")
	}
	return base64.URLEncoding.EncodeToString(data), nil
}

func safeRegistryPullError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var api *APIError
	if errors.As(err, &api) {
		switch api.Status {
		case http.StatusUnauthorized, http.StatusForbidden:
			return errors.New("registry denied authenticated pull; check credential validity and package read permission")
		case http.StatusNotFound:
			return errors.New("registry image unavailable or not permitted for the configured credential")
		}
	}
	return errors.New("authenticated registry pull failed; verify image access, credentials and connectivity")
}
