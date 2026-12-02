import { describe, expect, it } from 'vitest'
import zhCommon from '@/i18n/locales/zh/common'
import enCommon from '@/i18n/locales/en/common'
import zhDashboard from '@/i18n/locales/zh/dashboard'
import enDashboard from '@/i18n/locales/en/dashboard'

function flattenStrings(obj: unknown, prefix = ''): Array<[string, string]> {
  if (typeof obj === 'string') return [[prefix, obj]]
  if (!obj || typeof obj !== 'object' || Array.isArray(obj)) return []
  return Object.entries(obj as Record<string, unknown>).flatMap(([k, v]) =>
    flattenStrings(v, prefix ? `${prefix}.${k}` : k),
  )
}

const ZH_FORBIDDEN = /分站|主站|站长|自营|可达鸭|kedaya/i
const EN_FORBIDDEN = /\bsubsite\b|\bmain[- ]site\b|\bself[- ]operated\b|owner transfers?|kedaya/i

describe('end-user subsite white-label i18n guard', () => {
  it('never leaks reseller/subsite/main-site terminology in zh end-user copy', () => {
    const endUserSections: Array<[string, unknown]> = [
      ['common.subsiteBonusBalance', zhCommon.common.subsiteBonusBalance],
      ['auth.errors.ADMIN_SUBSITE_LOGIN_FORBIDDEN', zhCommon.auth.errors.ADMIN_SUBSITE_LOGIN_FORBIDDEN],
      ['auth.errors.SUBSITE_MAIN_ACCOUNT_LOGIN_FORBIDDEN', zhCommon.auth.errors.SUBSITE_MAIN_ACCOUNT_LOGIN_FORBIDDEN],
      ['auth.errors.SUBSITE_CROSS_TENANT_LOGIN_FORBIDDEN', zhCommon.auth.errors.SUBSITE_CROSS_TENANT_LOGIN_FORBIDDEN],
      ['auth.errors.OAUTH_BROKER_REQUIRED', zhCommon.auth.errors.OAUTH_BROKER_REQUIRED],
      ['auth.errors.OAUTH_CUSTOM_DIRECT_REQUIRED', zhCommon.auth.errors.OAUTH_CUSTOM_DIRECT_REQUIRED],
      ['auth.subsiteCallback', zhCommon.auth.subsiteCallback],
      ['dashboard.subsiteBonus', zhDashboard.dashboard.subsiteBonus],
      ['keys', zhDashboard.keys],
      ['availableChannels', zhDashboard.availableChannels],
      ['affiliate.tips', zhDashboard.affiliate.tips],
      ['redeem', zhDashboard.redeem],
      ['profile.authBindings', zhDashboard.profile.authBindings],
    ]

    for (const [section, value] of endUserSections) {
      for (const [path, text] of flattenStrings(value, section)) {
        expect(text, `zh key "${path}" leaked forbidden term`).not.toMatch(ZH_FORBIDDEN)
      }
    }
  })

  it('never leaks reseller/subsite/main-site terminology in en end-user copy', () => {
    const endUserSections: Array<[string, unknown]> = [
      ['common.subsiteBonusBalance', enCommon.common.subsiteBonusBalance],
      ['auth.errors.ADMIN_SUBSITE_LOGIN_FORBIDDEN', enCommon.auth.errors.ADMIN_SUBSITE_LOGIN_FORBIDDEN],
      ['auth.errors.SUBSITE_MAIN_ACCOUNT_LOGIN_FORBIDDEN', enCommon.auth.errors.SUBSITE_MAIN_ACCOUNT_LOGIN_FORBIDDEN],
      ['auth.errors.SUBSITE_CROSS_TENANT_LOGIN_FORBIDDEN', enCommon.auth.errors.SUBSITE_CROSS_TENANT_LOGIN_FORBIDDEN],
      ['auth.errors.OAUTH_BROKER_REQUIRED', enCommon.auth.errors.OAUTH_BROKER_REQUIRED],
      ['auth.errors.OAUTH_CUSTOM_DIRECT_REQUIRED', enCommon.auth.errors.OAUTH_CUSTOM_DIRECT_REQUIRED],
      ['auth.subsiteCallback', enCommon.auth.subsiteCallback],
      ['dashboard.subsiteBonus', enDashboard.dashboard.subsiteBonus],
      ['keys', enDashboard.keys],
      ['availableChannels', enDashboard.availableChannels],
      ['affiliate.tips', enDashboard.affiliate.tips],
      ['redeem', enDashboard.redeem],
      ['profile.authBindings', enDashboard.profile.authBindings],
    ]

    for (const [section, value] of endUserSections) {
      for (const [path, text] of flattenStrings(value, section)) {
        expect(text, `en key "${path}" leaked forbidden term`).not.toMatch(EN_FORBIDDEN)
      }
    }
  })
})
