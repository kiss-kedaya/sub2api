<template>
  <div class="flex h-full min-h-0 flex-col">
    <div class="flex min-h-0 flex-1 flex-col overflow-hidden" :class="flat ? '' : 'card'">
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
        @rowClick="(row) => emit('openErrorDetail', row.id)"
      >
        <template #cell-created_at="{ row }">
          <span
            class="tabular-nums text-sm text-muted"
            :title="row.request_id || row.client_request_id"
          >{{ formatDateTime(row.created_at) }}</span>
        </template>

        <template #cell-type="{ row }">
          <span class="inline-flex items-center rounded-sm px-2 py-0.5 text-xs font-medium" :class="getTypeBadge(row).className">
            {{ getTypeBadge(row).label }}
          </span>
        </template>

        <template #cell-endpoint="{ row }">
          <div class="max-w-[320px] space-y-1 text-xs">
            <div class="wrap-anywhere text-default">
              <span class="font-medium text-muted">{{ t('usage.inbound') }}:</span>
              <span class="ml-1">{{ row.inbound_endpoint?.trim() || '-' }}</span>
            </div>
            <div v-if="row.upstream_endpoint" class="wrap-anywhere text-default">
              <span class="font-medium text-muted">{{ t('usage.upstream') }}:</span>
              <span class="ml-1">{{ row.upstream_endpoint?.trim() || '-' }}</span>
            </div>
          </div>
        </template>

        <template #cell-platform="{ row }">
          <span class="text-sm text-highlighted">{{ row.platform || '-' }}</span>
        </template>

        <template #cell-model="{ row }">
          <div v-if="hasModelMapping(row)" class="space-y-0.5 text-xs">
            <div class="wrap-anywhere font-medium text-highlighted">{{ row.requested_model }}</div>
            <div class="wrap-anywhere text-muted"><span class="mr-0.5">↳</span>{{ row.upstream_model }}</div>
          </div>
          <span v-else-if="displayModel(row)" class="text-sm font-medium text-highlighted">{{ displayModel(row) }}</span>
          <span v-else class="text-sm text-dimmed">-</span>
        </template>

        <template #cell-group="{ row }">
          <span
            v-if="row.group_id"
            class="inline-flex items-center rounded-sm bg-indigo-100 px-2 py-0.5 text-xs font-medium tabular-nums text-indigo-800 dark:bg-indigo-900 dark:text-indigo-200"
            :title="t('admin.ops.errorLog.id') + ' ' + row.group_id"
          >
            {{ row.group_name || '#' + row.group_id }}
          </span>
          <span v-else class="text-sm text-dimmed">-</span>
        </template>

        <template #cell-user="{ row }">
          <div v-if="row.user_id" class="text-sm">
            <button
              v-if="userClickable && row.user_email"
              type="button"
              class="font-medium text-primary underline decoration-dashed underline-offset-2 transition-colors duration-150 [@media(hover:hover)_and_(pointer:fine)]:hover:text-primary/80 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
              :title="t('admin.usage.clickToViewBalance')"
              @click.stop="emit('userClick', row.user_id, row.user_email)"
            >
              {{ row.user_email }}
            </button>
            <span v-else class="font-medium text-highlighted">{{ row.user_email || '-' }}</span>
            <span class="ml-1 tabular-nums text-muted">#{{ row.user_id }}</span>
          </div>
          <span v-else class="text-sm text-dimmed">-</span>
        </template>

        <template #cell-api_key="{ row }">
          <div v-if="row.api_key_id || row.api_key_name" class="text-sm tabular-nums">
            <span class="text-highlighted">{{ row.api_key_name || '#' + row.api_key_id }}</span>
            <span
              v-if="row.api_key_deleted"
              class="ml-1 inline-flex items-center rounded-sm bg-rose-100 px-1 py-px text-[10px] font-medium leading-tight text-rose-600 ring-1 ring-inset ring-rose-200 dark:bg-rose-500/20 dark:text-rose-400 dark:ring-rose-500/30"
            >{{ t('admin.ops.errorLog.keyDeletedBadge') }}</span>
          </div>
          <span v-else class="text-sm text-dimmed">-</span>
        </template>

        <template #cell-account="{ row }">
          <span
            v-if="row.account_id"
            class="tabular-nums text-sm text-highlighted"
            :title="t('admin.ops.errorLog.accountId') + ' ' + row.account_id"
          >{{ row.account_name || '#' + row.account_id }}</span>
          <span v-else class="text-sm text-dimmed">-</span>
        </template>

        <template #cell-category="{ row }">
          <span class="text-sm text-highlighted">
            {{ formatCategoryLabel(row) }}
          </span>
        </template>

        <template #cell-status="{ row }">
          <div class="flex flex-wrap items-center gap-1.5">
            <span class="inline-flex items-center whitespace-nowrap rounded-sm px-2 py-0.5 text-xs font-medium tabular-nums" :class="getStatusClass(row.status_code)">
              {{ formatStatusLabel(row.status_code) }}
            </span>
            <span
              v-if="row.severity"
              :class="['rounded-sm px-1.5 py-0.5 text-[10px] font-medium', getSeverityClass(row.severity)]"
            >{{ row.severity }}</span>
            <span
              v-if="row.request_type != null && row.request_type > 0"
              class="inline-flex items-center rounded-sm bg-elevated px-2 py-0.5 text-xs font-medium text-default"
            >{{ formatRequestType(row.request_type) }}</span>
            <span
              v-if="row.provider_error_code"
              data-testid="error-log-provider-code"
              class="inline-flex max-w-[140px] items-center truncate rounded-sm bg-amber-50 px-1.5 py-0.5 font-mono text-[10px] font-medium text-amber-800 ring-1 ring-inset ring-amber-200 dark:bg-amber-500/15 dark:text-amber-300 dark:ring-amber-500/30"
              :title="row.provider_error_code"
            >{{ row.provider_error_code }}</span>
            <span
              v-if="row.network_error_type"
              data-testid="error-log-network-error"
              class="inline-flex items-center rounded-sm bg-rose-50 px-1.5 py-0.5 font-mono text-[10px] font-medium text-rose-700 ring-1 ring-inset ring-rose-200 dark:bg-rose-500/15 dark:text-rose-300 dark:ring-rose-500/30"
            >{{ row.network_error_type }}</span>
            <span
              v-if="row.duration_ms != null && row.duration_ms > 0"
              data-testid="error-log-duration"
              class="inline-flex items-center rounded-sm bg-elevated px-1.5 py-0.5 font-mono text-[10px] font-medium tabular-nums text-muted"
            >{{ formatDurationMs(row.duration_ms) }}</span>
          </div>
        </template>

        <template #cell-message="{ row }">
          <span
            v-if="displayMessage(row)"
            class="block max-w-[280px] truncate text-sm text-muted"
            :title="row.message || displayMessage(row)"
          >{{ displayMessage(row) }}</span>
          <span v-else class="text-sm text-dimmed">-</span>
        </template>

        <template #cell-request_id="{ row }">
          <div v-if="requestIdEntries(row).length > 0" class="flex flex-col items-start gap-1">
            <OpsCopyableId
              v-for="entry in requestIdEntries(row)"
              :key="entry.key"
              :value="entry.value"
              :prefix-badge="entry.prefixBadge"
              :title-prefix="entry.titlePrefix"
              :copied-message="t('admin.ops.errorLog.requestIdCopied')"
              :test-id="entry.testId"
            />
          </div>
          <span v-else class="text-sm text-dimmed">—</span>
        </template>

        <template #cell-upstream_request_id="{ row }">
          <OpsCopyableId
            :value="row.upstream_request_id"
            tone="upstream"
            :title-prefix="t('admin.ops.errorLog.upstreamRequestId')"
            :copied-message="t('admin.ops.errorLog.upstreamRequestIdCopied')"
            test-id="error-log-upstream-request-id"
          />
        </template>

        <template #cell-user_agent="{ row }">
          <span
            v-if="row.user_agent"
            class="block max-w-[320px] truncate text-sm text-muted"
            :title="row.user_agent"
          >{{ row.user_agent }}</span>
          <span v-else class="text-sm text-dimmed">-</span>
        </template>

        <template #cell-client_ip="{ row }">
          <div @click.stop>
            <div v-if="row.client_ip">
              <span class="font-mono text-sm tabular-nums text-muted">{{ row.client_ip }}</span>
              <IpGeoCell :ip="row.client_ip" />
            </div>
            <span v-else class="text-sm text-dimmed">-</span>
          </div>
        </template>

        <template #cell-actions="{ row }">
          <button
            type="button"
            class="inline-flex min-h-11 min-w-11 sm:min-h-0 sm:min-w-0 items-center justify-center rounded-sm p-1 text-dimmed transition-colors duration-150 active:scale-[0.97] [@media(hover:hover)_and_(pointer:fine)]:hover:bg-elevated [@media(hover:hover)_and_(pointer:fine)]:hover:text-primary focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
            :aria-label="t('admin.ops.errorLog.details')"
            :title="t('admin.ops.errorLog.details')"
            @click.stop="emit('openErrorDetail', row.id)"
          >
            <svg class="h-4 w-4" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M9 12h6m-6 4h6m2 5H7a2 2 0 01-2-2V5a2 2 0 012-2h5.586a1 1 0 01.707.293l5.414 5.414a1 1 0 01.293.707V19a2 2 0 01-2 2z" /></svg>
          </button>
        </template>

        <template #empty><EmptyState :message="t('admin.ops.errorLog.noErrors')" /></template>
      </DataTable>
    </div>

    <div class="flex-shrink-0">
      <Pagination
        v-if="total > 0"
        :total="total"
        :page="page"
        :page-size="pageSize"
        @update:page="emit('update:page', $event)"
        @update:pageSize="emit('update:pageSize', $event)"
      />
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import DataTable from '@/components/common/DataTable.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import Pagination from '@/components/common/Pagination.vue'
import IpGeoCell from '@/components/common/IpGeoCell.vue'
import IpGeoBatchToolbar from '@/components/common/IpGeoBatchToolbar.vue'
import OpsCopyableId from './OpsCopyableId.vue'
import type { OpsErrorLog } from '@/api/admin/ops'
import type { Column } from '@/components/common/types'
import { getSeverityClass, formatDateTime } from '../utils/opsFormatters'
import { mapErrorCategory } from '@/utils/errorCategory'
import {
  formatErrorCategoryLabel,
  formatErrorMessageForStatus,
  formatErrorStatusLabel,
  mapErrorSortKey,
  statusCodeBadgeClass,
} from '@/utils/errorBadges'
import { buildErrorLogColumns } from '@/utils/errorLogColumns'

