<template>
  <div id="crypto-panel-shared-orders" class="crypto-shared-orders flex flex-col gap-4" data-testid="crypto-shared-orders-panel">
    <!-- 4 KPI summary cards -->
    <UPageGrid class="grid-cols-2 gap-3 sm:gap-4 lg:grid-cols-4 lg:gap-px">
      <UPageCard
        v-for="stat in kpiCards"
        :key="stat.key"
        :icon="stat.icon"
        :title="t(stat.label)"
        variant="subtle"
        :ui="statCardUi"
        class="lg:rounded-none first:rounded-l-lg last:rounded-r-lg"
        :data-testid="`shared-kpi-${stat.key}`"
      >
        <span class="text-xl font-semibold tabular-nums text-highlighted break-words sm:text-2xl">{{ stat.value }}</span>
      </UPageCard>
    </UPageGrid>

    <!-- Filter toolbar: Select (no raw <select>) + search + refresh + mobile-accessible column menu -->
    <div class="flex flex-wrap items-center justify-between gap-2">
      <div class="flex min-w-0 flex-1 flex-wrap items-center gap-2">
        <UInput
          v-model="searchQuery"
          data-testid="shared-orders-search"
          icon="i-lucide-search"
          class="w-full min-w-44 sm:max-w-xs"
          :placeholder="t('admin.crypto.sharedOrders.searchPlaceholder')"
          @keyup.enter="applyFilters"
        />
        <Select
          data-testid="shared-orders-status-filter"
          class="w-36"
          :model-value="statusFilter"
          :options="statusOptions"
          :searchable="false"
          :aria-label="t('common.status')"
          @update:model-value="onStatusChange"
        />
        <Select
          data-testid="shared-orders-chain-filter"
          class="w-40"
          :model-value="chainFilter"
          :options="chainOptions"
          :searchable="false"
          :aria-label="t('admin.crypto.chain')"
          @update:model-value="onChainChange"
        />
      </div>

      <div class="flex flex-wrap items-center gap-1.5">
        <UButton
          color="neutral"
          variant="outline"
          icon="i-lucide-search"
          data-testid="shared-orders-search-btn"
          @click="applyFilters"
        >
          {{ t('common.search') }}
        </UButton>
        <UButton
          color="neutral"
          variant="outline"
          icon="i-lucide-refresh-cw"
          data-testid="shared-orders-refresh"
          :loading="loading"
          :disabled="loading"
          @click="loadOrders"
        >
          {{ t('common.refresh') }}
        </UButton>
        <UDropdownMenu :items="columnMenuItems" :content="{ align: 'end' }">
          <UButton
            color="neutral"
            variant="outline"
            icon="i-lucide-settings-2"
            class="max-md:px-2"
            :aria-label="t('admin.crypto.columns')"
            data-testid="shared-orders-columns-trigger"
          >
            <span class="hidden md:inline">{{ t('admin.crypto.columns') }}</span>
          </UButton>
        </UDropdownMenu>
      </div>
    </div>

    <UAlert
      v-if="loadError"
      role="alert"
      color="error"
      variant="subtle"
      icon="i-lucide-circle-alert"
      :title="loadError"
    />

    <!-- Desktop table -->
    <div class="hidden md:block">
      <UTable
        v-model:column-visibility="columnVisibility"
        :data="orders"
        :columns="tableColumns"
        :loading="loading"
        :empty="t('admin.crypto.sharedOrders.empty')"
        :ui="tableUi"
      >
        <template #order_no-cell="{ row }">
          <div class="flex items-center gap-1">
            <span class="font-mono text-xs font-medium text-highlighted" :title="row.original.order_no">
              {{ shortOrderNo(row.original.order_no) }}
            </span>
            <UButton
              color="neutral"
              variant="ghost"
              size="xs"
              square
              class="justify-center"
              :icon="copiedKey === `order-${row.original.id}` ? 'i-lucide-check' : 'i-lucide-copy'"
              :aria-label="t('admin.crypto.sharedOrders.copyOrderNo')"
              @click="copyValue(row.original.order_no, `order-${row.original.id}`)"
            />
          </div>
        </template>

        <template #user-cell="{ row }">
          <div class="min-w-0">
            <p class="text-xs font-medium text-highlighted tabular-nums">#{{ row.original.user_id }}</p>
            <p v-if="row.original.user_email" class="max-w-44 truncate text-xs text-muted" :title="row.original.user_email">
              {{ row.original.user_email }}
            </p>
          </div>
        </template>

        <template #chain_token-cell="{ row }">
          <div class="flex flex-wrap items-center gap-1.5">
            <span class="text-xs font-medium text-highlighted">{{ sharedChainLabel(row.original.chain) }}</span>
            <UBadge color="neutral" variant="outline" size="xs">{{ row.original.token_symbol }}</UBadge>
          </div>
        </template>

        <template #amount-cell="{ row }">
          <div class="tabular-nums">
            <p class="text-xs font-semibold text-highlighted">
              {{ row.original.payable_amount }} {{ row.original.token_symbol }}
            </p>
            <p class="text-[11px] text-muted">
              {{ t('admin.crypto.sharedOrders.baseToPayable', { base: row.original.base_amount, credit: row.original.expected_credit }) }}
            </p>
          </div>
        </template>

        <template #receive_address-cell="{ row }">
          <UButton
            color="neutral"
            variant="link"
            size="xs"
            class="px-0 font-mono"
            :title="row.original.receive_address"
            @click="copyValue(row.original.receive_address, `addr-${row.original.id}`)"
          >
            {{ shortHex(row.original.receive_address) }}
            <UIcon
              :name="copiedKey === `addr-${row.original.id}` ? 'i-lucide-check' : 'i-lucide-copy'"
              class="size-3.5 text-dimmed"
            />
          </UButton>
        </template>

        <template #status-cell="{ row }">
          <div class="flex flex-col items-start gap-1">
            <UBadge :color="orderStatusColor(row.original.status)" variant="subtle" size="xs">
              {{ orderStatusLabel(row.original.status) }}
            </UBadge>
            <span
              v-if="row.original.status === 'confirming' && row.original.required_confirmations > 0"
              class="text-[11px] tabular-nums text-muted"
            >
              {{ row.original.confirmations }}/{{ row.original.required_confirmations }}
            </span>
          </div>
        </template>

        <template #tx_hash-cell="{ row }">
          <template v-if="row.original.tx_hash">
            <ULink
              v-if="explorerTxURL(row.original.chain, row.original.tx_hash)"
              class="font-mono text-xs text-primary hover:underline"
              :to="explorerTxURL(row.original.chain, row.original.tx_hash)"
              target="_blank"
              rel="noopener noreferrer"
            >
              {{ shortHex(row.original.tx_hash) }}
            </ULink>
            <span v-else class="font-mono text-xs text-muted">{{ shortHex(row.original.tx_hash) }}</span>
          </template>
          <span v-else class="text-xs text-dimmed">—</span>
        </template>

        <template #time-cell="{ row }">
          <div class="whitespace-nowrap text-xs tabular-nums text-muted">
            <p v-if="row.original.paid_at">
              {{ t('admin.crypto.sharedOrders.paidAtPrefix') }} {{ fmtTime(row.original.paid_at) }}
            </p>
            <p v-else>
              {{ t('admin.crypto.sharedOrders.expiresAtPrefix') }} {{ fmtTime(row.original.expires_at) }}
            </p>
            <p class="text-[11px] text-dimmed">{{ fmtTime(row.original.created_at) }}</p>
          </div>
        </template>

        <template #actions-cell="{ row }">
          <div class="flex justify-end gap-1">
            <UButton
              v-if="row.original.status !== 'paid'"
              color="warning"
              variant="soft"
              size="xs"
              icon="i-lucide-circle-check-big"
              :data-testid="`shared-order-confirm-${row.original.id}`"
              @click="openConfirmDialog(row.original)"
            >
              {{ t('admin.crypto.sharedOrders.manualConfirm') }}
            </UButton>
            <UButton
              v-if="row.original.status === 'pending'"
              color="error"
              variant="ghost"
              size="xs"
              icon="i-lucide-x"
              :data-testid="`shared-order-cancel-${row.original.id}`"
              @click="openCancelDialog(row.original)"
            >
              {{ t('admin.crypto.sharedOrders.cancelAction') }}
            </UButton>
          </div>
        </template>
      </UTable>
    </div>

    <!-- Mobile card stack (<768px) honoring columnVisibility -->
    <div class="space-y-3 md:hidden" data-testid="shared-orders-mobile-cards">
      <div v-if="loading && !orders.length" class="flex justify-center py-10">
        <LoadingSpinner />
      </div>
      <div
        v-else-if="!orders.length"
        class="rounded-xl border border-default bg-elevated/30 px-4 py-10 text-center text-sm text-muted"
      >
        {{ t('admin.crypto.sharedOrders.empty') }}
      </div>
      <article
        v-for="order in orders"
        :key="`mobile-${order.id}`"
        class="rounded-xl border border-default bg-default p-3.5 shadow-xs space-y-2.5"
      >
        <div class="flex items-start justify-between gap-2">
          <div class="min-w-0">
            <p class="font-mono text-xs font-semibold text-highlighted break-all">{{ order.order_no }}</p>
            <p v-if="isColVisible('user')" class="mt-0.5 text-xs text-muted break-all">
              #{{ order.user_id }}<template v-if="order.user_email"> · {{ order.user_email }}</template>
            </p>
          </div>
          <UBadge :color="orderStatusColor(order.status)" variant="subtle" size="xs" class="shrink-0">
            {{ orderStatusLabel(order.status) }}
          </UBadge>
        </div>

        <dl class="grid grid-cols-2 gap-x-3 gap-y-2 text-xs">
          <div v-if="isColVisible('chain_token')">
            <dt class="text-muted">{{ t('admin.crypto.sharedOrders.colChainToken') }}</dt>
            <dd class="mt-0.5 font-medium text-highlighted">{{ sharedChainLabel(order.chain) }} · {{ order.token_symbol }}</dd>
          </div>
          <div v-if="isColVisible('amount')">
            <dt class="text-muted">{{ t('admin.crypto.sharedOrders.colAmount') }}</dt>
            <dd class="mt-0.5 font-semibold tabular-nums text-highlighted break-words">
              {{ order.payable_amount }} {{ order.token_symbol }}
              <span class="block font-normal text-[11px] text-muted">{{ order.base_amount }} → {{ order.payable_amount }}</span>
            </dd>
          </div>
          <div v-if="isColVisible('receive_address')" class="col-span-2">
            <dt class="text-muted">{{ t('admin.crypto.sharedOrders.colReceiveAddress') }}</dt>
            <dd class="mt-0.5 flex items-center gap-1.5">
              <span class="font-mono text-[11px] text-toned break-all">{{ order.receive_address }}</span>
              <UButton
                color="neutral"
                variant="ghost"
                size="xs"
                square
                class="shrink-0 justify-center"
                :icon="copiedKey === `addr-${order.id}` ? 'i-lucide-check' : 'i-lucide-copy'"
                :aria-label="t('admin.crypto.sharedOrders.copyReceiveAddress')"
                @click="copyValue(order.receive_address, `addr-${order.id}`)"
              />
            </dd>
          </div>
          <div v-if="isColVisible('tx_hash') && order.tx_hash" class="col-span-2">
            <dt class="text-muted">TX</dt>
            <dd class="mt-0.5">
              <a
                v-if="explorerTxURL(order.chain, order.tx_hash)"
                :href="explorerTxURL(order.chain, order.tx_hash)"
                target="_blank"
                rel="noopener noreferrer"
                class="font-mono text-[11px] text-primary break-all hover:underline"
              >
                {{ order.tx_hash }}
              </a>
              <span v-else class="font-mono text-[11px] text-muted break-all">{{ order.tx_hash }}</span>
            </dd>
          </div>
          <div v-if="isColVisible('time')" class="col-span-2">
            <dt class="text-muted">{{ t('admin.crypto.sharedOrders.colTime') }}</dt>
            <dd class="mt-0.5 tabular-nums text-muted">
              <span v-if="order.paid_at">{{ t('admin.crypto.sharedOrders.paidAtPrefix') }} {{ fmtTime(order.paid_at) }}</span>
              <span v-else>{{ t('admin.crypto.sharedOrders.expiresAtPrefix') }} {{ fmtTime(order.expires_at) }}</span>
            </dd>
          </div>
        </dl>

        <div v-if="order.status !== 'paid'" class="flex flex-wrap justify-end gap-2 border-t border-default pt-2.5">
          <UButton
            v-if="order.status === 'pending'"
            color="error"
            variant="outline"
            size="sm"
            class="min-h-10"
            @click="openCancelDialog(order)"
          >
            {{ t('admin.crypto.sharedOrders.cancelAction') }}
          </UButton>
          <UButton
            color="warning"
            variant="soft"
            size="sm"
            class="min-h-10"
            @click="openConfirmDialog(order)"
          >
            {{ t('admin.crypto.sharedOrders.manualConfirm') }}
          </UButton>
        </div>
      </article>
    </div>

    <!-- Pagination -->
    <div class="crypto-view__pager flex flex-wrap items-center justify-between gap-3 border-t border-default pt-4">
      <span class="text-sm text-muted">
        {{ t('admin.crypto.pageSummary', { page, pages: totalPages, total }) }}
      </span>
      <UPagination
        v-if="totalPages > 1"
        :page="page"
        :total="total"
        :items-per-page="pageSize"
        @update:page="gotoPage"
      />
    </div>

    <CryptoSharedOrderConfirmDialog
      :show="confirmTarget !== null"
      :order="confirmTarget"
      :submitting="confirming"
      @close="confirmTarget = null"
      @confirm="submitManualConfirm"
    />

    <ConfirmDialog
      :show="cancelTarget !== null"
      :title="t('admin.crypto.sharedOrders.cancelDialogTitle')"
      :message="cancelDialogMessage"
      :confirm-text="t('admin.crypto.sharedOrders.cancelDialogConfirm')"
      :cancel-text="t('common.cancel')"
      danger
      @confirm="submitAdminCancel"
      @cancel="cancelTarget = null"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { DropdownMenuItem, TableColumn } from '@nuxt/ui'
