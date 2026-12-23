/**
 * Shared display formatters for channel-monitor-v2.
 * Kept pure so unit tests can lock metric presentation accuracy.
 *
 * Privacy: prefer rates (error_rate, RPM, TPM, success %) over absolute
 * request/error/token counts in user-facing surfaces.
 */

import type { HealthScoreBand, HealthState, MonitorHealth, MonitorMetric } from '@/api/channelMonitorV2'
import { formatCompactNumber } from '@/utils/format'

export function monitorIntlLocale(): string {
  if (typeof document !== 'undefined') {
    const htmlLang = document.documentElement.getAttribute('lang')?.trim()
    if (htmlLang) return htmlLang
  }
  if (typeof navigator !== 'undefined' && navigator.language) return navigator.language
  return 'zh-CN'
}

export function formatMonitorNumber(value: number, compactAt = 10000, locale = monitorIntlLocale()): string {
  return Intl.NumberFormat(locale, {
    notation: value >= compactAt ? 'compact' : 'standard',
    maximumFractionDigits: 1,
  }).format(value || 0)
}

export function formatMonitorRate(value: number, locale = monitorIntlLocale()): string {
  return Intl.NumberFormat(locale, { maximumFractionDigits: 1 }).format(value || 0)
}

/**
 * RPM/TPM throughput display: always K/M compact (1.0K, 1.5M) for ops-readable density.
 * Prefer this over formatMonitorRate for rate KPIs and table cells.
 */
export function formatMonitorThroughput(value: number | null | undefined): string {
  if (value == null || Number.isNaN(Number(value))) return '0'
  const n = Number(value)
  if (Math.abs(n) < 1000) {
    return Intl.NumberFormat(monitorIntlLocale(), { maximumFractionDigits: 1 }).format(n)
  }
  return formatCompactNumber(n)
}

/**
 * Backend stores tokens-per-minute as `tpm`. Convert to tokens-per-second for display.
 */
export function tokensPerSecondFromTpm(tpm: number | null | undefined): number {
  if (tpm == null || Number.isNaN(Number(tpm))) return 0
  return Number(tpm) / 60
}

/** Tokens/sec from backend TPM (per-minute), compact ops formatting. */
export function formatMonitorTokensPerSecond(tpm: number | null | undefined): string {
  return formatMonitorThroughput(tokensPerSecondFromTpm(tpm))
}


export function formatMonitorPercent(value: number, locale = monitorIntlLocale()): string {
  return `${new Intl.NumberFormat(locale, {
    minimumFractionDigits: value < 0.01 ? 2 : 1,
    maximumFractionDigits: value < 0.01 ? 2 : 1,
  }).format((value || 0) * 100)}%`
}

/**
 * Color the user-facing availability status by the newest availability value.
 * Boundaries are intentionally ordered from worst to best so that the bands
 * do not overlap: <30 black, <50 red, <60 yellow, <80 pale yellow,
 * <90 light green, and >=90 deep green.
 */
export function availabilityBadgeClass(value: number | null | undefined): string {
  if (value == null || !Number.isFinite(value)) {
    return 'bg-gray-100 text-gray-600 dark:bg-dark-700 dark:text-gray-300'
  }
  if (value < 30) return 'bg-gray-950 text-white dark:bg-black dark:text-rose-300 dark:ring-1 dark:ring-rose-500/50'
  if (value < 50) return 'bg-red-600 text-white dark:bg-red-500 dark:text-white'
  if (value < 60) return 'bg-amber-200 text-amber-950 dark:bg-amber-500/80 dark:text-white'
  if (value < 80) return 'bg-yellow-100 text-yellow-800 dark:bg-yellow-500/20 dark:text-yellow-200'
  if (value < 90) return 'bg-emerald-100 text-emerald-700 dark:bg-emerald-500/20 dark:text-emerald-200'
  return 'bg-emerald-700 text-white dark:bg-emerald-600 dark:text-white'
}

export function availabilityBarClass(value: number | null | undefined): string {
  if (value == null || !Number.isFinite(value)) return 'bg-gray-300 dark:bg-dark-600'
  if (value < 30) return 'bg-gray-950 dark:bg-black'
  if (value < 50) return 'bg-red-500 dark:bg-red-400'
  if (value < 60) return 'bg-amber-400 dark:bg-amber-300'
  if (value < 80) return 'bg-yellow-300 dark:bg-yellow-200'
  if (value < 90) return 'bg-emerald-400 dark:bg-emerald-300'
  return 'bg-emerald-600 dark:bg-emerald-400'
}

