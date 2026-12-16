<template>
  <AppLayout>
    <TablePageLayout>
      <template #filters>
        <AdminPageHeader class="mb-4" :title="t(pageHeaderKeys.title)" :description="t(pageHeaderKeys.description)" />
        <!-- Toolbar row (template customers page) -->
        <PageToolbar>
          <template #left>
            <UInput v-model="filters.search" icon="i-lucide-search" class="w-56 sm:w-64" :placeholder="t('admin.affiliates.records.searchPlaceholder')" @update:model-value="debounceLoad" />
            <template v-if="props.type === 'rebates'">
              <div class="w-32">
                <Select
                  v-model="filters.action"
                  :options="rebateActionOptions"
                  :searchable="false"
                  :aria-label="t('admin.affiliates.records.actionFilterLabel')"
                  data-testid="admin-rebates-action-filter"
                  @change="reloadFromFirstPage"
                />
              </div>
              <div class="w-36">
                <Select
                  v-model="filters.source_type"
                  :options="rebateSourceOptions"
                  :searchable="false"
                  :aria-label="t('admin.affiliates.records.sourceFilterLabel')"
                  data-testid="admin-rebates-source-filter"
                  @change="reloadFromFirstPage"
                />
              </div>
              <div class="w-32">
                <Select
                  v-model="filters.status"
                  :options="rebateStatusOptions"
                  :searchable="false"
                  :aria-label="t('admin.affiliates.records.statusFilterLabel')"
                  data-testid="admin-rebates-status-filter"
                  @change="reloadFromFirstPage"
                />
              </div>
            </template>
            <UInput v-model="filters.start_at" type="date" class="w-40" :title="t('admin.affiliates.records.startAt')" :aria-label="t('admin.affiliates.records.startAt')" @change="reloadFromFirstPage" />
            <UInput v-model="filters.end_at" type="date" class="w-40" :title="t('admin.affiliates.records.endAt')" :aria-label="t('admin.affiliates.records.endAt')" @change="reloadFromFirstPage" />
          </template>
          <template #right>
            <UButton color="neutral" variant="outline" icon="i-lucide-refresh-cw" square :disabled="loading" :ui="{ leadingIcon: loading ? 'animate-spin motion-reduce:animate-none' : '' }" :title="t('common.refresh')" :aria-label="t('common.refresh')" @click="() => loadRecords()" />
            <UDropdownMenu :items="columnMenuItems" :content="{ align: 'end' }">
              <UButton color="neutral" variant="outline" trailing-icon="i-lucide-settings-2" :aria-label="t('admin.affiliates.displayColumns')">
                <span class="hidden sm:inline">{{ t('admin.affiliates.displayColumns') }}</span>
              </UButton>
            </UDropdownMenu>
          </template>
        </PageToolbar>
      </template>

      <template #table>
        <DataTable
          :columns="visibleColumns"
          :data="records"
          :loading="loading"
          :server-side-sort="true"
          default-sort-key="created_at"
          default-sort-order="desc"
          :sort-storage-key="sortStorageKey"
          @sort="handleSort"
        >
          <template #cell-inviter="{ row }">
            <UserCell
              :id="row.inviter_id"
              :email="row.inviter_email"
              :username="row.inviter_username"
              :clickable="props.type !== 'transfers'"
              @open="openUserOverview"
            />
          </template>
          <template #cell-invitee="{ row }">
            <UserCell
              :id="row.invitee_id"
              :email="row.invitee_email"
              :username="row.invitee_username"
              :clickable="props.type !== 'transfers'"
              @open="openUserOverview"
            />
          </template>
          <template #cell-user="{ row }">
            <UserCell
              :id="row.user_id"
              :email="row.user_email"
              :username="row.username"
              :clickable="true"
              @open="openUserOverview"
            />
          </template>
          <template #cell-aff_code="{ row }">
            <span class="font-mono text-default">{{ row.aff_code || '-' }}</span>
          </template>
          <template #cell-order="{ row }">
            <div v-if="row.order_id > 0" class="space-y-0.5">
              <div class="font-mono tabular-nums text-highlighted">#{{ row.order_id }}</div>
              <div v-if="row.out_trade_no" class="max-w-56 truncate text-muted">{{ row.out_trade_no }}</div>
            </div>
            <span v-else class="text-xs text-muted">{{ t('admin.affiliates.records.noOrder') }}</span>
          </template>
          <template #cell-typeSource="{ row }">
            <div class="flex flex-wrap items-center gap-1.5">
              <UBadge
                :color="resolveRebateAction(row) === 'refund_reversal' ? 'error' : 'success'"
                variant="subtle"
                size="sm"
              >
                {{ t(`admin.affiliates.records.actions.${resolveRebateAction(row)}`) }}
              </UBadge>
              <UBadge
                v-if="resolveRebateSource(row)"
                color="neutral"
                variant="outline"
                size="xs"
              >
                {{ t(`admin.affiliates.records.sources.${resolveRebateSource(row)}`) }}
              </UBadge>
            </div>
          </template>
          <template #cell-status="{ row }">
            <div v-if="row.status" class="space-y-1">
              <div class="inline-flex items-center gap-1">
                <UBadge :color="rebateStatusBadgeColor(row.status)" variant="subtle" size="sm">
                  {{ t(`admin.affiliates.records.statuses.${row.status}`) }}
                </UBadge>
                <HelpTooltip
                  v-if="row.status === 'frozen' && row.frozen_until"
                  trigger="auto"
                  :content="t('admin.affiliates.records.frozenTooltip', { time: formatDateTime(row.frozen_until) })"
                />
              </div>
              <p
                v-if="row.status === 'frozen' && row.frozen_until"
                class="text-[11px] tabular-nums text-warning"
              >
                {{ t('admin.affiliates.records.frozenUntilShort', { time: formatDateTime(row.frozen_until) }) }}
              </p>
            </div>
            <span v-else class="text-dimmed">—</span>
          </template>
          <template #cell-payment_type="{ row }">
            <span v-if="row.payment_type">{{ t('payment.methods.' + row.payment_type, row.payment_type) }}</span>
            <span v-else class="text-dimmed">—</span>
          </template>
          <template #cell-order_status="{ row }">
            <OrderStatusBadge v-if="row.order_status" :status="row.order_status" />
            <span v-else class="text-dimmed">—</span>
          </template>
          <template #cell-total_rebate="{ row }">
            <AmountText :value="row.total_rebate" />
          </template>
          <template #cell-order_amount="{ row }">
            <AmountText v-if="row.order_amount != null && Number(row.order_amount) > 0" :value="row.order_amount" />
            <span v-else class="text-dimmed">—</span>
          </template>
          <template #cell-pay_amount="{ row }">
            <span v-if="row.order_id > 0 || Number(row.pay_amount) > 0" class="tabular-nums text-highlighted">¥{{ formatAmount(row.pay_amount) }}</span>
            <span v-else class="text-dimmed">—</span>
          </template>
          <template #cell-rebate_amount="{ row }">
            <span
              v-if="resolveRebateAction(row) === 'refund_reversal' || Number(row.rebate_amount) < 0"
              class="font-semibold tabular-nums text-error"
            >
              -${{ formatAmount(Math.abs(Number(row.rebate_amount || 0))) }}
            </span>
            <AmountText v-else :value="row.rebate_amount" strong />
          </template>
          <template #cell-amount="{ row }">
            <AmountText :value="row.amount" strong />
          </template>
          <template #cell-balance_after="{ row }">
            <NullableAmountText :value="row.balance_after" />
          </template>
          <template #cell-available_quota_after="{ row }">
            <NullableAmountText :value="row.available_quota_after" />
          </template>
          <template #cell-frozen_quota_after="{ row }">
            <NullableAmountText :value="row.frozen_quota_after" />
          </template>
          <template #cell-history_quota_after="{ row }">
            <NullableAmountText :value="row.history_quota_after" />
          </template>
          <template #cell-created_at="{ row }">
            <span class="tabular-nums text-muted">{{ formatDateTime(row.created_at) }}</span>
          </template>
        </DataTable>
      </template>

      <template #pagination>
        <Pagination
          v-if="pagination.total > 0"
          :page="pagination.page"
          :total="pagination.total"
          :page-size="pagination.page_size"
          @update:page="handlePageChange"
          @update:pageSize="handlePageSizeChange"
        />
      </template>
    </TablePageLayout>

    <BaseDialog
      :show="overviewDialog"
      :title="t('admin.affiliates.overview.title')"
      width="normal"
      @close="overviewDialog = false"
    >
      <div v-if="overviewLoading" class="flex justify-center py-8">
        <UIcon name="i-lucide-loader-circle" class="size-6 animate-spin text-dimmed" />
      </div>
      <div v-else-if="selectedOverview" class="space-y-4">
        <div class="flex items-center gap-3">
          <UAvatar :alt="selectedOverview.email || String(selectedOverview.user_id)" :text="(selectedOverview.email || String(selectedOverview.user_id)).charAt(0).toUpperCase()" size="md" />
          <div class="min-w-0">
            <p class="truncate text-sm font-medium text-highlighted">{{ selectedOverview.email || '-' }}</p>
            <p class="text-xs tabular-nums text-muted">#{{ selectedOverview.user_id }} · {{ selectedOverview.username || '-' }}</p>
          </div>
        </div>
        <USeparator />
        <dl class="grid gap-x-6 gap-y-3 sm:grid-cols-2">
          <OverviewStat :label="t('admin.affiliates.overview.affCode')" :value="selectedOverview.aff_code || '-'" mono />
          <OverviewStat :label="t('admin.affiliates.overview.rebateRate')" :value="formatPercent(selectedOverview.rebate_rate_percent)" />
          <OverviewStat :label="t('admin.affiliates.overview.invitedCount')" :value="String(selectedOverview.invited_count)" />
          <OverviewStat :label="t('admin.affiliates.overview.rebatedInviteeCount')" :value="String(selectedOverview.rebated_invitee_count)" />
          <OverviewStat :label="t('admin.affiliates.overview.availableQuota')" :value="'$' + formatAmount(selectedOverview.available_quota)" />
          <OverviewStat :label="t('admin.affiliates.overview.historyQuota')" :value="'$' + formatAmount(selectedOverview.history_quota)" />
        </dl>
      </div>
    </BaseDialog>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, defineComponent, h, onMounted, onUnmounted, reactive, ref, resolveComponent, type PropType } from 'vue'
