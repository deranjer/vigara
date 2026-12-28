import { useEffect, useState } from 'react'
import { Alert, Button, Checkbox, Group, Modal, Radio, Select, Stack, Stepper, Table, Text, TextInput, Title, Tooltip } from '@mantine/core'

import { BackupFields, newBackupConfig, type BackupConfig } from './backup-config'
import { isAbsoluteBackupPath } from './backup-path-utils'
import { dockerEnrollment, supportsMountFiles } from './docker-enrollment'

type ServerOption = { url: string; secure: boolean }
type Availability = { serverUrl: string; serverUrls: ServerOption[]; allowInsecureHttp: boolean; targets: string[]; managedBackupsAvailable?: boolean; backupTargets?: string[]; releaseSync?: { enabled: boolean; state: string; tag?: string; error?: string } }
type ReinstallDevice = { id: string; name: string; platform: string; architecture: string }
type Props = { opened: boolean; onClose: () => void; userId: string; device?: ReinstallDevice }

const platforms = [
  { value: 'windows-amd64', label: 'Windows · x64' },
  { value: 'linux-amd64', label: 'Linux · x64' },
  { value: 'linux-arm64', label: 'Linux · ARM64' },
]
const dockerLevels = [
  { value: 'read', label: 'Monitor Docker', description: 'See containers, images, networks, and volumes. Inspect details and read container logs.' },
  { value: 'manage', label: 'Manage Docker resources', description: 'Also start, stop, restart, or recreate containers, pull images, and remove Docker resources.' },
  { value: 'exec', label: 'Manage Docker and open container terminals', description: 'Also open interactive shells inside running containers.' },
  { value: 'deploy', label: 'Manage Docker, open terminals, and deploy Compose stacks', description: 'Also deploy and redeploy Compose stacks from Vigara. Available on Linux.' },
]
const stepLabels = { device: 'Device', backups: 'Backups', access: 'Access', review: 'Review' }
type WizardStep = keyof typeof stepLabels

type BundleSettings = {
  selectedTarget: string | null; serverUrl: string | null; name: string
  backupFeature: boolean; backup: BackupConfig; backupPathDraft: string
  shellAccess: string | null; dockerEnabled: boolean; dockerCeiling: string
  dockerHost: string; composeRoot: string; stackOwner: string; dockerFiles: string | null
}

function newSettings(device?: ReinstallDevice): BundleSettings {
  return {
    selectedTarget: null, serverUrl: null, name: device?.name ?? '',
    backupFeature: false, backup: newBackupConfig(), backupPathDraft: '',
    shellAccess: device ? 'preserve' : 'disabled', dockerEnabled: false, dockerCeiling: 'read',
    dockerHost: '', composeRoot: '', stackOwner: '', dockerFiles: device ? 'preserve' : 'disabled',
  }
}

function readDraft(key: string): BundleSettings | null {
  try {
    const saved = window.localStorage.getItem(key)
    return saved ? JSON.parse(saved) as BundleSettings : null
  } catch {
    return null
  }
}

