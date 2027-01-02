<template>
  <component :is="isFullscreen ? 'div' : AppLayout" :class="isFullscreen ? 'console-signal flex min-h-dvh flex-col justify-center bg-(--app-page-bg)' : ''">
    <div :class="[isFullscreen ? 'p-4 md:p-6' : '', 'flex min-w-0 flex-col gap-4 pb-6 sm:gap-6']">
      <UAlert
        v-if="errorMessage"
        role="alert"
        color="error"
        variant="subtle"
        icon="i-kubai-circle-alert"
        :title="errorMessage"
      />

      <OpsDashboardSkeleton v-if="showInitialSkeleton" :fullscreen="isFullscreen" />

      <OpsDashboardHeader
        v-else-if="opsEnabled"
        :overview="overview"
        :platform="platform"
        :group-id="groupId"
        :time-range="timeRange"
        :query-mode="queryMode"
        :loading="loading"
        :last-updated="lastUpdated"
        :thresholds="metricThresholds"
        :auto-refresh-enabled="autoRefreshEnabled"
        :auto-refresh-countdown="autoRefreshCountdown"
        :fullscreen="isFullscreen"
        :custom-start-time="customStartTime"
        :custom-end-time="customEndTime"
        @update:time-range="onTimeRangeChange"
        @update:platform="onPlatformChange"
        @update:group="onGroupChange"
        @update:query-mode="onQueryModeChange"
        @update:custom-time-range="onCustomTimeRangeChange"
        @refresh="fetchData(false)"
        @open-request-details="handleOpenRequestDetails"
        @open-error-details="openErrorDetails"
        @open-settings="showSettingsDialog = true"
        @open-alert-rules="showAlertRulesCard = true"
        @enter-fullscreen="enterFullscreen"
        @exit-fullscreen="exitFullscreen"
      />

      <!-- Row: Concurrency + Throughput -->
      <div v-if="opsEnabled && hasLoadedOnce" class="grid grid-cols-1 gap-4 sm:gap-6 lg:grid-cols-4">
        <div class="lg:col-span-1 min-h-[360px]">
          <OpsConcurrencyCard :platform-filter="platform" :group-id-filter="groupId" :refresh-token="dashboardRefreshToken" />
        </div>
        <div class="lg:col-span-1 h-[360px]">
          <OpsSwitchRateTrendChart
            :points="switchTrend?.points ?? []"
            :loading="showSwitchTrendLoading"
            :time-range="switchTrendTimeRange"
            :fullscreen="isFullscreen"
          />
        </div>
        <div class="lg:col-span-2 h-[360px]">
          <OpsThroughputTrendChart
            :points="throughputTrend?.points ?? []"
            :by-platform="throughputTrend?.by_platform ?? []"
            :top-groups="throughputTrend?.top_groups ?? []"
            :loading="showTrendLoading"
            :time-range="timeRange"
            :fullscreen="isFullscreen"
            @select-platform="handleThroughputSelectPlatform"
            @select-group="handleThroughputSelectGroup"
            @open-details="handleOpenRequestDetails"
          />
        </div>
      </div>

      <!-- Row: Visual Analysis (baseline 3-up grid) -->
      <div v-if="opsEnabled && hasLoadedOnce" class="grid grid-cols-1 gap-4 sm:gap-6 md:grid-cols-3">
        <OpsLatencyChart :latency-data="latencyHistogram" :loading="showLatencyLoading" />
        <OpsErrorDistributionChart
          :data="errorDistribution"
          :loading="showErrorDistributionLoading"
          @open-details="openErrorDetails('request')"
        />
        <OpsErrorTrendChart
          :points="errorTrend?.points ?? []"
          :loading="showErrorTrendLoading"
          :time-range="timeRange"
          @open-request-errors="openErrorDetails('request')"
          @open-upstream-errors="openErrorDetails('upstream')"
        />
      </div>

      <!-- Row: Server System Performance Trend (instance-global) -->
      <div v-if="opsEnabled && hasLoadedOnce" class="grid grid-cols-1 gap-4 sm:gap-6">
        <div class="h-[340px] sm:h-[360px]">
          <OpsSystemMetricsTrendChart
            :points="systemMetricsTrend?.points ?? []"
            :loading="showSystemMetricsTrendLoading"
            :time-range="timeRange"
            :fullscreen="isFullscreen"
          />
        </div>
      </div>

      <!-- Row: OpenAI Token Stats -->
      <div v-if="opsEnabled && showOpenAITokenStats && hasLoadedOnce" class="grid grid-cols-1 gap-4 sm:gap-6">
        <OpsOpenAITokenStatsCard
          :platform-filter="platform"
          :group-id-filter="groupId"
          :refresh-token="dashboardRefreshToken"
        />
      </div>

      <!-- Alert Events -->
      <OpsAlertEventsCard v-if="opsEnabled && showAlertEvents && hasLoadedOnce" />

      <!-- System Logs -->
      <OpsSystemLogTable
        v-if="opsEnabled && hasLoadedOnce"
        :platform-filter="platform"
        :refresh-token="dashboardRefreshToken"
      />

      <!-- Settings Dialog (hidden in fullscreen mode) -->
      <template v-if="!isFullscreen">
        <OpsSettingsDialog v-if="showSettingsDialog" :show="showSettingsDialog" @close="showSettingsDialog = false" @saved="onSettingsSaved" />

        <BaseDialog :show="showAlertRulesCard" :title="t('admin.ops.alertRules.title')" width="extra-wide" @close="showAlertRulesCard = false">
          <OpsAlertRulesCard />
        </BaseDialog>

        <OpsErrorDetailsModal
          v-if="hasOpenedErrorDetails || showErrorDetails"
          :show="showErrorDetails"
          :time-range="timeRange"
          :custom-start-time="customStartTime"
          :custom-end-time="customEndTime"
          :platform="platform"
          :group-id="groupId"
          :error-type="errorDetailsType"
          :resume-state="resumeListState"
          :initial-client-request-id="errorDetailsClientRequestId"
          :initial-upstream-request-id="errorDetailsUpstreamRequestId"
          @update:show="onErrorDetailsShowChange"
          @update:client-request-id="onErrorDetailsClientRequestIdChange"
          @update:upstream-request-id="onErrorDetailsUpstreamRequestIdChange"
          @openErrorDetail="openError"
        />

        <OpsErrorDetailModal v-if="showErrorModal" v-model:show="showErrorModal" :error-id="selectedErrorId" :error-type="errorDetailsType" :back-to-list="detailReturnTarget !== null" @back="handleBackToList" />

        <OpsRequestDetailsModal
          v-if="hasOpenedRequestDetails || showRequestDetails"
          v-model="showRequestDetails"
          :time-range="timeRange"
          :preset="requestDetailsPreset"
          :platform="platform"
          :group-id="groupId"
          :resume-state="resumeListState"
          @openErrorDetail="openError"
        />
      </template>
    </div>
  </component>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useDebounceFn, useIntervalFn } from '@vueuse/core'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import AppLayout from '@/components/layout/AppLayout.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import {
  opsAPI,
  type OpsDashboardOverview,
  type OpsErrorDistributionResponse,
  type OpsErrorTrendResponse,
  type OpsLatencyHistogramResponse,
  type OpsSystemMetricsTrendResponse,
  type OpsThroughputTrendResponse,
  type OpsMetricThresholds
} from '@/api/admin/ops'
import { useAppStore } from '@/stores'
import { useAdminSettingsStore } from '@/stores/adminSettings'
import { getViewCache, getViewCacheGeneration, invalidateViewCache, isViewCacheGenerationCurrent, setViewCache } from '@/utils/viewCache'
import { useDelayedLoading } from '@/composables/useDelayedLoading'
import { defineAsyncModal, useIdleModalPrewarm } from '@/composables/useAsyncModal'
import OpsDashboardHeader from './components/OpsDashboardHeader.vue'
import OpsDashboardSkeleton from './components/OpsDashboardSkeleton.vue'
import OpsConcurrencyCard from './components/OpsConcurrencyCard.vue'
import OpsErrorDistributionChart from './components/OpsErrorDistributionChart.vue'
import OpsErrorTrendChart from './components/OpsErrorTrendChart.vue'
import OpsLatencyChart from './components/OpsLatencyChart.vue'
import OpsSystemMetricsTrendChart from './components/OpsSystemMetricsTrendChart.vue'
import OpsThroughputTrendChart from './components/OpsThroughputTrendChart.vue'
import OpsSwitchRateTrendChart from './components/OpsSwitchRateTrendChart.vue'
import OpsAlertEventsCard from './components/OpsAlertEventsCard.vue'
import OpsOpenAITokenStatsCard from './components/OpsOpenAITokenStatsCard.vue'
import OpsSystemLogTable from './components/OpsSystemLogTable.vue'
import type { OpsRequestDetailsPreset } from './components/OpsRequestDetailsModal.vue'
import OpsAlertRulesCard from './components/OpsAlertRulesCard.vue'

