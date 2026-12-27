package stacks

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/deranjer/vigara/apps/api/internal/audit"
	"github.com/deranjer/vigara/apps/api/internal/auth"
	"github.com/deranjer/vigara/apps/api/internal/db"
	"github.com/deranjer/vigara/internal/stack"
	"github.com/deranjer/vigara/internal/stackgit"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

type publication struct {
	LaunchFields
	ID             string    `json:"id"`
	StackID        string    `json:"stackId"`
	ComposeService string    `json:"composeService"`
	Source         string    `json:"source"`
	Published      bool      `json:"published"`
	Orphaned       bool      `json:"orphaned"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

func fieldsFor(row db.PublishedService) LaunchFields {
	return LaunchFields{Name: row.Name, URL: row.Url, Icon: row.Icon, Description: row.Description, Categories: row.Categories, WidgetType: row.WidgetType}
}
func adminEntry(row db.PublishedService) publication {
	return publication{LaunchFields: fieldsFor(row), ID: row.ID.String(), StackID: row.StackID, ComposeService: row.ComposeService, Source: row.Source, Published: row.Published, Orphaned: row.Orphaned, UpdatedAt: row.UpdatedAt.Time}
}

// Keep publication and credential management out of the MCP management mux.
func (a *API) PublicationAdmin() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/publications/services", a.listPublications)
	mux.HandleFunc("GET /api/publications/scan", a.scanPublications)
	mux.HandleFunc("POST /api/publications/services", a.savePublication)
	mux.HandleFunc("PUT /api/publications/services/{service}", a.savePublication)
	mux.HandleFunc("POST /api/publications/services/{service}/unpublish", a.unpublish)
	mux.HandleFunc("GET /api/publications/credentials", a.listCredentials)
	mux.HandleFunc("POST /api/publications/credentials", a.changeCredential)
	mux.HandleFunc("POST /api/publications/credentials/{credential}/rotate", a.changeCredential)
	mux.HandleFunc("DELETE /api/publications/credentials/{credential}", a.changeCredential)
	return mux
}

func publicationError(w http.ResponseWriter, err error) {
	var pe *pgconn.PgError
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		http.Error(w, "The entry was changed or removed. Refresh before continuing.", 409)
	case errors.As(err, &pe) && pe.Code == "23505":
		http.Error(w, "This link or Homepage source already exists. Review the existing entry.", 409)
	default:
		http.Error(w, "Could not access the published services catalog.", 503)
	}
}

func (a *API) listPublications(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.authorize(w, r, false); !ok {
		return
	}
	rows, err := db.New(a.Pool).ListPublications(r.Context(), false)
	if err != nil {
		publicationError(w, err)
		return
	}
	entries := make([]publication, 0, len(rows))
	for _, row := range rows {
		entries = append(entries, adminEntry(row))
	}
	respond(w, 200, entries)
}

func (a *API) scanPublications(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.authorize(w, r, false); !ok {
		return
	}
	id := r.URL.Query().Get("stackId")
	if id != "" && !stack.ValidID(id) {
		http.Error(w, "Invalid stack.", 400)
		return
	}
	ctx, cancel := stackgit.DefaultTimeout(r.Context())
	defer cancel()
	unlock, err := a.repoLock(ctx)
	if err != nil {
		publicationError(w, err)
		return
	}
	defer unlock()
	repo, ok := a.requireRepository(w, ctx)
	if !ok {
		return
	}
	var items []stack.Snapshot
	if id == "" {
		items, err = repo.List(ctx)
	} else {
		var s stack.Snapshot
		s, err = repo.Read(ctx, id, "")
		items = []stack.Snapshot{s}
	}
	if err != nil {
		http.Error(w, "Could not read the saved Compose configuration.", 502)
		return
	}
	scans := make([]serviceScan, 0, len(items))
	for _, s := range items {
		scans = append(scans, scanHomepage(s))
	}
	respond(w, 200, scans)
}

type publicationInput struct {
	LaunchFields
	StackID        string             `json:"stackId"`
	ComposeService string             `json:"composeService"`
	Published      bool               `json:"published"`
	Homepage       bool               `json:"homepage"`
	Rebind         bool               `json:"rebind"`
	UpdatedAt      pgtype.Timestamptz `json:"updatedAt"`
}

func (a *API) savePublication(w http.ResponseWriter, r *http.Request) {
	user, ok := a.authorize(w, r, true)
	if !ok {
		return
	}
	var input publicationInput
	if !decode(w, r, &input) {
		return
	}
	var id pgtype.UUID
	if r.Method == "PUT" && (id.Scan(r.PathValue("service")) != nil || !input.UpdatedAt.Valid) {
		http.Error(w, "Invalid entry or revision.", 400)
		return
	}
	if problems := input.validate(); len(problems) > 0 {
		http.Error(w, strings.Join(problems, " "), 422)
		return
	}
	if !stack.ValidID(input.StackID) {
		http.Error(w, "Invalid stack.", 422)
		return
	}
	ctx, cancel := stackgit.DefaultTimeout(r.Context())
	defer cancel()
	unlock, err := a.repoLock(ctx)
	if err != nil {
		publicationError(w, err)
		return
	}
	defer unlock()
	repo, ok := a.requireRepository(w, ctx)
	if !ok {
		return
	}
	s, err := repo.Read(ctx, input.StackID, "")
	if err != nil {
		http.Error(w, "Could not read the saved stack.", 502)
		return
	}
	scan := scanHomepage(s)
	if !slices.Contains(scan.Keys, input.ComposeService) {
		http.Error(w, "Choose a service from the saved Compose configuration.", 422)
		return
	}
	source := "manual"
	if input.Homepage && !id.Valid {
		if !slices.ContainsFunc(scan.Candidates, func(c candidate) bool { return c.ComposeService == input.ComposeService }) {
			http.Error(w, "The Homepage labels changed. Scan again.", 409)
			return
		}
		source = "homepage:" + input.ComposeService
	}
	a.writePublication(ctx, w, user, func(q *db.Queries) (db.PublishedService, error) {
		if id.Valid {
			return q.UpdatePublication(ctx, db.UpdatePublicationParams{
				ID: id, StackID: input.StackID, ComposeService: input.ComposeService,
				Name: input.Name, Url: input.URL, Icon: input.Icon, Description: input.Description,
				Categories: input.Categories, WidgetType: input.WidgetType, Published: input.Published,
				Rebind: input.Rebind, UpdatedAt: input.UpdatedAt,
			})
		}
		return q.CreatePublication(ctx, db.CreatePublicationParams{
			StackID: input.StackID, ComposeService: input.ComposeService,
			Name: input.Name, Url: input.URL, Icon: input.Icon, Description: input.Description,
			Categories: input.Categories, WidgetType: input.WidgetType, Source: source, Published: input.Published,
		})
	})
}

// Removal of access must work even if the Git remote is unavailable or
// the saved Compose service no longer exists.
func (a *API) unpublish(w http.ResponseWriter, r *http.Request) {
	user, ok := a.authorize(w, r, true)
	if !ok {
		return
	}
	var input struct {
		UpdatedAt pgtype.Timestamptz `json:"updatedAt"`
	}
	if !decode(w, r, &input) {
		return
	}
	var id pgtype.UUID
	if id.Scan(r.PathValue("service")) != nil || !input.UpdatedAt.Valid {
		http.Error(w, "Invalid entry or revision.", 400)
		return
	}
	a.writePublication(r.Context(), w, user, func(q *db.Queries) (db.PublishedService, error) {
		return q.UnpublishService(r.Context(), db.UnpublishServiceParams{ID: id, UpdatedAt: input.UpdatedAt})
	})
}

func (a *API) writePublication(ctx context.Context, w http.ResponseWriter, user auth.User, write func(*db.Queries) (db.PublishedService, error)) {
	tx, err := a.Pool.Begin(ctx)
	if err != nil {
		publicationError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	row, err := write(db.New(tx))
	if err == nil {
		err = audit.RecordTx(ctx, tx, audit.Event{ActorID: user.ID, ActorName: user.Username, Action: "service.save", TargetKind: "service", TargetID: row.ID.String(), Outcome: audit.OutcomeSuccess, Detail: map[string]any{"published": row.Published, "stackId": row.StackID}})
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		publicationError(w, err)
		return
	}
	respond(w, 200, adminEntry(row))
}

func (a *API) listCredentials(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.authorize(w, r, false); !ok {
		return
	}
	rows, err := db.New(a.Pool).ListServiceCredentials(r.Context())
	if err != nil {
		publicationError(w, err)
		return
	}
	if rows == nil {
		rows = []db.ListServiceCredentialsRow{}
	}
	respond(w, 200, rows)
}

const serviceTokenPrefix = "vgs_"

func (a *API) changeCredential(w http.ResponseWriter, r *http.Request) {
	user, ok := a.authorize(w, r, true)
	if !ok {
		return
	}
	var id pgtype.UUID
	if value := r.PathValue("credential"); value != "" && id.Scan(value) != nil {
		http.Error(w, "Invalid credential.", 400)
		return
	}
	var input struct {
		Audience string `json:"audience"`
		ShowLink bool   `json:"showVigaraLink"`
		Days     int    `json:"days"`
	}
	if r.Method != "DELETE" {
		if !decode(w, r, &input) {
			return
		}
		input.Audience = strings.TrimSpace(input.Audience)
		if input.Days < 1 || input.Days > 365 || (!id.Valid && (input.Audience == "" || !plainText(input.Audience, 100))) {
			http.Error(w, "Choose an audience and a lifetime of 1 to 365 days.", 422)
			return
		}
	}
	ctx := r.Context()
	tx, err := a.Pool.Begin(ctx)
	if err != nil {
		publicationError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	result := map[string]string{}
	action := "revoke"
	if r.Method == "DELETE" {
		id, err = q.RevokeServiceCredential(ctx, id)
	} else {
		var secret [32]byte
		rand.Read(secret[:])
		token := serviceTokenPrefix + base64.RawURLEncoding.EncodeToString(secret[:])
		hash := sha256.Sum256([]byte(token))
		expiry := pgtype.Timestamptz{Time: time.Now().UTC().AddDate(0, 0, input.Days), Valid: true}
		if id.Valid {
			action = "rotate"
			id, err = q.RotateServiceCredential(ctx, db.RotateServiceCredentialParams{ID: id, TokenHash: hash[:], ExpiresAt: expiry})
		} else {
			action = "issue"
			id, err = q.IssueServiceCredential(ctx, db.IssueServiceCredentialParams{Audience: input.Audience, TokenHash: hash[:], ExpiresAt: expiry, ShowVigaraLink: input.ShowLink})
		}
		result["token"] = token
	}
	if err == nil {
		err = audit.RecordTx(ctx, tx, audit.Event{ActorID: user.ID, ActorName: user.Username, Action: "service.credential." + action, TargetKind: "service_credential", TargetID: id.String(), Outcome: audit.OutcomeSuccess})
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		publicationError(w, err)
		return
	}
	result["id"] = id.String()
	respond(w, 200, result)
}
