<template>
  <AppLayout>
    <div class="admin-usage-workbench">
      <AdminPageHeader :title="t('admin.usage.title')" :description="t('admin.usage.description')" />
      <UsageSpendHero
        :stats="usageStats"
        :trend-data="trendData"
        :start-date="startDate"
        :end-date="endDate"
        :granularity="granularity"
        :trend-loading="showChartsLoading"
      >
        <template #controls>
          <div class="usage-range-controls">
            <div class="usage-control-cluster">
              <span class="text-xs font-medium text-muted">{{ t('admin.dashboard.timeRange') }}</span>
              <DateRangePicker
                ref="rangeToolbarRef"
                include-time
                trigger-class="h-9 rounded-xl max-sm:min-h-11 max-sm:justify-start max-sm:text-sm max-sm:ring-accented max-sm:[&>span]:flex-1 max-sm:[&>span]:text-left"
                v-model:start-date="startDate"
                v-model:end-date="endDate"
                @change="onDateRangeChange"
              />
            </div>
            <div class="usage-control-cluster">
              <span class="text-xs font-medium text-muted">{{ t('admin.dashboard.granularity') }}</span>
              <div
                class="inline-flex rounded-xl bg-elevated p-0.5 ring-1 ring-inset ring-default"
                role="radiogroup"
                :aria-label="t('admin.dashboard.granularity')"
                data-testid="admin-usage-granularity-segmented"
              >
                <button
                  v-for="opt in granularityOptions"
                  :key="opt.value"
                  type="button"
                  role="radio"
                  :aria-checked="granularity === opt.value"
                  :data-testid="`admin-usage-granularity-${opt.value}`"
                  :class="[
                    'min-h-8 rounded-lg px-3 text-xs font-medium transition-colors focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-primary max-sm:min-h-10',
                    granularity === opt.value
                      ? 'bg-default text-highlighted shadow-xs ring-1 ring-default'
                      : 'text-muted hover:text-highlighted'
                  ]"
                  @click="selectGranularity(opt.value as 'day' | 'hour')"
                >
                  {{ opt.label }}
                </button>
              </div>
            </div>
          </div>
        </template>
      </UsageSpendHero>
      <!-- Charts Section -->
      <section class="usage-analysis-workspace">
        <div class="usage-chart-grid">
          <ModelDistributionChart
            layout="table"
            v-model:source="modelDistributionSource"
            v-model:metric="modelDistributionMetric"
            :model-stats="requestedModelStats"
            :upstream-model-stats="upstreamModelStats"
            :mapping-model-stats="mappingModelStats"
            :loading="showModelStatsLoading"
            :show-source-toggle="true"
            :show-metric-toggle="true"
            :start-date="startDate"
            :end-date="endDate"
            :filters="breakdownFilters"
            :enable-breakdown="!isObserver"
          />
          <GroupDistributionChart
            layout="table"
            v-model:metric="groupDistributionMetric"
            :group-stats="groupStats"
            :loading="showChartsLoading"
            :show-metric-toggle="true"
            :start-date="startDate"
            :end-date="endDate"
            :filters="breakdownFilters"
            :enable-breakdown="!isObserver"
          />
        </div>
        <div class="usage-chart-grid">
          <EndpointDistributionChart
            layout="table"
            v-model:source="endpointDistributionSource"
            v-model:metric="endpointDistributionMetric"
            :endpoint-stats="inboundEndpointStats"
            :upstream-endpoint-stats="upstreamEndpointStats"
            :endpoint-path-stats="endpointPathStats"
            :loading="showEndpointStatsLoading"
            :show-source-toggle="true"
            :show-metric-toggle="true"
            :title="t('usage.endpointDistribution')"
            :start-date="startDate"
            :end-date="endDate"
            :filters="breakdownFilters"
            :enable-breakdown="!isObserver"
          />
          <TokenUsageTrend :trend-data="trendData" :loading="showChartsLoading" />
        </div>
      </section>
      <section class="usage-summary-strip">
        <UsageStatsCards :stats="usageStats" />
      </section>
      <!-- 明细区：tab 栏 + 筛选 + 内容收进同一张卡片，消除割裂感 -->
      <section class="card usage-detail-workspace rounded-xl">
        <div class="usage-detail-tabs" role="tablist">
          <button
            v-for="tab in detailTabs"
            :key="tab.key"
            type="button"
            role="tab"
            :aria-selected="activeTab === tab.key"
            data-testid="usage-detail-tab"
            class="usage-detail-tab"
            :class="activeTab === tab.key
              ? 'border-primary text-primary'
              : 'border-transparent text-muted'"
            @click="switchTab(tab.key)"
          >
            <Icon :name="tab.icon" size="sm" />
            {{ tab.label }}
          </button>
        </div>

        <!--
          手动查询：面板上的改动只落 draftFilters 草稿，点「查询」（或输入框回车）才复制成
          filters 并请求，避免改一个条件就打一轮接口。时间范围是页面级即时控件，切换即生效。
        -->
        <UsageFilters
          v-model="draftFilters"
          ref="usageFiltersRef"
          flat
          :show-date-range="false"
          :observer="isObserver"
          :mode="activeTab"
          :column-menu-items="columnMenuItems"
          class="usage-filter-panel"
          :start-date="startDate"
          :end-date="endDate"
          :exporting="exporting"
          :model-options="modelNameOptions"
          @date-range-change="onDateRangeChange"
          @query="queryFilters"
          @refresh="refreshData"
          @reset="resetFilters"
          @cleanup="openCleanupDialog"
          @export="exportToExcel()"
          @export-csv="exportToExcel('csv')"
        >
          <template #header-actions>
            <UButton
              v-if="!isObserver && activeTab === 'usage'"
              color="neutral"
              variant="ghost"
              size="sm"
              icon="i-kubai-folder-down"
              data-testid="admin-usage-export-tasks-trigger"
              @click="asyncExport.openModal"
            >
              {{ t('usage.exportTasks.menuLabel') }}
              <UBadge
                v-if="asyncExport.activeCount.value > 0"
                color="primary"
                variant="soft"
                size="sm"
                :label="String(asyncExport.activeCount.value)"
              />
            </UButton>
          </template>
        </UsageFilters>
        <div v-show="activeTab === 'usage'" class="usage-detail-content rounded-b-xl">
          <InflightUsagePanel
            :open="inflightOpen"
            :total="inflightTotal"
            :shown="inflightRows.length"
            :loading="inflightLoading"
            :loaded="inflightLoaded"
            :has-more="inflightHasMore"
            :error="inflightError"
            @toggle="toggleInflight"
            @refresh="loadInflight(false)"
            @more="loadMoreInflight"
          >
            <UsageTable
              :observer="isObserver"
              flat
              :data="inflightRows"
              :loading="inflightLoading"
              :columns="inflightColumns"
              @requestIdClick="handleRequestIdClick"
              @userClick="handleUserClick"
              :show-account-billing="true"
              :show-upstream-endpoint="true"
            />
          </InflightUsagePanel>
          <UsageTable
            :observer="isObserver"
            :allow-zero-output-diagnostic="!isObserver"
            flat
            :data="usageLogs"
            :loading="tableLoading"
            :columns="visibleColumns"
            @requestIdClick="handleRequestIdClick"
            :server-side-sort="true"
            :default-sort-key="'created_at'"
            :default-sort-order="'desc'"
            @sort="handleSort"
            @userClick="handleUserClick"
            @inspectZeroOutput="openZeroOutputDiagnostic"
            @ipGeoBatchFailed="handleIpGeoBatchFailed"
          />
          <Pagination v-if="pagination.total > 0" :page="pagination.page" :total="pagination.total" :page-size="pagination.page_size" @update:page="handlePageChange" @update:pageSize="handlePageSizeChange" />
        </div>
        <div v-if="errorsMounted" v-show="activeTab === 'errors'" class="usage-detail-content rounded-b-xl">
          <OpsErrorLogTable
            flat
            :rows="errRows" :total="errTotal" :loading="errLoading"
            :page="errPage" :page-size="errPageSize"
            :visible-column-keys="errVisibleColumnKeys"
            user-clickable
            @userClick="handleUserClick"
            @openErrorDetail="openError"
            @sort="onErrSort"
            @update:page="onErrPage"
            @update:pageSize="onErrPageSize"
            @ipGeoBatchFailed="handleIpGeoBatchFailed" />
        </div>
        <!-- 懒挂载：首次切到该 tab 才请求排行数据，之后随筛选自动刷新 -->
        <div v-if="rankingMounted" v-show="activeTab === 'ranking'" class="usage-detail-content rounded-b-xl">
          <UserTokenRanking
            ref="rankingRef"
            :start-date="startDate"
            :end-date="endDate"
            :filters="breakdownFilters"
            :model="filters.model"
            @select-user="handleRankingSelectUser"
          />
        </div>
      </section>
      <OpsErrorDetailModal v-if="showErrorModal" v-model:show="showErrorModal" :error-id="selectedErrorId" :error-type="'request'" />
    </div>
  </AppLayout>
  <UsageExportTasksModal
    v-if="!isObserver && asyncExport.modalOpen.value"
    :show="asyncExport.modalOpen.value"
    :jobs="asyncExport.jobs.value"
    :loading="asyncExport.loadingJobs.value"
    :downloading-ids="asyncExport.downloadingIds.value"
    :canceling-id="asyncExport.cancelingId.value"
    @close="asyncExport.closeModal"
    @refresh="() => asyncExport.refreshJobs()"
    @download="asyncExport.triggerDownload"
    @cancel="asyncExport.cancelJob"
  />
  <UsageCleanupDialog
    v-if="!isObserver"
    :show="cleanupDialogVisible"
    :filters="filters"
    :start-date="startDate"
    :end-date="endDate"
    :model-options="modelNameOptions"
    @close="cleanupDialogVisible = false"
  />
  <!-- Balance history modal triggered from usage table user click -->
  <UserBalanceHistoryModal
    v-if="!isObserver && showBalanceHistoryModal"
    :show="showBalanceHistoryModal"
    :user="balanceHistoryUser"
    :hide-actions="true"
    @close="showBalanceHistoryModal = false; balanceHistoryUser = null"
  />
  <!-- Super-admin-only zero-output raw upstream diagnostic modal -->
  <UsageZeroOutputDiagnosticModal
    v-if="!isObserver && zeroOutputDiagVisible"
    :show="zeroOutputDiagVisible"
    :row="zeroOutputDiagRow"
    @close="closeZeroOutputDiagnostic"
    @view-ops-errors="handleViewCorrelatedOpsErrors"
  />
