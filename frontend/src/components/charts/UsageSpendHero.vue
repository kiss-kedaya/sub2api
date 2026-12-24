<template>
  <UCard
    data-testid="usage-spend-hero"
    class="usage-spend-hero rounded-2xl shadow-xs dark:shadow-none"
    :ui="{ root: 'overflow-visible rounded-2xl', body: 'p-5 sm:p-6' }"
    :aria-busy="isRefreshing || undefined"
  >
    <div class="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
      <div class="min-w-0">
        <p class="text-xs font-medium text-muted">{{ t('usage.totalCost') }}</p>
        <p
          data-testid="usage-hero-total-cost"
          class="mt-1 text-2xl font-bold tracking-tight text-highlighted tabular-nums sm:text-[30px] sm:leading-9"
        >
          <span
            v-if="statsPending"
            class="inline-block h-8 w-36 rounded-md bg-elevated align-middle motion-safe:animate-pulse"
            aria-hidden="true"
          />
          <template v-else>${{ formattedTotalCost }}</template>
        </p>
        <p v-if="dateRangeLabel" class="mt-1 text-xs text-dimmed tabular-nums">
          {{ dateRangeLabel }}
        </p>
      </div>
      <div v-if="$slots.controls" class="min-w-0 sm:shrink-0">
        <slot name="controls" />
      </div>
    </div>

    <div
      class="mt-5 grid grid-cols-1 gap-4 transition-opacity lg:grid-cols-[minmax(0,1fr)_220px] xl:grid-cols-[minmax(0,1fr)_248px]"
      :class="{ 'opacity-70': isRefreshing }"
    >
      <div class="min-w-0">
        <div v-if="trendLoading && trendData.length === 0" class="flex h-52 items-center justify-center sm:h-56">
          <LoadingSpinner />
        </div>
        <div v-else-if="hasTrendBars && chartData" class="h-52 w-full sm:h-56">
          <Bar :data="chartData" :options="barOptions" />
        </div>
        <div
          v-else
          class="flex h-52 items-center justify-center rounded-lg border border-dashed border-default bg-elevated/40 text-sm text-muted sm:h-56"
        >
          {{ t('admin.dashboard.noDataAvailable') }}
        </div>
      </div>

      <div class="grid grid-cols-2 gap-3 lg:grid-cols-1 lg:gap-3">
        <div
          data-testid="usage-hero-total-tokens"
          class="flex min-w-0 flex-col justify-between rounded-xl border border-muted/70 bg-muted/40 p-4 dark:bg-elevated/40"
        >
          <div class="min-w-0">
            <p class="truncate text-xs font-medium text-muted">{{ t('usage.totalTokens') }}</p>
            <p
              class="mt-1 truncate text-base font-bold tracking-tight text-highlighted tabular-nums sm:text-xl"
              :title="stats ? (stats.total_tokens || 0).toLocaleString() : undefined"
            >
              <span
                v-if="statsPending"
                class="inline-block h-6 w-24 rounded-sm bg-elevated align-middle motion-safe:animate-pulse"
                aria-hidden="true"
              />
              <template v-else>{{ (stats?.total_tokens || 0).toLocaleString() }}</template>
            </p>
          </div>
          <svg
            class="mt-3 h-9 w-full overflow-visible"
            viewBox="0 0 160 36"
            preserveAspectRatio="none"
            aria-hidden="true"
          >
            <defs>
              <linearGradient :id="tokenGradientId" x1="0" y1="0" x2="0" y2="1">
                <stop offset="0%" :stop-color="tokenSparkColor" stop-opacity="0.05" />
                <stop offset="100%" :stop-color="tokenSparkColor" stop-opacity="0" />
              </linearGradient>
            </defs>
            <path v-if="tokenSparkline.area" :d="tokenSparkline.area" :fill="`url(#${tokenGradientId})`" />
            <path
              :d="tokenSparkline.line"
              fill="none"
              :stroke="tokenSparkColor"
              stroke-width="1.35"
              stroke-linecap="round"
              stroke-linejoin="round"
              vector-effect="non-scaling-stroke"
            />
          </svg>
        </div>

        <div
          data-testid="usage-hero-total-requests"
          class="flex min-w-0 flex-col justify-between rounded-xl border border-muted/70 bg-muted/40 p-4 dark:bg-elevated/40"
        >
          <div class="min-w-0">
            <p class="truncate text-xs font-medium text-muted">{{ t('usage.totalRequests') }}</p>
            <p
              class="mt-1 truncate text-base font-bold tracking-tight text-highlighted tabular-nums sm:text-xl"
              :title="stats ? (stats.total_requests || 0).toLocaleString() : undefined"
            >
              <span
                v-if="statsPending"
                class="inline-block h-6 w-20 rounded-sm bg-elevated align-middle motion-safe:animate-pulse"
                aria-hidden="true"
              />
              <template v-else>{{ (stats?.total_requests || 0).toLocaleString() }}</template>
            </p>
          </div>
          <svg
            class="mt-3 h-9 w-full overflow-visible"
            viewBox="0 0 160 36"
            preserveAspectRatio="none"
            aria-hidden="true"
          >
            <defs>
              <linearGradient :id="requestGradientId" x1="0" y1="0" x2="0" y2="1">
                <stop offset="0%" :stop-color="requestSparkColor" stop-opacity="0.05" />
                <stop offset="100%" :stop-color="requestSparkColor" stop-opacity="0" />
              </linearGradient>
            </defs>
            <path v-if="requestSparkline.area" :d="requestSparkline.area" :fill="`url(#${requestGradientId})`" />
            <path
              :d="requestSparkline.line"
              fill="none"
              :stroke="requestSparkColor"
              stroke-width="1.35"
              stroke-linecap="round"
              stroke-linejoin="round"
              vector-effect="non-scaling-stroke"
            />
          </svg>
        </div>
      </div>
    </div>
  </UCard>
