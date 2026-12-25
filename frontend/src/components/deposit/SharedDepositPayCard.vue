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
          v-if="isLiveStatus"
          class="size-2.5 shrink-0 rounded-full animate-pulse motion-reduce:animate-none"
          :class="order.status === 'confirming' ? 'bg-primary' : urgency === 'urgent' ? 'bg-error' : 'bg-warning'"
          aria-hidden="true"
        />
        <UIcon
          v-else
          :name="order.status === 'paid' ? 'i-kubai-circle-check' : 'i-kubai-clock-alert'"
          class="size-5 shrink-0"
          :class="order.status === 'paid' ? 'text-success' : 'text-muted'"
          aria-hidden="true"
        />
        <div class="min-w-0">
          <div class="flex flex-wrap items-center gap-2">
            <span class="text-sm font-semibold text-highlighted" data-testid="shared-pay-status-label">
              {{ t(statusMeta.userLabelKey) }}
            </span>
            <UBadge :color="statusMeta.color" variant="subtle" size="xs">
              {{ sharedChainLabel(order.chain) }} · {{ order.token_symbol }}
            </UBadge>
          </div>
          <p class="mt-0.5 text-xs text-muted">{{ t(statusMeta.userHintKey) }}</p>
        </div>
      </div>

      <SharedCountdownPill
        v-if="order.status === 'pending'"
        :order-id="order.id"
        :expires-at="order.expires_at"
        :server-offset-ms="serverOffsetMs"
        :active="order.status === 'pending'"
        @urgency-change="urgency = $event"
        @expired="emit('expired', order)"
      />
      <div
        v-else-if="order.status === 'confirming'"
        class="flex items-center gap-2 rounded-lg border border-primary/30 bg-primary/10 px-3 py-1.5 text-xs font-semibold tabular-nums text-primary"
        data-testid="shared-pay-confirming-badge"
      >
        <UIcon name="i-kubai-loader-circle" class="size-4 animate-spin motion-reduce:animate-none" aria-hidden="true" />
        <span>
          {{
            order.required_confirmations > 0
              ? t('deposit.shared.confirmingProgress', { done: order.confirmations, required: order.required_confirmations })
              : t('deposit.shared.statusConfirming')
          }}
        </span>
      </div>
    </div>

    <!-- Grace recheck strip after countdown hits 00:00 (M3: catches T-3s transfers) -->
    <div
      v-if="graceRechecking && order.status === 'pending'"
      class="mt-3 flex flex-wrap items-center justify-between gap-2 rounded-xl border border-warning/40 bg-warning/10 px-3.5 py-2.5 text-xs"
      role="status"
      data-testid="shared-pay-grace-recheck"
    >
      <span class="text-amber-900 dark:text-amber-200">{{ t('deposit.shared.graceRecheckHint') }}</span>
      <UButton
        color="warning"
        variant="soft"
        size="xs"
        icon="i-kubai-rotate-cw"
        data-testid="shared-pay-manual-refresh"
        :loading="manualRefreshing"
        @click="emit('manual-refresh')"
      >
        {{ t('deposit.shared.manualRefreshCta') }}
      </UButton>
    </div>

    <!-- Confirming progress bar -->
    <div
      v-if="order.status === 'confirming' && order.required_confirmations > 0"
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
        <div class="h-full rounded-full bg-primary transition-[width] duration-300" :style="{ width: `${confirmPercent}%` }" />
      </div>
    </div>

    <!-- Paid celebratory state -->
    <div
      v-if="order.status === 'paid'"
      class="mt-4 rounded-2xl border border-success/35 bg-success/10 p-5 text-center space-y-3"
      data-testid="shared-pay-success"
    >
      <div class="mx-auto flex size-12 items-center justify-center rounded-full bg-success/15 text-success">
        <UIcon name="i-kubai-check" class="size-6" />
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
          v-if="txExplorerUrl"
          :href="txExplorerUrl"
          target="_blank"
          rel="noopener noreferrer"
          class="inline-flex items-center gap-1 rounded-lg border border-default bg-default px-3 py-1.5 font-mono text-xs text-primary hover:underline"
        >
          {{ shortHex(order.tx_hash, 10, 8) }}
          <UIcon name="i-kubai-arrow-up-right" class="size-3.5" />
        </a>
        <UButton color="neutral" variant="outline" size="xs" :icon="copiedKey === 'tx' ? 'i-kubai-check' : 'i-kubai-copy'" @click="copy('tx', order.tx_hash)">
          {{ copiedKey === 'tx' ? t('deposit.copied') : t('deposit.copyTxHash') }}
        </UButton>
      </div>
      <div class="pt-2">
        <UButton icon="i-kubai-plus" class="min-h-10" data-testid="shared-pay-new-order" @click="emit('new-order')">
          {{ t('deposit.shared.createAnotherOrder') }}
        </UButton>
      </div>
    </div>

    <!-- Expired / Cancelled terminal state -->
    <div
      v-else-if="order.status === 'expired' || order.status === 'cancelled'"
      class="mt-4 rounded-2xl border border-default bg-elevated/40 p-5 text-center space-y-3"
      data-testid="shared-pay-closed"
    >
      <div class="mx-auto flex size-11 items-center justify-center rounded-full bg-elevated text-muted ring-1 ring-default">
        <UIcon :name="order.status === 'expired' ? 'i-kubai-timer-off' : 'i-kubai-circle-x'" class="size-5" />
      </div>
      <div>
        <h3 class="text-base font-semibold text-highlighted">
          {{ order.status === 'expired' ? t('deposit.shared.expiredTitle') : t('deposit.shared.cancelledTitle') }}
        </h3>
        <p class="mt-1 text-xs leading-relaxed text-muted">
          {{ order.status === 'expired' ? t('deposit.shared.expiredWarning') : t('deposit.shared.cancelledWarning') }}
        </p>
      </div>
      <div class="flex flex-wrap items-center justify-center gap-2 pt-1">
        <UButton
          v-if="order.status === 'expired'"
          color="neutral"
          variant="outline"
          icon="i-kubai-rotate-cw"
          class="min-h-10"
          data-testid="shared-pay-manual-refresh"
          :loading="manualRefreshing"
          @click="emit('manual-refresh')"
        >
          {{ t('deposit.shared.manualRefreshCta') }}
        </UButton>
        <UButton icon="i-kubai-plus" class="min-h-10" data-testid="shared-pay-new-order" @click="emit('new-order')">
          {{ t('deposit.shared.createNewOrder') }}
        </UButton>
      </div>
    </div>

    <!-- Active payment instructions (pending or confirming) -->
    <template v-else>
      <!-- Hero Exact Payable Amount Card -->
      <div
        class="mt-4 rounded-2xl border-2 border-primary/40 bg-primary/[0.04] p-4 dark:bg-primary/[0.09] sm:p-5"
        data-testid="shared-pay-amount-hero"
      >
        <div class="flex flex-wrap items-center justify-between gap-2">
          <span class="text-xs font-semibold uppercase tracking-wide text-primary">{{ t('deposit.shared.exactAmountLabel') }}</span>
          <UBadge color="warning" variant="subtle" size="xs" icon="i-kubai-circle-alert">{{ t('deposit.shared.exactDecimalBadge') }}</UBadge>
        </div>
        <div class="mt-2.5 flex flex-wrap items-baseline gap-x-2 gap-y-1">
          <div class="flex items-baseline font-mono text-3xl font-extrabold tracking-tight tabular-nums sm:text-4xl" data-testid="shared-pay-exact-amount">
            <span class="text-highlighted">{{ splitAmount.whole }}</span>
            <span v-if="splitAmount.decimal" class="text-highlighted">.</span>
            <span
              v-if="splitAmount.decimal"
              class="rounded-md bg-primary/15 px-1.5 py-0.5 text-primary ring-1 ring-primary/35 dark:bg-primary/25"
              data-testid="shared-pay-decimal-tail"
            >{{ splitAmount.decimal }}</span>
          </div>
          <span class="text-lg font-bold text-toned">{{ order.token_symbol }}</span>
        </div>
        <p class="mt-2 text-xs leading-relaxed tabular-nums text-muted">
          {{ t('deposit.shared.amountBreakdown', { base: order.base_amount, credit: order.expected_credit, rate: order.credit_rate }) }}
        </p>
        <UButton
          block
          size="lg"
          :color="copiedKey === 'amount' ? 'success' : 'primary'"
          :icon="copiedKey === 'amount' ? 'i-kubai-check' : 'i-kubai-copy'"
          class="mt-3.5 min-h-11 justify-center font-semibold"
          data-testid="shared-pay-copy-amount"
          @click="copy('amount', order.payable_amount)"
        >
          {{ copiedKey === 'amount' ? t('deposit.shared.copiedExactAmount') : t('deposit.shared.copyExactAmount') }}
        </UButton>
      </div>

      <!-- QR + Receiving Address Card -->
      <div class="mt-4 grid gap-4 rounded-2xl border border-default bg-elevated/30 p-4 sm:grid-cols-[12rem_minmax(0,1fr)] sm:items-center sm:p-5">
        <div class="flex flex-col items-center">
          <div class="flex size-[10.5rem] items-center justify-center overflow-hidden rounded-xl border border-default bg-white p-2.5 shadow-xs sm:size-[11.5rem]" data-testid="shared-pay-qr">
            <canvas v-show="!qrError" ref="qrCanvas" class="block max-h-full max-w-full" role="img" :aria-label="t('deposit.shared.qrLabel')" />
            <span v-if="qrError" class="px-2 text-center text-xs text-slate-600">{{ t('deposit.qrFailed') }}</span>
          </div>
          <p class="mt-2 text-center text-xs text-muted">{{ t('deposit.scanAddress') }}</p>
        </div>

        <div class="min-w-0 space-y-2.5">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <span class="text-xs font-medium text-muted">{{ t('deposit.shared.receiveAddressLabel') }} · {{ sharedChainLabel(order.chain) }}</span>
            <UBadge color="neutral" variant="outline" size="xs">{{ order.token_symbol }}</UBadge>
          </div>
          <code class="block w-full select-all break-all rounded-xl border border-default bg-default px-3.5 py-3 font-mono text-xs leading-relaxed text-highlighted sm:text-sm" data-testid="shared-pay-address">{{ order.receive_address }}</code>
          <UButton
            block
            color="neutral"
            variant="outline"
            size="md"
            :icon="copiedKey === 'address' ? 'i-kubai-check' : 'i-kubai-copy'"
            class="min-h-11 justify-center font-medium"
            data-testid="shared-pay-copy-address"
            @click="copy('address', order.receive_address)"
          >
            {{ copiedKey === 'address' ? t('deposit.shared.copiedReceiveAddress') : t('deposit.shared.copyReceiveAddress') }}
          </UButton>
          <p v-if="copyFailed" class="text-xs text-error" role="status">{{ t('deposit.copyFailed') }}</p>
        </div>
      </div>

      <!-- High-Visibility 4-Point Anti-Mistake Warning Box -->
      <div
        class="mt-3 rounded-2xl border-2 border-warning/45 bg-warning/[0.08] p-3 sm:mt-4 sm:p-4 dark:border-amber-400/40 dark:bg-amber-500/[0.11]"
        role="note"
        data-testid="shared-pay-warnings"
      >
        <div class="flex items-center gap-2 text-sm font-bold text-amber-900 dark:text-amber-200">
          <UIcon name="i-kubai-triangle-alert" class="size-4.5 shrink-0 text-warning dark:text-amber-300" aria-hidden="true" />
          <span>{{ t('deposit.shared.warningTitle') }}</span>
        </div>
        <ol class="mt-2 space-y-1.5 text-xs leading-relaxed text-amber-950/95 dark:text-amber-100/95 sm:mt-2.5 sm:space-y-2 sm:text-[13px]">
          <li v-for="(text, idx) in warningPoints" :key="idx" class="flex items-start gap-2">
            <span class="mt-0.5 flex size-4.5 shrink-0 items-center justify-center rounded-full bg-amber-600/20 text-[11px] font-bold text-amber-900 dark:bg-amber-300/20 dark:text-amber-200">{{ idx + 1 }}</span>
            <span :class="{ 'font-medium': idx === 0 }">{{ text }}</span>
          </li>
        </ol>
      </div>

      <!-- Detected tx hash during confirming -->
      <div v-if="order.tx_hash" class="mt-3 flex flex-wrap items-center justify-between gap-2 rounded-xl border border-default bg-elevated/40 px-3.5 py-2.5 text-xs">
        <span class="text-muted">{{ t('deposit.txHash') }}</span>
        <div class="flex items-center gap-1.5">
          <a v-if="txExplorerUrl" :href="txExplorerUrl" target="_blank" rel="noopener noreferrer" class="font-mono text-primary hover:underline">{{ shortHex(order.tx_hash, 10, 8) }}</a>
          <span v-else class="font-mono text-muted">{{ shortHex(order.tx_hash, 10, 8) }}</span>
          <UButton color="neutral" variant="ghost" size="xs" square class="justify-center" :icon="copiedKey === 'tx' ? 'i-kubai-check' : 'i-kubai-copy'" :aria-label="t('deposit.copyTxHash')" @click="copy('tx', order.tx_hash)" />
        </div>
      </div>

      <!-- Footer: Order No + Cancel action -->
      <div class="mt-4 flex flex-wrap items-center justify-between gap-3 border-t border-default pt-3.5">
        <div class="flex min-w-0 items-center gap-1.5 text-xs text-muted">
          <span>{{ t('deposit.shared.orderNoLabel') }}</span>
          <code class="font-mono text-toned break-all" data-testid="shared-pay-order-no">{{ order.order_no }}</code>
          <UButton color="neutral" variant="ghost" size="xs" square class="justify-center" :icon="copiedKey === 'orderNo' ? 'i-kubai-check' : 'i-kubai-copy'" :aria-label="t('deposit.shared.copyOrderNo')" @click="copy('orderNo', order.order_no)" />
        </div>

        <UButton
          color="neutral"
          variant="outline"
          size="sm"
          icon="i-kubai-x"
          class="min-h-10"
          data-testid="shared-pay-cancel-btn"
          :loading="cancelling"
          :disabled="cancelling || order.status !== 'pending'"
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
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import SharedCountdownPill, { type CountdownUrgency } from '@/components/deposit/SharedCountdownPill.vue'
import type { SharedDepositOrder } from '@/api/crypto'
import { explorerTxURL } from '@/utils/cryptoExplorer'
import { sharedChainLabel, sharedOrderStatusMeta, shortHex, useCopyFeedback } from '@/utils/cryptoSharedConfig'

