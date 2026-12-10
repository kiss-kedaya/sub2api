<template>
  <BaseDialog
    :show="show"
    :title="t('admin.usage.zeroOutputDiag.title')"
    width="wide"
    @close="emit('close')"
  >
    <div class="space-y-4 text-sm">
      <!-- Summary strip for the selected usage row -->
      <div
        v-if="row"
        class="flex flex-wrap items-center gap-x-4 gap-y-1.5 rounded-lg border border-default bg-elevated/60 px-3 py-2 text-xs tabular-nums"
      >
        <div>
          <span class="text-muted">ID:</span>
          <span class="ml-1 font-mono font-medium text-highlighted">#{{ row.id }}</span>
        </div>
        <div>
          <span class="text-muted">{{ t('usage.model') }}:</span>
          <span class="ml-1 font-medium text-highlighted">{{ row.model }}</span>
        </div>
        <div>
          <span class="text-muted">{{ t('admin.usage.inputTokens') }}:</span>
          <span class="ml-1 font-medium text-highlighted">{{ (row.input_tokens ?? 0).toLocaleString() }}</span>
        </div>
        <div>
          <span class="text-muted">{{ t('admin.usage.outputTokens') }}:</span>
          <span class="ml-1 font-semibold text-amber-600 dark:text-amber-400">0</span>
        </div>
        <div>
          <span class="text-muted">{{ t('admin.usage.zeroOutputDiag.actualCost') }}:</span>
          <span class="ml-1 font-medium text-green-600 dark:text-green-400">${{ (row.actual_cost ?? 0).toFixed(6) }}</span>
        </div>
      </div>

      <!-- Loading -->
      <div
        v-if="loading"
        data-testid="zero-output-diag-loading"
        class="flex items-center justify-center gap-2 py-10 text-muted"
      >
        <span class="inline-block h-4 w-4 animate-spin rounded-full border-2 border-current border-t-transparent" />
        <span>{{ t('admin.usage.zeroOutputDiag.loading') }}</span>
      </div>

      <!-- Error -->
      <div
        v-else-if="errorMessage"
        data-testid="zero-output-diag-error"
        class="rounded-lg border border-rose-300/80 bg-rose-50/80 p-4 text-rose-700 dark:border-rose-500/40 dark:bg-rose-500/10 dark:text-rose-300"
      >
        <div class="font-medium">{{ errorMessage }}</div>
        <button
          type="button"
          class="mt-2 inline-flex items-center rounded-md border border-rose-300 bg-white px-2.5 py-1 text-xs font-medium text-rose-700 transition-colors hover:bg-rose-50 dark:border-rose-500/40 dark:bg-transparent dark:text-rose-200 dark:hover:bg-rose-500/20"
          @click="() => loadDiagnostic()"
        >
          {{ t('admin.usage.zeroOutputDiag.retry') }}
        </button>
      </div>

      <!-- Not found (pre-upgrade / pruned >3d) -->
      <div
        v-else-if="!diagnostic"
        data-testid="zero-output-diag-empty"
        class="rounded-lg border border-default bg-elevated/40 p-6 text-center text-muted"
      >
        <div class="font-medium text-highlighted">{{ t('admin.usage.zeroOutputDiag.notFoundTitle') }}</div>
        <p class="mt-1 text-xs">{{ t('admin.usage.zeroOutputDiag.notFoundDesc') }}</p>
      </div>

      <!-- Diagnostic detail -->
      <template v-else>
        <!-- Phase explanation banner -->
        <div
          data-testid="zero-output-diag-phase-banner"
          class="rounded-lg border px-3.5 py-3"
          :class="phaseBannerClass"
        >
          <div class="flex flex-wrap items-center justify-between gap-2">
            <span class="text-sm font-semibold">{{ phaseTitle }}</span>
            <div class="flex flex-wrap items-center gap-1.5">
              <span
                v-if="progressBadgeLabel"
                data-testid="zero-output-diag-progress-badge"
                class="rounded px-1.5 py-0.5 text-[11px] font-semibold ring-1 ring-inset"
                :class="progressBadgeClass"
              >
                {{ progressBadgeLabel }}
              </span>
              <span
                v-if="diagnostic.vendor_fingerprint"
                data-testid="zero-output-diag-vendor-badge"
                class="rounded bg-default/80 px-1.5 py-0.5 font-mono text-[11px] font-medium text-highlighted ring-1 ring-inset ring-current/25"
              >
                {{ diagnostic.vendor_fingerprint }}
              </span>
              <span class="rounded px-1.5 py-0.5 font-mono text-[11px] ring-1 ring-inset ring-current/25">
                {{ diagnostic.phase || 'unknown' }}
              </span>
            </div>
          </div>
          <p class="mt-1 text-xs opacity-90">{{ phaseDescription }}</p>
        </div>

        <!-- Pre-waive vs actual cost comparison -->
        <div
          v-if="hasCostComparison"
          data-testid="zero-output-diag-cost-comparison"
          class="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-default bg-elevated/50 px-3.5 py-2.5 text-xs tabular-nums"
        >
          <div class="flex flex-wrap items-center gap-x-4 gap-y-1">
            <span class="font-semibold text-highlighted">{{ t('admin.usage.zeroOutputDiag.costComparison') }}:</span>
            <span v-if="diagnostic.pre_waive_cost != null">
              <span class="text-muted">{{ t('admin.usage.zeroOutputDiag.preWaiveCost') }}:</span>
              <span class="ml-1 font-mono font-semibold text-amber-700 dark:text-amber-300">
                ${{ Number(diagnostic.pre_waive_cost).toFixed(6) }}
              </span>
            </span>
            <span class="text-dimmed">→</span>
            <span>
              <span class="text-muted">{{ t('admin.usage.zeroOutputDiag.actualCost') }}:</span>
              <span class="ml-1 font-mono font-semibold text-emerald-600 dark:text-emerald-400">
                ${{ Number(row?.actual_cost ?? 0).toFixed(6) }}
              </span>
            </span>
          </div>
          <span
            v-if="diagnostic.waive_reason"
            data-testid="zero-output-diag-waive-reason"
            class="inline-flex items-center rounded-md bg-emerald-50 px-2 py-0.5 font-mono text-[11px] font-medium text-emerald-700 ring-1 ring-inset ring-emerald-200 dark:bg-emerald-500/15 dark:text-emerald-300 dark:ring-emerald-500/30"
          >
            {{ t('admin.usage.zeroOutputDiag.waiveReason') }}: {{ diagnostic.waive_reason }}
          </span>
        </div>

        <!-- Metadata grid -->
        <div class="grid grid-cols-2 gap-2.5 text-xs tabular-nums sm:grid-cols-3">
          <div class="rounded-lg border border-default bg-elevated/40 px-3 py-2">
            <div class="text-muted">{{ t('admin.usage.zeroOutputDiag.upstreamStatus') }}</div>
            <div class="mt-0.5 font-mono font-semibold text-highlighted">
              {{ diagnostic.upstream_status > 0 ? `HTTP ${diagnostic.upstream_status}` : t('admin.usage.zeroOutputDiag.noUpstreamResponse') }}
            </div>
          </div>
          <div class="rounded-lg border border-default bg-elevated/40 px-3 py-2">
            <div class="text-muted">{{ t('admin.usage.zeroOutputDiag.requestWritten') }}</div>
            <div class="mt-0.5 font-medium text-highlighted">
              {{ diagnostic.request_written ? t('common.yes') : t('common.no') }}
            </div>
          </div>
          <div class="rounded-lg border border-default bg-elevated/40 px-3 py-2">
            <div class="text-muted">{{ t('admin.usage.zeroOutputDiag.duration') }}</div>
            <div class="mt-0.5 font-mono font-medium text-highlighted">{{ formatDurationMs(diagnostic.duration_ms) }}</div>
          </div>
          <div class="rounded-lg border border-default bg-elevated/40 px-3 py-2">
            <div class="text-muted">{{ t('admin.usage.zeroOutputDiag.bytesTransfer') }}</div>
            <div class="mt-0.5 font-mono font-medium text-highlighted">
              {{ t('admin.usage.zeroOutputDiag.bytesSummary', { up: diagnostic.response_bytes, down: diagnostic.downstream_bytes }) }}
            </div>
          </div>
          <div class="rounded-lg border border-default bg-elevated/40 px-3 py-2">
            <div class="text-muted">{{ t('admin.usage.zeroOutputDiag.sseEvents') }}</div>
            <div class="mt-0.5 font-mono font-medium text-highlighted">
              {{ diagnostic.sse_event_count }}
              <span v-if="diagnostic.last_sse_event_type" class="ml-1 text-muted">({{ diagnostic.last_sse_event_type }})</span>
            </div>
          </div>
          <div class="rounded-lg border border-default bg-elevated/40 px-3 py-2">
            <div class="text-muted">{{ t('admin.usage.upstreamRequestId') }}</div>
            <div class="mt-0.5 flex items-center gap-1.5">
              <span class="truncate font-mono font-medium text-highlighted" :title="diagnostic.upstream_request_id || '-'">
                {{ diagnostic.upstream_request_id || '-' }}
              </span>
              <button
                v-if="diagnostic.upstream_request_id"
                type="button"
                class="shrink-0 rounded px-1 py-0.5 text-[11px] text-primary-600 transition-colors hover:bg-primary-50 dark:text-primary-400 dark:hover:bg-primary-500/15"
                @click="() => copyText(diagnostic!.upstream_request_id, t('admin.usage.upstreamRequestIdCopied'))"
              >
                {{ t('common.copy') }}
              </button>
            </div>
          </div>
          <div
            v-if="diagnostic.delivered_content_bytes !== undefined"
            data-testid="zero-output-diag-delivered-bytes"
            class="rounded-lg border border-default bg-elevated/40 px-3 py-2"
          >
            <div class="text-muted">{{ t('admin.usage.zeroOutputDiag.deliveredBytes') }}</div>
            <div class="mt-0.5 font-mono font-medium text-highlighted">
              {{ formatDiagnosticBytes(diagnostic.delivered_content_bytes) }}
            </div>
          </div>
          <div
            v-if="diagnostic.stop_reason"
            data-testid="zero-output-diag-stop-reason"
            class="rounded-lg border border-default bg-elevated/40 px-3 py-2"
          >
            <div class="text-muted">{{ t('admin.usage.zeroOutputDiag.stopReason') }}</div>
            <div class="mt-0.5 font-mono font-medium text-highlighted">
              {{ diagnostic.stop_reason }}
            </div>
          </div>
          <div
            v-if="diagnostic.vendor_fingerprint"
            class="rounded-lg border border-default bg-elevated/40 px-3 py-2"
          >
            <div class="text-muted">{{ t('admin.usage.zeroOutputDiag.vendorFingerprint') }}</div>
            <div class="mt-0.5 font-mono font-medium text-highlighted">
              {{ diagnostic.vendor_fingerprint }}
            </div>
          </div>
        </div>

        <!-- Error summary if present -->
        <div
          v-if="diagnostic.error_summary"
          class="rounded-lg border border-default bg-elevated/40 px-3 py-2 text-xs"
        >
          <span class="font-medium text-muted">{{ t('admin.usage.zeroOutputDiag.errorSummary') }}:</span>
          <span class="ml-1.5 font-mono text-highlighted">{{ diagnostic.error_summary }}</span>
        </div>

        <!-- Redacted Upstream Headers -->
        <div class="space-y-1.5">
          <div class="flex items-center justify-between gap-2">
            <h4 class="text-xs font-semibold text-highlighted">
              {{ t('admin.usage.zeroOutputDiag.upstreamHeaders') }}
            </h4>
            <button
              v-if="formattedHeaders"
              type="button"
              data-testid="zero-output-diag-copy-headers"
              class="rounded border border-default px-2 py-0.5 text-xs text-toned transition-colors hover:bg-elevated"
              @click="() => copyText(formattedHeaders, t('admin.usage.zeroOutputDiag.copied'))"
            >
              {{ t('common.copy') }}
            </button>
          </div>
          <pre
            v-if="formattedHeaders"
            data-testid="zero-output-diag-headers"
            class="max-h-48 overflow-auto rounded-lg border border-default bg-elevated/70 p-3 font-mono text-xs leading-relaxed text-highlighted whitespace-pre-wrap break-all"
          >{{ formattedHeaders }}</pre>
          <div v-else class="rounded-lg border border-dashed border-default px-3 py-2.5 text-xs text-muted">
            {{ t('admin.usage.zeroOutputDiag.noHeaders') }}
          </div>
        </div>

        <!-- Raw Upstream Response Body Snippet -->
        <div class="space-y-1.5">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <div class="flex items-center gap-2">
              <h4 class="text-xs font-semibold text-highlighted">
                {{ t('admin.usage.zeroOutputDiag.upstreamBody') }}
              </h4>
              <span
                v-if="diagnostic.body_truncated"
                class="rounded bg-amber-100 px-1.5 py-0.5 text-[11px] font-medium text-amber-800 dark:bg-amber-500/20 dark:text-amber-300"
              >
                {{ t('admin.usage.zeroOutputDiag.bodyTruncatedBadge', { bytes: diagnostic.body_bytes_total.toLocaleString() }) }}
              </span>
            </div>
            <button
              v-if="diagnostic.upstream_body_snippet"
              type="button"
              data-testid="zero-output-diag-copy-body"
              class="rounded border border-default px-2 py-0.5 text-xs text-toned transition-colors hover:bg-elevated"
              @click="() => copyText(diagnostic!.upstream_body_snippet, t('admin.usage.zeroOutputDiag.copied'))"
            >
              {{ t('common.copy') }}
            </button>
          </div>
          <pre
            v-if="diagnostic.upstream_body_snippet"
            data-testid="zero-output-diag-body"
            class="max-h-80 overflow-auto rounded-lg border border-default bg-elevated/70 p-3 font-mono text-xs leading-relaxed text-highlighted whitespace-pre-wrap break-all"
          >{{ diagnostic.upstream_body_snippet }}</pre>
          <div v-else class="rounded-lg border border-dashed border-default px-3 py-2.5 text-xs text-muted">
            {{ t('admin.usage.zeroOutputDiag.noBody') }}
          </div>
        </div>

        <!-- Collapsible Raw Usage JSON -->
        <div
          v-if="formattedRawUsageJson"
          data-testid="zero-output-diag-raw-usage-section"
          class="space-y-1.5 rounded-lg border border-default bg-elevated/40 p-3"
        >
          <div class="flex flex-wrap items-center justify-between gap-2">
            <button
              type="button"
              data-testid="zero-output-diag-raw-usage-toggle"
              class="inline-flex items-center gap-1.5 text-xs font-semibold text-highlighted transition-colors hover:text-primary"
              @click="() => { rawUsageExpanded = !rawUsageExpanded }"
            >
              <span>{{ t('admin.usage.zeroOutputDiag.rawUsageJson') }}</span>
              <span class="rounded bg-default px-1.5 py-0.5 text-[11px] font-medium text-muted ring-1 ring-inset ring-default">
                {{ rawUsageExpanded ? t('admin.usage.zeroOutputDiag.collapseRawUsage') : t('admin.usage.zeroOutputDiag.expandRawUsage') }}
              </span>
            </button>
            <button
              type="button"
              data-testid="zero-output-diag-copy-raw-usage"
              class="rounded border border-default px-2 py-0.5 text-xs text-toned transition-colors hover:bg-elevated"
              @click="() => copyText(formattedRawUsageJson, t('admin.usage.zeroOutputDiag.copied'))"
            >
              {{ t('common.copy') }}
            </button>
          </div>
          <pre
            v-if="rawUsageExpanded"
            data-testid="zero-output-diag-raw-usage-json"
            class="max-h-60 overflow-auto rounded-lg border border-default bg-default p-3 font-mono text-xs leading-relaxed text-highlighted whitespace-pre-wrap break-all"
          >{{ formattedRawUsageJson }}</pre>
        </div>
      </template>
    </div>

    <template #footer>
      <div class="flex flex-wrap items-center justify-between gap-2">
        <div>
          <button
            v-if="correlatedClientRequestId"
            type="button"
            data-testid="zero-output-diag-view-ops-errors"
            class="inline-flex items-center gap-1.5 rounded-lg border border-primary/30 bg-primary/10 px-3 py-1.5 text-xs font-medium text-primary transition-colors hover:bg-primary/15"
            @click="() => emit('viewOpsErrors', correlatedClientRequestId)"
          >
            <span>{{ t('admin.usage.zeroOutputDiag.viewOpsErrors') }}</span>
            <span class="font-mono text-[11px] opacity-80">{{ correlatedClientRequestId }}</span>
          </button>
        </div>
        <button
          type="button"
          class="rounded-md border border-default bg-elevated px-3.5 py-1.5 text-xs font-medium text-highlighted transition-colors hover:bg-accented"
          @click="() => emit('close')"
        >
          {{ t('common.close') }}
        </button>
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import { adminUsageAPI, type UsageZeroOutputDiagnostic } from '@/api/admin/usage'
import { useClipboard } from '@/composables/useClipboard'
import { formatDiagnosticBytes, normalizeUpstreamProgress } from '@/utils/zeroOutputBilling'
import type { AdminUsageLog } from '@/types'

