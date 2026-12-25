import { extractApiErrorMessage, extractI18nErrorMessage } from './apiError'
import type { PayoutTranslateFn } from '@/types/payout'

export type UiBadgeColor = 'primary' | 'secondary' | 'success' | 'info' | 'warning' | 'error' | 'neutral'

export function formatUsd(value: number | null | undefined, digits = 2): string {
  const num = Number(value ?? 0)
  if (!Number.isFinite(num)) return '$0.00'
  return num < 0 ? `-$${Math.abs(num).toFixed(digits)}` : `$${num.toFixed(digits)}`
}

/**
 * Formats a USD amount showing at least 2 decimal places while preserving
 * up to 8 significant fractional digits so payout amounts never hide
 * sub-cent precision.
 */
export function formatExactUsd(value: number | string | null | undefined): string {
  if (typeof value === 'string') {
    const trimmed = value.trim()
    if (/^-?\d+(?:\.\d+)?$/.test(trimmed)) {
      const [intPart, fracPart = ''] = trimmed.split('.')
      const clipped = fracPart.slice(0, 8).replace(/0+$/, '')
      const padded = clipped.length >= 2 ? clipped : clipped.padEnd(2, '0')
      return `$${intPart}.${padded}`
    }
  }
  const num = Number(value ?? 0)
  if (!Number.isFinite(num)) return '$0.00'
  const canonical = Number(num.toPrecision(12))
  const fixed8 = canonical.toFixed(8)
  const trimmed = fixed8.replace(/(\.\d{2,}?)0+$/, '$1')
  return `$${trimmed}`
}

/**
 * Formats a USD amount compactly: whole integers omit trailing `.00`
 * (e.g. `960` -> `"$960"`), while fractional historical values keep exact
 * precision (e.g. `19.21` -> `"$19.21"`).
 */
export function formatCompactUsd(value: number | null | undefined): string {
  const num = Number(value ?? 0)
  if (!Number.isFinite(num)) return '$0'
  if (Math.abs(num - Math.round(num)) < 1e-9) {
    const rounded = Math.round(num)
    return rounded < 0 ? `-$${Math.abs(rounded)}` : `$${rounded}`
  }
  return formatExactUsd(num)
}

export interface UsdtRateLike {
  effective_rate?: number | null
  base_rate?: number | null
}

/**
 * Resolves the positive live website recharge rate (`1 USDT = N balance`),
 * preferring `effective_rate` and falling back to `base_rate`.
 */
export function resolveEffectiveUsdtRate(rate: UsdtRateLike | null | undefined): number | null {
  if (!rate) return null
  const effective = Number(rate.effective_rate)
  if (Number.isFinite(effective) && effective > 0) return effective
  const base = Number(rate.base_rate)
  if (Number.isFinite(base) && base > 0) return base
  return null
}

/**
 * Converts a site-balance withdrawal amount (1:1 with CNY) to USDT using the
 * website's live recharge exchange rate (`amount / rate`).
 * Returns null if either input is non-finite or <= 0.
 */
export function computeUsdtPayoutAmount(
  usdAmount: number | null | undefined,
  rate: number | null | undefined,
): number | null {
  const amount = Number(usdAmount)
  const exchangeRate = Number(rate)
  if (!Number.isFinite(amount) || amount <= 0 || !Number.isFinite(exchangeRate) || exchangeRate <= 0) {
    return null
  }
  const usdt = amount / exchangeRate
  return Number.isFinite(usdt) && usdt > 0 ? usdt : null
}

/**
 * Formats a computed USDT payout amount to fixed decimals (default 2, e.g. `"144.14"`).
 * Returns null when the rate or amount is invalid.
 */
export function formatUsdtPayoutAmount(
  usdAmount: number | null | undefined,
  rate: number | null | undefined,
  digits = 2,
): string | null {
  const usdt = computeUsdtPayoutAmount(usdAmount, rate)
  if (usdt === null) return null
  return usdt.toFixed(digits)
}

/**
 * Formats a USDT recharge exchange rate cleanly (2 to 4 significant fractional digits).
 */
export function formatUsdtRate(rate: number | null | undefined): string {
  const num = Number(rate)
  if (!Number.isFinite(num) || num <= 0) return '—'
  const canonical = Number(num.toPrecision(10))
  return canonical.toFixed(4).replace(/(\.\d{2,}?)0+$/, '$1')
}

export function formatPayoutDateTime(value: string | null | undefined): string {
  if (!value) return '—'
  const parsed = new Date(value)
  if (Number.isNaN(parsed.getTime())) return '—'
  return parsed.toLocaleString()
}

export function extractPayoutErrorCode(error: unknown): string {
  const err = error as {
    code?: string
    reason?: string
    response?: { status?: number; data?: { code?: string; reason?: string; error?: { code?: string; reason?: string } } }
  } | null
  return String(
    err?.response?.data?.reason ||
      err?.response?.data?.error?.reason ||
      err?.response?.data?.code ||
      err?.reason ||
      err?.code ||
      '',
  ).trim()
}

export function normalizePayoutErrorCode(rawCode: string): string {
  const code = rawCode.trim().toUpperCase()
  if (!code) return ''
  if (code.includes('WALLET_UNIFIED')) return 'AFFILIATE_WALLET_UNIFIED'
  const stripped = code.replace(/^SUBSITE_/, '')
  if (stripped === 'PAYOUT_NOT_CONFIGURED') return 'PAYOUT_METHOD_NOT_CONFIGURED'
  if (stripped === 'WITHDRAWAL_NOT_PENDING') return 'WITHDRAWAL_NOT_CANCELLABLE'
  return stripped
}

export function extractPayoutErrorMessage(
  error: unknown,
  fallback: string,
  t?: PayoutTranslateFn,
  i18nPrefix = 'payoutWithdrawals.errors',
): string {
  if (t) {
    const rawCode = extractPayoutErrorCode(error)
    const normalized = normalizePayoutErrorCode(rawCode)
    if (normalized) {
      const key = `${i18nPrefix}.${normalized}`
      const translated = t(key)
      if (translated && translated !== key) {
        return translated
      }
    }
    return extractI18nErrorMessage(error, t, i18nPrefix, fallback)
  }
  return extractApiErrorMessage(error, fallback)
}
