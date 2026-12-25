<template>
  <BaseDialog
    :show="show"
    :title="isBatch ? t('subsiteAdmin.users.disableDialogBatchTitle') : t('subsiteAdmin.users.disableDialogTitle')"
    :help="isBatch ? t('subsiteAdmin.users.disableDialogBatchDesc', { count: selectedIds.length }) : t('subsiteAdmin.users.disableDialogSingleDesc', { email: user?.email || user?.username || `#${user?.id ?? ''}` })"
    help-width-class="w-72"
    width="normal"
    @close="emit('close')"
  >
    <form
      id="subsite-disable-reclaim-form"
      class="space-y-3"
      data-testid="subsite-disable-reclaim-dialog"
      @submit.prevent="handleSubmit"
    >
      <div
        class="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-default bg-elevated/45 px-3 py-2 text-xs"
      >
        <span class="truncate font-semibold text-highlighted">
          {{
            isBatch
              ? t('subsiteAdmin.batch.selectedCount', { count: selectedIds.length })
              : (user?.email || user?.username || `#${user?.id ?? ''}`)
          }}
        </span>
      </div>

      <!-- Single-user live reclaim preview loading -->
      <div v-if="!isBatch && previewLoading" class="space-y-2 py-1" data-testid="disable-reclaim-preview-loading">
        <USkeleton class="h-14 w-full rounded-xl" />
      </div>

      <!-- Reclaim Policy Radio Cards -->
      <div class="space-y-2">
        <p class="text-xs font-medium text-muted">{{ t('subsiteAdmin.users.disableReclaimModeLabel') }}</p>
        <div class="space-y-1.5">
          <div
            v-for="opt in reclaimModeOptions"
            :key="opt.value"
            class="flex items-center gap-2 rounded-xl border px-3 py-2.5 transition-colors"
            :class="
              reclaimMode === opt.value
                ? 'border-primary bg-primary/8 text-highlighted ring-1 ring-primary/30'
                : 'border-default bg-default text-default hover:bg-elevated/50'
            "
          >
            <button
              type="button"
              class="flex min-w-0 flex-1 items-center gap-2.5 text-left"
              :aria-pressed="reclaimMode === opt.value"
              :data-testid="`disable-reclaim-mode-${opt.value}`"
              @click="selectReclaimMode(opt.value)"
            >
              <span
                class="flex size-4 shrink-0 items-center justify-center rounded-full border transition-colors"
                :class="reclaimMode === opt.value ? 'border-primary bg-primary' : 'border-muted'"
              >
                <span v-if="reclaimMode === opt.value" class="size-1.5 rounded-full bg-white" />
              </span>
              <span class="min-w-0 flex-1 truncate text-xs font-semibold text-highlighted">{{ opt.title }}</span>
            </button>
            <HelpTooltip
              trigger="auto"
              width-class="w-72"
              :content="opt.desc"
              :aria-label="opt.title"
            />
          </div>
        </div>
      </div>

      <!-- Single-user projected financial preview -->
      <div
        v-if="!isBatch && preview && reclaimMode !== 'none'"
        class="space-y-1.5 rounded-xl border border-default bg-elevated/45 p-3 text-xs"
        data-testid="disable-reclaim-preview-summary"
      >
        <p v-if="projectedTotalMain <= 0 && projectedBonus <= 0" class="text-muted">
          {{ t('subsiteAdmin.users.disableReclaimPreviewNone') }}
        </p>
        <template v-else>
          <p v-if="projectedRefundable > 0" class="font-medium text-success">
            {{
              t('subsiteAdmin.users.disableReclaimPreviewRefundable', {
                refundable: formatSubsiteUsd(projectedRefundable, 2),
                debtOffset: formatSubsiteUsd(projectedDebtOffset, 2),
                ownerRefunded: formatSubsiteUsd(projectedOwnerRefund, 2),
              })
            }}
          </p>
          <p
            v-if="projectedOnlineReclaim > 0"
            class="text-primary"
            data-testid="disable-reclaim-preview-online"
          >
            {{
              t('subsiteAdmin.users.disableReclaimPreviewOnlineNote', {
                online: formatSubsiteUsd(projectedOnlineReclaim, 2),
              })
            }}
          </p>
          <p v-if="projectedForfeited > 0" class="font-medium text-warning">
            {{
              t('subsiteAdmin.users.disableReclaimPreviewForfeited', {
                forfeited: formatSubsiteUsd(projectedForfeited, 2),
              })
            }}
          </p>
          <p v-if="projectedBonus > 0" class="text-default">
            {{
              t('subsiteAdmin.users.disableReclaimPreviewBonus', {
                bonus: formatSubsiteUsd(projectedBonus, 2),
              })
            }}
          </p>
        </template>
      </div>

      <UFormField
        :label="t('subsiteAdmin.users.disableReclaimReasonLabel')"
        :required="reclaimMode !== 'none'"
      >
        <UTextarea
          v-model="reason"
          :rows="2"
          maxlength="500"
          :required="reclaimMode !== 'none'"
          :disabled="readOnly || submitting"
          class="w-full"
          :placeholder="
            reclaimMode !== 'none'
              ? t('subsiteAdmin.users.disableReclaimReasonRequiredPlaceholder')
              : t('subsiteAdmin.users.disableReclaimReasonOptionalPlaceholder')
          "
          data-testid="disable-reclaim-reason-input"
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
          form="subsite-disable-reclaim-form"
          color="error"
          class="min-h-10 justify-center"
          :loading="submitting"
          :disabled="submitDisabled"
          :label="
            submitting
              ? t('common.processing')
              : reclaimMode === 'none'
                ? t('subsiteAdmin.users.disableReclaimSubmitOnly')
                : t('subsiteAdmin.users.disableReclaimSubmitWithReclaim')
          "
          data-testid="disable-reclaim-submit-btn"
        />
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import { useAppStore } from '@/stores/app'
import {
  subsiteAdminAPI,
  type SubsiteBatchResult,
  type SubsiteDisableReclaimMode,
  type SubsiteDownstreamUser,
  type SubsiteUserClawbackPreview,
} from '@/api/subsiteAdmin'
import { isStepUpCancelled } from '@/utils/stepUpErrors'
import { extractSubsiteErrorMessage, formatSubsiteUsd } from '@/utils/subsiteFormat'
import { notifySubsiteBatchResult } from '@/utils/subsiteBatchFeedback'

