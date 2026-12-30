<template>
  <UCard
    class="rounded-2xl shadow-xs dark:shadow-none"
    :ui="{ root: 'rounded-2xl', header: 'flex flex-wrap items-center justify-between gap-3 px-5 py-3.5 sm:px-6', body: 'p-5 sm:p-6' }"
  >
    <template #header>
      <h3 :class="layout === 'table' ? 'text-sm font-semibold text-highlighted' : 'text-xs font-medium uppercase text-muted'">
        {{ t('admin.dashboard.groupDistribution') }}
      </h3>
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
    </template>

    <div v-if="loading" class="flex h-48 items-center justify-center">
      <LoadingSpinner />
    </div>
    <DistributionPanel
      v-else-if="displayGroupStats.length > 0 && chartData"
      :layout="layout"
      :chart-data="chartData"
      :chart-options="doughnutOptions"
      :center-value="centerValue"
      :center-label="centerLabel"
      :rows="displayGroupStats"
      :columns="columns"
      :get-row-id="(group) => `group-${group.group_id}`"
      :expanded-id="expandedKey"
      :is-selectable="enableBreakdown ? (group) => group.group_id > 0 : undefined"
      @select="(group) => toggleBreakdown('group', group.group_id)"
    >
      <template #group-cell="{ row }">
        <span
          class="inline-flex items-center gap-1.5 truncate font-medium"
          :class="[
            layout === 'table' ? 'max-w-[200px] @md:max-w-[280px] @lg:max-w-[340px]' : 'max-w-[150px] @lg:max-w-[180px]',
            row.original.deleted ? 'text-dimmed line-through' : enableBreakdown && row.original.group_id > 0 ? 'text-primary' : 'text-highlighted'
          ]"
          :title="row.original.group_name || String(row.original.group_id)"
        >
          <span
            v-if="layout !== 'table'"
            class="size-2 shrink-0 rounded-full"
            aria-hidden="true"
            :style="{ backgroundColor: groupRowColor(row.index) }"
          />
          <UIcon
            v-if="enableBreakdown && row.original.group_id > 0"
            :name="expandedKey === `group-${row.original.group_id}` ? 'i-kubai-chevron-down' : 'i-kubai-chevron-right'"
            class="size-3 shrink-0"
          />
          <span class="truncate">{{ row.original.group_name || t('admin.dashboard.noGroup') }}</span>
          <UBadge v-if="row.original.deleted" color="neutral" variant="subtle" size="sm" class="shrink-0">
            {{ t('admin.dashboard.deletedGroup') }}
          </UBadge>
        </span>
      </template>
      <!-- User breakdown sub-rows -->
      <template #expanded>
        <UserBreakdownSubTable
          :items="breakdownItems"
          :loading="breakdownLoading"
          :show-account-cost="showAccountCost"
        />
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
import UserBreakdownSubTable from './UserBreakdownSubTable.vue'
import DistributionPanel from './DistributionPanel.vue'
import {
  aggregateDoughnutSlices,
  chartTooltipStyle,
  doughnutDataset,
  segmentedTabsUi,
  underlineTabsUi,
  useChartTheme
} from './chartTheme'
import type { GroupStat, UserBreakdownItem } from '@/types'

ChartJS.register(ArcElement, Tooltip, Legend)

const { t } = useI18n()

type DistributionMetric = 'tokens' | 'actual_cost'

const props = withDefaults(defineProps<{
  groupStats: GroupStat[]
  loading?: boolean
  animationDuration?: number
  metric?: DistributionMetric
  showMetricToggle?: boolean
  enableBreakdown?: boolean
  showAccountCost?: boolean
  layout?: 'doughnut' | 'table'
  startDate?: string
  endDate?: string
  filters?: Record<string, any>
}>(), {
  loading: false,
  metric: 'tokens',
  showMetricToggle: false,
  enableBreakdown: true,
  showAccountCost: true,
  layout: 'doughnut',
})

const emit = defineEmits<{
  'update:metric': [value: DistributionMetric]
}>()

const expandedKey = ref<string | null>(null)
const breakdownItems = ref<UserBreakdownItem[]>([])
const breakdownLoading = ref(false)
const showAccountCost = computed(() => props.showAccountCost)

const toggleBreakdown = async (type: string, id: number | string) => {
  if (!props.enableBreakdown) return
  const key = `${type}-${id}`
  if (expandedKey.value === key) {
    expandedKey.value = null
    return
  }
  expandedKey.value = key
  breakdownLoading.value = true
  breakdownItems.value = []
  try {
    const { getUserBreakdown } = await import('@/api/admin/dashboard')
    const res = await getUserBreakdown({
      ...props.filters,
      start_date: props.startDate,
      end_date: props.endDate,
      group_id: Number(id),
    })
    if (expandedKey.value !== key) return
    breakdownItems.value = res.users || []
  } catch {
    if (expandedKey.value === key) breakdownItems.value = []
  } finally {
    if (expandedKey.value === key) breakdownLoading.value = false
  }
}

