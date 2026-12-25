<template>
  <BaseDialog :show="show" :title="title" width="full" :close-on-click-outside="true" @close="close">
    <div v-if="loading" class="flex items-center justify-center py-16">
      <div class="flex flex-col items-center gap-3">
        <div class="h-8 w-8 animate-spin motion-reduce:animate-none rounded-full border-b-2 border-primary"></div>
        <div class="text-sm font-medium text-muted">{{ t('admin.ops.errorDetail.loading') }}</div>
      </div>
    </div>

    <div v-else-if="!detail" class="py-10 text-center text-sm text-muted">
      {{ emptyText }}
    </div>

    <div v-else class="space-y-6 p-6">
      <!-- Summary -->
      <div class="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4">
        <div class="min-w-0 rounded-xl border border-default bg-muted p-4">
          <div class="text-xs font-bold uppercase tracking-wider text-dimmed">{{ t('admin.ops.errorDetail.requestId') }}</div>
          <div class="mt-2 space-y-1.5">
            <OpsCopyableId
              :value="requestId"
              variant="card"
              :title-prefix="t('admin.ops.errorDetail.requestId')"
              :copied-message="t('admin.ops.errorLog.requestIdCopied')"
              test-id="error-detail-request-id"
            />
            <div v-if="secondaryClientRequestId" class="flex items-center">
              <OpsCopyableId
                :value="secondaryClientRequestId"
                variant="inline"
                prefix-badge="CLI"
                :title-prefix="t('admin.ops.errorLog.clientRequestId')"
                :copied-message="t('admin.ops.errorLog.requestIdCopied')"
                test-id="error-detail-client-request-id"
              />
            </div>
          </div>
        </div>

        <div class="min-w-0 rounded-xl border border-default bg-muted p-4">
          <div class="text-xs font-bold uppercase tracking-wider text-dimmed">{{ t('admin.ops.errorDetail.upstreamRequestId') }}</div>
          <div class="mt-2">
            <OpsCopyableId
              :value="upstreamRequestId"
              variant="card"
              tone="upstream"
              :title-prefix="t('admin.ops.errorDetail.upstreamRequestId')"
              :copied-message="t('admin.ops.errorLog.upstreamRequestIdCopied')"
              test-id="error-detail-upstream-request-id"
            />
          </div>
        </div>

        <div class="min-w-0 rounded-xl border border-default bg-muted p-4">
          <div class="text-xs font-bold uppercase tracking-wider text-dimmed">{{ t('admin.ops.errorDetail.time') }}</div>
          <div class="mt-1 text-sm font-medium tabular-nums text-highlighted">
            {{ formatDateTime(detail.created_at) }}
          </div>
        </div>

        <div class="min-w-0 rounded-xl border border-default bg-muted p-4">
          <div class="text-xs font-bold uppercase tracking-wider text-dimmed">
            {{ isUpstreamError(detail) ? t('admin.ops.errorDetail.account') : t('admin.ops.errorDetail.user') }}
          </div>
          <div class="mt-1 wrap-anywhere text-sm font-medium text-highlighted">
            <template v-if="isUpstreamError(detail)">
              {{ detail.account_name || (detail.account_id != null ? String(detail.account_id) : '—') }}
            </template>
            <template v-else>
              {{ detail.user_email || (detail.user_id != null ? String(detail.user_id) : '—') }}
            </template>
          </div>
        </div>

        <div class="min-w-0 rounded-xl border border-default bg-muted p-4">
          <div class="text-xs font-bold uppercase tracking-wider text-dimmed">{{ t('admin.ops.errorDetail.platform') }}</div>
          <div class="mt-1 text-sm font-medium text-highlighted">
            {{ detail.platform || '—' }}
          </div>
        </div>

        <div class="min-w-0 rounded-xl border border-default bg-muted p-4">
          <div class="text-xs font-bold uppercase tracking-wider text-dimmed">{{ t('admin.ops.errorDetail.group') }}</div>
          <div class="mt-1 wrap-anywhere text-sm font-medium text-highlighted">
            {{ detail.group_name || (detail.group_id != null ? String(detail.group_id) : '—') }}
          </div>
        </div>

        <div class="min-w-0 rounded-xl border border-default bg-muted p-4">
          <div class="text-xs font-bold uppercase tracking-wider text-dimmed">{{ t('admin.ops.errorDetail.model') }}</div>
          <div class="mt-1 wrap-anywhere text-sm font-medium text-highlighted">
            <template v-if="hasModelMapping(detail)">
              <span class="font-mono wrap-anywhere">{{ detail.requested_model }}</span>
              <span class="mx-1 text-dimmed">→</span>
              <span class="font-mono wrap-anywhere text-primary">{{ detail.upstream_model }}</span>
            </template>
            <template v-else>
              <span class="wrap-anywhere">{{ displayModel(detail) || '—' }}</span>
            </template>
          </div>
        </div>

        <div class="min-w-0 rounded-xl border border-default bg-muted p-4">
          <div class="text-xs font-bold uppercase tracking-wider text-dimmed">{{ t('admin.ops.errorDetail.inboundEndpoint') }}</div>
          <div class="mt-1 wrap-anywhere font-mono text-sm font-medium text-highlighted">
            {{ detail.inbound_endpoint || '—' }}
          </div>
        </div>

        <div class="min-w-0 rounded-xl border border-default bg-muted p-4">
          <div class="text-xs font-bold uppercase tracking-wider text-dimmed">{{ t('admin.ops.errorDetail.upstreamEndpoint') }}</div>
          <div class="mt-1 wrap-anywhere font-mono text-sm font-medium text-highlighted">
            {{ detail.upstream_endpoint || '—' }}
          </div>
        </div>

        <div class="min-w-0 rounded-xl border border-default bg-muted p-4">
          <div class="text-xs font-bold uppercase tracking-wider text-dimmed">{{ t('admin.ops.errorDetail.status') }}</div>
          <div class="mt-1 flex flex-wrap items-center gap-2">
            <span :class="['inline-flex items-center rounded-lg px-2 py-1 text-xs font-black tabular-nums ring-1 ring-inset', statusClass]">
              {{ formatStatusLabel(detail.status_code) }}
            </span>
            <span
              v-if="failureKind"
              data-testid="upstream-failure-kind"
              :class="['inline-flex items-center rounded-lg px-2 py-1 text-[10px] font-black uppercase tracking-wider ring-1 ring-inset', failureKindClass]"
            >
              {{ t(`admin.ops.errorDetail.failureKind.${failureKind}`) }}
            </span>
          </div>
        </div>

        <div class="min-w-0 rounded-xl border border-default bg-muted p-4">
          <div class="text-xs font-bold uppercase tracking-wider text-dimmed">{{ t('admin.ops.errorDetail.upstreamStatus') }}</div>
          <div class="mt-1">
            <span :class="['inline-flex items-center rounded-lg px-2 py-1 text-xs font-black tabular-nums ring-1 ring-inset', upstreamStatusClass]">
              {{ detail.upstream_status_code ?? '—' }}
            </span>
          </div>
        </div>

        <div class="min-w-0 rounded-xl border border-default bg-muted p-4">
          <div class="text-xs font-bold uppercase tracking-wider text-dimmed">{{ t('admin.ops.errorDetail.requestType') }}</div>
          <div class="mt-1 text-sm font-medium text-highlighted">
            {{ formatRequestTypeLabel(detail.request_type) }}
          </div>
        </div>

        <div
          v-if="detail.duration_ms != null && detail.duration_ms >= 0"
          data-testid="error-detail-duration-ms"
          class="min-w-0 rounded-xl border border-default bg-muted p-4"
        >
          <div class="text-xs font-bold uppercase tracking-wider text-dimmed">{{ t('admin.ops.errorDetail.durationMs') }}</div>
          <div class="mt-1 font-mono text-sm font-medium tabular-nums text-highlighted">
            {{ formatDurationMs(detail.duration_ms) }}
          </div>
        </div>

        <div
          v-if="detail.provider_error_code"
          data-testid="error-detail-provider-error-code"
          class="min-w-0 rounded-xl border border-default bg-muted p-4"
        >
          <div class="text-xs font-bold uppercase tracking-wider text-dimmed">{{ t('admin.ops.errorDetail.providerErrorCode') }}</div>
          <div class="mt-1">
            <span class="inline-flex max-w-full items-center break-all rounded-lg bg-amber-50 px-2 py-0.5 font-mono text-xs font-semibold text-amber-800 ring-1 ring-inset ring-amber-200 dark:bg-amber-500/15 dark:text-amber-300 dark:ring-amber-500/30">
              {{ detail.provider_error_code }}
            </span>
          </div>
        </div>

        <div
          v-if="detail.network_error_type"
          data-testid="error-detail-network-error-type"
          class="min-w-0 rounded-xl border border-default bg-muted p-4"
        >
          <div class="text-xs font-bold uppercase tracking-wider text-dimmed">{{ t('admin.ops.errorDetail.networkErrorType') }}</div>
          <div class="mt-1">
            <span class="inline-flex items-center rounded-lg bg-rose-50 px-2 py-0.5 font-mono text-xs font-semibold text-rose-700 ring-1 ring-inset ring-rose-200 dark:bg-rose-500/15 dark:text-rose-300 dark:ring-rose-500/30">
              {{ detail.network_error_type }}
            </span>
          </div>
        </div>

        <div class="min-w-0 rounded-xl border border-default bg-muted p-4">
          <div class="text-xs font-bold uppercase tracking-wider text-dimmed">{{ t('admin.ops.errorDetail.message') }}</div>
          <div class="mt-1 wrap-anywhere text-sm font-medium text-highlighted" :title="displayMessage">
            {{ displayMessage || '—' }}
          </div>
        </div>

        <div v-if="detail.api_key_prefix" class="min-w-0 rounded-xl border border-default bg-muted p-4">
          <div class="text-xs font-bold uppercase tracking-wider text-dimmed">{{ t('admin.ops.errorDetail.apiKeyPrefix') }}</div>
          <div class="mt-1 font-mono text-sm font-medium text-highlighted">
            {{ detail.api_key_prefix }}
          </div>
        </div>

      </div>

      <div v-if="rootCauseMessage" class="rounded-xl border border-amber-200 bg-amber-50 p-6 dark:border-amber-900/50 dark:bg-amber-900/10">
        <h3 class="text-sm font-black uppercase tracking-wider text-amber-900 dark:text-amber-200">{{ t('admin.ops.errorDetail.rootCause') }}</h3>
        <div class="mt-3 wrap-anywhere text-sm font-medium text-amber-900 dark:text-amber-100">{{ rootCauseMessage }}</div>
      </div>

      <div v-if="headerSnapshotSections.length" class="rounded-xl border border-default bg-muted p-6">
        <h3 class="text-sm font-black uppercase tracking-wider text-highlighted">{{ t('admin.ops.errorDetail.headerSnapshots') }}</h3>
        <div class="mt-4 space-y-4">
          <div v-for="section in headerSnapshotSections" :key="section.key">
            <div class="mb-2 text-xs font-bold uppercase tracking-wider text-muted">{{ diagnosticPayloadLabel(section.key) }}</div>
            <div class="max-h-[360px] overflow-x-auto overflow-y-auto overscroll-contain rounded-xl border border-default bg-default">
              <table class="w-full text-xs">
                <tbody>
                  <tr v-for="row in section.rows" :key="row.name" class="border-b border-muted last:border-b-0">
                    <td class="w-56 wrap-anywhere px-3 py-1.5 align-top font-mono font-bold text-default">{{ row.name }}</td>
                    <td class="wrap-anywhere px-3 py-1.5 font-mono text-highlighted">
                      <OpsCopyableId
                        v-if="isCopyableIdHeader(row.name)"
                        :value="row.value"
                        variant="inline"
                        :tone="section.key === 'upstream_response_headers' ? 'upstream' : 'default'"
                        :title-prefix="row.name"
                        :copied-message="section.key === 'upstream_response_headers' ? t('admin.ops.errorLog.upstreamRequestIdCopied') : t('admin.ops.errorLog.requestIdCopied')"
                        :test-id="`header-snapshot-copy-${section.key}-${row.name.toLowerCase()}`"
                      />
                      <template v-else>{{ row.value }}</template>
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>
          </div>
        </div>
      </div>

      <!-- 身份上报请求头：账号请求头覆写变量实际发给上游的值 -->
      <div
        v-if="reportedHeaderGroups.length"
        class="rounded-xl border border-default bg-muted p-6"
        data-testid="error-detail-reported-headers"
      >
        <div class="flex items-center gap-1.5">
          <h3 class="text-sm font-black uppercase tracking-wider text-highlighted">{{ t('admin.ops.errorDetail.reportedHeaders.title') }}</h3>
          <HelpTooltip :content="t('admin.ops.errorDetail.reportedHeaders.hint')" width-class="w-72" />
        </div>
        <div class="mt-4 space-y-3">
          <div
            v-for="group in reportedHeaderGroups"
            :key="group.key"
            class="overflow-hidden rounded-xl border border-default bg-default"
          >
            <div
              v-if="group.accountName || group.accountId != null"
              class="flex items-center gap-2 border-b border-muted px-4 py-2 text-xs"
            >
              <span class="text-dimmed">{{ t('admin.ops.errorDetail.account') }}</span>
              <span class="font-medium text-highlighted">{{ group.accountName || '—' }}</span>
              <span v-if="group.accountId != null" class="font-mono text-dimmed">#{{ group.accountId }}</span>
            </div>
            <div class="divide-y divide-default">
              <div
                v-for="header in group.headers"
                :key="header.name"
                class="flex items-center gap-3 px-4 py-2"
              >
                <span class="w-2/5 min-w-0 flex-shrink-0 break-all font-mono text-xs text-muted sm:w-1/3">{{ header.name }}</span>
                <span class="min-w-0 flex-1 break-all font-mono text-sm font-medium text-highlighted">{{ header.value }}</span>
                <button
                  type="button"
                  class="flex-shrink-0 rounded-md px-2 py-1 text-[10px] font-bold text-primary transition-colors hover:bg-primary/10"
                  @click="copyReportedHeader(header.name, header.value)"
                >
                  {{ t('admin.ops.errorDetail.reportedHeaders.copy') }}
                </button>
              </div>
            </div>
          </div>
        </div>
      </div>

      <div class="rounded-xl border border-default bg-muted p-6">
        <h3 class="text-sm font-black uppercase tracking-wider text-highlighted">{{ t('admin.ops.errorDetail.diagnosticPayloads') }}</h3>
        <div v-if="!diagnosticPayloadSections.length" class="mt-4 text-sm text-muted">{{ t('common.noData') }}</div>
        <div v-else class="mt-4 space-y-4">
          <div v-for="section in diagnosticPayloadSections" :key="section.key">
            <div class="mb-2 text-xs font-bold uppercase tracking-wider text-muted">{{ diagnosticPayloadLabel(section.key) }}</div>
            <pre class="max-h-[520px] overflow-auto overscroll-contain rounded-xl border border-default bg-default p-4 text-xs text-default"><code>{{ prettyJSON(section.value) }}</code></pre>
          </div>
        </div>
      </div>

      <!-- Upstream errors list (only for request errors) -->
      <div v-if="showUpstreamList" class="rounded-xl border border-default bg-muted p-6">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <h3 class="text-sm font-black uppercase tracking-wider text-highlighted">{{ t('admin.ops.errorDetails.upstreamErrors') }}</h3>
          <div class="text-xs text-muted" v-if="correlatedUpstreamLoading">{{ t('common.loading') }}</div>
        </div>

        <div v-if="!correlatedUpstreamLoading && !correlatedUpstreamErrors.length" class="mt-3 text-sm text-muted">
          {{ t('common.noData') }}
        </div>

        <div v-else class="mt-4 space-y-3">
          <div
            v-for="(ev, idx) in correlatedUpstreamErrors"
            :key="ev.id"
            class="rounded-xl border border-default bg-default p-4"
          >
            <div class="flex flex-wrap items-center justify-between gap-2">
              <div class="text-xs font-black tabular-nums text-highlighted">
                #{{ idx + 1 }}
                <span v-if="ev.type" class="ml-2 rounded-md bg-elevated px-2 py-0.5 font-mono text-[10px] font-bold text-default">{{ ev.type }}</span>
              </div>
              <div class="flex items-center gap-2">
                <div class="font-mono text-xs tabular-nums text-muted">
                  {{ ev.status_code ?? '—' }}
                </div>
                <button
                  type="button"
                  class="inline-flex min-h-11 sm:min-h-0 items-center gap-1.5 rounded-md px-2 py-1 text-[10px] font-bold text-primary transition-colors duration-150 active:scale-[0.97] [@media(hover:hover)_and_(pointer:fine)]:hover:bg-primary/10 disabled:cursor-not-allowed disabled:opacity-60 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
                  :disabled="!getUpstreamResponsePreview(ev)"
                  :title="getUpstreamResponsePreview(ev) ? '' : t('common.noData')"
                  @click="toggleUpstreamDetail(ev.id)"
                >
                  <Icon
                    :name="expandedUpstreamDetailIds.has(ev.id) ? 'chevronDown' : 'chevronRight'"
                    size="xs"
                    :stroke-width="2"
                  />
                  <span>
                    {{
                      expandedUpstreamDetailIds.has(ev.id)
                        ? t('admin.ops.errorDetail.responsePreview.collapse')
                        : t('admin.ops.errorDetail.responsePreview.expand')
                    }}
                  </span>
                </button>
              </div>
            </div>

            <div class="mt-3 grid grid-cols-1 gap-2.5 text-xs text-muted sm:grid-cols-3">
              <div class="flex flex-wrap items-center gap-1.5">
                <span class="text-dimmed">{{ t('admin.ops.errorDetail.upstreamEvent.status') }}:</span>
                <span class="font-mono tabular-nums text-default">{{ ev.status_code ?? '—' }}</span>
              </div>
              <div class="flex flex-wrap items-center gap-1.5">
                <span class="text-dimmed">{{ t('admin.ops.errorDetail.upstreamEvent.requestId') }}:</span>
                <OpsCopyableId
                  :value="ev.request_id || ev.client_request_id"
                  variant="inline"
                  :title-prefix="t('admin.ops.errorDetail.upstreamEvent.requestId')"
                  :copied-message="t('admin.ops.errorLog.requestIdCopied')"
                  test-id="correlated-upstream-request-id"
                />
              </div>
              <div class="flex flex-wrap items-center gap-1.5">
                <span class="text-dimmed">{{ t('admin.ops.errorDetail.upstreamEvent.upstreamRequestId') }}:</span>
                <OpsCopyableId
                  :value="resolveUpstreamRequestId(ev)"
                  variant="inline"
                  tone="upstream"
                  :title-prefix="t('admin.ops.errorDetail.upstreamEvent.upstreamRequestId')"
                  :copied-message="t('admin.ops.errorLog.upstreamRequestIdCopied')"
                  test-id="correlated-upstream-upstream-id"
                />
              </div>
            </div>

            <div v-if="ev.message" class="mt-3 wrap-anywhere text-sm font-medium text-highlighted">{{ ev.message }}</div>

            <pre
              v-if="expandedUpstreamDetailIds.has(ev.id)"
              class="mt-3 max-h-[240px] overflow-auto overscroll-contain rounded-xl border border-default bg-muted p-3 text-xs text-default"
            ><code>{{ prettyJSON(getUpstreamResponsePreview(ev)) }}</code></pre>
          </div>
        </div>
      </div>
    </div>
    <template v-if="backToList" #footer>
      <button
        type="button"
        class="btn btn-secondary min-h-11 sm:min-h-0"
        data-testid="error-detail-back-to-list"
        @click="goBack"
      >
        {{ t('admin.ops.errorDetail.backToList') }}
      </button>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import Icon from '@/components/icons/Icon.vue'
