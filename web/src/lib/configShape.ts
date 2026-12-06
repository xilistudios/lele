type ContainerKind = 'object' | 'array'

export type ConfigShapeError = { path: string; kind: ContainerKind | 'string' }

type Shape =
  | { kind: 'object'; required?: boolean; fields?: Record<string, Shape>; values?: Shape }
  | { kind: 'array'; required?: boolean; items: Shape }
  | { kind: 'string'; required?: boolean }

const stringShape: Shape = { kind: 'string', required: true }
const stringListShape: Shape = { kind: 'array', items: stringShape }
const objectShape: Shape = { kind: 'object', required: true }

const CHANNEL_NAMES = [
  'whatsapp',
  'telegram',
  'feishu',
  'discord',
  'maixcam',
  'qq',
  'dingtalk',
  'slack',
  'line',
  'onebot',
  'native',
]

const WEB_TOOL_NAMES = ['brave', 'duckduckgo', 'perplexity', 'searxng']

const requiredObjects = (names: string[]): Record<string, Shape> =>
  Object.fromEntries(names.map((name) => [name, objectShape]))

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
    channels: {
      kind: 'object',
      required: true,
      fields: requiredObjects(CHANNEL_NAMES),
      values: objectShape,
    },
    providers: { kind: 'object', required: true, values: objectShape },
    gateway: objectShape,
    tools: {
      kind: 'object',
      required: true,
      fields: {
        web: {
          kind: 'object',
          required: true,
          fields: requiredObjects(WEB_TOOL_NAMES),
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

type Entry = { error: ConfigShapeError; missing: boolean }

function collect(
  value: unknown,
  shape: Shape,
  path: string,
  entries: Entry[],
  missing: boolean,
): void {
  if (value === null || value === undefined) {
    if (shape.required) entries.push({ error: { path, kind: shape.kind }, missing })
    return
  }

  if (shape.kind === 'string') {
    if (typeof value !== 'string') entries.push({ error: { path, kind: 'string' }, missing })
    return
  }

  if (shape.kind === 'array') {
    if (!Array.isArray(value)) {
      entries.push({ error: { path, kind: 'array' }, missing })
      return
    }
    for (let index = 0; index < value.length; index += 1) {
      collect(value[index], shape.items, `${path}[${index}]`, entries, false)
    }
    return
  }

  if (kindOf(value) !== 'object') {
    entries.push({ error: { path, kind: 'object' }, missing })
    return
  }

  const record = value as Record<string, unknown>
  const fields = shape.fields ?? {}
  const childPath = (key: string) => (path ? `${path}.${key}` : key)
  for (const [key, child] of Object.entries(fields)) {
    collect(record[key], child, childPath(key), entries, !Object.hasOwn(record, key))
  }
  if (shape.values) {
    for (const key of Object.keys(record)) {
      if (Object.hasOwn(fields, key)) continue
      collect(record[key], shape.values, childPath(key), entries, false)
    }
  }
}

export function findConfigShapeErrors(candidate: unknown): ConfigShapeError[] {
  const entries: Entry[] = []
  collect(candidate, CONFIG_SHAPE, '', entries, false)
  return [
    ...entries.filter((entry) => !entry.missing),
    ...entries.filter((entry) => entry.missing),
  ].map((entry) => entry.error)
}
