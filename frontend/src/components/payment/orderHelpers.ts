import { currencySymbol } from '@/components/payment/currency'
import { summarizeAuditDetail } from '@/utils/subsiteFormat'

export interface OrderRefundAmountsLike {
  amount?: number | null
  status?: string | null
  refund_amount?: number | null
  settled_refund_amount?: number | null
}

export interface OrderAuditLogEntry {
  id: number
  action: string
  detail?: string | null
  operator?: string | null
  created_at: string
}

export interface OrderFilterOption {
  value: string
  label: string
  icon?: string
  iconClass?: string
  [key: string]: unknown
}

export type TranslateFn = (key: string, params?: Record<string, unknown>) => string
export type TranslateExistsFn = (key: string) => boolean

export const KNOWN_ORDER_AUDIT_ACTION_PREFIXES = [
  'REFUND_REQUESTED',
  'REFUND_REJECTED',
  'REFUND_ATTEMPT',
  'REFUND_PENDING',
  'REFUND_SUCCESS',
  'REFUND_FAILED',
  'REFUND_ROLLBACK_FAILED',
  'REFUND_ROLLBACK',
  'REFUND_RELEASED',
] as const

export function settledRefundAmount(order: OrderRefundAmountsLike | null | undefined): number {
  if (!order) return 0
  if (order.settled_refund_amount != null && Number.isFinite(Number(order.settled_refund_amount))) {
    return Math.max(0, Number(order.settled_refund_amount))
  }
  if (order.status === 'PARTIALLY_REFUNDED' || order.status === 'REFUNDED') {
    return Math.max(0, Number(order.refund_amount || 0))
  }
  return 0
}

export function remainingRefundable(order: OrderRefundAmountsLike | null | undefined): number {
  if (!order) return 0
  return Math.max(0, Number((Number(order.amount || 0) - settledRefundAmount(order)).toFixed(2)))
}

export function canRequestOrderRefund(order: OrderRefundAmountsLike | null | undefined): boolean {
  if (!order) return false
  if (order.status !== 'COMPLETED' && order.status !== 'PARTIALLY_REFUNDED') return false
  return remainingRefundable(order) > 0
}

export function formatOrderRequestedBy(val?: string | null): string {
  const trimmed = (val || '').trim()
  if (!trimmed) return '—'
  return /^\d+$/.test(trimmed) ? `#${trimmed}` : trimmed
}

export function translateOptionalKey(
  t: TranslateFn,
  te: TranslateExistsFn | undefined,
  key: string,
  fallback: string,
): string {
  if (typeof te === 'function' && !te(key)) return fallback
  const translated = t(key)
  return translated === key ? fallback : translated
}

export function formatOrderPaymentType(
  t: TranslateFn,
  te: TranslateExistsFn | undefined,
  paymentType: string | null | undefined,
  includeSubsiteFallback = true,
): string {
  const raw = (paymentType || '').trim()
  if (!raw) return '—'
  const lower = raw.toLowerCase()
  const paymentKey = `payment.methods.${lower}`
  if (typeof te === 'function' && te(paymentKey)) return t(paymentKey)
  const translated = t(paymentKey)
  if (translated && translated !== paymentKey) return translated
  if (!includeSubsiteFallback) return raw
  return translateOptionalKey(t, te, `subsiteAdmin.finance.paymentTypes.${lower}`, raw)
}

export function formatOrderTypeLabel(
  t: TranslateFn,
  te: TranslateExistsFn | undefined,
  orderType: string | null | undefined,
): string {
  const raw = (orderType || 'balance').trim().toLowerCase()
  return translateOptionalKey(t, te, `payment.admin.${raw}Order`, raw || 'balance')
}

export function formatOrderAuditAction(
  t: TranslateFn,
  te: TranslateExistsFn | undefined,
  action: string | null | undefined,
): string {
  const raw = (action || '').trim()
  if (!raw) return '—'
  const base = KNOWN_ORDER_AUDIT_ACTION_PREFIXES.find(
    (prefix) => raw === prefix || raw.startsWith(`${prefix}_`),
  )
  const key = `subsiteAdmin.finance.orderAuditActions.${base || raw}`
  if (typeof te === 'function' && te(key)) return t(key)
  const translated = t(key)
  return translated === key ? raw : translated
}