export function availabilityTextClass(value: number | null | undefined): string {
  if (value == null || !Number.isFinite(value)) return 'text-gray-900 dark:text-gray-100'
  if (value < 30) {
    return 'inline-flex items-center rounded-md bg-gray-950 px-1.5 leading-7 text-white ring-1 ring-gray-950/15 dark:bg-black dark:text-rose-400 dark:ring-rose-500/50'
  }
  if (value < 50) return 'text-red-600 dark:text-red-400'
  if (value < 60) return 'text-amber-700 dark:text-amber-300'
  if (value < 80) return 'text-yellow-700 dark:text-yellow-300'
  if (value < 90) return 'text-emerald-700 dark:text-emerald-300'
  return 'text-emerald-800 dark:text-emerald-300'
}

/**
 * Cache hit rate below this percentage marks the channel state bar as black.
 *
 * Owner rule: a cache rate under 30% means the group is unusable, and that
 * single condition decides the bar colour. Availability, error rate and TTFT
 * must never be consulted for this decision. Unknown (null/undefined) samples
 * keep the existing grey "no data" style and are not black.
 */
export const CACHE_BLACK_BAR_THRESHOLD_PERCENT = 30

/** True when a cache rate (a 0..1 fraction, as sent by the API) is below 30%. */
export function isLowCacheRate(value: number | null | undefined): boolean {
  if (value == null) return false
  const percent = Number(value) * 100
  if (!Number.isFinite(percent)) return false
  return percent < CACHE_BLACK_BAR_THRESHOLD_PERCENT
}

/** Timeline bar colour: black for a low cache rate, the availability band otherwise. */
export function monitorBarClass(
  cacheRate: number | null | undefined,
  availabilityPercent: number | null | undefined,
): string {
  if (isLowCacheRate(cacheRate)) return 'bg-black dark:ring-1 dark:ring-white/25'
  return availabilityBarClass(availabilityPercent)
}

/**
 * Card cache-rate number colour: a low rate is black (white in dark mode so it
 * stays readable on the dark card surface). Any other value keeps the neutral
 * colour the card used before this rule existed.
 */
export function cacheTextClass(value: number | null | undefined): string {
  if (isLowCacheRate(value)) return 'text-black dark:text-white'
  return 'text-gray-900 dark:text-gray-100'
}

const HISTOGRAM_INF_SENTINEL_MS = 2147483647
const HISTOGRAM_MAX_FINITE_MS = 600000

export function formatMonitorMs(value: number | null | undefined): string {
  if (value == null || !Number.isFinite(value) || value < 0) return '-'
  if (value >= HISTOGRAM_INF_SENTINEL_MS) return `>${HISTOGRAM_MAX_FINITE_MS / 1000}s`
  return value >= 1000 ? `${(value / 1000).toFixed(1)}s` : `${Math.round(value)}ms`
}

export function formatMonitorSuccessRate(successRequests: number, requestCount: number): string {
  if (!requestCount) return '-'
  return formatMonitorPercent(successRequests / requestCount)
}

export function formatMonitorSuccessRateFromError(errorRate: number): string {
  return formatMonitorPercent(1 - (errorRate || 0))
}

/**
 * Map continuous 0–100 score to 11 fine bands for multi-stop green→yellow→red.
 * score10 = best (green), score0 = worst (red).
 */
export function scoreToBand(score: number | null | undefined): HealthScoreBand {
  if (score == null || Number.isNaN(score)) return 'unknown'
  const clamped = Math.max(0, Math.min(100, score))
  // 0–100 → score0..score10 (11 stops for green→yellow→red gradient)
  const band = Math.round(clamped / 10)
  return `score${Math.max(0, Math.min(10, band))}` as HealthScoreBand
}

export type HealthDisplayMode = 'overall' | 'success' | 'ttft' | 'cache'

/** Resolve the score used for a health mode. */
export function healthModeScore(
  health: MonitorHealth,
  mode: HealthDisplayMode,
): number | null {
  if (mode === 'success') {
    return health.error_rate_score ?? null
  }
  if (mode === 'ttft') {
    return health.ttft_score ?? null
  }
  if (mode === 'cache') {
    return health.cache_score ?? null
  }
  return health.score ?? null
}

/**
 * Reports whether a metric bucket/summary has real request samples.
 * Prefers backend-provided `has_samples` (preserved even when hideThroughput=true
 * zeros request_count/rpm/tpm) and falls back to volume signals on legacy payloads.
 */