const { t } = useI18n()

const allColumns = computed<Column[]>(() => buildErrorLogColumns(t))

// 传入 visibleColumnKeys 时按其过滤(列设置);未传则全量(Ops 弹窗等使用方)
const columns = computed<Column[]>(() => {
  const visibleColumns = props.visibleColumnKeys
    ? allColumns.value.filter((c) => props.visibleColumnKeys!.includes(c.key))
    : allColumns.value
  if (!props.summaryFirst) return visibleColumns

  return [
    ...visibleColumns.filter((c) => c.key === 'created_at'),
    ...visibleColumns.filter((c) => c.key === 'message'),
    ...visibleColumns.filter((c) => c.key !== 'created_at' && c.key !== 'message'),
  ]
})

function isUpstreamRow(log: OpsErrorLog): boolean {
  const phase = String(log.phase || '').toLowerCase()
  const owner = String(log.error_owner || '').toLowerCase()
  return phase === 'upstream' && owner === 'provider'
}

function hasModelMapping(log: OpsErrorLog): boolean {
  const requested = String(log.requested_model || '').trim()
  const upstream = String(log.upstream_model || '').trim()
  return !!requested && !!upstream && requested !== upstream
}

function displayModel(log: OpsErrorLog): string {
  const upstream = String(log.upstream_model || '').trim()
  if (upstream) return upstream
  const requested = String(log.requested_model || '').trim()
  if (requested) return requested
  return String(log.model || '').trim()
}

