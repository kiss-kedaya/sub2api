<template>
  <div class="space-y-4">
    <UsageStatsCards
      :stats="usageStats"
      :loading="statsLoading"
      :show-account-cost="false"
      :strike-standard-cost="false"
      :owner-cost-label="ownerCostLabel"
    />

    <!-- Tenant-scoped Usage Charts (reusing main-site TokenUsageTrend & ModelDistributionChart) -->
    <section class="space-y-3" data-testid="subsite-usage-charts">
      <div class="flex flex-wrap items-center justify-between gap-2">
        <h3 class="text-sm font-semibold text-highlighted">
          {{ t('subsiteAdmin.usage.chartsTitle') }}
        </h3>
        <div class="flex items-center gap-2">
          <span class="text-xs font-medium text-muted">{{ t('subsiteAdmin.usage.granularity') }}</span>
          <div class="w-32">
            <Select
              v-model="granularity"
              :options="granularityOptions"
              :searchable="false"
              data-testid="subsite-usage-granularity"
              @update:model-value="onGranularityChange"
            />
          </div>
        </div>
      </div>
      <div class="grid grid-cols-1 gap-4 lg:grid-cols-2">
        <TokenUsageTrend :trend-data="trendData" :loading="chartsLoading" :error="trendError" />
        <ModelDistributionChart
          v-model:metric="modelDistributionMetric"
          :model-stats="modelStats"
          :loading="chartsLoading"
          :model-stats-error="modelStatsError"
          :show-source-toggle="false"
          :show-metric-toggle="true"
          :enable-breakdown="false"
          :show-account-cost="false"
        />
      </div>
    </section>

    <section class="card rounded-xl overflow-visible">
      <div class="overflow-visible rounded-t-xl border-b border-gray-200/70 dark:border-dark-700/70">
        <div class="flex flex-wrap items-center justify-between gap-2 border-b border-gray-200/70 px-4 py-2.5 dark:border-dark-700/70 sm:px-5">
          <div class="inline-flex rounded-lg bg-elevated p-0.5" role="tablist">
            <button
              type="button"
              role="tab"
              data-testid="subsite-usage-tab-logs"
              class="rounded-md px-3 py-1.5 text-xs font-medium transition-colors"
              :class="activeTab === 'usage' ? 'bg-default text-highlighted shadow-xs ring ring-default' : 'text-muted hover:text-highlighted'"
              :aria-selected="activeTab === 'usage'"
              @click="activeTab = 'usage'"
            >
              {{ t('subsiteAdmin.usage.tabs.usage') }}
            </button>
            <button
              type="button"
              role="tab"
              data-testid="subsite-usage-tab-errors"
              class="rounded-md px-3 py-1.5 text-xs font-medium transition-colors"
              :class="activeTab === 'errors' ? 'bg-default text-highlighted shadow-xs ring ring-default' : 'text-muted hover:text-highlighted'"
              :aria-selected="activeTab === 'errors'"
              @click="switchToErrors"
            >
              {{ t('subsiteAdmin.usage.tabs.errors') }}
            </button>
            <button
              type="button"
              role="tab"
              data-testid="subsite-usage-tab-ranking"
              class="rounded-md px-3 py-1.5 text-xs font-medium transition-colors"
              :class="activeTab === 'ranking' ? 'bg-default text-highlighted shadow-xs ring ring-default' : 'text-muted hover:text-highlighted'"
              :aria-selected="activeTab === 'ranking'"
              @click="switchToRanking"
            >
              {{ t('subsiteAdmin.usage.tabs.ranking') }}
            </button>
          </div>
          <div class="flex flex-wrap items-center gap-x-4 gap-y-2">
            <div class="flex items-center" data-testid="subsite-usage-show-owner-cost-toggle">
              <UCheckbox
                :model-value="showOwnerCost"
                size="sm"
                :label="t('subsiteAdmin.usage.showOwnerCostLabel')"
                :ui="{ label: 'text-xs font-normal text-muted select-none cursor-pointer' }"
                data-testid="subsite-usage-show-owner-cost-checkbox"
                @update:model-value="onShowOwnerCostChange"
              />
            </div>
            <span class="hidden h-3.5 w-px bg-gray-200/80 dark:bg-dark-700/80 sm:block" aria-hidden="true" />
            <div class="flex items-center gap-2" data-testid="subsite-usage-ranking-public-toggle">
              <span class="text-xs text-muted">{{ t('subsiteAdmin.usage.rankingPublicLabel') }}</span>
              <USwitch
                :model-value="rankingPublicEnabled"
                :disabled="savingRankingPublic"
                :aria-label="t('subsiteAdmin.usage.rankingPublicLabel')"
                data-testid="subsite-usage-ranking-public-switch"
                @update:model-value="toggleRankingPublic"
              />
            </div>
          </div>
        </div>
        <UsageFilters
          ref="usageFiltersRef"
          v-model="draftFilters"
          flat
          mode="usage"
          :start-date="startDate"
          :end-date="endDate"
          :exporting="exporting"
          :model-options="modelOptions"
          :column-menu-items="activeTab === 'usage' ? columnMenuItems : []"
          :search-users-fn="subsiteAdminAPI.searchUsageUsers"
          :search-api-keys-fn="subsiteAdminAPI.searchUsageApiKeys"
          :search-accounts-fn="searchSelfOperatedAccounts"
          :load-groups-fn="subsiteAdminAPI.listUsageGroups"
          :show-cleanup="false"
          :show-account-filter="true"
          :show-upstream-audit-filter="false"
          :show-billing-mode-filter="false"
          :show-excel-export="false"
          :show-usage-detail-filters="activeTab !== 'errors'"
          @date-range-change="onDateRangeChange"
          @query="applyFilters"
          @refresh="refreshData"
          @reset="resetFilters"
          @export-csv="handleExportCsv"
        >
          <template #after-reset>
            <UButton
              color="neutral"
              variant="outline"
              icon="i-lucide-file-down"
              :loading="exporting"
              :label="t('subsiteAdmin.usage.exportCsv')"
              data-testid="subsite-usage-export-csv"
              @click="handleExportCsv"
            />
          </template>
        </UsageFilters>
      </div>

      <div v-show="activeTab === 'usage'" class="rounded-b-xl">
        <UsageTable
          flat
          :data="usageLogs"
          :loading="loading"
          :columns="visibleColumns"
          :show-account-billing="false"
          :show-upstream-endpoint="false"
          :owner-cost-label="ownerCostLabel"
          :distributed-upstream-label="t('admin.usage.distributedUpstream')"
          :server-side-sort="true"
          :default-sort-key="sortState.sort_by"
          :default-sort-order="sortState.sort_order"
          @sort="handleSort"
          @user-click="handleUserClick"
        />
        <div
          v-if="pagination.total > 0"
          class="border-t border-gray-200/70 px-4 py-3 dark:border-dark-700/70"
        >
          <Pagination
            :page="pagination.page"
            :total="pagination.total"
            :page-size="pagination.page_size"
            @update:page="handlePageChange"
            @update:page-size="handlePageSizeChange"
          />
        </div>
      </div>

      <div v-if="errorsMounted" v-show="activeTab === 'errors'" class="rounded-b-xl" data-testid="subsite-usage-errors-panel">
        <div class="flex flex-wrap items-center gap-3 border-b border-gray-200/70 px-4 py-2.5 dark:border-dark-700/70 sm:px-5">
          <div class="flex items-center gap-2">
            <span class="text-xs font-medium text-muted">{{ t('subsiteAdmin.usage.errors.categoryLabel') }}</span>
            <div class="w-44">
              <Select
                v-model="errorFilters.category"
                :options="errorCategoryOptions"
                :searchable="false"
                data-testid="subsite-usage-errors-category"
                @update:model-value="onErrorFilterChange"
              />
            </div>
          </div>
          <div class="flex items-center gap-2">
            <span class="text-xs font-medium text-muted">{{ t('subsiteAdmin.usage.errors.statusLabel') }}</span>
            <div class="w-36">
              <Select
                v-model="errorFilters.status_code"
                :options="errorStatusOptions"
                :searchable="false"
                data-testid="subsite-usage-errors-status"
                @update:model-value="onErrorFilterChange"
              />
            </div>
          </div>
        </div>
        <div
          v-if="errorsTotalCapped"
          data-testid="subsite-usage-errors-cap-hint"
          class="border-b border-gray-200/70 bg-elevated/60 px-4 py-2 text-xs text-muted dark:border-dark-700/70 sm:px-5"
        >
          {{ t('subsiteAdmin.usage.errors.maxPagesHint', { maxPages: ERROR_MAX_PAGE, total: errorsPagination.total }) }}
        </div>
        <UserErrorRequestsTable
          :flat="true"
          :show-user-column="true"
          :user-column-label="t('subsiteAdmin.usage.columns.user')"
          :rows="errorLogs"
          :total="errorsDisplayTotal"
          :loading="errorsLoading"
          :page="errorsPagination.page"
          :page-size="errorsPagination.page_size"
          :page-size-options="ERROR_PAGE_SIZE_OPTIONS"
          :fetch-detail-fn="subsiteAdminAPI.getUsageErrorDetail"
          :detail-labels="errorDetailLabels"
          @update:page="handleErrorsPageChange"
          @update:page-size="handleErrorsPageSizeChange"
          @sort="handleErrorsSort"
          @user-click="handleUserClick"
        />
      </div>

      <div v-if="rankingMounted" v-show="activeTab === 'ranking'" class="rounded-b-xl" data-testid="subsite-usage-ranking-panel">
        <UserTokenRanking
          ref="rankingRef"
          :start-date="startDate"
          :end-date="endDate"
          :filters="rankingFilters"
          :model="filters.model || undefined"
          :fetch-fn="fetchSubsiteUserBreakdown"
          @select-user="handleRankingSelectUser"
        />
      </div>
    </section>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import type { DropdownMenuItem } from '@nuxt/ui'
