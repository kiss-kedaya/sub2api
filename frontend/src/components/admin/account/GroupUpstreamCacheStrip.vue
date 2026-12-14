<template>
  <section
    class="group-cache-strip rounded-2xl border border-default bg-elevated/65 px-4 py-3 shadow-xs transition-colors"
    data-testid="group-upstream-cache-strip"
    :aria-label="t('admin.accounts.cacheRate.stripAriaLabel')"
  >
    <!-- Header bar -->
    <div class="flex flex-wrap items-center justify-between gap-2.5">
      <div class="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1.5">
        <div class="flex min-w-0 items-center gap-2">
          <PlatformIcon
            v-if="displayPlatform"
            :platform="displayPlatform"
            size="sm"
            class="shrink-0"
            aria-hidden="true"
          />
          <span class="truncate text-sm font-semibold text-highlighted" :title="displayGroupTitle">
            {{ displayGroupTitle }}
          </span>
          <span class="shrink-0 rounded-md bg-default/80 px-1.5 py-0.5 font-mono text-[11px] tabular-nums text-muted ring-1 ring-inset ring-default">
            {{ t('admin.accounts.cacheRate.upstreamCount', { count: summary?.total_accounts ?? 0 }) }}
          </span>
        </div>

        <span class="hidden h-4 w-px bg-default sm:inline-block" aria-hidden="true" />

        <!-- Hero weighted cache rate -->
        <div class="flex flex-wrap items-baseline gap-2 tabular-nums">
          <span class="text-xs text-muted">
            {{ t('admin.accounts.cacheRate.groupWeightedLabel', { window: windowShortLabel }) }}
          </span>
          <span
            v-if="showHeaderSkeleton"
            class="inline-block h-5 w-14 animate-pulse rounded bg-muted/40 align-middle"
          />
          <span
            v-else
            class="font-mono text-base leading-none font-bold tracking-tight"
            :class="heroRateClass"
            data-testid="group-cache-weighted-rate"
          >
            {{ formattedGroupCacheRate }}
          </span>
          <span v-if="summary && summary.requests > 0" class="font-mono text-xs text-muted">
            {{ t('admin.accounts.cacheRate.groupVolumeSummary', {
              requests: formatCompactNumber(summary.requests, { allowBillions: false }),
              cacheRead: formatCompactNumber(summary.cache_read_tokens)
            }) }}
          </span>
          <span v-else-if="summary && !loading" class="text-xs text-dimmed">
            {{ t('admin.accounts.cacheRate.noTraffic', { window: windowShortLabel }) }}
          </span>
        </div>

        <!-- Low-cache anomaly callout -->
        <UButton
          v-if="summary && summary.low_cache_accounts > 0"
          size="xs"
          color="error"
          variant="soft"
          icon="i-lucide-triangle-alert"
          class="rounded-full font-medium tabular-nums"
          data-testid="group-cache-anomaly-badge"
          :label="t('admin.accounts.cacheRate.lowCacheAlertBadge', { count: summary.low_cache_accounts })"
          @click="focusLowestCache"
        />
      </div>

      <!-- Right controls: window segmented pill + sort + refresh + collapse -->
      <div class="flex shrink-0 items-center gap-1.5">
        <div
          class="inline-flex items-center rounded-xl bg-muted/50 p-0.5 ring-1 ring-inset ring-default/70"
          role="radiogroup"
          :aria-label="t('admin.accounts.cacheRate.windowSelectorLabel')"
          data-testid="group-cache-window-switcher"
        >
          <button
            v-for="opt in windowOptions"
            :key="opt.value"
            type="button"
            role="radio"
            :aria-checked="windowMinutes === opt.value"
            :data-testid="`cache-window-${opt.value}`"
            class="h-7 cursor-pointer rounded-[10px] px-2.5 font-mono text-xs font-medium tabular-nums transition-colors"
            :class="windowMinutes === opt.value
              ? 'bg-default text-highlighted shadow-xs ring-1 ring-inset ring-default/80'
              : 'text-muted hover:text-highlighted'"
            @click="emit('update:windowMinutes', opt.value)"
          >
            {{ opt.label }}
          </button>
        </div>

        <UButton
          v-if="!collapsed && accounts.length > 1"
          size="xs"
          :color="sortMode === 'lowest' ? 'warning' : 'neutral'"
          :variant="sortMode === 'lowest' ? 'soft' : 'outline'"
          :icon="sortMode === 'lowest' ? 'i-lucide-arrow-up-narrow-wide' : 'i-lucide-flame'"
          class="h-8 rounded-xl"
          data-testid="group-cache-sort-toggle"
          :label="sortMode === 'lowest' ? t('admin.accounts.cacheRate.sortLowest') : t('admin.accounts.cacheRate.sortTraffic')"
          @click="toggleSortMode"
        />

        <UButton
          size="xs"
          color="neutral"
          variant="outline"
          square
          class="h-8 w-8 justify-center rounded-xl"
          icon="i-lucide-refresh-cw"
          :ui="{ leadingIcon: loading ? 'animate-spin' : '' }"
          :title="t('common.refresh')"
          :aria-label="t('common.refresh')"
          data-testid="group-cache-refresh"
          @click="emit('refresh')"
        />

        <UButton
          size="xs"
          color="neutral"
          variant="ghost"
          square
          class="h-8 w-8 justify-center rounded-xl"
          :icon="collapsed ? 'i-lucide-chevron-down' : 'i-lucide-chevron-up'"
          :title="collapsed ? t('common.expand') : t('common.collapse')"
          :aria-label="collapsed ? t('common.expand') : t('common.collapse')"
          :aria-expanded="!collapsed"
          data-testid="group-cache-collapse"
          @click="toggleCollapsed"
        />
      </div>
    </div>

    <!-- Error notice -->
    <p v-if="error && !data && !collapsed" class="mt-2.5 text-xs text-error" role="alert">
      {{ error }}
    </p>

    <!-- Cold-start skeleton grid -->
    <div
      v-else-if="showBodySkeleton && !collapsed"
      class="mt-3 grid grid-cols-1 gap-2 sm:grid-cols-2 lg:grid-cols-4"
      data-testid="group-cache-skeleton"
    >
      <div
        v-for="n in 4"
        :key="n"
        class="rounded-xl border border-default/70 bg-default/70 px-3 py-2.5 space-y-2"
      >
        <div class="flex items-center justify-between gap-2">
          <USkeleton class="h-3.5 w-28" />
          <USkeleton class="h-3.5 w-11" />
        </div>
        <USkeleton class="h-1.5 w-full rounded-full" />
        <div class="flex items-center justify-between">
          <USkeleton class="h-2.5 w-20" />
          <USkeleton class="h-2.5 w-14" />
        </div>
      </div>
    </div>

    <!-- Upstream comparison tiles -->
    <template v-else-if="!collapsed">
      <div
        v-if="sortedAccounts.length === 0"
        class="mt-3 rounded-xl border border-dashed border-default px-3 py-3 text-center text-xs text-muted"
      >
        {{ t('admin.accounts.cacheRate.emptyGroupUpstreams') }}
      </div>

      <div
        v-else
        class="mt-3 grid grid-cols-1 gap-2 sm:grid-cols-2 lg:grid-cols-4"
        data-testid="group-cache-upstream-grid"
      >
        <button
          v-for="item in visibleAccounts"
          :key="item.account_id"
          type="button"
          class="upstream-cache-tile group flex w-full cursor-pointer flex-col gap-1.5 rounded-xl border px-3 py-2.5 text-left transition-colors focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-primary"
          :class="tileCardClass(item)"
          :data-testid="`group-cache-tile-${item.account_id}`"
          @click="emit('select-account', item.account_id)"
        >
          <div class="flex items-center justify-between gap-2">
            <div class="flex min-w-0 items-center gap-1.5">
              <span
                class="size-2 shrink-0 rounded-full"
                :class="statusDotClass(item)"
                :title="item.status"
                aria-hidden="true"
              />
              <span class="truncate text-xs font-medium text-highlighted" :title="item.name">
                {{ item.name }}
              </span>
              <span class="shrink-0 font-mono text-[10px] text-dimmed">#{{ item.account_id }}</span>
            </div>

            <span
              class="shrink-0 font-mono text-xs font-bold tabular-nums"
              :class="tileRateTextClass(item)"
              :data-testid="`group-cache-tile-rate-${item.account_id}`"
            >
              {{ formatItemRate(item) }}
            </span>
          </div>

          <div class="h-1.5 w-full overflow-hidden rounded-full bg-gray-200/80 dark:bg-white/[0.08]">
            <div
              class="h-full rounded-full transition-[width] duration-300 ease-out"
              :class="tileBarClass(item)"
              :style="{ width: tileBarWidth(item) }"
            />
          </div>

          <div class="flex items-center justify-between gap-2 text-[11px] leading-4 tabular-nums text-muted">
            <template v-if="item.requests > 0">
              <span class="truncate">
                {{ t('admin.accounts.cacheRate.requestsShort', { count: formatCompactNumber(item.requests, { allowBillions: false }) }) }}
                <template v-if="item.requests < 5">
                  · {{ t('admin.accounts.cacheRate.lowSampleTag') }}
                </template>
                <template v-else-if="item.request_hit_rate != null">
                  · {{ t('admin.accounts.cacheRate.hitShort', { pct: Math.round(item.request_hit_rate * 100) }) }}
                </template>
              </span>
              <span class="shrink-0 font-mono text-[10px] text-dimmed">
                {{ t('admin.accounts.cacheRate.readTokensShort', { tokens: formatCompactNumber(item.cache_read_tokens) }) }}
              </span>
            </template>
            <template v-else>
              <span class="text-dimmed">{{ t('admin.accounts.cacheRate.noTraffic', { window: windowShortLabel }) }}</span>
              <span v-if="!item.schedulable" class="shrink-0 text-[10px] text-amber-600 dark:text-amber-400">
                {{ t('admin.accounts.status.unschedulable') }}
              </span>
            </template>
          </div>
        </button>
      </div>

      <div v-if="sortedAccounts.length > MAX_INITIAL_TILES" class="mt-2.5 flex justify-center">
        <UButton
          size="xs"
          color="neutral"
          variant="ghost"
          :icon="showAllTiles ? 'i-lucide-chevron-up' : 'i-lucide-chevron-down'"
          data-testid="group-cache-expand-all"
          :label="showAllTiles
            ? t('common.collapse')
            : t('admin.accounts.cacheRate.showAllUpstreams', { count: sortedAccounts.length })"
          @click="showAllTiles = !showAllTiles"
        />
      </div>
    </template>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, toRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import PlatformIcon from '@/components/common/PlatformIcon.vue'