</template>

<script setup lang="ts">
import { ref, reactive, computed, defineAsyncComponent, onMounted, onUnmounted, watch } from 'vue'
import type { DropdownMenuItem } from '@nuxt/ui'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { useAppStore } from '@/stores/app'; import { adminAPI } from '@/api/admin'; import { adminUsageAPI } from '@/api/admin/usage'
import { useAuthStore } from '@/stores/auth'
import { getPersistedPageSize } from '@/composables/usePersistedPageSize'
import { useDelayedLoading } from '@/composables/useDelayedLoading'
import { useAsyncUsageExport } from '@/composables/useAsyncUsageExport'
import { getViewCache, getViewCacheGeneration, isViewCacheGenerationCurrent, setViewCache } from '@/utils/viewCache'
import { buildErrorLogColumns } from '@/utils/errorLogColumns'
import { requestTypeToLegacyStream } from '@/utils/usageRequestType'
import AppLayout from '@/components/layout/AppLayout.vue'; import Pagination from '@/components/common/Pagination.vue'; import DateRangePicker from '@/components/common/DateRangePicker.vue'
import UsageStatsCards from '@/components/admin/usage/UsageStatsCards.vue'; import UsageFilters from '@/components/admin/usage/UsageFilters.vue'
import UsageTable from '@/components/admin/usage/UsageTable.vue'
import type UserTokenRankingComponent from '@/components/admin/usage/UserTokenRanking.vue'
import InflightUsagePanel from '@/components/admin/usage/InflightUsagePanel.vue'
import { defineAsyncModal, useIdleModalPrewarm } from '@/composables/useAsyncModal'

const UserTokenRanking = defineAsyncComponent(
  () => import('@/components/admin/usage/UserTokenRanking.vue'),
)
const OpsErrorLogTable = defineAsyncComponent(
  () => import('@/views/admin/ops/components/OpsErrorLogTable.vue'),
)
const usageExportTasksModal = defineAsyncModal(
  () => import('@/components/usage/UsageExportTasksModal.vue'),
  { name: 'UsageExportTasksModal', titleKey: 'usage.exportTasks.title', width: 'wide' },
)
const UsageExportTasksModal = usageExportTasksModal.component

const usageCleanupDialog = defineAsyncModal(
  () => import('@/components/admin/usage/UsageCleanupDialog.vue'),
  { name: 'UsageCleanupDialog', titleKey: 'admin.usage.cleanup.title', width: 'wide' },
)
const UsageCleanupDialog = usageCleanupDialog.component
const userBalanceHistoryModal = defineAsyncModal(
  () => import('@/components/admin/user/UserBalanceHistoryModal.vue'),
  { name: 'UserBalanceHistoryModal', width: 'wide' },
)
const UserBalanceHistoryModal = userBalanceHistoryModal.component
const opsErrorDetailModal = defineAsyncModal(
  () => import('@/views/admin/ops/components/OpsErrorDetailModal.vue'),
  { name: 'OpsErrorDetailModal', width: 'full' },
)
const OpsErrorDetailModal = opsErrorDetailModal.component
const usageZeroOutputDiagnosticModal = defineAsyncModal(
  () => import('@/components/admin/usage/UsageZeroOutputDiagnosticModal.vue'),
  { name: 'UsageZeroOutputDiagnosticModal', titleKey: 'admin.usage.zeroOutputDiag.title', width: 'wide' },
)
const UsageZeroOutputDiagnosticModal = usageZeroOutputDiagnosticModal.component
const idleUsageModalsPrewarm = useIdleModalPrewarm([opsErrorDetailModal, usageCleanupDialog, usageExportTasksModal])
import { listErrorLogs } from '@/api/admin/ops'
import type { OpsErrorLog } from '@/api/admin/ops'
import ModelDistributionChart from '@/components/charts/ModelDistributionChart.vue'; import GroupDistributionChart from '@/components/charts/GroupDistributionChart.vue'; import TokenUsageTrend from '@/components/charts/TokenUsageTrend.vue'
import EndpointDistributionChart from '@/components/charts/EndpointDistributionChart.vue'
import UsageSpendHero from '@/components/charts/UsageSpendHero.vue'
import Icon from '@/components/icons/Icon.vue'
import AdminPageHeader from '@/components/admin/page/AdminPageHeader.vue'
import type { AdminUsageLog, TrendDataPoint, ModelStat, GroupStat, EndpointStat, AdminUser } from '@/types'; import type { AdminUsageStatsResponse, AdminUsageQueryParams, CreateAdminUsageExportRequest } from '@/api/admin/usage'

const i18n = useI18n()
const { t } = i18n
const appStore = useAppStore()
const authStore = useAuthStore()
const isObserver = computed(() => authStore.isAdminObserver)
type DistributionMetric = 'tokens' | 'actual_cost'
type EndpointSource = 'inbound' | 'upstream' | 'path'
type ModelDistributionSource = 'requested' | 'upstream' | 'mapping'
interface AdminUsageInitCache {
  logs?: AdminUsageLog[]
  total?: number
  pageSize: number
  stats?: AdminUsageStatsResponse | null
  requestedModels?: ModelStat[]
  trendData?: TrendDataPoint[]
  groupStats?: GroupStat[]
}

const USAGE_CACHE_KEY = 'admin:usage:init'

const route = useRoute()
const router = typeof useRouter === 'function' ? useRouter() : null
const hasRouteQueryFilters = Boolean(
  route.query.user_id ||
  route.query.account_id ||
  route.query.group_id ||
  route.query.api_key_id ||
  route.query.start_date ||
  route.query.end_date
)
const initialPageSize = getPersistedPageSize()
const cachedUsageInit = !hasRouteQueryFilters
  ? getViewCache<AdminUsageInitCache>(USAGE_CACHE_KEY)
  : undefined
const hydratedUsageCache = Boolean(cachedUsageInit && cachedUsageInit.pageSize === initialPageSize)
const hydratedUsageLogs = Boolean(hydratedUsageCache && cachedUsageInit?.logs !== undefined)

