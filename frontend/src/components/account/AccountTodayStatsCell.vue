<template>
  <!-- inline: one wrapped line for the usage-window cell; renders nothing when there is nothing to show. -->
  <template v-if="inline">
    <div v-if="stats" class="mb-0.5 flex flex-wrap items-center gap-x-2 text-xs tabular-nums text-muted">
      <span>{{ requests }} req</span>
      <span>{{ tokens }}</span>
      <span :title="t('usage.accountBilled')">A ${{ cost.toFixed(2) }}</span>
      <span v-if="stats.user_cost != null" :title="t('usage.userBilled')">U ${{ stats.user_cost.toFixed(2) }}</span>
    </div>
    <div v-else-if="loading" class="mb-0.5 flex items-center gap-1">
      <USkeleton class="h-3 w-10" />
      <USkeleton class="h-3 w-8" />
      <USkeleton class="h-3 w-12" />
    </div>
  </template>

  <!-- list: the dedicated "today" column and the detail drawer. -->
  <div v-else class="min-w-[116px]">
    <div v-if="loading && !stats" class="space-y-1.5">
      <USkeleton class="h-3 w-20" />
      <USkeleton class="h-3 w-24" />
      <USkeleton class="h-3 w-16" />
    </div>
    <div v-else-if="error && !stats" class="text-xs text-error">{{ error }}</div>
    <dl v-else-if="stats" class="grid grid-cols-[auto_minmax(0,1fr)] items-baseline gap-x-2 gap-y-0.5 text-xs tabular-nums">
      <template v-for="row in rows" :key="row.label">
        <dt class="whitespace-nowrap text-[11px] leading-4 text-muted">{{ row.label }}<span class="sr-only">:</span></dt>
        <dd class="whitespace-nowrap text-right font-mono text-[11px] leading-4" :class="row.valueClass">{{ row.value }}</dd>
      </template>
    </dl>
    <div v-else class="text-xs text-dimmed">-</div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { WindowStats } from '@/types'
import { formatCompactNumber, formatCurrency } from '@/utils/format'

const props = withDefaults(
  defineProps<{
    stats?: WindowStats | null
    loading?: boolean
    error?: string | null
    inline?: boolean
  }>(),
  { stats: null, loading: false, error: null, inline: false }
)

const { t } = useI18n()

// One formatter for both layouts, so the same number never reads differently in two columns.
const requests = computed(() => formatCompactNumber(props.stats?.requests, { allowBillions: false }))
const tokens = computed(() => formatCompactNumber(props.stats?.tokens))
const cost = computed(() => props.stats?.cost ?? 0)

const rows = computed(() => {
  const reqCount = props.stats?.requests ?? 0
  const tokenCount = props.stats?.tokens ?? 0
  const list = [
    {
      label: t('admin.accounts.stats.requests'),
      value: requests.value,
      valueClass: reqCount > 0 ? 'font-medium text-default' : 'text-dimmed'
    },
    {
      label: t('admin.accounts.stats.tokens'),
      value: tokens.value,
      valueClass: tokenCount > 0 ? 'font-medium text-default' : 'text-dimmed'
    },
    {
      label: t('usage.accountBilled'),
      value: formatCurrency(cost.value),
      valueClass: cost.value > 0 ? 'font-semibold text-highlighted' : 'text-dimmed'
    }
  ]
  if (props.stats?.user_cost != null) {
    list.push({
      label: t('usage.userBilled'),
      value: formatCurrency(props.stats.user_cost),
      valueClass: props.stats.user_cost > 0 ? 'font-semibold text-highlighted' : 'text-dimmed'
    })
  }
  return list
})
</script>
