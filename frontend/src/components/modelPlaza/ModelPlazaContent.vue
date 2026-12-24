<template>
  <div class="model-plaza-content space-y-5">
    <UserPageHeader v-if="!embedded" flush :title="t('modelPlaza.title')" :description="t('modelPlaza.description')" />

    <!-- 全局价格说明(管理员配置,Markdown) -->
    <div
      v-if="descriptionHtml"
      class="plaza-description px-1 py-3 text-sm"
      v-html="descriptionHtml"
    ></div>

    <!-- 未登录提示 -->
    <p
      v-if="!isAuthenticated"
      class="plaza-hint"
    >
      <Icon name="infoCircle" size="xs" class="h-3.5 w-3.5" />
      {{ t('modelPlaza.anonymousHint') }}
    </p>

    <!-- 加载/错误/空 -->
    <div
      v-if="loading"
      class="space-y-4"
      role="status"
      :aria-label="t('common.loading')"
      data-testid="plaza-loading-skeleton"
    >
      <div class="grid grid-cols-1 gap-2 sm:grid-cols-[1fr_180px_130px]">
        <div class="h-10 animate-pulse rounded-xl bg-elevated/70 motion-reduce:animate-none" />
        <div class="h-10 animate-pulse rounded-xl bg-elevated/70 motion-reduce:animate-none" />
        <div class="h-10 animate-pulse rounded-xl bg-elevated/70 motion-reduce:animate-none" />
      </div>
      <div class="flex gap-2">
        <div v-for="i in 4" :key="`tab-sk-${i}`" class="h-8 w-20 animate-pulse rounded-lg bg-elevated/60 motion-reduce:animate-none" />
      </div>
      <div v-for="i in 2" :key="`card-sk-${i}`" class="space-y-3 rounded-xl border border-default bg-default p-4">
        <div class="flex items-center justify-between gap-3">
          <div class="h-5 w-40 animate-pulse rounded bg-elevated/70 motion-reduce:animate-none" />
          <div class="h-5 w-16 animate-pulse rounded bg-elevated/60 motion-reduce:animate-none" />
        </div>
        <div class="space-y-2">
          <div v-for="r in 3" :key="`row-sk-${i}-${r}`" class="h-11 animate-pulse rounded-lg bg-elevated/50 motion-reduce:animate-none" />
        </div>
      </div>
    </div>
    <div
      v-else-if="error"
      role="alert"
      class="plaza-status plaza-status-error flex flex-col items-center gap-3 rounded-lg"
      data-testid="plaza-load-error"
    >
      <p>{{ t('modelPlaza.loadFailed') }}</p>
      <UButton
        type="button"
        color="neutral"
        variant="outline"
        icon="i-kubai-rotate-cw"
        class="max-sm:min-h-11"
        data-testid="plaza-retry-btn"
        @click="handleRetry"
      >
        {{ t('common.retry') }}
      </UButton>
    </div>
    <template v-else>
      <!-- 筛选区:平台 → 分组 → 倍率 -->
      <PlazaFilterBar
        :platforms="platforms"
        :groups="groupOptions"
        :rates="rates"
        :platform="selectedPlatform"
        :group-id="selectedGroupId"
        :rate="selectedRate"
        :search="searchQuery"
        @update:platform="selectedPlatform = $event"
        @update:group-id="selectedGroupId = $event"
        @update:rate="selectedRate = $event"
        @update:search="searchQuery = $event"
        @reset="resetFilters"
      />

      <!-- 分组分节的模型清单(默认按生效倍率升序) -->
      <div v-if="filteredGroups.length > 0" class="space-y-5">
        <PlazaGroupSection v-for="g in filteredGroups" :key="g.id" :group="g" />
      </div>
      <div
        v-else
        class="plaza-status flex flex-col items-center gap-3 rounded-lg"
        data-testid="plaza-empty-state"
      >
        <p>{{ hasActiveFilters ? t('modelPlaza.noSearchResult') : t('modelPlaza.empty') }}</p>
        <UButton
          v-if="hasActiveFilters"
          type="button"
          color="neutral"
          variant="outline"
          icon="i-kubai-rotate-ccw"
          class="max-sm:min-h-11"
          data-testid="plaza-clear-filters-btn"
          @click="resetFilters"
        >
          {{ t('modelPlaza.filters.clearFilters') }}
        </UButton>
      </div>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, getCurrentInstance, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { marked } from 'marked'
