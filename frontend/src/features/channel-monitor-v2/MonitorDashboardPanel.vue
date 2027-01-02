<template>
  <div class="signal-channel-page signal-channel-v2 space-y-6" :class="embedded ? '' : 'pb-12'">
    <UserPageHeader v-if="showHeader" flush :title="t('channelMonitorV2.title')">
      <template #description>
        <span class="inline-flex flex-wrap items-center gap-2">
          <span class="size-2 shrink-0 rounded-full" :class="loading || refreshing ? 'bg-(--ui-text-dimmed)' : 'bg-emerald-500'"></span>
          <span v-if="refreshing" class="inline-flex items-center gap-1 text-highlighted">
            <LoadingSpinner size="sm" />
            {{ t('channelMonitorV2.updating') }}
          </span>
          <span v-else-if="snapshot?.coverage.data_through">
            {{ t('channelMonitorV2.updatedTo', { time: formatTime(snapshot.coverage.data_through) }) }}
          </span>
          <span v-else class="text-dimmed">{{ t('common.loading') }}</span>
          <UBadge v-if="snapshot && !snapshot.coverage.coverage_complete && !bootstrapActive" color="warning" variant="subtle">
            {{ t('channelMonitorV2.partialCoverage') }}
          </UBadge>
          <UBadge v-if="bootstrapActive" color="primary" variant="subtle" class="tabular-nums">
            {{ t('channelMonitorV2.bootstrap.progress', { percent: bootstrapPercent }) }}
          </UBadge>
        </span>
      </template>
      <template #actions>
        <UButton
          color="neutral"
          variant="outline"
          icon="i-kubai-rotate-cw"
          :ui="{ leadingIcon: loading ? 'animate-spin motion-reduce:animate-none' : '' }"
          :disabled="loading"
          :title="t('common.refresh')"
          :aria-label="t('common.refresh')"
          @click="reload(false)"
        />
      </template>
    </UserPageHeader>

    <div v-else class="flex flex-wrap items-center justify-between gap-2">
      <span class="inline-flex flex-wrap items-center gap-2 text-sm text-muted">
        <span class="size-2 shrink-0 rounded-full" :class="loading || refreshing ? 'bg-(--ui-text-dimmed)' : 'bg-emerald-500'"></span>
        <span v-if="refreshing" class="inline-flex items-center gap-1 text-highlighted">
          <LoadingSpinner size="sm" />
          {{ t('channelMonitorV2.updating') }}
        </span>
        <span v-else-if="snapshot?.coverage.data_through">
          {{ t('channelMonitorV2.updatedTo', { time: formatTime(snapshot.coverage.data_through) }) }}
        </span>
        <span v-else class="text-dimmed">{{ t('common.loading') }}</span>
        <UBadge v-if="snapshot && !snapshot.coverage.coverage_complete && !bootstrapActive" color="warning" variant="subtle">
          {{ t('channelMonitorV2.partialCoverage') }}
        </UBadge>
        <UBadge v-if="bootstrapActive" color="primary" variant="subtle" class="tabular-nums">
          {{ t('channelMonitorV2.bootstrap.progress', { percent: bootstrapPercent }) }}
        </UBadge>
      </span>
      <UButton
        color="neutral"
        variant="outline"
        icon="i-kubai-rotate-cw"
        :ui="{ leadingIcon: loading ? 'animate-spin motion-reduce:animate-none' : '' }"
        :disabled="loading"
        :title="t('common.refresh')"
        :aria-label="t('common.refresh')"
        @click="reload(false)"
      />
    </div>

    <div
      v-if="showNoGroupsEmptyState"
      data-testid="monitor-empty-no-groups"
      class="rounded-xl bg-default p-6 ring ring-default"
    >
      <EmptyState
        :title="emptyNoGroupsTitle || t('channelMonitorV2.empty.title')"
        :description="emptyNoGroupsDescription || t('channelMonitorV2.empty.description')"
        :action-text="emptyNoGroupsActionLabel"
        @action="emit('empty-action')"
      />
    </div>

    <template v-else>
      <section
        class="signal-channel-toolbar overflow-hidden rounded-lg bg-default shadow-(--app-shadow-card) ring ring-default"
        :class="embedded ? 'relative z-10' : 'relative z-20 sm:sticky sm:top-0'"
      >
        <!-- First-upgrade silent backfill: show until 30d product window is covered -->
        <div
          v-if="bootstrapActive"
          class="border-b border-primary/20 bg-primary/8 px-5 py-3 sm:px-6"
          role="status"
          aria-live="polite"
        >
          <div class="flex flex-wrap items-start justify-between gap-3">
            <div class="min-w-0 flex-1">
              <p class="text-sm font-semibold text-highlighted">
                {{ t('channelMonitorV2.bootstrap.title') }}
              </p>
              <p class="mt-0.5 text-xs text-muted">
                {{ t('channelMonitorV2.bootstrap.description') }}
              </p>
            </div>
            <span class="shrink-0 text-xs font-medium tabular-nums text-primary">
              {{ t('channelMonitorV2.bootstrap.progress', { percent: bootstrapPercent }) }}
            </span>
          </div>
          <div
            class="mt-2.5 h-1.5 overflow-hidden rounded-full bg-primary/20"
            role="progressbar"
            :aria-valuenow="bootstrapPercent"
            aria-valuemin="0"
            aria-valuemax="100"
            :aria-label="t('channelMonitorV2.bootstrap.working')"
          >
            <div
              class="h-full w-full origin-left rounded-full bg-primary transition-transform duration-[240ms] ease-[var(--ease-out)] motion-reduce:transition-none"
              :style="{ transform: `scaleX(${bootstrapPercent / 100})` }"
            />
          </div>
        </div>

        <!-- Single compact toolbar row: range · filters · view controls -->
        <div class="monitor-toolbar flex flex-wrap items-center gap-1.5 px-4 py-3 sm:gap-2 sm:px-5">
          <div
            class="channel-range-switch shrink-0 rounded-lg"
            role="group"
            :aria-label="t('channelMonitorV2.timeRange')"
          >
            <button
              v-for="option in ranges"
              :key="option.value"
              type="button"
              :aria-pressed="filter.range === option.value"
              @click="setRange(option.value)"
            >
              {{ option.label }}
            </button>
          </div>

          <span class="mx-0.5 hidden h-5 w-px shrink-0 bg-border sm:block" aria-hidden="true"></span>

          <FilterMultiSelect
            v-model="filter.platforms"
            compact
            :label="t('channelMonitorV2.filters.platform')"
            :all-label="t('channelMonitorV2.filters.allPlatforms')"
            :options="platformOptions"
          />
          <FilterMultiSelect
            v-model="selectedGroupIds"
            compact
            :label="t('channelMonitorV2.filters.group')"
            :all-label="t('channelMonitorV2.filters.allGroups')"
            :options="groupOptions"
          />
          <FilterMultiSelect
            v-model="filter.models"
            compact
            :label="t('channelMonitorV2.filters.model')"
            :all-label="t('channelMonitorV2.filters.allModels')"
            :options="modelOptions"
          />
          <UButton color="neutral" variant="ghost" size="sm" class="shrink-0" :disabled="!hasDimensionFilter" @click="clearDimensions">
            {{ t('channelMonitorV2.clearFilters') }}
          </UButton>

          <span class="mx-0.5 hidden h-5 w-px shrink-0 bg-border md:block" aria-hidden="true"></span>

          <Select
            v-model="matrixGroupBy"
            :options="matrixGroupOptions"
            :placeholder="t('channelMonitorV2.groupBy.label')"
            class="monitor-toolbar-select w-30 shrink-0 sm:w-34"
          />

          <div
            class="channel-range-switch shrink-0 rounded-lg"
            role="group"
            :aria-label="t('channelMonitorV2.trendView.label')"
          >
            <button
              type="button"
              :aria-pressed="trendView === 'pulse'"
              @click="trendView = 'pulse'"
            >
              {{ t('channelMonitorV2.trendView.pulse') }}
            </button>
            <button
              type="button"
              :aria-pressed="trendView === 'line'"
              @click="trendView = 'line'"
            >
              {{ t('channelMonitorV2.trendView.line') }}
            </button>
          </div>

          <div
            v-if="trendView === 'pulse'"
            class="channel-range-switch shrink-0 rounded-lg"
            role="group"
            :aria-label="t('channelMonitorV2.healthMode.label')"
          >
            <button
              v-for="option in healthModeOptions"
              :key="option.value"
              type="button"
              :aria-pressed="healthMode === option.value"
              @click="healthMode = option.value"
            >
              {{ option.label }}
            </button>
          </div>
        </div>
      </section>

      <!-- Overview KPI: success · TTFT · tokens/s(optional) · cache · (+ RPM when throughput visible) -->
      <section
        v-if="snapshot"
        class="signal-channel-metrics grid grid-cols-2 gap-3 rounded-lg sm:grid-cols-3"
        :class="showThroughput ? 'xl:grid-cols-5' : 'xl:grid-cols-4'"
        :aria-label="t('channelMonitorV2.summaryAria')"
      >
        <MetricCell
          class="signal-metric-cell"
          :label="t('channelMonitorV2.metrics.successRate')"
          :value="successRateDisplay(snapshot.metrics)"
          :detail="t('channelMonitorV2.metrics.errorRateValue', { value: errorRateDisplay(snapshot.metrics) })"
          :state="snapshot.metrics.has_samples === false ? 'unknown' : snapshot.health.error_rate"
        />
        <MetricCell
          class="signal-metric-cell"
          :label="t('channelMonitorV2.metrics.ttftP50')"
          :value="formatMs(snapshot.metrics.ttft.p50_ms)"
          :detail="latencyKpiSecondary(snapshot.metrics.ttft)"
          :title="latencyDetail(snapshot.metrics.ttft)"
          :state="ttftCellState(snapshot.health.ttft, snapshot.metrics.ttft)"
        />
        <MetricCell
          v-if="showThroughput"
          class="signal-metric-cell"
          :label="t('channelMonitorV2.metrics.tps')"
          :value="formatTps(snapshot.metrics.tpm)"
          :detail="t('channelMonitorV2.metrics.tpsDetail')"
          :title="exactTps(snapshot.metrics.tpm)"
        />
        <MetricCell
          class="signal-metric-cell"
          :label="t('channelMonitorV2.metrics.cacheRate')"
          :value="cacheRateDisplay(snapshot.metrics)"
          :detail="t('channelMonitorV2.metrics.cacheDetail')"
          :state="metricHasCacheSamples(snapshot.metrics) ? (snapshot.health.cache || snapshot.health.overall) : 'unknown'"
        />
        <MetricCell
          v-if="showThroughput"
          class="signal-metric-cell"
          :label="t('channelMonitorV2.metrics.rpm')"
          :value="formatRate(snapshot.metrics.rpm)"
          :detail="t('channelMonitorV2.metrics.rpmDetail')"
          :title="exactRate(snapshot.metrics.rpm)"
        />
      </section>
      <section
        v-else-if="showMetricsSkeleton"
        class="signal-channel-metrics grid grid-cols-2 gap-3 rounded-lg sm:grid-cols-3"
        :class="showThroughput ? 'xl:grid-cols-5' : 'xl:grid-cols-4'"
        aria-hidden="true"
      >
        <div
          v-for="i in (showThroughput ? 5 : 4)"
          :key="i"
          class="h-24 animate-pulse rounded-lg bg-elevated motion-reduce:animate-none"
        />
      </section>
      <div
        v-else-if="loading"
        class="min-h-24"
        aria-hidden="true"
      />

      <div class="relative min-h-[320px]">
        <MonitorTrendChart
          v-if="trendView === 'line'"
          class="signal-monitor-surface"
          :trend="snapshot?.trend || []"
          :coverage="snapshot?.coverage || null"
          :loading="loading && !snapshot"
        />
        <RelayPulseMatrix
          v-else-if="matrix"
          class="signal-monitor-surface"
          :rows="matrixRows"
          :coverage="matrix.coverage"
          :health-mode="healthMode"
          :show-throughput="showThroughput"
        />
        <div
          v-else-if="loading"
          class="card signal-monitor-surface flex min-h-[320px] items-center justify-center text-sm text-dimmed"
        >
          <span class="animate-pulse motion-reduce:animate-none">{{ t('common.loading') }}</span>
        </div>
      </div>

      <section class="card signal-channel-ledger flex min-h-0 flex-col overflow-hidden">
        <div class="border-b border-default px-4 py-3 sm:px-5">
          <nav class="channel-range-switch max-w-full overflow-x-auto rounded-lg" role="tablist" :aria-label="t('channelMonitorV2.tabs.aria')">
            <button
              v-for="item in tabs"
              :key="item.value"
              type="button"
              role="tab"
              :aria-selected="activeTab === item.value"
              @click="activeTab = item.value"
            >
              {{ item.label }}
            </button>
          </nav>
        </div>
        <div class="min-h-0 max-h-[min(52dvh,520px)] overflow-auto p-4 sm:p-5">
          <div v-if="activeTab === 'models'" class="table-container border-0">
            <table class="table monitor-table min-w-[720px]">
              <thead>
                <tr>
                  <th>{{ t('channelMonitorV2.table.platformModel') }}</th>
                  <th class="text-right">{{ t('channelMonitorV2.metrics.successRate') }}</th>
                  <th class="text-right">{{ t('channelMonitorV2.metrics.ttftP50') }}</th>
                  <th v-if="showThroughput" class="text-right">{{ t('channelMonitorV2.metrics.tps') }}</th>
                  <th class="text-right">{{ t('channelMonitorV2.metrics.cacheRate') }}</th>
                  <th v-if="showThroughput" class="text-right">{{ t('channelMonitorV2.metrics.rpm') }}</th>
                </tr>
              </thead>
              <tbody>
                <tr
                  v-for="row in modelRows"
                  :key="`${row.platform}:${row.model}`"
                  class="cursor-pointer"
                  tabindex="0"
                  @click="drillModel(row)"
                  @keydown.enter="drillModel(row)"
                  @keydown.space.prevent="drillModel(row)"
                >
                  <td>
                    <div class="flex items-center gap-2">
                      <span :class="statusDot(row.health)" aria-hidden="true"></span>
                      <div class="min-w-0">
                        <span class="block text-xs text-muted">{{ row.platform }}</span>
                        <strong class="font-semibold wrap-anywhere text-highlighted">
                          {{ row.model === '__other__' ? t('channelMonitorV2.otherModels') : row.model }}
                        </strong>
                      </div>
                    </div>
                  </td>
                  <td class="text-right tabular-nums">
                    <span class="block">{{ successRateDisplay(row.metrics) }}</span>
                    <small class="text-xs text-dimmed">{{ t('channelMonitorV2.metrics.errorRateValue', { value: errorRateDisplay(row.metrics) }) }}</small>
                  </td>
                  <td class="text-right tabular-nums">
                    <span class="block">{{ formatMs(row.metrics.ttft.p50_ms) }}</span>
                    <small class="text-xs text-dimmed">{{ latencyDetail(row.metrics.ttft) }}</small>
                  </td>
                  <td v-if="showThroughput" class="text-right tabular-nums" :title="exactTps(row.metrics.tpm)">{{ formatTps(row.metrics.tpm) }}</td>
                  <td class="text-right tabular-nums">{{ cacheRateDisplay(row.metrics) }}</td>
                  <td v-if="showThroughput" class="text-right tabular-nums">{{ formatRate(row.metrics.rpm) }}</td>
                </tr>
              </tbody>
            </table>
          </div>

          <div v-else-if="activeTab === 'errors'" class="space-y-3">
            <div
              v-for="row in errorRows"
              :key="row.category"
              class="rounded-lg bg-muted p-4 text-sm ring ring-default dark:bg-elevated/50"
              :class="row.ignored ? 'opacity-60' : ''"
            >
              <button
                type="button"
                class="grid w-full grid-cols-[minmax(100px,200px)_1fr_auto_auto] items-center gap-3 text-left"
                :aria-expanded="expandedErrors.has(row.category)"
                @click="toggleError(row.category)"
              >
                <span class="flex min-w-0 items-center gap-1.5 truncate text-highlighted">
                  <span class="truncate">{{ errorLabel(row.category) }}</span>
                  <span v-if="row.ignored" class="badge badge-gray shrink-0 px-1.5! py-0! text-[10px]">{{ t('channelMonitorV2.ignored') }}</span>
                </span>
                <span class="h-2 overflow-hidden rounded-full bg-elevated">
                  <i
                    class="block h-full rounded-full"
                    :class="row.ignored ? 'bg-(--ui-text-dimmed)' : 'bg-linear-to-r/srgb from-red-400 to-red-500'"
                    :style="{ width: `${Number.isFinite(row.rate) ? Math.max(2, Math.min(100, row.rate * 100)) : 0}%` }"
                  ></i>
                </span>
                <small
                  class="w-14 text-right text-xs tabular-nums"
                  :class="row.ignored ? 'text-dimmed' : 'text-muted'"
                >{{ formatPercent(row.rate) }}</small>
                <Icon name="chevronDown" size="sm" :class="['text-dimmed transition-transform duration-150 ease-[var(--ease-out)] motion-reduce:transition-none', expandedErrors.has(row.category) ? 'rotate-180' : '']" />
              </button>
              <div v-if="expandedErrors.has(row.category)" class="mt-3 space-y-2 border-t border-default pt-3">
                <template v-if="showErrorDetails && (row.details || []).length">
                  <div
                    v-for="(detail, index) in row.details || []"
                    :key="`${row.category}:${index}:${detail.message}`"
                    class="rounded-lg bg-default px-3 py-2 text-xs text-muted ring ring-inset ring-default"
                  >
                    <div class="mb-1 flex flex-wrap items-center gap-2">
                      <span class="badge badge-gray px-1.5! py-0! text-[10px]">{{ detail.platform || '-' }}</span>
                      <span class="truncate font-medium">{{ detail.model || '-' }}</span>
                      <span v-if="detail.status_code" class="tabular-nums text-dimmed">{{ t('channelMonitorV2.errorDetail.http', { code: detail.status_code }) }}</span>
                      <span v-if="detail.upstream_status_code" class="tabular-nums text-dimmed">{{ t('channelMonitorV2.errorDetail.upstream', { code: detail.upstream_status_code }) }}</span>
                      <span class="ml-auto tabular-nums text-dimmed">×{{ detail.count }}</span>
                    </div>
                    <p class="wrap-anywhere leading-relaxed">{{ detail.message || detail.error_type || t('channelMonitorV2.errorDetail.noMessage') }}</p>
                  </div>
                </template>
                <p v-else class="text-xs text-dimmed">{{ t('channelMonitorV2.errorDetail.empty') }}</p>
              </div>
            </div>
          </div>

          <div v-else class="table-container border-0">
            <table class="table monitor-table min-w-[640px]">
              <thead>
                <tr>
                  <th class="w-16">{{ t('channelMonitorV2.table.rank') }}</th>
                  <th>{{ t('channelMonitorV2.table.user') }}</th>
                  <th class="text-right">{{ t('channelMonitorV2.metrics.successRate') }}</th>
                  <th class="text-right">{{ t('channelMonitorV2.metrics.ttftP50') }}</th>
                  <th v-if="showThroughput" class="text-right">{{ t('channelMonitorV2.metrics.tps') }}</th>
                  <th class="text-right">{{ t('channelMonitorV2.metrics.cacheRate') }}</th>
                  <th v-if="showThroughput" class="text-right">{{ t('channelMonitorV2.metrics.rpm') }}</th>
                </tr>
              </thead>
              <tbody>
                <tr
                  v-for="row in userRows"
                  :key="row.user_id || row.display_label"
                  :class="row.is_self
                    ? 'bg-primary/10 ring-1 ring-inset ring-primary/25'
                    : ''"
                >
                  <td><MonitorRankBadge :rank="row.rank" /></td>
                  <td>
                    <strong
                      class="font-semibold wrap-anywhere"
                      :class="row.is_self ? 'text-primary' : 'text-highlighted'"
                    >
                      {{ row.display_label }}
                      <span
                        v-if="row.is_self"
                        class="badge badge-primary ml-2 px-1.5! py-0! text-[10px]"
                      >{{ t('channelMonitorV2.currentUser') }}</span>
                    </strong>
                  </td>
                  <td class="text-right tabular-nums">
                    <span class="block">{{ successRateDisplay(row.metrics) }}</span>
                    <small class="text-xs text-dimmed">{{ t('channelMonitorV2.metrics.errorRateValue', { value: errorRateDisplay(row.metrics) }) }}</small>
                  </td>
                  <td class="text-right tabular-nums">
                    <span class="block">{{ formatMs(row.metrics.ttft.p50_ms) }}</span>
                    <small class="text-xs text-dimmed">{{ latencyDetail(row.metrics.ttft) }}</small>
                  </td>
                  <td v-if="showThroughput" class="text-right tabular-nums" :title="exactTps(row.metrics.tpm)">{{ formatTps(row.metrics.tpm) }}</td>
                  <td class="text-right tabular-nums">{{ cacheRateDisplay(row.metrics) }}</td>
                  <td v-if="showThroughput" class="text-right tabular-nums">{{ formatRate(row.metrics.rpm) }}</td>
                </tr>
              </tbody>
            </table>
          </div>

          <div v-if="tabLoading" class="empty-state py-10 text-sm text-dimmed">{{ t('common.loading') }}</div>
          <div v-else-if="activeRowsEmpty" class="empty-state py-10">
            <p class="empty-state-title text-base">
              {{
                bootstrapActive
                  ? t('channelMonitorV2.bootstrap.title')
                  : t('channelMonitorV2.empty.title')
              }}
            </p>
            <p class="empty-state-description">
              {{
                bootstrapActive
                  ? t('channelMonitorV2.bootstrap.description')
                  : t('channelMonitorV2.empty.description')
              }}
            </p>
          </div>
        </div>
      </section>
    </template>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import '@/views/user/channel-signal.css'
