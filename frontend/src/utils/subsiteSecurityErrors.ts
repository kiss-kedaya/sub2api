/**
 * Pure subsite security / OAuth / SMTP error classification & localization.
 *
 * Kept dependency-free (mirroring `passkeyErrors.ts` and `ticketErrors.ts`) so
 * `src/api/client.ts` and `src/utils/apiError.ts` can localize errors without
 * circular imports or breaking lightweight Vitest specs.
 */

import { translateGlobalError } from './ticketErrors'

export const ACCOUNT_LOGIN_FORBIDDEN = 'ACCOUNT_LOGIN_FORBIDDEN'
export const ADMIN_SUBSITE_LOGIN_FORBIDDEN = 'ADMIN_SUBSITE_LOGIN_FORBIDDEN'
export const SUBSITE_MAIN_ACCOUNT_LOGIN_FORBIDDEN = 'SUBSITE_MAIN_ACCOUNT_LOGIN_FORBIDDEN'
export const SUBSITE_CROSS_TENANT_LOGIN_FORBIDDEN = 'SUBSITE_CROSS_TENANT_LOGIN_FORBIDDEN'
export const OAUTH_BROKER_REQUIRED = 'OAUTH_BROKER_REQUIRED'
export const OAUTH_DISABLED = 'OAUTH_DISABLED'
export const OAUTH_CUSTOM_DIRECT_REQUIRED = 'OAUTH_CUSTOM_DIRECT_REQUIRED'
export const SUBSITE_SECURITY_ADMIN_DISABLED = 'SUBSITE_SECURITY_ADMIN_DISABLED'
export const SUBSITE_SMTP_PASSWORD_REQUIRED = 'SUBSITE_SMTP_PASSWORD_REQUIRED'
export const SMTP_HEADER_INJECTION_REJECTED = 'SMTP_HEADER_INJECTION_REJECTED'
export const SMTP_TARGET_BLOCKED = 'SMTP_TARGET_BLOCKED'
export const SUBSITE_SMTP_HOST_INVALID = 'SUBSITE_SMTP_HOST_INVALID'
export const SUBSITE_CAPTCHA_CONFIG_INVALID = 'SUBSITE_CAPTCHA_CONFIG_INVALID'
export const SUBSITE_OAUTH_CONFIG_INVALID = 'SUBSITE_OAUTH_CONFIG_INVALID'
export const SUBSITE_SECURITY_INVALID_SCOPE = 'SUBSITE_SECURITY_INVALID_SCOPE'
export const SUBSITE_SECURITY_REASON_REQUIRED = 'SUBSITE_SECURITY_REASON_REQUIRED'

export const SUBSITE_LOGIN_FORBIDDEN_CODES: ReadonlySet<string> = new Set([
  ACCOUNT_LOGIN_FORBIDDEN,
  ADMIN_SUBSITE_LOGIN_FORBIDDEN,
  SUBSITE_MAIN_ACCOUNT_LOGIN_FORBIDDEN,
  SUBSITE_CROSS_TENANT_LOGIN_FORBIDDEN,
])

export function isSubsiteLoginForbiddenCode(code: string | number | undefined | null): boolean {
  if (code == null) return false
  return SUBSITE_LOGIN_FORBIDDEN_CODES.has(String(code).trim().toUpperCase())
}

