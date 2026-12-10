import { onBeforeUnmount, onMounted, watch } from 'vue'
import { getActivePinia } from 'pinia'
import type { RouteRecordNormalized, Router } from 'vue-router'
import { resolveInternalNavigation } from '@/components/layout/navigationLinks'
import { triggerRouteDataPrefetch } from '@/router/routePrefetchRegistry'
import { isRestrictedInSimpleMode } from '@/router/simpleMode'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'

type LazyComponentLoader = () => Promise<unknown>

const HOVER_DATA_PREFETCH_DELAY_MS = 65
const IDLE_INITIAL_DELAY_MS = 600
const IDLE_STEP_GAP_MS = 120
const IDLE_FALLBACK_DELAY_MS = 120
const IDLE_CALLBACK_TIMEOUT_MS = 2000

const USER_IDLE_PREWARM_PATHS = [
  '/dashboard',
  '/purchase',
  '/deposit',
  '/redeem',
  '/billing',
  '/usage',
  '/keys',
  '/monitor',
  '/available-channels',
  '/channel-status',
  '/subscriptions',
  '/profile',
  '/tickets',
  '/affiliate',
] as const

const ADMIN_IDLE_PREWARM_PATHS = [
  '/admin/dashboard',
  '/admin/users',
  '/admin/accounts',
  '/admin/groups',
  '/admin/usage',
  '/admin/tickets',
  '/admin/settings',
  '/admin/ops',
  '/admin/proxies',
  '/admin/redeem',
  '/admin/subscriptions',
  '/admin/orders',
  '/admin/orders/invoices',
] as const

const ADMIN_OBSERVER_IDLE_PREWARM_PATHS = ['/admin/usage'] as const

function isLazyLoader(value: unknown): value is LazyComponentLoader {
  return (
    typeof value === 'function' &&
    !('render' in value) &&
    !('setup' in value) &&
    !('__vccOpts' in value)
  )
}

function shouldSkipForDataSaver(): boolean {
  if (typeof navigator === 'undefined') return false
  const conn = (navigator as Navigator & { connection?: { saveData?: boolean } }).connection
  return conn?.saveData === true
}

