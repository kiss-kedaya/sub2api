<template>
  <div>
    <TablePageLayout v-if="!embedded">
      <template #actions>
        <AdminPageHeader
          :title="t('nav.channelPricing')"
          :description="t('admin.channels.description')"
        >
          <template #actions>
            <UButton
              v-if="adapter.capabilities?.billingDiagnostics"
              icon="i-kubai-calculator"
              color="neutral"
              variant="outline"
              class="max-sm:min-h-11"
              data-testid="channel-billing-preview-btn"
              :label="t('admin.channels.billingDiagnostics.previewBtn', 'Billing Preview')"
              @click="openBillingPreviewModal"
            />
            <UButton
              v-if="adapter.capabilities?.billingDiagnostics"
              icon="i-kubai-shield-check"
              color="neutral"
              variant="outline"
              class="max-sm:min-h-11"
              data-testid="channel-pricing-integrity-btn"
              :label="t('admin.channels.billingDiagnostics.integrityBtn', 'Pricing Integrity')"
              @click="openPricingIntegrityModal"
            />
            <UButton
              icon="i-kubai-plus"
              :disabled="readOnly"
              class="max-sm:min-h-11 max-sm:flex-1 max-sm:justify-center"
              data-testid="channel-create-btn"
              :label="t('admin.channels.createChannel', 'Create Channel')"
              v-on="channelFormDialog.prefetchHandlers"
              @click="openCreateDialog"
            />
          </template>
        </AdminPageHeader>
      </template>

      <template #filters>
        <PageToolbar>
          <SearchInput
            v-model="searchQuery"
            :placeholder="t('admin.channels.searchChannels', 'Search channels...')"
            class="w-full sm:w-72 max-sm:[&_input]:min-h-11"
            @search="handleSearch"
            @submit="handleSearch"
          />
          <template #right>
            <Select
              v-model="filters.status"
              :options="statusFilterOptions"
              :placeholder="t('admin.channels.allStatus', 'All Status')"
              class="w-full sm:w-40"
              @change="handleFilterChange"
            />
            <UButton
              v-if="hasActiveFilters"
              color="neutral"
              variant="ghost"
              icon="i-kubai-rotate-ccw"
              class="max-sm:min-h-11"
              data-testid="channel-reset-filters-btn"
              :label="t('common.reset')"
              @click="resetChannelFilters"
            />
            <UButton
              icon="i-kubai-rotate-cw"
              color="neutral"
              variant="outline"
              square
              class="max-sm:min-h-11 max-sm:min-w-11"
              :disabled="loading"
              :ui="{ leadingIcon: loading ? 'animate-spin motion-reduce:animate-none' : '' }"
              :title="t('common.refresh', 'Refresh')"
              :aria-label="t('common.refresh', 'Refresh')"
              @click="loadChannels"
            />
            <UDropdownMenu :items="columnMenuItems" :content="{ align: 'end' }">
              <UButton
                :label="t('admin.channels.displayColumns')"
                color="neutral"
                variant="outline"
                class="max-sm:min-h-11"
                trailing-icon="i-kubai-settings"
              />
            </UDropdownMenu>
          </template>
        </PageToolbar>
      </template>

      <template #table>
        <DataTable
          :columns="columns"
          :data="channels"
          :loading="showTableLoading"
          :server-side-sort="true"
          default-sort-key="created_at"
          default-sort-order="desc"
          @sort="handleSort"
        >
          <template #cell-name="{ value }">
            <span class="font-medium text-highlighted">{{ value }}</span>
          </template>

          <template #cell-description="{ value }">
            <span class="text-sm text-muted">{{ value || '-' }}</span>
          </template>

          <template #cell-status="{ row }">
            <USwitch
              :model-value="row.status === 'active'"
              :disabled="readOnly || togglingChannelIds.has(row.id)"
              :aria-label="t('admin.channels.columns.status', 'Status')"
              @update:model-value="toggleChannelStatus(row)"
            />
          </template>

          <template #cell-group_count="{ row }">
            <UBadge color="neutral" variant="subtle" class="tabular-nums">
              {{ (row.group_ids || []).length }}
              {{ t('admin.channels.groupsUnit', 'groups') }}
            </UBadge>
          </template>

          <template #cell-pricing_count="{ row }">
            <div class="flex flex-wrap items-center gap-1.5">
              <UBadge
                v-if="row.domestic_default_pricing_enabled && (row.model_pricing || []).length === 0"
                color="primary"
                variant="subtle"
                data-testid="channel-pricing-domestic-default-badge"
              >
                {{ t('admin.channels.domesticDefaultActiveBadge') }}
              </UBadge>
              <template v-else>
                <UBadge color="neutral" variant="subtle" class="tabular-nums">
                  {{ (row.model_pricing || []).length }}
                  {{ t('admin.channels.pricingUnit', 'pricing rules') }}
                </UBadge>
                <UBadge
                  v-if="row.domestic_default_pricing_enabled"
                  color="primary"
                  variant="subtle"
                  data-testid="channel-pricing-domestic-fallback-badge"
                >
                  {{ t('admin.channels.domesticDefaultFallbackBadge') }}
                </UBadge>
              </template>
              <UBadge
                v-if="row.restrict_models && (row.model_pricing || []).length === 0 && !row.domestic_default_pricing_enabled"
                color="warning"
                variant="subtle"
                data-testid="channel-pricing-restrict-empty-badge"
              >
                {{ t('admin.channels.restrictModelsEmptyBadge') }}
              </UBadge>
            </div>
          </template>

          <template #cell-created_at="{ value }">
            <span class="text-sm tabular-nums text-muted">
              {{ formatDate(value) }}
            </span>
          </template>

          <template #cell-actions="{ row }">
            <div class="flex items-center gap-0.5">
              <AdminRowAction
                v-if="adapter.duplicateChannel"
                :label="t('admin.channels.duplicateChannel', 'Duplicate')"
                icon="copy"
                tone="neutral"
                :disabled="readOnly || duplicatingChannelIds.has(row.id)"
                :data-testid="`channel-duplicate-${row.id}`"
                @click="handleDuplicate(row)"
              />
              <AdminRowAction
                :label="t('common.edit', 'Edit')"
                icon="edit"
                tone="primary"
                :disabled="readOnly"
                v-on="channelFormDialog.prefetchHandlers"
                @click="openEditDialog(row)"
              />
              <AdminRowAction
                :label="t('common.delete', 'Delete')"
                icon="trash"
                tone="danger"
                :disabled="readOnly"
                @click="handleDelete(row)"
              />
            </div>
          </template>

          <template #empty>
            <EmptyState
              v-if="hasActiveFilters"
              :title="t('admin.channels.noMatchingChannels')"
              :description="t('admin.channels.noMatchingChannelsHint')"
              :action-text="t('common.resetFilters')"
              @action="resetChannelFilters"
            />
            <EmptyState
              v-else
              :title="t('admin.channels.noChannelsYet', 'No Channels Yet')"
              :description="t('admin.channels.createFirstChannel', 'Create your first channel to manage model pricing')"
              :action-text="readOnly ? undefined : t('admin.channels.createChannel', 'Create Channel')"
              @action="openCreateDialog"
            />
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

    <div v-else class="space-y-4">
      <div class="flex flex-wrap items-center justify-between gap-2">
        <SearchInput
          v-model="searchQuery"
          :placeholder="t('admin.channels.searchChannels', 'Search channels...')"
          class="w-full sm:w-72 max-sm:[&_input]:min-h-11"
          @search="handleSearch"
          @submit="handleSearch"
        />
        <div class="flex w-full flex-wrap items-center gap-2 sm:w-auto">
          <Select
            v-model="filters.status"
            :options="statusFilterOptions"
            :placeholder="t('admin.channels.allStatus', 'All Status')"
            class="w-full sm:w-40"
            @change="handleFilterChange"
          />
          <UButton
            v-if="hasActiveFilters"
            color="neutral"
            variant="ghost"
            icon="i-kubai-rotate-ccw"
            class="max-sm:min-h-11"
            :label="t('common.reset')"
            @click="resetChannelFilters"
          />
          <UButton
            icon="i-kubai-rotate-cw"
            color="neutral"
            variant="outline"
            square
            class="max-sm:min-h-11 max-sm:min-w-11"
            :disabled="loading"
            :ui="{ leadingIcon: loading ? 'animate-spin motion-reduce:animate-none' : '' }"
            :title="t('common.refresh', 'Refresh')"
            :aria-label="t('common.refresh', 'Refresh')"
            @click="loadChannels"
          />
          <UDropdownMenu :items="columnMenuItems" :content="{ align: 'end' }">
            <UButton
              :label="t('admin.channels.displayColumns')"
              color="neutral"
              variant="outline"
              class="max-sm:min-h-11"
              trailing-icon="i-kubai-settings"
            />
          </UDropdownMenu>
          <UButton
            icon="i-kubai-plus"
            :disabled="readOnly"
            class="max-sm:min-h-11 max-sm:flex-1 max-sm:justify-center"
            data-testid="channel-create-btn"
            :label="t('admin.channels.createChannel', 'Create Channel')"
            v-on="channelFormDialog.prefetchHandlers"
            @click="openCreateDialog"
          />
        </div>
      </div>

      <SubsiteBatchBar
        v-if="canBatchChannels"
        :count="channelSelection.selectedCount.value"
        @clear="channelSelection.clear"
      >
        <UButton
          size="xs"
          color="success"
          variant="subtle"
          icon="i-kubai-circle-check"
          :loading="batchRunning"
          :label="t('subsiteAdmin.batch.enable')"
          data-testid="channels-batch-enable"
          @click="requestBatchAction('enable')"
        />
        <UButton
          size="xs"
          color="neutral"
          variant="subtle"
          icon="i-kubai-circle-pause"
          :loading="batchRunning"
          :label="t('subsiteAdmin.batch.disable')"
          data-testid="channels-batch-disable"
          @click="requestBatchAction('disable')"
        />
        <UButton
          size="xs"
          color="error"
          variant="subtle"
          icon="i-kubai-trash"
          :loading="batchRunning"
          :label="t('subsiteAdmin.batch.delete')"
          data-testid="channels-batch-delete"
          @click="requestBatchAction('delete')"
        />
      </SubsiteBatchBar>

      <DataTable
        :columns="columns"
        :data="channels"
        :loading="showTableLoading"
        :server-side-sort="true"
        :selectable="canBatchChannels"
        :selected-keys="canBatchChannels ? channelSelection.selectedIds.value : undefined"
        row-key="id"
        default-sort-key="created_at"
        default-sort-order="desc"
        @sort="handleSort"
        @update:selected-keys="(keys) => channelSelection.setSelectedIds(keys.map(Number))"
      >
        <template #cell-name="{ value }">
          <span class="font-medium text-highlighted">{{ value }}</span>
        </template>

        <template #cell-description="{ value }">
          <span class="text-sm text-muted">{{ value || '-' }}</span>
        </template>

        <template #cell-status="{ row }">
          <USwitch
            :model-value="row.status === 'active'"
            :disabled="readOnly || togglingChannelIds.has(row.id)"
            :aria-label="t('admin.channels.columns.status', 'Status')"
            @update:model-value="toggleChannelStatus(row)"
          />
        </template>

        <template #cell-group_count="{ row }">
          <UBadge color="neutral" variant="subtle" class="tabular-nums">
            {{ (row.group_ids || []).length }}
            {{ t('admin.channels.groupsUnit', 'groups') }}
          </UBadge>
        </template>

        <template #cell-pricing_count="{ row }">
          <div class="flex flex-wrap items-center gap-1.5">
            <UBadge
              v-if="row.domestic_default_pricing_enabled && (row.model_pricing || []).length === 0"
              color="primary"
              variant="subtle"
              data-testid="channel-pricing-domestic-default-badge"
            >
              {{ t('admin.channels.domesticDefaultActiveBadge') }}
            </UBadge>
            <template v-else>
              <UBadge color="neutral" variant="subtle" class="tabular-nums">
                {{ (row.model_pricing || []).length }}
                {{ t('admin.channels.pricingUnit', 'pricing rules') }}
              </UBadge>
              <UBadge
                v-if="row.domestic_default_pricing_enabled"
                color="primary"
                variant="subtle"
                data-testid="channel-pricing-domestic-fallback-badge"
              >
                {{ t('admin.channels.domesticDefaultFallbackBadge') }}
              </UBadge>
            </template>
            <UBadge
              v-if="row.restrict_models && (row.model_pricing || []).length === 0 && !row.domestic_default_pricing_enabled"
              color="warning"
              variant="subtle"
              data-testid="channel-pricing-restrict-empty-badge"
            >
              {{ t('admin.channels.restrictModelsEmptyBadge') }}
            </UBadge>
          </div>
        </template>

        <template #cell-created_at="{ value }">
          <span class="text-sm tabular-nums text-muted">
            {{ formatDate(value) }}
          </span>
        </template>

        <template #cell-actions="{ row }">
          <div class="flex items-center gap-0.5">
            <AdminRowAction
              v-if="adapter.duplicateChannel"
              :label="t('admin.channels.duplicateChannel', 'Duplicate')"
              icon="copy"
              tone="neutral"
              :disabled="readOnly || duplicatingChannelIds.has(row.id)"
              :data-testid="`channel-duplicate-${row.id}`"
              @click="handleDuplicate(row)"
            />
            <AdminRowAction
              :label="t('common.edit', 'Edit')"
              icon="edit"
              tone="primary"
              :disabled="readOnly"
              v-on="channelFormDialog.prefetchHandlers"
              @click="openEditDialog(row)"
            />
            <AdminRowAction
              :label="t('common.delete', 'Delete')"
              icon="trash"
              tone="danger"
              :disabled="readOnly"
              @click="handleDelete(row)"
            />
          </div>
        </template>

        <template #empty>
          <EmptyState
            v-if="hasActiveFilters"
            :title="t('admin.channels.noMatchingChannels')"
            :description="t('admin.channels.noMatchingChannelsHint')"
            :action-text="t('common.resetFilters')"
            @action="resetChannelFilters"
          />
          <EmptyState
            v-else
            :title="t('admin.channels.noChannelsYet', 'No Channels Yet')"
            :description="t('admin.channels.createFirstChannel', 'Create your first channel to manage model pricing')"
            :action-text="readOnly ? undefined : t('admin.channels.createChannel', 'Create Channel')"
            @action="openCreateDialog"
          />
        </template>
      </DataTable>

      <Pagination
        v-if="pagination.total > 0"
        :page="pagination.page"
        :total="pagination.total"
        :page-size="pagination.page_size"
        @update:page="handlePageChange"
        @update:pageSize="handlePageSizeChange"
      />
    </div>

    <ChannelFormDialog
      v-if="showDialog"
      :show="showDialog"
      :channel="editingChannel"
      :adapter="adapter"
      :groups="allGroups"
      :groups-loading="groupsLoading"
      :groups-ready="groupsReady"
      :groups-version="groupsVersion"
      :all-channels-for-conflict="allChannelsForConflict"
      :web-search-global-enabled="webSearchGlobalEnabled"
      :read-only="readOnly"
      @close="closeDialog"
      @saved="loadChannels"
    />

    <BillingResolutionPreviewModal
      v-if="adapter.capabilities?.billingDiagnostics && showBillingPreviewModal"
      :show="showBillingPreviewModal"
      :adapter="adapter"
      :groups="allGroups"
      @close="showBillingPreviewModal = false"
    />

    <PricingIntegrityModal
      v-if="adapter.capabilities?.billingDiagnostics && showPricingIntegrityModal"
      :show="showPricingIntegrityModal"
      :adapter="adapter"
      @close="showPricingIntegrityModal = false"
      @edit-channel="handleEditChannelFromIntegrity"
    />

    <ConfirmDialog
      :show="showDeleteDialog"
      :title="t('admin.channels.deleteChannel', 'Delete Channel')"
      :message="deleteConfirmMessage"
      :confirm-text="t('common.delete', 'Delete')"
      :cancel-text="t('common.cancel', 'Cancel')"
      :danger="true"
      @confirm="confirmDelete"
      @cancel="showDeleteDialog = false"
    />

    <ConfirmDialog
      :show="Boolean(pendingBatchAction)"
      :title="batchConfirmTitle"
      :message="batchConfirmMessage"
      :confirm-text="batchConfirmButtonText"
      :cancel-text="t('common.cancel', 'Cancel')"
      :danger="pendingBatchAction === 'delete'"
      @confirm="confirmBatchAction"
      @cancel="pendingBatchAction = null"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import type { DropdownMenuItem } from '@nuxt/ui'
