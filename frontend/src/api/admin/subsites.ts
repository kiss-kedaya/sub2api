/**
 * Super-Admin Subsite Management API endpoints (`/api/v1/admin/subsites*`)
 * Every call routes through the shared `apiClient` for unified Step-Up 2FA handling.
 */

import { apiClient } from '../client'
import type { SilentStepUpConfig } from '../silentStepUp'
import type { PaginatedResponse } from '@/types'
import type {
  SubsiteAuditLogItem,
  SubsiteCommissionLedgerItem,
  SubsiteDomain,
  SubsiteRebateMode,
  SubsiteSecurityConfigDTO,
  SubsiteSelfOperatedFundingMode,
  SubsiteStatus,
} from '../subsiteAdmin'
import type { SubsiteApplication } from '../subsiteApplication'

export interface AdminSubsiteWildcardConflict {
  domain_id: number
  subsite_id: number
  site_name: string
  subsite_status: string
  domain: string
  base_domain: string
  prefix: string
  status: string
  is_primary: boolean
}

export interface AdminSubsiteConfig {
  cname_target: string
  db_cname_target: string
  env_cname_target: string
  awaiting_domains_count?: number
  edge_secret_configured?: boolean
  self_apply_enabled?: boolean
  auto_approve?: boolean
  min_total_recharged?: number
  balance_fee?: number
  min_withdrawal_amount?: number
  withdrawal_auto_approve?: boolean
  default_rebate_mode?: SubsiteRebateMode
  default_commission_freeze_days?: number
  wildcard_base_domains?: string[]
  wildcard_max_per_subsite?: number
  wildcard_reserved_prefixes?: Record<string, string[]>
  wildcard_reserved_conflicts?: AdminSubsiteWildcardConflict[]
}

export interface UpdateAdminSubsiteConfigRequest {
  cname_target?: string
  self_apply_enabled?: boolean
  auto_approve?: boolean
  min_total_recharged?: number
  balance_fee?: number
  min_withdrawal_amount?: number
  withdrawal_auto_approve?: boolean
  default_rebate_mode?: SubsiteRebateMode
  default_commission_freeze_days?: number
  wildcard_base_domains?: string[]
  wildcard_max_per_subsite?: number
  wildcard_reserved_prefixes?: Record<string, string[]>
}

export interface AdminSubsiteApplicationsParams {
  page?: number
  page_size?: number
  status?: string
  search?: string
}

export interface AdminApproveSubsiteApplicationResponse {
  application: SubsiteApplication
  subsite: AdminSubsiteItem
}

export type SubsiteMainSiteAffPolicy = 'keep_main_site' | 'auto_bind_subsite'

export interface AdminSubsiteItem {
  id: number
  owner_user_id: number
  owner_email?: string
  owner_username?: string
  status: SubsiteStatus
  site_name: string
  site_subtitle?: string
  logo_url?: string
  contact_url?: string
  footer_text?: string
  model_plaza_description?: string
  rebate_mode: SubsiteRebateMode
  main_site_aff_policy?: SubsiteMainSiteAffPolicy
  max_markup_ratio: number
  commission_freeze_days: number
  auto_approve_domains?: boolean
  allow_online_balance_clawback?: boolean
  domains: SubsiteDomain[]
  dns_verified_domains_count?: number
  downstream_users_count: number
  available_commission: number
  frozen_commission: number
  pending_withdrawal?: number
  total_withdrawn?: number
  paid_withdrawn?: number
  clawback_deducted?: number
  total_earned: number
  debt_balance: number
  created_at: string
  updated_at: string
}

export interface AdminSubsiteListParams {
  page?: number
  page_size?: number
  search?: string
  status?: string
  awaiting_domains?: boolean
}

export interface CreateAdminSubsiteRequest {
  owner_user_id: number
  site_name: string
  initial_domain?: string
  rebate_mode?: SubsiteRebateMode
  max_markup_ratio?: number
  commission_freeze_days?: number
}

export interface UpdateAdminSubsitePolicyRequest {
  site_name?: string
  rebate_mode: SubsiteRebateMode
  main_site_aff_policy?: SubsiteMainSiteAffPolicy
  max_markup_ratio?: number
  commission_freeze_days: number
  auto_approve_domains?: boolean
  allow_online_balance_clawback?: boolean
}

