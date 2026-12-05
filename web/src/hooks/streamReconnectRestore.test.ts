import { describe, expect, mock, test } from 'bun:test'
import { createAssistantMessage } from '../lib/chatMessageBuilder'
import type { ChatMessage } from '../lib/types'
import {
  handleMessageComplete,
  handleMessageStream,
  handleMessageThinking,
  handleWelcome,
} from './event-handlers/streaming'
import type { MessageEventContext } from './event-handlers/types'
import { mergeMessages } from './messageMerge'
import { applyMessageComplete, migrateRestoreId, restoreInProgressAssistant } from './streamingOps'
import { finalizeStreamingAssistantsForSession } from './streamingOpsLocal'

const SESSION = 'native:c1:chat:1'
const PARTIAL = 'Hello wor'
const SNAPSHOT_A = 'Hello world, how '
const SNAPSHOT_B = 'Hello world, how are'
const DELTA = ' you?'
const FULL = 'Hello world, how are you?'
const REASONING_PARTIAL = 'think-1 '
const REASONING_SNAPSHOT = 'think-1 think-2 '
const REASONING_DELTA = 'think-3 '

function appendDelta(messages: ChatMessage[], msgId: string, text: string): ChatMessage[] {
  return messages.map((m) => (m.id === msgId ? { ...m, content: `${m.content}${text}` } : m))
}

function assistants(messages: ChatMessage[]): ChatMessage[] {
  return messages.filter((m) => m.role === 'assistant')
}

function reconnectSequence(): ChatMessage[] {
  let streaming: ChatMessage[] = [
    createAssistantMessage({
      id: 'X',
      sessionKey: SESSION,
      content: PARTIAL,
      streaming: true,
    }),
  ]
  streaming = finalizeStreamingAssistantsForSession(streaming, SESSION)
  streaming = restoreInProgressAssistant(streaming, SESSION, SNAPSHOT_A, '', false)
  return restoreInProgressAssistant(streaming, SESSION, SNAPSHOT_B, '', true)
}

function makeCtx(initialStreaming: ChatMessage[]) {
  let streaming = initialStreaming
  const enqueueChunk = mock((_id: string, _sessionKey: string, _chunk: string, _done: boolean) => {})

  const setStreamingMessages: MessageEventContext['setStreamingMessages'] = (updater) => {
    streaming =
      typeof updater === 'function'
        ? (updater as (prev: ChatMessage[]) => ChatMessage[])(streaming)
        : updater
  }

  const noop = () => {}
  const ctx = {
    currentSessionKeyRef: { current: SESSION },
    parentSessionKeyRef: { current: null },
    queryClient: { invalidateQueries: noop, getQueryData: () => undefined, setQueryData: noop },
    streamingMessagesRef: { current: streaming },
    debouncedSessionRefresh: noop,
    setStreamingMessages,
    setToolStatus: noop,
    setPendingAttachments: noop,
    setApprovalRequest: noop,
    showApprovalResult: noop,
    enqueueChunk,
    clearQueue: noop,
    clearAllQueues: noop,
    setStreamMetrics: noop,
    clearStreamMetrics: noop,
    ensureAssistantPlaceholder: noop,
    addProcessingSession: noop,
    removeProcessingSession: noop,
    syncProcessingSession: noop,
    processingSessionKeyRef: { current: SESSION },
    upsertGroup: noop,
    hydrateGroups: noop,
    markActiveGroupsStopped: noop,
    setGroupsEnabled: noop,
    setTypingIndicator: noop,
    setError: noop,
  } as unknown as MessageEventContext

  return { ctx, enqueueChunk, getStreaming: () => streaming }
}

describe('migrateRestoreId — reconnect while the restore placeholder is live', () => {
  test('adopts the server snapshot into the real message instead of appending to the stale partial', () => {
    const restored = reconnectSequence()
    expect(restored.map((m) => m.id)).toContain(`restore-${SESSION}`)

    const reconciled = migrateRestoreId(restored, 'X', SESSION)

    const live = assistants(reconciled)
    expect(live).toHaveLength(1)
    expect(live[0].id).toBe('X')
    expect(live[0].streaming).toBe(true)
    expect(live[0].content).toBe(SNAPSHOT_B)
    expect(reconciled.some((m) => m.id === `restore-${SESSION}`)).toBe(false)
  })

  test('the next delta lands on the reconciled message, so the text has no gap', () => {
    const reconciled = migrateRestoreId(reconnectSequence(), 'X', SESSION)

    const streamed = appendDelta(reconciled, 'X', DELTA)

    const live = assistants(streamed)
    expect(live).toHaveLength(1)
    expect(live[0].content).toBe(FULL)
    expect(streamed.some((m) => m.id.startsWith('restore-'))).toBe(false)
  })

})

