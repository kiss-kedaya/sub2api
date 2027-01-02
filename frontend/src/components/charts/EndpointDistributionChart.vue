<template>
  <UCard :ui="chartCardUi">
    <template #header>
      <h3 :class="layout === 'table' ? 'text-sm font-semibold text-highlighted' : 'text-xs font-medium text-muted'">
        {{ title || t('usage.endpointDistribution') }}
      </h3>
      <div class="flex flex-wrap items-center justify-end gap-2">
        <UTabs
          v-if="showSourceToggle"
          :model-value="source"
          :items="sourceItems"
          :content="false"
          color="neutral"
          size="xs"
          :ui="segmentedTabsUi"
          @update:model-value="onSourceChange"
        />
        <UTabs
          v-if="showMetricToggle"
          :model-value="metric"
          :items="metricItems"
          :content="false"
          :variant="layout === 'table' ? 'link' : 'pill'"
          color="neutral"
          size="xs"
          :ui="layout === 'table' ? underlineTabsUi : segmentedTabsUi"
          @update:model-value="onMetricChange"
        />
      </div>
    </template>

    <div v-if="loading" class="flex h-48 items-center justify-center">
      <LoadingSpinner />
    </div>
    <DistributionPanel
      v-else-if="displayEndpointStats.length > 0 && chartData"
      :layout="layout"
      :chart-data="chartData"
      :chart-options="doughnutOptions"
      :center-value="centerValue"
      :center-label="centerLabel"
      :rows="displayEndpointStats"
      :columns="columns"
      :get-row-id="(item) => item.endpoint"
      :expanded-id="expandedKey"
      :is-selectable="enableBreakdown ? () => true : undefined"
      @select="(item) => toggleBreakdown(item.endpoint)"
    >
      <template #endpoint-cell="{ row }">
        <span class="inline-flex min-w-0 items-center gap-1.5">
          <span
            v-if="layout !== 'table'"
            class="size-2 shrink-0 rounded-full"
            aria-hidden="true"
            :style="{ backgroundColor: endpointRowColor(row.index) }"
          />
          <HelpTooltip
            v-if="enableBreakdown"
            trigger="hover"
            :content="row.original.endpoint"
            width-class="w-max max-w-[calc(100vw-2rem)]"
            class="!ml-0 min-w-0"
          >
            <template #trigger>
              <button
                type="button"
                class="group inline-flex items-center gap-1 truncate rounded-sm font-medium text-highlighted transition-colors hover:text-primary focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-primary"
                :class="layout === 'table' ? 'max-w-[200px] @md:max-w-[280px] @lg:max-w-[340px]' : 'max-w-[180px]'"
                :title="row.original.endpoint"
                :aria-expanded="expandedKey === row.original.endpoint"
                @click.stop="toggleBreakdown(row.original.endpoint)"
              >
                <UIcon
                  :name="expandedKey === row.original.endpoint ? 'i-kubai-chevron-down' : 'i-kubai-chevron-right'"
                  class="size-3 shrink-0 text-muted transition-colors group-hover:text-primary"
                />
                <span class="truncate">{{ row.original.endpoint }}</span>
              </button>
            </template>
          </HelpTooltip>
          <HelpTooltip
            v-else
            trigger="auto"
            :content="row.original.endpoint"
            width-class="w-max max-w-[calc(100vw-2rem)]"
            class="!ml-0 min-w-0"
          >
            <template #trigger>
              <button
                type="button"
                class="inline-flex items-center gap-1 truncate rounded-sm font-medium text-highlighted focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-primary"
                :class="layout === 'table' ? 'max-w-[200px] @md:max-w-[280px] @lg:max-w-[340px]' : 'max-w-[180px]'"
                :title="row.original.endpoint"
              >
                <span class="truncate">{{ row.original.endpoint }}</span>
              </button>
            </template>
          </HelpTooltip>
        </span>
      </template>
      <template #expanded>
        <p
          v-if="expandedKey"
          class="mb-1.5 break-all font-mono text-[11px] font-medium text-highlighted @md:hidden"
        >
          {{ expandedKey }}
        </p>
        <UserBreakdownSubTable :items="breakdownItems" :loading="breakdownLoading" :show-account-cost="showAccountCost" />
      </template>
    </DistributionPanel>
    <div v-else class="flex h-48 items-center justify-center text-sm text-muted">
      {{ t('admin.dashboard.noDataAvailable') }}
    </div>
  </UCard>
