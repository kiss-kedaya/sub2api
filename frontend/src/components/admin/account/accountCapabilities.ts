import type {
  DetectUpstreamRequestIdHeaderPreviewParams,
  DetectUpstreamRequestIdHeaderResult,
  SyncUpstreamModelsResult,
  SyncUpstreamPreviewParams,
} from '@/api/admin/accounts'
import type { Column } from '@/components/common/types'
import type {
  Account,
  AccountListItem,
  AccountZeroOutputProfile,
  CheckMixedChannelRequest,
  CheckMixedChannelResponse,
  CreateAccountRequest,
  GrokMediaEligibilityMode,
  GrokMediaEligibilityState,
  OpenAIMultimodalProbeResult,
  UpstreamBillingProbeResult,
} from '@/types'

export type AccountMode = 'admin' | 'subsite'

export interface AccountFormCapabilities {
  /** Allow interactive OAuth / Setup-Token / Grok SSO / Codex Session / Codex PAT flows */
  allowInteractiveOAuth: boolean
  /** Allow platform proxy selection */
  allowProxy: boolean
  /** Allow TLS fingerprint profile selection */
  allowTLSFingerprint: boolean
  /** Allow web search emulation toggle */
  allowWebSearchEmulation: boolean
  /** Allow cross-platform / Antigravity mixed scheduling and composite groups */
  allowMixedScheduling: boolean
  /** Enforce strict account.platform === group.platform in GroupSelector */
  strictGroupPlatformMatch: boolean
  /** Allow model whitelist background auto-sync panel */
  allowModelWhitelistAutoSync: boolean
  /** Allow Ollama Cloud usage settings */
  allowOllamaCloudUsage: boolean
  /** Allow global account quota notification toggle/settings */
  allowQuotaNotify: boolean
  /** Allow admin-only OAuth quota controls (window cost, session limit, RPM, auto-reset credit, plan type) */
  allowAdminOAuthQuotas: boolean
  /** Allow revealing stored API key via step-up */
  allowRevealApiKey: boolean
  /** Allow Grok OAuth media eligibility toggle */
  allowGrokMediaEligibility: boolean
  /** Show credential origin-change re-entry warning when editing base_url / api_base_urls */
  showOriginChangeSecretWarning: boolean
  /** Show optional "Save & Test" button in CreateAccountModal footer */
  allowSaveAndTest: boolean
  /** Disabled status wire value: 'inactive' for admin, 'disabled' for subsite */
  disabledStatusValue: 'inactive' | 'disabled'
}

export interface AccountTableCapabilities {
  /** Show privacy_mode filter in AccountTableFilters */
  allowPrivacyFilter: boolean
  /** Show admin-only columns */
  allowUsageColumn: boolean
  allowTodayStatsColumn: boolean
  allowProxyColumn: boolean
  allowSchedulerScoreColumn: boolean
  /** Show inline active/disabled switch in status column */
  allowInlineStatusToggle: boolean
  /** Allow SchedulableTimerControl inside schedulable column & detail slideover */
  allowSchedulableTimer: boolean
  /** Show upstream rate-sync anomaly badge & override CTA inside upstream_billing_rate cell */
  allowRateSyncAnomalyOverride: boolean
  /** Show upstream balance alert badges inside upstream_balance cell */
  allowBalanceAlertBadges: boolean
  /** AccountActionMenu / AccountDetailSlideover feature gates */
  allowStats: boolean
  allowSchedule: boolean
  allowCustomUsage: boolean
  allowOAuthCredActions: boolean
  allowSparkShadow: boolean
  allowPrivacyAction: boolean
  allowResetQuota: boolean
  allowViewModels: boolean
  allowRecoverState: boolean
  /** AccountBulkActionsBar feature gates */
  allowBulkEditFiltered: boolean
  allowBulkRefreshToken: boolean
  allowBulkEnableDisable: boolean
  /** AccountDetailSlideover gates */
  allowDetailUsageWindows: boolean
  allowDetailModelAutoSync: boolean
}

