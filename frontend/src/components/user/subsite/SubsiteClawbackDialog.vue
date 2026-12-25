<template>
  <BaseDialog
    :show="show"
    :title="t('subsiteAdmin.users.clawbackTitle')"
    :help="clawbackDialogHelp"
    help-width-class="w-72"
    width="normal"
    @close="handleClose"
  >
    <div class="space-y-3" data-testid="subsite-clawback-dialog">
      <!-- Target Customer (locked chip when preselected, searchable Select when opened from Finance) -->
      <div v-if="user" class="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-default bg-elevated/45 px-3.5 py-2.5">
        <div class="min-w-0">
          <div class="truncate text-sm font-semibold text-highlighted">
            {{ user.email || user.username || `#${user.id}` }}
          </div>
          <div class="mt-0.5 flex flex-wrap items-center gap-2 text-xs text-muted">
            <span v-if="user.username">{{ user.username }}</span>
            <span class="font-mono tabular-nums">#{{ user.id }}</span>
            <UBadge
              v-if="preview?.balance_disabled ?? user.balance_disabled"
              color="warning"
              variant="subtle"
              size="xs"
            >
              {{ t('subsiteAdmin.users.balanceDisabledBadge') }}
            </UBadge>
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
        <USkeleton class="h-16 w-full rounded-xl" />
        <USkeleton class="h-24 w-full rounded-xl" />
      </div>

      <UAlert
        v-else-if="previewError"
        color="error"
        variant="subtle"
        icon="i-kubai-triangle-alert"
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
        <!-- Channel Switcher (Main Balance first since most subsite cards/transfers live here) -->
        <div class="space-y-2">
          <div class="flex items-center gap-1">
            <p class="text-xs font-medium text-muted">{{ t('subsiteAdmin.users.clawbackChannelLabel') }}</p>
            <HelpTooltip
              trigger="auto"
              width-class="w-72"
              :aria-label="t('subsiteAdmin.users.clawbackChannelLabel')"
            >
              <span class="block">{{ t('subsiteAdmin.users.clawbackChannelBalanceDesc') }}</span>
              <span class="mt-1 block">{{ t('subsiteAdmin.users.clawbackChannelBonusDesc') }}</span>
            </HelpTooltip>
          </div>
          <div class="grid grid-cols-2 gap-2">
            <button
              type="button"
              class="flex min-h-11 flex-col items-start justify-center gap-0.5 rounded-xl border px-3 py-2 text-left transition-colors"
              :class="
                channel === 'balance'
                  ? 'border-primary bg-primary/8 text-highlighted ring-1 ring-primary/30'
                  : 'border-default bg-default text-default hover:bg-elevated/50'
              "
              :aria-pressed="channel === 'balance'"
              data-testid="clawback-channel-balance"
              @click="selectChannel('balance')"
            >
              <span class="flex w-full items-center justify-between gap-2 text-xs font-semibold">
                <span class="flex min-w-0 items-center gap-1.5">
                  <UIcon name="i-kubai-wallet" class="size-4 shrink-0 text-primary" />
                  <span class="truncate">{{ t('subsiteAdmin.users.clawbackChannelBalance') }}</span>
                </span>
                <span class="shrink-0 font-mono text-xs font-bold tabular-nums text-primary">
                  {{ formatSubsiteUsd(effectiveMaxBalanceClawback, 2) }}
                </span>
              </span>
            </button>

            <button
              type="button"
              class="flex min-h-11 flex-col items-start justify-center gap-0.5 rounded-xl border px-3 py-2 text-left transition-colors"
              :class="
                channel === 'bonus'
                  ? 'border-primary bg-primary/8 text-highlighted ring-1 ring-primary/30'
                  : 'border-default bg-default text-default hover:bg-elevated/50'
              "
              :aria-pressed="channel === 'bonus'"
              data-testid="clawback-channel-bonus"
              @click="selectChannel('bonus')"
            >
              <span class="flex w-full items-center justify-between gap-2 text-xs font-semibold">
                <span class="flex min-w-0 items-center gap-1.5">
                  <UIcon name="i-kubai-sparkles" class="size-4 shrink-0 text-warning" />
                  <span class="truncate">{{ t('subsiteAdmin.users.clawbackChannelBonus') }}</span>
                </span>
                <span class="shrink-0 font-mono text-xs font-bold tabular-nums text-highlighted">
                  {{ formatSubsiteUsd(preview.bonus_balance, 2) }}
                </span>
              </span>
            </button>
          </div>
        </div>

        <UForm
          id="subsite-clawback-form"
          :state="formState"
          class="space-y-3"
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
              icon="i-kubai-info"
              :description="t('subsiteAdmin.users.clawbackEmptyBonus')"
              data-testid="clawback-empty-bonus"
            />

            <UFormField :label="t('subsiteAdmin.users.clawbackAmountLabel')" required>
              <div class="flex flex-wrap items-center gap-2 sm:flex-nowrap">
                <UInput
                  v-model.number="bonusAmount"
                  type="number"
                  inputmode="decimal"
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
                  class="min-h-10 shrink-0"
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

          <!-- Channel B: Two-Tier Main Balance (Owner-Funded Refundable + Non-Owner-Funded Forfeit) -->
          <template v-else>
            <dl class="grid grid-cols-2 gap-3 rounded-xl border border-default bg-elevated/40 p-3.5 text-xs">
              <div class="min-w-0">
                <dt class="truncate text-muted">{{ t('subsiteAdmin.users.clawbackUserBalance') }}</dt>
                <dd class="mt-0.5 text-sm font-semibold tabular-nums text-highlighted">
                  {{ formatSubsiteUsd(preview.user_balance, 4) }}
                </dd>
              </div>
              <div class="min-w-0">
                <dt class="truncate text-muted">{{ t('subsiteAdmin.users.clawbackUnsettledBalance') }}</dt>
                <dd class="mt-0.5 text-sm font-semibold tabular-nums text-warning">
                  {{ formatSubsiteUsd(preview.unsettled_balance, 4) }}
                </dd>
              </div>
              <div class="min-w-0">
                <dt class="leading-4 text-muted">
                  {{
                    showOnlineReclaimableSection
                      ? t('subsiteAdmin.users.clawbackTotalRefundableCap')
                      : t('subsiteAdmin.users.clawbackOwnerNetFunded')
                  }}
                </dt>
                <dd class="mt-0.5 text-sm font-semibold tabular-nums text-success" data-testid="clawback-refundable-val">
                  {{ formatSubsiteUsd(effectiveMaxRefundable, 4) }}
                </dd>
                <p v-if="showOnlineReclaimableSection" class="mt-0.5 text-[11px] leading-4 text-muted tabular-nums">
                  {{
                    t('subsiteAdmin.users.clawbackRefundableBreakdown', {
                      ownerFunded: formatSubsiteUsd(effectiveTier1aRefundable, 4),
                      online: formatSubsiteUsd(effectiveOnlineReclaimable, 4),
                    })
                  }}
                </p>
              </div>
              <div class="min-w-0">
                <dt class="leading-4 text-muted">{{ t('subsiteAdmin.users.clawbackForfeitableBalance') }}</dt>
                <dd class="mt-0.5 text-sm font-semibold tabular-nums text-warning" data-testid="clawback-forfeitable-val">
                  {{ formatSubsiteUsd(effectiveForfeitable, 4) }}
                </dd>
              </div>
              <div
                v-if="showOnlineReclaimableSection"
                class="col-span-2 rounded-lg border border-primary/25 bg-primary/5 px-3 py-2 text-xs"
                data-testid="clawback-online-reclaimable-box"
              >
                <div class="flex flex-wrap items-center justify-between gap-2">
                  <dt class="inline-flex items-center gap-1 font-medium text-highlighted">
                    <span>{{ t('subsiteAdmin.users.clawbackOnlineReclaimableTitle') }}</span>
                    <HelpTooltip
                      trigger="auto"
                      :content="t('subsiteAdmin.users.clawbackOnlineReclaimableHint')"
                      :aria-label="t('subsiteAdmin.users.clawbackOnlineReclaimableTitle')"
                    />
                  </dt>
                  <dd class="font-mono text-sm font-semibold tabular-nums text-primary" data-testid="clawback-online-reclaimable-val">
                    {{ formatSubsiteUsd(effectiveOnlineReclaimable, 4) }}
                  </dd>
                </div>
              </div>
              <div class="col-span-2 flex items-center justify-between gap-2 border-t border-default pt-2.5">
                <dt class="font-medium text-default">{{ t('subsiteAdmin.users.clawbackMaxBalance') }}</dt>
                <dd class="text-sm font-bold tabular-nums text-primary" data-testid="clawback-max-balance-val">
                  {{ formatSubsiteUsd(effectiveMaxBalanceClawback, 4) }}
                </dd>
              </div>
              <div v-if="preview.owner_debt_balance > 0" class="col-span-2 flex items-center justify-between gap-2 text-xs">
                <dt class="text-muted">{{ t('subsiteAdmin.users.clawbackOwnerDebtBalance') }}</dt>
                <dd class="font-semibold tabular-nums text-error">
                  {{ formatSubsiteUsd(preview.owner_debt_balance, 4) }}
                </dd>
              </div>
            </dl>

            <UAlert
              v-if="effectiveMaxBalanceClawback <= 0"
              color="warning"
              variant="subtle"
              icon="i-kubai-info"
              :description="t('subsiteAdmin.users.clawbackEmptyBalanceNoFunds')"
              data-testid="clawback-empty-balance"
            />

            <UFormField :label="t('subsiteAdmin.users.clawbackAmountLabel')" required>
              <div class="space-y-2">
                <UInput
                  v-model.number="balanceAmount"
                  type="number"
                  inputmode="decimal"
                  min="0.0001"
                  :max="effectiveMaxBalanceClawback"
                  step="any"
                  :disabled="effectiveMaxBalanceClawback <= 0 || readOnly"
                  class="w-full"
                  data-testid="clawback-balance-amount-input"
                  @update:model-value="handleBalanceAmountInput"
                >
                  <template #leading><span class="text-muted">$</span></template>
                </UInput>
                <div class="flex flex-wrap items-center gap-2">
                  <UButton
                    v-if="effectiveMaxRefundable > 0 && effectiveForfeitable > 0"
                    type="button"
                    color="primary"
                    variant="soft"
                    size="sm"
                    class="min-h-9"
                    :disabled="readOnly"
                    :label="t('subsiteAdmin.users.clawbackFillRefundable')"
                    data-testid="clawback-fill-refundable-btn"
                    @click="applyMaxRefundable"
                  />
                  <UButton
                    type="button"
                    color="warning"
                    variant="soft"
                    size="sm"
                    class="min-h-9"
                    :disabled="effectiveMaxBalanceClawback <= 0 || readOnly"
                    :label="t('subsiteAdmin.users.clawbackFillMax')"
                    data-testid="clawback-max-balance-btn"
                    @click="applyMaxBalance"
                  />
                </div>
              </div>
              <p v-if="balanceZeroOut" class="mt-1.5 text-xs font-medium text-warning" data-testid="clawback-balance-zero-out-active">
                {{ t('subsiteAdmin.users.clawbackZeroOutActive') }}
              </p>
            </UFormField>

            <UAlert
              v-if="effectiveBalanceTargetAmount > 0"
              :color="projectedForfeited > 0 ? 'warning' : 'info'"
              variant="subtle"
              icon="i-kubai-calculator"
              :title="t('subsiteAdmin.users.clawbackDebtPreviewTitle')"
              :description="projectedBalanceSettlementText"
              data-testid="clawback-debt-preview"
            />
          </template>

          <UFormField :label="t('subsiteAdmin.users.clawbackReasonLabel')" required>
            <UTextarea
              v-model="reason"
              :rows="2"
              maxlength="500"
              required
              :disabled="readOnly"
              class="w-full"
              :placeholder="t('subsiteAdmin.users.clawbackReasonPlaceholder')"
              data-testid="clawback-reason-input"
            />
          </UFormField>
        </UForm>
      </template>
    </div>

    <template #footer>
      <div class="grid w-full grid-cols-2 gap-2 sm:flex sm:w-auto sm:justify-end">
        <UButton
          color="neutral"
          variant="subtle"
          class="min-h-10 justify-center"
          :disabled="submitting"
          :label="t('common.cancel')"
          @click="handleClose"
        />
        <UButton
          type="submit"
          form="subsite-clawback-form"
          color="error"
          class="min-h-10 justify-center"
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
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import Select from '@/components/common/Select.vue'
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
    defaultChannel: undefined,
  },
)

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'completed', payload: SubsiteClawbackCompletedEvent): void
}>()

