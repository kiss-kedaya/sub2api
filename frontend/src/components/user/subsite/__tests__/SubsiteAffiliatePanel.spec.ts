import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import DataTable from '@/components/common/DataTable.vue'
import Select from '@/components/common/Select.vue'
import SubsiteAffiliatePanel from '../SubsiteAffiliatePanel.vue'

const {
  getAffiliateConfig,
  updateAffiliateConfig,
  listAffiliateUserRates,
  listAffiliateRecords,
  setUserAffiliateRate,
  deleteUserAffiliateRate,
  batchUpdateAffiliateUserRates,
  showSuccess,
  showError,
  fetchPublicSettings,
} = vi.hoisted(() => ({
  getAffiliateConfig: vi.fn(),
  updateAffiliateConfig: vi.fn(),
  listAffiliateUserRates: vi.fn(),
  listAffiliateRecords: vi.fn(),
  setUserAffiliateRate: vi.fn(),
  deleteUserAffiliateRate: vi.fn(),
  batchUpdateAffiliateUserRates: vi.fn(),
  showSuccess: vi.fn(),
  showError: vi.fn(),
  fetchPublicSettings: vi.fn(),
}))

vi.mock('@/api/subsiteAdmin', () => ({
  subsiteAdminAPI: {
    getAffiliateConfig,
    updateAffiliateConfig,
    listAffiliateUserRates,
    listAffiliateRecords,
    setUserAffiliateRate,
    deleteUserAffiliateRate,
    batchUpdateAffiliateUserRates,
  },
}))

vi.mock('@/stores', () => ({
  useAppStore: () => ({
    showSuccess,
    showError,
    fetchPublicSettings,
  }),
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showSuccess,
    showError,
    fetchPublicSettings,
  }),
}))

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({
    copyToClipboard: vi.fn(),
  }),
}))

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) =>
        params ? `${key}:${JSON.stringify(params)}` : key,
    }),
  }
})

