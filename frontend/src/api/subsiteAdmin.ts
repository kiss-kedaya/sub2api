/**
 * Subsite Owner Console API endpoints (`/api/v1/subsite-admin/*`)
 * All calls route through the shared `apiClient` so 2FA Step-Up 403 challenges
 * are transparently handled by the global `<StepUpGate />`.
 */

import { apiClient, buildApiUrl } from './client'
import { SILENT_STEP_UP } from './silentStepUp'
import '@/utils/subsiteSecurityErrors'
import type {
  CreateWithdrawalRequest,
  PayoutAccount,
  PayoutMethod,
  PayoutVerificationInfo,
  PayoutVerifyMethod,
  SendPayoutVerifyCodeResponse,
  UpdatePayoutAccountRequest,
  UploadPayoutAlipayQRRequest,
  UsdtNetwork,
  WithdrawalItem,
  WithdrawalListParams,
  WithdrawalListResponse,
  WithdrawalStatus,
  WithdrawalSummary,
} from '@/types/payout'
import type {
  AccountUpstreamBillingRatesWithEtagResult,
  DetectUpstreamRequestIdHeaderPreviewParams,
  DetectUpstreamRequestIdHeaderResult,
  SyncUpstreamModelsResult,
  SyncUpstreamPreviewParams
} from './admin/accounts'
import type {
  Channel,
  CreateChannelRequest,
  DomesticPricingBatchRequest,
  DomesticPricingBatchResult,
  ModelDefaultPricing,
  SyncPricingModelsResult,
  SyncUpstreamTimePricingRequest,
  SyncUpstreamTimePricingResult,
  UpdateChannelRequest
} from './admin/channels'
import type {
  GroupAccountPriorityPlanItem,
  GroupAutoPriorityResult
} from './admin/groups'
import type { AdminUsageStatsResponse, SimpleApiKey } from './admin/usage'
import { newClientID, type TicketAttachment } from './tickets'
import type {
  AdminUsageLog,
  ClaudeModel,
  ModelStat,
  PaginatedResponse,
  TrendDataPoint,
  UpstreamBalanceAlertConfig,
  UpstreamBalanceAlertState,
  UpstreamBillingProbeResult,
  UpstreamBillingProbeSnapshot,
  UpstreamBillingRatesResponse,
  UsageQueryParams,
  UserErrorRequest,
  UserErrorRequestDetail
} from '@/types'

export type SubsiteStatus = 'pending' | 'active' | 'suspended' | 'closed'
export type SubsiteRebateMode = 'spread_only' | 'hybrid'
export type SubsiteDomainStatus = 'pending' | 'dns_verified' | 'active' | 'disabled'
export type SubsiteDomainType = 'custom' | 'wildcard'
export type SubsiteCertStatus = 'pending_dns' | 'pending_cert' | 'active' | 'error'
export type SubsiteCommissionStatus = 'frozen' | 'thawed' | 'settled' | 'reversed'
export type SubsiteDomainErrorCode =
  | 'dns_not_resolved'
  | 'disallowed_address'
  | 'unsafe_redirect'
  | 'timeout'
  | 'tls_cert_not_ready'
  | 'no_tls_cert'
  | 'http_status_error'
  | 'connection_failed'
  | 'probe_failed'

export interface SubsiteProfile {
  id: number
  owner_user_id: number
  status: SubsiteStatus
  site_name: string
  site_subtitle?: string
  logo_url: string
  contact_url: string
  footer_text: string
  model_plaza_description?: string
  show_main_announcements?: boolean
  show_self_operated_monitor?: boolean
  show_rate_change_hints?: boolean
  usage_ranking_public_enabled?: boolean
  rebate_mode: SubsiteRebateMode
  max_markup_ratio: number
  commission_freeze_days: number
  allow_online_balance_clawback?: boolean
  created_at: string
  updated_at: string
}

export interface SubsiteWallet {
  frozen_commission: number
  available_commission: number
  total_earned: number
  debt_balance: number
  owner_balance: number
  pending_withdrawal?: number
  total_withdrawn?: number
  paid_withdrawn?: number
  clawback_deducted?: number
}

export interface SubsiteOverviewStats {
  total_users: number
  active_users: number
  today_new_users: number
  today_requests: number
  today_tokens: number
  today_billed: number
  today_spread: number
  today_self_operated_upstream_cost?: number
  today_estimated_net_profit?: number
  today_recharge: number
  d7_requests: number
  d7_billed: number
  d7_spread: number
  d7_self_operated_upstream_cost?: number
  d7_estimated_net_profit?: number
  d7_recharge: number
  d30_requests: number
  d30_billed: number
  d30_spread: number
  d30_self_operated_upstream_cost?: number
  d30_estimated_net_profit?: number
  d30_recharge: number
  self_operated_upstream_cost_available?: boolean
}

export interface SubsiteDailyTrendPoint {
  date: string
  requests: number
  tokens: number
  billed_amount: number
  spread_amount: number
  self_operated_upstream_cost?: number
  estimated_net_profit?: number
  recharge_amount: number
}

export interface SubsiteOverviewAnomalyAccount {
  id: number
  name: string
  platform: string
  upstream_host?: string
  status?: string
  anomaly_type:
    | 'rate_guard_paused'
    | 'rate_sync_anomaly'
    | 'rate_probe_failed'
    | 'balance_paused'
    | 'balance_alerting'
    | 'quality_paused'
    | 'error'
    | 'rate_limited'
    | 'overloaded'
    | 'temp_unschedulable'
    | 'expired'
    | string
  anomaly_types?: string[]
  reason?: string
  status_filter: string
}

export interface SubsiteOverviewSelfOperatedGroup {
  id: number
  name: string
  platform: string
  status: string
  funding_mode?: string
  total_accounts: number
  active_accounts: number
  anomalous_accounts: number
  anomalies?: SubsiteOverviewAnomalyAccount[]
}

export interface SubsiteOverviewUpstreamCurrencyTotal {
  currency: string
  total: number
  accounts: number
}

export interface SubsiteOverviewUpstreamHostBalance {
  upstream_host: string
  currency: string
  total: number
  accounts: number
}

export interface SubsiteOverviewLowBalanceAccount {
  id: number
  name: string
  platform: string
  upstream_host?: string
  balance?: number | null
  currency?: string
  status: 'alerting' | 'paused' | 'failed' | string
  status_filter: string
}

export interface SubsiteOverviewUpstreamBalanceSummary {
  total_accounts: number
  with_balance: number
  healthy: number
  alerting: number
  paused: number
  probe_failed: number
  stale?: number
  currencies: SubsiteOverviewUpstreamCurrencyTotal[]
  upstreams?: SubsiteOverviewUpstreamHostBalance[]
  low_balance_accounts?: SubsiteOverviewLowBalanceAccount[]
}

export interface SubsiteSelfOperatedOverviewSummary {
  total_groups: number
  active_groups: number
  total_accounts: number
  active_accounts?: number
  anomalous_accounts: number
  groups: SubsiteOverviewSelfOperatedGroup[]
  ungrouped_anomalies?: SubsiteOverviewAnomalyAccount[]
  ungrouped_anomaly_count?: number
  upstream_balance: SubsiteOverviewUpstreamBalanceSummary
}

export interface SubsiteOverview {
  subsite: SubsiteProfile
  wallet: SubsiteWallet
  stats: SubsiteOverviewStats
  daily_trend: SubsiteDailyTrendPoint[]
  primary_domain?: string
  cname_target?: string
  domains_count?: number
  errored_domains_count?: number
  active_groups_count?: number
  open_tickets_count?: number
  two_factor_enabled?: boolean
  self_operated_summary?: SubsiteSelfOperatedOverviewSummary
}

export interface SubsiteBrandConfig {
  site_name: string
  site_subtitle?: string
  logo_url: string
  contact_url: string
  footer_text: string
  model_plaza_description?: string
  show_main_announcements?: boolean
  show_self_operated_monitor?: boolean
  show_rate_change_hints?: boolean
  usage_ranking_public_enabled?: boolean
}

export interface SubsiteDisplayPreferences {
  api_key_platform_order: string[]
  channel_status_group_order: number[]
  default_smart_routing_enabled: boolean
}

export type UpdateSubsiteDisplayPreferencesRequest = Partial<SubsiteDisplayPreferences>

export interface SubsiteDomain {
  id: number
  subsite_id: number
  domain: string
  domain_type?: SubsiteDomainType
  wildcard_base_domain?: string
  wildcard_prefix?: string
  verify_token: string
  txt_record_host?: string
  cname_target?: string
  dns_verified_at?: string | null
  cert_status: SubsiteCertStatus
  cert_error?: string | null
  cert_error_code?: SubsiteDomainErrorCode | string | null
  cert_error_status?: number | null
  cert_checked_at?: string | null
  is_primary: boolean
  status: SubsiteDomainStatus
  created_at: string
  updated_at: string
}

export interface VerifySubsiteDomainResponse {
  domain: SubsiteDomain
  verified: boolean
  reason_code?: 'verified' | 'domain_disabled' | 'dns_not_matched' | 'txt_not_found' | string
  message?: string
}

export interface SubsiteDomainCNAMECheckResult {
  domain: SubsiteDomain
  matched: boolean
  cname_target: string
  resolved_cname: string
  target_configured: boolean
  reason_code?: 'target_not_configured' | 'cname_matched' | 'a_record_matched' | 'cname_not_detected' | 'cname_mismatch' | string
  message: string
}

export interface SubsiteDomainHTTPSCheckResult {
  domain: SubsiteDomain
  reachable: boolean
  status_code: number
  cert_status: SubsiteCertStatus
  reason_code?: 'https_live' | SubsiteDomainErrorCode | string
  message: string
}

export interface SubsiteGroupConfig {
  group_id: number
  group_name: string
  group_description?: string
  platform: string
  floor_rate_multiplier: number
  base_floor_rate_multiplier?: number
  owner_discount_rate_multiplier?: number | null
  max_rate_multiplier: number
  rate_multiplier: number
  enabled: boolean
  configured?: boolean
  display_name: string
  description: string
  hide_description?: boolean
  sort_order: number
  group_allow_image_generation?: boolean
  group_allow_batch_image_generation?: boolean
  group_image_rate_independent?: boolean
  group_image_rate_multiplier?: number
  image_floor_rate_multiplier?: number
  group_image_price_1k?: number | null
  group_image_price_2k?: number | null
  group_image_price_4k?: number | null
  allow_image_generation?: boolean | null
  effective_allow_image_generation?: boolean
  image_rate_multiplier?: number | null
  effective_image_rate_multiplier?: number
  disabled_models?: string[]
  ccs_preferred_model?: string
  updated_at?: string
}

export type SubsiteGroupAutoSyncVisibility = 'show' | 'hide'
export type SubsiteGroupAutoSyncPricingMode = 'percent' | 'fixed_delta' | 'floor'

export interface SubsiteGroupAutoSyncRule {
  enabled: boolean
  visibility: SubsiteGroupAutoSyncVisibility
  pricing_mode: SubsiteGroupAutoSyncPricingMode
  pricing_value: number
}

export interface UpdateSubsiteGroupAutoSyncRuleRequest extends SubsiteGroupAutoSyncRule {
  apply_existing?: boolean
}

export interface UpdateSubsiteGroupAutoSyncRuleResponse {
  rule: SubsiteGroupAutoSyncRule
  synced_count: number
}

export interface SubsiteAssignableGroup {
  group_id: number
  group_name: string
  display_name: string
  platform: string
  floor_rate_multiplier: number
  base_floor_rate_multiplier?: number
  owner_discount_rate_multiplier?: number | null
  rate_multiplier: number
  enabled: boolean
  is_self_operated: boolean
  sort_order?: number
}

export interface UpdateSubsiteGroupRequest {
  enabled: boolean
  display_name: string
  description: string
  hide_description?: boolean
  rate_multiplier: number
  allow_image_generation?: boolean | null
  image_rate_multiplier?: number | null
  disabled_models?: string[]
  ccs_preferred_model?: string
  sort_order?: number
}

export interface UpdateSubsiteGroupDisplayPayload {
  display_name?: string
  description?: string
  hide_description?: boolean
  ccs_preferred_model?: string
}

export type UpdateSubsiteGroupPayload = UpdateSubsiteGroupRequest | UpdateSubsiteGroupDisplayPayload

export interface BatchSubsiteGroupItem extends UpdateSubsiteGroupRequest {
  group_id: number
}

export interface BatchUpdateSubsiteGroupsResponse {
  items: SubsiteGroupConfig[]
  updated_count: number
  max_markup_ratio?: number
}

export interface SubsiteGroupSortOrderUpdateItem {
  group_id: number
  sort_order: number
}

export interface UpdateSubsiteGroupSortOrdersResponse {
  updated_count: number
}

export type SubsiteGroupToggleHistoryAction = 'listed' | 'unlisted'

export interface SubsiteGroupToggleHistoryEntry {
  id: number
  subsite_id: number
  group_id: number
  group_name: string
  display_name?: string
  old_enabled: boolean
  new_enabled: boolean
  changed_at: string
}

export interface SubsiteGroupToggleHistoryQuery {
  page?: number
  page_size?: number
  action?: SubsiteGroupToggleHistoryAction
  search?: string
}

export interface SubsiteAnnouncement {
  id: number
  subsite_id?: number
  title: string
  content: string
  status: 'draft' | 'active' | 'archived'
  notify_mode: 'silent' | 'popup'
  starts_at?: string | null
  ends_at?: string | null
  created_at: string
  updated_at: string
}

export interface SaveSubsiteAnnouncementRequest {
  title: string
  content: string
  status: 'draft' | 'active' | 'archived'
  notify_mode: 'silent' | 'popup'
  starts_at?: string | null
  ends_at?: string | null
}

export interface SubsiteUserFundingBreakdown {
  owner_transfer_in: number
  owner_redeem_in: number
  owner_clawback_out: number
  owner_net_funded: number
  user_recharged: number
  refunded_amount?: number
  total_funded: number
}

