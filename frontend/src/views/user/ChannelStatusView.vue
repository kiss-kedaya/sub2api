<template>
  <ChannelStatusV2View v-if="isLegacyV2" />
  <ChannelStatusV3View v-else />
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { isChannelMonitorV2Mode } from '@/utils/featureFlags'
import ChannelStatusV2View from './ChannelStatusV2View.vue'
import ChannelStatusV3View from './ChannelStatusV3View.vue'

// Keep V2 available as a low-risk rollback/diagnostic view without another backend flag.
const isLegacyV2 = computed(() =>
  isChannelMonitorV2Mode() &&
  typeof window !== 'undefined' &&
  new URLSearchParams(window.location.search).get('monitor_view') === 'v2'
)
</script>
