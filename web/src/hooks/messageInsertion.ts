import type { ChatMessage } from '../lib/types'

export function computeAssistantInsertIndex(current: ChatMessage[]): number {
  const lastAsstRevIdx = [...current].reverse().findIndex((m) => m.role === 'assistant')
  if (lastAsstRevIdx < 0) {
    const firstUserIdx = current.findIndex((m) => m.role === 'user')
    return firstUserIdx >= 0 ? firstUserIdx + 1 : current.length
  }

  const lastAsstPos = current.length - 1 - lastAsstRevIdx
  let insertIdx = lastAsstPos + 1
  while (insertIdx < current.length && current[insertIdx].role === 'tool') {
    insertIdx++
  }
  if (insertIdx === lastAsstPos + 1) {
    const nextUserIdx = current.findIndex((m, i) => i > lastAsstPos && m.role === 'user')
    if (nextUserIdx >= 0) return nextUserIdx + 1
  }
  return insertIdx
}

export function computeToolInsertIndex(current: ChatMessage[]): number {
  const lastAsstRevIdx = [...current].reverse().findIndex((m) => m.role === 'assistant')
  if (lastAsstRevIdx < 0) return current.length

  const assistantIdx = current.length - 1 - lastAsstRevIdx
  let insertIdx = assistantIdx + 1
  while (insertIdx < current.length && current[insertIdx].role === 'tool') {
    insertIdx++
  }
  return insertIdx
}

export function countPrependedItems(prevFirstKey: string | undefined, nextKeys: string[]): number {
  if (!prevFirstKey) return 0
  const idx = nextKeys.indexOf(prevFirstKey)
  return idx > 0 ? idx : 0
}

export function nextFirstItemIndex(
  firstItemIndex: number,
  prevFirstKey: string | undefined,
  nextKeys: string[],
): number {
  const prepended = countPrependedItems(prevFirstKey, nextKeys)
  if (prepended <= 0) return firstItemIndex
  return Math.max(0, firstItemIndex - prepended)
}
