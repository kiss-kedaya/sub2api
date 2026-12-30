<template>
  <div class="channel-signal-timeline mt-4">
    <div class="channel-signal-timeline__legend mb-2 flex min-h-[22px] items-center justify-between gap-2 text-[11px] font-medium text-dimmed">
      <div class="flex min-w-0 flex-wrap items-center gap-2">
        <span class="whitespace-nowrap">{{ t('monitorCommon.history60pts', { n: length }) }}</span>
        <slot name="legend-extra" />
      </div>
      <span v-if="typeof countdownSeconds === 'number'" class="shrink-0 whitespace-nowrap tabular-nums">
        {{ t('monitorCommon.nextUpdateIn', { n: countdownSeconds }) }}
      </span>
      <slot v-else name="legend-right" />
    </div>

    <div ref="barsRef" class="v3-timeline-bars" @mouseleave="handleBarsMouseLeave">
      <div
        v-for="(bar, index) in displayBars"
        :key="bar.key"
        class="v3-bar-slot"
        @mouseenter="setHoveredBar(index, $event)"
      >
        <button
          type="button"
          class="v3-bar-hitbox"
          :class="{
            'is-active': hoveredBarIndex === index,
            'is-neighbor': hasActiveBar && barDistance(index) === 1,
            'is-pressed': hasActiveBar && barDistance(index) > 0,
          }"
          :aria-label="bar.title || '-'"
          :aria-expanded="hoveredBarIndex === index && Boolean(bar.title)"
          @focus="setHoveredBar(index, $event)"
          @blur="handleBarBlur"
          @click="toggleHoveredBar(index, $event)"
        >
          <span class="v3-bar-visual" aria-hidden="true">
            <span
              v-if="bar.colorClass"
              class="v3-soft-glass-bar"
              :class="bar.colorClass"
              :style="{ height: `${bar.heightPct}%` }"
            />
          </span>
        </button>
      </div>
    </div>

    <Teleport to="body">
      <Transition name="v3-timeline-tooltip">
        <div
          v-if="activeTooltipBar && activeTooltipBar.title"
          class="v3-timeline-tooltip rounded-xl"
          :class="{
            'is-clamped': tooltipPosition.x !== '-50%',
            'is-bottom': tooltipPosition.placement === 'bottom',
          }"
          :data-placement="tooltipPosition.placement"
          role="tooltip"
          :style="tooltipStyle"
        >
          {{ activeTooltipBar.title }}
        </div>
      </Transition>
    </Teleport>

    <div class="channel-signal-timeline__axis mt-1.5 flex justify-between text-[10px] font-medium uppercase tracking-wider text-dimmed">
      <span>{{ t('monitorCommon.past') }}</span>
      <span>{{ t('monitorCommon.now') }}</span>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { MonitorMatrixBucket } from '@/api/channelMonitorV2'
import {
  formatMonitorMs,
  formatMonitorPercent,
  metricHasCacheSamples,
  monitorBarClass,
} from '@/features/channel-monitor-v2/monitorFormat'

const props = withDefaults(defineProps<{
  buckets?: MonitorMatrixBucket[]
  countdownSeconds?: number
  length?: number
  anchorBucketStart?: string
  bucketSeconds?: number
}>(), {
  buckets: () => [],
  length: 18,
})

const { t, locale } = useI18n()
const barsRef = ref<HTMLElement | null>(null)
const hoveredBarIndex = ref<number | null>(null)
const pinnedBarIndex = ref<number | null>(null)
const tooltipPosition = ref<{ left: number; top: number; x: string; placement: 'top' | 'bottom' }>({
  left: 0,
  top: 0,
  x: '-50%',
  placement: 'top',
})

