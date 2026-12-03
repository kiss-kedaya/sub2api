<template>
  <div class="space-y-5" data-testid="subsite-panel-affiliate">
    <!-- Top Section: Unified Invite Rebate Config + Owner Liquidity -->
    <div class="grid grid-cols-1 gap-4 sm:gap-5 lg:grid-cols-5">
      <form
        class="surface-card space-y-4 p-4 sm:p-5 lg:col-span-3"
        data-testid="affiliate-config-form"
        @submit.prevent="handleSaveConfig"
      >
        <div class="space-y-1">
          <h2 class="text-base font-semibold text-highlighted">{{ t('subsiteAdmin.affiliate.title') }}</h2>
          <p class="text-xs leading-5 text-muted">{{ t('subsiteAdmin.affiliate.description') }}</p>
        </div>

        <UFormField
          :label="t('subsiteAdmin.affiliate.enabledLabel')"
          :description="t('subsiteAdmin.affiliate.enabledHint')"
          class="flex items-center justify-between gap-3 rounded-xl border border-default bg-muted/30 px-4 py-3"
        >
          <USwitch
            v-model="configForm.enabled"
            :disabled="readOnly || configLoading"
            data-testid="affiliate-enabled-switch"
          />
        </UFormField>

        <UAlert
          v-if="config?.platform_affiliate_enabled === false"
          color="error"
          variant="subtle"
          icon="i-lucide-shield-off"
          :description="t('subsiteAdmin.affiliate.platformDisabledNotice')"
          data-testid="affiliate-platform-disabled-notice"
        />

        <UAlert
          v-if="config && !config.enabled"
          color="warning"
          variant="subtle"
          icon="i-lucide-pause-circle"
          :description="t('subsiteAdmin.affiliate.disabledNotice')"
          data-testid="affiliate-disabled-notice"
        />

        <UFormField :label="t('subsiteAdmin.affiliate.rateLabel')">
          <div class="flex flex-wrap items-center gap-2">
            <UInput
              v-model="configForm.rateInput"
              type="number"
              min="0"
              max="100"
              step="0.01"
              class="min-w-0 flex-1"
              :disabled="readOnly || configLoading"
              :placeholder="t('subsiteAdmin.affiliate.ratePlaceholder', { baseline: baselinePercent })"
              data-testid="affiliate-rate-input"
            />
            <UButton
              v-if="configForm.rateInput !== ''"
              type="button"
              color="neutral"
              variant="subtle"
              :disabled="readOnly || savingConfig"
              :label="t('subsiteAdmin.affiliate.resetToDefault')"
              data-testid="affiliate-reset-default-btn"
              @click="handleResetToDefault"
            />
          </div>
          <div class="mt-2 flex flex-wrap items-center gap-2">
            <UBadge color="neutral" variant="subtle" size="xs" class="tabular-nums">
              {{ t('subsiteAdmin.affiliate.baselineLabel', { baseline: baselinePercent }) }}
            </UBadge>
            <UBadge
              :color="excessPercent > 0 ? 'warning' : 'success'"
              variant="subtle"
              size="xs"
              class="tabular-nums"
              data-testid="affiliate-excess-badge"
            >
              {{ t('subsiteAdmin.affiliate.ownerCutLabel', { excess: excessPercent }) }}
            </UBadge>
          </div>
        </UFormField>

        <div class="flex justify-end pt-1">
          <UButton
            type="submit"
            color="primary"
            class="w-full justify-center sm:w-auto"
            :loading="savingConfig"
            :disabled="readOnly || configLoading"
            :label="t('subsiteAdmin.affiliate.saveButton')"
            data-testid="affiliate-config-save-btn"
          />
        </div>
      </form>

      <div class="surface-card flex flex-col justify-between space-y-4 p-4 sm:p-5 lg:col-span-2">
        <div class="space-y-3">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <h3 class="text-sm font-semibold text-highlighted">{{ t('subsiteAdmin.affiliate.walletSummaryTitle') }}</h3>
            <UBadge
              v-if="rebateFreezeHours > 0"
              color="neutral"
              variant="subtle"
              size="xs"
              class="tabular-nums"
              data-testid="affiliate-freeze-hours-badge"
            >
              {{ t('subsiteAdmin.affiliate.freezeHoursBadge', { hours: rebateFreezeHours }) }}
            </UBadge>
          </div>
          <div class="grid grid-cols-2 gap-2.5 sm:gap-3">
            <div class="min-w-0 rounded-xl border border-default bg-muted/20 p-3">
              <p class="truncate text-xs text-muted">{{ t('subsiteAdmin.affiliate.availableCommissionLabel') }}</p>
              <p class="mt-1 truncate text-base font-semibold tabular-nums text-highlighted sm:text-lg">
                {{ formatSubsiteUsd(config?.available_commission ?? 0) }}
              </p>
            </div>
            <div class="min-w-0 rounded-xl border border-default bg-muted/20 p-3">
              <p class="truncate text-xs text-muted">{{ t('subsiteAdmin.affiliate.ownerSpendableBalanceLabel') }}</p>
              <p class="mt-1 truncate text-base font-semibold tabular-nums text-highlighted sm:text-lg" data-testid="affiliate-owner-spendable-balance">
                {{ formatSubsiteUsd(ownerSpendableBalance) }}
              </p>
              <p v-if="ownerFrozenBalance > 0" class="mt-0.5 text-[11px] tabular-nums text-muted" data-testid="affiliate-owner-frozen-hint">
                {{ t('subsiteAdmin.affiliate.ownerFrozenHint', { frozen: formatSubsiteUsd(ownerFrozenBalance) }) }}
              </p>
            </div>
          </div>

          <UAlert
            v-if="debtBalance > 0"
            color="error"
            variant="subtle"
            icon="i-lucide-alert-octagon"
            :description="t('subsiteAdmin.affiliate.debtDowngradeAlert', { debt: formatSubsiteUsd(debtBalance), baseline: baselinePercent })"
            data-testid="affiliate-debt-block-alert"
          />

          <UAlert
            v-else-if="showExcessLiquidityWarning"
            color="warning"
            variant="subtle"
            icon="i-lucide-triangle-alert"
            :description="t('subsiteAdmin.affiliate.insufficientLiquidityWarning', { baseline: baselinePercent })"
            data-testid="affiliate-liquidity-warning"
          />
        </div>

        <UAlert
          color="info"
          variant="subtle"
          icon="i-lucide-info"
          :title="t('subsiteAdmin.affiliate.fundingRulesTitle')"
          data-testid="affiliate-funding-rules"
        >
          <template #description>
            <ul class="mt-1.5 space-y-1 text-xs leading-relaxed">
              <li>{{ t('subsiteAdmin.affiliate.fundingRule1', { baseline: baselinePercent }) }}</li>
              <li>{{ t('subsiteAdmin.affiliate.fundingRule2', { baseline: baselinePercent }) }}</li>
              <li>{{ t('subsiteAdmin.affiliate.fundingRule3', { baseline: baselinePercent }) }}</li>
              <li>{{ t('subsiteAdmin.affiliate.fundingRule4') }}</li>
            </ul>
          </template>
        </UAlert>
      </div>
    </div>

    <!-- Bottom Section: Per-User Invite Rebate Overrides -->
    <div class="surface-card overflow-hidden">
      <div class="flex flex-col gap-3 border-b border-default p-4 sm:flex-row sm:items-center sm:justify-between">
        <div>
          <h3 class="text-base font-semibold text-highlighted">{{ t('subsiteAdmin.affiliate.userOverridesTitle') }}</h3>
          <p class="mt-0.5 text-xs text-muted">{{ t('subsiteAdmin.affiliate.userOverridesDescription') }}</p>
        </div>
        <div class="flex flex-wrap items-center gap-3">
          <label class="inline-flex cursor-pointer items-center gap-2 text-xs text-default">
            <USwitch
              v-model="query.configured_only"
              size="sm"
              data-testid="affiliate-configured-only-switch"
              @update:model-value="handleFilterChange"
            />
            <span>{{ t('subsiteAdmin.affiliate.configuredOnlyLabel') }}</span>
          </label>
          <SearchInput
            v-model="query.search"
            class="w-full sm:w-64"
            :placeholder="t('subsiteAdmin.affiliate.searchPlaceholder')"
            data-testid="affiliate-user-search"
            @update:model-value="handleSearchInput"
          />
        </div>
      </div>

      <div class="px-4 pt-3 sm:px-5">
        <SubsiteBatchBar
          v-if="!readOnly"
          :count="userSelection.selectedCount.value"
          @clear="userSelection.clear"
        >
          <UButton
            size="xs"
            color="primary"
            variant="subtle"
            icon="i-lucide-percent"
            :loading="batchRunning"
            :label="t('subsiteAdmin.batch.setRate')"
            data-testid="affiliate-batch-set-rate-btn"
            @click="openBatchRateDialog"
          />
          <UButton
            size="xs"
            color="error"
            variant="subtle"
            icon="i-lucide-eraser"
            :loading="batchRunning"
            :label="t('subsiteAdmin.batch.clearRate')"
            data-testid="affiliate-batch-clear-rate-btn"
            @click="batchClearConfirmOpen = true"
          />
        </SubsiteBatchBar>
      </div>

      <div class="max-md:bg-elevated/35 max-md:p-3">
        <DataTable
          :columns="columns"
          :data="userRates"
          :loading="usersLoading"
          :selectable="!readOnly"
          :selected-keys="userSelection.selectedIds.value"
          row-key="user_id"
          @update:selected-keys="(keys) => userSelection.setSelectedIds(keys.map(Number))"
        >
          <template #cell-user="{ row }">
            <div class="min-w-0 whitespace-normal break-words">
              <div class="flex flex-wrap items-center gap-1.5 font-medium text-highlighted wrap-anywhere">
                <span>{{ row.email }}</span>
                <button
                  type="button"
                  class="inline-flex items-center rounded p-0.5 text-muted hover:text-primary"
                  :title="t('subsiteAdmin.copy.email')"
                  :data-testid="`copy-affiliate-user-email-${row.user_id}`"
                  @click.stop="copyValue(row.email)"
                >
                  <Icon name="copy" size="xs" />
                </button>
              </div>
              <div class="mt-0.5 flex flex-wrap items-center gap-1.5 text-xs text-muted wrap-anywhere">
                <span>{{ row.username || '—' }}</span>
                <button
                  type="button"
                  class="rounded bg-elevated px-1.5 py-0.5 text-[11px] tabular-nums text-muted hover:text-primary"
                  :title="t('subsiteAdmin.copy.id')"
                  :data-testid="`copy-affiliate-user-id-${row.user_id}`"
                  @click.stop="copyValue(String(row.user_id))"
                >
                  #{{ row.user_id }}
                </button>
              </div>
            </div>
          </template>

          <template #cell-status="{ row }">
            <UBadge :color="row.status === 'active' ? 'success' : 'neutral'" variant="subtle" size="sm">
              {{ row.status === 'active' ? t('subsiteAdmin.users.statusActive') : (row.status || '—') }}
            </UBadge>
          </template>

          <template #cell-effectiveRate="{ row }">
            <UBadge
              v-if="config && !config.enabled"
              color="neutral"
              variant="subtle"
              size="sm"
              class="tabular-nums"
              :data-testid="`affiliate-user-effective-rate-${row.user_id}`"
            >
              {{ t('subsiteAdmin.affiliate.pausedRateBadge') }}
            </UBadge>
            <UBadge
              v-else
              :color="row.rate_percent !== null && row.rate_percent !== undefined ? 'primary' : 'neutral'"
              variant="subtle"
              size="sm"
              class="tabular-nums"
              :data-testid="`affiliate-user-effective-rate-${row.user_id}`"
            >
              {{ effectiveUserRate(row) }}%
            </UBadge>
          </template>

          <template #cell-customRate="{ row }">
            <span
              v-if="row.rate_percent !== null && row.rate_percent !== undefined"
              class="font-medium tabular-nums text-primary"
              :data-testid="`affiliate-user-custom-rate-${row.user_id}`"
            >
              {{ Number(row.rate_percent) }}%
            </span>
            <span v-else class="text-xs text-muted">
              {{ t('subsiteAdmin.affiliate.inheritedBadge', { rate: effectiveDefaultPercent }) }}
            </span>
          </template>

          <template #cell-updated_at="{ row }">
            <span class="text-xs tabular-nums text-muted">
              {{ row.updated_at ? formatSubsiteDateTime(row.updated_at) : '—' }}
            </span>
          </template>

          <template #cell-actions="{ row }">
            <div class="flex items-center justify-end gap-1.5">
              <UButton
                size="xs"
                color="primary"
                variant="subtle"
                :disabled="readOnly"
                :label="row.rate_percent !== null && row.rate_percent !== undefined
                  ? t('subsiteAdmin.affiliate.editRateButton')
                  : t('subsiteAdmin.affiliate.setRateButton')"
                :data-testid="`affiliate-set-user-rate-${row.user_id}`"
                @click="openUserRateDialog(row)"
              />
              <UButton
                v-if="row.rate_percent !== null && row.rate_percent !== undefined"
                size="xs"
                color="error"
                variant="ghost"
                :disabled="readOnly"
                :label="t('subsiteAdmin.affiliate.clearRateButton')"
                :data-testid="`affiliate-clear-user-rate-${row.user_id}`"
                @click="pendingClearRow = row"
              />
            </div>
          </template>

          <template #empty>
            <EmptyState icon="i-lucide-users" :title="t('subsiteAdmin.affiliate.empty')" />
          </template>
        </DataTable>
      </div>

      <Pagination
        v-if="usersTotal > 0"
        :page="query.page"
        :total="usersTotal"
        :page-size="query.page_size"
        @update:page="handlePageChange"
        @update:pageSize="handlePageSizeChange"
      />
    </div>

    <!-- Set/Edit User Override Dialog -->
    <BaseDialog
      :show="Boolean(editingUser)"
      width="normal"
      :title="editingUser ? t('subsiteAdmin.affiliate.dialogTitle', { email: editingUser.email }) : ''"
      @close="editingUser = null"
    >
      <form v-if="editingUser" id="subsite-affiliate-user-form" class="space-y-4" @submit.prevent="handleSaveUserRate">
        <UFormField
          :label="t('subsiteAdmin.affiliate.dialogRateLabel')"
          :description="t('subsiteAdmin.affiliate.dialogRateHint')"
        >
          <UInput
            v-model="editingRateInput"
            type="number"
            min="0"
            max="100"
            step="0.01"
            class="w-full"
            placeholder="0 - 100"
            data-testid="affiliate-user-rate-dialog-input"
          />
          <div v-if="editingRatePreview !== null" class="mt-2 flex flex-wrap items-center gap-2">
            <UBadge color="neutral" variant="subtle" size="xs" class="tabular-nums">
              {{ t('subsiteAdmin.affiliate.baselineLabel', { baseline: Math.min(editingRatePreview, baselinePercent) }) }}
            </UBadge>
            <UBadge
              :color="editingRateExcess > 0 ? 'warning' : 'success'"
              variant="subtle"
              size="xs"
              class="tabular-nums"
              data-testid="affiliate-dialog-excess-badge"
            >
              {{ t('subsiteAdmin.affiliate.ownerCutLabel', { excess: editingRateExcess }) }}
            </UBadge>
            <span v-if="editingRatePreview === 0" class="text-xs text-muted">
              {{ t('subsiteAdmin.affiliate.zeroRatePauseNote') }}
            </span>
          </div>
        </UFormField>
        <UAlert
          v-if="editingRateExcess > 0 && (debtBalance > 0 || totalOwnerLiquidity <= 0)"
          color="warning"
          variant="subtle"
          icon="i-lucide-triangle-alert"
          :description="t('subsiteAdmin.affiliate.insufficientLiquidityWarning', { baseline: baselinePercent })"
        />
      </form>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="editingUser = null" />
          <UButton
            type="submit"
            form="subsite-affiliate-user-form"
            color="primary"
            :loading="savingUserRate"
            :label="t('subsiteAdmin.affiliate.dialogSave')"
            data-testid="affiliate-user-rate-dialog-submit"
          />
        </div>
      </template>
    </BaseDialog>

    <!-- Clear Confirmation -->
    <ConfirmDialog
      :show="Boolean(pendingClearRow)"
      :title="t('subsiteAdmin.affiliate.clearRateButton')"
      :message="pendingClearRow ? t('subsiteAdmin.affiliate.clearConfirm', { email: pendingClearRow.email }) : ''"
      :confirm-text="t('subsiteAdmin.affiliate.clearRateButton')"
      :cancel-text="t('common.cancel')"
      danger
      @cancel="pendingClearRow = null"
      @confirm="confirmClearUserRate"
    />

    <BaseDialog
      :show="batchRateDialogOpen"
      width="normal"
      :title="t('subsiteAdmin.batch.setRateTitle')"
      @close="batchRateDialogOpen = false"
    >
      <form id="subsite-affiliate-batch-rate-form" class="space-y-4" @submit.prevent="handleBatchSetRate">
        <UFormField :label="t('subsiteAdmin.batch.setRatePercentLabel')">
          <div class="flex items-center gap-2">
            <UInput
              v-model.trim="batchRateInput"
              type="number"
              min="0"
              max="100"
              step="0.01"
              class="w-40"
              data-testid="affiliate-batch-rate-input"
            />
            <span class="text-xs text-muted">%</span>
          </div>
        </UFormField>
      </form>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="batchRateDialogOpen = false" />
          <UButton
            type="submit"
            form="subsite-affiliate-batch-rate-form"
            color="primary"
            :loading="batchRunning"
            :label="t('common.confirm')"
            data-testid="affiliate-batch-rate-submit"
          />
        </div>
      </template>
    </BaseDialog>

    <ConfirmDialog
      :show="batchClearConfirmOpen"
      :title="t('subsiteAdmin.batch.confirmClearRateTitle')"
      :message="t('subsiteAdmin.batch.confirmClearRateMessage', { count: userSelection.selectedCount.value })"
      :confirm-text="t('subsiteAdmin.batch.clearRate')"
      :cancel-text="t('common.cancel')"
      danger
      @cancel="batchClearConfirmOpen = false"
      @confirm="confirmBatchClearRates"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, onUnmounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import DataTable from '@/components/common/DataTable.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import Pagination from '@/components/common/Pagination.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import Icon from '@/components/icons/Icon.vue'
