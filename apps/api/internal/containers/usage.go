package containers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/deranjer/vigara/apps/api/internal/auth"
	"github.com/deranjer/vigara/internal/protocol"
	"github.com/jackc/pgx/v5"
)

func (a *api) processes(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.Authz.Authorize(w, r, auth.PermDevicesRead); !ok {
		return
	}
	id := r.PathValue("agent")
	if !uuidPattern.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	var sample protocol.ProcessSample
	if err := a.Hub.Call(ctx, id, protocol.MethodProcesses, struct{}{}, &sample); err != nil {
		http.Error(w, "Live processes unavailable. Check Linux agent version, connectivity and process monitoring settings.", statusFor(err))
		return
	}
	if len(sample.Rows) > 1024 {
		http.Error(w, "Process response too large", 502)
		return
	}
	if r.URL.Query().Get("top") == "50" {
		memory := r.URL.Query().Get("focus") == "memory"
		sort.SliceStable(sample.Rows, func(i, j int) bool {
			x, y := sample.Rows[i], sample.Rows[j]
			if memory || (x.CPU == nil && y.CPU == nil) {
				return x.RSS > y.RSS
			}
			return x.CPU != nil && (y.CPU == nil || *x.CPU > *y.CPU)
		})
		if len(sample.Rows) > 50 {
			sample.Rows = sample.Rows[:50]
			sample.Partial = true
		}
	}
	respond(w, 200, sample)
}

type measure struct {
	Count   int       `json:"count"`
	Average float64   `json:"average"`
	Peak    float64   `json:"peak"`
	PeakAt  time.Time `json:"peakAt"`
	First   float64   `json:"first"`
	Last    float64   `json:"last"`
}

func (m *measure) add(v float64, t time.Time) {
	if m.Count == 0 {
		m.First = v
	}
	if m.Count == 0 || v > m.Peak {
		m.Peak = v
		m.PeakAt = t
	}
	m.Last = v
	m.Count++
	m.Average += (v - m.Average) / float64(m.Count)
}

type consumer struct {
	Name    string  `json:"name"`
	ID      string  `json:"id"`
	Project string  `json:"project,omitempty"`
	CPU     measure `json:"cpu"`
	Memory  measure `json:"memory"`
}

// Peak rows all come from the same report, unlike each workload's independent maximum.
type peakRow struct {
	ID     string   `json:"id"`
	CPU    *float64 `json:"cpu,omitempty"`
	Memory *float64 `json:"memory,omitempty"`
}
type usageReport struct {
	AtPeak    []peakRow          `json:"atPeak,omitempty"`
	PeakCores []int              `json:"peakCores,omitempty"`
	PeakStats map[string]float64 `json:"peakStats,omitempty"`
	PeakAt    time.Time          `json:"peakAt,omitempty"`

	Start        time.Time               `json:"start"`
	End          time.Time               `json:"end"`
	Samples      int                     `json:"samples"`
	Cores        int                     `json:"cores"`
	CoreUsage    []int                   `json:"coreUsage,omitempty"`
	Host         map[string]*measure     `json:"host"`
	DockerCPU    measure                 `json:"dockerCpu"`
	DockerMemory measure                 `json:"dockerMemory"`
	Consumers    []*consumer             `json:"consumers"`
	Processes    *protocol.ProcessSample `json:"processes,omitempty"`
	Spikes       []time.Time             `json:"spikes,omitempty"`
	Backups      []time.Time             `json:"backupStarts,omitempty"`
}
type sampleTotal struct {
	cpu, mem       float64
	hasCPU, hasMem bool
}