import OpsCopyableId from './OpsCopyableId.vue'
import { useAppStore } from '@/stores'
import { opsAPI, type OpsErrorDetail } from '@/api/admin/ops'
import { formatDateTime } from '@/utils/format'
import { fetchPaginatedItems } from '@/utils/paginatedItems'
import { useClipboard } from '@/composables/useClipboard'
import { extractReportedHeaderGroups, resolveUpstreamPayload } from '../utils/errorDetailResponse'
import { classifyUpstreamFailureBody, type UpstreamFailureKind } from '@/utils/upstreamFailure'
import { formatErrorMessageForStatus, formatErrorStatusLabel } from '@/utils/errorBadges'

interface Props {
  show: boolean
  errorId: number | null
  errorType?: 'request' | 'upstream'
  backToList?: boolean
}

interface Emits {
  (e: 'update:show', value: boolean): void
  (e: 'back'): void
}

const props = defineProps<Props>()
const emit = defineEmits<Emits>()

const { t } = useI18n()
const appStore = useAppStore()

const loading = ref(false)
const detail = ref<OpsErrorDetail | null>(null)

const showUpstreamList = computed(() => props.errorType === 'request')

const COPYABLE_ID_HEADER_NAMES = new Set([
  'x-request-id',
  'x-oneapi-request-id',
  'request-id',
  'x-client-request-id',
  'openai-request-id',
  'cf-ray'
])