import { useI18n } from 'vue-i18n'
import { downloadBlob } from '@/utils/downloadBlob'
import {
  subsiteAdminAPI,
  type SubsiteUsageError,
  type SubsiteUsageErrorsParams,
  type SubsiteUsageQueryParams,
} from '@/api/subsiteAdmin'
import type { AdminUsageStatsResponse } from '@/api/admin/usage'
import { isStepUpCancelled } from '@/utils/stepUpErrors'
import { useAppStore } from '@/stores'
import { getPersistedPageSize } from '@/composables/usePersistedPageSize'
import { requestTypeToLegacyStream } from '@/utils/usageRequestType'
import { COMMON_ERROR_STATUS_CODES } from '@/utils/errorBadges'
import UsageStatsCards from '@/components/admin/usage/UsageStatsCards.vue'
import UsageFilters from '@/components/admin/usage/UsageFilters.vue'
import UsageTable from '@/components/admin/usage/UsageTable.vue'
import UserTokenRanking from '@/components/admin/usage/UserTokenRanking.vue'
import UserErrorRequestsTable from '@/components/user/UserErrorRequestsTable.vue'
import type { ErrorDetailExtraLabels } from '@/components/user/UserErrorDetailModal.vue'
import type { UserBreakdownParams } from '@/api/admin/dashboard'
import ModelDistributionChart from '@/components/charts/ModelDistributionChart.vue'
import TokenUsageTrend from '@/components/charts/TokenUsageTrend.vue'
import Pagination from '@/components/common/Pagination.vue'
import Select from '@/components/common/Select.vue'
import type { AdminUsageLog, ModelStat, TrendDataPoint } from '@/types'

