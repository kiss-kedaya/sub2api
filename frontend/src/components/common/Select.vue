<template>
  <div class="relative">
    <USelectMenu
      v-if="!isMobileSheet"
      :id="id"
      :model-value="(props.multiple ? selectedKeys : selectedKey) as any"
      :items="menuItems"
      :multiple="props.multiple"
      value-key="value"
      label-key="label"
      :search-input="searchInputProps"
      ignore-filter
      :reset-model-value-on-clear="false"
      :clear="clearProps as any"
      :disabled="disabled"
      :color="error ? 'error' : 'neutral'"
      :highlight="error"
      :size="size === 'sm' ? 'sm' : 'md'"
      :content="contentProps"
      :ui="menuUi"
      :aria-label="ariaLabel ?? 'Select option'"
      :aria-describedby="ariaDescribedby"
      v-model:search-term="searchTerm"
      @update:model-value="onPick"
      @update:open="onOpenChange"
      @clear="clearSelection"
    >
      <span
        v-if="!props.multiple"
        :class="[
          'select-value',
          hasSelectedLeadingIcon && !$slots.selected ? 'flex min-w-0 items-center gap-2' : 'truncate',
          !hasDisplayValue && 'text-dimmed'
        ]"
      >
        <slot name="selected" :option="selectedOption">
          <PlatformIcon
            v-if="selectedPlatformIcon"
            :platform="selectedPlatformIcon"
            size="sm"
            class="select-value-icon"
            aria-hidden="true"
          />
          <UIcon
            v-else-if="selectedIcon"
            :name="selectedIcon"
            :class="['select-value-icon size-4 shrink-0', selectedIconClass || 'text-muted']"
            aria-hidden="true"
          />
          <span v-if="hasSelectedLeadingIcon" class="truncate">{{ selectedLabel }}</span>
          <template v-else>{{ selectedLabel }}</template>
        </slot>
      </span>
      <span v-else class="select-value flex min-w-0 flex-wrap items-center gap-1">
        <template v-if="selectedOptions.length > 0">
          <UBadge
            v-for="opt in selectedOptions.slice(0, maxTriggerBadges)"
            :key="keyOf(getOptionValue(opt))"
            color="neutral"
            variant="subtle"
            size="sm"
            :icon="getOptionIcon(opt) || undefined"
            :label="getOptionLabel(opt)"
            class="max-w-full truncate"
          />
          <UBadge
            v-if="selectedOptions.length > maxTriggerBadges"
            color="neutral"
            variant="subtle"
            size="sm"
            :label="`+${selectedOptions.length - maxTriggerBadges}`"
          />
        </template>
        <span v-else class="truncate text-dimmed">{{ placeholderText }}</span>
      </span>

      <template v-if="menuTitle" #content-top>
        <div class="select-popover-head flex items-center justify-between gap-3 px-2.5 pb-1 pt-2">
          <span class="text-xs font-semibold text-highlighted">{{ menuTitle }}</span>
          <span class="select-popover-count text-xs text-dimmed">{{ selectableCount }}</span>
        </div>
      </template>

      <template v-if="$slots.option" #item="{ item }">
        <slot name="option" :option="optionOf(item)" :selected="isSelected(optionOf(item))"></slot>
      </template>

      <template v-if="familyKey || hasCreatableItem || hasOptionIcon" #item-leading="{ item }">
        <UIcon v-if="isCreatable(item)" name="i-kubai-search" class="size-4 shrink-0 text-dimmed" />
        <PlatformIcon
          v-else-if="getOptionPlatformIcon(optionOf(item))"
          :platform="getOptionPlatformIcon(optionOf(item))"
          size="sm"
          class="select-option-icon"
          aria-hidden="true"
        />
        <UIcon
          v-else-if="getOptionIcon(optionOf(item))"
          :name="getOptionIcon(optionOf(item))"
          :class="[
            'select-option-icon size-4 shrink-0',
            getOptionIconClass(optionOf(item)) || (isSelected(optionOf(item)) ? 'text-primary' : 'text-muted')
          ]"
          aria-hidden="true"
        />
        <UBadge
          v-else-if="familyKey && getOptionFamily(optionOf(item))"
          :label="getOptionFamily(optionOf(item))"
          color="neutral"
          variant="soft"
          size="sm"
          class="select-option-family shrink-0"
        />
      </template>

      <template #empty>
        <span class="select-empty">{{ props.loading ? t('common.loading') : emptyTextDisplay }}</span>
      </template>

      <template v-if="showKeyboardHint" #content-bottom>
        <div class="select-popover-foot border-t border-default px-2.5 py-1.5 text-center text-xs text-dimmed">
          {{ t('common.selectKeyboardHint') }}
        </div>
      </template>
    </USelectMenu>

    <!-- Mobile (<=639px) bottom sheet: prevents soft-keyboard clipping and ensures 44px touch rows. -->
    <template v-else>
      <div class="relative flex items-center">
        <button
          :id="id"
          type="button"
          :disabled="disabled"
          :aria-label="ariaLabel ?? 'Select option'"
          :aria-describedby="ariaDescribedby"
          :aria-expanded="isOpen ? 'true' : 'false'"
          aria-haspopup="listbox"
          data-test="select-mobile-trigger"
          :class="[
            'select-menu-trigger inline-flex w-full items-center justify-between gap-2 bg-default px-3 py-2 text-left text-sm text-default ring ring-inset transition-colors max-md:min-h-11',
            props.size === 'sm' ? 'min-h-8 rounded-[calc(var(--ui-radius)*2)]' : 'min-h-10 rounded-[calc(var(--ui-radius)*2.5)]',
            error ? 'ring-error' : 'ring-accented',
            disabled ? 'cursor-not-allowed opacity-60' : 'cursor-pointer active:bg-elevated',
            clearProps && 'pe-14'
          ]"
          @click="!disabled && onOpenChange(!isOpen)"
        >
          <span
            v-if="!props.multiple"
            :class="[
              'select-value min-w-0 flex-1',
              hasSelectedLeadingIcon && !$slots.selected ? 'flex items-center gap-2' : 'truncate',
              !hasDisplayValue && 'text-dimmed'
            ]"
          >
            <slot name="selected" :option="selectedOption">
              <PlatformIcon
                v-if="selectedPlatformIcon"
                :platform="selectedPlatformIcon"
                size="sm"
                class="select-value-icon"
                aria-hidden="true"
              />
              <UIcon
                v-else-if="selectedIcon"
                :name="selectedIcon"
                :class="['select-value-icon size-4 shrink-0', selectedIconClass || 'text-muted']"
                aria-hidden="true"
              />
              <span v-if="hasSelectedLeadingIcon" class="truncate">{{ selectedLabel }}</span>
              <template v-else>{{ selectedLabel }}</template>
            </slot>
          </span>
          <span v-else class="select-value flex min-w-0 flex-1 flex-wrap items-center gap-1">
            <template v-if="selectedOptions.length > 0">
              <UBadge
                v-for="opt in selectedOptions.slice(0, maxTriggerBadges)"
                :key="keyOf(getOptionValue(opt))"
                color="neutral"
                variant="subtle"
                size="sm"
                :icon="getOptionIcon(opt) || undefined"
                :label="getOptionLabel(opt)"
                class="max-w-full truncate"
              />
              <UBadge
                v-if="selectedOptions.length > maxTriggerBadges"
                color="neutral"
                variant="subtle"
                size="sm"
                :label="`+${selectedOptions.length - maxTriggerBadges}`"
              />
            </template>
            <span v-else class="truncate text-dimmed">{{ placeholderText }}</span>
          </span>
          <UIcon
            name="i-kubai-chevron-down"
            :class="['size-4 shrink-0 text-dimmed transition-transform duration-200 ease-out', isOpen && 'rotate-180']"
            aria-hidden="true"
          />
        </button>
        <button
          v-if="clearProps"
          type="button"
          class="select-clear absolute right-8 inline-flex size-8 items-center justify-center rounded-md text-dimmed active:bg-elevated"
          aria-label="Clear selection"
          @click.stop="clearSelection"
        >
          <UIcon name="i-kubai-x" class="size-4" aria-hidden="true" />
        </button>
      </div>

      <UDrawer
        :open="isOpen"
        :title="menuTitle || placeholderText"
        :ui="{
          overlay: 'z-[70]',
          content: 'z-[70] max-h-[85dvh]',
          header: 'flex items-center justify-between gap-2 px-4 pb-2',
          body: 'flex min-h-0 flex-1 flex-col overflow-hidden p-0',
          footer: 'border-t border-default bg-default px-4 py-3 pb-[max(0.75rem,env(safe-area-inset-bottom))]'
        }"
        @update:open="onOpenChange"
      >
        <template #body>
          <div class="flex min-h-0 flex-1 flex-col" data-test="select-mobile-sheet">
            <div v-if="isSearchable" class="sticky top-0 z-10 border-b border-default bg-default px-4 py-2.5">
              <UInput
                v-model="searchTerm"
                icon="i-kubai-search"
                :placeholder="searchPlaceholderText"
                :aria-label="searchPlaceholderText"
                class="w-full"
                :ui="{ base: 'select-search-input min-h-11 text-base' }"
              />
            </div>

            <div class="flex-1 overflow-y-auto overscroll-contain p-2 pb-[max(0.75rem,env(safe-area-inset-bottom))]" role="listbox">
              <template v-if="menuItems.length > 0">
                <template v-for="item in menuItems" :key="item.value">
                  <div
                    v-if="item.type === 'label'"
                    class="px-3 pb-1 pt-2.5 text-xs font-semibold text-muted"
                  >
                    {{ item.label }}
                  </div>
                  <button
                    v-else
                    type="button"
                    role="option"
                    :aria-selected="isSelected(item.option) ? 'true' : 'false'"
                    :disabled="item.disabled"
                    :class="[
                      'select-option flex min-h-11 w-full items-center gap-2.5 rounded-lg px-3 py-2 text-left text-sm transition-colors',
                      isSelected(item.option) ? 'bg-elevated font-medium text-highlighted' : 'text-default active:bg-elevated/70',
                      item.disabled && 'cursor-not-allowed opacity-50',
                      item.class
                    ]"
                    @click="onMobileOptionClick(item)"
                  >
                    <UIcon v-if="isCreatable(item)" name="i-kubai-search" class="size-4 shrink-0 text-dimmed" aria-hidden="true" />
                    <PlatformIcon
                      v-else-if="getOptionPlatformIcon(item.option)"
                      :platform="getOptionPlatformIcon(item.option)"
                      size="sm"
                      class="select-option-icon"
                      aria-hidden="true"
                    />
                    <UIcon
                      v-else-if="getOptionIcon(item.option)"
                      :name="getOptionIcon(item.option)"
                      :class="[
                        'select-option-icon size-4 shrink-0',
                        getOptionIconClass(item.option) || (isSelected(item.option) ? 'text-primary' : 'text-muted')
                      ]"
                      aria-hidden="true"
                    />
                    <UBadge
                      v-else-if="familyKey && getOptionFamily(item.option)"
                      :label="getOptionFamily(item.option)"
                      color="neutral"
                      variant="soft"
                      size="sm"
                      class="select-option-family shrink-0"
                    />
                    <span class="select-option-label min-w-0 flex-1 truncate">
                      <slot name="option" :option="item.option" :selected="isSelected(item.option)">
                        {{ item.label }}
                      </slot>
                    </span>
                    <UIcon
                      v-if="isSelected(item.option)"
                      name="i-kubai-check"
                      class="size-4 shrink-0 text-primary"
                      aria-hidden="true"
                    />
                  </button>
                </template>
              </template>
              <div v-else class="select-empty px-3 py-8 text-center text-sm text-muted">
                {{ props.loading ? t('common.loading') : emptyTextDisplay }}
              </div>
            </div>
          </div>
        </template>

        <template v-if="props.multiple || props.clearable" #footer>
          <div class="flex items-center gap-2">
            <UButton
              color="neutral"
              variant="outline"
              class="min-h-11 flex-1 justify-center"
              :disabled="!hasValue || disabled"
              :label="t('common.clear')"
              data-test="select-mobile-clear"
              @click="clearSelection"
            />
            <UButton
              color="primary"
              variant="solid"
              class="min-h-11 flex-1 justify-center"
              :label="t('common.done')"
              data-test="select-mobile-done"
              @click="onOpenChange(false)"
            />
          </div>
        </template>
      </UDrawer>
    </template>
  </div>
