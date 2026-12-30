<template>
  <UCard :ui="{ header: 'p-4 sm:px-6', body: 'p-4 sm:p-6' }">
    <template #header>
      <p class="text-sm font-semibold text-highlighted">{{ t('payment.admin.dailyRevenue') }}</p>
    </template>
    <div class="h-64">
      <div v-if="loading" class="flex h-full items-center justify-center">
        <LoadingSpinner size="md" />
      </div>
      <Line v-else-if="chartData" :data="chartData" :options="chartOptions" />
      <div
        v-else
        class="flex h-full items-center justify-center text-sm text-muted"
      >
        {{ t('payment.admin.noData') }}
      </div>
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
  Tooltip,
  Legend,
  Filler
} from 'chart.js'
import { Line } from 'vue-chartjs'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
import {
  chartTooltipStyle,
  createCompactTimeTickCallback,
  makeAreaGradient,
  solidPointLegendLabels,
  useChartTheme
} from '@/components/charts/chartTheme'
import type { DailyPaymentStats } from '@/types/payment'

ChartJS.register(CategoryScale, LinearScale, PointElement, LineElement, Tooltip, Legend, Filler)

const { t } = useI18n()
const chartTheme = useChartTheme()

const props = defineProps<{
  data: DailyPaymentStats[]
  loading?: boolean
}>()

const dateLabels = computed(() => props.data?.map(d => d.date) ?? [])

const chartData = computed(() => {
  if (!props.data || props.data.length === 0) return null
  const theme = chartTheme.value
  const seriesColors = [theme.primary, theme.categorical[2], theme.categorical[3], theme.categorical[4], theme.categorical[6]]
  const currencies = [...new Set(props.data.flatMap(day => Object.keys(day.amount)))].sort()
  const pointRadius = props.data.length <= 2 ? 3.5 : 0
  return {
    labels: dateLabels.value,
    datasets: [
      ...currencies.map((currency, index) => {
        const borderColor = seriesColors[index % seriesColors.length]
        return {
          label: `${currency} ${t('payment.admin.revenue')}`,
          data: props.data.map(day => day.amount[currency] || 0),
          borderColor,
          backgroundColor: makeAreaGradient(borderColor, 0.16, 0.04),
          borderWidth: 2,
          fill: true,
          tension: 0.35,
          cubicInterpolationMode: 'monotone' as const,
          pointRadius,
          pointHoverRadius: 4.5,
          pointHitRadius: 12,
          pointBackgroundColor: borderColor,
          pointHoverBorderColor: theme.surface,
          pointHoverBorderWidth: 2,
        }
      }),
      {
        label: t('payment.admin.orderCount'),
        data: props.data.map(d => d.count),
        borderColor: theme.output,
        backgroundColor: theme.output,
        borderWidth: 2,
        fill: false,
        tension: 0.35,
        cubicInterpolationMode: 'monotone' as const,
        pointRadius,
        pointHoverRadius: 4.5,
        pointHitRadius: 12,
        pointBackgroundColor: theme.output,
        pointHoverBorderColor: theme.surface,
        pointHoverBorderWidth: 2,
        yAxisID: 'y1',
      }
    ]
  }
})

const chartOptions = computed(() => {
  const theme = chartTheme.value
  const labels = dateLabels.value
  return {
    responsive: true,
    maintainAspectRatio: false,
    animation: false as const,
    interaction: { mode: 'index' as const, intersect: false },
    scales: {
      x: {
        border: { display: false },
        grid: { display: false },
        ticks: {
          color: theme.text,
          maxRotation: 0,
          minRotation: 0,
          autoSkip: true,
          autoSkipPadding: 14,
          maxTicksLimit: 8,
          font: { size: 11 },
          callback: createCompactTimeTickCallback(labels),
        },
      },
      y: {
        type: 'linear' as const,
        display: true,
        position: 'left' as const,
        beginAtZero: true,
        border: { display: false },
        title: { display: true, text: t('payment.admin.revenue'), color: theme.text },
        grid: { color: theme.grid, drawTicks: false },
        ticks: { color: theme.text, maxTicksLimit: 5, font: { size: 11 } },
      },
      y1: {
        type: 'linear' as const,
        display: true,
        position: 'right' as const,
        beginAtZero: true,
        border: { display: false },
        title: { display: true, text: t('payment.admin.orderCount'), color: theme.text },
        ticks: { color: theme.text, maxTicksLimit: 5, font: { size: 11 } },
        grid: { drawOnChartArea: false },
      }
    },
    plugins: {
      legend: { position: 'top' as const, align: 'end' as const, labels: solidPointLegendLabels(theme) },
      tooltip: {
        ...chartTooltipStyle(theme),
        callbacks: {
          title: (items: any) => {
            const idx = items[0]?.dataIndex
            return idx !== undefined && labels[idx] ? labels[idx] : ''
          }
        }
      },
    }
  }
})
</script>
