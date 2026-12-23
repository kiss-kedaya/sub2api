<template>
  <div class="plaza-filters">
    <div class="plaza-toolbar">
      <div class="plaza-search">
        <SearchInput
          :model-value="search"
          :placeholder="t('modelPlaza.filters.searchPlaceholder')"
          :aria-label="t('modelPlaza.filters.modelLabel')"
          :debounce-ms="0"
          control-size="lg"
          class="plaza-search-input-wrap"
          @update:model-value="$emit('update:search', $event)"
        />
      </div>
      <Select
        :model-value="groupId"
        :options="groupSelectOptions"
        :aria-label="t('modelPlaza.filters.groupLabel')"
        class="plaza-select"
        @update:model-value="onGroupChange"
      />
      <Select
        :model-value="rate"
        :options="rateSelectOptions"
        :aria-label="t('modelPlaza.filters.rateLabel')"
        class="plaza-select plaza-select-rate"
        @update:model-value="onRateChange"
      />
      <UButton
        v-if="hasActiveFilters"
        type="button"
        color="neutral"
        variant="outline"
        icon="i-lucide-rotate-ccw"
        class="plaza-reset-btn max-md:min-h-11"
        data-testid="plaza-reset-filters"
        @click="$emit('reset')"
      >
        {{ t('modelPlaza.filters.resetFilters') }}
      </UButton>
    </div>

    <div
      ref="segWrapRef"
      class="plaza-seg-wrap"
      :data-fade-start="segFadeStart ? 'true' : undefined"
      :data-fade-end="segFadeEnd ? 'true' : undefined"
      @scroll.passive="updateSegFade"
    >
      <div
        class="plaza-seg"
        role="radiogroup"
        :aria-label="t('modelPlaza.filters.platformLabel')"
      >
        <button
          v-for="p in platformChoices"
          :key="`platform-${p}`"
          type="button"
          role="radio"
          class="plaza-seg-item"
          :aria-checked="platform === p"
          :class="{ 'plaza-seg-item--relaxed': p !== 'all' && !platformMatchesCurrent(p) }"
          @click="onPlatformClick(p)"
        >
          <PlatformIcon v-if="p !== 'all'" :platform="p as GroupPlatform" size="xs" />
          {{ p === 'all' ? t('modelPlaza.filters.all') : p }}
        </button>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import PlatformIcon from '@/components/common/PlatformIcon.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import Select, { type SelectOption } from '@/components/common/Select.vue'
import { useAppStore } from '@/stores/app'
import type { GroupPlatform } from '@/types'

const props = defineProps<{
  /** 数据中出现的平台(去重排序后)。 */
  platforms: string[]
  /** 全量分组(含平台与生效倍率),点击冲突维度时自动放宽其他维为 all。 */
  groups: Array<{ id: number; name: string; platform: string; rate: number }>
  /** 全量生效倍率去重升序。 */
  rates: number[]
  platform: string
  groupId: number | 'all'
  rate: number | 'all'
  /** 模型名搜索词(纯前端过滤)。 */
  search: string
}>()

const emit = defineEmits<{
  'update:platform': [value: string]
  'update:groupId': [value: number | 'all']
  'update:rate': [value: number | 'all']
  'update:search': [value: string]
  reset: []
}>()

const { t } = useI18n()
function tryUseAppStore() {
  try {
    return useAppStore()
  } catch {
    return null
  }
}
const appStore = tryUseAppStore()

const segWrapRef = ref<HTMLElement | null>(null)
const segFadeStart = ref(false)
const segFadeEnd = ref(false)

function updateSegFade() {
  const el = segWrapRef.value
  if (!el) {
    segFadeStart.value = false
    segFadeEnd.value = false
    return
  }
  segFadeStart.value = el.scrollLeft > 2
  segFadeEnd.value = el.scrollLeft + el.clientWidth < el.scrollWidth - 2
}

onMounted(() => {
  void nextTick(updateSegFade)
  window.addEventListener('resize', updateSegFade)
})

onBeforeUnmount(() => {
  window.removeEventListener('resize', updateSegFade)
})

const platformChoices = computed(() => ['all', ...props.platforms])

watch(platformChoices, () => {
  void nextTick(updateSegFade)
})

const hasActiveFilters = computed(
  () =>
    props.platform !== 'all' ||
    props.groupId !== 'all' ||
    props.rate !== 'all' ||
    props.search.trim() !== ''
)

const groupSelectOptions = computed<SelectOption[]>(() => [
  { value: 'all', label: t('modelPlaza.filters.allGroups') },
  ...props.groups.map((g) => ({
    value: g.id,
    label: g.name
  }))
])

const rateSelectOptions = computed<SelectOption[]>(() => [
  { value: 'all', label: t('modelPlaza.filters.allRates') },
  ...props.rates.map((r) => ({
    value: r,
    label: `${r}x`
  }))
])

function platformMatchesCurrent(p: string): boolean {
  return props.groups.some(
    (g) =>
      g.platform === p &&
      (props.groupId === 'all' || g.id === props.groupId) &&
      (props.rate === 'all' || g.rate === props.rate)
  )
}

