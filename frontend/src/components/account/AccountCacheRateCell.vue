<template>
  <div class="cache-rate-cell" :class="compact ? 'min-w-[140px]' : 'w-[122px] min-w-[116px]'">
    <div v-if="showSkeleton" class="space-y-1.5 py-0.5" data-testid="cache-rate-skeleton">
      <div class="flex items-center justify-between gap-2">
        <USkeleton class="h-3.5 w-12" />
        <USkeleton class="h-3 w-3 rounded-full" />
      </div>
      <USkeleton class="h-1 w-full rounded-full" />
      <USkeleton class="h-2.5 w-20" />
    </div>

    <div v-else-if="error && !stats" class="text-xs text-error" data-testid="cache-rate-error">
      {{ error }}
    </div>

    <div v-else-if="hasActivity && stats" class="space-y-1" data-testid="cache-rate-active">
      <div class="flex items-center justify-between gap-1.5">
        <span
          class="inline-flex items-center gap-1 font-mono text-[13px] leading-none font-semibold tabular-nums tracking-tight"
          :class="rateTone.valueClass"
          data-testid="cache-rate-value"
        >
          <UIcon
            v-if="isLowCacheAlert"
            name="i-lucide-triangle-alert"
            class="size-3 shrink-0"
            aria-hidden="true"
          />
          <span>{{ formattedCacheRate }}</span>
        </span>

        <span @click.stop>
          <HelpTooltip trigger="auto" width-class="w-72" :aria-label="tooltipTitle">
            <template #content>
              <div class="space-y-2 text-xs">
                <div class="flex items-center justify-between gap-2 border-b border-default pb-1.5">
                  <span class="font-semibold text-highlighted">{{ tooltipTitle }}</span>
                  <span class="rounded bg-elevated px-1.5 py-0.5 font-mono text-[10px] text-muted">
                    {{ scopeLabel }}
                  </span>
                </div>

                <dl class="grid grid-cols-2 gap-x-3 gap-y-1.5 tabular-nums">
                  <div>
                    <dt class="text-[11px] text-muted">{{ t('admin.accounts.cacheRate.tokenCacheRate') }}</dt>
                    <dd class="font-mono text-xs font-semibold" :class="rateTone.plainTextClass">{{ formattedCacheRate }}</dd>
                  </div>
                  <div>
                    <dt class="text-[11px] text-muted">{{ t('admin.accounts.cacheRate.requestHitRate') }}</dt>
                    <dd class="font-mono text-xs font-medium text-highlighted">
                      {{ formattedRequestHitRate }}
                      <span class="text-[10px] font-normal text-muted">({{ stats.cache_hit_requests }}/{{ stats.requests }})</span>
                    </dd>
                  </div>
                  <div>
                    <dt class="text-[11px] text-muted">{{ t('admin.accounts.cacheRate.cacheReadTokens') }}</dt>
                    <dd class="font-mono text-xs text-default">{{ formatCompactNumber(stats.cache_read_tokens) }}</dd>
                  </div>
                  <div>
                    <dt class="text-[11px] text-muted">{{ t('admin.accounts.cacheRate.uncachedInputTokens') }}</dt>
                    <dd class="font-mono text-xs text-default">{{ formatCompactNumber(stats.input_tokens) }}</dd>
                  </div>
                  <div v-if="stats.cache_creation_tokens > 0" class="col-span-2">
                    <dt class="text-[11px] text-muted">{{ t('admin.accounts.cacheRate.cacheCreationTokens') }}</dt>
                    <dd class="font-mono text-xs text-default">{{ formatCompactNumber(stats.cache_creation_tokens) }}</dd>
                  </div>
                </dl>

                <p v-if="isLowSample" class="rounded-md bg-elevated/80 px-2 py-1 text-[11px] text-muted">
                  {{ t('admin.accounts.cacheRate.lowSampleHint', { count: stats.requests }) }}
                </p>

                <p class="border-t border-default pt-1.5 text-[10px] leading-relaxed text-dimmed">
                  {{ t('admin.accounts.cacheRate.formulaHint') }}
                </p>
              </div>
            </template>
          </HelpTooltip>
        </span>
      </div>

      <div
        class="h-1 w-full overflow-hidden rounded-full bg-gray-200/80 dark:bg-white/[0.08]"
        role="progressbar"
        :aria-valuenow="percentRounded"
        aria-valuemin="0"
        aria-valuemax="100"
        :aria-label="`${tooltipTitle}: ${formattedCacheRate}`"
      >
        <div
          class="h-full rounded-full transition-[width] duration-300 ease-out"
          :class="rateTone.barClass"
          :style="{ width: barWidth }"
        />
      </div>

      <div class="flex items-center justify-between gap-1 text-[11px] leading-4 tabular-nums text-muted">
        <span class="truncate">{{ compactRequestsLabel }}</span>
        <span v-if="isLowSample" class="shrink-0 text-[10px] text-dimmed">
          {{ t('admin.accounts.cacheRate.lowSampleTag') }}
        </span>
        <span v-else-if="formattedRequestHitShort" class="shrink-0 font-mono text-[10px] text-dimmed">
          {{ formattedRequestHitShort }}
        </span>
      </div>
    </div>

    <div v-else class="flex items-center gap-1.5 text-xs text-dimmed" data-testid="cache-rate-idle">
      <span class="font-mono">—</span>
      <span class="text-[11px]">{{ t('admin.accounts.cacheRate.noTraffic', { window: windowShortLabel }) }}</span>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, toRef } from 'vue'
