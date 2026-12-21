import type { AccountOpsSettings, AccountOpsThresholdAccount, AccountOpsEvent } from '../src/api/admin/accountOps'
import type { OpsAutomationConfig } from '../src/api/admin/opsAutomation'
import { channelOperationsPreviewRead } from './channel-operations-fixtures'
import type { RegionalStatus } from '../src/api/admin/serverless'

// Read-only, synthetic fixtures for the existing localhost-only preview. No upstream calls or writes.
export function operationsPreviewRead(path: string, query: URLSearchParams, timestamp: string): unknown {
  const nowMs = Date.parse(timestamp) || Date.now()
  const isoOffset = (mins: number) => new Date(nowMs + mins * 60_000).toISOString()
  const config: AccountOpsSettings = {
    config: {
      enabled: true,
      recipient: '',
      use_admin_email: true,
      use_admin_bark: true,
      balance_low: true,
      weekly_quota: true,
      cooldown_minutes: 30,
      eta_enabled: true,
      eta_tiers: [60, 30, 20, 10, 5],
      webhooks: [],
      groups: [
        { id: 'manual-demo-critical', name: 'OpenAI 主力池', provider: 'openai', site: 'https://api.openai.com', account_ids: [901] },
        { id: 'manual-demo-warn', name: 'Claude 备用池', provider: 'anthropic', site: 'https://api.anthropic.com', account_ids: [904] },
        { id: 'manual-demo-amber', name: 'NewAPI 聚合池', provider: 'openai', site: 'https://relay.example.invalid', account_ids: [905] },
        { id: 'manual-demo-cny', name: '人民币未校准池', provider: 'openai', site: 'https://cny.example.invalid', account_ids: [902] },
        { id: 'manual-demo-oauth', name: 'OAuth 巡检池', provider: 'anthropic', site: 'https://claude.ai', account_ids: [903] },
      ],
      balance_thresholds: [
        { account_id: 901, enabled: true, threshold: 20, unit: 'USD', notify_alert: true, notify_recovery: true, repeat_minutes: 30, eta_enabled: true, eta_tiers: [60, 30, 20, 10, 5] },
        { account_id: 904, enabled: true, threshold: 50, unit: 'USD', notify_alert: true, notify_recovery: true, repeat_minutes: 30, eta_enabled: true, eta_tiers: [60, 30, 20, 10, 5] },
        { account_id: 905, enabled: true, threshold: 30, unit: 'USD', notify_alert: true, notify_recovery: true, repeat_minutes: 60, eta_enabled: true, eta_tiers: [60, 30, 20, 10, 5] },
        { account_id: 902, enabled: true, threshold: 100, unit: 'CNY', notify_alert: true, notify_recovery: true, repeat_minutes: 30, eta_enabled: true, eta_tiers: [60, 30, 20, 10, 5] },
      ],
      quota_thresholds: [
        { account_id: 903, enabled: true, threshold_percent: 85, window: '7d', notify_alert: true, notify_recovery: true },
      ],
    },
    smtp_configured: true, dropped_signals: 0, storage_failures: 0, encryption_key_configured: true,
    admin_defaults: { email_available: true, email_masked: 'o***@example.invalid', email_unavailable_reason: '', bark_available: true, bark_configured: true, bark_enabled: true, bark_unavailable_reason: '' },
  }
  const accounts: AccountOpsThresholdAccount[] = [
    {
      account_id: 901, account_name: '本地演示 · 紧急耗尽 (8m)', group_id: 'manual-demo-critical', group_name: 'OpenAI 主力池', group_mode: 'manual',
      platform: 'openai', type: 'apikey', balance: 6.4, estimated_balance: 5.76, unit: 'USD', balance_status: 'ok', received_at: isoOffset(-2), usage_windows: [],
      burn_rate_per_min: 0.72, burn_rate_5m: 0.85, burn_rate_15m: 0.68, burn_rate_probe: 0.74, eta_minutes: 8, eta_confidence: 'calibrated', eta_unit_factor: 1.04,
      lowest_tier_notified: 10, rate_updated_at: timestamp, next_alert_at: isoOffset(22), repeat_count: 1, upstream_alert_enabled: true,
    },
    {
      account_id: 904, account_name: '本地演示 · 橙色预警 (24m)', group_id: 'manual-demo-warn', group_name: 'Claude 备用池', group_mode: 'manual',
      platform: 'anthropic', type: 'apikey', balance: 28.8, estimated_balance: 27.6, unit: 'USD', balance_status: 'ok', received_at: isoOffset(-3), usage_windows: [],
      burn_rate_per_min: 1.15, burn_rate_5m: 1.24, burn_rate_15m: 1.12, burn_rate_probe: 1.16, eta_minutes: 24, eta_confidence: 'calibrated', eta_unit_factor: 1.0,
      lowest_tier_notified: 30, rate_updated_at: timestamp, next_alert_at: isoOffset(14), repeat_count: 0,
    },
    {
      account_id: 905, account_name: '本地演示 · 琥珀提示 (55m)', group_id: 'manual-demo-amber', group_name: 'NewAPI 聚合池', group_mode: 'manual',
      platform: 'openai', type: 'apikey', balance: 44.0, estimated_balance: 43.2, unit: 'USD', balance_status: 'ok', received_at: isoOffset(-4), usage_windows: [],
      burn_rate_per_min: 0.78, burn_rate_5m: 0.8, burn_rate_15m: 0.75, eta_minutes: 55, eta_confidence: 'gateway_only', eta_unit_factor: 1.0,
      lowest_tier_notified: 60, rate_updated_at: timestamp,
    },
    {
      account_id: 902, account_name: '本地演示 · 人民币资产', group_id: 'manual-demo-cny', group_name: '人民币未校准池', group_mode: 'manual',
      platform: 'openai', type: 'apikey', balance: 360, estimated_balance: 360, unit: 'CNY', balance_status: 'ok', received_at: isoOffset(-5), usage_windows: [],
      eta_confidence: 'uncalibrated', rate_updated_at: timestamp,
    },
    {
      account_id: 903, account_name: '本地演示 · 待巡检账号', group_id: 'manual-demo-oauth', group_name: 'OAuth 巡检池', group_mode: 'manual',
      platform: 'anthropic', type: 'oauth', balance: null, unit: 'USD', balance_status: 'failed', received_at: timestamp,
      usage_windows: [{ window: '7d', label: '7d', used_percent: 92, status: 'ok', observed_at: timestamp }],
    },
  ]
  const events: AccountOpsEvent[] = [
    {
      id: 'demo-eta-1', episode_id: 'eta-901:tier:10', phase: 'alert', notification_enabled: true,
      account_id: 901, account_name: '本地演示 · 紧急耗尽 (8m)', group_id: 'manual-demo-critical', group_name: 'OpenAI 主力池',
      kind: 'balance_eta', signal: 'balance_eta', http_status: 0, first_seen: isoOffset(-4), last_seen: isoOffset(-4),
      occurrences: 1, state: 'sent', last_sent_at: isoOffset(-4), next_send_at: isoOffset(26), attempts: 1,
      details: { balance: 5.76, threshold: 20, unit: 'USD', burn_rate_per_min: 0.72, eta_minutes: 8, tier: 10, skipped_tiers: [30, 20], eta_confidence: 'calibrated', unit_factor: 1.04 },
    },
    {
      id: 'demo-remind-1', episode_id: 'ep-901:r:1', phase: 'remind', notification_enabled: true,
      account_id: 901, account_name: '本地演示 · 紧急耗尽 (8m)', group_id: 'manual-demo-critical', group_name: 'OpenAI 主力池',
      kind: 'balance_threshold', signal: 'balance_threshold', http_status: 0, first_seen: isoOffset(-8), last_seen: isoOffset(-8),
      occurrences: 1, state: 'pending', last_sent_at: null, next_send_at: isoOffset(22), attempts: 0,
      details: { balance: 8.4, threshold: 20, unit: 'USD' },
    },
  ]
  if (path === '/api/v1/admin/account-ops/config') return config
  if (path === '/api/v1/admin/account-ops/threshold-accounts') return { items: accounts }
  if (path === '/api/v1/admin/account-ops/groups') return { groups: (config.config.groups ?? []).map(g => ({ ...g, default_name: g.name, provider: g.provider ?? 'openai', site: g.site ?? '', mode: 'manual', account_ids: g.account_ids ?? [] })) }
  if (path === '/api/v1/admin/account-ops/alerts') return { items: events, has_more: false }
  if (path === '/api/v1/admin/credential-guard') return { items: [] }
  if (path === '/api/v1/admin/ops-automation') {
    const automation: OpsAutomationConfig = {
      revision: 'local-demo', updated_at: timestamp,
      oauth: ['openai', 'anthropic', 'gemini'].map(platform => ({ enabled: false, platform, concurrency: 3, priority: 50, load_factor: 1, group_ids: [] })),
      ramp: { enabled: false, group_ids: [], successes_per_step: 20, step: 1, maximum: 100, cooldown_seconds: 60 },
      ranking: { enabled: false, group_ids: [], mode: 'balanced', window_minutes: 60, minimum_samples: 10, quality_weight: 30, latency_weight: 45, cost_weight: 25 },
      oauth_fallback: { enabled: false, group_ids: [], minimum_quality: 1, minimum_quota_percent: 10, maximum_load_percent: 90 },
      admission: { enabled: false, platforms: ['openai'], model: '' },
    }
    return automation
  }
  const channelData = channelOperationsPreviewRead(path, query, timestamp)
  if (channelData !== undefined) return channelData
  if (path === '/api/v1/admin/request-captures/config') return { enabled: false, id1_diagnostic_enabled: false, diagnostic_user_ids: [], quota_mib: 128, retention_days: 1, instance_id: 'local-demo', storage_ready: true }
  if (path === '/api/v1/admin/request-captures') return { items: [], has_more: false, stats: { instance_id: 'local-demo', used_bytes: 0, buffer_bytes: 0, peak_buffer_bytes: 0, active_requests: 0, admission_skipped: 0, storage_error: false } }
  if (path === '/api/v1/admin/serverless') {
    const status: RegionalStatus = {
      config: { enabled: false, established: false, revision: 'local-demo', pods: [], regions: [] },
      pods: [], stats: {}, runtime: { node_id: 'local-demo', gateway_node: false, secret_configured: false, redis_configured: false, private_network_configured: false },
    }
    return status
  }
}
