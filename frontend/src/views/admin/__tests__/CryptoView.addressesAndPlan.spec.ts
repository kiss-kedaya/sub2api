import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { clearCryptoGrant } from '@/composables/cryptoGrant'
import { enableAutoUnmount, flushPromises } from '@vue/test-utils'
import CryptoView from '../CryptoView.vue'
import {
  installCryptoViewApiMocks,
  makeBaseCryptoConfig,
  mountCryptoView,
  openCryptoTab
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
vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showSuccess: mocks.showSuccess,
    showError: mocks.showError,
    showInfo: mocks.showInfo
  })
}))
vi.mock('@/stores', () => ({
  useAppStore: () => ({
    showSuccess: mocks.showSuccess,
    showError: mocks.showError,
    showInfo: mocks.showInfo
  })
}))
vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({ copyToClipboard: vi.fn().mockResolvedValue(true) })
}))
vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string, params?: Record<string, unknown>) =>
      params ? `${key}:${JSON.stringify(params)}` : key
  })
}))
vi.mock('@/components/layout/AppLayout.vue', () => ({ default: { template: '<div><slot /></div>' } }))
vi.mock('@/components/crypto/CryptoWalletSecurityPanel.vue', () => ({
  default: { name: 'CryptoWalletSecurityPanel', emits: ['change', 'recovered'], template: '<div />' }
}))
enableAutoUnmount(afterEach)

const V1_RETIRED_HUB = '0x1111111111111111111111111111111111111111'
const V2_ACTIVE_HUB = '0x2222222222222222222222222222222222222222'
const ADDR_MODE1_LEGACY = '0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa'
const ADDR_MODE3_V1_LEGACY = '0xbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb'
const ADDR_MODE3_V2_ACTIVE = '0xcccccccccccccccccccccccccccccccccccccccc'

let addressItems: Array<Record<string, unknown>>
let sweepPlanPayload: Record<string, unknown>

beforeEach(() => {
  vi.resetAllMocks()
  clearCryptoGrant()
  localStorage.clear()
  localStorage.setItem('auth_token', 'test-administrator-jwt-session')

  addressItems = [
    {
      id: 101,
      user_id: 42,
      family: 'evm',
      address: ADDR_MODE1_LEGACY,
      status: 'legacy',
      has_active_sibling: true,
      address_kind: 'hd_eoa',
      credited_total: 120,
      swept_total: 120,
      deposit_count: 2
    },
    {
      id: 102,
      user_id: 42,
      family: 'evm',
      address: ADDR_MODE3_V1_LEGACY,
      status: 'legacy',
      has_active_sibling: true,
      address_kind: 'create2_forwarder',
      forwarder_hub: V1_RETIRED_HUB,
      credited_total: 80,
      swept_total: 80,
      deposit_count: 1
    },
    {
      id: 103,
      user_id: 42,
      family: 'evm',
      address: ADDR_MODE3_V2_ACTIVE,
      status: 'active',
      has_active_sibling: false,
      address_kind: 'create2_forwarder',
      forwarder_hub: V2_ACTIVE_HUB,
      credited_total: 250,
      swept_total: 250,
      deposit_count: 3
    }
  ]

  sweepPlanPayload = {
    DryRun: true,
    TotalUSD: 138.47,
    Entries: [
      { Chain: 'ethereum', Address: ADDR_MODE3_V2_ACTIVE, Token: 'native', AmountDecimal: 0.0001184 },
      { Chain: 'bsc', Address: ADDR_MODE3_V1_LEGACY, Token: 'BNB', AmountDecimal: 0.0025 },
      { Chain: 'bsc', Address: ADDR_MODE1_LEGACY, Token: '0x55d398326f99059fF775485246999027B3197955', AmountDecimal: 125.5 },
      { Chain: 'ethereum', Address: ADDR_MODE1_LEGACY, Token: '0xdAC17F958D2ee523a2206206994597C13D831ec7', AmountDecimal: 12.3456 }
    ]
  }

  installCryptoViewApiMocks(mocks, { config: makeBaseCryptoConfig() })
  const baseGet = mocks.get.getMockImplementation()!
  mocks.get.mockImplementation(async (path: string, ...args: unknown[]) => {
    if (path.endsWith('/addresses')) {
      return {
        data: {
          data: {
            items: addressItems,
            total: addressItems.length,
            summary: {
              address_count: addressItems.length,
              deposit_count: 6,
              credited_total: 450,
              swept_total: 450
            }
          }
        },
        status: 200
      }
    }
    if (path.endsWith('/sweep/plan')) {
      return { data: { data: sweepPlanPayload }, status: 200 }
    }
    return baseGet(path, ...args)
  })
})

