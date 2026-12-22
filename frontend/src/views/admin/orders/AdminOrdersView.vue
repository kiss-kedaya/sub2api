<template>
  <AppLayout>
    <div class="space-y-4">
      <AdminPageHeader :title="t('nav.orderManagement')" />
      <!-- Toolbar row (template customers page) -->
      <PageToolbar>
        <template #left>
          <UInput
            v-model="orderSearch"
            icon="i-lucide-search"
            class="w-56 sm:w-64"
            :placeholder="t('payment.admin.searchOrders')"
            @update:model-value="debounceLoadOrders"
          />
          <Select v-model="orderFilters.status" :options="statusFilterOptions" class="w-36" @change="handleFilterChange" />
          <Select v-model="orderFilters.payment_type" :options="paymentTypeFilterOptions" class="w-40" @change="handleFilterChange" />
          <Select v-model="orderFilters.order_type" :options="orderTypeFilterOptions" class="w-40" @change="handleFilterChange" />
        </template>
        <template #right>
          <UButton
            color="neutral"
            variant="outline"
            icon="i-lucide-refresh-cw"
            square
            :disabled="ordersLoading"
            :ui="{ leadingIcon: ordersLoading ? 'animate-spin' : '' }"
            :title="t('common.refresh')"
            :aria-label="t('common.refresh')"
            @click="loadOrders"
          />
        </template>
      </PageToolbar>

      <!-- Table: view + the one action the order state allows -->
      <OrderTable :orders="orders" :loading="tableLoading" show-user>
        <template #actions="{ row }">
          <div class="flex items-center justify-end gap-0.5 whitespace-nowrap">
            <AdminRowAction :label="t('common.view')" icon="eye" @click="showOrderDetail(row)" />
            <UButton v-if="row.status === 'PENDING'" color="warning" variant="ghost" size="xs" icon="i-lucide-x" class="max-sm:min-h-11 pointer-coarse:min-h-11" :label="t('payment.orders.cancel')" @click="handleCancelOrder(row)" />
            <UButton v-if="row.status === 'FAILED'" color="info" variant="ghost" size="xs" icon="i-lucide-rotate-cw" class="max-sm:min-h-11 pointer-coarse:min-h-11" :label="t('payment.admin.retry')" @click="handleRetryOrder(row)" />
            <template v-if="row.status === 'REFUND_REQUESTED'">
              <UBadge v-if="row.refund_amount" color="neutral" variant="subtle" class="tabular-nums" :label="`${creditedAmountSymbol}${row.refund_amount.toFixed(2)}`" />
              <UButton color="primary" variant="ghost" size="xs" icon="i-lucide-check" class="max-sm:min-h-11 pointer-coarse:min-h-11" :label="t('payment.admin.approveRefund')" :data-testid="`approve-refund-order-${row.id}`" @click="openRefundDialog(row)" />
              <UButton color="error" variant="ghost" size="xs" icon="i-lucide-x" class="max-sm:min-h-11 pointer-coarse:min-h-11" :label="t('payment.admin.rejectRefund')" :data-testid="`reject-refund-order-${row.id}`" @click="openRejectRefundDialog(row)" />
            </template>
            <UButton v-else-if="row.status === 'REFUND_FAILED'" color="primary" variant="ghost" size="xs" icon="i-lucide-rotate-cw" class="max-sm:min-h-11 pointer-coarse:min-h-11" :label="t('payment.admin.retryRefund')" @click="openRefundDialog(row)" />
            <UButton
              v-else-if="row.status === 'REFUND_PENDING'"
              color="warning"
              variant="ghost"
              size="xs"
              icon="i-lucide-refresh-cw"
              class="max-sm:min-h-11 pointer-coarse:min-h-11"
              :disabled="refundQueryingIds.has(row.id)"
              :ui="{ leadingIcon: refundQueryingIds.has(row.id) ? 'animate-spin' : '' }"
              :label="t('payment.admin.queryRefundStatus')"
              @click="handleQueryRefund(row)"
            />
            <UButton
              v-else-if="row.status === 'COMPLETED' || row.status === 'PARTIALLY_REFUNDED'"
              color="error"
              variant="ghost"
              size="xs"
              icon="i-lucide-circle-dollar-sign"
              class="max-sm:min-h-11 pointer-coarse:min-h-11"
              :label="t('payment.admin.refund')"
              @click="openRefundDialog(row)"
            />
          </div>
        </template>
      </OrderTable>
      <Pagination v-if="orderPagination.total > 0" :page="orderPagination.page" :total="orderPagination.total" :page-size="orderPagination.page_size" @update:page="handleOrderPageChange" @update:pageSize="handleOrderPageSizeChange" />
    </div>

    <!-- Shared Order Detail Dialog (admin scope — injects super-admin approve/reject controls) -->
    <OrderDetailDialog
      scope="admin"
      :show="showDetailDialog"
      :order="selectedOrder"
      :audit-logs="orderAuditLogs"
      @close="closeDetailDialog"
    >
      <template #footer>
        <template v-if="selectedOrder?.status === 'REFUND_REQUESTED'">
          <UButton
            color="error"
            variant="soft"
            icon="i-lucide-x"
            :label="t('payment.admin.rejectRefund')"
            data-testid="detail-reject-refund-btn"
            @click="openRejectFromDetail"
          />
          <UButton
            color="primary"
            icon="i-lucide-check"
            :label="t('payment.admin.approveRefund')"
            data-testid="detail-approve-refund-btn"
            @click="openApproveFromDetail"
          />
        </template>
      </template>
    </OrderDetailDialog>

    <!-- Reject Refund Dialog -->
    <BaseDialog :show="showRejectDialog" :title="t('payment.admin.rejectRefundTitle')" width="normal" @close="closeRejectRefundDialog">
      <div v-if="rejectTargetOrder" class="space-y-4" data-testid="admin-reject-refund-dialog">
        <dl class="space-y-1 text-sm">
          <div class="flex justify-between gap-2">
            <dt class="text-muted">{{ t('payment.orders.orderId') }}</dt>
            <dd class="font-mono text-highlighted">#{{ rejectTargetOrder.id }}</dd>
          </div>
          <div class="flex justify-between gap-2">
            <dt class="text-muted">{{ t('payment.orders.orderNo') }}</dt>
            <dd class="font-mono text-highlighted wrap-anywhere">{{ rejectTargetOrder.out_trade_no }}</dd>
          </div>
          <div v-if="rejectTargetOrder.refund_amount" class="flex justify-between gap-2">
            <dt class="text-muted">{{ t('payment.admin.refundAmount') }}</dt>
            <dd class="font-medium tabular-nums text-warning">{{ creditedAmountSymbol }}{{ rejectTargetOrder.refund_amount.toFixed(2) }}</dd>
          </div>
        </dl>
        <UAlert
          v-if="rejectTargetOrder.refund_request_reason"
          color="info"
          variant="subtle"
          icon="i-lucide-info"
          :title="t('payment.admin.refundRequestReason')"
          :description="rejectTargetOrder.refund_request_reason"
        />
        <UForm id="reject-refund-form" :state="{ reason: rejectReason }" @submit="handleRejectRefund">
          <UFormField :label="t('payment.admin.rejectReason')" required>
            <UTextarea
              v-model="rejectReason"
              :rows="3"
              maxlength="500"
              required
              class="w-full"
              :placeholder="t('payment.admin.rejectReasonPlaceholder')"
              data-testid="reject-refund-reason-input"
            />
          </UFormField>
        </UForm>
      </div>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="closeRejectRefundDialog" />
          <UButton
            type="submit"
            form="reject-refund-form"
            color="error"
            :loading="rejectSubmitting"
            :disabled="rejectSubmitting || !rejectReason.trim()"
            :label="rejectSubmitting ? t('common.processing') : t('payment.admin.confirmRejectRefund')"
            data-testid="confirm-reject-refund-btn"
          />
        </div>
      </template>
    </BaseDialog>

    <AdminRefundDialog :show="showRefundDialog" :order="selectedOrder" :submitting="refundSubmitting" :require-force="refundRequireForce" :warning="refundWarning" @confirm="handleRefund" @cancel="closeRefundDialog" />
  </AppLayout>
  <TotpStepUpDialog :controller="stepUp" />