import { useAppStore } from '@/stores/app'
import { extractApiErrorMessage } from '@/utils/apiError'
import { fetchPaginatedItems } from '@/utils/paginatedItems'
import { isStepUpCancelled } from '@/utils/stepUpErrors'
import { notifySubsiteBatchResult } from '@/utils/subsiteBatchFeedback'
import { getPersistedPageSize } from '@/composables/usePersistedPageSize'
import { useDelayedLoading } from '@/composables/useDelayedLoading'
import { useTableSelection } from '@/composables/useTableSelection'
import type { Channel } from '@/api/admin/channels'
import type { Column } from '@/components/common/types'
import TablePageLayout from '@/components/layout/TablePageLayout.vue'
import DataTable from '@/components/common/DataTable.vue'
import Pagination from '@/components/common/Pagination.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import Select from '@/components/common/Select.vue'
import AdminPageHeader from '@/components/admin/page/AdminPageHeader.vue'
import PageToolbar from '@/components/layout/PageToolbar.vue'
import AdminRowAction from '@/components/admin/page/AdminRowAction.vue'
import { defineAsyncModal, useIdleModalPrewarm } from '@/composables/useAsyncModal'
import SubsiteBatchBar from '@/components/user/subsite/SubsiteBatchBar.vue'

const channelFormDialog = defineAsyncModal(
  () => import('@/components/admin/channel/ChannelFormDialog.vue'),
  { name: 'ChannelFormDialog', titleKey: 'admin.channels.createChannel', width: 'extra-wide' },
)
const ChannelFormDialog = channelFormDialog.component
const BillingResolutionPreviewModal = defineAsyncModal(
  () => import('@/components/admin/channel/BillingResolutionPreviewModal.vue'),
  { name: 'BillingResolutionPreviewModal', titleKey: 'admin.channels.billingDiagnostics.previewTitle', width: 'extra-wide' },
).component
const PricingIntegrityModal = defineAsyncModal(
  () => import('@/components/admin/channel/PricingIntegrityModal.vue'),
  { name: 'PricingIntegrityModal', titleKey: 'admin.channels.billingDiagnostics.integrityTitle', width: 'extra-wide' },
).component
const showBillingPreviewModal = ref(false)
const showPricingIntegrityModal = ref(false)
const idleChannelModalPrewarm = useIdleModalPrewarm([channelFormDialog])
import type {
  ChannelBatchAction,
  ChannelGroupOption,
  ChannelsAdapter,
} from '@/components/admin/channel/channelAdapter'

