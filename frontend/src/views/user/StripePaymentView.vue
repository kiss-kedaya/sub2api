<template>
  <component :is="isPopup ? 'div' : AppLayout" :class="isPopup ? 'min-h-dvh bg-muted dark:bg-(--app-page-bg)' : ''">
    <div class="mx-auto max-w-lg space-y-6 py-8" :class="isPopup ? 'px-4' : ''">
      <UserPageHeader v-if="!isPopup" flush :title="t('nav.buySubscription')" />
      <div v-if="loading" class="flex items-center justify-center py-20">
        <UIcon name="i-lucide-loader-circle" class="size-8 animate-spin text-muted motion-reduce:animate-none" />
      </div>
      <div v-else-if="initError" class="rounded-lg bg-default p-8 text-center shadow-(--app-shadow-card) ring ring-default">
        <div class="mx-auto mb-4 flex size-14 items-center justify-center rounded-lg bg-error/10">
          <UIcon name="i-lucide-circle-alert" class="size-7 text-error" />
        </div>
        <h2 class="text-base font-semibold text-highlighted">{{ t('payment.stripeLoadFailed') }}</h2>
        <p class="mt-2 wrap-anywhere text-sm text-muted">{{ initError }}</p>
        <button type="button" class="btn btn-primary mt-6 min-h-11 transition-[transform,color,background-color,border-color] duration-150 ease-[var(--ease-out)] active:scale-[0.97] motion-reduce:transition-none motion-reduce:active:scale-100 sm:min-h-0" @click="router.push('/purchase')">{{ t('payment.result.backToRecharge') }}</button>
      </div>
      <template v-else>
        <!-- 金额头部 -->
        <div v-if="order" class="overflow-hidden rounded-lg bg-default shadow-(--app-shadow-card) ring ring-default">
          <div class="px-6 py-6 text-center">
            <p class="text-sm font-medium text-muted">{{ t('payment.actualPay') }}</p>
            <p class="mt-1 text-3xl font-semibold tabular-nums text-highlighted">{{ formatGatewayAmount(order.pay_amount) }}</p>
          </div>
        </div>

        <!-- 微信二维码展示 -->
        <template v-if="wechatQrUrl">
          <div class="rounded-lg bg-default p-6 shadow-(--app-shadow-card) ring ring-default">
            <div class="flex flex-col items-center space-y-4">
              <p class="text-base font-semibold text-highlighted">{{ t('payment.qr.scanWxpay') }}</p>
              <div class="relative rounded-lg border-2 border-[#2BB741] bg-green-50 p-4 dark:border-[#2BB741]/70 dark:bg-green-950/20">
                <img :src="wechatQrUrl" :alt="t('payment.qr.wxpayAlt')" class="h-56 w-56 rounded-sm" />
                <div class="pointer-events-none absolute inset-0 flex items-center justify-center">
                  <span class="rounded-full bg-[#2BB741] p-2 shadow-sm ring-2 ring-white">
                    <svg class="h-5 w-5 text-white" viewBox="0 0 24 24" fill="currentColor"><path d="M8.691 2.188C3.891 2.188 0 5.476 0 9.53c0 2.212 1.17 4.203 3.002 5.55a.59.59 0 0 1 .213.665l-.39 1.48c-.019.07-.048.141-.048.213 0 .163.13.295.29.295a.326.326 0 0 0 .167-.054l1.903-1.114a.864.864 0 0 1 .717-.098 10.16 10.16 0 0 0 2.837.403c.276 0 .543-.027.811-.05-.857-2.578.157-4.972 1.932-6.446 1.703-1.415 3.882-1.98 5.853-1.838-.576-3.583-4.196-6.348-8.596-6.348zM5.785 5.991c.642 0 1.162.529 1.162 1.18a1.17 1.17 0 0 1-1.162 1.178A1.17 1.17 0 0 1 4.623 7.17c0-.651.52-1.18 1.162-1.18zm5.813 0c.642 0 1.162.529 1.162 1.18a1.17 1.17 0 0 1-1.162 1.178 1.17 1.17 0 0 1-1.162-1.178c0-.651.52-1.18 1.162-1.18zm3.636 4.35c-2.084 0-3.993.672-5.363 1.844-1.188.982-2.004 2.308-2.004 3.862 0 1.207.546 2.355 1.483 3.285.114.113.238.213.358.321l-.105.42c-.021.084-.042.17-.042.253 0 .168.126.258.282.258.065 0 .126-.025.18-.058l1.27-.765a.69.69 0 0 1 .58-.086c.96.282 1.99.437 3.043.437 2.633 0 5.03-.972 6.4-2.5.782-.87 1.258-1.901 1.258-3.006 0-3.328-3.325-6.006-7.34-6.006zm-3.21 3.09c.52 0 .94.429.94.957a.949.949 0 0 1-.94.955.949.949 0 0 1-.94-.955c0-.528.42-.957.94-.957zm4.739 0c.52 0 .94.429.94.957a.949.949 0 0 1-.94.955.949.949 0 0 1-.94-.955c0-.528.42-.957.94-.957z"/></svg>
                  </span>
                </div>
              </div>
              <p class="text-center text-sm text-muted">{{ t('payment.qr.scanWxpayHint') }}</p>
            </div>
          </div>
          <div class="rounded-lg bg-default p-4 text-center shadow-(--app-shadow-card) ring ring-default">
            <p class="text-sm text-muted">{{ t('payment.qr.waitingPayment') }}</p>
          </div>
        </template>

        <!-- 支付宝跳转状态 -->
        <template v-else-if="redirecting">
          <div class="rounded-lg bg-default p-6 shadow-(--app-shadow-card) ring ring-default">
            <div class="flex flex-col items-center space-y-4 py-4">
              <div class="h-10 w-10 animate-spin rounded-full border-4 border-[#00AEEF] border-t-transparent motion-reduce:animate-none"></div>
              <p class="text-sm text-muted">{{ t('payment.qr.payInNewWindowHint') }}</p>
            </div>
          </div>
        </template>

        <!-- 成功状态 -->
        <template v-else-if="stripeSuccess">
          <div class="rounded-lg bg-default p-6 text-center shadow-(--app-shadow-card) ring ring-default">
            <div class="flex flex-col items-center gap-3 py-4">
              <div class="flex size-14 items-center justify-center rounded-lg bg-success/10">
                <UIcon name="i-lucide-check" class="size-7 text-success" />
              </div>
              <p class="text-base font-semibold text-highlighted">{{ t('payment.result.success') }}</p>
              <p class="text-sm text-muted">{{ t('payment.stripeSuccessProcessing') }}</p>
            </div>
          </div>
        </template>

        <!-- 无指定方式或未知方式时展示完整 Payment Element -->
        <template v-else-if="showPaymentElement">
          <div class="rounded-lg bg-default p-6 shadow-(--app-shadow-card) ring ring-default">
            <div id="stripe-payment-element" class="min-h-[200px]"></div>
            <p v-if="stripeError" class="mt-4 wrap-anywhere text-sm text-error">{{ stripeError }}</p>
            <button type="button" class="btn btn-stripe mt-6 w-full py-3 text-base transition-[transform,color,background-color,border-color] duration-150 ease-[var(--ease-out)] active:scale-[0.97] motion-reduce:transition-none motion-reduce:active:scale-100" :disabled="stripeSubmitting || !stripeReady" @click="handleGenericPay">
              <span v-if="stripeSubmitting" class="flex items-center justify-center gap-2">
                <span class="h-4 w-4 animate-spin rounded-full border-2 border-white border-t-transparent motion-reduce:animate-none"></span>
                {{ t('common.processing') }}
              </span>
              <span v-else>{{ t('payment.stripePay') }}</span>
            </button>
          </div>
          <div class="text-center">
            <button type="button" class="btn btn-secondary min-h-11 transition-[transform,color,background-color,border-color] duration-150 ease-[var(--ease-out)] active:scale-[0.97] motion-reduce:transition-none motion-reduce:active:scale-100 sm:min-h-0" @click="router.push('/purchase')">{{ t('payment.result.backToRecharge') }}</button>
          </div>
        </template>

        <!-- 错误状态 -->
        <div v-if="stripeError && !showPaymentElement" class="rounded-lg bg-default p-4 shadow-(--app-shadow-card) ring ring-default">
          <p class="wrap-anywhere text-sm text-error">{{ stripeError }}</p>
          <button type="button" class="btn btn-secondary mt-3 min-h-11 w-full transition-[transform,color,background-color,border-color] duration-150 ease-[var(--ease-out)] active:scale-[0.97] motion-reduce:transition-none motion-reduce:active:scale-100 sm:min-h-0" @click="router.push('/purchase')">{{ t('payment.result.backToRecharge') }}</button>
        </div>
      </template>
    </div>
  </component>
