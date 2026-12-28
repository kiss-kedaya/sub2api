import {
  DEFAULT_SUBSITE_FORM_CAPABILITIES,
  DEFAULT_SUBSITE_TABLE_CAPABILITIES,
  type AccountsAdapter,
  type AccountsListFilters,
} from '@/components/admin/account/accountCapabilities'
import {
  subsiteAdminAPI,
  type CreateSubsiteSelfOperatedAccountRequest,
  type SubsiteSelfOperatedAccount,
  type SubsiteSelfOperatedAccountQuery,
  type SubsiteSelfOperatedGroup,
  type SubsiteSelfOperatedProxy,
  type UpdateSubsiteSelfOperatedAccountRequest,
} from '@/api/subsiteAdmin'
import type { Account, CreateAccountRequest, Group, GroupPlatform, Proxy } from '@/types'
import { normalizeAccountLoadFactor } from '@/components/account/accountLoadFactor'
import { extractSubsiteErrorMessage, toGroupPlatform } from '@/utils/subsiteFormat'

export const SUBSITE_ADMIN_ONLY_EXTRA_KEYS: ReadonlySet<string> = new Set([
  'enable_tls_fingerprint',
  'tls_fingerprint_profile_id',
  'web_search_emulation',
  'mixed_scheduling',
  'grok_media_eligible',
  'model_whitelist_auto_sync',
  'model_whitelist_auto_sync_state',
  'ollama_cloud_usage_session',
  'ollama_cloud_usage_auto_refresh',
  'ollama_cloud_usage_snapshot',
  'custom_usage',
  'codex_auto_reset_credit_state',
  'upstream_billing_probe',
  'upstream_billing_probe_enabled',
  'upstream_billing_rate_sync_enabled',
  'upstream_billing_rate_sync_rebaseline',
  'upstream_billing_probe_interval_minutes',
  'upstream_billing_probe_balance_interval_minutes',
  'upstream_balance_alert_state',
  'upstream_balance_pause',
  'upstream_rate_guard_pause',
  'quality_pauses',
  'chanshui_quality_pauses',
  'schedulable_manual_off',
])

const SUBSITE_FORBIDDEN_EXTRA_PREFIXES = [
  'quota_notify_',
  'auto_reset_credit_',
  'openai_auto_reset_credit',
] as const

export function isSubsiteForbiddenExtraKey(key: string): boolean {
  if (SUBSITE_ADMIN_ONLY_EXTRA_KEYS.has(key)) return true
  return SUBSITE_FORBIDDEN_EXTRA_PREFIXES.some((prefix) => key.startsWith(prefix))
}

export function sanitizeSubsiteAccountExtra(
  raw?: Record<string, unknown> | null,
): Record<string, unknown> | undefined {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return undefined
  const out: Record<string, unknown> = {}
  for (const [key, value] of Object.entries(raw)) {
    if (isSubsiteForbiddenExtraKey(key)) continue
    out[key] = value
  }
  return Object.keys(out).length > 0 ? out : undefined
}

function sanitizePositiveGroupIDs(raw: unknown[]): number[] {
  const out: number[] = []
  const seen = new Set<number>()
  for (const item of raw) {
    const id = Number(item)
    if (!Number.isInteger(id) || id <= 0 || seen.has(id)) continue
    seen.add(id)
    out.push(id)
  }
  return out
}

function toAccountPlatform(platform: string | null | undefined): Account['platform'] {
  const gp = toGroupPlatform(platform)
  return gp === 'composite' ? 'anthropic' : gp
}

