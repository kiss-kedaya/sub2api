<template>
  <div class="space-y-4" data-testid="admin-panel-self-operated">
    <div class="surface-card overflow-hidden">
      <div class="space-y-4 border-b border-default p-4 sm:p-5">
        <div class="flex flex-wrap items-center justify-between gap-3">
          <div class="flex flex-wrap items-center gap-2">
            <UButton
              size="sm"
              :color="activeSubtab === 'groups' ? 'primary' : 'neutral'"
              :variant="activeSubtab === 'groups' ? 'solid' : 'outline'"
              icon="i-kubai-layers"
              :label="t('admin.subsites.selfOperated.subtabs.groups')"
              data-testid="admin-self-operated-subtab-groups"
              @click="switchSubtab('groups')"
            />
            <UButton
              size="sm"
              :color="activeSubtab === 'accounts' ? 'primary' : 'neutral'"
              :variant="activeSubtab === 'accounts' ? 'solid' : 'outline'"
              icon="i-kubai-server"
              :label="t('admin.subsites.selfOperated.subtabs.accounts')"
              data-testid="admin-self-operated-subtab-accounts"
              @click="switchSubtab('accounts')"
            />
            <HelpTooltip
              trigger="auto"
              side="bottom"
              :content="t('admin.subsites.selfOperated.description')"
              width-class="w-72"
            />
          </div>
        </div>

        <div class="flex flex-col gap-3 sm:flex-row sm:flex-wrap sm:items-center">
          <UInput
            v-model="filters.subsiteIdInput"
            type="number"
            min="1"
            class="w-full sm:w-36"
            :placeholder="t('admin.subsites.selfOperated.filters.subsiteIdPlaceholder')"
            data-testid="admin-self-operated-subsite-filter"
            @update:model-value="handleFilterDebounce"
          />
          <SearchInput
            v-model="filters.search"
            class="min-w-0 flex-1"
            :placeholder="t('admin.subsites.selfOperated.filters.searchPlaceholder')"
            data-testid="admin-self-operated-search"
            @update:model-value="handleFilterDebounce"
            @submit="handleImmediateFilter"
          />
          <div class="w-full sm:w-40">
            <Select
              v-model="filters.platform"
              :options="platformOptions"
              :searchable="false"
              @update:model-value="handleImmediateFilter"
            />
          </div>
          <div v-if="activeSubtab === 'accounts'" class="w-full sm:w-40">
            <Select
              v-model="filters.type"
              :options="accountTypeOptions"
              :searchable="false"
              @update:model-value="handleImmediateFilter"
            />
          </div>
          <div class="w-full sm:w-36">
            <Select
              v-model="filters.status"
              :options="statusOptions"
              :searchable="false"
              @update:model-value="handleImmediateFilter"
            />
          </div>
        </div>
      </div>

      <!-- Groups Table -->
      <div v-if="activeSubtab === 'groups'" class="max-md:p-3">
        <DataTable
          :columns="groupColumns"
          :data="groups"
          :loading="groupsLoading"
          row-key="id"
        >
          <template #cell-subsite="{ row }">
            <div class="text-xs">
              <div class="font-medium text-highlighted">{{ row.subsite_name || `#${row.subsite_id}` }}</div>
              <div class="text-muted tabular-nums">#{{ row.subsite_id }}</div>
            </div>
          </template>

          <template #cell-name="{ row }">
            <div class="min-w-0 whitespace-normal break-words">
              <div class="font-medium text-highlighted">{{ row.name }}</div>
              <p v-if="row.description" class="mt-0.5 text-xs text-muted">{{ row.description }}</p>
            </div>
          </template>

          <template #cell-platform="{ row }">
            <PlatformTypeBadge :platform="toGroupPlatform(row.platform)" />
          </template>

          <template #cell-funding_mode="{ row }">
            <UBadge
              :color="row.self_operated_funding_mode === 'bonus_only' ? 'success' : 'primary'"
              variant="subtle"
              size="sm"
            >
              {{ fundingModeLabel(row.self_operated_funding_mode) }}
            </UBadge>
          </template>

          <template #cell-rate="{ row }">
            <span class="font-medium tabular-nums">{{ formatSubsiteRate(row.rate_multiplier) }}</span>
          </template>

          <template #cell-accounts="{ row }">
            <span class="text-xs tabular-nums text-muted">
              {{ row.active_account_count ?? 0 }} / {{ row.account_count ?? 0 }}
            </span>
          </template>

          <template #cell-status="{ row }">
            <UBadge :color="row.status === 'active' ? 'success' : 'error'" variant="subtle" size="sm">
              {{ row.status === 'active' ? t('subsiteAdmin.selfOperated.groups.statusActive') : t('subsiteAdmin.selfOperated.groups.statusDisabled') }}
            </UBadge>
          </template>

          <template #cell-actions="{ row }">
            <div class="flex items-center justify-end gap-1">
              <UButton
                size="xs"
                :color="row.status === 'active' ? 'error' : 'success'"
                variant="subtle"
                :label="row.status === 'active' ? t('admin.subsites.selfOperated.actions.disable') : t('admin.subsites.selfOperated.actions.enable')"
                :data-testid="`admin-toggle-self-operated-group-${row.id}`"
                @click="openGroupStatusDialog(row)"
              />
            </div>
          </template>

          <template #empty>
            <EmptyState icon="i-kubai-layers" :title="t('admin.subsites.selfOperated.groups.empty')" />
          </template>
        </DataTable>
      </div>

      <!-- Accounts Table -->
      <div v-else class="max-md:p-3">
        <DataTable
          :columns="accountColumns"
          :data="accounts"
          :loading="accountsLoading"
          row-key="id"
        >
          <template #cell-subsite="{ row }">
            <div class="text-xs">
              <div class="font-medium text-highlighted">{{ row.subsite_name || `#${row.subsite_id}` }}</div>
              <div class="text-muted tabular-nums">#{{ row.subsite_id }}</div>
            </div>
          </template>

          <template #cell-name="{ row }">
            <div class="min-w-0 whitespace-normal break-words">
              <div class="font-medium text-highlighted">{{ row.name }}</div>
              <p v-if="row.error_message" class="mt-0.5 text-xs text-error">{{ row.error_message }}</p>
            </div>
          </template>

          <template #cell-platform="{ row }">
            <PlatformTypeBadge :platform="toGroupPlatform(row.platform)" />
          </template>

          <template #cell-type="{ row }">
            <UBadge color="neutral" variant="outline" size="xs">
              {{ accountTypeLabel(row.type) }}
            </UBadge>
          </template>

          <template #cell-concurrency="{ row }">
            <span class="text-xs tabular-nums text-highlighted">
              {{ row.concurrency ?? 0 }} / P{{ row.priority ?? 0 }}
            </span>
          </template>

          <template #cell-schedulable="{ row }">
            <UBadge :color="row.schedulable ? 'success' : 'neutral'" variant="subtle" size="xs">
              {{ row.schedulable ? t('admin.subsites.selfOperated.accounts.schedulableOn') : t('admin.subsites.selfOperated.accounts.schedulableOff') }}
            </UBadge>
          </template>

          <template #cell-status="{ row }">
            <UBadge :color="row.status === 'active' ? 'success' : 'error'" variant="subtle" size="sm">
              {{ row.status === 'active' ? t('subsiteAdmin.selfOperated.accounts.statusActive') : t('subsiteAdmin.selfOperated.accounts.statusDisabled') }}
            </UBadge>
          </template>

          <template #cell-actions="{ row }">
            <div class="flex items-center justify-end gap-1">
              <UButton
                size="xs"
                :color="row.status === 'active' ? 'error' : 'success'"
                variant="subtle"
                :label="row.status === 'active' ? t('admin.subsites.selfOperated.actions.disable') : t('admin.subsites.selfOperated.actions.enable')"
                :data-testid="`admin-toggle-self-operated-account-${row.id}`"
                @click="openAccountStatusDialog(row)"
              />
            </div>
          </template>

          <template #empty>
            <EmptyState icon="i-kubai-server" :title="t('admin.subsites.selfOperated.accounts.empty')" />
          </template>
        </DataTable>
      </div>

      <Pagination
        v-if="currentTotal > 0"
        :page="pagination.page"
        :total="currentTotal"
        :page-size="pagination.page_size"
        @update:page="handlePageChange"
        @update:pageSize="handlePageSizeChange"
      />
    </div>

    <!-- Status Action Dialog -->
    <BaseDialog
      :show="Boolean(statusDialogTarget)"
      width="normal"
      :title="statusDialogTitle"
      @close="statusDialogTarget = null"
    >
      <form v-if="statusDialogTarget" id="admin-self-operated-status-form" class="space-y-4" @submit.prevent="submitStatusChange">
        <UFormField :label="t('admin.subsites.selfOperated.statusDialog.reasonLabel')">
          <UTextarea
            v-model.trim="statusDialogReason"
            :rows="3"
            class="w-full"
            maxlength="300"
            :placeholder="t('admin.subsites.selfOperated.statusDialog.reasonPlaceholder')"
            data-testid="admin-self-operated-status-reason"
          />
        </UFormField>
      </form>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="statusDialogTarget = null" />
          <UButton
            v-if="statusDialogTarget"
            type="submit"
            form="admin-self-operated-status-form"
            :color="statusDialogTarget.nextStatus === 'disabled' ? 'error' : 'primary'"
            :loading="updatingStatus"
            :label="statusDialogTarget.nextStatus === 'disabled'
              ? t('admin.subsites.selfOperated.statusDialog.confirmDisable')
              : t('admin.subsites.selfOperated.statusDialog.confirmEnable')"
            data-testid="admin-self-operated-status-submit"
          />
        </div>
      </template>
    </BaseDialog>
  </div>
