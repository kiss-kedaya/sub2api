<template>
  <div
    class="relative w-full"
    @pointerdown="unlockInput"
    @touchstart="unlockInput"
  >
    <!-- 列表搜索框不是登录表单：显式 off + 非凭据 name + 密码管理器忽略标记 + 交互前 readonly，
         避免浏览器忽略 autocomplete="off" 在密码框弹出时把保存的账号自动填进搜索框。 -->
    <UInput
      ref="inputRef"
      :model-value="modelValue"
      type="search"
      enterkeyhint="search"
      name="list-search"
      data-page-search
      autocomplete="off"
      autocorrect="off"
      autocapitalize="off"
      data-lpignore="true"
      data-1p-ignore="true"
      data-bwignore="true"
      data-form-type="other"
      spellcheck="false"
      icon="i-lucide-search"
      class="w-full"
      :ui="inputUi"
      :readonly="isLockedReadonly"
      :placeholder="placeholder"
      @pointerdown="unlockInput"
      @mousedown="unlockInput"
      @touchstart="unlockInput"
      @focus="unlockInput"
      @keydown="unlockInput"
      @keydown.enter="handleEnter"
      @blur="lockInputIfEmpty"
      @update:model-value="handleInput"
    >
      <template v-if="hasValue" #trailing>
        <button
          type="button"
          data-testid="search-input-clear"
          class="inline-flex size-6 items-center justify-center rounded-md text-dimmed transition-colors duration-150 [@media(hover:hover)_and_(pointer:fine)]:hover:bg-elevated [@media(hover:hover)_and_(pointer:fine)]:hover:text-highlighted active:scale-95 focus-visible:outline-2 focus-visible:outline-primary"
          :aria-label="clearAriaLabel"
          :title="clearAriaLabel"
          @mousedown.prevent
          @click="clearInput"
        >
          <UIcon name="i-lucide-x" class="size-3.5" aria-hidden="true" />
        </button>
      </template>
    </UInput>
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useDebounceFn } from '@vueuse/core'

const props = withDefaults(defineProps<{
  modelValue: string
  placeholder?: string
  debounceMs?: number
  clearLabel?: string
  controlSize?: 'md' | 'lg'
}>(), {
  placeholder: 'Search...',
  debounceMs: 300,
  clearLabel: '',
  controlSize: 'md'
})

const emit = defineEmits<{
  (e: 'update:modelValue', value: string): void
  (e: 'search', value: string): void
  (e: 'submit', value: string): void
}>()

let translate: ((key: string) => string) | null = null
try {
  translate = useI18n().t
} catch {
  translate = null
}

const inputRef = ref<{ inputRef?: HTMLInputElement | null } | null>(null)
const inputUnlocked = ref(false)
const hasValue = computed(() => props.modelValue.length > 0)
const isLockedReadonly = computed(() => !inputUnlocked.value && !props.modelValue)
const clearAriaLabel = computed(() => props.clearLabel || translate?.('common.clear') || 'Clear')

const inputUi = computed(() => ({
  base: [
    props.controlSize === 'lg' ? 'h-10 rounded-xl' : 'rounded-lg',
    'focus:outline-none focus-visible:outline-3 focus-visible:outline-offset-0 focus-visible:outline-primary/20 focus-visible:ring-primary',
    hasValue.value ? 'pe-9' : ''
  ]
    .filter(Boolean)
    .join(' '),
  trailing: 'pe-1.5'
}))

const unlockElement = (el: EventTarget | null | undefined) => {
  if (el instanceof HTMLInputElement && el.readOnly) {
    el.readOnly = false
    el.removeAttribute('readonly')
  }
}

const unlockInput = (event?: Event) => {
  if (!inputUnlocked.value) {
    inputUnlocked.value = true
  }
  unlockElement(event?.currentTarget)
  unlockElement(event?.target)
  unlockElement(inputRef.value?.inputRef)
}

const lockInputIfEmpty = () => {
  if (!props.modelValue) {
    inputUnlocked.value = false
  }
}

let searchSequence = 0
const debouncedEmitSearch = useDebounceFn((value: string, sequence: number) => {
  if (sequence !== searchSequence) return
  emit('search', value)
}, props.debounceMs)

const handleInput = (raw: string | number | null | undefined) => {
  const value = raw == null ? '' : String(raw)
  const sequence = ++searchSequence
  emit('update:modelValue', value)
  debouncedEmitSearch(value, sequence)
}

const handleEnter = (event: KeyboardEvent) => {
  if (event.isComposing) return
  unlockInput(event)
  searchSequence += 1
  const rawValue = inputRef.value?.inputRef?.value ?? props.modelValue
  if (rawValue !== props.modelValue) {
    emit('update:modelValue', rawValue)
  }
  emit('search', rawValue)
  emit('submit', rawValue)
}

const clearInput = () => {
  searchSequence += 1
  unlockInput()
  emit('update:modelValue', '')
  emit('search', '')
  inputRef.value?.inputRef?.focus()
}
</script>
