<template>
  <div class="surface-card overflow-hidden" data-testid="subsite-self-operated-accounts-tab">
    <div class="space-y-3.5 border-b border-default p-4 sm:space-y-4 sm:p-5">
      <div class="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
        <div class="flex items-center gap-1.5">
          <h2 class="text-base font-semibold text-highlighted">
            {{ t('subsiteAdmin.selfOperated.accounts.title') }}
          </h2>
          <HelpTooltip
            trigger="auto"
            side="bottom"
            :content="t('subsiteAdmin.selfOperated.accounts.description')"
            width-class="w-72"
          />
        </div>
        <div class="flex w-full flex-wrap items-center gap-2 sm:w-auto sm:shrink-0">
          <UButton
            v-if="!readOnly"
            color="neutral"
            variant="outline"
            icon="i-kubai-radar"
            class="flex-1 justify-center sm:flex-none"
            :loading="batchProbingBilling"
            :disabled="batchProbingBilling || eligibleProbeTargets.length === 0"
            :label="
              selectedIds.length > 0
                ? t('subsiteAdmin.selfOperated.accounts.batchProbeBillingSelected', { count: eligibleProbeTargets.length })
                : t('subsiteAdmin.selfOperated.accounts.batchProbeBilling')
            "
            :title="t('subsiteAdmin.selfOperated.accounts.batchProbeBillingHint')"
            data-testid="batch-probe-upstream-billing-btn"
            @click="() => handleToolbarBatchProbe()"
          />
          <UButton
            color="primary"
            icon="i-kubai-plus"
            class="flex-1 justify-center sm:flex-none sm:shrink-0"
            :disabled="readOnly"
            :label="t('subsiteAdmin.selfOperated.accounts.createButton')"
            data-testid="open-create-self-operated-account-btn"
            v-on="createAccountModal.prefetchHandlers"
            @click="() => openCreateAccountDialog()"
          />
        </div>
      </div>

      <AccountTableFilters
        v-model:search-query="filters.search"
        :filters="filters"
        :groups="normalizedGroups"
        :embedded="true"
        :hide-privacy-mode="true"
        disabled-status-value="disabled"
        :account-type-options="accountTypeFilterOptions"
        :status-options="accountStatusFilterOptions"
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
                icon="i-kubai-folders"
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
                  icon="i-kubai-settings"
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
        class="flex flex-wrap items-center gap-1.5"
        role="group"
        :aria-label="t('subsiteAdmin.selfOperated.accounts.statusQuickFilterLabel')"
        data-testid="self-operated-account-status-chips"
      >
        <button
          v-for="chip in quickStatusChips"
          :key="chip.value || 'all'"
          type="button"
          class="inline-flex min-h-7 cursor-pointer items-center gap-1.5 rounded-lg px-2.5 py-1 text-xs font-medium ring-1 ring-inset transition-colors focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-primary"
          :class="
            filters.status === chip.value
              ? 'bg-primary/12 text-primary ring-primary/30 dark:bg-primary/20'
              : chip.tone === 'warning' && chip.pageCount > 0
                ? 'bg-warning/8 text-warning ring-warning/25 hover:bg-warning/15'
                : chip.tone === 'error' && chip.pageCount > 0
                  ? 'bg-error/8 text-error ring-error/25 hover:bg-error/15'
                  : 'bg-elevated/60 text-muted ring-default hover:bg-elevated hover:text-highlighted'
          "
          :aria-pressed="filters.status === chip.value"
          :data-testid="`status-quick-chip-${chip.value || 'all'}`"
          @click="() => selectQuickStatusFilter(chip.value)"
        >
          <UIcon :name="chip.icon" class="size-3.5 shrink-0" aria-hidden="true" />
          <span class="whitespace-nowrap">{{ chip.label }}</span>
          <span
            v-if="chip.showCount && chip.pageCount > 0"
            class="rounded-md bg-black/[0.06] px-1.5 py-px font-mono text-[10px] leading-4 tabular-nums dark:bg-white/[0.08]"
          >
            {{ chip.pageCount }}
          </span>
        </button>
      </div>

      <div
        v-if="lastCreatedAccount && !readOnly"
        class="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-primary/30 bg-primary/5 px-3.5 py-2.5"
        data-testid="self-operated-account-post-create-banner"
      >
        <div class="flex min-w-0 items-center gap-2 text-xs text-highlighted">
          <UIcon name="i-kubai-circle-check" class="size-4 shrink-0 text-primary" />
          <span class="truncate">
            {{ t('subsiteAdmin.selfOperated.accounts.postCreateQuickActions', { name: lastCreatedAccount.name }) }}
          </span>
        </div>
        <div class="flex flex-wrap items-center gap-1.5">
          <UButton
            size="xs"
            color="primary"
            variant="soft"
            icon="i-kubai-play"
            :label="t('subsiteAdmin.selfOperated.accounts.testConnection')"
            data-testid="post-create-test-connection-btn"
            @click="openTestAccount(lastCreatedAccount)"
          />
          <UButton
            size="xs"
            color="neutral"
            variant="outline"
            icon="i-kubai-cpu"
            :label="t('subsiteAdmin.selfOperated.accounts.viewModels')"
            data-testid="post-create-view-models-btn"
            @click="openModelsModal(lastCreatedAccount)"
          />
          <UButton
            size="xs"
            color="neutral"
            variant="ghost"
            icon="i-kubai-x"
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
      >
        <template #cell-proxy="{ row }">
          <div v-if="row.proxy" class="flex min-w-0 flex-col gap-0.5" :data-testid="`account-proxy-cell-${row.id}`">
            <div class="flex items-center gap-1.5 text-xs font-medium text-default">
              <span class="max-w-[140px] truncate" :title="row.proxy.name">{{ row.proxy.name }}</span>
              <UBadge
                v-if="row.proxy.status && row.proxy.status !== 'active'"
                :color="row.proxy.status === 'expired' ? 'error' : 'neutral'"
                variant="subtle"
                size="xs"
              >
                {{
                  row.proxy.status === 'expired'
                    ? t('subsiteAdmin.selfOperated.proxies.statusExpired')
                    : t('subsiteAdmin.selfOperated.proxies.statusInactive')
                }}
              </UBadge>
            </div>
            <span
              v-if="row.proxy.host && row.proxy.port"
              class="max-w-[160px] truncate font-mono text-[11px] tabular-nums text-muted"
              :title="`${row.proxy.protocol}://${row.proxy.host}:${row.proxy.port}`"
            >
              {{ row.proxy.protocol }}://{{ row.proxy.host }}:{{ row.proxy.port }}
            </span>
          </div>
          <span v-else class="text-xs text-dimmed">-</span>
        </template>
      </AccountTableSection>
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
      @schedule="openScheduledTestsModal"
      @duplicate="handleDuplicateAccount"
      @recover-state="handleRecoverAccountState"
      @probe-upstream-billing="(acc) => handleProbeUpstreamBilling(acc)"
      @toggle-rate-sync="(acc) => handleQuickToggleRateSync(acc)"
      @toggle-auto-probe="(acc) => handleQuickToggleAutoProbe(acc)"
      @delete="(acc) => { pendingDeleteAccount = acc }"
    />

    <!-- Shared Account Detail Slideover -->
    <AccountDetailSlideover
      :open="detailOpen"
      :account="detailAccount"
      :groups="normalizedGroups"
      :now="upstreamBillingNow"
      :probing-upstream-billing="detailAccount ? probingUpstreamBilling.has(detailAccount.id) : false"
      :updating-probe-config="detailAccount ? updatingProbeConfigIds.has(detailAccount.id) : false"
      :global-probe-enabled="true"
      mode="subsite"
      :capabilities="adapter.tableCapabilities"
      :read-only="readOnly"
      @close="detailOpen = false"
      @edit="(acc) => { detailOpen = false; openEditAccountDialog(acc) }"
      @test="openTestAccount"
      @view-models="openModelsModal"
      @schedule="openScheduledTestsModal"
      @probe-upstream-billing="(acc) => handleProbeUpstreamBilling(acc)"
      @override-rate-anomaly="openAnomalyOverrideDialog"
      @update-probe-config="handleUpdateProbeConfig"
      @show-temp-unsched="openTempUnschedDialog"
    />

    <!-- Lazy-Loaded Instant Modals -->
    <CreateAccountModal
      v-if="createModalOpen"
      :show="createModalOpen"
      :groups="normalizedGroups"
      :proxies="normalizedProxies"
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
      :proxies="normalizedProxies"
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
      :proxies="normalizedProxies"
      :test-proxy-fn="adapter.testProxy"
      :read-only="readOnly"
      @close="closeBatchEditDialog"
      @updated="handleBatchEditCompleted"
    />

    <AccountTestModal
      v-if="Boolean(testingAccount)"
      :show="Boolean(testingAccount)"
      :account="testingAccount"
      :groups="normalizedGroups"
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
      @synced="handleAccountModelsSynced"
    />

    <SubsiteScheduledTestsModal
      v-if="Boolean(scheduledTestsAccount)"
      :show="Boolean(scheduledTestsAccount)"
      :account="scheduledTestsAccount"
      :groups="normalizedGroups"
      :read-only="readOnly"
      @close="scheduledTestsAccount = null"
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
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import Pagination from '@/components/common/Pagination.vue'
import type { SelectOption } from '@/components/common/Select.vue'
import { defineAsyncModal, useIdleModalPrewarm } from '@/composables/useAsyncModal'
import { useAccountUpstreamBilling } from '@/composables/useAccountUpstreamBilling'
import { useClipboard } from '@/composables/useClipboard'
import { useAppStore } from '@/stores'
import type { Account, AccountListItem, Group, Proxy } from '@/types'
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
  type SubsiteSelfOperatedProxy,
} from '@/api/subsiteAdmin'
import {
  buildSubsiteAccountListQuery,
  createSubsiteAccountsAdapter,
  normalizeSubsiteAccountToAccount,
  normalizeSubsiteGroupToGroup,
  normalizeSubsiteProxyToProxy,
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
const scheduledTestsModal = defineAsyncModal(
  () => import('./SubsiteScheduledTestsModal.vue'),
  {
    name: 'SubsiteScheduledTestsModal',
    titleKey: 'subsiteAdmin.selfOperated.scheduledTests.title',
    width: 'wide',
  },
)

const CreateAccountModal = createAccountModal.component
const EditAccountModal = editAccountModal.component
const SubsiteAccountBatchEditModal = batchEditModal.component
const AccountTestModal = accountTestModal.component
const AccountBatchTestModal = accountBatchTestModal.component
const SubsiteAccountModelsModal = accountModelsModal.component
const SubsiteScheduledTestsModal = scheduledTestsModal.component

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

// Subsite static proxies pool (active proxies owned by this subsite for ProxySelector)
const allSubsiteProxies = ref<SubsiteSelfOperatedProxy[]>([])
const proxiesLoaded = ref(false)
const normalizedProxies = computed<Proxy[]>(() =>
  allSubsiteProxies.value.map(normalizeSubsiteProxyToProxy),
)

async function loadSubsiteProxiesPool() {
  if (typeof subsiteAdminAPI.listAllSelfOperatedProxies !== 'function') return
  try {
    const items = await subsiteAdminAPI.listAllSelfOperatedProxies()
    allSubsiteProxies.value = Array.isArray(items) ? items : []
    proxiesLoaded.value = true
  } catch {
    // Non-blocking: proxy selector falls back to "No proxy"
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
  { value: '', label: t('admin.accounts.allTypes'), icon: 'i-kubai-layers' },
  ...SUBSITE_ACCOUNT_TYPES.map((typeKey) => ({
    value: typeKey,
    label: accountTypeLabel(typeKey),
  })),
])

const accountStatusFilterOptions = computed<SelectOption[]>(() => [
  { value: '', label: t('admin.accounts.allStatus'), icon: 'i-kubai-layers' },
  { value: 'anomalous', label: t('subsiteAdmin.selfOperated.accounts.statusFilters.anomalous'), icon: 'i-kubai-octagon-alert', iconClass: 'text-error' },
  { value: 'active', label: t('admin.accounts.status.active'), icon: 'i-kubai-circle-check', iconClass: 'text-emerald-500' },
  { value: 'disabled', label: t('admin.accounts.status.inactive'), icon: 'i-kubai-circle-slash' },
  { value: 'error', label: t('admin.accounts.status.error'), icon: 'i-kubai-circle-alert', iconClass: 'text-error' },
  { value: 'rate_limited', label: t('admin.accounts.status.rateLimited'), icon: 'i-kubai-gauge', iconClass: 'text-amber-500' },
  { value: 'overloaded', label: t('admin.accounts.status.overloaded'), icon: 'i-kubai-flame', iconClass: 'text-error' },
  { value: 'temp_unschedulable', label: t('admin.accounts.status.tempUnschedulable'), icon: 'i-kubai-circle-pause', iconClass: 'text-amber-500' },
  { value: 'unschedulable', label: t('admin.accounts.status.unschedulable'), icon: 'i-kubai-ban', iconClass: 'text-error' },
  { value: 'expired', label: t('admin.accounts.status.expired'), icon: 'i-kubai-calendar-x', iconClass: 'text-amber-500' },
  { value: 'rate_sync_enabled', label: t('subsiteAdmin.selfOperated.accounts.statusFilters.rateSyncEnabled'), icon: 'i-kubai-link', iconClass: 'text-emerald-500' },
  { value: 'rate_sync_anomaly', label: t('subsiteAdmin.selfOperated.accounts.statusFilters.rateSyncAnomaly'), icon: 'i-kubai-triangle-alert', iconClass: 'text-amber-500' },
  { value: 'rate_probe_failed', label: t('subsiteAdmin.selfOperated.accounts.statusFilters.rateProbeFailed'), icon: 'i-kubai-wifi-off', iconClass: 'text-error' },
  { value: 'probe_enabled', label: t('subsiteAdmin.selfOperated.accounts.statusFilters.probeEnabled'), icon: 'i-kubai-radar', iconClass: 'text-primary' },
  { value: 'rate_guard_paused', label: t('subsiteAdmin.selfOperated.accounts.statusFilters.rateGuardPaused'), icon: 'i-kubai-shield-alert', iconClass: 'text-error' },
  { value: 'balance_paused', label: t('subsiteAdmin.selfOperated.accounts.statusFilters.balancePaused'), icon: 'i-kubai-wallet', iconClass: 'text-error' },
  { value: 'balance_alerting', label: t('subsiteAdmin.selfOperated.accounts.statusFilters.balanceAlerting'), icon: 'i-kubai-bell-ring', iconClass: 'text-amber-500' },
  { value: 'quality_paused', label: t('subsiteAdmin.selfOperated.accounts.statusFilters.qualityPaused'), icon: 'i-kubai-shield-off', iconClass: 'text-amber-500' },
  { value: 'pool_mode', label: t('subsiteAdmin.selfOperated.accounts.statusFilters.poolMode'), icon: 'i-kubai-layers', iconClass: 'text-info' },
])

function hasFutureTimestamp(iso?: string | null): boolean {
  if (!iso) return false
  const parsed = Date.parse(iso)
  return Number.isFinite(parsed) && parsed > upstreamBillingNow.value
}

function isAccountPoolMode(acc: Account): boolean {
  const rec = acc as Account & { pool_mode?: unknown }
  return rec.pool_mode === true || (acc.credentials as Record<string, unknown> | undefined)?.pool_mode === true
}

const pageStatusCounts = computed(() => {
  let rateSync = 0
  let probeOn = 0
  let rateAnomaly = 0
  let rateProbeFailed = 0
  let rateLimited = 0
  let overloaded = 0
  let balancePaused = 0
  let rateGuardPaused = 0
  let poolMode = 0
  for (const acc of accounts.value) {
    const extra = acc.extra as Record<string, any> | undefined
    if (acc.type === 'apikey' && extra?.upstream_billing_rate_sync_enabled === true) rateSync += 1
    if (acc.type === 'apikey' && extra?.upstream_billing_probe_enabled === true) probeOn += 1
    if (acc.type === 'apikey' && typeof extra?.upstream_billing_probe?.rate_sync_rejected_reason === 'string' && extra.upstream_billing_probe.rate_sync_rejected_reason.trim() !== '') {
      rateAnomaly += 1
    }
    if (acc.type === 'apikey' && extra?.upstream_billing_probe?.status === 'failed') {
      rateProbeFailed += 1
    }
    if (
      acc.status === 'active' &&
      hasFutureTimestamp(acc.rate_limit_reset_at) &&
      !hasFutureTimestamp(acc.temp_unschedulable_until)
    ) {
      rateLimited += 1
    }
    if (acc.status === 'active' && hasFutureTimestamp(acc.overload_until)) overloaded += 1
    if (!acc.schedulable && extra?.upstream_balance_pause) balancePaused += 1
    if (!acc.schedulable && extra?.upstream_rate_guard_pause) rateGuardPaused += 1
    if (isAccountPoolMode(acc)) poolMode += 1
  }
  return {
    rateSync,
    probeOn,
    rateAnomaly,
    rateProbeFailed,
    rateLimited,
    overloaded,
    balancePaused,
    rateGuardPaused,
    poolMode,
  }
})

const quickStatusChips = computed(() => {
  const counts = pageStatusCounts.value
  const showPageCounts = filters.status === ''
  return [
    {
      value: '',
      label: t('admin.accounts.allStatus'),
      icon: 'i-kubai-layers',
      pageCount: total.value,
      showCount: false,
      tone: 'neutral' as const,
    },
    {
      value: 'anomalous',
      label: t('subsiteAdmin.selfOperated.accounts.statusFilters.anomalous'),
      icon: 'i-kubai-octagon-alert',
      pageCount: counts.rateAnomaly + counts.rateProbeFailed + counts.rateLimited + counts.overloaded + counts.balancePaused + counts.rateGuardPaused,
      showCount: showPageCounts,
      tone: 'error' as const,
    },
    {
      value: 'rate_sync_enabled',
      label: t('subsiteAdmin.selfOperated.accounts.statusFilters.rateSyncEnabled'),
      icon: 'i-kubai-link',
      pageCount: counts.rateSync,
      showCount: showPageCounts,
      tone: 'neutral' as const,
    },
    {
      value: 'probe_enabled',
      label: t('subsiteAdmin.selfOperated.accounts.statusFilters.probeEnabled'),
      icon: 'i-kubai-radar',
      pageCount: counts.probeOn,
      showCount: showPageCounts,
      tone: 'neutral' as const,
    },
    {
      value: 'rate_sync_anomaly',
      label: t('subsiteAdmin.selfOperated.accounts.statusFilters.rateSyncAnomaly'),
      icon: 'i-kubai-triangle-alert',
      pageCount: counts.rateAnomaly,
      showCount: showPageCounts,
      tone: 'warning' as const,
    },
    {
      value: 'rate_probe_failed',
      label: t('subsiteAdmin.selfOperated.accounts.statusFilters.rateProbeFailed'),
      icon: 'i-kubai-wifi-off',
      pageCount: counts.rateProbeFailed,
      showCount: showPageCounts,
      tone: 'error' as const,
    },
    {
      value: 'rate_limited',
      label: t('admin.accounts.status.rateLimited'),
      icon: 'i-kubai-gauge',
      pageCount: counts.rateLimited,
      showCount: showPageCounts,
      tone: 'warning' as const,
    },
    {
      value: 'overloaded',
      label: t('admin.accounts.status.overloaded'),
      icon: 'i-kubai-flame',
      pageCount: counts.overloaded,
      showCount: showPageCounts,
      tone: 'error' as const,
    },
    {
      value: 'balance_paused',
      label: t('subsiteAdmin.selfOperated.accounts.statusFilters.balancePaused'),
      icon: 'i-kubai-wallet',
      pageCount: counts.balancePaused,
      showCount: showPageCounts,
      tone: 'error' as const,
    },
    {
      value: 'rate_guard_paused',
      label: t('subsiteAdmin.selfOperated.accounts.statusFilters.rateGuardPaused'),
      icon: 'i-kubai-shield-alert',
      pageCount: counts.rateGuardPaused,
      showCount: showPageCounts,
      tone: 'error' as const,
    },
    {
      value: 'pool_mode',
      label: t('subsiteAdmin.selfOperated.accounts.statusFilters.poolMode'),
      icon: 'i-kubai-layers',
      pageCount: counts.poolMode,
      showCount: showPageCounts,
      tone: 'neutral' as const,
    },
  ]
})

function selectQuickStatusFilter(nextStatus: string) {
  const resolved = filters.status === nextStatus && nextStatus !== '' ? '' : nextStatus
  if (filters.status === resolved) return
  filters.status = resolved
  handleFiltersChange()
}

const SUBSITE_UPSTREAM_BILLING_PROBE_CHUNK_SIZE = 20

const eligibleProbeTargets = computed<number[]>(() => {
  if (selectedIds.value.length > 0) {
    const knownNonApiKeyIds = new Set(
      accounts.value.filter((acc) => acc.type !== 'apikey').map((acc) => acc.id),
    )
    return selectedIds.value.filter((id) => !knownNonApiKeyIds.has(id))
  }
  return accounts.value
    .filter((acc) => acc.type === 'apikey')
    .map((acc) => acc.id)
})

async function probeUpstreamBillingIdsInChunks(ids: number[]) {
  const results: Awaited<ReturnType<typeof subsiteAdminAPI.probeSelfOperatedUpstreamBillingBatch>> = []
  for (let i = 0; i < ids.length; i += SUBSITE_UPSTREAM_BILLING_PROBE_CHUNK_SIZE) {
    const chunk = ids.slice(i, i + SUBSITE_UPSTREAM_BILLING_PROBE_CHUNK_SIZE)
    const chunkResults = await subsiteAdminAPI.probeSelfOperatedUpstreamBillingBatch(chunk)
    results.push(...chunkResults)
  }
  return results
}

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
const scheduledTestsAccount = ref<Account | null>(null)
const lastCreatedAccount = ref<Account | null>(null)

const detailOpen = ref(false)
const detailAccount = ref<Account | null>(null)

const menuOpen = ref(false)
const menuAccount = ref<Account | null>(null)
const menuAnchorRect = ref<DOMRect | null>(null)

const togglingSchedulableId = ref<number | null>(null)
const togglingStatusId = ref<number | null>(null)
const updatingProbeConfigIds = reactive(new Set<number>())
const batchRunning = ref(false)
const duplicatingAccountIds = reactive(new Set<number>())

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

const {
  probingUpstreamBilling,
  batchProbingBilling,
  pendingAnomalyOverride,
  upstreamBillingNow,
  invalidatePolls: invalidateUpstreamBillingPolls,
  openAnomalyOverrideDialog: openAnomalyOverrideForAccount,
  handleProbeUpstreamBilling: probeUpstreamBillingForAccount,
  confirmAnomalyRateOverride,
  handleBatchProbeUpstreamBilling,
  startPolling: startUpstreamBillingPolling,
} = useAccountUpstreamBilling({
  scope: 'subsite',
  accounts,
  total,
  loading,
  readOnly: () => props.readOnly,
  detailAccount,
  isPollingPaused: () =>
    createModalOpen.value ||
    editModalOpen.value ||
    batchEditModalOpen.value ||
    Boolean(testingAccount.value) ||
    batchTestModalOpen.value ||
    Boolean(modelsAccount.value),
  getSelectedIds: () => eligibleProbeTargets.value,
  probeSingle: async (accountId, override) => {
    const res = await subsiteAdminAPI.probeSelfOperatedUpstreamBilling(accountId, override)
    emit('accounts-mutated')
    return res
  },
  probeBatch: async (ids) => {
    const res = await probeUpstreamBillingIdsInChunks(ids)
    emit('accounts-mutated')
    return res
  },
  fetchRatesWithEtag:
    typeof subsiteAdminAPI.getSelfOperatedUpstreamBillingRatesWithEtag === 'function'
      ? (etag, signal) => {
          const q = buildSubsiteAccountListQuery(page.value, pageSize.value, currentListFilters())
          return subsiteAdminAPI.getSelfOperatedUpstreamBillingRatesWithEtag(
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
            { etag, signal },
          )
        }
      : undefined,
  reloadAccounts: () => loadAccounts({ silent: true }),
  t: (key, params) => (params ? t(key, params) : t(key)),
  formatError: (error, fallback) => extractSubsiteErrorMessage(error, fallback, t),
  onSuccess: (msg) => appStore.showSuccess(msg),
  onWarning: (msg) => appStore.showWarning(msg),
  onError: (msg) => appStore.showError(msg),
  i18nKeys: {
    anomalyTooltip: 'subsiteAdmin.selfOperated.accounts.rateSyncAnomalyTooltip',
    anomalyBadge: 'subsiteAdmin.selfOperated.accounts.rateSyncAnomalyBadge',
    overrideSuccess: 'subsiteAdmin.selfOperated.accounts.rateSyncOverrideSuccess',
    probeTriggered: 'subsiteAdmin.selfOperated.accounts.probeTriggered',
    probeBatchSummary: 'subsiteAdmin.selfOperated.accounts.probeBatchSummary',
  },
})

function openAnomalyOverrideDialog(row: AccountRow) {
  openAnomalyOverrideForAccount(row as Account)
}

function handleProbeUpstreamBilling(
  row: AccountRow,
  override?: { confirmRateAnomaly: true; expectedRateMultiplier: number },
) {
  return probeUpstreamBillingForAccount(row as Account, override)
}

async function handleToolbarBatchProbe() {
  if (props.readOnly || batchProbingBilling.value || eligibleProbeTargets.value.length === 0) return
  await handleBatchProbeUpstreamBilling()
}

async function handleUpdateProbeConfig(
  account: Account,
  payload: { enabled: boolean; rate_sync_enabled?: boolean },
) {
  if (props.readOnly || updatingProbeConfigIds.has(account.id)) return
  const effectiveEnabled = payload.rate_sync_enabled === true ? true : payload.enabled
  const effectiveRateSync =
    !effectiveEnabled
      ? false
      : typeof payload.rate_sync_enabled === 'boolean'
        ? payload.rate_sync_enabled
        : account.extra?.upstream_billing_rate_sync_enabled === true
  updatingProbeConfigIds.add(account.id)
  try {
    const res = await subsiteAdminAPI.setSelfOperatedUpstreamBillingProbeConfig(account.id, {
      enabled: effectiveEnabled,
      rate_sync_enabled: effectiveRateSync,
    })
    const nextExtra = {
      ...(account.extra ?? {}),
      upstream_billing_probe_enabled: res?.enabled ?? effectiveEnabled,
      upstream_billing_rate_sync_enabled:
        typeof res?.rate_sync_enabled === 'boolean' ? res.rate_sync_enabled : effectiveRateSync,
    }
    patchAccountInPlace({
      ...account,
      extra: nextExtra,
    })
    if (!effectiveEnabled || Boolean(filters.status)) {
      void loadAccounts({ silent: true })
    }
    appStore.showSuccess(t('subsiteAdmin.selfOperated.accounts.rateSyncConfigSaved'))
    emit('accounts-mutated')
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    updatingProbeConfigIds.delete(account.id)
  }
}

function handleQuickToggleRateSync(account: Account) {
  const nextSync = account.extra?.upstream_billing_rate_sync_enabled !== true
  const currentProbe = account.extra?.upstream_billing_probe_enabled === true
  void handleUpdateProbeConfig(account, {
    enabled: nextSync ? true : currentProbe,
    rate_sync_enabled: nextSync,
  })
}

function handleQuickToggleAutoProbe(account: Account) {
  const nextProbe = account.extra?.upstream_billing_probe_enabled !== true
  const currentSync = account.extra?.upstream_billing_rate_sync_enabled === true
  void handleUpdateProbeConfig(account, {
    enabled: nextProbe,
    rate_sync_enabled: nextProbe ? currentSync : false,
  })
}

async function loadAccounts(options?: { silent?: boolean }) {
  invalidateUpstreamBillingPolls(true)
  const seq = ++accountsLoadSeq
  const silent = options?.silent === true && loaded.value
  if (!silent) {
    loading.value = true
  }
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
    if (seq === accountsLoadSeq && !silent) {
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
  filters.has_upstream_balance = Boolean(next.has_upstream_balance)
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
  void loadSubsiteProxiesPool()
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
  void loadSubsiteProxiesPool()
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

async function handleAccountModelsSynced() {
  emit('accounts-mutated')
  await loadAccounts()
}

function openBatchEditDialog() {
  if (props.readOnly || selectedIds.value.length === 0) return
  batchEditIds.value = [...selectedIds.value]
  batchEditPlatforms.value = [...selectedAccountPlatforms.value]
  batchEditModalOpen.value = true
  void loadSubsiteGroupsPool()
  void loadSubsiteProxiesPool()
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

function openScheduledTestsModal(account: AccountRow) {
  scheduledTestsAccount.value = account as Account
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

async function applyExternalFilter(preset: {
  group?: string
  status?: string
  search?: string
  has_upstream_balance?: boolean
  upstream_host?: string
}) {
  if (searchTimer) {
    clearTimeout(searchTimer)
    searchTimer = null
  }
  filters.platform = ''
  filters.type = ''
  filters.upstream_host = typeof preset.upstream_host === 'string' ? preset.upstream_host.trim() : ''
  filters.group = preset.group ?? ''
  filters.status = preset.status ?? ''
  filters.search = preset.search ?? ''
  filters.has_upstream_balance = Boolean(preset.has_upstream_balance)
  page.value = 1
  loaded.value = true
  clearSelection()
  await Promise.all([
    loadAccounts(),
    groupsLoaded.value ? Promise.resolve() : loadSubsiteGroupsPool(),
    proxiesLoaded.value ? Promise.resolve() : loadSubsiteProxiesPool(),
  ])
}

async function ensureLoaded() {
  if (!loaded.value) {
    await Promise.all([
      loadAccounts(),
      groupsLoaded.value ? Promise.resolve() : loadSubsiteGroupsPool(),
      proxiesLoaded.value ? Promise.resolve() : loadSubsiteProxiesPool(),
    ])
  }
}

async function refresh() {
  await Promise.all([loadAccounts(), loadSubsiteGroupsPool(), loadSubsiteProxiesPool()])
}

onMounted(() => {
  void ensureLoaded()
  idlePrewarm.start()
  startUpstreamBillingPolling(30_000)
})

onUnmounted(() => {
  accountsLoadSeq++
  editLoadSeq++
  invalidateSelectAll()
  idlePrewarm.cancel()
  if (searchTimer) {
    clearTimeout(searchTimer)
    searchTimer = null
  }
})

defineExpose({
  ensureLoaded,
  refresh,
  refreshProxies: loadSubsiteProxiesPool,
  loadAccounts,
  applyExternalFilter,
  openCreateAccountDialog,
  openEditAccountDialog,
  handleFixTestedAccount,
  normalizeSubsiteAccountToAccount,
})
</script>
