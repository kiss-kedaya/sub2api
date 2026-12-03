<template>
  <div
    v-if="count > 0"
    data-testid="subsite-batch-bar"
    class="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-primary-200/80 bg-primary-50/80 px-4 py-2.5 shadow-sm dark:border-primary-800/70 dark:bg-primary-950/40"
  >
    <div class="flex items-center gap-2 text-sm font-medium text-primary-700 dark:text-primary-300">
      <Icon name="checkCircle" size="sm" />
      <span>{{ t('subsiteAdmin.batch.selectedCount', { count }) }}</span>
    </div>
    <div class="flex flex-wrap items-center gap-2">
      <slot />
      <UButton
        size="xs"
        color="neutral"
        variant="ghost"
        icon="i-lucide-x"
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
