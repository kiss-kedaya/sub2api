<template>
  <div class="flex min-h-0 flex-1 flex-col">
    <div
      class="flex min-h-0 flex-1 flex-col overflow-hidden"
      :class="flat ? '' : 'card'"
    >
      <IpGeoBatchToolbar :ips="rows.map((r) => r.client_ip)" @failed="emit('ipGeoBatchFailed')" />

      <DataTable
        :columns="columns"
        :data="rows"
        :loading="loading"
        clickable-rows
        server-side-sort
        default-sort-key="created_at"
        default-sort-order="desc"
        @sort="onSort"
        @rowClick="(row) => openDetail(row.id)"
      >
        <template #cell-user="{ row }">
          <div class="text-sm" @click.stop>
            <button
              v-if="row.user_id"
              type="button"
              class="text-left font-medium text-primary-600 hover:underline dark:text-primary-400"
              @click="emit('user-click', row.user_id)"
            >
              {{ row.user_email || `#${row.user_id}` }}
            </button>
            <span v-else-if="row.user_email" class="text-highlighted">{{ row.user_email }}</span>
            <span v-else class="text-dimmed">-</span>
          </div>
        </template>

        <template #cell-model="{ row }">
          <span v-if="row.model" class="text-sm font-medium text-highlighted">{{ row.model }}</span>
          <span v-else class="text-sm text-dimmed">-</span>
        </template>

        <template #cell-key_name="{ row }">
          <div class="text-sm">
            <span class="text-highlighted">{{ row.key_name || '-' }}</span>
            <span
              v-if="row.key_deleted"
              class="ml-1 inline-flex items-center rounded-sm px-1 py-px text-[10px] font-medium leading-tight bg-rose-100 text-rose-600 ring-1 ring-inset ring-rose-200 dark:bg-rose-500/20 dark:text-rose-400 dark:ring-rose-500/30"
            >{{ t('usage.errors.keyDeleted') }}</span>
          </div>
        </template>

        <template #cell-endpoint="{ row }">
          <div class="max-w-[320px] text-xs">
            <div class="wrap-anywhere text-default">
              <span class="font-medium text-muted">{{ t('usage.inbound') }}:</span>
              <span class="ml-1">{{ row.inbound_endpoint?.trim() || '-' }}</span>
            </div>
          </div>
        </template>

        <template #cell-status="{ row }">
          <span
            class="inline-flex items-center whitespace-nowrap rounded-sm px-2 py-0.5 text-xs font-medium tabular-nums"
            :class="statusClass(row.status_code)"
            :title="isClientDisconnectedStatus(row.status_code) ? t('usage.errors.status499Label') : undefined"
          >
            {{ formatStatusLabel(row.status_code) }}
          </span>
        </template>

        <template #cell-category="{ row }">
          <span class="text-sm text-highlighted">{{ formatCategoryLabel(row) }}</span>
        </template>

        <template #cell-message="{ row }">
          <span
            v-if="displayMessage(row)"
            class="block max-w-[280px] truncate text-sm text-muted"
            :title="displayMessage(row)"
          >{{ displayMessage(row) }}</span>
          <span v-else class="text-sm text-dimmed">-</span>
        </template>

        <template #cell-group="{ row }">
          <span
            v-if="row.group_name"
            class="inline-flex items-center rounded-sm px-2 py-0.5 text-xs font-medium bg-indigo-100 text-indigo-800 dark:bg-indigo-900 dark:text-indigo-200"
          >{{ row.group_name }}</span>
          <span v-else class="text-sm text-dimmed">-</span>
        </template>

        <template #cell-type="{ row }">
          <span
            v-if="requestTypeBadge(row)"
            class="inline-flex items-center rounded-sm px-2 py-0.5 text-xs font-medium"
            :class="requestTypeBadge(row)!.className"
          >{{ requestTypeBadge(row)!.label }}</span>
          <span v-else class="text-sm text-dimmed">-</span>
        </template>

        <template #cell-platform="{ row }">
          <span class="text-sm text-highlighted">{{ row.platform || '-' }}</span>
        </template>

        <template #cell-client_ip="{ row }">
          <div @click.stop>
            <div v-if="row.client_ip">
              <span class="text-sm font-mono tabular-nums text-muted">{{ row.client_ip }}</span>
              <IpGeoCell :ip="row.client_ip" />
            </div>
            <span v-else class="text-sm text-dimmed">-</span>
          </div>
        </template>

        <template #cell-created_at="{ row }">
          <span class="text-sm tabular-nums text-muted">{{ formatDateTime(row.created_at) }}</span>
        </template>

        <template #cell-user_agent="{ row }">
          <span
            v-if="row.user_agent"
            class="block max-w-[320px] truncate text-sm text-muted"
            :title="row.user_agent"
          >{{ row.user_agent }}</span>
          <span v-else class="text-sm text-dimmed">-</span>
        </template>

        <template #empty><EmptyState :message="t('usage.errors.empty')" /></template>
      </DataTable>
    </div>

    <div
      v-if="total > 0"
      :class="flat ? 'border-t border-gray-200/70 px-4 py-3 dark:border-dark-700/70' : 'flex-shrink-0'"
    >
      <Pagination
        :page="page"
        :page-size="pageSize"
        :page-size-options="pageSizeOptions"
        :total="total"
        @update:page="$emit('update:page', $event)"
        @update:pageSize="$emit('update:pageSize', $event)"
      />
    </div>

    <UserErrorDetailModal
      v-model:show="showDetail"
      :error-id="selectedId"
      :fetch-detail-fn="fetchDetailFn"
      :extra-labels="detailLabels"
    />
  </div>
