<template>
  <BaseDialog :show="show" :title="t('usage.errors.detail.title')" width="wide" @close="emit('update:show', false)">
    <!-- Loading -->
    <div v-if="loading" class="flex justify-center py-10">
      <svg class="h-7 w-7 animate-spin text-primary-500" fill="none" viewBox="0 0 24 24">
        <circle class="opacity-25" cx="12" cy="12" r="10" stroke="currentColor" stroke-width="4" />
        <path class="opacity-75" fill="currentColor" d="M4 12a8 8 0 018-8V0C5.373 0 0 5.373 0 12h4zm2 5.291A7.962 7.962 0 014 12H0c0 3.042 1.135 5.824 3 7.938l3-2.647z" />
      </svg>
    </div>

    <!-- Error state -->
    <div v-else-if="loadError" class="py-8 text-center text-sm text-red-500">
      {{ t('usage.errors.detail.loadFailed') }}
    </div>

    <!-- Detail content -->
    <div v-else-if="detail" class="space-y-4 text-sm">
      <!-- Top status header strip -->
      <div class="flex flex-wrap items-center justify-between gap-2 pb-1">
        <div class="flex flex-wrap items-center gap-2">
          <span
            data-testid="detail-error-badge"
            class="inline-flex items-center gap-1.5 rounded-full bg-red-50 px-2.5 py-0.5 text-xs font-semibold text-red-700 ring-1 ring-inset ring-red-200 dark:bg-red-500/15 dark:text-red-300 dark:ring-red-500/30"
          >
            <span class="h-1.5 w-1.5 rounded-full bg-red-500 dark:bg-red-400" aria-hidden="true" />
            {{ t('usage.errors.detail.errorBadge') }}
          </span>
          <span
            class="inline-flex items-center rounded-sm px-2 py-0.5 text-xs font-medium tabular-nums"
            :class="statusClass(detail.status_code)"
          >{{ formatErrorStatusLabel(detail.status_code, t) }}</span>
          <span
            v-if="detail.attempt_total && detail.attempt_total > 1 && detail.attempt_index"
            data-testid="detail-retry-attempt-badge"
            class="inline-flex items-center whitespace-nowrap rounded-full bg-blue-50 px-2 py-0.5 text-xs font-medium tabular-nums text-blue-700 ring-1 ring-inset ring-blue-200/80 dark:bg-blue-500/15 dark:text-blue-300 dark:ring-blue-400/25"
          >{{ t('usage.errors.retryAttemptBadge', { index: detail.attempt_index, total: detail.attempt_total }) }}</span>
        </div>
        <span class="text-xs tabular-nums text-muted">{{ formatDateTime(detail.created_at) }}</span>
      </div>

      <!-- Structured metadata card -->
      <div class="rounded-xl border border-default bg-elevated/45 p-3.5 sm:p-4">
        <dl class="grid grid-cols-1 gap-x-6 gap-y-3 sm:grid-cols-2">
          <!-- Request ID (always shown when present, full width with 1-click copy) -->
          <div v-if="detail.request_id" class="sm:col-span-2">
            <dt class="text-xs font-medium text-muted">{{ extraLabels?.requestId || t('usage.errors.requestId') }}</dt>
            <dd class="mt-1 flex items-center justify-between gap-2 rounded-lg border border-default/80 bg-default px-2.5 py-1.5">
              <span class="min-w-0 font-mono text-xs text-highlighted wrap-anywhere" data-testid="detail-request-id">{{ detail.request_id }}</span>
              <button
                type="button"
                data-testid="copy-request-id-btn"
                class="inline-flex shrink-0 items-center gap-1 rounded-md px-2 py-1 text-xs font-medium text-muted transition-colors hover:bg-elevated hover:text-highlighted"
                :class="copiedField === 'request_id' ? 'text-emerald-600 dark:text-emerald-400' : ''"
                :title="copiedField === 'request_id' ? t('usage.errors.detail.copied') : t('usage.errors.detail.copy')"
                @click="handleCopy('request_id', detail.request_id)"
              >
                <svg v-if="copiedField === 'request_id'" class="h-3.5 w-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                  <polyline points="20 6 9 17 4 12" />
                </svg>
                <svg v-else class="h-3.5 w-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                  <rect width="14" height="14" x="8" y="8" rx="2" ry="2" />
                  <path d="M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2" />
                </svg>
                <span>{{ copiedField === 'request_id' ? t('usage.errors.detail.copied') : t('usage.errors.detail.copy') }}</span>
              </button>
            </dd>
          </div>

          <!-- Token / API Key -->
          <div>
            <dt class="text-xs font-medium text-muted">{{ t('usage.errors.detail.token') }}</dt>
            <dd class="mt-0.5 flex flex-wrap items-center gap-1.5 text-highlighted">
              <span class="wrap-anywhere">{{ detail.key_name || '-' }}</span>
              <span
                v-if="detail.key_deleted"
                class="inline-flex items-center rounded-sm bg-rose-100 px-1 py-px text-[10px] font-medium leading-tight text-rose-600 ring-1 ring-inset ring-rose-200 dark:bg-rose-500/20 dark:text-rose-400 dark:ring-rose-500/30"
              >{{ t('usage.errors.keyDeleted') }}</span>
            </dd>
          </div>

          <!-- Group -->
          <div>
            <dt class="text-xs font-medium text-muted">{{ t('usage.errors.detail.group') }}</dt>
            <dd class="mt-0.5">
              <span
                v-if="detail.group_name"
                class="inline-flex items-center rounded-sm bg-indigo-100 px-2 py-0.5 text-xs font-medium text-indigo-800 dark:bg-indigo-900 dark:text-indigo-200"
              >{{ detail.group_name }}</span>
              <span v-else class="text-dimmed">-</span>
            </dd>
          </div>

          <!-- Model -->
          <div>
            <dt class="text-xs font-medium text-muted">{{ t('usage.errors.model') }}</dt>
            <dd class="mt-0.5 font-medium text-highlighted wrap-anywhere">{{ detail.model || '-' }}</dd>
          </div>

          <!-- Endpoint -->
          <div>
            <dt class="text-xs font-medium text-muted">{{ t('usage.errors.endpoint') }}</dt>
            <dd class="mt-0.5 font-mono text-xs text-highlighted wrap-anywhere">{{ detail.inbound_endpoint || '-' }}</dd>
          </div>

          <!-- IP Address -->
          <div>
            <dt class="text-xs font-medium text-muted">{{ t('usage.errors.detail.ipAddress') }}</dt>
            <dd class="mt-0.5 font-mono text-xs tabular-nums text-highlighted">{{ detail.client_ip || '-' }}</dd>
          </div>

          <!-- Response Duration -->
          <div v-if="detail.duration_ms != null">
            <dt class="text-xs font-medium text-muted">{{ extraLabels?.duration || t('usage.errors.duration') }}</dt>
            <dd class="mt-0.5 tabular-nums text-highlighted" :title="`${detail.duration_ms} ms`" data-testid="detail-duration">
              {{ formatErrorDuration(detail.duration_ms) }}
            </dd>
          </div>

          <!-- Category -->
          <div>
            <dt class="text-xs font-medium text-muted">{{ t('usage.errors.category') }}</dt>
            <dd class="mt-0.5 text-highlighted">{{ formatErrorCategoryLabel(detail.status_code, detail.category, t) }}</dd>
          </div>

          <!-- Platform -->
          <div>
            <dt class="text-xs font-medium text-muted">{{ t('usage.errors.platform') }}</dt>
            <dd class="mt-0.5 text-highlighted">{{ detail.platform || '-' }}</dd>
          </div>

          <!-- Upstream status code -->
          <div v-if="detail.upstream_status_code != null">
            <dt class="text-xs font-medium text-muted">{{ t('usage.errors.detail.upstreamStatus') }}</dt>
            <dd class="mt-0.5 tabular-nums text-highlighted">{{ detail.upstream_status_code }}</dd>
          </div>

          <!-- Customer user (optional, owner console view) -->
          <div v-if="extraLabels?.user && (detail.user_email || detail.user_id)">
            <dt class="text-xs font-medium text-muted">{{ extraLabels.user }}</dt>
            <dd class="mt-0.5 text-highlighted wrap-anywhere">{{ detail.user_email || `#${detail.user_id}` }}</dd>
          </div>
        </dl>
      </div>

      <!-- Self-operated safe diagnostics (strictly shown only when detail.is_self_operated === true) -->
      <div
        v-if="hasSelfOperatedMeta"
        data-testid="error-detail-self-operated-meta"
        class="space-y-2.5 rounded-xl border border-default bg-elevated/60 p-3.5"
      >
        <div v-if="extraLabels?.accountSection" class="text-xs font-semibold text-highlighted">
          {{ extraLabels.accountSection }}
        </div>
        <div class="grid grid-cols-1 gap-x-6 gap-y-2.5 sm:grid-cols-2">
          <div v-if="detail.account_name || detail.account_id">
            <span class="text-xs font-medium text-muted">{{ extraLabels?.accountName || 'Account' }}</span>
            <p class="mt-0.5 text-highlighted wrap-anywhere">
              {{ detail.account_name || `#${detail.account_id}` }}
            </p>
          </div>
          <div v-if="detail.upstream_model">
            <span class="text-xs font-medium text-muted">{{ extraLabels?.upstreamModel || 'Upstream Model' }}</span>
            <p class="mt-0.5 font-mono text-xs text-highlighted wrap-anywhere">{{ detail.upstream_model }}</p>
          </div>
          <div v-if="detail.upstream_request_id">
            <span class="text-xs font-medium text-muted">{{ extraLabels?.upstreamRequestId || 'Upstream Request ID' }}</span>
            <p class="mt-0.5 font-mono text-xs text-highlighted wrap-anywhere">{{ detail.upstream_request_id }}</p>
          </div>
          <div v-if="detail.provider_error_code">
            <span class="text-xs font-medium text-muted">{{ extraLabels?.providerErrorCode || 'Provider Error Code' }}</span>
            <p class="mt-0.5 font-mono text-xs text-highlighted wrap-anywhere">{{ detail.provider_error_code }}</p>
          </div>
          <div v-if="detail.network_error_type">
            <span class="text-xs font-medium text-muted">{{ extraLabels?.networkErrorType || 'Network Error Type' }}</span>
            <p class="mt-0.5 font-mono text-xs text-highlighted wrap-anywhere">{{ detail.network_error_type }}</p>
          </div>
        </div>
      </div>

      <!-- Summary message (shown separately when raw error body is also present) -->
      <div v-if="displayMessage && hasErrorBody">
        <span class="text-xs font-medium text-muted">{{ t('usage.errors.message') }}</span>
        <p class="mt-1 text-highlighted wrap-anywhere">{{ displayMessage }}</p>
      </div>

      <!-- Content / Error Body box with top-right 1-click Copy -->
      <div
        v-if="contentText"
        data-testid="error-detail-content-box"
        class="overflow-hidden rounded-xl border border-default bg-muted/60 dark:bg-dark-900/60"
      >
        <div class="flex items-center justify-between gap-2 border-b border-default bg-elevated/70 px-3.5 py-2">
          <span class="text-xs font-semibold text-highlighted">{{ t('usage.errors.detail.content') }}</span>
          <button
            type="button"
            data-testid="copy-error-content-btn"
            class="inline-flex items-center gap-1 rounded-md border border-default bg-default px-2.5 py-1 text-xs font-medium text-muted transition-colors hover:bg-elevated hover:text-highlighted"
            :class="copiedField === 'content' ? 'border-emerald-300 text-emerald-600 dark:border-emerald-500/40 dark:text-emerald-400' : ''"
            @click="handleCopy('content', contentText)"
          >
            <svg v-if="copiedField === 'content'" class="h-3.5 w-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <polyline points="20 6 9 17 4 12" />
            </svg>
            <svg v-else class="h-3.5 w-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <rect width="14" height="14" x="8" y="8" rx="2" ry="2" />
              <path d="M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2" />
            </svg>
            <span>{{ copiedField === 'content' ? t('usage.errors.detail.copied') : t('usage.errors.detail.copy') }}</span>
          </button>
        </div>
        <pre class="overflow-auto max-h-[40dvh] whitespace-pre-wrap wrap-anywhere p-3.5 font-mono text-xs leading-relaxed text-default">{{ contentText }}</pre>
      </div>
    </div>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import { getMyErrorDetail } from '@/api/usage'