interface Props {
  show: boolean
  row: AdminUsageLog | null
}

const props = defineProps<Props>()
const emit = defineEmits<{
  close: []
  viewOpsErrors: [clientRequestId: string]
}>()

const { t } = useI18n()
const { copyToClipboard } = useClipboard()

const loading = ref(false)
const errorMessage = ref('')
const diagnostic = ref<UsageZeroOutputDiagnostic | null>(null)
const rawUsageExpanded = ref(false)
let fetchSeq = 0

const loadDiagnostic = async () => {
  const rowId = props.row?.id
  if (!props.show || !rowId || rowId <= 0) {
    diagnostic.value = null
    errorMessage.value = ''
    return
  }
  const seq = ++fetchSeq
  loading.value = true
  errorMessage.value = ''
  diagnostic.value = null
  rawUsageExpanded.value = false
  try {
    const resp = await adminUsageAPI.getZeroOutputDiagnostic(rowId)
    if (seq !== fetchSeq) return
    diagnostic.value = resp.found ? resp.diagnostic : null
  } catch (err) {
    if (seq !== fetchSeq) return
    const msg = err instanceof Error ? err.message : ''
    errorMessage.value = msg || t('admin.usage.zeroOutputDiag.loadFailed')
  } finally {
    if (seq === fetchSeq) {
      loading.value = false
    }
  }
}