const { t, te } = useI18n()
const appStore = useAppStore()

const clawbackDialogHelp = computed(() => {
  if (channel.value === 'bonus') {
    return t('subsiteAdmin.users.clawbackChannelBonusDesc')
  }
  return showOnlineReclaimableSection.value
    ? t('subsiteAdmin.users.clawbackMaxCapNoteWithOnline')
    : t('subsiteAdmin.users.clawbackMaxCapNote')
})

const selectedUserId = ref<number | null>(null)
const userList = ref<SubsiteDownstreamUser[]>([])
const usersLoading = ref(false)

const preview = ref<SubsiteUserClawbackPreview | null>(null)
const previewLoading = ref(false)
const previewError = ref('')
let previewSeq = 0

const channel = ref<'bonus' | 'balance'>(props.defaultChannel ?? 'balance')
const bonusAmount = ref<number>(0)
const zeroOut = ref(false)
const balanceAmount = ref<number>(0)
const balanceZeroOut = ref(false)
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

const effectiveMaxBalanceClawback = computed(() => {
  if (!preview.value) return 0
  return Math.max(0, Number(preview.value.max_balance_clawback ?? preview.value.available_balance ?? 0))
})

const effectiveMaxRefundable = computed(() => {
  if (!preview.value) return 0
  if (typeof preview.value.max_refundable_clawback === 'number') {
    return Math.max(0, preview.value.max_refundable_clawback)
  }
  return Math.max(0, Math.min(effectiveMaxBalanceClawback.value, Number(preview.value.owner_net_funded ?? 0)))
})