import { useI18n } from 'vue-i18n'
import AppLayout from '@/components/layout/AppLayout.vue'
import AdminPageHeader from '@/components/admin/page/AdminPageHeader.vue'
import PageToolbar from '@/components/layout/PageToolbar.vue'
import TablePageLayout from '@/components/layout/TablePageLayout.vue'
import DataTable from '@/components/common/DataTable.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import Pagination from '@/components/common/Pagination.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Select from '@/components/common/Select.vue'
import { useListColumnMenu } from '../useListColumnMenu'
import OrderStatusBadge from '@/components/payment/OrderStatusBadge.vue'
import type { Column } from '@/components/common/types'
import { useAppStore } from '@/stores/app'
import { affiliatesAPI, type AffiliateInviteRecord, type AffiliateRebateRecord, type AffiliateTransferRecord, type AffiliateUserOverview, type ListAffiliateRecordsParams } from '@/api/admin/affiliates'
import type { PaginatedResponse } from '@/types'
import { extractI18nErrorMessage } from '@/utils/apiError'
import { formatDateTime as formatDisplayDateTime } from '@/utils/format'

type RecordType = 'invites' | 'rebates' | 'transfers'
type AffiliateRecord = AffiliateInviteRecord | AffiliateRebateRecord | AffiliateTransferRecord
type BadgeColor = 'primary' | 'secondary' | 'success' | 'info' | 'warning' | 'error' | 'neutral'

