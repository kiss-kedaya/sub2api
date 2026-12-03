<template>
  <div class="relative w-full">
    <!-- 列表搜索框不是登录表单：显式 off + 非凭据 name + 密码管理器忽略标记 + 交互前 readonly，
         避免浏览器忽略 autocomplete="off" 在密码框弹出时把保存的账号自动填进搜索框。 -->
    <UInput
      :model-value="modelValue"
      type="search"
      name="list-search"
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
      :readonly="isLockedReadonly"
      :placeholder="placeholder"
      @pointerdown="unlockInput"
      @mousedown="unlockInput"
      @touchstart="unlockInput"
      @focus="unlockInput"
      @keydown="unlockInput"
      @blur="lockInputIfEmpty"
      @update:model-value="handleInput"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useDebounceFn } from '@vueuse/core'

const props = withDefaults(defineProps<{
  modelValue: string
  placeholder?: string
  debounceMs?: number
}>(), {
  placeholder: 'Search...',
  debounceMs: 300
})

const emit = defineEmits<{
  (e: 'update:modelValue', value: string): void
  (e: 'search', value: string): void
}>()

const inputUnlocked = ref(false)
const isLockedReadonly = computed(() => !inputUnlocked.value && !props.modelValue)

const unlockInput = (event?: Event) => {
  if (!inputUnlocked.value) {
    inputUnlocked.value = true
  }
  const target = event?.currentTarget ?? event?.target
  if (target instanceof HTMLInputElement && target.readOnly) {
    target.readOnly = false
    target.removeAttribute('readonly')
  }
}

const lockInputIfEmpty = () => {
  if (!props.modelValue) {
    inputUnlocked.value = false
  }
}

const debouncedEmitSearch = useDebounceFn((value: string) => {
  emit('search', value)
}, props.debounceMs)

const handleInput = (raw: string | number | null | undefined) => {
  const value = raw == null ? '' : String(raw)
  emit('update:modelValue', value)
  debouncedEmitSearch(value)
}
</script>
