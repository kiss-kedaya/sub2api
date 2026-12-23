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
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ showSuccess: mocks.showSuccess, showError: mocks.showError, showInfo: mocks.showInfo }) }))
vi.mock('@/stores', () => ({ useAppStore: () => ({ showSuccess: mocks.showSuccess, showError: mocks.showError, showInfo: mocks.showInfo }) }))
vi.mock('@/composables/useClipboard', () => ({ useClipboard: () => ({ copyToClipboard: vi.fn().mockResolvedValue(true) }) }))
vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string, params?: Record<string, unknown>) => key + (params ? JSON.stringify(params) : '')
  })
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

const makeConfig = () => ({
  enabled: true,
  chains: ['bsc'],
  rpc: { bsc: 'https://one.example' },
  sweep_global_threshold: 100,
  sweep_min_per_address: { bsc: 5 },
  gas_topup: { bsc: 0.002 },
  hot_wallet_evm: '0x1234567890123456789012345678901234567890',
  hot_wallet_solana: '',
  hot_index: 0,
  sweep_auto: false,
  confirmations: { bsc: 3 },
  scan_range: { bsc: 2000 },
  scan_concurrency: {},
  credit_min_amount: 0.001,
  credit_max_amount: 10000,
  credit_multiplier: 6.7,
  credit_bonus_percent: 0,
  credit_rate_mode: 'custom' as 'custom' | 'okx_c2c',
  okx_c2c_price_url: '',
  binance_c2c_price_url: '',
  native_price_url: ''
})

let serverConfig = makeConfig()