</template>

<script lang="ts">
import { ref as moduleRef } from 'vue'
import type { GroupPlatform } from '@/types'

export type SelectValue = string | number | boolean | null

export interface SelectOption {
  value: SelectValue
  label: string
  icon?: string
  iconClass?: string
  platformIcon?: GroupPlatform
  disabled?: boolean
  [key: string]: unknown
}

// Module-level shared matchMedia singleton (ref-counted so 20+ <Select> instances on
// heavy settings tabs share 2 MediaQueryLists instead of 40+, while rebinding cleanly
// when all instances unmount or when tests replace window.matchMedia).
const sharedIsMobileSheet = moduleRef(false)
let mobileSheetSubscribers = 0
let sharedMaxQuery: MediaQueryList | null = null
let sharedMinQuery: MediaQueryList | null = null
let sharedMatchMediaFn: typeof window.matchMedia | null = null

function syncSharedMobileSheet() {
  sharedIsMobileSheet.value = Boolean(sharedMaxQuery?.matches && !sharedMinQuery?.matches)
}

function detachSharedMobileSheet() {
  sharedMaxQuery?.removeEventListener?.('change', syncSharedMobileSheet)
  sharedMinQuery?.removeEventListener?.('change', syncSharedMobileSheet)
  sharedMaxQuery = null
  sharedMinQuery = null
  sharedMatchMediaFn = null
}

