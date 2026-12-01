package networkmonitor

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/deranjer/vigara/apps/api/internal/telemetry"
	"github.com/deranjer/vigara/internal/protocol"
	"github.com/deranjer/vigara/internal/tplink"
	"github.com/jackc/pgx/v5"
)

const tplinkPollInterval = 5 * time.Minute

var errBadTPLinkCredential = errors.New("could not decrypt the saved password; replace it in device settings")

type tplinkPoll struct {
	id, address string
	port        int
	sealed      []byte
	at          time.Time
}

func (s *tplinkMonitor) run(ctx context.Context, logger *slog.Logger) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		poll, err := s.claim(ctx, "")
		if err == nil {
			err = s.collectAndStore(ctx, poll)
			if err == nil {
				continue
			}
		}
		if !errors.Is(err, pgx.ErrNoRows) && !errors.Is(err, errBadTPLinkCredential) && ctx.Err() == nil {
			logger.Warn("could not record a TP-Link poll")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *tplinkMonitor) claim(ctx context.Context, id string) (tplinkPoll, error) {
	var poll tplinkPoll
	// Taking the next slot first keeps manual and scheduled reads from starting
	// simultaneous router sessions, including after an API restart.
	err := s.pool.QueryRow(ctx, `
		UPDATE network_monitors n SET tplink_attempt_at=now(),tplink_due_at=now()+make_interval(secs=>$2)
		FROM (SELECT device_id FROM network_monitors WHERE tplink_credential IS NOT NULL
		  AND (tplink_attempt_at IS NULL OR tplink_attempt_at < now()-interval '30 seconds')
		  AND (($1='' AND tplink_due_at<=now()) OR device_id::text=$1)
		  ORDER BY tplink_due_at,device_id LIMIT 1 FOR UPDATE SKIP LOCKED) ready
		WHERE n.device_id=ready.device_id
		RETURNING n.device_id::text,host(n.address),n.port,n.tplink_credential,n.tplink_attempt_at`,
		id, tplinkPollInterval.Seconds()).Scan(&poll.id, &poll.address, &poll.port, &poll.sealed, &poll.at)
	return poll, err
}

func (s *tplinkMonitor) collectAndStore(parent context.Context, poll tplinkPoll) error {
	ctx, cancel := context.WithTimeout(parent, 22*time.Second)
	defer cancel()
	var snapshot tplink.Snapshot
	var probeErr error
	password, err := s.credentials.Open(nil, nil, poll.sealed, credentialContext(poll.id, poll.address, poll.port))
	if err != nil {
		probeErr = errBadTPLinkCredential
	} else {
		defer clear(password)
		client, err := tplink.New(net.JoinHostPort(poll.address, strconv.Itoa(poll.port)))
		if err != nil {
			probeErr = err
		} else {
			snapshot, probeErr = client.ReadDetails(ctx, password)
		}
	}
	if parent.Err() != nil {
		return parent.Err()
	}
	store, stop := context.WithTimeout(parent, 4*time.Second)
	defer stop()
	if err := s.storePoll(store, poll, snapshot, probeErr); err != nil {
		return err
	}
	if errors.Is(probeErr, errBadTPLinkCredential) {
		return probeErr
	}
	return nil
}

