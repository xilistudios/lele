import { describe, expect, test } from 'bun:test'
import { findConfigShapeError } from './configShape'

const VALID = {
  agents: {
    defaults: {
      workspace: '~/.lele',
      provider: 'test',
      model: 'test/model',
      model_fallbacks: ['test/other'],
    },
    list: [{ id: 'coder', skills: ['pdf'], tools: [] }, { id: 'planner' }],
  },
  bindings: [{ agent_id: 'coder', match: { channel: 'telegram' } }],
  groups: {
    enabled: false,
    list: [{ id: 'crew', participants: ['coder'], strategy: 'round_robin' }],
  },
  channels: {
    telegram: { enabled: false, token: { mode: 'env', env_name: 'TELEGRAM_TOKEN' } },
    web: { enabled: true },
  },
  providers: { openai: { api_key: { mode: 'keyring', secret_name: 'openai' } } },
  gateway: { host: '127.0.0.1', port: 18793 },
  tools: { web: { brave: { enabled: false } }, exec: {}, cron: {} },
  heartbeat: { enabled: false, interval: 30 },
  devices: { enabled: false, monitor_usb: false },
  logs: { enabled: false, max_days: 7, path: '', rotation: 'daily' },
}

const withSection = (patch: Record<string, unknown>) => ({ ...VALID, ...patch })

const withAgents = (agents: unknown) => withSection({ agents })

describe('findConfigShapeError — documents the settings tabs can render', () => {
  const validDocuments: Array<[string, unknown]> = [
    ['the full editable document', VALID],
    [
      'empty containers',
      withSection({ bindings: [], providers: {}, groups: { enabled: false, list: [] } }),
    ],
    ['an empty agent list', withAgents({ ...VALID.agents, list: [] })],
    ['absent optional sections', { ...VALID, bindings: undefined, groups: undefined }],
    ['a null optional section', { ...VALID, bindings: undefined, groups: null, session: null }],
    [
      'env-only and keyring secrets',
      withSection({
        channels: {
          telegram: { token: { mode: 'env', env_name: 'TG' } },
          discord: { token: { mode: 'keyring', secret_name: 'dc' } },
        },
        providers: { openai: { api_key: { mode: 'env', env_name: 'OPENAI_KEY' } } },
      }),
    ],
    [
      'primitive leaves of any type',
      withSection({
        gateway: { host: 42, port: '9000' },
        heartbeat: { enabled: 'yes', interval: null },
        agents: { ...VALID.agents, defaults: { ...VALID.agents.defaults, temperature: null } },
      }),
    ],
    ['unknown extra sections', withSection({ extra: { any: 'thing' }, another: [1, 2, 3] })],
    ['a session section', withSection({ session: { dm_scope: 'per-channel' } })],
    [
      'agent entries with and without their optional fields',
      withAgents({ ...VALID.agents, list: [{ id: 'a' }, { id: 'b', model: 'test/x', name: 'B' }] }),
    ],
    [
      'group profiles without the optional lists',
      withSection({
        groups: { enabled: true, list: [{ id: 'crew' }, { id: 'pair', stop_keywords: [] }] },
      }),
    ],
  ]

  for (const [label, document] of validDocuments) {
    test(`accepts ${label}`, () => {
      expect(findConfigShapeError(document)).toBeNull()
    })
  }
})

