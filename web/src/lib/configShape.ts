type JsonKind = 'object' | 'array' | 'primitive'

const KIND_LABEL: Record<Exclude<JsonKind, 'primitive'>, string> = {
  object: 'must be an object',
  array: 'must be an array',
}

function kindOf(value: unknown): JsonKind {
  if (Array.isArray(value)) return 'array'
  if (typeof value === 'object' && value !== null) return 'object'
  return 'primitive'
}

function walk(candidate: unknown, shape: unknown, path: string): string | null {
  if (shape === null || shape === undefined) return null

  const expected = kindOf(shape)
  if (expected === 'primitive') return null

  if (kindOf(candidate) !== expected) {
    if (!path) return 'The config must be a JSON object'
    return `${path} ${KIND_LABEL[expected]}`
  }
  if (expected === 'array') return null

  const record = candidate as Record<string, unknown>
  const template = shape as Record<string, unknown>
  for (const key of Object.keys(template)) {
    const error = walk(record[key], template[key], path ? `${path}.${key}` : key)
    if (error) return error
  }
  return null
}

export function findConfigShapeError(candidate: unknown, shape: unknown): string | null {
  return walk(candidate, shape, '')
}