function isCopyableIdHeader(name: string): boolean {
  return COPYABLE_ID_HEADER_NAMES.has(String(name || '').trim().toLowerCase())
}

function lookupHeaderInsensitive(headers: Record<string, string> | null | undefined, keys: string[]): string {
  if (!headers) return ''
  const lowerMap = new Map<string, string>()
  for (const [k, v] of Object.entries(headers)) {
    const val = String(v ?? '').trim()
    if (k && val) lowerMap.set(k.trim().toLowerCase(), val)
  }
  for (const key of keys) {
    const matched = lowerMap.get(key)
    if (matched) return matched
  }
  return ''
}

function resolveUpstreamRequestId(record: OpsErrorDetail | null | undefined): string {
  if (!record) return ''
  const direct = String(record.upstream_request_id || '').trim()
  if (direct) return direct
  const fromResp = lookupHeaderInsensitive(record.upstream_response_headers, [
    'x-request-id',
    'x-oneapi-request-id',
    'request-id'
  ])
  if (fromResp) return fromResp
  return lookupHeaderInsensitive(record.upstream_request_headers, ['x-request-id'])
}

const requestId = computed(() => String(detail.value?.request_id || detail.value?.client_request_id || '').trim())

const secondaryClientRequestId = computed(() => {
  const primary = String(detail.value?.request_id || '').trim()
  const client = String(detail.value?.client_request_id || '').trim()
  if (primary && client && client !== primary) return client
  return ''
})

