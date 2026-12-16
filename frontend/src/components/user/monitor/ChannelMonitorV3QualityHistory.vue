<template>
  <div
    v-if="enabled && groupId"
    class="channel-signal-quality-history"
    :class="embedded ? '' : 'mt-3 border-t border-default pt-3'"
    data-testid="channel-quality-history"
  >
    <div class="channel-signal-timeline__legend mb-1.5 flex items-center justify-between text-[10px] font-semibold uppercase tracking-widest text-dimmed">
      <span>{{ t('monitorCommon.qualityHistoryTitle', { n: events.length }) }}</span>
      <span v-if="degradedCount" class="tabular-nums text-red-700 dark:text-red-400/90">
        {{ t('monitorCommon.qualityHistoryDegradedCount', { n: degradedCount }) }}
      </span>
    </div>

    <div v-if="loading" class="pb-1 text-[10px] text-dimmed">{{ t('monitorCommon.qualityHistoryLoading') }}</div>
    <div v-else-if="loadFailed" class="pb-1 text-[10px] text-red-700 dark:text-red-400/90">{{ t('monitorCommon.qualityHistoryFailed') }}</div>
    <div v-else-if="!events.length" class="pb-1 text-[10px] text-dimmed">{{ t('monitorCommon.qualityHistoryEmpty') }}</div>

    <div
      v-else
      ref="stripRef"
      class="quality-history-strip flex flex-wrap justify-start gap-1.5"
      @mouseleave="handleStripMouseLeave"
    >
      <button
        v-for="event in events"
        :key="event.id"
        type="button"
        class="quality-history-chip"
        :class="[event.status === 'degraded' ? 'is-degraded' : 'is-pass', { 'is-active': hoveredEventId === event.id }]"
        :data-testid="`quality-history-chip-${event.id}`"
        :aria-label="chipLabel(event)"
        :aria-expanded="hovered && hoveredEventId === event.id"
        @mouseenter="hoverEvent(event.id, $event)"
        @focus="hoverEvent(event.id, $event)"
        @blur="handleChipBlur"
        @click="toggleEvent(event.id, $event)"
      >
        <span class="quality-history-chip__dot" aria-hidden="true" />
        <span class="quality-history-chip__time tabular-nums">{{ formatChipTime(event.created_at) }}</span>
      </button>
    </div>

    <Teleport to="body">
      <Transition name="v3-timeline-tooltip">
        <div
          v-if="hovered && hoveredEvent"
          class="quality-history-popover rounded-xl"
          :data-placement="popoverPosition.placement"
          :style="popoverStyle"
          role="tooltip"
          data-testid="quality-history-popover"
        >
          <div class="quality-history-popover__head">
            <span
              class="font-semibold"
              :class="hoveredEvent.status === 'degraded' ? 'text-red-400' : 'text-emerald-400'"
            >
              {{ hoveredEvent.status === 'degraded' ? t('monitorCommon.qualityHistoryDegraded') : t('monitorCommon.qualityHistoryPass') }}
            </span>
            <span class="font-mono tabular-nums text-amber-300/90" data-testid="quality-history-event-id">#{{ hoveredEvent.id }}</span>
            <span>{{ t(isStructuredQualityAudit(hoveredEvent) ? 'monitorCommon.qualityDeepAudit' : 'monitorCommon.qualityVisualCheck') }}</span>
            <span class="tabular-nums text-white/80">{{ formatFullTime(hoveredEvent.created_at) }}</span>
            <span v-if="hoveredEvent.model_id && !isStructuredQualityAudit(hoveredEvent)" class="min-w-0 truncate font-mono text-white/60">{{ hoveredEvent.model_id }}</span>
          </div>
          <div
            v-if="hoveredEvent.status === 'degraded' && hoveredEvent.error_message"
            class="quality-history-popover__reason"
          >
            {{ hoveredEvent.error_message }}
          </div>
          <div v-if="isStructuredQualityAudit(hoveredEvent)" class="space-y-2 p-3 text-xs text-white/90" data-testid="quality-audit-summary">
            <div class="tabular-nums">{{ t('monitorCommon.qualityAuditTotal') }}: {{ hoveredEvent.audit_summary?.score ?? '—' }} / 100</div>
            <div class="wrap-anywhere" data-testid="quality-tested-model">{{ t('monitorCommon.qualityAuditTestedModel') }}: {{ hoveredEvent.model_id || '—' }}</div>
            <div class="wrap-anywhere" data-testid="quality-actual-model">{{ t('monitorCommon.qualityAuditActualModel') }}: {{ hoveredEvent.audit_summary?.candidate_model || '—' }}</div>
            <div v-for="section in (hoveredEvent.audit_summary?.sections || []).filter(section => section.name !== 'fingerprint')" :key="section.name" class="flex justify-between gap-3">
              <span>{{ t(`monitorCommon.qualitySections.${section.name}`) }}</span>
              <span class="min-w-0 wrap-anywhere tabular-nums text-right">
                {{ section.status || '—' }}
                <template v-if="section.score != null"> · {{ section.score }}</template>
              </span>
            </div>
          </div>
          <div v-else class="quality-history-popover__viewport rounded-lg">
            <div v-if="artworkState === 'loading'" class="grid h-full place-items-center text-[10px] text-white/60">
              {{ t('monitorCommon.qualityArtworkLoading') }}
            </div>
            <div v-else-if="artworkState === 'failed'" class="grid h-full place-items-center text-[10px] text-red-300">
              {{ t('monitorCommon.qualityArtworkFailed') }}
            </div>
            <iframe
              v-else-if="artworkState === 'ready' && artworkHtml"
              class="quality-history-popover__frame"
              :srcdoc="artworkHtml"
              sandbox=""
              referrerpolicy="no-referrer"
              title="quality-check artwork"
              data-testid="quality-history-artwork"
            />
          </div>
        </div>
      </Transition>
    </Teleport>
  </div>
