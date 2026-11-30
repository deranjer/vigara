package snmpmonitor

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/deranjer/vigara/apps/api/internal/auth"
	"github.com/deranjer/vigara/apps/api/internal/telemetry"
	"github.com/deranjer/vigara/internal/protocol"
	"github.com/deranjer/vigara/internal/synology"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

const MasterKeyVar = "VIGIRA_SNMP_MASTER_KEY"
const pollInterval = time.Minute
const maxMonitors = 64

type Service struct {
	pool *pgxpool.Pool
	auth *auth.Service
	key  cipher.AEAD
}

func New(pool *pgxpool.Pool, authService *auth.Service, encodedKey string) (*Service, error) {
	service := &Service{pool: pool, auth: authService}
	if encodedKey == "" {
		return service, nil
	}
	key, err := base64.StdEncoding.DecodeString(encodedKey)
	if err != nil || len(key) != 32 {
		return nil, errors.New(MasterKeyVar + " must encode exactly 32 bytes in base64")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	service.key, err = cipher.NewGCM(block)
	return service, err
}

func (s *Service) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/inventory/synology", s.save)
	mux.HandleFunc("PUT /api/inventory/synology/{deviceID}", s.save)
}

type monitorInput struct {
	Name      string `json:"name"`
	Address   string `json:"address"`
	Community string `json:"community"`
}

func (input *monitorInput) validate(creating bool) error {
	input.Name = strings.TrimSpace(input.Name)
	if input.Name == "" || len(input.Name) > 128 {
		return errors.New("enter a device name of at most 128 bytes")
	}
	address, err := netip.ParseAddr(strings.TrimSpace(input.Address))
	if err != nil || address.Zone() != "" || !address.Unmap().IsPrivate() {
		return errors.New("enter a private IPv4 or IPv6 address for the NAS")
	}
	input.Address = address.Unmap().String()
	if !creating && input.Community == "" {
		return nil
	}
	if len(input.Community) == 0 || len(input.Community) > 64 {
		return errors.New("enter a community of 1 to 64 characters")
	}
	for _, ch := range input.Community {
		if ch < '!' || ch > '~' || strings.ContainsRune("\\\"'", ch) {
			return errors.New("the community must use printable ASCII without quotes, spaces, or backslashes")
		}
	}
	return nil
}

