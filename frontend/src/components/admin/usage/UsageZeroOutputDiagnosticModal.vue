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
            <span class="rounded px-1.5 py-0.5 font-mono text-[11px] ring-1 ring-inset ring-current/25">
              {{ diagnostic.phase || 'unknown' }}
            </span>
          </div>
          <p class="mt-1 text-xs opacity-90">{{ phaseDescription }}</p>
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
      </template>
    </div>

    <template #footer>
      <div class="flex justify-end">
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
import type { AdminUsageLog } from '@/types'

interface Props {
  show: boolean
  row: AdminUsageLog | null
}

const props = defineProps<Props>()
const emit = defineEmits<{
  close: []
}>()

const { t } = useI18n()
const { copyToClipboard } = useClipboard()

const loading = ref(false)
const errorMessage = ref('')
const diagnostic = ref<UsageZeroOutputDiagnostic | null>(null)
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
