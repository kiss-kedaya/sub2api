<template>
  <TotpStepUpDialog v-if="hasOpened" :controller="stepUpGate" />
</template>

<script setup lang="ts">
/**
 * Mounts the application-level TOTP step-up dialog.
 *
 * The Axios response interceptor (src/api/client.ts) retries STEP_UP_REQUIRED
 * responses through this gate, so every sensitive admin call is covered even
 * when a page did not wrap it in useStepUp. Page-local dialogs stay supported;
 * they simply never fire for responses this gate already handled.
 */
import { defineAsyncComponent, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { registerStepUpHost, stepUpGate } from '@/composables/useStepUpGate'
import { useAppStore } from '@/stores/app'
import { isChunkLoadError, recoverFromChunkLoadError } from '@/utils/chunkLoadError'

const { t } = useI18n()
const appStore = useAppStore()
const hasOpened = ref(stepUpGate.visible.value)

watch(
  () => stepUpGate.visible.value,
  (visible) => {
    if (visible) {
      hasOpened.value = true
    }
  }
)

const TotpStepUpDialog = defineAsyncComponent({
  loader: async () => {
    try {
      return await import('@/components/auth/TotpStepUpDialog.vue')
    } catch (error) {
      hasOpened.value = false
      stepUpGate.onCancel()
      if (isChunkLoadError(error)) {
        recoverFromChunkLoadError()
      }
      appStore.showError(t('common.error'))
      throw error
    }
  },
})

let releaseHost: (() => void) | null = null

onMounted(() => {
  releaseHost = registerStepUpHost()
})

onBeforeUnmount(() => {
  releaseHost?.()
  releaseHost = null
})
</script>
