import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { setActivePinia, createPinia } from 'pinia'
import { useAppStore } from '@/stores/app'
import { getPublicSettings } from '@/api/auth'
import type { PublicSettings } from '@/types'

function createDeferred<T>() {
  let resolve!: (value: T | PromiseLike<T>) => void
  let reject!: (reason?: unknown) => void
  const promise = new Promise<T>((resolvePromise, rejectPromise) => {
    resolve = resolvePromise
    reject = rejectPromise
  })

  return { promise, resolve, reject }
}

function createPublicSettings(overrides: Partial<PublicSettings> = {}): PublicSettings {
  return {
    registration_enabled: false,
    email_verify_enabled: false,
    force_email_on_third_party_signup: false,
    registration_email_suffix_whitelist: [],
    promo_code_enabled: true,
    password_reset_enabled: false,
    invitation_code_enabled: false,
    turnstile_enabled: false,
    turnstile_site_key: '',
    site_name: 'Test Site',
    site_logo: '',
    site_subtitle: '',
    api_base_url: '',
    contact_info: '',
    doc_url: '',
    home_content: '',
    compact_home_enabled: false,
    hide_ccs_import_button: false,
    payment_enabled: false,
    risk_control_enabled: false,
    table_default_page_size: 20,
    table_page_size_options: [10, 20, 50, 100],
    custom_menu_items: [],
    custom_endpoints: [],
    linuxdo_oauth_enabled: false,
    wechat_oauth_enabled: false,
    oidc_oauth_enabled: false,
    oidc_oauth_provider_name: 'OIDC',
    github_oauth_enabled: false,
    google_oauth_enabled: false,
    backend_mode_enabled: false,
    version: '1.0.0',
    balance_low_notify_enabled: false,
    account_quota_notify_enabled: false,
    balance_low_notify_threshold: 0,
    channel_monitor_enabled: true,
    channel_monitor_default_interval_seconds: 60,
    available_channels_enabled: false,
    model_plaza_enabled: false,
    model_plaza_require_auth: false,
    plugin_management_enabled: false,
    service_quota_enabled: false,
    affiliate_enabled: false,
    ...overrides,
  }
}

// Mock API 模块
vi.mock('@/api/admin/system', () => ({
  checkUpdates: vi.fn(),
}))

vi.mock('@/api/auth', () => ({
  getPublicSettings: vi.fn(),
}))