const props = withDefaults(defineProps<{
  adapter: ChannelsAdapter
  embedded?: boolean
  readOnly?: boolean
}>(), {
  embedded: false,
  readOnly: false,
})

const { t } = useI18n()
const appStore = useAppStore()
const route = useRoute()
const router = useRouter()

function formatAdapterError(error: unknown, fallback: string): string {
  if (props.adapter.extractError) {
    return props.adapter.extractError(error, fallback)
  }
  return extractApiErrorMessage(error, fallback)
}

const webSearchGlobalEnabled = ref(false)
async function loadWebSearchGlobalState() {
  if (!props.adapter.getWebSearchGlobalEnabled || props.adapter.allowPlatformFeatureToggles === false) {
    webSearchGlobalEnabled.value = false
    return
  }
  try {
    webSearchGlobalEnabled.value = await props.adapter.getWebSearchGlobalEnabled()
  } catch (err: unknown) {
    console.warn('Failed to load web search global state:', err)
    webSearchGlobalEnabled.value = false
  }
}

const allColumns = computed<Column[]>(() => [
  { key: 'name', label: t('admin.channels.columns.name', 'Name'), sortable: true },
  { key: 'description', label: t('admin.channels.columns.description', 'Description'), sortable: false },
  { key: 'status', label: t('admin.channels.columns.status', 'Status'), sortable: true },
  { key: 'group_count', label: t('admin.channels.columns.groups', 'Groups'), sortable: false },
  { key: 'pricing_count', label: t('admin.channels.columns.pricing', 'Pricing'), sortable: false },
  { key: 'created_at', label: t('admin.channels.columns.createdAt', 'Created'), sortable: true },
  { key: 'actions', label: t('admin.channels.columns.actions', 'Actions'), sortable: false },
])

