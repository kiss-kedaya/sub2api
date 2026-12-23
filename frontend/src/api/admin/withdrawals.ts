/**
 * Super-Admin Unified Withdrawals API endpoints (`/api/v1/admin/withdrawals*`)
 * Every call routes through the shared `apiClient` for unified Step-Up 2FA handling.
 */

import { apiClient } from '../client'
import type { PayoutMethod, UsdtNetwork, WithdrawalSourceType, WithdrawalStatus } from '@/types/payout'

export type AdminWithdrawalSourceType = WithdrawalSourceType
export type AdminWithdrawalSourceFilter = '' | 'all' | 'subsite' | 'affiliate'
export type AdminWithdrawalUsdtNetwork = UsdtNetwork
export type AdminWithdrawalPayoutMethod = PayoutMethod
export type AdminWithdrawalStatus = WithdrawalStatus

export interface AdminWithdrawalItem {
  id: number
  request_no: string
  source_type?: AdminWithdrawalSourceType
  subsite_id: number
  subsite_name?: string
  owner_user_id: number
  owner_email?: string
  owner_username?: string
  owner_debt_balance?: number
  amount: number
  payout_method: AdminWithdrawalPayoutMethod
  snapshot_usdt_network?: AdminWithdrawalUsdtNetwork | ''
  snapshot_usdt_address?: string
  snapshot_usdt_label?: string
  snapshot_alipay_account_name?: string
  has_snapshot_alipay_qr: boolean
  snapshot_alipay_qr_mime?: string
  snapshot_alipay_qr_sha256?: string
  owner_note?: string
  status: AdminWithdrawalStatus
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

export interface AdminWithdrawalSummary {
  pending_count: number
  approved_count: number
  pending_amount: number
  approved_amount: number
  paid_total_amount: number
  subsite_pending_count?: number
  affiliate_pending_count?: number
}

export interface AdminWithdrawalListResponse {
  items: AdminWithdrawalItem[]
  total: number
  page: number
  page_size: number
  pages: number
  summary: AdminWithdrawalSummary
}

export interface AdminWithdrawalsParams {
  page?: number
  page_size?: number
  source_type?: AdminWithdrawalSourceFilter
  subsite_id?: number
  user_id?: number
  status?: string
  payout_method?: string
  search?: string
}

export interface ApproveAdminWithdrawalPayload {
  admin_note?: string
  mark_paid?: boolean
  payout_reference?: string
}

export interface MarkAdminWithdrawalPaidPayload {
  payout_reference?: string
  admin_note?: string
}

export interface RejectAdminWithdrawalPayload {
  reject_reason: string
  admin_note?: string
}

export interface AdminWithdrawalsConfig {
  affiliate_withdrawal_enabled: boolean
  affiliate_withdrawal_auto_approve: boolean
  affiliate_min_withdrawal_amount: number
  subsite_withdrawal_auto_approve: boolean
  subsite_min_withdrawal_amount: number
}

export interface UpdateAdminWithdrawalsConfigPayload {
  affiliate_withdrawal_enabled?: boolean
  affiliate_withdrawal_auto_approve?: boolean
  affiliate_min_withdrawal_amount?: number
  subsite_withdrawal_auto_approve?: boolean
  subsite_min_withdrawal_amount?: number
}

export async function listAdminWithdrawals(
  params?: AdminWithdrawalsParams,
): Promise<AdminWithdrawalListResponse> {
  const { data } = await apiClient.get<AdminWithdrawalListResponse>('/admin/withdrawals', {
    params,
  })
  return data
}

export async function fetchAdminWithdrawalAlipayQRBlob(id: number): Promise<Blob> {
  const { data } = await apiClient.get<Blob>(`/admin/withdrawals/${id}/alipay-qr`, {
    responseType: 'blob',
  })
  return data
}

export async function approveAdminWithdrawal(
  id: number,
  payload?: ApproveAdminWithdrawalPayload,
): Promise<AdminWithdrawalItem> {
  const { data } = await apiClient.post<AdminWithdrawalItem>(
    `/admin/withdrawals/${id}/approve`,
    payload ?? {},
  )
  return data
}

export async function markAdminWithdrawalPaid(
  id: number,
  payload?: MarkAdminWithdrawalPaidPayload,
): Promise<AdminWithdrawalItem> {
  const { data } = await apiClient.post<AdminWithdrawalItem>(
    `/admin/withdrawals/${id}/mark-paid`,
    payload ?? {},
  )
  return data
}

export async function rejectAdminWithdrawal(
  id: number,
  payload: RejectAdminWithdrawalPayload,
): Promise<AdminWithdrawalItem> {
  const { data } = await apiClient.post<AdminWithdrawalItem>(
    `/admin/withdrawals/${id}/reject`,
    payload,
  )
  return data
}

export async function getAdminWithdrawalsConfig(): Promise<AdminWithdrawalsConfig> {
  const { data } = await apiClient.get<AdminWithdrawalsConfig>('/admin/withdrawals/config')
  return data
}

export async function updateAdminWithdrawalsConfig(
  payload: UpdateAdminWithdrawalsConfigPayload,
): Promise<AdminWithdrawalsConfig> {
  const { data } = await apiClient.put<AdminWithdrawalsConfig>('/admin/withdrawals/config', payload)
  return data
}

export const adminWithdrawalsAPI = {
  listWithdrawals: listAdminWithdrawals,
  fetchWithdrawalAlipayQRBlob: fetchAdminWithdrawalAlipayQRBlob,
  approveWithdrawal: approveAdminWithdrawal,
  markWithdrawalPaid: markAdminWithdrawalPaid,
  rejectWithdrawal: rejectAdminWithdrawal,
  getConfig: getAdminWithdrawalsConfig,
  updateConfig: updateAdminWithdrawalsConfig,
}

export default adminWithdrawalsAPI
