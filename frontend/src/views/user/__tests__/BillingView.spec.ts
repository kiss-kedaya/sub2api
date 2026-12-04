import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { reactive, ref } from 'vue'
import BillingView from '../BillingView.vue'
import { resetTodaySpendCache, useTodaySpendSummary } from '@/composables/useTodaySpendSummary'
import { useAuthStore } from '@/stores'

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
  appStoreSingleton = null
  authStoreSingleton = null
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

  it('SEC-9: hides invoice section when both payment and invoice are disabled or in simpleMode, and validates PDF downloads', async () => {
    appState.cachedPublicSettings = {
      payment_enabled: false,
      crypto_enabled: true,
      invoice_enabled: false,
    }
    const disabledRes = await mountBilling()
    expect(disabledRes.wrapper.find('[data-testid="billing-invoices-section"]').exists()).toBe(false)
    disabledRes.wrapper.unmount()

    appState.cachedPublicSettings = {
      payment_enabled: true,
      crypto_enabled: false,
      invoice_enabled: true,
    }
    authState.isSimpleMode = true
    const simpleRes = await mountBilling()
    expect(simpleRes.wrapper.find('[data-testid="billing-invoices-section"]').exists()).toBe(false)
    simpleRes.wrapper.unmount()

    // Reject HTML payload (including mixed-case Content-Type header with empty blob.type)
    authState.isSimpleMode = false
    appState.showError.mockClear()
    const origCreateObjectURL = (URL as unknown as Record<string, unknown>).createObjectURL
    const origRevokeObjectURL = (URL as unknown as Record<string, unknown>).revokeObjectURL
    const createObjectUrlSpy = vi.fn(() => 'blob:mock-url')
    const revokeObjectUrlSpy = vi.fn()
    Object.defineProperty(URL, 'createObjectURL', {
      configurable: true,
      writable: true,
      value: createObjectUrlSpy,
    })
    Object.defineProperty(URL, 'revokeObjectURL', {
      configurable: true,
      writable: true,
      value: revokeObjectUrlSpy,
    })
    try {
      let downloadCall = 0
      apiGetMock.mockImplementation((url: string) => {
        if (url === '/payment/invoices') {
          return Promise.resolve({
            data: {
              items: [
                {
                  id: 101,
                  invoice_no: 'INV-101',
                  buyer_name: 'Acme',
                  status: 'COMPLETED',
                  invoice_amount_cny: 99,
                  downloadable: true,
                  created_at: '2026-12-04T04:00:00Z',
                },
              ],
            },
          })
        }
        downloadCall += 1
        if (downloadCall === 1) {
          return Promise.resolve({
            data: new Blob(['<html>bad</html>']),
            headers: { 'Content-Type': 'text/html; charset=utf-8' },
          })
        }
        if (downloadCall === 2) {
          return Promise.resolve({
            data: new Blob(['<html>no-headers</html>']),
          })
        }
        return Promise.resolve({
          data: new Blob(['%PDF-1.4'], { type: 'application/pdf' }),
          headers: { 'Content-Type': 'application/pdf' },
        })
      })
      const { wrapper } = await mountBilling()
      const dlBtn = wrapper.findAll('button').find((b) => b.text().includes('billing.invoices.downloadPdf'))
      expect(dlBtn).toBeDefined()

      // Case 1: empty blob.type + mixed-case Content-Type: text/html; charset=utf-8
      await dlBtn!.trigger('click')
      await flushPromises()
      expect(createObjectUrlSpy).not.toHaveBeenCalled()
      expect(appState.showError).toHaveBeenCalledTimes(1)

      // Case 2: empty blob.type + missing headers with HTML payload
      await dlBtn!.trigger('click')
      await flushPromises()
      expect(createObjectUrlSpy).not.toHaveBeenCalled()
      expect(appState.showError).toHaveBeenCalledTimes(2)

      // Case 3: valid PDF passes
      await dlBtn!.trigger('click')
      await flushPromises()
      expect(createObjectUrlSpy).toHaveBeenCalledTimes(1)
    } finally {
      if (origCreateObjectURL === undefined) {
        delete (URL as unknown as Record<string, unknown>).createObjectURL
      } else {
        Object.defineProperty(URL, 'createObjectURL', {
          configurable: true,
          writable: true,
          value: origCreateObjectURL,
        })
      }
      if (origRevokeObjectURL === undefined) {
        delete (URL as unknown as Record<string, unknown>).revokeObjectURL
      } else {
        Object.defineProperty(URL, 'revokeObjectURL', {
          configurable: true,
          writable: true,
          value: origRevokeObjectURL,
        })
      }
    }
  })

  it('SEC-10 & R2 UX: hides mismatched-user todayCost, resets on account switch, and caps recharge history at 5', async () => {
    // Pre-populate singleton spend cache for user 999 while logged in as user 7
    getDashboardStatsMock.mockResolvedValue({ today_actual_cost: 99.99 })
    await useTodaySpendSummary().refreshTodaySpend(999)

    // Delay user 7's dashboard stats so mismatched user 999 value would appear if unguarded
    let resolveUser7Stats!: (val: unknown) => void
    getDashboardStatsMock.mockImplementation(
      () =>
        new Promise((resolve) => {
          resolveUser7Stats = resolve
        }),
    )

    getMyOrdersMock.mockResolvedValue({
      data: {
        items: Array.from({ length: 7 }, (_, i) => ({
          id: i + 1,
          out_trade_no: `ORD-${i + 1}`,
          amount: 10 + i,
          payment_type: 'alipay',
          status: 'COMPLETED',
          created_at: `2026-12-04T0${i}:00:00Z`,
        })),
      },
    })

    const { wrapper } = await mountBilling()
    expect(wrapper.find('[data-testid="billing-today-spent"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-testid="billing-recharges-section"] ul > li')).toHaveLength(5)

    resolveUser7Stats({ today_actual_cost: 4.5 })
    await flushPromises()
    expect(wrapper.get('[data-testid="billing-today-spent"]').text()).toContain('$4.50')

    // Switch account -> clears old data and reloads for user 88
    getMyOrdersMock.mockResolvedValue({ data: { items: [] } })
    useAuthStore().user = { id: 88, email: 'new@example.test', balance: 15, frozen_balance: 0 } as never
    await flushPromises()
    expect(wrapper.find('[data-testid="billing-recharges-empty"]').exists()).toBe(true)
  })

  it('excludes non-monetary concurrency and subscription redeem records from the balance ledger', async () => {
    authState.user = { id: 7, email: 'user@example.test', balance: 25, frozen_balance: 0 }
    getRedeemHistoryMock.mockResolvedValue({
      items: [
        {
          id: 11,
          code: 'CONC-001',
          type: 'admin_concurrency',
          value: 5,
          status: 'used',
          notes: 'Admin concurrency boost',
          used_at: '2026-12-04T03:00:00Z',
          created_at: '2026-12-04T03:00:00Z',
        },
        {
          id: 12,
          code: 'CONC-002',
          type: 'concurrency',
          value: 3,
          status: 'used',
          used_at: '2026-12-04T03:10:00Z',
          created_at: '2026-12-04T03:10:00Z',
        },
        {
          id: 13,
          code: 'BAL-003',
          type: 'admin_balance',
          value: 10,
          status: 'used',
          notes: 'Manual credit',
          used_at: '2026-12-04T03:20:00Z',
          created_at: '2026-12-04T03:20:00Z',
        },
      ],
    })

    const { wrapper } = await mountBilling()
    const ledgerText = wrapper.get('[data-testid="billing-ledger-section"]').text()
    expect(ledgerText).toContain('Manual credit')
    expect(ledgerText).toContain('+$10.00')
    expect(ledgerText).not.toContain('Admin concurrency boost')
    expect(ledgerText).not.toContain('CONC-002')
    expect(ledgerText).not.toContain('+$5.00')
  })
})
