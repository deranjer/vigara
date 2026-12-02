package networkmonitor

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/deranjer/vigara/apps/api/internal/auth"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

const TPLinkMasterKeyVar = "VIGARA_TPLINK_MASTER_KEY"

type tplinkMonitor struct {
	*Service
	credentials cipher.AEAD
}

// RegisterTPLink exposes credential status and enables credential changes and
// telemetry when a dedicated AES-GCM key is configured.
func (s *Service) RegisterTPLink(mux *http.ServeMux, encodedKey string) error {
	monitor := &tplinkMonitor{Service: s}
	if encodedKey != "" {
		key, err := base64.StdEncoding.DecodeString(encodedKey)
		if err != nil || len(key) != 32 {
			return errors.New(TPLinkMasterKeyVar + " must encode exactly 32 bytes in base64")
		}
		defer clear(key)
		block, err := aes.NewCipher(key)
		if err != nil {
			return err
		}
		sealer, err := cipher.NewGCMWithRandomNonce(block)
		if err != nil {
			return err
		}
		monitor.credentials = sealer
		s.tplink = monitor
		mux.HandleFunc("PUT /api/inventory/network/{deviceID}/tplink-credentials", monitor.updateCredential)
		mux.HandleFunc("DELETE /api/inventory/network/{deviceID}/tplink-credentials", monitor.updateCredential)
		mux.HandleFunc("GET /api/inventory/network/{deviceID}/tplink-telemetry", monitor.latest)
		mux.HandleFunc("POST /api/inventory/network/{deviceID}/tplink-test", monitor.refresh)
	}
	mux.HandleFunc("GET /api/inventory/network/{deviceID}/tplink-credentials", monitor.credentialStatus)
	return nil
}

func (s *tplinkMonitor) authorize(w http.ResponseWriter, r *http.Request) (string, bool) {
	w.Header().Set("Cache-Control", "no-store")
	if !auth.SameOrigin(r) {
		http.Error(w, "request origin rejected", http.StatusForbidden)
		return "", false
	}
	user, ok := s.auth.UserFromRequest(r)
	if !ok {
		http.Error(w, "login required", http.StatusUnauthorized)
		return "", false
	}
	if user.Role != auth.RoleAdmin {
		http.Error(w, "administrator access required", http.StatusForbidden)
		return "", false
	}
	deviceID := r.PathValue("deviceID")
	var id pgtype.UUID
	if len(deviceID) != 36 || id.Scan(deviceID) != nil || !id.Valid {
		http.Error(w, "invalid device ID", http.StatusBadRequest)
		return "", false
	}
	return strings.ToLower(deviceID), true
}

func (s *tplinkMonitor) credentialStatus(w http.ResponseWriter, r *http.Request) {
	deviceID, ok := s.authorize(w, r)
	if !ok {
		return
	}
	var saved bool
	err := s.pool.QueryRow(r.Context(), `SELECT tplink_credential IS NOT NULL FROM network_monitors WHERE device_id=$1`, deviceID).Scan(&saved)
	if credentialError(w, err) {
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(struct {
		Configured bool `json:"configured"`
		Saved      bool `json:"saved"`
	}{Configured: s.credentials != nil, Saved: saved})
}

func (s *tplinkMonitor) updateCredential(w http.ResponseWriter, r *http.Request) {
	deviceID, ok := s.authorize(w, r)
	if !ok {
		return
	}
	var password []byte
	if r.Method == http.MethodPut {
		var input struct {
			Password string `json:"password"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF || len(input.Password) == 0 || len(input.Password) > 125 {
			http.Error(w, "enter the local router password", http.StatusBadRequest)
			return
		}
		password = []byte(input.Password)
		defer clear(password)
	}
	ctx := r.Context()
	tx, err := s.pool.Begin(ctx)
	if credentialError(w, err) {
		return
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	var address string
	var port int
	err = tx.QueryRow(ctx, `SELECT host(address),port FROM network_monitors WHERE device_id=$1 FOR UPDATE`, deviceID).Scan(&address, &port)
	if credentialError(w, err) {
		return
	}
	var sealed []byte
	if password != nil {
		sealed = s.credentials.Seal(nil, nil, password, credentialContext(deviceID, address, port))
	}
	if _, err = tx.Exec(ctx, `UPDATE network_monitors SET tplink_credential=$2,
		tplink_due_at=CASE WHEN $2::bytea IS NULL THEN NULL ELSE now() END,
		tplink_snapshot_at=CASE WHEN $2::bytea IS NULL THEN NULL ELSE tplink_snapshot_at END,
		tplink_snapshot=CASE WHEN $2::bytea IS NULL THEN NULL ELSE tplink_snapshot END,
		tplink_issue='' WHERE device_id=$1`, deviceID, sealed); credentialError(w, err) {
		return
	}
	if !credentialError(w, tx.Commit(ctx)) {
		w.WriteHeader(http.StatusNoContent)
	}
}

func credentialError(w http.ResponseWriter, err error) bool {
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "network monitor not found", http.StatusNotFound)
	} else if err != nil {
		http.Error(w, "could not access the saved router password", http.StatusInternalServerError)
	}
	return err != nil
}

func credentialContext(deviceID, address string, port int) []byte {
	return []byte("vigara/tplink/" + deviceID + "/" + net.JoinHostPort(address, strconv.Itoa(port)))
}
