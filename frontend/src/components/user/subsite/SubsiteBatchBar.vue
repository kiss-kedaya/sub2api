<template>
  <div
    v-if="count > 0"
    data-testid="subsite-batch-bar"
    class="flex flex-col gap-2.5 rounded-xl border border-primary-200/80 bg-primary-50/80 px-3.5 py-2.5 shadow-sm sm:flex-row sm:flex-wrap sm:items-center sm:justify-between sm:px-4 dark:border-primary-800/70 dark:bg-primary-950/40"
  >
    <div class="flex items-center justify-between gap-2 text-sm font-medium text-primary-700 sm:justify-start dark:text-primary-300">
      <div class="flex items-center gap-2">
        <Icon name="checkCircle" size="sm" />
        <span>{{ t('subsiteAdmin.batch.selectedCount', { count }) }}</span>
      </div>
      <UButton
        size="xs"
        color="neutral"
        variant="ghost"
        icon="i-lucide-x"
        class="sm:hidden"
        :label="clearLabel || t('subsiteAdmin.batch.clearSelection')"
        @click="$emit('clear')"
      />
    </div>
    <div class="flex flex-wrap items-center gap-1.5 sm:gap-2">
      <slot />
      <UButton
        size="xs"
        color="neutral"
        variant="ghost"
        icon="i-lucide-x"
        class="hidden sm:inline-flex"
        :label="clearLabel || t('subsiteAdmin.batch.clearSelection')"
        data-testid="subsite-batch-clear"
        @click="$emit('clear')"
      />
    </div>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'

interface Props {
  count: number
  clearLabel?: string
}

defineProps<Props>()
defineEmits<{
  clear: []
}>()

const { t } = useI18n()
</script>