import Select, { type SelectOption } from '@/components/common/Select.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
import CryptoSharedOrderConfirmDialog from '@/components/crypto/CryptoSharedOrderConfirmDialog.vue'
import { useAppStore } from '@/stores/app'
import { useClipboard } from '@/composables/useClipboard'
import { extractApiErrorMessage } from '@/utils/apiError'
import { explorerTxURL } from '@/utils/cryptoExplorer'
import { SHARED_SUPPORTED_CHAINS, sharedChainLabel } from '@/utils/cryptoSharedConfig'
import {
  cancelAdminSharedOrder,
  confirmAdminSharedOrder,
  listAdminSharedOrders,
  type AdminSharedOrder,
  type AdminSharedOrderSummary,
  type CryptoVerification,
  type SharedOrderStatus
} from '@/api/admin/crypto'

const props = defineProps<{
  active: boolean
  verifyAction: (label: string, callback: (verification: CryptoVerification) => Promise<unknown>) => Promise<boolean>
}>()

const { t } = useI18n()
const appStore = useAppStore()
const { copyToClipboard } = useClipboard()

const ALL = '__all__'
const orders = ref<AdminSharedOrder[]>([])
const summary = ref<AdminSharedOrderSummary>({
  pending_count: 0,
  confirming_count: 0,
  paid_count: 0,
  closed_count: 0,
  total_paid_usdt: '0'
})
const total = ref(0)
const page = ref(1)
const pageSize = 20
const statusFilter = ref(ALL)
const chainFilter = ref(ALL)
const searchQuery = ref('')
const loading = ref(false)
const loadError = ref('')
const copiedKey = ref('')

