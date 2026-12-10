<template>
  <AppLayout>
    <div class="signal-usage space-y-4">
      <UserPageHeader :title="t('usage.title')">
        <template #description>
          <span class="inline-flex items-center gap-1.5 tabular-nums"><UIcon name="i-lucide-calendar" class="size-4" />{{ startDate }} / {{ endDate }}</span>
        </template>
      </UserPageHeader>

      <!--
        No overflow clipping here: the rounded ring/corner is painted by the element itself
        (background + ring both follow border-radius), so nothing needs to be cropped. Clipping
        the content used to slice the cache-detail popover that opens out of the 总 Token cell.
      -->
      <div class="usage-stats-strip rounded-lg shadow-xs ring ring-default dark:shadow-none">
        <UsageStatsCards class="signal-usage-metrics" :stats="usageStats" :loading="showStatsLoading" :show-account-cost="false" :strike-standard-cost="true" />
      </div>

      <UCard class="shadow-xs dark:shadow-none" :ui="{ root: 'overflow-visible', body: 'p-3 sm:px-4 sm:py-3' }">
        <div class="grid grid-cols-1 gap-2.5 sm:flex sm:flex-wrap sm:items-center sm:gap-x-6 sm:gap-y-3">
          <div class="grid min-w-0 grid-cols-[4.75rem_minmax(0,1fr)] items-center gap-2 sm:flex sm:w-auto sm:items-center">
            <span class="shrink-0 text-sm font-medium text-muted">{{ t('admin.dashboard.timeRange') }}</span>
            <DateRangePicker
              ref="dateRangeRef"
              trigger-class="max-sm:h-10 max-sm:justify-start max-sm:text-sm max-sm:ring-accented max-sm:[&>span]:flex-1 max-sm:[&>span]:text-left"
              v-model:start-date="startDate"
              v-model:end-date="endDate"
              @change="onDateRangeChange"
            />
          </div>
          <div
            v-if="teamsEnabled && teamsStore && teamsStore.myTeams.length > 0 && activeTab !== 'errors'"
            class="grid min-w-0 grid-cols-[4.75rem_minmax(0,1fr)] items-center gap-2 sm:flex sm:w-auto sm:items-center"
            data-test="usage-team-scope"
          >
            <span class="shrink-0 text-sm font-medium text-muted">{{ t('teams.adapters.scopeLabel') }}</span>
            <div class="min-w-0 sm:w-48">
              <Select v-model="selectedTeamId" :options="teamScopeOptions" @change="onTeamScopeChange" />
            </div>
          </div>
          <div class="grid min-w-0 grid-cols-[4.75rem_minmax(0,1fr)] items-center gap-2 sm:ml-auto sm:flex sm:w-auto sm:items-center">
            <span class="shrink-0 text-sm font-medium text-muted">{{ t('admin.dashboard.granularity') }}</span>
            <div class="min-w-0 sm:w-36">
              <Select v-model="granularity" :options="granularityOptions" @change="() => loadChartData()" />
            </div>
          </div>
        </div>
      </UCard>

      <p
        v-if="statsBusyNotice"
        class="flex items-center gap-1.5 text-sm text-muted"
        role="status"
        data-testid="usage-stats-busy"
      >
        <UIcon name="i-lucide-clock" class="size-4 shrink-0" />
        {{ t(statsBusyNotice === 'retrying' ? 'usage.statsBusy' : 'usage.statsBusyGaveUp') }}
      </p>

      <div class="usage-charts grid grid-cols-1 gap-4 lg:grid-cols-2">
        <ModelDistributionChart
          v-model:metric="modelDistributionMetric"
          :model-stats="requestedModelStats"
          :animation-duration="chartAnimationDuration"
          :loading="showModelStatsLoading"
          :show-source-toggle="false"
          :show-metric-toggle="true"
          :enable-breakdown="false"
          :show-account-cost="false"
          :start-date="startDate"
          :end-date="endDate"
        />
        <GroupDistributionChart
          v-model:metric="groupDistributionMetric"
          :group-stats="groupStats"
          :animation-duration="chartAnimationDuration"
          :loading="showChartsLoading"
          :show-metric-toggle="true"
          :enable-breakdown="false"
          :show-account-cost="false"
          :start-date="startDate"
          :end-date="endDate"
        />
        <EndpointDistributionChart
          v-model:source="endpointDistributionSource"
          v-model:metric="endpointDistributionMetric"
          :endpoint-stats="inboundEndpointStats"
          :animation-duration="chartAnimationDuration"
          :upstream-endpoint-stats="upstreamEndpointStats"
          :endpoint-path-stats="endpointPathStats"
          :loading="showEndpointStatsLoading"
          :show-source-toggle="false"
          :show-metric-toggle="true"
          :enable-breakdown="false"
          :show-account-cost="false"
          :title="t('usage.endpointDistribution')"
          :start-date="startDate"
          :end-date="endDate"
        />
        <TokenUsageTrend :trend-data="trendData" :loading="showChartsLoading" :animation-duration="chartAnimationDuration" />
      </div>

      <UCard class="shadow-xs dark:shadow-none" :ui="{ root: 'overflow-visible', body: 'p-4 sm:p-5' }">
        <div v-if="activeTab === 'errors'" class="grid grid-cols-1 items-end gap-4 sm:grid-cols-2 xl:grid-cols-5">
          <UFormField :label="t('admin.usage.requestId')">
            <UInput v-model="errorFilter.request_id" type="text" name="usage-error-request-id" autocomplete="off" spellcheck="false" data-lpignore="true" data-1p-ignore="true" data-form-type="other" size="lg" class="w-full" :ui="{ base: 'py-[11px]' }" :placeholder="t('usage.requestIdPlaceholder')" @change="applyErrorFilters" @keyup.enter="applyErrorFilters" />
          </UFormField>
          <UFormField :label="t('usage.errors.keyName')">
            <Select v-model="errorFilter.api_key_id" :options="errorKeyOptions" @change="applyErrorFilters" />
          </UFormField>
          <UFormField :label="t('usage.errors.model')">
            <Select
              v-model="errorFilter.model"
              :options="errorModelOptions"
              searchable
              creatable
              clearable
              :placeholder="t('usage.errors.modelPlaceholder')"
              @change="applyErrorFilters"
            />
          </UFormField>
          <UFormField :label="t('usage.errors.category')">
            <Select v-model="errorFilter.category" :options="errorCategoryOptions" @change="applyErrorFilters" />
          </UFormField>
          <UFormField :label="t('usage.errors.status')">
            <Select v-model="errorFilter.status_code" :options="errorStatusOptions" @change="applyErrorFilters" />
          </UFormField>
        </div>
        <div v-else class="grid grid-cols-1 items-end gap-4 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4">
          <UFormField :label="t('admin.usage.requestId')">
            <UInput v-model="filters.request_id" type="text" name="usage-request-id" autocomplete="off" spellcheck="false" data-lpignore="true" data-1p-ignore="true" data-form-type="other" size="lg" class="w-full" :ui="{ base: 'py-[11px]' }" :placeholder="t('usage.requestIdPlaceholder')" @change="applyRequestIdFilter" @keyup.enter="applyRequestIdFilter" />
          </UFormField>
          <UFormField v-if="selectedTeamId === null || teamApiKeys.length > 0" :label="t('usage.apiKeyFilter')">
            <Select v-model="filters.api_key_id" :options="apiKeyOptions" @change="applyFilters" />
          </UFormField>
          <UFormField :label="t('usage.model')">
            <Select v-model="filters.model" :options="modelOptions" searchable @change="applyFilters" />
          </UFormField>
          <UFormField :label="t('admin.usage.group')">
            <Select v-model="filters.group_id" :options="groupOptions" searchable @change="applyFilters" />
          </UFormField>
          <UFormField :label="t('usage.type')">
            <Select v-model="filters.request_type" :options="requestTypeOptions" :placeholder="t('admin.usage.allTypes')" :searchable="false" @change="applyFilters" />
          </UFormField>
          <UFormField :label="t('usage.compactionFilter')">
            <Select v-model="filters.native_compaction_v2" :options="compactionOptions" @change="applyFilters" />
          </UFormField>
          <UFormField :label="t('admin.usage.billingType')">
            <Select v-model="filters.billing_type" :options="billingTypeOptions" @change="applyFilters" />
          </UFormField>
          <UFormField :label="t('admin.usage.billingMode')">
            <Select v-model="filters.billing_mode" :options="billingModeOptions" @change="applyFilters" />
          </UFormField>
        </div>
      </UCard>

      <div class="flex flex-wrap items-center justify-between gap-3">
        <div v-if="errorViewEnabled || usageRankingEnabled" class="usage-tabs rounded-lg" role="tablist">
          <button type="button" role="tab" class="usage-tab rounded-md" :aria-selected="activeTab === 'usage'" @click="activeTab = 'usage'">
            {{ t('usage.tabs.usage') }}
          </button>
          <button v-if="errorViewEnabled" type="button" role="tab" class="usage-tab rounded-md" :aria-selected="activeTab === 'errors'" @click="switchToErrors">
            {{ t('usage.tabs.errors') }}
          </button>
          <button v-if="usageRankingEnabled" type="button" role="tab" data-testid="usage-tab-ranking" class="usage-tab rounded-md" :aria-selected="activeTab === 'ranking'" @click="switchToRanking">
            {{ t('usage.tabs.ranking') }}
          </button>
        </div>
        <div class="ml-auto flex flex-wrap items-center justify-end gap-2">
          <UButton
            color="neutral"
            variant="outline"
            icon="i-lucide-refresh-cw"
            class="min-h-11 min-w-11 sm:min-h-0 sm:min-w-0"
            :ui="{ leadingIcon: (activeTab === 'errors' ? errorLoading : loading) ? 'animate-spin motion-reduce:animate-none' : '' }"
            :disabled="activeTab === 'errors' ? errorLoading : loading"
            :title="t('common.refresh')"
            :aria-label="t('common.refresh')"
            @click="refreshData"
          />
          <UButton
            color="neutral"
            variant="outline"
            icon="i-lucide-filter-x"
            class="min-h-11 min-w-11 sm:min-h-0 sm:min-w-0"
            :title="t('common.reset')"
            :aria-label="t('common.reset')"
            @click="resetFilters"
          />
          <div v-if="activeTab !== 'ranking'" class="relative" ref="columnDropdownRef">
            <UButton
              color="neutral"
              variant="outline"
              icon="i-lucide-columns-3"
              class="min-h-11 min-w-11 sm:min-h-0 sm:min-w-0"
              data-testid="usage-column-settings"
              :title="t('admin.users.columnSettings')"
              :aria-label="t('admin.users.columnSettings')"
              :aria-expanded="showColumnDropdown"
              @click="toggleColumnDropdown"
            />
            <Teleport to="body">
              <div
                v-if="showColumnDropdown"
                ref="columnDropdownMenuRef"
                :style="columnDropdownStyle"
                data-testid="usage-column-dropdown"
                :class="[
                  'fixed z-50 max-h-[min(20rem,calc(100dvh-16px))] w-52 overflow-y-auto rounded-lg bg-default p-1 shadow-(--app-shadow-popover) ring ring-default',
                  columnDropdownPlacement === 'top' ? 'origin-bottom' : 'origin-top'
                ]"
              >
                <button
                  v-for="col in currentToggleableColumns"
                  :key="col.key"
                  type="button"
                  :data-testid="`usage-column-toggle-${col.key}`"
                  @click="toggleCurrentColumn(col.key)"
                  class="flex min-h-11 w-full items-center justify-between rounded-md px-2.5 py-1.5 text-left text-sm text-default transition-colors focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary sm:min-h-0 [@media(hover:hover)_and_(pointer:fine)]:hover:bg-elevated"
                >
                  <span>{{ col.label }}</span>
                  <UIcon v-if="isCurrentColumnVisible(col.key)" name="i-lucide-check" class="size-4 text-highlighted" />
                </button>
              </div>
            </Teleport>
          </div>
          <UDropdownMenu v-if="activeTab === 'usage'" :items="exportMenuItems" :content="{ align: 'end' }">
            <UButton
              icon="i-lucide-download"
              trailing-icon="i-lucide-chevron-down"
              class="min-h-11 sm:min-h-0"
              :disabled="exporting"
              data-testid="usage-export-trigger"
            >
              {{ t(exportWaiting ? 'usage.exportWaiting' : exporting ? 'usage.exporting' : 'common.export') }}
            </UButton>
          </UDropdownMenu>
        </div>
      </div>

      <template v-if="activeTab === 'usage'">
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
            flat
            :data="inflightRows"
            :loading="inflightLoading"
            :columns="inflightColumns"
            :show-account-billing="false"
            :show-upstream-endpoint="false"
            @requestIdClick="handleRequestIdClick"
          />
        </InflightUsagePanel>
        <UsageTable
          :data="usageLogs"
          :loading="showTableLoading"
          :columns="visibleColumns"
          :server-side-sort="true"
          :show-account-billing="false"
          :show-upstream-endpoint="false"
          default-sort-key="created_at"
          default-sort-order="desc"
          @requestIdClick="handleRequestIdClick"
          @sort="handleSort"
          @ipGeoBatchFailed="handleIpGeoBatchFailed"
        />

        <Pagination
          class="signal-pagination"
          v-if="pagination.total > 0"
          :page="pagination.page"
          :total="pagination.total"
          :page-size="pagination.page_size"
          @update:page="handlePageChange"
          @update:pageSize="handlePageSizeChange"
        />
      </template>

      <UserErrorRequestsTable
        v-else-if="activeTab === 'errors' && errorViewEnabled"
        :rows="errorRows"
        :total="errorTotal"
        :loading="errorLoading"
        :page="errorPage"
        :page-size="errorPageSize"
        :visible-column-keys="errVisibleColumnKeys"
        @sort="onErrorSort"
        @update:page="onErrorPage"
        @update:pageSize="onErrorPageSize"
        @ipGeoBatchFailed="handleIpGeoBatchFailed"
      />

      <UCard
        v-else-if="activeTab === 'ranking' && usageRankingEnabled && rankingMounted"
        class="shadow-xs dark:shadow-none"
        :ui="{ body: 'p-0' }"
        data-testid="user-usage-ranking-card"
      >
        <UserTokenRanking
          ref="rankingRef"
          :masked="true"
          :start-date="startDate"
          :end-date="endDate"
          :filters="rankingFilters"
          :model="filters.model || undefined"
          :fetch-fn="fetchUserUsageRanking"
        />
      </UCard>
    </div>
  </AppLayout>

