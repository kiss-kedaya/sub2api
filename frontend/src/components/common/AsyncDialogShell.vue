<template>
  <BaseDialog
    :show="isOpen"
    :title="resolvedTitle"
    :width="width"
    @close="handleClose"
  >
    <div v-if="error" :data-testid="`${testId}-error`" class="space-y-4 py-2">
      <p class="text-sm text-error">{{ t('common.unknownError') }}</p>
      <div class="flex items-center justify-end gap-2">
        <UButton
          color="neutral"
          variant="subtle"
          :label="t('common.close')"
          @click="handleClose"
        />
        <UButton
          color="primary"
          variant="solid"
          :label="t('common.tryAgain')"
          data-testid="async-dialog-retry"
          @click="emit('retry')"
        />
      </div>
    </div>
    <div v-else :data-testid="testId" class="space-y-6">
      <div class="flex items-center gap-3">
        <USkeleton class="size-9 rounded-full" />
        <div class="flex-1 space-y-2">
          <USkeleton class="h-4 w-40" />
          <USkeleton class="h-3 w-24" />
        </div>
      </div>
      <div class="space-y-3">
        <USkeleton class="h-3 w-20" />
        <USkeleton class="h-9 w-full rounded-md" />
        <USkeleton class="h-3 w-20" />
        <USkeleton class="h-20 w-full rounded-md" />
      </div>
      <p v-if="resolvedLoadingText" class="text-xs text-muted">{{ resolvedLoadingText }}</p>
    </div>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'

type DialogWidth = 'narrow' | 'normal' | 'wide' | 'extra-wide' | 'full'

interface Props {
  show?: boolean
  open?: boolean
  modelValue?: boolean
  title?: string
  titleKey?: string
  loadingTextKey?: string
  width?: DialogWidth
  testId?: string
  error?: boolean
}

const props = withDefaults(defineProps<Props>(), {
  show: undefined,
  open: undefined,
  modelValue: undefined,
  title: '',
  titleKey: '',
  loadingTextKey: '',
  width: 'wide',
  testId: 'async-dialog-shell',
  error: false,
})

const emit = defineEmits<{
  close: []
  retry: []
  'update:show': [value: boolean]
  'update:open': [value: boolean]
  'update:modelValue': [value: boolean]
}>()

const { t } = useI18n()

const isOpen = computed(() => Boolean(props.show ?? props.open ?? props.modelValue))
const resolvedTitle = computed(() => props.title || (props.titleKey ? t(props.titleKey) : ''))
const resolvedLoadingText = computed(() => (props.loadingTextKey ? t(props.loadingTextKey) : ''))

const handleClose = () => {
  emit('close')
  emit('update:show', false)
  emit('update:open', false)
  emit('update:modelValue', false)
}
</script>
