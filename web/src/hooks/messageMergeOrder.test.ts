import { describe, expect, test } from 'bun:test'
import type { ChatMessage } from '../lib/types'

import { mergeMessages } from './messageMerge'

const SESSION_KEY = 'test-session'
const NOW = '2026-01-01T00:00:00.000Z'

function make(
  id: string,
  role: ChatMessage['role'],
  content: string,
  opts: Partial<ChatMessage> = {},
): ChatMessage {
  return {
    id,
    role,
    content,
    streaming: false,
    createdAt: NOW,
    sessionKey: SESSION_KEY,
    ...opts,
  }
}

const user = (id: string, content: string, opts: Partial<ChatMessage> = {}) =>
  make(id, 'user', content, opts)
const assistant = (id: string, content: string, opts: Partial<ChatMessage> = {}) =>
  make(id, 'assistant', content, opts)
const tool = (id: string, toolCallId: string, opts: Partial<ChatMessage> = {}) =>
  make(id, 'tool', '', { toolCallId, ...opts })
const optimistic = (id: string, content: string, opts: Partial<ChatMessage> = {}) =>
  user(id, content, { optimistic: true, ...opts })

const ids = (list: ChatMessage[]) => list.map((m) => m.id)

describe('mergeMessages interleaves live leftovers instead of appending them', () => {
  test('a live assistant for an earlier turn stays before a newer confirmed user', () => {
    const base = [user('b_q1', 'q1'), user('b_q2', 'q2')]
    const streaming = [assistant('s_a1', 'a1-partial', { streaming: true })]

    expect(ids(mergeMessages(base, streaming))).toEqual(['b_q1', 's_a1', 'b_q2'])
  })

  test('a live assistant stays before a queued optimistic user', () => {
    const base = [user('b_q1', 'q1')]
    const streaming = [
      optimistic('s_q2', 'q2', { optimisticBaseCount: 1, optimisticAnchorId: 'b_q1' }),
      assistant('s_a1', 'a1-partial', { streaming: true }),
    ]

    expect(ids(mergeMessages(base, streaming))).toEqual(['b_q1', 's_a1', 's_q2'])
  })

  test('a live assistant for the last user goes after that user, not after an earlier assistant', () => {
    const base = [user('b_q1', 'q1'), assistant('b_a1', 'a1'), user('b_q2', 'q2')]
    const streaming = [assistant('s_a2', 'a2-partial', { streaming: true })]

    expect(ids(mergeMessages(base, streaming))).toEqual(['b_q1', 'b_a1', 'b_q2', 's_a2'])
  })

  test('an executing tool stays after its assistant and before a queued optimistic user', () => {
    const base = [user('b_q1', 'q1'), assistant('b_a1', 'a1')]
    const streaming = [
      assistant('s_a1', 'a1'),
      tool('s_t1', 'call_1', { toolStatus: 'executing' }),
      optimistic('s_q2', 'q2', { optimisticBaseCount: 1, optimisticAnchorId: 'b_q1' }),
    ]

    expect(ids(mergeMessages(base, streaming))).toEqual(['b_q1', 'b_a1', 's_t1', 's_q2'])
  })

  test('a post-tool iteration stays after the tool and before a queued optimistic user', () => {
    const base = [
      user('b_q1', 'q1'),
      assistant('b_a1', 'a1'),
      tool('b_t1', 'call_1', { toolStatus: 'completed' }),
    ]
    const streaming = [
      assistant('s_a2', 'a2-partial', { streaming: true }),
      optimistic('s_q2', 'q2', { optimisticBaseCount: 1, optimisticAnchorId: 'b_q1' }),
    ]

    expect(ids(mergeMessages(base, streaming))).toEqual(['b_q1', 'b_a1', 'b_t1', 's_a2', 's_q2'])
  })

  test('a confirmed optimistic user is replaced by its base row and later live items keep their slot', () => {
    const base = [user('b_q1', 'q1'), user('b_q2', 'q2')]
    const streaming = [
      optimistic('s_q2', 'q2', { optimisticBaseCount: 1, optimisticAnchorId: 'b_q1' }),
      assistant('s_a1', 'a1-partial', { streaming: true }),
    ]

    expect(ids(mergeMessages(base, streaming))).toEqual(['b_q1', 's_a1', 'b_q2'])
  })

  test('a pending optimistic user keeps its chronological slot when history already holds later turns', () => {
    const base = [user('b_q1', 'q1'), assistant('b_a1', 'a1'), user('b_q2', 'q2')]
    const streaming = [
      optimistic('s_q3', 'q3', { optimisticBaseCount: 2, optimisticAnchorId: 'b_q2' }),
    ]

    expect(ids(mergeMessages(base, streaming))).toEqual(['b_q1', 'b_a1', 'b_q2', 's_q3'])
  })
})
