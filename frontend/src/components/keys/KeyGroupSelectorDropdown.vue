<template>
  <Teleport to="body">
    <div
      v-if="visible && position"
      ref="dropdownRef"
      data-test="group-selector-dropdown"
      :class="[
        'fixed z-50 flex w-max max-w-[calc(100vw-16px)] max-h-[calc(100dvh-16px)] flex-col overflow-hidden rounded-lg bg-default shadow-(--app-shadow-popover) ring ring-default transition-[opacity,transform] duration-150 ease-[cubic-bezier(0.23,1,0.32,1)] motion-reduce:transition-none sm:min-w-[380px]',
        position.bottom !== undefined ? 'origin-bottom' : 'origin-top',
      ]"
      style="pointer-events: auto !important;"
      :style="{
        top: position.top !== undefined ? position.top + 'px' : undefined,
        bottom: position.bottom !== undefined ? position.bottom + 'px' : undefined,
        left: position.left + 'px',
        maxHeight: position.maxHeight + 'px',
      }"
    >
      <!-- Search box -->
      <div class="shrink-0 border-b border-default p-2">
        <UInput
          :model-value="searchQuery"
          type="text"
          icon="i-lucide-search"
          variant="soft"
          class="w-full"
          :placeholder="t('keys.searchGroup')"
          @update:model-value="emit('update:searchQuery', String($event ?? ''))"
          @click.stop
        />
      </div>
      <!-- Group list -->
      <div class="min-h-0 flex-1 max-h-80 overflow-y-auto p-1.5">
        <button
          v-for="option in options"
          :key="option.value ?? 'null'"
          data-test="group-selector-option"
          :data-group-id="option.value ?? undefined"
          :class="[
            'flex w-full items-center justify-between rounded-lg px-3 py-2.5 text-sm transition-colors',
            'border-b border-muted last:border-0',
            selectedKey?.group_id === option.value ||
            (!selectedKey?.group_id && option.value === null)
              ? 'bg-primary/10'
              : '[@media(hover:hover)_and_(pointer:fine)]:hover:bg-elevated',
          ]"
          :title="option.description || undefined"
          @click="selectedKey && emit('select-group', selectedKey, option.value)"
        >
          <GroupOptionItem
            :name="option.label"
            :platform="option.platform"
            :subscription-type="option.subscriptionType"
            :rate-multiplier="option.rate"
            :user-rate-multiplier="option.userRate"
            :peak-rate-enabled="option.peakRateEnabled"
            :peak-start="option.peakStart"
            :peak-end="option.peakEnd"
            :peak-rate-multiplier="option.peakRateMultiplier"
            :description="option.description"
            :signals="option.signals"
            :show-rate-change="option.showRateChange"
            :status-class="groupStatusClasses[option.value] ?? null"
            :selected="
              selectedKey?.group_id === option.value ||
              (!selectedKey?.group_id && option.value === null)
            "
          />
        </button>
        <!-- Empty state when search has no results -->
        <div v-if="options.length === 0" class="py-4 text-center text-sm text-dimmed">
          {{ t('keys.noGroupFound') }}
        </div>
      </div>
    </div>
  </Teleport>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import GroupOptionItem from '@/components/common/GroupOptionItem.vue'
import type { ApiKey } from '@/types'
import type { GroupOption, GroupSelectorDropdownPosition } from './types'

defineProps<{
  visible: boolean
  position: GroupSelectorDropdownPosition | null
  searchQuery: string
  options: GroupOption[]
  selectedKey: ApiKey | null
  groupStatusClasses: Record<number, string>
}>()

const emit = defineEmits<{
  (e: 'update:searchQuery', value: string): void
  (e: 'select-group', key: ApiKey, groupId: number | null): void
}>()

const { t } = useI18n()
const dropdownRef = ref<HTMLElement | null>(null)

defineExpose({
  containsTarget: (target: Node) => Boolean(dropdownRef.value?.contains(target)),
})
</script>
