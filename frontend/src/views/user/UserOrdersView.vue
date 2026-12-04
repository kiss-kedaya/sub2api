<template>
  <AppLayout>
    <div class="signal-orders">
      <UserPageHeader flush :title="t('nav.myOrders')">
        <template #badge>
          <UBadge color="neutral" variant="subtle" class="tabular-nums">
            {{ activeTab === 'invoices' ? invoicePagination.total : pagination.total }}
          </UBadge>
        </template>
        <template #actions>
          <UButton icon="i-lucide-credit-card" @click="router.push('/purchase')">{{ t('payment.result.backToRecharge') }}</UButton>
        </template>
      </UserPageHeader>

      <!-- Main-site Invoice Mode Segmented Tabs (hidden when feature disabled or on subsites) -->
      <div v-if="invoiceFeatureEnabled" class="signal-orders-tabs" role="tablist" :aria-label="t('nav.myOrders')">
        <button
          type="button"
          role="tab"
          :aria-selected="activeTab === 'orders'"
          class="signal-orders-tab"
          :class="{ 'is-active': activeTab === 'orders' }"
          @click="switchTab('orders')"
        >
          <UIcon name="i-lucide-receipt" class="size-4" />
          <span>{{ t('invoice.tabs.rechargeOrders') }}</span>
          <span class="signal-orders-tab-count tabular-nums">{{ pagination.total }}</span>
        </button>
        <button
          type="button"
          role="tab"
          :aria-selected="activeTab === 'invoices'"
          class="signal-orders-tab"
          :class="{ 'is-active': activeTab === 'invoices' }"
          @click="switchTab('invoices')"
        >
          <UIcon name="i-lucide-file-text" class="size-4" />
          <span>{{ t('invoice.tabs.myInvoices') }}</span>
          <span v-if="invoicePagination.total > 0" class="signal-orders-tab-count tabular-nums">{{ invoicePagination.total }}</span>
        </button>
      </div>

      <!-- ==================== Recharge Orders Tab ==================== -->
      <template v-if="activeTab === 'orders' || !invoiceFeatureEnabled">
        <!-- Filters -->
        <div class="signal-orders-toolbar rounded-lg">
          <div class="flex min-w-0 flex-1 flex-wrap items-center gap-3">
            <Select v-model="currentFilter" :options="statusFilters" class="w-40" @change="handlePageChange(1)" />
            <span v-if="invoiceFeatureEnabled" class="text-xs text-muted">
              {{ t('invoice.ordersSelectionHint') }}
            </span>
          </div>
          <UButton color="neutral" variant="outline" icon="i-lucide-refresh-cw" class="size-11 justify-center sm:size-[42px]" :ui="{ leadingIcon: loading ? 'animate-spin motion-reduce:animate-none' : '' }" :disabled="loading" :title="t('common.refresh')" :aria-label="t('common.refresh')" @click="fetchOrders" />
        </div>

        <!-- Sticky Merge-Invoice Selection Bar -->
        <div
          v-if="invoiceFeatureEnabled && selectedOrdersList.length > 0"
          class="signal-invoice-bar"
          data-testid="invoice-merge-bar"
        >
          <div class="flex flex-wrap items-center gap-x-4 gap-y-1">
            <div class="flex items-center gap-2 text-sm font-medium text-highlighted">
              <UIcon name="i-lucide-layers" class="size-4 text-primary" />
              <span>{{ t('invoice.mergeBar.selectedCount', { count: selectedOrdersList.length }) }}</span>
            </div>
            <div class="text-sm text-muted">
              {{ t('invoice.mergeBar.totalAmount') }}
              <span class="ml-1 font-semibold tabular-nums text-primary">¥{{ selectedTotalCNY.toFixed(2) }}</span>
            </div>
          </div>
          <div class="flex flex-wrap items-center gap-2">
            <UButton color="neutral" variant="ghost" size="sm" @click="clearSelection">
              {{ t('invoice.mergeBar.clear') }}
            </UButton>
            <UButton
              color="primary"
              size="sm"
              icon="i-lucide-file-plus-2"
              data-testid="invoice-merge-submit-btn"
              @click="openApplyModal(selectedOrdersList)"
            >
              {{ selectedOrdersList.length > 1 ? t('invoice.mergeBar.mergeApply') : t('invoice.mergeBar.singleApply') }}
            </UButton>
          </div>
        </div>

        <!-- Orders Table -->
        <OrderTable
          :orders="orders"
          :loading="loading"
          :selectable="invoiceFeatureEnabled"
          :show-invoice-column="invoiceFeatureEnabled"
          :selected-ids="selectedOrderIds"
          :is-order-selectable="canSelectForInvoice"
          @toggle-select="toggleOrderSelection"
          @toggle-select-all="toggleSelectAllOnPage"
          @view-invoice="openInvoiceDetailById"
        >
          <template #actions="{ row }">
            <div class="flex flex-wrap items-center gap-2">
              <UButton
                v-if="invoiceFeatureEnabled && canSelectForInvoice(row)"
                color="primary"
                variant="soft"
                size="xs"
                icon="i-lucide-file-plus-2"
                class="dark:bg-blue-500/15 dark:text-blue-300 dark:hover:bg-blue-500/25"
                @click="openApplyModal([row])"
              >
                {{ t('invoice.actions.applySingle') }}
              </UButton>
              <UButton
                v-if="invoiceFeatureEnabled && row.invoice"
                color="neutral"
                variant="ghost"
                size="xs"
                icon="i-lucide-eye"
                class="signal-order-action"
                @click="openInvoiceDetailById(row.invoice.invoice_request_id)"
              >
                {{ t('invoice.actions.viewInvoice') }}
              </UButton>
              <UButton
                v-if="row.status === 'PENDING'"
                color="neutral"
                variant="ghost"
                size="xs"
                icon="i-lucide-x"
                class="signal-order-action signal-order-action--warning"
                @click="handleCancel(row.id)"
              >
                {{ t('payment.orders.cancel') }}
              </UButton>
              <UButton
                v-if="canRequestRefund(row)"
                color="neutral"
                variant="ghost"
                size="xs"
                icon="i-lucide-circle-dollar-sign"
                class="signal-order-action"
                @click="openRefundDialog(row)"
              >
                {{ t('payment.orders.requestRefund') }}
              </UButton>
            </div>
          </template>
        </OrderTable>

        <!-- Pagination -->
        <Pagination
          v-if="pagination.total > 0"
          :page="pagination.page"
          :total="pagination.total"
          :page-size="pagination.page_size"
          @update:page="handlePageChange"
          @update:pageSize="handlePageSizeChange"
        />
      </template>

      <!-- ==================== My Invoices Tab ==================== -->
      <template v-else>
        <div class="signal-orders-toolbar rounded-lg">
          <div class="flex min-w-0 flex-1 flex-wrap items-center gap-3">
            <Select v-model="invoiceStatusFilter" :options="invoiceStatusFilters" class="w-44" @change="handleInvoicePageChange(1)" />
          </div>
          <UButton color="neutral" variant="outline" icon="i-lucide-refresh-cw" class="size-11 justify-center sm:size-[42px]" :ui="{ leadingIcon: invoicesLoading ? 'animate-spin motion-reduce:animate-none' : '' }" :disabled="invoicesLoading" :title="t('common.refresh')" :aria-label="t('common.refresh')" @click="fetchMyInvoices" />
        </div>

        <div class="payment-order-table card overflow-hidden">
          <DataTable :columns="invoiceColumns" :data="invoices" :loading="invoicesLoading">
            <template #cell-invoice_no="{ row }">
              <div class="space-y-0.5">
                <div class="font-mono text-xs font-medium text-highlighted">{{ row.invoice_no }}</div>
                <div class="text-xs text-muted">{{ t('invoice.table.mergedOrdersCount', { count: row.order_count }) }}</div>
              </div>
            </template>
            <template #cell-buyer_name="{ row }">
              <div class="min-w-0 space-y-0.5">
                <div class="truncate text-sm font-medium text-highlighted" :title="row.buyer_name">{{ row.buyer_name }}</div>
                <div class="text-xs text-muted">
                  {{ t(`invoice.categories.${row.category}`) }} · {{ row.tax_rate === 'EXEMPT' ? t('invoice.taxRates.exempt') : row.tax_rate }}
                </div>
              </div>
            </template>
            <template #cell-invoice_amount_cny="{ row }">
              <div class="text-sm tabular-nums">
                <div class="font-semibold text-highlighted">¥{{ Number(row.invoice_amount_cny || 0).toFixed(2) }}</div>
                <div class="text-xs text-muted">{{ row.item_name }}</div>
              </div>
            </template>
            <template #cell-fee_balance_amount="{ row }">
              <div class="text-xs tabular-nums">
                <div class="font-medium text-highlighted">
                  ${{ formatBalance(row.fee_balance_amount) }}
                  <span class="text-muted">({{ row.user_fee_rate }}%)</span>
                </div>
                <UBadge v-if="row.fee_refunded" color="success" variant="subtle" size="xs" class="mt-0.5">
                  {{ t('invoice.feeRefunded') }}
                </UBadge>
              </div>
            </template>
            <template #cell-status="{ row }">
              <InvoiceStatusBadge :status="row.status" :red-flush-status="row.red_flush_status" />
            </template>
            <template #cell-created_at="{ value }">
              <span class="text-xs tabular-nums text-muted">{{ formatDate(value) }}</span>
            </template>
            <template #cell-actions="{ row }">
              <div class="flex flex-wrap items-center gap-1.5">
                <UButton color="neutral" variant="ghost" size="xs" icon="i-lucide-eye" @click="detailInvoice = row">
                  {{ t('invoice.actions.details') }}
                </UButton>
                <UButton
                  v-if="canUserSync(row)"
                  color="neutral"
                  variant="ghost"
                  size="xs"
                  icon="i-lucide-refresh-cw"
                  :loading="syncingInvoiceId === row.id"
                  @click="handleSyncMyInvoice(row.id)"
                >
                  {{ t('invoice.actions.sync') }}
                </UButton>
                <UButton
                  v-if="canDownload(row)"
                  color="primary"
                  variant="soft"
                  size="xs"
                  icon="i-lucide-download"
                  class="dark:bg-blue-500/15 dark:text-blue-300 dark:hover:bg-blue-500/25"
                  :loading="downloadingKey === `${row.id}:pdf`"
                  @click="handleDownload(row.id, 'pdf')"
                >
                  PDF
                </UButton>
                <UButton
                  v-if="canDownload(row)"
                  color="neutral"
                  variant="outline"
                  size="xs"
                  icon="i-lucide-file-down"
                  :loading="downloadingKey === `${row.id}:original`"
                  @click="handleDownload(row.id, 'original')"
                >
                  {{ t('invoice.actions.downloadOriginal') }}
                </UButton>
              </div>
            </template>
          </DataTable>
        </div>

        <Pagination
          v-if="invoicePagination.total > 0"
          :page="invoicePagination.page"
          :total="invoicePagination.total"
          :page-size="invoicePagination.page_size"
          @update:page="handleInvoicePageChange"
          @update:pageSize="handleInvoicePageSizeChange"
        />
      </template>
    </div>

    <!-- Apply Invoice Modal -->
    <InvoiceApplyModal
      :show="applyModalOpen"
      :orders="applyTargetOrders"
      @close="applyModalOpen = false"
      @submitted="handleInvoiceSubmitted"
    />

    <!-- Invoice Detail Dialog -->
    <BaseDialog :show="!!detailInvoice" :title="t('invoice.detail.title')" width="wide" @close="detailInvoice = null">
      <div v-if="detailInvoice" class="space-y-4">
        <div class="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-default bg-elevated/60 p-4">
          <div>
            <div class="text-xs text-muted">{{ t('invoice.detail.invoiceNo') }}</div>
            <div class="mt-0.5 font-mono text-sm font-semibold text-highlighted">{{ detailInvoice.invoice_no }}</div>
          </div>
          <InvoiceStatusBadge :status="detailInvoice.status" :red-flush-status="detailInvoice.red_flush_status" />
        </div>

        <div class="grid grid-cols-1 gap-3 rounded-xl border border-default p-4 text-sm sm:grid-cols-2">
          <div>
            <span class="text-xs text-muted">{{ t('invoice.fields.buyerName') }}</span>
            <div class="mt-0.5 font-medium text-highlighted">{{ detailInvoice.buyer_name }}</div>
          </div>
          <div>
            <span class="text-xs text-muted">{{ t('invoice.fields.buyerTaxId') }}</span>
            <div class="mt-0.5 font-mono text-default">{{ detailInvoice.buyer_tax_id || '—' }}</div>
          </div>
          <div>
            <span class="text-xs text-muted">{{ t('invoice.detail.categoryAndRate') }}</span>
            <div class="mt-0.5 text-default">
              {{ t(`invoice.categories.${detailInvoice.category}`) }} · {{ t(`invoice.sellers.${detailInvoice.seller}`) }} · {{ detailInvoice.tax_rate === 'EXEMPT' ? t('invoice.taxRates.exempt') : detailInvoice.tax_rate }}
            </div>
          </div>
          <div>
            <span class="text-xs text-muted">{{ t('invoice.fields.itemName') }}</span>
            <div class="mt-0.5 text-default">{{ detailInvoice.item_name }}</div>
          </div>
          <div>
            <span class="text-xs text-muted">{{ t('invoice.applyModal.mergedAmount') }}</span>
            <div class="mt-0.5 font-semibold tabular-nums text-highlighted">¥{{ Number(detailInvoice.invoice_amount_cny || 0).toFixed(2) }}</div>
          </div>
          <div>
            <span class="text-xs text-muted">{{ t('invoice.applyModal.balanceDeduction') }}</span>
            <div class="mt-0.5 flex items-center gap-2 tabular-nums">
              <span class="font-semibold text-highlighted">${{ formatBalance(detailInvoice.fee_balance_amount) }}</span>
              <span class="text-xs text-muted">(¥{{ Number(detailInvoice.fee_amount_cny || 0).toFixed(2) }} · {{ detailInvoice.user_fee_rate }}%)</span>
              <UBadge v-if="detailInvoice.fee_refunded" color="success" variant="subtle" size="xs">{{ t('invoice.feeRefunded') }}</UBadge>
            </div>
          </div>
        </div>

        <div v-if="detailInvoice.reject_reason || detailInvoice.fee_refund_reason" class="rounded-xl border border-warning/30 bg-warning/10 p-3 text-xs text-default">
          <div v-if="detailInvoice.reject_reason"><strong>{{ t('invoice.detail.rejectReason') }}:</strong> {{ detailInvoice.reject_reason }}</div>
          <div v-if="detailInvoice.fee_refund_reason" class="mt-1"><strong>{{ t('invoice.detail.refundReason') }}:</strong> {{ detailInvoice.fee_refund_reason }}</div>
        </div>

        <div v-if="detailInvoice.orders?.length" class="space-y-2">
          <div class="text-xs font-medium text-muted">{{ t('invoice.detail.linkedOrders') }} ({{ detailInvoice.orders.length }})</div>
          <div class="max-h-48 overflow-y-auto rounded-xl border border-default divide-y divide-default">
            <div
              v-for="ord in detailInvoice.orders"
              :key="ord.id"
              class="flex items-center justify-between gap-3 px-3.5 py-2 text-xs tabular-nums"
            >
              <div class="min-w-0">
                <span class="font-mono font-medium text-highlighted">#{{ ord.payment_order_id }}</span>
                <span v-if="ord.order_out_trade_no" class="ml-2 font-mono text-muted">{{ ord.order_out_trade_no }}</span>
              </div>
              <span class="font-medium text-highlighted">¥{{ Number(ord.order_pay_amount_cny || 0).toFixed(2) }}</span>
            </div>
          </div>
        </div>
      </div>
      <template #footer>
        <div class="flex flex-wrap items-center justify-end gap-2">
          <UButton
            v-if="detailInvoice && canDownload(detailInvoice)"
            color="primary"
            icon="i-lucide-download"
            :loading="downloadingKey === `${detailInvoice.id}:pdf`"
            @click="handleDownload(detailInvoice.id, 'pdf')"
          >
            {{ t('invoice.actions.downloadPdf') }}
          </UButton>
          <UButton
            v-if="detailInvoice && canDownload(detailInvoice)"
            color="neutral"
            variant="outline"
            icon="i-lucide-file-down"
            :loading="downloadingKey === `${detailInvoice.id}:original`"
            @click="handleDownload(detailInvoice.id, 'original')"
          >
            {{ t('invoice.actions.downloadOriginal') }}
          </UButton>
          <UButton color="neutral" variant="outline" @click="detailInvoice = null">{{ t('common.close') }}</UButton>
        </div>
      </template>
    </BaseDialog>

    <!-- Cancel Confirm Dialog -->
    <BaseDialog :show="!!cancelTargetId" :title="t('payment.orders.cancel')" width="narrow" @close="cancelTargetId = null">
      <p class="text-sm text-muted">{{ t('payment.confirmCancel') }}</p>
      <template #footer>
        <div class="flex justify-end gap-3">
          <UButton color="neutral" variant="outline" @click="cancelTargetId = null">{{ t('common.cancel') }}</UButton>
          <UButton color="error" :loading="actionLoading" :disabled="actionLoading" @click="confirmCancel">{{ actionLoading ? t('common.processing') : t('payment.orders.cancel') }}</UButton>
        </div>
      </template>
    </BaseDialog>

    <!-- Refund Dialog -->
    <BaseDialog :show="!!refundTarget" :title="t('payment.orders.requestRefund')" @close="refundTarget = null">
      <div v-if="refundTarget" class="space-y-4">
        <div class="rounded-xl bg-muted p-4 ring ring-default">
          <div class="flex justify-between text-sm">
            <span class="text-muted">{{ t('payment.orders.orderId') }}</span>
            <span class="font-mono tabular-nums text-highlighted">#{{ refundTarget.id }}</span>
          </div>
          <div class="mt-2 flex justify-between text-sm">
            <span class="text-muted">{{ t('payment.orders.amount') }}</span>
            <span class="tabular-nums text-highlighted">${{ refundTarget.amount.toFixed(2) }}</span>
          </div>
        </div>
        <UFormField :label="t('payment.refundReason')">
          <UTextarea v-model="refundReason" :rows="3" class="w-full" :placeholder="t('payment.refundReasonPlaceholder')" />
        </UFormField>
      </div>
      <template #footer>
        <div class="flex justify-end gap-3">
          <UButton color="neutral" variant="outline" @click="refundTarget = null">{{ t('common.cancel') }}</UButton>
          <UButton :loading="actionLoading" :disabled="actionLoading || !refundReason.trim()" @click="confirmRefund">{{ actionLoading ? t('common.processing') : t('payment.orders.requestRefund') }}</UButton>
        </div>
      </template>
    </BaseDialog>
  </AppLayout>
