package stacks

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/deranjer/vigara/apps/api/internal/auth"
	"github.com/deranjer/vigara/apps/api/internal/channel"
	"github.com/deranjer/vigara/apps/api/internal/db"
	"github.com/deranjer/vigara/internal/protocol"
	"github.com/deranjer/vigara/internal/stack"
	"github.com/deranjer/vigara/internal/stackgit"
	"github.com/go-chi/chi/v5"
)

const homepageFixture = `services:
  web:
    image: plex
    labels:
      homepage.name: Plex
      homepage.href: https://plex.example.com
      homepage.icon: plex.svg
      homepage.group: Media
      homepage.description: Movies
      homepage.widget.type: plex
      homepage.widget.password: private-value
      homepage.widget.url: https://private-value.example.com
  db:
    image: postgres
    # homepage.href: https://private-value.example.com
    labels:
      - homepage.name=Database
      - homepage.href=https://${PRIVATE_HOST}/private-value
      - homepage.widget.key=private-value
`

func TestHomepageSafety(t *testing.T) {
	for _, raw := range []string{"", "file:///tmp", "/app", "http://:42", "https://user:private-value@plex", "http://host/?key=private-value", "http://host/#token=private-value", "http://host/token/private-value", "http://host/%24%7Btoken%7D", "https://${HOST}", "https://host:99999"} {
		if safeLaunchURL(raw) {
			t.Errorf("allowed %s", raw)
		}
	}
	for _, raw := range []string{"https://plex.example.com/web/#!/home", "http://[::1]:8080", "https://host"} {
		if !safeLaunchURL(raw) {
			t.Errorf("rejected %s", raw)
		}
	}
	s := stack.Snapshot{ID: "demo", Files: map[string]string{
		"vigara-stack.yaml": "apiVersion: vigara.io/v1\nkind: Stack\nstackId: demo\ndisplayName: Demo\nprojectName: demo\ncompose:\n  files: [compose.yaml, override.yaml]\n  projectDirectory: .\nconfigurationRevisionPolicy: sha256-git-tree-and-placement-inputs-v1\n",
		"compose.yaml":      homepageFixture,
		"override.yaml": `services:
  web:
    labels: ["homepage.name=Home movies"]
  alias:
    labels:
      homepage.widget.password: &pw private-value
      homepage.name: *pw
`}}
	scan := scanHomepage(s)
	b, _ := json.Marshal(scan)
	if strings.Contains(string(b), "private-value") || len(scan.Candidates) != 3 || len(scan.Candidates[0].Errors) == 0 || scan.Candidates[1].URL != "" || len(scan.Candidates[1].Errors) == 0 {
		t.Fatal(string(b))
	}
	web := scan.Candidates[2]
	if web.Name != "Home movies" || web.Icon != "plex" || web.Description != "Movies" || web.WidgetType != "plex" || !slices.Equal(web.Categories, []string{"Media"}) {
		t.Fatal(web)
	}
}

