<template>
  <div class="surface-card overflow-hidden" data-testid="subsite-self-operated-proxies-tab">
    <div class="space-y-3.5 border-b border-default p-4 sm:space-y-4 sm:p-5">
      <div class="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <div class="flex flex-wrap items-center gap-2">
          <h2 class="text-base font-semibold text-highlighted">
            {{ t('subsiteAdmin.selfOperated.proxies.title') }}
          </h2>
          <HelpTooltip
            trigger="auto"
            width-class="w-72"
            :content="t('subsiteAdmin.selfOperated.proxies.description')"
            :aria-label="t('subsiteAdmin.selfOperated.proxies.title')"
          />
          <UBadge
            :color="quotaCount >= MAX_PROXIES ? 'warning' : 'neutral'"
            variant="subtle"
            size="sm"
            class="tabular-nums"
            data-testid="self-operated-proxies-quota-badge"
            :label="t('subsiteAdmin.selfOperated.proxies.quotaBadge', { count: quotaCount, max: MAX_PROXIES })"
          />
        </div>
        <div class="flex flex-wrap items-center gap-2 sm:shrink-0">
          <UButton
            color="neutral"
            variant="outline"
            icon="i-kubai-rotate-cw"
            square
            :loading="loading"
            :disabled="loading"
            :title="t('common.refresh')"
            :aria-label="t('common.refresh')"
            data-testid="refresh-self-operated-proxies-btn"
            @click="() => loadProxies()"
          />
          <UButton
            color="primary"
            icon="i-kubai-plus"
            class="flex-1 justify-center sm:flex-none sm:shrink-0"
            :disabled="readOnly || quotaCount >= MAX_PROXIES"
            :label="t('subsiteAdmin.selfOperated.proxies.createButton')"
            data-testid="open-create-self-operated-proxy-btn"
            @click="openCreateDialog"
          />
        </div>
      </div>

      <div class="flex flex-col gap-2.5 sm:flex-row sm:items-center">
        <SearchInput
          v-model="query.search"
          class="min-w-0 flex-1"
          :placeholder="t('subsiteAdmin.selfOperated.proxies.searchPlaceholder')"
          data-testid="self-operated-proxies-search"
          @update:model-value="handleSearch"
        />
        <div class="grid grid-cols-2 gap-2 sm:contents">
          <div class="w-full sm:w-40">
            <Select
              v-model="query.protocol"
              :options="protocolFilterOptions"
              :searchable="false"
              data-testid="self-operated-proxies-protocol-filter"
              @update:model-value="handleFilter"
            />
          </div>
          <div class="w-full sm:w-36">
            <Select
              v-model="query.status"
              :options="statusFilterOptions"
              :searchable="false"
              data-testid="self-operated-proxies-status-filter"
              @update:model-value="handleFilter"
            />
          </div>
        </div>
      </div>
    </div>

    <div class="max-md:bg-elevated/35 max-md:p-3">
      <DataTable
        :columns="columns"
        :data="proxies"
        :loading="loading"
        row-key="id"
      >
        <template #cell-name="{ row }">
          <div class="min-w-0 whitespace-normal break-words">
            <div class="font-medium text-highlighted">{{ row.name }}</div>
            <div class="mt-0.5 text-[11px] text-muted tabular-nums">ID #{{ row.id }}</div>
          </div>
        </template>

        <template #cell-endpoint="{ row }">
          <div class="flex flex-wrap items-center gap-1.5 font-mono text-xs">
            <UBadge
              color="primary"
              variant="subtle"
              size="sm"
              class="uppercase"
              :label="row.protocol"
            />
            <span class="break-all text-highlighted">{{ row.host }}:{{ row.port }}</span>
          </div>
          <div v-if="row.username || row.has_password" class="mt-1 flex flex-wrap items-center gap-1.5 text-[11px] text-muted">
            <span v-if="row.username" class="truncate max-w-40">{{ row.username }}</span>
            <UBadge
              v-if="row.has_password"
              color="neutral"
              variant="subtle"
              size="sm"
              icon="i-kubai-lock"
              :label="t('subsiteAdmin.selfOperated.proxies.passwordSetBadge')"
            />
          </div>
        </template>

        <template #cell-account_count="{ row }">
          <UBadge
            :color="row.account_count > 0 ? 'primary' : 'neutral'"
            variant="subtle"
            size="sm"
            class="tabular-nums"
            :label="String(row.account_count ?? 0)"
          />
        </template>

        <template #cell-status="{ row }">
          <div class="flex flex-col items-start gap-1">
            <UBadge
              :color="statusBadgeColor(row.status)"
              variant="subtle"
              size="sm"
              :label="statusLabel(row.status)"
            />
            <span v-if="row.expires_at" class="text-[11px] text-muted tabular-nums">
              {{ formatDateTime(row.expires_at) }}
            </span>
          </div>
        </template>

        <template #cell-connectivity="{ row }">
          <div v-if="testResults[row.id]" class="flex flex-wrap items-center gap-1.5">
            <UBadge
              v-if="testResults[row.id].success"
              color="success"
              variant="subtle"
              size="sm"
              class="gap-1 tabular-nums"
            >
              <span v-if="testResults[row.id].country_code || testResults[row.id].country">
                {{ testResults[row.id].country_code || testResults[row.id].country }}
              </span>
              <span v-if="testResults[row.id].latency_ms !== undefined">
                {{ testResults[row.id].latency_ms }}ms
              </span>
            </UBadge>
            <UBadge
              v-else
              color="error"
              variant="subtle"
              size="sm"
              :title="testResults[row.id].message"
              :label="t('subsiteAdmin.selfOperated.proxies.testFailed')"
            />
            <span v-if="testResults[row.id].success && testResults[row.id].ip_address" class="font-mono text-[11px] text-muted">
              {{ testResults[row.id].ip_address }}
            </span>
          </div>
          <span v-else class="text-xs text-muted">-</span>
        </template>

        <template #cell-actions="{ row }">
          <div class="flex items-center justify-end gap-1">
            <UButton
              size="xs"
              color="neutral"
              variant="ghost"
              icon="i-kubai-play"
              square
              :loading="testingIds.has(row.id)"
              :disabled="readOnly || testingIds.has(row.id)"
              :title="t('subsiteAdmin.selfOperated.proxies.testButton')"
              :aria-label="t('subsiteAdmin.selfOperated.proxies.testButton')"
              :data-testid="`test-self-operated-proxy-${row.id}`"
              @click="handleTestProxy(row)"
            />
            <UButton
              size="xs"
              color="neutral"
              variant="ghost"
              icon="i-kubai-pencil"
              square
              :disabled="readOnly"
              :title="t('common.edit')"
              :aria-label="t('common.edit')"
              :data-testid="`edit-self-operated-proxy-${row.id}`"
              @click="openEditDialog(row)"
            />
            <UButton
              size="xs"
              color="error"
              variant="ghost"
              icon="i-kubai-trash"
              square
              :disabled="readOnly || row.account_count > 0"
              :title="row.account_count > 0 ? t('subsiteAdmin.selfOperated.proxies.deleteInUseHint') : t('common.delete')"
              :aria-label="t('common.delete')"
              :data-testid="`delete-self-operated-proxy-${row.id}`"
              @click="pendingDeleteProxy = row"
            />
          </div>
        </template>

        <template #empty>
          <EmptyState
            icon="i-kubai-globe"
            :title="t('subsiteAdmin.selfOperated.proxies.empty')"
            :action-text="readOnly || quotaCount >= MAX_PROXIES ? undefined : t('subsiteAdmin.selfOperated.proxies.createButton')"
            @action="openCreateDialog"
          />
        </template>
      </DataTable>
    </div>

    <div v-if="total > 0" class="flex justify-end border-t border-default px-4 py-3 sm:px-5">
      <Pagination
        :page="query.page"
        :total="total"
        :page-size="query.page_size"
        @update:page="handlePageChange"
        @update:page-size="handlePageSizeChange"
      />
    </div>

    <!-- Create / Edit Static Proxy Dialog -->
    <BaseDialog
      :show="dialogOpen"
      width="normal"
      :title="editingProxy ? t('subsiteAdmin.selfOperated.proxies.editTitle') : t('subsiteAdmin.selfOperated.proxies.createTitle')"
      @close="closeDialog"
    >
      <form id="self-operated-proxy-form" class="space-y-4" @submit.prevent="handleSubmit">
        <UFormField :label="t('subsiteAdmin.selfOperated.proxies.nameLabel')" required>
          <UInput
            v-model="form.name"
            class="w-full"
            maxlength="100"
            :placeholder="t('subsiteAdmin.selfOperated.proxies.namePlaceholder')"
            data-testid="self-operated-proxy-name-input"
          />
        </UFormField>

        <div class="grid grid-cols-1 gap-3 sm:grid-cols-3">
          <UFormField :label="t('subsiteAdmin.selfOperated.proxies.protocolLabel')" required>
            <Select
              v-model="form.protocol"
              :options="protocolFormOptions"
              :searchable="false"
              data-testid="self-operated-proxy-protocol-select"
            />
          </UFormField>
          <HintFormField
            :label="t('subsiteAdmin.selfOperated.proxies.hostLabel')"
            :hint="t('subsiteAdmin.selfOperated.proxies.hostSecurityHint')"
            hint-width-class="w-72"
            class="sm:col-span-2"
            required
          >
            <UInput
              v-model="form.host"
              class="w-full font-mono"
              maxlength="255"
              :placeholder="t('subsiteAdmin.selfOperated.proxies.hostPlaceholder')"
              data-testid="self-operated-proxy-host-input"
            />
          </HintFormField>
        </div>

        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <UFormField :label="t('subsiteAdmin.selfOperated.proxies.portLabel')" required>
            <UInput
              v-model.number="form.port"
              type="number"
              min="1"
              max="65535"
              step="1"
              class="w-full font-mono"
              data-testid="self-operated-proxy-port-input"
            />
          </UFormField>
          <UFormField v-if="editingProxy" :label="t('subsiteAdmin.selfOperated.proxies.statusLabel')">
            <Select
              v-model="form.status"
              :options="statusFormOptions"
              :searchable="false"
              data-testid="self-operated-proxy-status-select"
            />
          </UFormField>
        </div>

        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <UFormField :label="t('subsiteAdmin.selfOperated.proxies.usernameLabel')">
            <UInput
              v-model="form.username"
              class="w-full"
              maxlength="100"
              autocomplete="off"
              :placeholder="t('subsiteAdmin.selfOperated.proxies.usernamePlaceholder')"
              data-testid="self-operated-proxy-username-input"
            />
          </UFormField>
          <UFormField :label="t('subsiteAdmin.selfOperated.proxies.passwordLabel')">
            <div class="flex items-center gap-1.5">
              <UInput
                v-model="form.password"
                :type="showPassword ? 'text' : 'password'"
                class="w-full"
                maxlength="512"
                autocomplete="new-password"
                :disabled="form.clear_password"
                :placeholder="editingProxy?.has_password ? t('subsiteAdmin.selfOperated.proxies.passwordKeepPlaceholder') : t('subsiteAdmin.selfOperated.proxies.passwordPlaceholder')"
                data-testid="self-operated-proxy-password-input"
              />
              <UButton
                type="button"
                color="neutral"
                variant="outline"
                square
                :icon="showPassword ? 'i-kubai-eye-off' : 'i-kubai-eye'"
                :aria-label="showPassword ? t('subsiteAdmin.selfOperated.proxies.hidePassword') : t('subsiteAdmin.selfOperated.proxies.showPassword')"
                @click="showPassword = !showPassword"
              />
            </div>
          </UFormField>
        </div>

        <div v-if="editingProxy?.has_password" class="space-y-2">
          <UCheckbox
            v-model="form.clear_password"
            :label="t('subsiteAdmin.selfOperated.proxies.clearPasswordLabel')"
            data-testid="self-operated-proxy-clear-password"
            @update:model-value="(v: boolean | 'indeterminate') => { if (v === true) form.password = '' }"
          />
          <div
            v-if="originChangedOnEdit && !form.password && !form.clear_password"
            class="flex items-start gap-2 rounded-xl border border-warning/40 bg-warning/10 p-3 text-xs text-warning"
            data-testid="self-operated-proxy-origin-warning"
          >
            <UIcon name="i-kubai-shield-alert" class="mt-0.5 size-4 shrink-0" />
            <span>{{ t('subsiteAdmin.selfOperated.proxies.originChangePasswordWarning') }}</span>
          </div>
        </div>

        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <UFormField :label="t('subsiteAdmin.selfOperated.proxies.fallbackModeLabel')">
            <Select
              v-model="form.fallback_mode"
              :options="fallbackModeOptions"
              :searchable="false"
              data-testid="self-operated-proxy-fallback-select"
            />
          </UFormField>
          <UFormField v-if="form.fallback_mode === 'proxy'" :label="t('subsiteAdmin.selfOperated.proxies.backupProxyLabel')" required>
            <Select
              v-model="form.backup_proxy_id"
              :options="backupProxyOptions"
              :searchable="false"
              data-testid="self-operated-proxy-backup-select"
            />
          </UFormField>
        </div>

        <!-- Preview Test Strip -->
        <div class="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-default bg-elevated/40 px-3.5 py-2.5">
          <div class="min-w-0 flex-1 text-xs">
            <template v-if="previewTestResult">
              <div class="flex flex-wrap items-center gap-1.5">
                <UBadge
                  :color="previewTestResult.success ? 'success' : 'error'"
                  variant="subtle"
                  size="sm"
                  :label="previewTestResult.success ? t('subsiteAdmin.selfOperated.proxies.testPassed') : t('subsiteAdmin.selfOperated.proxies.testFailed')"
                />
                <span v-if="previewTestResult.success && previewTestResult.latency_ms !== undefined" class="tabular-nums text-highlighted">
                  {{ previewTestResult.latency_ms }}ms
                </span>
                <span v-if="previewTestResult.success && (previewTestResult.country_code || previewTestResult.country)" class="text-muted">
                  {{ previewTestResult.country_code || previewTestResult.country }}
                </span>
                <span v-if="previewTestResult.success && previewTestResult.ip_address" class="font-mono text-muted">
                  {{ previewTestResult.ip_address }}
                </span>
                <span v-if="!previewTestResult.success" class="text-error">
                  {{ previewTestResult.message }}
                </span>
              </div>
            </template>
            <span v-else class="text-muted">
              {{ t('subsiteAdmin.selfOperated.proxies.previewTestHint') }}
            </span>
          </div>
          <UButton
            type="button"
            size="xs"
            color="neutral"
            variant="outline"
            icon="i-kubai-activity"
            :loading="previewTesting"
            :disabled="previewTesting || !form.host.trim() || !isValidPort"
            :label="t('subsiteAdmin.selfOperated.proxies.testButton')"
            data-testid="self-operated-proxy-preview-test-btn"
            @click="handlePreviewTest"
          />
        </div>
      </form>

      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="closeDialog" />
          <UButton
            type="submit"
            form="self-operated-proxy-form"
            color="primary"
            :loading="saving"
            :disabled="readOnly || saving || !canSubmit"
            :label="t('common.save')"
            data-testid="self-operated-proxy-submit-btn"
          />
        </div>
      </template>
    </BaseDialog>

    <ConfirmDialog
      :show="Boolean(pendingDeleteProxy)"
      :title="t('common.delete')"
      :message="pendingDeleteProxy ? t('subsiteAdmin.selfOperated.proxies.deleteConfirm', { name: pendingDeleteProxy.name }) : ''"
      :confirm-text="t('common.delete')"
      :cancel-text="t('common.cancel')"
      danger
      @cancel="pendingDeleteProxy = null"
      @confirm="confirmDelete"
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
import HintFormField from '@/components/common/HintFormField.vue'
import Pagination from '@/components/common/Pagination.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import Select from '@/components/common/Select.vue'
import type { Column } from '@/components/common/types'
import { useAppStore } from '@/stores'
import { formatDateTime } from '@/utils/format'
import { isStepUpCancelled } from '@/utils/stepUpErrors'
import { extractSubsiteErrorMessage } from '@/utils/subsiteFormat'
import {
  subsiteAdminAPI,
  type SubsiteSelfOperatedProxy,
  type SubsiteSelfOperatedProxyFallbackMode,
  type SubsiteSelfOperatedProxyProtocol,
  type SubsiteSelfOperatedProxyTestResult,
} from '@/api/subsiteAdmin'

