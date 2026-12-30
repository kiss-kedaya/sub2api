<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Chart as ChartJS, CategoryScale, Filler, Legend, LineElement, LinearScale, PointElement, Title, Tooltip, type Plugin } from 'chart.js'
import { Line } from 'vue-chartjs'
import type { ChartComponentRef } from 'vue-chartjs'
import type { OpsSystemMetricsTrendPoint } from '@/api/admin/ops'
import type { ChartState } from '../types'
import { formatHistoryLabel, formatMemorySizeMB } from '../utils/opsFormatters'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import { chartTooltipStyle, solidPointLegendLabels, useChartTheme } from '@/components/charts/chartTheme'

ChartJS.register(Title, Tooltip, Legend, LineElement, LinearScale, PointElement, CategoryScale, Filler)

type ViewMode = 'resources' | 'runtime'

interface Props {
  points: OpsSystemMetricsTrendPoint[]
  loading: boolean
  timeRange: string
  fullscreen?: boolean
}

const props = defineProps<Props>()
const { t } = useI18n()

const viewMode = ref<ViewMode>('resources')
const chartRef = ref<ChartComponentRef | null>(null)

watch(
  [() => props.timeRange, viewMode],
  () => {
    setTimeout(() => {
      const chart: any = chartRef.value?.chart
      if (chart && typeof chart.resetZoom === 'function') {
        chart.resetZoom()
      }
    }, 100)
  }
)

const theme = useChartTheme()

const cpuWarnThreshold = 80
const memWarnThreshold = 85
const criticalThreshold = 95

const hasAnySample = computed(() =>
  props.points.some(
    (p) =>
      p.sample_count > 0 ||
      p.cpu_usage_percent != null ||
      p.memory_usage_percent != null ||
      p.goroutine_count != null ||
      p.db_conn_active != null ||
      p.redis_conn_total != null
  )
)

const hasRuntimeSample = computed(() =>
  props.points.some(
    (p) =>
      p.goroutine_count != null ||
      p.db_conn_active != null ||
      p.db_conn_waiting != null ||
      p.redis_conn_total != null ||
      p.concurrency_queue_depth != null
  )
)

const chartData = computed(() => {
  if (!props.points.length || !hasAnySample.value) return null
  const c = theme.value
  const labels = props.points.map((p) => formatHistoryLabel(p.bucket_start, props.timeRange))

  if (viewMode.value === 'runtime') {
    if (!hasRuntimeSample.value) return null
    return {
      labels,
      datasets: [
        {
          label: t('admin.ops.goroutines'),
          data: props.points.map((p) => (p.goroutine_count == null ? null : p.goroutine_count)),
          borderColor: c.primary,
          backgroundColor: `${c.primary}1a`,
          borderWidth: 2,
          fill: true,
          tension: 0.35,
          cubicInterpolationMode: 'monotone' as const,
          spanGaps: false,
          pointRadius: 0,
          pointHoverRadius: 4,
          pointHitRadius: 10,
          yAxisID: 'y'
        },
        {
          label: t('admin.ops.systemMetrics.dbActive'),
          data: props.points.map((p) => (p.db_conn_active == null ? null : p.db_conn_active)),
          borderColor: c.output,
          backgroundColor: 'transparent',
          borderWidth: 2,
          fill: false,
          tension: 0.35,
          cubicInterpolationMode: 'monotone' as const,
          spanGaps: false,
          pointRadius: 0,
          pointHoverRadius: 4,
          pointHitRadius: 10,
          yAxisID: 'y1'
        },
        {
          label: t('admin.ops.systemMetrics.dbWaiting'),
          data: props.points.map((p) => (p.db_conn_waiting == null ? null : p.db_conn_waiting)),
          borderColor: c.danger,
          backgroundColor: 'transparent',
          borderWidth: 2,
          borderDash: [4, 3],
          fill: false,
          tension: 0.35,
          cubicInterpolationMode: 'monotone' as const,
          spanGaps: false,
          pointRadius: 0,
          pointHoverRadius: 4,
          pointHitRadius: 10,
          yAxisID: 'y1'
        },
        {
          label: t('admin.ops.systemMetrics.redisConns'),
          data: props.points.map((p) => (p.redis_conn_total == null ? null : p.redis_conn_total)),
          borderColor: c.cacheCreation,
          backgroundColor: 'transparent',
          borderWidth: 2,
          fill: false,
          tension: 0.35,
          cubicInterpolationMode: 'monotone' as const,
          spanGaps: false,
          pointRadius: 0,
          pointHoverRadius: 4,
          pointHitRadius: 10,
          yAxisID: 'y1'
        },
        {
          label: t('admin.ops.systemMetrics.queueDepth'),
          data: props.points.map((p) => (p.concurrency_queue_depth == null ? null : p.concurrency_queue_depth)),
          borderColor: c.cacheHitRate,
          backgroundColor: 'transparent',
          borderWidth: 2,
          fill: false,
          tension: 0.35,
          cubicInterpolationMode: 'monotone' as const,
          spanGaps: false,
          pointRadius: 0,
          pointHoverRadius: 4,
          pointHitRadius: 10,
          yAxisID: 'y1'
        }
      ]
    }
  }

  return {
    labels,
    datasets: [
      {
        label: t('admin.ops.systemMetrics.cpuUsage'),
        data: props.points.map((p) => (p.cpu_usage_percent == null ? null : p.cpu_usage_percent)),
        borderColor: c.primary,
        backgroundColor: `${c.primary}1c`,
        fill: true,
        tension: 0.35,
        spanGaps: false,
        pointRadius: 0,
        pointHitRadius: 10
      },
      {
        label: t('admin.ops.systemMetrics.memoryUsage'),
        data: props.points.map((p) => (p.memory_usage_percent == null ? null : p.memory_usage_percent)),
        borderColor: c.output,
        backgroundColor: `${c.output}1a`,
        fill: true,
        tension: 0.35,
        spanGaps: false,
        pointRadius: 0,
        pointHitRadius: 10
      }
    ]
  }
})

