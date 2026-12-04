/**
 * Redeem code API endpoints
 * Handles redeem code redemption for users
 */

import { apiClient } from './client'
import type { PaginatedResponse, RedeemCode, RedeemCodeRequest } from '@/types'
import type { OrderInvoiceSummary } from '@/types/invoice'

export interface RedeemHistoryItem {
  id: number
  code: string
  code_prefix?: string
  type: string
  value: number
  status: string
  used_at: string
  created_at: string
  // Notes from admin for admin_balance/admin_concurrency types
  notes?: string
  // Subscription-specific fields
  group_id?: number
  validity_days?: number
  group?: {
    id: number
    name: string
  }
  // Invoice enrichment (main-site only, omitted on subsites / disabled)
  invoice?: OrderInvoiceSummary | null
  invoice_eligible?: boolean
  invoice_amount_cny?: number | null
}

/**
 * Redeem a code
 * @param code - Redeem code string
 * @returns Redemption result with updated balance or concurrency
 */
export async function redeem(code: string): Promise<RedeemCode> {
  const payload: RedeemCodeRequest = { code }

  const { data } = await apiClient.post<RedeemCode>('/redeem', payload)

  return data
}

/**
 * Get user's redemption history
 * @returns The requested page of redeemed codes and the total count
 */
export async function getHistory(page = 1, pageSize = 20, codeType?: string): Promise<PaginatedResponse<RedeemHistoryItem>> {
  const params: Record<string, string | number> = { page, page_size: pageSize }
  if (codeType) {
    params.type = codeType
  }
  const { data } = await apiClient.get<PaginatedResponse<RedeemHistoryItem> | RedeemHistoryItem[]>('/redeem/history', {
    params
  })
  // Old instances return an array during rolling upgrades.
  if (Array.isArray(data)) {
    return { items: data.slice((page - 1) * pageSize, page * pageSize), total: data.length,
      page, page_size: pageSize, pages: Math.ceil(data.length / pageSize) }
  }
  return data
}

export const redeemAPI = {
  redeem,
  getHistory
}

export default redeemAPI
