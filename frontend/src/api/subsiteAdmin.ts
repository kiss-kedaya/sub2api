/**
 * Subsite Owner Console API endpoints (`/api/v1/subsite-admin/*`)
 * All calls route through the shared `apiClient` so 2FA Step-Up 403 challenges
 * are transparently handled by the global `<StepUpGate />`.
 */

import { apiClient } from './client'
import type { TicketAttachment } from './tickets'
import type { PaginatedResponse } from '@/types'

export type SubsiteStatus = 'pending' | 'active' | 'suspended' | 'closed'
export type SubsiteRebateMode = 'spread_only' | 'hybrid'
export type SubsiteDomainStatus = 'pending' | 'dns_verified' | 'active' | 'disabled'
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
  rebate_mode: SubsiteRebateMode
  max_markup_ratio: number
  commission_freeze_days: number
  created_at: string
  updated_at: string
}

export interface SubsiteWallet {
  frozen_commission: number
  available_commission: number
  total_earned: number
  debt_balance: number
  owner_balance: number
}

export interface SubsiteOverviewStats {
  total_users: number
  active_users: number
  today_requests: number
  today_tokens: number
  today_billed: number
  today_spread: number
  today_recharge: number
  d7_requests: number
  d7_billed: number
  d7_spread: number
  d7_recharge: number
  d30_requests: number
  d30_billed: number
  d30_spread: number
  d30_recharge: number
}

export interface SubsiteDailyTrendPoint {
  date: string
  requests: number
  tokens: number
  billed_amount: number
  spread_amount: number
  recharge_amount: number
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
}

export interface SubsiteBrandConfig {
  site_name: string
  site_subtitle?: string
  logo_url: string
  contact_url: string
  footer_text: string
  model_plaza_description?: string
  show_main_announcements?: boolean
}

export interface SubsiteDomain {
  id: number
  subsite_id: number
  domain: string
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
  platform: string
  floor_rate_multiplier: number
  max_rate_multiplier: number
  rate_multiplier: number
  enabled: boolean
  configured?: boolean
  display_name: string
  description: string
  sort_order: number
  updated_at?: string
}

export interface UpdateSubsiteGroupRequest {
  enabled: boolean
  display_name: string
  description: string
  rate_multiplier: number
  sort_order?: number
}

export type UpdateSubsiteGroupPayload = UpdateSubsiteGroupRequest | { display_name: string }

export interface BatchSubsiteGroupItem extends UpdateSubsiteGroupRequest {
  group_id: number
}