describe('mid-stream reconnect through the event handlers', () => {
  test('handleWelcome snapshot + next message.stream delta keep a single live bubble', () => {
    const { ctx, enqueueChunk, getStreaming } = makeCtx(
      finalizeStreamingAssistantsForSession(
        [
          createAssistantMessage({
            id: 'X',
            sessionKey: SESSION,
            content: PARTIAL,
            streaming: true,
          }),
        ],
        SESSION,
      ),
    )

    handleWelcome(ctx, {
      session_key: SESSION,
      processing: true,
      in_progress_messages: [{ role: 'assistant', content: SNAPSHOT_B }],
    })
    handleMessageStream(ctx, { message_id: 'X', session_key: SESSION, chunk: DELTA })

    const streamed = appendDelta(getStreaming(), 'X', DELTA)

    expect(enqueueChunk.mock.calls.map((c) => c[0])).toEqual(['X'])
    expect(assistants(streamed)).toHaveLength(1)
    expect(assistants(streamed)[0].id).toBe('X')
    expect(assistants(streamed)[0].content).toBe(FULL)
    expect(streamed.some((m) => m.id.startsWith('restore-'))).toBe(false)
  })

  test('an empty server snapshot keeps the local partial on the live bubble', () => {
    const { ctx, getStreaming } = makeCtx(
      finalizeStreamingAssistantsForSession(
        [
          createAssistantMessage({
            id: 'X',
            sessionKey: SESSION,
            content: PARTIAL,
            streaming: true,
          }),
        ],
        SESSION,
      ),
    )

    handleWelcome(ctx, {
      session_key: SESSION,
      processing: true,
      in_progress_messages: [{ role: 'assistant', content: '' }],
    })

    expect(getStreaming().find((m) => m.id === `restore-${SESSION}`)?.content).toBe('')

    handleMessageStream(ctx, { message_id: 'X', session_key: SESSION, chunk: DELTA })

    const streamed = appendDelta(getStreaming(), 'X', DELTA)

    expect(assistants(streamed)).toHaveLength(1)
    expect(assistants(streamed)[0].id).toBe('X')
    expect(assistants(streamed)[0].content).toBe(PARTIAL + DELTA)
    expect(assistants(streamed)[0].streaming).toBe(true)
    expect(streamed.some((m) => m.id.startsWith('restore-'))).toBe(false)
  })

  test('handleMessageThinking adopts the snapshot reasoning before appending its delta', () => {
    const { ctx, getStreaming } = makeCtx(
      finalizeStreamingAssistantsForSession(
        [
          createAssistantMessage({
            id: 'X',
            sessionKey: SESSION,
            content: PARTIAL,
            reasoningContent: REASONING_PARTIAL,
            streaming: true,
          }),
        ],
        SESSION,
      ),
    )

    handleWelcome(ctx, {
      session_key: SESSION,
      processing: true,
      in_progress_messages: [
        { role: 'assistant', content: SNAPSHOT_B, reasoning_content: REASONING_SNAPSHOT },
      ],
    })
    handleMessageThinking(ctx, {
      message_id: 'X',
      session_key: SESSION,
      chunk: REASONING_DELTA,
    })

    const live = assistants(getStreaming())
    expect(live).toHaveLength(1)
    expect(live[0].id).toBe('X')
    expect(live[0].streaming).toBe(true)
    expect(live[0].reasoningContent).toBe(REASONING_SNAPSHOT + REASONING_DELTA)
    expect(live[0].content).toBe(SNAPSHOT_B)
    expect(getStreaming().some((m) => m.id.startsWith('restore-'))).toBe(false)
  })

  test('handleMessageComplete leaves one final message and no placeholder', () => {
    const { ctx, getStreaming } = makeCtx(reconnectSequence())

    handleMessageStream(ctx, { message_id: 'X', session_key: SESSION, chunk: DELTA })
    handleMessageComplete(ctx, {
      message_id: 'X',
      session_key: SESSION,
      content: FULL,
    })

    const done = assistants(getStreaming())
    expect(done).toHaveLength(1)
    expect(done[0].id).toBe('X')
    expect(done[0].streaming).toBe(false)
    expect(done[0].content).toBe(FULL)
    expect(getStreaming().some((m) => m.id.startsWith('restore-'))).toBe(false)
  })
})

describe('rendering after a mid-stream reconnect', () => {
  const persistedPartial = createAssistantMessage({
    id: `${SESSION}:9f3a`,
    sessionKey: SESSION,
    content: SNAPSHOT_B,
    streaming: false,
  })

  test('the live bubble is the one that keeps growing and the placeholder is gone', () => {
    const reconciled = migrateRestoreId(reconnectSequence(), 'X', SESSION)
    const streamed = appendDelta(reconciled, 'X', DELTA)

    const merged = mergeMessages([persistedPartial], streamed)

    expect(merged.some((m) => m.id.startsWith('restore-'))).toBe(false)
    expect(merged.filter((m) => m.content === FULL)).toHaveLength(1)
  })

  test('message.complete collapses the persisted partial and the live message into one row', () => {
    const reconciled = migrateRestoreId(reconnectSequence(), 'X', SESSION)
    const streamed = appendDelta(reconciled, 'X', DELTA)
    const completed = applyMessageComplete(streamed, 'X', SESSION, FULL)
    const base = [
      createAssistantMessage({
        id: `${SESSION}:9f3a`,
        sessionKey: SESSION,
        content: FULL,
        streaming: false,
      }),
    ]

    const merged = mergeMessages(base, completed)

    expect(merged.filter((m) => m.role === 'assistant')).toHaveLength(1)
    expect(merged.filter((m) => m.role === 'assistant')[0].content).toBe(FULL)
    expect(completed.filter((m) => m.role === 'assistant')).toHaveLength(1)
  })
})