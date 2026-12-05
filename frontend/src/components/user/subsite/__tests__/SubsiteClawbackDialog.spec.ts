import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import SubsiteClawbackDialog from '../SubsiteClawbackDialog.vue'

const { apiMock, showSuccessMock, showErrorMock } = vi.hoisted(() => ({
  apiMock: {
    listUsers: vi.fn(),
    getUserClawbackPreview: vi.fn(),
    clawbackUserBonus: vi.fn(),
    clawbackUserBalance: vi.fn(),
  },
  showSuccessMock: vi.fn(),
  showErrorMock: vi.fn(),
}))

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string, params?: Record<string, unknown>) =>
      params && Object.keys(params).length > 0 ? `${key}:${JSON.stringify(params)}` : key,
    te: (key: string) => key.startsWith('subsiteAdmin.errors.'),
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
  id: 910002,
  email: 'sub-user-2@example.test',
  username: 'UserTwo',
  status: 'active' as const,
  balance: 18.2,
  total_spent: 45.8,
  total_recharged: 64,
  allowed_groups: null,
  created_at: '2026-10-01T00:00:00Z',
}

const samplePreview = {
  user_id: 910002,
  user_email: 'sub-user-2@example.test',
  username: 'UserTwo',
  bonus_balance: 12.5,
  user_balance: 18.2,
  unsettled_balance: 2.0,
  available_balance: 16.2,
  owner_net_funded: 10.0,
  max_refundable_clawback: 10.0,
  forfeitable_balance: 6.2,
  max_balance_clawback: 16.2,
  owner_debt_balance: 4.0,
}

function mountDialog(props: Record<string, unknown> = {}) {
  return mount(SubsiteClawbackDialog, {
    props: {
      show: false,
      user: sampleUser,
      ...props,
    },
    global: {
      stubs: {
        BaseDialog: {
          props: ['show', 'title'],
          emits: ['close'],
          template: '<div v-if="show" data-testid="base-dialog"><h3>{{ title }}</h3><slot /><slot name="footer" /></div>',
        },
        Select: {
          props: ['modelValue', 'options', 'loading', 'placeholder'],
          emits: ['update:modelValue', 'search'],
          template: `
            <select
              data-testid="select-stub"
              :value="modelValue ?? ''"
              @change="$emit('update:modelValue', Number($event.target.value))"
            >
              <option v-for="opt in options" :key="opt.value" :value="opt.value">{{ opt.label }}</option>
            </select>
          `,
        },
        Skeleton: { template: '<div class="skeleton-stub" />' },
      },
    },
  })
}

