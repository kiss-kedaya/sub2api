import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import SubsiteDisableUserDialog from '../SubsiteDisableUserDialog.vue'
import SubsiteBalanceFreezeDialog from '../SubsiteBalanceFreezeDialog.vue'

const { apiMock, showSuccessMock, showErrorMock } = vi.hoisted(() => ({
  apiMock: {
    getUserClawbackPreview: vi.fn(),
    updateUserStatus: vi.fn(),
    disableUserAndReclaim: vi.fn(),
    updateUserBalanceDisabled: vi.fn(),
    batchUpdateUsers: vi.fn(),
  },
  showSuccessMock: vi.fn(),
  showErrorMock: vi.fn(),
}))

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string, params?: Record<string, unknown>) =>
      params && Object.keys(params).length > 0 ? `${key}:${JSON.stringify(params)}` : key,
  }),
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showSuccess: showSuccessMock,
    showError: showErrorMock,
  }),
}))

vi.mock('@/api/subsiteAdmin', () => ({
  subsiteAdminAPI: apiMock,
}))

const sampleUser = {
  id: 910003,
  email: 'card-user@example.test',
  username: 'CardUser',
  status: 'active' as const,
  balance_disabled: false,
  balance: 1.0,
  owner_net_funded: 1.0,
  max_refundable_clawback: 1.0,
  max_balance_clawback: 1.0,
  total_spent: 0,
  total_recharged: 1.0,
  allowed_groups: null,
  created_at: '2026-12-01T00:00:00Z',
}

const dialogStub = {
  props: ['show', 'title'],
  emits: ['close'],
  template: '<div v-if="show" data-testid="base-dialog"><h3>{{ title }}</h3><slot /><slot name="footer" /></div>',
}