const props = withDefaults(
  defineProps<{
    order: SharedDepositOrder
    serverOffsetMs?: number
    cancelling?: boolean
    graceRechecking?: boolean
    manualRefreshing?: boolean
  }>(),
  { serverOffsetMs: 0, cancelling: false, graceRechecking: false, manualRefreshing: false }
)

const emit = defineEmits<{
  cancel: [order: SharedDepositOrder]
  expired: [order: SharedDepositOrder]
  'manual-refresh': []
  'new-order': []
}>()

const { t } = useI18n()
const { copiedKey, copyFailed, copy } = useCopyFeedback(1800)

const urgency = ref<CountdownUrgency>('normal')
const qrCanvas = ref<HTMLCanvasElement | null>(null)
const qrError = ref(false)
const cancelConfirmOpen = ref(false)

const isLiveStatus = computed(() => props.order.status === 'pending' || props.order.status === 'confirming')
const statusMeta = computed(() => sharedOrderStatusMeta(props.order.status))
const txExplorerUrl = computed(() => (props.order.tx_hash ? explorerTxURL(props.order.chain, props.order.tx_hash) : ''))

const splitAmount = computed(() => {
  const raw = String(props.order.payable_amount ?? '').trim()
  const dot = raw.indexOf('.')
  return dot < 0 ? { whole: raw, decimal: '' } : { whole: raw.slice(0, dot), decimal: raw.slice(dot + 1) }
})

