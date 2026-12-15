import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { routes } from '@/router/records'
import { isRestrictedInSimpleMode } from '@/router/simpleMode'

type NavigationGuard = (
  to: Record<string, any>,
  from: Record<string, any>,
  next: ReturnType<typeof vi.fn>
) => Promise<void>

const routerHarness = vi.hoisted(() => ({
  guard: null as NavigationGuard | null,
}))

const authStore = vi.hoisted(() => ({
  checkAuth: vi.fn(),
  isAuthenticated: true,
  isAdmin: false,
  isAdminObserver: false,
  isSimpleMode: false,
  hasPendingAuthSession: false,
}))

const appStore = vi.hoisted(() => ({
  siteName: 'Sub2API',
  backendModeEnabled: false,
  publicSettingsLoaded: false,
  // True while the store still runs on the server-injected window.__APP_CONFIG__
  // snapshot and has not confirmed it against /api/v1/settings/public.
  publicSettingsNeedsRevalidate: false,
  cachedPublicSettings: null as null | {
    payment_enabled?: boolean
    risk_control_enabled?: boolean
    crypto_enabled?: boolean
    invoice_enabled?: boolean
    teams_enabled?: boolean
    subsite_enabled?: boolean
    ai_tools_enabled?: boolean
    custom_menu_items?: []
  },
  fetchPublicSettings: vi.fn(),
}))

vi.mock('vue-router', () => ({
  createWebHistory: vi.fn(() => ({})),
  createRouter: vi.fn(() => ({
    beforeEach: vi.fn((guard: NavigationGuard) => {
      routerHarness.guard = guard
    }),
    afterEach: vi.fn(),
    onError: vi.fn(),
  })),
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => authStore,
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => appStore,
}))

vi.mock('@/stores/adminSettings', () => ({
  useAdminSettingsStore: () => ({ customMenuItems: [] }),
}))

vi.mock('@/stores/adminCompliance', () => ({
  useAdminComplianceStore: () => ({
    initialized: true,
    fetchStatus: vi.fn(),
    requireAcknowledgement: vi.fn(),
  }),
}))

vi.mock('@/composables/useNavigationLoading', () => ({
  useNavigationLoadingState: () => ({
    startNavigation: vi.fn(),
    endNavigation: vi.fn(),
    isLoading: { value: false },
  }),
}))

function createDeferred<T>() {
  let resolve!: (value: T | PromiseLike<T>) => void
  const promise = new Promise<T>((resolvePromise) => {
    resolve = resolvePromise
  })
  return { promise, resolve }
}

function runGuard(meta: Record<string, unknown>, path: string, query: Record<string, string> = {}) {
  if (!routerHarness.guard) {
    throw new Error('router guard was not registered')
  }

  const next = vi.fn()
  const navigation = routerHarness.guard(
    {
      path,
      fullPath: path,
      name: 'FeatureRoute',
      params: {},
      query,
      meta: { requiresAuth: true, ...meta },
    },
    {},
    next
  )
  return { navigation, next }
}