const confirmTarget = ref<AdminSharedOrder | null>(null)
const confirming = ref(false)
const cancelTarget = ref<AdminSharedOrder | null>(null)

const totalPages = computed(() => Math.max(1, Math.ceil(total.value / pageSize)))

const kpiCards = computed(() => [
  { key: 'pending', label: 'admin.crypto.sharedOrders.kpiPending', icon: 'i-lucide-clock-3', value: summary.value.pending_count },
  { key: 'confirming', label: 'admin.crypto.sharedOrders.kpiConfirming', icon: 'i-lucide-loader-circle', value: summary.value.confirming_count },
  { key: 'paid', label: 'admin.crypto.sharedOrders.kpiPaid', icon: 'i-lucide-circle-check', value: summary.value.paid_count },
  { key: 'totalUsdt', label: 'admin.crypto.sharedOrders.kpiTotalUsdt', icon: 'i-lucide-coins', value: formatUsdt(summary.value.total_paid_usdt) }
])

const statusOptions = computed<SelectOption[]>(() => [
  { value: ALL, label: t('admin.crypto.allStatuses') },
  { value: 'pending', label: t('admin.crypto.sharedOrders.statusPending') },
  { value: 'confirming', label: t('admin.crypto.sharedOrders.statusConfirming') },
  { value: 'paid', label: t('admin.crypto.sharedOrders.statusPaid') },
  { value: 'expired', label: t('admin.crypto.sharedOrders.statusExpired') },
  { value: 'cancelled', label: t('admin.crypto.sharedOrders.statusCancelled') }
])

