<template>
  <BaseDialog
    :show="show"
    :title="t('subsiteAdmin.users.clawbackTitle')"
    width="normal"
    @close="handleClose"
  >
    <div class="space-y-4" data-testid="subsite-clawback-dialog">
      <!-- Target Customer (locked chip when preselected, searchable Select when opened from Finance) -->
      <div v-if="user" class="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-default bg-elevated/45 px-3.5 py-2.5">
        <div class="min-w-0">
          <div class="truncate text-sm font-semibold text-highlighted">
            {{ user.email || user.username || `#${user.id}` }}
          </div>
          <div class="mt-0.5 flex items-center gap-2 text-xs text-muted">
            <span v-if="user.username">{{ user.username }}</span>
            <span class="font-mono tabular-nums">#{{ user.id }}</span>
          </div>
        </div>
        <UBadge color="neutral" variant="subtle" size="xs" :label="t('subsiteAdmin.users.clawbackUserLabel')" />
      </div>

      <UFormField v-else :label="t('subsiteAdmin.users.clawbackUserLabel')" required>
        <Select
          v-model="selectedUserId"
          :options="userOptions"
          :loading="usersLoading"
          :placeholder="t('subsiteAdmin.users.clawbackSelectUser')"
          data-testid="clawback-user-select"
          @search="handleUserSearch"
        />
      </UFormField>

      <!-- Live Preview Loading / Error -->
      <div v-if="previewLoading" class="space-y-2.5 py-2" data-testid="clawback-preview-loading">
        <Skeleton class="h-16 w-full rounded-xl" />
        <Skeleton class="h-24 w-full rounded-xl" />
      </div>

      <UAlert
        v-else-if="previewError"
        color="error"
        variant="subtle"
        icon="i-lucide-triangle-alert"
        :title="t('subsiteAdmin.users.clawbackPreviewFailed')"
        :description="previewError"
        data-testid="clawback-preview-error"
      >
        <template #actions>
          <UButton
            size="xs"
            color="error"
            variant="soft"
            :label="t('common.tryAgain')"
            data-testid="clawback-preview-retry"
            @click="refreshPreview"
          />
        </template>
      </UAlert>

      <template v-else-if="preview">
        <!-- Channel Switcher -->
        <div class="space-y-2">
          <p class="text-xs font-medium text-muted">{{ t('subsiteAdmin.users.clawbackChannelLabel') }}</p>
          <div class="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
            <button
              type="button"
              class="flex flex-col items-start gap-1 rounded-xl border p-3 text-left transition-colors"
              :class="
                channel === 'bonus'
                  ? 'border-primary bg-primary/8 text-highlighted ring-1 ring-primary/30'
                  : 'border-default bg-default text-default hover:bg-elevated/50'
              "
              :aria-pressed="channel === 'bonus'"
              data-testid="clawback-channel-bonus"
              @click="selectChannel('bonus')"
            >
              <span class="flex items-center gap-1.5 text-xs font-semibold">
                <UIcon name="i-lucide-sparkles" class="size-4 text-primary" />
                <span>{{ t('subsiteAdmin.users.clawbackChannelBonus') }}</span>
              </span>
              <span class="text-[11px] leading-4 text-muted">
                {{ t('subsiteAdmin.users.clawbackChannelBonusDesc') }}
              </span>
            </button>

            <button
              type="button"
              class="flex flex-col items-start gap-1 rounded-xl border p-3 text-left transition-colors"
              :class="
                channel === 'balance'
                  ? 'border-primary bg-primary/8 text-highlighted ring-1 ring-primary/30'
                  : 'border-default bg-default text-default hover:bg-elevated/50'
              "
              :aria-pressed="channel === 'balance'"
              data-testid="clawback-channel-balance"
              @click="selectChannel('balance')"
            >
              <span class="flex items-center gap-1.5 text-xs font-semibold">
                <UIcon name="i-lucide-wallet" class="size-4 text-warning" />
                <span>{{ t('subsiteAdmin.users.clawbackChannelBalance') }}</span>
              </span>
              <span class="text-[11px] leading-4 text-muted">
                {{ t('subsiteAdmin.users.clawbackChannelBalanceDesc') }}
              </span>
            </button>
          </div>
        </div>

        <UForm
          id="subsite-clawback-form"
          :state="formState"
          class="space-y-4"
          @submit="handleSubmit"
        >
          <!-- Channel A: Subsite Bonus Wallet -->
          <template v-if="channel === 'bonus'">
            <div class="flex items-center justify-between gap-3 rounded-xl border border-default bg-elevated/40 px-3.5 py-2.5 text-sm">
              <span class="text-muted">{{ t('subsiteAdmin.users.clawbackBonusBalance') }}</span>
              <span class="font-semibold tabular-nums text-highlighted" data-testid="clawback-bonus-balance-val">
                {{ formatSubsiteUsd(preview.bonus_balance, 4) }}
              </span>
            </div>

            <UAlert
              v-if="preview.bonus_balance <= 0"
              color="warning"
              variant="subtle"
              icon="i-lucide-info"
              :description="t('subsiteAdmin.users.clawbackEmptyBonus')"
              data-testid="clawback-empty-bonus"
            />

            <UFormField :label="t('subsiteAdmin.users.clawbackAmountLabel')" required>
              <div class="flex items-center gap-2">
                <UInput
                  v-model.number="bonusAmount"
                  type="number"
                  min="0.0001"
                  :max="preview.bonus_balance"
                  step="any"
                  :disabled="preview.bonus_balance <= 0 || readOnly"
                  class="min-w-0 flex-1"
                  data-testid="clawback-bonus-amount-input"
                  @update:model-value="handleBonusAmountInput"
                >
                  <template #leading><span class="text-muted">$</span></template>
                </UInput>
                <UButton
                  type="button"
                  color="warning"
                  variant="soft"
                  size="md"
                  :disabled="preview.bonus_balance <= 0 || readOnly"
                  :label="t('subsiteAdmin.users.clawbackZeroOut')"
                  data-testid="clawback-zero-out-btn"
                  @click="applyZeroOut"
                />
              </div>
              <p v-if="zeroOut" class="mt-1.5 text-xs font-medium text-warning" data-testid="clawback-zero-out-active">
                {{ t('subsiteAdmin.users.clawbackZeroOutActive') }}
              </p>
            </UFormField>
          </template>

          <!-- Channel B: Owner Net-Funded Main Balance -->
          <template v-else>
            <dl class="grid grid-cols-2 gap-3 rounded-xl border border-default bg-elevated/40 p-3.5 text-xs">
              <div>
                <dt class="text-muted">{{ t('subsiteAdmin.users.clawbackUserBalance') }}</dt>
                <dd class="mt-0.5 text-sm font-semibold tabular-nums text-highlighted">
                  {{ formatSubsiteUsd(preview.user_balance, 4) }}
                </dd>
              </div>
              <div>
                <dt class="text-muted">{{ t('subsiteAdmin.users.clawbackUnsettledBalance') }}</dt>
                <dd class="mt-0.5 text-sm font-semibold tabular-nums text-warning">
                  {{ formatSubsiteUsd(preview.unsettled_balance, 4) }}
                </dd>
              </div>
              <div>
                <dt class="text-muted">{{ t('subsiteAdmin.users.clawbackAvailableBalance') }}</dt>
                <dd class="mt-0.5 text-sm font-semibold tabular-nums text-highlighted">
                  {{ formatSubsiteUsd(preview.available_balance, 4) }}
                </dd>
              </div>
              <div>
                <dt class="text-muted">{{ t('subsiteAdmin.users.clawbackOwnerNetFunded') }}</dt>
                <dd class="mt-0.5 text-sm font-semibold tabular-nums text-highlighted">
                  {{ formatSubsiteUsd(preview.owner_net_funded, 4) }}
                </dd>
              </div>
              <div class="col-span-2 flex items-center justify-between gap-2 border-t border-default pt-2.5">
                <dt class="font-medium text-default">{{ t('subsiteAdmin.users.clawbackMaxBalance') }}</dt>
                <dd class="text-sm font-bold tabular-nums text-primary" data-testid="clawback-max-balance-val">
                  {{ formatSubsiteUsd(preview.max_balance_clawback, 4) }}
                </dd>
              </div>
              <div v-if="preview.owner_debt_balance > 0" class="col-span-2 flex items-center justify-between gap-2 text-xs">
                <dt class="text-muted">{{ t('subsiteAdmin.users.clawbackOwnerDebtBalance') }}</dt>
                <dd class="font-semibold tabular-nums text-error">
                  {{ formatSubsiteUsd(preview.owner_debt_balance, 4) }}
                </dd>
              </div>
            </dl>

            <p class="text-xs leading-5 text-muted">
              {{ t('subsiteAdmin.users.clawbackMaxCapNote') }}
            </p>

            <UAlert
              v-if="preview.max_balance_clawback <= 0"
              color="warning"
              variant="subtle"
              icon="i-lucide-info"
              :description="
                preview.available_balance <= 0
                  ? t('subsiteAdmin.users.clawbackEmptyBalanceNoFunds')
                  : t('subsiteAdmin.users.clawbackEmptyBalanceNoFunded')
              "
              data-testid="clawback-empty-balance"
            />

            <UFormField :label="t('subsiteAdmin.users.clawbackAmountLabel')" required>
              <div class="flex items-center gap-2">
                <UInput
                  v-model.number="balanceAmount"
                  type="number"
                  min="0.0001"
                  :max="preview.max_balance_clawback"
                  step="any"
                  :disabled="preview.max_balance_clawback <= 0 || readOnly"
                  class="min-w-0 flex-1"
                  data-testid="clawback-balance-amount-input"
                >
                  <template #leading><span class="text-muted">$</span></template>
                </UInput>
                <UButton
                  type="button"
                  color="neutral"
                  variant="outline"
                  size="md"
                  :disabled="preview.max_balance_clawback <= 0 || readOnly"
                  :label="t('subsiteAdmin.users.clawbackFillMax')"
                  data-testid="clawback-max-balance-btn"
                  @click="applyMaxBalance"
                />
              </div>
            </UFormField>

            <UAlert
              v-if="validBalanceAmount > 0"
              color="info"
              variant="subtle"
              icon="i-lucide-calculator"
              :title="t('subsiteAdmin.users.clawbackDebtPreviewTitle')"
              :description="
                preview.owner_debt_balance > 0
                  ? t('subsiteAdmin.users.clawbackDebtPreviewWithOffset', {
                      debtOffset: formatSubsiteUsd(projectedDebtOffset, 2),
                      ownerRefunded: formatSubsiteUsd(projectedOwnerRefund, 2),
                    })
                  : t('subsiteAdmin.users.clawbackDebtPreviewFullReturn', {
                      ownerRefunded: formatSubsiteUsd(projectedOwnerRefund, 2),
                    })
              "
              data-testid="clawback-debt-preview"
            />
          </template>

          <UFormField :label="t('subsiteAdmin.users.clawbackReasonLabel')" required>
            <UTextarea
              v-model="reason"
              :rows="3"
              maxlength="500"
              required
              :disabled="readOnly"
              class="w-full"
              :placeholder="t('subsiteAdmin.users.clawbackReasonPlaceholder')"
              data-testid="clawback-reason-input"
            />
          </UFormField>

          <p class="flex items-center gap-1.5 text-xs text-muted">
            <UIcon name="i-lucide-shield-alert" class="size-4 shrink-0 text-warning" />
            <span>{{ t('subsiteAdmin.users.clawbackStepUpNote') }}</span>
          </p>
        </UForm>
      </template>
    </div>

    <template #footer>
      <div class="flex justify-end gap-2">
        <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="handleClose" />
        <UButton
          type="submit"
          form="subsite-clawback-form"
          color="error"
          :loading="submitting"
          :disabled="submitDisabled"
          :label="submitting ? t('common.processing') : t('subsiteAdmin.users.clawbackSubmit')"
          data-testid="clawback-submit-btn"
        />
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Select from '@/components/common/Select.vue'
import Skeleton from '@/components/common/Skeleton.vue'
import { useAppStore } from '@/stores/app'
import {
  subsiteAdminAPI,
  type SubsiteDownstreamUser,
  type SubsiteUserClawbackPreview,
} from '@/api/subsiteAdmin'
import { extractApiErrorCode, extractI18nErrorMessage } from '@/utils/apiError'
import { isStepUpBlocked, isStepUpCancelled, stepUpBlockReason } from '@/utils/stepUpErrors'
import { extractSubsiteErrorMessage, formatSubsiteUsd } from '@/utils/subsiteFormat'

