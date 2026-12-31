<template>
  <div
    class="surface-card flex min-w-0 flex-col gap-4 p-4 sm:p-5"
    data-testid="subsite-profit-trend-card"
  >
    <!-- Header: Title + View Mode Toggle + Period Switcher -->
    <div class="flex flex-col gap-2.5 sm:flex-row sm:flex-wrap sm:items-center sm:justify-between">
      <div class="flex min-w-0 items-center gap-1.5">
        <h2 class="truncate text-base font-semibold text-highlighted">
          {{ t('subsiteAdmin.overview.trendTitle') }}
        </h2>
        <HelpTooltip
          trigger="auto"
          side="bottom"
          :content="t('subsiteAdmin.overview.profitMode.hint')"
          :aria-label="t('subsiteAdmin.overview.trendTitle')"
          width-class="w-72"
        />
      </div>

      <div class="flex flex-wrap items-center gap-2">
        <div
          class="inline-flex max-w-full items-center rounded-lg bg-elevated p-0.5 ring-1 ring-inset ring-default"
          role="group"
          :aria-label="t('subsiteAdmin.overview.profitMode.groupAria')"
          data-testid="profit-trend-mode-toggle"
        >
          <UButton
            type="button"
            size="xs"
            :color="viewMode === 'wallet' ? 'primary' : 'neutral'"
            :variant="viewMode === 'wallet' ? 'solid' : 'ghost'"
            :aria-pressed="viewMode === 'wallet'"
            :label="t('subsiteAdmin.overview.profitMode.wallet')"
            data-testid="profit-mode-wallet"
            @click="viewMode = 'wallet'"
          />
          <UButton
            type="button"
            size="xs"
            :color="viewMode === 'net' ? 'primary' : 'neutral'"
            :variant="viewMode === 'net' ? 'solid' : 'ghost'"
            :aria-pressed="viewMode === 'net'"
            :label="t('subsiteAdmin.overview.profitMode.net')"
            data-testid="profit-mode-net"
            @click="viewMode = 'net'"
          />
        </div>

        <div
          class="inline-flex items-center rounded-lg bg-elevated p-0.5 ring-1 ring-inset ring-default"
          role="group"
          :aria-label="t('subsiteAdmin.overview.trendTitle')"
        >
          <UButton
            v-for="item in periodOptions"
            :key="item.value"
            type="button"
            size="xs"
            :color="period === item.value ? 'primary' : 'neutral'"
            :variant="period === item.value ? 'solid' : 'ghost'"
            :aria-pressed="period === item.value"
            :label="item.label"
            :data-testid="`period-${item.value}`"
            @click="emit('update:period', item.value)"
          />
        </div>
      </div>
    </div>

    <!-- Period Summary KPI Strip -->
    <div class="grid grid-cols-2 gap-3 sm:grid-cols-4">
      <div class="min-w-0 rounded-xl border border-default/80 bg-muted/35 p-3.5 dark:bg-elevated/35">
        <p class="truncate text-xs text-muted">{{ t('subsiteAdmin.overview.metrics.requests') }}</p>
        <p class="mt-1 whitespace-normal break-words text-lg font-semibold tabular-nums text-highlighted">
          {{ activeMetrics.requests.toLocaleString() }}
        </p>
      </div>

      <div class="min-w-0 rounded-xl border border-default/80 bg-muted/35 p-3.5 dark:bg-elevated/35">
        <p class="truncate text-xs text-muted">{{ t('subsiteAdmin.overview.metrics.billed') }}</p>
        <p class="amount amount-negative mt-1 whitespace-normal break-words text-lg">
          {{ formatSubsiteUsd(activeMetrics.billed) }}
        </p>
      </div>

      <div
        class="min-w-0 rounded-xl border border-default/80 bg-muted/35 p-3.5 dark:bg-elevated/35"
        data-testid="profit-trend-kpi-card"
      >
        <p class="truncate text-xs text-muted">
          {{
            viewMode === 'net'
              ? t('subsiteAdmin.overview.metrics.estimatedNetProfit')
              : t('subsiteAdmin.overview.metrics.spread')
          }}
        </p>
        <p
          class="amount mt-1 whitespace-normal break-words text-lg"
          :class="
            isNetUnavailableView
              ? 'text-muted'
              : activeProfitValue < 0
                ? 'amount-reversal'
                : 'amount-positive'
          "
          data-testid="profit-trend-kpi-value"
        >
          {{ isNetUnavailableView ? '—' : formatSubsiteUsd(activeProfitValue, 4) }}
        </p>
        <p
          v-if="isSelfOpCostUnavailable"
          class="mt-1 whitespace-normal break-words text-[11px] leading-tight text-warning"
          data-testid="profit-trend-kpi-unavailable"
        >
          {{ t('subsiteAdmin.overview.profitMode.costUnavailableBadge') }}
        </p>
        <p
          v-else-if="activeMetrics.selfOperatedUpstreamCost > 0"
          class="mt-1 whitespace-normal break-words text-[11px] leading-tight tabular-nums text-muted"
          data-testid="profit-trend-kpi-delta"
        >
          {{
            viewMode === 'net'
              ? t('subsiteAdmin.overview.profitMode.deltaNetSubline', {
                  wallet: formatSubsiteUsd(activeMetrics.spread, 2),
                  cost: formatSubsiteUsd(activeMetrics.selfOperatedUpstreamCost, 2),
                })
              : t('subsiteAdmin.overview.profitMode.deltaWalletSubline', {
                  cost: formatSubsiteUsd(activeMetrics.selfOperatedUpstreamCost, 2),
                  net: formatSubsiteUsd(activeMetrics.estimatedNetProfit, 2),
                })
          }}
        </p>
      </div>

      <div class="min-w-0 rounded-xl border border-default/80 bg-muted/35 p-3.5 dark:bg-elevated/35">
        <p class="truncate text-xs text-muted">{{ t('subsiteAdmin.overview.metrics.recharge') }}</p>
        <p class="mt-1 whitespace-normal break-words text-lg font-semibold tabular-nums text-primary">
          {{ formatSubsiteUsd(activeMetrics.recharge) }}
        </p>
      </div>
    </div>

    <!-- Calm inline unavailable state when self-op cost metrics could not be loaded -->
    <div
      v-if="isNetUnavailableView"
      class="flex flex-col items-start justify-between gap-3 rounded-xl border border-warning/30 bg-warning/5 px-4 py-3.5 sm:flex-row sm:items-center"
      role="status"
      data-testid="profit-trend-cost-unavailable"
    >
      <div class="flex min-w-0 items-start gap-2.5">
        <UIcon name="i-kubai-triangle-alert" class="mt-0.5 size-4 shrink-0 text-warning" aria-hidden="true" />
        <p class="text-xs leading-relaxed text-default">
          {{ t('subsiteAdmin.overview.profitMode.costUnavailableHint') }}
        </p>
      </div>
      <UButton
        type="button"
        size="xs"
        color="neutral"
        variant="outline"
        class="shrink-0"
        :label="t('subsiteAdmin.overview.profitMode.switchToWallet')"
        data-testid="profit-unavailable-switch-wallet"
        @click="viewMode = 'wallet'"
      />
    </div>

    <!-- Interactive 7-Day Trend Bars (Box-Free, Zoom-Stable, ChartTheme Calibrated) -->
    <div v-else-if="recentTrendPoints.length > 0" class="space-y-3">
      <div class="px-1 pb-0.5 pt-1 sm:px-2">
        <!-- Solid-dot series micro-legend harmonized with chartTheme.ts -->
        <div class="mb-2 flex flex-wrap items-center justify-end gap-3 text-[11px] font-medium text-muted">
          <span class="inline-flex items-center gap-1.5">
            <span
              class="size-2 shrink-0 rounded-full"
              :style="{ backgroundColor: positiveBarColor }"
              aria-hidden="true"
            />
            <span>
              {{
                viewMode === 'net'
                  ? t('subsiteAdmin.overview.profitMode.netShort')
                  : t('subsiteAdmin.overview.profitMode.walletShort')
              }}
            </span>
          </span>
          <span v-if="hasNegativeValue" class="inline-flex items-center gap-1.5">
            <span
              class="size-2 shrink-0 rounded-full"
              :style="{ backgroundColor: negativeBarColor }"
              aria-hidden="true"
            />
            <span>&lt; $0</span>
          </span>
        </div>

        <!-- Non-negative standard baseline layout -->
        <div
          v-if="!hasNegativeValue"
          class="relative grid h-44 w-full min-w-0 grid-cols-7 items-end gap-1 sm:gap-2"
          data-testid="profit-trend-bars"
        >
          <!-- Subtle horizontal reference gridlines (no vertical grid clutter) -->
          <div
            class="pointer-events-none absolute inset-x-0 bottom-7 top-6 z-0 flex flex-col justify-between"
            aria-hidden="true"
          >
            <div class="border-t border-default/65" :style="{ borderColor: chartTheme.grid }" />
            <div class="border-t border-default/65" :style="{ borderColor: chartTheme.grid }" />
            <div class="border-t border-default/90" :style="{ borderColor: chartTheme.tooltipBorder }" />
          </div>

          <button
            v-for="point in recentTrendPoints"
            :key="point.date"
            type="button"
            class="profit-bar-col group relative z-10 flex h-full min-w-0 cursor-pointer flex-col items-center justify-end gap-1.5 rounded-lg bg-transparent px-0.5 py-0.5 transition-opacity duration-150 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
            :class="hoveredDate && hoveredDate !== point.date ? 'opacity-45' : 'opacity-100'"
            :aria-pressed="selectedDate === point.date"
            :aria-label="pointTooltip(point)"
            :data-testid="`profit-bar-${point.date}`"
            @mouseenter="hoveredDate = point.date"
            @mouseleave="hoveredDate = null"
            @focus="hoveredDate = point.date"
            @blur="hoveredDate = null"
            @click="togglePinnedDate(point.date)"
          >
            <span
              class="amount h-4 max-w-full truncate text-[9.5px] leading-4 transition-opacity duration-150 sm:text-[11px]"
              :class="[
                pointMetricValue(point) < 0 ? 'amount-reversal' : 'amount-positive',
                selectedDate === point.date
                  ? 'font-semibold opacity-100'
                  : 'font-medium opacity-80 group-hover:opacity-100',
              ]"
            >
              {{ formatSubsiteUsd(pointMetricValue(point)) }}
            </span>
            <div class="flex w-full flex-1 items-end justify-center">
              <div
                class="w-6 rounded-t-[6px] transition-[height,opacity,transform] duration-150 group-hover:opacity-100 sm:w-8"
                :style="{
                  height: `${positiveBarHeight(pointMetricValue(point))}%`,
                  backgroundColor: positiveBarColor,
                  opacity: selectedDate === point.date ? 1 : 0.72,
                }"
              />
            </div>
            <span class="flex h-5 max-w-full flex-col items-center justify-start gap-0.5">
              <span
                class="max-w-full truncate text-[10px] leading-3.5 tabular-nums transition-colors duration-150 sm:text-[11px]"
                :class="
                  selectedDate === point.date
                    ? 'font-semibold text-highlighted'
                    : 'text-muted group-hover:text-default'
                "
              >
                {{ point.date.slice(5) }}
              </span>
              <span
                class="h-0.5 w-4 shrink-0 rounded-full transition-opacity duration-150"
                :style="{
                  backgroundColor: positiveBarColor,
                  opacity: selectedDate === point.date ? 1 : 0,
                }"
                aria-hidden="true"
              />
            </span>
          </button>
        </div>

        <!-- Diverging positive/negative layout when net profit dips below $0 -->
        <div
          v-else
          class="relative grid h-52 w-full min-w-0 grid-cols-7 gap-1 sm:gap-2"
          data-testid="profit-trend-bars-diverging"
        >
          <div
            class="pointer-events-none absolute inset-x-0 bottom-7 top-6 z-0 flex flex-col justify-between"
            aria-hidden="true"
          >
            <div class="border-t border-default/65" :style="{ borderColor: chartTheme.grid }" />
            <div class="border-t border-dashed" :style="{ borderColor: chartTheme.tooltipBorder }" />
            <div class="border-t border-default/65" :style="{ borderColor: chartTheme.grid }" />
          </div>

          <button
            v-for="point in recentTrendPoints"
            :key="point.date"
            type="button"
            class="profit-bar-col group relative z-10 flex h-full min-w-0 cursor-pointer flex-col items-center justify-between gap-1.5 rounded-lg bg-transparent px-0.5 py-0.5 transition-opacity duration-150 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
            :class="hoveredDate && hoveredDate !== point.date ? 'opacity-45' : 'opacity-100'"
            :aria-pressed="selectedDate === point.date"
            :aria-label="pointTooltip(point)"
            :data-testid="`profit-bar-${point.date}`"
            @mouseenter="hoveredDate = point.date"
            @mouseleave="hoveredDate = null"
            @focus="hoveredDate = point.date"
            @blur="hoveredDate = null"
            @click="togglePinnedDate(point.date)"
          >
            <span
              class="amount h-4 max-w-full truncate text-[9.5px] leading-4 transition-opacity duration-150 sm:text-[11px]"
              :class="[
                pointMetricValue(point) < 0 ? 'amount-reversal' : 'amount-positive',
                selectedDate === point.date
                  ? 'font-semibold opacity-100'
                  : 'font-medium opacity-80 group-hover:opacity-100',
              ]"
            >
              {{ formatSubsiteUsd(pointMetricValue(point)) }}
            </span>
            <div class="flex w-full flex-1 flex-col">
              <div class="flex flex-1 items-end justify-center pb-px">
                <div
                  v-if="pointMetricValue(point) >= 0"
                  class="w-6 rounded-t-[6px] transition-[height,opacity] duration-150 group-hover:opacity-100 sm:w-8"
                  :style="{
                    height: `${divergingBarHeight(pointMetricValue(point))}%`,
                    backgroundColor: positiveBarColor,
                    opacity: selectedDate === point.date ? 1 : 0.72,
                  }"
                />
              </div>
              <div class="flex flex-1 items-start justify-center pt-px">
                <div
                  v-if="pointMetricValue(point) < 0"
                  class="w-6 rounded-b-[6px] transition-[height,opacity] duration-150 group-hover:opacity-100 sm:w-8"
                  :style="{
                    height: `${divergingBarHeight(pointMetricValue(point))}%`,
                    backgroundColor: negativeBarColor,
                    opacity: selectedDate === point.date ? 1 : 0.72,
                  }"
                  :data-testid="`profit-bar-negative-${point.date}`"
                />
              </div>
            </div>
            <span class="flex h-5 max-w-full flex-col items-center justify-start gap-0.5">
              <span
                class="max-w-full truncate text-[10px] leading-3.5 tabular-nums transition-colors duration-150 sm:text-[11px]"
                :class="
                  selectedDate === point.date
                    ? 'font-semibold text-highlighted'
                    : 'text-muted group-hover:text-default'
                "
              >
                {{ point.date.slice(5) }}
              </span>
              <span
                class="h-0.5 w-4 shrink-0 rounded-full transition-opacity duration-150"
                :style="{
                  backgroundColor: pointMetricValue(point) < 0 ? negativeBarColor : positiveBarColor,
                  opacity: selectedDate === point.date ? 1 : 0,
                }"
                aria-hidden="true"
              />
            </span>
          </button>
        </div>
      </div>

      <!-- Interactive Breakdown Strip (hover/tap any bar; zero clipping on 390px) -->
      <div
        v-if="inspectedPoint"
        class="flex flex-wrap items-center justify-between gap-x-4 gap-y-2 rounded-xl border border-default/80 bg-elevated/45 px-3.5 py-2.5 text-xs"
        data-testid="profit-trend-breakdown"
      >
        <div class="flex items-center gap-2 font-medium tabular-nums text-highlighted">
          <span
            class="size-2 shrink-0 rounded-full"
            :style="{ backgroundColor: pointMetricValue(inspectedPoint) < 0 ? negativeBarColor : positiveBarColor }"
            aria-hidden="true"
          />
          <span data-testid="profit-breakdown-date">{{ inspectedPoint.date }}</span>
          <span class="text-dimmed">·</span>
          <span class="text-muted">
            {{ t('subsiteAdmin.overview.profitMode.breakdownRequests', { count: (inspectedPoint.requests ?? 0).toLocaleString() }) }}
          </span>
        </div>

        <div class="flex flex-wrap items-center gap-x-3.5 gap-y-1 tabular-nums">
          <span class="inline-flex items-center gap-1 text-muted">
            <span>{{ t('subsiteAdmin.overview.profitMode.walletShort') }}</span>
            <strong class="font-semibold text-highlighted" data-testid="profit-breakdown-wallet">
              {{ formatSubsiteUsd(inspectedPoint.spread_amount, 4) }}
            </strong>
          </span>
          <span class="inline-flex items-center gap-1 text-muted">
            <span>{{ t('subsiteAdmin.overview.profitMode.selfOpCostShort') }}</span>
            <strong
              class="font-semibold"
              :class="isSelfOpCostUnavailable ? 'text-warning' : pointSelfOpCost(inspectedPoint) > 0 ? 'text-warning' : 'text-dimmed'"
              data-testid="profit-breakdown-cost"
            >
              {{ isSelfOpCostUnavailable ? '—' : formatSubsiteUsd(pointSelfOpCost(inspectedPoint), 4) }}
            </strong>
          </span>
          <span class="inline-flex items-center gap-1 text-muted">
            <span>{{ t('subsiteAdmin.overview.profitMode.netShort') }}</span>
            <strong
              class="font-semibold"
              :class="isSelfOpCostUnavailable ? 'text-muted' : pointEstimatedNet(inspectedPoint) < 0 ? 'text-error' : 'text-success'"
              data-testid="profit-breakdown-net"
            >
              {{ isSelfOpCostUnavailable ? '—' : formatSubsiteUsd(pointEstimatedNet(inspectedPoint), 4) }}
            </strong>
          </span>
          <span class="inline-flex items-center gap-1 text-muted">
            <span>{{ t('subsiteAdmin.overview.metrics.billed') }}</span>
            <strong class="font-medium text-default">
              {{ formatSubsiteUsd(inspectedPoint.billed_amount, 2) }}
            </strong>
          </span>
        </div>
      </div>
    </div>

    <EmptyState
      v-else
      icon="i-kubai-chart-bar-increasing"
      :title="t('subsiteAdmin.overview.trendEmpty')"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import EmptyState from '@/components/common/EmptyState.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import { useChartTheme } from '@/components/charts/chartTheme'
