<template>
  <AppLayout>
    <div class="signal-channel-page signal-channel-v3 space-y-5 pb-12">
      <UserPageHeader flush :title="t('channelMonitorV3.title')">
        <template #description>
          <span class="channel-status-header-meta inline-flex min-w-0 flex-nowrap items-center gap-1.5 text-xs sm:gap-2 sm:text-sm">
            <span class="size-2 shrink-0 rounded-full" :class="refreshing ? 'bg-(--ui-text-dimmed)' : 'bg-emerald-500'" />
            <span
              v-if="snapshot"
              class="truncate tabular-nums"
              :title="t('channelMonitorV3.updatedTo', { time: formatTime(snapshot.coverage.data_through) })"
            >
              <span class="sm:hidden">{{ formatCompactTime(snapshot.coverage.data_through) }}</span>
              <span class="hidden sm:inline">{{ t('channelMonitorV3.updatedTo', { time: formatTime(snapshot.coverage.data_through) }) }}</span>
            </span>
            <span v-else class="truncate">{{ t('common.loading') }}</span>
            <ChannelMonitorRefreshCountdown :interval-seconds="refreshIntervalSeconds" :reset-seq="refreshCountdownSeq" />
            <UBadge
              v-if="snapshot && !snapshot.coverage.coverage_complete"
              color="warning"
              variant="subtle"
              size="sm"
              icon="i-kubai-triangle-alert"
              class="shrink-0"
              :title="t('channelMonitorV3.partialCoverage')"
              :aria-label="t('channelMonitorV3.partialCoverage')"
            >
              <span class="hidden sm:inline">{{ t('channelMonitorV3.partialCoverage') }}</span>
            </UBadge>
          </span>
        </template>
        <template #actions>
          <UButton
            color="neutral"
            variant="outline"
            size="sm"
            icon="i-kubai-activity"
            class="shrink-0 whitespace-nowrap sm:h-8"
            data-testid="channel-status-vendor-btn"
            :title="t('vendorStatus.buttonTitle')"
            @click="vendorDrawerOpen = true"
          >
            <span class="inline-flex items-center gap-1.5">
              <span>{{ t('vendorStatus.buttonLabel') }}</span>
              <span
                v-if="vendorActiveIncidents.length > 0"
                data-testid="channel-status-vendor-alert-dot"
                class="relative flex size-2 shrink-0"
                aria-hidden="true"
              >
                <span
                  class="absolute inline-flex size-full animate-ping rounded-full opacity-60 motion-reduce:animate-none"
                  :class="vendorWorstSeverity === 'outage' ? 'bg-rose-500' : 'bg-amber-500'"
                />
                <span
                  class="relative inline-flex size-2 rounded-full"
                  :class="vendorWorstSeverity === 'outage' ? 'bg-rose-500' : 'bg-amber-500'"
                />
              </span>
            </span>
          </UButton>
          <UButton
            color="neutral"
            variant="outline"
            size="sm"
            square
            class="shrink-0 justify-center sm:h-8 sm:w-8"
            icon="i-kubai-rotate-cw"
            :ui="{ leadingIcon: refreshing ? 'animate-spin motion-reduce:animate-none' : '' }"
            :disabled="loading || refreshing"
            :title="t('common.refresh')"
            :aria-label="t('common.refresh')"
            @click="reload(false)"
          />
        </template>
      </UserPageHeader>
      <VendorStatusBanner @open-drawer="vendorDrawerOpen = true" />
      <section class="signal-channel-toolbar flex flex-wrap items-center gap-x-3 gap-y-2 rounded-xl border border-default bg-default px-3 py-2.5 shadow-(--app-shadow-card) dark:border-accented/85 sm:px-4">
        <div class="channel-range-switch rounded-xl" role="group" :aria-label="t('channelMonitorV2.timeRange')">
          <button v-for="option in ranges" :key="option.value" type="button" :aria-pressed="filter.range === option.value" @click="setRange(option.value)">{{ option.label }}</button>
        </div>
        <div class="w-44 max-sm:w-full">
          <Select
            :model-value="sortMode"
            size="sm"
            :options="sortOptions"
            :aria-label="t('channelMonitorV3.sortLabel')"
            data-testid="channel-status-sort-select"
            @update:model-value="setSortMode"
          />
        </div>
        <span v-if="snapshot" class="ml-auto text-xs font-medium tabular-nums text-muted max-sm:ml-0">{{ t('channelMonitorV3.summary', { success: summarySuccessText, cache: summaryCacheText }) }}</span>
      </section>

      <div
        v-if="watchSubscriptionsState === 'error'"
        class="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-amber-500/25 bg-amber-500/[0.06] px-3.5 py-2 text-xs text-amber-800 dark:border-amber-400/25 dark:bg-amber-400/[0.08] dark:text-amber-200"
        role="status"
        data-testid="group-watch-load-error"
      >
        <span>{{ t('channelMonitorV3.watchSubscriptionsLoadFailed') }}</span>
        <UButton
          color="neutral"
          variant="subtle"
          size="xs"
          icon="i-kubai-rotate-cw"
          :label="t('channelMonitorV3.watchSubscriptionsRetry')"
          @click="loadWatchSubscriptions()"
        />
      </div>

      <div v-if="showLoadingGrid" class="signal-channel-loading-grid grid grid-cols-1 gap-5 md:grid-cols-2 xl:grid-cols-3">
        <div v-for="i in 6" :key="i" class="h-60 animate-pulse rounded-xl border border-default/60 bg-elevated dark:border-accented/60 motion-reduce:animate-none" />
      </div>
      <div v-else-if="loading && !hasLoadedOnce" class="min-h-72" aria-busy="true" />
      <EmptyState v-else-if="rows.length === 0" :title="t('channelMonitorV3.emptyTitle')" :description="t('channelMonitorV3.emptyDescription')" />
      <div v-else class="channel-status-board space-y-8" data-testid="channel-status-board">
        <section
          v-for="(block, index) in layoutBlocks"
          :key="channelStatusLayoutBlockKey(block, index)"
          :data-layout="block.kind"
          :data-testid="block.kind === 'cluster' ? `channel-status-platform-${block.platform}` : 'channel-status-compact-platforms'"
        >
          <template v-if="block.kind === 'cluster'">
            <h2 class="signal-platform-heading">
              <span>{{ providerLabel(block.platform) }}</span>
              <UBadge color="neutral" variant="subtle" size="sm" class="tabular-nums">{{ block.rows.length }}</UBadge>
              <VendorPlatformBadge :platform="block.platform" />
            </h2>
            <div class="grid grid-cols-1 items-start gap-5 md:grid-cols-2 xl:grid-cols-3">
              <ChannelMonitorV3Card
                v-for="row in block.rows"
                :key="row.group_id ?? `${row.platform}:${row.group_name ?? ''}`"
                :row="row"
                :user-rate-multiplier="getUserRateMultiplier(row.group_id)"
                :signals="groupSignals[row.group_id ?? 0] ?? null"
                :subscribed="isGroupSubscribed(row.group_id)"
                :watch-pending="isGroupWatchPending(row.group_id)"
                :watch-disabled="watchSubscriptionsState !== 'ready'"
                :timeline-length="timelineLength"
                :anchor-bucket-start="timelineAnchorBucketStart"
                :bucket-seconds="matrix?.coverage.bucket_seconds"
                @toggle-watch="toggleGroupWatch"
              />
            </div>
          </template>
          <div
            v-else
            class="grid grid-cols-1 items-start gap-5 md:grid-cols-2 xl:grid-cols-3"
          >
            <div
              v-for="item in block.items"
              :key="item.row.group_id ?? `${item.platform}:${item.row.group_name ?? ''}`"
              class="flex min-w-0 flex-col"
              :data-testid="`channel-status-platform-${item.platform}`"
            >
              <h2 class="signal-platform-heading">
                <span class="min-w-0 truncate">{{ providerLabel(item.platform) }}</span>
                <VendorPlatformBadge :platform="item.platform" />
              </h2>
              <ChannelMonitorV3Card
                :row="item.row"
                :user-rate-multiplier="getUserRateMultiplier(item.row.group_id)"
                :signals="groupSignals[item.row.group_id ?? 0] ?? null"
                :subscribed="isGroupSubscribed(item.row.group_id)"
                :watch-pending="isGroupWatchPending(item.row.group_id)"
                :watch-disabled="watchSubscriptionsState !== 'ready'"
                :timeline-length="timelineLength"
                :anchor-bucket-start="timelineAnchorBucketStart"
                :bucket-seconds="matrix?.coverage.bucket_seconds"
                @toggle-watch="toggleGroupWatch"
              />
            </div>
          </div>
        </section>
      </div>
      <VendorStatusDrawer :open="vendorDrawerOpen" @close="vendorDrawerOpen = false" />
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, provide, ref, watch } from 'vue'
import './channel-signal.css'
import { useI18n } from 'vue-i18n'
import AppLayout from '@/components/layout/AppLayout.vue'
import UserPageHeader from '@/components/user/UserPageHeader.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import Select, { type SelectOption, type SelectValue } from '@/components/common/Select.vue'
import { useAppStore } from '@/stores/app'
import { extractApiErrorMessage } from '@/utils/apiError'
import * as api from '@/api/channelMonitorV2'
import { groupWatchAPI } from '@/api/groupWatch'
import userGroupsAPI from '@/api/groups'
import type { MonitorFilter, MonitorMatrixResponse, MonitorRange, MonitorSnapshot } from '@/api/channelMonitorV2'
import type { Group } from '@/types'
import ChannelMonitorV3Card from '@/components/user/monitor/ChannelMonitorV3Card.vue'
import ChannelMonitorRefreshCountdown from '@/components/user/monitor/ChannelMonitorRefreshCountdown.vue'
import { CHANNEL_MONITOR_COUNTDOWN_KEY } from '@/components/user/monitor/channelMonitorCountdown'
import VendorStatusBanner from '@/components/user/monitor/VendorStatusBanner.vue'
import VendorStatusDrawer from '@/components/user/monitor/VendorStatusDrawer.vue'
import VendorPlatformBadge from '@/components/user/monitor/VendorPlatformBadge.vue'
import { useChannelMonitorFormat } from '@/composables/useChannelMonitorFormat'
import { useDelayedLoading } from '@/composables/useDelayedLoading'
import { useVendorStatus } from '@/composables/useVendorStatus'
import {
  getViewCache,
  getViewCacheGeneration,
  isViewCacheGenerationCurrent,
  setViewCache,
} from '@/utils/viewCache'
import { formatMonitorPercent, metricHasCacheSamples } from '@/features/channel-monitor-v2/monitorFormat'
import {
  buildChannelStatusLayout,
  channelStatusLayoutBlockKey,
  isMonitorCardSortMode,
  isMonitorRange,
  sortPlatformSectionRows,
  type MonitorCardSortMode,
} from '@/features/channel-monitor-v2/channelStatusLayout'
import type { GroupSignalSource } from '@/utils/groupRateSignals'

