import { describe, expect, test } from 'bun:test'
import { findConfigShapeError } from './configShape'

const shape = {
  agents: { defaults: { workspace: 'w', model: 'm' }, list: [{ id: 'coder' }] },
  bindings: [{ agent_id: 'a', match: { channel: 'telegram' } }],
  gateway: { host: '127.0.0.1', port: 1 },
  tools: { web: { brave: { enabled: false } } },
}

describe('findConfigShapeError', () => {
  test('accepts a candidate that keeps every container of the shape', () => {
    expect(
      findConfigShapeError(
        {
          agents: { defaults: { workspace: 'other', model: 'm' }, list: [] },
          bindings: [],
          gateway: { host: '0.0.0.0', port: 2 },
          tools: { web: { brave: { enabled: true } } },
        },
        shape,
      ),
    ).toBeNull()
  })

  test('accepts extra sections the shape does not know about', () => {
    expect(findConfigShapeError({ ...shape, extra: { any: 'thing' } }, shape)).toBeNull()
  })

  test('rejects a candidate that is not an object', () => {
    expect(findConfigShapeError('agents', shape)).toBe('The config must be a JSON object')
    expect(findConfigShapeError([], shape)).toBe('The config must be a JSON object')
    expect(findConfigShapeError(null, shape)).toBe('The config must be a JSON object')
  })

  test('names the missing nested object', () => {
    expect(findConfigShapeError({ ...shape, agents: {} }, shape)).toBe(
      'agents.defaults must be an object',
    )
  })

  test('names a section that stopped being an object', () => {
    expect(findConfigShapeError({ ...shape, agents: 'x' }, shape)).toBe('agents must be an object')
  })

  test('names a section that stopped being an array', () => {
    expect(findConfigShapeError({ ...shape, bindings: {} }, shape)).toBe(
      'bindings must be an array',
    )
  })

  test('names a deep container that was dropped', () => {
    expect(findConfigShapeError({ ...shape, tools: { web: {} } }, shape)).toBe(
      'tools.web.brave must be an object',
    )
  })

  test('leaves primitive leaves free', () => {
    expect(
      findConfigShapeError({ ...shape, gateway: { host: 42, port: '9000' } }, shape),
    ).toBeNull()
  })

  test('without a reference shape nothing is rejected', () => {
    expect(findConfigShapeError({ anything: true }, null)).toBeNull()
    expect(findConfigShapeError('x', undefined)).toBeNull()
  })
})
