/**
 * Admin Invoice API endpoints
 */

import { apiClient } from '../client'
import type { BasePaginationResponse } from '@/types'
import type { InvoiceRequest, InvoiceUpstreamStatusResponse } from '@/types/invoice'

export const adminInvoicesAPI = {
  list(params?: {
    page?: number
    page_size?: number
    status?: string
    source?: 'all' | 'main' | 'subsite'
    subsite_id?: number
    search?: string
    user_id?: number
  }) {
    return apiClient.get<BasePaginationResponse<InvoiceRequest>>('/admin/payment/invoices', { params })
  },

  getDetail(id: number) {
    return apiClient.get<InvoiceRequest>(`/admin/payment/invoices/${id}`)
  },

  approve(id: number) {
    return apiClient.post<InvoiceRequest>(`/admin/payment/invoices/${id}/approve`)
  },

  reject(id: number, data: { reason: string }) {
    return apiClient.post<InvoiceRequest>(`/admin/payment/invoices/${id}/reject`, data)
  },

  sync(id: number) {
    return apiClient.post<InvoiceRequest>(`/admin/payment/invoices/${id}/sync`)
  },

  cancel(id: number, data?: { reason?: string }) {
    return apiClient.post<InvoiceRequest>(`/admin/payment/invoices/${id}/cancel`, data || {})
  },

  async download(id: number, format: 'pdf' | 'original' = 'pdf'): Promise<{ blob: Blob; filename: string }> {
    const response = await apiClient.get(`/admin/payment/invoices/${id}/download`, {
      params: { format },
      responseType: 'blob',
    })
    const disposition = String(response.headers?.['content-disposition'] || '')
    const match = disposition.match(/filename="?([^";]+)"?/i)
    const fallbackExt = format === 'pdf' ? 'pdf' : 'bin'
    const filename = match?.[1] || `invoice-${id}.${fallbackExt}`
    return {
      blob: response.data as Blob,
      filename,
    }
  },

  getUpstreamStatus() {
    return apiClient.get<InvoiceUpstreamStatusResponse>('/admin/payment/invoices/upstream/status')
  },

  syncWebhook(data: { url: string; enabled: boolean }) {
    return apiClient.post<{ url: string; enabled: boolean; updated_at?: number }>('/admin/payment/invoices/upstream/webhook/sync', data)
  },

  testWebhook() {
    return apiClient.post<{ queued: boolean }>('/admin/payment/invoices/upstream/webhook/test')
  },
}

export default adminInvoicesAPI