</template>

<script setup lang="ts">
import { computed, h, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Chart as ChartJS, ArcElement, Tooltip, Legend } from 'chart.js'
import type { TableColumn } from '@nuxt/ui'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import UserBreakdownSubTable from './UserBreakdownSubTable.vue'
import DistributionPanel from './DistributionPanel.vue'
import { chartCardUi } from '@/components/dashboard/dashboardUi'
import {
  aggregateDoughnutSlices,
  chartTooltipStyle,
  doughnutDataset,
  formatChartCost as formatCost,
  formatChartTokens as formatTokens,
  segmentedTabsUi,
  underlineTabsUi,
  useChartTheme
} from './chartTheme'
import type { EndpointStat, UserBreakdownItem } from '@/types'

ChartJS.register(ArcElement, Tooltip, Legend)

const { t } = useI18n()

type DistributionMetric = 'tokens' | 'actual_cost'
type EndpointSource = 'inbound' | 'upstream' | 'path'

const props = withDefaults(
  defineProps<{
    endpointStats: EndpointStat[]
    upstreamEndpointStats?: EndpointStat[]
    endpointPathStats?: EndpointStat[]
    loading?: boolean
    animationDuration?: number
    title?: string
    metric?: DistributionMetric
    source?: EndpointSource
    showMetricToggle?: boolean
    showSourceToggle?: boolean
    enableBreakdown?: boolean
    showAccountCost?: boolean
    layout?: 'doughnut' | 'table'
    startDate?: string
    endDate?: string
    filters?: Record<string, any>
  }>(),
  {
    upstreamEndpointStats: () => [],
    endpointPathStats: () => [],
    loading: false,
    title: '',
    metric: 'tokens',
    source: 'inbound',
    showMetricToggle: false,
    showSourceToggle: false,
    enableBreakdown: true,
    showAccountCost: true,
    layout: 'doughnut'
  }
)

const emit = defineEmits<{
  'update:metric': [value: DistributionMetric]
  'update:source': [value: EndpointSource]
}>()

const expandedKey = ref<string | null>(null)
const breakdownItems = ref<UserBreakdownItem[]>([])
const breakdownLoading = ref(false)

const toggleBreakdown = async (endpoint: string) => {
  if (!props.enableBreakdown) return
  if (expandedKey.value === endpoint) {
    expandedKey.value = null
    return
  }
  expandedKey.value = endpoint
  breakdownLoading.value = true
  breakdownItems.value = []
  try {
    const { getUserBreakdown } = await import('@/api/admin/dashboard')
    const res = await getUserBreakdown({
      ...props.filters,
      start_date: props.startDate,
      end_date: props.endDate,
      endpoint,
      endpoint_type: props.source,
    })
    if (expandedKey.value !== endpoint) return
    breakdownItems.value = res.users || []
  } catch {
    if (expandedKey.value === endpoint) breakdownItems.value = []
  } finally {
    if (expandedKey.value === endpoint) breakdownLoading.value = false
  }
}

const theme = useChartTheme()
const onMetricChange = (value: string | number) => emit('update:metric', value as DistributionMetric)
const onSourceChange = (value: string | number) => emit('update:source', value as EndpointSource)

const sourceItems = computed(() => [
  { label: t('usage.inbound'), value: 'inbound' },
  { label: t('usage.upstream'), value: 'upstream' },
  { label: t('usage.path'), value: 'path' }
])
const metricItems = computed(() => [
  { label: t('admin.dashboard.metricTokens'), value: 'tokens' },
  { label: t('admin.dashboard.metricActualCost'), value: 'actual_cost' }
])

const numberCell = (value: string, tone = 'text-muted') => h('span', { class: `block text-right tabular-nums ${tone}` }, value)
const rightHeader = (label: string) => () => h('span', { class: 'block text-right' }, label)

