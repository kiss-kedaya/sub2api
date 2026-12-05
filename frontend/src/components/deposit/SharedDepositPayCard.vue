<template>
  <section
    class="shared-pay-card rounded-2xl border border-default bg-default p-4 shadow-xs sm:p-6"
    data-testid="shared-pay-card"
  >
    <!-- Status & Live Countdown Strip -->
    <div
      class="flex flex-wrap items-center justify-between gap-3 rounded-xl border px-3.5 py-3 sm:px-4"
      :class="statusStripClass"
      data-testid="shared-pay-status-strip"
    >
      <div class="flex min-w-0 items-center gap-2.5">
        <span
          v-if="effectiveStatus === 'pending' || effectiveStatus === 'confirming'"
          class="size-2.5 shrink-0 rounded-full"
          :class="effectiveStatus === 'confirming' ? 'bg-primary animate-pulse motion-reduce:animate-none' : isUrgent ? 'bg-error animate-pulse motion-reduce:animate-none' : 'bg-warning animate-pulse motion-reduce:animate-none'"
          aria-hidden="true"
        />
        <UIcon
          v-else-if="effectiveStatus === 'paid'"
          name="i-lucide-circle-check-big"
          class="size-5 shrink-0 text-success"
          aria-hidden="true"
        />
        <UIcon
          v-else
          name="i-lucide-clock-alert"
          class="size-5 shrink-0 text-muted"
          aria-hidden="true"
        />
        <div class="min-w-0">
          <div class="flex flex-wrap items-center gap-2">
            <span class="text-sm font-semibold text-highlighted" data-testid="shared-pay-status-label">
              {{ statusTitle }}
            </span>
            <UBadge :color="statusBadgeColor" variant="subtle" size="xs">
              {{ sharedChainLabel(order.chain) }} · {{ order.token_symbol }}
            </UBadge>
          </div>
          <p class="mt-0.5 text-xs text-muted">{{ statusSubtitle }}</p>
        </div>
      </div>

      <!-- Countdown timer for pending orders -->
      <div
        v-if="effectiveStatus === 'pending'"
        class="flex items-center gap-2 rounded-lg border px-3 py-1.5 tabular-nums"
        :class="countdownBadgeClass"
        data-testid="shared-pay-countdown"
      >
        <UIcon name="i-lucide-timer" class="size-4 shrink-0" aria-hidden="true" />
        <span class="font-mono text-base font-bold tracking-wider">{{ formattedCountdown }}</span>
      </div>

      <!-- Confirming progress pill -->
      <div
        v-else-if="effectiveStatus === 'confirming'"
        class="flex items-center gap-2 rounded-lg border border-primary/30 bg-primary/10 px-3 py-1.5 text-xs font-semibold tabular-nums text-primary"
        data-testid="shared-pay-confirming-badge"
      >
        <UIcon name="i-lucide-loader-circle" class="size-4 animate-spin motion-reduce:animate-none" aria-hidden="true" />
        <span>
          {{
            order.required_confirmations > 0
              ? t('deposit.shared.confirmingProgress', { done: order.confirmations, required: order.required_confirmations })
              : t('deposit.shared.statusConfirming')
          }}
        </span>
      </div>
    </div>

    <!-- Confirming progress bar -->
    <div
      v-if="effectiveStatus === 'confirming' && order.required_confirmations > 0"
      class="mt-3 space-y-1.5"
      data-testid="shared-pay-confirm-progress"
    >
      <div class="flex items-center justify-between text-xs tabular-nums text-muted">
        <span>{{ t('deposit.shared.confirmingProgress', { done: order.confirmations, required: order.required_confirmations }) }}</span>
        <span class="font-semibold text-primary">{{ confirmPercent }}%</span>
      </div>
      <div
        class="h-2 w-full overflow-hidden rounded-full bg-elevated"
        role="progressbar"
        aria-valuemin="0"
        :aria-valuemax="order.required_confirmations"
        :aria-valuenow="order.confirmations"
      >
        <div
          class="h-full rounded-full bg-primary transition-all duration-300"
          :style="{ width: `${confirmPercent}%` }"
        />
      </div>
    </div>

    <!-- Paid celebratory state -->
    <div
      v-if="effectiveStatus === 'paid'"
      class="mt-4 rounded-2xl border border-success/35 bg-success/10 p-5 text-center space-y-3"
      data-testid="shared-pay-success"
    >
      <div class="mx-auto flex size-12 items-center justify-center rounded-full bg-success/15 text-success">
        <UIcon name="i-lucide-check" class="size-6" />
      </div>
      <div>
        <h3 class="text-lg font-bold text-highlighted">{{ t('deposit.shared.paidTitle') }}</h3>
        <p class="mt-1 text-sm text-muted">
          {{ t('deposit.shared.paidSubtitle', { paid: order.payable_amount, token: order.token_symbol }) }}
        </p>
      </div>
      <p class="text-2xl font-bold tabular-nums text-success" data-testid="shared-pay-credited-amount">
        +{{ order.expected_credit }} {{ t('deposit.balanceUnits') }}
      </p>
      <div v-if="order.tx_hash" class="flex flex-wrap items-center justify-center gap-2 pt-1">
        <a
          v-if="explorerTxURL(order.chain, order.tx_hash)"
          :href="explorerTxURL(order.chain, order.tx_hash)"
          target="_blank"
          rel="noopener noreferrer"
          class="inline-flex items-center gap-1 rounded-lg border border-default bg-default px-3 py-1.5 font-mono text-xs text-primary hover:underline"
        >
          {{ shortHex(order.tx_hash) }}
          <UIcon name="i-lucide-arrow-up-right" class="size-3.5" />
        </a>
        <UButton
          color="neutral"
          variant="outline"
          size="xs"
          :icon="copiedField === 'tx' ? 'i-lucide-check' : 'i-lucide-copy'"
          @click="copyField('tx', order.tx_hash)"
        >
          {{ copiedField === 'tx' ? t('deposit.copied') : t('deposit.copyTxHash') }}
        </UButton>
      </div>
      <div class="pt-2">
        <UButton
          icon="i-lucide-plus"
          class="min-h-10"
          data-testid="shared-pay-new-order"
          @click="emit('new-order')"
        >
          {{ t('deposit.shared.createAnotherOrder') }}
        </UButton>
      </div>
    </div>

    <!-- Expired / Cancelled terminal state -->
    <div
      v-else-if="effectiveStatus === 'expired' || effectiveStatus === 'cancelled'"
      class="mt-4 rounded-2xl border border-default bg-elevated/40 p-5 text-center space-y-3"
      data-testid="shared-pay-closed"
    >
      <div class="mx-auto flex size-11 items-center justify-center rounded-full bg-muted text-muted">
        <UIcon :name="effectiveStatus === 'expired' ? 'i-lucide-timer-off' : 'i-lucide-circle-x'" class="size-5" />
      </div>
      <div>
        <h3 class="text-base font-semibold text-highlighted">
          {{ effectiveStatus === 'expired' ? t('deposit.shared.expiredTitle') : t('deposit.shared.cancelledTitle') }}
        </h3>
        <p class="mt-1 text-xs leading-relaxed text-muted">
          {{ effectiveStatus === 'expired' ? t('deposit.shared.expiredWarning') : t('deposit.shared.cancelledWarning') }}
        </p>
      </div>
      <div class="pt-1">
        <UButton
          icon="i-lucide-refresh-cw"
          class="min-h-10"
          data-testid="shared-pay-new-order"
          @click="emit('new-order')"
        >
          {{ t('deposit.shared.createNewOrder') }}
        </UButton>
      </div>
    </div>

    <!-- Active payment instructions (pending or confirming) -->
    <template v-else>
      <!-- Hero Exact Payable Amount Card -->
      <div
        class="shared-pay-card__hero mt-4 rounded-2xl border-2 border-primary/40 bg-primary/[0.04] p-4 dark:bg-primary/[0.09] sm:p-5"
        data-testid="shared-pay-amount-hero"
      >
        <div class="flex flex-wrap items-center justify-between gap-2">
          <span class="text-xs font-semibold uppercase tracking-wide text-primary">
            {{ t('deposit.shared.exactAmountLabel') }}
          </span>
          <UBadge color="warning" variant="subtle" size="xs" icon="i-lucide-alert-circle">
            {{ t('deposit.shared.exactDecimalBadge') }}
          </UBadge>
        </div>

        <div class="mt-2.5 flex flex-wrap items-baseline gap-x-2 gap-y-1">
          <div
            class="flex items-baseline font-mono text-3xl font-extrabold tracking-tight tabular-nums sm:text-4xl"
            data-testid="shared-pay-exact-amount"
          >
            <span class="text-highlighted">{{ splitAmount.whole }}</span>
            <span v-if="splitAmount.decimal" class="text-highlighted">.</span>
            <span
              v-if="splitAmount.decimal"
              class="rounded-md bg-primary/15 px-1.5 py-0.5 text-primary ring-1 ring-primary/35 dark:bg-primary/25"
              data-testid="shared-pay-decimal-tail"
            >
              {{ splitAmount.decimal }}
            </span>
          </div>
          <span class="text-lg font-bold text-toned">{{ order.token_symbol }}</span>
        </div>

        <p class="mt-2 text-xs leading-relaxed tabular-nums text-muted">
          {{ t('deposit.shared.amountBreakdown', { base: order.base_amount, credit: order.expected_credit, rate: order.credit_rate }) }}
        </p>

        <div class="mt-3.5">
          <UButton
            block
            size="lg"
            :color="copiedField === 'amount' ? 'success' : 'primary'"
            :icon="copiedField === 'amount' ? 'i-lucide-check' : 'i-lucide-copy'"
            class="min-h-11 justify-center font-semibold"
            data-testid="shared-pay-copy-amount"
            @click="copyField('amount', order.payable_amount)"
          >
            {{ copiedField === 'amount' ? t('deposit.shared.copiedExactAmount') : t('deposit.shared.copyExactAmount') }}
          </UButton>
        </div>
      </div>

      <!-- QR + Receiving Address Card -->
      <div class="mt-4 grid gap-4 rounded-2xl border border-default bg-elevated/30 p-4 sm:grid-cols-[12rem_minmax(0,1fr)] sm:items-center sm:p-5">
        <div class="flex flex-col items-center">
          <div
            class="flex size-[10.5rem] items-center justify-center overflow-hidden rounded-xl border border-default bg-white p-2.5 shadow-xs sm:size-[11.5rem]"
            data-testid="shared-pay-qr"
          >
            <canvas
              v-show="!qrError"
              ref="qrCanvas"
              class="block max-h-full max-w-full"
              role="img"
              :aria-label="t('deposit.shared.qrLabel')"
            />
            <span v-if="qrError" class="px-2 text-center text-xs text-slate-600">{{ t('deposit.qrFailed') }}</span>
          </div>
          <p class="mt-2 text-center text-xs text-muted">{{ t('deposit.scanAddress') }}</p>
        </div>

        <div class="min-w-0 space-y-2.5">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <span class="text-xs font-medium text-muted">
              {{ t('deposit.shared.receiveAddressLabel') }} · {{ sharedChainLabel(order.chain) }}
            </span>
            <UBadge color="neutral" variant="outline" size="xs">{{ order.token_symbol }}</UBadge>
          </div>
          <code
            class="block w-full select-all break-all rounded-xl border border-default bg-default px-3.5 py-3 font-mono text-xs leading-relaxed text-highlighted sm:text-sm"
            data-testid="shared-pay-address"
          >{{ order.receive_address }}</code>
          <UButton
            block
            color="neutral"
            variant="outline"
            size="md"
            :icon="copiedField === 'address' ? 'i-lucide-check' : 'i-lucide-copy'"
            class="min-h-11 justify-center font-medium"
            data-testid="shared-pay-copy-address"
            @click="copyField('address', order.receive_address)"
          >
            {{ copiedField === 'address' ? t('deposit.shared.copiedReceiveAddress') : t('deposit.shared.copyReceiveAddress') }}
          </UButton>
          <p v-if="copyFailed" class="text-xs text-error" role="status">{{ t('deposit.copyFailed') }}</p>
        </div>
      </div>

      <!-- High-Visibility 4-Point Anti-Mistake Warning Box -->
      <div
        class="shared-pay-card__warnings mt-4 rounded-2xl border-2 border-warning/45 bg-warning/[0.08] p-4 dark:border-amber-400/40 dark:bg-amber-500/[0.11]"
        role="note"
        data-testid="shared-pay-warnings"
      >
        <div class="flex items-center gap-2 text-sm font-bold text-amber-900 dark:text-amber-200">
          <UIcon name="i-lucide-triangle-alert" class="size-4.5 shrink-0 text-warning dark:text-amber-300" aria-hidden="true" />
          <span>{{ t('deposit.shared.warningTitle') }}</span>
        </div>
        <ol class="mt-2.5 space-y-2 text-xs leading-relaxed text-amber-950/95 dark:text-amber-100/95 sm:text-[13px]">
          <li class="flex items-start gap-2">
            <span class="mt-0.5 flex size-4.5 shrink-0 items-center justify-center rounded-full bg-amber-600/20 text-[11px] font-bold text-amber-900 dark:bg-amber-300/20 dark:text-amber-200">1</span>
            <span class="font-medium">{{ t('deposit.shared.warningPoint1', { amount: order.payable_amount, token: order.token_symbol }) }}</span>
          </li>
          <li class="flex items-start gap-2">
            <span class="mt-0.5 flex size-4.5 shrink-0 items-center justify-center rounded-full bg-amber-600/20 text-[11px] font-bold text-amber-900 dark:bg-amber-300/20 dark:text-amber-200">2</span>
            <span>{{ t('deposit.shared.warningPoint2') }}</span>
          </li>
          <li class="flex items-start gap-2">
            <span class="mt-0.5 flex size-4.5 shrink-0 items-center justify-center rounded-full bg-amber-600/20 text-[11px] font-bold text-amber-900 dark:bg-amber-300/20 dark:text-amber-200">3</span>
            <span>{{ t('deposit.shared.warningPoint3', { network: sharedChainLabel(order.chain), token: order.token_symbol }) }}</span>
          </li>
          <li class="flex items-start gap-2">
            <span class="mt-0.5 flex size-4.5 shrink-0 items-center justify-center rounded-full bg-amber-600/20 text-[11px] font-bold text-amber-900 dark:bg-amber-300/20 dark:text-amber-200">4</span>
            <span>{{ t('deposit.shared.warningPoint4') }}</span>
          </li>
        </ol>
      </div>

      <!-- Detected tx hash during confirming -->
      <div
        v-if="order.tx_hash"
        class="mt-3 flex flex-wrap items-center justify-between gap-2 rounded-xl border border-default bg-elevated/40 px-3.5 py-2.5 text-xs"
      >
        <span class="text-muted">{{ t('deposit.txHash') }}</span>
        <div class="flex items-center gap-1.5">
          <a
            v-if="explorerTxURL(order.chain, order.tx_hash)"
            :href="explorerTxURL(order.chain, order.tx_hash)"
            target="_blank"
            rel="noopener noreferrer"
            class="font-mono text-primary hover:underline"
          >
            {{ shortHex(order.tx_hash) }}
          </a>
          <span v-else class="font-mono text-muted">{{ shortHex(order.tx_hash) }}</span>
          <UButton
            color="neutral"
            variant="ghost"
            size="xs"
            square
            class="justify-center"
            :icon="copiedField === 'tx' ? 'i-lucide-check' : 'i-lucide-copy'"
            :aria-label="t('deposit.copyTxHash')"
            @click="copyField('tx', order.tx_hash)"
          />
        </div>
      </div>

      <!-- Footer: Order No + Cancel action -->
      <div class="mt-4 flex flex-wrap items-center justify-between gap-3 border-t border-default pt-3.5">
        <div class="flex min-w-0 items-center gap-1.5 text-xs text-muted">
          <span>{{ t('deposit.shared.orderNoLabel') }}</span>
          <code class="font-mono text-toned break-all" data-testid="shared-pay-order-no">{{ order.order_no }}</code>
          <UButton
            color="neutral"
            variant="ghost"
            size="xs"
            square
            class="justify-center"
            :icon="copiedField === 'orderNo' ? 'i-lucide-check' : 'i-lucide-copy'"
            :aria-label="t('deposit.shared.copyOrderNo')"
            @click="copyField('orderNo', order.order_no)"
          />
        </div>

        <UButton
          color="neutral"
          variant="outline"
          size="sm"
          icon="i-lucide-x"
          class="min-h-10"
          data-testid="shared-pay-cancel-btn"
          :loading="cancelling"
          :disabled="cancelling || effectiveStatus !== 'pending'"
          @click="cancelConfirmOpen = true"
        >
          {{ t('deposit.shared.cancelOrder') }}
        </UButton>
      </div>
    </template>

    <ConfirmDialog
      :show="cancelConfirmOpen"
      :title="t('deposit.shared.cancelConfirmTitle')"
      :message="t('deposit.shared.cancelConfirmMessage')"
      :confirm-text="t('deposit.shared.cancelConfirmAction')"
      :cancel-text="t('common.cancel')"
      danger
      @confirm="confirmCancel"
      @cancel="cancelConfirmOpen = false"
    />
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import QRCode from 'qrcode'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import type { SharedDepositOrder, SharedDepositOrderStatus } from '@/api/crypto'
import { useClipboard } from '@/composables/useClipboard'
import { explorerTxURL } from '@/utils/cryptoExplorer'
import { sharedChainLabel } from '@/utils/cryptoSharedConfig'