import type { SubsiteDailyTrendPoint, SubsiteOverviewStats } from '@/api/subsiteAdmin'
import { formatSubsiteUsd } from '@/utils/subsiteFormat'

export type ProfitTrendPeriod = 'today' | 'd7' | 'd30'
export type ProfitTrendViewMode = 'wallet' | 'net'

const props = defineProps<{
  stats: SubsiteOverviewStats
  dailyTrend?: SubsiteDailyTrendPoint[]
  period: ProfitTrendPeriod
}>()

const emit = defineEmits<{
  (e: 'update:period', value: ProfitTrendPeriod): void
}>()

const { t } = useI18n()
const chartTheme = useChartTheme()

const viewMode = ref<ProfitTrendViewMode>('wallet')
const hoveredDate = ref<string | null>(null)
const pinnedDate = ref<string | null>(null)

const positiveBarColor = computed(() =>
  viewMode.value === 'net' ? chartTheme.value.output : chartTheme.value.primary,
)
const negativeBarColor = computed(() => chartTheme.value.danger)

const periodOptions = computed<Array<{ value: ProfitTrendPeriod; label: string }>>(() => [
  { value: 'today', label: t('subsiteAdmin.overview.periods.today') },
  { value: 'd7', label: t('subsiteAdmin.overview.periods.d7') },
  { value: 'd30', label: t('subsiteAdmin.overview.periods.d30') },
])