const effectiveOnlineReclaimable = computed(() => {
  if (!preview.value?.allow_online_balance_clawback) return 0
  return Math.max(0, Number(preview.value.online_reclaimable_balance ?? 0))
})

const showOnlineReclaimableSection = computed(
  () => Boolean(preview.value?.allow_online_balance_clawback) && effectiveOnlineReclaimable.value > 0,
)

const effectiveTier1aRefundable = computed(() =>
  Math.max(0, Number((effectiveMaxRefundable.value - effectiveOnlineReclaimable.value).toFixed(8))),
)

const effectiveForfeitable = computed(() => {
  if (!preview.value) return 0
  if (typeof preview.value.forfeitable_balance === 'number') {
    return Math.max(0, preview.value.forfeitable_balance)
  }
  return Math.max(0, Number((effectiveMaxBalanceClawback.value - effectiveMaxRefundable.value).toFixed(8)))
})

const validBalanceAmount = computed(() => {
  if (!preview.value || channel.value !== 'balance') return 0
  const amt = Number(balanceAmount.value)
  if (!Number.isFinite(amt) || amt <= 0) return 0
  if (amt > effectiveMaxBalanceClawback.value + 1e-8) return 0
  return amt
})

const effectiveBalanceTargetAmount = computed(() => {
  if (channel.value !== 'balance' || !preview.value) return 0
  if (balanceZeroOut.value) return effectiveMaxBalanceClawback.value
  return validBalanceAmount.value
})

