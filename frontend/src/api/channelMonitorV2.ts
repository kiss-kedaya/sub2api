import { apiClient } from './client'

export type MonitorRange = '90m' | '24h' | '7d' | '30d'
export type HealthState = 'unknown' | 'healthy' | 'warning' | 'critical'
/** Fine-grained score band for multi-stop green→yellow→red gradients (score0..score10). */
export type HealthScoreBand =
  | 'unknown'
  | 'score0'
  | 'score1'
  | 'score2'
  | 'score3'
  | 'score4'
  | 'score5'
  | 'score6'
  | 'score7'
  | 'score8'
  | 'score9'
  | 'score10'
export type MonitorMatrixGroupBy = 'platform' | 'platform_group' | 'platform_model' | 'platform_group_model'

export interface MonitorFilter {
  range: MonitorRange
  platforms: string[]
  groupIds: number[]
  models: string[]
}

export interface LatencyMetric {
  sample_count: number
  p50_ms: number | null
  p90_ms?: number | null
  p95_ms: number | null
  avg_ms: number | null
}

export interface MonitorMetric {
  success_requests: number
  error_requests: number
  request_count: number
  token_count: number
  rpm: number
  tpm: number
  error_rate: number
  cache_rate: number
  cache_rate_numerator: number
  cache_rate_denominator: number
  has_samples?: boolean
  has_cache_samples?: boolean
  ttft: LatencyMetric
  duration: LatencyMetric
  upstream_affected_requests?: number
  upstream_attempt_count?: number
}

export interface MonitorHealth {
  overall: HealthState
  error_rate: HealthState
  ttft: HealthState
  cache?: HealthState
  /** 0–100 blended score when samples are sufficient. */
  score?: number | null
  error_rate_score?: number | null
  ttft_score?: number | null
  cache_score?: number | null
  minimum_sample: number
  thresholds?: {
    minimum_sample?: number
    warning_error_rate: number
    critical_error_rate: number
    target_ttft_ms: number
    warning_ttft_ms: number
    critical_ttft_ms: number
    warning_cache_rate?: number
    critical_cache_rate?: number
    error_weight: number
    ttft_weight: number
    cache_weight?: number
  }
}

/** First-upgrade historical fill for 90m/24h/7d/30d; omitted when complete. */
export interface MonitorBootstrap {
  active: boolean
  progress_percent: number
  covered_from?: string
  target_start?: string
}

export interface MonitorCoverage {
  requested_start: string
  /** Exclusive upper bound of the UI-selected range (filter end). */
  requested_end?: string
  coverage_start: string
  data_through: string
  computed_at: string
  aggregation_lag_seconds: number
  coverage_complete: boolean
  bucket_seconds: number
  /** Present while initial aggregation has not covered the 30d product window. */
  bootstrap?: MonitorBootstrap | null
}

export interface MonitorConfig {
  version: number
  enabled: boolean
  refresh_interval_seconds: 60 | 300
  platforms: Array<{ platform: string; enabled: boolean; models: string[] }>
  group_ids: number[]
  health_thresholds: {
    minimum_sample: number
    warning_error_rate: number
    critical_error_rate: number
    target_ttft_ms: number
    warning_ttft_ms: number
    critical_ttft_ms: number
    warning_cache_rate: number
    critical_cache_rate: number
    error_weight: number
    ttft_weight: number
    cache_weight: number
  }
  /** Categories excluded from error_rate / health; still listed in error breakdown. */
  ignored_error_categories?: string[]
}

/** Ordered taxonomy mirrored from backend ChannelMonitorV2ErrorCategories. */
export const MONITOR_ERROR_CATEGORIES = [
  'content_policy',
  'authentication',
  'context_limit',
  'invalid_request',
  'model_unsupported',
  'group_access',
  'quota_or_balance',
  'account_pool_unavailable',
  'rate_or_capacity',
  'timeout',
  'transport_or_stream',
  'upstream_forbidden',
  'not_found',
  'client_cancelled',
  'upstream_5xx',
  'internal',
  'other',
] as const

export type MonitorErrorCategory = (typeof MONITOR_ERROR_CATEGORIES)[number]

export interface MonitorSnapshot {
  config: MonitorConfig
  coverage: MonitorCoverage
  metrics: MonitorMetric
  health: MonitorHealth
  trend: Array<{ bucket_start: string; metrics: MonitorMetric; health: MonitorHealth }>
}

export interface MonitorMatrixBucket {
  bucket_start: string
  metrics: MonitorMetric
  health: MonitorHealth
}

/** One bucket of a group's degradation (降智) probe history. */
export interface MonitorQualityBucket {
  bucket_start: string
  checked: number
  degraded: number
}

export interface MonitorMatrixRow {
  platform: string
  group_id?: number
  group_name?: string
  display_order?: number
  model?: string
  metrics: MonitorMetric
  health: MonitorHealth
  buckets: MonitorMatrixBucket[]
  /**
   * Degradation probe history for this group, aligned to the selected range.
   * Only present when degradation detection is enabled for the group.
   */
  quality_buckets?: MonitorQualityBucket[]
  /** True when degradation detection is on for this group (even with no probes yet). */
  quality_enabled?: boolean
}

export interface MonitorMatrixResponse {
  coverage: MonitorCoverage
  group_by: MonitorMatrixGroupBy
  items: MonitorMatrixRow[]
}

export interface MonitorDimensions {
  platforms: Array<{ value: string; label: string; request_count: number }>
  groups: Array<{ id: number; name: string; platform?: string; request_count: number }>
  models: Array<{ value: string; label: string; platform?: string; request_count: number }>
}

