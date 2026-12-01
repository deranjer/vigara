import { useEffect, useState, type FormEvent } from 'react'
import { Alert, Button, Code, Group, Modal, PasswordInput, Select, Stack, Table, Text, TextInput } from '@mantine/core'
import type { Device } from './device-types'
import { Panel } from './ui'
import { upgradeStatus } from './synology-status'

type SNMPVersion = '2c' | '3'

const authProtocols = [
  { value: 'sha', label: 'SHA (SHA-1)' },
  { value: 'sha224', label: 'SHA-224' },
  { value: 'sha256', label: 'SHA-256' },
  { value: 'sha384', label: 'SHA-384' },
  { value: 'sha512', label: 'SHA-512' },
]

type MonitorFormProps = { device?: Device; onSaved: (id: string) => void; onCancel?: () => void }

function MonitorForm({ device, onSaved, onCancel }: MonitorFormProps) {
  const [name, setName] = useState(device?.name ?? '')
  const [address, setAddress] = useState(device?.target ?? '')
  const [version, setVersion] = useState<SNMPVersion>(device?.snmpVersion ?? (device ? '2c' : '3'))
  const [community, setCommunity] = useState('')
  const [username, setUsername] = useState('')
  const [authProtocol, setAuthProtocol] = useState('sha')
  const [authPassword, setAuthPassword] = useState('')
  const [privacyPassword, setPrivacyPassword] = useState('')
  const [replaceCredentials, setReplaceCredentials] = useState(false)
  const needsCredentials = !device || address.trim() !== device.target || version !== (device.snmpVersion ?? '2c')
  const showCredentials = needsCredentials || replaceCredentials
  const [error, setError] = useState('')
  const [saved, setSaved] = useState(false)
  const [busy, setBusy] = useState(false)

  async function submit(event: FormEvent) {
    event.preventDefault()
    if (busy) return
    setBusy(true)
    setError('')
    setSaved(false)
    try {
      const path = '/api/inventory/synology' + (device ? '/' + encodeURIComponent(device.id) : '')
      const response = await fetch(path, {
        method: device ? 'PUT' : 'POST',
        credentials: 'same-origin',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          name, address, version,
          ...(showCredentials && (version === '2c' ? { community } : { v3: { username, authProtocol, authPassword, privacyPassword } })),
        }),
      })
      if (!response.ok) throw new Error((await response.text()).trim().slice(0, 300) || 'Could not save the Synology monitor.')
      const result = await response.json() as { id: string; address: string }
      setAddress(result.address)
      setCommunity('')
      setUsername('')
      setAuthPassword('')
      setPrivacyPassword('')
      setReplaceCredentials(false)
      setSaved(true)
      onSaved(result.id)
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not save the Synology monitor.')
    } finally {
      setBusy(false)
    }
  }

  return <form onSubmit={(event) => void submit(event)}>
    <Stack>
      <TextInput label="Device name" value={name} onChange={(event) => setName(event.currentTarget.value)} required maxLength={128} disabled={busy} />
      <TextInput label="NAS IP address" placeholder="192.168.1.23" value={address} onChange={(event) => setAddress(event.currentTarget.value)} required disabled={busy} autoComplete="off" spellCheck={false} />
      <Select label="SNMP version" allowDeselect={false} value={version} onChange={(value) => { if (value === '2c' || value === '3') setVersion(value) }} disabled={busy}
        data={[{ value: '3', label: 'SNMPv3 (authenticated and encrypted)' }, { value: '2c', label: 'SNMP v2c' }]} />
      {!needsCredentials && <Button type="button" variant="subtle" size="xs" style={{ alignSelf: 'flex-start' }} disabled={busy}
        onClick={() => setReplaceCredentials(!replaceCredentials)}>{replaceCredentials ? 'Keep saved credentials' : 'Replace credentials'}</Button>}
      {showCredentials && (version === '2c'
        ? <PasswordInput label="SNMP v2c community" value={community} onChange={(event) => setCommunity(event.currentTarget.value)} required maxLength={64} disabled={busy} autoComplete="new-password"
          description="Use the community configured in DSM. SNMP v2c sends it in cleartext." />
        : <>
          <TextInput label="SNMPv3 username" value={username} onChange={(event) => setUsername(event.currentTarget.value)} required maxLength={32} disabled={busy} autoComplete="off" spellCheck={false} />
          <Select label="Authentication protocol" data={authProtocols} value={authProtocol} onChange={(value) => { if (value) setAuthProtocol(value) }} allowDeselect={false} disabled={busy} />
          <PasswordInput label="Authentication password" value={authPassword} onChange={(event) => setAuthPassword(event.currentTarget.value)} required minLength={8} maxLength={127} disabled={busy} autoComplete="new-password" />
          <PasswordInput label="Privacy password" description="Enable SNMP privacy in DSM and select AES." value={privacyPassword} onChange={(event) => setPrivacyPassword(event.currentTarget.value)} required minLength={8} maxLength={127} disabled={busy} autoComplete="new-password" />
        </>)}
      {!device && <Text size="sm" c="dimmed">Allow UDP 161 from the Vigara server in DSM.</Text>}
      {error && <Alert color="red" role="alert">{error}</Alert>}
      {saved && <Alert color="green" role="status">SNMP settings saved.</Alert>}
      <Group justify="flex-end">
        {onCancel && <Button variant="default" onClick={onCancel} disabled={busy}>Cancel</Button>}
        <Button type="submit" loading={busy}>{device ? 'Save settings' : 'Add NAS'}</Button>
      </Group>
    </Stack>
  </form>
}

