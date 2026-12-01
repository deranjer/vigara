import { useEffect, useMemo, useRef, useState } from 'react'
import { Alert, Button, Card, Checkbox, Group, Loader, LoadingOverlay, MultiSelect, SegmentedControl, Select, Stack, Text, TextInput } from '@mantine/core'
import { LineChart } from '@mantine/charts'
import { IconBellPlus } from '@tabler/icons-react'
import { ReferenceArea } from 'recharts'
import { DeviceMonitoring } from './device-monitoring'
import { getJson, type Device } from './device-types'
import { MetricAlert, type MetricTarget } from './metric-alert'
import { isolatedMetricDot } from './metric-chart-dots'
import { chartRows, formatMetric, metricSource, unitLabel, type MetricSeries, type RateUnit } from './metric-utils'
import { labelKey } from './monitoring-utils'
import { Panel } from './ui'

type Point = { at: string; value: number | null; min?: number; max?: number; samples: number; resolutionSeconds?: number }
type Series = { name: string; unit: string; labels: Record<string, string>; points: Point[] }
type History = { metricLabels?: Record<string, string>; range: string; windowStart: string; windowEnd: string; metrics: string[]; series: Series[]; resolutionSeconds: number; resolution: string }
type Interval = { start: string; end: string }

export const metricRanges = [{ label: '1h', value: '1h' }, { label: '6h', value: '6h' }, { label: '24h', value: '24h' }, { label: '7d', value: '7d' }, { label: '30d', value: '30d' }, { label: '90d', value: '90d' }, { label: '1y', value: '365d' }]
const rateUnits: RateUnit[] = ['B/s', 'kB/s', 'MB/s', 'GB/s', 'kb/s', 'Mb/s', 'Gb/s']

const metricLabels: Record<string, string> = {
  docker_cpu_capacity_used_percent: 'Container CPU capacity use', docker_memory_usage_bytes: 'Container memory use', docker_memory_limit_bytes: 'Container memory limit', docker_memory_used_percent: 'Container memory use', docker_processes: 'Container processes', docker_network_receive_bytes_per_second: 'Container network receive rate', docker_network_transmit_bytes_per_second: 'Container network send rate',
  cpu_used_percent: 'CPU use', memory_used_percent: 'Memory use', memory_available_bytes: 'Available memory', memory_total_bytes: 'Total memory',
  filesystem_free_bytes: 'Free disk space', filesystem_total_bytes: 'Total disk space',
  network_receive_bytes_per_second: 'Network receive rate', network_send_bytes_per_second: 'Network send rate',
  disk_read_bytes_per_second: 'Disk read rate', disk_write_bytes_per_second: 'Disk write rate', uptime_seconds: 'Uptime',
  tplink_poll_success: 'TP-Link poll success', tplink_wan_uptime_seconds: 'WAN uptime', tplink_wired_clients: 'Wired clients',
  tplink_wifi_clients: 'Wi-Fi clients', tplink_guest_clients: 'Guest clients', tplink_mesh_connected_nodes: 'Connected EasyMesh satellites',
}
const prettyName = (name: string) => metricLabels[name] ?? name.replaceAll('_', ' ').replace(/\b\w/g, (part) => part.toUpperCase())
const labelValue = (key: string, value: string) => key === 'container_id' ? value.slice(0, 12) : value
const timeLabel = (value: string) => new Date(value).toLocaleString()
const toLocalInput = (value: Date) => new Date(value.getTime() - value.getTimezoneOffset() * 60_000).toISOString().slice(0, 23)

