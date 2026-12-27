package stacks

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/deranjer/vigara/apps/api/internal/audit"
	"github.com/deranjer/vigara/apps/api/internal/db"
	"github.com/deranjer/vigara/internal/protocol"
	"github.com/deranjer/vigara/internal/stack"
	"github.com/deranjer/vigara/internal/stackgit"
	"github.com/jackc/pgx/v5"
)

func (a *API) cleanupRequest(ctx context.Context, id string, b Binding) (protocol.ComposeCleanupRequest, error) {
	q := protocol.ComposeCleanupRequest{ComposeRemoveRequest: protocol.ComposeRemoveRequest{StackID: id, ProjectName: b.ProjectName}}
	var snapshot stack.Snapshot
	var status string
	err := a.Pool.QueryRow(ctx, `SELECT snapshot,status FROM stack_deployments
		WHERE stack_id=$1 AND agent_id=$2 AND project_name=$3
		ORDER BY created_at DESC, id DESC LIMIT 1`, id, b.AgentID, b.ProjectName).Scan(&snapshot, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return q, nil
	}
	if err == nil && status == "succeeded" {
		q.Deployed = &snapshot
	}
	return q, err
}

func (a *API) removePreview(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.authorize(w, r, true); !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	id := r.PathValue("id")
	b, bound := a.lookupTarget(ctx, id)
	if !bound {
		respond(w, 200, protocol.ComposeCleanupPreview{})
		return
	}
	q, err := a.cleanupRequest(ctx, id, b)
	if err != nil {
		fail(w, err)
		return
	}
	var preview protocol.ComposeCleanupPreview
	if err = a.Hub.Call(ctx, b.AgentID, protocol.MethodComposeRemovePreview, q, &preview); err != nil {
		var channelErr *protocol.ChannelError
		if errors.As(err, &channelErr) && channelErr.Code == protocol.ErrCodeUnknownMethod {
			http.Error(w, "Update the agent to preview device cleanup.", http.StatusConflict)
			return
		}
		fail(w, err)
		return
	}
	if preview.Token != "" {
		preview.Token = b.AgentID + ":" + preview.Token
	}
	respond(w, 200, preview)
}

// remove tears down the workload before deleting the Git and database records.
func (a *API) remove(w http.ResponseWriter, r *http.Request) {
	u, ok := a.authorize(w, r, true)
	if !ok {
		return
	}
	var q struct {
		Confirm string `json:"confirm"`
		// SkipDevice forgets the stack without stopping containers, for a device
		// that is gone or permanently offline.
		SkipDevice  bool   `json:"skipDevice"`
		VolumeToken string `json:"volumeToken,omitempty"`
	}
	if !decode(w, r, &q) {
		return
	}
	id := r.PathValue("id")
	if q.Confirm != id {
		http.Error(w, "Type the stack ID to confirm deletion.", 422)
		return
	}
	if q.VolumeToken != "" && q.SkipDevice {
		http.Error(w, "Volume cleanup requires a connected device.", 422)
		return
	}
	ctx, cancel := stackgit.DefaultTimeout(r.Context())
	defer cancel()
	unlock, e := a.repoLock(ctx)
	if e != nil {
		fail(w, e)
		return
	}
	defer unlock()
	repo, ok := a.requireRepository(w, ctx)
	if !ok {
		return
	}
	var active bool
	if e = a.Pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM stack_deployments WHERE stack_id=$1 AND status IN ('queued','running','unknown'))", id).Scan(&active); e != nil {
		fail(w, e)
		return
	}
	if active {
		http.Error(w, "A deployment is still active or needs reconciling. Resolve it before deleting this stack.", 409)
		return
	}
	b, bound := a.lookupTarget(ctx, id)
	previewAgent, token, hasToken := strings.Cut(q.VolumeToken, ":")
	if q.VolumeToken != "" && (!bound || !hasToken || previewAgent != b.AgentID || token == "") {
		http.Error(w, "The stack's device assignment changed. Open the delete preview again.", 409)
		return
	}
	var cleanup protocol.ComposeCleanupResult
	if bound && !q.SkipDevice {
		if q.VolumeToken == "" {
			e = a.Hub.Call(ctx, b.AgentID, protocol.MethodComposeRemove, protocol.ComposeRemoveRequest{StackID: id, ProjectName: b.ProjectName}, &cleanup)
		} else {
			var deviceRequest protocol.ComposeCleanupRequest
			deviceRequest, e = a.cleanupRequest(ctx, id, b)
			if e == nil {
				deviceRequest.Token = token
				e = a.Hub.Call(ctx, b.AgentID, protocol.MethodComposeRemoveVolumes, deviceRequest, &cleanup)
			}
		}
		if e != nil {
			a.record(ctx, u, id, "delete", audit.OutcomeFailure, map[string]any{"stage": "device"})
			fail(w, e)
			return
		}
	}
	// Publication writes and deletion share repoLock. Commit visibility before
	// the Git push: even an unconfirmed push may have deleted the stack.
	// Retries skip existing orphans and never republish them automatically.
	e = pgx.BeginFunc(ctx, a.Pool, func(tx pgx.Tx) error {
		orphaned, err := db.New(tx).OrphanServices(ctx, id)
		if err != nil || orphaned == 0 {
			return err
		}
		return audit.RecordTx(ctx, tx, audit.Event{
			ActorID: u.ID, ActorName: u.Username, Action: "service.orphan",
			TargetKind: "stack", TargetID: id, Outcome: audit.OutcomeSuccess,
			Detail: map[string]any{"count": orphaned},
		})
	})
	if e != nil {
		a.record(ctx, u, id, "delete", audit.OutcomeFailure, map[string]any{"stage": "publications"})
		http.Error(w, "Could not confirm that services are private. Git deletion was skipped. Check device cleanup and retry.", 503)
		return
	}
	saved, e := repo.Remove(ctx, id, u.Username)
	if e != nil {
		a.record(ctx, u, id, "delete", audit.OutcomeFailure, map[string]any{"stage": "git"})
		fail(w, e)
		return
	}
	if saved.State != "saved" {
		a.record(ctx, u, id, "delete", audit.OutcomeFailure, map[string]any{"stage": "git", "state": saved.State})
		http.Error(w, "Git has not confirmed the deletion. Services remain private. Device cleanup may already have run. Reopen Delete to review the current state and retry.", 502)
		return
	}
	e = pgx.BeginFunc(ctx, a.Pool, func(tx pgx.Tx) error {
		for _, statement := range []string{
			"DELETE FROM stack_deployment_previews WHERE stack_id=$1",
			"DELETE FROM stack_drafts WHERE stack_id=$1",
			"DELETE FROM stack_deployments WHERE stack_id=$1",
			"DELETE FROM stack_bindings WHERE stack_id=$1",
		} {
			if _, err := tx.Exec(ctx, statement, id); err != nil {
				return err
			}
		}
		return nil
	})
	if e != nil {
		a.record(ctx, u, id, "delete", audit.OutcomeFailure, map[string]any{"stage": "database"})
		http.Error(w, "Git deletion succeeded and services are private. Retry deletion with device cleanup skipped to finish removing the database records.", 502)
		return
	}
	a.record(ctx, u, id, "delete", audit.OutcomeSuccess, map[string]any{
		"commit": saved.Commit, "skipDevice": q.SkipDevice, "cleanup": cleanup,
	})
	respond(w, 200, map[string]any{"deleted": true, "commit": saved.Commit, "cleanup": cleanup})
}