import SubsiteBatchBar from './SubsiteBatchBar.vue'
import type { Column } from '@/components/common/types'
import { useClipboard } from '@/composables/useClipboard'
import { useTableSelection } from '@/composables/useTableSelection'
import { useAppStore } from '@/stores'
import { isStepUpCancelled } from '@/utils/stepUpErrors'
import { notifySubsiteBatchResult } from '@/utils/subsiteBatchFeedback'
import { extractSubsiteErrorMessage, formatSubsiteDateTime, formatSubsiteUsd } from '@/utils/subsiteFormat'
import {
  subsiteAdminAPI,
  type SubsiteAffiliateConfig,
  type SubsiteAffiliateUserRate,
} from '@/api/subsiteAdmin'

const props = withDefaults(defineProps<{ readOnly?: boolean }>(), {
  readOnly: false,
})
const emit = defineEmits<{ updated: [] }>()

const { t } = useI18n()
const appStore = useAppStore()
const { copyToClipboard } = useClipboard()

const loaded = ref(false)
const configLoading = ref(false)
const savingConfig = ref(false)
const usersLoading = ref(false)
const savingUserRate = ref(false)

const config = ref<SubsiteAffiliateConfig | null>(null)
const configForm = reactive({
  enabled: true,
  rateInput: '',
})