export function AddDevice({ opened, onClose, userId, device }: Props) {
  const draftKey = `vigara.bundle-draft.v1:${userId}:${device?.id ?? 'new'}`
  const [savedDraft, setSavedDraft] = useState(() => readDraft(draftKey))
  const [settings, setSettings] = useState(() => savedDraft ?? newSettings(device))
  const [draftMessage, setDraftMessage] = useState('')
  const [step, setStep] = useState(0)
  const [availability, setAvailability] = useState<Availability>({ serverUrl: '', serverUrls: [], allowInsecureHttp: false, targets: [] })
  const [availabilityLoaded, setAvailabilityLoaded] = useState(false)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [session, setSession] = useState('')
  const [status, setStatus] = useState('')
  const { selectedTarget, serverUrl: chosenServerUrl, name: draftName, backupFeature, backup, backupPathDraft,
    shellAccess, dockerEnabled, dockerCeiling, dockerHost, composeRoot, stackOwner, dockerFiles } = settings
  const name = device?.name ?? draftName
  const serverUrl = availability.serverUrls.length === 1 ? availability.serverUrls[0].url : chosenServerUrl ?? (availability.serverUrl || null)
  const pathsPending = !!backupPathDraft.trim()
  const steps: WizardStep[] = device ? ['device', 'access', 'review'] : ['device', 'backups', 'access', 'review']
  const isReview = steps[step] === 'review'
  const target = device ? `${device.platform}-${device.architecture}` : selectedTarget
  const mountFilesAvailable = supportsMountFiles(dockerCeiling, target, dockerHost)
  const effectiveDockerHost = dockerHost || (target?.startsWith('linux-') ? 'unix:///var/run/docker.sock' : 'http://127.0.0.1:2375')

  const selectedOption = availability.serverUrls.find((option) => option.url === serverUrl)
  const backupAvailable = availability.managedBackupsAvailable && availability.backupTargets?.includes(target ?? '')
  const bundleBlockers: string[] = []
  if (!availabilityLoaded) {
    bundleBlockers.push(error ? 'Could not check bundle availability. This form will retry.' : 'Checking bundle availability…')
  } else {
    if (!selectedOption) bundleBlockers.push(availability.serverUrls.length ? 'Choose a server address.' : 'Configure an agent server address in VIGARA_PUBLIC_URL.')
    if (!availability.targets.length) bundleBlockers.push('No agent bundles are available yet. See the Device step for details.')
    else if (!target) bundleBlockers.push('Choose an operating system and architecture.')
    else if (!availability.targets.includes(target)) bundleBlockers.push(device ? 'A reinstall bundle is unavailable for this device’s operating system and architecture.' : 'Choose an operating system and architecture with an available bundle.')
  }
  if (!name.trim()) bundleBlockers.push('Enter a device name.')
  if (backupFeature && availabilityLoaded && target && !backupAvailable) bundleBlockers.push('Managed backups are unavailable. Clear the backup selection to continue.')
  if (backupFeature && !device) {
    if (pathsPending) bundleBlockers.push(backup.sourcePaths.length ? 'Click Add path or clear the unfinished backup folder.' : 'Click Add path to add your first backup folder.')
    else if (!backup.sourcePaths.length) bundleBlockers.push('Add at least one folder to back up.')
    if (!isAbsoluteBackupPath(backup.repository)) bundleBlockers.push('Enter a full repository path on the device.')
    if (!backup.initialize && !backup.password?.trim()) bundleBlockers.push('Enter the existing repository password.')
    if (!backup.schedule.weekdays.length) bundleBlockers.push('Select at least one backup day.')
    if (!backup.schedule.time) bundleBlockers.push('Enter a backup time.')
    if (!backup.schedule.timezone.trim()) bundleBlockers.push('Enter a backup timezone, such as UTC.')
  }
  if (dockerEnabled && dockerCeiling === 'deploy' && target && !target.startsWith('linux-')) {
    bundleBlockers.push('Choose Linux for Compose stack deployment or change the Docker access level.')
  }
  const bundleBlocked = bundleBlockers.length > 0

  function update(patch: Partial<BundleSettings>) {
    setSettings((current) => ({ ...current, ...patch }))
    setDraftMessage('')
  }

  function saveDraft() {
    const draft = { ...settings, selectedTarget: target, serverUrl }
    setSavedDraft(draft)
    try {
      window.localStorage.setItem(draftKey, JSON.stringify({ ...draft, backup: { ...backup, password: undefined } }))
      setDraftMessage('Draft saved in this browser.')
    } catch {
      setDraftMessage(device ? 'Browser storage is unavailable. Keep this wizard open to retain your settings.' : 'Browser storage is unavailable. The draft is saved until you leave the Devices page.')
    }
  }

  function discardDraft() {
    try {
      window.localStorage.removeItem(draftKey)
    } catch {
      setDraftMessage('Could not remove the saved draft from this browser.')
      return
    }
    setSavedDraft(null)
    setDraftMessage('Saved draft removed.')
  }

  useEffect(() => {
    if (!opened) return
    let active = true
    let timer: number | undefined
    const load = async () => {
      try {
        const response = await fetch('/api/agent-downloads/availability', { credentials: 'same-origin' })
        if (!response.ok) throw new Error((await response.text()).slice(0, 200) || 'Could not load available agent bundles.')
        const value = await response.json() as Availability
        if (!active) return
        setError(''); setAvailability(value); setAvailabilityLoaded(true)
        setSettings((current) => current.selectedTarget || !value.targets.length ? current : { ...current, selectedTarget: value.targets[0] })
        if (value.releaseSync?.enabled && value.releaseSync.state !== 'ready') timer = window.setTimeout(() => void load(), 5000)
      } catch (cause) {
        if (active) { setError(cause instanceof Error ? cause.message : 'Could not load available agent bundles.'); timer = window.setTimeout(() => void load(), 10000) }
      }
    }
    void load()
    return () => { active = false; window.clearTimeout(timer) }
  }, [opened])

  useEffect(() => {
    if (!opened || !session || status === 'enrolled' || status === 'canceled' || status === 'expired') return
    let active = true
    const poll = async () => {
      try {
        const response = await fetch(`/api/agent-downloads/${encodeURIComponent(session)}`, { credentials: 'same-origin' })
        if (response.ok && active) setStatus((await response.json() as { status: string }).status)
      } catch { /* The next poll retries. */ }
    }
    void poll()
    const timer = window.setInterval(() => { void poll() }, 3000)
    return () => { active = false; window.clearInterval(timer) }
  }, [opened, session, status])

  async function createBundle() {
    if (bundleBlocked || busy) return
    setBusy(true); setError('')
    try {
      const dockerChoice = dockerEnrollment(dockerEnabled, dockerCeiling, target, dockerHost, composeRoot, stackOwner, mountFilesAvailable ? dockerFiles ?? 'disabled' : 'disabled')
      const response = await fetch('/api/agent-downloads', { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ shell: shellAccess === 'preserve' ? undefined : shellAccess === 'enabled', deviceId: device?.id, target, serverUrl, name, backup: backupFeature && !device ? { ...backup, sourcePaths: backup.sourcePaths.map((p) => p.trim()).filter(Boolean) } : undefined, docker: dockerChoice.docker, features: [...(backupFeature ? ['restic.backup'] : []), ...dockerChoice.features] }) })
      if (!response.ok) throw new Error((await response.text()).slice(0, 300) || 'Could not prepare the bundle.')
      const sessionId = response.headers.get('X-Vigara-Session-ID') ?? response.headers.get('X-Vigira-Session-ID') ?? ''
      const blob = await response.blob()
      const href = URL.createObjectURL(blob)
      const link = document.createElement('a'); link.href = href; link.download = `vigara-agent-${target}.zip`; link.click()
      window.setTimeout(() => URL.revokeObjectURL(href), 60_000)
      setSession(sessionId); setStatus('waiting')
    } catch (cause) { setError(cause instanceof Error ? cause.message : 'Could not prepare the bundle.') }
    finally { setBusy(false) }
  }

  async function cancel() {
    if (!session) { onClose(); return }
    const response = await fetch(`/api/agent-downloads/${encodeURIComponent(session)}/cancel`, { method: 'POST', credentials: 'same-origin' })
    if (response.ok) setStatus('canceled')
    else setError('This enrollment has already finished or expired.')
  }

  function close() {
    if (busy) return
    if (!session || ['enrolled', 'canceled', 'expired'].includes(status)) {
      setSession('')
      setStatus('')
      setError('')
      setStep(0)
      setSettings(savedDraft ?? { ...newSettings(device), selectedTarget: availability.targets[0] ?? null })
      setDraftMessage('')
    }
    onClose()
  }

  const deviceFields = <Stack>
      {device && <Alert color="blue" title="Reinstall on this device">This creates a fresh one-use installer for {device.name} and keeps its device record and history. Running it replaces the previous agent credential.</Alert>}
      {availabilityLoaded && availability.serverUrls.length === 0 && <Alert color="yellow" title="No server URL configured">Set <code>VIGARA_PUBLIC_URL</code> to the HTTPS address agents can reach. On a trusted private network or Tailscale, you can instead set <code>VIGARA_ALLOW_INSECURE_AGENT_HTTP=true</code> and use an <code>http://</code> address on a private (LAN or Tailscale) IP or name. Add more addresses with <code>VIGARA_PUBLIC_URLS</code>.</Alert>}
      {availability.serverUrls.length === 1 && <Text size="sm">Agents will connect to <b>{availability.serverUrls[0].url}</b>.</Text>}
      {availability.serverUrls.length > 1 && <Select label="Server address the agent will connect to" description="Pick an address the device can reach, such as the LAN or Tailscale address." value={serverUrl} onChange={(value) => update({ serverUrl: value })} allowDeselect={false} data={availability.serverUrls.map((option) => ({ value: option.url, label: option.secure ? option.url : `${option.url} (unencrypted HTTP)` }))} />}
      {selectedOption && !selectedOption.secure && <Alert color="yellow" title="This connection is not encrypted">The agent will use plain HTTP, so its credential, telemetry, and inventory can be read or altered by anyone who can see traffic on the network between the device and this server. Use this only on a trusted private network or over a VPN such as Tailscale, never across the internet. Prefer an HTTPS address when you have one.</Alert>}
      <Select disabled={!!device} label="Operating system and architecture" value={target} onChange={(value) => update({ selectedTarget: value })} data={platforms.map((item) => ({ ...item, disabled: !availability.targets.includes(item.value) }))} placeholder="Choose a supported target" />
      {availabilityLoaded && availability.targets.length === 0 && <Alert color={availability.releaseSync?.state === 'error' ? 'yellow' : 'blue'} title="Agent bundles">
        {availability.releaseSync?.enabled ? availability.releaseSync.state === 'error'
          ? `${availability.releaseSync.error} Check Admin → Scheduled tasks for the next retry or run the scan manually.`
          : availability.releaseSync.state === 'pending'
            ? 'The bundle cache is empty. Check the Scan agent bundles task in Admin → Scheduled tasks, or run it now.'
            : 'The server is downloading and verifying compatible agent releases from GitHub. This list will refresh when they are ready.'
          : 'Agent bundles are unavailable. Enable automatic release downloads or provision verified release artifacts on the server.'}
      </Alert>}
      <TextInput readOnly={!!device} description={device ? 'Existing device name' : 'Use a unique name. To reinstall an existing device, open its Device info tab.'} label="Device name" value={name} onChange={(event) => update({ name: event.currentTarget.value })} maxLength={120} required />
  </Stack>

  const backupFields = <Stack>
    <Checkbox disabled={!backupAvailable && !backupFeature} checked={backupFeature} onChange={(event) => update({ backupFeature: event.currentTarget.checked })} label="Let Vigara manage backups on this device" description="Installs restic so administrators can choose folders, a repository, and a backup schedule. The backup-enabled service runs as root on Linux." />
    {availabilityLoaded && !backupAvailable && <Text size="sm" c="dimmed">{availability.managedBackupsAvailable ? 'A backup-enabled bundle is unavailable for this platform.' : 'Managed backups require a backup master key on the server.'}</Text>}
    {backupFeature && <BackupFields value={backup} onChange={(value) => update({ backup: value })} pathDraft={{ value: backupPathDraft, onChange: (value) => update({ backupPathDraft: value }) }} />}
  </Stack>

  const shellOptions = [...(device ? [{ value: 'preserve', label: 'Keep existing host terminal settings' }] : []), { value: 'disabled', label: 'No host terminal' }, { value: 'enabled', label: 'Allow a terminal on the host' }]
  const fileOptions = [...(device ? [{ value: 'preserve', label: 'Keep existing mounted file access' }] : []), { value: 'disabled', label: 'No mounted file access' }, { value: 'read', label: 'Browse Docker volumes and bind mounts' }, { value: 'write', label: 'Browse and edit Docker volumes and bind mounts' }]
  const effectiveDockerFiles = mountFilesAvailable ? dockerFiles : 'disabled'
  const accessFields = <Stack>
    {device && <>
      <Checkbox label="Enable backup permission" disabled={!backupAvailable && !backupFeature} checked={backupFeature} onChange={(event) => update({ backupFeature: event.currentTarget.checked })}
        description="Installs restic and lets Vigara manage backups. On Linux the service runs as root. Leave unchecked to keep the current permission." />
      {availabilityLoaded && !backupAvailable && <Text size="sm" c="dimmed">{availability.managedBackupsAvailable ? 'A backup-enabled bundle is unavailable for this platform.' : 'Managed backups require a backup master key on the server.'}</Text>}
    </>}
    <Select label="Host terminal access" value={shellAccess} onChange={(value) => update({ shellAccess: value })} allowDeselect={false} description="Opens a Linux shell or Windows PowerShell directly on the device as the agent service account. Container terminals are configured separately." data={shellOptions} />
    <Checkbox label={device ? 'Change Docker access on reinstall' : 'Connect Vigara to Docker on this device'} checked={dockerEnabled} onChange={(event) => update({ dockerEnabled: event.currentTarget.checked })} description={device ? 'Leave unchecked to keep the device’s existing Docker settings.' : 'Choose whether Vigara can monitor Docker, manage resources, open container terminals, or deploy stacks.'} />
    {dockerEnabled && <>
      <Radio.Group name="docker-access-level" label="Docker access level" description="Each level includes the permissions above it." value={dockerCeiling} onChange={(value) => update({ dockerCeiling: value })}>
        <Stack gap="sm" mt="xs">
          {dockerLevels.map(({ value, label, description }) => <Radio key={value} value={value} label={label} description={description} disabled={value === 'deploy' && !target?.startsWith('linux-')} />)}
        </Stack>
      </Radio.Group>
      <TextInput label="Docker endpoint on this device" value={dockerHost} placeholder={effectiveDockerHost} onChange={(event) => update({ dockerHost: event.currentTarget.value })} description={target?.startsWith('linux-') ? 'Uses the local Docker socket by default. You can also enter a loopback HTTP IP and port.' : 'Enter an existing Docker HTTP endpoint listening on a loopback IP and port.'} />
      {dockerCeiling === 'deploy' && <>
        <TextInput label="Managed Compose directory on this device" value={composeRoot} placeholder={device ? 'Keep the configured directory' : '/var/lib/vigara-agent/compose-stacks'} onChange={(event) => update({ composeRoot: event.currentTarget.value })} description="The agent writes stack configuration in this directory." />
        <TextInput label="Stack folder and configuration owner" value={stackOwner} placeholder="e.g. deranjer or 1000:1000" onChange={(event) => update({ stackOwner: event.currentTarget.value })} description="An existing Linux user, optionally followed by :group. A blank value keeps the host setting or defaults to root for a new installation." />
      </>}
      <Select disabled={!mountFilesAvailable} label="Files in Docker volumes and bind mounts" value={effectiveDockerFiles} onChange={(value) => update({ dockerFiles: value })} allowDeselect={false}
        description={mountFilesAvailable ? 'Controls whether administrators can open these files in Vigara.' : 'Available on Linux with the local Docker socket and container terminals or Compose deployment.'} data={fileOptions} />
      {mountFilesAvailable && (dockerFiles === 'read' || dockerFiles === 'write') && <Alert color="yellow" title="Mounted file permissions">The agent runs as root to access these files. {dockerFiles === 'write' && 'Editing can change host files even when a container mounts them read-only. Vigara makes a backup before each save.'}</Alert>}
      <Alert color="yellow" title="Docker access on the host">A Docker socket or unrestricted Docker API can give the agent control of the host at any Vigara access level. On Linux, Compose deployment runs the agent as root with write access to the Compose directory.</Alert>
    </>}
  </Stack>

  const reviewRows = [
    ['Device', name.trim() || 'Choose a name'],
    ['Platform', platforms.find((item) => item.value === target)?.label ?? target ?? 'Choose a platform'],
    ['Server', serverUrl ?? 'Choose a server address'],
    ['Host terminal', shellOptions.find((item) => item.value === shellAccess)?.label],
    ['Docker', dockerEnabled ? dockerLevels.find((item) => item.value === dockerCeiling)?.label : device ? 'Keep existing Docker settings' : 'Off'],
    ...(dockerEnabled ? [['Docker endpoint', dockerHost.trim() || effectiveDockerHost], ['Mounted files', fileOptions.find((item) => item.value === effectiveDockerFiles)?.label]] : []),
    ...(device ? [['Backup permission', backupFeature ? 'Enable on reinstall' : 'Keep existing permission']] : [['Managed backups', backupFeature ? backup.enabled ? 'Enabled and scheduled' : 'Enabled, schedule paused' : 'Off']]),
    ...(backupFeature && !device ? [
      ['Backup folders', backup.sourcePaths.join(', ') || 'Add a folder'],
      ['Device repository', backup.repository || 'Enter a repository path'],
      ...(backup.serverRepository ? [['Server repository', backup.serverRepository]] : []),
      ['Repository setup', backup.initialize ? 'Create an encrypted repository' : 'Use an existing repository'],
      ['Backup schedule', `${backup.schedule.weekdays.join(', ')} · ${backup.schedule.time} ${backup.schedule.timezone}`],
    ] : []),
    ...(dockerEnabled && dockerCeiling === 'deploy' ? [
      ['Compose directory', composeRoot.trim() || (device ? 'Keep configured directory' : '/var/lib/vigara-agent/compose-stacks')],
      ['Stack owner', stackOwner.trim() || (device ? 'Keep configured owner' : 'root')],
    ] : []),
  ]
  const blockerList = <ul style={{ margin: 0, paddingInlineStart: '1rem' }}>{bundleBlockers.map((reason) => <li key={reason}>{reason}</li>)}</ul>
  const review = <Stack>
    <Table variant="vertical" layout="fixed" withTableBorder>
      <Table.Tbody>{reviewRows.map(([label, value]) => <Table.Tr key={label}><Table.Th scope="row" w="32%">{label}</Table.Th><Table.Td style={{ overflowWrap: 'anywhere' }}>{value}</Table.Td></Table.Tr>)}</Table.Tbody>
    </Table>
    {bundleBlocked && <Alert color="yellow" title="Before you download">{blockerList}</Alert>}
    <Text size="sm" c="dimmed">Downloading creates a one-use enrollment that expires after 30 minutes. Your settings take effect when you run the installer on the device.</Text>
  </Stack>

  const content = { device: deviceFields, backups: backupFields, access: accessFields, review }
  return <Modal opened={opened} onClose={close} title={device ? `Reinstall agent · ${device.name}` : 'Add device'} size="xl" closeOnClickOutside={false} withCloseButton={!busy}>
    <Stack>
      {error && <Alert color="red" title="Could not prepare device">{error}</Alert>}
      {!session && <>
        <Stepper active={step} onStepClick={busy ? undefined : setStep} size="sm" iconSize={30} styles={{ steps: { flexWrap: 'wrap', rowGap: 8 } }}>
          {steps.map((key, index) => <Stepper.Step key={key} label={stepLabels[key]} aria-current={index === step ? 'step' : undefined}>
            <Stack gap="sm">
              <Title order={3}>{stepLabels[key]}</Title>
              {content[key]}
            </Stack>
          </Stepper.Step>)}
        </Stepper>
        <Text size="sm" c="dimmed">Save a draft to resume from this browser without starting enrollment.{backupFeature && !backup.initialize && ' The repository password stays in this Devices page and must be re-entered after leaving or reloading it.'}</Text>
        {(draftMessage || savedDraft) && <Text size="sm" role="status">{draftMessage || 'A saved draft is available in this browser.'}</Text>}
      </>}
      {status && <Alert color={status === 'enrolled' ? 'green' : status === 'waiting' ? 'blue' : 'gray'} title={`Enrollment ${status}`}>{status === 'waiting' ? <>Extract the bundle on the device and run <code>{target?.startsWith('linux-') ? 'sh install.sh' : 'install.cmd'}</code> as an administrator. This one-use enrollment expires after 30 minutes.</> : status === 'enrolled' ? 'Enrollment was accepted. Installation is complete only when the installer confirms the service is running and the device reports a successful check-in.' : status === 'canceled' ? 'The enrollment was canceled.' : 'The enrollment expired.'}</Alert>}
      {session ? <Group justify="space-between">
        {status === 'waiting' && <Button variant="default" onClick={() => void cancel()}>Cancel enrollment</Button>}
        <Button variant="default" onClick={close}>Close</Button>
      </Group> : <Group justify="space-between" gap="sm">
        <Group gap="xs">
          <Button variant="default" disabled={busy} onClick={saveDraft}>Save draft</Button>
          {savedDraft && <Button variant="subtle" disabled={busy} onClick={discardDraft}>Remove saved draft</Button>}
        </Group>
        <Group gap="xs">
          {step > 0 && <Button variant="default" disabled={busy} onClick={() => setStep(step - 1)}>Back</Button>}
          {isReview ? <Tooltip disabled={!bundleBlocked || busy} position="top-end" multiline maw="min(22rem, calc(100vw - 2rem))"
            events={{ hover: true, focus: true, touch: false }} label={bundleBlockers.length === 1 ? bundleBlockers[0] : blockerList}>
            <Button loading={busy} data-disabled={bundleBlocked || undefined} aria-disabled={bundleBlocked || undefined} onClick={() => void createBundle()}>{device ? 'Download reinstall bundle' : 'Download bundle'}</Button>
          </Tooltip> : <Button onClick={() => setStep(step + 1)}>Next</Button>}
        </Group>
      </Group>}
    </Stack>
  </Modal>
}
