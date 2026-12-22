<template>
  <div>
    <!-- Multi-select Dropdown -->
    <div v-if="!syncOnly" class="relative mb-3">
      <div class="overflow-hidden rounded-md bg-default ring ring-inset ring-accented">
        <div
          v-if="modelValue.length > 0"
          data-testid="selected-models-grid-scroll"
          class="max-h-52 overflow-y-auto py-2 ps-3 pe-2 [scrollbar-gutter:stable]"
        >
          <div class="grid grid-cols-1 gap-1.5 sm:grid-cols-2">
            <span
              v-for="model in modelValue"
              :key="model"
              class="inline-flex min-w-0 items-center justify-between gap-1 rounded-md bg-elevated px-2 py-1 text-xs text-default"
            >
              <span class="flex min-w-0 items-center gap-1 truncate">
                <ModelIcon :model="model" size="14px" class="shrink-0" />
                <span class="truncate">{{ model }}</span>
              </span>
              <UButton
                type="button"
                data-testid="remove-selected-model"
                color="neutral"
                variant="ghost"
                size="xs"
                icon="i-lucide-x"
                square
                class="-me-1 size-4 shrink-0 rounded-full p-0"
                :aria-label="t('common.remove')"
                @click.stop="removeModel(model)"
              />
            </span>
          </div>
        </div>
        <div
          role="button"
          tabindex="0"
          data-testid="model-dropdown-trigger"
          :aria-expanded="showDropdown"
          class="flex cursor-pointer items-center justify-between px-3 py-2 select-none transition-colors hover:bg-elevated/50"
          :class="modelValue.length > 0 ? 'rounded-b-md border-t border-default' : 'rounded-md'"
          @click="toggleDropdown"
          @keydown.enter.prevent="toggleDropdown"
          @keydown.space.prevent="toggleDropdown"
        >
          <span class="text-xs text-dimmed">{{ t('admin.accounts.modelCount', { count: modelValue.length }) }}</span>
          <svg
            class="h-5 w-5 text-dimmed transition-transform"
            :class="{ 'rotate-180': showDropdown }"
            fill="none"
            viewBox="0 0 24 24"
            stroke="currentColor"
          >
            <path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M19 9l-7 7-7-7" />
          </svg>
        </div>
      </div>
      <!-- Dropdown List -->
      <div
        v-if="showDropdown"
        class="absolute left-0 right-0 top-full z-50 mt-1 rounded-md bg-default shadow-lg ring ring-default"
      >
        <div class="sticky top-0 z-10 border-b border-default bg-default p-2">
          <UInput v-model="searchQuery" icon="i-lucide-search" class="w-full" :placeholder="t('admin.accounts.searchModels')" @click.stop />
        </div>
        <div class="max-h-52 overflow-auto">
          <div
            v-for="model in filteredModels"
            :key="model.value"
            data-testid="model-option"
            class="group flex items-center hover:bg-elevated"
          >
            <UButton
              data-testid="select-model"
              color="neutral"
              variant="ghost"
              class="min-w-0 flex-1 justify-start gap-2 rounded-none px-3 py-2"
              :aria-pressed="modelValue.includes(model.value)"
              @click="toggleModel(model.value)"
            >
              <UCheckbox :model-value="modelValue.includes(model.value)" tabindex="-1" aria-hidden="true" class="pointer-events-none" />
              <ModelIcon :model="model.value" size="18px" />
              <span class="truncate text-highlighted">{{ model.value }}</span>
            </UButton>
            <UButton
              data-testid="copy-model-id"
              color="neutral"
              variant="ghost"
              size="xs"
              icon="i-lucide-copy"
              square
              class="me-2 opacity-70 group-hover:opacity-100 focus-visible:opacity-100"
              :title="`${t('common.copy')} ${model.value}`"
              :aria-label="`${t('common.copy')} ${model.value}`"
              @click="copyModelId(model.value)"
            />
          </div>
          <div v-if="filteredModels.length === 0" class="px-3 py-4 text-center text-sm text-muted">
            {{ t('admin.accounts.noMatchingModels') }}
          </div>
        </div>
      </div>
    </div>

    <!-- Quick Actions -->
    <div class="mb-4 flex flex-wrap gap-2" :class="{ 'mb-3': syncOnly }">
      <UButton v-if="!syncOnly" color="neutral" variant="outline" size="sm" :label="t('admin.accounts.fillRelatedModels')" @click="fillRelated" />
      <UButton v-if="canSyncUpstream" color="neutral" variant="outline" size="sm" icon="i-lucide-refresh-cw" data-testid="sync-upstream-models" :disabled="isSyncingUpstream" @click="syncUpstreamModels">{{ isSyncingUpstream ? t('admin.accounts.syncUpstreamModelsLoading') : t('admin.accounts.syncUpstreamModels') }}</UButton>
      <UButton v-if="!syncOnly" color="error" variant="ghost" size="sm" :label="t('admin.accounts.clearAllModels')" @click="clearAll" />
    </div>

    <!-- Custom Model Input -->
    <div v-if="!syncOnly" class="mb-3">
      <label class="mb-1.5 block text-sm font-medium text-default">{{ t('admin.accounts.customModelName') }}</label>
      <div class="flex gap-2">
        <UInput
          v-model="customModel"
          class="flex-1"
          :placeholder="t('admin.accounts.enterCustomModelName')"
          @keydown.enter.prevent="handleEnter"
          @compositionstart="isComposing = true"
          @compositionend="isComposing = false"
        />
        <UButton color="neutral" variant="outline" icon="i-lucide-plus" :label="t('admin.accounts.addModel')" @click="addCustom" />
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref, computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import { accountsAPI } from '@/api/admin/accounts'
import type { SyncUpstreamModelsResult, SyncUpstreamPreviewParams } from '@/api/admin/accounts'
import { isStepUpCancelled } from '@/utils/stepUpErrors'
import { useClipboard } from '@/composables/useClipboard'
import ModelIcon from '@/components/common/ModelIcon.vue'
import { allModels, getModelsByPlatform } from '@/composables/useModelWhitelist'