const usageStats = ref<AdminUsageStatsResponse | null>(hydratedUsageCache ? (cachedUsageInit?.stats ?? null) : null)
const usageLogs = ref<AdminUsageLog[]>(hydratedUsageLogs ? (cachedUsageInit?.logs ?? []) : [])
const loading = ref(false)
const asyncExport = useAsyncUsageExport<CreateAdminUsageExportRequest>({
  scopeKey: 'admin',
  createJob: (payload) => adminUsageAPI.createExportJob(payload),
  listJobs: (limit) =>
    typeof adminUsageAPI.listExportJobs === 'function' ? adminUsageAPI.listExportJobs(limit) : Promise.resolve([]),
  cancelJob: (jobId) => adminUsageAPI.cancelExportJob(jobId),
  downloadJob: (jobId) => adminUsageAPI.downloadExportJob(jobId),
  onNotify: {
    info: (msg) => appStore.showInfo(msg),
    success: (msg) => appStore.showSuccess(msg),
    warning: (msg) => appStore.showWarning(msg),
    error: (msg) => appStore.showError(msg),
  },
  t,
})
const exporting = computed(() => asyncExport.creating.value)
const hasLoadedLogsOnce = ref(hydratedUsageLogs)
const hasLoadedChartsOnce = ref(Boolean(hydratedUsageCache && (cachedUsageInit?.trendData !== undefined || cachedUsageInit?.groupStats !== undefined)))
const trendData = ref<TrendDataPoint[]>(hydratedUsageCache ? (cachedUsageInit?.trendData ?? []) : [])
const requestedModelStats = ref<ModelStat[]>(hydratedUsageCache ? (cachedUsageInit?.requestedModels ?? []) : [])
const upstreamModelStats = ref<ModelStat[]>([])
const mappingModelStats = ref<ModelStat[]>([])
const groupStats = ref<GroupStat[]>(hydratedUsageCache ? (cachedUsageInit?.groupStats ?? []) : [])
const chartsLoading = ref(false)
const modelStatsLoading = ref(false)
const granularity = ref<'day' | 'hour'>('hour')
const modelDistributionMetric = ref<DistributionMetric>('tokens')
const modelDistributionSource = ref<ModelDistributionSource>('requested')
const loadedModelSources = reactive<Record<ModelDistributionSource, boolean>>({
  requested: false,
  upstream: false,
  mapping: false,
})
const groupDistributionMetric = ref<DistributionMetric>('tokens')
const endpointDistributionMetric = ref<DistributionMetric>('tokens')
const endpointDistributionSource = ref<EndpointSource>('inbound')
const inboundEndpointStats = ref<EndpointStat[]>(hydratedUsageCache ? (cachedUsageInit?.stats?.endpoints ?? []) : [])
const upstreamEndpointStats = ref<EndpointStat[]>(hydratedUsageCache ? (cachedUsageInit?.stats?.upstream_endpoints ?? []) : [])
const endpointPathStats = ref<EndpointStat[]>(hydratedUsageCache ? (cachedUsageInit?.stats?.endpoint_paths ?? []) : [])
const endpointStatsLoading = ref(false)

const tableLoading = useDelayedLoading(loading, {
  delayMs: 180,
  hasData: () => hasLoadedLogsOnce.value || usageLogs.value.length > 0,
})
const showChartsLoading = useDelayedLoading(chartsLoading, {
  delayMs: 180,
  hasData: () => hasLoadedChartsOnce.value || trendData.value.length > 0 || groupStats.value.length > 0,
})
const showModelStatsLoading = useDelayedLoading(modelStatsLoading, {
  delayMs: 180,
  hasData: () =>
    requestedModelStats.value.length > 0 ||
    upstreamModelStats.value.length > 0 ||
    mappingModelStats.value.length > 0,
})
const showEndpointStatsLoading = useDelayedLoading(endpointStatsLoading, {
  delayMs: 180,
  hasData: () => usageStats.value !== null,
})
let abortController: AbortController | null = null
let silentAbortController: AbortController | null = null
let chartInitTimer: ReturnType<typeof setTimeout> | null = null
let unmounted = false
let chartReqSeq = 0
let statsReqSeq = 0
let modelStatsReqSeq = 0
const cleanupDialogVisible = ref(false)
// Balance history modal state
const showBalanceHistoryModal = ref(false)
const balanceHistoryUser = ref<AdminUser | null>(null)

const breakdownFilters = computed(() => {
  const f: Record<string, any> = {}
  if (filters.value.user_id) f.user_id = filters.value.user_id
  if (filters.value.api_key_id) f.api_key_id = filters.value.api_key_id
  if (filters.value.account_id) f.account_id = filters.value.account_id
  if (filters.value.group_id) f.group_id = filters.value.group_id
  if (filters.value.request_type != null) f.request_type = filters.value.request_type
  if (filters.value.native_compaction_v2 != null) f.native_compaction_v2 = filters.value.native_compaction_v2
  if (filters.value.billing_type != null) f.billing_type = filters.value.billing_type
  return f
})

const modelNameOptions = computed(() =>
  Array.from(new Set(requestedModelStats.value.map((m) => m.model).filter(Boolean))).sort()
)

const handleUserClick = async (userId: number) => {
  if (isObserver.value) return
  try {
    const user = await adminAPI.users.getById(userId, true)
    balanceHistoryUser.value = user
    showBalanceHistoryModal.value = true
  } catch {
    appStore.showError(t('admin.usage.failedToLoadUser'))
  }
}

// Drill down from the per-user token ranking: scope the whole usage view to
// that user and jump to the usage-detail tab so the drill-down is visible.
const handleRankingSelectUser = (userId: number, email: string) => {
  filters.value = { ...filters.value, user_id: userId }
  draftFilters.value = { ...draftFilters.value, user_id: userId }
  usageFiltersRef.value?.setUserKeyword?.(email || `#${userId}`)
  activeTab.value = 'usage'
  applyFilters()
}

const granularityOptions = computed(() => [
  { value: 'day', label: t('admin.dashboard.day'), icon: 'i-kubai-calendar-days' },
  { value: 'hour', label: t('admin.dashboard.hour'), icon: 'i-kubai-clock' }
])
const selectGranularity = (next: 'day' | 'hour') => {
  if (granularity.value === next) return
  granularity.value = next
  void loadChartData()
}
// Use local timezone to avoid UTC timezone issues
const formatLD = (d: Date) => {
  const year = d.getFullYear()
  const month = String(d.getMonth() + 1).padStart(2, '0')
  const day = String(d.getDate()).padStart(2, '0')
  const time = [d.getHours(), d.getMinutes(), d.getSeconds()]
    .map(value => String(value).padStart(2, '0')).join(':')
  return `${year}-${month}-${day}T${time}`
}
const getLast24HoursRangeDates = (): { start: string; end: string } => {
  const end = new Date()
  const start = new Date(end.getTime() - 24 * 60 * 60 * 1000)
  return {
    start: formatLD(start),
    end: formatLD(end)
  }
}
const getGranularityForRange = (start: string, end: string): 'day' | 'hour' => {
  const startTime = new Date(start.includes('T') ? start : `${start}T00:00:00`).getTime()
  const endTime = new Date(end.includes('T') ? end : `${end}T00:00:00`).getTime()
  const daysDiff = Math.ceil((endTime - startTime) / (1000 * 60 * 60 * 24))
  return daysDiff <= 1 ? 'hour' : 'day'
}
const defaultRange = getLast24HoursRangeDates()
const startDate = ref(defaultRange.start); const endDate = ref(defaultRange.end)
const isDefaultDateRange = ref(true)
const buildInitialFilters = (): AdminUsageQueryParams => ({ user_id: undefined, model: undefined, group_id: undefined, request_type: undefined, native_compaction_v2: null, billing_type: null, start_date: startDate.value, end_date: endDate.value })
// filters = 已生效条件（表格/统计/图表/导出/清理都只读它）；draftFilters = 面板草稿。
// 面板上的每次改动只落草稿，点「查询」才复制成 filters 并请求，避免改一个条件就打一轮接口。
const filters = ref<AdminUsageQueryParams>(buildInitialFilters())
const draftFilters = ref<AdminUsageQueryParams>(buildInitialFilters())
const pagination = reactive({
  page: 1,
  page_size: initialPageSize,
  total: hydratedUsageLogs ? (cachedUsageInit?.total ?? 0) : 0,
})
const sortState = reactive({
  sort_by: 'created_at',
  sort_order: 'desc' as 'asc' | 'desc'
})

const getSingleQueryValue = (value: string | null | Array<string | null> | undefined): string | undefined => {
  if (Array.isArray(value)) return value.find((item): item is string => typeof item === 'string' && item.length > 0)
  return typeof value === 'string' && value.length > 0 ? value : undefined
}

