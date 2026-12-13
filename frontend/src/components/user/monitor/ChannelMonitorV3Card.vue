<template>
  <article class="channel-signal-card group relative z-0 flex flex-col overflow-visible rounded-[20px] p-5 text-left transition-[border-color,box-shadow] duration-150 hover:z-20">
    <header class="channel-signal-card__header flex items-start gap-3">
      <span
        class="channel-signal-card__provider grid h-10 w-10 shrink-0 place-items-center rounded-[12px] ring-1 ring-black/6 dark:ring-white/[0.08]"
        :class="providerGradient(row.platform)"
      >
        <ProviderIcon :provider="row.platform" :size="20" />
      </span>
      <div class="min-w-0 flex-1">
        <div
          class="channel-signal-card__name truncate text-[15px] leading-snug font-semibold text-highlighted"
          :title="groupLabel"
        >
          {{ groupLabel }}
        </div>
        <div class="channel-signal-card__meta mt-1.5 flex min-w-0 flex-wrap items-center gap-1.5">
          <span
            v-if="showPlatformBadge"
            class="rounded-md px-2 py-0.5 text-[11px] leading-4 font-medium"
            :class="providerBadgeClass(row.platform)"
          >
            {{ providerLabel(row.platform) }}
          </span>
          <span class="rounded-md bg-slate-100 px-2 py-0.5 font-mono text-[11px] leading-4 font-medium tabular-nums text-slate-700 ring-1 ring-slate-200/80 dark:bg-white/[0.06] dark:text-neutral-300 dark:ring-white/[0.08]">
            {{ t('channelMonitorV3.userRate') }} {{ formattedUserRate }}
          </span>
          <GroupRateSignals :signals="signals" />
        </div>
      </div>
      <div
        v-if="healthStatusBadge || (showWatchBell && row.group_id != null && row.group_id > 0)"
        class="ml-auto flex shrink-0 items-center gap-1.5"
      >
        <span
          v-if="healthStatusBadge"
          data-testid="channel-status-health-pill"
          :data-health="latestHealthOverall"
          class="inline-flex items-center rounded-md px-2.5 py-0.5 text-[11px] leading-5 font-semibold whitespace-nowrap"
          :class="healthStatusBadge.toneClass"
        >
          {{ healthStatusBadge.label }}
        </span>
        <GroupWatchBellButton
          v-if="showWatchBell && row.group_id != null && row.group_id > 0"
          class="shrink-0"
          :platform="row.platform"
          :subscribed="subscribed"
          :pending="watchPending"
          :disabled="watchDisabled"
          :group-name="groupLabel"
          @toggle="emit('toggle-watch', row.group_id)"
        />
      </div>
    </header>

    <div class="channel-signal-card__metrics mt-4 grid grid-cols-3 gap-2 sm:gap-2.5">
      <div class="channel-signal-card__metric rounded-[14px] border border-slate-200/80 bg-slate-50/95 px-2.5 py-2 sm:px-3 sm:py-2.5 dark:border-white/[0.07] dark:bg-black/35">
        <div class="text-[11px] font-medium tracking-wide text-dimmed">{{ t('channelMonitorV3.cacheRate') }}</div>
        <div class="mt-1.5 font-mono text-[16px] leading-tight font-bold tabular-nums sm:text-[18px]" :class="cacheRateClass">{{ cacheRate }}</div>
      </div>
      <div class="channel-signal-card__metric rounded-[14px] border border-slate-200/80 bg-slate-50/95 px-2.5 py-2 sm:px-3 sm:py-2.5 dark:border-white/[0.07] dark:bg-black/35">
        <div class="text-[11px] font-medium tracking-wide text-dimmed">{{ t('channelMonitorV3.successRate') }}</div>
        <div class="mt-1.5 font-mono text-[16px] leading-tight font-bold tabular-nums sm:text-[18px]" :class="availabilityClass">{{ successRate }}</div>
      </div>
      <div class="channel-signal-card__metric rounded-[14px] border border-slate-200/80 bg-slate-50/95 px-2.5 py-2 sm:px-3 sm:py-2.5 dark:border-white/[0.07] dark:bg-black/35">
        <div class="text-[11px] font-medium tracking-wide text-dimmed">{{ t('channelMonitorV3.ttft') }}</div>
        <div class="mt-1.5 font-mono text-[16px] leading-tight font-bold tabular-nums text-highlighted sm:text-[18px]">{{ ttft }}</div>
      </div>
    </div>

    <ChannelMonitorV3Timeline
      class="channel-signal-card__timeline mt-4"
      :buckets="row.buckets"
      :countdown-seconds="countdownSeconds"
      :length="timelineLength"
      :anchor-bucket-start="anchorBucketStart"
      :bucket-seconds="bucketSeconds"
    >
      <template v-if="canShowQualityCheck" #legend-extra>
        <button
          type="button"
          data-testid="quality-history-toggle"
          :aria-expanded="qualityExpanded"
          class="channel-quality-toggle inline-flex cursor-pointer items-center gap-1 rounded-md border px-2 py-0.5 text-[11px] leading-4 font-medium transition-colors"
          :class="qualityExpanded
            ? 'border-emerald-500/45 bg-emerald-500/18 text-emerald-700 dark:border-emerald-400/45 dark:bg-emerald-500/20 dark:text-emerald-200'
            : 'border-emerald-500/30 bg-emerald-500/10 text-emerald-700 hover:border-emerald-500/50 hover:bg-emerald-500/15 dark:border-emerald-400/30 dark:bg-emerald-500/10 dark:text-emerald-300 dark:hover:border-emerald-400/50 dark:hover:bg-emerald-500/18'"
          @click="qualityExpanded = !qualityExpanded"
        >
          <svg
            class="h-2.5 w-2.5 shrink-0 transition-transform duration-150 motion-reduce:transition-none"
            :class="{ 'rotate-90': qualityExpanded }"
            viewBox="0 0 10 10"
            fill="none"
            aria-hidden="true"
          >
            <path
              d="M3 2.1L7.6 5L3 7.9V2.1Z"
              stroke="currentColor"
              stroke-width="1.25"
              stroke-linejoin="round"
            />
          </svg>
          <span>{{ t('channelMonitorV3.qualityCheckToggle') }}</span>
        </button>
      </template>
      <template #legend-right>
        <ChannelMonitorCardCountdown />
      </template>
    </ChannelMonitorV3Timeline>

    <Transition name="channel-quality-collapse">
      <div
        v-if="qualityExpanded && canShowQualityCheck"
        data-testid="quality-history-panel"
        class="channel-signal-quality-panel mt-3 rounded-[14px] border border-slate-200/80 bg-slate-50/90 p-3 dark:border-white/[0.08] dark:bg-black/30"
      >
        <ChannelMonitorV3QualityHistory
          :group-id="row.group_id ?? undefined"
          :enabled="row.quality_enabled ?? false"
          embedded
        />
      </div>
    </Transition>
  </article>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { MonitorMatrixRow } from '@/api/channelMonitorV2'