const { t } = useI18n()

const props = defineProps<{
  modelValue: string[]
  platform?: string
  platforms?: string[]
  accountId?: number
  syncOnly?: boolean
  syncBlockedReason?: string
  syncUpstreamModelsFn?: (accountId: number) => Promise<SyncUpstreamModelsResult>
  syncUpstreamPreviewFn?: (params: SyncUpstreamPreviewParams) => Promise<SyncUpstreamModelsResult>
  syncCredentials?: {
    platform: string
    type: string
    base_url?: string
    account_id?: string
    api_key: string
    api_protocol?: string
    api_base_urls?: Record<string, string>
  }
}>()

const emit = defineEmits<{
  'update:modelValue': [value: string[]]
  'upstream-models': [value: string[]]
  'upstream-synced': []
}>()

const appStore = useAppStore()
const { copyToClipboard } = useClipboard()

const showDropdown = ref(false)
const searchQuery = ref('')
const customModel = ref('')
const isComposing = ref(false)
const isSyncingUpstream = ref(false)
const normalizedPlatforms = computed(() => {
  const rawPlatforms =
    props.platforms && props.platforms.length > 0
      ? props.platforms
      : props.platform
        ? [props.platform]
        : []

  return Array.from(
    new Set(
      rawPlatforms
        .map(platform => platform?.trim())
        .filter((platform): platform is string => Boolean(platform))
    )
  )
})

const upstreamSyncPlatforms = new Set([
  'anthropic',
  'openai',
  'gemini',
  'antigravity',
  'grok',
  'kimi',
  'zhipu',
  'deepseek',
  'minimax',
  'typesafe'
])
const canSyncUpstream = computed(() => {
  if (props.accountId) {
    if (normalizedPlatforms.value.length === 0) return true
    return normalizedPlatforms.value.some(platform => upstreamSyncPlatforms.has(platform.toLowerCase()))
  }
  if (props.syncCredentials) {
    return upstreamSyncPlatforms.has(props.syncCredentials.platform.toLowerCase())
  }
  return false
})

