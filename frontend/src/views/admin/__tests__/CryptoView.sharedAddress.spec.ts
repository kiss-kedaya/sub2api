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

const grantCredential = 'test-payment-grant-credential-32-bytes-minimum'
const validSharedAddr = '0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa'
const validTxHash = '0x' + 'ab'.repeat(32)

let serverConfig: Record<string, unknown>
let sharedOrdersData: Array<Record<string, unknown>>

beforeEach(() => {
  vi.resetAllMocks()
  clearCryptoGrant()
  localStorage.setItem('auth_token', 'test-administrator-jwt-session')
  serverConfig = {
    enabled: true,
    chains: ['bsc'],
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
  sharedOrdersData = [
    {
      id: 901,
      order_no: 'CSU2026120500000901',
      user_id: 42,
      user_email: 'buyer@example.test',
      chain: 'bsc',
      token_symbol: 'USDT',
      token_contract: '0x55d398326f99059ff775485246999027b3197955',
      receive_address: validSharedAddr,
      base_amount: '50',
      payable_amount: '50.02',
      credit_rate: '6.7',
      credit_base_rate: '6.7',
      credit_bonus_percent: '0',
      credit_rate_source: 'custom',
      expected_credit: '335.134',
      status: 'pending',
      tx_hash: '',
      log_index: -1,
      confirmations: 0,
      required_confirmations: 3,
      expires_at: new Date(Date.now() + 10 * 60_000).toISOString(),
      created_at: new Date().toISOString()
    }
  ]

  mocks.get.mockImplementation(async (path: string) => {
    if (path === '/user/bark') return { data: { data: { configured: true, enabled: true } } }
    if (path.endsWith('/security/status')) return { data: { enabled: true, feature_enabled: true, can_setup: true } }
    if (path.endsWith('/config')) return { data: { data: JSON.parse(JSON.stringify(serverConfig)) }, status: 200 }
    if (path.endsWith('/shared-orders')) {
      return {
        data: {
          data: {
            items: JSON.parse(JSON.stringify(sharedOrdersData)),
            total: sharedOrdersData.length,
            page: 1,
            page_size: 20,
            summary: {
              pending_count: sharedOrdersData.filter(o => o.status === 'pending').length,
              confirming_count: 0,
              paid_count: sharedOrdersData.filter(o => o.status === 'paid').length,
              closed_count: 0,
              total_paid_usdt: '125.04'
            }
          }
        },
        status: 200
      }
    }
    if (path.endsWith('/wallet/status')) return { data: { data: { ok: true, configured: true, ready: true, enabled: true } }, status: 200 }
    if (path.endsWith('/addresses')) return { data: { data: { items: [], total: 0, summary: { address_count: 0, deposit_count: 0, credited_total: 0, swept_total: 0 } } }, status: 200 }
    if (path.endsWith('/deposits')) return { data: { data: { items: [], summary: { total: 0, credited: 0, pending: 0, ignored: 0, amount: 0 } } }, status: 200 }
    return { data: { data: [] }, status: 200 }
  })

  mocks.put.mockImplementation(async (_path: string, patch: Record<string, unknown>) => {
    Object.assign(serverConfig, patch)
    return { data: { data: { saved: true, applied: true } }, status: 200 }
  })

  mocks.post.mockImplementation(async (path: string, body?: Record<string, unknown>) => {
    if (path.endsWith('/security/verify')) {
      return { data: { data: { credential: grantCredential, expires_at: new Date(Date.now() + 300_000).toISOString(), expires_in: 300 } } }
    }
    if (path.endsWith('/confirm')) {
      sharedOrdersData[0] = {
        ...sharedOrdersData[0],
        status: 'paid',
        tx_hash: body?.tx_hash ?? validTxHash,
        paid_at: new Date().toISOString()
      }
      return { data: { data: sharedOrdersData[0] }, status: 200 }
    }
    if (path.endsWith('/cancel')) {
      sharedOrdersData[0] = { ...sharedOrdersData[0], status: 'cancelled' }
      return { data: { data: sharedOrdersData[0] }, status: 200 }
    }
    return { data: { data: {} }, status: 200 }
  })
})

afterEach(() => {
  clearCryptoGrant()
})

async function mountView(): Promise<VueWrapper> {
  const wrapper = mount(CryptoView, {
    global: {
      stubs: {
        teleport: true,
        Select: {
          name: 'Select',
          props: ['modelValue', 'options'],
          emits: ['update:modelValue'],
          template: `<select :value="modelValue" @change="$emit('update:modelValue', $event.target.value)"><option v-for="opt in options" :key="opt.value" :value="opt.value">{{ opt.label }}</option></select>`
        }
      }
    }
  })
  await flushPromises()
  return wrapper
}

async function openTab(wrapper: VueWrapper, key: string) {
  const found = wrapper.findAll('[role="tab"]').find(item => item.text() === key)
  if (!found) throw new Error(`Missing tab: ${key}`)
  await found.trigger('mousedown', { button: 0 })
  await flushPromises()
}

async function verify2FA(wrapper: VueWrapper, code = '654321') {
  await flushPromises()
  await wrapper.get('#crypto-security-code').setValue(code)
  await wrapper.get('#crypto-security-form').trigger('submit')
  await flushPromises()
}

describe('CryptoView shared-address config & shared orders management', () => {
  it('validates shared_address before 2FA, requires 2FA on valid shared_address changes, and submits exact contract', async () => {
    const wrapper = await mountView()
    await openTab(wrapper, 'admin.crypto.tabConfig')

    // Enable shared address without any enabled chain -> rejected before 2FA
    await wrapper.get('[data-testid="shared-address-enabled"]').trigger('click')
    await flushPromises()
    await wrapper.get('.crypto-view__save-bar button').trigger('click')
    await flushPromises()

    expect(mocks.showError).toHaveBeenCalledWith('admin.crypto.sharedAddress.validationNoEnabledChain')
    expect(wrapper.find('#crypto-security-code').exists()).toBe(false)
    expect(mocks.put).not.toHaveBeenCalled()

    // Enable BSC chain with zero address -> rejected
    mocks.showError.mockClear()
    await wrapper.get('[data-testid="shared-chain-toggle-bsc"]').trigger('click')
    await wrapper.get('[data-testid="shared-chain-address-bsc"]').setValue('0x0000000000000000000000000000000000000000')
    await flushPromises()
    await wrapper.get('.crypto-view__save-bar button').trigger('click')
    await flushPromises()

    expect(mocks.showError).toHaveBeenCalled()
    expect(mocks.put).not.toHaveBeenCalled()

    // Enter valid non-zero EVM address + customize amount_step -> requires 2FA
    mocks.showError.mockClear()
    await wrapper.get('[data-testid="shared-chain-address-bsc"]').setValue(validSharedAddr)
    await wrapper.get('[data-testid="shared-amount-step"]').setValue('0.001')
    await flushPromises()
    await wrapper.get('.crypto-view__save-bar button').trigger('click')
    await flushPromises()

    expect(mocks.put).not.toHaveBeenCalled()
    expect(wrapper.find('#crypto-security-code').exists()).toBe(true)

    await verify2FA(wrapper)
    expect(mocks.put).toHaveBeenCalledTimes(1)
    expect(mocks.put).toHaveBeenCalledWith(
      '/admin/crypto/config',
      expect.objectContaining({
        shared_address: expect.objectContaining({
          enabled: true,
          amount_step: '0.001',
          min_amount: 10,
          max_amount: 5000,
          order_ttl_minutes: 15,
          max_active_orders_per_user: 1,
          user_cooldown_seconds: 60,
          slot_reuse_cooldown_minutes: 15,
          chains: {
            bsc: {
              enabled: true,
              receive_address: validSharedAddr,
              tokens: ['USDT', 'USDC']
            }
          }
        })
      }),
      expect.objectContaining({ headers: { 'X-Crypto-Grant': grantCredential } })
    )
  })

  it('lists shared orders with KPIs and manually confirms with tx_hash + log_index + note after 2FA', async () => {
    const wrapper = await mountView()
    await openTab(wrapper, 'admin.crypto.tabSharedOrders')

    expect(wrapper.get('[data-testid="shared-kpi-pending"]').text()).toContain('1')
    expect(wrapper.get('[data-testid="shared-kpi-totalUsdt"]').text()).toContain('125.04')
    expect(wrapper.text()).toContain('CSU2026120500000901')

    await wrapper.get('[data-testid="shared-order-confirm-901"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-testid="shared-confirm-warning"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="shared-confirm-submit"]').attributes('disabled')).toBeDefined()

    await wrapper.get('[data-testid="shared-confirm-tx-hash"]').setValue(validTxHash)
    await wrapper.get('[data-testid="shared-confirm-log-index"]').setValue('2')
    await wrapper.get('[data-testid="shared-confirm-note"]').setValue('Verified late transfer')
    await flushPromises()

    await wrapper.get('#shared-order-confirm-form').trigger('submit')
    await flushPromises()

    // Must require 2FA before hitting confirm endpoint
    expect(mocks.post.mock.calls.some(([p]) => String(p).endsWith('/confirm'))).toBe(false)
    expect(wrapper.find('#crypto-security-code').exists()).toBe(true)

    await verify2FA(wrapper)

    expect(mocks.post).toHaveBeenCalledWith(
      '/admin/crypto/shared-orders/901/confirm',
      { tx_hash: validTxHash, log_index: 2, note: 'Verified late transfer' },
      expect.objectContaining({ headers: { 'X-Crypto-Grant': grantCredential } })
    )
    expect(mocks.showSuccess).toHaveBeenCalled()
  })
})
