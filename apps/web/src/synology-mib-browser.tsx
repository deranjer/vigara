import { useState, type FormEvent } from 'react'
import { Alert, Button, Group, Select, Stack, Table, Text, TextInput } from '@mantine/core'
import { Panel } from './ui'

const branches = [
  { value: '.1.3.6.1.4.1.6574', label: 'Synology enterprise' },
  { value: '.1.3.6.1.2.1', label: 'Standard MIBs' },
  { value: '.1.3.6.1', label: 'All SNMP branches' },
  { value: 'custom', label: 'Custom OID' },
]

const knownNames: Record<string, string> = {
  '.1.3.6.1.2.1.1.1.0': 'sysDescr',
  '.1.3.6.1.2.1.1.2.0': 'sysObjectID',
  '.1.3.6.1.2.1.1.3.0': 'sysUpTime',
  '.1.3.6.1.2.1.1.4.0': 'sysContact',
  '.1.3.6.1.2.1.1.5.0': 'sysName',
  '.1.3.6.1.2.1.1.6.0': 'sysLocation',
  '.1.3.6.1.4.1.6574.1.1.0': 'Synology system status',
  '.1.3.6.1.4.1.6574.1.2.0': 'Synology temperature',
}

function oidName(oid: string) {
  if (oid.startsWith('.1.3.6.1.4.1.6574.2.1.1.5.')) return 'Synology disk status'
  if (oid.startsWith('.1.3.6.1.4.1.6574.2.1.1.6.')) return 'Synology disk temperature'
  return knownNames[oid]
}

type Page = {
  rows: { oid: string; type: string; value: string; truncated?: boolean }[]
  next?: string
}

export function SynologyMIBBrowser({ deviceId }: { deviceId: string }) {
  const [branch, setBranch] = useState(branches[0].value)
  const [customRoot, setCustomRoot] = useState('')
  const [activeRoot, setActiveRoot] = useState('')
  const [cursors, setCursors] = useState<string[]>([])
  const [page, setPage] = useState<Page | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  async function browse(root: string, pages: string[]) {
    if (busy) return
    setBusy(true)
    setError('')
    try {
      const response = await fetch('/api/inventory/synology/' + encodeURIComponent(deviceId) + '/browse', {
        method: 'POST',
        credentials: 'same-origin',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ root, after: pages.at(-1) ?? '' }),
      })
      if (!response.ok) throw new Error((await response.text()).trim().slice(0, 300) || 'Could not browse the NAS.')
      setPage(await response.json() as Page)
      setActiveRoot(root)
      setCursors(pages)
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not browse the NAS.')
    } finally {
      setBusy(false)
    }
  }

  function submit(event: FormEvent) {
    event.preventDefault()
    void browse(branch === 'custom' ? customRoot.trim() : branch, [''])
  }

  return <Panel title="MIB browser">
    <Stack>
      <Text size="sm" c="dimmed">Read the OIDs exposed to this monitor’s SNMP credentials. Values are fetched live from the NAS.</Text>
      <form onSubmit={submit}>
        <Group align="end">
          <Select label="OID subtree" data={branches} value={branch} onChange={(value) => { if (value) setBranch(value) }} allowDeselect={false} disabled={busy} />
          {branch === 'custom' && <TextInput label="Numeric OID" placeholder=".1.3.6.1.4.1.6574.1" value={customRoot} onChange={(event) => setCustomRoot(event.currentTarget.value)} disabled={busy} required maxLength={512} />}
          <Button type="submit" loading={busy}>Browse</Button>
        </Group>
      </form>
      {error && <Alert color="red" role="alert">{error}</Alert>}
      {page && <>
        <Group justify="space-between">
          <Text size="sm" c="dimmed">Subtree {activeRoot} · Page {cursors.length}</Text>
          <Group gap="xs">
            <Button variant="default" size="xs" disabled={busy || cursors.length <= 1} onClick={() => void browse(activeRoot, cursors.slice(0, -1))}>Previous</Button>
            <Button variant="default" size="xs" disabled={busy || !page.next} onClick={() => { if (page.next) void browse(activeRoot, [...cursors, page.next]) }}>Next</Button>
          </Group>
        </Group>
        {page.rows.length === 0 ? <Text size="sm" c="dimmed">No OIDs returned on this page.</Text> : <Table.ScrollContainer minWidth={580}>
          <Table className="vg-table" verticalSpacing="xs">
            <Table.Thead><Table.Tr><Table.Th>OID</Table.Th><Table.Th>Type</Table.Th><Table.Th>Value</Table.Th></Table.Tr></Table.Thead>
            <Table.Tbody>{page.rows.map((row) => <Table.Tr key={row.oid}>
              <Table.Td><Text size="sm" ff="monospace" style={{ overflowWrap: 'anywhere' }}>{row.oid}</Text>{oidName(row.oid) && <Text size="xs" c="dimmed">{oidName(row.oid)}</Text>}</Table.Td>
              <Table.Td>{row.type}</Table.Td>
              <Table.Td style={{ overflowWrap: 'anywhere', maxWidth: 420 }}>{row.value}{row.truncated && '…'}</Table.Td>
            </Table.Tr>)}</Table.Tbody>
          </Table>
        </Table.ScrollContainer>}
      </>}
    </Stack>
  </Panel>
}