import { useRoute, useRouter } from 'vue-router'
import UserPageHeader from '@/components/user/UserPageHeader.vue'
import Icon from '@/components/icons/Icon.vue'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import Select from '@/components/common/Select.vue'
import FilterMultiSelect from '@/features/channel-monitor-v2/FilterMultiSelect.vue'
import MetricCell from '@/features/channel-monitor-v2/MetricCell.vue'
import MonitorRankBadge from '@/features/channel-monitor-v2/MonitorRankBadge.vue'
import MonitorTrendChart from '@/features/channel-monitor-v2/MonitorTrendChart.vue'
import RelayPulseMatrix from '@/features/channel-monitor-v2/RelayPulseMatrix.vue'
import { useAppStore } from '@/stores/app'
import { useDelayedLoading } from '@/composables/useDelayedLoading'
import { extractApiErrorMessage } from '@/utils/apiError'
import * as api from '@/api/channelMonitorV2'
import type {
  HealthState,
  MonitorDimensions,
  MonitorErrorRow,
  MonitorFilter,
  MonitorHealth,
  MonitorMatrixGroupBy,
  MonitorMatrixResponse,
  MonitorMetric,
  MonitorModelRow,
  MonitorRange,
  MonitorScope,
  MonitorSnapshot,
  MonitorUserRow,
} from '@/api/channelMonitorV2'
import {
  formatLatencyKpiSecondary,
  formatLatencyPrivacy,
  formatMonitorMs,
  formatMonitorPercent,
  formatMonitorThroughput,
  formatMonitorTokensPerSecond,
  tokensPerSecondFromTpm,
  healthScoreClass,
  metricHasCacheSamples,
  metricHasSamples,
  monitorErrorCategoryLabel,
  ttftDisplayState,
} from '@/features/channel-monitor-v2/monitorFormat'

