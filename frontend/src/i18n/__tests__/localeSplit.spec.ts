import { describe, expect, it } from 'vitest'

import enFull from '../locales/en'
import enCore from '../locales/en/core'
import enAdminLazy from '../locales/en/adminLazy'
import enSubsiteAdminLazy from '../locales/en/subsiteAdminLazy'

import zhFull from '../locales/zh'
import zhCore from '../locales/zh/core'
import zhAdminLazy from '../locales/zh/adminLazy'
import zhSubsiteAdminLazy from '../locales/zh/subsiteAdminLazy'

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

describe('i18n locale bundle split (core + lazy admin/subsiteAdmin)', () => {
  it.each([
    ['zh', zhFull, zhCore, zhAdminLazy, zhSubsiteAdminLazy],
    ['en', enFull, enCore, enAdminLazy, enSubsiteAdminLazy],
  ] as const)(
    '%s: merging core + adminLazy + subsiteAdminLazy matches full locale index 1:1',
    (_locale, full, core, adminLazy, subsiteAdminLazy) => {
      const merged = deepMerge(deepMerge(core, adminLazy), subsiteAdminLazy)
      expect(merged).toEqual(full)
    }
  )

  it.each([
    ['zh', zhCore],
    ['en', enCore],
  ] as const)(
    '%s: core excludes heavy admin-only / subsiteAdmin namespaces while keeping shared user keys',
    (_locale, core: Record<string, any>) => {
      expect(core.subsiteAdmin).toBeUndefined()
      expect(core.accountOps).toBeUndefined()
      expect(core.channelOps).toBeUndefined()
      expect(core.opsCenter).toBeUndefined()
      expect(core.upstreamChannels).toBeUndefined()
      expect(core.admin.accounts).toBeUndefined()
      expect(core.admin.ops).toBeUndefined()
      expect(core.admin.crypto).toBeUndefined()
      expect(core.admin.channels).toBeUndefined()
      expect(core.admin.subsites).toBeUndefined()

      // Shared with regular user views, nav search, and charts
      expect(core.admin.dashboard).toBeDefined()
      expect(core.admin.users).toBeDefined()
      expect(core.admin.groups).toBeDefined()
      expect(core.admin.usage).toBeDefined()
      expect(core.admin.redeem?.userPrefix).toBeTruthy()
      expect(core.admin.settings?.siteTheme?.modes?.dark).toBeTruthy()
    }
  )

  it('resolveRouteLocaleScopes only requests lazy scopes for eligible authenticated roles/routes', () => {
    expect(resolveRouteLocaleScopes('/home', false, false)).toEqual([])
    expect(resolveRouteLocaleScopes('/admin/accounts', false, false)).toEqual([])
    expect(resolveRouteLocaleScopes('/admin/accounts', true, false)).toEqual([])
    expect(resolveRouteLocaleScopes('/dashboard', true, false)).toEqual([])
    expect(resolveRouteLocaleScopes('/dashboard', true, true)).toEqual(['admin'])
    expect(resolveRouteLocaleScopes('/admin/settings', true, true)).toEqual(['admin'])
    expect(resolveRouteLocaleScopes('/subsite-admin', false, false)).toEqual([])
    expect(resolveRouteLocaleScopes('/subsite-admin', true, false)).toEqual(['subsiteAdmin'])
    expect(resolveRouteLocaleScopes('/subsite-admin/domains', true, true)).toEqual(['admin', 'subsiteAdmin'])
    expect(resolveRouteLocaleScopes('/subsite-apply', false, false)).toEqual([])
    expect(resolveRouteLocaleScopes('/subsite-apply', true, false)).toEqual(['subsiteAdmin'])
    expect(resolveRouteLocaleScopes('/admin/subsites', true, true)).toEqual(['admin', 'subsiteAdmin'])
  })

  it.each([
    ['zh', zhCore, zhSubsiteAdminLazy],
    ['en', enCore, enSubsiteAdminLazy],
  ] as const)(
    '%s: every shared user/layout/common key exists in core (and /subsite-apply keys exist in subsiteAdminLazy)',
    (_locale, core: Record<string, any>, subsiteAdminLazy: Record<string, any>) => {
      // Keys used across UserMenu, UsageView, GroupBadge, GroupOptionItem, billingMode
      expect(core.admin?.users?.roles?.user).toBeTruthy()
      expect(core.admin?.users?.columnSettings).toBeTruthy()
      expect(core.admin?.users?.daysRemaining).toBeTruthy()
      expect(core.admin?.users?.expired).toBeTruthy()
      expect(core.admin?.groups?.rateLabel).toBeTruthy()
      expect(core.admin?.usage?.billingModeToken).toBeTruthy()
      expect(core.admin?.settings?.siteTheme?.modes?.dark).toBeTruthy()
      // Keys used by SubsiteApplyView (/subsite-apply loads subsiteAdmin scope)
      expect(subsiteAdminLazy.subsiteAdmin?.status?.active).toBeTruthy()
      expect(subsiteAdminLazy.subsiteAdmin?.errors?.SUBSITE_APPLY_TERMS_CHANGED).toBeTruthy()
    }
  )

  it('merges lazy admin & subsiteAdmin scopes without clobbering core keys even when loaded concurrently', async () => {
    await Promise.all([
      loadLocaleScopes(['admin', 'subsiteAdmin'], 'zh'),
      loadLocaleMessages('zh'),
    ])
    const zhMsg = i18n.global.getLocaleMessage('zh') as Record<string, any>
    expect(zhMsg.nav?.dashboard).toBeTruthy()
    expect(zhMsg.admin?.dashboard?.title).toBeTruthy()
    expect(zhMsg.admin?.settings?.siteTheme?.modes?.dark).toBeTruthy()
    expect(zhMsg.admin?.settings?.site?.title).toBeTruthy()
    expect(zhMsg.admin?.accounts?.title).toBeTruthy()
    expect(zhMsg.subsiteAdmin).toBeDefined()

    // Switching to another locale automatically hydrates active scopes as well
    await loadLocaleMessages('en')
    const enMsg = i18n.global.getLocaleMessage('en') as Record<string, any>
    expect(enMsg.admin?.settings?.siteTheme?.modes?.dark).toBeTruthy()
    expect(enMsg.admin?.settings?.site?.title).toBeTruthy()
    expect(enMsg.subsiteAdmin).toBeDefined()
  })
})