const upstreamRequestId = computed(() => {
  const direct = resolveUpstreamRequestId(detail.value)
  if (direct) return direct
  for (const ev of correlatedUpstreamErrors.value) {
    const candidate = resolveUpstreamRequestId(ev)
    if (candidate) return candidate
  }
  return ''
})

type DiagnosticPayloadKey =
  | 'client'
  | 'upstream_message'
  | 'upstream_detail'
  | 'upstream_events'
  | 'request_headers'
  | 'upstream_request_headers'
  | 'upstream_response_headers'

const rootCauseMessage = computed(() => {
  const current = detail.value
  if (!current) return ''
  for (const candidate of [current.upstream_error_message, current.upstream_error_detail, current.message, current.error_body]) {
    const value = meaningfulPayload(candidate)
    if (value) return value
  }
  return ''
})

const displayMessage = computed(() =>
  detail.value ? formatErrorMessageForStatus(detail.value.status_code, rootCauseMessage.value, t) : ''
)

function formatStatusLabel(code?: number | null): string {
  return formatErrorStatusLabel(code, t)
}

function formatDurationMs(ms: number | null | undefined): string {
  if (ms == null || !Number.isFinite(ms) || ms < 0) return '—'
  if (ms < 1000) return `${Math.round(ms)} ms`
  return `${(ms / 1000).toFixed(2)}s`
}

