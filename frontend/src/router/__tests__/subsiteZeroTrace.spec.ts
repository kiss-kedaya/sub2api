import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import { installNavigationGuards } from '@/router/guards'
import { routes } from '@/router/records'
import { interpolateLegalMarkdown } from '@/legal/catalog'

const mocks = vi.hoisted(() => ({
  getPublicSettings: vi.fn(),
  getCurrentUser: vi.fn(),
  ensureLocaleScopes: vi.fn().mockResolvedValue(undefined),
  getSetupStatus: vi.fn().mockResolvedValue({ needs_setup: false }),
}))

vi.mock('@/api/auth', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/auth')>()
  return {
    ...actual,
    getPublicSettings: mocks.getPublicSettings,
    authAPI: {
      ...actual.authAPI,
      getCurrentUser: mocks.getCurrentUser,
    },
  }
})

vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return {
    ...actual,
    authAPI: {
      ...actual.authAPI,
      getCurrentUser: mocks.getCurrentUser,
    },
  }
})

vi.mock('@/i18n/scopes', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/i18n/scopes')>()
  return {
    ...actual,
    ensureLocaleScopes: mocks.ensureLocaleScopes,
  }
})

vi.mock('@/api/setup', () => ({
  getSetupStatus: mocks.getSetupStatus,
}))

describe('subsite zero-trace white-label frontend contract', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    localStorage.clear()
    sessionStorage.clear()
    delete (window as Window & { __APP_CONFIG__?: unknown }).__APP_CONFIG__
    mocks.getPublicSettings.mockReset()
    mocks.getCurrentUser.mockReset()
    mocks.ensureLocaleScopes.mockReset()
    mocks.ensureLocaleScopes.mockResolvedValue(undefined)
  })

  afterEach(() => {
    delete (window as Window & { __APP_CONFIG__?: unknown }).__APP_CONFIG__
  })

  it('hydrates stores/app.ts cleanly from neutral tenant_isolated settings without any subsite_* fields', () => {
    (window as Window & { __APP_CONFIG__?: unknown }).__APP_CONFIG__ = {
      site_name: 'Alpha AI',
      tenant_isolated: true,
      site_footer_text: 'Alpha Legal Footer',
      site_contact_url: 'https://support.alpha-ai.test',
      oauth_providers: ['github', 'oidc'],
    }

    const appStore = useAppStore()
    expect(appStore.initFromInjectedConfig()).toBe(true)
    expect(appStore.isSubsite).toBe(true)
    expect(appStore.siteName).toBe('Alpha AI')
    expect(appStore.subsiteFooterText).toBe('Alpha Legal Footer')
    expect(appStore.subsiteContactUrl).toBe('https://support.alpha-ai.test')
    expect(appStore.oauthCustomProviders).toEqual(['github', 'oidc'])
    expect(appStore.cachedPublicSettings?.subsite_enabled).toBeUndefined()
    expect(appStore.cachedPublicSettings?.subsite_self_apply_enabled).toBeUndefined()
    expect(appStore.siteVersion).toBe('')
  })

  it('hydrates stores/auth.ts cleanly from neutral tenant_isolated + bonus_balance without any subsite_* fields', async () => {
    const authStore = useAuthStore()
    const seedUser = {
      id: 701,
      email: 'member@alpha-ai.test',
      username: 'alpha_member',
      role: 'user',
      status: 'active',
      balance: 50,
      concurrency: 5,
      tenant_isolated: true,
      bonus_balance: 0,
      created_at: '2026-01-01T00:00:00Z',
      updated_at: '2026-01-01T00:00:00Z',
    }
    localStorage.setItem('auth_token', 'test-session-token')
    localStorage.setItem('auth_user', JSON.stringify(seedUser))
    mocks.getCurrentUser.mockResolvedValue({
      data: {
        ...seedUser,
        bonus_balance: 18.75,
      },
    })

    authStore.checkAuth()
    await authStore.refreshUser({ force: true })

    expect(authStore.isSubsiteUser).toBe(true)
    expect(authStore.user?.bonus_balance).toBe(18.75)
    expect(authStore.user?.subsite_id).toBeUndefined()
    expect(authStore.user?.subsite_bonus_balance).toBeUndefined()
    expect(authStore.ownsSubsite).toBe(false)
  })

  it('silently renders NotFound for mainSiteOnly and admin routes on isolated tenant hosts without redirect oracle or scoped locales', async () => {
    const isolatedSettings = {
      site_name: 'Alpha AI',
      tenant_isolated: true,
      registration_enabled: true,
      email_verify_enabled: false,
      promo_code_enabled: false,
      password_reset_enabled: false,
      invitation_code_enabled: false,
      totp_enabled: false,
      turnstile_enabled: false,
      turnstile_site_key: '',
      site_logo: '',
      site_subtitle: '',
      api_base_url: 'https://portal.alpha-ai.test',
      contact_info: '',
      doc_url: '',
      home_content: '',
      hide_ccs_import_button: false,
      purchase_subscription_enabled: false,
      purchase_subscription_url: '',
      linuxdo_oauth_enabled: false,
      github_oauth_enabled: false,
      google_oauth_enabled: false,
      oidc_oauth_enabled: false,
      wechat_oauth_enabled: false,
      dingtalk_oauth_enabled: false,
      version: '',
    }
    ;(window as Window & { __APP_CONFIG__?: unknown }).__APP_CONFIG__ = isolatedSettings
    mocks.getPublicSettings.mockResolvedValue(isolatedSettings)
    const appStore = useAppStore()
    appStore.initFromInjectedConfig()

    const router = createRouter({
      history: createMemoryHistory(),
      routes: routes.map((r) => ({
        ...r,
        component: { template: '<div />' },
        children: r.children?.map((child) => ({ ...child, component: { template: '<div />' } })),
      })),
    })
    installNavigationGuards(router, false)

    for (const restrictedPath of ['/subsite-admin', '/subsite-apply', '/admin/subsites', '/admin/accounts']) {
      mocks.ensureLocaleScopes.mockClear()
      await router.push(restrictedPath)
      expect(router.currentRoute.value.name).toBe('NotFound')
      expect(router.currentRoute.value.path).toBe(restrictedPath)
      const loadedScopes = mocks.ensureLocaleScopes.mock.calls.flatMap((call) => call[0] ?? [])
      expect(loadedScopes).not.toContain('subsiteAdmin')
      expect(loadedScopes).not.toContain('admin')
    }
  })

  it('interpolates legal markdown placeholders dynamically without leaking kedaya.ai', () => {
    const rendered = interpolateLegalMarkdown(
      'Welcome to {{site_name}} hosted at {{site_domain}}.',
      { siteName: 'Alpha AI', siteDomain: 'portal.alpha-ai.test' },
    )
    expect(rendered).toBe('Welcome to Alpha AI hosted at portal.alpha-ai.test.')
    expect(rendered).not.toMatch(/kedaya|sub2api/i)
  })
})