describe('SubsiteAffiliatePanel', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    fetchPublicSettings.mockResolvedValue({})
    getAffiliateConfig.mockResolvedValue({
      enabled: true,
      rate_percent: 8,
      platform_baseline_percent: 3,
      available_commission: 120,
      owner_balance: 50,
    })
    listAffiliateUserRates.mockResolvedValue({
      items: [
        {
          subsite_id: 101,
          user_id: 1001,
          email: 'alice@partner.test',
          username: 'alice',
          status: 'active',
          rate_percent: 15,
          updated_at: '2026-12-01T10:00:00Z',
        },
        {
          subsite_id: 101,
          user_id: 1002,
          email: 'bob@partner.test',
          username: 'bob',
          status: 'active',
          rate_percent: null,
          updated_at: null,
        },
      ],
      total: 2,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    listAffiliateRecords.mockResolvedValue({
      items: [
        {
          id: 901,
          action: 'accrue',
          source_type: 'payment_order',
          status: 'frozen',
          inviter_id: 1001,
          inviter_email: 'alice@partner.test',
          inviter_username: 'alice',
          invitee_id: 1002,
          invitee_email: 'bob@partner.test',
          invitee_username: 'bob',
          principal_amount: 100,
          rebate_amount: 8,
          platform_amount: 3,
          subsite_owner_excess_amount: 5,
          owner_commission_deducted: 3.5,
          owner_balance_deducted: 1.5,
          frozen_until: '2026-12-22T10:00:00Z',
          created_at: '2026-12-16T10:00:00Z',
        },
        {
          id: 902,
          action: 'refund_reversal',
          source_type: 'adjustment',
          status: 'reversed',
          inviter_id: 1001,
          inviter_email: 'alice@partner.test',
          inviter_username: 'alice',
          invitee_id: 1002,
          invitee_email: 'bob@partner.test',
          invitee_username: 'bob',
          principal_amount: null,
          rebate_amount: -2.4,
          platform_amount: -0.9,
          subsite_owner_excess_amount: -1.5,
          owner_commission_deducted: -1.5,
          owner_balance_deducted: 0,
          frozen_until: null,
          created_at: '2026-12-15T10:00:00Z',
        },
      ],
      total: 2,
      page: 1,
      page_size: 20,
      pages: 1,
      summary: {
        total_accrued: 8,
        total_reversed: 2.4,
        platform_amount: 2.1,
        subsite_owner_excess_amount: 3.5,
        owner_commission_deducted: 2,
        owner_balance_deducted: 1.5,
      },
    })
  })

  function mountPanel() {
    return mount(SubsiteAffiliatePanel, {
      global: {
        stubs: {
          BaseDialog: {
            props: ['show', 'title'],
            template: '<div v-if="show" data-testid="base-dialog"><slot /><slot name="footer" /></div>',
          },
          ConfirmDialog: {
            props: ['show', 'title', 'message'],
            emits: ['confirm', 'cancel'],
            template: '<div v-if="show" data-testid="confirm-dialog"><button data-testid="confirm-ok" @click="$emit(\'confirm\')">ok</button></div>',
          },
        },
      },
    })
  }

  it('loads config and downstream user rates, updates switch and rate, and refreshes public settings', async () => {
    updateAffiliateConfig.mockResolvedValueOnce({
      enabled: false,
      rate_percent: 12,
      platform_baseline_percent: 3,
      available_commission: 120,
      owner_balance: 50,
    })

    const wrapper = mountPanel()
    await (wrapper.vm as unknown as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()

    expect(wrapper.find('[data-testid="affiliate-disabled-notice"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="affiliate-excess-badge"]').text()).toContain('"excess":5')
    expect(wrapper.get('[data-testid="affiliate-user-effective-rate-1001"]').text()).toContain('15%')
    expect(wrapper.get('[data-testid="affiliate-user-effective-rate-1002"]').text()).toContain('8%')

    // Toggle switch off, change rate to 12%, and submit
    const switchEl = wrapper.get('[data-testid="affiliate-enabled-switch"]')
    await switchEl.trigger('click')
    const rateInput = wrapper.get('[data-testid="affiliate-rate-input"]')
    await rateInput.setValue('12')
    await wrapper.get('[data-testid="affiliate-config-form"]').trigger('submit.prevent')
    await flushPromises()

    expect(updateAffiliateConfig).toHaveBeenCalledWith({
      enabled: false,
      rate_percent: 12,
    })
    expect(fetchPublicSettings).toHaveBeenCalledWith(true)
    expect(wrapper.find('[data-testid="affiliate-disabled-notice"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="affiliate-user-effective-rate-1001"]').text()).toContain(
      'subsiteAdmin.affiliate.pausedRateBadge',
    )
    wrapper.unmount()
  })

  it('allows setting and clearing per-user custom invite rebate overrides', async () => {
    setUserAffiliateRate.mockResolvedValueOnce({
      subsite_id: 101,
      user_id: 1002,
      rate_percent: 18,
    })
    deleteUserAffiliateRate.mockResolvedValueOnce({ message: 'deleted' })

    const wrapper = mountPanel()
    await (wrapper.vm as unknown as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()

    await wrapper.get('[data-testid="affiliate-set-user-rate-1002"]').trigger('click')
    await wrapper.get('[data-testid="affiliate-user-rate-dialog-input"]').setValue('18')
    await wrapper.get('#subsite-affiliate-user-form').trigger('submit.prevent')
    await flushPromises()

    expect(setUserAffiliateRate).toHaveBeenCalledWith(1002, 18)

    await wrapper.get('[data-testid="affiliate-clear-user-rate-1001"]').trigger('click')
    await wrapper.get('[data-testid="confirm-ok"]').trigger('click')
    await flushPromises()

    expect(deleteUserAffiliateRate).toHaveBeenCalledWith(1001)
    wrapper.unmount()
  })

  it('surfaces owner spendable/frozen balance, freeze hours, platform-disabled banner, debt downgrade, and zero-liquidity warnings', async () => {
    getAffiliateConfig.mockResolvedValueOnce({
      enabled: true,
      platform_affiliate_enabled: false,
      rate_percent: 10,
      platform_baseline_percent: 3,
      rebate_freeze_hours: 168,
      available_commission: 0,
      debt_balance: 12.5,
      owner_balance: 30,
      owner_frozen_balance: 25,
      owner_spendable_balance: 5,
    })

    const wrapper = mountPanel()
    await (wrapper.vm as unknown as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()

    expect(wrapper.find('[data-testid="affiliate-platform-disabled-notice"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="affiliate-freeze-hours-badge"]').text()).toContain('"hours":168')
    expect(wrapper.get('[data-testid="affiliate-owner-spendable-balance"]').text()).toBe('$5.00')
    expect(wrapper.get('[data-testid="affiliate-owner-frozen-hint"]').text()).toContain('$25.00')
    expect(wrapper.get('[data-testid="affiliate-debt-block-alert"]').text()).toContain('$12.50')
    expect(wrapper.find('[data-testid="affiliate-liquidity-warning"]').exists()).toBe(false)

    // Per-user override dialog shows live split + 0% pause note
    await wrapper.get('[data-testid="affiliate-set-user-rate-1002"]').trigger('click')
    await wrapper.get('[data-testid="affiliate-user-rate-dialog-input"]').setValue('15')
    expect(wrapper.get('[data-testid="affiliate-dialog-excess-badge"]').text()).toContain('"excess":12')
    await wrapper.get('[data-testid="affiliate-user-rate-dialog-input"]').setValue('0')
    expect(wrapper.text()).toContain('subsiteAdmin.affiliate.zeroRatePauseNote')
    wrapper.unmount()

    // Zero liquidity without debt triggers warning alert when excess > 0
    getAffiliateConfig.mockResolvedValueOnce({
      enabled: true,
      platform_affiliate_enabled: true,
      rate_percent: 8,
      platform_baseline_percent: 3,
      rebate_freeze_hours: 72,
      available_commission: 0,
      debt_balance: 0,
      owner_balance: 10,
      owner_frozen_balance: 10,
      owner_spendable_balance: 0,
    })
    const wrapper2 = mountPanel()
    await (wrapper2.vm as unknown as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()
    expect(wrapper2.find('[data-testid="affiliate-debt-block-alert"]').exists()).toBe(false)
    expect(wrapper2.find('[data-testid="affiliate-liquidity-warning"]').exists()).toBe(true)
    wrapper2.unmount()
  })

  it('rejects empty batch rate input without converting to 0 while allowing explicit 0%', async () => {
    batchUpdateAffiliateUserRates.mockResolvedValueOnce({
      total: 2,
      success_count: 2,
      failed_count: 0,
      success_ids: [1001, 1002],
      failed_ids: [],
    })

    const wrapper = mountPanel()
    await (wrapper.vm as unknown as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()

    wrapper.findComponent(DataTable).vm.$emit('update:selectedKeys', [1001, 1002])
    await flushPromises()

    await wrapper.get('[data-testid="affiliate-batch-set-rate-btn"]').trigger('click')
    await flushPromises()

    // Empty input must fail validation instead of converting '' to 0
    await wrapper.get('#subsite-affiliate-batch-rate-form').trigger('submit.prevent')
    await flushPromises()
    expect(showError).toHaveBeenCalledWith('subsiteAdmin.affiliate.invalidRate')
    expect(batchUpdateAffiliateUserRates).not.toHaveBeenCalled()

    // Whitespace-only input must also fail validation
    showError.mockClear()
    await wrapper.get('[data-testid="affiliate-batch-rate-input"]').setValue('   ')
    await wrapper.get('#subsite-affiliate-batch-rate-form').trigger('submit.prevent')
    await flushPromises()
    expect(showError).toHaveBeenCalledWith('subsiteAdmin.affiliate.invalidRate')
    expect(batchUpdateAffiliateUserRates).not.toHaveBeenCalled()

    // Explicit '0' remains valid and submits rate_percent: 0
    showError.mockClear()
    await wrapper.get('[data-testid="affiliate-batch-rate-input"]').setValue('0')
    await wrapper.get('#subsite-affiliate-batch-rate-form').trigger('submit.prevent')
    await flushPromises()
    expect(showError).not.toHaveBeenCalled()
    expect(batchUpdateAffiliateUserRates).toHaveBeenCalledWith({
      user_ids: [1001, 1002],
      action: 'set',
      rate_percent: 0,
    })
    wrapper.unmount()
  })

  it('switches to subsite rebate details tab and renders summary, funding split, signed reversals, and refresh', async () => {
    const wrapper = mountPanel()
    await (wrapper.vm as unknown as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()

    expect(listAffiliateRecords).toHaveBeenCalledTimes(1)
    await wrapper.get('[data-testid="subsite-affiliate-tab-records"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="subsite-affiliate-records-panel"]').exists()).toBe(true)
    const summary = wrapper.get('[data-testid="subsite-affiliate-records-summary"]').text()
    expect(summary).toContain('$8.00')
    expect(summary).toContain('$2.10')
    expect(summary).toContain('$3.50')
    expect(summary).toContain('$2.40')

    // Verify signed amounts and platform/owner split render without double negation
    const panelText = wrapper.get('[data-testid="subsite-affiliate-records-panel"]').text()
    expect(panelText).toContain('+$8.00')
    expect(panelText).toContain('-$2.40')
    expect(panelText).toContain('-$0.90')
    expect(panelText).toContain('-$1.50')
    expect(panelText).not.toContain('$-')
    expect(panelText).not.toContain('--$')
    expect(panelText).toContain('subsiteAdmin.affiliate.records.frozenUntilShort')

    // Trigger refresh button
    await wrapper.get('[data-testid="subsite-affiliate-records-refresh"]').trigger('click')
    await flushPromises()
    expect(listAffiliateRecords).toHaveBeenCalledTimes(2)
    wrapper.unmount()
  })

  it('keeps cold <180ms subsite records load quiet without flashing empty state and uses break-words on summary amounts', async () => {
    vi.useFakeTimers()
    let wrapper: ReturnType<typeof mount> | null = null
    try {
      listAffiliateRecords.mockImplementationOnce(() => new Promise(() => {}))
      wrapper = mountPanel()
      void (wrapper.vm as unknown as { ensureLoaded: () => Promise<void> }).ensureLoaded()
      await flushPromises()

      await wrapper.get('[data-testid="subsite-affiliate-tab-records"]').trigger('click')
      await flushPromises()

      expect(wrapper.find('[data-testid="subsite-affiliate-records-pending"]').exists()).toBe(true)
      expect(wrapper.find('[data-testid="subsite-affiliate-records-table"]').exists()).toBe(false)

      await vi.advanceTimersByTimeAsync(180)
      await flushPromises()
      expect(wrapper.find('[data-testid="subsite-affiliate-records-pending"]').exists()).toBe(false)
      expect(wrapper.find('[data-testid="subsite-affiliate-records-table"]').exists()).toBe(true)
    } finally {
      wrapper?.unmount()
      vi.useRealTimers()
    }
  })

  it('preserves rows with inline error on same-query refresh failure and clears stale rows on filter-change failure', async () => {
    const wrapper = mountPanel()
    await (wrapper.vm as unknown as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()

    await wrapper.get('[data-testid="subsite-affiliate-tab-records"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="subsite-affiliate-records-table"]').exists()).toBe(true)

    // Same-query refresh fails -> keeps existing table + shows persistent inline error alert
    listAffiliateRecords.mockRejectedValueOnce(new Error('refresh boom'))
    await wrapper.get('[data-testid="subsite-affiliate-records-refresh"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="subsite-affiliate-records-error"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="subsite-affiliate-records-table"]').exists()).toBe(true)

    // Filter change fails -> clears stale rows & summary + shows error alert
    listAffiliateRecords.mockRejectedValueOnce(new Error('filter boom'))
    const selects = wrapper.findAllComponents(Select)
    selects[0].vm.$emit('update:modelValue', 'refund_reversal')
    selects[0].vm.$emit('change', 'refund_reversal')
    await flushPromises()
    expect(wrapper.find('[data-testid="subsite-affiliate-records-error"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="subsite-affiliate-records-table"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="subsite-affiliate-records-summary"]').exists()).toBe(false)

    wrapper.unmount()
  })

  it('wraps monetary summary values instead of truncating them on narrow viewports', async () => {
    const wrapper = mountPanel()
    await (wrapper.vm as unknown as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()

    const spendable = wrapper.get('[data-testid="affiliate-owner-spendable-balance"]')
    expect(spendable.classes()).toContain('whitespace-normal')
    expect(spendable.classes()).toContain('break-words')
    expect(spendable.classes()).not.toContain('truncate')
    wrapper.unmount()
  })
})