describe('findConfigShapeError — array elements the tabs iterate', () => {
  test('rejects a null binding instead of crashing on binding.agent_id', () => {
    expect(findConfigShapeError(withSection({ bindings: [null] }))).toEqual({
      path: 'bindings[0]',
      kind: 'object',
    })
  })

  test('rejects a binding without a match object', () => {
    expect(findConfigShapeError(withSection({ bindings: [{ agent_id: 'x' }] }))).toEqual({
      path: 'bindings[0].match',
      kind: 'object',
    })
  })

  test('rejects a binding whose agent_id is not a string', () => {
    expect(findConfigShapeError(withSection({ bindings: [{ agent_id: 5, match: {} }] }))).toEqual({
      path: 'bindings[0].agent_id',
      kind: 'string',
    })
  })

  test('rejects a null agent instead of crashing the settings provider', () => {
    expect(findConfigShapeError(withAgents({ ...VALID.agents, list: [null] }))).toEqual({
      path: 'agents.list[0]',
      kind: 'object',
    })
  })

  test('rejects an agent without an id', () => {
    expect(findConfigShapeError(withAgents({ ...VALID.agents, list: [{}] }))).toEqual({
      path: 'agents.list[0].id',
      kind: 'string',
    })
  })

  test('rejects an agent whose id is not a string', () => {
    expect(findConfigShapeError(withAgents({ ...VALID.agents, list: [{ id: 5 }] }))).toEqual({
      path: 'agents.list[0].id',
      kind: 'string',
    })
  })

  test('rejects an agent list that is not an array', () => {
    expect(findConfigShapeError(withAgents({ ...VALID.agents, list: 'coder' }))).toEqual({
      path: 'agents.list',
      kind: 'array',
    })
  })

  test('rejects a null group profile', () => {
    expect(findConfigShapeError(withSection({ groups: { list: [null] } }))).toEqual({
      path: 'groups.list[0]',
      kind: 'object',
    })
  })

  test('rejects a group profile without an id', () => {
    expect(findConfigShapeError(withSection({ groups: { list: [{ participants: [] }] } }))).toEqual(
      {
        path: 'groups.list[0].id',
        kind: 'string',
      },
    )
  })

  test('rejects group participants that are not a list of strings', () => {
    expect(
      findConfigShapeError(withSection({ groups: { list: [{ id: 'g', participants: 'x' }] } })),
    ).toEqual({ path: 'groups.list[0].participants', kind: 'array' })
    expect(
      findConfigShapeError(
        withSection({ groups: { list: [{ id: 'g', participants: [{ id: 'a' }] }] } }),
      ),
    ).toEqual({ path: 'groups.list[0].participants[0]', kind: 'string' })
  })

  test('rejects string lists the tabs map over', () => {
    expect(
      findConfigShapeError(
        withAgents({
          ...VALID.agents,
          defaults: { ...VALID.agents.defaults, model_fallbacks: 'x' },
        }),
      ),
    ).toEqual({ path: 'agents.defaults.model_fallbacks', kind: 'array' })
  })
})

describe('findConfigShapeError — sections the tabs dereference', () => {
  test('rejects a non-object root', () => {
    for (const candidate of ['agents', [], null, 42]) {
      expect(findConfigShapeError(candidate)).toEqual({ path: '', kind: 'object' })
    }
  })

  test('rejects a document without agents.defaults', () => {
    expect(findConfigShapeError(withAgents({}))).toEqual({
      path: 'agents.defaults',
      kind: 'object',
    })
  })

  test('rejects an agents section that is not an object', () => {
    expect(findConfigShapeError(withAgents('x'))).toEqual({ path: 'agents', kind: 'object' })
  })

  test('rejects a bindings section of the wrong kind on a plain config', () => {
    expect(findConfigShapeError(withSection({ bindings: 'x' }))).toEqual({
      path: 'bindings',
      kind: 'array',
    })
    expect(findConfigShapeError(withSection({ bindings: {} }))).toEqual({
      path: 'bindings',
      kind: 'array',
    })
  })

  test('rejects a groups.list of the wrong kind', () => {
    expect(findConfigShapeError(withSection({ groups: { list: 'x' } }))).toEqual({
      path: 'groups.list',
      kind: 'array',
    })
    expect(findConfigShapeError(withSection({ groups: 'x' }))).toEqual({
      path: 'groups',
      kind: 'object',
    })
  })

  test('rejects a provider entry that is not an object', () => {
    expect(findConfigShapeError(withSection({ providers: { openai: null } }))).toEqual({
      path: 'providers.openai',
      kind: 'object',
    })
  })

  test('rejects each section the settings tabs read without a guard', () => {
    expect(findConfigShapeError(withSection({ gateway: null }))).toEqual({
      path: 'gateway',
      kind: 'object',
    })
    expect(findConfigShapeError(withSection({ channels: 'x' }))).toEqual({
      path: 'channels',
      kind: 'object',
    })
    expect(findConfigShapeError(withSection({ channels: { telegram: 'x' } }))).toEqual({
      path: 'channels.telegram',
      kind: 'object',
    })
    expect(findConfigShapeError(withSection({ tools: { web: 'x' } }))).toEqual({
      path: 'tools.web',
      kind: 'object',
    })
    expect(findConfigShapeError(withSection({ tools: { web: { brave: 'x' } } }))).toEqual({
      path: 'tools.web.brave',
      kind: 'object',
    })
    expect(findConfigShapeError(withSection({ heartbeat: null }))).toEqual({
      path: 'heartbeat',
      kind: 'object',
    })
    expect(findConfigShapeError(withSection({ devices: [] }))).toEqual({
      path: 'devices',
      kind: 'object',
    })
    expect(findConfigShapeError(withSection({ logs: 'x' }))).toEqual({
      path: 'logs',
      kind: 'object',
    })
  })

  test('names the first offending path of a document', () => {
    expect(findConfigShapeError(withAgents({ defaults: {}, list: [null] }))).toEqual({
      path: 'agents.list[0]',
      kind: 'object',
    })
  })
})
