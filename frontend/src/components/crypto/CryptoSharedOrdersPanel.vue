<template>
  <div id="crypto-panel-shared-orders" class="crypto-shared-orders flex flex-col gap-4" data-testid="crypto-shared-orders-panel">
    <UPageGrid class="grid-cols-2 gap-3 sm:gap-4 lg:grid-cols-4 lg:gap-px">
      <UPageCard
        v-for="stat in kpiCards"
        :key="stat.key"
        :icon="stat.icon"
        :title="t(stat.label)"
        variant="subtle"
        :ui="CRYPTO_STAT_CARD_UI"
        class="lg:rounded-none first:rounded-l-lg last:rounded-r-lg"
        :data-testid="`shared-kpi-${stat.key}`"
      >
        <span class="text-xl font-semibold tabular-nums text-highlighted break-words sm:text-2xl">{{ stat.value }}</span>
      </UPageCard>
    </UPageGrid>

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
          @update:model-value="(val: unknown) => setFilter('status', val)"
        />
        <Select
          data-testid="shared-orders-chain-filter"
          class="w-40"
          :model-value="chainFilter"
          :options="chainOptions"
          :searchable="false"
          :aria-label="t('admin.crypto.chain')"
          @update:model-value="(val: unknown) => setFilter('chain', val)"
        />
      </div>

      <div class="flex flex-wrap items-center gap-1.5">
        <UButton color="neutral" variant="outline" icon="i-lucide-search" data-testid="shared-orders-search-btn" @click="applyFilters">
          {{ t('common.search') }}
        </UButton>
        <UButton color="neutral" variant="outline" icon="i-lucide-refresh-cw" data-testid="shared-orders-refresh" :loading="loading" :disabled="loading" @click="loadOrders">
          {{ t('common.refresh') }}
        </UButton>
        <UDropdownMenu :items="columnMenuItems" :content="{ align: 'end' }">
          <UButton color="neutral" variant="outline" icon="i-lucide-settings-2" class="max-md:px-2" :aria-label="t('admin.crypto.columns')" data-testid="shared-orders-columns-trigger">
            <span class="hidden md:inline">{{ t('admin.crypto.columns') }}</span>
          </UButton>
        </UDropdownMenu>
      </div>
    </div>

    <UAlert v-if="loadError" role="alert" color="error" variant="subtle" icon="i-lucide-circle-alert" :title="loadError" />

    <!-- Desktop table -->
    <div class="hidden min-w-0 max-w-full overflow-x-auto md:block">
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
            <span class="font-mono text-xs font-medium text-highlighted" :title="row.original.order_no">{{ shortHex(row.original.order_no, 8, 5) }}</span>
            <UButton
              color="neutral"
              variant="ghost"
              size="xs"
              square
              class="justify-center"
              :icon="copiedKey === `order-${row.original.id}` ? 'i-lucide-check' : 'i-lucide-copy'"
              :aria-label="t('admin.crypto.sharedOrders.copyOrderNo')"
              @click="copy(`order-${row.original.id}`, row.original.order_no)"
            />
          </div>
        </template>

        <template #user-cell="{ row }">
          <div class="min-w-0">
            <p class="text-xs font-medium text-highlighted tabular-nums">#{{ row.original.user_id }}</p>
            <p v-if="row.original.user_email" class="max-w-32 truncate text-xs text-muted" :title="row.original.user_email">{{ row.original.user_email }}</p>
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
            <p class="text-xs font-semibold text-highlighted">{{ row.original.payable_amount }} {{ row.original.token_symbol }}</p>
            <p class="text-[11px] text-muted">{{ t('admin.crypto.sharedOrders.baseToPayable', { base: row.original.base_amount, credit: row.original.expected_credit }) }}</p>
          </div>
        </template>

        <template #receive_address-cell="{ row }">
          <UButton color="neutral" variant="link" size="xs" class="px-0 font-mono" :title="row.original.receive_address" @click="copy(`addr-${row.original.id}`, row.original.receive_address)">
            {{ shortHex(row.original.receive_address) }}
            <UIcon :name="copiedKey === `addr-${row.original.id}` ? 'i-lucide-check' : 'i-lucide-copy'" class="size-3.5 text-dimmed" />
          </UButton>
        </template>

        <template #status-cell="{ row }">
          <div class="flex flex-col items-start gap-1">
            <UBadge :color="sharedOrderStatusMeta(row.original.status).color" variant="subtle" size="xs">{{ t(sharedOrderStatusMeta(row.original.status).adminLabelKey) }}</UBadge>
            <span v-if="row.original.status === 'confirming' && row.original.required_confirmations > 0" class="text-[11px] tabular-nums text-muted">
              {{ row.original.confirmations }}/{{ row.original.required_confirmations }}
            </span>
          </div>
        </template>

        <template #tx_hash-cell="{ row }">
          <template v-if="row.original.tx_hash">
            <ULink v-if="explorerTxURL(row.original.chain, row.original.tx_hash)" class="font-mono text-xs text-primary hover:underline" :to="explorerTxURL(row.original.chain, row.original.tx_hash)" target="_blank" rel="noopener noreferrer">
              {{ shortHex(row.original.tx_hash, 6, 4) }}
            </ULink>
            <span v-else class="font-mono text-xs text-muted">{{ shortHex(row.original.tx_hash, 6, 4) }}</span>
          </template>
          <span v-else class="text-xs text-dimmed">—</span>
        </template>

        <template #time-cell="{ row }">
          <div class="whitespace-nowrap text-xs tabular-nums text-muted">
            <p v-if="row.original.paid_at">{{ t('admin.crypto.sharedOrders.paidAtPrefix') }} {{ fmtCryptoTime(row.original.paid_at) }}</p>
            <p v-else>{{ t('admin.crypto.sharedOrders.expiresAtPrefix') }} {{ fmtCryptoTime(row.original.expires_at) }}</p>
            <p class="text-[11px] text-dimmed">{{ fmtCryptoTime(row.original.created_at) }}</p>
          </div>
        </template>

        <template #actions-cell="{ row }">
          <div class="flex justify-end gap-1">
            <UButton v-if="row.original.status !== 'paid'" color="warning" variant="soft" size="xs" icon="i-lucide-circle-check-big" :data-testid="`shared-order-confirm-${row.original.id}`" @click="confirmTarget = row.original">
              {{ t('admin.crypto.sharedOrders.manualConfirm') }}
            </UButton>
            <UButton v-if="row.original.status === 'pending'" color="error" variant="ghost" size="xs" icon="i-lucide-x" :data-testid="`shared-order-cancel-${row.original.id}`" @click="cancelTarget = row.original">
              {{ t('admin.crypto.sharedOrders.cancelAction') }}
            </UButton>
          </div>
        </template>
      </UTable>
    </div>

    <!-- Mobile card stack (<768px) honoring columnVisibility -->
    <div class="space-y-3 md:hidden" data-testid="shared-orders-mobile-cards">
      <div v-if="loading && !orders.length" class="flex justify-center py-10"><LoadingSpinner /></div>
      <div v-else-if="!orders.length" class="rounded-xl border border-default bg-elevated/30 px-4 py-10 text-center text-sm text-muted">
        {{ t('admin.crypto.sharedOrders.empty') }}
      </div>
      <article v-for="order in orders" :key="`mobile-${order.id}`" class="rounded-xl border border-default bg-default p-3.5 shadow-xs space-y-2.5">
        <div class="flex items-start justify-between gap-2">
          <div class="min-w-0">
            <div class="flex items-start gap-1">
              <p class="font-mono text-xs font-semibold text-highlighted break-all">{{ order.order_no }}</p>
              <UButton
                color="neutral"
                variant="ghost"
                size="xs"
                square
                class="shrink-0 justify-center"
                :icon="copiedKey === `order-${order.id}` ? 'i-lucide-check' : 'i-lucide-copy'"
                :aria-label="t('admin.crypto.sharedOrders.copyOrderNo')"
                @click="copy(`order-${order.id}`, order.order_no)"
              />
            </div>
            <p v-if="isColVisible('user')" class="mt-0.5 text-xs text-muted break-all">#{{ order.user_id }}<template v-if="order.user_email"> · {{ order.user_email }}</template></p>
          </div>
          <UBadge :color="sharedOrderStatusMeta(order.status).color" variant="subtle" size="xs" class="shrink-0">
            {{ t(sharedOrderStatusMeta(order.status).adminLabelKey) }}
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
              <span class="block font-normal text-[11px] text-muted">{{ t('admin.crypto.sharedOrders.baseToPayable', { base: order.base_amount, credit: order.expected_credit }) }}</span>
            </dd>
          </div>
          <div v-if="isColVisible('receive_address')" class="col-span-2">
            <dt class="text-muted">{{ t('admin.crypto.sharedOrders.colReceiveAddress') }}</dt>
            <dd class="mt-0.5 flex items-center gap-1.5">
              <span class="font-mono text-[11px] text-toned break-all">{{ order.receive_address }}</span>
              <UButton color="neutral" variant="ghost" size="xs" square class="shrink-0 justify-center" :icon="copiedKey === `addr-${order.id}` ? 'i-lucide-check' : 'i-lucide-copy'" :aria-label="t('admin.crypto.sharedOrders.copyReceiveAddress')" @click="copy(`addr-${order.id}`, order.receive_address)" />
            </dd>
          </div>
          <div v-if="isColVisible('tx_hash') && order.tx_hash" class="col-span-2">
            <dt class="text-muted">TX</dt>
            <dd class="mt-0.5">
              <a v-if="explorerTxURL(order.chain, order.tx_hash)" :href="explorerTxURL(order.chain, order.tx_hash)" target="_blank" rel="noopener noreferrer" class="font-mono text-[11px] text-primary break-all hover:underline">{{ order.tx_hash }}</a>
              <span v-else class="font-mono text-[11px] text-muted break-all">{{ order.tx_hash }}</span>
            </dd>
          </div>
          <div v-if="isColVisible('time')" class="col-span-2">
            <dt class="text-muted">{{ t('admin.crypto.sharedOrders.colTime') }}</dt>
            <dd class="mt-0.5 tabular-nums text-muted">
              <p v-if="order.paid_at">{{ t('admin.crypto.sharedOrders.paidAtPrefix') }} {{ fmtCryptoTime(order.paid_at) }}</p>
              <p v-else>{{ t('admin.crypto.sharedOrders.expiresAtPrefix') }} {{ fmtCryptoTime(order.expires_at) }}</p>
              <p class="text-[11px] text-dimmed">{{ fmtCryptoTime(order.created_at) }}</p>
            </dd>
          </div>
        </dl>

        <div v-if="order.status !== 'paid'" class="flex flex-wrap justify-end gap-2 border-t border-default pt-2.5">
          <UButton v-if="order.status === 'pending'" color="error" variant="outline" size="sm" class="min-h-10" @click="cancelTarget = order">
            {{ t('admin.crypto.sharedOrders.cancelAction') }}
          </UButton>
          <UButton color="warning" variant="soft" size="sm" class="min-h-10" @click="confirmTarget = order">
            {{ t('admin.crypto.sharedOrders.manualConfirm') }}
          </UButton>
        </div>
      </article>
    </div>

    <div class="crypto-view__pager flex flex-wrap items-center justify-between gap-3 border-t border-default pt-4">
      <span class="text-sm text-muted">{{ t('admin.crypto.pageSummary', { page, pages: totalPages, total }) }}</span>
      <UPagination v-if="totalPages > 1" :page="page" :total="total" :items-per-page="pageSize" @update:page="gotoPage" />
    </div>

    <CryptoSharedOrderConfirmDialog :show="confirmTarget !== null" :order="confirmTarget" :submitting="confirming" @close="confirmTarget = null" @confirm="submitManualConfirm" />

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
import { extractApiErrorMessage } from '@/utils/apiError'
import { explorerTxURL } from '@/utils/cryptoExplorer'
import {
  CRYPTO_STAT_CARD_UI,
  CRYPTO_TABLE_UI,
  SHARED_ORDER_STATUS_META,
  SHARED_SUPPORTED_CHAINS,
  fmtCryptoTime,
  sharedChainLabel,
  sharedOrderStatusMeta,
  shortHex,
  useCopyFeedback
} from '@/utils/cryptoSharedConfig'
import {
  cancelAdminSharedOrder,
  confirmAdminSharedOrder,
  listAdminSharedOrders,
  type AdminSharedOrder,
  type AdminSharedOrderSummary,
  type CryptoVerification
} from '@/api/admin/crypto'

