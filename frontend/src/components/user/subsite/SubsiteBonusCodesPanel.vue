<template>
  <div class="space-y-5" data-testid="subsite-panel-bonus-codes">
    <div class="surface-card overflow-hidden">
      <div class="space-y-3.5 border-b border-default p-4 sm:space-y-4 sm:p-5">
        <div class="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
          <div class="flex flex-wrap items-center gap-2">
            <h3 class="text-base font-semibold text-highlighted">
              {{ t('subsiteAdmin.finance.bonusCodes.title') }}
            </h3>
            <UBadge color="success" variant="subtle" size="xs">
              {{ t('subsiteAdmin.finance.bonusCodes.zeroCostBadge') }}
            </UBadge>
            <HelpTooltip
              trigger="auto"
              side="bottom"
              :content="t('subsiteAdmin.finance.bonusCodes.isolationNote')"
              width-class="w-72"
            />
          </div>
          <UButton
            color="primary"
            icon="i-kubai-gift"
            class="w-full shrink-0 justify-center sm:w-auto"
            :disabled="readOnly"
            :label="t('subsiteAdmin.finance.bonusCodes.createButton')"
            data-testid="open-create-bonus-redeem-btn"
            @click="createOpen = true"
          />
        </div>

        <div
          v-if="lastIssuedCodes.length > 0"
          class="space-y-2.5 rounded-xl border border-emerald-500/30 bg-emerald-500/5 p-3.5"
          data-testid="bonus-codes-receipt"
        >
          <div class="flex flex-wrap items-center justify-between gap-2">
            <span class="text-xs font-semibold text-emerald-700 dark:text-emerald-300">
              {{ t('subsiteAdmin.finance.bonusCodes.receiptTitle') }}
            </span>
            <UButton
              size="xs"
              color="success"
              variant="soft"
              icon="i-kubai-copy"
              :label="t('subsiteAdmin.finance.bonusCodes.copyAll')"
              data-testid="copy-all-bonus-codes-btn"
              @click="copyAllIssuedCodes"
            />
          </div>
          <div class="flex flex-wrap gap-2">
            <code
              v-for="code in lastIssuedCodes"
              :key="code"
              class="cursor-pointer rounded-lg border border-default bg-default px-2.5 py-1 font-mono text-xs text-highlighted transition hover:border-primary"
              :title="t('subsiteAdmin.finance.bonusCodes.copyCode')"
              @click="copySingleCode(code)"
            >
              {{ code }}
            </code>
          </div>
        </div>

        <div class="flex flex-col gap-3 sm:flex-row sm:items-center">
          <SearchInput
            v-model="query.search"
            class="min-w-0 flex-1"
            :placeholder="t('subsiteAdmin.finance.bonusCodes.codeColumn')"
            data-testid="bonus-codes-search"
            @update:model-value="handleSearchInput"
          />
          <div class="w-full sm:w-44">
            <Select
              v-model="query.status"
              :options="statusOptions"
              :searchable="false"
              data-testid="bonus-codes-status-filter"
              @update:model-value="handleFilterChange"
            />
          </div>
        </div>
      </div>

      <div class="px-4 pt-3 sm:px-5">
        <SubsiteBatchBar
          v-if="!readOnly"
          :count="codeSelection.selectedCount.value"
          @clear="codeSelection.clear"
        >
          <UButton
            size="xs"
            color="error"
            variant="subtle"
            icon="i-kubai-ban"
            :loading="batchRunning"
            :label="t('subsiteAdmin.batch.revoke')"
            data-testid="bonus-codes-batch-revoke-btn"
            @click="batchRevokeConfirmOpen = true"
          />
        </SubsiteBatchBar>
      </div>

      <div class="max-md:bg-elevated/35 max-md:p-3">
        <DataTable
          :columns="columns"
          :data="codes"
          :loading="loading"
          :selectable="!readOnly"
          :selected-keys="codeSelection.selectedIds.value"
          row-key="id"
          @update:selected-keys="(keys) => codeSelection.setSelectedIds(keys.map(Number))"
        >
          <template #cell-code="{ row }">
            <div class="flex items-center gap-2">
              <code class="font-mono text-xs font-medium text-highlighted">
                {{ row.code || `${row.code_prefix}...` }}
              </code>
              <UButton
                v-if="row.code"
                size="xs"
                color="neutral"
                variant="ghost"
                icon="i-kubai-copy"
                square
                :aria-label="t('subsiteAdmin.finance.bonusCodes.copyCode')"
                @click="copySingleCode(row.code)"
              />
            </div>
            <p v-if="row.notes" class="mt-0.5 text-xs text-muted">{{ row.notes }}</p>
          </template>

          <template #cell-value="{ row }">
            <span class="font-semibold tabular-nums text-emerald-600 dark:text-emerald-400">
              {{ formatSubsiteUsd(row.value) }}
            </span>
          </template>

          <template #cell-status="{ row }">
            <UBadge :color="statusColor(row.status)" variant="subtle" size="sm">
              {{ statusLabel(row.status) }}
            </UBadge>
          </template>

          <template #cell-used_by="{ row }">
            <div v-if="row.used_by_email || row.used_by" class="text-xs">
              <div class="flex items-center gap-1 text-highlighted">
                <span>{{ row.used_by_email || `#${row.used_by}` }}</span>
                <button
                  v-if="row.used_by_email"
                  type="button"
                  class="inline-flex items-center rounded p-0.5 text-muted hover:text-primary"
                  :title="t('subsiteAdmin.copy.email')"
                  :data-testid="`copy-bonus-code-used-by-${row.id}`"
                  @click.stop="copyValue(row.used_by_email)"
                >
                  <Icon name="copy" size="xs" />
                </button>
              </div>
              <div v-if="row.used_at" class="text-muted tabular-nums">{{ formatSubsiteDateTime(row.used_at) }}</div>
            </div>
            <span v-else class="text-xs text-muted">—</span>
          </template>

          <template #cell-created_at="{ row }">
            <div class="text-xs tabular-nums text-muted">
              <div>{{ formatSubsiteDateTime(row.created_at) }}</div>
              <div v-if="row.expires_at" class="text-[11px]">→ {{ formatSubsiteDateTime(row.expires_at) }}</div>
            </div>
          </template>

          <template #cell-actions="{ row }">
            <div class="flex items-center justify-end gap-1">
              <UButton
                v-if="row.status === 'unused'"
                size="xs"
                color="error"
                variant="ghost"
                :disabled="readOnly"
                :label="t('subsiteAdmin.finance.bonusCodes.revokeButton')"
                :data-testid="`revoke-bonus-code-${row.id}`"
                @click="pendingRevoke = row"
              />
            </div>
          </template>

          <template #empty>
            <EmptyState icon="i-kubai-gift" :title="t('subsiteAdmin.finance.bonusCodes.empty')" />
          </template>
        </DataTable>
      </div>

      <Pagination
        v-if="total > 0"
        :page="query.page"
        :total="total"
        :page-size="query.page_size"
        @update:page="handlePageChange"
        @update:pageSize="handlePageSizeChange"
      />
    </div>

    <!-- Issue Zero-Cost Bonus Codes Dialog -->
    <BaseDialog
      :show="createOpen"
      width="normal"
      :title="t('subsiteAdmin.finance.bonusCodes.createTitle')"
      @close="createOpen = false"
    >
      <form id="subsite-bonus-codes-form" class="space-y-3" @submit.prevent="handleCreate">
        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <UFormField :label="t('subsiteAdmin.finance.bonusCodes.valueLabel')" required>
            <UInput
              v-model.number="form.value"
              type="number"
              min="0.01"
              step="any"
              class="w-full"
              data-testid="bonus-code-value-input"
            />
          </UFormField>
          <UFormField :label="t('subsiteAdmin.finance.bonusCodes.countLabel')" required>
            <UInput
              v-model.number="form.count"
              type="number"
              min="1"
              max="100"
              step="1"
              class="w-full"
              data-testid="bonus-code-count-input"
            />
          </UFormField>
        </div>
        <UFormField :label="t('subsiteAdmin.finance.bonusCodes.expiresLabel')">
          <UInput
            v-model.number="form.expiresInDays"
            type="number"
            min="1"
            max="3650"
            step="1"
            class="w-full"
            placeholder="30"
          />
        </UFormField>
        <UFormField :label="t('subsiteAdmin.finance.bonusCodes.notesLabel')">
          <UInput
            v-model.trim="form.notes"
            class="w-full"
            maxlength="200"
            :placeholder="t('subsiteAdmin.finance.bonusCodes.notesPlaceholder')"
          />
        </UFormField>
        <div
          class="flex items-center gap-1.5 rounded-lg border border-emerald-500/25 bg-emerald-500/5 px-3 py-2 text-xs text-emerald-700 dark:text-emerald-300"
          data-testid="bonus-code-cost-preview"
        >
          <UIcon name="i-kubai-sparkles" class="h-3.5 w-3.5 shrink-0" />
          <span>
            {{ t('subsiteAdmin.finance.bonusCodes.ownerCostPreview', {
              count: form.count || 0,
              value: formatSubsiteUsd(form.value || 0),
            }) }}
          </span>
        </div>
      </form>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="createOpen = false" />
          <UButton
            type="submit"
            form="subsite-bonus-codes-form"
            color="primary"
            :loading="creating"
            :label="t('subsiteAdmin.finance.bonusCodes.createButton')"
            data-testid="create-bonus-codes-submit"
          />
        </div>
      </template>
    </BaseDialog>

    <!-- Revoke Confirmation -->
    <ConfirmDialog
      :show="Boolean(pendingRevoke)"
      :title="t('subsiteAdmin.finance.bonusCodes.revokeButton')"
      :message="pendingRevoke ? t('subsiteAdmin.finance.bonusCodes.revokeConfirm', { code: pendingRevoke.code || pendingRevoke.code_prefix }) : ''"
      :confirm-text="t('subsiteAdmin.finance.bonusCodes.revokeButton')"
      :cancel-text="t('common.cancel')"
      danger
      @cancel="pendingRevoke = null"
      @confirm="confirmRevoke"
    />

    <ConfirmDialog
      :show="batchRevokeConfirmOpen"
      :title="t('subsiteAdmin.batch.confirmRevokeTitle')"
      :message="t('subsiteAdmin.batch.confirmRevokeMessage', { count: codeSelection.selectedCount.value })"
      :confirm-text="t('subsiteAdmin.batch.revoke')"
      :cancel-text="t('common.cancel')"
      danger
      @cancel="batchRevokeConfirmOpen = false"
      @confirm="confirmBatchRevoke"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import DataTable from '@/components/common/DataTable.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import Pagination from '@/components/common/Pagination.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import Select from '@/components/common/Select.vue'
