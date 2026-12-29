package collector

import (
	"bufio"
	"context"
	"errors"
	"io"
	"math"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/deranjer/vigara/internal/protocol"
	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/host"
	"github.com/shirou/gopsutil/v4/load"
	"github.com/tklauser/go-sysconf"
)

type resourceSampler struct {
	processes         processSampler
	times             []cpu.TimesStat
	swapIn, swapOut   uint64
	swapAt, lastSpike time.Time
}

func threshold(key string, fallback float64) float64 {
	if v, err := strconv.ParseFloat(os.Getenv(key), 64); err == nil && v > 0 && v <= 100 {
		return v
	}
	return fallback
}

func (r *resourceSampler) collect(ctx context.Context, s *protocol.TelemetrySnapshot) {
	add := func(name string, v float64, unit string) {
		if len(s.Metrics) < 512 && v >= 0 && !math.IsInf(v, 0) && (!strings.HasSuffix(name, "percent") || v <= 100) {
			s.Metrics = append(s.Metrics, protocol.TelemetryMetric{Name: name, Value: math.Round(v*100) / 100, Unit: unit})
		}
	}
	r.collectMemory(s.ObservedAt, add)
	r.collectCPU(ctx, s, add)
	r.collectProcesses(ctx, s)
}

func (r *resourceSampler) collectMemory(now time.Time, add func(string, float64, string)) {
	info := procCounters("/proc/meminfo", "AnonPages:", "Cached:", "Buffers:", "Slab:", "KernelStack:", "SwapTotal:", "SwapFree:")
	for _, key := range []struct{ field, metric string }{
		{"AnonPages:", "memory_anonymous_bytes"}, {"Cached:", "memory_cache_bytes"}, {"Buffers:", "memory_buffers_bytes"},
		{"Slab:", "memory_slab_bytes"}, {"KernelStack:", "memory_kernel_stack_bytes"}, {"SwapTotal:", "memory_swap_total_bytes"},
	} {
		if v, ok := info[key.field]; ok {
			add(key.metric, float64(v)*1024, "By")
		}
	}
	total, hasTotal := info["SwapTotal:"]
	free, hasFree := info["SwapFree:"]
	if hasTotal && hasFree && free <= total {
		add("memory_swap_used_bytes", float64(total-free)*1024, "By")
	}
	vm := procCounters("/proc/vmstat", "pswpin", "pswpout", "oom_kill")
	if v, ok := vm["oom_kill"]; ok {
		add("memory_oom_kills_total", float64(v), "1")
	}
	in, hasIn := vm["pswpin"]
	out, hasOut := vm["pswpout"]
	if hasIn && hasOut {
		if dt := now.Sub(r.swapAt); !r.swapAt.IsZero() && dt > 0 && in >= r.swapIn && out >= r.swapOut {
			bytesPerPage := float64(os.Getpagesize())
			add("memory_swap_in_bytes_per_second", float64(in-r.swapIn)*bytesPerPage/dt.Seconds(), "By/s")
			add("memory_swap_out_bytes_per_second", float64(out-r.swapOut)*bytesPerPage/dt.Seconds(), "By/s")
		}
		r.swapIn, r.swapOut, r.swapAt = in, out, now
	}
	if data, e := os.ReadFile("/proc/pressure/memory"); e == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "some avg10=") {
				if v, e := strconv.ParseFloat(strings.Fields(line)[1][6:], 64); e == nil {
					add("memory_pressure_10s_percent", v, "%")
				}
			}
		}
	}
}

func procCounters(path string, keys ...string) map[string]uint64 {
	values := make(map[string]uint64, len(keys))
	data, err := os.ReadFile(path)
	if err != nil {
		return values
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		field, rest, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		for _, key := range keys {
			if field != key {
				continue
			}
			raw, _, _ := strings.Cut(strings.TrimSpace(rest), " ")
			if v, e := strconv.ParseUint(raw, 10, 64); e == nil {
				values[key] = v
			}
			break
		}
	}
	return values
}