const MAX_PROXIES = 20

const props = withDefaults(defineProps<{ readOnly?: boolean }>(), {
  readOnly: false,
})

const emit = defineEmits<{
  'proxies-mutated': []
}>()

const { t } = useI18n()
const appStore = useAppStore()

const loaded = ref(false)
const loading = ref(false)
const saving = ref(false)
const proxies = ref<SubsiteSelfOperatedProxy[]>([])
const total = ref(0)
const quotaCount = ref(0)
const activeProxyPool = ref<SubsiteSelfOperatedProxy[]>([])

const query = reactive({
  page: 1,
  page_size: 20,
  protocol: '',
  status: '',
  search: '',
})

let searchTimer: ReturnType<typeof setTimeout> | null = null
const testResults = reactive<Record<number, SubsiteSelfOperatedProxyTestResult>>({})
const testingIds = reactive(new Set<number>())

const dialogOpen = ref(false)
const editingProxy = ref<SubsiteSelfOperatedProxy | null>(null)
const pendingDeleteProxy = ref<SubsiteSelfOperatedProxy | null>(null)
const showPassword = ref(false)
const previewTesting = ref(false)
const previewTestResult = ref<SubsiteSelfOperatedProxyTestResult | null>(null)

const form = reactive({
  name: '',
  protocol: 'socks5h' as SubsiteSelfOperatedProxyProtocol,
  host: '',
  port: 1080,
  username: '',
  password: '',
  clear_password: false,
  status: 'active' as 'active' | 'inactive',
  fallback_mode: 'none' as SubsiteSelfOperatedProxyFallbackMode,
  backup_proxy_id: null as number | null,
})

