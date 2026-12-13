/**
 * Subsite security / OAuth / SMTP error classification & localization.
 *
 * Kept out of the public boot bundle (`api/client.ts` & `utils/apiError.ts` import
 * the neutral `authSecurityErrors.ts` instead). Importing this module registers the
 * subsite-owner admin security error mappings on demand.
 */

import { translateGlobalError } from './ticketErrors'
import {
  ACCOUNT_LOGIN_FORBIDDEN,
  OAUTH_BROKER_REQUIRED,
  OAUTH_CUSTOM_DIRECT_REQUIRED,
  OAUTH_DISABLED,
  domainSecurityMarkerOf,
  domainSecurityMessageKey,
  isLoginForbiddenCode,
  localizeDomainSecurityError,
  localizeDomainSecurityErrorCode,
  registerDomainSecurityErrorCodes,
  type DomainSecurityTranslator,
} from './authSecurityErrors'

export {
  ACCOUNT_LOGIN_FORBIDDEN,
  OAUTH_BROKER_REQUIRED,
  OAUTH_DISABLED,
  OAUTH_CUSTOM_DIRECT_REQUIRED,
}

export const ADMIN_SUBSITE_LOGIN_FORBIDDEN = 'ADMIN_SUBSITE_LOGIN_FORBIDDEN'
export const SUBSITE_MAIN_ACCOUNT_LOGIN_FORBIDDEN = 'SUBSITE_MAIN_ACCOUNT_LOGIN_FORBIDDEN'
export const SUBSITE_CROSS_TENANT_LOGIN_FORBIDDEN = 'SUBSITE_CROSS_TENANT_LOGIN_FORBIDDEN'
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

const SUBSITE_ADMIN_SECURITY_MESSAGE_KEYS: Record<string, string> = {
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

registerDomainSecurityErrorCodes(SUBSITE_ADMIN_SECURITY_MESSAGE_KEYS)

export type SubsiteSecurityTranslator = DomainSecurityTranslator

export function isSubsiteLoginForbiddenCode(code: string | number | undefined | null): boolean {
  return isLoginForbiddenCode(code)
}

export function subsiteSecurityMarkerOf(err: unknown): string {
  return domainSecurityMarkerOf(err)
}

export function subsiteSecurityMessageKey(code: string | number | undefined): string | null {
  return domainSecurityMessageKey(code)
}

export function localizeSubsiteSecurityErrorCode(
  code: string | number | undefined,
  translate?: SubsiteSecurityTranslator,
): string | null {
  return localizeDomainSecurityErrorCode(code, translate)
}

export function localizeSubsiteSecurityError(
  err: unknown,
  translate?: SubsiteSecurityTranslator,
): string | null {
  return localizeDomainSecurityError(err, translate)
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
      const key = 'auth.handoffCallback.errors.handoffFailed'
      if (translate) {
        const text = translate(key)
        if (text && text !== key) return text
      } else {
        const text = translateGlobalError(key)
        if (text) return text
      }
    }
    const localized = localizeDomainSecurityErrorCode(upper, translate)
    if (localized) return localized
  }
  if ((error || '').trim().toLowerCase() === 'login_blocked') {
    return localizeDomainSecurityErrorCode(ACCOUNT_LOGIN_FORBIDDEN, translate)
  }
  return null
}
