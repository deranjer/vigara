import { useEffect, useState } from 'react'
import { Alert, Badge, Button, Card, Checkbox, Code, Group, Loader, NumberInput, Select, SimpleGrid, Stack, TagsInput, Text, TextInput } from '@mantine/core'
import { Panel } from './ui'

type Fields = {
  name: string; url: string; icon?: string; description?: string; categories: string[]; widgetType?: string
}
type Candidate = Fields & { composeService: string; errors: string[] }
type Scan = { stackId: string; keys: string[]; candidates: Candidate[]; warning?: string }
type Entry = Fields & {
  stackId: string; composeService: string; source: string; id: string; published: boolean; orphaned: boolean; updatedAt: string
}
type Edit = { stackId: string; composeService: string; fields: Fields; original?: Entry; proposed?: Candidate }
type Credential = { id: string; audience: string; show_vigara_link: boolean; expires_at: string }

async function request<T>(path: string, method = 'GET', data?: unknown): Promise<T> {
  const response = await fetch('/api/publications/' + path, {
    method, credentials: 'same-origin', headers: data ? { 'Content-Type': 'application/json' } : undefined,
    body: data ? JSON.stringify(data) : undefined,
  })
  if (!response.ok) throw new Error((await response.text()).trim() || 'Could not load published services.')
  return response.json()
}

function fields({ name, url, description, icon, widgetType, categories }: Fields): Fields {
  return { name, url, description, icon, widgetType, categories }
}

export function matchCandidate(entries: Entry[], stackId: string, candidate: Candidate) {
  const sameService = entries.filter(item => !item.orphaned && item.stackId === stackId && item.composeService === candidate.composeService)
  const match = sameService.find(item => item.source === 'homepage:' + candidate.composeService) ?? sameService.find(item => item.url === candidate.url)
  const changed = match && JSON.stringify(fields(match)) !== JSON.stringify(fields(candidate))
  return { match, changed }
}

function Preview({ value }: { value: Fields }) {
  return <div style={{ overflowWrap: 'anywhere' }}>
    <Text fw={600} size="sm">{value.name || 'Untitled service'}</Text>
    <Text className="vg-mono" size="xs">{value.url || 'No launch URL'}</Text>
    {value.description && <Text size="sm">{value.description}</Text>}
    <Group gap="xs" mt={4}>
      {value.icon && <Text size="xs" c="dimmed">Icon · {value.icon}</Text>}
      {value.widgetType && <Text size="xs" c="dimmed">Widget · {value.widgetType}</Text>}
      {value.categories.map(category => <Badge key={category} variant="light" size="sm">{category}</Badge>)}
    </Group>
  </div>
}

