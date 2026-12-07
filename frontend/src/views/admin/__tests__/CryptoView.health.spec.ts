import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { clearCryptoGrant } from '@/composables/cryptoGrant'
import { enableAutoUnmount, flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import CryptoView from '../CryptoView.vue'
import { formatCryptoBalance } from '@/utils/cryptoSharedConfig'

const mocks = vi.hoisted(() => ({
  get: vi.fn(),
  post: vi.fn(),
  put: vi.fn(),
  showSuccess: vi.fn(),
  showError: vi.fn(),
  showWarning: vi.fn()
}))
vi.mock('@/api/client', () => ({ apiClient: mocks }))
vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showSuccess: mocks.showSuccess,
    showError: mocks.showError,
    showWarning: mocks.showWarning
  })
}))
vi.mock('@/stores', () => ({
  useAppStore: () => ({
    showSuccess: mocks.showSuccess,
    showError: mocks.showError,
    showWarning: mocks.showWarning
  })
}))
vi.mock('@/composables/useClipboard', () => ({ useClipboard: () => ({ copyToClipboard: vi.fn().mockResolvedValue(true) }) }))
vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string, params?: Record<string, unknown>) => (params ? `${key}${JSON.stringify(params)}` : key) })
}))
vi.mock('@/components/layout/AppLayout.vue', () => ({ default: { template: '<div><slot /></div>' } }))
vi.mock('@/components/crypto/CryptoWalletSecurityPanel.vue', () => ({ default: { name: 'CryptoWalletSecurityPanel', emits: ['change', 'recovered'], template: '<div />' } }))
vi.mock('@/components/crypto/signer/SignerShardsPanel.vue', () => ({
  default: { name: 'SignerShardsPanel', emits: ['change', 'open-sweep', 'unlocked', 'expired'], template: '<div />' }
}))
vi.mock('@/components/crypto/signer/ShardUnlockDialog.vue', () => ({
  default: { name: 'ShardUnlockDialog', props: ['show', 'mode', 'crypto', 'locked'], template: '<div />' }
}))
enableAutoUnmount(afterEach)

let walletStatus: Record<string, unknown>
let hotWalletsFixture: Array<Record<string, unknown>>

beforeEach(() => {
  vi.resetAllMocks()
  clearCryptoGrant()
  localStorage.setItem('auth_token', 'test-administrator-jwt-session')
  walletStatus = { ok: true, configured: true, ready: true, enabled: true, signer_locked: false }
  hotWalletsFixture = [
    { address: '0x3356400000000000000000000000000000586100', chain: 'bsc', balance: '0.022654717358106477', symbol: 'BNB', enough: true },
    { address: '0x3356400000000000000000000000000000586100', chain: 'ethereum', balance: '0.008330432557206267', symbol: 'ETH', enough: true },
    { address: '0x3356400000000000000000000000000000586100', chain: 'polygon', balance: '96.039230133202709688', symbol: 'POL', enough: true }
  ]
  mocks.get.mockImplementation(async (path: string) => {
    if (path === '/user/bark') return { data: { data: { configured: true, enabled: true } } }
    if (path.endsWith('/security/status')) return { data: { enabled: true, feature_enabled: true, can_setup: true } }
    if (path.endsWith('/sweep/readiness')) return { data: { data: { ready: true, reason: '', wallet_ok: true, wallet_ready: true, channel_enabled: true } } }
    let data: unknown = []
    if (path.endsWith('/config')) {
      data = {
        enabled: true,
        chains: ['bsc', 'ethereum', 'polygon'],
        rpc: {},
        rpc_configured: ['bsc', 'ethereum', 'polygon'],
        sweep_global_threshold: 100,
        sweep_min_per_address: {},
        gas_topup: {},
        hot_wallet_evm: '0x1234567890123456789012345678901234567890',
        hot_wallet_solana: '',
        hot_index: 0,
        sweep_auto: false,
        confirmations: {},
        scan_range: {},
        credit_min_amount: 1,
        credit_max_amount: 10000,
        credit_multiplier: 1
      }
    }
    if (path.endsWith('/addresses')) data = { items: [], total: 0, summary: { address_count: 0, deposit_count: 0, credited_total: 0, swept_total: 0 } }
    if (path.endsWith('/wallet/status')) data = { ...walletStatus }
    if (path.endsWith('/pool')) data = { free: { evm: 0, solana: 161 }, low_watermark: 10 }
    if (path.endsWith('/hot-wallet')) data = hotWalletsFixture
    if (path.endsWith('/hot-wallet/address')) data = { index: 0, evm: '0x3356400000000000000000000000000000586100', solana: '' }
    if (path.endsWith('/sweep/plan')) data = { Entries: [], TotalUSD: 0, DryRun: true }
    if (path.endsWith('/deposits')) data = { items: [], summary: { total: 0, credited: 0, pending: 0, ignored: 0, amount: 0 } }
    return { data: { data }, status: 200 }
  })
  mocks.post.mockImplementation(async (path: string) => {
    if (path.endsWith('/security/verify')) {
      return { data: { data: { credential: 'test-payment-grant-credential-32-bytes-minimum', expires_in: 300, expires_at: new Date(Date.now() + 300_000).toISOString() } }, status: 200 }
    }
    if (path.endsWith('/pool/top-up')) {
      return { data: { data: { free: { evm: 500, solana: 661 }, low_watermark: 10 } }, status: 200 }
    }
    return { data: { data: {} }, status: 200 }
  })
})

