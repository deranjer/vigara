// Package networkmonitor polls private TCP endpoints from the Vigara server.
package networkmonitor

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/deranjer/vigara/apps/api/internal/auth"
	"github.com/deranjer/vigara/apps/api/internal/telemetry"
	"github.com/deranjer/vigara/internal/networkcheck"
	"github.com/deranjer/vigara/internal/protocol"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

const pollInterval = time.Minute
const maxMonitors = 64

type Service struct {
	tplink *tplinkMonitor
	pool   *pgxpool.Pool
	auth   *auth.Service
}

func New(pool *pgxpool.Pool, authService *auth.Service) *Service {
	return &Service{pool: pool, auth: authService}
}

func (s *Service) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/inventory/network", s.save)
	mux.HandleFunc("PUT /api/inventory/network/{deviceID}", s.save)
}

type monitorInput struct {
	Name    string `json:"name"`
	Address string `json:"address"`
	Port    int    `json:"port"`
}

func privateIP(value string) (netip.Addr, error) {
	ip, err := netip.ParseAddr(strings.TrimSpace(value))
	if err != nil || ip.Zone() != "" || !ip.Unmap().IsPrivate() {
		return netip.Addr{}, errors.New("enter a private IPv4 or IPv6 address")
	}
	return ip.Unmap(), nil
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
	var input monitorInput
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid monitor configuration", http.StatusBadRequest)
		return
	}
	input.Name = strings.TrimSpace(input.Name)
	if input.Name == "" || len(input.Name) > 128 || strings.ContainsRune(input.Name, 0) {
		http.Error(w, "enter a device name of at most 128 bytes", http.StatusBadRequest)
		return
	}
	ip, err := privateIP(input.Address)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if input.Port < 1 || input.Port > 65535 {
		http.Error(w, "enter a TCP port from 1 to 65535", http.StatusBadRequest)
		return
	}
	input.Address = ip.String()
	deviceID := r.PathValue("deviceID")
	creating := r.Method == http.MethodPost
	if !creating {
		var id pgtype.UUID
		if len(deviceID) != 36 || id.Scan(deviceID) != nil || !id.Valid {
			http.Error(w, "invalid device ID", http.StatusBadRequest)
			return
		}
	}

	ctx := r.Context()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		http.Error(w, "could not save network monitor", http.StatusInternalServerError)
		return
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	action := "device.network.update"
	if creating {
		action = "device.network.create"
		_, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(190001)`)
		var count int
		if err == nil {
			err = tx.QueryRow(ctx, `SELECT count(*) FROM network_monitors`).Scan(&count)
		}
		if err == nil && count >= maxMonitors {
			http.Error(w, "the server supports up to 64 network monitors", http.StatusConflict)
			return
		}
		if err == nil {
			err = tx.QueryRow(ctx, `INSERT INTO devices(display_name) VALUES($1) RETURNING id::text`, input.Name).Scan(&deviceID)
		}
		if err == nil {
			_, err = tx.Exec(ctx, `INSERT INTO network_monitors(device_id,address,port) VALUES($1,$2::text::inet,$3)`, deviceID, input.Address, input.Port)
		}
		if err == nil {
			_, err = tx.Exec(ctx, `INSERT INTO telemetry_sources(id,network_monitor_id) VALUES($1,$1)`, deviceID)
		}
	} else {
		var address string
		var port int
		err = tx.QueryRow(ctx, `SELECT host(m.address),m.port FROM devices d
			JOIN network_monitors m ON m.device_id=d.id WHERE d.id=$1 FOR UPDATE OF d,m`, deviceID).Scan(&address, &port)
		if errors.Is(err, pgx.ErrNoRows) {
			http.Error(w, "network monitor not found", http.StatusNotFound)
			return
		}
		if err == nil && (address != input.Address || port != input.Port) {
			_, err = tx.Exec(ctx, `UPDATE network_monitors SET address=$2::text::inet,port=$3,next_poll_at=now(),
				tplink_credential=NULL,tplink_due_at=NULL,tplink_attempt_at=NULL,tplink_snapshot_at=NULL,
				tplink_snapshot=NULL,tplink_issue='' WHERE device_id=$1`, deviceID, input.Address, input.Port)
			if err == nil {
				_, err = tx.Exec(ctx, `DELETE FROM agent_telemetry_latest WHERE agent_id=$1`, deviceID)
			}
			if err == nil {
				_, err = tx.Exec(ctx, `UPDATE devices SET last_seen_at=NULL WHERE id=$1`, deviceID)
			}
		}
		if err == nil {
			_, err = tx.Exec(ctx, `UPDATE devices SET display_name=$2 WHERE id=$1`, deviceID, input.Name)
		}
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.ConstraintName == "network_monitors_address_port_key" {
		http.Error(w, "this address and port are already monitored", http.StatusConflict)
		return
	}
	if err == nil {
		_, err = tx.Exec(ctx, `INSERT INTO audit_events(actor_user_id,actor_name,action,target_kind,target_id,outcome,detail)
			VALUES($1,$2,$3,'device',$4,'success','{}')`, actor.ID, actor.Username, action, deviceID)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		http.Error(w, "could not save network monitor", http.StatusInternalServerError)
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
	if s.tplink != nil {
		go s.tplink.run(ctx, logger)
	}
	for range 2 {
		go s.runWorker(ctx, logger)
	}
	s.runWorker(ctx, logger)
}

func (s *Service) runWorker(ctx context.Context, logger *slog.Logger) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		polled, err := s.pollNext(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			logger.Warn("network polling worker could not record a result", "error", err)
		} else if polled {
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
	// Lock the inventory row like the Synology worker to serialize edits and deletion.
	var deviceID string
	err = tx.QueryRow(ctx, `SELECT d.id::text FROM network_monitors m JOIN devices d ON d.id=m.device_id
		WHERE m.next_poll_at <= now() ORDER BY m.next_poll_at,d.id FOR UPDATE OF d SKIP LOCKED LIMIT 1`).Scan(&deviceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var address string
	var port int
	err = tx.QueryRow(ctx, `SELECT host(address),port FROM network_monitors
		WHERE device_id=$1 AND next_poll_at <= now()`, deviceID).Scan(&address, &port)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	snapshot, reachable := collect(ctx, address, port)
	if err = telemetry.RecordServerPoll(ctx, tx, deviceID, snapshot, reachable); err != nil {
		return false, err
	}
	if _, err = tx.Exec(ctx, `UPDATE network_monitors SET next_poll_at=$2 WHERE device_id=$1`, deviceID, snapshot.ObservedAt.Add(pollInterval)); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

func collect(ctx context.Context, address string, port int) (protocol.TelemetrySnapshot, bool) {
	snapshot := protocol.TelemetrySnapshot{
		ProtocolVersion: protocol.CurrentVersion,
		ID:              rand.Text(),
		ObservedAt:      time.Now().UTC(),
	}
	ip, err := privateIP(address)
	if err != nil {
		snapshot.Errors = []protocol.CollectionError{{Capability: "network_checks", Message: "The saved monitor address is invalid."}}
		return snapshot, false
	}
	check := networkcheck.Check{
		Name: "management-port", Type: "tcp", Timeout: 1500,
		Address: net.JoinHostPort(ip.String(), strconv.Itoa(port)),
	}
	results := networkcheck.Run(ctx, []networkcheck.Check{check})
	labels := map[string]string{"check_name": check.Name, "check_type": check.Type}
	success := 0.0
	reachable := len(results) > 0 && results[0].OK
	if reachable {
		success = 1
		snapshot.Metrics = append(snapshot.Metrics, protocol.TelemetryMetric{
			Name: "network_check_latency_milliseconds", Value: float64(results[0].Latency) / float64(time.Millisecond), Unit: "ms", Labels: labels,
		})
	} else {
		snapshot.Errors = []protocol.CollectionError{{Capability: "network_checks", Message: "The server could not connect to the management port."}}
	}
	snapshot.Metrics = append(snapshot.Metrics, protocol.TelemetryMetric{
		Name: "network_check_success", Value: success, Unit: "1", Labels: labels,
	})
	return snapshot, reachable
}