const projectedRefundable = computed(() =>
  Math.min(effectiveBalanceTargetAmount.value, effectiveMaxRefundable.value),
)

const projectedOnlineReclaimed = computed(() => {
  if (!showOnlineReclaimableSection.value || projectedRefundable.value <= effectiveTier1aRefundable.value) return 0
  return Math.min(
    effectiveOnlineReclaimable.value,
    Math.max(0, Number((projectedRefundable.value - effectiveTier1aRefundable.value).toFixed(8))),
  )
})

const projectedForfeited = computed(() =>
  Math.max(0, Number((effectiveBalanceTargetAmount.value - projectedRefundable.value).toFixed(8))),
)

const projectedDebtOffset = computed(() => {
  if (!preview.value || projectedRefundable.value <= 0) return 0
  return Math.min(projectedRefundable.value, Math.max(0, preview.value.owner_debt_balance))
})

const projectedOwnerRefund = computed(() => {
  if (projectedRefundable.value <= 0) return 0
  return Math.max(0, Number((projectedRefundable.value - projectedDebtOffset.value).toFixed(8)))
})

const projectedBalanceSettlementText = computed(() => {
  if (!preview.value || effectiveBalanceTargetAmount.value <= 0) return ''
  let base = ''
  if (projectedForfeited.value > 0 && projectedRefundable.value <= 0) {
    base = t('subsiteAdmin.users.clawbackDebtPreviewForfeitOnly', {
      forfeited: formatSubsiteUsd(projectedForfeited.value, 2),
    })
  } else if (projectedForfeited.value > 0) {
    base = t('subsiteAdmin.users.clawbackDebtPreviewSplit', {
      debtOffset: formatSubsiteUsd(projectedDebtOffset.value, 2),
      ownerRefunded: formatSubsiteUsd(projectedOwnerRefund.value, 2),
      forfeited: formatSubsiteUsd(projectedForfeited.value, 2),
    })
  } else if (preview.value.owner_debt_balance > 0) {
    base = t('subsiteAdmin.users.clawbackDebtPreviewWithOffset', {
      debtOffset: formatSubsiteUsd(projectedDebtOffset.value, 2),
      ownerRefunded: formatSubsiteUsd(projectedOwnerRefund.value, 2),
    })
  } else {
    base = t('subsiteAdmin.users.clawbackDebtPreviewFullReturn', {
      ownerRefunded: formatSubsiteUsd(projectedOwnerRefund.value, 2),
    })
  }
  if (projectedOnlineReclaimed.value > 0) {
    return `${base} ${t('subsiteAdmin.users.clawbackOnlineReclaimProjectedHint', {
      online: formatSubsiteUsd(projectedOnlineReclaimed.value, 2),
    })}`
  }
  return base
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
  if (effectiveMaxBalanceClawback.value <= 0) return true
  if (balanceZeroOut.value) return false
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
    zero_out: Boolean(balanceZeroOut.value),
    amount: balanceZeroOut.value ? null : Number(balanceAmount.value),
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

function pickInitialChannel(data: SubsiteUserClawbackPreview): 'bonus' | 'balance' {
  if (props.defaultChannel) return props.defaultChannel
  const maxBal = Math.max(0, Number(data.max_balance_clawback ?? data.available_balance ?? 0))
  const bonus = Math.max(0, Number(data.bonus_balance ?? 0))
  if (maxBal > 0) return 'balance'
  if (bonus > 0) return 'bonus'
  return 'balance'
}

async function loadPreview(userId: number) {
  const seq = ++previewSeq
  previewLoading.value = true
  previewError.value = ''
  try {
    const data = await subsiteAdminAPI.getUserClawbackPreview(userId)
    if (seq !== previewSeq) return
    preview.value = data
    channel.value = pickInitialChannel(data)
    zeroOut.value = false
    balanceZeroOut.value = false
    bonusAmount.value = data.bonus_balance > 0 ? data.bonus_balance : 0
    const maxRefund =
      typeof data.max_refundable_clawback === 'number'
        ? data.max_refundable_clawback
        : Math.min(data.max_balance_clawback, data.owner_net_funded)
    const maxBal = Math.max(0, Number(data.max_balance_clawback ?? data.available_balance ?? 0))
    // Default amount to refundable owner-funded share if positive (safe default), else full available balance.
    balanceAmount.value = maxRefund > 0 ? maxRefund : maxBal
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

function applyMaxRefundable() {
  if (effectiveMaxRefundable.value <= 0) return
  balanceAmount.value = effectiveMaxRefundable.value
  balanceZeroOut.value = false
}

function applyMaxBalance() {
  if (effectiveMaxBalanceClawback.value <= 0) return
  balanceAmount.value = effectiveMaxBalanceClawback.value
  balanceZeroOut.value = true
}

function handleBalanceAmountInput(val: string | number) {
  if (!preview.value) {
    balanceZeroOut.value = false
    return
  }
  const num = Number(val)
  if (balanceZeroOut.value && (!Number.isFinite(num) || Math.abs(num - effectiveMaxBalanceClawback.value) > 1e-8)) {
    balanceZeroOut.value = false
  }
}

function resetState() {
  preview.value = null
  previewError.value = ''
  previewLoading.value = false
  channel.value = props.defaultChannel ?? 'balance'
  bonusAmount.value = 0
  zeroOut.value = false
  balanceAmount.value = 0
  balanceZeroOut.value = false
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
    if (submitting.value) {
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
  { immediate: true },
)

watch(selectedUserId, (uid) => {
  if (!props.show || props.user || !uid) return
  void loadPreview(uid)
})

function handleClose() {
  if (submitting.value) return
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
      ...(balanceZeroOut.value
        ? { zero_out: true }
        : { amount: Number(balanceAmount.value), zero_out: false }),
      reason: trimmedReason,
      idempotency_key: requestIdempotencyKey,
    })
    draftIdempotencyKeys.clear()
    const forfeited = Number(res.forfeited_amount ?? 0)
    appStore.showSuccess(
      forfeited > 0
        ? t('subsiteAdmin.users.clawbackSuccessBalanceWithForfeit', {
            amount: formatSubsiteUsd(res.deducted_amount, 2),
            debtOffset: formatSubsiteUsd(res.debt_offset, 2),
            ownerRefunded: formatSubsiteUsd(res.owner_refunded, 2),
            forfeited: formatSubsiteUsd(forfeited, 2),
          })
        : t('subsiteAdmin.users.clawbackSuccessBalance', {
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
