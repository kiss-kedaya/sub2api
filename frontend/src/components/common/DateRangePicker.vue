<template>
  <div class="relative">
    <UPopover
      v-if="!isMobileSheet"
      v-model:open="isOpen"
      :content="{ align: 'start', collisionPadding: 8 }"
      :ui="{ content: 'z-50 max-w-[calc(100vw-1rem)] overflow-hidden' }"
    >
      <UButton
        color="neutral"
        variant="outline"
        icon="i-lucide-calendar"
        :class="['group w-full max-w-full max-md:min-h-11 data-[state=open]:bg-elevated', triggerClass]"
        data-test="date-range-trigger"
      >
        <span class="truncate font-medium tabular-nums" :title="displayValue">{{ displayValue }}</span>
        <template #trailing>
          <UIcon
            name="i-lucide-chevron-down"
            class="size-5 shrink-0 text-dimmed transition-transform duration-200 ease-out group-data-[state=open]:rotate-180"
          />
        </template>
      </UButton>

      <template #content>
        <div
          class="flex max-h-[min(76dvh,calc(100dvh-6.5rem))] max-w-[calc(100vw-1rem)] flex-col overflow-y-auto overscroll-contain max-sm:divide-y max-sm:divide-default sm:max-h-none sm:flex-row sm:items-stretch sm:overflow-visible sm:divide-x sm:divide-default"
          data-test="date-range-panel"
        >
          <!-- Quick presets -->
          <div class="grid grid-cols-2 gap-1 p-2 sm:flex sm:flex-col sm:justify-center sm:gap-0 sm:p-0">
            <UButton
              v-for="preset in presets"
              :key="preset.value"
              color="neutral"
              variant="ghost"
              data-test="date-range-preset"
              :aria-pressed="isPresetActive(preset) ? 'true' : 'false'"
              :class="['justify-center [@media(pointer:coarse)]:min-h-11 sm:justify-start sm:rounded-none sm:px-4', isPresetActive(preset) ? 'bg-elevated font-medium text-highlighted' : 'text-muted hover:bg-elevated/50']"
              :label="t(preset.labelKey)"
              truncate
              @click="selectPreset(preset)"
            />
          </div>

          <div class="flex min-w-0 flex-col">
            <UCalendar
              v-model="calendarRange"
              v-model:placeholder="calendarPlaceholder"
              range
              class="p-2"
              :number-of-months="monthsShown"
              :max-value="calendarMax"
            />

            <!-- Exact range (with seconds when includeTime) -->
            <div :class="['flex gap-2 px-3 pb-3 pt-1 max-sm:sticky max-sm:bottom-0 max-sm:border-t max-sm:border-default max-sm:bg-default max-sm:pt-2.5', includeTime ? 'flex-col' : 'items-end']">
              <UFormField :label="t('dates.startDate')" class="min-w-0 flex-1">
                <UInput
                  :type="includeTime ? 'datetime-local' : 'date'"
                  :step="includeTime ? 1 : undefined"
                  :aria-label="t('dates.startDate')"
                  :model-value="localStartDate"
                  :max="localEndDate || maximumDate"
                  class="w-full"
                  @update:model-value="setStart"
                />
              </UFormField>
              <UFormField :label="t('dates.endDate')" class="min-w-0 flex-1">
                <UInput
                  :type="includeTime ? 'datetime-local' : 'date'"
                  :step="includeTime ? 1 : undefined"
                  :aria-label="t('dates.endDate')"
                  :model-value="localEndDate"
                  :min="localStartDate"
                  :max="maximumDate"
                  class="w-full"
                  @update:model-value="setEnd"
                />
              </UFormField>
              <div :class="includeTime ? 'flex justify-end' : 'shrink-0'">
                <UButton
                  color="primary"
                  :label="t('dates.apply')"
                  :disabled="!validRange"
                  data-test="date-range-apply"
                  @click="apply"
                />
              </div>
            </div>
          </div>
        </div>
      </template>
    </UPopover>

    <!-- Mobile (<=639px) bottom sheet -->
    <template v-else>
      <UButton
        color="neutral"
        variant="outline"
        icon="i-lucide-calendar"
        :class="['group w-full max-w-full min-h-11', isOpen && 'bg-elevated', triggerClass]"
        data-test="date-range-trigger"
        @click="isOpen = !isOpen"
      >
        <span class="truncate font-medium tabular-nums" :title="displayValue">{{ displayValue }}</span>
        <template #trailing>
          <UIcon
            name="i-lucide-chevron-down"
            :class="['size-5 shrink-0 text-dimmed transition-transform duration-200 ease-out', isOpen && 'rotate-180']"
          />
        </template>
      </UButton>

      <UDrawer
        v-model:open="isOpen"
        :title="t('dates.selectDateRange')"
        :ui="{
          overlay: 'z-[70]',
          content: 'z-[70] max-h-[90dvh]',
          body: 'flex min-h-0 flex-1 flex-col overflow-hidden p-0',
          footer: 'border-t border-default bg-default px-4 py-3 pb-[max(0.75rem,env(safe-area-inset-bottom))]'
        }"
      >
        <template #body>
          <div class="flex min-h-0 flex-1 flex-col overflow-y-auto overscroll-contain divide-y divide-default" data-test="date-range-panel">
            <div class="grid grid-cols-2 gap-1.5 p-3">
              <UButton
                v-for="preset in presets"
                :key="preset.value"
                color="neutral"
                variant="ghost"
                data-test="date-range-preset"
                :aria-pressed="isPresetActive(preset) ? 'true' : 'false'"
                :class="['min-h-11 justify-center', isPresetActive(preset) ? 'bg-elevated font-medium text-highlighted' : 'text-muted']"
                :label="t(preset.labelKey)"
                truncate
                @click="selectPreset(preset)"
              />
            </div>

            <div class="flex min-w-0 flex-col p-2">
              <UCalendar
                v-model="calendarRange"
                v-model:placeholder="calendarPlaceholder"
                range
                class="mx-auto p-1"
                :number-of-months="1"
                :max-value="calendarMax"
              />
            </div>

            <div class="flex flex-col gap-2.5 p-3">
              <UFormField :label="t('dates.startDate')" class="min-w-0">
                <UInput
                  :type="includeTime ? 'datetime-local' : 'date'"
                  :step="includeTime ? 1 : undefined"
                  :aria-label="t('dates.startDate')"
                  :model-value="localStartDate"
                  :max="localEndDate || maximumDate"
                  class="w-full"
                  :ui="{ base: 'min-h-11 text-base' }"
                  @update:model-value="setStart"
                />
              </UFormField>
              <UFormField :label="t('dates.endDate')" class="min-w-0">
                <UInput
                  :type="includeTime ? 'datetime-local' : 'date'"
                  :step="includeTime ? 1 : undefined"
                  :aria-label="t('dates.endDate')"
                  :model-value="localEndDate"
                  :min="localStartDate"
                  :max="maximumDate"
                  class="w-full"
                  :ui="{ base: 'min-h-11 text-base' }"
                  @update:model-value="setEnd"
                />
              </UFormField>
            </div>
          </div>
        </template>

        <template #footer>
          <div class="flex items-center gap-2">
            <UButton
              color="primary"
              variant="solid"
              class="min-h-11 flex-1 justify-center"
              :label="t('dates.apply')"
              :disabled="!validRange"
              data-test="date-range-apply"
              @click="apply"
            />
          </div>
        </template>
      </UDrawer>
    </template>
  </div>
