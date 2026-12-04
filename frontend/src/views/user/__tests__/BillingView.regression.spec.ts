import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { reactive, ref } from 'vue'
import BillingView from '../BillingView.vue'
import { resetTodaySpendCache } from '@/composables/useTodaySpendSummary'

const {
  appState,
  authState,
  getMyOrdersMock,
  getRefundEligibleProvidersMock,
  getRedeemHistoryMock,
  getDepositHistoryMock,
  getDashboardStatsMock,
  apiGetMock,
} = vi.hoisted(() => ({
  appState: {
    subsiteId: 0,
    get isSubsite() {
      return this.subsiteId > 0
    },
    cachedPublicSettings: {
      payment_enabled: true,
      crypto_enabled: true,
      invoice_enabled: true,
    } as Record<string, unknown>,
    showError: vi.fn(),
    showSuccess: vi.fn(),
  },
  authState: {
    user: { id: 7, email: 'user@example.test', balance: 200, frozen_balance: 0 } as Record<string, unknown> | null,
    isSimpleMode: false,
    isSubsiteUser: false,
    refreshUser: vi.fn().mockResolvedValue(undefined),
  },
  getMyOrdersMock: vi.fn(),
  getRefundEligibleProvidersMock: vi.fn(),
  getRedeemHistoryMock: vi.fn(),
  getDepositHistoryMock: vi.fn(),
  getDashboardStatsMock: vi.fn(),
  apiGetMock: vi.fn(),
}))

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) =>
        params ? `${key}:${JSON.stringify(params)}` : key,
      locale: ref('zh'),
    }),
  }
})

let appStoreSingleton: typeof appState | null = null
let authStoreSingleton: typeof authState | null = null

vi.mock('@/stores', () => ({
  useAppStore: () => (appStoreSingleton ??= reactive(appState)),
  useAuthStore: () => (authStoreSingleton ??= reactive(authState)),
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => (appStoreSingleton ??= reactive(appState)),
}))

vi.mock('@/api/payment', () => ({
  paymentAPI: {
    getMyOrders: (...args: unknown[]) => getMyOrdersMock(...args),
    getRefundEligibleProviders: (...args: unknown[]) => getRefundEligibleProvidersMock(...args),
    cancelOrder: vi.fn().mockResolvedValue({ data: {} }),
    requestRefund: vi.fn().mockResolvedValue({ data: {} }),
  },
}))

vi.mock('@/api/redeem', () => ({
  redeemAPI: {
    getHistory: (...args: unknown[]) => getRedeemHistoryMock(...args),
  },
}))

vi.mock('@/api/crypto', () => ({
  getDepositHistory: (...args: unknown[]) => getDepositHistoryMock(...args),
}))

vi.mock('@/api/usage', () => ({
  usageAPI: {
    getDashboardStats: (...args: unknown[]) => getDashboardStatsMock(...args),
  },
}))

vi.mock('@/api/client', () => ({
  apiClient: {
    get: (...args: unknown[]) => apiGetMock(...args),
    post: vi.fn().mockResolvedValue({ data: {} }),
  },
}))

enableAutoUnmount(afterEach)

async function mountBilling() {
  const pinia = createPinia()
  setActivePinia(pinia)
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/billing', name: 'Billing', component: BillingView },
      { path: '/:pathMatch(.*)*', component: { template: '<div />' } },
    ],
  })
  await router.push('/billing')
  await router.isReady()

  const wrapper = mount(BillingView, {
    global: {
      plugins: [pinia, router],
      stubs: {
        AppLayout: { template: '<div><slot /></div>' },
        teleport: true,
      },
    },
  })
  await flushPromises()
  return { wrapper }
}

