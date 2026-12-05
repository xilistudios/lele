import { describe, expect, test } from 'bun:test'
import { keepsSettingsDraft } from './settingsRouteScope'

describe('keepsSettingsDraft', () => {
  test('the settings index keeps the draft', () => {
    expect(keepsSettingsDraft('/settings')).toBe(true)
  })

  test('switching settings tabs keeps the draft', () => {
    expect(keepsSettingsDraft('/settings/general')).toBe(true)
    expect(keepsSettingsDraft('/settings/advanced')).toBe(true)
  })

  test('an agent detail page is a child of the settings draft', () => {
    expect(keepsSettingsDraft('/settings/agents/coder/tools')).toBe(true)
  })

  test('the agent files editor is a sibling route and drops the draft', () => {
    expect(keepsSettingsDraft('/settings/agent/coder/AGENTS.md')).toBe(false)
    expect(keepsSettingsDraft('/settings/agent/coder')).toBe(false)
  })

  test('every page outside the settings subtree drops the draft', () => {
    expect(keepsSettingsDraft('/chat')).toBe(false)
    expect(keepsSettingsDraft('/')).toBe(false)
    expect(keepsSettingsDraft('/settingsx')).toBe(false)
  })
})
