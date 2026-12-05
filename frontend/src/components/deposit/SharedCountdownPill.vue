<template>
  <div
    class="flex items-center gap-2 rounded-lg border px-3 py-1.5 tabular-nums"
    :class="badgeClass"
    data-testid="shared-pay-countdown"
  >
    <UIcon name="i-lucide-timer" class="size-4 shrink-0" aria-hidden="true" />
    <span class="font-mono text-base font-bold tracking-wider">{{ formatted }}</span>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'

export type CountdownUrgency = 'normal' | 'warn' | 'urgent'

const props = withDefaults(
  defineProps<{
    orderId: number
    expiresAt: string
    serverOffsetMs?: number
    active: boolean
  }>(),
  { serverOffsetMs: 0 }
)

const emit = defineEmits<{
  expired: [orderId: number]
  'urgency-change': [urgency: CountdownUrgency]
}>()

const nowMs = ref(Date.now())
const emittedExpiredId = ref<number | null>(null)
let timer: ReturnType<typeof setInterval> | null = null

const expiresAtMs = computed(() => {
  const parsed = Date.parse(props.expiresAt)
  return Number.isFinite(parsed) ? parsed : 0
})

const remaining = computed(() => {
  if (!props.active || !expiresAtMs.value) return 0
  return Math.max(0, Math.floor((expiresAtMs.value - (nowMs.value + props.serverOffsetMs)) / 1000))
})

const urgency = computed<CountdownUrgency>(() => {
  if (remaining.value <= 120) return 'urgent'
  if (remaining.value <= 300) return 'warn'
  return 'normal'
})

const formatted = computed(() => {
  const mins = Math.floor(remaining.value / 60)
  const secs = remaining.value % 60
  return `${String(mins).padStart(2, '0')}:${String(secs).padStart(2, '0')}`
})

const badgeClass = computed(() => {
  if (urgency.value === 'urgent') return 'border-error/45 bg-error/12 text-error'
  if (urgency.value === 'warn') return 'border-warning/45 bg-warning/12 text-warning'
  return 'border-default bg-default text-highlighted'
})

function stopTimer() {
  if (timer) clearInterval(timer)
  timer = null
}

function syncTimer() {
  stopTimer()
  nowMs.value = Date.now()
  if (!props.active || document.visibilityState === 'hidden' || remaining.value <= 0) return
  timer = setInterval(() => {
    nowMs.value = Date.now()
    if (remaining.value <= 0) stopTimer()
  }, 1000)
}

watch(urgency, level => emit('urgency-change', level), { immediate: true })

watch(
  [() => props.orderId, () => props.active, remaining],
  ([id, isActive, secs]) => {
    if (isActive && expiresAtMs.value > 0 && secs <= 0 && emittedExpiredId.value !== id) {
      emittedExpiredId.value = id
      stopTimer()
      emit('expired', id)
    }
  },
  { immediate: true }
)

watch([() => props.active, () => props.orderId, () => props.expiresAt], syncTimer)

onMounted(() => {
  document.addEventListener('visibilitychange', syncTimer)
  syncTimer()
})

onUnmounted(() => {
  document.removeEventListener('visibilitychange', syncTimer)
  stopTimer()
})
</script>