const columns = computed<Column[]>(() => [
  { key: 'name', label: t('subsiteAdmin.selfOperated.proxies.columns.name') },
  { key: 'endpoint', label: t('subsiteAdmin.selfOperated.proxies.columns.endpoint') },
  { key: 'account_count', label: t('subsiteAdmin.selfOperated.proxies.columns.accounts') },
  { key: 'status', label: t('subsiteAdmin.selfOperated.proxies.columns.status') },
  { key: 'connectivity', label: t('subsiteAdmin.selfOperated.proxies.columns.connectivity') },
  { key: 'actions', label: t('subsiteAdmin.selfOperated.proxies.columns.actions') },
])

const STATIC_PROTOCOLS: SubsiteSelfOperatedProxyProtocol[] = ['socks5h', 'socks5', 'https', 'http']

const protocolFilterOptions = computed(() => [
  { value: '', label: t('subsiteAdmin.selfOperated.proxies.protocolAll') },
  ...STATIC_PROTOCOLS.map((p) => ({ value: p, label: p.toUpperCase() })),
])

const protocolFormOptions = computed(() =>
  STATIC_PROTOCOLS.map((p) => ({ value: p, label: p.toUpperCase() })),
)

const statusFilterOptions = computed(() => [
  { value: '', label: t('subsiteAdmin.selfOperated.proxies.statusAll') },
  { value: 'active', label: t('subsiteAdmin.selfOperated.proxies.statusActive') },
  { value: 'inactive', label: t('subsiteAdmin.selfOperated.proxies.statusInactive') },
  { value: 'expired', label: t('subsiteAdmin.selfOperated.proxies.statusExpired') },
])