const { t, locale } = useI18n()
const appStore = useAppStore()
const { providerLabel } = useChannelMonitorFormat()
const {
  activeIncidents: vendorActiveIncidents,
  worstIncidentSeverity: vendorWorstSeverity,
  load: loadVendorStatus,
} = useVendorStatus()
const vendorDrawerOpen = ref(false)
const ranges = computed(() => [
  { value: '90m' as MonitorRange, label: t('channelMonitorV3.ranges.90m') },
  { value: '24h' as MonitorRange, label: t('channelMonitorV3.ranges.24h') },
  { value: '7d' as MonitorRange, label: t('channelMonitorV3.ranges.7d') },
  { value: '30d' as MonitorRange, label: t('channelMonitorV3.ranges.30d') },
])
const MONITOR_V3_RANGE_STORAGE_KEY = 'channel-status-v3:range'
const MONITOR_V3_SORT_STORAGE_KEY = 'channel-status-v3:sort'
const GROUPS_AVAILABLE_CACHE_KEY = 'user:groups:available'
const GROUPS_RATES_CACHE_KEY = 'user:groups:rates'
const MONITOR_WATCH_SUBS_CACHE_KEY = 'user:monitor:watchSubs'

function monitorV3CacheKey(range: MonitorRange): string {
  return `user:monitor:v3:${range}`
}