export type AccountCapabilities = AccountFormCapabilities & AccountTableCapabilities

export const DEFAULT_ADMIN_FORM_CAPABILITIES: Readonly<AccountFormCapabilities> = Object.freeze({
  allowInteractiveOAuth: true,
  allowProxy: true,
  allowTLSFingerprint: true,
  allowWebSearchEmulation: true,
  allowMixedScheduling: true,
  strictGroupPlatformMatch: false,
  allowModelWhitelistAutoSync: true,
  allowOllamaCloudUsage: true,
  allowQuotaNotify: true,
  allowAdminOAuthQuotas: true,
  allowRevealApiKey: true,
  allowGrokMediaEligibility: true,
  showOriginChangeSecretWarning: false,
  allowSaveAndTest: false,
  disabledStatusValue: 'inactive',
})

export const DEFAULT_ADMIN_TABLE_CAPABILITIES: Readonly<AccountTableCapabilities> = Object.freeze({
  allowPrivacyFilter: true,
  allowUsageColumn: true,
  allowTodayStatsColumn: true,
  allowProxyColumn: true,
  allowSchedulerScoreColumn: true,
  allowInlineStatusToggle: false,
  allowSchedulableTimer: true,
  allowRateSyncAnomalyOverride: false,
  allowBalanceAlertBadges: false,
  allowStats: true,
  allowSchedule: true,
  allowCustomUsage: true,
  allowOAuthCredActions: true,
  allowSparkShadow: true,
  allowPrivacyAction: true,
  allowResetQuota: true,
  allowViewModels: false,
  allowRecoverState: true,
  allowBulkEditFiltered: true,
  allowBulkRefreshToken: true,
  allowBulkEnableDisable: false,
  allowDetailUsageWindows: true,
  allowDetailModelAutoSync: true,
})

export const DEFAULT_ADMIN_ACCOUNT_CAPABILITIES: Readonly<AccountCapabilities> = Object.freeze({
  ...DEFAULT_ADMIN_FORM_CAPABILITIES,
  ...DEFAULT_ADMIN_TABLE_CAPABILITIES,
})

export const DEFAULT_SUBSITE_FORM_CAPABILITIES: Readonly<AccountFormCapabilities> = Object.freeze({
  allowInteractiveOAuth: false,
  allowProxy: true,
  allowTLSFingerprint: false,
  allowWebSearchEmulation: false,
  allowMixedScheduling: false,
  strictGroupPlatformMatch: true,
  allowModelWhitelistAutoSync: false,
  allowOllamaCloudUsage: false,
  allowQuotaNotify: false,
  allowAdminOAuthQuotas: false,
  allowRevealApiKey: false,
  allowGrokMediaEligibility: false,
  showOriginChangeSecretWarning: true,
  allowSaveAndTest: true,
  disabledStatusValue: 'disabled',
})

export const DEFAULT_SUBSITE_TABLE_CAPABILITIES: Readonly<AccountTableCapabilities> = Object.freeze({
  allowPrivacyFilter: false,
  allowUsageColumn: false,
  allowTodayStatsColumn: false,
  allowProxyColumn: true,
  allowSchedulerScoreColumn: false,
  allowInlineStatusToggle: true,
  allowSchedulableTimer: false,
  allowRateSyncAnomalyOverride: true,
  allowBalanceAlertBadges: true,
  allowStats: false,
  allowSchedule: true,
  allowCustomUsage: false,
  allowOAuthCredActions: false,
  allowSparkShadow: false,
  allowPrivacyAction: false,
  allowResetQuota: false,
  allowViewModels: true,
  allowRecoverState: true,
  allowBulkEditFiltered: false,
  allowBulkRefreshToken: false,
  allowBulkEnableDisable: true,
  allowDetailUsageWindows: false,
  allowDetailModelAutoSync: false,
})

export const DEFAULT_SUBSITE_ACCOUNT_CAPABILITIES: Readonly<AccountCapabilities> = Object.freeze({
  ...DEFAULT_SUBSITE_FORM_CAPABILITIES,
  ...DEFAULT_SUBSITE_TABLE_CAPABILITIES,
})