const statusFormOptions = computed(() => [
  { value: 'active', label: t('subsiteAdmin.selfOperated.proxies.statusActive') },
  { value: 'inactive', label: t('subsiteAdmin.selfOperated.proxies.statusInactive') },
])

const fallbackModeOptions = computed(() => [
  { value: 'none', label: t('subsiteAdmin.selfOperated.proxies.fallbackModes.none') },
  { value: 'direct', label: t('subsiteAdmin.selfOperated.proxies.fallbackModes.direct') },
  { value: 'proxy', label: t('subsiteAdmin.selfOperated.proxies.fallbackModes.proxy') },
])

const backupProxyOptions = computed(() =>
  activeProxyPool.value
    .filter((p) => !editingProxy.value || p.id !== editingProxy.value.id)
    .map((p) => ({
      value: p.id,
      label: `${p.name} (${p.protocol}://${p.host}:${p.port})`,
    })),
)

const isValidPort = computed(() => {
  const n = Number(form.port)
  return Number.isInteger(n) && n >= 1 && n <= 65535
})

const originChangedOnEdit = computed(() => {
  const orig = editingProxy.value
  if (!orig) return false
  return (
    orig.protocol.toLowerCase() !== form.protocol.toLowerCase() ||
    orig.host.trim().toLowerCase() !== form.host.trim().toLowerCase() ||
    orig.port !== Number(form.port)
  )
})