const state = computed<ChartState>(() => {
  if (chartData.value) return 'ready'
  if (props.loading) return 'loading'
  return 'empty'
})

// Draw subtle warning/critical threshold guide lines on the 0-100% resource view
// without cluttering legend entries or hover tooltips.
const thresholdLinesPlugin: Plugin<'line'> = {
  id: 'opsSystemMetricsThresholdLines',
  afterDatasetsDraw(chart) {
    if (viewMode.value !== 'resources') return
    const yScale = chart.scales?.y
    const area = chart.chartArea
    if (!yScale || !area) return

    const ctx = chart.ctx
    const c = theme.value
    const lines = [
      { value: cpuWarnThreshold, color: `${c.cacheCreation}99` },
      { value: criticalThreshold, color: `${c.danger}99` }
    ]

    ctx.save()
    ctx.setLineDash([4, 4])
    ctx.lineWidth = 1
    for (const line of lines) {
      if (line.value <= 0 || line.value > 100) continue
      const y = yScale.getPixelForValue(line.value)
      if (y < area.top || y > area.bottom) continue
      ctx.strokeStyle = line.color
      ctx.beginPath()
      ctx.moveTo(area.left, y)
      ctx.lineTo(area.right, y)
      ctx.stroke()
    }
    ctx.restore()
  }
}

const chartPlugins = [thresholdLinesPlugin]