export interface AdminDistributableGroup {
  group_id: number
  group_name: string
  platform: string
  status: string
  rate_multiplier: number
  subsite_distributable: boolean
  subsite_min_rate_multiplier: number | null
  effective_floor_rate: number
  active_subsites_count?: number
}

export interface UpdateDistributableGroupRequest {
  subsite_distributable: boolean
  subsite_min_rate_multiplier: number | null
}

export interface BatchDistributableGroupItem extends UpdateDistributableGroupRequest {
  group_id: number
}

export interface BatchUpdateDistributableGroupsResponse {
  items: AdminDistributableGroup[]
  updated_count: number
}

export interface AdminSubsiteLedgerParams {
  page?: number
  page_size?: number
  subsite_id?: number
  status?: string
  source_type?: string
  search?: string
}

export interface AdminSubsiteAuditParams {
  page?: number
  page_size?: number
  subsite_id?: number
  action?: string
  search?: string
}

export async function getSubsiteConfig(): Promise<AdminSubsiteConfig> {
  const { data } = await apiClient.get<AdminSubsiteConfig>('/admin/subsites/config')
  return data
}

export async function updateSubsiteConfig(
  payload: string | UpdateAdminSubsiteConfigRequest,
): Promise<AdminSubsiteConfig> {
  const body = typeof payload === 'string' ? { cname_target: payload } : payload
  const { data } = await apiClient.put<AdminSubsiteConfig>('/admin/subsites/config', body)
  return data
}

export async function listSubsites(
  params?: AdminSubsiteListParams,
): Promise<PaginatedResponse<AdminSubsiteItem>> {
  const { data } = await apiClient.get<PaginatedResponse<AdminSubsiteItem>>('/admin/subsites', { params })
  return data
}

export async function getSubsite(id: number): Promise<AdminSubsiteItem> {
  const { data } = await apiClient.get<AdminSubsiteItem>(`/admin/subsites/${id}`)
  return data
}

export async function createSubsite(payload: CreateAdminSubsiteRequest): Promise<AdminSubsiteItem> {
  const { data } = await apiClient.post<AdminSubsiteItem>('/admin/subsites', payload)
  return data
}

export async function approveSubsite(id: number, payload?: { note?: string }): Promise<AdminSubsiteItem> {
  const { data } = await apiClient.post<AdminSubsiteItem>(`/admin/subsites/${id}/approve`, payload ?? {})
  return data
}

export async function suspendSubsite(id: number, payload: { reason: string }): Promise<AdminSubsiteItem> {
  const { data } = await apiClient.post<AdminSubsiteItem>(`/admin/subsites/${id}/suspend`, payload)
  return data
}

export async function resumeSubsite(id: number, payload?: { reason?: string }): Promise<AdminSubsiteItem> {
  const { data } = await apiClient.post<AdminSubsiteItem>(`/admin/subsites/${id}/resume`, payload ?? {})
  return data
}

export async function closeSubsite(
  id: number,
  payload: { reason: string; user_migration_policy?: 'fallback_main_standard' | 'keep_disabled' },
): Promise<AdminSubsiteItem> {
  const { data } = await apiClient.post<AdminSubsiteItem>(`/admin/subsites/${id}/close`, payload)
  return data
}

export async function updateSubsitePolicy(
  id: number,
  payload: UpdateAdminSubsitePolicyRequest,
): Promise<AdminSubsiteItem> {
  const { data } = await apiClient.put<AdminSubsiteItem>(`/admin/subsites/${id}/policy`, payload)
  return data
}

export async function activateSubsiteDomain(
  subsiteId: number,
  domainId: number,
): Promise<SubsiteDomain> {
  const { data } = await apiClient.post<SubsiteDomain>(
    `/admin/subsites/${subsiteId}/domains/${domainId}/activate`,
  )
  return data
}

export async function disableSubsiteDomain(
  subsiteId: number,
  domainId: number,
  payload?: { reason?: string },
): Promise<SubsiteDomain> {
  const { data } = await apiClient.post<SubsiteDomain>(
    `/admin/subsites/${subsiteId}/domains/${domainId}/disable`,
    payload ?? {},
  )
  return data
}