</template>

<script setup lang="ts">
import { computed, onUnmounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import DataTable from '@/components/common/DataTable.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import Pagination from '@/components/common/Pagination.vue'
import PlatformTypeBadge from '@/components/common/PlatformTypeBadge.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import Select from '@/components/common/Select.vue'
import type { Column } from '@/components/common/types'
import { CONCRETE_PLATFORM_OPTIONS } from '@/constants/platforms'
import { useAppStore } from '@/stores'
import { isStepUpCancelled } from '@/utils/stepUpErrors'
import { extractSubsiteErrorMessage, formatSubsiteRate, toGroupPlatform } from '@/utils/subsiteFormat'
import {
  subsitesAPI,
  type AdminSelfOperatedAccount,
  type AdminSelfOperatedGroup,
} from '@/api/admin/subsites'

const { t } = useI18n()
const appStore = useAppStore()

const activeSubtab = ref<'groups' | 'accounts'>('groups')
const groupsLoaded = ref(false)
const accountsLoaded = ref(false)
const groupsLoading = ref(false)
const accountsLoading = ref(false)
const updatingStatus = ref(false)

const groups = ref<AdminSelfOperatedGroup[]>([])
const groupsTotal = ref(0)
const accounts = ref<AdminSelfOperatedAccount[]>([])
const accountsTotal = ref(0)

const filters = reactive({
  subsiteIdInput: '',
  search: '',
  platform: '',
  type: '',
  status: '',
})
const pagination = reactive({
  page: 1,
  page_size: 20,
})
let debounceTimer: ReturnType<typeof setTimeout> | null = null

const statusDialogTarget = ref<{
  kind: 'group' | 'account'
  id: number
  name: string
  nextStatus: 'active' | 'disabled'
} | null>(null)
const statusDialogReason = ref('')

const currentTotal = computed(() =>
  activeSubtab.value === 'groups' ? groupsTotal.value : accountsTotal.value
)

const statusDialogTitle = computed(() => {
  if (!statusDialogTarget.value) return ''
  const actionLabel = statusDialogTarget.value.nextStatus === 'disabled'
    ? t('admin.subsites.selfOperated.actions.disable')
    : t('admin.subsites.selfOperated.actions.enable')
  return statusDialogTarget.value.kind === 'group'
    ? t('admin.subsites.selfOperated.statusDialog.groupTitle', { action: actionLabel, name: statusDialogTarget.value.name })
    : t('admin.subsites.selfOperated.statusDialog.accountTitle', { action: actionLabel, name: statusDialogTarget.value.name })
})

const platformOptions = computed(() => [
  { value: '', label: t('admin.subsites.selfOperated.filters.allPlatforms') },
  ...CONCRETE_PLATFORM_OPTIONS.map((opt) => ({ value: opt.value, label: opt.label })),
])

const ACCOUNT_TYPES = ['apikey', 'upstream', 'oauth', 'setup-token', 'cloudflare', 'bedrock', 'service_account']
const accountTypeOptions = computed(() => [
  { value: '', label: t('admin.subsites.selfOperated.filters.allTypes') },
  ...ACCOUNT_TYPES.map((typeKey) => ({ value: typeKey, label: accountTypeLabel(typeKey) })),
])

const statusOptions = computed(() => [
  { value: '', label: t('admin.subsites.selfOperated.filters.allStatuses') },
  { value: 'active', label: t('subsiteAdmin.selfOperated.groups.statusActive') },
  { value: 'disabled', label: t('subsiteAdmin.selfOperated.groups.statusDisabled') },
])

const groupColumns = computed<Column[]>(() => [
  { key: 'subsite', label: t('admin.subsites.selfOperated.groups.columns.subsite') },
  { key: 'name', label: t('admin.subsites.selfOperated.groups.columns.name') },
  { key: 'platform', label: t('admin.subsites.selfOperated.groups.columns.platform') },
  { key: 'funding_mode', label: t('admin.subsites.selfOperated.groups.columns.fundingMode') },
  { key: 'rate', label: t('admin.subsites.selfOperated.groups.columns.rate') },
  { key: 'accounts', label: t('admin.subsites.selfOperated.groups.columns.accounts') },
  { key: 'status', label: t('admin.subsites.selfOperated.groups.columns.status') },
  { key: 'actions', label: t('admin.subsites.selfOperated.groups.columns.actions'), class: 'text-right' },
])

const accountColumns = computed<Column[]>(() => [
  { key: 'subsite', label: t('admin.subsites.selfOperated.accounts.columns.subsite') },
  { key: 'name', label: t('admin.subsites.selfOperated.accounts.columns.name') },
  { key: 'platform', label: t('admin.subsites.selfOperated.accounts.columns.platform') },
  { key: 'type', label: t('admin.subsites.selfOperated.accounts.columns.type') },
  { key: 'concurrency', label: t('admin.subsites.selfOperated.accounts.columns.concurrency') },
  { key: 'schedulable', label: t('admin.subsites.selfOperated.accounts.columns.schedulable') },
  { key: 'status', label: t('admin.subsites.selfOperated.accounts.columns.status') },
  { key: 'actions', label: t('admin.subsites.selfOperated.accounts.columns.actions'), class: 'text-right' },
])

function fundingModeLabel(mode: string): string {
  return mode === 'balance_only'
    ? t('admin.subsites.selfOperated.groups.fundingModes.balance_only')
    : t('admin.subsites.selfOperated.groups.fundingModes.bonus_only')
}

function accountTypeLabel(typeKey: string): string {
  const key = `subsiteAdmin.selfOperated.accounts.types.${typeKey}`
  const translated = t(key)
  return translated === key ? typeKey : translated
}

function parsedSubsiteId(): number | undefined {
  const trimmed = String(filters.subsiteIdInput ?? '').trim()
  if (!trimmed) return undefined
  const num = Number(trimmed)
  return Number.isInteger(num) && num > 0 ? num : undefined
}

let groupsLoadSeq = 0
let accountsLoadSeq = 0

async function loadGroups() {
  const seq = ++groupsLoadSeq
  groupsLoading.value = true
  try {
    const res = await subsitesAPI.listSelfOperatedGroups({
      page: pagination.page,
      page_size: pagination.page_size,
      subsite_id: parsedSubsiteId(),
      platform: filters.platform || undefined,
      status: filters.status || undefined,
      search: filters.search.trim() || undefined,
    })
    if (seq !== groupsLoadSeq) return
    groups.value = res.items ?? []
    groupsTotal.value = res.total ?? 0
    groupsLoaded.value = true
  } catch (error) {
    if (seq !== groupsLoadSeq) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    if (seq === groupsLoadSeq) {
      groupsLoading.value = false
    }
  }
}

async function loadAccounts() {
  const seq = ++accountsLoadSeq
  accountsLoading.value = true
  try {
    const res = await subsitesAPI.listSelfOperatedAccounts({
      page: pagination.page,
      page_size: pagination.page_size,
      subsite_id: parsedSubsiteId(),
      platform: filters.platform || undefined,
      type: filters.type || undefined,
      status: filters.status || undefined,
      search: filters.search.trim() || undefined,
    })
    if (seq !== accountsLoadSeq) return
    accounts.value = res.items ?? []
    accountsTotal.value = res.total ?? 0
    accountsLoaded.value = true
  } catch (error) {
    if (seq !== accountsLoadSeq) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    if (seq === accountsLoadSeq) {
      accountsLoading.value = false
    }
  }
}

async function switchSubtab(next: 'groups' | 'accounts') {
  activeSubtab.value = next
  pagination.page = 1
  if (next === 'groups') await loadGroups()
  else await loadAccounts()
}

async function applyQueryFilters(query: { subtab?: 'groups' | 'accounts'; search?: string }) {
  if (debounceTimer) {
    clearTimeout(debounceTimer)
    debounceTimer = null
  }
  if (query.subtab === 'groups' || query.subtab === 'accounts') {
    activeSubtab.value = query.subtab
  }
  if (typeof query.search === 'string') {
    filters.search = query.search.trim()
  }
  pagination.page = 1
  if (activeSubtab.value === 'accounts') {
    await loadAccounts()
  } else {
    await loadGroups()
  }
}

async function ensureLoaded() {
  if (activeSubtab.value === 'groups' && !groupsLoaded.value && !groupsLoading.value) await loadGroups()
  else if (activeSubtab.value === 'accounts' && !accountsLoaded.value && !accountsLoading.value) await loadAccounts()
}

async function refresh() {
  if (activeSubtab.value === 'groups') await loadGroups()
  else await loadAccounts()
}

function handleImmediateFilter() {
  if (debounceTimer) {
    clearTimeout(debounceTimer)
    debounceTimer = null
  }
  pagination.page = 1
  void refresh()
}

function handleFilterDebounce() {
  if (debounceTimer) clearTimeout(debounceTimer)
  debounceTimer = setTimeout(() => {
    pagination.page = 1
    void refresh()
  }, 250)
}

function handlePageChange(page: number) {
  pagination.page = page
  void refresh()
}

function handlePageSizeChange(pageSize: number) {
  pagination.page_size = pageSize
  pagination.page = 1
  void refresh()
}

function openGroupStatusDialog(group: AdminSelfOperatedGroup) {
  statusDialogReason.value = ''
  statusDialogTarget.value = {
    kind: 'group',
    id: group.id,
    name: group.name,
    nextStatus: group.status === 'active' ? 'disabled' : 'active',
  }
}

function openAccountStatusDialog(account: AdminSelfOperatedAccount) {
  statusDialogReason.value = ''
  statusDialogTarget.value = {
    kind: 'account',
    id: account.id,
    name: account.name,
    nextStatus: account.status === 'active' ? 'disabled' : 'active',
  }
}

async function submitStatusChange() {
  if (!statusDialogTarget.value) return
  const target = statusDialogTarget.value
  updatingStatus.value = true
  try {
    if (target.kind === 'group') {
      await subsitesAPI.updateSelfOperatedGroupStatus(target.id, {
        status: target.nextStatus,
        reason: statusDialogReason.value.trim() || undefined,
      })
    } else {
      await subsitesAPI.updateSelfOperatedAccountStatus(target.id, {
        status: target.nextStatus,
        reason: statusDialogReason.value.trim() || undefined,
      })
    }
    statusDialogTarget.value = null
    appStore.showSuccess(t('admin.subsites.selfOperated.statusDialog.success'))
    await refresh()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    updatingStatus.value = false
  }
}

onUnmounted(() => {
  groupsLoadSeq += 1
  accountsLoadSeq += 1
  if (debounceTimer) {
    clearTimeout(debounceTimer)
    debounceTimer = null
  }
})

defineExpose({
  ensureLoaded,
  refresh,
  applyQueryFilters,
})
</script>
