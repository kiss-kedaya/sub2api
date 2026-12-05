import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { vi, type Mock } from 'vitest'
import type { Component } from 'vue'

export interface CryptoApiMocks {
  get: Mock
  post: Mock
  put: Mock
}

export const TEST_GRANT_CREDENTIAL = 'test-payment-grant-credential-32-bytes-minimum'
export const TEST_SHARED_ADDR = '0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa'
export const TEST_TX_HASH = '0x' + 'ab'.repeat(32)

export function makeBaseCryptoConfig(overrides: Record<string, unknown> = {}): Record<string, unknown> {
  return {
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
    native_price_url: '',
    ...overrides
  }
}

export function makeSharedOrderFixture(overrides: Record<string, unknown> = {}): Record<string, unknown> {
  return {
    id: 901,
    order_no: 'CSU2026120500000901',
    user_id: 42,
    user_email: 'buyer@example.test',
    chain: 'bsc',
    token_symbol: 'USDT',
    token_contract: '0x55d398326f99059ff775485246999027b3197955',
    receive_address: TEST_SHARED_ADDR,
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
    created_at: new Date().toISOString(),
    ...overrides
  }
}

export function installCryptoViewApiMocks(
  mocks: CryptoApiMocks,
  state: { config: Record<string, unknown>; orders?: Array<Record<string, unknown>> }
) {
  const orders = state.orders ?? []
  mocks.get.mockImplementation(async (path: string) => {
    if (path === '/user/bark') return { data: { data: { configured: true, enabled: true } } }
    if (path.endsWith('/security/status')) return { data: { enabled: true, feature_enabled: true, can_setup: true } }
    if (path.endsWith('/config')) return { data: { data: JSON.parse(JSON.stringify(state.config)) }, status: 200 }
    if (path.endsWith('/shared-orders')) {
      return {
        data: {
          data: {
            items: JSON.parse(JSON.stringify(orders)),
            total: orders.length,
            page: 1,
            page_size: 20,
            summary: {
              pending_count: orders.filter(o => o.status === 'pending').length,
              confirming_count: 0,
              paid_count: orders.filter(o => o.status === 'paid').length,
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
    Object.assign(state.config, patch)
    return { data: { data: { saved: true, applied: true } }, status: 200 }
  })

  mocks.post.mockImplementation(async (path: string, body?: Record<string, unknown>) => {
    if (path.endsWith('/security/operation-intent')) return { data: { accepted: true }, status: 200 }
    if (path.endsWith('/security/verify')) {
      return { data: { data: { credential: TEST_GRANT_CREDENTIAL, expires_at: new Date(Date.now() + 300_000).toISOString(), expires_in: 300 } } }
    }
    if (path.endsWith('/confirm') && orders[0]) {
      orders[0] = { ...orders[0], status: 'paid', tx_hash: body?.tx_hash ?? TEST_TX_HASH, paid_at: new Date().toISOString() }
      return { data: { data: orders[0] }, status: 200 }
    }
    if (path.endsWith('/cancel') && orders[0]) {
      orders[0] = { ...orders[0], status: 'cancelled' }
      return { data: { data: orders[0] }, status: 200 }
    }
    return { data: { data: {} }, status: 200 }
  })
}

export async function mountCryptoView(view: Component, withSelectStub = false): Promise<VueWrapper> {
  const stubs: Record<string, unknown> = { teleport: true }
  if (withSelectStub) {
    stubs.Select = {
      name: 'Select',
      props: ['modelValue', 'options'],
      emits: ['update:modelValue'],
      template: `<select :value="modelValue" @change="$emit('update:modelValue', $event.target.value)"><option v-for="opt in options" :key="opt.value" :value="opt.value">{{ opt.label }}</option></select>`
    }
  }
  const wrapper = mount(view, { global: { stubs } })
  await flushPromises()
  return wrapper
}

export async function openCryptoTab(wrapper: VueWrapper, key: string) {
  const found = wrapper.findAll('[role="tab"]').find(item => item.text() === key)
  if (!found) throw new Error(`Missing tab: ${key}`)
  await found.trigger('mousedown', { button: 0 })
  await flushPromises()
  await vi.dynamicImportSettled()
  await flushPromises()
}

export async function verifyCrypto2FA(wrapper: VueWrapper, code = '654321') {
  await flushPromises()
  await wrapper.get('#crypto-security-code').setValue(code)
  await wrapper.get('#crypto-security-form').trigger('submit')
  await flushPromises()
}