function subscribeMobileSheet(): () => void {
  if (typeof window !== 'undefined' && typeof window.matchMedia === 'function') {
    if (mobileSheetSubscribers === 0 || sharedMatchMediaFn !== window.matchMedia) {
      detachSharedMobileSheet()
      sharedMatchMediaFn = window.matchMedia
      sharedMaxQuery = window.matchMedia('(max-width: 639px)')
      sharedMinQuery = window.matchMedia('(min-width: 640px)')
      syncSharedMobileSheet()
      sharedMaxQuery.addEventListener?.('change', syncSharedMobileSheet)
      sharedMinQuery.addEventListener?.('change', syncSharedMobileSheet)
    }
  }
  mobileSheetSubscribers++
  let active = true
  return () => {
    if (!active) return
    active = false
    mobileSheetSubscribers = Math.max(0, mobileSheetSubscribers - 1)
    if (mobileSheetSubscribers === 0) {
      detachSharedMobileSheet()
    }
  }
}
</script>

<script setup lang="ts" generic="M extends boolean = false">
import { ref, computed, watch, onUnmounted } from 'vue'
import { useI18n } from 'vue-i18n'
import PlatformIcon from './PlatformIcon.vue'

const { t } = useI18n()

type SelectModelValue<Multi extends boolean> = Multi extends true
  ? readonly SelectValue[] | undefined
  : SelectValue | undefined