const getNumericQueryValue = (value: string | null | Array<string | null> | undefined): number | undefined => {
  const raw = getSingleQueryValue(value)
  if (!raw) return undefined
  const parsed = Number(raw)
  return Number.isFinite(parsed) ? parsed : undefined
}

const applyRouteQueryFilters = () => {
  const queryStartDate = getSingleQueryValue(route.query.start_date)
  const queryEndDate = getSingleQueryValue(route.query.end_date)
  const queryUserId = getNumericQueryValue(route.query.user_id)
  const queryAccountId = getNumericQueryValue(route.query.account_id)
  const queryGroupId = getNumericQueryValue(route.query.group_id)
  const queryApiKeyId = getNumericQueryValue(route.query.api_key_id)

  if (queryStartDate) {
    startDate.value = queryStartDate
    isDefaultDateRange.value = false
  }
  if (queryEndDate) {
    endDate.value = queryEndDate
    isDefaultDateRange.value = false
  }

  filters.value = {
    ...filters.value,
    user_id: queryUserId,
    account_id: queryAccountId,
    group_id: queryGroupId,
    api_key_id: queryApiKeyId,
    start_date: startDate.value,
    end_date: endDate.value
  }
  draftFilters.value = { ...filters.value }
  granularity.value = getGranularityForRange(startDate.value, endDate.value)

  if (queryUserId) {
    usageFiltersRef.value?.setUserKeyword?.(`#${queryUserId}`)
  }
  if (queryApiKeyId) {
    usageFiltersRef.value?.setApiKeyKeyword?.(`#${queryApiKeyId}`)
  }
  if (queryAccountId) {
    usageFiltersRef.value?.setAccountKeyword?.(`#${queryAccountId}`)
    usageFiltersRef.value?.setAdvancedOpen?.(true)
  } else if (queryGroupId) {
    usageFiltersRef.value?.setAdvancedOpen?.(true)
  }
}

const loadRouteUserFilterLabel = async () => {
  const requestedUserId = filters.value.user_id
  if (!requestedUserId) return
  if (isObserver.value) {
    usageFiltersRef.value?.setUserKeyword?.(`#${requestedUserId}`)
    return
  }
  const userSearchRevision = usageFiltersRef.value?.getUserSearchRevision?.()

  const routeUserFilterIsCurrent = () => (
    filters.value.user_id === requestedUserId
    && usageFiltersRef.value?.getUserSearchRevision?.() === userSearchRevision
  )

  try {
    const user = await adminAPI.users.getById(requestedUserId, true)
    if (!routeUserFilterIsCurrent()) return
    usageFiltersRef.value?.setUserKeyword?.(user.email || String(requestedUserId))
  } catch {
    if (!routeUserFilterIsCurrent()) return
    usageFiltersRef.value?.setUserKeyword?.(String(requestedUserId))
  }
}

const loadRouteAccountFilterLabel = async () => {
  const requestedAccountId = filters.value.account_id
  if (!requestedAccountId) return
  if (isObserver.value || typeof adminAPI.accounts?.getById !== 'function') {
    usageFiltersRef.value?.setAccountKeyword?.(`#${requestedAccountId}`)
    return
  }
  const accountSearchRevision = usageFiltersRef.value?.getAccountSearchRevision?.()

  const routeAccountFilterIsCurrent = () => (
    filters.value.account_id === requestedAccountId
    && usageFiltersRef.value?.getAccountSearchRevision?.() === accountSearchRevision
  )

  try {
    const account = await adminAPI.accounts.getById(requestedAccountId)
    if (!routeAccountFilterIsCurrent()) return
    usageFiltersRef.value?.setAccountKeyword?.(account.name || `#${requestedAccountId}`)
  } catch {
    if (!routeAccountFilterIsCurrent()) return
    usageFiltersRef.value?.setAccountKeyword?.(`#${requestedAccountId}`)
  }
}

const onDateRangeChange = (range: { startDate: string; endDate: string; preset: string | null }) => {
  isDefaultDateRange.value = false
  startDate.value = range.startDate
  endDate.value = range.endDate
  usageFiltersRef.value?.syncCommittedRange?.(range.startDate, range.endDate, range.preset)
  rangeToolbarRef.value?.syncCommittedRange?.(range.startDate, range.endDate, range.preset)
  // 时间范围是独立的即时控件（页头也有同款），切换即生效；草稿只同步日期，不影响其它未提交的草稿条件。
  filters.value = {
    ...filters.value,
    start_date: range.startDate,
    end_date: range.endDate
  }
  draftFilters.value = {
    ...draftFilters.value,
    start_date: range.startDate,
    end_date: range.endDate
  }
  granularity.value = getGranularityForRange(range.startDate, range.endDate)
  applyFilters()
}

const buildUsageListParams = (
  page: number,
  pageSize: number,
  exactTotal: boolean,
  includeInflight = false
): AdminUsageQueryParams => {
  const requestType = filters.value.request_type
  const legacyStream = requestType ? requestTypeToLegacyStream(requestType) : filters.value.stream
  return {
    page,
    page_size: pageSize,
    exact_total: exactTotal,
    ...filters.value,
    request_id: filters.value.request_id?.trim() || undefined,
    stream: legacyStream === null ? undefined : legacyStream,
    sort_by: sortState.sort_by,
    sort_order: sortState.sort_order,
    include_inflight: includeInflight
  }
}

let logsGeneration = 0
const inflightOpen = ref(false)
const inflightRows = ref<AdminUsageLog[]>([])
const inflightLoading = ref(false)
const inflightLoaded = ref(false)
const inflightError = ref('')
const inflightPage = ref(1)
const inflightTotal = ref(0)
const inflightHasMore = computed(() => inflightRows.value.length < inflightTotal.value)
let inflightGeneration = 0
const loadInflight = async (append = false) => {
  const generation = ++inflightGeneration
  const page = append ? inflightPage.value + 1 : 1
  inflightLoading.value = true
  inflightError.value = ''
  try {
    const res = await adminAPI.usage.list({
      ...buildUsageListParams(page, 10, false, true),
      page,
      page_size: 10,
      inflight_only: true,
    })
    if (generation !== inflightGeneration) return
    const items = res.items || []
    inflightRows.value = append ? inflightRows.value.concat(items) : items
    inflightTotal.value = res.total || 0
    inflightPage.value = page
    inflightLoaded.value = true
  } catch (error) {
    if (generation !== inflightGeneration) return
    inflightError.value = t('usage.inflightLoadFailed')
    console.error('Failed to load inflight usage:', error)
  } finally {
    if (generation === inflightGeneration) inflightLoading.value = false
  }
}
const loadMoreInflight = () => {
  if (!inflightLoading.value && inflightHasMore.value) void loadInflight(true)
}
const toggleInflight = () => {
  inflightOpen.value = !inflightOpen.value
  if (inflightOpen.value) void loadInflight(false)
}
const isDefaultUsageQuery = () => (
  isDefaultDateRange.value &&
  pagination.page === 1 &&
  sortState.sort_by === 'created_at' &&
  sortState.sort_order === 'desc' &&
  !filters.value.user_id &&
  !filters.value.api_key_id &&
  !filters.value.account_id &&
  !filters.value.group_id &&
  !filters.value.model &&
  !filters.value.request_id &&
  filters.value.request_type == null &&
  filters.value.stream == null &&
  filters.value.native_compaction_v2 == null &&
  filters.value.billing_type == null &&
  !filters.value.billing_mode &&
  filters.value.upstream_model_mismatch == null
)

const persistUsageCache = (
  cacheGen: number,
  wasDefaultQuery: boolean,
  patch: Partial<AdminUsageInitCache>
) => {
  if (unmounted || !wasDefaultQuery || !isDefaultUsageQuery() || !isViewCacheGenerationCurrent(cacheGen)) return
  const existing = getViewCache<AdminUsageInitCache>(USAGE_CACHE_KEY)
  const targetPageSize = patch.pageSize ?? pagination.page_size
  const base: AdminUsageInitCache =
    existing && existing.pageSize === targetPageSize
      ? { ...existing }
      : { pageSize: targetPageSize }
  if (patch.logs !== undefined) base.logs = patch.logs
  if (patch.total !== undefined) base.total = patch.total
  if (patch.stats !== undefined) base.stats = patch.stats
  if (patch.requestedModels !== undefined) base.requestedModels = patch.requestedModels
  if (patch.trendData !== undefined) base.trendData = patch.trendData
  if (patch.groupStats !== undefined) base.groupStats = patch.groupStats
  setViewCache<AdminUsageInitCache>(USAGE_CACHE_KEY, base, { generation: cacheGen })
}

