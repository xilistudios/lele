import '../test/setup'
import '../test/i18n'

import { afterEach, describe, expect, test } from 'bun:test'
import { act, cleanup } from '@testing-library/react'
import { renderAppLogic } from '../test/appLogicHarness'

afterEach(() => cleanup())

const SESSION_KEY = 'native:llm-retry'

describe('useAppLogic — LLM retry feedback', () => {
  test('a failed model request reports the attempt and clears it when the model answers', async () => {
    const { result, waitUntilReady, sessionKey } = renderAppLogic({ sessionKey: SESSION_KEY })
    await waitUntilReady()

    await act(async () => {
      result.current.handleEvent({
        event: 'llm.retry',
        data: {
          session_key: sessionKey,
          attempt: 2,
          max_attempts: 10,
          wait_ms: 8000,
          error: '429 Too Many Requests',
          provider: 'nanogpt',
          model: 'moonshotai/kimi-k2',
        },
      })
    })

    expect(result.current.llmRetryStatus).toEqual({
      attempt: 2,
      max_attempts: 10,
      wait_ms: 8000,
      error: '429 Too Many Requests',
      provider: 'nanogpt',
      model: 'moonshotai/kimi-k2',
    })

    await act(async () => {
      result.current.handleEvent({
        event: 'message.stream',
        data: { session_key: sessionKey, message_id: 'm1', chunk: 'hello', done: false },
      })
    })

    expect(result.current.llmRetryStatus).toBeNull()
  })

  test('a retry from another session does not leak into the open one', async () => {
    const { result, waitUntilReady } = renderAppLogic({ sessionKey: SESSION_KEY })
    await waitUntilReady()

    await act(async () => {
      result.current.handleEvent({
        event: 'llm.retry',
        data: { session_key: 'native:other', attempt: 1, max_attempts: 3, wait_ms: 500 },
      })
    })

    expect(result.current.llmRetryStatus).toBeNull()
  })
})
