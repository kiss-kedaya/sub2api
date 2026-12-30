<template>
  <div class="w-full min-w-0">
    <div v-if="hasPoints" class="relative w-full" :class="heightClass">
      <Chart
        :key="chartKey"
        type="bar"
        :data="(chartData as unknown as ChartData)"
        :options="(chartOptions as unknown as ChartOptions)"
        :aria-label="ariaLabel"
      />
    </div>
    <div
      v-else
      class="flex flex-col items-center justify-center gap-1.5 rounded-xl border border-dashed border-default px-4 py-8 text-center"
      :class="emptyHeightClass"
    >
      <UIcon name="i-kubai-chart-line" class="size-5 text-dimmed" aria-hidden="true" />
      <p class="text-sm text-muted">{{ emptyText }}</p>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import {
  BarController,
  BarElement,
  CategoryScale,
  Chart as ChartJS,
  Filler,
  Legend,
  LineController,
  LineElement,
  LinearScale,
  PointElement,
  Tooltip,
  type ChartData,
  type ChartOptions,
  type TooltipItem,
} from 'chart.js'
import { Chart } from 'vue-chartjs'
import {
  chartTooltipStyle,
  createCompactTimeTickCallback,
  makeAreaGradient,
  solidPointLegendLabels,
  useChartTheme,
} from '@/components/charts/chartTheme'
import { formatUpstreamMoney } from '@/composables/useUpstreamChannelsWorkspace'
import type { UpstreamMonitorPoint, UpstreamTrendPoint } from '@/api/admin/upstreamMonitor'

ChartJS.register(
  CategoryScale,
  LinearScale,
  PointElement,
  LineElement,
  BarElement,
  LineController,
  BarController,
  Filler,
  Tooltip,
  Legend
)

const props = withDefaults(defineProps<{
  mode?: 'trend' | 'history'
  trendPoints?: UpstreamTrendPoint[]
  historyPoints?: UpstreamMonitorPoint[]
  unit?: string
  isZh?: boolean
  heightClass?: string
  emptyText?: string
  ariaLabel?: string
}>(), {
  mode: 'trend',
  trendPoints: () => [],
  historyPoints: () => [],
  unit: 'USD',
  isZh: true,
  heightClass: 'h-64 max-sm:h-52',
  emptyText: '',
  ariaLabel: '',
})

const theme = useChartTheme()

const hasPoints = computed(() =>
  props.mode === 'history' ? props.historyPoints.length > 0 : props.trendPoints.length > 0
)

const emptyHeightClass = computed(() =>
  props.mode === 'history' ? 'min-h-40' : 'min-h-52'
)

// Keep key stable across light/dark switches so themeSwitchNoReplay repaints smoothly without remount flicker.
const chartKey = computed(() => `${props.mode}-${props.unit}`)

function formatHistoryTimestamp(sampledAt: string): string {
  const d = new Date(sampledAt)
  if (!Number.isFinite(d.getTime())) return sampledAt
  const yyyy = d.getFullYear()
  const mm = String(d.getMonth() + 1).padStart(2, '0')
  const dd = String(d.getDate()).padStart(2, '0')
  const hh = String(d.getHours()).padStart(2, '0')
  const min = String(d.getMinutes()).padStart(2, '0')
  return `${yyyy}-${mm}-${dd} ${hh}:${min}`
}

const rawLabels = computed<string[]>(() => {
  if (props.mode === 'history') {
    return props.historyPoints.map((p) => formatHistoryTimestamp(p.sampled_at))
  }
  return props.trendPoints.map((p) => p.day)
})

function compactMoney(value: number, unit: string): string {
  const abs = Math.abs(value)
  const symbol = unit.toUpperCase() === 'CNY' || unit.toUpperCase() === 'RMB' ? '¥' : unit.toUpperCase() === 'USD' ? '$' : ''
  if (abs >= 1_000_000) return `${symbol}${(value / 1_000_000).toFixed(1)}M`
  if (abs >= 10_000) return `${symbol}${(value / 1_000).toFixed(1)}k`
  if (abs >= 1_000) return `${symbol}${(value / 1_000).toFixed(2)}k`
  return `${symbol}${value.toFixed(abs >= 100 ? 0 : abs >= 10 ? 1 : 2)}`
}