</template>

<script setup lang="ts">
import { ref, computed, nextTick, onMounted, onBeforeUnmount } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { usePaymentStore } from '@/stores/payment'
import { paymentAPI } from '@/api/payment'
import { extractI18nErrorMessage } from '@/utils/apiError'
import { isMobileDevice } from '@/utils/device'
import { formatPaymentAmount, normalizePaymentCurrency } from '@/components/payment/currency'
import { PAYMENT_RECOVERY_STORAGE_KEY, readPaymentRecoverySnapshot } from '@/components/payment/paymentFlow'
import type { PaymentOrder } from '@/types/payment'
import type { Stripe, StripeElements } from '@stripe/stripe-js'
import AppLayout from '@/components/layout/AppLayout.vue'
import UserPageHeader from '@/components/user/UserPageHeader.vue'

const i18n = useI18n()
const { t } = i18n
const route = useRoute()
const router = useRouter()
const paymentStore = usePaymentStore()

// 弹窗模式：指定支付宝或微信方式时跳过 AppLayout
const isPopup = computed(() => !!route.query.method)

const loading = ref(true)
const initError = ref('')
const stripeError = ref('')
const stripeSubmitting = ref(false)
const stripeSuccess = ref(false)
const stripeReady = ref(false)
const order = ref<PaymentOrder | null>(null)
const currency = ref('CNY')
const wechatQrUrl = ref('')
const redirecting = ref(false)
const showPaymentElement = ref(false)

