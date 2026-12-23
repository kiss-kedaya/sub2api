<template>
  <!-- The frame's toolbar row under the navbar (in place when there is no frame). -->
  <PageToolbar>
    <template #left>
      <DateRangePicker
        ref="dateRangeRef"
        class="dash-range -ms-1"
        trigger-class="max-sm:h-11 max-sm:min-h-11 max-sm:bg-default max-sm:ring-default"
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
        class="rounded-lg border border-transparent transition-colors hover:border-default hover:bg-elevated/80 data-[state=open]:border-default data-[state=open]:bg-elevated max-sm:h-11 max-sm:min-h-11 max-sm:border-0 max-sm:bg-default max-sm:ring max-sm:ring-inset max-sm:ring-default"
        :ui="{ base: 'text-sm font-medium', trailingIcon: 'group-data-[state=open]:rotate-180 transition-transform duration-200' }"
        @update:model-value="onGranularity"
      />
    </template>
    <template #right>
      <UButton
        color="neutral"
        variant="ghost"
        icon="i-lucide-refresh-cw"
        class="rounded-lg border border-transparent hover:border-default hover:bg-elevated/80 max-sm:h-11 max-sm:min-h-11 max-sm:w-11 max-sm:min-w-11 max-sm:justify-center max-sm:border-0 max-sm:bg-default max-sm:ring max-sm:ring-inset max-sm:ring-default"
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

<style scoped>
/* The shared picker keeps its own dropdown; only its trigger becomes a ghost button here.
   The doubled class outranks the frame's 32px rule for legacy controls in the toolbar. */
.dash-range.dash-range :deep(.date-picker-trigger) {
  min-height: 32px;
  padding: 6px 10px;
  gap: 6px;
  border-color: transparent;
  background: transparent;
  box-shadow: none;
  color: var(--ui-text);
  font-weight: 500;
}

@media (hover: hover) and (pointer: fine) {
  .dash-range.dash-range :deep(.date-picker-trigger:hover) {
    border-color: var(--ui-border);
    background: var(--ui-bg-elevated);
    box-shadow: none;
  }
}

@media (max-width: 639px) {
  .dash-range.dash-range :deep(.date-picker-trigger) {
    height: 44px;
    min-height: 44px;
    border-color: color-mix(in oklab, var(--ui-border-accented) 80%, transparent);
    background: var(--ui-bg);
  }
}

.dash-range.dash-range :deep(.date-picker-trigger-open) {
  border-color: var(--ui-border);
  background: var(--ui-bg-elevated);
  box-shadow: none;
}

.dash-range.dash-range :deep(.date-picker-trigger:focus-visible) {
  outline: 2px solid var(--ui-border-inverted);
  outline-offset: 2px;
}

.dash-range.dash-range :deep(:is(.date-picker-icon, .date-picker-chevron)) {
  color: var(--ui-text-dimmed);
}

.dash-range.dash-range :deep(.date-picker-icon) {
  color: var(--ui-text);
}
</style>
