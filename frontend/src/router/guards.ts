import type { Router } from 'vue-router'
import { getActivePinia } from 'pinia'
import { useAuthStore } from '@/stores/auth'
import { useAppStore } from '@/stores/app'
import { useNavigationLoadingState } from '@/composables/useNavigationLoading'
import { getSetupStatus } from '@/api/setup'
import { resolveCompletedSetupRedirectPath } from './setupRedirect'
import { applyDocumentTitle } from './documentTitle'
import { isRestrictedInSimpleMode } from './simpleMode'
import { isChunkLoadError, recoverFromChunkLoadError } from '@/utils/chunkLoadError'
import { sanitizeRedirectPath } from '@/utils/url'
import { areLocaleScopesLoaded, ensureLocaleScopes, resolveRouteLocaleScopes } from '@/i18n/scopes'

type AdminComplianceStoreFactory = typeof import('@/stores/adminCompliance').useAdminComplianceStore

export function installNavigationGuards(router: Router, restoreAuth = true) {
let authInitialized = false
let adminComplianceStoreFactory: AdminComplianceStoreFactory | null = null

// 初始化导航加载状态和预加载
const navigationLoading = useNavigationLoadingState()
const BACKEND_MODE_ALLOWED_PATHS = ['/login', '/key-usage', '/docs', '/agent-setup', '/setup', '/payment/result', '/payment/airwallex', '/legal']
const BACKEND_MODE_CALLBACK_PATHS = [
  '/auth/callback',
  '/auth/linuxdo/callback',
  '/auth/dingtalk/callback',
  '/auth/dingtalk/email-completion',
  '/auth/oidc/callback',
  '/auth/wechat/callback',
  '/auth/wechat/payment/callback',
  '/auth/subsite-callback',
  '/auth/handoff-callback',
]
const BACKEND_MODE_PENDING_AUTH_PATHS = ['/register', '/email-verify']

function isBackendModePublicRouteAllowed(path: string, hasPendingAuthSession: boolean): boolean {
  if (BACKEND_MODE_ALLOWED_PATHS.some((allowedPath) => path === allowedPath || path.startsWith(allowedPath))) {
    return true
  }

  if (BACKEND_MODE_CALLBACK_PATHS.some((callbackPath) => path === callbackPath)) {
    return true
  }

  if (hasPendingAuthSession && BACKEND_MODE_PENDING_AUTH_PATHS.some((allowedPath) => path === allowedPath)) {
    return true
  }

  return false
}

router.beforeEach(async (to, _from, next) => {
  // 开始导航加载状态
  if (typeof window !== 'undefined') navigationLoading.startNavigation()

  const authStore = useAuthStore()
  const appStore = useAppStore()

  // Restore auth state from localStorage on first navigation (page refresh)
  if (!authInitialized && restoreAuth) {
    authStore.checkAuth()
    authInitialized = true
  }

  let fetchedPublicSettingsInGuard = false

  // Silently render 404 NotFound for main-site-only (and admin) routes on isolated
  // tenant hosts BEFORE loading any scoped locale chunks or lazy route views so
  // subsite visitors never get a redirect oracle or main-site copy.
  if (to.meta.mainSiteOnly === true || to.meta.requiresAdmin === true) {
    const buildHiddenTarget = () =>
      router.hasRoute('NotFound')
        ? {
            name: 'NotFound',
            params: { pathMatch: to.path.replace(/^\/+/, '').split('/') },
            query: to.query,
            hash: to.hash,
            replace: true,
          }
        : authStore.isAuthenticated
          ? '/dashboard'
          : '/home'

    if (authStore.isSubsiteUser) {
      next(buildHiddenTarget())
      return
    }
    if (!appStore.publicSettingsLoaded || appStore.publicSettingsNeedsRevalidate) {
      fetchedPublicSettingsInGuard = true
      try {
        await appStore.fetchPublicSettings()
      } catch (error) {
        console.warn('Failed to load public settings in route guard', error)
      }
    }
    if (appStore.isSubsite || authStore.isSubsiteUser) {
      next(buildHiddenTarget())
      return
    }
  }

  function hasFeatureGateMeta(meta: Record<string, unknown>): boolean {
    return Boolean(
      meta.requiresPayment ||
      meta.requiresInvoice ||
      meta.requiresRiskControl ||
      meta.requiresCrypto ||
      meta.requiresTeams ||
      meta.requiresSubsite ||
      meta.requiresAITools
    )
  }

  // Only allow non-blocking background revalidation when HTML-injected settings are
  // present AND every feature toggle required by the route is explicitly `true`.
  // Strictly fail-closed: mainSiteOnly, requiresAdmin, missing or false flags always block.
  function canUseInjectedFeatureFlagsWithoutBlocking(
    target: typeof to,
    tenantIsolated: boolean
  ): boolean {
    if (target.meta.mainSiteOnly === true || target.meta.requiresAdmin === true) {
      return false
    }
    if (!appStore.publicSettingsLoaded || !appStore.publicSettingsNeedsRevalidate) {
      return false
    }
    const settings = appStore.cachedPublicSettings
    if (!settings) return false

    if (target.path === '/model-plaza') {
      if (settings.model_plaza_enabled !== true) return false
      if (!authStore.isAuthenticated && settings.model_plaza_require_auth !== false) return false
      return true
    }

    if (!hasFeatureGateMeta(target.meta as Record<string, unknown>)) {
      return false
    }
    if (target.meta.requiresPayment && settings.payment_enabled !== true) return false
    if (target.meta.requiresInvoice) {
      if (tenantIsolated) return false
      if (appStore.effectiveInvoiceEnabled !== undefined) {
        if (appStore.effectiveInvoiceEnabled !== true) return false
      } else if (settings.invoice_enabled !== true) {
        return false
      }
    }
    if (target.meta.requiresRiskControl && settings.risk_control_enabled !== true) return false
    if (target.meta.requiresCrypto && settings.crypto_enabled !== true) return false
    if (target.meta.requiresTeams && settings.teams_enabled !== true) return false
    if (target.meta.requiresSubsite && settings.subsite_enabled !== true) return false
    if (target.meta.requiresAITools && settings.ai_tools_enabled !== true) return false
    return true
  }

  function triggerBackgroundPublicSettingsRevalidate(): void {
    if (typeof appStore.revalidatePublicSettingsInBackground === 'function') {
      appStore.revalidatePublicSettingsInBackground()
      return
    }
    void Promise.resolve(appStore.fetchPublicSettings()).catch((error) => {
      console.warn('Background public settings revalidation failed in route guard', error)
    })
  }

  // Load route/role-scoped locale chunks on demand in parallel with public settings /
  // admin compliance checks when applicable so first paint does not pay serial RTTs.
  const requiresAuth = to.meta.requiresAuth !== false // Default to true
  const requiresAdmin = to.meta.requiresAdmin === true
  const isTenantIsolated = appStore.isSubsite || authStore.isSubsiteUser
  const localeScopes =
    to.name === 'NotFound'
      ? []
      : resolveRouteLocaleScopes(to.path, authStore.isAuthenticated, authStore.isAdmin, isTenantIsolated)

  const needsLocaleScopes = localeScopes.length > 0 && !areLocaleScopesLoaded(localeScopes)
  const routeNeedsPublicSettingsCheck =
    (!requiresAuth && to.path === '/model-plaza') ||
    (requiresAuth &&
      authStore.isAuthenticated &&
      (!requiresAdmin || authStore.isAdmin) &&
      !(requiresAdmin && authStore.isAdminObserver && to.path !== '/admin/usage') &&
      hasFeatureGateMeta(to.meta as Record<string, unknown>))
  const publicSettingsOutdated = !appStore.publicSettingsLoaded || appStore.publicSettingsNeedsRevalidate

  let shouldBlockOnPublicSettings = false
  if (routeNeedsPublicSettingsCheck && publicSettingsOutdated && !fetchedPublicSettingsInGuard) {
    if (canUseInjectedFeatureFlagsWithoutBlocking(to, isTenantIsolated)) {
      triggerBackgroundPublicSettingsRevalidate()
    } else {
      shouldBlockOnPublicSettings = true
    }
  }

  const cachedComplianceState = getActivePinia()?.state.value?.adminCompliance as
    | { initialized?: boolean }
    | undefined
  const shouldFetchAdminCompliance =
    requiresAuth &&
    authStore.isAuthenticated &&
    requiresAdmin &&
    authStore.isAdmin &&
    !authStore.isAdminObserver &&
    !cachedComplianceState?.initialized

  let localeChunkRecovered = false
  const parallelTasks: Promise<void>[] = []

  if (needsLocaleScopes) {
    parallelTasks.push(
      ensureLocaleScopes(localeScopes).catch((error) => {
        if (isChunkLoadError(error) && recoverFromChunkLoadError(to.fullPath)) {
          localeChunkRecovered = true
          return
        }
        console.warn('Failed to load scoped locale messages in route guard', error)
      })
    )
  }

  if (shouldBlockOnPublicSettings) {
    parallelTasks.push(
      Promise.resolve(appStore.fetchPublicSettings())
        .then(() => undefined)
        .catch((error) => {
          console.warn('Failed to load public settings in route guard', error)
        })
    )
  }

  if (shouldFetchAdminCompliance) {
    parallelTasks.push(
      (async () => {
        if (!adminComplianceStoreFactory) {
          const mod = await import('@/stores/adminCompliance')
          adminComplianceStoreFactory = mod.useAdminComplianceStore
        }
        const adminComplianceStore = adminComplianceStoreFactory()
        if (!adminComplianceStore.initialized) {
          try {
            await adminComplianceStore.fetchStatus()
          } catch (error) {
            const err = error as { status?: number; code?: string; metadata?: Record<string, string> }
            if (err.status === 423 && err.code === 'ADMIN_COMPLIANCE_ACK_REQUIRED') {
              adminComplianceStore.requireAcknowledgement(err.metadata)
            }
          }
        }
      })()
    )
  }

  if (parallelTasks.length > 0) {
    await Promise.all(parallelTasks)
    if (localeChunkRecovered) {
      next(false)
      return
    }
  }

  // Set page title
  applyDocumentTitle(to)

  if (to.path === '/setup') {
    try {
      const status = await getSetupStatus()
      if (!status.needs_setup) {
        next(resolveCompletedSetupRedirectPath(authStore.isAuthenticated, authStore.isAdmin))
        return
      }
    } catch {
      // If setup status cannot be determined, keep the setup page reachable.
    }
  }

  // If route doesn't require auth, allow access
  if (!requiresAuth) {
    // If already authenticated and trying to access login/register, redirect to appropriate dashboard
    if (authStore.isAuthenticated && (to.path === '/login' || to.path === '/register')) {
      // In backend mode, non-admin users should NOT be redirected away from login
      // (they are blocked from all protected routes, so redirecting would cause a loop)
      if (appStore.backendModeEnabled && !authStore.isAdmin) {
        next()
        return
      }
      const redirectTarget = sanitizeRedirectPath(to.query.redirect, '')
      if (
        redirectTarget &&
        !redirectTarget.startsWith('/login') &&
        !redirectTarget.startsWith('/register')
      ) {
        next(redirectTarget)
        return
      }
      // Admin users go to admin dashboard, regular users go to user dashboard
      next(authStore.isAdmin ? '/admin/dashboard' : '/dashboard')
      return
    }
    // Model Plaza:公开路由但受「启用开关 + 可选强制登录」双重控制(后端同口径 fail-closed)
    if (to.path === '/model-plaza') {
      const plazaSettings = appStore.cachedPublicSettings
      // 仅在设置成功加载且明确为 false 时拦截(瞬时加载失败视为未知,由后端 404 兜底)
      if (appStore.publicSettingsLoaded && plazaSettings?.model_plaza_enabled === false) {
        next(
          authStore.isAuthenticated
            ? authStore.isAdmin
              ? '/admin/dashboard'
              : '/dashboard'
            : '/home'
        )
        return
      }
      if (plazaSettings?.model_plaza_require_auth === true && !authStore.isAuthenticated) {
        next({ path: '/login', query: { redirect: to.fullPath } })
        return
      }
      // Backend mode:登录的非管理员也不可见(匿名由下方公共拦截处理,广场不在白名单)
      if (appStore.backendModeEnabled && authStore.isAuthenticated && !authStore.isAdmin) {
        next('/login')
        return
      }
    }
    // Backend mode: block public pages for unauthenticated users (except login, key-usage, setup, NotFound)
    if (appStore.backendModeEnabled && !authStore.isAuthenticated && to.name !== 'NotFound') {
      const isAllowed = isBackendModePublicRouteAllowed(to.path, authStore.hasPendingAuthSession)
      if (!isAllowed) {
        next('/login')
        return
      }
    }
    next()
    return
  }

  // Route requires authentication
  if (!authStore.isAuthenticated) {
    // Not authenticated, redirect to login
    next({
      path: '/login',
      query: { redirect: to.fullPath } // Save intended destination
    })
    return
  }

  // Check admin requirement
  if (requiresAdmin && !authStore.isAdmin) {
    // User is authenticated but not admin, redirect to user dashboard
    next('/dashboard')
    return
  }

  if (requiresAdmin && authStore.isAdminObserver && to.path !== '/admin/usage') {
    next('/admin/usage')
    return
  }

  // Only an explicit value from successfully loaded settings can disable a route.
  // A transient settings failure is unknown state, not a confirmed feature toggle.
  if (
    to.meta.requiresPayment &&
    appStore.publicSettingsLoaded &&
    appStore.cachedPublicSettings?.payment_enabled === false
  ) {
    if (to.path === '/purchase') {
      const rawTab = typeof to.query?.tab === 'string' ? to.query.tab.trim().toLowerCase() : ''
      if (rawTab === 'redeem' && !authStore.isSimpleMode) {
        next('/redeem')
        return
      }
      if (appStore.cachedPublicSettings?.crypto_enabled === true) {
        next('/deposit')
        return
      }
      if (!authStore.isSimpleMode) {
        next('/redeem')
        return
      }
    }
    next(authStore.isAdmin ? '/admin/dashboard' : '/dashboard')
    return
  }

  // Invoicing ships disabled: without an explicit `true` the invoice review page is
  // unreachable by direct URL. Payment is already confirmed on here (checked above), so
  // the order list is a safe landing page that cannot bounce back into this route.
  if (
    to.meta.requiresInvoice &&
    appStore.publicSettingsLoaded &&
    (appStore.effectiveInvoiceEnabled !== undefined
      ? appStore.effectiveInvoiceEnabled !== true
      : appStore.cachedPublicSettings?.invoice_enabled !== true)
  ) {
    next(authStore.isAdmin ? '/admin/orders' : '/dashboard')
    return
  }

  if (
    to.meta.requiresRiskControl &&
    appStore.publicSettingsLoaded &&
    appStore.cachedPublicSettings?.risk_control_enabled === false
  ) {
    next(authStore.isAdmin ? '/admin/settings' : '/dashboard')
    return
  }

  // The crypto channel ships disabled: without an explicit `true` the
  // deposit page must not be reachable by direct URL either.
  if (
    to.meta.requiresCrypto &&
    appStore.publicSettingsLoaded &&
    appStore.cachedPublicSettings?.crypto_enabled !== true
  ) {
    next(authStore.isAdmin ? '/admin/dashboard' : '/dashboard')
    return
  }

  if (
    to.meta.requiresTeams &&
    appStore.publicSettingsLoaded &&
    appStore.cachedPublicSettings?.teams_enabled === false
  ) {
    next(authStore.isAdmin ? '/admin/dashboard' : '/dashboard')
    return
  }

  if (
    to.meta.requiresSubsite &&
    appStore.publicSettingsLoaded &&
    appStore.cachedPublicSettings?.subsite_enabled !== true
  ) {
    next(authStore.isAdmin ? '/admin/dashboard' : '/dashboard')
    return
  }

  if (
    to.meta.requiresAITools &&
    appStore.publicSettingsLoaded &&
    appStore.cachedPublicSettings?.ai_tools_enabled === false
  ) {
    next(authStore.isAdmin ? '/admin/dashboard' : '/dashboard')
    return
  }

  // 简易模式下限制访问某些页面
  if (authStore.isSimpleMode && isRestrictedInSimpleMode(to.path)) {
    // 简易模式下访问受限页面,重定向到仪表板
    next(authStore.isAdmin ? '/admin/dashboard' : '/dashboard')
    return
  }

  // Backend mode: admin gets full access, non-admin blocked
  if (appStore.backendModeEnabled) {
    if (authStore.isAuthenticated && authStore.isAdmin) {
      next()
      return
    }
    const isAllowed = isBackendModePublicRouteAllowed(to.path, authStore.hasPendingAuthSession)
    if (!isAllowed) {
      next('/login')
      return
    }
  }

  // All checks passed, allow navigation
  next()
})

/**
 * Navigation guard: End loading and trigger prefetch
 */
// Do not fetch neighbouring route chunks or their data without user intent.
router.afterEach(() => {
  if (typeof window !== 'undefined') navigationLoading.endNavigation()
})

/**
 * Navigation guard: Error handling
 * Handles dynamic import failures caused by deployment updates
 */
router.onError((error) => {
  if (typeof window === 'undefined') return
  navigationLoading.endNavigation()
  if (!isChunkLoadError(error)) {
    console.error('Router error:', error)
    return
  }
  const target = router.currentRoute.value?.fullPath || window.location.pathname
  if (!recoverFromChunkLoadError(target)) {
    console.error('Chunk load error persists after reload. Please clear browser cache.')
  }
})

}
