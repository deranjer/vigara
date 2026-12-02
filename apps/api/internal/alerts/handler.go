package alerts

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/deranjer/vigara/apps/api/internal/auth"
	"github.com/deranjer/vigara/apps/api/internal/telemetry"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Handler struct {
	pool *pgxpool.Pool
	auth *auth.Service
}

func NewHandler(pool *pgxpool.Pool, service *auth.Service) *Handler {
	return &Handler{pool: pool, auth: service}
}
func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/alerts/rules", h.listRules)
	mux.HandleFunc("POST /api/alerts/rules", h.createRule)
	mux.HandleFunc("POST /api/alerts/rules/{id}/disable", h.disableRule)
	mux.HandleFunc("GET /api/alerts/incidents", h.listIncidents)
	mux.HandleFunc("GET /api/alerts/events", h.listEvents)
	mux.HandleFunc("POST /api/agent/backups/status", h.backupStatus)
	mux.HandleFunc("GET /api/devices/{deviceID}/availability", h.getAvailability)
	mux.HandleFunc("PUT /api/devices/{deviceID}/availability", h.putAvailability)
	mux.HandleFunc("POST /api/devices/{deviceID}/maintenance", h.addMaintenance)
	mux.HandleFunc("DELETE /api/devices/{deviceID}/maintenance/{windowID}", h.deleteMaintenance)
	h.registerInbox(mux)
}

// AwakeSchedule describes recurring expected-online local wall-clock time.
// Weekdays use Go's time.Weekday names (Sunday through Saturday); an interval
// crossing midnight is anchored to the weekday on which it starts.
type AwakeSchedule struct {
	Weekdays []string `json:"weekdays"`
	Start    string   `json:"start"`
	End      string   `json:"end"`
	Timezone string   `json:"timezone"`
}
type Availability struct {
	DeviceID string         `json:"deviceId"`
	Awake    *AwakeSchedule `json:"awake,omitempty"`
}
type MaintenanceWindow struct {
	ID       string    `json:"id"`
	StartsAt time.Time `json:"startsAt"`
	EndsAt   time.Time `json:"endsAt"`
}

