<template>
  <div :class="isSubsiteMode ? '' : 'space-y-4'">
    <!-- Toolbar row -->
    <div
      v-if="isSubsiteMode"
      class="flex flex-col gap-3 border-b border-default p-4 sm:flex-row sm:flex-wrap sm:items-center"
    >
      <SearchInput
        v-model="searchQuery"
        class="min-w-0 flex-1 sm:min-w-56"
        :placeholder="resolvedSearchPlaceholder"
        data-testid="subsite-orders-search"
        @search="handleImmediateSearch"
      />
      <div class="w-full sm:w-44">
        <Select
          v-model="filters.status"
          :options="statusFilterOptions"
          :searchable="false"
          data-testid="subsite-orders-status-filter"
          @update:model-value="emitFiltersChanged"
        />
      </div>
      <div class="w-full sm:w-44">
        <Select
          v-model="filters.payment_type"
          :options="paymentTypeFilterOptions"
          :searchable="false"
          data-testid="subsite-orders-payment-type-filter"
          @update:model-value="emitFiltersChanged"
        />
      </div>
      <div v-if="resolvedShowOrderTypeFilter" class="w-full sm:w-40">
        <Select
          v-model="filters.order_type"
          :options="orderTypeFilterOptions"
          :searchable="false"
          @update:model-value="emitFiltersChanged"
        />
      </div>
      <div class="flex flex-wrap items-center gap-2 max-sm:w-full sm:shrink-0">
        <slot name="toolbar-actions" />
        <UButton
          v-if="showExport"
          color="neutral"
          variant="outline"
          icon="i-lucide-file-down"
          class="max-sm:flex-1 max-sm:justify-center"
          :loading="exporting"
          :disabled="loading || exporting"
          :label="t('subsiteAdmin.finance.ordersExportCsv')"
          data-testid="subsite-orders-export-csv"
          @click="emit('export-csv')"
        />
        <UButton
          color="neutral"
          variant="outline"
          icon="i-lucide-refresh-cw"
          square
          class="max-sm:flex-1 max-sm:justify-center sm:shrink-0"
          :disabled="loading"
          :ui="{ leadingIcon: loading ? 'animate-spin' : '' }"
          :title="t('common.refresh')"
          :aria-label="t('common.refresh')"
          data-testid="subsite-orders-refresh"
          @click="emit('refresh')"
        />
      </div>
    </div>

    <div v-else class="flex flex-wrap items-center justify-between gap-1.5">
      <div class="flex min-w-0 flex-1 flex-wrap items-center gap-1.5">
        <UInput
          v-model="searchQuery"
          icon="i-lucide-search"
          class="w-full sm:max-w-xs"
          :placeholder="resolvedSearchPlaceholder"
          @update:model-value="handleSearch"
        />
        <Select v-model="filters.status" :options="statusFilterOptions" class="w-full sm:w-36" @change="emitFiltersChanged" />
        <Select v-model="filters.payment_type" :options="paymentTypeFilterOptions" class="w-full sm:w-40" @change="emitFiltersChanged" />
        <Select v-if="resolvedShowOrderTypeFilter" v-model="filters.order_type" :options="orderTypeFilterOptions" class="w-full sm:w-36" @change="emitFiltersChanged" />
      </div>
      <div class="flex items-center gap-1.5">
        <slot name="toolbar-actions" />
        <UButton
          color="neutral"
          variant="outline"
          icon="i-lucide-refresh-cw"
          square
          :disabled="loading"
          :ui="{ leadingIcon: loading ? 'animate-spin' : '' }"
          :title="t('common.refresh')"
          :aria-label="t('common.refresh')"
          @click="emit('refresh')"
        />
      </div>
    </div>

    <div :class="isSubsiteMode ? 'max-md:bg-elevated/35 max-md:p-3' : ''">
      <DataTable
        :columns="columns"
        :data="orders"
        :loading="loading"
        :sticky-actions-column="resolvedStickyActions"
        row-key="id"
      >
        <template #cell-id="{ value, row }">
          <div v-if="isSubsiteMode" class="inline-flex items-center gap-1">
            <span class="font-mono text-xs tabular-nums text-highlighted">#{{ row.id }}</span>
            <button
              type="button"
              class="inline-flex shrink-0 items-center rounded p-0.5 text-muted hover:text-primary"
              :title="t('subsiteAdmin.copy.id')"
              :aria-label="t('subsiteAdmin.copy.id')"
              :data-testid="`copy-order-id-${row.id}`"
              @click.stop="emit('copy', String(row.id))"
            >
              <Icon name="copy" size="xs" />
            </button>
          </div>
          <span v-else class="font-mono text-highlighted">#{{ value }}</span>
        </template>

        <template #cell-out_trade_no="{ row }">
          <div class="flex max-w-xs items-center gap-1 whitespace-normal break-words max-md:justify-end">
            <code class="font-mono text-xs text-highlighted wrap-anywhere">{{ row.out_trade_no }}</code>
            <button
              v-if="row.out_trade_no"
              type="button"
              class="inline-flex shrink-0 items-center rounded p-0.5 text-muted hover:text-primary"
              :title="t('subsiteAdmin.copy.orderNo')"
              :aria-label="t('subsiteAdmin.copy.orderNo')"
              :data-testid="`copy-order-no-${row.id}`"
              @click.stop="emit('copy', row.out_trade_no)"
            >
              <Icon name="copy" size="xs" />
            </button>
          </div>
        </template>

        <template #cell-user="{ row }">
          <div class="space-y-0.5 text-xs">
            <div class="flex items-center gap-1 whitespace-normal break-words text-default wrap-anywhere max-md:justify-end">
              <span>{{ row.user_email || row.user_name || `#${row.user_id}` }}</span>
              <button
                v-if="row.user_email"
                type="button"
                class="inline-flex shrink-0 items-center rounded p-0.5 text-muted hover:text-primary"
                :title="t('subsiteAdmin.copy.email')"
                :aria-label="t('subsiteAdmin.copy.email')"
                :data-testid="`copy-order-email-${row.id}`"
                @click.stop="emit('copy', row.user_email)"
              >
                <Icon name="copy" size="xs" />
              </button>
            </div>
            <div class="font-mono text-[11px] tabular-nums text-dimmed">#{{ row.user_id }}</div>
          </div>
        </template>

        <template #cell-user_id="{ value }">
          <span class="text-muted">#{{ value }}</span>
        </template>

        <template #cell-amount="{ row }">
          <div class="space-y-0.5 text-right text-xs">
            <div class="font-semibold tabular-nums text-highlighted">
              {{ formatSubsiteUsd(row.amount) }}
            </div>
            <div
              v-if="settledRefundAmount(row) > 0"
              class="tabular-nums text-error"
            >
              -{{ formatSubsiteUsd(settledRefundAmount(row)) }}
            </div>
          </div>
        </template>

        <template #cell-subsite_commission_reversed="{ row }">
          <div class="text-right text-xs tabular-nums">
            <span
              v-if="Number(row.subsite_commission_reversed || 0) > 0"
              class="font-medium text-warning"
              :data-testid="`order-commission-reversed-${row.id}`"
            >
              {{ formatSubsiteUsd(row.subsite_commission_reversed) }}
            </span>
            <span v-else class="text-dimmed">—</span>
          </div>
        </template>

        <template #cell-pay_amount="{ value, row }">
          <div v-if="isSubsiteMode" class="text-right text-xs tabular-nums">
            <span class="font-medium text-default">
              {{ paymentAmountSymbol(row) }}{{ Number(row.pay_amount || 0).toFixed(2) }}
            </span>
            <div v-if="Number(row.fee_rate || 0) > 0" class="text-[11px] text-dimmed">
              {{ t('payment.orders.fee') }} {{ row.fee_rate }}%
            </div>
          </div>
          <div v-else>
            <span class="font-medium tabular-nums text-highlighted">{{ paymentAmountSymbol(row) }}{{ Number(value ?? row.pay_amount ?? 0).toFixed(2) }}</span>
            <span v-if="row.fee_rate > 0" class="ml-1 text-xs text-muted" :title="t('payment.orders.fee') + ': ' + row.fee_rate + '%'">({{ row.fee_rate }}%)</span>
            <div v-if="row.amount !== row.pay_amount" class="text-xs text-muted">
              {{ t('payment.orders.creditedAmount') }}: {{ creditedAmountSymbol }}{{ Number(row.amount || 0).toFixed(2) }}
            </div>
          </div>
        </template>

        <template #cell-payment_type="{ value, row }">
          <span v-if="isSubsiteMode" class="text-xs text-muted">{{ paymentTypeLabel(row.payment_type) }}</span>
          <span v-else class="text-default">{{ t('payment.methods.' + value, value) }}</span>
        </template>

        <template #cell-status="{ value, row }">
          <div v-if="isSubsiteMode" class="flex flex-wrap items-center gap-1 max-md:justify-end">
            <OrderStatusBadge :status="(row.status as OrderStatus)" />
            <UBadge
              v-if="hasRejectedMarker(row)"
              color="neutral"
              variant="subtle"
              size="xs"
              :label="t('subsiteAdmin.finance.ordersRefundRejectedBadge')"
              :data-testid="`order-refund-rejected-badge-${row.id}`"
            />
          </div>
          <UBadge v-else :color="statusColor(value)" variant="subtle" :label="t('payment.status.' + String(value).toLowerCase(), value)" />
        </template>

        <template #cell-order_type="{ value }">
          <span class="text-default">{{ t('payment.admin.' + value + 'Order', value) }}</span>
        </template>

        <template #cell-created_at="{ value, row }">
          <span v-if="isSubsiteMode" class="text-xs tabular-nums text-muted">{{ formatSubsiteDateTime(row.created_at) }}</span>
          <span v-else class="text-xs text-muted">{{ formatDateTime(value) }}</span>
        </template>

        <!-- Actions: subsite mode hides main-site cancel/retry/direct-refund buttons -->
        <template #cell-actions="{ row }">
          <slot v-if="$slots.actions" name="actions" :row="row" />
          <div v-else-if="isSubsiteMode" class="flex flex-wrap items-center justify-end gap-1">
            <AdminRowAction
              :label="t('common.view')"
              icon="eye"
              :data-testid="`view-order-${row.id}`"
              @click="emit('detail', row)"
            />
          </div>
          <div v-else class="flex items-center gap-0.5">
            <AdminRowAction :label="t('common.view')" icon="eye" @click="emit('detail', row)" />
            <UButton v-if="row.status === 'PENDING'" color="warning" variant="ghost" size="xs" icon="i-lucide-x" :label="t('payment.orders.cancel')" @click="emit('cancel', row)" />
            <UButton v-if="row.status === 'FAILED'" color="info" variant="ghost" size="xs" icon="i-lucide-rotate-cw" :label="t('payment.admin.retry')" @click="emit('retry', row)" />
            <UButton v-if="canRefundRow(row)" color="error" variant="ghost" size="xs" icon="i-lucide-circle-dollar-sign" :label="t('payment.admin.refund')" @click="emit('refund', row)" />
          </div>
        </template>

        <template v-if="isSubsiteMode || $slots.empty" #empty>
          <slot name="empty">
            <EmptyState
              icon="i-lucide-shopping-bag"
              :title="emptyTitle || t('subsiteAdmin.finance.ordersEmpty')"
            >
              <template v-if="hasActiveFilters" #action>
                <UButton
                  size="sm"
                  color="neutral"
                  variant="outline"
                  icon="i-lucide-rotate-ccw"
                  :label="t('subsiteAdmin.finance.ordersResetFilters')"
                  data-testid="subsite-orders-reset-filters"
                  @click="resetFilters"
                />
              </template>
            </EmptyState>
          </slot>
        </template>
      </DataTable>
    </div>

    <Pagination
      v-if="total > 0"
      :page="page"
      :total="total"
      :page-size="pageSize"
      @update:page="emit('update:page', $event)"
      @update:pageSize="emit('update:pageSize', $event)"
    />
  </div>
