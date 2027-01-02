<template>
  <UCard :ui="chartCardUi">
    <template #header>
      <h3 :class="layout === 'table' ? 'text-sm font-semibold text-highlighted' : 'text-xs font-medium text-muted'">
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
        <span class="inline-flex min-w-0 items-center gap-1.5">
          <span
            v-if="layout !== 'table'"
            class="size-2 shrink-0 rounded-full"
            aria-hidden="true"
            :style="{ backgroundColor: groupRowColor(row.index) }"
          />
          <HelpTooltip
            v-if="enableBreakdown && row.original.group_id > 0"
            trigger="hover"
            :content="groupDisplayLabel(row.original)"
            width-class="w-max max-w-[calc(100vw-2rem)]"
            class="!ml-0 min-w-0"
          >
            <template #trigger>
              <button
                type="button"
                class="group inline-flex items-center gap-1 truncate rounded-sm font-medium transition-colors focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-primary"
                :class="[
                  layout === 'table' ? 'max-w-[200px] @md:max-w-[280px] @lg:max-w-[340px]' : 'max-w-[150px] @lg:max-w-[180px]',
                  row.original.deleted ? 'text-dimmed line-through' : 'text-highlighted hover:text-primary'
                ]"
                :title="groupDisplayLabel(row.original)"
                :aria-expanded="expandedKey === `group-${row.original.group_id}`"
                @click.stop="toggleBreakdown('group', row.original.group_id)"
              >
                <UIcon
                  :name="expandedKey === `group-${row.original.group_id}` ? 'i-kubai-chevron-down' : 'i-kubai-chevron-right'"
                  class="size-3 shrink-0 text-muted transition-colors group-hover:text-primary"
                />
                <span class="truncate">{{ groupDisplayLabel(row.original) }}</span>
              </button>
            </template>
          </HelpTooltip>
          <HelpTooltip
            v-else
            trigger="auto"
            :content="groupDisplayLabel(row.original)"
            width-class="w-max max-w-[calc(100vw-2rem)]"
            class="!ml-0 min-w-0"
          >
            <template #trigger>
              <button
                type="button"
                class="inline-flex items-center gap-1 truncate rounded-sm font-medium focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-primary"
                :class="[
                  layout === 'table' ? 'max-w-[200px] @md:max-w-[280px] @lg:max-w-[340px]' : 'max-w-[150px] @lg:max-w-[180px]',
                  row.original.deleted ? 'text-dimmed line-through' : 'text-highlighted'
                ]"
                :title="groupDisplayLabel(row.original)"
              >
                <span class="truncate">{{ groupDisplayLabel(row.original) }}</span>
              </button>
            </template>
          </HelpTooltip>
          <UBadge v-if="row.original.deleted" color="neutral" variant="subtle" size="sm" class="shrink-0">
            {{ t('admin.dashboard.deletedGroup') }}
          </UBadge>
        </span>
      </template>
      <!-- User breakdown sub-rows -->
      <template #expanded>
        <p
          v-if="expandedGroupName"
          class="mb-1.5 break-all font-mono text-[11px] font-medium text-highlighted @md:hidden"
        >
          {{ expandedGroupName }}
        </p>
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
  toFiniteChartNumber as toFiniteNumber,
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
const groupDisplayLabel = (group: GroupStat) => group.group_name || t('admin.dashboard.noGroup')
const expandedGroupName = computed(() => {
  if (!expandedKey.value?.startsWith('group-')) return ''
  const id = Number(expandedKey.value.slice('group-'.length))
  const found = displayGroupStats.value.find((g) => g.group_id === id)
  return found ? groupDisplayLabel(found) : ''
})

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
  { id: 'actual', header: rightHeader(t('admin.dashboard.actual')), cell: ({ row }) => numberCell(`$${formatCost(row.original.actual_cost)}`, 'font-medium text-highlighted') },
  ...(showAccountCost.value
    ? [{ id: 'account', header: rightHeader(t('admin.dashboard.accountCost')), cell: ({ row }: { row: { original: GroupStat } }) => numberCell(`$${formatCost(row.original.account_cost)}`, 'text-default') }]
    : []),
  { id: 'standard', header: rightHeader(t('admin.dashboard.standard')), cell: ({ row }) => numberCell(`$${formatCost(row.original.cost)}`, 'text-muted') }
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

const formatNumber = (value: number): string => {
  return toFiniteNumber(value).toLocaleString()
}
</script>