function readStoredRange(): MonitorRange {
  if (typeof window === 'undefined') return '90m'
  try {
    const raw = window.localStorage.getItem(MONITOR_V3_RANGE_STORAGE_KEY)
    return isMonitorRange(raw) ? raw : '90m'
  } catch {
    return '90m'
  }
}

function readStoredSortMode(): MonitorCardSortMode {
  if (typeof window === 'undefined') return 'default'
  try {
    const raw = window.localStorage.getItem(MONITOR_V3_SORT_STORAGE_KEY)
    return isMonitorCardSortMode(raw) ? raw : 'default'
  } catch {
    return 'default'
  }
}

function persistStorageValue(key: string, value: string): void {
  if (typeof window === 'undefined') return
  try {
    window.localStorage.setItem(key, value)
  } catch {
    // Ignore storage quota or private-mode failures.
  }
}

interface CachedMonitorV3 {
  snapshot: MonitorSnapshot
  matrix: MonitorMatrixResponse
}

const initialRange = readStoredRange()
const sortMode = ref<MonitorCardSortMode>(readStoredSortMode())
const sortOptions = computed<SelectOption[]>(() => [
  { value: 'default', label: t('channelMonitorV3.sortOptions.default'), icon: 'i-kubai-arrow-up-down' },
  { value: 'availability_desc', label: t('channelMonitorV3.sortOptions.availability_desc'), icon: 'i-kubai-arrow-up-down' },
  { value: 'ttft_asc', label: t('channelMonitorV3.sortOptions.ttft_asc'), icon: 'i-kubai-arrow-up-down' },
  { value: 'cache_desc', label: t('channelMonitorV3.sortOptions.cache_desc'), icon: 'i-kubai-arrow-up-down' },
])