</template>

<script setup lang="ts">
import { ref, reactive, computed, onMounted, onUnmounted, watch } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import { adminPaymentAPI } from '@/api/admin/payment'
import { extractI18nErrorMessage } from '@/utils/apiError'
import type { PaymentOrder } from '@/types/payment'
import AppLayout from '@/components/layout/AppLayout.vue'
import AdminPageHeader from '@/components/admin/page/AdminPageHeader.vue'
import PageToolbar from '@/components/layout/PageToolbar.vue'
import Pagination from '@/components/common/Pagination.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Select from '@/components/common/Select.vue'
import AdminRowAction from '@/components/admin/page/AdminRowAction.vue'
import AdminRefundDialog from '@/components/admin/payment/AdminRefundDialog.vue'
import OrderDetailDialog from '@/components/admin/payment/OrderDetailDialog.vue'
import OrderTable from '@/components/payment/OrderTable.vue'
import { currencySymbol } from '@/components/payment/currency'
import {
  buildOrderPaymentTypeFilterOptions,
  buildOrderStatusFilterOptions,
  buildOrderTypeFilterOptions,
  type OrderAuditLogEntry,
} from '@/components/payment/orderHelpers'
import TotpStepUpDialog from '@/components/auth/TotpStepUpDialog.vue'
import { useStepUp, isStepUpBlocked, isStepUpCancelled, stepUpBlockReason } from '@/composables/useStepUp'
import { useDelayedLoading } from '@/composables/useDelayedLoading'
import { getViewCache, getViewCacheGeneration, invalidateViewCache, isViewCacheGenerationCurrent, setViewCache } from '@/utils/viewCache'

