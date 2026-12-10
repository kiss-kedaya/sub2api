import type {
  ZeroOutputClientCancelPolicy,
  ZeroOutputEffectivePolicy,
  ZeroOutputUpstreamProgress,
} from '@/types'

export const ZERO_OUTPUT_EFFECTIVE_POLICIES: readonly ZeroOutputEffectivePolicy[] = [
  'bill_after_accepted',
  'waive_always',
  'bill_always',
] as const

export const ZERO_OUTPUT_CLIENT_CANCEL_POLICIES: readonly ZeroOutputClientCancelPolicy[] = [
  '',
  'bill_after_accepted',
  'waive_always',
  'bill_always',
] as const

export const COMMON_VENDOR_FINGERPRINTS = [
  'new-api',
  'sub2api',
  'openai-official',
  'anthropic-official',
] as const

export const COMMON_RELAY_KEEPALIVE_EVENTS = [
  'response.relay_ready',
  'codex.client.keepalive',
] as const

export const MAX_RELAY_KEEPALIVE_EVENTS = 20
export const MAX_RELAY_KEEPALIVE_EVENT_LENGTH = 64
export const MAX_VENDOR_FINGERPRINT_LENGTH = 32

export const DIAG_FLAG = {
  CLIENT_DISCONNECT: 1 << 0,
  ZERO_OUTPUT_WAIVED: 1 << 1,
  TOKENS_ESTIMATED: 1 << 2,
  HAD_FAILOVER: 1 << 3,
  STREAM_TRUNCATED: 1 << 4,
  CACHE_WARM_GUARDED: 1 << 5,
  UPSTREAM_ACCEPTED: 1 << 6,
  POLICY_REFUSAL: 1 << 7,
  CANCEL_GUARD_TRIGGERED: 1 << 8,
} as const

export type UsageDiagFlagKey =
  | 'client_disconnect'
  | 'zero_output_waived'
  | 'tokens_estimated'
  | 'had_failover'
  | 'stream_truncated'
  | 'cache_warm_guarded'
  | 'upstream_accepted'
  | 'policy_refusal'
  | 'cancel_guard_triggered'

export type UsageDiagFlagTone = 'amber' | 'emerald' | 'sky' | 'orange' | 'rose' | 'violet' | 'neutral'

export interface UsageDiagFlagMeta {
  bit: number
  key: UsageDiagFlagKey
  i18nKey: string
  tone: UsageDiagFlagTone
}

export const USAGE_DIAG_FLAG_DEFS: readonly UsageDiagFlagMeta[] = [
  { bit: DIAG_FLAG.ZERO_OUTPUT_WAIVED, key: 'zero_output_waived', i18nKey: 'admin.usage.diagFlags.zeroOutputWaived', tone: 'emerald' },
  { bit: DIAG_FLAG.CLIENT_DISCONNECT, key: 'client_disconnect', i18nKey: 'admin.usage.diagFlags.clientDisconnect', tone: 'amber' },
  { bit: DIAG_FLAG.UPSTREAM_ACCEPTED, key: 'upstream_accepted', i18nKey: 'admin.usage.diagFlags.upstreamAccepted', tone: 'sky' },
  { bit: DIAG_FLAG.CANCEL_GUARD_TRIGGERED, key: 'cancel_guard_triggered', i18nKey: 'admin.usage.diagFlags.cancelGuardTriggered', tone: 'rose' },
  { bit: DIAG_FLAG.CACHE_WARM_GUARDED, key: 'cache_warm_guarded', i18nKey: 'admin.usage.diagFlags.cacheWarmGuarded', tone: 'violet' },
  { bit: DIAG_FLAG.POLICY_REFUSAL, key: 'policy_refusal', i18nKey: 'admin.usage.diagFlags.policyRefusal', tone: 'rose' },
  { bit: DIAG_FLAG.STREAM_TRUNCATED, key: 'stream_truncated', i18nKey: 'admin.usage.diagFlags.streamTruncated', tone: 'orange' },
  { bit: DIAG_FLAG.HAD_FAILOVER, key: 'had_failover', i18nKey: 'admin.usage.diagFlags.hadFailover', tone: 'amber' },
  { bit: DIAG_FLAG.TOKENS_ESTIMATED, key: 'tokens_estimated', i18nKey: 'admin.usage.diagFlags.tokensEstimated', tone: 'neutral' },
] as const

