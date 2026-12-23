import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import InvoiceApplyModal from '../InvoiceApplyModal.vue'
import type { PaymentOrder } from '@/types/payment'
import type { RedeemHistoryItem } from '@/api/redeem'

const {
  getOptionsMock,
  previewMock,
  submitMock,
  showSuccessMock,
  showErrorMock,
} = vi.hoisted(() => ({
  getOptionsMock: vi.fn(),
  previewMock: vi.fn(),
  submitMock: vi.fn(),
  showSuccessMock: vi.fn(),
  showErrorMock: vi.fn(),
}))

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string, params?: Record<string, unknown>) =>
      params ? `${key}:${JSON.stringify(params)}` : key,
  }),
}))

vi.mock('@/stores', () => ({
  useAppStore: () => ({
    showSuccess: showSuccessMock,
    showError: showErrorMock,
  }),
}))

vi.mock('@/api/invoice', () => ({
  invoiceAPI: {
    getOptions: getOptionsMock,
    preview: previewMock,
    submit: submitMock,
  },
}))

const BaseDialogStub = {
  name: 'BaseDialog',
  props: ['show', 'title', 'width'],
  emits: ['close'],
  template: '<div v-if="show" data-testid="base-dialog"><slot /><slot name="footer" /></div>',
}

const SelectStub = {
  name: 'Select',
  props: {
    modelValue: [String, Number, Boolean],
    options: { type: Array as () => Array<{ value: string; label: string }>, default: () => [] },
    disabled: Boolean,
  },
  emits: ['update:modelValue', 'change'],
  template:
    '<select :value="modelValue" :disabled="disabled" @change="$emit(\'update:modelValue\', $event.target.value); $emit(\'change\', $event.target.value)"><option v-for="o in options" :key="o.value" :value="o.value">{{ o.label }}</option></select>',
}

const sampleOrders: PaymentOrder[] = [
  {
    id: 101,
    user_id: 7,
    amount: 100,
    pay_amount: 100,
    currency: 'CNY',
    fee_rate: 0,
    payment_type: 'alipay',
    out_trade_no: 'ORD-101',
    status: 'COMPLETED',
    order_type: 'balance',
    created_at: '2026-12-01T00:00:00Z',
    expires_at: '2026-12-01T00:30:00Z',
    refund_amount: 0,
  },
  {
    id: 102,
    user_id: 7,
    amount: 200,
    pay_amount: 200,
    currency: 'CNY',
    fee_rate: 0,
    payment_type: 'wxpay',
    out_trade_no: 'ORD-102',
    status: 'COMPLETED',
    order_type: 'balance',
    created_at: '2026-12-02T00:00:00Z',
    expires_at: '2026-12-02T00:30:00Z',
    refund_amount: 0,
  },
]

const sampleRedeemItems: RedeemHistoryItem[] = [
  {
    id: 9105,
    code: 'DEMO-BALANCE-40',
    type: 'balance',
    value: 40,
    status: 'used',
    used_at: '2026-12-02T00:00:00Z',
    created_at: '2026-12-02T00:00:00Z',
    invoice_eligible: true,
    invoice_amount_cny: 40,
  },
  {
    id: 9102,
    code: 'DEMO-BALANCE-60',
    type: 'balance',
    value: 60,
    status: 'used',
    used_at: '2026-12-03T00:00:00Z',
    created_at: '2026-12-03T00:00:00Z',
    invoice_eligible: true,
    invoice_amount_cny: 60,
  },
]

async function mountModal(orders: PaymentOrder[] = sampleOrders, redeemItems: RedeemHistoryItem[] = []) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/:pathMatch(.*)*', name: 'any', component: { template: '<div />' } }],
  })
  await router.push('/billing')
  await router.isReady()
  const pushSpy = vi.spyOn(router, 'push')

  const wrapper = mount(InvoiceApplyModal, {
    props: {
      show: false,
      orders,
      redeemItems,
    },
    global: {
      plugins: [router],
      stubs: {
        BaseDialog: BaseDialogStub,
        Select: SelectStub,
      },
    },
  })
  return { wrapper, pushSpy }
}

