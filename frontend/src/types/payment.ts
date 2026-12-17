/**
 * Payment System Type Definitions
 */

import type { OrderInvoiceSummary } from './invoice'

// ==================== Enums / Union Types ====================

export type OrderStatus =
  | 'PENDING'
  | 'PAID'
  | 'RECHARGING'
  | 'COMPLETED'
  | 'EXPIRED'
  | 'CANCELLED'
  | 'FAILED'
  | 'REFUND_REQUESTED'
  | 'REFUNDING'
  | 'REFUND_PENDING'
  | 'PARTIALLY_REFUNDED'
  | 'REFUNDED'
  | 'REFUND_FAILED'

export type PaymentType = 'alipay' | 'wxpay' | 'alipay_direct' | 'wxpay_direct' | 'stripe' | 'easypay' | 'airwallex' | 'epusdt'

export type OrderType = 'balance' | 'subscription'

// ==================== Configuration ====================

export interface PaymentConfig {
  /** Backend uses `enabled`; `payment_enabled` is kept optional for old cached payloads. */
  enabled: boolean
  payment_enabled?: boolean
  recharge_center_enabled: boolean
  min_amount: number
  max_amount: number
  daily_limit: number
  max_pending_orders: number
  order_timeout_minutes: number
  balance_disabled: boolean
  balance_recharge_multiplier: number
  subscription_usd_to_cny_rate: number
  enabled_payment_types: PaymentType[]
  help_image_url: string
  help_text: string
  stripe_publishable_key?: string
}

export interface MethodLimit {
  payment_type?: string
  currency?: string
  display_name?: string
  daily_limit: number
  /** Optional legacy/derived fields; current backend does not emit these. */
  daily_used?: number
  daily_remaining?: number
  available?: boolean
  single_min: number
  single_max: number
  fee_rate: number
  /** null/undefined inherits checkout recharge_fee_rate; 0 is an explicit override */
  recharge_fee_rate?: number | null
  /** null/undefined inherits checkout balance_recharge_multiplier */
  balance_recharge_multiplier?: number | null
}

/** Response from /payment/limits API */
export interface MethodLimitsResponse {
  methods: Record<string, MethodLimit>
  global_min: number  // widest min across all methods; 0 = no minimum
  global_max: number  // widest max across all methods; 0 = no maximum
}

/** Response from /payment/checkout-info API — single call for the payment page */
export interface CheckoutInfoResponse {
	/** Controls the embedded Alipay / WeChat page; absent means hidden. */
  recharge_center_enabled?: boolean
  methods: Record<string, MethodLimit>
  global_min: number
  global_max: number
  plans: CheckoutPlan[]
  balance_disabled: boolean
  balance_recharge_multiplier: number
  /** Subscription CNY conversion rate (1 USD = X CNY); 0 = disabled, plan price is charged as-is */
  subscription_usd_to_cny_rate: number
  recharge_fee_rate: number
  help_text: string
  help_image_url: string
  stripe_publishable_key: string
  /** When true, Alipay payments on mobile always show the QR code instead of redirecting */
  alipay_force_qrcode?: boolean
  /** When true, official Alipay mobile orders use precreate plus an Alipay app deep link */
  alipay_mobile_precreate_deep_link?: boolean
  /** Administrator-managed recharge-centre tab order (global for all users) */
  payment_tab_order?: string[]
  /** Tab selected when the recharge centre opens; always one of payment_tab_order */
  payment_default_tab?: string
}

// ==================== Orders ====================

export interface PaymentOrder {
  id: number
  user_id: number
  amount: number
  pay_amount: number
  currency?: string
  fee_rate: number
  payment_type: string
  out_trade_no: string
  status: OrderStatus
  order_type: OrderType
  created_at: string
  expires_at: string
  paid_at?: string
  completed_at?: string
  refund_amount: number
  settled_refund_amount?: number
  refund_decision?: 'pending' | 'approved' | 'rejected' | ''
  active_refund_request_audit_id?: number
  held_balance_amount?: number
  refund_rejected_at?: string | null
  refund_reject_reason?: string | null
  refund_reason?: string
  refund_requested_at?: string
  refund_requested_by?: string
  refund_request_reason?: string
  plan_id?: number
  subsite_id?: number | null
  provider_instance_id?: string
  invoice?: OrderInvoiceSummary | null
}

