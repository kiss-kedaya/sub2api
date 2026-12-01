<template>
  <div class="flex min-w-0 flex-1 items-start justify-between gap-3">
    <!-- Left: name + description -->
    <div
      class="flex min-w-0 flex-1 flex-col items-start"
      :title="description || undefined"
    >
      <!-- Row 1: platform badge (name bold) -->
      <div class="flex flex-wrap items-center gap-1.5">
        <GroupBadge
          :name="name"
          :platform="platform"
          :subscription-type="subscriptionType"
          :show-rate="false"
          class="groupOptionItemBadge"
        />
        <span
          v-if="isSelfOperated"
          class="inline-flex items-center rounded-md bg-indigo-50 px-1.5 py-0.5 text-[10px] font-medium text-indigo-700 dark:bg-indigo-900/30 dark:text-indigo-300"
        >
          {{ t('keys.selfOperatedBadge') }}
        </span>
        <span
          v-if="isSelfOperated && selfOperatedFundingMode"
          class="inline-flex items-center rounded-md px-1.5 py-0.5 text-[10px] font-medium"
          :class="selfOperatedFundingMode === 'bonus_only'
            ? 'bg-emerald-50 text-emerald-700 dark:bg-emerald-900/30 dark:text-emerald-300'
            : 'bg-sky-50 text-sky-700 dark:bg-sky-900/30 dark:text-sky-300'"
        >
          {{ selfOperatedFundingMode === 'bonus_only' ? t('keys.fundingModeBonusOnly') : t('keys.fundingModeBalanceOnly') }}
        </span>
      </div>
      <!-- Row 2: description with top spacing -->
      <span
        v-if="description"
        class="mt-1.5 w-full whitespace-pre-line wrap-anywhere text-left text-xs leading-relaxed text-muted line-clamp-3"
      >
        {{ description }}
      </span>
    </div>

    <!-- Right: rate pill + checkmark (vertically centered to first row) -->
    <div class="flex shrink-0 items-center gap-2 pt-0.5">
      <!-- The whole row is one button/option, so the hints are a passive badge here (no nested control). -->
      <GroupRateSignals :signals="signals" :show-rate-change="showRateChange" :interactive="false" />
      <div class="flex shrink-0 flex-col items-end gap-1">
        <!-- Rate pill (platform color) -->
        <span v-if="rateMultiplier !== undefined" :class="['inline-flex items-center gap-1.5 whitespace-nowrap rounded-full px-3 py-1 text-xs font-semibold', ratePillClass]">
          <template v-if="hasCustomRate">
            <span class="mr-1 line-through opacity-50">{{ rateMultiplier }}x</span>
            <span class="font-bold">{{ userRateMultiplier }}x</span>
          </template>
          <template v-else>
            {{ rateMultiplier }}x {{ t('admin.groups.rateLabel') }}
          </template>
          <!--
            Health dot: the same colour as this group's newest bar in /monitor.
            Rendered inside the pill so it tracks the badge's baseline instead of
            floating on its own, and ringed in the pill's own surface so the two
            never bleed into each other.
          -->
          <span
            v-if="statusClass"
            class="size-1.5 shrink-0 rounded-full ring-2 ring-(--ui-bg)/80"
            :class="statusClass"
            :title="statusTitle || undefined"
            :aria-label="statusTitle || undefined"
            data-testid="group-option-status-dot"
          />
        </span>
        <span
          v-if="hasPeakRate"
          class="inline-flex items-center whitespace-nowrap rounded-full bg-amber-50 px-3 py-1 text-xs font-semibold text-amber-700 dark:bg-amber-900/20 dark:text-amber-300"
          :title="peakRateTitle"
        >
          {{ peakRateText }}
        </span>
      </div>
      <!-- Checkmark -->
      <svg
        v-if="showCheckmark && selected"
        class="h-4 w-4 shrink-0 text-primary-600 dark:text-primary-400"
        fill="none"
        stroke="currentColor"
        viewBox="0 0 24 24"
        stroke-width="2"
      >
        <path stroke-linecap="round" stroke-linejoin="round" d="M5 13l4 4L19 7" />
      </svg>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import GroupBadge from './GroupBadge.vue'
import GroupRateSignals from './GroupRateSignals.vue'
import type { GroupSignalSource } from '@/utils/groupRateSignals'
import type { SubscriptionType, GroupPlatform } from '@/types'
import { useAppStore } from '@/stores/app'
import { formatPeakRateWindow, serverTimezoneLabel } from '@/utils/peak-rate'

const { t } = useI18n()

interface Props {
  name: string
  platform: GroupPlatform
  subscriptionType?: SubscriptionType
  rateMultiplier?: number
  userRateMultiplier?: number | null
  peakRateEnabled?: boolean
  peakStart?: string
  peakEnd?: string
  peakRateMultiplier?: number
  description?: string | null
  selected?: boolean
  showCheckmark?: boolean
  /** Display hints (recent rate change, new group) from GET /groups/available. */
  signals?: GroupSignalSource | null
  /** False for subscription groups, whose pill shows no per-token rate. */
  showRateChange?: boolean
  /**
   * Tailwind background class for the health dot, taken from this group's newest
   * bar in /monitor. Null hides the dot entirely (monitor has no data yet).
   */
  statusClass?: string | null
  /** Tooltip for the health dot, e.g. the same text the bar shows. */
  statusTitle?: string | null
  isSelfOperated?: boolean
  selfOperatedFundingMode?: 'bonus_only' | 'balance_only' | null
}

const props = withDefaults(defineProps<Props>(), {
  subscriptionType: 'standard',
  selected: false,
  showCheckmark: true,
  userRateMultiplier: null,
  peakRateEnabled: false,
  signals: null,
  showRateChange: true,
  statusClass: null,
  statusTitle: null,
  isSelfOperated: false,
  selfOperatedFundingMode: null
})

// Whether user has a custom rate different from default
const hasCustomRate = computed(() => {
  return (
    props.userRateMultiplier !== null &&
    props.userRateMultiplier !== undefined &&
    props.rateMultiplier !== undefined &&
    props.userRateMultiplier !== props.rateMultiplier
  )
})

const appStore = useAppStore()

const hasPeakRate = computed(() => {
  return Boolean(props.peakRateEnabled && props.peakStart && props.peakEnd)
})

const peakRateText = computed(() => {
  return formatPeakRateWindow(
    {
      peak_rate_enabled: props.peakRateEnabled,
      peak_start: props.peakStart,
      peak_end: props.peakEnd,
      peak_rate_multiplier: props.peakRateMultiplier
    },
    serverTimezoneLabel(appStore.cachedPublicSettings?.server_utc_offset)
  )
})

const peakRateTitle = computed(() => {
  return t('common.peakRateTooltip', { window: peakRateText.value })
})

// Rate pill color matches platform badge color
const ratePillClass = computed(() => {
  switch (props.platform) {
    case 'anthropic':
      return 'bg-amber-50 text-amber-700 dark:bg-amber-900/20 dark:text-amber-400'
    case 'openai':
      return 'bg-green-50 text-green-700 dark:bg-green-900/20 dark:text-green-400'
    case 'gemini':
      return 'bg-sky-50 text-sky-700 dark:bg-sky-900/20 dark:text-sky-400'
    default: // antigravity and others
      return 'bg-violet-50 text-violet-700 dark:bg-violet-900/20 dark:text-violet-400'
  }
})
</script>

<style scoped>
/* Bold the group name inside GroupBadge when used in dropdown option */
.groupOptionItemBadge :deep(span.truncate) {
  font-weight: 600;
}
</style>
