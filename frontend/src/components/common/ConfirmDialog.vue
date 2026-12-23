<template>
  <BaseDialog
    :show="show"
    :title="title"
    width="narrow"
    :close-on-escape="!loading"
    :close-on-click-outside="false"
    :close-button-disabled="loading"
    @close="handleCancel"
  >
    <div class="space-y-4">
      <p class="text-sm/6 text-muted">{{ message }}</p>
      <slot></slot>
    </div>

    <template #footer>
      <div class="flex w-full flex-wrap justify-end gap-2 max-sm:flex-col-reverse sm:w-auto">
        <UButton
          color="neutral"
          variant="subtle"
          class="max-sm:min-h-11 max-sm:w-full max-sm:justify-center"
          :label="cancelText"
          :disabled="loading"
          :data-autofocus="danger ? '' : undefined"
          data-test="confirm-dialog-cancel"
          @click="handleCancel"
        />
        <UButton
          :color="danger ? 'error' : 'primary'"
          variant="solid"
          class="max-sm:min-h-11 max-sm:w-full max-sm:justify-center"
          :label="confirmText"
          :loading="loading"
          :disabled="loading"
          data-test="confirm-dialog-confirm"
          @click="handleConfirm"
        />
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from './BaseDialog.vue'

const { t } = useI18n()

interface Props {
  show: boolean
  title: string
  message: string
  confirmText?: string
  cancelText?: string
  danger?: boolean
  /** Locks confirm/cancel/Escape/backdrop while an async destructive action is in flight. */
  loading?: boolean
}

interface Emits {
  (e: 'confirm'): void
  (e: 'cancel'): void
}

const props = withDefaults(defineProps<Props>(), {
  danger: false,
  loading: false
})

const confirmText = computed(() => props.confirmText || t('common.confirm'))
const cancelText = computed(() => props.cancelText || t('common.cancel'))

const emit = defineEmits<Emits>()

const handleConfirm = () => {
  if (props.loading) return
  emit('confirm')
}

const handleCancel = () => {
  if (props.loading) return
  emit('cancel')
}
</script>
