package inventoryview

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/deranjer/vigara/apps/api/internal/auth"
	"github.com/deranjer/vigara/apps/api/internal/telemetry"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Handler struct {
	pool       *pgxpool.Pool
	auth       *auth.Service
	now        func() time.Time
	trendCache resultCache
}

func NewHandler(pool *pgxpool.Pool, service *auth.Service) *Handler {
	return &Handler{pool: pool, auth: service, now: time.Now}
}
func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/inventory/devices", h.devices)
	mux.HandleFunc("GET /api/inventory/devices/{deviceID}/history", h.history)
	mux.HandleFunc("GET /api/inventory/devices/{deviceID}/trends", h.trends)
}

func (h *Handler) authorized(w http.ResponseWriter, r *http.Request) bool {
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || u.Host != r.Host || (u.Scheme != "https" && u.Scheme != "http") {
			http.Error(w, "request origin rejected", 403)
			return false
		}
	}
	cookie, err := r.Cookie(auth.SessionCookieName)
	if err != nil {
		http.Error(w, "login required", 401)
		return false
	}
	if _, err = h.auth.Authenticate(r.Context(), cookie.Value); err != nil {
		http.Error(w, "login required", 401)
		return false
	}
	return true
}

type Device struct {
	Port                *int            `json:"port,omitempty"`
	SNMPVersion         string          `json:"snmpVersion,omitempty"`
	Target              string          `json:"target,omitempty"`
	Source              string          `json:"source,omitempty"`
	ID                  string          `json:"id"`
	Name                string          `json:"name"`
	PlatformID          *string         `json:"platformId"`
	CreatedAt           time.Time       `json:"createdAt"`
	LastSeenAt          *time.Time      `json:"lastSeenAt"`
	Status              string          `json:"status"`
	AgentID             *string         `json:"agentId"`
	Revoked             bool            `json:"revoked"`
	Platform            string          `json:"platform"`
	Architecture        string          `json:"architecture"`
	AgentVersion        string          `json:"agentVersion"`
	Capabilities        []string        `json:"capabilities"`
	Latest              json.RawMessage `json:"latest"`
	TelemetryObservedAt *time.Time      `json:"telemetryObservedAt"`
	TelemetryDelivery   json.RawMessage `json:"telemetryDelivery,omitempty"`
	CollectionErrors    json.RawMessage `json:"collectionErrors"`
}

type DevicePage struct {
	Devices []Device `json:"devices"`
	Total   int64    `json:"total"`
	Offset  int      `json:"offset"`
	Limit   int      `json:"limit"`
}

