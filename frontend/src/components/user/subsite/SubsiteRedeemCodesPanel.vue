<template>
  <div class="space-y-4 sm:space-y-5">
    <SubsiteRedeemCodeLookupCard />

    <div class="grid grid-cols-1 gap-4 sm:gap-5 lg:grid-cols-5">
      <!-- Balance Transfer -->
      <div class="surface-card space-y-4 p-4 sm:p-5 lg:col-span-2">
        <div class="flex items-center justify-between gap-2">
          <h3 class="text-base font-semibold text-highlighted">{{ t('subsiteAdmin.finance.transferTitle') }}</h3>
          <UButton
            size="xs"
            color="neutral"
            variant="outline"
            icon="i-kubai-rotate-ccw"
            class="shrink-0"
            :disabled="readOnly"
            :label="t('subsiteAdmin.users.clawbackButton')"
            data-testid="finance-open-clawback-btn"
            @click="emit('open-clawback')"
          />
        </div>
        <form class="space-y-3" @submit.prevent="handleBalanceTransfer">
          <UFormField :label="t('subsiteAdmin.finance.transferTargetUserLabel')" required>
            <UInput
              v-model.trim="balanceTransferForm.target"
              type="text"
              autocomplete="off"
              class="w-full"
              :placeholder="t('subsiteAdmin.finance.transferTargetUserPlaceholder')"
              data-testid="balance-transfer-user-id"
            />
          </UFormField>
          <UFormField :label="t('subsiteAdmin.finance.transferAmountLabel')" required>
            <UInput
              v-model.number="balanceTransferForm.amount"
              type="number"
              inputmode="decimal"
              min="0.01"
              step="any"
              class="w-full"
              data-testid="balance-transfer-amount"
            />
          </UFormField>
          <UFormField :label="t('subsiteAdmin.finance.fundingSourceLabel')">
            <Select
              v-model="balanceTransferForm.funding_source"
              :options="fundingSourceOptions"
              :searchable="false"
            />
          </UFormField>
          <UFormField :label="t('subsiteAdmin.finance.transferNotesLabel')">
            <UInput v-model.trim="balanceTransferForm.notes" class="w-full" maxlength="200" />
          </UFormField>
          <UButton
            type="submit"
            color="primary"
            block
            class="min-h-10"
            :loading="transferringBalance"
            :label="t('subsiteAdmin.finance.transferSubmit')"
            data-testid="balance-transfer-submit"
          />
        </form>
      </div>

      <!-- Subsite Redeem Codes -->
      <div class="surface-card overflow-hidden lg:col-span-3">
        <div class="space-y-4 border-b border-default p-4 sm:p-5">
          <div class="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
            <div class="flex items-center gap-1.5">
              <h3 class="text-base font-semibold text-highlighted">{{ t('subsiteAdmin.finance.redeemTitle') }}</h3>
              <HelpTooltip
                trigger="auto"
                side="bottom"
                :content="t('subsiteAdmin.finance.redeemDescription')"
                width-class="w-72"
              />
            </div>
            <UButton
              color="primary"
              icon="i-kubai-ticket"
              class="w-full shrink-0 justify-center sm:w-auto"
              :label="t('subsiteAdmin.finance.createRedeemButton')"
              data-testid="open-create-redeem-btn"
              @click="createRedeemOpen = true"
            />
          </div>

          <div v-if="lastGeneratedCodes.length > 0" class="space-y-2 rounded-lg border border-primary/30 bg-primary/5 p-3.5">
            <div class="flex items-center justify-between gap-2">
              <span class="text-xs font-semibold text-primary">{{ t('subsiteAdmin.finance.generatedCodesReceipt') }}</span>
              <UButton
                size="xs"
                color="primary"
                variant="soft"
                icon="i-kubai-copy"
                :label="t('common.copy')"
                @click="copyValue(lastGeneratedCodes.map((c) => c.code).join('\n'))"
              />
            </div>
            <div class="flex flex-wrap gap-1.5">
              <code
                v-for="c in lastGeneratedCodes"
                :key="c.code"
                class="rounded-md border border-default bg-default px-2 py-1 font-mono text-xs text-highlighted"
              >
                {{ c.code }}
              </code>
            </div>
          </div>
        </div>

        <div v-if="!readOnly && redeemCodeSelection.selectedCount.value > 0" class="px-4 pt-3 sm:px-5">
          <SubsiteBatchBar
            :count="redeemCodeSelection.selectedCount.value"
            @clear="redeemCodeSelection.clear"
          >
            <UButton
              size="xs"
              color="error"
              variant="subtle"
              icon="i-kubai-ban"
              :loading="batchRunningRedeemCodes"
              :label="t('subsiteAdmin.batch.revoke')"
              data-testid="redeem-codes-batch-revoke"
              @click="batchRevokeRedeemConfirmOpen = true"
            />
          </SubsiteBatchBar>
        </div>

        <div class="max-md:bg-elevated/35 max-md:p-3">
          <DataTable
            :columns="redeemColumns"
            :data="redeemCodes"
            :loading="redeemLoading"
            :selectable="!readOnly"
            :selected-keys="redeemCodeSelection.selectedIds.value"
            row-key="id"
            @update:selected-keys="(keys) => redeemCodeSelection.setSelectedIds(keys.map(Number))"
          >
            <template #cell-code="{ row }">
              <div class="flex items-center gap-1.5">
                <code class="font-mono text-xs text-highlighted">{{ row.code }}</code>
                <button
                  type="button"
                  class="inline-flex shrink-0 items-center rounded p-0.5 text-muted hover:text-primary"
                  :title="t('subsiteAdmin.copy.code')"
                  :data-testid="`copy-redeem-code-${row.id}`"
                  @click.stop="copyValue(row.code)"
                >
                  <Icon name="copy" size="xs" />
                </button>
              </div>
            </template>

            <template #cell-value="{ row }">
              <span class="amount amount-positive text-xs">{{ formatSubsiteUsd(row.value) }}</span>
            </template>

            <template #cell-status="{ row }">
              <UBadge
                :color="row.status === 'unused' ? 'primary' : row.status === 'used' ? 'success' : 'neutral'"
                variant="subtle"
                size="xs"
              >
                {{ t(`subsiteAdmin.finance.redeemStatus.${row.status}`) }}
              </UBadge>
            </template>

            <template #cell-user="{ row }">
              <span class="block whitespace-normal break-words text-xs text-muted wrap-anywhere">{{ row.used_by_email || '—' }}</span>
            </template>

            <template #cell-actions="{ row }">
              <div class="flex items-center justify-end gap-0.5">
                <AdminRowAction
                  v-if="row.status === 'unused' || row.status === 'expired'"
                  :label="t('subsiteAdmin.finance.revokeCode')"
                  icon="ban"
                  tone="danger"
                  :data-testid="`revoke-redeem-${row.id}`"
                  @click="pendingRevokeRedeem = row"
                />
              </div>
            </template>

            <template #empty>
              <EmptyState
                icon="i-kubai-ticket"
                :title="t('subsiteAdmin.finance.redeemEmpty')"
                :action-text="t('subsiteAdmin.finance.createRedeemButton')"
                @action="createRedeemOpen = true"
              />
            </template>
          </DataTable>
        </div>

        <Pagination
          v-if="redeemTotal > 0"
          :page="redeemQuery.page"
          :total="redeemTotal"
          :page-size="redeemQuery.page_size"
          @update:page="handleRedeemPageChange"
          @update:pageSize="handleRedeemPageSizeChange"
        />
      </div>
    </div>

    <!-- Create Subsite Redeem Codes Dialog -->
    <BaseDialog
      :show="createRedeemOpen"
      width="normal"
      :title="t('subsiteAdmin.finance.createRedeemTitle')"
      @close="createRedeemOpen = false"
    >
      <form id="create-redeem-form" class="space-y-3" @submit.prevent="handleCreateRedeemCodes">
        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <UFormField :label="t('subsiteAdmin.finance.redeemValueLabel')" required>
            <UInput v-model.number="redeemForm.value" type="number" inputmode="decimal" min="0.01" step="any" class="w-full" data-testid="redeem-value-input" />
          </UFormField>
          <UFormField :label="t('subsiteAdmin.finance.redeemCountLabel')" required>
            <UInput v-model.number="redeemForm.count" type="number" inputmode="numeric" min="1" max="100" step="1" class="w-full" data-testid="redeem-count-input" />
          </UFormField>
        </div>
        <UFormField :label="t('subsiteAdmin.finance.fundingSourceLabel')">
          <Select v-model="redeemForm.funding_source" :options="fundingSourceOptions" :searchable="false" />
        </UFormField>
        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <UFormField :label="t('subsiteAdmin.finance.redeemExpiresLabel')">
            <UInput v-model.number="redeemForm.expires_in_days" type="number" inputmode="numeric" min="1" max="365" class="w-full" />
          </UFormField>
          <UFormField :label="t('subsiteAdmin.finance.redeemNotesLabel')">
            <UInput v-model.trim="redeemForm.notes" class="w-full" maxlength="160" />
          </UFormField>
        </div>
        <div
          class="flex items-center gap-1.5 rounded-lg border border-primary/25 bg-primary/5 px-3 py-2 text-xs font-medium text-primary"
          data-testid="redeem-total-deduction-preview"
        >
          <UIcon name="i-kubai-calculator" class="h-3.5 w-3.5 shrink-0" />
          <span>
            {{ t('subsiteAdmin.finance.totalDeductionPreview', {
              total: formatSubsiteUsd((redeemForm.value || 0) * (redeemForm.count || 0)),
              value: formatSubsiteUsd(redeemForm.value || 0),
              count: redeemForm.count || 0
            }) }}
          </span>
        </div>
      </form>
      <template #footer>
        <div class="grid w-full grid-cols-2 gap-2 sm:flex sm:w-auto sm:justify-end">
          <UButton color="neutral" variant="subtle" class="min-h-10 justify-center" :label="t('common.cancel')" @click="createRedeemOpen = false" />
          <UButton
            type="submit"
            form="create-redeem-form"
            color="primary"
            class="min-h-10 justify-center"
            :loading="creatingRedeem"
            :disabled="!(redeemForm.value > 0 && redeemForm.count >= 1)"
            :label="t('common.confirm')"
            data-testid="create-redeem-submit"
          />
        </div>
      </template>
    </BaseDialog>

    <ConfirmDialog
      :show="Boolean(pendingRevokeRedeem)"
      :title="t('subsiteAdmin.finance.revokeCode')"
      :message="pendingRevokeRedeem ? t('subsiteAdmin.finance.revokeCodeConfirm', { code: pendingRevokeRedeem.code, value: formatSubsiteUsd(pendingRevokeRedeem.value) }) : ''"
      :danger="true"
      @confirm="confirmRevokeRedeemCode"
      @cancel="pendingRevokeRedeem = null"
    />

    <ConfirmDialog
      :show="Boolean(pendingBalanceTransfer)"
      :title="t('subsiteAdmin.finance.transferConfirmTitle')"
      :message="pendingBalanceTransferMessage"
      @confirm="confirmBalanceTransfer"
      @cancel="pendingBalanceTransfer = null"
    />

    <ConfirmDialog
      :show="batchRevokeRedeemConfirmOpen"
      :title="t('subsiteAdmin.batch.confirmRevokeTitle')"
      :message="t('subsiteAdmin.batch.confirmRevokeMessage', { count: redeemCodeSelection.selectedCount.value })"
      :danger="true"
      @confirm="confirmBatchRevokeRedeemCodes"
      @cancel="batchRevokeRedeemConfirmOpen = false"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import AdminRowAction from '@/components/admin/page/AdminRowAction.vue'
