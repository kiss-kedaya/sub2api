import { describe, expect, it } from 'vitest'

import enFull from '../locales/en'
import enCore from '../locales/en/core'
import enConsoleLazy from '../locales/en/consoleLazy'
import enDocsLazy from '../locales/en/docsLazy'
import enMonitorLazy from '../locales/en/monitorLazy'
import enPartnerNavLazy from '../locales/en/partnerNavLazy'
import enPayoutWithdrawals from '../locales/en/payoutWithdrawals'
import enAdminLazy from '../locales/en/adminLazy'
import enSubsiteAdminLazy from '../locales/en/subsiteAdminLazy'
import enSetup from '../locales/en/setup'

import zhFull from '../locales/zh'
import zhCore from '../locales/zh/core'
import zhConsoleLazy from '../locales/zh/consoleLazy'
import zhDocsLazy from '../locales/zh/docsLazy'
import zhMonitorLazy from '../locales/zh/monitorLazy'
import zhPartnerNavLazy from '../locales/zh/partnerNavLazy'
import zhPayoutWithdrawals from '../locales/zh/payoutWithdrawals'
import zhAdminLazy from '../locales/zh/adminLazy'
import zhSubsiteAdminLazy from '../locales/zh/subsiteAdminLazy'
import zhSetup from '../locales/zh/setup'

import i18n, { loadLocaleMessages, loadLocaleScopes } from '../index'
import { resolveRouteLocaleScopes } from '../scopes'

function deepMerge(target: Record<string, any>, source: Record<string, any>): Record<string, any> {
  const out: Record<string, any> = { ...target }
  for (const [key, value] of Object.entries(source)) {
    if (
      value &&
      typeof value === 'object' &&
      !Array.isArray(value) &&
      out[key] &&
      typeof out[key] === 'object' &&
      !Array.isArray(out[key])
    ) {
      out[key] = deepMerge(out[key], value)
    } else {
      out[key] = value
    }
  }
  return out
}

