import { describe, expect, it } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import { MantineProvider } from '@mantine/core'
import { ReleaseContext } from './release-check'
import { Settings } from './settings'
import { ScheduledTasks } from './scheduled-tasks'
import { parseRoute, route } from './route'

const render = (role: string, id: string, updateAvailable = false) => renderToStaticMarkup(<MantineProvider><ReleaseContext.Provider value={{ version: "v1", text: "", latest: "v2", checking: false, updateAvailable }}><Settings user={{ id: 'u1', username: 'sam', displayName: 'Sam', role }} route={route('settings', id)} onNavigate={() => undefined} onUserChanged={() => undefined} onSessionExpired={() => undefined} /></ReleaseContext.Provider></MantineProvider>)

describe('settings', () => {
  it('marks Agents & updates for admins when a server update is available', () => {
    const html = render('admin', 'account', true)
    expect(html).toContain('Agents &amp; updates<span class="vg-nav-dot"')
    expect(html).toContain('Update available: v2')
    expect(render('admin', 'account')).not.toContain('vg-nav-dot')
    expect(render('operator', 'account', true)).not.toContain('vg-nav-dot')
  })
  it('hides server sections from people who cannot change them', () => {
    const html = render('operator', 'tasks')
    expect(html).toContain('Account')
    expect(html).toContain('AI connections')
    for (const hidden of ['Users &amp; access', 'Git repository', 'Scheduled tasks', 'Agents &amp; updates', 'Container registries']) expect(html).not.toContain(hidden)
    // A section the role cannot see falls back to Account.
    expect(html).toContain('Change password')
    expect(html).toContain("Remembered devices")
  })
  it('lists every section for admins under You and Server', () => {
    const html = render('admin', 'account')
    for (const label of ['You', 'Server', 'Users &amp; access', 'Git repository', 'Stack profiles', 'AI connections', 'Agents &amp; updates', 'Scheduled tasks', 'Container registries']) expect(html).toContain(label)
  })
  it('shows write-only registry controls only to admins', () => {
    const html = render('admin', 'registries')
    expect(html).toContain('Registry password or token')
    expect(html).toContain('Test stored credential')
    expect(render('operator', 'registries')).not.toContain('Registry password or token')
  })
  it('shows scheduled task columns and keeps old admin links working', () => {
    const html = renderToStaticMarkup(<MantineProvider><ScheduledTasks /></MantineProvider>)
    expect(html).toContain('server starts')
    expect(parseRoute('#/admin')).toMatchObject({ section: 'settings', id: 'tasks' })
  })
})