export function normalizeSubsiteGroupToGroup(
  raw: SubsiteSelfOperatedGroup,
): Group & { account_count?: number } {
  const platform: GroupPlatform = toGroupPlatform(raw.platform)
  return {
    id: raw.id,
    name: raw.name,
    description: raw.description ?? null,
    platform,
    rate_multiplier: raw.rate_multiplier ?? 1,
    is_exclusive: Boolean(raw.is_exclusive),
    status: raw.status === 'active' ? 'active' : 'inactive',
    subscription_type: 'standard',
    daily_limit_usd: raw.daily_limit_usd ?? null,
    weekly_limit_usd: raw.weekly_limit_usd ?? null,
    monthly_limit_usd: raw.monthly_limit_usd ?? null,
    long_context_pricing_enabled: Boolean(raw.long_context_pricing_enabled),
    allow_image_generation: Boolean(raw.allow_image_generation),
    allow_batch_image_generation: Boolean(raw.allow_batch_image_generation),
    image_rate_independent: Boolean(raw.image_rate_independent),
    image_rate_multiplier:
      typeof raw.image_rate_multiplier === 'number' && Number.isFinite(raw.image_rate_multiplier)
        ? raw.image_rate_multiplier
        : 1,
    batch_image_discount_multiplier: 1,
    batch_image_hold_multiplier: 1,
    image_price_1k: raw.image_price_1k ?? null,
    image_price_2k: raw.image_price_2k ?? null,
    image_price_4k: raw.image_price_4k ?? null,
    video_rate_independent: false,
    video_rate_multiplier: 1,
    video_price_480p: raw.video_price_480p ?? null,
    video_price_720p: raw.video_price_720p ?? null,
    video_price_1080p: raw.video_price_1080p ?? null,
    video_model_prices: raw.video_model_prices ?? undefined,
    web_search_price_per_call: null,
    search_price_per_1k: raw.search_price_per_1k ?? null,
    grok_moderation_refusal_price: null,
    audio_realtime_price_per_min: null,
    audio_tts_price_per_million_chars: null,
    audio_stt_price_per_hour: null,
    peak_rate_enabled: false,
    peak_start: '',
    peak_end: '',
    peak_rate_multiplier: 1,
    claude_code_only: false,
    fallback_group_id: null,
    fallback_group_id_on_invalid_request: null,
    allow_live: false,
    require_oauth_only: false,
    require_privacy_set: false,
    is_self_operated: true,
    self_operated_funding_mode: raw.self_operated_funding_mode ?? null,
    account_count: raw.account_count ?? 0,
    created_at: raw.created_at,
    updated_at: raw.updated_at,
  }
}

export function normalizeSubsiteProxyToProxy(raw: SubsiteSelfOperatedProxy): Proxy {
  const protocol: Proxy['protocol'] =
    raw.protocol === 'https' || raw.protocol === 'socks5' || raw.protocol === 'socks5h'
      ? raw.protocol
      : 'http'
  const status: Proxy['status'] =
    raw.status === 'active'
      ? 'active'
      : raw.status === 'expired'
        ? 'expired'
        : 'inactive'
  return {
    id: raw.id,
    name: raw.name,
    protocol,
    host: raw.host,
    port: raw.port,
    username: raw.username || null,
    status,
    account_count: raw.account_count ?? 0,
    expires_at: raw.expires_at ?? null,
    fallback_mode:
      raw.fallback_mode === 'proxy' || raw.fallback_mode === 'direct' ? raw.fallback_mode : 'none',
    backup_proxy_id: raw.backup_proxy_id ?? null,
    expiry_warn_days: raw.expiry_warn_days ?? 7,
    created_at: raw.created_at,
    updated_at: raw.updated_at,
  }
}

