import { expect, it } from 'vitest'
import { backupSetupIssue } from './backup-config'

it('checks enrollment before showing policy fields for the selected device', () => {
  expect(backupSetupIssue({ available: true, backupAllowed: false })).toContain('backup permission')
  expect(backupSetupIssue({ available: false, backupAllowed: true })).toContain('master key')
  expect(backupSetupIssue({ available: true, backupAllowed: true })).toBeNull()
})
