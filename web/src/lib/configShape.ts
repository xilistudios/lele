type ContainerKind = 'object' | 'array'

export type ConfigShapeError = { path: string; kind: ContainerKind | 'string' }

type Shape =
  | { kind: 'object'; required?: boolean; fields?: Record<string, Shape>; values?: Shape }
  | { kind: 'array'; required?: boolean; items: Shape }
  | { kind: 'string'; required?: boolean }

const stringShape: Shape = { kind: 'string', required: true }
const stringListShape: Shape = { kind: 'array', items: stringShape }
const objectShape: Shape = { kind: 'object', required: true }

const CONFIG_SHAPE: Shape = {
  kind: 'object',
  required: true,
  fields: {
    agents: {
      kind: 'object',
      required: true,
      fields: {
        defaults: {
          kind: 'object',
          required: true,
          fields: {
            model_fallbacks: stringListShape,
            image_model_fallbacks: stringListShape,
          },
        },
        list: {
          kind: 'array',
          items: {
            kind: 'object',
            required: true,
            fields: {
              id: stringShape,
              skills: stringListShape,
              tools: stringListShape,
            },
          },
        },
      },
    },
    bindings: {
      kind: 'array',
      items: {
        kind: 'object',
        required: true,
        fields: {
          agent_id: stringShape,
          match: objectShape,
        },
      },
    },
    groups: {
      kind: 'object',
      fields: {
        list: {
          kind: 'array',
          items: {
            kind: 'object',
            required: true,
            fields: {
              id: stringShape,
              participants: stringListShape,
              stop_keywords: stringListShape,
            },
          },
        },
      },
    },
    channels: { kind: 'object', required: true, values: objectShape },
    providers: { kind: 'object', required: true, values: objectShape },
    gateway: objectShape,
    tools: {
      kind: 'object',
      required: true,
      fields: {
        web: {
          kind: 'object',
          required: true,
          fields: {
            brave: { kind: 'object' },
            duckduckgo: { kind: 'object' },
            perplexity: { kind: 'object' },
            searxng: { kind: 'object' },
          },
        },
        exec: { kind: 'object', required: true },
        cron: { kind: 'object', required: true },
      },
    },
    heartbeat: objectShape,
    devices: objectShape,
    logs: objectShape,
    session: { kind: 'object' },
  },
}

function kindOf(value: unknown): ContainerKind | 'primitive' {
  if (Array.isArray(value)) return 'array'
  if (typeof value === 'object' && value !== null) return 'object'
  return 'primitive'
}

function checkNode(value: unknown, shape: Shape, path: string): ConfigShapeError | null {
  if (value === null || value === undefined) {
    return shape.required ? { path, kind: shape.kind } : null
  }

  if (shape.kind === 'string') {
    return typeof value === 'string' ? null : { path, kind: 'string' }
  }

  if (shape.kind === 'array') {
    if (!Array.isArray(value)) return { path, kind: 'array' }
    for (let index = 0; index < value.length; index += 1) {
      const error = checkNode(value[index], shape.items, `${path}[${index}]`)
      if (error) return error
    }
    return null
  }

  if (kindOf(value) !== 'object') return { path, kind: 'object' }

  const record = value as Record<string, unknown>
  for (const [key, child] of Object.entries(shape.fields ?? {})) {
    const error = checkNode(record[key], child, path ? `${path}.${key}` : key)
    if (error) return error
  }
  if (shape.values) {
    for (const [key, child] of Object.entries(record)) {
      const error = checkNode(child, shape.values, path ? `${path}.${key}` : key)
      if (error) return error
    }
  }
  return null
}

export function findConfigShapeError(candidate: unknown): ConfigShapeError | null {
  return checkNode(candidate, CONFIG_SHAPE, '')
}
