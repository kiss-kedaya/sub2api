import { nextTick, ref } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { TOTP_ATTEMPT_LIMIT, useTotpAttemptLimit } from '../useTotpAttemptLimit'

const BASE_TIME = new Date('2026-11-21T03:00:00Z').getTime()

describe('useTotpAttemptLimit', () => {
  beforeEach(() => {
    sessionStorage.clear()
    vi.useFakeTimers()
    vi.setSystemTime(BASE_TIME)
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('blocks the 6th submit inside the 60s window and recovers afterwards', () => {
    const limit = useTotpAttemptLimit({ accountKey: () => 'user@example.com' })

    for (let i = 1; i <= 5; i++) {
      expect(limit.recordAttempt(), `attempt ${i}`).toBe(true)
    }
    expect(limit.canSubmit.value).toBe(false)
    expect(limit.recordAttempt()).toBe(false)
    expect(limit.remainingSeconds.value).toBeGreaterThan(0)
    expect(limit.remainingSeconds.value).toBeLessThanOrEqual(60)

    // 60 秒滚动窗口过去后恢复。
    vi.advanceTimersByTime(61_000)
    expect(limit.canSubmit.value).toBe(true)
    expect(limit.remainingSeconds.value).toBe(0)
    expect(limit.recordAttempt()).toBe(true)
    limit.stopTimer()
  })

  it('keeps accounts independent', () => {
    const first = useTotpAttemptLimit({ accountKey: () => 'a@example.com' })
    const second = useTotpAttemptLimit({ accountKey: () => 'b@example.com' })

    for (let i = 0; i < 5; i++) {
      expect(first.recordAttempt()).toBe(true)
    }
    expect(first.recordAttempt()).toBe(false)
    expect(second.canSubmit.value).toBe(true)
    expect(second.recordAttempt()).toBe(true)
    first.stopTimer()
    second.stopTimer()
  })

  it('applies the server Retry-After on top of the local window', () => {
    const limit = useTotpAttemptLimit({ accountKey: () => 'user@example.com' })

    limit.applyServerRetryAfter(30)
    expect(limit.canSubmit.value).toBe(false)
    expect(limit.remainingSeconds.value).toBe(30)
    expect(limit.recordAttempt()).toBe(false)

    vi.advanceTimersByTime(31_000)
    expect(limit.canSubmit.value).toBe(true)
    expect(limit.recordAttempt()).toBe(true)
    limit.stopTimer()
  })

  it('ignores invalid Retry-After values', () => {
    const limit = useTotpAttemptLimit({ accountKey: () => 'user@example.com' })
    limit.applyServerRetryAfter(0)
    limit.applyServerRetryAfter(Number.NaN)
    expect(limit.canSubmit.value).toBe(true)
    limit.stopTimer()
  })

  it('reports remaining attempts inside the rolling window', () => {
    const limit = useTotpAttemptLimit({ accountKey: () => 'user@example.com' })
    expect(limit.remainingAttempts.value).toBe(TOTP_ATTEMPT_LIMIT)
    expect(limit.recordAttempt()).toBe(true)
    expect(limit.remainingAttempts.value).toBe(TOTP_ATTEMPT_LIMIT - 1)
    expect(limit.recordAttempt()).toBe(true)
    expect(limit.remainingAttempts.value).toBe(TOTP_ATTEMPT_LIMIT - 2)

    // 滚动窗口过去后重新计数（refresh 也会在下次提交时自动触发）。
    vi.advanceTimersByTime(61_000)
    limit.refresh()
    expect(limit.remainingAttempts.value).toBe(TOTP_ATTEMPT_LIMIT)
    limit.stopTimer()
  })

  it('resets after a successful verification', () => {
    const limit = useTotpAttemptLimit({ accountKey: () => 'user@example.com' })
    for (let i = 0; i < 5; i++) {
      expect(limit.recordAttempt()).toBe(true)
    }
    expect(limit.canSubmit.value).toBe(false)

    limit.reset()
    expect(limit.canSubmit.value).toBe(true)
    expect(limit.remainingSeconds.value).toBe(0)
    expect(limit.recordAttempt()).toBe(true)
    limit.stopTimer()
  })

  it('scopes server Retry-After cooldown per reactive accountKey without bleeding A->B while preserving A->B->A', async () => {
    const accountKey = ref<string | undefined>('a@example.com')
    const limit = useTotpAttemptLimit({ accountKey: () => accountKey.value })

    limit.applyServerRetryAfter(45)
    expect(limit.canSubmit.value).toBe(false)
    expect(limit.remainingSeconds.value).toBe(45)

    // Switch A -> B: B must not inherit A's 429 cooldown.
    accountKey.value = 'b@example.com'
    await nextTick()
    expect(limit.canSubmit.value).toBe(true)
    expect(limit.remainingSeconds.value).toBe(0)
    expect(limit.recordAttempt()).toBe(true)

    // Switch B -> undefined: remains unblocked.
    accountKey.value = undefined
    await nextTick()
    expect(limit.canSubmit.value).toBe(true)
    expect(limit.remainingSeconds.value).toBe(0)

    // Switch back to A: A still retains its remaining cooldown.
    vi.advanceTimersByTime(10_000)
    accountKey.value = 'a@example.com'
    await nextTick()
    expect(limit.canSubmit.value).toBe(false)
    expect(limit.remainingSeconds.value).toBe(35)

    // Resetting A clears only A.
    limit.reset()
    expect(limit.canSubmit.value).toBe(true)
    expect(limit.remainingSeconds.value).toBe(0)

    // B's own recorded attempt remains intact.
    accountKey.value = 'b@example.com'
    await nextTick()
    expect(limit.remainingAttempts.value).toBe(TOTP_ATTEMPT_LIMIT - 1)
    limit.stopTimer()
  })
})