const props = withDefaults(
  defineProps<{
    show: boolean
    user?: SubsiteDownstreamUser | null
    selectedIds?: number[]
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
  (e: 'completed', payload: { userId?: number; successIds?: number[]; batch?: SubsiteBatchResult }): void
}>()

const { t } = useI18n()
const appStore = useAppStore()

const isBatch = computed(() => !props.user && props.selectedIds.length > 0)
const preview = ref<SubsiteUserClawbackPreview | null>(null)
const previewLoading = ref(false)
let previewSeq = 0

const reclaimMode = ref<SubsiteDisableReclaimMode>('none')
const userSelectedMode = ref(false)
const reason = ref('')
const submitting = ref(false)
let openSession = 0
const draftKeys = new Map<string, string>()

function selectReclaimMode(mode: SubsiteDisableReclaimMode) {
  userSelectedMode.value = true
  reclaimMode.value = mode
}

const reclaimModeOptions = computed<Array<{ value: SubsiteDisableReclaimMode; title: string; desc: string }>>(() => [
  {
    value: 'owner_funded',
    title: t('subsiteAdmin.users.disableReclaimOwnerFunded'),
    desc: t('subsiteAdmin.users.disableReclaimOwnerFundedDesc'),
  },
  {
    value: 'all_available',
    title: t('subsiteAdmin.users.disableReclaimAllAvailable'),
    desc:
      preview.value?.allow_online_balance_clawback && onlineReclaimable.value > 0
        ? t('subsiteAdmin.users.disableReclaimAllAvailableOnlineDesc')
        : t('subsiteAdmin.users.disableReclaimAllAvailableDesc'),
  },
  {
    value: 'none',
    title: t('subsiteAdmin.users.disableReclaimNone'),
    desc: t('subsiteAdmin.users.disableReclaimNoneDesc'),
  },
])

const maxAvailable = computed(() =>
  preview.value ? Math.max(0, Number(preview.value.max_balance_clawback ?? preview.value.available_balance ?? 0)) : 0,
)
const maxRefundable = computed(() => {
  if (!preview.value) return 0
  if (typeof preview.value.max_refundable_clawback === 'number') {
    return Math.max(0, preview.value.max_refundable_clawback)
  }
  return Math.max(0, Math.min(maxAvailable.value, Number(preview.value.owner_net_funded ?? 0)))
})
const onlineReclaimable = computed(() =>
  preview.value?.allow_online_balance_clawback ? Math.max(0, Number(preview.value.online_reclaimable_balance ?? 0)) : 0,
)
// owner_funded mode strictly reclaims Tier 1a (owner transfers + subsite redeem codes) only.
const maxOwnerFundedRefundable = computed(() =>
  Math.max(0, Number((maxRefundable.value - onlineReclaimable.value).toFixed(8))),
)

const projectedTotalMain = computed(() => {
  if (reclaimMode.value === 'owner_funded') return maxOwnerFundedRefundable.value
  if (reclaimMode.value === 'all_available') return maxAvailable.value
  return 0
})

const projectedRefundable = computed(() => {
  if (reclaimMode.value === 'owner_funded') return maxOwnerFundedRefundable.value
  if (reclaimMode.value === 'all_available') return Math.min(projectedTotalMain.value, maxRefundable.value)
  return 0
})
const projectedOnlineReclaim = computed(() =>
  reclaimMode.value === 'all_available' ? onlineReclaimable.value : 0,
)
const projectedForfeited = computed(() =>
  Math.max(0, Number((projectedTotalMain.value - projectedRefundable.value).toFixed(8))),
)
const projectedDebtOffset = computed(() =>
  preview.value ? Math.min(projectedRefundable.value, Math.max(0, preview.value.owner_debt_balance)) : 0,
)
const projectedOwnerRefund = computed(() =>
  Math.max(0, Number((projectedRefundable.value - projectedDebtOffset.value).toFixed(8))),
)
const projectedBonus = computed(() =>
  reclaimMode.value === 'all_available' && preview.value ? Math.max(0, preview.value.bonus_balance) : 0,
)

const submitDisabled = computed(() => {
  if (props.readOnly || submitting.value) return true
  if (!isBatch.value && !props.user) return true
  if (isBatch.value && props.selectedIds.length === 0) return true
  if (reclaimMode.value !== 'none' && !reason.value.trim()) return true
  return false
})

function resolveIdempKey(sig: string): string {
  let k = draftKeys.get(sig)
  if (!k) {
    k = globalThis.crypto?.randomUUID?.() ?? `dr-${Date.now()}-${Math.random().toString(36).slice(2, 10)}`
    draftKeys.set(sig, k)
  }
  return k
}

async function loadSinglePreview(userId: number) {
  const seq = ++previewSeq
  previewLoading.value = true
  try {
    const data = await subsiteAdminAPI.getUserClawbackPreview(userId)
    if (seq !== previewSeq) return
    preview.value = data
    if (!userSelectedMode.value) {
      const refundable =
        typeof data.max_refundable_clawback === 'number'
          ? data.max_refundable_clawback
          : Math.min(data.max_balance_clawback, data.owner_net_funded)
      const online = data.allow_online_balance_clawback ? Math.max(0, Number(data.online_reclaimable_balance ?? 0)) : 0
      const tier1a = Math.max(0, Number((refundable - online).toFixed(8)))
      reclaimMode.value = tier1a > 0 ? 'owner_funded' : 'none'
    }
  } catch {
    if (seq !== previewSeq) return
    preview.value = null
    if (!userSelectedMode.value) {
      reclaimMode.value = 'none'
    }
  } finally {
    if (seq === previewSeq) previewLoading.value = false
  }
}

watch(
  () => props.show,
  (visible) => {
    openSession++
    if (!visible) {
      previewSeq++
      return
    }
    reason.value = ''
    preview.value = null
    userSelectedMode.value = false
    draftKeys.clear()
    if (props.user) {
      reclaimMode.value = (props.user.max_refundable_clawback ?? props.user.owner_net_funded ?? 0) > 0 ? 'owner_funded' : 'none'
      void loadSinglePreview(props.user.id)
    } else {
      reclaimMode.value = 'none'
    }
  },
  { immediate: true },
)

async function handleSubmit() {
  if (submitDisabled.value) return
  const session = openSession
  const submittedBatch = isBatch.value
  const submittedIds = [...props.selectedIds]
  const submittedUserId = props.user?.id ?? null
  const submittedMode = reclaimMode.value
  const trimmedReason = reason.value.trim()
  submitting.value = true
  try {
    if (submittedBatch) {
      const sig = JSON.stringify({ ids: submittedIds, mode: submittedMode, reason: trimmedReason })
      const idempKey = submittedMode !== 'none' ? resolveIdempKey(sig) : undefined
      const res = await subsiteAdminAPI.batchUpdateUsers({
        ids: submittedIds,
        action: 'disable',
        ...(trimmedReason ? { reason: trimmedReason } : {}),
        ...(submittedMode !== 'none' ? { reclaim_mode: submittedMode, idempotency_key: idempKey } : {}),
      })
      draftKeys.clear()
      if (submittedMode !== 'none' && res.success_count > 0 && res.failed_count === 0) {
        appStore.showSuccess(
          t('subsiteAdmin.users.disableReclaimBatchSuccess', {
            success: res.success_count,
            balance: formatSubsiteUsd(res.reclaimed_balance ?? 0, 2),
            ownerRefunded: formatSubsiteUsd(res.owner_refunded ?? 0, 2),
            forfeited: formatSubsiteUsd(res.forfeited_amount ?? 0, 2),
          }),
        )
      } else {
        notifySubsiteBatchResult(res, appStore, t)
      }
      emit('completed', { successIds: res.success_ids, batch: res })
      if (session === openSession) emit('close')
      return
    }

    if (!submittedUserId) return
    if (submittedMode === 'none') {
      await subsiteAdminAPI.updateUserStatus(submittedUserId, 'disabled', trimmedReason || undefined)
      appStore.showSuccess(t('subsiteAdmin.users.disableReclaimSuccessOnly'))
      emit('completed', { userId: submittedUserId })
      if (session === openSession) emit('close')
      return
    }

    const sig = JSON.stringify({ uid: submittedUserId, mode: submittedMode, reason: trimmedReason })
    const res = await subsiteAdminAPI.disableUserAndReclaim(submittedUserId, {
      reclaim_mode: submittedMode,
      reason: trimmedReason,
      idempotency_key: resolveIdempKey(sig),
    })
    draftKeys.clear()
    appStore.showSuccess(
      t('subsiteAdmin.users.disableReclaimSuccessWithReclaim', {
        balance: formatSubsiteUsd(res.balance_deducted, 2),
        ownerRefunded: formatSubsiteUsd(res.owner_refunded, 2),
        debtOffset: formatSubsiteUsd(res.debt_offset, 2),
        forfeited: formatSubsiteUsd(res.forfeited_amount, 2),
        bonus: formatSubsiteUsd(res.bonus_deducted, 2),
      }),
    )
    emit('completed', { userId: res.user_id || submittedUserId })
    if (session === openSession) emit('close')
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    submitting.value = false
  }
}
</script>
