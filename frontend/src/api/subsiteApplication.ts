/**
 * Main-site user subsite self-service application API (`/api/v1/user/subsite-application`).
 */

import { apiClient } from './client'

export type SubsiteApplicationStatus = 'pending' | 'approved' | 'rejected' | 'closed'
export type SubsiteApplicationQualificationType = 'cumulative_recharge' | 'balance_fee'
export type SubsiteApplicationBlockReason =
  | ''
  | 'user_inactive'
  | 'subsite_downstream_user'
  | 'already_owns_subsite'
  | 'pending_application'
  | 'self_apply_disabled'
  | 'insufficient_balance'
  | string

export interface SubsiteApplication {
  id: number
  user_id: number
  user_email?: string
  user_username?: string
  site_name: string
  apply_reason: string
  status: SubsiteApplicationStatus
  qualification_type: SubsiteApplicationQualificationType
  threshold_snapshot: number
  total_recharged_snapshot: number
  fee_amount: number
  fee_paid_at?: string | null
  fee_ref_id?: string
  fee_refunded_at?: string | null
  refund_ref_id?: string
  subsite_id?: number | null
  reviewed_by?: number | null
  reviewed_at?: string | null
  review_note?: string
  created_at: string
  updated_at: string
}

export interface SubsiteApplicationStatusView {
  self_apply_enabled: boolean
  auto_approve?: boolean
  min_total_recharged: number
  balance_fee: number
  total_recharged: number
  spendable_balance: number
  qualification_mode: SubsiteApplicationQualificationType
  can_apply: boolean
  block_reason: SubsiteApplicationBlockReason
  owns_subsite: boolean
  owned_subsite_status?: string
  owned_subsite_id?: number | null
  application?: SubsiteApplication | null
}

export interface SubmitSubsiteApplicationRequest {
  site_name: string
  apply_reason: string
  max_fee_amount?: number
}

export async function getMySubsiteApplication(): Promise<SubsiteApplicationStatusView> {
  const { data } = await apiClient.get<SubsiteApplicationStatusView>('/user/subsite-application')
  return data
}

export async function submitSubsiteApplication(
  payload: SubmitSubsiteApplicationRequest,
): Promise<SubsiteApplicationStatusView> {
  const { data } = await apiClient.post<SubsiteApplicationStatusView>('/user/subsite-application', payload)
  return data
}

export const subsiteApplicationAPI = {
  getMySubsiteApplication,
  submitSubsiteApplication,
}

export default subsiteApplicationAPI
