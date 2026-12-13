<template>
  <BaseDialog
    :show="show"
    :title="dialogTitle"
    width="wide"
    @close="emit('close')"
  >
    <div
      v-if="order"
      class="space-y-4"
      :data-testid="isSubsite ? 'subsite-order-detail-dialog' : 'admin-order-detail-dialog'"
    >
      <div v-if="isSubsite && loading" class="text-xs text-muted">
        {{ t('subsiteAdmin.finance.ordersDetailLoading') }}
      </div>

      <UAlert
        v-if="isSubsite && rejectionInfo"
        color="warning"
        variant="subtle"
        icon="i-lucide-circle-x"
        :title="t('subsiteAdmin.finance.ordersRefundRejectedAlertTitle')"
        data-testid="order-refund-rejected-alert"
      >
        <template #description>
          <p v-if="rejectionInfo.reason" class="wrap-anywhere">{{ rejectionInfo.reason }}</p>
          <p v-if="rejectionInfo.rejectedAt" class="mt-0.5 text-xs tabular-nums opacity-80">
            {{ formatTime(rejectionInfo.rejectedAt) }}
          </p>
        </template>
      </UAlert>

      <dl class="grid grid-cols-1 gap-x-6 gap-y-3 text-sm sm:grid-cols-2">
        <div>
          <dt class="text-xs text-muted">{{ t('payment.orders.orderId') }}</dt>
          <dd class="mt-0.5 flex items-center gap-1.5 font-mono font-medium tabular-nums text-highlighted">
            <span>#{{ order.id }}</span>
            <button
              v-if="isSubsite"
              type="button"
              class="inline-flex items-center rounded p-0.5 text-muted hover:text-primary"
              :title="t('subsiteAdmin.copy.id')"
              :aria-label="t('subsiteAdmin.copy.id')"
              data-testid="detail-copy-order-id"
              @click="emit('copy', String(order.id))"
            >
              <Icon name="copy" size="xs" />
            </button>
          </dd>
        </div>

        <div>
          <dt class="text-xs text-muted">{{ t('payment.orders.orderNo') }}</dt>
          <dd class="mt-0.5 flex items-center gap-1.5 font-mono font-medium text-highlighted wrap-anywhere">
            <span>{{ order.out_trade_no }}</span>
            <button
              v-if="isSubsite && order.out_trade_no"
              type="button"
              class="inline-flex shrink-0 items-center rounded p-0.5 text-muted hover:text-primary"
              :title="t('subsiteAdmin.copy.orderNo')"
              :aria-label="t('subsiteAdmin.copy.orderNo')"
              data-testid="detail-copy-order-no"
              @click="emit('copy', order.out_trade_no)"
            >
              <Icon name="copy" size="xs" />
            </button>
          </dd>
        </div>

        <div>
          <dt class="text-xs text-muted">{{ t('payment.orders.status') }}</dt>
          <dd class="mt-0.5"><OrderStatusBadge :status="(order.status as OrderStatus)" /></dd>
        </div>

        <div v-if="isSubsite">
          <dt class="text-xs text-muted">{{ t('payment.admin.orderType') }}</dt>
          <dd class="mt-0.5 text-default">{{ formatOrderTypeLabel(t, te, order.order_type) }}</dd>
        </div>

        <div v-if="isSubsite">
          <dt class="text-xs text-muted">{{ t('subsiteAdmin.finance.ordersColumns.user') }}</dt>
          <dd class="mt-0.5 flex items-center gap-1.5 text-default wrap-anywhere">
            <span>{{ order.user_email || order.user_name || `#${order.user_id}` }}</span>
            <span class="font-mono text-xs text-dimmed">#{{ order.user_id }}</span>
            <button
              v-if="order.user_email"
              type="button"
              class="inline-flex shrink-0 items-center rounded p-0.5 text-muted hover:text-primary"
              :title="t('subsiteAdmin.copy.email')"
              :aria-label="t('subsiteAdmin.copy.email')"
              data-testid="detail-copy-order-email"
              @click="emit('copy', order.user_email)"
            >
              <Icon name="copy" size="xs" />
            </button>
          </dd>
        </div>

        <div v-if="isSubsite && userBalance != null">
          <dt class="text-xs text-muted">{{ t('payment.admin.userBalance') }}</dt>
          <dd class="mt-0.5 font-semibold tabular-nums text-highlighted">{{ formatSubsiteUsd(userBalance) }}</dd>
        </div>

        <div>
          <dt class="text-xs text-muted">
            {{ isSubsite ? t('payment.orders.creditedAmount') : t('payment.orders.amount') }}
          </dt>
          <dd class="mt-0.5 font-medium tabular-nums text-highlighted">
            {{ creditedAmountDisplay }}
          </dd>
        </div>

        <div>
          <dt class="text-xs text-muted">{{ t('payment.orders.payAmount') }}</dt>
          <dd class="mt-0.5 font-medium tabular-nums text-highlighted">
            {{ paymentAmountSymbol(order) }}{{ Number(order.pay_amount || 0).toFixed(2) }}
          </dd>
        </div>

        <div>
          <dt class="text-xs text-muted">{{ t('payment.orders.paymentMethod') }}</dt>
          <dd class="mt-0.5 text-default">
            {{ formatOrderPaymentType(t, te, order.payment_type, isSubsite) }}
          </dd>
        </div>

        <div>
          <dt class="text-xs text-muted">{{ t('payment.admin.feeRate') }}</dt>
          <dd class="mt-0.5 tabular-nums text-default">{{ Number(order.fee_rate || 0) }}%</dd>
        </div>

        <div>
          <dt class="text-xs text-muted">{{ t('payment.orders.createdAt') }}</dt>
          <dd class="mt-0.5 tabular-nums text-default">{{ formatTime(order.created_at) }}</dd>
        </div>

        <div v-if="order.paid_at">
          <dt class="text-xs text-muted">{{ t('payment.admin.paidAt') }}</dt>
          <dd class="mt-0.5 tabular-nums text-default">{{ formatTime(order.paid_at) }}</dd>
        </div>

        <div v-if="isSubsite && order.completed_at">
          <dt class="text-xs text-muted">{{ t('payment.admin.completedAt') }}</dt>
          <dd class="mt-0.5 tabular-nums text-default">{{ formatTime(order.completed_at) }}</dd>
        </div>

        <div v-if="order.expires_at">
          <dt class="text-xs text-muted">{{ t('payment.admin.expiresAt') }}</dt>
          <dd class="mt-0.5 tabular-nums text-default">{{ formatTime(order.expires_at) }}</dd>
        </div>

        <!-- Admin inline settled/refund rows -->
        <template v-if="!isSubsite">
          <div v-if="order.settled_refund_amount">
            <dt class="text-xs text-muted">{{ t('payment.admin.alreadyRefunded') }}</dt>
            <dd class="mt-0.5 font-medium tabular-nums text-error">
              {{ creditedSymbol }}{{ Number(order.settled_refund_amount).toFixed(2) }}
            </dd>
          </div>
          <div v-else-if="order.refund_amount && order.status !== 'REFUND_REQUESTED'">
            <dt class="text-xs text-muted">{{ t('payment.admin.refundAmount') }}</dt>
            <dd class="mt-0.5 font-medium tabular-nums text-error">
              {{ creditedSymbol }}{{ Number(order.refund_amount).toFixed(2) }}
            </dd>
          </div>
          <div v-if="order.refund_reason" class="sm:col-span-2">
            <dt class="text-xs text-muted">{{ t('payment.admin.refundReason') }}</dt>
            <dd class="mt-0.5 text-default wrap-anywhere">{{ order.refund_reason }}</dd>
          </div>
        </template>
      </dl>

      <!-- Admin rejection notice -->
      <UAlert
        v-if="!isSubsite && order.refund_reject_reason"
        color="warning"
        variant="subtle"
        icon="i-lucide-circle-x"
        :title="t('payment.admin.refundRejectedBadge')"
        data-testid="admin-order-rejected-info"
      >
        <template #description>
          <p class="wrap-anywhere">{{ t('payment.admin.refundRejectReason') }}: {{ order.refund_reject_reason }}</p>
          <p v-if="order.refund_rejected_at" class="mt-0.5 text-xs tabular-nums opacity-80">
            {{ t('payment.admin.refundRejectedAt') }}: {{ formatTime(order.refund_rejected_at) }}
          </p>
        </template>
      </UAlert>

      <!-- Subsite Refund Summary -->
      <template v-if="isSubsite && hasSubsiteRefundSummary">
        <USeparator :label="t('subsiteAdmin.finance.ordersRefundSummary')" />
        <dl class="grid grid-cols-1 gap-x-6 gap-y-3 text-sm sm:grid-cols-2">
          <div v-if="settledRefund > 0">
            <dt class="text-xs text-muted">{{ t('subsiteAdmin.finance.ordersSettledRefunded') }}</dt>
            <dd class="mt-0.5 font-medium tabular-nums text-error">{{ formatSubsiteUsd(settledRefund) }}</dd>
          </div>
          <div v-if="Number(order.subsite_commission_reversed || 0) > 0">
            <dt class="text-xs text-muted">{{ t('subsiteAdmin.finance.ordersCommissionReversed') }}</dt>
            <dd class="mt-0.5 font-medium tabular-nums text-warning">
              {{ formatSubsiteUsd(order.subsite_commission_reversed) }}
            </dd>
          </div>
          <div v-if="order.refund_at">
            <dt class="text-xs text-muted">{{ t('payment.admin.completedAt') }}</dt>
            <dd class="mt-0.5 tabular-nums text-default">{{ formatTime(order.refund_at) }}</dd>
          </div>
          <div v-if="order.refund_reason" class="sm:col-span-2">
            <dt class="text-xs text-muted">{{ t('payment.admin.refundReason') }}</dt>
            <dd class="mt-0.5 text-default wrap-anywhere">{{ order.refund_reason }}</dd>
          </div>
          <div v-if="order.failed_reason" class="sm:col-span-2">
            <dt class="text-xs text-muted">{{ t('subsiteAdmin.finance.ordersFailedReason') }}</dt>
            <dd class="mt-0.5 text-error wrap-anywhere">{{ order.failed_reason }}</dd>
          </div>
        </dl>
      </template>

      <!-- Refund Request Info -->
      <template v-if="showRefundRequestInfo">
        <USeparator :label="t('payment.admin.refundRequestInfo')" />
        <dl class="grid grid-cols-1 gap-x-6 gap-y-3 text-sm sm:grid-cols-2">
          <div v-if="order.refund_requested_at">
            <dt class="text-xs text-muted">{{ t('payment.admin.refundRequestedAt') }}</dt>
            <dd class="mt-0.5 tabular-nums text-default">{{ formatTime(order.refund_requested_at) }}</dd>
          </div>
          <div v-if="order.refund_requested_by || !isSubsite">
            <dt class="text-xs text-muted">{{ t('payment.admin.refundRequestedBy') }}</dt>
            <dd class="mt-0.5 tabular-nums text-default">
              {{ isSubsite ? order.refund_requested_by : formatOrderRequestedBy(order.refund_requested_by) }}
            </dd>
          </div>
          <div v-if="order.status === 'REFUND_REQUESTED' && Number(order.refund_amount || 0) > 0">
            <dt class="text-xs text-muted">
              {{ isSubsite ? t('subsiteAdmin.finance.ordersRefundRequestedAmount') : t('payment.admin.refundAmount') }}
            </dt>
            <dd class="mt-0.5 font-medium tabular-nums text-warning">
              {{ isSubsite ? formatSubsiteUsd(order.refund_amount) : `${creditedSymbol}${Number(order.refund_amount).toFixed(2)}` }}
            </dd>
          </div>
          <div v-if="order.refund_request_reason || !isSubsite" class="sm:col-span-2">
            <dt class="text-xs text-muted">{{ t('payment.admin.refundRequestReason') }}</dt>
            <dd class="mt-0.5 text-default wrap-anywhere">{{ order.refund_request_reason }}</dd>
          </div>
        </dl>
      </template>

      <!-- Audit Logs -->
      <template v-if="isSubsite || auditLogs.length > 0">
        <USeparator :label="t('payment.admin.auditLogs')" />
        <ul v-if="auditLogs.length > 0" class="max-h-48 divide-y divide-default overflow-y-auto">
          <li v-for="log in auditLogs" :key="log.id" class="py-2">
            <div class="flex items-center justify-between gap-2">
              <span class="text-xs font-medium text-default">
                {{ isSubsite ? formatOrderAuditAction(t, te, log.action) : log.action }}
              </span>
              <span class="text-xs tabular-nums text-dimmed">{{ formatTime(log.created_at) }}</span>
            </div>
            <p v-if="log.detail" class="mt-1 wrap-anywhere text-xs text-muted">
              {{ isSubsite ? formatOrderAuditDetail(log.detail) : log.detail }}
            </p>
            <p v-if="log.operator" class="mt-1 text-xs text-dimmed">
              {{ t('payment.admin.operator') }}: {{ log.operator }}
            </p>
          </li>
        </ul>
        <p v-else class="text-xs text-muted">{{ t('subsiteAdmin.finance.ordersNoAuditLogs') }}</p>
      </template>
    </div>

    <template #footer>
      <div class="flex flex-wrap items-center justify-end gap-2">
        <UButton color="neutral" variant="subtle" :label="t('common.close')" @click="emit('close')" />
        <slot name="footer" :order="order" />
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Icon from '@/components/icons/Icon.vue'
import OrderStatusBadge from '@/components/payment/OrderStatusBadge.vue'
import { currencySymbol } from '@/components/payment/currency'
import { formatOrderDateTime } from '@/components/payment/orderUtils'
import {
  formatOrderAuditAction,
  formatOrderAuditDetail,
  formatOrderPaymentType,
  formatOrderRequestedBy,
  formatOrderTypeLabel,
  paymentAmountSymbol,
  settledRefundAmount,
  type OrderAuditLogEntry,
} from '@/components/payment/orderHelpers'
import { formatSubsiteDateTime, formatSubsiteUsd } from '@/utils/subsiteFormat'
import type { OrderStatus } from '@/types/payment'

