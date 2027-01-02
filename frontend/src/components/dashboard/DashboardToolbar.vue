<template>
  <!-- The frame's toolbar row under the navbar (in place when there is no frame). -->
  <PageToolbar>
    <template #left>
      <DateRangePicker
        ref="dateRangeRef"
        class="dash-range"
        trigger-class="md:min-h-8 md:bg-transparent md:ring-transparent md:hover:bg-elevated/80 md:hover:ring-default md:data-[state=open]:bg-elevated md:data-[state=open]:ring-default max-md:h-11 max-md:min-h-11 max-md:bg-default max-md:ring-default"
        :start-date="startDate"
        :end-date="endDate"
        @update:startDate="emit('update:startDate', $event)"
        @update:endDate="emit('update:endDate', $event)"
        @change="emit('dateRangeChange', $event)"
      />
      <USelect
        :model-value="granularity"
        :items="granularityItems"
        :aria-label="granularityLabel"
        variant="ghost"
        class="rounded-lg border border-transparent transition-colors hover:border-default hover:bg-elevated/80 data-[state=open]:border-default data-[state=open]:bg-elevated max-md:h-11 max-md:min-h-11 max-md:border-0 max-md:bg-default max-md:ring max-md:ring-inset max-md:ring-default"
        :ui="{ base: 'text-sm font-medium', trailingIcon: 'group-data-[state=open]:rotate-180 transition-transform duration-200' }"
        @update:model-value="onGranularity"
      />
    </template>
    <template #right>
      <UButton
        color="neutral"
        variant="ghost"
        icon="i-kubai-rotate-cw"
        class="rounded-lg border border-transparent hover:border-default hover:bg-elevated/80 max-md:h-11 max-md:min-h-11 max-md:w-11 max-md:min-w-11 max-md:justify-center max-md:border-0 max-md:bg-default max-md:ring max-md:ring-inset max-md:ring-default"
        :ui="{ leadingIcon: refreshing ? 'animate-spin' : '' }"
        :title="refreshLabel"
        :aria-label="refreshLabel"
        :disabled="refreshing"
        @click="onRefresh"
      />
    </template>
  </PageToolbar>
</template>

<script setup lang="ts">
// Dashboard filters in the frame's toolbar row (the template's UDashboardToolbar):
// date range and granularity as quiet ghost controls on the left, refresh on the right.
import { ref } from 'vue'
import DateRangePicker from '@/components/common/DateRangePicker.vue'
import PageToolbar from '@/components/layout/PageToolbar.vue'

const props = defineProps<{
  startDate: string
  endDate: string
  granularity: string
  granularityItems: { label: string; value: string }[]
  granularityLabel: string
  refreshLabel: string
  refreshing?: boolean
}>()

const emit = defineEmits<{
  'update:startDate': [value: string]
  'update:endDate': [value: string]
  'update:granularity': [value: string]
  dateRangeChange: [range: { startDate: string; endDate: string; preset: string | null }]
  granularityChange: [value: string]
  refresh: []
}>()

const dateRangeRef = ref<InstanceType<typeof DateRangePicker> | null>(null)

function refreshActivePreset() {
  return dateRangeRef.value?.refreshActivePreset?.() ?? null
}

function resetToPreset(presetValue: string) {
  return dateRangeRef.value?.resetToPreset?.(presetValue) ?? null
}

function onRefresh() {
  const refreshed = refreshActivePreset()
  if (refreshed) {
    if (refreshed.startDate !== props.startDate) emit('update:startDate', refreshed.startDate)
    if (refreshed.endDate !== props.endDate) emit('update:endDate', refreshed.endDate)
  }
  emit('refresh')
}

function onGranularity(value: unknown) {
  emit('update:granularity', String(value))
  emit('granularityChange', String(value))
}

defineExpose({ refreshActivePreset, resetToPreset })
</script>