export interface SubsiteClawbackCompletedEvent {
  channel: 'bonus' | 'balance'
  userId: number
  deductedAmount: number
}

const props = withDefaults(
  defineProps<{
    show: boolean
    user?: SubsiteDownstreamUser | null
    readOnly?: boolean
    defaultChannel?: 'bonus' | 'balance'
  }>(),
  {
    user: null,
    readOnly: false,
    defaultChannel: 'bonus',
  },
)

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'completed', payload: SubsiteClawbackCompletedEvent): void
}>()

const { t, te } = useI18n()
const appStore = useAppStore()

const selectedUserId = ref<number | null>(null)
const userList = ref<SubsiteDownstreamUser[]>([])
const usersLoading = ref(false)

const preview = ref<SubsiteUserClawbackPreview | null>(null)
const previewLoading = ref(false)
const previewError = ref('')
let previewSeq = 0

const channel = ref<'bonus' | 'balance'>(props.defaultChannel)
const bonusAmount = ref<number>(0)
const zeroOut = ref(false)
const balanceAmount = ref<number>(0)
const reason = ref('')
const draftIdempotencyKeys = new Map<string, string>()
const submitting = ref(false)

const formState = reactive({
  get amount() {
    return channel.value === 'bonus' ? bonusAmount.value : balanceAmount.value
  },
  get reason() {
    return reason.value
  },
})