const failureKind = computed<UpstreamFailureKind>(() => {
  const current = detail.value
  if (!current) return ''
  const body = [current.upstream_error_detail, current.upstream_error_message, current.error_body, current.message]
    .map((value) => meaningfulPayload(value))
    .filter(Boolean)
    .join('\n')
  return classifyUpstreamFailureBody(body, current.upstream_status_code ?? current.status_code)
})

const failureKindClass = computed(() => {
  switch (failureKind.value) {
    case 'cloudflare-waf':
      return 'bg-orange-50 text-orange-800 ring-orange-200 dark:bg-orange-900/20 dark:text-orange-200 dark:ring-orange-800'
    case 'capacity-cooling':
      return 'bg-amber-50 text-amber-800 ring-amber-200 dark:bg-amber-900/20 dark:text-amber-200 dark:ring-amber-800'
    case 'credential-forbidden':
      return 'bg-red-50 text-red-800 ring-red-200 dark:bg-red-900/20 dark:text-red-200 dark:ring-red-800'
    case 'rate-limit':
      return 'bg-primary/10 text-primary ring-primary/20'
    case 'model_not_found':
      return 'bg-elevated text-default ring-default'
    default:
      return 'bg-elevated text-default ring-default'
  }
})

// 头快照：键值表展示，按头名排序。凭据类头在采集端就已丢弃，这里不会出现。
const headerSnapshotSections = computed(() => {
  const current = detail.value
  if (!current) return []
  const sections: Array<{ key: DiagnosticPayloadKey; rows: Array<{ name: string; value: string }> }> = []
  const build = (key: DiagnosticPayloadKey, snapshot?: Record<string, string> | null) => {
    if (!snapshot) return
    const rows = Object.entries(snapshot)
      .filter(([name, value]) => name && String(value || '').trim())
      .sort(([left], [right]) => left.localeCompare(right))
      .map(([name, value]) => ({ name, value: String(value) }))
    if (rows.length) sections.push({ key, rows })
  }
  build('request_headers', current.request_headers)
  build('upstream_request_headers', current.upstream_request_headers)
  build('upstream_response_headers', current.upstream_response_headers)
  return sections
})

