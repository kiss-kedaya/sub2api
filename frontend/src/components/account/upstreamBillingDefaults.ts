import type { AccountPlatform, AccountType, UpstreamBalanceAlertConfig } from '@/types'

export const DEFAULT_POOL_MODE_RETRY_COUNT = 3
export const MAX_POOL_MODE_RETRY_COUNT = 10
export const DEFAULT_POOL_MODE_RETRY_STATUS_CODES = [401, 403, 429]
export const DEFAULT_UPSTREAM_BALANCE_ALERT_THRESHOLD = 10

const UPSTREAM_BILLING_PROBE_PLATFORMS: ReadonlySet<AccountPlatform> = new Set([
  'openai',
  'anthropic',
  'gemini',
  'antigravity',
  'grok',
  'kimi',
  'zhipu',
  'deepseek',
  'minimax'
])

export function supportsUpstreamBillingProbe(platform: AccountPlatform, type: AccountType): boolean {
  return type === 'apikey' && UPSTREAM_BILLING_PROBE_PLATFORMS.has(platform)
}

export function defaultUpstreamBalanceAlertConfig(): UpstreamBalanceAlertConfig {
  return {
    enabled: false,
    threshold: null,
    cooldown_minutes: 60,
    notify_email: true,
    notify_bark: true,
    custom_emails: [],
    auto_pause_enabled: false,
    auto_pause_threshold: null,
    auto_pause_confirm_count: 2,
    auto_resume_enabled: false
  }
}

export function defaultCreateUpstreamBalanceAlertConfig(): UpstreamBalanceAlertConfig {
  return {
    ...defaultUpstreamBalanceAlertConfig(),
    enabled: true,
    threshold: DEFAULT_UPSTREAM_BALANCE_ALERT_THRESHOLD,
    auto_pause_enabled: false,
    auto_pause_threshold: null,
    auto_resume_enabled: false
  }
}

export function buildValidatedUpstreamBalanceAlertPayload(
  alertCfg: UpstreamBalanceAlertConfig,
  showError: (msg: string) => void,
  t: (key: string) => string
): { ok: true; payload: Record<string, unknown> } | { ok: false } {
  const notifyEmail = alertCfg.notify_email !== false
  const notifyBark = alertCfg.notify_bark !== false
  const autoPauseEnabled = alertCfg.enabled && alertCfg.auto_pause_enabled === true
  if (alertCfg.enabled) {
    if (
      alertCfg.threshold == null ||
      !Number.isFinite(alertCfg.threshold) ||
      alertCfg.threshold < 0 ||
      alertCfg.threshold > 10000000
    ) {
      showError(t('admin.accounts.upstreamBalanceAlert.thresholdRequired'))
      return { ok: false }
    }
    if (!notifyEmail && !notifyBark) {
      showError(t('admin.accounts.upstreamBalanceAlert.channelRequired'))
      return { ok: false }
    }
    if (
      autoPauseEnabled &&
      (alertCfg.auto_pause_threshold == null ||
        !Number.isFinite(alertCfg.auto_pause_threshold) ||
        alertCfg.auto_pause_threshold < 0 ||
        alertCfg.auto_pause_threshold > 10000000)
    ) {
      showError(t('admin.accounts.upstreamBalanceAlert.autoPauseThresholdRequired'))
      return { ok: false }
    }
  }
  const autoPauseConfirmCount =
    typeof alertCfg.auto_pause_confirm_count === 'number' && Number.isFinite(alertCfg.auto_pause_confirm_count)
      ? Math.max(1, Math.min(10, Math.round(alertCfg.auto_pause_confirm_count)))
      : 2
  const payload: Record<string, unknown> = {
    enabled: alertCfg.enabled,
    cooldown_minutes:
      typeof alertCfg.cooldown_minutes === 'number' && Number.isFinite(alertCfg.cooldown_minutes)
        ? Math.max(5, Math.min(10080, Math.round(alertCfg.cooldown_minutes)))
        : 60,
    notify_email: notifyEmail,
    notify_bark: notifyBark,
    auto_pause_enabled: autoPauseEnabled,
    auto_pause_confirm_count: autoPauseConfirmCount,
    auto_resume_enabled: alertCfg.auto_resume_enabled === true
  }
  if (alertCfg.threshold != null && Number.isFinite(alertCfg.threshold) && alertCfg.threshold >= 0) {
    payload.threshold = alertCfg.threshold
  }
  if (
    alertCfg.auto_pause_threshold != null &&
    Number.isFinite(alertCfg.auto_pause_threshold) &&
    alertCfg.auto_pause_threshold >= 0
  ) {
    payload.auto_pause_threshold = alertCfg.auto_pause_threshold
  }
  if (Array.isArray(alertCfg.custom_emails) && alertCfg.custom_emails.length > 0) {
    payload.custom_emails = alertCfg.custom_emails
  }
  return { ok: true, payload }
}
