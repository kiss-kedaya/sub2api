import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import DepositView from '../DepositView.vue'

const mocks = vi.hoisted(() => ({
  getDepositInfo: vi.fn(),
  getDepositHistory: vi.fn(),
  getDepositNetworkStatus: vi.fn(),
  verifyUserDepositTx: vi.fn(),
  getActiveSharedDepositOrders: vi.fn(),
  listSharedDepositOrders: vi.fn(),
  createSharedDepositOrder: vi.fn(),
  getSharedDepositOrder: vi.fn(),
  cancelSharedDepositOrder: vi.fn(),
  copy: vi.fn(),
  refreshUser: vi.fn(),
  showSuccess: vi.fn(),
  showError: vi.fn(),
  user: null as { id: number; balance_disabled?: boolean } | null
}))

vi.mock('@/api/crypto', () => ({
  getDepositInfo: mocks.getDepositInfo,
  getDepositHistory: mocks.getDepositHistory,
  getDepositNetworkStatus: mocks.getDepositNetworkStatus,
  verifyUserDepositTx: mocks.verifyUserDepositTx,
  getActiveSharedDepositOrders: mocks.getActiveSharedDepositOrders,
  listSharedDepositOrders: mocks.listSharedDepositOrders,
  createSharedDepositOrder: mocks.createSharedDepositOrder,
  getSharedDepositOrder: mocks.getSharedDepositOrder,
  cancelSharedDepositOrder: mocks.cancelSharedDepositOrder
}))
vi.mock('@/composables/useClipboard', () => ({ useClipboard: () => ({ copyToClipboard: mocks.copy }) }))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => ({ get user() { return mocks.user }, refreshUser: mocks.refreshUser, isSimpleMode: false }) }))
vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showSuccess: mocks.showSuccess,
    showError: mocks.showError,
    contactInfo: '',
    cachedPublicSettings: { crypto_enabled: true, payment_enabled: true }
  })
}))
vi.mock('qrcode', () => ({ default: { toCanvas: vi.fn().mockResolvedValue(undefined) } }))
vi.mock('vue-i18n', async (original) => ({
  ...(await original<typeof import('vue-i18n')>()),
  useI18n: () => ({ t: (key: string, params?: Record<string, unknown>) => key + (params ? JSON.stringify(params) : '') })
}))
vi.mock('@/components/layout/AppLayout.vue', () => ({ default: { template: '<main><slot /></main>' } }))
vi.mock('@/composables/useKeyRotationGate', async () => {
  const { ref } = await import('vue')
  return {
    useKeyRotationGate: () => ({ required: ref(false), status: ref(null), refresh: vi.fn() })
  }
})
vi.mock('@/api/keyRotationGate', () => ({ isKeyRotationRequiredError: () => false }))

enableAutoUnmount(afterEach)

const sharedBlock = {
  enabled: true,
  min_amount: 10,
  max_amount: 5000,
  order_ttl_minutes: 15,
  amount_step: '0.01',
  max_active_orders_per_user: 1,
  rate_source: 'custom' as const,
  rate: 6.7,
  bonus_percent: 0,
  chains: [{ chain: 'bsc', tokens: ['USDT', 'USDC'], confirmations: 3, eta_seconds: 35 }]
}

beforeEach(() => {
  vi.clearAllMocks()
  mocks.user = null
  mocks.getDepositHistory.mockResolvedValue([])
  mocks.getDepositNetworkStatus.mockResolvedValue([])
  mocks.getActiveSharedDepositOrders.mockResolvedValue({ orders: [], server_time: new Date().toISOString() })
  mocks.listSharedDepositOrders.mockResolvedValue({ items: [], total: 0, server_time: new Date().toISOString() })
})

async function mountWithRouter(initialUrl = '/deposit') {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/deposit', name: 'Deposit', component: { template: '<div />' } },
      { path: '/billing', name: 'Billing', component: { template: '<div />' } },
      { path: '/purchase', name: 'Purchase', component: { template: '<div />' } },
      { path: '/redeem', name: 'Redeem', component: { template: '<div />' } }
    ]
  })
  await router.push(initialUrl)
  await router.isReady()
  const wrapper = mount(DepositView, {
    global: {
      plugins: [router],
      stubs: {
        teleport: true,
        Icon: true,
        LoadingSpinner: true,
        KeyRotationGateNotice: true
      }
    }
  })
  await flushPromises()
  await vi.dynamicImportSettled()
  await flushPromises()
  return { wrapper, router }
}

describe('DepositView shared-address mode integration', () => {
  it('renders embedded SharedDepositCheckout directly in Shared-Address-only mode without switcher', async () => {
    mocks.getDepositInfo.mockResolvedValue({
      enabled: true,
      hd_enabled: false,
      chains: [],
      shared_address: sharedBlock,
      min_amount: 10,
      max_amount: 5000
    })

    const { wrapper } = await mountWithRouter('/deposit')
    await flushPromises()

    expect(wrapper.find('[data-testid="deposit-mode-switcher"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="deposit-shared-mode-badge"]').text()).toContain('deposit.sharedOrderMode')
    expect(wrapper.find('[data-testid="shared-deposit-checkout"]').exists()).toBe(true)
    expect(wrapper.find('.deposit-view__address-block').exists()).toBe(false)
    expect(mocks.getDepositHistory).not.toHaveBeenCalled()
  })

  it('shows segmented mode switcher when both HD and Shared-Address modes are enabled and syncs ?mode= query', async () => {
    mocks.getDepositInfo.mockResolvedValue({
      enabled: true,
      hd_enabled: true,
      chains: [{ chain: 'bsc', address: '0x' + '12'.repeat(20), tokens: ['USDT'] }],
      shared_address: sharedBlock,
      rate: 6.7,
      min_amount: 1,
      max_amount: 10000
    })

    const { wrapper, router } = await mountWithRouter('/deposit?mode=shared')
    await flushPromises()

    expect(wrapper.find('[data-testid="deposit-mode-switcher"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="deposit-mode-shared"]').attributes('aria-selected')).toBe('true')
    expect(wrapper.find('[data-testid="shared-deposit-checkout"]').exists()).toBe(true)
    expect(mocks.getDepositHistory).not.toHaveBeenCalled()

    await wrapper.get('[data-testid="deposit-mode-hd"]').trigger('click')
    await flushPromises()

    expect(router.currentRoute.value.query.mode).toBe('hd')
    expect(wrapper.get('[data-testid="deposit-mode-hd"]').attributes('aria-selected')).toBe('true')
    expect(wrapper.find('.deposit-view__address-block').exists()).toBe(true)
    expect(mocks.getDepositHistory).toHaveBeenCalledTimes(1)
  })

  it('propagates balance_disabled to embedded SharedDepositCheckout and blocks shared order submission', async () => {
    mocks.user = { id: 7, balance_disabled: true }
    mocks.getDepositInfo.mockResolvedValue({
      enabled: true,
      hd_enabled: false,
      chains: [],
      shared_address: sharedBlock,
      min_amount: 10,
      max_amount: 5000
    })

    const { wrapper } = await mountWithRouter('/deposit')
    await flushPromises()

    expect(wrapper.find('[data-testid="shared-balance-disabled-alert"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="shared-create-submit"]').attributes('disabled')).toBeDefined()
  })
})
