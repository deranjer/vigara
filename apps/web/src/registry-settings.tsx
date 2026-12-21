import { useEffect, useState } from 'react'
import { Alert, Button, Checkbox, Group, PasswordInput, Select, Stack, Text, TextInput } from '@mantine/core'
import { Panel } from './ui'

type Host = { agentId: string; name: string; state: string; dockerTier?: string }
type Action = 'save' | 'test' | 'remove'
const messages: Record<string, string> = {
  saved: 'Credential saved on this device. Registry manifest access was verified.',
  verified: 'Stored credential can access the selected image.',
  removed: 'Credential removed from the device helper. Other images from this registry may need new credentials.',
  invalid: 'Enter a valid image reference, username and token.',
  not_enabled: 'The registry must be allowlisted in the agent service environment.',
  helper_required: 'Configure a supported Docker credential helper on this device first.',
  helper_failed: 'The credential helper refused the operation. Check its configuration on the device.',
  not_configured: 'No credential is configured for this registry.',
  access_denied: 'The registry refused image access. Check package permissions, token, tag and connectivity.',
  https_required: 'Registry management requires the agent to connect using HTTPS.',
}
const successes = ['saved', 'verified', 'removed']

export function RegistrySettings() {
  const [hosts, setHosts] = useState<Host[]>([])
  const [device, setDevice] = useState<string | null>(null)
  const [image, setImage] = useState('')
  const [username, setUsername] = useState('')
  const [token, setToken] = useState('')
  const [confirm, setConfirm] = useState(false)
  const [busy, setBusy] = useState<Action | null>(null)
  const [state, setState] = useState('')
  const [error, setError] = useState('')
  const secure = typeof window !== 'undefined' && window.location.protocol === 'https:'
  useEffect(() => {
    let active = true
    void fetch('/api/containers', { credentials: 'same-origin' }).then(async response => {
      if (!response.ok) throw new Error('Docker devices could not be loaded.')
      return await response.json() as { hosts: Host[] }
    }).then(value => { if (active) setHosts(value.hosts.filter(host => host.state === 'ok' && ['manage', 'exec', 'deploy'].includes(host.dockerTier ?? ''))) }).catch(() => { if (active) setError('Docker devices could not be loaded.') })
    return () => { active = false }
  }, [])
  async function run(action: Action) {
    if (!secure || !device || !image || busy || (action === 'save' && (!username || !token)) || (action === 'remove' && !confirm)) return
    setBusy(action)
    setError('')
    setState('')
    try {
      const response = await fetch('/api/docker/' + encodeURIComponent(device) + '/registry/credential', {
        credentials: 'same-origin', method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ action, image: image.trim(), ...(action === 'save' ? { username, token } : {}) }),
      })
      if (!response.ok) throw new Error('Registry management is unavailable on this device. Check the agent version and permissions.')
      const result = await response.json() as { state: string }
      setState(result.state)
    } catch {
      setError('Registry management request failed. Check the device connection and agent version.')
    } finally {
      setToken('')
      setConfirm(false)
      setBusy(null)
    }
  }
  return <Stack gap="md" maw={760}>
    <Alert color="blue" title="Device-scoped credentials">Credentials are stored only in the selected device’s configured Docker credential helper. Saving replaces an existing registry credential on that device; never use a broad token when a read-only one is sufficient.</Alert>
    {!secure && <Alert color="orange">Open Vigara over HTTPS to manage registry credentials.</Alert>}
    <Panel>
      <Stack gap="md">
        <Select label="Docker device" placeholder="Choose online device" data={hosts.map(host => ({ value: host.agentId, label: host.name }))} value={device} onChange={value => { setDevice(value); setToken(''); setConfirm(false); setState('') }} disabled={!!busy} />
        <TextInput label="Image to verify" placeholder="ghcr.io/owner/image:tag" value={image} onChange={event => { setImage(event.currentTarget.value); setConfirm(false); setState('') }} disabled={!!busy} />
        <Text c="dimmed" size="sm">Use a complete image reference. The agent checks the exact manifest before storing the credential. The credential applies to the registry on this device, not just this image.</Text>
        <TextInput label="Registry username" value={username} onChange={event => setUsername(event.currentTarget.value)} autoComplete="off" disabled={!!busy} />
        <PasswordInput label="Registry password or token" value={token} onChange={event => setToken(event.currentTarget.value)} autoComplete="new-password" disabled={!!busy} />
        <Group>
          <Button disabled={!secure || !device || !image || !username || !token || !!busy} loading={busy === 'save'} onClick={() => void run('save')}>Verify & save / rotate</Button>
          <Button variant="default" disabled={!secure || !device || !image || !!busy} loading={busy === 'test'} onClick={() => void run('test')}>Test stored credential</Button>
        </Group>
        <Checkbox label="I understand removal affects all images from this registry on the selected device." checked={confirm} onChange={event => setConfirm(event.currentTarget.checked)} disabled={!!busy} />
        <Button color="red" variant="light" w="fit-content" disabled={!secure || !device || !image || !confirm || !!busy} loading={busy === 'remove'} onClick={() => void run('remove')}>Remove registry credential</Button>
        {state && <Alert color={successes.includes(state) ? 'green' : 'orange'}>{messages[state] ?? 'Registry operation failed.'}</Alert>}
        {error && <Alert color="red">{error}</Alert>}
      </Stack>
    </Panel>
    <Text size="sm" c="dimmed">Device prerequisite: allowlist the exact registry hostname in VIGARA_MANAGED_REGISTRIES and configure a supported Docker credential helper for the agent account.</Text>
  </Stack>
}