const canSubmit = computed(() => {
  if (!form.name.trim() || !form.host.trim() || !isValidPort.value) return false
  if (form.fallback_mode === 'proxy' && !form.backup_proxy_id) return false
  return true
})

function statusBadgeColor(status: string): 'success' | 'neutral' | 'error' {
  if (status === 'active') return 'success'
  if (status === 'expired') return 'error'
  return 'neutral'
}

function statusLabel(status: string): string {
  if (status === 'active') return t('subsiteAdmin.selfOperated.proxies.statusActive')
  if (status === 'expired') return t('subsiteAdmin.selfOperated.proxies.statusExpired')
  return t('subsiteAdmin.selfOperated.proxies.statusInactive')
}

async function loadProxies() {
  loading.value = true
  try {
    const res = await subsiteAdminAPI.listSelfOperatedProxies({
      page: query.page,
      page_size: query.page_size,
      protocol: query.protocol || undefined,
      status: query.status || undefined,
      search: query.search.trim() || undefined,
    })
    proxies.value = res.items ?? []
    total.value = res.total ?? 0
    if (!query.protocol && !query.status && !query.search.trim()) {
      quotaCount.value = total.value
    }
    loaded.value = true
  } catch (error) {
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    loading.value = false
  }
}

async function loadActiveProxyPool() {
  try {
    activeProxyPool.value = await subsiteAdminAPI.listAllSelfOperatedProxies()
  } catch {
    // Non-blocking for dialog backup dropdown
  }
}

