import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import SharedDepositCheckout from '../SharedDepositCheckout.vue'
import type { SharedDepositInfo, SharedDepositOrder } from '@/api/crypto'

const mocks = vi.hoisted(() => ({
  createSharedDepositOrder: vi.fn(),
  getActiveSharedDepositOrders: vi.fn(),
  listSharedDepositOrders: vi.fn(),
  getSharedDepositOrder: vi.fn(),
  cancelSharedDepositOrder: vi.fn(),
  copyToClipboard: vi.fn(),
  refreshUser: vi.fn(),
  showSuccess: vi.fn(),
  showError: vi.fn()
}))

vi.mock('@/api/crypto', () => ({
  createSharedDepositOrder: mocks.createSharedDepositOrder,
  getActiveSharedDepositOrders: mocks.getActiveSharedDepositOrders,
  listSharedDepositOrders: mocks.listSharedDepositOrders,
  getSharedDepositOrder: mocks.getSharedDepositOrder,
  cancelSharedDepositOrder: mocks.cancelSharedDepositOrder
}))
vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({ copyToClipboard: mocks.copyToClipboard })
}))
vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({ refreshUser: mocks.refreshUser })
}))
vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showSuccess: mocks.showSuccess, showError: mocks.showError })
}))
vi.mock('qrcode', () => ({ default: { toCanvas: vi.fn().mockResolvedValue(undefined) } }))
vi.mock('vue-i18n', async (original) => ({
  ...(await original<typeof import('vue-i18n')>()),
  useI18n: () => ({ t: (key: string, params?: Record<string, unknown>) => key + (params ? JSON.stringify(params) : '') })
}))

enableAutoUnmount(afterEach)

const sharedInfo: SharedDepositInfo = {
  enabled: true,
  min_amount: 10,
  max_amount: 500,
  order_ttl_minutes: 15,
  amount_step: '0.01',
  max_active_orders_per_user: 1,
  rate_source: 'okx_c2c',
  rate: 6.7,
  bonus_percent: 1,
  chains: [
    { chain: 'bsc', tokens: ['USDT', 'USDC'], confirmations: 3, eta_seconds: 35 },
    { chain: 'base', tokens: ['USDC'], confirmations: 5, eta_seconds: 40 }
  ]
}

function makeOrder(overrides: Partial<SharedDepositOrder> = {}): SharedDepositOrder {
  const now = Date.now()
  return {
    id: 101,
    order_no: 'CSU20261205TEST0101',
    chain: 'bsc',
    token_symbol: 'USDT',
    token_contract: '0x55d398326f99059ff775485246999027b3197955',
    receive_address: '0xabababababababababababababababababababab',
    base_amount: '50',
    payable_amount: '50.02',
    credit_rate: '6.7',
    credit_base_rate: '6.633663',
    credit_bonus_percent: '1',
    credit_rate_source: 'okx_c2c',
    expected_credit: '335.134',
    status: 'pending',
    tx_hash: '',
    log_index: -1,
    confirmations: 0,
    required_confirmations: 3,
    expires_at: new Date(now + 10 * 60_000).toISOString(),
    created_at: new Date(now).toISOString(),
    server_time: new Date(now).toISOString(),
    ...overrides
  }
}

beforeEach(() => {
  vi.clearAllMocks()
  mocks.copyToClipboard.mockResolvedValue(true)
  mocks.refreshUser.mockResolvedValue(undefined)
  mocks.getActiveSharedDepositOrders.mockResolvedValue({ orders: [], server_time: new Date().toISOString() })
  mocks.listSharedDepositOrders.mockResolvedValue({ items: [], total: 0, server_time: new Date().toISOString() })
})

afterEach(() => {
  vi.useRealTimers()
})