export interface OrderDetailSubject {
  id: number
  out_trade_no: string
  user_id: number
  status: string
  amount: number
  pay_amount: number
  currency?: string
  fee_rate?: number
  payment_type: string
  order_type?: string
  created_at: string
  paid_at?: string | null
  completed_at?: string | null
  expires_at?: string | null
  user_email?: string
  user_name?: string
  refund_amount?: number | null
  settled_refund_amount?: number | null
  refund_at?: string | null
  refund_reason?: string | null
  refund_requested_at?: string | null
  refund_requested_by?: string | null
  refund_request_reason?: string | null
  refund_rejected_at?: string | null
  refund_reject_reason?: string | null
  failed_reason?: string | null
  subsite_commission_reversed?: number | null
  refund_decision?: string | null
}

const props = withDefaults(
  defineProps<{
    scope: 'admin' | 'subsite'
    show: boolean
    order: OrderDetailSubject | null
    loading?: boolean
    userBalance?: number | null
    auditLogs?: OrderAuditLogEntry[]
    rejectionInfo?: { reason: string; rejectedAt: string | null } | null
  }>(),
  {
    loading: false,
    userBalance: null,
    auditLogs: () => [],
    rejectionInfo: null,
  },
)

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'copy', value: string): void
}>()

const { t, te } = useI18n()
const isSubsite = computed(() => props.scope === 'subsite')
const creditedSymbol = currencySymbol('USD')