</template>

<script setup lang="ts">
import { ref, reactive, computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { OrderStatus, PaymentOrder } from '@/types/payment'
import type { SubsiteOrderItem } from '@/api/subsiteAdmin'
import type { Column } from '@/components/common/types'
import DataTable from '@/components/common/DataTable.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import Pagination from '@/components/common/Pagination.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import Select from '@/components/common/Select.vue'
import AdminRowAction from '@/components/admin/page/AdminRowAction.vue'
import Icon from '@/components/icons/Icon.vue'
import OrderStatusBadge from '@/components/payment/OrderStatusBadge.vue'
import { statusBadgeClass, canRefund, formatOrderDateTime } from '@/components/payment/orderUtils'
import { currencySymbol } from '@/components/payment/currency'
import { formatSubsiteDateTime, formatSubsiteUsd } from '@/utils/subsiteFormat'

export type OrderTableRow = PaymentOrder & Partial<SubsiteOrderItem>

const { t, te } = useI18n()

const props = withDefaults(
  defineProps<{
    orders: Array<PaymentOrder | SubsiteOrderItem>
    loading: boolean
    page: number
    pageSize: number
    total: number
    mode?: 'admin' | 'subsite'
    readOnly?: boolean
    showOrderTypeFilter?: boolean
    showExport?: boolean
    exporting?: boolean
    stickyActionsColumn?: boolean
    searchPlaceholder?: string
    emptyTitle?: string
  }>(),
  {
    mode: 'admin',
    readOnly: false,
    showOrderTypeFilter: undefined,
    showExport: false,
    exporting: false,
    stickyActionsColumn: undefined,
    searchPlaceholder: '',
    emptyTitle: '',
  },
)

const emit = defineEmits<{
  (e: 'detail', order: OrderTableRow): void
  (e: 'cancel', order: OrderTableRow): void
  (e: 'retry', order: OrderTableRow): void
  (e: 'refund', order: OrderTableRow): void
  (e: 'refresh'): void
  (e: 'copy', value: string): void
  (e: 'export-csv'): void
  (e: 'reset-filters'): void
  (e: 'update:page', page: number): void
  (e: 'update:pageSize', size: number): void
  (e: 'filter', filters: { keyword?: string; status?: string; payment_type?: string; order_type?: string }): void
}>()

const isSubsiteMode = computed(() => props.mode === 'subsite')
const resolvedShowOrderTypeFilter = computed(() =>
  props.showOrderTypeFilter !== undefined ? props.showOrderTypeFilter : !isSubsiteMode.value,
)
const resolvedStickyActions = computed(() =>
  props.stickyActionsColumn !== undefined ? props.stickyActionsColumn : !isSubsiteMode.value,
)
const resolvedSearchPlaceholder = computed(() => {
  if (props.searchPlaceholder) return props.searchPlaceholder
  return isSubsiteMode.value
    ? t('subsiteAdmin.finance.ordersSearchPlaceholder')
    : t('payment.admin.searchOrders')
})

const searchQuery = ref('')
const filters = reactive({ status: '', payment_type: '', order_type: '' })
const creditedAmountSymbol = currencySymbol('USD')

const hasActiveFilters = computed(() =>
  Boolean(searchQuery.value.trim() || filters.status || filters.payment_type || filters.order_type),
)

function paymentAmountSymbol(order: { currency?: string }): string {
  return currencySymbol(order.currency)
}

function settledRefundAmount(order: OrderTableRow | null | undefined): number {
  if (!order) return 0
  if (order.settled_refund_amount != null && Number.isFinite(Number(order.settled_refund_amount))) {
    return Math.max(0, Number(order.settled_refund_amount))
  }
  if (order.status === 'PARTIALLY_REFUNDED' || order.status === 'REFUNDED') {
    return Math.max(0, Number(order.refund_amount || 0))
  }
  return 0
}

function hasRejectedMarker(row: OrderTableRow): boolean {
  if (row.status !== 'COMPLETED' && row.status !== 'PARTIALLY_REFUNDED') return false
  return row.refund_decision === 'rejected' || Boolean(row.refund_reject_reason)
}

function paymentTypeLabel(paymentType: string | null | undefined): string {
  const raw = (paymentType || '').trim()
  if (!raw) return '—'
  const lower = raw.toLowerCase()
  const paymentKey = `payment.methods.${lower}`
  if (typeof te === 'function' && te(paymentKey)) return t(paymentKey)
  const translated = t(paymentKey)
  if (translated && translated !== paymentKey) return translated
  const subsiteKey = `subsiteAdmin.finance.paymentTypes.${lower}`
  if (typeof te === 'function' && te(subsiteKey)) return t(subsiteKey)
  const fallbackTranslated = t(subsiteKey)
  return fallbackTranslated === subsiteKey ? raw : fallbackTranslated
}

let debounceTimer: ReturnType<typeof setTimeout> | null = null
function handleSearch() {
  if (debounceTimer) clearTimeout(debounceTimer)
  debounceTimer = setTimeout(() => emitFiltersChanged(), 300)
}

function handleImmediateSearch() {
  if (debounceTimer) {
    clearTimeout(debounceTimer)
    debounceTimer = null
  }
  emitFiltersChanged()
}

function emitFiltersChanged() {
  emit('filter', {
    keyword: searchQuery.value.trim() || undefined,
    status: filters.status || undefined,
    payment_type: filters.payment_type || undefined,
    order_type: filters.order_type || undefined,
  })
}

function resetFilters() {
  if (debounceTimer) {
    clearTimeout(debounceTimer)
    debounceTimer = null
  }
  searchQuery.value = ''
  filters.status = ''
  filters.payment_type = ''
  filters.order_type = ''
  emit('reset-filters')
  emitFiltersChanged()
}

const columns = computed<Column[]>(() => {
  if (isSubsiteMode.value) {
    return [
      { key: 'id', label: t('subsiteAdmin.finance.ordersColumns.id') },
      { key: 'out_trade_no', label: t('subsiteAdmin.finance.ordersColumns.orderNo') },
      { key: 'user', label: t('subsiteAdmin.finance.ordersColumns.user') },
      { key: 'amount', label: t('subsiteAdmin.finance.ordersColumns.amount'), class: 'text-right' },
      { key: 'subsite_commission_reversed', label: t('subsiteAdmin.finance.ordersColumns.commissionReversed'), class: 'text-right' },
      { key: 'pay_amount', label: t('subsiteAdmin.finance.ordersColumns.payAmount'), class: 'text-right' },
      { key: 'payment_type', label: t('subsiteAdmin.finance.ordersColumns.type') },
      { key: 'status', label: t('subsiteAdmin.finance.ordersColumns.status') },
      { key: 'created_at', label: t('subsiteAdmin.finance.ordersColumns.time') },
      { key: 'actions', label: t('subsiteAdmin.finance.ordersColumns.actions'), class: 'text-right' },
    ]
  }
  return [
    { key: 'id', label: t('payment.orders.orderId') },
    { key: 'user_id', label: t('payment.orders.userId') },
    { key: 'pay_amount', label: t('payment.orders.payAmount') },
    { key: 'payment_type', label: t('payment.orders.paymentMethod') },
    { key: 'status', label: t('payment.orders.status') },
    { key: 'order_type', label: t('payment.orders.orderType') },
    { key: 'created_at', label: t('payment.orders.createdAt') },
    { key: 'actions', label: t('payment.orders.actions') },
  ]
})

const statusFilterOptions = computed(() => [
  { value: '', label: t('payment.admin.allStatuses'), icon: 'i-lucide-layers' },
  { value: 'PENDING', label: t('payment.status.pending'), icon: 'i-lucide-clock', iconClass: 'text-amber-500' },
  { value: 'PAID', label: t('payment.status.paid'), icon: 'i-lucide-badge-check', iconClass: 'text-sky-500' },
  { value: 'COMPLETED', label: t('payment.status.completed'), icon: 'i-lucide-circle-check', iconClass: 'text-emerald-500' },
  { value: 'PARTIALLY_REFUNDED', label: t('payment.status.partially_refunded'), icon: 'i-lucide-rotate-ccw', iconClass: 'text-purple-500' },
  { value: 'EXPIRED', label: t('payment.status.expired'), icon: 'i-lucide-calendar-off' },
  { value: 'CANCELLED', label: t('payment.status.cancelled'), icon: 'i-lucide-circle-slash' },
  { value: 'FAILED', label: t('payment.status.failed'), icon: 'i-lucide-circle-x', iconClass: 'text-error' },
  { value: 'REFUNDED', label: t('payment.status.refunded'), icon: 'i-lucide-rotate-ccw', iconClass: 'text-sky-500' },
  { value: 'REFUND_REQUESTED', label: t('payment.status.refund_requested'), icon: 'i-lucide-message-square-warning', iconClass: 'text-amber-500' },
  { value: 'REFUND_PENDING', label: t('payment.status.refund_pending'), icon: 'i-lucide-loader-circle', iconClass: 'text-amber-500' },
  { value: 'REFUND_FAILED', label: t('payment.status.refund_failed'), icon: 'i-lucide-triangle-alert', iconClass: 'text-error' },
])

const paymentTypeFilterOptions = computed(() => [
  { value: '', label: t('payment.admin.allPaymentTypes'), icon: 'i-lucide-layers' },
  { value: 'alipay', label: t('payment.methods.alipay'), icon: 'i-lucide-qr-code', iconClass: 'text-sky-500' },
  { value: 'wxpay', label: t('payment.methods.wxpay'), icon: 'i-lucide-qr-code', iconClass: 'text-emerald-500' },
  { value: 'stripe', label: t('payment.methods.stripe'), icon: 'i-lucide-credit-card', iconClass: 'text-indigo-500' },
  { value: 'airwallex', label: t('payment.methods.airwallex'), icon: 'i-lucide-landmark', iconClass: 'text-primary' },
  { value: 'epusdt', label: t('payment.methods.epusdt'), icon: 'i-lucide-coins', iconClass: 'text-emerald-500' },
])

const orderTypeFilterOptions = computed(() => [
  { value: '', label: t('payment.admin.allOrderTypes'), icon: 'i-lucide-layers' },
  { value: 'balance', label: t('payment.admin.balanceOrder'), icon: 'i-lucide-wallet' },
  { value: 'subscription', label: t('payment.admin.subscriptionOrder'), icon: 'i-lucide-credit-card', iconClass: 'text-primary' },
])

function canRefundRow(order: PaymentOrder): boolean {
  return canRefund(order.status)
}

function formatDateTime(dateStr: string): string {
  return formatOrderDateTime(dateStr)
}

// Status chip color from the shared status -> badge class map
type StatusColor = 'success' | 'warning' | 'error' | 'primary' | 'info' | 'neutral'
function statusColor(status: string): StatusColor {
  const cls = statusBadgeClass(status)
  if (cls.includes('success')) return 'success'
  if (cls.includes('warning')) return 'warning'
  if (cls.includes('danger') || cls.includes('error')) return 'error'
  if (cls.includes('primary') || cls.includes('purple')) return 'primary'
  if (cls.includes('info') || cls.includes('blue')) return 'info'
  return 'neutral'
}

function setSearchQuery(keyword: string) {
  if (debounceTimer) {
    clearTimeout(debounceTimer)
    debounceTimer = null
  }
  searchQuery.value = keyword
  filters.status = ''
  filters.payment_type = ''
  filters.order_type = ''
}

defineExpose({
  resetFilters,
  setSearchQuery,
})
</script>
