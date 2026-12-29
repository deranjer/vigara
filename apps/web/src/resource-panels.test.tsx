import { MantineProvider } from '@mantine/core'
import { renderToStaticMarkup } from 'react-dom/server'
import { expect, it } from 'vitest'
import type { Device } from './device-types'
import { Breakdown, Consumers } from './resource-panels'
import { currentRows, peakRows, usageURL, type Report } from './resource-usage'

const device: Device = {
  id: 'vm', agentId: 'a', name: 'Guest', status: 'healthy', platform: 'linux', architecture: 'amd64', agentVersion: 'test', capabilities: [],
  latest: {
    host: { logicalCpus: 8 }, cores: [50, 70],
    dockerContainers: ['api','db'].map(id => ({ id, name: id, project: 'store', state: 'running' })),
    metrics: [
      { name: 'cpu_used_percent', value: 50, unit: '%' },
      { name: 'docker_cpu_capacity_used_percent', value: 25, unit: '%', labels: { container_id: 'db' } },
      { name: 'docker_cpu_capacity_used_percent', value: 10, unit: '%', labels: { container_id: 'api' } },
      { name: 'memory_slab_bytes', value: 1024, unit: 'By' },
    ],
  },
}
it('keeps stacks on different hosts separate and shows CPU without memory', () => {
  const rows = currentRows([device, { ...device, agentId: 'second' }], true)
  expect(rows).toHaveLength(2)
  expect(rows[0]).toMatchObject({ name: 'store', cpu: 35, memory: null })
  const html = renderToStaticMarkup(<MantineProvider><Consumers devices={[device]} onNavigate={() => {}}/><Breakdown device={device}/></MantineProvider>)
  expect(html).toContain('2.00 cores')
  expect(html).toContain('≈ 15.0%')
  expect(html).toContain('1 KiB')
})
it('attributes only consumers present at the host peak', () => {
  const report = { cores: 8, consumers: [{id: 'a',name:'web',cpu:{count:3,average:12,peak:88}},{id:'b',name:'db'}], atPeak:[{id:'a',cpu:22}] } as Report
  expect(peakRows(report,'a','Guest','cpu')).toMatchObject([{name:'web',cpu:22,delta:10}])
  const url = new URL(usageURL('a',{start:0,end:60000},true,'memory'),'http://localhost')
  expect(url.searchParams.get('until')).toBe('1970-01-01T00:01:00.000Z')
  expect(url.searchParams.get('group')).toBe('stack')
})