const availableOptions = computed(() => {
  if (normalizedPlatforms.value.length === 0) {
    return allModels
  }

  const allowedModels = new Set<string>()
  for (const platform of normalizedPlatforms.value) {
    for (const model of getModelsByPlatform(platform)) {
      allowedModels.add(model)
    }
  }

  return allModels.filter(model => allowedModels.has(model.value))
})

const filteredModels = computed(() => {
  const query = searchQuery.value.toLowerCase().trim()
  if (!query) return availableOptions.value
  return availableOptions.value.filter(
    m => m.value.toLowerCase().includes(query) || m.label.toLowerCase().includes(query)
  )
})

const toggleDropdown = () => {
  showDropdown.value = !showDropdown.value
  if (!showDropdown.value) searchQuery.value = ''
}

const removeModel = (model: string) => {
  emit('update:modelValue', props.modelValue.filter(m => m !== model))
}

const toggleModel = (model: string) => {
  if (props.modelValue.includes(model)) {
    removeModel(model)
  } else {
    emit('update:modelValue', [...props.modelValue, model])
  }
}

const copyModelId = async (model: string) => {
  await copyToClipboard(model)
}

const addCustom = () => {
  const model = customModel.value.trim()
  if (!model) return
  if (props.modelValue.includes(model)) {
    appStore.showInfo(t('admin.accounts.modelExists'))
    return
  }
  emit('update:modelValue', [...props.modelValue, model])
  customModel.value = ''
}

const handleEnter = () => {
  if (!isComposing.value) addCustom()
}

const fillRelated = () => {
  const newModels = [...props.modelValue]
  for (const platform of normalizedPlatforms.value) {
    for (const model of getModelsByPlatform(platform)) {
      if (!newModels.includes(model)) {
        newModels.push(model)
      }
    }
  }
  emit('update:modelValue', newModels)
}

const KNOWN_VENDOR_PATTERNS: Array<{ platform: string; pattern: RegExp }> = [
  { platform: 'grok', pattern: /(^|\/)(grok|imagine|composer)/i },
  { platform: 'anthropic', pattern: /(^|\/)claude/i },
  { platform: 'openai', pattern: /(^|\/)(gpt-|o[134](-|$)|chatgpt-|codex-)/i },
  { platform: 'gemini', pattern: /(^|\/)gemini/i },
  { platform: 'deepseek', pattern: /(^|\/)deepseek/i },
  { platform: 'zhipu', pattern: /(^|\/)(glm|chatglm)/i },
  { platform: 'kimi', pattern: /(^|\/)(kimi|moonshot)/i },
  { platform: 'minimax', pattern: /(^|\/)(minimax|abab)/i },
]

function detectUpstreamPlatformMismatch(expectedPlatforms: string[], models: string[]): string | null {
  if (expectedPlatforms.length !== 1 || models.length === 0) return null
  const expected = expectedPlatforms[0].toLowerCase()
  const expectedEntry = KNOWN_VENDOR_PATTERNS.find((entry) => entry.platform === expected)
  if (!expectedEntry) return null
  if (models.some((id) => expectedEntry.pattern.test(id))) return null
  const foreignMatch = models.find((id) =>
    KNOWN_VENDOR_PATTERNS.some((entry) => entry.platform !== expected && entry.pattern.test(id))
  )
  return foreignMatch ?? null
}

let syncRequestSeq = 0

function currentSyncDraftSignature(): string {
  const creds = props.syncCredentials
  return JSON.stringify({
    accountId: props.accountId ?? null,
    platform: creds?.platform ?? null,
    type: creds?.type ?? null,
    apiKey: creds?.api_key?.trim() ?? '',
    baseUrl: creds?.base_url?.trim() ?? '',
    accountID: creds?.account_id?.trim() ?? '',
    apiProtocol: creds?.api_protocol?.trim() ?? '',
    apiBaseUrls: creds?.api_base_urls ?? null,
    proxyId: (creds as SyncUpstreamPreviewParams | undefined)?.proxy_id ?? null,
  })
}

