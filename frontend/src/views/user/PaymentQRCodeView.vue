<template>
  <AppLayout>
    <div class="signal-payment-qr">
      <UserPageHeader flush :title="qrUrl ? scanTitle : t('payment.qr.payInNewWindow')" />
      <section class="signal-payment-qr__panel rounded-lg">
        <div v-if="qrUrl" class="signal-payment-qr__code rounded-lg">
          <canvas ref="qrCanvas"></canvas>
        </div>
        <!-- Scan prompt for QR code -->
        <p v-if="qrUrl && !expired && scanHint" class="signal-payment-qr__hint">
          {{ scanHint }}
        </p>
        <div v-if="expired" class="signal-payment-qr__status signal-payment-qr__status--expired">
          <UIcon name="i-lucide-circle-alert" class="size-6" />
          <p>{{ t('payment.qr.expired') }}</p>
          <UButton size="lg" class="mt-2 min-h-11 sm:min-h-0" @click="router.push('/purchase')">{{ t('payment.result.backToRecharge') }}</UButton>
        </div>
        <div v-else class="signal-payment-qr__status">
          <span>{{ qrUrl ? t('payment.qr.expiresIn') : t('payment.qr.payInNewWindowHint') }}</span>
          <strong>{{ countdownDisplay }}</strong>
          <p>{{ t('payment.qr.waitingPayment') }}</p>
        </div>
        <div v-if="!expired" class="signal-payment-qr__actions">
          <UButton v-if="payUrl && !qrUrl" :href="payUrl" target="_blank" rel="noopener noreferrer" size="xl" block icon="i-lucide-external-link">
            {{ t('payment.qr.openPayWindow') }}
          </UButton>
          <!-- Cancel button -->
          <UButton v-if="orderId" color="neutral" variant="outline" size="xl" block :disabled="cancelling" @click="handleCancel">
            {{ cancelling ? t('common.processing') : t('payment.qr.cancelOrder') }}
          </UButton>
        </div>
      </section>
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { ref, computed, onMounted, onUnmounted, watch, nextTick } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import AppLayout from '@/components/layout/AppLayout.vue'
import UserPageHeader from '@/components/user/UserPageHeader.vue'
import { usePaymentStore } from '@/stores/payment'
import { paymentAPI } from '@/api/payment'
import { extractI18nErrorMessage } from '@/utils/apiError'
import { useAppStore } from '@/stores'
import { isBuiltInAlipayMethod, isBuiltInWxpayMethod } from '@/components/payment/providerConfig'
import { PAYMENT_RECOVERY_STORAGE_KEY, readPaymentRecoverySnapshot } from '@/components/payment/paymentFlow'
import QRCode from 'qrcode'
import alipayIcon from '@/assets/icons/alipay.svg'
import wxpayIcon from '@/assets/icons/wxpay.svg'

const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const paymentStore = usePaymentStore()
const appStore = useAppStore()

const qrCanvas = ref<HTMLCanvasElement | null>(null)
const qrUrl = ref('')
const payUrl = ref('')
const orderId = ref(0)
const remainingSeconds = ref(0)
const expired = ref(false)
const cancelling = ref(false)
const paymentType = ref('')

let pollTimer: ReturnType<typeof setInterval> | null = null
let countdownTimer: ReturnType<typeof setInterval> | null = null

const countdownDisplay = computed(() => {
  const m = Math.floor(remainingSeconds.value / 60)
  const s = remainingSeconds.value % 60
  return m.toString().padStart(2, '0') + ':' + s.toString().padStart(2, '0')
})

const isAlipay = computed(() => isBuiltInAlipayMethod(paymentType.value))
const isWxpay = computed(() => isBuiltInWxpayMethod(paymentType.value))

const scanTitle = computed(() => {
  if (isAlipay.value) return t('payment.qr.scanAlipay')
  if (isWxpay.value) return t('payment.qr.scanWxpay')
  return t('payment.qr.scanToPay')
})

const scanHint = computed(() => {
  if (isAlipay.value) return t('payment.qr.scanAlipayHint')
  if (isWxpay.value) return t('payment.qr.scanWxpayHint')
  return ''
})

function getLogoForType(): string | null {
  if (isAlipay.value) return alipayIcon
  if (isWxpay.value) return wxpayIcon
  return null
}

