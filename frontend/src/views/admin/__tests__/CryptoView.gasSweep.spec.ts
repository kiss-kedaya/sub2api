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
const grantResponse = () => ({
  data: { data: { credential: grantCredential, expires_at: new Date(Date.now() + 300000).toISOString(), expires_in: 300 } }
})

const baseConfig = () => ({
  enabled: true,
  chains: ['bsc', 'ethereum'],
  rpc: {},
  rpc_configured: ['bsc', 'ethereum'],
  sweep_global_threshold: 100,
  sweep_min_per_address: { bsc: 3, ethereum: 10 },
  gas_topup: { bsc: 0.002, ethereum: 0.008 },
  hot_wallet_evm: '0x1234567890123456789012345678901234567890',
  hot_wallet_solana: '',
  hot_index: 0,
  sweep_auto: false,
  confirmations: {},
  scan_range: {},
  scan_concurrency: {},
  credit_min_amount: 1,
  credit_max_amount: 10000,
  credit_multiplier: 6.7,
  native_price_url: ''
})

let serverConfig: Record<string, unknown>
let walletStatus: Record<string, unknown>
let sweepRuns: unknown[]

beforeEach(() => {
  vi.resetAllMocks()
  clearCryptoGrant()
  localStorage.setItem('auth_token', 'test-administrator-jwt-session')
  serverConfig = baseConfig()
  walletStatus = { ok: true, configured: true, ready: true, enabled: true }
  sweepRuns = []
  mocks.get.mockImplementation(async (path: string) => {
    if (path === '/user/bark') return { data: { data: { configured: true, enabled: true } } }
    if (path.endsWith('/security/status')) return { data: { enabled: true, feature_enabled: true, can_setup: true } }
    if (path.endsWith('/sweep/readiness')) {
      return {
        data: {
          data: {
            ready: true,
            reason: '',
            channel_enabled: true,
            wallet_ok: true,
            wallet_ready: true,
            signer_locked: false,
            security_locked: false,
            destination_configured: true,
            destination_locked: true
          }
        }
      }
    }
    let data: unknown = []
    if (path.endsWith('/config')) data = JSON.parse(JSON.stringify(serverConfig))
    if (path.endsWith('/addresses')) data = { items: [], total: 0, summary: { address_count: 0, deposit_count: 0, credited_total: 0, swept_total: 0 } }
    if (path.endsWith('/wallet/status')) data = { ...walletStatus }
    if (path.endsWith('/pool')) data = { free: { evm: 10 }, low_watermark: 2 }
    if (path.endsWith('/hot-wallet/address')) data = { index: 0, evm: '0xGAS', solana: '' }
    if (path.endsWith('/sweep/plan')) data = { Entries: [], TotalUSD: 0, DryRun: true }
    if (path.endsWith('/sweep/runs')) data = sweepRuns
    if (path.endsWith('/deposits')) data = { items: [], summary: { total: 0, credited: 0, pending: 0, ignored: 0, amount: 0 } }
    return { data: { data }, status: 200 }
  })
  mocks.put.mockImplementation(async (_path: string, patch: Record<string, unknown>) => {
    Object.assign(serverConfig, patch)
    return { data: { data: { saved: true, applied: true } }, status: 200 }
  })
  mocks.post.mockImplementation(async (path: string) => {
    if (path.endsWith('/security/verify')) return grantResponse()
    if (path.endsWith('/operation-intent')) return { data: { accepted: true }, status: 200 }
    return { data: { data: {} }, status: 200 }
  })
})
afterEach(() => {
  vi.useRealTimers()
  clearCryptoGrant()
})

async function render() {
  const wrapper = mount(CryptoView, { global: { stubs: { teleport: true } } })
  await flushPromises()
  return wrapper
}

async function openTab(wrapper: VueWrapper, tabKey: string) {
  const found = wrapper.findAll('[role="tab"]').find(item => item.text() === tabKey)
  if (!found) throw new Error(`Missing tab: ${tabKey}`)
  await found.trigger('mousedown', { button: 0 })
  await flushPromises()
}

