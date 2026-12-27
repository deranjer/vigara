package auth

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"
)

// Reuse the login row so existing password, grant, role and logout revocations
// also delete the device and its replay history.
func (s *Service) rememberDevice(ctx context.Context, session Session, label string) (*UserOutput, error) {
	raw, hash, err := newSessionToken()
	if err != nil {
		return nil, err
	}
	err = s.pool.QueryRow(ctx, `WITH issued AS (
 UPDATE user_sessions SET expires_at=now()+interval '12 hours' WHERE token_hash=$1 AND expires_at>now() RETURNING id,expires_at
 ), saved AS (INSERT INTO device_sessions(session_id,label,refresh_hash) SELECT id,$2,$3 FROM issued)
 SELECT expires_at FROM issued`, hashSessionToken(session.Token), label, hash).Scan(&session.ExpiresAt)
	if err != nil {
		return nil, err
	}
	out := userOutput(session, true)
	out.Renewal = raw
	return out, nil
}

func (s *Service) rotateDevice(ctx context.Context, raw string) (*UserOutput, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	hash := hashSessionToken(raw)
	var id string
	var session Session
	u := &session.User
	err = tx.QueryRow(ctx, `SELECT s.id::text,u.id::text,u.username,u.display_name,u.role
 FROM user_sessions s JOIN device_sessions d ON d.session_id=s.id JOIN users u ON s.user_id=u.id
 WHERE d.refresh_hash=$1 AND d.valid_until>now() AND d.last_used>now()-interval '90 days'
 FOR UPDATE OF s,d`, hash).Scan(&id, &u.ID, &u.Username, &u.DisplayName, &u.Role)
	if errors.Is(err, pgx.ErrNoRows) {
		// A second statement sees the winner of a concurrent rotation.
		if _, err = tx.Exec(ctx, `DELETE FROM user_sessions WHERE id=(SELECT session_id FROM spent_refresh_tokens WHERE token_hash=$1)`, hash); err != nil {
			return nil, err
		}
		if err = tx.Commit(ctx); err != nil {
			return nil, err
		}
		return nil, ErrInvalidCredentials
	}
	if err != nil {
		return nil, err
	}
	token, accessHash, err := newSessionToken()
	if err != nil {
		return nil, err
	}
	renewal, next, err := newSessionToken()
	if err != nil {
		return nil, err
	}
	session.Token = token
	err = tx.QueryRow(ctx, `WITH spent AS (INSERT INTO spent_refresh_tokens VALUES($1,$2)),
 renewed AS (UPDATE device_sessions SET refresh_hash=$3,last_used=now() WHERE session_id=$2 RETURNING valid_until)
 UPDATE user_sessions SET token_hash=$4,expires_at=least(now()+interval '12 hours',(SELECT valid_until FROM renewed))
 WHERE id=$2 RETURNING expires_at`, hash, id, next, accessHash).Scan(&session.ExpiresAt)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	out := userOutput(session, true)
	out.Renewal = renewal
	return out, nil
}

type deviceInfo struct {
	ID         string    `json:"id"`
	Label      string    `json:"label"`
	LastUsed   time.Time `json:"lastUsed"`
	ValidUntil time.Time `json:"validUntil"`
}
type deviceList struct{ Body []deviceInfo }

func registerDevices(api huma.API, s *Service, secure bool) {
	const path = "/api/auth/devices"
	huma.Register(api, huma.Operation{OperationID: "renewDevice", Method: http.MethodPost, Path: "/api/auth/refresh"}, func(ctx context.Context, in *struct {
		Token string `header:"X-Vigara-Renewal" maxLength:"128"`
	}) (*UserOutput, error) { if !secure || in.Token == "" {
		return nil, huma.Error401Unauthorized("Sign in again")
	}; out, err := s.rotateDevice(ctx, in.Token); if errors.Is(err, ErrInvalidCredentials) {
		return nil, huma.Error401Unauthorized("Sign in again")
	}; if err != nil {
		return nil, huma.Error500InternalServerError("Could not renew session")
	}; return out, nil })
	huma.Register(api, huma.Operation{OperationID: "listDevicesForAccount", Method: http.MethodGet, Path: path}, func(ctx context.Context, _ *struct{}) (*deviceList, error) {
		u, _, ok := userFromContext(ctx)
		if !ok {
			return nil, huma.Error401Unauthorized("Login required")
		}
		rows, err := s.pool.Query(ctx, `SELECT d.session_id::text,label,last_used,valid_until FROM device_sessions d JOIN user_sessions s ON s.id=d.session_id WHERE s.user_id=$1 AND valid_until>now() AND last_used>now()-interval '90 days' ORDER BY last_used DESC`, u.ID)
		if err != nil {
			return nil, huma.Error500InternalServerError("Could not list devices")
		}
		items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[deviceInfo])
		if err != nil {
			return nil, huma.Error500InternalServerError("Could not list devices")
		}
		return &deviceList{Body: items}, nil
	})
	huma.Register(api, huma.Operation{OperationID: "forgetDevice", Method: http.MethodDelete, Path: path}, func(ctx context.Context, in *struct {
		ID string `query:"id" required:"true" format:"uuid"`
	}) (*struct{}, error) { u, _, ok := userFromContext(ctx); if !ok {
		return nil, huma.Error401Unauthorized("Login required")
	}; _, err := s.pool.Exec(ctx, `DELETE FROM user_sessions WHERE user_id=$1 AND id=$2 AND id IN (SELECT session_id FROM device_sessions)`, u.ID, in.ID); if err != nil {
		return nil, huma.Error500InternalServerError("Could not remove device")
	}; return &struct{}{}, nil })
}