func (s *Service) seal(deviceID, address, community string) ([]byte, error) {
	nonce := make([]byte, s.key.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return s.key.Seal(nonce, nonce, []byte(community), []byte(deviceID+"/"+address)), nil
}

func (s *Service) open(deviceID, address string, sealed []byte) (string, error) {
	n := s.key.NonceSize()
	if len(sealed) < n {
		return "", errors.New("invalid SNMP credential")
	}
	community, err := s.key.Open(nil, sealed[:n], sealed[n:], []byte(deviceID+"/"+address))
	return string(community), err
}

func (s *Service) save(w http.ResponseWriter, r *http.Request) {
	if !auth.SameOrigin(r) {
		http.Error(w, "request origin rejected", http.StatusForbidden)
		return
	}
	actor, ok := s.auth.UserFromRequest(r)
	if !ok {
		http.Error(w, "login required", http.StatusUnauthorized)
		return
	}
	if actor.Role != auth.RoleAdmin {
		http.Error(w, "administrator access required", http.StatusForbidden)
		return
	}
	if s.key == nil {
		http.Error(w, "Set "+MasterKeyVar+" on the Vigara server to configure SNMP monitoring.", http.StatusServiceUnavailable)
		return
	}
	var input monitorInput
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid monitor configuration", http.StatusBadRequest)
		return
	}
	creating := r.Method == http.MethodPost
	if err := input.validate(creating); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	deviceID := r.PathValue("deviceID")
	if !creating {
		var id pgtype.UUID
		if len(deviceID) != 36 || id.Scan(deviceID) != nil {
			http.Error(w, "invalid device ID", http.StatusBadRequest)
			return
		}
	}
	ctx := r.Context()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		http.Error(w, "could not save SNMP monitor", http.StatusInternalServerError)
		return
	}
	defer tx.Rollback(ctx)
	if creating {
		if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(160001)`); err != nil {
			http.Error(w, "could not save SNMP monitor", http.StatusInternalServerError)
			return
		}
		var count int
		if err = tx.QueryRow(ctx, `SELECT count(*) FROM synology_monitors`).Scan(&count); err != nil {
			http.Error(w, "could not save SNMP monitor", http.StatusInternalServerError)
			return
		}
		if count >= maxMonitors {
			http.Error(w, "the server supports up to 64 Synology monitors", http.StatusConflict)
			return
		}
		err = tx.QueryRow(ctx, `INSERT INTO devices(display_name) VALUES($1) RETURNING id::text`, input.Name).Scan(&deviceID)
	} else {
		var existingAddress string
		err = tx.QueryRow(ctx, `SELECT host(m.address) FROM devices d JOIN synology_monitors m ON m.device_id=d.id WHERE d.id=$1 FOR UPDATE OF d`, deviceID).Scan(&existingAddress)
		if errors.Is(err, pgx.ErrNoRows) {
			http.Error(w, "SNMP monitor not found", http.StatusNotFound)
			return
		}
		if err == nil && existingAddress != input.Address && input.Community == "" {
			http.Error(w, "enter the SNMP community when changing the NAS address", http.StatusBadRequest)
			return
		}
		if err == nil {
			_, err = tx.Exec(ctx, `UPDATE devices SET display_name=$2 WHERE id=$1`, deviceID, input.Name)
		}
	}
	var sealed []byte
	if err == nil && input.Community != "" {
		sealed, err = s.seal(deviceID, input.Address, input.Community)
	}
	if err == nil && creating {
		_, err = tx.Exec(ctx, `INSERT INTO synology_monitors(device_id,address,community) VALUES($1,$2::text::inet,$3)`, deviceID, input.Address, sealed)
		if err == nil {
			_, err = tx.Exec(ctx, `INSERT INTO telemetry_sources(id,monitor_id) VALUES($1,$1)`, deviceID)
		}
	} else if err == nil && sealed != nil {
		_, err = tx.Exec(ctx, `UPDATE synology_monitors SET address=$2::text::inet,community=$3,next_poll_at=now() WHERE device_id=$1`, deviceID, input.Address, sealed)
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.ConstraintName == "synology_monitors_address_key" {
		http.Error(w, "this NAS address is already monitored", http.StatusConflict)
		return
	}
	action := "device.snmp.update"
	if creating {
		action = "device.snmp.create"
	}
	if err == nil {
		_, err = tx.Exec(ctx, `INSERT INTO audit_events(actor_user_id,actor_name,action,target_kind,target_id,outcome,detail)
            VALUES($1,$2,$3,'device',$4,'success','{}')`, actor.ID, actor.Username, action, deviceID)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		http.Error(w, "could not save SNMP monitor", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if creating {
		w.WriteHeader(http.StatusCreated)
	}
	_ = json.NewEncoder(w).Encode(struct {
		ID string `json:"id"`
	}{ID: deviceID})
}

func (s *Service) Run(ctx context.Context, logger *slog.Logger) {
	if s.key == nil {
		return
	}
	for range 2 {
		go s.runWorker(ctx, logger)
	}
	s.runWorker(ctx, logger)
}

func (s *Service) runWorker(ctx context.Context, logger *slog.Logger) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		polled, err := s.pollNext(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			logger.Warn("Synology polling worker could not record a result")
		}
		if polled && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) pollNext(ctx context.Context) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	// Serialize polling with monitor edits and device deletion. Other workers
	// can still claim a different device while this poll is in progress.
	var deviceID string
	err = tx.QueryRow(ctx, `SELECT d.id::text FROM synology_monitors m JOIN devices d ON d.id=m.device_id
        WHERE m.next_poll_at <= now() ORDER BY m.next_poll_at,d.id FOR UPDATE OF d SKIP LOCKED LIMIT 1`).Scan(&deviceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var address string
	var sealed []byte
	err = tx.QueryRow(ctx, `SELECT host(address),community FROM synology_monitors WHERE device_id=$1 AND next_poll_at <= now()`, deviceID).Scan(&address, &sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	snapshot := s.collect(ctx, deviceID, address, sealed)
	if err = telemetry.RecordServerPoll(ctx, tx, deviceID, snapshot, len(snapshot.Metrics) > 0); err != nil {
		return false, err
	}
	if _, err = tx.Exec(ctx, `UPDATE synology_monitors SET next_poll_at=$2 WHERE device_id=$1`, deviceID, snapshot.ObservedAt.Add(pollInterval)); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

func (s *Service) collect(ctx context.Context, deviceID, address string, sealed []byte) protocol.TelemetrySnapshot {
	snapshot := protocol.TelemetrySnapshot{
		ProtocolVersion: protocol.CurrentVersion, ID: rand.Text(), ObservedAt: time.Now().UTC(),
		Host: protocol.HostSummary{OS: "synology"}, Metrics: []protocol.TelemetryMetric{},
		Capabilities: []string{},
	}
	addError := func(message string) {
		snapshot.Errors = append(snapshot.Errors, protocol.CollectionError{Capability: "synology_monitoring", Message: message})
	}
	community, err := s.open(deviceID, address, sealed)
	if err != nil {
		addError("The SNMP community could not be decrypted. Enter it again in device settings.")
		return snapshot
	}
	collector, err := synology.New(synology.Config{Enabled: true, Target: net.JoinHostPort(address, "161"), Community: community})
	if err != nil {
		addError("Synology SNMP configuration is invalid.")
		return snapshot
	}
	result, err := collector.Collect(ctx)
	if err != nil {
		addError("Synology SNMP poll failed. Check the address, firewall, and community.")
	}
	snapshot.Capabilities = result.Capabilities
	for _, metric := range result.Metrics {
		snapshot.Metrics = append(snapshot.Metrics, protocol.TelemetryMetric(metric))
		if metric.Name == "synology_system_status" && metric.Value == 2 {
			addError("The Synology system partition reports failed status.")
		}
	}
	for _, message := range result.Errors {
		addError(message)
	}
	return snapshot
}
