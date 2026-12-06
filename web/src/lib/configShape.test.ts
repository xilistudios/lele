import { describe, expect, test } from 'bun:test'
import { CHANNEL_NAMES, WEB_TOOL_NAMES, channelsBlock, webToolsBlock } from '../test/configDocument'
import { findConfigShapeErrors } from './configShape'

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
    ...channelsBlock(),
    telegram: { enabled: false, token: { mode: 'env', env_name: 'TELEGRAM_TOKEN' } },
    web: { enabled: true },
  },
  providers: { openai: { api_key: { mode: 'keyring', secret_name: 'openai' } } },
  gateway: { host: '127.0.0.1', port: 18793 },
  tools: { web: webToolsBlock(), exec: {}, cron: {} },
  heartbeat: { enabled: false, interval: 30 },
  devices: { enabled: false, monitor_usb: false },
  logs: { enabled: false, max_days: 7, path: '', rotation: 'daily' },
}

const firstError = (document: unknown) => findConfigShapeErrors(document)[0] ?? null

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
          ...channelsBlock(),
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
      expect(firstError(document)).toBeNull()
    })
  }
})

describe('findConfigShapeError — array elements the tabs iterate', () => {
  test('rejects a null binding instead of crashing on binding.agent_id', () => {
    expect(firstError(withSection({ bindings: [null] }))).toEqual({
      path: 'bindings[0]',
      kind: 'object',
    })
  })

  test('rejects a binding without a match object', () => {
    expect(firstError(withSection({ bindings: [{ agent_id: 'x' }] }))).toEqual({
      path: 'bindings[0].match',
      kind: 'object',
    })
  })

  test('rejects a binding whose agent_id is not a string', () => {
    expect(firstError(withSection({ bindings: [{ agent_id: 5, match: {} }] }))).toEqual({
      path: 'bindings[0].agent_id',
      kind: 'string',
    })
  })

  test('rejects a null agent instead of crashing the settings provider', () => {
    expect(firstError(withAgents({ ...VALID.agents, list: [null] }))).toEqual({
      path: 'agents.list[0]',
      kind: 'object',
    })
  })

  test('rejects an agent without an id', () => {
    expect(firstError(withAgents({ ...VALID.agents, list: [{}] }))).toEqual({
      path: 'agents.list[0].id',
      kind: 'string',
    })
  })

  test('rejects an agent whose id is not a string', () => {
    expect(firstError(withAgents({ ...VALID.agents, list: [{ id: 5 }] }))).toEqual({
      path: 'agents.list[0].id',
      kind: 'string',
    })
  })

  test('rejects an agent list that is not an array', () => {
    expect(firstError(withAgents({ ...VALID.agents, list: 'coder' }))).toEqual({
      path: 'agents.list',
      kind: 'array',
    })
  })

  test('rejects a null group profile', () => {
    expect(firstError(withSection({ groups: { list: [null] } }))).toEqual({
      path: 'groups.list[0]',
      kind: 'object',
    })
  })

  test('rejects a group profile without an id', () => {
    expect(firstError(withSection({ groups: { list: [{ participants: [] }] } }))).toEqual({
      path: 'groups.list[0].id',
      kind: 'string',
    })
  })

  test('rejects group participants that are not a list of strings', () => {
    expect(firstError(withSection({ groups: { list: [{ id: 'g', participants: 'x' }] } }))).toEqual(
      { path: 'groups.list[0].participants', kind: 'array' },
    )
    expect(
      firstError(withSection({ groups: { list: [{ id: 'g', participants: [{ id: 'a' }] }] } })),
    ).toEqual({ path: 'groups.list[0].participants[0]', kind: 'string' })
  })

  test('rejects string lists the tabs map over', () => {
    expect(
      firstError(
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
      expect(firstError(candidate)).toEqual({ path: '', kind: 'object' })
    }
  })

  test('rejects a document without agents.defaults', () => {
    expect(firstError(withAgents({}))).toEqual({
      path: 'agents.defaults',
      kind: 'object',
    })
  })

  test('rejects an agents section that is not an object', () => {
    expect(firstError(withAgents('x'))).toEqual({ path: 'agents', kind: 'object' })
  })

  test('rejects a bindings section of the wrong kind on a plain config', () => {
    expect(firstError(withSection({ bindings: 'x' }))).toEqual({
      path: 'bindings',
      kind: 'array',
    })
    expect(firstError(withSection({ bindings: {} }))).toEqual({
      path: 'bindings',
      kind: 'array',
    })
  })

  test('rejects a groups.list of the wrong kind', () => {
    expect(firstError(withSection({ groups: { list: 'x' } }))).toEqual({
      path: 'groups.list',
      kind: 'array',
    })
    expect(firstError(withSection({ groups: 'x' }))).toEqual({
      path: 'groups',
      kind: 'object',
    })
  })

  test('rejects a provider entry that is not an object', () => {
    expect(firstError(withSection({ providers: { openai: null } }))).toEqual({
      path: 'providers.openai',
      kind: 'object',
    })
  })

  test('rejects each section the settings tabs read without a guard', () => {
    expect(firstError(withSection({ gateway: null }))).toEqual({
      path: 'gateway',
      kind: 'object',
    })
    expect(firstError(withSection({ channels: 'x' }))).toEqual({
      path: 'channels',
      kind: 'object',
    })
    expect(firstError(withSection({ channels: { ...channelsBlock(), telegram: 'x' } }))).toEqual({
      path: 'channels.telegram',
      kind: 'object',
    })
    expect(firstError(withSection({ tools: { web: 'x' } }))).toEqual({
      path: 'tools.web',
      kind: 'object',
    })
    expect(firstError(withSection({ tools: { web: { ...webToolsBlock(), brave: 'x' } } }))).toEqual(
      {
        path: 'tools.web.brave',
        kind: 'object',
      },
    )
    expect(firstError(withSection({ heartbeat: null }))).toEqual({
      path: 'heartbeat',
      kind: 'object',
    })
    expect(firstError(withSection({ devices: [] }))).toEqual({
      path: 'devices',
      kind: 'object',
    })
    expect(firstError(withSection({ logs: 'x' }))).toEqual({
      path: 'logs',
      kind: 'object',
    })
  })

  test('names the first offending path of a document', () => {
    expect(firstError(withAgents({ defaults: {}, list: [null] }))).toEqual({
      path: 'agents.list[0]',
      kind: 'object',
    })
  })
})
describe('findConfigShapeError — channel and web-tool blocks the tabs index', () => {
  for (const name of CHANNEL_NAMES) {
    test(`rejects a channels section without the ${name} block`, () => {
      expect(findConfigShapeErrors(withSection({ channels: channelsBlock(name) }))).toEqual([
        { path: `channels.${name}`, kind: 'object' },
      ])
    })
  }

  for (const name of WEB_TOOL_NAMES) {
    test(`rejects tools.web without the ${name} block`, () => {
      expect(
        findConfigShapeErrors(withSection({ tools: { ...VALID.tools, web: webToolsBlock(name) } })),
      ).toEqual([{ path: `tools.web.${name}`, kind: 'object' }])
    })
  }

  test('rejects every channel block of an empty channels section', () => {
    expect(findConfigShapeErrors(withSection({ channels: {} }))).toEqual(
      CHANNEL_NAMES.map((name) => ({ path: `channels.${name}`, kind: 'object' })),
    )
  })

  test('reports a known channel block that is not an object exactly once', () => {
    expect(
      findConfigShapeErrors(withSection({ channels: { ...channelsBlock(), whatsapp: null } })),
    ).toEqual([{ path: 'channels.whatsapp', kind: 'object' }])
  })

  test('accepts a channels section without the optional web block', () => {
    expect(firstError(withSection({ channels: channelsBlock() }))).toBeNull()
  })

  test('accepts an unknown channel block and an unknown web-tool block', () => {
    expect(
      findConfigShapeErrors(
        withSection({
          channels: { ...channelsBlock(), signal: { enabled: false } },
          tools: { ...VALID.tools, web: { ...webToolsBlock(), serper: { enabled: false } } },
        }),
      ),
    ).toEqual([])
  })

  test('accepts a provider entry without an api_key: the secret input renders it as empty', () => {
    expect(
      findConfigShapeErrors(withSection({ providers: { openai: { type: 'openai' } } })),
    ).toEqual([])
  })
})
describe('findConfigShapeError — the review’s valid-document table', () => {
  const servedPlus = (patch: Record<string, unknown>) => withSection(patch)

  const validRows: Array<[string, unknown]> = [
    ['the served document', VALID],
    [
      'bindings and groups.list added',
      servedPlus({
        bindings: [{ agent_id: 'coder', match: { channel: 'telegram', peer: null } }],
        groups: { enabled: false, list: [{ id: 'crew', participants: [] }] },
      }),
    ],
    ['bindings: null', servedPlus({ bindings: null })],
    ['groups: null', servedPlus({ groups: null })],
    ['session: null', servedPlus({ session: null })],
    ['agents.list: null', withAgents({ ...VALID.agents, list: null })],
    [
      'agents.list[] with null skills, tools and model',
      withAgents({
        ...VALID.agents,
        list: [{ id: 'a', skills: null, tools: null, model: null }],
      }),
    ],
    [
      'agents.list[] with a string model',
      withAgents({ ...VALID.agents, list: [{ id: 'a', model: 'test/x' }] }),
    ],
    [
      'agents.defaults.model_fallbacks: null',
      withAgents({
        ...VALID.agents,
        defaults: { ...VALID.agents.defaults, model_fallbacks: null },
      }),
    ],
    [
      'agents.list[] with extra fields',
      withAgents({
        ...VALID.agents,
        list: [{ id: 'a', name: 'A', description: 'd', workspace: '~/w', subagents: null }],
      }),
    ],
    [
      'unknown root sections',
      servedPlus({ commands: { c: { command: 'x' } }, harness: {}, keyring: { a: 1 } }),
    ],
    ['an unknown provider key', servedPlus({ providers: { openai: {}, other: {} } })],
    ['an unknown channel key', servedPlus({ channels: { ...channelsBlock(), signal: {} } })],
    ['agents.defaults: {}', withAgents({ ...VALID.agents, defaults: {} })],
    ['gateway: {}', servedPlus({ gateway: {} })],
    ['heartbeat: {}', servedPlus({ heartbeat: {} })],
    ['devices: {}', servedPlus({ devices: {} })],
    ['logs: {}', servedPlus({ logs: {} })],
    [
      'a secret leaf typed as a string',
      servedPlus({
        channels: {
          ...channelsBlock(),
          telegram: { enabled: false, token: 'abc' },
        },
      }),
    ],
    ['a number where a string belongs', servedPlus({ gateway: { host: 42 } })],
    ['a string where a boolean belongs', servedPlus({ heartbeat: { enabled: 'yes' } })],
    ['an empty group id', servedPlus({ groups: { list: [{ id: '', participants: [] }] } })],
    [
      'group participants: null',
      servedPlus({ groups: { list: [{ id: 'g', participants: null }] } }),
    ],
    ['a binding without a channel', servedPlus({ bindings: [{ agent_id: 'a', match: {} }] })],
    ['session.identity_links: {}', servedPlus({ session: { identity_links: {} } })],
  ]

  for (const [label, document] of validRows) {
    test(`accepts ${label}`, () => {
      expect(findConfigShapeErrors(document)).toEqual([])
    })
  }
})
describe('findConfigShapeErrors — the order the paths are reported in', () => {
  test('a value the document wrote is reported before the sections it omits', () => {
    const paths = findConfigShapeErrors({ channels: {}, providers: { openai: null } }).map(
      (error) => error.path,
    )

    expect(paths[0]).toBe('providers.openai')
    expect(paths).toContain('channels.whatsapp')
    expect(paths.indexOf('channels.whatsapp')).toBeGreaterThan(0)
  })

  test('a null the document wrote is reported before an omitted section', () => {
    expect(findConfigShapeErrors({ gateway: null, agents: {} }).map((error) => error.path)).toEqual(
      [
        'gateway',
        'agents.defaults',
        'channels',
        'providers',
        'tools',
        'heartbeat',
        'devices',
        'logs',
      ],
    )
  })

  test('the report follows the shape, not the key order of the document', () => {
    const paths = findConfigShapeErrors({ logs: null, gateway: null }).map((error) => error.path)

    expect(paths.slice(0, 2)).toEqual(['gateway', 'logs'])
  })

  test('a missing field of an element the document wrote outranks the blocks it omits', () => {
    const paths = findConfigShapeErrors(
      withSection({
        bindings: [{ agent_id: 'coder' }],
        channels: { telegram: { enabled: false } },
      }),
    ).map((error) => error.path)

    expect(paths[0]).toBe('bindings[0].match')
    expect(paths).toContain('channels.whatsapp')
  })

  test('a value whose name a plain object also inherits is validated', () => {
    const parsed = JSON.parse('{"providers": {"constructor": null, "toString": 5}}')

    expect(findConfigShapeErrors(parsed).slice(0, 2)).toEqual([
      { path: 'providers.constructor', kind: 'object' },
      { path: 'providers.toString', kind: 'object' },
    ])
  })

  test('the document order is kept inside the omitted sections', () => {
    const paths = findConfigShapeErrors({ agents: {}, channels: {} }).map((error) => error.path)

    expect(paths[0]).toBe('agents.defaults')
    expect(paths.filter((path) => path.startsWith('channels.'))).toEqual(
      CHANNEL_NAMES.map((name) => `channels.${name}`),
    )
  })
})