const props = defineProps<{
  type: RecordType
}>()

const { t } = useI18n()
const appStore = useAppStore()
const loading = ref(false)
const records = ref<AffiliateRecord[]>([])
const filters = reactive({
  search: '',
  action: '',
  source_type: '',
  status: '',
  start_at: '',
  end_at: '',
})
const pagination = reactive({ page: 1, page_size: 20, total: 0 })
const overviewDialog = ref(false)
const overviewLoading = ref(false)
const selectedOverview = ref<AffiliateUserOverview | null>(null)
let debounceTimer: ReturnType<typeof setTimeout> | null = null
let loadSeq = 0

const rebateActionOptions = computed(() => [
  { value: '', label: t('admin.affiliates.records.actions.all') },
  { value: 'accrue', label: t('admin.affiliates.records.actions.accrue') },
  { value: 'refund_reversal', label: t('admin.affiliates.records.actions.refund_reversal') },
])

const rebateSourceOptions = computed(() => [
  { value: '', label: t('admin.affiliates.records.sources.all') },
  { value: 'payment_order', label: t('admin.affiliates.records.sources.payment_order') },
  { value: 'redeem_code', label: t('admin.affiliates.records.sources.redeem_code') },
  { value: 'sub_user_transfer', label: t('admin.affiliates.records.sources.sub_user_transfer') },
  { value: 'adjustment', label: t('admin.affiliates.records.sources.adjustment') },
])

