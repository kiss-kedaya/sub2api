/**
 * Pure ticket-domain error classification, balance formatting, and localization.
 *
 * Kept dependency-free on purpose (mirroring src/utils/stepUpErrors.ts):
 *  - src/i18n/index.ts and src/api/client.ts import from here so specs that
 *    partially `vi.mock('@/utils/apiError', ...)` (e.g. SettingsView.spec.ts,
 *    RiskControlView.spec.ts) never crash when i18n or apiClient loads.
 *
 * The app-wide i18n translator is registered by src/i18n/index.ts at bootstrap
 * (`registerGlobalErrorTranslator`). Until then — and in bare unit tests —
 * localization returns null unless a caller supplies `t`.
 */

export const TICKET_MIN_BALANCE_REQUIRED = 'TICKET_MIN_BALANCE_REQUIRED'
export const TICKET_DAILY_LIMIT = 'TICKET_DAILY_LIMIT'

export type GlobalErrorTranslator = (key: string, params?: Record<string, unknown>) => string | undefined

let globalErrorTranslator: GlobalErrorTranslator | null = null

/**
 * Register the app-wide i18n translator for shared domain error codes
 * (called by src/i18n/index.ts at bootstrap). Keeps this module decoupled
 * from Vue / vue-i18n so unit tests mocking i18n remain unaffected.
 */
export function registerGlobalErrorTranslator(translator: GlobalErrorTranslator | null): void {
  globalErrorTranslator = translator
}

export function translateGlobalError(
  key: string,
  params?: Record<string, unknown>,
): string | null {
  if (!globalErrorTranslator) return null
  try {
    const translated = globalErrorTranslator(key, params)
    return typeof translated === 'string' && translated && translated !== key ? translated : null
  } catch {
    return null
  }
}

interface TicketErrorLike {
  code?: number | string
  reason?: string
  metadata?: Record<string, unknown>
  response?: {
    data?: {
      code?: number | string
      reason?: string
      metadata?: Record<string, unknown>
    }
  }
}

function readErrorCode(err: unknown): string | undefined {
  if (!err || typeof err !== 'object') return undefined
  const e = err as TicketErrorLike
  const code = e.reason ?? e.response?.data?.reason ?? e.code ?? e.response?.data?.code
  return code != null ? String(code) : undefined
}

function readErrorMetadata(err: unknown): Record<string, unknown> | undefined {
  if (!err || typeof err !== 'object') return undefined
  const e = err as TicketErrorLike
  return e.metadata ?? e.response?.data?.metadata
}

/**
 * Parse a numeric or currency-prefixed balance value (e.g. 20, "20.00", "¥20.00",
 * "-¥5.25", "¥-5.25") into a finite number, or null when missing / non-numeric.
 */
export function parseTicketBalanceNumber(value: unknown): number | null {
  if (typeof value === 'number') {
    return Number.isFinite(value) ? (Object.is(value, -0) ? 0 : value) : null
  }
  if (typeof value === 'string') {
    const trimmed = value.trim()
    if (!trimmed) return null
    const cleaned = trimmed
      .replace(/^([+-]?)\s*[¥￥$]\s*/, '$1')
      .replace(/^[¥￥$]\s*([+-]?)\s*/, '$1')
      .trim()
    if (!cleaned) return null
    const parsed = Number(cleaned)
    return Number.isFinite(parsed) ? (Object.is(parsed, -0) ? 0 : parsed) : null
  }
  return null
}

/**
 * Format a numeric or string balance value for ticket gate copy
 * (e.g. 20 / "20.00" / "¥20.00" -> "20", 12.5 -> "12.5", 19.999 -> "19.99").
 * Truncates toward zero at 2 decimals via a 10-decimal string so sub-cent
 * balances like 19.999 never round UP to 20 and contradict a "< 20" gate,
 * while avoiding IEEE-754 Math.trunc(1.15 * 100) drift.
 * Returns an empty string when missing or non-numeric.
 */
export function formatTicketBalanceAmount(value: unknown): string {
  const parsed = parseTicketBalanceNumber(value)
  if (parsed === null) return ''
  if (Number.isInteger(parsed)) return String(parsed)
  const fixed = parsed.toFixed(10)
  const match = /^(-?\d+)\.(\d{2})/.exec(fixed)
  if (!match) return String(parsed)
  const intPart = match[1]
  const fracPart = match[2].replace(/0+$/, '')
  if (!fracPart) {
    return intPart === '-0' ? '0' : intPart
  }
  return `${intPart}.${fracPart}`
}

type TranslateFn = (key: string, params?: Record<string, unknown>) => string
type TranslateWithExistsFn = TranslateFn & { te?: (key: string) => boolean }

function translateKeyWithParams(
  t: TranslateFn | undefined,
  key: string,
  params?: Record<string, unknown>,
): string | null {
  if (t) {
    const te = (t as TranslateWithExistsFn).te
    if (!te || te(key)) {
      const translated = params ? t(key, params) : t(key)
      if (typeof translated === 'string' && translated && translated !== key) {
        return translated
      }
    }
  }
  if (globalErrorTranslator) {
    try {
      const translated = globalErrorTranslator(key, params)
      if (typeof translated === 'string' && translated && translated !== key) {
        return translated
      }
    } catch {
      return null
    }
  }
  return null
}

/**
 * Localize `TICKET_MIN_BALANCE_REQUIRED` errors using either the caller's `t`
 * or the app-wide registered translator, gracefully falling back when
 * `metadata.min_balance` is absent so raw `{min_balance}` placeholders never leak.
 */
export function localizeTicketMinBalanceError(err: unknown, t?: TranslateFn): string | null {
  if (readErrorCode(err) !== TICKET_MIN_BALANCE_REQUIRED) return null
  const metadata = readErrorMetadata(err)
  const minBalanceNum = parseTicketBalanceNumber(metadata?.min_balance)
  const minBalance =
    minBalanceNum !== null && minBalanceNum > 0
      ? formatTicketBalanceAmount(minBalanceNum)
      : ''
  const currentBalance = formatTicketBalanceAmount(metadata?.current_balance)

  if (minBalance) {
    const params: Record<string, unknown> = {
      min_balance: minBalance,
      amount: minBalance,
      ...(currentBalance ? { current_balance: currentBalance } : {}),
    }
    const localized = translateKeyWithParams(t, 'tickets.errors.TICKET_MIN_BALANCE_REQUIRED', params)
    if (localized) return localized
  }

  return translateKeyWithParams(t, 'tickets.errors.TICKET_MIN_BALANCE_REQUIRED_FALLBACK')
}

/**
 * Localize `TICKET_DAILY_LIMIT` errors using `metadata.daily_limit` so custom
 * daily caps (e.g. 3/day) show the configured limit rather than hardcoded "1".
 */
export function localizeTicketDailyLimitError(err: unknown, t?: TranslateFn): string | null {
  if (readErrorCode(err) !== TICKET_DAILY_LIMIT) return null
  const metadata = readErrorMetadata(err)
  const rawLimit = metadata?.daily_limit
  const parsedLimit = typeof rawLimit === 'number' ? rawLimit : typeof rawLimit === 'string' ? Number(rawLimit) : NaN
  if (Number.isInteger(parsedLimit) && parsedLimit > 1) {
    const localized = translateKeyWithParams(t, 'tickets.errors.TICKET_DAILY_LIMIT_MULTIPLE', {
      daily_limit: parsedLimit,
      limit: parsedLimit,
    })
    if (localized) return localized
  }
  return translateKeyWithParams(t, 'tickets.errors.TICKET_DAILY_LIMIT')
}