</template>
<script setup lang="ts">
import { ref, shallowRef, computed, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useMediaQuery } from '@vueuse/core'
import { CalendarDate, getLocalTimeZone, today as calendarToday } from '@internationalized/date'

interface DatePreset {
  labelKey: string
  value: string
  getRange: () => { start: string; end: string }
}

interface Props {
  startDate: string
  endDate: string
  includeTime?: boolean
  triggerClass?: string
}

interface Emits {
  (e: 'update:startDate', value: string): void
  (e: 'update:endDate', value: string): void
  (e: 'change', range: { startDate: string; endDate: string; preset: string | null }): void
}

const props = withDefaults(defineProps<Props>(), { includeTime: false, triggerClass: '' })
const emit = defineEmits<Emits>()

const { t, locale } = useI18n()

const isOpen = ref(false)
// Bumped whenever the popover opens or a relative preset refreshes so midnight
// boundaries never stay frozen in cached computeds on long-lived tabs.
const nowTick = ref(Date.now())

const normalizeInput = (value: string, end = false): string => {
  if (!props.includeTime || !value) return value
  if (!value.includes('T')) return value + (end ? 'T23:59:59' : 'T00:00:00')
  return value.length === 16 ? value + ':00' : value.slice(0, 19)
}

// Helper function to format date to YYYY-MM-DD using local timezone
const formatDateToString = (date: Date): string => {
  const year = date.getFullYear()
  const month = String(date.getMonth() + 1).padStart(2, '0')
  const day = String(date.getDate()).padStart(2, '0')
  return `${year}-${month}-${day}`
}

