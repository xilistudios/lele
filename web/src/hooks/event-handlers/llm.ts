import type { LLMRetryStatus } from '../../lib/types'
import { getSessionKey, isSessionMismatch } from './helpers'
import type { MessageEventContext } from './types'

export function llmRetryStatusFromData(data: Record<string, unknown>): LLMRetryStatus {
  const status: LLMRetryStatus = {
    attempt: Number(data.attempt ?? 0),
    max_attempts: Number(data.max_attempts ?? 0),
    wait_ms: Number(data.wait_ms ?? 0),
    error: typeof data.error === 'string' ? data.error : '',
  }
  if (typeof data.provider === 'string' && data.provider) status.provider = data.provider
  if (typeof data.model === 'string' && data.model) status.model = data.model
  return status
}

export function restoreLLMRetryStatus(
  ctx: MessageEventContext,
  data: Record<string, unknown>,
  sessionKey: string | undefined,
) {
  if (!sessionKey) return
  const retry = data.llm_retry
  if (!retry || typeof retry !== 'object' || Array.isArray(retry)) return
  const retryData = retry as Record<string, unknown>
  if (isSessionMismatch(sessionKey, ctx.currentSessionKeyRef.current, 'llm.retry.restore')) return
  ctx.setLLMRetryStatus(llmRetryStatusFromData(retryData))
}

export function handleLLMRetry(ctx: MessageEventContext, data: Record<string, unknown>) {
  const eventSessionKey = getSessionKey(data)
  if (isSessionMismatch(eventSessionKey, ctx.currentSessionKeyRef.current, 'llm.retry')) return

  ctx.setLLMRetryStatus(llmRetryStatusFromData(data))
}