const diagnosticPayloadSections = computed(() => {
  const current = detail.value
  if (!current) return []
  const candidates: Array<{ key: DiagnosticPayloadKey; value: string }> = [
    { key: 'client', value: meaningfulPayload(current.error_body) },
    { key: 'upstream_message', value: meaningfulPayload(current.upstream_error_message) },
    { key: 'upstream_detail', value: meaningfulPayload(current.upstream_error_detail) },
    { key: 'upstream_events', value: meaningfulPayload(current.upstream_errors) }
  ]
  return candidates.filter((section, index, all) => {
    return section.value && all.findIndex(candidate => candidate.value === section.value) === index
  })
})

const { copyToClipboard } = useClipboard()

const reportedHeaderGroups = computed(() => extractReportedHeaderGroups(detail.value?.upstream_errors))

function copyReportedHeader(name: string, value: string) {
  void copyToClipboard(`${name}: ${value}`, t('admin.ops.errorDetail.reportedHeaders.copied'))
}

function meaningfulPayload(candidate: unknown): string {
  const value = String(candidate || '').trim()
  if (!value || value === '[]' || value === '{}' || value.toLowerCase() === 'null') return ''
  return value
}

function diagnosticPayloadLabel(key: DiagnosticPayloadKey): string {
  return t(`admin.ops.errorDetail.payloads.${key}`)
}

