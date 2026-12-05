import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { clearCryptoGrant } from '@/composables/cryptoGrant'
import { enableAutoUnmount, flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import CryptoView from '../CryptoView.vue'

const mocks = vi.hoisted(() => ({
  get: vi.fn(),
  post: vi.fn(),
  put: vi.fn(),
  showSuccess: vi.fn(),
  showError: vi.fn(),
  showInfo: vi.fn()
}))

vi.mock('@/api/client', () => ({ apiClient: mocks }))
vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showSuccess: mocks.showSuccess, showError: mocks.showError, showInfo: mocks.showInfo })
}))
vi.mock('@/stores', () => ({
  useAppStore: () => ({ showSuccess: mocks.showSuccess, showError: mocks.showError, showInfo: mocks.showInfo })
}))
vi.mock('@/composables/useClipboard', () => ({ useClipboard: () => ({ copyToClipboard: vi.fn().mockResolvedValue(true) }) }))
vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string, params?: Record<string, unknown>) => key + (params ? JSON.stringify(params) : '') })
}))
vi.mock('@/components/layout/AppLayout.vue', () => ({ default: { template: '<div><slot /></div>' } }))
vi.mock('@/components/crypto/CryptoWalletSecurityPanel.vue', () => ({
  default: { name: 'CryptoWalletSecurityPanel', emits: ['change', 'recovered'], template: '<div />' }
}))
enableAutoUnmount(afterEach)

beforeEach(() => {
  vi.resetAllMocks()
  clearCryptoGrant()
  localStorage.setItem('auth_token', 'test-administrator-jwt-session')
  mocks.get.mockImplementation(async (path: string) => {
    if (path === '/user/bark') return { data: { data: { configured: true, enabled: true } } }
    if (path.endsWith('/security/status')) return { data: { enabled: true, feature_enabled: true, can_setup: true } }
    if (path.endsWith('/config')) {
      return {
        data: {
          data: {
            enabled: true,
            chains: ['bsc', 'ethereum'],
            rpc: {},
            rpc_configured: ['bsc'],
            sweep_global_threshold: 100,
            sweep_min_per_address: { bsc: 5 },
            gas_topup: { bsc: 0.002 },
            hot_wallet_evm: '0x1234567890123456789012345678901234567890',
            hot_wallet_solana: '',
            hot_index: 0,
            sweep_auto: false,
            auto_gas_on_deposit: true,
            sweep_concurrency: 4,
            confirmations: { bsc: 3 },
            scan_range: { bsc: 2000 },
            scan_concurrency: {},
            credit_min_amount: 1,
            credit_max_amount: 10000,
            credit_multiplier: 6.7,
            credit_bonus_percent: 0,
            credit_rate_mode: 'custom',
            native_price_url: ''
          }
        },
        status: 200
      }
    }
    if (path.endsWith('/wallet/status')) {
      return { data: { data: { ok: true, configured: true, ready: true, enabled: true } }, status: 200 }
    }
    if (path.endsWith('/addresses')) {
      return { data: { data: { items: [], total: 0, summary: { address_count: 0, deposit_count: 0, credited_total: 0, swept_total: 0 } } }, status: 200 }
    }
    if (path.endsWith('/deposits')) {
      return { data: { data: { items: [], summary: { total: 0, credited: 0, pending: 0, ignored: 0, amount: 0 } } }, status: 200 }
    }
    return { data: { data: [] }, status: 200 }
  })
})

afterEach(() => {
  clearCryptoGrant()
})

async function openConfigTab(): Promise<VueWrapper> {
  const wrapper = mount(CryptoView, { global: { stubs: { teleport: true } } })
  await flushPromises()
  const cfgTab = wrapper.findAll('[role="tab"]').find(item => item.text() === 'admin.crypto.tabConfig')
  if (!cfgTab) throw new Error('Missing config tab')
  await cfgTab.trigger('mousedown', { button: 0 })
  await flushPromises()
  return wrapper
}

describe('CryptoView collapsible #config layout', () => {
  it('opens primary sections by default, folds secondary sections with mounted DOM, and toggles expand/collapse all', async () => {
    const wrapper = await openConfigTab()

    // Sections 1-3 default open
    expect(wrapper.get('[data-testid="crypto-section-channel-toggle"]').attributes('aria-expanded')).toBe('true')
    expect(wrapper.get('[data-testid="crypto-section-shared-address-toggle"]').attributes('aria-expanded')).toBe('true')
    expect(wrapper.get('[data-testid="crypto-section-credit-rate-toggle"]').attributes('aria-expanded')).toBe('true')

    // Sections 4-8 default collapsed
    expect(wrapper.get('[data-testid="crypto-section-wallet-toggle"]').attributes('aria-expanded')).toBe('false')
    expect(wrapper.get('[data-testid="crypto-section-rpc-toggle"]').attributes('aria-expanded')).toBe('false')
    expect(wrapper.get('[data-testid="crypto-section-gas-toggle"]').attributes('aria-expanded')).toBe('false')
    expect(wrapper.get('[data-testid="crypto-section-sweep-toggle"]').attributes('aria-expanded')).toBe('false')
    expect(wrapper.get('[data-testid="crypto-scan-tuning-toggle"]').attributes('aria-expanded')).toBe('false')

    // DOM remains mounted inside collapsed sections (:unmount-on-hide="false")
    expect(wrapper.find('[data-testid="crypto-auto-gas-on-deposit"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="crypto-sweep-threshold"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="crypto-health"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="rpc-configured-bsc"]').exists()).toBe(true)

    // Summary badges remain visible while collapsed
    expect(wrapper.get('[data-testid="crypto-section-rpc-toggle"]').text()).toContain('admin.crypto.configSections.badgeRpcCount')
    expect(wrapper.get('[data-testid="crypto-section-sweep-toggle"]').text()).toContain('admin.crypto.configSections.badgeSweepAutoOff')

    // Expand all opens all 8 sections
    const toggleAll = wrapper.get('[data-testid="crypto-config-toggle-all"]')
    expect(toggleAll.text()).toContain('admin.crypto.configSections.expandAll')
    await toggleAll.trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-testid="crypto-section-wallet-toggle"]').attributes('aria-expanded')).toBe('true')
    expect(wrapper.get('[data-testid="crypto-section-rpc-toggle"]').attributes('aria-expanded')).toBe('true')
    expect(wrapper.get('[data-testid="crypto-section-gas-toggle"]').attributes('aria-expanded')).toBe('true')
    expect(wrapper.get('[data-testid="crypto-section-sweep-toggle"]').attributes('aria-expanded')).toBe('true')
    expect(wrapper.get('[data-testid="crypto-scan-tuning-toggle"]').attributes('aria-expanded')).toBe('true')
    expect(toggleAll.text()).toContain('admin.crypto.configSections.collapseAll')

    // Click again collapses all 8 sections
    await toggleAll.trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-testid="crypto-section-channel-toggle"]').attributes('aria-expanded')).toBe('false')
    expect(wrapper.get('[data-testid="crypto-section-shared-address-toggle"]').attributes('aria-expanded')).toBe('false')
    expect(wrapper.get('[data-testid="crypto-section-credit-rate-toggle"]').attributes('aria-expanded')).toBe('false')
    expect(toggleAll.text()).toContain('admin.crypto.configSections.expandAll')
  })
})
