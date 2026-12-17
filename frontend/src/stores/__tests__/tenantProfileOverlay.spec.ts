import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import { applyDocumentTitle } from '@/router/documentTitle'
import { FeatureFlags, isFeatureFlagEnabled } from '@/utils/featureFlags'
import type { PublicSettings, User } from '@/types'

vi.mock('@/api/auth', () => ({
  getPublicSettings: vi.fn(),
  authAPI: {
    login: vi.fn(),
    login2FA: vi.fn(),
    logout: vi.fn(),
    getCurrentUser: vi.fn(),
    getBffAuthSession: vi.fn(),
    register: vi.fn(),
    refreshToken: vi.fn(),
    revokeAllSessions: vi.fn(),
  },
  isTotp2FARequired: (r: any) => r?.requires_2fa === true,
}))

function createMainPublicSettings(overrides: Partial<PublicSettings> = {}): PublicSettings {
  return {
    registration_enabled: true,
    email_verify_enabled: true,
    force_email_on_third_party_signup: false,
    registration_email_suffix_whitelist: [],
    promo_code_enabled: true,
    password_reset_enabled: true,
    invitation_code_enabled: false,
    turnstile_enabled: false,
    turnstile_site_key: '',
    site_name: 'Main Platform',
    site_logo: 'https://main.example.test/logo.png',
    site_subtitle: 'Main Platform Subtitle',
    api_base_url: 'https://api.main.example.test',
    contact_info: 'support@main.example.test',
    doc_url: 'https://docs.main.example.test',
    home_content: '<p>Main Custom Home</p>',
    compact_home_enabled: false,
    hide_ccs_import_button: false,
    purchase_subscription_enabled: true,
    payment_enabled: true,
    invoice_enabled: true,
    crypto_enabled: true,
    risk_control_enabled: false,
    table_default_page_size: 20,
    table_page_size_options: [10, 20, 50],
    custom_menu_items: [
      {
        id: 'recharge-center',
        label: 'Main Recharge Center',
        icon_svg: '',
        url: 'https://pay.main.example.test/embed',
        visibility: 'user',
        sort_order: 1,
      },
    ],
    custom_endpoints: [],
    linuxdo_oauth_enabled: true,
    wechat_oauth_enabled: true,
    oidc_oauth_enabled: true,
    oidc_oauth_provider_name: 'OIDC',
    github_oauth_enabled: true,
    google_oauth_enabled: true,
    backend_mode_enabled: false,
    version: '2.4.9',
    balance_low_notify_enabled: false,
    account_quota_notify_enabled: false,
    balance_low_notify_threshold: 0,
    channel_monitor_enabled: true,
    available_channels_enabled: true,
    model_plaza_enabled: true,
    model_plaza_require_auth: false,
    affiliate_enabled: true,
    usage_user_ranking_enabled: true,
    site_footer_text: 'Main Footer',
    site_contact_url: 'https://t.me/main_support',
    ...overrides,
  }
}