import Icon from '@/components/icons/Icon.vue'
import SubsiteBatchBar from './SubsiteBatchBar.vue'
import type { Column } from '@/components/common/types'
import { useClipboard } from '@/composables/useClipboard'
import { useTableSelection } from '@/composables/useTableSelection'
import { useAppStore } from '@/stores'
import { isStepUpCancelled } from '@/utils/stepUpErrors'
import { notifySubsiteBatchResult } from '@/utils/subsiteBatchFeedback'
import { extractSubsiteErrorMessage, formatSubsiteDateTime, formatSubsiteUsd, type UiBadgeColor } from '@/utils/subsiteFormat'
import { subsiteAdminAPI, type SubsiteBonusRedeemCode } from '@/api/subsiteAdmin'

const props = withDefaults(defineProps<{ readOnly?: boolean }>(), {
  readOnly: false,
})

const { t } = useI18n()
const appStore = useAppStore()
const { copyToClipboard } = useClipboard()

const loaded = ref(false)
const loading = ref(false)
const creating = ref(false)
const createOpen = ref(false)

const codes = ref<SubsiteBonusRedeemCode[]>([])
const total = ref(0)
const lastIssuedCodes = ref<string[]>([])
const pendingRevoke = ref<SubsiteBonusRedeemCode | null>(null)
const batchRevokeConfirmOpen = ref(false)
const batchRunning = ref(false)
const codeSelection = useTableSelection({
  rows: codes,
  getId: (row) => row.id,
})
let searchTimer: ReturnType<typeof setTimeout> | null = null