let disposed = false
let resolvedOrderId = 0
let stripeInstance: Stripe | null = null
let elementsInstance: StripeElements | null = null
let redirectTimer: ReturnType<typeof setTimeout> | null = null

function parsePositiveOrderId(value: unknown): number {
  const raw = Array.isArray(value) ? value[0] : value
  const str = typeof raw === 'string' ? raw.trim() : typeof raw === 'number' ? String(raw) : ''
  if (!/^[1-9]\d{0,18}$/.test(str)) return 0
  const parsed = Number(str)
  return Number.isSafeInteger(parsed) && parsed > 0 ? parsed : 0
}

onMounted(async () => {
  const orderId = parsePositiveOrderId(route.query.order_id)
  const clientSecret = String(route.query.client_secret || '')
  const method = String(route.query.method || '')
  const resumeToken = typeof route.query.resume_token === 'string' ? route.query.resume_token : undefined

  if (!orderId || !clientSecret) {
    loading.value = false
    initError.value = t('payment.stripeMissingParams')
    return
  }
  resolvedOrderId = orderId

  try {
    if (typeof window !== 'undefined') {
      const restored = readPaymentRecoverySnapshot(
        window.localStorage.getItem(PAYMENT_RECOVERY_STORAGE_KEY),
        { resumeToken },
      )
      if (restored?.orderId === orderId) {
        currency.value = normalizePaymentCurrency(restored.currency)
      }
    }
    const res = await paymentAPI.getOrder(orderId)
    if (disposed) return
    order.value = res.data
    if (res.data.currency) {
      currency.value = normalizePaymentCurrency(res.data.currency)
    }

    await paymentStore.fetchConfig()
    if (disposed) return
    const publishableKey = paymentStore.config?.stripe_publishable_key
    if (!publishableKey) { initError.value = t('payment.stripeNotConfigured'); return }

    const { loadStripe } = await import('@stripe/stripe-js/pure')
    if (disposed) return
    const stripe = await loadStripe(publishableKey)
    if (disposed) return
    if (!stripe) { initError.value = t('payment.stripeLoadFailed'); return }

    stripeInstance = stripe
    loading.value = false

    // 指定方式直接确认，无需渲染完整 Payment Element
    if (method === 'alipay') {
      await confirmAlipay(stripe, clientSecret, orderId)
    } else if (method === 'wechat_pay') {
      await confirmWechatPay(stripe, clientSecret)
    } else {
      // 未指定方式时渲染完整 Payment Element
      showPaymentElement.value = true
      await nextTick()
      if (disposed) return
      mountPaymentElement(stripe, clientSecret)
    }
  } catch (err: unknown) {
    if (disposed) return
    initError.value = extractI18nErrorMessage(err, t, 'payment.errors', t('payment.stripeLoadFailed'))
  } finally {
    if (!disposed) {
      loading.value = false
    }
  }
})

const localeCode = computed(() => {
  const raw = i18n.locale as unknown
  if (typeof raw === 'string') return raw
  if (raw && typeof raw === 'object' && 'value' in raw) {
    return String((raw as { value?: string }).value || '')
  }
  return undefined
})

function formatGatewayAmount(value: number): string {
  return formatPaymentAmount(value, currency.value, localeCode.value)
}

async function confirmAlipay(stripe: Stripe, clientSecret: string, orderId: number) {
  if (disposed) return
  redirecting.value = true
  const returnUrl = window.location.origin + '/payment/result?order_id=' + encodeURIComponent(String(orderId)) + '&status=success'
  const { error } = await stripe.confirmAlipayPayment(clientSecret, { return_url: returnUrl })
  if (disposed) return
  if (error) {
    redirecting.value = false
    stripeError.value = error.message || t('payment.result.failed')
  }
  // 无错误时 Stripe 会自动跳转
}

