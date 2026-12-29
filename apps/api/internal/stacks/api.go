// Package stacks provides Git-backed drafts, saves and durable Compose deployment jobs.
package stacks

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/deranjer/vigara/apps/api/internal/audit"
	"github.com/deranjer/vigara/apps/api/internal/auth"
	"github.com/deranjer/vigara/apps/api/internal/channel"
	"github.com/deranjer/vigara/apps/api/internal/githubapp"
	"github.com/deranjer/vigara/internal/composesecrets"
	"github.com/deranjer/vigara/internal/placement"
	"github.com/deranjer/vigara/internal/protocol"
	"github.com/deranjer/vigara/internal/stack"
	"github.com/deranjer/vigara/internal/stackgit"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Binding struct {
	AgentID     string                           `json:"agentId"`
	ProjectName string                           `json:"projectName"`
	Directory   string                           `json:"directory,omitempty"`
	DisplayName string                           `json:"displayName,omitempty"`
	Recipients  []composesecrets.RecipientRecord `json:"recipients,omitempty"`
	Imported    bool                             `json:"imported,omitempty"`
}
type Config struct {
	Agents             func() []channel.AgentInfo
	GitHub             *githubapp.Client
	PublicURL          string
	Repository         *stackgit.Repository
	Targets            map[string]Binding
	SOPS               string
	CentralAgeIdentity string
	Pool               *pgxpool.Pool
	Hub                interface {
		Call(context.Context, string, string, any, any) error
	}
	Authz channel.Authorizer
	Audit *audit.Recorder
}
type API struct{ Config }
type draft struct {
	Base    string            `json:"base"`
	Files   map[string]string `json:"files"`
	Version int64             `json:"version"`
}

type draftResponse struct {
	draft
	Digest string `json:"digest,omitempty"`
}

func (d draft) response(id string) draftResponse {
	result := draftResponse{draft: d}
	if d.Files != nil {
		result.Digest = stack.Digest(stack.Snapshot{ID: id, Files: d.Files})
	}
	return result
}

func (d draft) hasChanges(saved stack.Snapshot) bool {
	return d.Files != nil && (len(saved.Files) == 0 || !stack.Equal(d.Files, saved.Files))
}

type deployment struct {
	AgentID    string       `json:"-"`
	ID         string       `json:"id"`
	StackID    string       `json:"stackId"`
	Commit     string       `json:"commit"`
	Digest     string       `json:"digest"`
	Status     string       `json:"status"`
	Stage      string       `json:"stage"`
	Message    string       `json:"message"`
	CreatedAt  time.Time    `json:"createdAt"`
	FinishedAt *time.Time   `json:"finishedAt"`
	Result     stack.Result `json:"result"`
}

