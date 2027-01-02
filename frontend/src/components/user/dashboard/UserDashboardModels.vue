<template>
  <DashboardChartCard
    as="section"
    class="signal-model-card"
    :title="t('dashboard.modelDistribution')"
    :aria-label="t('dashboard.modelDistribution')"
    :aria-busy="loading"
  >
    <template #actions>
      <span class="signal-model-period text-xs text-muted tabular-nums break-words">{{ startDate }} – {{ endDate }}</span>
    </template>
    <div class="p-4 sm:p-5">
      <div v-if="loading" class="signal-model-state"><LoadingSpinner size="sm" /></div>
      <div v-else-if="error" role="alert" class="signal-model-state">
        <span class="inline-flex items-center gap-1.5 text-error">
          <UIcon name="i-kubai-circle-alert" class="size-4 shrink-0" aria-hidden="true" />
          <span>{{ t('dashboard.chartsFailed') }}</span>
        </span>
      </div>
      <div v-else-if="modelData" class="flex flex-col items-center gap-6 sm:flex-row sm:items-start">
        <div class="relative size-44 shrink-0">
          <Doughnut :data="modelData" :options="options" />
          <div
            class="pointer-events-none absolute inset-0 flex flex-col items-center justify-center px-5 text-center"
            data-testid="user-models-donut-center"
          >
            <span class="max-w-full truncate text-lg font-semibold leading-tight tracking-tight text-highlighted tabular-nums">
              {{ formatTokensK(totalTokens) }}
            </span>
            <span class="mt-0.5 max-w-full truncate text-[11px] font-medium text-muted">
              {{ t('dashboard.tokens') }}
            </span>
          </div>
        </div>
        <UTable
          class="signal-model-legend max-h-72 w-full min-w-0 flex-1"
          :data="rows"
          :columns="columns"
          :ui="compactTableUi"
        >
          <template #model-cell="{ row }">
            <span class="flex min-w-0 items-center gap-2">
              <span class="size-2 shrink-0 rounded-full" :style="{ background: row.original.color }" />
              <HelpTooltip
                trigger="auto"
                :content="row.original.model"
                width-class="w-max max-w-[calc(100vw-2rem)]"
                class="!ml-0 min-w-0"
              >
                <template #trigger>
                  <button
                    type="button"
                    class="block max-w-[140px] truncate rounded-sm text-left font-medium text-highlighted focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-primary sm:max-w-[220px] lg:max-w-[280px]"
                    :title="row.original.model"
                  >
                    {{ row.original.model }}
                  </button>
                </template>
              </HelpTooltip>
            </span>
          </template>
          <template #tokens-header><div class="text-right">{{ t('dashboard.tokens') }}</div></template>
          <template #tokens-cell="{ row }"><div class="text-right tabular-nums">{{ formatTokensK(row.original.total_tokens) }}</div></template>
          <template #share-header><div class="text-right">{{ t('dashboard.share') }}</div></template>
          <template #share-cell="{ row }"><div class="text-right font-medium text-highlighted tabular-nums">{{ row.original.share }}</div></template>
        </UTable>
      </div>
      <p v-else class="signal-model-state">{{ t('dashboard.noDataAvailable') }}</p>
    </div>
  </DashboardChartCard>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { Chart as ChartJS, ArcElement, Tooltip, type ChartOptions } from 'chart.js'
import { Doughnut } from 'vue-chartjs'
import type { TableColumn } from '@nuxt/ui'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
import DashboardChartCard from '@/components/dashboard/DashboardChartCard.vue'
import { compactTableUi } from '@/components/dashboard/dashboardUi'
import { aggregateDoughnutSlices, chartTooltipStyle, doughnutDataset, useChartTheme } from '@/components/charts/chartTheme'
import type { ModelStat } from '@/types'
import { formatTokensK } from '@/utils/format'

ChartJS.register(ArcElement, Tooltip)
const props = defineProps<{ models: ModelStat[]; startDate: string; endDate: string; loading: boolean; error?: boolean }>()
const { t } = useI18n()
const theme = useChartTheme()
const rankedModels = computed(() => props.models.filter(model => Number.isFinite(model.total_tokens) && model.total_tokens > 0).slice().sort((a, b) => b.total_tokens - a.total_tokens))
const totalTokens = computed(() => rankedModels.value.reduce((sum, model) => sum + model.total_tokens, 0))
const aggregatedModels = computed(() => totalTokens.value > 0
  ? aggregateDoughnutSlices(
      rankedModels.value,
      model => model.model,
      model => model.total_tokens,
      theme.value,
      t('admin.dashboard.spendingRankingOther')
    )
  : null)
const modelData = computed(() => aggregatedModels.value && aggregatedModels.value.labels.length > 0 ? {
  labels: aggregatedModels.value.labels,
  datasets: [doughnutDataset(theme.value, aggregatedModels.value.data, aggregatedModels.value.backgroundColor)],
} : null)

interface ModelRow { model: string; total_tokens: number; share: string; color: string }
const rows = computed<ModelRow[]>(() => rankedModels.value.map((model, index) => ({
  model: model.model,
  total_tokens: model.total_tokens,
  share: `${(model.total_tokens / totalTokens.value * 100).toFixed(1)}%`,
  color: aggregatedModels.value?.rowColorForIndex(index) ?? theme.value.other,
})))
const columns = computed<TableColumn<ModelRow>[]>(() => [
  { accessorKey: 'model', header: t('dashboard.model') },
  { id: 'tokens' },
  { id: 'share' },
])

const options = computed<ChartOptions<'doughnut'>>(() => ({
  responsive: true,
  maintainAspectRatio: false,
  cutout: '70%',
  animation: { duration: 0 },
  plugins: {
    legend: { display: false },
    tooltip: {
      ...chartTooltipStyle(theme.value),
      callbacks: {
        label: context => {
          const total = context.dataset.data.reduce((a: number, b: number) => a + b, 0)
          const pct = total > 0 ? ((context.parsed / total) * 100).toFixed(1) : '0.0'
          return `${context.label}: ${formatTokensK(context.parsed)} tokens (${pct}%)`
        },
      },
    },
  },
}))
</script>

<style scoped>
.signal-model-state { min-height: 120px; display: grid; place-items: center; color: var(--ui-text-muted); font-size: 12px; }
</style>
