<template>
  <BaseDialog
    :show="show"
    :title="t('batchImage.create.title')"
    :help="t('batchImage.create.cancelNotice')"
    help-width-class="w-72"
    width="wide"
    @close="handleClose"
  >
    <form class="space-y-5" @submit.prevent="handleSubmit">
      <div class="grid gap-4 md:grid-cols-2">
        <div class="md:col-span-2">
          <label class="input-label">{{ t('batchImage.create.taskName') }}</label>
          <UInput
            v-model="taskName"
            type="text"
            maxlength="255"
            class="w-full"
            :placeholder="t('batchImage.create.taskNamePlaceholder')"
          />
        </div>

        <div class="md:col-span-2">
          <label class="input-label">API Key</label>
          <Select
            :model-value="apiKeyId"
            :options="createApiKeyOptions"
            :disabled="loadingKeys"
            aria-label="API Key"
            @update:model-value="apiKeyId = Number($event ?? 0)"
          />
          <p v-if="!loadingKeys && geminiApiKeys.length === 0" class="input-hint text-warning">
            {{ t('batchImage.create.noKeysHint') }}
          </p>
          <div class="mt-3 mb-1.5 flex items-center gap-1.5">
            <label class="input-label mb-0">{{ t('batchImage.create.pasteKeyLabel') }}</label>
            <HelpTooltip
              trigger="auto"
              side="bottom"
              width-class="w-72"
              :content="t('batchImage.create.pasteKeyHint')"
              :aria-label="t('batchImage.create.pasteKeyLabel')"
            />
          </div>
          <UInput
            :model-value="manualApiKey"
            type="text"
            name="batch-image-modal-api-key"
            autocomplete="off"
            autocorrect="off"
            autocapitalize="off"
            spellcheck="false"
            data-lpignore="true"
            data-1p-ignore="true"
            data-bwignore="true"
            data-form-type="other"
            class="w-full"
            :ui="{ base: 'secret-mask-input' }"
            :placeholder="t('batchImage.create.pasteKeyPlaceholder')"
            @update:model-value="emit('update:manualApiKey', String($event ?? ''))"
          />
        </div>

        <div>
          <label class="input-label">{{ t('batchImage.create.model') }}</label>
          <Select
            :model-value="model"
            :options="availableBatchImageModels"
            :disabled="loadingModels || availableBatchImageModels.length === 0"
            :placeholder="loadingModels ? t('batchImage.messages.loadingModels') : t('batchImage.messages.noModels')"
            :aria-label="t('batchImage.create.model')"
            @update:model-value="model = String($event ?? '')"
          />
          <p v-if="modelLoadError" class="input-hint text-warning">
            {{ modelLoadError }}
          </p>
          <p v-else-if="selectedApiKey && !loadingModels && availableBatchImageModels.length === 0" class="input-hint text-warning">
            {{ t('batchImage.messages.noModelsHint') }}
          </p>
        </div>

        <div>
          <div class="mb-1.5 flex items-center gap-1.5">
            <label class="input-label mb-0">{{ t('batchImage.create.imageSize') }}</label>
            <HelpTooltip
              trigger="auto"
              side="bottom"
              :content="t('batchImage.create.imageSizeHint')"
              :aria-label="t('batchImage.create.imageSize')"
            />
          </div>
          <div class="flex h-10 w-full items-center rounded-md border border-accented bg-muted px-3 text-sm text-toned">
            1K
          </div>
        </div>

        <div>
          <label class="input-label">{{ t('batchImage.create.outputFormat') }}</label>
          <Select
            :model-value="responseMimeType"
            :options="responseMimeTypeOptions"
            :searchable="false"
            :aria-label="t('batchImage.create.outputFormat')"
            @update:model-value="responseMimeType = String($event || 'image/png')"
          />
        </div>

        <div>
          <label class="input-label">{{ t('batchImage.create.estimatedOutput') }}</label>
          <div class="flex h-10 w-full items-center rounded-md border border-accented bg-muted px-3 text-sm tabular-nums text-toned">
            {{ t('batchImage.create.estimatedOutputValue', { images: estimatedOutputCount, prompts: promptRows.length }) }}
          </div>
        </div>
      </div>

      <div class="space-y-3">
        <div class="flex items-center justify-between gap-3">
          <div class="flex items-center gap-1.5">
            <label class="input-label mb-0">Prompt</label>
            <HelpTooltip
              trigger="auto"
              side="bottom"
              width-class="w-72"
              :content="t('batchImage.create.limitsHint', { maxPerItem: BATCH_IMAGE_MAX_OUTPUTS_PER_ITEM, maxPerJob: BATCH_IMAGE_MAX_OUTPUTS_PER_JOB, refLimit: selectedModelReferenceLimit })"
              aria-label="Prompt"
            />
          </div>
          <span class="text-xs tabular-nums text-muted">{{ t('batchImage.create.promptAdded', { count: promptRows.length }) }}</span>
        </div>
        <div class="rounded-lg border border-default p-3">
          <UTextarea
            v-model="promptDraft"
            :rows="3"
            class="w-full"
            :placeholder="t('batchImage.create.promptPlaceholder')"
          />
          <div class="mt-2 grid gap-2 md:grid-cols-[minmax(0,1fr)_112px_132px_112px] md:items-center">
            <UInput
              v-model="customIdDraft"
              type="text"
              maxlength="255"
              class="w-full"
              :ui="{ base: 'h-10 rounded-xl text-sm' }"
              :placeholder="t('batchImage.create.customIdPlaceholder')"
            />
            <Select
              :model-value="outputCountDraft"
              :options="outputCountSelectOptions"
              :searchable="false"
              :aria-label="t('batchImage.create.outputCountPerPrompt')"
              @update:model-value="outputCountDraft = Number($event ?? 1)"
            />
            <div>
              <UInput
                ref="referenceFileInput"
                type="file"
                accept="image/png,image/jpeg,image/webp"
                multiple
                class="hidden"
                :disabled="referenceImageDrafts.length >= selectedModelReferenceLimit"
                @change="handleReferenceImageFiles"
              />
              <UButton
                color="neutral"
                variant="outline"
                icon="i-kubai-upload"
                class="h-10 w-full justify-center rounded-xl text-sm"
                :disabled="referenceImageDrafts.length >= selectedModelReferenceLimit"
                @click="triggerReferenceFilePicker"
              >
                {{ t('batchImage.create.referenceImage') }}
              </UButton>
            </div>
            <UButton color="neutral" variant="outline" icon="i-kubai-plus" class="h-10 justify-center whitespace-nowrap rounded-xl px-4 text-sm" :disabled="!promptDraft.trim()" @click="addPromptRow">
              {{ t('common.add') }}
            </UButton>
          </div>
          <div v-if="referenceImageDrafts.length" class="mt-3 flex flex-wrap gap-2">
            <span
              v-for="(ref, refIndex) in referenceImageDrafts"
              :key="`${ref.name}-${refIndex}`"
              class="inline-flex max-w-full items-center gap-1 rounded-md border border-default bg-muted px-2 py-1 text-xs text-default"
            >
              <span class="max-w-[180px] truncate">{{ ref.name }}</span>
              <UButton
                color="neutral"
                variant="ghost"
                size="xs"
                square
                icon="i-kubai-x"
                class="text-dimmed [@media(pointer:coarse)]:min-h-11 [@media(pointer:coarse)]:min-w-11"
                :title="t('batchImage.create.removeReferenceImage')"
                :aria-label="t('batchImage.create.removeReferenceImage')"
                @click="removeReferenceImageDraft(refIndex)"
              />
            </span>
          </div>
        </div>
        <div v-if="promptRows.length" class="overflow-hidden rounded-lg border border-default">
          <div
            v-for="(row, index) in promptRows"
            :key="row.localId"
            class="flex items-center gap-3 border-b border-muted px-3 py-2 last:border-b-0"
          >
            <span class="w-20 shrink-0 font-mono text-xs text-muted">{{ row.custom_id }}</span>
            <p class="min-w-0 flex-1 truncate text-sm text-highlighted">{{ row.prompt }}</p>
            <span v-if="row.output_count > 1" class="shrink-0 text-xs tabular-nums text-muted">
              x{{ row.output_count }}
            </span>
            <span v-if="row.reference_images.length" class="shrink-0 text-xs tabular-nums text-muted">
              {{ t('batchImage.create.referenceCount', { n: row.reference_images.length }, row.reference_images.length) }}
            </span>
            <UButton
              color="error"
              variant="ghost"
              size="xs"
              square
              icon="i-kubai-trash"
              class="min-h-11 min-w-11 shrink-0 justify-center sm:min-h-9 sm:min-w-9"
              :title="t('common.delete')"
              :aria-label="t('common.delete')"
              @click="removePromptRow(index)"
            />
          </div>
        </div>
        <div v-else class="rounded-lg border border-dashed border-default px-3 py-6 text-center text-sm text-muted">
          {{ t('batchImage.create.noPrompts') }}
        </div>
      </div>

      <div v-if="submitting" class="rounded-lg border border-primary/30 bg-primary/10 p-3 text-sm leading-6 text-primary">
        {{ t('batchImage.create.submittingNotice') }}
      </div>
    </form>

    <template #footer>
      <div class="flex justify-end gap-3">
        <UButton color="neutral" variant="outline" :disabled="submitting" @click="handleClose">{{ t('common.cancel') }}</UButton>
        <UButton
          class="min-w-[120px] justify-center"
          :loading="submitting"
          :disabled="submitting || loadingModels || (parsedItemsCount === 0 && !promptDraft.trim()) || !selectedApiKey || !model"
          @click="handleSubmit"
        >
          {{ submitting ? t('common.submitting') : t('batchImage.actions.submitJob') }}
        </UButton>
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import Select, { type SelectOption } from '@/components/common/Select.vue'
import { useAppStore } from '@/stores/app'
import type { ApiKey } from '@/types'
import {
  BATCH_IMAGE_MAX_OUTPUTS_PER_ITEM,
  BATCH_IMAGE_MAX_OUTPUTS_PER_JOB,
  normalizeOutputCount,
  uniqueCustomID,
  type PromptRow,
  type ReferenceImageDraft,
} from './types'