const opsSettingsDialog = defineAsyncModal(
  () => import('./components/OpsSettingsDialog.vue'),
  { name: 'OpsSettingsDialog', titleKey: 'admin.ops.settings.title', width: 'extra-wide' },
)
const OpsSettingsDialog = opsSettingsDialog.component
const opsErrorDetailsModal = defineAsyncModal(
  () => import('./components/OpsErrorDetailsModal.vue'),
  { name: 'OpsErrorDetailsModal', width: 'extra-wide' },
)
const OpsErrorDetailsModal = opsErrorDetailsModal.component
const opsErrorDetailModal = defineAsyncModal(
  () => import('./components/OpsErrorDetailModal.vue'),
  { name: 'OpsErrorDetailModal', width: 'full' },
)
const OpsErrorDetailModal = opsErrorDetailModal.component
const opsRequestDetailsModal = defineAsyncModal(
  () => import('./components/OpsRequestDetailsModal.vue'),
  { name: 'OpsRequestDetailsModal', titleKey: 'admin.ops.requestDetails.title', width: 'full' },
)
const OpsRequestDetailsModal = opsRequestDetailsModal.component
const idleOpsModalsPrewarm = useIdleModalPrewarm([
  opsErrorDetailModal,
  opsSettingsDialog,
  opsRequestDetailsModal,
])

const route = useRoute()
const router = useRouter()
const appStore = useAppStore()
const adminSettingsStore = useAdminSettingsStore()
const { t } = useI18n()

const opsEnabled = computed(() => adminSettingsStore.opsMonitoringEnabled)

type TimeRange = '5m' | '30m' | '1h' | '6h' | '24h' | 'custom'
const allowedTimeRanges = new Set<TimeRange>(['5m', '30m', '1h', '6h', '24h', 'custom'])

type QueryMode = 'auto' | 'raw' | 'preagg'
const allowedQueryModes = new Set<QueryMode>(['auto', 'raw', 'preagg'])

const loading = ref(true)
const isRefreshing = ref(false)
const hasLoadedOnce = ref(false)
const errorMessage = ref('')
const lastUpdated = ref<Date | null>(new Date())