const title = computed(() => {
  if (!props.errorId) return t('admin.ops.errorDetail.title')
  return t('admin.ops.errorDetail.titleWithId', { id: String(props.errorId) })
})

const emptyText = computed(() => t('admin.ops.errorDetail.noErrorSelected'))

function isUpstreamError(d: OpsErrorDetail | null): boolean {
  if (!d) return false
  const phase = String(d.phase || '').toLowerCase()
  const owner = String(d.error_owner || '').toLowerCase()
  return phase === 'upstream' && owner === 'provider'
}

function formatRequestTypeLabel(type: number | null | undefined): string {
  switch (type) {
    case 1: return t('admin.ops.errorDetail.requestTypeSync')
    case 2: return t('admin.ops.errorDetail.requestTypeStream')
    case 3: return t('admin.ops.errorDetail.requestTypeWs')
    default: return t('admin.ops.errorDetail.requestTypeUnknown')
  }
}

function hasModelMapping(d: OpsErrorDetail | null): boolean {
  if (!d) return false
  const requested = String(d.requested_model || '').trim()
  const upstream = String(d.upstream_model || '').trim()
  return !!requested && !!upstream && requested !== upstream
}

function displayModel(d: OpsErrorDetail | null): string {
  if (!d) return ''
  const upstream = String(d.upstream_model || '').trim()
  if (upstream) return upstream
  const requested = String(d.requested_model || '').trim()
  if (requested) return requested
  return String(d.model || '').trim()
}