export function normalizeSubsiteAccountToAccount(raw: SubsiteSelfOperatedAccount): Account {
  const rawRecord = raw as SubsiteSelfOperatedAccount & Record<string, unknown>
  const status: Account['status'] =
    raw.status === 'active'
      ? 'active'
      : raw.status === 'error'
        ? 'error'
        : 'inactive'

  const rawCredentialsStatus = raw.credentials_status
  let credentialsStatus: Record<string, boolean> | undefined
  if (rawCredentialsStatus && typeof rawCredentialsStatus === 'object' && !Array.isArray(rawCredentialsStatus)) {
    credentialsStatus = {}
    for (const [k, v] of Object.entries(rawCredentialsStatus)) {
      credentialsStatus[k] = Boolean(v)
    }
  }

  const credentials: Record<string, unknown> = { ...(raw.credentials ?? {}) }
  if (raw.pool_mode === true && credentials.pool_mode === undefined) {
    credentials.pool_mode = true
  }

  return {
    ...(rawRecord as unknown as Partial<Account>),
    id: raw.id,
    name: raw.name,
    notes: raw.notes ?? null,
    platform: toAccountPlatform(raw.platform),
    type: raw.type as Account['type'],
    credentials,
    credentials_status: credentialsStatus,
    extra: (raw.extra ?? {}) as Account['extra'],
    proxy_id:
      typeof raw.proxy_id === 'number' && Number.isInteger(raw.proxy_id) && raw.proxy_id > 0
        ? raw.proxy_id
        : null,
    proxy:
      raw.proxy && typeof raw.proxy === 'object'
        ? {
            id: raw.proxy.id,
            name: raw.proxy.name,
            protocol:
              raw.proxy.protocol === 'https' ||
              raw.proxy.protocol === 'socks5' ||
              raw.proxy.protocol === 'socks5h'
                ? raw.proxy.protocol
                : 'http',
            host: raw.proxy.host,
            port: raw.proxy.port,
            username: raw.proxy.username ?? null,
            status:
              raw.proxy.status === 'active'
                ? 'active'
                : raw.proxy.status === 'expired'
                  ? 'expired'
                  : 'inactive',
            expires_at: null,
            fallback_mode: 'none',
            expiry_warn_days: 7,
            created_at: '',
            updated_at: '',
          }
        : undefined,
    concurrency: raw.concurrency ?? 0,
    load_factor: normalizeAccountLoadFactor(raw.load_factor),
    current_concurrency:
      typeof raw.current_concurrency === 'number' && Number.isFinite(raw.current_concurrency)
        ? raw.current_concurrency
        : undefined,
    priority: raw.priority ?? 0,
    rate_multiplier:
      typeof raw.rate_multiplier === 'number' && Number.isFinite(raw.rate_multiplier)
        ? raw.rate_multiplier
        : 1,
    status,
    error_message: raw.error_message ?? null,
    last_used_at: raw.last_used_at ?? null,
    expires_at:
      typeof raw.expires_at === 'number' && Number.isFinite(raw.expires_at)
        ? raw.expires_at
        : null,
    auto_pause_on_expired: Boolean(raw.auto_pause_on_expired),
    schedulable: Boolean(raw.schedulable),
    rate_limited_at: (rawRecord.rate_limited_at as string | null | undefined) ?? null,
    rate_limit_reset_at: (rawRecord.rate_limit_reset_at as string | null | undefined) ?? null,
    overload_until: (rawRecord.overload_until as string | null | undefined) ?? null,
    temp_unschedulable_until: (rawRecord.temp_unschedulable_until as string | null | undefined) ?? null,
    temp_unschedulable_reason: (rawRecord.temp_unschedulable_reason as string | null | undefined) ?? null,
    session_window_start: (rawRecord.session_window_start as string | null | undefined) ?? null,
    session_window_end: (rawRecord.session_window_end as string | null | undefined) ?? null,
    session_window_status: (rawRecord.session_window_status as Account['session_window_status']) ?? null,
    group_ids: Array.isArray(raw.group_ids) ? sanitizePositiveGroupIDs(raw.group_ids) : [],
    groups: Array.isArray(rawRecord.groups) ? (rawRecord.groups as Group[]) : undefined,
    created_at: raw.created_at,
    updated_at: raw.updated_at,
  }
}

function readOptionalBoolean(value: unknown): boolean | undefined {
  return typeof value === 'boolean' ? value : undefined
}

function readOptionalNonNegInt(value: unknown): number | undefined {
  if (typeof value === 'number' && Number.isInteger(value) && value >= 0) {
    return value
  }
  return undefined
}