type SelectEmitValue<Multi extends boolean> = Multi extends true ? SelectValue[] : SelectValue
type SelectChangeOption<Multi extends boolean> = Multi extends true ? SelectOption[] : SelectOption | null

interface Props {
  modelValue: SelectModelValue<M>
  multiple?: M
  options: SelectOption[] | Array<Record<string, unknown>>
  placeholder?: string
  disabled?: boolean
  error?: boolean
  searchable?: boolean | 'auto'
  searchPlaceholder?: string
  emptyText?: string
  valueKey?: string
  labelKey?: string
  creatable?: boolean
  creatablePrefix?: string
  clearable?: boolean
  id?: string
  ariaLabel?: string
  ariaDescribedby?: string
  /** 远程搜索模式：输入不在本地过滤 options，而是防抖后 emit('search', query)，由父组件请求数据更新 options */
  remote?: boolean
  /** 远程搜索模式下的加载态：options 为空时下拉显示 loading 文案 */
  loading?: boolean
  /** 弹层顶部标题，例如「模型库」；留空则不显示 */
  menuTitle?: string
  /** 选项对象中用作小标签的字段名，例如 family */
  familyKey?: string
  /** 弹层底部是否显示快捷键提示（默认不显示，与 Nuxt UI 菜单一致） */
  showKeyboardHint?: boolean
  /** 触发器尺寸 */
  size?: 'sm' | 'md'
  /** 可选自定义本地搜索匹配函数（不传时默认按 label / description 大小写不敏感子串匹配） */
  filterOption?: (option: any, query: string) => boolean
}