describe('BillingView regressions', () => {
  beforeEach(() => {
    resetTodaySpendCache()
    appStoreSingleton = null
    authStoreSingleton = null
    getMyOrdersMock.mockReset()
    getRefundEligibleProvidersMock.mockReset().mockResolvedValue({ data: { provider_instance_ids: [] } })
    getRedeemHistoryMock.mockReset()
    getDepositHistoryMock.mockReset().mockResolvedValue([])
    getDashboardStatsMock.mockReset().mockResolvedValue({ today_actual_cost: 0 })
    apiGetMock.mockReset().mockResolvedValue({ data: { items: [], total: 0 } })
  })

  it('keeps COMPLETED online orders visible in Section 4 ledger when Section 2 orderStatusFilter is set to PENDING', async () => {
    const completedOrder = {
      id: 51005,
      out_trade_no: 'ORD-ONLINE-51005',
      amount: 100,
      pay_amount: 100,
      currency: 'CNY',
      payment_type: 'alipay',
      status: 'COMPLETED',
      refund_amount: 0,
      created_at: '2026-12-04T05:00:00Z',
    }
    const pendingOrder = {
      id: 51006,
      out_trade_no: 'ORD-PENDING-51006',
      amount: 50,
      pay_amount: 50,
      currency: 'CNY',
      payment_type: 'alipay',
      status: 'PENDING',
      refund_amount: 0,
      created_at: '2026-12-04T06:00:00Z',
    }

    getMyOrdersMock.mockImplementation((params?: { status?: string }) => {
      if (params?.status === 'PENDING') {
        return Promise.resolve({ data: { items: [pendingOrder], total: 1 } })
      }
      return Promise.resolve({ data: { items: [pendingOrder, completedOrder], total: 2 } })
    })
    getRedeemHistoryMock.mockResolvedValue({ items: [], total: 0 })

    const { wrapper } = await mountBilling()
    const ledger = wrapper.get('[data-testid="billing-ledger-section"]')
    expect(ledger.text()).toContain('ORD-ONLINE-51005')

    // Filter Section 2 recharge list to PENDING
    const statusTrigger = wrapper.get('[data-testid="billing-order-status-filter"] button')
    await statusTrigger.trigger('click')
    await flushPromises()
    const pendingOpt = wrapper.findAll('[role="option"]').find((o) => o.text().includes('PENDING') || o.text().includes('payment.status.pending'))
    expect(pendingOpt).toBeDefined()
    await pendingOpt!.trigger('click')
    await flushPromises()

    // Section 4 unified ledger (still on filter=all) must still show completed online order
    expect(wrapper.get('[data-testid="billing-ledger-section"]').text()).toContain('ORD-ONLINE-51005')
  })

  it('excludes backend-masked legacy crypto shadow redeem rows (code=cryp****, code_prefix=crypto-*) from Section 4 ledger', async () => {
    getMyOrdersMock.mockResolvedValue({ data: { items: [], total: 0 } })
    getDepositHistoryMock.mockResolvedValue([
      {
        chain: 'ethereum',
        tx_hash: '0xdeadbeef01',
        token: 'USDT',
        amount: '30',
        status: 'credited',
        credited: 30,
        created_at: '2026-12-04T04:00:00Z',
      },
    ])
    getRedeemHistoryMock.mockResolvedValue({
      items: [
        {
          id: 9402,
          code: 'cryp****',
          code_prefix: 'crypto-d',
          type: 'balance',
          value: 30,
          status: 'used',
          used_at: '2026-12-04T04:00:00Z',
          created_at: '2026-12-04T04:00:00Z',
          invoice_eligible: false,
        },
      ],
      total: 1,
    })

    const { wrapper } = await mountBilling()
    const ledgerText = wrapper.get('[data-testid="billing-ledger-section"]').text()
    expect(ledgerText).toContain('USDT · ethereum')
    expect(ledgerText).not.toContain('cryp****')
  })

  it('loads COMPLETED online orders into Section 4 ledger even when Section 2 page 1 contains only non-COMPLETED orders', async () => {
    const completedOrder = {
      id: 51005,
      out_trade_no: 'ORD-ONLINE-51005',
      amount: 100,
      pay_amount: 100,
      currency: 'CNY',
      payment_type: 'alipay',
      status: 'COMPLETED',
      refund_amount: 0,
      created_at: '2026-12-04T01:00:00Z',
    }
    const pendingOrders = Array.from({ length: 10 }, (_, idx) => ({
      id: 52000 + idx,
      out_trade_no: `ORD-PENDING-${52000 + idx}`,
      amount: 50,
      pay_amount: 50,
      currency: 'CNY',
      payment_type: 'alipay',
      status: 'PENDING',
      refund_amount: 0,
      created_at: '2026-12-04T06:00:00Z',
    }))

    getMyOrdersMock.mockImplementation((params?: { status?: string }) => {
      if (params?.status === 'COMPLETED') {
        return Promise.resolve({ data: { items: [completedOrder], total: 1 } })
      }
      return Promise.resolve({ data: { items: pendingOrders, total: 11 } })
    })
    getRedeemHistoryMock.mockResolvedValue({ items: [], total: 0 })

    const { wrapper } = await mountBilling()
    expect(wrapper.get('[data-testid="billing-ledger-section"]').text()).toContain('ORD-ONLINE-51005')
  })
})
