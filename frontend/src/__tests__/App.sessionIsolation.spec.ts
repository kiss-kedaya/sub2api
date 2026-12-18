import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import App from '../App.vue'
import { useAuthStore } from '@/stores/auth'
import type { User } from '@/types'

const storeMocks = vi.hoisted(() => ({
  subscriptions: {
    clear: vi.fn(),
    fetchActiveSubscriptions: vi.fn().mockResolvedValue(undefined),
    startPolling: vi.fn(),
  },
  announcements: {
    reset: vi.fn(),
    fetchSummary: vi.fn().mockResolvedValue(undefined),
    fetchPopups: vi.fn().mockResolvedValue(undefined),
    currentPopup: null,
  },
  tickets: {
    reset: vi.fn(),
    fetchAll: vi.fn().mockResolvedValue(undefined),
  },
  adminCompliance: {
    reset: vi.fn(),
    fetchStatus: vi.fn().mockResolvedValue(null),
    requireAcknowledgement: vi.fn(),
    shouldShow: false,
  },
  revokeAllSessions: vi.fn(),
  logout: vi.fn(),
}))

vi.mock('@/stores/subscriptions', () => ({
  useSubscriptionStore: () => storeMocks.subscriptions,
}))
vi.mock('@/stores/announcements', () => ({
  useAnnouncementStore: () => storeMocks.announcements,
}))
vi.mock('@/stores/ticketNotifications', () => ({
  useTicketNotificationStore: () => storeMocks.tickets,
}))
vi.mock('@/stores/adminCompliance', () => ({
  useAdminComplianceStore: () => storeMocks.adminCompliance,
}))
vi.mock('@/api/auth', () => ({
  authAPI: {
    revokeAllSessions: (...args: unknown[]) => storeMocks.revokeAllSessions(...args),
    logout: (...args: unknown[]) => storeMocks.logout(...args),
  },
  isTotp2FARequired: () => false,
}))
vi.mock('@/api/setup', () => ({
  getSetupStatus: vi.fn().mockResolvedValue({ needs_setup: false }),
}))
vi.mock('@/composables/useAppUpdate', () => ({
  useAppUpdate: () => ({
    blockingOpen: { value: false },
    start: () => () => {},
  }),
}))
vi.mock('@/composables/useReleaseChangelog', () => ({
  useReleaseChangelog: () => ({
    modalOpen: { value: false },
  }),
}))
vi.mock('@/composables/useSiteTheme', () => ({
  applySiteTheme: vi.fn(),
  normalizeSiteTheme: () => ({
    theme_primary: 'blue',
    theme_neutral: 'slate',
    theme_radius: 0.5,
    theme_font: 'sans',
    theme_default_mode: 'system',
  }),
  useSiteTheme: () => ({
    theme: {
      value: {
        theme_primary: 'blue',
        theme_neutral: 'slate',
        theme_radius: 0.5,
        theme_font: 'sans',
        theme_default_mode: 'system',
      },
    },
  }),
}))
vi.mock('@/plugins/nuxtUiLocale', () => ({
  useNuxtUiLocale: () => ({ value: {} }),
}))
vi.mock('@/i18n/scopes', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/i18n/scopes')>()),
  ensureLocaleScopes: vi.fn().mockResolvedValue(undefined),
}))
vi.mock('@/utils/branding', () => ({
  resetFavicon: vi.fn(),
  updateFavicon: vi.fn(),
}))
vi.mock('@/utils/platform', () => ({
  applyPlatformProfile: vi.fn(),
}))
vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    isSubsite: false,
    subsiteId: null,
    effectiveSiteName: 'TestSite',
    effectiveSiteSubtitle: '',
    effectiveSiteLogo: '',
    effectiveCustomMenuItems: [],
    cachedPublicSettings: null,
    publicSettingsLoaded: true,
    siteTheme: 'studio-blue',
    fetchPublicSettings: vi.fn().mockResolvedValue(undefined),
    initTheme: vi.fn(),
  }),
}))

let wrapper: VueWrapper | undefined

function makeUser(overrides: Partial<User> = {}): User {
  return {
    id: 1,
    username: 'admin',
    email: 'admin@example.test',
    role: 'admin',
    balance: 100,
    concurrency: 5,
    status: 'active',
    allowed_groups: null,
    balance_notify_enabled: false,
    balance_notify_threshold: null,
    balance_notify_extra_emails: [],
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z',
    ...overrides,
  }
}

