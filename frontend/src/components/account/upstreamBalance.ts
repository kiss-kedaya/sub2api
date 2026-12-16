import type {
  Account,
  UpstreamBalanceData,
  UpstreamBalanceSnapshot,
  UpstreamBillingData,
  UpstreamBillingProbeSnapshot,
  UpstreamKind
} from '@/types'

// Field contract: backend/internal/service/upstream_kind_probe.go, upstream_balance_probe.go,
// and upstream_billing_probe.go. All additive fields below are optional so older snapshots
// degrade gracefully.

export type UpstreamKindKey = UpstreamKind | 'unknown'

const KNOWN_KINDS: readonly UpstreamKind[] = ['sub2api', 'standard_relay', 'newapi', 'openai_compatible', 'official', 'custom']

export function upstreamKindOf(account: Pick<Account, 'type' | 'extra'>): UpstreamKindKey | null {
  // Only API-key accounts are probed; the other types have no upstream site to identify.
  if (account.type !== 'apikey') return null
  const kind = account.extra?.upstream_billing_probe?.upstream_kind
  return typeof kind === 'string' && (KNOWN_KINDS as readonly string[]).includes(kind) ? kind as UpstreamKind : 'unknown'
}

export const UPSTREAM_KIND_COLOR: Record<UpstreamKindKey, 'primary' | 'info' | 'success' | 'warning' | 'neutral'> = {
  sub2api: 'primary',
  standard_relay: 'primary',
  newapi: 'info',
  openai_compatible: 'warning',
  official: 'success',
  custom: 'neutral',
  unknown: 'neutral'
}

export type UpstreamBalanceScope = 'wallet' | 'key_quota' | 'key_and_wallet' | 'subscription'

export type UpstreamBalanceDataExt = UpstreamBalanceData & {
  balance_scope?: UpstreamBalanceScope | string
  currency?: string
}

export type UpstreamBalanceSnapshotExt = UpstreamBalanceSnapshot & {
  data?: UpstreamBalanceDataExt
  retry_count?: number
  next_probe_at?: string
  error_code?: string
}

export interface UpstreamModelTimePricingPeriod {
  start_time?: string
  end_time?: string
  multiplier?: number
}

export interface UpstreamModelTimePricingEntry {
  timezone?: string
  weekdays_only?: boolean
  periods?: UpstreamModelTimePricingPeriod[]
}

export type UpstreamBillingDataExt = UpstreamBillingData & {
  model_time_pricing?: Record<string, UpstreamModelTimePricingEntry>
  model_rate_multipliers?: Record<string, number>
}

export type UpstreamBillingProbeSnapshotExt = UpstreamBillingProbeSnapshot & {
  data?: UpstreamBillingDataExt
  rate_next_probe_at?: string
  error_code?: string
  balance?: UpstreamBalanceSnapshotExt
}

export type UpstreamProbeFreshness =
  | 'fresh'
  | 'retrying_retained'
  | 'stale'
  | 'failed_retained'
  | 'failed'
  | 'reading'
  | 'unsupported'
  | 'unprobed'

export type UpstreamBalanceState =
  | 'not_applicable' // not an API-key account
  | 'not_read' // never probed, or the probe never reached a balance endpoint
  | 'official' // provider's own API: nothing is requested
  | 'unsupported' // reached the upstream, no known balance endpoint answered
  | 'failed' // read failed and there is no earlier value to show
  | 'reading' // an identified Sub2API / New API read is still being retried
  | 'invalid_key'
  | 'ip_forbidden'
  | 'rate_limited'
  | 'unlimited'
  | 'used_only' // the upstream reported spend but no usable balance
  | 'value' // remaining (key quota or wallet mirror) is the headline number
  | 'wallet' // only the account wallet balance is known (or wallet scope is primary)

export type UpstreamBalanceAmountScope = 'key' | 'wallet' | 'subscription'