type Tab = 'models' | 'errors' | 'users'
type HealthMode = 'overall' | 'success' | 'ttft' | 'cache'
type TrendView = 'pulse' | 'line'

const props = withDefaults(defineProps<{
  scope?: MonitorScope
  showThroughput?: boolean
  showUserRanking?: boolean
  showErrorDetails?: boolean
  syncRouteQuery?: boolean
  showHeader?: boolean
  embedded?: boolean
  emptyNoGroupsTitle?: string
  emptyNoGroupsDescription?: string
  emptyNoGroupsActionLabel?: string
}>(), {
  scope: 'user',
  showThroughput: true,
  showUserRanking: true,
  showErrorDetails: false,
  syncRouteQuery: true,
  showHeader: true,
  embedded: false,
})

const emit = defineEmits<{
  'empty-action': []
}>()

const route = useRoute()
const router = useRouter()
const appStore = useAppStore()
const { t, te, locale } = useI18n()

const ranges = computed(() => [
  { value: '90m' as MonitorRange, label: t('channelMonitorV2.ranges.90m') },
  { value: '24h' as MonitorRange, label: t('channelMonitorV2.ranges.24h') },
  { value: '7d' as MonitorRange, label: t('channelMonitorV2.ranges.7d') },
  { value: '30d' as MonitorRange, label: t('channelMonitorV2.ranges.30d') },
])
const tabs = computed(() => {
  const items: Array<{ value: Tab; label: string }> = [
    { value: 'models', label: t('channelMonitorV2.tabs.models') },
    { value: 'errors', label: t('channelMonitorV2.tabs.errors') },
  ]
  if (props.showUserRanking) {
    items.push({ value: 'users', label: t('channelMonitorV2.tabs.users') })
  }
  return items
})
const matrixGroupOptions = computed(() => [
  { value: 'platform' as MonitorMatrixGroupBy, label: t('channelMonitorV2.groupBy.platform') },
  { value: 'platform_group' as MonitorMatrixGroupBy, label: t('channelMonitorV2.groupBy.platformGroup') },
  { value: 'platform_model' as MonitorMatrixGroupBy, label: t('channelMonitorV2.groupBy.platformModel') },
  { value: 'platform_group_model' as MonitorMatrixGroupBy, label: t('channelMonitorV2.groupBy.platformGroupModel') },
])
const healthModeOptions = computed(() => [
  { value: 'overall' as HealthMode, label: t('channelMonitorV2.healthMode.overall') },
  { value: 'success' as HealthMode, label: t('channelMonitorV2.healthMode.success') },
  { value: 'ttft' as HealthMode, label: t('channelMonitorV2.healthMode.ttft') },
  { value: 'cache' as HealthMode, label: t('channelMonitorV2.healthMode.cache') },
])