afterEach(() => clearCryptoGrant())

describe('CryptoView admin addresses badges & sweep plan amount precision', () => {
  it('clearly distinguishes Mode 1 legacy HD EOA, Mode 3 v1 legacy CREATE2 (retired hub), and Mode 3 v2 active CREATE2 rows', async () => {
    const wrapper = await mountCryptoView(CryptoView)
    await openCryptoTab(wrapper, 'admin.crypto.tabAddresses')

    // Mode 1 legacy HD EOA: legacy badge + HD EOA kind badge + private-key export kept
    expect(wrapper.get('[data-testid="address-status-badge-101"]').text()).toContain(
      'admin.crypto.statusLegacy'
    )
    expect(wrapper.get('[data-testid="address-kind-badge-101"]').text()).toContain(
      'admin.crypto.addressKindHdEoa'
    )
    expect(wrapper.find('[data-testid="address-forwarder-hub-101"]').exists()).toBe(false)
    expect(wrapper.find('[data-export-address="101"]').exists()).toBe(true)

    // Mode 3 v1 legacy CREATE2: legacy badge + CREATE2 Forwarder badge + retired Hub + no private-key export
    expect(wrapper.get('[data-testid="address-status-badge-102"]').text()).toContain(
      'admin.crypto.statusLegacy'
    )
    expect(wrapper.get('[data-testid="address-kind-badge-102"]').text()).toContain(
      'admin.crypto.addressKindCreate2'
    )
    const v1HubEl = wrapper.get('[data-testid="address-forwarder-hub-102"]')
    expect(v1HubEl.attributes('title')).toBe(V1_RETIRED_HUB)
    expect(v1HubEl.text()).toContain('0x111111…111111')
    expect(wrapper.find('[data-export-address="102"]').exists()).toBe(false)

    // Mode 3 v2 active CREATE2: active badge + CREATE2 Forwarder badge + active Hub + no private-key export
    expect(wrapper.get('[data-testid="address-status-badge-103"]').text()).toContain(
      'admin.crypto.statusActive'
    )
    expect(wrapper.get('[data-testid="address-kind-badge-103"]').text()).toContain(
      'admin.crypto.addressKindCreate2'
    )
    const v2HubEl = wrapper.get('[data-testid="address-forwarder-hub-103"]')
    expect(v2HubEl.attributes('title')).toBe(V2_ACTIVE_HUB)
    expect(v2HubEl.text()).toContain('0x222222…222222')
    expect(wrapper.find('[data-export-address="103"]').exists()).toBe(false)
  })

  it('formats native and raw ERC-20 contract sweep-plan amounts with dynamic precision instead of 0.00', async () => {
    const wrapper = await mountCryptoView(CryptoView)
    await openCryptoTab(wrapper, 'admin.crypto.tabSweep')

    const loadPlanBtn = wrapper
      .findAll('#crypto-panel-sweep button')
      .find((btn) => btn.text().includes('admin.crypto.loadPlan'))
    expect(loadPlanBtn).toBeDefined()
    await loadPlanBtn!.trigger('click')
    await flushPromises()

    const amounts = wrapper
      .findAll('[data-testid="sweep-plan-amount"]')
      .map((cell) => cell.text().trim())
    expect(amounts).toEqual(['0.0001184', '0.0025', '125.50', '12.3456'])
  })
})
