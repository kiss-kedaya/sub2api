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
  max_balance_clawback: 10.0,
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

describe('SubsiteClawbackDialog (Channels A & B)', () => {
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
      deducted_amount: 7,
      before_balance: 18.2,
      after_balance: 11.2,
      debt_offset: 4,
      owner_refunded: 3,
      owner_net_funded_remaining: 3,
      max_deductible_remaining: 3,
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

  it('loads preview on open and executes Channel A zero-out & custom bonus clawback', async () => {
    const wrapper = mountDialog()
    await wrapper.setProps({ show: true })
    await flushPromises()

    expect(apiMock.getUserClawbackPreview).toHaveBeenCalledWith(910002)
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
    expect(wrapper.emitted('completed')?.[0]?.[0]).toEqual({
      channel: 'bonus',
      userId: 910002,
      deductedAmount: 12.5,
    })
    wrapper.unmount()
  })

  it('enforces Channel B cap, previews debt offset vs owner refund, and preserves idempotency_key on STEP_UP_CANCELLED', async () => {
    apiMock.clawbackUserBalance
      .mockRejectedValueOnce({ code: 'STEP_UP_CANCELLED' })
      .mockResolvedValueOnce({
        user_id: 910002,
        deducted_amount: 7,
        before_balance: 18.2,
        after_balance: 11.2,
        debt_offset: 4,
        owner_refunded: 3,
        owner_net_funded_remaining: 3,
        max_deductible_remaining: 3,
      })

    const wrapper = mountDialog()
    await wrapper.setProps({ show: true })
    await flushPromises()

    await wrapper.get('[data-testid="clawback-channel-balance"]').trigger('click')
    expect(wrapper.get('[data-testid="clawback-max-balance-val"]').text()).toContain('$10.0000')

    // Exceeding max_balance_clawback (10) disables submit
    await wrapper.get('[data-testid="clawback-balance-amount-input"]').setValue('15')
    await wrapper.get('[data-testid="clawback-reason-input"]').setValue('Offline refund')
    expect((wrapper.get('[data-testid="clawback-submit-btn"]').element as HTMLButtonElement).disabled).toBe(true)

    // Set 7 -> debt_offset = 4, owner_refunded = 3
    await wrapper.get('[data-testid="clawback-balance-amount-input"]').setValue('7')
    const previewText = wrapper.get('[data-testid="clawback-debt-preview"]').text()
    expect(previewText).toContain('$4.00')
    expect(previewText).toContain('$3.00')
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
      amount: 7,
      reason: 'Offline refund',
      idempotency_key: firstKey,
    })
    expect(showSuccessMock).toHaveBeenCalledWith(
      expect.stringContaining('subsiteAdmin.users.clawbackSuccessBalance'),
    )
    wrapper.unmount()
  })

  it('supports selecting customer when opened from Finance without preselected user and shows empty cap alert', async () => {
    apiMock.getUserClawbackPreview.mockResolvedValueOnce({
      ...samplePreview,
      bonus_balance: 0,
      owner_net_funded: 0,
      max_balance_clawback: 0,
    })

    const wrapper = mountDialog({ user: null })
    await wrapper.setProps({ show: true })
    await flushPromises()

    expect(apiMock.listUsers).toHaveBeenCalledWith({ page: 1, page_size: 20 })
    expect(apiMock.getUserClawbackPreview).toHaveBeenCalledWith(910002)
    expect(wrapper.find('[data-testid="clawback-empty-bonus"]').exists()).toBe(true)

    await wrapper.get('[data-testid="clawback-channel-balance"]').trigger('click')
    expect(wrapper.get('[data-testid="clawback-empty-balance"]').text()).toContain(
      'subsiteAdmin.users.clawbackEmptyBalanceNoFunded',
    )
    expect((wrapper.get('[data-testid="clawback-submit-btn"]').element as HTMLButtonElement).disabled).toBe(true)
    wrapper.unmount()
  })

  it('reuses the same idempotency_key when returning to an unchanged draft across tab switches, and rotates on edits or after success', async () => {
    apiMock.clawbackUserBalance
      .mockRejectedValueOnce(new Error('network timeout'))
      .mockResolvedValueOnce({
        user_id: 910002,
        deducted_amount: 10,
        before_balance: 18.2,
        after_balance: 8.2,
        debt_offset: 4,
        owner_refunded: 6,
        owner_net_funded_remaining: 0,
        max_deductible_remaining: 0,
      })
      .mockRejectedValueOnce(new Error('second draft timeout'))
      .mockResolvedValueOnce({
        user_id: 910002,
        deducted_amount: 8,
        before_balance: 18.2,
        after_balance: 10.2,
        debt_offset: 4,
        owner_refunded: 4,
        owner_net_funded_remaining: 2,
        max_deductible_remaining: 2,
      })

    const wrapper = mountDialog()
    await wrapper.setProps({ show: true })
    await flushPromises()

    await wrapper.get('[data-testid="clawback-channel-balance"]').trigger('click')
    await wrapper.get('[data-testid="clawback-balance-amount-input"]').setValue('10')
    await wrapper.get('[data-testid="clawback-reason-input"]').setValue('Lost response retry')

    // First attempt fails (response lost after backend commit)
    await wrapper.get('#subsite-clawback-form').trigger('submit')
    await flushPromises()
    expect(apiMock.clawbackUserBalance).toHaveBeenCalledTimes(1)
    const firstKey = apiMock.clawbackUserBalance.mock.calls[0][1].idempotency_key

    // Switch to Bonus tab and back to Balance tab without changing draft
    await wrapper.get('[data-testid="clawback-channel-bonus"]').trigger('click')
    await wrapper.get('[data-testid="clawback-channel-balance"]').trigger('click')

    // Retry unchanged $10 draft must keep exact same idempotency_key
    await wrapper.get('#subsite-clawback-form').trigger('submit')
    await flushPromises()
    expect(apiMock.clawbackUserBalance).toHaveBeenCalledTimes(2)
    expect(apiMock.clawbackUserBalance.mock.calls[1][1]).toEqual({
      amount: 10,
      reason: 'Lost response retry',
      idempotency_key: firstKey,
    })

    // Reopen dialog for a genuinely new operation with identical amount/reason -> fresh key
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    await flushPromises()

    await wrapper.get('[data-testid="clawback-channel-balance"]').trigger('click')
    await wrapper.get('[data-testid="clawback-balance-amount-input"]').setValue('10')
    await wrapper.get('[data-testid="clawback-reason-input"]').setValue('Lost response retry')
    await wrapper.get('#subsite-clawback-form').trigger('submit')
    await flushPromises()
    const freshAfterSuccessKey = apiMock.clawbackUserBalance.mock.calls[2][1].idempotency_key
    expect(freshAfterSuccessKey).not.toBe(firstKey)

    // Editing amount generates a brand new idempotency_key
    await wrapper.get('[data-testid="clawback-balance-amount-input"]').setValue('8')
    await wrapper.get('#subsite-clawback-form').trigger('submit')
    await flushPromises()
    const editedDraftKey = apiMock.clawbackUserBalance.mock.calls[3][1].idempotency_key
    expect(editedDraftKey).not.toBe(freshAfterSuccessKey)
    expect(editedDraftKey).not.toBe(firstKey)
    wrapper.unmount()
  })
})
