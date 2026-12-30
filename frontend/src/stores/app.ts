/**
 * Application State Store
 * Manages global UI state including sidebar, loading indicators, and toast notifications
 */

import { defineStore, getActivePinia } from 'pinia'
import { ref, computed } from 'vue'
import type { Toast, ToastType, PublicSettings, User } from '@/types'
import { i18n } from '@/i18n'
import type {
  VersionInfo,
  ReleaseInfo
} from '@/api/admin/system'
import { getPublicSettings as fetchPublicSettingsAPI } from '@/api/auth'
import { hasUnsafeControlOrBackslash, isForbiddenSvgUrl, sanitizeUrl } from '@/utils/url'
import { resolveSiteDisplayName } from '@/utils/siteBrand'
import {
  resolveEffectiveAffiliateEnabled,
  resolveEffectiveApiKeyPlatformOrder,
  resolveEffectiveAvailableChannelsEnabled,
  resolveEffectiveContactInfo,
  resolveEffectiveContactText,
  resolveEffectiveContactUrl,
  resolveEffectiveCustomMenuItems,
  resolveEffectiveDefaultSmartRoutingEnabled,
  resolveEffectiveDocUrl,
  resolveEffectiveFooterText,
  resolveEffectiveInvoiceEnabled,
  resolveEffectiveModelPlazaDescription,
  resolveEffectivePurchaseSubscriptionEnabled,
  resolveEffectiveSiteLogo,
  resolveEffectiveSiteName,
  resolveEffectiveSiteSubtitle,
  resolveEffectiveTenantActive,
  resolveEffectiveUsageUserRankingEnabled,
} from '@/utils/tenantProfile'