function normalizeCreatePayload(payload: CreateAccountRequest): CreateSubsiteSelfOperatedAccountRequest {
  const raw = payload as CreateAccountRequest & Record<string, unknown>
  const rawExtra =
    payload.extra && typeof payload.extra === 'object' && !Array.isArray(payload.extra)
      ? (payload.extra as Record<string, unknown>)
      : undefined
  const probeEnabled =
    readOptionalBoolean(raw.probe_enabled) ??
    readOptionalBoolean(payload.upstream_billing_probe_enabled) ??
    readOptionalBoolean(rawExtra?.upstream_billing_probe_enabled)
  const rateSyncEnabled =
    readOptionalBoolean(raw.rate_sync_enabled) ??
    readOptionalBoolean(raw.upstream_billing_rate_sync_enabled) ??
    readOptionalBoolean(rawExtra?.upstream_billing_rate_sync_enabled)
  const probeIntervalMinutes =
    readOptionalNonNegInt(raw.probe_interval_minutes) ??
    readOptionalNonNegInt(payload.upstream_billing_probe_interval_minutes) ??
    readOptionalNonNegInt(rawExtra?.upstream_billing_probe_interval_minutes)
  const probeBalanceIntervalMinutes =
    readOptionalNonNegInt(raw.probe_balance_interval_minutes) ??
    readOptionalNonNegInt(payload.upstream_billing_probe_balance_interval_minutes) ??
    readOptionalNonNegInt(rawExtra?.upstream_billing_probe_balance_interval_minutes)
  const sanitizedExtra = sanitizeSubsiteAccountExtra(rawExtra)

  const out: CreateSubsiteSelfOperatedAccountRequest = {
    name: payload.name,
    platform: payload.platform,
    type: payload.type,
    credentials: payload.credentials ?? {},
  }
  if (payload.notes !== undefined) out.notes = payload.notes
  if (sanitizedExtra) out.extra = sanitizedExtra
  if (payload.concurrency !== undefined) out.concurrency = payload.concurrency
  if (payload.priority !== undefined) out.priority = payload.priority
  if (payload.rate_multiplier !== undefined) out.rate_multiplier = payload.rate_multiplier
  const normalizedLoadFactor = normalizeAccountLoadFactor(payload.load_factor)
  if (normalizedLoadFactor !== null) out.load_factor = normalizedLoadFactor
  if (
    typeof payload.proxy_id === 'number' &&
    Number.isInteger(payload.proxy_id) &&
    payload.proxy_id > 0
  ) {
    out.proxy_id = payload.proxy_id
  }
  if (Array.isArray(payload.group_ids)) out.group_ids = sanitizePositiveGroupIDs(payload.group_ids)
  if (payload.expires_at !== undefined) out.expires_at = payload.expires_at
  if (payload.auto_pause_on_expired !== undefined) {
    out.auto_pause_on_expired = payload.auto_pause_on_expired
  }
  if (probeEnabled !== undefined) out.probe_enabled = probeEnabled
  if (rateSyncEnabled !== undefined) out.rate_sync_enabled = rateSyncEnabled
  if (probeIntervalMinutes !== undefined) out.probe_interval_minutes = probeIntervalMinutes
  if (probeBalanceIntervalMinutes !== undefined) {
    out.probe_balance_interval_minutes = probeBalanceIntervalMinutes
  }
  return out
}

