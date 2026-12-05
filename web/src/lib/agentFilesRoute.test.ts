import { describe, expect, test } from 'bun:test'
import { isAgentFilesRoute } from './agentFilesRoute'

describe('isAgentFilesRoute', () => {
  test('accepts the file editor of the same agent', () => {
    expect(isAgentFilesRoute('/settings/agent/coder/AGENTS.md', 'coder')).toBe(true)
    expect(isAgentFilesRoute('/settings/agent/coder', 'coder')).toBe(true)
  })

  test('accepts percent-encoded agent ids', () => {
    expect(isAgentFilesRoute('/settings/agent/agent%20one/SOUL.md', 'agent one')).toBe(true)
  })

  test('rejects the file editor of another agent', () => {
    expect(isAgentFilesRoute('/settings/agent/planner/AGENTS.md', 'coder')).toBe(false)
  })

  test('rejects other pages', () => {
    expect(isAgentFilesRoute('/chat', 'coder')).toBe(false)
    expect(isAgentFilesRoute('/settings/agents', 'coder')).toBe(false)
    expect(isAgentFilesRoute('/settings/agents/coder/general', 'coder')).toBe(false)
    expect(isAgentFilesRoute('/settings/agent', 'coder')).toBe(false)
  })

  test('rejects everything when the agent is unknown', () => {
    expect(isAgentFilesRoute('/settings/agent/coder/AGENTS.md', undefined)).toBe(false)
  })
})