export interface AccountFormAdapter {
  mode: AccountMode
  capabilities: AccountFormCapabilities
  createAccount: (payload: CreateAccountRequest) => Promise<Account>
  updateAccount: (id: number, payload: Record<string, unknown>) => Promise<Account>
  syncUpstreamModels?: (accountId: number) => Promise<SyncUpstreamModelsResult>
  syncUpstreamModelsPreview?: (params: SyncUpstreamPreviewParams) => Promise<SyncUpstreamModelsResult>
  detectUpstreamRequestIdHeader?: (accountId: number) => Promise<DetectUpstreamRequestIdHeaderResult>
  detectUpstreamRequestIdHeaderPreview?: (
    params: DetectUpstreamRequestIdHeaderPreviewParams,
  ) => Promise<DetectUpstreamRequestIdHeaderResult>
  testProxy?: (proxyId: number) => Promise<{
    success: boolean
    message: string
    latency_ms?: number
    ip_address?: string
    city?: string
    region?: string
    country?: string
  }>
  getZeroOutputProfile?: (accountId: number, hours?: number) => Promise<AccountZeroOutputProfile>
  probeUpstreamBilling?: (accountId: number) => Promise<UpstreamBillingProbeResult | void>
  probeOpenAIMultimodal?: (accountId: number) => Promise<OpenAIMultimodalProbeResult>
  checkMixedChannelRisk?: (req: CheckMixedChannelRequest) => Promise<CheckMixedChannelResponse>
  getAntigravityDefaultMappings?: () => Promise<{ from: string; to: string }[]>
  listTlsFingerprintProfiles?: () => Promise<{ id: number; name: string }[]>
  getWebSearchEmulationEnabled?: () => Promise<boolean>
  getQuotaNotifyGlobalEnabled?: () => Promise<boolean>
  revealApiKey?: (accountId: number) => Promise<{ value: string }>
  getGrokMediaEligibility?: (accountId: number) => Promise<GrokMediaEligibilityState>
  updateGrokMediaEligibility?: (
    accountId: number,
    mode: GrokMediaEligibilityMode,
  ) => Promise<GrokMediaEligibilityState>
  extractError?: (error: unknown, fallback: string) => string
}

export interface AccountsListFilters {
  platform?: string
  type?: string
  status?: string
  group?: string
  search?: string
  privacy_mode?: string
  upstream_host?: string
  has_upstream_balance?: boolean
  sort_by?: string
  sort_order?: 'asc' | 'desc'
}

export interface AccountsAdapter extends AccountFormAdapter {
  tableCapabilities: AccountTableCapabilities
  listAccounts?: (
    page: number,
    pageSize: number,
    filters?: AccountsListFilters,
    options?: { signal?: AbortSignal },
  ) => Promise<{ items: (Account | AccountListItem)[]; total: number }>
  getAccountById?: (id: number) => Promise<Account>
  deleteAccount?: (id: number) => Promise<void>
  duplicateAccount?: (id: number) => Promise<Account>
  hiddenColumnsStorageKey?: string
  sortStorageKey?: string
  upstreamGroupingStorageKey?: string
}

export function resolveAccountFormCapabilities(
  adapter?: Pick<AccountFormAdapter, 'mode' | 'capabilities'> | null,
): AccountFormCapabilities {
  const base =
    adapter?.mode === 'subsite'
      ? DEFAULT_SUBSITE_FORM_CAPABILITIES
      : DEFAULT_ADMIN_FORM_CAPABILITIES
  if (!adapter?.capabilities) return { ...base }
  return { ...base, ...adapter.capabilities }
}

export function resolveAccountTableCapabilities(
  capabilities?: Partial<AccountTableCapabilities> | null,
  mode: AccountMode = 'admin',
): AccountTableCapabilities {
  const base =
    mode === 'subsite'
      ? DEFAULT_SUBSITE_TABLE_CAPABILITIES
      : DEFAULT_ADMIN_TABLE_CAPABILITIES
  if (!capabilities) return { ...base }
  return { ...base, ...capabilities }
}