function setHoveredBar(index: number, event?: Event) {
  hoveredBarIndex.value = index
  const target = event?.currentTarget
  if (!(target instanceof HTMLElement) || typeof window === 'undefined') return

  const rect = target.getBoundingClientRect()
  const viewportGutter = 16
  const maxTooltipWidth = Math.min(360, window.innerWidth - viewportGutter * 2)
  const center = rect.left + rect.width / 2
  const placement: 'top' | 'bottom' = rect.top < 96 ? 'bottom' : 'top'
  const top = placement === 'bottom' ? rect.bottom + 8 : rect.top - 8
  if (center + maxTooltipWidth / 2 > window.innerWidth - viewportGutter) {
    tooltipPosition.value = { left: window.innerWidth - viewportGutter, top, x: '-100%', placement }
  } else if (center - maxTooltipWidth / 2 < viewportGutter) {
    tooltipPosition.value = { left: viewportGutter, top, x: '0%', placement }
  } else {
    tooltipPosition.value = { left: center, top, x: '-50%', placement }
  }
}

function toggleHoveredBar(index: number, event?: Event) {
  if (!displayBars.value[index]?.title) {
    clearHoveredBar()
    return
  }
  if (pinnedBarIndex.value === index) {
    clearHoveredBar()
    return
  }
  pinnedBarIndex.value = index
  setHoveredBar(index, event)
}

function handleBarsMouseLeave() {
  if (pinnedBarIndex.value === null) clearHoveredBar()
}

function handleBarBlur() {
  if (pinnedBarIndex.value === null) clearHoveredBar()
}

function clearHoveredBar() {
  pinnedBarIndex.value = null
  hoveredBarIndex.value = null
}

function handleDocumentKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape' && hoveredBarIndex.value !== null) {
    clearHoveredBar()
  }
}

function handleDocumentPointerDown(event: PointerEvent) {
  if (hoveredBarIndex.value === null) return
  const target = event.target as Node | null
  if (target && barsRef.value?.contains(target)) return
  clearHoveredBar()
}

function handleWindowScroll() {
  if (hoveredBarIndex.value !== null) clearHoveredBar()
}

let listenersAttached = false

function attachGlobalListeners() {
  if (listenersAttached || typeof document === 'undefined' || typeof window === 'undefined') return
  listenersAttached = true
  document.addEventListener('keydown', handleDocumentKeydown)
  document.addEventListener('pointerdown', handleDocumentPointerDown)
  window.addEventListener('scroll', handleWindowScroll, true)
}

function detachGlobalListeners() {
  if (!listenersAttached || typeof document === 'undefined' || typeof window === 'undefined') return
  listenersAttached = false
  document.removeEventListener('keydown', handleDocumentKeydown)
  document.removeEventListener('pointerdown', handleDocumentPointerDown)
  window.removeEventListener('scroll', handleWindowScroll, true)
}

watch(
  hoveredBarIndex,
  (next) => {
    if (next !== null) attachGlobalListeners()
    else detachGlobalListeners()
  },
  { flush: 'sync' },
)

onBeforeUnmount(() => {
  detachGlobalListeners()
})

function barDistance(index: number) {
  return hoveredBarIndex.value === null ? 0 : Math.abs(index - hoveredBarIndex.value)
}

const STATUS_STYLE = {
  healthy: { colorClass: 'bg-emerald-500', heightPct: 100 },
  warning: { colorClass: 'bg-amber-500', heightPct: 65 },
  critical: { colorClass: 'bg-red-500', heightPct: 35 },
  unknown: { colorClass: 'bg-accented', heightPct: 15 },
} as const

interface TimelineBar {
  key: string
  colorClass: string
  heightPct: number
  title: string
}

function formatBucketTime(value: string) {
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return '-'
  return new Intl.DateTimeFormat(locale.value || undefined, {
    month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit',
  }).format(date)
}