const ALWAYS_VISIBLE_COLUMNS = new Set(['name', 'actions'])
const hiddenColumnsStorageKey = computed(() => props.adapter.hiddenColumnsStorageKey || 'channel-hidden-columns')

function loadHiddenColumns(): string[] {
  try {
    const parsed = JSON.parse(localStorage.getItem(hiddenColumnsStorageKey.value) || '[]')
    return Array.isArray(parsed) ? parsed.filter((key): key is string => typeof key === 'string') : []
  } catch {
    return []
  }
}

const hiddenColumns = ref<string[]>(loadHiddenColumns())

function setColumnVisible(key: string, visible: boolean) {
  hiddenColumns.value = visible
    ? hiddenColumns.value.filter(k => k !== key)
    : [...new Set([...hiddenColumns.value, key])]
  try {
    localStorage.setItem(hiddenColumnsStorageKey.value, JSON.stringify(hiddenColumns.value))
  } catch {
    // Storage may be unavailable (private mode); the choice still applies for this session.
  }
}

const columns = computed<Column[]>(() =>
  allColumns.value.filter(col => ALWAYS_VISIBLE_COLUMNS.has(col.key) || !hiddenColumns.value.includes(col.key)),
)

const columnMenuItems = computed<DropdownMenuItem[]>(() =>
  allColumns.value
    .filter(col => !ALWAYS_VISIBLE_COLUMNS.has(col.key))
    .map(col => ({
      label: col.label,
      type: 'checkbox' as const,
      checked: !hiddenColumns.value.includes(col.key),
      onUpdateChecked: (checked: boolean) => setColumnVisible(col.key, checked),
      onSelect: (e: Event) => e.preventDefault(),
    })),
)