const dialogTitle = computed(() =>
  isSubsite.value ? t('subsiteAdmin.finance.ordersDetailTitle') : t('payment.admin.orderDetail'),
)

const settledRefund = computed(() => settledRefundAmount(props.order))

const creditedAmountDisplay = computed(() => {
  if (!props.order) return ''
  return isSubsite.value
    ? formatSubsiteUsd(props.order.amount)
    : `${creditedSymbol}${Number(props.order.amount || 0).toFixed(2)}`
})

const hasSubsiteRefundSummary = computed(() => {
  const order = props.order
  if (!order) return false
  return (
    settledRefund.value > 0 ||
    Boolean(order.refund_reason) ||
    Boolean(order.failed_reason) ||
    Number(order.subsite_commission_reversed || 0) > 0
  )
})

const showRefundRequestInfo = computed(() => {
  const order = props.order
  if (!order) return false
  if (isSubsite.value) {
    return Boolean(
      order.refund_requested_at ||
        order.refund_request_reason ||
        order.status === 'REFUND_REQUESTED',
    )
  }
  return Boolean(order.refund_requested_at)
})

function formatTime(value: string | null | undefined): string {
  if (!value) return '—'
  return isSubsite.value ? formatSubsiteDateTime(value) : formatOrderDateTime(value)
}
</script>
