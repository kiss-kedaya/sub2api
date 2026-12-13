<template>
  <!-- 用量页"用户排行"tab 内容：无卡片外观，依赖父级统一卡片；筛选/时间范围复用页面级筛选栏 -->
  <div>
    <!-- Toolbar -->
    <div class="flex flex-wrap items-center justify-between gap-3 border-b border-default px-4 py-3 sm:px-6">
      <div class="flex flex-wrap items-center gap-2">
        <p class="text-xs text-dimmed">{{ resolvedSubtitle }}</p>
        <UBadge
          v-if="masked && selfRank != null"
          color="primary"
          variant="subtle"
          size="xs"
          data-testid="usage-ranking-self-rank"
        >
          {{ t('usage.ranking.selfRankSummary', { rank: selfRank }) }}
        </UBadge>
      </div>
      <div class="flex flex-wrap items-center gap-3">
        <slot name="toolbar-right" />
        <span v-if="!loading && items.length > 0" class="text-xs tabular-nums text-dimmed">
          {{ masked ? t('usage.ranking.userCount', { count: items.length }) : t('admin.usage.tokenRanking.userCount', { count: items.length }) }}
        </span>
        <div class="w-28">
          <Select v-model="limit" :options="limitOptions" @change="load" />
        </div>
      </div>
    </div>

    <!-- Table -->
    <div class="overflow-x-auto">
      <table class="w-full min-w-max divide-y divide-default">
        <thead class="bg-elevated">
          <tr>
            <th class="w-16 px-4 py-3 text-left text-xs font-medium uppercase tracking-wider text-muted sm:px-6">#</th>
            <th class="px-4 py-3 text-left text-xs font-medium uppercase tracking-wider text-muted">
              {{ masked ? t('usage.ranking.columns.user') : t('admin.usage.tokenRanking.columns.user') }}
            </th>
            <th
              v-for="col in sortableColumns"
              :key="col.key"
              class="cursor-pointer select-none whitespace-nowrap px-4 py-3 text-right text-xs font-medium uppercase tracking-wider transition-colors [@media(hover:hover)]:hover:bg-accented"
              :class="sortBy === col.key ? 'text-primary-600 dark:text-primary-400' : 'text-muted'"
              @click="setSort(col.key)"
            >
              {{ t(masked ? col.userLabel : col.adminLabel) }}
              <span v-if="sortBy === col.key" aria-hidden="true">↓</span>
            </th>
          </tr>
        </thead>
        <tbody class="divide-y divide-default bg-default">
          <tr v-if="loading">
            <td :colspan="sortableColumns.length + 2" class="py-12 text-center">
              <LoadingSpinner />
            </td>
          </tr>
          <tr v-else-if="items.length === 0">
            <td :colspan="sortableColumns.length + 2" class="py-12 text-center text-sm text-dimmed">
              {{ masked ? t('usage.ranking.empty') : t('admin.dashboard.noDataAvailable') }}
            </td>
          </tr>
          <tr
            v-for="(item, index) in items"
            v-else
            :key="masked ? `rank-${item.rank ?? index + 1}` : `user-${item.user_id}`"
            :class="[
              'transition-colors',
              masked
                ? (item.is_self ? 'bg-primary-50/50 dark:bg-primary-950/25' : '')
                : 'cursor-pointer [@media(hover:hover)]:hover:bg-elevated/60',
            ]"
            :title="masked ? undefined : t('admin.usage.tokenRanking.rowHint')"
            @click="!masked && item.user_id != null && $emit('select-user', item.user_id, item.email || '')"
          >
            <td class="px-4 py-3 sm:px-6">
              <span
                v-if="(item.rank ?? index + 1) <= 3"
                class="inline-flex h-6 w-6 items-center justify-center rounded-full text-xs font-semibold tabular-nums"
                :class="RANK_BADGE_CLASSES[(item.rank ?? index + 1) - 1]"
              >{{ item.rank ?? index + 1 }}</span>
              <span v-else class="inline-block w-6 text-center text-sm tabular-nums text-dimmed">{{ item.rank ?? index + 1 }}</span>
            </td>
            <td
              class="max-w-[260px] truncate px-4 py-3 text-sm font-medium text-default"
              :title="masked ? item.display_label : item.email"
            >
              <template v-if="masked">
                <span class="inline-flex items-center gap-1.5">
                  <span class="truncate">{{ item.display_label }}</span>
                  <UBadge
                    v-if="item.is_self"
                    color="primary"
                    variant="subtle"
                    size="xs"
                    data-testid="usage-ranking-self-badge"
                  >
                    {{ t('usage.ranking.selfBadge') }}
                  </UBadge>
                </span>
              </template>
              <template v-else>
                {{ item.email || `User #${item.user_id}` }}
                <span class="ml-1 font-normal tabular-nums text-dimmed">#{{ item.user_id }}</span>
              </template>
            </td>
            <td class="whitespace-nowrap px-4 py-3 text-right text-sm tabular-nums text-muted">{{ item.requests.toLocaleString() }}</td>
            <td class="whitespace-nowrap px-4 py-3 text-right text-sm tabular-nums text-muted">{{ fmtTokens(item.input_tokens) }}</td>
            <td class="whitespace-nowrap px-4 py-3 text-right text-sm tabular-nums text-muted">{{ fmtTokens(item.output_tokens) }}</td>
            <td class="whitespace-nowrap px-4 py-3 text-right text-sm tabular-nums text-muted">{{ fmtTokens(item.cache_tokens) }}</td>
            <td class="whitespace-nowrap px-4 py-3 text-right text-sm font-medium tabular-nums text-highlighted">{{ fmtTokens(item.total_tokens) }}</td>
            <td class="whitespace-nowrap px-4 py-3 text-right text-sm font-medium tabular-nums text-green-600 dark:text-green-400">${{ fmtCost(item.actual_cost) }}</td>
          </tr>
        </tbody>
      </table>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { UserBreakdownParams } from '@/api/admin/dashboard'