</template>

<script setup lang="ts">
import { computed, useId } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  Chart as ChartJS,
  CategoryScale,
  LinearScale,
  BarElement,
  Title,
  Tooltip,
} from 'chart.js'
import { Bar } from 'vue-chartjs'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
import { chartTooltipStyle, useChartTheme } from './chartTheme'
import type { AdminUsageStatsResponse } from '@/api/admin/usage'
import type { TrendDataPoint, UsageStatsResponse } from '@/types'

ChartJS.register(CategoryScale, LinearScale, BarElement, Title, Tooltip)

const props = withDefaults(defineProps<{
  stats: (AdminUsageStatsResponse | UsageStatsResponse) | null
  trendData: TrendDataPoint[]
  startDate?: string
  endDate?: string
  granularity?: 'day' | 'hour'
  statsLoading?: boolean
  trendLoading?: boolean
  animationDuration?: number
}>(), {
  startDate: '',
  endDate: '',
  granularity: 'hour',
  statsLoading: false,
  trendLoading: false,
})

const { t, locale } = useI18n()
const theme = useChartTheme()
const uid = useId()
const tokenGradientId = computed(() => `usage-hero-tok-${uid}`)
const requestGradientId = computed(() => `usage-hero-req-${uid}`)

const statsPending = computed(() => props.statsLoading && !props.stats)
const isRefreshing = computed(() => (props.statsLoading && !!props.stats) || (props.trendLoading && props.trendData.length > 0))
const hasTrendBars = computed(() => props.trendData.length > 0)

const isDarkTheme = computed(() => {
  void theme.value
  return typeof document !== 'undefined' && document.documentElement.classList.contains('dark')
})

const barColor = computed(() => (isDarkTheme.value ? theme.value.primary : theme.value.tooltipTitle))
const barHoverColor = computed(() => (isDarkTheme.value ? '#93c5fd' : theme.value.primary))
const tokenSparkColor = computed(() => (isDarkTheme.value ? '#f472b6' : '#e11d48'))
const requestSparkColor = computed(() => (isDarkTheme.value ? '#94a3b8' : '#64748b'))

const formatDateLabel = (value: string): string => {
  const trimmed = value.trim()
  if (!trimmed) return ''
  return trimmed.includes('T') ? trimmed.replace('T', ' ').slice(0, 16) : trimmed
}

const dateRangeLabel = computed(() => {
  const start = formatDateLabel(props.startDate)
  const end = formatDateLabel(props.endDate)
  if (!start && !end) return ''
  return start && end ? `${start} — ${end}` : (start || end)
})

const formattedTotalCost = computed(() => {
  const value = Number(props.stats?.total_actual_cost ?? 0)
  const safe = Number.isFinite(value) ? value : 0
  if (safe >= 1000) {
    return safe.toLocaleString(undefined, { minimumFractionDigits: 2, maximumFractionDigits: 2 })
  }
  if (safe >= 1) return safe.toFixed(2)
  if (safe >= 0.01) return safe.toFixed(3)
  return safe.toFixed(4)
})

const formatShortAxisDate = (raw: string): string => {
  const trimmed = raw.trim()
  if (!trimmed) return ''
  if (trimmed.includes('T')) {
    const [datePart, timePart = ''] = trimmed.split('T')
    const md = datePart.length >= 10 ? datePart.slice(5) : datePart
    return props.granularity === 'hour' ? `${md} ${timePart.slice(0, 5)}` : md
  }
  if (trimmed.includes(' ')) {
    const [datePart, timePart = ''] = trimmed.split(' ')
    const md = datePart.length >= 10 ? datePart.slice(5) : datePart
    return props.granularity === 'hour' ? `${md} ${timePart.slice(0, 5)}` : md
  }
  return trimmed.length >= 10 ? trimmed.slice(5) : trimmed
}

const formatCostAxis = (value: number): string => {
  const safe = Number.isFinite(value) ? value : 0
  if (safe >= 1000) return `$${(safe / 1000).toFixed(1)}K`
  if (safe >= 10) return `$${safe.toFixed(0)}`
  return `$${safe.toFixed(2)}`
}

const formatCostExact = (value: number): string => {
  const safe = Number.isFinite(value) ? value : 0
  if (safe >= 1) return `$${safe.toFixed(2)}`
  if (safe >= 0.01) return `$${safe.toFixed(3)}`
  return `$${safe.toFixed(4)}`
}

