<template>
  <div class="space-y-4" data-testid="subsite-panel-orders">
    <div class="surface-card overflow-hidden">
      <AdminOrderTable
        ref="orderTableRef"
        mode="subsite"
        :orders="orders"
        :loading="loading"
        :page="query.page"
        :page-size="query.page_size"
        :total="total"
        :read-only="readOnly"
        :show-export="true"
        :exporting="exportingCsv"
        @filter="handleTableFilter"
        @refresh="refresh"
        @export-csv="handleExportCsv"
        @copy="copyValue"
        @detail="openDetailDialog"
        @update:page="handlePageChange"
        @update:page-size="handlePageSizeChange"
      >
        <template #actions="{ row }">
          <div class="flex flex-wrap items-center justify-end gap-1">
            <AdminRowAction
              :label="t('common.view')"
              icon="eye"
              :data-testid="`view-order-${row.id}`"
              @click="openDetailDialog(row)"
            />
            <template v-if="row.status === 'REFUND_REQUESTED'">
              <UBadge
                color="warning"
                variant="subtle"
                size="xs"
                class="tabular-nums"
                :label="
                  Number(row.refund_amount || 0) > 0
                    ? `${t('subsiteAdmin.finance.ordersRefundRequestedBadge')} · ${formatSubsiteUsd(row.refund_amount)}`
                    : t('subsiteAdmin.finance.ordersRefundRequestedBadge')
                "
                :data-testid="`order-refund-requested-badge-${row.id}`"
              />
            </template>
            <UButton
              v-else-if="canRequestRefund(row)"
              color="warning"
              variant="ghost"
              size="xs"
              icon="i-lucide-rotate-ccw"
              class="max-sm:min-h-11 pointer-coarse:min-h-11"
              :disabled="readOnly"
              :label="t('subsiteAdmin.finance.ordersRequestRefund')"
              :data-testid="`request-refund-order-${row.id}`"
              @click="openRefundRequestDialog(row)"
            />
          </div>
        </template>
      </AdminOrderTable>
    </div>

    <!-- Shared Order Detail Dialog (subsite scope — Channel C refund request only, zero direct refund controls) -->
    <OrderDetailDialog
      scope="subsite"
      :show="detailDialogOpen"
      :order="detailOrder"
      :loading="detailLoading"
      :user-balance="detailUserBalance"
      :audit-logs="detailAuditLogs"
      :rejection-info="detailRejectionInfo"
      @close="closeDetailDialog"
      @copy="copyValue"
    >
      <template #footer>
        <UButton
          v-if="detailOrder && canRequestRefund(detailOrder)"
          color="warning"
          icon="i-lucide-rotate-ccw"
          :disabled="readOnly"
          :label="t('subsiteAdmin.finance.ordersRequestRefund')"
          data-testid="detail-request-refund-btn"
          @click="openRequestFromDetail"
        />
      </template>
    </OrderDetailDialog>

    <!-- Channel C: Submit Online Order Refund Request Dialog (Platform Super-Admin Approval Required) -->
    <BaseDialog
      :show="requestDialogOpen"
      :title="t('subsiteAdmin.finance.ordersRefundRequestTitle')"
      width="normal"
      @close="closeRefundRequestDialog"
    >
      <UForm
        v-if="requestTargetOrder"
        id="subsite-refund-request-form"
        :state="requestForm"
        class="space-y-4"
        data-testid="subsite-refund-request-dialog"
        @submit="handleRefundRequestSubmit"
      >
        <UAlert
          color="info"
          variant="subtle"
          icon="i-lucide-shield-check"
          :description="t('subsiteAdmin.finance.ordersRefundRequestNote')"
          data-testid="refund-request-platform-note"
        />

        <dl class="space-y-1.5 rounded-lg border border-default bg-elevated/40 p-3 text-sm">
          <div class="flex justify-between gap-2">
            <dt class="text-muted">{{ t('payment.orders.orderId') }}</dt>
            <dd class="font-mono text-highlighted">#{{ requestTargetOrder.id }}</dd>
          </div>
          <div class="flex justify-between gap-2">
            <dt class="text-muted">{{ t('payment.orders.orderNo') }}</dt>
            <dd class="font-mono text-highlighted wrap-anywhere">{{ requestTargetOrder.out_trade_no }}</dd>
          </div>
          <div class="flex justify-between gap-2">
            <dt class="text-muted">{{ t('payment.orders.creditedAmount') }}</dt>
            <dd class="font-medium tabular-nums text-highlighted">{{ formatSubsiteUsd(requestTargetOrder.amount) }}</dd>
          </div>
          <div class="flex justify-between gap-2">
            <dt class="text-muted">{{ t('payment.orders.payAmount') }}</dt>
            <dd class="font-medium tabular-nums text-highlighted">
              {{ currencySymbol(requestTargetOrder.currency) }}{{ Number(requestTargetOrder.pay_amount || 0).toFixed(2) }}
            </dd>
          </div>
          <div v-if="requestAlreadySettled > 0" class="flex justify-between gap-2">
            <dt class="text-muted">{{ t('subsiteAdmin.finance.ordersSettledRefunded') }}</dt>
            <dd class="font-medium tabular-nums text-error">{{ formatSubsiteUsd(requestAlreadySettled) }}</dd>
          </div>
          <div v-if="requestUserBalance != null" class="flex justify-between gap-2">
            <dt class="text-muted">{{ t('payment.admin.userBalance') }}</dt>
            <dd class="font-medium tabular-nums text-highlighted">{{ formatSubsiteUsd(requestUserBalance) }}</dd>
          </div>
        </dl>

        <UFormField
          :label="t('subsiteAdmin.finance.ordersRefundRequestAmount')"
          :help="`${t('payment.admin.maxRefundable')}: ${formatSubsiteUsd(requestMaxRefundable)}`"
          required
        >
          <UInput
            v-model.number="requestForm.amount"
            type="number"
            step="0.01"
            min="0.01"
            :max="requestMaxRefundable"
            :disabled="requestMaxRefundable <= 0"
            required
            class="w-full"
            data-testid="refund-request-amount-input"
            @update:model-value="requestAmountDirty = true"
          >
            <template #leading><span class="text-muted">$</span></template>
          </UInput>
        </UFormField>

        <UAlert
          v-if="requestBalanceInsufficient"
          color="error"
          variant="subtle"
          icon="i-lucide-ban"
          :description="
            t('subsiteAdmin.finance.ordersRefundRequestBalanceInsufficient', {
              required: formatSubsiteUsd(requestForm.amount),
              available: formatSubsiteUsd(requestUserBalance ?? 0),
            })
          "
          data-testid="refund-request-insufficient-balance-alert"
        />

        <UFormField :label="t('subsiteAdmin.finance.ordersRefundRequestReason')" required>
          <UTextarea
            v-model="requestForm.reason"
            :rows="3"
            maxlength="500"
            required
            class="w-full"
            :placeholder="t('subsiteAdmin.finance.ordersRefundRequestReasonPlaceholder')"
            data-testid="refund-request-reason-input"
          />
        </UFormField>
      </UForm>

      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="closeRefundRequestDialog" />
          <UButton
            type="submit"
            form="subsite-refund-request-form"
            color="warning"
            :loading="requestSubmitting"
            :disabled="requestSubmitDisabled"
            :label="requestSubmitting ? t('common.processing') : t('subsiteAdmin.finance.ordersRefundRequestSubmit')"
            data-testid="refund-request-submit-btn"
          />
        </div>
      </template>
    </BaseDialog>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { downloadBlob } from '@/utils/downloadBlob'
