import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { clearCryptoGrant } from '@/composables/cryptoGrant'
import CryptoForwarderPanel from '../CryptoForwarderPanel.vue'
import type { EVMForwarderStatus } from '@/api/admin/crypto'

const mocks = vi.hoisted(() => ({
  get: vi.fn(),
  post: vi.fn(),
  put: vi.fn(),
  showSuccess: vi.fn(),
  showError: vi.fn(),
  writeText: vi.fn()
}))

vi.mock('@/api/client', () => ({ apiClient: mocks }))
vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showSuccess: mocks.showSuccess,
    showError: mocks.showError
  })
}))
vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string, params?: Record<string, unknown>) =>
      params ? `${key}:${JSON.stringify(params)}` : key
  })
}))

enableAutoUnmount(afterEach)
afterEach(() => {
  clearCryptoGrant()
})

const TREASURY_ADDR = '0x1111111111111111111111111111111111111111'
const OPERATOR_ADDR = '0x2222222222222222222222222222222222222222'
const HUB_BSC = '0x3333333333333333333333333333333333333333'
const HUB_ETH = '0x4444444444444444444444444444444444444444'
const HUB_POLYGON = '0x5555555555555555555555555555555555555555'
const HUB_ARB = '0x6666666666666666666666666666666666666666'
const WRONG_TREASURY = '0x9999999999999999999999999999999999999999'
const VALID_INIT_CODE_HASH = `0x${'ab'.repeat(32)}`
const ZERO_ADDRESS = `0x${'0'.repeat(40)}`
const ZERO_HASH = `0x${'0'.repeat(64)}`
const TOKEN_USDT_BSC = '0x55d398326f99059fF775485246999027B3197955'

const grantCredential = 'test-payment-grant-credential-32-bytes-minimum'
const grantResponse = () => ({
  data: {
    data: {
      credential: grantCredential,
      expires_at: new Date(Date.now() + 300_000).toISOString(),
      expires_in: 300
    }
  }
})

function buildActiveStatus(): EVMForwarderStatus {
  return {
    enabled: true,
    mode: 'create2_forwarder',
    treasury: TREASURY_ADDR,
    init_code_hash: VALID_INIT_CODE_HASH,
    operator_configured: true,
    operator_address: OPERATOR_ADDR,
    legacy_hd_eoa_count: 18,
    forwarder_count: 7,
    chains: [
      {
        chain: 'bsc',
        hub_address: HUB_BSC,
        status: 'verified',
        verified: true,
        paused: false,
        operator_authorized: true
      },
      {
        chain: 'ethereum',
        hub_address: HUB_ETH,
        status: 'mismatch',
        verified: false,
        paused: false,
        operator_authorized: false,
        on_chain_treasury: WRONG_TREASURY,
        error: 'treasury mismatch'
      },
      {
        chain: 'polygon',
        hub_address: HUB_POLYGON,
        status: 'paused',
        verified: false,
        paused: true,
        operator_authorized: true
      },
      {
        chain: 'plasma',
        hub_address: '',
        status: 'unconfigured',
        verified: false,
        paused: false,
        operator_authorized: false
      },
      {
        chain: 'arbitrum',
        hub_address: HUB_ARB,
        status: 'rpc_error',
        verified: false,
        paused: false,
        operator_authorized: false,
        error: 'rpc timeout'
      },
      {
        chain: 'base',
        hub_address: '',
        status: 'unconfigured',
        verified: false,
        paused: false,
        operator_authorized: false
      },
      {
        chain: 'xlayer',
        hub_address: '',
        status: 'unconfigured',
        verified: false,
        paused: false,
        operator_authorized: false
      }
    ]
  }
}

let currentStatus: EVMForwarderStatus