const formatTimestamp = (date: Date): string => {
  const time = [date.getHours(), date.getMinutes(), date.getSeconds()]
    .map(value => String(value).padStart(2, '0')).join(':')
  return `${formatDateToString(date)}T${time}`
}

const getTodayString = (): string => formatDateToString(new Date())

const daysAgo = (days: number) => {
  const d = new Date()
  d.setDate(d.getDate() - days)
  return formatDateToString(d)
}

// Tomorrow's date - used for max date to handle timezone differences
// When user is in a timezone behind the server, "today" on server might be "tomorrow" locally
const tomorrow = computed(() => {
  void nowTick.value
  const d = new Date()
  d.setDate(d.getDate() + 1)
  return formatDateToString(d)
})

const maximumDate = computed(() => normalizeInput(tomorrow.value, true))

const presets: DatePreset[] = [
  { labelKey: 'dates.today', value: 'today', getRange: () => { const todayStr = getTodayString(); return { start: todayStr, end: todayStr } } },
  {
    labelKey: 'dates.yesterday',
    value: 'yesterday',
    getRange: () => {
      const yesterday = daysAgo(1)
      return { start: yesterday, end: yesterday }
    }
  },
  {
    labelKey: 'dates.last24Hours',
    value: 'last24Hours',
    getRange: () => {
      const end = new Date()
      const start = new Date(end.getTime() - 24 * 60 * 60 * 1000)
      return {
        start: props.includeTime ? formatTimestamp(start) : formatDateToString(start),
        end: props.includeTime ? formatTimestamp(end) : formatDateToString(end)
      }
    }
  },
  { labelKey: 'dates.last7Days', value: '7days', getRange: () => ({ start: daysAgo(6), end: getTodayString() }) },
  { labelKey: 'dates.last14Days', value: '14days', getRange: () => ({ start: daysAgo(13), end: getTodayString() }) },
  { labelKey: 'dates.last30Days', value: '30days', getRange: () => ({ start: daysAgo(29), end: getTodayString() }) },
  {
    labelKey: 'dates.thisMonth',
    value: 'thisMonth',
    getRange: () => {
      const now = new Date()
      return { start: formatDateToString(new Date(now.getFullYear(), now.getMonth(), 1)), end: getTodayString() }
    }
  },
  {
    labelKey: 'dates.lastMonth',
    value: 'lastMonth',
    getRange: () => {
      const now = new Date()
      const start = formatDateToString(new Date(now.getFullYear(), now.getMonth() - 1, 1))
      const end = formatDateToString(new Date(now.getFullYear(), now.getMonth(), 0))
      return { start, end }
    }
  }
]

const ROLLING_24H_MS = 24 * 60 * 60 * 1000
const ROLLING_24H_JITTER_MS = 2000

const detectPreset = (start: string, end: string): string | null => {
  for (const preset of presets) {
    const range = preset.getRange()
    if (normalizeInput(range.start) === start && normalizeInput(range.end, true) === end) {
      return preset.value
    }
  }
  // Parent components compute the default 24h timestamp window before child mount
  // or sibling-picker prop sync; crossing a 1s wall-clock boundary must not drop
  // the active last24Hours preset and silently disable refreshActivePreset().
  if (props.includeTime && start && end) {
    const startMs = new Date(start).getTime()
    const endMs = new Date(end).getTime()
    if (
      Number.isFinite(startMs) &&
      Number.isFinite(endMs) &&
      endMs - startMs === ROLLING_24H_MS &&
      Math.abs(Date.now() - endMs) <= ROLLING_24H_JITTER_MS
    ) {
      return 'last24Hours'
    }
  }
  return null
}

// Committed state drives the trigger label; draft state lives strictly inside
// the open panel so dismissing without clicking Apply never leaves a lie on
// the trigger button.
const committedStartDate = ref(normalizeInput(props.startDate))
const committedEndDate = ref(normalizeInput(props.endDate, true))
const committedPreset = ref<string | null>(detectPreset(committedStartDate.value, committedEndDate.value))

