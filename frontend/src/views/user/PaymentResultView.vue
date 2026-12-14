<template>
  <div class="signal-payment-result">
    <main class="signal-payment-result__main">
      <!-- Loading -->
      <div v-if="loading" class="flex items-center justify-center py-20">
        <UIcon name="i-lucide-loader-circle" class="size-8 animate-spin text-muted motion-reduce:animate-none" />
      </div>
      <template v-else>
        <!-- Status Icon -->
        <header class="signal-payment-result__status">
          <div v-if="isSuccess"
            class="signal-payment-result__status-icon signal-payment-result__status-icon--success rounded-lg">
            <UIcon name="i-lucide-check" class="size-7" />
          </div>
          <div v-else-if="isPending"
            class="signal-payment-result__status-icon signal-payment-result__status-icon--pending rounded-lg">
            <UIcon name="i-lucide-clock" class="size-7" />
          </div>
          <div v-else
            class="signal-payment-result__status-icon signal-payment-result__status-icon--failed rounded-lg">
            <UIcon name="i-lucide-x" class="size-7" />
          </div>
          <h1>
            {{ statusTitle }}
          </h1>
          <p v-if="isPending" class="signal-payment-result__hint">
            {{ t('payment.result.processingHint') }}
          </p>
        </header>
        <!-- Order Info -->
        <section v-if="order" class="signal-payment-result__details rounded-lg">
          <div>
            <div v-if="hasOrderId(order)" class="flex justify-between">
              <span>{{ t('payment.orders.orderId') }}</span>
              <span class="font-medium">#{{ order.id }}</span>
            </div>
            <div v-if="order.out_trade_no" class="flex justify-between">
              <span>{{ t('payment.orders.orderNo') }}</span>
              <span class="font-medium">{{ order.out_trade_no }}</span>
            </div>
            <div v-if="hasAmountFields(order)" class="flex justify-between">
              <span>{{ t('payment.orders.baseAmount') }}</span>
              <span class="font-medium">{{ formatGatewayAmount(baseAmount) }}</span>
            </div>
            <div v-if="hasAmountFields(order) && order.fee_rate > 0" class="flex justify-between">
              <span>{{ t('payment.orders.fee') }} (<span class="tabular-nums">{{ order.fee_rate }}%</span>)</span>
              <span class="font-medium">{{ formatGatewayAmount(feeAmount) }}</span>
            </div>
            <div v-if="hasAmountFields(order)" class="flex justify-between">
              <span>{{ t('payment.orders.payAmount') }}</span>
              <span class="font-semibold text-highlighted">{{ formatGatewayAmount(order.pay_amount) }}</span>
            </div>
            <div v-if="hasAmountFields(order) && order.amount !== order.pay_amount" class="flex justify-between">
              <span>{{ t('payment.orders.creditedAmount') }}</span>
              <span class="font-medium">{{ order.order_type === 'balance' ? '$' + order.amount.toFixed(2) : formatGatewayAmount(order.amount) }}</span>
            </div>
            <div v-if="hasPaymentType(order)" class="flex justify-between">
              <span>{{ t('payment.orders.paymentMethod') }}</span>
              <span class="font-medium">{{ t(paymentMethodI18nKey(order.payment_type), normalizedOrderPaymentType(order.payment_type)) }}</span>
            </div>
            <div class="flex justify-between">
              <span>{{ t('payment.orders.status') }}</span>
              <OrderStatusBadge :status="displayOrderStatus(order.status)" />
            </div>
          </div>
        </section>
        <!-- EasyPay return info (when no order loaded) -->
        <section v-else-if="returnInfo" class="signal-payment-result__details rounded-lg">
          <div>
            <div v-if="returnInfo.outTradeNo" class="flex justify-between">
              <span>{{ t('payment.orders.orderId') }}</span>
              <span class="font-medium">{{ returnInfo.outTradeNo }}</span>
            </div>
            <div v-if="returnInfo.money" class="flex justify-between">
              <span>{{ t('payment.orders.payAmount') }}</span>
              <span class="font-medium">{{ formatGatewayAmount(Number(returnInfo.money) || 0) }}</span>
            </div>
            <div v-if="returnInfo.type" class="flex justify-between">
              <span>{{ t('payment.orders.paymentMethod') }}</span>
              <span class="font-medium">{{ t(paymentMethodI18nKey(returnInfo.type), normalizedOrderPaymentType(returnInfo.type)) }}</span>
            </div>
          </div>
        </section>
        <!-- Actions -->
        <div class="signal-payment-result__actions">
          <UButton color="neutral" variant="outline" size="xl" block icon="i-lucide-arrow-left" @click="router.push('/purchase')">
            {{ t('payment.result.backToRecharge') }}
          </UButton>
          <UButton size="xl" block icon="i-lucide-receipt-text" @click="router.push('/billing')">
            {{ t('payment.result.viewOrders') }}
          </UButton>
        </div>
      </template>
    </main>
  </div>