export async function deleteSubsiteDomain(
  subsiteId: number,
  domainId: number,
): Promise<{ message: string }> {
  const { data } = await apiClient.delete<{ message: string }>(
    `/admin/subsites/${subsiteId}/domains/${domainId}`,
  )
  return data
}

export async function listDistributableGroups(): Promise<AdminDistributableGroup[]> {
  const { data } = await apiClient.get<{ items?: AdminDistributableGroup[] } | AdminDistributableGroup[]>(
    '/admin/subsites/distributable-groups',
  )
  return Array.isArray(data) ? data : Array.isArray(data?.items) ? data.items : []
}

export async function updateDistributableGroup(
  groupId: number,
  payload: UpdateDistributableGroupRequest,
): Promise<AdminDistributableGroup> {
  const { data } = await apiClient.put<AdminDistributableGroup>(
    `/admin/subsites/distributable-groups/${groupId}`,
    payload,
  )
  return data
}

export async function batchUpdateDistributableGroups(
  items: BatchDistributableGroupItem[],
): Promise<BatchUpdateDistributableGroupsResponse> {
  const { data } = await apiClient.put<BatchUpdateDistributableGroupsResponse>(
    '/admin/subsites/distributable-groups/batch',
    { items },
  )
  return {
    items: Array.isArray(data?.items) ? data.items : [],
    updated_count: Number(data?.updated_count ?? items.length),
  }
}

export async function listSubsiteLedger(
  params?: AdminSubsiteLedgerParams,
): Promise<PaginatedResponse<SubsiteCommissionLedgerItem & { subsite_name?: string }>> {
  const { data } = await apiClient.get<
    PaginatedResponse<SubsiteCommissionLedgerItem & { subsite_name?: string }>
  >('/admin/subsites/ledger', { params })
  return data
}

export async function listSubsiteAuditLogs(
  params?: AdminSubsiteAuditParams,
): Promise<PaginatedResponse<SubsiteAuditLogItem & { subsite_name?: string }>> {
  const { data } = await apiClient.get<
    PaginatedResponse<SubsiteAuditLogItem & { subsite_name?: string }>
  >('/admin/subsites/audit-logs', { params })
  return data
}

export async function listSubsiteApplications(
  params?: AdminSubsiteApplicationsParams,
): Promise<PaginatedResponse<SubsiteApplication>> {
  const { data } = await apiClient.get<PaginatedResponse<SubsiteApplication>>(
    '/admin/subsites/applications',
    { params },
  )
  return data
}

export async function approveSubsiteApplication(
  id: number,
  payload?: { note?: string },
): Promise<AdminApproveSubsiteApplicationResponse> {
  const { data } = await apiClient.post<AdminApproveSubsiteApplicationResponse>(
    `/admin/subsites/applications/${id}/approve`,
    payload ?? {},
  )
  return data
}

export async function rejectSubsiteApplication(
  id: number,
  payload: { reason: string },
): Promise<SubsiteApplication> {
  const { data } = await apiClient.post<SubsiteApplication>(
    `/admin/subsites/applications/${id}/reject`,
    payload,
  )
  return data
}

export async function closeSubsiteApplication(
  id: number,
  payload: { reason: string },
): Promise<SubsiteApplication> {
  const { data } = await apiClient.post<SubsiteApplication>(
    `/admin/subsites/applications/${id}/close`,
    payload,
  )
  return data
}

export type AdminSubsiteSecurityScope = 'all' | 'captcha' | 'oauth' | 'smtp'
export type AdminSubsiteSecurityActionMode = 'reset' | 'disable'

export interface AdminResetSubsiteSecurityRequest {
  scope: AdminSubsiteSecurityScope
  mode: AdminSubsiteSecurityActionMode
  reason: string
}

export async function getSubsiteSecurityStatus(id: number): Promise<SubsiteSecurityConfigDTO> {
  const { data } = await apiClient.get<SubsiteSecurityConfigDTO>(`/admin/subsites/${id}/security`)
  return data
}

