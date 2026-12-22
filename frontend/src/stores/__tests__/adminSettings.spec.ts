import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'

const { getSettings, getPaymentConfig } = vi.hoisted(() => ({
  getSettings: vi.fn(),
  getPaymentConfig: vi.fn(),
}))

vi.mock('@/api/admin/settings', () => ({
  settingsAPI: { getSettings },
  default: { getSettings },
}))

vi.mock('@/api/admin/payment', () => ({
  adminPaymentAPI: { getConfig: getPaymentConfig },
  default: { getConfig: getPaymentConfig },
}))

import { useAdminSettingsStore } from '@/stores/adminSettings'

function settingsPayload(overrides: Record<string, unknown> = {}) {
  return {
    ops_monitoring_enabled: true,
    ops_realtime_monitoring_enabled: true,
    ops_query_mode_default: 'auto',
    custom_menu_items: [],
    ...overrides,
  }
}

describe('useAdminSettingsStore', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    localStorage.clear()
    getSettings.mockReset()
    getPaymentConfig.mockReset()
    getPaymentConfig.mockResolvedValue({ data: { enabled: true } })
  })

  it('fetch 并发调用只发一次请求', async () => {
    let resolveSettings!: (value: unknown) => void
    getSettings.mockImplementation(() => new Promise((resolve) => { resolveSettings = resolve }))

    const store = useAdminSettingsStore()
    const first = store.fetch()
    const second = store.fetch()

    await vi.waitFor(() => {
      expect(getSettings).toHaveBeenCalledTimes(1)
    })

    resolveSettings(settingsPayload({ ops_query_mode_default: 'native' }))
    await Promise.all([first, second])

    expect(store.opsQueryModeDefault).toBe('native')
    expect(getSettings).toHaveBeenCalledTimes(1)
  })

  it('加载完成后再 fetch 不再回源，force 才重新请求', async () => {
    getSettings.mockResolvedValue(settingsPayload())
    const store = useAdminSettingsStore()

    await store.fetch()
    await store.fetch()
    expect(getSettings).toHaveBeenCalledTimes(1)

    await store.fetch(true)
    expect(getSettings).toHaveBeenCalledTimes(2)
  })

  it('patchFromSettings 直接写入状态与本地缓存，不再发请求', async () => {
    getSettings.mockResolvedValue(settingsPayload({ ops_monitoring_enabled: false, ops_query_mode_default: 'native' }))
    const store = useAdminSettingsStore()
    await store.fetch()
    const callsAfterLoad = getSettings.mock.calls.length

    store.patchFromSettings({
      ops_monitoring_enabled: true,
      ops_query_mode_default: 'auto',
      custom_menu_items: [{ id: 1, title: 'Menu', visibility: 'user' }],
    } as never)

    expect(store.opsMonitoringEnabled).toBe(true)
    expect(store.opsQueryModeDefault).toBe('auto')
    expect(store.customMenuItems).toEqual([{ id: 1, title: 'Menu', visibility: 'user' }])
    expect(localStorage.getItem('ops_monitoring_enabled_cached')).toBe('true')
    expect(localStorage.getItem('ops_query_mode_default_cached')).toBe('auto')
    expect(getSettings.mock.calls.length).toBe(callsAfterLoad)
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('patchFromSettings 不认识的字段保持原值', async () => {
    getSettings.mockResolvedValue(settingsPayload({ ops_monitoring_enabled: true }))
    const store = useAdminSettingsStore()
    await store.fetch()

    store.patchFromSettings({ theme_primary: 'sakura' } as never)

    expect(store.opsMonitoringEnabled).toBe(true)
    expect(store.customMenuItems).toEqual([])
  })

  it('首次 fetch 失败不置 loaded=true，遵循 30s 冷却且支持 force 立即重试', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-12-22T00:00:00Z'))
    vi.spyOn(console, 'error').mockImplementation(() => {})
    getSettings
      .mockRejectedValueOnce(new Error('503'))
      .mockResolvedValueOnce(settingsPayload({ ops_query_mode_default: 'preagg' }))

    const store = useAdminSettingsStore()
    await store.fetch()
    expect(store.loaded).toBe(false)
    expect(getSettings).toHaveBeenCalledTimes(1)

    // Cooldown skips immediate non-forced retry
    await store.fetch()
    expect(getSettings).toHaveBeenCalledTimes(1)

    // Advancing past 30s allows non-forced retry to succeed
    vi.advanceTimersByTime(30_000)
    await store.fetch()
    expect(getSettings).toHaveBeenCalledTimes(2)
    expect(store.loaded).toBe(true)
    expect(store.opsQueryModeDefault).toBe('preagg')

    // Force bypasses cooldown immediately after a failure
    getSettings
      .mockRejectedValueOnce(new Error('502'))
      .mockResolvedValueOnce(settingsPayload({ ops_query_mode_default: 'raw' }))
    await store.fetch(true)
    expect(getSettings).toHaveBeenCalledTimes(3)
    await store.fetch()
    expect(getSettings).toHaveBeenCalledTimes(3)
    await store.fetch(true)
    expect(getSettings).toHaveBeenCalledTimes(4)
    expect(store.opsQueryModeDefault).toBe('raw')
  })

  it('store $dispose 时注销 ops-monitoring-disabled 监听器', () => {
    const store = useAdminSettingsStore()
    expect(store.opsMonitoringEnabled).toBe(true)

    store.$dispose()
    window.dispatchEvent(new Event('ops-monitoring-disabled'))

    expect(store.opsMonitoringEnabled).toBe(true)
  })
})
