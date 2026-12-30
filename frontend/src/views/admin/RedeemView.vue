<template>
  <AppLayout>
    <TablePageLayout class="admin-redeem-workbench">
      <template #filters>
        <AdminPageHeader
          class="mb-4"
          :title="t('admin.redeem.title')"
          :description="t('admin.redeem.description')"
        >
          <template #actions>
            <UButton data-test="generate-open" icon="i-kubai-plus" :label="t('admin.redeem.generateCodes')" @click="showGenerateDialog = true" />
          </template>
        </AdminPageHeader>
        <!-- Toolbar row (template customers page) -->
        <PageToolbar>
          <template #left>
            <UInput
              v-model="searchQuery"
              icon="i-kubai-search"
              :placeholder="t('admin.redeem.searchCodes')"
              class="w-56 sm:w-64"
              @update:model-value="handleSearch"
            />
            <Select v-model="filters.type" :options="filterTypeOptions" class="w-36" @change="handleFilterChange" />
            <Select v-model="filters.status" :options="filterStatusOptions" class="w-36" @change="handleFilterChange" />
          </template>
          <template #right>
            <UButton
              v-if="selectedCount > 0"
              color="neutral"
              variant="ghost"
              :label="t('admin.redeem.clearSelection')"
              @click="clearSelectedCodes"
            />
            <UButton
              data-test="batch-update-open"
              color="neutral"
              variant="subtle"
              icon="i-kubai-pencil"
              :label="t('admin.redeem.batchUpdate')"
              :disabled="selectedCount === 0 || batchUpdating"
              @click="openBatchUpdateDialog"
            >
              <template v-if="selectedCount > 0" #trailing>
                <UBadge :label="String(selectedCount)" color="neutral" variant="outline" size="sm" />
              </template>
            </UButton>
            <UButton
              color="neutral"
              variant="outline"
              icon="i-kubai-rotate-cw"
              square
              :disabled="loading"
              :ui="{ leadingIcon: loading ? 'animate-spin' : '' }"
              :title="t('common.refresh')"
              :aria-label="t('common.refresh')"
              @click="loadCodes"
            />
            <UDropdownMenu :items="toolbarMenuItems" :content="{ align: 'end' }">
              <UButton color="neutral" variant="outline" trailing-icon="i-kubai-chevron-down" :label="t('common.more')" />
            </UDropdownMenu>
            <UDropdownMenu :items="columnMenuItems" :content="{ align: 'end' }">
              <UButton color="neutral" variant="outline" trailing-icon="i-kubai-settings" :aria-label="t('admin.redeem.displayColumns')">
                <span class="hidden sm:inline">{{ t('admin.redeem.displayColumns') }}</span>
              </UButton>
            </UDropdownMenu>
          </template>
        </PageToolbar>
      </template>

      <template #table>
        <DataTable
          :columns="visibleColumns"
          :data="codes"
          :loading="tableLoading"
          :server-side-sort="true"
          default-sort-key="id"
          default-sort-order="desc"
          @sort="handleSort"
        >
          <template #header-select>
            <div @click.stop>
              <UCheckbox
                data-test="select-all-codes"
                :model-value="allVisibleSelected"
                :aria-label="t('common.all')"
                @update:model-value="(value: boolean | 'indeterminate') => toggleVisible(!!value)"
              />
            </div>
          </template>

          <template #cell-select="{ row }">
            <div @click.stop>
              <UCheckbox
                data-test="select-code"
                :model-value="selectedCodeIds.has(row.id)"
                :aria-label="row.code"
                @update:model-value="(value: boolean | 'indeterminate') => (value ? select(row.id) : deselect(row.id))"
              />
            </div>
          </template>

          <template #cell-code="{ value }">
            <!-- 卡密已哈希化：列表只能拿到掩码（前 4 位 + ****），没有可复制的明文。 -->
            <code
              class="inline-block max-w-[10rem] truncate rounded-md bg-elevated px-1.5 py-0.5 font-mono text-xs text-default ring-1 ring-inset ring-default"
              :title="value"
            >{{ value }}</code>
          </template>

          <template #cell-type="{ value }">
            <UBadge
              :color="value === 'balance' ? 'success' : value === 'subscription' ? 'warning' : 'primary'"
              variant="subtle"
              class="h-[22px] whitespace-nowrap rounded-md px-2 py-0.5 text-[11px] font-medium leading-4"
              :label="t('admin.redeem.types.' + value)"
            />
          </template>

          <template #cell-value="{ value, row }">
            <span class="inline-flex max-w-[14rem] items-center gap-1 whitespace-nowrap text-xs font-medium tabular-nums text-highlighted">
              <template v-if="row.type === 'balance'">${{ value.toFixed(2) }}</template>
              <template v-else-if="row.type === 'subscription'">
                <span>{{ row.validity_days || 30 }} {{ t('admin.redeem.days') }}</span>
                <span v-if="row.group" class="max-w-[9rem] truncate font-normal text-muted" :title="row.group.name">({{ row.group.name }})</span>
              </template>
              <template v-else>{{ value }}</template>
            </span>
          </template>

          <template #cell-status="{ value }">
            <UBadge
              :color="value === 'unused' ? 'success' : value === 'used' ? 'neutral' : 'error'"
              variant="subtle"
              class="h-[22px] whitespace-nowrap rounded-md px-2 py-0.5 text-[11px] font-medium leading-4"
              :label="t('admin.redeem.status.' + value)"
            />
          </template>

          <template #cell-used_by="{ value, row }">
            <span
              v-if="row.user?.email || value"
              class="block max-w-[12rem] truncate text-xs text-default xl:max-w-[15rem]"
              :title="row.user?.email || t('admin.redeem.userPrefix', { id: value })"
            >{{ row.user?.email || t('admin.redeem.userPrefix', { id: value }) }}</span>
            <span v-else class="text-xs text-dimmed">—</span>
          </template>

          <template #cell-used_at="{ value }">
            <div
              v-if="value"
              class="flex flex-col leading-tight tabular-nums"
              :title="formatDateTime(value)"
            >
              <span class="whitespace-nowrap text-xs text-default">
                {{ splitFormattedDateTime(formatDateTime(value)).date }}
              </span>
              <span
                v-if="splitFormattedDateTime(formatDateTime(value)).time"
                class="whitespace-nowrap text-[11px] text-dimmed"
              >
                {{ splitFormattedDateTime(formatDateTime(value)).time }}
              </span>
            </div>
            <span v-else class="text-xs text-dimmed">—</span>
          </template>

          <template #cell-expires_at="{ value, row }">
            <div
              v-if="value"
              class="flex flex-col leading-tight tabular-nums"
              :class="row.status === 'expired' ? 'text-error' : ''"
              :title="formatDateTime(value)"
            >
              <span class="whitespace-nowrap text-xs" :class="row.status === 'expired' ? 'font-medium text-error' : 'text-default'">
                {{ splitFormattedDateTime(formatDateTime(value)).date }}
              </span>
              <span
                v-if="splitFormattedDateTime(formatDateTime(value)).time"
                class="whitespace-nowrap text-[11px]"
                :class="row.status === 'expired' ? 'opacity-80' : 'text-dimmed'"
              >
                {{ splitFormattedDateTime(formatDateTime(value)).time }}
              </span>
            </div>
            <span
              v-else
              class="text-xs text-dimmed"
              :title="t('admin.redeem.neverExpires')"
              :aria-label="t('admin.redeem.neverExpires')"
            >—</span>
          </template>

          <template #cell-actions="{ row }">
            <div class="flex items-center justify-end">
              <AdminRowAction v-if="row.status === 'unused'" :label="t('common.delete')" icon="trash" tone="danger" @click="handleDelete(row)" />
              <span v-else class="text-xs text-dimmed">—</span>
            </div>
          </template>
        </DataTable>
      </template>

      <template #pagination>
        <Pagination
          v-if="pagination.total > 0"
          :page="pagination.page"
          :total="pagination.total"
          :page-size="pagination.page_size"
          @update:page="handlePageChange"
          @update:pageSize="handlePageSizeChange"
        />
      </template>
    </TablePageLayout>

    <!-- Delete Confirmation Dialog -->
    <ConfirmDialog
      :show="showDeleteDialog"
      :title="t('admin.redeem.deleteCode')"
      :message="t('admin.redeem.deleteCodeConfirm')"
      :confirm-text="t('common.delete')"
      :cancel-text="t('common.cancel')"
      danger
      @confirm="confirmDelete"
      @cancel="showDeleteDialog = false"
    />

    <!-- Delete Unused Codes Dialog -->
    <ConfirmDialog
      :show="showDeleteUnusedDialog"
      :title="t('admin.redeem.deleteAllUnused')"
      :message="t('admin.redeem.deleteAllUnusedConfirm')"
      :confirm-text="t('admin.redeem.deleteAll')"
      :cancel-text="t('common.cancel')"
      danger
      @confirm="confirmDeleteUnused"
      @cancel="showDeleteUnusedDialog = false"
    />


    <!-- Generate Codes Dialog -->
    <BaseDialog
      :show="showGenerateDialog"
      :title="t('admin.redeem.generateCodesTitle')"
      width="normal"
      close-on-click-outside
      :draft-notice="generateDraft.restored.value ? t('common.draftRestored') : ''"
      :draft-discard-label="t('common.draftDiscard')"
      @discard-draft="discardGenerateDraft"
      @close="showGenerateDialog = false"
    >
      <UForm id="redeem-generate-form" data-test="generate-form" :state="generateForm" class="space-y-4" @submit="handleGenerateCodes">
        <UFormField :label="t('admin.redeem.codeType')">
          <Select v-model="generateForm.type" :options="typeOptions" />
        </UFormField>
        <UFormField
          v-if="generateForm.type !== 'subscription' && generateForm.type !== 'invitation'"
          :label="generateForm.type === 'balance' ? t('admin.redeem.amount') : t('admin.redeem.columns.value')"
          required
        >
          <UInput
            v-model.number="generateForm.value"
            type="number"
            :step="generateForm.type === 'balance' ? '0.01' : '1'"
            :min="generateForm.type === 'balance' ? '0.01' : '1'"
            required
            class="w-full"
          />
        </UFormField>
        <template v-if="generateForm.type === 'subscription'">
          <UFormField :label="t('admin.redeem.selectGroup')">
            <Select
              v-model="generateForm.group_id"
              :options="subscriptionGroupOptions"
              :placeholder="t('admin.redeem.selectGroupPlaceholder')"
            >
              <template #selected="{ option }">
                <GroupBadge
                  v-if="option"
                  :name="(option as unknown as GroupOption).label"
                  :platform="(option as unknown as GroupOption).platform"
                  :subscription-type="(option as unknown as GroupOption).subscriptionType"
                  :rate-multiplier="(option as unknown as GroupOption).rate"
                />
                <span v-else class="text-dimmed">{{ t('admin.redeem.selectGroupPlaceholder') }}</span>
              </template>
              <template #option="{ option, selected }">
                <GroupOptionItem
                  :name="(option as unknown as GroupOption).label"
                  :platform="(option as unknown as GroupOption).platform"
                  :subscription-type="(option as unknown as GroupOption).subscriptionType"
                  :rate-multiplier="(option as unknown as GroupOption).rate"
                  :description="(option as unknown as GroupOption).description"
                  :selected="selected"
                />
              </template>
            </Select>
          </UFormField>
          <UFormField :label="t('admin.redeem.validityDays')" required>
            <UInput v-model.number="generateForm.validity_days" type="number" min="1" max="36500" required class="w-full" />
          </UFormField>
        </template>
        <UFormField :label="t('admin.redeem.codeExpiry')">
          <div class="flex flex-wrap gap-1.5">
            <UButton
              v-for="option in redeemCodeExpiryOptions"
              :key="option.value"
              size="sm"
              :color="generateForm.expiry_option === option.value ? 'primary' : 'neutral'"
              :variant="generateForm.expiry_option === option.value ? 'solid' : 'outline'"
              :label="option.label"
              @click="generateForm.expiry_option = option.value"
            />
          </div>
          <UInput
            v-if="generateForm.expiry_option === 'custom'"
            v-model.number="generateForm.custom_expiry_days"
            type="number"
            min="1"
            max="3650"
            required
            class="mt-2 w-full"
            :placeholder="t('admin.redeem.customExpiryDays')"
          />
        </UFormField>
        <UFormField :label="t('admin.redeem.count')" required>
          <UInput
            v-model.number="generateForm.count"
            data-test="generate-count"
            type="number"
            min="1"
            :max="MAX_REDEEM_CODES_PER_BATCH"
            required
            class="w-full"
          />
        </UFormField>
      </UForm>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="showGenerateDialog = false" />
          <UButton
            type="submit"
            form="redeem-generate-form"
            :loading="generating"
            :label="generating ? t('admin.redeem.generating') : t('admin.redeem.generate')"
          />
        </div>
      </template>
    </BaseDialog>

    <!-- Batch Update Dialog: tick a field to change it -->
    <BaseDialog
      :show="showBatchUpdateDialog"
      :title="t('admin.redeem.batchUpdateTitle')"
      width="normal"
      close-on-click-outside
      :draft-notice="batchUpdateDraft.restored.value ? t('common.draftRestored') : ''"
      :draft-discard-label="t('common.draftDiscard')"
      @discard-draft="discardBatchUpdateDraft"
      @close="closeBatchUpdateDialog"
    >
      <p class="mb-4 text-sm text-muted">{{ t('admin.redeem.selectedCount', { count: selectedCount }) }}</p>
      <UForm id="redeem-batch-update-form" data-test="batch-update-form" :state="batchUpdateForm" class="space-y-4" @submit="handleBatchUpdate">
        <div class="space-y-2">
          <UCheckbox v-model="batchUpdateForm.update_status" data-test="batch-field-status" :label="t('admin.redeem.batchFields.status')" />
          <Select v-if="batchUpdateForm.update_status" v-model="batchUpdateForm.status" data-test="batch-status-select" :options="batchStatusOptions" />
        </div>
        <div class="space-y-2">
          <UCheckbox v-model="batchUpdateForm.update_expires_at" :label="t('admin.redeem.batchFields.expiresAt')" />
          <template v-if="batchUpdateForm.update_expires_at">
            <Select v-model="batchUpdateForm.expires_mode" :options="batchExpiryModeOptions" />
            <HintFormField
              v-if="batchUpdateForm.expires_mode === 'custom'"
              :label="t('admin.redeem.batchFields.expiresAt')"
              :hint="t('admin.redeem.localTimeZoneHint', { timezone: browserTimeZone })"
            >
              <UInput v-model="batchUpdateForm.expires_at_local" type="datetime-local" class="w-full" />
            </HintFormField>
          </template>
        </div>
        <div class="space-y-2">
          <UCheckbox v-model="batchUpdateForm.update_notes" data-test="batch-field-notes" :label="t('admin.redeem.batchFields.notes')" />
          <UTextarea
            v-if="batchUpdateForm.update_notes"
            v-model="batchUpdateForm.notes"
            data-test="batch-notes-input"
            :rows="3"
            class="w-full"
            :placeholder="t('admin.redeem.batchNotesPlaceholder')"
          />
        </div>
        <div class="space-y-2">
          <UCheckbox v-model="batchUpdateForm.update_group_id" :label="t('admin.redeem.batchFields.group')" />
          <Select
            v-if="batchUpdateForm.update_group_id"
            v-model="batchUpdateForm.group_id"
            :options="batchGroupOptions"
            :placeholder="t('admin.redeem.selectGroupPlaceholder')"
          />
        </div>
      </UForm>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="closeBatchUpdateDialog" />
          <UButton
            data-test="batch-update-submit"
            type="submit"
            form="redeem-batch-update-form"
            :loading="batchUpdating"
            :label="batchUpdating ? t('common.submitting') : t('admin.redeem.batchUpdate')"
          />
        </div>
      </template>
    </BaseDialog>

    <!-- Generated Codes Result Dialog -->
    <!-- 唯一明文入口：强制展示 ≥1 秒防误关，允许随时立即复制；关闭即永久丢弃。 -->
    <BaseDialog
      :show="showResultDialog"
      :title="t('admin.redeem.generatedSuccessfully')"
      :help="t('admin.redeem.plaintextOnceOnly')"
      help-width-class="w-72"
      width="normal"
      :close-on-click-outside="canCloseResult"
      :close-on-escape="canCloseResult"
      :close-button-disabled="!canCloseResult"
      @close="closeResultDialog"
    >
      <p class="mb-3 text-sm text-muted">{{ t('admin.redeem.codesCreated', { count: generatedCodes.length }) }}</p>
      <UTextarea
        readonly
        :model-value="generatedCodesText"
        :style="{ height: textareaHeight }"
        class="w-full"
        :ui="{ base: 'resize-none font-mono' }"
      />
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton
            data-test="redeem-result-copy"
            :color="copiedAll ? 'success' : 'neutral'"
            variant="subtle"
            :icon="copiedAll ? 'i-kubai-check' : 'i-kubai-copy'"
            :label="copiedAll ? t('admin.redeem.copied') : t('admin.redeem.copyAll')"
            @click="copyGeneratedCodes"
          />
          <UButton
            data-test="redeem-result-close"
            color="neutral"
            variant="subtle"
            :label="t('common.close')"
            :disabled="!canCloseResult"
            @click="closeResultDialog"
          />
        </div>
      </template>
    </BaseDialog>
    <!-- 敏感操作（生成/作废/删除/导出卡密）的 step-up 2FA 弹窗 -->
    <TotpStepUpDialog :controller="stepUp" />
  </AppLayout>