func (h *Handler) devices(w http.ResponseWriter, r *http.Request) {
	if !h.authorized(w, r) {
		return
	}
	limit, offset := 100, 0
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, e := strconv.Atoi(raw)
		if e != nil || n < 1 || n > 100 {
			http.Error(w, "limit must be between 1 and 100", 400)
			return
		}
		limit = n
	}
	if raw := r.URL.Query().Get("offset"); raw != "" {
		n, e := strconv.Atoi(raw)
		if e != nil || n < 0 || n > 1000000 {
			http.Error(w, "invalid offset", 400)
			return
		}
		offset = n
	}
	var total int64
	if err := h.pool.QueryRow(r.Context(), `SELECT count(*) FROM devices`).Scan(&total); err != nil {
		http.Error(w, "could not load devices", 500)
		return
	}
	rows, err := h.pool.Query(r.Context(), `SELECT d.id::text,d.display_name,d.platform_id,d.created_at,d.last_seen_at,
		i.id::text,i.revoked_at IS NOT NULL,COALESCE(i.platform,''),COALESCE(i.architecture,''),COALESCE(i.agent_version,''),COALESCE(i.capabilities,'[]'::jsonb),l.payload,l.observed_at,CASE WHEN delivery.agent_id IS NULL THEN NULL ELSE jsonb_build_object('lastAttemptAt',delivery.last_attempt_at,'lastStatusCode',delivery.last_status_code,'retryAt',delivery.retry_at,'lastAcceptedAt',delivery.last_accepted_at,'queueReportedAt',delivery.queue_reported_at,'queuedSnapshots',delivery.queued_snapshots,'oldestQueuedAt',delivery.oldest_queued_at,'newestQueuedAt',delivery.newest_queued_at,'limitPerMinute',$3::int) END,
		COALESCE(host(m.address),host(n.address),''),COALESCE(m.snmp_version,''),n.port
		FROM devices d LEFT JOIN LATERAL (SELECT * FROM agent_identities ai WHERE ai.device_id=d.id ORDER BY (ai.revoked_at IS NULL) DESC,ai.created_at DESC LIMIT 1) i ON true
		LEFT JOIN synology_monitors m ON m.device_id=d.id
		LEFT JOIN network_monitors n ON n.device_id=d.id
 LEFT JOIN agent_telemetry_latest l ON l.agent_id=COALESCE(n.device_id,m.device_id,i.id) LEFT JOIN agent_telemetry_delivery delivery ON delivery.agent_id=i.id ORDER BY d.display_name,d.id LIMIT $1 OFFSET $2`, limit, offset, telemetry.MaxSnapshotsPerMinute)
	if err != nil {
		http.Error(w, "could not load devices", 500)
		return
	}
	defer rows.Close()
	result := make([]Device, 0)
	for rows.Next() {
		var d Device
		var caps, payload []byte
		var obs *time.Time
		if err = rows.Scan(&d.ID, &d.Name, &d.PlatformID, &d.CreatedAt, &d.LastSeenAt, &d.AgentID, &d.Revoked, &d.Platform, &d.Architecture, &d.AgentVersion, &caps, &payload, &obs, &d.TelemetryDelivery, &d.Target, &d.SNMPVersion, &d.Port); err != nil {
			http.Error(w, "could not load devices", 500)
			return
		}
		_ = json.Unmarshal(caps, &d.Capabilities)
		if d.Capabilities == nil {
			d.Capabilities = []string{}
		}
		if payload != nil {
			d.Latest = payload
			d.TelemetryObservedAt = obs
			var snapshot struct {
				Errors json.RawMessage `json:"errors"`
			}
			_ = json.Unmarshal(payload, &snapshot)
			d.CollectionErrors = snapshot.Errors
		}
		if d.Port != nil {
			d.Source = "network-tcp"
			d.Platform = "network"
		} else if d.SNMPVersion != "" {
			d.Source = "synology-snmp"
			d.Platform = "synology"
		}
		d.Status = "unsupported"
		if d.AgentID != nil {
			d.Status = "healthy"
			if d.Revoked {
				d.Status = "failed"
			} else if d.LastSeenAt == nil || time.Since(*d.LastSeenAt) > 5*time.Minute {
				d.Status = "stale"
			}
		}
		freshTelemetry := d.TelemetryObservedAt != nil && !d.TelemetryObservedAt.After(time.Now()) && time.Since(*d.TelemetryObservedAt) <= 5*time.Minute
		if len(d.CollectionErrors) > 0 && string(d.CollectionErrors) != "null" && string(d.CollectionErrors) != "[]" && freshTelemetry {
			d.Status = "failed"
		}
		if !d.Revoked && d.AgentID != nil && (!freshTelemetry || d.LastSeenAt == nil || time.Since(*d.LastSeenAt) > 5*time.Minute) {
			d.Status = "stale"
		}
		if d.Source != "" {
			d.Status = "stale"
			if freshTelemetry {
				d.Status = "healthy"
				if len(d.CollectionErrors) > 0 && string(d.CollectionErrors) != "null" && string(d.CollectionErrors) != "[]" {
					d.Status = "failed"
				}
			}
		}
		result = append(result, d)
	}
	if err = rows.Err(); err != nil {
		http.Error(w, "could not load devices", 500)
		return
	}
	writeJSON(w, DevicePage{Devices: result, Total: total, Offset: offset, Limit: limit})
}