function handleSearch() {
  if (searchTimer) clearTimeout(searchTimer)
  searchTimer = setTimeout(() => {
    query.page = 1
    void loadProxies()
  }, 250)
}

function handleFilter() {
  query.page = 1
  void loadProxies()
}

function handlePageChange(nextPage: number) {
  query.page = nextPage
  void loadProxies()
}

function handlePageSizeChange(nextSize: number) {
  query.page_size = nextSize
  query.page = 1
  void loadProxies()
}

function openCreateDialog() {
  if (props.readOnly) return
  editingProxy.value = null
  form.name = ''
  form.protocol = 'socks5h'
  form.host = ''
  form.port = 1080
  form.username = ''
  form.password = ''
  form.clear_password = false
  form.status = 'active'
  form.fallback_mode = 'none'
  form.backup_proxy_id = null
  showPassword.value = false
  previewTestResult.value = null
  dialogOpen.value = true
  void loadActiveProxyPool()
}

function openEditDialog(row: SubsiteSelfOperatedProxy) {
  if (props.readOnly) return
  editingProxy.value = row
  form.name = row.name
  form.protocol = STATIC_PROTOCOLS.includes(row.protocol as SubsiteSelfOperatedProxyProtocol)
    ? (row.protocol as SubsiteSelfOperatedProxyProtocol)
    : 'socks5h'
  form.host = row.host
  form.port = row.port
  form.username = row.username ?? ''
  form.password = ''
  form.clear_password = false
  form.status = row.status === 'active' ? 'active' : 'inactive'
  form.fallback_mode =
    row.fallback_mode === 'proxy' || row.fallback_mode === 'direct' ? row.fallback_mode : 'none'
  form.backup_proxy_id = row.backup_proxy_id ?? null
  showPassword.value = false
  previewTestResult.value = null
  dialogOpen.value = true
  void loadActiveProxyPool()
}

function closeDialog() {
  dialogOpen.value = false
  editingProxy.value = null
  previewTestResult.value = null
}