const emit = defineEmits<{
  'view-user': [userId: number]
}>()

const { t } = useI18n()
const appStore = useAppStore()

const formatLD = (d: Date): string => {
  const year = d.getFullYear()
  const month = String(d.getMonth() + 1).padStart(2, '0')
  const day = String(d.getDate()).padStart(2, '0')
  const time = [d.getHours(), d.getMinutes(), d.getSeconds()]
    .map((v) => String(v).padStart(2, '0'))
    .join(':')
  return `${year}-${month}-${day}T${time}`
}

const getLast24HoursRangeDates = (): { start: string; end: string } => {
  const end = new Date()
  const start = new Date(end.getTime() - 24 * 60 * 60 * 1000)
  return {
    start: formatLD(start),
    end: formatLD(end),
  }
}

const defaultRange = getLast24HoursRangeDates()
const startDate = ref(defaultRange.start)
const endDate = ref(defaultRange.end)

const buildInitialFilters = (): SubsiteUsageQueryParams => ({
  user_id: undefined,
  api_key_id: undefined,
  account_id: undefined,
  group_id: undefined,
  model: undefined,
  request_id: undefined,
  request_type: undefined,
  native_compaction_v2: null,
  billing_type: null,
  start_date: startDate.value,
  end_date: endDate.value,
})

const filters = ref<SubsiteUsageQueryParams>(buildInitialFilters())
const draftFilters = ref<SubsiteUsageQueryParams>(buildInitialFilters())
const usageFiltersRef = ref<InstanceType<typeof UsageFilters> | null>(null)

const usageStats = ref<AdminUsageStatsResponse | null>(null)
const usageLogs = ref<AdminUsageLog[]>([])
const trendData = ref<TrendDataPoint[]>([])
const modelStats = ref<ModelStat[]>([])
const granularity = ref<'day' | 'hour'>('hour')
const modelDistributionMetric = ref<'tokens' | 'actual_cost'>('tokens')
const loading = ref(false)
const statsLoading = ref(false)
const chartsLoading = ref(false)
const trendError = ref(false)
const modelStatsError = ref(false)
const exporting = ref(false)

const granularityOptions = computed(() => [
  { value: 'hour', label: t('subsiteAdmin.usage.granularityHour') },
  { value: 'day', label: t('subsiteAdmin.usage.granularityDay') },
])

const browserTimezone = (() => {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || undefined
  } catch {
    return undefined
  }
})()

const modelOptions = computed<string[]>(() => {
  const models = new Set<string>()
  const rawStatsModels = (
    usageStats.value as
      | (AdminUsageStatsResponse & { models?: Record<string, unknown> | Array<string | { model?: string }> })
      | null
  )?.models
  if (Array.isArray(rawStatsModels)) {
    for (const item of rawStatsModels) {
      const name = typeof item === 'string' ? item.trim() : String(item?.model || '').trim()
      if (name) models.add(name)
    }
  } else if (rawStatsModels && typeof rawStatsModels === 'object') {
    for (const key of Object.keys(rawStatsModels)) {
      const name = key.trim()
      if (name) models.add(name)
    }
  }
  for (const item of modelStats.value) {
    const name = item.model?.trim()
    if (name) models.add(name)
  }
  for (const row of usageLogs.value) {
    const name = row.model?.trim()
    if (name) models.add(name)
  }
  return Array.from(models).sort()
})

const pagination = reactive({
  page: 1,
  page_size: getPersistedPageSize(),
  total: 0,
})

const sortState = reactive({
  sort_by: 'created_at',
  sort_order: 'desc' as 'asc' | 'desc',
})