type Point struct {
	At                time.Time `json:"at"`
	Value             *float64  `json:"value"`
	Min               *float64  `json:"min,omitempty"`
	Max               *float64  `json:"max,omitempty"`
	Samples           int64     `json:"samples"`
	ResolutionSeconds int64     `json:"resolutionSeconds"`
}
type Series struct {
	Name   string          `json:"name"`
	Unit   string          `json:"unit"`
	Labels json.RawMessage `json:"labels"`
	Points []Point         `json:"points"`
}
type History struct {
	MetricLabels      map[string]string `json:"metricLabels,omitempty"`
	Range             string            `json:"range"`
	WindowStart       time.Time         `json:"windowStart"`
	WindowEnd         time.Time         `json:"windowEnd"`
	Metrics           []string          `json:"metrics"`
	Series            []Series          `json:"series"`
	ResolutionSeconds int64             `json:"resolutionSeconds"`
	Resolution        string            `json:"resolution"`
}

func (h *Handler) history(w http.ResponseWriter, r *http.Request) {
	if !h.authorized(w, r) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	r = r.WithContext(ctx)
	seriesCatalog := r.URL.Query().Get("catalog") == "series"
	rangeName := r.URL.Query().Get("range")
	if seriesCatalog && rangeName == "" {
		rangeName = "24h"
	}
	ranges := map[string]time.Duration{"1h": time.Hour, "6h": 6 * time.Hour, "24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour, "30d": 30 * 24 * time.Hour, "90d": 90 * 24 * time.Hour, "365d": 365 * 24 * time.Hour}
	startRaw, endRaw := r.URL.Query().Get("start"), r.URL.Query().Get("end")
	custom := startRaw != "" || endRaw != ""
	duration, ok := ranges[rangeName]
	if !ok && !custom {
		http.Error(w, "range must be 1h, 6h, 24h, 7d, 30d, 90d, or 365d", 400)
		return
	}
	now := h.now().UTC()
	windowEnd := now
	windowStart := windowEnd.Add(-duration)
	if custom {
		var err error
		windowStart, err = time.Parse(time.RFC3339Nano, startRaw)
		if err != nil {
			http.Error(w, "start and end must be RFC3339 timestamps with timezone", 400)
			return
		}
		windowEnd, err = time.Parse(time.RFC3339Nano, endRaw)
		if err != nil {
			http.Error(w, "start and end must be RFC3339 timestamps with timezone", 400)
			return
		}
		windowStart, windowEnd = windowStart.UTC(), windowEnd.UTC()
		duration = windowEnd.Sub(windowStart)
		if duration <= 0 || duration > 365*24*time.Hour || windowEnd.After(now.Add(time.Minute)) {
			http.Error(w, "custom interval must be positive, at most 365 days, and end no more than one minute in the future", 400)
			return
		}
		rangeName = "custom"
	}
	deviceID := r.PathValue("deviceID")
	if !uuidRE.MatchString(deviceID) {
		http.Error(w, "invalid device ID", 400)
		return
	}
	var exists bool
	if err := h.pool.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM devices WHERE id=$1)`, deviceID).Scan(&exists); err != nil {
		http.Error(w, "could not load history", 500)
		return
	}
	if !exists {
		http.Error(w, "device not found", 404)
		return
	}
	metricNames := r.URL.Query()["metrics"]
	metric := r.URL.Query().Get("metric")
	if len(metricNames) == 0 && metric != "" {
		metricNames = []string{metric}
	}
	if len(metricNames) > 5 {
		http.Error(w, "at most five metrics may be selected", 400)
		return
	}
	for _, name := range metricNames {
		if len(name) > 80 || !metricRE.MatchString(name) {
			http.Error(w, "invalid metric name", 400)
			return
		}
	}
	if len(metric) > 80 || (metric != "" && !metricRE.MatchString(metric)) {
		http.Error(w, "invalid metric name", 400)
		return
	}
	metricRows, err := h.pool.Query(r.Context(), metricNamesSQL, deviceID)
	if err != nil {
		http.Error(w, "could not load history", 500)
		return
	}
	metrics := []string{}
	for metricRows.Next() {
		var name string
		if err = metricRows.Scan(&name); err != nil {
			metricRows.Close()
			http.Error(w, "could not load history", 500)
			return
		}
		metrics = append(metrics, name)
	}
	metricRows.Close()
	if err = metricRows.Err(); err != nil {
		http.Error(w, "could not load history", 500)
		return
	}
	if len(metrics) > 128 {
		http.Error(w, "device has too many distinct metrics to list", 422)
		return
	}
	metricLabels, customUnits, err := h.trackedMetricMetadata(r.Context(), deviceID, metrics)
	if err != nil {
		http.Error(w, "could not load tracked metric names", 500)
		return
	}
	if len(metricNames) == 0 {
		if seriesCatalog {
			http.Error(w, "select at least one metric to list its series", 400)
			return
		}
		writeJSON(w, History{MetricLabels: metricLabels, Range: rangeName, WindowStart: windowStart, WindowEnd: windowEnd, Metrics: metrics, Series: []Series{}})
		return
	}
	for _, metric := range metricNames {
		allowed := false
		for _, name := range metrics {
			if name == metric {
				allowed = true
				break
			}
		}
		if !allowed {
			http.Error(w, "metric not available for device", 404)
			return
		}
	}
	if seriesCatalog {
		h.historySeriesCatalog(w, r, deviceID, metricNames, customUnits)
		return
	}
	labels := r.URL.Query().Get("labels")
	if labels != "" {
		var values map[string]string
		if len(metricNames) != 1 || len(labels) > 16*1024 || json.Unmarshal([]byte(labels), &values) != nil || values == nil || len(values) > 8 {
			http.Error(w, "series labels require one metric and a label object", 400)
			return
		}
		for key, value := range values {
			if key == "" || len(key) > 64 || len(value) > 256 {
				http.Error(w, "invalid series label", 400)
				return
			}
		}
		encoded, _ := json.Marshal(values)
		labels = string(encoded)
	}
	// The registry bounds cardinality without scanning the raw JSON history.
	// Reserve one point per series for a partial bucket at either edge.
	var seriesCount int64
	if err := h.pool.QueryRow(r.Context(), `SELECT count(*) FROM (SELECT DISTINCT s.metric_name,s.labels
		FROM telemetry_metric_series s JOIN active_device_telemetry_sources i ON i.id=s.agent_id
		WHERE i.device_id=$1 AND s.metric_name=ANY($2::text[]) AND s.last_observed_at >= $3
			AND ($4='' OR s.labels=NULLIF($4,'')::jsonb)) s`, deviceID, metricNames, windowStart, labels).Scan(&seriesCount); err != nil {
		http.Error(w, "could not load history", 500)
		return
	}
	if seriesCount < int64(len(metricNames)) {
		seriesCount = int64(len(metricNames))
	}
	if seriesCount > maxHistorySeries {
		// Known from the registry, so there is no reason to run the query first.
		http.Error(w, "selected metrics produce too many label series; select fewer metrics", 422)
		return
	}
	binSeconds := historyBinSeconds(duration, seriesCount)
	// Summaries cover whole hours. Below that, raw samples give the detail and an
	// hourly row is only used where no summarised raw sample overlaps it.
	hourly := binSeconds >= 3600
	var hasRollup bool
	if err := h.pool.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM telemetry_metric_rollups r JOIN active_device_telemetry_sources i ON i.id=r.agent_id WHERE i.device_id=$1 AND r.bucket_start < $3 AND r.bucket_start + interval '1 hour' > $2 AND r.metric_name=ANY($4::text[]) AND ($5='' OR r.labels=NULLIF($5,'')::jsonb))`, deviceID, windowStart, windowEnd, metricNames, labels).Scan(&hasRollup); err != nil {
		http.Error(w, "could not load history", 500)
		return
	}
	binOrigin := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	if custom && binSeconds == 60 {
		binOrigin = windowStart
	}
	rawFilter, rollupFilter, withRolledHours := "", "", ""
	if hourly {
		// Rolled samples are already inside the hourly rows; only unrolled ones add to them.
		rawFilter = " AND t.rolled_at IS NULL"
	} else {
		withRolledHours = `, rolled_hours AS (SELECT DISTINCT date_bin('1 hour', t.observed_at, TIMESTAMPTZ '2000-01-01 00:00:00+00') AS hour FROM agent_telemetry t JOIN device_agents a ON a.id=t.agent_id WHERE t.rolled_at IS NOT NULL AND t.observed_at >= $2 AND t.observed_at <= $3)`
		rollupFilter = " AND NOT EXISTS (SELECT 1 FROM rolled_hours h WHERE h.hour=r.bucket_start)"
	}
	rows, err := h.pool.Query(r.Context(), `WITH device_agents AS (SELECT id FROM active_device_telemetry_sources WHERE device_id=$1)`+withRolledHours+`, raw AS (
		SELECT t.observed_at AS at,m->>'name' name,COALESCE(m->>'unit','') unit,COALESCE(NULLIF(m->'labels','null'::jsonb),'{}'::jsonb) labels,(m->>'value')::double precision value,NULL::double precision min,NULL::double precision max,1::bigint samples,$4::bigint source_resolution
	 FROM agent_telemetry t JOIN device_agents a ON a.id=t.agent_id CROSS JOIN LATERAL jsonb_array_elements(COALESCE(t.payload->'metrics','[]'::jsonb)) m WHERE t.observed_at >= $2 AND t.observed_at <= $3 AND m->>'name'=ANY($5::text[]) AND ($7='' OR COALESCE(NULLIF(m->'labels','null'::jsonb),'{}'::jsonb)=NULLIF($7,'')::jsonb)`+rawFilter+`
		UNION ALL SELECT r.bucket_start,r.metric_name,'',r.labels,r.sum_value/r.sample_count,r.min_value,r.max_value,r.sample_count,3600::bigint FROM telemetry_metric_rollups r JOIN device_agents a ON a.id=r.agent_id WHERE r.bucket_start >= $2 AND r.bucket_start + interval '1 hour' <= $3 AND r.metric_name=ANY($5::text[]) AND ($7='' OR r.labels=NULLIF($7,'')::jsonb)`+rollupFilter+`
	), binned AS (SELECT CASE WHEN raw.source_resolution=3600 AND $4<3600 THEN raw.at ELSE GREATEST(date_bin(($4 * interval '1 second'),raw.at,$6::timestamptz),$2::timestamptz) END at,name,max(unit) unit,labels,sum(value*samples)/sum(samples) value,min(COALESCE(min,value)) min,max(COALESCE(max,value)) max,sum(samples)::bigint samples,GREATEST(max(source_resolution),$4)::bigint source_resolution FROM raw GROUP BY 1,2,4)
	SELECT at,name,unit,labels,value,min,max,samples,source_resolution FROM binned WHERE at <= $3 ORDER BY name,labels,at LIMIT 20001`, deviceID, windowStart, windowEnd, binSeconds, metricNames, binOrigin, labels)
	if err != nil {
		http.Error(w, "could not load history", 500)
		return
	}
	defer rows.Close()
	seriesMap := map[string]*Series{}
	ordered := []*Series{}
	pointCount := 0
	for rows.Next() {
		pointCount++
		if pointCount > 20000 {
			http.Error(w, "metric history exceeds the response limit; choose a shorter range", 422)
			return
		}
		var at time.Time
		var name, unit string
		var labels []byte
		var value float64
		var min, max *float64
		var samples, sourceResolution int64
		if err = rows.Scan(&at, &name, &unit, &labels, &value, &min, &max, &samples, &sourceResolution); err != nil {
			http.Error(w, "could not load history", 500)
			return
		}
		key := name + "\x00" + string(labels)
		s := seriesMap[key]
		if s == nil {
			if len(ordered) >= 64 {
				http.Error(w, "selected metrics produce too many label series; select fewer metrics", 422)
				return
			}
			if knownUnit, ok := telemetry.MetricUnit(name); ok {
				unit = knownUnit
			} else if customUnit, ok := customUnits[name]; ok {
				unit = customUnit
			}
			s = &Series{Name: name, Unit: unit, Labels: labels, Points: []Point{}}
			seriesMap[key] = s
			ordered = append(ordered, s)
		}
		v := value
		s.Points = append(s.Points, Point{At: at, Value: &v, Min: min, Max: max, Samples: samples, ResolutionSeconds: sourceResolution})
	}
	if err = rows.Err(); err != nil {
		http.Error(w, "could not load history", 500)
		return
	}
	out := make([]Series, len(ordered))
	for i, s := range ordered {
		out[i] = *s
	}
	resolution := "one-minute samples"
	if hasRollup && binSeconds < 3600 {
		resolution = "one-minute samples and retained hourly summaries; partial summary hours are excluded"
	}
	effectiveResolution := binSeconds
	if hasRollup && effectiveResolution < 3600 {
		effectiveResolution = 3600
	}
	if binSeconds == 3600 {
		resolution = "hourly summaries; partial hours are excluded and exact sub-hour detail is unavailable"
	}
	if binSeconds > 3600 {
		resolution = strconv.FormatInt(binSeconds/3600, 10) + "-hour chart summaries from retained hourly data; zoom in for finer detail"
	}
	writeJSON(w, History{MetricLabels: metricLabels, Range: rangeName, WindowStart: windowStart, WindowEnd: windowEnd, Metrics: metrics, Series: out, ResolutionSeconds: effectiveResolution, Resolution: resolution})
}

