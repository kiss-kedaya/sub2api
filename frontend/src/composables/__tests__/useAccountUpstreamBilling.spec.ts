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
})