const taskName = defineModel<string>('taskName', { required: true })
const apiKeyId = defineModel<number>('apiKeyId', { required: true })
const model = defineModel<string>('model', { required: true })
const responseMimeType = defineModel<string>('responseMimeType', { required: true })

const props = defineProps<{
  show: boolean
  manualApiKey: string
  promptRows: PromptRow[]
  loadingKeys: boolean
  loadingModels: boolean
  submitting: boolean
  geminiApiKeys: ApiKey[]
  selectedApiKey: ApiKey | null
  availableBatchImageModels: Array<{ value: string; label: string }>
  modelLoadError: string
  selectedModelReferenceLimit: number
  estimatedOutputCount: number
  parsedItemsCount: number
}>()

const emit = defineEmits<{
  (e: 'update:manualApiKey', value: string): void
  (e: 'update:promptRows', rows: PromptRow[]): void
  (e: 'close'): void
  (e: 'submit', rows: PromptRow[]): void
}>()

const { t } = useI18n()
const appStore = useAppStore()

const outputCountOptions = Array.from({ length: BATCH_IMAGE_MAX_OUTPUTS_PER_ITEM }, (_, index) => index + 1)
const responseMimeTypeOptions: SelectOption[] = [
  { value: 'image/png', label: 'PNG' },
  { value: 'image/jpeg', label: 'JPEG' },
  { value: 'image/webp', label: 'WebP' },
]