const props = defineProps<{
  active: boolean
  verifyAction: (label: string, callback: (verification: CryptoVerification) => Promise<unknown>) => Promise<boolean>
}>()

const { t } = useI18n()
const appStore = useAppStore()
const { copiedKey, copy } = useCopyFeedback(1500)

const ALL = '__all__'
const pageSize = 20
const orders = ref<AdminSharedOrder[]>([])
const summary = ref<AdminSharedOrderSummary>({ pending_count: 0, confirming_count: 0, paid_count: 0, closed_count: 0, total_paid_usdt: '0' })
const total = ref(0)
const page = ref(1)
const statusFilter = ref(ALL)
const chainFilter = ref(ALL)
const searchQuery = ref('')
const loading = ref(false)
const loadError = ref('')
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
  ...Object.entries(SHARED_ORDER_STATUS_META).map(([value, meta]) => ({ value, label: t(meta.adminLabelKey) }))
])

const chainOptions = computed<SelectOption[]>(() => [
  { value: ALL, label: t('admin.crypto.allChains') },
  ...SHARED_SUPPORTED_CHAINS.map(c => ({ value: c.id, label: c.label }))
])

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

const tableUi = {
  ...CRYPTO_TABLE_UI,
  th: `${CRYPTO_TABLE_UI.th} px-3 whitespace-nowrap`,
  td: `${CRYPTO_TABLE_UI.td} px-3`
}

