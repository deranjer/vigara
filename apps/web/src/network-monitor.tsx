import { useState, type FormEvent } from 'react'
import { Alert, Button, Group, Modal, NumberInput, Stack, Text, TextInput } from '@mantine/core'
import type { Device } from './device-types'
import { Panel } from './ui'

function MonitorForm({ device, onSaved, onCancel }: { device?: Device; onSaved: (id: string) => void; onCancel?: () => void }) {
  const [name, setName] = useState(device?.name ?? '')
  const [address, setAddress] = useState(device?.target ?? '')
  const [port, setPort] = useState<string | number>(device?.port ?? 80)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [saved, setSaved] = useState(false)
  const canSave = !!name.trim() && !!address.trim() && typeof port === 'number' && Number.isInteger(port) && port >= 1 && port <= 65535

  async function submit(event: FormEvent) {
    event.preventDefault()
    if (!canSave || busy) return
    setBusy(true)
    setError('')
    setSaved(false)
    try {
      const response = await fetch('/api/inventory/network' + (device ? '/' + encodeURIComponent(device.id) : ''), {
        method: device ? 'PUT' : 'POST',
        credentials: 'same-origin',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ name: name.trim(), address: address.trim(), port }),
      })
      if (!response.ok) throw new Error((await response.text()).trim().slice(0, 300) || 'Could not save the network monitor.')
      const result: { id: string } = await response.json()
      setSaved(true)
      onSaved(result.id)
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not save the network monitor.')
    } finally {
      setBusy(false)
    }
  }

  return <form onSubmit={(event) => void submit(event)}>
    <Stack>
      <Text size="sm" c="dimmed">The Vigara server checks whether it can connect to this device’s management port once a minute.</Text>
      <TextInput label="Device name" placeholder="Archer BE550" required maxLength={128} value={name} disabled={busy} onChange={(event) => setName(event.currentTarget.value)} />
      <TextInput label="Private IP address" placeholder="192.168.1.1" required maxLength={64} value={address} disabled={busy} onChange={(event) => setAddress(event.currentTarget.value)} />
      <NumberInput label="TCP port" required min={1} max={65535} allowDecimal={false} value={port} disabled={busy} onChange={setPort} />
      {!device && <Alert color="blue" title="Optional TP-Link monitoring">
        For read-only telemetry from an Archer BE550, set <code>VIGARA_TPLINK_MASTER_KEY</code> on the Vigara server to 32 random bytes encoded in Base64.
        After adding the monitor, open its <strong>Settings → TP-Link password</strong> and save the router’s local admin password.
      </Alert>}
      {error && <Alert color="red">{error}</Alert>}
      {device && saved && <Alert color="green">Monitor settings saved.</Alert>}
      <Group justify="flex-end">
        {onCancel && <Button variant="default" onClick={onCancel} disabled={busy}>Cancel</Button>}
        <Button type="submit" loading={busy} disabled={!canSave}>{device ? 'Save settings' : 'Add monitor'}</Button>
      </Group>
    </Stack>
  </form>
}

export function NetworkMonitorDialog({ onClose, onSaved }: { onClose: () => void; onSaved: (id: string) => void }) {
  return <Modal opened onClose={onClose} title="Monitor a network device" closeOnClickOutside={false} closeOnEscape={false} withCloseButton={false}>
    <MonitorForm onSaved={onSaved} onCancel={onClose} />
  </Modal>
}

export function NetworkMonitorSettings({ device, onSaved }: { device: Device; onSaved: () => void }) {
  return <Panel title="TCP settings"><MonitorForm device={device} onSaved={onSaved} /></Panel>
}

export function NetworkMonitorOverview({ device }: { device: Device }) {
  const latency = device.latest?.metrics?.find((metric) => metric.name === 'network_check_latency_milliseconds')?.value
  return <Panel title="Management port">
    <Stack gap="xs">
      {!device.telemetryObservedAt ? <Text size="sm">Waiting for the first server check.</Text>
        : device.status === 'stale' ? <Text size="sm">The last server check is out of date.</Text>
        : device.status === 'healthy' ? <Text size="sm">Reachable{latency === undefined ? '' : ` · ${latency.toFixed(1)} ms`}</Text>
        : device.collectionErrors?.map((error) => <Alert color="red" key={error.capability}>{error.message}</Alert>)}
      {device.telemetryObservedAt && <Text c="dimmed" size="sm">Last checked {new Date(device.telemetryObservedAt).toLocaleString()}</Text>}
    </Stack>
  </Panel>
}