watch(
  () => [props.show, props.row?.id] as const,
  ([visible]) => {
    if (visible) {
      void loadDiagnostic()
    } else {
      fetchSeq++
      loading.value = false
      errorMessage.value = ''
    }
  },
  { immediate: true },
)

const formattedHeaders = computed(() => {
  const hdr = diagnostic.value?.upstream_headers
  if (!hdr || typeof hdr !== 'object' || Object.keys(hdr).length === 0) {
    return ''
  }
  try {
    return JSON.stringify(hdr, null, 2)
  } catch {
    return ''
  }
})

const formattedRawUsageJson = computed(() => {
  const raw = diagnostic.value?.raw_usage_json
  if (raw == null) return ''
  if (typeof raw === 'string') {
    const trimmed = raw.trim()
    if (!trimmed || trimmed === 'null' || trimmed === '{}') return ''
    try {
      return JSON.stringify(JSON.parse(trimmed), null, 2)
    } catch {
      return trimmed
    }
  }
  if (typeof raw === 'object' && Object.keys(raw).length > 0) {
    try {
      return JSON.stringify(raw, null, 2)
    } catch {
      return ''
    }
  }
  return ''
})

const normalizedProgress = computed(() => normalizeUpstreamProgress(diagnostic.value?.upstream_progress))