/** The Metrics tab: one range control drives every card and the history explorer below them. */
export function DeviceMetrics({ device }: { device: Device }) {
  const [range, setRange] = useState('24h')
  const [rateUnit, setRateUnit] = useState<RateUnit>('MB/s')
  const [target, setTarget] = useState<MetricTarget | null>(null)
  const [saved, setSaved] = useState(false)
  return <Stack gap="lg">
    <Group justify="space-between" align="center" className="vg-toolbar">
      <Text size="sm" c="dimmed">Latest values observed {device.telemetryObservedAt ? new Date(device.telemetryObservedAt).toLocaleString() : '— time not reported'}</Text>
      <Group gap="sm">
        <SegmentedControl aria-label="Time range" size="xs" value={range} onChange={setRange} data={metricRanges} />
        <Select aria-label="Network rate units" size="xs" w={96} value={rateUnit} onChange={(value) => { if (value) setRateUnit(value as RateUnit) }} data={rateUnits} allowDeselect={false} />
      </Group>
    </Group>
    {!!device.collectionErrors?.length && <Alert color="red" title="Collection errors">{device.collectionErrors.map((item, index) => <Text key={`${item.capability}-${index}`} size="sm">{item.capability}: {item.message}</Text>)}</Alert>}
    {saved && <Alert color="green" withCloseButton onClose={() => setSaved(false)}>Metric alert created. You can manage it under Alerts → Rules.</Alert>}
    {device.source !== 'synology-snmp' && <DeviceMonitoring key={device.id} device={device} range={range} rateUnit={rateUnit} onCreateAlert={(metric) => { setSaved(false); setTarget(metric) }} />}
    <HistoryExplorer key={`history-${device.id}`} device={device} range={range} rateUnit={rateUnit} />
    {target && <MetricAlert device={device} metric={target} onClose={() => setTarget(null)} onSaved={() => { setTarget(null); setSaved(true) }} />}
  </Stack>
}

export function AlertMetricExplorer({ device, onAlertSaved }: { device: Device; onAlertSaved: () => void }) {
  const [range, setRange] = useState('24h')
  const [rateUnit, setRateUnit] = useState<RateUnit>('MB/s')
  return <Stack>
    <Group justify="space-between">
      <SegmentedControl aria-label="Time range" size="xs" value={range} onChange={setRange} data={metricRanges} />
      <Select aria-label="Network rate units" size="xs" w={96} value={rateUnit} onChange={(value) => { if (value) setRateUnit(value as RateUnit) }} data={rateUnits} allowDeselect={false} />
    </Group>
    <HistoryExplorer device={device} range={range} rateUnit={rateUnit} onAlertSaved={onAlertSaved} />
  </Stack>
}