export interface BatchUpdateSubsiteGroupsResponse {
  items: SubsiteGroupConfig[]
  updated_count: number
  max_markup_ratio?: number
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

export interface SubsiteDownstreamUser {
  id: number
  email: string
  username: string
  status: 'active' | 'disabled'
  balance: number
  total_spent: number
  total_recharged: number
  total_requests?: number
  allowed_groups: number[] | null
  group_rates?: Record<number, number>
  api_keys_count?: number
  last_active_at?: string | null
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
  group_id?: number | null
  group_name?: string | null
  quota?: number
  quota_used?: number
  last_used_at?: string | null
  created_at: string
}

export interface ResetSubsiteUserPasswordRequest {
  mode: 'reset_link' | 'temp_password'
  reason: string
}

export interface ResetSubsiteUserPasswordResponse {
  message: string
  reset_url?: string
  temp_password?: string
  email_sent?: boolean
  sessions_revoked?: boolean
}

export interface SubsiteOrderItem {
  id: number
  out_trade_no: string
  user_id: number
  user_email: string
  amount: number
  pay_amount: number
  currency: string
  payment_type: string
  status: string
  created_at: string
  paid_at?: string | null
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
  user_id: number
  amount: number
  funding_source: 'balance' | 'commission'
  notes?: string
}

export interface CreateSubsiteBalanceTransferResponse {
  transfer_id: number
  user_id: number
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
  action?: string
}

export async function getOverview(options?: { silentStepUp?: boolean }): Promise<SubsiteOverview> {
  const { data } = await apiClient.get<SubsiteOverview>('/subsite-admin/overview', {
    silentStepUp: options?.silentStepUp,
  })
  return data
}

export async function getBrand(): Promise<SubsiteBrandConfig> {
  const { data } = await apiClient.get<SubsiteBrandConfig>('/subsite-admin/brand')
  return data
}

export async function updateBrand(payload: SubsiteBrandConfig): Promise<SubsiteBrandConfig> {
  const { data } = await apiClient.put<SubsiteBrandConfig>('/subsite-admin/brand', payload)
  return data
}

export async function listDomains(): Promise<{ items: SubsiteDomain[]; cname_target?: string }> {
  const { data } = await apiClient.get<{ items?: SubsiteDomain[]; cname_target?: string } | SubsiteDomain[]>(
    '/subsite-admin/domains',
  )
  if (Array.isArray(data)) {
    return { items: data }
  }
  return { items: Array.isArray(data?.items) ? data.items : [], cname_target: data?.cname_target }
}

export async function addDomain(payload: { domain: string; is_primary?: boolean }): Promise<SubsiteDomain> {
  const { data } = await apiClient.post<SubsiteDomain>('/subsite-admin/domains', payload)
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

export async function listGroups(): Promise<{ items: SubsiteGroupConfig[]; max_markup_ratio?: number }> {
  const { data } = await apiClient.get<{ items?: SubsiteGroupConfig[]; max_markup_ratio?: number } | SubsiteGroupConfig[]>(
    '/subsite-admin/groups',
  )
  if (Array.isArray(data)) {
    return { items: data }
  }
  return {
    items: Array.isArray(data?.items) ? data.items : [],
    max_markup_ratio: data?.max_markup_ratio,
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

export async function listUsers(
  params?: SubsiteListQuery,
): Promise<PaginatedResponse<SubsiteDownstreamUser>> {
  const { data } = await apiClient.get<PaginatedResponse<SubsiteDownstreamUser>>('/subsite-admin/users', {
    params,
  })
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

export async function updateUserAllowedGroups(
  id: number,
  allowedGroups: number[] | null,
): Promise<SubsiteDownstreamUser> {
  const { data } = await apiClient.put<SubsiteDownstreamUser>(`/subsite-admin/users/${id}/allowed-groups`, {
    allowed_groups: allowedGroups,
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

export async function listOrders(params?: SubsiteListQuery): Promise<PaginatedResponse<SubsiteOrderItem>> {
  const { data } = await apiClient.get<PaginatedResponse<SubsiteOrderItem>>('/subsite-admin/orders', {
    params,
  })
  return data
}

export async function listCommissionLedger(
  params?: SubsiteListQuery,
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
  extra?: Record<string, unknown>
  concurrency: number
  load_factor?: number | null
  priority: number
  rate_multiplier?: number | null
  status: 'active' | 'disabled' | 'error' | string
  error_message?: string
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
}

export interface CreateSubsiteSelfOperatedAccountRequest {
  name: string
  notes?: string | null
  platform: string
  type: string
  credentials: Record<string, unknown>
  extra?: Record<string, unknown>
  concurrency?: number
  priority?: number
  rate_multiplier?: number | null
  load_factor?: number | null
  group_ids?: number[]
  expires_at?: number | null
  auto_pause_on_expired?: boolean
}

export interface UpdateSubsiteSelfOperatedAccountRequest {
  name?: string
  notes?: string | null
  type?: string
  credentials?: Record<string, unknown>
  extra?: Record<string, unknown>
  concurrency?: number
  priority?: number
  rate_multiplier?: number | null
  load_factor?: number | null
  status?: 'active' | 'disabled'
  schedulable?: boolean
  group_ids?: number[]
  expires_at?: number | null
  auto_pause_on_expired?: boolean
}

export interface SubsiteSelfOperatedGroup {
  id: number
  name: string
  description?: string | null
  platform: string
  rate_multiplier: number
  is_exclusive: boolean
  status: 'active' | 'disabled' | string
  subscription_type?: string
  daily_limit_usd?: number | null
  weekly_limit_usd?: number | null
  monthly_limit_usd?: number | null
  supported_model_scopes?: string[] | null
  subsite_id?: number | null
  is_self_operated?: boolean
  self_operated_funding_mode: SubsiteSelfOperatedFundingMode
  account_count: number
  active_account_count: number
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
  supported_model_scopes?: string[] | null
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
  supported_model_scopes?: string[] | null
}

export async function listSelfOperatedAccounts(
  params?: SubsiteSelfOperatedAccountQuery,
): Promise<PaginatedResponse<SubsiteSelfOperatedAccount>> {
  const { data } = await apiClient.get<PaginatedResponse<SubsiteSelfOperatedAccount>>(
    '/subsite-admin/self-operated/accounts',
    { params },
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

export async function deleteSelfOperatedGroup(id: number): Promise<{ message: string }> {
  const { data } = await apiClient.delete<{ message: string }>(
    `/subsite-admin/self-operated/groups/${id}`,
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

export const subsiteAdminAPI = {
  getOverview,
  getBrand,
  updateBrand,
  listDomains,
  addDomain,
  verifyDomainDNS,
  checkDomainCNAME,
  checkDomainHTTPS,
  deleteDomain,
  listGroups,
  updateGroup,
  batchUpdateGroups,
  listAnnouncements,
  createAnnouncement,
  updateAnnouncement,
  deleteAnnouncement,
  listUsers,
  getUser,
  updateUserStatus,
  updateUserAllowedGroups,
  setUserGroupRate,
  deleteUserGroupRate,
  resetUserPassword,
  listUserApiKeys,
  disableUserApiKey,
  listOrders,
  listCommissionLedger,
  transferCommissionToBalance,
  listRedeemCodes,
  createRedeemCodes,
  revokeRedeemCode,
  listBonusRedeemCodes,
  createBonusRedeemCodes,
  revokeBonusRedeemCode,
  createBalanceTransfer,
  getAffiliateConfig,
  updateAffiliateConfig,
  listAffiliateUserRates,
  setUserAffiliateRate,
  deleteUserAffiliateRate,
  listSelfOperatedAccounts,
  getSelfOperatedAccount,
  createSelfOperatedAccount,
  updateSelfOperatedAccount,
  toggleSelfOperatedAccountStatus,
  deleteSelfOperatedAccount,
  listSelfOperatedGroups,
  getSelfOperatedGroup,
  createSelfOperatedGroup,
  updateSelfOperatedGroup,
  toggleSelfOperatedGroupStatus,
  switchSelfOperatedGroupFundingMode,
  bindSelfOperatedGroupAccounts,
  deleteSelfOperatedGroup,
  listTickets,
  createTicket,
  getTicket,
  replyTicket,
  uploadTicketAttachment,
  deletePendingTicketAttachment,
  fetchTicketAttachmentBlob,
  updateTicketStatus,
  listAuditLogs,
  getSecurityConfig,
  updateSecurityCaptcha,
  updateSecurityOAuth,
  updateSecuritySMTP,
  testSecuritySMTP,
}

export default subsiteAdminAPI