// Configuration is service-account controlled; repository credentials never cross the browser API.
func FromEnv() (*stackgit.Repository, map[string]Binding, error) {
	targets := map[string]Binding{}
	if file := os.Getenv("VIGARA_STACK_TARGETS_FILE"); file != "" {
		b, e := os.ReadFile(file)
		if e != nil || json.Unmarshal(b, &targets) != nil {
			return nil, nil, errors.New("invalid stack target configuration")
		}
	}
	for id, t := range targets {
		if !stack.ValidID(id) || t.AgentID == "" || t.ProjectName == "" {
			return nil, nil, errors.New("invalid stack target binding")
		}
	}
	if os.Getenv("VIGARA_STACK_GIT_URL") == "" {
		return nil, targets, nil
	}
	dir := os.Getenv("VIGARA_STACK_GIT_DIR")
	if dir == "" {
		dir = "/var/lib/vigira/stacks.git"
	}
	branch := os.Getenv("VIGARA_STACK_GIT_BRANCH")
	if branch == "" {
		branch = "main"
	}
	return &stackgit.Repository{Directory: dir, Remote: os.Getenv("VIGARA_STACK_GIT_URL"), Branch: branch}, targets, nil
}
func Register(mux *http.ServeMux, c Config) *API {
	if c.CentralAgeIdentity == "" {
		c.CentralAgeIdentity = filepath.Join(importKeyDirectory(c), "editor.age")
	}
	a := &API{c}
	a.registerImageUpdates(mux)
	mux.HandleFunc("POST /api/stacks/imports/discover", a.discoverImports)
	mux.HandleFunc("POST /api/stacks/imports/preview", a.previewImport)
	mux.HandleFunc("POST /api/stacks/imports", a.importExisting)
	mux.HandleFunc("GET /api/stacks/imports/recovery", a.importRecovery)
	mux.HandleFunc("GET /api/stacks", a.list)
	mux.HandleFunc("GET /api/stack-placements", a.getPlacements)
	mux.HandleFunc("PUT /api/stack-placements", a.savePlacements)
	mux.HandleFunc("POST /api/stack-placements/bindings", a.bindProfile)
	mux.HandleFunc("POST /api/stacks", a.create)
	mux.HandleFunc("GET /api/stacks/settings", a.getSettings)
	mux.HandleFunc("POST /api/stacks/settings/github/start", a.startGitHubSetup)
	mux.HandleFunc("GET /api/stacks/settings/github/callback", a.githubRegistrationCallback)
	mux.HandleFunc("GET /api/stacks/settings/github/installed", a.githubInstallationCallback)
	mux.HandleFunc("POST /api/stacks/settings/github/install", a.resumeGitHubInstall)
	mux.HandleFunc("DELETE /api/stacks/settings/github", a.disconnectGitHub)
	mux.HandleFunc("PUT /api/stacks/settings", func(w http.ResponseWriter, r *http.Request) { a.editSettings(w, r, true) })
	mux.HandleFunc("POST /api/stacks/settings/test", func(w http.ResponseWriter, r *http.Request) { a.editSettings(w, r, false) })
	mux.HandleFunc("GET /api/stacks/setup", a.setup)
	mux.HandleFunc("GET /api/stacks/{id}", a.detail)
	mux.HandleFunc("DELETE /api/stacks/{id}", a.remove)
	mux.HandleFunc("GET /api/stacks/{id}/delete-preview", a.removePreview)
	mux.HandleFunc("GET /api/stacks/{id}/history", a.history)
	mux.HandleFunc("PUT /api/stacks/{id}/draft", a.putDraft)
	mux.HandleFunc("DELETE /api/stacks/{id}/draft", a.deleteDraft)
	mux.HandleFunc("POST /api/stacks/{id}/save", a.save)
	mux.HandleFunc("POST /api/stacks/{id}/environment", a.editEnvironment)
	mux.HandleFunc("POST /api/stacks/{id}/environment/reveal", a.revealEnvironment)
	mux.HandleFunc("POST /api/stacks/{id}/environment/generate", a.generateEnvironment)
	mux.HandleFunc("POST /api/stacks/{id}/plan", a.plan)
	mux.HandleFunc("POST /api/stacks/{id}/image-tags", a.imageTags)
	mux.HandleFunc("POST /api/stacks/{id}/deploy", a.deploy)
	mux.HandleFunc("GET /api/stacks/{id}/deployments", a.deployments)
	mux.HandleFunc("GET /api/stacks/{id}/deployed-snapshot", a.deployedSnapshot)
	mux.HandleFunc("POST /api/stacks/{id}/deployments/{job}/reconcile", a.reconcile)
	return a
}
func respond(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 768<<10)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if d.Decode(v) != nil || d.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid request", 400)
		return false
	}
	return true
}
func (a *API) authorize(w http.ResponseWriter, r *http.Request, write bool) (auth.User, bool) {
	// Stack files may contain inline credentials, so editing and reading source both require deploy permission.
	p := auth.PermStacksDeploy
	u, ok := a.Authz.Authorize(w, r, p)
	if !ok {
		return u, false
	}
	if id := r.PathValue("id"); id != "" && !stack.ValidID(id) {
		http.Error(w, "stack not found", 404)
		return u, false
	}
	return u, true
}
func fail(w http.ResponseWriter, e error) {
	var gitError *stackgit.CommandError
	var channelError *protocol.ChannelError
	switch {
	case errors.As(e, &gitError):
		http.Error(w, gitError.Error(), 502)
	case errors.Is(e, stackgit.ErrGit):
		http.Error(w, stackgit.ErrGit.Error(), 502)
	case errors.Is(e, context.DeadlineExceeded):
		http.Error(w, "The stack operation timed out while waiting for Git, the repository lock, database, or device. Check server and device connectivity, then retry.", 504)
	case errors.Is(e, context.Canceled):
		http.Error(w, "The stack operation was canceled before it completed. Refresh the stack to check its current state.", 502)
	case errors.Is(e, channel.ErrAgentOffline):
		http.Error(w, "The target device is offline. Reconnect its agent before retrying the stack operation.", 503)
	case errors.Is(e, channel.ErrAgentDisconnected):
		http.Error(w, "The target device disconnected during the stack operation. Check its connection and current stack state before retrying.", 502)
	case errors.As(e, &channelError):
		http.Error(w, "The target device rejected the stack operation: "+channelError.Error(), 502)
	case errors.Is(e, githubapp.ErrAccess), errors.Is(e, githubapp.ErrUnavailable):
		http.Error(w, e.Error(), 422)
	case errors.Is(e, errPlacementInactive):
		http.Error(w, e.Error(), 409)
	case errors.Is(e, placement.ErrInvalid):
		http.Error(w, e.Error(), 422)
	case errors.Is(e, stackgit.ErrConflict):
		http.Error(w, e.Error(), 409)
	case errors.Is(e, stackgit.ErrNotFound):
		http.Error(w, e.Error(), 404)
	case errors.Is(e, stack.ErrInvalid):
		http.Error(w, e.Error(), 422)
	default:
		http.Error(w, "Could not complete the stack operation. Check Git access and target availability.", 502)
	}
}