describe('SubsiteClawbackDialog (Two-Tier Main Balance & Bonus Wallet)', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    apiMock.getUserClawbackPreview.mockResolvedValue({ ...samplePreview })
    apiMock.clawbackUserBonus.mockResolvedValue({
      user_id: 910002,
      deducted_amount: 12.5,
      before_balance: 12.5,
      after_balance: 0,
      zero_out: true,
    })
    apiMock.clawbackUserBalance.mockResolvedValue({
      user_id: 910002,
      deducted_amount: 14,
      before_balance: 18.2,
      after_balance: 4.2,
      debt_offset: 4,
      owner_refunded: 6,
      forfeited_amount: 4,
      owner_net_funded_remaining: 0,
      max_refundable_remaining: 0,
      max_deductible_remaining: 2.2,
    })
    apiMock.listUsers.mockResolvedValue({
      items: [sampleUser],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
  })

  afterEach(() => {
    vi.clearAllMocks()
  })

  it('auto-selects main balance when customer has redeem-code balance and zero bonus', async () => {
    apiMock.getUserClawbackPreview.mockResolvedValueOnce({
      ...samplePreview,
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

    const wrapper = mountDialog()
    await wrapper.setProps({ show: true })
    await flushPromises()

    expect(wrapper.get('[data-testid="clawback-channel-balance"]').attributes('aria-pressed')).toBe('true')
    expect(wrapper.get('[data-testid="clawback-max-balance-val"]').text()).toContain('$1.0000')
    expect(wrapper.get('[data-testid="clawback-refundable-val"]').text()).toContain('$1.0000')
    wrapper.unmount()
  })

  it('executes Channel A bonus zero-out cleanly when switched to bonus channel', async () => {
    const wrapper = mountDialog()
    await wrapper.setProps({ show: true })
    await flushPromises()

    await wrapper.get('[data-testid="clawback-channel-bonus"]').trigger('click')
    expect(wrapper.get('[data-testid="clawback-bonus-balance-val"]').text()).toContain('$12.5000')

    await wrapper.get('[data-testid="clawback-zero-out-btn"]').trigger('click')
    expect(wrapper.find('[data-testid="clawback-zero-out-active"]').exists()).toBe(true)

    await wrapper.get('[data-testid="clawback-reason-input"]').setValue('Zero out promo bonus')
    await wrapper.get('#subsite-clawback-form').trigger('submit')
    await flushPromises()

    expect(apiMock.clawbackUserBonus).toHaveBeenCalledWith(
      910002,
      expect.objectContaining({
        zero_out: true,
        reason: 'Zero out promo bonus',
        idempotency_key: expect.any(String),
      }),
    )
    expect(showSuccessMock).toHaveBeenCalledWith(
      expect.stringContaining('subsiteAdmin.users.clawbackSuccessBonus'),
    )
    wrapper.unmount()
  })

  it('shows two-tier split preview (debt + owner refund + non-refundable forfeited) and preserves idempotency_key on STEP_UP_CANCELLED', async () => {
    apiMock.clawbackUserBalance
      .mockRejectedValueOnce({ code: 'STEP_UP_CANCELLED' })
      .mockResolvedValueOnce({
        user_id: 910002,
        deducted_amount: 14,
        before_balance: 18.2,
        after_balance: 4.2,
        debt_offset: 4,
        owner_refunded: 6,
        forfeited_amount: 4,
        owner_net_funded_remaining: 0,
        max_refundable_remaining: 0,
        max_deductible_remaining: 2.2,
      })

    const wrapper = mountDialog()
    await wrapper.setProps({ show: true })
    await flushPromises()

    expect(wrapper.get('[data-testid="clawback-max-balance-val"]').text()).toContain('$16.2000')

    // Exceeding max_balance_clawback (16.2) disables submit
    await wrapper.get('[data-testid="clawback-balance-amount-input"]').setValue('20')
    await wrapper.get('[data-testid="clawback-reason-input"]').setValue('Offline refund')
    expect((wrapper.get('[data-testid="clawback-submit-btn"]').element as HTMLButtonElement).disabled).toBe(true)

    // Set 14 -> refundable 10 (debt 4 + owner 6), forfeited 4 (not returned to owner)
    await wrapper.get('[data-testid="clawback-balance-amount-input"]').setValue('14')
    const previewText = wrapper.get('[data-testid="clawback-debt-preview"]').text()
    expect(previewText).toContain('clawbackDebtPreviewSplit')
    expect(previewText).toContain('$4.00')
    expect(previewText).toContain('$6.00')
    expect((wrapper.get('[data-testid="clawback-submit-btn"]').element as HTMLButtonElement).disabled).toBe(false)

    await wrapper.get('#subsite-clawback-form').trigger('submit')
    await flushPromises()
    expect(showErrorMock).not.toHaveBeenCalled()
    expect(apiMock.clawbackUserBalance).toHaveBeenCalledTimes(1)
    const firstKey = apiMock.clawbackUserBalance.mock.calls[0][1].idempotency_key

    // Retry uses exact same idempotency_key
    await wrapper.get('#subsite-clawback-form').trigger('submit')
    await flushPromises()
    expect(apiMock.clawbackUserBalance).toHaveBeenNthCalledWith(2, 910002, {
      amount: 14,
      zero_out: false,
      reason: 'Offline refund',
      idempotency_key: firstKey,
    })
    expect(showSuccessMock).toHaveBeenCalledWith(
      expect.stringContaining('subsiteAdmin.users.clawbackSuccessBalanceWithForfeit'),
    )
    wrapper.unmount()
  })

  it('supports atomic zero-out on main balance channel', async () => {
    const wrapper = mountDialog()
    await wrapper.setProps({ show: true })
    await flushPromises()

    await wrapper.get('[data-testid="clawback-max-balance-btn"]').trigger('click')
    expect(wrapper.find('[data-testid="clawback-balance-zero-out-active"]').exists()).toBe(true)
    await wrapper.get('[data-testid="clawback-reason-input"]').setValue('Zero out all')
    await wrapper.get('#subsite-clawback-form').trigger('submit')
    await flushPromises()

    expect(apiMock.clawbackUserBalance).toHaveBeenCalledWith(
      910002,
      expect.objectContaining({
        zero_out: true,
        reason: 'Zero out all',
        idempotency_key: expect.any(String),
      }),
    )
    wrapper.unmount()
  })
})