const ALWAYS_VISIBLE = ['user', 'created_at']
const DEFAULT_HIDDEN_COLUMNS = ['reasoning_effort', 'request_id', 'user_agent', 'note']
const HIDDEN_COLUMNS_KEY = 'subsite-usage-hidden-columns'
const NOTE_COLUMN_DEFAULT_MIGRATION_KEY = 'subsite-usage-note-column-hidden-v1'
const SHOW_OWNER_COST_KEY = 'subsite-usage-show-owner-cost'

const loadInitialShowOwnerCost = (): boolean => {
  try {
    return localStorage.getItem(SHOW_OWNER_COST_KEY) !== '0'
  } catch {
    return true
  }
}

const showOwnerCost = ref<boolean>(loadInitialShowOwnerCost())
const ownerCostLabel = computed(() => (showOwnerCost.value ? t('subsiteAdmin.usage.ownerCost') : ''))

const onShowOwnerCostChange = (value: boolean | 'indeterminate') => {
  const next = value === true
  showOwnerCost.value = next
  try {
    localStorage.setItem(SHOW_OWNER_COST_KEY, next ? '1' : '0')
  } catch {
    // ignore storage errors
  }
}

const loadInitialHiddenColumns = (): Set<string> => {
  let hidden = new Set(DEFAULT_HIDDEN_COLUMNS)
  try {
    const raw = localStorage.getItem(HIDDEN_COLUMNS_KEY)
    if (raw) {
      const parsed = JSON.parse(raw)
      if (Array.isArray(parsed)) {
        hidden = new Set(parsed.map(String))
      }
    }
  } catch {
    // ignore storage errors
  }
  // The note column is new and defaults to hidden even for users with an older
  // persisted column layout. Once migrated, keep the user's explicit choice.
  let noteDefaultApplied = false
  try {
    noteDefaultApplied = localStorage.getItem(NOTE_COLUMN_DEFAULT_MIGRATION_KEY) === '1'
  } catch {
    // ignore storage errors
  }
  if (!noteDefaultApplied) {
    hidden.add('note')
    try {
      localStorage.setItem(NOTE_COLUMN_DEFAULT_MIGRATION_KEY, '1')
      localStorage.setItem(HIDDEN_COLUMNS_KEY, JSON.stringify([...hidden]))
    } catch {
      // ignore storage errors
    }
  }
  return hidden
}

const hiddenColumns = reactive<Set<string>>(loadInitialHiddenColumns())

const allColumns = computed(() => [
  { key: 'user', label: t('subsiteAdmin.usage.columns.user'), sortable: false },
  { key: 'note', label: t('subsiteAdmin.usage.columns.note'), sortable: false },
  { key: 'user_balance', label: t('subsiteAdmin.usage.columns.userBalance'), sortable: false },
  { key: 'api_key', label: t('subsiteAdmin.usage.columns.apiKey'), sortable: false },
  { key: 'account', label: t('subsiteAdmin.usage.columns.account'), sortable: false },
  { key: 'model', label: t('subsiteAdmin.usage.columns.model'), sortable: true },
  { key: 'reasoning_effort', label: t('usage.reasoningEffort'), sortable: false },
  { key: 'endpoint', label: t('subsiteAdmin.usage.columns.endpoint'), sortable: false },
  { key: 'group', label: t('subsiteAdmin.usage.columns.group'), sortable: false },
  { key: 'stream', label: t('subsiteAdmin.usage.columns.type'), sortable: false },
  { key: 'tokens', label: t('subsiteAdmin.usage.columns.tokens'), sortable: false },
  { key: 'cost', label: t('subsiteAdmin.usage.columns.cost'), sortable: false },
  { key: 'latency', label: t('subsiteAdmin.usage.columns.duration'), sortable: false },
  { key: 'created_at', label: t('subsiteAdmin.usage.columns.createdAt'), sortable: true },
  { key: 'request_id', label: t('admin.usage.requestId'), sortable: false },
  { key: 'response_msg_id', label: t('admin.usage.responseMsgId'), sortable: false },
  { key: 'user_agent', label: t('subsiteAdmin.usage.columns.userAgent'), sortable: false },
  { key: 'ip_address', label: t('subsiteAdmin.usage.columns.ipAddress'), sortable: false },
])

const visibleColumns = computed(() =>
  allColumns.value.filter(
    (col) => ALWAYS_VISIBLE.includes(col.key) || !hiddenColumns.has(col.key),
  ),
)

const isColumnVisible = (key: string) => !hiddenColumns.has(key)

const toggleColumn = (key: string) => {
  if (hiddenColumns.has(key)) hiddenColumns.delete(key)
  else hiddenColumns.add(key)
  try {
    localStorage.setItem(HIDDEN_COLUMNS_KEY, JSON.stringify([...hiddenColumns]))
  } catch {
    // ignore storage errors
  }
}

const columnMenuItems = computed<DropdownMenuItem[]>(() =>
  allColumns.value
    .filter((col) => !ALWAYS_VISIBLE.includes(col.key))
    .map((col) => ({
      label: col.label,
      type: 'checkbox' as const,
      checked: isColumnVisible(col.key),
      onUpdateChecked: () => toggleColumn(col.key),
    })),
)