import { useDelayedLoading } from '@/composables/useDelayedLoading'
import type {
  AccountCacheWindowMinutes,
  GroupCacheSummaryAccount,
  GroupCacheSummaryResponse,
  GroupPlatform
} from '@/types'
import { formatCompactNumber } from '@/utils/format'

const COLLAPSE_STORAGE_KEY = 'admin-accounts-group-cache-strip-collapsed'
const MAX_INITIAL_TILES = 8
const LOW_CACHE_THRESHOLD = 0.30
const WARN_CACHE_THRESHOLD = 0.60
const LOW_SAMPLE_THRESHOLD = 5

const props = withDefaults(
  defineProps<{
    data?: GroupCacheSummaryResponse | null
    fallbackGroupName?: string | null
    fallbackGroupId?: number | null
    fallbackPlatform?: string | null
    windowMinutes?: AccountCacheWindowMinutes
    loading?: boolean
    error?: string | null
  }>(),
  {
    data: null,
    fallbackGroupName: null,
    fallbackGroupId: null,
    fallbackPlatform: null,
    windowMinutes: 5,
    loading: false,
    error: null
  }
)

const emit = defineEmits<{
  'update:windowMinutes': [value: AccountCacheWindowMinutes]
  refresh: []
  'select-account': [accountId: number]
}>()