const timeRange = ref<TimeRange>('1h')
const platform = ref<string>('')
const groupId = ref<number | null>(null)
const queryMode = ref<QueryMode>('auto')
const customStartTime = ref<string | null>(null)
const customEndTime = ref<string | null>(null)
const switchTrendWindowHours = 5
const switchTrendTimeRange = `${switchTrendWindowHours}h`
const switchTrendWindowMs = switchTrendWindowHours * 60 * 60 * 1000

const QUERY_KEYS = {
  timeRange: 'tr',
  platform: 'platform',
  groupId: 'group_id',
  queryMode: 'mode',
  fullscreen: 'fullscreen',

  // Deep links
  openErrorDetails: 'open_error_details',
  errorType: 'error_type',
  clientRequestId: 'client_request_id',
  upstreamRequestId: 'upstream_request_id',
  alertRuleId: 'alert_rule_id',
  openAlertRules: 'open_alert_rules'
} as const

const isApplyingRouteQuery = ref(false)
const isSyncingRouteQuery = ref(false)

// Fullscreen mode
const isFullscreen = computed(() => {
  const val = route.query[QUERY_KEYS.fullscreen]
  return val === '1' || val === 'true'
})

function exitFullscreen() {
  const nextQuery = { ...route.query }
  delete nextQuery[QUERY_KEYS.fullscreen]
  router.replace({ query: nextQuery })
}

function enterFullscreen() {
  const nextQuery = { ...route.query, [QUERY_KEYS.fullscreen]: '1' }
  router.replace({ query: nextQuery })
}

function handleKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape' && isFullscreen.value) {
    exitFullscreen()
  }
}

let dashboardFetchController: AbortController | null = null
let dashboardFetchSeq = 0

function isCanceledRequest(err: unknown): boolean {
  return (
    !!err &&
    typeof err === 'object' &&
    'code' in err &&
    (err as Record<string, unknown>).code === 'ERR_CANCELED'
  )
}

function abortDashboardFetch() {
  if (dashboardFetchController) {
    dashboardFetchController.abort()
    dashboardFetchController = null
  }
}

const readQueryString = (key: string): string => {
  const value = route.query[key]
  if (typeof value === 'string') return value
  if (Array.isArray(value) && typeof value[0] === 'string') return value[0]
  return ''
}

const readQueryNumber = (key: string): number | null => {
  const raw = readQueryString(key)
  if (!raw) return null
  const n = Number.parseInt(raw, 10)
  return Number.isFinite(n) ? n : null
}

const applyRouteQueryToState = () => {
  const nextTimeRange = readQueryString(QUERY_KEYS.timeRange)
  if (nextTimeRange && allowedTimeRanges.has(nextTimeRange as TimeRange)) {
    timeRange.value = nextTimeRange as TimeRange
  }

  platform.value = readQueryString(QUERY_KEYS.platform) || ''

  const groupIdRaw = readQueryNumber(QUERY_KEYS.groupId)
  groupId.value = typeof groupIdRaw === 'number' && groupIdRaw > 0 ? groupIdRaw : null

  const nextMode = readQueryString(QUERY_KEYS.queryMode)
  if (nextMode && allowedQueryModes.has(nextMode as QueryMode)) {
    queryMode.value = nextMode as QueryMode
  } else {
    const fallback = adminSettingsStore.opsQueryModeDefault || 'auto'
    queryMode.value = allowedQueryModes.has(fallback as QueryMode) ? (fallback as QueryMode) : 'auto'
  }

  // Deep links
  const openRules = readQueryString(QUERY_KEYS.openAlertRules)
  if (openRules === '1' || openRules === 'true') {
    showAlertRulesCard.value = true
  }

  const ruleID = readQueryNumber(QUERY_KEYS.alertRuleId)
  if (typeof ruleID === 'number' && ruleID > 0) {
    showAlertRulesCard.value = true
  }

  const queryClientReqId = readQueryString(QUERY_KEYS.clientRequestId).trim()
  const queryUpstreamReqId = readQueryString(QUERY_KEYS.upstreamRequestId).trim()
  errorDetailsClientRequestId.value = queryClientReqId
  errorDetailsUpstreamRequestId.value = queryUpstreamReqId

  const openErr = readQueryString(QUERY_KEYS.openErrorDetails)
  if (openErr === '1' || openErr === 'true' || queryClientReqId || queryUpstreamReqId) {
    const typ = readQueryString(QUERY_KEYS.errorType)
    errorDetailsType.value = typ === 'upstream' ? 'upstream' : 'request'
    showErrorDetails.value = true
  }
}

const buildQueryFromState = () => {
  const next: Record<string, any> = { ...route.query }

  Object.values(QUERY_KEYS).forEach((k) => {
    delete next[k]
  })

  if (timeRange.value !== '1h') next[QUERY_KEYS.timeRange] = timeRange.value
  if (platform.value) next[QUERY_KEYS.platform] = platform.value
  if (typeof groupId.value === 'number' && groupId.value > 0) next[QUERY_KEYS.groupId] = String(groupId.value)
  if (queryMode.value !== 'auto') next[QUERY_KEYS.queryMode] = queryMode.value
  if (showErrorDetails.value && (errorDetailsClientRequestId.value || errorDetailsUpstreamRequestId.value)) {
    next[QUERY_KEYS.openErrorDetails] = '1'
    next[QUERY_KEYS.errorType] = errorDetailsType.value
    if (errorDetailsClientRequestId.value) next[QUERY_KEYS.clientRequestId] = errorDetailsClientRequestId.value
    if (errorDetailsUpstreamRequestId.value) next[QUERY_KEYS.upstreamRequestId] = errorDetailsUpstreamRequestId.value
  }

  return next
}