const rebateStatusOptions = computed(() => [
  { value: '', label: t('admin.affiliates.records.statuses.all') },
  { value: 'available', label: t('admin.affiliates.records.statuses.available') },
  { value: 'frozen', label: t('admin.affiliates.records.statuses.frozen') },
  { value: 'reversed', label: t('admin.affiliates.records.statuses.reversed') },
])

const columns = computed<Column[]>(() => {
  if (props.type === 'invites') {
    return [
      { key: 'inviter', label: t('admin.affiliates.records.inviter'), sortable: true },
      { key: 'invitee', label: t('admin.affiliates.records.invitee'), sortable: true },
      { key: 'aff_code', label: t('admin.affiliates.records.affCode'), sortable: true },
      { key: 'total_rebate', label: t('admin.affiliates.records.totalRebate'), sortable: true },
      { key: 'created_at', label: t('admin.affiliates.records.invitedAt'), sortable: true },
    ]
  }
  if (props.type === 'rebates') {
    return [
      { key: 'order', label: t('admin.affiliates.records.order'), sortable: true },
      { key: 'typeSource', label: t('admin.affiliates.records.typeSource') },
      { key: 'inviter', label: t('admin.affiliates.records.inviter'), sortable: true },
      { key: 'invitee', label: t('admin.affiliates.records.invitee'), sortable: true },
      { key: 'order_amount', label: t('admin.affiliates.records.orderAmount'), sortable: true },
      { key: 'pay_amount', label: t('admin.affiliates.records.payAmount'), sortable: true },
      { key: 'rebate_amount', label: t('admin.affiliates.records.rebateAmount') },
      { key: 'status', label: t('admin.affiliates.records.rebateStatus') },
      { key: 'payment_type', label: t('admin.affiliates.records.paymentType'), sortable: true },
      { key: 'order_status', label: t('admin.affiliates.records.orderStatus'), sortable: true },
      { key: 'created_at', label: t('admin.affiliates.records.rebatedAt'), sortable: true },
    ]
  }
  return [
    { key: 'user', label: t('admin.affiliates.records.user'), sortable: true },
    { key: 'amount', label: t('admin.affiliates.records.transferAmount'), sortable: true },
    { key: 'balance_after', label: t('admin.affiliates.records.balanceAfter'), sortable: true },
    { key: 'available_quota_after', label: t('admin.affiliates.records.availableQuotaAfter'), sortable: true },
    { key: 'frozen_quota_after', label: t('admin.affiliates.records.frozenQuotaAfter'), sortable: true },
    { key: 'history_quota_after', label: t('admin.affiliates.records.historyQuotaAfter'), sortable: true },
    { key: 'created_at', label: t('admin.affiliates.records.transferredAt'), sortable: true },
  ]
})