function normalizeUpdatePayload(payload: Record<string, unknown>): UpdateSubsiteSelfOperatedAccountRequest {
  const rawExtra =
    payload.extra && typeof payload.extra === 'object' && !Array.isArray(payload.extra)
      ? (payload.extra as Record<string, unknown>)
      : undefined
  const probeEnabled =
    readOptionalBoolean(payload.probe_enabled) ??
    readOptionalBoolean(payload.upstream_billing_probe_enabled) ??
    readOptionalBoolean(rawExtra?.upstream_billing_probe_enabled)
  const rateSyncEnabled =
    readOptionalBoolean(payload.rate_sync_enabled) ??
    readOptionalBoolean(payload.upstream_billing_rate_sync_enabled) ??
    readOptionalBoolean(rawExtra?.upstream_billing_rate_sync_enabled)
  const probeIntervalMinutes =
    readOptionalNonNegInt(payload.probe_interval_minutes) ??
    readOptionalNonNegInt(payload.upstream_billing_probe_interval_minutes) ??
    readOptionalNonNegInt(rawExtra?.upstream_billing_probe_interval_minutes)
  const probeBalanceIntervalMinutes =
    readOptionalNonNegInt(payload.probe_balance_interval_minutes) ??
    readOptionalNonNegInt(payload.upstream_billing_probe_balance_interval_minutes) ??
    readOptionalNonNegInt(rawExtra?.upstream_billing_probe_balance_interval_minutes)
  const sanitizedExtra = sanitizeSubsiteAccountExtra(rawExtra)

  const out: UpdateSubsiteSelfOperatedAccountRequest = {}
  if (typeof payload.name === 'string') out.name = payload.name
  if (payload.notes !== undefined) out.notes = (payload.notes as string | null) ?? null
  if (typeof payload.type === 'string' && payload.type.trim() !== '') out.type = payload.type
  if (payload.credentials && typeof payload.credentials === 'object' && !Array.isArray(payload.credentials)) {
    out.credentials = payload.credentials as Record<string, unknown>
  }
  if (payload.model_mapping && typeof payload.model_mapping === 'object' && !Array.isArray(payload.model_mapping)) {
    out.model_mapping = payload.model_mapping as Record<string, string>
  }
  if (rawExtra !== undefined) {
    out.extra = sanitizedExtra ?? {}
  }
  if (typeof payload.concurrency === 'number') out.concurrency = payload.concurrency
  if (typeof payload.priority === 'number') out.priority = payload.priority
  if (payload.rate_multiplier !== undefined) {
    out.rate_multiplier = payload.rate_multiplier as number | null
  }
  if (payload.load_factor !== undefined) {
    out.load_factor = payload.load_factor as number | null
  }
  if (typeof payload.status === 'string') {
    if (payload.status === 'active') {
      out.status = 'active'
    } else if (payload.status === 'inactive' || payload.status === 'disabled') {
      out.status = 'disabled'
    }
  }
  if (typeof payload.schedulable === 'boolean') out.schedulable = payload.schedulable
  if (payload.clear_proxy === true || payload.proxy_id === null || payload.proxy_id === 0) {
    out.proxy_id = null
    out.clear_proxy = true
  } else if (
    typeof payload.proxy_id === 'number' &&
    Number.isInteger(payload.proxy_id) &&
    payload.proxy_id > 0
  ) {
    out.proxy_id = payload.proxy_id
  }
  if (Array.isArray(payload.group_ids)) {
    out.group_ids = sanitizePositiveGroupIDs(payload.group_ids)
  }
  if (payload.expires_at !== undefined) {
    out.expires_at = payload.expires_at as number | null
  }
  if (typeof payload.auto_pause_on_expired === 'boolean') {
    out.auto_pause_on_expired = payload.auto_pause_on_expired
  }
  if (probeEnabled !== undefined) out.probe_enabled = probeEnabled
  if (rateSyncEnabled !== undefined) out.rate_sync_enabled = rateSyncEnabled
  if (probeIntervalMinutes !== undefined) out.probe_interval_minutes = probeIntervalMinutes
  if (probeBalanceIntervalMinutes !== undefined) {
    out.probe_balance_interval_minutes = probeBalanceIntervalMinutes
  }
  if (typeof payload.skip_auto_probe === 'boolean') {
    out.skip_auto_probe = payload.skip_auto_probe
  }
  return out
}

