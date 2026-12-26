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
  getRefundEligibleProvidersMock,
  cancelOrderMock,
  requestRefundMock,
  getRedeemHistoryMock,
  getDepositHistoryMock,
  getDashboardStatsMock,
  apiGetMock,
  apiPostMock,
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
    showSuccess: vi.fn(),
    showWarning: vi.fn(),
  },
  authState: {
    user: { id: 7, email: 'user@example.test', balance: 0, frozen_balance: 0 } as Record<string, unknown> | null,
    isSimpleMode: false,
    isSubsiteUser: false,
    refreshUser: vi.fn().mockResolvedValue(undefined),
  },
  getMyOrdersMock: vi.fn(),
  getRefundEligibleProvidersMock: vi.fn(),
  cancelOrderMock: vi.fn(),
  requestRefundMock: vi.fn(),
  getRedeemHistoryMock: vi.fn(),
  getDepositHistoryMock: vi.fn(),
  getDashboardStatsMock: vi.fn(),
  apiGetMock: vi.fn(),
  apiPostMock: vi.fn(),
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
    cancelOrder: (...args: unknown[]) => cancelOrderMock(...args),
    requestRefund: (...args: unknown[]) => requestRefundMock(...args),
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
    post: (...args: unknown[]) => apiPostMock(...args),
  },
}))