</template>

<script setup lang="ts">
import { ref, computed, onBeforeUnmount, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import OrderStatusBadge from '@/components/payment/OrderStatusBadge.vue'
import {
  PAYMENT_RECOVERY_STORAGE_KEY,
  clearPaymentRecoverySnapshot,
  readPaymentRecoverySnapshot,
} from '@/components/payment/paymentFlow'
import { usePaymentStore } from '@/stores/payment'
import { useAuthStore } from '@/stores/auth'
import { paymentAPI } from '@/api/payment'
import type { PublicOrderResult, PublicOrderVerifyResult } from '@/api/payment'
import type { OrderStatus, PaymentOrder } from '@/types/payment'
import { formatPaymentAmount, normalizePaymentCurrency } from '@/components/payment/currency'
import { invalidateViewCache } from '@/utils/viewCache'
import { normalizePaymentMethodForDisplay, paymentMethodI18nKey } from './paymentUx'

const i18n = useI18n()
const { t } = i18n
const route = useRoute()
const router = useRouter()
const paymentStore = usePaymentStore()
const authStore = useAuthStore()

type ResolvedOrder = PaymentOrder | PublicOrderResult | PublicOrderVerifyResult

const order = ref<ResolvedOrder | null>(null)
const loading = ref(true)
const currency = ref('CNY')

interface ReturnInfo {
  outTradeNo: string
  money: string
  type: string
  tradeStatus: string
}
const returnInfo = ref<ReturnInfo | null>(null)

const SUCCESS_STATUSES = new Set(['COMPLETED', 'PAID', 'RECHARGING'])
const SETTLED_REFRESH_STATUSES = new Set(['PAID', 'COMPLETED'])
const PENDING_STATUSES = new Set(['PENDING', 'CREATED', 'WAITING', 'PROCESSING'])
const STATUS_REFRESH_INTERVAL_MS = 2000
const STATUS_REFRESH_MAX_ATTEMPTS = 15
const PAYMENT_RESULT_RESUME_STORAGE_PREFIX = 'payment.result.resume_token:'

let statusRefreshTimer: ReturnType<typeof setTimeout> | null = null
let userBalanceRefreshStarted = false
let disposed = false
const refreshAttempts = ref(0)

/** 充值金额 = pay_amount / (1 + fee_rate/100)，fee_rate=0 时等于 pay_amount */
const baseAmount = computed(() => {
  if (!hasAmountFields(order.value)) return 0
  const feeRate = Number(order.value.fee_rate) || 0
  if (feeRate <= 0) return order.value.pay_amount ?? 0
  return Math.round((order.value.pay_amount / (1 + feeRate / 100)) * 100) / 100
})

/** 手续费 = pay_amount - baseAmount */
const feeAmount = computed(() => {
  if (!hasAmountFields(order.value)) return 0
  const feeRate = Number(order.value.fee_rate) || 0
  if (feeRate <= 0) return 0
  return Math.round((order.value.pay_amount - baseAmount.value) * 100) / 100
})

const localeCode = computed(() => {
  const raw = i18n.locale as unknown
  if (typeof raw === 'string') return raw
  if (raw && typeof raw === 'object' && 'value' in raw) {
    return String((raw as { value?: string }).value || '')
  }
  return undefined
})

const isSuccess = computed(() => {
  return isSuccessStatus(order.value?.status)
})

const isPending = computed(() => {
  return isPendingStatus(order.value?.status)
})

const statusTitle = computed(() => {
  if (isSuccess.value) {
    return t('payment.result.success')
  }
  if (isPending.value) {
    return t('payment.result.processing')
  }
  return t('payment.result.failed')
})

function normalizedOrderPaymentType(paymentType: string): string {
  return normalizePaymentMethodForDisplay(paymentType || '') || paymentType || ''
}

function formatGatewayAmount(value: number): string {
  return formatPaymentAmount(value, currency.value, localeCode.value)
}

function setResolvedOrder(nextOrder: ResolvedOrder | null): void {
  order.value = nextOrder
  if (nextOrder && 'currency' in nextOrder && nextOrder.currency) {
    currency.value = normalizePaymentCurrency(nextOrder.currency)
  }
  refreshUserBalanceForSuccessfulOrder(nextOrder)
}

function refreshUserBalanceForSuccessfulOrder(nextOrder: ResolvedOrder | null): void {
  if (
    !nextOrder ||
    userBalanceRefreshStarted ||
    !SETTLED_REFRESH_STATUSES.has(normalizeOrderStatus(nextOrder.status))
  ) {
    return
  }

  userBalanceRefreshStarted = true
  invalidateViewCache('user:dashboard')
  invalidateViewCache('user:billing')
  if (!authStore.isAuthenticated) {
    return
  }
  void authStore.refreshUser({ force: true }).catch(() => {
    // The order result remains authoritative even if refreshing profile data fails.
  })
}

function hasOrderId(nextOrder: ResolvedOrder | null): nextOrder is PaymentOrder {
  return !!nextOrder && 'id' in nextOrder && typeof nextOrder.id === 'number'
}

function hasAmountFields(nextOrder: ResolvedOrder | null): nextOrder is PaymentOrder {
  return !!nextOrder && 'pay_amount' in nextOrder && typeof nextOrder.pay_amount === 'number' && 'amount' in nextOrder && typeof nextOrder.amount === 'number'
}

function hasPaymentType(nextOrder: ResolvedOrder | null): nextOrder is PaymentOrder {
  return !!nextOrder && 'payment_type' in nextOrder && typeof nextOrder.payment_type === 'string' && nextOrder.payment_type.trim() !== ''
}

function normalizeOrderStatus(status: string | null | undefined): string {
  return String(status || '').trim().toUpperCase()
}

function displayOrderStatus(status: string): OrderStatus {
  return normalizeOrderStatus(status) as OrderStatus
}

function isSuccessStatus(status: string | null | undefined): boolean {
  return SUCCESS_STATUSES.has(normalizeOrderStatus(status))
}

function isPendingStatus(status: string | null | undefined): boolean {
  return PENDING_STATUSES.has(normalizeOrderStatus(status))
}

function readRouteQueryString(key: string): string {
  const value = route.query[key]
  if (Array.isArray(value)) {
    const firstNonEmpty = value.find((item): item is string => typeof item === 'string' && item.trim() !== '')
    if (firstNonEmpty !== undefined) {
      return firstNonEmpty
    }
    return typeof value[0] === 'string' ? value[0] : ''
  }
  return typeof value === 'string' ? value : ''
}

function parsePositiveOrderId(raw: string): number {
  const trimmed = raw.trim()
  if (!trimmed) {
    return 0
  }
  const parsed = Number(trimmed)
  return Number.isSafeInteger(parsed) && parsed > 0 ? parsed : 0
}

function serializeRemainingQueryForResumeKey(query: Record<string, unknown>): string {
  const params = new URLSearchParams()
  const keys = Object.keys(query)
    .filter((key) => key !== 'resume_token')
    .sort()
  for (const key of keys) {
    const raw = query[key]
    if (Array.isArray(raw)) {
      for (const item of raw) {
        if (typeof item === 'string') {
          params.append(key, item)
        } else if (item === null) {
          params.append(key, '')
        }
      }
    } else if (typeof raw === 'string') {
      params.append(key, raw)
    } else if (raw === null) {
      params.append(key, '')
    }
  }
  return params.toString()
}

interface ResumeTokenStorageContext {
  routeOrderId: number
  routeOutTradeNo: string
  remainingQueryKey: string
}

function resolveResumeSessionStorageKey(context: ResumeTokenStorageContext): string {
  if (context.routeOrderId > 0 && context.routeOutTradeNo) {
    return `${PAYMENT_RESULT_RESUME_STORAGE_PREFIX}order:${context.routeOrderId}:trade:${encodeURIComponent(context.routeOutTradeNo)}`
  }
  if (context.routeOrderId > 0) {
    return `${PAYMENT_RESULT_RESUME_STORAGE_PREFIX}order:${context.routeOrderId}`
  }
  if (context.routeOutTradeNo) {
    return `${PAYMENT_RESULT_RESUME_STORAGE_PREFIX}trade:${encodeURIComponent(context.routeOutTradeNo)}`
  }
  if (!context.remainingQueryKey) {
    return `${PAYMENT_RESULT_RESUME_STORAGE_PREFIX}token_only`
  }
  return `${PAYMENT_RESULT_RESUME_STORAGE_PREFIX}query:${context.remainingQueryKey}`
}

function stashResumeToken(resumeToken: string, context: ResumeTokenStorageContext): void {
  const trimmed = resumeToken.trim()
  if (!trimmed || typeof window === 'undefined') {
    return
  }
  const storageKey = resolveResumeSessionStorageKey(context)
  try {
    window.sessionStorage.setItem(storageKey, trimmed)
  } catch {
    // Ignore restricted storage environments (e.g. SecurityError / QuotaExceededError).
  }
}

function readStashedResumeToken(context: ResumeTokenStorageContext): string {
  if (typeof window === 'undefined') {
    return ''
  }
  const storageKey = resolveResumeSessionStorageKey(context)
  try {
    return (window.sessionStorage.getItem(storageKey) || '').trim()
  } catch {
    return ''
  }
}

function restoreRecoverySnapshot(context: {
  resumeToken: string
  routeOrderId: number
  routeOutTradeNo: string
}) {
  if (typeof window === 'undefined') {
    return null
  }

  let rawSnapshot: string | null = null
  try {
    rawSnapshot = window.localStorage.getItem(PAYMENT_RECOVERY_STORAGE_KEY)
  } catch {
    return null
  }
  if (!rawSnapshot) {
    return null
  }

  if (context.resumeToken) {
    return readPaymentRecoverySnapshot(rawSnapshot, {
      resumeToken: context.resumeToken,
    })
  }

  if (!context.routeOrderId && !context.routeOutTradeNo) {
    return null
  }

  const restored = readPaymentRecoverySnapshot(rawSnapshot)
  if (!restored) {
    return null
  }

  if (context.routeOrderId > 0 && restored.orderId !== context.routeOrderId) {
    return null
  }

  if (context.routeOutTradeNo && restored.outTradeNo !== context.routeOutTradeNo) {
    return null
  }

  return restored
}

async function resolveOrderFromResumeToken(resumeToken: string): Promise<ResolvedOrder | null> {
  try {
    const result = await paymentAPI.resolveOrderPublicByResumeToken(resumeToken)
    return result.data
  } catch (_err: unknown) {
    return null
  }
}

async function resolveOrderFromOutTradeNo(outTradeNo: string): Promise<ResolvedOrder | null> {
  if (authStore.isAuthenticated) {
    try {
      const result = await paymentAPI.verifyOrder(outTradeNo)
      return result.data
    } catch (_err: unknown) {
      // Fall through to public verification when authenticated verification fails.
    }
  }
  try {
    const result = await paymentAPI.verifyOrderPublic(outTradeNo)
    return result.data
  } catch (_innerErr: unknown) {
    return null
  }
}

function clearStatusRefreshTimer(): void {
  if (statusRefreshTimer !== null) {
    clearTimeout(statusRefreshTimer)
    statusRefreshTimer = null
  }
}

function clearRecoverySnapshot(): void {
  if (typeof window === 'undefined') return
  try {
    clearPaymentRecoverySnapshot(window.localStorage, PAYMENT_RECOVERY_STORAGE_KEY)
  } catch {
    // Ignore restricted storage environments.
  }
}

function clearRecoverySnapshotForTerminalStatus(status: string | null | undefined): void {
  if (!status) return
  if (!isPendingStatus(status)) {
    clearRecoverySnapshot()
  }
}

function scheduleStatusRefresh(refreshOrder: (() => Promise<ResolvedOrder | null>) | null): void {
  clearStatusRefreshTimer()
  if (disposed || !refreshOrder || !isPending.value || refreshAttempts.value >= STATUS_REFRESH_MAX_ATTEMPTS) {
    return
  }

  statusRefreshTimer = setTimeout(async () => {
    if (disposed) return
    refreshAttempts.value += 1
    const refreshedOrder = await refreshOrder()
    if (disposed) return
    if (refreshedOrder) {
      setResolvedOrder(refreshedOrder)
      clearRecoverySnapshotForTerminalStatus(refreshedOrder.status)
    }

    if (!disposed && isPendingStatus(order.value?.status)) {
      scheduleStatusRefresh(refreshOrder)
    }
  }, STATUS_REFRESH_INTERVAL_MS)
}

onMounted(async () => {
  const queryResumeToken = readRouteQueryString('resume_token').trim()
  const routeOrderId = parsePositiveOrderId(readRouteQueryString('order_id'))
  const routeOutTradeNo = readRouteQueryString('out_trade_no').trim()
  let outTradeNo = routeOutTradeNo
  const routeTradeStatus = readRouteQueryString('trade_status')
  const routeMoney = readRouteQueryString('money')
  const routeType = readRouteQueryString('type')
  let orderId = 0
  let resumeTokenLookupFailed = false

  const resumeStorageContext: ResumeTokenStorageContext = {
    routeOrderId,
    routeOutTradeNo,
    remainingQueryKey: serializeRemainingQueryForResumeKey(route.query as Record<string, unknown>),
  }
  if (queryResumeToken) {
    // Stash the signed resume_token in tab-scoped sessionStorage before
    // scrubbing the URL so F5 reloads (including unauthenticated cross-origin
    // returns and token-only URLs) continue using the public resolver without
    // re-exposing resume_token in the address bar.
    stashResumeToken(queryResumeToken, resumeStorageContext)
  }
  const resumeToken = queryResumeToken || readStashedResumeToken(resumeStorageContext)

  // Scrub the signed resume_token from the browser address bar immediately so
  // it does not linger in browser history or leak via outbound Referer headers.
  const hasResumeTokenQuery = Object.prototype.hasOwnProperty.call(route.query, 'resume_token')
  if ((queryResumeToken || hasResumeTokenQuery) && typeof router.replace === 'function') {
    const sanitizedQuery = { ...route.query }
    delete sanitizedQuery.resume_token
    void Promise.resolve(router.replace({ query: sanitizedQuery })).catch(() => {
      // Best-effort URL scrubbing; order resolution continues using the in-memory token.
    })
  }

  const restored = restoreRecoverySnapshot({
    resumeToken,
    routeOrderId,
    routeOutTradeNo: outTradeNo,
  })
  if (restored?.orderId) {
    orderId = restored.orderId
  }
  if (restored?.currency) {
    currency.value = normalizePaymentCurrency(restored.currency)
  }
  if (!outTradeNo && restored?.outTradeNo) {
    outTradeNo = restored.outTradeNo
  }

  if (resumeToken) {
    const resolvedOrder = await resolveOrderFromResumeToken(resumeToken)
    if (resolvedOrder) {
      setResolvedOrder(resolvedOrder)
      if (!orderId) {
        orderId = hasOrderId(resolvedOrder) ? resolvedOrder.id : 0
      }
    } else if (routeOrderId > 0) {
      resumeTokenLookupFailed = true
      orderId = routeOrderId
    } else {
      resumeTokenLookupFailed = true
    }
  } else if (routeOrderId > 0) {
    orderId = routeOrderId
  }

  const hasLegacyFallbackContext = routeTradeStatus.trim() !== ''
  const shouldUsePublicOutTradeNo = outTradeNo !== '' && (hasLegacyFallbackContext || routeOrderId > 0 || orderId > 0)

  if (!order.value && authStore.isAuthenticated && orderId && (!resumeToken || routeOrderId > 0)) {
    try {
      setResolvedOrder(await paymentStore.pollOrderStatus(orderId))
    } catch (_err: unknown) {
      // Order lookup failed, will try legacy fallback below when possible.
    }
  }

  if (!order.value && shouldUsePublicOutTradeNo && (!resumeToken || resumeTokenLookupFailed)) {
    const legacyOrder = await resolveOrderFromOutTradeNo(outTradeNo)
    if (legacyOrder) {
      setResolvedOrder(legacyOrder)
      if (!orderId) {
        orderId = hasOrderId(legacyOrder) ? legacyOrder.id : 0
      }
    }
  }

  if (!order.value && !orderId && outTradeNo && hasLegacyFallbackContext) {
    returnInfo.value = {
      outTradeNo,
      money: routeMoney,
      type: routeType,
      tradeStatus: routeTradeStatus,
    }
  }

  const refreshOrder = async (): Promise<ResolvedOrder | null> => {
    if (resumeToken) {
      const resolvedOrder = await resolveOrderFromResumeToken(resumeToken)
      if (resolvedOrder) {
        return resolvedOrder
      }
    }

    if (authStore.isAuthenticated && orderId) {
      try {
        return await paymentStore.pollOrderStatus(orderId)
      } catch (_err: unknown) {
        // Fall through to legacy public verification when order polling is unavailable.
      }
    }

    if (shouldUsePublicOutTradeNo) {
      return await resolveOrderFromOutTradeNo(outTradeNo)
    }

    return null
  }

  if (disposed) {
    loading.value = false
    return
  }

  if (isPendingStatus(order.value?.status)) {
    scheduleStatusRefresh(refreshOrder)
  } else if (order.value) {
    clearRecoverySnapshotForTerminalStatus(order.value.status)
  } else if (returnInfo.value) {
    clearRecoverySnapshot()
  }
  loading.value = false
})

onBeforeUnmount(() => {
  disposed = true
  clearStatusRefreshTimer()
})
</script>

<style scoped>
/* Stand-alone page (no console layout): the Nuxt UI tokens give the light and the plum dark look. */
.signal-payment-result { display: grid; min-height: 100dvh; place-items: center; padding: 24px 16px; color: var(--ui-text-highlighted); background: var(--ui-bg-muted); letter-spacing: 0; }
.dark .signal-payment-result { background: transparent; }
.signal-payment-result__main { display: grid; width: min(100%, 480px); gap: 16px; }
.signal-payment-result__status { display: grid; justify-items: center; padding-bottom: 4px; text-align: center; }
.signal-payment-result__status-icon { display: grid; width: 56px; height: 56px; place-items: center; margin-bottom: 14px; border-radius: 14px; background: var(--ui-bg); box-shadow: 0 0 0 1px var(--ui-border), var(--app-shadow-card, 0 1px 2px rgba(10, 10, 10, 0.05)); }
.signal-payment-result__status-icon--success { color: var(--ui-success); }
.signal-payment-result__status-icon--pending { color: var(--ui-warning, #b45309); }
.dark .signal-payment-result__status-icon--pending { color: var(--ui-warning); }
.signal-payment-result__status-icon--failed { color: var(--ui-error); }
.signal-payment-result__status h1 { margin: 0; color: var(--ui-text-highlighted); font-size: 22px; font-weight: 600; line-height: 1.3; }
.signal-payment-result__hint { margin: 6px 0 0; color: var(--ui-text-muted); font-size: 13px; line-height: 1.55; }
.signal-payment-result__details { padding: 4px 18px; border-radius: 16px; background: var(--ui-bg); box-shadow: 0 0 0 1px var(--ui-border), var(--app-shadow-card, 0 1px 2px rgba(10, 10, 10, 0.05)); }
.dark .signal-payment-result__details, .dark .signal-payment-result__status-icon { box-shadow: 0 0 0 1px var(--ui-border), var(--app-shadow-card); }
.signal-payment-result__details > div { display: grid; gap: 0; }
.signal-payment-result__details > div > div { display: flex; min-width: 0; align-items: flex-start; justify-content: space-between; gap: 20px; padding: 11px 0; border-bottom: 1px solid var(--ui-border); font-size: 13px; }
.signal-payment-result__details > div > div:last-child { border-bottom: 0; }
.signal-payment-result__details > div > div > span:first-child { flex: 0 0 auto; color: var(--ui-text-muted); }
.signal-payment-result__details > div > div > span:last-child { min-width: 0; overflow-wrap: anywhere; color: var(--ui-text-highlighted); font-variant-numeric: tabular-nums; text-align: right; }
.signal-payment-result__actions { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 8px; }
.signal-payment-result__actions :deep(button:not(:disabled)),
.signal-payment-result__actions :deep(a) {
  transition: transform var(--cb-t-fast, 140ms) var(--cb-ease-press, cubic-bezier(0.3, 0, 0.2, 1));
}
.signal-payment-result__actions :deep(button:not(:disabled):active),
.signal-payment-result__actions :deep(a:active) {
  transform: scale(var(--cb-press, 0.97));
}
@media (max-width: 479px) {
  .signal-payment-result { padding: 16px 12px; }
  .signal-payment-result__status h1 { font-size: 20px; }
  .signal-payment-result__details { padding: 4px 14px; }
  .signal-payment-result__details > div > div { align-items: stretch; flex-direction: column; gap: 4px; }
  .signal-payment-result__details > div > div > span:last-child { text-align: left; }
  .signal-payment-result__actions { grid-template-columns: minmax(0, 1fr); }
}
@media (prefers-reduced-motion: reduce) {
  .signal-payment-result__actions :deep(button:not(:disabled)),
  .signal-payment-result__actions :deep(a) {
    transition: none;
  }
  .signal-payment-result__actions :deep(button:not(:disabled):active),
  .signal-payment-result__actions :deep(a:active) {
    transform: none;
  }
}
</style>
