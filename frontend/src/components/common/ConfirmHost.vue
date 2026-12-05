<template>
  <ConfirmDialog
    v-if="!dialogLoadFailed && (hasOpened || state.open)"
    :show="state.open"
    :title="state.title || t('common.confirm')"
    :message="state.message"
    :confirm-text="state.confirmText || undefined"
    :cancel-text="state.cancelText || undefined"
    :danger="state.danger"
    @confirm="settleConfirmation(true)"
    @cancel="settleConfirmation(false)"
  />
</template>

<script setup lang="ts">
import { defineAsyncComponent, getCurrentInstance, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { Router } from 'vue-router'
import {
  cancelConfirmation,
  registerConfirmationHost,
  settleConfirmation,
  useConfirmation
} from '@/composables/useConfirmation'

const { t } = useI18n()
const { state } = useConfirmation()
const hasOpened = ref(state.open)
const dialogLoadFailed = ref(false)

let unregisterHost: (() => void) | null = null
let stopRouteWatch: (() => void) | null = null

function handleDialogLoadFailure(error: unknown) {
  dialogLoadFailed.value = true
  unregisterHost?.()
  unregisterHost = null
  cancelConfirmation()
  console.error('[ConfirmHost] failed to load ConfirmDialog chunk:', error)
}

// Single host for every async confirmation request. Escape, a backdrop click and
// the Cancel button all resolve the request with `false`; a route change or a
// failed chunk load cancels whatever is still waiting (and unregisters the host
// so subsequent calls fail safe with `false` instead of hanging forever).
// ConfirmDialog (and BaseDialog / UModal) stays lazy until the first confirmation opens.
const ConfirmDialog = defineAsyncComponent({
  loader: () => import('./ConfirmDialog.vue'),
  onError(error, _retry, fail) {
    handleDialogLoadFailure(error)
    fail()
  },
})

watch(
  () => state.open,
  (open) => {
    if (!open) return
    if (dialogLoadFailed.value) {
      cancelConfirmation()
      return
    }
    hasOpened.value = true
  }
)

onMounted(() => {
  if (!dialogLoadFailed.value) {
    unregisterHost = registerConfirmationHost()
  }

  const router = getCurrentInstance()?.appContext.config.globalProperties.$router as
    | Router
    | undefined
  if (router) {
    stopRouteWatch = watch(
      () => router.currentRoute.value.fullPath,
      () => cancelConfirmation()
    )
  }
})

onBeforeUnmount(() => {
  stopRouteWatch?.()
  stopRouteWatch = null
  unregisterHost?.()
  unregisterHost = null
})
</script>
