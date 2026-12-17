<template>
  <BaseDialog
    :show="show"
    :title="t('subsiteAdmin.pricing.toggleHistory.modalTitle')"
    width="normal"
    @close="handleClose"
  >
    <div class="space-y-3.5" data-testid="subsite-toggle-history-modal">
      <p class="text-xs leading-5 text-muted">
        {{ t('subsiteAdmin.pricing.toggleHistory.modalHint') }}
      </p>

      <div class="flex flex-col gap-2.5 sm:flex-row sm:items-center sm:justify-between">
        <div
          class="flex flex-wrap items-center gap-1.5"
          role="group"
          :aria-label="t('subsiteAdmin.pricing.toggleHistory.modalTitle')"
          data-testid="toggle-history-filters"
        >
          <button
            v-for="opt in filterOptions"
            :key="opt.value || 'all'"
            type="button"
            class="inline-flex cursor-pointer items-center gap-1.5 rounded-full border px-2.5 py-1 text-xs font-medium whitespace-nowrap transition-colors"
            :class="
              actionFilter === opt.value
                ? 'border-primary/40 bg-primary/10 text-primary dark:bg-primary/15'
                : 'border-default bg-default text-muted hover:border-accented hover:bg-elevated/60 hover:text-highlighted'
            "
            :aria-pressed="actionFilter === opt.value"
            :data-testid="`toggle-history-filter-${opt.value || 'all'}`"
            @click="setActionFilter(opt.value)"
          >
            <span>{{ opt.label }}</span>
          </button>
        </div>

        <UInput
          v-model="searchInput"
          size="sm"
          icon="i-lucide-search"
          class="w-full sm:w-60"
          :placeholder="t('subsiteAdmin.pricing.toggleHistory.searchPlaceholder')"
          data-testid="toggle-history-search"
        >
          <template v-if="searchInput" #trailing>
            <button
              type="button"
              class="inline-flex items-center text-muted hover:text-highlighted cursor-pointer"
              :aria-label="t('subsiteAdmin.pricing.toggleHistory.clearSearch')"
              data-testid="toggle-history-search-clear"
              @click="searchInput = ''"
            >
              <UIcon name="i-lucide-x" class="h-3.5 w-3.5" />
            </button>
          </template>
        </UInput>
      </div>

      <div
        v-if="loading"
        class="flex min-h-[180px] items-center justify-center rounded-xl border border-default bg-elevated/30"
        data-testid="toggle-history-loading"
      >
        <LoadingSpinner />
      </div>

      <div
        v-else-if="loadError"
        class="space-y-3 rounded-xl border border-error/30 bg-error/5 px-4 py-6 text-center"
        data-testid="toggle-history-error"
      >
        <p class="text-sm text-error">{{ loadError }}</p>
        <UButton
          type="button"
          size="sm"
          color="neutral"
          variant="outline"
          icon="i-lucide-refresh-cw"
          :label="t('subsiteAdmin.pricing.toggleHistory.retry')"
          data-testid="toggle-history-retry"
          @click="() => loadHistory()"
        />
      </div>

      <EmptyState
        v-else-if="items.length === 0"
        icon="i-lucide-history"
        :title="hasActiveFilter ? t('subsiteAdmin.pricing.toggleHistory.emptyFiltered') : t('subsiteAdmin.pricing.toggleHistory.empty')"
        data-testid="toggle-history-empty"
      />

      <div
        v-else
        class="max-h-[52vh] overflow-y-auto rounded-xl border border-default bg-default"
        data-testid="toggle-history-list"
      >
        <div class="divide-y divide-default">
          <div
            v-for="item in items"
            :key="item.id"
            class="flex flex-col gap-1.5 px-3 py-2.5 sm:flex-row sm:items-center sm:justify-between"
            :data-testid="`toggle-history-row-${item.id}`"
          >
            <div class="min-w-0">
              <div class="flex flex-wrap items-center gap-1.5">
                <span class="wrap-anywhere text-sm font-medium text-highlighted">{{ groupLabel(item) }}</span>
                <span class="font-mono text-[11px] tabular-nums text-dimmed">#{{ item.group_id }}</span>
              </div>
            </div>
            <div class="flex shrink-0 items-center gap-2">
              <UBadge
                :color="item.new_enabled ? 'success' : 'neutral'"
                variant="subtle"
                size="xs"
                :data-testid="`toggle-history-action-${item.id}`"
              >
                {{ item.new_enabled ? t('subsiteAdmin.pricing.toggleHistory.actions.listed') : t('subsiteAdmin.pricing.toggleHistory.actions.unlisted') }}
              </UBadge>
              <span class="text-xs tabular-nums text-muted">{{ formatSubsiteDateTime(item.changed_at) }}</span>
            </div>
          </div>
        </div>
      </div>

      <Pagination
        v-if="total > 0"
        :page="page"
        :total="total"
        :page-size="pageSize"
        @update:page="handlePageChange"
        @update:pageSize="handlePageSizeChange"
      />
    </div>

    <template #footer>
      <div class="flex justify-end">
        <UButton
          type="button"
          color="neutral"
          variant="subtle"
          :label="t('common.close')"
          data-testid="toggle-history-close-btn"
          @click="handleClose"
        />
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
import Pagination from '@/components/common/Pagination.vue'
import {
  subsiteAdminAPI,
  type SubsiteGroupToggleHistoryAction,
  type SubsiteGroupToggleHistoryEntry,
} from '@/api/subsiteAdmin'
import { extractSubsiteErrorMessage, formatSubsiteDateTime } from '@/utils/subsiteFormat'

