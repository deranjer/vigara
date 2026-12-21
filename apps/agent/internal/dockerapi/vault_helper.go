package dockerapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
)

// ServeRegistryHelper implements only Docker's read-only credential-helper
// operation. It is invoked as a separate local process, never over RPC.
func ServeRegistryHelper(args []string, stdin io.Reader, stdout io.Writer) error {
	if len(args) != 1 || args[0] != "get" {
		return errRegistryVault
	}
	v := currentRegistryVault()
	if v == nil {
		return errRegistryVault
	}
	input, err := io.ReadAll(io.LimitReader(stdin, 2049))
	if err != nil || len(input) > 2048 {
		return errRegistryVault
	}
	registry := canonicalRegistry(strings.TrimSpace(string(input)))
	if registry == "" {
		return errors.New("credentials not found in native keychain")
	}
	var username, secret string
	if record, err := v.read(registry); err == nil {
		username, secret = record.Username, record.Token
	} else {
		if !errors.Is(err, os.ErrNotExist) {
			return errRegistryVault
		}
		// The helper is a separate process, so restoring the original config
		// cannot race with the agent's other operations.
		if err := os.Setenv("DOCKER_CONFIG", v.Original); err != nil {
			return errRegistryVault
		}
		ref, err := name.ParseReference(registry + "/vigara/credential:latest")
		if err != nil {
			return errRegistryVault
		}
		auth, err := authn.Resolve(context.Background(), authn.DefaultKeychain, ref.Context())
		if err != nil {
			return errRegistryVault
		}
		cfg, err := auth.Authorization()
		if err != nil || cfg == nil {
			return errRegistryVault
		}
		username, secret = cfg.Username, cfg.Password
		if cfg.IdentityToken != "" {
			username, secret = "<token>", cfg.IdentityToken
		}
	}
	if username == "" || secret == "" {
		return errors.New("credentials not found in native keychain")
	}
	return json.NewEncoder(stdout).Encode(struct{ Username, Secret string }{username, secret})
}