// List label sets independently of the chart's series and point limits.
func (h *Handler) historySeriesCatalog(w http.ResponseWriter, r *http.Request, deviceID string, metrics []string, customUnits map[string]string) {
	rows, err := h.pool.Query(r.Context(), `
		WITH agents AS (SELECT id FROM active_device_telemetry_sources WHERE device_id=$1)
		SELECT metric_name,labels FROM telemetry_metric_series s JOIN agents a ON a.id=s.agent_id
		WHERE s.metric_name=ANY($2::text[])
		UNION
		SELECT metric.name,v.labels FROM agents a CROSS JOIN unnest($2::text[]) metric(name)
		CROSS JOIN LATERAL (
			WITH RECURSIVE variants AS (
				(SELECT labels FROM telemetry_metric_rollups WHERE agent_id=a.id AND metric_name=metric.name ORDER BY labels LIMIT 1)
				UNION ALL
				SELECT (SELECT r.labels FROM telemetry_metric_rollups r
					WHERE r.agent_id=a.id AND r.metric_name=metric.name AND r.labels>variants.labels ORDER BY r.labels LIMIT 1)
				FROM variants WHERE variants.labels IS NOT NULL
			) SELECT labels FROM variants WHERE labels IS NOT NULL
		) v
		UNION
		SELECT m->>'name',COALESCE(NULLIF(m->'labels','null'::jsonb),'{}'::jsonb)
		FROM agent_telemetry_latest t JOIN agents a ON a.id=t.agent_id
		CROSS JOIN LATERAL jsonb_array_elements(COALESCE(t.payload->'metrics','[]'::jsonb)) m
		WHERE m->>'name'=ANY($2::text[])
		ORDER BY 1,2`, deviceID, metrics)
	if err != nil {
		http.Error(w, "could not load metric series", 500)
		return
	}
	defer rows.Close()
	series := []Series{}
	for rows.Next() {
		item := Series{Points: []Point{}}
		if err := rows.Scan(&item.Name, &item.Labels); err != nil {
			http.Error(w, "could not load metric series", 500)
			return
		}
		if unit, ok := telemetry.MetricUnit(item.Name); ok {
			item.Unit = unit
		} else {
			item.Unit = customUnits[item.Name]
		}
		series = append(series, item)
	}
	if rows.Err() != nil {
		http.Error(w, "could not load metric series", 500)
		return
	}
	writeJSON(w, series)
}

