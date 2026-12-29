import '../../test/setup'
import '../../test/i18n'

import { afterEach, describe, expect, test } from 'bun:test'
import { cleanup, render } from '@testing-library/react'
import type { LLMRetryStatus } from '../../lib/types'
import { LLMRetryNotice } from './LLMRetryNotice'

afterEach(() => cleanup())

function renderNotice(status: LLMRetryStatus) {
  return render(<LLMRetryNotice status={status} />)
}

describe('LLMRetryNotice', () => {
  test('shows the attempt, the wait and the failure detail', () => {
    const { getByRole } = renderNotice({
      attempt: 2,
      max_attempts: 10,
      wait_ms: 8000,
      error: '429 Too Many Requests',
    })

    const notice = getByRole('status')
    expect(notice.textContent).toContain('2/10')
    expect(notice.textContent).toContain('8s')
    expect(notice.textContent).toContain('429 Too Many Requests')
  })

  test('omits the separator when the failure carries no detail', () => {
    const { getByRole } = renderNotice({ attempt: 1, max_attempts: 3, wait_ms: 500, error: '' })

    expect(getByRole('status').textContent).not.toContain('·')
  })

  test('reports long waits in minutes', () => {
    const { getByRole } = renderNotice({
      attempt: 3,
      max_attempts: 10,
      wait_ms: 90_000,
      error: 'timeout',
    })

    expect(getByRole('status').textContent).toContain('1m 30s')
  })
})