afterEach(() => {
  clearCryptoGrant()
})

async function openConfigHealth(): Promise<VueWrapper> {
  const wrapper = mount(CryptoView, { global: { stubs: { teleport: true } } })
  await flushPromises()
  const tab = wrapper.findAll('[role="tab"]').find(item => item.text() === 'admin.crypto.tabConfig')
  if (!tab) throw new Error('missing config tab')
  await tab.trigger('mousedown', { button: 0 })
  await flushPromises()
  const health = wrapper.get('[data-testid="crypto-health"]')
  const refresh = health.findAll('button').find(btn => btn.text() === 'common.refresh')
  if (!refresh) throw new Error('missing refresh button')
  await refresh.trigger('click')
  await flushPromises()
  return wrapper
}

describe('formatCryptoBalance', () => {
  it('truncates 18-decimal gas balances without float drift and preserves dust', () => {
    expect(formatCryptoBalance('0.022654717358106477')).toBe('0.022654')
    expect(formatCryptoBalance('0.008330432557206267')).toBe('0.00833')
    expect(formatCryptoBalance('96.039230133202709688')).toBe('96.0392')
    expect(formatCryptoBalance('0.00000045')).toBe('<0.000001')
    expect(formatCryptoBalance('0.000000000000000000')).toBe('0')
    expect(formatCryptoBalance('10.0000')).toBe('10')
    expect(formatCryptoBalance('')).toBe('—')
  })
})

describe('CryptoView health panel gas formatting and 500 address pool top-up', () => {
  it('renders truncated gas balances with full precision in title and overflow guards', async () => {
    const wrapper = await openConfigHealth()
    const balances = wrapper.findAll('[data-testid="crypto-hot-wallet-balance"]')
    expect(balances).toHaveLength(3)
    expect(balances[0].text()).toBe('0.022654')
    expect(balances[0].attributes('title')).toBe('0.022654717358106477 BNB')
    expect(balances[0].classes()).toContain('break-all')
    expect(balances[1].text()).toBe('0.00833')
    expect(balances[1].attributes('title')).toBe('0.008330432557206267 ETH')
    expect(balances[2].text()).toBe('96.0392')
    expect(balances[2].attributes('title')).toBe('96.039230133202709688 POL')
  })

  it('tops up 500 addresses on demand and refreshes free pool counts immediately', async () => {
    const wrapper = await openConfigHealth()
    const topUpBtn = wrapper.get('[data-testid="crypto-pool-topup"]')
    await topUpBtn.trigger('click')
    await flushPromises()

    const codeInput = wrapper.find('#crypto-security-code')
    if (codeInput.exists()) {
      await codeInput.setValue('123456')
      await wrapper.get('#crypto-security-form').trigger('submit')
      await flushPromises()
    }

    expect(mocks.post).toHaveBeenCalledWith(
      '/admin/crypto/pool/top-up',
      { count: 500 },
      expect.objectContaining({ _retry: true })
    )
    expect(wrapper.get('[data-testid="crypto-health"]').text()).toContain('500')
    expect(wrapper.get('[data-testid="crypto-health"]').text()).toContain('661')
    expect(mocks.showSuccess).toHaveBeenCalledWith('admin.crypto.poolTopUpDone{"count":500}')
  })

  it('warns clearly instead of sending a doomed request when the sharded signer is locked', async () => {
    walletStatus = {
      ok: true,
      configured: true,
      ready: false,
      enabled: true,
      signer_locked: true,
      shards: { configured: true, vault_version: 3, locked: true, auto_enabled: false }
    }
    const wrapper = await openConfigHealth()
    await wrapper.get('[data-testid="crypto-pool-topup"]').trigger('click')
    await flushPromises()

    expect(mocks.showWarning).toHaveBeenCalledWith('admin.crypto.poolTopUpSignerLocked')
    expect(mocks.post.mock.calls.filter(([path]) => String(path).endsWith('/pool/top-up'))).toHaveLength(0)
  })
})