const query = reactive({
  page: 1,
  page_size: 20,
  status: '',
  search: '',
})

const form = reactive({
  value: 10,
  count: 5,
  expiresInDays: 30 as number | undefined,
  notes: '',
})

const statusOptions = computed(() => [
  { value: '', label: t('subsiteAdmin.finance.bonusCodes.statusLabel') },
  { value: 'unused', label: t('subsiteAdmin.finance.redeemStatus.unused') },
  { value: 'used', label: t('subsiteAdmin.finance.redeemStatus.used') },
  { value: 'revoked', label: t('subsiteAdmin.finance.redeemStatus.revoked') },
  { value: 'expired', label: t('subsiteAdmin.finance.redeemStatus.expired') },
])

const columns = computed<Column[]>(() => [
  { key: 'code', label: t('subsiteAdmin.finance.bonusCodes.codeColumn') },
  { key: 'value', label: t('subsiteAdmin.finance.bonusCodes.valueLabel') },
  { key: 'status', label: t('common.status') },
  { key: 'used_by', label: t('subsiteAdmin.finance.bonusCodes.usedByColumn') },
  { key: 'created_at', label: t('subsiteAdmin.finance.bonusCodes.createdColumn') },
  { key: 'actions', label: t('common.actions'), class: 'text-right' },
])