function createBaseUser(overrides: Partial<User> = {}): User {
  return {
    id: 42,
    username: 'migrated',
    email: 'migrated@example.test',
    role: 'user',
    balance: 25,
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

describe('tenant_profile read-only overlay & rollback', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    localStorage.clear()
    delete (window as { __APP_CONFIG__?: PublicSettings }).__APP_CONFIG__
  })

  afterEach(() => {
    useAuthStore().$dispose()
    delete (window as { __APP_CONFIG__?: PublicSettings }).__APP_CONFIG__
  })

  it('overlays tenant_profile on main host without mutating cachedPublicSettings or window.__APP_CONFIG__, and rolls back on logout', () => {
    // Instantiate appStore BEFORE authStore to verify Pinia state reactivity across initialization order.
    const appStore = useAppStore()
    const mainSettings = createMainPublicSettings()
    ;(window as { __APP_CONFIG__?: PublicSettings }).__APP_CONFIG__ = mainSettings
    appStore.initFromInjectedConfig()

    const cachedSnapshotBefore = JSON.stringify(appStore.cachedPublicSettings)
    const windowSnapshotBefore = JSON.stringify(window.__APP_CONFIG__)

    const authStore = useAuthStore()
    authStore.token = 'jwt-token'
    authStore.user = createBaseUser({
      tenant_isolated: true,
      tenant_profile: {
        site_name: 'Partner Relay',
        site_subtitle: 'Partner Fast API',
        site_logo: 'data:image/png;base64,iVBORw0KGgo=',
        contact_url: 'https://t.me/partner_help',
        footer_text: 'Partner Footer Notice',
        affiliate_enabled: false,
        usage_user_ranking_enabled: false,
        tenant_active: true,
        model_plaza_description: 'Partner Plaza Copy',
        profile_revision: 'rev-1',
      },
    })

    expect(appStore.isSubsite).toBe(false)
    expect(appStore.effectiveSiteName).toBe('Partner Relay')
    expect(appStore.effectiveSiteSubtitle).toBe('Partner Fast API')
    // Must stay inline raster data URL, never mapped to main-host /site-logo!
    expect(appStore.effectiveSiteLogo).toBe('data:image/png;base64,iVBORw0KGgo=')
    expect(appStore.effectiveContactUrl).toBe('https://t.me/partner_help')
    expect(appStore.effectiveFooterText).toBe('Partner Footer Notice')
    expect(appStore.effectiveDocUrl).toBe('')
    expect(appStore.effectiveCustomMenuItems).toEqual([])
    expect(appStore.effectiveAffiliateEnabled).toBe(false)
    expect(appStore.effectiveUsageUserRankingEnabled).toBe(false)
    expect(appStore.effectiveInvoiceEnabled).toBe(true)
    expect(appStore.effectivePurchaseSubscriptionEnabled).toBe(false)
    expect(appStore.effectiveAvailableChannelsEnabled).toBe(false)
    expect(appStore.effectiveTenantActive).toBe(true)
    expect(appStore.effectiveModelPlazaDescription).toBe('Partner Plaza Copy')
    expect(appStore.effectiveContactInfo).toBe('')

    // Feature flag registry must also respect the overlay (while inheriting platform invoice_enabled).
    expect(isFeatureFlagEnabled(FeatureFlags.affiliate)).toBe(false)
    expect(isFeatureFlagEnabled(FeatureFlags.invoice)).toBe(true)
    expect(isFeatureFlagEnabled(FeatureFlags.availableChannels)).toBe(false)

    // Document title uses effective site name and suppresses main custom menu items.
    applyDocumentTitle({
      name: 'CustomPage',
      params: { id: 'recharge-center' },
      meta: { title: 'Custom' },
    })
    expect(document.title).toContain('Partner Relay')
    expect(document.title).not.toContain('Main Platform')
    expect(document.title).not.toContain('Main Recharge Center')

    // Host caches MUST NEVER be mutated.
    expect(JSON.stringify(appStore.cachedPublicSettings)).toBe(cachedSnapshotBefore)
    expect(JSON.stringify(window.__APP_CONFIG__)).toBe(windowSnapshotBefore)

    // Reject SVG logos in tenant_profile as well, and project plain-text contact safely without href.
    authStore.user = {
      ...authStore.user,
      tenant_profile: {
        ...authStore.user.tenant_profile!,
        site_logo: 'data:image/svg+xml;base64,PHN2Zz48L3N2Zz4=',
        contact_url: '微信：partner_wx',
        tenant_active: false,
      },
    }
    expect(appStore.effectiveSiteLogo).toBe('')
    expect(appStore.effectiveContactUrl).toBe('')
    expect(appStore.effectiveContactText).toBe('微信：partner_wx')
    expect(appStore.effectiveContactInfo).toBe('微信：partner_wx')
    expect(appStore.effectiveTenantActive).toBe(false)

    // Logout synchronously rolls every effective getter back to main-site settings.
    authStore.clearAuth()
    expect(appStore.effectiveSiteName).toBe('Main Platform')
    expect(appStore.effectiveSiteSubtitle).toBe('Main Platform Subtitle')
    expect(appStore.effectiveSiteLogo).toBe('https://main.example.test/logo.png')
    expect(appStore.effectiveContactUrl).toBe('https://t.me/main_support')
    expect(appStore.effectiveFooterText).toBe('Main Footer')
    expect(appStore.effectiveDocUrl).toBe('https://docs.main.example.test')
    expect(appStore.effectiveCustomMenuItems).toHaveLength(1)
    expect(appStore.effectiveAffiliateEnabled).toBe(true)
    expect(appStore.effectiveUsageUserRankingEnabled).toBe(true)
    expect(appStore.effectiveInvoiceEnabled).toBe(true)
    expect(appStore.effectivePurchaseSubscriptionEnabled).toBe(true)
    expect(appStore.effectiveAvailableChannelsEnabled).toBe(true)
    expect(appStore.effectiveTenantActive).toBe(true)
    expect(appStore.effectiveContactInfo).toBe('support@main.example.test')
    expect(isFeatureFlagEnabled(FeatureFlags.affiliate)).toBe(true)
    expect(isFeatureFlagEnabled(FeatureFlags.invoice)).toBe(true)
    expect(isFeatureFlagEnabled(FeatureFlags.availableChannels)).toBe(true)
  })

  it('ignores tenant_profile on dedicated isolated hosts and preserves host-level public settings', () => {
    const appStore = useAppStore()
    const authStore = useAuthStore()
    ;(window as { __APP_CONFIG__?: PublicSettings }).__APP_CONFIG__ = createMainPublicSettings({
      tenant_isolated: true,
      site_name: 'Dedicated Partner',
      site_subtitle: 'Dedicated Subtitle',
      site_logo: 'https://partner.example.test/logo.png',
      site_contact_url: 'https://t.me/dedicated',
      site_footer_text: 'Dedicated Footer',
      affiliate_enabled: true,
      usage_user_ranking_enabled: true,
      doc_url: '',
      custom_menu_items: [],
      invoice_enabled: false,
      purchase_subscription_enabled: false,
    })
    appStore.initFromInjectedConfig()

    authStore.token = 'jwt-token'
    authStore.user = createBaseUser({
      tenant_isolated: true,
      // Dedicated hosts omit tenant_profile in production; even if present, host settings win.
      tenant_profile: null,
    })

    expect(appStore.isSubsite).toBe(true)
    expect(appStore.effectiveSiteName).toBe('Dedicated Partner')
    expect(appStore.effectiveSiteSubtitle).toBe('Dedicated Subtitle')
    expect(appStore.effectiveSiteLogo).toBe('https://partner.example.test/logo.png')
    expect(appStore.effectiveContactUrl).toBe('https://t.me/dedicated')
    expect(appStore.effectiveFooterText).toBe('Dedicated Footer')
    expect(appStore.effectiveAffiliateEnabled).toBe(true)
    expect(appStore.effectiveUsageUserRankingEnabled).toBe(true)
    expect(appStore.effectiveInvoiceEnabled).toBe(false)
    expect(appStore.effectiveAvailableChannelsEnabled).toBe(false)

    // When platform enables invoicing, dedicated isolated hosts inherit invoice_enabled cleanly.
    appStore.cachedPublicSettings = {
      ...appStore.cachedPublicSettings!,
      invoice_enabled: true,
    }
    expect(appStore.effectiveInvoiceEnabled).toBe(true)
    expect(isFeatureFlagEnabled(FeatureFlags.invoice)).toBe(true)
  })
})