export async function resetSubsiteSecurity(
  id: number,
  payload: AdminResetSubsiteSecurityRequest,
): Promise<SubsiteSecurityConfigDTO> {
  const { data } = await apiClient.post<SubsiteSecurityConfigDTO>(
    `/admin/subsites/${id}/security/reset`,
    payload,
  )
  return data
}

// ==================== R2: Self-Operated Supervision ====================

export interface AdminSelfOperatedGroup {
  id: number
  subsite_id: number
  subsite_name?: string
  name: string
  description?: string | null
  platform: string
  rate_multiplier: number
  is_exclusive: boolean
  status: 'active' | 'disabled' | string
  is_self_operated: boolean
  self_operated_funding_mode: SubsiteSelfOperatedFundingMode | string
  account_count: number
  active_account_count: number
  created_at: string
  updated_at: string
}

export interface AdminSelfOperatedAccount {
  id: number
  subsite_id: number
  subsite_name?: string
  name: string
  platform: string
  type: string
  status: 'active' | 'disabled' | 'error' | string
  schedulable: boolean
  concurrency: number
  priority: number
  rate_multiplier?: number | null
  group_ids?: number[]
  last_used_at?: string | null
  expires_at?: number | null
  error_message?: string
  created_at: string
  updated_at: string
}

export interface AdminSelfOperatedGroupQuery {
  page?: number
  page_size?: number
  subsite_id?: number
  platform?: string
  status?: string
  search?: string
}

export interface AdminSelfOperatedAccountQuery extends AdminSelfOperatedGroupQuery {
  type?: string
}

export async function listSelfOperatedGroups(
  params?: AdminSelfOperatedGroupQuery,
): Promise<PaginatedResponse<AdminSelfOperatedGroup>> {
  const { data } = await apiClient.get<PaginatedResponse<AdminSelfOperatedGroup>>(
    '/admin/subsites/self-operated/groups',
    { params },
  )
  return data
}

export async function updateSelfOperatedGroupStatus(
  id: number,
  payload: { status: 'active' | 'disabled'; reason?: string },
): Promise<AdminSelfOperatedGroup> {
  const { data } = await apiClient.patch<AdminSelfOperatedGroup>(
    `/admin/subsites/self-operated/groups/${id}/status`,
    payload,
  )
  return data
}

export async function listSelfOperatedAccounts(
  params?: AdminSelfOperatedAccountQuery,
  config?: SilentStepUpConfig,
): Promise<PaginatedResponse<AdminSelfOperatedAccount>> {
  const { data } = await apiClient.get<PaginatedResponse<AdminSelfOperatedAccount>>(
    '/admin/subsites/self-operated/accounts',
    { ...config, params },
  )
  return data
}

export async function updateSelfOperatedAccountStatus(
  id: number,
  payload: { status?: 'active' | 'disabled'; schedulable?: boolean; reason?: string },
): Promise<AdminSelfOperatedAccount> {
  const { data } = await apiClient.patch<AdminSelfOperatedAccount>(
    `/admin/subsites/self-operated/accounts/${id}/status`,
    payload,
  )
  return data
}

// ==================== Commission Withdrawals Review & Manual Payout ====================

export type AdminSubsiteUsdtNetwork = 'trc20' | 'erc20' | 'bep20' | 'polygon' | 'solana'
export type AdminSubsitePayoutMethod = 'usdt' | 'alipay'
export type AdminSubsiteWithdrawalStatus = 'pending' | 'approved' | 'paid' | 'rejected' | 'cancelled'

export interface AdminSubsiteWithdrawalItem {
  id: number
  request_no: string
  subsite_id: number
  subsite_name?: string
  owner_user_id: number
  owner_email?: string
  owner_username?: string
  amount: number
  payout_method: AdminSubsitePayoutMethod
  snapshot_usdt_network?: AdminSubsiteUsdtNetwork | ''
  snapshot_usdt_address?: string
  snapshot_usdt_label?: string
  snapshot_alipay_account_name?: string
  has_snapshot_alipay_qr: boolean
  snapshot_alipay_qr_mime?: string
  snapshot_alipay_qr_sha256?: string
  owner_note?: string
  status: AdminSubsiteWithdrawalStatus
  reviewed_by?: number | null
  reviewed_by_email?: string
  reviewed_at?: string | null
  paid_by?: number | null
  paid_by_email?: string
  paid_at?: string | null
  payout_reference?: string
  admin_note?: string
  reject_reason?: string
  created_at: string
  updated_at: string
}

