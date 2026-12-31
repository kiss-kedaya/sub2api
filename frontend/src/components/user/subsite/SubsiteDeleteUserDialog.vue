<template>
  <BaseDialog
    :show="show"
    :title="isBatchMode ? t('subsiteAdmin.users.softDelete.batchDialogTitle') : t('subsiteAdmin.users.softDelete.dialogTitle')"
    width="normal"
    @close="handleClose"
  >
    <div v-if="isBatchMode || user" class="space-y-4" data-testid="subsite-delete-user-dialog">
      <!-- Batch Target Users Summary -->
      <div v-if="isBatchMode" class="space-y-2.5" data-testid="soft-delete-batch-summary">
        <div class="rounded-xl border border-default bg-elevated/45 p-3.5 text-sm">
          <p class="font-semibold text-highlighted">
            {{ t('subsiteAdmin.users.softDelete.batchSummary', { count: eligibleBatchUsers.length }) }}
          </p>
          <p
            v-if="skippedBatchCount > 0"
            class="mt-1 text-xs text-muted"
            data-testid="soft-delete-batch-skipped-note"
          >
            {{ t('subsiteAdmin.users.softDelete.batchSkippedNote', { count: skippedBatchCount }) }}
          </p>
        </div>
        <div
          v-if="eligibleBatchUsers.length > 0"
          class="max-h-48 divide-y divide-default overflow-y-auto rounded-xl border border-default bg-default"
          data-testid="soft-delete-batch-list"
        >
          <div
            v-for="target in eligibleBatchUsers"
            :key="target.id"
            class="flex items-center justify-between gap-3 px-3 py-2 text-xs"
            :data-testid="`soft-delete-batch-item-${target.id}`"
          >
            <div class="min-w-0 flex-1">
              <p class="truncate font-medium text-highlighted">{{ target.email }}</p>
              <p class="mt-0.5 flex flex-wrap items-center gap-2 text-[11px] text-muted">
                <span class="font-mono tabular-nums">#{{ target.id }}</span>
                <span>{{ t('subsiteAdmin.users.columns.lastActiveAt') }}: {{
                  formatSubsiteRelativeTime(target.last_active_at || target.last_login_at, t, undefined, 'subsiteAdmin.users.neverActive')
                }}</span>
              </p>
            </div>
            <span class="shrink-0 tabular-nums text-[11px] text-dimmed">
              {{ formatSubsiteDateTime(target.created_at) }}
            </span>
          </div>
        </div>
      </div>

      <!-- Single Target User Summary -->
      <div v-else-if="user" class="rounded-xl border border-default bg-elevated/45 p-3.5 text-sm">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <div class="min-w-0">
            <p class="truncate font-semibold text-highlighted">{{ user.email }}</p>
            <p class="mt-0.5 flex flex-wrap items-center gap-1.5 text-xs text-muted">
              <span>{{ user.username || '—' }}</span>
              <span class="rounded bg-elevated px-1.5 py-0.5 font-mono text-[11px] tabular-nums">
                #{{ user.id }}
              </span>
            </p>
          </div>
          <UBadge :color="user.status === 'active' ? 'success' : 'error'" variant="subtle" size="xs">
            {{ user.status === 'active' ? t('subsiteAdmin.users.statusActive') : t('subsiteAdmin.users.statusDisabled') }}
          </UBadge>
        </div>
        <div class="mt-2.5 flex flex-wrap items-center gap-x-4 gap-y-1 border-t border-default/60 pt-2 text-xs text-muted">
          <span>
            {{ t('subsiteAdmin.users.columns.lastActiveAt') }}:
            <strong class="font-medium text-default">{{
              formatSubsiteRelativeTime(user.last_active_at || user.last_login_at, t, undefined, 'subsiteAdmin.users.neverActive')
            }}</strong>
          </span>
          <span>
            {{ t('subsiteAdmin.users.columns.lastLoginAt') }}:
            <strong class="font-medium text-default">{{ formatSubsiteRelativeTime(user.last_login_at, t) }}</strong>
          </span>
          <span>
            {{ t('subsiteAdmin.users.columns.joinedAt') }}:
            <strong class="font-medium tabular-nums text-default">{{ formatSubsiteDateTime(user.created_at) }}</strong>
          </span>
        </div>
      </div>

      <!-- Safety Verification Checklist -->
      <div class="space-y-2 rounded-xl border border-default bg-default p-3.5">
        <p class="text-xs font-semibold uppercase tracking-wide text-muted">
          {{ t('subsiteAdmin.users.softDelete.checklistTitle') }}
        </p>
        <ul class="space-y-2 text-xs text-default">
          <li
            v-for="item in checklistItems"
            :key="item.key"
            class="flex items-start gap-2"
            :data-testid="`soft-delete-check-${item.key}`"
          >
            <UIcon
              :name="item.ok ? 'i-kubai-circle-check' : 'i-kubai-circle-x'"
              class="mt-0.5 size-4 shrink-0"
              :class="item.ok ? 'text-success' : 'text-error'"
              aria-hidden="true"
            />
            <span :class="item.ok ? 'text-default' : 'font-medium text-error'">
              {{ item.label }}
            </span>
          </li>
        </ul>
      </div>

      <UAlert
        v-if="errorMessage"
        color="error"
        variant="subtle"
        icon="i-kubai-circle-alert"
        :title="errorMessage"
        data-testid="soft-delete-error-alert"
      />

      <p class="text-xs leading-relaxed text-muted">
        {{ t('subsiteAdmin.users.softDelete.irreversibleHint') }}
      </p>
    </div>

    <template #footer>
      <div class="flex flex-wrap items-center justify-end gap-2">
        <UButton
          type="button"
          color="neutral"
          variant="subtle"
          :disabled="submitting"
          :label="t('common.cancel')"
          data-testid="cancel-soft-delete-user-btn"
          @click="handleClose"
        />
        <UButton
          type="button"
          color="error"
          icon="i-kubai-trash"
          :loading="submitting"
          :disabled="submitting || !canSubmit"
          :label="confirmLabel"
          data-testid="confirm-soft-delete-user-btn"
          @click="handleConfirm"
        />
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import { subsiteAdminAPI, type SubsiteDownstreamUser } from '@/api/subsiteAdmin'
import { useAppStore } from '@/stores'
import { isStepUpCancelled } from '@/utils/stepUpErrors'
import {
  extractSubsiteErrorMessage,
  formatSubsiteDateTime,
  formatSubsiteRelativeTime,
  formatSubsiteSoftDeleteBlockReasons,
} from '@/utils/subsiteFormat'