const displayBars = computed<TimelineBar[]>(() => {
  const real = [...props.buckets]
    .filter(bucket => Number.isFinite(Date.parse(bucket.bucket_start)))
    .sort((a, b) => Date.parse(a.bucket_start) - Date.parse(b.bucket_start))
  const anchor = Date.parse(props.anchorBucketStart ?? '')
  const step = (props.bucketSeconds ?? 0) * 1000
  const aligned = Number.isFinite(anchor) && anchor > 0 && Number.isFinite(step) && step > 0
  // All groups share the latest known bucket at NOW. Keep each bucket in its
  // time slot, including gaps before a new group and missing interior/current buckets.
  // Older callers without valid timing fall back to right-aligned history.
  const bars: TimelineBar[] = Array.from({ length: props.length }, (_, index) => ({
    key: `empty-${index}`, colorClass: '', heightPct: 0, title: '',
  }))

  for (const [offset, bucket] of real.entries()) {
    const index = aligned
      ? props.length - 1 - Math.round((anchor - Date.parse(bucket.bucket_start)) / step)
      : props.length - real.length + offset
    if (index < 0 || index >= props.length) continue
    // Ascending traversal lets the newer bucket win any slot collision.
    const hasSamples = bucket.metrics.has_samples !== false
    const hasCacheSamples = hasSamples && metricHasCacheSamples(bucket.metrics)
    const state = !hasSamples
      ? 'unknown'
      : (bucket.health.overall === 'healthy' || bucket.health.overall === 'warning' || bucket.health.overall === 'critical'
        ? bucket.health.overall
        : 'unknown')
    const availabilityPercent = hasSamples ? (1 - bucket.metrics.error_rate) * 100 : null
    const cacheRateForBar = hasCacheSamples ? bucket.metrics.cache_rate : null
    // Only the cache rate decides the black band; every other rate keeps the
    // availability colour scale exactly as before.
    const style = state === 'unknown'
      ? { ...STATUS_STYLE.unknown }
      : {
          ...(STATUS_STYLE[state]),
          colorClass: monitorBarClass(cacheRateForBar, availabilityPercent),
        }
    bars[index] = {
      key: bucket.bucket_start,
      ...style,
      title: t('channelMonitorV3.timelineTooltip', {
        time: formatBucketTime(bucket.bucket_start),
        availability: hasSamples ? formatMonitorPercent(1 - bucket.metrics.error_rate, locale.value || 'zh-CN') : '-',
        cache: hasCacheSamples ? formatMonitorPercent(bucket.metrics.cache_rate, locale.value || 'zh-CN') : '-',
        ttft: formatMonitorMs(bucket.metrics.ttft.p50_ms),
      }),
    }
  }

  // Empty slots draw nothing and have no tooltip; grey still means an existing
  // bucket with insufficient samples, never missing history.
  return bars
})

const activeTooltipBar = computed(() =>
  hoveredBarIndex.value !== null ? (displayBars.value[hoveredBarIndex.value] ?? null) : null,
)
const hasActiveBar = computed(() => Boolean(activeTooltipBar.value?.colorClass))

const tooltipStyle = computed(() => ({
  '--tooltip-left': `${tooltipPosition.value.left}px`,
  '--tooltip-top': `${tooltipPosition.value.top}px`,
  '--tooltip-x': tooltipPosition.value.x,
  '--tooltip-y': tooltipPosition.value.placement === 'bottom' ? '0%' : '-100%',
}))
</script>

<style scoped>
.v3-soft-glass-bar {
	display: block;
	width: 100%;
	min-height: 3px;
	border-radius: 4px;
	transform-origin: bottom;
}

.v3-timeline-bars {
	display: flex;
	position: relative;
	height: 20px;
	width: 100%;
	gap: 5px;
	isolation: isolate;
}

@media (max-width: 639px) {
	.v3-timeline-bars {
		gap: 3px;
	}
}

.v3-bar-slot {
	position: relative;
	display: flex;
	align-items: flex-end;
	min-width: 0;
	height: 100%;
	flex: 1 1 0%;
}