interface Emits {
  (e: 'update:modelValue', value: SelectEmitValue<M>): void
  (e: 'change', value: SelectEmitValue<M>, option: SelectChangeOption<M>): void
  (e: 'search', query: string): void
}

const props = withDefaults(defineProps<Props>(), {
  disabled: false,
  error: false,
  searchable: 'auto',
  creatable: false,
  creatablePrefix: '',
  clearable: false,
  valueKey: 'value',
  labelKey: 'label',
  remote: false,
  loading: false,
  menuTitle: '',
  familyKey: '',
  showKeyboardHint: false,
  size: 'md'
})

const emit = defineEmits<Emits>()

/** One row handed to USelectMenu. `value` is a typed key, so '', null, numbers and booleans
 *  stay distinct and never collide with reka's empty-string "no selection" value. */
interface MenuItem {
  value: string
  label: string
  type?: 'label'
  disabled?: boolean
  class?: string
  option: any
  creatable?: boolean
}

const maxTriggerBadges = 3
const isOpen = ref(false)
const searchTerm = ref('')
const localSearchQuery = ref('')

// Only switch to the mobile Bottom Sheet when the browser genuinely matches <=639px
// (and does NOT match >=640px — jsdom's default matchMedia mock returns true for every query).
const isMobileSheet = sharedIsMobileSheet
const unsubscribeMobileSheet = subscribeMobileSheet()

// i18n placeholders
const placeholderText = computed(() => props.placeholder ?? t('common.selectOption'))
const searchPlaceholderText = computed(() => props.searchPlaceholder ?? t('common.searchPlaceholder'))
const emptyTextDisplay = computed(() => props.emptyText ?? t('common.noOptionsFound'))

// 远程搜索防抖（300ms）；长列表（>50 项）本地搜索防抖（100ms）。
const REMOTE_SEARCH_DEBOUNCE_MS = 300
const LOCAL_SEARCH_DEBOUNCE_MS = 100
const LOCAL_SEARCH_DEBOUNCE_THRESHOLD = 50
let remoteSearchTimer: ReturnType<typeof setTimeout> | null = null
let localSearchTimer: ReturnType<typeof setTimeout> | null = null

const isSearchable = computed(() => {
  // 远程搜索模式始终显示搜索框（选项只是服务端结果的一页）。
  if (props.remote) return true
  if (props.searchable === 'auto') return props.options.length > 5
  return props.searchable
})

const getOptionValue = (option: any): any => {
  if (typeof option === 'object' && option !== null) {
    return option[props.valueKey]
  }
  return option
}

const getOptionLabel = (option: any): string => {
  if (typeof option === 'object' && option !== null) {
    return String(option[props.labelKey] ?? '')
  }
  return String(option ?? '')
}

const getOptionFamily = (option: any): string => {
  if (!props.familyKey || typeof option !== 'object' || option === null) return ''
  return String(option[props.familyKey] ?? '')
}

const getOptionIcon = (option: any): string => {
  if (typeof option === 'object' && option !== null && typeof option.icon === 'string') {
    return option.icon
  }
  return ''
}

const getOptionIconClass = (option: any): string => {
  if (typeof option === 'object' && option !== null && typeof option.iconClass === 'string') {
    return option.iconClass
  }
  return ''
}

const getOptionPlatformIcon = (option: any): GroupPlatform | undefined => {
  if (typeof option === 'object' && option !== null && typeof option.platformIcon === 'string' && option.platformIcon) {
    return option.platformIcon as GroupPlatform
  }
  return undefined
}

const isOptionDisabled = (option: any): boolean => {
  if (typeof option === 'object' && option !== null) {
    return !!option.disabled
  }
  return false
}

const isGroupHeaderOption = (option: any): boolean => {
  if (typeof option === 'object' && option !== null) {
    return option.kind === 'group'
  }
  return false
}