const userOptions = computed(() =>
  userList.value.map((u) => ({
    value: u.id,
    label: `${u.email || u.username || `#${u.id}`} (#${u.id})`,
  })),
)

const effectiveUserId = computed(() => props.user?.id ?? selectedUserId.value ?? null)

const validBalanceAmount = computed(() => {
  if (!preview.value || channel.value !== 'balance') return 0
  const amt = Number(balanceAmount.value)
  if (!Number.isFinite(amt) || amt <= 0) return 0
  if (amt > preview.value.max_balance_clawback + 1e-8) return 0
  return amt
})

const projectedDebtOffset = computed(() => {
  if (!preview.value || validBalanceAmount.value <= 0) return 0
  return Math.min(validBalanceAmount.value, Math.max(0, preview.value.owner_debt_balance))
})

const projectedOwnerRefund = computed(() => {
  if (validBalanceAmount.value <= 0) return 0
  return Math.max(0, validBalanceAmount.value - projectedDebtOffset.value)
})

const submitDisabled = computed(() => {
  if (props.readOnly || submitting.value || !preview.value || !effectiveUserId.value) return true
  if (!reason.value.trim()) return true
  if (channel.value === 'bonus') {
    if (preview.value.bonus_balance <= 0) return true
    if (zeroOut.value) return false
    const amt = Number(bonusAmount.value)
    return !Number.isFinite(amt) || amt <= 0 || amt > preview.value.bonus_balance + 1e-8
  }
  if (preview.value.max_balance_clawback <= 0) return true
  return validBalanceAmount.value <= 0
})

