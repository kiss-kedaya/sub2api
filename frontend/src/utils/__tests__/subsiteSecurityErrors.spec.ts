import { describe, expect, it } from 'vitest'
import enCommon from '@/i18n/locales/en/common'
import zhCommon from '@/i18n/locales/zh/common'
import enSubsiteAdmin from '@/i18n/locales/en/subsiteAdmin'
import zhSubsiteAdmin from '@/i18n/locales/zh/subsiteAdmin'
import { extractI18nErrorMessage, registerGlobalErrorTranslator } from '@/utils/apiError'
import {
  localizeSubsiteSecurityError,
  resolveOAuthFragmentSecurityError,
} from '@/utils/subsiteSecurityErrors'

function lookupKey(dict: Record<string, any>, key: string): string | undefined {
  const parts = key.split('.')
  let cur: unknown = dict
  for (const part of parts) {
    if (!cur || typeof cur !== 'object') return undefined
    cur = (cur as Record<string, unknown>)[part]
  }
  return typeof cur === 'string' ? cur : undefined
}

describe('subsiteSecurityErrors localization', () => {
  const requiredCodes = [
    'ADMIN_SUBSITE_LOGIN_FORBIDDEN',
    'SUBSITE_MAIN_ACCOUNT_LOGIN_FORBIDDEN',
    'SUBSITE_CROSS_TENANT_LOGIN_FORBIDDEN',
    'OAUTH_BROKER_REQUIRED',
    'OAUTH_DISABLED',
    'SUBSITE_SECURITY_ADMIN_DISABLED',
    'SUBSITE_SMTP_PASSWORD_REQUIRED',
    'SMTP_HEADER_INJECTION_REJECTED',
    'SMTP_TARGET_BLOCKED',
  ] as const

  it.each(requiredCodes)('provides zh and en translations for %s across auth and subsiteAdmin namespaces', (code) => {
    expect((enCommon.auth.errors as Record<string, string>)[code]).toBeTruthy()
    expect((zhCommon.auth.errors as Record<string, string>)[code]).toBeTruthy()
    expect((enSubsiteAdmin.errors as Record<string, string>)[code]).toBeTruthy()
    expect((zhSubsiteAdmin.errors as Record<string, string>)[code]).toBeTruthy()

    const enT = (key: string) =>
      lookupKey({ auth: enCommon.auth, subsiteAdmin: enSubsiteAdmin }, key) ?? key
    const zhT = (key: string) =>
      lookupKey({ auth: zhCommon.auth, subsiteAdmin: zhSubsiteAdmin }, key) ?? key

    const err = { status: 403, reason: code, message: 'raw backend text' }
    expect(extractI18nErrorMessage(err, enT, 'auth.errors', 'fallback')).toBe(
      (enCommon.auth.errors as Record<string, string>)[code],
    )
    expect(extractI18nErrorMessage(err, zhT, 'subsiteAdmin.errors', 'fallback')).toBe(
      (zhSubsiteAdmin.errors as Record<string, string>)[code],
    )
  })

  it('localizes via global translator and OAuth fragment errors', () => {
    registerGlobalErrorTranslator((key) =>
      lookupKey({ auth: zhCommon.auth, subsiteAdmin: zhSubsiteAdmin }, key),
    )
    try {
      expect(localizeSubsiteSecurityError({ reason: 'SMTP_TARGET_BLOCKED' })).toBe(
        zhSubsiteAdmin.errors.SMTP_TARGET_BLOCKED,
      )
      expect(
        resolveOAuthFragmentSecurityError('login_blocked', 'ADMIN_SUBSITE_LOGIN_FORBIDDEN'),
      ).toBe(zhCommon.auth.errors.ADMIN_SUBSITE_LOGIN_FORBIDDEN)
      expect(
        resolveOAuthFragmentSecurityError('login_blocked', 'SUBSITE_MAIN_ACCOUNT_LOGIN_FORBIDDEN'),
      ).toBe(zhCommon.auth.errors.SUBSITE_MAIN_ACCOUNT_LOGIN_FORBIDDEN)
      expect(
        resolveOAuthFragmentSecurityError('login_blocked', 'SUBSITE_CROSS_TENANT_LOGIN_FORBIDDEN'),
      ).toBe(zhCommon.auth.errors.SUBSITE_CROSS_TENANT_LOGIN_FORBIDDEN)
      expect(resolveOAuthFragmentSecurityError('login_blocked', '')).toBe(
        zhCommon.auth.errors.ADMIN_SUBSITE_LOGIN_FORBIDDEN,
      )
      expect(resolveOAuthFragmentSecurityError('OAUTH_DISABLED', '')).toBe(
        zhCommon.auth.errors.OAUTH_DISABLED,
      )
    } finally {
      registerGlobalErrorTranslator(null)
    }
  })
})
