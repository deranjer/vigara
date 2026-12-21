package dockerchannel

import (
	"context"
	"encoding/json"
	"net/url"

	"github.com/deranjer/vigara/apps/agent/internal/channel"
	"github.com/deranjer/vigara/apps/agent/internal/dockerapi"
	"github.com/deranjer/vigara/internal/protocol"
)

func registerRegistryCredentials(c *channel.Client) {
	c.Calls[protocol.MethodDockerRegistryCredential] = func(ctx context.Context, raw json.RawMessage) (any, error) {
		u, err := url.Parse(c.ServerURL)
		if err != nil || u.Scheme != "https" {
			return protocol.RegistryCredentialResult{State: "https_required"}, nil
		}
		var p protocol.RegistryCredentialRequest
		if err := decode(raw, &p); err != nil {
			return nil, err
		}
		return dockerapi.ManageRegistryCredential(ctx, p), nil
	}
}