import { availabilityTextClass, cacheTextClass, formatMonitorMs, formatMonitorPercent } from '@/features/channel-monitor-v2/monitorFormat'
import type { GroupSignalSource } from '@/utils/groupRateSignals'
import { providerGradient, useChannelMonitorFormat } from '@/composables/useChannelMonitorFormat'
import GroupRateSignals from '@/components/common/GroupRateSignals.vue'
import ProviderIcon from './ProviderIcon.vue'
import GroupWatchBellButton from './GroupWatchBellButton.vue'
import ChannelMonitorCardCountdown from './ChannelMonitorCardCountdown.vue'
import ChannelMonitorV3Timeline from './ChannelMonitorV3Timeline.vue'
import ChannelMonitorV3QualityHistory from './ChannelMonitorV3QualityHistory.vue'

const props = withDefaults(defineProps<{
  row: MonitorMatrixRow
  countdownSeconds?: number
  timelineLength: number
  anchorBucketStart?: string
  bucketSeconds?: number
  userRateMultiplier?: number | null
  showPlatformBadge?: boolean
  /** Display hints of the group (recent rate change, new group) from GET /groups/available. */
  signals?: GroupSignalSource | null
  showWatchBell?: boolean
  subscribed?: boolean
  watchPending?: boolean
  watchDisabled?: boolean
}>(), {
  showPlatformBadge: true,
  signals: null,
  showWatchBell: true,
  subscribed: false,
  watchPending: false,
  watchDisabled: false,
})