const promptDraft = ref('')
const customIdDraft = ref('')
const outputCountDraft = ref(1)
const referenceImageDrafts = ref<ReferenceImageDraft[]>([])
const referenceFileInput = ref<{ inputRef?: HTMLInputElement | null } | null>(null)

const outputCountSelectOptions = computed<SelectOption[]>(() =>
  outputCountOptions.map(count => ({
    value: count,
    label: t('batchImage.create.outputCountOption', { n: count }, count),
  })),
)

const createApiKeyOptions = computed<SelectOption[]>(() => [
  {
    value: 0,
    label: props.loadingKeys ? t('batchImage.create.loadingKeys') : t('batchImage.create.selectKeyPlaceholder'),
  },
  ...props.geminiApiKeys.map(key => ({
    value: key.id,
    label: `${key.name} · ${key.group?.name || 'Gemini'}`,
  })),
])

function buildRowsWithCurrentDraft(): PromptRow[] {
  const prompt = promptDraft.value.trim()
  if (!prompt) return props.promptRows
  const outputCount = normalizeOutputCount(outputCountDraft.value)
  const used = new Set(props.promptRows.map(row => row.custom_id))
  const customID = uniqueCustomID(
    customIdDraft.value || `img_${String(props.promptRows.length + 1).padStart(3, '0')}`,
    used,
    props.promptRows.length,
  )
  return [
    ...props.promptRows,
    {
      localId: `${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
      custom_id: customID,
      prompt,
      output_count: outputCount,
      reference_images: referenceImageDrafts.value.map(({ name: _name, size: _size, ...ref }) => ref),
    },
  ]
}

function clearPromptDraft() {
  promptDraft.value = ''
  customIdDraft.value = ''
  outputCountDraft.value = 1
  referenceImageDrafts.value = []
}

function addPromptRow() {
  if (!promptDraft.value.trim()) return
  emit('update:promptRows', buildRowsWithCurrentDraft())
  clearPromptDraft()
}

function removePromptRow(index: number) {
  emit(
    'update:promptRows',
    props.promptRows.filter((_, currentIndex) => currentIndex !== index),
  )
}

function removeReferenceImageDraft(index: number) {
  referenceImageDrafts.value = referenceImageDrafts.value.filter((_, currentIndex) => currentIndex !== index)
}

function triggerReferenceFilePicker() {
  referenceFileInput.value?.inputRef?.click()
}

function readFileAsBase64(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onerror = () => reject(reader.error || new Error('Failed to read file'))
    reader.onload = () => {
      const result = String(reader.result || '')
      resolve(result.includes(',') ? result.slice(result.indexOf(',') + 1) : result)
    }
    reader.readAsDataURL(file)
  })
}

async function handleReferenceImageFiles(event: Event) {
  const input = event.target as HTMLInputElement
  const files = Array.from(input.files || [])
  input.value = ''
  if (files.length === 0) return
  const limit = props.selectedModelReferenceLimit
  if (limit <= 0) {
    appStore.showError(t('batchImage.create.modelNoReferenceImages'))
    return
  }
  const slots = Math.max(0, limit - referenceImageDrafts.value.length)
  if (slots <= 0) {
    appStore.showError(t('batchImage.create.refLimitReached', { limit }))
    return
  }
  const accepted = files.slice(0, slots)
  if (accepted.length < files.length) {
    appStore.showError(t('batchImage.create.refLimitExceededIgnored', { limit }))
  }
  const next: ReferenceImageDraft[] = []
  for (const file of accepted) {
    if (!['image/png', 'image/jpeg', 'image/webp'].includes(file.type)) {
      appStore.showError(t('batchImage.create.refFormatUnsupported'))
      continue
    }
    if (file.size > 10 * 1024 * 1024) {
      appStore.showError(t('batchImage.create.refFileTooLarge', { name: file.name }))
      continue
    }
    const data = await readFileAsBase64(file)
    next.push({
      id: file.name,
      type: 'reference',
      mime_type: file.type,
      data,
      name: file.name,
      size: file.size,
    })
  }
  referenceImageDrafts.value = [...referenceImageDrafts.value, ...next]
}

function handleClose() {
  if (props.submitting) return
  clearPromptDraft()
  emit('close')
}

function handleSubmit() {
  if (props.submitting) return
  const nextRows = promptDraft.value.trim() ? buildRowsWithCurrentDraft() : props.promptRows
  if (promptDraft.value.trim()) {
    emit('update:promptRows', nextRows)
    clearPromptDraft()
  }
  emit('submit', nextRows)
}

watch(
  () => model.value,
  () => {
    const limit = props.selectedModelReferenceLimit
    if (limit <= 0) {
      referenceImageDrafts.value = []
      return
    }
    if (referenceImageDrafts.value.length > limit) {
      referenceImageDrafts.value = referenceImageDrafts.value.slice(0, limit)
    }
  },
)

defineExpose({
  resetDraft: clearPromptDraft,
})
</script>