// "显示列": the identity column of each record type is fixed
const { visibleColumns, menuItems: columnMenuItems } = useListColumnMenu({
  storageKey: `admin-affiliate-${props.type}-hidden-columns`,
  columns,
  fixed: ['inviter', 'order', 'user'],
  defaultHidden: props.type === 'transfers' ? ['available_quota_after', 'frozen_quota_after'] : []
})

const sortStorageKey = computed(() => `admin-affiliate-${props.type}-table-sort`)
// Same title and description keys as the route meta of each records page.
const pageHeaderKeys = computed(() => ({
  invites: { title: 'nav.affiliateInviteRecords', description: 'admin.affiliates.invitesDescription' },
  rebates: { title: 'nav.affiliateRebateRecords', description: 'admin.affiliates.rebatesDescription' },
  transfers: { title: 'nav.affiliateTransferRecords', description: 'admin.affiliates.transfersDescription' },
}[props.type]))

function loadInitialSortState(): { sort_by: string; sort_order: 'asc' | 'desc' } {
  const fallback = { sort_by: 'created_at', sort_order: 'desc' as 'asc' | 'desc' }
  try {
    const raw = localStorage.getItem(sortStorageKey.value)
    if (!raw) return fallback
    const parsed = JSON.parse(raw) as { key?: string; order?: string }
    const key = typeof parsed.key === 'string' ? parsed.key : ''
    if (!columns.value.some((column) => column.key === key && column.sortable)) return fallback
    return {
      sort_by: key,
      sort_order: parsed.order === 'asc' ? 'asc' : 'desc',
    }
  } catch {
    return fallback
  }
}

const sortState = reactive(loadInitialSortState())

function userTimezone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone
  } catch {
    return 'UTC'
  }
}

function buildParams(): ListAffiliateRecordsParams {
  return {
    page: pagination.page,
    page_size: pagination.page_size,
    search: filters.search.trim() || undefined,
    action: props.type === 'rebates' ? filters.action || undefined : undefined,
    source_type: props.type === 'rebates' ? filters.source_type || undefined : undefined,
    status: props.type === 'rebates' ? filters.status || undefined : undefined,
    start_at: filters.start_at || undefined,
    end_at: filters.end_at || undefined,
    sort_by: sortState.sort_by,
    sort_order: sortState.sort_order,
    timezone: userTimezone(),
  }
}

function resolveRebateAction(row: Partial<AffiliateRebateRecord>): 'accrue' | 'refund_reversal' {
  if (row.action === 'refund_reversal') return 'refund_reversal'
  if (row.action === 'accrue') return 'accrue'
  return Number(row.rebate_amount || 0) < 0 ? 'refund_reversal' : 'accrue'
}

function resolveRebateSource(
  row: Partial<AffiliateRebateRecord>,
): 'payment_order' | 'redeem_code' | 'sub_user_transfer' | 'adjustment' | null {
  if (row.source_type) return row.source_type
  return Number(row.order_id || 0) > 0 ? 'payment_order' : null
}

function rebateStatusBadgeColor(status: string): BadgeColor {
  if (status === 'available') return 'success'
  if (status === 'frozen') return 'warning'
  if (status === 'reversed') return 'error'
  return 'neutral'
}

async function fetchRecords(params: ListAffiliateRecordsParams): Promise<PaginatedResponse<AffiliateRecord>> {
  if (props.type === 'invites') {
    return affiliatesAPI.listInviteRecords(params)
  }
  if (props.type === 'rebates') {
    return affiliatesAPI.listRebateRecords(params)
  }
  return affiliatesAPI.listTransferRecords(params)
}

async function loadRecords() {
  const seq = ++loadSeq
  loading.value = true
  try {
    const res = await fetchRecords(buildParams())
    if (seq !== loadSeq) return
    records.value = res.items || []
    pagination.total = res.total || 0
    if (res.page_size > 0) pagination.page_size = res.page_size
  } catch (error) {
    if (seq !== loadSeq) return
    appStore.showError(extractI18nErrorMessage(error, t, 'admin.affiliates.errors', t('common.error')))
  } finally {
    if (seq === loadSeq) {
      loading.value = false
    }
  }
}