const initialQuery = props.syncRouteQuery && route ? route.query : {}

const filter = ref<MonitorFilter>({
  range: parseRange(initialQuery.range),
  platforms: csv(initialQuery.platform),
  groupIds: csv(initialQuery.group).map(Number).filter(Boolean),
  models: csv(initialQuery.model),
})
const activeTab = ref<Tab>(parseTab(initialQuery.tab, props.showUserRanking))
const matrixGroupBy = ref<MonitorMatrixGroupBy>(parseMatrixGroupBy(initialQuery.group_by))
const healthMode = ref<HealthMode>(parseHealthMode(initialQuery.health_mode))
const trendView = ref<TrendView>(parseTrendView(initialQuery.trend_view))
const dimensions = ref<MonitorDimensions>({ platforms: [], groups: [], models: [] })
const dimensionsLoaded = ref(false)
const snapshot = ref<MonitorSnapshot | null>(null)
const matrix = ref<MonitorMatrixResponse | null>(null)
const modelRows = ref<MonitorModelRow[]>([])
const errorRows = ref<MonitorErrorRow[]>([])
const userRows = ref<MonitorUserRow[]>([])
const loading = ref(false)
const showMetricsSkeleton = useDelayedLoading(loading, {
  delayMs: 180,
  hasData: () => snapshot.value !== null,
})
const tabLoading = ref(false)
const refreshing = ref(false)
const expandedErrors = ref(new Set<string>())
let controller: AbortController | null = null
let sequence = 0
let autoRefreshTimer: number | null = null