describe('SubsiteDisableUserDialog & SubsiteBalanceFreezeDialog', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    apiMock.getUserClawbackPreview.mockResolvedValue({
      user_id: 910003,
      bonus_balance: 0,
      user_balance: 1.0,
      unsettled_balance: 0,
      available_balance: 1.0,
      owner_net_funded: 1.0,
      max_refundable_clawback: 1.0,
      forfeitable_balance: 0,
      max_balance_clawback: 1.0,
      owner_debt_balance: 0,
    })
    apiMock.disableUserAndReclaim.mockResolvedValue({
      user_id: 910003,
      status: 'disabled',
      reclaim_mode: 'owner_funded',
      balance_deducted: 1.0,
      before_balance: 1.0,
      after_balance: 0,
      bonus_deducted: 0,
      before_bonus_balance: 0,
      after_bonus_balance: 0,
      debt_offset: 0,
      owner_refunded: 1.0,
      forfeited_amount: 0,
    })
    apiMock.updateUserBalanceDisabled.mockResolvedValue({
      ...sampleUser,
      balance_disabled: true,
    })
    apiMock.batchUpdateUsers.mockResolvedValue({
      total: 2,
      success_count: 2,
      failed_count: 0,
      success_ids: [910001, 910003],
      failed_ids: [],
      reclaimed_balance: 101,
      owner_refunded: 101,
      forfeited_amount: 0,
    })
  })

  it('auto-selects owner_funded reclaim for a card-code user and executes atomic disable+reclaim', async () => {
    const wrapper = mount(SubsiteDisableUserDialog, {
      props: { show: false, user: sampleUser },
      global: { stubs: { BaseDialog: dialogStub, Skeleton: { template: '<div />' } } },
    })
    await wrapper.setProps({ show: true })
    await flushPromises()

    expect(wrapper.get('[data-testid="disable-reclaim-mode-owner_funded"]').attributes('aria-pressed')).toBe('true')
    expect((wrapper.get('[data-testid="disable-reclaim-submit-btn"]').element as HTMLButtonElement).disabled).toBe(true)

    await wrapper.get('[data-testid="disable-reclaim-reason-input"]').setValue('Customer refunded redeem code')
    expect((wrapper.get('[data-testid="disable-reclaim-submit-btn"]').element as HTMLButtonElement).disabled).toBe(false)

    await wrapper.get('#subsite-disable-reclaim-form').trigger('submit')
    await flushPromises()

    expect(apiMock.disableUserAndReclaim).toHaveBeenCalledWith(
      910003,
      expect.objectContaining({
        reclaim_mode: 'owner_funded',
        reason: 'Customer refunded redeem code',
        idempotency_key: expect.any(String),
      }),
    )
    expect(showSuccessMock).toHaveBeenCalledWith(expect.stringContaining('disableReclaimSuccessWithReclaim'))
    wrapper.unmount()
  })

  it('preserves explicit operator reclaim policy when preview resolves late', async () => {
    let resolvePreview!: (value: unknown) => void
    apiMock.getUserClawbackPreview.mockReturnValueOnce(
      new Promise((resolve) => {
        resolvePreview = resolve
      }),
    )

    const wrapper = mount(SubsiteDisableUserDialog, {
      props: { show: false, user: sampleUser },
      global: { stubs: { BaseDialog: dialogStub, Skeleton: { template: '<div />' } } },
    })
    await wrapper.setProps({ show: true })
    // Operator explicitly chooses 'none' before preview completes
    await wrapper.get('[data-testid="disable-reclaim-mode-none"]').trigger('click')
    resolvePreview({
      user_id: 910003,
      bonus_balance: 0,
      user_balance: 1.0,
      unsettled_balance: 0,
      available_balance: 1.0,
      owner_net_funded: 1.0,
      max_refundable_clawback: 1.0,
      forfeitable_balance: 0,
      max_balance_clawback: 1.0,
      owner_debt_balance: 0,
    })
    await flushPromises()

    expect(wrapper.get('[data-testid="disable-reclaim-mode-none"]').attributes('aria-pressed')).toBe('true')
    wrapper.unmount()
  })

  it('supports batch balance freeze and single balance freeze', async () => {
    const single = mount(SubsiteBalanceFreezeDialog, {
      props: { show: true, user: sampleUser, targetDisabled: true },
      global: { stubs: { BaseDialog: dialogStub } },
    })
    await single.get('[data-testid="balance-freeze-reason-input"]').setValue('Risk hold')
    await single.get('#subsite-balance-freeze-form').trigger('submit')
    await flushPromises()

    expect(apiMock.updateUserBalanceDisabled).toHaveBeenCalledWith(910003, true, 'Risk hold')
    single.unmount()

    const batch = mount(SubsiteBalanceFreezeDialog, {
      props: { show: true, user: null, selectedIds: [910001, 910003], targetDisabled: true },
      global: { stubs: { BaseDialog: dialogStub } },
    })
    await batch.get('#subsite-balance-freeze-form').trigger('submit')
    await flushPromises()

    expect(apiMock.batchUpdateUsers).toHaveBeenCalledWith({
      ids: [910001, 910003],
      action: 'disable_balance',
    })
    batch.unmount()
  })

  it('keeps owner_funded limited to Tier 1a and shows online reclaimable note under all_available when switch is enabled', async () => {
    apiMock.getUserClawbackPreview.mockResolvedValueOnce({
      user_id: 910003,
      bonus_balance: 0,
      user_balance: 35,
      unsettled_balance: 0,
      available_balance: 35,
      owner_net_funded: 10,
      allow_online_balance_clawback: true,
      online_reclaimable_balance: 20,
      max_refundable_clawback: 30,
      forfeitable_balance: 5,
      max_balance_clawback: 35,
      owner_debt_balance: 0,
    })

    const wrapper = mount(SubsiteDisableUserDialog, {
      props: { show: false, user: sampleUser },
      global: { stubs: { BaseDialog: dialogStub, Skeleton: { template: '<div />' } } },
    })
    await wrapper.setProps({ show: true })
    await flushPromises()

    // owner_funded strictly shows Tier 1a ($10.00) and NO online reclaim note
    expect(wrapper.get('[data-testid="disable-reclaim-mode-owner_funded"]').attributes('aria-pressed')).toBe('true')
    const ownerSummary = wrapper.get('[data-testid="disable-reclaim-preview-summary"]').text()
    expect(ownerSummary).toContain('$10.00')
    expect(wrapper.find('[data-testid="disable-reclaim-preview-online"]').exists()).toBe(false)

    // all_available unlocks Tier 1a ($10) + Tier 1b ($20) = $30 refundable + $5 forfeited
    await wrapper.get('[data-testid="disable-reclaim-mode-all_available"]').trigger('click')
    const allSummary = wrapper.get('[data-testid="disable-reclaim-preview-summary"]').text()
    expect(allSummary).toContain('$30.00')
    expect(allSummary).toContain('$5.00')
    expect(wrapper.get('[data-testid="disable-reclaim-preview-online"]').text()).toContain('$20.00')
    wrapper.unmount()
  })
})