beforeEach(() => {
  vi.resetAllMocks()
  clearCryptoGrant()
  localStorage.setItem('auth_token', 'test-administrator-jwt-session')
  mocks.writeText.mockResolvedValue(undefined)
  Object.defineProperty(navigator, 'clipboard', {
    configurable: true,
    value: { writeText: mocks.writeText }
  })
  currentStatus = buildActiveStatus()

  mocks.get.mockImplementation(async (path: string) => {
    if (path.endsWith('/forwarder/status')) {
      return { data: { data: currentStatus } }
    }
    if (path.endsWith('/security/status')) {
      return { data: { enabled: true, feature_enabled: true, can_setup: true, read_only: false } }
    }
    if (path.endsWith('/admin/crypto/config')) {
      return {
        data: {
          data: {
            evm_forwarder: {
              enabled: currentStatus.enabled,
              treasury: currentStatus.treasury,
              init_code_hash: currentStatus.init_code_hash,
              hub_addresses: { bsc: HUB_BSC },
              allowed_tokens: { bsc: [TOKEN_USDT_BSC] }
            }
          }
        }
      }
    }
    return { data: {} }
  })

  mocks.post.mockImplementation(async (path: string) => {
    if (path.endsWith('/security/verify')) return grantResponse()
    return { data: {} }
  })

  mocks.put.mockResolvedValue({ data: { data: { applied: true } } })
})

function renderPanel() {
  return mount(CryptoForwarderPanel, {
    global: { stubs: { teleport: true } }
  })
}

