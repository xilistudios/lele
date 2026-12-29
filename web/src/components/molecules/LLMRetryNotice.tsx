import { useTranslation } from 'react-i18next'
import type { LLMRetryStatus } from '../../lib/types'

function formatWait(waitMs: number): string {
  const seconds = Math.max(0, Math.round(waitMs / 1000))
  if (seconds < 60) return `${seconds}s`
  const minutes = Math.floor(seconds / 60)
  const rest = seconds % 60
  return rest > 0 ? `${minutes}m ${rest}s` : `${minutes}m`
}

export function LLMRetryNotice({ status }: { status: LLMRetryStatus }) {
  const { t } = useTranslation()

  return (
    <output
      data-testid="llm-retry-notice"
      className="flex items-center gap-2 rounded-lg border border-state-warning/30 bg-state-warning/10 px-3 py-2 text-xs text-state-warning"
    >
      <span aria-hidden="true">⏳</span>
      <span>
        {t('chat.llmRetry', {
          attempt: status.attempt,
          max: status.max_attempts,
          wait: formatWait(status.wait_ms),
        })}
        {status.error ? ` · ${status.error}` : ''}
      </span>
    </output>
  )
}