</template>

<script setup lang="ts">
import { ref, reactive, computed, watch, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { useAppStore, useAuthStore } from '@/stores'
import { paymentAPI } from '@/api/payment'
import { invoiceAPI } from '@/api/invoice'
import { extractI18nErrorMessage } from '@/utils/apiError'
import type { PaymentOrder } from '@/types/payment'
import type { InvoiceRequest } from '@/types/invoice'
import type { Column } from '@/components/common/types'
import AppLayout from '@/components/layout/AppLayout.vue'
import UserPageHeader from '@/components/user/UserPageHeader.vue'
import Pagination from '@/components/common/Pagination.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Select from '@/components/common/Select.vue'
import DataTable from '@/components/common/DataTable.vue'
import OrderTable from '@/components/payment/OrderTable.vue'
import InvoiceStatusBadge from '@/components/invoice/InvoiceStatusBadge.vue'
import InvoiceApplyModal from '@/components/invoice/InvoiceApplyModal.vue'

const { t } = useI18n()
const router = useRouter()
const appStore = useAppStore()
const authStore = useAuthStore()

const activeTab = ref<'orders' | 'invoices'>('orders')
const loading = ref(false)
const actionLoading = ref(false)
const orders = ref<PaymentOrder[]>([])
const refundEligibleProviders = ref<Set<string>>(new Set())
const currentFilter = ref('')
const cancelTargetId = ref<number | null>(null)
const refundTarget = ref<PaymentOrder | null>(null)
const refundReason = ref('')
const pagination = reactive({ page: 1, page_size: 20, total: 0 })

// Invoice state (main-site only, gated by invoice_enabled)
const invoiceFeatureEnabled = computed(() => {
  const pub = appStore.cachedPublicSettings
  if (!pub?.invoice_enabled) return false
  if (pub.tenant_isolated) return false
  if (authStore.user?.subsite_id) return false
  return true
})

const selectedOrdersMap = reactive<Record<number, PaymentOrder>>({})
const selectedOrderIds = computed(() => Object.keys(selectedOrdersMap).map(Number))
const selectedOrdersList = computed(() => Object.values(selectedOrdersMap))
const selectedTotalCNY = computed(() =>
  selectedOrdersList.value.reduce((sum, item) => sum + Number(item.pay_amount || 0), 0),
)

const applyModalOpen = ref(false)
const applyTargetOrders = ref<PaymentOrder[]>([])

const invoicesLoading = ref(false)
const invoices = ref<InvoiceRequest[]>([])
const invoiceStatusFilter = ref('')
const invoicePagination = reactive({ page: 1, page_size: 20, total: 0 })
const detailInvoice = ref<InvoiceRequest | null>(null)
const syncingInvoiceId = ref<number | null>(null)
const downloadingKey = ref<string | null>(null)

const statusFilters = computed(() => [
  { value: '', label: t('common.all'), icon: 'i-lucide-layers' },
  { value: 'PENDING', label: t('payment.status.pending'), icon: 'i-lucide-clock', iconClass: 'text-amber-500' },
  { value: 'COMPLETED', label: t('payment.status.completed'), icon: 'i-lucide-circle-check', iconClass: 'text-emerald-500' },
  { value: 'FAILED', label: t('payment.status.failed'), icon: 'i-lucide-circle-x', iconClass: 'text-error' },
  { value: 'REFUNDED', label: t('payment.status.refunded'), icon: 'i-lucide-rotate-ccw', iconClass: 'text-sky-500' },
])

const invoiceStatusFilters = computed(() => [
  { value: '', label: t('common.all'), icon: 'i-lucide-layers' },
  { value: 'PENDING_REVIEW', label: t('invoice.status.pendingReview'), icon: 'i-lucide-clock', iconClass: 'text-amber-500' },
  { value: 'PROCESSING', label: t('invoice.status.processing'), icon: 'i-lucide-loader-circle', iconClass: 'text-sky-500' },
  { value: 'COMPLETED', label: t('invoice.status.completed'), icon: 'i-lucide-circle-check', iconClass: 'text-emerald-500' },
  { value: 'REJECTED', label: t('invoice.status.rejected'), icon: 'i-lucide-circle-x', iconClass: 'text-error' },
  { value: 'CANCELLED', label: t('invoice.status.cancelled'), icon: 'i-lucide-ban', iconClass: 'text-muted' },
])

const invoiceColumns = computed((): Column[] => [
  { key: 'invoice_no', label: t('invoice.table.invoiceNo') },
  { key: 'buyer_name', label: t('invoice.table.buyer') },
  { key: 'invoice_amount_cny', label: t('invoice.table.amount') },
  { key: 'fee_balance_amount', label: t('invoice.table.fee') },
  { key: 'status', label: t('invoice.table.status') },
  { key: 'created_at', label: t('payment.orders.createdAt') },
  { key: 'actions', label: t('common.actions') },
])

function formatDate(dateStr: string) {
  return new Date(dateStr).toLocaleString()
}

function formatBalance(val: number): string {
  const num = Number(val || 0)
  if (Math.abs(num - Math.round(num * 100) / 100) < 1e-6) {
    return num.toFixed(2)
  }
  return num.toFixed(4)
}

function canSelectForInvoice(order: PaymentOrder): boolean {
  if (!invoiceFeatureEnabled.value) return false
  if (order.status !== 'COMPLETED') return false
  if (Number(order.refund_amount || 0) > 0) return false
  if (order.order_type !== 'balance' && order.order_type !== 'subscription') return false
  if (order.currency && order.currency.toUpperCase() !== 'CNY') return false
  const pt = (order.payment_type || '').toLowerCase()
  if (pt === 'crypto' || pt === 'epusdt' || pt.includes('usdt') || pt.includes('crypto')) {
    return false
  }
  if (Number(order.pay_amount || 0) < 0.01) return false
  if (order.subsite_id) return false
  if (order.invoice) return false
  return true
}

function toggleOrderSelection(order: PaymentOrder) {
  if (!canSelectForInvoice(order)) return
  if (selectedOrdersMap[order.id]) {
    delete selectedOrdersMap[order.id]
  } else {
    if (selectedOrderIds.value.length >= 100) {
      appStore.showError(t('invoice.errors.INVALID_ORDER_SELECTION'))
      return
    }
    selectedOrdersMap[order.id] = order
  }
}

function toggleSelectAllOnPage(checked: boolean) {
  if (!checked) {
    for (const o of orders.value) {
      delete selectedOrdersMap[o.id]
    }
    return
  }
  for (const o of orders.value) {
    if (!canSelectForInvoice(o)) continue
    if (!selectedOrdersMap[o.id] && selectedOrderIds.value.length < 100) {
      selectedOrdersMap[o.id] = o
    }
  }
}

function clearSelection() {
  for (const key of Object.keys(selectedOrdersMap)) {
    delete selectedOrdersMap[Number(key)]
  }
}

function openApplyModal(targetOrders: PaymentOrder[]) {
  if (!targetOrders.length) return
  applyTargetOrders.value = [...targetOrders]
  applyModalOpen.value = true
}

function switchTab(tab: 'orders' | 'invoices') {
  activeTab.value = tab
  if (tab === 'invoices') {
    void fetchMyInvoices()
  }
}

async function fetchOrders() {
  loading.value = true
  try {
    const res = await paymentAPI.getMyOrders({
      page: pagination.page,
      page_size: pagination.page_size,
      status: currentFilter.value || undefined,
    })
    orders.value = res.data.items || []
    pagination.total = res.data.total || 0
    if (res.data.page_size > 0) pagination.page_size = res.data.page_size
    // Prune any previously selected orders on this page that became ineligible.
    for (const o of orders.value) {
      if (selectedOrdersMap[o.id] && !canSelectForInvoice(o)) {
        delete selectedOrdersMap[o.id]
      }
    }
  } catch (err: unknown) {
    appStore.showError(extractI18nErrorMessage(err, t, 'payment.errors', t('common.error')))
  } finally {
    loading.value = false
  }
}

let invoiceRequestSeq = 0

async function fetchMyInvoices() {
  if (!invoiceFeatureEnabled.value) return
  const seq = ++invoiceRequestSeq
  invoicesLoading.value = true
  try {
    const res = await invoiceAPI.listMyInvoices({
      page: invoicePagination.page,
      page_size: invoicePagination.page_size,
      status: invoiceStatusFilter.value || undefined,
    })
    if (seq !== invoiceRequestSeq) return
    invoices.value = res.data.items || []
    invoicePagination.total = res.data.total || 0
    if (res.data.page_size > 0) invoicePagination.page_size = res.data.page_size
  } catch (err: unknown) {
    if (seq !== invoiceRequestSeq) return
    appStore.showError(extractI18nErrorMessage(err, t, 'invoice.errors', t('common.error')))
  } finally {
    if (seq === invoiceRequestSeq) {
      invoicesLoading.value = false
    }
  }
}

async function openInvoiceDetailById(invoiceId: number) {
  try {
    const res = await invoiceAPI.getMyInvoice(invoiceId)
    detailInvoice.value = res.data
  } catch (err: unknown) {
    appStore.showError(extractI18nErrorMessage(err, t, 'invoice.errors', t('common.error')))
  }
}

function canUserSync(inv: InvoiceRequest): boolean {
  return inv.status !== 'PENDING_REVIEW' && inv.status !== 'REJECTED' && inv.status !== 'CANCELLED'
}

function canDownload(inv: InvoiceRequest): boolean {
  return inv.status === 'COMPLETED' && inv.downloadable && inv.red_flush_status !== 'COMPLETED'
}

async function handleSyncMyInvoice(invoiceId: number) {
  syncingInvoiceId.value = invoiceId
  try {
    const res = await invoiceAPI.syncMyInvoice(invoiceId)
    const idx = invoices.value.findIndex((i) => i.id === invoiceId)
    if (idx >= 0) invoices.value[idx] = res.data
    if (detailInvoice.value?.id === invoiceId) detailInvoice.value = res.data
    appStore.showSuccess(t('invoice.messages.syncSuccess'))
    void authStore.refreshUser({ force: true, bypassInflight: true })
  } catch (err: unknown) {
    appStore.showError(extractI18nErrorMessage(err, t, 'invoice.errors', t('common.error')))
  } finally {
    syncingInvoiceId.value = null
  }
}

async function handleDownload(invoiceId: number, format: 'pdf' | 'original') {
  const key = `${invoiceId}:${format}`
  downloadingKey.value = key
  try {
    const { blob, filename } = await invoiceAPI.downloadMyInvoice(invoiceId, format)
    const objectUrl = URL.createObjectURL(blob)
    const link = document.createElement('a')
    link.href = objectUrl
    link.download = filename
    document.body.appendChild(link)
    link.click()
    link.remove()
    setTimeout(() => URL.revokeObjectURL(objectUrl), 1000)
  } catch (err: unknown) {
    appStore.showError(extractI18nErrorMessage(err, t, 'invoice.errors', t('common.error')))
  } finally {
    downloadingKey.value = null
  }
}

async function handleInvoiceSubmitted(created: InvoiceRequest) {
  applyModalOpen.value = false
  clearSelection()
  detailInvoice.value = created
  activeTab.value = 'invoices'
  await Promise.all([fetchOrders(), fetchMyInvoices(), authStore.refreshUser({ force: true, bypassInflight: true })])
}

function handlePageChange(page: number) { pagination.page = page; void fetchOrders() }
function handlePageSizeChange(size: number) { pagination.page_size = size; pagination.page = 1; void fetchOrders() }
function handleInvoicePageChange(page: number) { invoicePagination.page = page; void fetchMyInvoices() }
function handleInvoicePageSizeChange(size: number) { invoicePagination.page_size = size; invoicePagination.page = 1; void fetchMyInvoices() }

function handleCancel(orderId: number) { cancelTargetId.value = orderId }

async function confirmCancel() {
  if (!cancelTargetId.value) return
  actionLoading.value = true
  try {
    await paymentAPI.cancelOrder(cancelTargetId.value)
    appStore.showSuccess(t('common.success'))
    cancelTargetId.value = null
    await fetchOrders()
  } catch (err: unknown) {
    appStore.showError(extractI18nErrorMessage(err, t, 'payment.errors', t('common.error')))
  } finally {
    actionLoading.value = false
  }
}

function openRefundDialog(order: PaymentOrder) { refundTarget.value = order; refundReason.value = '' }

async function confirmRefund() {
  if (!refundTarget.value || !refundReason.value.trim()) return
  actionLoading.value = true
  try {
    await paymentAPI.requestRefund(refundTarget.value.id, { reason: refundReason.value.trim() })
    appStore.showSuccess(t('common.success'))
    refundTarget.value = null
    refundReason.value = ''
    await fetchOrders()
  } catch (err: unknown) {
    appStore.showError(extractI18nErrorMessage(err, t, 'payment.errors', t('common.error')))
  } finally {
    actionLoading.value = false
  }
}

function canRequestRefund(order: PaymentOrder): boolean {
  if (order.status !== 'COMPLETED') return false
  if (order.invoice) return false
  if (!order.provider_instance_id) return false
  return refundEligibleProviders.value.has(order.provider_instance_id)
}

async function loadRefundEligibility() {
  try {
    const res = await paymentAPI.getRefundEligibleProviders()
    refundEligibleProviders.value = new Set(res.data.provider_instance_ids || [])
  } catch { /* ignore — default to hiding refund button */ }
}

watch(invoiceFeatureEnabled, (enabled) => {
  if (enabled) {
    void fetchMyInvoices()
  }
})

onMounted(() => {
  void fetchOrders()
  void loadRefundEligibility()
  if (invoiceFeatureEnabled.value) {
    void fetchMyInvoices()
  }
})
</script>

<style scoped>
.signal-orders {
  --orders-bg: var(--signal-bg, var(--app-page-bg, #ffffff));
  --orders-surface: var(--ui-bg);
  --orders-line: var(--ui-border);
  --orders-text: var(--ui-text-highlighted);
  --orders-muted: var(--ui-text-muted);
  --orders-accent: var(--signal-accent, var(--ui-primary, #155dfc));
  --orders-accent-soft: var(--signal-accent-soft, color-mix(in oklab, var(--ui-primary, #155dfc) 10%, transparent));
  --orders-amber: var(--signal-amber, var(--ui-warning, #b45309));
  display: grid;
  gap: 14px;
  min-width: 0;
  color: var(--orders-text);
  letter-spacing: 0;
}

.signal-orders-tabs {
  display: inline-flex;
  width: fit-content;
  max-width: 100%;
  gap: 4px;
  padding: 4px;
  border: 1px solid var(--orders-line);
  border-radius: 12px;
  background: var(--orders-surface);
  box-shadow: var(--app-shadow-card, 0 1px 2px rgba(10, 10, 10, 0.05));
}

.signal-orders-tab {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-height: 36px;
  padding: 0 14px;
  border-radius: 8px;
  font-size: 13px;
  font-weight: 500;
  color: var(--orders-muted);
  transition: background-color 150ms ease, color 150ms ease;
}

.signal-orders-tab:hover {
  color: var(--orders-text);
}

.signal-orders-tab.is-active {
  background: var(--orders-accent-soft);
  color: var(--orders-accent);
  font-weight: 600;
}

.signal-orders-tab-count {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 20px;
  height: 20px;
  padding: 0 6px;
  border-radius: 9999px;
  font-size: 11px;
  background: color-mix(in oklab, currentColor 12%, transparent);
}

.signal-invoice-bar {
  position: sticky;
  top: 64px;
  z-index: 20;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 12px 16px;
  border: 1px solid color-mix(in oklab, var(--orders-accent) 32%, var(--orders-line));
  border-radius: 12px;
  background: color-mix(in oklab, var(--orders-accent) 6%, var(--orders-surface));
  box-shadow: 0 4px 14px rgba(15, 23, 42, 0.08);
}

.signal-orders-toolbar {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 10px 12px;
  border: 1px solid var(--orders-line);
  border-radius: 8px;
  background: var(--orders-surface);
  box-shadow: var(--app-shadow-card, 0 1px 2px rgba(10, 10, 10, 0.05));
}

.signal-order-action {
  display: inline-flex;
  min-height: 32px;
  align-items: center;
  gap: 5px;
  padding: 5px 8px;
  border: 1px solid var(--orders-line);
  border-radius: 6px;
  color: var(--orders-accent);
  background: transparent;
  font-size: 12px;
  font-weight: 600;
  transition:
    transform var(--cb-t-fast, 140ms) var(--cb-ease-press, cubic-bezier(0.3, 0, 0.2, 1)),
    border-color 150ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1)),
    background-color 150ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1));
}

.signal-order-action:focus-visible {
  outline: 2px solid var(--orders-accent);
  outline-offset: 2px;
}

@media (hover: hover) and (pointer: fine) {
  .signal-order-action:hover {
    border-color: var(--orders-accent);
    background: var(--orders-accent-soft);
  }
}

.signal-order-action--warning {
  color: var(--orders-amber);
}

.signal-order-action--warning:focus-visible {
  outline-color: var(--orders-amber);
}

@media (hover: hover) and (pointer: fine) {
  .signal-order-action--warning:hover {
    border-color: var(--orders-amber);
    background: color-mix(in srgb, var(--orders-amber) 10%, transparent);
  }
}

.signal-orders :deep(.payment-order-table) {
  overflow: hidden;
  border: 1px solid var(--orders-line);
  border-radius: 8px;
  background: var(--orders-surface);
  box-shadow: var(--app-shadow-card, 0 1px 2px rgba(10, 10, 10, 0.05));
}

.signal-orders :deep(.payment-order-table .table-wrapper) {
  min-height: 240px;
}

.signal-orders :deep(.payment-order-number) {
  display: inline-block;
  max-width: 220px;
  overflow: hidden;
  color: var(--orders-text);
  font-family: ui-monospace, SFMono-Regular, Consolas, monospace;
  font-size: 12px;
  text-overflow: ellipsis;
  vertical-align: bottom;
}

.signal-orders :deep(.payment-order-status) {
  border: 1px solid currentColor;
  background: transparent;
}

@media (max-width: 639px) {
  .signal-orders-tabs {
    width: 100%;
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }

  .signal-orders-tab {
    justify-content: center;
  }

  .signal-orders-toolbar :deep(.select-trigger) {
    min-height: 44px;
  }

  .signal-order-action {
    min-height: 44px;
    padding-inline: 12px;
  }

  .signal-orders :deep(.payment-order-table) {
    overflow: visible;
    border: 0;
    background: transparent;
    box-shadow: none;
  }
}

@media (max-width: 374px) {
  .signal-orders-toolbar {
    align-items: stretch;
  }

  .signal-orders-toolbar > div,
  .signal-orders-toolbar :deep(.select-trigger) {
    width: 100%;
  }
}

@media (prefers-reduced-motion: reduce) {
  .signal-order-action {
    transition: none;
  }
}
</style>

<style>
html.dark .signal-orders-toolbar,
html.dark .signal-orders .payment-order-table {
  box-shadow: var(--app-shadow-card);
}
</style>