describe('InvoiceApplyModal', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    getOptionsMock.mockReset()
    previewMock.mockReset()
    submitMock.mockReset()
    showSuccessMock.mockReset()
    showErrorMock.mockReset()

    getOptionsMock.mockResolvedValue({
      data: {
        enabled: true,
        upstream_rates: { EXEMPT: 3, '6%': 10 },
        user_rates: { EXEMPT: 4, '6%': 11 },
        tax_rates: {
          default_normal: ['EXEMPT', '6%'],
          default_special: ['6%'],
        },
        surcharge_percent: 1,
        cny_to_balance_rate: 0,
        default_item: '技术服务费',
        min_amount_cny: 10,
        processing_days: '2-3 个工作日',
        available_balance: 100,
        user_balance: 100,
        unsettled_balance: 0,
      },
    })

    previewMock.mockResolvedValue({
      data: {
        order_count: 2,
        invoice_amount_cny: 300,
        credited_amount_total: 300,
        upstream_fee_rate: 3,
        surcharge_fee_rate: 1,
        user_fee_rate: 4,
        cny_to_balance_rate: 1,
        used_override_rate: false,
        fee_amount_cny: 12,
        fee_balance_amount: 12,
        user_balance: 100,
        unsettled_balance: 0,
        available_balance: 100,
        remaining_balance: 88,
        sufficient_balance: true,
      },
    })
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('renders order summary, fee preview, and h-10 rounded-xl control parity', async () => {
    const { wrapper } = await mountModal()
    await wrapper.setProps({ show: true })
    await flushPromises()
    vi.advanceTimersByTime(220)
    await flushPromises()

    expect(getOptionsMock).toHaveBeenCalledTimes(1)
    expect(previewMock).toHaveBeenCalledWith({
      payment_order_ids: [101, 102],
      category: 'normal',
      seller: 'default',
      tax_rate: 'EXEMPT',
    })

    const text = wrapper.text()
    expect(text).toContain('#101')
    expect(text).toContain('#102')
    expect(text).toContain('¥300.00')
    expect(wrapper.get('[data-testid="invoice-fee-rate-row"]').text()).toContain('4%')
    expect(text).not.toContain('3% + 1% =')
    expect(text).not.toContain('（上游 + 平台附加）')
    expect(text).not.toContain('(Upstream + Platform)')
    expect(text).toContain('¥12.00')
    expect(text).toContain('-$12.00')
    expect(text).toContain('$100.00')
    expect(text).toContain('$88.00')

    // Real @nuxt/ui UInput controls and footer UButton CTAs render h-10 rounded-xl parity.
    const inputs = wrapper.findAll('input')
    expect(inputs.length).toBeGreaterThanOrEqual(3)
    for (const input of inputs) {
      expect(input.classes()).toContain('h-10')
      expect(input.classes()).toContain('rounded-xl')
    }
    const footerButtons = wrapper
      .findAll('button')
      .filter((btn) => btn.text().includes('common.cancel') || btn.text().includes('invoice.applyModal.submitBtn'))
    expect(footerButtons).toHaveLength(2)
    for (const btn of footerButtons) {
      expect(btn.classes()).toContain('h-10')
      expect(btn.classes()).toContain('rounded-xl')
    }

    wrapper.unmount()
  })

  it('validates buyer name, special VAT tax ID requirement, and submits normalized payload', async () => {
    submitMock.mockResolvedValue({
      data: {
        invoice: { id: 901, invoice_no: 'INV-901', status: 'PENDING_REVIEW' },
        idempotent_replay: false,
      },
    })

    const { wrapper } = await mountModal()
    await wrapper.setProps({ show: true })
    await flushPromises()
    vi.advanceTimersByTime(220)
    await flushPromises()

    const submitBtn = () =>
      wrapper.findAll('button').find((b) => b.text().includes('invoice.applyModal.submitBtn'))!

    // Empty buyer_name keeps submit disabled.
    expect(submitBtn().attributes('disabled')).toBeDefined()

    const inputs = wrapper.findAll('input')
    await inputs[0].setValue(' 示例科技有限公司 ')
    expect(submitBtn().attributes('disabled')).toBeUndefined()

    // Switching to special invoice forces tax rate to 6% and requires tax ID >= 6 chars.
    const selects = wrapper.findAll('select')
    await selects[0].setValue('special')
    await flushPromises()
    vi.advanceTimersByTime(220)
    await flushPromises()

    expect(previewMock).toHaveBeenLastCalledWith({
      payment_order_ids: [101, 102],
      category: 'special',
      seller: 'default',
      tax_rate: '6%',
    })
    expect(submitBtn().attributes('disabled')).toBeDefined()

    await inputs[1].setValue(' 91310000ma00000001 ')
    expect(submitBtn().attributes('disabled')).toBeUndefined()

    await submitBtn().trigger('click')
    await flushPromises()

    expect(submitMock).toHaveBeenCalledWith(
      expect.objectContaining({
        payment_order_ids: [101, 102],
        buyer_name: '示例科技有限公司',
        buyer_tax_id: '91310000MA00000001',
        category: 'special',
        seller: 'default',
        tax_rate: '6%',
        item_name: '技术服务费',
      }),
    )
    expect(showSuccessMock).toHaveBeenCalled()
    expect(wrapper.emitted('submitted')).toBeTruthy()
    wrapper.unmount()
  })

  it('blocks submission and shows recharge shortcut when balance is insufficient', async () => {
    previewMock.mockResolvedValueOnce({
      data: {
        order_count: 2,
        invoice_amount_cny: 300,
        credited_amount_total: 300,
        upstream_fee_rate: 3,
        surcharge_fee_rate: 1,
        user_fee_rate: 4,
        cny_to_balance_rate: 1,
        used_override_rate: false,
        fee_amount_cny: 12,
        fee_balance_amount: 12,
        user_balance: 5,
        unsettled_balance: 0,
        available_balance: 5,
        remaining_balance: -7,
        sufficient_balance: false,
      },
    })

    const { wrapper, pushSpy } = await mountModal()
    await wrapper.setProps({ show: true })
    await flushPromises()
    vi.advanceTimersByTime(220)
    await flushPromises()

    await wrapper.findAll('input')[0].setValue('余额不足测试公司')
    expect(wrapper.text()).toContain('invoice.applyModal.insufficientBalanceHint')

    const submitBtn = wrapper
      .findAll('button')
      .find((b) => b.text().includes('invoice.applyModal.submitBtn'))!
    expect(submitBtn.attributes('disabled')).toBeDefined()

    const rechargeBtn = wrapper
      .findAll('button')
      .find((b) => b.text().includes('payment.result.backToRecharge'))!
    await rechargeBtn.trigger('click')
    expect(pushSpy).toHaveBeenCalledWith('/purchase')
    wrapper.unmount()
  })

  it('R2: renders redeemItems chips and submits redeem_code_ids with and without payment_order_ids', async () => {
    previewMock.mockResolvedValue({
      data: {
        order_count: 2,
        invoice_amount_cny: 100,
        credited_amount_total: 100,
        upstream_fee_rate: 3,
        surcharge_fee_rate: 1,
        user_fee_rate: 4,
        cny_to_balance_rate: 1,
        used_override_rate: false,
        fee_amount_cny: 4,
        fee_balance_amount: 4,
        user_balance: 100,
        unsettled_balance: 0,
        available_balance: 100,
        remaining_balance: 96,
        sufficient_balance: true,
      },
    })
    submitMock.mockResolvedValue({
      data: {
        invoice: { id: 902, invoice_no: 'INV-902', status: 'PENDING_REVIEW' },
        idempotent_replay: false,
      },
    })

    const { wrapper } = await mountModal([], sampleRedeemItems)
    await wrapper.setProps({ show: true })
    await flushPromises()
    vi.advanceTimersByTime(220)
    await flushPromises()

    const text = wrapper.text()
    expect(text).toContain('DEMO-BALANCE-40')
    expect(text).toContain('DEMO-BALANCE-60')
    expect(text).toContain('invoice.redeemTypes.balance')
    expect(text).toContain('¥100.00')
    expect(previewMock).toHaveBeenCalledWith({
      payment_order_ids: [],
      redeem_code_ids: [9105, 9102],
      category: 'normal',
      seller: 'default',
      tax_rate: 'EXEMPT',
    })

    await wrapper.findAll('input')[0].setValue('兑换开票测试有限公司')
    const submitBtn = wrapper.findAll('button').find((b) => b.text().includes('invoice.applyModal.submitBtn'))!
    await submitBtn.trigger('click')
    await flushPromises()

    expect(submitMock).toHaveBeenCalledWith(
      expect.objectContaining({
        payment_order_ids: [],
        redeem_code_ids: [9105, 9102],
        buyer_name: '兑换开票测试有限公司',
      }),
    )
    wrapper.unmount()
  })

  it('toggles include_fee checkbox to re-preview B+F face value and submits include_fee: true without leaking internal fee splits', async () => {
    previewMock.mockImplementation(async (payload: { include_fee?: boolean }) => ({
      data: {
        order_count: 2,
        base_amount_cny: 300,
        invoice_amount_cny: payload.include_fee ? 312 : 300,
        credited_amount_total: 300,
        include_fee: Boolean(payload.include_fee),
        upstream_fee_rate: 3,
        surcharge_fee_rate: 1,
        user_fee_rate: 4,
        cny_to_balance_rate: 1,
        used_override_rate: false,
        fee_amount_cny: 12,
        fee_balance_amount: 12,
        user_balance: 100,
        unsettled_balance: 0,
        available_balance: 100,
        remaining_balance: 88,
        sufficient_balance: true,
      },
    }))
    submitMock.mockResolvedValue({
      data: {
        invoice: { id: 903, invoice_no: 'INV-903', status: 'PENDING_REVIEW', invoice_amount_cny: 312, base_amount_cny: 300, include_fee: true },
        idempotent_replay: false,
      },
    })

    const { wrapper } = await mountModal()
    await wrapper.setProps({ show: true })
    await flushPromises()
    vi.advanceTimersByTime(220)
    await flushPromises()

    // Defaults to unchecked (false): face amount stays ¥300.00.
    expect(wrapper.get('[data-testid="invoice-merged-amount"]').text()).toContain('¥300.00')
    expect(wrapper.find('[data-testid="invoice-modal-include-fee-badge"]').exists()).toBe(false)

    const checkboxControl = wrapper.get('[data-testid="invoice-include-fee-checkbox"]')
    const checkboxButton = checkboxControl.find('button[role="checkbox"]')
    await (checkboxButton.exists() ? checkboxButton : checkboxControl).trigger('click')
    await flushPromises()
    vi.advanceTimersByTime(220)
    await flushPromises()

    expect(previewMock).toHaveBeenLastCalledWith({
      payment_order_ids: [101, 102],
      category: 'normal',
      seller: 'default',
      tax_rate: 'EXEMPT',
      include_fee: true,
    })

    expect(wrapper.get('[data-testid="invoice-merged-amount"]').text()).toContain('¥312.00')
    expect(wrapper.find('[data-testid="invoice-modal-include-fee-badge"]').exists()).toBe(true)
    const previewRowText = wrapper.get('[data-testid="invoice-amount-preview-row"]').text()
    expect(previewRowText).toContain('¥300.00')
    expect(previewRowText).toContain('¥312.00')
    expect(wrapper.text()).not.toContain('3% + 1%')
    expect(wrapper.text()).not.toContain('upstream')

    await wrapper.findAll('input')[0].setValue('含税开票有限公司')
    const submitBtn = wrapper.findAll('button').find((b) => b.text().includes('invoice.applyModal.submitBtn'))!
    await submitBtn.trigger('click')
    await flushPromises()

    expect(submitMock).toHaveBeenCalledWith(
      expect.objectContaining({
        payment_order_ids: [101, 102],
        buyer_name: '含税开票有限公司',
        include_fee: true,
      }),
    )
    wrapper.unmount()
  })

  it('hides include_fee checkbox when fee_amount_cny is zero', async () => {
    previewMock.mockResolvedValue({
      data: {
        order_count: 2,
        base_amount_cny: 300,
        invoice_amount_cny: 300,
        credited_amount_total: 300,
        include_fee: false,
        upstream_fee_rate: 0,
        surcharge_fee_rate: 0,
        user_fee_rate: 0,
        cny_to_balance_rate: 1,
        used_override_rate: false,
        fee_amount_cny: 0,
        fee_balance_amount: 0,
        user_balance: 100,
        unsettled_balance: 0,
        available_balance: 100,
        remaining_balance: 100,
        sufficient_balance: true,
      },
    })

    const { wrapper } = await mountModal()
    await wrapper.setProps({ show: true })
    await flushPromises()
    vi.advanceTimersByTime(220)
    await flushPromises()

    expect(wrapper.find('[data-testid="invoice-include-fee-checkbox"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('rejects non-alphanumeric or invalid-length tax IDs and shows status-aware toast on auto-approval', async () => {
    submitMock.mockResolvedValue({
      data: {
        invoice: { id: 904, invoice_no: 'INV-904', status: 'QUEUED' },
        idempotent_replay: false,
      },
    })

    const { wrapper } = await mountModal()
    await wrapper.setProps({ show: true })
    await flushPromises()
    vi.advanceTimersByTime(220)
    await flushPromises()

    const inputs = wrapper.findAll('input')
    const submitBtn = () =>
      wrapper.findAll('button').find((b) => b.text().includes('invoice.applyModal.submitBtn'))!

    await inputs[0].setValue('自动审核企业')
    // Non-ASCII / Chinese tax ID must disable submit even on normal invoice.
    await inputs[1].setValue('测试汉字')
    expect(submitBtn().attributes('disabled')).toBeDefined()

    // Valid 18-char tax ID enables submit and auto-approved QUEUED status shows auto-approved toast.
    await inputs[1].setValue('91310000MA00000001')
    expect(submitBtn().attributes('disabled')).toBeUndefined()

    await submitBtn().trigger('click')
    await flushPromises()
    expect(showSuccessMock).toHaveBeenCalledWith('invoice.messages.submitSuccessAutoApproved')

    // Gross-up description before toggling include_fee matches backend I = B / (1 - r) (300 / 0.96 = 312.50, fee 12.50).
    expect(wrapper.text()).toContain('"total":"312.50"')
    expect(wrapper.text()).toContain('"fee":"12.50"')

    // Terminal REJECTED / CANCELLED status on submit must not show false auto-approved success toast.
    showSuccessMock.mockReset()
    submitMock.mockResolvedValueOnce({
      data: {
        invoice: { id: 905, invoice_no: 'INV-905', status: 'REJECTED', reject_reason: '上游拒绝' },
        idempotent_replay: false,
      },
    })
    await submitBtn().trigger('click')
    await flushPromises()
    expect(showSuccessMock).not.toHaveBeenCalled()
    expect(showErrorMock).toHaveBeenCalledWith('上游拒绝')

    showErrorMock.mockReset()
    submitMock.mockResolvedValueOnce({
      data: {
        invoice: { id: 906, invoice_no: 'INV-906', status: 'CANCELLED' },
        idempotent_replay: false,
      },
    })
    await submitBtn().trigger('click')
    await flushPromises()
    expect(showSuccessMock).not.toHaveBeenCalled()
    expect(showErrorMock).toHaveBeenCalledWith('invoice.messages.submitCancelled')
    wrapper.unmount()
  })
})
