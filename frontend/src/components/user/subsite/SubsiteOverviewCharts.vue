<template>
  <section class="space-y-3" data-testid="subsite-overview-charts" :aria-busy="loading || undefined">
    <div class="flex flex-wrap items-center justify-between gap-2">
      <div class="flex min-w-0 items-center gap-2">
        <h2 class="truncate text-base font-semibold tracking-[-0.015em] text-highlighted">
          {{ t('subsiteAdmin.overview.chartsTitle') }}
        </h2>
        <UBadge
          color="neutral"
          variant="subtle"
          size="xs"
          class="shrink-0 rounded-sm"
          data-testid="subsite-overview-charts-granularity"
        >
          {{ granularity === 'hour' ? t('subsiteAdmin.overview.chartsGranularityHour') : t('subsiteAdmin.overview.chartsGranularityDay') }}
        </UBadge>
      </div>
      <span
        class="text-xs tabular-nums text-muted"
        data-testid="subsite-overview-charts-range"
      >
        {{ rangeLabel }}
      </span>
    </div>

    <div class="grid grid-cols-1 items-stretch gap-4 lg:grid-cols-2">
      <div class="flex min-w-0 flex-col">
        <TokenUsageTrend
          class="h-full"
          :trend-data="trendData"
          :loading="trendLoading"
          :error="trendError"
        />
      </div>
      <div class="flex min-w-0 flex-col">
        <ModelDistributionChart
          v-model:metric="modelMetric"
          class="h-full"
          :model-stats="modelStats"
          :loading="modelsLoading"
          :model-stats-error="modelStatsError"
          :show-account-cost="false"
          :show-source-toggle="false"
          :show-metric-toggle="true"
          :enable-breakdown="false"
        />
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import TokenUsageTrend from '@/components/charts/TokenUsageTrend.vue'
import ModelDistributionChart from '@/components/charts/ModelDistributionChart.vue'
import { subsiteAdminAPI } from '@/api/subsiteAdmin'
import { isStepUpCancelled } from '@/utils/stepUpErrors'
import type { ModelStat, TrendDataPoint } from '@/types'

export type SubsiteOverviewPeriod = 'today' | 'd7' | 'd30'

const props = defineProps<{
  period: SubsiteOverviewPeriod
}>()

const { t } = useI18n()

const trendData = ref<TrendDataPoint[]>([])
const modelStats = ref<ModelStat[]>([])
const modelMetric = ref<'tokens' | 'actual_cost'>('tokens')
const loading = ref(false)
const loadedPeriod = ref<SubsiteOverviewPeriod | null>(null)
// Keep same-period refreshes silent when a chart already has valid data; show loading on initial load,
// period switches, or retries when that chart currently has no data to display.
const trendLoading = computed(
  () => loading.value && (loadedPeriod.value !== props.period || trendData.value.length === 0),
)
const modelsLoading = computed(
  () => loading.value && (loadedPeriod.value !== props.period || modelStats.value.length === 0),
)
const trendError = ref(false)
const modelStatsError = ref(false)
let loadSeq = 0

const browserTimezone = (() => {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || undefined
  } catch {
    return undefined
  }
})()

function formatLocalDate(date: Date): string {
  const year = date.getFullYear()
  const month = String(date.getMonth() + 1).padStart(2, '0')
  const day = String(date.getDate()).padStart(2, '0')
  return `${year}-${month}-${day}`
}

function resolveRange(period: SubsiteOverviewPeriod): {
  startDate: string
  endDate: string
  granularity: 'hour' | 'day'
} {
  const now = new Date()
  const endDate = formatLocalDate(now)
  if (period === 'today') {
    return { startDate: endDate, endDate, granularity: 'hour' }
  }
  const daysBack = period === 'd30' ? 29 : 6
  const start = new Date(now.getFullYear(), now.getMonth(), now.getDate() - daysBack)
  return {
    startDate: formatLocalDate(start),
    endDate,
    granularity: 'day',
  }
}

const activeRange = computed(() => resolveRange(props.period))
const granularity = computed<'hour' | 'day'>(() => activeRange.value.granularity)
const rangeLabel = computed(() => {
  const { startDate, endDate } = activeRange.value
  return startDate === endDate ? endDate : `${startDate} ~ ${endDate}`
})

async function loadCharts(): Promise<void> {
  const seq = ++loadSeq
  const requestedPeriod = props.period
  const { startDate, endDate, granularity: reqGranularity } = resolveRange(requestedPeriod)
  const baseParams = {
    start_date: startDate,
    end_date: endDate,
    timezone: browserTimezone,
  }

  loading.value = true
  trendError.value = false
  modelStatsError.value = false

  try {
    const [trendOutcome, modelsOutcome] = await Promise.allSettled([
      typeof subsiteAdminAPI.getUsageTrend === 'function'
        ? subsiteAdminAPI.getUsageTrend({ ...baseParams, granularity: reqGranularity })
        : Promise.resolve(null),
      typeof subsiteAdminAPI.getUsageModels === 'function'
        ? subsiteAdminAPI.getUsageModels(baseParams)
        : Promise.resolve(null),
    ])

    if (seq !== loadSeq) return

    if (trendOutcome.status === 'fulfilled') {
      trendData.value = Array.isArray(trendOutcome.value?.trend) ? trendOutcome.value.trend : []
      trendError.value = false
    } else if (!isStepUpCancelled(trendOutcome.reason)) {
      trendData.value = []
      trendError.value = true
    }

    if (modelsOutcome.status === 'fulfilled') {
      modelStats.value = Array.isArray(modelsOutcome.value?.models) ? modelsOutcome.value.models : []
      modelStatsError.value = false
    } else if (!isStepUpCancelled(modelsOutcome.reason)) {
      modelStats.value = []
      modelStatsError.value = true
    }
  } finally {
    if (seq === loadSeq) {
      loadedPeriod.value = requestedPeriod
      loading.value = false
    }
  }
}

watch(
  () => props.period,
  () => {
    void loadCharts()
  },
  { immediate: true },
)

defineExpose({
  refresh: loadCharts,
})
</script>
