import { useRef } from 'react'

export function useStableListKeys(count: number, prefix = 'row'): string[] {
  const keys = useRef<string[]>([])
  const next = useRef(0)

  while (keys.current.length < count) {
    keys.current.push(`${prefix}-${next.current}`)
    next.current += 1
  }
  if (keys.current.length > count) {
    keys.current.length = count
  }

  return keys.current
}