beforeEach(() => {
  vi.resetAllMocks()
  clearCryptoGrant()
  localStorage.setItem('auth_token', 'test-administrator-jwt-session')
  serverConfig = makeConfig()
  mocks.get.mockImplementation(async (path: string, config?: { params?: Record<string, string> }) => {
    if (path === '/user/bark') return { data: { data: { configured: true, enabled: true } } }
    if (path.endsWith('/security/status')) return { data: { enabled: true, feature_enabled: true, can_setup: true } }
    if (path.endsWith('/config')) {
      return { data: { data: JSON.parse(JSON.stringify({ ...serverConfig, rpc: {}, rpc_configured: ['bsc'] })) }, status: 200 }
    }
    if (path.endsWith('/rate')) {
      const refresh = config?.params?.refresh === '1'
      const baseRate = refresh ? 6.635 : 6.617
      const bonusPercent = serverConfig.credit_bonus_percent ?? 0
      const effectiveRate = bonusPercent > 0 ? Number((baseRate * (1 + bonusPercent / 100)).toFixed(5)) : baseRate
      return {
        data: {
          data: {
            mode: config?.params?.mode ?? serverConfig.credit_rate_mode,
            configured_mode: serverConfig.credit_rate_mode,
            custom_rate: serverConfig.credit_multiplier,
            bonus_percent: bonusPercent,
            base_rate: baseRate,
            effective_rate: effectiveRate,
            okx_rate: refresh ? 6.64 : 6.622,
            binance_rate: refresh ? 6.63 : 6.612,
            okx_sample_count: 5,
            binance_sample_count: 5,
            source: 'okx_c2c',
            cached: !refresh,
            cache_ttl_seconds: 600,
            observed_at: '2026-12-02T12:00:00Z',
            expires_at: '2026-12-02T12:10:00Z',
            sample_count: 10,
            total_orders: 190,
            sample_prices: ['6.61', '6.61', '6.61', '6.62', '6.62', '6.62', '6.62', '6.62', '6.62', '6.62']
          }
        },
        status: 200
      }
    }
    if (path.endsWith('/addresses')) {
      return {
        data: { data: { items: [], total: 0, summary: { address_count: 0, deposit_count: 0, credited_total: 0, swept_total: 0 } } },
        status: 200
      }
    }
    if (path.endsWith('/wallet/status')) {
      return { data: { data: { ok: true, configured: true, ready: true, enabled: true } }, status: 200 }
    }
    if (path.endsWith('/pool')) return { data: { data: { free: { evm: 10 }, low_watermark: 2 } }, status: 200 }
    if (path.endsWith('/deposits')) {
      return { data: { data: { items: [], summary: { total: 0, credited: 0, pending: 0, ignored: 0, amount: 0 } } }, status: 200 }
    }
    return { data: { data: [] }, status: 200 }
  })
  mocks.put.mockImplementation(async (_path: string, patch: Record<string, unknown>) => {
    Object.assign(serverConfig, patch)
    return { data: { data: { saved: true, applied: true } }, status: 200 }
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

async function mountConfigTab(): Promise<VueWrapper> {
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
  const cfgTab = wrapper.findAll('[role="tab"]').find(item => item.text() === 'admin.crypto.tabConfig')
  if (!cfgTab) throw new Error('Missing config tab')
  await cfgTab.trigger('mousedown', { button: 0 })
  await flushPromises()
  return wrapper
}

async function verify(wrapper: VueWrapper, code = '123456') {
  await flushPromises()
  await wrapper.get('#crypto-security-code').setValue(code)
  await wrapper.get('#crypto-security-form').trigger('submit')
  await flushPromises()
}

describe('CryptoView credit rate configuration', () => {
  it('edits custom credit_multiplier, previews live, and requires 2FA to save', async () => {
    const wrapper = await mountConfigTab()
    expect(wrapper.get('[data-testid="crypto-credit-rate-value"]').text()).toContain('"rate":"6.7"')

    const input = wrapper.get('[data-testid="crypto-credit-multiplier"]')
    await input.setValue('7.05')
    await flushPromises()
    expect(wrapper.get('[data-testid="crypto-credit-rate-value"]').text()).toContain('"rate":"7.05"')

    await wrapper.get('.crypto-view__save-bar button').trigger('click')
    await flushPromises()
    expect(mocks.put).not.toHaveBeenCalled()
    await verify(wrapper, '123456')

    expect(mocks.put).toHaveBeenCalledOnce()
    expect(mocks.put.mock.calls[0][1]).toEqual({ credit_multiplier: 7.05 })
  })

  it('rejects non-positive custom rate before opening 2FA', async () => {
    const wrapper = await mountConfigTab()
    const input = wrapper.get('[data-testid="crypto-credit-multiplier"]')
    await input.setValue('0')
    await flushPromises()

    await wrapper.get('.crypto-view__save-bar button').trigger('click')
    await flushPromises()
    expect(mocks.showError).toHaveBeenCalledWith('admin.crypto.creditRateCustomInputInvalid')
    expect(wrapper.find('#crypto-security-code').exists()).toBe(false)
    expect(mocks.put).not.toHaveBeenCalled()
  })

  it('switches to OKX C2C mode, fetches lowest-10 preview, supports force refresh, and saves with 2FA', async () => {
    const wrapper = await mountConfigTab()
    const select = wrapper.get('[data-testid="crypto-credit-rate-mode"]')
    await select.setValue('okx_c2c')
    await flushPromises()

    expect(mocks.get).toHaveBeenCalledWith('/admin/crypto/rate', expect.objectContaining({
      params: { mode: 'okx_c2c' }
    }))
    expect(wrapper.get('[data-testid="crypto-credit-rate-value"]').text()).toContain('"rate":"6.617"')
    expect(wrapper.get('[data-testid="crypto-credit-rate-exchange-breakdown"]').text()).toContain('admin.crypto.creditRateBreakdownBinance{"count":5,"rate":"6.612"}')
    expect(wrapper.get('[data-testid="crypto-credit-rate-exchange-breakdown"]').text()).toContain('admin.crypto.creditRateBreakdownOkx{"count":5,"rate":"6.622"}')
    expect(wrapper.get('[data-testid="crypto-credit-rate-samples"]').text()).toContain('#1 · 6.61')
    expect(wrapper.get('[data-testid="crypto-credit-rate-samples"]').text()).toContain('#10 · 6.62')
    expect(wrapper.find('[data-testid="crypto-credit-rate-unsaved"]').exists()).toBe(true)

    await wrapper.get('[data-testid="crypto-credit-rate-refresh"]').trigger('click')
    await flushPromises()
    expect(mocks.get).toHaveBeenCalledWith('/admin/crypto/rate', expect.objectContaining({
      params: { mode: 'okx_c2c', refresh: '1' }
    }))
    expect(wrapper.get('[data-testid="crypto-credit-rate-value"]').text()).toContain('"rate":"6.635"')

    await wrapper.get('.crypto-view__save-bar button').trigger('click')
    await flushPromises()
    await verify(wrapper, '234567')

    expect(mocks.put).toHaveBeenCalledOnce()
    expect(mocks.put.mock.calls[0][1]).toEqual({ credit_rate_mode: 'okx_c2c' })
  })

  it('preserves stored okx_c2c_price_url when cleared and validates dirty credit_multiplier even after switching mode', async () => {
    serverConfig.credit_rate_mode = 'okx_c2c'
    const wrapper = await mountConfigTab()

    // Save a custom mirror URL first
    const urlInput = wrapper.get('[data-testid="crypto-okx-c2c-url"]')
    await urlInput.setValue('https://mirror.example.com/okx/books')
    await wrapper.get('.crypto-view__save-bar button').trigger('click')
    await flushPromises()
    await verify(wrapper, '345678')
    expect(mocks.put).toHaveBeenLastCalledWith(
      expect.any(String),
      { okx_c2c_price_url: 'https://mirror.example.com/okx/books' },
      expect.anything()
    )

    // Clearing the mirror URL input must NOT send okx_c2c_price_url:"" (preserves stored URL)
    await urlInput.setValue('   ')
    await wrapper.get('.crypto-view__save-bar button').trigger('click')
    await flushPromises()
    expect(mocks.put).toHaveBeenCalledTimes(1)

    // Saving binance_c2c_price_url requires 2FA and clearing it preserves stored URL
    const binanceInput = wrapper.get('[data-testid="crypto-binance-c2c-url"]')
    await binanceInput.setValue('https://mirror.example.com/binance/search')
    await wrapper.get('.crypto-view__save-bar button').trigger('click')
    await flushPromises()
    expect(mocks.put).toHaveBeenLastCalledWith(
      expect.any(String),
      { binance_c2c_price_url: 'https://mirror.example.com/binance/search' },
      expect.anything()
    )
    await binanceInput.setValue('   ')
    await wrapper.get('.crypto-view__save-bar button').trigger('click')
    await flushPromises()
    expect(mocks.put).toHaveBeenCalledTimes(2)

    // Corrupting custom multiplier and switching back to okx_c2c still blocks invalid multiplier patch
    const select = wrapper.get('[data-testid="crypto-credit-rate-mode"]')
    await select.setValue('custom')
    await flushPromises()
    await wrapper.get('[data-testid="crypto-credit-multiplier"]').setValue('0')
    await select.setValue('okx_c2c')
    await flushPromises()
    await wrapper.get('.crypto-view__save-bar button').trigger('click')
    await flushPromises()
    expect(mocks.showError).toHaveBeenCalledWith('admin.crypto.creditRateCustomInputInvalid')
    expect(mocks.put).toHaveBeenCalledTimes(2)
  })

  it('configures deposit bonus percent via preset and input, previews live for both modes, validates bounds, and requires 2FA', async () => {
    serverConfig.credit_rate_mode = 'okx_c2c'
    const wrapper = await mountConfigTab()

    // Base OKX quote 6.617 with 0% bonus shows no bonus badge or breakdown.
    expect(wrapper.get('[data-testid="crypto-credit-rate-value"]').text()).toContain('"rate":"6.617"')
    expect(wrapper.find('[data-testid="crypto-credit-rate-bonus-badge"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="crypto-credit-rate-bonus-breakdown"]').exists()).toBe(false)

    // Clicking +1% preset updates OKX live preview immediately (6.617 * 1.01 = 6.68317).
    await wrapper.get('[data-testid="crypto-credit-bonus-preset-1"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="crypto-credit-rate-value"]').text()).toContain('"rate":"6.68317"')
    expect(wrapper.get('[data-testid="crypto-credit-rate-bonus-badge"]').text()).toContain('"percent":"1"')
    expect(wrapper.get('[data-testid="crypto-credit-rate-bonus-breakdown"]').text()).toContain('"base":"6.617","percent":"1","effective":"6.68317"')
    expect(wrapper.find('[data-testid="crypto-credit-rate-unsaved"]').exists()).toBe(true)

    // Saving bonus change requires 2FA and sends exact diff.
    await wrapper.get('.crypto-view__save-bar button').trigger('click')
    await flushPromises()
    expect(mocks.put).not.toHaveBeenCalled()
    await verify(wrapper, '123456')
    expect(mocks.put).toHaveBeenCalledOnce()
    expect(mocks.put.mock.calls[0][1]).toEqual({ credit_bonus_percent: 1 })

    // Switching to custom mode also applies the +1% bonus to custom preview (6.7 * 1.01 = 6.767).
    await wrapper.get('[data-testid="crypto-credit-rate-mode"]').setValue('custom')
    await flushPromises()
    expect(wrapper.get('[data-testid="crypto-credit-rate-value"]').text()).toContain('"rate":"6.767"')
    expect(wrapper.get('[data-testid="crypto-credit-rate-bonus-breakdown"]').text()).toContain('"base":"6.7","percent":"1","effective":"6.767"')

    // Out-of-bounds bonus percent is blocked before opening 2FA.
    await wrapper.get('[data-testid="crypto-credit-bonus-percent"]').setValue('101')
    await flushPromises()
    await wrapper.get('.crypto-view__save-bar button').trigger('click')
    await flushPromises()
    expect(mocks.showError).toHaveBeenCalledWith('admin.crypto.creditBonusPercentInvalid')
    expect(mocks.put).toHaveBeenCalledTimes(1)
  })

  it('guards okx preview mode switch, avoids double-bonus on legacy payloads, tracks cleared bonus as unsaved, and suppresses +0% badges', async () => {
    let resolveOkx!: (v: any) => void
    const pendingOkx = new Promise((r) => { resolveOkx = r })
    const defaultGet = mocks.get.getMockImplementation()!
    mocks.get.mockImplementation(async (path: string, config?: { params?: Record<string, string> }) => {
      if (path.endsWith('/rate') && config?.params?.mode === 'okx_c2c') {
        return pendingOkx
      }
      if (path.endsWith('/rate')) {
        return {
          data: {
            data: {
              mode: 'custom',
              configured_mode: 'custom',
              custom_rate: 6.7,
              bonus_percent: 0,
              base_rate: 6.7,
              effective_rate: 6.7,
              source: 'custom',
              cache_ttl_seconds: 600
            }
          },
          status: 200
        }
      }
      return defaultGet(path, config)
    })

    serverConfig.credit_rate_mode = 'custom'
    serverConfig.credit_bonus_percent = 0
    const wrapper = await mountConfigTab()

    // Sub-display-precision bonus 0.00004 must never render a "+0%" badge or trigger redundant 2FA when saved is 0.
    await wrapper.get('[data-testid="crypto-credit-bonus-percent"]').setValue('0.00004')
    await flushPromises()
    expect(wrapper.find('[data-testid="crypto-credit-rate-bonus-badge"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="crypto-credit-rate-unsaved"]').exists()).toBe(false)
    await wrapper.get('.crypto-view__save-bar button').trigger('click')
    await flushPromises()
    expect(mocks.put).not.toHaveBeenCalled()

    // Clearing a saved 0% bonus to empty string marks the card unsaved.
    await wrapper.get('[data-testid="crypto-credit-bonus-percent"]').setValue('')
    await flushPromises()
    expect(wrapper.find('[data-testid="crypto-credit-rate-unsaved"]').exists()).toBe(true)

    // Switching from custom to okx_c2c while OKX request is in-flight must NOT display custom 6.7 as OKX rate.
    await wrapper.get('[data-testid="crypto-credit-bonus-preset-1"]').trigger('click')
    await wrapper.get('[data-testid="crypto-credit-rate-mode"]').setValue('okx_c2c')
    await flushPromises()
    expect(wrapper.find('[data-testid="crypto-credit-rate-value"]').exists()).toBe(false)

    // Legacy OKX payload omitting base_rate while already including +1% bonus must NOT double-apply bonus.
    resolveOkx({
      data: {
        data: {
          mode: 'okx_c2c',
          configured_mode: 'custom',
          custom_rate: 6.7,
          bonus_percent: 1,
          effective_rate: 6.67206,
          source: 'okx_c2c',
          cached: false,
          sample_count: 10,
          total_orders: 10,
          sample_prices: ['6.60', '6.61'],
          cache_ttl_seconds: 600
        }
      },
      status: 200
    })
    await flushPromises()
    expect(wrapper.get('[data-testid="crypto-credit-rate-value"]').text()).toContain('"rate":"6.67206"')
    expect(wrapper.get('[data-testid="crypto-credit-rate-bonus-breakdown"]').text()).toContain('"base":"6.606","percent":"1","effective":"6.67206"')
  })
})
