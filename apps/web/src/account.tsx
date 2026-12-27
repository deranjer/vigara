import { useEffect, useState, type FormEvent } from 'react'
import { Alert, Badge, Button, Card, Group, PasswordInput, Stack, Text, TextInput, Title } from '@mantine/core'
import { PasswordWhitespaceWarning } from './password-warning'

type AccountUser = { id: string; username: string; displayName: string; role: string }

export function Account({ user, onChanged, onSessionExpired }: { user: AccountUser; onChanged: (user: AccountUser) => void; onSessionExpired: () => void }) {
  const [currentPassword, setCurrentPassword] = useState('')
  const [newPassword, setNewPassword] = useState('')
  const [confirmation, setConfirmation] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [success, setSuccess] = useState(false)

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    setError(''); setSuccess(false)
    if (newPassword !== confirmation) { setError('New passwords do not match.'); return }
    setBusy(true)
    try {
      const response = await fetch('/api/auth/password', {
        method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ currentPassword, newPassword, confirmPassword: confirmation }),
      })
      if (response.status === 401) { onSessionExpired(); return }
      const result = await response.json().catch(() => ({})) as { user?: AccountUser; detail?: string }
      if (!response.ok || !result.user) throw new Error(result.detail || 'Could not change your password. Please try again.')
      onChanged(result.user)
      setCurrentPassword(''); setNewPassword(''); setConfirmation(''); setSuccess(true)
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not change your password.')
    } finally { setBusy(false) }
  }

  return <section className="account-page"><Stack gap="lg">
    <Card withBorder radius="md" padding="lg"><Stack gap="md">
      <Group justify="space-between"><Title order={3}>{user.displayName || user.username}</Title><Badge variant="light">{user.role}</Badge></Group>
      <TextInput label="Username" value={user.username} readOnly autoComplete="username" />
    </Stack></Card>
    <Card withBorder radius="md" padding="lg"><Stack>
      <div><Title order={3}>Change password</Title><Text size="sm" c="dimmed" mt="xs">Confirm your current password, then enter your new password twice.</Text></div>
      {success && <Alert color="green" title="Password changed" role="status">You’re still signed in here. Your other sessions have been signed out.</Alert>}
      {error && <Alert color="red" title="Password could not be changed" role="alert">{error}</Alert>}
      <form onSubmit={(event) => void submit(event)}><Stack gap="md">
        <PasswordInput label="Current password" name="currentPassword" autoComplete="current-password" value={currentPassword} onChange={(event) => { setCurrentPassword(event.currentTarget.value); setSuccess(false) }} required maxLength={1024} disabled={busy} />
        <PasswordInput label="New password" name="newPassword" autoComplete="new-password" description="At least 12 characters. Spaces are preserved exactly." value={newPassword} onChange={(event) => { setNewPassword(event.currentTarget.value); setSuccess(false) }} required minLength={12} maxLength={1024} disabled={busy} />
        <PasswordWhitespaceWarning value={newPassword} />
        <PasswordInput label="Confirm new password" name="confirmPassword" autoComplete="new-password" value={confirmation} onChange={(event) => { setConfirmation(event.currentTarget.value); setSuccess(false) }} required minLength={12} maxLength={1024} disabled={busy} error={confirmation && confirmation !== newPassword ? 'New passwords do not match.' : undefined} />
        <Text size="xs" c="dimmed">Changing your password signs out your other sessions.</Text>
        <Button type="submit" loading={busy} disabled={!currentPassword || newPassword.length < 12 || newPassword !== confirmation} style={{ alignSelf: 'flex-start' }}>Change password</Button>
      </Stack></form>
    </Stack></Card>
    <RememberedDevices key={String(success)} onSessionExpired={onSessionExpired} />
  </Stack></section>
}

type RememberedDevice = { id: string; label: string; lastUsed: string; validUntil: string }

function RememberedDevices({ onSessionExpired }: { onSessionExpired: () => void }) {
  const [devices, setDevices] = useState<RememberedDevice[] | null>(null)
  const [error, setError] = useState('')
  const [revoking, setRevoking] = useState('')
  const [attempt, setAttempt] = useState(0)
  useEffect(() => {
    const controller = new AbortController()
    async function load() {
      const response = await fetch('/api/auth/devices', { signal: controller.signal, cache: 'no-store' })
      if (!response.ok) throw new Error('Could not list remembered devices.')
      const rows = await response.json() as RememberedDevice[]
      if (!controller.signal.aborted) setDevices(rows ?? [])
    }
    void load().catch(() => {
      if (!controller.signal.aborted) setError('Could not list remembered devices.')
    })
    return () => controller.abort()
  }, [attempt])

  async function revoke(device: RememberedDevice) {
    if (!window.confirm(`Sign out ${device.label}? This device will need your password to sign in again.`)) return
    setRevoking(device.id)
    setError('')
    try {
      const response = await fetch('/api/auth/devices?id=' + encodeURIComponent(device.id), { method: 'DELETE' })
      if (response.status === 401) { onSessionExpired(); return }
      if (!response.ok) throw new Error()
      setDevices(rows => rows?.filter(row => row.id !== device.id) ?? [])
    } catch {
      setError('Could not sign out that device. Check your connection and retry.')
    } finally { setRevoking('') }
  }

  return <Card withBorder radius="md" padding="lg"><Stack>
    <Group justify="space-between">
      <Title order={3}>Remembered devices</Title>
      <Button size="xs" variant="default" disabled={!!revoking} onClick={() => { setError(''); setAttempt(value => value + 1) }}>Refresh</Button>
    </Group>
    <Text size="sm" c="dimmed">Phones with extended sign-in appear here. Sign out a lost phone to revoke its session and prevent renewal.</Text>
    {error && <Alert color="red" role="alert">{error}</Alert>}
    {!devices && !error && <Text>Loading devices…</Text>}
    {devices?.length === 0 && <Text>No remembered devices.</Text>}
    {devices?.map(device => <Group key={device.id} justify="space-between">
      <div><Text fw={600}>{device.label}</Text>
        <Text size="sm" c="dimmed">Last renewal {new Date(device.lastUsed).toLocaleString()} · Expires by {new Date(device.validUntil).toLocaleDateString()}</Text>
      </div>
      <Button color="red" variant="light" loading={revoking === device.id} disabled={!!revoking} onClick={() => void revoke(device)}>Sign out device</Button>
    </Group>)}
  </Stack></Card>
}