const query = reactive({
  page: 1,
  page_size: 20,
  search: '',
  configured_only: false,
})
const userRates = ref<SubsiteAffiliateUserRate[]>([])
const usersTotal = ref(0)
let searchTimer: ReturnType<typeof setTimeout> | null = null

const editingUser = ref<SubsiteAffiliateUserRate | null>(null)
const editingRateInput = ref('')
const pendingClearRow = ref<SubsiteAffiliateUserRate | null>(null)

const userSelection = useTableSelection({
  rows: userRates,
  getId: (row) => row.user_id,
})
const batchRunning = ref(false)
const batchRateDialogOpen = ref(false)
const batchRateInput = ref('')
const batchClearConfirmOpen = ref(false)

const baselinePercent = computed(() => Number(config.value?.platform_baseline_percent ?? 3))
const rebateFreezeHours = computed(() => Math.max(0, Number(config.value?.rebate_freeze_hours ?? 0)))
const debtBalance = computed(() => Math.max(0, Number(config.value?.debt_balance ?? 0)))
const ownerFrozenBalance = computed(() => Math.max(0, Number(config.value?.owner_frozen_balance ?? 0)))
const ownerSpendableBalance = computed(() => {
  if (typeof config.value?.owner_spendable_balance === 'number' && Number.isFinite(config.value.owner_spendable_balance)) {
    return Math.max(0, config.value.owner_spendable_balance)
  }
  return Math.max(0, Number(config.value?.owner_balance ?? 0) - ownerFrozenBalance.value)
})
const totalOwnerLiquidity = computed(
  () => Math.max(0, Number(config.value?.available_commission ?? 0)) + ownerSpendableBalance.value,
)
const effectiveDefaultPercent = computed(() => {
  if (config.value?.rate_percent !== null && config.value?.rate_percent !== undefined) {
    return Number(config.value.rate_percent)
  }
  return baselinePercent.value
})
const excessPercent = computed(() => {
  const raw = String(configForm.rateInput ?? '').trim()
  const target = raw === '' ? effectiveDefaultPercent.value : Number(raw)
  if (!Number.isFinite(target) || target <= baselinePercent.value) return 0
  return Number((target - baselinePercent.value).toFixed(2))
})
const hasUserOverrideAboveBaseline = computed(() =>
  userRates.value.some(
    (row) => row.rate_percent !== null && row.rate_percent !== undefined && Number(row.rate_percent) > baselinePercent.value,
  ),
)
const showExcessLiquidityWarning = computed(
  () =>
    Boolean(config.value?.enabled) &&
    (excessPercent.value > 0 || hasUserOverrideAboveBaseline.value) &&
    totalOwnerLiquidity.value <= 0,
)
const editingRatePreview = computed<number | null>(() => {
  const raw = String(editingRateInput.value ?? '').trim()
  if (raw === '') return null
  const num = Number(raw)
  if (!Number.isFinite(num) || num < 0 || num > 100) return null
  return Number(num.toFixed(2))
})
const editingRateExcess = computed(() => {
  if (editingRatePreview.value === null || editingRatePreview.value <= baselinePercent.value) return 0
  return Number((editingRatePreview.value - baselinePercent.value).toFixed(2))
})

