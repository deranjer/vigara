package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/deranjer/vigara/internal/protocol"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	MaxSnapshotsPerMinute = 10
	maxMetricsPerSnapshot = 512
)

var ErrRateLimited = errors.New("telemetry ingestion rate exceeded")
var ErrSeriesLimit = errors.New("telemetry metric series limit exceeded")

// Store keeps the HTTP handler independent from the persistence backend.
type Store interface {
	Ingest(context.Context, string, []protocol.TelemetrySnapshot, time.Time) error
	Retain(context.Context, RetentionConfig, time.Time) error
}

type postgresStore struct{ pool *pgxpool.Pool }

func NewPostgresStore(pool *pgxpool.Pool) Store { return postgresStore{pool: pool} }

func (s postgresStore) Ingest(ctx context.Context, agentID string, snapshots []protocol.TelemetrySnapshot, now time.Time) error {
	// Bound each observation, not the lifetime union of labels. Container IDs
	// change on recreation and must not permanently block otherwise valid reports.
	for _, snapshot := range snapshots {
		if len(snapshot.Metrics) > maxMetricsPerSnapshot {
			return ErrSeriesLimit
		}
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 140001))`, agentID); err != nil {
		return err
	}
	var lockedID string
	if err = tx.QueryRow(ctx, `SELECT id::text FROM agent_identities WHERE id=$1 AND revoked_at IS NULL FOR SHARE`, agentID).Scan(&lockedID); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO telemetry_ingest_limits(agent_id, window_started_at, snapshot_count) VALUES($1,$2,0) ON CONFLICT(agent_id) DO NOTHING`, agentID, now); err != nil {
		return err
	}
	var window time.Time
	var count int
	if err = tx.QueryRow(ctx, `SELECT window_started_at, snapshot_count FROM telemetry_ingest_limits WHERE agent_id=$1 FOR UPDATE`, agentID).Scan(&window, &count); err != nil {
		return err
	}
	if !now.Before(window.Add(time.Minute)) {
		window, count = now, 0
	}
	if count+len(snapshots) > MaxSnapshotsPerMinute {
		return ErrRateLimited
	}
	if _, err = tx.Exec(ctx, `UPDATE telemetry_ingest_limits SET window_started_at=$2, snapshot_count=$3 WHERE agent_id=$1`, agentID, window, count+len(snapshots)); err != nil {
		return err
	}

	if err = writeSnapshots(ctx, tx, agentID, snapshots, now, true); err != nil {
		return err
	}
	for _, snapshot := range snapshots {
		sample := snapshot.Processes
		if sample == nil || snapshot.ObservedAt.Before(now.Add(-48*time.Hour)) {
			continue
		}
		data, e := json.Marshal(sample)
		if e != nil {
			return e
		}
		width := int64(30)
		if sample.Spike {
			width = 900
		}
		if _, err = tx.Exec(ctx, `INSERT INTO process_samples(agent_id,observed_at,spike,slot,payload)
 SELECT agent_id,observed_at,$3,$4,$5 FROM agent_telemetry
 WHERE agent_id=$1 AND report_id=$2 AND observed_at=$6 ON CONFLICT DO NOTHING`,
			agentID, snapshot.ID, sample.Spike, snapshot.ObservedAt.Unix()/width, string(data), snapshot.ObservedAt); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(ctx, `UPDATE devices d SET last_seen_at=$2 FROM agent_identities i WHERE i.id=$1 AND d.id=i.device_id`, agentID, now); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// RecordServerPoll writes the result using the transaction that owns the
// monitor's device lock. Failed polls carry errors and leave last_seen_at intact.
func RecordServerPoll(ctx context.Context, tx pgx.Tx, deviceID string, snapshot protocol.TelemetrySnapshot, reachable bool) error {
	if err := writeSnapshots(ctx, tx, deviceID, []protocol.TelemetrySnapshot{snapshot}, snapshot.ObservedAt, true); err != nil {
		return err
	}
	if reachable {
		_, err := tx.Exec(ctx, `UPDATE devices SET last_seen_at=$2 WHERE id=$1`, deviceID, snapshot.ObservedAt)
		return err
	}
	return nil
}

// RecordServerHistory adds samples from a secondary poller without replacing
// the inventory's latest primary snapshot or its last successful check-in.
func RecordServerHistory(ctx context.Context, tx pgx.Tx, deviceID string, snapshot protocol.TelemetrySnapshot) error {
	return writeSnapshots(ctx, tx, deviceID, []protocol.TelemetrySnapshot{snapshot}, snapshot.ObservedAt, false)
}

func writeSnapshots(ctx context.Context, tx pgx.Tx, sourceID string, snapshots []protocol.TelemetrySnapshot, now time.Time, updateLatest bool) error {
	type inputSnapshot struct {
		ReportID   string          `json:"report_id"`
		ObservedAt time.Time       `json:"observed_at"`
		Payload    json.RawMessage `json:"payload"`
	}
	input := make([]inputSnapshot, 0, len(snapshots))
	for _, snapshot := range snapshots {
		// Keep process identities out of inventory, raw metrics and hourly rollups.
		snapshot.Processes = nil
		payload, marshalErr := json.Marshal(snapshot)
		if marshalErr != nil {
			return marshalErr
		}
		input = append(input, inputSnapshot{snapshot.ID, snapshot.ObservedAt, payload})
	}
	inputJSON, err := json.Marshal(input)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `WITH incoming AS (
			SELECT x.report_id, x.observed_at, x.payload FROM jsonb_to_recordset($2::jsonb) AS x(report_id text, observed_at timestamptz, payload jsonb)
			WHERE x.observed_at >= $3
		), dedup AS (
			INSERT INTO telemetry_report_dedup(agent_id,report_id) SELECT $1,report_id FROM incoming
			ON CONFLICT DO NOTHING RETURNING report_id
		), raw AS (
			INSERT INTO agent_telemetry(agent_id,report_id,observed_at,payload)
			SELECT $1, incoming.report_id, incoming.observed_at, incoming.payload FROM incoming JOIN dedup USING(report_id)
			ON CONFLICT(agent_id,report_id) DO NOTHING RETURNING report_id,observed_at,payload,received_at
		), latest AS (
			INSERT INTO agent_telemetry_latest(agent_id,report_id,observed_at,payload,received_at)
			SELECT $1,report_id,observed_at,payload,received_at FROM raw WHERE $4::boolean
			ORDER BY observed_at DESC,received_at DESC LIMIT 1
			ON CONFLICT(agent_id) DO UPDATE SET report_id=EXCLUDED.report_id,observed_at=EXCLUDED.observed_at,payload=EXCLUDED.payload,received_at=EXCLUDED.received_at
			WHERE EXCLUDED.observed_at >= agent_telemetry_latest.observed_at
			RETURNING agent_id
		)
		INSERT INTO telemetry_metric_series(agent_id,metric_name,labels,last_observed_at)
		SELECT $1, metric->>'name', COALESCE(NULLIF(metric->'labels','null'::jsonb),'{}'::jsonb), max(incoming.observed_at)
		FROM incoming JOIN raw USING(report_id) CROSS JOIN LATERAL jsonb_array_elements(COALESCE(incoming.payload->'metrics','[]'::jsonb)) AS elements(metric)
		GROUP BY metric->>'name', COALESCE(NULLIF(metric->'labels','null'::jsonb),'{}'::jsonb)
		ON CONFLICT(agent_id,metric_name,labels) DO UPDATE
		SET last_observed_at=GREATEST(telemetry_metric_series.last_observed_at, EXCLUDED.last_observed_at)`, sourceID, inputJSON, now.Add(-48*time.Hour), updateLatest)
	if err != nil {
		return err
	}
	return nil
}

// RetentionConfig controls raw history and hourly aggregate lifetime.
type RetentionConfig struct {
	RawAge    time.Duration
	RollupAge time.Duration
}

func (c RetentionConfig) Validate() error {
	if c.RawAge < 25*time.Hour || c.RawAge > 30*24*time.Hour {
		return fmt.Errorf("raw telemetry retention must be between 25h and 720h")
	}
	if c.RollupAge < c.RawAge || c.RollupAge > 365*24*time.Hour {
		return fmt.Errorf("telemetry rollup retention must be at least raw retention and at most 365d")
	}
	return nil
}