export interface SubsiteDownstreamUser {
  id: number
  email: string
  username: string
  status: 'active' | 'disabled'
  balance_disabled?: boolean
  balance: number
  bonus_balance?: number
  owner_net_funded?: number
  max_refundable_clawback?: number
  max_balance_clawback?: number
  total_spent: number
  total_recharged: number
  refunded_amount?: number
  funding_breakdown?: SubsiteUserFundingBreakdown
  total_requests?: number
  allowed_groups: number[] | null
  group_rates?: Record<number, number>
  api_keys_count?: number
  note?: string
  last_login_at?: string | null
  last_active_at?: string | null
  can_soft_delete?: boolean
  soft_delete_block_reasons?: string[]
  created_at: string
}

export interface SubsiteDownstreamUserDetail extends SubsiteDownstreamUser {
  recent_usage_7d?: number
  recent_requests_7d?: number
}

export interface SubsiteDownstreamUserApiKey {
  id: number
  name: string
  key_prefix: string
  key_masked: string
  status: 'active' | 'inactive' | 'disabled' | 'expired' | 'quota_exhausted' | string
  disable_reason?: string
  disabled_at?: string | null
  can_restore?: boolean
  restore_blocked_reason?: string
  group_id?: number | null
  group_name?: string | null
  quota?: number
  quota_used?: number
  last_used_at?: string | null
  created_at: string
}

export interface RestoreSubsiteUserApiKeyResponse {
  id: number
  status: string
}

export interface SoftDeleteSubsiteUserResponse {
  id: number
  deleted: boolean
}

export interface ResetSubsiteUserPasswordRequest {
  mode: 'reset_link'
  reason: string
}

export interface CreateSubsiteUserRequest {
  email: string
  password: string
  username?: string
}

export interface ResetSubsiteUserPasswordResponse {
  message: string
  reset_url?: string
  email_sent?: boolean
  sessions_revoked?: boolean
}

export interface SubsiteOrderItem {
  id: number
  out_trade_no: string
  user_id: number
  user_email: string
  user_name?: string
  order_type?: 'balance' | 'subscription' | string
  payment_type: string
  currency: string
  amount: number
  pay_amount: number
  fee_rate?: number
  status: string
  refund_amount?: number
  settled_refund_amount?: number
  refund_decision?: 'pending' | 'approved' | 'rejected' | ''
  refund_rejected_at?: string | null
  refund_reject_reason?: string | null
  refund_reason?: string | null
  refund_at?: string | null
  force_refund?: boolean
  refund_requested_at?: string | null
  refund_request_reason?: string | null
  refund_requested_by?: string | null
  plan_id?: number | null
  subscription_group_id?: number | null
  subscription_days?: number | null
  expires_at?: string
  paid_at?: string | null
  completed_at?: string | null
  failed_at?: string | null
  failed_reason?: string | null
  created_at: string
  subsite_commission_reversed?: number
}

export interface SubsiteOrderQuery extends SubsiteListQuery {
  payment_type?: string
  order_type?: string
  start_date?: string
  end_date?: string
  before_created_at?: string
  before_id?: number
}

export interface SubsiteOrderAuditLog {
  id: number
  action: string
  detail: string | null
  operator: string | null
  created_at: string
}

export interface SubsiteOrderDetailResponse {
  order: SubsiteOrderItem
  user_balance?: number | null
  auditLogs?: SubsiteOrderAuditLog[]
  audit_logs?: SubsiteOrderAuditLog[]
}

export interface SubsiteOrderRefundRequestPayload {
  amount: number
  reason: string
  idempotency_key: string
}

export interface SubsiteOrderRefundRequestResult {
  order: SubsiteOrderItem
  idempotent_replay?: boolean
}

export interface SubsiteUserClawbackPreview {
  user_id: number
  user_email?: string
  username?: string
  status?: 'active' | 'disabled'
  balance_disabled?: boolean
  bonus_balance: number
  user_balance: number
  unsettled_balance: number
  available_balance: number
  owner_net_funded: number
  allow_online_balance_clawback?: boolean
  online_reclaimable_balance?: number
  protected_pre_migration_balance?: number
  max_refundable_clawback?: number
  forfeitable_balance?: number
  max_balance_clawback: number
  owner_debt_balance: number
}

export interface SubsiteUserBonusClawbackRequest {
  amount?: number
  zero_out?: boolean
  reason: string
  idempotency_key: string
}

export interface SubsiteUserBonusClawbackResult {
  user_id: number
  deducted_amount: number
  before_balance: number
  after_balance: number
  zero_out: boolean
  idempotent_replay?: boolean
}

export interface SubsiteUserBalanceClawbackRequest {
  amount?: number
  zero_out?: boolean
  reason: string
  idempotency_key: string
}

export interface SubsiteUserBalanceClawbackResult {
  user_id: number
  deducted_amount: number
  before_balance: number
  after_balance: number
  zero_out?: boolean
  debt_offset: number
  owner_refunded: number
  online_clawed_back?: number
  forfeited_amount?: number
  owner_net_funded_remaining: number
  online_reclaimable_remaining?: number
  max_refundable_remaining?: number
  max_deductible_remaining: number
  idempotent_replay?: boolean
}

export type SubsiteDisableReclaimMode = 'none' | 'owner_funded' | 'all_available'

export interface SubsiteDisableAndReclaimRequest {
  reclaim_mode: SubsiteDisableReclaimMode
  reason: string
  idempotency_key: string
}

export interface SubsiteDisableAndReclaimResult {
  user_id: number
  status: 'disabled' | 'active'
  reclaim_mode: SubsiteDisableReclaimMode
  balance_deducted: number
  before_balance: number
  after_balance: number
  bonus_deducted: number
  before_bonus_balance: number
  after_bonus_balance: number
  debt_offset: number
  owner_refunded: number
  online_clawed_back?: number
  forfeited_amount: number
  rebate_reversed?: number
  idempotent_replay?: boolean
  user?: SubsiteDownstreamUser
}

export interface SubsiteCommissionLedgerItem {
  id: number
  subsite_id: number
  source_type: string
  source_ref_id: string
  user_id: number
  user_email?: string
  group_id?: number | null
  group_name?: string | null
  billed_amount: number
  platform_cost: number
  spread_amount: number
  status: SubsiteCommissionStatus
  thaw_at?: string | null
  created_at: string
}

export interface TransferCommissionResponse {
  transferred_amount: number
  available_commission: number
  owner_balance: number
}

export interface SubsiteRedeemCode {
  id: number
  code: string
  value: number
  status: 'unused' | 'used' | 'revoked' | 'expired'
  used_by_user_id?: number | null
  used_by_email?: string | null
  used_at?: string | null
  expires_at?: string | null
  notes?: string
  created_at: string
}

export interface SubsiteRedeemCodeLookupItem {
  id: number
  code: string
  type: 'balance' | 'subsite_bonus' | 'concurrency' | 'subscription' | 'invitation' | string
  value: number
  status: 'unused' | 'used' | 'revoked' | 'expired' | string
  used_by?: number | null
  used_by_username?: string | null
  used_by_email?: string | null
  used_at?: string | null
  expires_at?: string | null
  notes?: string
  created_at: string
}

export interface SubsiteRedeemCodeLookupResponse {
  found: boolean
  redeem_code: SubsiteRedeemCodeLookupItem | null
}

export interface CreateSubsiteRedeemCodesRequest {
  value: number
  count: number
  funding_source: 'balance' | 'commission'
  notes?: string
  expires_in_days?: number
}

export interface CreateSubsiteRedeemCodesResponse {
  codes: SubsiteRedeemCode[]
  total_deducted: number
  funding_source: 'balance' | 'commission'
  remaining_owner_balance?: number
  remaining_available_commission?: number
}

export interface CreateSubsiteBalanceTransferRequest {
  user_id?: number
  email?: string
  amount: number
  funding_source: 'balance' | 'commission'
  notes?: string
}

export interface CreateSubsiteBalanceTransferResponse {
  transfer_id: number
  user_id: number
  user_email?: string
  amount: number
  user_balance_after: number
  owner_balance_after?: number
  available_commission_after?: number
}

export interface SubsiteTicketSummary {
  id: number
  user_id: number
  user_email?: string
  subject: string
  status: 'open' | 'pending' | 'resolved' | 'closed' | string
  priority?: string
  unread_count?: number
  last_reply_at?: string | null
  created_at: string
  updated_at: string
}

export interface SubsiteTicketMessage {
  id: number
  sender_id: number
  sender_role: 'user' | 'subsite_owner' | 'admin' | string
  sender_name?: string
  content: string
  image_only?: boolean
  attachments?: TicketAttachment[]
  created_at: string
}

export interface SubsiteTicketDetail extends SubsiteTicketSummary {
  messages: SubsiteTicketMessage[]
}

export interface CreateSubsiteTicketRequest {
  subject: string
  content: string
  priority?: 'low' | 'normal' | 'high' | string
  attachment_ids?: number[]
}

export interface SubsiteAuditLogItem {
  id: number
  subsite_id: number
  actor_user_id: number
  actor_email?: string
  action: string
  target_type: string
  target_id: string
  detail_json?: Record<string, unknown> | string | null
  ip: string
  created_at: string
}

export interface SubsiteListQuery {
  page?: number
  page_size?: number
  search?: string
  status?: string
  exclude_disabled?: boolean
  balance_disabled?: string
  action?: string
}

function resolveBrowserTimezone(): string | undefined {
  try {
    const tz = Intl.DateTimeFormat().resolvedOptions().timeZone?.trim()
    return tz || undefined
  } catch {
    return undefined
  }
}

export async function getOverview(options?: {
  silentStepUp?: boolean
  timezone?: string
}): Promise<SubsiteOverview> {
  const timezone =
    (options?.timezone !== undefined ? options.timezone.trim() : resolveBrowserTimezone()) || undefined
  const { data } = await apiClient.get<SubsiteOverview>('/subsite-admin/overview', {
    params: timezone ? { timezone } : undefined,
    silentStepUp: options?.silentStepUp,
  })
  return data
}

export async function getBrand(): Promise<SubsiteBrandConfig> {
  const { data } = await apiClient.get<SubsiteBrandConfig>('/subsite-admin/brand')
  return data
}

export async function updateBrand(payload: Partial<SubsiteBrandConfig>): Promise<SubsiteBrandConfig> {
  const { data } = await apiClient.put<SubsiteBrandConfig>('/subsite-admin/brand', payload)
  return data
}

export async function getDisplayPreferences(): Promise<SubsiteDisplayPreferences> {
  const { data } = await apiClient.get<SubsiteDisplayPreferences>('/subsite-admin/display-preferences')
  return data
}

export async function updateDisplayPreferences(
  payload: UpdateSubsiteDisplayPreferencesRequest,
): Promise<SubsiteDisplayPreferences> {
  const { data } = await apiClient.put<SubsiteDisplayPreferences>(
    '/subsite-admin/display-preferences',
    payload,
  )
  return data
}

export interface SubsiteDomainListResponse {
  items: SubsiteDomain[]
  cname_target?: string
  wildcard_base_domains?: string[]
  wildcard_max_per_subsite?: number
  wildcard_used_count?: number
}

export async function listDomains(): Promise<SubsiteDomainListResponse> {
  const { data } = await apiClient.get<
    | {
        items?: SubsiteDomain[]
        cname_target?: string
        wildcard_base_domains?: string[]
        wildcard_max_per_subsite?: number
        wildcard_used_count?: number
      }
    | SubsiteDomain[]
  >('/subsite-admin/domains')
  if (Array.isArray(data)) {
    return { items: data }
  }
  return {
    items: Array.isArray(data?.items) ? data.items : [],
    cname_target: data?.cname_target,
    wildcard_base_domains: Array.isArray(data?.wildcard_base_domains) ? data.wildcard_base_domains : [],
    wildcard_max_per_subsite:
      typeof data?.wildcard_max_per_subsite === 'number' ? data.wildcard_max_per_subsite : undefined,
    wildcard_used_count: typeof data?.wildcard_used_count === 'number' ? data.wildcard_used_count : undefined,
  }
}

export async function addDomain(payload: { domain: string; is_primary?: boolean }): Promise<SubsiteDomain> {
  const { data } = await apiClient.post<SubsiteDomain>('/subsite-admin/domains', payload)
  return data
}

export async function claimWildcardDomain(payload: {
  prefix: string
  base_domain?: string
  is_primary?: boolean
}): Promise<SubsiteDomain> {
  const { data } = await apiClient.post<SubsiteDomain>('/subsite-admin/domains/wildcard', payload)
  return data
}

export async function setPrimaryDomain(id: number): Promise<SubsiteDomain> {
  const { data } = await apiClient.post<SubsiteDomain>(`/subsite-admin/domains/${id}/primary`)
  return data
}

export async function verifyDomainDNS(id: number): Promise<VerifySubsiteDomainResponse> {
  const { data } = await apiClient.post<VerifySubsiteDomainResponse>(`/subsite-admin/domains/${id}/verify-dns`)
  return data
}

export async function checkDomainCNAME(id: number): Promise<SubsiteDomainCNAMECheckResult> {
  const { data } = await apiClient.post<SubsiteDomainCNAMECheckResult>(`/subsite-admin/domains/${id}/check-cname`)
  return data
}

export async function checkDomainHTTPS(id: number): Promise<SubsiteDomainHTTPSCheckResult> {
  const { data } = await apiClient.post<SubsiteDomainHTTPSCheckResult>(`/subsite-admin/domains/${id}/check-https`)
  return data
}

export async function deleteDomain(id: number): Promise<{ message: string }> {
  const { data } = await apiClient.delete<{ message: string }>(`/subsite-admin/domains/${id}`)
  return data
}

export async function listGroups(): Promise<{
  items: SubsiteGroupConfig[]
  max_markup_ratio?: number
  auto_sync_rule?: SubsiteGroupAutoSyncRule
}> {
  const { data } = await apiClient.get<
    | {
        items?: SubsiteGroupConfig[]
        max_markup_ratio?: number
        auto_sync_rule?: SubsiteGroupAutoSyncRule
      }
    | SubsiteGroupConfig[]
  >('/subsite-admin/groups')
  if (Array.isArray(data)) {
    return { items: data }
  }
  return {
    items: Array.isArray(data?.items) ? data.items : [],
    max_markup_ratio: data?.max_markup_ratio,
    auto_sync_rule: data?.auto_sync_rule,
  }
}