const props = withDefaults(
  defineProps<{
    order: SharedDepositOrder
    serverOffsetMs?: number
    cancelling?: boolean
  }>(),
  {
    serverOffsetMs: 0,
    cancelling: false
  }
)

const emit = defineEmits<{
  cancel: [order: SharedDepositOrder]
  expired: [order: SharedDepositOrder]
  'new-order': []
}>()

const { t } = useI18n()
const { copyToClipboard } = useClipboard()

const nowMs = ref(Date.now())
const qrCanvas = ref<HTMLCanvasElement | null>(null)
const qrError = ref(false)
const copiedField = ref<'amount' | 'address' | 'orderNo' | 'tx' | ''>('')
const copyFailed = ref(false)
const cancelConfirmOpen = ref(false)
const emittedExpiredForId = ref<number | null>(null)
let tickTimer: ReturnType<typeof setInterval> | null = null
let copyTimer: ReturnType<typeof setTimeout> | null = null

const expiresAtMs = computed(() => {
  const parsed = Date.parse(props.order.expires_at)
  return Number.isFinite(parsed) ? parsed : 0
})

const remainingSeconds = computed(() => {
  if (props.order.status !== 'pending' || !expiresAtMs.value) return 0
  const alignedNow = nowMs.value + props.serverOffsetMs
  return Math.max(0, Math.floor((expiresAtMs.value - alignedNow) / 1000))
})

