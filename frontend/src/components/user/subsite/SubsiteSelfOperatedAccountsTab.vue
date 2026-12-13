<template>
  <div class="surface-card overflow-hidden" data-testid="subsite-self-operated-accounts-tab">
    <div class="space-y-3.5 border-b border-default p-4 sm:space-y-4 sm:p-5">
      <div class="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
        <div>
          <h2 class="text-base font-semibold text-highlighted">
            {{ t('subsiteAdmin.selfOperated.accounts.title') }}
          </h2>
          <p class="mt-1 text-xs leading-5 text-muted">
            {{ t('subsiteAdmin.selfOperated.accounts.description') }}
          </p>
        </div>
        <UButton
          color="primary"
          icon="i-lucide-plus"
          class="w-full shrink-0 justify-center sm:w-auto"
          :disabled="readOnly"
          :label="t('subsiteAdmin.selfOperated.accounts.createButton')"
          data-testid="open-create-self-operated-account-btn"
          v-on="createAccountModal.prefetchHandlers"
          @click="openCreateAccountDialog"
        />
      </div>

      <AccountTableFilters
        v-model:search-query="filters.search"
        :filters="filters"
        :groups="normalizedGroups"
        :embedded="true"
        :hide-privacy-mode="true"
        disabled-status-value="disabled"
        :account-type-options="accountTypeFilterOptions"
        @update:filters="handleFiltersUpdate"
        @change="handleFiltersChange"
        @update:search-query="handleSearchInput"
      >
        <template #actions>
          <AccountBulkActionsBar
            v-if="!readOnly"
            :selected-ids="selectedIds"
            :total-results="total"
            :selecting-all="selectingAllResults"
            :all-results-selected="allResultsSelected"
            mode="subsite"
            :capabilities="adapter.tableCapabilities"
            :loading="batchRunning || batchProbingBilling"
            @edit-selected="openBatchEditDialog"
            @delete="requestAccountBatch('delete')"
            @enable="requestAccountBatch('enable')"
            @disable="requestAccountBatch('disable')"
            @toggle-schedulable="(val: boolean) => requestAccountBatch('set_schedulable', val)"
            @reset-status="requestAccountBatch('clear_error')"
            @probe-upstream-billing="handleBatchProbeUpstreamBilling"
            @test-models="openBatchTestModal"
            @clear="clearSelection"
            @select-page="selectCurrentPage"
            @select-all-results="selectAllMatchingResults"
          />
          <AccountTableActions
            :loading="loading"
            @refresh="() => loadAccounts()"
          >
            <template #after>
              <UButton
                :color="groupByUpstream ? 'primary' : 'neutral'"
                :variant="groupByUpstream ? 'soft' : 'outline'"
                icon="i-lucide-folder-tree"
                class="max-md:px-2"
                :title="t('admin.accounts.upstreamGrouping.toggleHint')"
                :aria-label="t('admin.accounts.upstreamGrouping.toggle')"
                :aria-pressed="groupByUpstream"
                data-test="account-upstream-group-toggle"
                @click="toggleGroupByUpstream"
              >
                <span class="hidden md:inline">{{ t('admin.accounts.upstreamGrouping.toggle') }}</span>
              </UButton>

              <UDropdownMenu
                v-model:open="showColumnsDropdown"
                :items="columnMenuItems"
                :content="{ align: 'end' }"
                :ui="{ content: 'w-52' }"
              >
                <UButton
                  color="neutral"
                  variant="outline"
                  icon="i-lucide-settings-2"
                  class="max-md:px-2"
                  :title="t('admin.accounts.viewColumns')"
                  :aria-label="t('admin.accounts.viewColumns')"
                  data-test="account-columns-menu"
                >
                  <span class="hidden md:inline">{{ t('admin.accounts.viewColumns') }}</span>
                </UButton>
              </UDropdownMenu>
            </template>
          </AccountTableActions>
        </template>
      </AccountTableFilters>

      <div
        v-if="lastCreatedAccount && !readOnly"
        class="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-primary/30 bg-primary/5 px-3.5 py-2.5"
        data-testid="self-operated-account-post-create-banner"
      >
        <div class="flex min-w-0 items-center gap-2 text-xs text-highlighted">
          <UIcon name="i-lucide-check-circle-2" class="size-4 shrink-0 text-primary" />
          <span class="truncate">
            {{ t('subsiteAdmin.selfOperated.accounts.postCreateQuickActions', { name: lastCreatedAccount.name }) }}
          </span>
        </div>
        <div class="flex flex-wrap items-center gap-1.5">
          <UButton
            size="xs"
            color="primary"
            variant="soft"
            icon="i-lucide-play"
            :label="t('subsiteAdmin.selfOperated.accounts.testConnection')"
            data-testid="post-create-test-connection-btn"
            @click="openTestAccount(lastCreatedAccount)"
          />
          <UButton
            size="xs"
            color="neutral"
            variant="outline"
            icon="i-lucide-cpu"
            :label="t('subsiteAdmin.selfOperated.accounts.viewModels')"
            data-testid="post-create-view-models-btn"
            @click="openModelsModal(lastCreatedAccount)"
          />
          <UButton
            size="xs"
            color="neutral"
            variant="ghost"
            icon="i-lucide-x"
            square
            :aria-label="t('common.close')"
            @click="lastCreatedAccount = null"
          />
        </div>
      </div>
    </div>

    <div class="max-md:bg-elevated/35 max-md:p-3">
      <AccountTableSection
        :accounts="accounts"
        :columns="tableColumns"
        :hidden-columns="hiddenColumns"
        :loading="loading"
        :read-only="readOnly"
        :selectable="!readOnly"
        :selected-ids="selectedIds"
        :total="total"
        :group-by-upstream="groupByUpstream"
        :active-upstream-host-filter="filters.upstream_host"
        :server-side-sort="true"
        :default-sort-key="sortState.key"
        :default-sort-order="sortState.order"
        :sort-storage-key="adapter.sortStorageKey"
        mode="subsite"
        :capabilities="adapter.tableCapabilities"
        :groups-by-id="groupsById"
        :toggling-schedulable-id="togglingSchedulableId"
        :toggling-status-id="togglingStatusId"
        :probing-upstream-billing-ids="probingUpstreamBilling"
        :upstream-billing-now="upstreamBillingNow"
        :global-probe-enabled="true"
        :copyable-name-id="true"
        :empty-title="t('subsiteAdmin.selfOperated.accounts.empty')"
        :empty-action-text="readOnly ? undefined : t('subsiteAdmin.selfOperated.accounts.createButton')"
        @sort="handleSort"
        @toggle-select="toggleSelect"
        @toggle-select-rows="toggleSelectRows"
        @toggle-select-all-visible="toggleSelectAllVisible"
        @toggle-upstream-host-filter="handleToggleUpstreamHostFilter"
        @clear-upstream-host-filter="handleClearUpstreamHostFilter"
        @upstream-group-batch-action="handleUpstreamGroupBatchAction"
        @toggle-schedulable="handleToggleAccountSchedulable"
        @toggle-status="handleToggleAccountStatus"
        @probe-upstream-billing="(acc) => handleProbeUpstreamBilling(acc)"
        @override-rate-anomaly="openAnomalyOverrideDialog"
        @show-temp-unsched="openTempUnschedDialog"
        @open-detail="openDetailSlideover"
        @edit="openEditAccountDialog"
        @open-menu="openActionMenu"
        @copy-value="copyValue"
        @empty-action="openCreateAccountDialog"
      />
    </div>

    <div
      v-if="(!readOnly && selectedIds.length > 0) || total > 0"
      class="flex flex-wrap items-center justify-between gap-3 border-t border-default px-4 py-3 sm:px-5"
    >
      <AccountBulkActionsBar
        v-if="!readOnly && selectedIds.length > 0"
        placement="footer"
        :selected-ids="selectedIds"
        :total-results="total"
        :selecting-all="selectingAllResults"
        :all-results-selected="allResultsSelected"
        mode="subsite"
        :capabilities="adapter.tableCapabilities"
        @select-page="selectCurrentPage"
        @select-all-results="selectAllMatchingResults"
        @clear="clearSelection"
      />
      <div v-else />
      <Pagination
        v-if="total > 0"
        :page="page"
        :total="total"
        :page-size="pageSize"
        @update:page="handlePageChange"
        @update:page-size="handlePageSizeChange"
      />
    </div>

    <!-- Shared Row Menu -->
    <AccountActionMenu
      :show="menuOpen"
      :account="menuAccount"
      :anchor-rect="menuAnchorRect"
      mode="subsite"
      :capabilities="adapter.tableCapabilities"
      @close="closeActionMenu"
      @test="openTestAccount"
      @view-models="openModelsModal"
      @duplicate="handleDuplicateAccount"
      @recover-state="handleRecoverAccountState"
      @delete="(acc) => { pendingDeleteAccount = acc }"
    />

    <!-- Shared Account Detail Slideover -->
    <AccountDetailSlideover
      :open="detailOpen"
      :account="detailAccount"
      :groups="normalizedGroups"
      :now="upstreamBillingNow"
      :global-probe-enabled="true"
      mode="subsite"
      :capabilities="adapter.tableCapabilities"
      :read-only="readOnly"
      @close="detailOpen = false"
      @edit="(acc) => { detailOpen = false; openEditAccountDialog(acc) }"
      @test="openTestAccount"
      @view-models="openModelsModal"
      @probe-upstream-billing="(acc) => handleProbeUpstreamBilling(acc)"
      @show-temp-unsched="openTempUnschedDialog"
    />

    <!-- Lazy-Loaded Instant Modals -->
    <CreateAccountModal
      v-if="createModalOpen"
      :show="createModalOpen"
      :groups="normalizedGroups"
      :adapter="adapter"
      @close="createModalOpen = false"
      @created="handleAccountCreated"
      @created-and-test="handleAccountCreatedAndTest"
    />

    <EditAccountModal
      v-if="editModalOpen"
      :show="editModalOpen"
      :account="editingAccount"
      :groups="normalizedGroups"
      :adapter="adapter"
      :loading="editLoading"
      @close="closeEditModal"
      @updated="handleAccountUpdated"
    />

    <SubsiteAccountBatchEditModal
      v-if="batchEditModalOpen"
      :show="batchEditModalOpen"
      :account-ids="batchEditIds"
      :selected-platforms="batchEditPlatforms"
      :groups="normalizedGroups"
      :read-only="readOnly"
      @close="closeBatchEditDialog"
      @updated="handleBatchEditCompleted"
    />

    <AccountTestModal
      v-if="Boolean(testingAccount)"
      :show="Boolean(testingAccount)"
      :account="testingAccount"
      :fetch-models="subsiteAdminAPI.getSelfOperatedAccountModels"
      :build-test-url="subsiteAdminAPI.getSelfOperatedAccountTestUrl"
      :on-fix-account="handleFixTestedAccount"
      @close="testingAccount = null"
    />

    <AccountBatchTestModal
      v-if="batchTestModalOpen"
      :show="batchTestModalOpen"
      :accounts="batchTestAccounts"
      variant="batch"
      :fetch-models="subsiteAdminAPI.getSelfOperatedAccountModels"
      :build-test-url="subsiteAdminAPI.getSelfOperatedAccountTestUrl"
      :on-fix-account="handleFixTestedAccount"
      @close="batchTestModalOpen = false"
    />

    <SubsiteAccountModelsModal
      v-if="Boolean(modelsAccount)"
      :show="Boolean(modelsAccount)"
      :account="modelsAccount"
      :read-only="readOnly"
      @close="modelsAccount = null"
      @synced="() => loadAccounts()"
    />

    <!-- Confirmations -->
    <ConfirmDialog
      :show="Boolean(pendingDeleteAccount)"
      :title="t('common.delete')"
      :message="pendingDeleteAccount ? t('subsiteAdmin.selfOperated.accounts.deleteConfirm', { name: pendingDeleteAccount.name }) : ''"
      :confirm-text="t('common.delete')"
      :cancel-text="t('common.cancel')"
      danger
      @cancel="pendingDeleteAccount = null"
      @confirm="confirmDeleteAccount"
    />

    <ConfirmDialog
      :show="Boolean(pendingBatchConfirm)"
      :title="pendingBatchConfirm?.title ?? ''"
      :message="pendingBatchConfirm?.message ?? ''"
      :confirm-text="pendingBatchConfirm?.confirmText ?? t('common.confirm')"
      :cancel-text="t('common.cancel')"
      :danger="Boolean(pendingBatchConfirm?.danger)"
      @cancel="pendingBatchConfirm = null"
      @confirm="confirmBatchOperation"
    />

    <ConfirmDialog
      :show="Boolean(pendingAnomalyOverride)"
      :title="t('subsiteAdmin.selfOperated.accounts.rateSyncAnomalyConfirmTitle')"
      :message="pendingAnomalyOverride ? t('subsiteAdmin.selfOperated.accounts.rateSyncAnomalyConfirmMessage', {
        name: pendingAnomalyOverride.account.name,
        value: formatMultiplier(pendingAnomalyOverride.expectedRateMultiplier),
        reason: pendingAnomalyOverride.reason,
        current: formatMultiplier(pendingAnomalyOverride.currentRateMultiplier),
      }) : ''"
      :confirm-text="t('subsiteAdmin.selfOperated.accounts.rateSyncAnomalyOverrideButton')"
      :cancel-text="t('common.cancel')"
      danger
      @cancel="pendingAnomalyOverride = null"
      @confirm="confirmAnomalyRateOverride"
    />

    <ConfirmDialog
      :show="Boolean(pendingTempUnschedAccount)"
      :title="t('admin.accounts.tempUnschedulable.statusTitle')"
      :message="tempUnschedDialogMessage"
      :confirm-text="t('admin.accounts.recoverState')"
      :cancel-text="t('common.close')"
      @cancel="pendingTempUnschedAccount = null"
      @confirm="confirmRecoverTempUnsched"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import type { DropdownMenuItem } from '@nuxt/ui'