const props = withDefaults(
  defineProps<{
    show: boolean
    user: SubsiteDownstreamUser | null
    users?: SubsiteDownstreamUser[]
  }>(),
  {
    users: () => [],
  },
)

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'deleted', userId: number): void
  (e: 'batch-deleted', userIds: number[]): void
}>()

const { t, te } = useI18n()
const appStore = useAppStore()
const submitting = ref(false)
const batchProgress = ref<{ done: number; total: number } | null>(null)
const errorMessage = ref('')

const isBatchMode = computed(() => !props.user && props.users.length > 0)

function evaluateUserChecks(u: SubsiteDownstreamUser) {
  const reasons = new Set(u.soft_delete_block_reasons ?? [])
  const unavailable = reasons.has('eligibility_check_unavailable')
  const zeroBalance =
    !unavailable &&
    Number(u.balance ?? 0) === 0 &&
    !reasons.has('non_zero_balance') &&
    !reasons.has('non_zero_frozen_balance') &&
    !reasons.has('has_debt') &&
    !reasons.has('has_pending_settlement')
  const zeroBonus =
    !unavailable &&
    Number(u.bonus_balance ?? 0) === 0 &&
    !reasons.has('has_bonus_wallet') &&
    !reasons.has('has_bonus_ledger')
  const zeroRecharge =
    !unavailable &&
    Number(u.total_recharged ?? 0) === 0 &&
    !reasons.has('has_recharged') &&
    !reasons.has('has_payment_orders') &&
    !reasons.has('has_crypto_deposits') &&
    !reasons.has('has_redeem_codes')
  const zeroUsage =
    !unavailable &&
    Number(u.total_spent ?? 0) === 0 &&
    Number(u.total_requests ?? 0) === 0 &&
    !reasons.has('has_usage_logs') &&
    !reasons.has('has_subscriptions') &&
    !reasons.has('has_teams') &&
    !reasons.has('has_commission_records') &&
    !reasons.has('has_clawback_records') &&
    !reasons.has('has_affiliate_records') &&
    !reasons.has('has_withdrawals') &&
    !reasons.has('has_invoices') &&
    !reasons.has('owns_subsite') &&
    !reasons.has('subsite_owner') &&
    !reasons.has('non_user_role')
  return {
    zeroBalance,
    zeroBonus,
    zeroRecharge,
    zeroUsage,
    eligible: Boolean(u.can_soft_delete) && zeroBalance && zeroBonus && zeroRecharge && zeroUsage,
  }
}

const eligibleBatchUsers = computed(() =>
  isBatchMode.value ? props.users.filter((u) => evaluateUserChecks(u).eligible) : [],
)
const skippedBatchCount = computed(() =>
  isBatchMode.value ? Math.max(0, props.users.length - eligibleBatchUsers.value.length) : 0,
)

watch(
  [() => props.show, () => props.user?.id ?? null, () => props.users.length],
  ([open]) => {
    if (open) {
      errorMessage.value = ''
      batchProgress.value = null
    }
  },
)

