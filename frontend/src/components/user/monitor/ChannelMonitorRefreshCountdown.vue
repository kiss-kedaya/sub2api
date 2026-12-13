<template>
  <span
    v-if="intervalSeconds > 0"
    class="inline-flex items-center gap-1 tabular-nums text-dimmed"
    data-testid="channel-status-countdown"
    :data-seconds="countdownSeconds"
  >
    <span aria-hidden="true">·</span>
    <span>{{ t('monitorCommon.nextUpdateIn', { n: countdownSeconds }) }}</span>
  </span>
</template>

<script setup lang="ts">
import { inject, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { CHANNEL_MONITOR_COUNTDOWN_KEY } from './channelMonitorCountdown'

const props = defineProps<{
  intervalSeconds: number
  resetSeq: number
}>()

const { t } = useI18n()
const sharedCountdown = inject(CHANNEL_MONITOR_COUNTDOWN_KEY, null)
const countdownSeconds = ref(Math.max(0, props.intervalSeconds))
let timer: number | null = null

function syncShared(value: number | null) {
  if (sharedCountdown) {
    sharedCountdown.value = value
  }
}

function clearTimer() {
  if (timer !== null) {
    window.clearInterval(timer)
    timer = null
  }
}

function startTimer() {
  clearTimer()
  const interval = Math.max(0, Math.floor(props.intervalSeconds))
  countdownSeconds.value = interval
  if (interval <= 0) {
    syncShared(null)
    return
  }
  syncShared(interval)
  timer = window.setInterval(() => {
    if (!document.hidden && countdownSeconds.value > 0) {
      countdownSeconds.value -= 1
      syncShared(countdownSeconds.value)
    }
  }, 1000)
}

watch([() => props.intervalSeconds, () => props.resetSeq], startTimer)
onMounted(startTimer)
onBeforeUnmount(() => {
  clearTimer()
  syncShared(null)
})
</script>
