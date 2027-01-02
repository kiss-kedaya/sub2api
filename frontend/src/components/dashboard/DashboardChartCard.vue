<template>
  <UCard :ui="cardUi">
    <template #header>
      <div class="flex flex-wrap items-start justify-between gap-3">
        <div class="min-w-0">
          <p class="text-xs font-medium text-muted">{{ title }}</p>
          <p v-if="value !== undefined" class="mt-1.5 text-2xl font-semibold tracking-[-0.02em] leading-none tabular-nums text-highlighted sm:text-3xl">{{ value }}</p>
          <p v-if="$slots.subtitle" class="mt-1.5 text-xs text-muted">
            <slot name="subtitle" />
          </p>
        </div>
        <div v-if="$slots.actions" class="flex min-w-0 flex-wrap items-center gap-2">
          <slot name="actions" />
        </div>
      </div>
    </template>
    <slot />
  </UCard>
</template>

<script setup lang="ts">
// Chart card with the template's HomeChart header: quiet label over one big number.
import { chartCardUi } from './dashboardUi'

defineProps<{
  title: string
  value?: string | number
}>()

const cardUi = {
  ...chartCardUi,
  header: 'px-4 py-4 sm:px-5',
  body: 'p-0 sm:p-0 overflow-hidden rounded-b-[inherit]',
}
</script>
