package stacks

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"sync"

	"github.com/danielgtaylor/huma/v2"
	"github.com/deranjer/vigara/apps/api/internal/channel"
	"github.com/deranjer/vigara/apps/api/internal/db"
	"github.com/deranjer/vigara/internal/stack"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

type ServiceCatalog struct {
	Complete bool             `json:"complete"`
	Services []CatalogService `json:"services"`
}
type CatalogService struct {
	LaunchFields
	ID         string        `json:"id" format:"uuid"`
	VigaraPath string        `json:"vigaraPath,omitempty"`
	Status     ServiceStatus `json:"status"`
}

type placementKey struct{ agent, project string }

// Successful deployments pin identity while Git moves ahead. Never infer
// runtime state from a job result or container name.
func (a *API) servicePlacements(ctx context.Context) (map[string]placementKey, error) {
	bindings, err := a.bindings(ctx)
	if err != nil {
		return nil, err
	}
	targets := map[string]placementKey{}
	for id, b := range bindings {
		targets[id] = placementKey{b.AgentID, b.ProjectName}
	}
	rows, err := a.Pool.Query(ctx, `SELECT DISTINCT ON (stack_id) stack_id,agent_id::text,project_name
		FROM stack_deployments WHERE status='succeeded' ORDER BY stack_id,created_at DESC,id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var key placementKey
		if err := rows.Scan(&id, &key.agent, &key.project); err != nil {
			return nil, err
		}
		if _, bound := targets[id]; bound {
			targets[id] = key
		}
	}
	return targets, rows.Err()
}

func (a *API) catalog(ctx context.Context, cache *inventoryCache, links bool) (ServiceCatalog, error) {
	result := ServiceCatalog{Services: []CatalogService{}}
	rows, err := db.New(a.Pool).ListPublications(ctx, true)
	if err != nil {
		return result, err
	}
	if len(rows) == 0 {
		result.Complete = true
		return result, nil
	}
	placements, err := a.servicePlacements(ctx)
	if err != nil {
		return result, err
	}
	counts := map[placementKey]int{}
	for _, target := range placements {
		counts[target]++
	}
	byHost := map[string][]int{}
	for i, row := range rows {
		item := CatalogService{LaunchFields: fieldsFor(row), ID: row.ID.String(), Status: ServiceStatus{State: "unknown", Health: "unknown"}}
		if !stack.ValidID(row.StackID) || len(item.validate()) != 0 {
			return result, errors.New("invalid catalog entry")
		}
		if links {
			item.VigaraPath = "#/stacks/" + url.PathEscape(row.StackID)
		}
		target := placements[row.StackID]
		switch {
		case target.agent == "" || target.project == "":
			item.Status.Reason = "unbound"
		case a.Agents == nil:
			item.Status.Reason = "inventory_failed"
		case counts[target] != 1:
			item.Status.Reason = "ambiguous_placement"
		default:
			byHost[target.agent] = append(byHost[target.agent], i)
		}
		result.Services = append(result.Services, item)
	}
	online := map[string]channel.AgentInfo{}
	if a.Agents != nil {
		for _, agent := range a.Agents() {
			online[agent.AgentID] = agent
		}
	}
	var group sync.WaitGroup
	slots := make(chan struct{}, 16)
	for host, indexes := range byHost {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			group.Wait()
			return ServiceCatalog{}, ctx.Err()
		}
		group.Go(func() {
			defer func() { <-slots }()
			o := cache.get(ctx, host, online[host])
			for _, i := range indexes {
				row := rows[i]
				key := runtimeKey{placements[row.StackID].project, row.ComposeService}
				result.Services[i].Status = o.status(key, cache.now())
			}
		})
	}
	group.Wait()
	result.Complete = true
	return result, nil
}

func (a *API) RegisterServices(router chi.Router, api huma.API) {
	const path = "/api/v1/services"
	router.Handle("/api/publications/*", a.PublicationAdmin())
	cache := a.newInventoryCache()
	router.Get(path, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		if !strings.EqualFold(scheme, "Bearer") || !strings.HasPrefix(token, serviceTokenPrefix) || len(token) != len(serviceTokenPrefix)+43 || len(r.Header.Values("Authorization")) != 1 {
			denyCatalog(w)
			return
		}
		hash := sha256.Sum256([]byte(token))
		links, err := db.New(a.Pool).VerifyServiceCredential(r.Context(), hash[:])
		if errors.Is(err, pgx.ErrNoRows) {
			denyCatalog(w)
			return
		}
		if err != nil {
			publicationError(w, err)
			return
		}
		catalog, err := a.catalog(r.Context(), cache, links)
		if err != nil {
			publicationError(w, err)
			return
		}
		respond(w, 200, catalog)
	})

	// Register the exact JSON contract without Huma's automatic $schema field.
	spec := api.OpenAPI()
	if spec.Components.SecuritySchemes == nil {
		spec.Components.SecuritySchemes = map[string]*huma.SecurityScheme{}
	}
	spec.Components.SecuritySchemes["serviceToken"] = &huma.SecurityScheme{Type: "http", Scheme: "bearer", Description: "Dashboard credential scoped to services.read"}
	schema := spec.Components.Schemas.Schema(reflect.TypeFor[ServiceCatalog](), true, "")
	if spec.Paths == nil {
		spec.Paths = map[string]*huma.PathItem{}
	}
	spec.Paths[path] = &huma.PathItem{Get: &huma.Operation{
		OperationID: "listPublishedServices", Method: "GET", Path: path, Summary: "Read the complete published service catalog",
		Security: []map[string][]string{{"serviceToken": {}}},
		Responses: map[string]*huma.Response{
			"200": {Description: "Complete catalog with per-service runtime observations", Content: map[string]*huma.MediaType{"application/json": {Schema: schema}}},
			"401": {Description: "Missing, invalid, expired or revoked credential"},
			"503": {Description: "Catalog unavailable. Do not reconcile removals."},
		},
	}}
}
func denyCatalog(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="services"`)
	http.Error(w, "A valid services.read credential is required.", 401)
}
