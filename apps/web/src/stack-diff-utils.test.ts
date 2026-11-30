import { describe, expect, it } from 'vitest'
import { stackFileChanges } from './stack-diff-utils'

describe('stack draft comparison', () => {
  it('includes every file on either side, including removed and empty files', () => {
    const entries = stackFileChanges(
      { 'compose.yaml': 'old', 'config/app.txt': 'removed', 'vigara-stack.yaml': 'same', 'empty.txt': '' },
      { 'compose.yaml': 'new', 'new.txt': '', 'vigara-stack.yaml': 'same' },
    )
    expect(entries.map(({ path, status }) => [path, status])).toEqual([
      ['compose.yaml', 'Changed'], ['config/app.txt', 'Removed'], ['empty.txt', 'Removed'], ['new.txt', 'Added'], ['vigara-stack.yaml', 'Unchanged'],
    ])
    expect(entries[0]).toMatchObject({ original: 'old', value: 'new' })
    expect(entries[1]).toMatchObject({ original: 'removed', value: '' })
  })
  it('preserves whitespace-only changes and missing trailing newlines', () => {
    expect(stackFileChanges({ 'config': '  value\n' }, { 'config': 'value' })[0]).toMatchObject({ status: 'Changed', original: '  value\n', value: 'value' })
  })
  it.each(['.age', '.sops'])('reports %s file changes without exposing their contents', (extension) => {
    const path = `secrets/runtime.env${extension}`
    const saved = { [path]: 'old-ciphertext' }
    const draft = { [path]: 'new-ciphertext' }
    const hidden = { path, encrypted: true, original: '', value: '' }
    expect(stackFileChanges(saved, draft)).toEqual([{ ...hidden, status: 'Changed' }])
    expect(stackFileChanges({}, draft)).toEqual([{ ...hidden, status: 'Added' }])
    expect(stackFileChanges(saved, {})).toEqual([{ ...hidden, status: 'Removed' }])
    expect(stackFileChanges(saved, saved)).toEqual([{ ...hidden, status: 'Unchanged' }])
  })
})
