/**
 * Boot-safe authentication / OAuth domain security error classification & localization.
 *
 * Kept dependency-free and free of admin/multi-tenant string literals so `api/client.ts`,
 * `api/tokenRefresh.ts`, and `utils/apiError.ts` never leak internal error codes into
 * the public boot bundle. Feature-scoped modules (e.g. `subsiteAdmin.ts`) register
 * additional domain error mappings on demand via `registerDomainSecurityErrorCodes`.
 */

import { translateGlobalError } from './ticketErrors'

export const ACCOUNT_LOGIN_FORBIDDEN = 'ACCOUNT_LOGIN_FORBIDDEN'
export const OAUTH_BROKER_REQUIRED = 'OAUTH_BROKER_REQUIRED'
export const OAUTH_DISABLED = 'OAUTH_DISABLED'
export const OAUTH_CUSTOM_DIRECT_REQUIRED = 'OAUTH_CUSTOM_DIRECT_REQUIRED'

const domainSecurityMessageKeys: Record<string, string> = {
  [ACCOUNT_LOGIN_FORBIDDEN]: 'auth.errors.INVALID_CREDENTIALS',
  [OAUTH_BROKER_REQUIRED]: 'auth.errors.OAUTH_BROKER_REQUIRED',
  [OAUTH_DISABLED]: 'auth.errors.OAUTH_DISABLED',
  [OAUTH_CUSTOM_DIRECT_REQUIRED]: 'auth.errors.OAUTH_CUSTOM_DIRECT_REQUIRED',
}

export function registerDomainSecurityErrorCodes(entries: Record<string, string>): void {
  for (const [code, key] of Object.entries(entries)) {
    domainSecurityMessageKeys[code.trim().toUpperCase()] = key
  }
}

export function isLoginForbiddenCode(code: string | number | undefined | null): boolean {
  if (code == null) return false
  const normalized = String(code).trim().toUpperCase()
  return normalized === ACCOUNT_LOGIN_FORBIDDEN || normalized.endsWith('_LOGIN_FORBIDDEN')
}

export type DomainSecurityTranslator = (key: string) => string | undefined

interface DomainSecurityErrorShape {
  code?: string | number
  reason?: string
  response?: {
    data?: {
      code?: string | number
      reason?: string
    }
  }
}

export function domainSecurityMessageKey(code: string | number | undefined): string | null {
  if (code == null) return null
  const normalized = String(code).trim().toUpperCase()
  if (!normalized) return null
  if (isLoginForbiddenCode(normalized)) return 'auth.errors.INVALID_CREDENTIALS'
  return Object.prototype.hasOwnProperty.call(domainSecurityMessageKeys, normalized)
    ? domainSecurityMessageKeys[normalized]
    : null
}

export function domainSecurityMarkerOf(err: unknown): string {
  if (!err || typeof err !== 'object') return ''
  const e = err as DomainSecurityErrorShape
  const candidates = [
    e.reason,
    e.response?.data?.reason,
    e.code,
    e.response?.data?.code,
  ]
  for (const candidate of candidates) {
    if (typeof candidate === 'string') {
      const normalized = candidate.trim().toUpperCase()
      if (domainSecurityMessageKey(normalized) !== null) {
        return normalized
      }
    }
  }
  return ''
}

export function localizeDomainSecurityErrorCode(
  code: string | number | undefined,
  translate?: DomainSecurityTranslator,
): string | null {
  const key = domainSecurityMessageKey(code)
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

export function localizeDomainSecurityError(
  err: unknown,
  translate?: DomainSecurityTranslator,
): string | null {
  const marker = domainSecurityMarkerOf(err)
  if (!marker) return null
  return localizeDomainSecurityErrorCode(marker, translate)
}