const cachedMonitor = getViewCache<CachedMonitorV3>(monitorV3CacheKey(initialRange))
const cachedGroups = getViewCache<Group[]>(GROUPS_AVAILABLE_CACHE_KEY)
const cachedRates = getViewCache<Record<number, number>>(GROUPS_RATES_CACHE_KEY)
const cachedWatchSubs = getViewCache<number[]>(MONITOR_WATCH_SUBS_CACHE_KEY)

const filter = ref<MonitorFilter>({ range: initialRange, platforms: [], groupIds: [], models: [] })
const snapshot = ref<MonitorSnapshot | null>(cachedMonitor?.snapshot ?? null)
const matrix = ref<MonitorMatrixResponse | null>(cachedMonitor?.matrix ?? null)
const hasLoadedOnce = ref(Boolean(cachedMonitor))
const loading = ref(false)
const refreshing = ref(false)
const userGroupRates = ref<Record<number, number>>(
  cachedGroups
    ? Object.fromEntries(cachedGroups.map(group => [group.id, cachedRates?.[group.id] ?? group.rate_multiplier]))
    : {},
)
// Backend-computed display hints per group (recent base rate change, new group).
const groupSignals = ref<Record<number, GroupSignalSource>>(
  cachedGroups ? Object.fromEntries(cachedGroups.map(group => [group.id, group])) : {},
)
const subscribedGroupIds = ref<Set<number>>(new Set(cachedWatchSubs ?? []))
const watchPendingIds = ref<Set<number>>(new Set())
const watchSubscriptionsState = ref<'loading' | 'ready' | 'error'>(cachedWatchSubs ? 'ready' : 'loading')
let watchLoadSeq = 0
const refreshIntervalSeconds = ref(0)
const refreshCountdownSeq = ref(0)
// Single page-level countdown ref driven by ChannelMonitorRefreshCountdown.
// Provided without reading in this view's template so ticks never re-render cards.
provide(CHANNEL_MONITOR_COUNTDOWN_KEY, ref<number | null>(null))
let controller: AbortController | null = null
let refreshTimer: number | null = null