const STORAGE_KEY = 'admin.crypto.sharedOrderColumns'
const columnVisibility = ref<Record<string, boolean>>({
  receive_address: false,
  ...(() => {
    try {
      const s = JSON.parse(localStorage.getItem(STORAGE_KEY) || '{}')
      return s && typeof s === 'object' ? s : {}
    } catch { return {} }
  })()
})
watch(columnVisibility, v => { try { localStorage.setItem(STORAGE_KEY, JSON.stringify(v)) } catch { /* ignore */ } }, { deep: true })

const isColVisible = (id: string) => columnVisibility.value[id] !== false

const columnMenuItems = computed<DropdownMenuItem[]>(() =>
  tableColumns.value.flatMap(col => {
    const id = col.id ?? (col as { accessorKey?: string }).accessorKey
    if (!id || col.enableHiding === false) return []
    return [{
      label: typeof col.header === 'string' ? col.header : id,
      type: 'checkbox' as const,
      checked: isColVisible(id),
      onUpdateChecked(checked: boolean) { columnVisibility.value = { ...columnVisibility.value, [id]: !!checked } },
      onSelect(event: Event) { event.preventDefault() }
    }]
  })
)

const cancelDialogMessage = computed(() =>
  cancelTarget.value
    ? t('admin.crypto.sharedOrders.cancelDialogMessage', { orderNo: cancelTarget.value.order_no, amount: cancelTarget.value.payable_amount, token: cancelTarget.value.token_symbol })
    : ''
)

