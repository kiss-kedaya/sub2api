<template>
  <div
    class="relative z-10 grid grid-cols-2 gap-3 transition-opacity sm:gap-4 lg:grid-cols-4"
    :class="{ 'opacity-60': refreshing }"
    :aria-busy="loading || undefined"
  >
    <div class="card flex min-w-0 flex-col justify-between rounded-xl p-4 sm:p-5">
      <p class="text-xs font-medium text-muted">{{ t('usage.totalRequests') }}</p>
      <p class="mt-2 text-xl font-bold tracking-tight text-highlighted tabular-nums sm:text-2xl">
        <span v-if="pending" class="inline-block h-6 w-16 rounded-sm bg-elevated align-middle motion-safe:animate-pulse" aria-hidden="true" />
        <template v-else>{{ stats?.total_requests?.toLocaleString() || '0' }}</template>
      </p>
      <p class="mt-1.5 text-xs text-dimmed">{{ t('usage.inSelectedRange') }}</p>
    </div>
    <div class="card flex min-w-0 flex-col justify-between rounded-xl p-4 sm:p-5">
      <p class="text-xs font-medium text-muted">{{ t('usage.totalTokens') }}</p>
      <p class="mt-2 text-xl font-bold tracking-tight text-highlighted tabular-nums sm:text-2xl">
        <span v-if="pending" class="inline-block h-6 w-16 rounded-sm bg-elevated align-middle motion-safe:animate-pulse" aria-hidden="true" />
        <template v-else>{{ formatTokens(stats?.total_tokens || 0) }}</template>
      </p>
      <p v-if="pending" class="mt-1.5 text-xs"><span class="inline-block h-3 w-36 rounded-sm bg-elevated align-middle motion-safe:animate-pulse" aria-hidden="true" /></p>
      <p v-else class="mt-1.5 flex flex-wrap items-center gap-x-2 gap-y-0.5 text-[11px] text-dimmed tabular-nums sm:text-xs">
        <span class="whitespace-nowrap">{{ t('usage.in') }}: {{ formatTokens(stats?.total_input_tokens || 0) }}</span>
        <span class="whitespace-nowrap">{{ t('usage.out') }}: {{ formatTokens(stats?.total_output_tokens || 0) }}</span>
        <span class="group relative inline-flex cursor-help items-center gap-0.5 whitespace-nowrap" tabindex="0">
          <span>{{ cacheLabel() }}: {{ formatTokens(stats?.total_cache_tokens || 0) }}</span>
          <svg
            class="h-3.5 w-3.5 text-dimmed"
            fill="none"
            stroke="currentColor"
            viewBox="0 0 24 24"
          >
            <path
              stroke-linecap="round"
              stroke-linejoin="round"
              stroke-width="2"
              d="M13 16h-1v-4h-1m1-4h.01M21 12a9 9 0 11-18 0 9 9 0 0118 0z"
            />
          </svg>
          <!--
            Aligned to the trigger's right edge, not centred on it: the trigger is the last item
            of the meta line, so its right edge can never pass the card/strip boundary. Centring
            pushed this 14rem panel outside the stats strip (768px: 18.7px, 390px: 15.1px), which
            also meant a horizontal overflow inside the layout. No ancestor clips it any more,
            and `pointer-events-none` keeps it from stealing hover from the trigger.
          -->
          <span
            class="pointer-events-none absolute right-0 top-full z-50 mt-2 hidden w-56 rounded-lg border border-default bg-default p-3 text-left text-xs text-default shadow-lg group-hover:block group-focus:block group-focus-within:block"
          >
            <span class="mb-2 block font-medium text-highlighted">
              {{ cacheDetailLabel() }}
            </span>
            <span class="flex items-center justify-between gap-3">
              <span>{{ t('usage.cacheCreationTokensLabel') }}</span>
              <span class="tabular-nums">
                {{ formatTokens(stats?.total_cache_creation_tokens || 0) }}
              </span>
            </span>
            <span class="mt-1 flex items-center justify-between gap-3">
              <span>{{ t('usage.cacheReadTokensLabel') }}</span>
              <span class="tabular-nums">
                {{ formatTokens(stats?.total_cache_read_tokens || 0) }}
              </span>
            </span>
          </span>
        </span>
      </p>
    </div>
    <div class="card flex min-w-0 flex-col justify-between rounded-xl p-4 sm:p-5">
      <p class="text-xs font-medium text-muted">{{ t('usage.totalCost') }}</p>
      <p class="mt-2 text-xl font-bold tracking-tight tabular-nums text-emerald-700 sm:text-2xl dark:text-emerald-400">
        <span v-if="pending" class="inline-block h-6 w-20 rounded-sm bg-elevated align-middle motion-safe:animate-pulse" aria-hidden="true" />
        <template v-else>${{ (stats?.total_actual_cost || 0).toFixed(4) }}</template>
      </p>
      <p v-if="pending" class="mt-1.5 text-xs"><span class="inline-block h-3 w-24 rounded-sm bg-elevated align-middle motion-safe:animate-pulse" aria-hidden="true" /></p>
      <p v-else class="mt-1.5 text-[11px] text-dimmed tabular-nums sm:text-xs">
        <template v-if="showAccountCost && totalAccountCost != null">
          <span class="text-amber-700 dark:text-amber-400">{{ t('usage.accountCost') }} ${{ totalAccountCost.toFixed(4) }}</span>
          <span> · </span>
        </template>
        <template v-if="ownerCostLabel && ownerCostValue != null">
          <span class="text-amber-700 dark:text-amber-400" data-testid="usage-stats-owner-cost">{{ ownerCostLabel }} ${{ ownerCostValue.toFixed(4) }}</span>
          <span> · </span>
        </template>
        <span>
          {{ t('usage.standardCost') }}
          <span :class="{ 'line-through': shouldStrikeStandardCost }">${{ (stats?.total_cost || 0).toFixed(4) }}</span>
        </span>
      </p>
    </div>
    <div class="card flex min-w-0 flex-col justify-between rounded-xl p-4 sm:p-5">
      <p class="text-xs font-medium text-muted">{{ t('usage.avgDuration') }}</p>
      <p class="mt-2 text-xl font-bold tracking-tight text-highlighted tabular-nums sm:text-2xl">
        <span v-if="pending" class="inline-block h-6 w-14 rounded-sm bg-elevated align-middle motion-safe:animate-pulse" aria-hidden="true" />
        <template v-else>{{ formatDuration(stats?.average_duration_ms || 0) }}</template>
      </p>
      <p class="mt-1.5 text-xs text-transparent select-none">&nbsp;</p>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { AdminUsageStatsResponse } from '@/api/admin/usage'
