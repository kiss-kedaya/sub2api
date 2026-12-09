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
  <UCard v-else :ui="{ header: 'px-4 py-3 sm:px-5', body: 'p-4 sm:p-5' }">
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
import { chartTooltipStyle, useChartTheme } from './chartTheme'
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

// 纵向渐变：峰顶约 18% 透明度，往下淡出到 2%，谷底透明。宽 1px 足够采样。
// 每种颜色单独缓存：明暗切换只换颜色、不换 chartArea 时也不会沿用旧颜色的渐变。
function makeAreaGradient(color: string) {
  const gradientCache = new WeakMap<object, CanvasGradient>()
  return (context: { chart: { chartArea?: { top: number; bottom: number; left: number; right: number }; canvas: HTMLCanvasElement } }) => {
    const { chartArea, canvas } = context.chart
    if (!chartArea || !canvas) return `${color}0c`
    const key = chartArea as unknown as object
    let gradient = gradientCache.get(key)
    if (!gradient) {
      gradient = canvas.getContext('2d')!.createLinearGradient(0, chartArea.top, 0, chartArea.bottom)
      gradient.addColorStop(0, `${color}2e`)
      gradient.addColorStop(0.72, `${color}14`)
      gradient.addColorStop(1, `${color}00`)
      gradientCache.set(key, gradient)
    }
    return gradient
  }
}

const chartData = computed(() => {
  void locale?.value
  if (!props.trendData?.length) return null

  return {
    labels: props.trendData.map((d) => d.date),
    datasets: props.mode === 'total' ? [{
      label: t('dashboard.totalUsage'),
      data: props.trendData.map(d => d.total_tokens),
      borderColor: totalColor.value,
      // 纵向渐变填充：峰顶浓、谷底透明，比平铺低透明度更有深度
      backgroundColor: makeAreaGradient(totalColor.value),
      borderWidth: 2,
      pointRadius: 2,
      pointHoverRadius: 4,
      pointBackgroundColor: totalColor.value,
      fill: true,
      tension: 0.25,
    }] : [
      {
        label: t('usage.legendInput'),
        data: props.trendData.map((d) => d.input_tokens),
        borderColor: chartColors.value.input,
        backgroundColor: `${chartColors.value.input}20`,
        fill: true,
        tension: 0.3
      },
      {
        label: t('usage.legendOutput'),
        data: props.trendData.map((d) => d.output_tokens),
        borderColor: chartColors.value.output,
        backgroundColor: `${chartColors.value.output}20`,
        fill: true,
        tension: 0.3
      },
      {
        label: t('usage.legendCacheCreation'),
        data: props.trendData.map((d) => d.cache_creation_tokens),
        borderColor: chartColors.value.cacheCreation,
        backgroundColor: `${chartColors.value.cacheCreation}20`,
        fill: true,
        tension: 0.3
      },
      {
        label: t('usage.legendCacheRead'),
        data: props.trendData.map((d) => d.cache_read_tokens),
        borderColor: chartColors.value.cacheRead,
        backgroundColor: `${chartColors.value.cacheRead}20`,
        fill: true,
        tension: 0.3
      },
      {
        label: t('usage.legendCacheHitRate'),
        data: props.trendData.map((d) => calculateCacheHitRate(d) ?? 0),
        borderColor: chartColors.value.cacheHitRate,
        backgroundColor: `${chartColors.value.cacheHitRate}20`,
        borderDash: [5, 5],
        fill: false,
        tension: 0.3,
        yAxisID: 'yPercent'
      }
    ]
  }
})

const lineOptions = computed(() => {
  void locale?.value
  const actualCostLabel = t('usage.actualCost')
  const standardCostLabel = t('usage.standardCost')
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
        labels: {
          color: chartColors.value.text,
          usePointStyle: true,
          pointStyle: 'circle',
          boxWidth: 8,
          boxHeight: 8,
          padding: 15,
          font: {
            size: 11
          }
        }
      },
      tooltip: {
        ...chartTooltipStyle(theme.value),
        callbacks: {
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
          display: props.mode !== 'total',
          color: chartColors.value.grid
        },
        ticks: {
          color: chartColors.value.text,
          font: {
            size: 10
          }
        }
      },
      y: {
        border: { display: false },
        grid: {
          color: chartColors.value.grid
        },
        ticks: {
          color: chartColors.value.text,
          font: {
            size: 10
          },
          callback: (value: string | number) => formatTokens(Number(value))
        }
      },
      yPercent: {
        display: props.mode !== 'total',
        position: 'right' as const,
        min: 0,
        max: 100,
        grid: {
          drawOnChartArea: false
        },
        ticks: {
          color: chartColors.value.cacheHitRate,
          font: {
            size: 10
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