export const SUBSITE_DEFAULT_HIDDEN_ACCOUNT_COLUMNS: readonly string[] = [
  'id',
  'last_used_at',
  'created_at',
  'expires_at',
  'notes',
]

export function buildAccountTableColumns(
  t: (key: string) => string,
  options?: {
    capabilities?: Partial<AccountTableCapabilities>
    mode?: AccountMode
    showGroups?: boolean
    selectable?: boolean
  },
): Column[] {
  const mode = options?.mode ?? 'admin'
  const caps = resolveAccountTableCapabilities(options?.capabilities, mode)
  const showGroups = options?.showGroups ?? true
  const selectable = options?.selectable ?? true

  const columns: Column[] = []
  if (selectable) {
    columns.push({ key: 'select', label: '', sortable: false })
  }
  columns.push(
    { key: 'name', label: t('admin.accounts.columns.name'), sortable: true },
    { key: 'id', label: t('admin.accounts.columns.id'), sortable: true },
    { key: 'platform_type', label: t('admin.accounts.columns.platformType'), sortable: false },
  )
  if (mode !== 'subsite') {
    columns.push({ key: 'capacity', label: t('admin.accounts.columns.capacity'), sortable: false })
  }
  columns.push(
    { key: 'status', label: t('admin.accounts.columns.status'), sortable: true },
    { key: 'schedulable', label: t('admin.accounts.columns.schedulable'), sortable: true },
  )
  if (caps.allowTodayStatsColumn) {
    columns.push({ key: 'today_stats', label: t('admin.accounts.columns.todayStats'), sortable: false })
  }
  if (mode === 'subsite') {
    columns.push(
      { key: 'rate_multiplier', label: t('admin.accounts.columns.billingRateMultiplier'), sortable: true },
      { key: 'upstream_billing_rate', label: t('admin.accounts.columns.upstreamBillingRate'), sortable: true },
      { key: 'upstream_balance', label: t('admin.accounts.columns.upstreamBalance'), sortable: true },
    )
  }
  if (showGroups) {
    columns.push({ key: 'groups', label: t('admin.accounts.columns.groups'), sortable: false })
  }
  if (mode === 'subsite') {
    columns.push({ key: 'capacity', label: t('admin.accounts.columns.capacity'), sortable: false })
  }
  if (caps.allowUsageColumn) {
    columns.push({ key: 'usage', label: t('admin.accounts.columns.usageWindows'), sortable: false })
  }
  if (caps.allowProxyColumn) {
    columns.push({ key: 'proxy', label: t('admin.accounts.columns.proxy'), sortable: false })
  }
  columns.push({ key: 'priority', label: t('admin.accounts.columns.priority'), sortable: true })
  if (caps.allowSchedulerScoreColumn) {
    columns.push({ key: 'scheduler_score', label: t('admin.accounts.columns.schedulerScore'), sortable: false })
  }
  if (mode !== 'subsite') {
    columns.push(
      { key: 'rate_multiplier', label: t('admin.accounts.columns.billingRateMultiplier'), sortable: true },
      { key: 'upstream_billing_rate', label: t('admin.accounts.columns.upstreamBillingRate'), sortable: true },
      { key: 'upstream_balance', label: t('admin.accounts.columns.upstreamBalance'), sortable: true },
    )
  }
  columns.push(
    { key: 'last_used_at', label: t('admin.accounts.columns.lastUsed'), sortable: true },
    { key: 'created_at', label: t('admin.accounts.columns.createdAt'), sortable: true },
    { key: 'expires_at', label: t('admin.accounts.columns.expiresAt'), sortable: true },
    { key: 'notes', label: t('admin.accounts.columns.notes'), sortable: false },
    { key: 'actions', label: t('admin.accounts.columns.actions'), sortable: false },
  )
  return columns
}
