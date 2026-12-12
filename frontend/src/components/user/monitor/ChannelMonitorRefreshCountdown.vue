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
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

const props = defineProps<{
  intervalSeconds: number
  resetSeq: number
}>()

const { t } = useI18n()
const countdownSeconds = ref(Math.max(0, props.intervalSeconds))
let timer: number | null = null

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
  if (interval <= 0) return
  timer = window.setInterval(() => {
    if (!document.hidden && countdownSeconds.value > 0) {
      countdownSeconds.value -= 1
    }
  }, 1000)
}

watch([() => props.intervalSeconds, () => props.resetSeq], startTimer)
onMounted(startTimer)
onBeforeUnmount(clearTimer)
</script>
