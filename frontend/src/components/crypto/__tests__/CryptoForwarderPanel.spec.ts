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
    locale: { value: 'zh' },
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
const TOKEN_USDC_BSC = '0x8AC76a51cc950d9822D68b83fE1Ad97B32Cd580d'
const TOKEN_USDT_ETH = '0xdAC17F958D2ee523a2206206994597C13D831ec7'
const RETIRED_HUB_ENTRY = {
  treasury: '0x8888888888888888888888888888888888888888',
  hub_addresses: { bsc: '0x7777777777777777777777777777777777777777' },
  init_code_hash: `0x${'cd'.repeat(32)}`
}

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
let currentConfigChains: string[] | undefined
let currentConfigHubs: Record<string, string>
let currentConfigAllowedTokens: Record<string, string[]> | undefined
let currentConfigDestinationLock: Record<string, unknown> | undefined
let currentConfigRetiredHubs: Array<{
  treasury: string
  hub_addresses: Record<string, string>
  init_code_hash: string
}> | undefined
let currentConfigRetiredTreasuries: string[] | undefined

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
  currentConfigChains = undefined
  currentConfigHubs = { bsc: HUB_BSC }
  currentConfigAllowedTokens = { bsc: [TOKEN_USDT_BSC] }
  currentConfigDestinationLock = undefined
  currentConfigRetiredHubs = undefined
  currentConfigRetiredTreasuries = undefined

  mocks.get.mockImplementation(async (path: string) => {
    if (path.endsWith('/forwarder/status')) {
      return { data: { data: currentStatus } }
    }
    if (path.endsWith('/security/status')) {
      return { data: { enabled: true, feature_enabled: true, can_setup: true, read_only: false } }
    }
    if (path.endsWith('/signer/risk-notice')) {
      return {
        data: {
          data: {
            points: { zh: ['risk-1'], en: ['risk-1'] },
            phrases: { zh: '我已核对并确认风险', en: 'I verified and accept the risk' },
            display_once: true,
            schemes: []
          }
        }
      }
    }
    if (path.endsWith('/admin/crypto/config')) {
      return {
        data: {
          data: {
            ...(currentConfigChains !== undefined ? { chains: currentConfigChains } : {}),
            ...(currentConfigDestinationLock ? { sweep_destination_lock: currentConfigDestinationLock } : {}),
            evm_forwarder: {
              enabled: currentStatus.enabled,
              treasury: currentStatus.treasury,
              init_code_hash: currentStatus.init_code_hash,
              hub_addresses: { ...currentConfigHubs },
              ...(currentConfigAllowedTokens ? { allowed_tokens: currentConfigAllowedTokens } : {}),
              ...(currentConfigRetiredHubs ? { retired_hubs: currentConfigRetiredHubs } : {}),
              ...(currentConfigRetiredTreasuries ? { retired_treasuries: currentConfigRetiredTreasuries } : {})
            }
          }
        }
      }
    }
    return { data: {} }
  })

  mocks.post.mockImplementation(async (path: string) => {
    if (path.endsWith('/security/verify')) return grantResponse()
    if (path.endsWith('/security/operation-intent')) return { data: { accepted: true } }
    if (path.endsWith('/signer/sweep-destination')) {
      return { data: { data: { saved: true, applied: true, changed: true, locked: true, lock_created: false } } }
    }
    return { data: {} }
  })

  mocks.put.mockResolvedValue({ data: { data: { applied: true } } })
})