export interface UpstreamBalanceView {
  state: UpstreamBalanceState
  freshness: UpstreamProbeFreshness
  balance?: UpstreamBalanceSnapshotExt
  data?: UpstreamBalanceDataExt
  // The number shown as the headline (remaining, or wallet balance in the 'wallet' state).
  amount?: number
  amountUnit?: string
  amountScope?: UpstreamBalanceAmountScope
  // True when an unlimited key still surfaces its binding account wallet balance as the primary headline.
  keyUnlimited: boolean
  // Spend shown when no usable balance was returned ('used_only').
  used?: number
  // Shown on a second line ONLY when it is meaningfully different from the headline.
  walletBalance?: number
  walletUnit?: string
  // Preserved raw wallet balance for details when distinct or explicitly needed.
  rawWalletBalance?: number
  // True when remaining and wallet_balance represent the same amount & currency.
  walletSameAsRemaining: boolean
  // Secondary wallet status when wallet balance could not be read (e.g. New API forbidden)
  // or is unlimited while the key itself has a finite limit.
  walletUnavailableStatus?: 'forbidden' | 'unlimited'
  usedPercent?: number
  // Value comes from an earlier read: past fresh_until, or the latest read failed.
  stale: boolean
  // The latest read failed while an older value is still on screen.
  lastReadFailed: boolean
  // True when the latest background retry recorded an error while still retaining an earlier value.
  retryingWithError: boolean
  // Normalized failure code (e.g. 'http_error', 'timeout', 'rate_limited').
  failureCode: string
  retryCount: number
  unitAssumed: boolean
}

const finite = (value: unknown): value is number => typeof value === 'number' && Number.isFinite(value)

export function normalizeUpstreamUnitCode(unit: string | undefined): string {
  const code = (unit ?? '').trim().toUpperCase()
  if (code === 'RMB') return 'CNY'
  return code
}

// Every amount in the column uses two decimals so the column compares at a glance; a positive amount
// below one cent is shown as "< $0.01" rather than rounding a non-empty balance down to zero.
export function formatUpstreamAmount(value: number, unit: string | undefined, locale: string): string {
  // The upstream decides the unit; without one the number is shown bare instead of guessing dollars.
  const rawCode = (unit ?? '').trim().toUpperCase()
  const code = normalizeUpstreamUnitCode(rawCode)
  const number = new Intl.NumberFormat(locale, { minimumFractionDigits: 2, maximumFractionDigits: 2 })
  const abs = Math.abs(value)
  const tiny = abs > 0 && abs < 0.005
  const body = number.format(tiny ? 0.01 : abs)
  const sign = value < 0 ? '-' : ''
  const prefix = tiny ? (value < 0 ? '> ' : '< ') : ''
  if (code === 'USD') return `${prefix}${sign}$${body}`
  if (code === 'CNY') return `${prefix}${sign}¥${body}`
  if (code === 'EUR') return `${prefix}${sign}€${body}`
  if (rawCode === '') return `${prefix}${sign}${body}`
  return `${prefix}${sign}${body} ${rawCode}`
}

export function amountsVisuallyEqual(
  left: number,
  leftUnit: string | undefined,
  right: number,
  rightUnit: string | undefined
): boolean {
  if (!finite(left) || !finite(right)) return false
  if (normalizeUpstreamUnitCode(leftUnit) !== normalizeUpstreamUnitCode(rightUnit)) return false
  if (Math.abs(left - right) < 0.005) return true
  return formatUpstreamAmount(left, leftUnit, 'en') === formatUpstreamAmount(right, rightUnit, 'en')
}

export function resolveProbeFailureCode(
  source?: { error_code?: string; last_error?: string; http_status?: number } | null
): string {
  if (!source) return ''
  const explicit = typeof source.error_code === 'string' ? source.error_code.trim() : ''
  if (explicit) return explicit
  const lastError = typeof source.last_error === 'string' ? source.last_error.trim() : ''
  if (lastError && lastError !== 'http_error') return lastError
  if (source.http_status === 401) return 'invalid_key'
  if (source.http_status === 403) return 'ip_forbidden'
  if (source.http_status === 429) return 'rate_limited'
  return lastError
}