const syncQueryToRoute = useDebounceFn(async () => {
  if (isApplyingRouteQuery.value) return
  const nextQuery = buildQueryFromState()

  const curr = route.query as Record<string, any>
  const nextKeys = Object.keys(nextQuery)
  const currKeys = Object.keys(curr)
  const sameLength = nextKeys.length === currKeys.length
  const sameValues = sameLength && nextKeys.every((k) => String(curr[k] ?? '') === String(nextQuery[k] ?? ''))
  if (sameValues) return

  try {
    isSyncingRouteQuery.value = true
    await router.replace({ query: nextQuery })
  } finally {
    isSyncingRouteQuery.value = false
  }
}, 250)

const overview = ref<OpsDashboardOverview | null>(null)
const metricThresholds = ref<OpsMetricThresholds | null>(null)

const throughputTrend = ref<OpsThroughputTrendResponse | null>(null)
const loadingTrend = ref(false)

const switchTrend = ref<OpsThroughputTrendResponse | null>(null)
const loadingSwitchTrend = ref(false)

const latencyHistogram = ref<OpsLatencyHistogramResponse | null>(null)
const loadingLatency = ref(false)

const errorTrend = ref<OpsErrorTrendResponse | null>(null)
const loadingErrorTrend = ref(false)

const errorDistribution = ref<OpsErrorDistributionResponse | null>(null)
const loadingErrorDistribution = ref(false)

const systemMetricsTrend = ref<OpsSystemMetricsTrendResponse | null>(null)
const loadingSystemMetricsTrend = ref(false)

const selectedErrorId = ref<number | null>(null)
const showErrorModal = ref(false)

const showErrorDetails = ref(false)
const hasOpenedErrorDetails = ref(false)
const errorDetailsType = ref<'request' | 'upstream'>('request')
const errorDetailsClientRequestId = ref('')
const errorDetailsUpstreamRequestId = ref('')

const showRequestDetails = ref(false)
const hasOpenedRequestDetails = ref(false)

watch(showErrorDetails, (open) => {
  if (open) hasOpenedErrorDetails.value = true
}, { immediate: true })

watch(showRequestDetails, (open) => {
  if (open) hasOpenedRequestDetails.value = true
}, { immediate: true })
const requestDetailsPreset = ref<OpsRequestDetailsPreset>({
  title: '',
  kind: 'all',
  sort: 'created_at_desc'
})

// 记录单条错误详情来自哪个列表，便于"返回列表"时重新打开对应弹窗并保留状态。
type DetailReturnTarget = 'errorList' | 'requestList' | null
const detailReturnTarget = ref<DetailReturnTarget>(null)

// 从详情返回时，列表弹窗应保留上一次的筛选/分页状态而非重置。
const resumeListState = ref(false)

const showSettingsDialog = ref(false)
const showAlertRulesCard = ref(route.query.alertRules === '1')

applyRouteQueryToState()

interface OpsDashboardCache {
  overview: OpsDashboardOverview | null
  throughputTrend: OpsThroughputTrendResponse | null
  errorTrend: OpsErrorTrendResponse | null
  switchTrend?: OpsThroughputTrendResponse | null
  latencyHistogram?: OpsLatencyHistogramResponse | null
  errorDistribution?: OpsErrorDistributionResponse | null
  systemMetricsTrend?: OpsSystemMetricsTrendResponse | null
  thresholds?: OpsMetricThresholds | null
  timeRange: TimeRange
  queryMode: QueryMode
}

const OPS_CACHE_KEY = 'admin:ops:init'

const isDefaultOpsScope = () => {
  const defaultMode = allowedQueryModes.has((adminSettingsStore.opsQueryModeDefault || 'auto') as QueryMode)
    ? ((adminSettingsStore.opsQueryModeDefault || 'auto') as QueryMode)
    : 'auto'
  return timeRange.value === '1h' && !platform.value && groupId.value === null && queryMode.value === defaultMode
}

const cachedOps = opsEnabled.value && isDefaultOpsScope()
  ? getViewCache<OpsDashboardCache>(OPS_CACHE_KEY)
  : undefined

if (cachedOps && cachedOps.overview && cachedOps.timeRange === timeRange.value && cachedOps.queryMode === queryMode.value) {
  overview.value = cachedOps.overview
  throughputTrend.value = cachedOps.throughputTrend ?? null
  errorTrend.value = cachedOps.errorTrend ?? null
  if (cachedOps.switchTrend !== undefined) switchTrend.value = cachedOps.switchTrend
  if (cachedOps.latencyHistogram !== undefined) latencyHistogram.value = cachedOps.latencyHistogram
  if (cachedOps.errorDistribution !== undefined) errorDistribution.value = cachedOps.errorDistribution
  if (cachedOps.systemMetricsTrend !== undefined) systemMetricsTrend.value = cachedOps.systemMetricsTrend
  if (cachedOps.thresholds !== undefined) metricThresholds.value = cachedOps.thresholds
  hasLoadedOnce.value = true
  loading.value = false
}

const showInitialSkeleton = useDelayedLoading(loading, {
  delayMs: 180,
  hasData: () => hasLoadedOnce.value
})
const showSwitchTrendLoading = useDelayedLoading(loadingSwitchTrend, {
  delayMs: 180,
  hasData: () => switchTrend.value !== null
})
const showTrendLoading = useDelayedLoading(loadingTrend, {
  delayMs: 180,
  hasData: () => throughputTrend.value !== null
})
const showLatencyLoading = useDelayedLoading(loadingLatency, {
  delayMs: 180,
  hasData: () => latencyHistogram.value !== null
})
const showErrorDistributionLoading = useDelayedLoading(loadingErrorDistribution, {
  delayMs: 180,
  hasData: () => errorDistribution.value !== null
})
const showErrorTrendLoading = useDelayedLoading(loadingErrorTrend, {
  delayMs: 180,
  hasData: () => errorTrend.value !== null
})
const showSystemMetricsTrendLoading = useDelayedLoading(loadingSystemMetricsTrend, {
  delayMs: 180,
  hasData: () => systemMetricsTrend.value !== null
})