</template>

<script setup lang="ts">
import { ref, reactive, computed, onMounted, onUnmounted, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import { useClipboard } from '@/composables/useClipboard'
import { useDialogDraft } from '@/composables/useDialogDraft'
import { isStepUpBlocked, isStepUpCancelled, stepUpBlockReason, useStepUp } from '@/composables/useStepUp'
import { useTableSelection } from '@/composables/useTableSelection'
import { getPersistedPageSize } from '@/composables/usePersistedPageSize'
import { useDelayedLoading } from '@/composables/useDelayedLoading'
import { getViewCache, getViewCacheGeneration, invalidateViewCache, isViewCacheGenerationCurrent, setViewCache } from '@/utils/viewCache'
import { adminAPI } from '@/api/admin'
import { fetchPaginatedItems } from '@/utils/paginatedItems'
import {
  formatDateTime,
  getBrowserTimeZone,
  parseDateTimeLocalInput,
  splitFormattedDateTime
} from '@/utils/format'
import type {
  RedeemCode,
  RedeemCodeType,
  Group,
  GroupPlatform,
  SubscriptionType,
  BatchUpdateRedeemCodeFields
} from '@/types'
import type { Column } from '@/components/common/types'
import AppLayout from '@/components/layout/AppLayout.vue'
import TablePageLayout from '@/components/layout/TablePageLayout.vue'
import DataTable from '@/components/common/DataTable.vue'
import Pagination from '@/components/common/Pagination.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import HintFormField from '@/components/common/HintFormField.vue'
import Select from '@/components/common/Select.vue'
import GroupBadge from '@/components/common/GroupBadge.vue'
import GroupOptionItem from '@/components/common/GroupOptionItem.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import TotpStepUpDialog from '@/components/auth/TotpStepUpDialog.vue'
import AdminPageHeader from '@/components/admin/page/AdminPageHeader.vue'
import PageToolbar from '@/components/layout/PageToolbar.vue'
import type { DropdownMenuItem } from '@nuxt/ui'
import { useListColumnMenu } from './useListColumnMenu'

import AdminRowAction from '@/components/admin/page/AdminRowAction.vue'
const { t } = useI18n()
const appStore = useAppStore()
const stepUp = useStepUp()
const { copyToClipboard: clipboardCopy } = useClipboard()
const browserTimeZone = getBrowserTimeZone()

// 卡密的生成/改值/作废/删除/导出都会产出或带走可兑价值，后端要求 step-up 2FA。
// 统一封装：命中 403 STEP_UP_REQUIRED 时弹 TOTP 并在验证后自动重试一次；
// 用户取消时提示"未执行"，机器凭据/未启用 TOTP 给出对应提示，其它错误继续上抛。
async function withStepUp<T>(action: () => Promise<T>): Promise<T | undefined> {
  try {
    return await stepUp.run(action)
  } catch (error: any) {
    if (isStepUpCancelled(error)) {
      appStore.showInfo(t('stepUp.cancelled'))
      return undefined
    }
    if (isStepUpBlocked(error)) {
      appStore.showError(
        stepUpBlockReason(error) === 'STEP_UP_ADMIN_API_KEY_FORBIDDEN'
          ? t('stepUp.adminApiKeyForbidden')
          : t('stepUp.notEnabled')
      )
      return undefined
    }
    throw error
  }
}

const MAX_REDEEM_CODES_PER_BATCH = 1000

interface GroupOption {
  value: number
  label: string
  description: string | null
  platform: GroupPlatform
  subscriptionType: SubscriptionType
  rate: number
}

const showGenerateDialog = ref(false)
const showResultDialog = ref(false)
const generatedCodes = ref<RedeemCode[]>([])
const subscriptionGroups = ref<Group[]>([])

// 订阅类型分组选项
const subscriptionGroupOptions = computed(() => {
  return subscriptionGroups.value
    .filter((g) => g.subscription_type === 'subscription')
    .map((g) => ({
      value: g.id,
      label: g.name,
      description: g.description,
      platform: g.platform,
      subscriptionType: g.subscription_type,
      rate: g.rate_multiplier
    }))
})

const batchGroupOptions = computed(() => [
  { value: null, label: t('admin.redeem.clearGroup') },
  ...subscriptionGroupOptions.value
])

const generatedCodesText = computed(() => {
  return generatedCodes.value.map((code) => code.code).join('\n')
})

const textareaHeight = computed(() => {
  const lineCount = generatedCodes.value.length
  const lineHeight = 24 // approximate line height in px
  const padding = 24 // top + bottom padding
  const minHeight = 60
  const maxHeight = 240
  const calculatedHeight = Math.min(
    Math.max(lineCount * lineHeight + padding, minHeight),
    maxHeight
  )
  return `${calculatedHeight}px`
})

const copiedAll = ref(false)
let copiedAllTimer: ReturnType<typeof setTimeout> | null = null
const clearCopiedAllTimer = () => {
  if (copiedAllTimer) {
    clearTimeout(copiedAllTimer)
    copiedAllTimer = null
  }
}
// 生成回执是系统里唯一能看到完整卡密的地方：仅对关闭按钮保留 ≥1 秒防误触保护，
// 复制按钮始终立即可用、可重复点击，不施加禁用锁。
const RESULT_DIALOG_MIN_VISIBLE_MS = 1000
const canCloseResult = ref(false)
let resultUnlockTimer: ReturnType<typeof setTimeout> | null = null

const openResultDialog = (codes: RedeemCode[]) => {
  generatedCodes.value = codes
  clearCopiedAllTimer()
  copiedAll.value = false
  canCloseResult.value = false
  showResultDialog.value = true
  if (resultUnlockTimer) clearTimeout(resultUnlockTimer)
  resultUnlockTimer = setTimeout(() => {
    canCloseResult.value = true
    resultUnlockTimer = null
  }, RESULT_DIALOG_MIN_VISIBLE_MS)
}

const closeResultDialog = () => {
  // 1 秒内任何关闭入口都已禁用，这里再兜一次，防止事件被其它路径触发。
  if (!canCloseResult.value) return
  showResultDialog.value = false
  generatedCodes.value = []
  clearCopiedAllTimer()
  copiedAll.value = false
  canCloseResult.value = false
  if (resultUnlockTimer) {
    clearTimeout(resultUnlockTimer)
    resultUnlockTimer = null
  }
}

const copyGeneratedCodes = async () => {
  const success = await clipboardCopy(generatedCodesText.value, t('admin.redeem.copied'))
  if (success) {
    copiedAll.value = true
    clearCopiedAllTimer()
    copiedAllTimer = setTimeout(() => {
      copiedAll.value = false
      copiedAllTimer = null
    }, 2000)
  }
}

const allColumns = computed<Column[]>(() => [
  { key: 'select', label: '' },
  { key: 'code', label: t('admin.redeem.columns.code') },
  { key: 'type', label: t('admin.redeem.columns.type'), sortable: true },
  { key: 'value', label: t('admin.redeem.columns.value'), sortable: true },
  { key: 'status', label: t('admin.redeem.columns.status'), sortable: true },
  { key: 'used_by', label: t('admin.redeem.columns.usedBy') },
  { key: 'used_at', label: t('admin.redeem.columns.usedAt'), sortable: true },
  { key: 'expires_at', label: t('admin.redeem.columns.expiresAt'), sortable: true },
  { key: 'actions', label: t('admin.redeem.columns.actions') }
])

// "显示列": used time starts hidden; code, selection and actions are fixed
const { visibleColumns, menuItems: columnMenuItems } = useListColumnMenu({
  storageKey: 'admin-redeem-hidden-columns',
  columns: allColumns,
  fixed: ['select', 'code', 'actions'],
  defaultHidden: ['used_at']
})

const typeOptions = computed(() => [
  { value: 'balance', label: t('admin.redeem.balance'), icon: 'i-kubai-wallet', iconClass: 'text-emerald-500' },
  { value: 'concurrency', label: t('admin.redeem.concurrency'), icon: 'i-kubai-zap', iconClass: 'text-amber-500' },
  { value: 'subscription', label: t('admin.redeem.subscription'), icon: 'i-kubai-credit-card', iconClass: 'text-primary' },
  { value: 'invitation', label: t('admin.redeem.invitation'), icon: 'i-kubai-ticket', iconClass: 'text-sky-500' }
])

const filterTypeOptions = computed(() => [
  { value: '', label: t('admin.redeem.allTypes'), icon: 'i-kubai-layers' },
  { value: 'balance', label: t('admin.redeem.balance'), icon: 'i-kubai-wallet', iconClass: 'text-emerald-500' },
  { value: 'concurrency', label: t('admin.redeem.concurrency'), icon: 'i-kubai-zap', iconClass: 'text-amber-500' },
  { value: 'subscription', label: t('admin.redeem.subscription'), icon: 'i-kubai-credit-card', iconClass: 'text-primary' },
  { value: 'invitation', label: t('admin.redeem.invitation'), icon: 'i-kubai-ticket', iconClass: 'text-sky-500' }
])

const filterStatusOptions = computed(() => [
  { value: '', label: t('admin.redeem.allStatus'), icon: 'i-kubai-layers' },
  { value: 'unused', label: t('admin.redeem.unused'), icon: 'i-kubai-circle-check', iconClass: 'text-emerald-500' },
  { value: 'used', label: t('admin.redeem.used'), icon: 'i-kubai-check-check', iconClass: 'text-muted' },
  { value: 'expired', label: t('admin.redeem.status.expired'), icon: 'i-kubai-calendar-off' },
  { value: 'disabled', label: t('admin.redeem.status.disabled'), icon: 'i-kubai-ban', iconClass: 'text-error' }
])

const batchStatusOptions = computed(() => [
  { value: 'unused', label: t('admin.redeem.status.unused'), icon: 'i-kubai-circle-check', iconClass: 'text-emerald-500' },
  { value: 'disabled', label: t('admin.redeem.status.disabled'), icon: 'i-kubai-ban', iconClass: 'text-error' }
])

const batchExpiryModeOptions = computed(() => [
  { value: 'clear', label: t('admin.redeem.neverExpires'), icon: 'i-kubai-infinity' },
  { value: 'custom', label: t('admin.redeem.customExpiry'), icon: 'i-kubai-calendar-clock' }
])

interface AdminRedeemInitCache {
  items: RedeemCode[]
  total: number
  pages: number
  pageSize: number
  sortBy: string
  sortOrder: 'asc' | 'desc'
}

const REDEEM_CACHE_KEY = 'admin:redeem:init'

const codes = ref<RedeemCode[]>([])
const loading = ref(false)
const hasLoadedOnce = ref(false)
const generating = ref(false)
const batchUpdating = ref(false)
const searchQuery = ref('')
const filters = reactive({
  type: '',
  status: ''
})
const pagination = reactive({
  page: 1,
  page_size: getPersistedPageSize(),
  total: 0,
  pages: 0
})
const sortState = reactive({
  sort_by: 'id',
  sort_order: 'desc' as 'asc' | 'desc'
})
const tableLoading = useDelayedLoading(loading, {
  delayMs: 180,
  hasData: () => hasLoadedOnce.value || codes.value.length > 0
})

let abortController: AbortController | null = null

const showDeleteDialog = ref(false)
const showDeleteUnusedDialog = ref(false)
const showBatchUpdateDialog = ref(false)
const deletingCode = ref<RedeemCode | null>(null)

const {
  selectedSet: selectedCodeIds,
  selectedCount,
  allVisibleSelected,
  select,
  deselect,
  clear: clearSelectedCodes,
  toggleVisible
} = useTableSelection<RedeemCode>({
  rows: codes,
  getId: (code) => code.id
})

const batchUpdateForm = reactive({
  update_status: false,
  status: 'disabled' as 'unused' | 'disabled',
  update_expires_at: false,
  expires_mode: 'clear' as 'clear' | 'custom',
  expires_at_local: '',
  update_notes: false,
  notes: '',
  update_group_id: false,
  group_id: null as number | null
})

type RedeemCodeExpiryOption = 'never' | '1' | '3' | '7' | 'custom'

const redeemCodeExpiryOptions = computed<{ value: RedeemCodeExpiryOption; label: string }[]>(() => [
  { value: 'never', label: t('admin.redeem.neverExpires') },
  { value: '1', label: t('admin.redeem.expiryPresetDays', { days: 1 }) },
  { value: '3', label: t('admin.redeem.expiryPresetDays', { days: 3 }) },
  { value: '7', label: t('admin.redeem.expiryPresetDays', { days: 7 }) },
  { value: 'custom', label: t('admin.redeem.customExpiry') }
])

const generateForm = reactive({
  type: 'balance' as RedeemCodeType,
  value: 10,
  count: 1,
  group_id: null as number | null,
  validity_days: 30,
  expiry_option: 'never' as RedeemCodeExpiryOption,
  custom_expiry_days: 7
})

// 监听类型变化，邀请码类型时自动设置 value 为 0
watch(
  () => generateForm.type,
  (newType) => {
    if (newType === 'invitation') {
      generateForm.value = 0
    } else if (generateForm.value === 0) {
      generateForm.value = 10
    }
  }
)

// The generate dialog dismisses on an outside click, so keep what was typed. Only these
// fields are persisted: no credential ever appears in this form.
const generateDraft = useDialogDraft({
  key: () => 'admin.redeem.generate',
  fields: [
    'type',
    'value',
    'count',
    'group_id',
    'validity_days',
    'expiry_option',
    'custom_expiry_days'
  ] as const,
  state: generateForm,
  open: () => showGenerateDialog.value
})

const buildRedeemQueryFilters = () => ({
  type: (filters.type || undefined) as RedeemCodeType | undefined,
  status: (filters.status || undefined) as 'used' | 'expired' | 'unused' | 'disabled' | undefined,
  search: searchQuery.value || undefined,
  sort_by: sortState.sort_by,
  sort_order: sortState.sort_order
})

const isDefaultRedeemQuery = () => (
  pagination.page === 1 &&
  !searchQuery.value &&
  !filters.type &&
  !filters.status
)

const fetchCodes = async (silent = false) => {
  if (abortController) {
    abortController.abort()
  }
  const currentController = new AbortController()
  abortController = currentController
  const cacheGen = getViewCacheGeneration()
  const wasDefaultQuery = isDefaultRedeemQuery()
  const requestedPageSize = pagination.page_size
  const requestedSortBy = sortState.sort_by
  const requestedSortOrder = sortState.sort_order
  const isSilent = silent === true && hasLoadedOnce.value
  if (!isSilent) {
    loading.value = true
  }
  try {
    // 卡密列表返回明文 code，属于敏感读：命中 403 STEP_UP_REQUIRED 时弹码并自动重试。
    const response = await withStepUp(() =>
      adminAPI.redeem.list(
        pagination.page,
        pagination.page_size,
        buildRedeemQueryFilters(),
        {
          signal: currentController.signal
        }
      )
    )
    if (
      !response ||
      currentController.signal.aborted ||
      abortController !== currentController ||
      !isViewCacheGenerationCurrent(cacheGen)
    ) {
      return
    }
    codes.value = response.items
    pagination.total = response.total
    pagination.pages = response.pages
    hasLoadedOnce.value = true
    if (wasDefaultQuery) {
      setViewCache<AdminRedeemInitCache>(REDEEM_CACHE_KEY, {
        items: response.items,
        total: response.total,
        pages: response.pages,
        pageSize: requestedPageSize,
        sortBy: requestedSortBy,
        sortOrder: requestedSortOrder
      }, { generation: cacheGen })
    }
  } catch (error: any) {
    if (
      currentController.signal.aborted ||
      error?.name === 'AbortError' ||
      error?.code === 'ERR_CANCELED'
    ) {
      return
    }
    if (!isSilent) {
      appStore.showError(t('admin.redeem.failedToLoad'))
    }
    console.error('Error loading redeem codes:', error)
  } finally {
    if (abortController === currentController && !currentController.signal.aborted) {
      loading.value = false
      abortController = null
    }
  }
}

const loadCodes = () => fetchCodes(false)

const handleFilterChange = () => {
  pagination.page = 1
  loadCodes()
}

let searchTimeout: ReturnType<typeof setTimeout>
const handleSearch = () => {
  clearTimeout(searchTimeout)
  searchTimeout = setTimeout(() => {
    pagination.page = 1
    loadCodes()
  }, 300)
}

const handlePageChange = (page: number) => {
  pagination.page = page
  loadCodes()
}

const handlePageSizeChange = (pageSize: number) => {
  pagination.page_size = pageSize
  pagination.page = 1
  loadCodes()
}

const handleSort = (key: string, order: 'asc' | 'desc') => {
  sortState.sort_by = key
  sortState.sort_order = order
  pagination.page = 1
  loadCodes()
}

// Toolbar "更多" menu: CSV export, and deleting every unused code while the unused filter is on
const toolbarMenuItems = computed<DropdownMenuItem[][]>(() => {
  const groups: DropdownMenuItem[][] = [
    [{ label: t('admin.redeem.exportCsv'), icon: 'i-kubai-download', onSelect: () => handleExportCodes() }]
  ]
  if (filters.status === 'unused') {
    groups.push([{
      label: t('admin.redeem.deleteAllUnused'),
      icon: 'i-kubai-trash',
      color: 'error',
      onSelect: () => { showDeleteUnusedDialog.value = true }
    }])
  }
  return groups
})

const getRedeemCodeExpiresInDays = () => {
  if (generateForm.expiry_option === 'never') {
    return undefined
  }
  if (generateForm.expiry_option === 'custom') {
    if (
      !Number.isFinite(generateForm.custom_expiry_days) ||
      generateForm.custom_expiry_days < 1
    ) {
      return null
    }
    return Math.floor(generateForm.custom_expiry_days)
  }
  return Number(generateForm.expiry_option)
}

const toDatetimeLocalInputValue = (date: Date) => {
  const pad = (value: number) => String(value).padStart(2, '0')
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}T${pad(
    date.getHours()
  )}:${pad(date.getMinutes())}`
}

const resetBatchUpdateForm = () => {
  batchUpdateForm.update_status = false
  batchUpdateForm.status = 'disabled'
  batchUpdateForm.update_expires_at = false
  batchUpdateForm.expires_mode = 'clear'
  batchUpdateForm.expires_at_local = toDatetimeLocalInputValue(
    new Date(Date.now() + 24 * 60 * 60 * 1000)
  )
  batchUpdateForm.update_notes = false
  batchUpdateForm.notes = ''
  batchUpdateForm.update_group_id = false
  batchUpdateForm.group_id = null
}

const openBatchUpdateDialog = () => {
  if (selectedCount.value === 0) {
    appStore.showInfo(t('admin.redeem.selectCodesFirst'))
    return
  }
  resetBatchUpdateForm()
  showBatchUpdateDialog.value = true
}

const closeBatchUpdateDialog = () => {
  showBatchUpdateDialog.value = false
}

// Same treatment as the generate dialog: the batch dialog is filled in, then a stray veil
// click would otherwise throw the whole selection away.
//
// The signature is the set of selected codes. A draft written for one selection must not be
// replayed onto another: "disable these" restored over a different set of codes is a bulk
// edit nobody asked for.
const batchUpdateDraft = useDialogDraft({
  key: () => 'admin.redeem.batch-update',
  fields: [
    'update_status',
    'status',
    'update_expires_at',
    'expires_mode',
    'expires_at_local',
    'update_notes',
    'notes',
    'update_group_id',
    'group_id'
  ] as const,
  state: batchUpdateForm,
  open: () => showBatchUpdateDialog.value,
  signature: () => Array.from(selectedCodeIds.value).sort((a, b) => a - b).join(',')
})

const discardGenerateDraft = () => {
  generateDraft.discard()
  generateForm.type = 'balance'
  generateForm.value = 10
  generateForm.count = 1
  generateForm.group_id = null
  generateForm.validity_days = 30
  generateForm.expiry_option = 'never'
  generateForm.custom_expiry_days = 7
}

const discardBatchUpdateDraft = () => {
  batchUpdateDraft.discard()
  resetBatchUpdateForm()
}

const buildBatchUpdateFields = (): BatchUpdateRedeemCodeFields | null => {
  const fields: BatchUpdateRedeemCodeFields = {}

  if (batchUpdateForm.update_status) {
    fields.status = batchUpdateForm.status
  }
  if (batchUpdateForm.update_expires_at) {
    if (batchUpdateForm.expires_mode === 'clear') {
      fields.expires_at = null
    } else {
      const expiresAt = parseDateTimeLocalInput(batchUpdateForm.expires_at_local)
      if (expiresAt === null) {
        appStore.showError(t('admin.redeem.expiryDateRequired'))
        return null
      }
      fields.expires_at = new Date(expiresAt * 1000).toISOString()
    }
  }
  if (batchUpdateForm.update_notes) {
    fields.notes = batchUpdateForm.notes
  }
  if (batchUpdateForm.update_group_id) {
    fields.group_id =
      batchUpdateForm.group_id == null ? null : Number(batchUpdateForm.group_id)
  }

  return Object.keys(fields).length > 0 ? fields : null
}

const handleGenerateCodes = async () => {
  // 订阅类型必须选择分组
  if (generateForm.type === 'subscription' && !generateForm.group_id) {
    appStore.showError(t('admin.redeem.groupRequired'))
    return
  }

  const expiresInDays = getRedeemCodeExpiresInDays()
  if (expiresInDays === null) {
    appStore.showError(t('admin.redeem.expiryDaysRequired'))
    return
  }

  generating.value = true
  try {
    const result = await withStepUp(() =>
      adminAPI.redeem.generate(
        generateForm.count,
        generateForm.type,
        generateForm.value,
        generateForm.type === 'subscription' ? generateForm.group_id : undefined,
        generateForm.type === 'subscription' ? generateForm.validity_days : undefined,
        expiresInDays
      )
    )
    if (!result) return
    invalidateViewCache('admin:redeem')
    showGenerateDialog.value = false
    // Submitted, not abandoned: the draft must not come back on the next open.
    generateDraft.markSubmitted()
    generatedCodes.value = result
    openResultDialog(result)
    // 重置表单
    generateForm.group_id = null
    generateForm.validity_days = 30
    generateForm.expiry_option = 'never'
    generateForm.custom_expiry_days = 7
    loadCodes()
  } catch (error: any) {
    appStore.showError(error.response?.data?.detail || t('admin.redeem.failedToGenerate'))
    console.error('Error generating codes:', error)
  } finally {
    generating.value = false
  }
}

const handleExportCodes = async () => {
  try {
    const blob = await withStepUp(() => adminAPI.redeem.exportCodes(buildRedeemQueryFilters()))
    if (!blob) return

    // Create download link
    const url = window.URL.createObjectURL(blob)
    const link = document.createElement('a')
    link.href = url
    link.download = `redeem-codes-${new Date().toISOString().split('T')[0]}.csv`
    document.body.appendChild(link)
    link.click()
    document.body.removeChild(link)
    window.URL.revokeObjectURL(url)

    appStore.showSuccess(t('admin.redeem.codesExported'))
  } catch (error: any) {
    appStore.showError(error.response?.data?.detail || t('admin.redeem.failedToExport'))
    console.error('Error exporting codes:', error)
  }
}

const handleDelete = (code: RedeemCode) => {
  deletingCode.value = code
  showDeleteDialog.value = true
}

const confirmDelete = async () => {
  if (!deletingCode.value) return
  const code = deletingCode.value

  try {
    const deleted = await withStepUp(() => adminAPI.redeem.delete(code.id))
    if (!deleted) return
    invalidateViewCache('admin:redeem')
    appStore.showSuccess(t('admin.redeem.codeDeleted'))
    showDeleteDialog.value = false
    deletingCode.value = null
    loadCodes()
  } catch (error: any) {
    appStore.showError(error.response?.data?.detail || t('admin.redeem.failedToDelete'))
    console.error('Error deleting code:', error)
  }
}

const confirmDeleteUnused = async () => {
  try {
    // Get all unused codes and delete them
    const unusedCodes = await fetchPaginatedItems(
      (page, size) => adminAPI.redeem.list(page, size, { status: 'unused' }), 1000, 1000
    )
    const unusedCodeIds = unusedCodes.map((code) => code.id)

    if (unusedCodeIds.length === 0) {
      appStore.showInfo(t('admin.redeem.noUnusedCodes'))
      showDeleteUnusedDialog.value = false
      return
    }

    const result = await withStepUp(() => adminAPI.redeem.batchDelete(unusedCodeIds))
    if (!result) return
    invalidateViewCache('admin:redeem')
    appStore.showSuccess(t('admin.redeem.codesDeleted', { count: result.deleted }))
    showDeleteUnusedDialog.value = false
    loadCodes()
  } catch (error: any) {
    appStore.showError(error.response?.data?.detail || t('admin.redeem.failedToDeleteUnused'))
    console.error('Error deleting unused codes:', error)
  }
}

const handleBatchUpdate = async () => {
  const ids = Array.from(selectedCodeIds.value)
  if (ids.length === 0) {
    appStore.showInfo(t('admin.redeem.selectCodesFirst'))
    return
  }

  const hasSelectedFields =
    batchUpdateForm.update_status ||
    batchUpdateForm.update_expires_at ||
    batchUpdateForm.update_notes ||
    batchUpdateForm.update_group_id
  if (!hasSelectedFields) {
    appStore.showError(t('admin.redeem.noBatchFieldsSelected'))
    return
  }

  const fields = buildBatchUpdateFields()
  if (!fields) {
    return
  }

  batchUpdating.value = true
  try {
    const result = await withStepUp(() => adminAPI.redeem.batchUpdate(ids, fields))
    if (!result) return
    invalidateViewCache('admin:redeem')
    appStore.showSuccess(t('admin.redeem.batchUpdateSuccess', { count: result.updated }))
    // Submitted successfully: clear the draft instead of keeping it for the next open.
    batchUpdateDraft.markSubmitted()
    showBatchUpdateDialog.value = false
    clearSelectedCodes()
    loadCodes()
  } catch (error: any) {
    appStore.showError(error.response?.data?.detail || t('admin.redeem.failedToBatchUpdate'))
    console.error('Error batch updating codes:', error)
  } finally {
    batchUpdating.value = false
  }
}

// 加载订阅类型分组
const loadSubscriptionGroups = async () => {
  try {
    const groups = await adminAPI.groups.getAll()
    subscriptionGroups.value = groups
  } catch (error) {
    console.error('Error loading subscription groups:', error)
  }
}

const cachedInitialCodes = getViewCache<AdminRedeemInitCache>(REDEEM_CACHE_KEY)
if (
  cachedInitialCodes &&
  cachedInitialCodes.pageSize === pagination.page_size &&
  cachedInitialCodes.sortBy === sortState.sort_by &&
  cachedInitialCodes.sortOrder === sortState.sort_order
) {
  codes.value = cachedInitialCodes.items
  pagination.total = cachedInitialCodes.total
  pagination.pages = cachedInitialCodes.pages
  hasLoadedOnce.value = true
}

onMounted(() => {
  void fetchCodes(hasLoadedOnce.value)
  loadSubscriptionGroups()
})

onUnmounted(() => {
  clearTimeout(searchTimeout)
  clearCopiedAllTimer()
  if (resultUnlockTimer) clearTimeout(resultUnlockTimer)
  abortController?.abort()
})
</script>

<style scoped>
/* Compact, zero-overflow desktop table density for /admin/redeem at 1440px & 1920px. */
@layer components {
  @media (min-width: 768px) {
    .admin-redeem-workbench :deep([data-data-table] thead > tr > th) {
      padding-inline: 0.5rem !important;
      font-size: 0.75rem !important;
    }
    .admin-redeem-workbench :deep([data-data-table] tbody > tr > td) {
      padding-inline: 0.5rem !important;
      padding-block: 0.625rem !important;
    }
    .admin-redeem-workbench :deep([data-data-table] tr > :first-child) {
      padding-inline-start: 0.75rem !important;
      padding-inline-end: 0 !important;
    }
    .admin-redeem-workbench :deep([data-data-table] tr > :last-child) {
      padding-inline-end: 0.75rem !important;
    }
  }
  @media (min-width: 1536px) {
    .admin-redeem-workbench :deep([data-data-table] thead > tr > th) {
      padding-inline: 0.75rem !important;
      font-size: 0.8125rem !important;
    }
    .admin-redeem-workbench :deep([data-data-table] tbody > tr > td) {
      padding-inline: 0.75rem !important;
      padding-block: 0.75rem !important;
    }
    .admin-redeem-workbench :deep([data-data-table] tr > :first-child) {
      padding-inline-start: 1rem !important;
      padding-inline-end: 0 !important;
    }
    .admin-redeem-workbench :deep([data-data-table] tr > :last-child) {
      padding-inline-end: 1rem !important;
    }
  }
}
</style>
