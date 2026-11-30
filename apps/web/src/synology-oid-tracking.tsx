import { useEffect, useState, type FormEvent } from 'react'
import { Alert, Button, Group, Modal, Stack, Table, Text, TextInput } from '@mantine/core'
import { getJson } from './device-types'
import { Panel } from './ui'

export type TrackedOID = { id: string; oid: string; name: string; unit: string; kind: 'gauge' | 'counter'; enabled: boolean }
export type TrackSelection = { oid: string; type: string; name?: string }

export const canTrackOID = (type: string) => ['Integer', 'Gauge32', 'Uinteger32', 'TimeTicks', 'Counter32', 'Counter64'].includes(type)

async function writeTracking(path: string, method: string, input: object) {
  const response = await fetch(path, {
    method, credentials: 'same-origin', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(input),
  })
  if (!response.ok) throw new Error((await response.text()).trim().slice(0, 300) || 'Could not save tracking settings.')
  return response
}

export function useTrackedOIDs(deviceId: string) {
  const [items, setItems] = useState<TrackedOID[] | null>(null)
  const [loadError, setLoadError] = useState('')
  const [attempt, setAttempt] = useState(0)
  const endpoint = '/api/inventory/synology/' + encodeURIComponent(deviceId) + '/tracked'
  useEffect(() => {
    const abort = new AbortController()
    setLoadError('')
    void getJson<TrackedOID[]>(endpoint, abort.signal).then((result) => {
      if (!abort.signal.aborted) setItems(result)
    }).catch(() => {
      if (!abort.signal.aborted) setLoadError('Could not load tracked OIDs.')
    })
    return () => abort.abort()
  }, [endpoint, attempt])
  return { items, setItems, endpoint, loadError, retry: () => setAttempt((value) => value + 1) }
}

export function TrackOIDDialog({ selection, endpoint, onClose, onSaved }: {
  selection: TrackSelection; endpoint: string; onClose: () => void; onSaved: (item: TrackedOID) => void
}) {
  const [name, setName] = useState(selection.name ?? '')
  const [unit, setUnit] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const counter = selection.type === 'Counter32' || selection.type === 'Counter64'

  async function save(event: FormEvent) {
    event.preventDefault()
    if (busy) return
    setBusy(true)
    setError('')
    try {
      const response = await writeTracking(endpoint, 'POST', { oid: selection.oid, name, unit })
      onSaved(await response.json() as TrackedOID)
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not track this OID.')
    } finally {
      setBusy(false)
    }
  }

  return <Modal opened onClose={onClose} title="Track this OID" closeOnClickOutside={!busy} closeOnEscape={!busy} withCloseButton={!busy}>
    <form onSubmit={(event) => void save(event)}>
      <Stack>
        <Text size="sm" ff="monospace" style={{ overflowWrap: 'anywhere' }}>{selection.oid}</Text>
        <TextInput label="Metric name" value={name} onChange={(event) => setName(event.currentTarget.value)} required maxLength={64} disabled={busy} />
        <TextInput label="Unit (optional)" value={unit} onChange={(event) => setUnit(event.currentTarget.value)} maxLength={24} disabled={busy}
          description={counter ? 'Enter the counter’s base unit, such as By. Vigara charts the change per second.' : 'For example %, °C, or RPM. Vigara charts the value returned by the NAS.'} />
        {error && <Alert color="red" role="alert">{error}</Alert>}
        <Group justify="flex-end">
          <Button variant="default" onClick={onClose} disabled={busy}>Cancel</Button>
          <Button type="submit" loading={busy}>Track OID</Button>
        </Group>
      </Stack>
    </form>
  </Modal>
}

export function TrackedOIDList({ items, endpoint, onChange, loadError, onRetry }: {
  items: TrackedOID[] | null; endpoint: string; onChange: (item: TrackedOID) => void; loadError: string; onRetry: () => void
}) {
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')
  async function toggle(item: TrackedOID) {
    setBusy(item.id)
    setError('')
    try {
      await writeTracking(endpoint + '/' + encodeURIComponent(item.id), 'PATCH', { enabled: !item.enabled })
      onChange({ ...item, enabled: !item.enabled })
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not update tracking.')
    } finally {
      setBusy('')
    }
  }

  if (loadError) return <Alert color="red" role="alert">{loadError} <Button variant="subtle" size="xs" onClick={onRetry}>Retry</Button></Alert>
  if (!items?.length) return null
  const active = items.filter((item) => item.enabled).length

  return <Panel title="Tracked OIDs">
    <Stack>
      <Text size="sm" c="dimmed">{active} of 16 active · {items.length} of 64 saved. Samples appear in Metrics → Explore history.</Text>
      {error && <Alert color="red" role="alert">{error}</Alert>}
      <Table.ScrollContainer minWidth={460}>
        <Table>
          <Table.Thead><Table.Tr><Table.Th>Metric</Table.Th><Table.Th>Unit</Table.Th><Table.Th>Tracking</Table.Th><Table.Th aria-label="Actions" /></Table.Tr></Table.Thead>
          <Table.Tbody>{items.map((item) => <Table.Tr key={item.id}>
            <Table.Td>{item.name}<Text size="xs" c="dimmed" style={{ overflowWrap: 'anywhere' }}>{item.oid}</Text></Table.Td>
            <Table.Td>{item.kind === 'counter' ? (item.unit || '1') + '/s' : item.unit || '—'}</Table.Td>
            <Table.Td>{item.enabled ? 'Active' : 'Paused'}</Table.Td>
            <Table.Td><Button variant="subtle" size="xs" loading={busy === item.id} disabled={!!busy || (!item.enabled && active >= 16)}
              aria-label={(item.enabled ? 'Pause ' : 'Resume ') + item.name} onClick={() => void toggle(item)}>{item.enabled ? 'Pause' : 'Resume'}</Button></Table.Td>
          </Table.Tr>)}</Table.Tbody>
        </Table>
      </Table.ScrollContainer>
    </Stack>
  </Panel>
}