.v3-bar-hitbox {
	position: relative;
	display: flex;
	align-items: flex-end;
	width: 100%;
	height: 100%;
	min-width: 0;
	padding: 0;
	border: 0;
	background: transparent;
	cursor: crosshair;
	appearance: none;
}

.v3-bar-visual {
	display: flex;
	align-items: flex-end;
	width: 100%;
	height: 100%;
	opacity: 1;
	pointer-events: none;
	transition: opacity 120ms var(--motion-out, cubic-bezier(0.23, 1, 0.32, 1));
}

.v3-bar-hitbox:focus-visible {
	outline: 2px solid var(--ui-primary, #155dfc);
	outline-offset: 2px;
	border-radius: 4px;
}

.v3-bar-hitbox.is-pressed .v3-bar-visual {
	opacity: 0.48;
}

.v3-bar-hitbox.is-neighbor .v3-bar-visual {
	opacity: 0.7;
}

.v3-bar-hitbox.is-active .v3-bar-visual {
	opacity: 1;
}

.v3-bar-hitbox.is-active .v3-soft-glass-bar {
	filter: saturate(1.14) brightness(1.08);
	box-shadow: inset 0 0 0 1px rgb(255 255 255 / 0.42);
}

.v3-timeline-tooltip {
	position: fixed;
	left: var(--tooltip-left, 50%);
	top: var(--tooltip-top, 0px);
	z-index: 50;
	width: max-content;
	max-width: min(360px, calc(100vw - 32px));
	transform: translateX(var(--tooltip-x, -50%)) translateY(var(--tooltip-y, -100%));
	border: 1px solid var(--ui-border);
	background: var(--ui-bg);
	padding: 8px 12px;
	color: var(--ui-text-highlighted);
	font-size: 11.5px;
	font-weight: 500;
	font-variant-numeric: tabular-nums;
	line-height: 1.45;
	letter-spacing: 0;
	white-space: normal;
	box-shadow: var(--app-shadow-popover, 0 12px 28px -8px rgb(15 23 42 / 0.16));
	pointer-events: none;
}

.v3-timeline-tooltip::after {
	position: absolute;
	left: 50%;
	bottom: -4px;
	width: 7px;
	height: 7px;
	transform: translateX(-50%) rotate(45deg);
	border-right: 1px solid var(--ui-border);
	border-bottom: 1px solid var(--ui-border);
	background: var(--ui-bg);
	content: '';
}

.v3-timeline-tooltip.is-bottom::after {
	top: -4px;
	bottom: auto;
	border-right: 0;
	border-bottom: 0;
	border-top: 1px solid var(--ui-border);
	border-left: 1px solid var(--ui-border);
}

.v3-timeline-tooltip.is-clamped::after {
	display: none;
}

.v3-timeline-tooltip-enter-active {
	transition: opacity 110ms var(--motion-out, cubic-bezier(0.23, 1, 0.32, 1)), transform 120ms var(--motion-out, cubic-bezier(0.23, 1, 0.32, 1));
}

.v3-timeline-tooltip-leave-active {
	transition: opacity 80ms var(--motion-out, cubic-bezier(0.23, 1, 0.32, 1));
}

.v3-timeline-tooltip-enter-from {
	opacity: 0;
	transform: translateX(var(--tooltip-x, -50%)) translateY(calc(var(--tooltip-y, -100%) + 3px));
}

.v3-timeline-tooltip-leave-to {
	opacity: 0;
}

@media (prefers-reduced-motion: reduce) {
  .v3-bar-visual {
    transition: opacity 100ms ease;
  }

  .v3-timeline-tooltip-enter-active,
  .v3-timeline-tooltip-leave-active {
    transition: opacity 100ms ease;
  }

  .v3-timeline-tooltip-enter-from {
    transform: translateX(var(--tooltip-x, -50%)) translateY(var(--tooltip-y, -100%));
  }
}
</style>