const hasDimensionFilter = computed(
  () => filter.value.platforms.length + filter.value.groupIds.length + filter.value.models.length > 0,
)
const showNoGroupsEmptyState = computed(
  () =>
    dimensionsLoaded.value &&
    !loading.value &&
    Boolean(props.emptyNoGroupsTitle || props.emptyNoGroupsDescription) &&
    (dimensions.value.groups || []).length === 0 &&
    !hasDimensionFilter.value,
)
const platformOptions = computed(() =>
  (dimensions.value.platforms || []).map((item) => ({
    value: item.value,
    label: item.label,
  })),
)
const selectedPlatforms = computed(() => new Set(filter.value.platforms))
const groupOptions = computed(() =>
  (dimensions.value.groups || [])
    .filter(
      (item) =>
        selectedPlatforms.value.size === 0 ||
        !item.platform ||
        selectedPlatforms.value.has(item.platform),
    )
    .map((item) => ({
      value: String(item.id),
      label: item.platform ? `${item.platform} / ${item.name || `#${item.id}`}` : item.name || `#${item.id}`,
    })),
)
const modelOptions = computed(() =>
  (dimensions.value.models || [])
    .filter(
      (item) =>
        selectedPlatforms.value.size === 0 ||
        !item.platform ||
        selectedPlatforms.value.has(item.platform),
    )
    .map((item) => ({
      value: item.value,
      label:
        item.platform && !item.label.includes(item.platform)
          ? `${item.platform} / ${item.label}`
          : item.label,
    })),
)
const selectedGroupIds = computed({
  get: () => filter.value.groupIds.map(String),
  set: (value: string[]) => {
    filter.value.groupIds = value.map(Number).filter((id) => Number.isInteger(id) && id > 0)
  },
})
watch(
  [groupOptions, modelOptions],
  () => {
    if (groupOptions.value.length > 0) {
      const allowed = new Set(groupOptions.value.map((item) => item.value))
      const next = filter.value.groupIds.filter((id) => allowed.has(String(id)))
      if (next.length !== filter.value.groupIds.length) {
        filter.value.groupIds = next
      }
    }
    if (modelOptions.value.length > 0) {
      const allowed = new Set(modelOptions.value.map((item) => item.value))
      const next = filter.value.models.filter((model) => allowed.has(model))
      if (next.length !== filter.value.models.length) {
        filter.value.models = next
      }
    }
  },
  { flush: 'post' },
)
const activeRowsEmpty = computed(() =>
  activeTab.value === 'models'
    ? modelRows.value.length === 0
    : activeTab.value === 'errors'
      ? errorRows.value.length === 0
      : userRows.value.length === 0,
)
const bootstrapActive = computed(() => Boolean(snapshot.value?.coverage?.bootstrap?.active))
const bootstrapPercent = computed(() => {
  const raw = snapshot.value?.coverage?.bootstrap?.progress_percent
  if (typeof raw !== 'number' || Number.isNaN(raw)) return 0
  return Math.min(100, Math.max(0, Math.round(raw)))
})
const matrixRows = computed(() => {
  const items = matrix.value?.items || []
  if (matrixGroupBy.value === 'platform_group' || matrixGroupBy.value === 'platform_group_model') {
    return items.filter((row) => row.group_id != null && Number(row.group_id) > 0)
  }
  return items
})

