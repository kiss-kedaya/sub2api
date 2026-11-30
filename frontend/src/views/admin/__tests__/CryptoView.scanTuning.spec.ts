import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { clearCryptoGrant } from '@/composables/cryptoGrant'
import { enableAutoUnmount, flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import CryptoView from '../CryptoView.vue'

const mocks = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn(), put: vi.fn(), showSuccess: vi.fn(), showError: vi.fn(), showInfo: vi.fn() }))
vi.mock('@/api/client', () => ({ apiClient: mocks }))
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ showSuccess: mocks.showSuccess, showError: mocks.showError, showInfo: mocks.showInfo }) }))
vi.mock('@/stores', () => ({ useAppStore: () => ({ showSuccess: mocks.showSuccess, showError: mocks.showError, showInfo: mocks.showInfo }) }))
vi.mock('@/composables/useClipboard', () => ({ useClipboard: () => ({ copyToClipboard: vi.fn().mockResolvedValue(true) }) }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('@/components/layout/AppLayout.vue', () => ({ default: { template: '<div><slot /></div>' } }))
vi.mock('@/components/crypto/CryptoWalletSecurityPanel.vue', () => ({ default: { name: 'CryptoWalletSecurityPanel', emits: ['change', 'recovered'], template: '<div />' } }))
enableAutoUnmount(afterEach)

const grantCredential = 'test-payment-grant-credential-32-bytes-minimum'
const grantResponse = () => ({ data: { data: { credential: grantCredential, expires_at: new Date(Date.now() + 300000).toISOString(), expires_in: 300 } } })

let serverConfig: Record<string, unknown>

beforeEach(() => {
  vi.resetAllMocks()
  clearCryptoGrant()
  localStorage.setItem('auth_token', 'test-administrator-jwt-session')
  // Intentionally omit the 15 new tuning keys to test legacy-server compatibility.
  serverConfig = {
    enabled: true,
    chains: ['bsc', 'ethereum'],
    rpc: { bsc: 'https://one.example' },
    sweep_global_threshold: 100,
    sweep_min_per_address: { bsc: 3, ethereum: 3 },
    gas_topup: { bsc: 0.002, ethereum: 0.008 },
    hot_wallet_evm: '0x1234567890123456789012345678901234567890',
    hot_wallet_solana: '',
    hot_index: 0,
    sweep_auto: false,
    confirmations: { bsc: 3, ethereum: 64 },
    scan_range: { bsc: 2000, ethereum: 2000 },
    scan_concurrency: {},
    credit_min_amount: 1,
    credit_max_amount: 10000,
    credit_multiplier: 6.7
  }
  mocks.get.mockImplementation(async (path: string) => {
    if (path === '/user/bark') return { data: { data: { configured: true, enabled: true } } }
    if (path.endsWith('/security/status')) return { data: { enabled: true, feature_enabled: true, can_setup: true } }
    if (path.endsWith('/config')) {
      return { data: { data: JSON.parse(JSON.stringify({ ...serverConfig, rpc: {}, rpc_configured: ['bsc'] })) }, status: 200 }
    }
    if (path.endsWith('/wallet/status')) return { data: { data: { ok: true, configured: false, ready: false, enabled: false } }, status: 200 }
    if (path.endsWith('/addresses')) return { data: { data: { items: [], total: 0, summary: { address_count: 0, deposit_count: 0, credited_total: 0, swept_total: 0 } } }, status: 200 }
    if (path.endsWith('/deposits')) return { data: { data: { items: [], summary: { total: 0, credited: 0, pending: 0, ignored: 0, amount: 0 } } }, status: 200 }
    return { data: { data: [] }, status: 200 }
  })
  mocks.put.mockImplementation(async (_path: string, patch: Record<string, unknown>) => {
    Object.assign(serverConfig, patch)
    return { data: {}, status: 200 }
  })
  mocks.post.mockImplementation(async (path: string) => {
    if (path.endsWith('/security/verify')) return grantResponse()
    return { data: { data: {} }, status: 200 }
  })
})

afterEach(() => {
  clearCryptoGrant()
  vi.restoreAllMocks()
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

function saveButton(wrapper: VueWrapper) {
  const btn = wrapper.findAll('button').find(item => item.text() === 'common.save')
  if (!btn) throw new Error('Missing save button')
  return btn
}

describe('CryptoView advanced scan & RPC tuning section', () => {
  it('renders collapsible tuning section with defaults and causes zero spurious diff on unrelated low-risk save', async () => {
    const wrapper = await openConfigTab()
    expect(wrapper.find('[data-testid="crypto-scan-tuning-section"]').exists()).toBe(true)

    // Edit only credit_min_amount (low-risk) without touching tuning fields.
    const creditMin = wrapper.get('[data-testid="crypto-credit-min"]')
    await creditMin.setValue('2')
    await saveButton(wrapper).trigger('click')
    await flushPromises()

    // No 2FA prompt and patch contains ONLY credit_min_amount (no spurious tuning fields).
    expect(wrapper.find('#crypto-security-code').exists()).toBe(false)
    expect(mocks.put).toHaveBeenCalledTimes(1)
    expect(mocks.put.mock.calls[0][1]).toEqual({ credit_min_amount: 2 })
  })

  it('requires fresh 2FA when saving modified scan tuning fields and sends minimal diff patch', async () => {
    const wrapper = await openConfigTab()
    await wrapper.get('[data-testid="crypto-scan-tuning-toggle"]').trigger('click')
    await flushPromises()

    await wrapper.get('[data-testid="crypto-scan-interval-seconds"]').setValue('12')
    await wrapper.get('[data-testid="crypto-recent-replay-batch-blocks"]').setValue('1000')
    await wrapper.get('[data-testid="crypto-credited-recheck-interval-seconds"]').setValue('120')
    await wrapper.get('[data-testid="crypto-scan-interval-ethereum"]').setValue('30')
    await wrapper.get('[data-testid="crypto-observe-head-enabled"]').trigger('click')
    await flushPromises()

    await saveButton(wrapper).trigger('click')
    await flushPromises()

    // Modifying tuning fields must require 2FA before PUT fires.
    expect(mocks.put).toHaveBeenCalledTimes(0)
    expect(wrapper.find('#crypto-security-code').exists()).toBe(true)

    await wrapper.get('#crypto-security-code').setValue('123456')
    await wrapper.get('#crypto-security-form').trigger('submit')
    await flushPromises()

    expect(mocks.put).toHaveBeenCalledTimes(1)
    expect(mocks.put.mock.calls[0][1]).toEqual({
      scan_interval_seconds: 12,
      scan_interval_by_chain: { ethereum: 30 },
      observe_head_enabled: false,
      recent_replay_batch_blocks: 1000,
      credited_recheck_interval_seconds: 120
    })
  })

  it('normalizes cleared/float/out-of-range tuning inputs and avoids spurious diffs on zero per-chain overrides', async () => {
    serverConfig.scan_interval_by_chain = { ethereum: 12 }
    const wrapper = await openConfigTab()
    await wrapper.get('[data-testid="crypto-scan-tuning-toggle"]').trigger('click')
    await flushPromises()

    // Entering 0 on an unset chain (bsc) and clearing scan_interval_seconds back to blank (=default 5)
    // must NOT produce spurious diffs or trigger 2FA when saving an unrelated low-risk field.
    const bscInterval = wrapper.get('[data-testid="crypto-scan-interval-bsc"]')
    await bscInterval.setValue('0')
    await bscInterval.trigger('blur')
    const globalInterval = wrapper.get('[data-testid="crypto-scan-interval-seconds"]')
    await globalInterval.setValue('')
    await globalInterval.trigger('blur')
    await wrapper.get('[data-testid="crypto-credit-min"]').setValue('3')
    await saveButton(wrapper).trigger('click')
    await flushPromises()

    expect(wrapper.find('#crypto-security-code').exists()).toBe(false)
    expect(mocks.put).toHaveBeenCalledTimes(1)
    expect(mocks.put.mock.calls[0][1]).toEqual({ credit_min_amount: 3 })

    // Entering float/over-max values and clearing ethereum's existing override (12 -> 0)
    // sends strictly normalized bounded integers and {} for scan_interval_by_chain.
    mocks.put.mockClear()
    await wrapper.get('[data-testid="crypto-scan-interval-seconds"]').setValue('12.9')
    await wrapper.get('[data-testid="crypto-node-status-cache-ttl-seconds"]').setValue('999')
    await wrapper.get('[data-testid="crypto-scan-interval-ethereum"]').setValue('0')
    await saveButton(wrapper).trigger('click')
    await flushPromises()

    expect(wrapper.find('#crypto-security-code').exists()).toBe(true)
    await wrapper.get('#crypto-security-code').setValue('123456')
    await wrapper.get('#crypto-security-form').trigger('submit')
    await flushPromises()

    expect(mocks.put).toHaveBeenCalledTimes(1)
    expect(mocks.put.mock.calls[0][1]).toEqual({
      scan_interval_seconds: 12,
      scan_interval_by_chain: {},
      node_status_cache_ttl_seconds: 300
    })
  })

  it('preserves in-flight scan_interval_by_chain edits when save resolves and bounds credited recheck interval by window', async () => {
    let resolveFirstSave!: () => void
    const firstSavePending = new Promise<void>(resolve => {
      resolveFirstSave = resolve
    })
    let putCount = 0
    mocks.put.mockImplementation(async (_path: string, patch: Record<string, unknown>) => {
      putCount++
      if (putCount === 1) {
        await firstSavePending
      }
      Object.assign(serverConfig, patch)
      return { data: {}, status: 200 }
    })

    const wrapper = await openConfigTab()
    await wrapper.get('[data-testid="crypto-scan-tuning-toggle"]').trigger('click')
    await flushPromises()

    // Dynamic max attribute enforces credited_recheck_interval_seconds < credited_recheck_window_minutes * 60.
    const creditedInterval = wrapper.get('[data-testid="crypto-credited-recheck-interval-seconds"]')
    expect(creditedInterval.attributes('max')).toBe('3599')
    await wrapper.get('[data-testid="crypto-credited-recheck-window-minutes"]').setValue('2')
    await flushPromises()
    expect(creditedInterval.attributes('max')).toBe('119')
    // Blurring credited_recheck_interval_seconds clamps against the dynamic window bound (119, not 3600).
    await creditedInterval.setValue('300')
    await creditedInterval.trigger('blur')
    await flushPromises()
    expect((creditedInterval.element as HTMLInputElement).value).toBe('119')
    // Shrinking window below the current interval does NOT silently rewrite interval,
    // shows inline validation error, and blocks save BEFORE opening 2FA or calling PUT.
    await wrapper.get('[data-testid="crypto-credited-recheck-window-minutes"]').setValue('1')
    await flushPromises()
    expect((creditedInterval.element as HTMLInputElement).value).toBe('119')
    expect(wrapper.text()).toContain('admin.crypto.scanTuning.creditedRecheckIntervalWindowError')
    await saveButton(wrapper).trigger('click')
    await flushPromises()
    expect(mocks.showError).toHaveBeenCalledWith('admin.crypto.scanTuning.creditedRecheckIntervalWindowError')
    expect(wrapper.find('#crypto-security-code').exists()).toBe(false)
    expect(mocks.put).toHaveBeenCalledTimes(0)
    // Restoring defaults and saving a valid shortened window (1m) with adjusted interval (59s) succeeds.
    await creditedInterval.setValue('59')
    await flushPromises()
    expect(wrapper.text()).not.toContain('admin.crypto.scanTuning.creditedRecheckIntervalWindowError')
    // Restore valid defaults for the in-flight save test below.
    await wrapper.get('[data-testid="crypto-credited-recheck-window-minutes"]').setValue('60')
    await creditedInterval.setValue('60')
    await flushPromises()

    // Start saving BOTH scan_interval_seconds: 30 and scan_interval_by_chain: { ethereum: 30 }.
    const globalScanInterval = wrapper.get('[data-testid="crypto-scan-interval-seconds"]')
    await globalScanInterval.setValue('30')
    await wrapper.get('[data-testid="crypto-scan-interval-ethereum"]').setValue('30')
    await saveButton(wrapper).trigger('click')
    await flushPromises()
    await wrapper.get('#crypto-security-code').setValue('123456')
    await wrapper.get('#crypto-security-form').trigger('submit')
    await flushPromises()

    expect(mocks.put).toHaveBeenCalledTimes(1)
    expect(mocks.put.mock.calls[0][1]).toEqual({
      scan_interval_seconds: 30,
      scan_interval_by_chain: { ethereum: 30 }
    })

    // While the first PUT is still in-flight, the operator edits BOTH scalar scan_interval_seconds
    // (30 -> 45) and map scan_interval_by_chain.
    await globalScanInterval.setValue('45')
    await wrapper.get('[data-testid="crypto-scan-interval-bsc"]').setValue('15')
    await wrapper.get('[data-testid="crypto-scan-interval-ethereum"]').setValue('45')

    // Complete the first PUT: snapshot updates to submitted values, while live form keeps in-flight edits.
    resolveFirstSave()
    await flushPromises()

    expect((globalScanInterval.element as HTMLInputElement).value).toBe('45')
    expect((wrapper.get('[data-testid="crypto-scan-interval-bsc"]').element as HTMLInputElement).value).toBe('15')
    expect((wrapper.get('[data-testid="crypto-scan-interval-ethereum"]').element as HTMLInputElement).value).toBe('45')

    // Saving again sends the follow-up diff against the refreshed snapshot (grant is still active).
    await saveButton(wrapper).trigger('click')
    await flushPromises()

    expect(mocks.put).toHaveBeenCalledTimes(2)
    expect(mocks.put.mock.calls[1][1]).toEqual({
      scan_interval_seconds: 45,
      scan_interval_by_chain: { bsc: 15, ethereum: 45 }
    })

    // Saving a shortened window (1m) together with an adjusted valid interval (59s) succeeds cleanly.
    await wrapper.get('[data-testid="crypto-credited-recheck-window-minutes"]').setValue('1')
    await creditedInterval.setValue('59')
    await saveButton(wrapper).trigger('click')
    await flushPromises()
    expect(mocks.put).toHaveBeenCalledTimes(3)
    expect(mocks.put.mock.calls[2][1]).toEqual({
      credited_recheck_window_minutes: 1,
      credited_recheck_interval_seconds: 59
    })
  })
})