const columns = computed<Column[]>(() => [
  { key: 'user', label: t('subsiteAdmin.affiliate.columns.user') },
  { key: 'status', label: t('subsiteAdmin.affiliate.columns.status') },
  { key: 'effectiveRate', label: t('subsiteAdmin.affiliate.columns.effectiveRate') },
  { key: 'customRate', label: t('subsiteAdmin.affiliate.columns.customRate') },
  { key: 'updated_at', label: t('subsiteAdmin.affiliate.columns.updatedAt') },
  { key: 'actions', label: t('subsiteAdmin.affiliate.columns.actions'), class: 'text-right' },
])

function effectiveUserRate(row: SubsiteAffiliateUserRate): number {
  if (row.rate_percent !== null && row.rate_percent !== undefined) {
    return Number(row.rate_percent)
  }
  return effectiveDefaultPercent.value
}

async function loadConfig() {
  configLoading.value = true
  try {
    const res = await subsiteAdminAPI.getAffiliateConfig()
    config.value = res
    configForm.enabled = Boolean(res.enabled)
    configForm.rateInput = res.rate_percent === null || res.rate_percent === undefined ? '' : String(res.rate_percent)
  } catch (error) {
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    configLoading.value = false
  }
}

async function loadUserRates() {
  usersLoading.value = true
  try {
    const res = await subsiteAdminAPI.listAffiliateUserRates({
      page: query.page,
      page_size: query.page_size,
      search: query.search.trim() || undefined,
      configured_only: query.configured_only || undefined,
    })
    userRates.value = res.items ?? []
    usersTotal.value = res.total ?? 0
  } catch (error) {
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    usersLoading.value = false
  }
}

