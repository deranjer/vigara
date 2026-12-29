import { useEffect, useState } from 'react'
import {
  Alert,
  Button,
  Group,
  Loader,
  SegmentedControl,
  Select,
  Stack,
  Table,
  Text,
  TextInput,
  UnstyledButton,
} from '@mantine/core'
import { runLimited } from './container-utils'
import { getJson, type Device } from './device-types'
import { formatDockerMemory as bytes, formatMetric, metricUnit } from './metric-utils'
import type { OverviewDevice } from './overview-utils'
import { route, type Route } from './route'
import { Panel } from './ui'
import {
  currentRows,
  pct,
  peakRows,
  reportRows,
  sortedBy,
  usageURL,
  type Process,
  type Report,
  type Row,
  type Sample,
  type WindowRange,
} from './resource-usage'

function Ranking({
  rows,
  metric,
  onNavigate,
  fleet = false,
  limit = 8,
}: {
  rows: Row[]
  metric: 'cpu' | 'memory'
  onNavigate?: (r: Route) => void
  fleet?: boolean
  limit?: number
}) {
  const list = sortedBy(
    rows.filter((r) => r[metric] != null),
    (r) => r[metric],
    true,
  ).slice(0, limit)
  if (!list.length)
    return (
      <Text size="sm" c="dimmed">
        No container samples for this selection.
      </Text>
    )
  const max = list[0][metric] || 1
  return (
    <div className="table-scroll">
      <Table className="vg-table" verticalSpacing={7}>
        <Table.Thead>
          <Table.Tr>
            <Table.Th>Workload</Table.Th>
            <Table.Th ta="right">Host CPU</Table.Th>
            <Table.Th ta="right">Memory</Table.Th>
          </Table.Tr>
        </Table.Thead>
        <Table.Tbody>
          {list.map((r) => (
            <Table.Tr key={r.agent + '/' + r.id}>
              <Table.Td>
                <Stack gap={4}>
                  {onNavigate ? (
                    <UnstyledButton
                      fw={600}
                      size="sm"
                      onClick={() => onNavigate(r.stack ? route('stacks', r.name) : route('containers', r.agent, r.name))}
                    >
                      {r.name}
                    </UnstyledButton>
                  ) : (
                    <b>{r.name}</b>
                  )}
                  {r.delta != null && (
                    <Text size="xs" c="dimmed">
                      {r.delta >= 0 ? '+' : '−'}
                      {metric === 'cpu' ? Math.abs(r.delta).toFixed(1) + ' pp' : bytes(Math.abs(r.delta))} vs average
                    </Text>
                  )}
                  {fleet && (
                    <Text size="xs" c="dimmed">
                      {r.device}
                    </Text>
                  )}
                  <span className="vg-bar" style={{ width: '100%' }}>
                    <i data-tone="info" style={{ width: ((r[metric] ?? 0) / max) * 100 + '%' }} />
                  </span>
                </Stack>
              </Table.Td>
              <Table.Td ta="right" className="vg-num">
                {r.cpu == null ? '—' : pct(r.cpu)}
                {r.cpu != null && !!r.cores && (
                  <Text size="xs" c="dimmed">
                    {((r.cpu * r.cores) / 100).toFixed(2)} cores
                  </Text>
                )}
              </Table.Td>
              <Table.Td ta="right" className="vg-num">
                {r.memory == null ? '—' : bytes(r.memory)}
              </Table.Td>
            </Table.Tr>
          ))}
        </Table.Tbody>
      </Table>
    </div>
  )
}
export function Consumers({
  devices,
  onNavigate,
  fleet = false,
}: {
  devices: OverviewDevice[]
  onNavigate: (r: Route) => void
  fleet?: boolean
}) {
  const [metric, setMetric] = useState<'cpu' | 'memory'>('cpu')
  const [group, setGroup] = useState('Containers')
  const [range, setRange] = useState('Now')
  const [stat, setStat] = useState<'average' | 'peak'>('average')
  const [history, setHistory] = useState<{ reports: Map<string, Report>; failed: number }>()
  const stack = group === 'Stacks'
  const agents = devices
    .flatMap((d) => (d.agentId ? [d.agentId] : []))
    .sort()
    .join(',')
  useEffect(() => {
    if (range === 'Now') return
    const controller = new AbortController()
    setHistory(undefined)
    const end = Date.now(),
      start = end - (range === '1h' ? 1 : 24) * 3600000
    const reports = new Map<string, Report>()
    let failed = 0
    void runLimited(agents.split(',').filter(Boolean), 2, async (id) => {
      if (controller.signal.aborted) return
      try {
        reports.set(id, await getJson<Report>(usageURL(id, { start, end }, stack), controller.signal))
      } catch {
        failed++
      }
    }).then(() => {
      if (!controller.signal.aborted) setHistory({ reports, failed })
    })
    return () => controller.abort()
  }, [agents, range, stack])
  const rows =
    range === 'Now'
      ? currentRows(devices, stack)
      : devices.flatMap((d) => {
          const r = d.agentId && history?.reports.get(d.agentId)
          return r ? reportRows(r, d.agentId!, d.name, stat) : []
        })
  return (
    <Panel
      title="Top consumers"
      actions={
        <SegmentedControl
          size="xs"
          aria-label="Rank by"
          data={[
            { label: 'CPU', value: 'cpu' },
            { label: 'Memory', value: 'memory' },
          ]}
          value={metric}
          onChange={(v) => setMetric(v as typeof metric)}
        />
      }
    >
      <Stack gap="xs">
        <Group gap="xs">
          <SegmentedControl
            size="xs"
            aria-label="Group by"
            value={group}
            onChange={setGroup}
            data={['Containers', 'Stacks']}
          />
          <SegmentedControl
            size="xs"
            aria-label="Usage interval"
            value={range}
            onChange={setRange}
            data={['Now', '1h', '24h']}
          />
          {range !== 'Now' && (
            <SegmentedControl
              size="xs"
              aria-label="Statistic"
              value={stat}
              onChange={(v) => setStat(v as typeof stat)}
              data={[
                { value: 'average', label: 'Average' },
                { value: 'peak', label: 'Peak' },
              ]}
            />
          )}
        </Group>
        {range !== 'Now' && !history ? (
          <Loader size="sm" />
        ) : (
          <Ranking rows={rows} metric={metric} fleet={fleet} onNavigate={onNavigate} limit={6} />
        )}
        {range !== 'Now' && !!history?.failed && (
          <Text size="xs" c="orange">
            History unavailable for {history.failed} devices.
          </Text>
        )}
        {stack && (
          <Text size="xs" c="dimmed">
            Containers without a reported Compose project appear individually.
          </Text>
        )}
        {fleet && (
          <Button size="compact-xs" variant="subtle" onClick={() => onNavigate(route('containers'))}>
            All containers
          </Button>
        )}
      </Stack>
    </Panel>
  )
}

