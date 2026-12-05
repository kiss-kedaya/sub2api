import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { clearCryptoGrant } from '@/composables/cryptoGrant'
import { enableAutoUnmount, flushPromises } from '@vue/test-utils'
import CryptoView from '../CryptoView.vue'
import { installCryptoViewApiMocks, makeBaseCryptoConfig, mountCryptoView, openCryptoTab } from './cryptoViewTestHarness'

const mocks = vi.hoisted(() => ({
  get: vi.fn(),
  post: vi.fn(),
  put: vi.fn(),
  showSuccess: vi.fn(),
  showError: vi.fn(),
  showInfo: vi.fn()
}))

vi.mock('@/api/client', () => ({ apiClient: mocks }))
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ showSuccess: mocks.showSuccess, showError: mocks.showError, showInfo: mocks.showInfo }) }))
vi.mock('@/stores', () => ({ useAppStore: () => ({ showSuccess: mocks.showSuccess, showError: mocks.showError, showInfo: mocks.showInfo }) }))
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
  installCryptoViewApiMocks(mocks, { config: makeBaseCryptoConfig({ chains: ['bsc', 'ethereum'] }) })
})

afterEach(() => clearCryptoGrant())

describe('CryptoView collapsible #config layout', () => {
  it('opens primary sections by default, folds secondary sections with mounted DOM, and toggles expand/collapse all', async () => {
    const wrapper = await mountCryptoView(CryptoView)
    await openCryptoTab(wrapper, 'admin.crypto.tabConfig')

    for (const id of ['crypto-section-channel-toggle', 'crypto-section-shared-address-toggle', 'crypto-section-credit-rate-toggle']) {
      expect(wrapper.get(`[data-testid="${id}"]`).attributes('aria-expanded')).toBe('true')
    }
    for (const id of ['crypto-section-wallet-toggle', 'crypto-section-rpc-toggle', 'crypto-section-gas-toggle', 'crypto-section-sweep-toggle', 'crypto-scan-tuning-toggle']) {
      expect(wrapper.get(`[data-testid="${id}"]`).attributes('aria-expanded')).toBe('false')
    }

    // :unmount-on-hide="false" keeps DOM mounted & summary badges visible while collapsed
    for (const id of ['crypto-auto-gas-on-deposit', 'crypto-sweep-threshold', 'crypto-health', 'rpc-configured-bsc']) {
      expect(wrapper.find(`[data-testid="${id}"]`).exists()).toBe(true)
    }
    expect(wrapper.get('[data-testid="crypto-section-rpc-toggle"]').text()).toContain('admin.crypto.configSections.badgeRpcCount')
    expect(wrapper.get('[data-testid="crypto-section-sweep-toggle"]').text()).toContain('admin.crypto.configSections.badgeSweepAutoOff')

    const toggleAll = wrapper.get('[data-testid="crypto-config-toggle-all"]')
    expect(toggleAll.text()).toContain('admin.crypto.configSections.expandAll')
    await toggleAll.trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="crypto-section-wallet-toggle"]').attributes('aria-expanded')).toBe('true')
    expect(wrapper.get('[data-testid="crypto-scan-tuning-toggle"]').attributes('aria-expanded')).toBe('true')
    expect(toggleAll.text()).toContain('admin.crypto.configSections.collapseAll')

    await toggleAll.trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="crypto-section-channel-toggle"]').attributes('aria-expanded')).toBe('false')
    expect(toggleAll.text()).toContain('admin.crypto.configSections.expandAll')
  })
})
