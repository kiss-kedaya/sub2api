/**
 * Super-Admin Subsite Management API endpoints (`/api/v1/admin/subsites*`)
 * Every call routes through the shared `apiClient` for unified Step-Up 2FA handling.
 */

import { apiClient } from '../client'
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
}

export interface UpdateAdminSubsiteConfigRequest {
  cname_target?: string
  self_apply_enabled?: boolean
  auto_approve?: boolean
  min_total_recharged?: number
  balance_fee?: number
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
  max_markup_ratio: number
  commission_freeze_days: number
  auto_approve_domains?: boolean
  domains: SubsiteDomain[]
  dns_verified_domains_count?: number
  downstream_users_count: number
  available_commission: number
  frozen_commission: number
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
  max_markup_ratio: number
  commission_freeze_days: number
  auto_approve_domains?: boolean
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
): Promise<PaginatedResponse<AdminSelfOperatedAccount>> {
  const { data } = await apiClient.get<PaginatedResponse<AdminSelfOperatedAccount>>(
    '/admin/subsites/self-operated/accounts',
    { params },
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
}

export default subsitesAPI