const { t } = useI18n()

const windowOptions: ReadonlyArray<{ value: AccountCacheWindowMinutes; label: string }> = [
  { value: 5, label: '5m' },
  { value: 15, label: '15m' },
  { value: 60, label: '1h' }
]

const loadCollapsed = (): boolean => {
  try {
    return localStorage.getItem(COLLAPSE_STORAGE_KEY) === '1'
  } catch {
    return false
  }
}

const collapsed = ref(loadCollapsed())
const sortMode = ref<'lowest' | 'traffic'>('traffic')
const userPickedSortMode = ref(false)
const showAllTiles = ref(false)

const toggleCollapsed = () => {
  collapsed.value = !collapsed.value
  try {
    localStorage.setItem(COLLAPSE_STORAGE_KEY, collapsed.value ? '1' : '0')
  } catch {
    // Ignore storage errors in restricted contexts.
  }
}

const toggleSortMode = () => {
  userPickedSortMode.value = true
  sortMode.value = sortMode.value === 'lowest' ? 'traffic' : 'lowest'
}

const focusLowestCache = () => {
  userPickedSortMode.value = true
  sortMode.value = 'lowest'
  if (collapsed.value) {
    collapsed.value = false
  }
}

// Reset expansion and auto-surface low-cache outliers when switching groups.
watch(
  () => props.data?.group?.id ?? props.fallbackGroupId,
  () => {
    showAllTiles.value = false
    userPickedSortMode.value = false
  }
)