import SubsiteBatchBar from '@/components/user/subsite/SubsiteBatchBar.vue'
import SubsiteRedeemCodeLookupCard from '@/components/user/subsite/SubsiteRedeemCodeLookupCard.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import DataTable from '@/components/common/DataTable.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import Pagination from '@/components/common/Pagination.vue'
import Select from '@/components/common/Select.vue'
import Icon from '@/components/icons/Icon.vue'
import type { Column } from '@/components/common/types'
import { useClipboard } from '@/composables/useClipboard'
import { useTableSelection } from '@/composables/useTableSelection'
import { useAppStore, useAuthStore } from '@/stores'
import { isStepUpCancelled } from '@/utils/stepUpErrors'
import { isRegistrationEmailFormatValid } from '@/utils/registrationEmailPolicy'
import { notifySubsiteBatchResult } from '@/utils/subsiteBatchFeedback'
import { extractSubsiteErrorMessage, formatSubsiteUsd } from '@/utils/subsiteFormat'
import {
  subsiteAdminAPI,
  type CreateSubsiteBalanceTransferRequest,
  type SubsiteRedeemCode,
  type SubsiteWallet,
} from '@/api/subsiteAdmin'

const props = withDefaults(
  defineProps<{
    readOnly?: boolean
    wallet?: SubsiteWallet | null
    lastGeneratedCodes?: SubsiteRedeemCode[]
  }>(),
  {
    readOnly: false,
    wallet: null,
    lastGeneratedCodes: undefined,
  },
)