export function formatOrderAuditDetail(detail: string | null | undefined): string {
  if (!detail) return ''
  try {
    const parsed = JSON.parse(detail)
    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
      return summarizeAuditDetail(parsed as Record<string, unknown>)
    }
  } catch {
    // plain text detail
  }
  return detail
}

export function paymentAmountSymbol(order: { currency?: string | null } | null | undefined): string {
  return currencySymbol(order?.currency ?? undefined)
}

export function buildOrderStatusFilterOptions(t: TranslateFn): OrderFilterOption[] {
  return [
    { value: '', label: t('payment.admin.allStatuses'), icon: 'i-lucide-layers' },
    { value: 'PENDING', label: t('payment.status.pending'), icon: 'i-lucide-clock', iconClass: 'text-amber-500' },
    { value: 'PAID', label: t('payment.status.paid'), icon: 'i-lucide-badge-check', iconClass: 'text-sky-500' },
    { value: 'COMPLETED', label: t('payment.status.completed'), icon: 'i-lucide-circle-check', iconClass: 'text-emerald-500' },
    { value: 'EXPIRED', label: t('payment.status.expired'), icon: 'i-lucide-calendar-off' },
    { value: 'CANCELLED', label: t('payment.status.cancelled'), icon: 'i-lucide-circle-slash' },
    { value: 'FAILED', label: t('payment.status.failed'), icon: 'i-lucide-circle-x', iconClass: 'text-error' },
    { value: 'PARTIALLY_REFUNDED', label: t('payment.status.partially_refunded'), icon: 'i-lucide-rotate-ccw', iconClass: 'text-purple-500' },
    { value: 'REFUNDED', label: t('payment.status.refunded'), icon: 'i-lucide-rotate-ccw', iconClass: 'text-sky-500' },
    { value: 'REFUND_REQUESTED', label: t('payment.status.refund_requested'), icon: 'i-lucide-message-square-warning', iconClass: 'text-amber-500' },
    { value: 'REFUND_PENDING', label: t('payment.status.refund_pending'), icon: 'i-lucide-loader-circle', iconClass: 'text-amber-500' },
    { value: 'REFUND_FAILED', label: t('payment.status.refund_failed'), icon: 'i-lucide-triangle-alert', iconClass: 'text-error' },
  ]
}

export function buildOrderPaymentTypeFilterOptions(t: TranslateFn): OrderFilterOption[] {
  return [
    { value: '', label: t('payment.admin.allPaymentTypes'), icon: 'i-lucide-layers' },
    { value: 'alipay', label: t('payment.methods.alipay'), icon: 'i-lucide-qr-code', iconClass: 'text-sky-500' },
    { value: 'wxpay', label: t('payment.methods.wxpay'), icon: 'i-lucide-qr-code', iconClass: 'text-emerald-500' },
    { value: 'stripe', label: t('payment.methods.stripe'), icon: 'i-lucide-credit-card', iconClass: 'text-indigo-500' },
    { value: 'airwallex', label: t('payment.methods.airwallex'), icon: 'i-lucide-landmark', iconClass: 'text-primary' },
    { value: 'epusdt', label: t('payment.methods.epusdt'), icon: 'i-lucide-coins', iconClass: 'text-emerald-500' },
  ]
}

export function buildOrderTypeFilterOptions(t: TranslateFn): OrderFilterOption[] {
  return [
    { value: '', label: t('payment.admin.allOrderTypes'), icon: 'i-lucide-layers' },
    { value: 'balance', label: t('payment.admin.balanceOrder'), icon: 'i-lucide-wallet' },
    { value: 'subscription', label: t('payment.admin.subscriptionOrder'), icon: 'i-lucide-credit-card', iconClass: 'text-primary' },
  ]
}