const SUBSITE_SECURITY_MESSAGE_KEYS: Record<string, string> = {
  [ACCOUNT_LOGIN_FORBIDDEN]: 'auth.errors.ADMIN_SUBSITE_LOGIN_FORBIDDEN',
  [ADMIN_SUBSITE_LOGIN_FORBIDDEN]: 'auth.errors.ADMIN_SUBSITE_LOGIN_FORBIDDEN',
  [SUBSITE_MAIN_ACCOUNT_LOGIN_FORBIDDEN]: 'auth.errors.SUBSITE_MAIN_ACCOUNT_LOGIN_FORBIDDEN',
  [SUBSITE_CROSS_TENANT_LOGIN_FORBIDDEN]: 'auth.errors.SUBSITE_CROSS_TENANT_LOGIN_FORBIDDEN',
  [OAUTH_BROKER_REQUIRED]: 'auth.errors.OAUTH_BROKER_REQUIRED',
  [OAUTH_DISABLED]: 'auth.errors.OAUTH_DISABLED',
  [OAUTH_CUSTOM_DIRECT_REQUIRED]: 'auth.errors.OAUTH_CUSTOM_DIRECT_REQUIRED',
  [SUBSITE_SECURITY_ADMIN_DISABLED]: 'subsiteAdmin.errors.SUBSITE_SECURITY_ADMIN_DISABLED',
  [SUBSITE_SMTP_PASSWORD_REQUIRED]: 'subsiteAdmin.errors.SUBSITE_SMTP_PASSWORD_REQUIRED',
  [SMTP_HEADER_INJECTION_REJECTED]: 'subsiteAdmin.errors.SMTP_HEADER_INJECTION_REJECTED',
  [SMTP_TARGET_BLOCKED]: 'subsiteAdmin.errors.SMTP_TARGET_BLOCKED',
  [SUBSITE_SMTP_HOST_INVALID]: 'subsiteAdmin.errors.SUBSITE_SMTP_HOST_INVALID',
  [SUBSITE_CAPTCHA_CONFIG_INVALID]: 'subsiteAdmin.errors.SUBSITE_CAPTCHA_CONFIG_INVALID',
  [SUBSITE_OAUTH_CONFIG_INVALID]: 'subsiteAdmin.errors.SUBSITE_OAUTH_CONFIG_INVALID',
  [SUBSITE_SECURITY_INVALID_SCOPE]: 'subsiteAdmin.errors.SUBSITE_SECURITY_INVALID_SCOPE',
  [SUBSITE_SECURITY_REASON_REQUIRED]: 'subsiteAdmin.errors.SUBSITE_SECURITY_REASON_REQUIRED',
}

export type SubsiteSecurityTranslator = (key: string) => string | undefined

interface SubsiteSecurityErrorShape {
  code?: string | number
  reason?: string
  response?: {
    data?: {
      code?: string | number
      reason?: string
    }
  }
}

export function subsiteSecurityMarkerOf(err: unknown): string {
  if (!err || typeof err !== 'object') return ''
  const e = err as SubsiteSecurityErrorShape
  const candidates = [
    e.reason,
    e.response?.data?.reason,
    e.code,
    e.response?.data?.code,
  ]
  for (const candidate of candidates) {
    if (typeof candidate === 'string') {
      const normalized = candidate.trim().toUpperCase()
      if (Object.prototype.hasOwnProperty.call(SUBSITE_SECURITY_MESSAGE_KEYS, normalized)) {
        return normalized
      }
    }
  }
  return ''
}

export function subsiteSecurityMessageKey(code: string | number | undefined): string | null {
  if (code == null) return null
  const normalized = String(code).trim().toUpperCase()
  return SUBSITE_SECURITY_MESSAGE_KEYS[normalized] ?? null
}

export function localizeSubsiteSecurityErrorCode(
  code: string | number | undefined,
  translate?: SubsiteSecurityTranslator,
): string | null {
  const key = subsiteSecurityMessageKey(code)
  if (!key) return null
  if (translate) {
    try {
      const text = translate(key)
      return typeof text === 'string' && text && text !== key ? text : null
    } catch {
      return null
    }
  }
  return translateGlobalError(key)
}

export function localizeSubsiteSecurityError(
  err: unknown,
  translate?: SubsiteSecurityTranslator,
): string | null {
  const marker = subsiteSecurityMarkerOf(err)
  if (!marker) return null
  return localizeSubsiteSecurityErrorCode(marker, translate)
}

/**
 * Localizes OAuth callback URL-fragment error codes / descriptions (e.g.
 * `#error=login_blocked&error_description=ADMIN_SUBSITE_LOGIN_FORBIDDEN`).
 */
export function resolveOAuthFragmentSecurityError(
  error: string | null | undefined,
  errorDesc: string | null | undefined,
  translate?: SubsiteSecurityTranslator,
): string | null {
  const candidates = [errorDesc, error]
  for (const raw of candidates) {
    const trimmed = (raw || '').trim()
    if (!trimmed) continue
    const upper = trimmed.toUpperCase()
    if (upper === 'SUBSITE_DOMAIN_MISMATCH' || upper === 'OAUTH_DOMAIN_MISMATCH' || upper === 'OAUTH_HANDOFF_FAILED') {
      const key = 'auth.subsiteCallback.errors.handoffFailed'
      if (translate) {
        const text = translate(key)
        if (text && text !== key) return text
      } else {
        const text = translateGlobalError(key)
        if (text) return text
      }
    }
    const localized = localizeSubsiteSecurityErrorCode(upper, translate)
    if (localized) return localized
  }
  if ((error || '').trim().toLowerCase() === 'login_blocked') {
    return localizeSubsiteSecurityErrorCode(ADMIN_SUBSITE_LOGIN_FORBIDDEN, translate)
  }
  return null
}