describe('feature route guard', () => {
  beforeAll(async () => {
    await import('@/router')
  })

  beforeEach(() => {
    authStore.isAuthenticated = true
    authStore.isAdmin = false
    authStore.isAdminObserver = false
    authStore.isSimpleMode = false
    appStore.publicSettingsLoaded = false
    appStore.publicSettingsNeedsRevalidate = false
    appStore.cachedPublicSettings = null
    appStore.fetchPublicSettings.mockReset()
  })

  it.each(['/admin/users', '/admin/accounts', '/admin/settings', '/admin/orders', '/admin/dashboard'])('redirects observer away from %s to usage', async (path) => {
    authStore.isAdmin = true
    authStore.isAdminObserver = true
    const { navigation, next } = runGuard({ requiresAdmin: true }, path)
    await navigation
    expect(next).toHaveBeenCalledWith('/admin/usage')
  })

  it('keeps usage reachable for an observer without the owner compliance workflow', async () => {
    authStore.isAdmin = true
    authStore.isAdminObserver = true
    const { navigation, next } = runGuard({ requiresAdmin: true }, '/admin/usage')
    await navigation
    expect(next).toHaveBeenCalledWith()
  })

  it('waits for the first public-settings request before deciding payment access', async () => {
    const deferred = createDeferred<{ payment_enabled: boolean }>()
    appStore.fetchPublicSettings.mockImplementation(async () => {
      const settings = await deferred.promise
      appStore.cachedPublicSettings = settings
      appStore.publicSettingsLoaded = true
      return settings
    })

    const { navigation, next } = runGuard({ requiresPayment: true }, '/purchase')

    await vi.waitFor(() => expect(appStore.fetchPublicSettings).toHaveBeenCalledTimes(1))
    expect(next).not.toHaveBeenCalled()

    deferred.resolve({ payment_enabled: true })
    await navigation
    expect(next).toHaveBeenCalledOnce()
    expect(next).toHaveBeenCalledWith()
  })

  it.each([
    ['payment', { requiresPayment: true }, '/purchase'],
    ['risk control', { requiresRiskControl: true }, '/admin/risk-control'],
  ])('does not treat a failed %s settings load as explicitly disabled', async (_name, meta, path) => {
    authStore.isAdmin = meta.requiresRiskControl === true
    appStore.fetchPublicSettings.mockResolvedValue(null)

    const { navigation, next } = runGuard(meta, path)
    await navigation

    expect(appStore.publicSettingsLoaded).toBe(false)
    expect(next).toHaveBeenCalledOnce()
    expect(next).toHaveBeenCalledWith()
  })

  it.each([
    ['payment', { requiresPayment: true }, { payment_enabled: false }, '/dashboard'],
    [
      'risk control',
      { requiresRiskControl: true },
      { risk_control_enabled: false },
      '/admin/settings',
    ],
  ])('redirects when loaded settings explicitly disable %s', async (_name, meta, settings, target) => {
    authStore.isAdmin = meta.requiresRiskControl === true
    appStore.cachedPublicSettings = settings
    appStore.publicSettingsLoaded = true

    const { navigation, next } = runGuard(meta, '/feature')
    await navigation

    expect(appStore.fetchPublicSettings).not.toHaveBeenCalled()
    expect(next).toHaveBeenCalledOnce()
    expect(next).toHaveBeenCalledWith(target)
  })

  it('redirects /purchase to the first available recharge tab (/deposit -> /redeem) when payment is disabled', async () => {
    appStore.publicSettingsLoaded = true
    appStore.cachedPublicSettings = { payment_enabled: false, crypto_enabled: true }

    const toCrypto = runGuard({ requiresPayment: true }, '/purchase')
    await toCrypto.navigation
    expect(toCrypto.next).toHaveBeenCalledWith('/deposit')

    const toRedeemQuery = runGuard({ requiresPayment: true }, '/purchase', { tab: 'redeem' })
    await toRedeemQuery.navigation
    expect(toRedeemQuery.next).toHaveBeenCalledWith('/redeem')

    appStore.cachedPublicSettings = { payment_enabled: false, crypto_enabled: false }
    const toRedeem = runGuard({ requiresPayment: true }, '/purchase')
    await toRedeem.navigation
    expect(toRedeem.next).toHaveBeenCalledWith('/redeem')

    authStore.isSimpleMode = true
    const simpleFallback = runGuard({ requiresPayment: true }, '/purchase')
    await simpleFallback.navigation
    expect(simpleFallback.next).toHaveBeenCalledWith('/dashboard')
  })

  // Regression: an instance rendered crypto_enabled=false into
  // window.__APP_CONFIG__ while another instance had it enabled. The injected
  // snapshot was treated as authoritative, so /deposit was redirected away for
  // good. The guard must wait for the API before enforcing requiresCrypto.
  it('revalidates the injected snapshot instead of trusting a stale crypto_enabled', async () => {
    appStore.publicSettingsLoaded = true
    appStore.publicSettingsNeedsRevalidate = true
    appStore.cachedPublicSettings = { crypto_enabled: false }

    appStore.fetchPublicSettings.mockImplementation(async () => {
      appStore.publicSettingsNeedsRevalidate = false
      appStore.cachedPublicSettings = { crypto_enabled: true }
      return appStore.cachedPublicSettings
    })

    const { navigation, next } = runGuard({ requiresCrypto: true }, '/deposit')
    await navigation

    expect(appStore.fetchPublicSettings).toHaveBeenCalledTimes(1)
    expect(next).toHaveBeenCalledOnce()
    // next() with no argument = navigation allowed.
    expect(next).toHaveBeenCalledWith()
  })

  it('redirects /deposit once revalidation confirms crypto is disabled', async () => {
    appStore.publicSettingsLoaded = true
    appStore.publicSettingsNeedsRevalidate = true
    appStore.cachedPublicSettings = { crypto_enabled: false }

    appStore.fetchPublicSettings.mockImplementation(async () => {
      appStore.publicSettingsNeedsRevalidate = false
      appStore.cachedPublicSettings = { crypto_enabled: false }
      return appStore.cachedPublicSettings
    })

    const { navigation, next } = runGuard({ requiresCrypto: true }, '/deposit')
    await navigation

    expect(appStore.fetchPublicSettings).toHaveBeenCalledTimes(1)
    expect(next).toHaveBeenCalledWith('/dashboard')
  })

  it('falls back to the injected value when revalidation cannot complete', async () => {
    appStore.publicSettingsLoaded = true
    appStore.publicSettingsNeedsRevalidate = true
    appStore.cachedPublicSettings = { crypto_enabled: false }
    // Timeout degradation: fetchPublicSettings resolves with the injected value
    // without confirming it, so the guard keeps the conservative crypto rule.
    appStore.fetchPublicSettings.mockImplementation(async () => appStore.cachedPublicSettings)

    const { navigation, next } = runGuard({ requiresCrypto: true }, '/deposit')
    await navigation

    expect(appStore.fetchPublicSettings).toHaveBeenCalledTimes(1)
    expect(next).toHaveBeenCalledWith('/dashboard')
  })

  it('allows /deposit without refetching once settings were revalidated', async () => {
    appStore.publicSettingsLoaded = true
    appStore.publicSettingsNeedsRevalidate = false
    appStore.cachedPublicSettings = { crypto_enabled: true }

    const { navigation, next } = runGuard({ requiresCrypto: true }, '/deposit')
    await navigation

    expect(appStore.fetchPublicSettings).not.toHaveBeenCalled()
    expect(next).toHaveBeenCalledWith()
  })

  it('R4: aligns /orders route guard parity with /billing under payment_enabled=false and simpleMode', async () => {
    const ordersRecord = routes.find((r) => r.path === '/orders')
    const billingRecord = routes.find((r) => r.path === '/billing')
    expect(ordersRecord).toBeDefined()
    expect(billingRecord).toBeDefined()
    expect(ordersRecord?.meta?.requiresPayment).not.toBe(true)
    expect(billingRecord?.meta?.requiresPayment).not.toBe(true)

    expect(isRestrictedInSimpleMode('/orders')).toBe(true)
    expect(isRestrictedInSimpleMode('/billing')).toBe(true)

    // When payment_enabled === false, both /orders and /billing remain reachable (redeem/crypto/history)
    appStore.publicSettingsLoaded = true
    appStore.cachedPublicSettings = { payment_enabled: false }
    const ordersRes = runGuard({ ...(ordersRecord?.meta ?? {}) }, '/orders')
    await ordersRes.navigation
    expect(ordersRes.next).toHaveBeenCalledWith()

    const billingRes = runGuard({ ...(billingRecord?.meta ?? {}) }, '/billing')
    await billingRes.navigation
    expect(billingRes.next).toHaveBeenCalledWith()

    // In simple mode, both /orders and /billing redirect to /dashboard
    authStore.isSimpleMode = true
    const simpleOrders = runGuard({ ...(ordersRecord?.meta ?? {}) }, '/orders')
    await simpleOrders.navigation
    expect(simpleOrders.next).toHaveBeenCalledWith('/dashboard')

    const simpleBilling = runGuard({ ...(billingRecord?.meta ?? {}) }, '/billing')
    await simpleBilling.navigation
    expect(simpleBilling.next).toHaveBeenCalledWith('/dashboard')
  })

  describe('#870 invoice review route', () => {
    const invoiceRecord = () => routes.find((r) => r.path === '/admin/orders/invoices')

    beforeEach(() => {
      authStore.isAdmin = true
    })

    it('marks the admin invoice route as requiring the invoice feature', () => {
      expect(invoiceRecord()?.meta?.requiresInvoice).toBe(true)
      expect(invoiceRecord()?.meta?.requiresPayment).toBe(true)
    })

    it('redirects to the order list (not a 404, not back into itself) when invoice_enabled is false', async () => {
      appStore.publicSettingsLoaded = true
      appStore.cachedPublicSettings = { payment_enabled: true, invoice_enabled: false }
      const { navigation, next } = runGuard({ ...(invoiceRecord()?.meta ?? {}) }, '/admin/orders/invoices')
      await navigation
      expect(next).toHaveBeenCalledOnce()
      expect(next).toHaveBeenCalledWith('/admin/orders')

      const orders = routes.find((r) => r.path === '/admin/orders')
      expect(orders?.meta?.requiresInvoice).not.toBe(true)
      const landing = runGuard({ ...(orders?.meta ?? {}) }, '/admin/orders')
      await landing.navigation
      expect(landing.next).toHaveBeenCalledWith()
    })

    it('lets payment-off win first so the redirect never lands on a payment-gated page', async () => {
      appStore.publicSettingsLoaded = true
      appStore.cachedPublicSettings = { payment_enabled: false, invoice_enabled: false }
      const { navigation, next } = runGuard({ ...(invoiceRecord()?.meta ?? {}) }, '/admin/orders/invoices')
      await navigation
      expect(next).toHaveBeenCalledWith('/admin/dashboard')
    })

    it('keeps the page reachable when invoice_enabled is true', async () => {
      appStore.publicSettingsLoaded = true
      appStore.cachedPublicSettings = { payment_enabled: true, invoice_enabled: true }
      const { navigation, next } = runGuard({ ...(invoiceRecord()?.meta ?? {}) }, '/admin/orders/invoices')
      await navigation
      expect(next).toHaveBeenCalledWith()
    })

    it('does not treat a failed settings load as invoice disabled', async () => {
      appStore.fetchPublicSettings.mockResolvedValue(null)
      const { navigation, next } = runGuard({ requiresInvoice: true }, '/admin/orders/invoices')
      await navigation
      expect(appStore.fetchPublicSettings).toHaveBeenCalledTimes(1)
      expect(next).toHaveBeenCalledWith()
    })
  })

  describe('#907 subsite feature toggle route guards', () => {
    const applyRecord = () => routes.find((r) => r.path === '/subsite-apply')
    const ownerRecord = () => routes.find((r) => r.path === '/subsite-admin')
    const adminSubsitesRecord = () => routes.find((r) => r.path === '/admin/subsites')

    it('marks /subsite-apply and /subsite-admin with requiresSubsite while keeping /admin/subsites reachable for super-admins', () => {
      expect(applyRecord()?.meta?.requiresSubsite).toBe(true)
      expect(ownerRecord()?.meta?.requiresSubsite).toBe(true)
      expect(adminSubsitesRecord()?.meta?.requiresSubsite).not.toBe(true)
    })

    it.each(['/subsite-apply', '/subsite-admin'])('redirects user away from %s when subsite_enabled is false', async (path) => {
      appStore.publicSettingsLoaded = true
      appStore.cachedPublicSettings = { subsite_enabled: false }
      const record = routes.find((r) => r.path === path)
      const { navigation, next } = runGuard({ ...(record?.meta ?? {}) }, path)
      await navigation
      expect(next).toHaveBeenCalledWith('/dashboard')
    })

    it('redirects admin away from /subsite-apply to /admin/dashboard when subsite_enabled is false while keeping /admin/subsites accessible', async () => {
      authStore.isAdmin = true
      appStore.publicSettingsLoaded = true
      appStore.cachedPublicSettings = { subsite_enabled: false }

      const applyRes = runGuard({ ...(applyRecord()?.meta ?? {}) }, '/subsite-apply')
      await applyRes.navigation
      expect(applyRes.next).toHaveBeenCalledWith('/admin/dashboard')

      const adminRes = runGuard({ ...(adminSubsitesRecord()?.meta ?? {}) }, '/admin/subsites')
      await adminRes.navigation
      expect(adminRes.next).toHaveBeenCalledWith()
    })

    it('requires explicit subsite_enabled: true (opt-in) for /subsite-apply and redirects when omitted', async () => {
      appStore.publicSettingsLoaded = true
      appStore.cachedPublicSettings = {}
      const omittedRes = runGuard({ ...(applyRecord()?.meta ?? {}) }, '/subsite-apply')
      await omittedRes.navigation
      expect(omittedRes.next).toHaveBeenCalledWith('/dashboard')

      appStore.cachedPublicSettings = { subsite_enabled: true }
      const enabledRes = runGuard({ ...(applyRecord()?.meta ?? {}) }, '/subsite-apply')
      await enabledRes.navigation
      expect(enabledRes.next).toHaveBeenCalledWith()
    })
  })

  describe('#953 AI tools feature toggle route guards', () => {
    const canvasRecord = () => routes.find((r) => r.path === '/infinite-canvas')
    const batchImageRecord = () => routes.find((r) => r.path === '/batch-image')

    it('marks /infinite-canvas and /batch-image with requiresAITools', () => {
      expect(canvasRecord()?.meta?.requiresAITools).toBe(true)
      expect(batchImageRecord()?.meta?.requiresAITools).toBe(true)
    })

    it.each(['/infinite-canvas', '/batch-image'])('redirects user away from %s when ai_tools_enabled is false', async (path) => {
      appStore.publicSettingsLoaded = true
      appStore.cachedPublicSettings = { ai_tools_enabled: false }
      const record = routes.find((r) => r.path === path)
      const { navigation, next } = runGuard({ ...(record?.meta ?? {}) }, path)
      await navigation
      expect(next).toHaveBeenCalledWith('/dashboard')
    })

    it('redirects admin away from /infinite-canvas to /admin/dashboard when ai_tools_enabled is false', async () => {
      authStore.isAdmin = true
      appStore.publicSettingsLoaded = true
      appStore.cachedPublicSettings = { ai_tools_enabled: false }
      const { navigation, next } = runGuard({ ...(canvasRecord()?.meta ?? {}) }, '/infinite-canvas')
      await navigation
      expect(next).toHaveBeenCalledWith('/admin/dashboard')
    })

    it('allows /infinite-canvas by default when ai_tools_enabled is true or omitted', async () => {
      appStore.publicSettingsLoaded = true
      appStore.cachedPublicSettings = {}
      const { navigation, next } = runGuard({ ...(canvasRecord()?.meta ?? {}) }, '/infinite-canvas')
      await navigation
      expect(next).toHaveBeenCalledWith()
    })
  })

  describe('#1047 first-paint guard non-blocking revalidation & fail-closed boundaries', () => {
    it('does not block navigation when injected settings explicitly enable the required feature and revalidates in background', async () => {
      const deferred = createDeferred<{ payment_enabled: boolean }>()
      appStore.publicSettingsLoaded = true
      appStore.publicSettingsNeedsRevalidate = true
      appStore.cachedPublicSettings = { payment_enabled: true }
      appStore.fetchPublicSettings.mockReturnValueOnce(deferred.promise)

      const { navigation, next } = runGuard({ requiresPayment: true }, '/purchase')
      await navigation

      // Navigation finishes immediately without waiting for the API promise to settle
      expect(next).toHaveBeenCalledOnce()
      expect(next).toHaveBeenCalledWith()
      expect(appStore.fetchPublicSettings).toHaveBeenCalledTimes(1)

      deferred.resolve({ payment_enabled: true })
    })

    it('still blocks on revalidation for mainSiteOnly and requiresAdmin even when injected flags are true', async () => {
      const deferred = createDeferred<{ subsite_enabled: boolean }>()
      authStore.isAdmin = true
      appStore.publicSettingsLoaded = true
      appStore.publicSettingsNeedsRevalidate = true
      appStore.cachedPublicSettings = { subsite_enabled: true }
      appStore.fetchPublicSettings.mockImplementationOnce(async () => {
        const res = await deferred.promise
        appStore.publicSettingsNeedsRevalidate = false
        return res
      })

      const { navigation, next } = runGuard({ mainSiteOnly: true, requiresSubsite: true }, '/subsite-admin')
      await vi.waitFor(() => expect(appStore.fetchPublicSettings).toHaveBeenCalledTimes(1))
      expect(next).not.toHaveBeenCalled()

      deferred.resolve({ subsite_enabled: true })
      await navigation
      expect(next).toHaveBeenCalledWith()
    })

    it('still blocks on revalidation when the required feature flag is missing in injected settings', async () => {
      const deferred = createDeferred<{ subsite_enabled: boolean }>()
      appStore.publicSettingsLoaded = true
      appStore.publicSettingsNeedsRevalidate = true
      appStore.cachedPublicSettings = {}
      appStore.fetchPublicSettings.mockImplementationOnce(async () => {
        const res = await deferred.promise
        appStore.cachedPublicSettings = res
        appStore.publicSettingsNeedsRevalidate = false
        return res
      })

      const { navigation, next } = runGuard({ requiresSubsite: true }, '/subsite-admin')
      await vi.waitFor(() => expect(appStore.fetchPublicSettings).toHaveBeenCalledTimes(1))
      expect(next).not.toHaveBeenCalled()

      deferred.resolve({ subsite_enabled: true })
      await navigation
      expect(next).toHaveBeenCalledWith()
    })
  })
})
