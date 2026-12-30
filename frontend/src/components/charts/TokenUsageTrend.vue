<template>
  <div v-if="bare" class="w-full">
    <div v-if="loading" class="flex h-48 items-center justify-center">
      <LoadingSpinner />
    </div>
    <div v-else-if="trendData.length > 0 && chartData" class="h-48">
      <Line :data="chartData" :options="lineOptions" />
    </div>
    <div
      v-else
      class="flex h-48 items-center justify-center text-sm text-muted"
      :role="error ? 'alert' : undefined"
    >
      {{ t(error ? 'admin.dashboard.failedToLoad' : 'admin.dashboard.noDataAvailable') }}
    </div>
  </div>
  <UCard
    v-else
    class="rounded-2xl shadow-xs dark:shadow-none"
    :ui="{ root: 'rounded-2xl', header: 'px-5 py-3.5 sm:px-6', body: 'p-5 sm:p-6' }"
  >
    <template #header>
      <h3 :class="['text-xs font-medium text-muted', { uppercase: isEnglishLocale }]">
        {{ t('admin.dashboard.tokenUsageTrend') }}
      </h3>
    </template>
    <div v-if="loading" class="flex h-48 items-center justify-center">
      <LoadingSpinner />
    </div>
    <div v-else-if="trendData.length > 0 && chartData" class="h-48">
      <Line :data="chartData" :options="lineOptions" />
    </div>
    <div
      v-else
      class="flex h-48 items-center justify-center text-sm text-muted"
      :role="error ? 'alert' : undefined"
    >
      {{ t(error ? 'admin.dashboard.failedToLoad' : 'admin.dashboard.noDataAvailable') }}
    </div>
  </UCard>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  Chart as ChartJS,
  CategoryScale,
  LinearScale,
  PointElement,
  LineElement,
  Title,
  Tooltip,
  Legend,
  Filler
} from 'chart.js'
import { Line } from 'vue-chartjs'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
import { calculateCacheHitRate } from '@/utils/formatters'
import {
  chartTooltipStyle,
  createCompactTimeTickCallback,
  makeAreaGradient,
  solidPointLegendLabels,
  useChartTheme
} from './chartTheme'
import type { TrendDataPoint } from '@/types'

ChartJS.register(
  CategoryScale,
  LinearScale,
  PointElement,
  LineElement,
  Title,
  Tooltip,
  Legend,
  Filler
)

const { t, locale } = useI18n()
const isEnglishLocale = computed(() => (locale?.value ?? '').toLowerCase().startsWith('en'))

const props = defineProps<{
  trendData: TrendDataPoint[]
  loading?: boolean
  error?: boolean
  animationDuration?: number
  mode?: 'total' | 'breakdown'
  /** Hex color of the single series in total mode (e.g. the theme primary); default stays text gray. */
  color?: string
  /** Render only the chart body without an outer card or duplicate heading (used inside DashboardChartCard). */
  bare?: boolean
}>()

// Token colours (dark mode and Appearance follow automatically).
const theme = useChartTheme()
const chartColors = computed(() => ({
  text: theme.value.text,
  grid: theme.value.grid,
  input: theme.value.input,
  output: theme.value.output,
  cacheCreation: theme.value.cacheCreation,
  cacheRead: theme.value.cacheRead,
  cacheHitRate: theme.value.cacheHitRate
}))

const totalColor = computed(() => props.color || chartColors.value.text)
const trendLabels = computed(() => props.trendData.map((d) => d.date))