import AccountActionMenu from '@/components/admin/account/AccountActionMenu.vue'
import AccountBulkActionsBar from '@/components/admin/account/AccountBulkActionsBar.vue'
import AccountDetailSlideover from '@/components/admin/account/AccountDetailSlideover.vue'
import AccountTableActions from '@/components/admin/account/AccountTableActions.vue'
import AccountTableFilters from '@/components/admin/account/AccountTableFilters.vue'
import AccountTableSection from '@/components/admin/account/AccountTableSection.vue'
import {
  buildAccountTableColumns,
  SUBSITE_DEFAULT_HIDDEN_ACCOUNT_COLUMNS,
} from '@/components/admin/account/accountCapabilities'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import Pagination from '@/components/common/Pagination.vue'
import type { SelectOption } from '@/components/common/Select.vue'
import { defineAsyncModal, useIdleModalPrewarm } from '@/composables/useAsyncModal'
import { useClipboard } from '@/composables/useClipboard'
import { useAppStore } from '@/stores'
import type { Account, AccountListItem, Group } from '@/types'
import type { BatchTestAccount } from '@/utils/accountModelTest'
import { formatDateTime } from '@/utils/format'
import { formatMultiplier } from '@/utils/formatters'
import { fetchPaginatedItems } from '@/utils/paginatedItems'
import { isStepUpCancelled } from '@/utils/stepUpErrors'
import { notifySubsiteBatchResult } from '@/utils/subsiteBatchFeedback'
import { extractSubsiteErrorMessage } from '@/utils/subsiteFormat'
import {
  subsiteAdminAPI,
  type SubsiteBatchResult,
  type SubsiteSelfOperatedAccount,
  type SubsiteSelfOperatedAccountBatchAction,
  type SubsiteSelfOperatedAccountType,
  type SubsiteSelfOperatedGroup,
} from '@/api/subsiteAdmin'
import {
  buildSubsiteAccountListQuery,
  createSubsiteAccountsAdapter,
  normalizeSubsiteAccountToAccount,
  normalizeSubsiteGroupToGroup,
} from './subsiteAccountsAdapter'

