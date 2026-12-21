import { useCallback, useEffect, useState } from 'react'
import { Alert, Badge, Button, Checkbox, Group, MultiSelect, PasswordInput, Stack, Text, TextInput } from '@mantine/core'
import { Panel } from './ui'

type Host = { agentId: string; name: string; state: string; dockerTier?: string }
type Action = 'save' | 'test' | 'remove'
type Registry = { registry: string; username: string; image: string; verifiedAt: string; status: string }
type Inventory = { state: string; registries?: Registry[]; allowed?: string[] }
const messages: Record<string, string> = {
  saved: 'Credential saved and image access verified.',
  verified: 'Stored credential can access the selected image.',
  removed: 'Managed credential removed; other images from this registry may need credentials.',
  invalid: 'Enter a valid image reference, username and token.',
  not_enabled: 'This registry is not permitted by the device policy.',
  helper_required: 'This device requires a locally configured credential helper or a native Linux deploy-tier agent.',
  helper_failed: 'The device could not access its secure credential store.',
  not_configured: 'No managed credential is configured for this registry.',
  access_denied: 'Registry access failed. Check package permissions, token, tag and connectivity.',
  https_required: 'Registry management requires the agent to connect using HTTPS.',
  unavailable: 'Registry management is unavailable. Check connectivity, permissions and agent version.',
}
const successes = ['saved', 'verified', 'removed']

async function request(device: string, body: object): Promise<Inventory> {
  const response = await fetch('/api/docker/' + encodeURIComponent(device) + '/registry/credential', {
    credentials: 'same-origin', method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  })
  if (!response.ok) throw new Error('Registry management unavailable')
  return await response.json() as Inventory
}