const columns = computed<TableColumn<EndpointStat>[]>(() => [
  { id: 'endpoint', header: t('usage.endpoint') },
  { id: 'requests', header: rightHeader(t('admin.dashboard.requests')), cell: ({ row }) => numberCell(formatNumber(row.original.requests)) },
  { id: 'tokens', header: rightHeader(t('admin.dashboard.tokens')), cell: ({ row }) => numberCell(formatTokens(row.original.total_tokens)) },
  { id: 'actual', header: rightHeader(t('admin.dashboard.actual')), cell: ({ row }) => numberCell(`$${formatCost(row.original.actual_cost)}`, 'font-medium text-highlighted') },
  ...(props.showAccountCost
    ? [{ id: 'account', header: rightHeader(t('admin.dashboard.accountCost')), cell: ({ row }: { row: { original: EndpointStat } }) => numberCell(`$${formatCost(row.original.account_cost ?? 0)}`, 'text-default') }]
    : []),
  { id: 'standard', header: rightHeader(t('admin.dashboard.standard')), cell: ({ row }) => numberCell(`$${formatCost(row.original.cost)}`, 'text-muted') }
])

const displayEndpointStats = computed(() => {
  const sourceStats = props.source === 'upstream'
    ? props.upstreamEndpointStats
    : props.source === 'path'
      ? props.endpointPathStats
      : props.endpointStats
  if (!sourceStats?.length) return []

  const metricKey = props.metric === 'actual_cost' ? 'actual_cost' : 'total_tokens'
  return [...sourceStats].sort((a, b) => b[metricKey] - a[metricKey])
})

const aggregatedEndpoints = computed(() => {
  if (!displayEndpointStats.value?.length) return null
  return aggregateDoughnutSlices(
    displayEndpointStats.value,
    (item) => item.endpoint,
    (item) => (props.metric === 'actual_cost' ? item.actual_cost : item.total_tokens),
    theme.value,
    t('admin.dashboard.spendingRankingOther')
  )
})

const endpointRowColor = (index: number) =>
  aggregatedEndpoints.value?.rowColorForIndex(index) ?? theme.value.other

const centerValue = computed(() => {
  if (!displayEndpointStats.value?.length) return ''
  const total = displayEndpointStats.value.reduce(
    (sum, item) => sum + (props.metric === 'actual_cost' ? item.actual_cost : item.total_tokens),
    0
  )
  return props.metric === 'actual_cost' ? `$${formatCost(total)}` : formatTokens(total)
})

const centerLabel = computed(() =>
  props.metric === 'actual_cost' ? t('admin.dashboard.actual') : t('admin.dashboard.tokens')
)

const chartData = computed(() => {
  if (!displayEndpointStats.value?.length) return null
  const agg = aggregatedEndpoints.value
  if (agg && agg.labels.length > 0) {
    return {
      labels: agg.labels,
      datasets: [doughnutDataset(theme.value, agg.data, agg.backgroundColor)]
    }
  }
  return {
    labels: displayEndpointStats.value.map((item) => item.endpoint),
    datasets: [
      doughnutDataset(
        theme.value,
        displayEndpointStats.value.map((item) =>
          props.metric === 'actual_cost' ? item.actual_cost : item.total_tokens
        ),
        displayEndpointStats.value.map((_, index) => theme.value.categorical[index % theme.value.categorical.length])
      )
    ]
  }
})

const doughnutOptions = computed(() => ({
  animation: props.animationDuration === undefined ? false : { duration: props.animationDuration },
  responsive: true,
  maintainAspectRatio: false,
  cutout: '70%',
  plugins: {
    legend: {
      display: false
    },
    tooltip: {
      ...chartTooltipStyle(theme.value),
      callbacks: {
        label: (context: any) => {
          const value = context.raw as number
          const total = context.dataset.data.reduce((a: number, b: number) => a + b, 0)
          const percentage = total > 0 ? ((value / total) * 100).toFixed(1) : '0.0'
          const formattedValue = props.metric === 'actual_cost'
            ? `$${formatCost(value)}`
            : formatTokens(value)
          return `${context.label}: ${formattedValue} (${percentage}%)`
        }
      }
    }
  }
}))

const formatNumber = (value: number): string => {
  return value.toLocaleString()
}
</script>