function csv(value: unknown) {
  return typeof value === 'string' ? value.split(',').filter(Boolean) : []
}
function parseRange(value: unknown): MonitorRange {
  return ['90m', '24h', '7d', '30d'].includes(String(value)) ? (value as MonitorRange) : '90m'
}
function parseMatrixGroupBy(value: unknown): MonitorMatrixGroupBy {
  const allowed: MonitorMatrixGroupBy[] = [
    'platform',
    'platform_group',
    'platform_model',
    'platform_group_model',
  ]
  return allowed.includes(value as MonitorMatrixGroupBy)
    ? (value as MonitorMatrixGroupBy)
    : 'platform_group'
}
function parseTab(value: unknown, allowUsers: boolean): Tab {
  const allowed: Tab[] = allowUsers ? ['models', 'errors', 'users'] : ['models', 'errors']
  return allowed.includes(value as Tab) ? (value as Tab) : 'models'
}
function parseHealthMode(value: unknown): HealthMode {
  const allowed: HealthMode[] = ['overall', 'success', 'ttft', 'cache']
  return allowed.includes(value as HealthMode) ? (value as HealthMode) : 'overall'
}
function parseTrendView(value: unknown): TrendView {
  return value === 'line' ? 'line' : 'pulse'
}
function syncQuery() {
  if (!props.syncRouteQuery || !router) return
  void router.replace({
    query: {
      range: filter.value.range,
      platform: filter.value.platforms.join(',') || undefined,
      group: filter.value.groupIds.join(',') || undefined,
      model: filter.value.models.join(',') || undefined,
      group_by: matrixGroupBy.value,
      health_mode: healthMode.value,
      trend_view: trendView.value === 'line' ? 'line' : undefined,
      tab: activeTab.value,
    },
  })
}

