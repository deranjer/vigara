package snmpmonitor

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/deranjer/vigara/internal/protocol"
	"github.com/deranjer/vigara/internal/synology"
	"github.com/jackc/pgx/v5"
)

const maxSavedMetrics = 64
const gaugeKind = "gauge"
const counterKind = "counter"

type trackedMetric struct {
	ID      string `json:"id"`
	OID     string `json:"oid"`
	Name    string `json:"name"`
	Unit    string `json:"unit"`
	Kind    string `json:"kind"`
	Enabled bool   `json:"enabled"`
}

type metricInput struct {
	OID  string `json:"oid"`
	Name string `json:"name"`
	Unit string `json:"unit"`
}

func (s *Service) trackedDevice(w http.ResponseWriter, r *http.Request) (string, bool) {
	if _, ok := s.authorizeAdmin(w, r); !ok {
		return "", false
	}
	id := r.PathValue("deviceID")
	if !validDeviceID(id) {
		http.Error(w, "invalid device ID", http.StatusBadRequest)
		return "", false
	}
	return id, true
}

func (s *Service) listTracked(w http.ResponseWriter, r *http.Request) {
	deviceID, ok := s.trackedDevice(w, r)
	if !ok {
		return
	}
	rows, err := s.pool.Query(r.Context(), `SELECT id::text,oid,display_name,unit,kind,enabled
    FROM synology_tracked_metrics WHERE device_id=$1 ORDER BY enabled DESC, lower(display_name), oid`, deviceID)
	if err != nil {
		http.Error(w, "could not load tracked OIDs", 500)
		return
	}
	defer rows.Close()
	tracked := make([]trackedMetric, 0)
	for rows.Next() {
		var item trackedMetric
		if err := rows.Scan(&item.ID, &item.OID, &item.Name, &item.Unit, &item.Kind, &item.Enabled); err != nil {
			http.Error(w, "could not load tracked OIDs", 500)
			return
		}
		tracked = append(tracked, item)
	}
	if rows.Err() != nil {
		http.Error(w, "could not load tracked OIDs", 500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(tracked)
}

func (s *Service) addTracked(w http.ResponseWriter, r *http.Request) {
	deviceID, ok := s.trackedDevice(w, r)
	if !ok {
		return
	}
	var input metricInput
	if !decodeTrackingRequest(w, r, &input) {
		return
	}
	oid, valid := synology.ExactOID(input.OID)
	if !valid {
		http.Error(w, "enter an exact numeric OID", 400)
		return
	}
	name, unit := strings.TrimSpace(input.Name), strings.TrimSpace(input.Unit)
	if name == "" || len(name) > 64 || len(unit) > 24 ||
		strings.ContainsFunc(name, unicode.IsControl) || strings.ContainsFunc(unit, unicode.IsControl) {
		http.Error(w, "enter a name of up to 64 bytes and an optional unit of up to 24 bytes", 400)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		http.Error(w, "could not track OID", 500)
		return
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	if !lockMonitor(ctx, tx, deviceID, w) {
		return
	}
	var active, total int
	var existing bool
	err = tx.QueryRow(ctx, `SELECT count(*) FILTER(WHERE enabled), count(*), COALESCE(bool_or(oid=$2),false)
    FROM synology_tracked_metrics WHERE device_id=$1`, deviceID, oid).Scan(&active, &total, &existing)
	if err != nil {
		http.Error(w, "could not track OID", 500)
		return
	}
	if existing {
		http.Error(w, "this OID is already saved", 409)
		return
	}
	if active >= synology.MaxTrackedOIDs || total >= maxSavedMetrics {
		http.Error(w, "a NAS supports up to 16 active OIDs and 64 saved OIDs", 409)
		return
	}

	var address, version string
	var sealed []byte
	if err := tx.QueryRow(ctx, `SELECT host(address),snmp_version,credentials FROM synology_monitors WHERE device_id=$1`, deviceID).Scan(&address, &version, &sealed); err != nil {
		http.Error(w, "could not load SNMP monitor", 500)
		return
	}
	collector, err := s.collector(deviceID, address, version, sealed)
	if err != nil {
		http.Error(w, "SNMP credentials could not be loaded. Check device settings.", 409)
		return
	}
	readings, err := collector.ReadNumeric(ctx, []string{oid})
	if err != nil {
		http.Error(w, "the NAS did not return a valid response. Check SNMP settings and network access.", 502)
		return
	}
	value, ok := readings[oid]
	if !ok {
		http.Error(w, "the NAS must expose a numeric value at this exact OID", 400)
		return
	}

	item := trackedMetric{OID: oid, Name: name, Unit: unit, Kind: gaugeKind, Enabled: true}
	if value.Counter != nil {
		item.Kind = counterKind
	}
	err = tx.QueryRow(ctx, `INSERT INTO synology_tracked_metrics (device_id,oid,display_name,unit,kind)
    VALUES($1,$2,$3,$4,$5) RETURNING id::text`, deviceID, oid, name, unit, item.Kind).Scan(&item.ID)
	if err != nil || tx.Commit(ctx) != nil {
		http.Error(w, "could not track OID", 500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(item)
}

func (s *Service) setTrackedEnabled(w http.ResponseWriter, r *http.Request) {
	deviceID, ok := s.trackedDevice(w, r)
	if !ok {
		return
	}
	metricID := r.PathValue("metricID")
	if !validDeviceID(metricID) {
		http.Error(w, "invalid tracked metric ID", 400)
		return
	}
	var input struct {
		Enabled *bool `json:"enabled"`
	}
	if !decodeTrackingRequest(w, r, &input) {
		return
	}
	if input.Enabled == nil {
		http.Error(w, "choose whether tracking is enabled", 400)
		return
	}

	ctx := r.Context()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		http.Error(w, "could not update tracking", 500)
		return
	}
	defer tx.Rollback(ctx)
	if !lockMonitor(ctx, tx, deviceID, w) {
		return
	}

	var enabled bool
	err = tx.QueryRow(ctx, `SELECT enabled FROM synology_tracked_metrics WHERE device_id=$1 AND id=$2`, deviceID, metricID).Scan(&enabled)
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "tracked OID not found", 404)
		return
	}
	if err != nil {
		http.Error(w, "could not update tracking", 500)
		return
	}
	if !enabled && *input.Enabled {
		var active int
		if err = tx.QueryRow(ctx, `SELECT count(*) FROM synology_tracked_metrics WHERE device_id=$1 AND enabled`, deviceID).Scan(&active); err != nil {
			http.Error(w, "could not update tracking", 500)
			return
		}
		if active >= synology.MaxTrackedOIDs {
			http.Error(w, "a NAS supports up to 16 active OIDs", 409)
			return
		}
	}
	if enabled != *input.Enabled {
		_, err = tx.Exec(ctx, `UPDATE synology_tracked_metrics SET enabled=$3,prior_counter=NULL,prior_bits=NULL,prior_at=NULL WHERE device_id=$1 AND id=$2`, deviceID, metricID, *input.Enabled)
	}
	if err != nil || tx.Commit(ctx) != nil {
		http.Error(w, "could not update tracking", 500)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func decodeTrackingRequest(w http.ResponseWriter, r *http.Request, output any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
	decoder.DisallowUnknownFields()
	if decoder.Decode(output) != nil || decoder.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid tracked OID request", http.StatusBadRequest)
		return false
	}
	return true
}

func lockMonitor(ctx context.Context, tx pgx.Tx, deviceID string, w http.ResponseWriter) bool {
	var id string
	err := tx.QueryRow(ctx, `SELECT d.id::text FROM devices d JOIN synology_monitors m ON m.device_id=d.id WHERE d.id=$1 FOR UPDATE OF d`, deviceID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "SNMP monitor not found", 404)
		return false
	}
	if err != nil {
		http.Error(w, "could not lock SNMP monitor", 500)
		return false
	}
	return true
}

type trackedReading struct {
	id, oid, metricName, kind, unit string
	priorCounter                    *string
	priorBits                       *int
	priorAt                         *time.Time
}

type numericReader interface {
	ReadNumeric(context.Context, []string) (map[string]synology.NumericValue, error)
}

func pollTracked(ctx context.Context, tx pgx.Tx, deviceID string, reader numericReader, observedAt time.Time) ([]protocol.TelemetryMetric, error) {
	rows, err := tx.Query(ctx, `SELECT id::text,oid,metric_name,kind,unit,prior_counter,prior_bits,prior_at
   FROM synology_tracked_metrics WHERE device_id=$1 AND enabled ORDER BY oid LIMIT 16`, deviceID)
	if err != nil {
		return nil, err
	}
	var tracked []trackedReading
	var oids []string
	for rows.Next() {
		var reading trackedReading
		if err := rows.Scan(&reading.id, &reading.oid, &reading.metricName, &reading.kind, &reading.unit, &reading.priorCounter, &reading.priorBits, &reading.priorAt); err != nil {
			rows.Close()
			return nil, err
		}
		tracked = append(tracked, reading)
		oids = append(oids, reading.oid)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(oids) == 0 {
		return nil, err
	}
	samples, err := reader.ReadNumeric(ctx, oids)
	if err != nil {
		return nil, nil
	}
	var metrics []protocol.TelemetryMetric
	for _, item := range tracked {
		sample, ok := samples[item.oid]
		if !ok {
			continue
		}
		if item.kind == gaugeKind && sample.Counter == nil {
			metrics = append(metrics, protocol.TelemetryMetric{Name: item.metricName, Unit: item.unit, Value: sample.Gauge})
		}
		if item.kind == counterKind && sample.Counter != nil {
			if rate, ok := counterRate(item, *sample.Counter, observedAt); ok {
				metrics = append(metrics, protocol.TelemetryMetric{Name: item.metricName, Unit: counterUnit(item.unit), Value: rate})
			}
			_, err = tx.Exec(ctx, `UPDATE synology_tracked_metrics SET prior_counter=$2,prior_bits=$3,prior_at=$4 WHERE id=$1`,
				item.id, strconv.FormatUint(sample.Counter.Value, 10), sample.Counter.Bits, observedAt)
			if err != nil {
				return nil, err
			}
		}
	}
	return metrics, nil
}

func counterRate(item trackedReading, current synology.Counter, observedAt time.Time) (float64, bool) {
	if item.priorCounter == nil || item.priorAt == nil || item.priorBits == nil || *item.priorBits != current.Bits {
		return 0, false
	}
	previous, err := strconv.ParseUint(*item.priorCounter, 10, 64)
	elapsed := observedAt.Sub(*item.priorAt)
	// Decreases can be resets or wraps. Skip the interval instead of inventing a spike.
	if err != nil || current.Value < previous || elapsed <= 0 || elapsed > 5*time.Minute {
		return 0, false
	}
	return float64(current.Value-previous) / elapsed.Seconds(), true
}

func counterUnit(unit string) string {
	if unit == "" {
		return "1/s"
	}
	return unit + "/s"
}