const options = computed(() => {
  const c = theme.value
  const isRuntime = viewMode.value === 'runtime'

  return {
    responsive: true,
    maintainAspectRatio: false,
    animation: false as const,
    transitions: { active: { animation: { duration: 0 } } },
    interaction: { intersect: false, mode: 'index' as const },
    plugins: {
      legend: {
        position: 'top' as const,
        align: 'end' as const,
        labels: solidPointLegendLabels(c)
      },
      tooltip: {
        ...chartTooltipStyle(c),
        displayColors: true,
        callbacks: {
          label: (context: any) => {
            const label = context.dataset.label || ''
            if (context.raw == null || !Number.isFinite(context.parsed?.y)) {
              return `${label}: -`
            }
            if (isRuntime) {
              return `${label}: ${Math.round(context.parsed.y)}`
            }
            const pt = props.points[context.dataIndex]
            const valStr = `${context.parsed.y.toFixed(1)}%`
            if (context.datasetIndex === 0) {
              const peak = pt?.cpu_usage_peak_percent
              if (peak != null && peak - context.parsed.y >= 0.5) {
                return `${label}: ${valStr} (${t('admin.ops.systemMetrics.peak')} ${peak.toFixed(1)}%)`
              }
              return `${label}: ${valStr}`
            }
            if (context.datasetIndex === 1) {
              const memDetail =
                pt?.memory_used_mb != null && pt?.memory_total_mb != null
                  ? ` · ${formatMemorySizeMB(pt.memory_used_mb)} / ${formatMemorySizeMB(pt.memory_total_mb)}`
                  : ''
              const peak = pt?.memory_usage_peak_percent
              const peakStr =
                peak != null && peak - context.parsed.y >= 0.5
                  ? ` (${t('admin.ops.systemMetrics.peak')} ${peak.toFixed(1)}%)`
                  : ''
              return `${label}: ${valStr}${memDetail}${peakStr}`
            }
            return `${label}: ${valStr}`
          }
        }
      },
      zoom: {
        pan: { enabled: true, mode: 'x' as const, modifierKey: 'ctrl' as const },
        zoom: { wheel: { enabled: true }, pinch: { enabled: true }, mode: 'x' as const }
      }
    },
    scales: isRuntime
      ? {
          x: {
            type: 'category' as const,
            grid: { display: false },
            ticks: {
              color: c.text,
              font: { size: 10 },
              maxTicksLimit: 8,
              autoSkip: true,
              autoSkipPadding: 10
            }
          },
          y: {
            type: 'linear' as const,
            display: true,
            position: 'left' as const,
            beginAtZero: true,
            grid: { color: c.grid, borderDash: [4, 4] },
            ticks: { color: c.primary, font: { size: 10 }, precision: 0 }
          },
          y1: {
            type: 'linear' as const,
            display: true,
            position: 'right' as const,
            beginAtZero: true,
            grid: { display: false },
            ticks: { color: c.output, font: { size: 10 }, precision: 0 }
          }
        }
      : {
          x: {
            type: 'category' as const,
            grid: { display: false },
            ticks: {
              color: c.text,
              font: { size: 10 },
              maxTicksLimit: 8,
              autoSkip: true,
              autoSkipPadding: 10
            }
          },
          y: {
            type: 'linear' as const,
            display: true,
            position: 'left' as const,
            min: 0,
            max: 100,
            grid: { color: c.grid, borderDash: [4, 4] },
            ticks: {
              color: c.text,
              font: { size: 10 },
              stepSize: 20,
              callback: (v: string | number) => `${v}%`
            }
          }
        }
  }
})

function resetZoom() {
  const chart: any = chartRef.value?.chart
  if (chart && typeof chart.resetZoom === 'function') chart.resetZoom()
}

function downloadChart() {
  const chart: any = chartRef.value?.chart
  if (!chart || typeof chart.toBase64Image !== 'function') return
  const url = chart.toBase64Image('image/png', 1)
  const a = document.createElement('a')
  a.href = url
  a.download = `ops-system-metrics-${viewMode.value}-${new Date().toISOString().slice(0, 19).replace(/[:T]/g, '-')}.png`
  a.click()
}
</script>