async function loadDimensions(signal?: AbortSignal, id = sequence) {
  const rangeOnly: MonitorFilter = {
    range: filter.value.range,
    platforms: [],
    groupIds: [],
    models: [],
  }
  const next = await api.getDimensions(rangeOnly, props.scope, signal)
  if (id !== sequence) return
  dimensions.value = next
  dimensionsLoaded.value = true
}

async function loadMetrics(signal?: AbortSignal, id = sequence, silent = false) {
  const [nextSnapshot, nextMatrix] = await Promise.all([
    api.getSnapshot(filter.value, props.scope, signal),
    api.getMatrix(filter.value, matrixGroupBy.value, props.scope, signal),
  ])
  if (id !== sequence) return
  snapshot.value = nextSnapshot
  matrix.value = nextMatrix
  scheduleAutoRefresh()
  await loadTab(signal, id, silent)
}

function isCancelError(error: unknown): boolean {
  const e = error as { name?: string; code?: string } | null
  return e?.name === 'AbortError' || e?.name === 'CanceledError' || e?.code === 'ERR_CANCELED'
}

async function reload(silent = true) {
  controller?.abort()
  const request = new AbortController()
  controller = request
  const id = ++sequence
  refreshing.value = true
  if (!silent) loading.value = true
  try {
    await Promise.all([
      loadDimensions(request.signal, id),
      loadMetrics(request.signal, id, silent),
    ])
  } catch (error) {
    if (!isCancelError(error)) {
      appStore.showError(extractApiErrorMessage(error, t('channelMonitorV2.loadFailed')))
    }
  } finally {
    if (id === sequence) {
      loading.value = false
      tabLoading.value = false
      refreshing.value = false
    }
  }
}

async function reloadMetricsOnly(silent = true) {
  controller?.abort()
  const request = new AbortController()
  controller = request
  const id = ++sequence
  refreshing.value = true
  if (!silent) loading.value = true
  try {
    await loadMetrics(request.signal, id, silent)
  } catch (error) {
    if (!isCancelError(error)) {
      appStore.showError(extractApiErrorMessage(error, t('channelMonitorV2.loadFailed')))
    }
  } finally {
    if (id === sequence) {
      loading.value = false
      tabLoading.value = false
      refreshing.value = false
    }
  }
}

async function loadTab(signal?: AbortSignal, id = sequence, silent = false) {
  if (!silent) tabLoading.value = true
  try {
    if (activeTab.value === 'models') {
      modelRows.value = (await api.getModels(filter.value, props.scope, signal)).items || []
    } else if (activeTab.value === 'errors') {
      errorRows.value = (await api.getErrors(filter.value, props.scope, signal)).items || []
    } else if (props.showUserRanking) {
      userRows.value = (await api.getUsers(filter.value, props.scope, signal)).items || []
    } else {
      userRows.value = []
    }
  } catch (error) {
    if (isCancelError(error)) return
    appStore.showError(extractApiErrorMessage(error, t('channelMonitorV2.detailLoadFailed')))
  } finally {
    if (id === sequence) tabLoading.value = false
  }
}

function setRange(value: MonitorRange) {
  filter.value.range = value
}

function clearDimensions() {
  filter.value = {
    ...filter.value,
    platforms: [],
    groupIds: [],
    models: [],
  }
}