function extractPathname(path: string): string {
  return path.split(/[?#]/, 1)[0] || '/'
}

function resolveAnchor(target: EventTarget | null): HTMLAnchorElement | null {
  return target instanceof Element ? target.closest<HTMLAnchorElement>('a[href]') : null
}

/**
 * Seamless route pre-warming:
 * 1. Warms lazy JS route chunks on pointer hover, pointerdown, keyboard focus, and touchstart.
 * 2. Triggers speculative read-only route data prefetch on instant pointerdown and 65ms debounced
 *    hover intent (only when authenticated and Data Saver is off).
 * 3. Gently pre-warms high-traffic role-appropriate sidebar JS chunks during browser idle slices
 *    once authenticated, and lazily registers user/admin route data prefetchers without bloating
 *    the public landing bundle.
 */
export function useRouteIntentPrefetch(router: Router): void {
  if (typeof window === 'undefined' || typeof document === 'undefined') return

  const activePinia = getActivePinia()
  const authStore = activePinia ? useAuthStore(activePinia) : null
  const appStore = activePinia ? useAppStore(activePinia) : null

  const prefetchedLoaders = new WeakSet<LazyComponentLoader>()
  const prefetchedPaths = new Set<string>()

  let isMounted = false
  let hoveredAnchor: HTMLAnchorElement | null = null
  let hoverTimer: ReturnType<typeof setTimeout> | null = null

  let userPrefetchersRequested = false
  let adminPrefetchersRequested = false

  let idleInitialTimer: ReturnType<typeof setTimeout> | null = null
  let idleGapTimer: ReturnType<typeof setTimeout> | null = null
  let idleCallbackHandle: number | null = null
  let idleQueue: string[] = []
  let idleRunId = 0

  const canPrefetchData = (): boolean =>
    Boolean(authStore?.isAuthenticated) && !shouldSkipForDataSaver()

  const clearHoverIntent = (): void => {
    hoveredAnchor = null
    if (hoverTimer !== null) {
      clearTimeout(hoverTimer)
      hoverTimer = null
    }
  }

  const cancelIdleWarming = (): void => {
    idleRunId += 1
    idleQueue = []
    if (idleInitialTimer !== null) {
      clearTimeout(idleInitialTimer)
      idleInitialTimer = null
    }
    if (idleGapTimer !== null) {
      clearTimeout(idleGapTimer)
      idleGapTimer = null
    }
    if (idleCallbackHandle !== null) {
      if (typeof window.cancelIdleCallback === 'function') {
        window.cancelIdleCallback(idleCallbackHandle)
      }
      idleCallbackHandle = null
    }
  }

  const warmRecord = (record: RouteRecordNormalized): void => {
    const components = record.components
    if (!components) return
    for (const component of Object.values(components)) {
      if (!isLazyLoader(component) || prefetchedLoaders.has(component)) continue
      prefetchedLoaders.add(component)
      try {
        void Promise.resolve(component()).catch(() => {
          prefetchedLoaders.delete(component)
        })
      } catch {
        prefetchedLoaders.delete(component)
      }
    }
  }

  const shouldSkipIdleRoute = (path: string, resolved: ReturnType<Router['resolve']>): boolean => {
    if (!resolved.matched.length) return true
    if (resolved.matched.some((record) => record.name === 'NotFound')) return true

    const meta = resolved.meta
    const isTenantIsolated = Boolean(appStore?.isSubsite || authStore?.isSubsiteUser)
    if (meta.mainSiteOnly === true && isTenantIsolated) return true
    if (meta.requiresAdmin === true && !authStore?.isAdmin) return true
    if (meta.requiresAdmin === true && authStore?.isAdminObserver && path !== '/admin/usage') return true
    if (authStore?.isSimpleMode && isRestrictedInSimpleMode(path)) return true

    if (appStore?.publicSettingsLoaded) {
      const settings = appStore.cachedPublicSettings
      if (meta.requiresPayment && settings?.payment_enabled === false) return true
      if (meta.requiresInvoice && (isTenantIsolated || settings?.invoice_enabled !== true)) return true
      if (meta.requiresCrypto && settings?.crypto_enabled !== true) return true
      if (meta.requiresRiskControl && settings?.risk_control_enabled === false) return true
      if (meta.requiresTeams && settings?.teams_enabled === false) return true
      if (meta.requiresSubsite && settings?.subsite_enabled === false) return true
      if (meta.requiresAITools && settings?.ai_tools_enabled === false) return true
    }

    return false
  }

  const warmRoutePath = (path: string, isIdle = false): boolean => {
    const pathname = extractPathname(path)
    if (prefetchedPaths.has(pathname)) return false

    let resolved: ReturnType<Router['resolve']>
    try {
      resolved = router.resolve(path)
    } catch {
      return false
    }
    if (!resolved.matched.length) return false
    if (isIdle && shouldSkipIdleRoute(pathname, resolved)) return false

    prefetchedPaths.add(pathname)
    for (const record of resolved.matched) {
      warmRecord(record)
    }
    return true
  }

  const buildIdleWarmQueue = (): string[] => {
    if (!authStore?.isAuthenticated) return []
    const isTenantIsolated = Boolean(appStore?.isSubsite || authStore.isSubsiteUser)
    const currentPathname = extractPathname(router.currentRoute.value?.path || '/')

    const adminPaths: readonly string[] =
      authStore.isAdmin && !isTenantIsolated
        ? authStore.isAdminObserver
          ? ADMIN_OBSERVER_IDLE_PREWARM_PATHS
          : ADMIN_IDLE_PREWARM_PATHS
        : []

    const ordered = currentPathname.startsWith('/admin')
      ? [...adminPaths, ...USER_IDLE_PREWARM_PATHS]
      : [...USER_IDLE_PREWARM_PATHS, ...adminPaths]

    const seen = new Set<string>([currentPathname])
    const queue: string[] = []
    for (const candidate of ordered) {
      if (seen.has(candidate) || prefetchedPaths.has(candidate)) continue
      seen.add(candidate)
      queue.push(candidate)
    }
    return queue
  }

  const scheduleIdleStep = (runId: number): void => {
    if (!isMounted || runId !== idleRunId || idleQueue.length === 0) return
    if (!authStore?.isAuthenticated || shouldSkipForDataSaver()) {
      cancelIdleWarming()
      return
    }

    const runSlice = (): void => {
      if (!isMounted || runId !== idleRunId) return
      if (!authStore?.isAuthenticated || shouldSkipForDataSaver()) {
        cancelIdleWarming()
        return
      }
      if (document.visibilityState === 'hidden') {
        idleGapTimer = setTimeout(() => {
          idleGapTimer = null
          scheduleIdleStep(runId)
        }, IDLE_INITIAL_DELAY_MS)
        return
      }

      while (idleQueue.length > 0) {
        const nextPath = idleQueue.shift()!
        if (warmRoutePath(nextPath, true)) {
          break
        }
      }

      if (idleQueue.length > 0) {
        idleGapTimer = setTimeout(() => {
          idleGapTimer = null
          scheduleIdleStep(runId)
        }, IDLE_STEP_GAP_MS)
      }
    }

    if (typeof window.requestIdleCallback === 'function') {
      idleCallbackHandle = window.requestIdleCallback(
        () => {
          idleCallbackHandle = null
          runSlice()
        },
        { timeout: IDLE_CALLBACK_TIMEOUT_MS }
      )
    } else {
      idleGapTimer = setTimeout(() => {
        idleGapTimer = null
        runSlice()
      }, IDLE_FALLBACK_DELAY_MS)
    }
  }

  const startIdleWarming = (): void => {
    if (!isMounted || !authStore?.isAuthenticated || shouldSkipForDataSaver()) return
    cancelIdleWarming()
    idleQueue = buildIdleWarmQueue()
    if (idleQueue.length === 0) return

    const runId = idleRunId
    idleInitialTimer = setTimeout(() => {
      idleInitialTimer = null
      scheduleIdleStep(runId)
    }, IDLE_INITIAL_DELAY_MS)
  }

  const ensureRouteDataPrefetchersRegistered = (): void => {
    if (!authStore?.isAuthenticated) return
    const isTenantIsolated = Boolean(appStore?.isSubsite || authStore.isSubsiteUser)

    if (!userPrefetchersRequested) {
      userPrefetchersRequested = true
      void import('@/router/prefetchUserRoutes')
        .then((mod) => {
          mod.registerUserRoutePrefetchers()
        })
        .catch(() => {
          userPrefetchersRequested = false
        })
    }

    if (authStore.isAdmin && !isTenantIsolated && !adminPrefetchersRequested) {
      adminPrefetchersRequested = true
      void import('@/router/prefetchAdminRoutes')
        .then((mod) => {
          mod.registerAdminRoutePrefetchers()
        })
        .catch(() => {
          adminPrefetchersRequested = false
        })
    }
  }

  const prefetchAnchorChunk = (target: EventTarget | null): void => {
    if (shouldSkipForDataSaver()) return
    const anchor = resolveAnchor(target)
    if (!anchor) return

    const path = resolveInternalNavigation(anchor, window.location)
    if (!path) return
    warmRoutePath(path)
  }

  const onPointerOver = (event: PointerEvent): void => {
    if (event.pointerType === 'touch') return
    const anchor = resolveAnchor(event.target)
    if (!anchor) {
      clearHoverIntent()
      return
    }
    if (anchor === hoveredAnchor) return

    clearHoverIntent()
    hoveredAnchor = anchor

    const path = resolveInternalNavigation(anchor, window.location)
    if (!path) return

    if (!shouldSkipForDataSaver()) {
      warmRoutePath(path)
    }

    if (!canPrefetchData()) return
    const pathname = extractPathname(path)
    hoverTimer = setTimeout(() => {
      hoverTimer = null
      if (canPrefetchData()) {
        triggerRouteDataPrefetch(pathname)
      }
    }, HOVER_DATA_PREFETCH_DELAY_MS)
  }

  const onPointerOut = (event: PointerEvent): void => {
    if (!hoveredAnchor) return
    const nextTarget = event.relatedTarget
    if (nextTarget instanceof Node && hoveredAnchor.contains(nextTarget)) return
    clearHoverIntent()
  }

  const onPointerDown = (event: PointerEvent): void => {
    if (typeof event.button === 'number' && event.button !== 0) return
    const anchor = resolveAnchor(event.target)
    if (!anchor) return

    clearHoverIntent()

    const path = resolveInternalNavigation(anchor, window.location)
    if (!path) return

    if (!shouldSkipForDataSaver()) {
      warmRoutePath(path)
    }

    if (canPrefetchData()) {
      triggerRouteDataPrefetch(extractPathname(path))
    }
  }

  const onFocusIn = (event: FocusEvent): void => {
    prefetchAnchorChunk(event.target)
  }

  const onTouchStart = (event: TouchEvent): void => {
    prefetchAnchorChunk(event.target)
  }

  if (authStore) {
    watch(
      [
        () => authStore.isAuthenticated,
        () => authStore.isAdmin,
        () => authStore.isAdminObserver,
        () => Boolean(appStore?.isSubsite || authStore.isSubsiteUser),
      ],
      ([isAuthenticated]) => {
        if (!isAuthenticated) {
          clearHoverIntent()
          cancelIdleWarming()
          return
        }
        ensureRouteDataPrefetchersRegistered()
        if (isMounted) {
          startIdleWarming()
        }
      },
      { immediate: true }
    )
  }

  onMounted(() => {
    isMounted = true
    document.addEventListener('pointerover', onPointerOver, { passive: true })
    document.addEventListener('pointerout', onPointerOut, { passive: true })
    document.addEventListener('pointerdown', onPointerDown, { passive: true })
    document.addEventListener('focusin', onFocusIn, { passive: true })
    document.addEventListener('touchstart', onTouchStart, { passive: true })

    if (authStore?.isAuthenticated) {
      ensureRouteDataPrefetchersRegistered()
      startIdleWarming()
    }
  })

  onBeforeUnmount(() => {
    isMounted = false
    clearHoverIntent()
    cancelIdleWarming()
    document.removeEventListener('pointerover', onPointerOver)
    document.removeEventListener('pointerout', onPointerOut)
    document.removeEventListener('pointerdown', onPointerDown)
    document.removeEventListener('focusin', onFocusIn)
    document.removeEventListener('touchstart', onTouchStart)
  })
}
