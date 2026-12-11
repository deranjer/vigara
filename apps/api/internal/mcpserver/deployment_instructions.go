package mcpserver

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/deranjer/vigara/apps/api/internal/auth"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const maxDeploymentInstructionsLength = 4000

type deploymentInstructionsStore interface {
	load(context.Context) (string, error)
	save(context.Context, string) error
}

type postgresDeploymentInstructions struct{ pool *pgxpool.Pool }

func (s postgresDeploymentInstructions) load(ctx context.Context) (string, error) {
	var text string
	err := s.pool.QueryRow(ctx, `SELECT COALESCE(
		(SELECT instructions FROM mcp_deployment_settings WHERE singleton), '')`).Scan(&text)
	return text, err
}

func (s postgresDeploymentInstructions) save(ctx context.Context, text string) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO mcp_deployment_settings (singleton, instructions)
		VALUES (true, $1) ON CONFLICT (singleton) DO UPDATE SET instructions = EXCLUDED.instructions`, text)
	return err
}

// DeploymentInstructionsHandler reads and saves the instance's Compose guidance.
func DeploymentInstructionsHandler(accounts Accounts, pool *pgxpool.Pool) http.HandlerFunc {
	return deploymentInstructionsHandler(accounts, postgresDeploymentInstructions{pool: pool})
}

func deploymentInstructionsHandler(accounts Accounts, store deploymentInstructionsStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !auth.SameOrigin(r) {
			http.Error(w, "request origin rejected", http.StatusForbidden)
			return
		}
		user, ok := accounts.UserFromRequest(r)
		if !ok {
			http.Error(w, "login required", http.StatusUnauthorized)
			return
		}
		if !user.Can(auth.PermStacksDeploy) {
			http.Error(w, "your role does not allow this action", http.StatusForbidden)
			return
		}

		var text string
		var err error
		switch r.Method {
		case http.MethodGet:
			text, err = store.load(r.Context())
		case http.MethodPut:
			var input struct {
				Instructions *string `json:"instructions"`
			}
			decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
			decoder.DisallowUnknownFields()
			if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF || input.Instructions == nil {
				http.Error(w, "expected deployment instructions as a JSON string", http.StatusBadRequest)
				return
			}
			if utf8.RuneCountInString(*input.Instructions) > maxDeploymentInstructionsLength || strings.ContainsRune(*input.Instructions, 0) {
				http.Error(w, "instructions must contain at most 4,000 characters of text", http.StatusBadRequest)
				return
			}
			text = *input.Instructions
			if strings.TrimSpace(text) == "" {
				text = ""
			}
			err = store.save(r.Context(), text)
		default:
			w.Header().Set("Allow", "GET, PUT")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if err != nil {
			slog.ErrorContext(r.Context(), "could not access MCP deployment instructions", "error", err)
			http.Error(w, "could not access deployment instructions", http.StatusInternalServerError)
			return
		}
		jsonResponse(w, http.StatusOK, map[string]string{"instructions": text})
	}
}

func (h *Handler) addDeploymentInstructions(server *mcp.Server, p principal) {
	if h.deploymentInstructions == nil || !slicesAllow(p, string(auth.PermStacksDeploy)) {
		return
	}
	server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			result, err := next(ctx, method, req)
			if method != "initialize" || err != nil {
				return result, err
			}
			initialization, ok := result.(*mcp.InitializeResult)
			if !ok {
				return result, nil
			}
			text, err := h.deploymentInstructions.load(ctx)
			if err != nil {
				slog.WarnContext(ctx, "could not load MCP deployment instructions", "error", err)
			} else if text != "" {
				initialization.Instructions += "\n\nAdministrator-configured Compose deployment instructions:\n" + text
			}
			return initialization, nil
		}
	})
}
