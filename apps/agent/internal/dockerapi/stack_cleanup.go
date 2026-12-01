package dockerapi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/deranjer/vigara/internal/protocol"
)

type ComposeVolumeDefinition struct {
	Name     string `json:"name"`
	External bool   `json:"external"`
}

// StackStorage combines live mounts with the deployed Compose volume definitions.
// A nil definition map means ownership could not be checked.
func (c *Client) StackStorage(ctx context.Context, project string, definitions map[string]ComposeVolumeDefinition) (protocol.ComposeCleanupPreview, map[string]string, error) {
	var preview protocol.ComposeCleanupPreview
	uses, err := c.uses(ctx)
	if err != nil {
		return preview, nil, err
	}
	stackVolumes, sharedVolumes, bindPaths := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, use := range uses {
		if use.project == project {
			for _, path := range use.binds {
				bindPaths[path] = true
			}
			for _, name := range use.volumes {
				stackVolumes[name] = true
			}
		} else {
			for _, name := range use.volumes {
				sharedVolumes[name] = true
			}
		}
	}
	for path := range bindPaths {
		preview.BindPaths = append(preview.BindPaths, path)
	}
	slices.Sort(preview.BindPaths)

	var raw struct{ Volumes []volumeJSON }
	if err := c.getJSON(ctx, "/volumes", nil, maxListBytes, &raw); err != nil {
		return preview, nil, err
	}
	external := make(map[string]bool)
	for _, definition := range definitions {
		if definition.External {
			external[definition.Name] = true
		}
	}
	eligible := make(map[string]string)
	for _, volume := range raw.Volumes {
		key := volume.Labels["com.docker.compose.volume"]
		projectLabel := volume.Labels["com.docker.compose.project"]
		definition, declared := definitions[key]
		owned := projectLabel == project && key != "" && declared && definition.Name == volume.Name
		_, anonymous := volume.Labels["com.docker.volume.anonymous"]
		mountedAnonymous := anonymous && projectLabel == "" && stackVolumes[volume.Name]
		if definitions != nil && (owned || mountedAnonymous) && !external[volume.Name] && !sharedVolumes[volume.Name] &&
			volume.Driver == "local" && volume.Scope == "local" && len(volume.Options) == 0 && volume.CreatedAt != "" &&
			protocol.ValidResourceRef(protocol.KindVolume, volume.Name) {
			preview.Volumes = append(preview.Volumes, volume.Name)
			eligible[volume.Name] = volumeIdentity(volume)
		} else if stackVolumes[volume.Name] || projectLabel == project || external[volume.Name] {
			preview.Kept = append(preview.Kept, volume.Name)
		}
	}
	slices.Sort(preview.Volumes)
	slices.Sort(preview.Kept)
	return preview, eligible, nil
}

func volumeIdentity(volume volumeJSON) string {
	data, _ := json.Marshal(volume)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

// RemoveStackVolume rechecks the reviewed volume identity and relies on Docker's
// non-forced delete to refuse volumes referenced by any remaining container.
func (c *Client) RemoveStackVolume(ctx context.Context, name, identity string) bool {
	var current volumeJSON
	if err := c.getJSON(ctx, resourcePath(protocol.KindVolume, name), nil, maxListBytes, &current); err != nil {
		return errors.Is(err, ErrNotFound)
	}
	if volumeIdentity(current) != identity {
		return false
	}
	_, err := c.RemoveResource(ctx, protocol.DockerResourceParams{Kind: protocol.KindVolume, ID: name})
	return err == nil || errors.Is(err, ErrNotFound)
}