function pointSelfOpCost(point: SubsiteDailyTrendPoint): number {
  const value = Number(point.self_operated_upstream_cost ?? 0)
  return Number.isFinite(value) && value > 0 ? value : 0
}

function pointEstimatedNet(point: SubsiteDailyTrendPoint): number {
  if (typeof point.estimated_net_profit === 'number' && Number.isFinite(point.estimated_net_profit)) {
    return point.estimated_net_profit
  }
  return Number(point.spread_amount || 0) - pointSelfOpCost(point)
}

function pointMetricValue(point: SubsiteDailyTrendPoint): number {
  return viewMode.value === 'net' ? pointEstimatedNet(point) : Number(point.spread_amount || 0)
}

const activeMetrics = computed(() => {
  const s = props.stats
  if (props.period === 'today') {
    const spread = Number(s.today_spread ?? 0)
    const cost = Math.max(0, Number(s.today_self_operated_upstream_cost ?? 0))
    const net =
      typeof s.today_estimated_net_profit === 'number' && Number.isFinite(s.today_estimated_net_profit)
        ? s.today_estimated_net_profit
        : spread - cost
    return {
      requests: s.today_requests ?? 0,
      billed: s.today_billed ?? 0,
      spread,
      selfOperatedUpstreamCost: cost,
      estimatedNetProfit: net,
      recharge: s.today_recharge ?? 0,
    }
  }
  if (props.period === 'd30') {
    const spread = Number(s.d30_spread ?? 0)
    const cost = Math.max(0, Number(s.d30_self_operated_upstream_cost ?? 0))
    const net =
      typeof s.d30_estimated_net_profit === 'number' && Number.isFinite(s.d30_estimated_net_profit)
        ? s.d30_estimated_net_profit
        : spread - cost
    return {
      requests: s.d30_requests ?? 0,
      billed: s.d30_billed ?? 0,
      spread,
      selfOperatedUpstreamCost: cost,
      estimatedNetProfit: net,
      recharge: s.d30_recharge ?? 0,
    }
  }
  const spread = Number(s.d7_spread ?? 0)
  const cost = Math.max(0, Number(s.d7_self_operated_upstream_cost ?? 0))
  const net =
    typeof s.d7_estimated_net_profit === 'number' && Number.isFinite(s.d7_estimated_net_profit)
      ? s.d7_estimated_net_profit
      : spread - cost
  return {
    requests: s.d7_requests ?? 0,
    billed: s.d7_billed ?? 0,
    spread,
    selfOperatedUpstreamCost: cost,
    estimatedNetProfit: net,
    recharge: s.d7_recharge ?? 0,
  }
})