import { sanitizeMarkdownHtml } from '@/utils/sanitize'
import Icon from '@/components/icons/Icon.vue'
import UserPageHeader from '@/components/user/UserPageHeader.vue'
import PlazaFilterBar from './PlazaFilterBar.vue'
import PlazaGroupSection from './PlazaGroupSection.vue'
import type { ModelPlazaGroup, ModelPlazaResponse } from '@/api/modelPlaza'
import { matchesDeepSeekToolQuery } from '@/utils/deepseekTools'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'

const props = defineProps<{
  response: ModelPlazaResponse | null
  loading: boolean
  error?: boolean
  /** 后台内嵌形态(AppLayout 内):隐藏页头。 */
  embedded?: boolean
}>()

const emit = defineEmits<{
  retry: []
}>()

const { t } = useI18n()
const instance = getCurrentInstance()
const appStore = useAppStore()
const authStore = useAuthStore()
const isAuthenticated = computed(() => authStore.isAuthenticated)

const selectedPlatform = ref<string>('all')
const selectedGroupId = ref<number | 'all'>('all')
const selectedRate = ref<number | 'all'>('all')
const searchQuery = ref('')
const debouncedSearchQuery = ref('')

const SEARCH_DEBOUNCE_MS = 120
let searchDebounceTimer: ReturnType<typeof setTimeout> | null = null

function clearSearchDebounceTimer() {
  if (searchDebounceTimer !== null) {
    clearTimeout(searchDebounceTimer)
    searchDebounceTimer = null
  }
}

watch(searchQuery, (value) => {
  clearSearchDebounceTimer()
  if (value.trim() === '') {
    debouncedSearchQuery.value = ''
    return
  }
  searchDebounceTimer = setTimeout(() => {
    searchDebounceTimer = null
    debouncedSearchQuery.value = value
  }, SEARCH_DEBOUNCE_MS)
})

onBeforeUnmount(clearSearchDebounceTimer)

const hasActiveFilters = computed(
  () =>
    searchQuery.value.trim() !== '' ||
    selectedPlatform.value !== 'all' ||
    selectedGroupId.value !== 'all' ||
    selectedRate.value !== 'all'
)

function resetFilters() {
  clearSearchDebounceTimer()
  selectedPlatform.value = 'all'
  selectedGroupId.value = 'all'
  selectedRate.value = 'all'
  searchQuery.value = ''
  debouncedSearchQuery.value = ''
}

function handleRetry() {
  emit('retry')
  if (!instance?.vnode.props?.onRetry && typeof window !== 'undefined') {
    window.location.reload()
  }
}

const descriptionHtml = computed(() => {
  const md = props.response?.description?.trim()
  if (!md) return ''
  return sanitizeMarkdownHtml(
    marked.parse(md) as string,
    props.response?.custom_description ||
    props.response?.description_is_subsite ||
    appStore.isSubsite ||
    authStore.isSubsiteUser
      ? { forbidExternalImages: true }
      : undefined
  )
})

/** 生效倍率 = 用户专属倍率 ?? 分组默认倍率。 */
function effectiveRate(g: ModelPlazaGroup): number {
  return g.user_rate_multiplier ?? g.rate_multiplier
}

const platforms = computed(() =>
  [...new Set((props.response?.groups ?? []).map((g) => g.platform).filter(Boolean))].sort()
)

const groupOptions = computed(() =>
  (props.response?.groups ?? []).map((g) => ({
    id: g.id,
    name: g.name,
    platform: g.platform,
    rate: effectiveRate(g)
  }))
)

/** 全量生效倍率;当前组合下不可用的项由 FilterBar 置灰而非隐藏。 */
const rates = computed(() =>
  [...new Set((props.response?.groups ?? []).map(effectiveRate))].sort((a, b) => a - b)
)