function persistOpsCache(cacheGen: number) {
  if (!opsEnabled.value || !isDefaultOpsScope() || !overview.value || !isViewCacheGenerationCurrent(cacheGen)) return
  setViewCache<OpsDashboardCache>(OPS_CACHE_KEY, {
    overview: overview.value,
    throughputTrend: throughputTrend.value,
    errorTrend: errorTrend.value,
    switchTrend: switchTrend.value,
    latencyHistogram: latencyHistogram.value,
    errorDistribution: errorDistribution.value,
    systemMetricsTrend: systemMetricsTrend.value,
    thresholds: metricThresholds.value,
    timeRange: timeRange.value,
    queryMode: queryMode.value
  }, { generation: cacheGen })
}

// Auto refresh settings
const showAlertEvents = ref(true)
const showOpenAITokenStats = ref(false)
const autoRefreshEnabled = ref(false)
const autoRefreshIntervalMs = ref(30000) // default 30 seconds
const autoRefreshCountdown = ref(0)

// Used to trigger child component refreshes in a single shared cadence.
const dashboardRefreshToken = ref(0)

// Countdown timer (drives auto refresh; updates every second)
const { pause: pauseCountdown, resume: resumeCountdown } = useIntervalFn(
  () => {
    if (!autoRefreshEnabled.value) return
    if (!opsEnabled.value) return
    if (loading.value || isRefreshing.value) return

    if (autoRefreshCountdown.value <= 0) {
      // Fetch immediately when the countdown reaches 0.
      // fetchData() will reset the countdown to the full interval.
      fetchData(true)
      return
    }

    autoRefreshCountdown.value -= 1
  },
  1000,
  { immediate: false }
)

// Load ops dashboard presentation settings from backend.
async function loadDashboardAdvancedSettings() {
  try {
    const settings = await opsAPI.getAdvancedSettings()
    showAlertEvents.value = settings.display_alert_events
    showOpenAITokenStats.value = settings.display_openai_token_stats
    autoRefreshEnabled.value = settings.auto_refresh_enabled
    autoRefreshIntervalMs.value = settings.auto_refresh_interval_seconds * 1000
    autoRefreshCountdown.value = settings.auto_refresh_interval_seconds
  } catch (err) {
    console.error('[OpsDashboard] Failed to load dashboard advanced settings', err)
    showAlertEvents.value = true
    showOpenAITokenStats.value = false
    autoRefreshEnabled.value = false
    autoRefreshIntervalMs.value = 30000
    autoRefreshCountdown.value = 0
  }
}

function handleThroughputSelectPlatform(nextPlatform: string) {
  platform.value = nextPlatform || ''
  groupId.value = null
}

function handleThroughputSelectGroup(nextGroupId: number) {
  const id = Number.isFinite(nextGroupId) && nextGroupId > 0 ? nextGroupId : null
  groupId.value = id
}

function handleOpenRequestDetails(preset?: OpsRequestDetailsPreset) {
  const basePreset: OpsRequestDetailsPreset = {
    title: t('admin.ops.requestDetails.title'),
    kind: 'all',
    sort: 'created_at_desc'
  }

  requestDetailsPreset.value = { ...basePreset, ...(preset ?? {}) }
  if (!requestDetailsPreset.value.title) requestDetailsPreset.value.title = basePreset.title
  // Ensure only one modal visible at a time.
  showErrorDetails.value = false
  showErrorModal.value = false
  showRequestDetails.value = true
}

function openErrorDetails(kind: 'request' | 'upstream') {
  errorDetailsType.value = kind
  // Ensure only one modal visible at a time.
  showRequestDetails.value = false
  showErrorModal.value = false
  showErrorDetails.value = true
}

function onErrorDetailsShowChange(open: boolean) {
  showErrorDetails.value = open
  if (!open && !showErrorModal.value) {
    errorDetailsClientRequestId.value = ''
    errorDetailsUpstreamRequestId.value = ''
    syncQueryToRoute()
  }
}

function onErrorDetailsClientRequestIdChange(value: string) {
  errorDetailsClientRequestId.value = value.trim()
  syncQueryToRoute()
}

function onErrorDetailsUpstreamRequestIdChange(value: string) {
  errorDetailsUpstreamRequestId.value = value.trim()
  syncQueryToRoute()
}

function onTimeRangeChange(v: string | number | boolean | null) {
  if (typeof v !== 'string') return
  if (!allowedTimeRanges.has(v as TimeRange)) return
  timeRange.value = v as TimeRange
}

function onCustomTimeRangeChange(startTime: string, endTime: string) {
  customStartTime.value = startTime
  customEndTime.value = endTime
}

async function onSettingsSaved() {
  invalidateViewCache('admin:ops')
  await loadDashboardAdvancedSettings()
  loadThresholds()
  fetchData()
}

function onPlatformChange(v: string | number | boolean | null) {
  platform.value = typeof v === 'string' ? v : ''
}

function onGroupChange(v: string | number | boolean | null) {
  if (v === null) {
    groupId.value = null
    return
  }
  if (typeof v === 'number') {
    groupId.value = v > 0 ? v : null
    return
  }
  if (typeof v === 'string') {
    const n = Number.parseInt(v, 10)
    groupId.value = Number.isFinite(n) && n > 0 ? n : null
  }
}