const statusFilterOptions = computed(() => [
  { value: '', label: t('admin.channels.allStatus', 'All Status'), icon: 'i-kubai-layers' },
  { value: 'active', label: t('admin.channels.statusActive', 'Active'), icon: 'i-kubai-circle-check', iconClass: 'text-emerald-500' },
  { value: 'disabled', label: t('admin.channels.statusDisabled', 'Disabled'), icon: 'i-kubai-ban', iconClass: 'text-error' },
])

const channels = ref<Channel[]>([])
const loading = ref(false)
const showTableLoading = useDelayedLoading(loading, { hasData: () => channels.value.length > 0 })
const searchQuery = ref('')
const filters = reactive({ status: '' })
const hasActiveFilters = computed(() => Boolean(searchQuery.value.trim() || filters.status))
function resetChannelFilters() {
  searchQuery.value = ''
  filters.status = ''
  pagination.page = 1
  void loadChannels()
}
const pagination = reactive({
  page: 1,
  page_size: getPersistedPageSize(),
  total: 0,
})
const sortState = reactive({
  sort_by: 'created_at',
  sort_order: 'desc' as 'asc' | 'desc',
})

const showDialog = ref(false)
const editingChannel = ref<Channel | null>(null)
const showDeleteDialog = ref(false)
const deletingChannel = ref<Channel | null>(null)
const duplicatingChannelIds = reactive(new Set<number>())
const togglingChannelIds = reactive(new Set<number>())
const batchRunning = ref(false)
const pendingBatchAction = ref<ChannelBatchAction | null>(null)

