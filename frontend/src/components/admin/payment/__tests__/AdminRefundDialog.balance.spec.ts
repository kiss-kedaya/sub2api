import { afterEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, mount } from '@vue/test-utils'
import type { PaymentOrder } from '@/types/payment'
import AdminRefundDialog from '../AdminRefundDialog.vue'

vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
enableAutoUnmount(afterEach)

async function openRefund(overrides: Partial<PaymentOrder> = {}) {
  const order: PaymentOrder = {
    id: 1, user_id: 10, amount: 100, pay_amount: 100, fee_rate: 0,
    payment_type: 'stripe', out_trade_no: 'order-1', status: 'COMPLETED',
    order_type: 'balance', created_at: '2026-09-01', expires_at: '2026-09-02',
    refund_amount: 0, ...overrides
  }
  const wrapper = mount(AdminRefundDialog, {
    props: { show: false, order, userBalance: 50 },
    global: { stubs: { BaseDialog: { template: '<div><slot /><slot name="footer" /></div>' } } }
  })
  await wrapper.setProps({ show: true })
  return wrapper
}

const warning = 'payment.admin.insufficientBalance'

describe('refund balance warning', () => {
  it('compares the available balance with the edited refund amount', async () => {
    const wrapper = await openRefund()
    expect(wrapper.text()).toContain(warning)
    await wrapper.get('input[type="number"]').setValue('20')
    expect(wrapper.text()).not.toContain(warning)
    await wrapper.get('input[type="number"]').setValue('75')
    expect(wrapper.text()).toContain(warning)
  })

  it('does not warn when the balance exactly covers the refund', async () => {
    const wrapper = await openRefund()
    await wrapper.get('input[type="number"]').setValue('50')
    expect(wrapper.text()).not.toContain(warning)
  })

  it('uses the remaining amount for an already partially refunded order', async () => {
    const wrapper = await openRefund({ status: 'PARTIALLY_REFUNDED', refund_amount: 80 })
    expect((wrapper.get('input[type="number"]').element as HTMLInputElement).value).toBe('20')
    expect(wrapper.text()).not.toContain(warning)
  })

  it('keeps the warning hidden when balance deduction is disabled', async () => {
    const wrapper = await openRefund()
    // Nuxt UI checkbox (button role="checkbox"): a click unchecks it.
    expect(wrapper.get('#deduct-balance').attributes('aria-checked')).toBe('true')
    await wrapper.get('#deduct-balance').trigger('click')
    expect(wrapper.get('#deduct-balance').attributes('aria-checked')).toBe('false')
    expect(wrapper.text()).not.toContain(warning)
  })

  it('locks deduct_balance to true and displays clawbackNote when allowSkipDeduct is false', async () => {
    const order: PaymentOrder = {
      id: 2, user_id: 11, amount: 50, pay_amount: 50, fee_rate: 0,
      payment_type: 'stripe', out_trade_no: 'order-2', status: 'COMPLETED',
      order_type: 'balance', created_at: '2026-09-01', expires_at: '2026-09-02',
      refund_amount: 0,
    }
    const wrapper = mount(AdminRefundDialog, {
      props: {
        show: false,
        order,
        userBalance: 80,
        allowSkipDeduct: false,
        clawbackNote: 'Clawback applies proportionally',
      },
      global: { stubs: { BaseDialog: { template: '<div><slot /><slot name="footer" /></div>' } } },
    })
    await wrapper.setProps({ show: true })
    expect(wrapper.get('[data-testid="refund-clawback-note"]').text()).toContain('Clawback applies proportionally')
    expect(wrapper.get('#deduct-balance').attributes('aria-checked')).toBe('true')
    expect(wrapper.get('#deduct-balance').attributes('disabled')).toBeDefined()
    await wrapper.get('#deduct-balance').trigger('click')
    expect(wrapper.get('#deduct-balance').attributes('aria-checked')).toBe('true')
    await wrapper.get('textarea').setValue('Customer request')
    await wrapper.get('#refund-form').trigger('submit')
    expect(wrapper.emitted('confirm')?.[0]?.[0]).toMatchObject({
      amount: 50,
      reason: 'Customer request',
      deduct_balance: true,
      force: false,
    })
  })

  it('hides force-refund and blocks submission when allowForce is false and balance is insufficient or requireForce is true', async () => {
    const order: PaymentOrder = {
      id: 3, user_id: 12, amount: 25, pay_amount: 25, fee_rate: 0,
      payment_type: 'stripe', out_trade_no: 'order-3', status: 'COMPLETED',
      order_type: 'balance', created_at: '2026-09-01', expires_at: '2026-09-02',
      refund_amount: 0,
    }
    const wrapper = mount(AdminRefundDialog, {
      props: {
        show: false,
        order,
        userBalance: 18.2,
        requireForce: true,
        allowSkipDeduct: false,
        allowForce: false,
      },
      global: { stubs: { BaseDialog: { template: '<div><slot /><slot name="footer" /></div>' } } },
    })
    await wrapper.setProps({ show: true })
    expect(wrapper.find('#force-refund').exists()).toBe(false)
    expect(wrapper.find('[data-testid="refund-force-blocked"]').exists()).toBe(true)
    const submitBtn = wrapper.get('button[type="submit"]')
    expect((submitBtn.element as HTMLButtonElement).disabled).toBe(true)
    await wrapper.get('textarea').setValue('Attempt bypass')
    await wrapper.get('#refund-form').trigger('submit')
    expect(wrapper.emitted('confirm')).toBeUndefined()

    // Reducing amount within balance unblocks when requireForce is cleared
    await wrapper.setProps({ requireForce: false })
    await wrapper.get('input[type="number"]').setValue('15')
    expect((submitBtn.element as HTMLButtonElement).disabled).toBe(false)
    await wrapper.get('#refund-form').trigger('submit')
    expect(wrapper.emitted('confirm')?.[0]?.[0]).toMatchObject({
      amount: 15,
      deduct_balance: true,
      force: false,
    })
  })

  it('uses settled_refund_amount on REFUND_REQUESTED follow-up requests to calculate maxRefundable', async () => {
    const wrapper = await openRefund({
      amount: 28,
      pay_amount: 28,
      status: 'REFUND_REQUESTED',
      refund_amount: 10,
      settled_refund_amount: 8,
      refund_request_reason: 'Second partial refund',
    })
    expect(wrapper.text()).toContain('payment.admin.maxRefundable: $20.00')
    expect((wrapper.get('input[type="number"]').element as HTMLInputElement).value).toBe('10')
    await wrapper.get('input[type="number"]').setValue('21')
    expect((wrapper.get('button[type="submit"]').element as HTMLButtonElement).disabled).toBe(true)
    await wrapper.get('input[type="number"]').setValue('15')
    expect((wrapper.get('button[type="submit"]').element as HTMLButtonElement).disabled).toBe(false)
  })

  it('uses settled_refund_amount on REFUND_FAILED retries so maxRefundable and pre-fill stay within remaining refundable', async () => {
    const wrapper = await openRefund({
      amount: 28,
      pay_amount: 28,
      status: 'REFUND_FAILED',
      refund_amount: 10,
      settled_refund_amount: 8,
    })
    expect(wrapper.text()).toContain('payment.admin.maxRefundable: $20.00')
    const input = wrapper.get('input[type="number"]')
    expect(input.attributes('max')).toBe('20')
    const prefilled = Number((input.element as HTMLInputElement).value)
    expect(prefilled).toBeGreaterThan(0)
    expect(prefilled).toBeLessThanOrEqual(20)
    await input.setValue('21')
    expect((wrapper.get('button[type="submit"]').element as HTMLButtonElement).disabled).toBe(true)
    await input.setValue('20')
    expect((wrapper.get('button[type="submit"]').element as HTMLButtonElement).disabled).toBe(false)
  })

  it('credits held_balance_amount toward available deduction balance so approval is not blocked when userBalance is 0', async () => {
    const order: PaymentOrder = {
      id: 4, user_id: 13, amount: 100, pay_amount: 100, fee_rate: 0,
      payment_type: 'stripe', out_trade_no: 'order-4', status: 'REFUND_REQUESTED',
      order_type: 'balance', created_at: '2026-09-01', expires_at: '2026-09-02',
      refund_amount: 100, held_balance_amount: 100,
    }
    const wrapper = mount(AdminRefundDialog, {
      props: {
        show: false,
        order,
        userBalance: 0,
        allowSkipDeduct: false,
        allowForce: false,
      },
      global: { stubs: { BaseDialog: { template: '<div><slot /><slot name="footer" /></div>' } } },
    })
    await wrapper.setProps({ show: true })
    expect(wrapper.find('[data-testid="refund-held-balance-alert"]').exists()).toBe(true)
    expect(wrapper.text()).not.toContain(warning)
    expect((wrapper.get('button[type="submit"]').element as HTMLButtonElement).disabled).toBe(false)

    // Partial held ($40) + userBalance ($20) covers up to $60 without warning, warns at $65
    await wrapper.setProps({ order: { ...order, held_balance_amount: 40 }, userBalance: 20 })
    await wrapper.get('input[type="number"]').setValue('60')
    expect(wrapper.text()).not.toContain(warning)
    expect((wrapper.get('button[type="submit"]').element as HTMLButtonElement).disabled).toBe(false)
    await wrapper.get('input[type="number"]').setValue('65')
    expect(wrapper.text()).toContain(warning)
    expect((wrapper.get('button[type="submit"]').element as HTMLButtonElement).disabled).toBe(true)
  })
})