type AccountRow = Account | AccountListItem

const props = withDefaults(
  defineProps<{
    readOnly?: boolean
    groups?: SubsiteSelfOperatedGroup[]
    groupsTotal?: number
  }>(),
  {
    readOnly: false,
    groups: () => [],
    groupsTotal: 0,
  },
)

const emit = defineEmits<{
  'accounts-mutated': []
}>()

const { t } = useI18n()
const appStore = useAppStore()
const { copyToClipboard } = useClipboard()
const adapter = createSubsiteAccountsAdapter(t)

// Async modals for instant frame-0 open + hover/idle chunk prewarm
const createAccountModal = defineAsyncModal(
  () => import('@/components/account/CreateAccountModal.vue'),
  {
    name: 'CreateAccountModal',
    titleKey: 'admin.accounts.createAccount',
    width: 'extra-wide',
  },
)
const editAccountModal = defineAsyncModal(
  () => import('@/components/account/EditAccountModal.vue'),
  {
    name: 'EditAccountModal',
    titleKey: 'admin.accounts.editAccount',
    width: 'extra-wide',
    shellTestId: 'edit-account-shell',
  },
)
const batchEditModal = defineAsyncModal(
  () => import('./SubsiteAccountBatchEditModal.vue'),
  {
    name: 'SubsiteAccountBatchEditModal',
    titleKey: 'admin.accounts.bulkActions.edit',
    width: 'normal',
  },
)
const accountTestModal = defineAsyncModal(
  () => import('@/components/admin/account/AccountTestModal.vue'),
  {
    name: 'AccountTestModal',
    titleKey: 'admin.accounts.testConnection',
    width: 'wide',
  },
)
const accountBatchTestModal = defineAsyncModal(
  () => import('@/components/admin/account/AccountBatchTestModal.vue'),
  {
    name: 'AccountBatchTestModal',
    titleKey: 'admin.accounts.bulkActions.testModels',
    width: 'extra-wide',
  },
)
const accountModelsModal = defineAsyncModal(
  () => import('./SubsiteAccountModelsModal.vue'),
  {
    name: 'SubsiteAccountModelsModal',
    titleKey: 'admin.accounts.viewModels',
    width: 'wide',
  },
)

const CreateAccountModal = createAccountModal.component
const EditAccountModal = editAccountModal.component
const SubsiteAccountBatchEditModal = batchEditModal.component
const AccountTestModal = accountTestModal.component
const AccountBatchTestModal = accountBatchTestModal.component
const SubsiteAccountModelsModal = accountModelsModal.component

const idlePrewarm = useIdleModalPrewarm([createAccountModal, editAccountModal, batchEditModal])