import AdminRowAction from '@/components/admin/page/AdminRowAction.vue'
import AdminOrderTable from '@/components/admin/payment/AdminOrderTable.vue'
import OrderDetailDialog from '@/components/admin/payment/OrderDetailDialog.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import { currencySymbol } from '@/components/payment/currency'
import {
  canRequestOrderRefund as canRequestRefund,
  remainingRefundable,
  settledRefundAmount,
} from '@/components/payment/orderHelpers'
import { useClipboard } from '@/composables/useClipboard'
import { useAppStore } from '@/stores/app'
import {
  subsiteAdminAPI,
  type SubsiteOrderAuditLog,
  type SubsiteOrderItem,
} from '@/api/subsiteAdmin'
import { extractApiErrorCode, extractI18nErrorMessage } from '@/utils/apiError'
import { buildCsvContent } from '@/utils/csv'
import { isStepUpBlocked, isStepUpCancelled, stepUpBlockReason } from '@/utils/stepUpErrors'
import { extractSubsiteErrorMessage, formatSubsiteUsd } from '@/utils/subsiteFormat'

const MAX_ORDER_EXPORT_ROWS = 2000
const ORDER_EXPORT_PAGE_SIZE = 100

const props = withDefaults(
  defineProps<{
    readOnly?: boolean
  }>(),
  {
    readOnly: false,
  },
)