async function handleSubmit() {
  if (props.readOnly || saving.value || !canSubmit.value) return
  saving.value = true
  try {
    if (editingProxy.value) {
      await subsiteAdminAPI.updateSelfOperatedProxy(editingProxy.value.id, {
        name: form.name.trim(),
        protocol: form.protocol,
        host: form.host.trim(),
        port: Number(form.port),
        username: form.username.trim(),
        ...(form.password ? { password: form.password } : {}),
        clear_password: form.clear_password,
        status: form.status,
        fallback_mode: form.fallback_mode,
        backup_proxy_id: form.fallback_mode === 'proxy' ? form.backup_proxy_id : null,
      })
      appStore.showSuccess(t('subsiteAdmin.selfOperated.proxies.updateSuccess'))
    } else {
      await subsiteAdminAPI.createSelfOperatedProxy({
        name: form.name.trim(),
        protocol: form.protocol,
        host: form.host.trim(),
        port: Number(form.port),
        username: form.username.trim() || undefined,
        password: form.password || undefined,
        fallback_mode: form.fallback_mode,
        backup_proxy_id: form.fallback_mode === 'proxy' ? form.backup_proxy_id : null,
      })
      appStore.showSuccess(t('subsiteAdmin.selfOperated.proxies.createSuccess'))
    }
    closeDialog()
    emit('proxies-mutated')
    await Promise.all([loadProxies(), loadActiveProxyPool()])
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    saving.value = false
  }
}

async function handleTestProxy(row: SubsiteSelfOperatedProxy) {
  if (props.readOnly || testingIds.has(row.id)) return
  testingIds.add(row.id)
  try {
    const result = await subsiteAdminAPI.testSelfOperatedProxy(row.id)
    testResults[row.id] = result
    if (result.success) {
      appStore.showSuccess(t('subsiteAdmin.selfOperated.proxies.testSuccess', { latency: result.latency_ms ?? 0 }))
    } else {
      appStore.showError(result.message || t('subsiteAdmin.selfOperated.proxies.testFailed'))
    }
  } catch (error) {
    if (isStepUpCancelled(error)) return
    const msg = extractSubsiteErrorMessage(error, t('subsiteAdmin.selfOperated.proxies.testFailed'), t)
    testResults[row.id] = { success: false, message: msg }
    appStore.showError(msg)
  } finally {
    testingIds.delete(row.id)
  }
}

async function handlePreviewTest() {
  if (previewTesting.value || !form.host.trim() || !isValidPort.value) return
  previewTesting.value = true
  previewTestResult.value = null
  try {
    const canReuseSavedId =
      editingProxy.value &&
      !originChangedOnEdit.value &&
      !form.password &&
      !form.clear_password &&
      form.username.trim() === (editingProxy.value.username ?? '')
    const result = canReuseSavedId
      ? await subsiteAdminAPI.testSelfOperatedProxy(editingProxy.value!.id)
      : await subsiteAdminAPI.testSelfOperatedProxyPreview({
          protocol: form.protocol,
          host: form.host.trim(),
          port: Number(form.port),
          username: form.username.trim() || undefined,
          password: form.clear_password ? undefined : form.password || undefined,
        })
    previewTestResult.value = result
  } catch (error) {
    if (isStepUpCancelled(error)) return
    const msg = extractSubsiteErrorMessage(error, t('subsiteAdmin.selfOperated.proxies.testFailed'), t)
    previewTestResult.value = { success: false, message: msg }
  } finally {
    previewTesting.value = false
  }
}

async function confirmDelete() {
  const target = pendingDeleteProxy.value
  if (!target || props.readOnly) return
  pendingDeleteProxy.value = null
  try {
    await subsiteAdminAPI.deleteSelfOperatedProxy(target.id)
    appStore.showSuccess(t('subsiteAdmin.selfOperated.proxies.deleteSuccess'))
    emit('proxies-mutated')
    await Promise.all([loadProxies(), loadActiveProxyPool()])
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  }
}

async function ensureLoaded() {
  if (!loaded.value) {
    await loadProxies()
  }
}

async function refresh() {
  await loadProxies()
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
  refresh,
})
</script>