const loadLogs = async (silent = false) => {
  if (silent && loading.value) return
  const generation = silent ? logsGeneration : ++logsGeneration
  const cacheGen = getViewCacheGeneration()
  const wasDefaultQuery = isDefaultUsageQuery()
  const reqPageSize = pagination.page_size
  let c: AbortController
  if (silent) {
    silentAbortController?.abort()
    silentAbortController = new AbortController()
    c = silentAbortController
  } else {
    silentAbortController?.abort()
    silentAbortController = null
    abortController?.abort()
    abortController = new AbortController()
    c = abortController
    loading.value = true
  }
  try {
    const res = await adminAPI.usage.list(
      buildUsageListParams(pagination.page, reqPageSize, false),
      { signal: c.signal }
    )
    if (unmounted || generation !== logsGeneration || c.signal.aborted || !isViewCacheGenerationCurrent(cacheGen)) return
    usageLogs.value = res.items
    pagination.total = res.total
    hasLoadedLogsOnce.value = true
    persistUsageCache(cacheGen, wasDefaultQuery, {
      logs: res.items,
      total: res.total,
      pageSize: reqPageSize,
    })
    if (inflightOpen.value) void loadInflight(false)
  } catch (error: any) {
    if (!unmounted && !silent && !c.signal.aborted && isViewCacheGenerationCurrent(cacheGen)) {
      console.error('Failed to load usage logs:', error)
      appStore.showError(error?.message || t('common.error'))
    }
  } finally {
    if (silent) {
      if (silentAbortController === c) silentAbortController = null
    } else if (abortController === c) {
      loading.value = false
    }
  }
}
const loadStats = async (force = false) => {
  const seq = ++statsReqSeq
  const cacheGen = getViewCacheGeneration()
  const wasDefaultQuery = isDefaultUsageQuery()
  endpointStatsLoading.value = true
  try {
    const requestType = filters.value.request_type
    const legacyStream = requestType ? requestTypeToLegacyStream(requestType) : filters.value.stream
    const s = await adminAPI.usage.getStats({
      ...filters.value,
      stream: legacyStream === null ? undefined : legacyStream,
      ...(force ? { nocache: 1 } : {}),
    })
    if (unmounted || seq !== statsReqSeq || !isViewCacheGenerationCurrent(cacheGen)) return
    usageStats.value = s
    inboundEndpointStats.value = s.endpoints || []
    upstreamEndpointStats.value = s.upstream_endpoints || []
    endpointPathStats.value = s.endpoint_paths || []
    persistUsageCache(cacheGen, wasDefaultQuery, { stats: s })
  } catch (error) {
    if (unmounted || seq !== statsReqSeq || !isViewCacheGenerationCurrent(cacheGen)) return
    console.error('Failed to load usage stats:', error)
    inboundEndpointStats.value = []
    upstreamEndpointStats.value = []
    endpointPathStats.value = []
  } finally {
    if (seq === statsReqSeq) endpointStatsLoading.value = false
  }
}

// 失效模型统计缓存:仅标记需要重取,保留旧数据直到新数据到达(避免刷新时图表闪空)。
const invalidateModelStatsCache = () => {
  loadedModelSources.requested = false
  loadedModelSources.upstream = false
  loadedModelSources.mapping = false
}

const loadModelStats = async (source: ModelDistributionSource, force = false, bypassCache = false) => {
  if (!force && loadedModelSources[source]) {
    return
  }

  const seq = ++modelStatsReqSeq
  const cacheGen = getViewCacheGeneration()
  const wasDefaultQuery = isDefaultUsageQuery()
  modelStatsLoading.value = true
  try {
    const requestType = filters.value.request_type
    const legacyStream = requestType ? requestTypeToLegacyStream(requestType) : filters.value.stream
    const baseParams = {
      start_date: filters.value.start_date || startDate.value,
      end_date: filters.value.end_date || endDate.value,
      user_id: filters.value.user_id,
      model: filters.value.model,
      api_key_id: filters.value.api_key_id,
      account_id: filters.value.account_id,
      group_id: filters.value.group_id,
      request_type: requestType,
      stream: legacyStream === null ? undefined : legacyStream,
      native_compaction_v2: filters.value.native_compaction_v2,
      billing_type: filters.value.billing_type,
      upstream_model_mismatch: filters.value.upstream_model_mismatch,
      ...(bypassCache ? { refresh: true } : {}),
    }

    const response = await adminAPI.dashboard.getModelStats({ ...baseParams, model_source: source })

    if (unmounted || seq !== modelStatsReqSeq || !isViewCacheGenerationCurrent(cacheGen)) return

    const models = response.models || []
    if (source === 'requested') {
      requestedModelStats.value = models
      persistUsageCache(cacheGen, wasDefaultQuery, { requestedModels: models })
    } else if (source === 'upstream') {
      upstreamModelStats.value = models
    } else {
      mappingModelStats.value = models
    }
    loadedModelSources[source] = true
  } catch (error) {
    if (unmounted || seq !== modelStatsReqSeq || !isViewCacheGenerationCurrent(cacheGen)) return
    console.error('Failed to load model stats:', error)
    if (source === 'requested') {
      requestedModelStats.value = []
    } else if (source === 'upstream') {
      upstreamModelStats.value = []
    } else {
      mappingModelStats.value = []
    }
    loadedModelSources[source] = false
  } finally {
    if (seq === modelStatsReqSeq) modelStatsLoading.value = false
  }
}

const loadChartData = async (bypassCache = false) => {
  if (chartInitTimer !== null) {
    clearTimeout(chartInitTimer)
    chartInitTimer = null
  }
  const seq = ++chartReqSeq
  const cacheGen = getViewCacheGeneration()
  const wasDefaultQuery = isDefaultUsageQuery()
  chartsLoading.value = true
  try {
    const requestType = filters.value.request_type
    const legacyStream = requestType ? requestTypeToLegacyStream(requestType) : filters.value.stream
    const snapshot = await adminAPI.dashboard.getSnapshotV2({
      start_date: filters.value.start_date || startDate.value,
      end_date: filters.value.end_date || endDate.value,
      granularity: granularity.value,
      user_id: filters.value.user_id,
      model: filters.value.model,
      api_key_id: filters.value.api_key_id,
      account_id: filters.value.account_id,
      group_id: filters.value.group_id,
      request_type: requestType,
      stream: legacyStream === null ? undefined : legacyStream,
      native_compaction_v2: filters.value.native_compaction_v2,
      billing_type: filters.value.billing_type,
      upstream_model_mismatch: filters.value.upstream_model_mismatch,
      include_stats: false,
      include_trend: true,
      include_model_stats: false,
      include_group_stats: true,
      include_users_trend: false,
      ...(bypassCache ? { refresh: true } : {}),
    })
    if (unmounted || seq !== chartReqSeq || !isViewCacheGenerationCurrent(cacheGen)) return
    trendData.value = snapshot.trend || []
    groupStats.value = snapshot.groups || []
    hasLoadedChartsOnce.value = true
    persistUsageCache(cacheGen, wasDefaultQuery, {
      trendData: trendData.value,
      groupStats: groupStats.value,
    })
  } catch (error) { console.error('Failed to load chart data:', error) } finally { if (seq === chartReqSeq) chartsLoading.value = false }
}
const rankingSnapshotKey = () => JSON.stringify([
  startDate.value,
  endDate.value,
  filters.value.model ?? '',
  breakdownFilters.value,
])

// 把仍在生效的快捷时间窗（近24小时/今天等）滑到当前时刻，并同步页头与筛选栏两个时间选择器。
// 自定义时间段返回 null、原样保留。
const slideActivePresetWindow = (): { startDate: string; endDate: string } | null => {
  const presetRange =
    usageFiltersRef.value?.refreshActivePreset?.() ??
    rangeToolbarRef.value?.refreshActivePreset?.() ??
    null
  if (!presetRange) return null
  startDate.value = presetRange.startDate
  endDate.value = presetRange.endDate
  const preset =
    usageFiltersRef.value?.getActivePreset?.() ??
    rangeToolbarRef.value?.getActivePreset?.() ??
    null
  usageFiltersRef.value?.syncCommittedRange?.(presetRange.startDate, presetRange.endDate, preset)
  rangeToolbarRef.value?.syncCommittedRange?.(presetRange.startDate, presetRange.endDate, preset)
  return presetRange
}