export function decodeUsageDiagFlags(flags: number | null | undefined): UsageDiagFlagMeta[] {
  if (typeof flags !== 'number' || !Number.isFinite(flags) || flags <= 0) return []
  const mask = Math.trunc(flags)
  return USAGE_DIAG_FLAG_DEFS.filter((def) => (mask & def.bit) !== 0)
}

export function diagFlagToneClass(tone: UsageDiagFlagTone): string {
  switch (tone) {
    case 'emerald':
      return 'bg-emerald-50 text-emerald-700 ring-1 ring-inset ring-emerald-200 dark:bg-emerald-500/15 dark:text-emerald-300 dark:ring-emerald-500/30'
    case 'amber':
      return 'bg-amber-50 text-amber-800 ring-1 ring-inset ring-amber-200 dark:bg-amber-500/15 dark:text-amber-300 dark:ring-amber-500/30'
    case 'sky':
      return 'bg-sky-50 text-sky-700 ring-1 ring-inset ring-sky-200 dark:bg-sky-500/15 dark:text-sky-300 dark:ring-sky-500/30'
    case 'orange':
      return 'bg-orange-50 text-orange-800 ring-1 ring-inset ring-orange-200 dark:bg-orange-500/15 dark:text-orange-300 dark:ring-orange-500/30'
    case 'rose':
      return 'bg-rose-50 text-rose-700 ring-1 ring-inset ring-rose-200 dark:bg-rose-500/15 dark:text-rose-300 dark:ring-rose-500/30'
    case 'violet':
      return 'bg-violet-50 text-violet-700 ring-1 ring-inset ring-violet-200 dark:bg-violet-500/15 dark:text-violet-300 dark:ring-violet-500/30'
    default:
      return 'bg-elevated text-toned ring-1 ring-inset ring-default'
  }
}

export function normalizeZeroOutputEffectivePolicy(
  value: unknown,
  fallback: ZeroOutputEffectivePolicy = 'bill_after_accepted',
): ZeroOutputEffectivePolicy {
  if (typeof value !== 'string') return fallback
  const trimmed = value.trim().toLowerCase()
  if (trimmed === 'waive_always' || trimmed === 'bill_after_accepted' || trimmed === 'bill_always') {
    return trimmed
  }
  return fallback
}

export function normalizeZeroOutputClientCancelPolicy(value: unknown): ZeroOutputClientCancelPolicy {
  if (typeof value !== 'string') return ''
  const trimmed = value.trim().toLowerCase()
  if (trimmed === 'waive_always' || trimmed === 'bill_after_accepted' || trimmed === 'bill_always') {
    return trimmed
  }
  return ''
}

export function normalizeRelayKeepaliveEvents(values: unknown): string[] {
  if (!Array.isArray(values)) return []
  const seen = new Set<string>()
  const result: string[] = []
  for (const item of values) {
    if (typeof item !== 'string') continue
    const cleaned = item.trim().toLowerCase()
    if (!cleaned || cleaned.length > MAX_RELAY_KEEPALIVE_EVENT_LENGTH) continue
    if (seen.has(cleaned)) continue
    seen.add(cleaned)
    result.push(cleaned)
    if (result.length >= MAX_RELAY_KEEPALIVE_EVENTS) break
  }
  return result
}

export function parseRelayKeepaliveEventInput(raw: string): string[] {
  return normalizeRelayKeepaliveEvents(
    raw
      .split(/[\s,;，；]+/)
      .map((part) => part.trim())
      .filter(Boolean),
  )
}

export function normalizeVendorFingerprint(value: unknown): string {
  if (typeof value !== 'string') return ''
  return value.trim().toLowerCase().slice(0, MAX_VENDOR_FINGERPRINT_LENGTH)
}

export function normalizeUpstreamProgress(value: unknown): ZeroOutputUpstreamProgress | '' {
  if (typeof value !== 'string') return ''
  const trimmed = value.trim().toLowerCase()
  if (trimmed === 'none' || trimmed === 'accepted' || trimmed === 'delivered') {
    return trimmed
  }
  return ''
}

export function formatDiagnosticBytes(bytes: number | null | undefined): string {
  if (typeof bytes !== 'number' || !Number.isFinite(bytes) || bytes <= 0) return '0 B'
  if (bytes < 1024) return `${Math.trunc(bytes)} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / (1024 * 1024)).toFixed(2)} MB`
}

export function stringArraysEqual(a: readonly string[], b: readonly string[]): boolean {
  if (a.length !== b.length) return false
  for (let i = 0; i < a.length; i += 1) {
    if (a[i] !== b[i]) return false
  }
  return true
}