const buildQueryParams = (includePagination = true): SubsiteUsageQueryParams => {
  const requestType = filters.value.request_type
  const legacyStream = requestType
    ? requestTypeToLegacyStream(requestType)
    : filters.value.stream
  const base: SubsiteUsageQueryParams = {
    start_date: filters.value.start_date || startDate.value,
    end_date: filters.value.end_date || endDate.value,
    user_id: filters.value.user_id,
    api_key_id: filters.value.api_key_id,
    account_id: filters.value.account_id,
    group_id: filters.value.group_id,
    model: filters.value.model?.trim() || undefined,
    request_id: filters.value.request_id?.trim() || undefined,
    request_type: requestType,
    stream: legacyStream === null ? undefined : legacyStream,
    native_compaction_v2: filters.value.native_compaction_v2,
    billing_type: filters.value.billing_type,
  }
  if (!includePagination) return base
  return {
    ...base,
    page: pagination.page,
    page_size: pagination.page_size,
    exact_total: false,
    sort_by: sortState.sort_by,
    sort_order: sortState.sort_order,
  }
}

let logsSeq = 0
let statsSeq = 0
let chartsSeq = 0

const loadLogs = async () => {
  const seq = ++logsSeq
  loading.value = true
  try {
    const res = await subsiteAdminAPI.listUsage(buildQueryParams(true))
    if (seq !== logsSeq) return
    usageLogs.value = res.items || []
    pagination.total = res.total || 0
  } catch (error: any) {
    if (seq !== logsSeq) return
    if (isStepUpCancelled(error)) return
    appStore.showError(error?.message || t('subsiteAdmin.usage.loadFailed'))
  } finally {
    if (seq === logsSeq) loading.value = false
  }
}

const loadStats = async () => {
  const seq = ++statsSeq
  statsLoading.value = true
  try {
    const stats = await subsiteAdminAPI.getUsageStats(buildQueryParams(false))
    if (seq !== statsSeq) return
    usageStats.value = stats
  } catch (error: any) {
    if (seq !== statsSeq) return
    if (!isStepUpCancelled(error)) {
      usageStats.value = null
    }
  } finally {
    if (seq === statsSeq) statsLoading.value = false
  }
}

const loadCharts = async () => {
  const seq = ++chartsSeq
  chartsLoading.value = true
  trendError.value = false
  modelStatsError.value = false
  const { request_id: _ignoredRequestId, ...chartQuery } = buildQueryParams(false)
  const baseParams = {
    ...chartQuery,
    timezone: browserTimezone,
  }
  try {
    const [trendOutcome, modelsOutcome] = await Promise.allSettled([
      typeof subsiteAdminAPI.getUsageTrend === 'function'
        ? subsiteAdminAPI.getUsageTrend({ ...baseParams, granularity: granularity.value })
        : Promise.resolve(null),
      typeof subsiteAdminAPI.getUsageModels === 'function'
        ? subsiteAdminAPI.getUsageModels(baseParams)
        : Promise.resolve(null),
    ])
    if (seq !== chartsSeq) return

    let firstErrorMessage: string | null = null

    if (trendOutcome.status === 'fulfilled') {
      trendData.value = Array.isArray(trendOutcome.value?.trend) ? trendOutcome.value.trend : []
      trendError.value = false
    } else if (!isStepUpCancelled(trendOutcome.reason)) {
      trendData.value = []
      trendError.value = true
      firstErrorMessage =
        (trendOutcome.reason as { message?: string } | null)?.message ||
        t('admin.dashboard.failedToLoad')
    }

    if (modelsOutcome.status === 'fulfilled') {
      modelStats.value = Array.isArray(modelsOutcome.value?.models) ? modelsOutcome.value.models : []
      modelStatsError.value = false
    } else if (!isStepUpCancelled(modelsOutcome.reason)) {
      modelStats.value = []
      modelStatsError.value = true
      if (!firstErrorMessage) {
        firstErrorMessage =
          (modelsOutcome.reason as { message?: string } | null)?.message ||
          t('admin.dashboard.failedToLoad')
      }
    }

    if (firstErrorMessage) {
      appStore.showError(firstErrorMessage)
    }
  } finally {
    if (seq === chartsSeq) chartsLoading.value = false
  }
}

const onGranularityChange = () => {
  void loadCharts()
}

const ERROR_MAX_PAGE = 500
const ERROR_MAX_PAGE_SIZE = 100
const ERROR_PAGE_SIZE_OPTIONS = [10, 20, 50, 100]

const activeTab = ref<'usage' | 'errors' | 'ranking'>('usage')
const errorsMounted = ref(false)
const errorsDirty = ref(false)
const errorLogs = ref<SubsiteUsageError[]>([])
const errorsLoading = ref(false)
const errorsPagination = reactive({
  page: 1,
  page_size: Math.min(getPersistedPageSize(), ERROR_MAX_PAGE_SIZE),
  total: 0,
})
const errorsMaxDisplayTotal = computed(() => ERROR_MAX_PAGE * errorsPagination.page_size)
const errorsDisplayTotal = computed(() => Math.min(errorsPagination.total, errorsMaxDisplayTotal.value))
const errorsTotalCapped = computed(() => errorsPagination.total > errorsMaxDisplayTotal.value)
const errorsSortState = reactive({
  sort_by: 'created_at',
  sort_order: 'desc' as 'asc' | 'desc',
})
const errorFilters = reactive<{ category: string; status_code: string }>({
  category: '',
  status_code: '',
})
let errorsSeq = 0

