<template>
  <!-- No `table-pagination` hook class: old console skins restyle it and would hide Nuxt UI's look. -->
  <div class="flex items-center justify-between gap-3 border-t border-default px-4 py-3 sm:px-6" data-test="pagination">
    <div class="flex flex-1 items-center justify-between gap-2 sm:hidden">
      <!-- Mobile pagination -->
      <UButton
        color="neutral"
        variant="outline"
        icon="i-kubai-chevron-left"
        class="min-h-11 shrink-0"
        :label="t('pagination.previous')"
        :disabled="disabled || page <= 1"
        @click="goToPage(page - 1)"
      />
      <button
        type="button"
        class="flex min-h-11 min-w-0 flex-col items-center justify-center rounded-lg px-2 text-center transition-colors active:bg-elevated disabled:pointer-events-none disabled:opacity-50"
        data-test="pagination-mobile-sheet-trigger"
        :disabled="disabled"
        :aria-label="t('pagination.jumpTo')"
        @click="openMobileSheet"
      >
        <span class="inline-flex items-center gap-1 text-sm font-medium text-highlighted tabular-nums">
          <span>{{ t('pagination.pageOf', { page, total: Math.max(1, totalPages) }) }}</span>
          <UIcon
            v-if="showPageSizeSelector || showJump || totalPages > 1"
            name="i-kubai-chevron-down"
            class="size-3.5 text-dimmed"
            aria-hidden="true"
          />
        </span>
        <span class="text-xs text-muted tabular-nums" data-test="pagination-mobile-total">
          {{ total }} {{ t('pagination.results') }}
        </span>
      </button>
      <UButton
        color="neutral"
        variant="outline"
        trailing-icon="i-kubai-chevron-right"
        class="min-h-11 shrink-0"
        :label="t('pagination.next')"
        :disabled="disabled || page >= totalPages"
        @click="goToPage(page + 1)"
      />

      <UDrawer
        v-model:open="mobileSheetOpen"
        :title="t('pagination.pageOf', { page, total: Math.max(1, totalPages) })"
        :description="`${total} ${t('pagination.results')}`"
        :ui="{
          overlay: 'z-[70]',
          content: 'z-[70]',
          body: 'space-y-4 px-4 pb-[max(1rem,env(safe-area-inset-bottom))] pt-2'
        }"
      >
        <template #close="{ ui }">
          <UButton
            icon="i-kubai-x"
            color="neutral"
            variant="ghost"
            :aria-label="t('common.close')"
            data-slot="close"
            :class="ui.close()"
          />
        </template>
        <template #body>
          <div class="space-y-4" data-test="pagination-mobile-sheet">
            <div v-if="showJump || totalPages > 1" class="space-y-2">
              <label class="block text-xs font-medium text-muted">{{ t('pagination.jumpTo') }}</label>
              <div class="flex items-center gap-2">
                <UInput
                  :model-value="mobileJumpPage"
                  type="number"
                  min="1"
                  :max="Math.max(1, totalPages)"
                  color="neutral"
                  class="flex-1"
                  :ui="{ base: 'min-h-11 text-base tabular-nums' }"
                  :placeholder="t('pagination.jumpPlaceholder')"
                  data-test="pagination-mobile-jump-input"
                  @update:model-value="mobileJumpPage = String($event ?? '')"
                  @keyup.enter="submitMobileJump"
                />
                <UButton
                  color="primary"
                  variant="solid"
                  class="min-h-11 shrink-0 px-4"
                  :label="t('pagination.jumpAction')"
                  data-test="pagination-mobile-jump-submit"
                  @click="submitMobileJump"
                />
              </div>
            </div>

            <div v-if="showPageSizeSelector" class="space-y-2">
              <span class="block text-xs font-medium text-muted">{{ t('pagination.perPage') }}</span>
              <div class="grid grid-cols-3 gap-2">
                <UButton
                  v-for="opt in pageSizeSelectOptions"
                  :key="opt.value"
                  :color="opt.value === pageSize ? 'primary' : 'neutral'"
                  :variant="opt.value === pageSize ? 'solid' : 'outline'"
                  class="min-h-11 justify-center tabular-nums"
                  :label="opt.label"
                  :data-test="`pagination-mobile-size-${opt.value}`"
                  @click="selectMobilePageSize(opt.value)"
                />
              </div>
            </div>
          </div>
        </template>
      </UDrawer>
    </div>

    <div class="hidden sm:flex sm:flex-1 sm:items-center sm:justify-between sm:gap-3">
      <!-- Desktop pagination info -->
      <div class="flex items-center gap-4">
        <p class="text-sm text-muted tabular-nums">
          {{ t('pagination.showing') }}
          <span class="font-medium text-highlighted">{{ fromItem }}</span>
          {{ t('pagination.to') }}
          <span class="font-medium text-highlighted">{{ toItem }}</span>
          {{ t('pagination.of') }}
          <span class="font-medium text-highlighted">{{ total }}</span>
          {{ t('pagination.results') }}
        </p>

        <!-- Page size selector -->
        <div v-if="showPageSizeSelector" class="flex items-center gap-2">
          <span class="text-sm text-muted">{{ t('pagination.perPage') }}:</span>
          <div class="page-size-select w-20">
            <Select
              :model-value="pageSize"
              :options="pageSizeSelectOptions"
              @update:model-value="handlePageSizeChange"
            />
          </div>
        </div>

        <div v-if="showJump" class="flex items-center gap-2">
          <span class="text-sm text-muted">{{ t('pagination.jumpTo') }}</span>
          <UInput
            :model-value="jumpPage"
            type="number"
            min="1"
            :max="totalPages"
            color="neutral"
            class="w-20"
            :placeholder="t('pagination.jumpPlaceholder')"
            @update:model-value="jumpPage = String($event ?? '')"
            @keyup.enter="submitJump"
          />
          <UButton
            color="neutral"
            variant="ghost"
            size="sm"
            :label="t('pagination.jumpAction')"
            data-test="pagination-jump"
            @click="submitJump"
          />
        </div>
      </div>

      <!-- Desktop pagination buttons -->
      <UPagination
        class="pagination-desktop"
        :page="page"
        :total="total"
        :items-per-page="pageSize"
        :disabled="disabled"
        :sibling-count="1"
        show-edges
        :show-controls="false"
        :aria-label="t('pagination.page')"
        @update:page="goToPage"
      >
        <template #prev>
          <UButton
            color="neutral"
            variant="outline"
            icon="i-kubai-chevron-left"
            square
            :aria-label="t('pagination.previous')"
          />
        </template>
        <template #item="{ item }">
          <UButton
            :color="pageOf(item) === page ? 'primary' : 'neutral'"
            :variant="pageOf(item) === page ? 'solid' : 'outline'"
            :label="String(pageOf(item))"
            :aria-label="t('pagination.goToPage', { page: pageOf(item) })"
            class="min-w-8 justify-center tabular-nums"
          />
        </template>
        <template #ellipsis>
          <span class="inline-flex min-w-8 items-center justify-center text-sm text-muted" aria-hidden="true">...</span>
        </template>
        <template #next>
          <UButton
            color="neutral"
            variant="outline"
            icon="i-kubai-chevron-right"
            square
            :aria-label="t('pagination.next')"
          />
        </template>
      </UPagination>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import Select from './Select.vue'