async function refresh() {
  await Promise.all([loadConfig(), loadUserRates()])
  loaded.value = true
}

async function ensureLoaded() {
  if (!loaded.value) {
    await refresh()
  }
}

async function handleSaveConfig() {
  if (props.readOnly) return
  const trimmed = String(configForm.rateInput ?? '').trim()
  let parsedRate: number | null = null
  let clearRatePercent = false

  if (trimmed === '') {
    clearRatePercent = true
  } else {
    const num = Number(trimmed)
    if (!Number.isFinite(num) || num < 0 || num > 100) {
      appStore.showError(t('subsiteAdmin.affiliate.invalidRate'))
      return
    }
    parsedRate = num
  }

  savingConfig.value = true
  try {
    const updated = await subsiteAdminAPI.updateAffiliateConfig({
      enabled: configForm.enabled,
      ...(clearRatePercent ? { clear_rate_percent: true } : { rate_percent: parsedRate }),
    })
    config.value = updated
    configForm.enabled = Boolean(updated.enabled)
    configForm.rateInput = updated.rate_percent === null || updated.rate_percent === undefined ? '' : String(updated.rate_percent)
    appStore.showSuccess(t('subsiteAdmin.affiliate.saveSuccess'))
    void appStore.fetchPublicSettings?.(true)
    emit('updated')
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    savingConfig.value = false
  }
}

