<template>
  <section
    class="card flex min-h-[360px] flex-col overflow-hidden rounded-3xl! border-0! p-6! shadow-xs ring-1 ring-gray-900/5 dark:bg-dark-800! dark:ring-dark-700"
  >
    <div class="card-header mb-4 flex shrink-0 flex-wrap items-start justify-between gap-3 border-0! p-0!">
      <div class="min-w-0">
        <h2 class="flex items-center gap-2 text-sm font-semibold text-highlighted">
          <span class="inline-flex h-4 w-4 text-primary" aria-hidden="true">
            <Icon name="chart" size="sm" />
          </span>
          {{ t('channelMonitorV2.chart.title') }}
        </h2>
        <p class="mt-0.5 text-xs text-muted">
          {{ t('channelMonitorV2.chart.description') }}
        </p>
      </div>
      <div class="flex w-full min-w-0 flex-wrap items-center justify-end gap-2.5 text-xs text-muted sm:w-auto">
        <span class="inline-flex shrink-0 items-center gap-1.5">
          <span class="size-2 rounded-full" :style="{ backgroundColor: chartTheme.danger }" aria-hidden="true"></span>{{ t('channelMonitorV2.chart.errorLegend') }}
        </span>
        <span class="inline-flex shrink-0 items-center gap-1.5">
          <span class="size-2 rounded-full" :style="{ backgroundColor: chartTheme.output }" aria-hidden="true"></span>{{ t('channelMonitorV2.chart.cacheLegend') }}
        </span>
        <span class="inline-flex shrink-0 items-center gap-1.5">
          <span class="size-2 rounded-full" :style="{ backgroundColor: chartTheme.cacheRead }" aria-hidden="true"></span>{{ t('channelMonitorV2.chart.ttftLegend') }}
        </span>
        <span class="badge badge-gray shrink-0">{{ bucketLabel }}</span>
        <button
          type="button"
          class="inline-flex shrink-0 items-center rounded-lg border border-default bg-default px-2 py-1 text-[11px] font-medium text-toned transition-colors hover:bg-elevated hover:text-highlighted disabled:opacity-45"
          :disabled="!zoomed"
          @click="resetChartZoom"
        >
          {{ t('channelMonitorV2.chart.resetZoom') }}
        </button>
      </div>
    </div>
    <div class="card-body min-h-0 flex-1 p-0!">
      <div v-if="loading" class="flex h-[280px] items-center justify-center sm:h-[300px]">
        <div class="animate-pulse motion-reduce:animate-none text-sm text-dimmed">{{ t('common.loading') }}</div>
      </div>
      <div
        v-else-if="chartData"
        ref="chartRef"
        class="h-[280px] sm:h-[300px]"
        @wheel="onChartWheel"
      >
        <Line :data="chartData" :options="chartOptions" />
      </div>
      <div v-else class="flex h-[280px] items-center justify-center sm:h-[300px]">
        <EmptyState
          :title="t('channelMonitorV2.chart.emptyTitle')"
          :description="t('channelMonitorV2.empty.description')"
        />
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { computed, ref, watch } from 'vue'
import {
  Chart as ChartJS,
  CategoryScale,
  LinearScale,
  PointElement,
  LineElement,
  Title,
  Tooltip,
  Legend,
  Filler,
} from 'chart.js'
import { Line } from 'vue-chartjs'
import EmptyState from '@/components/common/EmptyState.vue'
import Icon from '@/components/icons/Icon.vue'
import {
  chartTooltipStyle,
  createCompactTimeTickCallback,
  makeAreaGradient,
  useChartTheme,
} from '@/components/charts/chartTheme'
import type { MonitorCoverage, MonitorMetric, MonitorHealth } from '@/api/channelMonitorV2'
import { formatMonitorMs, formatMonitorPercent } from '@/features/channel-monitor-v2/monitorFormat'
import {
  applyWheelZoom,
  clientXRatio,
  isZoomed,
  resetZoom,
  sliceByZoom,
  type ZoomState,
} from '@/features/channel-monitor-v2/monitorZoom'

ChartJS.register(CategoryScale, LinearScale, PointElement, LineElement, Title, Tooltip, Legend, Filler)
const { t, locale } = useI18n()

const props = defineProps<{
  trend: Array<{ bucket_start: string; metrics: MonitorMetric; health: MonitorHealth }>
  coverage: MonitorCoverage | null
  loading?: boolean
}>()

const chartRef = ref<HTMLElement | null>(null)
const zoom = ref<ZoomState>(resetZoom())
const zoomed = computed(() => isZoomed(zoom.value))

