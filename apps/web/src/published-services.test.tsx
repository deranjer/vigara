import { MantineProvider } from '@mantine/core'
import { renderToStaticMarkup } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { matchCandidate, PublishedServices } from './published-services'
import { formatRoute, parseRoute, route } from './route'

describe('published services', () => {
  const candidate = { name: 'Plex', url: 'https://plex.example.com', composeService: 'web', categories: ['Media'], errors: [] }
  const entry = { ...candidate, id: 'abc', stackId: 'plex', published: true, orphaned: false, source: 'homepage:web', updatedAt: '' }

  it('matches changed labels to the original service even after manual edits', () => {
    const changed = { ...candidate, url: 'https://new.example.com' }
    expect(matchCandidate([entry], 'plex', changed)).toEqual({ match: entry, changed: true })
    expect(matchCandidate([entry], 'plex', candidate)).toEqual({ match: entry, changed: false })
    expect(matchCandidate([{ ...entry, published: false }], 'plex', candidate).match?.published).toBe(false)
    expect(matchCandidate([{ ...entry, orphaned: true }], 'plex', candidate).match).toBeUndefined()
    expect(matchCandidate([entry], 'another-stack', candidate).match).toBeUndefined()
    expect(matchCandidate([{ ...entry, source: 'manual' }], 'plex', changed).match).toBeUndefined()
    expect(matchCandidate([{ ...entry, source: 'manual' }], 'plex', candidate).match?.id).toBe('abc')
  })

  it('uses the normal stack detail route and provides no action', () => {
    const path = '#/stacks/plex'
    expect(path).toBe(formatRoute(route('stacks', 'plex')))
    expect(parseRoute(path)).toEqual(route('stacks', 'plex'))
    expect(parseRoute('#/stacks/plex%2Dhome')).toEqual(route('stacks', 'plex-home'))
    expect(parseRoute('#/stacks/plex%2Fpull')).toEqual(route('stacks'))
  })

  it('offers explicit review and separates installation-wide credentials', () => {
    const panel = (id?: string) => renderToStaticMarkup(<MantineProvider><PublishedServices stackId={id} /></MantineProvider>)
    const html = panel('plex')
    expect(html).toContain('Import from Homepage labels')
    expect(html).toContain('Add service')
    expect(html).not.toContain('Issue token')
    expect(panel()).toContain('Issue token')
  })
})