async function renderQR() {
  await nextTick()
  if (!qrCanvas.value || !qrUrl.value) return

  // Use medium error correction to support logo overlay while keeping QR code scannable
  const logoSrc = getLogoForType()
  await QRCode.toCanvas(qrCanvas.value, qrUrl.value, {
    width: 256,
    margin: 2,
    errorCorrectionLevel: logoSrc ? 'M' : 'L',
  })

  if (!logoSrc) return

  // Draw logo in center of QR code
  const canvas = qrCanvas.value
  const ctx = canvas.getContext('2d')
  if (!ctx) return

  const img = new Image()
  img.src = logoSrc
  img.onload = () => {
    const logoSize = 48
    const x = (canvas.width - logoSize) / 2
    const y = (canvas.height - logoSize) / 2
    // White background with rounded corners
    const pad = 5
    ctx.fillStyle = '#FFFFFF'
    ctx.beginPath()
    const r = 6
    ctx.moveTo(x - pad + r, y - pad)
    ctx.arcTo(x + logoSize + pad, y - pad, x + logoSize + pad, y + logoSize + pad, r)
    ctx.arcTo(x + logoSize + pad, y + logoSize + pad, x - pad, y + logoSize + pad, r)
    ctx.arcTo(x - pad, y + logoSize + pad, x - pad, y - pad, r)
    ctx.arcTo(x - pad, y - pad, x + logoSize + pad, y - pad, r)
    ctx.fill()
    // Draw logo
    ctx.drawImage(img, x, y, logoSize, logoSize)
  }
}

let pollInFlight = false
async function pollStatus() {
  if (!orderId.value) return
  // 防重入：接口响应慢于 3 秒轮询间隔时避免并发重叠请求与重复跳转。
  if (pollInFlight) return
  pollInFlight = true
  try {
    const order = await paymentStore.pollOrderStatus(orderId.value)
    if (!order) return
    // 定时器已被 cleanup 清除时不再执行终态跳转（响应可能在 cleanup 后才回来）。
    if (!pollTimer) return
    if (order.status === 'COMPLETED' || order.status === 'PAID') {
      cleanup()
      router.push({ path: '/payment/result', query: { order_id: String(orderId.value), status: 'success' } })
    } else if (order.status === 'EXPIRED' || order.status === 'CANCELLED' || order.status === 'FAILED') {
      cleanup()
      expired.value = true
    }
  } finally {
    pollInFlight = false
  }
}

function startCountdown(seconds: number) {
  remainingSeconds.value = Math.max(0, seconds)
  if (remainingSeconds.value <= 0) {
    expired.value = true
    return
  }
  countdownTimer = setInterval(() => {
    remainingSeconds.value--
    if (remainingSeconds.value <= 0) {
      expired.value = true
      cleanup()
    }
  }, 1000)
}

async function handleCancel() {
  if (!orderId.value || cancelling.value) return
  cancelling.value = true
  try {
    await paymentAPI.cancelOrder(orderId.value)
    cleanup()
    router.push('/purchase')
  } catch (err: unknown) {
    appStore.showError(extractI18nErrorMessage(err, t, 'payment.errors', t('common.error')))
  } finally {
    cancelling.value = false
  }
}

function cleanup() {
  if (pollTimer) { clearInterval(pollTimer); pollTimer = null }
  if (countdownTimer) { clearInterval(countdownTimer); countdownTimer = null }
}

watch(qrUrl, () => renderQR())

function readRouteQueryString(key: string): string {
  const value = route.query[key]
  if (Array.isArray(value)) {
    return typeof value[0] === 'string' ? value[0] : ''
  }
  return typeof value === 'string' ? value : ''
}

function hasUnsafeUrlChar(value: string): boolean {
  for (let i = 0; i < value.length; i += 1) {
    const code = value.charCodeAt(i)
    if (code <= 0x1f || code === 0x7f || code === 0x5c) {
      return true
    }
  }
  return false
}

function parseSafeExternalOrSameOriginPayUrl(raw: string): URL | null {
  const trimmed = raw.trim()
  if (!trimmed || hasUnsafeUrlChar(trimmed)) {
    return null
  }
  if (typeof window === 'undefined') {
    return null
  }
  try {
    if (trimmed.startsWith('/')) {
      if (trimmed.startsWith('//')) {
        return null
      }
      const resolved = new URL(trimmed, window.location.origin)
      if (resolved.origin !== window.location.origin || resolved.username || resolved.password) {
        return null
      }
      return resolved
    }
    if (!/^https?:\/\//i.test(trimmed)) {
      return null
    }
    const parsed = new URL(trimmed)
    if ((parsed.protocol !== 'https:' && parsed.protocol !== 'http:') || parsed.username || parsed.password) {
      return null
    }
    return parsed
  } catch {
    return null
  }
}

function readTrustedRecoverySnapshotForOrder(currentOrderId: number) {
  if (typeof window === 'undefined' || currentOrderId <= 0) {
    return null
  }
  let rawSnapshot: string | null = null
  try {
    rawSnapshot = window.localStorage.getItem(PAYMENT_RECOVERY_STORAGE_KEY)
  } catch {
    return null
  }
  const snapshot = readPaymentRecoverySnapshot(rawSnapshot)
  if (!snapshot || snapshot.orderId !== currentOrderId) {
    return null
  }
  return snapshot
}