export async function getGroupAutoSyncRule(): Promise<SubsiteGroupAutoSyncRule> {
  const { data } = await apiClient.get<SubsiteGroupAutoSyncRule>('/subsite-admin/groups/auto-sync-rule')
  return data
}

export async function updateGroupAutoSyncRule(
  payload: UpdateSubsiteGroupAutoSyncRuleRequest,
): Promise<UpdateSubsiteGroupAutoSyncRuleResponse> {
  const { data } = await apiClient.put<UpdateSubsiteGroupAutoSyncRuleResponse>(
    '/subsite-admin/groups/auto-sync-rule',
    payload,
  )
  return data
}

export async function listAssignableGroups(): Promise<{ items: SubsiteAssignableGroup[] }> {
  const { data } = await apiClient.get<{ items?: SubsiteAssignableGroup[] } | SubsiteAssignableGroup[]>(
    '/subsite-admin/assignable-groups',
  )
  if (Array.isArray(data)) {
    return { items: data }
  }
  return {
    items: Array.isArray(data?.items) ? data.items : [],
  }
}

export async function listGroupModels(groupId: number): Promise<{ models: string[] }> {
  const { data } = await apiClient.get<{ models?: string[] } | string[]>(
    `/subsite-admin/groups/${groupId}/models`,
  )
  if (Array.isArray(data)) {
    return { models: data }
  }
  return {
    models: Array.isArray(data?.models) ? data.models : [],
  }
}

export async function updateGroup(
  groupId: number,
  payload: UpdateSubsiteGroupPayload,
): Promise<SubsiteGroupConfig> {
  const { data } = await apiClient.put<SubsiteGroupConfig>(`/subsite-admin/groups/${groupId}`, payload)
  return data
}

export async function batchUpdateGroups(
  items: BatchSubsiteGroupItem[],
): Promise<BatchUpdateSubsiteGroupsResponse> {
  const { data } = await apiClient.put<BatchUpdateSubsiteGroupsResponse>('/subsite-admin/groups/batch', {
    items,
  })
  return {
    items: Array.isArray(data?.items) ? data.items : [],
    updated_count: Number(data?.updated_count ?? items.length),
    max_markup_ratio: data?.max_markup_ratio,
  }
}

export async function updateGroupSortOrders(
  updates: SubsiteGroupSortOrderUpdateItem[],
): Promise<UpdateSubsiteGroupSortOrdersResponse> {
  const { data } = await apiClient.put<UpdateSubsiteGroupSortOrdersResponse>(
    '/subsite-admin/groups/sort-order',
    { updates },
  )
  return {
    updated_count: Number(data?.updated_count ?? updates.length),
  }
}

export async function listGroupToggleHistory(
  params?: SubsiteGroupToggleHistoryQuery,
): Promise<PaginatedResponse<SubsiteGroupToggleHistoryEntry>> {
  const { data } = await apiClient.get<PaginatedResponse<SubsiteGroupToggleHistoryEntry>>(
    '/subsite-admin/groups/toggle-history',
    { params },
  )
  return data
}

export async function listAnnouncements(
  params?: SubsiteListQuery,
): Promise<PaginatedResponse<SubsiteAnnouncement>> {
  const { data } = await apiClient.get<PaginatedResponse<SubsiteAnnouncement> | SubsiteAnnouncement[]>(
    '/subsite-admin/announcements',
    { params },
  )
  if (Array.isArray(data)) {
    return { items: data, total: data.length, page: 1, page_size: data.length || 20, pages: 1 }
  }
  return data
}

export async function createAnnouncement(
  payload: SaveSubsiteAnnouncementRequest,
): Promise<SubsiteAnnouncement> {
  const { data } = await apiClient.post<SubsiteAnnouncement>('/subsite-admin/announcements', payload)
  return data
}

export async function updateAnnouncement(
  id: number,
  payload: SaveSubsiteAnnouncementRequest,
): Promise<SubsiteAnnouncement> {
  const { data } = await apiClient.put<SubsiteAnnouncement>(`/subsite-admin/announcements/${id}`, payload)
  return data
}

export async function deleteAnnouncement(id: number): Promise<{ message: string }> {
  const { data } = await apiClient.delete<{ message: string }>(`/subsite-admin/announcements/${id}`)
  return data
}

export type SubsiteUserSortBy =
  | 'id'
  | 'email'
  | 'username'
  | 'status'
  | 'balance'
  | 'total_recharged'
  | 'total_funded'
  | 'total_spent'
  | 'last_active_at'
  | 'last_login_at'
  | 'created_at'

export interface SubsiteUserListQuery extends SubsiteListQuery {
  exclude_unrecharged?: boolean
  sort_by?: SubsiteUserSortBy | string
  sort_order?: 'asc' | 'desc'
}

export async function listUsers(
  params?: SubsiteUserListQuery,
): Promise<PaginatedResponse<SubsiteDownstreamUser>> {
  const { data } = await apiClient.get<PaginatedResponse<SubsiteDownstreamUser>>('/subsite-admin/users', {
    params,
  })
  return data
}

export async function createUser(
  payload: CreateSubsiteUserRequest,
): Promise<SubsiteDownstreamUser> {
  const { data } = await apiClient.post<SubsiteDownstreamUser>('/subsite-admin/users', payload)
  return data
}

export async function getUser(id: number): Promise<SubsiteDownstreamUserDetail> {
  const { data } = await apiClient.get<SubsiteDownstreamUserDetail>(`/subsite-admin/users/${id}`)
  return data
}

export async function updateUserStatus(
  id: number,
  status: 'active' | 'disabled',
  reason?: string,
): Promise<SubsiteDownstreamUser> {
  const { data } = await apiClient.put<SubsiteDownstreamUser>(`/subsite-admin/users/${id}/status`, {
    status,
    ...(reason?.trim() ? { reason: reason.trim() } : {}),
  })
  return data
}

export async function updateUserBalanceDisabled(
  id: number,
  balanceDisabled: boolean,
  reason?: string,
): Promise<SubsiteDownstreamUser> {
  const { data } = await apiClient.put<SubsiteDownstreamUser>(`/subsite-admin/users/${id}/balance-disabled`, {
    balance_disabled: balanceDisabled,
    ...(reason?.trim() ? { reason: reason.trim() } : {}),
  })
  return data
}

export async function disableUserAndReclaim(
  id: number,
  payload: SubsiteDisableAndReclaimRequest,
): Promise<SubsiteDisableAndReclaimResult> {
  const { data } = await apiClient.post<SubsiteDisableAndReclaimResult>(
    `/subsite-admin/users/${id}/disable-and-reclaim`,
    payload,
    { headers: { 'Idempotency-Key': payload.idempotency_key } },
  )
  return data
}

export async function updateUserAllowedGroups(
  id: number,
  allowedGroups: number[] | null,
): Promise<SubsiteDownstreamUser> {
  const { data } = await apiClient.put<SubsiteDownstreamUser>(`/subsite-admin/users/${id}/allowed-groups`, {
    allowed_groups: allowedGroups,
  })
  return data
}

export async function updateUserNote(id: number, note: string): Promise<SubsiteDownstreamUser> {
  const { data } = await apiClient.put<SubsiteDownstreamUser>(`/subsite-admin/users/${id}/note`, {
    note,
  })
  return data
}

export async function setUserGroupRate(
  id: number,
  groupId: number,
  rateMultiplier: number,
): Promise<{ group_id: number; rate_multiplier: number }> {
  const { data } = await apiClient.put<{ group_id: number; rate_multiplier: number }>(
    `/subsite-admin/users/${id}/group-rates/${groupId}`,
    { rate_multiplier: rateMultiplier },
  )
  return data
}

export async function deleteUserGroupRate(id: number, groupId: number): Promise<{ message: string }> {
  const { data } = await apiClient.delete<{ message: string }>(
    `/subsite-admin/users/${id}/group-rates/${groupId}`,
  )
  return data
}

export async function resetUserPassword(
  id: number,
  payload: ResetSubsiteUserPasswordRequest,
): Promise<ResetSubsiteUserPasswordResponse> {
  const { data } = await apiClient.post<ResetSubsiteUserPasswordResponse>(
    `/subsite-admin/users/${id}/reset-password`,
    payload,
  )
  return data
}

export async function listUserApiKeys(id: number): Promise<SubsiteDownstreamUserApiKey[]> {
  const { data } = await apiClient.get<{ items?: SubsiteDownstreamUserApiKey[] } | SubsiteDownstreamUserApiKey[]>(
    `/subsite-admin/users/${id}/api-keys`,
  )
  return Array.isArray(data) ? data : Array.isArray(data?.items) ? data.items : []
}

export async function disableUserApiKey(
  id: number,
  keyId: number,
  reason?: string,
): Promise<{ message: string }> {
  const { data } = await apiClient.post<{ message: string }>(
    `/subsite-admin/users/${id}/api-keys/${keyId}/disable`,
    reason?.trim() ? { reason: reason.trim() } : {},
  )
  return data
}

export async function restoreUserApiKey(
  id: number,
  keyId: number,
): Promise<RestoreSubsiteUserApiKeyResponse> {
  const { data } = await apiClient.post<RestoreSubsiteUserApiKeyResponse>(
    `/subsite-admin/users/${id}/api-keys/${keyId}/restore`,
    {},
  )
  return data
}

export async function softDeleteUser(id: number): Promise<SoftDeleteSubsiteUserResponse> {
  const { data } = await apiClient.delete<SoftDeleteSubsiteUserResponse>(
    `/subsite-admin/users/${id}`,
  )
  return data
}

export async function listOrders(params?: SubsiteOrderQuery): Promise<PaginatedResponse<SubsiteOrderItem>> {
  const { data } = await apiClient.get<PaginatedResponse<SubsiteOrderItem>>('/subsite-admin/orders', {
    params,
  })
  return data
}

export async function getOrder(id: number): Promise<SubsiteOrderDetailResponse> {
  const { data } = await apiClient.get<SubsiteOrderDetailResponse>(`/subsite-admin/orders/${id}`)
  return data
}

export async function requestOrderRefund(
  id: number,
  payload: SubsiteOrderRefundRequestPayload,
): Promise<SubsiteOrderRefundRequestResult> {
  const { data } = await apiClient.post<SubsiteOrderRefundRequestResult>(
    `/subsite-admin/orders/${id}/refund-request`,
    payload,
    { headers: { 'Idempotency-Key': payload.idempotency_key } },
  )
  return data
}

export async function getUserClawbackPreview(userId: number): Promise<SubsiteUserClawbackPreview> {
  const { data } = await apiClient.get<SubsiteUserClawbackPreview>(
    `/subsite-admin/users/${userId}/clawback-preview`,
  )
  return data
}

export async function clawbackUserBonus(
  userId: number,
  payload: SubsiteUserBonusClawbackRequest,
): Promise<SubsiteUserBonusClawbackResult> {
  const { data } = await apiClient.post<SubsiteUserBonusClawbackResult>(
    `/subsite-admin/users/${userId}/bonus-clawback`,
    payload,
    { headers: { 'Idempotency-Key': payload.idempotency_key } },
  )
  return data
}

export async function clawbackUserBalance(
  userId: number,
  payload: SubsiteUserBalanceClawbackRequest,
): Promise<SubsiteUserBalanceClawbackResult> {
  const { data } = await apiClient.post<SubsiteUserBalanceClawbackResult>(
    `/subsite-admin/users/${userId}/balance-clawback`,
    payload,
    { headers: { 'Idempotency-Key': payload.idempotency_key } },
  )
  return data
}

export async function listCommissionLedger(
  params?: SubsiteListQuery & { source_type?: string },
): Promise<PaginatedResponse<SubsiteCommissionLedgerItem>> {
  const { data } = await apiClient.get<PaginatedResponse<SubsiteCommissionLedgerItem>>(
    '/subsite-admin/commission-ledger',
    { params },
  )
  return data
}

export async function transferCommissionToBalance(
  payload: { amount?: number },
): Promise<TransferCommissionResponse> {
  const { data } = await apiClient.post<TransferCommissionResponse>(
    '/subsite-admin/commission/transfer-to-balance',
    payload,
  )
  return data
}

export async function listRedeemCodes(
  params?: SubsiteListQuery,
): Promise<PaginatedResponse<SubsiteRedeemCode>> {
  const { data } = await apiClient.get<PaginatedResponse<SubsiteRedeemCode>>('/subsite-admin/redeem-codes', {
    params,
  })
  return data
}

export async function lookupRedeemCode(code: string): Promise<SubsiteRedeemCodeLookupResponse> {
  const { data } = await apiClient.post<SubsiteRedeemCodeLookupResponse>(
    '/subsite-admin/redeem-codes/lookup',
    { code: code.trim() },
  )
  return data
}

export async function createRedeemCodes(
  payload: CreateSubsiteRedeemCodesRequest,
): Promise<CreateSubsiteRedeemCodesResponse> {
  const { data } = await apiClient.post<CreateSubsiteRedeemCodesResponse>(
    '/subsite-admin/redeem-codes',
    payload,
  )
  return data
}

export async function revokeRedeemCode(id: number): Promise<{ message: string; refunded_amount?: number }> {
  const { data } = await apiClient.post<{ message: string; refunded_amount?: number }>(
    `/subsite-admin/redeem-codes/${id}/revoke`,
  )
  return data
}

export async function createBalanceTransfer(
  payload: CreateSubsiteBalanceTransferRequest,
): Promise<CreateSubsiteBalanceTransferResponse> {
  const { data } = await apiClient.post<CreateSubsiteBalanceTransferResponse>(
    '/subsite-admin/balance-transfers',
    payload,
  )
  return data
}

export interface SubsiteTicketSettings {
  min_balance: number | null
  daily_limit: number | null
  effective_min_balance: number
  effective_daily_limit: number
  global_min_balance: number
  global_daily_limit: number
}

export interface UpdateSubsiteTicketSettingsRequest {
  min_balance: number | null
  daily_limit: number | null
}

export async function getTicketSettings(): Promise<SubsiteTicketSettings> {
  const { data } = await apiClient.get<SubsiteTicketSettings>('/subsite-admin/tickets/settings')
  return data
}

export async function updateTicketSettings(
  payload: UpdateSubsiteTicketSettingsRequest,
): Promise<SubsiteTicketSettings> {
  const { data } = await apiClient.put<SubsiteTicketSettings>('/subsite-admin/tickets/settings', payload)
  return data
}