import { formatDateTime } from '@/utils/format'
import {
  copyTextSafe,
  formatErrorBodyForDisplay,
  formatErrorCategoryLabel,
  formatErrorDuration,
  formatErrorMessageForStatus,
  formatErrorStatusLabel,
  statusCodeBadgeClass,
} from '@/utils/errorBadges'
import type { UserErrorRequestDetail } from '@/types'

export interface ErrorRequestDetailRecord extends UserErrorRequestDetail {
  user_id?: number
  user_email?: string
  is_self_operated?: boolean
  account_id?: number
  account_name?: string
  upstream_model?: string
  upstream_request_id?: string
  provider_error_code?: string
  network_error_type?: string
}

export interface ErrorDetailExtraLabels {
  user?: string
  requestId?: string
  duration?: string
  accountSection?: string
  accountName?: string
  upstreamModel?: string
  upstreamRequestId?: string
  providerErrorCode?: string
  networkErrorType?: string
}

const props = defineProps<{
  show: boolean
  errorId: number | null
  attempt?: number
  fetchDetailFn?: (id: number, attempt?: number) => Promise<ErrorRequestDetailRecord>
  extraLabels?: ErrorDetailExtraLabels
}>()

const emit = defineEmits<{
  (e: 'update:show', v: boolean): void
}>()