const emit = defineEmits<{
  (e: 'updated'): void
}>()

const { t, te } = useI18n()
const appStore = useAppStore()
const { copyToClipboard } = useClipboard()

const orderTableRef = ref<InstanceType<typeof AdminOrderTable> | null>(null)
const loading = ref(false)
const loaded = ref(false)
const exportingCsv = ref(false)
const orders = ref<SubsiteOrderItem[]>([])
const total = ref(0)
const query = reactive({
  page: 1,
  page_size: 20,
  search: '',
  status: '',
  payment_type: '',
})

const detailDialogOpen = ref(false)
const detailLoading = ref(false)
const detailOrder = ref<SubsiteOrderItem | null>(null)
const detailUserBalance = ref<number | null>(null)
const detailAuditLogs = ref<SubsiteOrderAuditLog[]>([])
interface OrderFilterSnapshot {
  search: string
  status: string
  payment_type: string
}

let detailLookupSeq = 0
let listLoadSeq = 0
let lastLoadedFilters: OrderFilterSnapshot | null = null
let lastLoadedPage: number | null = null

const requestDialogOpen = ref(false)
const requestTargetOrder = ref<SubsiteOrderItem | null>(null)
const requestUserBalance = ref<number | null>(null)
const requestSubmitting = ref(false)
const requestIdempotencyKey = ref('')
let requestLookupSeq = 0
let requestAmountDirty = false
const requestForm = reactive({
  amount: 0,
  reason: '',
})

function generateIdempotencyKey(): string {
  return globalThis.crypto?.randomUUID?.() ?? `req-${Date.now()}-${Math.random().toString(36).slice(2, 10)}`
}

const requestAlreadySettled = computed(() => settledRefundAmount(requestTargetOrder.value))
const requestMaxRefundable = computed(() => remainingRefundable(requestTargetOrder.value))
const requestBalanceInsufficient = computed(() => {
  const order = requestTargetOrder.value
  if (!order || order.order_type !== 'balance' || requestUserBalance.value == null) return false
  const amt = Number(requestForm.amount)
  if (!Number.isFinite(amt) || amt <= 0) return false
  return amt > requestUserBalance.value + 1e-6
})
const requestSubmitDisabled = computed(() => {
  if (props.readOnly || requestSubmitting.value || requestMaxRefundable.value <= 0) return true
  if (requestBalanceInsufficient.value) return true
  const amt = Number(requestForm.amount)
  if (!Number.isFinite(amt) || amt <= 0 || amt > requestMaxRefundable.value + 1e-6) return true
  return !requestForm.reason.trim()
})