const runApplyFilters = (options: { forceFresh?: boolean; prevRankingKey?: string } = {}) => {
  const forceFresh = options.forceFresh === true
  pagination.page = 1
  invalidateModelStatsCache()
  loadLogs()
  loadStats(forceFresh)
  loadModelStats(modelDistributionSource.value, true, forceFresh)
  loadChartData(forceFresh)
  errPage.value = 1
  if (activeTab.value === 'errors') {
    loadAdminErrors()
  } else {
    // A pending response must not repopulate the hidden tab under new filters.
    errReqSeq++
    errLoading.value = false
    errRows.value = []
    errTotal.value = 0
  }
  if (forceFresh && rankingMounted.value && options.prevRankingKey === rankingSnapshotKey()) {
    void rankingRef.value?.reload?.()
  }
}

// 「查询」按钮 / 筛选输入框回车：先将仍在生效的快捷时间窗滑到当前时刻（自定义时间段保持不变），
// 再把草稿整份复制为生效条件并强制拉取最新列表、统计与图表（即使筛选条件未改动也会更新）。
const queryFilters = () => {
  const prevRankingKey = rankingSnapshotKey()
  slideActivePresetWindow()
  filters.value = {
    ...draftFilters.value,
    start_date: startDate.value,
    end_date: endDate.value
  }
  // 查询后草稿与生效条件保持一致（下拉框清空值等归一化后回写，避免表单和结果对不上）。
  draftFilters.value = { ...filters.value }
  runApplyFilters({ forceFresh: true, prevRankingKey })
}
const applyFilters = () => {
  runApplyFilters()
}
const handleRequestIdClick = (requestID: string) => {
  filters.value.request_id = '=' + requestID
  draftFilters.value.request_id = '=' + requestID
  pagination.page = 1
  loadLogs()
}
const refreshData = () => {
  // 刷新时先把还在使用中的快捷时间窗（近24小时等）滑到当前时刻。
  // 页面默认窗口是加载那一刻算出来的，不滑的话新记录一直落在 end_date 之外，
  // 看起来就是"点了刷新没反应"。自定义范围原样保留。
  const prevRankingKey = rankingSnapshotKey()
  const presetRange = slideActivePresetWindow()
  if (presetRange) {
    filters.value = { ...filters.value, start_date: presetRange.startDate, end_date: presetRange.endDate }
    draftFilters.value = { ...draftFilters.value, start_date: presetRange.startDate, end_date: presetRange.endDate }
    pagination.page = 1
    errPage.value = 1
  }
  invalidateModelStatsCache()
  loadLogs()
  if (inflightOpen.value) void loadInflight(false)
  loadStats(true)
  loadModelStats(modelDistributionSource.value, true, true)
  loadChartData(true)
  if (activeTab.value === 'errors') loadAdminErrors()
  if (rankingMounted.value && prevRankingKey === rankingSnapshotKey()) {
    void rankingRef.value?.reload?.()
  }
}
const resetFilters = () => {
  const resetRange =
    usageFiltersRef.value?.resetToPreset?.('last24Hours') ??
    rangeToolbarRef.value?.resetToPreset?.('last24Hours') ??
    null
  const range = resetRange
    ? { start: resetRange.startDate, end: resetRange.endDate }
    : getLast24HoursRangeDates()
  isDefaultDateRange.value = true
  startDate.value = range.start
  endDate.value = range.end
  usageFiltersRef.value?.syncCommittedRange?.(range.start, range.end, 'last24Hours')
  rangeToolbarRef.value?.syncCommittedRange?.(range.start, range.end, 'last24Hours')
  const defaults: AdminUsageQueryParams = { start_date: startDate.value, end_date: endDate.value, request_type: undefined, native_compaction_v2: null, billing_type: null, billing_mode: undefined }
  // 重置同时清空草稿和已生效条件，然后立即按默认条件查询。
  filters.value = { ...defaults }
  draftFilters.value = { ...defaults }
  granularity.value = getGranularityForRange(startDate.value, endDate.value)
  applyFilters()
}
const handlePageChange = (p: number) => { pagination.page = p; loadLogs() }
const handlePageSizeChange = (s: number) => { pagination.page_size = s; pagination.page = 1; loadLogs() }
const handleSort = (key: string, order: 'asc' | 'desc') => {
  sortState.sort_by = key
  sortState.sort_order = order
  pagination.page = 1
  loadLogs()
}

const handleIpGeoBatchFailed = () => {
  appStore.showError(t('usage.ipGeo.batchFailed'))
}
const openCleanupDialog = () => { if (!isObserver.value) cleanupDialogVisible.value = true }

const exportToExcel = async (format: 'xlsx' | 'csv' = 'xlsx') => {
  if (isObserver.value) return
  if (exporting.value) return
  const listParams = buildUsageListParams(1, 20, false, false)
  let clientTZ = ''
  try {
    clientTZ = Intl.DateTimeFormat().resolvedOptions().timeZone || ''
  } catch {
    clientTZ = ''
  }
  const localeRef = (i18n as { locale?: { value?: string } }).locale
  const payload: CreateAdminUsageExportRequest = {
    format,
    locale: String(localeRef?.value ?? 'zh'),
    user_id: listParams.user_id,
    team_id: listParams.team_id ?? undefined,
    api_key_id: listParams.api_key_id,
    account_id: listParams.account_id,
    group_id: listParams.group_id,
    model: listParams.model,
    request_id: listParams.request_id,
    request_type: listParams.request_type,
    stream: listParams.stream,
    native_compaction_v2: listParams.native_compaction_v2 ?? undefined,
    billing_type: listParams.billing_type ?? undefined,
    billing_mode: listParams.billing_mode ?? undefined,
    upstream_model_mismatch: listParams.upstream_model_mismatch ?? undefined,
    start_date: listParams.start_date || startDate.value,
    end_date: listParams.end_date || endDate.value,
    timezone: clientTZ || undefined,
    sort_by: listParams.sort_by,
    sort_order: listParams.sort_order,
  }
  await asyncExport.startExport(format, payload)
}

// Column visibility
const ALWAYS_VISIBLE = ['user', 'created_at']
const DEFAULT_HIDDEN_COLUMNS = ['reasoning_effort', 'request_id', 'upstream_request_id', 'user_agent']
const HIDDEN_COLUMNS_KEY = 'usage-hidden-columns'
const HIDDEN_COLUMNS_VERSION_KEY = 'usage-hidden-columns-version'
// 隐藏列版本链：每级只把当级新增列加入隐藏集，不重置用户已显式打开的列。
const HIDDEN_COLUMNS_PREV_VERSION = 'request-id-hidden-by-default'
const HIDDEN_COLUMNS_CURRENT_VERSION = 'upstream-request-id-hidden-by-default'

const observerHiddenColumns = new Set(['user_balance', 'endpoint', 'request_id', 'response_msg_id', 'upstream_request_id', 'user_agent', 'ip_address'])
const allColumns = computed(() => [
  { key: 'user', label: t('admin.usage.user'), sortable: false },
  { key: 'user_balance', label: t('admin.usage.userBalance'), sortable: false },
  { key: 'api_key', label: t('usage.apiKeyFilter'), sortable: false },
  { key: 'account', label: t('admin.usage.account'), sortable: false },
  { key: 'model', label: t('usage.model'), sortable: true },
  { key: 'reasoning_effort', label: t('usage.reasoningEffort'), sortable: false },
  { key: 'endpoint', label: t('usage.endpoint'), sortable: false },
  { key: 'group', label: t('admin.usage.group'), sortable: false },
  { key: 'stream', label: t('usage.type'), sortable: false },
  { key: 'billing_mode', label: t('admin.usage.billingMode'), sortable: false },
  { key: 'tokens', label: t('usage.tokens'), sortable: false },
  { key: 'cost', label: t('usage.cost'), sortable: false },
  { key: 'latency', label: t('usage.latency'), sortable: false },
  { key: 'created_at', label: t('usage.time'), sortable: true },
  { key: 'request_id', label: t('admin.usage.requestId'), sortable: false },
  { key: 'response_msg_id', label: t('admin.usage.responseMsgId'), sortable: false },
  { key: 'upstream_request_id', label: t('admin.usage.upstreamRequestId'), sortable: false },
  { key: 'user_agent', label: t('usage.userAgent'), sortable: false },
  { key: 'ip_address', label: t('admin.usage.ipAddress'), sortable: false }
].filter(column => !isObserver.value || !observerHiddenColumns.has(column.key)))