</template>

<script lang="ts">
import type { MonitorQualityEvent } from '@/api/channelMonitorV2'

const QUALITY_HISTORY_STALE_MS = 30_000
const QUALITY_HISTORY_MAX_AGE_MS = 2 * 60_000
const inflightQualityRequests = new Map<number, { generation: number; promise: Promise<MonitorQualityEvent[]> }>()
</script>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { getQualityArtwork, getQualityEvents } from '@/api/channelMonitorV2'
import {
  getViewCacheEntry,
  getViewCacheGeneration,
  isViewCacheGenerationCurrent,
  setViewCache,
} from '@/utils/viewCache'

const props = withDefaults(defineProps<{
  groupId?: number
  enabled?: boolean
  embedded?: boolean
}>(), {
  groupId: undefined,
  enabled: false,
  embedded: false,
})

const { t, locale } = useI18n()
const stripRef = ref<HTMLElement | null>(null)
const events = ref<MonitorQualityEvent[]>([])
const loading = ref(false)
const loadFailed = ref(false)
const hovered = ref(false)
const pinned = ref(false)
const pinnedEventId = ref<number | null>(null)
const hoveredEventId = ref<number | null>(null)
const popoverPosition = ref<{ left: number; top: number; x: string; placement: 'top' | 'bottom' }>({
  left: 0,
  top: 0,
  x: '-50%',
  placement: 'top',
})
const artworkHtml = ref('')
const artworkState = ref<'idle' | 'loading' | 'ready' | 'failed'>('idle')

const artworkCache = new Map<number, string>()
let artworkAbort: AbortController | null = null

const hoveredEvent = computed(() =>
  hoveredEventId.value === null ? null : events.value.find((event) => event.id === hoveredEventId.value) ?? null,
)
const degradedCount = computed(() => events.value.filter((event) => event.status === 'degraded').length)
const hasMultipleDays = computed(() => {
  let firstDayKey: string | null = null
  for (const event of events.value) {
    const date = new Date(event.created_at)
    if (Number.isNaN(date.getTime())) continue
    const dayKey = `${date.getFullYear()}-${date.getMonth()}-${date.getDate()}`
    if (firstDayKey === null) {
      firstDayKey = dayKey
    } else if (dayKey !== firstDayKey) {
      return true
    }
  }
  return false
})
let loadGeneration = 0

