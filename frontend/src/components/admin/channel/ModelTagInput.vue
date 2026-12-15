<template>
  <div>
    <UInputTags
      :model-value="models"
      :placeholder="models.length === 0 ? placeholder : ''"
      :add-on-tab="false"
      :add-on-blur="false"
      :add-on-paste="false"
      :duplicate="false"
      delimiter=""
      delete-icon="i-lucide-x"
      class="w-full"
      :ui="{
        base: 'min-h-9',
        item: 'font-mono text-xs',
      }"
      @update:model-value="handleTagsUpdate"
      @keydown.enter="handleEnter"
      @keydown.tab="handleTab"
      @paste="handlePaste"
      @blur="handleBlur"
    />
    <p class="mt-1 text-xs text-muted">
      {{ t('admin.channels.form.modelInputHint', 'Press Enter to add, supports paste for batch import.') }}
    </p>
  </div>
</template>

<script setup lang="ts">
import { nextTick } from 'vue'
import { useI18n } from 'vue-i18n'

const { t } = useI18n()

const props = defineProps<{
  models: string[]
  placeholder?: string
  platform?: string
}>()

const emit = defineEmits<{
  'update:models': [models: string[]]
}>()

let suppressImeAdd = false

function commitInput(inputEl: HTMLInputElement | null): boolean {
  if (!inputEl) return false
  const val = inputEl.value.trim()
  if (!val) {
    if (inputEl.value) inputEl.value = ''
    return false
  }
  if (!props.models.includes(val)) {
    emit('update:models', [...props.models, val])
  }
  inputEl.value = ''
  return true
}

function handleTagsUpdate(values: unknown[]) {
  if (suppressImeAdd) return
  const normalized: string[] = []
  const seen = new Set<string>()
  for (const item of values) {
    const val = String(item ?? '').trim()
    if (!val || seen.has(val)) continue
    seen.add(val)
    normalized.push(val)
  }
  emit('update:models', normalized)
}

function handleEnter(event: KeyboardEvent) {
  if (event.isComposing) {
    // Reka UI guards IME via compositionstart/end; also guard KeyboardEvent.isComposing.
    suppressImeAdd = true
    void nextTick(() => {
      void nextTick(() => {
        suppressImeAdd = false
      })
    })
    return
  }
  event.preventDefault()
  commitInput(event.target as HTMLInputElement | null)
}

function handleTab(event: KeyboardEvent) {
  if (event.isComposing) return
  const inputEl = event.target as HTMLInputElement | null
  if (!inputEl || !inputEl.value.trim()) return
  event.preventDefault()
  commitInput(inputEl)
}

function handleBlur(event: FocusEvent) {
  commitInput(event.target as HTMLInputElement | null)
}

function handlePaste(event: ClipboardEvent) {
  event.preventDefault()
  const text = event.clipboardData?.getData('text') || ''
  const items = text
    .split(/[,\n;]+/)
    .map((s) => s.trim())
    .filter(Boolean)
  if (items.length === 0) return
  const unique = [...new Set([...props.models, ...items])]
  emit('update:models', unique)
  const inputEl = event.target as HTMLInputElement | null
  if (inputEl) inputEl.value = ''
}
</script>
