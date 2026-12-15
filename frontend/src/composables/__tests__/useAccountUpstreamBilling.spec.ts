import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { defineComponent, ref } from 'vue'
import type { Account } from '@/types'
import { useAccountUpstreamBilling } from '../useAccountUpstreamBilling'

function setDocumentHidden(hidden: boolean) {
  Object.defineProperty(document, 'hidden', { value: hidden, configurable: true })
}

describe('useAccountUpstreamBilling startPolling visibility guard', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-12-14T10:00:00.000Z'))
    setDocumentHidden(false)
  })

  afterEach(() => {
    setDocumentHidden(false)
    vi.useRealTimers()
  })

  it('skips polling and clock mutations while document.hidden is true', async () => {
    const fetchRatesWithEtag = vi.fn().mockResolvedValue({ notModified: true, etag: '"e1"' })
    const accounts = ref([{ id: 1 } as Account])
    let billing!: ReturnType<typeof useAccountUpstreamBilling>

    const Host = defineComponent({
      setup() {
        billing = useAccountUpstreamBilling({
          scope: 'admin',
          accounts,
          total: ref(1),
          loading: ref(false),
          isPollingPaused: () => false,
          getSelectedIds: () => [],
          probeSingle: vi.fn(),
          fetchRatesWithEtag,
          reloadAccounts: vi.fn().mockResolvedValue(undefined),
          t: (key) => key,
          formatError: (_err, fallback) => fallback,
          onSuccess: vi.fn(),
          onWarning: vi.fn(),
          onError: vi.fn(),
          i18nKeys: {
            anomalyTooltip: 'a',
            anomalyBadge: 'b',
            overrideSuccess: 'c',
            probeTriggered: 'd',
            probeBatchSummary: 'e',
          },
        })
        return () => null
      },
    })

    const wrapper = mount(Host)
    try {
      const initialNow = billing.upstreamBillingNow.value
      billing.startPolling(30_000)

      setDocumentHidden(true)
      await vi.advanceTimersByTimeAsync(90_000)
      expect(fetchRatesWithEtag).not.toHaveBeenCalled()
      expect(billing.upstreamBillingNow.value).toBe(initialNow)

      setDocumentHidden(false)
      await vi.advanceTimersByTimeAsync(30_000)
      expect(fetchRatesWithEtag).toHaveBeenCalledTimes(1)
      expect(billing.upstreamBillingNow.value).toBeGreaterThan(initialNow)
    } finally {
      wrapper.unmount()
    }
  })

  it('refreshes clock on visibility resume, syncs schedulable/pause recovery, and preserves legacy omissions', async () => {
    const fetchRatesWithEtag = vi.fn()
      .mockResolvedValueOnce({
        notModified: false,
        etag: '"e2"',
        data: {
          total: 1,
          items: [
            {
              account_id: 1,
              schedulable: false,
              snapshot: { status: 'ok', last_attempt_at: '2026-12-14T10:00:00.000Z', next_probe_at: '2026-12-14T10:30:00.000Z' },
              balance_pause: { at: '2026-12-14T10:00:00.000Z', reason: 'low_balance', threshold: 10 },
              rate_guard_pause: { at: '2026-12-14T10:00:00.000Z', reason: 'exceeded_selling_price', upstream_rate: 2, threshold: 1 }
            }
          ]
        }
      })
      .mockResolvedValueOnce({
        notModified: false,
        etag: '"e3"',
        data: {
          total: 1,
          items: [
            {
              account_id: 1,
              // Legacy backend omits schedulable and pause keys.
              snapshot: { status: 'ok', last_attempt_at: '2026-12-14T10:05:00.000Z', next_probe_at: '2026-12-14T10:35:00.000Z' }
            }
          ]
        }
      })
      .mockResolvedValueOnce({
        notModified: false,
        etag: '"e4"',
        data: {
          total: 1,
          items: [
            {
              account_id: 1,
              // New backend includes schedulable: true and omits cleared pause keys.
              schedulable: true,
              snapshot: { status: 'ok', last_attempt_at: '2026-12-14T10:10:00.000Z', next_probe_at: '2026-12-14T10:40:00.000Z' }
            }
          ]
        }
      })
    const accounts = ref([{ id: 1, schedulable: true, extra: {} } as Account])
    const detailAccount = ref<Account | null>(accounts.value[0])
    let billing!: ReturnType<typeof useAccountUpstreamBilling>

    const Host = defineComponent({
      setup() {
        billing = useAccountUpstreamBilling({
          scope: 'admin',
          accounts,
          total: ref(1),
          loading: ref(false),
          detailAccount,
          isPollingPaused: () => false,
          getSelectedIds: () => [],
          probeSingle: vi.fn(),
          fetchRatesWithEtag,
          reloadAccounts: vi.fn().mockResolvedValue(undefined),
          t: (key) => key,
          formatError: (_err, fallback) => fallback,
          onSuccess: vi.fn(),
          onWarning: vi.fn(),
          onError: vi.fn(),
          i18nKeys: {
            anomalyTooltip: 'a',
            anomalyBadge: 'b',
            overrideSuccess: 'c',
            probeTriggered: 'd',
            probeBatchSummary: 'e',
          },
        })
        return () => null
      },
    })

    const wrapper = mount(Host)
    try {
      billing.startPolling(30_000)
      setDocumentHidden(true)
      vi.setSystemTime(new Date('2026-12-14T10:02:00.000Z'))
      setDocumentHidden(false)
      document.dispatchEvent(new Event('visibilitychange'))
      expect(billing.upstreamBillingNow.value).toBe(Date.parse('2026-12-14T10:02:00.000Z'))
      expect(fetchRatesWithEtag).not.toHaveBeenCalled()

      await billing.refreshUpstreamBillingRates()
      expect(accounts.value[0].schedulable).toBe(false)
      expect(accounts.value[0].extra?.upstream_balance_pause?.reason).toBe('low_balance')
      expect(accounts.value[0].extra?.upstream_rate_guard_pause?.reason).toBe('exceeded_selling_price')
      expect(detailAccount.value?.schedulable).toBe(false)
      expect(detailAccount.value?.extra?.upstream_balance_pause?.reason).toBe('low_balance')

      // Legacy response omitting schedulable + pause keys must preserve existing fields.
      await billing.refreshUpstreamBillingRates()
      expect(accounts.value[0].schedulable).toBe(false)
      expect(accounts.value[0].extra?.upstream_balance_pause?.reason).toBe('low_balance')
      expect(accounts.value[0].extra?.upstream_rate_guard_pause?.reason).toBe('exceeded_selling_price')

      // New backend response carrying schedulable: true and omitting pause keys clears stale pauses.
      await billing.refreshUpstreamBillingRates()
      expect(accounts.value[0].schedulable).toBe(true)
      expect(accounts.value[0].extra?.upstream_balance_pause).toBeUndefined()
      expect(accounts.value[0].extra?.upstream_rate_guard_pause).toBeUndefined()
      expect(detailAccount.value?.schedulable).toBe(true)
      expect(detailAccount.value?.extra?.upstream_balance_pause).toBeUndefined()
    } finally {
      wrapper.unmount()
    }
  })
})