const effectiveStatus = computed<SharedDepositOrderStatus>(() => {
  if (props.order.status === 'pending' && expiresAtMs.value > 0 && remainingSeconds.value <= 0) {
    return 'expired'
  }
  return props.order.status
})

const isWarnTime = computed(() => remainingSeconds.value > 120 && remainingSeconds.value <= 300)
const isUrgent = computed(() => remainingSeconds.value > 0 && remainingSeconds.value <= 120)

const formattedCountdown = computed(() => {
  const total = remainingSeconds.value
  const mins = Math.floor(total / 60)
  const secs = total % 60
  return `${String(mins).padStart(2, '0')}:${String(secs).padStart(2, '0')}`
})

const splitAmount = computed(() => {
  const raw = String(props.order.payable_amount ?? '').trim()
  const dot = raw.indexOf('.')
  if (dot < 0) return { whole: raw, decimal: '' }
  return { whole: raw.slice(0, dot), decimal: raw.slice(dot + 1) }
})

const confirmPercent = computed(() => {
  const req = props.order.required_confirmations
  if (!req || req <= 0) return 0
  return Math.min(100, Math.max(0, Math.round((props.order.confirmations / req) * 100)))
})

const statusTitle = computed(() => {
  switch (effectiveStatus.value) {
    case 'pending': return t('deposit.shared.statusPending')
    case 'confirming': return t('deposit.shared.statusConfirming')
    case 'paid': return t('deposit.shared.statusPaid')
    case 'expired': return t('deposit.shared.statusExpired')
    case 'cancelled': return t('deposit.shared.statusCancelled')
    default: return effectiveStatus.value
  }
})