const progressBadgeLabel = computed(() => {
  if (normalizedProgress.value === 'none') return t('admin.usage.zeroOutputDiag.progress.none')
  if (normalizedProgress.value === 'accepted') return t('admin.usage.zeroOutputDiag.progress.accepted')
  if (normalizedProgress.value === 'delivered') return t('admin.usage.zeroOutputDiag.progress.delivered')
  return ''
})

const progressBadgeClass = computed(() => {
  if (normalizedProgress.value === 'none') {
    return 'bg-emerald-50 text-emerald-700 ring-emerald-200 dark:bg-emerald-500/15 dark:text-emerald-300 dark:ring-emerald-500/30'
  }
  if (normalizedProgress.value === 'accepted') {
    return 'bg-amber-50 text-amber-800 ring-amber-200 dark:bg-amber-500/15 dark:text-amber-300 dark:ring-amber-500/30'
  }
  if (normalizedProgress.value === 'delivered') {
    return 'bg-sky-50 text-sky-700 ring-sky-200 dark:bg-sky-500/15 dark:text-sky-300 dark:ring-sky-500/30'
  }
  return 'bg-elevated text-toned ring-default'
})

const hasCostComparison = computed(() => {
  const d = diagnostic.value
  if (!d) return false
  return (d.pre_waive_cost != null && d.pre_waive_cost > 0) || Boolean(d.waive_reason?.trim())
})