function generateIdempotencyKey(): string {
  return globalThis.crypto?.randomUUID?.() ?? `cb-${Date.now()}-${Math.random().toString(36).slice(2, 10)}`
}

function buildClawbackPayloadSignature(uid: number, trimmedReason: string): string {
  if (channel.value === 'bonus') {
    return JSON.stringify({
      uid,
      channel: 'bonus',
      zero_out: Boolean(zeroOut.value),
      amount: zeroOut.value ? null : Number(bonusAmount.value),
      reason: trimmedReason,
    })
  }
  return JSON.stringify({
    uid,
    channel: 'balance',
    amount: Number(balanceAmount.value),
    reason: trimmedReason,
  })
}

function resolveDraftIdempotencyKey(signature: string): string {
  let key = draftIdempotencyKeys.get(signature)
  if (!key) {
    key = generateIdempotencyKey()
    draftIdempotencyKeys.set(signature, key)
  }
  return key
}

function extractClawbackError(error: unknown, fallback: string): string {
  if (isStepUpBlocked(error)) {
    return stepUpBlockReason(error) === 'STEP_UP_ADMIN_API_KEY_FORBIDDEN'
      ? t('stepUp.adminApiKeyForbidden')
      : t('stepUp.notEnabled')
  }
  const translateWithTe = Object.assign(
    (key: string, params?: Record<string, unknown>) => (params ? t(key, params) : t(key)),
    typeof te === 'function' ? { te } : {},
  )
  const code = extractApiErrorCode(error)
  if (code) {
    const subsiteKey = `subsiteAdmin.errors.${code}`
    if ((typeof te === 'function' && te(subsiteKey)) || t(subsiteKey) !== subsiteKey) {
      return extractI18nErrorMessage(error, translateWithTe, 'subsiteAdmin.errors', fallback)
    }
  }
  return extractSubsiteErrorMessage(error, fallback, translateWithTe)
}

async function fetchUsers(search = '') {
  usersLoading.value = true
  try {
    const res = await subsiteAdminAPI.listUsers({
      page: 1,
      page_size: 20,
      ...(search.trim() ? { search: search.trim() } : {}),
    })
    userList.value = res.items || []
    if (!props.user && !selectedUserId.value && userList.value.length > 0) {
      selectedUserId.value = userList.value[0].id
    }
  } catch {
    // Keep existing list on search failure
  } finally {
    usersLoading.value = false
  }
}