const statusSubtitle = computed(() => {
  switch (effectiveStatus.value) {
    case 'pending': return t('deposit.shared.statusPendingHint')
    case 'confirming': return t('deposit.shared.statusConfirmingHint')
    case 'paid': return t('deposit.shared.statusPaidHint')
    case 'expired': return t('deposit.shared.statusExpiredHint')
    case 'cancelled': return t('deposit.shared.statusCancelledHint')
    default: return ''
  }
})

const statusBadgeColor = computed<'success' | 'warning' | 'error' | 'info' | 'neutral'>(() => {
  switch (effectiveStatus.value) {
    case 'paid': return 'success'
    case 'confirming': return 'info'
    case 'pending': return 'warning'
    case 'cancelled': return 'error'
    default: return 'neutral'
  }
})

const statusStripClass = computed(() => {
  switch (effectiveStatus.value) {
    case 'paid':
      return 'border-success/35 bg-success/10'
    case 'confirming':
      return 'border-primary/35 bg-primary/8'
    case 'pending':
      return isUrgent.value
        ? 'border-error/40 bg-error/8'
        : 'border-warning/35 bg-warning/8'
    default:
      return 'border-default bg-elevated/50'
  }
})

const countdownBadgeClass = computed(() => {
  if (isUrgent.value) return 'border-error/45 bg-error/12 text-error'
  if (isWarnTime.value) return 'border-warning/45 bg-warning/12 text-warning'
  return 'border-default bg-default text-highlighted'
})

