<template>
  <main class="flex min-h-dvh items-center justify-center bg-muted p-4 dark:bg-(--app-page-bg)">
    <div
      class="w-full max-w-md space-y-4 rounded-lg bg-default p-6 shadow-(--app-shadow-card) ring ring-default"
    >
      <!-- Amount + Order ID -->
      <div v-if="amount" class="text-center">
        <p class="text-3xl font-semibold tabular-nums" :class="methodColorClass">¥{{ amount }}</p>
        <p v-if="orderId" class="mt-1 text-sm tabular-nums wrap-anywhere text-muted">
          {{ t('payment.orders.orderId') }}: {{ orderId }}
        </p>
      </div>

      <!-- Error -->
      <div v-if="error" class="space-y-3">
        <div
          class="rounded-md bg-error/10 p-3 text-sm wrap-anywhere text-error ring ring-inset ring-error/25"
        >
          {{ error }}
        </div>
        <button
          type="button"
          class="inline-flex min-h-11 w-full items-center justify-center rounded-md px-3 text-sm font-medium underline underline-offset-4 transition-transform duration-150 active:scale-[0.97] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary motion-reduce:transition-none motion-reduce:active:scale-100"
          :class="methodColorClass"
          @click="closeWindow"
        >
          {{ t('common.close') }}
        </button>
      </div>

      <!-- Success -->
      <div v-else-if="success" class="space-y-3 py-4 text-center">
        <UIcon name="i-lucide-circle-check" class="mx-auto size-12 text-success" />
        <p class="text-sm text-muted">{{ t('payment.result.success') }}</p>
        <button
          type="button"
          class="inline-flex min-h-11 items-center justify-center rounded-md px-4 text-sm font-medium underline underline-offset-4 transition-transform duration-150 active:scale-[0.97] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary motion-reduce:transition-none motion-reduce:active:scale-100"
          :class="methodColorClass"
          @click="closeWindow"
        >
          {{ t('common.close') }}
        </button>
      </div>

      <!-- Loading / Redirecting -->
      <div v-else class="flex items-center justify-center py-8">
        <div
          class="h-8 w-8 animate-spin rounded-full border-2 border-current border-t-transparent motion-reduce:animate-none"
          :class="methodColorClass"
        />
        <span class="ml-3 text-sm text-muted">{{ hint }}</span>
      </div>
    </div>
  </main>
</template>

<script setup lang="ts">
import { computed, ref, onMounted, onBeforeUnmount } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import { extractI18nErrorMessage } from '@/utils/apiError'
import { isMobileDevice } from '@/utils/device'
import { apiClient } from '@/api/client'

interface StripeWithWechatPay {
  confirmWechatPayPayment(clientSecret: string, options: Record<string, unknown>): Promise<{ error?: { message?: string }; paymentIntent?: { status: string } }>
}

const METHOD_COLOR_CLASSES: Record<string, string> = {
  alipay: 'text-[#0369a1] dark:text-[#38bdf8]',
  wechat_pay: 'text-[#15803d] dark:text-[#4ade80]',
}
const DEFAULT_METHOD_COLOR_CLASS = 'text-[#4f46e5] dark:text-[#818cf8]'
// Reject empty strings, control characters, path traversal, and query/fragment delimiters.
const VALID_ORDER_ID_RE = /^[A-Za-z0-9_-]{1,64}$/

function readSingleQueryParam(value: unknown): string {
  const raw = Array.isArray(value) ? value[0] : value
  return typeof raw === 'string' ? raw.trim() : ''
}

function isValidOrderId(value: string): boolean {
  return VALID_ORDER_ID_RE.test(value)
}

const { t } = useI18n()
const route = useRoute()

const rawOrderId = readSingleQueryParam(route.query.order_id)
const orderId = isValidOrderId(rawOrderId) ? rawOrderId : ''
const method = readSingleQueryParam(route.query.method) || 'alipay'
const amount = readSingleQueryParam(route.query.amount)

const methodColorClass = computed(() => METHOD_COLOR_CLASSES[method] || DEFAULT_METHOD_COLOR_CLASS)

const error = ref('')
const success = ref(false)
const hint = ref(t('payment.stripePopup.redirecting'))

let disposed = false
let pollTimer: ReturnType<typeof setInterval> | null = null
let initTimeoutTimer: ReturnType<typeof setTimeout> | null = null
let closeTimer: ReturnType<typeof setTimeout> | null = null
let pollAbortController: AbortController | null = null
let messageHandler: ((event: MessageEvent) => void) | null = null

function closeWindow() { window.close() }

function clearInitTimeout() {
  if (initTimeoutTimer) {
    clearTimeout(initTimeoutTimer)
    initTimeoutTimer = null
  }
}

function clearCloseTimer() {
  if (closeTimer) {
    clearTimeout(closeTimer)
    closeTimer = null
  }
}

function stopPolling() {
  if (pollTimer) {
    clearInterval(pollTimer)
    pollTimer = null
  }
  if (pollAbortController) {
    pollAbortController.abort()
    pollAbortController = null
  }
}

function scheduleClose() {
  if (disposed) return
  clearCloseTimer()
  closeTimer = setTimeout(() => {
    closeTimer = null
    if (!disposed) {
      closeWindow()
    }
  }, 2000)
}