interface RequestIdEntry {
  key: 'request' | 'client'
  value: string
  prefixBadge?: string
  titlePrefix: string
  testId: string
}

function requestIdEntries(log: OpsErrorLog): RequestIdEntry[] {
  const entries: RequestIdEntry[] = []
  const reqId = String(log.request_id || '').trim()
  const clientReqId = String(log.client_request_id || '').trim()
  if (reqId) {
    entries.push({
      key: 'request',
      value: reqId,
      titlePrefix: t('admin.ops.errorLog.requestId'),
      testId: 'error-log-request-id'
    })
  }
  if (clientReqId && clientReqId !== reqId) {
    entries.push({
      key: 'client',
      value: clientReqId,
      prefixBadge: 'CLI',
      titlePrefix: t('admin.ops.errorLog.clientRequestId'),
      testId: 'error-log-client-request-id'
    })
  }
  return entries
}

function formatRequestType(type: number | null | undefined): string {
  switch (type) {
    case 1: return t('admin.ops.errorLog.requestTypeSync')
    case 2: return t('admin.ops.errorLog.requestTypeStream')
    case 3: return t('admin.ops.errorLog.requestTypeWs')
    default: return ''
  }
}

function formatDurationMs(ms: number | null | undefined): string {
  if (ms == null || !Number.isFinite(ms) || ms <= 0) return ''
  if (ms < 1000) return `${Math.round(ms)}ms`
  return `${(ms / 1000).toFixed(2)}s`
}