const errorCategoryOptions = computed(() => [
  { value: '', label: t('usage.errors.allCategories') },
  { value: 'auth', label: t('usage.errors.categories.auth') },
  { value: 'rate_limit', label: t('usage.errors.categories.rate_limit') },
  { value: 'quota', label: t('usage.errors.categories.quota') },
  { value: 'invalid_request', label: t('usage.errors.categories.invalid_request') },
  { value: 'service_unavailable', label: t('usage.errors.categories.service_unavailable') },
  { value: 'upstream', label: t('usage.errors.categories.upstream') },
  { value: 'internal', label: t('usage.errors.categories.internal') },
  { value: 'cyber', label: t('usage.errors.categories.cyber') },
])

const errorStatusOptions = computed(() => [
  { value: '', label: t('usage.errors.allStatuses') },
  ...COMMON_ERROR_STATUS_CODES.map((code) => ({ value: String(code), label: String(code) })),
])

const errorDetailLabels = computed<ErrorDetailExtraLabels>(() => ({
  user: t('subsiteAdmin.usage.columns.user'),
  requestId: t('subsiteAdmin.usage.errors.requestId'),
  duration: t('subsiteAdmin.usage.errors.duration'),
  accountSection: t('subsiteAdmin.usage.errors.selfAccountSection'),
  accountName: t('subsiteAdmin.usage.errors.accountName'),
  upstreamModel: t('subsiteAdmin.usage.errors.upstreamModel'),
  upstreamRequestId: t('subsiteAdmin.usage.errors.upstreamRequestId'),
  providerErrorCode: t('subsiteAdmin.usage.errors.providerErrorCode'),
  networkErrorType: t('subsiteAdmin.usage.errors.networkErrorType'),
}))

const buildErrorQueryParams = (): SubsiteUsageErrorsParams => {
  const statusNum = errorFilters.status_code ? Number(errorFilters.status_code) : undefined
  return {
    start_date: filters.value.start_date || startDate.value,
    end_date: filters.value.end_date || endDate.value,
    timezone: browserTimezone,
    user_id: filters.value.user_id,
    api_key_id: filters.value.api_key_id,
    group_id: filters.value.group_id,
    model: filters.value.model?.trim() || undefined,
    request_id: filters.value.request_id?.trim() || undefined,
    category: errorFilters.category || undefined,
    status_code: Number.isFinite(statusNum) ? statusNum : undefined,
    page: errorsPagination.page,
    page_size: errorsPagination.page_size,
    sort_by: errorsSortState.sort_by,
    sort_order: errorsSortState.sort_order,
  }
}

const loadErrors = async () => {
  if (typeof subsiteAdminAPI.listUsageErrors !== 'function') return
  const seq = ++errorsSeq
  errorsLoading.value = true
  try {
    const res = await subsiteAdminAPI.listUsageErrors(buildErrorQueryParams())
    if (seq !== errorsSeq) return
    errorLogs.value = res.items || []
    errorsPagination.total = res.total || 0
    if (typeof res.page === 'number' && res.page > 0) {
      errorsPagination.page = Math.min(res.page, ERROR_MAX_PAGE)
    }
    if (typeof res.page_size === 'number' && res.page_size > 0) {
      errorsPagination.page_size = Math.min(res.page_size, ERROR_MAX_PAGE_SIZE)
    }
  } catch (error: any) {
    if (seq !== errorsSeq) return
    if (isStepUpCancelled(error)) return
    appStore.showError(error?.message || t('subsiteAdmin.usage.errors.loadFailed'))
  } finally {
    if (seq === errorsSeq) errorsLoading.value = false
  }
}

const switchToErrors = () => {
  const firstOpen = !errorsMounted.value
  errorsMounted.value = true
  activeTab.value = 'errors'
  if (firstOpen || errorsDirty.value) {
    errorsDirty.value = false
    errorsPagination.page = 1
    void loadErrors()
  }
}

const onErrorFilterChange = () => {
  errorsPagination.page = 1
  void loadErrors()
}

const handleErrorsPageChange = (page: number) => {
  errorsPagination.page = Math.max(1, Math.min(page, ERROR_MAX_PAGE))
  void loadErrors()
}

const handleErrorsPageSizeChange = (pageSize: number) => {
  errorsPagination.page_size = Math.max(1, Math.min(pageSize, ERROR_MAX_PAGE_SIZE))
  errorsPagination.page = 1
  void loadErrors()
}

const handleErrorsSort = (key: string, order: 'asc' | 'desc') => {
  errorsSortState.sort_by = key
  errorsSortState.sort_order = order
  errorsPagination.page = 1
  void loadErrors()
}

const rankingMounted = ref(false)
const rankingRef = ref<InstanceType<typeof UserTokenRanking> | null>(null)
const rankingPublicEnabled = ref(false)
const rankingPublicLoaded = ref(false)
const savingRankingPublic = ref(false)
let rankingPublicSeq = 0