export const useAppStore = defineStore('app', () => {
  // ==================== State ====================

  const sidebarCollapsed = ref<boolean>(false)
  const mobileOpen = ref<boolean>(false)
  const sidebarScrollTop = ref<number>(0)
  const loading = ref<boolean>(false)
  const toasts = ref<Toast[]>([])

  // Public settings cache state
  const publicSettingsLoaded = ref<boolean>(false)
  const publicSettingsLoading = ref<boolean>(false)
  // True while the store is running on the server-rendered window.__APP_CONFIG__
  // and has not yet confirmed it against /api/v1/settings/public. The injected
  // snapshot is produced by whichever backend instance served the HTML, so it can
  // disagree with the other instances (this is how /deposit was guarded away by a
  // stale crypto_enabled=false). Route guards must wait for the revalidation.
  const publicSettingsFromInjection = ref<boolean>(false)
  let publicSettingsRevalidated = false
  const publicSettingsNeedsRevalidate = computed(
    () => publicSettingsFromInjection.value && !publicSettingsRevalidated
  )
  const siteName = ref<string>('AI API Gateway')
  const siteLogo = ref<string>('')
  const siteVersion = ref<string>('')
  const contactInfo = ref<string>('')
  const apiBaseUrl = ref<string>('')
  const docUrl = ref<string>('')
  const cachedPublicSettings = ref<PublicSettings | null>(null)
  let publicSettingsRequest: Promise<PublicSettings | null> | null = null
  // Bumped whenever the cache is patched or cleared locally. A settings request
  // that started before the patch must not overwrite the newer local state.
  let publicSettingsVersion = 0
  // Epoch ms before which a non-forced fetch is skipped after a failure. Without
  // it, a rate-limited response is retried by every remount of the login page.
  const PUBLIC_SETTINGS_RETRY_COOLDOWN_MS = 30_000
  let publicSettingsRetryAfter = 0
  // How long a route guard may block on the post-injection revalidation. On
  // expiry the already-adopted injected snapshot is used (degraded but not
  // hanging); the API request keeps running and applies its result when it lands.
  const INJECTED_SETTINGS_REVALIDATE_TIMEOUT_MS = 3_000

  // Version cache state
  const versionLoaded = ref<boolean>(false)
  const versionLoading = ref<boolean>(false)
  const currentVersion = ref<string>('')
  const latestVersion = ref<string>('')
  const hasUpdate = ref<boolean>(false)
  const buildType = ref<string>('source')
  const updateStrategy = ref<string>('')
  const releaseInfo = ref<ReleaseInfo | null>(null)

  // Auto-incrementing ID for toasts
  let toastIdCounter = 0

  // ==================== Computed ====================

  const hasActiveToasts = computed(() => toasts.value.length > 0)
  const backendModeEnabled = computed(() => cachedPublicSettings.value?.backend_mode_enabled ?? false)
  const publicSettings = computed(() => cachedPublicSettings.value)
  const subsiteId = computed(() => cachedPublicSettings.value?.subsite_id ?? 0)
  const isSubsite = computed(
    () => Boolean(cachedPublicSettings.value?.tenant_isolated) || subsiteId.value > 0
  )
  const subsiteDomain = computed(
    () =>
      cachedPublicSettings.value?.subsite_domain ||
      (isSubsite.value && typeof window !== 'undefined' ? window.location.hostname : '')
  )
  const oauthBrokerOrigin = computed(() => cachedPublicSettings.value?.oauth_broker_origin ?? '')
  const oauthCustomProviders = computed(
    () =>
      cachedPublicSettings.value?.oauth_providers ??
      cachedPublicSettings.value?.oauth_custom_providers ??
      []
  )
  const subsiteFooterText = computed(
    () =>
      cachedPublicSettings.value?.site_footer_text ??
      cachedPublicSettings.value?.subsite_footer_text ??
      ''
  )
  const subsiteContactUrl = computed(
    () =>
      cachedPublicSettings.value?.site_contact_url ??
      cachedPublicSettings.value?.subsite_contact_url ??
      ''
  )
  const teamsEnabled = computed(() => cachedPublicSettings.value?.teams_enabled !== false)
  const subsiteEnabled = computed(() => cachedPublicSettings.value?.subsite_enabled === true)
  const aiToolsEnabled = computed(() => cachedPublicSettings.value?.ai_tools_enabled !== false)
  const personalApiKeyEnabled = computed(() => cachedPublicSettings.value?.personal_api_key_enabled !== false)
  const apiKeyCreateVerificationEnabled = computed(() => cachedPublicSettings.value?.api_key_create_verification_enabled !== false)
  const barkNotifyEnabled = computed(() => cachedPublicSettings.value?.bark_notify_enabled !== false)
  const feishuNotifyEnabled = computed(() => cachedPublicSettings.value?.feishu_notify_enabled !== false)
  const wecomNotifyEnabled = computed(() => cachedPublicSettings.value?.wecom_notify_enabled !== false)

  // Read-only derived tenant-profile overlay. Reads the active auth store user via Pinia's
  // reactive state map so `stores/app` never mutates `cachedPublicSettings` / `window.__APP_CONFIG__`
  // and never statically pulls `@/stores/auth` into public boot or standalone appStore tests.
  const activeAuthUser = computed<User | null>(() => {
    const pinia = getActivePinia()
    const authState = pinia?.state.value?.auth as { user?: User | null } | undefined
    return authState?.user ?? null
  })
  const effectiveBrandContext = computed(() => ({
    isHostIsolated: isSubsite.value,
    hostDomain: subsiteDomain.value,
    fallbackSiteName: siteName.value,
    fallbackSiteLogo: siteLogo.value,
    fallbackContactInfo: contactInfo.value,
    fallbackDocUrl: docUrl.value,
    fallbackFooterText: subsiteFooterText.value,
    fallbackContactUrl: subsiteContactUrl.value,
    publicSettings: cachedPublicSettings.value,
    user: activeAuthUser.value,
  }))
  const effectiveSiteName = computed(() => resolveEffectiveSiteName(effectiveBrandContext.value))
  const effectiveSiteSubtitle = computed(() => resolveEffectiveSiteSubtitle(effectiveBrandContext.value))
  const effectiveSiteLogo = computed(() => resolveEffectiveSiteLogo(effectiveBrandContext.value))
  const effectiveContactUrl = computed(() => resolveEffectiveContactUrl(effectiveBrandContext.value))
  const effectiveContactText = computed(() => resolveEffectiveContactText(effectiveBrandContext.value))
  const effectiveFooterText = computed(() => resolveEffectiveFooterText(effectiveBrandContext.value))
  const effectiveDocUrl = computed(() => resolveEffectiveDocUrl(effectiveBrandContext.value))
  const effectiveCustomMenuItems = computed(() => resolveEffectiveCustomMenuItems(effectiveBrandContext.value))
  const effectiveAffiliateEnabled = computed(() => resolveEffectiveAffiliateEnabled(effectiveBrandContext.value))
  const effectiveUsageUserRankingEnabled = computed(() =>
    resolveEffectiveUsageUserRankingEnabled(effectiveBrandContext.value),
  )
  const effectiveInvoiceEnabled = computed(() => resolveEffectiveInvoiceEnabled(effectiveBrandContext.value))
  const effectivePurchaseSubscriptionEnabled = computed(() =>
    resolveEffectivePurchaseSubscriptionEnabled(effectiveBrandContext.value),
  )
  const effectiveAvailableChannelsEnabled = computed(() =>
    resolveEffectiveAvailableChannelsEnabled(effectiveBrandContext.value),
  )
  const effectiveTenantActive = computed(() => resolveEffectiveTenantActive(effectiveBrandContext.value))
  const effectiveModelPlazaDescription = computed(() =>
    resolveEffectiveModelPlazaDescription(effectiveBrandContext.value),
  )
  const effectiveContactInfo = computed(() => resolveEffectiveContactInfo(effectiveBrandContext.value))
  const effectiveApiKeyPlatformOrder = computed(() =>
    resolveEffectiveApiKeyPlatformOrder(effectiveBrandContext.value),
  )
  const effectiveDefaultSmartRoutingEnabled = computed(() =>
    resolveEffectiveDefaultSmartRoutingEnabled(effectiveBrandContext.value),
  )

  const loadingCount = ref<number>(0)

  // ==================== Actions ====================

  /**
   * Toggle sidebar collapsed state
   */
  function toggleSidebar(): void {
    sidebarCollapsed.value = !sidebarCollapsed.value
  }

  /**
   * Set sidebar collapsed state explicitly
   * @param collapsed - Whether sidebar should be collapsed
   */
  function setSidebarCollapsed(collapsed: boolean): void {
    sidebarCollapsed.value = collapsed
  }

  /**
   * Toggle mobile sidebar open state
   */
  function toggleMobileSidebar(): void {
    mobileOpen.value = !mobileOpen.value
  }

  /**
   * Set mobile sidebar open state explicitly
   * @param open - Whether mobile sidebar should be open
   */
  function setMobileOpen(open: boolean): void {
    mobileOpen.value = open
  }

  /**
   * Set global loading state
   * @param isLoading - Whether app is in loading state
   */
  function setLoading(isLoading: boolean): void {
    if (isLoading) {
      loadingCount.value++
    } else {
      loadingCount.value = Math.max(0, loadingCount.value - 1)
    }
    loading.value = loadingCount.value > 0
  }

  /**
   * Show a toast notification
   * @param type - Type of toast (success, error, info, warning)
   * @param message - Toast message content
   * @param duration - Auto-dismiss duration in ms (undefined = no auto-dismiss)
   * @returns Toast ID for manual dismissal
   */
  function showToast(type: ToastType, message: string, duration?: number): string {
    const id = `toast-${++toastIdCounter}`
    const toast: Toast = {
      id,
      type,
      message,
      duration,
      startTime: duration !== undefined ? Date.now() : undefined
    }

    toasts.value.push(toast)

    // Auto-dismiss if duration is specified
    if (duration !== undefined) {
      setTimeout(() => {
        hideToast(id)
      }, duration)
    }

    return id
  }

  /**
   * Show a success toast
   * @param message - Success message
   * @param duration - Auto-dismiss duration in ms (default: 3000)
   */
  function showSuccess(message: string, duration: number = 3000): string {
    return showToast('success', message, duration)
  }

  /**
   * Show an error toast
   * @param message - Error message
   * @param duration - Auto-dismiss duration in ms (default: 5000)
   */
  function showError(message: string, duration: number = 5000): string {
    return showToast('error', message, duration)
  }

  /**
   * Show an info toast
   * @param message - Info message
   * @param duration - Auto-dismiss duration in ms (default: 3000)
   */
  function showInfo(message: string, duration: number = 3000): string {
    return showToast('info', message, duration)
  }

  /**
   * Show a warning toast
   * @param message - Warning message
   * @param duration - Auto-dismiss duration in ms (default: 4000)
   */
  function showWarning(message: string, duration: number = 4000): string {
    return showToast('warning', message, duration)
  }

  /**
   * Hide a specific toast by ID
   * @param id - Toast ID to hide
   */
  function hideToast(id: string): void {
    const index = toasts.value.findIndex((t) => t.id === id)
    if (index !== -1) {
      toasts.value.splice(index, 1)
    }
  }

  /**
   * Clear all toasts
   */
  function clearAllToasts(): void {
    toasts.value = []
  }

  /**
   * Execute an async operation with loading state
   * Automatically manages loading indicator
   * @param operation - Async operation to execute
   * @returns Promise resolving to operation result
   */
  async function withLoading<T>(operation: () => Promise<T>): Promise<T> {
    setLoading(true)
    try {
      return await operation()
    } finally {
      setLoading(false)
    }
  }

  /**
   * Execute an async operation with loading and error handling
   * Shows error toast on failure
   * @param operation - Async operation to execute
   * @param errorMessage - Custom error message (optional)
   * @returns Promise resolving to operation result or null on error
   */
  async function withLoadingAndError<T>(
    operation: () => Promise<T>,
    errorMessage?: string
  ): Promise<T | null> {
    setLoading(true)
    try {
      return await operation()
    } catch (error) {
      const message =
        errorMessage ||
        (error as { message?: string }).message ||
        i18n.global.t('common.unknownError')
      showError(message)
      return null
    } finally {
      setLoading(false)
    }
  }

  /**
   * Reset app state to defaults
   * Useful for cleanup or testing
   */
  function reset(): void {
    sidebarCollapsed.value = false
    loading.value = false
    loadingCount.value = 0
    toasts.value = []
  }

  // ==================== Version Management ====================

  /**
   * Fetch version info (uses cache unless force=true)
   * @param force - Force refresh from API
   */
  async function fetchVersion(force = false): Promise<VersionInfo | null> {
    // Return cached data if available and not forcing refresh
    if (versionLoaded.value && !force) {
      return {
        current_version: currentVersion.value,
        latest_version: latestVersion.value,
        has_update: hasUpdate.value,
        build_type: buildType.value,
        update_strategy: updateStrategy.value,
        release_info: releaseInfo.value || undefined,
        cached: true
      }
    }

    // Prevent duplicate requests
    if (versionLoading.value) {
      return null
    }

    versionLoading.value = true
    try {
      const { checkUpdates } = await import('@/api/admin/system')
      const data = await checkUpdates(force)
      currentVersion.value = data.current_version
      latestVersion.value = data.latest_version
      hasUpdate.value = data.has_update
      buildType.value = data.build_type || 'source'
      updateStrategy.value = data.update_strategy || ''
      releaseInfo.value = data.release_info || null
      versionLoaded.value = true
      return data
    } catch (error) {
      console.error('Failed to fetch version:', error)
      return null
    } finally {
      versionLoading.value = false
    }
  }

  /**
   * Clear version cache (e.g., after update)
   */
  function clearVersionCache(): void {
    versionLoaded.value = false
    hasUpdate.value = false
  }

  // ==================== Public Settings Management ====================

  /**
   * Apply settings to store state (internal helper to avoid code duplication)
   *
   * `source` distinguishes the server-rendered boot snapshot from an
   * authoritative API response: only the latter clears
   * publicSettingsNeedsRevalidate.
   */
  function applySettings(config: PublicSettings, source: 'injection' | 'api' = 'api'): void {
    const normalizedConfig: PublicSettings = {
      ...config,
      site_logo: normalizeSiteLogo(config.site_logo),
    }
    if (typeof window !== 'undefined') {
      window.__APP_CONFIG__ = { ...normalizedConfig }
    }
    cachedPublicSettings.value = normalizedConfig
    const tenantIsolated =
      Boolean(normalizedConfig.tenant_isolated) || (normalizedConfig.subsite_id ?? 0) > 0
    siteName.value = resolveSiteDisplayName(normalizedConfig.site_name, {
      isSubsite: tenantIsolated,
      subsiteDomain:
        normalizedConfig.subsite_domain ||
        (tenantIsolated && typeof window !== 'undefined' ? window.location.hostname : '')
    })
    siteLogo.value = normalizedConfig.site_logo || ''
    siteVersion.value = normalizedConfig.version || ''
    contactInfo.value = normalizedConfig.contact_info || ''
    apiBaseUrl.value = normalizedConfig.api_base_url || ''
    docUrl.value = normalizedConfig.doc_url || ''
    publicSettingsLoaded.value = true
    if (source === 'injection') {
      publicSettingsFromInjection.value = true
      publicSettingsRevalidated = false
    } else {
      publicSettingsFromInjection.value = false
      publicSettingsRevalidated = true
    }
  }

  function normalizeSiteLogo(value: string | undefined): string {
    const trimmed = value?.trim() || ''
    if (!trimmed || hasUnsafeControlOrBackslash(trimmed) || isForbiddenSvgUrl(trimmed)) {
      return ''
    }
    if (/^data:image\//i.test(trimmed)) {
      return sanitizeUrl(trimmed, { allowDataUrl: true, forbidSvg: true }) ? '/site-logo' : ''
    }
    return sanitizeUrl(trimmed, { allowRelative: true, allowDataUrl: false, forbidSvg: true })
  }

  /**
   * Fetch public settings (uses cache unless force=true)
   * @param force - Force refresh from API
   */
  function fetchPublicSettings(force = false): Promise<PublicSettings | null> {
    // An active request always wins over cache/force semantics so every caller observes
    // the same refresh result and no older request can overwrite a newer one.
    if (publicSettingsRequest) {
      return publicSettingsNeedsRevalidate.value
        ? withInjectedRevalidateDeadline(publicSettingsRequest, cachedPublicSettings.value)
        : publicSettingsRequest
    }

    // A failed load must not be retried on the next mount: the login page remounts on
    // every redirect, and retrying a rate-limited endpoint from there turned one 429
    // into thousands of requests a second. Back off for 30s unless a caller forces it.
    if (!force && Date.now() < publicSettingsRetryAfter) {
      return Promise.resolve(cachedPublicSettings.value ?? null)
    }

    // The server rendered window.__APP_CONFIG__ into the HTML. Adopt it for the
    // first paint (no flash), then ALWAYS revalidate against the API: the snapshot
    // was produced by one backend instance and can disagree with the others. The
    // returned promise resolves with the authoritative API value when it answers
    // in time, and with the injected value otherwise.
    if (
      !publicSettingsLoaded.value &&
      !force &&
      typeof window !== 'undefined' &&
      window.__APP_CONFIG__
    ) {
      applySettings(window.__APP_CONFIG__, 'injection')
      return revalidateInjectedSettings()
    }

    // Already booted from the injected snapshot: still revalidate once, so a stale
    // injected flag (e.g. crypto_enabled=false) cannot outlive the page load. Route
    // guards await this before deciding to redirect /deposit away.
    if (publicSettingsNeedsRevalidate.value && !force) {
      return revalidateInjectedSettings()
    }

    // Return cached data if available and not forcing refresh
    if (publicSettingsLoaded.value && !force) {
      if (cachedPublicSettings.value) {
        return Promise.resolve({ ...cachedPublicSettings.value })
      }
      return Promise.resolve({
        registration_enabled: false,
        email_verify_enabled: false,
        force_email_on_third_party_signup: false,
        registration_email_suffix_whitelist: [],
        promo_code_enabled: true,
        password_reset_enabled: false,
        invitation_code_enabled: false,
        turnstile_enabled: false,
        turnstile_site_key: '',
        aliyun_captcha_enabled: false,
        aliyun_captcha_scene_id: '',
        aliyun_captcha_prefix: '',
        aliyun_captcha_region: 'cn',
        site_name: siteName.value,
        site_logo: siteLogo.value,
        site_subtitle: '',
        api_base_url: apiBaseUrl.value,
        contact_info: contactInfo.value,
        doc_url: docUrl.value,
        home_content: '',
        compact_home_enabled: false,
        hide_ccs_import_button: false,
        payment_enabled: false,
        invoice_enabled: false,
        crypto_enabled: false,
        table_default_page_size: 20,
        table_page_size_options: [10, 20, 50, 100],
        custom_menu_items: [],
        custom_endpoints: [],
        linuxdo_oauth_enabled: false,
        wechat_oauth_enabled: false,
        wechat_oauth_open_enabled: false,
        wechat_oauth_mp_enabled: false,
        wechat_oauth_mobile_enabled: false,
        oidc_oauth_enabled: false,
        oidc_oauth_provider_name: 'OIDC',
        github_oauth_enabled: false,
        google_oauth_enabled: false,
        backend_mode_enabled: false,
        passkey_enabled: false,
        version: siteVersion.value,
        balance_low_notify_enabled: false,
        account_quota_notify_enabled: false,
        balance_low_notify_threshold: 0,
        channel_monitor_enabled: true,
        available_channels_enabled: false,
        model_plaza_enabled: false,
        model_plaza_require_auth: false,
        risk_control_enabled: false,
        service_quota_enabled: false,
        affiliate_enabled: false,
        teams_enabled: true,
        subsite_enabled: false,
        subsite_self_apply_enabled: false,
        ai_tools_enabled: true,
        personal_api_key_enabled: true,
        api_key_create_verification_enabled: true,
        bark_notify_enabled: true,
        feishu_notify_enabled: true,
        wecom_notify_enabled: true,
        allow_user_view_error_requests: false,
        usage_user_ranking_enabled: false,
        theme_primary: 'blue',
        theme_neutral: 'neutral',
        theme_radius: 0.375,
        theme_font: 'system',
        theme_default_mode: 'system',
      })
    }

    publicSettingsLoading.value = true
    const requestVersion = publicSettingsVersion
    let apiRequest: Promise<PublicSettings>
    try {
      apiRequest = fetchPublicSettingsAPI()
    } catch (error) {
      console.error('Failed to fetch public settings:', error)
      publicSettingsLoading.value = false
      return Promise.resolve(null)
    }

    const request = apiRequest
      .then((data) => {
        if (requestVersion !== publicSettingsVersion) {
          // A local patch landed while this request was in flight; keep it.
          return cachedPublicSettings.value ?? data
        }
        applySettings(data)
        publicSettingsRetryAfter = 0
        return data
      })
      .catch((error) => {
        console.error('Failed to fetch public settings:', error)
        publicSettingsRetryAfter = Date.now() + PUBLIC_SETTINGS_RETRY_COOLDOWN_MS
        return null
      })
      .finally(() => {
        if (publicSettingsRequest === request) {
          publicSettingsRequest = null
          publicSettingsLoading.value = false
        }
      })

    publicSettingsRequest = request
    return request
  }

  /**
   * Revalidate the injected boot snapshot against the authoritative API.
   *
   * Resolves with the API response when it arrives within the guard deadline and
   * with the injected value otherwise. The request is never cancelled: when it
   * lands after the deadline it still applies its result (stale-while-revalidate),
   * so the store converges even if a guard already navigated on the fallback.
   */
  function revalidateInjectedSettings(): Promise<PublicSettings | null> {
    const fallback = cachedPublicSettings.value
    if (publicSettingsRequest) {
      return withInjectedRevalidateDeadline(publicSettingsRequest, fallback)
    }

    const requestVersion = publicSettingsVersion
    publicSettingsLoading.value = true
    let apiRequest: Promise<PublicSettings>
    try {
      apiRequest = fetchPublicSettingsAPI()
    } catch (error) {
      console.error('Failed to fetch public settings:', error)
      publicSettingsLoading.value = false
      return Promise.resolve(fallback)
    }

    const request = apiRequest
      .then((data) => {
        if (requestVersion !== publicSettingsVersion) {
          // A local patch landed while this request was in flight; keep it.
          return cachedPublicSettings.value ?? data
        }
        applySettings(data)
        publicSettingsRetryAfter = 0
        return data
      })
      .catch((error) => {
        console.error('Failed to fetch public settings:', error)
        publicSettingsRetryAfter = Date.now() + PUBLIC_SETTINGS_RETRY_COOLDOWN_MS
        // Keep the injected snapshot: the server-side injection TTL bounds its
        // staleness and the next navigation retries the API.
        return fallback
      })
      .finally(() => {
        if (publicSettingsRequest === request) {
          publicSettingsRequest = null
          publicSettingsLoading.value = false
        }
      })

    publicSettingsRequest = request
    return withInjectedRevalidateDeadline(request, fallback)
  }

  /**
   * Bound how long a caller (route guard) waits for the injected snapshot to be
   * confirmed. After the deadline the injected value is used — degraded, but the
   * navigation cannot hang on a slow settings endpoint.
   */
  function withInjectedRevalidateDeadline(
    request: Promise<PublicSettings | null>,
    fallback: PublicSettings | null
  ): Promise<PublicSettings | null> {
    return new Promise((resolve) => {
      let settled = false
      const timer = setTimeout(() => {
        if (settled) return
        settled = true
        resolve(fallback)
      }, INJECTED_SETTINGS_REVALIDATE_TIMEOUT_MS)
      void request.then((data) => {
        if (settled) return
        settled = true
        clearTimeout(timer)
        resolve(data)
      })
    })
  }

  /**
   * Trigger a non-blocking background revalidation when running on an injected
   * window.__APP_CONFIG__ snapshot. Deduplicates against any in-flight request
   * and respects failure backoff via fetchPublicSettings().
   */
  function revalidatePublicSettingsInBackground(): void {
    if (!publicSettingsNeedsRevalidate.value) return
    void fetchPublicSettings()
  }

  /**
   * Clear public settings cache
   */
  function clearPublicSettingsCache(): void {
    publicSettingsVersion += 1
    publicSettingsLoaded.value = false
    publicSettingsFromInjection.value = false
    publicSettingsRevalidated = false
    cachedPublicSettings.value = null
  }

  /**
   * Apply a successful settings response without refetching the public payload.
   * Only keys already present in the cached public payload are accepted, and a
   * bump of the version counter makes an older in-flight GET keep the patch
   * instead of replacing it with stale server data.
   */
  function patchPublicSettings(patch: Partial<PublicSettings>): void {
    if (!cachedPublicSettings.value) return
    const next: Record<string, unknown> = {}
    for (const [key, value] of Object.entries(patch)) {
      if (value !== undefined) next[key] = value
    }
    if (Object.keys(next).length === 0) return
    publicSettingsVersion += 1
    applySettings({ ...cachedPublicSettings.value, ...next } as PublicSettings)
  }

  /**
   * Initialize settings from injected config (window.__APP_CONFIG__)
   * This is called synchronously before Vue app mounts to prevent flash
   * @returns true if config was found and applied, false otherwise
   */
  function initFromInjectedConfig(): boolean {
    if (typeof window !== 'undefined' && window.__APP_CONFIG__) {
      // Mark the snapshot as injected so the first fetchPublicSettings() always
      // revalidates it instead of treating it as authoritative.
      applySettings(window.__APP_CONFIG__, 'injection')
      return true
    }
    return false
  }

  // ==================== Return Store API ====================

  return {
    // State
    sidebarCollapsed,
    mobileOpen,
    sidebarScrollTop,
    loading,
    toasts,

    // Public settings state
    publicSettingsLoaded,
    publicSettingsNeedsRevalidate,
    siteName,
    siteLogo,
    siteVersion,
    contactInfo,
    apiBaseUrl,
    docUrl,
    cachedPublicSettings,

    // Version state
    versionLoaded,
    versionLoading,
    currentVersion,
    latestVersion,
    hasUpdate,
    buildType,
    updateStrategy,
    releaseInfo,

    // Computed
    hasActiveToasts,
    backendModeEnabled,
    publicSettings,
    subsiteId,
    isSubsite,
    isTenantIsolated: isSubsite,
    subsiteDomain,
    oauthBrokerOrigin,
    oauthCustomProviders,
    subsiteFooterText,
    subsiteContactUrl,
    teamsEnabled,
    subsiteEnabled,
    aiToolsEnabled,
    personalApiKeyEnabled,
    apiKeyCreateVerificationEnabled,
    barkNotifyEnabled,
    feishuNotifyEnabled,
    wecomNotifyEnabled,
    effectiveSiteName,
    effectiveSiteSubtitle,
    effectiveSiteLogo,
    effectiveContactUrl,
    effectiveContactText,
    effectiveFooterText,
    effectiveDocUrl,
    effectiveCustomMenuItems,
    effectiveAffiliateEnabled,
    effectiveUsageUserRankingEnabled,
    effectiveInvoiceEnabled,
    effectivePurchaseSubscriptionEnabled,
    effectiveAvailableChannelsEnabled,
    effectiveTenantActive,
    effectiveModelPlazaDescription,
    effectiveContactInfo,
    effectiveApiKeyPlatformOrder,
    effectiveDefaultSmartRoutingEnabled,

    // Actions
    toggleSidebar,
    setSidebarCollapsed,
    toggleMobileSidebar,
    setMobileOpen,
    setLoading,
    showToast,
    showSuccess,
    showError,
    showInfo,
    showWarning,
    hideToast,
    clearAllToasts,
    withLoading,
    withLoadingAndError,
    reset,

    // Version actions
    fetchVersion,
    clearVersionCache,

    // Public settings actions
    fetchPublicSettings,
    revalidatePublicSettingsInBackground,
    patchPublicSettings,
    clearPublicSettingsCache,
    initFromInjectedConfig
  }
})