describe('useAppStore', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.useFakeTimers()
    localStorage.clear()
    vi.mocked(getPublicSettings).mockReset()
    // 清除 window.__APP_CONFIG__
    delete (window as any).__APP_CONFIG__
  })

  afterEach(() => {
    vi.useRealTimers()
    localStorage.clear()
  })

  // --- Toast 消息管理 ---

  describe('Toast 消息管理', () => {
    it('showSuccess 创建 success 类型 toast', () => {
      const store = useAppStore()
      const id = store.showSuccess('操作成功')

      expect(id).toMatch(/^toast-/)
      expect(store.toasts).toHaveLength(1)
      expect(store.toasts[0].type).toBe('success')
      expect(store.toasts[0].message).toBe('操作成功')
    })

    it('showError 创建 error 类型 toast', () => {
      const store = useAppStore()
      store.showError('出错了')

      expect(store.toasts).toHaveLength(1)
      expect(store.toasts[0].type).toBe('error')
      expect(store.toasts[0].message).toBe('出错了')
    })

    it('showWarning 创建 warning 类型 toast', () => {
      const store = useAppStore()
      store.showWarning('警告信息')

      expect(store.toasts).toHaveLength(1)
      expect(store.toasts[0].type).toBe('warning')
    })

    it('showInfo 创建 info 类型 toast', () => {
      const store = useAppStore()
      store.showInfo('提示信息')

      expect(store.toasts).toHaveLength(1)
      expect(store.toasts[0].type).toBe('info')
    })

    it('toast 在指定 duration 后自动消失', () => {
      const store = useAppStore()
      store.showSuccess('临时消息', 3000)

      expect(store.toasts).toHaveLength(1)

      vi.advanceTimersByTime(3000)

      expect(store.toasts).toHaveLength(0)
    })

    it('hideToast 移除指定 toast', () => {
      const store = useAppStore()
      const id = store.showSuccess('消息1')
      store.showError('消息2')

      expect(store.toasts).toHaveLength(2)

      store.hideToast(id)

      expect(store.toasts).toHaveLength(1)
      expect(store.toasts[0].type).toBe('error')
    })

    it('clearAllToasts 清除所有 toast', () => {
      const store = useAppStore()
      store.showSuccess('消息1')
      store.showError('消息2')
      store.showWarning('消息3')

      expect(store.toasts).toHaveLength(3)

      store.clearAllToasts()

      expect(store.toasts).toHaveLength(0)
    })

    it('hasActiveToasts 正确反映 toast 状态', () => {
      const store = useAppStore()
      expect(store.hasActiveToasts).toBe(false)

      store.showSuccess('消息')
      expect(store.hasActiveToasts).toBe(true)

      store.clearAllToasts()
      expect(store.hasActiveToasts).toBe(false)
    })

    it('多个 toast 的 ID 唯一', () => {
      const store = useAppStore()
      const id1 = store.showSuccess('消息1')
      const id2 = store.showSuccess('消息2')
      const id3 = store.showSuccess('消息3')

      expect(id1).not.toBe(id2)
      expect(id2).not.toBe(id3)
    })
  })

  // --- 侧边栏 ---

  describe('侧边栏管理', () => {
    it('toggleSidebar 切换折叠状态', () => {
      const store = useAppStore()
      expect(store.sidebarCollapsed).toBe(false)

      store.toggleSidebar()
      expect(store.sidebarCollapsed).toBe(true)

      store.toggleSidebar()
      expect(store.sidebarCollapsed).toBe(false)
    })

    it('setSidebarCollapsed 直接设置状态', () => {
      const store = useAppStore()

      store.setSidebarCollapsed(true)
      expect(store.sidebarCollapsed).toBe(true)

      store.setSidebarCollapsed(false)
      expect(store.sidebarCollapsed).toBe(false)
    })

    it('sidebarScrollTop 默认为 0 且可读写', () => {
      const store = useAppStore()
      expect(store.sidebarScrollTop).toBe(0)

      store.sidebarScrollTop = 256
      expect(store.sidebarScrollTop).toBe(256)

      store.sidebarScrollTop = 0
      expect(store.sidebarScrollTop).toBe(0)
    })

    it('toggleMobileSidebar 切换移动端状态', () => {
      const store = useAppStore()
      expect(store.mobileOpen).toBe(false)

      store.toggleMobileSidebar()
      expect(store.mobileOpen).toBe(true)

      store.toggleMobileSidebar()
      expect(store.mobileOpen).toBe(false)
    })
  })

  // --- Loading 状态 ---

  describe('Loading 状态管理', () => {
    it('setLoading 管理引用计数', () => {
      const store = useAppStore()
      expect(store.loading).toBe(false)

      store.setLoading(true)
      expect(store.loading).toBe(true)

      store.setLoading(true) // 两次 true
      expect(store.loading).toBe(true)

      store.setLoading(false) // 第一次 false，计数还是 1
      expect(store.loading).toBe(true)

      store.setLoading(false) // 第二次 false，计数为 0
      expect(store.loading).toBe(false)
    })

    it('setLoading(false) 不会使计数为负', () => {
      const store = useAppStore()

      store.setLoading(false)
      store.setLoading(false)
      expect(store.loading).toBe(false)

      store.setLoading(true)
      expect(store.loading).toBe(true)

      store.setLoading(false)
      expect(store.loading).toBe(false)
    })

    it('withLoading 自动管理 loading 状态', async () => {
      const store = useAppStore()

      const result = await store.withLoading(async () => {
        expect(store.loading).toBe(true)
        return 'done'
      })

      expect(result).toBe('done')
      expect(store.loading).toBe(false)
    })

    it('withLoading 错误时也恢复 loading 状态', async () => {
      const store = useAppStore()

      await expect(
        store.withLoading(async () => {
          throw new Error('操作失败')
        })
      ).rejects.toThrow('操作失败')

      expect(store.loading).toBe(false)
    })

    it('withLoadingAndError 错误时显示 toast 并返回 null', async () => {
      const store = useAppStore()

      const result = await store.withLoadingAndError(async () => {
        throw new Error('网络错误')
      })

      expect(result).toBeNull()
      expect(store.loading).toBe(false)
      expect(store.toasts).toHaveLength(1)
      expect(store.toasts[0].type).toBe('error')
    })
  })

  // --- reset ---

  describe('reset', () => {
    it('重置所有 UI 状态', () => {
      const store = useAppStore()

      store.setSidebarCollapsed(true)
      store.setLoading(true)
      store.showSuccess('消息')

      store.reset()

      expect(store.sidebarCollapsed).toBe(false)
      expect(store.loading).toBe(false)
      expect(store.toasts).toHaveLength(0)
    })
  })

  // --- 公开设置 ---

  describe('公开设置加载', () => {
    it('并发调用复用并等待同一个请求，包括 force 调用', async () => {
      const deferred = createDeferred<PublicSettings>()
      vi.mocked(getPublicSettings).mockReturnValue(deferred.promise)
      const settings = createPublicSettings({ payment_enabled: true })
      const store = useAppStore()

      const first = store.fetchPublicSettings()
      const second = store.fetchPublicSettings()
      const forced = store.fetchPublicSettings(true)

      expect(getPublicSettings).toHaveBeenCalledTimes(1)

      const settled = vi.fn()
      void first.then(settled)
      void second.then(settled)
      void forced.then(settled)
      await Promise.resolve()
      expect(settled).not.toHaveBeenCalled()

      deferred.resolve(settings)
      await expect(Promise.all([first, second, forced])).resolves.toEqual([
        settings,
        settings,
        settings,
      ])
      expect(store.publicSettingsLoaded).toBe(true)
      expect(store.cachedPublicSettings?.payment_enabled).toBe(true)
    })

    it('force 在无活动请求时绕过缓存，刷新期间的普通调用等待刷新结果', async () => {
      const initial = createPublicSettings({ site_name: 'Initial Site' })
      vi.mocked(getPublicSettings).mockResolvedValueOnce(initial)
      const store = useAppStore()
      await store.fetchPublicSettings()

      const deferred = createDeferred<PublicSettings>()
      const updated = createPublicSettings({ site_name: 'Updated Site' })
      vi.mocked(getPublicSettings).mockReturnValueOnce(deferred.promise)

      const refresh = store.fetchPublicSettings(true)
      const duringRefresh = store.fetchPublicSettings()

      expect(getPublicSettings).toHaveBeenCalledTimes(2)

      deferred.resolve(updated)
      await expect(Promise.all([refresh, duringRefresh])).resolves.toEqual([updated, updated])
      expect(store.siteName).toBe('Updated Site')

      await expect(store.fetchPublicSettings()).resolves.toEqual(updated)
      expect(getPublicSettings).toHaveBeenCalledTimes(2)
    })

    it('并发请求失败时所有调用得到 null，且不会标记设置已加载', async () => {
      const deferred = createDeferred<PublicSettings>()
      vi.mocked(getPublicSettings).mockReturnValue(deferred.promise)
      const consoleError = vi.spyOn(console, 'error').mockImplementation(() => undefined)
      const store = useAppStore()

      const first = store.fetchPublicSettings()
      const second = store.fetchPublicSettings()
      deferred.reject(new Error('network unavailable'))

      await expect(Promise.all([first, second])).resolves.toEqual([null, null])
      expect(getPublicSettings).toHaveBeenCalledTimes(1)
      expect(store.publicSettingsLoaded).toBe(false)
      expect(store.cachedPublicSettings).toBeNull()
      consoleError.mockRestore()
    })

    it('从 window.__APP_CONFIG__ 初始化', () => {
      const windowAny = window as any
      windowAny.__APP_CONFIG__ = {
        site_name: 'TestSite',
        site_logo: '/logo.png',
        version: '1.0.0',
        contact_info: 'test@test.com',
        api_base_url: 'https://api.test.com',
        doc_url: 'https://docs.test.com',
      }

      const store = useAppStore()
      const result = store.initFromInjectedConfig()

      expect(result).toBe(true)
      expect(store.siteName).toBe('TestSite')
      expect(store.siteLogo).toBe('/logo.png')
      expect(store.siteVersion).toBe('1.0.0')
      expect(store.publicSettingsLoaded).toBe(true)
    })

    it('过滤不安全或 SVG 格式的 site_logo 并仅保留安全的相对/HTTPS/光栅 data URL', async () => {
      vi.mocked(getPublicSettings).mockResolvedValueOnce(
        createPublicSettings({ site_logo: 'javascript:alert(1)' }),
      )
      const store = useAppStore()
      await store.fetchPublicSettings(true)
      expect(store.siteLogo).toBe('')

      for (const bad of [
        'javascript:alert(1)',
        'data:text/html,<script>alert(1)</script>',
        'data:image/svg+xml;base64,PHN2Zz4=',
        '//evil.example/logo.png',
        'https://cdn.example.test/logo.svg;v=1',
        'https://cdn.example.test/logo.%252573vg',
      ]) {
        store.patchPublicSettings({ site_logo: bad })
        expect(store.siteLogo, bad).toBe('')
      }

      store.patchPublicSettings({ site_logo: 'https://cdn.example.test/logo.png' })
      expect(store.siteLogo).toBe('https://cdn.example.test/logo.png')

      store.patchPublicSettings({ site_logo: 'data:image/png;base64,iVBORw0KGgo=' })
      expect(store.siteLogo).toBe('/site-logo')
    })

    it('无注入配置时返回 false', () => {
      const store = useAppStore()
      const result = store.initFromInjectedConfig()

      expect(result).toBe(false)
      expect(store.publicSettingsLoaded).toBe(false)
    })

    it('clearPublicSettingsCache 清除缓存', () => {
      const windowAny = window as any
      windowAny.__APP_CONFIG__ = { site_name: 'Test' }
      const store = useAppStore()
      store.initFromInjectedConfig()

      expect(store.publicSettingsLoaded).toBe(true)

      store.clearPublicSettingsCache()

      expect(store.publicSettingsLoaded).toBe(false)
      expect(store.cachedPublicSettings).toBeNull()
    })

    it('patchPublicSettings 只合并传入的公开字段且不回源', async () => {
      vi.mocked(getPublicSettings).mockResolvedValueOnce(createPublicSettings({ site_name: 'Loaded' }))
      const store = useAppStore()
      await store.fetchPublicSettings(true)
      vi.mocked(getPublicSettings).mockClear()

      store.patchPublicSettings({
        site_name: 'Patched',
        site_subtitle: 'Sub',
        site_logo: undefined,
      } as Partial<PublicSettings>)

      expect(store.siteName).toBe('Patched')
      expect(store.cachedPublicSettings?.site_subtitle).toBe('Sub')
      // undefined 视为"不修改"：保留缓存里的旧值
      expect(store.cachedPublicSettings?.site_logo).toBe('')
      expect(getPublicSettings).not.toHaveBeenCalled()
    })

    it('早于本地补丁返回的 GET 不会覆盖补丁', async () => {
      vi.mocked(getPublicSettings).mockResolvedValueOnce(createPublicSettings({ site_name: 'Loaded' }))
      const store = useAppStore()
      await store.fetchPublicSettings(true)

      const deferred = createDeferred<PublicSettings>()
      vi.mocked(getPublicSettings).mockReturnValueOnce(deferred.promise as never)
      const pending = store.fetchPublicSettings(true)

      store.patchPublicSettings({ site_name: 'Patched' })
      expect(store.siteName).toBe('Patched')

      deferred.resolve(createPublicSettings({ site_name: 'Stale' }))
      await pending

      expect(store.siteName).toBe('Patched')
      expect(store.cachedPublicSettings?.site_name).toBe('Patched')
    })

    it('没有 window 时 initFromInjectedConfig 直接返回 false（SSR）', async () => {
      vi.stubGlobal('window', undefined)
      try {
        const store = useAppStore()
        expect(store.initFromInjectedConfig()).toBe(false)
        expect(store.publicSettingsLoaded).toBe(false)

        vi.mocked(getPublicSettings).mockResolvedValueOnce(createPublicSettings({ site_name: 'SSR' }))
        await expect(store.fetchPublicSettings()).resolves.toMatchObject({ site_name: 'SSR' })
      } finally {
        vi.unstubAllGlobals()
      }
    })

    it('fetchPublicSettings(force) 会同步更新运行时注入配置', async () => {
      vi.mocked(getPublicSettings).mockResolvedValue({
        registration_enabled: false,
        email_verify_enabled: false,
        registration_email_suffix_whitelist: [],
        promo_code_enabled: true,
        password_reset_enabled: false,
        invitation_code_enabled: false,
        turnstile_enabled: false,
        turnstile_site_key: '',
        site_name: 'Updated Site',
        site_logo: '',
        site_subtitle: '',
        api_base_url: '',
        contact_info: '',
        doc_url: '',
        home_content: '',
        compact_home_enabled: false,
        hide_ccs_import_button: false,
        purchase_subscription_enabled: false,
        purchase_subscription_url: '',
        table_default_page_size: 1000,
        table_page_size_options: [20, 100, 1000],
        custom_menu_items: [],
        custom_endpoints: [],
        linuxdo_oauth_enabled: false,
        backend_mode_enabled: false,
        version: '1.0.0'
      })

      const store = useAppStore()
      await store.fetchPublicSettings(true)

      expect((window as any).__APP_CONFIG__.table_default_page_size).toBe(1000)
      expect((window as any).__APP_CONFIG__.table_page_size_options).toEqual([20, 100, 1000])
      expect(localStorage.getItem('table-page-size')).toBeNull()
      expect(localStorage.getItem('table-page-size-source')).toBeNull()
    })
  })
})



  describe('公开设置失败退避', () => {
    beforeEach(() => {
      setActivePinia(createPinia())
      vi.useFakeTimers()
      vi.mocked(getPublicSettings).mockReset()
      delete (window as any).__APP_CONFIG__
    })

    afterEach(() => {
      vi.useRealTimers()
    })

    it('失败后非强制调用不再发起请求，force 仍可穿过退避', async () => {
      vi.mocked(getPublicSettings).mockRejectedValueOnce(new Error('429 Too Many Requests'))
      const recovered = createPublicSettings({ site_name: 'Recovered' })
      vi.mocked(getPublicSettings).mockResolvedValue(recovered)
      const store = useAppStore()

      await expect(store.fetchPublicSettings()).resolves.toBeNull()
      expect(getPublicSettings).toHaveBeenCalledTimes(1)

      // A remount of the login page immediately after a failure used to fire
      // another request; that is what amplified one 429 into a storm.
      await expect(store.fetchPublicSettings()).resolves.toBeNull()
      expect(getPublicSettings).toHaveBeenCalledTimes(1)

      // An explicit refresh is still allowed through.
      await expect(store.fetchPublicSettings(true)).resolves.toEqual(recovered)
      expect(getPublicSettings).toHaveBeenCalledTimes(2)
    })
  })