const rankingFilters = computed<Record<string, unknown>>(() => {
  const out: Record<string, unknown> = {}
  if (filters.value.user_id != null) out.user_id = filters.value.user_id
  if (filters.value.api_key_id != null) out.api_key_id = filters.value.api_key_id
  if (filters.value.group_id != null) out.group_id = filters.value.group_id
  if (filters.value.request_type != null) out.request_type = filters.value.request_type
  if (filters.value.billing_type != null) out.billing_type = filters.value.billing_type
  return out
})

const fetchSubsiteUserBreakdown = (params: UserBreakdownParams) =>
  subsiteAdminAPI.getUsageUserBreakdown({
    start_date: params.start_date,
    end_date: params.end_date,
    timezone: browserTimezone,
    user_id: params.user_id,
    api_key_id: params.api_key_id,
    group_id: params.group_id,
    model: params.model,
    request_type: params.request_type,
    billing_type: params.billing_type,
    sort_by: params.sort_by,
    limit: params.limit,
  })

const loadRankingPublicSetting = async () => {
  if (rankingPublicLoaded.value || typeof subsiteAdminAPI.getBrand !== 'function') return
  const seq = ++rankingPublicSeq
  try {
    const brand = await subsiteAdminAPI.getBrand()
    if (seq !== rankingPublicSeq) return
    if (brand && typeof brand.usage_ranking_public_enabled === 'boolean') {
      rankingPublicEnabled.value = brand.usage_ranking_public_enabled
    }
    rankingPublicLoaded.value = true
  } catch {
    // Non-blocking: default stays false.
  }
}

const toggleRankingPublic = async (next: boolean) => {
  if (savingRankingPublic.value || typeof subsiteAdminAPI.updateBrand !== 'function') return
  const saveSeq = ++rankingPublicSeq
  const prev = rankingPublicEnabled.value
  rankingPublicEnabled.value = next
  savingRankingPublic.value = true
  try {
    const updated = await subsiteAdminAPI.updateBrand({ usage_ranking_public_enabled: next })
    if (saveSeq !== rankingPublicSeq) return
    rankingPublicEnabled.value = updated?.usage_ranking_public_enabled ?? next
    rankingPublicLoaded.value = true
    appStore.showSuccess(
      rankingPublicEnabled.value
        ? t('subsiteAdmin.usage.rankingPublicSavedOn')
        : t('subsiteAdmin.usage.rankingPublicSavedOff'),
    )
  } catch (error: any) {
    if (saveSeq === rankingPublicSeq) {
      rankingPublicEnabled.value = prev
    }
    if (isStepUpCancelled(error)) return
    appStore.showError(error?.message || t('subsiteAdmin.usage.rankingPublicSaveFailed'))
  } finally {
    savingRankingPublic.value = false
  }
}

const switchToRanking = () => {
  rankingMounted.value = true
  activeTab.value = 'ranking'
}

const searchSelfOperatedAccounts = async (keyword: string): Promise<Array<{ id: number; name: string }>> => {
  if (typeof subsiteAdminAPI.listSelfOperatedAccounts !== 'function') return []
  try {
    const res = await subsiteAdminAPI.listSelfOperatedAccounts({
      page: 1,
      page_size: 20,
      search: keyword.trim() || undefined,
    })
    return (res.items || []).map((a) => ({ id: a.id, name: a.name }))
  } catch {
    return []
  }
}

const handleRankingSelectUser = (userId: number, email?: string) => {
  if (userId <= 0) return
  filterByUser(userId, email)
}

const rankingSnapshotKey = () => JSON.stringify([
  startDate.value,
  endDate.value,
  filters.value.model || '',
  rankingFilters.value,
])

const slideActivePresetWindow = (): { startDate: string; endDate: string } | null => {
  const refreshedRange = usageFiltersRef.value?.refreshActivePreset?.() ?? null
  if (!refreshedRange) return null
  startDate.value = refreshedRange.startDate
  endDate.value = refreshedRange.endDate
  return refreshedRange
}

const loadAll = async (options: { forceRankingReload?: boolean } = {}) => {
  const tasks: Promise<unknown>[] = [loadLogs(), loadStats(), loadCharts()]
  if (errorsMounted.value) {
    if (activeTab.value === 'errors') {
      errorsDirty.value = false
      tasks.push(loadErrors())
    } else {
      errorsDirty.value = true
    }
  }
  await Promise.all(tasks)
  if (rankingMounted.value && activeTab.value === 'ranking' && options.forceRankingReload !== false) {
    void rankingRef.value?.reload?.()
  }
}

const applyFilters = () => {
  const prevRankingKey = rankingSnapshotKey()
  // 点「查询」时同步滑动仍在生效的快捷时间窗（近24小时/今天等），避免默认 end_date 停留在打开页面那一刻。
  slideActivePresetWindow()
  filters.value = {
    ...draftFilters.value,
    start_date: startDate.value,
    end_date: endDate.value,
  }
  draftFilters.value = { ...filters.value }
  pagination.page = 1
  errorsPagination.page = 1
  void loadAll({ forceRankingReload: rankingSnapshotKey() === prevRankingKey })
}