export function SynologyMonitorDialog({ onClose, onSaved }: { onClose: () => void; onSaved: (id: string) => void }) {
  const [status, setStatus] = useState<'checking' | 'configured' | 'missing' | 'unavailable'>('checking')
  const [attempt, setAttempt] = useState(0)

  useEffect(() => {
    const controller = new AbortController()
    void fetch('/api/inventory/synology/status', { credentials: 'same-origin', signal: controller.signal })
      .then(async (response) => {
        if (!response.ok) throw new Error()
        const result = await response.json() as { configured: boolean }
        if (typeof result?.configured !== 'boolean') throw new Error()
        if (!controller.signal.aborted) setStatus(result.configured ? 'configured' : 'missing')
      })
      .catch(() => { if (!controller.signal.aborted) setStatus('unavailable') })
    return () => controller.abort()
  }, [attempt])

  return <Modal opened onClose={onClose} title="Monitor a Synology NAS" closeOnClickOutside={false} closeOnEscape={false} withCloseButton={false}>
    {status === 'configured' ? <MonitorForm onSaved={onSaved} onCancel={onClose} /> : <Stack>
      {status === 'checking' && <Text size="sm" role="status">Checking SNMP configuration…</Text>}
      {status === 'missing' && <Alert color="yellow" title="Server setup required" role="alert">
        <Stack gap="xs">
          <Text size="sm">Vigara needs an encryption key to store SNMP credentials in its database. Generate it with <Code>openssl rand -base64 32</Code>.</Text>
          <Text size="sm">Set the output as <Code>VIGARA_SNMP_MASTER_KEY</Code> in the Vigara server environment. Restart the service or recreate its container, then check again.</Text>
        </Stack>
      </Alert>}
      {status === 'unavailable' && <Alert color="yellow" role="alert">Could not check SNMP configuration. Check your connection and try again.</Alert>}
      <Group justify="flex-end">
        <Button variant="default" onClick={onClose}>Cancel</Button>
        {status !== 'checking' && <Button onClick={() => { setStatus('checking'); setAttempt(attempt + 1) }}>Check again</Button>}
      </Group>
    </Stack>}
  </Modal>
}

export function SynologyMonitorSettings({ device, onSaved }: { device: Device; onSaved: () => void }) {
  return <Panel title="SNMP settings"><MonitorForm device={device} onSaved={onSaved} /></Panel>
}

const diskDeployment: Record<number, string> = {
  1: 'Normal',
  2: 'Initialized',
  3: 'Not initialized',
  4: 'System partition failed',
  5: 'Crashed',
}