const { t } = useI18n()

const loading = ref(false)
const loadError = ref(false)
const detail = ref<ErrorRequestDetailRecord | null>(null)
const copiedField = ref<'request_id' | 'content' | null>(null)
let copyResetTimer: ReturnType<typeof setTimeout> | null = null

const displayMessage = computed(() =>
  detail.value ? formatErrorMessageForStatus(detail.value.status_code, detail.value.message, t) : ''
)
const hasErrorBody = computed(() => Boolean(detail.value?.error_body?.trim()))
const contentText = computed(() => {
  const d = detail.value
  if (!d) return ''
  const formattedBody = formatErrorBodyForDisplay(d.error_body)
  if (formattedBody) return formattedBody
  if (!displayMessage.value) return ''
  return d.status_code ? `status_code=${d.status_code}, ${displayMessage.value}` : displayMessage.value
})

const hasSelfOperatedMeta = computed(() => {
  const d = detail.value
  if (!d || d.is_self_operated !== true) return false
  return Boolean(
    d.account_name ||
      d.account_id ||
      d.upstream_model ||
      d.upstream_request_id ||
      d.provider_error_code ||
      d.network_error_type
  )
})
let requestVersion = 0

function clearCopyState() {
  copiedField.value = null
  if (copyResetTimer) {
    clearTimeout(copyResetTimer)
    copyResetTimer = null
  }
}