</template>

<script setup lang="ts">
import '@/styles/console-workspace.css'
import { computed, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { DropdownMenuItem } from '@nuxt/ui'
import { getActivePinia } from 'pinia'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import { useTeamsStore } from '@/stores/teams'
import { keysAPI, usageAPI, userGroupsAPI } from '@/api'
import { teamsAPI } from '@/api/teams'
import AppLayout from '@/components/layout/AppLayout.vue'
import Pagination from '@/components/common/Pagination.vue'
import Select, { type SelectOption } from '@/components/common/Select.vue'
import DateRangePicker from '@/components/common/DateRangePicker.vue'
import UsageStatsCards from '@/components/admin/usage/UsageStatsCards.vue'
import UsageTable from '@/components/admin/usage/UsageTable.vue'
import InflightUsagePanel from '@/components/admin/usage/InflightUsagePanel.vue'
import ModelDistributionChart from '@/components/charts/ModelDistributionChart.vue'
import GroupDistributionChart from '@/components/charts/GroupDistributionChart.vue'
import EndpointDistributionChart from '@/components/charts/EndpointDistributionChart.vue'
import TokenUsageTrend from '@/components/charts/TokenUsageTrend.vue'
import UserErrorRequestsTable from '@/components/user/UserErrorRequestsTable.vue'
import UserTokenRanking from '@/components/admin/usage/UserTokenRanking.vue'
import type { UserBreakdownParams } from '@/api/admin/dashboard'
import UserPageHeader from '@/components/user/UserPageHeader.vue'
import { getPersistedPageSize } from '@/composables/usePersistedPageSize'
import { useDelayedLoading } from '@/composables/useDelayedLoading'
import {
  getViewCache,
  getViewCacheGeneration,
  isViewCacheGenerationCurrent,
  setViewCache,
} from '@/utils/viewCache'
import { formatReasoningEffort } from '@/utils/format'
import { collectUsageForExport, isUsageExportRateLimited, UsageExportChangedError } from '@/utils/usageExport'
import { isUsageStatsBusyError, usageStatsBusyRetryDelayMs } from '@/utils/usageStatsBusy'
import { getBillingModeLabel, getDisplayBillingMode as resolveDisplayBillingMode } from '@/utils/billingMode'
import { resolveUsageRequestType, requestTypeToLegacyStream } from '@/utils/usageRequestType'
import type {
  ApiKey,
  EndpointStat,
  Group,
  GroupStat,
  ModelStat,
  TrendDataPoint,
  UsageLog,
  UsageQueryParams,
  UsageStatsResponse,
  UserErrorRequest,
} from '@/types'
import type { Column } from '@/components/common/types'
import type { TeamAPIKey } from '@/types/teams'
import { COMMON_ERROR_STATUS_CODES, formatErrorStatusLabel } from '@/utils/errorBadges'

const { t } = useI18n()
const appStore = useAppStore()
let authStore: ReturnType<typeof useAuthStore> | null = null
try {
  authStore = useAuthStore()
} catch {
  authStore = null
}
const teamsStore = getActivePinia() ? useTeamsStore() : null
const teamsEnabled = computed(() => appStore.cachedPublicSettings?.teams_enabled !== false)
const selectedTeamId = ref<number | null>(null)
const teamScopeOptions = computed<SelectOption[]>(() => [
  { value: null, label: t('teams.adapters.scopePersonal'), icon: 'i-lucide-user' },
  ...(teamsStore?.myTeams ?? []).map((team) => ({
    value: team.id,
    label: t('teams.adapters.scopeTeamOption', { name: team.name }),
    icon: 'i-lucide-users-round',
    iconClass: 'text-primary',
  })),
])
const chartAnimationDuration = 0

type DistributionMetric = 'tokens' | 'actual_cost'
type EndpointSource = 'inbound' | 'upstream' | 'path'

const usageStats = ref<UsageStatsResponse | null>(null)
const usageLogs = ref<UsageLog[]>([])
const trendData = ref<TrendDataPoint[]>([])
const requestedModelStats = ref<ModelStat[]>([])
const groupStats = ref<GroupStat[]>([])
const inboundEndpointStats = ref<EndpointStat[]>([])
const upstreamEndpointStats = ref<EndpointStat[]>([])
const endpointPathStats = ref<EndpointStat[]>([])

const loading = ref(false)
const chartsLoading = ref(false)
const modelStatsLoading = ref(false)
const statsLoading = ref(false)
const endpointStatsLoading = ref(false)
const exporting = ref(false)
const exportWaiting = ref(false)
let exportController: AbortController | undefined
const errorRows = ref<UserErrorRequest[]>([])
const errorLoading = ref(false)
const errorPage = ref(1)
const errorPageSize = ref(20)
const errorSortBy = ref('created_at')
const errorSortOrder = ref<'asc' | 'desc'>('desc')
const errorTotal = ref(0)
const errorFilter = ref<{ model: string | null; category: string; api_key_id: number | null; status_code: number | null; request_id: string }>({
  model: '',
  category: '',
  api_key_id: null,
  status_code: null,
  request_id: '',
})

const errorKeyOptions = computed<SelectOption[]>(() => [
  { value: null, label: t('usage.errors.allKeys') },
  ...apiKeys.value.map((k) => ({ value: k.id, label: k.name })),
])

// 模型候选取自当前已加载错误中出现过的模型；creatable 允许输入任意片段做后端模糊。
const errorModelOptions = computed<SelectOption[]>(() => {
  const seen = new Set<string>()
  const opts: SelectOption[] = []
  for (const r of errorRows.value) {
    if (r.model && !seen.has(r.model)) {
      seen.add(r.model)
      opts.push({ value: r.model, label: r.model })
    }
  }
  return opts
})

const errorCategoryIcons: Record<string, { icon: string; iconClass?: string }> = {
  auth: { icon: 'i-lucide-lock' },
  rate_limit: { icon: 'i-lucide-gauge', iconClass: 'text-amber-500' },
  quota: { icon: 'i-lucide-wallet' },
  invalid_request: { icon: 'i-lucide-file-warning' },
  model_not_found: { icon: 'i-lucide-search-x' },
  service_unavailable: { icon: 'i-lucide-server-off', iconClass: 'text-amber-500' },
  upstream: { icon: 'i-lucide-cloud-off' },
  internal: { icon: 'i-lucide-bug', iconClass: 'text-error' },
  cyber: { icon: 'i-lucide-shield-ban', iconClass: 'text-error' },
}
const errorCategoryCodes = ['auth', 'rate_limit', 'quota', 'invalid_request', 'model_not_found', 'service_unavailable', 'upstream', 'internal', 'cyber']

const errorCategoryOptions = computed<SelectOption[]>(() => [
  { value: '', label: t('usage.errors.allCategories'), icon: 'i-lucide-layers' },
  ...errorCategoryCodes.map((c) => ({ value: c, label: t('usage.errors.categories.' + c), ...errorCategoryIcons[c] })),
])

// 状态码候选用固定常用列表(与管理端 UsageFilters 共用常量),不受当前页数据限制:
// 后端 status_code 过滤对全量生效,若只列当前页出现过的码,用户就选不到仅在后续页的码。
const errorStatusOptions = computed<SelectOption[]>(() => [
  { value: null, label: t('usage.errors.allStatuses') },
  ...COMMON_ERROR_STATUS_CODES.map((c) => ({ value: c, label: formatErrorStatusLabel(c, t) })),
])

const applyErrorFilters = () => {
  errorPage.value = 1
  void loadErrors()
}

let abortController: AbortController | null = null
let chartReqSeq = 0
let summaryReqSeq = 0
let statsReqSeq = 0
let modelStatsReqSeq = 0

// 统计繁忙：后端并发闸把某个聚合挡在了库外（429 USAGE_STATS_BUSY，带 Retry-After）。这不是故障：
// 保留屏幕上已有的数据（不清图表、不弹错误），显示一条不打断的提示，按 Retry-After 自动重试一次，
// 重试仍繁忙就只改提示、不再重试（别循环打一个已经饱和的库）。
type BusyLoader = 'logs' | 'summary' | 'endpoints' | 'models' | 'charts'
const statsBusyNotice = ref<'' | 'retrying' | 'failed'>('')
const busyRetries = new Map<BusyLoader, () => Promise<void>>() // 等着自动重试的加载，同一个加载只排一次
const busyRetried = new Set<BusyLoader>() // 正在跑的那一次自动重试：再繁忙就不再重试
let busyRetryTimer: ReturnType<typeof setTimeout> | undefined

const clearStatsBusy = () => {
  if (busyRetryTimer !== undefined) clearTimeout(busyRetryTimer)
  busyRetryTimer = undefined
  busyRetries.clear()
  busyRetried.clear()
  statsBusyNotice.value = ''
}

const runBusyRetries = async () => {
  busyRetryTimer = undefined
  const queued = [...busyRetries]
  busyRetries.clear()
  queued.forEach(([key]) => busyRetried.add(key))
  await Promise.allSettled(queued.map(([, reload]) => reload()))
  busyRetried.clear()
  if (statsBusyNotice.value === 'retrying') statsBusyNotice.value = ''
}

// 返回 true 表示这个错误是「统计繁忙」：调用方保留已有数据、不报错，其余交给这里排重试。
const deferWhenStatsBusy = (error: unknown, loader: BusyLoader, reload: () => Promise<void>): boolean => {
  if (!isUsageStatsBusyError(error)) return false
  if (busyRetried.has(loader)) {
    statsBusyNotice.value = 'failed'
    return true
  }
  statsBusyNotice.value = 'retrying'
  busyRetries.set(loader, reload)
  if (busyRetryTimer === undefined) {
    busyRetryTimer = setTimeout(() => void runBusyRetries(), usageStatsBusyRetryDelayMs(error))
  }
  return true
}

const formatLocalDate = (date: Date): string =>
  `${date.getFullYear()}-${String(date.getMonth() + 1).padStart(2, '0')}-${String(date.getDate()).padStart(2, '0')}`

const getLast24HoursRangeDates = () => {
  const end = new Date()
  const start = new Date(end.getTime() - 24 * 60 * 60 * 1000)
  return { start: formatLocalDate(start), end: formatLocalDate(end) }
}

const getGranularityForRange = (start: string, end: string): 'day' | 'hour' => {
  const startTime = new Date(`${start}T00:00:00`).getTime()
  const endTime = new Date(`${end}T00:00:00`).getTime()
  return Math.ceil((endTime - startTime) / (1000 * 60 * 60 * 24)) <= 1 ? 'hour' : 'day'
}

const defaultRange = getLast24HoursRangeDates()
const startDate = ref(defaultRange.start)
const endDate = ref(defaultRange.end)
const granularity = ref<'day' | 'hour'>(getGranularityForRange(startDate.value, endDate.value))
const dateRangeRef = ref<InstanceType<typeof DateRangePicker> | null>(null)

const USAGE_SUMMARY_CACHE_KEY = 'user:usage:summary'
const USAGE_LOGS_CACHE_KEY = 'user:usage:logs'
const USAGE_MODELS_CACHE_KEY = 'user:usage:models'
const USAGE_CHARTS_CACHE_KEY = 'user:usage:charts'
const USAGE_ENDPOINTS_CACHE_KEY = 'user:usage:endpoints'
const GROUPS_AVAILABLE_CACHE_KEY = 'user:groups:available'

interface CachedUsageSummary { start_date: string; end_date: string; stats: UsageStatsResponse }
interface CachedUsageLogs { start_date: string; end_date: string; page_size: number; items: UsageLog[]; total: number }
interface CachedUsageModels { start_date: string; end_date: string; models: ModelStat[] }
interface CachedUsageCharts { start_date: string; end_date: string; granularity: string; trend: TrendDataPoint[]; groups: GroupStat[] }
interface CachedUsageEndpoints { start_date: string; end_date: string; endpoints: EndpointStat[] }

const persistedPageSize = getPersistedPageSize()
const cachedSummary = getViewCache<CachedUsageSummary>(USAGE_SUMMARY_CACHE_KEY)
const cachedLogs = getViewCache<CachedUsageLogs>(USAGE_LOGS_CACHE_KEY)
const cachedModels = getViewCache<CachedUsageModels>(USAGE_MODELS_CACHE_KEY)
const cachedCharts = getViewCache<CachedUsageCharts>(USAGE_CHARTS_CACHE_KEY)
const cachedEndpoints = getViewCache<CachedUsageEndpoints>(USAGE_ENDPOINTS_CACHE_KEY)
const cachedGroups = getViewCache<Group[]>(GROUPS_AVAILABLE_CACHE_KEY)

const summaryMatched = cachedSummary && cachedSummary.start_date === startDate.value && cachedSummary.end_date === endDate.value
const logsMatched = cachedLogs && cachedLogs.start_date === startDate.value && cachedLogs.end_date === endDate.value && cachedLogs.page_size === persistedPageSize
const modelsMatched = cachedModels && cachedModels.start_date === startDate.value && cachedModels.end_date === endDate.value
const chartsMatched = cachedCharts && cachedCharts.start_date === startDate.value && cachedCharts.end_date === endDate.value && cachedCharts.granularity === granularity.value
const endpointsMatched = cachedEndpoints && cachedEndpoints.start_date === startDate.value && cachedEndpoints.end_date === endDate.value

if (summaryMatched) usageStats.value = cachedSummary.stats
if (logsMatched) usageLogs.value = cachedLogs.items
if (modelsMatched) requestedModelStats.value = cachedModels.models
if (chartsMatched) {
  trendData.value = cachedCharts.trend
  groupStats.value = cachedCharts.groups
}
if (endpointsMatched) inboundEndpointStats.value = cachedEndpoints.endpoints

const hasLoadedLogsOnce = ref(Boolean(logsMatched))
const hasLoadedModelsOnce = ref(Boolean(modelsMatched))
const hasLoadedChartsOnce = ref(Boolean(chartsMatched))
const hasLoadedEndpointsOnce = ref(Boolean(endpointsMatched))

const showTableLoading = useDelayedLoading(loading, {
  delayMs: 180,
  hasData: () => hasLoadedLogsOnce.value,
})
const showStatsLoading = useDelayedLoading(statsLoading, {
  delayMs: 180,
  hasData: () => usageStats.value !== null,
})
const showModelStatsLoading = useDelayedLoading(modelStatsLoading, {
  delayMs: 180,
  hasData: () => hasLoadedModelsOnce.value,
})
const showChartsLoading = useDelayedLoading(chartsLoading, {
  delayMs: 180,
  hasData: () => hasLoadedChartsOnce.value,
})
const showEndpointStatsLoading = useDelayedLoading(endpointStatsLoading, {
  delayMs: 180,
  hasData: () => hasLoadedEndpointsOnce.value,
})

const modelDistributionMetric = ref<DistributionMetric>('tokens')
const groupDistributionMetric = ref<DistributionMetric>('tokens')
const endpointDistributionMetric = ref<DistributionMetric>('tokens')
const endpointDistributionSource = ref<EndpointSource>('inbound')
const activeTab = ref<'usage' | 'errors' | 'ranking'>('usage')
const errorViewEnabled = computed(() => appStore.cachedPublicSettings?.allow_user_view_error_requests ?? false)
const usageRankingEnabled = computed(() => {
  if (!appStore.isSubsite && authStore?.isSubsiteUser) {
    return authStore.user?.tenant_profile?.usage_user_ranking_enabled === true
  }
  if (typeof appStore.effectiveUsageUserRankingEnabled === 'boolean') {
    return appStore.effectiveUsageUserRankingEnabled
  }
  return appStore.cachedPublicSettings?.usage_user_ranking_enabled ?? false
})
watch(usageRankingEnabled, (enabled) => {
  if (!enabled && activeTab.value === 'ranking') {
    activeTab.value = 'usage'
  }
})
const rankingMounted = ref(false)
const rankingRef = ref<InstanceType<typeof UserTokenRanking> | null>(null)

const filters = ref<UsageQueryParams>({
  start_date: startDate.value,
  end_date: endDate.value,
  request_type: undefined,
  native_compaction_v2: null,
  billing_type: null,
  billing_mode: null,
})

const pagination = reactive({
  page: 1,
  page_size: persistedPageSize,
  total: logsMatched ? cachedLogs.total : 0,
})
const sortState = reactive({
  sort_by: 'created_at',
  sort_order: 'desc' as 'asc' | 'desc',
})

const granularityOptions = computed<SelectOption[]>(() => [
  { value: 'day', label: t('admin.dashboard.day'), icon: 'i-lucide-calendar-days' },
  { value: 'hour', label: t('admin.dashboard.hour'), icon: 'i-lucide-clock' },
])
const requestTypeOptions = computed<SelectOption[]>(() => [
  { value: null, label: t('admin.usage.allTypes'), icon: 'i-lucide-layers' },
  { value: 'ws_v2', label: t('usage.ws'), icon: 'i-lucide-cable' },
  { value: 'live', label: t('usage.live'), icon: 'i-lucide-radio' },
  { value: 'stream', label: t('usage.stream'), icon: 'i-lucide-waves' },
  { value: 'sync', label: t('usage.sync'), icon: 'i-lucide-arrow-left-right' },
  { value: 'cyber', label: t('usage.cyber'), icon: 'i-lucide-shield-ban', iconClass: 'text-error' },
  { value: 'claude_refusal', label: t('usage.claudeRefusal'), icon: 'i-lucide-shield-alert', iconClass: 'text-amber-500' },
  { value: 'upstream_zero_output', label: t('usage.upstreamZeroOutput'), icon: 'i-lucide-alert-triangle', iconClass: 'text-orange-500' },
])
const compactionOptions = computed<SelectOption[]>(() => [
  { value: null, label: t('usage.allCompactionTypes'), icon: 'i-lucide-layers' },
  { value: true, label: t('usage.compactionOnly'), icon: 'i-lucide-minimize-2' },
])
const billingTypeOptions = computed<SelectOption[]>(() => [
  { value: null, label: t('admin.usage.allBillingTypes'), icon: 'i-lucide-layers' },
  { value: 0, label: t('admin.usage.billingTypeBalance'), icon: 'i-lucide-wallet' },
  { value: 1, label: t('admin.usage.billingTypeSubscription'), icon: 'i-lucide-credit-card' },
])
const billingModeOptions = computed<SelectOption[]>(() => [
  { value: null, label: t('admin.usage.allBillingModes'), icon: 'i-lucide-layers' },
  { value: 'token', label: t('admin.usage.billingModeToken'), icon: 'i-lucide-coins' },
  { value: 'per_request', label: t('admin.usage.billingModePerRequest'), icon: 'i-lucide-hash' },
  { value: 'image', label: t('admin.usage.billingModeImage'), icon: 'i-lucide-image' },
  { value: 'video', label: t('admin.usage.billingModeVideo'), icon: 'i-lucide-video' },
])

const apiKeys = ref<ApiKey[]>([])
const teamApiKeys = ref<TeamAPIKey[]>([])
let teamKeysReqSeq = 0
const groups = ref<Group[]>(cachedGroups ?? [])
const modelOptionValues = ref<string[]>(
  modelsMatched
    ? Array.from(new Set(cachedModels.models.map((m) => m.model).filter(Boolean))).sort()
    : [],
)

const isDefaultUsageQuery = () =>
  selectedTeamId.value === null &&
  !filters.value.api_key_id &&
  !filters.value.model &&
  !filters.value.group_id &&
  !filters.value.request_type &&
  filters.value.native_compaction_v2 == null &&
  filters.value.billing_type == null &&
  filters.value.billing_mode == null &&
  !filters.value.request_id?.trim()

const scopedApiKeys = computed<ApiKey[]>(() =>
  selectedTeamId.value !== null ? teamApiKeys.value : apiKeys.value,
)

const apiKeyOptions = computed<SelectOption[]>(() => [
  { value: null, label: t('usage.allApiKeys') },
  ...scopedApiKeys.value.map((key) => ({ value: key.id, label: key.name })),
])
const groupOptions = computed<SelectOption[]>(() => [
  { value: null, label: t('admin.usage.allGroups'), icon: 'i-lucide-layers' },
  ...groups.value.map((group) => ({ value: group.id, label: group.name, platformIcon: group.platform })),
])
const modelOptions = computed<SelectOption[]>(() => [
  { value: null, label: t('admin.usage.allModels') },
  ...modelOptionValues.value.map((model) => ({ value: model, label: model })),
])

const normalizedFilters = computed<UsageQueryParams>(() => {
  const requestType = filters.value.request_type || undefined
  const legacyStream = requestType ? requestTypeToLegacyStream(requestType) : filters.value.stream
  const { request_id: _ignoredRequestId, ...rest } = filters.value
  return {
    ...rest,
    request_type: requestType,
    ...(selectedTeamId.value ? { team_id: selectedTeamId.value } : {}),
    start_date: startDate.value,
    end_date: endDate.value,
    stream: legacyStream === null ? undefined : legacyStream,
  }
})

const buildUsageListParams = (page: number, pageSize: number): UsageQueryParams => ({
  page,
  page_size: pageSize,
  ...normalizedFilters.value,
  request_id: filters.value.request_id?.trim() || undefined,
  include_inflight: false,
  sort_by: sortState.sort_by,
  sort_order: sortState.sort_order,
})

let logsGeneration = 0
let silentLogsAbortController: AbortController | null = null
const inflightOpen = ref(false)
const inflightRows = ref<UsageLog[]>([])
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
    const res = await usageAPI.query({
      ...buildUsageListParams(page, 10),
      page,
      page_size: 10,
      include_inflight: true,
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
    console.error('[UsageView] loadInflight failed:', error)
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
const loadLogs = async (silent = false) => {
  if (silent && loading.value) return
  const generation = silent ? logsGeneration : ++logsGeneration
  const cacheGen = getViewCacheGeneration()
  if (!silent) {
    abortController?.abort()
    abortController = new AbortController()
    loading.value = true
  } else {
    silentLogsAbortController?.abort()
    silentLogsAbortController = new AbortController()
  }
  const controller = silent ? silentLogsAbortController! : abortController!
  try {
    const res = await usageAPI.query(buildUsageListParams(pagination.page, pagination.page_size), {
      signal: controller.signal,
    })
    if (generation !== logsGeneration || !isViewCacheGenerationCurrent(cacheGen)) return
    if (!controller.signal.aborted) {
      usageLogs.value = res.items
      pagination.total = res.total
      hasLoadedLogsOnce.value = true
      if (pagination.page === 1 && isDefaultUsageQuery() && sortState.sort_by === 'created_at' && sortState.sort_order === 'desc') {
        setViewCache(
          USAGE_LOGS_CACHE_KEY,
          {
            start_date: startDate.value,
            end_date: endDate.value,
            page_size: pagination.page_size,
            items: res.items,
            total: res.total,
          },
          { generation: cacheGen },
        )
      }
      if (inflightOpen.value) void loadInflight(false)
    }
  } catch (error: any) {
    if (!isViewCacheGenerationCurrent(cacheGen)) return
    // 列表总数（COUNT）也走后端并发闸：繁忙时保留当前这页、不弹错误，稍后自动重试一次。
    if (generation === logsGeneration && deferWhenStatsBusy(error, 'logs', () => loadLogs(silent))) return
    if (!silent && error?.name !== 'AbortError' && error?.code !== 'ERR_CANCELED') {
      appStore.showError(error?.response?.data?.message || error?.message || t('usage.failedToLoad'))
    }
  } finally {
    if (!silent && abortController === controller) loading.value = false
    if (silent && silentLogsAbortController === controller) silentLogsAbortController = null
  }
}
// The cards only need the totals, the endpoint chart needs the endpoint text of every row. Asking for them
// separately lets the cards show up without waiting for the slow half.
const loadSummary = async (silent = false) => {
  const isSilent = silent === true
  const seq = ++summaryReqSeq
  const cacheGen = getViewCacheGeneration()
  const requestedStart = startDate.value
  const requestedEnd = endDate.value
  const cacheable = isDefaultUsageQuery()
  if (!isSilent) statsLoading.value = true
  try {
    const stats = await usageAPI.getStats({ ...normalizedFilters.value, scope: 'summary' })
    if (seq !== summaryReqSeq || !isViewCacheGenerationCurrent(cacheGen)) return
    usageStats.value = stats
    if (cacheable) {
      setViewCache(
        USAGE_SUMMARY_CACHE_KEY,
        { start_date: requestedStart, end_date: requestedEnd, stats },
        { generation: cacheGen },
      )
    }
  } catch (error) {
    if (seq !== summaryReqSeq || !isViewCacheGenerationCurrent(cacheGen)) return
    if (deferWhenStatsBusy(error, 'summary', () => loadSummary(isSilent))) return
    console.error('Failed to load usage summary:', error)
  } finally {
    if (seq === summaryReqSeq) statsLoading.value = false
  }
}

const loadEndpointStats = async (silent = false) => {
  const isSilent = silent === true
  const seq = ++statsReqSeq
  const cacheGen = getViewCacheGeneration()
  const requestedStart = startDate.value
  const requestedEnd = endDate.value
  const cacheable = isDefaultUsageQuery()
  if (!isSilent) endpointStatsLoading.value = true
  try {
    const stats = await usageAPI.getStats({ ...normalizedFilters.value, scope: 'endpoints' })
    if (seq !== statsReqSeq || !isViewCacheGenerationCurrent(cacheGen)) return
    const nextEndpoints = stats.endpoints || []
    inboundEndpointStats.value = nextEndpoints
    upstreamEndpointStats.value = []
    endpointPathStats.value = []
    hasLoadedEndpointsOnce.value = true
    if (cacheable) {
      setViewCache(
        USAGE_ENDPOINTS_CACHE_KEY,
        { start_date: requestedStart, end_date: requestedEnd, endpoints: nextEndpoints },
        { generation: cacheGen },
      )
    }
  } catch (error) {
    if (seq !== statsReqSeq || !isViewCacheGenerationCurrent(cacheGen)) return
    if (deferWhenStatsBusy(error, 'endpoints', () => loadEndpointStats(isSilent))) return
    console.error('Failed to load endpoint stats:', error)
    if (!isSilent || !hasLoadedEndpointsOnce.value) {
      inboundEndpointStats.value = []
      upstreamEndpointStats.value = []
      endpointPathStats.value = []
    }
  } finally {
    if (seq === statsReqSeq) endpointStatsLoading.value = false
  }
}

const loadStats = (silentSummary = false, silentEndpoints = false) => {
  void loadSummary(silentSummary)
  void loadEndpointStats(silentEndpoints)
}

const loadModelStats = async (silent = false) => {
  const isSilent = silent === true
  const seq = ++modelStatsReqSeq
  const cacheGen = getViewCacheGeneration()
  const requestedStart = startDate.value
  const requestedEnd = endDate.value
  const cacheable = isDefaultUsageQuery()
  if (!isSilent) modelStatsLoading.value = true
  try {
    const response = await usageAPI.getDashboardModels({
      ...normalizedFilters.value,
      model_source: 'requested',
    })
    if (seq !== modelStatsReqSeq || !isViewCacheGenerationCurrent(cacheGen)) return
    const nextModels = response.models || []
    requestedModelStats.value = nextModels
    hasLoadedModelsOnce.value = true
    refreshModelOptions(nextModels)
    if (cacheable) {
      setViewCache(
        USAGE_MODELS_CACHE_KEY,
        { start_date: requestedStart, end_date: requestedEnd, models: nextModels },
        { generation: cacheGen },
      )
    }
  } catch (error) {
    if (seq !== modelStatsReqSeq || !isViewCacheGenerationCurrent(cacheGen)) return
    if (deferWhenStatsBusy(error, 'models', () => loadModelStats(isSilent))) return
    console.error('Failed to load model stats:', error)
    if (!isSilent || !hasLoadedModelsOnce.value) {
      requestedModelStats.value = []
    }
  } finally {
    if (seq === modelStatsReqSeq) modelStatsLoading.value = false
  }
}

const loadChartData = async (silent = false) => {
  const isSilent = silent === true
  const seq = ++chartReqSeq
  const cacheGen = getViewCacheGeneration()
  const requestedStart = startDate.value
  const requestedEnd = endDate.value
  const requestedGranularity = granularity.value
  const cacheable = isDefaultUsageQuery()
  if (!isSilent) chartsLoading.value = true
  try {
    const snapshot = await usageAPI.getDashboardSnapshotV2({
      ...normalizedFilters.value,
      granularity: requestedGranularity,
      include_trend: true,
      include_model_stats: false,
      include_group_stats: true,
    })
    if (seq !== chartReqSeq || !isViewCacheGenerationCurrent(cacheGen)) return
    const nextTrend = snapshot.trend || []
    const nextGroups = snapshot.groups || []
    trendData.value = nextTrend
    groupStats.value = nextGroups
    hasLoadedChartsOnce.value = true
    if (cacheable) {
      setViewCache(
        USAGE_CHARTS_CACHE_KEY,
        {
          start_date: requestedStart,
          end_date: requestedEnd,
          granularity: requestedGranularity,
          trend: nextTrend,
          groups: nextGroups,
        },
        { generation: cacheGen },
      )
    }
  } catch (error) {
    if (seq !== chartReqSeq || !isViewCacheGenerationCurrent(cacheGen)) return
    if (deferWhenStatsBusy(error, 'charts', () => loadChartData(isSilent))) return
    console.error('Failed to load chart data:', error)
    if (!isSilent || !hasLoadedChartsOnce.value) {
      trendData.value = []
      groupStats.value = []
    }
  } finally {
    if (seq === chartReqSeq) chartsLoading.value = false
  }
}

const refreshModelOptions = (models: ModelStat[]) => {
  const current = filters.value.model
  const set = new Set(modelOptionValues.value)
  models.forEach((item) => {
    if (item.model) set.add(item.model)
  })
  if (current) set.add(current)
  modelOptionValues.value = Array.from(set).sort()
}

const applyFilters = () => {
  clearStatsBusy()
  pagination.page = 1
  void loadLogs()
  loadStats()
  void loadModelStats()
  void loadChartData()
  resetErrorRows()
}

const refreshData = () => {
  clearStatsBusy()
  // 刷新时先把还在使用中的快捷时间窗（近24小时等）滑到当前时刻，
  // 不然加载时算出来的窗口把刷新后产生的记录挡在外面，看起来像没刷新。
  const presetRange = dateRangeRef.value?.refreshActivePreset?.() ?? null
  if (presetRange) {
    startDate.value = presetRange.startDate
    endDate.value = presetRange.endDate
    filters.value = { ...filters.value, start_date: presetRange.startDate, end_date: presetRange.endDate }
    pagination.page = 1
  }
  void loadLogs()
  if (inflightOpen.value) void loadInflight(false)
  loadStats()
  void loadModelStats()
  void loadChartData()
  if (activeTab.value === 'errors') void loadErrors()
  if (activeTab.value === 'ranking' && rankingMounted.value) void rankingRef.value?.reload?.()
}

const loadScopedTeamKeys = async (teamId: number) => {
  const seq = ++teamKeysReqSeq
  try {
    const firstPage = await teamsAPI.listTeamAPIKeys(teamId, { page: 1, page_size: 100 })
    if (seq !== teamKeysReqSeq || selectedTeamId.value !== teamId) return
    const keys = [...(firstPage?.items ?? [])]
    const totalPages = firstPage?.pages ?? 1
    for (let page = 2; page <= totalPages && keys.length > 0; page++) {
      const response = await teamsAPI.listTeamAPIKeys(teamId, { page, page_size: 100 })
      if (seq !== teamKeysReqSeq || selectedTeamId.value !== teamId) return
      if (!response?.items?.length) break
      keys.push(...response.items)
    }
    teamApiKeys.value = keys
  } catch (error) {
    if (seq !== teamKeysReqSeq || selectedTeamId.value !== teamId) return
    console.error('Failed to load team API keys:', error)
    teamApiKeys.value = []
  }
}

const clearUsageStateForScopeSwitch = () => {
  abortController?.abort()
  logsGeneration += 1
  summaryReqSeq += 1
  statsReqSeq += 1
  modelStatsReqSeq += 1
  chartReqSeq += 1
  inflightGeneration += 1
  teamKeysReqSeq += 1

  filters.value.api_key_id = undefined
  filters.value.model = undefined
  modelOptionValues.value = []
  teamApiKeys.value = []

  usageStats.value = null
  usageLogs.value = []
  pagination.total = 0
  trendData.value = []
  requestedModelStats.value = []
  groupStats.value = []
  inboundEndpointStats.value = []
  upstreamEndpointStats.value = []
  endpointPathStats.value = []
  hasLoadedLogsOnce.value = false
  hasLoadedModelsOnce.value = false
  hasLoadedChartsOnce.value = false
  hasLoadedEndpointsOnce.value = false

  inflightLoading.value = false
  inflightLoaded.value = false
  inflightError.value = ''
  inflightRows.value = []
  inflightTotal.value = 0
  inflightPage.value = 1
}

const onTeamScopeChange = () => {
  clearUsageStateForScopeSwitch()
  if (selectedTeamId.value !== null) {
    void loadScopedTeamKeys(selectedTeamId.value)
  }
  applyFilters()
  if (inflightOpen.value) {
    void loadInflight(false)
  }
}

const resetFilters = () => {
  const wasTeamScoped = selectedTeamId.value !== null
  const range = getLast24HoursRangeDates()
  startDate.value = range.start
  endDate.value = range.end
  selectedTeamId.value = null
  if (wasTeamScoped) {
    clearUsageStateForScopeSwitch()
  }
  filters.value = {
    start_date: range.start,
    end_date: range.end,
    request_type: undefined,
    native_compaction_v2: null,
    billing_type: null,
    billing_mode: null,
  }
  granularity.value = getGranularityForRange(range.start, range.end)
  applyFilters()
  if (wasTeamScoped && inflightOpen.value) {
    void loadInflight(false)
  }
  if (activeTab.value === 'errors') {
    errorFilter.value = { model: '', category: '', api_key_id: null, status_code: null, request_id: '' }
    applyErrorFilters()
  }
}

const onDateRangeChange = (range: { startDate: string; endDate: string; preset: string | null }) => {
  startDate.value = range.startDate
  endDate.value = range.endDate
  filters.value.start_date = range.startDate
  filters.value.end_date = range.endDate
  granularity.value = getGranularityForRange(range.startDate, range.endDate)
  applyFilters()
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

const applyRequestIdFilter = () => {
  pagination.page = 1
  void loadLogs()
}

const handleRequestIdClick = (requestId: string) => {
  const trimmed = requestId.trim()
  if (!trimmed) return
  filters.value.request_id = `=${trimmed}`
  applyRequestIdFilter()
}

const handleIpGeoBatchFailed = () => {
  appStore.showError(t('usage.ipGeo.batchFailed'))
}

const getRequestTypeExportText = (log: UsageLog): string => {
  const requestType = resolveUsageRequestType(log)
  if (requestType === 'cyber') return 'Cyber'
  if (requestType === 'claude_refusal') return 'Claude policy refusal'
  if (requestType === 'upstream_zero_output') return 'Upstream zero output'
  if (requestType === 'live') return 'Live'
  if (requestType === 'ws_v2') return 'WS'
  if (requestType === 'stream') return 'Stream'
  if (requestType === 'sync') return 'Sync'
  return 'Unknown'
}

const getDisplayBillingMode = (
  row: Pick<UsageLog, 'billing_mode' | 'image_count'> | null | undefined
): string | null | undefined => resolveDisplayBillingMode(row)

const neutralizeSpreadsheetFormula = (value: unknown): string | number => {
  if (value == null) return ''
  if (typeof value === 'number') return value
  const str = String(value)
  return /^[=+\-@\t\r]/.test(str) ? `'${str}` : str
}

const escapeCSVValue = (value: unknown): string => {
  if (value == null) return ''
  const str = String(value)
  const escaped = str.replace(/"/g, '""')
  if (/^[=+\-@\t\r]/.test(str)) return `"\'${escaped}"`
  if (/[,"\n\r]/.test(str)) return `"${escaped}"`
  return str
}

const exportUsage = async (format: 'csv' | 'xlsx') => {
  if (exporting.value) return
  if (pagination.total === 0) {
    appStore.showWarning(t('usage.noDataToExport'))
    return
  }
  const controller = new AbortController()
  exportController = controller
  exporting.value = true
  appStore.showInfo(t('usage.preparingExport'))
  try {
    const { signal } = controller
    const exportParams = buildUsageListParams(1, 100)
    // Only request cursor_mode on page 1 (or when advancing an explicit cursor). If any node in a
    // mixed-version rollout answers without has_more, drop cursor_mode for subsequent offset pages
    // so new nodes never reject page>1 + cursor_mode=true with 400 Bad Request.
    let preferCursorMode = true
    const allLogs = await collectUsageForExport(
      async (page, pageSize, cursor) => {
        const useCursor = cursor !== undefined || (preferCursorMode && page === 1)
        const res = await usageAPI.query(
          cursor !== undefined
            ? { ...exportParams, page: undefined, page_size: pageSize, cursor_mode: true, cursor }
            : useCursor
              ? { ...exportParams, page, page_size: pageSize, cursor_mode: true }
              : { ...exportParams, page, page_size: pageSize },
          { signal },
        )
        if (useCursor && typeof res?.has_more !== 'boolean') {
          preferCursorMode = false
        }
        return res
      },
      signal,
      (waiting) => { exportWaiting.value = waiting },
    )
    signal.throwIfAborted()
    if (allLogs.length === 0) {
      appStore.showWarning(t('usage.noDataToExport'))
      return
    }
    const headers = [
      'Time',
      'API Key Name',
      'Model',
      'Reasoning Effort',
      'Inbound Endpoint',
      'IP Address',
      'Type',
      'Billing Mode',
      'Input Tokens',
      'Output Tokens',
      'Cache Read Tokens',
      'Cache Creation Tokens',
      'Rate Multiplier',
      'Billed Cost',
      'Original Cost',
      'First Token (ms)',
      'Duration (ms)',
      'X-Request-Id',
      'X-Client-Request-Id',
      'Message ID',
    ]
    const rawRows = allLogs.map((log) => [
      log.created_at,
      log.api_key?.name || '',
      log.model,
      formatReasoningEffort(log.reasoning_effort),
      log.inbound_endpoint || '',
      log.ip_address || '',
      getRequestTypeExportText(log),
      getBillingModeLabel(getDisplayBillingMode(log), t),
      log.input_tokens,
      log.output_tokens,
      log.cache_read_tokens,
      log.cache_creation_tokens,
      log.rate_multiplier,
      log.actual_cost.toFixed(8),
      log.total_cost.toFixed(8),
      log.first_token_ms ?? '',
      log.duration_ms ?? '',
      log.response_request_id || '',
      log.client_request_id || '',
      log.response_msg_id || '',
    ])
    const baseFilename = `usage_${exportParams.start_date}_to_${exportParams.end_date}`.replace(/:/g, '-')
    let blob: Blob
    let filename: string
    if (format === 'xlsx') {
      const XLSX = await import('xlsx')
      signal.throwIfAborted()
      const xlsxRows = allLogs.map((log, rowIdx) => {
        const safeRow: Array<string | number | { t: 'n'; v: number; z: string }> = rawRows[rowIdx].map(neutralizeSpreadsheetFormula)
        safeRow[13] = { t: 'n', v: log.actual_cost, z: '0.00000000' }
        safeRow[14] = { t: 'n', v: log.total_cost, z: '0.00000000' }
        return safeRow
      })
      const ws = XLSX.utils.aoa_to_sheet([headers, ...xlsxRows])
      const wb = XLSX.utils.book_new()
      XLSX.utils.book_append_sheet(wb, ws, 'Usage')
      blob = new Blob(
        [XLSX.write(wb, { bookType: 'xlsx', type: 'array' })],
        { type: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet' },
      )
      filename = `${baseFilename}.xlsx`
    } else {
      const csvRows = rawRows.map((row) => row.map(escapeCSVValue))
      const csvContent = [
        headers.map(escapeCSVValue).join(','),
        ...csvRows.map((row) => row.join(',')),
      ].join('\n')
      blob = new Blob(['\uFEFF' + csvContent], { type: 'text/csv;charset=utf-8;' })
      filename = `${baseFilename}.csv`
    }
    const url = window.URL.createObjectURL(blob)
    const link = document.createElement('a')
    link.href = url
    link.download = filename
    link.click()
    window.URL.revokeObjectURL(url)
    appStore.showSuccess(t('usage.exportSuccess'))
  } catch (error) {
    if (controller.signal.aborted) return
    if (isUsageExportRateLimited(error)) {
      appStore.showError(t('usage.exportRateLimited'))
    } else if (error instanceof UsageExportChangedError) {
      appStore.showError(t('usage.exportRecordsChanged'))
    } else {
      console.error(`${format.toUpperCase()} Export failed:`, error)
      appStore.showError(t('usage.exportFailed'))
    }
  } finally {
    exportController = undefined
    exportWaiting.value = false
    exporting.value = false
  }
}

const exportToCSV = () => exportUsage('csv')
const exportToExcel = () => exportUsage('xlsx')

const exportMenuItems = computed<DropdownMenuItem[][]>(() => [[
  {
    label: t('usage.exportCsv'),
    icon: 'i-lucide-file-down',
    disabled: exporting.value,
    onSelect: () => { void exportToCSV() },
  },
  {
    label: t('usage.exportExcel'),
    icon: 'i-lucide-file-spreadsheet',
    disabled: exporting.value,
    onSelect: () => { void exportToExcel() },
  },
]])

const ALWAYS_VISIBLE = ['created_at']
const DEFAULT_HIDDEN_COLUMNS = ['user_agent']
const HIDDEN_COLUMNS_KEY = 'user-usage-hidden-columns'

const allColumns = computed<Column[]>(() => [
  { key: 'api_key', label: t('usage.apiKeyFilter'), sortable: false },
  { key: 'model', label: t('usage.model'), sortable: true },
  { key: 'reasoning_effort', label: t('usage.reasoningEffort'), sortable: false },
  { key: 'endpoint', label: t('usage.endpoint'), sortable: false },
  { key: 'ip_address', label: 'IP', sortable: false },
  { key: 'group', label: t('admin.usage.group'), sortable: false },
  { key: 'stream', label: t('usage.type'), sortable: false },
  { key: 'billing_mode', label: t('admin.usage.billingMode'), sortable: false },
  { key: 'tokens', label: t('usage.tokens'), sortable: false },
  { key: 'cost', label: t('usage.cost'), sortable: false },
  { key: 'latency', label: t('usage.latency'), sortable: false },
  { key: 'created_at', label: t('usage.time'), sortable: true },
  { key: 'request_id', label: t('admin.usage.requestId'), sortable: false },
  { key: 'response_msg_id', label: t('admin.usage.responseMsgId'), sortable: false },
  { key: 'user_agent', label: t('usage.userAgent'), sortable: false },
])

const hiddenColumns = reactive<Set<string>>(new Set())
// 用户仅展示自己的分组与密钥名称，不增加上游账户信息。
const inflightColumnKeys = new Set(['api_key', 'model', 'group', 'stream', 'cost', 'latency', 'created_at', 'request_id'])
const inflightColumns = computed(() => allColumns.value
  .filter(column => inflightColumnKeys.has(column.key))
  .map(column => ({ ...column, sortable: false })))
const toggleableColumns = computed(() => allColumns.value.filter((col) => !ALWAYS_VISIBLE.includes(col.key)))
const visibleColumns = computed(() =>
  allColumns.value.filter((col) => ALWAYS_VISIBLE.includes(col.key) || !hiddenColumns.has(col.key))
)
const isColumnVisible = (key: string) => !hiddenColumns.has(key)
const toggleColumn = (key: string) => {
  if (hiddenColumns.has(key)) hiddenColumns.delete(key)
  else hiddenColumns.add(key)
  localStorage.setItem(HIDDEN_COLUMNS_KEY, JSON.stringify([...hiddenColumns]))
}
const loadSavedColumns = () => {
  try {
    const saved = localStorage.getItem(HIDDEN_COLUMNS_KEY)
    const values = saved ? JSON.parse(saved) as string[] : DEFAULT_HIDDEN_COLUMNS
    values.forEach((key) => hiddenColumns.add(key))
  } catch {
    DEFAULT_HIDDEN_COLUMNS.forEach((key) => hiddenColumns.add(key))
  }
}

// 错误请求 tab 独立列设置(机制同用量列设置,存储互不影响)
const ERR_ALWAYS_VISIBLE = ['status', 'created_at']
const ERR_DEFAULT_HIDDEN_COLUMNS = ['user_agent']
const ERR_HIDDEN_COLUMNS_KEY = 'user-usage-error-hidden-columns'

// key 须与 UserErrorRequestsTable 的 allColumns 一致
const errAllColumns = computed<Column[]>(() => [
  { key: 'key_name', label: t('usage.errors.keyName') },
  { key: 'model', label: t('usage.errors.model') },
  { key: 'endpoint', label: t('usage.errors.endpoint') },
  { key: 'client_ip', label: 'IP' },
  { key: 'group', label: t('admin.usage.group') },
  { key: 'type', label: t('usage.type') },
  { key: 'platform', label: t('usage.errors.platform') },
  { key: 'category', label: t('usage.errors.category') },
  { key: 'status', label: t('usage.errors.status') },
  { key: 'message', label: t('usage.errors.message') },
  { key: 'created_at', label: t('usage.errors.time') },
  { key: 'user_agent', label: t('usage.userAgent') },
])

const errHiddenColumns = reactive<Set<string>>(new Set())
const errToggleableColumns = computed(() =>
  errAllColumns.value.filter((col) => !ERR_ALWAYS_VISIBLE.includes(col.key))
)
const errVisibleColumnKeys = computed(() =>
  errAllColumns.value
    .filter((col) => ERR_ALWAYS_VISIBLE.includes(col.key) || !errHiddenColumns.has(col.key))
    .map((col) => col.key)
)
const isErrColumnVisible = (key: string) => !errHiddenColumns.has(key)
const toggleErrColumn = (key: string) => {
  if (errHiddenColumns.has(key)) errHiddenColumns.delete(key)
  else errHiddenColumns.add(key)
  localStorage.setItem(ERR_HIDDEN_COLUMNS_KEY, JSON.stringify([...errHiddenColumns]))
}
const loadSavedErrColumns = () => {
  try {
    const saved = localStorage.getItem(ERR_HIDDEN_COLUMNS_KEY)
    const values = saved ? (JSON.parse(saved) as string[]) : ERR_DEFAULT_HIDDEN_COLUMNS
    values.forEach((key) => errHiddenColumns.add(key))
  } catch {
    ERR_DEFAULT_HIDDEN_COLUMNS.forEach((key) => errHiddenColumns.add(key))
  }
}

// 列设置下拉按当前 tab 分发
const currentToggleableColumns = computed(() =>
  activeTab.value === 'errors' ? errToggleableColumns.value : toggleableColumns.value
)
const isCurrentColumnVisible = (key: string) =>
  activeTab.value === 'errors' ? isErrColumnVisible(key) : isColumnVisible(key)
const toggleCurrentColumn = (key: string) => {
  if (activeTab.value === 'errors') toggleErrColumn(key)
  else toggleColumn(key)
}

const showColumnDropdown = ref(false)
const columnDropdownRef = ref<HTMLElement | null>(null)
const columnDropdownMenuRef = ref<HTMLElement | null>(null)
const columnDropdownStyle = ref<Record<string, string>>({})
const columnDropdownPlacement = ref<'top' | 'bottom'>('bottom')

const updateColumnDropdownPosition = () => {
  if (!columnDropdownRef.value || typeof window === 'undefined') return
  const rect = columnDropdownRef.value.getBoundingClientRect()
  const vw = window.innerWidth || 1024
  const vh = window.innerHeight || 768
  const margin = 8
  const gap = 4
  const menuWidth = Math.min(208, vw - margin * 2)
  const left = Math.max(margin, Math.min(rect.right - menuWidth, vw - menuWidth - margin))
  const spaceBelow = vh - rect.bottom - margin - gap
  const spaceAbove = rect.top - margin - gap
  const placeAbove = spaceBelow < 220 && spaceAbove > spaceBelow
  const availableSpace = placeAbove ? spaceAbove : spaceBelow
  const viewportCap = Math.max(120, vh - margin * 2)
  const maxHeight = Math.min(320, viewportCap, Math.max(140, availableSpace))
  columnDropdownPlacement.value = placeAbove ? 'top' : 'bottom'
  if (placeAbove) {
    const bottom = Math.max(margin, Math.min(vh - rect.top + gap, vh - margin - maxHeight))
    columnDropdownStyle.value = {
      bottom: `${bottom}px`,
      left: `${left}px`,
      maxHeight: `${maxHeight}px`,
      '--transform-origin': 'bottom right',
    }
  } else {
    const top = Math.max(margin, Math.min(rect.bottom + gap, vh - margin - maxHeight))
    columnDropdownStyle.value = {
      top: `${top}px`,
      left: `${left}px`,
      maxHeight: `${maxHeight}px`,
      '--transform-origin': 'top right',
    }
  }
}

const handleColumnDropdownReposition = () => {
  if (showColumnDropdown.value) {
    updateColumnDropdownPosition()
  }
}

const toggleColumnDropdown = () => {
  showColumnDropdown.value = !showColumnDropdown.value
  if (showColumnDropdown.value) {
    updateColumnDropdownPosition()
  }
}

const handleColumnClickOutside = (event: MouseEvent) => {
  const target = event.target as HTMLElement
  if (
    columnDropdownRef.value &&
    !columnDropdownRef.value.contains(target) &&
    !columnDropdownMenuRef.value?.contains(target)
  ) {
    showColumnDropdown.value = false
  }
}

const loadApiKeys = async () => {
  const firstPage = await keysAPI.list(1, 100)
  const keys = [...firstPage.items]
  for (let page = 2; page <= firstPage.pages && keys.length > 0; page++) {
    const response = await keysAPI.list(page, 100)
    if (response.items.length === 0) break
    keys.push(...response.items)
  }
  return keys
}

const loadFilterOptions = async () => {
  const cacheGen = getViewCacheGeneration()
  try {
    const [keys, availableGroups] = await Promise.all([
      loadApiKeys(),
      userGroupsAPI.getAvailable(),
    ])
    if (!isViewCacheGenerationCurrent(cacheGen)) return
    apiKeys.value = keys
    groups.value = availableGroups
    setViewCache(GROUPS_AVAILABLE_CACHE_KEY, availableGroups, { generation: cacheGen })
  } catch (error) {
    console.error('Failed to load usage filter options:', error)
  }
}

const resetErrorRows = () => {
  errorPage.value = 1
  if (activeTab.value === 'errors') {
    void loadErrors()
  } else {
    errorRows.value = []
    errorTotal.value = 0
  }
}

const loadErrors = async () => {
  errorLoading.value = true
  try {
    const resp = await usageAPI.listMyErrorRequests({
      page: errorPage.value,
      page_size: errorPageSize.value,
      start_date: startDate.value,
      end_date: endDate.value,
      model: (errorFilter.value.model ?? '').trim() || undefined,
      category: errorFilter.value.category || undefined,
      api_key_id: errorFilter.value.api_key_id ?? undefined,
      status_code: errorFilter.value.status_code ?? undefined,
      request_id: errorFilter.value.request_id.trim() || undefined,
      sort_by: errorSortBy.value,
      sort_order: errorSortOrder.value,
    })
    errorRows.value = resp.items
    errorTotal.value = resp.total
  } catch (error) {
    console.error('[UsageView] loadErrors failed:', error)
    appStore.showError(t('usage.errors.failedToLoad'))
  } finally {
    errorLoading.value = false
  }
}

const onErrorSort = (sortBy: string, sortOrder: 'asc' | 'desc') => {
  errorSortBy.value = sortBy
  errorSortOrder.value = sortOrder
  errorPage.value = 1
  void loadErrors()
}

const onErrorPage = (page: number) => {
  errorPage.value = page
  void loadErrors()
}

const onErrorPageSize = (pageSize: number) => {
  errorPageSize.value = pageSize
  errorPage.value = 1
  void loadErrors()
}

const switchToErrors = () => {
  activeTab.value = 'errors'
  if (errorRows.value.length === 0) void loadErrors()
}

const rankingFilters = computed<Record<string, unknown>>(() => {
  const out: Record<string, unknown> = {}
  if (filters.value.group_id != null && Number(filters.value.group_id) > 0) {
    out.group_id = Number(filters.value.group_id)
  }
  return out
})

const fetchUserUsageRanking = (params: UserBreakdownParams) =>
  usageAPI.getDashboardRanking({
    start_date: params.start_date,
    end_date: params.end_date,
    group_id: params.group_id,
    model: params.model,
    sort_by: params.sort_by === 'cost' ? 'actual_cost' : params.sort_by,
    limit: params.limit,
  })

const switchToRanking = () => {
  rankingMounted.value = true
  activeTab.value = 'ranking'
}

watch(usageRankingEnabled, (enabled) => {
  if (!enabled && activeTab.value === 'ranking') {
    activeTab.value = 'usage'
  }
})

onMounted(() => {
  loadSavedColumns()
  loadSavedErrColumns()
  document.addEventListener('click', handleColumnClickOutside)
  window.addEventListener('resize', handleColumnDropdownReposition)
  window.addEventListener('scroll', handleColumnDropdownReposition, true)
  void loadFilterOptions()
  if (teamsEnabled.value && teamsStore) {
    void teamsStore.fetchMyTeams().catch(() => {})
  }
  void loadLogs(Boolean(logsMatched))
  loadStats(Boolean(summaryMatched), Boolean(endpointsMatched))
  void loadModelStats(Boolean(modelsMatched))
  void loadChartData(Boolean(chartsMatched))
})

onUnmounted(() => {
  clearStatsBusy()
  exportController?.abort()
  abortController?.abort()
  silentLogsAbortController?.abort()
  document.removeEventListener('click', handleColumnClickOutside)
  window.removeEventListener('resize', handleColumnDropdownReposition)
  window.removeEventListener('scroll', handleColumnDropdownReposition, true)
})

watch(endpointDistributionSource, () => {
  // Endpoint source switching is handled by the chart component using already loaded stats.
})
</script>

<style scoped>
/* Stat strip: one card with hairline dividers (the cards keep their own dividers). */
.usage-stats-strip { background: var(--ui-bg); }
.usage-stats-strip :deep(.signal-usage-metrics) { border: 0; }
.usage-stats-strip :deep(.signal-usage-metrics > .card) { border-radius: 0; box-shadow: none; background: transparent; }
/* Usage / error records switch: neutral track with a raised pill. */
.usage-tabs { display: inline-flex; gap: 2px; padding: 3px; border-radius: 8px; background: var(--ui-bg-elevated); }
.usage-tab { min-height: 32px; padding: 4px 14px; border-radius: 6px; font-size: 13px; font-weight: 500; color: var(--ui-text-muted); transition: background-color 150ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1)), color 150ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1)); }
@media (max-width: 639px) { .usage-tab { min-height: 44px; } }
@media (hover: hover) and (pointer: fine) {
  .usage-tab:hover { color: var(--ui-text-highlighted); }
}
.usage-tab:focus-visible { outline: 2px solid var(--ui-primary); outline-offset: 1px; }
.usage-tab[aria-selected='true'] { background: var(--ui-bg); color: var(--ui-text-highlighted); box-shadow: 0 1px 2px rgba(10, 10, 10, 0.08), 0 0 0 1px var(--ui-border); }
@media (prefers-reduced-motion: reduce) { .usage-tab { transition: none; } }
</style>