const emit = defineEmits<{
  (e: 'open-clawback'): void
  (e: 'overview-changed'): void
  (e: 'users-invalidated'): void
  (e: 'update:lastGeneratedCodes', codes: SubsiteRedeemCode[]): void
}>()

const { t } = useI18n()
const appStore = useAppStore()
const authStore = useAuthStore()
const { copyToClipboard } = useClipboard()

function copyValue(value: string) {
  if (!value) return
  void copyToClipboard(value)
}

const fundingSourceOptions = computed(() => [
  { value: 'balance', label: t('subsiteAdmin.finance.fundingSources.balance') },
  { value: 'commission', label: t('subsiteAdmin.finance.fundingSources.commission') },
])

const redeemColumns = computed<Column[]>(() => [
  { key: 'code', label: t('subsiteAdmin.finance.redeemCodeColumn') },
  { key: 'value', label: t('subsiteAdmin.finance.redeemValueLabel'), class: 'text-right' },
  { key: 'status', label: t('common.status') },
  { key: 'user', label: t('subsiteAdmin.users.columns.user') },
  { key: 'actions', label: t('common.actions'), class: 'text-right' },
])

const redeemCodes = ref<SubsiteRedeemCode[]>([])
const redeemTotal = ref(0)
const redeemLoading = ref(false)
const redeemQuery = reactive({ page: 1, page_size: 20 })
const createRedeemOpen = ref(false)
const creatingRedeem = ref(false)
const localLastGeneratedCodes = ref<SubsiteRedeemCode[]>([])
const lastGeneratedCodes = computed<SubsiteRedeemCode[]>({
  get: () => props.lastGeneratedCodes ?? localLastGeneratedCodes.value,
  set: (codes) => {
    localLastGeneratedCodes.value = codes
    emit('update:lastGeneratedCodes', codes)
  },
})
const pendingRevokeRedeem = ref<SubsiteRedeemCode | null>(null)
const redeemForm = reactive({
  value: 10,
  count: 5,
  funding_source: 'balance' as 'balance' | 'commission',
  expires_in_days: 30 as number | undefined,
  notes: '',
})