const chainOptions = computed<SelectOption[]>(() => [
  { value: ALL, label: t('admin.crypto.allChains') },
  ...SHARED_SUPPORTED_CHAINS.map(c => ({ value: c.id, label: c.label }))
])

const statCardUi = {
  container: 'gap-y-1.5',
  wrapper: 'items-start',
  leading: 'icon-orb-primary',
  title: 'font-normal text-muted text-xs uppercase'
}

const tableUi = {
  base: 'border-separate border-spacing-0',
  thead: '[&>tr]:bg-elevated/50 [&>tr]:after:content-none',
  tbody: '[&>tr]:last:[&>td]:border-b-0',
  th: 'py-2 first:rounded-l-lg last:rounded-r-lg border-y border-default first:border-l last:border-r',
  td: 'border-b border-default',
  separator: 'h-0'
}

const tableColumns = computed<TableColumn<AdminSharedOrder>[]>(() => [
  { id: 'order_no', accessorKey: 'order_no', header: t('admin.crypto.sharedOrders.colOrderNo'), enableHiding: false },
  { id: 'user', header: t('admin.crypto.sharedOrders.colUser') },
  { id: 'chain_token', header: t('admin.crypto.sharedOrders.colChainToken') },
  { id: 'amount', header: t('admin.crypto.sharedOrders.colAmount') },
  { id: 'receive_address', accessorKey: 'receive_address', header: t('admin.crypto.sharedOrders.colReceiveAddress') },
  { id: 'status', accessorKey: 'status', header: t('common.status') },
  { id: 'tx_hash', accessorKey: 'tx_hash', header: 'TX' },
  { id: 'time', header: t('admin.crypto.sharedOrders.colTime') },
  { id: 'actions', header: '', enableHiding: false }
])

