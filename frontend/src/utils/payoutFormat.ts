import { extractApiErrorMessage, extractI18nErrorMessage } from './apiError'
import type { PayoutTranslateFn } from '@/types/payout'

export type UiBadgeColor = 'primary' | 'secondary' | 'success' | 'info' | 'warning' | 'error' | 'neutral'

export function formatUsd(value: number | null | undefined, digits = 2): string {
  const num = Number(value ?? 0)
  if (!Number.isFinite(num)) return '$0.00'
  return `$${num.toFixed(digits)}`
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
  if (code.endsWith('_PAYOUT_ACCOUNT_CHANGED')) return 'PAYOUT_ACCOUNT_CHANGED'
  if (code.endsWith('_PAYOUT_NOT_CONFIGURED')) return 'PAYOUT_METHOD_NOT_CONFIGURED'
  if (code.endsWith('_WITHDRAWAL_DEBT_EXISTS')) return 'WITHDRAWAL_DEBT_EXISTS'
  if (code.endsWith('_WITHDRAWAL_NOT_FOUND')) return 'WITHDRAWAL_NOT_FOUND'
  if (code.endsWith('_WITHDRAWAL_NOT_PENDING')) return 'WITHDRAWAL_NOT_CANCELLABLE'
  return code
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