import { useI18n } from 'vue-i18n'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import { useDelayedLoading } from '@/composables/useDelayedLoading'
import type { AccountCacheStats, AccountCacheWindowMinutes } from '@/types'
import { formatCompactNumber } from '@/utils/format'

const LOW_CACHE_THRESHOLD = 0.30
const WARN_CACHE_THRESHOLD = 0.60
const LOW_SAMPLE_THRESHOLD = 5

const props = withDefaults(
  defineProps<{
    stats?: AccountCacheStats | null
    windowMinutes?: AccountCacheWindowMinutes
    groupLabel?: string | null
    loading?: boolean
    error?: string | null
    compact?: boolean
  }>(),
  {
    stats: null,
    windowMinutes: 5,
    groupLabel: null,
    loading: false,
    error: null,
    compact: false
  }
)

const { t } = useI18n()

const hasData = computed(() => props.stats !== null && props.stats !== undefined)
const showSkeleton = useDelayedLoading(toRef(props, 'loading'), {
  delayMs: 180,
  hasData
})

const hasActivity = computed(() => (props.stats?.requests ?? 0) > 0 && props.stats?.cache_rate != null)
const cacheRatio = computed(() => {
  const raw = props.stats?.cache_rate
  if (raw == null || !Number.isFinite(raw)) return null
  return Math.max(0, Math.min(1, raw))
})

const isLowSample = computed(() => {
  const reqs = props.stats?.requests ?? 0
  return reqs > 0 && reqs < LOW_SAMPLE_THRESHOLD
})

const isLowCacheAlert = computed(() => {
  if (isLowSample.value || cacheRatio.value == null) return false
  return cacheRatio.value < LOW_CACHE_THRESHOLD
})

const percentRounded = computed(() => (cacheRatio.value == null ? 0 : Math.round(cacheRatio.value * 100)))

const formattedCacheRate = computed(() => {
  if (cacheRatio.value == null) return '—'
  return `${(cacheRatio.value * 100).toFixed(1)}%`
})

const formattedRequestHitRate = computed(() => {
  const raw = props.stats?.request_hit_rate
  if (raw == null || !Number.isFinite(raw)) return '—'
  return `${(Math.max(0, Math.min(1, raw)) * 100).toFixed(1)}%`
})

const formattedRequestHitShort = computed(() => {
  const raw = props.stats?.request_hit_rate
  if (raw == null || !Number.isFinite(raw)) return ''
  return t('admin.accounts.cacheRate.hitShort', { pct: Math.round(Math.max(0, Math.min(1, raw)) * 100) })
})

const compactRequestsLabel = computed(() =>
  t('admin.accounts.cacheRate.requestsShort', {
    count: formatCompactNumber(props.stats?.requests ?? 0, { allowBillions: false })
  })
)

const barWidth = computed(() => {
  if (cacheRatio.value == null || cacheRatio.value <= 0) return '0%'
  return `${Math.max(3, Math.min(100, cacheRatio.value * 100)).toFixed(1)}%`
})

const rateTone = computed(() => {
  if (isLowSample.value) {
    return {
      valueClass: 'text-default',
      plainTextClass: 'text-default',
      barClass: 'bg-slate-400 dark:bg-slate-500'
    }
  }
  const ratio = cacheRatio.value ?? 0
  if (ratio >= WARN_CACHE_THRESHOLD) {
    return {
      valueClass: 'text-emerald-600 dark:text-emerald-400',
      plainTextClass: 'text-emerald-600 dark:text-emerald-400',
      barClass: 'bg-emerald-500 dark:bg-emerald-400'
    }
  }
  if (ratio >= LOW_CACHE_THRESHOLD) {
    return {
      valueClass: 'text-amber-600 dark:text-amber-400',
      plainTextClass: 'text-amber-600 dark:text-amber-400',
      barClass: 'bg-amber-500 dark:bg-amber-400'
    }
  }
  return {
    valueClass: 'rounded-md bg-rose-500/10 px-1.5 py-0.5 text-rose-600 ring-1 ring-inset ring-rose-500/20 dark:bg-rose-500/15 dark:text-rose-400 dark:ring-rose-400/25',
    plainTextClass: 'text-rose-600 dark:text-rose-400',
    barClass: 'bg-rose-500 dark:bg-rose-400'
  }
})

const windowShortLabel = computed(() => (props.windowMinutes === 60 ? '1h' : `${props.windowMinutes}m`))

const tooltipTitle = computed(() =>
  t('admin.accounts.cacheRate.detailTitle', { window: windowShortLabel.value })
)

const scopeLabel = computed(() =>
  props.groupLabel
    ? t('admin.accounts.cacheRate.scopeGroup', { group: props.groupLabel })
    : t('admin.accounts.cacheRate.scopeAll')
)
</script>