async function confirmWechatPay(stripe: Stripe, clientSecret: string) {
  if (disposed) return
  const { paymentIntent, error } = await (stripe as Stripe & {
    confirmWechatPayPayment: (cs: string, opts: Record<string, unknown>) => Promise<{ paymentIntent?: { status: string; next_action?: { wechat_pay_display_qr_code?: { image_data_url?: string } } }; error?: { message?: string } }>
  }).confirmWechatPayPayment(clientSecret, {
    payment_method_options: { wechat_pay: { client: isMobileDevice() ? 'mobile_web' : 'web' } },
  })
  if (disposed) return

  if (error) {
    stripeError.value = error.message || t('payment.result.failed')
    return
  }

  // 从 next_action 中提取二维码
  const qrData = paymentIntent?.next_action?.wechat_pay_display_qr_code?.image_data_url
  if (qrData) {
    wechatQrUrl.value = qrData
    // 轮询支付完成状态
    startPolling()
  } else if (paymentIntent?.status === 'succeeded') {
    stripeSuccess.value = true
    scheduleClose()
  } else {
    stripeError.value = t('payment.result.failed')
  }
}

function mountPaymentElement(stripe: Stripe, clientSecret: string) {
  const isDark = document.documentElement.classList.contains('dark')
  const elements = stripe.elements({
    clientSecret,
    appearance: { theme: isDark ? 'night' : 'stripe', variables: { borderRadius: '8px' } },
  })
  elementsInstance = elements
  const paymentElement = elements.create('payment', {
    layout: 'tabs',
    paymentMethodOrder: ['alipay', 'wechat_pay', 'card', 'link'],
  } as Record<string, unknown>)
  paymentElement.mount('#stripe-payment-element')
  paymentElement.on('ready', () => { stripeReady.value = true })
}

async function handleGenericPay() {
  if (disposed || !stripeInstance || !elementsInstance || stripeSubmitting.value || !resolvedOrderId) return
  stripeSubmitting.value = true
  stripeError.value = ''
  try {
    const { error } = await stripeInstance.confirmPayment({
      elements: elementsInstance,
      confirmParams: {
        return_url: window.location.origin + '/payment/result?order_id=' + encodeURIComponent(String(resolvedOrderId)) + '&status=success',
      },
      redirect: 'if_required',
    })
    if (disposed) return
    if (error) {
      stripeError.value = error.message || t('payment.result.failed')
    } else {
      stripeSuccess.value = true
      scheduleClose()
    }
  } catch (err: unknown) {
    if (disposed) return
    stripeError.value = extractI18nErrorMessage(err, t, 'payment.errors', t('payment.result.failed'))
  } finally {
    if (!disposed) {
      stripeSubmitting.value = false
    }
  }
}

let pollTimer: ReturnType<typeof setInterval> | null = null

function stopPolling() {
  if (pollTimer) {
    clearInterval(pollTimer)
    pollTimer = null
  }
}

function startPolling() {
  const orderId = resolvedOrderId || parsePositiveOrderId(route.query.order_id)
  if (disposed || !orderId) return
  stopPolling()
  let pollInFlight = false
  pollTimer = setInterval(async () => {
    if (disposed || pollInFlight) return
    pollInFlight = true
    try {
      const o = await paymentStore.pollOrderStatus(orderId)
      if (disposed || !o || !pollTimer) return
      if (o.status === 'COMPLETED' || o.status === 'PAID') {
        stopPolling()
        stripeSuccess.value = true
        wechatQrUrl.value = ''
        scheduleClose()
      }
    } finally {
      pollInFlight = false
    }
  }, 3000)
}

function scheduleClose() {
  if (disposed) return
  if (redirectTimer) {
    clearTimeout(redirectTimer)
    redirectTimer = null
  }
  if (window.opener) {
    redirectTimer = setTimeout(() => {
      redirectTimer = null
      if (!disposed) window.close()
    }, 2000)
  } else {
    const targetOrderId = String(resolvedOrderId || '')
    redirectTimer = setTimeout(() => {
      redirectTimer = null
      if (!disposed) {
        void router.push({ path: '/payment/result', query: { order_id: targetOrderId, status: 'success' } })
      }
    }, 2000)
  }
}

onBeforeUnmount(() => {
  disposed = true
  if (redirectTimer) {
    clearTimeout(redirectTimer)
    redirectTimer = null
  }
  stopPolling()
})
</script>
