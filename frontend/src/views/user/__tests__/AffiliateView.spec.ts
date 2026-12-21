import { flushPromises, mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import Pagination from '@/components/common/Pagination.vue'
import { invalidateViewCache } from '@/utils/viewCache'

import AffiliateView from '../AffiliateView.vue'

const { copyToClipboard, getAffiliateDetail, getAffiliateRecords, transferAffiliateQuota, appStoreState, authStoreState, tMock } = vi.hoisted(() => ({
  copyToClipboard: vi.fn(),
  getAffiliateDetail: vi.fn(),
  getAffiliateRecords: vi.fn(),
  transferAffiliateQuota: vi.fn(),
  tMock: vi.fn((key: string, _params?: Record<string, unknown>) => key),
  appStoreState: {
    cachedPublicSettings: { affiliate_enabled: true } as { affiliate_enabled?: boolean } | null,
    isTenantIsolated: false,
    showError: vi.fn(),
    showSuccess: vi.fn(),
  },
  authStoreState: {
    user: { id: 1 } as Record<string, unknown> | null,
    refreshUser: vi.fn(),
  },
}))

vi.mock('@/api/user', () => ({
  default: {
    getAffiliateDetail,
    getAffiliateRecords,
    transferAffiliateQuota,
  },
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => appStoreState,
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => authStoreState,
}))

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({ copyToClipboard }),
}))

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({
      t: tMock,
    }),
  }
})