/** 数据刷新后选中的倍率可能不复存在,重置为全部。 */
watch(rates, (list) => {
  if (selectedRate.value !== 'all' && !list.includes(selectedRate.value)) {
    selectedRate.value = 'all'
  }
})

const filteredGroups = computed(() => {
  let groups = props.response?.groups ?? []
  if (selectedPlatform.value !== 'all') {
    groups = groups.filter((g) => g.platform === selectedPlatform.value)
  }
  if (selectedGroupId.value !== 'all') {
    groups = groups.filter((g) => g.id === selectedGroupId.value)
  }
  if (selectedRate.value !== 'all') {
    groups = groups.filter((g) => effectiveRate(g) === selectedRate.value)
  }
  // 模型名搜索:分组内只留命中的模型,整组无命中则隐藏该分组。
  const q = debouncedSearchQuery.value.trim().toLowerCase()
  if (q) {
    groups = groups
      .map((g) => ({
        ...g,
        models: g.models.filter(
          (m) => m.name.toLowerCase().includes(q) || matchesDeepSeekToolQuery(m.name, q)
        )
      }))
      .filter((g) => g.models.length > 0)
  }
  // 若服务端下发了显式 sort_order（自定义分组排序），优先按 sort_order 升序；
  // 否则按生效倍率升序（专属倍率会改变生效值，不能只依赖后端默认倍率排序）。
  return [...groups].sort((a, b) => {
    const sortA = typeof a.sort_order === 'number' && Number.isFinite(a.sort_order) ? a.sort_order : null
    const sortB = typeof b.sort_order === 'number' && Number.isFinite(b.sort_order) ? b.sort_order : null
    if (sortA !== null && sortB !== null && sortA !== sortB) {
      return sortA - sortB
    }
    return effectiveRate(a) - effectiveRate(b) || a.name.localeCompare(b.name)
  })
})
</script>

<style scoped>
@reference "../../style.css";
.model-plaza-content {
  min-width: 0;
  color: var(--signal-text, #1c1c1e);
}

.model-plaza-content :deep(.plaza-group) {
  content-visibility: auto;
  contain-intrinsic-size: auto 320px;
}

.plaza-hint {
  margin-top: 6px;
  color: var(--signal-muted, #63636c);
  font-size: 13px;
}

.plaza-hint {
  display: flex;
  align-items: center;
  gap: 6px;
}

.plaza-status {
  padding: 32px 20px;
  border: 1px dashed var(--signal-line, #dedee4);
  color: var(--signal-muted, #63636c);
  text-align: center;
  font-size: 14px;
}

.plaza-status-error {
  border-style: solid;
  border-color: #eb4d3d55;
  background: #eb4d3d0f;
  color: #c4291c;
}

.plaza-description {
  border-bottom: 1px solid var(--signal-line, #dedee4);
  line-height: 1.7;
  overflow-wrap: anywhere;
}

.plaza-description :deep(h1),
.plaza-description :deep(h2),
.plaza-description :deep(h3) {
  @apply mb-2 mt-3 font-semibold text-highlighted first:mt-0;
}

.plaza-description :deep(p) {
  @apply mb-2 text-default last:mb-0;
}

.plaza-description :deep(a) {
  @apply text-primary-600 underline underline-offset-4 hover:text-primary-700 dark:text-primary-300;
}

.plaza-description :deep(ul) {
  @apply mb-2 list-disc pl-5;
}

.plaza-description :deep(ol) {
  @apply mb-2 list-decimal pl-5;
}

.plaza-description :deep(li) {
  @apply mb-0.5 text-default;
}

.plaza-description :deep(code) {
  @apply rounded bg-muted px-1.5 py-0.5 font-mono text-xs;
}

.plaza-description :deep(blockquote) {
  @apply my-2 border-l-4 border-default pl-3 text-muted;
}
</style>

<style>
html.dark .model-plaza-content .plaza-status-error {
  border-color: rgb(252 165 165 / 0.35);
  background: rgb(252 165 165 / 0.08);
  color: #fca5a5;
}
</style>