export function SynologyOverview({ device }: { device: Device }) {
  const samples = device.latest?.metrics ?? []
  const inventory = device.latest?.synology
  const cpu = samples.find((metric) => metric.name === 'cpu_used_percent')?.value ?? inventory?.cpuPercent
  const memory = samples.find((metric) => metric.name === 'memory_used_percent')?.value ?? inventory?.memoryPercent
  const system = samples.find((metric) => metric.name === 'synology_system_status')?.value
  const temperature = samples.find((metric) => metric.name === 'synology_temperature_celsius')?.value
  const disks = new Map<string, { id?: string; model?: string; type?: string; serial?: string; osName?: string; status?: number; temperature?: number }>()
  for (const disk of inventory?.disks ?? []) disks.set(disk.index, { ...disk })
  const showDiskSerial = Array.from(disks.values()).some((disk) => !!disk.serial)
  const upgrade = inventory?.upgradeStatus === undefined ? undefined : upgradeStatus[inventory.upgradeStatus]
  for (const metric of samples) {
    const index = metric.labels?.disk_index
    if (!index) continue
    const disk = disks.get(index) ?? {}
    if (metric.name === 'synology_disk_status') disk.status = metric.value
    if (metric.name === 'synology_disk_temperature_celsius') disk.temperature = metric.value
    disks.set(index, disk)
  }
  const lastPoll = device.telemetryObservedAt
  return <Stack>
    <Panel title="NAS status">
      <Stack gap="sm">
        <Text size="sm" c="dimmed">{lastPoll ? 'Last poll · ' + new Date(lastPoll).toLocaleString() : 'Waiting for the first SNMP poll.'}</Text>
        {device.collectionErrors?.map(({ message }, index) => <Alert key={index} color="red">{message}</Alert>)}
        {inventory && <Group gap="xl">
          {inventory.model && <div><Text size="sm" c="dimmed">Model</Text><Text>{inventory.model}</Text></div>}
          {inventory.serial && <div><Text size="sm" c="dimmed">NAS serial number</Text><Text>{inventory.serial}</Text></div>}
          {inventory.dsmVersion && <div><Text size="sm" c="dimmed">DSM version</Text><Text>{inventory.dsmVersion}</Text></div>}
          {upgrade && <div><Text size="sm" c="dimmed">DSM update</Text><Text>{upgrade}</Text></div>}
        </Group>}
        <Group gap="xl">
          <div><Text size="sm" c="dimmed">System partition</Text><Text>{system === 1 ? 'Normal' : system === 2 ? 'Failed' : '—'}</Text></div>
          <div><Text size="sm" c="dimmed">NAS temperature</Text><Text>{temperature === undefined ? '—' : temperature + ' °C'}</Text></div>
          {cpu !== undefined && <div><Text size="sm" c="dimmed">CPU utilization</Text><Text>{cpu}%</Text></div>}
          {memory !== undefined && <div><Text size="sm" c="dimmed">Memory utilization</Text><Text>{memory}%</Text></div>}
        </Group>
      </Stack>
    </Panel>
    {!!disks.size && <Panel title="Disks">
      <Table.ScrollContainer minWidth={620}>
      <Table>
        <Table.Thead><Table.Tr><Table.Th>Drive</Table.Th><Table.Th>Model</Table.Th><Table.Th>Type</Table.Th>
          {showDiskSerial && <Table.Th>Serial number</Table.Th>}<Table.Th>Deployment status</Table.Th><Table.Th>Temperature</Table.Th>
        </Table.Tr></Table.Thead>
        <Table.Tbody>{Array.from(disks).sort(([a], [b]) => a.localeCompare(b, undefined, { numeric: true })).map(([index, disk]) => <Table.Tr key={index}>
          <Table.Td>{disk.id || disk.osName || 'Drive'}<Text size="xs" c="dimmed">Index {index}</Text></Table.Td>
          <Table.Td>{disk.model || '—'}</Table.Td>
          <Table.Td>{disk.type || '—'}</Table.Td>
          {showDiskSerial && <Table.Td>{disk.serial || '—'}</Table.Td>}
          <Table.Td>{diskDeployment[disk.status ?? 0] ?? '—'}</Table.Td>
          <Table.Td>{disk.temperature === undefined ? '—' : disk.temperature + ' °C'}</Table.Td>
        </Table.Tr>)}</Table.Tbody>
      </Table>
      </Table.ScrollContainer>
    </Panel>}
  </Stack>
}