export async function listTickets(
  params?: SubsiteListQuery,
): Promise<PaginatedResponse<SubsiteTicketSummary>> {
  const { data } = await apiClient.get<PaginatedResponse<SubsiteTicketSummary>>('/subsite-admin/tickets', {
    params,
  })
  return data
}

export async function createTicket(
  payload: CreateSubsiteTicketRequest,
): Promise<SubsiteTicketDetail> {
  const { data } = await apiClient.post<SubsiteTicketDetail>('/subsite-admin/tickets', payload)
  return data
}

export async function getTicket(id: number): Promise<SubsiteTicketDetail> {
  const { data } = await apiClient.get<SubsiteTicketDetail>(`/subsite-admin/tickets/${id}`)
  return data
}

export async function replyTicket(
  id: number,
  payload: { content: string; attachment_ids?: number[] },
): Promise<SubsiteTicketMessage> {
  const { data } = await apiClient.post<SubsiteTicketMessage>(`/subsite-admin/tickets/${id}/reply`, payload)
  return data
}

export async function uploadTicketAttachment(
  file: File,
  signal?: AbortSignal,
): Promise<TicketAttachment> {
  const form = new FormData()
  form.append('file', file)
  const { data } = await apiClient.post<TicketAttachment>('/subsite-admin/tickets/attachments', form, {
    headers: { 'Content-Type': 'multipart/form-data' },
    signal,
  })
  return data
}

export async function deletePendingTicketAttachment(attachmentId: number): Promise<void> {
  await apiClient.delete(`/subsite-admin/tickets/attachments/${attachmentId}`)
}

export async function fetchTicketAttachmentBlob(
  ticketId: number,
  attachmentId: number,
  signal?: AbortSignal,
): Promise<Blob> {
  const { data } = await apiClient.get<Blob>(
    `/subsite-admin/tickets/${ticketId}/attachments/${attachmentId}`,
    {
      responseType: 'blob',
      signal,
    },
  )
  return data
}

export async function updateTicketStatus(
  id: number,
  status: string,
): Promise<SubsiteTicketSummary> {
  const { data } = await apiClient.put<SubsiteTicketSummary>(`/subsite-admin/tickets/${id}/status`, {
    status,
  })
  return data
}

export async function listAuditLogs(
  params?: SubsiteListQuery,
): Promise<PaginatedResponse<SubsiteAuditLogItem>> {
  const { data } = await apiClient.get<PaginatedResponse<SubsiteAuditLogItem>>('/subsite-admin/audit-logs', {
    params,
  })
  return data
}

export type SubsiteCaptchaProvider = 'disabled' | 'turnstile' | 'tencent' | 'aliyun'
export type SubsiteOAuthMode = 'disabled' | 'inherit_platform' | 'custom'
export type SubsiteOAuthProviderKey =
  | 'github'
  | 'google'
  | 'linuxdo'
  | 'oidc'
  | 'wechat'
  | 'dingtalk'
export type SubsiteSMTPMode = 'inherit_platform' | 'custom' | 'disabled'

export interface SubsiteOAuthProviderConfigDTO {
  provider: SubsiteOAuthProviderKey | string
  mode: SubsiteOAuthMode
  client_id: string
  client_secret_configured: boolean
  scopes: string
  callback_url?: string
  provider_name?: string
  issuer_url?: string
  discovery_url?: string
  authorize_url?: string
  token_url?: string
  userinfo_url?: string
  jwks_url?: string
  token_auth_method?: string
  use_pkce?: boolean
  validate_id_token?: boolean
  allowed_signing_algs?: string
  clock_skew_seconds?: number
  require_email_verified?: boolean
  userinfo_email_path?: string
  userinfo_id_path?: string
  userinfo_username_path?: string
  open_enabled?: boolean
  open_app_id?: string
  open_app_secret_configured?: boolean
  mp_enabled?: boolean
  mp_app_id?: string
  mp_app_secret_configured?: boolean
  corp_restriction_policy?: string
  internal_corp_id?: string
}

export type SubsiteSMTPProvider = 'smtp' | 'cloudflare'

export interface SubsiteSecurityConfigDTO {
  subsite_id: number
  captcha_provider: SubsiteCaptchaProvider
  turnstile_site_key: string
  turnstile_secret_key_configured: boolean
  tencent_app_id: string
  tencent_region: string
  tencent_app_secret_key_configured: boolean
  tencent_cloud_secret_id_configured: boolean
  tencent_cloud_secret_key_configured: boolean
  aliyun_scene_id: string
  aliyun_prefix: string
  aliyun_region: string
  aliyun_access_key_id_configured: boolean
  aliyun_access_key_secret_configured: boolean
  oauth_providers: Record<string, SubsiteOAuthProviderConfigDTO>
  smtp_mode: SubsiteSMTPMode
  smtp_provider?: SubsiteSMTPProvider
  smtp_cloudflare_account_id?: string
  smtp_host: string
  smtp_port: number
  smtp_username: string
  smtp_from_email: string
  smtp_from_name: string
  smtp_use_tls: boolean
  smtp_password_configured: boolean
  email_verify_enabled?: boolean
  admin_disabled_captcha: boolean
  admin_disabled_oauth: boolean
  admin_disabled_smtp: boolean
  admin_reset_reason: string
  admin_updated_by?: number | null
  updated_at?: string | null
}

export interface UpdateSubsiteCaptchaSecurityRequest {
  captcha_provider: SubsiteCaptchaProvider
  turnstile_site_key?: string
  turnstile_secret_key?: string
  tencent_app_id?: string
  tencent_region?: string
  tencent_app_secret_key?: string
  tencent_cloud_secret_id?: string
  tencent_cloud_secret_key?: string
  aliyun_scene_id?: string
  aliyun_prefix?: string
  aliyun_region?: string
  aliyun_access_key_id?: string
  aliyun_access_key_secret?: string
}

export interface UpdateSubsiteOAuthProviderItem {
  mode: SubsiteOAuthMode
  client_id?: string
  client_secret?: string
  scopes?: string
  provider_name?: string
  issuer_url?: string
  discovery_url?: string
  authorize_url?: string
  token_url?: string
  userinfo_url?: string
  jwks_url?: string
  token_auth_method?: string
  use_pkce?: boolean
  validate_id_token?: boolean
  allowed_signing_algs?: string
  clock_skew_seconds?: number
  require_email_verified?: boolean
  userinfo_email_path?: string
  userinfo_id_path?: string
  userinfo_username_path?: string
  open_enabled?: boolean
  open_app_id?: string
  open_app_secret?: string
  mp_enabled?: boolean
  mp_app_id?: string
  mp_app_secret?: string
  corp_restriction_policy?: string
  internal_corp_id?: string
}

export interface UpdateSubsiteOAuthSecurityRequest {
  oauth_providers: Record<string, UpdateSubsiteOAuthProviderItem>
}

export interface UpdateSubsiteSMTPSecurityRequest {
  smtp_mode: SubsiteSMTPMode
  smtp_provider?: SubsiteSMTPProvider
  smtp_cloudflare_account_id?: string
  smtp_host?: string
  smtp_port?: number
  smtp_username?: string
  smtp_from_email?: string
  smtp_from_name?: string
  smtp_use_tls?: boolean
  smtp_password?: string
  email_verify_enabled?: boolean
}

export interface TestSubsiteSMTPSecurityRequest {
  smtp_provider?: SubsiteSMTPProvider
  smtp_cloudflare_account_id?: string
  smtp_host?: string
  smtp_port?: number
  smtp_username?: string
  smtp_from_email?: string
  smtp_from_name?: string
  smtp_use_tls?: boolean
  smtp_password?: string
  to_email?: string
}

export async function getSecurityConfig(): Promise<SubsiteSecurityConfigDTO> {
  const { data } = await apiClient.get<SubsiteSecurityConfigDTO>('/subsite-admin/security')
  return data
}

export async function updateSecurityCaptcha(
  payload: UpdateSubsiteCaptchaSecurityRequest,
): Promise<SubsiteSecurityConfigDTO> {
  const { data } = await apiClient.put<SubsiteSecurityConfigDTO>(
    '/subsite-admin/security/captcha',
    payload,
  )
  return data
}

export async function updateSecurityOAuth(
  payload: UpdateSubsiteOAuthSecurityRequest,
): Promise<SubsiteSecurityConfigDTO> {
  const { data } = await apiClient.put<SubsiteSecurityConfigDTO>(
    '/subsite-admin/security/oauth',
    payload,
  )
  return data
}

export async function updateSecuritySMTP(
  payload: UpdateSubsiteSMTPSecurityRequest,
): Promise<SubsiteSecurityConfigDTO> {
  const { data } = await apiClient.put<SubsiteSecurityConfigDTO>(
    '/subsite-admin/security/smtp',
    payload,
  )
  return data
}

export async function testSecuritySMTP(
  payload: TestSubsiteSMTPSecurityRequest,
): Promise<{ ok: boolean }> {
  const { data } = await apiClient.post<{ ok: boolean }>(
    '/subsite-admin/security/smtp/test',
    payload,
  )
  return data
}

// ==================== R1: Custom Invite Rebate ====================

export interface SubsiteAffiliateConfig {
  enabled: boolean
  rate_percent: number | null
  platform_baseline_percent: number
  platform_affiliate_enabled?: boolean
  rebate_freeze_hours?: number
  available_commission: number
  debt_balance?: number
  owner_balance: number
  owner_frozen_balance?: number
  owner_spendable_balance?: number
}

export interface UpdateSubsiteAffiliateConfigRequest {
  enabled?: boolean
  rate_percent?: number | null
  clear_rate_percent?: boolean
}

export interface SubsiteAffiliateUserRate {
  subsite_id: number
  user_id: number
  email: string
  username: string
  status?: string
  rate_percent: number | null
  updated_by?: number | null
  created_at?: string | null
  updated_at?: string | null
}

export interface SubsiteAffiliateUserRateQuery extends SubsiteListQuery {
  status?: string
  configured_only?: boolean
}

export type SubsiteAffiliateRecordAction = 'accrue' | 'refund_reversal'
export type SubsiteAffiliateRecordSourceType =
  | 'payment_order'
  | 'redeem_code'
  | 'sub_user_transfer'
  | 'adjustment'
export type SubsiteAffiliateRecordStatus = 'frozen' | 'available' | 'reversed'

export interface SubsiteAffiliateRecord {
  id: number
  action: SubsiteAffiliateRecordAction
  source_type: SubsiteAffiliateRecordSourceType
  status: SubsiteAffiliateRecordStatus
  inviter_id: number
  inviter_email: string
  inviter_username: string
  invitee_id: number
  invitee_email: string
  invitee_username: string
  principal_amount?: number | null
  rebate_amount: number
  platform_amount: number
  subsite_owner_excess_amount: number
  owner_commission_deducted: number
  owner_balance_deducted: number
  frozen_until?: string | null
  created_at: string
}

export interface SubsiteAffiliateRecordSummary {
  total_accrued: number
  total_reversed: number
  platform_amount: number
  subsite_owner_excess_amount: number
  owner_commission_deducted: number
  owner_balance_deducted: number
}

export interface SubsiteAffiliateRecordsResponse extends PaginatedResponse<SubsiteAffiliateRecord> {
  summary?: SubsiteAffiliateRecordSummary
}

export interface SubsiteAffiliateRecordQuery {
  page?: number
  page_size?: number
  action?: SubsiteAffiliateRecordAction | ''
  source_type?: SubsiteAffiliateRecordSourceType | ''
  status?: SubsiteAffiliateRecordStatus | ''
  search?: string
  start_at?: string
  end_at?: string
  timezone?: string
  sort_by?:
    | 'created_at'
    | 'rebate_amount'
    | 'principal_amount'
    | 'platform_amount'
    | 'subsite_owner_excess_amount'
    | 'frozen_until'
  sort_order?: 'asc' | 'desc'
}

export async function getAffiliateConfig(): Promise<SubsiteAffiliateConfig> {
  const { data } = await apiClient.get<SubsiteAffiliateConfig>('/subsite-admin/affiliate-config')
  return data
}

export async function updateAffiliateConfig(
  payload: UpdateSubsiteAffiliateConfigRequest,
): Promise<SubsiteAffiliateConfig> {
  const { data } = await apiClient.put<SubsiteAffiliateConfig>('/subsite-admin/affiliate-config', payload)
  return data
}

export async function listAffiliateUserRates(
  params?: SubsiteAffiliateUserRateQuery,
): Promise<PaginatedResponse<SubsiteAffiliateUserRate>> {
  const { data } = await apiClient.get<PaginatedResponse<SubsiteAffiliateUserRate>>(
    '/subsite-admin/affiliate-user-rates',
    { params },
  )
  return data
}

export async function setUserAffiliateRate(
  userId: number,
  ratePercent: number,
): Promise<SubsiteAffiliateUserRate> {
  const { data } = await apiClient.put<SubsiteAffiliateUserRate>(
    `/subsite-admin/users/${userId}/affiliate-rate`,
    { rate_percent: ratePercent },
  )
  return data
}

export async function deleteUserAffiliateRate(userId: number): Promise<{ message: string }> {
  const { data } = await apiClient.delete<{ message: string }>(
    `/subsite-admin/users/${userId}/affiliate-rate`,
  )
  return data
}

export async function listAffiliateRecords(
  params?: SubsiteAffiliateRecordQuery,
): Promise<SubsiteAffiliateRecordsResponse> {
  const { data } = await apiClient.get<SubsiteAffiliateRecordsResponse>(
    '/subsite-admin/affiliate-records',
    {
      params: {
        page: params?.page ?? 1,
        page_size: params?.page_size ?? 20,
        action: params?.action || undefined,
        source_type: params?.source_type || undefined,
        status: params?.status || undefined,
        search: params?.search?.trim() || undefined,
        start_at: params?.start_at || undefined,
        end_at: params?.end_at || undefined,
        timezone: params?.timezone || undefined,
        sort_by: params?.sort_by || undefined,
        sort_order: params?.sort_order || undefined,
      },
    },
  )
  return data
}

// ==================== R2: Self-Operated Accounts & Groups ====================

