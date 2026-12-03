import { useEffect, useState } from 'react'
import { Alert, Button, Code, Group, PasswordInput, Stack, Table, Text } from '@mantine/core'
import { formatDuration } from './metric-utils'
import { Panel } from './ui'

type Snapshot = {
  router?: { wanIPv4?: string; wanIPv6?: string; wanUptimeSeconds?: number; wiredClients?: number; wifiClients?: number; guestClients?: number }
  firmware?: { model?: string; hardware?: string; version?: string }
  mesh: { name?: string; model?: string; role?: string; status?: string; backhaul?: string; clients?: number; firmware?: string }[] | null
  portForwards: { name: string; destination: string; externalPort: string; internalPort: string; protocol: string; state: string }[] | null
  systemLog: { time?: string; level?: string; category?: string; message?: string }[] | null
}
type Report = {
  saved: boolean
  snapshot?: Snapshot
  observedAt?: string
  attemptedAt?: string
  nextAt?: string
  issue?: string
}

type CredentialStatus = { configured?: boolean; saved: boolean }

function useCredentialStatus(deviceId: string) {
  const endpoint = `/api/inventory/network/${encodeURIComponent(deviceId)}/tplink-credentials`
  const [credential, setCredential] = useState<CredentialStatus>()
  useEffect(() => {
    const controller = new AbortController()
    void fetch(endpoint, { signal: controller.signal }).then(async (response) => {
      if (!response.ok) return
      const status = await response.json() as CredentialStatus
      if (!controller.signal.aborted) setCredential(status)
    }).catch(() => undefined)
    return () => controller.abort()
  }, [endpoint])
  return { endpoint, credential, setCredential }
}

export function TPLinkCredentials({ deviceId }: { deviceId: string }) {
  const { endpoint, credential, setCredential } = useCredentialStatus(deviceId)
  const [password, setPassword] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')

  async function change(method: 'PUT' | 'DELETE') {
    if (busy || (method === 'PUT' && !password)) return
    setBusy(true)
    setError('')
    setNotice('')
    const save = method === 'PUT'
    try {
      const response = await fetch(endpoint, {
        method,
        ...(save && { headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ password }) }),
      })
      if (!response.ok) throw new Error((await response.text()).trim() || 'Could not update the router password.')
      setPassword('')
      setCredential({ saved: save })
      setNotice(save ? 'Router password saved.' : 'Router password removed.')
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not update the router password.')
    } finally {
      setBusy(false)
    }
  }

  if (!credential) return null
  if (credential.configured === false) return <Panel title="TP-Link password">
    <Alert color="yellow" title="Server setup required" role="alert">
      <Stack gap="xs">
        <Text size="sm">Vigara needs an encryption key to store the password for a supported TP-Link router.</Text>
        <Text size="sm">{credential.saved ? 'Restore the original key to keep using the saved password.' : <>Generate a key with <Code>openssl rand -base64 32</Code>.</>}</Text>
        <Text size="sm">Set the key as <Code>VIGARA_TPLINK_MASTER_KEY</Code> in the Vigara server environment, then restart the service or recreate its container.</Text>
        <Text size="sm">Return here to enter the router’s local admin password.</Text>
      </Stack>
    </Alert>
  </Panel>
  return <Panel title="TP-Link password">
    <form onSubmit={(event) => { event.preventDefault(); void change('PUT') }}>
      <Stack gap="sm">
        <PasswordInput label="Local router password" description={credential.saved ? 'A password is saved for this router.' : 'Save the password to read telemetry from this router.'}
          autoComplete="new-password" maxLength={125} required value={password} onChange={(event) => setPassword(event.currentTarget.value)} disabled={busy} />
        {error && <Alert color="red">{error}</Alert>}
        {notice && <Alert color="green" role="status">{notice}</Alert>}
        <Group justify="flex-end">
          {credential.saved && <Button variant="default" onClick={() => void change('DELETE')} disabled={busy}>Remove password</Button>}
          <Button type="submit" loading={busy} disabled={!password}>{credential.saved ? 'Replace password' : 'Save password'}</Button>
        </Group>
      </Stack>
    </form>
  </Panel>
}