async function verify(wrapper: VueWrapper, code = '123456') {
  await flushPromises()
  await wrapper.get('#crypto-security-code').setValue(code)
  await wrapper.get('#crypto-security-form').trigger('submit')
  await flushPromises()
}

describe('CryptoView per-chain gas_topup, auto_gas_on_deposit, sweep_concurrency and live progress', () => {
  it('renders defaults for auto_gas_on_deposit (true) and sweep_concurrency (4) when backend omits them', async () => {
    const wrapper = await render()
    await openTab(wrapper, 'admin.crypto.tabConfig')

    const autoGas = wrapper.get('[data-testid="crypto-auto-gas-on-deposit"]')
    expect(autoGas.attributes('aria-checked')).toBe('true')

    const concurrency = wrapper.get('[data-testid="crypto-sweep-concurrency"]')
    expect((concurrency.element as HTMLInputElement).value).toBe('4')
    expect(concurrency.attributes('min')).toBe('1')
    expect(concurrency.attributes('max')).toBe('8')
    expect(concurrency.attributes('step')).toBe('1')

    expect((wrapper.get('[data-testid="crypto-gas-topup-bsc"]').element as HTMLInputElement).value).toBe('0.002')
    expect((wrapper.get('[data-testid="crypto-gas-topup-ethereum"]').element as HTMLInputElement).value).toBe('0.008')
  })

  it('requires 2FA verification to edit and submit per-chain gas_topup', async () => {
    const wrapper = await render()
    await openTab(wrapper, 'admin.crypto.tabConfig')

    await wrapper.get('[data-testid="crypto-gas-topup-ethereum"]').setValue(0.012)
    await wrapper.get('.crypto-view__save-bar button').trigger('click')
    await flushPromises()

    expect(mocks.put).not.toHaveBeenCalled()
    expect(wrapper.find('#crypto-security-code').exists()).toBe(true)
    expect(wrapper.text()).toContain('admin.crypto.gasTopup')

    await verify(wrapper, '123456')
    expect(mocks.put).toHaveBeenCalledOnce()
    expect(mocks.put).toHaveBeenCalledWith(
      '/admin/crypto/config',
      { gas_topup: { bsc: 0.002, ethereum: 0.012 } },
      expect.objectContaining({ headers: { 'X-Crypto-Grant': grantCredential } })
    )
  })

  it('submits explicit zero when clearing a per-chain gas_topup input so defaults are not restored', async () => {
    const wrapper = await render()
    await openTab(wrapper, 'admin.crypto.tabConfig')

    await wrapper.get('[data-testid="crypto-gas-topup-bsc"]').setValue('')
    await wrapper.get('.crypto-view__save-bar button').trigger('click')
    await flushPromises()

    expect(mocks.put).not.toHaveBeenCalled()
    expect(wrapper.find('#crypto-security-code').exists()).toBe(true)
    expect(wrapper.text()).toContain('admin.crypto.gasTopup')

    await verify(wrapper, '123456')
    expect(mocks.put).toHaveBeenCalledOnce()
    expect(mocks.put).toHaveBeenCalledWith(
      '/admin/crypto/config',
      { gas_topup: { bsc: 0, ethereum: 0.008 } },
      expect.objectContaining({ headers: { 'X-Crypto-Grant': grantCredential } })
    )
  })

  it('requires 2FA verification to toggle auto_gas_on_deposit and change sweep_concurrency', async () => {
    const wrapper = await render()
    await openTab(wrapper, 'admin.crypto.tabConfig')

    await wrapper.get('[data-testid="crypto-auto-gas-on-deposit"]').trigger('click')
    expect(wrapper.get('[data-testid="crypto-auto-gas-on-deposit"]').attributes('aria-checked')).toBe('false')

    const concurrency = wrapper.get('[data-testid="crypto-sweep-concurrency"]')
    await concurrency.setValue(12)
    await concurrency.trigger('blur')
    expect((concurrency.element as HTMLInputElement).value).toBe('8')

    await wrapper.get('.crypto-view__save-bar button').trigger('click')
    await flushPromises()

    expect(mocks.put).not.toHaveBeenCalled()
    expect(wrapper.find('#crypto-security-code').exists()).toBe(true)
    expect(wrapper.text()).toContain('admin.crypto.autoGasOnDeposit')
    expect(wrapper.text()).toContain('admin.crypto.sweepConcurrency')

    await verify(wrapper, '234567')
    expect(mocks.put).toHaveBeenCalledOnce()
    expect(mocks.put).toHaveBeenCalledWith(
      '/admin/crypto/config',
      { auto_gas_on_deposit: false, sweep_concurrency: 8 },
      expect.objectContaining({ headers: { 'X-Crypto-Grant': grantCredential } })
    )
  })

  it('renders live activeSweep.progress during async sweep polling and clears when finished', async () => {
    vi.useFakeTimers()
    const runId = 'sweep-live-1'
    const round1 = {
      id: runId,
      dry_run: false,
      chains: ['bsc'],
      started_at: '2026-11-30T03:00:00Z',
      finished: false,
      progress: {
        round: 1,
        max_rounds: 60,
        planned: 6,
        swept: 2,
        failed: 1,
        pending: 3,
        gas_topups: 4,
        advanced: 2,
        updated_at: '2026-11-30T03:00:05Z'
      }
    }
    const round2 = {
      ...round1,
      progress: {
        ...round1.progress,
        round: 2,
        swept: 5,
        pending: 0,
        gas_topups: 5,
        advanced: 3,
        updated_at: '2026-11-30T03:00:13Z'
      }
    }
    const done = {
      id: runId,
      dry_run: false,
      chains: ['bsc'],
      started_at: '2026-11-30T03:00:00Z',
      finished: true,
      progress: { ...round2.progress, round: 3, swept: 6, failed: 0, pending: 0 },
      summary: { dry_run: false, planned: 6, swept: 6, failed: 0, pending: 0, gas_topups: 5, entries: [] }
    }

    const normalGet = mocks.get.getMockImplementation()!
    let pollStep = 0
    mocks.get.mockImplementation(async (path: string, ...args: unknown[]) => {
      if (path === `/admin/crypto/sweep/runs/${runId}`) {
        pollStep += 1
        return { data: { data: pollStep === 1 ? round2 : done }, status: 200 }
      }
      return normalGet(path, ...args)
    })
    mocks.post.mockImplementation(async (path: string) => {
      if (path.endsWith('/security/verify')) return grantResponse()
      if (path.endsWith('/operation-intent')) return { data: { accepted: true }, status: 200 }
      if (path.endsWith('/sweep/run')) return { data: { data: round1 }, status: 202 }
      return { data: { data: {} }, status: 200 }
    })

    const wrapper = await render()
    await openTab(wrapper, 'admin.crypto.tabSweep')
    await wrapper.get('[data-testid="crypto-sweep-run"]').trigger('click')
    await verify(wrapper, '345678')

    const progress = wrapper.get('[data-testid="crypto-sweep-progress"]')
    expect(progress.text()).toContain('admin.crypto.sweepProgressRound{"round":1,"max":60}')
    expect(progress.text()).toContain('admin.crypto.planned: 6')
    expect(progress.text()).toContain('admin.crypto.swept: 2')
    expect(progress.text()).toContain('admin.crypto.pending: 3')
    expect(progress.text()).toContain('admin.crypto.sweepProgressGasTopups{"count":4}')
    expect(progress.text()).toContain('admin.crypto.failed: 1')

    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()
    expect(wrapper.get('[data-testid="crypto-sweep-progress"]').text()).toContain('admin.crypto.sweepProgressRound{"round":2,"max":60}')
    expect(wrapper.get('[data-testid="crypto-sweep-progress"]').text()).toContain('admin.crypto.swept: 5')

    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()
    expect(wrapper.find('[data-testid="crypto-sweep-running"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="crypto-sweep-progress"]').exists()).toBe(false)
  })
})