function notifyRelaxed() {
  appStore?.showInfo(t('modelPlaza.filters.autoRelaxedHint'))
}

function onPlatformClick(p: string) {
  emit('update:platform', p)
  if (p === 'all') return
  let relaxed = false
  if (props.groupId !== 'all') {
    const selectedGroup = props.groups.find((g) => g.id === props.groupId)
    if (selectedGroup && selectedGroup.platform !== p) {
      emit('update:groupId', 'all')
      relaxed = true
    }
  }
  if (props.rate !== 'all') {
    const hasMatchWithRate = props.groups.some((g) => g.platform === p && g.rate === props.rate)
    if (!hasMatchWithRate) {
      emit('update:rate', 'all')
      relaxed = true
    }
  }
  if (relaxed) notifyRelaxed()
}

function onGroupChange(value: string | number | boolean | null) {
  const nextGroupId = value === 'all' || value === null ? 'all' : Number(value)
  emit('update:groupId', nextGroupId)
  if (nextGroupId === 'all') return
  const target = props.groups.find((g) => g.id === nextGroupId)
  if (!target) return
  let relaxed = false
  if (props.platform !== 'all' && target.platform !== props.platform) {
    emit('update:platform', 'all')
    relaxed = true
  }
  if (props.rate !== 'all' && target.rate !== props.rate) {
    emit('update:rate', 'all')
    relaxed = true
  }
  if (relaxed) notifyRelaxed()
}

function onRateChange(value: string | number | boolean | null) {
  const nextRate = value === 'all' || value === null ? 'all' : Number(value)
  emit('update:rate', nextRate)
  if (nextRate === 'all') return
  let relaxed = false
  if (props.groupId !== 'all') {
    const selectedGroup = props.groups.find((g) => g.id === props.groupId)
    if (selectedGroup && selectedGroup.rate !== nextRate) {
      emit('update:groupId', 'all')
      relaxed = true
    }
  }
  if (props.platform !== 'all') {
    const hasMatchWithPlatform = props.groups.some(
      (g) => g.rate === nextRate && g.platform === props.platform
    )
    if (!hasMatchWithPlatform) {
      emit('update:platform', 'all')
      relaxed = true
    }
  }
  if (relaxed) notifyRelaxed()
}
</script>

<style scoped>
.plaza-filters {
  display: flex;
  flex-direction: column;
  gap: 10px;
  min-width: 0;
}

.plaza-toolbar {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  align-items: stretch;
}

.plaza-search {
  flex: 1 1 220px;
  min-width: 0;
}

.plaza-select {
  flex: 0 1 200px;
  min-width: 156px;
}

.plaza-select-rate {
  flex: 0 1 140px;
  min-width: 112px;
}

.plaza-reset-btn {
  flex: 0 0 auto;
  justify-content: center;
}

.plaza-seg-wrap {
  min-width: 0;
  overflow-x: auto;
  scrollbar-width: none;
  -webkit-overflow-scrolling: touch;
}

.plaza-seg-wrap::-webkit-scrollbar {
  display: none;
}

.plaza-seg-wrap[data-fade-start='true']:not([data-fade-end='true']) {
  mask-image: linear-gradient(to right, transparent, #000 24px);
  -webkit-mask-image: linear-gradient(to right, transparent, #000 24px);
}

.plaza-seg-wrap[data-fade-end='true']:not([data-fade-start='true']) {
  mask-image: linear-gradient(to right, #000 calc(100% - 24px), transparent);
  -webkit-mask-image: linear-gradient(to right, #000 calc(100% - 24px), transparent);
}

.plaza-seg-wrap[data-fade-start='true'][data-fade-end='true'] {
  mask-image: linear-gradient(to right, transparent, #000 24px, #000 calc(100% - 24px), transparent);
  -webkit-mask-image: linear-gradient(to right, transparent, #000 24px, #000 calc(100% - 24px), transparent);
}

.plaza-seg {
  display: inline-flex;
  min-height: 36px;
  padding: 2px 0;
  border-bottom: 1px solid var(--signal-line, #dde2e4);
  gap: 6px;
}

.plaza-seg-item {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-height: 32px;
  padding: 0 12px;
  border: 0;
  border-bottom: 2px solid transparent;
  border-radius: 0;
  background: transparent;
  color: var(--signal-muted, #63636c);
  font-size: 13px;
  line-height: 18px;
  white-space: nowrap;
  cursor: pointer;
}

.plaza-seg-item--relaxed {
  opacity: 0.72;
}

.plaza-seg-item[aria-checked='true'] {
  border-bottom-color: var(--signal-accent, #2f2a2c);
  color: var(--signal-text, #2f2a2c);
  opacity: 1;
}

@media (max-width: 767px) {
  .plaza-toolbar {
    display: grid;
    grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
  }

  .plaza-search,
  .plaza-reset-btn {
    grid-column: 1 / -1;
  }

  .plaza-search :deep(input) {
    min-height: 44px;
  }

  .plaza-select,
  .plaza-select-rate {
    min-width: 0;
  }

  .plaza-seg-item {
    min-height: 44px;
  }
}
</style>
