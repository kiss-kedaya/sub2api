import { apiClient } from '../client'
export type AccountOpsWebhookProvider = 'wecom' | 'dingtalk' | 'feishu' | 'bark' | 'custom'
export interface AccountOpsWebhook {
  id: string
  name?: string
  provider: AccountOpsWebhookProvider
  enabled: boolean
  url_configured?: boolean
  secret_configured?: boolean
  message_template?: string
}
export interface AccountOpsWebhookInput {
  id: string
  name?: string
  provider?: AccountOpsWebhookProvider | 'auto'
  enabled: boolean
  url?: string
  secret?: string
  clear_secret?: boolean
  message_template?: string
}
export interface AccountOpsBalanceThreshold {
  account_id: number
  enabled: boolean
  threshold: number
  unit: string
  notify_alert?: boolean
  notify_recovery?: boolean
  repeat_minutes?: number
  eta_enabled?: boolean
  eta_tiers?: number[]
}
export interface AccountOpsQuotaThreshold {
  account_id: number
  enabled: boolean
  threshold_percent: number
  window: string
  notify_alert?: boolean
  notify_recovery?: boolean
}
export type AccountOpsObservationStatus = 'ok' | 'stale' | 'failed' | 'unsupported' | 'unknown' | 'disabled' | 'pending' | 'forbidden' | 'unlimited' | 'invalid_key' | 'ip_forbidden' | 'rate_limited'
export type AccountOpsEtaConfidence = 'calibrated' | 'gateway_only' | 'probe_only' | 'uncalibrated' | 'insufficient' | 'idle'
export interface AccountOpsThresholdAccount {
  account_id: number
  account_name: string
  group_id?: string
  group_name?: string
  group_mode?: 'auto' | 'manual' | 'account'
  platform: string
  type: 'apikey' | 'oauth'
  balance: number | null
  key_balance?: number
  key_unlimited?: boolean
  wallet_balance?: number
  wallet_status?: 'available' | 'forbidden' | 'unlimited'
  wallet_identity?: string
  upstream_kind?: string
  balance_reason?: string
  unit: string
  balance_status: AccountOpsObservationStatus
  received_at: string | null
  usage_windows: Array<{
    window: string
    label: string
    used_percent: number | null
    status: AccountOpsObservationStatus
    observed_at?: string
    resets_at?: string
  }>
  burn_rate_per_min?: number
  burn_rate_5m?: number
  burn_rate_15m?: number
  burn_rate_probe?: number
  estimated_balance?: number
  eta_minutes?: number
  eta_confidence?: AccountOpsEtaConfidence
  eta_unit_factor?: number
  lowest_tier_notified?: number
  rate_updated_at?: string | null
  next_alert_at?: string | null
  repeat_count?: number
  upstream_alert_enabled?: boolean
}
export interface AccountOpsGroup {
  id: string
  name: string
  default_name: string
  provider: string
  site: string
  mode: 'auto' | 'manual' | 'account'
  account_ids: number[]
}
export interface AccountOpsConfig {
  enabled: boolean
  recipient: string
  email_name?: string
  use_admin_email?: boolean
  use_admin_bark?: boolean
  balance_low: boolean
  weekly_quota: boolean
  cooldown_minutes: number
  cooldown_clamped?: boolean
  eta_enabled?: boolean
  eta_tiers?: number[]
  webhooks?: AccountOpsWebhook[]
  groups?: Array<{ id: string; name: string; provider?: string; site?: string; account_ids?: number[] }>
  balance_thresholds?: AccountOpsBalanceThreshold[]
  quota_thresholds?: AccountOpsQuotaThreshold[]
}
export type AccountOpsConfigInput = Omit<AccountOpsConfig, 'webhooks'> & { webhooks?: AccountOpsWebhookInput[] }
export interface AccountOpsEvent {
  id?: string
  episode_id?: string
  phase?: 'alert' | 'recovery' | 'remind'
  notification_enabled?: boolean
  account_id: number
  account_name: string
  group_id?: string
  group_name?: string
  kind: 'balance_low' | 'weekly_quota' | 'balance_threshold' | 'quota_threshold' | 'balance_eta'
  signal: string
  http_status: number
  first_seen: string
  last_seen: string
  occurrences: number
  state: 'pending' | 'sending' | 'sent' | 'failed' | 'suppressed' | 'resolved'
  last_sent_at: string | null
  next_send_at: string
  attempts: number
  details?: {
    balance?: number
    threshold?: number
    unit?: string
    used_percent?: number
    threshold_percent?: number
    window?: string
    observed_at?: string
    resets_at?: string
    burn_rate_per_min?: number
    eta_minutes?: number
    tier?: number
    skipped_tiers?: number[]
    eta_confidence?: AccountOpsEtaConfidence
    unit_factor?: number
  }
  deliveries?: Record<string, { provider: string; name?: string; status: 'sent' | 'failed'; attempts: number; last_sent_at?: string }>
}
export type AccountOpsNotificationSettings = Partial<Pick<AccountOpsConfig, 'enabled' | 'recipient' | 'email_name' | 'use_admin_email' | 'use_admin_bark' | 'balance_low' | 'weekly_quota' | 'cooldown_minutes' | 'eta_enabled' | 'eta_tiers'>>
export interface AccountOpsRuleInput {
  metric: 'balance' | 'quota'
  enabled: boolean
  enabled_only?: boolean
  threshold?: number
  unit?: string
  threshold_percent?: number
  window?: string
  notify_alert?: boolean
  notify_recovery?: boolean
  repeat_minutes?: number
  eta_enabled?: boolean
  eta_tiers?: number[]
}
export async function saveAccountOpsNotificationSettings(settings: AccountOpsNotificationSettings): Promise<AccountOpsConfig> {
  return (await apiClient.put('/admin/account-ops/notification-settings', settings)).data
}
export async function saveAccountOpsRule(id: number, rule: AccountOpsRuleInput): Promise<AccountOpsConfig> {
  return (await apiClient.put(`/admin/account-ops/rules/${id}`, rule)).data
}
export async function saveAccountOpsRulesBatch(accountIds: number[], rule: AccountOpsRuleInput): Promise<AccountOpsConfig> {
  return (await apiClient.put('/admin/account-ops/rules/batch', { account_ids: accountIds, rule })).data
}
export interface AccountOpsRuleBatchGroup {
  account_ids: number[]
  rule: AccountOpsRuleInput
}
export async function saveAccountOpsRuleGroups(groups: AccountOpsRuleBatchGroup[]): Promise<AccountOpsConfig> {
  return (await apiClient.put('/admin/account-ops/rules/batch', { groups })).data
}
export async function deleteAccountOpsRule(id: number, metric: 'balance' | 'quota'): Promise<AccountOpsConfig> {
  return (await apiClient.delete(`/admin/account-ops/rules/${id}`, { params: { metric } })).data
}
export async function saveAccountOpsWebhook(id: string, input: Omit<AccountOpsWebhookInput, 'id'>): Promise<AccountOpsConfig> {
  return (await apiClient.put(`/admin/account-ops/webhooks/${encodeURIComponent(id)}`, input)).data
}
export async function deleteAccountOpsWebhook(id: string): Promise<AccountOpsConfig> {
  return (await apiClient.delete(`/admin/account-ops/webhooks/${encodeURIComponent(id)}`)).data
}
export interface AccountOpsAdminDefaults {
  email_available: boolean
  email_masked: string
  email_unavailable_reason: string
  bark_configured: boolean
  bark_enabled: boolean
  bark_available: boolean
  bark_unavailable_reason: string
}
export interface AccountOpsSettings {
  config: AccountOpsConfig
  admin_defaults?: AccountOpsAdminDefaults
  smtp_configured: boolean
  dropped_signals: number
  storage_failures: number
  encryption_key_configured?: boolean
}
export async function getAccountOpsSettings(): Promise<AccountOpsSettings> {
  return (await apiClient.get('/admin/account-ops/config')).data
}
export async function saveAccountOpsSettings(config: AccountOpsConfigInput): Promise<AccountOpsConfig> {
  return (await apiClient.put('/admin/account-ops/config', config)).data
}
export async function getAccountOpsThresholdAccounts(): Promise<AccountOpsThresholdAccount[]> {
  const { data } = await apiClient.get<{ items: AccountOpsThresholdAccount[] }>('/admin/account-ops/threshold-accounts')
  return data.items ?? []
}
export async function getAccountOpsThresholdGroups(): Promise<AccountOpsGroup[]> {
  const { data } = await apiClient.get<{ groups: AccountOpsGroup[] }>('/admin/account-ops/groups')
  return (data.groups ?? []).map(group => ({
    ...group,
    account_ids: Array.isArray(group.account_ids) ? [...group.account_ids] : [],
  }))
}
export async function saveAccountOpsGroups(groups: Array<{ id: string; name: string; provider?: string; site?: string; account_ids: number[] }>): Promise<AccountOpsConfig> {
  return (await apiClient.put('/admin/account-ops/groups', { groups })).data
}
export async function testAccountOpsWebhook(id: string): Promise<{ ok: boolean }> {
  return (await apiClient.post(`/admin/account-ops/webhooks/${encodeURIComponent(id)}/test`)).data
}
export async function testAccountOpsAdminChannel(channel: 'email' | 'bark'): Promise<{ ok: boolean }> {
  return (await apiClient.post(`/admin/account-ops/admin-defaults/${channel}/test`)).data
}
export async function getAccountOpsEvents(offset = 0): Promise<{ items: AccountOpsEvent[]; has_more: boolean }> {
  const { data } = await apiClient.get('/admin/account-ops/alerts', { params: { offset, limit: 50 } })
  return { items: data.items ?? [], has_more: data.has_more ?? false }
}
