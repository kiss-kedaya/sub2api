<template>
  <span
    v-if="countdownSeconds !== null"
    class="shrink-0 whitespace-nowrap tabular-nums"
    data-testid="channel-card-countdown"
    :data-seconds="countdownSeconds"
  >
    {{ t('monitorCommon.nextUpdateIn', { n: countdownSeconds }) }}
  </span>
</template>

<script setup lang="ts">
import { computed, inject } from 'vue'
import { useI18n } from 'vue-i18n'
import { CHANNEL_MONITOR_COUNTDOWN_KEY } from './channelMonitorCountdown'

const { t } = useI18n()
const sharedCountdown = inject(CHANNEL_MONITOR_COUNTDOWN_KEY, null)
const countdownSeconds = computed(() => {
  const value = sharedCountdown?.value
  return typeof value === 'number' && Number.isFinite(value) && value >= 0 ? value : null
})
</script>