const canBatchChannels = computed(() => Boolean(props.adapter.batchChannels) && !props.readOnly)
const channelSelection = useTableSelection({
  rows: channels,
  getId: (row) => row.id,
})

const batchConfirmTitle = computed(() => {
  if (pendingBatchAction.value === 'enable') return t('subsiteAdmin.batch.confirmEnableTitle')
  if (pendingBatchAction.value === 'disable') return t('subsiteAdmin.batch.confirmDisableTitle')
  return t('subsiteAdmin.batch.confirmDeleteTitle')
})

const batchConfirmMessage = computed(() => {
  const count = channelSelection.selectedCount.value
  if (pendingBatchAction.value === 'enable') {
    return t('subsiteAdmin.batch.confirmEnableMessage', { count })
  }
  if (pendingBatchAction.value === 'disable') {
    return t('subsiteAdmin.batch.confirmDisableMessage', { count })
  }
  return t('subsiteAdmin.batch.confirmDeleteMessage', { count })
})

const batchConfirmButtonText = computed(() => {
  if (pendingBatchAction.value === 'enable') return t('subsiteAdmin.batch.enable')
  if (pendingBatchAction.value === 'disable') return t('subsiteAdmin.batch.disable')
  return t('common.delete', 'Delete')
})

const allGroups = ref<ChannelGroupOption[]>([])
const groupsLoading = ref(false)
const groupsLoaded = ref(false)
const groupsReady = ref(false)
const groupsVersion = ref(0)
const groupsLoadError = ref('')
const allChannelsForConflict = ref<Channel[]>([])

let abortController: AbortController | null = null
let dialogOpenSeq = 0
let groupsLoadSeq = 0

function formatDate(value: string): string {
  if (!value) return '-'
  return new Date(value).toLocaleDateString()
}

const deleteConfirmMessage = computed(() => {
  const name = deletingChannel.value?.name || ''
  return t(
    'admin.channels.deleteConfirm',
    { name },
    `Are you sure you want to delete channel "${name}"? This action cannot be undone.`,
  )
})

function handleFilterChange() {
  pagination.page = 1
  void loadChannels()
}

async function loadChannels() {
  if (abortController) abortController.abort()
  const ctrl = new AbortController()
  abortController = ctrl
  loading.value = true

  try {
    const response = await props.adapter.listChannels(pagination.page, pagination.page_size, {
      status: filters.status || undefined,
      search: searchQuery.value || undefined,
      sort_by: sortState.sort_by,
      sort_order: sortState.sort_order,
    }, { signal: ctrl.signal })

    if (ctrl.signal.aborted || abortController !== ctrl) return
    channels.value = response.items || []
    pagination.total = response.total
  } catch (error: unknown) {
    const e = error as { name?: string; code?: string }
    if (e?.name === 'AbortError' || e?.code === 'ERR_CANCELED') return
    appStore.showError(formatAdapterError(error, t('admin.channels.loadError', 'Failed to load channels')))
  } finally {
    if (abortController === ctrl) {
      loading.value = false
      abortController = null
    }
  }
}