function statusLabel(status: string): string {
  const key = `subsiteAdmin.finance.redeemStatus.${status}`
  const translated = t(key)
  return translated === key ? status : translated
}

function statusColor(status: string): UiBadgeColor {
  switch (status) {
    case 'unused':
      return 'success'
    case 'used':
      return 'primary'
    case 'revoked':
      return 'error'
    default:
      return 'neutral'
  }
}

async function loadCodes() {
  loading.value = true
  try {
    const res = await subsiteAdminAPI.listBonusRedeemCodes({
      page: query.page,
      page_size: query.page_size,
      status: query.status || undefined,
      search: query.search.trim() || undefined,
    })
    codes.value = res.items ?? []
    total.value = res.total ?? 0
    loaded.value = true
  } catch (error) {
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    loading.value = false
  }
}

async function ensureLoaded() {
  if (!loaded.value) {
    await loadCodes()
  }
}

function handleFilterChange() {
  query.page = 1
  void loadCodes()
}

function handleSearchInput() {
  if (searchTimer) clearTimeout(searchTimer)
  searchTimer = setTimeout(() => {
    query.page = 1
    void loadCodes()
  }, 250)
}

function handlePageChange(page: number) {
  query.page = page
  void loadCodes()
}

function handlePageSizeChange(pageSize: number) {
  query.page_size = pageSize
  query.page = 1
  void loadCodes()
}

async function handleCreate() {
  if (props.readOnly) return
  if (!Number.isFinite(form.value) || form.value <= 0 || !Number.isInteger(form.count) || form.count < 1 || form.count > 100) {
    appStore.showError(t('subsiteAdmin.finance.bonusCodes.invalidInput'))
    return
  }

  let expiresAt: string | undefined
  if (form.expiresInDays && Number.isFinite(form.expiresInDays) && form.expiresInDays > 0) {
    expiresAt = new Date(Date.now() + form.expiresInDays * 86_400_000).toISOString()
  }

  creating.value = true
  try {
    const res = await subsiteAdminAPI.createBonusRedeemCodes({
      value: form.value,
      count: form.count,
      notes: form.notes.trim() || undefined,
      expires_at: expiresAt,
    })
    const rawCodes = Array.isArray(res.codes) ? res.codes : []
    lastIssuedCodes.value = rawCodes.map((entry) =>
      typeof entry === 'string' ? entry : String((entry as { code?: string }).code ?? '')
    ).filter(Boolean)
    createOpen.value = false
    appStore.showSuccess(t('subsiteAdmin.finance.bonusCodes.createSuccess', { count: res.count ?? lastIssuedCodes.value.length }))
    await loadCodes()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    creating.value = false
  }
}

async function confirmRevoke() {
  if (!pendingRevoke.value || props.readOnly) return
  const target = pendingRevoke.value
  pendingRevoke.value = null
  try {
    await subsiteAdminAPI.revokeBonusRedeemCode(target.id, target.code || target.code_prefix)
    appStore.showSuccess(t('subsiteAdmin.finance.bonusCodes.revokeSuccess'))
    await loadCodes()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  }
}

function copySingleCode(code: string) {
  if (!code) return
  void copyToClipboard(code)
}

function copyValue(value: string) {
  if (!value) return
  void copyToClipboard(value, t('subsiteAdmin.copy.copied'))
}

async function confirmBatchRevoke() {
  batchRevokeConfirmOpen.value = false
  if (props.readOnly || codeSelection.selectedCount.value === 0) return
  batchRunning.value = true
  try {
    const res = await subsiteAdminAPI.batchRevokeBonusRedeemCodes(codeSelection.selectedIds.value)
    notifySubsiteBatchResult(res, appStore, t)
    if (res.success_ids.length > 0) {
      codeSelection.removeMany(res.success_ids)
    }
    await loadCodes()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    batchRunning.value = false
  }
}

function copyAllIssuedCodes() {
  if (lastIssuedCodes.value.length === 0) return
  void copyToClipboard(lastIssuedCodes.value.join('\n'))
}

onMounted(() => {
  void ensureLoaded()
})

onUnmounted(() => {
  if (searchTimer) {
    clearTimeout(searchTimer)
    searchTimer = null
  }
})

defineExpose({
  ensureLoaded,
  refresh: loadCodes,
})
</script>