function ServiceEditor({ edit, scans, busy, onSave, onCancel }: {
  edit: Edit; scans: Scan[]; busy: boolean; onSave: (value: Edit, publish: boolean) => void; onCancel: () => void
}) {
  const [value, setValue] = useState(edit)
  const { original, proposed, stackId, composeService, fields: form } = value
  const keys = scans.find(scan => scan.stackId === stackId)?.keys ?? []
  const valid = keys.includes(composeService) && !!form.name.trim() && !!form.url.trim()
  const importing = !!proposed && !original
  const set = (patch: Partial<Fields>) => setValue({ ...value, fields: { ...form, ...patch } })
  return <Stack gap="sm">
    {original?.orphaned && <Alert color="yellow">Select a saved stack and service to rebind this private entry. Its ID will stay the same.</Alert>}
    {proposed && <Card withBorder>
      <Text size="xs" c="dimmed">Homepage labels</Text>
      <Preview value={proposed} />
      {proposed.errors.map(error => <Text key={error} c="orange" size="sm">{error}</Text>)}
      {original && <Button mt="sm" variant="default" size="xs" disabled={busy} onClick={() => setValue({ ...value, fields: fields(proposed) })}>Use proposed fields</Button>}
    </Card>}
    {stackId && !keys.length && <Alert color="yellow">{scans.find(scan => scan.stackId === stackId)?.warning || 'Choose a stack with a saved Compose service.'}</Alert>}
    <SimpleGrid cols={{ base: 1, sm: 2 }} spacing="sm">
      <Select searchable label="Saved stack" required disabled={busy || importing || (scans.length === 1 && stackId === scans[0].stackId)} data={scans.map(scan => scan.stackId)} value={stackId || null}
        onChange={id => setValue({ ...value, stackId: id ?? '', composeService: '' })} />
      <Select searchable label="Compose service" required disabled={busy || importing} data={keys} value={composeService || null} onChange={name => setValue({ ...value, composeService: name ?? '' })} />
      <TextInput label="Display name" required maxLength={120} value={form.name} onChange={event => set({ name: event.currentTarget.value })} />
      <TextInput label="Launch URL" required placeholder="https://plex.example.com" value={form.url} onChange={event => set({ url: event.currentTarget.value })} />
      <TextInput label="Catalog icon slug" placeholder="plex" value={form.icon ?? ''} onChange={event => set({ icon: event.currentTarget.value })} />
      <TextInput label="Widget type" placeholder="plex" value={form.widgetType ?? ''} onChange={event => set({ widgetType: event.currentTarget.value })} />
      <TextInput label="Description" maxLength={500} value={form.description ?? ''} onChange={event => set({ description: event.currentTarget.value })} />
      <TagsInput label="Default categories" placeholder="Type and press Enter" value={form.categories} onChange={categories => set({ categories })} />
    </SimpleGrid>
    <Text size="xs" c="dimmed">Preview · All fields are shared when published. Omit passwords, keys, URL queries and variables.</Text>
    <Card withBorder><Preview value={form} /></Card>
    <Group justify="flex-end">
      <Button variant="subtle" disabled={busy} onClick={onCancel}>Cancel</Button>
      {!original?.published && <Button variant="default" disabled={!valid || busy} onClick={() => onSave(value, false)}>{original?.orphaned ? 'Rebind privately' : 'Save privately'}</Button>}
      <Button disabled={!valid} loading={busy} onClick={() => onSave(value, true)}>
        {original?.orphaned ? 'Rebind and publish' : original?.published ? 'Save changes' : original ? 'Restore publication' : 'Publish service'}
      </Button>
    </Group>
  </Stack>
}