import { formatCompactNumber, formatCostFixed } from '@/utils/format'
import type { UserBreakdownItem } from '@/types'
import Select from '@/components/common/Select.vue'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'

export interface RankingRowItem {
  rank?: number
  display_label?: string
  is_self?: boolean
  user_id?: number
  email?: string
  requests: number
  input_tokens: number
  output_tokens: number
  cache_tokens: number
  total_tokens: number
  actual_cost: number
}

export interface RankingFetchResponse {
  users: RankingRowItem[]
  self_rank?: number | null
}

const props = withDefaults(defineProps<{
  startDate: string
  endDate: string
  filters: Record<string, unknown>
  model?: string
  masked?: boolean
  subtitle?: string
  fetchFn?: (params: UserBreakdownParams) => Promise<RankingFetchResponse | { users: UserBreakdownItem[] }>
}>(), {
  masked: false,
  subtitle: undefined,
  fetchFn: undefined,
})

defineEmits<{ (e: 'select-user', userId: number, email: string): void }>()

const { t } = useI18n()

type SortKey = NonNullable<UserBreakdownParams['sort_by']>
const sortableColumns: { key: SortKey; adminLabel: string; userLabel: string }[] = [
  { key: 'requests', adminLabel: 'admin.usage.tokenRanking.columns.requests', userLabel: 'usage.ranking.columns.requests' },
  { key: 'input_tokens', adminLabel: 'admin.usage.tokenRanking.columns.inputTokens', userLabel: 'usage.ranking.columns.inputTokens' },
  { key: 'output_tokens', adminLabel: 'admin.usage.tokenRanking.columns.outputTokens', userLabel: 'usage.ranking.columns.outputTokens' },
  { key: 'cache_tokens', adminLabel: 'admin.usage.tokenRanking.columns.cacheTokens', userLabel: 'usage.ranking.columns.cacheTokens' },
  { key: 'total_tokens', adminLabel: 'admin.usage.tokenRanking.columns.totalTokens', userLabel: 'usage.ranking.columns.totalTokens' },
  { key: 'actual_cost', adminLabel: 'admin.usage.tokenRanking.columns.cost', userLabel: 'usage.ranking.columns.cost' },
]

const limitOptions = computed(() => {
  const base = [
    { value: 20, label: 'Top 20' },
    { value: 50, label: 'Top 50' },
    { value: 100, label: 'Top 100' },
  ]
  if (!props.masked) {
    base.push({ value: 200, label: 'Top 200' })
  }
  return base
})

const resolvedSubtitle = computed(() => {
  if (props.subtitle) return props.subtitle
  return props.masked ? t('usage.ranking.subtitle') : t('admin.usage.tokenRanking.subtitle')
})

// 前三名金/银/铜徽章
const RANK_BADGE_CLASSES = [
  'bg-amber-100 text-amber-700 dark:bg-amber-500/20 dark:text-amber-400',
  'bg-elevated text-toned',
  'bg-orange-100 text-orange-700 dark:bg-orange-500/20 dark:text-orange-400',
]

const items = ref<RankingRowItem[]>([])
const selfRank = ref<number | null>(null)
const loading = ref(false)
const sortBy = ref<SortKey>('total_tokens')
const limit = ref(50)
let reqSeq = 0

const fmtTokens = (v: number) => formatCompactNumber(v)
const fmtCost = (v: number) => formatCostFixed(v, 4)

const setSort = (key: SortKey) => {
  if (sortBy.value === key) return
  sortBy.value = key
  void load()
}

const load = async () => {
  const seq = ++reqSeq
  loading.value = true
  try {
    const params: UserBreakdownParams = {
      ...props.filters,
      start_date: props.startDate,
      end_date: props.endDate,
      sort_by: sortBy.value,
      limit: limit.value,
    }
    if (props.model) params.model = props.model
    const res = props.fetchFn
      ? await props.fetchFn(params)
      : await (await import('@/api/admin/dashboard')).getUserBreakdown(params)
    if (seq !== reqSeq) return
    items.value = (res.users || []) as RankingRowItem[]
    selfRank.value = 'self_rank' in res ? (res.self_rank ?? null) : null
  } catch {
    if (seq !== reqSeq) return
    items.value = []
    selfRank.value = null
  } finally {
    if (seq === reqSeq) loading.value = false
  }
}

// Reload when the shared filters / date range / model change.
watch(
  [() => props.startDate, () => props.endDate, () => props.model, () => JSON.stringify(props.filters)],
  () => void load(),
  { immediate: true }
)

defineExpose({ reload: load })
</script>
