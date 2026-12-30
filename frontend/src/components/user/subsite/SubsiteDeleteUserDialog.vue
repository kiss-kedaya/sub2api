<template>
  <BaseDialog
    :show="show"
    :title="t('subsiteAdmin.users.softDelete.dialogTitle')"
    width="normal"
    @close="handleClose"
  >
    <div v-if="user" class="space-y-4" data-testid="subsite-delete-user-dialog">
      <!-- Target User Summary -->
      <div class="rounded-xl border border-default bg-elevated/45 p-3.5 text-sm">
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
          :disabled="submitting || !user || !allChecksPassed"
          :label="t('subsiteAdmin.users.softDelete.confirmButton')"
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

const props = defineProps<{
  show: boolean
  user: SubsiteDownstreamUser | null
}>()

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'deleted', userId: number): void
}>()

const { t, te } = useI18n()
const appStore = useAppStore()
const submitting = ref(false)
const errorMessage = ref('')

watch(
  [() => props.show, () => props.user?.id ?? null],
  ([open]) => {
    if (open) {
      errorMessage.value = ''
    }
  },
)

const checklistItems = computed(() => {
  const u = props.user
  if (!u) return []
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
  return [
    { key: 'balance', ok: zeroBalance, label: t('subsiteAdmin.users.softDelete.checkBalance') },
    { key: 'bonus', ok: zeroBonus, label: t('subsiteAdmin.users.softDelete.checkBonus') },
    { key: 'recharge', ok: zeroRecharge, label: t('subsiteAdmin.users.softDelete.checkRecharge') },
    { key: 'usage', ok: zeroUsage, label: t('subsiteAdmin.users.softDelete.checkUsage') },
  ]
})

const allChecksPassed = computed(
  () => Boolean(props.user?.can_soft_delete) && checklistItems.value.every((item) => item.ok),
)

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

async function handleConfirm() {
  const target = props.user
  if (!target || submitting.value || !allChecksPassed.value) return
  submitting.value = true
  errorMessage.value = ''
  try {
    await subsiteAdminAPI.softDeleteUser(target.id)
    appStore.showSuccess(t('subsiteAdmin.users.softDelete.success', { email: target.email }))
    emit('deleted', target.id)
    emit('close')
  } catch (error) {
    if (isStepUpCancelled(error)) return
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
      errorMessage.value = formatSubsiteSoftDeleteBlockReasons(reasons, t, te)
    } else {
      errorMessage.value = extractSubsiteErrorMessage(error, t('common.unknownError'), t)
    }
  } finally {
    submitting.value = false
  }
}
</script>