const emit = defineEmits<{
  'toggle-watch': [groupId: number]
}>()
const { t } = useI18n()
const { providerLabel, providerBadgeClass } = useChannelMonitorFormat()

const qualityExpanded = ref(false)
const canShowQualityCheck = computed(() => Boolean(props.row.quality_enabled && props.row.group_id && props.row.group_id > 0))

watch(
  [() => props.row.group_id, () => props.row.quality_enabled],
  ([nextGroupId, nextEnabled], [prevGroupId]) => {
    if (nextGroupId !== prevGroupId || !nextEnabled) {
      qualityExpanded.value = false
    }
  },
)

const groupLabel = computed(() => props.row.group_name || t('channelMonitorV3.unknownGroup'))
const formattedUserRate = computed(() => {
  const value = props.userRateMultiplier
  return typeof value === 'number' && Number.isFinite(value) ? `${value.toFixed(2)}x` : '-'
})
const latestBucket = computed(() => [...props.row.buckets]
  .filter(bucket => bucket.bucket_start && bucket.metrics)
  .sort((a, b) => Date.parse(a.bucket_start) - Date.parse(b.bucket_start))
  .at(-1))
const latestMetrics = computed(() => latestBucket.value?.metrics ?? props.row.metrics)
const latestHealthOverall = computed(() => latestBucket.value?.health?.overall ?? props.row.health?.overall)

const healthStatusBadge = computed(() => {
  switch (latestHealthOverall.value) {
    case 'healthy':
      return {
        label: t('channelMonitorV3.statusNormal'),
        toneClass: 'bg-emerald-500/12 text-emerald-700 ring-1 ring-emerald-500/25 dark:bg-emerald-500/15 dark:text-emerald-300 dark:ring-emerald-400/25',
      }
    case 'warning':
      return {
        label: t('channelMonitorV3.warning'),
        toneClass: 'bg-amber-500/12 text-amber-700 ring-1 ring-amber-500/25 dark:bg-amber-500/15 dark:text-amber-300 dark:ring-amber-400/25',
      }
    case 'critical':
      return {
        label: t('channelMonitorV3.critical'),
        toneClass: 'bg-rose-500/12 text-rose-700 ring-1 ring-rose-500/25 dark:bg-rose-500/15 dark:text-rose-300 dark:ring-rose-400/25',
      }
    default:
      return null
  }
})

const cacheRate = computed(() => formatMonitorPercent(latestMetrics.value.cache_rate))
const cacheRateClass = computed(() => cacheTextClass(latestMetrics.value.cache_rate))
const availabilityPercent = computed(() => (1 - latestMetrics.value.error_rate) * 100)
const successRate = computed(() => formatMonitorPercent(availabilityPercent.value / 100))
const availabilityClass = computed(() => availabilityTextClass(availabilityPercent.value))
const ttft = computed(() => formatMonitorMs(latestMetrics.value.ttft.p50_ms))
</script>

<style scoped>
.channel-quality-collapse-enter-active {
  transition: opacity 160ms var(--motion-out, cubic-bezier(0.23, 1, 0.32, 1)), transform 180ms var(--motion-out, cubic-bezier(0.23, 1, 0.32, 1));
}

.channel-quality-collapse-leave-active {
  transition: opacity 120ms var(--motion-out, cubic-bezier(0.23, 1, 0.32, 1)), transform 120ms var(--motion-out, cubic-bezier(0.23, 1, 0.32, 1));
}

.channel-quality-collapse-enter-from,
.channel-quality-collapse-leave-to {
  opacity: 0;
  transform: translateY(-4px);
}

@media (prefers-reduced-motion: reduce) {
  .channel-quality-collapse-enter-active,
  .channel-quality-collapse-leave-active {
    transition: opacity 100ms ease;
  }

  .channel-quality-collapse-enter-from,
  .channel-quality-collapse-leave-to {
    transform: none;
  }
}
</style>