export function sanitizeUpstreamErrorDisplay(raw?: string): string {
  if (typeof raw !== 'string') return ''
  const cleaned = raw
    .replace(/https?:\/\/\S+/gi, '[url]')
    .replace(/\bBearer\s+[A-Za-z0-9._~+/=-]{8,}/gi, 'Bearer [redacted]')
    .replace(/\bsk-[A-Za-z0-9_-]{8,}/gi, '[redacted]')
    .replace(/<[^>]*>/g, ' ')
    .replace(/\s+/g, ' ')
    .trim()
  if (cleaned.length <= 120) return cleaned
  return `${cleaned.slice(0, 117)}...`
}

export function upstreamBalanceView(account: Pick<Account, 'type' | 'extra'>, now: number): UpstreamBalanceView {
  const base: Omit<UpstreamBalanceView, 'state' | 'freshness'> = {
    keyUnlimited: false,
    walletSameAsRemaining: false,
    stale: false,
    lastReadFailed: false,
    retryingWithError: false,
    failureCode: '',
    retryCount: 0,
    unitAssumed: false
  }
  const kind = upstreamKindOf(account)
  if (kind === null) return { ...base, state: 'not_applicable', freshness: 'unsupported' }
  const snapshot = account.extra?.upstream_billing_probe as UpstreamBillingProbeSnapshotExt | undefined
  const balance = snapshot?.balance
  const data = balance?.data
  const used = finite(data?.quota_used) ? data.quota_used : undefined
  const hasData = !!data && (data.unlimited === true || finite(data.remaining) || finite(data.wallet_balance))
  const failureCode = resolveProbeFailureCode(balance)
  const retryCount = typeof balance?.retry_count === 'number' && Number.isFinite(balance.retry_count) && balance.retry_count > 0
    ? Math.floor(balance.retry_count)
    : 0

  if (!hasData) {
    if (kind === 'official') return { ...base, state: 'official', freshness: 'unsupported', balance }
    if (!balance) return { ...base, state: 'not_read', freshness: 'unprobed' }
    if (failureCode === 'invalid_key' || failureCode === 'ip_forbidden' || failureCode === 'rate_limited') {
      return { ...base, state: failureCode, freshness: 'failed', balance, failureCode, retryCount }
    }
    // A recognised Sub2API / New API upstream whose read is still being retried:
    // show a read in progress instead of "Read failed".
    if (balance.status === 'pending') {
      return { ...base, state: 'reading', freshness: 'reading', balance, failureCode, retryCount }
    }
    // Spend without a usable balance: the upstream answered, but only the
    // "used" side is real. Say so instead of labelling the whole upstream
    // unsupported or inventing a limit.
    if (used !== undefined) {
      return { ...base, state: 'used_only', freshness: 'unsupported', balance, data, used, amountUnit: data?.unit ?? data?.currency, failureCode, retryCount }
    }
    if (balance.status === 'unsupported' || kind === 'custom') {
      return { ...base, state: 'unsupported', freshness: 'unsupported', balance, failureCode, retryCount }
    }
    if (balance.status === 'failed') {
      return { ...base, state: 'failed', freshness: 'failed', balance, failureCode, retryCount }
    }
    return { ...base, state: 'not_read', freshness: 'unprobed', balance }
  }

  const receivedAt = typeof balance?.received_at === 'string' ? Date.parse(balance.received_at) : Number.NaN
  const freshUntil = typeof balance?.fresh_until === 'string' ? Date.parse(balance.fresh_until) : Number.NaN
  const lastAttemptAt = typeof balance?.last_attempt_at === 'string' ? Date.parse(balance.last_attempt_at) : Number.NaN
  const isPastFreshUntil = Number.isFinite(freshUntil) && now > freshUntil
  const attemptAfterSuccess = Number.isFinite(lastAttemptAt) && (!Number.isFinite(receivedAt) || lastAttemptAt > receivedAt)
  const hasBackgroundFailure = Boolean(failureCode) && (attemptAfterSuccess || retryCount > 0)

  // Explicit non-ok/non-pending status is always a failed read; legacy/transition snapshots where
  // status stayed "ok" while background retries recorded last_error/retry_count are promoted to
  // failed_retained once past fresh_until (or after >= 3 retries), and retrying_retained while fresh.
  const explicitFailed = balance?.status !== 'ok' && balance?.status !== 'pending'
  const lastReadFailed = explicitFailed || (hasBackgroundFailure && (isPastFreshUntil || retryCount >= 3))
  const retryingWithError = !lastReadFailed && hasBackgroundFailure
  const stale = lastReadFailed || isPastFreshUntil
  const freshness: UpstreamProbeFreshness = lastReadFailed
    ? 'failed_retained'
    : isPastFreshUntil
      ? 'stale'
      : retryingWithError
        ? 'retrying_retained'
        : 'fresh'

  const unit = data.unit ?? data.currency
  const walletUnit = data.wallet_unit ?? unit
  const unitAssumed = data.unit_assumed === true
  const rawWalletBalance = finite(data.wallet_balance) ? data.wallet_balance : undefined
  const limit = finite(data.quota_limit) && data.quota_limit > 0 ? data.quota_limit : undefined
  let usedPercent: number | undefined
  if (limit !== undefined) {
    const computedUsed = finite(data.quota_used) ? data.quota_used : finite(data.remaining) ? limit - data.remaining : undefined
    if (computedUsed !== undefined) usedPercent = Math.min(100, Math.max(0, (computedUsed / limit) * 100))
  }

  const scopeHint = typeof data.balance_scope === 'string' ? data.balance_scope.trim() : ''
  const common = {
    balance,
    data,
    freshness,
    stale,
    lastReadFailed,
    retryingWithError,
    failureCode,
    retryCount,
    unitAssumed,
    usedPercent,
    rawWalletBalance,
    walletUnit
  }

  // Case 1: Key is marked unlimited.
  if (data.unlimited === true) {
    // New backend contract: when balance_scope === 'wallet' and a real account wallet balance is
    // present, surface the wallet balance cleanly as the primary single-line amount (with keyUnlimited
    // noted cleanly) so operators compare dollars straight down the column without duplicate lines.
    if (scopeHint === 'wallet' && rawWalletBalance !== undefined) {
      return {
        ...common,
        state: 'wallet',
        amount: rawWalletBalance,
        amountUnit: walletUnit,
        amountScope: 'wallet',
        keyUnlimited: true,
        walletBalance: undefined,
        walletSameAsRemaining: false
      }
    }
    const walletUnavailableStatus = rawWalletBalance === undefined && data.wallet_status === 'forbidden'
      ? 'forbidden'
      : undefined
    return {
      ...common,
      state: 'unlimited',
      amountUnit: unit,
      amountScope: 'key',
      keyUnlimited: true,
      walletBalance: rawWalletBalance,
      walletSameAsRemaining: false,
      walletUnavailableStatus
    }
  }

  // Case 2: Finite remaining quota is present.
  if (finite(data.remaining)) {
    const walletSameAsRemaining = rawWalletBalance !== undefined &&
      amountsVisuallyEqual(data.remaining, unit, rawWalletBalance, walletUnit)

    // Detect single-wallet mirror (Sub2API unrestricted wallet mode or backend balance_scope='wallet'):
    // never duplicate the same number on a second line.
    const isWalletMirror =
      scopeHint === 'wallet' ||
      (walletSameAsRemaining && limit === undefined && (data.mode === 'unrestricted' || scopeHint !== 'key_and_wallet'))

    if (isWalletMirror) {
      return {
        ...common,
        state: 'value',
        amount: data.remaining,
        amountUnit: unit,
        amountScope: 'wallet',
        keyUnlimited: false,
        walletBalance: undefined,
        walletSameAsRemaining: true
      }
    }

    // Only show a second wallet line when wallet_balance genuinely differs from remaining.
    const distinctWallet = rawWalletBalance !== undefined && !walletSameAsRemaining
      ? rawWalletBalance
      : undefined
    const walletUnavailableStatus = rawWalletBalance === undefined &&
      (data.wallet_status === 'forbidden' || data.wallet_status === 'unlimited')
      ? data.wallet_status
      : undefined

    return {
      ...common,
      state: 'value',
      amount: data.remaining,
      amountUnit: unit,
      amountScope: scopeHint === 'subscription' ? 'subscription' : 'key',
      keyUnlimited: false,
      walletBalance: distinctWallet,
      walletSameAsRemaining,
      walletUnavailableStatus
    }
  }

  // Case 3: Only wallet_balance is known.
  return {
    ...common,
    state: 'wallet',
    amount: rawWalletBalance,
    amountUnit: walletUnit,
    amountScope: 'wallet',
    keyUnlimited: false,
    walletBalance: undefined,
    walletSameAsRemaining: false
  }
}