function renderPanel(props?: { autoLoad?: boolean; enabledChains?: string[] }) {
  return mount(CryptoForwarderPanel, {
    props,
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
    await wrapper.get('#crypto-forwarder-title [data-hint-trigger]').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('admin.crypto.forwarder.legacyNoticeDesc')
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

    // Base uses the same deterministic Hub address as BSC (case-insensitive)
    await wrapper.get('[data-testid="forwarder-config-hub-base"]').setValue(HUB_BSC)
    await flushPromises()

    // Update mocked backend status so post-save refresh observes the new Base hub
    currentStatus = {
      ...currentStatus,
      chains: currentStatus.chains.map((item) =>
        item.chain === 'base'
          ? {
              ...item,
              hub_address: HUB_BSC,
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
            base: HUB_BSC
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
    expect(wrapper.get('[data-testid="forwarder-chain-hub-base"]').text()).toBe(HUB_BSC)
    expect(wrapper.get('[data-testid="forwarder-chain-status-base"]').text()).toContain(
      'admin.crypto.forwarder.statusVerified'
    )
  })

  it('rejects cross-chain hub mismatch and hub equal to treasury before save', async () => {
    const wrapper = renderPanel()
    await flushPromises()
    await wrapper.get('[data-testid="forwarder-config-toggle"]').trigger('click')
    await flushPromises()

    const saveBtn = () => wrapper.get('[data-testid="forwarder-config-save"]')
    expect(saveBtn().attributes('disabled')).toBeUndefined()

    // Different hub address on Ethereum vs BSC -> blocked with cross-chain mismatch error
    await wrapper.get('[data-testid="forwarder-config-hub-ethereum"]').setValue(HUB_ETH)
    await flushPromises()
    expect(saveBtn().attributes('disabled')).toBeDefined()
    expect(wrapper.get('[data-testid="forwarder-config-hubs-error"]').text()).toContain(
      'admin.crypto.forwarder.validationCrossChainHubMismatch'
    )
    await wrapper.get('[data-testid="forwarder-config-form"]').trigger('submit')
    await flushPromises()
    expect(mocks.put).not.toHaveBeenCalled()

    // Case-insensitive identical deterministic hub address passes
    const upperHub = `0x${HUB_BSC.slice(2).toUpperCase()}`
    await wrapper.get('[data-testid="forwarder-config-hub-ethereum"]').setValue(upperHub)
    await flushPromises()
    expect(wrapper.find('[data-testid="forwarder-config-hubs-error"]').exists()).toBe(false)
    expect(saveBtn().attributes('disabled')).toBeUndefined()

    // Hub address equal to treasury (case-insensitive) -> rejected inline
    const upperTreasury = `0x${TREASURY_ADDR.slice(2).toUpperCase()}`
    await wrapper.get('[data-testid="forwarder-config-hub-bsc"]').setValue(upperTreasury)
    await wrapper.get('[data-testid="forwarder-config-hub-ethereum"]').setValue(upperTreasury)
    await flushPromises()
    expect(saveBtn().attributes('disabled')).toBeDefined()
    expect(wrapper.text()).toContain('admin.crypto.forwarder.validationHubEqualsTreasury')
  })

  it('requires every enabled EVM chain to have a valid identical hub when enabled (ignoring Solana)', async () => {
    currentConfigChains = ['bsc', 'ethereum', 'polygon', 'plasma', 'solana']
    currentConfigHubs = { bsc: HUB_BSC }

    const wrapper = renderPanel()
    await flushPromises()
    await wrapper.get('[data-testid="forwarder-config-toggle"]').trigger('click')
    await flushPromises()

    const saveBtn = () => wrapper.get('[data-testid="forwarder-config-save"]')
    expect(saveBtn().attributes('disabled')).toBeDefined()

    const groupErr = wrapper.get('[data-testid="forwarder-config-hubs-error"]').text()
    expect(groupErr).toContain('admin.crypto.forwarder.validationEnabledChainsMissingHub')
    expect(groupErr).toContain('Ethereum (ERC20)')
    expect(groupErr).toContain('Polygon (PoS)')
    expect(groupErr).toContain('Plasma')
    expect(groupErr.toLowerCase()).not.toContain('solana')

    // Filling remaining enabled EVM chains with the same deterministic hub unblocks Save
    await wrapper.get('[data-testid="forwarder-config-hub-ethereum"]').setValue(HUB_BSC)
    await wrapper.get('[data-testid="forwarder-config-hub-polygon"]').setValue(HUB_BSC)
    await wrapper.get('[data-testid="forwarder-config-hub-plasma"]').setValue(HUB_BSC)
    await flushPromises()
    expect(wrapper.find('[data-testid="forwarder-config-hubs-error"]').exists()).toBe(false)
    expect(saveBtn().attributes('disabled')).toBeUndefined()

    // Also works when enabledChains is passed directly as a prop and persisted config omits chains
    currentConfigChains = undefined
    const propWrapper = renderPanel({ enabledChains: ['bsc', 'arbitrum', 'solana'] })
    await flushPromises()
    await propWrapper.get('[data-testid="forwarder-config-toggle"]').trigger('click')
    await flushPromises()
    expect(propWrapper.get('[data-testid="forwarder-config-hubs-error"]').text()).toContain(
      'Arbitrum One'
    )
    expect(propWrapper.get('[data-testid="forwarder-config-save"]').attributes('disabled')).toBeDefined()
  })

  it('supports per-chain allowed_tokens editing, validation, deduplication, empty-array omission, and retired_hubs preservation', async () => {
    currentConfigChains = ['bsc', 'ethereum', 'solana']
    currentConfigHubs = { bsc: HUB_BSC, ethereum: HUB_BSC }
    currentConfigAllowedTokens = { bsc: [TOKEN_USDT_BSC] }
    currentConfigRetiredHubs = [RETIRED_HUB_ENTRY]

    const wrapper = renderPanel()
    await flushPromises()
    await wrapper.get('[data-testid="forwarder-config-toggle"]').trigger('click')
    await flushPromises()

    // Existing BSC token rendered
    expect(wrapper.get('[data-testid="forwarder-allowed-token-item-bsc-0"]').text()).toContain(
      TOKEN_USDT_BSC
    )

    // Invalid token rejected with localized inline error
    await wrapper.get('[data-testid="forwarder-allowed-token-input-ethereum"]').setValue('not-an-erc20')
    await wrapper.get('[data-testid="forwarder-allowed-token-add-ethereum"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="forwarder-allowed-token-error-ethereum"]').text()).toContain(
      'admin.crypto.forwarder.validationAllowedTokenInvalid'
    )
    expect(wrapper.get('[data-testid="forwarder-config-save"]').attributes('disabled')).toBeDefined()

    // Add valid token + duplicate (case-insensitive) via comma/newline list on BSC
    await wrapper
      .get('[data-testid="forwarder-allowed-token-input-ethereum"]')
      .setValue(TOKEN_USDT_ETH)
    await wrapper.get('[data-testid="forwarder-allowed-token-add-ethereum"]').trigger('click')
    await wrapper
      .get('[data-testid="forwarder-allowed-token-input-bsc"]')
      .setValue(`${TOKEN_USDT_BSC.toLowerCase()}, ${TOKEN_USDC_BSC}`)
    await wrapper.get('[data-testid="forwarder-allowed-token-add-bsc"]').trigger('click')
    await flushPromises()

    // Remove the original BSC token so only USDC remains on BSC
    await wrapper.get('[data-testid="forwarder-allowed-token-remove-bsc-0"]').trigger('click')
    // Remove Ethereum token completely so ethereum array becomes empty and must be omitted
    await wrapper.get('[data-testid="forwarder-allowed-token-remove-ethereum-0"]').trigger('click')
    await flushPromises()

    await wrapper.get('[data-testid="forwarder-config-form"]').trigger('submit')
    await flushPromises()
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
            ethereum: HUB_BSC
          },
          allowed_tokens: {
            bsc: [TOKEN_USDC_BSC]
          },
          retired_hubs: [RETIRED_HUB_ENTRY]
        }
      },
      {
        headers: { 'X-Crypto-Grant': grantCredential },
        _retry: true
      }
    )

    // Removing the last token omits allowed_tokens completely instead of sending empty arrays
    currentConfigAllowedTokens = { bsc: [TOKEN_USDC_BSC] }
    await wrapper.get('[data-testid="forwarder-config-toggle"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="forwarder-allowed-token-remove-bsc-0"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="forwarder-config-form"]').trigger('submit')
    await flushPromises()

    const secondPutPayload = mocks.put.mock.calls[1]?.[1] as {
      evm_forwarder: Record<string, unknown>
    }
    expect(secondPutPayload.evm_forwarder).not.toHaveProperty('allowed_tokens')
  })

  it('renders env_pinned lock badge/banner, retired_hubs_count summary, keeps pinned inputs read-only while allowing allowed_tokens edits', async () => {
    currentStatus = {
      ...buildActiveStatus(),
      env_pinned: true,
      retired_hubs_count: 2,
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
    currentConfigChains = ['bsc']
    currentConfigHubs = { bsc: HUB_BSC }
    currentConfigAllowedTokens = { bsc: [TOKEN_USDT_BSC] }

    const wrapper = renderPanel()
    await flushPromises()

    expect(wrapper.get('[data-testid="forwarder-env-pinned-badge"]').text()).toContain(
      'admin.crypto.forwarder.envPinnedBadge'
    )
    expect(wrapper.get('[data-testid="forwarder-env-pinned-banner"]').text()).toContain(
      'admin.crypto.forwarder.envPinnedBannerTitle'
    )
    expect(wrapper.get('[data-testid="forwarder-retired-hubs-badge"]').text()).toContain(
      '"count":2'
    )
    expect(wrapper.get('[data-testid="forwarder-retired-hubs-summary"]').text()).toContain(
      '"count":2'
    )

    await wrapper.get('[data-testid="forwarder-config-toggle"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="forwarder-env-pinned-banner"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="forwarder-config-env-pinned-note"]').exists()).toBe(false)

    const treasuryInput = wrapper.get('[data-testid="forwarder-config-treasury"]')
    const hashInput = wrapper.get('[data-testid="forwarder-config-init-code-hash"]')
    const bscHubInput = wrapper.get('[data-testid="forwarder-config-hub-bsc"]')
    expect(treasuryInput.attributes('readonly')).toBeDefined()
    expect(hashInput.attributes('readonly')).toBeDefined()
    expect(bscHubInput.attributes('readonly')).toBeDefined()

    // Programmatic edit on pinned inputs cannot mutate submitted draft state
    await treasuryInput.setValue(WRONG_TREASURY)
    await hashInput.setValue(ZERO_HASH)
    await bscHubInput.setValue(HUB_ETH)
    await flushPromises()

    // Non-pinned allowed_tokens editor remains editable and savable
    const tokenInput = wrapper.get('[data-testid="forwarder-allowed-token-input-bsc"]')
    expect(tokenInput.attributes('readonly')).toBeUndefined()
    await tokenInput.setValue(TOKEN_USDC_BSC)
    await wrapper.get('[data-testid="forwarder-allowed-token-add-bsc"]').trigger('click')
    await flushPromises()

    await wrapper.get('[data-testid="forwarder-config-form"]').trigger('submit')
    await flushPromises()
    await wrapper.get('#crypto-security-code').setValue('123456')
    await flushPromises()

    expect(mocks.put).toHaveBeenCalledTimes(1)
    expect(mocks.put.mock.calls[0]?.[1]).toEqual({
      evm_forwarder: {
        enabled: true,
        treasury: TREASURY_ADDR,
        init_code_hash: VALID_INIT_CODE_HASH,
        hub_addresses: { bsc: HUB_BSC },
        allowed_tokens: { bsc: [TOKEN_USDT_BSC, TOKEN_USDC_BSC] }
      }
    })
  })

  it('shows calm informational non-worker note when is_crypto_worker is false and operator is not configured', async () => {
    currentStatus = {
      enabled: true,
      mode: 'create2_forwarder',
      treasury: TREASURY_ADDR,
      init_code_hash: VALID_INIT_CODE_HASH,
      operator_configured: false,
      operator_address: '',
      is_crypto_worker: false,
      env_pinned: true,
      retired_hubs_count: 0,
      legacy_hd_eoa_count: 10,
      forwarder_count: 3,
      chains: [
        {
          chain: 'bsc',
          hub_address: HUB_BSC,
          status: 'verified',
          verified: true,
          paused: false,
          operator_authorized: false
        }
      ]
    }

    const wrapper = renderPanel()
    await flushPromises()

    expect(wrapper.get('[data-testid="forwarder-operator-badge"]').text()).toContain(
      'admin.crypto.forwarder.operatorIsolatedToWorkerBadge'
    )
    expect(wrapper.get('[data-testid="forwarder-operator-badge"]').text()).not.toContain(
      'admin.crypto.forwarder.operatorNotConfigured'
    )
    expect(wrapper.get('[data-testid="forwarder-operator-non-worker-note"]').text()).toContain(
      'admin.crypto.forwarder.operatorNonWorkerNote'
    )
    expect(wrapper.get('[data-testid="forwarder-chain-operator-bsc"]').text()).toContain(
      'admin.crypto.forwarder.operatorCheckedOnWorker'
    )
    expect(wrapper.find('[data-testid="forwarder-retired-hubs-badge"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="forwarder-load-error"]').exists()).toBe(false)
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

  it('disables draft inputs until initial config read resolves so allowed_tokens cannot be wiped by early edits', async () => {
    let resolveConfig!: (val: unknown) => void
    const pendingConfig = new Promise((resolve) => {
      resolveConfig = resolve
    })
    mocks.get.mockImplementation(async (path: string) => {
      if (path.endsWith('/forwarder/status')) return { data: { data: currentStatus } }
      if (path.endsWith('/admin/crypto/config')) return pendingConfig
      return { data: {} }
    })

    const wrapper = renderPanel({ enabledChains: ['bsc'] })
    await flushPromises()
    await wrapper.get('[data-testid="forwarder-config-toggle"]').trigger('click')

    // While configLoading is in flight, form inputs are disabled and edits are ignored.
    expect(wrapper.find('[data-testid="forwarder-config-loading-draft"]').exists()).toBe(true)
    expect((wrapper.get('[data-testid="forwarder-config-treasury"]').element as HTMLInputElement).disabled).toBe(true)
    expect((wrapper.get('[data-testid="forwarder-config-save"]').element as HTMLButtonElement).disabled).toBe(true)

    resolveConfig({
      data: {
        data: {
          chains: ['bsc'],
          evm_forwarder: {
            enabled: true,
            treasury: TREASURY_ADDR,
            init_code_hash: VALID_INIT_CODE_HASH,
            hub_addresses: { bsc: HUB_BSC },
            allowed_tokens: { bsc: [TOKEN_USDT_BSC, TOKEN_USDC_BSC] }
          }
        }
      }
    })
    await flushPromises()

    expect((wrapper.get('[data-testid="forwarder-config-treasury"]').element as HTMLInputElement).disabled).toBe(false)
    expect(wrapper.get('[data-testid="forwarder-allowed-tokens-list-bsc"]').text()).toContain(TOKEN_USDT_BSC)
    expect(wrapper.get('[data-testid="forwarder-allowed-tokens-list-bsc"]').text()).toContain(TOKEN_USDC_BSC)
  })

  it('prefers freshly loaded persisted chains over stale parent enabledChains prop for validation', async () => {
    currentConfigChains = ['bsc']
    currentConfigHubs = { bsc: HUB_BSC }

    // Parent prop still lists polygon, but persisted config loaded only bsc -> Save must stay valid.
    const wrapper = renderPanel({ enabledChains: ['bsc', 'polygon'] })
    await flushPromises()
    await wrapper.get('[data-testid="forwarder-config-toggle"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="forwarder-config-hubs-error"]').exists()).toBe(false)
    expect((wrapper.get('[data-testid="forwarder-config-save"]').element as HTMLButtonElement).disabled).toBe(false)
  })

  it('routes protected forwarder updates through dedicated /signer/sweep-destination dialog when sweep_destination_lock is active', async () => {
    currentConfigChains = ['bsc']
    currentConfigHubs = { bsc: HUB_BSC }
    currentConfigDestinationLock = { evm: TREASURY_ADDR, locked_at: '2026-12-01T00:00:00Z' }

    const wrapper = renderPanel({ enabledChains: ['bsc'] })
    await flushPromises()
    await wrapper.get('[data-testid="forwarder-config-toggle"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="forwarder-config-destination-locked-note"]').exists()).toBe(true)

    const newTreasury = '0x7777777777777777777777777777777777777777'
    await wrapper.get('[data-testid="forwarder-config-treasury"]').setValue(newTreasury)
    await wrapper.get('[data-testid="forwarder-config-form"]').trigger('submit')
    await flushPromises()

    // Dedicated sweep-destination dialog opens with verbatim risk phrase from backend.
    expect(wrapper.find('[data-testid="forwarder-sweep-lock-form"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="forwarder-sweep-lock-expected-phrase"]').text()).toBe('我已核对并确认风险')

    // Fill risk phrase, check acknowledge, enter 6-digit TOTP, submit.
    await wrapper.get('[data-testid="forwarder-sweep-lock-phrase-input"]').setValue('我已核对并确认风险')
    const ackEl = wrapper.get('[data-testid="forwarder-sweep-lock-ack"]')
    await ackEl.trigger('click')
    // Ensure checkbox v-model updates across Nuxt UI stub/input variants
    const checkboxInput = ackEl.find('input[type="checkbox"]')
    if (checkboxInput.exists() && !(checkboxInput.element as HTMLInputElement).checked) {
      await checkboxInput.setValue(true)
    }
    const totpInputs = wrapper.findAll('#forwarder-sweep-lock-totp input, [id^="forwarder-sweep-lock-totp"] input')
    if (totpInputs.length === 6) {
      for (let i = 0; i < 6; i++) {
        await totpInputs[i].setValue(String(i + 1))
      }
    } else {
      await wrapper.get('#forwarder-sweep-lock-totp').setValue('123456')
    }
    await flushPromises()

    await wrapper.get('[data-testid="forwarder-sweep-lock-form"]').trigger('submit')
    await flushPromises()

    expect(mocks.put).not.toHaveBeenCalled()
    expect(mocks.post).toHaveBeenCalledWith(
      '/admin/crypto/security/operation-intent',
      { action: 'forwarder_config_change' },
      expect.any(Object)
    )
    expect(mocks.post).toHaveBeenCalledWith(
      '/admin/crypto/signer/sweep-destination',
      expect.objectContaining({
        totp_code: '123456',
        risk_phrase: '我已核对并确认风险',
        acknowledge_risk: true,
        evm_forwarder: expect.objectContaining({
          enabled: true,
          treasury: newTreasury,
          init_code_hash: VALID_INIT_CODE_HASH,
          hub_addresses: { bsc: HUB_BSC }
        })
      }),
      expect.any(Object)
    )
  })

  it('renders v1 immutable vs v2 UUPS hub badges, copyable implementation address, and humanized governance delay', async () => {
    const V2_IMPL = '0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa'
    currentStatus = {
      ...buildActiveStatus(),
      chains: [
        {
          chain: 'bsc',
          hub_address: HUB_BSC,
          status: 'verified',
          verified: true,
          paused: false,
          operator_authorized: true,
          hub_version: 2,
          implementation: V2_IMPL,
          governance_delay_seconds: 172800
        },
        {
          chain: 'ethereum',
          hub_address: HUB_ETH,
          status: 'verified',
          verified: true,
          paused: false,
          operator_authorized: true,
          hub_version: 2,
          implementation: V2_IMPL
          // omitted governance_delay_seconds on v2 normalizes to 0
        },
        {
          chain: 'polygon',
          hub_address: HUB_POLYGON,
          status: 'verified',
          verified: true,
          paused: false,
          operator_authorized: true,
          hub_version: 1
        },
        {
          chain: 'plasma',
          hub_address: '',
          status: 'unconfigured',
          verified: false,
          paused: false,
          operator_authorized: false
        }
      ]
    }

    const wrapper = renderPanel()
    await flushPromises()

    // Treasury card switches to timelock-controlled v2 label when any v2 hub is present
    expect(wrapper.get('[data-testid="forwarder-treasury-card"]').text()).toContain(
      'admin.crypto.forwarder.treasuryLabelV2'
    )
    expect(wrapper.find('[data-testid="forwarder-timelock-alert"]').exists()).toBe(false)

    // BSC: v2 UUPS + truncated copyable implementation + 48h delay
    expect(wrapper.get('[data-testid="forwarder-chain-version-bsc"]').text()).toContain(
      'admin.crypto.forwarder.hubVersionV2:{"version":2}'
    )
    expect(wrapper.get('[data-testid="forwarder-chain-impl-bsc"]').text()).toBe('0xaaaaaa…aaaaaa')
    expect(wrapper.get('[data-testid="forwarder-chain-impl-bsc"]').attributes('title')).toBe(V2_IMPL)
    expect(wrapper.get('[data-testid="forwarder-chain-delay-bsc"]').text()).toContain('48h')
    await wrapper.get('[data-testid="forwarder-copy-impl-bsc"]').trigger('click')
    expect(mocks.writeText).toHaveBeenCalledWith(V2_IMPL)

    // Ethereum: v2 with omitted delay displays explicit zero-timelock warning text
    expect(wrapper.get('[data-testid="forwarder-chain-delay-ethereum"]').text()).toContain(
      'admin.crypto.forwarder.governanceDelayZero'
    )

    // Polygon: v1 immutable badge and no v2 metadata strip
    expect(wrapper.get('[data-testid="forwarder-chain-version-polygon"]').text()).toContain(
      'admin.crypto.forwarder.hubVersionV1'
    )
    expect(wrapper.find('[data-testid="forwarder-chain-v2-meta-polygon"]').exists()).toBe(false)

    // Plasma: unconfigured shows neither version badge nor v2 metadata
    expect(wrapper.find('[data-testid="forwarder-chain-version-plasma"]').exists()).toBe(false)
  })

  it('displays high-visibility timelock alert banner & per-chain callout for pending treasury and UUPS upgrade, and ignores zero addresses', async () => {
    const V2_IMPL = '0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa'
    const PENDING_TREASURY = '0xbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb'
    const PENDING_IMPL = '0xcccccccccccccccccccccccccccccccccccccccc'
    const nowSec = Math.floor(Date.now() / 1000)
    const futureEta = nowSec + 172800
    const pastEta = nowSec - 120

    currentStatus = {
      ...buildActiveStatus(),
      chains: [
        {
          chain: 'bsc',
          hub_address: HUB_BSC,
          status: 'verified',
          verified: true,
          paused: false,
          operator_authorized: true,
          hub_version: 2,
          implementation: V2_IMPL,
          governance_delay_seconds: 172800,
          pending_treasury: PENDING_TREASURY,
          treasury_effective_at: futureEta
        },
        {
          chain: 'ethereum',
          hub_address: HUB_ETH,
          status: 'verified',
          verified: true,
          paused: false,
          operator_authorized: true,
          hub_version: 2,
          implementation: V2_IMPL,
          governance_delay_seconds: 172800,
          pending_implementation: PENDING_IMPL,
          upgrade_effective_at: pastEta
        },
        {
          chain: 'polygon',
          hub_address: HUB_POLYGON,
          status: 'verified',
          verified: true,
          paused: false,
          operator_authorized: true,
          hub_version: 2,
          implementation: V2_IMPL,
          governance_delay_seconds: 172800,
          // Zero addresses must be sanitized out and never raise a false timelock alert
          pending_treasury: ZERO_ADDRESS,
          pending_implementation: ZERO_ADDRESS
        }
      ]
    }

    const wrapper = renderPanel()
    await flushPromises()

    // Top-level high-visibility timelock banner escalates because ethereum upgrade ETA elapsed
    const alert = wrapper.get('[data-testid="forwarder-timelock-alert"]')
    expect(alert.text()).toContain('admin.crypto.forwarder.timelockAlertExecutableTitle:{"count":2}')
    expect(alert.text()).toContain('admin.crypto.forwarder.timelockAlertDesc')
    expect(wrapper.find('[data-testid="forwarder-timelock-entry-bsc-treasury"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="forwarder-timelock-entry-ethereum-upgrade"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="forwarder-timelock-entry-polygon-treasury"]').exists()).toBe(false)

    // BSC per-chain pending treasury callout shows target, countdown, UTC ETA, and cancel hint
    const bscTimelock = wrapper.get('[data-testid="forwarder-chain-timelock-bsc"]')
    expect(bscTimelock.text()).toContain(PENDING_TREASURY)
    expect(bscTimelock.text()).toContain('admin.crypto.forwarder.pendingTreasuryCancelHint')
    expect(wrapper.get('[data-testid="forwarder-chain-treasury-countdown-bsc"]').text()).toContain(
      'admin.crypto.forwarder.timelockCountdownRemaining'
    )
    expect(wrapper.get('[data-testid="forwarder-chain-treasury-eta-bsc"]').text()).toContain('UTC')
    await wrapper.get('[data-testid="forwarder-copy-chain-pending-treasury-bsc"]').trigger('click')
    expect(mocks.writeText).toHaveBeenCalledWith(PENDING_TREASURY)

    // Ethereum per-chain pending UUPS upgrade shows executable-now badge and cancel hint
    const ethTimelock = wrapper.get('[data-testid="forwarder-chain-timelock-ethereum"]')
    expect(ethTimelock.text()).toContain(PENDING_IMPL)
    expect(ethTimelock.text()).toContain('admin.crypto.forwarder.pendingUpgradeCancelHint')
    expect(wrapper.get('[data-testid="forwarder-chain-upgrade-countdown-ethereum"]').text()).toContain(
      'admin.crypto.forwarder.timelockCountdownReady'
    )
    expect(wrapper.get('[data-testid="forwarder-chain-timelock-badge-ethereum"]').text()).toContain(
      'admin.crypto.forwarder.timelockExecutableBadge'
    )

    // Polygon zero-address fields produce no false timelock badge or callout
    expect(wrapper.find('[data-testid="forwarder-chain-timelock-polygon"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="forwarder-chain-timelock-badge-polygon"]').exists()).toBe(false)
  })

  it('escalates critically on governance_delay_pending with 0s target, alerts on pending_owner, and displays raw timelock_warning fallback', async () => {
    const V2_IMPL = '0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa'
    const PENDING_OWNER = '0xdddddddddddddddddddddddddddddddddddddddd'
    const nowSec = Math.floor(Date.now() / 1000)

    currentStatus = {
      ...buildActiveStatus(),
      chains: [
        {
          chain: 'bsc',
          hub_address: HUB_BSC,
          status: 'verified',
          verified: true,
          paused: false,
          operator_authorized: true,
          hub_version: 2,
          implementation: V2_IMPL,
          governance_delay_seconds: 172800,
          governance_delay_pending: true,
          pending_governance_delay_seconds: 0,
          governance_delay_effective_at: nowSec + 7200
        },
        {
          chain: 'ethereum',
          hub_address: HUB_ETH,
          status: 'verified',
          verified: true,
          paused: false,
          operator_authorized: true,
          hub_version: 2,
          implementation: V2_IMPL,
          governance_delay_seconds: 172800,
          pending_owner: PENDING_OWNER,
          ownership_effective_at: nowSec + 86400
        },
        {
          chain: 'polygon',
          hub_address: HUB_POLYGON,
          status: 'verified',
          verified: true,
          paused: false,
          operator_authorized: true,
          hub_version: 2,
          implementation: V2_IMPL,
          governance_delay_seconds: 172800,
          // Fallback: raw backend timelock_warning with zero structured fields must still alert
          timelock_warning: 'custom_queue pending on-chain'
        },
        {
          chain: 'arbitrum',
          hub_address: HUB_ARB,
          status: 'verified',
          verified: true,
          paused: false,
          operator_authorized: true,
          hub_version: 2,
          implementation: V2_IMPL,
          governance_delay_seconds: 172800,
          pending_owner: ZERO_ADDRESS,
          ownership_effective_at: nowSec + 3600
        }
      ]
    }

    const wrapper = renderPanel()
    await flushPromises()

    // Top-level alert critically escalates due to 0s governance delay reduction across 3 affected chains
    const alert = wrapper.get('[data-testid="forwarder-timelock-alert"]')
    expect(alert.text()).toContain('admin.crypto.forwarder.timelockAlertZeroDelayTitle:{"count":3}')
    expect(wrapper.find('[data-testid="forwarder-timelock-entry-bsc-governance_delay"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="forwarder-timelock-delay-target-bsc"]').text()).toContain(
      'admin.crypto.forwarder.governanceDelayZero'
    )
    expect(wrapper.find('[data-testid="forwarder-timelock-entry-ethereum-ownership"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="forwarder-timelock-entry-polygon-warning"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="forwarder-timelock-warning-text-polygon"]').text()).toContain(
      'custom_queue pending on-chain'
    )
    expect(wrapper.find('[data-testid="forwarder-timelock-entry-arbitrum-ownership"]').exists()).toBe(false)

    // BSC: per-chain 0s delay critical escalation badge, warning copy, ETA, and cancelGovernanceDelay hint
    expect(wrapper.get('[data-testid="forwarder-chain-timelock-badge-bsc"]').text()).toContain(
      'admin.crypto.forwarder.timelockZeroDelayBadge'
    )
    const bscDelay = wrapper.get('[data-testid="forwarder-chain-pending-delay-bsc"]')
    expect(bscDelay.text()).toContain('admin.crypto.forwarder.pendingGovernanceDelayZeroTitle')
    expect(bscDelay.text()).toContain('admin.crypto.forwarder.governanceDelayZero')
    expect(wrapper.get('[data-testid="forwarder-chain-delay-zero-warning-bsc"]').text()).toContain(
      'admin.crypto.forwarder.pendingGovernanceDelayZeroWarning'
    )
    expect(bscDelay.text()).toContain('admin.crypto.forwarder.pendingGovernanceDelayCancelHint')
    expect(wrapper.get('[data-testid="forwarder-chain-delay-eta-bsc"]').text()).toContain('UTC')

    // Ethereum: per-chain pending_owner with copyable address, ETA, countdown, and cancelOwnershipTransfer hint
    const ethOwner = wrapper.get('[data-testid="forwarder-chain-pending-owner-ethereum"]')
    expect(ethOwner.text()).toContain(PENDING_OWNER)
    expect(ethOwner.text()).toContain('admin.crypto.forwarder.pendingOwnershipCancelHint')
    expect(wrapper.get('[data-testid="forwarder-chain-owner-eta-ethereum"]').text()).toContain('UTC')
    await wrapper.get('[data-testid="forwarder-copy-chain-pending-owner-ethereum"]').trigger('click')
    expect(mocks.writeText).toHaveBeenCalledWith(PENDING_OWNER)

    // Polygon: raw timelock_warning fallback callout
    const polygonFallback = wrapper.get('[data-testid="forwarder-chain-timelock-warning-polygon"]')
    expect(polygonFallback.text()).toContain('custom_queue pending on-chain')
    expect(polygonFallback.text()).toContain('admin.crypto.forwarder.pendingGenericWarningTitle')

    // Arbitrum: zero-address pending_owner stripped -> no false alert
    expect(wrapper.find('[data-testid="forwarder-chain-timelock-arbitrum"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="forwarder-chain-timelock-badge-arbitrum"]').exists()).toBe(false)
  })

  it('ticks live timelock countdown every 1 second when less than 1 hour remains and preserves retired_treasuries on save', async () => {
    vi.useFakeTimers()
    try {
      const fixedNowMs = Date.parse('2026-12-25T12:00:00Z')
      vi.setSystemTime(fixedNowMs)
      const nowSec = Math.floor(fixedNowMs / 1000)
      const V2_IMPL = '0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa'
      const RETIRED_TREASURY = '0x6666666666666666666666666666666666666666'

      currentStatus = {
        ...buildActiveStatus(),
        chains: [
          {
            chain: 'bsc',
            hub_address: HUB_BSC,
            status: 'verified',
            verified: true,
            paused: false,
            operator_authorized: true,
            hub_version: 2,
            implementation: V2_IMPL,
            governance_delay_seconds: 172800,
            governance_delay_pending: true,
            pending_governance_delay_seconds: 86400,
            governance_delay_effective_at: nowSec + 45
          }
        ]
      }
      currentConfigChains = ['bsc']
      currentConfigHubs = { bsc: HUB_BSC }
      currentConfigAllowedTokens = { bsc: [TOKEN_USDT_BSC] }
      currentConfigRetiredTreasuries = [RETIRED_TREASURY]

      const wrapper = renderPanel()
      await flushPromises()

      expect(wrapper.get('[data-testid="forwarder-chain-delay-countdown-bsc"]').text()).toContain('"remaining":"45s"')
      expect(wrapper.get('[data-testid="forwarder-chain-delay-target-bsc"]').text()).toContain('24h')

      // Advance 1 second -> smooth 1s tick updates 45s -> 44s
      await vi.advanceTimersByTimeAsync(1_000)
      expect(wrapper.get('[data-testid="forwarder-chain-delay-countdown-bsc"]').text()).toContain('"remaining":"44s"')

      // Advance remaining 44 seconds -> transitions to executable now
      await vi.advanceTimersByTimeAsync(44_000)
      expect(wrapper.get('[data-testid="forwarder-chain-delay-countdown-bsc"]').text()).toContain(
        'admin.crypto.forwarder.timelockCountdownReady'
      )

      // Saving forwarder config preserves retired_treasuries untouched
      await wrapper.get('[data-testid="forwarder-config-toggle"]').trigger('click')
      await flushPromises()
      await wrapper.get('[data-testid="forwarder-config-form"]').trigger('submit')
      await flushPromises()
      await wrapper.get('#crypto-security-code').setValue('123456')
      await flushPromises()

      expect(mocks.put).toHaveBeenCalledWith(
        '/admin/crypto/config',
        expect.objectContaining({
          evm_forwarder: expect.objectContaining({
            retired_treasuries: [RETIRED_TREASURY]
          })
        }),
        expect.any(Object)
      )
    } finally {
      vi.useRealTimers()
    }
  })

  it('renders Mode 3 v3 ephemeral UUPS badge alongside implementation and timelock metadata', async () => {
    const V3_IMPL = '0x3030303030303030303030303030303030303030'
    currentStatus = {
      ...buildActiveStatus(),
      chains: [
        {
          chain: 'bsc',
          hub_address: HUB_BSC,
          status: 'verified',
          verified: true,
          paused: false,
          operator_authorized: true,
          hub_version: 3,
          implementation: V3_IMPL,
          governance_delay_seconds: 172800
        }
      ]
    }

    const wrapper = renderPanel()
    await flushPromises()

    expect(wrapper.get('[data-testid="forwarder-chain-version-bsc"]').text()).toContain(
      'admin.crypto.forwarder.hubVersionV3:{"version":3}'
    )
    expect(wrapper.get('[data-testid="forwarder-chain-impl-bsc"]').attributes('title')).toBe(V3_IMPL)
    expect(wrapper.get('[data-testid="forwarder-chain-delay-bsc"]').text()).toContain('48h')
  })
})