const sections = [
  [
    'CPU time',
    ['cpu_user_percent', 'User'],
    ['cpu_system_percent', 'System'],
    ['cpu_iowait_percent', 'I/O wait'],
    ['cpu_steal_percent', 'Steal'],
    ['cpu_load_1m', 'Load · 1 min'],
    ['cpu_load_5m', 'Load · 5 min'],
    ['cpu_load_15m', 'Load · 15 min'],
  ],
  [
    'Memory',
    ['memory_available_bytes', 'Available'],
    ['memory_anonymous_bytes', 'Anonymous'],
    ['memory_cache_bytes', 'Page cache'],
    ['memory_buffers_bytes', 'Buffers'],
    ['memory_slab_bytes', 'Kernel slab'],
    ['memory_kernel_stack_bytes', 'Kernel stacks'],
  ],
  [
    'Memory pressure',
    ['memory_swap_used_bytes', 'Swap used'],
    ['memory_swap_total_bytes', 'Swap total'],
    ['memory_swap_in_bytes_per_second', 'Swap in'],
    ['memory_swap_out_bytes_per_second', 'Swap out'],
    ['memory_pressure_10s_percent', 'Stalled · 10 s'],
    ['memory_oom_kills_total', 'OOM kills since boot'],
  ],
] as const