describe('SharedDepositCheckout', () => {
  it('creates an order, renders split exact amount + 4-point warnings + copy actions, and polls to paid', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval', 'Date'] })
    vi.setSystemTime(new Date('2026-12-05T12:00:00.000Z'))

    const pendingOrder = makeOrder()
    mocks.createSharedDepositOrder.mockResolvedValue(pendingOrder)

    const wrapper = mount(SharedDepositCheckout, {
      props: {
        sharedInfo,
        networkStatuses: [
          { chain: 'bsc', status: 'available', eta_seconds: 35, expires_at: new Date(Date.now() + 60_000).toISOString() }
        ]
      },
      global: { stubs: { teleport: true } }
    })
    await flushPromises()

    // Base switches token automatically to USDC; switching back to BSC selects USDT/USDC
    await wrapper.get('[data-testid="shared-chain-chip-base"]').trigger('click')
    expect(wrapper.find('[data-testid="shared-token-USDT"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="shared-token-USDC"]').exists()).toBe(true)

    await wrapper.get('[data-testid="shared-chain-chip-bsc"]').trigger('click')
    await wrapper.get('[data-testid="shared-token-USDT"]').trigger('click')
    await wrapper.get('[data-testid="shared-preset-50"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-testid="shared-credit-preview"]').text()).toContain('335')
    await wrapper.get('[data-testid="shared-create-submit"]').trigger('click')
    await flushPromises()

    expect(mocks.createSharedDepositOrder).toHaveBeenCalledWith({
      chain: 'bsc',
      token: 'USDT',
      amount: '50'
    })

    // Payment card shows split decimal tail, 4-point warnings, and copies exact amount & address
    expect(wrapper.get('[data-testid="shared-pay-exact-amount"]').text()).toContain('50')
    expect(wrapper.get('[data-testid="shared-pay-decimal-tail"]').text().trim()).toBe('02')
    expect(wrapper.get('[data-testid="shared-pay-warnings"]').findAll('li')).toHaveLength(4)

    await wrapper.get('[data-testid="shared-pay-copy-amount"]').trigger('click')
    expect(mocks.copyToClipboard).toHaveBeenCalledWith('50.02')
    await wrapper.get('[data-testid="shared-pay-copy-address"]').trigger('click')
    expect(mocks.copyToClipboard).toHaveBeenCalledWith(pendingOrder.receive_address)

    // 4s poll -> confirming (cancel button disabled, progress bar visible)
    const confirmingOrder = makeOrder({
      status: 'confirming',
      tx_hash: '0x' + 'cd'.repeat(32),
      confirmations: 2,
      required_confirmations: 3
    })
    mocks.getSharedDepositOrder.mockResolvedValueOnce(confirmingOrder)
    await vi.advanceTimersByTimeAsync(4000)
    await flushPromises()

    expect(wrapper.get('[data-testid="shared-pay-confirm-progress"]').text()).toContain('67%')
    expect(wrapper.get('[data-testid="shared-pay-cancel-btn"]').attributes('disabled')).toBeDefined()

    // Next 4s poll -> paid (success banner + refreshUser + toast)
    const paidOrder = makeOrder({
      status: 'paid',
      tx_hash: '0x' + 'cd'.repeat(32),
      confirmations: 3,
      required_confirmations: 3,
      paid_at: new Date().toISOString()
    })
    mocks.getSharedDepositOrder.mockResolvedValueOnce(paidOrder)
    await vi.advanceTimersByTimeAsync(4000)
    await flushPromises()

    expect(wrapper.find('[data-testid="shared-pay-success"]').exists()).toBe(true)
    expect(mocks.refreshUser).toHaveBeenCalledWith({ force: true })
    expect(mocks.showSuccess).toHaveBeenCalled()
  })

  it('auto-resumes an existing active order on mount and lets the user cancel a pending order', async () => {
    const active = makeOrder()
    mocks.getActiveSharedDepositOrders.mockResolvedValueOnce({
      orders: [active],
      server_time: active.server_time
    })
    mocks.cancelSharedDepositOrder.mockResolvedValueOnce(makeOrder({ status: 'cancelled' }))

    const wrapper = mount(SharedDepositCheckout, {
      props: { sharedInfo, networkStatuses: [] },
      global: { stubs: { teleport: true } }
    })
    await flushPromises()

    expect(wrapper.find('[data-testid="shared-pay-card"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="shared-pay-order-no"]').text()).toContain(active.order_no)

    await wrapper.get('[data-testid="shared-pay-cancel-btn"]').trigger('click')
    await flushPromises()

    const confirmBtn = wrapper.findAll('button').find(b => b.text().includes('deposit.shared.cancelConfirmAction'))
    expect(confirmBtn).toBeDefined()
    await confirmBtn!.trigger('click')
    await flushPromises()

    expect(mocks.cancelSharedDepositOrder).toHaveBeenCalledWith(active.id)
    expect(wrapper.find('[data-testid="shared-pay-closed"]').exists()).toBe(true)
  })
})
