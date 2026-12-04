/**
 * User Invoice API endpoints (main-site only)
 */

import { apiClient } from './client'
import type { BasePaginationResponse } from '@/types'
import type {
  InvoicePreviewRequest,
  InvoicePreviewResponse,
  InvoiceRequest,
  SubmitInvoiceRequestPayload,
  SubmitInvoiceResponse,
  UserInvoiceOptionsResponse,
} from '@/types/invoice'

export const invoiceAPI = {
  getOptions() {
    return apiClient.get<UserInvoiceOptionsResponse>('/payment/invoices/options')
  },

  preview(data: InvoicePreviewRequest) {
    return apiClient.post<InvoicePreviewResponse>('/payment/invoices/preview', data)
  },

  submit(data: SubmitInvoiceRequestPayload) {
    return apiClient.post<SubmitInvoiceResponse>('/payment/invoices', data, {
      headers: data.idempotency_key ? { 'Idempotency-Key': data.idempotency_key } : undefined,
    })
  },

  listMyInvoices(params?: { page?: number; page_size?: number; status?: string; search?: string }) {
    return apiClient.get<BasePaginationResponse<InvoiceRequest>>('/payment/invoices', { params })
  },

  getMyInvoice(id: number) {
    return apiClient.get<InvoiceRequest>(`/payment/invoices/${id}`)
  },

  syncMyInvoice(id: number) {
    return apiClient.post<InvoiceRequest>(`/payment/invoices/${id}/sync`)
  },

  async downloadMyInvoice(id: number, format: 'pdf' | 'original' = 'pdf'): Promise<{ blob: Blob; filename: string }> {
    const response = await apiClient.get(`/payment/invoices/${id}/download`, {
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
}