/** Raw plan DTO returned by GET /payment/plans and admin plan endpoints. */
export interface ApiSubscriptionPlan extends Omit<SubscriptionPlan, 'features'> {
  features: string
  created_at?: string
  updated_at?: string
}

/** Plan DTO embedded in checkout-info. The backend pre-parses features and omits admin fields. */
export type CheckoutPlan = Omit<SubscriptionPlan, 'features' | 'for_sale' | 'sort_order'> & {
  features: string[]
  product_name?: string
  /** Legacy cached payloads may still carry admin-only fields. */
  for_sale?: boolean
  sort_order?: number
}

// ==================== Plans & Channels ====================

export interface SubscriptionPlan {
  id: number
  group_id: number
  group_platform?: string
  group_name?: string
  rate_multiplier?: number
  peak_rate_enabled?: boolean
  peak_start?: string
  peak_end?: string
  peak_rate_multiplier?: number
  daily_limit_usd?: number | null
  weekly_limit_usd?: number | null
  monthly_limit_usd?: number | null
  supported_model_scopes?: string[]
  name: string
  description: string
  price: number
  original_price?: number
  /** Display-only ISO 4217 currency label (e.g. "NZD"); empty means no label */
  currency?: string
  validity_days: number
  validity_unit: string
  product_name?: string
  /** Stored as JSON string in backend; API layer should parse before use */
  features: string[]
  /** Omitted by checkout-info; present on the raw plans endpoint. */
  for_sale?: boolean
  sort_order?: number
}

// ==================== Providers ====================

export interface ProviderInstance {
  id: number
  provider_key: string
  name: string
  config: Record<string, string> | null
  supported_types: string[]
  enabled: boolean
  payment_mode: string
  refund_enabled: boolean
  allow_user_refund: boolean
  recharge_fee_rate: number | null
  balance_recharge_multiplier: number | null
  limits: string
  sort_order: number
}

// ==================== Request / Response ====================

export interface CreateOrderRequest {
  amount: number
  payment_type: string
  order_type: string
  plan_id?: number
  return_url?: string
  payment_source?: string
  openid?: string
  wechat_resume_token?: string
  is_mobile?: boolean
}

export type CreateOrderResultType = 'order_created' | 'oauth_required' | 'jsapi_ready'

export interface WechatOAuthInfo {
  authorize_url?: string
  appid?: string
  openid?: string
  scope?: string
  state?: string
  redirect_url?: string
}

export interface WechatJSAPIPayload {
  appId?: string
  timeStamp?: string
  nonceStr?: string
  package?: string
  signType?: string
  paySign?: string
}

export interface CreateOrderResult {
  order_id: number
  amount: number
  pay_url?: string
  qr_code?: string
  client_secret?: string
  intent_id?: string
  currency?: string
  country_code?: string
  payment_env?: string
  pay_amount: number
  fee_rate: number
  expires_at: string
  result_type?: CreateOrderResultType
  payment_type?: string
  out_trade_no?: string
  payment_mode?: string
  resume_token?: string
  alipay_mobile_precreate_deep_link?: boolean
  oauth?: WechatOAuthInfo
  jsapi?: WechatJSAPIPayload
  jsapi_payload?: WechatJSAPIPayload
}

export type CurrencyAmounts = Record<string, number>

export interface DailyPaymentStats {
  date: string
  amount: CurrencyAmounts
  count: number
}

export interface PaymentMethodStats {
  type: string
  amount: CurrencyAmounts
  count: number
}

export interface TopUserPaymentStats {
  user_id: number
  email: string
  amount: number
}

export interface DashboardStats {
  today_amount: CurrencyAmounts
  total_amount: CurrencyAmounts
  today_count: number
  total_count: number
  avg_amount: CurrencyAmounts
  daily_series: DailyPaymentStats[]
  payment_methods: PaymentMethodStats[]
  top_users: Record<string, TopUserPaymentStats[]>
}