async function loadGroups(options?: { notifyOnError?: boolean }): Promise<boolean> {
  const seq = ++groupsLoadSeq
  groupsLoading.value = true
  try {
    const fetched = await props.adapter.listGroups()
    if (seq !== groupsLoadSeq) return false
    allGroups.value = fetched
    groupsLoaded.value = true
    groupsLoadError.value = ''
    return true
  } catch (error) {
    if (seq !== groupsLoadSeq) return false
    groupsLoaded.value = false
    const message = formatAdapterError(
      error,
      t('admin.channels.loadGroupsError', 'Failed to load groups, please try again'),
    )
    groupsLoadError.value = message
    console.error('Error loading groups:', error)
    if (options?.notifyOnError) {
      appStore.showError(message)
    }
    return false
  } finally {
    if (seq === groupsLoadSeq) {
      groupsLoading.value = false
    }
  }
}

async function loadAllChannelsForConflict() {
  try {
    allChannelsForConflict.value = await fetchPaginatedItems(
      (page, size) => props.adapter.listChannels(page, size),
      1000,
      1000,
    )
  } catch {
    allChannelsForConflict.value = channels.value
  }
}

let searchTimeout: ReturnType<typeof setTimeout>
function handleSearch() {
  clearTimeout(searchTimeout)
  searchTimeout = setTimeout(() => {
    pagination.page = 1
    void loadChannels()
  }, 300)
}

function handlePageChange(page: number) {
  pagination.page = page
  void loadChannels()
}

function handlePageSizeChange(pageSize: number) {
  pagination.page_size = pageSize
  pagination.page = 1
  void loadChannels()
}

function handleSort(key: string, order: 'asc' | 'desc') {
  sortState.sort_by = key
  sortState.sort_order = order
  pagination.page = 1
  void loadChannels()
}

async function openCreateDialog() {
  if (props.readOnly) return
  const seq = ++dialogOpenSeq
  editingChannel.value = null
  groupsReady.value = false
  showDialog.value = true
  const [groupsOk] = await Promise.all([
    loadGroups({ notifyOnError: true }),
    loadAllChannelsForConflict(),
  ])
  if (seq !== dialogOpenSeq) return
  if (!groupsOk) {
    showDialog.value = false
    return
  }
  groupsVersion.value += 1
  groupsReady.value = true
}

async function openEditDialog(channel: Channel, reservedSeq?: number) {
  if (props.readOnly) return
  const seq = reservedSeq ?? ++dialogOpenSeq
  editingChannel.value = channel
  groupsReady.value = false
  showDialog.value = true
  const [groupsOk] = await Promise.all([
    loadGroups({ notifyOnError: true }),
    loadAllChannelsForConflict(),
  ])
  if (seq !== dialogOpenSeq) return
  if (!groupsOk) {
    showDialog.value = false
    editingChannel.value = null
    return
  }
  groupsVersion.value += 1
  groupsReady.value = true
}

function closeDialog() {
  dialogOpenSeq++
  groupsReady.value = false
  showDialog.value = false
  editingChannel.value = null
}

async function openBillingPreviewModal() {
  if (!props.adapter.capabilities?.billingDiagnostics) return
  if (!groupsLoaded.value) {
    await loadGroups({ notifyOnError: true })
  }
  showBillingPreviewModal.value = true
}

function openPricingIntegrityModal() {
  if (!props.adapter.capabilities?.billingDiagnostics) return
  showPricingIntegrityModal.value = true
}

async function handleEditChannelFromIntegrity(channelId: number) {
  showPricingIntegrityModal.value = false
  if (!channelId || channelId <= 0) return
  try {
    const known =
      channels.value.find(item => item.id === channelId) ||
      allChannelsForConflict.value.find(item => item.id === channelId)
    const channel = known || (await props.adapter.getChannelById(channelId))
    await openEditDialog(channel)
  } catch (error) {
    appStore.showError(formatAdapterError(error, t('admin.channels.loadError', 'Failed to load channels')))
  }
}

