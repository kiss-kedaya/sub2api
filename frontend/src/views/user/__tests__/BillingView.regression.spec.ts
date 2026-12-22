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

vi.mock('@/composables/useKeyRotationGate', async () => {
  const { ref } = await import('vue')
  return {
    useKeyRotationGate: () => ({
      required: ref(false),
      status: ref(null),
      refresh: vi.fn(),
    }),
    resetKeyRotationGate: vi.fn(),
    markKeyRotationRequired: vi.fn(),
    ensureKeyRotationGate: vi.fn(),
  }
})
vi.mock('@/api/keyRotationGate', async () => {
  const codes = await vi.importActual<typeof import('@/api/keyRotationGateCodes')>('@/api/keyRotationGateCodes')
  return {
    ...codes,
    isKeyRotationRequiredError: codes.isKeyRotationRequiredPayload,
    keyRotationGateAPI: { getStatus: vi.fn() },
  }
})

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
        KeyRotationGateNotice: { template: '<div data-testid="key-rotation-gate-notice" />' },
        KeyRotationRiskAckBanner: { template: '<div data-testid="key-rotation-risk-ack-banner" />' },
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
    expect(ledgerText).toContain('USDT · Ethereum (ERC20)')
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

  it('keeps epusdt gateway orders visible with pending actions in Section 2 while keeping them non-invoiceable', async () => {
    const epusdtPendingOrder = {
      id: 53001,
      out_trade_no: 'ORD-EPUSDT-53001',
      amount: 30,
      pay_amount: 30,
      currency: 'USDT',
      payment_type: 'epusdt',
      status: 'PENDING',
      refund_amount: 0,
      created_at: '2026-12-04T07:00:00Z',
    }
    const epusdtCompletedOrder = {
      id: 53002,
      out_trade_no: 'ORD-EPUSDT-53002',
      amount: 50,
      pay_amount: 50,
      currency: 'USDT',
      payment_type: 'epusdt',
      status: 'COMPLETED',
      refund_amount: 0,
      created_at: '2026-12-04T06:00:00Z',
    }
    const nativeCryptoShadowOrder = {
      id: 53003,
      out_trade_no: 'ORD-CRYPTO-SHADOW-53003',
      amount: 20,
      pay_amount: 20,
      currency: 'USDT',
      payment_type: 'crypto',
      status: 'COMPLETED',
      refund_amount: 0,
      created_at: '2026-12-04T05:00:00Z',
    }

    getMyOrdersMock.mockImplementation((params?: { status?: string }) => {
      if (params?.status === 'COMPLETED') {
        return Promise.resolve({ data: { items: [epusdtCompletedOrder, nativeCryptoShadowOrder], total: 2 } })
      }
      return Promise.resolve({ data: { items: [epusdtPendingOrder, epusdtCompletedOrder, nativeCryptoShadowOrder], total: 3 } })
    })
    getRedeemHistoryMock.mockResolvedValue({ items: [], total: 0 })

    const { wrapper } = await mountBilling()
    const rechargeSection = wrapper.get('[data-testid="billing-recharges-section"]')
    expect(rechargeSection.text()).toContain('ORD-EPUSDT-53001')
    expect(rechargeSection.text()).toContain('ORD-EPUSDT-53002')
    expect(rechargeSection.text()).not.toContain('ORD-CRYPTO-SHADOW-53003')
    // epusdt orders must NOT render invoice selection checkboxes
    expect(wrapper.find('[data-testid="recharge-select-order-53002"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="invoice-select-item-order-53002"]').exists()).toBe(false)
  })

  it('allows selecting older completed orders across Section 2 pagination while preserving cross-page selections', async () => {
    const page1Order = {
      id: 54001,
      out_trade_no: 'ORD-PAGE1-54001',
      amount: 100,
      pay_amount: 100,
      currency: 'CNY',
      payment_type: 'alipay',
      status: 'COMPLETED',
      refund_amount: 0,
      created_at: '2026-12-04T08:00:00Z',
    }
    const page2OlderOrder = {
      id: 54021,
      out_trade_no: 'ORD-PAGE2-54021',
      amount: 80,
      pay_amount: 80,
      currency: 'CNY',
      payment_type: 'alipay',
      status: 'COMPLETED',
      refund_amount: 0,
      created_at: '2026-12-01T08:00:00Z',
    }

    getMyOrdersMock.mockImplementation((params?: { page?: number; status?: string }) => {
      if (params?.status === 'COMPLETED') {
        return Promise.resolve({ data: { items: [page1Order], total: 21 } })
      }
      if (params?.page === 2) {
        return Promise.resolve({ data: { items: [page2OlderOrder], total: 21 } })
      }
      return Promise.resolve({ data: { items: [page1Order], total: 21 } })
    })
    getRedeemHistoryMock.mockResolvedValue({ items: [], total: 0 })

    const { wrapper } = await mountBilling()
    await wrapper.get('[data-testid="recharge-select-order-54001"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="invoice-merge-bar"]').text()).toContain('¥100.00')

    // Switch Section 2 pagination to page 2 and select order #21
    const paginations = wrapper.findAllComponents({ name: 'Pagination' })
    expect(paginations.length).toBeGreaterThan(0)
    await paginations[0].vm.$emit('update:page', 2)
    await flushPromises()

    expect(wrapper.find('[data-testid="recharge-select-order-54021"]').exists()).toBe(true)
    await wrapper.get('[data-testid="recharge-select-order-54021"]').trigger('click')
    await flushPromises()

    const mergeBar = wrapper.get('[data-testid="invoice-merge-bar"]')
    expect(mergeBar.text()).toContain('2')
    expect(mergeBar.text()).toContain('¥180.00')
    expect(mergeBar.classes()).toContain('top-4')
    expect(mergeBar.classes()).toContain('sm:top-6')
    expect(mergeBar.classes()).toContain('z-20')
    expect(mergeBar.classes()).not.toContain('top-16')
  })
})