func (r *resourceSampler) collectCPU(ctx context.Context, s *protocol.TelemetrySnapshot, add func(string, float64, string)) {
	if l, e := load.AvgWithContext(ctx); e == nil {
		add("cpu_load_1m", l.Load1, "1")
		add("cpu_load_5m", l.Load5, "1")
		add("cpu_load_15m", l.Load15, "1")
	}
	if ts, e := cpu.TimesWithContext(ctx, true); e == nil {
		if len(ts) == len(r.times) {
			var total, user, system, wait, steal float64
			for i, t := range ts {
				p := r.times[i]
				// Guest time is already counted under user/nice on Linux.
				u, k, w, st := t.User-p.User+t.Nice-p.Nice, t.System-p.System+t.Irq-p.Irq+t.Softirq-p.Softirq, max(0, t.Iowait-p.Iowait), t.Steal-p.Steal
				d := u + k + w + st + t.Idle - p.Idle
				if d <= 0 || p.CPU != t.CPU {
					s.Cores = nil
					total = 0
					break
				}
				if i < 256 {
					s.Cores = append(s.Cores, int(math.Round(min(100, max(0, 100*(u+k+st)/d)))))
				}
				total += d
				user += u
				system += k
				wait += w
				steal += st
			}
			if total > 0 {
				add("cpu_user_percent", 100*user/total, "%")
				add("cpu_system_percent", 100*system/total, "%")
				add("cpu_iowait_percent", 100*wait/total, "%")
				add("cpu_steal_percent", 100*steal/total, "%")
			}
		}
		r.times = ts
	}
}

func (r *resourceSampler) collectProcesses(ctx context.Context, s *protocol.TelemetrySnapshot) {
	if !processEnabled() {
		return
	}
	spike := false
	cpuLimit, memLimit := threshold("VIGARA_SPIKE_CPU", 85), threshold("VIGARA_SPIKE_MEMORY", 90)
	for _, m := range s.Metrics {
		if (m.Name == "cpu_used_percent" && m.Value >= cpuLimit) || (m.Name == "memory_used_percent" && m.Value >= memLimit) {
			spike = s.ObservedAt.Sub(r.lastSpike) >= 15*time.Minute
		}
	}
	if !spike && s.ObservedAt.Sub(r.processes.at) < 30*time.Second {
		return
	}
	sample, err := r.processes.scan(ctx, s.ObservedAt)
	if err != nil {
		return
	}
	n := 10
	if spike {
		n = 30
		r.lastSpike = s.ObservedAt
		sample.Spike = true
	}
	sample.Rows = leaders(sample.Rows, n)
	enrich(ctx, sample.Rows)
	s.Processes = &sample
}

func processEnabled() bool { return !strings.EqualFold(os.Getenv("VIGARA_PROCESSES_ENABLED"), "false") }

type ticks struct{ start, total uint64 }
type processSampler struct {
	at       time.Time
	previous map[int]ticks
}

var hz = func() uint64 {
	v, e := sysconf.Sysconf(sysconf.SC_CLK_TCK)
	if e != nil || v <= 0 {
		return 100
	}
	return uint64(v)
}()

func parseStat(data string, pid int, boot uint64, prev ticks, dt float64) (protocol.Process, ticks, bool) {
	var p protocol.Process
	var t ticks
	left, right := strings.IndexByte(data, '('), strings.LastIndexByte(data, ')')
	if left < 0 || right <= left {
		return p, t, false
	}
	f := strings.Fields(data[right+1:])
	if len(f) < 22 {
		return p, t, false
	}
	u, e1 := strconv.ParseUint(f[11], 10, 64)
	k, e2 := strconv.ParseUint(f[12], 10, 64)
	start, e3 := strconv.ParseUint(f[19], 10, 64)
	rss, e4 := strconv.ParseUint(f[21], 10, 64)
	if e1 != nil || e2 != nil || e3 != nil || e4 != nil {
		return p, t, false
	}
	t = ticks{start, u + k}
	p = protocol.Process{PID: pid, Name: truncate(strings.ToValidUTF8(data[left+1:right], "?"), 64), Started: int64(boot + start/hz), RSS: rss * uint64(os.Getpagesize())}
	if dt > 0 && prev.start == start && prev.total <= t.total && prev.start != 0 {
		v := math.Round(1000*float64(t.total-prev.total)/float64(hz)/dt) / 10
		p.CPU = &v
	}
	return p, t, true
}