const detailRejectionInfo = computed<{ reason: string; rejectedAt: string | null } | null>(() => {
  const order = detailOrder.value
  if (!order) return null
  if (order.status !== 'COMPLETED' && order.status !== 'PARTIALLY_REFUNDED') return null
  if (order.refund_decision && order.refund_decision !== 'rejected') return null
  if (order.refund_reject_reason || order.refund_decision === 'rejected') {
    return {
      reason: order.refund_reject_reason || '',
      rejectedAt: order.refund_rejected_at ?? null,
    }
  }
  const latestRejected = detailAuditLogs.value.find(
    (entry) => entry.action === 'REFUND_REJECTED' || entry.action.startsWith('REFUND_REJECTED_'),
  )
  if (!latestRejected) return null
  let parsedReason = ''
  if (latestRejected.detail) {
    try {
      const parsed = JSON.parse(latestRejected.detail) as Record<string, unknown>
      if (typeof parsed.reason === 'string') parsedReason = parsed.reason
      else if (typeof parsed.rejectedReason === 'string') parsedReason = parsed.rejectedReason
    } catch {
      parsedReason = latestRejected.detail
    }
  }
  return {
    reason: parsedReason,
    rejectedAt: latestRejected.created_at || null,
  }
})

function extractOrderErrorMessage(error: unknown, fallback: string): string {
  if (isStepUpBlocked(error)) {
    return stepUpBlockReason(error) === 'STEP_UP_ADMIN_API_KEY_FORBIDDEN'
      ? t('stepUp.adminApiKeyForbidden')
      : t('stepUp.notEnabled')
  }
  const translateWithTe = Object.assign(
    (key: string, params?: Record<string, unknown>) => (params ? t(key, params) : t(key)),
    typeof te === 'function' ? { te } : {},
  )
  const code = extractApiErrorCode(error)
  if (code) {
    const subsiteKey = `subsiteAdmin.errors.${code}`
    if ((typeof te === 'function' && te(subsiteKey)) || t(subsiteKey) !== subsiteKey) {
      return extractI18nErrorMessage(error, translateWithTe, 'subsiteAdmin.errors', fallback)
    }
    const paymentKey = `payment.errors.${code}`
    if ((typeof te === 'function' && te(paymentKey)) || t(paymentKey) !== paymentKey) {
      return extractI18nErrorMessage(error, translateWithTe, 'payment.errors', fallback)
    }
  }
  return extractSubsiteErrorMessage(error, fallback, translateWithTe)
}

function copyValue(value: string) {
  if (!value) return
  void copyToClipboard(value)
}

async function loadOrders() {
  const seq = ++listLoadSeq
  loading.value = true
  const reqPage = query.page
  const reqPageSize = query.page_size
  const reqFilters: OrderFilterSnapshot = {
    search: query.search.trim(),
    status: query.status,
    payment_type: query.payment_type,
  }
  try {
    const res = await subsiteAdminAPI.listOrders({
      page: reqPage,
      page_size: reqPageSize,
      ...(reqFilters.search ? { search: reqFilters.search } : {}),
      ...(reqFilters.status ? { status: reqFilters.status } : {}),
      ...(reqFilters.payment_type ? { payment_type: reqFilters.payment_type } : {}),
    })
    if (seq !== listLoadSeq) return
    orders.value = res.items || []
    total.value = res.total ?? orders.value.length
    lastLoadedFilters = reqFilters
    lastLoadedPage = reqPage
    loaded.value = true
  } catch (error) {
    if (seq !== listLoadSeq) return
    appStore.showError(extractOrderErrorMessage(error, t('common.unknownError')))
  } finally {
    if (seq === listLoadSeq) {
      loading.value = false
    }
  }
}

async function ensureLoaded() {
  if (loaded.value || loading.value) return
  await loadOrders()
}

onMounted(() => {
  void ensureLoaded()
})

async function refresh() {
  await loadOrders()
}

function handleTableFilter(next: { keyword?: string; status?: string; payment_type?: string }) {
  query.search = next.keyword ?? ''
  query.status = next.status ?? ''
  query.payment_type = next.payment_type ?? ''
  query.page = 1
  void loadOrders()
}