const transferringBalance = ref(false)
const pendingBalanceTransfer = ref<CreateSubsiteBalanceTransferRequest | null>(null)
const pendingBalanceTransferMessage = ref('')
const balanceTransferForm = reactive({
  target: '',
  amount: 10,
  funding_source: 'balance' as 'balance' | 'commission',
  notes: '',
})

async function loadRedeemCodes() {
  redeemLoading.value = true
  try {
    const res = await subsiteAdminAPI.listRedeemCodes({
      page: redeemQuery.page,
      page_size: redeemQuery.page_size,
    })
    redeemCodes.value = res.items || []
    redeemTotal.value = res.total ?? redeemCodes.value.length
  } catch (error) {
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    redeemLoading.value = false
  }
}

function handleRedeemPageChange(page: number) {
  redeemQuery.page = page
  void loadRedeemCodes()
}

function handleRedeemPageSizeChange(pageSize: number) {
  redeemQuery.page_size = pageSize
  redeemQuery.page = 1
  void loadRedeemCodes()
}

async function handleCreateRedeemCodes() {
  const value = Number(redeemForm.value)
  const count = Number(redeemForm.count)
  const rawExpires = redeemForm.expires_in_days
  const hasExpires = rawExpires !== undefined && rawExpires !== null && String(rawExpires).trim() !== ''
  const expiresDays = hasExpires ? Number(rawExpires) : undefined
  if (
    !Number.isFinite(value) ||
    value <= 0 ||
    !Number.isInteger(count) ||
    count < 1 ||
    count > 100 ||
    (expiresDays !== undefined && (!Number.isInteger(expiresDays) || expiresDays < 1 || expiresDays > 365))
  ) {
    appStore.showError(t('subsiteAdmin.finance.invalidRedeemInput'))
    return
  }
  const requiredTotal = Number((value * count).toFixed(6))
  if (props.wallet) {
    const available =
      redeemForm.funding_source === 'commission'
        ? props.wallet.available_commission
        : props.wallet.owner_balance
    if (requiredTotal > available + 1e-6) {
      appStore.showError(
        t('subsiteAdmin.finance.insufficientFunds', {
          required: formatSubsiteUsd(requiredTotal),
          available: formatSubsiteUsd(available),
        }),
      )
      return
    }
  }
  creatingRedeem.value = true
  try {
    const res = await subsiteAdminAPI.createRedeemCodes({
      value,
      count,
      funding_source: redeemForm.funding_source,
      ...(expiresDays !== undefined ? { expires_in_days: expiresDays } : {}),
      ...(redeemForm.notes.trim() ? { notes: redeemForm.notes.trim() } : {}),
    })
    lastGeneratedCodes.value = res.codes || []
    createRedeemOpen.value = false
    appStore.showSuccess(
      t('subsiteAdmin.finance.createRedeemSuccess', {
        count: res.codes?.length ?? count,
        total: formatSubsiteUsd(res.total_deducted),
      }),
    )
    redeemQuery.page = 1
    emit('overview-changed')
    void authStore.refreshUser?.({ force: true })
    await loadRedeemCodes()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    creatingRedeem.value = false
  }
}