function handleUserSearch(term: string) {
  void fetchUsers(term)
}

async function loadPreview(userId: number) {
  const seq = ++previewSeq
  previewLoading.value = true
  previewError.value = ''
  try {
    const data = await subsiteAdminAPI.getUserClawbackPreview(userId)
    if (seq !== previewSeq) return
    preview.value = data
    zeroOut.value = false
    bonusAmount.value = data.bonus_balance > 0 ? data.bonus_balance : 0
    balanceAmount.value = data.max_balance_clawback > 0 ? data.max_balance_clawback : 0
  } catch (error) {
    if (seq !== previewSeq) return
    preview.value = null
    previewError.value = extractClawbackError(error, t('subsiteAdmin.users.clawbackPreviewFailed'))
  } finally {
    if (seq === previewSeq) {
      previewLoading.value = false
    }
  }
}

function refreshPreview() {
  if (effectiveUserId.value) {
    void loadPreview(effectiveUserId.value)
  }
}

function selectChannel(next: 'bonus' | 'balance') {
  if (channel.value === next) return
  channel.value = next
}

function applyZeroOut() {
  if (!preview.value || preview.value.bonus_balance <= 0) return
  bonusAmount.value = preview.value.bonus_balance
  zeroOut.value = true
}

function handleBonusAmountInput(val: string | number) {
  if (!preview.value) {
    zeroOut.value = false
    return
  }
  const num = Number(val)
  if (zeroOut.value && (!Number.isFinite(num) || Math.abs(num - preview.value.bonus_balance) > 1e-8)) {
    zeroOut.value = false
  }
}

function applyMaxBalance() {
  if (!preview.value || preview.value.max_balance_clawback <= 0) return
  balanceAmount.value = preview.value.max_balance_clawback
}

function resetState() {
  preview.value = null
  previewError.value = ''
  previewLoading.value = false
  channel.value = props.defaultChannel
  bonusAmount.value = 0
  zeroOut.value = false
  balanceAmount.value = 0
  reason.value = ''
  draftIdempotencyKeys.clear()
}

watch(
  () => props.show,
  (visible) => {
    if (!visible) {
      previewSeq++
      return
    }
    resetState()
    if (props.user) {
      selectedUserId.value = props.user.id
      void loadPreview(props.user.id)
    } else {
      selectedUserId.value = null
      void fetchUsers('')
    }
  },
)

watch(selectedUserId, (uid) => {
  if (!props.show || props.user || !uid) return
  void loadPreview(uid)
})

function handleClose() {
  emit('close')
}

async function handleSubmit() {
  if (submitDisabled.value || !effectiveUserId.value) return
  const uid = effectiveUserId.value
  const trimmedReason = reason.value.trim()
  const payloadSignature = buildClawbackPayloadSignature(uid, trimmedReason)
  const requestIdempotencyKey = resolveDraftIdempotencyKey(payloadSignature)
  submitting.value = true
  try {
    if (channel.value === 'bonus') {
      const res = await subsiteAdminAPI.clawbackUserBonus(uid, {
        ...(zeroOut.value ? { zero_out: true } : { amount: Number(bonusAmount.value), zero_out: false }),
        reason: trimmedReason,
        idempotency_key: requestIdempotencyKey,
      })
      draftIdempotencyKeys.clear()
      appStore.showSuccess(
        t('subsiteAdmin.users.clawbackSuccessBonus', {
          amount: formatSubsiteUsd(res.deducted_amount, 2),
        }),
      )
      emit('completed', {
        channel: 'bonus',
        userId: res.user_id,
        deductedAmount: res.deducted_amount,
      })
      emit('close')
      return
    }

    const res = await subsiteAdminAPI.clawbackUserBalance(uid, {
      amount: Number(balanceAmount.value),
      reason: trimmedReason,
      idempotency_key: requestIdempotencyKey,
    })
    draftIdempotencyKeys.clear()
    appStore.showSuccess(
      t('subsiteAdmin.users.clawbackSuccessBalance', {
        amount: formatSubsiteUsd(res.deducted_amount, 2),
        debtOffset: formatSubsiteUsd(res.debt_offset, 2),
        ownerRefunded: formatSubsiteUsd(res.owner_refunded, 2),
      }),
    )
    emit('completed', {
      channel: 'balance',
      userId: res.user_id,
      deductedAmount: res.deducted_amount,
    })
    emit('close')
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractClawbackError(error, t('common.unknownError')))
  } finally {
    submitting.value = false
  }
}
</script>