export function buildSubsiteAccountListQuery(
  page: number,
  pageSize: number,
  filters?: AccountsListFilters,
): SubsiteSelfOperatedAccountQuery {
  const rawStatus = filters?.status?.trim() || ''
  const normalizedStatus = rawStatus === 'inactive' ? 'disabled' : rawStatus
  const rawGroup = filters?.group?.trim() || ''

  const query: SubsiteSelfOperatedAccountQuery = {
    page,
    page_size: pageSize,
  }
  if (filters?.platform?.trim()) query.platform = filters.platform.trim()
  if (filters?.type?.trim()) query.type = filters.type.trim()
  if (normalizedStatus) query.status = normalizedStatus
  if (filters?.search?.trim()) query.search = filters.search.trim()
  if (rawGroup) {
    query.group_id = rawGroup === 'ungrouped' ? 'ungrouped' : Number(rawGroup)
  }
  if (filters?.upstream_host?.trim()) query.upstream_host = filters.upstream_host.trim()
  if (filters?.has_upstream_balance) query.has_upstream_balance = true
  if (filters?.sort_by?.trim()) query.sort_by = filters.sort_by.trim()
  if (filters?.sort_order) query.sort_order = filters.sort_order
  return query
}

export function createSubsiteAccountsAdapter(
  t: (key: string, params?: Record<string, unknown>) => string,
): AccountsAdapter {
  return {
    mode: 'subsite',
    capabilities: { ...DEFAULT_SUBSITE_FORM_CAPABILITIES },
    tableCapabilities: { ...DEFAULT_SUBSITE_TABLE_CAPABILITIES },
    listAccounts: async (page, pageSize, filters, options) => {
      const query = buildSubsiteAccountListQuery(page, pageSize, filters)
      const res = await subsiteAdminAPI.listSelfOperatedAccounts(query, options)
      return {
        items: (res.items ?? []).map(normalizeSubsiteAccountToAccount),
        total: res.total ?? 0,
      }
    },
    getAccountById: async (id) => {
      const acc = await subsiteAdminAPI.getSelfOperatedAccount(id)
      return normalizeSubsiteAccountToAccount(acc)
    },
    createAccount: async (payload) => {
      const created = await subsiteAdminAPI.createSelfOperatedAccount(normalizeCreatePayload(payload))
      return normalizeSubsiteAccountToAccount(created)
    },
    updateAccount: async (id, payload) => {
      const updated = await subsiteAdminAPI.updateSelfOperatedAccount(id, normalizeUpdatePayload(payload))
      return normalizeSubsiteAccountToAccount(updated)
    },
    deleteAccount: async (id) => {
      await subsiteAdminAPI.deleteSelfOperatedAccount(id)
    },
    duplicateAccount: async (id) => {
      const created = await subsiteAdminAPI.duplicateSelfOperatedAccount(id)
      return normalizeSubsiteAccountToAccount(created)
    },
    syncUpstreamModels: (accountId) => subsiteAdminAPI.syncSelfOperatedAccountModels(accountId),
    syncUpstreamModelsPreview: (params) => subsiteAdminAPI.syncSelfOperatedAccountModelsPreview(params),
    detectUpstreamRequestIdHeader: (accountId) => subsiteAdminAPI.detectSelfOperatedAccountUpstreamRequestIdHeader(accountId),
    detectUpstreamRequestIdHeaderPreview: (params) => subsiteAdminAPI.detectSelfOperatedAccountUpstreamRequestIdHeaderPreview(params),
    probeUpstreamBilling: (accountId) => subsiteAdminAPI.probeSelfOperatedUpstreamBilling(accountId),
    testProxy: (proxyId) => subsiteAdminAPI.testSelfOperatedProxy(proxyId),
    extractError: (error, fallback) => extractSubsiteErrorMessage(error, fallback, t),
    hiddenColumnsStorageKey: 'subsite-self-operated-account-hidden-columns',
    sortStorageKey: 'subsite-self-operated-account-table-sort',
    upstreamGroupingStorageKey: 'subsite-self-operated-account-group-by-upstream',
  }
}
