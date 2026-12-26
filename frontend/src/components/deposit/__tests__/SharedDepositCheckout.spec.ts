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
  showError: vi.fn(),
  user: null as { id: number; balance_disabled?: boolean } | null
}))

vi.mock('@/api/crypto', () => ({
  createSharedDepositOrder: mocks.createSharedDepositOrder,
  getActiveSharedDepositOrders: mocks.getActiveSharedDepositOrders,
  listSharedDepositOrders: mocks.listSharedDepositOrders,
  getSharedDepositOrder: mocks.getSharedDepositOrder,
  cancelSharedDepositOrder: mocks.cancelSharedDepositOrder
}))
vi.mock('@/composables/useClipboard', () => ({ useClipboard: () => ({ copyToClipboard: mocks.copyToClipboard }) }))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => ({ get user() { return mocks.user }, refreshUser: mocks.refreshUser }) }))
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ showSuccess: mocks.showSuccess, showError: mocks.showError }) }))
vi.mock('qrcode', () => ({ default: { toCanvas: vi.fn().mockResolvedValue(undefined) } }))
vi.mock('vue-i18n', async original => ({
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
  vi.resetAllMocks()
  mocks.user = null
  mocks.copyToClipboard.mockResolvedValue(true)
  mocks.refreshUser.mockResolvedValue(undefined)
  mocks.getActiveSharedDepositOrders.mockResolvedValue({ orders: [], server_time: new Date().toISOString() })
  mocks.listSharedDepositOrders.mockResolvedValue({ items: [], total: 0, server_time: new Date().toISOString() })
})

afterEach(() => vi.useRealTimers())

describe('SharedDepositCheckout', () => {
  it('prefers shared-chain ETA over HD instant-credit ETA (M2), creates order, and polls to paid', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval', 'Date'] })
    vi.setSystemTime(new Date('2026-12-05T12:00:00.000Z'))

    const pendingOrder = makeOrder()
    mocks.createSharedDepositOrder.mockResolvedValue(pendingOrder)

    const wrapper = mount(SharedDepositCheckout, {
      props: {
        sharedInfo,
        // M2: HD instant-credit reports required_confirmations: 0, eta_seconds: 5 — must NOT override shared 35s ETA
        networkStatuses: [
          { chain: 'bsc', status: 'available', eta_seconds: 5, required_confirmations: 0, expires_at: new Date(Date.now() + 60_000).toISOString() }
        ]
      },
      global: { stubs: { teleport: true } }
    })
    await flushPromises()

    expect(wrapper.get('[data-testid="shared-selected-network-status"]').text()).toMatch(/deposit\.eta\.seconds[^0-9]*35\b/)
    expect(wrapper.get('[data-testid="shared-selected-network-status"]').text()).not.toMatch(/deposit\.eta\.seconds[^0-9]*5\b/)
    expect(wrapper.get('[data-testid="shared-chain-chip-bsc"]').find('[data-testid="shared-chain-chip-alert"]').exists()).toBe(false)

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
    expect(mocks.createSharedDepositOrder).toHaveBeenCalledWith({ chain: 'bsc', token: 'USDT', amount: '50' })

    expect(wrapper.get('[data-testid="shared-pay-exact-amount"]').text()).toContain('50')
    expect(wrapper.get('[data-testid="shared-pay-decimal-tail"]').text().trim()).toBe('02')
    const warningsHelpTrigger = wrapper.get('[data-testid="shared-pay-warnings"] button')
    await warningsHelpTrigger.trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="shared-pay-warnings"]').findAll('ol li')).toHaveLength(4)

    await wrapper.get('[data-testid="shared-pay-copy-amount"]').trigger('click')
    expect(mocks.copyToClipboard).toHaveBeenCalledWith('50.02')
    await wrapper.get('[data-testid="shared-pay-copy-address"]').trigger('click')
    expect(mocks.copyToClipboard).toHaveBeenCalledWith(pendingOrder.receive_address)

    // Adaptive active polling: 2s pending -> confirming -> 1.5s confirming -> paid
    mocks.getSharedDepositOrder.mockResolvedValueOnce(makeOrder({ status: 'confirming', tx_hash: '0x' + 'cd'.repeat(32), confirmations: 2, required_confirmations: 3 }))
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()
    expect(wrapper.get('[data-testid="shared-pay-confirm-progress"]').text()).toContain('67%')
    expect(wrapper.get('[data-testid="shared-pay-cancel-btn"]').attributes('disabled')).toBeDefined()

    mocks.getSharedDepositOrder.mockResolvedValueOnce(makeOrder({ status: 'paid', tx_hash: '0x' + 'cd'.repeat(32), confirmations: 3, required_confirmations: 3, paid_at: new Date().toISOString() }))
    await vi.advanceTimersByTimeAsync(1500)
    await flushPromises()
    expect(wrapper.find('[data-testid="shared-pay-success"]').exists()).toBe(true)
    expect(mocks.refreshUser).toHaveBeenCalledWith({ force: true, bypassInflight: true })
    expect(mocks.showSuccess).toHaveBeenCalled()
  })

  it('auto-resumes via single list call on mount and cancels pending order', async () => {
    const active = makeOrder()
    mocks.listSharedDepositOrders.mockResolvedValueOnce({ items: [active], total: 1, server_time: active.server_time })
    mocks.cancelSharedDepositOrder.mockResolvedValueOnce(makeOrder({ status: 'cancelled' }))

    const wrapper = mount(SharedDepositCheckout, {
      props: { sharedInfo, networkStatuses: [] },
      global: { stubs: { teleport: true } }
    })
    await flushPromises()

    expect(mocks.listSharedDepositOrders).toHaveBeenCalledTimes(1)
    expect(mocks.getActiveSharedDepositOrders).not.toHaveBeenCalled()
    expect(wrapper.get('[data-testid="shared-pay-order-no"]').text()).toContain(active.order_no)

    await wrapper.get('[data-testid="shared-pay-cancel-btn"]').trigger('click')
    await flushPromises()
    await wrapper.findAll('button').find(b => b.text().includes('deposit.shared.cancelConfirmAction'))!.trigger('click')
    await flushPromises()

    expect(mocks.cancelSharedDepositOrder).toHaveBeenCalledWith(active.id)
    expect(wrapper.find('[data-testid="shared-pay-closed"]').exists()).toBe(true)
  })

  it('triggers grace recheck instead of local expiry when countdown hits 00:00 (M3)', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval', 'Date'] })
    vi.setSystemTime(new Date('2026-12-05T12:00:00.000Z'))

    const almostExpired = makeOrder({ expires_at: new Date(Date.now() + 1500).toISOString() })
    mocks.listSharedDepositOrders.mockResolvedValueOnce({ items: [almostExpired], total: 1, server_time: almostExpired.server_time })
    mocks.getSharedDepositOrder.mockResolvedValueOnce(almostExpired)

    const wrapper = mount(SharedDepositCheckout, {
      props: { sharedInfo, networkStatuses: [] },
      global: { stubs: { teleport: true } }
    })
    await flushPromises()

    await vi.advanceTimersByTimeAsync(1800)
    await flushPromises()

    // Must NOT mark expired locally; must show grace recheck + manual refresh and query backend
    expect(wrapper.find('[data-testid="shared-pay-closed"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="shared-pay-grace-recheck"]').exists()).toBe(true)
    expect(mocks.getSharedDepositOrder).toHaveBeenCalledWith(almostExpired.id, expect.any(AbortSignal))

    // Clicking manual refresh picks up server-confirmed transfer
    mocks.getSharedDepositOrder.mockResolvedValueOnce(makeOrder({ status: 'confirming', confirmations: 1, required_confirmations: 3 }))
    await wrapper.get('[data-testid="shared-pay-manual-refresh"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="shared-pay-confirm-progress"]').exists()).toBe(true)
  })

  it('shows multi-active-order switcher and allows creating a 2nd order when max_active_orders_per_user > 1 (L3)', async () => {
    const order1 = makeOrder({ id: 101, payable_amount: '50.02' })
    const order2 = makeOrder({ id: 102, order_no: 'CSU20261205TEST0102', payable_amount: '100.03' })
    mocks.listSharedDepositOrders.mockResolvedValueOnce({ items: [order1], total: 1, server_time: order1.server_time })
    mocks.createSharedDepositOrder.mockResolvedValueOnce(order2)

    const wrapper = mount(SharedDepositCheckout, {
      props: { sharedInfo: { ...sharedInfo, max_active_orders_per_user: 2 }, networkStatuses: [] },
      global: { stubs: { teleport: true } }
    })
    await flushPromises()

    expect(wrapper.find('[data-testid="shared-active-switcher"]').exists()).toBe(true)
    await wrapper.get('[data-testid="shared-create-another-active"]').trigger('click')
    await flushPromises()

    await wrapper.get('[data-testid="shared-preset-100"]').trigger('click')
    await wrapper.get('[data-testid="shared-create-submit"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-testid="shared-pay-order-no"]').text()).toContain(order2.order_no)
    await wrapper.get('[data-testid="shared-active-tab-101"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="shared-pay-order-no"]').text()).toContain(order1.order_no)
  })

  it('does not leak HD instant_credit ETA when shared chain omits eta_seconds even with non-zero confirmations (R2-M2)', async () => {
    const wrapper = mount(SharedDepositCheckout, {
      props: {
        sharedInfo: {
          ...sharedInfo,
          chains: [{ chain: 'bsc', tokens: ['USDT'], confirmations: 3 }]
        },
        networkStatuses: [
          {
            chain: 'bsc',
            status: 'available',
            eta_seconds: 5,
            required_confirmations: 3,
            instant_credit: true,
            expires_at: new Date(Date.now() + 60_000).toISOString()
          }
        ]
      },
      global: { stubs: { teleport: true } }
    })
    await flushPromises()

    expect(wrapper.get('[data-testid="shared-selected-network-status"]').text()).not.toMatch(/deposit\.eta\.seconds[^0-9]*5\b/)
    expect(wrapper.get('[data-testid="shared-chain-chip-bsc"]').text()).not.toContain('deposit.eta.card')
  })

  it('does not recalibrate server clock offset from stale cached order timestamp on switch', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval', 'Date'] })
    vi.setSystemTime(new Date('2026-12-05T12:00:00.000Z'))

    const orderA = makeOrder({
      id: 101,
      order_no: 'CSU20261205TEST0101',
      payable_amount: '50.02',
      expires_at: '2026-12-05T12:15:00.000Z',
      server_time: '2026-12-05T12:00:00.000Z'
    })
    const orderB = makeOrder({
      id: 102,
      order_no: 'CSU20261205TEST0102',
      payable_amount: '100.03',
      expires_at: '2026-12-05T12:29:00.000Z',
      server_time: '2026-12-05T12:00:00.000Z'
    })
    mocks.listSharedDepositOrders.mockResolvedValueOnce({
      items: [orderA, orderB],
      total: 2,
      server_time: '2026-12-05T12:00:00.000Z'
    })
    mocks.getSharedDepositOrder.mockRejectedValue(new Error('network blip'))

    const wrapper = mount(SharedDepositCheckout, {
      props: { sharedInfo: { ...sharedInfo, max_active_orders_per_user: 2 }, networkStatuses: [] },
      global: { stubs: { teleport: true } }
    })
    await flushPromises()

    // Switch to order B, advance wall clock 14 minutes to 12:14:00Z, then switch back to cached order A.
    await wrapper.get('[data-testid="shared-active-tab-102"]').trigger('click')
    await flushPromises()
    vi.setSystemTime(new Date('2026-12-05T12:14:00.000Z'))

    await wrapper.get('[data-testid="shared-active-tab-101"]').trigger('click')
    await flushPromises()

    // Order A expires at 12:15:00Z — must show 01:00 remaining, NOT 15:00 from stale 12:00 server_time.
    expect(wrapper.get('[data-testid="shared-pay-countdown"]').text().trim()).toBe('01:00')
  })

  it('shows balance-disabled alert and disables creating new shared orders when user.balance_disabled is true (#902 x #909)', async () => {
    mocks.user = { id: 42, balance_disabled: true }

    const wrapper = mount(SharedDepositCheckout, {
      props: { sharedInfo, networkStatuses: [] },
      global: { stubs: { teleport: true } }
    })
    await flushPromises()

    expect(wrapper.find('[data-testid="shared-balance-disabled-alert"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="shared-balance-disabled-alert"]').text()).toContain('deposit.shared.balanceDisabledNotice')

    await wrapper.get('[data-testid="shared-preset-50"]').trigger('click')
    await flushPromises()

    const submitBtn = wrapper.get('[data-testid="shared-create-submit"]')
    expect(submitBtn.attributes('disabled')).toBeDefined()
    await submitBtn.trigger('click')
    await flushPromises()
    expect(mocks.createSharedDepositOrder).not.toHaveBeenCalled()
  })

  it('still displays existing in-flight active order card while hiding create-another when balance_disabled is true', async () => {
    mocks.user = { id: 42, balance_disabled: true }
    const active = makeOrder({ status: 'confirming', confirmations: 1, required_confirmations: 3 })
    mocks.listSharedDepositOrders.mockResolvedValueOnce({ items: [active], total: 1, server_time: active.server_time })

    const wrapper = mount(SharedDepositCheckout, {
      props: { sharedInfo: { ...sharedInfo, max_active_orders_per_user: 2 }, networkStatuses: [] },
      global: { stubs: { teleport: true } }
    })
    await flushPromises()

    expect(wrapper.get('[data-testid="shared-pay-order-no"]').text()).toContain(active.order_no)
    expect(wrapper.find('[data-testid="shared-create-another-active"]').exists()).toBe(false)
  })

  it('force-refreshes auth user balance immediately when initial load already contains a recently paid order', async () => {
    const recentlyPaid = makeOrder({
      id: 205,
      status: 'paid',
      tx_hash: '0x' + 'ef'.repeat(32),
      confirmations: 3,
      required_confirmations: 3,
      paid_at: new Date().toISOString(),
    })
    mocks.listSharedDepositOrders.mockResolvedValueOnce({
      items: [recentlyPaid],
      total: 1,
      server_time: recentlyPaid.server_time,
    })

    mount(SharedDepositCheckout, {
      props: { sharedInfo, networkStatuses: [] },
      global: { stubs: { teleport: true } },
    })
    await flushPromises()

    expect(mocks.refreshUser).toHaveBeenCalledWith({ force: true, bypassInflight: true })
    // Silent initial balance sync must not emit a redundant paid toast for an already-completed order.
    expect(mocks.showSuccess).not.toHaveBeenCalled()
  })

  it('applies exponential backoff [5s, 10s] on transient poll errors and resets on recovery', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval', 'Date'] })
    vi.setSystemTime(new Date('2026-12-05T12:00:00.000Z'))

    const pending = makeOrder()
    mocks.listSharedDepositOrders.mockResolvedValueOnce({ items: [pending], total: 1, server_time: pending.server_time })
    mocks.getSharedDepositOrder
      .mockRejectedValueOnce(new Error('502 bad gateway'))
      .mockRejectedValueOnce(new Error('503 unavailable'))
      .mockResolvedValueOnce(pending)
      .mockResolvedValueOnce(pending)

    mount(SharedDepositCheckout, {
      props: { sharedInfo, networkStatuses: [] },
      global: { stubs: { teleport: true } },
    })
    await flushPromises()

    // Initial pending poll at 2s fails -> backs off to 5s.
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()
    expect(mocks.getSharedDepositOrder).toHaveBeenCalledTimes(1)

    await vi.advanceTimersByTimeAsync(4900)
    await flushPromises()
    expect(mocks.getSharedDepositOrder).toHaveBeenCalledTimes(1)

    // 2nd poll at +5s also fails -> backs off to 10s.
    await vi.advanceTimersByTimeAsync(100)
    await flushPromises()
    expect(mocks.getSharedDepositOrder).toHaveBeenCalledTimes(2)

    await vi.advanceTimersByTimeAsync(9900)
    await flushPromises()
    expect(mocks.getSharedDepositOrder).toHaveBeenCalledTimes(2)

    // 3rd poll at +10s succeeds -> resets cadence back to 2s.
    await vi.advanceTimersByTimeAsync(100)
    await flushPromises()
    expect(mocks.getSharedDepositOrder).toHaveBeenCalledTimes(3)

    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()
    expect(mocks.getSharedDepositOrder).toHaveBeenCalledTimes(4)
  })

  it('stops all polling permanently after key-rotation-denied and does not re-arm in finally', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval', 'Date'] })
    vi.setSystemTime(new Date('2026-12-05T12:00:00.000Z'))

    const pending = makeOrder()
    mocks.listSharedDepositOrders.mockResolvedValueOnce({ items: [pending], total: 1, server_time: pending.server_time })
    mocks.getSharedDepositOrder.mockRejectedValueOnce({
      status: 403,
      reason: 'KEY_ROTATION_REQUIRED',
      metadata: { error_code: 'KEY_ROTATION_REQUIRED' },
    })

    const wrapper = mount(SharedDepositCheckout, {
      props: { sharedInfo, networkStatuses: [] },
      global: { stubs: { teleport: true } },
    })
    await flushPromises()

    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()
    expect(wrapper.emitted('key-rotation-denied')).toHaveLength(1)
    expect(mocks.getSharedDepositOrder).toHaveBeenCalledTimes(1)

    // Advancing well past poll/backoff intervals and firing focus must never re-poll.
    await vi.advanceTimersByTimeAsync(60_000)
    window.dispatchEvent(new Event('focus'))
    await flushPromises()
    expect(mocks.getSharedDepositOrder).toHaveBeenCalledTimes(1)
  })

  it('does not abort or duplicate an in-flight non-grace poll when visibilitychange and focus fire back-to-back', async () => {
    const pending = makeOrder()
    mocks.listSharedDepositOrders.mockResolvedValueOnce({ items: [pending], total: 1, server_time: pending.server_time })

    let capturedSignal: AbortSignal | undefined
    let resolvePoll!: (order: SharedDepositOrder) => void
    mocks.getSharedDepositOrder.mockImplementationOnce((_id: number, signal?: AbortSignal) => {
      capturedSignal = signal
      return new Promise(resolve => { resolvePoll = resolve })
    })

    mount(SharedDepositCheckout, {
      props: { sharedInfo, networkStatuses: [] },
      global: { stubs: { teleport: true } },
    })
    await flushPromises()

    Object.defineProperty(document, 'visibilityState', { value: 'visible', configurable: true })
    document.dispatchEvent(new Event('visibilitychange'))
    window.dispatchEvent(new Event('focus'))
    await flushPromises()

    expect(mocks.getSharedDepositOrder).toHaveBeenCalledTimes(1)
    expect(capturedSignal?.aborted).toBe(false)

    resolvePoll(pending)
    await flushPromises()
  })

  it('invalidates superseded detail poll when refreshRecentOrders observes paid status first', async () => {
    const order1 = makeOrder({ id: 101, payable_amount: '50.02', status: 'pending' })
    const order2 = makeOrder({ id: 102, order_no: 'CSU20261205TEST0102', payable_amount: '100.03', status: 'pending' })
    const order1Paid = makeOrder({ id: 101, payable_amount: '50.02', status: 'paid', paid_at: new Date().toISOString() })

    mocks.listSharedDepositOrders
      .mockResolvedValueOnce({ items: [order1, order2], total: 2, server_time: order1.server_time })
      .mockResolvedValueOnce({ items: [order1Paid, order2], total: 2, server_time: order1Paid.server_time })

    let detailSignal: AbortSignal | undefined
    let resolveDetail!: (order: SharedDepositOrder) => void
    mocks.getSharedDepositOrder.mockImplementationOnce((_id: number, signal?: AbortSignal) => {
      detailSignal = signal
      return new Promise(resolve => { resolveDetail = resolve })
    })

    const wrapper = mount(SharedDepositCheckout, {
      props: { sharedInfo: { ...sharedInfo, max_active_orders_per_user: 2 }, networkStatuses: [] },
      global: { stubs: { teleport: true } },
    })
    await flushPromises()

    // Foreground return starts BOTH pollActiveOrder(order1) and refreshRecentOrders (since activeOrders.length > 1).
    window.dispatchEvent(new Event('focus'))
    await flushPromises()

    // List returned order1Paid -> must abort/invalidate in-flight detail request and display paid state.
    expect(detailSignal?.aborted).toBe(true)
    expect(wrapper.find('[data-testid="shared-pay-success"]').exists()).toBe(true)

    // Late resolution of the superseded detail response must NOT revert paid back to pending.
    resolveDetail(order1)
    await flushPromises()
    expect(wrapper.find('[data-testid="shared-pay-success"]').exists()).toBe(true)
  })
})