const theme = useChartTheme()
const onMetricChange = (value: string | number) => emit('update:metric', value as DistributionMetric)

const metricItems = computed(() => [
  { label: t('admin.dashboard.metricTokens'), value: 'tokens' },
  { label: t('admin.dashboard.metricActualCost'), value: 'actual_cost' }
])

const numberCell = (value: string, tone = 'text-muted') => h('span', { class: `block text-right tabular-nums ${tone}` }, value)
const rightHeader = (label: string) => () => h('span', { class: 'block text-right' }, label)

const columns = computed<TableColumn<GroupStat>[]>(() => [
  { id: 'group', header: t('admin.dashboard.group') },
  { id: 'requests', header: rightHeader(t('admin.dashboard.requests')), cell: ({ row }) => numberCell(formatNumber(row.original.requests)) },
  { id: 'tokens', header: rightHeader(t('admin.dashboard.tokens')), cell: ({ row }) => numberCell(formatTokens(row.original.total_tokens)) },
  { id: 'actual', header: rightHeader(t('admin.dashboard.actual')), cell: ({ row }) => numberCell(`$${formatCost(row.original.actual_cost)}`, 'text-success') },
  ...(showAccountCost.value
    ? [{ id: 'account', header: rightHeader(t('admin.dashboard.accountCost')), cell: ({ row }: { row: { original: GroupStat } }) => numberCell(`$${formatCost(row.original.account_cost)}`, 'text-warning') }]
    : []),
  { id: 'standard', header: rightHeader(t('admin.dashboard.standard')), cell: ({ row }) => numberCell(`$${formatCost(row.original.cost)}`, 'text-dimmed') }
])

const displayGroupStats = computed(() => {
  if (!props.groupStats?.length) return []

  const metricKey = props.metric === 'actual_cost' ? 'actual_cost' : 'total_tokens'
  return [...props.groupStats].sort((a, b) => toFiniteNumber(b[metricKey]) - toFiniteNumber(a[metricKey]))
})

const aggregatedGroups = computed(() => {
  if (!displayGroupStats.value.length) return null
  return aggregateDoughnutSlices(
    displayGroupStats.value,
    (g) => g.group_name || String(g.group_id),
    (g) => toFiniteNumber(props.metric === 'actual_cost' ? g.actual_cost : g.total_tokens),
    theme.value,
    t('admin.dashboard.spendingRankingOther')
  )
})

const groupRowColor = (index: number) =>
  aggregatedGroups.value?.rowColorForIndex(index) ?? theme.value.other

const centerValue = computed(() => {
  if (!displayGroupStats.value.length) return ''
  const total = displayGroupStats.value.reduce(
    (sum, g) => sum + toFiniteNumber(props.metric === 'actual_cost' ? g.actual_cost : g.total_tokens),
    0
  )
  return props.metric === 'actual_cost' ? `$${formatCost(total)}` : formatTokens(total)
})

const centerLabel = computed(() =>
  props.metric === 'actual_cost' ? t('admin.dashboard.actual') : t('admin.dashboard.tokens')
)

const chartData = computed(() => {
  if (!props.groupStats?.length) return null
  const agg = aggregatedGroups.value
  if (agg && agg.labels.length > 0) {
    return {
      labels: agg.labels,
      datasets: [doughnutDataset(theme.value, agg.data, agg.backgroundColor)]
    }
  }
  return {
    labels: displayGroupStats.value.map((g) => g.group_name || String(g.group_id)),
    datasets: [
      doughnutDataset(
        theme.value,
        displayGroupStats.value.map((g) => toFiniteNumber(props.metric === 'actual_cost' ? g.actual_cost : g.total_tokens)),
        displayGroupStats.value.map((_, index) => theme.value.categorical[index % theme.value.categorical.length])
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

const formatNumber = (value: number): string => {
  return toFiniteNumber(value).toLocaleString()
}

const toFiniteNumber = (value: unknown): number => {
  const numberValue = Number(value)
  return Number.isFinite(numberValue) ? numberValue : 0
}

const formatCost = (value: number | null | undefined): string => {
  const safeValue = toFiniteNumber(value)
  if (safeValue >= 1000) {
    return (safeValue / 1000).toFixed(2) + 'K'
  } else if (safeValue >= 1) {
    return safeValue.toFixed(2)
  } else if (safeValue >= 0.01) {
    return safeValue.toFixed(3)
  }
  return safeValue.toFixed(4)
}
</script>