const keyOf = (value: unknown): string => {
  if (value === undefined) return 'undefined:'
  if (value === null) return 'null:'
  return `${typeof value}:${String(value)}`
}

const optionByKey = computed(() => {
  const map = new Map<string, any>()
  for (const option of props.options as any[]) {
    if (isGroupHeaderOption(option)) continue
    const key = keyOf(getOptionValue(option))
    if (!map.has(key)) map.set(key, option)
  }
  return map
})

const selectedValues = computed<SelectValue[]>(() =>
  props.multiple && Array.isArray(props.modelValue) ? [...props.modelValue] : []
)

const selectedKeys = computed<string[]>(() => selectedValues.value.map((value) => keyOf(value)))

const selectedKeySet = computed(() => new Set(selectedKeys.value))

const selectedOptions = computed<SelectOption[]>(() =>
  selectedValues.value
    .map((value) => {
      const key = keyOf(value)
      return optionByKey.value.get(key) ?? selectedOptionCache.value.get(key)
    })
    .filter((opt): opt is SelectOption => opt !== undefined)
)

const selectedOptionCache = ref(new Map<string, SelectOption>())

watch(
  [() => props.multiple, () => props.options, () => props.modelValue],
  () => {
    if (!props.multiple) {
      if (selectedOptionCache.value.size > 0) {
        selectedOptionCache.value = new Map()
      }
      return
    }
    const nextCache = new Map<string, SelectOption>()
    for (const key of selectedKeys.value) {
      const resolved = optionByKey.value.get(key) ?? selectedOptionCache.value.get(key)
      if (resolved !== undefined) {
        nextCache.set(key, resolved)
      }
    }
    selectedOptionCache.value = nextCache
  },
  { immediate: true }
)

const selectedOption = computed(() => {
  if (props.multiple) return null
  return optionByKey.value.get(keyOf(props.modelValue)) ?? null
})

const selectedLabel = computed(() => {
  if (selectedOption.value) {
    return getOptionLabel(selectedOption.value)
  }
  // In creatable mode, show the raw value if no matching option
  if (props.creatable && props.modelValue) {
    return String(props.modelValue)
  }
  return placeholderText.value
})

const hasDisplayValue = computed(() => {
  if (props.multiple) return selectedOptions.value.length > 0
  return !!selectedOption.value || (props.creatable && !!props.modelValue)
})

const selectedIcon = computed(() =>
  !props.multiple && hasDisplayValue.value ? getOptionIcon(selectedOption.value) : ''
)

const selectedIconClass = computed(() =>
  !props.multiple && hasDisplayValue.value ? getOptionIconClass(selectedOption.value) : ''
)

const selectedPlatformIcon = computed<GroupPlatform | undefined>(() =>
  !props.multiple && hasDisplayValue.value ? getOptionPlatformIcon(selectedOption.value) : undefined
)

const hasSelectedLeadingIcon = computed(() => Boolean(selectedPlatformIcon.value || selectedIcon.value))

const hasOptionIcon = computed(() =>
  (props.options as any[]).some(
    (option) => !isGroupHeaderOption(option) && Boolean(getOptionPlatformIcon(option) || getOptionIcon(option))
  )
)

const hasValue = computed(() => {
  if (props.multiple) return selectedValues.value.length > 0
  return props.modelValue !== null && props.modelValue !== undefined && props.modelValue !== ''
})

// No option matches → a key no item carries, so nothing shows as selected.
const selectedKey = computed(() => (selectedOption.value ? keyOf(props.modelValue) : '__none__'))

const filteredOptions = computed(() => {
  if (!isOpen.value) return []
  let opts = props.options as any[]
  // 远程搜索模式不在本地过滤（选项即服务端搜索结果的一页）。
  if (isSearchable.value && localSearchQuery.value && !props.remote) {
    if (props.filterOption) {
      const rawQuery = localSearchQuery.value
      opts = opts.filter((opt) => props.filterOption!(opt, rawQuery))
    } else {
      const query = localSearchQuery.value.toLowerCase()
      opts = opts.filter((opt) => {
        // Match label
        if (getOptionLabel(opt).toLowerCase().includes(query)) return true
        // Also match description if present
        if (opt.description && String(opt.description).toLowerCase().includes(query)) return true
        return false
      })
    }
  }
  return opts
})