function removeMessageHandler() {
  if (messageHandler) {
    window.removeEventListener('message', messageHandler)
    messageHandler = null
  }
}

onMounted(() => {
  if (!orderId) {
    error.value = t('payment.stripeMissingParams')
    return
  }

  messageHandler = (event: MessageEvent) => {
    if (disposed) return
    if (event.origin !== window.location.origin) return
    if (event.data?.type !== 'STRIPE_POPUP_INIT') return
    // INIT 已到达，取消兜底超时，避免长时间的扫码支付被误判为超时。
    clearInitTimeout()
    removeMessageHandler()
    void initStripe(event.data.clientSecret, event.data.publishableKey)
  }
  window.addEventListener('message', messageHandler)

  if (window.opener) {
    window.opener.postMessage({ type: 'STRIPE_POPUP_READY' }, window.location.origin)
  }

  // 仅兜底“父窗口始终未发 STRIPE_POPUP_INIT”的场景。
  initTimeoutTimer = setTimeout(() => {
    initTimeoutTimer = null
    if (!disposed && !error.value && !success.value) {
      error.value = t('payment.stripePopup.timeout')
    }
  }, 15000)
})

onBeforeUnmount(() => {
  disposed = true
  stopPolling()
  clearInitTimeout()
  clearCloseTimer()
  removeMessageHandler()
})

async function initStripe(clientSecret: string, publishableKey: string) {
  if (disposed) return
  if (!orderId || !clientSecret || !publishableKey) {
    error.value = t('payment.stripeMissingParams')
    return
  }
  try {
    const { loadStripe } = await import('@stripe/stripe-js/pure')
    if (disposed) return
    const stripe = await loadStripe(publishableKey)
    if (disposed) return
    if (!stripe) { error.value = t('payment.stripeLoadFailed'); return }

    const returnUrl = window.location.origin + '/payment/result?order_id=' + encodeURIComponent(orderId) + '&status=success'

    if (method === 'alipay') {
      // Alipay: redirect this popup to Alipay payment page
      const { error: err } = await stripe.confirmAlipayPayment(clientSecret, { return_url: returnUrl })
      if (disposed) return
      if (err) error.value = err.message || t('payment.result.failed')
    } else if (method === 'wechat_pay') {
      // WeChat: Stripe shows its built-in QR dialog, user scans, promise resolves
      hint.value = t('payment.stripePopup.loadingQr')
      const result = await (stripe as unknown as StripeWithWechatPay).confirmWechatPayPayment(clientSecret, {
        payment_method_options: { wechat_pay: { client: isMobileDevice() ? 'mobile_web' : 'web' } },
      })
      if (disposed) return
      if (result.error) {
        error.value = result.error.message || t('payment.result.failed')
      } else if (result.paymentIntent?.status === 'succeeded') {
        success.value = true
        scheduleClose()
      } else {
        // Payment not completed (user closed QR dialog)
        startPolling()
      }
    }
  } catch (err: unknown) {
    if (disposed) return
    error.value = extractI18nErrorMessage(err, t, 'payment.errors', t('payment.stripeLoadFailed'))
  }
}

function isTerminalPollError(err: unknown): boolean {
  if (!err || typeof err !== 'object') return false
  const obj = err as {
    name?: unknown
    code?: unknown
    status?: unknown
    response?: { status?: unknown }
  }
  const code = typeof obj.code === 'string' ? obj.code : ''
  const name = typeof obj.name === 'string' ? obj.name : ''
  if (code === 'ERR_CANCELED' || name === 'CanceledError' || name === 'AbortError') {
    return false
  }
  if (code === 'TOKEN_REFRESH_UNAVAILABLE') {
    return false
  }
  if (code === 'TOKEN_REFRESH_FAILED' || code === 'AUTH_SESSION_CHANGED') {
    return true
  }
  const status =
    typeof obj.status === 'number'
      ? obj.status
      : typeof obj.response?.status === 'number'
        ? obj.response.status
        : 0
  if (status === 0 || status >= 500) {
    return false
  }
  return status === 400 || status === 401 || status === 403 || status === 404
}

function startPolling() {
  if (disposed || !orderId) return
  stopPolling()
  const encodedOrderId = encodeURIComponent(orderId)
  let inFlight = false
  pollTimer = setInterval(async () => {
    // 防重入：接口响应慢于轮询间隔时避免并发重叠请求。
    if (disposed || inFlight) return
    inFlight = true
    const controller = new AbortController()
    pollAbortController = controller
    try {
      // Use apiClient so 401 responses automatically trigger token refresh and retry.
      const res = await apiClient.get<{ status?: string }>(`/payment/orders/${encodedOrderId}`, {
        signal: controller.signal,
      })
      if (disposed) return
      const status = res.data?.status
      if (status === 'COMPLETED' || status === 'PAID') {
        stopPolling()
        success.value = true
        scheduleClose()
      }
    } catch (err: unknown) {
      if (disposed) return
      if (isTerminalPollError(err)) {
        stopPolling()
        error.value = extractI18nErrorMessage(err, t, 'payment.errors', t('payment.result.failed'))
      }
    } finally {
      if (pollAbortController === controller) {
        pollAbortController = null
      }
      inFlight = false
    }
  }, 3000)
}
</script>