func (u *usageReport) observe(s protocol.TelemetrySnapshot, byStack bool, focus string, groups map[string]*consumer) {
	t := s.ObservedAt
	if u.Samples == 0 {
		u.Start = t
	}
	u.End = t
	u.Samples++
	u.Cores = s.Host.LogicalCPUs
	u.CoreUsage = s.Cores
	inventory := map[string]protocol.DockerContainer{}
	for _, c := range s.DockerContainers {
		inventory[c.ID] = c
	}
	// Sum simultaneous values first. Adding independent peaks overstates stack usage.
	totals := map[*consumer]sampleTotal{}
	var docker sampleTotal
	for _, m := range s.Metrics {
		if strings.HasPrefix(m.Name, "cpu_") || strings.HasPrefix(m.Name, "memory_") {
			if len(m.Labels) > 0 {
				continue
			}
			if u.Host[m.Name] == nil {
				u.Host[m.Name] = &measure{}
			}
			u.Host[m.Name].add(m.Value, t)
			continue
		}
		if m.Name != "docker_cpu_capacity_used_percent" && m.Name != "docker_memory_usage_bytes" {
			continue
		}
		id := m.Labels["container_id"]
		if id == "" {
			continue
		}
		c := inventory[id]
		name := c.Name
		if name == "" {
			name = id[:min(12, len(id))]
		}
		if byStack && c.Project != "" {
			name = c.Project
			id = "stack/" + name
		}
		if groups[id] == nil {
			groups[id] = &consumer{Name: name, ID: id, Project: c.Project}
		}
		row := groups[id]
		v := totals[row]
		if m.Name == "docker_cpu_capacity_used_percent" {
			v.cpu += m.Value
			docker.cpu += m.Value
			v.hasCPU = true
			docker.hasCPU = true
		} else {
			v.mem += m.Value
			docker.mem += m.Value
			v.hasMem = true
			docker.hasMem = true
		}
		totals[row] = v
	}
	for row, v := range totals {
		if v.hasCPU {
			row.CPU.add(v.cpu, t)
		}
		if v.hasMem {
			row.Memory.add(v.mem, t)
		}
	}
	if m := u.Host[focus]; m != nil && m.PeakAt.Equal(t) {
		u.PeakAt = t
		u.PeakCores = s.Cores
		u.PeakStats = map[string]float64{}
		for _, metric := range s.Metrics {
			if len(metric.Labels) == 0 && u.Host[metric.Name] != nil {
				u.PeakStats[metric.Name] = metric.Value
			}
		}
		u.AtPeak = u.AtPeak[:0]
		for row, v := range totals {
			p := peakRow{ID: row.ID}
			if v.hasCPU {
				p.CPU = &v.cpu
			}
			if v.hasMem {
				p.Memory = &v.mem
			}
			u.AtPeak = append(u.AtPeak, p)
		}
	}
	if docker.hasCPU {
		u.DockerCPU.add(docker.cpu, t)
	}
	if docker.hasMem {
		u.DockerMemory.add(docker.mem, t)
	}
}