export function Breakdown({ device }: { device: Device }) {
  const metrics = device.latest?.metrics ?? []
  const value = (name: string) => metrics.find((m) => m.name === name)?.value
  const docker = currentRows([device], false)
  const cpu = value('cpu_used_percent')
  const total = docker.reduce((v, r) => v + (r.cpu ?? 0), 0)
  const cores = device.latest?.cores
  return (
    <Panel title="Host resources">
      <Stack gap="sm">
        {cpu != null && docker.some((r) => r.cpu != null) && (
          <Text size="sm">
            Host CPU <b>{pct(cpu)}</b> · Docker <b>{pct(total)}</b> · Unattributed <b>≈ {pct(Math.max(0, cpu - total))}</b>
          </Text>
        )}
        {docker.some((r) => r.memory != null) && (
          <Text size="sm">
            Docker working set <b>{bytes(docker.reduce((v, r) => v + (r.memory ?? 0), 0))}</b>
          </Text>
        )}
        <Text size="xs" c="dimmed">
          Docker totals use reported containers. Sampling times and memory accounting differ from the host.
        </Text>
        {sections.map(([title, ...fields]) => {
          const entries = fields.filter(([key]) => value(key) != null)
          return entries.length ? (
            <div key={title}>
              <Text fw={600} size="sm">
                {title}
              </Text>
              <dl className="vg-kv">
                {entries.map(([key, label]) => (
                  <div key={key}>
                    <dt>{label}</dt>
                    <dd className="vg-num">
                      {key.endsWith('_bytes') ? bytes(value(key)!) : formatMetric(value(key)!, metricUnit(key), 'B/s')}
                    </dd>
                  </div>
                ))}
              </dl>
            </div>
          ) : null
        })}
        {!!cores?.length && (
          <details>
            <summary>Logical CPUs · {cores.length} reported</summary>
            <Group gap="xs" mt="xs">
              {cores.map((v, i) => (
                <Text key={i} size="xs" c={v >= 90 ? 'orange' : undefined} className="vg-num">
                  #{i} · {v}%
                </Text>
              ))}
            </Group>
          </details>
        )}
      </Stack>
    </Panel>
  )
}

function ProcessTable({ sample, device, initial = 'cpu' }: { sample: Sample; device: Device; initial?: 'cpu' | 'rss' }) {
  const [search, setSearch] = useState('')
  const [scope, setScope] = useState('All')
  const [sort, setSort] = useState<{ field: keyof Process; desc: boolean }>({ field: initial, desc: true })
  const names = new Map(device.latest?.dockerContainers?.map((c) => [c.id.slice(0, 12), c.name]))
  const container = (p: Process) => (p.container ? names.get(p.container) || p.container : 'Host')
  const list = sortedBy(
    sample.rows.filter(
      (p) =>
        (scope === 'All' || (scope === 'Containers') === !!p.container) &&
        [p.name, p.user, p.pid, container(p)].join(' ').toLowerCase().includes(search.trim().toLowerCase()),
    ),
    (p) => (sort.field === 'container' ? container(p) : p[sort.field]),
    sort.desc,
  )
  const fields: [keyof Process, string][] = [
    ['name', 'Process'],
    ['pid', 'PID'],
    ['user', 'User'],
    ['cpu', 'CPU'],
    ['rss', 'RSS'],
    ['container', 'Container'],
    ['started', 'Started'],
  ]
  return (
    <Stack gap="xs">
      <Group justify="space-between">
        <TextInput
          size="xs"
          aria-label="Search processes"
          placeholder="Process, PID, user or container"
          value={search}
          onChange={(e) => setSearch(e.currentTarget.value)}
        />
        <SegmentedControl size="xs" data={['All', 'Host', 'Containers']} value={scope} onChange={setScope} />
      </Group>
      <Text size="xs" c="dimmed">
        {new Date(sample.observedAt).toLocaleString()} · {list.length} shown · CPU per core · RSS includes shared pages ·
        Unmatched cgroups appear as Host
      </Text>
      {sample.partial && (
        <Text c="orange" size="xs">
          Partial sample. Collection reached its time or process limit.
        </Text>
      )}
      <div className="table-scroll" style={{ maxHeight: '55vh', overflow: 'auto' }}>
        <Table className="vg-table" stickyHeader highlightOnHover>
          <Table.Thead>
            <Table.Tr>
              {fields.map(([field, label]) => (
                <Table.Th key={field}>
                  <UnstyledButton
                    size="sm"
                    onClick={() =>
                      setSort({ field, desc: field === sort.field ? !sort.desc : ['cpu', 'rss'].includes(field) })
                    }
                  >
                    {label}
                    {sort.field === field ? (sort.desc ? ' ↓' : ' ↑') : ''}
                  </UnstyledButton>
                </Table.Th>
              ))}
            </Table.Tr>
          </Table.Thead>
          <Table.Tbody>
            {list.map((p) => (
              <Table.Tr key={p.pid + '/' + p.started}>
                <Table.Td>
                  <b>{p.name}</b>
                </Table.Td>
                <Table.Td>{p.pid}</Table.Td>
                <Table.Td>{p.user || '—'}</Table.Td>
                <Table.Td className="vg-num">{p.cpu == null ? '—' : pct(p.cpu)}</Table.Td>
                <Table.Td className="vg-num">{bytes(p.rss)}</Table.Td>
                <Table.Td>{container(p)}</Table.Td>
                <Table.Td>{new Date(p.started * 1000).toLocaleString()}</Table.Td>
              </Table.Tr>
            ))}
          </Table.Tbody>
        </Table>
      </div>
    </Stack>
  )
}