// One database advisory lock serializes repository mutations across API replicas.
func (a *API) repoLock(ctx context.Context) (func(), error) {
	for {
		c, e := a.Pool.Acquire(ctx)
		if e != nil {
			return nil, e
		}
		var locked bool
		if e = c.QueryRow(ctx, "SELECT pg_try_advisory_lock(731946281)").Scan(&locked); e != nil {
			// A canceled response may hide a successful acquisition. Closing the
			// session guarantees it cannot return a held lock to the pool.
			closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = c.Conn().Close(closeCtx)
			cancel()
			c.Release()
			return nil, e
		}
		if locked {
			return func() {
				release, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if _, e := c.Exec(release, "SELECT pg_advisory_unlock(731946281)"); e != nil {
					_ = c.Conn().Close(release)
				}
				c.Release()
			}, nil
		}
		// Waiting with an acquired connection can exhaust the pool while the
		// current lock holder still needs a connection for its own queries.
		c.Release()
		timer := time.NewTimer(50 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}
func (a *API) record(ctx context.Context, u auth.User, id, action, outcome string, detail map[string]any) {
	if a.Audit == nil {
		return
	}
	_ = a.Audit.Record(ctx, audit.Event{ActorID: u.ID, ActorName: u.Username, Action: "stack." + action, TargetKind: "stack", TargetID: id, Outcome: outcome, Detail: detail})
}
func (a *API) list(w http.ResponseWriter, r *http.Request) {
	u, ok := a.authorize(w, r, false)
	if !ok {
		return
	}
	ctx, cancel := stackgit.DefaultTimeout(r.Context())
	defer cancel()
	unlock, e := a.repoLock(ctx)
	if e != nil {
		fail(w, e)
		return
	}
	defer func() {
		if unlock != nil {
			unlock()
		}
	}()
	repo, e := a.repository(ctx)
	if e != nil {
		fail(w, e)
		return
	}
	if repo == nil {
		respond(w, 200, map[string]any{"configured": false, "stacks": []any{}, "targets": []any{}})
		return
	}
	items, e := repo.List(ctx)
	if e != nil {
		fail(w, e)
		return
	}
	// Only Git access needs the repository lock. Database summaries must not
	// hold up saves or other readers once the confirmed snapshots are captured.
	unlock()
	unlock = nil
	bindings, e := a.bindings(ctx)
	if e != nil {
		fail(w, e)
		return
	}
	names := map[string]string{}
	rows, e := a.Pool.Query(ctx, "SELECT ai.id::text,d.display_name FROM agent_identities ai JOIN devices d ON d.id=ai.device_id")
	if e != nil {
		fail(w, e)
		return
	}
	for rows.Next() {
		var id, name string
		if e = rows.Scan(&id, &name); e != nil {
			rows.Close()
			fail(w, e)
			return
		}
		names[id] = name
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		fail(w, e)
		return
	}
	seen := map[string]bool{}
	for _, s := range items {
		seen[s.ID] = true
	}
	for id, b := range bindings {
		if !seen[id] && b.Directory != "" {
			items = append(items, stack.Snapshot{ID: id, Files: map[string]string{}})
		}
	}
	ids := make([]string, 0, len(items))
	for _, s := range items {
		ids = append(ids, s.ID)
	}
	latestByStack := map[string]deployment{}
	rows, e = a.Pool.Query(ctx, `SELECT DISTINCT ON (stack_id) stack_id,commit_id,status,created_at,configuration_digest
		FROM stack_deployments WHERE stack_id=ANY($1::text[]) ORDER BY stack_id,created_at DESC,id DESC`, ids)
	if e != nil {
		fail(w, e)
		return
	}
	for rows.Next() {
		var latest deployment
		if e = rows.Scan(&latest.StackID, &latest.Commit, &latest.Status, &latest.CreatedAt, &latest.Digest); e != nil {
			rows.Close()
			fail(w, e)
			return
		}
		latestByStack[latest.StackID] = latest
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		fail(w, e)
		return
	}
	drafts := map[string]draft{}
	rows, e = a.Pool.Query(ctx, "SELECT stack_id,files FROM stack_drafts WHERE stack_id=ANY($1::text[]) AND user_id=$2", ids, u.ID)
	if e != nil {
		fail(w, e)
		return
	}
	for rows.Next() {
		var id string
		var d draft
		if e = rows.Scan(&id, &d.Files); e != nil {
			rows.Close()
			fail(w, e)
			return
		}
		drafts[id] = d
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		fail(w, e)
		return
	}
	summaries := []map[string]any{}
	for _, s := range items {
		m, validation := stack.Validate(s)
		b, assigned := bindings[s.ID]
		name := m.DisplayName
		if name == "" {
			name = b.DisplayName
		}
		if name == "" {
			name = s.ID
		}
		project := m.ProjectName
		if project == "" {
			project = b.ProjectName
		}
		latest := latestByStack[s.ID]
		draftPresent := drafts[s.ID].hasChanges(s)
		summaries = append(summaries, map[string]any{"id": s.ID, "name": name, "projectName": project, "commit": s.Commit, "digest": stack.Digest(s), "valid": validation == nil, "assigned": assigned, "agentId": b.AgentID, "deviceName": names[b.AgentID], "directory": b.Directory, "serviceCount": serviceCount(s, m), "draft": draftPresent, "imported": b.Imported, "deploymentStatus": latest.Status, "deploymentCommit": latest.Commit, "deploymentDigest": latest.Digest, "deploymentAt": latest.CreatedAt})
	}
	sort.Slice(summaries, func(i, j int) bool { return summaries[i]["name"].(string) < summaries[j]["name"].(string) })
	targets := []map[string]string{}
	for id, b := range a.Targets {
		targets = append(targets, map[string]string{"id": id, "projectName": b.ProjectName, "agentId": b.AgentID, "deviceName": names[b.AgentID]})
	}
	sort.Slice(targets, func(i, j int) bool { return targets[i]["id"] < targets[j]["id"] })
	respond(w, 200, map[string]any{"configured": true, "branch": repo.Branch, "stacks": summaries, "targets": targets})
}

func (a *API) detail(w http.ResponseWriter, r *http.Request) {
	u, ok := a.authorize(w, r, false)
	if !ok {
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
	s, e := repo.Read(ctx, r.PathValue("id"), r.URL.Query().Get("commit"))
	if errors.Is(e, stackgit.ErrNotFound) && r.URL.Query().Get("commit") == "" {
		if _, allowed := a.lookupTarget(ctx, r.PathValue("id")); allowed {
			s = stack.Snapshot{ID: r.PathValue("id"), Files: map[string]string{}}
			e = nil
		}
	}
	if e != nil {
		fail(w, e)
		return
	}
	d := draft{}
	e = a.Pool.QueryRow(ctx, "SELECT base_commit,files,version FROM stack_drafts WHERE stack_id=$1 AND user_id=$2", s.ID, u.ID).Scan(&d.Base, &d.Files, &d.Version)
	if e != nil && !errors.Is(e, pgx.ErrNoRows) {
		fail(w, e)
		return
	}
	if d.Version > 0 && r.URL.Query().Get("commit") == "" && !d.hasChanges(s) {
		// Keep the version for the next optimistic write, even when there is nothing to edit.
		d.Base, d.Files = s.Commit, nil
	}
	b, assigned := a.lookupTarget(ctx, s.ID)
	respond(w, 200, map[string]any{"snapshot": s, "draft": d.response(s.ID), "assigned": assigned, "agentId": b.AgentID, "projectName": b.ProjectName, "branch": repo.Branch, "digest": stack.Digest(s)})
}
func (a *API) history(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.authorize(w, r, false); !ok {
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
	h, e := repo.History(ctx, r.PathValue("id"))
	if e != nil {
		fail(w, e)
		return
	}
	respond(w, 200, h)
}
func validDraft(id string, d draft) bool {
	if d.Base != "" && !stack.CommitPattern.MatchString(d.Base) || len(d.Files) == 0 || len(d.Files) > 64 {
		return false
	}
	n := 0
	for p, v := range d.Files {
		if !stack.ValidPath(p) || len(v) > 128<<10 {
			return false
		}
		n += len(p) + len(v)
	}
	return n <= stack.MaxBytes
}
func (a *API) putDraft(w http.ResponseWriter, r *http.Request) {
	u, ok := a.authorize(w, r, true)
	if !ok {
		return
	}
	var d draft
	if !decode(w, r, &d) {
		return
	}
	id := r.PathValue("id")
	if !validDraft(id, d) {
		http.Error(w, "invalid draft", 422)
		return
	}
	// Even incomplete drafts must not persist plaintext dotenv inputs.
	for p := range d.Files {
		if strings.EqualFold(p, ".env") || strings.HasSuffix(strings.ToLower(p), ".env") {
			http.Error(w, "Use the encrypted environment editor for dotenv files.", 422)
			return
		}
	}
	unlock, e := a.repoLock(r.Context())
	if e != nil {
		fail(w, e)
		return
	}
	defer unlock()
	b, _ := json.Marshal(d.Files)
	e = a.Pool.QueryRow(r.Context(), `INSERT INTO stack_drafts(stack_id,user_id,base_commit,files) SELECT $1,$2,$3,$4 WHERE $5::bigint=0
 ON CONFLICT(stack_id,user_id) DO UPDATE SET base_commit=$3,files=$4,version=stack_drafts.version+1,updated_at=now() WHERE stack_drafts.version=$5 RETURNING version`, id, u.ID, d.Base, b, d.Version).Scan(&d.Version)
	// Existing drafts with version > 0 use a separate conditional UPDATE (INSERT SELECT would produce no row).
	if errors.Is(e, pgx.ErrNoRows) && d.Version > 0 {
		e = a.Pool.QueryRow(r.Context(), `UPDATE stack_drafts SET base_commit=$3,files=$4,version=version+1,updated_at=now() WHERE stack_id=$1 AND user_id=$2 AND version=$5 RETURNING version`, id, u.ID, d.Base, b, d.Version).Scan(&d.Version)
	}
	if errors.Is(e, pgx.ErrNoRows) {
		http.Error(w, "Draft changed in another browser tab. Reload before editing.", 409)
		return
	}
	if e != nil {
		fail(w, e)
		return
	}
	respond(w, 200, d.response(id))
}
func (a *API) deleteDraft(w http.ResponseWriter, r *http.Request) {
	u, ok := a.authorize(w, r, true)
	if !ok {
		return
	}
	var q struct {
		Version int64 `json:"version"`
	}
	if !decode(w, r, &q) {
		return
	}
	tag, e := a.Pool.Exec(r.Context(), "DELETE FROM stack_drafts WHERE stack_id=$1 AND user_id=$2 AND version=$3", r.PathValue("id"), u.ID, q.Version)
	if e != nil {
		fail(w, e)
		return
	}
	if tag.RowsAffected() != 1 {
		http.Error(w, "Draft changed. Reload before discarding.", 409)
		return
	}
	respond(w, 200, map[string]bool{"discarded": true})
}
func (a *API) readDraft(ctx context.Context, id, user string, version int64) (stack.Snapshot, error) {
	s := stack.Snapshot{ID: id}
	var b []byte
	var v int64
	e := a.Pool.QueryRow(ctx, "SELECT base_commit,files,version FROM stack_drafts WHERE stack_id=$1 AND user_id=$2", id, user).Scan(&s.Commit, &b, &v)
	if e != nil {
		return s, e
	}
	if version != v {
		return s, stackgit.ErrConflict
	}
	e = json.Unmarshal(b, &s.Files)
	return s, e
}
func (a *API) binding(ctx context.Context, id, project string) (Binding, error) {
	b, ok := a.lookupTarget(ctx, id)
	if !ok || b.ProjectName != project {
		return b, errors.New("stack target not configured")
	}
	_, e := a.Pool.Exec(ctx, "INSERT INTO stack_bindings(stack_id,agent_id,project_name) VALUES($1,$2,$3) ON CONFLICT(stack_id) DO NOTHING", id, b.AgentID, project)
	if e != nil {
		return b, e
	}
	var agent, name string
	e = a.Pool.QueryRow(ctx, "SELECT agent_id::text,project_name FROM stack_bindings WHERE stack_id=$1", id).Scan(&agent, &name)
	if e != nil || agent != b.AgentID || name != project {
		return b, errors.New("stack ownership changed; an explicit fenced transfer is required")
	}
	return b, nil
}
func (a *API) validate(ctx context.Context, s stack.Snapshot) (stack.Plan, error) {
	var plan stack.Plan
	_, _, m, e := placement.ResolveRuntime(s)
	if e != nil {
		return plan, e
	}
	b, e := a.binding(ctx, s.ID, m.ProjectName)
	if e != nil {
		return plan, e
	}
	e = a.Hub.Call(ctx, b.AgentID, protocol.MethodComposeValidate, s, &plan)
	return plan, e
}

// refreshPlan reuses image digests from the latest successful deployment for
// services whose configured source is unchanged. New or edited sources are
// resolved normally by the agent, even if they weren't explicitly selected.
func (a *API) refreshPlan(ctx context.Context, s stack.Snapshot, services []string) (stack.Plan, error) {
	if len(services) == 0 {
		return a.validate(ctx, s)
	}
	var plan stack.Plan
	_, _, m, err := placement.ResolveRuntime(s)
	if err != nil {
		return plan, err
	}
	b, err := a.binding(ctx, s.ID, m.ProjectName)
	if err != nil {
		return plan, err
	}
	var imageBytes, trackingBytes, snapshotBytes []byte
	err = a.Pool.QueryRow(ctx, `SELECT images,tracking,snapshot FROM stack_deployments WHERE stack_id=$1 AND agent_id=$2 AND project_name=$3 AND status='succeeded' ORDER BY created_at DESC LIMIT 1`, s.ID, b.AgentID, m.ProjectName).Scan(&imageBytes, &trackingBytes, &snapshotBytes)
	var images, tracking map[string]string
	if err == nil {
		var deployed stack.Snapshot
		if json.Unmarshal(imageBytes, &images) != nil || json.Unmarshal(trackingBytes, &tracking) != nil || json.Unmarshal(snapshotBytes, &deployed) != nil {
			return plan, stack.ErrInvalid
		}
		tracking = recoverImageTracking(deployed, tracking)
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return plan, err
	}
	selected := make(map[string]bool, len(services))
	for _, service := range services {
		selected[service] = true
	}
	reuse := make(map[string]protocol.ComposeImageReuse)
	for service, image := range images {
		if !selected[service] && tracking[service] != "" {
			reuse[service] = protocol.ComposeImageReuse{Source: tracking[service], Image: image}
		}
	}
	err = a.Hub.Call(ctx, b.AgentID, protocol.MethodComposeRefreshPlan, protocol.ComposeRefreshPlanRequest{Snapshot: s, Reuse: reuse}, &plan)
	if err != nil {
		return plan, err
	}
	for service := range selected {
		if _, ok := plan.Images[service]; !ok {
			return plan, stack.ErrInvalid
		}
	}
	return plan, nil
}

func (a *API) save(w http.ResponseWriter, r *http.Request) {
	u, ok := a.authorize(w, r, true)
	if !ok {
		return
	}
	var q struct {
		Version         int64    `json:"version"`
		RefreshServices []string `json:"refreshServices,omitempty"`
	}
	if !decode(w, r, &q) {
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
	s, e := a.readDraft(ctx, r.PathValue("id"), u.ID, q.Version)
	if e != nil {
		fail(w, e)
		return
	}
	if _, e = a.refreshPlan(ctx, s, q.RefreshServices); e != nil {
		a.record(ctx, u, s.ID, "save", audit.OutcomeFailure, nil)
		fail(w, e)
		return
	}
	saved, e := repo.Save(ctx, s, u.Username)
	if e != nil {
		a.record(ctx, u, s.ID, "save", audit.OutcomeFailure, nil)
		fail(w, e)
		return
	}
	if saved.State == "saved" {
		_, e = a.Pool.Exec(ctx, "DELETE FROM stack_drafts WHERE stack_id=$1 AND user_id=$2 AND version=$3", s.ID, u.ID, q.Version)
		if e != nil {
			fail(w, e)
			return
		}
	}
	outcome := audit.OutcomeSuccess
	if saved.State != "saved" {
		outcome = audit.OutcomeFailure
	}
	a.record(ctx, u, s.ID, "save", outcome, map[string]any{"commit": saved.Commit, "state": saved.State})
	respond(w, 200, saved)
}
func (a *API) plan(w http.ResponseWriter, r *http.Request) {
	u, ok := a.authorize(w, r, true)
	if !ok {
		return
	}
	var q struct {
		Commit          string   `json:"commit"`
		SourcesOnly     bool     `json:"sourcesOnly"`
		RefreshServices []string `json:"refreshServices,omitempty"`
	}
	if !decode(w, r, &q) {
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
	if !stack.CommitPattern.MatchString(q.Commit) {
		http.Error(w, "Select a saved revision.", 422)
		return
	}
	s, e := a.deploymentSnapshot(ctx, repo, r.PathValue("id"), q.Commit, nil)
	if e != nil {
		fail(w, e)
		return
	}
	if q.SourcesOnly {
		_, _, m, err := placement.ResolveRuntime(s)
		if err != nil {
			fail(w, err)
			return
		}
		b, err := a.binding(ctx, s.ID, m.ProjectName)
		if err != nil {
			fail(w, err)
			return
		}
		var sources stack.Plan
		if err = a.Hub.Call(ctx, b.AgentID, protocol.MethodComposeImageSources, s, &sources); err != nil {
			fail(w, err)
			return
		}
		respond(w, http.StatusOK, sources)
		return
	}
	plan, e := a.refreshPlan(ctx, s, q.RefreshServices)
	if e != nil {
		fail(w, e)
		return
	}
	b, ok := a.lookupTarget(ctx, s.ID)
	if !ok || len(plan.Token) != 64 || !validReleaseImages(plan.Images, plan.Services) {
		http.Error(w, "Update the agent to preview immutable image releases.", 409)
		return
	}
	images, _ := json.Marshal(plan.Images)
	tracking, _ := json.Marshal(plan.Tracking)
	_, e = a.Pool.Exec(ctx, `INSERT INTO stack_deployment_previews(stack_id,user_id,token,agent_id,configuration_digest,commit_id,images,tracking) VALUES($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT(stack_id,user_id) DO UPDATE SET token=$3,agent_id=$4,configuration_digest=$5,commit_id=$6,images=$7,tracking=$8,expires_at=now()+interval '15 minutes'`, s.ID, u.ID, plan.Token, b.AgentID, stack.Digest(s), s.Commit, images, tracking)
	if e != nil {
		fail(w, e)
		return
	}
	respond(w, 200, plan)
}
func (a *API) deploy(w http.ResponseWriter, r *http.Request) {
	u, ok := a.authorize(w, r, true)
	if !ok {
		return
	}
	var q struct {
		Commit   string            `json:"commit"`
		Token    string            `json:"token"`
		Pull     bool              `json:"pull"`
		Recreate bool              `json:"recreate"`
		Images   map[string]string `json:"images,omitempty"`
	}
	if !decode(w, r, &q) {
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
	if !stack.CommitPattern.MatchString(q.Commit) || len(q.Token) != 64 {
		http.Error(w, "Review a deployment preview first.", 422)
		return
	}
	s, e := a.deploymentSnapshot(ctx, repo, r.PathValue("id"), q.Commit, nil)
	if e != nil {
		fail(w, e)
		return
	}
	_, _, m, e := placement.ResolveRuntime(s)
	if e != nil {
		fail(w, e)
		return
	}
	b, e := a.binding(ctx, s.ID, m.ProjectName)
	if e != nil {
		fail(w, e)
		return
	}
	// Only a server-recorded preview can authorize immutable image choices.
	var imageBytes, trackingBytes []byte
	e = a.Pool.QueryRow(ctx, `SELECT images,tracking FROM stack_deployment_previews WHERE stack_id=$1 AND user_id=$2 AND token=$3 AND agent_id=$4 AND configuration_digest=$5 AND commit_id=$6 AND expires_at>now()`, s.ID, u.ID, q.Token, b.AgentID, stack.Digest(s), s.Commit).Scan(&imageBytes, &trackingBytes)
	images := map[string]string{}
	if e != nil || json.Unmarshal(imageBytes, &images) != nil || (q.Images != nil && !stack.Equal(q.Images, images)) {
		http.Error(w, "Review a fresh deployment preview before deploying.", 409)
		return
	}
	random := make([]byte, 32)
	if _, e = rand.Read(random); e != nil {
		fail(w, e)
		return
	}
	id := hex.EncodeToString(random)
	raw, _ := json.Marshal(s)
	_, e = a.Pool.Exec(ctx, `INSERT INTO stack_deployments(id,stack_id,agent_id,project_name,actor_id,actor_name,commit_id,configuration_digest,snapshot,plan_token,pull,status,images,tracking,recreate) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,'queued',$12,$13,$14)`, id, s.ID, b.AgentID, m.ProjectName, u.ID, u.Username, s.Commit, stack.Digest(s), raw, q.Token, q.Pull, imageBytes, trackingBytes, q.Recreate)
	if e != nil {
		http.Error(w, "An active or uncertain deployment already exists, or the deployment could not be recorded. Refresh deployment history.", 409)
		return
	}
	a.record(ctx, u, s.ID, "deploy", audit.OutcomeSuccess, map[string]any{"job": id, "commit": s.Commit})
	respond(w, 202, map[string]string{"id": id, "status": "queued"})
}
func (a *API) deployedSnapshot(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.authorize(w, r, false); !ok {
		return
	}
	ctx := r.Context()
	id := r.PathValue("id")
	binding, assigned := a.lookupTarget(ctx, id)
	if !assigned {
		respond(w, 200, nil)
		return
	}
	// Read the source captured at deploy time, even if Git has since moved ahead.
	var snapshot stack.Snapshot
	err := a.Pool.QueryRow(ctx, `SELECT snapshot FROM stack_deployments
		WHERE stack_id=$1 AND agent_id=$2 AND project_name=$3 AND status='succeeded'
		ORDER BY created_at DESC, id DESC LIMIT 1`, id, binding.AgentID, binding.ProjectName).Scan(&snapshot)
	if errors.Is(err, pgx.ErrNoRows) {
		respond(w, 200, nil)
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	snapshot.Placement = nil
	respond(w, 200, snapshot)
}

func (a *API) deployments(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.authorize(w, r, false); !ok {
		return
	}
	items := []deployment{}
	rows, e := a.Pool.Query(r.Context(), `SELECT id,stack_id,commit_id,configuration_digest,status,stage,message,created_at,finished_at,agent_id::text,result FROM stack_deployments WHERE stack_id=$1 ORDER BY created_at DESC LIMIT 30`, r.PathValue("id"))
	if e != nil {
		fail(w, e)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var d deployment
		var rawResult []byte
		if e = rows.Scan(&d.ID, &d.StackID, &d.Commit, &d.Digest, &d.Status, &d.Stage, &d.Message, &d.CreatedAt, &d.FinishedAt, &d.AgentID, &rawResult); e != nil {
			fail(w, e)
			return
		}
		_ = json.Unmarshal(rawResult, &d.Result)
		items = append(items, d)
	}
	if rows.Err() != nil {
		fail(w, rows.Err())
		return
	}
	for i := range items {
		if items[i].Status != "running" {
			continue
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		var result stack.Result
		err := a.Hub.Call(ctx, items[i].AgentID, protocol.MethodComposeStatus, map[string]string{"stackId": items[i].StackID, "jobId": items[i].ID}, &result)
		cancel()
		if err == nil && result.Status == "running" {
			items[i].Stage = result.Stage
			items[i].Message = result.Message
		}
	}
	respond(w, 200, items)
}
func (a *API) reconcile(w http.ResponseWriter, r *http.Request) {
	u, ok := a.authorize(w, r, true)
	if !ok {
		return
	}
	var agent string
	var snapshotBytes, imageBytes []byte
	var token string
	e := a.Pool.QueryRow(r.Context(), "SELECT agent_id::text,snapshot,plan_token,images FROM stack_deployments WHERE id=$1 AND stack_id=$2 AND status='unknown'", r.PathValue("job"), r.PathValue("id")).Scan(&agent, &snapshotBytes, &token, &imageBytes)
	if e != nil {
		http.Error(w, "No uncertain deployment found.", 404)
		return
	}
	var result stack.Result
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	e = a.Hub.Call(ctx, agent, protocol.MethodComposeStatus, map[string]string{"stackId": r.PathValue("id"), "jobId": r.PathValue("job")}, &result)
	if e != nil {
		fail(w, e)
		return
	}
	var captured stack.Snapshot
	images := map[string]string{}
	if json.Unmarshal(snapshotBytes, &captured) != nil || json.Unmarshal(imageBytes, &images) != nil {
		fail(w, stack.ErrInvalid)
		return
	}
	result = correlatedResult(result, captured, r.PathValue("job"), token, images)
	if result.Status == "succeeded" || result.Status == "failed" {
		resultBytes, _ := json.Marshal(result)
		_, e = a.Pool.Exec(ctx, "UPDATE stack_deployments SET status=$2,stage=$3,message=$4,result=$5,finished_at=now() WHERE id=$1 AND status='unknown'", r.PathValue("job"), result.Status, result.Stage, result.Message, resultBytes)
		if e != nil {
			fail(w, e)
			return
		}
	}
	a.record(ctx, u, r.PathValue("id"), "reconcile", audit.OutcomeSuccess, map[string]any{"job": r.PathValue("job"), "status": result.Status})
	respond(w, 200, result)
}

// Run claims durable jobs using SKIP LOCKED. A session advisory lock prevents another
// worker from classifying an executing job as interrupted. Jobs are never auto-replayed.
func (a *API) Run(ctx context.Context) {
	timer := time.NewTicker(2 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			a.tick(ctx)
		}
	}
}
func (a *API) tick(ctx context.Context) {
	c, e := a.Pool.Acquire(ctx)
	if e != nil {
		return
	}
	defer c.Release()
	var locked bool
	if c.QueryRow(ctx, "SELECT pg_try_advisory_lock(731946282)").Scan(&locked) != nil || !locked {
		return
	}
	defer func() {
		release, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, e := c.Exec(release, "SELECT pg_advisory_unlock(731946282)"); e != nil {
			_ = c.Conn().Close(release)
		}
	}()
	_, e = c.Exec(ctx, "UPDATE stack_deployments SET status='unknown',stage='reconcile',message='Server restarted or lost the deployment result. Check device status before another deployment.' WHERE status='running'")
	if e != nil {
		return
	}
	a.reconcileImported(ctx, c)
	var id, agent, token, stackID string
	var raw, imageBytes []byte
	var pull, recreate bool
	unlockPolicy, e := a.updateLock(ctx)
	if e != nil {
		return
	}
	defer func() {
		if unlockPolicy != nil {
			unlockPolicy()
		}
	}()
	var automatic bool
	var policyVersion *int64
	e = c.QueryRow(ctx, `UPDATE stack_deployments SET status='running',stage='validate' WHERE id=(SELECT id FROM stack_deployments WHERE status='queued' ORDER BY created_at LIMIT 1 FOR UPDATE SKIP LOCKED) RETURNING id,agent_id::text,snapshot,plan_token,pull,stack_id,images,automatic,policy_version,recreate`).Scan(&id, &agent, &raw, &token, &pull, &stackID, &imageBytes, &automatic, &policyVersion, &recreate)
	if e != nil {
		return
	}
	var s stack.Snapshot
	images := map[string]string{}
	if json.Unmarshal(raw, &s) != nil || json.Unmarshal(imageBytes, &images) != nil {
		return
	}
	var result stack.Result
	callCtx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	if automatic && !a.automaticImageAllowed(callCtx, s, policyVersion) {
		result = stack.Result{Status: "failed", Stage: "policy", Message: "Automatic update canceled: its policy or maintenance window changed. A future window will use a fresh preview."}
	} else if guard := a.checkCapturedDeployment(callCtx, s, c); guard != nil {
		result = stack.Result{Status: "failed", Stage: "validate", Message: deploymentGuardMessage(guard)}
	} else {
		// The running job is now authorized. Later policy changes affect future
		// jobs, and never interrupt an already dispatched Compose operation.
		unlockPolicy()
		unlockPolicy = nil
		method := protocol.MethodComposeDeploy
		if recreate {
			method = protocol.MethodComposeRecreate
		}
		e = a.Hub.Call(callCtx, agent, method, stack.DeployRequest{Job: stack.Job{ID: id, Snapshot: s, Pull: pull, Recreate: recreate}, Token: token, Images: images}, &result)
		if e == nil {
			result = correlatedResult(result, s, id, token, images)
		}
	}
	cancel()
	if e != nil {
		result = deploymentChannelFailure(e)
	}
	if result.Status != "succeeded" && result.Status != "failed" {
		result.Status = "unknown"
	}
	finish, finishCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer finishCancel()
	resultBytes, _ := json.Marshal(result)
	_, _ = c.Exec(finish, "UPDATE stack_deployments SET status=$2,stage=$3,message=$4,result=$5,finished_at=CASE WHEN $2='unknown' THEN NULL ELSE now() END WHERE id=$1", id, result.Status, result.Stage, result.Message, resultBytes)
}
