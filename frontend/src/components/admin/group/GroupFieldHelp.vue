<template>
  <HelpTooltip trigger="auto" width-class="w-72" :aria-label="label">
    <span v-if="title" class="mb-1 block font-medium text-highlighted">{{ title }}</span>
    <span v-if="text" class="block">{{ text }}</span>
    <slot />
  </HelpTooltip>
</template>

<script setup lang="ts">
import HelpTooltip from '@/components/common/HelpTooltip.vue'

// Hover on desktop, tap-to-pin on touch — delegates to shared HelpTooltip.
defineProps<{
  label: string
  title?: string
  text?: string
}>()
</script>