export function RegistrySettings() {
  const [hosts, setHosts] = useState<Host[]>([])
  const [devices, setDevices] = useState<string[]>([])
  const [inventory, setInventory] = useState<Record<string, Inventory>>({})
  const [image, setImage] = useState('')
  const [username, setUsername] = useState('')
  const [token, setToken] = useState('')
  const [confirm, setConfirm] = useState(false)
  const [busy, setBusy] = useState<Action | null>(null)
  const [refreshing, setRefreshing] = useState(false)
  const [outcomes, setOutcomes] = useState<Record<string, string>>({})
  const [error, setError] = useState('')
  const secure = typeof window !== 'undefined' && window.location.protocol === 'https:'
  const refresh = useCallback(async () => {
    if (!secure) return
    setRefreshing(true)
    setError('')
    try {
      const response = await fetch('/api/containers', { credentials: 'same-origin' })
      if (!response.ok) throw new Error()
      const value = await response.json() as { hosts: Host[] }
      const eligible = value.hosts.filter(host => ['manage', 'exec', 'deploy'].includes(host.dockerTier ?? ''))
      setHosts(eligible)
      setDevices(previous => previous.filter(id => eligible.some(host => host.agentId === id && host.state === 'ok')))
      const entries = await Promise.all(eligible.map(async host => {
        let result: Inventory = { state: 'offline' }
        if (host.state === 'ok') {
          try { result = await request(host.agentId, { action: 'list', image: '' }) }
          catch { result = { state: 'unavailable' } }
        }
        return [host.agentId, result] as const
      }))
      setInventory(Object.fromEntries(entries))
    } catch { setError('Docker devices could not be loaded.') }
    finally { setRefreshing(false) }
  }, [secure])
  useEffect(() => { void refresh() }, [refresh])
  async function run(action: Action) {
    if (!secure || !devices.length || !image.trim() || busy || refreshing || (action === 'save' && (!username || !token)) || (action === 'remove' && !confirm)) return
    setBusy(action)
    setOutcomes({})
    try {
      const entries = await Promise.all(devices.map(async device => {
        try {
          const result = await request(device, { action, image: image.trim(), ...(action === 'save' ? { username, token } : {}) })
          return [device, result.state] as const
        } catch { return [device, 'unavailable'] as const }
      }))
      setOutcomes(Object.fromEntries(entries))
    } finally {
      setToken('')
      setConfirm(false)
      setBusy(null)
      await refresh()
    }
  }
  const disabled = !!busy || refreshing
  return <Stack gap="md" maw={1000}>
    <Alert color="blue" title="Device-scoped credentials">Use a read-only package token. Supported Linux deploy agents securely store credentials automatically; the server does not retain them. Saving replaces the managed credential for the registry on each selected device.</Alert>
    {!secure && <Alert color="orange">Open Vigara over HTTPS to manage registry credentials.</Alert>}
    <Panel>
      <Stack gap="sm">
        <Group justify="space-between"><Text fw={600}>Configured registries</Text><Button variant="default" size="xs" disabled={!secure || !!busy} loading={refreshing} onClick={() => void refresh()}>Refresh</Button></Group>
        {!hosts.length && !refreshing && <Text c="dimmed" size="sm">No eligible Docker devices are available.</Text>}
        {hosts.map(host => {
          const info = inventory[host.agentId]
          return <Stack key={host.agentId} gap="xs">
            <Group justify="space-between"><Text fw={500}>{host.name}</Text><Badge color={info?.state === 'listed' ? 'green' : 'gray'}>{info?.state === 'listed' ? 'Managed vault' : info?.state === 'legacy' ? 'Local helper' : info?.state ?? 'Loading'}</Badge></Group>
            {info?.state === 'listed' && <Text c="dimmed" size="xs">Allowed: {info.allowed?.join(', ') || 'None'}</Text>}
            {info?.state === 'listed' && !info.registries?.length && <Text c="dimmed" size="sm">No managed registries configured.</Text>}
            {info?.state === 'legacy' && <Text c="dimmed" size="sm">Existing local credentials are not inventoried. Use the form to test access.</Text>}
            {info?.registries?.map(registry => <Group key={registry.registry} justify="space-between" align="flex-start" wrap="wrap">
              <Stack gap={2} style={{ overflowWrap: 'anywhere', minWidth: 0 }}>
                <Text size="sm" fw={600}>{registry.registry} · {registry.username}</Text>
                <Text size="xs" c="dimmed">{registry.image}</Text>
                <Text size="xs" c="dimmed">Last verified: {registry.verifiedAt ? new Date(registry.verifiedAt).toLocaleString() : 'Never'}</Text>
              </Stack>
              <Group gap="xs"><Badge color={registry.status === 'verified' ? 'green' : 'orange'}>{registry.status === 'verified' ? 'Verified' : 'Access failed'}</Badge>
                <Button variant="light" size="xs" disabled={disabled} onClick={() => { setDevices([host.agentId]); setImage(registry.image); setUsername(registry.username); setToken(''); setConfirm(false); setOutcomes({}) }}>Manage</Button></Group>
            </Group>)}
          </Stack>
        })}
        <Text size="xs" c="dimmed">Offline devices cannot be queried or assigned credentials. Existing host Docker logins are not included in the managed inventory.</Text>
      </Stack>
    </Panel>
    <Panel>
      <Stack gap="md">
        <Text fw={600}>Add or manage a registry</Text>
        <MultiSelect label="Docker devices" placeholder="Choose online devices" data={hosts.filter(host => host.state === 'ok').map(host => ({ value: host.agentId, label: host.name }))} value={devices} onChange={value => { setDevices(value); setToken(''); setConfirm(false); setOutcomes({}) }} disabled={disabled} searchable />
        <TextInput label="Image to verify" placeholder="ghcr.io/owner/image:tag" value={image} onChange={event => { setImage(event.currentTarget.value); setConfirm(false); setOutcomes({}) }} disabled={disabled} />
        <Text c="dimmed" size="sm">Verify an exact image reference; credentials apply to the entire registry on the selected devices.</Text>
        <TextInput label="Registry username" value={username} onChange={event => setUsername(event.currentTarget.value)} autoComplete="off" disabled={disabled} />
        <PasswordInput label="Registry password or token" value={token} onChange={event => setToken(event.currentTarget.value)} autoComplete="new-password" disabled={disabled} />
        <Group>
          <Button disabled={!secure || !devices.length || !image.trim() || !username || !token || disabled} loading={busy === 'save'} onClick={() => void run('save')}>Verify & save / rotate</Button>
          <Button variant="default" disabled={!secure || !devices.length || !image.trim() || disabled} loading={busy === 'test'} onClick={() => void run('test')}>Test stored credential</Button>
        </Group>
        <Checkbox label="I understand removal affects all images using this managed registry credential on the selected devices." checked={confirm} onChange={event => setConfirm(event.currentTarget.checked)} disabled={disabled} />
        <Button color="red" variant="light" w="fit-content" disabled={!secure || !devices.length || !image.trim() || !confirm || disabled} loading={busy === 'remove'} onClick={() => void run('remove')}>Remove registry credential</Button>
        {Object.entries(outcomes).map(([device, state]) => <Alert key={device} title={hosts.find(host => host.agentId === device)?.name ?? 'Device'} color={successes.includes(state) ? 'green' : 'orange'}>{messages[state] ?? 'Registry operation failed.'}</Alert>)}
        {error && <Alert color="red">{error}</Alert>}
      </Stack>
    </Panel>
    <Text size="sm" c="dimmed">GHCR and Docker Hub are enabled by default on supported agents. A locally configured VIGARA_MANAGED_REGISTRIES policy overrides those defaults. Other device configurations retain the existing helper prerequisites.</Text>
  </Stack>
}
