import { apiClient } from '../client'
// 上游监控页首屏的只读聚合/列表：静默降级，不弹 TOTP。
import { SILENT_STEP_UP } from '../silentStepUp'

export type UpstreamBalanceStatus = 'ok' | 'pending' | 'stale' | 'failed' | 'unsupported' | 'unknown'

export type UpstreamBalanceDedupMode = 'site' | 'wallet' | 'account'

export type UpstreamSiteKind = 'sub2api' | 'newapi' | 'openai_compatible' | 'official' | 'custom'

export interface UpstreamMonitorAccount {
  account_id: number
  name: string
  notes?: string
  platform: string
  type: string
  status: string
  upstream_kind?: UpstreamSiteKind | string
  balance: number | null
  wallet_balance?: number | null
  wallet_status?: 'available' | 'forbidden' | 'unlimited' | string
  unit_assumed?: boolean
  unlimited: boolean
  unit: string
  balance_status: UpstreamBalanceStatus
  balance_read_at: string | null
  balance_fresh_until: string | null
  balance_error?: string
  rate: number | null
  rate_status?: string
  rate_synced?: number | null
  rate_read_at: string | null
  rate_error?: string
  rate_sync_enabled: boolean
  last_sampled_at?: string | null
  alert_threshold?: number | null
  alert_enabled?: boolean
  usage?: UpstreamUsageSummary | null
}

export interface UpstreamUsageWindow {
  window: string
  limit: number
  used: number
  remaining: number
  remaining_pct: number
  reset_at?: string | null
}

export interface UpstreamUsageSummary {
  mode?: string
  key_status?: string
  plan_name?: string
  unit?: string
  unlimited?: boolean
  limit?: number | null
  used?: number | null
  remaining?: number | null
  min_remaining_pct?: number | null
  windows?: UpstreamUsageWindow[]
  expires_at?: string | null
  received_at?: string | null
  status?: string
}

export interface UpstreamCurrencyTotal {
  unit: string
  total: number
  accounts: number
  unique_wallets?: number
  unique_sites?: number
  collapsed_accounts?: number
  dedup_mode?: 'exact' | 'site' | 'partial' | 'account' | string
}

export interface UpstreamSpendTotal {
  unit: string
  today: number
  last_7_days: number
  last_30_days: number
}

export interface UpstreamMonitorOverview {
  generated_at: string
  total_accounts: number
  with_balance: number
  healthy: number
  pending?: number
  stale: number
  failed: number
  unsupported: number
  unknown?: number
  rate_known: number
  rate_changes_24h: number
  currencies: UpstreamCurrencyTotal[]
  attention: UpstreamMonitorAccount[]
  last_sample_at?: string | null
  spend: UpstreamSpendTotal[]
  open_alerts: number
  unique_wallets?: number
  unique_sites?: number
  dedup_mode?: UpstreamBalanceDedupMode | 'exact' | 'partial' | string
  alert_window_days?: number
  open_alerts_by_kind?: Record<string, number>
  alert_counts?: Record<string, number>
  retryable_ids?: number[]
}

export interface UpstreamMonitorPoint {
  balance: number
  unit: string
  sampled_at: string
}

export interface UpstreamTrendPoint {
  day: string
  unit: string
  spend: number
  balance_close?: number | null
  accounts: number
}

export interface UpstreamRateChange {
  id: number
  account_id: number
  name: string
  old_rate: number
  new_rate: number
  change_pct: number
  changed_at: string
}

export type UpstreamAlertKind =
  | 'balance_low'
  | 'balance_depleted'
  | 'rate_jump'
  | 'quota_low'
  | 'subscription_expiring'

export interface UpstreamAlert {
  id: number
  account_id: number
  name: string
  kind: UpstreamAlertKind
  level: 'warning' | 'critical' | string
  balance?: number | null
  threshold?: number | null
  unit: string
  old_rate?: number | null
  new_rate?: number | null
  message: string
  created_at: string
  acked_at?: string | null
}

export interface UpstreamAlertRule {
  account_id: number
  threshold: number
  unit: string
  rate_min_pct: number
  usage_min_pct: number
  expire_days: number
  enabled: boolean
  updated_at: string
}

export interface PageResult<T> {
  items: T[]
  total: number
  page: number
  page_size: number
  pages: number
}

export interface AccountQuery {
  page: number
  pageSize: number
  search?: string
  balanceStatus?: string
  platform?: string
  sort?: string
  accountId?: number
  hasBalance?: boolean
}

export interface RateQuery {
  page: number
  pageSize: number
  days?: number
  accountId?: number
  minPct?: number
}

export interface AlertQuery {
  page: number
  pageSize: number
  days?: number
  status?: string
  kind?: string
  accountId?: number
}

export async function getOverview(dedupMode?: UpstreamBalanceDedupMode): Promise<UpstreamMonitorOverview> {
  const { data } = await apiClient.get<UpstreamMonitorOverview>(
    '/admin/upstream-monitor/overview',
    dedupMode ? { ...SILENT_STEP_UP, params: { dedup_mode: dedupMode } } : SILENT_STEP_UP
  )
  return data
}