async function handleExportCsv() {
  if (exportingCsv.value) return
  exportingCsv.value = true
  try {
    const exportFilters: OrderFilterSnapshot = {
      search: query.search.trim(),
      status: query.status,
      payment_type: query.payment_type,
    }
    const canReuseCachedRows =
      loaded.value &&
      lastLoadedPage === 1 &&
      query.page === 1 &&
      orders.value.length >= total.value &&
      lastLoadedFilters !== null &&
      lastLoadedFilters.search === exportFilters.search &&
      lastLoadedFilters.status === exportFilters.status &&
      lastLoadedFilters.payment_type === exportFilters.payment_type

    let rows: SubsiteOrderItem[] = []
    if (canReuseCachedRows) {
      rows = [...orders.value]
    } else {
      const seenIds = new Set<number>()
      let cursorCreatedAt: string | undefined
      let cursorId: number | undefined
      while (rows.length < MAX_ORDER_EXPORT_ROWS) {
        const res = await subsiteAdminAPI.listOrders({
          page: 1,
          page_size: ORDER_EXPORT_PAGE_SIZE,
          ...(cursorCreatedAt && cursorId !== undefined && cursorId > 0
            ? { before_created_at: cursorCreatedAt, before_id: cursorId }
            : {}),
          ...(exportFilters.search ? { search: exportFilters.search } : {}),
          ...(exportFilters.status ? { status: exportFilters.status } : {}),
          ...(exportFilters.payment_type ? { payment_type: exportFilters.payment_type } : {}),
        })
        const items = res.items || []
        if (items.length === 0) break
        let addedCount = 0
        for (const item of items) {
          if (seenIds.has(item.id)) continue
          seenIds.add(item.id)
          rows.push(item)
          addedCount += 1
          if (rows.length >= MAX_ORDER_EXPORT_ROWS) break
        }
        if (
          rows.length >= MAX_ORDER_EXPORT_ROWS ||
          items.length < ORDER_EXPORT_PAGE_SIZE ||
          addedCount === 0
        ) {
          break
        }
        const lastItem = items[items.length - 1]
        if (!lastItem?.created_at || !lastItem.id) {
          break
        }
        cursorCreatedAt = lastItem.created_at
        cursorId = lastItem.id
      }
    }

    if (rows.length === 0) {
      appStore.showInfo(t('subsiteAdmin.finance.ordersExportEmpty'))
      return
    }

    const csv = buildCsvContent(
      [
        'id',
        'out_trade_no',
        'user_id',
        'user_email',
        'order_type',
        'credited_usd',
        'settled_refund_usd',
        'subsite_commission_reversed_usd',
        'pay_amount',
        'currency',
        'fee_rate',
        'payment_type',
        'status',
        'created_at',
      ],
      rows.map((row) => [
        row.id,
        row.out_trade_no || '',
        row.user_id,
        row.user_email || row.user_name || '',
        row.order_type || 'balance',
        Number(row.amount || 0).toFixed(2),
        settledRefundAmount(row).toFixed(2),
        Number(row.subsite_commission_reversed || 0).toFixed(2),
        Number(row.pay_amount || 0).toFixed(2),
        row.currency || 'CNY',
        Number(row.fee_rate || 0),
        row.payment_type || '',
        row.status || '',
        row.created_at || '',
      ]),
    )

    const stamp = new Date().toISOString().replace(/[:.]/g, '-').slice(0, 19)
    downloadBlob(new Blob([csv], { type: 'text/csv;charset=utf-8' }), `subsite_orders_${stamp}.csv`)
    appStore.showSuccess(t('subsiteAdmin.finance.ordersExportSuccess'))
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractOrderErrorMessage(error, t('subsiteAdmin.finance.ordersExportFailed')))
  } finally {
    exportingCsv.value = false
  }
}

function handlePageChange(page: number) {
  query.page = page
  void loadOrders()
}

function handlePageSizeChange(pageSize: number) {
  query.page_size = pageSize
  query.page = 1
  void loadOrders()
}