</template>

<script setup lang="ts">
import { ref, computed } from 'vue'
import { useI18n } from 'vue-i18n'
import DataTable from '@/components/common/DataTable.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import Pagination from '@/components/common/Pagination.vue'
import UserErrorDetailModal, {
  type ErrorDetailExtraLabels,
  type ErrorRequestDetailRecord,
} from '@/components/user/UserErrorDetailModal.vue'
import IpGeoCell from '@/components/common/IpGeoCell.vue'
import IpGeoBatchToolbar from '@/components/common/IpGeoBatchToolbar.vue'
import { formatDateTime } from '@/utils/format'
import {
  formatErrorCategoryLabel,
  formatErrorMessageForStatus,
  formatErrorStatusLabel,
  isClientDisconnectedStatus,
  mapErrorSortKey,
  numericRequestTypeKind,
  requestTypeBadgeClass,
  requestTypeLabelKey,
  statusCodeBadgeClass,
} from '@/utils/errorBadges'
import type { UserErrorRequest } from '@/types'
import type { Column } from '@/components/common/types'

export interface ErrorRequestRow extends UserErrorRequest {
  user_id?: number
  user_email?: string
  request_id?: string
  duration_ms?: number
  is_self_operated?: boolean
  account_id?: number
  account_name?: string
  upstream_model?: string
  upstream_request_id?: string
  provider_error_code?: string
  network_error_type?: string
}

const props = defineProps<{
  rows: ErrorRequestRow[]
  total: number
  loading: boolean
  page: number
  pageSize: number
  /** 列设置:仅显示这些 key 的列;不传则全显(key 须与 allColumns 一致) */
  visibleColumnKeys?: string[]
  /** 是否在首列展示用户邮箱（用于多用户错误明细复用） */
  showUserColumn?: boolean
  userColumnLabel?: string
  fetchDetailFn?: (id: number) => Promise<ErrorRequestDetailRecord>
  detailLabels?: ErrorDetailExtraLabels
  pageSizeOptions?: number[]
  flat?: boolean
}>()

const emit = defineEmits<{
  (e: 'update:page', v: number): void
  (e: 'update:pageSize', v: number): void
  (e: 'ipGeoBatchFailed'): void
  (e: 'sort', sortBy: string, sortOrder: 'asc' | 'desc'): void
  (e: 'user-click', userId: number): void
}>()

function onSort(key: string, order: 'asc' | 'desc') {
  emit('sort', mapErrorSortKey(key), order)
}

const { t } = useI18n()

// 列序对齐用户端用量明细:(可选用户 →)Key → 模型 → 端点 → IP → 分组 → 类型 → 平台 → 分类
// → 结果(状态→消息)→ 时间 → UA(用量明细 UA 同在时间之后的尾部)
const allColumns = computed<Column[]>(() => {
  const base: Column[] = [
    { key: 'key_name', label: t('usage.errors.keyName') },
    { key: 'model', label: t('usage.errors.model'), sortable: true },
    { key: 'endpoint', label: t('usage.errors.endpoint') },
    { key: 'client_ip', label: 'IP' },
    { key: 'group', label: t('admin.usage.group') },
    { key: 'type', label: t('usage.type') },
    { key: 'platform', label: t('usage.errors.platform') },
    { key: 'category', label: t('usage.errors.category') },
    { key: 'status', label: t('usage.errors.status'), sortable: true },
    { key: 'message', label: t('usage.errors.message') },
    { key: 'created_at', label: t('usage.errors.time'), sortable: true },
    { key: 'user_agent', label: t('usage.userAgent') },
  ]
  if (props.showUserColumn) {
    return [{ key: 'user', label: props.userColumnLabel || t('admin.usage.user') }, ...base]
  }
  return base
})

const columns = computed<Column[]>(() =>
  props.visibleColumnKeys
    ? allColumns.value.filter((c) => props.visibleColumnKeys!.includes(c.key))
    : allColumns.value
)

function requestTypeBadge(row: UserErrorRequest): { label: string; className: string } | null {
  const kind = numericRequestTypeKind(row.request_type, row.stream)
  if (!kind) return null
  return { label: t(requestTypeLabelKey(kind)), className: requestTypeBadgeClass(kind) }
}

const showDetail = ref(false)
const selectedId = ref<number | null>(null)

function openDetail(id: number) {
  selectedId.value = id
  showDetail.value = true
}

const statusClass = statusCodeBadgeClass

function formatStatusLabel(code?: number | null): string {
  return formatErrorStatusLabel(code, t)
}

function formatCategoryLabel(row: UserErrorRequest): string {
  return formatErrorCategoryLabel(row.status_code, row.category, t)
}

function displayMessage(row: UserErrorRequest): string {
  return formatErrorMessageForStatus(row.status_code, row.message, t)
}
</script>
