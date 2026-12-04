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
      crypto_enabled: false,
      invoice_enabled: false,
    } as Record<string, unknown>,
    showError: vi.fn(),
  },
  authState: {
    user: { id: 7, email: 'user@example.test', balance: 0, frozen_balance: 0 } as Record<string, unknown> | null,
    isSimpleMode: false,
    isSubsiteUser: false,
  },
  getMyOrdersMock: vi.fn(),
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

vi.mock('@/stores', () => ({
  useAppStore: () => reactive(appState),
  useAuthStore: () => reactive(authState),
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => reactive(appState),
}))

vi.mock('@/api/payment', () => ({
  paymentAPI: {
    getMyOrders: (...args: unknown[]) => getMyOrdersMock(...args),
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
      },
    },
  })
  await flushPromises()
  return { wrapper, router }
}

beforeEach(() => {
  resetTodaySpendCache()
  appState.subsiteId = 0
  appState.cachedPublicSettings = {
    payment_enabled: true,
    crypto_enabled: false,
    invoice_enabled: false,
  }
  authState.user = { id: 7, email: 'user@example.test', balance: 0, frozen_balance: 0 }
  authState.isSimpleMode = false
  authState.isSubsiteUser = false
  getMyOrdersMock.mockReset().mockResolvedValue({ data: { items: [], total: 0 } })
  getRedeemHistoryMock.mockReset().mockResolvedValue({ items: [], total: 0 })
  getDepositHistoryMock.mockReset().mockResolvedValue([])
  getDashboardStatsMock.mockReset().mockResolvedValue({ today_actual_cost: 0 })
  apiGetMock.mockReset().mockResolvedValue({ data: { items: [] } })
})

describe('BillingView', () => {
  it('renders all 4 billing sections cleanly with exhausted balance indicator and zero invoice API calls when invoice_enabled is false', async () => {
    const { wrapper } = await mountBilling()

    expect(wrapper.get('[data-testid="billing-balance-amount"]').text()).toBe('$0.00')
    expect(wrapper.get('[data-testid="billing-balance-status"]').text()).toContain('billing.balanceExhausted')
    expect(wrapper.find('[data-testid="billing-recharges-empty"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="billing-invoices-section"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="billing-invoices-empty"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="billing-ledger-empty"]').exists()).toBe(true)
    expect(apiGetMock).not.toHaveBeenCalled()
  })

  it('fetches live invoices when invoice_enabled is true and hides invoice section on subsites', async () => {
    appState.cachedPublicSettings = {
      payment_enabled: true,
      crypto_enabled: false,
      invoice_enabled: true,
    }
    apiGetMock.mockResolvedValue({
      data: {
        items: [
          {
            id: 101,
            invoice_no: 'INV-20261204-001',
            buyer_name: 'Example Tech Co.',
            status: 'COMPLETED',
            invoice_amount_cny: 128.5,
            downloadable: true,
            created_at: '2026-12-04T04:00:00Z',
          },
        ],
      },
    })

    const { wrapper } = await mountBilling()
    expect(apiGetMock).toHaveBeenCalledWith('/payment/invoices', { params: { page: 1, page_size: 10 } })
    expect(wrapper.text()).toContain('Example Tech Co.')
    expect(wrapper.text()).toContain('¥128.50')
    wrapper.unmount()

    // Subsite must hide invoice section completely
    appState.subsiteId = 55
    apiGetMock.mockClear()
    const { wrapper: subWrapper } = await mountBilling()
    expect(subWrapper.find('[data-testid="billing-invoices-section"]').exists()).toBe(false)
    expect(apiGetMock).not.toHaveBeenCalled()
  })

  it('merges completed orders and redeem records into the ledger chronologically', async () => {
    authState.user = { id: 7, email: 'user@example.test', balance: 42.5, frozen_balance: 0 }
    getMyOrdersMock.mockResolvedValue({
      data: {
        items: [
          {
            id: 1,
            out_trade_no: 'ORD-001',
            amount: 30,
            payment_type: 'alipay',
            status: 'COMPLETED',
            created_at: '2026-12-04T02:00:00Z',
            completed_at: '2026-12-04T02:01:00Z',
          },
        ],
      },
    })
    getRedeemHistoryMock.mockResolvedValue({
      items: [
        {
          id: 2,
          code: 'RDM-002',
          type: 'balance',
          value: 12.5,
          status: 'used',
          used_at: '2026-12-04T03:00:00Z',
          created_at: '2026-12-04T03:00:00Z',
        },
      ],
    })

    const { wrapper } = await mountBilling()
    expect(wrapper.get('[data-testid="billing-balance-status"]').text()).toContain('billing.balanceHealthy')
    expect(wrapper.find('[data-testid="billing-recharges-empty"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="billing-ledger-empty"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('ORD-001')
    expect(wrapper.text()).toContain('RDM-002')
  })
})