export interface AdminSubsiteWithdrawalSummary {
  pending_count: number
  approved_count: number
  pending_amount: number
  approved_amount: number
  paid_total_amount: number
}

export interface AdminSubsiteWithdrawalListResponse {
  items: AdminSubsiteWithdrawalItem[]
  total: number
  page: number
  page_size: number
  pages: number
  summary: AdminSubsiteWithdrawalSummary
}

export interface AdminSubsiteWithdrawalsParams {
  page?: number
  page_size?: number
  status?: string
  payout_method?: string
  subsite_id?: number
  search?: string
}

export interface ApproveAdminSubsiteWithdrawalPayload {
  admin_note?: string
  mark_paid?: boolean
  payout_reference?: string
}

export interface MarkAdminSubsiteWithdrawalPaidPayload {
  payout_reference?: string
  admin_note?: string
}

export interface RejectAdminSubsiteWithdrawalPayload {
  reject_reason: string
  admin_note?: string
}

export async function listAdminSubsiteWithdrawals(
  params?: AdminSubsiteWithdrawalsParams,
): Promise<AdminSubsiteWithdrawalListResponse> {
  const { data } = await apiClient.get<AdminSubsiteWithdrawalListResponse>(
    '/admin/subsites/withdrawals',
    { params },
  )
  return data
}

export async function fetchAdminSubsiteWithdrawalAlipayQRBlob(id: number): Promise<Blob> {
  const { data } = await apiClient.get<Blob>(`/admin/subsites/withdrawals/${id}/alipay-qr`, {
    responseType: 'blob',
  })
  return data
}

export async function approveAdminSubsiteWithdrawal(
  id: number,
  payload?: ApproveAdminSubsiteWithdrawalPayload,
): Promise<AdminSubsiteWithdrawalItem> {
  const { data } = await apiClient.post<AdminSubsiteWithdrawalItem>(
    `/admin/subsites/withdrawals/${id}/approve`,
    payload ?? {},
  )
  return data
}

export async function markAdminSubsiteWithdrawalPaid(
  id: number,
  payload?: MarkAdminSubsiteWithdrawalPaidPayload,
): Promise<AdminSubsiteWithdrawalItem> {
  const { data } = await apiClient.post<AdminSubsiteWithdrawalItem>(
    `/admin/subsites/withdrawals/${id}/mark-paid`,
    payload ?? {},
  )
  return data
}

export async function rejectAdminSubsiteWithdrawal(
  id: number,
  payload: RejectAdminSubsiteWithdrawalPayload,
): Promise<AdminSubsiteWithdrawalItem> {
  const { data } = await apiClient.post<AdminSubsiteWithdrawalItem>(
    `/admin/subsites/withdrawals/${id}/reject`,
    payload,
  )
  return data
}

// ==================== Batch User Migration & Rollback ====================

export type SubsiteUserMigrationSourceType = 'inviter_direct' | 'explicit_user_ids'
export type SubsiteUserMigrationRatePolicy = 'drop_to_subsite_l1' | 'carry_over_clamped_to_floor'
export type SubsiteUserMigrationBatchStatus = 'completed' | 'partially_rolled_back' | 'rolled_back'
export type SubsiteUserMigrationItemStatus = 'migrated' | 'skipped' | 'rolled_back'

export interface SubsiteUserMigrationFilterPayload {
  source_type?: SubsiteUserMigrationSourceType
  user_ids?: number[]
  registered_after?: string
  registered_before?: string
  include_negative_balance?: boolean
  include_downstream_inviters?: boolean
  skip_incompatible_key_users?: boolean
  custom_rate_policy?: SubsiteUserMigrationRatePolicy
  limit?: number
}

export interface SubsiteUserMigrationExecutePayload extends SubsiteUserMigrationFilterPayload {
  idempotency_key: string
  note?: string
}