async function confirmRevokeRedeemCode() {
  const target = pendingRevokeRedeem.value
  pendingRevokeRedeem.value = null
  if (!target) return
  try {
    await subsiteAdminAPI.revokeRedeemCode(target.id)
    appStore.showSuccess(t('subsiteAdmin.finance.revokeCodeSuccess'))
    emit('overview-changed')
    void authStore.refreshUser?.({ force: true })
    await loadRedeemCodes()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  }
}

const TRANSFER_USER_ID_RE = /^[1-9]\d*$/

function handleBalanceTransfer() {
  const rawTarget = String(balanceTransferForm.target ?? '').trim()
  const amount = Number(balanceTransferForm.amount)
  let userId: number | undefined
  let email: string | undefined
  let targetDisplay = ''
  if (TRANSFER_USER_ID_RE.test(rawTarget)) {
    const parsedId = Number(rawTarget)
    if (Number.isSafeInteger(parsedId) && parsedId > 0) {
      userId = parsedId
      targetDisplay = `#${parsedId}`
    }
  } else if (isRegistrationEmailFormatValid(rawTarget)) {
    email = rawTarget.toLowerCase()
    targetDisplay = email
  }
  if ((!userId && !email) || !Number.isFinite(amount) || amount <= 0) {
    appStore.showError(t('subsiteAdmin.finance.invalidTransferInput'))
    return
  }
  if (props.wallet) {
    const available =
      balanceTransferForm.funding_source === 'commission'
        ? props.wallet.available_commission
        : props.wallet.owner_balance
    if (amount > available + 1e-6) {
      appStore.showError(
        t('subsiteAdmin.finance.insufficientFunds', {
          required: formatSubsiteUsd(amount),
          available: formatSubsiteUsd(available),
        }),
      )
      return
    }
  }
  const sourceLabel = t(`subsiteAdmin.finance.fundingSources.${balanceTransferForm.funding_source}`)
  pendingBalanceTransferMessage.value = t('subsiteAdmin.finance.transferConfirmMessage', {
    source: sourceLabel,
    target: targetDisplay,
    amount: formatSubsiteUsd(amount),
  })
  pendingBalanceTransfer.value = {
    ...(userId ? { user_id: userId } : { email }),
    amount,
    funding_source: balanceTransferForm.funding_source,
    ...(balanceTransferForm.notes.trim() ? { notes: balanceTransferForm.notes.trim() } : {}),
  }
}

async function confirmBalanceTransfer() {
  const payload = pendingBalanceTransfer.value
  pendingBalanceTransfer.value = null
  if (!payload) return

  transferringBalance.value = true
  try {
    const res = await subsiteAdminAPI.createBalanceTransfer(payload)
    const resolvedId = res?.user_id ?? payload.user_id
    const resolvedEmail = res?.user_email?.trim() || payload.email
    const targetDisplay = resolvedEmail
      ? resolvedId
        ? `${resolvedEmail} (#${resolvedId})`
        : resolvedEmail
      : `#${resolvedId ?? ''}`
    appStore.showSuccess(
      t('subsiteAdmin.finance.transferSuccess', {
        target: targetDisplay,
        amount: formatSubsiteUsd(payload.amount),
      }),
    )
    balanceTransferForm.target = ''
    balanceTransferForm.amount = 10
    balanceTransferForm.notes = ''
    emit('users-invalidated')
    emit('overview-changed')
    void authStore.refreshUser?.({ force: true })
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    transferringBalance.value = false
  }
}

const redeemCodeSelection = useTableSelection({
  rows: redeemCodes,
  getId: (row) => row.id,
})
const batchRunningRedeemCodes = ref(false)
const batchRevokeRedeemConfirmOpen = ref(false)

async function confirmBatchRevokeRedeemCodes() {
  batchRevokeRedeemConfirmOpen.value = false
  if (props.readOnly || redeemCodeSelection.selectedCount.value === 0) return
  batchRunningRedeemCodes.value = true
  try {
    const res = await subsiteAdminAPI.batchRevokeRedeemCodes(redeemCodeSelection.selectedIds.value)
    notifySubsiteBatchResult(res, appStore, t)
    if (res.success_ids.length > 0) redeemCodeSelection.removeMany(res.success_ids)
    emit('overview-changed')
    void authStore.refreshUser?.({ force: true })
    await loadRedeemCodes()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    batchRunningRedeemCodes.value = false
  }
}

defineExpose({
  reload: loadRedeemCodes,
})
</script>