const formatTokensCompact = (value: number): string => {
  const safe = Number.isFinite(value) ? value : 0
  if (safe >= 1_000_000_000) return `${(safe / 1_000_000_000).toFixed(2)}B`
  if (safe >= 1_000_000) return `${(safe / 1_000_000).toFixed(2)}M`
  if (safe >= 1_000) return `${(safe / 1_000).toFixed(2)}K`
  return safe.toLocaleString()
}

const chartData = computed(() => {
  void locale?.value
  if (!props.trendData.length) return null
  return {
    labels: props.trendData.map((d) => formatShortAxisDate(d.date)),
    datasets: [
      {
        label: t('usage.actualCost'),
        data: props.trendData.map((d) => {
          const val = Number(d.actual_cost ?? 0)
          return Number.isFinite(val) && val > 0 ? val : 0
        }),
        backgroundColor: barColor.value,
        hoverBackgroundColor: barHoverColor.value,
        borderRadius: { topLeft: 4, topRight: 4, bottomLeft: 0, bottomRight: 0 },
        borderSkipped: 'bottom' as const,
        maxBarThickness: 10,
        categoryPercentage: 0.72,
        barPercentage: 0.78,
      },
    ],
  }
})

const barOptions = computed(() => {
  void locale?.value
  const actualLabel = t('usage.actualCost')
  const requestsLabel = t('admin.dashboard.requests')
  const tokensLabel = t('admin.dashboard.tokens')
  return {
    animation: props.animationDuration === undefined ? (false as const) : { duration: props.animationDuration },
    responsive: true,
    maintainAspectRatio: false,
    interaction: {
      mode: 'index' as const,
      intersect: false,
    },
    plugins: {
      legend: { display: false },
      tooltip: {
        ...chartTooltipStyle(theme.value),
        displayColors: false,
        callbacks: {
          title: (items: Array<{ dataIndex?: number }>) => {
            const idx = items[0]?.dataIndex
            return idx !== undefined && props.trendData[idx]
              ? formatDateLabel(props.trendData[idx].date)
              : ''
          },
          label: (context: { dataIndex: number; raw: unknown }) => {
            const point = props.trendData[context.dataIndex]
            const spend = formatCostExact(Number(context.raw ?? 0))
            if (!point) return `${actualLabel}: ${spend}`
            return [
              `${actualLabel}: ${spend}`,
              `${tokensLabel}: ${formatTokensCompact(Number(point.total_tokens ?? 0))}`,
              `${requestsLabel}: ${Number(point.requests ?? 0).toLocaleString()}`,
            ]
          },
        },
      },
    },
    scales: {
      x: {
        grid: { display: false },
        border: { display: true, color: theme.value.tooltipBorder },
        ticks: {
          color: theme.value.text,
          maxRotation: 0,
          autoSkip: true,
          maxTicksLimit: 6,
          padding: 6,
          font: { size: 11 },
        },
      },
      y: {
        beginAtZero: true,
        border: { display: false },
        grid: {
          color: theme.value.grid,
          drawTicks: false,
        },
        ticks: {
          color: theme.value.text,
          maxTicksLimit: 3,
          padding: 8,
          font: { size: 11 },
          callback: (value: string | number) => formatCostAxis(Number(value)),
        },
      },
    },
  }
})

function buildSparklinePaths(values: number[], width = 160, height = 36): { line: string; area: string } {
  const clean = values.map((v) => (Number.isFinite(v) && v >= 0 ? v : 0))
  if (clean.length === 0) {
    const mid = height - 4
    return { line: `M 0 ${mid} L ${width} ${mid}`, area: '' }
  }
  const padTop = 3
  const padBottom = 3
  const usableHeight = height - padTop - padBottom
  const max = Math.max(...clean)
  const min = Math.min(...clean)
  const range = max - min
  const coords = clean.length === 1
    ? [
        { x: 0, y: max > 0 ? padTop + usableHeight * 0.45 : height - padBottom },
        { x: width, y: max > 0 ? padTop + usableHeight * 0.45 : height - padBottom },
      ]
    : clean.map((v, i) => ({
        x: (i / (clean.length - 1)) * width,
        y: range <= 0
          ? (max > 0 ? padTop + usableHeight * 0.45 : height - padBottom)
          : padTop + (1 - (v - min) / range) * usableHeight,
      }))

  const line = coords
    .map((pt, i) => `${i === 0 ? 'M' : 'L'} ${pt.x.toFixed(1)} ${pt.y.toFixed(1)}`)
    .join(' ')
  const area = `${line} L ${width.toFixed(1)} ${height.toFixed(1)} L 0 ${height.toFixed(1)} Z`
  return { line, area }
}

const tokenSparkline = computed(() =>
  buildSparklinePaths(props.trendData.map((d) => Number(d.total_tokens ?? 0))),
)
const requestSparkline = computed(() =>
  buildSparklinePaths(props.trendData.map((d) => Number(d.requests ?? 0))),
)
</script>