export type SubsiteSelfOperatedFundingMode = 'bonus_only' | 'balance_only'
export type SubsiteSelfOperatedAccountType =
  | 'apikey'
  | 'upstream'
  | 'oauth'
  | 'setup-token'
  | 'cloudflare'
  | 'bedrock'
  | 'service_account'

export interface SubsiteSelfOperatedAccount {
  id: number
  name: string
  notes?: string | null
  platform: string
  type: SubsiteSelfOperatedAccountType | string
  credentials?: Record<string, unknown>
  credentials_status?: Record<string, unknown>
  extra?: ({
    upstream_billing_rate_sync_enabled?: boolean
    upstream_billing_probe_enabled?: boolean
    upstream_billing_probe_interval_minutes?: number
    upstream_billing_probe_balance_interval_minutes?: number
    upstream_billing_probe?: UpstreamBillingProbeSnapshot
    upstream_balance_alert?: UpstreamBalanceAlertConfig
    upstream_balance_alert_state?: UpstreamBalanceAlertState
    upstream_balance_pause?: {
      at?: string
      threshold?: number
      balance?: number
      unit?: string
      confirm_count?: number
    }
    upstream_rate_guard?: {
      enabled: boolean
      mode: 'selling_price' | 'custom' | 'both'
      max_rate_multiplier?: number | null
      auto_resume?: boolean
    }
    upstream_rate_guard_pause?: {
      at?: string
      reason?: string
      upstream_rate?: number
      rate_source?: string
      threshold?: number
      group_id?: number | null
      group_name?: string
    }
    schedulable_manual_off?: {
      at?: string
      by?: number | null
      source?: string
    }
    quality_pauses?: Record<string, { at?: string; reason?: string; plan_id?: number }>
  } & Record<string, unknown>)
  pool_mode?: boolean
  concurrency: number
  current_concurrency?: number | null
  load_factor?: number | null
  proxy_id?: number | null
  proxy?: {
    id: number
    name: string
    protocol: string
    host: string
    port: number
    username?: string | null
    status: string
  } | null
  priority: number
  rate_multiplier?: number | null
  status: 'active' | 'disabled' | 'error' | string
  error_message?: string
  rate_limited_at?: string | null
  rate_limit_reset_at?: string | null
  overload_until?: string | null
  temp_unschedulable_until?: string | null
  temp_unschedulable_reason?: string | null
  last_used_at?: string | null
  expires_at?: number | null
  auto_pause_on_expired?: boolean
  created_at: string
  updated_at: string
  schedulable: boolean
  group_ids?: number[]
}

export interface SubsiteSelfOperatedAccountQuery extends SubsiteListQuery {
  platform?: string
  type?: string
  status?: string
  group_id?: number | string
  upstream_host?: string
  has_upstream_balance?: boolean
  sort_by?: string
  sort_order?: 'asc' | 'desc'
}

export interface CreateSubsiteSelfOperatedAccountRequest {
  name: string
  notes?: string | null
  platform: string
  type: string
  credentials: Record<string, unknown>
  model_mapping?: Record<string, string>
  extra?: Record<string, unknown>
  concurrency?: number
  priority?: number
  rate_multiplier?: number | null
  load_factor?: number | null
  proxy_id?: number | null
  group_ids?: number[]
  expires_at?: number | null
  auto_pause_on_expired?: boolean
  probe_enabled?: boolean
  rate_sync_enabled?: boolean
  probe_interval_minutes?: number
  probe_balance_interval_minutes?: number
}

export interface UpdateSubsiteSelfOperatedAccountRequest {
  name?: string
  notes?: string | null
  type?: string
  credentials?: Record<string, unknown>
  model_mapping?: Record<string, string>
  extra?: Record<string, unknown>
  concurrency?: number
  priority?: number
  rate_multiplier?: number | null
  load_factor?: number | null
  status?: 'active' | 'disabled'
  schedulable?: boolean
  proxy_id?: number | null
  clear_proxy?: boolean
  group_ids?: number[]
  expires_at?: number | null
  auto_pause_on_expired?: boolean
  probe_enabled?: boolean
  rate_sync_enabled?: boolean
  probe_interval_minutes?: number
  probe_balance_interval_minutes?: number
  skip_auto_probe?: boolean
}

export interface SubsiteSelfOperatedGroupBoundAccount {
  account_id: number
  name: string
  platform: string
  type: string
  status: string
  schedulable: boolean
  priority: number
  rate_multiplier: number
}

export interface SubsiteSelfOperatedGroup {
  id: number
  name: string
  description?: string | null
  platform: string
  rate_multiplier: number
  sort_order?: number
  is_exclusive: boolean
  status: 'active' | 'disabled' | string
  subscription_type?: string
  daily_limit_usd?: number | null
  weekly_limit_usd?: number | null
  monthly_limit_usd?: number | null
  long_context_pricing_enabled?: boolean
  auto_priority_by_rate_enabled?: boolean
  cross_protocol_conversion_enabled?: boolean
  allow_messages_dispatch?: boolean
  ccs_preferred_model?: string
  allow_image_generation?: boolean
  allow_batch_image_generation?: boolean
  image_rate_independent?: boolean
  image_rate_multiplier?: number
  image_price_1k?: number | null
  image_price_2k?: number | null
  image_price_4k?: number | null
  video_price_480p?: number | null
  video_price_720p?: number | null
  video_price_1080p?: number | null
  video_model_prices?: Record<string, Record<string, number>> | null
  search_price_per_1k?: number | null
  supported_model_scopes?: string[] | null
  subsite_id?: number | null
  is_self_operated?: boolean
  self_operated_funding_mode: SubsiteSelfOperatedFundingMode
  account_count: number
  active_account_count: number
  current_concurrency?: number
  max_concurrency?: number
  quality_check_enabled?: boolean
  bound_accounts?: SubsiteSelfOperatedGroupBoundAccount[]
  account_groups?: SubsiteSelfOperatedGroupBoundAccount[]
  created_at: string
  updated_at: string
}

export interface SubsiteSelfOperatedGroupQuery extends SubsiteListQuery {
  platform?: string
  status?: string
}

export interface CreateSubsiteSelfOperatedGroupRequest {
  name: string
  description?: string | null
  platform: string
  rate_multiplier?: number
  is_exclusive?: boolean
  self_operated_funding_mode: SubsiteSelfOperatedFundingMode
  daily_limit_usd?: number | null
  weekly_limit_usd?: number | null
  monthly_limit_usd?: number | null
  long_context_pricing_enabled?: boolean
  auto_priority_by_rate_enabled?: boolean
  cross_protocol_conversion_enabled?: boolean
  allow_messages_dispatch?: boolean
  ccs_preferred_model?: string
  allow_image_generation?: boolean
  allow_batch_image_generation?: boolean
  image_rate_independent?: boolean
  image_rate_multiplier?: number
  image_price_1k?: number | null
  image_price_2k?: number | null
  image_price_4k?: number | null
  video_price_480p?: number | null
  video_price_720p?: number | null
  video_price_1080p?: number | null
  video_model_prices?: Record<string, Record<string, number>> | null
  search_price_per_1k?: number | null
  supported_model_scopes?: string[] | null
  sort_order?: number
  account_ids?: number[]
}

export interface UpdateSubsiteSelfOperatedGroupRequest {
  name?: string
  description?: string | null
  platform?: string
  rate_multiplier?: number
  is_exclusive?: boolean
  status?: 'active' | 'disabled'
  self_operated_funding_mode?: SubsiteSelfOperatedFundingMode
  daily_limit_usd?: number | null
  weekly_limit_usd?: number | null
  monthly_limit_usd?: number | null
  long_context_pricing_enabled?: boolean
  auto_priority_by_rate_enabled?: boolean
  cross_protocol_conversion_enabled?: boolean
  allow_messages_dispatch?: boolean
  ccs_preferred_model?: string
  allow_image_generation?: boolean
  allow_batch_image_generation?: boolean
  image_rate_independent?: boolean
  image_rate_multiplier?: number
  image_price_1k?: number | null
  image_price_2k?: number | null
  image_price_4k?: number | null
  video_price_480p?: number | null
  video_price_720p?: number | null
  video_price_1080p?: number | null
  video_model_prices?: Record<string, Record<string, number>> | null
  search_price_per_1k?: number | null
  supported_model_scopes?: string[] | null
  sort_order?: number
}

export async function listSelfOperatedAccounts(
  params?: SubsiteSelfOperatedAccountQuery,
  options?: { signal?: AbortSignal },
): Promise<PaginatedResponse<SubsiteSelfOperatedAccount>> {
  const { data } = await apiClient.get<PaginatedResponse<SubsiteSelfOperatedAccount>>(
    '/subsite-admin/self-operated/accounts',
    { params, signal: options?.signal },
  )
  return data
}

export async function getSelfOperatedAccount(id: number): Promise<SubsiteSelfOperatedAccount> {
  const { data } = await apiClient.get<SubsiteSelfOperatedAccount>(
    `/subsite-admin/self-operated/accounts/${id}`,
  )
  return data
}

export async function createSelfOperatedAccount(
  payload: CreateSubsiteSelfOperatedAccountRequest,
): Promise<SubsiteSelfOperatedAccount> {
  const { data } = await apiClient.post<SubsiteSelfOperatedAccount>(
    '/subsite-admin/self-operated/accounts',
    payload,
  )
  return data
}

export async function updateSelfOperatedAccount(
  id: number,
  payload: UpdateSubsiteSelfOperatedAccountRequest,
): Promise<SubsiteSelfOperatedAccount> {
  const { data } = await apiClient.put<SubsiteSelfOperatedAccount>(
    `/subsite-admin/self-operated/accounts/${id}`,
    payload,
  )
  return data
}

export async function toggleSelfOperatedAccountStatus(
  id: number,
  payload: { status?: 'active' | 'disabled'; schedulable?: boolean },
): Promise<SubsiteSelfOperatedAccount> {
  const { data } = await apiClient.patch<SubsiteSelfOperatedAccount>(
    `/subsite-admin/self-operated/accounts/${id}/status`,
    payload,
  )
  return data
}

export async function deleteSelfOperatedAccount(id: number): Promise<{ message: string }> {
  const { data } = await apiClient.delete<{ message: string }>(
    `/subsite-admin/self-operated/accounts/${id}`,
  )
  return data
}

export async function listSelfOperatedGroups(
  params?: SubsiteSelfOperatedGroupQuery,
): Promise<PaginatedResponse<SubsiteSelfOperatedGroup>> {
  const { data } = await apiClient.get<PaginatedResponse<SubsiteSelfOperatedGroup>>(
    '/subsite-admin/self-operated/groups',
    { params },
  )
  return data
}

export async function getSelfOperatedGroup(id: number): Promise<SubsiteSelfOperatedGroup> {
  const { data } = await apiClient.get<SubsiteSelfOperatedGroup>(
    `/subsite-admin/self-operated/groups/${id}`,
  )
  return data
}

export async function createSelfOperatedGroup(
  payload: CreateSubsiteSelfOperatedGroupRequest,
): Promise<SubsiteSelfOperatedGroup> {
  const { data } = await apiClient.post<SubsiteSelfOperatedGroup>(
    '/subsite-admin/self-operated/groups',
    payload,
  )
  return data
}

export async function updateSelfOperatedGroup(
  id: number,
  payload: UpdateSubsiteSelfOperatedGroupRequest,
): Promise<SubsiteSelfOperatedGroup> {
  const { data } = await apiClient.put<SubsiteSelfOperatedGroup>(
    `/subsite-admin/self-operated/groups/${id}`,
    payload,
  )
  return data
}

export async function toggleSelfOperatedGroupStatus(
  id: number,
  status: 'active' | 'disabled',
): Promise<SubsiteSelfOperatedGroup> {
  const { data } = await apiClient.patch<SubsiteSelfOperatedGroup>(
    `/subsite-admin/self-operated/groups/${id}/status`,
    { status },
  )
  return data
}

export async function switchSelfOperatedGroupFundingMode(
  id: number,
  mode: SubsiteSelfOperatedFundingMode,
): Promise<SubsiteSelfOperatedGroup> {
  const { data } = await apiClient.patch<SubsiteSelfOperatedGroup>(
    `/subsite-admin/self-operated/groups/${id}/funding-mode`,
    { self_operated_funding_mode: mode },
  )
  return data
}

export async function bindSelfOperatedGroupAccounts(
  id: number,
  accountIds: number[],
): Promise<{ group_id: number; account_ids: number[] }> {
  const { data } = await apiClient.put<{ group_id: number; account_ids: number[] }>(
    `/subsite-admin/self-operated/groups/${id}/accounts`,
    { account_ids: accountIds },
  )
  return data
}

export type SubsiteGroupAccountPriorityPlanItem = GroupAccountPriorityPlanItem
export type SubsiteGroupAutoPriorityResult = GroupAutoPriorityResult

export async function previewSelfOperatedGroupAutoPriority(
  id: number,
): Promise<SubsiteGroupAutoPriorityResult> {
  const { data } = await apiClient.get<SubsiteGroupAutoPriorityResult>(
    `/subsite-admin/self-operated/groups/${id}/auto-priority/preview`,
    SILENT_STEP_UP,
  )
  return data
}

export async function autoConfigureSelfOperatedGroupPriority(
  id: number,
): Promise<SubsiteGroupAutoPriorityResult> {
  const { data } = await apiClient.post<SubsiteGroupAutoPriorityResult>(
    `/subsite-admin/self-operated/groups/${id}/auto-priority`,
    {},
  )
  return data
}

export async function deleteSelfOperatedGroup(id: number): Promise<{ message: string }> {
  const { data } = await apiClient.delete<{ message: string }>(
    `/subsite-admin/self-operated/groups/${id}`,
  )
  return data
}

// ==================== R4: Self-Operated Account Test, Model Sync & Billing Probe ====================

export function getSelfOperatedAccountTestUrl(accountId: number): string {
  return buildApiUrl(`/subsite-admin/self-operated/accounts/${accountId}/test`)
}

export async function getSelfOperatedAccountModels(accountId: number): Promise<ClaudeModel[]> {
  const { data } = await apiClient.get<ClaudeModel[]>(
    `/subsite-admin/self-operated/accounts/${accountId}/models`,
    SILENT_STEP_UP,
  )
  return data
}