// Table & query state
const loaded = ref(false)
const loading = ref(false)
const accounts = ref<Account[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = ref(20)
const filters = reactive({
  platform: '',
  type: '',
  status: '',
  group: '',
  search: '',
  upstream_host: '',
  has_upstream_balance: false,
})
const sortState = reactive<{ key: string; order: 'asc' | 'desc' }>({
  key: 'name',
  order: 'asc',
})

// Subsite groups pool (all self-operated groups for filter, badges, and GroupSelector)
const allSubsiteGroups = ref<SubsiteSelfOperatedGroup[]>([])
const groupsLoaded = ref(false)

const effectiveGroups = computed<SubsiteSelfOperatedGroup[]>(() =>
  groupsLoaded.value ? allSubsiteGroups.value : props.groups,
)
const normalizedGroups = computed<(Group & { account_count?: number })[]>(() =>
  effectiveGroups.value.map(normalizeSubsiteGroupToGroup),
)
const groupsById = computed(() => {
  const map = new Map<
    number,
    Pick<Group, 'id' | 'name' | 'platform' | 'subscription_type' | 'rate_multiplier'>
  >()
  for (const g of normalizedGroups.value) {
    map.set(g.id, g)
  }
  return map
})

async function loadSubsiteGroupsPool() {
  if (typeof subsiteAdminAPI.listSelfOperatedGroups !== 'function') return
  try {
    const items = await fetchPaginatedItems(
      (p, ps) => subsiteAdminAPI.listSelfOperatedGroups({ page: p, page_size: ps }),
      200,
      1000,
    )
    allSubsiteGroups.value = items
    groupsLoaded.value = true
  } catch {
    // Keep provisional props.groups until an unfiltered fetch succeeds.
  }
}

// Column visibility & upstream grouping persistence
function loadHiddenColumnsFromStorage(): Set<string> {
  const fallback = new Set<string>(SUBSITE_DEFAULT_HIDDEN_ACCOUNT_COLUMNS)
  if (typeof window === 'undefined' || !adapter.hiddenColumnsStorageKey) return fallback
  try {
    const raw = window.localStorage.getItem(adapter.hiddenColumnsStorageKey)
    if (!raw) return fallback
    const parsed = JSON.parse(raw)
    if (Array.isArray(parsed)) {
      return new Set(parsed.filter((v): v is string => typeof v === 'string'))
    }
  } catch {
    // Ignore storage read errors
  }
  return fallback
}

function loadGroupByUpstreamFromStorage(): boolean {
  if (typeof window === 'undefined' || !adapter.upstreamGroupingStorageKey) return false
  try {
    return window.localStorage.getItem(adapter.upstreamGroupingStorageKey) === '1'
  } catch {
    return false
  }
}

const hiddenColumns = reactive<Set<string>>(loadHiddenColumnsFromStorage())
const groupByUpstream = ref<boolean>(loadGroupByUpstreamFromStorage())
const showColumnsDropdown = ref(false)

function persistHiddenColumns() {
  if (typeof window === 'undefined' || !adapter.hiddenColumnsStorageKey) return
  try {
    window.localStorage.setItem(adapter.hiddenColumnsStorageKey, JSON.stringify([...hiddenColumns]))
  } catch {
    // Ignore storage write errors
  }
}

function toggleColumn(key: string) {
  if (hiddenColumns.has(key)) hiddenColumns.delete(key)
  else hiddenColumns.add(key)
  persistHiddenColumns()
}

function toggleGroupByUpstream() {
  groupByUpstream.value = !groupByUpstream.value
  if (typeof window !== 'undefined' && adapter.upstreamGroupingStorageKey) {
    try {
      window.localStorage.setItem(adapter.upstreamGroupingStorageKey, groupByUpstream.value ? '1' : '0')
    } catch {
      // Ignore storage write errors
    }
  }
}

const tableColumns = computed(() =>
  buildAccountTableColumns(t, {
    mode: 'subsite',
    capabilities: adapter.tableCapabilities,
    showGroups: true,
    selectable: !props.readOnly,
  }),
)

const toggleableColumns = computed(() =>
  tableColumns.value.filter(
    (col) => col.key !== 'select' && col.key !== 'name' && col.key !== 'actions',
  ),
)

const keepMenuOpen = (e: Event) => e.preventDefault()

const columnMenuItems = computed<DropdownMenuItem[]>(() =>
  toggleableColumns.value.map((col) => ({
    type: 'checkbox' as const,
    label: col.label,
    checked: !hiddenColumns.has(col.key),
    onUpdateChecked: () => toggleColumn(col.key),
    onSelect: keepMenuOpen,
  })),
)

const SUBSITE_ACCOUNT_TYPES: SubsiteSelfOperatedAccountType[] = [
  'apikey',
  'upstream',
  'oauth',
  'setup-token',
  'cloudflare',
  'bedrock',
  'service_account',
]

function accountTypeLabel(typeKey: string): string {
  const key = `subsiteAdmin.selfOperated.accounts.types.${typeKey}`
  const translated = t(key)
  return translated === key ? typeKey : translated
}

const accountTypeFilterOptions = computed<SelectOption[]>(() => [
  { value: '', label: t('admin.accounts.allTypes'), icon: 'i-lucide-layers' },
  ...SUBSITE_ACCOUNT_TYPES.map((typeKey) => ({
    value: typeKey,
    label: accountTypeLabel(typeKey),
  })),
])

// Selection state
const SUBSITE_ACCOUNT_BATCH_CHUNK_SIZE = 100
const selectedIds = ref<number[]>([])
const selectingAllResults = ref(false)
let selectAllSeq = 0
const allResultsSelected = computed(
  () => total.value > 0 && selectedIds.value.length >= total.value,
)

function invalidateSelectAll() {
  selectAllSeq++
  selectingAllResults.value = false
}

const selectedAccountPlatforms = computed<string[]>(() => {
  const byId = new Map(accounts.value.map((a) => [a.id, a.platform]))
  return selectedIds.value
    .map((id) => byId.get(id))
    .filter((p): p is Account['platform'] => typeof p === 'string' && p.length > 0)
})

function toggleSelect(id: number) {
  if (props.readOnly) return
  if (selectedIds.value.includes(id)) {
    selectedIds.value = selectedIds.value.filter((item) => item !== id)
  } else {
    selectedIds.value = [...selectedIds.value, id]
  }
}

function toggleSelectRows(rows: AccountRow[]) {
  if (props.readOnly || rows.length === 0) return
  const rowIds = rows.map((r) => r.id)
  const selectedSet = new Set(selectedIds.value)
  const allRowSelected = rowIds.every((id) => selectedSet.has(id))
  if (allRowSelected) {
    const removeSet = new Set(rowIds)
    selectedIds.value = selectedIds.value.filter((id) => !removeSet.has(id))
  } else {
    const next = new Set(selectedIds.value)
    for (const id of rowIds) next.add(id)
    selectedIds.value = [...next]
  }
}

function toggleSelectAllVisible(checked: boolean) {
  if (props.readOnly) return
  const visibleIds = accounts.value.map((a) => a.id)
  if (checked) {
    const next = new Set(selectedIds.value)
    for (const id of visibleIds) next.add(id)
    selectedIds.value = [...next]
  } else {
    const removeSet = new Set(visibleIds)
    selectedIds.value = selectedIds.value.filter((id) => !removeSet.has(id))
  }
}

function selectCurrentPage() {
  toggleSelectAllVisible(true)
}

function clearSelection() {
  invalidateSelectAll()
  selectedIds.value = []
}

async function selectAllMatchingResults() {
  if (props.readOnly || selectingAllResults.value || !adapter.listAccounts) return
  const seq = ++selectAllSeq
  const querySnapshot = currentListFilters()
  selectingAllResults.value = true
  try {
    const allItems = await fetchPaginatedItems(
      async (p, ps) => {
        if (seq !== selectAllSeq) {
          return { items: [], total: 0, page: p, page_size: ps, pages: 0 }
        }
        const res = await adapter.listAccounts!(p, ps, querySnapshot)
        if (seq !== selectAllSeq) {
          return { items: [], total: 0, page: p, page_size: ps, pages: 0 }
        }
        return { items: res.items, total: res.total, page: p, page_size: ps, pages: Math.ceil(res.total / ps) }
      },
      100,
      1000,
    )
    if (seq !== selectAllSeq) return
    selectedIds.value = Array.from(new Set(allItems.map((item) => item.id)))
  } catch (error) {
    if (seq !== selectAllSeq) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    if (seq === selectAllSeq) {
      selectingAllResults.value = false
    }
  }
}

// Modals, menu, slideover & action state
const createModalOpen = ref(false)
const editModalOpen = ref(false)
const editLoading = ref(false)
const editingAccount = ref<Account | null>(null)
const batchEditModalOpen = ref(false)
const batchEditIds = ref<number[]>([])
const batchEditPlatforms = ref<string[]>([])
const testingAccount = ref<BatchTestAccount | null>(null)
const batchTestModalOpen = ref(false)
const batchTestAccounts = ref<BatchTestAccount[]>([])
const modelsAccount = ref<SubsiteSelfOperatedAccount | null>(null)
const lastCreatedAccount = ref<Account | null>(null)

const detailOpen = ref(false)
const detailAccount = ref<Account | null>(null)

const menuOpen = ref(false)
const menuAccount = ref<Account | null>(null)
const menuAnchorRect = ref<DOMRect | null>(null)

const togglingSchedulableId = ref<number | null>(null)
const togglingStatusId = ref<number | null>(null)
const batchRunning = ref(false)
const batchProbingBilling = ref(false)
const duplicatingAccountIds = reactive(new Set<number>())
const probingUpstreamBilling = reactive(new Set<number>())

const pendingDeleteAccount = ref<Account | null>(null)
const pendingTempUnschedAccount = ref<Account | null>(null)

interface PendingAccountBatchConfirm {
  ids: number[]
  action: SubsiteSelfOperatedAccountBatchAction
  schedulable?: boolean
  title: string
  message: string
  confirmText: string
  danger?: boolean
}
const pendingBatchConfirm = ref<PendingAccountBatchConfirm | null>(null)

interface PendingAnomalyOverride {
  account: Account
  expectedRateMultiplier: number
  reason: string
  currentRateMultiplier: number
}
const pendingAnomalyOverride = ref<PendingAnomalyOverride | null>(null)

// Upstream billing background polling state
const upstreamBillingNow = ref(Date.now())
const upstreamBillingRateETag = ref<string | null>(null)
const upstreamBillingRateRefreshing = ref(false)
let upstreamBillingEpoch = 0
let upstreamBillingAbortController: AbortController | null = null
let upstreamBillingTimer: ReturnType<typeof setInterval> | null = null
let accountsLoadSeq = 0
let editLoadSeq = 0
let searchTimer: ReturnType<typeof setTimeout> | null = null

function currentListFilters() {
  return {
    platform: filters.platform || undefined,
    type: filters.type || undefined,
    status: filters.status || undefined,
    group: filters.group || undefined,
    search: filters.search.trim() || undefined,
    upstream_host: filters.upstream_host || undefined,
    has_upstream_balance: filters.has_upstream_balance || undefined,
    sort_by: sortState.key || undefined,
    sort_order: sortState.order,
  }
}

function invalidateUpstreamBillingPolls(resetETag = false) {
  upstreamBillingEpoch++
  if (upstreamBillingAbortController) {
    upstreamBillingAbortController.abort()
    upstreamBillingAbortController = null
    upstreamBillingRateRefreshing.value = false
  }
  if (resetETag) {
    upstreamBillingRateETag.value = null
  }
}

async function loadAccounts() {
  invalidateUpstreamBillingPolls(true)
  const seq = ++accountsLoadSeq
  loading.value = true
  try {
    const res = await adapter.listAccounts!(page.value, pageSize.value, currentListFilters())
    if (seq !== accountsLoadSeq) return
    const items = (res.items ?? []) as Account[]
    accounts.value = items
    total.value = res.total ?? 0
    loaded.value = true
    if (detailAccount.value) {
      const refreshed = items.find((acc) => acc.id === detailAccount.value?.id)
      if (refreshed) detailAccount.value = refreshed
    }
  } catch (error) {
    if (seq !== accountsLoadSeq) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    if (seq === accountsLoadSeq) {
      loading.value = false
    }
  }
}

function handleFiltersUpdate(next: Record<string, any>) {
  invalidateSelectAll()
  filters.platform = typeof next.platform === 'string' ? next.platform : ''
  filters.type = typeof next.type === 'string' ? next.type : ''
  filters.status = typeof next.status === 'string' ? next.status : ''
  filters.group = typeof next.group === 'string' ? next.group : ''
  filters.upstream_host = typeof next.upstream_host === 'string' ? next.upstream_host : ''
}

function handleFiltersChange() {
  invalidateSelectAll()
  page.value = 1
  void loadAccounts()
}

function handleSearchInput(val: string) {
  invalidateSelectAll()
  filters.search = val
  if (searchTimer) clearTimeout(searchTimer)
  searchTimer = setTimeout(() => {
    page.value = 1
    void loadAccounts()
  }, 250)
}

function handleSort(key: string, order: 'asc' | 'desc') {
  sortState.key = key
  sortState.order = order
  page.value = 1
  void loadAccounts()
}

function handlePageChange(nextPage: number) {
  page.value = nextPage
  void loadAccounts()
}

function handlePageSizeChange(nextSize: number) {
  pageSize.value = nextSize
  page.value = 1
  void loadAccounts()
}

function handleToggleUpstreamHostFilter(hostKey: string) {
  invalidateSelectAll()
  filters.upstream_host = filters.upstream_host === hostKey ? '' : hostKey
  page.value = 1
  void loadAccounts()
}

function handleClearUpstreamHostFilter() {
  if (!filters.upstream_host) return
  invalidateSelectAll()
  filters.upstream_host = ''
  page.value = 1
  void loadAccounts()
}

function copyValue(value: string, message?: string) {
  if (!value) return
  void copyToClipboard(value, message || t('subsiteAdmin.copy.copied'))
}

// Create / Edit / Batch Edit flows
function openCreateAccountDialog() {
  if (props.readOnly) return
  createModalOpen.value = true
  if (!groupsLoaded.value) {
    void loadSubsiteGroupsPool()
  }
}

async function handleAccountCreated(account?: Account) {
  createModalOpen.value = false
  if (account) {
    lastCreatedAccount.value = account
  }
  emit('accounts-mutated')
  await loadAccounts()
}

async function handleAccountCreatedAndTest(account: Account) {
  createModalOpen.value = false
  lastCreatedAccount.value = account
  emit('accounts-mutated')
  await loadAccounts()
  openTestAccount(account)
}

function openEditAccountDialog(row: AccountRow) {
  if (props.readOnly) return
  editLoadSeq++
  editingAccount.value = row as Account
  editLoading.value = false
  editModalOpen.value = true
  if (!groupsLoaded.value) {
    void loadSubsiteGroupsPool()
  }
}

function closeEditModal() {
  editLoadSeq++
  editModalOpen.value = false
  editLoading.value = false
  editingAccount.value = null
}

async function handleAccountUpdated(updated: Account) {
  editModalOpen.value = false
  editingAccount.value = null
  if (detailAccount.value?.id === updated.id) {
    detailAccount.value = updated
  }
  emit('accounts-mutated')
  await loadAccounts()
}

function openBatchEditDialog() {
  if (props.readOnly || selectedIds.value.length === 0) return
  batchEditIds.value = [...selectedIds.value]
  batchEditPlatforms.value = [...selectedAccountPlatforms.value]
  batchEditModalOpen.value = true
  void loadSubsiteGroupsPool()
}

function closeBatchEditDialog() {
  batchEditModalOpen.value = false
  batchEditIds.value = []
  batchEditPlatforms.value = []
}

async function handleBatchEditCompleted(result: SubsiteBatchResult) {
  if (result.success_ids.length > 0) {
    const doneSet = new Set(result.success_ids)
    batchEditIds.value = batchEditIds.value.filter((id) => !doneSet.has(id))
    selectedIds.value = selectedIds.value.filter((id) => !doneSet.has(id))
    const byId = new Map(accounts.value.map((a) => [a.id, a.platform]))
    const remainingPlatforms = batchEditIds.value
      .map((id) => byId.get(id))
      .filter((p): p is Account['platform'] => typeof p === 'string' && p.length > 0)
    if (remainingPlatforms.length > 0 || batchEditIds.value.length === 0) {
      batchEditPlatforms.value = remainingPlatforms
    }
  }
  emit('accounts-mutated')
  await loadAccounts()
}

// Row menu, detail slideover, test, models, duplicate, status/schedulable toggles
function openDetailSlideover(row: AccountRow) {
  detailAccount.value = row as Account
  detailOpen.value = true
}

function openActionMenu(row: AccountRow, event: MouseEvent) {
  if (props.readOnly) return
  const target = event.currentTarget as HTMLElement | null
  menuAccount.value = row as Account
  menuAnchorRect.value = target ? target.getBoundingClientRect() : null
  menuOpen.value = true
}

function closeActionMenu() {
  menuOpen.value = false
}

function openTestAccount(account: AccountRow) {
  if (props.readOnly) return
  testingAccount.value = {
    id: account.id,
    name: account.name,
    platform: account.platform,
    type: account.type,
    status: account.status,
  }
}

function openBatchTestModal() {
  if (props.readOnly || selectedIds.value.length === 0) return
  const byId = new Map(accounts.value.map((a) => [a.id, a]))
  batchTestAccounts.value = selectedIds.value.map((id) => {
    const acc = byId.get(id)
    return acc
      ? { id: acc.id, name: acc.name, platform: acc.platform, type: acc.type, status: acc.status }
      : { id, name: `#${id}`, platform: '', type: '' }
  })
  batchTestModalOpen.value = true
}

function openModelsModal(account: AccountRow) {
  modelsAccount.value = account as unknown as SubsiteSelfOperatedAccount
}

async function handleFixTestedAccount(accountId: number) {
  testingAccount.value = null
  batchTestModalOpen.value = false
  if (props.readOnly) return
  const existing = accounts.value.find((a) => a.id === accountId)
  if (existing) {
    openEditAccountDialog(existing)
    return
  }
  const seq = ++editLoadSeq
  editingAccount.value = null
  editLoading.value = true
  editModalOpen.value = true
  try {
    const fetched = await adapter.getAccountById!(accountId)
    if (seq !== editLoadSeq) return
    editingAccount.value = fetched
  } catch (error) {
    if (seq !== editLoadSeq) return
    editModalOpen.value = false
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    if (seq === editLoadSeq) {
      editLoading.value = false
    }
  }
}

function patchAccountInPlace(updated: Account) {
  const idx = accounts.value.findIndex((acc) => acc.id === updated.id)
  if (idx !== -1) {
    const existing = accounts.value[idx]
    const merged: Account = {
      ...existing,
      ...updated,
      groups: updated.groups ?? existing.groups,
      group_ids: updated.group_ids ?? existing.group_ids,
    }
    accounts.value = [
      ...accounts.value.slice(0, idx),
      merged,
      ...accounts.value.slice(idx + 1),
    ]
  }
  if (detailAccount.value?.id === updated.id) {
    detailAccount.value = {
      ...detailAccount.value,
      ...updated,
      groups: updated.groups ?? detailAccount.value.groups,
      group_ids: updated.group_ids ?? detailAccount.value.group_ids,
    }
  }
  if (lastCreatedAccount.value?.id === updated.id) {
    lastCreatedAccount.value = {
      ...lastCreatedAccount.value,
      ...updated,
      groups: updated.groups ?? lastCreatedAccount.value.groups,
      group_ids: updated.group_ids ?? lastCreatedAccount.value.group_ids,
    }
  }
}

async function handleToggleAccountStatus(account: AccountRow, nextActive: boolean) {
  if (props.readOnly || togglingStatusId.value === account.id) return
  togglingStatusId.value = account.id
  try {
    const updatedRaw = await subsiteAdminAPI.toggleSelfOperatedAccountStatus(account.id, {
      status: nextActive ? 'active' : 'disabled',
    })
    const updated: Account =
      updatedRaw && typeof updatedRaw === 'object' && 'id' in updatedRaw
        ? normalizeSubsiteAccountToAccount(updatedRaw)
        : { ...(account as Account), status: nextActive ? 'active' : 'inactive' }
    patchAccountInPlace(updated)
    if (filters.status) {
      invalidateSelectAll()
    }
    appStore.showSuccess(t('subsiteAdmin.selfOperated.accounts.statusUpdated'))
    emit('accounts-mutated')
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    if (togglingStatusId.value === account.id) {
      togglingStatusId.value = null
    }
  }
}

async function handleToggleAccountSchedulable(account: AccountRow, nextSchedulable: boolean) {
  if (props.readOnly || togglingSchedulableId.value === account.id) return
  togglingSchedulableId.value = account.id
  try {
    const updatedRaw = await subsiteAdminAPI.toggleSelfOperatedAccountStatus(account.id, {
      schedulable: nextSchedulable,
    })
    const updated: Account =
      updatedRaw && typeof updatedRaw === 'object' && 'id' in updatedRaw
        ? normalizeSubsiteAccountToAccount(updatedRaw)
        : { ...(account as Account), schedulable: nextSchedulable }
    patchAccountInPlace(updated)
    appStore.showSuccess(t('subsiteAdmin.selfOperated.accounts.statusUpdated'))
    emit('accounts-mutated')
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    if (togglingSchedulableId.value === account.id) {
      togglingSchedulableId.value = null
    }
  }
}

async function handleDuplicateAccount(account: Account) {
  if (props.readOnly || duplicatingAccountIds.has(account.id)) return
  duplicatingAccountIds.add(account.id)
  try {
    const created = await adapter.duplicateAccount!(account.id)
    appStore.showSuccess(
      t('subsiteAdmin.selfOperated.accounts.duplicateSuccess', { name: created.name }),
    )
    emit('accounts-mutated')
    await loadAccounts()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    duplicatingAccountIds.delete(account.id)
  }
}

async function handleRecoverAccountState(account: Account) {
  if (props.readOnly) return
  try {
    const result = await subsiteAdminAPI.batchSelfOperatedAccounts({
      ids: [account.id],
      action: 'clear_error',
    })
    notifySubsiteBatchResult(result, appStore, t)
    const recovered =
      result.success_ids?.includes(account.id) ||
      (result.success_count > 0 && !(result.failed_ids ?? []).includes(account.id))
    if (recovered) {
      let updated: Account | null = null
      try {
        const refreshed = await subsiteAdminAPI.getSelfOperatedAccount(account.id)
        if (refreshed && typeof refreshed === 'object' && 'id' in refreshed) {
          updated = normalizeSubsiteAccountToAccount(refreshed)
        }
      } catch {
        // Fallback to local state patch if detail fetch transiently fails
      }
      if (!updated) {
        updated = {
          ...account,
          status: account.status === 'error' ? 'active' : account.status,
          error_message: null,
          rate_limited_at: null,
          rate_limit_reset_at: null,
          overload_until: null,
          temp_unschedulable_until: null,
          temp_unschedulable_reason: null,
        }
      }
      patchAccountInPlace(updated)
      if (filters.status) {
        invalidateSelectAll()
      }
    }
    emit('accounts-mutated')
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  }
}

function openTempUnschedDialog(row: AccountRow) {
  pendingTempUnschedAccount.value = row as Account
}

const tempUnschedDialogMessage = computed(() => {
  const acc = pendingTempUnschedAccount.value
  if (!acc) return ''
  const parts: string[] = [acc.name]
  if (acc.temp_unschedulable_until) {
    parts.push(
      `${t('admin.accounts.tempUnschedulable.until')}: ${formatDateTime(acc.temp_unschedulable_until)}`,
    )
  }
  if (acc.temp_unschedulable_reason) {
    parts.push(acc.temp_unschedulable_reason)
  }
  return parts.join(' · ')
})

async function confirmRecoverTempUnsched() {
  const target = pendingTempUnschedAccount.value
  pendingTempUnschedAccount.value = null
  if (!target || props.readOnly) return
  await handleRecoverAccountState(target)
}

async function confirmDeleteAccount() {
  const target = pendingDeleteAccount.value
  pendingDeleteAccount.value = null
  if (!target || props.readOnly) return
  try {
    await adapter.deleteAccount!(target.id)
    selectedIds.value = selectedIds.value.filter((id) => id !== target.id)
    if (detailAccount.value?.id === target.id) {
      detailOpen.value = false
      detailAccount.value = null
    }
    appStore.showSuccess(t('subsiteAdmin.selfOperated.accounts.deleteSuccess'))
    emit('accounts-mutated')
    await loadAccounts()
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  }
}

// Batch operations
function handleUpstreamGroupBatchAction(payload: {
  host: string
  accountIds: number[]
  action: 'enable' | 'disable' | 'enable_schedulable' | 'disable_schedulable'
}) {
  if (props.readOnly || payload.accountIds.length === 0) return
  if (payload.action === 'enable') {
    requestAccountBatch('enable', undefined, payload.accountIds)
    return
  }
  if (payload.action === 'disable') {
    requestAccountBatch('disable', undefined, payload.accountIds)
    return
  }
  requestAccountBatch('set_schedulable', payload.action === 'enable_schedulable', payload.accountIds)
}

function requestAccountBatch(
  action: SubsiteSelfOperatedAccountBatchAction,
  schedulable?: boolean,
  overrideIds?: number[],
) {
  const ids = overrideIds ? [...overrideIds] : [...selectedIds.value]
  const count = ids.length
  if (count === 0 || props.readOnly) return
  if (action === 'enable') {
    pendingBatchConfirm.value = {
      ids,
      action,
      title: t('subsiteAdmin.batch.confirmEnableTitle'),
      message: t('subsiteAdmin.batch.confirmEnableMessage', { count }),
      confirmText: t('subsiteAdmin.batch.enable'),
    }
    return
  }
  if (action === 'disable') {
    pendingBatchConfirm.value = {
      ids,
      action,
      title: t('subsiteAdmin.batch.confirmDisableTitle'),
      message: t('subsiteAdmin.batch.confirmDisableMessage', { count }),
      confirmText: t('subsiteAdmin.batch.disable'),
    }
    return
  }
  if (action === 'set_schedulable') {
    pendingBatchConfirm.value = {
      ids,
      action,
      schedulable,
      title: t('subsiteAdmin.batch.confirmSchedulableTitle'),
      message: t('subsiteAdmin.batch.confirmSchedulableMessage', {
        count,
        state: schedulable
          ? t('subsiteAdmin.selfOperated.accounts.schedulableOn')
          : t('subsiteAdmin.selfOperated.accounts.schedulableOff'),
      }),
      confirmText: t('common.confirm'),
    }
    return
  }
  if (action === 'clear_error') {
    pendingBatchConfirm.value = {
      ids,
      action,
      title: t('subsiteAdmin.batch.confirmClearErrorTitle'),
      message: t('subsiteAdmin.batch.confirmClearErrorMessage', { count }),
      confirmText: t('subsiteAdmin.batch.clearError'),
    }
    return
  }
  pendingBatchConfirm.value = {
    ids,
    action: 'delete',
    title: t('subsiteAdmin.batch.confirmDeleteTitle'),
    message: t('subsiteAdmin.batch.confirmDeleteMessage', { count }),
    confirmText: t('common.delete'),
    danger: true,
  }
}

async function confirmBatchOperation() {
  const pending = pendingBatchConfirm.value
  if (!pending || pending.ids.length === 0 || props.readOnly) return
  pendingBatchConfirm.value = null
  batchRunning.value = true
  const aggregated: SubsiteBatchResult = {
    total: 0,
    success_count: 0,
    failed_count: 0,
    success_ids: [],
    failed_ids: [],
    results: [],
  }
  try {
    for (let offset = 0; offset < pending.ids.length; offset += SUBSITE_ACCOUNT_BATCH_CHUNK_SIZE) {
      const chunk = pending.ids.slice(offset, offset + SUBSITE_ACCOUNT_BATCH_CHUNK_SIZE)
      const result = await subsiteAdminAPI.batchSelfOperatedAccounts({
        ids: chunk,
        action: pending.action,
        schedulable: pending.schedulable,
      })
      aggregated.total += result.total ?? chunk.length
      aggregated.success_count += result.success_count ?? 0
      aggregated.failed_count += result.failed_count ?? 0
      if (Array.isArray(result.success_ids)) aggregated.success_ids.push(...result.success_ids)
      if (Array.isArray(result.failed_ids)) aggregated.failed_ids.push(...result.failed_ids)
      if (result.results?.length) {
        aggregated.results!.push(...result.results)
      }
    }
    notifySubsiteBatchResult(aggregated, appStore, t)
    if (aggregated.success_ids.length > 0) {
      const doneSet = new Set(aggregated.success_ids)
      selectedIds.value = selectedIds.value.filter((id) => !doneSet.has(id))
    }
    emit('accounts-mutated')
    await loadAccounts()
  } catch (error) {
    if (aggregated.success_ids.length > 0) {
      const doneSet = new Set(aggregated.success_ids)
      selectedIds.value = selectedIds.value.filter((id) => !doneSet.has(id))
      emit('accounts-mutated')
      await loadAccounts()
    }
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    batchRunning.value = false
  }
}

// Upstream billing probe, anomaly override & 30s background ETag polling
type UpstreamBillingSnapshot = NonNullable<Account['extra']>['upstream_billing_probe']

function patchUpstreamBillingSnapshot(accountId: number, snapshot: UpstreamBillingSnapshot) {
  accounts.value = accounts.value.map((acc) => {
    if (acc.id !== accountId) return acc
    const nextExtra = { ...(acc.extra ?? {}) }
    if (snapshot) nextExtra.upstream_billing_probe = snapshot
    else delete nextExtra.upstream_billing_probe
    return {
      ...acc,
      extra: nextExtra,
    }
  })
  upstreamBillingNow.value = Date.now()
}

function resolveAnomalyCandidateRate(probe: UpstreamBillingSnapshot | null | undefined): number | null {
  const candidate = probe?.rate_sync_rejected_value
  return typeof candidate === 'number' && Number.isFinite(candidate) && candidate > 0 ? candidate : null
}

function rateAnomalyTooltip(row: Account): string {
  const probe = row.extra?.upstream_billing_probe
  if (!probe?.rate_sync_rejected_reason) return ''
  const base = t('subsiteAdmin.selfOperated.accounts.rateSyncAnomalyTooltip', {
    value: formatMultiplier(probe.rate_sync_rejected_value ?? 0),
    reason: probe.rate_sync_rejected_reason,
    current: formatMultiplier(row.rate_multiplier ?? 1),
  })
  if (!probe.rate_sync_rejected_at) return base
  const parsed = Date.parse(probe.rate_sync_rejected_at)
  if (!Number.isFinite(parsed)) return base
  return `${base} (${new Date(parsed).toLocaleString()})`
}

function openAnomalyOverrideDialog(row: AccountRow) {
  if (props.readOnly) return
  const acc = row as Account
  const probe = acc.extra?.upstream_billing_probe
  const expectedRateMultiplier = resolveAnomalyCandidateRate(probe)
  if (expectedRateMultiplier === null) return
  pendingAnomalyOverride.value = {
    account: acc,
    expectedRateMultiplier,
    reason: probe?.rate_sync_rejected_reason ?? '',
    currentRateMultiplier: acc.rate_multiplier ?? 1,
  }
}

function extractErrorAnomalySnapshot(error: unknown): UpstreamBillingSnapshot | null {
  if (!error || typeof error !== 'object') return null
  const errObj = error as {
    snapshot?: UpstreamBillingSnapshot
    details?: Record<string, unknown>
    response?: { data?: Record<string, unknown> }
  }
  const errData = (errObj.response?.data ?? errObj) as Record<string, unknown> | undefined
  const candidate = (errData?.snapshot ??
    (errData?.details as Record<string, unknown> | undefined)?.snapshot) as
    | UpstreamBillingSnapshot
    | undefined
  if (candidate && typeof candidate === 'object') return candidate
  return null
}

function extractErrorAnomalyCandidate(error: unknown): { value: number; reason: string } | null {
  if (!error || typeof error !== 'object') return null
  const errObj = error as {
    details?: Record<string, unknown>
    response?: { data?: Record<string, unknown> }
  }
  const errData = (errObj.response?.data ?? errObj) as Record<string, unknown> | undefined
  const details = (errData?.details ?? errData) as Record<string, unknown> | undefined
  if (!details || typeof details !== 'object') return null
  const rawValue =
    details.resolved_rate_multiplier ??
    details.rate_sync_rejected_value ??
    details.actual_rate_multiplier
  const value = typeof rawValue === 'number' ? rawValue : Number(rawValue)
  if (!Number.isFinite(value) || value <= 0) return null
  const rawReason = details.rate_sync_rejected_reason ?? details.reason ?? errData?.message ?? ''
  return {
    value,
    reason: typeof rawReason === 'string' ? rawReason : '',
  }
}

async function handleProbeUpstreamBilling(
  row: AccountRow,
  override?: { confirmRateAnomaly: true; expectedRateMultiplier: number },
) {
  const account = row as Account
  if (props.readOnly || probingUpstreamBilling.has(account.id)) return
  if (
    override &&
    (!Number.isFinite(override.expectedRateMultiplier) || override.expectedRateMultiplier <= 0)
  ) {
    return
  }
  invalidateUpstreamBillingPolls(true)
  probingUpstreamBilling.add(account.id)
  try {
    const res = await subsiteAdminAPI.probeSelfOperatedUpstreamBilling(
      account.id,
      override
        ? {
            confirm_rate_anomaly: true,
            expected_rate_multiplier: override.expectedRateMultiplier,
          }
        : undefined,
    )
    if (res?.snapshot) {
      patchUpstreamBillingSnapshot(account.id, res.snapshot)
    }
    await loadAccounts()
    if (override && res?.snapshot?.rate_sync_rejected_reason) {
      const freshCandidate = resolveAnomalyCandidateRate(res.snapshot)
      const refreshedAccount = accounts.value.find((acc) => acc.id === account.id) ?? {
        ...account,
        extra: {
          ...(account.extra ?? {}),
          upstream_billing_probe: res.snapshot,
        },
      }
      if (freshCandidate !== null) {
        pendingAnomalyOverride.value = {
          account: refreshedAccount,
          expectedRateMultiplier: freshCandidate,
          reason: res.snapshot.rate_sync_rejected_reason,
          currentRateMultiplier: refreshedAccount.rate_multiplier ?? account.rate_multiplier ?? 1,
        }
      }
      appStore.showWarning(
        rateAnomalyTooltip(refreshedAccount) ||
          t('subsiteAdmin.selfOperated.accounts.rateSyncAnomalyBadge'),
      )
      return
    }
    appStore.showSuccess(
      override
        ? t('subsiteAdmin.selfOperated.accounts.rateSyncOverrideSuccess', { name: account.name })
        : t('subsiteAdmin.selfOperated.accounts.probeTriggered'),
    )
  } catch (error) {
    if (isStepUpCancelled(error)) return
    if (override) {
      const errSnapshot = extractErrorAnomalySnapshot(error)
      const errCandidate = extractErrorAnomalyCandidate(error)
      if (errSnapshot) {
        patchUpstreamBillingSnapshot(account.id, errSnapshot)
      }
      try {
        await loadAccounts()
      } catch {
        // Ignore secondary refresh error while surfacing original probe error
      }
      const refreshedAccount =
        accounts.value.find((acc) => acc.id === account.id) ??
        (errSnapshot
          ? {
              ...account,
              extra: {
                ...(account.extra ?? {}),
                upstream_billing_probe: errSnapshot,
              },
            }
          : account)
      const snapshotCandidate = resolveAnomalyCandidateRate(
        errSnapshot ?? refreshedAccount.extra?.upstream_billing_probe,
      )
      const snapshotReason =
        errSnapshot?.rate_sync_rejected_reason ??
        refreshedAccount.extra?.upstream_billing_probe?.rate_sync_rejected_reason ??
        ''
      const hasNewSnapshotAnomaly =
        Boolean(errSnapshot?.rate_sync_rejected_reason) ||
        (snapshotCandidate !== null &&
          Boolean(snapshotReason) &&
          Math.abs(snapshotCandidate - override.expectedRateMultiplier) > 1e-9)
      if (hasNewSnapshotAnomaly && snapshotCandidate !== null) {
        pendingAnomalyOverride.value = {
          account: refreshedAccount,
          expectedRateMultiplier: snapshotCandidate,
          reason: snapshotReason,
          currentRateMultiplier: refreshedAccount.rate_multiplier ?? account.rate_multiplier ?? 1,
        }
      } else if (errCandidate !== null) {
        pendingAnomalyOverride.value = {
          account: refreshedAccount,
          expectedRateMultiplier: errCandidate.value,
          reason: errCandidate.reason,
          currentRateMultiplier: refreshedAccount.rate_multiplier ?? account.rate_multiplier ?? 1,
        }
      }
    }
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    probingUpstreamBilling.delete(account.id)
  }
}

async function confirmAnomalyRateOverride() {
  const target = pendingAnomalyOverride.value
  if (!target || props.readOnly) return
  const { account, expectedRateMultiplier } = target
  if (!Number.isFinite(expectedRateMultiplier) || expectedRateMultiplier <= 0) return
  pendingAnomalyOverride.value = null
  await handleProbeUpstreamBilling(account, {
    confirmRateAnomaly: true,
    expectedRateMultiplier,
  })
}

async function handleBatchProbeUpstreamBilling() {
  const ids = selectedIds.value
  if (props.readOnly || ids.length === 0 || batchProbingBilling.value) return
  invalidateUpstreamBillingPolls(true)
  batchProbingBilling.value = true
  try {
    const results = await subsiteAdminAPI.probeSelfOperatedUpstreamBillingBatch(ids)
    let success = 0
    let failed = 0
    for (const r of results) {
      if (r.snapshot) patchUpstreamBillingSnapshot(r.account_id, r.snapshot)
      if (r.snapshot?.status === 'ok') success += 1
      else failed += 1
    }
    await loadAccounts()
    appStore.showSuccess(
      t('subsiteAdmin.selfOperated.accounts.probeBatchSummary', { success, failed }),
    )
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    batchProbingBilling.value = false
  }
}

function sameAccountIDOrder(left: number[], right: number[]) {
  return left.length === right.length && left.every((id, index) => id === right[index])
}

async function refreshUpstreamBillingRates() {
  if (
    upstreamBillingRateRefreshing.value ||
    loading.value ||
    accounts.value.length === 0 ||
    probingUpstreamBilling.size > 0 ||
    batchProbingBilling.value ||
    createModalOpen.value ||
    editModalOpen.value ||
    batchEditModalOpen.value ||
    Boolean(testingAccount.value) ||
    batchTestModalOpen.value ||
    Boolean(modelsAccount.value) ||
    (typeof document !== 'undefined' && document.hidden) ||
    typeof subsiteAdminAPI.getSelfOperatedUpstreamBillingRatesWithEtag !== 'function'
  ) {
    return
  }

  const pollEpoch = upstreamBillingEpoch
  const ctrl = new AbortController()
  upstreamBillingAbortController = ctrl
  upstreamBillingRateRefreshing.value = true
  try {
    const q = buildSubsiteAccountListQuery(page.value, pageSize.value, currentListFilters())
    const result = await subsiteAdminAPI.getSelfOperatedUpstreamBillingRatesWithEtag(
      page.value,
      pageSize.value,
      {
        platform: q.platform,
        type: q.type,
        status: q.status,
        search: q.search,
        group_id: q.group_id,
        upstream_host: q.upstream_host,
        has_upstream_balance: q.has_upstream_balance,
        sort_by: q.sort_by,
        sort_order: q.sort_order,
      },
      { etag: upstreamBillingRateETag.value, signal: ctrl.signal },
    )
    if (pollEpoch !== upstreamBillingEpoch || ctrl.signal.aborted) {
      return
    }
    if (result.etag) upstreamBillingRateETag.value = result.etag
    if (!result.notModified && result.data) {
      const nextIDs = result.data.items.map((item) => item.account_id)
      const currentIDs = accounts.value.map((acc) => acc.id)
      if (result.data.total !== total.value || !sameAccountIDOrder(nextIDs, currentIDs)) {
        await loadAccounts()
        return
      }
      const byId = new Map(result.data.items.map((item) => [item.account_id, item]))
      let changed = false
      let syncedRateChanged = false
      const nextAccounts = accounts.value.map((acc) => {
        const item = byId.get(acc.id)
        if (!item) return acc
        const nextSnapshot = item.snapshot ?? null
        const prevSnapshot = acc.extra?.upstream_billing_probe ?? null
        const nextAlertState = item.balance_alert_state ?? null
        const prevAlertState = acc.extra?.upstream_balance_alert_state ?? null
        const snapshotChanged = JSON.stringify(prevSnapshot) !== JSON.stringify(nextSnapshot)
        const alertStateChanged = JSON.stringify(prevAlertState) !== JSON.stringify(nextAlertState)
        if (!snapshotChanged && !alertStateChanged) return acc
        if (
          acc.extra?.upstream_billing_rate_sync_enabled === true &&
          nextSnapshot?.synced_rate_multiplier !== prevSnapshot?.synced_rate_multiplier
        ) {
          syncedRateChanged = true
        }
        const nextExtra = { ...(acc.extra ?? {}) }
        if (nextSnapshot) nextExtra.upstream_billing_probe = nextSnapshot
        else delete nextExtra.upstream_billing_probe
        if (nextAlertState) nextExtra.upstream_balance_alert_state = nextAlertState
        else delete nextExtra.upstream_balance_alert_state
        changed = true
        return {
          ...acc,
          extra: nextExtra,
        }
      })
      if (changed) {
        accounts.value = nextAccounts
        upstreamBillingNow.value = Date.now()
        if (detailAccount.value) {
          const refreshed = nextAccounts.find((a) => a.id === detailAccount.value?.id)
          if (refreshed) detailAccount.value = refreshed
        }
        if (syncedRateChanged) {
          await loadAccounts()
        }
      }
    }
  } catch {
    // Silent background ETag poll failure
  } finally {
    if (upstreamBillingAbortController === ctrl) {
      upstreamBillingAbortController = null
      upstreamBillingRateRefreshing.value = false
    }
  }
}

async function ensureLoaded() {
  if (!loaded.value) {
    await Promise.all([loadAccounts(), groupsLoaded.value ? Promise.resolve() : loadSubsiteGroupsPool()])
  }
}

async function refresh() {
  await Promise.all([loadAccounts(), loadSubsiteGroupsPool()])
}

onMounted(() => {
  void ensureLoaded()
  idlePrewarm.start()
  upstreamBillingTimer = setInterval(() => {
    upstreamBillingNow.value = Date.now()
    void refreshUpstreamBillingRates()
  }, 30_000)
})

onUnmounted(() => {
  accountsLoadSeq++
  editLoadSeq++
  invalidateSelectAll()
  idlePrewarm.cancel()
  invalidateUpstreamBillingPolls(false)
  if (searchTimer) {
    clearTimeout(searchTimer)
    searchTimer = null
  }
  if (upstreamBillingTimer) {
    clearInterval(upstreamBillingTimer)
    upstreamBillingTimer = null
  }
})

defineExpose({
  ensureLoaded,
  refresh,
  loadAccounts,
  openCreateAccountDialog,
  openEditAccountDialog,
  handleFixTestedAccount,
  normalizeSubsiteAccountToAccount,
})
</script>