func (s *processSampler) scan(ctx context.Context, now time.Time) (protocol.ProcessSample, error) {
	result := protocol.ProcessSample{ObservedAt: now, Rows: []protocol.Process{}}
	boot, err := host.BootTimeWithContext(ctx)
	if err != nil {
		return result, err
	}
	dir, err := os.Open("/proc")
	if err != nil {
		return result, err
	}
	defer dir.Close()
	names, err := dir.Readdirnames(8448)
	if err != nil {
		return result, err
	}
	result.Partial = len(names) == 8448
	next := make(map[int]ticks, len(names))
	deadline := time.Now().Add(250 * time.Millisecond)
	for _, name := range names {
		pid, e := strconv.Atoi(name)
		if e != nil {
			continue
		}
		if ctx.Err() != nil || time.Now().After(deadline) || len(next) >= 8192 {
			result.Partial = true
			break
		}
		data, e := os.ReadFile("/proc/" + name + "/stat")
		if e != nil {
			continue
		}
		p, t, ok := parseStat(string(data), pid, boot, s.previous[pid], now.Sub(s.at).Seconds())
		if !ok {
			continue
		}
		next[pid] = t
		result.Rows = append(result.Rows, p)
	}
	s.previous, s.at = next, now
	return result, nil
}

var containerPattern = regexp.MustCompile(`(?m)(?:/|docker-|cri-containerd-|libpod-)([0-9a-f]{64})(?:\.scope|/|$)`)

// Resolve only local users. NSS lookups per PID can trigger remote requests.
func localUsers() map[string]string {
	users := map[string]string{}
	f, err := os.Open("/etc/passwd")
	if err != nil {
		return users
	}
	defer f.Close()
	scanner := bufio.NewScanner(io.LimitReader(f, 256<<10))
	for scanner.Scan() {
		parts := strings.SplitN(scanner.Text(), ":", 4)
		if len(parts) == 4 && len(parts[0]) <= 64 && strings.ToValidUTF8(parts[0], "") == parts[0] {
			users[parts[2]] = parts[0]
		}
	}
	return users
}

func enrich(ctx context.Context, rows []protocol.Process) {
	users := localUsers()
	for i := range rows {
		if ctx.Err() != nil {
			return
		}
		p := &rows[i]
		path := "/proc/" + strconv.Itoa(p.PID)
		if data, e := os.ReadFile(path + "/status"); e == nil {
			for _, line := range strings.Split(string(data), "\n") {
				if strings.HasPrefix(line, "Uid:") {
					if fields := strings.Fields(line); len(fields) > 2 {
						p.User = fields[2]
						if name := users[p.User]; name != "" {
							p.User = name
						}
					}
					break
				}
			}
		}
		if data, e := os.ReadFile(path + "/cgroup"); e == nil {
			if m := containerPattern.FindStringSubmatch(strings.TrimSpace(string(data))); len(m) > 1 {
				p.Container = m[1][:12]
			}
		}
	}
}

func leaders(rows []protocol.Process, n int) []protocol.Process {
	out := make([]protocol.Process, 0, 2*n)
	seen := map[int]bool{}
	sort.Slice(rows, func(i, j int) bool { return rows[i].CPU != nil && (rows[j].CPU == nil || *rows[i].CPU > *rows[j].CPU) })
	for _, p := range rows[:min(n, len(rows))] {
		if p.CPU != nil && *p.CPU > 0 {
			out = append(out, p)
			seen[p.PID] = true
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].RSS > rows[j].RSS })
	for _, p := range rows[:min(n, len(rows))] {
		if !seen[p.PID] {
			out = append(out, p)
		}
	}
	return out
}

// Keep on-demand baselines separate so a browser cannot shorten the history interval.
var live struct {
	sync.Mutex
	sampler processSampler
	sample  protocol.ProcessSample
}

func LiveProcesses(ctx context.Context) (any, error) {
	if !processEnabled() {
		return nil, errors.New("process monitoring disabled")
	}
	live.Lock()
	defer live.Unlock()
	if time.Since(live.sample.ObservedAt) < 2*time.Second {
		return live.sample, nil
	}
	// A long pause should not turn the next live CPU reading into a multi-hour average.
	if time.Since(live.sampler.at) > 10*time.Second {
		live.sampler = processSampler{}
	}
	sample, e := live.sampler.scan(ctx, time.Now().UTC())
	if e != nil {
		return nil, e
	}
	if len(sample.Rows) > 1024 {
		sample.Rows = leaders(sample.Rows, 512)
		sample.Partial = true
	}
	enrich(ctx, sample.Rows)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	live.sample = sample
	return sample, nil
}