export async function syncSelfOperatedAccountModels(accountId: number): Promise<SyncUpstreamModelsResult> {
  const { data } = await apiClient.post<SyncUpstreamModelsResult>(
    `/subsite-admin/self-operated/accounts/${accountId}/models/sync-upstream`,
  )
  return data
}

export async function syncSelfOperatedAccountModelsPreview(
  params: SyncUpstreamPreviewParams,
): Promise<SyncUpstreamModelsResult> {
  const { data } = await apiClient.post<SyncUpstreamModelsResult>(
    '/subsite-admin/self-operated/accounts/models/sync-upstream-preview',
    params,
  )
  return data
}

export async function detectSelfOperatedAccountUpstreamRequestIdHeader(
  accountId: number,
): Promise<DetectUpstreamRequestIdHeaderResult> {
  const { data } = await apiClient.post<DetectUpstreamRequestIdHeaderResult>(
    `/subsite-admin/self-operated/accounts/${accountId}/upstream-request-id-header/detect`,
  )
  return data
}

export async function detectSelfOperatedAccountUpstreamRequestIdHeaderPreview(
  params: DetectUpstreamRequestIdHeaderPreviewParams,
): Promise<DetectUpstreamRequestIdHeaderResult> {
  const { data } = await apiClient.post<DetectUpstreamRequestIdHeaderResult>(
    '/subsite-admin/self-operated/accounts/upstream-request-id-header/detect-preview',
    params,
  )
  return data
}

export interface SubsiteUpstreamBillingProbeConfigRequest {
  enabled: boolean
  rate_sync_enabled?: boolean
  interval_minutes?: number
  balance_interval_minutes?: number
}

export interface SubsiteUpstreamBillingProbeConfigResponse {
  account_id: number
  enabled: boolean
  rate_sync_enabled?: boolean
  interval_minutes?: number
  balance_interval_minutes?: number
}

export async function setSelfOperatedUpstreamBillingProbeConfig(
  accountId: number,
  payload: SubsiteUpstreamBillingProbeConfigRequest,
): Promise<SubsiteUpstreamBillingProbeConfigResponse> {
  const { data } = await apiClient.put<SubsiteUpstreamBillingProbeConfigResponse>(
    `/subsite-admin/self-operated/accounts/${accountId}/upstream-billing-probe`,
    payload,
  )
  return data
}

export interface ProbeSelfOperatedUpstreamBillingPayload {
  confirm_rate_anomaly?: boolean
  expected_rate_multiplier?: number
}

export async function probeSelfOperatedUpstreamBilling(
  accountId: number,
  payload?: ProbeSelfOperatedUpstreamBillingPayload,
): Promise<UpstreamBillingProbeResult> {
  const { data } = await apiClient.post<UpstreamBillingProbeResult>(
    `/subsite-admin/self-operated/accounts/${accountId}/upstream-billing-probe`,
    payload ?? {},
  )
  return data
}

export async function probeSelfOperatedUpstreamBillingBatch(
  accountIds: number[],
): Promise<UpstreamBillingProbeResult[]> {
  const { data } = await apiClient.post<{ results: UpstreamBillingProbeResult[] }>(
    '/subsite-admin/self-operated/accounts/upstream-billing-probe/batch',
    { account_ids: accountIds },
  )
  return data.results ?? []
}

export async function getSelfOperatedUpstreamBillingRatesWithEtag(
  page = 1,
  pageSize = 20,
  filters?: {
    platform?: string
    type?: string
    status?: string
    search?: string
    group_id?: number | string
    upstream_host?: string
    has_upstream_balance?: boolean
    sort_by?: string
    sort_order?: 'asc' | 'desc'
  },
  options?: {
    signal?: AbortSignal
    etag?: string | null
  },
): Promise<AccountUpstreamBillingRatesWithEtagResult> {
  const headers: Record<string, string> = {}
  if (options?.etag) headers['If-None-Match'] = options.etag

  const response = await apiClient.get<UpstreamBillingRatesResponse>(
    '/subsite-admin/self-operated/accounts/upstream-billing-rates',
    {
      ...SILENT_STEP_UP,
      params: { page, page_size: pageSize, ...filters },
      headers,
      signal: options?.signal,
      validateStatus: (status) => (status >= 200 && status < 300) || status === 304,
    },
  )

  const etagHeader = typeof response.headers?.etag === 'string' ? response.headers.etag : null
  if (response.status === 304) return { notModified: true, etag: etagHeader, data: null }
  return { notModified: false, etag: etagHeader, data: response.data }
}

// ==================== R5: Self-Operated Channel Pricing ====================

export async function listSelfOperatedChannels(
  page = 1,
  pageSize = 20,
  filters?: {
    status?: string
    search?: string
    sort_by?: string
    sort_order?: 'asc' | 'desc'
  },
  options?: { signal?: AbortSignal },
): Promise<{ items: Channel[]; total: number }> {
  const { data } = await apiClient.get<{ items: Channel[]; total: number }>(
    '/subsite-admin/self-operated/channels',
    {
      params: { page, page_size: pageSize, ...filters },
      signal: options?.signal,
    },
  )
  return data
}

export async function getSelfOperatedChannel(id: number): Promise<Channel> {
  const { data } = await apiClient.get<Channel>(`/subsite-admin/self-operated/channels/${id}`)
  return data
}

export async function createSelfOperatedChannel(req: CreateChannelRequest): Promise<Channel> {
  const { data } = await apiClient.post<Channel>('/subsite-admin/self-operated/channels', req)
  return data
}

export async function updateSelfOperatedChannel(
  id: number,
  req: UpdateChannelRequest,
): Promise<Channel> {
  const { data } = await apiClient.put<Channel>(`/subsite-admin/self-operated/channels/${id}`, req)
  return data
}

export async function deleteSelfOperatedChannel(id: number): Promise<void> {
  await apiClient.delete(`/subsite-admin/self-operated/channels/${id}`)
}

export async function duplicateSelfOperatedChannel(
  id: number,
  req?: { name?: string },
): Promise<Channel> {
  const { data } = await apiClient.post<Channel>(
    `/subsite-admin/self-operated/channels/${id}/duplicate`,
    req ?? {},
  )
  return data
}

export interface BatchSelfOperatedChannelsRequest {
  ids: number[]
  action: 'enable' | 'disable' | 'delete'
}

export async function batchSelfOperatedChannels(
  payload: BatchSelfOperatedChannelsRequest,
): Promise<SubsiteBatchResult> {
  const { data } = await apiClient.post<SubsiteBatchResult>(
    '/subsite-admin/self-operated/channels/batch',
    payload,
  )
  return data
}

export async function getSelfOperatedChannelModelPricing(model: string): Promise<ModelDefaultPricing> {
  const { data } = await apiClient.get<ModelDefaultPricing>(
    '/subsite-admin/self-operated/channels/model-pricing',
    { params: { model } },
  )
  return data
}

export async function syncSelfOperatedChannelPricingModels(
  platform: string,
): Promise<SyncPricingModelsResult> {
  const { data } = await apiClient.get<SyncPricingModelsResult>(
    '/subsite-admin/self-operated/channels/pricing/sync-models',
    { params: { platform } },
  )
  return data
}

export async function syncSelfOperatedChannelUpstreamTimePricing(
  payload: SyncUpstreamTimePricingRequest,
): Promise<SyncUpstreamTimePricingResult> {
  const { data } = await apiClient.post<SyncUpstreamTimePricingResult>(
    '/subsite-admin/self-operated/channels/pricing/sync-upstream-time-pricing',
    payload,
  )
  return data
}

export async function getSelfOperatedChannelDomesticPricingBatch(
  payload: DomesticPricingBatchRequest,
): Promise<DomesticPricingBatchResult> {
  const { data } = await apiClient.post<DomesticPricingBatchResult>(
    '/subsite-admin/self-operated/channels/domestic-pricing-batch',
    payload,
  )
  return data
}

// ==================== R3: Zero-Cost Bonus Redeem Codes ====================

export interface SubsiteBonusRedeemCode {
  id: number
  code_prefix: string
  code?: string
  value: number
  status: 'unused' | 'used' | 'revoked' | 'expired' | string
  notes?: string | null
  expires_at?: string | null
  used_by?: number | null
  used_by_email?: string | null
  used_at?: string | null
  created_at: string
}

export interface CreateSubsiteBonusRedeemCodesRequest {
  value: number
  count: number
  notes?: string
  expires_at?: string
}

export interface CreateSubsiteBonusRedeemCodesResponse {
  codes: string[]
  count: number
  value: number
}

export async function listBonusRedeemCodes(
  params?: SubsiteListQuery,
): Promise<PaginatedResponse<SubsiteBonusRedeemCode>> {
  const { data } = await apiClient.get<PaginatedResponse<SubsiteBonusRedeemCode>>(
    '/subsite-admin/bonus-redeem-codes',
    { params },
  )
  return data
}

export async function createBonusRedeemCodes(
  payload: CreateSubsiteBonusRedeemCodesRequest,
): Promise<CreateSubsiteBonusRedeemCodesResponse> {
  const { data } = await apiClient.post<CreateSubsiteBonusRedeemCodesResponse>(
    '/subsite-admin/bonus-redeem-codes',
    payload,
  )
  return data
}

export async function revokeBonusRedeemCode(
  id: number,
  code?: string,
): Promise<{ code: SubsiteBonusRedeemCode }> {
  const { data } = await apiClient.post<{ code: SubsiteBonusRedeemCode }>(
    `/subsite-admin/bonus-redeem-codes/${id}/revoke`,
    code ? { code } : {},
  )
  return data
}

// ==================== Usage Logs & Stats ====================

export interface SubsiteUsageQueryParams extends UsageQueryParams {
  user_id?: number
  account_id?: number
  exact_total?: boolean
  sort_by?: string
  sort_order?: 'asc' | 'desc'
}

export interface SubsiteUsageGroupOption {
  id: number
  name: string
  platform?: string
}

export async function listUsage(
  params: SubsiteUsageQueryParams,
): Promise<PaginatedResponse<AdminUsageLog>> {
  const { data } = await apiClient.get<PaginatedResponse<AdminUsageLog>>('/subsite-admin/usage', {
    params,
  })
  return data
}

export async function getUsageStats(
  params: SubsiteUsageQueryParams,
): Promise<AdminUsageStatsResponse> {
  const { data } = await apiClient.get<AdminUsageStatsResponse>('/subsite-admin/usage/stats', {
    params,
  })
  return data
}

export interface SubsiteUsageChartParams extends Omit<SubsiteUsageQueryParams, 'request_id'> {
  granularity?: 'day' | 'hour'
  timezone?: string
}

export interface SubsiteUsageTrendResponse {
  trend: TrendDataPoint[]
  start_date: string
  end_date: string
  granularity: 'day' | 'hour'
}

export interface SubsiteUsageModelsResponse {
  models: ModelStat[]
  start_date: string
  end_date: string
}

export async function getUsageTrend(
  params: SubsiteUsageChartParams,
): Promise<SubsiteUsageTrendResponse> {
  const { data } = await apiClient.get<SubsiteUsageTrendResponse>(
    '/subsite-admin/usage/dashboard/trend',
    { params },
  )
  return data
}

export async function getUsageModels(
  params: SubsiteUsageChartParams,
): Promise<SubsiteUsageModelsResponse> {
  const { data } = await apiClient.get<SubsiteUsageModelsResponse>(
    '/subsite-admin/usage/dashboard/models',
    { params },
  )
  return data
}

export interface SubsiteUserBreakdownItem {
  user_id: number
  email: string
  requests: number
  input_tokens: number
  output_tokens: number
  cache_tokens: number
  total_tokens: number
  cost: number
  actual_cost: number
}

export interface SubsiteUsageUserBreakdownParams extends SubsiteUsageChartParams {
  sort_by?: string
  limit?: number
}

export interface SubsiteUsageUserBreakdownResponse {
  users: SubsiteUserBreakdownItem[]
  start_date: string
  end_date: string
}

export async function getUsageUserBreakdown(
  params: SubsiteUsageUserBreakdownParams,
): Promise<SubsiteUsageUserBreakdownResponse> {
  const { data } = await apiClient.get<SubsiteUsageUserBreakdownResponse>(
    '/subsite-admin/usage/dashboard/user-breakdown',
    { params },
  )
  return data
}

export async function exportUsageCsv(params: SubsiteUsageQueryParams): Promise<Blob> {
  const { data } = await apiClient.get<Blob>('/subsite-admin/usage/export', {
    params,
    responseType: 'blob',
  })
  return data
}

export interface SubsiteUsageUserOption {
  id: number
  email: string
  username?: string
  deleted?: boolean
  deleted_at?: string
}

export async function searchUsageUsers(keyword: string): Promise<SubsiteUsageUserOption[]> {
  const { data } = await apiClient.get<SubsiteUsageUserOption[]>('/subsite-admin/usage/users', {
    params: keyword ? { q: keyword } : undefined,
  })
  return data
}

export async function searchUsageApiKeys(userId?: number, keyword = ''): Promise<SimpleApiKey[]> {
  const params: Record<string, string | number> = {}
  if (userId) params.user_id = userId
  if (keyword) params.q = keyword
  const { data } = await apiClient.get<SimpleApiKey[]>('/subsite-admin/usage/api-keys', {
    params: Object.keys(params).length ? params : undefined,
  })
  return data
}

export async function listUsageGroups(): Promise<SubsiteUsageGroupOption[]> {
  const { data } = await apiClient.get<SubsiteUsageGroupOption[]>('/subsite-admin/usage/groups')
  return data
}

export interface SubsiteUsageError extends UserErrorRequest {
  user_id?: number
  user_email?: string
  api_key_id?: number
  group_id?: number
  request_id?: string
  duration_ms?: number | null
  is_self_operated: boolean
  account_id?: number
  account_name?: string
  upstream_model?: string
  upstream_request_id?: string
  provider_error_code?: string
  network_error_type?: string
}

export interface SubsiteUsageErrorDetail extends SubsiteUsageError, UserErrorRequestDetail {}

export interface SubsiteUsageErrorsParams {
  page?: number
  page_size?: number
  start_date?: string
  end_date?: string
  timezone?: string
  user_id?: number
  api_key_id?: number
  group_id?: number
  model?: string
  platform?: string
  status_code?: number
  category?: string
  request_id?: string
  sort_by?: string
  sort_order?: 'asc' | 'desc'
}

