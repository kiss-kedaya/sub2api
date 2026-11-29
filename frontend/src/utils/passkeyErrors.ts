/**
 * Pure Passkey (WebAuthn) error classification + localization.
 *
 * Kept dependency-free so Axios client (src/api/client.ts), apiError.ts,
 * TotpStepUpDialog.vue, and ProfilePasskeyCard.vue can all share one canonical
 * mapping without circular imports or pulling Vue i18n into lightweight unit tests.
 */

export const PASSKEY_DISABLED = 'PASSKEY_DISABLED'
export const PASSKEY_CHALLENGE_EXPIRED = 'PASSKEY_CHALLENGE_EXPIRED'
export const PASSKEY_SESSION_INVALID = 'PASSKEY_SESSION_INVALID'
export const PASSKEY_CHALLENGE_MISMATCH = 'PASSKEY_CHALLENGE_MISMATCH'
export const PASSKEY_ORIGIN_MISMATCH = 'PASSKEY_ORIGIN_MISMATCH'
export const PASSKEY_RP_ID_MISMATCH = 'PASSKEY_RP_ID_MISMATCH'
export const PASSKEY_VERIFICATION_FAILED = 'PASSKEY_VERIFICATION_FAILED'

const PASSKEY_MESSAGE_KEYS: Record<string, string> = {
  [PASSKEY_DISABLED]: 'passkeyErrors.PASSKEY_DISABLED',
  [PASSKEY_CHALLENGE_EXPIRED]: 'passkeyErrors.PASSKEY_CHALLENGE_EXPIRED',
  [PASSKEY_SESSION_INVALID]: 'passkeyErrors.PASSKEY_SESSION_INVALID',
  [PASSKEY_CHALLENGE_MISMATCH]: 'passkeyErrors.PASSKEY_CHALLENGE_MISMATCH',
  [PASSKEY_ORIGIN_MISMATCH]: 'passkeyErrors.PASSKEY_ORIGIN_MISMATCH',
  [PASSKEY_RP_ID_MISMATCH]: 'passkeyErrors.PASSKEY_RP_ID_MISMATCH',
  [PASSKEY_VERIFICATION_FAILED]: 'passkeyErrors.PASSKEY_VERIFICATION_FAILED',
}

export type PasskeyTranslator = (key: string) => string | undefined

let passkeyTranslator: PasskeyTranslator | null = null

/** Register the app i18n translator (called by src/i18n/index.ts at bootstrap). */
export function registerPasskeyTranslator(translator: PasskeyTranslator | null): void {
  passkeyTranslator = translator
}

interface PasskeyErrorShape {
  code?: string | number
  reason?: string
  response?: {
    data?: {
      code?: string | number
      reason?: string
    }
  }
}

/** Extract a known PASSKEY_* error marker from any error/payload shape. */
export function passkeyMarkerOf(err: unknown): string {
  if (!err || typeof err !== 'object') return ''
  const e = err as PasskeyErrorShape
  const candidates = [
    e.reason,
    e.response?.data?.reason,
    e.code,
    e.response?.data?.code,
  ]
  for (const candidate of candidates) {
    if (typeof candidate === 'string' && Object.prototype.hasOwnProperty.call(PASSKEY_MESSAGE_KEYS, candidate)) {
      return candidate
    }
  }
  return ''
}

/**
 * True when Passkey cannot be used in the current environment/domain (globally
 * disabled or Origin/RP ID mismatch) and callers with TOTP enrolled should
 * gracefully switch to TOTP.
 */
export function isPasskeyUnavailableError(err: unknown): boolean {
  const marker = passkeyMarkerOf(err)
  return (
    marker === PASSKEY_DISABLED ||
    marker === PASSKEY_ORIGIN_MISMATCH ||
    marker === PASSKEY_RP_ID_MISMATCH
  )
}

export function passkeyMessageKey(code: string | number | undefined): string | null {
  if (code == null) return null
  return PASSKEY_MESSAGE_KEYS[String(code)] ?? null
}

/**
 * Localize a PASSKEY_* error code using an explicit translator or the global
 * i18n translator registered at bootstrap.
 */
export function localizePasskeyErrorCode(
  code: string | number | undefined,
  translate?: PasskeyTranslator,
): string | null {
  const key = passkeyMessageKey(code)
  if (!key) return null
  const fn = translate ?? passkeyTranslator
  if (!fn) return null
  try {
    const text = fn(key)
    return typeof text === 'string' && text && text !== key ? text : null
  } catch {
    return null
  }
}

export function localizePasskeyError(err: unknown, translate?: PasskeyTranslator): string | null {
  const marker = passkeyMarkerOf(err)
  if (!marker) return null
  return localizePasskeyErrorCode(marker, translate)
}