// 在途信息独立于已完成记录的隐藏列设置，账户和分组始终可见。
const inflightColumnKeys = new Set(['user', 'account', 'model', 'group', 'stream', 'cost', 'latency', 'created_at', 'request_id'])
const inflightColumns = computed(() => allColumns.value
  .filter(column => inflightColumnKeys.has(column.key))
  .map(column => ({ ...column, sortable: false })))

const hiddenColumns = reactive<Set<string>>(new Set())

const toggleableColumns = computed(() =>
  allColumns.value.filter(col => !ALWAYS_VISIBLE.includes(col.key))
)

const visibleColumns = computed(() =>
  allColumns.value.filter(col =>
    ALWAYS_VISIBLE.includes(col.key) || !hiddenColumns.has(col.key)
  )
)

const isColumnVisible = (key: string) => !hiddenColumns.has(key)

const toggleColumn = (key: string) => {
  if (hiddenColumns.has(key)) {
    hiddenColumns.delete(key)
  } else {
    hiddenColumns.add(key)
  }
  try {
    localStorage.setItem(HIDDEN_COLUMNS_KEY, JSON.stringify([...hiddenColumns]))
    localStorage.setItem(HIDDEN_COLUMNS_VERSION_KEY, HIDDEN_COLUMNS_CURRENT_VERSION)
  } catch (e) {
    console.error('Failed to save columns:', e)
  }
}

// ---- 错误请求 tab 列设置(与用量明细同机制,独立存储) ----
const ERR_ALWAYS_VISIBLE = ['user', 'status', 'created_at', 'actions']
const ERR_DEFAULT_HIDDEN_COLUMNS = ['user_agent']
const ERR_HIDDEN_COLUMNS_KEY = 'usage-error-hidden-columns'

const errAllColumns = computed(() => buildErrorLogColumns(t))

const errHiddenColumns = reactive<Set<string>>(new Set())

const errToggleableColumns = computed(() =>
  errAllColumns.value.filter(col => !ERR_ALWAYS_VISIBLE.includes(col.key))
)

const errVisibleColumnKeys = computed(() =>
  errAllColumns.value
    .filter(col => ERR_ALWAYS_VISIBLE.includes(col.key) || !errHiddenColumns.has(col.key))
    .map(col => col.key)
)

const toggleErrColumn = (key: string) => {
  if (errHiddenColumns.has(key)) {
    errHiddenColumns.delete(key)
  } else {
    errHiddenColumns.add(key)
  }
  try {
    localStorage.setItem(ERR_HIDDEN_COLUMNS_KEY, JSON.stringify([...errHiddenColumns]))
  } catch (e) {
    console.error('Failed to save error columns:', e)
  }
}

const loadSavedErrColumns = () => {
  try {
    const saved = localStorage.getItem(ERR_HIDDEN_COLUMNS_KEY)
    const keys = saved ? (JSON.parse(saved) as string[]) : ERR_DEFAULT_HIDDEN_COLUMNS
    keys.forEach((key) => errHiddenColumns.add(key))
  } catch {
    ERR_DEFAULT_HIDDEN_COLUMNS.forEach((key) => errHiddenColumns.add(key))
  }
}

// 列设置下拉按当前 tab 分发
const currentToggleableColumns = computed(() =>
  activeTab.value === 'errors' ? errToggleableColumns.value : toggleableColumns.value
)
const isCurrentColumnVisible = (key: string) =>
  activeTab.value === 'errors' ? !errHiddenColumns.has(key) : isColumnVisible(key)
const toggleCurrentColumn = (key: string) =>
  activeTab.value === 'errors' ? toggleErrColumn(key) : toggleColumn(key)

const loadSavedColumns = () => {
  try {
    const saved = localStorage.getItem(HIDDEN_COLUMNS_KEY)
    if (saved) {
      (JSON.parse(saved) as string[]).forEach((key) => {
        hiddenColumns.add(key)
      })
      const savedVersion = localStorage.getItem(HIDDEN_COLUMNS_VERSION_KEY)
      if (savedVersion !== HIDDEN_COLUMNS_CURRENT_VERSION) {
        if (savedVersion !== HIDDEN_COLUMNS_PREV_VERSION) {
          hiddenColumns.add('request_id')
        }
        hiddenColumns.add('upstream_request_id')
        localStorage.setItem(HIDDEN_COLUMNS_KEY, JSON.stringify([...hiddenColumns]))
        localStorage.setItem(HIDDEN_COLUMNS_VERSION_KEY, HIDDEN_COLUMNS_CURRENT_VERSION)
      }
    } else {
      DEFAULT_HIDDEN_COLUMNS.forEach((key) => {
        hiddenColumns.add(key)
      })
      localStorage.setItem(HIDDEN_COLUMNS_VERSION_KEY, HIDDEN_COLUMNS_CURRENT_VERSION)
    }
  } catch {
    DEFAULT_HIDDEN_COLUMNS.forEach((key) => {
      hiddenColumns.add(key)
    })
  }
}

// Detail tabs
type DetailTab = 'usage' | 'errors' | 'ranking'
const activeTab = ref<DetailTab>('usage')
const detailTabs = computed(() => [
  { key: 'usage' as const, label: t('usage.tabs.usage'), icon: 'document' as const },
  { key: 'errors' as const, label: t('usage.tabs.errors'), icon: 'exclamationTriangle' as const },
  { key: 'ranking' as const, label: t('usage.tabs.ranking'), icon: 'chart' as const },
].filter(tab => !isObserver.value || tab.key === 'usage'))
const usageFiltersRef = ref<InstanceType<typeof UsageFilters> | null>(null)
const rangeToolbarRef = ref<InstanceType<typeof DateRangePicker> | null>(null)
const errorsMounted = ref(false)
const rankingMounted = ref(false)
const rankingRef = ref<InstanceType<typeof UserTokenRankingComponent> | null>(null)

const switchTab = (tab: DetailTab) => {
  if (isObserver.value && tab !== 'usage') return
  activeTab.value = tab
  if (tab === 'errors') {
    errorsMounted.value = true
    if (errRows.value.length === 0) loadAdminErrors()
  }
  if (tab === 'ranking') rankingMounted.value = true
}

// Error tab state
const errRows = ref<OpsErrorLog[]>([])
const errLoading = ref(false)
const errPage = ref(1)
const errPageSize = ref(20)
const errTotal = ref(0)
const errSortBy = ref('created_at')
const errSortOrder = ref<'asc' | 'desc'>('desc')
const showErrorModal = ref(false)
const selectedErrorId = ref<number | null>(null)

// 注意：'YYYY-MM-DDT00:00:00' 无时区后缀，按本地时区解析后再转 UTC——与页面其它日期处理语义一致，刻意如此，勿改成 'T00:00:00Z'
const toRFC3339 = (d: string | undefined, endOfRange = false): string | undefined => {
  if (!d) return undefined
  const date = new Date(d.includes('T') ? d : d + (endOfRange ? 'T23:59:59' : 'T00:00:00'))
  // Error-log queries use [start, end), just like usage queries.
  return new Date(date.getTime() + (endOfRange ? 1000 : 0)).toISOString()
}

let errReqSeq = 0

const loadAdminErrors = async () => {
  if (isObserver.value) return
  const seq = ++errReqSeq
  errLoading.value = true
  try {
    const resp = await listErrorLogs({
      page: errPage.value,
      page_size: errPageSize.value,
      view: 'all',
      start_time: toRFC3339(filters.value.start_date),
      end_time: toRFC3339(filters.value.end_date, true),
      user_id: filters.value.user_id ?? undefined,
      api_key_id: filters.value.api_key_id ?? undefined,
      account_id: filters.value.account_id ?? undefined,
      group_id: filters.value.group_id ?? undefined,
      model: filters.value.model || undefined,
      request_id: filters.value.request_id?.trim() || undefined,
      phase: filters.value.error_phase || undefined,
      category: filters.value.error_category || undefined,
      status_codes: filters.value.status_code != null ? String(filters.value.status_code) : undefined,
      sort_by: errSortBy.value,
      sort_order: errSortOrder.value,
    })
    if (unmounted || seq !== errReqSeq) return
    errRows.value = resp.items
    errTotal.value = resp.total
  } catch (error) {
    if (unmounted || seq !== errReqSeq) return
    console.error('Failed to load admin errors:', error)
    appStore.showError(t('usage.errors.failedToLoad'))
  } finally {
    if (seq === errReqSeq) errLoading.value = false
  }
}

