export const sections = ['overview', 'alerts', 'devices', 'containers', 'images', 'networks', 'volumes', 'stacks', 'updates', 'backups', 'settings'] as const
export type Section = (typeof sections)[number]

// Pages that moved in the redesign. Their old links still parse and land on the new place.
const legacySections = ['monitoring', 'account', 'admin'] as const

/**
 * A page in the app. `id` is the first selection (a device, or a container's host),
 * `sub` a second one (a container on that host), and `tab` a view within it.
 */
export type Route = { section: Section; id: string | null; sub: string | null; tab: string | null }

// Identifiers in the address bar are UUIDs, container names or short slugs; anything else is
// dropped so a crafted link cannot smuggle markup or path tricks into the page.
const idPattern = /^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$/
const tabPattern = /^[a-z]{1,16}$/

export const defaultRoute: Route = { section: 'overview', id: null, sub: null, tab: null }

export function route(section: Section, id: string | null = null, sub: string | null = null, tab: string | null = null): Route {
  return { section, id, sub, tab }
}

/** Settings sections, addressed as #/settings/<section>. */
export const settingsTabs = ['account', 'notifications', 'users', 'git', 'profiles', 'registries', 'ai', 'agents', 'tasks'] as const
// Settings sections that were renamed when Settings got its own menu.
const legacySettings: Record<string, SettingsTab> = { server: 'tasks', about: 'agents' }
export type SettingsTab = (typeof settingsTabs)[number]

/** Docker resource pages shown as tabs of Containers. */
export const containerTabs = ['containers', 'images', 'networks', 'volumes'] as const satisfies readonly Section[]

function decodeSegment(raw: string | undefined, pattern: RegExp): string | null {
  if (!raw) return null
  try {
    const decoded = decodeURIComponent(raw)
    return pattern.test(decoded) ? decoded : null
  } catch { return null }
}

/** Reads a location hash such as "#/containers/host/web/logs" into a route, falling back to the default. */
export function parseRoute(hash: string): Route {
  const [rawSection, rawId, rawSub, rawTab] = hash.replace(/^#\/?/, '').split('/')
  const id = decodeSegment(rawId, idPattern)
  const legacy = legacySections.find((candidate) => candidate === rawSection)
  if (legacy === 'monitoring') return id ? route('devices', id) : route('overview')
  if (legacy === 'account') return route('settings', 'account')
  if (legacy === 'admin') return route('settings', 'tasks')
  const section = sections.find((candidate) => candidate === rawSection)
  if (!section) return defaultRoute
  if (section === 'settings' && id && Object.hasOwn(legacySettings, id)) return route('settings', legacySettings[id])
  // Later segments only mean something when the earlier ones are valid.
  const sub = id ? decodeSegment(rawSub, idPattern) : null
  const tab = sub ? decodeSegment(rawTab, tabPattern) : null
  return { section, id, sub, tab }
}

/** True when the hash is an old address that parseRoute rewrote, so the address bar should be updated. */
export function isLegacyHash(hash: string): boolean {
  const [first, second] = hash.replace(/^#\/?/, '').split('/')
  return legacySections.some((candidate) => candidate === first) || (first === 'settings' && !!second && Object.hasOwn(legacySettings, second))
}

/** The location hash for a route; the inverse of parseRoute for valid routes. */
export function formatRoute(value: Route): string {
  const parts: string[] = [value.section]
  if (value.id && idPattern.test(value.id)) {
    parts.push(encodeURIComponent(value.id))
    if (value.sub && idPattern.test(value.sub)) {
      parts.push(encodeURIComponent(value.sub))
      if (value.tab && tabPattern.test(value.tab)) parts.push(value.tab)
    }
  }
  return `#/${parts.join('/')}`
}

export function sameRoute(a: Route, b: Route): boolean {
  return a.section === b.section && a.id === b.id && a.sub === b.sub && a.tab === b.tab
}

/** The navigation item a section belongs to (Images, Networks and Volumes live under Containers). */
export function navSection(section: Section): Section {
  return (containerTabs as readonly Section[]).includes(section) ? 'containers' : section
}