describe('AffiliateView', () => {
  const affiliateCode = 'affiliate-code-that-is-long-enough-to-overflow-a-mobile-viewport'

  beforeEach(() => {
    vi.clearAllMocks()
    invalidateViewCache('user:affiliate')
    appStoreState.cachedPublicSettings = { affiliate_enabled: true }
    appStoreState.isTenantIsolated = false
    authStoreState.user = { id: 1 }
    copyToClipboard.mockResolvedValue(true)
    transferAffiliateQuota.mockResolvedValue({ transferred_quota: 10, balance: 50 })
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
    getAffiliateRecords.mockResolvedValue({
      items: [],
      total: 0,
      page: 1,
      page_size: 20,
      pages: 0,
      summary: {
        total_accrued: 0,
        total_transferred: 0,
        total_reversed: 0,
        frozen_amount: 0,
        available_amount: 0,
      },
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
    expect(wrapper.find('[data-testid="affiliate-custom-code-input"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="affiliate-records-panel"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('renders rebate details with signed amounts, frozen unlock hint, transfer snapshot, action filter, and invitee drill-down', async () => {
    getAffiliateDetail.mockResolvedValueOnce({
      user_id: 1,
      aff_code: 'CODE1234',
      inviter_id: null,
      aff_count: 2,
      aff_quota: 18.5,
      aff_frozen_quota: 4.2,
      aff_history_quota: 50,
      effective_rebate_rate_percent: 20,
      invitees: [
        {
          user_id: 201,
          email: 'alice@example.test',
          username: 'alice',
          created_at: '2026-12-01T10:00:00Z',
          total_rebate: 24.2,
        },
      ],
    })
    getAffiliateRecords.mockResolvedValueOnce({
      items: [
        {
          id: 101,
          action: 'accrue',
          source_type: 'payment_order',
          status: 'frozen',
          amount: 4.2,
          order_amount: 21,
          source_user_id: 201,
          invitee_email: 'alice@example.test',
          invitee_username: 'alice',
          frozen_until: '2026-12-20T12:00:00Z',
          snapshot_available: false,
          created_at: '2026-12-16T10:00:00Z',
        },
        {
          id: 102,
          action: 'transfer',
          source_type: 'transfer',
          status: 'transferred',
          amount: -15,
          order_amount: null,
          source_user_id: null,
          invitee_email: '',
          invitee_username: '',
          frozen_until: null,
          balance_after: 120.5,
          available_quota_after: 0,
          snapshot_available: true,
          created_at: '2026-12-15T10:00:00Z',
        },
        {
          id: 103,
          action: 'refund_reversal',
          source_type: 'adjustment',
          status: 'reversed',
          amount: -2.5,
          order_amount: null,
          source_user_id: 201,
          invitee_email: 'alice@example.test',
          invitee_username: 'alice',
          frozen_until: null,
          snapshot_available: false,
          created_at: '2026-12-14T10:00:00Z',
        },
      ],
      total: 3,
      page: 1,
      page_size: 20,
      pages: 1,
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

    expect(wrapper.find('[data-testid="affiliate-records-panel"]').exists()).toBe(true)
    // Verify signed amounts render without double-negation
    expect(wrapper.text()).toContain('+$4.20')
    expect(wrapper.text()).toContain('-$15.00')
    expect(wrapper.text()).toContain('-$2.50')
    expect(wrapper.text()).not.toContain('--$')
    expect(wrapper.text()).toContain('affiliate.records.selfTransferLabel')
    expect(wrapper.text()).toContain('affiliate.records.balanceAfter')
    expect(wrapper.text()).toContain('affiliate.records.frozenUntilShort')

    // Click action filter chip
    await wrapper.get('[data-testid="affiliate-action-chip-transfer"]').trigger('click')
    await flushPromises()
    expect(getAffiliateRecords).toHaveBeenLastCalledWith(
      expect.objectContaining({ action: 'transfer', page: 1 }),
    )

    // Switch to invitees tab and drill down into invitee #201
    await wrapper.get('[data-testid="affiliate-tab-invitees"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="affiliate-invitees-panel"]').exists()).toBe(true)

    await wrapper.get('[data-testid="invitee-view-rebates-201"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="affiliate-records-panel"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="affiliate-invitee-filter-chip"]').exists()).toBe(true)
    expect(getAffiliateRecords).toHaveBeenLastCalledWith(
      expect.objectContaining({ source_user_id: 201, page: 1 }),
    )

    // Clear invitee filter with 1 click
    await wrapper.get('[data-testid="affiliate-clear-invitee-filter"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="affiliate-invitee-filter-chip"]').exists()).toBe(false)
    expect(getAffiliateRecords).toHaveBeenLastCalledWith(
      expect.objectContaining({ source_user_id: undefined, page: 1 }),
    )
    wrapper.unmount()
  })

  it('guards against out-of-order rebate record responses with loadSeq and supports error retry', async () => {
    let resolveFirst!: (val: unknown) => void
    let resolveSecond!: (val: unknown) => void
    getAffiliateRecords
      .mockImplementationOnce(() => new Promise((r) => { resolveFirst = r }))
      .mockImplementationOnce(() => new Promise((r) => { resolveSecond = r }))

    const wrapper = mount(AffiliateView, {
      global: {
        stubs: {
          AppLayout: { template: '<main><slot /></main>' },
          Icon: true,
        },
      },
    })
    await flushPromises()
    // Trigger second request before first resolves
    await wrapper.get('[data-testid="affiliate-action-chip-accrue"]').trigger('click')
    resolveSecond({
      items: [
        {
          id: 502,
          action: 'accrue',
          source_type: 'redeem_code',
          status: 'available',
          amount: 12,
          order_amount: 60,
          source_user_id: 202,
          invitee_email: 'fresh@example.test',
          invitee_username: 'fresh',
          snapshot_available: false,
          created_at: '2026-12-16T12:00:00Z',
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    await flushPromises()
    // Late stale response must be ignored
    resolveFirst({
      items: [
        {
          id: 501,
          action: 'accrue',
          source_type: 'payment_order',
          status: 'available',
          amount: 99,
          order_amount: 500,
          source_user_id: 201,
          invitee_email: 'stale@example.test',
          invitee_username: 'stale',
          snapshot_available: false,
          created_at: '2026-12-10T12:00:00Z',
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    await flushPromises()
    expect(wrapper.text()).toContain('fresh@example.test')
    expect(wrapper.text()).not.toContain('stale@example.test')
    wrapper.unmount()

    // Error state + retry
    invalidateViewCache('user:affiliate')
    getAffiliateRecords.mockRejectedValueOnce(new Error('boom'))
    const errWrapper = mount(AffiliateView, {
      global: {
        stubs: {
          AppLayout: { template: '<main><slot /></main>' },
          Icon: true,
        },
      },
    })
    await flushPromises()
    expect(errWrapper.find('[data-testid="affiliate-records-error"]').exists()).toBe(true)
    await errWrapper.get('[data-testid="affiliate-records-error"] button').trigger('click')
    await flushPromises()
    expect(errWrapper.find('[data-testid="affiliate-records-error"]').exists()).toBe(false)
    errWrapper.unmount()
  })

  it('keeps cold <180ms records load quiet without flashing empty table before showing delayed skeleton', async () => {
    vi.useFakeTimers()
    let wrapper: ReturnType<typeof mount> | null = null
    try {
      getAffiliateRecords.mockImplementationOnce(() => new Promise(() => {}))
      wrapper = mount(AffiliateView, {
        global: {
          stubs: {
            AppLayout: { template: '<main><slot /></main>' },
            Icon: true,
          },
        },
      })
      await flushPromises()

      // Before 180ms: quiet spacer renders, neither skeleton nor empty table/empty state flashes
      expect(wrapper.find('[data-testid="affiliate-records-pending"]').exists()).toBe(true)
      expect(wrapper.find('[data-testid="affiliate-records-skeleton"]').exists()).toBe(false)
      expect(wrapper.find('[data-testid="affiliate-records-table"]').exists()).toBe(false)
      expect(wrapper.find('[data-testid="affiliate-records-empty"]').exists()).toBe(false)

      await vi.advanceTimersByTimeAsync(180)
      await nextTick()
      expect(wrapper.find('[data-testid="affiliate-records-skeleton"]').exists()).toBe(true)
      expect(wrapper.find('[data-testid="affiliate-records-pending"]').exists()).toBe(false)
    } finally {
      wrapper?.unmount()
      vi.useRealTimers()
    }
  })

  it('distinguishes same-query refresh failure from filter-change failure, clamps out-of-range pages, and clears loading after silent supersede', async () => {
    const sampleItem = {
      id: 701,
      action: 'accrue' as const,
      source_type: 'payment_order' as const,
      status: 'available' as const,
      amount: 10,
      order_amount: 50,
      source_user_id: 201,
      invitee_email: 'a***@example.test',
      invitee_username: 'alice',
      snapshot_available: false,
      created_at: '2026-12-16T10:00:00Z',
    }
    getAffiliateRecords.mockResolvedValueOnce({
      items: [sampleItem],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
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
    expect(wrapper.text()).toContain('a***@example.test')

    // 1. Same-query refresh failure preserves existing rows AND shows persistent error banner
    getAffiliateRecords.mockRejectedValueOnce(new Error('temporary refresh failure'))
    await wrapper.get('[data-testid="affiliate-records-refresh"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="affiliate-records-error"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="affiliate-records-table"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('a***@example.test')

    // 2. Filter-change failure clears stale mismatched rows AND shows error banner
    getAffiliateRecords.mockRejectedValueOnce(new Error('filter failure'))
    await wrapper.get('[data-testid="affiliate-action-chip-transfer"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="affiliate-records-error"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="affiliate-records-table"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('a***@example.test')

    // 3. Out-of-range page clamps back to maxPage (1) and reloads
    getAffiliateRecords.mockResolvedValueOnce({
      items: [sampleItem],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    await wrapper.get('[data-testid="affiliate-action-chip-all"]').trigger('click')
    await flushPromises()
    // Jump to page 2 while total=1 (pages=1) -> empty items triggers automatic clamp to page 1
    getAffiliateRecords.mockClear()
    getAffiliateRecords
      .mockResolvedValueOnce({
        items: [],
        total: 1,
        page: 2,
        page_size: 20,
        pages: 1,
      })
      .mockResolvedValueOnce({
        items: [sampleItem],
        total: 1,
        page: 1,
        page_size: 20,
        pages: 1,
      })
    const paginationCmp = wrapper.findComponent(Pagination)
    paginationCmp.vm.$emit('update:page', 2)
    await flushPromises()
    expect(getAffiliateRecords).toHaveBeenCalledTimes(2)
    expect(getAffiliateRecords).toHaveBeenLastCalledWith(expect.objectContaining({ page: 1 }))
    expect(wrapper.text()).toContain('a***@example.test')

    // 4. Silent refresh after transfer superseding an in-flight foreground load must clear recordsLoading
    getAffiliateDetail.mockResolvedValue({
      user_id: 1,
      aff_code: affiliateCode,
      inviter_id: null,
      aff_count: 1,
      aff_quota: 10,
      aff_frozen_quota: 0,
      aff_history_quota: 20,
      effective_rebate_rate_percent: 10,
      invitees: [],
    })
    invalidateViewCache('user:affiliate')
    wrapper.unmount()

    let resolveSilent!: (val: unknown) => void
    getAffiliateRecords
      .mockResolvedValueOnce({ items: [sampleItem], total: 1, page: 1, page_size: 20, pages: 1 })
      .mockImplementationOnce(() => new Promise(() => {})) // foreground load stays hung
      .mockImplementationOnce(() => new Promise((r) => { resolveSilent = r })) // silent refresh after transfer

    const wrapper2 = mount(AffiliateView, {
      global: {
        stubs: {
          AppLayout: { template: '<main><slot /></main>' },
          Icon: true,
        },
      },
    })
    await flushPromises()
    // Start hung foreground refresh (sets recordsLoading = true, disables refresh button)
    await wrapper2.get('[data-testid="affiliate-records-refresh"]').trigger('click')
    await nextTick()
    expect(wrapper2.get('[data-testid="affiliate-records-refresh"]').attributes('disabled')).toBeDefined()

    // Trigger transfer -> calls loadRebateRecords(true) silently superseding hung foreground load
    const transferBtn = wrapper2.findAll('button').find((b) => b.text().includes('affiliate.transfer.button'))
    expect(transferBtn).toBeDefined()
    await transferBtn!.trigger('click')
    await flushPromises()
    resolveSilent({ items: [sampleItem], total: 1, page: 1, page_size: 20, pages: 1 })
    await flushPromises()
    // Refresh button must no longer be stuck disabled
    expect(wrapper2.get('[data-testid="affiliate-records-refresh"]').attributes('disabled')).toBeUndefined()
    wrapper2.unmount()
  })

  it('submits trimmed full email search queries with updated placeholder key', async () => {
    vi.useFakeTimers()
    let wrapper: ReturnType<typeof mount> | null = null
    try {
      wrapper = mount(AffiliateView, {
        global: {
          stubs: {
            AppLayout: { template: '<main><slot /></main>' },
            Icon: true,
          },
        },
      })
      await flushPromises()

      const searchInput = wrapper.get('[data-testid="affiliate-records-search"] input')
      expect(searchInput.attributes('placeholder')).toBe('affiliate.records.filters.searchPlaceholder')

      getAffiliateRecords.mockClear()
      await searchInput.setValue('  User12345@Example.TEST  ')
      await vi.advanceTimersByTimeAsync(250)
      await flushPromises()

      expect(getAffiliateRecords).toHaveBeenCalledTimes(1)
      expect(getAffiliateRecords).toHaveBeenLastCalledWith(
        expect.objectContaining({
          search: 'User12345@Example.TEST',
          page: 1,
        }),
      )
    } finally {
      wrapper?.unmount()
      vi.useRealTimers()
    }
  })

  it('Role 1: renders 4-card KPI bar, dual-CTA, debt alert, and 3rd withdrawals tab when withdrawal_enabled is true', async () => {
    getAffiliateDetail.mockResolvedValue({
      user_id: 1,
      aff_code: affiliateCode,
      inviter_id: null,
      aff_count: 3,
      aff_quota: 45.2,
      aff_frozen_quota: 8.5,
      aff_pending_withdrawal: 12.0,
      aff_total_withdrawn: 60.0,
      aff_history_quota: 125.7,
      effective_rebate_rate_percent: 20,
      wallet_mode: 'affiliate',
      withdrawal_enabled: true,
      min_withdrawal_amount: 10,
      has_withdrawal_history: true,
      debt_balance: 5.25,
      invitees: [],
    })

    const wrapper = mount(AffiliateView, {
      global: {
        stubs: {
          AppLayout: { template: '<main><slot /></main>' },
          Icon: true,
          AffiliateWithdrawalsTab: { template: '<div data-testid="stub-withdrawals-tab">withdrawals</div>' },
        },
      },
    })
    await flushPromises()

    expect(wrapper.find('[data-testid="affiliate-wallet-kpi-bar"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="affiliate-kpi-available"]').text()).toContain('$45.20')
    expect(wrapper.get('[data-testid="affiliate-kpi-pending"]').text()).toContain('$12.00')
    expect(wrapper.find('[data-testid="affiliate-hero-pills"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="affiliate-tab-withdrawals"]').exists()).toBe(true)

    // Debt alert rendered directly and apply CTA disabled when debt_balance > 0
    expect(wrapper.find('[data-testid="affiliate-debt-alert"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="affiliate-open-withdraw-btn"]').attributes('disabled')).toBeDefined()
    wrapper.unmount()
  })

  it('Role 1 graceful degradation: hides apply CTA & tab when disabled without history, keeps read-only tab when history exists', async () => {
    getAffiliateDetail.mockResolvedValue({
      user_id: 1,
      aff_code: affiliateCode,
      inviter_id: null,
      aff_count: 1,
      aff_quota: 10,
      aff_frozen_quota: 0,
      aff_history_quota: 10,
      effective_rebate_rate_percent: 10,
      wallet_mode: 'affiliate',
      withdrawal_enabled: false,
      has_withdrawal_history: false,
      invitees: [],
    })

    const wrapperNoHist = mount(AffiliateView, {
      global: { stubs: { AppLayout: { template: '<main><slot /></main>' }, Icon: true } },
    })
    await flushPromises()
    expect(wrapperNoHist.find('[data-testid="affiliate-open-withdraw-btn"]').exists()).toBe(false)
    expect(wrapperNoHist.find('[data-testid="affiliate-tab-withdrawals"]').exists()).toBe(false)
    wrapperNoHist.unmount()

    invalidateViewCache('user:affiliate')
    getAffiliateDetail.mockResolvedValue({
      user_id: 1,
      aff_code: affiliateCode,
      inviter_id: null,
      aff_count: 1,
      aff_quota: 10,
      aff_frozen_quota: 0,
      aff_history_quota: 10,
      effective_rebate_rate_percent: 10,
      wallet_mode: 'affiliate',
      withdrawal_enabled: false,
      has_withdrawal_history: true,
      invitees: [],
    })
    const wrapperWithHist = mount(AffiliateView, {
      global: { stubs: { AppLayout: { template: '<main><slot /></main>' }, Icon: true } },
    })
    await flushPromises()
    expect(wrapperWithHist.find('[data-testid="affiliate-open-withdraw-btn"]').exists()).toBe(false)
    expect(wrapperWithHist.find('[data-testid="affiliate-tab-withdrawals"]').exists()).toBe(true)
    wrapperWithHist.unmount()
  })

  it('Role 2 unified owner wallet: hides duplicate transfer/withdrawal controls and offers legacy pending link when count > 0', async () => {
    getAffiliateDetail.mockResolvedValue({
      user_id: 1,
      aff_code: affiliateCode,
      inviter_id: null,
      aff_count: 5,
      aff_quota: 0,
      aff_frozen_quota: 0,
      aff_history_quota: 200,
      effective_rebate_rate_percent: 20,
      wallet_mode: 'subsite',
      unified_subsite_id: 101,
      withdrawal_enabled: true,
      has_withdrawal_history: true,
      legacy_pending_withdrawal_count: 1,
      unified_wallet_summary: {
        available_commission: 185.5,
        frozen_commission: 18.6,
        pending_withdrawal: 40,
        debt_balance: 0,
      },
      invitees: [],
    })

    const wrapper = mount(AffiliateView, {
      global: {
        stubs: {
          AppLayout: { template: '<main><slot /></main>' },
          Icon: true,
          RouterLink: { template: '<a><slot /></a>' },
        },
      },
    })
    await flushPromises()

    expect(wrapper.find('[data-testid="affiliate-wallet-actions"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="affiliate-tab-withdrawals"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="affiliate-legacy-withdrawals-box"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('Role 3 tenant-isolated end user: never exposes withdrawal CTA, withdrawals tab, or unified owner banner', async () => {
    appStoreState.isTenantIsolated = true
    getAffiliateDetail.mockResolvedValue({
      user_id: 99,
      aff_code: affiliateCode,
      inviter_id: null,
      aff_count: 2,
      aff_quota: 25,
      aff_frozen_quota: 5,
      aff_history_quota: 30,
      effective_rebate_rate_percent: 15,
      wallet_mode: 'affiliate',
      withdrawal_enabled: true,
      has_withdrawal_history: true,
      invitees: [],
    })

    const wrapper = mount(AffiliateView, {
      global: { stubs: { AppLayout: { template: '<main><slot /></main>' }, Icon: true } },
    })
    await flushPromises()

    expect(wrapper.find('[data-testid="affiliate-open-withdraw-btn"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="affiliate-tab-withdrawals"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="affiliate-unified-owner-banner"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="affiliate-kpi-clawback-deducted-note"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="affiliate-transfer-btn"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('Role 1: uses paid_withdrawn with safe fallback and renders calm clawback note only when clawback_deducted > 0', async () => {
    getAffiliateDetail.mockResolvedValue({
      user_id: 1,
      aff_code: affiliateCode,
      inviter_id: null,
      aff_count: 3,
      aff_quota: 45.2,
      aff_frozen_quota: 8.5,
      aff_pending_withdrawal: 0,
      aff_total_withdrawn: 10.84,
      paid_withdrawn: 10.0,
      clawback_deducted: 0.84,
      aff_history_quota: 64.54,
      effective_rebate_rate_percent: 20,
      wallet_mode: 'affiliate',
      withdrawal_enabled: true,
      min_withdrawal_amount: 10,
      has_withdrawal_history: true,
      debt_balance: 0,
      invitees: [],
    })

    const wrapper = mount(AffiliateView, {
      global: {
        stubs: {
          AppLayout: { template: '<main><slot /></main>' },
          Icon: true,
          AffiliateWithdrawalsTab: { template: '<div data-testid="stub-withdrawals-tab">withdrawals</div>' },
        },
      },
    })
    await flushPromises()

    expect(wrapper.find('[data-testid="affiliate-kpi-clawback-deducted-note"]').exists()).toBe(true)
    expect(tMock).toHaveBeenCalledWith('affiliate.stats.totalWithdrawnHint', { amount: '$10.00' })
    expect(tMock).not.toHaveBeenCalledWith('affiliate.stats.totalWithdrawnHint', { amount: '$10.84' })
    expect(tMock).toHaveBeenCalledWith('affiliate.stats.clawbackDeductedHint', { amount: '$0.84' })
    wrapper.unmount()
  })

  it('Role 1: falls back safely to aff_total_withdrawn and hides clawback note when fields are omitted', async () => {
    getAffiliateDetail.mockResolvedValue({
      user_id: 1,
      aff_code: affiliateCode,
      inviter_id: null,
      aff_count: 3,
      aff_quota: 45.2,
      aff_frozen_quota: 8.5,
      aff_pending_withdrawal: 0,
      aff_total_withdrawn: 60.0,
      aff_history_quota: 113.7,
      effective_rebate_rate_percent: 20,
      wallet_mode: 'affiliate',
      withdrawal_enabled: true,
      min_withdrawal_amount: 10,
      has_withdrawal_history: true,
      debt_balance: 0,
      invitees: [],
    })

    const wrapper = mount(AffiliateView, {
      global: {
        stubs: {
          AppLayout: { template: '<main><slot /></main>' },
          Icon: true,
          AffiliateWithdrawalsTab: { template: '<div data-testid="stub-withdrawals-tab">withdrawals</div>' },
        },
      },
    })
    await flushPromises()

    expect(tMock).toHaveBeenCalledWith('affiliate.stats.totalWithdrawnHint', { amount: '$60.00' })
    expect(wrapper.find('[data-testid="affiliate-kpi-clawback-deducted-note"]').exists()).toBe(false)
    wrapper.unmount()
  })
})