// 徽章配色对齐用量明细(UsageTable)的 bg-X-100/text-X-800 体系
function getTypeBadge(log: OpsErrorLog): { label: string; className: string } {
  const phase = String(log.phase || '').toLowerCase()
  const owner = String(log.error_owner || '').toLowerCase()

  if (isUpstreamRow(log)) {
    return { label: t('admin.ops.errorLog.typeUpstream'), className: 'bg-red-100 text-red-800 dark:bg-red-900 dark:text-red-200' }
  }
  if (phase === 'request' && owner === 'client') {
    return { label: t('admin.ops.errorLog.typeRequest'), className: 'bg-amber-100 text-amber-800 dark:bg-amber-900 dark:text-amber-200' }
  }
  if (phase === 'auth' && owner === 'client') {
    return { label: t('admin.ops.errorLog.typeAuth'), className: 'bg-primary/10 text-primary' }
  }
  if (phase === 'account_auth') {
    return { label: t('admin.ops.errorLog.typeAccountAuth'), className: 'bg-orange-100 text-orange-800 dark:bg-orange-900 dark:text-orange-200' }
  }
  if (phase === 'routing' && owner === 'platform') {
    return { label: t('admin.ops.errorLog.typeRouting'), className: 'bg-purple-100 text-purple-800 dark:bg-purple-900 dark:text-purple-200' }
  }
  if (phase === 'internal' && owner === 'platform') {
    return { label: t('admin.ops.errorLog.typeInternal'), className: 'bg-elevated text-default' }
  }

  const fallback = phase || owner || t('common.unknown')
  return { label: fallback, className: 'bg-elevated text-default' }
}

interface Props {
  rows: OpsErrorLog[]
  total: number
  loading: boolean
  page: number
  pageSize: number
  /** 用户邮箱可点击(emit userClick),仅在有弹窗承接的使用方开启 */
  userClickable?: boolean
  /** 列设置:仅显示这些 key 的列;不传则全量 */
  visibleColumnKeys?: string[]
  /** 运维弹窗优先展示时间和响应内容 */
  summaryFirst?: boolean
  /** 嵌入统一卡片内使用：去掉自身卡片外观 */
  flat?: boolean
}

interface Emits {
  (e: 'openErrorDetail', id: number): void
  (e: 'update:page', value: number): void
  (e: 'update:pageSize', value: number): void
  (e: 'ipGeoBatchFailed'): void
  (e: 'sort', sortBy: string, sortOrder: 'asc' | 'desc'): void
  (e: 'userClick', userId: number, email?: string): void
}

const props = defineProps<Props>()
const emit = defineEmits<Emits>()

function onSort(key: string, order: 'asc' | 'desc') {
  emit('sort', mapErrorSortKey(key), order)
}

const getStatusClass = statusCodeBadgeClass

function formatStatusLabel(code?: number | null): string {
  return formatErrorStatusLabel(code, t)
}

function formatCategoryLabel(row: OpsErrorLog): string {
  return formatErrorCategoryLabel(row.status_code, mapErrorCategory(row.phase, row.type), t)
}

function displayMessage(row: OpsErrorLog): string {
  return formatErrorMessageForStatus(row.status_code, formatSmartMessage(row.message), t)
}

function formatSmartMessage(msg: string): string {
  if (!msg) return ''

  if (msg.startsWith('{') || msg.startsWith('[')) {
    try {
      const obj = JSON.parse(msg)
      if (obj?.error?.message) return String(obj.error.message)
      if (obj?.message) return String(obj.message)
      if (obj?.detail) return String(obj.detail)
      if (typeof obj === 'object') return JSON.stringify(obj).substring(0, 150)
    } catch {
      // ignore parse error
    }
  }

  if (msg.includes('context deadline exceeded')) return t('admin.ops.errorLog.commonErrors.contextDeadlineExceeded')
  if (msg.includes('connection refused')) return t('admin.ops.errorLog.commonErrors.connectionRefused')
  if (msg.toLowerCase().includes('rate limit')) return t('admin.ops.errorLog.commonErrors.rateLimit')

  return msg.length > 200 ? msg.substring(0, 200) + '...' : msg
}
</script>
