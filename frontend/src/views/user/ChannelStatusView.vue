<template>
  <ChannelStatusV2View v-if="isLegacyV2" />
  <ChannelStatusV3View v-else />
</template>

<script setup lang="ts">
import { computed, defineAsyncComponent, getCurrentInstance } from 'vue'
import { isChannelMonitorV2Mode } from '@/utils/featureFlags'
import ChannelStatusV3View from './ChannelStatusV3View.vue'

// Lazy-load legacy V2 diagnostic view so chart.js / vue-chartjs (~236 KB) stay out of V3.
const ChannelStatusV2View = defineAsyncComponent(() => import('./ChannelStatusV2View.vue'))

const instance = getCurrentInstance()

// Keep V2 available as a low-risk rollback/diagnostic view without another backend flag.
const routeMonitorView = computed(() => {
  const route = instance?.appContext.config.globalProperties.$route as
    | { query?: Record<string, unknown> }
    | undefined
  const queryValue = route?.query?.monitor_view
  if (typeof queryValue === 'string') return queryValue
  if (Array.isArray(queryValue) && typeof queryValue[0] === 'string') return queryValue[0]
  if (route?.query) return null
  return typeof window !== 'undefined'
    ? new URLSearchParams(window.location.search).get('monitor_view')
    : null
})

const isLegacyV2 = computed(() => isChannelMonitorV2Mode() && routeMonitorView.value === 'v2')
</script>