function Live({ device }: { device: Device }) {
  const [sample, setSample] = useState<Sample>()
  const [error, setError] = useState('')
  const [paused, setPaused] = useState(false)
  useEffect(() => {
    if (paused) return
    const ctrl = new AbortController()
    let timer: number
    async function poll() {
      if (!document.hidden) {
        try {
          const s = await getJson<Sample>('/api/containers/' + device.agentId + '/processes', ctrl.signal)
          if (!ctrl.signal.aborted) {
            setSample(s)
            setError('')
          }
        } catch (e) {
          if (!ctrl.signal.aborted) setError(String(e))
        }
      }
      if (!ctrl.signal.aborted) timer = window.setTimeout(poll, 2000)
    }
    void poll()
    return () => {
      ctrl.abort()
      clearTimeout(timer)
    }
  }, [paused, device.agentId])
  return (
    <Panel
      title="Live processes"
      actions={
        <Button variant="subtle" size="xs" onClick={() => setPaused(!paused)}>
          {paused ? 'Resume' : 'Pause'}
        </Button>
      }
    >
      {error && <Alert color="orange">{error}</Alert>}
      {sample ? <ProcessTable sample={sample} device={device} /> : !error && <Loader size="sm" />}
      <Text size="xs" c="dimmed" mt="xs">
        Refreshes every two seconds while visible. CPU needs two observations. Live lists are never saved.
      </Text>
    </Panel>
  )
}

function PeakSummary({ report, focus, device }: { report: Report; focus: 'cpu' | 'memory'; device: Device }) {
  const rows = peakRows(report, device.agentId!, device.name, focus)
  const stats = report.peakStats
  if (!stats)
    return (
      <Text size="sm" c="dimmed">
        Host peak unavailable for this metric.
      </Text>
    )
  const total = rows.reduce((sum, r) => sum + (r.cpu ?? 0), 0)
  return (
    <Stack gap="xs">
      <Text fw={600} size="sm">
        At the host {focus === 'cpu' ? 'CPU' : 'memory'} peak · {new Date(report.peakAt!).toLocaleString()}
      </Text>
      {stats.cpu_used_percent != null && rows.some((r) => r.cpu != null) && (
        <Text size="sm">
          Host {pct(stats.cpu_used_percent)} · Docker {pct(total)} · Unattributed ≈{' '}
          {pct(Math.max(0, stats.cpu_used_percent - total))}
        </Text>
      )}
      <Text size="xs" c="dimmed">
        {sections[focus === 'cpu' ? 0 : 2]
          .slice(1)
          .flatMap((field) =>
            typeof field !== 'string' && stats[field[0]] != null
              ? [field[1] + ' ' + formatMetric(stats[field[0]], metricUnit(field[0]), 'B/s')]
              : [],
          )
          .join(' · ')}
      </Text>
      <Ranking rows={rows} metric={focus} />
    </Stack>
  )
}

