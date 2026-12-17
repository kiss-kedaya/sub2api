<template>
  <BaseDialog
    :show="show"
    :title="t('payment.admin.refundOrder')"
    width="normal"
    @close="emit('cancel')"
  >
    <UForm id="refund-form" :state="form" class="space-y-4" @submit="handleSubmit">
      <!-- Refund request info -->
      <UAlert
        v-if="order?.refund_requested_at || order?.refund_request_reason"
        color="info"
        variant="subtle"
        icon="i-lucide-info"
        :title="t('payment.admin.refundRequestInfo')"
      >
        <template #description>
          <p v-if="order?.refund_requested_at" class="flex justify-between gap-2">
            <span>{{ t('payment.admin.refundRequestedAt') }}</span>
            <span>{{ formatDateTime(order.refund_requested_at) }}</span>
          </p>
          <p v-if="order?.refund_request_reason" class="mt-1">{{ t('payment.admin.refundRequestReason') }}: {{ order.refund_request_reason }}</p>
        </template>
      </UAlert>

      <!-- Order info -->
      <dl class="space-y-1 text-sm">
        <div class="flex justify-between gap-2">
          <dt class="text-muted">{{ t('payment.orders.orderId') }}</dt>
          <dd class="font-mono text-highlighted">#{{ order?.id }}</dd>
        </div>
        <div class="flex justify-between gap-2">
          <dt class="text-muted">{{ t('payment.orders.creditedAmount') }}</dt>
          <dd class="font-medium tabular-nums text-highlighted">{{ creditedAmountSymbol }}{{ order?.amount?.toFixed(2) }}</dd>
        </div>
        <div class="flex justify-between gap-2">
          <dt class="text-muted">{{ t('payment.orders.payAmount') }}</dt>
          <dd class="font-medium tabular-nums text-highlighted">{{ paymentAmountSymbol }}{{ order?.pay_amount?.toFixed(2) }}</dd>
        </div>
        <div v-if="actuallyRefunded > 0" class="flex justify-between gap-2">
          <dt class="text-muted">{{ t('payment.admin.alreadyRefunded') }}</dt>
          <dd class="font-medium tabular-nums text-error">{{ creditedAmountSymbol }}{{ actuallyRefunded.toFixed(2) }}</dd>
        </div>
      </dl>

      <USeparator />

      <!-- Deduct balance -->
      <div class="space-y-2">
        <UCheckbox
          id="deduct-balance"
          v-model="form.deduct_balance"
          :disabled="!allowSkipDeduct"
          :label="t('payment.admin.deductBalance')"
          :description="t('payment.admin.deductBalanceHint')"
        />
        <UAlert
          v-if="clawbackNote"
          color="info"
          variant="subtle"
          icon="i-lucide-shield-alert"
          :description="clawbackNote"
          data-testid="refund-clawback-note"
        />
        <dl v-if="form.deduct_balance && userBalance != null" class="grid grid-cols-2 gap-3 text-sm">
          <div>
            <dt class="text-muted">{{ t('payment.admin.userBalance') }}</dt>
            <dd class="mt-0.5 font-semibold tabular-nums text-highlighted">{{ creditedAmountSymbol }}{{ userBalance.toFixed(2) }}</dd>
          </div>
          <div>
            <dt class="text-muted">{{ t('payment.admin.orderAmount') }}</dt>
            <dd class="mt-0.5 font-semibold tabular-nums text-highlighted">{{ creditedAmountSymbol }}{{ order?.amount?.toFixed(2) }}</dd>
          </div>
          <div v-if="heldBalanceAmount > 0" class="col-span-2">
            <dt class="text-muted">{{ t('payment.admin.heldRefundBalance') }}</dt>
            <dd class="mt-0.5 font-semibold tabular-nums text-warning" data-testid="refund-held-balance-value">{{ creditedAmountSymbol }}{{ heldBalanceAmount.toFixed(2) }}</dd>
          </div>
        </dl>
        <UAlert
          v-if="form.deduct_balance && heldBalanceAmount > 0"
          color="info"
          variant="subtle"
          icon="i-lucide-lock"
          :description="t('payment.admin.heldRefundBalanceHint', { amount: `${creditedAmountSymbol}${heldBalanceAmount.toFixed(2)}` })"
          data-testid="refund-held-balance-alert"
        />
        <UAlert
          v-if="form.deduct_balance && balanceInsufficient"
          :color="allowForce ? 'warning' : 'error'"
          variant="subtle"
          :icon="allowForce ? 'i-lucide-triangle-alert' : 'i-lucide-ban'"
          :description="t('payment.admin.insufficientBalance')"
          data-testid="refund-insufficient-balance-alert"
        />
        <UAlert v-if="allowSkipDeduct && !form.deduct_balance" color="info" variant="subtle" icon="i-lucide-info" :description="t('payment.admin.noDeduction')" />
      </div>

      <UFormField
        :label="t('payment.admin.refundAmount')"
        :help="`${t('payment.admin.maxRefundable')}: ${creditedAmountSymbol}${maxRefundable.toFixed(2)}`"
        required
      >
        <UInput v-model.number="form.amount" type="number" step="0.01" min="0.01" :max="maxRefundable" required class="w-full">
          <template #leading><span class="text-muted">{{ creditedAmountSymbol }}</span></template>
        </UInput>
      </UFormField>

      <UFormField :label="t('payment.admin.refundReason')" required>
        <UTextarea v-model="form.reason" :rows="3" required class="w-full" :placeholder="t('payment.admin.refundReasonPlaceholder')" />
      </UFormField>

      <UAlert v-if="warning" :color="allowForce ? 'warning' : 'error'" variant="subtle" icon="i-lucide-triangle-alert" :description="warning" data-testid="refund-warning-alert" />

      <UCheckbox v-if="allowForce && requireForce" id="force-refund" v-model="form.force" color="error" :label="t('payment.admin.forceRefund')" />
      <UAlert
        v-else-if="!allowForce && requireForce && !warning"
        color="error"
        variant="subtle"
        icon="i-lucide-ban"
        :description="t('payment.admin.insufficientBalance')"
        data-testid="refund-force-blocked"
      />
    </UForm>

    <template #footer>
      <div class="flex justify-end gap-2">
        <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="emit('cancel')" />
        <UButton
          type="submit"
          form="refund-form"
          color="error"
          :loading="submitting"
          :disabled="submitDisabled"
          :label="submitting ? t('common.processing') : t('payment.admin.confirmRefund')"
        />
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { reactive, computed, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import type { PaymentOrder } from '@/types/payment'
import { formatOrderDateTime } from '@/components/payment/orderUtils'
import { currencySymbol } from '@/components/payment/currency'

const { t } = useI18n()

const props = withDefaults(defineProps<{
  show: boolean
  order: PaymentOrder | null
  submitting?: boolean
  userBalance?: number | null
  requireForce?: boolean
  warning?: string
  allowSkipDeduct?: boolean
  allowForce?: boolean
  clawbackNote?: string
}>(), {
  allowSkipDeduct: true,
  allowForce: true,
})

const emit = defineEmits<{
  (e: 'confirm', data: { amount: number; reason: string; deduct_balance: boolean; force: boolean }): void
  (e: 'cancel'): void
}>()

const creditedAmountSymbol = currencySymbol('USD')

const paymentAmountSymbol = computed(() => currencySymbol(props.order?.currency))

const form = reactive({
  amount: 0,
  reason: '',
  deduct_balance: true,
  force: false,
})

// In REFUND_REQUESTED / REFUND_PENDING / REFUND_FAILED status, refund_amount is requested/pending/failed, not actually refunded.
// Use settled_refund_amount when present so partial-refund follow-ups compute maxRefundable accurately.
const actuallyRefunded = computed(() => {
  if (!props.order) return 0
  const s = props.order.status
  if (s === 'PARTIALLY_REFUNDED' || s === 'REFUNDED') {
    return props.order.refund_amount || props.order.settled_refund_amount || 0
  }
  if (s === 'REFUND_REQUESTED' || s === 'REFUND_PENDING' || s === 'REFUND_FAILED') {
    return props.order.settled_refund_amount || 0
  }
  return 0
})

const maxRefundable = computed(() => {
  if (!props.order) return 0
  return Math.max(0, Number((props.order.amount - actuallyRefunded.value).toFixed(2)))
})

const heldBalanceAmount = computed(() => {
  if (!props.order || props.order.order_type !== 'balance') return 0
  const held = Number(props.order.held_balance_amount ?? 0)
  return Number.isFinite(held) && held > 0 ? held : 0
})

const balanceInsufficient = computed(() => {
  if (props.userBalance == null || !props.order) return false
  return props.userBalance + heldBalanceAmount.value + 1e-6 < form.amount
})

const submitDisabled = computed(() => {
  if (props.submitting || form.amount <= 0 || form.amount > maxRefundable.value) return true
  if (!props.allowForce) {
    if (props.requireForce) return true
    if (form.deduct_balance && balanceInsufficient.value) return true
    return false
  }
  return Boolean(props.requireForce && !form.force)
})

watch(() => props.show, (val) => {
  if (val && props.order) {
    // For REFUND_REQUESTED / REFUND_FAILED, pre-fill with the requested/failed amount (clamped within remaining refundable)
    if ((props.order.status === 'REFUND_REQUESTED' || props.order.status === 'REFUND_FAILED') && props.order.refund_amount) {
      form.amount = maxRefundable.value > 0
        ? Math.min(props.order.refund_amount, maxRefundable.value)
        : props.order.refund_amount
    } else {
      form.amount = maxRefundable.value
    }
    form.reason = props.order.refund_request_reason || ''
    form.deduct_balance = true
    form.force = false
  }
})

function formatDateTime(dateStr: string): string {
  return formatOrderDateTime(dateStr)
}

function handleSubmit() {
  if (submitDisabled.value) return
  emit('confirm', {
    ...form,
    deduct_balance: props.allowSkipDeduct ? form.deduct_balance : true,
    force: props.allowForce ? form.force : false,
  })
}
</script>