func (s *tplinkMonitor) storePoll(ctx context.Context, poll tplinkPoll, snapshot tplink.Snapshot, probeErr error) error {
	var payload []byte
	observedAt := time.Now().UTC()
	var observed *time.Time
	if snapshot.Router != nil || snapshot.Mesh != nil || snapshot.Firmware != nil || snapshot.PortForwards != nil || snapshot.SystemLog != nil {
		data, err := json.Marshal(snapshot)
		if err != nil {
			return err
		}
		payload = data
		observed = &observedAt
	}
	issue := ""
	if probeErr != nil {
		issue = probeErr.Error()
	}
	pause := errors.Is(probeErr, errBadTPLinkCredential) || tplink.AuthenticationRejected(probeErr)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	row, err := tx.Exec(ctx, `UPDATE network_monitors SET
		tplink_snapshot=COALESCE($4::jsonb,tplink_snapshot),
		tplink_snapshot_at=COALESCE($5,tplink_snapshot_at),tplink_issue=$6,
		tplink_due_at=CASE WHEN $7::boolean THEN NULL ELSE tplink_due_at END
		WHERE device_id=$1 AND tplink_attempt_at=$2 AND tplink_credential=$3`,
		poll.id, poll.at, poll.sealed, payload, observed, issue, pause)
	if err != nil || row.RowsAffected() == 0 {
		return err
	}
	sample := protocol.TelemetrySnapshot{ID: rand.Text(), ProtocolVersion: protocol.CurrentVersion, ObservedAt: observedAt,
		Metrics: tplinkMetrics(snapshot)}
	if err = telemetry.RecordServerHistory(ctx, tx, poll.id, sample); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func tplinkMetrics(snapshot tplink.Snapshot) []protocol.TelemetryMetric {
	success := 0.0
	if snapshot.Router != nil {
		success = 1
	}
	metrics := []protocol.TelemetryMetric{{Name: "tplink_poll_success", Unit: "1", Value: success}}
	add := func(name, unit string, value *int) {
		if value != nil {
			metrics = append(metrics, protocol.TelemetryMetric{Name: name, Unit: unit, Value: float64(*value)})
		}
	}
	if status := snapshot.Router; status != nil {
		add("tplink_wan_uptime_seconds", "s", status.WANUptimeSeconds)
		add("tplink_wired_clients", "1", status.WiredClients)
		add("tplink_wifi_clients", "1", status.WiFiClients)
		add("tplink_guest_clients", "1", status.GuestClients)
	}
	if snapshot.Mesh != nil {
		connected := 0
		for _, node := range snapshot.Mesh {
			if node.Role == "satellite_router" && node.Status == "connected" {
				connected++
			}
		}
		add("tplink_mesh_connected_nodes", "1", &connected)
	}
	return metrics
}

func (s *tplinkMonitor) latest(w http.ResponseWriter, r *http.Request) {
	id, ok := s.authorize(w, r)
	if ok {
		s.writeLatest(w, r, id)
	}
}

func (s *tplinkMonitor) writeLatest(w http.ResponseWriter, r *http.Request, id string) {
	var report struct {
		Saved     bool            `json:"saved"`
		Snapshot  json.RawMessage `json:"snapshot,omitempty"`
		Observed  *time.Time      `json:"observedAt,omitempty"`
		Attempted *time.Time      `json:"attemptedAt,omitempty"`
		Next      *time.Time      `json:"nextAt,omitempty"`
		Issue     string          `json:"issue,omitempty"`
	}
	err := s.pool.QueryRow(r.Context(), `SELECT tplink_credential IS NOT NULL,tplink_snapshot,tplink_snapshot_at,
		tplink_attempt_at,tplink_due_at,tplink_issue FROM network_monitors WHERE device_id=$1`, id).
		Scan(&report.Saved, &report.Snapshot, &report.Observed, &report.Attempted, &report.Next, &report.Issue)
	if credentialError(w, err) {
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(report)
}

func (s *tplinkMonitor) refresh(w http.ResponseWriter, r *http.Request) {
	id, ok := s.authorize(w, r)
	if !ok {
		return
	}
	poll, err := s.claim(r.Context(), id)
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "save the router password or wait for the current or recent poll to finish", http.StatusConflict)
		return
	}
	if credentialError(w, err) {
		return
	}
	if err := s.collectAndStore(r.Context(), poll); err != nil {
		if errors.Is(err, errBadTPLinkCredential) {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		} else {
			http.Error(w, "could not record TP-Link telemetry", http.StatusBadGateway)
		}
		return
	}
	s.writeLatest(w, r, id)
}