// 注入的 window.__APP_CONFIG__ 由某一个后端实例渲染，可能落后于另一个实例。
// 页面首次加载必须用它先渲染，但随后一定要用 /api/v1/settings/public 校准；
// 路由守卫在拦截 /deposit 前必须等到校准结果（超时才降级用注入值）。
describe('注入配置的 stale-while-revalidate', () => {
  const windowAny = window as any

  beforeEach(() => {
    setActivePinia(createPinia())
    vi.mocked(getPublicSettings).mockReset()
    delete windowAny.__APP_CONFIG__
  })

  afterEach(() => {
    vi.useRealTimers()
    delete windowAny.__APP_CONFIG__
  })

  it('注入 crypto_enabled=false 而接口返回 true 时以接口为准', async () => {
    windowAny.__APP_CONFIG__ = createPublicSettings({ crypto_enabled: false, site_name: 'Injected' })
    vi.mocked(getPublicSettings).mockResolvedValue(
      createPublicSettings({ crypto_enabled: true, site_name: 'Authoritative' })
    )

    const store = useAppStore()
    expect(store.initFromInjectedConfig()).toBe(true)
    // 注入值用于首屏，但被标记为待校准 —— 守卫不会据此拦截 /deposit。
    expect(store.cachedPublicSettings?.crypto_enabled).toBe(false)
    expect(store.publicSettingsNeedsRevalidate).toBe(true)

    const result = await store.fetchPublicSettings()

    expect(result?.crypto_enabled).toBe(true)
    expect(store.cachedPublicSettings?.crypto_enabled).toBe(true)
    expect(store.publicSettingsNeedsRevalidate).toBe(false)
    expect(getPublicSettings).toHaveBeenCalledTimes(1)
  })

  it('接口超时降级为注入值，请求落地后仍会覆盖（后台 revalidate）', async () => {
    vi.useFakeTimers()
    const deferred = createDeferred<PublicSettings>()
    windowAny.__APP_CONFIG__ = createPublicSettings({ crypto_enabled: false })
    vi.mocked(getPublicSettings).mockReturnValueOnce(deferred.promise as never)

    const store = useAppStore()
    store.initFromInjectedConfig()
    const pending = store.fetchPublicSettings()

    // 守卫还在等真实接口：未到 deadline 时不能提前判定。
    await Promise.resolve()
    expect(store.publicSettingsNeedsRevalidate).toBe(true)

    await vi.advanceTimersByTimeAsync(3_000)
    await expect(pending).resolves.toMatchObject({ crypto_enabled: false })
    expect(store.publicSettingsNeedsRevalidate).toBe(true)

    // 慢接口最终返回真值：即使守卫已经用降级值导航，状态也会被修正。
    deferred.resolve(createPublicSettings({ crypto_enabled: true }))
    await vi.advanceTimersByTimeAsync(0)
    await Promise.resolve()

    expect(store.cachedPublicSettings?.crypto_enabled).toBe(true)
    expect(store.publicSettingsNeedsRevalidate).toBe(false)
  })

  it('接口失败后保留注入值并进入退避，不反复请求', async () => {
    vi.useFakeTimers()
    windowAny.__APP_CONFIG__ = createPublicSettings({ crypto_enabled: false })
    vi.mocked(getPublicSettings).mockRejectedValue(new Error('503 Service Unavailable'))

    const store = useAppStore()
    store.initFromInjectedConfig()

    const first = await store.fetchPublicSettings()
    expect(first?.crypto_enabled).toBe(false)
    expect(getPublicSettings).toHaveBeenCalledTimes(1)

    const second = await store.fetchPublicSettings()
    expect(second?.crypto_enabled).toBe(false)
    expect(getPublicSettings).toHaveBeenCalledTimes(1)
  })

  it('分站配置缺少站点名或返回默认 Sub2API 时回退到分站域名并标记 isSubsite', async () => {
    vi.mocked(getPublicSettings).mockResolvedValueOnce(
      createPublicSettings({
        site_name: 'Sub2API',
        subsite_id: 101,
        subsite_domain: 'ai.partner.test',
      }),
    )

    const store = useAppStore()
    await store.fetchPublicSettings(true)

    expect(store.isSubsite).toBe(true)
    expect(store.siteName).toBe('ai.partner.test')
  })

  it('revalidatePublicSettingsInBackground 仅在待校准时触发静默回源并收敛状态', async () => {
    const deferred = createDeferred<PublicSettings>()
    windowAny.__APP_CONFIG__ = createPublicSettings({ payment_enabled: true, site_name: 'Injected' })
    vi.mocked(getPublicSettings).mockReturnValueOnce(deferred.promise as never)

    const store = useAppStore()
    store.initFromInjectedConfig()
    expect(store.publicSettingsNeedsRevalidate).toBe(true)

    store.revalidatePublicSettingsInBackground()
    expect(getPublicSettings).toHaveBeenCalledTimes(1)

    // Repeat call while in-flight deduplicates
    store.revalidatePublicSettingsInBackground()
    expect(getPublicSettings).toHaveBeenCalledTimes(1)

    deferred.resolve(createPublicSettings({ payment_enabled: true, site_name: 'Revalidated' }))
    await Promise.resolve()
    await Promise.resolve()

    expect(store.publicSettingsNeedsRevalidate).toBe(false)
    expect(store.siteName).toBe('Revalidated')

    // Once revalidated, background helper is a no-op
    store.revalidatePublicSettingsInBackground()
    expect(getPublicSettings).toHaveBeenCalledTimes(1)
  })
})