export async function listUsageErrors(
  params: SubsiteUsageErrorsParams,
): Promise<PaginatedResponse<SubsiteUsageError>> {
  const { data } = await apiClient.get<PaginatedResponse<SubsiteUsageError>>(
    '/subsite-admin/usage/errors',
    { params },
  )
  return data
}

export async function getUsageErrorDetail(id: number): Promise<SubsiteUsageErrorDetail> {
  const { data } = await apiClient.get<SubsiteUsageErrorDetail>(
    `/subsite-admin/usage/errors/${id}`,
  )
  return data
}

// ==================== Unified Duplicate & Batch Operations ====================

export interface SubsiteBatchItemResult {
  id: number
  success: boolean
  error?: string
}

export interface SubsiteBatchResult {
  total: number
  success_count: number
  failed_count: number
  success_ids: number[]
  failed_ids: number[]
  results?: SubsiteBatchItemResult[]
  refunded_amount?: number
  reclaimed_balance?: number
  reclaimed_bonus?: number
  debt_offset?: number
  owner_refunded?: number
  forfeited_amount?: number
}

export type SubsiteSelfOperatedAccountBatchAction =
  | 'enable'
  | 'disable'
  | 'set_schedulable'
  | 'delete'
  | 'clear_error'
  | 'batch_update'

export interface BatchSelfOperatedAccountUpdates {
  rate_multiplier?: number
  concurrency?: number
  priority?: number
  group_ids?: number[]
  schedulable?: boolean
  proxy_id?: number | null
  clear_proxy?: boolean
  probe_enabled?: boolean
  rate_sync_enabled?: boolean
  probe_interval_minutes?: number
  probe_balance_interval_minutes?: number
}

export interface BatchSelfOperatedAccountsRequest {
  ids: number[]
  action: SubsiteSelfOperatedAccountBatchAction
  schedulable?: boolean
  updates?: BatchSelfOperatedAccountUpdates
}

export type SubsiteSelfOperatedGroupBatchAction =
  | 'enable'
  | 'disable'
  | 'funding_mode'
  | 'delete'

export interface BatchSelfOperatedGroupsRequest {
  ids: number[]
  action: SubsiteSelfOperatedGroupBatchAction
  self_operated_funding_mode?: SubsiteSelfOperatedFundingMode
}

export interface BatchSubsiteUsersRequest {
  ids: number[]
  action: 'enable' | 'disable' | 'disable_balance' | 'enable_balance' | 'set_allowed_groups'
  allowed_groups?: number[]
  reason?: string
  reclaim_mode?: SubsiteDisableReclaimMode
  idempotency_key?: string
}

export type SubsiteTicketStatus = 'open' | 'resolved' | 'closed' | string

export interface BatchSubsiteTicketsRequest {
  ids: number[]
  action: 'set_status' | 'resolve' | 'close'
  status?: SubsiteTicketStatus
}

export interface BatchSubsiteAffiliateUserRatesRequest {
  user_ids: number[]
  action: 'set' | 'clear'
  rate_percent?: number
}

export interface BatchSubsiteAnnouncementsRequest {
  ids: number[]
  action: 'enable' | 'disable' | 'status' | 'delete'
  status?: 'draft' | 'active' | 'archived'
}

const selfOperatedAccountDuplicateKeys = new Map<number, string>()
const selfOperatedGroupDuplicateKeys = new Map<number, string>()

function getStoredDuplicateKey(storageKey: string): string | null {
  try {
    return globalThis.sessionStorage?.getItem(storageKey) ?? null
  } catch {
    return null
  }
}

function storeDuplicateKey(storageKey: string, value: string | null): void {
  try {
    if (value) globalThis.sessionStorage?.setItem(storageKey, value)
    else globalThis.sessionStorage?.removeItem(storageKey)
  } catch {
    // In-memory retry protection still works when browser storage is unavailable.
  }
}

function resolveIdempotencyKey(
  cache: Map<number, string>,
  prefix: string,
  id: number,
): { storageKey: string; key: string } {
  const storageKey = `sub2api:subsite-admin:${prefix}-duplicate:${id}`
  let key = cache.get(id) ?? getStoredDuplicateKey(storageKey)
  if (!key) {
    const requestID =
      globalThis.crypto?.randomUUID?.() ?? `${Date.now()}-${Math.random().toString(36).slice(2)}`
    key = `${prefix}-duplicate-${id}-${requestID}`
  }
  cache.set(id, key)
  storeDuplicateKey(storageKey, key)
  return { storageKey, key }
}

export async function duplicateSelfOperatedAccount(
  id: number,
): Promise<SubsiteSelfOperatedAccount> {
  const { storageKey, key } = resolveIdempotencyKey(
    selfOperatedAccountDuplicateKeys,
    'self-operated-account',
    id,
  )
  const { data } = await apiClient.post<SubsiteSelfOperatedAccount>(
    `/subsite-admin/self-operated/accounts/${id}/duplicate`,
    undefined,
    { headers: { 'Idempotency-Key': key } },
  )
  selfOperatedAccountDuplicateKeys.delete(id)
  storeDuplicateKey(storageKey, null)
  return data
}

export async function batchSelfOperatedAccounts(
  payload: BatchSelfOperatedAccountsRequest,
): Promise<SubsiteBatchResult> {
  const { data } = await apiClient.post<SubsiteBatchResult>(
    '/subsite-admin/self-operated/accounts/batch',
    payload,
  )
  return data
}

export async function duplicateSelfOperatedGroup(id: number): Promise<SubsiteSelfOperatedGroup> {
  const { storageKey, key } = resolveIdempotencyKey(
    selfOperatedGroupDuplicateKeys,
    'self-operated-group',
    id,
  )
  const { data } = await apiClient.post<SubsiteSelfOperatedGroup>(
    `/subsite-admin/self-operated/groups/${id}/duplicate`,
    undefined,
    { headers: { 'Idempotency-Key': key } },
  )
  selfOperatedGroupDuplicateKeys.delete(id)
  storeDuplicateKey(storageKey, null)
  return data
}

export async function batchSelfOperatedGroups(
  payload: BatchSelfOperatedGroupsRequest,
): Promise<SubsiteBatchResult> {
  const { data } = await apiClient.post<SubsiteBatchResult>(
    '/subsite-admin/self-operated/groups/batch',
    payload,
  )
  return data
}

export async function batchUpdateUsers(
  payload: BatchSubsiteUsersRequest,
): Promise<SubsiteBatchResult> {
  const { data } = await apiClient.post<SubsiteBatchResult>('/subsite-admin/users/batch', payload)
  return data
}

export async function batchRevokeRedeemCodes(ids: number[]): Promise<SubsiteBatchResult> {
  const { data } = await apiClient.post<SubsiteBatchResult>(
    '/subsite-admin/redeem-codes/batch-revoke',
    { ids },
  )
  return data
}

export async function batchRevokeBonusRedeemCodes(ids: number[]): Promise<SubsiteBatchResult> {
  const { data } = await apiClient.post<SubsiteBatchResult>(
    '/subsite-admin/bonus-redeem-codes/batch-revoke',
    { ids },
  )
  return data
}

export async function batchUpdateTickets(
  payload: BatchSubsiteTicketsRequest,
): Promise<SubsiteBatchResult> {
  const { data } = await apiClient.post<SubsiteBatchResult>(
    '/subsite-admin/tickets/batch',
    payload,
  )
  return data
}

export async function batchUpdateAffiliateUserRates(
  payload: BatchSubsiteAffiliateUserRatesRequest,
): Promise<SubsiteBatchResult> {
  const { data } = await apiClient.post<SubsiteBatchResult>(
    '/subsite-admin/affiliate-user-rates/batch',
    payload,
  )
  return data
}

export async function batchUpdateAnnouncements(
  payload: BatchSubsiteAnnouncementsRequest,
): Promise<SubsiteBatchResult> {
  const { data } = await apiClient.post<SubsiteBatchResult>(
    '/subsite-admin/announcements/batch',
    payload,
  )
  return data
}

export type SubsiteUsdtNetwork = UsdtNetwork
export type SubsitePayoutMethod = PayoutMethod
export type SubsiteWithdrawalStatus = WithdrawalStatus
export type SubsitePayoutVerifyMethod = PayoutVerifyMethod
export type SubsitePayoutVerificationInfo = PayoutVerificationInfo
export type SubsitePayoutAccount = PayoutAccount
export type SendSubsitePayoutVerifyCodeResponse = SendPayoutVerifyCodeResponse
export type UpdateSubsitePayoutAccountRequest = UpdatePayoutAccountRequest
export type UploadSubsitePayoutAlipayQRRequest = UploadPayoutAlipayQRRequest

export interface SubsiteWithdrawalItem extends WithdrawalItem {
  subsite_id: number
  subsite_name?: string
}

export type SubsiteWithdrawalSummary = WithdrawalSummary
export type SubsiteWithdrawalListParams = WithdrawalListParams

export interface SubsiteWithdrawalListResponse extends Omit<WithdrawalListResponse, 'items'> {
  items: SubsiteWithdrawalItem[]
}

export type CreateSubsiteWithdrawalRequest = CreateWithdrawalRequest

export interface SubsiteWithdrawalMutationResponse {
  withdrawal: SubsiteWithdrawalItem
  wallet: SubsiteWallet
}

export async function getSubsitePayoutAccount(): Promise<SubsitePayoutAccount> {
  const { data } = await apiClient.get<SubsitePayoutAccount>('/subsite-admin/payout-account')
  return data
}

export async function sendSubsitePayoutVerifyCode(): Promise<SendSubsitePayoutVerifyCodeResponse> {
  const { data } = await apiClient.post<SendSubsitePayoutVerifyCodeResponse>(
    '/subsite-admin/payout-account/send-verify-code',
  )
  return data
}

export async function updateSubsitePayoutAccount(
  payload: UpdateSubsitePayoutAccountRequest,
): Promise<SubsitePayoutAccount> {
  const { data } = await apiClient.put<SubsitePayoutAccount>(
    '/subsite-admin/payout-account',
    payload,
  )
  return data
}

export async function uploadSubsitePayoutAlipayQR(
  payload: UploadSubsitePayoutAlipayQRRequest,
  signal?: AbortSignal,
): Promise<SubsitePayoutAccount> {
  const form = new FormData()
  form.append('file', payload.file)
  if (payload.alipay_account_name !== undefined) {
    form.append('alipay_account_name', payload.alipay_account_name)
  }
  form.append('verify_method', payload.verify_method)
  if (payload.verify_code !== undefined && payload.verify_code.trim() !== '') {
    form.append('verify_code', payload.verify_code.trim())
  }
  const { data } = await apiClient.post<SubsitePayoutAccount>(
    '/subsite-admin/payout-account/alipay-qr',
    form,
    {
      headers: { 'Content-Type': 'multipart/form-data' },
      signal,
    },
  )
  return data
}

export async function fetchSubsitePayoutAlipayQRBlob(
  signal?: AbortSignal,
  expectedSha256?: string,
): Promise<Blob> {
  const { data } = await apiClient.get<Blob>('/subsite-admin/payout-account/alipay-qr', {
    responseType: 'blob',
    ...(expectedSha256 ? { params: { sha256: expectedSha256 } } : {}),
    signal,
  })
  return data
}

export async function listSubsiteWithdrawals(
  params?: SubsiteWithdrawalListParams,
): Promise<SubsiteWithdrawalListResponse> {
  const { data } = await apiClient.get<SubsiteWithdrawalListResponse>('/subsite-admin/withdrawals', {
    params,
  })
  return data
}

export async function createSubsiteWithdrawal(
  payload: CreateSubsiteWithdrawalRequest,
): Promise<SubsiteWithdrawalMutationResponse> {
  const key = payload.idempotency_key?.trim() || newClientID()
  const body: CreateSubsiteWithdrawalRequest = {
    amount: payload.amount,
    payout_method: payload.payout_method,
    ...(payload.owner_note?.trim() ? { owner_note: payload.owner_note.trim() } : {}),
    ...(payload.expected_payout_version?.trim()
      ? { expected_payout_version: payload.expected_payout_version.trim() }
      : {}),
    idempotency_key: key,
  }
  const { data } = await apiClient.post<SubsiteWithdrawalMutationResponse>(
    '/subsite-admin/withdrawals',
    body,
    { headers: { 'Idempotency-Key': key } },
  )
  return data
}

export async function cancelSubsiteWithdrawal(id: number): Promise<SubsiteWithdrawalMutationResponse> {
  const { data } = await apiClient.post<SubsiteWithdrawalMutationResponse>(
    `/subsite-admin/withdrawals/${id}/cancel`,
  )
  return data
}

export async function fetchSubsiteWithdrawalAlipayQRBlob(
  id: number,
  signal?: AbortSignal,
): Promise<Blob> {
  const { data } = await apiClient.get<Blob>(`/subsite-admin/withdrawals/${id}/alipay-qr`, {
    responseType: 'blob',
    signal,
  })
  return data
}

// ==================== Self-Operated Static Proxy Pool ====================

export type SubsiteSelfOperatedProxyProtocol = 'http' | 'https' | 'socks5' | 'socks5h'
export type SubsiteSelfOperatedProxyFallbackMode = 'none' | 'proxy' | 'direct'

export interface SubsiteSelfOperatedProxy {
  id: number
  name: string
  protocol: SubsiteSelfOperatedProxyProtocol | string
  host: string
  port: number
  username: string
  has_password: boolean
  status: 'active' | 'inactive' | 'expired' | string
  expires_at?: string | null
  fallback_mode: SubsiteSelfOperatedProxyFallbackMode | string
  backup_proxy_id?: number | null
  expiry_warn_days: number
  account_count: number
  created_at: string
  updated_at: string
}

export interface SubsiteSelfOperatedProxyQuery extends SubsiteListQuery {
  protocol?: string
  status?: string
  sort_by?: string
  sort_order?: 'asc' | 'desc'
}

export interface CreateSubsiteSelfOperatedProxyRequest {
  name: string
  protocol: SubsiteSelfOperatedProxyProtocol
  host: string
  port: number
  username?: string
  password?: string
  expires_at?: number | null
  fallback_mode?: SubsiteSelfOperatedProxyFallbackMode
  backup_proxy_id?: number | null
  expiry_warn_days?: number
}