export interface MonitorModelRow { platform: string; model: string; metrics: MonitorMetric; health: MonitorHealth }
export interface MonitorErrorRow {
  category: string
  count: number
  rate: number
  details?: Array<{
    platform?: string
    model?: string
    error_type?: string
    status_code?: number
    upstream_status_code?: number
    message?: string
    count: number
  }>
  /** true when category is in config.ignored_error_categories */
  ignored?: boolean
}
export interface MonitorUserRow {
  user_id?: number
  rank: number
  email?: string
  username?: string
  display_label: string
  is_self: boolean
  can_drilldown: boolean
  metrics: MonitorMetric
}

function params(filter: MonitorFilter) {
  return {
    range: filter.range,
    platform: filter.platforms.length ? filter.platforms : undefined,
    group_id: filter.groupIds.length ? filter.groupIds : undefined,
    model: filter.models.length ? filter.models : undefined,
  }
}

export function repeatedArrayParamsSerializer(values: Record<string, unknown>): string {
  const search = new URLSearchParams()
  for (const [key, rawValue] of Object.entries(values)) {
    if (rawValue == null || rawValue === '') continue
    const entries = Array.isArray(rawValue) ? rawValue : [rawValue]
    for (const value of entries) {
      if (value != null && value !== '') search.append(key, String(value))
    }
  }
  return search.toString()
}

const requestConfig = (filter: MonitorFilter, signal?: AbortSignal, extraParams: Record<string, unknown> = {}) => ({
  params: { ...params(filter), ...extraParams },
  paramsSerializer: { serialize: repeatedArrayParamsSerializer },
  signal,
})

export type MonitorScope = 'user' | 'admin' | 'subsite' | `/${string}`

async function resolveBase(scope: boolean | MonitorScope = false): Promise<string> {
  if (typeof scope === 'string' && scope.startsWith('/')) return scope.replace(/\/+$/, '')
  if (scope === true || scope === 'admin') return '/admin/channel-monitor-v2'
  if (!scope || scope === 'user') return '/channel-monitor-v2'
  const { resolveScopedMonitorV2Base } = await import('./subsiteMonitorV2Scope')
  return resolveScopedMonitorV2Base(scope)
}

export async function getDimensions(filter: MonitorFilter, scope: boolean | MonitorScope = false, signal?: AbortSignal) {
  const basePath = await resolveBase(scope)
  const { data } = await apiClient.get<MonitorDimensions>(`${basePath}/dimensions`, requestConfig(filter, signal))
  return data
}
export async function getSnapshot(filter: MonitorFilter, scope: boolean | MonitorScope = false, signal?: AbortSignal) {
  const basePath = await resolveBase(scope)
  const { data } = await apiClient.get<MonitorSnapshot>(`${basePath}/snapshot`, requestConfig(filter, signal))
  return data
}
export async function getMatrix(filter: MonitorFilter, groupBy: MonitorMatrixGroupBy, scope: boolean | MonitorScope = false, signal?: AbortSignal) {
  const basePath = await resolveBase(scope)
  const { data } = await apiClient.get<MonitorMatrixResponse>(`${basePath}/matrix`, requestConfig(filter, signal, { group_by: groupBy }))
  return data
}
export async function getModels(filter: MonitorFilter, scope: boolean | MonitorScope = false, signal?: AbortSignal) {
  const basePath = await resolveBase(scope)
  const { data } = await apiClient.get<{ coverage: MonitorCoverage; items: MonitorModelRow[] }>(`${basePath}/models`, requestConfig(filter, signal))
  return data
}
export async function getErrors(filter: MonitorFilter, scope: boolean | MonitorScope = false, signal?: AbortSignal) {
  const basePath = await resolveBase(scope)
  const { data } = await apiClient.get<{ coverage: MonitorCoverage; items: MonitorErrorRow[] }>(`${basePath}/errors`, requestConfig(filter, signal))
  return data
}
export async function getUsers(filter: MonitorFilter, scope: boolean | MonitorScope = false, signal?: AbortSignal) {
  const basePath = await resolveBase(scope)
  const { data } = await apiClient.get<{ coverage: MonitorCoverage; items: MonitorUserRow[] }>(`${basePath}/users`, requestConfig(filter, signal))
  return data
}
export async function getConfig() {
  const { data } = await apiClient.get<MonitorConfig>('/admin/channel-monitor-v2/config')
  return data
}
export async function updateConfig(config: MonitorConfig) {
  const { data } = await apiClient.put<MonitorConfig>('/admin/channel-monitor-v2/config', config)
  return data
}

/** One historical degradation probe that produced a verdict (success/degraded). */
export interface MonitorQualityEvent {
  quality_provider?: 'pelican' | 'chanshui' | 'probe'
  audit_summary?: {
    score: number | null
    candidate_model: string
    sections: { name: string; status: string; score: number | null }[]
  }
  id: number
  group_id: number
  model_id: string
  status: 'success' | 'degraded'
  error_message: string
  created_at: string
}

export async function getQualityEvents(
  groupId: number,
  limit = 30,
  signal?: AbortSignal,
  scope: boolean | MonitorScope = false,
) {
  const basePath = await resolveBase(scope)
  const { data } = await apiClient.get<{ group_id: number; events: MonitorQualityEvent[] }>(
    `${basePath}/quality-events`,
    { params: { group_id: groupId, limit }, signal },
  )
  return data?.events ?? []
}

export async function getQualityArtwork(
  groupId: number,
  resultId: number,
  signal?: AbortSignal,
  scope: boolean | MonitorScope = false,
) {
  const basePath = await resolveBase(scope)
  const { data } = await apiClient.get<{ response_text: string }>(
    `${basePath}/quality-events/${resultId}/artwork`,
    { params: { group_id: groupId }, signal },
  )
  return typeof data?.response_text === 'string' ? data.response_text : ''
}
