import { parse } from 'yaml'
import { stackFileChanges, type StackFiles } from './stack-diff-utils'
import type { StatusTone } from './status'

export type Revision = { commit: string; message: string; at: string }
export type Deployment = { id: string; commit: string; digest: string; status: string; stage: string; message: string; createdAt: string; finishedAt?: string }
export type ActivityItem = { kind: 'revision'; at: string; revision: Revision } | { kind: 'deployment'; at: string; deployment: Deployment }
export type FileVersion = 'deployed' | 'saved' | 'draft'

export function stackFileView(version: FileVersion, versions: Record<FileVersion, StackFiles>, path: string | null, changes: ReadonlyMap<string, string>) {
  const files = versions[version]
  if (version === 'draft' && path !== null && changes.get(path) === 'Removed') {
    const source: FileVersion = Object.hasOwn(versions.deployed, path) ? 'deployed' : 'saved'
    return { files, path, content: versions[source][path], source, removed: true }
  }
  const selected = path !== null && Object.hasOwn(files, path) ? path
    : Object.hasOwn(files, 'compose.yaml') ? 'compose.yaml' : Object.keys(files).sort()[0] ?? null
  return { files, path: selected, content: selected === null ? undefined : files[selected], source: version, removed: false }
}

/** Paths that differ between the saved revision and the editor, for the file list's dots. */
export function changedPaths(saved: StackFiles, draft: StackFiles): Map<string, 'Added' | 'Removed' | 'Changed'> {
  const changes = new Map<string, 'Added' | 'Removed' | 'Changed'>()
  for (const entry of stackFileChanges(saved, draft)) if (entry.status !== 'Unchanged') changes.set(entry.path, entry.status)
  return changes
}

/** "compose.yaml changed", "compose.yaml added", or "3 files changed" for the draft bar. */
export function draftSummary(changes: Map<string, string>): string {
  if (!changes.size) return 'No changes'
  if (changes.size === 1) {
    const [[path, status]] = [...changes]
    return `${path} ${status.toLowerCase()}`
  }
  return `${changes.size} files changed`
}

/** Saved revisions and deployments as one timeline, newest first. */
export function activityItems(history: Revision[], jobs: Deployment[]): ActivityItem[] {
  const items: ActivityItem[] = [
    ...history.map((revision): ActivityItem => ({ kind: 'revision', at: revision.at, revision })),
    ...jobs.map((deployment): ActivityItem => ({ kind: 'deployment', at: deployment.createdAt, deployment })),
  ]
  return items.sort((a, b) => new Date(b.at).getTime() - new Date(a.at).getTime())
}

const deploymentWords: Record<string, string> = { succeeded: 'Deployed', failed: 'Deploy failed', queued: 'Deploy queued', running: 'Deploying', unknown: 'Deploy result unknown' }
export function deploymentTone(status: string): StatusTone {
  return status === 'succeeded' ? 'ok' : status === 'failed' ? 'crit' : status === 'unknown' ? 'warn' : 'info'
}
export function deploymentTitle(job: Deployment): string {
  return `${deploymentWords[job.status] ?? job.status} ${job.commit.slice(0, 7)}`
}

/** The tag part of an image reference, for the narrow services rail: "postgres:17-alpine" → "17-alpine". */
export function imageTag(image: string): string {
  const withoutDigest = image.split('@')[0]
  const slash = withoutDigest.lastIndexOf('/')
  const colon = withoutDigest.lastIndexOf(':')
  return colon > slash ? withoutDigest.slice(colon + 1) : 'latest'
}

export type RequiredHostPath = { service: string; source: string; target: string }

export function deploymentDiagnosticCommands(job: Pick<Deployment, 'createdAt' | 'finishedAt'>, hostPaths: RequiredHostPath[], projectName: string) {
  const quote = (value: string) => `'${value.replaceAll("'", "'\"'\"'")}'`
  const sources = [...new Set(hostPaths.map(({ source }) => source))]
  const project = quote(`label=com.docker.compose.project=${projectName}`)
  return [
    ...(sources.length ? [`ls -ld -- ${sources.map(quote).join(' ')}`] : []),
    `docker ps -a --filter ${project}`,
    `docker events --since ${quote(job.createdAt)} --until ${quote(job.finishedAt || '0s')} --filter type=container --filter ${project}`,
  ]
}

/**
 * Bind mounts that Compose will not create (`create_host_path: false`). When one of these paths is missing on the
 * device, the service cannot start, so a failed deploy lists them as the first thing to check.
 */
export function requiredHostPaths(files: StackFiles): RequiredHostPath[] {
  const found: RequiredHostPath[] = []
  for (const [path, content] of Object.entries(files)) {
    if (!/\.ya?ml$/i.test(path) || path === 'vigara-stack.yaml' || !/^\s*services\s*:/m.test(content)) continue
    let document: unknown
    try { document = parse(content) } catch { continue }
    const services = (document as { services?: Record<string, { volumes?: unknown }> } | null)?.services
    if (!services || typeof services !== 'object') continue
    for (const [service, definition] of Object.entries(services)) {
      if (!Array.isArray(definition?.volumes)) continue
      for (const volume of definition.volumes as unknown[]) {
        const mount = volume as { type?: string; source?: unknown; target?: unknown; bind?: { create_host_path?: unknown } }
        if (mount && typeof mount === 'object' && mount.type === 'bind' && typeof mount.source === 'string' && mount.bind?.create_host_path === false) {
          found.push({ service, source: mount.source, target: typeof mount.target === 'string' ? mount.target : '' })
        }
      }
    }
  }
  return found.sort((a, b) => a.source.localeCompare(b.source) || a.service.localeCompare(b.service))
}

export type ReviewStep = 'changes' | 'plan' | 'deploy'
/** Where the review sheet opens: at the changes when there is something to commit, otherwise at the plan. */
export function firstReviewStep(dirty: boolean): ReviewStep {
  return dirty ? 'changes' : 'plan'
}