func validateAwake(s AwakeSchedule) error {
	if len(s.Weekdays) == 0 || len(s.Weekdays) > 7 {
		return errors.New("weekdays must contain 1..7 weekdays")
	}
	seen := map[string]bool{}
	validDays := map[string]bool{"Sunday": true, "Monday": true, "Tuesday": true, "Wednesday": true, "Thursday": true, "Friday": true, "Saturday": true}
	for _, day := range s.Weekdays {
		if !validDays[day] || seen[day] {
			return errors.New("weekdays must be unique weekday names")
		}
		seen[day] = true
	}
	start, e1 := time.Parse("15:04", s.Start)
	end, e2 := time.Parse("15:04", s.End)
	if e1 != nil || e2 != nil || start.Format("15:04") != s.Start || end.Format("15:04") != s.End || s.Start == s.End {
		return errors.New("start and end must be different HH:MM local times")
	}
	if s.Timezone == "" || s.Timezone == "Local" || len(s.Timezone) > 128 {
		return errors.New("invalid IANA timezone")
	}
	if _, err := time.LoadLocation(s.Timezone); err != nil {
		return errors.New("timezone must be a valid IANA timezone")
	}
	return nil
}
func (h *Handler) getAvailability(w http.ResponseWriter, r *http.Request) {
	if !h.requireUser(w, r) {
		return
	}
	id := r.PathValue("deviceID")
	if !validUUID(id) {
		http.Error(w, "deviceId must be a UUID", 400)
		return
	}
	var exists bool
	if e := h.pool.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM devices WHERE id=$1)`, id).Scan(&exists); e != nil {
		http.Error(w, "could not read availability", 500)
		return
	}
	if !exists {
		http.Error(w, "device not found", 404)
		return
	}
	out := Availability{DeviceID: id}
	var days []byte
	var start, end string
	var zone string
	e := h.pool.QueryRow(r.Context(), `SELECT weekdays,to_char(awake_start,'HH24:MI'),to_char(awake_end,'HH24:MI'),timezone FROM device_availability_policies WHERE device_id=$1`, id).Scan(&days, &start, &end, &zone)
	if e == nil {
		var ds []string
		_ = json.Unmarshal(days, &ds)
		out.Awake = &AwakeSchedule{Weekdays: ds, Start: start, End: end, Timezone: zone}
	} else if !errors.Is(e, pgx.ErrNoRows) {
		http.Error(w, "could not read availability", 500)
		return
	}
	now := time.Now().UTC()
	awake := true
	if out.Awake != nil {
		loc, err := time.LoadLocation(out.Awake.Timezone)
		if err != nil {
			http.Error(w, "could not read availability", 500)
			return
		}
		awake = scheduleAwake(out.Awake.Weekdays, parseClock(out.Awake.Start), parseClock(out.Awake.End), loc, now)
	}
	var maintenanceActive bool
	if e = h.pool.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM device_maintenance_windows WHERE device_id=$1 AND starts_at<=$2 AND ends_at>$2)`, id, now).Scan(&maintenanceActive); e != nil {
		http.Error(w, "could not read maintenance", 500)
		return
	}
	windows, e := h.pool.Query(r.Context(), `SELECT id::text,starts_at,ends_at FROM device_maintenance_windows WHERE device_id=$1 AND ends_at>now() ORDER BY starts_at LIMIT 100`, id)
	if e != nil {
		http.Error(w, "could not read maintenance", 500)
		return
	}
	defer windows.Close()
	ws := []MaintenanceWindow{}
	for windows.Next() {
		var x MaintenanceWindow
		if e = windows.Scan(&x.ID, &x.StartsAt, &x.EndsAt); e != nil {
			http.Error(w, "could not read maintenance", 500)
			return
		}
		ws = append(ws, x)
	}
	if e = windows.Err(); e != nil {
		http.Error(w, "could not read maintenance", 500)
		return
	}
	write(w, map[string]any{"deviceId": out.DeviceID, "awake": out.Awake, "maintenance": ws, "evaluatedAt": now, "expectedAwake": awake, "maintenanceActive": maintenanceActive})
}
func parseClock(v string) time.Time { t, _ := time.Parse("15:04", v); return t }
func (h *Handler) putAvailability(w http.ResponseWriter, r *http.Request) {
	if !h.requireUser(w, r) {
		return
	}
	id := r.PathValue("deviceID")
	if !validUUID(id) {
		http.Error(w, "deviceId must be a UUID", 400)
		return
	}
	var q struct {
		Awake json.RawMessage `json:"awake"`
	}
	if !decode(w, r, &q) {
		return
	}
	if len(q.Awake) == 0 {
		http.Error(w, "awake is required (use null to clear the schedule)", 400)
		return
	}
	var awake *AwakeSchedule
	if strings.TrimSpace(string(q.Awake)) != "null" {
		var parsed AwakeSchedule
		d := json.NewDecoder(strings.NewReader(string(q.Awake)))
		d.DisallowUnknownFields()
		if e := d.Decode(&parsed); e != nil {
			http.Error(w, "invalid awake schedule", 400)
			return
		}
		awake = &parsed
		if e := validateAwake(*awake); e != nil {
			http.Error(w, e.Error(), 400)
			return
		}
	}
	tx, e := h.pool.Begin(r.Context())
	if e != nil {
		http.Error(w, "could not update availability", 500)
		return
	}
	defer tx.Rollback(r.Context())
	if _, e = tx.Exec(r.Context(), `SELECT pg_advisory_xact_lock(143001)`); e != nil {
		http.Error(w, "could not update availability", 500)
		return
	}
	var exists bool
	if e = tx.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM devices WHERE id=$1)`, id).Scan(&exists); e != nil {
		http.Error(w, "could not update availability", 500)
		return
	}
	if !exists {
		http.Error(w, "device not found", 404)
		return
	}
	if awake == nil {
		_, e = tx.Exec(r.Context(), `DELETE FROM device_availability_policies WHERE device_id=$1`, id)
	} else {
		days, _ := json.Marshal(awake.Weekdays)
		_, e = tx.Exec(r.Context(), `INSERT INTO device_availability_policies(device_id,weekdays,awake_start,awake_end,timezone) VALUES($1,$2,$3::time,$4::time,$5) ON CONFLICT(device_id) DO UPDATE SET weekdays=EXCLUDED.weekdays,awake_start=EXCLUDED.awake_start,awake_end=EXCLUDED.awake_end,timezone=EXCLUDED.timezone,updated_at=now()`, id, days, awake.Start, awake.End, awake.Timezone)
	}
	if e == nil {
		e = tx.Commit(r.Context())
	}
	if e != nil {
		http.Error(w, "could not update availability", 500)
		return
	}
	write(w, Availability{DeviceID: id, Awake: awake})
}
func (h *Handler) addMaintenance(w http.ResponseWriter, r *http.Request) {
	if !h.requireUser(w, r) {
		return
	}
	id := r.PathValue("deviceID")
	if !validUUID(id) {
		http.Error(w, "deviceId must be a UUID", 400)
		return
	}
	var q struct {
		StartsAt time.Time `json:"startsAt"`
		EndsAt   time.Time `json:"endsAt"`
	}
	if !decode(w, r, &q) {
		return
	}
	if q.StartsAt.IsZero() || q.EndsAt.IsZero() || !q.EndsAt.After(q.StartsAt) || q.EndsAt.Sub(q.StartsAt) > 30*24*time.Hour {
		http.Error(w, "maintenance window must be positive and at most 30 days", 400)
		return
	}
	tx, e := h.pool.Begin(r.Context())
	if e != nil {
		http.Error(w, "could not create maintenance window", 500)
		return
	}
	defer tx.Rollback(r.Context())
	if _, e = tx.Exec(r.Context(), `SELECT pg_advisory_xact_lock(143001)`); e != nil {
		http.Error(w, "could not create maintenance window", 500)
		return
	}
	var exists bool
	if e = tx.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM devices WHERE id=$1)`, id).Scan(&exists); e != nil {
		http.Error(w, "could not create maintenance window", 500)
		return
	}
	if !exists {
		http.Error(w, "device not found", 404)
		return
	}
	if _, e = tx.Exec(r.Context(), `DELETE FROM device_maintenance_windows WHERE device_id=$1 AND ends_at<=now()`, id); e != nil {
		http.Error(w, "could not create maintenance window", 500)
		return
	}
	var count int
	if e = tx.QueryRow(r.Context(), `SELECT count(*) FROM device_maintenance_windows WHERE device_id=$1`, id).Scan(&count); e != nil {
		http.Error(w, "could not create maintenance window", 500)
		return
	}
	if count >= 100 {
		http.Error(w, "at most 100 maintenance windows per device are supported", 409)
		return
	}
	var x MaintenanceWindow
	e = tx.QueryRow(r.Context(), `INSERT INTO device_maintenance_windows(device_id,starts_at,ends_at) VALUES($1,$2,$3) RETURNING id::text,starts_at,ends_at`, id, q.StartsAt.UTC(), q.EndsAt.UTC()).Scan(&x.ID, &x.StartsAt, &x.EndsAt)
	if e == nil {
		e = tx.Commit(r.Context())
	}
	if e != nil {
		http.Error(w, "could not create maintenance window", 400)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	write(w, x)
}
func (h *Handler) deleteMaintenance(w http.ResponseWriter, r *http.Request) {
	if !h.requireUser(w, r) {
		return
	}
	device, window := r.PathValue("deviceID"), r.PathValue("windowID")
	if !validUUID(device) || !validUUID(window) {
		http.Error(w, "deviceId and windowId must be UUIDs", 400)
		return
	}
	tx, e := h.pool.Begin(r.Context())
	if e != nil {
		http.Error(w, "could not delete maintenance window", 500)
		return
	}
	defer tx.Rollback(r.Context())
	if _, e = tx.Exec(r.Context(), `SELECT pg_advisory_xact_lock(143001)`); e != nil {
		http.Error(w, "could not delete maintenance window", 500)
		return
	}
	tag, e := tx.Exec(r.Context(), `DELETE FROM device_maintenance_windows WHERE id=$1 AND device_id=$2`, window, device)
	if e != nil {
		http.Error(w, "could not delete maintenance window", 400)
		return
	}
	if tag.RowsAffected() == 0 {
		http.Error(w, "maintenance window not found", 404)
		return
	}
	if e = tx.Commit(r.Context()); e != nil {
		http.Error(w, "could not delete maintenance window", 500)
		return
	}
	w.WriteHeader(204)
}
func (h *Handler) requireUser(w http.ResponseWriter, r *http.Request) bool {
	if origin := r.Header.Get("Origin"); origin != "" {
		u, e := url.Parse(origin)
		if e != nil || u.Host != r.Host || (u.Scheme != "http" && u.Scheme != "https") {
			http.Error(w, "request origin rejected", 403)
			return false
		}
	}
	c, e := r.Cookie(auth.SessionCookieName)
	if e != nil {
		http.Error(w, "login required", 401)
		return false
	}
	if _, e = h.auth.Authenticate(r.Context(), c.Value); e != nil {
		http.Error(w, "login required", 401)
		return false
	}
	return true
}
func decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if d.Decode(dst) != nil {
		http.Error(w, "invalid JSON request", 400)
		return false
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		http.Error(w, "request must contain one JSON value", 400)
		return false
	}
	return true
}
func write(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

type Rule struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Kind      string    `json:"kind"`
	Enabled   bool      `json:"enabled"`
	Severity  string    `json:"severity"`
	Config    Config    `json:"config"`
	CreatedAt time.Time `json:"createdAt"`
}
type Config struct {
	DeviceID          string            `json:"deviceId,omitempty"`
	StaleAfterSeconds int               `json:"staleAfterSeconds,omitempty"`
	Metric            string            `json:"metric,omitempty"`
	MetricLabel       string            `json:"metricLabel,omitempty"`
	MetricUnit        string            `json:"metricUnit,omitempty"`
	Operator          string            `json:"operator,omitempty"`
	Threshold         float64           `json:"threshold,omitempty"`
	SustainSeconds    int               `json:"sustainSeconds,omitempty"`
	GraceSeconds      int               `json:"graceSeconds,omitempty"`
	Labels            map[string]string `json:"labels,omitempty"`
	ExactLabels       bool              `json:"exactLabels,omitempty"`
	PolicyKey         string            `json:"policyKey,omitempty"`
	IntervalSeconds   int               `json:"intervalSeconds,omitempty"`
}
type ruleRequest struct {
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Severity string `json:"severity,omitempty"`
	Config   Config `json:"config"`
}

