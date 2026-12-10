<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Select from '@/components/common/Select.vue'
import OpsErrorLogTable from './OpsErrorLogTable.vue'
import { opsAPI, type OpsErrorLog } from '@/api/admin/ops'
import { buildOpsErrorTimeParams } from '../utils/opsErrorParams'

interface Props {
  show: boolean
  timeRange: string
  customStartTime?: string | null
  customEndTime?: string | null
  platform?: string
  groupId?: number | null
  errorType: 'request' | 'upstream'
  resumeState?: boolean
  initialClientRequestId?: string
  initialUpstreamRequestId?: string
}

const props = defineProps<Props>()
const emit = defineEmits<{
  (e: 'update:show', value: boolean): void
  (e: 'openErrorDetail', errorId: number): void
  (e: 'update:clientRequestId', value: string): void
  (e: 'update:upstreamRequestId', value: string): void
}>()

const { t } = useI18n()


const loading = ref(false)
const rows = ref<OpsErrorLog[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = ref(10)

const q = ref('')
const clientRequestId = ref('')
const upstreamRequestId = ref('')
const statusCode = ref<number | 'other' | null>(null)
const phase = ref<string>('')
const errorOwner = ref<string>('')
const viewMode = ref<'errors' | 'excluded' | 'all'>('errors')


const modalTitle = computed(() => {
  return props.errorType === 'upstream' ? t('admin.ops.errorDetails.upstreamErrors') : t('admin.ops.errorDetails.requestErrors')
})

const statusCodeSelectOptions = computed(() => {
  const codes = [400, 401, 403, 404, 409, 422, 429, 500, 502, 503, 504, 529]
  return [
    { value: null, label: t('common.all') },
    ...codes.map((c) => ({ value: c, label: String(c) })),
    { value: 'other', label: t('admin.ops.errorDetails.statusCodeOther') || 'Other' }
  ]
})

const ownerSelectOptions = computed(() => {
  return [
    { value: '', label: t('common.all') },
    { value: 'provider', label: t('admin.ops.errorDetails.owner.provider') || 'provider' },
    { value: 'client', label: t('admin.ops.errorDetails.owner.client') || 'client' },
    { value: 'platform', label: t('admin.ops.errorDetails.owner.platform') || 'platform' }
  ]
})


const viewModeSelectOptions = computed(() => {
  return [
    { value: 'errors', label: t('admin.ops.errorDetails.viewErrors') || 'errors' },
    { value: 'excluded', label: t('admin.ops.errorDetails.viewExcluded') || 'excluded' },
    { value: 'all', label: t('common.all') }
  ]
})

const phaseSelectOptions = computed(() => {
  const options = [
    { value: '', label: t('common.all') },
    { value: 'request', label: t('admin.ops.errorDetails.phase.request') || 'request' },
    { value: 'auth', label: t('admin.ops.errorDetails.phase.auth') || 'auth' },
    { value: 'account_auth', label: t('admin.ops.errorDetails.phase.account_auth') || 'account_auth' },
    { value: 'routing', label: t('admin.ops.errorDetails.phase.routing') || 'routing' },
    { value: 'upstream', label: t('admin.ops.errorDetails.phase.upstream') || 'upstream' },
    { value: 'network', label: t('admin.ops.errorDetails.phase.network') || 'network' },
    { value: 'internal', label: t('admin.ops.errorDetails.phase.internal') || 'internal' }
  ]
  return options
})

function close() {
  emit('update:show', false)
}

const sortBy = ref('created_at')
const sortOrder = ref<'asc' | 'desc'>('desc')

function onSort(nextSortBy: string, nextSortOrder: 'asc' | 'desc') {
  sortBy.value = nextSortBy
  sortOrder.value = nextSortOrder
  page.value = 1
  void fetchErrorLogs()
}

let latestFetchId = 0

async function fetchErrorLogs() {
  if (!props.show) return

  const fetchId = ++latestFetchId
  loading.value = true
  try {
    const params: Record<string, any> = {
      page: page.value,
      page_size: pageSize.value,
      view: viewMode.value,
      sort_by: sortBy.value,
      sort_order: sortOrder.value
    }
    Object.assign(params, buildOpsErrorTimeParams(props.timeRange, props.customStartTime, props.customEndTime))

    if (props.timeRange === 'custom') {
      if (props.customStartTime && props.customEndTime) {
        params.start_time = props.customStartTime
        params.end_time = props.customEndTime
        delete params.time_range
      } else {
        // Safety fallback: avoid sending time_range=custom (backend doesn't support it)
        params.time_range = '1h'
      }
    }

    const platform = String(props.platform || '').trim()
    if (platform) params.platform = platform
    if (typeof props.groupId === 'number' && props.groupId > 0) params.group_id = props.groupId

    if (q.value.trim()) params.q = q.value.trim()
    if (clientRequestId.value.trim()) params.client_request_id = clientRequestId.value.trim()
    if (upstreamRequestId.value.trim()) params.upstream_request_id = upstreamRequestId.value.trim()
    if (statusCode.value === 'other') params.status_codes_other = '1'
    else if (typeof statusCode.value === 'number') params.status_codes = String(statusCode.value)

    const phaseVal = String(phase.value || '').trim()
    if (phaseVal) params.phase = phaseVal

    const ownerVal = String(errorOwner.value || '').trim()
    if (ownerVal) params.error_owner = ownerVal


    const res = props.errorType === 'upstream'
      ? await opsAPI.listUpstreamErrors(params)
      : await opsAPI.listRequestErrors(params)
    if (fetchId !== latestFetchId) return
    rows.value = res.items || []
    total.value = res.total || 0
  } catch (err) {
    if (fetchId !== latestFetchId) return
    console.error('[OpsErrorDetailsModal] Failed to fetch error logs', err)
    rows.value = []
    total.value = 0
  } finally {
    if (fetchId === latestFetchId) {
      loading.value = false
    }
  }
}

  function resetFilters(preserveInitialIds = false) {
    q.value = ''
    clientRequestId.value = preserveInitialIds ? String(props.initialClientRequestId || '').trim() : ''
    upstreamRequestId.value = preserveInitialIds ? String(props.initialUpstreamRequestId || '').trim() : ''
    if (!preserveInitialIds) {
      emit('update:clientRequestId', '')
      emit('update:upstreamRequestId', '')
    }
    statusCode.value = null
    phase.value = props.errorType === 'upstream' ? 'upstream' : ''
    errorOwner.value = ''
    viewMode.value = 'errors'
    page.value = 1
    void fetchErrorLogs()
  }


watch(
  () => props.show,
  (open) => {
    if (!open) {
      latestFetchId++
      loading.value = false
      return
    }
    if (props.resumeState) return
    page.value = 1
    pageSize.value = 10
    resetFilters(true)
  },
  { immediate: true }
)

watch(
  [() => props.initialClientRequestId, () => props.initialUpstreamRequestId],
  ([nextClientId, nextUpstreamId]) => {
    if (!props.show) return
    const cleanedClient = String(nextClientId || '').trim()
    const cleanedUpstream = String(nextUpstreamId || '').trim()
    let changed = false
    if (cleanedClient !== clientRequestId.value.trim()) {
      clientRequestId.value = cleanedClient
      changed = true
    }
    if (cleanedUpstream !== upstreamRequestId.value.trim()) {
      upstreamRequestId.value = cleanedUpstream
      changed = true
    }
    if (changed) {
      page.value = 1
      void fetchErrorLogs()
    }
  }
)

watch(
  [() => props.timeRange, () => props.customStartTime, () => props.customEndTime, () => props.platform, () => props.groupId],
  () => {
    if (!props.show) return
    page.value = 1
    void fetchErrorLogs()
  }
)

watch(
  [page, pageSize],
  () => {
    if (!props.show) return
    void fetchErrorLogs()
  }
)

let searchTimeout: number | null = null
watch(
  [q, clientRequestId, upstreamRequestId],
  () => {
    if (!props.show) return
    emit('update:clientRequestId', clientRequestId.value.trim())
    emit('update:upstreamRequestId', upstreamRequestId.value.trim())
    if (searchTimeout) window.clearTimeout(searchTimeout)
    searchTimeout = window.setTimeout(() => {
      page.value = 1
      void fetchErrorLogs()
    }, 350)
  }
)

watch(
  [statusCode, phase, errorOwner, viewMode],
  () => {
    if (!props.show) return
    page.value = 1
    fetchErrorLogs()
  }
)
</script>

<template>
  <BaseDialog :show="show" :title="modalTitle" width="full" @close="close">
    <div class="flex h-full min-h-0 flex-col">
      <!-- Filters -->
      <div class="mb-4 flex-shrink-0 border-b border-default pb-4">
        <div class="grid grid-cols-2 gap-2 md:grid-cols-10">
          <div class="col-span-2 compact-select">
            <div class="relative group">
              <div class="pointer-events-none absolute inset-y-0 left-0 flex items-center pl-3">
                <svg
                  class="h-3.5 w-3.5 text-dimmed transition-colors group-focus-within:text-primary"
                  fill="none"
                  viewBox="0 0 24 24"
                  stroke="currentColor"
                >
                  <path stroke-linecap="round" stroke-linejoin="round" stroke-width="2.5" d="M21 21l-6-6m2-5a7 7 0 11-14 0 7 7 0 0114 0z" />
                </svg>
              </div>
              <input
                v-model="q"
                type="text"
                class="input rounded-lg py-1.5 pl-9 pr-3 text-xs"
                :placeholder="t('admin.ops.errorDetails.searchPlaceholder')"
              />
            </div>
          </div>

          <div class="col-span-2 md:col-span-2">
            <input
              v-model="clientRequestId"
              type="text"
              data-testid="ops-errors-client-request-id-filter"
              class="input rounded-lg px-3 py-1.5 font-mono text-xs"
              :placeholder="t('admin.ops.errorDetails.clientRequestIdPlaceholder')"
            />
          </div>

          <div class="col-span-2 md:col-span-2">
            <input
              v-model="upstreamRequestId"
              type="text"
              data-testid="ops-errors-upstream-request-id-filter"
              class="input rounded-lg px-3 py-1.5 font-mono text-xs"
              :placeholder="t('admin.ops.errorDetails.upstreamRequestIdPlaceholder')"
            />
          </div>

          <div class="compact-select">
            <Select :model-value="statusCode" :options="statusCodeSelectOptions" @update:model-value="statusCode = $event as any" />
          </div>

          <div class="compact-select">
            <Select :model-value="phase" :options="phaseSelectOptions" @update:model-value="phase = String($event ?? '')" />
          </div>

          <div class="compact-select">
            <Select :model-value="errorOwner" :options="ownerSelectOptions" @update:model-value="errorOwner = String($event ?? '')" />
          </div>

          <div class="flex items-center gap-2">
            <div class="min-w-0 flex-1 compact-select">
              <Select :model-value="viewMode" :options="viewModeSelectOptions" @update:model-value="viewMode = $event as any" />
            </div>
            <button type="button" class="btn btn-secondary btn-sm shrink-0 min-h-11 sm:min-h-0" @click="() => resetFilters(false)">
              {{ t('common.reset') }}
            </button>
          </div>
        </div>
      </div>

      <!-- Body -->
      <div class="flex min-h-0 flex-1 flex-col">
        <div class="mb-2 flex-shrink-0 text-xs tabular-nums text-muted">
          {{ t('admin.ops.errorDetails.total') }} {{ total }}
        </div>

          <OpsErrorLogTable
            class="min-h-0 flex-1"
            summary-first
            :rows="rows"
            :total="total"
            :loading="loading"
            :page="page"
            :page-size="pageSize"
            @openErrorDetail="emit('openErrorDetail', $event)"
            @sort="onSort"

            @update:page="page = $event"
            @update:pageSize="pageSize = $event"
          />

      </div>
    </div>
  </BaseDialog>
</template>

<style>
@reference "../../../../style.css";
.compact-select .select-trigger {
  @apply py-1.5 px-3 text-xs rounded-lg;
}
</style>