// In creatable mode, a typed query is always offered first as a fuzzy-search value.
const creatableItem = computed<MenuItem | null>(() => {
  if (props.multiple || !props.creatable || !isSearchable.value || props.remote) return null
  const trimmed = searchTerm.value.trim()
  if (!trimmed) return null
  const prefix = props.creatablePrefix || t('common.search')
  const option = { [props.valueKey]: trimmed, [props.labelKey]: `${prefix} "${trimmed}"`, _creatable: true }
  return { value: `create:${trimmed}`, label: getOptionLabel(option), option, creatable: true, class: 'italic' }
})

const hasCreatableItem = computed(() => !!creatableItem.value)

const toMenuItem = (option: any): MenuItem => {
  if (isGroupHeaderOption(option)) {
    return { value: `group:${getOptionLabel(option)}`, label: getOptionLabel(option), type: 'label', option }
  }
  return {
    value: keyOf(getOptionValue(option)),
    label: getOptionLabel(option),
    disabled: isOptionDisabled(option),
    option
  }
}

const menuItems = computed<MenuItem[]>(() => {
  // While closed, hand USelectMenu only the currently selected item(s) so mounting 20+
  // <Select> instances does not eagerly map/diff every option list until opened.
  if (!isOpen.value) {
    if (props.multiple) return selectedOptions.value.map(toMenuItem)
    return selectedOption.value ? [toMenuItem(selectedOption.value)] : []
  }
  const items: MenuItem[] = filteredOptions.value.map(toMenuItem)
  return creatableItem.value ? [creatableItem.value, ...items] : items
})

const itemByKey = computed(() => {
  const map = new Map<string, MenuItem>()
  for (const item of menuItems.value) {
    if (item.type !== 'label' && !map.has(item.value)) map.set(item.value, item)
  }
  return map
})

const selectableCount = computed(() =>
  isOpen.value ? filteredOptions.value.filter((option) => !isGroupHeaderOption(option)).length : 0
)

const optionOf = (item: unknown): any =>
  typeof item === 'object' && item !== null && 'option' in item ? (item as MenuItem).option : null

const isCreatable = (item: unknown): boolean =>
  typeof item === 'object' && item !== null && !!(item as MenuItem).creatable

const isSelected = (option: any): boolean => {
  if (option === null) return false
  if (props.multiple) return selectedKeySet.value.has(keyOf(getOptionValue(option)))
  return getOptionValue(option) === props.modelValue
}

const searchInputProps = computed(() =>
  isSearchable.value
    ? {
        placeholder: searchPlaceholderText.value,
        'aria-label': searchPlaceholderText.value,
        ui: { base: 'select-search-input' }
      }
    : false
)

const clearProps = computed(() =>
  props.clearable && hasValue.value && !props.disabled
    ? { 'aria-label': 'Clear selection', class: 'select-clear' }
    : undefined
)

// The old dropdown stopped click/mousedown at its edge; hand-rolled "click outside" handlers in
// other panels rely on that, because the menu is portalled outside their DOM.
const stopPropagation = (event: Event) => event.stopPropagation()
const contentProps = computed(() => ({
  side: 'bottom' as const,
  sideOffset: 8,
  collisionPadding: 8,
  position: 'popper' as const,
  onClick: stopPropagation,
  onMousedown: stopPropagation
}))

const menuUi = computed(() => ({
  base: [
    'select-menu-trigger w-full max-md:min-h-11',
    props.size === 'sm' ? 'min-h-8 rounded-[calc(var(--ui-radius)*2)]' : 'min-h-10 rounded-[calc(var(--ui-radius)*2.5)]',
    props.multiple && 'h-auto py-1.5'
  ]
    .filter(Boolean)
    .join(' '),
  value: 'select-value',
  content: 'select-dropdown-portal z-[60] w-max min-w-[min(max(200px,var(--reka-combobox-trigger-width)),calc(100vw-16px))] max-w-[calc(100vw-16px)]',
  itemLabel: 'select-option-label',
  item: 'select-option',
  trailingIcon: 'transition-transform duration-200 ease-out group-data-[state=open]:rotate-180'
}))

