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

const props = defineProps<{
  show: boolean
  errorId: number | null
}>()

const emit = defineEmits<{
  (e: 'update:show', v: boolean): void
}>()

const { t } = useI18n()

const loading = ref(false)
const loadError = ref(false)
const detail = ref<UserErrorRequestDetail | null>(null)
const displayMessage = computed(() =>
  detail.value ? formatErrorMessageForStatus(detail.value.status_code, detail.value.message, t) : ''
)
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
    const result = await getMyErrorDetail(id)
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