const correlatedUpstream = ref<OpsErrorDetail[]>([])
const correlatedUpstreamLoading = ref(false)
let activeSelectionSeq = 0

const correlatedUpstreamErrors = computed<OpsErrorDetail[]>(() => correlatedUpstream.value)

const expandedUpstreamDetailIds = ref(new Set<number>())

function getUpstreamResponsePreview(ev: OpsErrorDetail): string {
  const upstreamPayload = resolveUpstreamPayload(ev)
  if (upstreamPayload) return upstreamPayload
  return String(ev.error_body || '').trim()
}

function toggleUpstreamDetail(id: number) {
  const next = new Set(expandedUpstreamDetailIds.value)
  if (next.has(id)) next.delete(id)
  else next.add(id)
  expandedUpstreamDetailIds.value = next
}

async function fetchCorrelatedUpstreamErrors(requestErrorId: number, seq: number) {
  correlatedUpstreamLoading.value = true
  try {
    const items = await fetchPaginatedItems(
      (page, pageSize) => opsAPI.listRequestErrorUpstreamErrors(
        requestErrorId,
        { page, page_size: pageSize, view: 'all' },
        { include_detail: true }
      ), 100, 100
    )
    if (seq !== activeSelectionSeq) return
    correlatedUpstream.value = items
  } catch (err) {
    if (seq !== activeSelectionSeq) return
    console.error('[OpsErrorDetailModal] Failed to load correlated upstream errors', err)
    correlatedUpstream.value = []
  } finally {
    if (seq === activeSelectionSeq) {
      correlatedUpstreamLoading.value = false
    }
  }
}

function close() {
  emit('update:show', false)
}

function goBack() {
  emit('update:show', false)
  emit('back')
}

function prettyJSON(raw?: string): string {
  if (!raw) return 'N/A'
  try {
    return JSON.stringify(JSON.parse(raw), null, 2)
  } catch {
    return raw
  }
}

async function fetchDetail(id: number, seq: number, kind: 'request' | 'upstream') {
  loading.value = true
  try {
    const d = kind === 'upstream' ? await opsAPI.getUpstreamErrorDetail(id) : await opsAPI.getRequestErrorDetail(id)
    if (seq !== activeSelectionSeq) return
    detail.value = d
  } catch (err: any) {
    if (seq !== activeSelectionSeq) return
    detail.value = null
    appStore.showError(err?.message || t('admin.ops.failedToLoadErrorDetail'))
  } finally {
    if (seq === activeSelectionSeq) {
      loading.value = false
    }
  }
}

watch(
  [() => props.show, () => props.errorId],
  ([show, id]) => {
    const seq = ++activeSelectionSeq
    if (!show) {
      detail.value = null
      correlatedUpstream.value = []
      correlatedUpstreamLoading.value = false
      loading.value = false
      return
    }
    if (typeof id === 'number' && id > 0) {
      const kind = props.errorType || (detail.value?.phase === 'upstream' ? 'upstream' : 'request')
      expandedUpstreamDetailIds.value = new Set()
      detail.value = null
      correlatedUpstream.value = []
      correlatedUpstreamLoading.value = false
      fetchDetail(id, seq, kind)
      if (props.errorType === 'request') {
        fetchCorrelatedUpstreamErrors(id, seq)
      }
    }
  },
  { immediate: true }
)

function statusBadgeClass(code: number): string {
  if (code >= 500) return 'bg-red-50 text-red-700 ring-red-600/20 dark:bg-red-900/30 dark:text-red-400 dark:ring-red-500/30'
  if (code === 429) return 'bg-purple-50 text-purple-700 ring-purple-600/20 dark:bg-purple-900/30 dark:text-purple-400 dark:ring-purple-500/30'
  if (code >= 400) return 'bg-amber-50 text-amber-700 ring-amber-600/20 dark:bg-amber-900/30 dark:text-amber-400 dark:ring-amber-500/30'
  return 'bg-elevated text-default ring-default'
}

const statusClass = computed(() => statusBadgeClass(detail.value?.status_code ?? 0))

const upstreamStatusClass = computed(() => statusBadgeClass(detail.value?.upstream_status_code ?? 0))

</script>