function onQueryModeChange(v: string | number | boolean | null) {
  if (typeof v !== 'string') return
  if (!allowedQueryModes.has(v as QueryMode)) return
  queryMode.value = v as QueryMode
}

function openError(id: number) {
  selectedErrorId.value = id
  // 记录来源列表，便于详情页"返回列表"。
  detailReturnTarget.value = showRequestDetails.value ? 'requestList' : showErrorDetails.value ? 'errorList' : null
  // Ensure only one modal visible at a time.
  showErrorDetails.value = false
  showRequestDetails.value = false
  showErrorModal.value = true
}

// 从单条错误详情返回其来源列表，重新打开关联弹窗（保留筛选/分页状态）。
function handleBackToList() {
  const target = detailReturnTarget.value
  resumeListState.value = true
  if (target === 'requestList') {
    showErrorModal.value = false
    showErrorDetails.value = false
    showRequestDetails.value = true
  } else if (target === 'errorList') {
    showErrorModal.value = false
    showRequestDetails.value = false
    showErrorDetails.value = true
  }
  detailReturnTarget.value = null
  // 子组件 watch 在本次 show 变化中消费 resumeState 后复位，保证下次手动打开仍会重置筛选。
  window.setTimeout(() => {
    resumeListState.value = false
  }, 0)
}

function buildApiParams() {
  const params: any = {
    platform: platform.value || undefined,
    group_id: groupId.value ?? undefined,
    mode: queryMode.value
  }

  if (timeRange.value === 'custom') {
    if (customStartTime.value && customEndTime.value) {
      params.start_time = customStartTime.value
      params.end_time = customEndTime.value
    } else {
      // Safety fallback: avoid sending time_range=custom (backend may not support it)
      params.time_range = '1h'
    }
  } else {
    params.time_range = timeRange.value
  }

  return params
}

function buildSwitchTrendParams() {
  const params: any = {
    platform: platform.value || undefined,
    group_id: groupId.value ?? undefined,
    mode: queryMode.value
  }
  const endTime = new Date()
  const startTime = new Date(endTime.getTime() - switchTrendWindowMs)
  params.start_time = startTime.toISOString()
  params.end_time = endTime.toISOString()
  return params
}

async function refreshOverviewWithCancel(fetchSeq: number, signal: AbortSignal, cacheGen: number, silent = false): Promise<boolean> {
  if (!opsEnabled.value) return true
  try {
    const data = await opsAPI.getDashboardOverview(buildApiParams(), { signal })
    if (fetchSeq !== dashboardFetchSeq || !isViewCacheGenerationCurrent(cacheGen)) return false
    overview.value = data
    return true
  } catch (err: any) {
    if (fetchSeq !== dashboardFetchSeq || isCanceledRequest(err) || !isViewCacheGenerationCurrent(cacheGen)) return false
    if (!silent || overview.value === null) {
      overview.value = null
      appStore.showError(err?.message || t('admin.ops.failedToLoadOverview'))
    }
    return false
  }
}

async function refreshSwitchTrendWithCancel(fetchSeq: number, signal: AbortSignal, cacheGen: number, silent = false): Promise<boolean> {
  if (!opsEnabled.value) return true
  if (!silent || switchTrend.value === null) {
    loadingSwitchTrend.value = true
  }
  try {
    const data = await opsAPI.getThroughputTrend(buildSwitchTrendParams(), { signal })
    if (fetchSeq !== dashboardFetchSeq || !isViewCacheGenerationCurrent(cacheGen)) return false
    switchTrend.value = data
    persistOpsCache(cacheGen)
    return true
  } catch (err: any) {
    if (fetchSeq !== dashboardFetchSeq || isCanceledRequest(err) || !isViewCacheGenerationCurrent(cacheGen)) return false
    if (!silent || switchTrend.value === null) {
      switchTrend.value = null
      appStore.showError(err?.message || t('admin.ops.failedToLoadSwitchTrend'))
    }
    return false
  } finally {
    if (fetchSeq === dashboardFetchSeq) {
      loadingSwitchTrend.value = false
    }
  }
}

async function refreshThroughputTrendWithCancel(fetchSeq: number, signal: AbortSignal, cacheGen: number, silent = false): Promise<boolean> {
  if (!opsEnabled.value) return true
  if (!silent || throughputTrend.value === null) {
    loadingTrend.value = true
  }
  try {
    const data = await opsAPI.getThroughputTrend(buildApiParams(), { signal })
    if (fetchSeq !== dashboardFetchSeq || !isViewCacheGenerationCurrent(cacheGen)) return false
    throughputTrend.value = data
    return true
  } catch (err: any) {
    if (fetchSeq !== dashboardFetchSeq || isCanceledRequest(err) || !isViewCacheGenerationCurrent(cacheGen)) return false
    if (!silent || throughputTrend.value === null) {
      throughputTrend.value = null
      appStore.showError(err?.message || t('admin.ops.failedToLoadThroughputTrend'))
    }
    return false
  } finally {
    if (fetchSeq === dashboardFetchSeq) {
      loadingTrend.value = false
    }
  }
}