const props = defineProps<{
  show: boolean
}>()

const emit = defineEmits<{
  (e: 'close'): void
}>()

const { t } = useI18n()

const loading = ref(false)
const loadError = ref('')
const items = ref<SubsiteGroupToggleHistoryEntry[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = ref(20)
const actionFilter = ref<'' | SubsiteGroupToggleHistoryAction>('')
const searchInput = ref('')
let loadSeq = 0
let searchTimer: ReturnType<typeof setTimeout> | null = null

const filterOptions = computed<Array<{ value: '' | SubsiteGroupToggleHistoryAction; label: string }>>(() => [
  { value: '', label: t('subsiteAdmin.pricing.toggleHistory.filters.all') },
  { value: 'listed', label: t('subsiteAdmin.pricing.toggleHistory.filters.listed') },
  { value: 'unlisted', label: t('subsiteAdmin.pricing.toggleHistory.filters.unlisted') },
])

const hasActiveFilter = computed(() => Boolean(actionFilter.value || searchInput.value.trim()))

function groupLabel(item: SubsiteGroupToggleHistoryEntry): string {
  const label = (item.display_name || item.group_name || '').trim()
  return label || t('subsiteAdmin.pricing.toggleHistory.noGroup')
}

function clearSearchTimer() {
  if (searchTimer) {
    clearTimeout(searchTimer)
    searchTimer = null
  }
}

async function loadHistory() {
  const seq = ++loadSeq
  loading.value = true
  loadError.value = ''
  try {
    const res = await subsiteAdminAPI.listGroupToggleHistory({
      page: page.value,
      page_size: pageSize.value,
      action: actionFilter.value || undefined,
      search: searchInput.value.trim() || undefined,
    })
    if (seq !== loadSeq) return
    items.value = Array.isArray(res.items) ? res.items : []
    total.value = Number(res.total ?? items.value.length)
  } catch (error) {
    if (seq !== loadSeq) return
    items.value = []
    total.value = 0
    loadError.value = extractSubsiteErrorMessage(
      error,
      t('subsiteAdmin.pricing.toggleHistory.loadError'),
      t,
    )
  } finally {
    if (seq === loadSeq) {
      loading.value = false
    }
  }
}

function scheduleReload() {
  if (!props.show) return
  clearSearchTimer()
  searchTimer = setTimeout(() => {
    searchTimer = null
    page.value = 1
    void loadHistory()
  }, 250)
}

function setActionFilter(value: '' | SubsiteGroupToggleHistoryAction) {
  if (actionFilter.value === value) return
  actionFilter.value = value
  clearSearchTimer()
  page.value = 1
  void loadHistory()
}

function handlePageChange(nextPage: number) {
  page.value = nextPage
  void loadHistory()
}

function handlePageSizeChange(nextPageSize: number) {
  pageSize.value = nextPageSize
  page.value = 1
  void loadHistory()
}

function handleClose() {
  emit('close')
}

watch(
  () => searchInput.value,
  () => {
    if (!props.show) return
    scheduleReload()
  },
)

watch(
  () => props.show,
  (visible) => {
    if (visible) {
      void loadHistory()
    } else {
      loadSeq += 1
      clearSearchTimer()
      loading.value = false
      loadError.value = ''
    }
  },
  { immediate: true },
)

onBeforeUnmount(() => {
  loadSeq += 1
  clearSearchTimer()
})
</script>