export interface SubsiteUserMigrationRollbackPayload {
  user_ids?: number[]
  reason: string
  skip_blocked?: boolean
}

export interface SubsiteMigrationIncompatibleKey {
  api_key_id: number
  api_key_name: string
  group_id: number
  group_name: string
  platform: string
  reason: 'group_not_distributable' | 'group_not_enabled_on_subsite' | 'group_inactive' | string
}

export interface SubsiteMigrationIncompatibleKeyDetail extends SubsiteMigrationIncompatibleKey {
  user_id: number
  user_email: string
}

export interface SubsiteMigrationGroupRateComparison {
  group_id: number
  group_name: string
  platform: string
  main_rate: number
  subsite_rate: number
  floor_rate: number
  enabled_on_subsite: boolean
  affected_key_count: number
  affected_user_count: number
}

export interface SubsiteUserMigrationCandidate {
  user_id: number
  email: string
  username: string
  status: string
  balance: number
  total_recharged: number
  created_at: string
  eligible: boolean
  exclusion_reason?: string
  is_hard_exclusion?: boolean
  warnings?: string[]
  passkey_only_no_totp: boolean
  has_custom_main_rates: boolean
  uninvoiced_main_orders_amount: number
  incompatible_keys?: SubsiteMigrationIncompatibleKey[]
  pre_user_group_rates?: Record<string, number>
  planned_subsite_group_rates?: Record<string, number>
}

export interface SubsiteUserMigrationPreviewSummary {
  total_matched: number
  eligible_count: number
  excluded_count: number
  hard_excluded_count: number
  soft_skipped_count: number
  warning_user_count: number
  incompatible_key_count: number
  incompatible_key_user_count: number
  passkey_only_count: number
  custom_main_rate_user_count: number
  uninvoiced_main_orders_total: number
  total_pre_migration_balance: number
  truncated: boolean
  returned_count: number
}

export interface SubsiteUserMigrationPreviewResponse {
  subsite_id: number
  subsite_name: string
  subsite_status: string
  owner_user_id: number
  owner_email?: string
  source_type: SubsiteUserMigrationSourceType | string
  custom_rate_policy: SubsiteUserMigrationRatePolicy | string
  summary: SubsiteUserMigrationPreviewSummary
  exclusion_buckets: Record<string, number>
  incompatible_keys: SubsiteMigrationIncompatibleKeyDetail[]
  group_rate_comparisons: SubsiteMigrationGroupRateComparison[]
  candidates: SubsiteUserMigrationCandidate[]
}

export interface SubsiteUserMigrationBatch {
  id: number
  subsite_id: number
  owner_user_id: number
  actor_user_id: number
  actor_email?: string
  source_type: SubsiteUserMigrationSourceType | string
  status: SubsiteUserMigrationBatchStatus | string
  options: Record<string, unknown>
  matched_count: number
  migrated_count: number
  skipped_count: number
  rolled_back_count: number
  idempotency_key: string
  note: string
  created_at: string
  rolled_back_at?: string | null
  rolled_back_by?: number | null
}

export interface SubsiteMigrationAppliedRate {
  rate_multiplier: number
  updated_at?: string
}

export interface SubsiteUserMigrationItem {
  id: number
  batch_id: number
  subsite_id: number
  user_id: number
  user_email?: string
  username?: string
  status: SubsiteUserMigrationItemStatus | string
  skip_reason?: string
  pre_balance_snapshot: number
  pre_total_recharged_snapshot: number
  pre_user_group_rates: Record<string, number>
  applied_subsite_group_rates: Record<string, number | SubsiteMigrationAppliedRate>
  incompatible_keys: SubsiteMigrationIncompatibleKey[]
  created_at: string
  migrated_at?: string | null
  rolled_back_at?: string | null
}

export interface SubsiteUserMigrationBatchDetail {
  batch: SubsiteUserMigrationBatch
  items: SubsiteUserMigrationItem[]
  idempotent_replay?: boolean
}

export interface SubsiteUserMigrationRollbackBlockedUser {
  user_id: number
  user_email?: string
  reasons: string[]
}