watch(
  () => props.data?.summary?.low_cache_accounts ?? 0,
  (lowCount) => {
    if (!userPickedSortMode.value) {
      sortMode.value = lowCount > 0 ? 'lowest' : 'traffic'
    }
  },
  { immediate: true }
)

const hasData = computed(() => props.data !== null && props.data !== undefined)
const showHeaderSkeleton = useDelayedLoading(toRef(props, 'loading'), { delayMs: 180, hasData })
const showBodySkeleton = useDelayedLoading(toRef(props, 'loading'), { delayMs: 180, hasData })

const summary = computed(() => props.data?.summary ?? null)
const accounts = computed(() => props.data?.accounts ?? [])

const displayGroupId = computed(() => props.data?.group?.id ?? props.fallbackGroupId ?? null)
const displayGroupName = computed(() => props.data?.group?.name ?? props.fallbackGroupName ?? '')
const displayPlatform = computed<GroupPlatform | undefined>(
  () => ((props.data?.group?.platform ?? props.fallbackPlatform) || undefined) as GroupPlatform | undefined
)
const displayGroupTitle = computed(() => {
  if (displayGroupId.value && displayGroupName.value) {
    return `#${displayGroupId.value} ${displayGroupName.value}`
  }
  if (displayGroupId.value) return `#${displayGroupId.value}`
  return displayGroupName.value
})

const windowShortLabel = computed(() => (props.windowMinutes === 60 ? '1h' : `${props.windowMinutes}m`))

const formattedGroupCacheRate = computed(() => {
  const rate = summary.value?.cache_rate
  if (rate == null || !Number.isFinite(rate)) return '—'
  return `${(Math.max(0, Math.min(1, rate)) * 100).toFixed(1)}%`
})

const heroRateClass = computed(() => {
  const rate = summary.value?.cache_rate
  if (rate == null || !Number.isFinite(rate)) return 'text-dimmed'
  if (rate >= WARN_CACHE_THRESHOLD) return 'text-emerald-600 dark:text-emerald-400'
  if (rate >= LOW_CACHE_THRESHOLD) return 'text-amber-600 dark:text-amber-400'
  return 'text-rose-600 dark:text-rose-400'
})

