import { describe, expect, it } from 'vitest'
import { activityItems, changedPaths, deploymentDiagnosticCommands, deploymentTitle, deploymentTone, draftSummary, firstReviewStep, imageTag, requiredHostPaths, stackFileView } from './stack-workspace-utils'

describe('deployment diagnostics', () => {
  const createdAt = '2026-12-01T15:35:43Z'
  const finishedAt = '2026-12-01T15:35:46Z'

  it('limits Docker commands to the project and events to the deployment window', () => {
    const bind = { service: 'app', source: "/mnt/user's data", target: '/data' }
    expect(deploymentDiagnosticCommands({ createdAt, finishedAt }, [bind, { ...bind, service: 'other' }], 'torrent')).toEqual([
      `ls -ld -- '/mnt/user'"'"'s data'`,
      `docker ps -a --filter 'label=com.docker.compose.project=torrent'`,
      `docker events --since '${createdAt}' --until '${finishedAt}' --filter type=container --filter 'label=com.docker.compose.project=torrent'`,
    ])
  })

  it('uses a finite event window with older jobs and skips the empty path check', () => {
    const commands = deploymentDiagnosticCommands({ createdAt }, [], 'torrent')
    expect(commands).toHaveLength(2)
    expect(commands[1]).toContain("--until '0s'")
  })
})

describe('stack file versions', () => {
  const deployed = { 'compose.yaml': 'nginx:1.25', 'legacy.conf': 'deployed contents' }
  const saved = { 'compose.yaml': 'nginx:1.26', 'legacy.conf': 'saved contents' }
  const draft = { 'compose.yaml': 'nginx:1.27' }
  const changes = changedPaths(saved, draft)

  it('keeps a removed file browseable and uses the deployed copy when available', () => {
    const versions = { deployed, saved, draft }
    expect(stackFileView('draft', versions, 'legacy.conf', changes)).toEqual({ files: draft, path: 'legacy.conf', content: 'deployed contents', source: 'deployed', removed: true })
    expect(stackFileView('deployed', versions, 'legacy.conf', changes)).toMatchObject({ files: deployed, content: 'deployed contents', removed: false })
  })

  it('uses the saved copy for a removed file when there is no deployment', () => {
    const versions = { deployed: {}, saved, draft }
    expect(stackFileView('draft', versions, 'legacy.conf', changes)).toMatchObject({ content: 'saved contents', source: 'saved', removed: true })
    expect(stackFileView('deployed', versions, 'legacy.conf', changes)).toMatchObject({ files: {}, path: null, content: undefined, source: 'deployed' })
  })
})

describe('required host paths', () => {
  const compose = `services:
  app:
    volumes:
      - type: bind
        source: /mnt/backups/restic
        target: /mnt/restic
        bind:
          create_host_path: false
      - type: bind
        source: /mnt/data/app
        target: /data
        bind:
          create_host_path: true
      - /mnt/short:/short
  db:
    volumes:
      - type: bind
        source: /mnt/db
        target: /db
`
  it('lists only bind mounts Compose will not create', () => {
    expect(requiredHostPaths({ 'compose.yaml': compose })).toEqual([{ service: 'app', source: '/mnt/backups/restic', target: '/mnt/restic' }])
  })
  it('ignores non-compose and invalid files', () => {
    expect(requiredHostPaths({ 'vigara-stack.yaml': 'services:\n', 'notes.txt': compose, 'bad.yaml': 'services: [\n' })).toEqual([])
  })
})

describe('stack workspace', () => {
  it('marks added, removed and changed files and summarises the draft', () => {
    const changes = changedPaths({ 'compose.yaml': 'a', 'old.env.sops': 'x', 'keep.yaml': 'k' }, { 'compose.yaml': 'b', 'new.toml': '', 'keep.yaml': 'k' })
    expect([...changes]).toEqual([['compose.yaml', 'Changed'], ['new.toml', 'Added'], ['old.env.sops', 'Removed']])
    expect(draftSummary(changes)).toBe('3 files changed')
    expect(draftSummary(new Map([['compose.yaml', 'Changed']]))).toBe('compose.yaml changed')
    expect(draftSummary(new Map())).toBe('No changes')
  })

  it('merges revisions and deployments newest first', () => {
    const items = activityItems(
      [{ commit: 'aaa', message: 'Save', at: '2026-11-10T10:00:00Z' }, { commit: 'bbb', message: 'Older', at: '2026-11-01T10:00:00Z' }],
      [{ id: 'j1', commit: 'aaa1234567', digest: 'd', status: 'failed', stage: 'pull', message: 'no such image', createdAt: '2026-11-11T09:00:00Z' }],
    )
    expect(items.map((item) => item.kind === 'revision' ? item.revision.commit : item.deployment.id)).toEqual(['j1', 'aaa', 'bbb'])
  })

  it('words and colours deployments', () => {
    const job = { id: 'j', commit: '835e1f9abc', digest: '', stage: '', message: '', createdAt: '' }
    expect(deploymentTitle({ ...job, status: 'succeeded' })).toBe('Deployed 835e1f9')
    expect(deploymentTitle({ ...job, status: 'failed' })).toBe('Deploy failed 835e1f9')
    expect(['succeeded', 'failed', 'unknown', 'running'].map(deploymentTone)).toEqual(['ok', 'crit', 'warn', 'info'])
  })

  it('shows only the tag of an image in the services rail', () => {
    expect(imageTag('postgres:17-alpine')).toBe('17-alpine')
    expect(imageTag('ghcr.io/deranjer/bookorbit')).toBe('latest')
    expect(imageTag('registry:5000/app:v2@sha256:abc')).toBe('v2')
    expect(imageTag('registry:5000/app')).toBe('latest')
  })

  it('opens the review at the changes only when there is something to commit', () => {
    expect(firstReviewStep(true)).toBe('changes')
    expect(firstReviewStep(false)).toBe('plan')
  })
})