const { t } = useI18n()
const route = useRoute()
const appStore = useAppStore()
// 退款/退款确认会改变资金状态：后端要求 step-up 二次验证，这里负责弹码并重试一次。
const stepUp = useStepUp()

function readRouteSearchQuery(): string {
  const raw = route?.query?.search
  if (Array.isArray(raw)) {
    return typeof raw[0] === 'string' ? raw[0].trim() : ''
  }
  return typeof raw === 'string' ? raw.trim() : ''
}

interface AdminOrdersInitCache {
  items: PaymentOrder[]
  total: number
  pageSize: number
}

const ORDERS_CACHE_KEY = 'admin:orders:init'
const initialRouteSearch = readRouteSearchQuery()
const cachedOrders = initialRouteSearch ? null : getViewCache<AdminOrdersInitCache>(ORDERS_CACHE_KEY)

const ordersLoading = ref(false)
const hasLoadedOnce = ref(Boolean(cachedOrders))
const orders = ref<PaymentOrder[]>(cachedOrders?.items ?? [])
const orderSearch = ref(initialRouteSearch)
const orderFilters = reactive({ status: '', payment_type: '', order_type: '' })
const orderPagination = reactive({
  page: 1,
  page_size: cachedOrders?.pageSize ?? 20,
  total: cachedOrders?.total ?? 0,
})
const tableLoading = useDelayedLoading(ordersLoading, {
  delayMs: 180,
  hasData: () => hasLoadedOnce.value || orders.value.length > 0,
})
const selectedOrder = ref<PaymentOrder | null>(null)
const showDetailDialog = ref(false)
const showRefundDialog = ref(false)
const refundSubmitting = ref(false)
const refundRequireForce = ref(false)
const refundWarning = ref('')
const showRejectDialog = ref(false)
const rejectTargetOrder = ref<PaymentOrder | null>(null)
const rejectReason = ref('')
const rejectSubmitting = ref(false)
const refundQueryingIds = ref(new Set<number>())
const orderAuditLogs = ref<OrderAuditLogEntry[]>([])
const creditedAmountSymbol = currencySymbol('USD')

let debounceTimer: ReturnType<typeof setTimeout> | null = null
let detailRequestSeq = 0
function clearDebounceTimer() {
  if (debounceTimer) {
    clearTimeout(debounceTimer)
    debounceTimer = null
  }
}
function handleFilterChange() {
  clearDebounceTimer()
  orderPagination.page = 1
  return loadOrders()
}
function debounceLoadOrders() {
  clearDebounceTimer()
  debounceTimer = setTimeout(() => {
    debounceTimer = null
    void handleFilterChange()
  }, 300)
}

const isDefaultOrdersQuery = () => (
  orderPagination.page === 1 &&
  !orderSearch.value &&
  !orderFilters.status &&
  !orderFilters.payment_type &&
  !orderFilters.order_type
)

let ordersRequestSeq = 0

async function fetchOrders(silent = false) {
  const seq = ++ordersRequestSeq
  const cacheGen = getViewCacheGeneration()
  const wasDefaultQuery = isDefaultOrdersQuery()
  const isSilent = silent === true && hasLoadedOnce.value
  if (!isSilent) {
    ordersLoading.value = true
  }
  try {
    const res = await adminPaymentAPI.getOrders({
      page: orderPagination.page, page_size: orderPagination.page_size,
      keyword: orderSearch.value || undefined, status: orderFilters.status || undefined,
      payment_type: orderFilters.payment_type || undefined, order_type: orderFilters.order_type || undefined,
    })
    if (seq !== ordersRequestSeq || !isViewCacheGenerationCurrent(cacheGen)) return
    orders.value = res.data.items || []
    orderPagination.total = res.data.total || 0
    if (res.data.page_size > 0) orderPagination.page_size = res.data.page_size
    hasLoadedOnce.value = true
    if (wasDefaultQuery && isDefaultOrdersQuery()) {
      setViewCache<AdminOrdersInitCache>(ORDERS_CACHE_KEY, {
        items: orders.value,
        total: orderPagination.total,
        pageSize: orderPagination.page_size,
      }, { generation: cacheGen })
    }
  } catch (err: unknown) {
    if (seq !== ordersRequestSeq || !isViewCacheGenerationCurrent(cacheGen)) return
    if (!isSilent) {
      appStore.showError(extractI18nErrorMessage(err, t, 'payment.errors', t('common.error')))
    }
  } finally {
    if (seq === ordersRequestSeq) {
      ordersLoading.value = false
    }
  }
}

