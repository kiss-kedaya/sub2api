<template>
  <div class="payment-order-table card overflow-hidden">
    <DataTable :columns="columns" :data="orders" :loading="loading">
      <template v-if="selectable" #header-select>
        <label class="inline-flex min-h-11 min-w-11 sm:min-h-0 sm:min-w-0 cursor-pointer items-center justify-center">
          <input
            type="checkbox"
            class="invoice-order-checkbox border-gray-300 dark:border-dark-500 accent-primary-600 dark:accent-primary-500"
            :checked="allSelectableChecked"
            :indeterminate="someSelectableChecked && !allSelectableChecked"
            :disabled="selectableOrders.length === 0"
            :aria-label="t('invoice.selectAllOrders')"
            @change="emit('toggle-select-all', ($event.target as HTMLInputElement).checked)"
          />
        </label>
      </template>
      <template v-if="selectable" #cell-select="{ row }">
        <div class="flex w-full items-center justify-between gap-2 sm:w-auto sm:justify-center">
          <span class="text-xs sm:hidden" :class="canSelect(row) ? 'font-medium text-default' : 'text-dimmed'">
            {{ canSelect(row) ? t('invoice.mobileSelectLabel') : t('invoice.mobileIneligibleLabel') }}
          </span>
          <label
            class="inline-flex min-h-11 min-w-11 sm:min-h-0 sm:min-w-0 items-center justify-center"
            :class="[
              canSelect(row) ? 'cursor-pointer' : 'cursor-not-allowed opacity-45',
              !canSelect(row) ? 'hidden sm:inline-flex' : '',
            ]"
          >
            <input
              type="checkbox"
              class="invoice-order-checkbox border-gray-300 dark:border-dark-500 accent-primary-600 dark:accent-primary-500"
              :checked="selectedSet.has(row.id)"
              :disabled="!canSelect(row)"
              :aria-label="t('invoice.selectOrderAria', { id: row.id })"
              @change="emit('toggle-select', row)"
            />
          </label>
        </div>
      </template>
      <template #cell-id="{ value }">
        <span class="font-mono text-sm tabular-nums">#{{ value }}</span>
      </template>
      <template #cell-out_trade_no="{ value }">
        <span class="payment-order-number text-sm tabular-nums text-highlighted" :title="value">{{ value }}</span>
      </template>
      <template v-if="showUser" #cell-user_email="{ value, row }">
        <div class="text-sm">
          <span class="text-highlighted">{{ value || row.user_name || '#' + row.user_id }}</span>
          <span v-if="row.user_notes" class="ml-1 text-xs text-dimmed">({{ row.user_notes }})</span>
        </div>
      </template>
      <template #cell-pay_amount="{ value, row }">
        <div class="text-sm tabular-nums">
          <span class="font-medium text-highlighted">{{ paymentAmountSymbol(row) }}{{ value.toFixed(2) }}</span>
          <span v-if="row.fee_rate > 0" class="ml-1 text-xs text-dimmed" :title="t('payment.orders.fee') + ': ' + row.fee_rate + '%'">
            ({{ t('payment.orders.fee') }} {{ row.fee_rate }}%)
          </span>
          <div v-if="row.amount !== row.pay_amount" class="text-xs text-muted">
            {{ t('payment.orders.creditedAmount') }}: {{ creditedAmountSymbol }}{{ row.amount.toFixed(2) }}
          </div>
        </div>
      </template>
      <template #cell-payment_type="{ value }">
        <span class="text-sm text-default">{{ t('payment.methods.' + value, value) }}</span>
      </template>
      <template #cell-status="{ value }">
        <OrderStatusBadge :status="value" />
      </template>
      <template v-if="showInvoiceColumn" #cell-invoice="{ row }">
        <button
          v-if="row.invoice"
          type="button"
          class="inline-flex items-center gap-1 rounded-md transition hover:opacity-85 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
          :title="row.invoice.invoice_no"
          @click="emit('view-invoice', row.invoice.invoice_request_id)"
        >
          <InvoiceStatusBadge :status="row.invoice.status" :red-flush-status="row.invoice.red_flush_status" />
        </button>
        <span v-else-if="canSelect(row)" class="text-xs text-muted">{{ t('invoice.orderEligible') }}</span>
        <span v-else class="text-xs text-dimmed">—</span>
      </template>
      <template #cell-created_at="{ value }">
        <span class="text-xs tabular-nums text-muted">{{ formatDate(value) }}</span>
      </template>
      <template #cell-actions="{ row }">
        <slot name="actions" :row="row" />
      </template>
    </DataTable>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { PaymentOrder } from '@/types/payment'
import type { Column } from '@/components/common/types'
import DataTable from '@/components/common/DataTable.vue'
import OrderStatusBadge from '@/components/payment/OrderStatusBadge.vue'
import InvoiceStatusBadge from '@/components/invoice/InvoiceStatusBadge.vue'
import { currencySymbol } from '@/components/payment/currency'

const { t } = useI18n()

const props = defineProps<{
  orders: PaymentOrder[]
  loading: boolean
  showUser?: boolean
  selectable?: boolean
  selectedIds?: number[]
  showInvoiceColumn?: boolean
  isOrderSelectable?: (order: PaymentOrder) => boolean
}>()

const emit = defineEmits<{
  (e: 'toggle-select', order: PaymentOrder): void
  (e: 'toggle-select-all', checked: boolean): void
  (e: 'view-invoice', invoiceRequestId: number): void
}>()

function formatDate(dateStr: string) {
  return new Date(dateStr).toLocaleString()
}

const creditedAmountSymbol = currencySymbol('USD')

function paymentAmountSymbol(order: PaymentOrder): string {
  return currencySymbol(order.currency)
}

function canSelect(order: PaymentOrder): boolean {
  if (!props.selectable) return false
  return props.isOrderSelectable ? props.isOrderSelectable(order) : true
}

const selectedSet = computed(() => new Set(props.selectedIds || []))
const selectableOrders = computed(() => props.orders.filter((o) => canSelect(o)))
const allSelectableChecked = computed(
  () => selectableOrders.value.length > 0 && selectableOrders.value.every((o) => selectedSet.value.has(o.id)),
)
const someSelectableChecked = computed(() => selectableOrders.value.some((o) => selectedSet.value.has(o.id)))

const columns = computed((): Column[] => {
  const cols: Column[] = []
  if (props.selectable) {
    cols.push({ key: 'select', label: '' })
  }
  cols.push(
    { key: 'id', label: t('payment.orders.orderId') },
    { key: 'out_trade_no', label: t('payment.orders.orderNo') },
  )
  if (props.showUser) {
    cols.push({ key: 'user_email', label: t('payment.admin.colUser') })
  }
  cols.push(
    { key: 'pay_amount', label: t('payment.orders.payAmount') },
    { key: 'payment_type', label: t('payment.orders.paymentMethod') },
    { key: 'status', label: t('payment.orders.status') },
  )
  if (props.showInvoiceColumn) {
    cols.push({ key: 'invoice', label: t('invoice.colInvoiceStatus') })
  }
  cols.push(
    { key: 'created_at', label: t('payment.orders.createdAt') },
    { key: 'actions', label: t('common.actions') },
  )
  return cols
})
</script>

<style scoped>
.invoice-order-checkbox {
  height: 16px;
  width: 16px;
  border-radius: 4px;
  border-width: 1.5px;
  border-style: solid;
  background: var(--ui-bg);
  cursor: inherit;
}
</style>