const checklistItems = computed(() => {
  if (isBatchMode.value) {
    const ok = eligibleBatchUsers.value.length > 0
    return [
      { key: 'balance', ok, label: t('subsiteAdmin.users.softDelete.checkBalance') },
      { key: 'bonus', ok, label: t('subsiteAdmin.users.softDelete.checkBonus') },
      { key: 'recharge', ok, label: t('subsiteAdmin.users.softDelete.checkRecharge') },
      { key: 'usage', ok, label: t('subsiteAdmin.users.softDelete.checkUsage') },
    ]
  }
  const u = props.user
  if (!u) return []
  const c = evaluateUserChecks(u)
  return [
    { key: 'balance', ok: c.zeroBalance, label: t('subsiteAdmin.users.softDelete.checkBalance') },
    { key: 'bonus', ok: c.zeroBonus, label: t('subsiteAdmin.users.softDelete.checkBonus') },
    { key: 'recharge', ok: c.zeroRecharge, label: t('subsiteAdmin.users.softDelete.checkRecharge') },
    { key: 'usage', ok: c.zeroUsage, label: t('subsiteAdmin.users.softDelete.checkUsage') },
  ]
})

const allChecksPassed = computed(
  () => Boolean(props.user?.can_soft_delete) && checklistItems.value.every((item) => item.ok),
)

const canSubmit = computed(() =>
  isBatchMode.value ? eligibleBatchUsers.value.length > 0 : Boolean(props.user) && allChecksPassed.value,
)

const confirmLabel = computed(() => {
  if (submitting.value && batchProgress.value) {
    return t('subsiteAdmin.users.softDelete.batchProgress', batchProgress.value)
  }
  if (isBatchMode.value) {
    return t('subsiteAdmin.users.softDelete.batchConfirmButton', { count: eligibleBatchUsers.value.length })
  }
  return t('subsiteAdmin.users.softDelete.confirmButton')
})

function parseBlockReasons(raw: unknown): string[] {
  if (Array.isArray(raw)) {
    return raw
      .map((item) => (typeof item === 'string' ? item.trim() : ''))
      .filter(Boolean)
  }
  if (typeof raw === 'string') {
    return raw
      .split(',')
      .map((item) => item.trim())
      .filter(Boolean)
  }
  return []
}

function handleClose() {
  if (submitting.value) return
  emit('close')
}

function extractSoftDeleteError(error: unknown): string {
  const errObj = error as {
    response?: {
      data?: {
        details?: { reasons?: string[] | string }
        metadata?: { reasons?: string[] | string }
        code?: string
      }
    }
    details?: { reasons?: string[] | string }
    metadata?: { reasons?: string[] | string }
  }
  const reasons = [
    errObj?.response?.data?.details?.reasons,
    errObj?.response?.data?.metadata?.reasons,
    errObj?.details?.reasons,
    errObj?.metadata?.reasons,
  ]
    .map(parseBlockReasons)
    .find((list) => list.length > 0)
  if (reasons && reasons.length > 0) {
    return formatSubsiteSoftDeleteBlockReasons(reasons, t, te)
  }
  return extractSubsiteErrorMessage(error, t('common.unknownError'), t)
}

async function handleConfirm() {
  if (submitting.value || !canSubmit.value) return
  if (isBatchMode.value) {
    const targets = [...eligibleBatchUsers.value]
    if (targets.length === 0) return
    submitting.value = true
    errorMessage.value = ''
    batchProgress.value = { done: 0, total: targets.length }
    const succeededIds: number[] = []
    let failedCount = 0
    let lastError = ''
    let stepUpCancelled = false
    try {
      for (const target of targets) {
        try {
          await subsiteAdminAPI.softDeleteUser(target.id)
          succeededIds.push(target.id)
        } catch (error) {
          if (isStepUpCancelled(error)) {
            stepUpCancelled = true
            break
          }
          failedCount += 1
          lastError = extractSoftDeleteError(error)
        } finally {
          batchProgress.value = { done: succeededIds.length + failedCount, total: targets.length }
        }
      }
      if (succeededIds.length > 0) {
        emit('batch-deleted', succeededIds)
      }
      if (stepUpCancelled) return
      if (failedCount === 0 && succeededIds.length > 0) {
        appStore.showSuccess(t('subsiteAdmin.users.softDelete.batchSuccess', { count: succeededIds.length }))
        emit('close')
      } else if (succeededIds.length > 0) {
        appStore.showWarning(
          t('subsiteAdmin.users.softDelete.batchPartial', { succeeded: succeededIds.length, failed: failedCount }),
        )
        emit('close')
      } else {
        errorMessage.value = lastError || t('subsiteAdmin.users.softDelete.ineligibleFallback')
      }
    } finally {
      submitting.value = false
      batchProgress.value = null
    }
    return
  }

  const target = props.user
  if (!target || !allChecksPassed.value) return
  submitting.value = true
  errorMessage.value = ''
  try {
    await subsiteAdminAPI.softDeleteUser(target.id)
    appStore.showSuccess(t('subsiteAdmin.users.softDelete.success', { email: target.email }))
    emit('deleted', target.id)
    emit('close')
  } catch (error) {
    if (isStepUpCancelled(error)) return
    errorMessage.value = extractSoftDeleteError(error)
  } finally {
    submitting.value = false
  }
}
</script>
