/**
 * Shared formatting helpers for channel monitor views (V2/V3).
 *
 * Centralises:
 *  - provider label + badge class + gradient lookups
 *  - latency / percent / relative time formatting
 *
 * i18n keys live under `monitorCommon.*`.
 */

import { useI18n } from 'vue-i18n'
import {
  PROVIDER_OPENAI,
  PROVIDER_ANTHROPIC,
  PROVIDER_GEMINI,
  PROVIDER_GROK,
  PROVIDER_ANTIGRAVITY,
  PROVIDER_KIMI,
  PROVIDER_ZHIPU,
  PROVIDER_DEEPSEEK,
  PROVIDER_MINIMAX,
  PROVIDERS,
  type Provider,
} from '@/constants/channelMonitor'
import { GROUP_PLATFORM_OPTIONS } from '@/constants/platforms'

const PLATFORM_FALLBACK_LABELS: Record<string, string> = {
  ...Object.fromEntries(GROUP_PLATFORM_OPTIONS.map((option) => [option.value, option.label])),
  kiro: 'Kiro',
}

const NEUTRAL_BADGE = 'bg-gray-100 text-gray-800 dark:bg-dark-700 dark:text-gray-300'

/** Availability HSL hue multiplier: 0%=red(0) / 50%=yellow(60) / 100%=green(120). */
const HSL_HUE_PER_PERCENT = 1.2
const HSL_SATURATION = 72
const HSL_LIGHTNESS = 42

export function useChannelMonitorFormat() {
  const { t } = useI18n()

  function providerLabel(p: Provider | string): string {
    if (PROVIDERS.includes(p as Provider)) {
      return t(`monitorCommon.providers.${p}`)
    }
    return PLATFORM_FALLBACK_LABELS[p] || p || '-'
  }

  function providerBadgeClass(p: Provider | string): string {
    switch (p) {
      case PROVIDER_OPENAI:
        return 'bg-emerald-100 text-emerald-700 dark:bg-emerald-500/15 dark:text-emerald-300'
      case PROVIDER_ANTHROPIC:
        return 'bg-orange-100 text-orange-700 dark:bg-orange-500/15 dark:text-orange-300'
      case PROVIDER_GEMINI:
        return 'bg-sky-100 text-sky-700 dark:bg-sky-500/15 dark:text-sky-300'
      case PROVIDER_GROK:
        return 'bg-zinc-100 text-zinc-700 dark:bg-zinc-500/15 dark:text-zinc-300'
      case PROVIDER_ANTIGRAVITY:
        return 'bg-purple-100 text-purple-700 dark:bg-purple-500/15 dark:text-purple-300'
      case PROVIDER_KIMI:
        return 'bg-pink-100 text-pink-700 dark:bg-pink-500/15 dark:text-pink-300'
      case PROVIDER_ZHIPU:
        return 'bg-indigo-100 text-indigo-700 dark:bg-indigo-500/15 dark:text-indigo-300'
      case PROVIDER_DEEPSEEK:
        return 'bg-teal-100 text-teal-700 dark:bg-teal-500/15 dark:text-teal-300'
      case PROVIDER_MINIMAX:
        return 'bg-rose-100 text-rose-700 dark:bg-rose-500/15 dark:text-rose-300'
      default:
        return NEUTRAL_BADGE
    }
  }

  function formatLatency(ms: number | null | undefined): string {
    if (ms == null) return t('monitorCommon.latencyEmpty')
    return String(Math.round(ms))
  }

  function formatPercent(v: number | null | undefined): string {
    if (v == null || Number.isNaN(v)) return '-'
    return `${v.toFixed(2)}%`
  }

  function formatRelativeTime(iso: string | null | undefined): string {
    if (!iso) return t('monitorCommon.latencyEmpty')
    const ts = Date.parse(iso)
    if (Number.isNaN(ts)) return t('monitorCommon.latencyEmpty')
    const diffSec = Math.max(0, Math.floor((Date.now() - ts) / 1000))
    if (diffSec < 60) return t('monitorCommon.relativeSecondsAgo', { n: diffSec })
    const diffMin = Math.floor(diffSec / 60)
    if (diffMin < 60) return t('monitorCommon.relativeMinutesAgo', { n: diffMin })
    const diffHour = Math.floor(diffMin / 60)
    if (diffHour < 24) return t('monitorCommon.relativeHoursAgo', { n: diffHour })
    const diffDay = Math.floor(diffHour / 24)
    return t('monitorCommon.relativeDaysAgo', { n: diffDay })
  }

  return {
    providerLabel,
    providerBadgeClass,
    formatLatency,
    formatPercent,
    formatRelativeTime,
  }
}

/**
 * Map availability percent to an HSL colour (red -> yellow -> green).
 * Returns undefined for null/NaN so callers can fall back to a neutral colour.
 */
export function hslForPct(pct: number | null | undefined): string | undefined {
  if (pct === null || pct === undefined || Number.isNaN(pct)) return undefined
  const clamped = Math.max(0, Math.min(100, pct))
  const hue = clamped * HSL_HUE_PER_PERCENT
  return `hsl(${hue} ${HSL_SATURATION}% ${HSL_LIGHTNESS}%)`
}

/**
 * Tailwind gradient class for the provider icon tile background.
 */
export function providerGradient(provider: string): string {
  switch (provider) {
    case PROVIDER_OPENAI:
      return 'bg-linear-to-br/srgb from-emerald-50 to-emerald-100 dark:from-emerald-500/10 dark:to-emerald-500/20'
    case PROVIDER_ANTHROPIC:
      return 'bg-linear-to-br/srgb from-orange-50 to-amber-100 dark:from-orange-500/10 dark:to-amber-500/20'
    case PROVIDER_GEMINI:
      return 'bg-linear-to-br/srgb from-sky-50 to-indigo-100 dark:from-sky-500/10 dark:to-indigo-500/20'
    case PROVIDER_GROK:
      return 'bg-linear-to-br/srgb from-zinc-50 to-neutral-200 dark:from-zinc-500/10 dark:to-neutral-500/20'
    case PROVIDER_ANTIGRAVITY:
      return 'bg-linear-to-br/srgb from-purple-50 to-purple-100 dark:from-purple-500/10 dark:to-purple-500/20'
    case PROVIDER_KIMI:
      return 'bg-linear-to-br/srgb from-pink-50 to-pink-100 dark:from-pink-500/10 dark:to-pink-500/20'
    case PROVIDER_ZHIPU:
      return 'bg-linear-to-br/srgb from-indigo-50 to-indigo-100 dark:from-indigo-500/10 dark:to-indigo-500/20'
    case PROVIDER_DEEPSEEK:
      return 'bg-linear-to-br/srgb from-teal-50 to-teal-100 dark:from-teal-500/10 dark:to-teal-500/20'
    case PROVIDER_MINIMAX:
      return 'bg-linear-to-br/srgb from-rose-50 to-rose-100 dark:from-rose-500/10 dark:to-rose-500/20'
    default:
      return 'bg-linear-to-br/srgb from-muted to-elevated'
  }
}
