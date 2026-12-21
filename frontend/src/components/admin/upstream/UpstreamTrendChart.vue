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
      <UIcon name="i-lucide-chart-line" class="size-5 text-dimmed" aria-hidden="true" />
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
  type ScriptableContext,
  type TooltipItem,
} from 'chart.js'
import { Chart } from 'vue-chartjs'
import { chartTooltipStyle, useChartTheme } from '@/components/charts/chartTheme'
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

const chartKey = computed(() =>
  `${props.mode}-${props.unit}-${props.mode === 'history' ? props.historyPoints.length : props.trendPoints.length}-${theme.value.primary}-${theme.value.text}`
)

function compactMoney(value: number, unit: string): string {
  const abs = Math.abs(value)
  const symbol = unit.toUpperCase() === 'CNY' || unit.toUpperCase() === 'RMB' ? '¥' : unit.toUpperCase() === 'USD' ? '$' : ''
  if (abs >= 1_000_000) return `${symbol}${(value / 1_000_000).toFixed(1)}M`
  if (abs >= 10_000) return `${symbol}${(value / 1_000).toFixed(1)}k`
  if (abs >= 1_000) return `${symbol}${(value / 1_000).toFixed(2)}k`
  return `${symbol}${value.toFixed(abs >= 100 ? 0 : abs >= 10 ? 1 : 2)}`
}

function makeGradient(hex: string) {
  const cache = new WeakMap<object, CanvasGradient>()
  return (context: ScriptableContext<'line'>) => {
    const chart = context.chart
    const area = chart?.chartArea
    const ctx = chart?.ctx
    if (!area || !ctx) return `${hex}1a`
    const key = area as unknown as object
    let gradient = cache.get(key)
    if (!gradient) {
      gradient = ctx.createLinearGradient(0, area.top, 0, area.bottom)
      gradient.addColorStop(0, `${hex}38`)
      gradient.addColorStop(0.75, `${hex}12`)
      gradient.addColorStop(1, `${hex}00`)
      cache.set(key, gradient)
    }
    return gradient
  }
}

const chartData = computed<ChartData<'bar' | 'line'>>(() => {
  const c = theme.value
  const balanceColor = c.primary
  const spendColor = c.cacheCreation

  if (props.mode === 'history') {
    const points = props.historyPoints
    const singlePoint = points.length <= 2
    return {
      labels: points.map(p => {
        const d = new Date(p.sampled_at)
        if (!Number.isFinite(d.getTime())) return p.sampled_at
        const mm = String(d.getMonth() + 1).padStart(2, '0')
        const dd = String(d.getDate()).padStart(2, '0')
        const hh = String(d.getHours()).padStart(2, '0')
        const min = String(d.getMinutes()).padStart(2, '0')
        return `${mm}-${dd} ${hh}:${min}`
      }),
      datasets: [
        {
          type: 'line',
          label: props.isZh ? '余额' : 'Balance',
          data: points.map(p => p.balance),
          borderColor: balanceColor,
          backgroundColor: makeGradient(balanceColor) as unknown as string,
          borderWidth: 2,
          fill: true,
          tension: 0.28,
          pointRadius: singlePoint ? 4 : 0,
          pointHoverRadius: 5,
          pointBackgroundColor: balanceColor,
          pointBorderColor: c.surface,
          pointBorderWidth: 2,
        },
      ],
    }
  }

  const points = props.trendPoints
  const singlePoint = points.length <= 2
  return {
    labels: points.map(p => p.day.slice(5)),
    datasets: [
      {
        type: 'bar',
        label: props.isZh ? '当日估算消费' : 'Est. spend',
        yAxisID: 'y1',
        data: points.map(p => p.spend),
        backgroundColor: `${spendColor}66`,
        hoverBackgroundColor: `${spendColor}99`,
        borderColor: `${spendColor}aa`,
        borderWidth: 0,
        borderRadius: 4,
        borderSkipped: 'bottom',
        maxBarThickness: 22,
        order: 2,
      },
      {
        type: 'line',
        label: props.isZh ? '余额收盘' : 'Balance close',
        yAxisID: 'y',
        data: points.map(p => p.balance_close ?? null),
        borderColor: balanceColor,
        backgroundColor: makeGradient(balanceColor) as unknown as string,
        borderWidth: 2.25,
        fill: true,
        spanGaps: true,
        tension: 0.3,
        pointRadius: singlePoint ? 4 : 0,
        pointHoverRadius: 5,
        pointBackgroundColor: balanceColor,
        pointBorderColor: c.surface,
        pointBorderWidth: 2,
        order: 1,
      },
    ],
  }
})

const chartOptions = computed<ChartOptions<'bar' | 'line'>>(() => {
  const c = theme.value
  const unit = props.unit || 'USD'
  const isHistory = props.mode === 'history'

  return {
    responsive: true,
    maintainAspectRatio: false,
    animation: { duration: 220 },
    interaction: {
      mode: 'index',
      intersect: false,
    },
    plugins: {
      legend: {
        display: !isHistory,
        position: 'bottom',
        align: 'start',
        labels: {
          color: c.text,
          boxWidth: 10,
          boxHeight: 10,
          usePointStyle: true,
          pointStyle: 'circle',
          padding: 14,
          font: { size: 12 },
        },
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
          autoSkipPadding: 14,
          font: { size: 11 },
        },
      },
      y: {
        type: 'linear',
        position: 'left',
        beginAtZero: false,
        grace: '12%',
        border: { display: false, dash: [4, 4] },
        grid: {
          color: c.grid,
          tickLength: 0,
        },
        ticks: {
          color: c.text,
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
              grid: { display: false },
              ticks: {
                color: c.text,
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
