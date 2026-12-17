<template>
  <div class="flex justify-between gap-2">
    <span class="text-muted">{{ label }}</span>
    <span class="font-mono tabular-nums">{{ display }}</span>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { formatScaled } from '@/utils/pricing'

const props = withDefaults(
  defineProps<{
    label: string
    value: number | null
    unit: string
    scale: number
    currency?: string | null
  }>(),
  { value: null, currency: undefined }
)

const display = computed(() =>
  props.value == null ? '-' : `${formatScaled(props.value, props.scale, 0, props.currency)} ${props.unit}`
)
</script>