const chartData = computed(() => {
  void locale?.value
  if (!props.trendData?.length) return null
  const singlePoint = props.trendData.length <= 2
  const pointRadius = singlePoint ? 3.5 : 0
  const surface = theme.value.surface

  return {
    labels: trendLabels.value,
    datasets: props.mode === 'total' ? [{
      label: t('dashboard.totalUsage'),
      data: props.trendData.map(d => d.total_tokens),
      borderColor: totalColor.value,
      // 纵向渐变填充：峰顶浓、谷底透明，比平铺低透明度更有深度
      backgroundColor: makeAreaGradient(totalColor.value, 0.18, 0.06),
      borderWidth: 2,
      pointRadius,
      pointHoverRadius: 4.5,
      pointHitRadius: 12,
      pointBackgroundColor: totalColor.value,
      pointHoverBackgroundColor: totalColor.value,
      pointHoverBorderColor: surface,
      pointHoverBorderWidth: 2,
      fill: true,
      tension: 0.35,
      cubicInterpolationMode: 'monotone' as const,
    }] : [
      {
        label: t('usage.legendInput'),
        data: props.trendData.map((d) => d.input_tokens),
        borderColor: chartColors.value.input,
        backgroundColor: makeAreaGradient(chartColors.value.input, 0.14, 0.03),
        borderWidth: 2,
        pointRadius,
        pointHoverRadius: 4,
        pointHitRadius: 12,
        pointBackgroundColor: chartColors.value.input,
        pointHoverBorderColor: surface,
        pointHoverBorderWidth: 2,
        fill: true,
        tension: 0.35,
        cubicInterpolationMode: 'monotone' as const
      },
      {
        label: t('usage.legendOutput'),
        data: props.trendData.map((d) => d.output_tokens),
        borderColor: chartColors.value.output,
        backgroundColor: makeAreaGradient(chartColors.value.output, 0.12, 0.02),
        borderWidth: 2,
        pointRadius,
        pointHoverRadius: 4,
        pointHitRadius: 12,
        pointBackgroundColor: chartColors.value.output,
        pointHoverBorderColor: surface,
        pointHoverBorderWidth: 2,
        fill: true,
        tension: 0.35,
        cubicInterpolationMode: 'monotone' as const
      },
      {
        label: t('usage.legendCacheCreation'),
        data: props.trendData.map((d) => d.cache_creation_tokens),
        borderColor: chartColors.value.cacheCreation,
        backgroundColor: chartColors.value.cacheCreation,
        borderWidth: 2,
        pointRadius,
        pointHoverRadius: 4,
        pointHitRadius: 12,
        pointBackgroundColor: chartColors.value.cacheCreation,
        pointHoverBorderColor: surface,
        pointHoverBorderWidth: 2,
        fill: false,
        tension: 0.35,
        cubicInterpolationMode: 'monotone' as const
      },
      {
        label: t('usage.legendCacheRead'),
        data: props.trendData.map((d) => d.cache_read_tokens),
        borderColor: chartColors.value.cacheRead,
        backgroundColor: chartColors.value.cacheRead,
        borderWidth: 2,
        pointRadius,
        pointHoverRadius: 4,
        pointHitRadius: 12,
        pointBackgroundColor: chartColors.value.cacheRead,
        pointHoverBorderColor: surface,
        pointHoverBorderWidth: 2,
        fill: false,
        tension: 0.35,
        cubicInterpolationMode: 'monotone' as const
      },
      {
        label: t('usage.legendCacheHitRate'),
        data: props.trendData.map((d) => calculateCacheHitRate(d) ?? 0),
        borderColor: chartColors.value.cacheHitRate,
        backgroundColor: chartColors.value.cacheHitRate,
        borderWidth: 1.75,
        borderDash: [5, 4],
        pointRadius,
        pointHoverRadius: 4,
        pointHitRadius: 12,
        pointBackgroundColor: chartColors.value.cacheHitRate,
        pointHoverBorderColor: surface,
        pointHoverBorderWidth: 2,
        fill: false,
        tension: 0.35,
        cubicInterpolationMode: 'monotone' as const,
        yAxisID: 'yPercent'
      }
    ]
  }
})

const lineOptions = computed(() => {
  void locale?.value
  const actualCostLabel = t('usage.actualCost')
  const standardCostLabel = t('usage.standardCost')
  const labels = trendLabels.value
  return {
    animation: props.animationDuration === undefined ? (false as const) : { duration: props.animationDuration },
    responsive: true,
    maintainAspectRatio: false,
    interaction: {
      intersect: false,
      mode: 'index' as const
    },
    plugins: {
      legend: {
        display: props.mode !== 'total',
        position: 'top' as const,
        align: 'end' as const,
        labels: solidPointLegendLabels(theme.value)
      },
      tooltip: {
        ...chartTooltipStyle(theme.value),
        callbacks: {
          title: (tooltipItems: any) => {
            const idx = tooltipItems[0]?.dataIndex
            return idx !== undefined && labels[idx] ? labels[idx] : ''
          },
          label: (context: any) => {
            if (context.dataset.yAxisID === 'yPercent') {
              return `${context.dataset.label}: ${context.raw.toFixed(1)}%`
            }
            return `${context.dataset.label}: ${formatTokens(context.raw)}`
          },
          footer: (tooltipItems: any) => {
            const dataIndex = tooltipItems[0]?.dataIndex
            if (dataIndex !== undefined && props.trendData[dataIndex]) {
              const data = props.trendData[dataIndex]
              return `${actualCostLabel}: $${formatCost(data.actual_cost)} | ${standardCostLabel}: $${formatCost(data.cost)}`
            }
            return ''
          }
        }
      }
    },
    scales: {
      x: {
        border: { display: false },
        grid: {
          display: false
        },
        ticks: {
          color: chartColors.value.text,
          maxRotation: 0,
          minRotation: 0,
          autoSkip: true,
          autoSkipPadding: 14,
          maxTicksLimit: 8,
          padding: 6,
          font: {
            size: 11
          },
          callback: createCompactTimeTickCallback(labels)
        }
      },
      y: {
        beginAtZero: true,
        border: { display: false },
        grid: {
          color: chartColors.value.grid,
          drawTicks: false
        },
        ticks: {
          color: chartColors.value.text,
          maxTicksLimit: 5,
          padding: 8,
          font: {
            size: 11
          },
          callback: (value: string | number) => formatTokens(Number(value))
        }
      },
      yPercent: {
        display: props.mode !== 'total',
        position: 'right' as const,
        min: 0,
        max: 100,
        border: { display: false },
        grid: {
          drawOnChartArea: false
        },
        ticks: {
          color: chartColors.value.cacheHitRate,
          maxTicksLimit: 5,
          padding: 8,
          font: {
            size: 11
          },
          callback: (value: string | number) => `${value}%`
        }
      }
    }
  }
})

const formatTokens = (value: number): string => {
  if (value >= 1_000_000_000) {
    return `${(value / 1_000_000_000).toFixed(2)}B`
  } else if (value >= 1_000_000) {
    return `${(value / 1_000_000).toFixed(2)}M`
  } else if (value >= 1_000) {
    return `${(value / 1_000).toFixed(2)}K`
  }
  return value.toLocaleString()
}

const formatCost = (value: number): string => {
  if (value >= 1000) {
    return (value / 1000).toFixed(2) + 'K'
  } else if (value >= 1) {
    return value.toFixed(2)
  } else if (value >= 0.01) {
    return value.toFixed(3)
  }
  return value.toFixed(4)
}
</script>