// Storage keeps hourly detail for a year. Wide charts may combine hours to
// stay within the existing response limit; weighted sums and min/max survive.
func historyBinSeconds(duration time.Duration, series int64) int64 {
	if series < 1 {
		series = 1
	}
	if series > maxHistorySeries {
		series = maxHistorySeries
	}
	seconds := int64((duration + time.Second - 1) / time.Second)
	if duration <= 24*time.Hour {
		// Minute detail for the last few hours, five minutes for the day, coarser
		// only when many label series would exceed the point limit.
		minimum := int64(60)
		if duration > 6*time.Hour {
			minimum = 300
		}
		for _, bin := range []int64{60, 300, 900, 1800} {
			if bin >= minimum && series*(seconds/bin+2) <= maxHistoryPoints {
				return bin
			}
		}
		return 3600
	}
	pointsPerSeries := int64(maxHistoryPoints)/series - 2
	hours := (seconds + pointsPerSeries*3600 - 1) / (pointsPerSeries * 3600)
	if hours < 1 {
		hours = 1
	}
	return hours * 3600
}

const (
	maxHistorySeries = 64
	maxHistoryPoints = 20000
)

// metricNamesSQL lists the metric names a device has ever reported within
// retention. The rollup table is read with a skip scan over its primary key, one
// index probe per distinct name, because DISTINCT over every hourly row grows
// with a year of history and ran on every request.
const metricNamesSQL = `SELECT metric_name FROM (
	SELECT s.metric_name FROM telemetry_metric_series s JOIN active_device_telemetry_sources i ON i.id=s.agent_id WHERE i.device_id=$1
	UNION
	SELECT n.metric_name FROM active_device_telemetry_sources i CROSS JOIN LATERAL (
		WITH RECURSIVE names AS (
			(SELECT r.metric_name FROM telemetry_metric_rollups r WHERE r.agent_id=i.id ORDER BY r.metric_name LIMIT 1)
			UNION ALL
			SELECT (SELECT r.metric_name FROM telemetry_metric_rollups r WHERE r.agent_id=i.id AND r.metric_name > names.metric_name ORDER BY r.metric_name LIMIT 1) FROM names WHERE names.metric_name IS NOT NULL
		) SELECT metric_name FROM names WHERE metric_name IS NOT NULL
	) n WHERE i.device_id=$1
	UNION
	SELECT m->>'name' FROM agent_telemetry_latest t JOIN active_device_telemetry_sources i ON i.id=t.agent_id CROSS JOIN LATERAL jsonb_array_elements(COALESCE(t.payload->'metrics','[]'::jsonb)) m WHERE i.device_id=$1
) names ORDER BY 1 LIMIT 129`

var uuidRE = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
var metricRE = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

func (h *Handler) trackedMetricMetadata(ctx context.Context, deviceID string, metrics []string) (map[string]string, map[string]string, error) {
	var custom []string
	for _, name := range metrics {
		if strings.HasPrefix(name, "snmp_custom_") {
			custom = append(custom, name)
		}
	}
	if len(custom) == 0 {
		return nil, nil, nil
	}
	rows, err := h.pool.Query(ctx, `SELECT metric_name,display_name,CASE WHEN kind='counter' THEN COALESCE(NULLIF(unit,''),'1') || '/s' ELSE unit END
     FROM synology_tracked_metrics WHERE device_id=$1 AND metric_name=ANY($2::text[])`, deviceID, custom)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	labels, units := make(map[string]string, len(custom)), make(map[string]string, len(custom))
	for rows.Next() {
		var name, label, unit string
		if err := rows.Scan(&name, &label, &unit); err != nil {
			return nil, nil, err
		}
		labels[name], units[name] = label, unit
	}
	return labels, units, rows.Err()
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
