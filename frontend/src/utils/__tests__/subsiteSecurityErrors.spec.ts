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
  const loginForbiddenCodes = [
    'ACCOUNT_LOGIN_FORBIDDEN',
    'ADMIN_SUBSITE_LOGIN_FORBIDDEN',
    'SUBSITE_MAIN_ACCOUNT_LOGIN_FORBIDDEN',
    'SUBSITE_CROSS_TENANT_LOGIN_FORBIDDEN',
  ] as const

  const publicOAuthCodes = [
    'OAUTH_BROKER_REQUIRED',
    'OAUTH_DISABLED',
  ] as const

  const subsiteAdminCodes = [
    'SUBSITE_SECURITY_ADMIN_DISABLED',
    'SUBSITE_SMTP_PASSWORD_REQUIRED',
    'SMTP_HEADER_INJECTION_REJECTED',
    'SMTP_TARGET_BLOCKED',
  ] as const

  it.each(loginForbiddenCodes)('maps %s to neutral INVALID_CREDENTIALS without exposing multi-site hints in commonPublic', (code) => {
    expect((enCommon.auth.errors as Record<string, string>)[code]).toBeUndefined()
    expect((zhCommon.auth.errors as Record<string, string>)[code]).toBeUndefined()

    const enT = (key: string) =>
      lookupKey({ auth: enCommon.auth, subsiteAdmin: enSubsiteAdmin }, key) ?? key
    const zhT = (key: string) =>
      lookupKey({ auth: zhCommon.auth, subsiteAdmin: zhSubsiteAdmin }, key) ?? key

    const err = { status: 403, reason: code, message: 'raw backend text' }
    expect(extractI18nErrorMessage(err, enT, 'auth.errors', 'fallback')).toBe(
      enCommon.auth.errors.INVALID_CREDENTIALS,
    )
    expect(extractI18nErrorMessage(err, zhT, 'auth.errors', 'fallback')).toBe(
      zhCommon.auth.errors.INVALID_CREDENTIALS,
    )
  })

  it.each(publicOAuthCodes)('provides zh and en translations for public OAuth code %s', (code) => {
    expect((enCommon.auth.errors as Record<string, string>)[code]).toBeTruthy()
    expect((zhCommon.auth.errors as Record<string, string>)[code]).toBeTruthy()

    const enT = (key: string) =>
      lookupKey({ auth: enCommon.auth, subsiteAdmin: enSubsiteAdmin }, key) ?? key
    const err = { status: 400, reason: code, message: 'raw backend text' }
    expect(extractI18nErrorMessage(err, enT, 'auth.errors', 'fallback')).toBe(
      (enCommon.auth.errors as Record<string, string>)[code],
    )
  })

  it.each(subsiteAdminCodes)('keeps %s strictly inside subsiteAdmin.errors and out of public auth.errors', (code) => {
    expect((enCommon.auth.errors as Record<string, string>)[code]).toBeUndefined()
    expect((zhCommon.auth.errors as Record<string, string>)[code]).toBeUndefined()
    expect((enSubsiteAdmin.errors as Record<string, string>)[code]).toBeTruthy()
    expect((zhSubsiteAdmin.errors as Record<string, string>)[code]).toBeTruthy()

    const zhT = (key: string) =>
      lookupKey({ auth: zhCommon.auth, subsiteAdmin: zhSubsiteAdmin }, key) ?? key
    const err = { status: 403, reason: code, message: 'raw backend text' }
    expect(extractI18nErrorMessage(err, zhT, 'subsiteAdmin.errors', 'fallback')).toBe(
      (zhSubsiteAdmin.errors as Record<string, string>)[code],
    )
  })

  it('localizes via global translator and OAuth fragment errors using neutral login-forbidden copy', () => {
    registerGlobalErrorTranslator((key) =>
      lookupKey({ auth: zhCommon.auth, subsiteAdmin: zhSubsiteAdmin }, key),
    )
    try {
      expect(localizeSubsiteSecurityError({ reason: 'SMTP_TARGET_BLOCKED' })).toBe(
        zhSubsiteAdmin.errors.SMTP_TARGET_BLOCKED,
      )
      expect(
        resolveOAuthFragmentSecurityError('login_blocked', 'ADMIN_SUBSITE_LOGIN_FORBIDDEN'),
      ).toBe(zhCommon.auth.errors.INVALID_CREDENTIALS)
      expect(
        resolveOAuthFragmentSecurityError('login_blocked', 'SUBSITE_MAIN_ACCOUNT_LOGIN_FORBIDDEN'),
      ).toBe(zhCommon.auth.errors.INVALID_CREDENTIALS)
      expect(
        resolveOAuthFragmentSecurityError('login_blocked', 'SUBSITE_CROSS_TENANT_LOGIN_FORBIDDEN'),
      ).toBe(zhCommon.auth.errors.INVALID_CREDENTIALS)
      expect(resolveOAuthFragmentSecurityError('login_blocked', '')).toBe(
        zhCommon.auth.errors.INVALID_CREDENTIALS,
      )
      expect(resolveOAuthFragmentSecurityError('OAUTH_DISABLED', '')).toBe(
        zhCommon.auth.errors.OAUTH_DISABLED,
      )
      expect(resolveOAuthFragmentSecurityError('OAUTH_HANDOFF_FAILED', '')).toBe(
        zhCommon.auth.handoffCallback.errors.handoffFailed,
      )
    } finally {
      registerGlobalErrorTranslator(null)
    }
  })
})