const correlatedClientRequestId = computed(() =>
  String(diagnostic.value?.client_request_id || props.row?.client_request_id || '').trim()
)

const phaseTitle = computed(() => {
  const phase = diagnostic.value?.phase || ''
  switch (phase) {
    case 'pre_header_client_cancel':
      return t('admin.usage.zeroOutputDiag.phases.preHeaderClientCancelTitle')
    case 'post_header_client_cancel':
      return t('admin.usage.zeroOutputDiag.phases.postHeaderClientCancelTitle')
    case 'upstream_zero_output':
      return t('admin.usage.zeroOutputDiag.phases.upstreamZeroOutputTitle')
    case 'stream_truncated':
      return t('admin.usage.zeroOutputDiag.phases.streamTruncatedTitle')
    case 'policy_refusal':
      return t('admin.usage.zeroOutputDiag.phases.policyRefusalTitle')
    case 'capture_unavailable':
      return t('admin.usage.zeroOutputDiag.phases.captureUnavailableTitle')
    default:
      return t('admin.usage.zeroOutputDiag.phases.unknownTitle')
  }
})

const phaseDescription = computed(() => {
  const phase = diagnostic.value?.phase || ''
  switch (phase) {
    case 'pre_header_client_cancel':
      return t('admin.usage.zeroOutputDiag.phases.preHeaderClientCancelDesc')
    case 'post_header_client_cancel':
      return t('admin.usage.zeroOutputDiag.phases.postHeaderClientCancelDesc')
    case 'upstream_zero_output':
      return t('admin.usage.zeroOutputDiag.phases.upstreamZeroOutputDesc')
    case 'stream_truncated':
      return t('admin.usage.zeroOutputDiag.phases.streamTruncatedDesc')
    case 'policy_refusal':
      return t('admin.usage.zeroOutputDiag.phases.policyRefusalDesc')
    case 'capture_unavailable':
      return t('admin.usage.zeroOutputDiag.phases.captureUnavailableDesc')
    default:
      return t('admin.usage.zeroOutputDiag.phases.unknownDesc')
  }
})

const phaseBannerClass = computed(() => {
  const phase = diagnostic.value?.phase || ''
  switch (phase) {
    case 'pre_header_client_cancel':
      return 'border-amber-300/80 bg-amber-50/80 text-amber-900 dark:border-amber-500/40 dark:bg-amber-500/10 dark:text-amber-200'
    case 'post_header_client_cancel':
    case 'stream_truncated':
      return 'border-orange-300/80 bg-orange-50/80 text-orange-900 dark:border-orange-500/40 dark:bg-orange-500/10 dark:text-orange-200'
    case 'upstream_zero_output':
    case 'policy_refusal':
      return 'border-rose-300/80 bg-rose-50/80 text-rose-900 dark:border-rose-500/40 dark:bg-rose-500/10 dark:text-rose-200'
    default:
      return 'border-default bg-elevated/60 text-highlighted'
  }
})

const formatDurationMs = (ms: number | null | undefined): string => {
  if (ms == null || ms <= 0) return '-'
  if (ms < 1000) return `${ms}ms`
  return `${(ms / 1000).toFixed(2)}s`
}

const copyText = async (value: string, message: string) => {
  await copyToClipboard(value, message)
}
</script>
