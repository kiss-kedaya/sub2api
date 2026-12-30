<template>
  <UCard
    class="rounded-2xl shadow-xs dark:shadow-none"
    :ui="{ root: 'rounded-2xl', header: 'flex flex-wrap items-center justify-between gap-3 px-5 py-3.5 sm:px-6', body: 'p-5 sm:p-6' }"
  >
    <template #header>
      <h3 :class="layout === 'table' ? 'text-sm font-semibold text-highlighted' : 'text-xs font-medium uppercase text-muted'">
        {{ !enableRankingView || activeView === 'model_distribution'
          ? t('admin.dashboard.modelDistribution')
          : t('admin.dashboard.spendingRankingTitle') }}
      </h3>
      <div class="flex flex-wrap items-center justify-end gap-2.5">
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
        <UTabs
          v-if="enableRankingView"
          v-model="activeView"
          :items="viewItems"
          :content="false"
          color="neutral"
          size="xs"
          :ui="segmentedTabsUi"
        />
      </div>
    </template>

    <div v-if="activeView === 'model_distribution' && loading" class="flex h-48 items-center justify-center">
      <LoadingSpinner />
    </div>
    <DistributionPanel
      v-else-if="activeView === 'model_distribution' && displayModelStats.length > 0 && chartData"
      :layout="layout"
      :chart-data="chartData"
      :chart-options="doughnutOptions"
      :center-value="modelCenterValue"
      :center-label="modelCenterLabel"
      :rows="displayModelStats"
      :columns="modelColumns"
      :get-row-id="(model) => `model-${model.model}`"
      :expanded-id="expandedKey"
      :is-selectable="enableBreakdown ? () => true : undefined"
      @select="(model) => toggleBreakdown('model', model.model)"
    >
      <template #model-cell="{ row }">
        <span class="inline-flex min-w-0 items-center gap-1.5">
          <span
            v-if="layout !== 'table'"
            class="size-2 shrink-0 rounded-full"
            aria-hidden="true"
            :style="{ backgroundColor: modelRowColor(row.index) }"
          />
          <HelpTooltip
            v-if="!enableBreakdown"
            trigger="auto"
            :content="row.original.model"
            width-class="w-max max-w-[calc(100vw-2rem)]"
            class="!ml-0 min-w-0"
          >
            <template #trigger>
              <button
                type="button"
                class="inline-flex items-center gap-1 truncate rounded-sm font-medium text-highlighted focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-primary"
                :class="layout === 'table' ? 'max-w-[200px] @md:max-w-[280px] @lg:max-w-[340px]' : 'max-w-[88px] @md:max-w-[150px] @lg:max-w-[180px]'"
                :title="row.original.model"
              >
                <span class="truncate">{{ row.original.model }}</span>
              </button>
            </template>
          </HelpTooltip>
          <HelpTooltip
            v-else
            trigger="hover"
            :content="row.original.model"
            width-class="w-max max-w-[calc(100vw-2rem)]"
            class="!ml-0 min-w-0"
          >
            <template #trigger>
              <button
                type="button"
                class="inline-flex items-center gap-1 truncate rounded-sm font-medium text-primary focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-primary"
                :class="layout === 'table' ? 'max-w-[200px] @md:max-w-[280px] @lg:max-w-[340px]' : 'max-w-[88px] @md:max-w-[150px] @lg:max-w-[180px]'"
                :title="row.original.model"
                :aria-expanded="expandedKey === `model-${row.original.model}`"
                @click.stop="toggleBreakdown('model', row.original.model)"
              >
                <UIcon
                  :name="expandedKey === `model-${row.original.model}` ? 'i-kubai-chevron-down' : 'i-kubai-chevron-right'"
                  class="size-3 shrink-0"
                />
                <span class="truncate">{{ row.original.model }}</span>
              </button>
            </template>
          </HelpTooltip>
        </span>
      </template>
      <template #expanded>
        <p
          v-if="expandedModelName"
          class="mb-1.5 break-all font-mono text-[11px] font-medium text-highlighted @md:hidden"
        >
          {{ expandedModelName }}
        </p>
        <UserBreakdownSubTable
          :items="breakdownItems"
          :loading="breakdownLoading"
          :show-account-cost="showAccountCost"
        />
      </template>
    </DistributionPanel>
    <div v-else-if="activeView === 'model_distribution'" class="flex h-48 items-center justify-center text-sm text-muted" :role="modelStatsError ? 'alert' : undefined">
      {{ t(modelStatsError ? 'admin.dashboard.failedToLoad' : 'admin.dashboard.noDataAvailable') }}
    </div>

    <div v-else-if="rankingLoading" class="flex h-48 items-center justify-center">
      <LoadingSpinner />
    </div>
    <div v-else-if="rankingError" class="flex h-48 items-center justify-center text-sm text-muted">
      {{ t('admin.dashboard.failedToLoad') }}
    </div>
    <DistributionPanel
      v-else-if="rankingDisplayItems.length > 0 && rankingChartData"
      :chart-data="rankingChartData"
      :chart-options="rankingDoughnutOptions"
      :center-value="rankingCenterValue"
      :center-label="t('admin.dashboard.spendingRankingSpend')"
      :rows="rankingDisplayItems"
      :columns="rankingColumns"
      :get-row-id="rankingRowId"
      :is-selectable="(item) => !item.isOther"
      @select="(item) => emit('ranking-click', item)"
    >
      <template #user-cell="{ row }">
        <span class="flex min-w-0 items-center gap-2">
          <span
            class="size-2 shrink-0 rounded-full"
            aria-hidden="true"
            :style="{ backgroundColor: rankingRowColor(row.original, row.index) }"
          />
          <span class="shrink-0 text-[11px] font-semibold text-dimmed tabular-nums">
            {{ row.original.isOther ? 'Σ' : `#${row.index + 1}` }}
          </span>
          <span class="block max-w-[140px] truncate font-medium text-highlighted" :title="getRankingRowLabel(row.original)">
            {{ getRankingRowLabel(row.original) }}
          </span>
        </span>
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
import {
  aggregateDoughnutSlices,
  chartTooltipStyle,
  doughnutDataset,
  segmentedTabsUi,
  underlineTabsUi,
  useChartTheme
} from './chartTheme'
import type { ModelStat, UserSpendingRankingItem, UserBreakdownItem } from '@/types'