async function mountApp(initialUser: User) {
  const pinia = createPinia()
  setActivePinia(pinia)
  const auth = useAuthStore()
  auth.token = 'jwt-token'
  auth.user = initialUser

  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/:pathMatch(.*)*', component: { template: '<div />' } }],
  })
  await router.push('/dashboard')
  await router.isReady()

  wrapper = mount(App, {
    global: {
      plugins: [pinia, router],
      stubs: {
        UApp: { template: '<div><slot /></div>' },
        RouterView: { template: '<div />' },
        Toast: true,
        NavigationProgress: true,
        ConfirmHost: true,
        StepUpGate: true,
        AppUpdateBanner: true,
        AppLayout: { template: '<div><slot /></div>' },
        RoutePageTransition: { template: '<div><slot /></div>' },
        AnnouncementPopup: true,
        AdminComplianceDialog: true,
        AppUpdateDialog: true,
        ReleaseChangelogModal: true,
        StepUpSkipNotice: true,
      },
    },
  })
  await flushPromises()
  return { auth, wrapper }
}

describe('App.vue session & identity isolation watcher', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    storeMocks.subscriptions.fetchActiveSubscriptions.mockResolvedValue(undefined)
    storeMocks.announcements.fetchSummary.mockResolvedValue(undefined)
    storeMocks.announcements.fetchPopups.mockResolvedValue(undefined)
    storeMocks.tickets.fetchAll.mockResolvedValue(undefined)
    storeMocks.adminCompliance.fetchStatus.mockResolvedValue(null)
  })

  afterEach(() => {
    wrapper?.unmount()
    wrapper = undefined
    localStorage.clear()
  })

  it('resets session stores and adminCompliance immediately on logout start without re-fetching while signing out', async () => {
    const { auth } = await mountApp(makeUser({ id: 1, role: 'admin' }))

    storeMocks.subscriptions.clear.mockClear()
    storeMocks.announcements.reset.mockClear()
    storeMocks.tickets.reset.mockClear()
    storeMocks.adminCompliance.reset.mockClear()
    storeMocks.subscriptions.fetchActiveSubscriptions.mockClear()
    storeMocks.announcements.fetchSummary.mockClear()
    storeMocks.announcements.fetchPopups.mockClear()
    storeMocks.adminCompliance.fetchStatus.mockClear()

    let finishRevoke!: () => void
    storeMocks.revokeAllSessions.mockImplementationOnce(
      () => new Promise<void>((resolve) => { finishRevoke = resolve }),
    )
    storeMocks.logout.mockResolvedValueOnce(undefined)

    const logoutPromise = auth.logout()
    await flushPromises()

    // While revokeAllSessions is still pending (isAuthenticated still true), accountDataEpoch bumped -> reset ran immediately!
    expect(storeMocks.subscriptions.clear).toHaveBeenCalledTimes(1)
    expect(storeMocks.announcements.reset).toHaveBeenCalledTimes(1)
    expect(storeMocks.tickets.reset).toHaveBeenCalledTimes(1)
    expect(storeMocks.adminCompliance.reset).toHaveBeenCalledTimes(1)
    // And signingOut prevents re-fetching session data during logout!
    expect(storeMocks.subscriptions.fetchActiveSubscriptions).not.toHaveBeenCalled()
    expect(storeMocks.announcements.fetchPopups).not.toHaveBeenCalled()
    expect(storeMocks.adminCompliance.fetchStatus).not.toHaveBeenCalled()

    finishRevoke()
    await logoutPromise
    await flushPromises()
    auth.$dispose()
  })

  it('resets all session stores on same-uid subsite switch and on role change', async () => {
    const { auth } = await mountApp(
      makeUser({ id: 1, role: 'admin', tenant_isolated: true, is_subsite_user: true, subsite_id: 11 }),
    )

    storeMocks.subscriptions.clear.mockClear()
    storeMocks.announcements.reset.mockClear()
    storeMocks.tickets.reset.mockClear()
    storeMocks.adminCompliance.reset.mockClear()

    // 1. Same-uid subsite switch (subsite_id: 11 -> 22, same isSubsiteUser & profile_revision)
    auth.user = { ...auth.user!, subsite_id: 22 }
    await flushPromises()
    expect(storeMocks.subscriptions.clear).toHaveBeenCalledTimes(1)
    expect(storeMocks.announcements.reset).toHaveBeenCalledTimes(1)
    expect(storeMocks.tickets.reset).toHaveBeenCalledTimes(1)
    expect(storeMocks.adminCompliance.reset).toHaveBeenCalledTimes(1)

    // 2. Role change (admin -> user)
    storeMocks.subscriptions.clear.mockClear()
    storeMocks.announcements.reset.mockClear()
    storeMocks.tickets.reset.mockClear()
    storeMocks.adminCompliance.reset.mockClear()
    storeMocks.adminCompliance.fetchStatus.mockClear()

    auth.user = { ...auth.user!, role: 'user' }
    await flushPromises()
    expect(storeMocks.subscriptions.clear).toHaveBeenCalledTimes(1)
    expect(storeMocks.announcements.reset).toHaveBeenCalledTimes(1)
    expect(storeMocks.tickets.reset).toHaveBeenCalledTimes(1)
    expect(storeMocks.adminCompliance.reset).toHaveBeenCalledTimes(1)
    expect(storeMocks.adminCompliance.fetchStatus).not.toHaveBeenCalled()

    auth.$dispose()
  })
})