export function Investigation({ device, initial }: { device: Device; initial?: WindowRange }) {
  const [range, setRange] = useState(initial)
  const [focus, setFocus] = useState<'cpu' | 'memory'>('cpu')
  const [group, setGroup] = useState('Containers')
  const [report, setReport] = useState<Report>()
  const [error, setError] = useState('')
  const url = usageURL(device.agentId!, range, group === 'Stacks', focus)
  useEffect(() => {
    const ctrl = new AbortController()
    setReport(undefined)
    setError('')
    void getJson<Report>(url, ctrl.signal)
      .then((r) => {
        if (!ctrl.signal.aborted) setReport(r)
      })
      .catch((e) => {
        if (!ctrl.signal.aborted) setError(String(e))
      })
    return () => ctrl.abort()
  }, [url])
  return (
    <Stack>
      <Group>
        <SegmentedControl
          size="xs"
          data={[
            { value: 'cpu', label: 'CPU peak' },
            { value: 'memory', label: 'Memory peak' },
          ]}
          value={focus}
          onChange={(v) => setFocus(v as typeof focus)}
        />
        <SegmentedControl size="xs" data={['Containers', 'Stacks']} value={group} onChange={setGroup} />
        <Button size="compact-xs" variant="light" onClick={() => setRange({ start: Date.now() - 3600000, end: Date.now() })}>
          Last hour
        </Button>
        {!!report?.spikes?.length && (
          <Select
            size="xs"
            placeholder="Recorded spikes"
            aria-label="Recorded spikes"
            value={null}
            data={report.spikes.map((t) => ({ value: t, label: new Date(t).toLocaleString() }))}
            onChange={(v) => {
              if (v) setRange({ start: Date.parse(v) - 15000, end: Date.parse(v) + 15000 })
            }}
          />
        )}
      </Group>
      {range && (
        <Text size="sm">
          {new Date(range.start).toLocaleString()} – {new Date(range.end).toLocaleString()}
        </Text>
      )}
      {error ? (
        <Alert color="orange">{error}</Alert>
      ) : !report ? (
        <Loader size="sm" />
      ) : (
        <>
          {report.samples ? (
            <>
              <Text size="sm">
                {report.samples} host samples ·{' '}
                {['cpu_used_percent', 'memory_used_percent']
                  .map((k) =>
                    report.host[k]
                      ? (k.startsWith('cpu') ? 'CPU' : 'Memory') +
                        ' peak ' +
                        pct(report.host[k].peak) +
                        ' at ' +
                        new Date(report.host[k].peakAt).toLocaleTimeString()
                      : '',
                  )
                  .filter(Boolean)
                  .join(' · ')}
              </Text>
              {report.dockerCpu.count > 0 && (
                <Text size="sm">
                  Docker averaged {pct(report.dockerCpu.average)} of host capacity
                  {report.host.cpu_used_percent && ' · Host averaged ' + pct(report.host.cpu_used_percent.average)}
                </Text>
              )}
              <PeakSummary report={report} focus={focus} device={device} />
            </>
          ) : (
            <Text size="sm">No raw host samples in this interval.</Text>
          )}
          {report.backupStarts?.map((t) => (
            <Text size="sm" key={t}>
              Backup started at {new Date(t).toLocaleString()}
            </Text>
          ))}
          {report.processes ? (
            <>
              <Text fw={600} size="sm">
                {report.processes.spike ? 'Threshold capture' : 'Top processes'} · nearest recorded sample to{' '}
                {focus === 'cpu' ? 'CPU' : 'memory'} peak
              </Text>
              <ProcessTable
                key={focus}
                initial={focus === 'cpu' ? 'cpu' : 'rss'}
                sample={report.processes}
                device={device}
              />
            </>
          ) : (
            <Text size="sm" c="dimmed">
              No process snapshot for this interval. Regular samples are kept for seven days and threshold captures for 30
              days.
            </Text>
          )}
        </>
      )}
    </Stack>
  )
}

export function Processes({ device }: { device: Device }) {
  const [mode, setMode] = useState('Live')
  return (
    <Stack>
      <SegmentedControl style={{ alignSelf: 'flex-start' }} data={['Live', 'History']} value={mode} onChange={setMode} />
      {mode === 'Live' ? (
        <Live device={device} />
      ) : (
        <Panel title="Investigate resource usage">
          <Investigation device={device} initial={{ start: Date.now() - 3600000, end: Date.now() }} />
        </Panel>
      )}
    </Stack>
  )
}