function resolveRowDisplayOrder(row: { display_order?: number }): number {
  return typeof row.display_order === 'number' && Number.isFinite(row.display_order)
    ? row.display_order
    : Number.MAX_SAFE_INTEGER
}

function compareMonitorRows(
  a: { display_order?: number; group_id?: number },
  b: { display_order?: number; group_id?: number },
): number {
  const orderA = resolveRowDisplayOrder(a)
  const orderB = resolveRowDisplayOrder(b)
  if (orderA !== orderB) return orderA - orderB
  return (a.group_id ?? 0) - (b.group_id ?? 0)
}

// platform_group is intentionally used here: the backend scopes it to the
// monitor group_ids selected by the operator, so unrelated groups never appear.
const rows = computed(() => [...(matrix.value?.items ?? [])]
  .filter(row => row.group_id != null && row.group_id > 0)
  .sort(compareMonitorRows))
const showLoadingGrid = useDelayedLoading(loading, {
  delayMs: 180,
  hasData: () => rows.value.length > 0 || hasLoadedOnce.value,
})
const hasExplicitDisplayOrder = computed(() =>
  rows.value.some((row) => typeof row.display_order === 'number' && Number.isFinite(row.display_order)),
)

const platformSections = computed(() => {
  // Always consolidate all groups of the same platform into a single section so
  // mixed-platform display_order / sort_order never splits one vendor (e.g. OPENAI
  // or ANTHROPIC) into duplicate headers. Because `rows` is already sorted by
  // compareMonitorRows, Map insertion order naturally places each platform section
  // at its earliest group's display_order while keeping cards inside each section
  // strictly ordered by display_order.
  const grouped = new Map<string, typeof rows.value>()
  for (const row of rows.value) {
    const platform = row.platform || 'unknown'
    const current = grouped.get(platform) ?? []
    current.push(row)
    grouped.set(platform, current)
  }
  return [...grouped.entries()].map(([platform, sectionRows]) => ({
    platform,
    rows: sortPlatformSectionRows(sectionRows, sortMode.value, compareMonitorRows),
  }))
})
const layoutBlocks = computed(() =>
  buildChannelStatusLayout(platformSections.value, {
    preserveSectionOrder: hasExplicitDisplayOrder.value,
  }),
)
const timelineLength = computed(() => ({ '90m': 18, '24h': 24, '7d': 14, '30d': 30 })[filter.value.range])
const timelineAnchorBucketStart = computed(() => {
  let latest = 0
  for (const row of rows.value) {
    for (const bucket of row.buckets) {
      const start = Date.parse(bucket.bucket_start)
      if (Number.isFinite(start) && start > latest) latest = start
    }
  }
  return latest > 0 ? new Date(latest).toISOString() : undefined
})
const latestSnapshotMetrics = computed(() => {
  const trend = [...(snapshot.value?.trend ?? [])]
    .filter(point => point.bucket_start && point.metrics)
    .sort((a, b) => Date.parse(a.bucket_start) - Date.parse(b.bucket_start))
  return trend.at(-1)?.metrics ?? snapshot.value?.metrics
})
const summarySuccessText = computed(() => {
  const m = latestSnapshotMetrics.value
  if (!m || m.has_samples === false) return '-'
  return formatPercent(1 - (m.error_rate ?? 0))
})
const summaryCacheText = computed(() => {
  const m = latestSnapshotMetrics.value
  if (!m || m.has_samples === false || !metricHasCacheSamples(m)) return '-'
  return formatPercent(m.cache_rate ?? 0)
})