export function PublishedServices({ stackId }: { stackId?: string }) {
  const [entries, setEntries] = useState<Entry[]>([])
  const [scans, setScans] = useState<Scan[]>([])
  const [review, setReview] = useState(false)
  const [edit, setEdit] = useState<Edit>()
  const [busy, setBusy] = useState(true)
  const [error, setError] = useState('')
  const [reload, setReload] = useState(0)
  useEffect(() => {
    let active = true
    request<Entry[]>('services').then(data => { if (active) setEntries(data) })
      .catch((cause: Error) => { if (active) setError(cause.message) })
      .finally(() => { if (active) setBusy(false) })
    return () => { active = false }
  }, [reload])

  async function run(action: () => Promise<void>) {
    setBusy(true)
    setError('')
    try { await action() } catch (cause) { setError((cause as Error).message) } finally { setBusy(false) }
  }

  function scan(mode: 'import' | 'create' | Entry) {
    void run(async () => {
      const data = await request<Scan[]>('scan' + (stackId ? '?stackId=' + encodeURIComponent(stackId) : ''))
      setScans(data)
      if (mode === 'import') { setReview(true); return }
      if (mode === 'create') {
        if (!data.length) throw new Error('Save a stack in Git before adding a service.')
        const first = data.length === 1 ? data[0] : data.find(item => item.stackId === stackId)
        setEdit({ stackId: first?.stackId ?? '', composeService: first?.keys.length === 1 ? first.keys[0] : '', fields: { name: '', url: '', categories: [] } })
      } else {
        setEdit({ original: mode, stackId: mode.orphaned ? '' : mode.stackId, composeService: mode.orphaned ? '' : mode.composeService, fields: fields(mode) })
      }
    })
  }

  function update(item: Entry) {
    setEntries(current => [item, ...current.filter(entry => entry.id !== item.id)])
    setEdit(undefined)
  }

  function save(value: Edit, published: boolean) {
    const { original, proposed, stackId, composeService } = value
    void run(async () => update(await request<Entry>(original ? 'services/' + original.id : 'services', original ? 'PUT' : 'POST', {
      ...value.fields, stackId, composeService, published, homepage: !!proposed && !original,
      updatedAt: original?.updatedAt, rebind: !!original?.orphaned,
    })))
  }

  const visible = entries.filter(item => !stackId || (item.stackId === stackId && !item.orphaned))
  return <Stack>
    <Panel title={stackId ? 'Published services' : 'Catalog'} count={visible.filter(entry => entry.published).length}>
      <Stack gap="sm">
        <Text c="dimmed" size="sm">Publish shortcuts for read-only dashboards. Changes leave Git and deployments untouched.</Text>
        {error && <Alert color="red">{error} <Button size="compact-xs" variant="subtle" onClick={() => { setEdit(undefined); setError(''); setBusy(true); setReload(n => n + 1) }}>Reload entries</Button></Alert>}
        {edit ? <ServiceEditor edit={edit} scans={scans} busy={busy} onSave={save} onCancel={() => { setEdit(undefined); setError('') }} /> : <>
          <Group gap="xs">
            <Button size="xs" disabled={busy} onClick={() => scan('create')}>Add service</Button>
            <Button size="xs" variant="default" disabled={busy} onClick={() => scan('import')}>Import from Homepage labels</Button>
            {busy && <Loader size="xs" />}
          </Group>
          {review && <>
            <Group justify="space-between"><Text fw={600} size="sm">Review saved labels</Text><Button size="compact-xs" variant="subtle" onClick={() => setReview(false)}>Close review</Button></Group>
            {scans.every(scan => !scan.candidates.length) && <Text size="sm">No Homepage labels found.</Text>}
            {scans.filter(scan => scan.warning || scan.candidates.length).map(scan => <Stack gap="xs" key={scan.stackId}>
              {scan.warning && <Alert color="yellow">{scan.stackId} · {scan.warning}</Alert>}
              {scan.candidates.map(candidate => {
                const { match, changed } = matchCandidate(entries, scan.stackId, candidate)
                return <Card key={candidate.composeService} withBorder>
                  <Group justify="space-between">
                    <Text size="xs" c="dimmed">{scan.stackId} / {candidate.composeService}</Text>
                    {match && <Badge color={changed ? 'orange' : 'gray'}>{changed ? 'Fields differ' : 'Already saved'}</Badge>}
                  </Group>
                  <Preview value={candidate} />
                  {candidate.errors.map(message => <Text key={message} size="sm" c="orange">{message}</Text>)}
                  {match && <Text size="sm" mt="xs">Existing entry · {match.name} · {match.published ? 'Published' : 'Private'}</Text>}
                  {(!match || changed) && <Group mt="sm"><Button size="xs" variant="default" disabled={busy} onClick={() => setEdit({
                    stackId: scan.stackId, composeService: candidate.composeService, fields: fields(match ?? candidate), original: match, proposed: candidate,
                  })}>{match ? 'Compare and edit' : 'Review and publish'}</Button></Group>}
                </Card>
              })}
            </Stack>)}
          </>}
          {!busy && !visible.length && <Text size="sm" c="dimmed">No services saved yet.</Text>}
          {visible.map(entry => <Card withBorder key={entry.id}>
            <Group justify="space-between" mb="xs">
              <Text size="xs" c="dimmed">{entry.stackId} / {entry.composeService} · {entry.source === 'manual' ? 'Manual' : 'Homepage'}</Text>
              <Badge color={entry.orphaned ? 'orange' : entry.published ? 'green' : 'gray'}>{entry.orphaned ? 'Orphaned · private' : entry.published ? 'Published' : 'Private'}</Badge>
            </Group>
            <Preview value={entry} />
            <Group mt="sm" gap="xs">
              <Button size="compact-xs" variant="default" disabled={busy} onClick={() => scan(entry)}>{entry.orphaned ? 'Rebind' : entry.published ? 'Edit' : 'Edit or restore'}</Button>
              {entry.published && <Button size="compact-xs" variant="subtle" color="red" disabled={busy} onClick={() => void run(async () =>
                update(await request<Entry>('services/' + entry.id + '/unpublish', 'POST', { updatedAt: entry.updatedAt })))}>Unpublish</Button>}
            </Group>
          </Card>)}
        </>}
      </Stack>
    </Panel>
    {!stackId && <DashboardCredentials />}
  </Stack>
}