function scheduleAutoRefresh() {
  if (autoRefreshTimer) {
    window.clearInterval(autoRefreshTimer)
    autoRefreshTimer = null
  }
  const seconds = bootstrapActive.value
    ? 10
    : snapshot.value?.config?.refresh_interval_seconds || 300
  autoRefreshTimer = window.setInterval(() => {
    if (!loading.value && !refreshing.value && !document.hidden) {
      void reload(true)
    }
  }, Math.max(bootstrapActive.value ? 10 : 60, seconds) * 1000)
}

function drillModel(row: MonitorModelRow) {
  filter.value.platforms = [row.platform]
  filter.value.models = [row.model]
}

function formatRate(value: number) {
  return formatMonitorThroughput(value)
}

function exactRate(value: number) {
  return Intl.NumberFormat(locale.value || undefined, { maximumFractionDigits: 2 }).format(value || 0)
}

function formatTps(tpm: number | null | undefined) {
  return formatMonitorTokensPerSecond(tpm)
}

function exactTps(tpm: number | null | undefined) {
  return Intl.NumberFormat(locale.value || undefined, { maximumFractionDigits: 3 }).format(
    tokensPerSecondFromTpm(tpm),
  )
}

function formatPercent(value: number) {
  return formatMonitorPercent(value)
}

function formatMs(value: number | null) {
  return formatMonitorMs(value)
}

function ttftCellState(state: HealthState | undefined, metric: { p50_ms: number | null; sample_count?: number }) {
  return ttftDisplayState(state, metric)
}

function latencyDetail(metric: {
  p50_ms: number | null
  p90_ms?: number | null
  p95_ms: number | null
  avg_ms?: number | null
}) {
  return formatLatencyPrivacy(metric.p50_ms, metric.p90_ms, metric.avg_ms, metric.p95_ms)
}

function latencyKpiSecondary(metric: {
  p90_ms?: number | null
  p95_ms: number | null
  avg_ms?: number | null
}) {
  return formatLatencyKpiSecondary(metric.avg_ms, metric.p90_ms, metric.p95_ms)
}

function formatTime(value: string) {
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return '-'
  return new Intl.DateTimeFormat(locale.value || undefined, {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
  }).format(date)
}

function statusDot(health?: MonitorHealth | HealthState) {
  if (!health || typeof health === 'string') {
    return `status-dot health-${health || 'unknown'}`
  }
  const klass =
    health.score != null
      ? healthScoreClass(health, 'overall', 0)
      : `health-${health.overall || 'unknown'}`
  return `status-dot ${klass}`
}

function errorLabel(value: string) {
  const key = `channelMonitorV2.errorCategories.${value}`
  return te(key) ? t(key) : monitorErrorCategoryLabel(value)
}

function successRateDisplay(metrics: MonitorMetric): string {
  if (!metricHasSamples(metrics, { allowHiddenThroughputFallback: !props.showThroughput })) {
    return '-'
  }
  return formatPercent(1 - metrics.error_rate)
}

function errorRateDisplay(metrics: MonitorMetric): string {
  if (!metricHasSamples(metrics, { allowHiddenThroughputFallback: !props.showThroughput })) {
    return '-'
  }
  return formatPercent(metrics.error_rate)
}

function cacheRateDisplay(metrics: MonitorMetric): string {
  if (!metricHasCacheSamples(metrics)) {
    return '-'
  }
  return formatPercent(metrics.cache_rate)
}

function toggleError(category: string) {
  const next = new Set(expandedErrors.value)
  if (next.has(category)) next.delete(category)
  else next.add(category)
  expandedErrors.value = next
}

let lastRange: MonitorRange = filter.value.range
watch(
  filter,
  () => {
    syncQuery()
    const rangeChanged = filter.value.range !== lastRange
    lastRange = filter.value.range
    if (rangeChanged) void reload(true)
    else void reloadMetricsOnly(true)
  },
  { deep: true },
)
watch(matrixGroupBy, () => {
  syncQuery()
  void reloadMetricsOnly(true)
})
watch(healthMode, syncQuery)
watch(trendView, syncQuery)
watch(activeTab, () => {
  syncQuery()
  void loadTab()
})
watch(
  () => props.showUserRanking,
  (allowed) => {
    if (!allowed && activeTab.value === 'users') {
      activeTab.value = 'models'
    }
  },
)
onMounted(() => void reload(false))
onBeforeUnmount(() => {
  controller?.abort()
  if (autoRefreshTimer) window.clearInterval(autoRefreshTimer)
})

defineExpose({
  reload,
})
</script>

<style scoped>
.monitor-table th.text-right {
  text-align: right;
}
.status-dot {
  display: inline-block;
  height: 0.5rem;
  width: 0.5rem;
  flex: none;
  border-radius: 9999px;
}
.health-score10 { background: #16a34a; }
.health-score9  { background: #22c55e; }
.health-score8  { background: #4ade80; }
.health-score7  { background: #a3e635; }
.health-score6  { background: #facc15; }
.health-score5  { background: #fbbf24; }
.health-score4  { background: #f59e0b; }
.health-score3  { background: #f97316; }
.health-score2  { background: #fb7185; }
.health-score1  { background: #f87171; }
.health-score0  { background: rgb(239, 67, 67); }
.health-healthy  { background: #22c55e; }
.health-warning  { background: #f59e0b; }
.health-critical { background: #ef4444; }
.health-unknown  { background: var(--ui-text-dimmed); }
</style>