function shortHex(value: string): string {
  if (!value) return '—'
  return value.length > 18 ? `${value.slice(0, 10)}…${value.slice(-8)}` : value
}

async function copyField(field: 'amount' | 'address' | 'orderNo' | 'tx', value: string) {
  if (!value) return
  copyFailed.value = false
  const ok = await copyToClipboard(value)
  if (!ok) {
    copyFailed.value = true
    return
  }
  copiedField.value = field
  if (copyTimer) clearTimeout(copyTimer)
  copyTimer = setTimeout(() => {
    if (copiedField.value === field) copiedField.value = ''
  }, 1800)
}

function confirmCancel() {
  cancelConfirmOpen.value = false
  emit('cancel', props.order)
}

async function renderQR() {
  const canvas = qrCanvas.value
  const addr = props.order.receive_address
  if (!canvas || !addr || effectiveStatus.value === 'paid' || effectiveStatus.value === 'expired' || effectiveStatus.value === 'cancelled') {
    return
  }
  try {
    await QRCode.toCanvas(canvas, addr, { width: 184, margin: 1 })
    if (qrCanvas.value === canvas && props.order.receive_address === addr) {
      qrError.value = false
    }
  } catch {
    if (qrCanvas.value === canvas && props.order.receive_address === addr) {
      qrError.value = true
    }
  }
}

watch(
  [() => props.order.receive_address, () => effectiveStatus.value, qrCanvas],
  () => {
    void renderQR()
  },
  { flush: 'post' }
)

watch(
  [() => props.order.id, () => effectiveStatus.value],
  ([id, status]) => {
    if (status === 'expired' && props.order.status === 'pending' && emittedExpiredForId.value !== id) {
      emittedExpiredForId.value = id
      emit('expired', props.order)
    }
  }
)

onMounted(() => {
  nowMs.value = Date.now()
  tickTimer = setInterval(() => {
    nowMs.value = Date.now()
  }, 1000)
  void renderQR()
})

onUnmounted(() => {
  if (tickTimer) clearInterval(tickTimer)
  if (copyTimer) clearTimeout(copyTimer)
  tickTimer = null
  copyTimer = null
})
</script>