const parseChannelQueryId = (value: unknown): number | null => {
  const raw = Array.isArray(value) ? value[0] : value
  const id = Number(raw)
  return Number.isInteger(id) && id > 0 ? id : null
}

async function consumeChannelEditQuery() {
  if (!props.adapter.handleRouteDeepLink || !route) return
  const id = parseChannelQueryId(route.query.channel)
  if (!id) return
  const seq = ++dialogOpenSeq
  const query = { ...route.query }
  delete query.channel
  void router?.replace({ path: route.path, query })
  try {
    const known =
      channels.value.find(item => item.id === id) ||
      allChannelsForConflict.value.find(item => item.id === id)
    const channel = known || (await props.adapter.getChannelById(id))
    if (seq !== dialogOpenSeq) return
    await openEditDialog(channel, seq)
  } catch (error) {
    if (seq !== dialogOpenSeq) return
    appStore.showError(formatAdapterError(error, t('admin.channels.loadError', 'Failed to load channels')))
  }
}

watch(() => route?.query?.channel, () => { void consumeChannelEditQuery() }, { immediate: true })

async function toggleChannelStatus(channel: Channel) {
  if (props.readOnly || togglingChannelIds.has(channel.id)) return
  const prevStatus = channel.status
  const newStatus = prevStatus === 'active' ? 'disabled' : 'active'
  togglingChannelIds.add(channel.id)
  channel.status = newStatus
  try {
    await props.adapter.updateChannel(channel.id, { status: newStatus })
    if (filters.status && filters.status !== newStatus) {
      await loadChannels()
    }
  } catch (error) {
    channel.status = prevStatus
    appStore.showError(formatAdapterError(error, t('admin.channels.updateError', 'Failed to update channel')))
    console.error('Error toggling channel status:', error)
  } finally {
    togglingChannelIds.delete(channel.id)
  }
}

function handleDelete(channel: Channel) {
  if (props.readOnly) return
  deletingChannel.value = channel
  showDeleteDialog.value = true
}

async function handleDuplicate(channel: Channel) {
  if (props.readOnly || !props.adapter.duplicateChannel || duplicatingChannelIds.has(channel.id)) return
  duplicatingChannelIds.add(channel.id)
  try {
    const created = await props.adapter.duplicateChannel(channel.id)
    appStore.showSuccess(
      t('admin.channels.duplicateSuccess', { name: created.name }, `Channel duplicated as "${created.name}"`),
    )
    await loadChannels()
  } catch (error: unknown) {
    if (isStepUpCancelled(error)) return
    appStore.showError(formatAdapterError(error, t('admin.channels.duplicateError', 'Failed to duplicate channel')))
  } finally {
    duplicatingChannelIds.delete(channel.id)
  }
}

function requestBatchAction(action: ChannelBatchAction) {
  if (!canBatchChannels.value || channelSelection.selectedCount.value === 0) return
  pendingBatchAction.value = action
}

async function confirmBatchAction() {
  const action = pendingBatchAction.value
  if (!action || !props.adapter.batchChannels || props.readOnly) return
  pendingBatchAction.value = null
  const ids = channelSelection.selectedIds.value
  if (ids.length === 0) return
  batchRunning.value = true
  try {
    const result = await props.adapter.batchChannels(ids, action)
    notifySubsiteBatchResult(result, appStore, t)
    if (result.success_ids.length > 0) {
      channelSelection.removeMany(result.success_ids)
    }
    await loadChannels()
  } catch (error: unknown) {
    if (isStepUpCancelled(error)) return
    appStore.showError(formatAdapterError(error, t('admin.channels.updateError', 'Failed to update channel')))
  } finally {
    batchRunning.value = false
  }
}

async function confirmDelete() {
  if (!deletingChannel.value || props.readOnly) return
  try {
    await props.adapter.deleteChannel(deletingChannel.value.id)
    appStore.showSuccess(t('admin.channels.deleteSuccess', 'Channel deleted'))
    showDeleteDialog.value = false
    deletingChannel.value = null
    await loadChannels()
  } catch (error: unknown) {
    appStore.showError(formatAdapterError(error, t('admin.channels.deleteError', 'Failed to delete channel')))
  }
}

onMounted(() => {
  void loadChannels()
  void loadGroups()
  void loadWebSearchGlobalState()
  idleChannelModalPrewarm.start()
})

onUnmounted(() => {
  dialogOpenSeq++
  clearTimeout(searchTimeout)
  abortController?.abort()
  idleChannelModalPrewarm.cancel()
})

defineExpose({
  refresh: loadChannels,
  loadChannels,
})
</script>