function formatPercent(value: number) { return formatMonitorPercent(value, locale.value || 'zh-CN') }
function formatTime(value?: string) {
  if (!value) return '-'
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return '-'
  return new Intl.DateTimeFormat(locale.value || undefined, { dateStyle: 'short', timeStyle: 'short' }).format(date)
}
function formatCompactTime(value?: string) {
  if (!value) return '-'
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return '-'
  return new Intl.DateTimeFormat(locale.value || undefined, { hour: '2-digit', minute: '2-digit', hour12: false }).format(date)
}
function setRange(value: MonitorRange) {
  persistStorageValue(MONITOR_V3_RANGE_STORAGE_KEY, value)
  filter.value = { ...filter.value, range: value }
}

function setSortMode(value: SelectValue) {
  const next: MonitorCardSortMode = isMonitorCardSortMode(value) ? value : 'default'
  sortMode.value = next
  persistStorageValue(MONITOR_V3_SORT_STORAGE_KEY, next)
}

function getUserRateMultiplier(groupId?: number) {
  if (!groupId) return null
  const value = userGroupRates.value[groupId]
  return typeof value === 'number' && Number.isFinite(value) ? value : null
}

function isGroupSubscribed(groupId?: number): boolean {
  return typeof groupId === 'number' && groupId > 0 && subscribedGroupIds.value.has(groupId)
}

function isGroupWatchPending(groupId?: number): boolean {
  return typeof groupId === 'number' && groupId > 0 && watchPendingIds.value.has(groupId)
}

function resolveGroupName(groupId: number): string {
  const row = rows.value.find(item => item.group_id === groupId)
  return row?.group_name || t('channelMonitorV3.unknownGroup')
}

async function loadWatchSubscriptions() {
  const seq = ++watchLoadSeq
  const cacheGen = getViewCacheGeneration()
  if (watchSubscriptionsState.value !== 'ready') {
    watchSubscriptionsState.value = 'loading'
  }
  try {
    const ids = await groupWatchAPI.listSubscriptions()
    if (seq !== watchLoadSeq || !isViewCacheGenerationCurrent(cacheGen)) return
    setViewCache(MONITOR_WATCH_SUBS_CACHE_KEY, ids, { generation: cacheGen })
    subscribedGroupIds.value = new Set(ids)
    watchSubscriptionsState.value = 'ready'
  } catch (error) {
    if (seq !== watchLoadSeq || !isViewCacheGenerationCurrent(cacheGen)) return
    if (watchSubscriptionsState.value !== 'ready') {
      watchSubscriptionsState.value = 'error'
    }
    console.warn('Failed to load group watch subscriptions', error)
  }
}

async function toggleGroupWatch(groupId: number) {
  if (!groupId || watchSubscriptionsState.value !== 'ready' || watchPendingIds.value.has(groupId)) return
  const cacheGen = getViewCacheGeneration()
  const wasSubscribed = subscribedGroupIds.value.has(groupId)
  const nextSubscribed = !wasSubscribed

  const nextPending = new Set(watchPendingIds.value)
  nextPending.add(groupId)
  watchPendingIds.value = nextPending

  // Optimistic toggle so the bell animation and brand tint respond on frame 1.
  const optimistic = new Set(subscribedGroupIds.value)
  if (nextSubscribed) optimistic.add(groupId)
  else optimistic.delete(groupId)
  subscribedGroupIds.value = optimistic

  try {
    if (nextSubscribed) {
      await groupWatchAPI.subscribe(groupId)
    } else {
      await groupWatchAPI.unsubscribe(groupId)
    }
    if (!isViewCacheGenerationCurrent(cacheGen)) return
    if (nextSubscribed) {
      appStore.showSuccess(t('channelMonitorV3.watchSubscribedToast', { name: resolveGroupName(groupId) }))
    } else {
      appStore.showSuccess(t('channelMonitorV3.watchUnsubscribedToast', { name: resolveGroupName(groupId) }))
    }
    setViewCache(MONITOR_WATCH_SUBS_CACHE_KEY, [...subscribedGroupIds.value], { generation: cacheGen })
  } catch (error) {
    if (!isViewCacheGenerationCurrent(cacheGen)) return
    const reverted = new Set(subscribedGroupIds.value)
    if (wasSubscribed) reverted.add(groupId)
    else reverted.delete(groupId)
    subscribedGroupIds.value = reverted
    appStore.showError(extractApiErrorMessage(error, t('channelMonitorV3.watchToggleFailed')))
  } finally {
    const cleared = new Set(watchPendingIds.value)
    cleared.delete(groupId)
    watchPendingIds.value = cleared
  }
}