function loadOrders() { return fetchOrders(false) }

function handleOrderPageChange(page: number) { orderPagination.page = page; loadOrders() }
function handleOrderPageSizeChange(size: number) { orderPagination.page_size = size; orderPagination.page = 1; loadOrders() }

const statusFilterOptions = computed(() => buildOrderStatusFilterOptions(t))
const paymentTypeFilterOptions = computed(() => buildOrderPaymentTypeFilterOptions(t))
const orderTypeFilterOptions = computed(() => buildOrderTypeFilterOptions(t))

async function showOrderDetail(order: PaymentOrder) {
  const seq = ++detailRequestSeq
  selectedOrder.value = order
  orderAuditLogs.value = []
  showDetailDialog.value = true
  try {
    const res = await adminPaymentAPI.getOrder(order.id)
    if (seq !== detailRequestSeq || selectedOrder.value?.id !== order.id || !showDetailDialog.value) return
    selectedOrder.value = res.data.order
    orderAuditLogs.value = res.data.auditLogs
  } catch (_err: unknown) { /* keep cached order data */ }
}

function closeDetailDialog() {
  detailRequestSeq++
  showDetailDialog.value = false
}

async function handleCancelOrder(order: PaymentOrder) {
  try { await adminPaymentAPI.cancelOrder(order.id); invalidateViewCache('admin:orders'); appStore.showSuccess(t('payment.admin.orderCancelled')); loadOrders() }
  catch (err: unknown) { appStore.showError(extractI18nErrorMessage(err, t, 'payment.errors', t('common.error'))) }
}

async function handleRetryOrder(order: PaymentOrder) {
  try { await adminPaymentAPI.retryRecharge(order.id); invalidateViewCache('admin:orders'); appStore.showSuccess(t('payment.admin.retrySuccess')); loadOrders() }
  catch (err: unknown) { appStore.showError(extractI18nErrorMessage(err, t, 'payment.errors', t('common.error'))) }
}

function openRefundDialog(order: PaymentOrder) {
  detailRequestSeq++
  selectedOrder.value = order
  refundRequireForce.value = false
  refundWarning.value = ''
  showRefundDialog.value = true
}

function closeRefundDialog() {
  detailRequestSeq++
  showRefundDialog.value = false
  refundRequireForce.value = false
  refundWarning.value = ''
}

function openRejectRefundDialog(order: PaymentOrder) {
  rejectTargetOrder.value = order
  rejectReason.value = ''
  showRejectDialog.value = true
}

function closeRejectRefundDialog() {
  showRejectDialog.value = false
  rejectTargetOrder.value = null
  rejectReason.value = ''
}

function openApproveFromDetail() {
  if (!selectedOrder.value) return
  detailRequestSeq++
  const target = selectedOrder.value
  showDetailDialog.value = false
  openRefundDialog(target)
}

function openRejectFromDetail() {
  if (!selectedOrder.value) return
  detailRequestSeq++
  const target = selectedOrder.value
  showDetailDialog.value = false
  openRejectRefundDialog(target)
}

async function handleRejectRefund() {
  if (!rejectTargetOrder.value || rejectSubmitting.value) return
  const reason = rejectReason.value.trim()
  if (!reason) return
  rejectSubmitting.value = true
  try {
    const orderID = rejectTargetOrder.value.id
    const expectedAuditID = rejectTargetOrder.value.active_refund_request_audit_id
    await stepUp.run(() =>
      adminPaymentAPI.rejectRefund(orderID, {
        reason,
        ...(expectedAuditID && expectedAuditID > 0 ? { expected_request_audit_id: expectedAuditID } : {}),
      }),
    )
    appStore.showSuccess(t('payment.admin.rejectRefundSuccess'))
    invalidateViewCache('admin:orders')
    closeRejectRefundDialog()
    await loadOrders()
  } catch (err: unknown) {
    if (isStepUpCancelled(err)) return
    if (isStepUpBlocked(err)) {
      appStore.showError(
        stepUpBlockReason(err) === 'STEP_UP_ADMIN_API_KEY_FORBIDDEN'
          ? t('stepUp.adminApiKeyForbidden')
          : t('stepUp.notEnabled')
      )
      return
    }
    appStore.showError(extractI18nErrorMessage(err, t, 'payment.errors', t('common.error')))
  } finally {
    rejectSubmitting.value = false
  }
}