const refreshData = () => {
  const prevRankingKey = rankingSnapshotKey()
  const refreshedRange = slideActivePresetWindow()
  if (refreshedRange) {
    filters.value = {
      ...filters.value,
      start_date: refreshedRange.startDate,
      end_date: refreshedRange.endDate,
    }
    draftFilters.value = {
      ...draftFilters.value,
      start_date: refreshedRange.startDate,
      end_date: refreshedRange.endDate,
    }
    pagination.page = 1
    errorsPagination.page = 1
  }
  void loadAll({ forceRankingReload: rankingSnapshotKey() === prevRankingKey })
}

const resetFilters = () => {
  const prevRankingKey = rankingSnapshotKey()
  const resetRange = usageFiltersRef.value?.resetToPreset?.('last24Hours') ?? null
  const range = resetRange
    ? { start: resetRange.startDate, end: resetRange.endDate }
    : getLast24HoursRangeDates()
  startDate.value = range.start
  endDate.value = range.end
  const defaults = buildInitialFilters()
  filters.value = { ...defaults }
  draftFilters.value = { ...defaults }
  errorFilters.category = ''
  errorFilters.status_code = ''
  pagination.page = 1
  errorsPagination.page = 1
  void loadAll({ forceRankingReload: rankingSnapshotKey() === prevRankingKey })
}

const onDateRangeChange = (range: { startDate: string; endDate: string; preset: string | null }) => {
  startDate.value = range.startDate
  endDate.value = range.endDate
  filters.value = {
    ...filters.value,
    start_date: range.startDate,
    end_date: range.endDate,
  }
  draftFilters.value = {
    ...draftFilters.value,
    start_date: range.startDate,
    end_date: range.endDate,
  }
  pagination.page = 1
  errorsPagination.page = 1
  void loadAll()
}

const handlePageChange = (page: number) => {
  pagination.page = page
  void loadLogs()
}

const handlePageSizeChange = (pageSize: number) => {
  pagination.page_size = pageSize
  pagination.page = 1
  void loadLogs()
}

const handleSort = (key: string, order: 'asc' | 'desc') => {
  sortState.sort_by = key
  sortState.sort_order = order
  pagination.page = 1
  void loadLogs()
}

const handleUserClick = (userId: number) => {
  if (userId > 0) {
    emit('view-user', userId)
  }
}

const handleExportCsv = async () => {
  if (exporting.value) return
  exporting.value = true
  try {
    const blob = await subsiteAdminAPI.exportUsageCsv(buildQueryParams(false))
    const filename = `subsite_usage_${startDate.value}_to_${endDate.value}.csv`.replace(/:/g, '-')
    downloadBlob(blob, filename)
    appStore.showSuccess(t('subsiteAdmin.usage.exportSuccess'))
  } catch (error: any) {
    if (isStepUpCancelled(error)) return
    appStore.showError(error?.message || t('subsiteAdmin.usage.exportFailed'))
  } finally {
    exporting.value = false
  }
}

onMounted(() => {
  void loadAll()
  void loadRankingPublicSetting()
})

const resolveUserFilterLabel = async (userId: number) => {
  if (typeof subsiteAdminAPI.searchUsageUsers !== 'function') return
  const revision = usageFiltersRef.value?.getUserSearchRevision?.()
  const isCurrent = () =>
    filters.value.user_id === userId &&
    usageFiltersRef.value?.getUserSearchRevision?.() === revision
  try {
    const matches = await subsiteAdminAPI.searchUsageUsers(String(userId))
    if (!isCurrent()) return
    const exact = matches.find((item) => item.id === userId)
    if (exact?.email) {
      usageFiltersRef.value?.setUserKeyword?.(exact.email)
    }
  } catch {
    // keep #id fallback
  }
}

const filterByUser = (userId: number, label?: string) => {
  if (!Number.isFinite(userId) || userId <= 0) return
  const normalizedLabel = label?.trim() || ''
  draftFilters.value = {
    ...draftFilters.value,
    user_id: userId,
    api_key_id: undefined,
  }
  filters.value = {
    ...filters.value,
    user_id: userId,
    api_key_id: undefined,
  }
  usageFiltersRef.value?.setUserKeyword?.(normalizedLabel || `#${userId}`)
  if (!normalizedLabel) {
    void resolveUserFilterLabel(userId)
  }
  activeTab.value = 'usage'
  pagination.page = 1
  void loadAll()
}

const filterByAccount = (accountId: number, label?: string) => {
  if (!Number.isFinite(accountId) || accountId <= 0) return
  const normalizedLabel = label?.trim() || ''
  draftFilters.value = {
    ...draftFilters.value,
    account_id: accountId,
  }
  filters.value = {
    ...filters.value,
    account_id: accountId,
  }
  usageFiltersRef.value?.setAdvancedOpen?.(true)
  usageFiltersRef.value?.setAccountKeyword?.(normalizedLabel || `#${accountId}`)
  activeTab.value = 'usage'
  pagination.page = 1
  void loadAll()
}

defineExpose({
  reload: loadAll,
  filterByUser,
  filterByAccount,
})
</script>