function parseTime(value?: string): number {
  const ts = Date.parse(value ?? '')
  return Number.isFinite(ts) ? ts : -Infinity
}

function qualityHistoryCacheKey(groupId: number): string {
  return `user:monitor:v3:quality:${groupId}`
}

function fetchQualityEventsDeduped(groupId: number, cacheGen: number): Promise<MonitorQualityEvent[]> {
  const existing = inflightQualityRequests.get(groupId)
  if (existing && existing.generation === cacheGen) {
    return existing.promise
  }
  const promise = getQualityEvents(groupId, 30).finally(() => {
    const current = inflightQualityRequests.get(groupId)
    if (current?.promise === promise) {
      inflightQualityRequests.delete(groupId)
    }
  })
  inflightQualityRequests.set(groupId, { generation: cacheGen, promise })
  return promise
}

async function load({ silent = false, force = false }: { silent?: boolean; force?: boolean } = {}) {
  const generation = ++loadGeneration
  const groupId = props.groupId
  if (!props.enabled || !groupId) {
    events.value = []
    return
  }

  const cacheKey = qualityHistoryCacheKey(groupId)
  let effectiveSilent = silent
  if (!force) {
    const cached = getViewCacheEntry<MonitorQualityEvent[]>(cacheKey)
    if (cached) {
      events.value = cached.data
      loadFailed.value = false
      loading.value = false
      if (!cached.isStale) {
        return
      }
      effectiveSilent = true
    }
  }

  const cacheGen = getViewCacheGeneration()
  if (!effectiveSilent) {
    loading.value = true
    loadFailed.value = false
  }
  try {
    const list = await fetchQualityEventsDeduped(groupId, cacheGen)
    if (generation !== loadGeneration || !isViewCacheGenerationCurrent(cacheGen)) return
    loadFailed.value = false
    // Order newest first so the most recent quality checks appear at the front.
    const sorted = Array.isArray(list)
      ? [...list].sort((a, b) => parseTime(b.created_at) - parseTime(a.created_at) || b.id - a.id)
      : []
    setViewCache(cacheKey, sorted, {
      generation: cacheGen,
      staleTimeMs: QUALITY_HISTORY_STALE_MS,
      maxAgeMs: QUALITY_HISTORY_MAX_AGE_MS,
    })
    events.value = sorted
  } catch {
    if (generation !== loadGeneration || !isViewCacheGenerationCurrent(cacheGen)) return
    if (effectiveSilent && events.value.length > 0) return
    loadFailed.value = true
    events.value = []
  } finally {
    if (generation === loadGeneration) loading.value = false
  }
}

watch(
  [() => props.groupId, () => props.enabled],
  ([nextGroupId, nextEnabled], prev) => {
    const prevGroupId = prev?.[0]
    if (nextGroupId !== prevGroupId || !nextEnabled) {
      clearHover()
    }
    void load()
  },
  { immediate: true },
)