async function loadUserGroupRates() {
  const cacheGen = getViewCacheGeneration()
  try {
    const [groups, customRates] = await Promise.all([
      userGroupsAPI.getAvailable(),
      userGroupsAPI.getUserGroupRates(),
    ])
    if (!isViewCacheGenerationCurrent(cacheGen)) return
    const typedGroups = groups as Group[]
    setViewCache(GROUPS_AVAILABLE_CACHE_KEY, typedGroups, { generation: cacheGen })
    setViewCache(GROUPS_RATES_CACHE_KEY, customRates, { generation: cacheGen })
    userGroupRates.value = Object.fromEntries(
      typedGroups.map(group => [group.id, customRates[group.id] ?? group.rate_multiplier]),
    )
    // The backend already withholds the base rate change for groups where this user pays a personal rate.
    groupSignals.value = Object.fromEntries(typedGroups.map(group => [group.id, group]))
  } catch (error) {
    // Monitoring remains usable when the optional pricing endpoint is unavailable.
    console.warn('Failed to load channel monitor group rates', error)
  }
}

async function reload(silent = true) {
  if (!silent && watchSubscriptionsState.value === 'error') {
    void loadWatchSubscriptions()
  }
  controller?.abort()
  const request = new AbortController()
  controller = request
  const cacheGen = getViewCacheGeneration()
  const requestedRange = filter.value.range
  refreshing.value = true
  if (!silent) loading.value = true
  try {
    const [nextSnapshot, nextMatrix] = await Promise.all([
      api.getSnapshot(filter.value, false, request.signal),
      api.getMatrix(filter.value, 'platform_group', false, request.signal),
    ])
    if (request.signal.aborted || controller !== request || !isViewCacheGenerationCurrent(cacheGen)) return
    snapshot.value = nextSnapshot
    matrix.value = nextMatrix
    hasLoadedOnce.value = true
    setViewCache(
      monitorV3CacheKey(requestedRange),
      { snapshot: nextSnapshot, matrix: nextMatrix },
      { generation: cacheGen },
    )
    scheduleRefresh(nextSnapshot.coverage.bootstrap?.active ? 10 : nextSnapshot.config.refresh_interval_seconds)
  } catch (error) {
    const e = error as { name?: string; code?: string }
    if (e.name !== 'AbortError' && e.code !== 'ERR_CANCELED') appStore.showError(extractApiErrorMessage(error, t('channelMonitorV3.loadFailed')))
  } finally {
    if (controller === request) { loading.value = false; refreshing.value = false }
  }
}

function scheduleRefresh(seconds: number) {
  const interval = Math.max(10, seconds)
  refreshIntervalSeconds.value = interval
  refreshCountdownSeq.value += 1
  if (refreshTimer) window.clearInterval(refreshTimer)
  refreshTimer = window.setInterval(() => {
    if (!loading.value && !refreshing.value && !document.hidden) void reload(true)
  }, interval * 1000)
}

function handleVisibilityChange() {
  if (document.hidden) return
  if (!loading.value && !refreshing.value) {
    refreshCountdownSeq.value += 1
    void reload(true)
  }
}

watch(() => filter.value.range, () => void reload(false))
onMounted(() => {
  document.addEventListener('visibilitychange', handleVisibilityChange)
  void loadVendorStatus()
  void loadUserGroupRates()
  void loadWatchSubscriptions()
  void reload(Boolean(cachedMonitor))
})
onBeforeUnmount(() => {
  document.removeEventListener('visibilitychange', handleVisibilityChange)
  controller?.abort()
  if (refreshTimer) window.clearInterval(refreshTimer)
})
</script>