describe('CryptoForwarderPanel', () => {
  it('renders CREATE2 forwarder mode, treasury, operator public address, per-chain hub statuses, and legacy notice', async () => {
    const wrapper = renderPanel()
    await flushPromises()

    expect(wrapper.get('[data-testid="forwarder-mode-badge"]').text()).toContain(
      'admin.crypto.forwarder.modeCreate2'
    )
    expect(wrapper.get('[data-testid="forwarder-treasury-address"]').text()).toBe(TREASURY_ADDR)
    expect(wrapper.get('[data-testid="forwarder-treasury-badge"]').text()).toContain(
      'admin.crypto.forwarder.treasuryMismatch'
    )
    expect(wrapper.get('[data-testid="forwarder-init-code-hash"]').text()).toBe(
      VALID_INIT_CODE_HASH
    )
    expect(wrapper.get('[data-testid="forwarder-operator-address"]').text()).toBe(OPERATOR_ADDR)
    expect(wrapper.get('[data-testid="forwarder-operator-badge"]').text()).toContain(
      'admin.crypto.forwarder.operatorConfigured'
    )
    expect(wrapper.get('[data-testid="forwarder-operator-hint"]').text()).toContain(
      'admin.crypto.forwarder.operatorHint'
    )
    expect(wrapper.get('[data-testid="forwarder-legacy-notice"]').text()).toContain(
      'admin.crypto.forwarder.legacyNoticeDesc'
    )
    expect(wrapper.get('[data-testid="forwarder-address-counts"]').text()).toContain(
      '"legacy":18,"forwarder":7'
    )

    // All 7 EVM chains rendered, never Solana
    for (const chain of ['bsc', 'ethereum', 'polygon', 'plasma', 'arbitrum', 'base', 'xlayer']) {
      expect(wrapper.find(`[data-testid="forwarder-chain-${chain}"]`).exists()).toBe(true)
    }
    expect(wrapper.find('[data-testid="forwarder-chain-solana"]').exists()).toBe(false)

    expect(wrapper.get('[data-testid="forwarder-chain-status-bsc"]').text()).toContain(
      'admin.crypto.forwarder.statusVerified'
    )
    expect(wrapper.get('[data-testid="forwarder-chain-operator-bsc"]').text()).toContain(
      'admin.crypto.forwarder.operatorAuthorized'
    )
    expect(wrapper.get('[data-testid="forwarder-chain-status-ethereum"]').text()).toContain(
      'admin.crypto.forwarder.statusMismatch'
    )
    expect(wrapper.get('[data-testid="forwarder-chain-operator-ethereum"]').text()).toContain(
      'admin.crypto.forwarder.operatorUnauthorized'
    )
    expect(wrapper.get('[data-testid="forwarder-chain-detail-ethereum"]').text()).toContain(
      WRONG_TREASURY
    )
    expect(wrapper.get('[data-testid="forwarder-chain-status-polygon"]').text()).toContain(
      'admin.crypto.forwarder.statusPaused'
    )
    expect(wrapper.get('[data-testid="forwarder-chain-status-arbitrum"]').text()).toContain(
      'admin.crypto.forwarder.statusRpcError'
    )
    expect(wrapper.get('[data-testid="forwarder-chain-status-plasma"]').text()).toContain(
      'admin.crypto.forwarder.statusUnconfigured'
    )
    expect(wrapper.find('[data-testid="forwarder-chain-operator-plasma"]').exists()).toBe(false)

    // Copy buttons copy public treasury & operator addresses
    await wrapper.get('[data-testid="forwarder-copy-treasury"]').trigger('click')
    expect(mocks.writeText).toHaveBeenCalledWith(TREASURY_ADDR)
    await wrapper.get('[data-testid="forwarder-copy-operator"]').trigger('click')
    expect(mocks.writeText).toHaveBeenCalledWith(OPERATOR_ADDR)
  })

  it('shows verified treasury shield when verified hubs exist with zero mismatches and renders HD EOA mode cleanly', async () => {
    currentStatus = {
      enabled: false,
      mode: 'hd_eoa',
      treasury: TREASURY_ADDR,
      init_code_hash: '',
      operator_configured: false,
      operator_address: '',
      legacy_hd_eoa_count: 5,
      forwarder_count: 0,
      chains: [
        {
          chain: 'bsc',
          hub_address: HUB_BSC,
          status: 'verified',
          verified: true,
          paused: false,
          operator_authorized: true
        }
      ]
    }
    const wrapper = renderPanel()
    await flushPromises()

    expect(wrapper.get('[data-testid="forwarder-mode-badge"]').text()).toContain(
      'admin.crypto.forwarder.modeHdEoa'
    )
    expect(wrapper.get('[data-testid="forwarder-treasury-badge"]').text()).toContain(
      'admin.crypto.forwarder.treasuryVerified'
    )
    expect(wrapper.get('[data-testid="forwarder-operator-badge"]').text()).toContain(
      'admin.crypto.forwarder.operatorNotConfigured'
    )
    expect(wrapper.find('[data-testid="forwarder-copy-operator"]').exists()).toBe(false)
  })

  it('never renders any private key or password inputs in status or config form', async () => {
    const wrapper = renderPanel()
    await flushPromises()
    await wrapper.get('[data-testid="forwarder-config-toggle"]').trigger('click')
    await flushPromises()

    expect(wrapper.findAll('input[type="password"]')).toHaveLength(0)
    expect(wrapper.findAll('select')).toHaveLength(0)
    const html = wrapper.html().toLowerCase()
    expect(html).not.toContain('private_key')
    expect(html).not.toContain('privatekey')
  })

  it('validates EVM addresses and 32-byte init_code_hash client-side before enabling save', async () => {
    const wrapper = renderPanel()
    await flushPromises()
    await wrapper.get('[data-testid="forwarder-config-toggle"]').trigger('click')
    await flushPromises()

    const saveBtn = () => wrapper.get('[data-testid="forwarder-config-save"]')
    expect(saveBtn().attributes('disabled')).toBeUndefined()

    // Reject zero EVM treasury address
    await wrapper.get('[data-testid="forwarder-config-treasury"]').setValue(ZERO_ADDRESS)
    await flushPromises()
    expect(saveBtn().attributes('disabled')).toBeDefined()
    expect(wrapper.text()).toContain('admin.crypto.forwarder.validationAddressInvalid')

    // Restore valid treasury, reject invalid 32-byte init_code_hash
    await wrapper.get('[data-testid="forwarder-config-treasury"]').setValue(TREASURY_ADDR)
    await wrapper.get('[data-testid="forwarder-config-init-code-hash"]').setValue('0x1234')
    await flushPromises()
    expect(saveBtn().attributes('disabled')).toBeDefined()
    expect(wrapper.text()).toContain('admin.crypto.forwarder.validationInitCodeHashInvalid')

    // Reject all-zero 32-byte hash
    await wrapper.get('[data-testid="forwarder-config-init-code-hash"]').setValue(ZERO_HASH)
    await flushPromises()
    expect(saveBtn().attributes('disabled')).toBeDefined()

    // Restore valid hash, reject malformed hub address
    await wrapper.get('[data-testid="forwarder-config-init-code-hash"]').setValue(VALID_INIT_CODE_HASH)
    await wrapper.get('[data-testid="forwarder-config-hub-base"]').setValue('not-an-address')
    await flushPromises()
    expect(saveBtn().attributes('disabled')).toBeDefined()

    // Clear invalid hub and clear BSC hub while enabled -> requires at least one hub
    await wrapper.get('[data-testid="forwarder-config-hub-base"]').setValue('')
    await wrapper.get('[data-testid="forwarder-config-hub-bsc"]').setValue('')
    await flushPromises()
    expect(saveBtn().attributes('disabled')).toBeDefined()
    expect(wrapper.get('[data-testid="forwarder-config-hubs-error"]').text()).toContain(
      'admin.crypto.forwarder.validationAtLeastOneHub'
    )
  })

  it('saves valid evm_forwarder config via 2FA verification, preserving allowed_tokens and refreshing status', async () => {
    const wrapper = renderPanel()
    await flushPromises()
    const statusCallsBefore = mocks.get.mock.calls.filter(([path]) =>
      String(path).endsWith('/forwarder/status')
    ).length
    expect(statusCallsBefore).toBe(1)

    await wrapper.get('[data-testid="forwarder-config-toggle"]').trigger('click')
    await flushPromises()

    await wrapper.get('[data-testid="forwarder-config-hub-base"]').setValue(HUB_ARB)
    await flushPromises()

    // Update mocked backend status so post-save refresh observes the new Base hub
    currentStatus = {
      ...currentStatus,
      chains: currentStatus.chains.map((item) =>
        item.chain === 'base'
          ? {
              ...item,
              hub_address: HUB_ARB,
              status: 'verified',
              verified: true,
              operator_authorized: true
            }
          : item
      )
    }

    await wrapper.get('[data-testid="forwarder-config-form"]').trigger('submit')
    await flushPromises()

    expect(mocks.put).not.toHaveBeenCalled()
    await wrapper.get('#crypto-security-code').setValue('123456')
    await flushPromises()

    expect(mocks.put).toHaveBeenCalledTimes(1)
    expect(mocks.put).toHaveBeenCalledWith(
      '/admin/crypto/config',
      {
        evm_forwarder: {
          enabled: true,
          treasury: TREASURY_ADDR,
          init_code_hash: VALID_INIT_CODE_HASH,
          hub_addresses: {
            bsc: HUB_BSC,
            base: HUB_ARB
          },
          allowed_tokens: {
            bsc: [TOKEN_USDT_BSC]
          }
        }
      },
      {
        headers: { 'X-Crypto-Grant': grantCredential },
        _retry: true
      }
    )
    expect(mocks.showSuccess).toHaveBeenCalledWith('admin.crypto.forwarder.configSaved')
    expect(wrapper.emitted('updated')).toHaveLength(1)

    const statusCallsAfter = mocks.get.mock.calls.filter(([path]) =>
      String(path).endsWith('/forwarder/status')
    ).length
    expect(statusCallsAfter).toBe(2)
    expect(wrapper.get('[data-testid="forwarder-chain-hub-base"]').text()).toBe(HUB_ARB)
    expect(wrapper.get('[data-testid="forwarder-chain-status-base"]').text()).toContain(
      'admin.crypto.forwarder.statusVerified'
    )
  })

  it('preserves dirty unsaved edits during background refresh and degrades cleanly on 404 vs 500', async () => {
    const wrapper = renderPanel()
    await flushPromises()
    await wrapper.get('[data-testid="forwarder-config-toggle"]').trigger('click')
    await flushPromises()

    const editedTreasury = '0x7777777777777777777777777777777777777777'
    await wrapper.get('[data-testid="forwarder-config-treasury"]').setValue(editedTreasury)
    await (wrapper.vm as unknown as { refresh: () => Promise<void> }).refresh()
    await flushPromises()

    const inputEl = wrapper.get('[data-testid="forwarder-config-treasury"]').element as HTMLInputElement
    expect(inputEl.value).toBe(editedTreasury)

    // Non-404 failure shows alert while keeping previously loaded status visible
    mocks.get.mockRejectedValueOnce(new Error('rpc probe down'))
    await (wrapper.vm as unknown as { refresh: () => Promise<void> }).refresh()
    await flushPromises()
    expect(wrapper.get('[data-testid="forwarder-load-error"]').text()).toContain('rpc probe down')
    expect(wrapper.get('[data-testid="forwarder-treasury-address"]').text()).toBe(TREASURY_ADDR)

    // 404 on legacy backend hides card silently with zero error alert
    mocks.get.mockRejectedValueOnce({ status: 404, message: 'not found' })
    await (wrapper.vm as unknown as { refresh: () => Promise<void> }).refresh()
    await flushPromises()
    expect(wrapper.find('[data-testid="crypto-forwarder-panel"]').exists()).toBe(false)
  })
})