export type UpstreamRateDriftLevel = 'matched' | 'higher_risk' | 'higher_mild' | 'lower_drift'

export interface UpstreamRateDrift {
  declaredRate: number
  configuredRate: number
  delta: number
  deltaPercent: number
  level: UpstreamRateDriftLevel
  isLossRisk: boolean
}

export function analyzeUpstreamRateDrift(
  declaredRate: number | null | undefined,
  configuredRate: number | null | undefined
): UpstreamRateDrift | null {
  if (!finite(declaredRate) || declaredRate < 0 || !finite(configuredRate) || configuredRate <= 0) {
    return null
  }
  const delta = Number((declaredRate - configuredRate).toPrecision(10))
  const ratio = delta / configuredRate
  const deltaPercent = ratio * 100

  if (Math.abs(delta) <= 0.0005 || Math.abs(ratio) < 0.005) {
    return { declaredRate, configuredRate, delta: 0, deltaPercent: 0, level: 'matched', isLossRisk: false }
  }
  if (delta > 0) {
    const level: UpstreamRateDriftLevel = ratio >= 0.1 || delta >= 0.1 ? 'higher_risk' : 'higher_mild'
    return { declaredRate, configuredRate, delta, deltaPercent, level, isLossRisk: true }
  }
  if (ratio <= -0.05) {
    return { declaredRate, configuredRate, delta, deltaPercent, level: 'lower_drift', isLossRisk: false }
  }
  return { declaredRate, configuredRate, delta, deltaPercent, level: 'matched', isLossRisk: false }
}