const chartTheme = useChartTheme()

const bucketLabel = computed(() => {
  const seconds = props.coverage?.bucket_seconds || 60
  const minutes = seconds / 60
  if (minutes < 60) return t('channelMonitorV2.bucket.minutes', { count: minutes })
  const hours = minutes / 60
  if (hours < 24) return t('channelMonitorV2.bucket.hours', { count: hours })
  return t('channelMonitorV2.bucket.days', { count: hours / 24 })
})

function formatNormalizedBucket(raw: string): string {
  const date = new Date(raw)
  if (Number.isNaN(date.getTime())) return '-'
  const yyyy = date.getFullYear()
  const mm = String(date.getMonth() + 1).padStart(2, '0')
  const dd = String(date.getDate()).padStart(2, '0')
  const hh = String(date.getHours()).padStart(2, '0')
  const min = String(date.getMinutes()).padStart(2, '0')
  return `${yyyy}-${mm}-${dd} ${hh}:${min}`
}

/** Window the series by zoom state around the cursor — not always the last N points. */
const visibleTrend = computed(() => sliceByZoom(props.trend || [], zoom.value))
const normalizedLabels = computed(() => visibleTrend.value.map((p) => formatNormalizedBucket(p.bucket_start)))

const chartData = computed(() => {
  const points = visibleTrend.value
  if (!points.length) return null
  const labels = normalizedLabels.value
  const errorRates = smoothTrend(points.map((p) => (p.metrics.error_rate || 0) * 100))
  const cacheRates = smoothTrend(points.map((p) => (p.metrics.cache_rate || 0) * 100))
  const ttftP50 = smoothTrend(points.map((p) => p.metrics.ttft?.p50_ms ?? null))
  const c = chartTheme.value
  const pointRadius = points.length <= 2 ? 3.5 : 0
  return {
    labels,
    datasets: [
      {
        label: t('channelMonitorV2.chart.errorDataset'),
        data: errorRates,
        borderColor: c.danger,
        backgroundColor: makeAreaGradient(c.danger, 0.16, 0.03),
        yAxisID: 'yPct',
        tension: 0.35,
        cubicInterpolationMode: 'monotone' as const,
        fill: 'origin' as const,
        pointRadius,
        pointHoverRadius: 4.5,
        pointHitRadius: 12,
        pointBackgroundColor: c.danger,
        pointHoverBackgroundColor: c.danger,
        pointHoverBorderColor: c.surface,
        pointHoverBorderWidth: 2,
        borderWidth: 2,
      },
      {
        label: t('channelMonitorV2.chart.cacheDataset'),
        data: cacheRates,
        borderColor: c.output,
        backgroundColor: c.output,
        yAxisID: 'yPct',
        tension: 0.35,
        cubicInterpolationMode: 'monotone' as const,
        fill: false,
        pointRadius,
        pointHoverRadius: 4.5,
        pointHitRadius: 12,
        pointBackgroundColor: c.output,
        pointHoverBackgroundColor: c.output,
        pointHoverBorderColor: c.surface,
        pointHoverBorderWidth: 2,
        borderWidth: 2,
      },
      {
        label: t('channelMonitorV2.chart.ttftDataset'),
        data: ttftP50,
        borderColor: c.cacheRead,
        backgroundColor: c.cacheRead,
        yAxisID: 'yTtft',
        tension: 0.35,
        cubicInterpolationMode: 'monotone' as const,
        fill: false,
        pointRadius,
        pointHoverRadius: 4.5,
        pointHitRadius: 12,
        pointBackgroundColor: c.cacheRead,
        pointHoverBackgroundColor: c.cacheRead,
        pointHoverBorderColor: c.surface,
        pointHoverBorderWidth: 2,
        borderWidth: 2,
        spanGaps: true,
      },
    ],
  }
})

function onChartWheel(event: WheelEvent) {
  // Plain vertical wheel zooms X (narrower time range); shift/horizontal pans.
  const isPan = event.shiftKey || Math.abs(event.deltaX) > Math.abs(event.deltaY)
  if (!isPan && !event.ctrlKey && !event.metaKey && !zoomed.value && event.deltaY > 0) return
  if (isPan && !zoomed.value) return
  const ratio = clientXRatio(event.clientX, chartRef.value)
  const next = applyWheelZoom(zoom.value, event, ratio)
  const changed =
    Math.abs(next.span - zoom.value.span) > 1e-6 ||
    Math.abs(next.offset - zoom.value.offset) > 1e-6
  if (!changed) return
  event.preventDefault()
  zoom.value = next
}