describe('i18n locale bundle split (core + lazy console/docs/monitor/partnerNav/payout/admin/subsiteAdmin/setup)', () => {
  it.each([
    ['zh', zhFull, [zhCore, zhConsoleLazy, zhDocsLazy, zhMonitorLazy, zhPartnerNavLazy, zhPayoutWithdrawals, zhAdminLazy, zhSubsiteAdminLazy, zhSetup]],
    ['en', enFull, [enCore, enConsoleLazy, enDocsLazy, enMonitorLazy, enPartnerNavLazy, enPayoutWithdrawals, enAdminLazy, enSubsiteAdminLazy, enSetup]],
  ] as const)(
    '%s: merging core + all lazy scopes matches full locale index 1:1',
    (_locale, full, bundles) => {
      const merged = bundles.reduce<Record<string, any>>((acc, part) => deepMerge(acc, part), {})
      expect(merged).toEqual(full)
    }
  )

  it.each([
    ['zh', zhCore],
    ['en', enCore],
  ] as const)(
    '%s: core stays public/boot-only and excludes console, docs, monitor, admin, and subsite namespaces',
    (_locale, core: Record<string, any>) => {
      expect(core.subsiteAdmin).toBeUndefined()
      expect(core.subsiteApply).toBeUndefined()
      expect(core.payoutWithdrawals).toBeUndefined()
      expect(core.partnerAffiliateBanner).toBeUndefined()
      expect(core.dashboard).toBeUndefined()
      expect(core.billing).toBeUndefined()
      expect(core.deposit).toBeUndefined()
      expect(core.invoice).toBeUndefined()
      expect(core.tickets).toBeUndefined()
      expect(core.teams).toBeUndefined()
      expect(core.docs).toBeUndefined()
      expect(core.connectHub).toBeUndefined()
      expect(core.channelMonitorV2).toBeUndefined()
      expect(core.channelMonitorV3).toBeUndefined()
      expect(core.vendorStatus).toBeUndefined()
      expect(core.groupSignals).toBeUndefined()
      expect(core.accountOps).toBeUndefined()
      expect(core.channelOps).toBeUndefined()
      expect(core.opsCenter).toBeUndefined()
      expect(core.upstreamChannels).toBeUndefined()
      expect(core.admin.accounts).toBeUndefined()
      expect(core.admin.dashboard).toBeUndefined()
      expect(core.admin.users).toBeUndefined()
      expect(core.admin.groups).toBeUndefined()
      expect(core.admin.usage).toBeUndefined()
      expect(core.admin.ops).toBeUndefined()
      expect(core.admin.crypto).toBeUndefined()
      expect(core.admin.channels).toBeUndefined()
      expect(core.admin.subsites).toBeUndefined()
      expect(core.nav?.subsiteAdmin).toBeUndefined()
      expect(core.nav?.openSubsite).toBeUndefined()
      expect(core.nav?.subsiteManagement).toBeUndefined()
      expect(core.setup).toBeUndefined()
      expect(core.adminCompliance).toBeUndefined()
      expect(core.legal?.adminCompliance).toBeUndefined()
      expect(core.auth?.errors?.SUBSITE_CROSS_TENANT_LOGIN_FORBIDDEN).toBeUndefined()
      expect(core.auth?.errors?.ADMIN_SUBSITE_LOGIN_FORBIDDEN).toBeUndefined()

      // Boot/public essentials remain in core
      expect(core.home?.login).toBeTruthy()
      expect(core.auth?.signIn).toBeTruthy()
      expect(core.common?.loading).toBeTruthy()
      expect(core.errors?.pageNotFound).toBeTruthy()
      expect(core.profile?.totp?.enterCode).toBeTruthy()
      expect(core.profile?.authBindings?.bindSuccess).toBeTruthy()
      expect(core.admin.redeem?.userPrefix).toBeTruthy()
      expect(core.admin.settings?.siteTheme?.modes?.dark).toBeTruthy()
    }
  )

  it('zh core contains zero subsite terminology (white-label public boot)', () => {
    expect(JSON.stringify(zhCore)).not.toContain('分站')
  })

  it('resolveRouteLocaleScopes keeps anonymous landing/auth clean and loads scoped bundles on demand', () => {
    expect(resolveRouteLocaleScopes('/home', false, false)).toEqual([])
    expect(resolveRouteLocaleScopes('/login', false, false)).toEqual([])
    expect(resolveRouteLocaleScopes('/register', false, false)).toEqual([])
    expect(resolveRouteLocaleScopes('/legal/privacy', false, false)).toEqual([])
    expect(resolveRouteLocaleScopes('/admin/accounts', false, false)).toEqual([])
    expect(resolveRouteLocaleScopes('/subsite-admin', false, false)).toEqual([])
    expect(resolveRouteLocaleScopes('/subsite-apply', false, false)).toEqual([])

    // Public specialized routes load only what they need
    expect(resolveRouteLocaleScopes('/docs', false, false)).toEqual(['docs'])
    expect(resolveRouteLocaleScopes('/agent-setup/claude', false, false)).toEqual(['docs'])
    expect(resolveRouteLocaleScopes('/setup', false, false)).toEqual(['setup'])
    expect(resolveRouteLocaleScopes('/setup', false, false, true)).toEqual([])
    expect(resolveRouteLocaleScopes('/legal/admin-compliance', false, false)).toEqual(['admin'])
    expect(resolveRouteLocaleScopes('/legal/admin-compliance', false, false, true)).toEqual([])
    expect(resolveRouteLocaleScopes('/payment/result', false, false)).toEqual(['console'])
    expect(resolveRouteLocaleScopes('/teams/invite/tok', false, false)).toEqual(['console'])
    expect(resolveRouteLocaleScopes('/model-plaza', false, false)).toEqual(['console'])

    // Authenticated regular user routes
    expect(resolveRouteLocaleScopes('/billing', true, false)).toEqual(['console', 'docs', 'partnerNav'])
    expect(resolveRouteLocaleScopes('/docs', true, false)).toEqual(['console', 'docs', 'monitor', 'partnerNav'])
    expect(resolveRouteLocaleScopes('/tickets', true, false)).toEqual(['console', 'docs', 'monitor', 'partnerNav'])
    expect(resolveRouteLocaleScopes('/dashboard', true, false)).toEqual(['console', 'docs', 'monitor', 'partnerNav'])
    expect(resolveRouteLocaleScopes('/monitor', true, false)).toEqual(['console', 'docs', 'monitor', 'partnerNav'])
    expect(resolveRouteLocaleScopes('/admin/accounts', true, false)).toEqual(['console', 'docs', 'monitor', 'partnerNav'])
    // /affiliate includes 'payout' scope so withdrawal tab strings are ready on initial visit
    expect(resolveRouteLocaleScopes('/affiliate', true, false)).toEqual(['console', 'docs', 'partnerNav', 'payout'])
    expect(resolveRouteLocaleScopes('/subsite-admin', true, false)).toEqual(['console', 'docs', 'monitor', 'partnerNav', 'payout', 'subsiteAdmin'])
    expect(resolveRouteLocaleScopes('/subsite-apply', true, false)).toEqual(['console', 'docs', 'partnerNav', 'subsiteAdmin'])

    // Authenticated admin routes
    expect(resolveRouteLocaleScopes('/dashboard', true, true)).toEqual(['console', 'docs', 'monitor', 'partnerNav', 'admin'])
    expect(resolveRouteLocaleScopes('/admin/settings', true, true)).toEqual(['console', 'docs', 'monitor', 'partnerNav', 'admin'])
    expect(resolveRouteLocaleScopes('/subsite-admin/domains', true, true)).toEqual(['console', 'docs', 'monitor', 'partnerNav', 'admin', 'payout', 'subsiteAdmin'])
    expect(resolveRouteLocaleScopes('/admin/subsites', true, true)).toEqual(['console', 'docs', 'monitor', 'partnerNav', 'admin', 'payout', 'subsiteAdmin'])
    expect(resolveRouteLocaleScopes('/admin/affiliates/withdrawals', true, true)).toEqual(['console', 'docs', 'monitor', 'partnerNav', 'admin', 'payout'])

    // Subsite tenant isolation: never load partnerNav, payout, admin, or subsiteAdmin
    expect(resolveRouteLocaleScopes('/dashboard', true, false, true)).toEqual(['console', 'docs', 'monitor'])
    expect(resolveRouteLocaleScopes('/affiliate', true, false, true)).toEqual(['console', 'docs'])
    expect(resolveRouteLocaleScopes('/subsite-admin', true, false, true)).toEqual(['console', 'docs', 'monitor'])
    expect(resolveRouteLocaleScopes('/dashboard', true, true, true)).toEqual(['console', 'docs', 'monitor'])
  })

  it.each([
    ['zh', zhCore, zhConsoleLazy, zhSubsiteAdminLazy],
    ['en', enCore, enConsoleLazy, enSubsiteAdminLazy],
  ] as const)(
    '%s: every shared console/user key exists in consoleLazy and /subsite-apply keys exist in subsiteAdminLazy',
    (_locale, core: Record<string, any>, consoleLazy: Record<string, any>, subsiteAdminLazy: Record<string, any>) => {
      expect(core.admin?.settings?.siteTheme?.modes?.dark).toBeTruthy()
      expect(consoleLazy.admin?.users?.roles?.user).toBeTruthy()
      expect(consoleLazy.admin?.users?.columnSettings).toBeTruthy()
      expect(consoleLazy.admin?.users?.daysRemaining).toBeTruthy()
      expect(consoleLazy.admin?.users?.expired).toBeTruthy()
      expect(consoleLazy.admin?.groups?.rateLabel).toBeTruthy()
      expect(consoleLazy.admin?.usage?.billingModeToken).toBeTruthy()
      expect(consoleLazy.admin?.backup).toBeUndefined()
      expect(subsiteAdminLazy.admin?.accounts?.groupAutoPriority?.modalTitle).toBeTruthy()
      expect(subsiteAdminLazy.admin?.accounts?.hasUpstreamBalanceOnly).toBeTruthy()
      expect(consoleLazy.onboarding?.admin).toBeUndefined()
      // Keys used by SubsiteApplyView (/subsite-apply loads subsiteAdmin scope)
      expect(subsiteAdminLazy.subsiteApply?.title).toBeTruthy()
      expect(subsiteAdminLazy.subsiteAdmin?.status?.active).toBeTruthy()
      expect(subsiteAdminLazy.subsiteAdmin?.errors?.SUBSITE_APPLY_TERMS_CHANGED).toBeTruthy()
    }
  )

  it('merges lazy scopes without clobbering core keys even when loaded concurrently', async () => {
    await Promise.all([
      loadLocaleScopes(['console', 'docs', 'monitor', 'partnerNav', 'payout', 'admin', 'subsiteAdmin'], 'zh'),
      loadLocaleMessages('zh'),
    ])
    const zhMsg = i18n.global.getLocaleMessage('zh') as Record<string, any>
    expect(zhMsg.nav?.dashboard).toBeTruthy()
    expect(zhMsg.nav?.subsiteAdmin).toBeTruthy()
    expect(zhMsg.payoutWithdrawals?.applyButton).toBeTruthy()
    expect(zhMsg.partnerAffiliateBanner?.title).toBeTruthy()
    expect(zhMsg.docs?.title).toBeTruthy()
    expect(zhMsg.connectHub?.title).toBeTruthy()
    expect(zhMsg.channelMonitorV2).toBeDefined()
    expect(zhMsg.admin?.dashboard?.title).toBeTruthy()
    expect(zhMsg.admin?.settings?.siteTheme?.modes?.dark).toBeTruthy()
    expect(zhMsg.admin?.settings?.site?.title).toBeTruthy()
    expect(zhMsg.admin?.accounts?.title).toBeTruthy()
    expect(zhMsg.subsiteAdmin).toBeDefined()
    expect(zhMsg.subsiteApply?.title).toBeTruthy()

    // Switching to another locale automatically hydrates active scopes as well
    await loadLocaleMessages('en')
    const enMsg = i18n.global.getLocaleMessage('en') as Record<string, any>
    expect(enMsg.admin?.settings?.siteTheme?.modes?.dark).toBeTruthy()
    expect(enMsg.admin?.settings?.site?.title).toBeTruthy()
    expect(enMsg.subsiteAdmin).toBeDefined()
    expect(enMsg.subsiteApply?.title).toBeTruthy()
  })
})