func validateRule(q ruleRequest) error {
	if strings.TrimSpace(q.Name) == "" || len(q.Name) > 120 {
		return errors.New("name must be 1..120 characters")
	}
	c := q.Config
	if c.DeviceID != "" && !validUUID(c.DeviceID) {
		return errors.New("deviceId must be a UUID")
	}
	if c.GraceSeconds < 0 || c.GraceSeconds > 86400 {
		return errors.New("graceSeconds must be between 0 and 86400")
	}
	switch q.Kind {
	case "device_unavailable":
		if c.StaleAfterSeconds < 30 || c.StaleAfterSeconds > 604800 {
			return errors.New("staleAfterSeconds must be 30..604800")
		}
	case "threshold":
		_, supported := telemetry.MetricUnit(c.Metric)
		tracked := isTrackedSNMPMetric(c.Metric)
		if !(supported || tracked) || (c.Operator != "gt" && c.Operator != "gte" && c.Operator != "lt" && c.Operator != "lte") || (!tracked && c.Threshold < 0) || math.IsNaN(c.Threshold) || math.IsInf(c.Threshold, 0) || c.SustainSeconds < 0 || c.SustainSeconds > 86400 || c.SustainSeconds+c.GraceSeconds > 86400 || len(c.Labels) > 8 {
			return errors.New("threshold rule requires a supported metric, operator, finite threshold (non-negative for built-in metrics), sustainSeconds 0..86400, and at most 8 labels")
		}
		if tracked && (c.DeviceID == "" || !c.ExactLabels || len(c.Labels) != 0) {
			return errors.New("a tracked SNMP metric requires an exact series on its device")
		}
		if c.ExactLabels && c.DeviceID == "" {
			return errors.New("a series alert requires a device")
		}
		for k, v := range c.Labels {
			if k == "" || len(k) > 64 || len(v) > 256 {
				return errors.New("invalid threshold label")
			}
		}
	case "backup_failure":
		if c.DeviceID == "" || strings.TrimSpace(c.PolicyKey) == "" || len(c.PolicyKey) > 128 {
			return errors.New("backup_failure requires deviceId and policyKey")
		}
	case "backup_overdue":
		if c.DeviceID == "" || strings.TrimSpace(c.PolicyKey) == "" || len(c.PolicyKey) > 128 || c.IntervalSeconds < 60 || c.IntervalSeconds > 31536000 {
			return errors.New("backup_overdue requires deviceId, policyKey, and intervalSeconds 60..31536000")
		}
	default:
		return errors.New("kind must be device_unavailable, threshold, backup_failure, or backup_overdue")
	}
	return nil
}

func isTrackedSNMPMetric(name string) bool {
	id, ok := strings.CutPrefix(name, "snmp_custom_")
	return ok && validUUID(id)
}