const sortedAccounts = computed<GroupCacheSummaryAccount[]>(() => {
  const list = [...accounts.value]
  if (sortMode.value === 'lowest') {
    list.sort((a, b) => {
      const aActive = a.requests > 0 && a.cache_rate != null
      const bActive = b.requests > 0 && b.cache_rate != null
      if (aActive !== bActive) return aActive ? -1 : 1
      if (aActive && bActive) {
        // Put high-confidence low-cache accounts ahead of tiny 1-4 req samples.
        const aReliable = a.requests >= LOW_SAMPLE_THRESHOLD
        const bReliable = b.requests >= LOW_SAMPLE_THRESHOLD
        if (aReliable !== bReliable) return aReliable ? -1 : 1
        const diff = (a.cache_rate ?? 1) - (b.cache_rate ?? 1)
        if (Math.abs(diff) > 1e-6) return diff
        return b.requests - a.requests
      }
      return a.account_id - b.account_id
    })
    return list
  }

  list.sort((a, b) => {
    if (b.requests !== a.requests) return b.requests - a.requests
    return a.account_id - b.account_id
  })
  return list
})

const visibleAccounts = computed(() =>
  showAllTiles.value ? sortedAccounts.value : sortedAccounts.value.slice(0, MAX_INITIAL_TILES)
)

const formatItemRate = (item: GroupCacheSummaryAccount) => {
  if (item.requests <= 0 || item.cache_rate == null || !Number.isFinite(item.cache_rate)) return '—'
  return `${(Math.max(0, Math.min(1, item.cache_rate)) * 100).toFixed(1)}%`
}

const tileBarWidth = (item: GroupCacheSummaryAccount) => {
  if (item.requests <= 0 || item.cache_rate == null || item.cache_rate <= 0) return '0%'
  return `${Math.max(3, Math.min(100, item.cache_rate * 100)).toFixed(1)}%`
}

const tileCardClass = (item: GroupCacheSummaryAccount) => {
  if (item.low_cache) {
    return 'border-rose-500/35 bg-rose-500/[0.04] hover:border-rose-500/60 hover:bg-rose-500/[0.07] dark:border-rose-400/30 dark:bg-rose-500/[0.08] dark:hover:border-rose-400/55'
  }
  if (item.requests <= 0) {
    return 'border-default/65 bg-default/55 opacity-80 hover:opacity-100 hover:border-default'
  }
  return 'border-default/80 bg-default/85 hover:border-primary/45 hover:bg-default'
}

const tileRateTextClass = (item: GroupCacheSummaryAccount) => {
  if (item.requests <= 0 || item.cache_rate == null) return 'text-dimmed'
  if (item.requests < LOW_SAMPLE_THRESHOLD) return 'text-default'
  if (item.cache_rate >= WARN_CACHE_THRESHOLD) return 'text-emerald-600 dark:text-emerald-400'
  if (item.cache_rate >= LOW_CACHE_THRESHOLD) return 'text-amber-600 dark:text-amber-400'
  return 'text-rose-600 dark:text-rose-400'
}

const tileBarClass = (item: GroupCacheSummaryAccount) => {
  if (item.requests <= 0 || item.cache_rate == null) return 'bg-transparent'
  if (item.requests < LOW_SAMPLE_THRESHOLD) return 'bg-slate-400 dark:bg-slate-500'
  if (item.cache_rate >= WARN_CACHE_THRESHOLD) return 'bg-emerald-500 dark:bg-emerald-400'
  if (item.cache_rate >= LOW_CACHE_THRESHOLD) return 'bg-amber-500 dark:bg-amber-400'
  return 'bg-rose-500 dark:bg-rose-400'
}

const statusDotClass = (item: GroupCacheSummaryAccount) => {
  if (item.status === 'error') return 'bg-rose-500'
  if (item.status === 'rate_limited' || item.status === 'temp_unschedulable') return 'bg-amber-500'
  if (item.status === 'active' && item.schedulable) return 'bg-emerald-500'
  return 'bg-gray-400 dark:bg-gray-500'
}
</script>
