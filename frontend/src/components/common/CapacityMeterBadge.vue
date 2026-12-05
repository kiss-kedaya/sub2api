<script setup lang="ts">
import { computed } from 'vue'

// One capacity line in a table: icon + "used / max" inside a small soft badge.
//
// The badge owns its explanation. `title` is the hover channel: a native tooltip is
// drawn by the OS, so it is never clipped by the table's scroll container (an absolutely
// positioned panel would be). `aria-label` carries the same sentence to keyboard focus
// and screen readers, and the focus ring keeps that state visible without animating the
// badge's box.
type Tone = 'full' | 'active' | 'idle' | 'unknown'

const props = withDefaults(defineProps<{
  /** Short name of the meter, e.g. "concurrency". Part of the tooltip sentence. */
  label: string
  /** What the two numbers mean and how they are counted. */
  hint: string
  used: number | string | null | undefined
  max?: number | string | null
  icon?: string
  suffix?: string
  showMax?: boolean
  /** Explicit state, for callers with their own thresholds. Auto-derived when omitted. */
  tone?: Tone | null
  /** Suppress the native browser `title` tooltip when wrapped inside a rich popover. */
  suppressNativeTooltip?: boolean
}>(), {
  max: undefined,
  icon: 'i-lucide-gauge',
  suffix: '',
  showMax: true,
  tone: null,
  suppressNativeTooltip: false,
})

const isUnknown = computed(() => props.used === null || props.used === undefined || props.used === '')
const usedText = computed(() => (isUnknown.value ? '—' : String(props.used)))
const maxText = computed(() => {
  if (props.max === null || props.max === undefined || props.max === '') return '—'
  return String(props.max)
})

// Colour only signals state: full = error, in use = warning, idle = neutral.
// Unknown stays neutral so a failed counter never reads as "0 in use".
const autoTone = computed<Tone>(() => {
  if (isUnknown.value) return 'unknown'
  const used = Number(props.used)
  if (!Number.isFinite(used)) return 'unknown'
  const max = Number(props.max)
  if (Number.isFinite(max) && max > 0 && used >= max) return 'full'
  if (used > 0) return 'active'
  return 'idle'
})

const resolvedTone = computed<Tone>(() => props.tone ?? autoTone.value)

const toneClass = computed(() => {
  switch (resolvedTone.value) {
    case 'full':
      return 'bg-rose-500/12 text-rose-700 ring-1 ring-inset ring-rose-500/25 dark:bg-rose-500/15 dark:text-rose-300 dark:ring-rose-400/30'
    case 'active':
      return 'bg-amber-500/12 text-amber-800 ring-1 ring-inset ring-amber-500/25 dark:bg-amber-400/12 dark:text-amber-300 dark:ring-amber-400/25'
    case 'unknown':
      return 'bg-elevated/60 text-dimmed ring-1 ring-inset ring-default/70'
    default:
      return 'bg-elevated/80 text-muted ring-1 ring-inset ring-default'
  }
})

const description = computed(() => `${props.label} · ${props.hint}`)
</script>

<template>
  <span
    class="inline-flex h-[22px] max-w-full items-center gap-1 whitespace-nowrap rounded-md px-1.5 py-0.5 text-[11px] font-medium leading-4 tabular-nums transition-colors focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-current motion-reduce:transition-none"
    :class="toneClass"
    :title="suppressNativeTooltip ? undefined : description"
    :aria-label="description"
    :data-tone="resolvedTone"
    tabindex="0"
  >
    <UIcon v-if="icon" :name="icon" class="size-3 shrink-0" aria-hidden="true" />
    <span class="font-mono">{{ usedText }}</span>
    <template v-if="showMax">
      <span class="opacity-60">/</span>
      <span class="font-mono">{{ maxText }}</span>
    </template>
    <span v-if="suffix" class="opacity-70">{{ suffix }}</span>
  </span>
</template>