func TestPublicationLifecycle(t *testing.T) {
	a, _, s, agent, hub := imageFixture(t)
	ctx := t.Context()
	s.Files["compose.yaml"] = homepageFixture
	saved, err := a.Repository.Save(ctx, s, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	s.Commit = saved.Commit
	svc := auth.NewService(a.Pool, db.New(a.Pool))
	a.Authz = svc
	for _, role := range []string{"admin", "viewer"} {
		if role == "viewer" {
			if _, err = a.Pool.Exec(ctx, `INSERT INTO users(username,display_name,password_hash,role) VALUES('viewer','Viewer','test','viewer')`); err != nil {
				t.Fatal(err)
			}
		}
		hash := sha256.Sum256([]byte(role))
		if _, err = a.Pool.Exec(ctx, `INSERT INTO user_sessions(user_id,token_hash,expires_at) SELECT id,$1,now()+interval '1 day' FROM users WHERE role=$2`, hash[:], role); err != nil {
			t.Fatal(err)
		}
	}
	a.Agents = func() []channel.AgentInfo { return []channel.AgentInfo{{AgentID: agent}} }
	hub.containers = []protocol.DockerContainerInfo{{Project: "demo", Service: "web", ID: "first", State: "running", Health: "healthy"}}
	router := chi.NewRouter()
	router.Use(svc.WriteGuard)
	a.RegisterServices(router, humachi.New(router, huma.DefaultConfig("Test", "1")))
	stackMux := http.NewServeMux()
	Register(stackMux, a.Config)
	router.Handle("/api/stacks/*", stackMux)
	const catalog = "/api/v1/services"
	const entries = "/api/publications/services"
	const creds = "/api/publications/credentials"
	call := func(want int, method, path, who string, input any, out any) string {
		t.Helper()
		data, _ := json.Marshal(input)
		r := httptest.NewRequest(method, path, bytes.NewReader(data))
		if who == "admin" || who == "viewer" {
			r.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: who})
		} else if who != "" {
			r.Header.Set("Authorization", "Bearer "+who)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		body := w.Body.String()
		if w.Code != want || strings.Contains(body, "private-value") {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, body)
		}
		if out != nil && json.Unmarshal(w.Body.Bytes(), out) != nil {
			t.Fatal(body)
		}
		return body
	}
	if spec := call(200, "GET", "/openapi.json", "", nil, nil); !strings.Contains(spec, catalog) || !strings.Contains(spec, "serviceToken") {
		t.Fatal("missing service contract")
	}
	call(401, "GET", catalog, "admin", nil, nil)
	call(403, "GET", entries, "viewer", nil, nil)
	call(403, "GET", "/api/stacks/demo", "viewer", nil, nil)
	var token struct{ ID, Token string }
	call(200, "POST", creds, "admin", map[string]any{"audience": "Hamara", "days": 30, "showVigaraLink": true}, &token)
	if strings.Contains(call(200, "GET", creds, "admin", nil, nil), token.Token) {
		t.Fatal("credential disclosed")
	}
	call(401, "POST", entries, token.Token, nil, nil)
	call(401, "GET", "/api/stacks/demo", token.Token, nil, nil)
	call(405, "POST", catalog, token.Token, nil, nil)
	checkEmpty := func() {
		t.Helper()
		if body := call(200, "GET", catalog, token.Token, nil, nil); strings.TrimSpace(body) != `{"complete":true,"services":[]}` {
			t.Fatal(body)
		}
	}
	checkEmpty()
	var scans []serviceScan
	call(200, "GET", "/api/publications/scan", "admin", nil, &scans)
	if len(scans) != 1 || len(scans[0].Candidates) != 2 {
		t.Fatal(scans)
	}
	input := publicationInput{LaunchFields: scans[0].Candidates[1].LaunchFields, StackID: "demo", ComposeService: "web", Homepage: true, Published: true}
	var item publication
	unsafe := input
	unsafe.URL = "https://plex.example.com/?key=private-value"
	call(422, "POST", entries, "admin", unsafe, nil)
	unsafe = input
	unsafe.ComposeService = "draft-only"
	call(422, "POST", entries, "admin", unsafe, nil)
	call(200, "POST", entries, "admin", input, &item)
	orig := item.ID
	call(200, "GET", "/api/publications/scan?stackId=demo", "admin", nil, &scans)
	call(409, "POST", entries, "admin", input, nil)
	var result ServiceCatalog
	raw := call(200, "GET", catalog, token.Token, nil, &result)
	if !result.Complete || len(result.Services) != 1 || result.Services[0].ID != orig || result.Services[0].Status.State != "running" || result.Services[0].VigaraPath != "#/stacks/demo" {
		t.Fatal(raw)
	}
	var obj map[string]any
	_ = json.Unmarshal([]byte(raw), &obj)
	allow := func(v any, keys ...string) {
		t.Helper()
		for key := range v.(map[string]any) {
			if !slices.Contains(keys, key) {
				t.Fatal("unexpected field", key)
			}
		}
	}
	allow(obj, "services", "complete")
	entry := obj["services"].([]any)[0].(map[string]any)
	allow(entry, "id", "name", "url", "categories", "icon", "description", "widgetType", "vigaraPath", "status")
	allow(entry["status"], "state", "health", "observedAt", "reason")
	// A credential without stack links still sees the same complete catalog.
	var limited struct{ ID, Token string }
	call(200, "POST", creds, "admin", map[string]any{"audience": "Shared", "days": 30}, &limited)
	withoutLinks := call(200, "GET", catalog, limited.Token, nil, nil)
	if strings.Contains(withoutLinks, "vigaraPath") || !strings.Contains(withoutLinks, orig) {
		t.Fatal(withoutLinks)
	}
	call(200, "DELETE", creds+"/"+limited.ID, "admin", nil, nil)
	// A corrupt catalog must fail the entire read, never silently drop a tile.
	if _, err = a.Pool.Exec(ctx, "UPDATE published_services SET url='invalid' WHERE id=$1", orig); err != nil {
		t.Fatal(err)
	}
	if raw := call(503, "GET", catalog, token.Token, nil, nil); strings.Contains(raw, orig) {
		t.Fatal(raw)
	}
	if _, err = a.Pool.Exec(ctx, "UPDATE published_services SET url=$1 WHERE id=$2", item.URL, orig); err != nil {
		t.Fatal(err)
	}
	path := entries + "/" + orig
	input.UpdatedAt.Time = item.UpdatedAt
	input.UpdatedAt.Valid = true
	input.Name = "Manual title"
	input.Homepage = false
	call(200, "PUT", path, "admin", input, &item)
	call(409, "PUT", path, "admin", input, nil)
	call(200, "GET", "/api/publications/scan", "admin", nil, nil)
	if !strings.Contains(call(200, "GET", catalog, token.Token, nil, nil), "Manual title") {
		t.Fatal("manual changes lost")
	}
	call(200, "POST", path+"/unpublish", "admin", map[string]any{"updatedAt": item.UpdatedAt}, &item)
	checkEmpty()
	input.ComposeService = "db"
	input.UpdatedAt.Time = item.UpdatedAt
	call(200, "PUT", path, "admin", input, &item)
	if item.ID != orig || item.ComposeService != "db" {
		t.Fatal(item)
	}
	current, e := a.Repository.Read(ctx, s.ID, "")
	if e != nil || current.Commit != s.Commit || stack.Digest(current) != stack.Digest(s) || len(hub.deployed) > 0 {
		t.Fatal("publication affected deployment", e)
	}
	var count int
	if err = a.Pool.QueryRow(ctx, `SELECT count(*) FROM stack_deployments`).Scan(&count); err != nil || count != 1 {
		t.Fatal(err, count)
	}
	// Simulate a failure in the database cleanup after a successful Git push.
	exec := func(sql string) {
		t.Helper()
		if _, err := a.Pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE FUNCTION fail_cleanup() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'cleanup unavailable'; END $$;
		CREATE TRIGGER fail_cleanup BEFORE DELETE ON stack_bindings
		FOR EACH ROW EXECUTE FUNCTION fail_cleanup()`)
	remove := func(code int) {
		t.Helper()
		call(code, "DELETE", "/api/stacks/demo", "admin", map[string]any{"confirm": "demo", "skipDevice": true}, nil)
	}
	// If the visibility change cannot commit, Git must still contain the stack.
	exec("ALTER TABLE audit_events ADD CONSTRAINT reject_orphan CHECK (action <> 'service.orphan')")
	remove(503)
	if current, err := a.Repository.Read(ctx, s.ID, ""); err != nil || current.Commit != s.Commit {
		t.Fatalf("Git changed before publication privacy was durable: %v", err)
	}
	if !strings.Contains(call(200, "GET", catalog, token.Token, nil, nil), orig) {
		t.Fatal("failed audit should roll back the visibility change")
	}
	exec("ALTER TABLE audit_events DROP CONSTRAINT reject_orphan")
	remove(502)
	if _, err := a.Repository.Read(ctx, s.ID, ""); !errors.Is(err, stackgit.ErrNotFound) {
		t.Fatalf("expected Git deletion before cleanup failure, got %v", err)
	}
	checkEmpty()
	exec("DROP TRIGGER fail_cleanup ON stack_bindings")
	remove(200)
	checkEmpty()
	if err := a.Pool.QueryRow(ctx, "SELECT count(*) FROM audit_events WHERE action='service.orphan'").Scan(&count); err != nil || count != 1 {
		t.Fatalf("expected one orphan audit event across retries, got %d (%v)", count, err)
	}
	var items []publication
	call(200, "GET", entries, "admin", nil, &items)
	if len(items) != 1 || items[0].Published || !items[0].Orphaned || items[0].ID != orig {
		t.Fatal(items)
	}
	// Recreating the Git stack must not restore the entry, even at the same key.
	s.Commit = ""
	if _, err = a.Repository.Save(ctx, s, "fixture"); err != nil {
		t.Fatal(err)
	}
	checkEmpty()
	input.UpdatedAt.Time = items[0].UpdatedAt
	call(409, "PUT", path, "admin", input, nil)
	input.Rebind = true
	call(200, "PUT", path, "admin", input, &item)
	if item.ID != orig || item.Orphaned || !item.Published {
		t.Fatal(item)
	}
	call(200, "POST", path+"/unpublish", "admin", map[string]any{"updatedAt": item.UpdatedAt}, &item)
	old := token.Token
	call(200, "POST", creds+"/"+token.ID+"/rotate", "admin", map[string]int{"days": 7}, &token)
	call(401, "GET", catalog, old, nil, nil)
	checkEmpty()
	if _, err = a.Pool.Exec(ctx, "UPDATE service_credentials SET expires_at=$1", time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	call(401, "GET", catalog, token.Token, nil, nil)
	call(200, "POST", creds+"/"+token.ID+"/rotate", "admin", map[string]int{"days": 7}, &token)
	checkEmpty()
	call(200, "DELETE", creds+"/"+token.ID, "admin", nil, nil)
	call(401, "GET", catalog, token.Token, nil, nil)
	var audit string
	if err = a.Pool.QueryRow(ctx, `SELECT string_agg(detail::text,' ') FROM audit_events`).Scan(&audit); err != nil || strings.Contains(audit, "private-value") || strings.Contains(audit, "vgs_") || !strings.Contains(audit, "published") {
		t.Fatal(err, audit)
	}
}

func TestCatalogPlacementsAndRecreation(t *testing.T) {
	a, _, _, agent, _ := imageFixture(t)
	ctx := t.Context()
	a.Targets = map[string]Binding{
		"demo":       {AgentID: "other", ProjectName: "saved-ahead"},
		"torrent":    {AgentID: agent, ProjectName: "torrent"},
		"immich":     {AgentID: agent, ProjectName: "photos"},
		"adguard-a":  {AgentID: agent, ProjectName: "dns"},
		"adguard-b":  {AgentID: "other", ProjectName: "dns"},
		"conflict":   {AgentID: "other", ProjectName: "duplicate"},
		"conflict-2": {AgentID: "other", ProjectName: "duplicate"},
		"private":    {AgentID: "hidden", ProjectName: "private"},
	}
	a.Agents = func() []channel.AgentInfo {
		return []channel.AgentInfo{{AgentID: agent}, {AgentID: "other"}, {AgentID: "hidden"}}
	}
	for _, entry := range []struct{ name, stack, service string }{
		{"plex", "demo", "web"}, {"plex-alt", "demo", "web"}, {"immich", "immich", "server"},
		{"qbittorrent", "torrent", "qbittorrent"}, {"gluetun", "torrent", "gluetun"},
		{"dns-a", "adguard-a", "adguard"}, {"dns-b", "adguard-b", "adguard"},
		{"conflict", "conflict", "web"}, {"unbound", "unbound", "web"}, {"private", "private", "web"},
	} {
		if _, err := db.New(a.Pool).CreatePublication(ctx, db.CreatePublicationParams{
			Name: entry.name, StackID: entry.stack, ComposeService: entry.service, Url: "https://" + entry.name + ".example.com", Source: "manual", Categories: []string{}, Published: entry.name != "private",
		}); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	cache := a.newInventoryCache()
	cache.now = func() time.Time { return now }
	var calls atomic.Int32
	var replacement, failed bool
	cache.read = func(ctx context.Context, id string) (protocol.DockerListResult, error) {
		calls.Add(1)
		if id == "other" {
			if failed {
				return protocol.DockerListResult{}, context.DeadlineExceeded
			}
			return protocol.DockerListResult{Containers: []protocol.DockerContainerInfo{{Project: "dns", Service: "adguard", State: "exited"}}}, nil
		}
		if id != agent {
			t.Error("unexpected host", id)
		}
		web := protocol.DockerContainerInfo{ID: "old", Project: "demo", Service: "web", State: "running"}
		if replacement {
			web.ID = "new"
			web.State = "restarting"
		}
		return protocol.DockerListResult{Containers: []protocol.DockerContainerInfo{
			web, {Project: "photos", Service: "server", State: "running"}, {Project: "photos", Service: "postgres", State: "exited"},
			{Project: "torrent", Service: "gluetun", State: "running", Health: "unhealthy"},
			{Project: "torrent", Service: "qbittorrent", State: "running"},
			{Project: "dns", Service: "adguard", State: "running"},
		}}, nil
	}
	read := func() map[string]CatalogService {
		t.Helper()
		catalog, err := a.catalog(ctx, cache, false)
		if err != nil || !catalog.Complete || len(catalog.Services) != 9 {
			t.Fatal(catalog, err)
		}
		items := map[string]CatalogService{}
		for _, service := range catalog.Services {
			if service.VigaraPath != "" || service.Name == "private" {
				t.Fatal(service)
			}
			items[service.Name] = service
		}
		return items
	}
	first := read()
	for name, want := range map[string]string{"plex": "running", "plex-alt": "running", "immich": "running", "dns-a": "running", "dns-b": "stopped", "gluetun": "degraded", "qbittorrent": "running", "unbound": "unknown", "conflict": "unknown"} {
		if first[name].Status.State != want {
			t.Errorf("%s: %+v", name, first[name])
		}
	}
	if first["plex"].ID == first["plex-alt"].ID || first["conflict"].Status.Reason != "ambiguous_placement" {
		t.Fatal(first)
	}
	read()
	if calls.Load() != 2 {
		t.Fatal(calls.Load())
	}
	now = now.Add(31 * time.Second)
	replacement, failed = true, true
	second := read()
	if second["plex"].ID != first["plex"].ID || second["plex"].Status.State != "starting" || second["dns-b"].Status.State != "unknown" || calls.Load() != 4 {
		t.Fatal(second, calls.Load())
	}
}