export async function listAccounts(
  query: AccountQuery,
  options?: { signal?: AbortSignal }
): Promise<PageResult<UpstreamMonitorAccount>> {
  const { data } = await apiClient.get<PageResult<UpstreamMonitorAccount>>('/admin/upstream-monitor/accounts', {
    ...SILENT_STEP_UP,
    signal: options?.signal,
    params: {
      page: query.page,
      page_size: query.pageSize,
      search: query.search || undefined,
      balance_status: query.balanceStatus || undefined,
      platform: query.platform || undefined,
      sort: query.sort || undefined,
      account_id: query.accountId || undefined,
      has_balance: query.hasBalance ? 'true' : undefined,
    },
  })
  return data
}

export async function getHistory(accountId: number, days = 7): Promise<{ account_id: number; days: number; points: UpstreamMonitorPoint[] }> {
  const { data } = await apiClient.get<{ account_id: number; days: number; points: UpstreamMonitorPoint[] }>(
    `/admin/upstream-monitor/accounts/${accountId}/history`,
    { ...SILENT_STEP_UP, params: { days } }
  )
  return data
}

export async function getTrend(
  days = 7,
  dedupMode?: UpstreamBalanceDedupMode
): Promise<{ days: number; dedup_mode?: UpstreamBalanceDedupMode; points: UpstreamTrendPoint[] }> {
  const { data } = await apiClient.get<{ days: number; dedup_mode?: UpstreamBalanceDedupMode; points: UpstreamTrendPoint[] }>('/admin/upstream-monitor/trend', {
    ...SILENT_STEP_UP,
    params: { days, ...(dedupMode ? { dedup_mode: dedupMode } : {}) },
  })
  return data
}

export async function listRateChanges(query: RateQuery): Promise<PageResult<UpstreamRateChange>> {
  const { data } = await apiClient.get<PageResult<UpstreamRateChange>>('/admin/upstream-monitor/rate-changes', {
    ...SILENT_STEP_UP,
    params: {
      page: query.page,
      page_size: query.pageSize,
      days: query.days ?? 7,
      account_id: query.accountId || undefined,
      min_pct: query.minPct || undefined,
    },
  })
  return data
}

export async function listAlerts(
  query: AlertQuery,
  options?: { signal?: AbortSignal }
): Promise<PageResult<UpstreamAlert>> {
  const { data } = await apiClient.get<PageResult<UpstreamAlert>>('/admin/upstream-monitor/alerts', {
    ...SILENT_STEP_UP,
    signal: options?.signal,
    params: {
      page: query.page,
      page_size: query.pageSize,
      days: query.days ?? 90,
      status: query.status && query.status !== 'all' ? query.status : undefined,
      kind: query.kind && query.kind !== 'all' ? query.kind : undefined,
      account_id: query.accountId || undefined,
    },
  })
  return data
}

export async function ackAlert(id: number): Promise<{ id: number; acked: boolean }> {
  const { data } = await apiClient.post<{ id: number; acked: boolean }>(`/admin/upstream-monitor/alerts/${id}/ack`)
  return data
}

export interface AckAlertsBatchPayload {
  ids?: number[]
  kind?: string
  all_open?: boolean
  before_days?: number
  account_id?: number
}

export async function ackAlertsBatch(payload: AckAlertsBatchPayload): Promise<{ acked_count: number }> {
  const { data } = await apiClient.post<{ acked_count: number }>('/admin/upstream-monitor/alerts/ack-batch', payload)
  return data
}

export interface ProbeUnhealthyPayload {
  statuses?: string[]
  limit?: number
  account_ids?: number[]
}

export interface ProbeUnhealthyResult {
  requested?: number
  probed?: number
  succeeded?: number
  failed?: number
  sampled?: number
  account_ids?: number[]
  results?: Array<{ account_id: number; ok?: boolean; error?: string }>
}

export async function probeUnhealthyAccounts(
  payload: ProbeUnhealthyPayload = { statuses: ['failed', 'stale'], limit: 20 }
): Promise<ProbeUnhealthyResult> {
  const { data } = await apiClient.post<ProbeUnhealthyResult>('/admin/upstream-monitor/probe-unhealthy', payload)
  return data
}

export async function listAlertRules(): Promise<{ items: UpstreamAlertRule[] }> {
  const { data } = await apiClient.get<{ items: UpstreamAlertRule[] }>('/admin/upstream-monitor/alert-rules', SILENT_STEP_UP)
  return data
}

export async function saveAlertRule(rule: {
  account_id: number
  threshold: number
  unit: string
  rate_min_pct: number
  usage_min_pct: number
  expire_days: number
  enabled: boolean
}): Promise<UpstreamAlertRule> {
  const { data } = await apiClient.put<UpstreamAlertRule>('/admin/upstream-monitor/alert-rules', rule)
  return data
}

export async function deleteAlertRule(accountId: number): Promise<{ account_id: number; deleted: boolean }> {
  const { data } = await apiClient.delete<{ account_id: number; deleted: boolean }>(`/admin/upstream-monitor/alert-rules/${accountId}`)
  return data
}

export async function exportMonitorCsv(query: Omit<AccountQuery, 'page' | 'pageSize'>): Promise<Blob> {
  const { data } = await apiClient.get('/admin/upstream-monitor/export', {
    params: {
      search: query.search || undefined,
      balance_status: query.balanceStatus || undefined,
      platform: query.platform || undefined,
      sort: query.sort || undefined,
    },
    responseType: 'blob',
  })
  return data as Blob
}

export async function sampleNow(): Promise<{ scanned: number; sampled: number; rate_changes: number; alerts: number }> {
  const { data } = await apiClient.post<{ scanned: number; sampled: number; rate_changes: number; alerts: number }>(
    '/admin/upstream-monitor/sample'
  )
  return data
}