async function refreshCoreSnapshotWithCancel(fetchSeq: number, signal: AbortSignal, cacheGen: number, silent = false): Promise<boolean> {
  if (!opsEnabled.value) return true
  if (!silent || throughputTrend.value === null) {
    loadingTrend.value = true
  }
  if (!silent || errorTrend.value === null) {
    loadingErrorTrend.value = true
  }
  try {
    const data = await opsAPI.getDashboardSnapshotV2(buildApiParams(), { signal })
    if (fetchSeq !== dashboardFetchSeq || !isViewCacheGenerationCurrent(cacheGen)) return false
    overview.value = data.overview
    throughputTrend.value = data.throughput_trend
    errorTrend.value = data.error_trend
    persistOpsCache(cacheGen)
    return true
  } catch (err: any) {
    if (fetchSeq !== dashboardFetchSeq || isCanceledRequest(err) || !isViewCacheGenerationCurrent(cacheGen)) return false
    // Fallback to legacy split endpoints when snapshot endpoint is unavailable.
    const results = await Promise.all([
      refreshOverviewWithCancel(fetchSeq, signal, cacheGen, silent),
      refreshThroughputTrendWithCancel(fetchSeq, signal, cacheGen, silent),
      refreshErrorTrendWithCancel(fetchSeq, signal, cacheGen, silent)
    ])
    return results.every(Boolean)
  } finally {
    if (fetchSeq === dashboardFetchSeq) {
      loadingTrend.value = false
      loadingErrorTrend.value = false
    }
  }
}

async function refreshLatencyHistogramWithCancel(fetchSeq: number, signal: AbortSignal, cacheGen: number, silent = false) {
  if (!opsEnabled.value) return
  if (!silent || latencyHistogram.value === null) {
    loadingLatency.value = true
  }
  try {
    const data = await opsAPI.getLatencyHistogram(buildApiParams(), { signal })
    if (fetchSeq !== dashboardFetchSeq || !isViewCacheGenerationCurrent(cacheGen)) return
    latencyHistogram.value = data
    persistOpsCache(cacheGen)
  } catch (err: any) {
    if (fetchSeq !== dashboardFetchSeq || isCanceledRequest(err) || !isViewCacheGenerationCurrent(cacheGen)) return
    if (!silent || latencyHistogram.value === null) {
      latencyHistogram.value = null
      appStore.showError(err?.message || t('admin.ops.failedToLoadLatencyHistogram'))
    }
  } finally {
    if (fetchSeq === dashboardFetchSeq) {
      loadingLatency.value = false
    }
  }
}

async function refreshErrorTrendWithCancel(fetchSeq: number, signal: AbortSignal, cacheGen: number, silent = false): Promise<boolean> {
  if (!opsEnabled.value) return true
  if (!silent || errorTrend.value === null) {
    loadingErrorTrend.value = true
  }
  try {
    const data = await opsAPI.getErrorTrend(buildApiParams(), { signal })
    if (fetchSeq !== dashboardFetchSeq || !isViewCacheGenerationCurrent(cacheGen)) return false
    errorTrend.value = data
    return true
  } catch (err: any) {
    if (fetchSeq !== dashboardFetchSeq || isCanceledRequest(err) || !isViewCacheGenerationCurrent(cacheGen)) return false
    if (!silent || errorTrend.value === null) {
      errorTrend.value = null
      appStore.showError(err?.message || t('admin.ops.failedToLoadErrorTrend'))
    }
    return false
  } finally {
    if (fetchSeq === dashboardFetchSeq) {
      loadingErrorTrend.value = false
    }
  }
}

async function refreshErrorDistributionWithCancel(fetchSeq: number, signal: AbortSignal, cacheGen: number, silent = false) {
  if (!opsEnabled.value) return
  if (!silent || errorDistribution.value === null) {
    loadingErrorDistribution.value = true
  }
  try {
    const data = await opsAPI.getErrorDistribution(buildApiParams(), { signal })
    if (fetchSeq !== dashboardFetchSeq || !isViewCacheGenerationCurrent(cacheGen)) return
    errorDistribution.value = data
    persistOpsCache(cacheGen)
  } catch (err: any) {
    if (fetchSeq !== dashboardFetchSeq || isCanceledRequest(err) || !isViewCacheGenerationCurrent(cacheGen)) return
    if (!silent || errorDistribution.value === null) {
      errorDistribution.value = null
      appStore.showError(err?.message || t('admin.ops.failedToLoadErrorDistribution'))
    }
  } finally {
    if (fetchSeq === dashboardFetchSeq) {
      loadingErrorDistribution.value = false
    }
  }
}

function buildSystemMetricsTrendParams() {
  const params: { time_range?: '5m' | '30m' | '1h' | '6h' | '24h'; start_time?: string; end_time?: string } = {}
  if (timeRange.value === 'custom') {
    if (customStartTime.value && customEndTime.value) {
      params.start_time = customStartTime.value
      params.end_time = customEndTime.value
    } else {
      params.time_range = '1h'
    }
  } else {
    params.time_range = timeRange.value
  }
  return params
}

async function refreshSystemMetricsTrendWithCancel(fetchSeq: number, signal: AbortSignal, cacheGen: number, silent = false) {
  if (!opsEnabled.value) return
  if (!silent || systemMetricsTrend.value === null) {
    loadingSystemMetricsTrend.value = true
  }
  try {
    const data = await opsAPI.getSystemMetricsTrend(buildSystemMetricsTrendParams(), { signal })
    if (fetchSeq !== dashboardFetchSeq || !isViewCacheGenerationCurrent(cacheGen)) return
    systemMetricsTrend.value = data
    persistOpsCache(cacheGen)
  } catch (err: any) {
    if (fetchSeq !== dashboardFetchSeq || isCanceledRequest(err) || !isViewCacheGenerationCurrent(cacheGen)) return
    if (!silent || systemMetricsTrend.value === null) {
      systemMetricsTrend.value = null
      appStore.showError(err?.message || t('admin.ops.failedToLoadSystemMetricsTrend'))
    }
  } finally {
    if (fetchSeq === dashboardFetchSeq) {
      loadingSystemMetricsTrend.value = false
    }
  }
}

