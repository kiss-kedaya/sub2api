import { flushPromises, mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import AffiliateView from '../AffiliateView.vue'

const { copyToClipboard, getAffiliateDetail, appStoreState } = vi.hoisted(() => ({
  copyToClipboard: vi.fn(),
  getAffiliateDetail: vi.fn(),
  appStoreState: {
    cachedPublicSettings: { affiliate_enabled: true } as { affiliate_enabled?: boolean } | null,
    showError: vi.fn(),
    showSuccess: vi.fn(),
  },
}))

vi.mock('@/api/user', () => ({
  default: {
    getAffiliateDetail,
    transferAffiliateQuota: vi.fn(),
  },
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => appStoreState,
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({
    refreshUser: vi.fn(),
  }),
}))

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({ copyToClipboard }),
}))

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => key,
    }),
  }
})

describe('AffiliateView', () => {
  const affiliateCode = 'affiliate-code-that-is-long-enough-to-overflow-a-mobile-viewport'

  beforeEach(() => {
    vi.clearAllMocks()
    appStoreState.cachedPublicSettings = { affiliate_enabled: true }
    copyToClipboard.mockResolvedValue(true)
    getAffiliateDetail.mockResolvedValue({
      user_id: 1,
      aff_code: affiliateCode,
      inviter_id: null,
      aff_count: 0,
      aff_quota: 0,
      aff_frozen_quota: 0,
      aff_history_quota: 0,
      effective_rebate_rate_percent: 10,
      invitees: [],
    })
  })

  it('stacks long values and copy controls on mobile while retaining desktop rows', async () => {
    const wrapper = mount(AffiliateView, {
      global: {
        stubs: {
          AppLayout: { template: '<main><slot /></main>' },
          Icon: true,
        },
      },
    })

    await flushPromises()

    // The custom-codes section (added 2026-10-14) repeats the default code in a
    // compact read-only row, so a page-wide <code> count no longer identifies
    // the two primary copy rows. Locate each row through its labelled copy button.
    const inviteLink = `${window.location.origin}/register?aff=${encodeURIComponent(affiliateCode)}`
    const copyButtons = wrapper.findAll('button').filter((button) =>
      ['affiliate.copyCode', 'affiliate.copyLink'].includes(button.text()),
    )
    expect(copyButtons).toHaveLength(2)

    const expectedValues = [affiliateCode, inviteLink]
    copyButtons.forEach((button, index) => {
      expect(button.classes()).toEqual(expect.arrayContaining([
        'w-full',
        'sm:w-auto',
        'sm:shrink-0',
      ]))

      const row = button.element.parentElement
      expect(Array.from(row?.classList ?? [])).toEqual(expect.arrayContaining([
        'flex-col',
        'items-stretch',
        'sm:flex-row',
        'sm:items-center',
      ]))

      const value = row?.querySelector('code')
      expect(value?.textContent?.trim()).toBe(expectedValues[index])
      expect(Array.from(value?.classList ?? [])).toEqual(expect.arrayContaining([
        'min-w-0',
        'wrap-anywhere',
        'sm:flex-1',
        'sm:truncate',
      ]))
    })

    await copyButtons[0].trigger('click')
    await copyButtons[1].trigger('click')
    await flushPromises()

    expect(copyToClipboard).toHaveBeenNthCalledWith(1, affiliateCode, 'affiliate.codeCopied')
    expect(copyToClipboard).toHaveBeenNthCalledWith(2, inviteLink, 'affiliate.linkCopied')
  })

  it('aligns the invite code and invite link copy rows on a shared baseline', async () => {
    const wrapper = mount(AffiliateView, {
      global: {
        stubs: {
          AppLayout: { template: '<main><slot /></main>' },
          Icon: true,
        },
      },
    })

    await flushPromises()

    const copyButtons = wrapper.findAll('button').filter((button) =>
      ['affiliate.copyCode', 'affiliate.copyLink'].includes(button.text()),
    )
    expect(copyButtons).toHaveLength(2)

    const columns = copyButtons.map((button) => button.element.parentElement?.parentElement)
    expect(columns[0]?.parentElement).toBe(columns[1]?.parentElement)
    columns.forEach((column) => {
      expect(Array.from(column?.classList ?? [])).toEqual(expect.arrayContaining([
        'flex',
        'min-w-0',
        'flex-col',
      ]))
      const copyRow = column?.lastElementChild
      expect(Array.from(copyRow?.classList ?? [])).toContain('mt-auto')
    })

    // The invite link stats sit inline in the invite-link header row rather than pushing the row down.
    const linkHeader = columns[1]?.firstElementChild
    expect(linkHeader?.textContent).toContain('affiliate.inviteLink')
    expect(linkHeader?.textContent).toContain('affiliate.customCodes.stats')
  })

  it('renders a structural reduced-motion skeleton while loading and an error-retry alert on failure', async () => {
    vi.useFakeTimers()
    let loadingWrapper: ReturnType<typeof mount> | null = null
    try {
      getAffiliateDetail.mockImplementationOnce(() => new Promise(() => {}))
      loadingWrapper = mount(AffiliateView, {
        global: {
          stubs: {
            AppLayout: { template: '<main><slot /></main>' },
            Icon: true,
          },
        },
      })

      // Anti-flash delay: fast loads (<180ms) must not flash a full-page skeleton.
      expect(loadingWrapper.find('[data-testid="affiliate-skeleton"]').exists()).toBe(false)
      await vi.advanceTimersByTimeAsync(180)
      await nextTick()

      const skeleton = loadingWrapper.get('[data-testid="affiliate-skeleton"]')
      expect(skeleton.attributes('role')).toBe('status')
      const pulses = skeleton.findAll('.animate-pulse')
      expect(pulses.length).toBeGreaterThanOrEqual(3)
      pulses.forEach((node) => {
        expect(node.classes()).toContain('motion-reduce:animate-none')
      })
    } finally {
      loadingWrapper?.unmount()
      vi.useRealTimers()
    }

    getAffiliateDetail.mockClear()
    getAffiliateDetail.mockRejectedValueOnce(new Error('network error'))
    const errorWrapper = mount(AffiliateView, {
      global: {
        stubs: {
          AppLayout: { template: '<main><slot /></main>' },
          Icon: true,
        },
      },
    })
    await flushPromises()
    const errorAlert = errorWrapper.get('[data-testid="affiliate-error"]')
    expect(errorAlert.text()).toContain('affiliate.loadFailed')

    await errorAlert.get('button').trigger('click')
    await flushPromises()
    expect(getAffiliateDetail).toHaveBeenCalledTimes(2)
    expect(errorWrapper.find('[data-testid="affiliate-error"]').exists()).toBe(false)
    errorWrapper.unmount()
  })

  it('shows disabled notice and hides custom code creation input when site affiliate_enabled is false', async () => {
    appStoreState.cachedPublicSettings = { affiliate_enabled: false }
    getAffiliateDetail.mockResolvedValueOnce({
      user_id: 1,
      aff_code: 'SUBCODE1',
      inviter_id: null,
      aff_count: 2,
      aff_quota: 5.5,
      aff_frozen_quota: 0,
      aff_history_quota: 5.5,
      effective_rebate_rate_percent: 0,
      invitees: [],
      custom_codes: [],
      custom_code_quota: { max: 9, used: 0, limit: 9 },
    })

    const wrapper = mount(AffiliateView, {
      global: {
        stubs: {
          AppLayout: { template: '<main><slot /></main>' },
          Icon: true,
        },
      },
    })
    await flushPromises()

    expect(wrapper.find('[data-testid="affiliate-disabled-banner"]').exists()).toBe(true)
    expect(wrapper.find('input').exists()).toBe(false)
    wrapper.unmount()
  })
})