const STORAGE_KEY = 'admin.crypto.sharedOrderColumns'
function loadColumnVisibility(): Record<string, boolean> {
  try {
    const stored = JSON.parse(localStorage.getItem(STORAGE_KEY) || '{}')
    return stored && typeof stored === 'object' ? stored : {}
  } catch {
    return {}
  }
}
const columnVisibility = ref<Record<string, boolean>>({
  receive_address: true,
  ...loadColumnVisibility()
})
watch(columnVisibility, value => {
  try { localStorage.setItem(STORAGE_KEY, JSON.stringify(value)) } catch { /* ignore */ }
}, { deep: true })

function isColVisible(id: string): boolean {
  return columnVisibility.value[id] !== false
}

const columnMenuItems = computed<DropdownMenuItem[]>(() =>
  tableColumns.value.flatMap(col => {
    const id = col.id ?? (col as { accessorKey?: string }).accessorKey
    if (!id || col.enableHiding === false) return []
    return [{
      label: typeof col.header === 'string' ? col.header : id,
      type: 'checkbox' as const,
      checked: columnVisibility.value[id] !== false,
      onUpdateChecked(checked: boolean) {
        columnVisibility.value = { ...columnVisibility.value, [id]: !!checked }
      },
      onSelect(event: Event) { event.preventDefault() }
    }]
  })
)

const cancelDialogMessage = computed(() => {
  if (!cancelTarget.value) return ''
  return t('admin.crypto.sharedOrders.cancelDialogMessage', {
    orderNo: cancelTarget.value.order_no,
    amount: cancelTarget.value.payable_amount,
    token: cancelTarget.value.token_symbol
  })
})

function formatUsdt(raw: string): string {
  const n = Number(raw)
  if (!Number.isFinite(n)) return '0.00'
  return n.toLocaleString(undefined, { minimumFractionDigits: 2, maximumFractionDigits: 4 })
}

function shortHex(value: string): string {
  if (!value) return '—'
  return value.length > 16 ? `${value.slice(0, 8)}…${value.slice(-6)}` : value
}

function shortOrderNo(value: string): string {
  if (!value) return '—'
  return value.length > 18 ? `${value.slice(0, 10)}…${value.slice(-6)}` : value
}

