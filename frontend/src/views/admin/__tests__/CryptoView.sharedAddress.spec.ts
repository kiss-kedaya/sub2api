import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { clearCryptoGrant } from '@/composables/cryptoGrant'
import { enableAutoUnmount, flushPromises } from '@vue/test-utils'
import CryptoView from '../CryptoView.vue'
import {
  TEST_GRANT_CREDENTIAL,
  TEST_SHARED_ADDR,
  TEST_TX_HASH,
  installCryptoViewApiMocks,
  makeBaseCryptoConfig,
  makeSharedOrderFixture,
  mountCryptoView,
  openCryptoTab,
  verifyCrypto2FA
} from './cryptoViewTestHarness'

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

let state: { config: Record<string, unknown>; orders: Array<Record<string, unknown>> }

beforeEach(() => {
  vi.resetAllMocks()
  clearCryptoGrant()
  localStorage.setItem('auth_token', 'test-administrator-jwt-session')
  state = { config: makeBaseCryptoConfig(), orders: [makeSharedOrderFixture()] }
  installCryptoViewApiMocks(mocks, state)
})

afterEach(() => clearCryptoGrant())

describe('CryptoView shared-address config & shared orders management', () => {
  it('validates shared_address, emits shared_address_change intent (M4) before 2FA, and submits exact contract', async () => {
    const wrapper = await mountCryptoView(CryptoView, true)
    await openCryptoTab(wrapper, 'admin.crypto.tabConfig')

    // Polish #4: collapsed prompt shown when disabled with 0 chains, while inputs remain mounted
    const detailsToggle = wrapper.get('[data-testid="shared-config-details-toggle"]')
    expect(detailsToggle.attributes('aria-expanded')).toBe('false')

    // Enable without chain -> rejected before intent/2FA
    await wrapper.get('[data-testid="shared-address-enabled"]').trigger('click')
    await flushPromises()
    await wrapper.get('.crypto-view__save-bar button').trigger('click')
    await flushPromises()
    expect(mocks.showError).toHaveBeenCalledWith('admin.crypto.sharedAddress.validationNoEnabledChain')
    expect(mocks.put).not.toHaveBeenCalled()

    // Zero address rejected
    mocks.showError.mockClear()
    await wrapper.get('[data-testid="shared-chain-toggle-bsc"]').trigger('click')
    await wrapper.get('[data-testid="shared-chain-address-bsc"]').setValue('0x0000000000000000000000000000000000000000')
    await flushPromises()
    await wrapper.get('.crypto-view__save-bar button').trigger('click')
    await flushPromises()
    expect(mocks.showError).toHaveBeenCalled()

    // Valid address + amount_step -> M4 operation-intent fires BEFORE 2FA
    mocks.showError.mockClear()
    await wrapper.get('[data-testid="shared-chain-address-bsc"]').setValue(TEST_SHARED_ADDR)
    await wrapper.get('[data-testid="shared-amount-step"]').setValue('0.001')
    await flushPromises()
    await wrapper.get('.crypto-view__save-bar button').trigger('click')
    await flushPromises()

    expect(mocks.post).toHaveBeenCalledWith(
      '/admin/crypto/security/operation-intent',
      { action: 'shared_address_change' },
      expect.any(Object)
    )
    expect(mocks.put).not.toHaveBeenCalled()
    expect(wrapper.find('#crypto-security-code').exists()).toBe(true)

    await verifyCrypto2FA(wrapper)
    expect(mocks.put).toHaveBeenCalledWith(
      '/admin/crypto/config',
      expect.objectContaining({
        shared_address: expect.objectContaining({
          enabled: true,
          amount_step: '0.001',
          chains: { bsc: { enabled: true, receive_address: TEST_SHARED_ADDR, tokens: ['USDT', 'USDC'] } }
        })
      }),
      expect.objectContaining({ headers: { 'X-Crypto-Grant': TEST_GRANT_CREDENTIAL } })
    )
  })

  it('triggers shared_address_change intent notification on policy-only shared_address edits without receive_address changes', async () => {
    state.config = makeBaseCryptoConfig({
      shared_address: {
        enabled: true,
        chains: { bsc: { enabled: true, receive_address: TEST_SHARED_ADDR, tokens: ['USDT', 'USDC'] } },
        min_amount: 10,
        max_amount: 5000,
        order_ttl_minutes: 15,
        amount_step: '0.01',
        max_active_orders_per_user: 1,
        user_cooldown_seconds: 60,
        slot_reuse_cooldown_minutes: 15
      }
    })
    installCryptoViewApiMocks(mocks, state)

    const wrapper = await mountCryptoView(CryptoView, true)
    await openCryptoTab(wrapper, 'admin.crypto.tabConfig')

    await wrapper.get('[data-testid="shared-order-ttl"]').setValue('30')
    await flushPromises()
    await wrapper.get('.crypto-view__save-bar button').trigger('click')
    await flushPromises()

    expect(mocks.post).toHaveBeenCalledWith(
      '/admin/crypto/security/operation-intent',
      { action: 'shared_address_change' },
      expect.any(Object)
    )
    expect(mocks.put).not.toHaveBeenCalled()
    expect(wrapper.find('#crypto-security-code').exists()).toBe(true)

    await verifyCrypto2FA(wrapper)
    expect(mocks.put).toHaveBeenCalledWith(
      '/admin/crypto/config',
      expect.objectContaining({
        shared_address: expect.objectContaining({
          order_ttl_minutes: 30,
          chains: { bsc: { enabled: true, receive_address: TEST_SHARED_ADDR, tokens: ['USDT', 'USDC'] } }
        })
      }),
      expect.objectContaining({ headers: { 'X-Crypto-Grant': TEST_GRANT_CREDENTIAL } })
    )
  })

  it('aborts saving shared receive_address when shared_address_change intent notification fails (M4)', async () => {
    const basePost = mocks.post.getMockImplementation()!
    mocks.post.mockImplementation(async (path: string, body?: Record<string, unknown>) => {
      if (path.endsWith('/security/operation-intent')) throw new Error('bark down')
      return basePost(path, body)
    })

    const wrapper = await mountCryptoView(CryptoView, true)
    await openCryptoTab(wrapper, 'admin.crypto.tabConfig')
    await wrapper.get('[data-testid="shared-address-enabled"]').trigger('click')
    await wrapper.get('[data-testid="shared-chain-toggle-bsc"]').trigger('click')
    await wrapper.get('[data-testid="shared-chain-address-bsc"]').setValue(TEST_SHARED_ADDR)
    await flushPromises()

    await wrapper.get('.crypto-view__save-bar button').trigger('click')
    await flushPromises()

    expect(mocks.showError).toHaveBeenCalledWith('admin.crypto.walletOperationNotifyFailed')
    expect(wrapper.find('#crypto-security-code').exists()).toBe(false)
    expect(mocks.put).not.toHaveBeenCalled()
  })

  it('lists shared orders, preserves confirm inputs when 2FA is cancelled (Polish #3), and confirms after 2FA', async () => {
    const wrapper = await mountCryptoView(CryptoView, true)
    await openCryptoTab(wrapper, 'admin.crypto.tabSharedOrders')

    expect(wrapper.get('[data-testid="shared-kpi-pending"]').text()).toContain('1')
    expect(wrapper.get('[data-testid="shared-kpi-totalUsdt"]').text()).toContain('125.04')

    await wrapper.get('[data-testid="shared-order-confirm-901"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="shared-confirm-submit"]').attributes('disabled')).toBeDefined()

    await wrapper.get('[data-testid="shared-confirm-tx-hash"]').setValue(TEST_TX_HASH)
    await wrapper.get('[data-testid="shared-confirm-log-index"]').setValue('2')
    await wrapper.get('[data-testid="shared-confirm-note"]').setValue('Verified late transfer')
    await flushPromises()

    await wrapper.get('#shared-order-confirm-form').trigger('submit')
    await flushPromises()
    expect(wrapper.find('#crypto-security-code').exists()).toBe(true)

    // Cancel 2FA dialog -> confirm dialog must stay open with tx_hash intact
    await wrapper.get('[data-testid="crypto-security-cancel"]').trigger('click')
    await flushPromises()
    expect((wrapper.get('[data-testid="shared-confirm-tx-hash"]').element as HTMLInputElement).value).toBe(TEST_TX_HASH)

    // Re-submit & complete 2FA
    await wrapper.get('#shared-order-confirm-form').trigger('submit')
    await verifyCrypto2FA(wrapper)

    expect(mocks.post).toHaveBeenCalledWith(
      '/admin/crypto/shared-orders/901/confirm',
      { tx_hash: TEST_TX_HASH, log_index: 2, note: 'Verified late transfer' },
      expect.objectContaining({ headers: { 'X-Crypto-Grant': TEST_GRANT_CREDENTIAL } })
    )
    expect(mocks.showSuccess).toHaveBeenCalled()
  })
})
