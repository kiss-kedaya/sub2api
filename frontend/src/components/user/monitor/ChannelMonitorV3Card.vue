<template>
  <article class="channel-signal-card group relative z-0 flex flex-col overflow-visible rounded-xl border border-default bg-default p-5 text-left shadow-(--app-shadow-card) transition-[border-color,box-shadow] duration-150 hover:border-accented dark:border-accented/85 dark:hover:border-accented">
    <header class="channel-signal-card__header flex items-start gap-3">
      <span
        class="channel-signal-card__provider grid h-10 w-10 shrink-0 place-items-center rounded-xl ring-1 ring-default dark:ring-accented/85"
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
          <span class="rounded-md bg-elevated px-2 py-0.5 font-mono text-[11px] leading-4 font-medium tabular-nums text-toned ring-1 ring-default dark:ring-accented/85">
            {{ t('channelMonitorV3.userRate') }} {{ formattedUserRate }}
          </span>
          <GroupRateSignals :signals="signals" />
        </div>
      </div>
      <div
        v-if="showWatchBell && row.group_id != null && row.group_id > 0"
        class="ml-auto flex shrink-0 items-center"
      >
        <GroupWatchBellButton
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
      <div class="channel-signal-card__metric rounded-xl border border-default bg-muted/85 px-2.5 py-2 sm:px-3 sm:py-2.5 dark:border-accented/85 dark:bg-muted">
        <div class="text-[11px] font-medium tracking-wide text-dimmed">{{ t('channelMonitorV3.cacheRate') }}</div>
        <div class="mt-1.5 font-mono text-[16px] leading-tight font-bold tabular-nums sm:text-[18px]" :class="cacheRateClass">{{ cacheRate }}</div>
      </div>
      <div class="channel-signal-card__metric rounded-xl border border-default bg-muted/85 px-2.5 py-2 sm:px-3 sm:py-2.5 dark:border-accented/85 dark:bg-muted">
        <div class="text-[11px] font-medium tracking-wide text-dimmed">{{ t('channelMonitorV3.successRate') }}</div>
        <div class="mt-1.5 font-mono text-[16px] leading-tight font-bold tabular-nums sm:text-[18px]" :class="availabilityClass">{{ successRate }}</div>
      </div>
      <div class="channel-signal-card__metric rounded-xl border border-default bg-muted/85 px-2.5 py-2 sm:px-3 sm:py-2.5 dark:border-accented/85 dark:bg-muted">
        <div class="text-[11px] font-medium tracking-wide text-dimmed">{{ t('channelMonitorV3.ttft') }}</div>
        <div class="mt-1.5 font-mono text-[16px] leading-tight font-bold tabular-nums text-highlighted sm:text-[18px]">{{ ttft }}</div>
      </div>
    </div>

    <ChannelMonitorV3Timeline
      class="channel-signal-card__timeline mt-4"
      :buckets="row.buckets"
      :length="timelineLength"
      :anchor-bucket-start="anchorBucketStart"
      :bucket-seconds="bucketSeconds"
    >
      <template v-if="canShowQualityCheck" #legend-extra>
        <UButton
          type="button"
          color="success"
          :variant="qualityExpanded ? 'subtle' : 'soft'"
          size="xs"
          data-testid="quality-history-toggle"
          :aria-expanded="qualityExpanded"
          class="channel-quality-toggle rounded-md px-2 py-0.5 text-[11px] leading-4 font-medium ring-1 ring-inset"
          :class="qualityExpanded
            ? 'ring-emerald-500/45 dark:ring-emerald-400/45'
            : 'ring-emerald-500/30 hover:ring-emerald-500/50 dark:ring-emerald-400/30 dark:hover:ring-emerald-400/50'"
          @click="qualityExpanded = !qualityExpanded"
        >
          <UIcon
            name="i-kubai-chevron-right"
            class="size-3 shrink-0 transition-transform duration-150 motion-reduce:transition-none"
            :class="{ 'rotate-90': qualityExpanded }"
            aria-hidden="true"
          />
          <span>{{ t('channelMonitorV3.qualityCheckToggle') }}</span>
        </UButton>
      </template>
      <template #legend-right>
        <ChannelMonitorCardCountdown />
      </template>
    </ChannelMonitorV3Timeline>

    <Transition name="channel-quality-collapse">
      <div
        v-if="qualityExpanded && canShowQualityCheck"
        data-testid="quality-history-panel"
        class="channel-signal-quality-panel mt-3 rounded-xl border border-default bg-muted/85 p-3 dark:border-accented/85 dark:bg-muted"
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
import {
  availabilityTextClass,
  cacheTextClass,
  formatMonitorMs,
  formatMonitorPercent,
  metricHasCacheSamples,
} from '@/features/channel-monitor-v2/monitorFormat'
import type { GroupSignalSource } from '@/utils/groupRateSignals'
import { formatMultiplier } from '@/utils/formatters'
import { providerGradient, useChannelMonitorFormat } from '@/composables/useChannelMonitorFormat'
import GroupRateSignals from '@/components/common/GroupRateSignals.vue'
import ProviderIcon from './ProviderIcon.vue'
import GroupWatchBellButton from './GroupWatchBellButton.vue'
import ChannelMonitorCardCountdown from './ChannelMonitorCardCountdown.vue'
import ChannelMonitorV3Timeline from './ChannelMonitorV3Timeline.vue'
import ChannelMonitorV3QualityHistory from './ChannelMonitorV3QualityHistory.vue'

const props = withDefaults(defineProps<{
  row: MonitorMatrixRow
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
  return typeof value === 'number' && Number.isFinite(value) ? `${formatMultiplier(value)}x` : '-'
})
const latestBucket = computed(() => [...props.row.buckets]
  .filter(bucket => bucket.bucket_start && bucket.metrics)
  .sort((a, b) => Date.parse(a.bucket_start) - Date.parse(b.bucket_start))
  .at(-1))
const latestMetrics = computed(() => latestBucket.value?.metrics ?? props.row.metrics)

const hasSamples = computed(() => latestMetrics.value.has_samples !== false)
const hasCacheSamples = computed(() => hasSamples.value && metricHasCacheSamples(latestMetrics.value))
const cacheRate = computed(() => (hasCacheSamples.value ? formatMonitorPercent(latestMetrics.value.cache_rate) : '-'))
const cacheRateClass = computed(() => cacheTextClass(hasCacheSamples.value ? latestMetrics.value.cache_rate : null))
const availabilityPercent = computed(() => (hasSamples.value ? (1 - latestMetrics.value.error_rate) * 100 : null))
const successRate = computed(() => (availabilityPercent.value != null ? formatMonitorPercent(availabilityPercent.value / 100) : '-'))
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