function fmtTime(value?: string | null): string {
  if (!value) return '—'
  const d = new Date(value)
  if (Number.isNaN(d.getTime())) return '—'
  return d.toLocaleString()
}

function orderStatusLabel(status: SharedOrderStatus | string): string {
  switch (status) {
    case 'pending': return t('admin.crypto.sharedOrders.statusPending')
    case 'confirming': return t('admin.crypto.sharedOrders.statusConfirming')
    case 'paid': return t('admin.crypto.sharedOrders.statusPaid')
    case 'expired': return t('admin.crypto.sharedOrders.statusExpired')
    case 'cancelled': return t('admin.crypto.sharedOrders.statusCancelled')
    default: return status
  }
}

function orderStatusColor(status: SharedOrderStatus | string): 'success' | 'warning' | 'error' | 'info' | 'neutral' {
  switch (status) {
    case 'paid': return 'success'
    case 'confirming': return 'info'
    case 'pending': return 'warning'
    case 'cancelled': return 'error'
    default: return 'neutral'
  }
}

async function copyValue(value: string, key: string) {
  if (!value) return
  if (!(await copyToClipboard(value))) return
  copiedKey.value = key
  window.setTimeout(() => {
    if (copiedKey.value === key) copiedKey.value = ''
  }, 1500)
}

async function loadOrders() {
  loading.value = true
  loadError.value = ''
  try {
    const res = await listAdminSharedOrders({
      status: statusFilter.value === ALL ? '' : statusFilter.value,
      chain: chainFilter.value === ALL ? '' : chainFilter.value,
      search: searchQuery.value,
      page: page.value,
      pageSize
    })
    orders.value = res.items
    total.value = res.total
    summary.value = res.summary
  } catch (err) {
    loadError.value = extractApiErrorMessage(err, t('admin.crypto.sharedOrders.loadFailed'))
  } finally {
    loading.value = false
  }
}

function applyFilters() {
  page.value = 1
  void loadOrders()
}

function onStatusChange(val: unknown) {
  statusFilter.value = typeof val === 'string' && val ? val : ALL
  applyFilters()
}

function onChainChange(val: unknown) {
  chainFilter.value = typeof val === 'string' && val ? val : ALL
  applyFilters()
}

function gotoPage(next: number) {
  if (next < 1 || next > totalPages.value) return
  page.value = next
  void loadOrders()
}

function openConfirmDialog(order: AdminSharedOrder) {
  confirmTarget.value = order
}

function openCancelDialog(order: AdminSharedOrder) {
  cancelTarget.value = order
}

async function submitManualConfirm(payload: { tx_hash: string; log_index: number | null; note: string }) {
  const target = confirmTarget.value
  if (!target || confirming.value) return
  confirming.value = true
  confirmTarget.value = null
  try {
    const label = t('admin.crypto.sharedOrders.confirmVerifyPrompt', {
      orderNo: target.order_no,
      amount: target.payable_amount,
      token: target.token_symbol,
      txHash: shortHex(payload.tx_hash)
    })
    const ok = await props.verifyAction(label, async (verification) => {
      await confirmAdminSharedOrder(target.id, payload, verification)
    })
    if (ok) {
      appStore.showSuccess(t('admin.crypto.sharedOrders.confirmSuccess', { orderNo: target.order_no }))
      await loadOrders()
    }
  } catch (err) {
    appStore.showError(extractApiErrorMessage(err, t('common.error')))
  } finally {
    confirming.value = false
  }
}

async function submitAdminCancel() {
  const target = cancelTarget.value
  if (!target) return
  cancelTarget.value = null
  try {
    const label = t('admin.crypto.sharedOrders.cancelVerifyPrompt', { orderNo: target.order_no })
    const ok = await props.verifyAction(label, async (verification) => {
      await cancelAdminSharedOrder(target.id, verification)
    })
    if (ok) {
      appStore.showSuccess(t('admin.crypto.sharedOrders.cancelSuccess', { orderNo: target.order_no }))
      await loadOrders()
    }
  } catch (err) {
    appStore.showError(extractApiErrorMessage(err, t('common.error')))
  }
}

watch(
  () => props.active,
  (isActive) => {
    if (isActive) void loadOrders()
  },
  { immediate: true }
)

defineExpose({ reload: loadOrders })
</script>
