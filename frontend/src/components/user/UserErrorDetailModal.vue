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
      <div class="grid grid-cols-2 gap-x-6 gap-y-3">
        <!-- Time -->
        <div>
          <span class="font-medium text-muted">{{ t('usage.errors.time') }}</span>
          <p class="mt-0.5 tabular-nums text-highlighted">{{ formatDateTime(detail.created_at) }}</p>
        </div>
        <!-- Model -->
        <div>
          <span class="font-medium text-muted">{{ t('usage.errors.model') }}</span>
          <p class="mt-0.5 text-highlighted">{{ detail.model || '-' }}</p>
        </div>
        <!-- Endpoint -->
        <div>
          <span class="font-medium text-muted">{{ t('usage.errors.endpoint') }}</span>
          <p class="mt-0.5 text-highlighted">{{ detail.inbound_endpoint || '-' }}</p>
        </div>
        <!-- Status Code -->
        <div>
          <span class="font-medium text-muted">{{ t('usage.errors.status') }}</span>
          <p class="mt-0.5">
            <span
              class="inline-flex items-center rounded-sm px-2 py-0.5 text-xs font-medium tabular-nums"
              :class="statusClass(detail.status_code)"
            >{{ formatErrorStatusLabel(detail.status_code, t) }}</span>
          </p>
        </div>
        <!-- Category -->
        <div>
          <span class="font-medium text-muted">{{ t('usage.errors.category') }}</span>
          <p class="mt-0.5 text-highlighted">{{ formatErrorCategoryLabel(detail.status_code, detail.category, t) }}</p>
        </div>
        <!-- Platform -->
        <div>
          <span class="font-medium text-muted">{{ t('usage.errors.platform') }}</span>
          <p class="mt-0.5 text-highlighted">{{ detail.platform || '-' }}</p>
        </div>
        <!-- Upstream status code -->
        <div v-if="detail.upstream_status_code != null">
          <span class="font-medium text-muted">{{ t('usage.errors.detail.upstreamStatus') }}</span>
          <p class="mt-0.5 tabular-nums text-highlighted">{{ detail.upstream_status_code }}</p>
        </div>
        <!-- Customer user (optional, owner console view) -->
        <div v-if="extraLabels?.user && (detail.user_email || detail.user_id)">
          <span class="font-medium text-muted">{{ extraLabels.user }}</span>
          <p class="mt-0.5 text-highlighted wrap-anywhere">{{ detail.user_email || `#${detail.user_id}` }}</p>
        </div>
        <!-- Request ID (optional, owner console view) -->
        <div v-if="extraLabels?.requestId && detail.request_id">
          <span class="font-medium text-muted">{{ extraLabels.requestId }}</span>
          <p class="mt-0.5 font-mono text-xs text-highlighted wrap-anywhere">{{ detail.request_id }}</p>
        </div>
        <!-- Duration (optional, owner console view) -->
        <div v-if="extraLabels?.duration && detail.duration_ms != null">
          <span class="font-medium text-muted">{{ extraLabels.duration }}</span>
          <p class="mt-0.5 tabular-nums text-highlighted">{{ detail.duration_ms }} ms</p>
        </div>
      </div>

      <!-- Self-operated safe diagnostics (strictly shown only when detail.is_self_operated === true) -->
      <div
        v-if="hasSelfOperatedMeta"
        data-testid="error-detail-self-operated-meta"
        class="rounded-lg border border-default bg-elevated/60 p-3 space-y-2.5"
      >
        <div v-if="extraLabels?.accountSection" class="text-xs font-semibold text-highlighted">
          {{ extraLabels.accountSection }}
        </div>
        <div class="grid grid-cols-2 gap-x-6 gap-y-2.5">
          <div v-if="detail.account_name || detail.account_id">
            <span class="font-medium text-muted">{{ extraLabels?.accountName || 'Account' }}</span>
            <p class="mt-0.5 text-highlighted wrap-anywhere">
              {{ detail.account_name || `#${detail.account_id}` }}
            </p>
          </div>
          <div v-if="detail.upstream_model">
            <span class="font-medium text-muted">{{ extraLabels?.upstreamModel || 'Upstream Model' }}</span>
            <p class="mt-0.5 font-mono text-xs text-highlighted wrap-anywhere">{{ detail.upstream_model }}</p>
          </div>
          <div v-if="detail.upstream_request_id">
            <span class="font-medium text-muted">{{ extraLabels?.upstreamRequestId || 'Upstream Request ID' }}</span>
            <p class="mt-0.5 font-mono text-xs text-highlighted wrap-anywhere">{{ detail.upstream_request_id }}</p>
          </div>
          <div v-if="detail.provider_error_code">
            <span class="font-medium text-muted">{{ extraLabels?.providerErrorCode || 'Provider Error Code' }}</span>
            <p class="mt-0.5 font-mono text-xs text-highlighted wrap-anywhere">{{ detail.provider_error_code }}</p>
          </div>
          <div v-if="detail.network_error_type">
            <span class="font-medium text-muted">{{ extraLabels?.networkErrorType || 'Network Error Type' }}</span>
            <p class="mt-0.5 font-mono text-xs text-highlighted wrap-anywhere">{{ detail.network_error_type }}</p>
          </div>
        </div>
      </div>

      <!-- Message -->
      <div v-if="displayMessage">
        <span class="font-medium text-muted">{{ t('usage.errors.message') }}</span>
        <p class="mt-0.5 text-highlighted wrap-anywhere">{{ displayMessage }}</p>
      </div>

      <!-- Error Body -->
      <div v-if="detail.error_body">
        <span class="font-medium text-muted">{{ t('usage.errors.detail.responseBody') }}</span>
        <pre class="mt-1 overflow-auto max-h-[40dvh] whitespace-pre-wrap wrap-anywhere rounded-lg bg-muted border border-default p-3 text-xs text-default">{{ detail.error_body }}</pre>
      </div>
    </div>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import { getMyErrorDetail } from '@/api/usage'
import { formatDateTime } from '@/utils/format'
import {
  formatErrorCategoryLabel,
  formatErrorMessageForStatus,
  formatErrorStatusLabel,
  statusCodeBadgeClass,
} from '@/utils/errorBadges'
import type { UserErrorRequestDetail } from '@/types'

export interface ErrorRequestDetailRecord extends UserErrorRequestDetail {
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
  fetchDetailFn?: (id: number) => Promise<ErrorRequestDetailRecord>
  extraLabels?: ErrorDetailExtraLabels
}>()

const emit = defineEmits<{
  (e: 'update:show', v: boolean): void
}>()

const { t } = useI18n()

const loading = ref(false)
const loadError = ref(false)
const detail = ref<ErrorRequestDetailRecord | null>(null)
const displayMessage = computed(() =>
  detail.value ? formatErrorMessageForStatus(detail.value.status_code, detail.value.message, t) : ''
)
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

watch(
  [() => props.show, () => props.errorId] as const,
  ([show, id], _, onCleanup) => {
    onCleanup(() => { requestVersion++ })
    if (show && id != null) {
      fetchDetail(id)
    } else if (!show) {
      detail.value = null
      loadError.value = false
    }
  }
)

async function fetchDetail(id: number) {
  const version = ++requestVersion
  loading.value = true
  loadError.value = false
  detail.value = null
  try {
    const fetcher = props.fetchDetailFn ?? getMyErrorDetail
    const result = await fetcher(id)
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