const chipTimeFormatter = computed(() => new Intl.DateTimeFormat(locale.value || undefined, { hour: '2-digit', minute: '2-digit' }))
const fullTimeFormatter = computed(() => new Intl.DateTimeFormat(locale.value || undefined, { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' }))
function formatChipTime(value: string) {
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return '--:--'
  if (hasMultipleDays.value) {
    const pad = (n: number) => String(n).padStart(2, '0')
    return `${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}`
  }
  return chipTimeFormatter.value.format(date)
}

function formatFullTime(value: string) {
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return '-'
  return fullTimeFormatter.value.format(date)
}

function chipLabel(event: MonitorQualityEvent) {
  const status = event.status === 'degraded' ? t('monitorCommon.qualityHistoryDegraded') : t('monitorCommon.qualityHistoryPass')
  return `#${event.id} · ${formatFullTime(event.created_at)} · ${status}`
}

function positionPopover(event?: Event) {
  const target = event?.currentTarget
  if (!(target instanceof HTMLElement) || typeof window === 'undefined') return
  const rect = target.getBoundingClientRect()
  const viewportGutter = 16
  const maxWidth = Math.min(360, window.innerWidth - viewportGutter * 2)
  const center = rect.left + rect.width / 2
  const placement: 'top' | 'bottom' = rect.top < 260 ? 'bottom' : 'top'
  const top = placement === 'bottom' ? rect.bottom + 8 : rect.top - 8
  if (center + maxWidth / 2 > window.innerWidth - viewportGutter) {
    popoverPosition.value = { left: window.innerWidth - viewportGutter, top, x: '-100%', placement }
  } else if (center - maxWidth / 2 < viewportGutter) {
    popoverPosition.value = { left: viewportGutter, top, x: '0%', placement }
  } else {
    popoverPosition.value = { left: center, top, x: '-50%', placement }
  }
}

function hoverEvent(eventId: number, event?: Event) {
  positionPopover(event)
  hovered.value = true
  hoveredEventId.value = eventId
  const current = events.value.find((item) => item.id === eventId)
  if (current) void loadArtwork(current)
}

function toggleEvent(eventId: number, event?: Event) {
  if (pinned.value && pinnedEventId.value === eventId) {
    clearHover()
    return
  }
  pinned.value = true
  pinnedEventId.value = eventId
  hoverEvent(eventId, event)
}

function handleStripMouseLeave() {
  if (!pinned.value) clearHover()
}

function handleChipBlur() {
  if (!pinned.value) clearHover()
}

function clearHover() {
  pinned.value = false
  pinnedEventId.value = null
  hovered.value = false
  hoveredEventId.value = null
  artworkAbort?.abort()
  artworkAbort = null
  artworkState.value = 'idle'
  artworkHtml.value = ''
}

function handleDocumentKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape' && hovered.value) {
    clearHover()
  }
}

function handleDocumentPointerDown(event: PointerEvent) {
  if (!hovered.value) return
  const target = event.target as Node | null
  if (target && stripRef.value?.contains(target)) return
  clearHover()
}

function handleWindowScroll() {
  if (hovered.value) clearHover()
}

function isStructuredQualityAudit(event: MonitorQualityEvent): boolean {
  if (event.audit_summary) return true
  const provider = (event.quality_provider || '').trim().toLowerCase()
  return Boolean(provider) && provider !== 'pelican'
}

async function loadArtwork(event: MonitorQualityEvent) {
  if (isStructuredQualityAudit(event)) {
    artworkAbort?.abort()
    artworkAbort = null
    artworkState.value = 'idle'
    artworkHtml.value = ''
    return
  }
  if (!props.groupId) return
  const cached = artworkCache.get(event.id)
  if (cached !== undefined) {
    artworkHtml.value = cached
    artworkState.value = cached ? 'ready' : 'failed'
    return
  }
  artworkAbort?.abort()
  const controller = new AbortController()
  artworkAbort = controller
  artworkState.value = 'loading'
  artworkHtml.value = ''
  try {
    const html = await getQualityArtwork(props.groupId, event.id, controller.signal)
    artworkCache.set(event.id, html)
    if (artworkCache.size > 30) artworkCache.delete(artworkCache.keys().next().value!)
    if (artworkAbort !== controller) return
    artworkHtml.value = html
    artworkState.value = html ? 'ready' : 'failed'
  } catch (error) {
    const name = (error as { name?: string } | null)?.name
    if (name === 'CanceledError' || name === 'AbortError') return
    if (artworkAbort !== controller) return
    artworkState.value = 'failed'
  }
}

let refreshTimer: ReturnType<typeof setInterval> | undefined
onMounted(() => {
  refreshTimer = setInterval(() => {
    if (props.enabled && !loading.value && !hovered.value && document.visibilityState !== 'hidden') {
      void load({ silent: true, force: true })
    }
  }, 60000)
  document.addEventListener('keydown', handleDocumentKeydown)
  document.addEventListener('pointerdown', handleDocumentPointerDown)
  window.addEventListener('scroll', handleWindowScroll, true)
})
onBeforeUnmount(() => {
  loadGeneration++
  if (refreshTimer) clearInterval(refreshTimer)
  artworkAbort?.abort()
  document.removeEventListener('keydown', handleDocumentKeydown)
  document.removeEventListener('pointerdown', handleDocumentPointerDown)
  window.removeEventListener('scroll', handleWindowScroll, true)
})

const popoverStyle = computed(() => ({
  '--tooltip-left': `${popoverPosition.value.left}px`,
  '--tooltip-top': `${popoverPosition.value.top}px`,
  '--tooltip-x': popoverPosition.value.x,
  '--tooltip-y': popoverPosition.value.placement === 'bottom' ? '0%' : '-100%',
}))
</script>

<style scoped>
.quality-history-strip {
  max-height: 3.25rem;
  overflow: auto;
}

.quality-history-chip {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  border: 1px solid rgb(148 163 184 / 0.35);
  border-radius: 999px;
  background: rgb(248 250 252 / 0.9);
  padding: 2px 7px;
  font-size: 10px;
  font-weight: 600;
  color: rgb(71 85 105);
  cursor: crosshair;
  transition: transform 150ms var(--motion-out, cubic-bezier(0.23, 1, 0.32, 1)), border-color 150ms var(--motion-out, cubic-bezier(0.23, 1, 0.32, 1)), opacity 150ms var(--motion-out, cubic-bezier(0.23, 1, 0.32, 1));
}

.dark .quality-history-chip {
  border-color: rgb(255 255 255 / 0.12);
  background: rgb(255 255 255 / 0.05);
  color: rgb(226 232 240);
}

.quality-history-chip.is-active {
  border-color: var(--ui-border-accented, #94a3b8);
}

.dark .quality-history-chip.is-active {
  border-color: rgb(148 163 184 / 0.9);
}

@media (hover: hover) and (pointer: fine) {
  .quality-history-chip.is-active {
    transform: translateY(-1px);
  }
}

.quality-history-chip__dot {
  width: 6px;
  height: 6px;
  border-radius: 999px;
}

.quality-history-chip.is-pass .quality-history-chip__dot {
  background: rgb(16 185 129);
}

.quality-history-chip.is-degraded .quality-history-chip__dot {
  background: rgb(239 68 68);
}

.quality-history-chip.is-degraded {
  border-color: rgb(248 113 113 / 0.55);
  color: rgb(185 28 28);
}

.dark .quality-history-chip.is-degraded {
  border-color: rgb(248 113 113 / 0.55);
  background: rgb(127 29 29 / 0.25);
  color: rgb(252 165 165);
}

.quality-history-popover {
  position: fixed;
  left: var(--tooltip-left, 50%);
  top: var(--tooltip-top, 0px);
  z-index: 50;
  width: max-content;
  max-width: min(360px, calc(100vw - 32px));
  transform: translateX(var(--tooltip-x, -50%)) translateY(var(--tooltip-y, -100%));
  border: 1px solid rgb(255 255 255 / 0.14);
  background: rgb(15 23 42 / 0.96);
  padding: 8px 10px;
  color: rgb(248 250 252);
  box-shadow: var(--app-shadow-popover, 0 14px 30px rgb(15 23 42 / 0.35));
  pointer-events: none;
}

.quality-history-popover__head {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 4px 8px;
  font-size: 10px;
  line-height: 1.4;
}

.quality-history-popover__reason {
  margin-top: 4px;
  max-width: 320px;
  font-size: 10px;
  line-height: 1.45;
  color: rgb(252 165 165);
}

.quality-history-popover__viewport {
  position: relative;
  width: min(320px, calc(100vw - 56px));
  aspect-ratio: 320 / 213;
  height: auto;
  margin-top: 6px;
  overflow: hidden;
  background: #fff;
}

.quality-history-popover__frame {
  position: absolute;
  inset: 0;
  width: 300%;
  height: 300%;
  border: 0;
  background: #fff;
  transform: scale(0.333333);
  transform-origin: top left;
}

@media (prefers-reduced-motion: reduce) {
  .quality-history-chip {
    transition: border-color 120ms ease, opacity 120ms ease;
  }

  .quality-history-chip.is-active {
    transform: none;
  }
}
</style>