function DashboardCredentials() {
  const [items, setItems] = useState<Credential[]>([])
  const [audience, setAudience] = useState('')
  const [days, setDays] = useState<string | number>(90)
  const [showVigaraLink, setShowLink] = useState(false)
  const [token, setToken] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(true)
  useEffect(() => {
    request<Credential[]>('credentials').then(setItems).catch((e: Error) => setError(e.message)).finally(() => setBusy(false))
  }, [])
  async function change(action: 'issue' | 'rotate' | 'revoke', item?: Credential) {
    if (item && !window.confirm(`Immediately invalidate the current credential for ${item.audience}?`)) return
    setBusy(true)
    setError('')
    setToken('')
    try {
      const path = 'credentials' + (item ? '/' + item.id : '') + (action === 'rotate' ? '/rotate' : '')
      const result = action === 'revoke' ? await request<{ token?: string }>(path, 'DELETE')
        : await request<{ token: string }>(path, 'POST', { audience, days: Number(days), showVigaraLink })
      setToken(result.token ?? '')
      setItems(await request<Credential[]>('credentials'))
      setAudience('')
    } catch (cause) { setError((cause as Error).message) } finally { setBusy(false) }
  }
  return <Panel title="Dashboard credentials"><Stack gap="sm">
    <Text size="sm" c="dimmed">Each credential can read all published services through <Code>GET /api/v1/services</Code>. Store it on the dashboard server.</Text>
    {error && <Alert color="red">{error}</Alert>}
    {token && <Alert title="Copy this token now" withCloseButton onClose={() => setToken('')}>
      <Text size="sm">It will only be shown once.</Text><Code block style={{ overflowWrap: 'anywhere', whiteSpace: 'pre-wrap' }}>{token}</Code>
    </Alert>}
    <Group align="end">
      <TextInput label="Dashboard audience" placeholder="Hamara" value={audience} onChange={event => setAudience(event.currentTarget.value)} />
      <NumberInput label="Lifetime in days" min={1} max={365} allowDecimal={false} value={days} onChange={setDays} />
      <Button size="sm" disabled={busy || !audience.trim() || !days} onClick={() => void change('issue')}>Issue token</Button>
    </Group>
    <Checkbox label="Include View in Vigara links for this audience" checked={showVigaraLink} onChange={event => setShowLink(event.currentTarget.checked)} />
    {items.map(item => <Group key={item.id} justify="space-between">
      <div><Text size="sm" fw={600}>{item.audience}</Text>
        <Text size="xs" c="dimmed">{item.show_vigara_link ? 'Stack links enabled' : 'No stack links'} · {Date.parse(item.expires_at) <= Date.now() ? 'Expired' : 'Expires'} {new Date(item.expires_at).toLocaleDateString()}</Text>
      </div>
      <Group gap="xs">
        <Button variant="default" size="compact-xs" disabled={busy || !days} onClick={() => void change('rotate', item)}>Rotate for {days} days</Button>
        <Button variant="subtle" color="red" size="compact-xs" disabled={busy} onClick={() => void change('revoke', item)}>Revoke</Button>
      </Group>
    </Group>)}
  </Stack></Panel>
}