function debounceLoad() {
  if (debounceTimer) clearTimeout(debounceTimer)
  debounceTimer = setTimeout(() => reloadFromFirstPage(), 300)
}

function reloadFromFirstPage() {
  pagination.page = 1
  void loadRecords()
}

function handlePageChange(page: number) {
  pagination.page = page
  void loadRecords()
}

function handlePageSizeChange(size: number) {
  pagination.page_size = size
  pagination.page = 1
  void loadRecords()
}

function handleSort(key: string, order: 'asc' | 'desc') {
  sortState.sort_by = key
  sortState.sort_order = order
  pagination.page = 1
  void loadRecords()
}

function formatAmount(value: number | null | undefined): string {
  return Number(value || 0).toFixed(2)
}

function formatPercent(value: number | null | undefined): string {
  const rounded = Math.round(Number(value || 0) * 100) / 100
  return `${Number.isInteger(rounded) ? rounded.toString() : rounded.toString()}%`
}

function formatDateTime(value: string | null | undefined): string {
  return value ? formatDisplayDateTime(value) : '-'
}

async function openUserOverview(userId: number) {
  if (!userId) return
  overviewDialog.value = true
  overviewLoading.value = true
  selectedOverview.value = null
  try {
    selectedOverview.value = await affiliatesAPI.getUserOverview(userId)
  } catch (error) {
    overviewDialog.value = false
    appStore.showError(extractI18nErrorMessage(error, t, 'admin.affiliates.errors', t('common.error')))
  } finally {
    overviewLoading.value = false
  }
}

const UButton = resolveComponent('UButton')

const UserCell = defineComponent({
  props: {
    id: { type: Number, required: true },
    email: { type: String, default: '' },
    username: { type: String, default: '' },
    clickable: { type: Boolean, default: false },
  },
  emits: ['open'],
  setup(cellProps, { emit }) {
    return () => h('div', { class: 'space-y-0.5' }, [
      h('div', { class: 'font-mono text-xs tabular-nums text-muted' }, `#${cellProps.id}`),
      cellProps.clickable
        ? h(UButton, {
            color: 'primary',
            variant: 'link',
            size: 'sm',
            class: 'max-w-56 truncate p-0 font-medium',
            label: cellProps.email || '-',
            onClick: () => emit('open', cellProps.id),
          })
        : h('div', { class: 'max-w-56 truncate text-default' }, cellProps.email || '-'),
      h('div', { class: 'max-w-56 truncate text-muted' }, cellProps.username || '-'),
    ])
  },
})

const AmountText = defineComponent({
  props: {
    value: { type: Number, default: 0 },
    strong: { type: Boolean, default: false },
  },
  setup(amountProps) {
    return () => h('span', {
      class: amountProps.strong
        ? 'amount amount-positive'
        : 'tabular-nums text-highlighted',
    }, `$${formatAmount(amountProps.value)}`)
  },
})

const NullableAmountText = defineComponent({
  props: {
    value: { type: Number as PropType<number | null | undefined>, default: null },
  },
  setup(amountProps) {
    return () => {
      const value = amountProps.value
      if (value === null || value === undefined) {
        return h('span', { class: 'text-dimmed' }, '-')
      }
      return h(AmountText, { value })
    }
  },
})

const OverviewStat = defineComponent({
  props: {
    label: { type: String, required: true },
    value: { type: String, required: true },
    mono: { type: Boolean, default: false },
  },
  setup(statProps) {
    return () => h('div', [
      h('dt', { class: 'text-xs text-muted' }, statProps.label),
      h('dd', {
        class: statProps.mono
          ? 'mt-0.5 font-mono text-base font-semibold text-highlighted'
          : 'mt-0.5 text-base font-semibold tabular-nums text-highlighted',
      }, statProps.value),
    ])
  },
})

onMounted(() => {
  void loadRecords()
})

onUnmounted(() => {
  if (debounceTimer) {
    clearTimeout(debounceTimer)
    debounceTimer = null
  }
})
</script>