/** Overlay up to five metrics over the range, or over a custom interval chosen by dragging across the chart. */
function HistoryExplorer({ device, range, rateUnit, onAlertSaved }: { device: Device; range: string; rateUnit: RateUnit; onAlertSaved?: () => void }) {
  const deviceId = device.id
  const observedAt = device.source ? device.telemetryObservedAt : undefined
  const [history, setHistory] = useState<History | null>(null)
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(false)
  const [metricNames, setMetricNames] = useState<string[]>([])
  const [normalized, setNormalized] = useState(false)
  const [zoom, setZoom] = useState<Interval | null>(null)
  const [editing, setEditing] = useState(false)
  const [customStart, setCustomStart] = useState('')
  const [customEnd, setCustomEnd] = useState('')
  const [customError, setCustomError] = useState('')
  const [retry, setRetry] = useState(0)
  const [source, setSource] = useState('All sources')
  const [focus, setFocus] = useState<MetricTarget | null>(null)
  const [catalog, setCatalog] = useState<Series[]>([])
  const [catalogError, setCatalogError] = useState('')
  const [target, setTarget] = useState<MetricTarget | null>(null)
  const [saved, setSaved] = useState(false)
  const initialMetric = useRef(true)

  // A new range from the toolbar replaces any zoomed interval.
  useEffect(() => { setZoom(null); setCustomError('') }, [range])
  useEffect(() => {
    const controller = new AbortController()
    setLoading(true); setError('')
    const query = new URLSearchParams()
    if (zoom) { query.set('start', zoom.start); query.set('end', zoom.end) } else query.set('range', range)
    if (focus) {
      query.set('metric', focus.name)
      query.set('labels', JSON.stringify(focus.labels ?? {}))
    } else {
      metricNames.forEach((name) => query.append('metrics', name))
    }
    void getJson<History>(`/api/inventory/devices/${encodeURIComponent(deviceId)}/history?${query}`, controller.signal)
      .then((data) => { if (controller.signal.aborted) return; setHistory(data); if (initialMetric.current && data.metrics.length) { initialMetric.current = false; setMetricNames([data.metrics.includes('cpu_used_percent') ? 'cpu_used_percent' : data.metrics[0]!]) } })
      .catch((cause: unknown) => { if (!controller.signal.aborted) setError(cause instanceof Error ? cause.message : 'Could not load metric history.') })
      .finally(() => { if (!controller.signal.aborted) setLoading(false) })
    return () => controller.abort()
  }, [deviceId, range, metricNames, focus, zoom, retry, observedAt])
  useEffect(() => {
    if (!metricNames.length) return
    const controller = new AbortController()
    setCatalogError('')
    const query = new URLSearchParams({ catalog: 'series' })
    metricNames.forEach((name) => query.append('metrics', name))
    void getJson<Series[]>(`/api/inventory/devices/${encodeURIComponent(deviceId)}/history?${query}`, controller.signal)
      .then((items) => { if (!controller.signal.aborted) setCatalog(items) })
      .catch((cause: unknown) => { if (!controller.signal.aborted) setCatalogError(cause instanceof Error ? cause.message : 'Could not load the series catalog.') })
    return () => controller.abort()
  }, [deviceId, metricNames, retry])

  function applyCustom() {
    const start = new Date(customStart); const end = new Date(customEnd)
    if (!customStart || !customEnd || !Number.isFinite(start.getTime()) || !Number.isFinite(end.getTime()) || start >= end || end.getTime() - start.getTime() > 365 * 86400000 || end.getTime() > Date.now() + 60000) {
      setCustomError('Enter a valid interval up to 365 days ending no more than one minute in the future.'); return
    }
    setCustomError(''); setZoom({ start: start.toISOString(), end: end.toISOString() }); setEditing(false)
  }
  const seriesKey = (metric: MetricTarget) => `${metric.name}:${labelKey(metric.labels)}`
  const candidates = new Map<string, MetricTarget>()
  for (const item of catalog) {
    if (metricNames.includes(item.name)) candidates.set(seriesKey(item), item)
  }
  for (const item of history?.series ?? []) {
    if (!metricNames.includes(item.name)) continue
    const value = item.points.reduce<number | undefined>((last, point) => point.value ?? last, undefined)
    candidates.set(seriesKey(item), { name: item.name, unit: item.unit, labels: item.labels, value })
  }
  for (const item of device.latest?.metrics ?? []) {
    if (metricNames.includes(item.name) && !candidates.has(seriesKey(item))) candidates.set(seriesKey(item), { name: item.name, unit: item.unit, labels: item.labels })
  }
  const focusedKey = focus ? seriesKey(focus) : null
  const selected = focusedKey ? candidates.get(focusedKey) ?? focus : candidates.size === 1 ? candidates.values().next().value : undefined
  const chartSeries = error ? [] : history?.series.filter((item) => metricNames.includes(item.name) && (!focusedKey || seriesKey(item) === focusedKey)) ?? []
  const mixedUnits = new Set(chartSeries.map((item) => item.unit)).size > 1
  const sourceFor = (name: string) => device.source === 'network-tcp' ? (name.startsWith('tplink_') ? 'TP-Link' : 'Server TCP') : device.source === 'synology-snmp' ? 'SNMP' : metricSource(name)
  const nameFor = (name: string) => history?.metricLabels?.[name] ?? prettyName(name)
  const available = history?.metrics.filter((name) => source === 'All sources' || sourceFor(name) === source) ?? []

  function changeMetrics(values: string[]) {
    initialMetric.current = false
    setCatalog([])
    setCatalogError('')
    setMetricNames(values)
    setFocus(null)
  }

  return <Panel title="Metric explorer" actions={<>
    {zoom && <Text size="xs" c="dimmed">{timeLabel(zoom.start)} – {timeLabel(zoom.end)}</Text>}
    {zoom && <Button size="xs" variant="subtle" onClick={() => setZoom(null)}>Reset zoom</Button>}
    <Button size="xs" variant="subtle" onClick={() => { setEditing((v) => !v); if (!customStart && history) { setCustomStart(toLocalInput(new Date(history.windowStart))); setCustomEnd(toLocalInput(new Date(history.windowEnd))) } }}>Custom interval</Button>
  </>}>
    <Stack gap="sm">
      {editing && <Group align="end">
        <TextInput type="datetime-local" step="0.001" label="Start" size="xs" value={customStart} onChange={(event) => setCustomStart(event.currentTarget.value)} />
        <TextInput type="datetime-local" step="0.001" label="End" size="xs" value={customEnd} onChange={(event) => setCustomEnd(event.currentTarget.value)} />
        <Button size="xs" variant="light" onClick={applyCustom}>Apply</Button>
        <Text size="xs" c="dimmed">Timezone: {Intl.DateTimeFormat().resolvedOptions().timeZone}</Text>
      </Group>}
      {customError && <Alert color="red">{customError}</Alert>}
      {error && <Alert color="yellow" title="Chart unavailable">{error}{!focus && candidates.size > 1 && ' Choose a series to drill down.'}<Button size="xs" variant="light" ml="sm" onClick={() => setRetry((v) => v + 1)}>Retry</Button></Alert>}
      {catalogError && <Alert color="red" title="Series catalog could not be loaded">{catalogError}<Button size="xs" variant="light" ml="sm" onClick={() => setRetry((v) => v + 1)}>Retry</Button></Alert>}
      {saved && <Alert color="green" withCloseButton onClose={() => setSaved(false)}>Metric alert created. You can manage it under Alerts → Rules.</Alert>}
      {!history ? !error && <Group><Loader size="xs" /><Text size="sm" c="dimmed">Loading metrics…</Text></Group>
        : history.metrics.length === 0 ? <Text c="dimmed" size="sm">This device has no recorded metrics.</Text>
        : <>
          <Group align="flex-start">
            <Select label="Source" data={device.source === 'network-tcp' ? ['All sources', 'Server TCP', 'TP-Link'] : ['All sources', 'Vigara Agent', 'SNMP']} value={source} allowDeselect={false} onChange={(value) => {
              if (!value) return
              setSource(value)
              changeMetrics(metricNames.filter((name) => value === 'All sources' || sourceFor(name) === value))
            }} />
            <MultiSelect label="Metrics" placeholder="Find a metric" searchable clearable maxValues={5}
              data={available.map((name) => ({ value: name, label: history.metricLabels?.[name] ?? `${prettyName(name)} · ${name}` }))}
              nothingFoundMessage="No matching metrics" value={metricNames} onChange={changeMetrics} style={{ flex: '1 1 260px' }} />
          </Group>
          {metricNames.length > 0 && <Group align="end">
            <Select label="Series" placeholder={loading ? 'Loading series…' : 'All matching series'} searchable clearable limit={100}
              description={candidates.size > 1 ? 'Filter to one disk, interface, container, or other label set.' : undefined}
              value={selected ? seriesKey(selected) : null} onChange={(key) => setFocus(key ? candidates.get(key) ?? null : null)}
              data={[...candidates].map(([key, item]) => ({
                value: key, label: [nameFor(item.name), ...Object.entries(item.labels ?? {}).map(([label, value]) => `${label}=${value}`)].join(' · '),
              }))} disabled={!candidates.size} style={{ flex: '1 1 260px' }} />
            {device.source !== 'synology-snmp' && <Button leftSection={<IconBellPlus size={16} />} disabled={!selected} onClick={() => { if (selected) { setSaved(false); setTarget(selected) } }}>Create alert</Button>}
          </Group>}
          <Checkbox size="xs" label="Normalize each line to 0–100%" checked={normalized || mixedUnits} disabled={mixedUnits} onChange={(event) => setNormalized(event.currentTarget.checked)} />
          <HistoryChart loading={loading} series={chartSeries} history={history} normalized={normalized} rateUnit={rateUnit}
            emptyMessage={error ? 'Select a series or retry the chart.' : metricNames.length ? 'No samples for the selection in this interval.' : 'Select a metric to view its history.'}
            onZoom={(start, end) => { setCustomStart(toLocalInput(start)); setCustomEnd(toLocalInput(end)); setZoom({ start: start.toISOString(), end: end.toISOString() }) }} />
          {chartSeries.length > 0 && <Text size="xs" c="dimmed">{history.resolution} · times use your local timezone · drag across the plot to zoom</Text>}
        </>}
      {target && <MetricAlert device={device} metric={target} onClose={() => setTarget(null)} onSaved={() => { setTarget(null); setSaved(true); onAlertSaved?.() }} />}
    </Stack>
  </Panel>
}

