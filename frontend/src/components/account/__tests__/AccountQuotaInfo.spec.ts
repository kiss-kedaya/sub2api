import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import AccountQuotaInfo from '../AccountQuotaInfo.vue'
import { getSharedSecondClockSubscriberCount } from '@/composables/useSharedSecondClock'
import type { Account } from '@/types'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string, params?: Record<string, unknown>) =>
      params?.time ? `${key}:${params.time}` : key,
  }),
}))

enableAutoUnmount(afterEach)

function setDocumentHidden(hidden: boolean) {
  Object.defineProperty(document, 'hidden', { value: hidden, configurable: true })
  Object.defineProperty(document, 'visibilityState', {
    value: hidden ? 'hidden' : 'visible',
    configurable: true,
  })
}

function makeGeminiAccount(id: number, rateLimitResetAt: string | null): Account {
  return {
    id,
    name: `gemini-${id}`,
    platform: 'gemini',
    type: 'oauth',
    credentials: { oauth_type: 'code_assist', project_id: 'proj-1', tier_id: 'gcp_standard' },
    rate_limit_reset_at: rateLimitResetAt,
  } as unknown as Account
}

describe('AccountQuotaInfo shared clock', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-12-14T10:00:00.000Z'))
    setDocumentHidden(false)
  })

  afterEach(() => {
    setDocumentHidden(false)
    vi.useRealTimers()
  })

  it('shares a single 1s timer across multiple rate-limited rows and cleans up after expiry', async () => {
    const w1 = mount(AccountQuotaInfo, {
      props: { account: makeGeminiAccount(1, '2026-12-14T10:00:05.000Z') },
    })
    const w2 = mount(AccountQuotaInfo, {
      props: { account: makeGeminiAccount(2, '2026-12-14T10:01:05.000Z') },
    })
    const w3 = mount(AccountQuotaInfo, {
      props: { account: makeGeminiAccount(3, null) },
    })

    expect(w1.text()).toContain('admin.accounts.gemini.rateLimit.limited:5s')
    expect(w2.text()).toContain('admin.accounts.gemini.rateLimit.limited:1m 5s')
    expect(w3.text()).toContain('admin.accounts.gemini.rateLimit.unlimited')
    // Only the 2 rate-limited rows subscribe, sharing 1 timer total
    expect(getSharedSecondClockSubscriberCount()).toBe(2)
    expect(vi.getTimerCount()).toBe(1)

    vi.advanceTimersByTime(5000)
    await nextTick()
    expect(w1.text()).toContain('admin.accounts.gemini.rateLimit.unlimited')
    expect(w2.text()).toContain('admin.accounts.gemini.rateLimit.limited:1m 0s')
    expect(getSharedSecondClockSubscriberCount()).toBe(1)
    expect(vi.getTimerCount()).toBe(1)

    // Hide tab, let w2 expire while hidden, then return to visible
    setDocumentHidden(true)
    document.dispatchEvent(new Event('visibilitychange'))
    expect(vi.getTimerCount()).toBe(0)

    vi.advanceTimersByTime(65_000)
    setDocumentHidden(false)
    document.dispatchEvent(new Event('visibilitychange'))
    await nextTick()

    expect(w2.text()).toContain('admin.accounts.gemini.rateLimit.unlimited')
    expect(getSharedSecondClockSubscriberCount()).toBe(0)
    expect(vi.getTimerCount()).toBe(0)
  })
})