const onErrSort = (sortBy: string, sortOrder: 'asc' | 'desc') => {
  errSortBy.value = sortBy
  errSortOrder.value = sortOrder
  errPage.value = 1
  loadAdminErrors()
}
const onErrPage = (p: number) => { errPage.value = p; loadAdminErrors() }
const onErrPageSize = (s: number) => { errPageSize.value = s; errPage.value = 1; loadAdminErrors() }
const openError = (id: number) => { selectedErrorId.value = id; showErrorModal.value = true }

const zeroOutputDiagVisible = ref(false)
const zeroOutputDiagRow = ref<AdminUsageLog | null>(null)
const openZeroOutputDiagnostic = (row: AdminUsageLog) => {
  if (isObserver.value) return
  zeroOutputDiagRow.value = row
  zeroOutputDiagVisible.value = true
}
const closeZeroOutputDiagnostic = () => {
  zeroOutputDiagVisible.value = false
  zeroOutputDiagRow.value = null
}
const handleViewCorrelatedOpsErrors = (clientRequestId: string) => {
  const cleaned = clientRequestId.trim()
  if (!cleaned) return
  const createdAtRaw = zeroOutputDiagRow.value?.created_at
  let timeRangeParam: '1h' | '6h' | '24h' = '1h'
  if (createdAtRaw) {
    const parsedTs = Date.parse(createdAtRaw)
    if (Number.isFinite(parsedTs)) {
      const ageMs = Date.now() - parsedTs
      if (ageMs > 6 * 60 * 60 * 1000) {
        timeRangeParam = '24h'
      } else if (ageMs > 60 * 60 * 1000) {
        timeRangeParam = '6h'
      }
    }
  }
  closeZeroOutputDiagnostic()
  if (router && typeof router.push === 'function') {
    void router.push({
      path: '/admin/ops',
      query: {
        tr: timeRangeParam,
        open_error_details: '1',
        error_type: 'request',
        client_request_id: cleaned,
      },
    })
  }
}

// 列设置收进筛选卡的「更多」菜单（UsageFilters 渲染），默认显示全部列（行为与改前一致）。
const columnMenuItems = computed<DropdownMenuItem[]>(() => (
  activeTab.value === 'ranking'
    ? []
    : currentToggleableColumns.value.map((column) => ({
        label: column.label,
        // value 只用于测试桩定位菜单项；Nuxt UI 会忽略未知字段
        value: column.key,
        type: 'checkbox' as const,
        checked: isCurrentColumnVisible(column.key),
        onUpdateChecked: () => toggleCurrentColumn(column.key),
        onSelect: (event: Event) => event.preventDefault(),
      }))
))

let routeQueryMounted = false

watch(
  [
    () => route.query.user_id,
    () => route.query.account_id,
    () => route.query.group_id,
    () => route.query.api_key_id,
    () => route.query.start_date,
    () => route.query.end_date,
  ],
  () => {
    if (!routeQueryMounted) return
    applyRouteQueryFilters()
    void loadRouteUserFilterLabel()
    void loadRouteAccountFilterLabel()
    applyFilters()
  },
)

onMounted(() => {
  routeQueryMounted = true
  applyRouteQueryFilters()
  void loadRouteUserFilterLabel()
  void loadRouteAccountFilterLabel()
  loadLogs(hydratedUsageLogs)
  loadStats()
  loadModelStats(modelDistributionSource.value, true)
  chartInitTimer = setTimeout(() => {
    chartInitTimer = null
    if (!unmounted) void loadChartData()
  }, 120)
  loadSavedColumns()
  loadSavedErrColumns()
  if (!isObserver.value) {
    void asyncExport.refreshJobs(true)
  }
  idleUsageModalsPrewarm.start()
})
onUnmounted(() => {
  unmounted = true
  idleUsageModalsPrewarm.cancel()
  if (chartInitTimer !== null) {
    clearTimeout(chartInitTimer)
    chartInitTimer = null
  }
  abortController?.abort()
  silentAbortController?.abort()
})

watch(modelDistributionSource, (source) => {
  void loadModelStats(source)
})

defineExpose({ requestedModelStats, refreshData })
</script>

<style scoped>
.admin-usage-workbench {
  display: grid;
  min-width: 0;
  gap: 18px;
}

.usage-summary-strip {
  min-width: 0;
}

.usage-summary-strip :deep(.card) {
  border-color: var(--signal-line);
  border-radius: 12px;
  box-shadow: inset 0 1px color-mix(in srgb, var(--signal-text) 6%, transparent);
}

.usage-analysis-workspace {
  display: grid;
  min-width: 0;
  gap: 14px;
}

.usage-range-controls,
.usage-control-cluster {
  display: flex;
  align-items: center;
}

.usage-range-controls {
  min-width: 0;
  flex-wrap: wrap;
  justify-content: flex-end;
  gap: 8px 16px;
}

.usage-control-cluster {
  min-width: 0;
  gap: 8px;
}

.usage-chart-grid {
  display: grid;
  min-width: 0;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 14px;
}

.usage-chart-grid :deep(.card) {
  min-width: 0;
  border-color: var(--signal-line);
  border-radius: 8px;
  box-shadow: inset 0 1px color-mix(in srgb, var(--signal-text) 5%, transparent);
  transition: border-color 140ms var(--ease-out);
}

.usage-detail-workspace {
  min-width: 0;
  overflow: visible;
  border: 1px solid var(--signal-line);
  background: var(--signal-surface);
  box-shadow: inset 0 1px color-mix(in srgb, var(--signal-text) 6%, transparent);
}

.usage-detail-tabs {
  display: flex;
  min-width: 0;
  overflow-x: auto;
  padding: 0 8px;
  border-bottom: 1px solid var(--signal-line);
  scrollbar-width: thin;
}

.usage-detail-tab {
  display: inline-flex;
  flex: 0 0 auto;
  align-items: center;
  gap: 6px;
  margin-bottom: -1px;
  padding: 12px 14px;
  border-bottom: 2px solid transparent;
  white-space: nowrap;
  font-size: 0.875rem;
  font-weight: 600;
  transition: color 140ms var(--ease-out), border-color 140ms var(--ease-out), background-color 140ms var(--ease-out);
}

@media (hover: hover) and (pointer: fine) {
  .usage-chart-grid :deep(.card:hover) {
    border-color: var(--signal-control-line);
  }

  .usage-detail-tab:hover {
    background: var(--signal-hover);
  }

  .usage-detail-tab[aria-selected='false']:hover {
    border-bottom-color: var(--ui-border-accented);
    color: var(--ui-text);
  }
}

.usage-filter-panel {
  border-bottom: 1px solid var(--signal-line);
  background: color-mix(in srgb, var(--signal-bg) 58%, var(--signal-surface));
}

.usage-detail-content {
  min-width: 0;
  overflow: hidden;
  border-radius: 0 0 12px 12px;
}

.usage-detail-content :deep(.table-wrapper) {
  max-width: 100%;
  overflow-x: auto;
}

.usage-detail-content :deep(th) {
  padding-top: 11px;
  padding-bottom: 11px;
}

.usage-detail-content :deep(td) {
  padding-top: 10px;
  padding-bottom: 10px;
}

@media (max-width: 1023px) {
  .usage-chart-grid {
    grid-template-columns: minmax(0, 1fr);
  }
}

@media (max-width: 639px) {
  .admin-usage-workbench {
    gap: 14px;
  }

  .usage-range-controls {
    width: 100%;
    flex-direction: column;
    align-items: stretch;
    gap: 8px;
  }

  .usage-control-cluster {
    display: grid;
    width: 100%;
    grid-template-columns: 4.75rem minmax(0, 1fr);
    align-items: center;
    gap: 8px;
  }

  .usage-control-cluster > span {
    flex-shrink: 0;
  }

  .usage-control-cluster > div {
    width: 100%;
    min-width: 0;
  }

  .usage-detail-tabs {
    padding-inline: 4px;
  }

  .usage-detail-tab {
    padding-inline: 12px;
  }
}

@media (prefers-reduced-motion: reduce) {
  .usage-chart-grid :deep(.card),
  .usage-detail-tab {
    transition: none;
  }
}
</style>