// Tracked OIDs are defined by the device. Save their display metadata with
// the rule so its threshold and notifications keep the same units.
func loadRuleMetric(w http.ResponseWriter, ctx context.Context, tx pgx.Tx, kind string, c *Config) bool {
	c.MetricLabel, c.MetricUnit = "", ""
	if kind != "threshold" || !isTrackedSNMPMetric(c.Metric) {
		return true
	}
	err := tx.QueryRow(ctx, `SELECT display_name,
		CASE WHEN kind='counter' THEN COALESCE(NULLIF(unit,''),'1') || '/s' ELSE unit END
		FROM synology_tracked_metrics WHERE device_id=$1 AND metric_name=$2`, c.DeviceID, c.Metric).Scan(&c.MetricLabel, &c.MetricUnit)
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "tracked SNMP metric does not belong to this device", 400)
	} else if err != nil {
		http.Error(w, "could not load tracked SNMP metric", 500)
	}
	return err == nil
}
func validUUID(v string) bool {
	if len(v) != 36 {
		return false
	}
	for i, c := range v {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
			continue
		}
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func (h *Handler) listRules(w http.ResponseWriter, r *http.Request) {
	if !h.requireUser(w, r) {
		return
	}
	rows, e := h.pool.Query(r.Context(), `SELECT id::text,name,kind,enabled,severity,config,created_at FROM alert_rules ORDER BY created_at DESC`)
	if e != nil {
		http.Error(w, "could not read alert rules", 500)
		return
	}
	defer rows.Close()
	out := []Rule{}
	for rows.Next() {
		var a Rule
		var b []byte
		if e = rows.Scan(&a.ID, &a.Name, &a.Kind, &a.Enabled, &a.Severity, &b, &a.CreatedAt); e != nil {
			http.Error(w, "could not read alert rules", 500)
			return
		}
		_ = json.Unmarshal(b, &a.Config)
		out = append(out, a)
	}
	if e = rows.Err(); e != nil {
		http.Error(w, "could not read alert rules", 500)
		return
	}
	write(w, out)
}
func (h *Handler) createRule(w http.ResponseWriter, r *http.Request) {
	if !h.requireUser(w, r) {
		return
	}
	var q ruleRequest
	if !decode(w, r, &q) {
		return
	}
	q.Name = strings.TrimSpace(q.Name)
	if e := validateRule(q); e != nil {
		http.Error(w, e.Error(), 400)
		return
	}
	if q.Severity == "" {
		q.Severity = "warning"
	}
	if !validSeverity(q.Severity) {
		http.Error(w, "severity must be warning or critical", 400)
		return
	}
	ctx := r.Context()
	tx, e := h.pool.Begin(ctx)
	if e != nil {
		http.Error(w, "could not create alert rule", 500)
		return
	}
	defer tx.Rollback(ctx)
	if _, e = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(143001)`); e != nil {
		http.Error(w, "could not create alert rule", 500)
		return
	}
	var count int
	if e = tx.QueryRow(ctx, `SELECT count(*) FROM alert_rules`).Scan(&count); e != nil {
		http.Error(w, "could not create alert rule", 500)
		return
	}
	if count >= 1000 {
		http.Error(w, "at most 1000 alert rules are supported", 409)
		return
	}
	if !loadRuleMetric(w, ctx, tx, q.Kind, &q.Config) {
		return
	}
	b, _ := json.Marshal(q.Config)
	var a Rule
	e = tx.QueryRow(ctx, `INSERT INTO alert_rules(name,kind,severity,config) VALUES($1,$2,$3,$4) RETURNING id::text,name,kind,enabled,severity,config,created_at`, q.Name, q.Kind, q.Severity, b).Scan(&a.ID, &a.Name, &a.Kind, &a.Enabled, &a.Severity, &b, &a.CreatedAt)
	if e == nil {
		e = tx.Commit(ctx)
	}
	if e != nil {
		http.Error(w, "could not create alert rule", 500)
		return
	}
	_ = json.Unmarshal(b, &a.Config)
	write(w, a)
}
func (h *Handler) disableRule(w http.ResponseWriter, r *http.Request) {
	if !h.requireUser(w, r) {
		return
	}
	ctx := r.Context()
	tx, e := h.pool.Begin(ctx)
	if e != nil {
		http.Error(w, "could not disable alert rule", 500)
		return
	}
	defer tx.Rollback(ctx)
	if _, e = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(143001)`); e != nil {
		http.Error(w, "could not disable alert rule", 500)
		return
	}
	tag, e := tx.Exec(ctx, `UPDATE alert_rules SET enabled=false,updated_at=now() WHERE id=$1`, r.PathValue("id"))
	if e != nil {
		http.Error(w, "could not disable alert rule", 400)
		return
	}
	if tag.RowsAffected() == 0 {
		http.Error(w, "alert rule not found", 404)
		return
	}
	rows, e := tx.Query(ctx, `SELECT id::text,dimension FROM alert_incidents WHERE rule_id=$1 AND status='firing' FOR UPDATE`, r.PathValue("id"))
	if e != nil {
		http.Error(w, "could not resolve disabled alerts", 500)
		return
	}
	type item struct{ id, dimension string }
	items := []item{}
	for rows.Next() {
		var x item
		if e = rows.Scan(&x.id, &x.dimension); e != nil {
			rows.Close()
			http.Error(w, "could not resolve disabled alerts", 500)
			return
		}
		items = append(items, x)
	}
	if e = rows.Err(); e != nil {
		rows.Close()
		http.Error(w, "could not resolve disabled alerts", 500)
		return
	}
	rows.Close()
	for _, x := range items {
		payload, _ := json.Marshal(map[string]any{"ruleId": r.PathValue("id"), "dimension": x.dimension, "summary": "rule disabled"})
		if _, e = tx.Exec(ctx, `UPDATE alert_incidents SET status='resolved',resolved_at=now(),updated_at=now() WHERE id=$1`, x.id); e == nil {
			_, e = tx.Exec(ctx, `INSERT INTO alert_events(incident_id,transition,payload) VALUES($1,'resolved',$2)`, x.id, payload)
		}
		if e != nil {
			http.Error(w, "could not resolve disabled alerts", 500)
			return
		}
	}
	if e = tx.Commit(ctx); e != nil {
		http.Error(w, "could not disable alert rule", 500)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type Incident struct {
	ID             string     `json:"id"`
	RuleID         string     `json:"ruleId"`
	RuleName       string     `json:"ruleName"`
	Kind           string     `json:"kind"`
	Severity       string     `json:"severity"`
	Dimension      string     `json:"dimension"`
	Status         string     `json:"status"`
	Summary        string     `json:"summary"`
	StartedAt      time.Time  `json:"startedAt"`
	LastObservedAt *time.Time `json:"lastObservedAt,omitempty"`
	ResolvedAt     *time.Time `json:"resolvedAt,omitempty"`
	AcknowledgedAt *time.Time `json:"acknowledgedAt,omitempty"`
	AcknowledgedBy string     `json:"acknowledgedBy,omitempty"`
	MutedUntil     *time.Time `json:"mutedUntil,omitempty"`
	Notes          []Note     `json:"notes"`
}

func (h *Handler) listIncidents(w http.ResponseWriter, r *http.Request) {
	if !h.requireUser(w, r) {
		return
	}
	// Mutes that have run out are reported as unmuted.
	rows, e := h.pool.Query(r.Context(), `SELECT i.id::text,i.rule_id::text,r.name,r.kind,r.severity,i.dimension,i.status,i.summary,i.started_at,i.last_observed_at,i.resolved_at,i.acknowledged_at,COALESCE(NULLIF(u.display_name,''),u.username,''),CASE WHEN i.muted_until>now() THEN i.muted_until END,
 COALESCE((SELECT jsonb_agg(jsonb_build_object('id',n.id,'author',n.author_name,'body',n.body,'createdAt',n.created_at) ORDER BY n.created_at) FROM alert_notes n WHERE n.incident_id=i.id),'[]'::jsonb)
 FROM alert_incidents i JOIN alert_rules r ON r.id=i.rule_id LEFT JOIN users u ON u.id=i.acknowledged_by ORDER BY i.updated_at DESC LIMIT 500`)
	if e != nil {
		http.Error(w, "could not read alert incidents", 500)
		return
	}
	defer rows.Close()
	out := []Incident{}
	for rows.Next() {
		var a Incident
		var notes []byte
		if e = rows.Scan(&a.ID, &a.RuleID, &a.RuleName, &a.Kind, &a.Severity, &a.Dimension, &a.Status, &a.Summary, &a.StartedAt, &a.LastObservedAt, &a.ResolvedAt, &a.AcknowledgedAt, &a.AcknowledgedBy, &a.MutedUntil, &notes); e != nil {
			http.Error(w, "could not read alert incidents", 500)
			return
		}
		a.Notes = []Note{}
		_ = json.Unmarshal(notes, &a.Notes)
		out = append(out, a)
	}
	if e = rows.Err(); e != nil {
		http.Error(w, "could not read alert incidents", 500)
		return
	}
	write(w, out)
}

type Event struct {
	ID         string          `json:"id"`
	IncidentID string          `json:"incidentId"`
	Transition string          `json:"transition"`
	OccurredAt time.Time       `json:"occurredAt"`
	Payload    json.RawMessage `json:"payload"`
}

func (h *Handler) listEvents(w http.ResponseWriter, r *http.Request) {
	if !h.requireUser(w, r) {
		return
	}
	rows, e := h.pool.Query(r.Context(), `SELECT id::text,incident_id::text,transition,occurred_at,payload FROM alert_events WHERE delivered_at IS NULL ORDER BY occurred_at LIMIT 200`)
	if e != nil {
		http.Error(w, "could not read alert events", 500)
		return
	}
	defer rows.Close()
	out := []Event{}
	for rows.Next() {
		var a Event
		if e = rows.Scan(&a.ID, &a.IncidentID, &a.Transition, &a.OccurredAt, &a.Payload); e != nil {
			http.Error(w, "could not read alert events", 500)
			return
		}
		out = append(out, a)
	}
	write(w, out)
}

type BackupSignal struct {
	DeviceID   string    `json:"deviceId"`
	PolicyKey  string    `json:"policyKey"`
	Status     string    `json:"status"`
	ObservedAt time.Time `json:"observedAt"`
	Message    string    `json:"message,omitempty"`
	SourceID   string    `json:"sourceId"`
}

func (h *Handler) backupStatus(w http.ResponseWriter, r *http.Request) {
	var q BackupSignal
	if !decode(w, r, &q) {
		return
	}
	agentID, ok := h.authAgent(r)
	if !ok {
		http.Error(w, "agent credential required", 401)
		return
	}
	if q.DeviceID == "" || q.PolicyKey == "" || len(q.PolicyKey) > 128 || (q.Status != "success" && q.Status != "failure" && q.Status != "running") || q.ObservedAt.IsZero() || q.ObservedAt.After(time.Now().Add(5*time.Minute)) || q.SourceID == "" || len(q.SourceID) > 128 || len(q.Message) > 512 {
		http.Error(w, "invalid backup status", 400)
		return
	}
	tx, e := h.pool.Begin(r.Context())
	if e != nil {
		http.Error(w, "could not store backup status", 500)
		return
	}
	defer tx.Rollback(r.Context())
	var owner string
	e = tx.QueryRow(r.Context(), `SELECT device_id::text FROM agent_identities WHERE id=$1 AND revoked_at IS NULL FOR SHARE`, agentID).Scan(&owner)
	if e != nil || owner != q.DeviceID {
		http.Error(w, "backup signal device mismatch", 403)
		return
	}
	_, e = tx.Exec(r.Context(), `INSERT INTO backup_status(device_id,policy_key,status,observed_at,message,source_id) VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT(device_id,source_id) DO NOTHING`, q.DeviceID, q.PolicyKey, q.Status, q.ObservedAt, q.Message, q.SourceID)
	if e == nil {
		e = tx.Commit(r.Context())
	}
	if e != nil {
		http.Error(w, "could not store backup status", 500)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}
func (h *Handler) authAgent(r *http.Request) (string, bool) {
	v := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(v, "Bearer ") || len(v) > 256 {
		return "", false
	}
	var id string
	sum := sha256.Sum256([]byte(strings.TrimPrefix(v, "Bearer ")))
	e := h.pool.QueryRow(r.Context(), `SELECT id::text FROM agent_identities WHERE credential_hash=$1 AND revoked_at IS NULL`, sum[:]).Scan(&id)
	return id, e == nil
}

// Run starts the durable lifecycle evaluator. A PostgreSQL advisory lock makes
// multiple server replicas safe; incident transitions and outbox rows commit atomically.
func Run(ctx context.Context, pool *pgxpool.Pool, logger interface{ Error(string, ...any) }) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		if err := Evaluate(ctx, pool); err != nil && ctx.Err() == nil {
			logger.Error("alert evaluation failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
func Evaluate(ctx context.Context, pool *pgxpool.Pool) error {
	tx, e := pool.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	var locked bool
	if e = tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(143001)`).Scan(&locked); e != nil {
		return e
	}
	if !locked {
		return nil
	}
	rows, e := tx.Query(ctx, `SELECT id::text,name,kind,config FROM alert_rules WHERE enabled=true ORDER BY id LIMIT 1001`)
	if e != nil {
		return e
	}
	rules := []Rule{}
	for rows.Next() {
		var a Rule
		var b []byte
		if e = rows.Scan(&a.ID, &a.Name, &a.Kind, &b); e != nil {
			rows.Close()
			return e
		}
		_ = json.Unmarshal(b, &a.Config)
		rules = append(rules, a)
	}
	if e = rows.Err(); e != nil {
		rows.Close()
		return e
	}
	rows.Close()
	if len(rules) > 1000 {
		return errors.New("more than 1000 alert rules; reduce the configured rule set")
	}
	now := time.Now().UTC()
	var ruleErrors []error
	for _, a := range rules {
		ruleTx, beginErr := tx.Begin(ctx)
		if beginErr != nil {
			return beginErr
		}
		if e = evaluateRule(ctx, ruleTx, a, now); e != nil {
			_ = ruleTx.Rollback(ctx)
			ruleErrors = append(ruleErrors, fmt.Errorf("rule %s: %w", a.ID, e))
			continue
		}
		if e = ruleTx.Commit(ctx); e != nil {
			ruleErrors = append(ruleErrors, fmt.Errorf("rule %s commit: %w", a.ID, e))
		}
	}
	if e = tx.Commit(ctx); e != nil {
		return e
	}
	return errors.Join(ruleErrors...)
}
func evaluateRule(ctx context.Context, tx pgx.Tx, r Rule, now time.Time) error {
	switch r.Kind {
	case "device_unavailable":
		return evalDevice(ctx, tx, r, now)
	case "threshold":
		return evalThreshold(ctx, tx, r, now)
	case "backup_failure", "backup_overdue":
		return evalBackup(ctx, tx, r, now)
	}
	return nil
}
func evalDevice(ctx context.Context, tx pgx.Tx, r Rule, now time.Time) error {
	rows, e := tx.Query(ctx, `SELECT id::text,display_name,last_seen_at,created_at FROM devices WHERE ($1='' OR id::text=$1)`, r.Config.DeviceID)
	if e != nil {
		return e
	}
	type d struct {
		id      string
		name    string
		seen    *time.Time
		created time.Time
	}
	ds := []d{}
	for rows.Next() {
		var x d
		if e = rows.Scan(&x.id, &x.name, &x.seen, &x.created); e != nil {
			rows.Close()
			return e
		}
		ds = append(ds, x)
	}
	if e = rows.Err(); e != nil {
		rows.Close()
		return e
	}
	rows.Close()
	for _, x := range ds {
		since := x.created
		summary := x.name + " has never checked in"
		if x.seen != nil {
			since = *x.seen
			summary = x.name + " has not checked in since " + since.UTC().Format("2 Jan 15:04 UTC")
		}
		age := now.Sub(since)
		due := age > time.Duration(r.Config.StaleAfterSeconds+r.Config.GraceSeconds)*time.Second
		known := age <= time.Duration(r.Config.StaleAfterSeconds)*time.Second
		awake, e := expectedAwake(ctx, tx, x.id, now)
		if e != nil {
			return e
		}
		if !awake {
			due, known = false, false
		}
		if e = transition(ctx, tx, r, x.id, due, known, summary, &since, now, true); e != nil {
			return e
		}
	}
	return nil
}

func expectedAwake(ctx context.Context, tx pgx.Tx, device string, now time.Time) (bool, error) {
	var daysJSON []byte
	var startText, endText string
	var zone string
	e := tx.QueryRow(ctx, `SELECT weekdays,to_char(awake_start,'HH24:MI'),to_char(awake_end,'HH24:MI'),timezone FROM device_availability_policies WHERE device_id=$1`, device).Scan(&daysJSON, &startText, &endText, &zone)
	if errors.Is(e, pgx.ErrNoRows) {
		return true, nil
	}
	if e != nil {
		return false, e
	}
	var days []string
	if e = json.Unmarshal(daysJSON, &days); e != nil {
		return false, e
	}
	loc, e := time.LoadLocation(zone)
	if e != nil {
		return false, e
	}
	return scheduleAwake(days, parseClock(startText), parseClock(endText), loc, now), nil
}
func scheduleAwake(days []string, start, end time.Time, loc *time.Location, now time.Time) bool {
	local := now.In(loc)
	second := local.Hour()*3600 + local.Minute()*60 + local.Second()
	sm := start.Hour()*3600 + start.Minute()*60
	em := end.Hour()*3600 + end.Minute()*60
	day := local.Weekday().String()
	prev := local.AddDate(0, 0, -1).Weekday().String()
	for _, d := range days {
		if sm < em {
			if day == d && second >= sm && second < em {
				return true
			}
		} else {
			if day == d && second >= sm {
				return true
			}
			if prev == d && second < em {
				return true
			}
		}
	}
	return false
}
func evalThreshold(ctx context.Context, tx pgx.Tx, r Rule, now time.Time) error {
	labelFilter, _ := json.Marshal(r.Config.Labels)
	if len(r.Config.Labels) == 0 {
		labelFilter = []byte(`{}`)
	}
	lookback := r.Config.SustainSeconds + r.Config.GraceSeconds + 420
	rows, e := tx.Query(ctx, `
		SELECT i.device_id::text,dv.display_name,t.observed_at,(m->>'value')::double precision,series.labels
		FROM agent_telemetry t
		JOIN active_device_telemetry_sources i ON i.id=t.agent_id
		JOIN devices dv ON dv.id=i.device_id
		CROSS JOIN LATERAL jsonb_array_elements(COALESCE(t.payload->'metrics','[]'::jsonb)) m
		CROSS JOIN LATERAL (SELECT COALESCE(NULLIF(m->'labels','null'::jsonb),'{}'::jsonb) AS labels) series
		WHERE ($1='' OR i.device_id::text=$1)
			AND t.observed_at>now()-make_interval(secs=>$3) AND m->>'name'=$2
			AND CASE WHEN $5::boolean THEN series.labels = $4::jsonb ELSE series.labels @> $4::jsonb END
		ORDER BY t.observed_at DESC,t.agent_id,t.report_id DESC LIMIT 100001`, r.Config.DeviceID, r.Config.Metric, lookback, labelFilter, r.Config.ExactLabels)
	if e != nil {
		return e
	}
	type sample struct {
		at    time.Time
		value float64
	}
	grouped := map[string][]sample{}
	summaries := map[string]string{}
	seenRows := 0
	for rows.Next() {
		seenRows++
		if seenRows > 100000 {
			rows.Close()
			return errors.New("more than 100000 matching metric observations in the evaluation window")
		}
		var dev, devName string
		var at time.Time
		var value float64
		var labelData []byte
		if e = rows.Scan(&dev, &devName, &at, &value, &labelData); e != nil {
			rows.Close()
			return e
		}
		if at.After(now) {
			continue
		}
		var labels map[string]string
		if len(labelData) > 0 {
			if e = json.Unmarshal(labelData, &labels); e != nil {
				continue
			}
		}
		if labels == nil {
			labels = map[string]string{}
		}
		b, _ := json.Marshal(labels)
		dim := dev + "/" + string(b)
		grouped[dim] = append(grouped[dim], sample{at, value})
		if _, ok := summaries[dim]; !ok {
			summaries[dim] = thresholdSummary(r.Config, value, labels["mount_path"], devName)
		}
	}
	if e = rows.Err(); e != nil {
		rows.Close()
		return e
	}
	rows.Close()
	for dim, ss := range grouped {
		latest := ss[0]
		if latest.at.After(now) || now.Sub(latest.at) > 5*time.Minute {
			continue
		}
		condition := compare(latest.value, r.Config.Operator, r.Config.Threshold)
		due, known := false, !condition
		if condition {
			oldest := latest.at
			prev := latest.at
			for _, sm := range ss[1:] {
				if prev.Sub(sm.at) > 2*time.Minute || !compare(sm.value, r.Config.Operator, r.Config.Threshold) {
					break
				}
				oldest = sm.at
				prev = sm.at
			}
			due = latest.at.Sub(oldest) >= time.Duration(r.Config.SustainSeconds)*time.Second && now.Sub(oldest) >= time.Duration(r.Config.SustainSeconds+r.Config.GraceSeconds)*time.Second
		}
		observed := latest.at
		if e = transition(ctx, tx, r, dim, due, known, summaries[dim], &observed, now, false); e != nil {
			return e
		}
	}
	return nil
}
func compare(v float64, op string, t float64) bool {
	switch op {
	case "gt":
		return v > t
	case "gte":
		return v >= t
	case "lt":
		return v < t
	case "lte":
		return v <= t
	}
	return false
}
func evalBackup(ctx context.Context, tx pgx.Tx, r Rule, now time.Time) error {
	var dev, key, status, msg string
	var at time.Time
	var observed *time.Time
	due, known := false, false
	summary := ""
	if r.Kind == "backup_overdue" {
		e := tx.QueryRow(ctx, `SELECT device_id::text,policy_key,status,observed_at,message FROM backup_status WHERE device_id=$1 AND policy_key=$2 AND status='success' ORDER BY observed_at DESC,id DESC LIMIT 1`, r.Config.DeviceID, r.Config.PolicyKey).Scan(&dev, &key, &status, &at, &msg)
		if errors.Is(e, pgx.ErrNoRows) {
			return nil
		}
		if e != nil {
			return e
		}
		observed = &at
		if at.After(now) {
			return nil
		}
		due = now.Sub(at) > time.Duration(r.Config.IntervalSeconds+r.Config.GraceSeconds)*time.Second
		known = true
		summary = fmt.Sprintf("backup %q is overdue; last success was %s", key, at.UTC().Format(time.RFC3339))
	} else {
		e := tx.QueryRow(ctx, `SELECT device_id::text,policy_key,status,observed_at,message FROM backup_status WHERE device_id=$1 AND policy_key=$2 ORDER BY observed_at DESC,id DESC LIMIT 1`, r.Config.DeviceID, r.Config.PolicyKey).Scan(&dev, &key, &status, &at, &msg)
		if errors.Is(e, pgx.ErrNoRows) {
			return nil
		}
		if e != nil {
			return e
		}
		observed = &at
		if at.After(now) {
			return nil
		}
		known = status == "success" || status == "failure"
		due = status == "failure"
		summary = fmt.Sprintf("backup %q failed", key)
		if msg != "" {
			summary += ": " + msg
		}
		if due && r.Config.GraceSeconds > 0 && now.Sub(at) < time.Duration(r.Config.GraceSeconds)*time.Second {
			due = false
			known = false
		}
	}
	return transition(ctx, tx, r, dev+"/"+key, due, known, summary, observed, now, r.Kind == "backup_overdue")
}
func transition(ctx context.Context, tx pgx.Tx, r Rule, dim string, due, known bool, summary string, observed *time.Time, now time.Time, timeDriven bool) error {
	// Explicit maintenance suppresses creation or refiring for any device-scoped
	// rule. Existing firing state remains untouched; healthy evidence may recover it.
	if due {
		device := dim
		if i := strings.IndexByte(device, '/'); i >= 0 {
			device = device[:i]
		}
		if validUUID(device) {
			var active bool
			if e := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM device_maintenance_windows WHERE device_id=$1 AND starts_at<=$2 AND ends_at>$2)`, device, now).Scan(&active); e != nil {
				return e
			}
			if active {
				return nil
			}
		}
	}
	var id, status string
	var last *time.Time
	e := tx.QueryRow(ctx, `SELECT id::text,status,last_observed_at FROM alert_incidents WHERE rule_id=$1 AND dimension=$2 FOR UPDATE`, r.ID, dim).Scan(&id, &status, &last)
	if errors.Is(e, pgx.ErrNoRows) {
		if !due {
			return nil
		}
		var raw []byte
		raw, _ = json.Marshal(map[string]any{"ruleId": r.ID, "rule": r.Name, "kind": r.Kind, "dimension": dim, "summary": summary, "observedAt": observed})
		e = tx.QueryRow(ctx, `INSERT INTO alert_incidents(rule_id,dimension,status,summary,started_at,last_observed_at) VALUES($1,$2,'firing',$3,$4,$5) RETURNING id::text`, r.ID, dim, summary, now, observed).Scan(&id)
		if e != nil {
			return e
		}
		_, e = tx.Exec(ctx, `INSERT INTO alert_events(incident_id,transition,payload) VALUES($1,'firing',$2)`, id, raw)
		return e
	}
	if e != nil {
		return e
	}
	if observed != nil && last != nil && !observed.After(*last) && !(due && timeDriven && status == "resolved") {
		return nil
	}
	if due && status == "firing" {
		if observed != nil && (last == nil || observed.After(*last)) {
			_, e = tx.Exec(ctx, `UPDATE alert_incidents SET summary=$1,last_observed_at=$2,updated_at=now() WHERE id=$3`, summary, observed, id)
		}
		return e
	}
	if due && status == "resolved" {
		var raw []byte
		raw, _ = json.Marshal(map[string]any{"ruleId": r.ID, "rule": r.Name, "kind": r.Kind, "dimension": dim, "summary": summary, "observedAt": observed})
		_, e = tx.Exec(ctx, `UPDATE alert_incidents SET status='firing',summary=$1,started_at=$2,last_observed_at=COALESCE($3,last_observed_at),resolved_at=NULL,acknowledged_at=NULL,acknowledged_by=NULL,updated_at=now() WHERE id=$4`, summary, now, observed, id)
		if e != nil {
			return e
		}
		_, e = tx.Exec(ctx, `INSERT INTO alert_events(incident_id,transition,payload) VALUES($1,'firing',$2)`, id, raw)
		return e
	}
	if !due && known && status == "firing" {
		resolved := now
		if observed != nil {
			resolved = *observed
		}
		var raw []byte
		raw, _ = json.Marshal(map[string]any{"ruleId": r.ID, "rule": r.Name, "kind": r.Kind, "dimension": dim, "summary": "condition recovered", "observedAt": observed})
		_, e = tx.Exec(ctx, `UPDATE alert_incidents SET status='resolved',resolved_at=$1,updated_at=now(),last_observed_at=COALESCE($2,last_observed_at) WHERE id=$3`, resolved, observed, id)
		if e != nil {
			return e
		}
		_, e = tx.Exec(ctx, `INSERT INTO alert_events(incident_id,transition,payload) VALUES($1,'resolved',$2)`, id, raw)
		return e
	}
	return nil
}

var metricNames = map[string]string{"cpu_used_percent": "CPU", "memory_used_percent": "Memory", "memory_available_bytes": "Available memory", "filesystem_free_bytes": "Free disk", "filesystem_total_bytes": "Disk size", "synology_temperature_celsius": "NAS temperature", "synology_disk_temperature_celsius": "Drive temperature"}
var operatorWords = map[string]string{"gt": "over", "gte": "at or over", "lt": "under", "lte": "at or under"}

// thresholdSummary words a threshold alert: "Memory on nas-01 at 55.7% (alert at or over 40%)",
// "Free disk on /data on nas-01 at 9.5 GB (alert under 10 GB)".
func thresholdSummary(c Config, value float64, mount, device string) string {
	name := c.MetricLabel
	if name == "" {
		name = metricNames[c.Metric]
	}
	if name == "" {
		name = c.Metric
	}
	if mount != "" {
		name += " on " + mount
	}
	if c.ExactLabels {
		var dimensions []string
		for key, label := range c.Labels {
			if key != "mount_path" {
				dimensions = append(dimensions, key+"="+label)
			}
		}
		sort.Strings(dimensions)
		if len(dimensions) > 0 {
			name += " (" + strings.Join(dimensions, ", ") + ")"
		}
	}
	format := func(v float64) string {
		unit := c.MetricUnit
		if unit == "" {
			unit, _ = telemetry.MetricUnit(c.Metric)
		}
		switch unit {
		case "By":
			return humanBytes(v)
		case "%":
			return fmt.Sprintf("%g%%", math.Round(v*10)/10)
		case "By/s":
			return humanBytes(v) + "/s"
		case "Cel":
			unit = "°C"
		case "1":
			unit = ""
		}
		return strings.TrimSpace(fmt.Sprintf("%g %s", v, unit))
	}
	if device != "" {
		name += " on " + device
	}
	return fmt.Sprintf("%s at %s (alert %s %s)", name, format(value), operatorWords[c.Operator], format(c.Threshold))
}

func humanBytes(v float64) string {
	units := []string{"B", "KB", "MB", "GB", "TB", "PB"}
	i := 0
	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	return strings.TrimSuffix(fmt.Sprintf("%.1f", v), ".0") + " " + units[i]
}