import type { UsageStatsResponse } from '@/types'

const props = withDefaults(defineProps<{
  stats: (AdminUsageStatsResponse | UsageStatsResponse) | null
  showAccountCost?: boolean
  strikeStandardCost?: boolean
  // While the totals are on their way: placeholders on the first load (no number to show yet, and a 0 would be
  // a wrong one), dimmed numbers on a refresh.
  loading?: boolean
  // Subsite console: label for stats.total_owner_cost (empty hides it). Passed in so this shared card never
  // carries subsite wording on admin/user pages.
  ownerCostLabel?: string
}>(), {
  showAccountCost: true,
  strikeStandardCost: false,
  loading: false,
  ownerCostLabel: '',
})

const { t } = useI18n()

const totalAccountCost = computed(() => {
  const stats = props.stats as (AdminUsageStatsResponse & { total_account_cost?: number }) | null
  return stats?.total_account_cost ?? null
})
const pending = computed(() => props.loading && !props.stats)
const ownerCostValue = computed(() => {
  const stats = props.stats as (AdminUsageStatsResponse & { total_owner_cost?: number }) | null
  const value = stats?.total_owner_cost
  return typeof value === 'number' && Number.isFinite(value) ? value : null
})
const refreshing = computed(() => props.loading && !!props.stats)
const showAccountCost = computed(() => props.showAccountCost)
const shouldStrikeStandardCost = computed(() => {
  if (!props.strikeStandardCost) return false
  const standard = props.stats?.total_cost || 0
  const actual = props.stats?.total_actual_cost || 0
  return Math.abs(standard - actual) >= 0.00005
})

const formatDuration = (ms: number) =>
  ms < 1000 ? `${ms.toFixed(0)}ms` : `${(ms / 1000).toFixed(2)}s`

const formatTokens = (value: number) => {
  if (value >= 1e9) return (value / 1e9).toFixed(2) + 'B'
  if (value >= 1e6) return (value / 1e6).toFixed(2) + 'M'
  if (value >= 1e3) return (value / 1e3).toFixed(2) + 'K'
  return value.toLocaleString()
}

const cacheLabel = () => t('usage.cacheTotal')
const cacheDetailLabel = () => t('usage.cacheBreakdown')
</script>