async function handleResetToDefault() {
  configForm.rateInput = ''
  await handleSaveConfig()
}

function handleFilterChange() {
  query.page = 1
  void loadUserRates()
}

function handleSearchInput() {
  if (searchTimer) clearTimeout(searchTimer)
  searchTimer = setTimeout(() => {
    query.page = 1
    void loadUserRates()
  }, 250)
}

function handlePageChange(page: number) {
  query.page = page
  void loadUserRates()
}

function handlePageSizeChange(pageSize: number) {
  query.page_size = pageSize
  query.page = 1
  void loadUserRates()
}

function openUserRateDialog(row: SubsiteAffiliateUserRate) {
  editingUser.value = row
  editingRateInput.value = row.rate_percent === null || row.rate_percent === undefined ? '' : String(row.rate_percent)
}

async function handleSaveUserRate() {
  if (!editingUser.value || props.readOnly) return
  const targetUser = editingUser.value
  const trimmed = String(editingRateInput.value ?? '').trim()
  if (trimmed === '') {
    savingUserRate.value = true
    try {
      await subsiteAdminAPI.deleteUserAffiliateRate(targetUser.user_id)
      editingUser.value = null
      appStore.showSuccess(t('subsiteAdmin.affiliate.clearedSuccess'))
      await loadUserRates()
    } catch (error) {
      if (isStepUpCancelled(error)) return
      appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
    } finally {
      savingUserRate.value = false
    }
    return
  }

  const rateNum = Number(trimmed)
  if (!Number.isFinite(rateNum) || rateNum < 0 || rateNum > 100) {
    appStore.showError(t('subsiteAdmin.affiliate.invalidRate'))
    return
  }

  savingUserRate.value = true
  try {
    await subsiteAdminAPI.setUserAffiliateRate(targetUser.user_id, rateNum)
    editingUser.value = null
    appStore.showSuccess(t('subsiteAdmin.affiliate.savedSuccess'))
    await loadUserRates()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    savingUserRate.value = false
  }
}