const keyRotationGateMock = vi.hoisted(() => ({ requiredRef: null as any, statusRef: null as any }))
vi.mock('@/composables/useKeyRotationGate', async () => {
  const { ref } = await import('vue')
  keyRotationGateMock.requiredRef = ref(false)
  keyRotationGateMock.statusRef = ref(null)
  return {
    useKeyRotationGate: () => ({
      required: keyRotationGateMock.requiredRef,
      status: keyRotationGateMock.statusRef,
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

async function mountBilling(initialPath = '/billing') {
  const pinia = createPinia()
  setActivePinia(pinia)
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/billing', name: 'Billing', component: BillingView },
      { path: '/orders', name: 'OrderList', component: BillingView },
      { path: '/:pathMatch(.*)*', component: { template: '<div />' } },
    ],
  })
  await router.push(initialPath)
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
  authState.refreshUser.mockReset().mockResolvedValue(undefined)
  appState.showError.mockReset()
  appState.showSuccess.mockReset()
  appState.showWarning.mockReset()
  if (keyRotationGateMock.requiredRef) keyRotationGateMock.requiredRef.value = false
  if (keyRotationGateMock.statusRef) keyRotationGateMock.statusRef.value = null
  getMyOrdersMock.mockReset().mockResolvedValue({ data: { items: [], total: 0 } })
  getRefundEligibleProvidersMock.mockReset().mockResolvedValue({ data: { provider_instance_ids: [] } })
  cancelOrderMock.mockReset().mockResolvedValue({ data: {} })
  requestRefundMock.mockReset().mockResolvedValue({ data: {} })
  getRedeemHistoryMock.mockReset().mockResolvedValue({ items: [], total: 0 })
  getDepositHistoryMock.mockReset().mockResolvedValue([])
  getDashboardStatsMock.mockReset().mockResolvedValue({ today_actual_cost: 0 })
  apiGetMock.mockReset().mockResolvedValue({ data: { items: [] } })
  apiPostMock.mockReset().mockResolvedValue({ data: {} })
})

describe('BillingView', () => {
  it('renders the billing sections cleanly with exhausted balance indicator and zero invoice API calls when invoice_enabled is false', async () => {
    const { wrapper } = await mountBilling()

    expect(wrapper.get('[data-testid="billing-balance-amount"]').text()).toBe('$0.00')
    expect(wrapper.get('[data-testid="billing-balance-status"]').text()).toContain('billing.balanceExhausted')
    expect(wrapper.find('[data-testid="billing-recharges-empty"]').exists()).toBe(true)
    // #870: no invoice section / apply button at all while invoicing is off (payment stays on).
    expect(wrapper.find('[data-testid="billing-invoices-section"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="billing-apply-invoice-btn"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="billing-ledger-empty"]').exists()).toBe(true)
    expect(apiGetMock).not.toHaveBeenCalled()
  })

  describe('#870 invoice gating on eligible rows', () => {
    const eligibleOrder = {
      id: 61001,
      out_trade_no: 'ORD-61001',
      amount: 100,
      pay_amount: 100,
      currency: 'CNY',
      payment_type: 'wxpay',
      status: 'COMPLETED',
      refund_amount: 0,
      created_at: '2026-12-04T05:00:00Z',
    }
    const eligibleRedeem = {
      id: 9201,
      code: 'RDM-BAL-30',
      type: 'balance',
      value: 30,
      status: 'used',
      used_at: '2026-12-04T03:00:00Z',
      created_at: '2026-12-04T03:00:00Z',
      invoice_eligible: true,
      invoice_amount_cny: 30,
    }

    const mountWithEligibleRows = async (invoiceEnabled: boolean) => {
      appState.cachedPublicSettings = {
        payment_enabled: true,
        crypto_enabled: false,
        invoice_enabled: invoiceEnabled,
      }
      authState.user = { id: 7, email: 'user@example.test', balance: 130, frozen_balance: 0 }
      getMyOrdersMock.mockResolvedValue({ data: { items: [eligibleOrder], total: 1 } })
      getRedeemHistoryMock.mockResolvedValue({ items: [eligibleRedeem], total: 1 })
      return mountBilling()
    }

    it('hides every invoice affordance when invoice_enabled is false', async () => {
      const { wrapper } = await mountWithEligibleRows(false)

      expect(wrapper.text()).toContain('ORD-61001')
      expect(wrapper.find('[data-testid="billing-invoices-section"]').exists()).toBe(false)
      expect(wrapper.find('[data-testid="billing-apply-invoice-btn"]').exists()).toBe(false)
      expect(wrapper.find('[data-testid="recharge-select-order-61001"]').exists()).toBe(false)
      expect(wrapper.find('[data-testid="recharge-apply-order-61001"]').exists()).toBe(false)
      expect(wrapper.text()).not.toContain('invoice.orderEligible')
      expect(wrapper.text()).not.toContain('invoice.ordersSelectionHint')
      expect(
        wrapper
          .findAllComponents({ name: 'HelpTooltip' })
          .some(c => c.props('content') === 'billing.ledger.subtitle')
      ).toBe(true)
      expect(apiGetMock).not.toHaveBeenCalledWith('/payment/invoices', expect.anything())
    })

    it('keeps the invoice section and per-row apply actions when invoice_enabled is true', async () => {
      const { wrapper } = await mountWithEligibleRows(true)

      expect(wrapper.find('[data-testid="billing-invoices-section"]').exists()).toBe(true)
      expect(wrapper.find('[data-testid="billing-apply-invoice-btn"]').exists()).toBe(true)
      expect(wrapper.find('[data-testid="recharge-select-order-61001"]').exists()).toBe(true)
      expect(wrapper.find('[data-testid="recharge-apply-order-61001"]').exists()).toBe(true)
      expect(wrapper.text()).toContain('invoice.orderEligible')
      expect(
        wrapper
          .findAllComponents({ name: 'HelpTooltip' })
          .some(c => c.props('content') === 'invoice.ordersSelectionHint')
      ).toBe(true)
      expect(apiGetMock).toHaveBeenCalledWith('/payment/invoices', { params: { page: 1, page_size: 10 } })
    })
  })

  it('fetches live invoices on both main site and subsites when invoice_enabled is true and hides when false', async () => {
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

    // Subsite with invoice_enabled=true must ALSO show invoice section and allow selecting completed CNY orders
    appState.subsiteId = 55
    getMyOrdersMock.mockResolvedValue({
      data: {
        items: [
          {
            id: 501,
            out_trade_no: 'ORD-SUB-501',
            order_type: 'balance',
            amount: 120,
            pay_amount: 120,
            currency: 'CNY',
            payment_type: 'alipay',
            status: 'COMPLETED',
            subsite_id: 55,
            created_at: '2026-12-14T01:00:00Z',
            completed_at: '2026-12-14T01:01:00Z',
          },
        ],
        total: 1,
        page_size: 20,
      },
    })
    apiGetMock.mockClear()
    const { wrapper: subWrapper } = await mountBilling()
    expect(subWrapper.find('[data-testid="billing-invoices-section"]').exists()).toBe(true)
    expect(apiGetMock).toHaveBeenCalledWith('/payment/invoices', { params: { page: 1, page_size: 10 } })
    expect(subWrapper.find('[data-testid="recharge-select-order-501"]').exists()).toBe(true)
    expect(subWrapper.find('[data-testid="recharge-apply-order-501"]').exists()).toBe(true)
    expect(subWrapper.text()).toContain('invoice.orderEligible')
    subWrapper.unmount()

    // Subsite with invoice_enabled=false must hide invoice section
    appState.cachedPublicSettings = {
      payment_enabled: true,
      crypto_enabled: false,
      invoice_enabled: false,
    }
    apiGetMock.mockClear()
    const { wrapper: subDisabledWrapper } = await mountBilling()
    expect(subDisabledWrapper.find('[data-testid="billing-invoices-section"]').exists()).toBe(false)
    expect(apiGetMock).not.toHaveBeenCalled()
    subDisabledWrapper.unmount()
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

      // Case 3: valid PDF passes and cleans up blob URL after timeout
      await dlBtn!.trigger('click')
      await flushPromises()
      expect(createObjectUrlSpy).toHaveBeenCalledTimes(1)
      await vi.waitFor(() => expect(revokeObjectUrlSpy).toHaveBeenCalledTimes(1), { timeout: 2000 })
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

  it('R4: supports 5-option ledger filter and eliminates crypto & payment_balance shadow duplication', async () => {
    appState.cachedPublicSettings = {
      payment_enabled: true,
      crypto_enabled: true,
      invoice_enabled: true,
    }
    authState.user = { id: 7, email: 'user@example.test', balance: 200, frozen_balance: 0 }
    getMyOrdersMock.mockResolvedValue({
      data: {
        items: [
          {
            id: 51005,
            out_trade_no: 'ORD-ONLINE-51005',
            amount: 100,
            pay_amount: 100.6,
            currency: 'CNY',
            payment_type: 'wxpay',
            status: 'COMPLETED',
            created_at: '2026-12-04T05:00:00Z',
          },
          {
            id: 51004,
            out_trade_no: 'ORD-CRYPTO-SHADOW',
            amount: 30,
            pay_amount: 30,
            currency: 'USDT',
            payment_type: 'crypto',
            status: 'COMPLETED',
            created_at: '2026-12-04T04:00:00Z',
          },
        ],
        total: 2,
      },
    })
    getDepositHistoryMock.mockResolvedValue([
      {
        chain: 'ethereum',
        tx_hash: '0xabc123',
        token: 'USDT',
        amount: '30',
        status: 'credited',
        credited: 30,
        created_at: '2026-12-04T04:30:00Z',
      },
    ])
    getRedeemHistoryMock.mockResolvedValue({
      items: [
        {
          id: 9104,
          code: 'SHADOW-PAY-BAL',
          type: 'payment_balance',
          value: 100,
          status: 'used',
          notes: 'Shadow payment_balance',
          used_at: '2026-12-04T05:00:00Z',
          created_at: '2026-12-04T05:00:00Z',
        },
        {
          id: 9105,
          code: 'RDM-BAL-40',
          type: 'balance',
          value: 40,
          status: 'used',
          used_at: '2026-12-04T03:00:00Z',
          created_at: '2026-12-04T03:00:00Z',
          invoice_eligible: true,
          invoice_amount_cny: 40,
        },
        {
          id: 9106,
          code: 'RDM-ADM-60',
          type: 'admin_balance',
          value: 60,
          status: 'used',
          notes: 'Admin Topup 60',
          used_at: '2026-12-04T02:00:00Z',
          created_at: '2026-12-04T02:00:00Z',
          invoice_eligible: true,
          invoice_amount_cny: 60,
        },
      ],
      total: 3,
    })

    const { wrapper } = await mountBilling('/orders')
    const rechargeText = wrapper.get('[data-testid="billing-recharges-section"]').text()
    expect(rechargeText).toContain('ORD-ONLINE-51005')
    expect(rechargeText).not.toContain('ORD-CRYPTO-SHADOW')
    expect(rechargeText).toContain('USDT (Ethereum (ERC20))')

    const ledgerSection = wrapper.get('[data-testid="billing-ledger-section"]')
    expect(ledgerSection.text()).toContain('ORD-ONLINE-51005')
    expect(ledgerSection.text()).toContain('USDT · Ethereum (ERC20)')
    expect(ledgerSection.text()).toContain('RDM-BAL-40')
    expect(ledgerSection.text()).toContain('Admin Topup 60')
    expect(ledgerSection.text()).not.toContain('ORD-CRYPTO-SHADOW')
    expect(ledgerSection.text()).not.toContain('Shadow payment_balance')
    expect(ledgerSection.text()).not.toContain('SHADOW-PAY-BAL')

    // Switch across all 5 ledger filter options
    const filterTrigger = wrapper.get('[data-testid="billing-ledger-filter"] button')
    const pickFilter = async (label: string) => {
      await filterTrigger.trigger('click')
      await flushPromises()
      const opt = wrapper.findAll('[role="option"]').find((o) => o.text() === label)
      expect(opt, `missing ledger option ${label}`).toBeDefined()
      await opt!.trigger('click')
      await flushPromises()
    }

    await pickFilter('billing.ledger.filterPayment')
    expect(ledgerSection.text()).toContain('ORD-ONLINE-51005')
    expect(ledgerSection.text()).not.toContain('RDM-BAL-40')
    expect(ledgerSection.text()).not.toContain('Admin Topup 60')

    await pickFilter('billing.ledger.filterCrypto')
    expect(ledgerSection.text()).toContain('USDT · Ethereum (ERC20)')
    expect(ledgerSection.text()).not.toContain('ORD-ONLINE-51005')

    await pickFilter('billing.ledger.filterRedeem')
    expect(ledgerSection.text()).toContain('RDM-BAL-40')
    expect(ledgerSection.text()).not.toContain('Admin Topup 60')

    await pickFilter('billing.ledger.filterAdmin')
    expect(ledgerSection.text()).toContain('Admin Topup 60')
    expect(ledgerSection.text()).not.toContain('RDM-BAL-40')
  })

  it('R2 & R4: allows multi-selecting eligible orders and positive balance redeems while blocking admin_balance, negative, non-monetary, and crypto rows', async () => {
    appState.cachedPublicSettings = {
      payment_enabled: true,
      crypto_enabled: true,
      invoice_enabled: true,
    }
    authState.user = { id: 7, email: 'user@example.test', balance: 200, frozen_balance: 0 }
    getMyOrdersMock.mockResolvedValue({
      data: {
        items: [
          {
            id: 51005,
            out_trade_no: 'ORD-51005',
            amount: 100,
            pay_amount: 100.6,
            currency: 'CNY',
            payment_type: 'wxpay',
            status: 'COMPLETED',
            refund_amount: 0,
            created_at: '2026-12-04T05:00:00Z',
          },
        ],
        total: 1,
      },
    })
    getDepositHistoryMock.mockResolvedValue([
      {
        chain: 'ethereum',
        tx_hash: '0x111',
        token: 'USDT',
        amount: '10',
        status: 'credited',
        credited: 10,
        created_at: '2026-12-04T04:00:00Z',
      },
    ])
    getRedeemHistoryMock.mockResolvedValue({
      items: [
        {
          id: 9105,
          code: 'RDM-BAL-40',
          type: 'balance',
          value: 40,
          status: 'used',
          used_at: '2026-12-04T03:00:00Z',
          created_at: '2026-12-04T03:00:00Z',
          invoice_eligible: true,
          invoice_amount_cny: 40,
        },
        {
          id: 9106,
          code: 'RDM-ADM-60',
          type: 'admin_balance',
          value: 60,
          status: 'used',
          notes: 'Error refund +$60',
          used_at: '2026-12-04T02:00:00Z',
          created_at: '2026-12-04T02:00:00Z',
          // Even if stale/mock data sets invoice_eligible=true, frontend strictly blocks admin_balance.
          invoice_eligible: true,
          invoice_amount_cny: 60,
        },
        {
          id: 9101,
          code: 'RDM-NEG-ADJ',
          type: 'admin_balance',
          value: -5,
          status: 'used',
          used_at: '2026-12-04T01:00:00Z',
          created_at: '2026-12-04T01:00:00Z',
        },
      ],
      total: 3,
    })
    apiGetMock.mockImplementation((url: string) => {
      if (url === '/payment/invoices/options') {
        return Promise.resolve({
          data: {
            enabled: true,
            upstream_rates: { EXEMPT: 3 },
            user_rates: { EXEMPT: 4 },
            tax_rates: { default_normal: ['EXEMPT'] },
            surcharge_percent: 1,
            cny_to_balance_rate: 0,
            default_item: '技术服务费',
            min_amount_cny: 0.01,
            processing_days: '2-3',
            available_balance: 200,
            user_balance: 200,
            unsettled_balance: 0,
          },
        })
      }
      return Promise.resolve({ data: { items: [], total: 0 } })
    })

    const { wrapper } = await mountBilling()

    // Eligible rows render selection checkboxes; positive admin_balance, negative adjustment, and crypto rows never do
    expect(wrapper.find('[data-testid="invoice-select-item-order-51005"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="invoice-select-item-redeem-9105"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="invoice-select-item-redeem-9106"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="invoice-select-item-redeem-9101"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="invoice-select-item-crypto-0"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="billing-ledger-section"]').text()).toContain('Error refund +$60')

    // Multi-select order + positive balance redeem code
    await wrapper.get('[data-testid="invoice-select-item-order-51005"]').trigger('click')
    await wrapper.get('[data-testid="invoice-select-item-redeem-9105"]').trigger('click')
    await flushPromises()

    const mergeBar = wrapper.get('[data-testid="invoice-merge-bar"]')
    expect(mergeBar.text()).toContain('2')
    expect(mergeBar.text()).toContain('¥140.60')

    await wrapper.get('[data-testid="invoice-merge-submit-btn"]').trigger('click')
    await flushPromises()

    // InvoiceApplyModal opens with selected order + balance redeem item and never renders split formula
    expect(wrapper.text()).toContain('invoice.applyModal.title')
    expect(wrapper.text()).toContain('RDM-BAL-40')
    expect(wrapper.text()).not.toContain('（上游 + 平台附加）')
  })

  it('mounts KeyRotationGateNotice when key rotation is required while keeping read-only billing history visible and guarding invoice submission', async () => {
    keyRotationGateMock.requiredRef.value = true
    keyRotationGateMock.statusRef.value = { required: true, pending_key_count: 1, active_key_count: 1 }
    appState.cachedPublicSettings = {
      payment_enabled: true,
      crypto_enabled: false,
      invoice_enabled: true,
    }
    getMyOrdersMock.mockResolvedValue({
      data: {
        items: [
          {
            id: 51005,
            out_trade_no: 'ORD-VISIBLE-51005',
            amount: 100,
            pay_amount: 100,
            currency: 'CNY',
            payment_type: 'alipay',
            status: 'COMPLETED',
            refund_amount: 0,
            created_at: '2026-12-04T05:00:00Z',
          },
        ],
        total: 1,
      },
    })

    const { wrapper } = await mountBilling()
    expect(wrapper.find('[data-testid="key-rotation-gate-notice"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="billing-recharges-section"]').text()).toContain('ORD-VISIBLE-51005')

    // Attempting to apply for an invoice while gated shows remediation error instead of opening modal
    await wrapper.get('[data-testid="billing-apply-invoice-btn"]').trigger('click')
    await flushPromises()
    expect(appState.showError).toHaveBeenCalledWith('keyRotationGate.description')
    expect(wrapper.text()).not.toContain('invoice.applyModal.title')
  })

  it('surfaces explicit error states with retry buttons instead of pretending history is empty when API requests fail', async () => {
    appState.cachedPublicSettings = {
      payment_enabled: true,
      crypto_enabled: false,
      invoice_enabled: true,
    }
    getMyOrdersMock.mockRejectedValue({ status: 500, message: 'Request failed with status code 500' })
    getRedeemHistoryMock.mockRejectedValue({ status: 500, message: 'Network Error' })
    apiGetMock.mockRejectedValue({ status: 500, message: 'Request failed with status code 500' })

    const { wrapper } = await mountBilling()
    expect(wrapper.find('[data-testid="billing-recharges-error"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="billing-recharges-error"]').text()).toContain('billing.loadFailed')
    expect(wrapper.find('[data-testid="billing-recharges-empty"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="billing-invoices-error"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="billing-invoices-error"]').text()).toContain('billing.loadFailed')
    expect(wrapper.find('[data-testid="billing-invoices-empty"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="billing-ledger-error"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="billing-ledger-error"]').text()).toContain('billing.loadFailed')
    expect(wrapper.find('[data-testid="billing-ledger-empty"]').exists()).toBe(false)

    // Clicking Apply Invoice while load failed shows loadFailed instead of misleading noEligibleHint
    await wrapper.get('[data-testid="billing-apply-invoice-btn"]').trigger('click')
    await flushPromises()
    expect(appState.showError).toHaveBeenCalledWith('billing.loadFailed')

    // Retry button clears error and renders loaded records
    apiGetMock.mockResolvedValue({
      data: {
        items: [
          {
            id: 201,
            invoice_no: 'INV-RETRY-201',
            buyer_name: 'Retry Corp',
            status: 'COMPLETED',
            invoice_amount_cny: 50,
            downloadable: false,
            created_at: '2026-12-04T04:00:00Z',
          },
        ],
        total: 1,
      },
    })
    await wrapper.get('[data-testid="billing-invoices-retry"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="billing-invoices-error"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="billing-invoices-section"]').text()).toContain('Retry Corp')
  })

  it('R2: renders redeem_items alongside orders in invoice detail modal without split formula', async () => {
    appState.cachedPublicSettings = {
      payment_enabled: true,
      crypto_enabled: false,
      invoice_enabled: true,
    }
    const detailRecord = {
      id: 7109,
      invoice_no: 'INV-7109',
      buyer_name: 'Detail Corp',
      category: 'normal',
      seller: 'default',
      tax_rate: 'EXEMPT',
      item_name: '技术服务费',
      status: 'PENDING_REVIEW',
      red_flush_status: 'NONE',
      order_count: 2,
      invoice_amount_cny: 160,
      user_fee_rate: 4,
      upstream_fee_rate: 3,
      surcharge_fee_rate: 1,
      fee_amount_cny: 6.4,
      fee_balance_amount: 6.4,
      downloadable: false,
      created_at: '2026-12-04T04:00:00Z',
      orders: [
        { id: 1, payment_order_id: 51005, order_out_trade_no: 'ORD-51005', order_pay_amount_cny: 100 },
      ],
      redeem_items: [
        { id: 2, redeem_code_id: 9106, code_display: 'DEMO-ADMIN-60', redeem_type: 'admin_balance', item_pay_amount_cny: 60 },
      ],
    }
    apiGetMock.mockImplementation((url: string) => {
      if (url === '/payment/invoices/7109') {
        return Promise.resolve({ data: detailRecord })
      }
      return Promise.resolve({ data: { items: [detailRecord], total: 1 } })
    })

    const { wrapper } = await mountBilling()
    const detailBtn = wrapper.findAll('button').find((b) => b.text().includes('invoice.actions.details'))
    expect(detailBtn).toBeDefined()
    await detailBtn!.trigger('click')
    await flushPromises()

    expect(wrapper.text()).toContain('ORD-51005')
    expect(wrapper.text()).toContain('DEMO-ADMIN-60')
    expect(wrapper.text()).toContain('invoice.redeemTypes.admin_balance')
    expect(wrapper.text()).not.toContain('3% + 1%')
  })

  it('renders unified multi-channel quick recharge grid in balance card gated by payment_enabled and crypto_enabled', async () => {
    appState.cachedPublicSettings = {
      payment_enabled: true,
      crypto_enabled: true,
      invoice_enabled: false,
    }
    const first = await mountBilling()
    expect(first.wrapper.find('[data-testid="billing-recharge-channels"]').exists()).toBe(true)
    expect(first.wrapper.get('[data-testid="billing-recharge-cta"]').attributes('href')).toBe('/purchase')
    expect(first.wrapper.get('[data-testid="billing-crypto-cta"]').attributes('href')).toBe('/deposit')
    expect(first.wrapper.get('[data-testid="billing-redeem-cta"]').attributes('href')).toBe('/redeem')
    first.wrapper.unmount()

    appStoreSingleton = null
    appState.cachedPublicSettings = {
      payment_enabled: false,
      crypto_enabled: false,
      invoice_enabled: false,
    }
    const second = await mountBilling()
    expect(second.wrapper.find('[data-testid="billing-recharge-cta"]').exists()).toBe(false)
    expect(second.wrapper.find('[data-testid="billing-crypto-cta"]').exists()).toBe(false)
    expect(second.wrapper.find('[data-testid="billing-redeem-cta"]').exists()).toBe(true)
  })

  it('wraps recharge, invoice, and ledger lists with their pagination inside elevated rounded-2xl cards', async () => {
    appState.cachedPublicSettings = {
      payment_enabled: true,
      crypto_enabled: false,
      invoice_enabled: true,
    }
    const order = {
      id: 61001,
      out_trade_no: 'ORD-CARD-61001',
      amount: 100,
      pay_amount: 100,
      currency: 'CNY',
      payment_type: 'alipay',
      status: 'COMPLETED',
      refund_amount: 0,
      created_at: '2026-12-10T08:00:00Z',
    }
    getMyOrdersMock.mockResolvedValue({ data: { items: [order], total: 1 } })
    getRedeemHistoryMock.mockResolvedValue({
      items: [
        {
          id: 9201,
          code: 'CARD-REDEEM-01',
          type: 'balance',
          value: 50,
          used_at: '2026-12-10T09:00:00Z',
        },
      ],
      total: 1,
    })
    apiGetMock.mockImplementation((url: string) => {
      if (url === '/payment/invoices/options') {
        return Promise.resolve({
          data: {
            enabled: true,
            user_rates: { default_normal: 0 },
            tax_rates: { default_normal: ['EXEMPT'] },
            cny_to_balance_rate: 7.2,
            default_item: '技术服务费',
          },
        })
      }
      return Promise.resolve({
        data: {
          items: [
            {
              id: 8101,
              invoice_no: 'INV-CARD-8101',
              buyer_name: 'Card Corp',
              invoice_amount_cny: 100,
              status: 'ISSUED',
              created_at: '2026-12-10T10:00:00Z',
            },
          ],
          total: 1,
        },
      })
    })

    const { wrapper } = await mountBilling()
    for (const testId of ['billing-recharges-card', 'billing-invoices-card', 'billing-ledger-card']) {
      const card = wrapper.get(`[data-testid="${testId}"]`)
      expect(card.classes()).toContain('rounded-2xl')
      expect(card.classes()).toContain('border')
      expect(card.classes()).toContain('bg-default')
      expect(card.find('ul').exists()).toBe(true)
      expect(card.find('ul').classes()).not.toContain('border-y')
    }
    // Pagination for Section 2 sits inside the recharge records card
    expect(wrapper.get('[data-testid="billing-recharges-card"]').findComponent({ name: 'Pagination' }).exists()).toBe(true)
  })

  describe('refund request balance freeze UX', () => {
    const refundableBalanceOrder = {
      id: 72001,
      out_trade_no: 'ORD-REFUND-72001',
      order_type: 'balance',
      amount: 80,
      pay_amount: 80,
      currency: 'CNY',
      payment_type: 'alipay',
      provider_instance_id: 'inst-refund-1',
      status: 'COMPLETED',
      refund_amount: 0,
      created_at: '2026-12-17T08:00:00Z',
    }

    it('renders frozen balance indicator and blocks refund submit when available balance is insufficient', async () => {
      authState.user = { id: 7, email: 'user@example.test', balance: 40, frozen_balance: 35 }
      getMyOrdersMock.mockResolvedValue({ data: { items: [refundableBalanceOrder], total: 1 } })
      getRefundEligibleProvidersMock.mockResolvedValue({
        data: { provider_instance_ids: ['inst-refund-1'] },
      })

      const { wrapper } = await mountBilling()

      expect(wrapper.get('[data-testid="billing-frozen-balance"]').text()).toContain('$35.00')

      const refundBtn = wrapper
        .findAll('button')
        .find((b) => b.text().includes('payment.orders.requestRefund'))
      expect(refundBtn).toBeDefined()
      await refundBtn!.trigger('click')
      await flushPromises()

      expect(wrapper.find('[data-testid="user-refund-freeze-notice"]').exists()).toBe(false)
      expect(wrapper.get('[data-testid="user-refund-available-balance"]').text()).toContain('$40.00')
      expect(wrapper.find('[data-testid="user-refund-insufficient-balance-alert"]').exists()).toBe(true)

      const textarea = wrapper.get('[data-testid="user-refund-request-dialog"] textarea')
      await textarea.setValue('need refund')
      await flushPromises()

      const submitBtn = wrapper.get('[data-testid="user-refund-submit-btn"]')
      expect(submitBtn.attributes('disabled')).toBeDefined()
      await submitBtn.trigger('click')
      await flushPromises()
      expect(requestRefundMock).not.toHaveBeenCalled()
    })

    it('submits refund request and refreshes user balance when available balance covers order amount', async () => {
      authState.user = { id: 7, email: 'user@example.test', balance: 100, frozen_balance: 0 }
      getMyOrdersMock.mockResolvedValue({ data: { items: [refundableBalanceOrder], total: 1 } })
      getRefundEligibleProvidersMock.mockResolvedValue({
        data: { provider_instance_ids: ['inst-refund-1'] },
      })

      const { wrapper } = await mountBilling()

      const refundBtn = wrapper
        .findAll('button')
        .find((b) => b.text().includes('payment.orders.requestRefund'))
      expect(refundBtn).toBeDefined()
      await refundBtn!.trigger('click')
      await flushPromises()

      expect(wrapper.find('[data-testid="user-refund-freeze-notice"]').exists()).toBe(false)
      expect(wrapper.find('[data-testid="user-refund-insufficient-balance-alert"]').exists()).toBe(false)

      const textarea = wrapper.get('[data-testid="user-refund-request-dialog"] textarea')
      await textarea.setValue('duplicate recharge')
      await flushPromises()

      const submitBtn = wrapper.get('[data-testid="user-refund-submit-btn"]')
      expect(submitBtn.attributes('disabled')).toBeUndefined()
      await submitBtn.trigger('click')
      await flushPromises()

      expect(requestRefundMock).toHaveBeenCalledWith(72001, { reason: 'duplicate recharge' })
      expect(authState.refreshUser).toHaveBeenCalledWith({ force: true, bypassInflight: true })
    })

    it('shows auto-refund success toast when backend executes original-route refund immediately', async () => {
      authState.user = { id: 7, email: 'user@example.test', balance: 100, frozen_balance: 0 }
      getMyOrdersMock.mockResolvedValue({ data: { items: [refundableBalanceOrder], total: 1 } })
      getRefundEligibleProvidersMock.mockResolvedValue({
        data: { provider_instance_ids: ['inst-refund-1'] },
      })
      requestRefundMock.mockResolvedValueOnce({
        data: {
          message: '已自动发起原路退款',
          auto_refund_status: 'refunded',
          order_status: 'REFUNDED',
          refund_amount: 50,
          balance_deducted: 50,
        },
      })

      const { wrapper } = await mountBilling()
      const refundBtn = wrapper
        .findAll('button')
        .find((b) => b.text().includes('payment.orders.requestRefund'))
      await refundBtn!.trigger('click')
      await flushPromises()

      await wrapper.get('[data-testid="user-refund-request-dialog"] textarea').setValue('auto refund test')
      await wrapper.get('[data-testid="user-refund-submit-btn"]').trigger('click')
      await flushPromises()

      expect(appState.showSuccess).toHaveBeenCalledWith('billing.rechargeRecords.refundAutoSuccess')
      expect(appState.showWarning).not.toHaveBeenCalled()
      expect(appState.showError).not.toHaveBeenCalled()
      expect(wrapper.find('[data-testid="user-refund-request-dialog"]').exists()).toBe(false)
      expect(authState.refreshUser).toHaveBeenCalledWith({ force: true, bypassInflight: true })
    })

    it('renders calm pending-reconciliation warning state without false success or error crash', async () => {
      authState.user = { id: 7, email: 'user@example.test', balance: 100, frozen_balance: 0 }
      getMyOrdersMock.mockResolvedValue({ data: { items: [refundableBalanceOrder], total: 1 } })
      getRefundEligibleProvidersMock.mockResolvedValue({
        data: { provider_instance_ids: ['inst-refund-1'] },
      })
      requestRefundMock.mockResolvedValueOnce({
        data: {
          message: '退款发起结果待确认，冻结余额暂保留待核对',
          auto_refund_status: 'pending_reconciliation',
          order_status: 'REFUND_PENDING',
          refund_amount: 50,
        },
      })

      const { wrapper } = await mountBilling()
      const refundBtn = wrapper
        .findAll('button')
        .find((b) => b.text().includes('payment.orders.requestRefund'))
      await refundBtn!.trigger('click')
      await flushPromises()

      await wrapper.get('[data-testid="user-refund-request-dialog"] textarea').setValue('timeout case')
      await wrapper.get('[data-testid="user-refund-submit-btn"]').trigger('click')
      await flushPromises()

      expect(appState.showWarning).toHaveBeenCalledWith(
        'billing.rechargeRecords.refundPendingReconciliation',
        6000,
      )
      expect(appState.showSuccess).not.toHaveBeenCalled()
      expect(appState.showError).not.toHaveBeenCalled()
      expect(wrapper.find('[data-testid="user-refund-pending-reconciliation-alert"]').exists()).toBe(true)
      expect(wrapper.find('[data-testid="user-refund-submit-btn"]').exists()).toBe(false)
      expect(authState.refreshUser).toHaveBeenCalledWith({ force: true, bypassInflight: true })

      await wrapper.get('[data-testid="user-refund-pending-close-btn"]').trigger('click')
      await flushPromises()
      expect(wrapper.find('[data-testid="user-refund-request-dialog"]').exists()).toBe(false)
    })

    it('shows manual-review limit notice when refund amount exceeds auto-refund cap', async () => {
      authState.user = { id: 7, email: 'user@example.test', balance: 100, frozen_balance: 0 }
      getMyOrdersMock.mockResolvedValue({ data: { items: [refundableBalanceOrder], total: 1 } })
      getRefundEligibleProvidersMock.mockResolvedValue({
        data: { provider_instance_ids: ['inst-refund-1'] },
      })
      requestRefundMock.mockResolvedValueOnce({
        data: {
          message: '退款金额超出自动退款限额，已转人工审核',
          auto_refund_status: 'manual_review',
          auto_refund_fallback_reason: 'amount_exceeds_limit',
          order_status: 'REFUND_REQUESTED',
          refund_amount: 50,
        },
      })

      const { wrapper } = await mountBilling()
      const refundBtn = wrapper
        .findAll('button')
        .find((b) => b.text().includes('payment.orders.requestRefund'))
      await refundBtn!.trigger('click')
      await flushPromises()

      await wrapper.get('[data-testid="user-refund-request-dialog"] textarea').setValue('large refund')
      await wrapper.get('[data-testid="user-refund-submit-btn"]').trigger('click')
      await flushPromises()

      expect(appState.showSuccess).toHaveBeenCalledWith('billing.rechargeRecords.refundManualReviewLimit')
      expect(wrapper.find('[data-testid="user-refund-request-dialog"]').exists()).toBe(false)
    })

    it('surfaces confirmed gateway rejection with sanitized reason and refreshes thawed balance', async () => {
      authState.user = { id: 7, email: 'user@example.test', balance: 100, frozen_balance: 0 }
      getMyOrdersMock.mockResolvedValue({ data: { items: [refundableBalanceOrder], total: 1 } })
      getRefundEligibleProvidersMock.mockResolvedValue({
        data: { provider_instance_ids: ['inst-refund-1'] },
      })
      requestRefundMock.mockRejectedValueOnce({
        status: 400,
        reason: 'AUTO_REFUND_FAILED',
        message: '退款发起失败：channel insufficient settlement balance',
        metadata: {
          sanitized_reason: 'channel insufficient settlement balance',
          order_status: 'COMPLETED',
        },
      })

      const { wrapper } = await mountBilling()
      const refundBtn = wrapper
        .findAll('button')
        .find((b) => b.text().includes('payment.orders.requestRefund'))
      await refundBtn!.trigger('click')
      await flushPromises()

      await wrapper.get('[data-testid="user-refund-request-dialog"] textarea').setValue('gateway reject')
      await wrapper.get('[data-testid="user-refund-submit-btn"]').trigger('click')
      await flushPromises()

      const expectedErr = 'payment.errors.AUTO_REFUND_FAILED:{"sanitized_reason":"channel insufficient settlement balance"}'
      expect(appState.showError).toHaveBeenCalledWith(expectedErr)
      expect(appState.showSuccess).not.toHaveBeenCalled()
      expect(wrapper.get('[data-testid="user-refund-error-alert"]').text()).toContain(expectedErr)
      expect(authState.refreshUser).toHaveBeenCalledWith({ force: true, bypassInflight: true })
    })

    it('surfaces backend BALANCE_NOT_ENOUGH error inline and refreshes balance', async () => {
      authState.user = { id: 7, email: 'user@example.test', balance: 100, frozen_balance: 0 }
      getMyOrdersMock.mockResolvedValue({ data: { items: [refundableBalanceOrder], total: 1 } })
      getRefundEligibleProvidersMock.mockResolvedValue({
        data: { provider_instance_ids: ['inst-refund-1'] },
      })
      requestRefundMock.mockRejectedValueOnce({
        status: 400,
        reason: 'BALANCE_NOT_ENOUGH',
        message: '余额不足，无法申请退款',
      })

      const { wrapper } = await mountBilling()
      const refundBtn = wrapper
        .findAll('button')
        .find((b) => b.text().includes('payment.orders.requestRefund'))
      await refundBtn!.trigger('click')
      await flushPromises()

      await wrapper.get('[data-testid="user-refund-request-dialog"] textarea').setValue('race balance drop')
      await wrapper.get('[data-testid="user-refund-submit-btn"]').trigger('click')
      await flushPromises()

      expect(appState.showError).toHaveBeenCalledWith(
        expect.stringContaining('payment.errors.BALANCE_NOT_ENOUGH'),
      )
      expect(wrapper.get('[data-testid="user-refund-error-alert"]').text()).toContain(
        'payment.errors.BALANCE_NOT_ENOUGH',
      )
      expect(authState.refreshUser).toHaveBeenCalledWith({ force: true, bypassInflight: true })
    })
  })
})