func (a *api) usage(w http.ResponseWriter, r *http.Request) {
	user, ok := a.Authz.Authorize(w, r, auth.PermDevicesRead)
	if !ok {
		return
	}
	if !user.Can(auth.PermContainersRead) {
		http.Error(w, "Container access required", 403)
		return
	}
	id := r.PathValue("agent")
	if !uuidPattern.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	if (q.Get("group") != "" && q.Get("group") != "stack" && q.Get("group") != "container") || (q.Get("focus") != "" && q.Get("focus") != "memory" && q.Get("focus") != "cpu") {
		http.Error(w, "Choose container or stack and cpu or memory", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	w.Header().Set("Cache-Control", "no-store")
	if q.Get("range") == "7d" {
		a.weekly(w, ctx, id)
		return
	}
	var start, end time.Time
	if q.Get("since") != "" || q.Get("until") != "" {
		start, _ = time.Parse(time.RFC3339, q.Get("since"))
		end, _ = time.Parse(time.RFC3339, q.Get("until"))
		if start.IsZero() || !end.After(start) || end.Sub(start) > 24*time.Hour {
			http.Error(w, "Use an RFC3339 interval up to 24 hours", 400)
			return
		}
	}
	u, err := a.readUsage(ctx, id, start, end, q.Get("group") == "stack", q.Get("focus") == "memory")
	if err != nil {
		http.Error(w, "Could not read resource history. Try a shorter interval.", 503)
		return
	}
	respond(w, 200, u)
}

func (a *api) readUsage(ctx context.Context, id string, start, end time.Time, stack, memory bool) (usageReport, error) {
	u := usageReport{Host: map[string]*measure{}, Consumers: []*consumer{}}
	focus := "cpu_used_percent"
	if memory {
		focus = "memory_used_percent"
	}
	groups := map[string]*consumer{}
	// Narrow the payload before transferring it, especially on Docker-heavy hosts.
	const columns = `SELECT observed_at,coalesce((payload#>>'{host,logicalCpus}')::int,0),payload->'cores',payload->'dockerContainers',
 jsonb_path_query_array(payload,'$.metrics[*] ? (@.name starts with "cpu_" || @.name starts with "memory_" || @.name == "docker_cpu_capacity_used_percent" || @.name == "docker_memory_usage_bytes")') FROM `
	var rows pgx.Rows
	var err error
	if start.IsZero() {
		rows, err = a.Pool.Query(ctx, columns+"agent_telemetry_latest WHERE agent_id=$1", id)
	} else {
		rows, err = a.Pool.Query(ctx, columns+"agent_telemetry WHERE agent_id=$1 AND observed_at >= $2 AND observed_at < $3 ORDER BY observed_at LIMIT 14401", id, start, end)
	}
	if err != nil {
		return u, err
	}
	defer rows.Close()
	for rows.Next() {
		var s protocol.TelemetrySnapshot

		var perCore, inventory, metrics []byte
		if err = rows.Scan(&s.ObservedAt, &s.Host.LogicalCPUs, &perCore, &inventory, &metrics); err != nil {
			return u, err
		}
		if len(perCore) > 0 {
			if err = json.Unmarshal(perCore, &s.Cores); err != nil {
				return u, err
			}
		}
		if len(inventory) > 0 {
			if err = json.Unmarshal(inventory, &s.DockerContainers); err != nil {
				return u, err
			}
		}
		if err = json.Unmarshal(metrics, &s.Metrics); err != nil {
			return u, err
		}
		u.observe(s, stack, focus, groups)
		if len(groups) > 1024 || u.Samples > 14400 {
			return u, errors.New("resource interval too large")
		}
	}
	if err = rows.Err(); err != nil {
		return u, err
	}
	for _, c := range groups {
		u.Consumers = append(u.Consumers, c)
	}
	sort.Slice(u.Consumers, func(i, j int) bool { return u.Consumers[i].ID < u.Consumers[j].ID })
	target := u.PeakAt
	if target.IsZero() {
		target = u.End
	}
	if start.IsZero() {
		start = u.End.Add(-2 * time.Minute)
		end = u.End.Add(time.Second)
	}
	if target.IsZero() {
		target = start.Add(end.Sub(start) / 2)
	}
	// Avoid attributing an old or disconnected process sample to another spike.
	sampleStart, sampleEnd := start, end
	if u.Samples > 0 {
		if t := target.Add(-90 * time.Second); t.After(sampleStart) {
			sampleStart = t
		}
		if t := target.Add(90 * time.Second); t.Before(sampleEnd) {
			sampleEnd = t
		}
	}
	var data string
	err = a.Pool.QueryRow(ctx, `SELECT payload FROM process_samples WHERE agent_id=$1 AND observed_at >= $2 AND observed_at < $3 ORDER BY abs(extract(epoch FROM observed_at-$4::timestamptz)) LIMIT 1`, id, sampleStart, sampleEnd, target).Scan(&data)
	if err == nil {
		if err = json.Unmarshal([]byte(data), &u.Processes); err != nil {
			return u, err
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return u, err
	}
	err = a.Pool.QueryRow(ctx, `SELECT ARRAY(SELECT observed_at FROM process_samples WHERE agent_id=$1 AND spike AND observed_at>=now()-interval '30 days' ORDER BY observed_at DESC LIMIT 100),
 ARRAY(SELECT a.leased_at FROM backup_job_attempts a JOIN backup_jobs j ON a.job_id=j.id WHERE j.agent_id=$1 AND a.leased_at >= $2 AND a.leased_at < $3 ORDER BY a.leased_at DESC LIMIT 20)`, id, start, end).Scan(&u.Spikes, &u.Backups)
	return u, err
}

// Use completed hourly rollups for week-long investigations, never scan a week of raw JSON.
func (a *api) weekly(w http.ResponseWriter, ctx context.Context, id string) {
	rows, err := a.Pool.Query(ctx, `WITH daily AS (
 SELECT labels->>'container_id' AS cid,date_trunc('day',bucket_start AT TIME ZONE 'UTC') AS day,
 sum(sum_value)/sum(sample_count) AS bytes FROM telemetry_metric_rollups
 WHERE agent_id=$1 AND metric_name='docker_memory_usage_bytes' AND bucket_start>=now()-interval '7 days'
 GROUP BY 1,2), trends AS (
 SELECT cid,jsonb_object_agg(to_char(day,'YYYY-MM-DD'),round(bytes)) AS daily,
 (array_agg(bytes ORDER BY day DESC))[1]-(array_agg(bytes ORDER BY day))[1] AS growth FROM daily GROUP BY cid)
 SELECT cid,coalesce(c->>'name',''),daily,growth FROM trends LEFT JOIN agent_telemetry_latest l ON l.agent_id=$1
 LEFT JOIN LATERAL jsonb_array_elements(l.payload->'dockerContainers') c ON c->>'id'=cid
 ORDER BY growth DESC LIMIT 100`, id)
	if err != nil {
		http.Error(w, "History unavailable", 503)
		return
	}
	defer rows.Close()
	result := []map[string]any{}
	for rows.Next() {
		var cid, name string
		var daily json.RawMessage
		var growth float64
		if rows.Scan(&cid, &name, &daily, &growth) != nil {
			http.Error(w, "History unavailable", 503)
			return
		}
		result = append(result, map[string]any{"id": cid, "name": name, "dailyMeanBytesUTC": daily, "changeBytes": growth})
	}
	if rows.Err() != nil {
		http.Error(w, "History unavailable", 503)
		return
	}
	respond(w, 200, map[string]any{"containers": result})
}