ChartJS.register(ArcElement, Tooltip, Legend)

const { t } = useI18n()

type DistributionMetric = 'tokens' | 'actual_cost'
type ModelSource = 'requested' | 'upstream' | 'mapping'
type RankingDisplayItem = UserSpendingRankingItem & { isOther?: boolean }
const props = withDefaults(defineProps<{
  modelStats: ModelStat[]
  upstreamModelStats?: ModelStat[]
  mappingModelStats?: ModelStat[]
  source?: ModelSource
  enableRankingView?: boolean
  rankingItems?: UserSpendingRankingItem[]
  rankingTotalActualCost?: number
  rankingTotalRequests?: number
  rankingTotalTokens?: number
  loading?: boolean
  modelStatsError?: boolean
  animationDuration?: number
  metric?: DistributionMetric
  showSourceToggle?: boolean
  showMetricToggle?: boolean
  enableBreakdown?: boolean
  showAccountCost?: boolean
  layout?: 'doughnut' | 'table'
  rankingLoading?: boolean
  rankingError?: boolean
  startDate?: string
  endDate?: string
  filters?: Record<string, any>
}>(), {
  upstreamModelStats: () => [],
  mappingModelStats: () => [],
  source: 'requested',
  enableRankingView: false,
  rankingItems: () => [],
  rankingTotalActualCost: 0,
  rankingTotalRequests: 0,
  rankingTotalTokens: 0,
  loading: false,
  metric: 'tokens',
  showSourceToggle: false,
  showMetricToggle: false,
  enableBreakdown: true,
  showAccountCost: true,
  layout: 'doughnut',
  rankingLoading: false,
  rankingError: false
})

const expandedKey = ref<string | null>(null)
const expandedModelName = computed(() =>
  expandedKey.value?.startsWith('model-') ? expandedKey.value.slice('model-'.length) : ''
)
const breakdownItems = ref<UserBreakdownItem[]>([])
const breakdownLoading = ref(false)

const toggleBreakdown = async (type: string, id: string) => {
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
      model: id,
      model_source: props.source,
    })
    if (expandedKey.value !== key) return
    breakdownItems.value = res.users || []
  } catch {
    if (expandedKey.value === key) breakdownItems.value = []
  } finally {
    if (expandedKey.value === key) breakdownLoading.value = false
  }
}

const emit = defineEmits<{
  'update:metric': [value: DistributionMetric]
  'update:source': [value: ModelSource]
  'ranking-click': [item: UserSpendingRankingItem]
}>()

const enableRankingView = computed(() => props.enableRankingView)
const showAccountCost = computed(() => props.showAccountCost)
const activeView = ref<'model_distribution' | 'spending_ranking'>('model_distribution')