function isRefundPendingWarning(warning: string | undefined): boolean {
  return /pending|处理中|待/.test(String(warning || '').toLowerCase())
}

async function handleRefund(data: { amount: number; reason: string; deduct_balance: boolean; force: boolean }) {
  if (!selectedOrder.value) return
  refundSubmitting.value = true
  try {
    const orderID = selectedOrder.value.id
    const expectedAuditID =
      selectedOrder.value.status === 'REFUND_REQUESTED'
        ? selectedOrder.value.active_refund_request_audit_id
        : undefined
    const res = await stepUp.run(() =>
      adminPaymentAPI.refundOrder(orderID, {
        amount: data.amount,
        reason: data.reason,
        deduct_balance: data.deduct_balance,
        force: data.force,
        ...(expectedAuditID && expectedAuditID > 0 ? { expected_request_audit_id: expectedAuditID } : {}),
      }),
    )
    if (res.data.success) {
      invalidateViewCache('admin:orders')
      appStore.showSuccess(t('payment.admin.refundSuccess'))
      closeRefundDialog()
      loadOrders()
      return
    }
    if (isRefundPendingWarning(res.data.warning)) {
      invalidateViewCache('admin:orders')
      appStore.showSuccess(t('payment.admin.refundPending'))
      closeRefundDialog()
      loadOrders()
      return
    }
    if (res.data.require_force) {
      // Backend needs an explicit force confirmation (e.g. the user spent their
      // balance after requesting the refund). Keep the dialog open and surface
      // the force checkbox instead of dropping the admin back to the list.
      refundRequireForce.value = true
      refundWarning.value = res.data.warning || ''
      return
    }
    appStore.showError(res.data.warning || t('common.error'))
  } catch (err: unknown) {
    if (isStepUpCancelled(err)) return
    if (isStepUpBlocked(err)) {
      appStore.showError(
        stepUpBlockReason(err) === 'STEP_UP_ADMIN_API_KEY_FORBIDDEN'
          ? t('stepUp.adminApiKeyForbidden')
          : t('stepUp.notEnabled')
      )
      return
    }
    appStore.showError(extractI18nErrorMessage(err, t, 'payment.errors', t('common.error')))
  } finally { refundSubmitting.value = false }
}

async function handleQueryRefund(order: PaymentOrder) {
  refundQueryingIds.value = new Set(refundQueryingIds.value).add(order.id)
  try {
    const res = await stepUp.run(() => adminPaymentAPI.queryRefund(order.id))
    if (res.data.success) {
      invalidateViewCache('admin:orders')
      appStore.showSuccess(t('payment.admin.refundSuccess'))
    } else if (isRefundPendingWarning(res.data.warning)) {
      invalidateViewCache('admin:orders')
      appStore.showSuccess(t('payment.admin.refundPending'))
    } else {
      appStore.showError(res.data.warning || t('common.error'))
    }
    loadOrders()
  } catch (err: unknown) {
    if (isStepUpCancelled(err) || isStepUpBlocked(err)) {
      if (isStepUpBlocked(err)) {
        appStore.showError(
          stepUpBlockReason(err) === 'STEP_UP_ADMIN_API_KEY_FORBIDDEN'
            ? t('stepUp.adminApiKeyForbidden')
            : t('stepUp.notEnabled')
        )
      }
    } else {
      appStore.showError(extractI18nErrorMessage(err, t, 'payment.errors', t('common.error')))
    }
  } finally {
    const next = new Set(refundQueryingIds.value)
    next.delete(order.id)
    refundQueryingIds.value = next
  }
}

watch(
  () => route?.query?.search,
  () => {
    const nextSearch = readRouteSearchQuery()
    if (nextSearch === orderSearch.value) return
    clearDebounceTimer()
    orderSearch.value = nextSearch
    orderPagination.page = 1
    void loadOrders()
  },
)

onMounted(() => void fetchOrders(hasLoadedOnce.value))
onUnmounted(() => {
  detailRequestSeq++
  clearDebounceTimer()
})
</script>