async function confirmClearUserRate() {
  if (!pendingClearRow.value || props.readOnly) return
  const target = pendingClearRow.value
  pendingClearRow.value = null
  try {
    await subsiteAdminAPI.deleteUserAffiliateRate(target.user_id)
    appStore.showSuccess(t('subsiteAdmin.affiliate.clearedSuccess'))
    await loadUserRates()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  }
}

function copyValue(value: string) {
  if (!value) return
  void copyToClipboard(value, t('subsiteAdmin.copy.copied'))
}

function openBatchRateDialog() {
  if (userSelection.selectedCount.value === 0 || props.readOnly) return
  batchRateInput.value = ''
  batchRateDialogOpen.value = true
}

async function handleBatchSetRate() {
  if (props.readOnly || userSelection.selectedCount.value === 0) return
  const raw = String(batchRateInput.value ?? '').trim()
  if (raw === '') {
    appStore.showError(t('subsiteAdmin.affiliate.invalidRate'))
    return
  }
  const rateNum = Number(raw)
  if (!Number.isFinite(rateNum) || rateNum < 0 || rateNum > 100) {
    appStore.showError(t('subsiteAdmin.affiliate.invalidRate'))
    return
  }
  batchRunning.value = true
  try {
    const res = await subsiteAdminAPI.batchUpdateAffiliateUserRates({
      user_ids: userSelection.selectedIds.value,
      action: 'set',
      rate_percent: rateNum,
    })
    batchRateDialogOpen.value = false
    notifySubsiteBatchResult(res, appStore, t)
    if (res.success_ids.length > 0) {
      userSelection.removeMany(res.success_ids)
    }
    await loadUserRates()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    batchRunning.value = false
  }
}

async function confirmBatchClearRates() {
  batchClearConfirmOpen.value = false
  if (props.readOnly || userSelection.selectedCount.value === 0) return
  batchRunning.value = true
  try {
    const res = await subsiteAdminAPI.batchUpdateAffiliateUserRates({
      user_ids: userSelection.selectedIds.value,
      action: 'clear',
    })
    notifySubsiteBatchResult(res, appStore, t)
    if (res.success_ids.length > 0) {
      userSelection.removeMany(res.success_ids)
    }
    await loadUserRates()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    batchRunning.value = false
  }
}

onUnmounted(() => {
  if (searchTimer) {
    clearTimeout(searchTimer)
    searchTimer = null
  }
})

defineExpose({
  ensureLoaded,
  refresh,
})
</script>