const syncUpstreamModels = async () => {
  if (isSyncingUpstream.value) return
  if (props.syncBlockedReason) {
    appStore.showWarning(props.syncBlockedReason)
    return
  }
  const hasPreviewKey = Boolean(props.syncCredentials?.api_key?.trim())
  if (!hasPreviewKey && !props.accountId && !props.syncCredentials) return

  const reqSeq = ++syncRequestSeq
  const draftSignatureAtStart = currentSyncDraftSignature()
  isSyncingUpstream.value = true
  try {
    let result
    const usePreview = hasPreviewKey || (!props.accountId && Boolean(props.syncCredentials))
    if (usePreview && props.syncCredentials) {
      result = await (props.syncUpstreamPreviewFn
        ? props.syncUpstreamPreviewFn(props.syncCredentials as SyncUpstreamPreviewParams)
        : accountsAPI.syncUpstreamModelsPreview(props.syncCredentials as SyncUpstreamPreviewParams))
    } else if (props.accountId) {
      result = await (props.syncUpstreamModelsFn
        ? props.syncUpstreamModelsFn(props.accountId)
        : accountsAPI.syncUpstreamModels(props.accountId))
    } else {
      return
    }

    // Discard stale response if user edited credentials/endpoint while preview was in flight.
    if (reqSeq !== syncRequestSeq || currentSyncDraftSignature() !== draftSignatureAtStart) {
      return
    }

    const upstreamModels = result.models.map(model => model.trim()).filter(Boolean)
    if (upstreamModels.length === 0) {
      appStore.showInfo(t('admin.accounts.syncUpstreamModelsEmpty'))
      return
    }

    if (!props.accountId || hasPreviewKey) {
      emit('upstream-synced')
    }

    const newModels = [...props.modelValue]
    let addedCount = 0
    for (const model of upstreamModels) {
      if (!newModels.includes(model)) {
        newModels.push(model)
        addedCount += 1
      }
    }

    emit('update:modelValue', newModels)
    emit('upstream-models', upstreamModels)
    const warnings = result.warnings ?? []
    const hasPartialMetadata = warnings.some(
      warning => warning.code === 'upstream_model_metadata_partial'
    )
    const hasIncompleteMetadata = warnings.some(
      warning => warning.code === 'upstream_model_metadata_incomplete'
    )
    const mismatchSample = detectUpstreamPlatformMismatch(normalizedPlatforms.value, upstreamModels)
    if (hasIncompleteMetadata) {
      appStore.showWarning(t('admin.accounts.syncUpstreamModelsMetadataIncomplete'))
      if (mismatchSample) {
        appStore.showWarning(t('admin.accounts.syncUpstreamModelsPlatformMismatch', {
          sample: mismatchSample,
          platform: normalizedPlatforms.value[0]
        }))
      }
      return
    }
    if (addedCount > 0) {
      appStore.showSuccess(t('admin.accounts.syncUpstreamModelsSuccess', { count: addedCount, total: upstreamModels.length }))
    } else {
      appStore.showInfo(t('admin.accounts.syncUpstreamModelsNoChanges', { count: upstreamModels.length }))
    }
    if (hasPartialMetadata) {
      appStore.showWarning(t('admin.accounts.syncUpstreamModelsMetadataPartial'))
    }
    if (mismatchSample) {
      appStore.showWarning(t('admin.accounts.syncUpstreamModelsPlatformMismatch', {
        sample: mismatchSample,
        platform: normalizedPlatforms.value[0]
      }))
    }
  } catch (error) {
    if (isStepUpCancelled(error)) return
    const message = error instanceof Error ? error.message : t('admin.accounts.syncUpstreamModelsFailed')
    appStore.showError(t('admin.accounts.syncUpstreamModelsError', { message }))
  } finally {
    isSyncingUpstream.value = false
  }
}

const clearAll = () => {
  emit('update:modelValue', [])
}

</script>