async function openDetailDialog(row: SubsiteOrderItem) {
  const seq = ++detailLookupSeq
  const targetOrderId = row.id
  detailOrder.value = row
  detailUserBalance.value = null
  detailAuditLogs.value = []
  detailDialogOpen.value = true
  detailLoading.value = true
  try {
    const detail = await subsiteAdminAPI.getOrder(targetOrderId)
    if (seq !== detailLookupSeq || !detailDialogOpen.value || detailOrder.value?.id !== targetOrderId) {
      return
    }
    if (detail?.order) {
      detailOrder.value = detail.order
    }
    detailUserBalance.value = detail?.user_balance ?? null
    detailAuditLogs.value = detail?.auditLogs ?? detail?.audit_logs ?? []
  } catch (error) {
    if (seq !== detailLookupSeq || !detailDialogOpen.value || detailOrder.value?.id !== targetOrderId) {
      return
    }
    appStore.showError(extractOrderErrorMessage(error, t('common.unknownError')))
  } finally {
    if (seq === detailLookupSeq && detailOrder.value?.id === targetOrderId) {
      detailLoading.value = false
    }
  }
}

function closeDetailDialog() {
  detailLookupSeq++
  detailDialogOpen.value = false
  detailLoading.value = false
}

async function openRefundRequestDialog(row: SubsiteOrderItem) {
  const seq = ++requestLookupSeq
  const targetOrderId = row.id
  requestTargetOrder.value = row
  requestUserBalance.value = null
  requestIdempotencyKey.value = generateIdempotencyKey()
  requestAmountDirty = false
  requestForm.amount = remainingRefundable(row)
  requestForm.reason = ''
  requestDialogOpen.value = true
  try {
    const detail = await subsiteAdminAPI.getOrder(targetOrderId)
    if (seq !== requestLookupSeq || !requestDialogOpen.value || requestTargetOrder.value?.id !== targetOrderId) {
      return
    }
    if (detail?.order) {
      requestTargetOrder.value = detail.order
      if (!requestAmountDirty) {
        requestForm.amount = remainingRefundable(detail.order)
      }
    }
    if (detail?.user_balance != null) {
      requestUserBalance.value = detail.user_balance
    } else {
      const userRes = await subsiteAdminAPI.getUser(row.user_id)
      if (seq !== requestLookupSeq || !requestDialogOpen.value || requestTargetOrder.value?.id !== targetOrderId) {
        return
      }
      requestUserBalance.value = userRes?.balance ?? null
    }
  } catch {
    if (seq !== requestLookupSeq || !requestDialogOpen.value || requestTargetOrder.value?.id !== targetOrderId) {
      return
    }
    // Keep cached row when detail lookup is unavailable
  }
}

function openRequestFromDetail() {
  if (!detailOrder.value) return
  const target = detailOrder.value
  closeDetailDialog()
  void openRefundRequestDialog(target)
}

function closeRefundRequestDialog() {
  requestLookupSeq++
  requestAmountDirty = false
  requestDialogOpen.value = false
  requestTargetOrder.value = null
  requestUserBalance.value = null
  requestIdempotencyKey.value = ''
  requestForm.amount = 0
  requestForm.reason = ''
}

onUnmounted(() => {
  listLoadSeq++
  detailLookupSeq++
  requestLookupSeq++
})

async function handleRefundRequestSubmit() {
  if (!requestTargetOrder.value || requestSubmitDisabled.value) return
  const reason = requestForm.reason.trim()
  const amount = Number(Number(requestForm.amount).toFixed(2))
  if (!reason || !Number.isFinite(amount) || amount <= 0) return
  if (!requestIdempotencyKey.value) {
    requestIdempotencyKey.value = generateIdempotencyKey()
  }
  requestSubmitting.value = true
  try {
    await subsiteAdminAPI.requestOrderRefund(requestTargetOrder.value.id, {
      amount,
      reason,
      idempotency_key: requestIdempotencyKey.value,
    })
    appStore.showSuccess(t('subsiteAdmin.finance.ordersRefundRequestSuccess'))
    closeRefundRequestDialog()
    await loadOrders()
    emit('updated')
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractOrderErrorMessage(error, t('common.unknownError')))
  } finally {
    requestSubmitting.value = false
  }
}

function filterBySearch(search: string) {
  const trimmed = search.trim()
  query.search = trimmed
  query.status = ''
  query.payment_type = ''
  query.page = 1
  orderTableRef.value?.setSearchQuery?.(trimmed)
  void loadOrders()
}

defineExpose({
  ensureLoaded,
  refresh,
  filterBySearch,
})
</script>