function formatUsdt(raw: string): string {
  const n = Number(raw)
  return Number.isFinite(n) ? n.toLocaleString(undefined, { minimumFractionDigits: 2, maximumFractionDigits: 4 }) : '0.00'
}

let requestSeq = 0

async function loadOrders() {
  const seq = ++requestSeq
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
    if (seq !== requestSeq) return
    orders.value = res.items
    total.value = res.total
    summary.value = res.summary
  } catch (err) {
    if (seq !== requestSeq) return
    loadError.value = extractApiErrorMessage(err, t('admin.crypto.sharedOrders.loadFailed'))
  } finally {
    if (seq === requestSeq) {
      loading.value = false
    }
  }
}

function applyFilters() {
  page.value = 1
  void loadOrders()
}

function setFilter(kind: 'status' | 'chain', val: unknown) {
  const next = typeof val === 'string' && val ? val : ALL
  if (kind === 'status') statusFilter.value = next
  else chainFilter.value = next
  applyFilters()
}

function gotoPage(next: number) {
  if (next < 1 || next > totalPages.value) return
  page.value = next
  void loadOrders()
}

async function submitManualConfirm(payload: { tx_hash: string; log_index: number | null; note: string }) {
  const target = confirmTarget.value
  if (!target || confirming.value) return
  confirming.value = true
  try {
    const label = t('admin.crypto.sharedOrders.confirmVerifyPrompt', {
      orderNo: target.order_no,
      amount: target.payable_amount,
      token: target.token_symbol,
      txHash: shortHex(payload.tx_hash)
    })
    // Keep dialog open until 2FA + RPC confirmation succeed so cancelled/failed 2FA preserves inputs.
    const ok = await props.verifyAction(label, async verification => {
      await confirmAdminSharedOrder(target.id, payload, verification)
    })
    if (ok) {
      confirmTarget.value = null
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
    const ok = await props.verifyAction(label, async verification => {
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

watch(() => props.active, isActive => { if (isActive) void loadOrders() }, { immediate: true })
defineExpose({ reload: loadOrders })
</script>