import { getConfiguredTablePageSizeOptions, normalizeTablePageSize } from '@/utils/tablePreferences'
import { setPersistedPageSize } from '@/composables/usePersistedPageSize'

const { t } = useI18n()

interface Props {
  total: number
  page: number
  pageSize: number
  pageSizeOptions?: number[]
  showPageSizeSelector?: boolean
  showJump?: boolean
  disabled?: boolean
}

interface Emits {
  (e: 'update:page', page: number): void
  (e: 'update:pageSize', pageSize: number): void
}

const props = withDefaults(defineProps<Props>(), {
  pageSizeOptions: () => getConfiguredTablePageSizeOptions(),
  showPageSizeSelector: true,
  showJump: false,
  disabled: false
})

const emit = defineEmits<Emits>()

const totalPages = computed(() => Math.ceil(props.total / props.pageSize))

const fromItem = computed(() => {
  if (props.total === 0) return 0
  return (props.page - 1) * props.pageSize + 1
})

const toItem = computed(() => {
  const to = props.page * props.pageSize
  return to > props.total ? props.total : to
})

const pageSizeSelectOptions = computed(() => {
  const baseOptions =
    props.pageSizeOptions && props.pageSizeOptions.length > 0
      ? props.pageSizeOptions
      : getConfiguredTablePageSizeOptions()
  const maxAllowed = Math.max(...baseOptions)
  const currentSize = normalizeTablePageSize(props.pageSize)
  const options = Array.from(
    new Set(
      currentSize <= maxAllowed ? [...baseOptions, currentSize] : [...baseOptions]
    )
  ).sort((a, b) => a - b)

  return options.map((size) => ({
    value: size,
    label: String(size)
  }))
})

const jumpPage = ref('')
const mobileSheetOpen = ref(false)
const mobileJumpPage = ref('')

const openMobileSheet = () => {
  if (props.disabled) return
  if (!props.showPageSizeSelector && !props.showJump && totalPages.value <= 1) return
  mobileJumpPage.value = String(props.page)
  mobileSheetOpen.value = true
}

const submitMobileJump = () => {
  const value = String(mobileJumpPage.value).trim()
  if (!value) return
  const pageNum = Number.parseInt(value, 10)
  if (Number.isNaN(pageNum)) return
  const nextPage = Math.min(Math.max(pageNum, 1), Math.max(1, totalPages.value))
  mobileSheetOpen.value = false
  goToPage(nextPage)
}

const selectMobilePageSize = (size: number) => {
  handlePageSizeChange(size)
  mobileSheetOpen.value = false
}

// UPagination only renders the item slot for page entries; the slot type also covers ellipses.
const pageOf = (item: { type: string; value?: number }) => (item.type === 'page' ? item.value ?? 0 : 0)

const goToPage = (newPage: number) => {
  if (props.disabled) return
  if (newPage >= 1 && newPage <= totalPages.value && newPage !== props.page) {
    emit('update:page', newPage)
  }
}

const handlePageSizeChange = (value: string | number | boolean | null) => {
  if (value === null || typeof value === 'boolean') return
  const newPageSize = normalizeTablePageSize(typeof value === 'string' ? parseInt(value, 10) : value)
  setPersistedPageSize(newPageSize)
  emit('update:pageSize', newPageSize)
}

const submitJump = () => {
  const value = String(jumpPage.value).trim()
  if (!value) return
  const pageNum = Number.parseInt(value, 10)
  if (Number.isNaN(pageNum)) return
  const nextPage = Math.min(Math.max(pageNum, 1), totalPages.value)
  jumpPage.value = ''
  goToPage(nextPage)
}
</script>

<style scoped>
@reference "../../style.css";
.page-size-select :deep(.select-menu-trigger) {
  @apply min-h-8 px-3 py-1.5 text-sm;
}

@media (pointer: coarse) {
  .pagination-desktop :deep(button) {
    min-height: 2.75rem;
    min-width: 2.75rem;
  }
}
</style>