export interface UpdateSubsiteSelfOperatedProxyRequest {
  name?: string
  protocol?: SubsiteSelfOperatedProxyProtocol
  host?: string
  port?: number
  username?: string
  password?: string
  clear_password?: boolean
  status?: 'active' | 'inactive'
  expires_at?: number | null
  fallback_mode?: SubsiteSelfOperatedProxyFallbackMode
  backup_proxy_id?: number | null
  expiry_warn_days?: number
}

export interface SubsiteSelfOperatedProxyPreviewRequest {
  protocol: SubsiteSelfOperatedProxyProtocol
  host: string
  port: number
  username?: string
  password?: string
}

export interface SubsiteSelfOperatedProxyTestResult {
  success: boolean
  message: string
  latency_ms?: number
  ip_address?: string
  city?: string
  region?: string
  country?: string
  country_code?: string
}

export async function listSelfOperatedProxies(
  params?: SubsiteSelfOperatedProxyQuery,
): Promise<PaginatedResponse<SubsiteSelfOperatedProxy>> {
  const { data } = await apiClient.get<PaginatedResponse<SubsiteSelfOperatedProxy>>(
    '/subsite-admin/self-operated/proxies',
    { params },
  )
  return data
}

export async function listAllSelfOperatedProxies(): Promise<SubsiteSelfOperatedProxy[]> {
  const { data } = await apiClient.get<SubsiteSelfOperatedProxy[]>(
    '/subsite-admin/self-operated/proxies/all',
  )
  return data
}

export async function createSelfOperatedProxy(
  payload: CreateSubsiteSelfOperatedProxyRequest,
): Promise<SubsiteSelfOperatedProxy> {
  const { data } = await apiClient.post<SubsiteSelfOperatedProxy>(
    '/subsite-admin/self-operated/proxies',
    payload,
  )
  return data
}

export async function updateSelfOperatedProxy(
  id: number,
  payload: UpdateSubsiteSelfOperatedProxyRequest,
): Promise<SubsiteSelfOperatedProxy> {
  const { data } = await apiClient.put<SubsiteSelfOperatedProxy>(
    `/subsite-admin/self-operated/proxies/${id}`,
    payload,
  )
  return data
}

export async function deleteSelfOperatedProxy(id: number): Promise<{ deleted: boolean }> {
  const { data } = await apiClient.delete<{ deleted: boolean }>(
    `/subsite-admin/self-operated/proxies/${id}`,
  )
  return data
}

export async function testSelfOperatedProxy(
  id: number,
): Promise<SubsiteSelfOperatedProxyTestResult> {
  const { data } = await apiClient.post<SubsiteSelfOperatedProxyTestResult>(
    `/subsite-admin/self-operated/proxies/${id}/test`,
  )
  return data
}

export async function testSelfOperatedProxyPreview(
  payload: SubsiteSelfOperatedProxyPreviewRequest,
): Promise<SubsiteSelfOperatedProxyTestResult> {
  const { data } = await apiClient.post<SubsiteSelfOperatedProxyTestResult>(
    '/subsite-admin/self-operated/proxies/test-preview',
    payload,
  )
  return data
}

// --- Self-Operated Scheduled Quality/Degradation Probes (#1071) ---

export interface SubsiteScheduledTestStopRule {
  type: 'fingerprint_mismatch' | 'total_score_below' | 'section_status' | 'probe_failed'
  threshold?: number | null
  section?: string
  status?: string
  min_failed?: number | null
}

export interface SubsiteScheduledTestStopCondition {
  match: 'any' | 'all'
  expected_model: string
  rules: SubsiteScheduledTestStopRule[]
}

export interface SubsiteScheduledTestQualityConfig {
  protocol: 'auto' | 'chat' | 'anthropic' | 'openai'
  timeout: number
  sections: string[]
  stop_condition?: SubsiteScheduledTestStopCondition
}

export interface SubsiteScheduledTestActiveAudit {
  id: string
  status: string
  started_at: string
  expires_at: number
}

export interface SubsiteScheduledTestPlan {
  id: number
  account_id: number
  group_id?: number | null
  model_id: string
  cron_expression: string
  enabled: boolean
  max_results: number
  auto_recover: boolean
  quality_check_enabled: boolean
  quality_provider: 'quality_audit' | string
  quality_config: SubsiteScheduledTestQualityConfig
  active_audit?: SubsiteScheduledTestActiveAudit
  last_run_at: string | null
  next_run_at: string | null
  created_at: string
  updated_at: string
}

export interface SubsiteScheduledTestQuota {
  total_plans: number
  max_plans: number
  enabled_quality_plans: number
  max_enabled_quality_plans: number
  account_quality_plans: number
  max_account_quality_plans: number
}

export interface SubsiteScheduledTestPlanListResponse {
  plans: SubsiteScheduledTestPlan[]
  quota: SubsiteScheduledTestQuota
}

export interface SubsiteScheduledTestResult {
  id: number
  plan_id: number
  status: string
  response_text: string
  error_message: string
  latency_ms: number
  started_at: string
  finished_at: string
  created_at: string
}

export interface CreateSubsiteScheduledTestPlanRequest {
  account_id: number
  group_id?: number | null
  model_id: string
  cron_expression: string
  enabled?: boolean
  max_results?: number
  auto_recover?: boolean
  quality_check_enabled?: boolean
  quality_provider?: 'quality_audit'
  quality_config?: SubsiteScheduledTestQualityConfig
}

export interface UpdateSubsiteScheduledTestPlanRequest {
  group_id?: number | null
  model_id?: string
  cron_expression?: string
  enabled?: boolean
  max_results?: number
  auto_recover?: boolean
  quality_check_enabled?: boolean
  quality_provider?: 'quality_audit'
  quality_config?: SubsiteScheduledTestQualityConfig
}

export interface SubsiteGroupQualityStatus {
  group_id: number
  enabled: boolean
  status: 'unknown' | 'healthy' | 'suspect' | string
  checked_accounts: number
  degraded_accounts: number
  last_run_at: string | null
}

export interface SubsiteGroupQualityCheckSettings {
  group_id: number
  enabled: boolean
  interval_minutes: number
  last_run_at: string | null
  created_at: string
  updated_at: string
}

export async function listSelfOperatedScheduledTestPlans(
  accountId: number,
): Promise<SubsiteScheduledTestPlanListResponse> {
  const { data } = await apiClient.get<SubsiteScheduledTestPlanListResponse>(
    `/subsite-admin/self-operated/accounts/${accountId}/scheduled-test-plans`,
  )
  return data
}

export async function createSelfOperatedScheduledTestPlan(
  payload: CreateSubsiteScheduledTestPlanRequest,
): Promise<SubsiteScheduledTestPlan> {
  const { data } = await apiClient.post<SubsiteScheduledTestPlan>(
    '/subsite-admin/self-operated/scheduled-test-plans',
    payload,
  )
  return data
}

export async function updateSelfOperatedScheduledTestPlan(
  id: number,
  payload: UpdateSubsiteScheduledTestPlanRequest,
): Promise<SubsiteScheduledTestPlan> {
  const { data } = await apiClient.put<SubsiteScheduledTestPlan>(
    `/subsite-admin/self-operated/scheduled-test-plans/${id}`,
    payload,
  )
  return data
}

export async function deleteSelfOperatedScheduledTestPlan(id: number): Promise<void> {
  await apiClient.delete(`/subsite-admin/self-operated/scheduled-test-plans/${id}`)
}

export async function listSelfOperatedScheduledTestResults(
  planId: number,
  params?: { limit?: number; after_id?: number },
): Promise<SubsiteScheduledTestResult[]> {
  const { data } = await apiClient.get<SubsiteScheduledTestResult[]>(
    `/subsite-admin/self-operated/scheduled-test-plans/${planId}/results`,
    {
      params: {
        ...(params?.limit ? { limit: params.limit } : {}),
        ...(params?.after_id && params.after_id > 0 ? { after_id: params.after_id } : {}),
      },
    },
  )
  return data ?? []
}

export async function getSelfOperatedGroupQualityCheck(
  groupId: number,
): Promise<SubsiteGroupQualityStatus> {
  const { data } = await apiClient.get<SubsiteGroupQualityStatus>(
    `/subsite-admin/self-operated/groups/${groupId}/quality-check`,
  )
  return data
}

export async function setSelfOperatedGroupQualityCheck(
  groupId: number,
  enabled: boolean,
): Promise<SubsiteGroupQualityCheckSettings> {
  const { data } = await apiClient.put<SubsiteGroupQualityCheckSettings>(
    `/subsite-admin/self-operated/groups/${groupId}/quality-check`,
    { enabled },
  )
  return data
}

export const subsiteAdminAPI = {
  getOverview,
  getBrand,
  updateBrand,
  getDisplayPreferences,
  updateDisplayPreferences,
  listDomains,
  addDomain,
  claimWildcardDomain,
  setPrimaryDomain,
  verifyDomainDNS,
  checkDomainCNAME,
  checkDomainHTTPS,
  deleteDomain,
  listGroups,
  getGroupAutoSyncRule,
  updateGroupAutoSyncRule,
  listAssignableGroups,
  listGroupModels,
  updateGroup,
  batchUpdateGroups,
  updateGroupSortOrders,
  listGroupToggleHistory,
  listAnnouncements,
  createAnnouncement,
  updateAnnouncement,
  deleteAnnouncement,
  batchUpdateAnnouncements,
  listUsers,
  createUser,
  getUser,
  updateUserStatus,
  updateUserBalanceDisabled,
  disableUserAndReclaim,
  updateUserAllowedGroups,
  updateUserNote,
  batchUpdateUsers,
  setUserGroupRate,
  deleteUserGroupRate,
  resetUserPassword,
  listUserApiKeys,
  disableUserApiKey,
  restoreUserApiKey,
  softDeleteUser,
  getUserClawbackPreview,
  clawbackUserBonus,
  clawbackUserBalance,
  listOrders,
  getOrder,
  requestOrderRefund,
  listCommissionLedger,
  transferCommissionToBalance,
  listRedeemCodes,
  lookupRedeemCode,
  createRedeemCodes,
  revokeRedeemCode,
  batchRevokeRedeemCodes,
  listBonusRedeemCodes,
  createBonusRedeemCodes,
  revokeBonusRedeemCode,
  batchRevokeBonusRedeemCodes,
  createBalanceTransfer,
  getAffiliateConfig,
  updateAffiliateConfig,
  listAffiliateUserRates,
  listAffiliateRecords,
  setUserAffiliateRate,
  deleteUserAffiliateRate,
  batchUpdateAffiliateUserRates,
  listSelfOperatedAccounts,
  getSelfOperatedAccount,
  createSelfOperatedAccount,
  updateSelfOperatedAccount,
  toggleSelfOperatedAccountStatus,
  duplicateSelfOperatedAccount,
  batchSelfOperatedAccounts,
  deleteSelfOperatedAccount,
  listSelfOperatedGroups,
  getSelfOperatedGroup,
  createSelfOperatedGroup,
  updateSelfOperatedGroup,
  toggleSelfOperatedGroupStatus,
  duplicateSelfOperatedGroup,
  batchSelfOperatedGroups,
  switchSelfOperatedGroupFundingMode,
  bindSelfOperatedGroupAccounts,
  previewSelfOperatedGroupAutoPriority,
  autoConfigureSelfOperatedGroupPriority,
  deleteSelfOperatedGroup,
  getSelfOperatedAccountTestUrl,
  getSelfOperatedAccountModels,
  syncSelfOperatedAccountModels,
  syncSelfOperatedAccountModelsPreview,
  detectSelfOperatedAccountUpstreamRequestIdHeader,
  detectSelfOperatedAccountUpstreamRequestIdHeaderPreview,
  setSelfOperatedUpstreamBillingProbeConfig,
  probeSelfOperatedUpstreamBilling,
  probeSelfOperatedUpstreamBillingBatch,
  getSelfOperatedUpstreamBillingRatesWithEtag,
  listSelfOperatedChannels,
  getSelfOperatedChannel,
  createSelfOperatedChannel,
  updateSelfOperatedChannel,
  duplicateSelfOperatedChannel,
  batchSelfOperatedChannels,
  deleteSelfOperatedChannel,
  getSelfOperatedChannelModelPricing,
  syncSelfOperatedChannelPricingModels,
  syncSelfOperatedChannelUpstreamTimePricing,
  getSelfOperatedChannelDomesticPricingBatch,
  getTicketSettings,
  updateTicketSettings,
  listTickets,
  createTicket,
  getTicket,
  replyTicket,
  uploadTicketAttachment,
  deletePendingTicketAttachment,
  fetchTicketAttachmentBlob,
  updateTicketStatus,
  batchUpdateTickets,
  listUsage,
  getUsageStats,
  getUsageTrend,
  getUsageModels,
  getUsageUserBreakdown,
  exportUsageCsv,
  searchUsageUsers,
  searchUsageApiKeys,
  listUsageGroups,
  listUsageErrors,
  getUsageErrorDetail,
  listAuditLogs,
  getSecurityConfig,
  updateSecurityCaptcha,
  updateSecurityOAuth,
  updateSecuritySMTP,
  testSecuritySMTP,
  listSelfOperatedScheduledTestPlans,
  createSelfOperatedScheduledTestPlan,
  updateSelfOperatedScheduledTestPlan,
  deleteSelfOperatedScheduledTestPlan,
  listSelfOperatedScheduledTestResults,
  getSelfOperatedGroupQualityCheck,
  setSelfOperatedGroupQualityCheck,
  getSubsitePayoutAccount,
  sendSubsitePayoutVerifyCode,
  updateSubsitePayoutAccount,
  uploadSubsitePayoutAlipayQR,
  fetchSubsitePayoutAlipayQRBlob,
  listSubsiteWithdrawals,
  createSubsiteWithdrawal,
  cancelSubsiteWithdrawal,
  fetchSubsiteWithdrawalAlipayQRBlob,
  listSelfOperatedProxies,
  listAllSelfOperatedProxies,
  createSelfOperatedProxy,
  updateSelfOperatedProxy,
  deleteSelfOperatedProxy,
  testSelfOperatedProxy,
  testSelfOperatedProxyPreview,
}

export default subsiteAdminAPI