const isSelfOpCostUnavailable = computed(
  () => props.stats.self_operated_upstream_cost_available === false,
)

const isNetUnavailableView = computed(
  () => viewMode.value === 'net' && isSelfOpCostUnavailable.value,
)

const activeProfitValue = computed(() =>
  viewMode.value === 'net' ? activeMetrics.value.estimatedNetProfit : activeMetrics.value.spread,
)

const recentTrendPoints = computed(() => (props.dailyTrend ?? []).slice(-7))

const hasNegativeValue = computed(() =>
  recentTrendPoints.value.some((point) => pointMetricValue(point) < 0),
)

const maxAbsMetric = computed(() => {
  const values = recentTrendPoints.value.map((p) => Math.abs(pointMetricValue(p)))
  return Math.max(...values, 0.0001)
})

function positiveBarHeight(value: number): number {
  const ratio = (Math.max(0, value) / maxAbsMetric.value) * 100
  return Math.max(8, Math.min(100, Math.round(ratio)))
}

function divergingBarHeight(value: number): number {
  const ratio = (Math.abs(value) / maxAbsMetric.value) * 100
  return Math.max(12, Math.min(100, Math.round(ratio)))
}

const selectedDate = computed(() => {
  if (hoveredDate.value && recentTrendPoints.value.some((p) => p.date === hoveredDate.value)) {
    return hoveredDate.value
  }
  if (pinnedDate.value && recentTrendPoints.value.some((p) => p.date === pinnedDate.value)) {
    return pinnedDate.value
  }
  return recentTrendPoints.value.at(-1)?.date ?? null
})

const inspectedPoint = computed(() => {
  const target = selectedDate.value
  if (!target) return null
  return recentTrendPoints.value.find((p) => p.date === target) ?? recentTrendPoints.value.at(-1) ?? null
})

function togglePinnedDate(date: string) {
  pinnedDate.value = pinnedDate.value === date ? null : date
}

function pointTooltip(point: SubsiteDailyTrendPoint): string {
  const costText = isSelfOpCostUnavailable.value
    ? t('subsiteAdmin.overview.profitMode.costUnavailableBadge')
    : formatSubsiteUsd(pointSelfOpCost(point), 4)
  const netText = isSelfOpCostUnavailable.value ? '—' : formatSubsiteUsd(pointEstimatedNet(point), 4)
  return `${point.date} | ${t('subsiteAdmin.overview.profitMode.walletShort')}: ${formatSubsiteUsd(point.spread_amount, 4)} | ${t('subsiteAdmin.overview.profitMode.selfOpCostShort')}: ${costText} | ${t('subsiteAdmin.overview.profitMode.netShort')}: ${netText}`
}
</script>