export function metricHasSamples(
  metrics: Pick<MonitorMetric, 'request_count' | 'rpm' | 'tpm' | 'has_samples'> | null | undefined,
  options?: { allowHiddenThroughputFallback?: boolean },
): boolean {
  if (!metrics) return false
  if (typeof metrics.has_samples === 'boolean') return metrics.has_samples
  if (metrics.request_count > 0 || (metrics.rpm || 0) > 0 || (metrics.tpm || 0) > 0) return true
  return Boolean(options?.allowHiddenThroughputFallback)
}

/**
 * Reports whether a metric bucket/summary has real cache-rate samples.
 * Prefers backend-provided `has_cache_samples` so redacted payloads distinguish
 * "no cache samples" from a real 0% cache hit rate.
 */
export function metricHasCacheSamples(
  metrics: Pick<MonitorMetric, 'has_cache_samples' | 'has_samples'> | null | undefined,
): boolean {
  if (!metrics) return false
  if (typeof metrics.has_cache_samples === 'boolean') return metrics.has_cache_samples
  if (typeof metrics.has_samples === 'boolean' && !metrics.has_samples) return false
  return true
}

export function healthScoreClass(
  health: MonitorHealth,
  mode: HealthDisplayMode,
  requestCount: number,
  hasSamples?: boolean,
  hasCacheSamples?: boolean,
): string {
  if (hasSamples === false) return 'health-unknown'
  if (mode === 'cache' && hasCacheSamples === false) return 'health-unknown'
  const score = healthModeScore(health, mode)
  // Sync-only traffic has no first-token samples. Never paint TTFT as red/empty-fail.
  if (mode === 'ttft' && score == null) return 'health-unknown'
  if (score == null) {
    const hasVolume = typeof hasSamples === 'boolean' ? hasSamples : requestCount > 0
    if (!hasVolume) return 'health-unknown'
    // Fall back to coarse state when score is absent (older payloads).
    const coarse =
      mode === 'success'
        ? health.error_rate
        : mode === 'cache'
          ? health.cache
          : health.overall
    return healthStateClass(coarse)
  }
  return `health-${scoreToBand(score)}`
}

/** Missing first-token samples are "not applicable", not a failed latency budget. */
export function isTtftUnavailable(ttft?: { p50_ms?: number | null; sample_count?: number } | null): boolean {
  if (ttft == null) return true
  return ttft.p50_ms == null
}

export function ttftDisplayState(
  state: HealthState | undefined,
  ttft?: { p50_ms?: number | null; sample_count?: number } | null,
): HealthState | undefined {
  if (isTtftUnavailable(ttft)) return 'unknown'
  return state
}

export function healthStateClass(state: string | undefined): string {
  return `health-${state || 'unknown'}`
}

/** Privacy-safe latency summary: avg + p50 + p90 (no absolute sample counts). */
export function formatLatencyPrivacy(
  p50: number | null | undefined,
  p90: number | null | undefined,
  avg?: number | null | undefined,
  p95?: number | null | undefined,
): string {
  const parts: string[] = []
  if (avg != null) parts.push(`AVG ${formatMonitorMs(avg)}`)
  if (p50 != null) parts.push(`P50 ${formatMonitorMs(p50)}`)
  if (p90 != null) parts.push(`P90 ${formatMonitorMs(p90)}`)
  // p95 only as fallback when p90 missing (older payloads)
  if (p90 == null && p95 != null) parts.push(`P95 ${formatMonitorMs(p95)}`)
  return parts.length ? parts.join(' · ') : '-'
}

/**
 * KPI secondary line for latency: AVG + P90 only (P50 is the primary value).
 * Falls back to P95 when P90 is absent. Delimiter is " · " so MetricCell can
 * split into non-truncated chips.
 */
export function formatLatencyKpiSecondary(
  avg?: number | null | undefined,
  p90?: number | null | undefined,
  p95?: number | null | undefined,
): string {
  const parts: string[] = []
  if (avg != null && Number.isFinite(avg)) parts.push(`AVG ${formatMonitorMs(avg)}`)
  if (p90 != null && Number.isFinite(p90)) parts.push(`P90 ${formatMonitorMs(p90)}`)
  else if (p95 != null && Number.isFinite(p95)) parts.push(`P95 ${formatMonitorMs(p95)}`)
  return parts.length ? parts.join(' · ') : '-'
}

/** Fallback when i18n key is missing; prefer `channelMonitorV2.errorCategories.*`. */
export function monitorErrorCategoryLabel(category: string): string {
  return category
}
