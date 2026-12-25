<template>
  <BaseDialog
    :show="show"
    :title="targetDisabled ? t('subsiteAdmin.users.disableBalanceTitle') : t('subsiteAdmin.users.enableBalanceTitle')"
    :help="balanceDialogHelp"
    help-width-class="w-72"
    width="normal"
    @close="emit('close')"
  >
    <form
      id="subsite-balance-freeze-form"
      class="space-y-3"
      data-testid="subsite-balance-freeze-dialog"
      @submit.prevent="handleSubmit"
    >
      <div
        v-if="user"
        class="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-default bg-elevated/45 px-3.5 py-2.5"
      >
        <div class="min-w-0">
          <p class="truncate text-sm font-semibold text-highlighted">
            {{ user.email || user.username || `#${user.id}` }}
          </p>
          <p class="mt-0.5 text-xs tabular-nums text-muted">
            #{{ user.id }} · {{ formatSubsiteUsd(user.balance, 2) }}
          </p>
        </div>
        <UBadge
          :color="targetDisabled ? 'warning' : 'success'"
          variant="subtle"
          size="xs"
        >
          {{ targetDisabled ? t('subsiteAdmin.users.disableBalanceButton') : t('subsiteAdmin.users.enableBalanceButton') }}
        </UBadge>
      </div>
      <div
        v-else-if="isBatch"
        class="flex items-center justify-between gap-2 rounded-xl border border-default bg-elevated/45 px-3.5 py-2.5 text-xs"
      >
        <span class="font-semibold text-highlighted">
          {{ t('subsiteAdmin.batch.selectedCount', { count: selectedIds.length }) }}
        </span>
        <UBadge
          :color="targetDisabled ? 'warning' : 'success'"
          variant="subtle"
          size="xs"
        >
          {{ targetDisabled ? t('subsiteAdmin.users.disableBalanceButton') : t('subsiteAdmin.users.enableBalanceButton') }}
        </UBadge>
      </div>

      <UFormField :label="t('subsiteAdmin.users.balanceReasonLabel')">
        <UInput
          v-model.trim="reason"
          class="w-full"
          maxlength="240"
          :disabled="readOnly || submitting"
          :placeholder="t('subsiteAdmin.users.balanceReasonPlaceholder')"
          data-testid="balance-freeze-reason-input"
        />
      </UFormField>
    </form>

    <template #footer>
      <div class="grid w-full grid-cols-2 gap-2 sm:flex sm:w-auto sm:justify-end">
        <UButton
          color="neutral"
          variant="subtle"
          class="min-h-10 justify-center"
          :label="t('common.cancel')"
          @click="emit('close')"
        />
        <UButton
          type="submit"
          form="subsite-balance-freeze-form"
          :color="targetDisabled ? 'warning' : 'success'"
          class="min-h-10 justify-center"
          :loading="submitting"
          :disabled="readOnly || submitting"
          :label="targetDisabled ? t('subsiteAdmin.users.disableBalanceButton') : t('subsiteAdmin.users.enableBalanceButton')"
          data-testid="balance-freeze-submit-btn"
        />
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import { useAppStore } from '@/stores/app'
import { subsiteAdminAPI, type SubsiteBatchResult, type SubsiteDownstreamUser } from '@/api/subsiteAdmin'
import { isStepUpCancelled } from '@/utils/stepUpErrors'
import { extractSubsiteErrorMessage, formatSubsiteUsd } from '@/utils/subsiteFormat'
import { notifySubsiteBatchResult } from '@/utils/subsiteBatchFeedback'

const props = withDefaults(
  defineProps<{
    show: boolean
    user?: SubsiteDownstreamUser | null
    selectedIds?: number[]
    targetDisabled: boolean
    readOnly?: boolean
  }>(),
  {
    user: null,
    selectedIds: () => [],
    readOnly: false,
  },
)

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'completed', payload: { user?: SubsiteDownstreamUser; successIds?: number[]; batch?: SubsiteBatchResult }): void
}>()

const { t } = useI18n()
const appStore = useAppStore()
const isBatch = computed(() => !props.user && props.selectedIds.length > 0)
const balanceDialogHelp = computed(() =>
  isBatch.value
    ? props.targetDisabled
      ? t('subsiteAdmin.users.disableBalanceBatchDesc', { count: props.selectedIds.length })
      : t('subsiteAdmin.users.enableBalanceBatchDesc', { count: props.selectedIds.length })
    : props.targetDisabled
      ? t('subsiteAdmin.users.disableBalanceDesc')
      : t('subsiteAdmin.users.enableBalanceDesc'),
)
const reason = ref('')
const submitting = ref(false)
let openSession = 0

watch(
  () => props.show,
  (visible) => {
    openSession++
    if (visible) {
      reason.value = ''
    }
  },
  { immediate: true },
)

async function handleSubmit() {
  if (props.readOnly || submitting.value) return
  const session = openSession
  const submittedBatch = isBatch.value
  const submittedIds = [...props.selectedIds]
  const submittedUserId = props.user?.id ?? null
  const submittedTargetDisabled = props.targetDisabled
  submitting.value = true
  try {
    const trimmed = reason.value.trim()
    if (submittedBatch) {
      const res = await subsiteAdminAPI.batchUpdateUsers({
        ids: submittedIds,
        action: submittedTargetDisabled ? 'disable_balance' : 'enable_balance',
        ...(trimmed ? { reason: trimmed } : {}),
      })
      notifySubsiteBatchResult(res, appStore, t)
      emit('completed', { successIds: res.success_ids, batch: res })
      if (session === openSession) emit('close')
      return
    }
    if (!submittedUserId) return
    const updated = await subsiteAdminAPI.updateUserBalanceDisabled(
      submittedUserId,
      submittedTargetDisabled,
      trimmed || undefined,
    )
    appStore.showSuccess(
      submittedTargetDisabled
        ? t('subsiteAdmin.users.balanceDisabledSuccess')
        : t('subsiteAdmin.users.balanceEnabledSuccess'),
    )
    emit('completed', { user: updated })
    if (session === openSession) emit('close')
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    submitting.value = false
  }
}
</script>
