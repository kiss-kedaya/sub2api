<template>
  <UPageCard :icon="icon" :title="title" variant="subtle" :ui="cardUi">
    <template v-if="$slots.title" #title><slot name="title" /></template>
    <div class="flex min-w-0 flex-wrap items-center gap-1.5 sm:gap-2">
      <span class="dashboard-stat-value text-xl font-semibold tracking-[-0.02em] leading-tight tabular-nums text-highlighted sm:text-2xl">
        <slot name="value">{{ value }}</slot>
      </span>
      <slot name="badge" />
    </div>
    <div v-if="$slots.sub" class="min-w-0 text-xs leading-relaxed text-muted tabular-nums">
      <slot name="sub" />
    </div>
  </UPageCard>
</template>

<script setup lang="ts">
// One tile of a dashboard stat grid, as the template's HomeStats card. The grid and the
// corner classes come from the parent (see statCorners); class falls through to UPageCard.
import { computed } from 'vue'
import { statCardUi } from './dashboardUi'

const props = withDefaults(defineProps<{
  icon: string
  title?: string
  value?: string | number
  tone?: 'default' | 'success' | 'warning' | 'error'
}>(), {
  tone: 'default',
})

const TONE_LEADING: Record<'success' | 'warning' | 'error', { leading: string; leadingIcon: string }> = {
  success: {
    leading: 'mb-1 inline-flex items-center justify-center rounded-lg bg-success/10 p-2 text-success ring-1 ring-inset ring-success/25',
    leadingIcon: 'size-4 text-success',
  },
  warning: {
    leading: 'mb-1 inline-flex items-center justify-center rounded-lg bg-warning/10 p-2 text-warning ring-1 ring-inset ring-warning/25',
    leadingIcon: 'size-4 text-warning',
  },
  error: {
    leading: 'mb-1 inline-flex items-center justify-center rounded-lg bg-error/10 p-2 text-error ring-1 ring-inset ring-error/25',
    leadingIcon: 'size-4 text-error',
  },
}

const cardUi = computed(() => {
  if (props.tone === 'default') return statCardUi
  return {
    ...statCardUi,
    ...TONE_LEADING[props.tone],
  }
})
</script>
