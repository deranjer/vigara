package composedeploy

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/deranjer/vigara/apps/agent/internal/dockerapi"
	"github.com/deranjer/vigara/internal/protocol"
	"github.com/deranjer/vigara/internal/stack"
)

func (r *Runner) removeTarget(q protocol.ComposeRemoveRequest) (Target, error) {
	if !stack.ValidID(q.StackID) || !stack.ValidProject(q.ProjectName) {
		return Target{}, stack.ErrInvalid
	}
	t, ok := r.lookup(q.StackID)
	if !ok || t.ProjectName != q.ProjectName {
		return Target{}, errTarget
	}
	return t, nil
}

func (r *Runner) removePreview(ctx context.Context, q protocol.ComposeCleanupRequest) (protocol.ComposeCleanupPreview, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	t, err := r.removeTarget(q.ComposeRemoveRequest)
	if err != nil {
		return protocol.ComposeCleanupPreview{}, err
	}
	docker, err := dockerapi.New(r.DockerHost, nil)
	if err != nil {
		return protocol.ComposeCleanupPreview{}, errCompose
	}
	preview, _, err := r.cleanupInventory(ctx, q, t, docker)
	return preview, err
}

func (r *Runner) cleanupInventory(ctx context.Context, q protocol.ComposeCleanupRequest, t Target, docker *dockerapi.Client) (protocol.ComposeCleanupPreview, map[string]string, error) {
	definitions := r.cleanupVolumeDefinitions(ctx, t, q.Deployed, q.StackID)
	preview, volumes, err := docker.StackStorage(ctx, q.ProjectName, definitions)
	if err != nil {
		return preview, nil, errCompose
	}
	if len(volumes) != 0 {
		identities, _ := json.Marshal(volumes)
		preview.Token = fmt.Sprintf("%x", sha256.Sum256([]byte(q.StackID+"\x00"+q.ProjectName+"\x00"+t.Directory+"\x00"+string(identities))))
	}
	return preview, volumes, nil
}

// Use the deployed revision, preserving volumes if its local Compose inputs
// have changed or cannot be rendered.
func (r *Runner) cleanupVolumeDefinitions(ctx context.Context, t Target, deployed *stack.Snapshot, id string) map[string]dockerapi.ComposeVolumeDefinition {
	if deployed == nil || deployed.ID != id {
		return nil
	}
	_, manifest, err := r.target(*deployed)
	if err != nil {
		return nil
	}
	project, err := os.OpenRoot(t.Directory)
	if err != nil {
		return nil
	}
	defer project.Close()
	for _, path := range manifest.Compose.Files {
		if safeFile(t.Directory, path) != nil || !rootFileMatches(project, path, deployed.Files[path], true) {
			return nil
		}
	}
	dir, args, err := r.workspace(ctx, *deployed, manifest, t.Directory)
	if err != nil {
		return nil
	}
	defer os.RemoveAll(dir)
	data, err := r.command(ctx, dir, append(args, "config", "--format", "json")...)
	var model struct {
		Services map[string]json.RawMessage
		Volumes  map[string]dockerapi.ComposeVolumeDefinition
	}
	if err != nil || json.Unmarshal(data, &model) != nil || len(model.Services) == 0 {
		return nil
	}
	if model.Volumes == nil {
		model.Volumes = map[string]dockerapi.ComposeVolumeDefinition{}
	}
	return model.Volumes
}

func (r *Runner) remove(ctx context.Context, q protocol.ComposeCleanupRequest) (protocol.ComposeCleanupResult, error) {
	var result protocol.ComposeCleanupResult
	r.mu.Lock()
	defer r.mu.Unlock()
	t, err := r.removeTarget(q.ComposeRemoveRequest)
	if err != nil {
		return result, err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	var docker *dockerapi.Client
	var preview protocol.ComposeCleanupPreview
	var volumes map[string]string
	if q.Token != "" {
		docker, err = dockerapi.New(r.DockerHost, nil)
		if err != nil {
			return result, errCompose
		}
		preview, volumes, err = r.cleanupInventory(ctx, q, t, docker)
		if err != nil {
			return result, err
		}
		if preview.Token != q.Token {
			return result, &protocol.ChannelError{Code: protocol.ErrCodeConflict, Message: "The Docker volumes changed. Open the delete preview again before deleting volumes."}
		}
	}
	// Compose resolves this project by labels, without reading deployment inputs.
	empty, err := os.MkdirTemp("", "vigara-compose-down-")
	if err != nil {
		return result, errTarget
	}
	defer os.RemoveAll(empty)
	if _, err = r.command(ctx, empty, "compose", "-p", q.ProjectName, "down", "--remove-orphans", "--timeout", "30"); err != nil {
		return result, err
	}
	for _, name := range preview.Volumes {
		if docker.RemoveStackVolume(ctx, name, volumes[name]) {
			result.RemovedVolumes = append(result.RemovedVolumes, name)
		} else {
			result.KeptVolumes = append(result.KeptVolumes, name)
		}
	}
	result.RecoveryKept = !removeGeneratedRecovery(t.Directory)
	return result, nil
}
