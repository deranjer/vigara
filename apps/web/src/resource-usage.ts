import type { OverviewDevice } from './overview-utils'
import { usageByContainer } from './container-list-utils'

export type Measure = { count: number; peak: number; peakAt: string; average: number; first: number; last: number }
export type Process = {
  pid: number
  name: string
  user: string
  started: number
  cpu?: number
  rss: number
  container?: string
}
export type Sample = { observedAt: string; spike?: boolean; partial?: boolean; rows: Process[] }
export type Report = {
  start: string
  end: string
  samples: number
  cores: number
  peakStats?: Record<string, number>
  peakAt?: string
  atPeak?: { id: string; cpu?: number; memory?: number }[]
  coreUsage?: number[]
  host: Record<string, Measure>
  dockerCpu: Measure
  dockerMemory: Measure
  consumers: { name: string; id: string; project?: string; cpu: Measure; memory: Measure }[]
  processes?: Sample
  spikes?: string[]
  backupStarts?: string[]
}
export type WindowRange = { start: number; end: number }
export type Row = {
  id: string
  name: string
  device: string
  agent: string
  cores?: number
  cpu: number | null
  memory: number | null
  delta?: number
  stack: boolean
}
export const pct = (v: number) => v.toFixed(1) + '%'
export const usageURL = (agent: string, range?: WindowRange, stack = false, focus = 'cpu') => {
  const query = new URLSearchParams({ group: stack ? 'stack' : 'container', focus })
  if (range) {
    query.set('since', new Date(range.start).toISOString())
    query.set('until', new Date(range.end).toISOString())
  }
  return '/api/containers/' + encodeURIComponent(agent) + '/usage?' + query
}
export function currentRows(devices: OverviewDevice[], stack: boolean) {
  const usage = usageByContainer(devices)
  const rows = new Map<string, Row>()
  for (const d of devices) {
    if (!d.agentId) continue
    for (const c of d.latest?.dockerContainers ?? []) {
      const v = usage.get(d.agentId + '/' + c.id.slice(0, 12))
      if (!v) continue
      const project = stack ? c.project : undefined
      const id = project ? 'stack/' + project : c.id,
        key = d.agentId + '/' + id
      const row = rows.get(key) ?? {
        id,
        name: project || c.name || c.id.slice(0, 12),
        agent: d.agentId,
        device: d.name,
        cores: d.latest?.host?.logicalCpus,
        cpu: null,
        memory: null,
        stack: !!project,
      }
      if (v.cpu != null) row.cpu = (row.cpu ?? 0) + v.cpu
      if (v.memoryBytes != null) row.memory = (row.memory ?? 0) + v.memoryBytes
      rows.set(key, row)
    }
  }
  return [...rows.values()]
}
export function reportRows(report: Report, agent: string, device: string, stat: 'average' | 'peak'): Row[] {
  return report.consumers.map((c) => ({
    id: c.id,
    agent,
    device,
    name: c.name,
    cores: report.cores,
    stack: c.id.startsWith('stack/'),
    cpu: c.cpu.count ? c.cpu[stat] : null,
    memory: c.memory.count ? c.memory[stat] : null,
  }))
}
export function sortedBy<T>(rows: T[], value: (row: T) => string | number | undefined | null, desc: boolean) {
  return [...rows].sort((a, b) => {
    const x = value(a),
      y = value(b)
    if (x == null || y == null) return x == null ? (y == null ? 0 : 1) : -1
    return (desc ? -1 : 1) * (typeof x === 'number' && typeof y === 'number' ? x - y : String(x).localeCompare(String(y)))
  })
}

export function peakRows(report: Report, agent: string, device: string, focus: 'cpu' | 'memory'): Row[] {
  const sampled = new Map(report.atPeak?.map((p) => [p.id, p]))
  return report.consumers.flatMap((c) => {
    const peak = sampled.get(c.id)
    if (!peak) return []
    const value = peak[focus]
    return [
      {
        id: c.id,
        agent,
        device,
        name: c.name,
        cores: report.cores,
        stack: c.id.startsWith('stack/'),
        cpu: peak.cpu ?? null,
        memory: peak.memory ?? null,
        delta: value != null && c[focus].count > 1 ? value - c[focus].average : undefined,
      },
    ]
  })
}