const theme = useChartTheme()
const onMetricChange = (value: string | number) => emit('update:metric', value as DistributionMetric)
const onSourceChange = (value: string | number) => emit('update:source', value as ModelSource)
const paletteColor = (index: number) => theme.value.categorical[index % theme.value.categorical.length]

const sourceItems = computed(() => [
  { label: t('usage.requestedModel'), value: 'requested' },
  { label: t('usage.upstreamModel'), value: 'upstream' },
  { label: t('usage.mapping'), value: 'mapping' }
])
const metricItems = computed(() => [
  { label: t('admin.dashboard.metricTokens'), value: 'tokens' },
  { label: t('admin.dashboard.metricActualCost'), value: 'actual_cost' }
])
const viewItems = computed(() => [
  { label: t('admin.dashboard.viewModelDistribution'), value: 'model_distribution' },
  { label: t('admin.dashboard.viewSpendingRanking'), value: 'spending_ranking' }
])

const numberCell = (value: string, tone = 'text-muted') => h('span', { class: `block text-right tabular-nums ${tone}` }, value)
const rightHeader = (label: string) => () => h('span', { class: 'block text-right' }, label)

const modelColumns = computed<TableColumn<ModelStat>[]>(() => [
  { id: 'model', header: t('admin.dashboard.model') },
  { id: 'requests', header: rightHeader(t('admin.dashboard.requests')), cell: ({ row }) => numberCell(formatNumber(row.original.requests)) },
  { id: 'tokens', header: rightHeader(t('admin.dashboard.tokens')), cell: ({ row }) => numberCell(formatTokens(row.original.total_tokens)) },
  { id: 'actual', header: rightHeader(t('admin.dashboard.actual')), cell: ({ row }) => numberCell(`$${formatCost(row.original.actual_cost)}`, 'text-success') },
  ...(showAccountCost.value
    ? [{ id: 'account', header: rightHeader(t('admin.dashboard.accountCost')), cell: ({ row }: { row: { original: ModelStat } }) => numberCell(`$${formatCost(row.original.account_cost)}`, 'text-warning') }]
    : []),
  { id: 'standard', header: rightHeader(t('admin.dashboard.standard')), cell: ({ row }) => numberCell(`$${formatCost(row.original.cost)}`, 'text-dimmed') }
])

const rankingColumns = computed<TableColumn<RankingDisplayItem>[]>(() => [
  { id: 'user', header: t('admin.dashboard.spendingRankingUser') },
  { id: 'requests', header: rightHeader(t('admin.dashboard.spendingRankingRequests')), cell: ({ row }) => numberCell(formatNumber(row.original.requests)) },
  { id: 'tokens', header: rightHeader(t('admin.dashboard.spendingRankingTokens')), cell: ({ row }) => numberCell(formatTokens(row.original.tokens)) },
  { id: 'spend', header: rightHeader(t('admin.dashboard.spendingRankingSpend')), cell: ({ row }) => numberCell(`$${formatCost(row.original.actual_cost)}`, 'text-success') }
])

const rankingRowId = (item: RankingDisplayItem, index: number) => (item.isOther ? 'others' : `${item.user_id}-${index}`)

const displayModelStats = computed(() => {
  const sourceStats = props.source === 'upstream'
    ? props.upstreamModelStats
    : props.source === 'mapping'
      ? props.mappingModelStats
      : props.modelStats
  if (!sourceStats?.length) return []

  const metricKey = props.metric === 'actual_cost' ? 'actual_cost' : 'total_tokens'
  return [...sourceStats].sort((a, b) => toFiniteNumber(b[metricKey]) - toFiniteNumber(a[metricKey]))
})

const aggregatedModels = computed(() => {
  if (!displayModelStats.value.length) return null
  return aggregateDoughnutSlices(
    displayModelStats.value,
    (m) => m.model,
    (m) => toFiniteNumber(props.metric === 'actual_cost' ? m.actual_cost : m.total_tokens),
    theme.value,
    t('admin.dashboard.spendingRankingOther')
  )
})

const modelRowColor = (index: number) =>
  aggregatedModels.value?.rowColorForIndex(index) ?? theme.value.other

const modelCenterValue = computed(() => {
  if (!displayModelStats.value.length) return ''
  const total = displayModelStats.value.reduce(
    (sum, m) => sum + toFiniteNumber(props.metric === 'actual_cost' ? m.actual_cost : m.total_tokens),
    0
  )
  return props.metric === 'actual_cost' ? `$${formatCost(total)}` : formatTokens(total)
})

const modelCenterLabel = computed(() =>
  props.metric === 'actual_cost' ? t('admin.dashboard.actual') : t('admin.dashboard.tokens')
)