const localStartDate = ref(committedStartDate.value)
const localEndDate = ref(committedEndDate.value)
const activePreset = ref<string | null>(committedPreset.value)

const validRange = computed(() => {
  const start = new Date(localStartDate.value).getTime()
  const end = new Date(localEndDate.value).getTime()
  return Number.isFinite(start) && Number.isFinite(end) && start <= end
})

const displayValue = computed(() => {
  if (committedPreset.value) {
    const preset = presets.find((p) => p.value === committedPreset.value)
    if (preset) return t(preset.labelKey)
  }

  if (committedStartDate.value && committedEndDate.value) {
    if (committedStartDate.value === committedEndDate.value) {
      return formatDate(committedStartDate.value)
    }
    return `${formatDate(committedStartDate.value)} - ${formatDate(committedEndDate.value)}`
  }

  return t('dates.selectDateRange')
})

const formatDate = (dateStr: string): string => {
  const date = new Date(dateStr.includes('T') ? dateStr : dateStr + 'T00:00:00')
  const dateLocale = locale.value === 'zh' ? 'zh-CN' : 'en-US'
  if (props.includeTime) {
    return date.toLocaleString(dateLocale, {
      year: 'numeric', month: '2-digit', day: '2-digit',
      hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false,
    })
  }
  return date.toLocaleDateString(dateLocale, { month: 'short', day: 'numeric' })
}
// ---- Calendar bridge: the strings above stay the source of truth (they carry seconds). ----
type DayValue = { year: number; month: number; day: number }

const toCalendarDate = (value: string): CalendarDate | undefined => {
  const match = /^(\d{4})-(\d{2})-(\d{2})/.exec(value || '')
  if (!match) return undefined
  return new CalendarDate(Number(match[1]), Number(match[2]), Number(match[3]))
}

const fromCalendarDate = (value: DayValue, end: boolean): string => {
  const day = `${value.year}-${String(value.month).padStart(2, '0')}-${String(value.day).padStart(2, '0')}`
  return normalizeInput(day, end)
}

const calendarRange = computed({
  get: () => ({ start: toCalendarDate(localStartDate.value), end: toCalendarDate(localEndDate.value) }),
  set: (range: { start?: DayValue | null; end?: DayValue | null } | null) => {
    if (!range?.start) return
    // A day that did not change keeps its exact time (the calendar only knows days).
    const nextStart = fromCalendarDate(range.start, false)
    if (!sameDay(localStartDate.value, nextStart)) localStartDate.value = nextStart
    if (!range.end) {
      // While the second day is not picked yet the range stays incomplete and Apply stays disabled.
      if (localEndDate.value && !sameDay(localEndDate.value, nextStart)) localEndDate.value = ''
    } else {
      const nextEnd = fromCalendarDate(range.end, true)
      if (!sameDay(localEndDate.value, nextEnd)) localEndDate.value = nextEnd
    }
    onDateChange()
  }
})

function sameDay(a: string, b: string) {
  return !!a && !!b && a.slice(0, 10) === b.slice(0, 10)
}

const calendarMax = computed(() => toCalendarDate(tomorrow.value))
const wideScreen = useMediaQuery('(min-width: 640px)')
const narrowScreen = useMediaQuery('(max-width: 639px)')
const isMobileSheet = computed(() => narrowScreen.value && !wideScreen.value)
const monthsShown = computed(() => (wideScreen.value ? 2 : 1))
// shallowRef keeps the CalendarDate class type (ref would unwrap it); dates are replaced, never mutated.
const calendarPlaceholder = shallowRef<CalendarDate>(calendarToday(getLocalTimeZone()))

// Show the months that hold the selected range; the right-most month is the end month.
const syncPlaceholder = () => {
  const end = toCalendarDate(localEndDate.value) ?? toCalendarDate(localStartDate.value) ?? calendarToday(getLocalTimeZone())
  const start = toCalendarDate(localStartDate.value) ?? end
  const first = end.subtract({ months: monthsShown.value - 1 }).set({ day: 1 })
  calendarPlaceholder.value = start.compare(first) < 0 ? start.set({ day: 1 }) : first
}

const resetDraftToCommitted = () => {
  localStartDate.value = committedStartDate.value
  localEndDate.value = committedEndDate.value
  activePreset.value = committedPreset.value
}

