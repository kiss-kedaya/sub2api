/**
 * Invoice Integration Type Definitions
 */

export type InvoiceStatus =
  | 'PENDING_REVIEW'
  | 'SUBMITTING'
  | 'QUEUED'
  | 'UNKNOWN'
  | 'PENDING'
  | 'COMPLETED'
  | 'REJECTED'
  | 'CANCELLED'

export type InvoiceRedFlushStatus = 'NONE' | 'COMPLETED' | string
export type InvoiceCategory = 'normal' | 'special'
export type InvoiceSeller = 'default' | 'tech'

export interface OrderInvoiceSummary {
  invoice_request_id: number
  invoice_no: string
  status: InvoiceStatus
  red_flush_status: InvoiceRedFlushStatus
  downloadable: boolean
}

export interface InvoiceRequestOrder {
  id: number
  invoice_request_id: number
  payment_order_id: number
  user_id: number
  order_out_trade_no: string
  order_type: string
  order_pay_amount_cny: number
  order_credited_amount: number
  active: boolean
  created_at: string
}

export interface InvoiceRequestRedeemItem {
  id: number
  invoice_request_id: number
  redeem_code_id: number
  user_id: number
  code_display: string
  redeem_type: string
  item_pay_amount_cny: number
  item_credited_amount: number
  active: boolean
  created_at: string
}

export interface InvoiceRequest {
  id: number
  invoice_no: string
  user_id: number
  user_email: string
  subsite_id?: number
  subsite_name?: string
  subsite_domain?: string
  status: InvoiceStatus
  upstream_invoice_id?: string
  upstream_status?: string
  red_flush_status: InvoiceRedFlushStatus
  downloadable: boolean
  upstream_refunded: boolean
  order_count: number
  base_amount_cny?: number
  invoice_amount_cny: number
  credited_amount_total: number
  include_fee?: boolean
  upstream_fee_rate: number
  surcharge_fee_rate: number
  user_fee_rate: number
  cny_to_balance_rate: number
  fee_amount_cny: number
  fee_balance_amount: number
  upstream_charge_cny: number
  fee_deducted: boolean
  fee_refunded: boolean
  fee_refunded_at?: string | null
  fee_refund_reason?: string
  buyer_name: string
  buyer_tax_id?: string
  category: InvoiceCategory
  seller: InvoiceSeller
  tax_rate: string
  item_name: string
  specification?: string
  unit?: string
  remark?: string
  reviewed_by?: number | null
  reviewed_at?: string | null
  reject_reason?: string
  submitted_at?: string | null
  completed_at?: string | null
  last_error?: string
  last_synced_at?: string | null
  created_at: string
  updated_at: string
  orders?: InvoiceRequestOrder[]
  redeem_items?: InvoiceRequestRedeemItem[]
}

export interface UserInvoiceOptionsResponse {
  enabled: boolean
  upstream_rates: Record<string, number>
  user_rates: Record<string, number>
  tax_rates: Record<string, string[]>
  surcharge_percent: number
  cny_to_balance_rate: number
  default_item: string
  min_amount_cny: number
  processing_days: string
  available_balance: number
  user_balance: number
  unsettled_balance: number
}

export interface InvoicePreviewRequest {
  payment_order_ids?: number[]
  redeem_code_ids?: number[]
  category: InvoiceCategory
  seller: InvoiceSeller
  tax_rate: string
  include_fee?: boolean
}

export interface InvoicePreviewResponse {
  order_count: number
  base_amount_cny?: number
  invoice_amount_cny: number
  credited_amount_total: number
  include_fee?: boolean
  upstream_fee_rate: number
  surcharge_fee_rate: number
  user_fee_rate: number
  cny_to_balance_rate: number
  used_override_rate: boolean
  fee_amount_cny: number
  fee_balance_amount: number
  user_balance: number
  unsettled_balance: number
  available_balance: number
  remaining_balance: number
  sufficient_balance: boolean
}

export interface SubmitInvoiceRequestPayload {
  payment_order_ids?: number[]
  redeem_code_ids?: number[]
  idempotency_key: string
  buyer_name: string
  buyer_tax_id?: string
  category: InvoiceCategory
  seller: InvoiceSeller
  tax_rate: string
  item_name: string
  specification?: string
  unit?: string
  remark?: string
  include_fee?: boolean
}

export interface SubmitInvoiceResponse {
  invoice: InvoiceRequest
  idempotent_replay: boolean
}

export interface InvoiceUpstreamStatusResponse {
  configured: boolean
  connected: boolean
  balance?: string
  currency?: string
  processing_days?: string
  rates?: Record<string, number>
  webhook_url?: string
  webhook_enabled: boolean
  error_message?: string
}