async function refreshDeferredPanels(fetchSeq: number, signal: AbortSignal, cacheGen: number, silent = false) {
  if (!opsEnabled.value) return
  await Promise.all([
    refreshLatencyHistogramWithCancel(fetchSeq, signal, cacheGen, silent),
    refreshErrorDistributionWithCancel(fetchSeq, signal, cacheGen, silent),
    refreshSystemMetricsTrendWithCancel(fetchSeq, signal, cacheGen, silent)
  ])
}

function isOpsDisabledError(err: unknown): boolean {
  return (
    !!err &&
    typeof err === 'object' &&
    'code' in err &&
    typeof (err as Record<string, unknown>).code === 'string' &&
    (err as Record<string, unknown>).code === 'OPS_DISABLED'
  )
}

async function fetchData(silent = false) {
  if (!opsEnabled.value) return

  const isSilent = silent && hasLoadedOnce.value

  abortDashboardFetch()
  dashboardFetchSeq += 1
  const fetchSeq = dashboardFetchSeq
  const cacheGen = getViewCacheGeneration()
  dashboardFetchController = new AbortController()

  isRefreshing.value = true
  if (!isSilent) {
    loading.value = true
    errorMessage.value = ''
  }
  try {
    const [coreRefreshed, switchTrendRefreshed] = await Promise.all([
      refreshCoreSnapshotWithCancel(fetchSeq, dashboardFetchController.signal, cacheGen, isSilent),
      refreshSwitchTrendWithCancel(fetchSeq, dashboardFetchController.signal, cacheGen, isSilent),
    ])
    if (fetchSeq !== dashboardFetchSeq || !isViewCacheGenerationCurrent(cacheGen)) return

    if (coreRefreshed && switchTrendRefreshed) {
      lastUpdated.value = new Date()
      errorMessage.value = ''
    } else if (isSilent) {
      errorMessage.value = t('admin.ops.failedToLoadData')
    }

    // Trigger child component refreshes using the same cadence as the header.
    dashboardRefreshToken.value += 1

    // Reset auto refresh countdown after refresh attempt
    if (autoRefreshEnabled.value) {
      autoRefreshCountdown.value = Math.floor(autoRefreshIntervalMs.value / 1000)
    }

    // Defer non-core visual panels to reduce initial blocking.
    void refreshDeferredPanels(fetchSeq, dashboardFetchController.signal, cacheGen, isSilent)
  } catch (err) {
    if (!isOpsDisabledError(err)) {
      console.error('[ops] failed to fetch dashboard data', err)
      errorMessage.value = t('admin.ops.failedToLoadData')
    }
  } finally {
    if (fetchSeq === dashboardFetchSeq) {
      isRefreshing.value = false
      loading.value = false
      hasLoadedOnce.value = true
    }
  }
}

watch(
  [timeRange, platform, groupId, queryMode],
  () => {
    if (isApplyingRouteQuery.value) return
    if (opsEnabled.value) {
      fetchData()
    }
    syncQueryToRoute()
  }
)

watch(
  () => route.query,
  () => {
    if (isSyncingRouteQuery.value) return

    const prevTimeRange = timeRange.value
    const prevPlatform = platform.value
    const prevGroupId = groupId.value

    isApplyingRouteQuery.value = true
    applyRouteQueryToState()
    isApplyingRouteQuery.value = false

    const changed =
      prevTimeRange !== timeRange.value || prevPlatform !== platform.value || prevGroupId !== groupId.value
    if (changed) {
      if (opsEnabled.value) {
        fetchData()
      }
    }
  }
)

onMounted(async () => {
  // Fullscreen mode: listen for ESC key
  window.addEventListener('keydown', handleKeydown)

  const hydratedFromCache = hasLoadedOnce.value
  await adminSettingsStore.fetch()
  if (!adminSettingsStore.opsMonitoringEnabled) {
    invalidateViewCache('admin:ops')
    await router.replace('/admin/settings')
    return
  }

  // Load thresholds configuration
  loadThresholds()

  // Load auto refresh settings
  await loadDashboardAdvancedSettings()

  if (opsEnabled.value) {
    await fetchData(hydratedFromCache)
  }

  // Start auto refresh if enabled
  if (autoRefreshEnabled.value) {
    resumeCountdown()
  }
  idleOpsModalsPrewarm.start()
})

async function loadThresholds() {
  const cacheGen = getViewCacheGeneration()
  try {
    const thresholds = await opsAPI.getMetricThresholds()
    if (!isViewCacheGenerationCurrent(cacheGen)) return
    metricThresholds.value = thresholds || null
    persistOpsCache(cacheGen)
  } catch (err) {
    if (!isViewCacheGenerationCurrent(cacheGen)) return
    console.warn('[OpsDashboard] Failed to load thresholds', err)
    metricThresholds.value = null
  }
}

onUnmounted(() => {
  idleOpsModalsPrewarm.cancel()
  window.removeEventListener('keydown', handleKeydown)
  abortDashboardFetch()
  pauseCountdown()
})

// Watch auto refresh settings changes
watch(autoRefreshEnabled, (enabled) => {
  if (enabled) {
    autoRefreshCountdown.value = Math.floor(autoRefreshIntervalMs.value / 1000)
    resumeCountdown()
  } else {
    pauseCountdown()
    autoRefreshCountdown.value = 0
  }
})

// Reload auto refresh settings after settings dialog is closed
watch(showSettingsDialog, async (show) => {
  if (!show) {
    await loadDashboardAdvancedSettings()
  }
})
</script>