watch(isOpen, (open) => {
  if (open) {
    nowTick.value = Date.now()
    resetDraftToCommitted()
    syncPlaceholder()
  } else {
    resetDraftToCommitted()
  }
})

const setStart = (value: string | null | undefined) => {
  localStartDate.value = value ?? ''
  onDateChange()
}

const setEnd = (value: string | null | undefined) => {
  localEndDate.value = value ?? ''
  onDateChange()
}

const isPresetActive = (preset: DatePreset): boolean => {
  return activePreset.value === preset.value
}

const commitRange = (start: string, end: string, preset: string | null) => {
  committedStartDate.value = start
  committedEndDate.value = end
  committedPreset.value = preset
  localStartDate.value = start
  localEndDate.value = end
  activePreset.value = preset
  emit('update:startDate', start)
  emit('update:endDate', end)
  emit('change', {
    startDate: start,
    endDate: end,
    preset
  })
  isOpen.value = false
}

const selectPreset = (preset: DatePreset) => {
  nowTick.value = Date.now()
  const range = preset.getRange()
  const nextStart = normalizeInput(range.start)
  const nextEnd = normalizeInput(range.end, true)
  commitRange(nextStart, nextEnd, preset.value)
}

const onDateChange = () => {
  activePreset.value = detectPreset(localStartDate.value, localEndDate.value)
}

const apply = () => {
  if (!validRange.value) return
  const nextStart = normalizeInput(localStartDate.value)
  const nextEnd = normalizeInput(localEndDate.value, true)
  const matchedPreset = activePreset.value ?? detectPreset(nextStart, nextEnd)
  commitRange(nextStart, nextEnd, matchedPreset)
}

// refreshActivePreset re-applies the currently active quick preset so an
// external refresh button can slide a relative window (e.g. 近24小时 / 今天) to
// "now". Returns the recomputed range, or null when the user set a custom
// range — a custom range must stay exactly where the user put it.
const refreshActivePreset = (): { startDate: string; endDate: string } | null => {
  if (!committedPreset.value) return null
  nowTick.value = Date.now()
  const preset = presets.find((p) => p.value === committedPreset.value)
  if (!preset) return null
  const range = preset.getRange()
  const nextStart = normalizeInput(range.start)
  const nextEnd = normalizeInput(range.end, true)
  committedStartDate.value = nextStart
  committedEndDate.value = nextEnd
  localStartDate.value = nextStart
  localEndDate.value = nextEnd
  activePreset.value = committedPreset.value
  return { startDate: nextStart, endDate: nextEnd }
}

const resetToPreset = (presetValue: string): { startDate: string; endDate: string } | null => {
  nowTick.value = Date.now()
  const preset = presets.find((p) => p.value === presetValue)
  if (!preset) return null
  const range = preset.getRange()
  const nextStart = normalizeInput(range.start)
  const nextEnd = normalizeInput(range.end, true)
  committedStartDate.value = nextStart
  committedEndDate.value = nextEnd
  committedPreset.value = preset.value
  localStartDate.value = nextStart
  localEndDate.value = nextEnd
  activePreset.value = preset.value
  return { startDate: nextStart, endDate: nextEnd }
}

const getActivePreset = (): string | null => committedPreset.value

const syncCommittedRange = (start: string, end: string, preset: string | null) => {
  const nextStart = normalizeInput(start)
  const nextEnd = normalizeInput(end, true)
  committedStartDate.value = nextStart
  committedEndDate.value = nextEnd
  committedPreset.value = preset
  if (!isOpen.value) {
    resetDraftToCommitted()
  }
}

defineExpose({ refreshActivePreset, resetToPreset, getActivePreset, syncCommittedRange })

// Sync committed state when parent props change externally (without discarding
// an explicit preset like thisMonth that shares dates with 7days on the 7th).
watch(
  [() => props.startDate, () => props.endDate],
  ([nextStartRaw, nextEndRaw]) => {
    const nextStart = normalizeInput(nextStartRaw)
    const nextEnd = normalizeInput(nextEndRaw, true)
    if (nextStart === committedStartDate.value && nextEnd === committedEndDate.value) {
      return
    }
    committedStartDate.value = nextStart
    committedEndDate.value = nextEnd
    committedPreset.value = detectPreset(nextStart, nextEnd)
    if (!isOpen.value) {
      resetDraftToCommitted()
    }
  }
)
</script>