export interface UpstreamModelPricingSummary {
  model: string
  summary: string
}

export function extractUpstreamModelPricingSummaries(
  data?: UpstreamBillingDataExt | null,
  maxItems = 5
): { items: UpstreamModelPricingSummary[]; extraCount: number } {
  if (!data) return { items: [], extraCount: 0 }
  const collected: UpstreamModelPricingSummary[] = []
  const seen = new Set<string>()

  if (data.model_rate_multipliers && typeof data.model_rate_multipliers === 'object') {
    for (const [model, mult] of Object.entries(data.model_rate_multipliers)) {
      if (!model.trim() || !finite(mult) || mult < 0) continue
      seen.add(model)
      collected.push({ model, summary: `${Number(mult.toPrecision(6))}x` })
    }
  }

  if (data.model_time_pricing && typeof data.model_time_pricing === 'object') {
    for (const [model, cfg] of Object.entries(data.model_time_pricing)) {
      if (!model.trim() || seen.has(model) || !cfg || !Array.isArray(cfg.periods) || cfg.periods.length === 0) continue
      const parts = cfg.periods
        .filter((p) => p && finite(p.multiplier))
        .slice(0, 3)
        .map((p) => {
          const mult = `${Number((p.multiplier as number).toPrecision(6))}x`
          return p.start_time && p.end_time ? `${p.start_time}-${p.end_time} ${mult}` : mult
        })
      if (parts.length > 0) {
        collected.push({ model, summary: parts.join(' / ') })
      }
    }
  }

  if (collected.length <= maxItems) {
    return { items: collected, extraCount: 0 }
  }
  return {
    items: collected.slice(0, maxItems),
    extraCount: collected.length - maxItems
  }
}

export const UPSTREAM_BALANCE_FAILURE_KEYS = [
  'invalid_key',
  'ip_forbidden',
  'rate_limited',
  'timeout',
  'blocked_host',
  'unsupported',
  'http_error',
  'invalid_response',
  'request_failed',
  'request_build_failed',
  'empty_response',
  'response_read_failed',
  'response_too_large',
  'network_error'
] as const