async function handleCopy(field: 'request_id' | 'content', text: string) {
  const ok = await copyTextSafe(text)
  if (!ok) return
  copiedField.value = field
  if (copyResetTimer) clearTimeout(copyResetTimer)
  copyResetTimer = setTimeout(() => {
    copiedField.value = null
    copyResetTimer = null
  }, 1800)
}

onBeforeUnmount(() => {
  clearCopyState()
})

watch(
  [() => props.show, () => props.errorId, () => props.attempt] as const,
  ([show, id, attempt], _, onCleanup) => {
    onCleanup(() => { requestVersion++ })
    if (show && id != null) {
      fetchDetail(id, attempt)
    } else if (!show) {
      loading.value = false
      detail.value = null
      loadError.value = false
      clearCopyState()
    }
  }
)

async function fetchDetail(id: number, attempt?: number) {
  const version = ++requestVersion
  loading.value = true
  loadError.value = false
  detail.value = null
  clearCopyState()
  try {
    const fetcher = props.fetchDetailFn ?? getMyErrorDetail
    const result = attempt && attempt > 0 ? await fetcher(id, attempt) : await fetcher(id)
    if (version === requestVersion) detail.value = result
  } catch (e) {
    if (version !== requestVersion) return
    console.error('[UserErrorDetailModal] Failed to load error detail:', e)
    loadError.value = true
  } finally {
    if (version === requestVersion) loading.value = false
  }
}

const statusClass = statusCodeBadgeClass
</script>