const chartData = computed(() => {
  if (!displayModelStats.value.length) return null
  const agg = aggregatedModels.value
  if (agg && agg.labels.length > 0) {
    return {
      labels: agg.labels,
      datasets: [doughnutDataset(theme.value, agg.data, agg.backgroundColor)]
    }
  }
  return {
    labels: displayModelStats.value.map((m) => m.model),
    datasets: [
      doughnutDataset(
        theme.value,
        displayModelStats.value.map((m) => toFiniteNumber(props.metric === 'actual_cost' ? m.actual_cost : m.total_tokens)),
        displayModelStats.value.map((_, index) => paletteColor(index))
      )
    ]
  }
})

const MAX_RANKING_DIRECT_SLICES = 7

const rankingChartData = computed(() => {
  if (!props.rankingItems?.length) return null

  const shouldFoldRankingTail = props.rankingItems.length > MAX_RANKING_DIRECT_SLICES + 1
  const directItems = shouldFoldRankingTail
    ? props.rankingItems.slice(0, MAX_RANKING_DIRECT_SLICES)
    : props.rankingItems
  const foldedTailCost = shouldFoldRankingTail
    ? props.rankingItems.slice(MAX_RANKING_DIRECT_SLICES).reduce((sum, item) => sum + toFiniteNumber(item.actual_cost), 0)
    : 0

  const labels = directItems.map((item, index) => `#${index + 1} ${getRankingUserLabel(item)}`)
  const data = directItems.map((item) => toFiniteNumber(item.actual_cost))
  const backgroundColor = directItems.map((_, index) => paletteColor(index))

  const combinedOtherCost = (otherRankingItem.value?.actual_cost ?? 0) + foldedTailCost
  if (otherRankingItem.value || foldedTailCost > 0) {
    labels.push(t('admin.dashboard.spendingRankingOther'))
    data.push(combinedOtherCost)
    // "Others" always gets the dimmed neutral, never a palette colour.
    backgroundColor.push(theme.value.other)
  }

  return {
    labels,
    datasets: [doughnutDataset(theme.value, data, backgroundColor)]
  }
})

const rankingRowColor = (item: RankingDisplayItem, index: number) => {
  if (item.isOther) return theme.value.other
  const shouldFoldRankingTail = props.rankingItems.length > MAX_RANKING_DIRECT_SLICES + 1
  if (shouldFoldRankingTail && index >= MAX_RANKING_DIRECT_SLICES) return theme.value.other
  return paletteColor(index)
}

const rankingCenterValue = computed(() => {
  if (!rankingDisplayItems.value.length) return ''
  const total = rankingDisplayItems.value.reduce((sum, item) => sum + toFiniteNumber(item.actual_cost), 0)
  return `$${formatCost(total)}`
})

const otherRankingItem = computed<RankingDisplayItem | null>(() => {
  if (!props.rankingItems?.length) return null

  const rankedActualCost = props.rankingItems.reduce((sum, item) => sum + toFiniteNumber(item.actual_cost), 0)
  const rankedRequests = props.rankingItems.reduce((sum, item) => sum + toFiniteNumber(item.requests), 0)
  const rankedTokens = props.rankingItems.reduce((sum, item) => sum + toFiniteNumber(item.tokens), 0)

  const otherActualCost = Math.max((props.rankingTotalActualCost || 0) - rankedActualCost, 0)
  const otherRequests = Math.max((props.rankingTotalRequests || 0) - rankedRequests, 0)
  const otherTokens = Math.max((props.rankingTotalTokens || 0) - rankedTokens, 0)

  if (otherActualCost <= 0.000001 && otherRequests <= 0 && otherTokens <= 0) return null

  return {
    user_id: 0,
    email: '',
    username: '',
    actual_cost: otherActualCost,
    requests: otherRequests,
    tokens: otherTokens,
    isOther: true
  }
})

const rankingDisplayItems = computed<RankingDisplayItem[]>(() => {
  if (!props.rankingItems?.length) return []
  return otherRankingItem.value
    ? [...props.rankingItems, otherRankingItem.value]
    : [...props.rankingItems]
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

const rankingDoughnutOptions = computed(() => ({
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
          return `${context.label}: $${formatCost(value)} (${percentage}%)`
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

const getRankingUserLabel = (item: UserSpendingRankingItem): string => {
  if (item.username?.trim()) return item.username.trim()
  if (item.email?.trim()) return item.email.trim()
  return t('admin.redeem.userPrefix', { id: item.user_id })
}

const getRankingRowLabel = (item: RankingDisplayItem): string => {
  if (item.isOther) return t('admin.dashboard.spendingRankingOther')
  return getRankingUserLabel(item)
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