function resetChartZoom() {
  zoom.value = resetZoom()
}

watch(
  [
    () => props.coverage?.requested_start,
    () => props.coverage?.requested_end,
    () => props.coverage?.bucket_seconds,
    () => props.trend?.length ?? 0,
  ],
  ([nextStart, nextEnd, nextBucket, nextLen], [prevStart, prevEnd, prevBucket, prevLen]) => {
    if (nextBucket !== prevBucket) {
      zoom.value = resetZoom()
      return
    }
    if (nextLen === 0 || prevLen === 0) {
      zoom.value = resetZoom()
      return
    }
    if (nextStart && nextEnd && prevStart && prevEnd) {
      const nextSpan = Date.parse(nextEnd) - Date.parse(nextStart)
      const prevSpan = Date.parse(prevEnd) - Date.parse(prevStart)
      const stepMs = Math.max(60, nextBucket || 60) * 1000
      if (Number.isFinite(nextSpan) && Number.isFinite(prevSpan)) {
        if (Math.abs(nextSpan - prevSpan) > stepMs) {
          zoom.value = resetZoom()
        }
        return
      }
    }
  },
)

function smoothTrend(values: Array<number | null>): Array<number | null> {
  if (values.length <= 2) return values
  return values.map((value, index) => {
    if (value == null) return null
    const neighbors = values.slice(Math.max(0, index - 1), Math.min(values.length, index + 2))
      .filter((item): item is number => item != null)
    if (!neighbors.length) return value
    return neighbors.reduce((sum, item) => sum + item, 0) / neighbors.length
  })
}

const chartOptions = computed(() => {
  const c = chartTheme.value
  const text = c.text
  const grid = c.grid
  const labels = normalizedLabels.value
  const points = visibleTrend.value
  return {
    responsive: true,
    maintainAspectRatio: false,
    animation: false as const,
    interaction: { mode: 'index' as const, intersect: false },
    plugins: {
      legend: { display: false },
      tooltip: {
        ...chartTooltipStyle(c),
        displayColors: true,
        callbacks: {
          title(items: Array<{ dataIndex?: number }>) {
            const idx = items[0]?.dataIndex
            if (idx === undefined) return ''
            const raw = points[idx]?.bucket_start
            if (!raw) return labels[idx] ?? ''
            const date = new Date(raw)
            if (Number.isNaN(date.getTime())) return labels[idx] ?? ''
            return new Intl.DateTimeFormat(locale.value || undefined, {
              month: '2-digit',
              day: '2-digit',
              hour: '2-digit',
              minute: '2-digit',
            }).format(date)
          },
          label(ctx: { dataset: { label?: string }; parsed: { y: number | null } }) {
            const label = ctx.dataset.label || ''
            const y = ctx.parsed.y
            if (y == null) return `${label}: -`
            if (label === t('channelMonitorV2.chart.errorDataset') || label === t('channelMonitorV2.chart.cacheDataset')) {
              return `${label}: ${formatMonitorPercent(y / 100)}`
            }
            return `${label}: ${formatMonitorMs(y)}`
          },
        },
      },
    },
    scales: {
      x: {
        border: { display: false },
        ticks: {
          color: text,
          maxRotation: 0,
          minRotation: 0,
          autoSkip: true,
          maxTicksLimit: 8,
          autoSkipPadding: 14,
          padding: 6,
          font: { size: 11 },
          callback: createCompactTimeTickCallback(labels, { preserveDates: true }),
        },
        grid: { display: false },
      },
      yPct: {
        type: 'linear' as const,
        position: 'left' as const,
        min: 0,
        suggestedMax: 100,
        border: { display: false },
        ticks: {
          color: text,
          maxTicksLimit: 5,
          padding: 8,
          font: { size: 11 },
          callback: (v: string | number) => `${v}%`,
        },
        grid: { color: grid, drawTicks: false },
        title: { display: true, text: t('channelMonitorV2.chart.percentAxis'), color: text, font: { size: 11 } },
      },
      yTtft: {
        type: 'linear' as const,
        position: 'right' as const,
        min: 0,
        border: { display: false },
        ticks: {
          color: c.cacheRead,
          maxTicksLimit: 5,
          padding: 8,
          font: { size: 11 },
          callback: (v: string | number) => formatMonitorMs(Number(v)),
        },
        grid: { drawOnChartArea: false },
        title: { display: true, text: t('channelMonitorV2.metrics.ttftP50'), color: c.cacheRead, font: { size: 11 } },
      },
    },
  }
})
</script>