export interface SubsiteUserMigrationRollbackResponse {
  batch: SubsiteUserMigrationBatch
  rolled_back_user_ids: number[]
  blocked_users: SubsiteUserMigrationRollbackBlockedUser[]
}

export async function previewSubsiteUserMigration(
  subsiteId: number,
  payload?: SubsiteUserMigrationFilterPayload,
): Promise<SubsiteUserMigrationPreviewResponse> {
  const { data } = await apiClient.post<SubsiteUserMigrationPreviewResponse>(
    `/admin/subsites/${subsiteId}/user-migrations/preview`,
    payload ?? {},
  )
  return data
}

export async function executeSubsiteUserMigration(
  subsiteId: number,
  payload: SubsiteUserMigrationExecutePayload,
): Promise<SubsiteUserMigrationBatchDetail> {
  const { data } = await apiClient.post<SubsiteUserMigrationBatchDetail>(
    `/admin/subsites/${subsiteId}/user-migrations`,
    payload,
  )
  return data
}

export async function listSubsiteUserMigrationBatches(
  subsiteId: number,
  params?: { page?: number; page_size?: number },
): Promise<PaginatedResponse<SubsiteUserMigrationBatch>> {
  const { data } = await apiClient.get<PaginatedResponse<SubsiteUserMigrationBatch>>(
    `/admin/subsites/${subsiteId}/user-migrations`,
    { params },
  )
  return data
}

export async function getSubsiteUserMigrationBatch(
  subsiteId: number,
  batchId: number,
): Promise<SubsiteUserMigrationBatchDetail> {
  const { data } = await apiClient.get<SubsiteUserMigrationBatchDetail>(
    `/admin/subsites/${subsiteId}/user-migrations/${batchId}`,
  )
  return data
}

export async function rollbackSubsiteUserMigration(
  subsiteId: number,
  batchId: number,
  payload: SubsiteUserMigrationRollbackPayload,
): Promise<SubsiteUserMigrationRollbackResponse> {
  const { data } = await apiClient.post<SubsiteUserMigrationRollbackResponse>(
    `/admin/subsites/${subsiteId}/user-migrations/${batchId}/rollback`,
    payload,
  )
  return data
}

export const subsitesAPI = {
  getConfig: getSubsiteConfig,
  updateConfig: updateSubsiteConfig,
  list: listSubsites,
  getById: getSubsite,
  create: createSubsite,
  approve: approveSubsite,
  suspend: suspendSubsite,
  resume: resumeSubsite,
  close: closeSubsite,
  updatePolicy: updateSubsitePolicy,
  activateDomain: activateSubsiteDomain,
  disableDomain: disableSubsiteDomain,
  deleteDomain: deleteSubsiteDomain,
  listDistributableGroups,
  updateDistributableGroup,
  batchUpdateDistributableGroups,
  listLedger: listSubsiteLedger,
  listAuditLogs: listSubsiteAuditLogs,
  listApplications: listSubsiteApplications,
  approveApplication: approveSubsiteApplication,
  rejectApplication: rejectSubsiteApplication,
  closeApplication: closeSubsiteApplication,
  getSecurityStatus: getSubsiteSecurityStatus,
  resetSecurity: resetSubsiteSecurity,
  listSelfOperatedGroups,
  updateSelfOperatedGroupStatus,
  listSelfOperatedAccounts,
  updateSelfOperatedAccountStatus,
  listWithdrawals: listAdminSubsiteWithdrawals,
  fetchWithdrawalAlipayQRBlob: fetchAdminSubsiteWithdrawalAlipayQRBlob,
  approveWithdrawal: approveAdminSubsiteWithdrawal,
  markWithdrawalPaid: markAdminSubsiteWithdrawalPaid,
  rejectWithdrawal: rejectAdminSubsiteWithdrawal,
  previewUserMigration: previewSubsiteUserMigration,
  executeUserMigration: executeSubsiteUserMigration,
  listUserMigrationBatches: listSubsiteUserMigrationBatches,
  getUserMigrationBatch: getSubsiteUserMigrationBatch,
  rollbackUserMigration: rollbackSubsiteUserMigration,
}

export default subsitesAPI