export function TPLinkTelemetry({ deviceId }: { deviceId: string }) {
  const endpoint = `/api/inventory/network/${encodeURIComponent(deviceId)}`
  const [report, setReport] = useState<Report>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  useEffect(() => {
    const controller = new AbortController()
    const load = () => void fetch(endpoint + '/tplink-telemetry', { signal: controller.signal }).then(async (response) => {
      if (!response.ok) return
      const data = await response.json() as Report
      if (!controller.signal.aborted) setReport(data)
    }).catch(() => undefined)
    load()
    const timer = window.setInterval(load, 15_000)
    return () => { controller.abort(); window.clearInterval(timer) }
  }, [endpoint])

  async function refresh() {
    if (busy || !report?.saved) return
    setBusy(true)
    setError('')
    try {
      const response = await fetch(endpoint + '/tplink-test', { method: 'POST' })
      if (!response.ok) throw new Error((await response.text()).trim() || 'Could not read TP-Link telemetry.')
      setReport(await response.json() as Report)
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not read TP-Link telemetry.')
    } finally {
      setBusy(false)
    }
  }

  if (!report?.saved) return null
  const result = report.snapshot
  const router = result?.router
  const canRefresh = !report.attemptedAt || Date.now() - Date.parse(report.attemptedAt) >= 30_000
  return <Panel title="TP-Link telemetry" actions={<Button size="xs" variant="light" loading={busy} disabled={!canRefresh} onClick={() => void refresh()}>Refresh now</Button>}>
    <Stack>
      <Text size="sm" c="dimmed">{report.observedAt ? `Last data ${new Date(report.observedAt).toLocaleString()}` : 'Waiting for the first reading.'}
        {report.nextAt ? ` · Next check ${new Date(report.nextAt).toLocaleTimeString()}` : ' · Scheduled checks paused'}</Text>
      {error && <Alert color="red">{error}</Alert>}
      {report.issue && <Alert color="yellow" title="Last poll reported a problem"><Text size="sm" style={{ whiteSpace: 'pre-line' }}>{report.issue}</Text></Alert>}
      {(router || result?.firmware) && <Table variant="vertical" layout="fixed">
        <Table.Tbody>
          {router?.wanIPv4 && <Table.Tr><Table.Th>WAN IPv4</Table.Th><Table.Td>{router.wanIPv4}</Table.Td></Table.Tr>}
          {router?.wanIPv6 && <Table.Tr><Table.Th>WAN IPv6</Table.Th><Table.Td>{router.wanIPv6}</Table.Td></Table.Tr>}
          {router?.wanUptimeSeconds !== undefined && <Table.Tr><Table.Th>WAN uptime</Table.Th><Table.Td>{formatDuration(router.wanUptimeSeconds)}</Table.Td></Table.Tr>}
          {router?.wiredClients !== undefined && <Table.Tr><Table.Th>Wired clients</Table.Th><Table.Td>{router.wiredClients}</Table.Td></Table.Tr>}
          {router?.wifiClients !== undefined && <Table.Tr><Table.Th>Wi-Fi clients</Table.Th><Table.Td>{router.wifiClients}</Table.Td></Table.Tr>}
          {router?.guestClients !== undefined && <Table.Tr><Table.Th>Guest clients</Table.Th><Table.Td>{router.guestClients}</Table.Td></Table.Tr>}
          {result?.firmware?.hardware && <Table.Tr><Table.Th>Hardware version</Table.Th><Table.Td>{result.firmware.hardware}</Table.Td></Table.Tr>}
          {result?.firmware?.version && <Table.Tr><Table.Th>Firmware version</Table.Th><Table.Td>{result.firmware.version}</Table.Td></Table.Tr>}
        </Table.Tbody>
      </Table>}
      {result?.mesh && (result.mesh.length ? <Table.ScrollContainer minWidth={420}>
        <Table>
          <Table.Thead><Table.Tr><Table.Th>EasyMesh device</Table.Th><Table.Th>Status</Table.Th><Table.Th>Backhaul</Table.Th><Table.Th>Clients</Table.Th><Table.Th>Firmware</Table.Th></Table.Tr></Table.Thead>
          <Table.Tbody>{result.mesh.map((node, index) => <Table.Tr key={index}>
            <Table.Td>{node.name || node.model || 'Unknown device'}</Table.Td>
            <Table.Td>{node.status || '—'}</Table.Td>
            <Table.Td>{node.backhaul === 'wire' ? 'Ethernet' : node.backhaul || '—'}</Table.Td>
            <Table.Td>{node.clients ?? '—'}</Table.Td>
            <Table.Td>{node.firmware || '—'}</Table.Td>
          </Table.Tr>)}</Table.Tbody>
        </Table>
      </Table.ScrollContainer> : <Text size="sm" c="dimmed">The router returned an empty EasyMesh list.</Text>)}
      {result?.portForwards && <details>
        <summary>Port forwards ({result.portForwards.length})</summary>
        {result.portForwards.length ? <Table.ScrollContainer minWidth={480}><Table>
          <Table.Thead><Table.Tr><Table.Th>Rule</Table.Th><Table.Th>External port</Table.Th><Table.Th>Destination</Table.Th><Table.Th>Protocol</Table.Th><Table.Th>State</Table.Th></Table.Tr></Table.Thead>
          <Table.Tbody>{result.portForwards.map((rule, index) => <Table.Tr key={index}>
            <Table.Td>{rule.name}</Table.Td><Table.Td>{rule.externalPort}</Table.Td>
            <Table.Td>{[rule.destination, rule.internalPort].filter(Boolean).join(':')}</Table.Td>
            <Table.Td>{rule.protocol}</Table.Td><Table.Td>{rule.state === 'on' || rule.state === 'true' ? 'Enabled' : rule.state === 'off' || rule.state === 'false' ? 'Disabled' : rule.state || '—'}</Table.Td>
          </Table.Tr>)}</Table.Tbody>
        </Table></Table.ScrollContainer> : <Text size="sm" c="dimmed">No port forwards configured.</Text>}
      </details>}
      {result?.systemLog && <details>
        <summary>System log ({result.systemLog.length} entries)</summary>
        {result.systemLog.length ? <Table.ScrollContainer minWidth={480}><Table>
          <Table.Thead><Table.Tr><Table.Th>Router time</Table.Th><Table.Th>Level</Table.Th><Table.Th>Category</Table.Th><Table.Th>Message</Table.Th></Table.Tr></Table.Thead>
          <Table.Tbody>{result.systemLog.map((entry, index) => <Table.Tr key={index}>
            <Table.Td>{entry.time || '—'}</Table.Td><Table.Td>{entry.level || '—'}</Table.Td>
            <Table.Td>{entry.category || '—'}</Table.Td><Table.Td style={{ overflowWrap: 'anywhere' }}>{entry.message || '—'}</Table.Td>
          </Table.Tr>)}</Table.Tbody>
        </Table></Table.ScrollContainer> : <Text size="sm" c="dimmed">The router returned no log entries.</Text>}
      </details>}
    </Stack>
  </Panel>
}