const onPick = (picked: unknown) => {
  if (props.multiple) {
    const keys = Array.isArray(picked) ? picked.filter((k): k is string => typeof k === 'string') : []
    const matchedOptions: SelectOption[] = []
    const values: SelectValue[] = []
    const nextCache = new Map<string, SelectOption>()
    for (const k of keys) {
      const opt = optionByKey.value.get(k) ?? itemByKey.value.get(k)?.option ?? selectedOptionCache.value.get(k)
      if (!opt) continue
      nextCache.set(k, opt)
      matchedOptions.push(opt)
      values.push((getOptionValue(opt) ?? null) as SelectValue)
    }
    selectedOptionCache.value = nextCache
    emit('update:modelValue', values as SelectEmitValue<M>)
    emit('change', values as SelectEmitValue<M>, matchedOptions as SelectChangeOption<M>)
    return
  }
  const matchedOption =
    typeof picked === 'string'
      ? (itemByKey.value.get(picked)?.option ??
          (creatableItem.value?.value === picked ? creatableItem.value.option : undefined) ??
          optionByKey.value.get(picked))
      : undefined
  if (!matchedOption) return
  const value = (getOptionValue(matchedOption) ?? null) as SelectValue
  emit('update:modelValue', value as SelectEmitValue<M>)
  emit('change', value as SelectEmitValue<M>, matchedOption as SelectChangeOption<M>)
}

const clearSelection = () => {
  if (props.disabled) return
  if (props.multiple) {
    selectedOptionCache.value = new Map()
    emit('update:modelValue', [] as unknown as SelectEmitValue<M>)
    emit('change', [] as unknown as SelectEmitValue<M>, [] as unknown as SelectChangeOption<M>)
    return
  }
  emit('update:modelValue', null as SelectEmitValue<M>)
  emit('change', null as SelectEmitValue<M>, null as SelectChangeOption<M>)
}

const cancelRemoteSearch = () => {
  if (remoteSearchTimer) {
    clearTimeout(remoteSearchTimer)
    remoteSearchTimer = null
  }
}

const cancelLocalSearch = () => {
  if (localSearchTimer) {
    clearTimeout(localSearchTimer)
    localSearchTimer = null
  }
}

const onMobileOptionClick = (item: MenuItem) => {
  if (item.disabled || item.type === 'label') return
  if (props.multiple) {
    const exists = selectedKeySet.value.has(item.value)
    const nextKeys = exists
      ? selectedKeys.value.filter((k) => k !== item.value)
      : [...selectedKeys.value, item.value]
    onPick(nextKeys)
    return
  }
  onPick(item.value)
  onOpenChange(false)
}

const onOpenChange = (open: boolean) => {
  isOpen.value = open
  // 关闭时取消仍在排队的搜索定时器（避免关闭后尾随 emit 一次 search('')）。
  if (!open) {
    cancelRemoteSearch()
    cancelLocalSearch()
    if (isMobileSheet.value) {
      searchTerm.value = ''
      localSearchQuery.value = ''
    }
  } else if (!props.remote) {
    localSearchQuery.value = searchTerm.value
  }
}

// 远程搜索：输入 300ms 防抖交给父组件请求；本地长列表（>50 项）100ms 防抖过滤。
watch(searchTerm, (query) => {
  if (props.remote) {
    if (!isOpen.value) return
    cancelRemoteSearch()
    remoteSearchTimer = setTimeout(() => {
      remoteSearchTimer = null
      emit('search', query.trim())
    }, REMOTE_SEARCH_DEBOUNCE_MS)
    return
  }
  cancelLocalSearch()
  if (!query || props.options.length <= LOCAL_SEARCH_DEBOUNCE_THRESHOLD) {
    localSearchQuery.value = query
    return
  }
  localSearchTimer = setTimeout(() => {
    localSearchTimer = null
    localSearchQuery.value = query
  }, LOCAL_SEARCH_DEBOUNCE_MS)
})

onUnmounted(() => {
  cancelRemoteSearch()
  cancelLocalSearch()
  unsubscribeMobileSheet()
})
</script>