function HistoryChart({ loading, series, history, normalized, onZoom, rateUnit, emptyMessage }: { loading: boolean; series: Series[]; history: History; normalized: boolean; onZoom: (start: Date, end: Date) => void; rateUnit: RateUnit; emptyMessage: string }) {
  const useNormalized = normalized || new Set(series.map((item) => item.unit)).size > 1
  const rows = useMemo(() => chartRows(series as MetricSeries[], history.resolutionSeconds || 60, useNormalized, rateUnit), [series, history.resolutionSeconds, useNormalized, rateUnit])
  const [dragStart, setDragStart] = useState<number | null>(null)
  const [dragEnd, setDragEnd] = useState<number | null>(null)
  const name = (item: Series) => (history.metricLabels?.[item.name] ?? prettyName(item.name)) + (Object.keys(item.labels).length ? ` · ${Object.entries(item.labels).map(([key, value]) => labelValue(key, value)).join(', ')}` : '')
  const tooltip = (props: { active?: boolean; payload?: Array<{ dataKey: string; value: number | null; payload: Record<string, number | null> }> }) => {
    if (!props.active || !props.payload?.length) return null
    return <Card withBorder shadow="sm" p="xs">{props.payload.map((item) => {
      const index = Number(item.dataKey.replace('series_', '')); const original = item.payload[`actual_${index}`]; const itemSeries = series[index]
      return original == null || !itemSeries ? null : <Text key={item.dataKey} size="xs">{name(itemSeries)}: {formatMetric(original, itemSeries.unit, rateUnit)} · {new Date(Number(item.payload.timestamp)).toLocaleString()}</Text>
    })}</Card>
  }
  if (!series.length) return <Stack h={260} pos="relative" align="center" justify="center"><LoadingOverlay visible={loading} /><Text c="dimmed" size="sm">{emptyMessage}</Text></Stack>
  const start = new Date(history.windowStart).getTime(); const end = new Date(history.windowEnd).getTime()
  return <div className="chart-frame" style={{ position: 'relative' }}>
    <LoadingOverlay visible={loading} overlayProps={{ blur: 1 }} />
    <LineChart h={280} data={rows.data} dataKey="timestamp" series={rows.chartSeries.map((value) => ({ name: value.name, label: name(series[Number(value.name.replace('series_', ''))]!), color: value.color }))}
      withLegend connectNulls={false} withDots={false} strokeWidth={1.5}
      lineProps={({ name }) => ({ dot: isolatedMetricDot(rows.data, name) })}
      yAxisLabel={useNormalized ? 'Normalized (%)' : series[0]?.unit === 'By/s' ? rateUnit : unitLabel(series[0]?.unit ?? '')}
      xAxisProps={{ type: 'number', domain: [start, end], tickFormatter: (value: number) => end - start > 86400000 ? new Date(value).toLocaleString([], { month: 'short', day: 'numeric', hour: '2-digit' }) : new Date(value).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' }) }}
      yAxisProps={{ domain: useNormalized ? [0, 100] : ['auto', 'auto'], tickFormatter: (value: number) => useNormalized ? `${value}%` : String(value) }}
      tooltipProps={{ content: tooltip as never }}
      lineChartProps={{
        onMouseDown: (state) => { const at = Number(state?.activeLabel); if (Number.isFinite(at)) { setDragStart(at); setDragEnd(at) } },
        onMouseMove: (state) => { const at = Number(state?.activeLabel); if (dragStart !== null && Number.isFinite(at)) setDragEnd(at) },
        onMouseUp: (state) => { const at = Number(state?.activeLabel ?? dragEnd); if (dragStart !== null && Number.isFinite(at) && Math.abs(at - dragStart) > 5000) onZoom(new Date(Math.min(at, dragStart)), new Date(Math.max(at, dragStart))); setDragStart(null); setDragEnd(null) },
        onMouseLeave: () => { setDragStart(null); setDragEnd(null) },
      }}>
      <ReferenceArea yAxisId="left" x1={dragStart ?? undefined} x2={dragEnd ?? undefined} fill="var(--mantine-color-blue-5)" fillOpacity={0.18} stroke="var(--mantine-color-blue-6)" strokeOpacity={0.7} />
    </LineChart>
  </div>
}