<template>
  <div
    id="ops-system-metrics-trend"
    class="flex h-full min-w-0 flex-col rounded-xl bg-default p-6 ring-1 ring-default"
  >
    <div
      data-testid="system-metrics-chart-header"
      class="mb-4 flex shrink-0 flex-col gap-3 sm:flex-row sm:items-center sm:justify-between"
    >
      <div class="flex min-w-0 flex-wrap items-center gap-2">
        <h3 class="flex min-w-0 items-center gap-2 text-sm font-bold text-highlighted">
          <svg class="h-4 w-4 shrink-0 text-primary" fill="none" viewBox="0 0 24 24" stroke="currentColor">
            <path
              stroke-linecap="round"
              stroke-linejoin="round"
              stroke-width="2"
              d="M9 17v-2m3 2v-4m3 4v-6m2 10H7a2 2 0 01-2-2V5a2 2 0 012-2h5.586a1 1 0 01.707.293l5.414 5.414a1 1 0 01.293.707V19a2 2 0 01-2 2z"
            />
          </svg>
          {{ t('admin.ops.systemMetricsTrend') }}
          <HelpTooltip v-if="!props.fullscreen" trigger="auto" :content="t('admin.ops.tooltips.systemMetricsTrend')" />
        </h3>
        <span
          v-if="!props.fullscreen && viewMode === 'resources'"
          class="hidden text-[11px] tabular-nums text-dimmed md:inline"
        >
          {{ t('admin.ops.systemMetrics.thresholdHint', { cpuWarn: cpuWarnThreshold, memWarn: memWarnThreshold, critical: criticalThreshold }) }}
        </span>
      </div>

      <div
        data-testid="system-metrics-chart-toolbar"
        class="flex w-full min-w-0 flex-wrap items-center gap-2 text-xs text-muted sm:w-auto sm:justify-end"
      >
        <div
          class="inline-flex shrink-0 items-center rounded-lg border border-default bg-muted p-0.5"
          role="tablist"
          :aria-label="t('admin.ops.systemMetricsTrend')"
        >
          <button
            type="button"
            role="tab"
            data-testid="system-metrics-tab-resources"
            :aria-selected="viewMode === 'resources'"
            class="inline-flex min-h-9 sm:min-h-0 items-center rounded-md px-2.5 py-1 text-[11px] font-semibold transition-colors duration-150 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
            :class="viewMode === 'resources' ? 'bg-default text-highlighted shadow-xs' : 'text-muted hover:text-highlighted'"
            @click="viewMode = 'resources'"
          >
            {{ t('admin.ops.systemMetrics.tabResources') }}
          </button>
          <button
            type="button"
            role="tab"
            data-testid="system-metrics-tab-runtime"
            :aria-selected="viewMode === 'runtime'"
            class="inline-flex min-h-9 sm:min-h-0 items-center rounded-md px-2.5 py-1 text-[11px] font-semibold transition-colors duration-150 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
            :class="viewMode === 'runtime' ? 'bg-default text-highlighted shadow-xs' : 'text-muted hover:text-highlighted'"
            @click="viewMode = 'runtime'"
          >
            {{ t('admin.ops.systemMetrics.tabRuntime') }}
          </button>
        </div>

        <template v-if="!props.fullscreen">
          <button
            type="button"
            class="inline-flex min-h-11 sm:min-h-0 shrink-0 items-center rounded-lg border border-default bg-default px-2 py-1 text-[11px] font-semibold text-default transition-colors duration-150 active:scale-[0.97] [@media(hover:hover)_and_(pointer:fine)]:hover:bg-elevated [@media(hover:hover)_and_(pointer:fine)]:hover:text-highlighted disabled:opacity-50 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
            :disabled="state !== 'ready'"
            :title="t('admin.ops.charts.resetZoomHint')"
            @click="resetZoom"
          >
            {{ t('admin.ops.charts.resetZoom') }}
          </button>
          <button
            type="button"
            class="inline-flex min-h-11 sm:min-h-0 shrink-0 items-center rounded-lg border border-default bg-default px-2 py-1 text-[11px] font-semibold text-default transition-colors duration-150 active:scale-[0.97] [@media(hover:hover)_and_(pointer:fine)]:hover:bg-elevated [@media(hover:hover)_and_(pointer:fine)]:hover:text-highlighted disabled:opacity-50 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
            :disabled="state !== 'ready'"
            :title="t('admin.ops.charts.downloadChartHint')"
            @click="downloadChart"
          >
            {{ t('admin.ops.charts.downloadChart') }}
          </button>
        </template>
      </div>
    </div>

    <div class="min-h-0 min-w-0 flex-1">
      <Line
        v-if="state === 'ready' && chartData"
        ref="chartRef"
        :data="chartData"
        :options="options"
        :plugins="chartPlugins"
      />
      <div v-else class="flex h-full items-center justify-center">
        <div v-if="state === 'loading'" class="animate-pulse text-sm text-dimmed motion-reduce:animate-none">
          {{ t('common.loading') }}
        </div>
        <EmptyState v-else :title="t('common.noData')" :description="t('admin.ops.charts.emptySystemMetrics')" />
      </div>
    </div>
  </div>
</template>