const confirmPercent = computed(() => {
  const req = props.order.required_confirmations
  return req > 0 ? Math.min(100, Math.max(0, Math.round((props.order.confirmations / req) * 100))) : 0
})

const statusStripClass = computed(() => {
  if (props.order.status === 'paid') return 'border-success/35 bg-success/10'
  if (props.order.status === 'confirming') return 'border-primary/35 bg-primary/8'
  if (props.order.status === 'pending') return urgency.value === 'urgent' ? 'border-error/40 bg-error/8' : 'border-warning/35 bg-warning/8'
  return 'border-default bg-elevated/50'
})

const warningPoints = computed(() => [
  t('deposit.shared.warningPoint1', { amount: props.order.payable_amount, token: props.order.token_symbol }),
  t('deposit.shared.warningPoint2'),
  t('deposit.shared.warningPoint3', { network: sharedChainLabel(props.order.chain), token: props.order.token_symbol }),
  t('deposit.shared.warningPoint4')
])

function confirmCancel() {
  cancelConfirmOpen.value = false
  emit('cancel', props.order)
}

async function renderQR() {
  const canvas = qrCanvas.value
  const addr = props.order.receive_address
  if (!canvas || !addr || !isLiveStatus.value) return
  try {
    const { default: QRCode } = await import('qrcode')
    await QRCode.toCanvas(canvas, addr, { width: 184, margin: 1 })
    if (qrCanvas.value === canvas && props.order.receive_address === addr) qrError.value = false
  } catch {
    if (qrCanvas.value === canvas && props.order.receive_address === addr) qrError.value = true
  }
}

watch([() => props.order.receive_address, isLiveStatus, qrCanvas], () => { void renderQR() }, { flush: 'post' })
onMounted(() => { void renderQR() })
</script>