const chartData = computed<ChartData<'bar' | 'line'>>(() => {
  const c = theme.value
  const balanceColor = c.primary
  const spendColor = c.cacheCreation

  if (props.mode === 'history') {
    const points = props.historyPoints
    const singlePoint = points.length <= 2
    return {
      labels: rawLabels.value,
      datasets: [
        {
          type: 'line',
          label: props.isZh ? '余额' : 'Balance',
          data: points.map(p => p.balance),
          borderColor: balanceColor,
          backgroundColor: makeAreaGradient(balanceColor, 0.16, 0.04) as unknown as string,
          borderWidth: 2,
          fill: true,
          tension: 0.35,
          cubicInterpolationMode: 'monotone' as const,
          pointRadius: singlePoint ? 3.5 : 0,
          pointHoverRadius: 4.5,
          pointHitRadius: 12,
          pointBackgroundColor: balanceColor,
          pointHoverBackgroundColor: balanceColor,
          pointBorderColor: c.surface,
          pointHoverBorderColor: c.surface,
          pointHoverBorderWidth: 2,
        },
      ],
    }
  }

  const points = props.trendPoints
  const singlePoint = points.length <= 2
  return {
    labels: rawLabels.value,
    datasets: [
      {
        type: 'bar',
        label: props.isZh ? '当日估算消费' : 'Est. spend',
        yAxisID: 'y1',
        data: points.map(p => p.spend),
        backgroundColor: `${spendColor}7a`,
        hoverBackgroundColor: `${spendColor}cc`,
        borderColor: spendColor,
        borderWidth: 0,
        borderRadius: { topLeft: 4, topRight: 4, bottomLeft: 0, bottomRight: 0 },
        borderSkipped: 'bottom',
        maxBarThickness: 18,
        categoryPercentage: 0.72,
        barPercentage: 0.78,
        order: 2,
      },
      {
        type: 'line',
        label: props.isZh ? '余额收盘' : 'Balance close',
        yAxisID: 'y',
        data: points.map(p => p.balance_close ?? null),
        borderColor: balanceColor,
        backgroundColor: makeAreaGradient(balanceColor, 0.16, 0.04) as unknown as string,
        borderWidth: 2,
        fill: true,
        spanGaps: true,
        tension: 0.35,
        cubicInterpolationMode: 'monotone' as const,
        pointRadius: singlePoint ? 3.5 : 0,
        pointHoverRadius: 4.5,
        pointHitRadius: 12,
        pointBackgroundColor: balanceColor,
        pointHoverBackgroundColor: balanceColor,
        pointBorderColor: c.surface,
        pointHoverBorderColor: c.surface,
        pointHoverBorderWidth: 2,
        order: 1,
      },
    ],
  }
})

const chartOptions = computed<ChartOptions<'bar' | 'line'>>(() => {
  const c = theme.value
  const unit = props.unit || 'USD'
  const isHistory = props.mode === 'history'
  const labels = rawLabels.value

  return {
    responsive: true,
    maintainAspectRatio: false,
    animation: false as const,
    interaction: {
      mode: 'index',
      intersect: false,
    },
    plugins: {
      legend: {
        display: !isHistory,
        position: 'top',
        align: 'end',
        labels: solidPointLegendLabels(c),
      },
      tooltip: {
        ...chartTooltipStyle(c),
        callbacks: {
          title(items: TooltipItem<'bar' | 'line'>[]) {
            if (!items.length) return ''
            const idx = items[0].dataIndex
            if (isHistory) {
              const raw = props.historyPoints[idx]?.sampled_at
              return raw ? new Date(raw).toLocaleString() : String(items[0].label ?? '')
            }
            const pt = props.trendPoints[idx]
            return pt ? pt.day : String(items[0].label ?? '')
          },
          label(ctx: TooltipItem<'bar' | 'line'>) {
            const val = ctx.parsed.y
            if (typeof val !== 'number' || !Number.isFinite(val)) return `${ctx.dataset.label}: —`
            return ` ${ctx.dataset.label}: ${formatUpstreamMoney(val, unit)}`
          },
          afterBody(items: TooltipItem<'bar' | 'line'>[]) {
            if (isHistory || !items.length) return []
            const pt = props.trendPoints[items[0].dataIndex]
            if (!pt) return []
            return [props.isZh ? `采样账号数: ${pt.accounts}` : `Sampled accounts: ${pt.accounts}`]
          },
        },
      },
    },
    scales: {
      x: {
        grid: { display: false },
        border: { display: false },
        ticks: {
          color: c.text,
          maxRotation: 0,
          minRotation: 0,
          autoSkip: true,
          autoSkipPadding: 14,
          maxTicksLimit: 8,
          padding: 6,
          font: { size: 11 },
          callback: createCompactTimeTickCallback(labels, { preserveDates: true }),
        },
      },
      y: {
        type: 'linear',
        position: 'left',
        beginAtZero: false,
        grace: '12%',
        border: { display: false },
        grid: {
          color: c.grid,
          drawTicks: false,
        },
        ticks: {
          color: c.text,
          padding: 8,
          font: { size: 11 },
          maxTicksLimit: 5,
          callback(value: string | number) {
            return compactMoney(Number(value), unit)
          },
        },
      },
      ...(isHistory
        ? {}
        : {
            y1: {
              type: 'linear' as const,
              position: 'right' as const,
              beginAtZero: true,
              border: { display: false },
              grid: { drawOnChartArea: false },
              ticks: {
                color: c.text,
                padding: 8,
                font: { size: 11 },
                maxTicksLimit: 4,
                callback(value: string | number) {
                  return compactMoney(Number(value), unit)
                },
              },
            },
          }),
    },
  }
})
</script>