function resolveSafeQrUrl(rawQr: string, currentOrderId: number): string {
  const trimmed = rawQr.trim()
  if (!trimmed || hasUnsafeUrlChar(trimmed)) {
    return ''
  }
  // Bind QR payloads strictly to the active local checkout recovery snapshot
  // for this order so attacker-crafted query parameters cannot render phishing
  // payment QR codes under our UI.
  const snapshot = readTrustedRecoverySnapshotForOrder(currentOrderId)
  if (!snapshot) {
    return ''
  }
  const expectedQr = snapshot.qrCode.trim()
  const expectedPayUrl = snapshot.payUrl.trim()
  if ((expectedQr && expectedQr === trimmed) || (expectedPayUrl && expectedPayUrl === trimmed)) {
    return trimmed
  }
  return ''
}

function resolveSafePayUrl(rawPayUrl: string, currentOrderId: number): string {
  const parsed = parseSafeExternalOrSameOriginPayUrl(rawPayUrl)
  if (!parsed || typeof window === 'undefined') {
    return ''
  }

  // Same-origin internal payment pages (e.g. /payment/stripe, /payment/airwallex) are safe.
  if (parsed.origin === window.location.origin && parsed.pathname.startsWith('/payment/')) {
    return parsed.toString()
  }

  // External payment gateway URLs must use HTTPS and match the active local
  // checkout recovery snapshot for this order so crafted query strings cannot
  // turn /payment/qrcode into an open redirect or phishing launcher.
  if (parsed.protocol !== 'https:' || currentOrderId <= 0) {
    return ''
  }
  const snapshot = readTrustedRecoverySnapshotForOrder(currentOrderId)
  if (!snapshot || !snapshot.payUrl) {
    return ''
  }
  const snapshotUrl = parseSafeExternalOrSameOriginPayUrl(snapshot.payUrl)
  if (!snapshotUrl || snapshotUrl.protocol !== 'https:') {
    return ''
  }
  return snapshotUrl.toString() === parsed.toString() ? parsed.toString() : ''
}

function parsePositiveOrderId(raw: string): number {
  const trimmed = raw.trim()
  if (!trimmed) {
    return 0
  }
  const parsed = Number(trimmed)
  return Number.isSafeInteger(parsed) && parsed > 0 ? parsed : 0
}

onMounted(() => {
  orderId.value = parsePositiveOrderId(readRouteQueryString('order_id'))
  qrUrl.value = resolveSafeQrUrl(readRouteQueryString('qr'), orderId.value)
  payUrl.value = resolveSafePayUrl(readRouteQueryString('pay_url'), orderId.value)
  paymentType.value = readRouteQueryString('payment_type')

  // Calculate countdown from expiresAt
  const expiresAtStr = readRouteQueryString('expires_at')
  let seconds = 30 * 60 // fallback: 30 minutes
  if (expiresAtStr) {
    const expiresAt = new Date(expiresAtStr)
    const now = new Date()
    seconds = Math.floor((expiresAt.getTime() - now.getTime()) / 1000)
  }
  startCountdown(seconds)
  pollTimer = setInterval(pollStatus, 3000)
  renderQR()
})

onUnmounted(() => cleanup())
</script>

<style scoped>
.signal-payment-qr { display: grid; width: min(100%, 480px); gap: 16px; margin-inline: auto; padding-block: 8px 24px; color: var(--ui-text-highlighted); letter-spacing: 0; }
.signal-payment-qr__panel { display: grid; gap: 16px; padding: 20px; border-radius: 16px; background: var(--ui-bg); box-shadow: 0 0 0 1px var(--ui-border), var(--app-shadow-card, 0 1px 2px rgba(10, 10, 10, 0.05)); }
.dark .signal-payment-qr__panel { box-shadow: 0 0 0 1px var(--ui-border), var(--app-shadow-card); }
.signal-payment-qr__code { display: grid; place-items: center; width: fit-content; max-width: 100%; margin-inline: auto; padding: 12px; border: 1px solid var(--ui-border); border-radius: 12px; background: #ffffff; }
.signal-payment-qr__code canvas { display: block; max-width: 100%; height: auto !important; }
.signal-payment-qr__hint { margin: 0; color: var(--ui-text-muted); font-size: 13px; line-height: 1.55; overflow-wrap: anywhere; text-align: center; }
.signal-payment-qr__status { display: grid; gap: 4px; padding: 14px 0; border-block: 1px solid var(--ui-border); overflow-wrap: anywhere; text-align: center; }
.signal-payment-qr__status span, .signal-payment-qr__status p { margin: 0; color: var(--ui-text-muted); font-size: 12px; }
.signal-payment-qr__status strong { color: var(--ui-text-highlighted); font-size: 30px; font-weight: 600; font-variant-numeric: tabular-nums; line-height: 1.2; }
.signal-payment-qr__status--expired { place-items: center; color: var(--signal-amber, #b45309); }
.dark .signal-payment-qr__status--expired { color: var(--ui-warning); }
.signal-payment-qr__status--expired p { color: inherit; font-size: 15px; font-weight: 600; }
.signal-payment-qr__actions { display: grid; gap: 8px; }
@media (max-width: 374px) {
  .signal-payment-qr { padding-block: 4px 10px; }
  .signal-payment-qr__panel { padding: 14px; }
  .signal-payment-qr__code { padding: 8px; }
}
</style>
