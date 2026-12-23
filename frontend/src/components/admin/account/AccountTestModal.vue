<template>
  <BaseDialog
    :show="show"
    :title="t('admin.accounts.testAccountConnection')"
    width="extra-wide"
    @close="handleClose"
  >
    <div class="account-test">
      <div v-if="account" class="account-test-head">
        <div>
          <div class="account-test-name">{{ account.name }}</div>
          <div class="account-test-meta">
            <span class="account-test-type">{{ account.type }}</span>
            <span>{{ t('admin.accounts.account') }}</span>
          </div>
        </div>
        <span v-if="account.status" class="account-test-status" :class="{ 'is-active': account.status === 'active' }">
          {{ account.status }}
        </span>
      </div>

      <div class="account-test-settings">
        <UButton color="neutral" variant="ghost" class="account-test-settings-toggle" :aria-expanded="settingsOpen" @click="settingsOpen = !settingsOpen">
          <Icon name="cog" size="sm" aria-hidden="true" />
          {{ t('admin.accounts.batchTest.settings') }}
          <Icon name="chevronDown" size="sm" class="account-test-settings-chevron" aria-hidden="true" />
        </UButton>
        <div class="account-test-settings-content" :class="{ 'is-open': settingsOpen }" :inert="settingsOpen ? undefined : true">
          <div class="account-test-settings-inner">
            <div class="account-test-advanced">
              <div v-if="isGrokAccount" class="account-test-field">
                <label>{{ t('admin.accounts.grok.testMode') }}</label>
                <Select
                  v-model="grokTestMode"
                  :options="grokTestModeOptions"
                  :disabled="standaloneBusy"
                />
                <p>{{ t('admin.accounts.grok.testModeHint') }}</p>
              </div>

              <div v-if="isOpenAIAccount" class="account-test-field">
                <label>{{ t('admin.accounts.openai.testMode') }}</label>
                <Select
                  v-model="testMode"
                  :options="openAITestModeOptions"
                  data-test="openai-test-mode"
                />
              </div>

              <div v-if="policyGroupOptions.length > 1" class="account-test-field">
                <label>{{ t('admin.accounts.policyGroup') }}</label>
                <Select
                  v-model="selectedGroupId"
                  :options="policyGroupOptions"
                  :placeholder="t('admin.accounts.policyGroupAuto')"
                  :searchable="policyGroupOptions.length > 6"
                  :disabled="standaloneBusy"
                  data-test="policy-group-select"
                />
                <p>{{ t('admin.accounts.policyGroupHint') }}</p>
              </div>

              <UFormField class="account-test-prompt" :label="promptInputLabel">
                <UTextarea
                  v-model="testPrompt"
                  class="w-full"
                  :placeholder="promptInputPlaceholder"
                  :disabled="standaloneBusy"
                  :rows="2"
                  :ui="{ base: 'min-h-20 resize-y' }"
                />
              </UFormField>

              <div v-if="supportsImageUpload" class="account-test-field">
                <label>{{ imageUploadLabel }}</label>
                <div class="account-test-file">
                  <UButton color="neutral" variant="outline" size="sm" icon="i-kubai-image-up" :disabled="standaloneBusy" :label="t('admin.accounts.grok.chooseImageFile')" @click="imageFileInput?.click()" />
                  <span>{{ uploadImageName || t('common.noFileSelected') }}</span>
                  <input
                    ref="imageFileInput"
                    type="file"
                    accept="image/png,image/jpeg,image/webp,image/gif"
                    class="hidden"
                    @change="onImageFileChange"
                  />
                </div>
                <img v-if="uploadImagePreview" :src="uploadImagePreview" :alt="t('admin.accounts.grok.uploadPreviewAlt')" class="account-test-upload-preview" />
              </div>

              <div v-if="supportsAudioUpload" class="account-test-field">
                <label>{{ t('admin.accounts.grok.audioUploadLabel') }}</label>
                <div class="account-test-file">
                  <UButton color="neutral" variant="outline" size="sm" icon="i-kubai-file-audio" :disabled="standaloneBusy" :label="t('admin.accounts.grok.chooseAudioFile')" @click="audioFileInput?.click()" />
                  <span>{{ uploadAudioName || t('common.noFileSelected') }}</span>
                  <input
                    ref="audioFileInput"
                    type="file"
                    accept="audio/*,.wav,.mp3,.m4a,.ogg,.webm"
                    class="hidden"
                    @change="onAudioFileChange"
                  />
                </div>
              </div>

              <UButton v-if="isGrokStandaloneMode" color="neutral" variant="outline" icon="i-kubai-play" data-test="standalone-start" :disabled="standaloneBusy" @click="startStandalone">{{ standaloneBusy ? t('admin.accounts.testing') : t('admin.accounts.startTest') }}</UButton>
              <pre v-if="standaloneOutput" class="account-test-standalone">{{ standaloneOutput }}</pre>
              <p v-if="standaloneDuration !== undefined" data-test="standalone-duration">
                {{ t('admin.accounts.batchTest.duration') }}: {{ formatAccountModelTestDuration(standaloneDuration) }}
              </p>
              <audio v-for="(audio, index) in standaloneResult.audios" :key="'audio-' + index" :src="audio.url" controls />
              <video v-for="(video, index) in standaloneResult.videos" :key="'video-' + index" :src="video.url" controls />
            </div>
          </div>
        </div>
      </div>

      <AccountModelTestPanel
        ref="panel"
        v-if="!isGrokStandaloneMode"
        :show="show"
        :accounts="panelAccounts"
        variant="single"
        :build-body="buildRequestBody"
        :fetch-models="fetchModels"
        :build-test-url="buildTestUrl"
        :on-fix-account="onFixAccount"
      />
    </div>

    <template #footer>
      <UButton color="neutral" variant="subtle" :label="t('common.close')" @click="handleClose" />
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Select from '@/components/common/Select.vue'
import Icon from '@/components/icons/Icon.vue'
import AccountModelTestPanel from '@/components/admin/account/AccountModelTestPanel.vue'
import type { Account, ClaudeModel } from '@/types'
import {
  applyAccountModelTestEvent,
  createAccountModelTestOutput,
  formatAccountModelTestDuration,
  inferGrokTestMode,
  isMediaHeavyModel,
  streamAccountModelTest,
  type BatchTestAccount
} from '@/utils/accountModelTest'

const props = defineProps<{
  show: boolean
  account: Account | BatchTestAccount | null
  groups?: Array<{ id: number; name: string; platform?: string }>
  fetchModels?: (accountId: number) => Promise<ClaudeModel[]>
  buildTestUrl?: (accountId: number) => string
  onFixAccount?: (accountId: number) => void
}>()

const emit = defineEmits<{
  (e: 'close'): void
}>()

const { t } = useI18n()
const settingsOpen = ref(false)

const testPrompt = ref('')
const testMode = ref<'default' | 'compact'>('default')
const selectedGroupId = ref('')
const grokTestMode = ref<'text' | 'image' | 'video' | 'search' | 'tts' | 'stt' | 'realtime'>('text')
const uploadImageDataURL = ref('')
const uploadImagePreview = ref('')
const uploadImageName = ref('')
const uploadAudioDataURL = ref('')
const uploadAudioName = ref('')
const imageFileInput = ref<HTMLInputElement | null>(null)
const audioFileInput = ref<HTMLInputElement | null>(null)
const standaloneBusy = ref(false)
const standaloneOutput = ref('')
const standaloneResult = ref(createAccountModelTestOutput())
const standaloneDuration = ref<number>()
const panel = ref<InstanceType<typeof AccountModelTestPanel> | null>(null)
let standaloneAbort: AbortController | null = null
let imageReadVersion = 0
let audioReadVersion = 0

const isOpenAIAccount = computed(() => props.account?.platform === 'openai')
const isGrokAccount = computed(() => props.account?.platform === 'grok')
const policyGroupOptions = computed(() => {
  const acc = props.account as Account | null
  const sourceGroups = props.groups?.length ? props.groups : (acc?.groups ?? [])
  const policyGroups = sourceGroups.filter(
    (g) => !g.platform || g.platform === 'openai' || g.platform === 'anthropic' || g.platform === 'composite'
  )
  if (policyGroups.length === 0) return []
  const boundSet = new Set(acc?.group_ids ?? acc?.groups?.map((g) => g.id) ?? [])
  const ordered = [
    ...policyGroups.filter((g) => boundSet.has(g.id)),
    ...policyGroups.filter((g) => !boundSet.has(g.id))
  ]
  return [
    { value: '', label: t('admin.accounts.policyGroupAuto') },
    ...ordered.map((g) => ({ value: String(g.id), label: g.name }))
  ]
})
const openAITestModeOptions = computed(() => [
  { value: 'default', label: t('admin.accounts.openai.testModeDefault') },
  { value: 'compact', label: t('admin.accounts.openai.testModeCompact') }
])
const grokTestModeOptions = computed(() => [
  { value: 'text', label: t('admin.accounts.grok.testModeText') },
  { value: 'image', label: t('admin.accounts.grok.testModeImage') },
  { value: 'video', label: t('admin.accounts.grok.testModeVideo') },
  { value: 'search', label: t('admin.accounts.grok.testModeSearch') },
  { value: 'tts', label: t('admin.accounts.grok.testModeTTS') },
  { value: 'stt', label: t('admin.accounts.grok.testModeSTT') },
  { value: 'realtime', label: t('admin.accounts.grok.testModeRealtime') }
])

const isGrokStandaloneMode = computed(() =>
  isGrokAccount.value &&
  (grokTestMode.value === 'search' ||
    grokTestMode.value === 'tts' ||
    grokTestMode.value === 'stt' ||
    grokTestMode.value === 'realtime')
)

const panelAccounts = computed<BatchTestAccount[]>(() => {
  if (!props.account) return []
  return [{
    id: props.account.id,
    name: props.account.name,
    platform: props.account.platform,
    type: props.account.type
  }]
})

const supportsImageUpload = computed(
  () => isGrokAccount.value && (grokTestMode.value === 'image' || grokTestMode.value === 'video')
)
const supportsAudioUpload = computed(() => isGrokAccount.value && grokTestMode.value === 'stt')
const imageUploadLabel = computed(() =>
  grokTestMode.value === 'video'
    ? t('admin.accounts.grok.videoFirstFrameLabel')
    : t('admin.accounts.grok.imageUploadLabel')
)

const promptInputLabel = computed(() => {
  if (grokTestMode.value === 'video') return t('admin.accounts.videoPromptLabel')
  if (grokTestMode.value === 'search') return t('admin.accounts.grok.searchQueryLabel')
  if (grokTestMode.value === 'tts') return t('admin.accounts.grok.ttsTextLabel')
  if (grokTestMode.value === 'image' || isMediaHeavyModel(testPrompt.value)) return t('admin.accounts.imagePromptLabel')
  return t('admin.accounts.imagePromptLabel')
})

const promptInputPlaceholder = computed(() => {
  if (grokTestMode.value === 'video') return t('admin.accounts.videoPromptPlaceholder')
  if (grokTestMode.value === 'search') return t('admin.accounts.grok.searchQueryPlaceholder')
  if (grokTestMode.value === 'tts') return t('admin.accounts.grok.ttsTextPlaceholder')
  return t('admin.accounts.imagePromptPlaceholder')
})



const readFileAsDataURL = (file: File): Promise<string> =>
  new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(String(reader.result || ''))
    reader.onerror = () => reject(new Error(t('admin.accounts.grok.fileReadFailed')))
    reader.readAsDataURL(file)
  })

const onImageFileChange = async (event: Event) => {
  const version = ++imageReadVersion
  uploadImageDataURL.value = ''
  uploadImagePreview.value = ''
  uploadImageName.value = ''
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  if (!file) {
    uploadImageDataURL.value = ''
    uploadImagePreview.value = ''
    uploadImageName.value = ''
    return
  }
  if (file.size > 6 * 1024 * 1024) {
    input.value = ''
    return
  }
  try {
    const dataURL = await readFileAsDataURL(file)
    if (version !== imageReadVersion) return
    uploadImageDataURL.value = dataURL
    uploadImagePreview.value = dataURL
    uploadImageName.value = file.name
  } catch {
    if (version !== imageReadVersion) return
    uploadImageDataURL.value = ''
    uploadImagePreview.value = ''
    uploadImageName.value = ''
  }
}

const onAudioFileChange = async (event: Event) => {
  const version = ++audioReadVersion
  uploadAudioDataURL.value = ''
  uploadAudioName.value = ''
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  if (!file) {
    uploadAudioDataURL.value = ''
    uploadAudioName.value = ''
    return
  }
  if (file.size > 6 * 1024 * 1024) {
    input.value = ''
    return
  }
  try {
    const dataURL = await readFileAsDataURL(file)
    if (version !== audioReadVersion) return
    uploadAudioDataURL.value = dataURL
    uploadAudioName.value = file.name
  } catch {
    if (version !== audioReadVersion) return
    uploadAudioDataURL.value = ''
    uploadAudioName.value = ''
  }
}

const applyDefaultPrompt = () => {
  if (testPrompt.value.trim()) return
  if (grokTestMode.value === 'video') {
    testPrompt.value = t('admin.accounts.videoPromptDefault')
    return
  }
  if (grokTestMode.value === 'search') {
    testPrompt.value = t('admin.accounts.grok.searchQueryDefault')
    return
  }
  if (grokTestMode.value === 'tts') {
    testPrompt.value = t('admin.accounts.grok.ttsTextDefault')
    return
  }
  if (grokTestMode.value === 'image' || !isGrokAccount.value) {
    testPrompt.value = t('admin.accounts.imagePromptDefault')
  }
}

const promptForModel = (modelId: string) => {
  if (isGrokStandaloneMode.value) return testPrompt.value.trim()
  const mode = isGrokAccount.value ? inferGrokTestMode(modelId) : ''
  if (mode === 'image' || mode === 'video' || isMediaHeavyModel(modelId)) {
    return testPrompt.value.trim()
  }
  return ''
}

const buildRequestBody = (modelId: string, _account?: BatchTestAccount) => {
  const requestBody: {
    model_id: string
    prompt: string
    mode?: string
    group_id?: number
    image_data_url?: string
    audio_data_url?: string
  } = {
    model_id: modelId,
    prompt: promptForModel(modelId)
  }
  const parsedGroupId = Number(selectedGroupId.value)
  if (Number.isInteger(parsedGroupId) && parsedGroupId > 0) {
    requestBody.group_id = parsedGroupId
  }
  if (isOpenAIAccount.value) {
    requestBody.mode = testMode.value
  }
  if (isGrokAccount.value) {
    requestBody.mode = isGrokStandaloneMode.value ? grokTestMode.value : inferGrokTestMode(modelId)
    if (uploadImageDataURL.value && (requestBody.mode === 'image' || requestBody.mode === 'video')) {
      requestBody.image_data_url = uploadImageDataURL.value
    }
    if (uploadAudioDataURL.value && grokTestMode.value === 'stt') {
      requestBody.audio_data_url = uploadAudioDataURL.value
    }
  }
  return requestBody
}

const startStandalone = async () => {
  if (!props.show || !props.account || !isGrokStandaloneMode.value || standaloneBusy.value) return
  standaloneBusy.value = true
  standaloneOutput.value = ''
  standaloneAbort = new AbortController()
  const controller = standaloneAbort
  standaloneResult.value = createAccountModelTestOutput()
  standaloneDuration.value = undefined
  const state = standaloneResult.value
  const started = performance.now()
  const updateOutput = () => {
    standaloneOutput.value = [state.error, state.output.trim()].filter(Boolean).join('\n\n')
  }
  try {
    await streamAccountModelTest({
      accountId: props.account.id,
      body: {
        ...buildRequestBody(''),
        model_id: '',
        mode: grokTestMode.value
      },
      signal: controller.signal,
      buildTestUrl: props.buildTestUrl,
      onEvent: (event) => {
        if (controller.signal.aborted) return
        applyAccountModelTestEvent(state, event)
        updateOutput()
      }
    })
    if (controller.signal.aborted) return
    if (state.success !== true && !state.error) state.error = t('admin.accounts.testFailed')
    updateOutput()
    if (!standaloneOutput.value) standaloneOutput.value = t('admin.accounts.testCompleted')
  } catch (error) {
    if (!controller.signal.aborted) {
      state.error = error instanceof Error ? error.message : t('common.unknownError')
      updateOutput()
    }
  } finally {
    if (standaloneAbort === controller) {
      standaloneDuration.value = Math.round(performance.now() - started)
      standaloneBusy.value = false
      standaloneAbort = null
    }
  }
}

const stopStandalone = () => {
  standaloneAbort?.abort()
  standaloneAbort = null
  standaloneBusy.value = false
  standaloneOutput.value = ''
  standaloneResult.value = createAccountModelTestOutput()
  standaloneDuration.value = undefined
  imageReadVersion += 1
  audioReadVersion += 1
}

const handleClose = () => {
  stopStandalone()
  panel.value?.stopRun()
  emit('close')
}

watch(
  [() => props.show, () => props.account?.id, () => props.account?.platform, () => props.account?.type],
  ([show]) => {
    stopStandalone()
    if (!show) return
    testMode.value = 'default'
    selectedGroupId.value = ''
    grokTestMode.value = 'text'
    testPrompt.value = ''
    standaloneOutput.value = ''
    uploadImageDataURL.value = ''
    uploadImagePreview.value = ''
    uploadImageName.value = ''
    uploadAudioDataURL.value = ''
    uploadAudioName.value = ''
    applyDefaultPrompt()
  },
  { immediate: true }
)

watch([grokTestMode, testMode], () => {
  stopStandalone()
  panel.value?.stopRun()
  if (props.show) applyDefaultPrompt()
})

onBeforeUnmount(stopStandalone)

defineExpose({
  testMode,
  selectedGroupId,
  grokTestMode,
  testPrompt,
  buildRequestBody
})
</script>

<style scoped>
.account-test { display: grid; min-width: 0; gap: 20px; color: var(--signal-text); }
.account-test-head,
.account-test-file {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}
.account-test-head {
  padding: 0 0 16px;
  border-bottom: 1px solid var(--signal-line);
}
.account-test-head > div { min-width: 0; }
.account-test-name { font-size: 14px; font-weight: 650; overflow-wrap: anywhere; line-height: 1.6; }
.account-test-meta { display: flex; gap: 8px; font-size: 12px; color: var(--signal-muted); }
.account-test-type {
  text-transform: uppercase;
  font-size: 10px;
  padding: 1px 6px;
  border-radius: 999px;
  background: var(--signal-bg);
}
.account-test-status { flex-shrink: 0; padding: 4px 9px; border-radius: 6px; font-size: 11px; color: var(--signal-muted); background: var(--signal-bg); }
.account-test-status.is-active { color: #15805d; background: #15805d0d; }
:global(.dark .account-test-status.is-active) { color: #6ee7b7; background: #6ee7b712; }
.account-test-advanced {
  display: grid;
  gap: 10px;
  grid-template-columns: minmax(160px, 1fr) minmax(0, 2fr);
  align-items: start;
  padding: 4px 14px 14px;
  background: var(--signal-surface);
}
.account-test-field { display: grid; gap: 6px; }
.account-test-field label { font-size: 13px; font-weight: 600; }
.account-test-field p,
.account-test-file span { margin: 0; font-size: 12px; color: var(--signal-muted); }
.account-test-upload-preview {
  max-height: 120px;
  object-fit: contain;
  border-radius: 8px;
  border: 1px solid var(--signal-line);
}
.account-test-standalone {
  margin: 0;
  max-height: 160px;
  overflow: auto;
  white-space: pre-wrap;
  font-size: 12px;
}
.account-test-settings { border: 1px solid var(--signal-line); border-radius: 10px; background: var(--signal-surface); overflow: hidden; }
.account-test-settings-toggle { display: flex; align-items: center; gap: 8px; width: 100%; padding: 11px 14px; font-size: 12px; font-weight: 500; color: var(--signal-muted); text-align: left; transition: color 160ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1)), background-color 160ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1)); }
@media (hover: hover) and (pointer: fine) {
  .account-test-settings-toggle:hover { color: var(--signal-text); background: var(--signal-bg); }
}
.account-test-settings-toggle:focus-visible { outline: 2px solid #0f766e; outline-offset: -3px; }
.account-test-settings-chevron { margin-left: auto; transition: transform 220ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1)); }
.account-test-settings-toggle[aria-expanded=true] .account-test-settings-chevron { transform: rotate(180deg); }
.account-test-settings-content { display: grid; grid-template-rows: 0fr; opacity: 0; transition: grid-template-rows 240ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1)), opacity 240ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1)); }
.account-test-settings-content.is-open { grid-template-rows: 1fr; opacity: 1; }
.account-test-settings-inner { min-height: 0; overflow: hidden; }
.account-test-advanced > * { min-width: 0; }
.account-test-prompt:first-child, .account-test-standalone, .account-test-advanced > audio, .account-test-advanced > video, [data-test="standalone-duration"] { grid-column: 1 / -1; }
.account-test-file { flex-wrap: wrap; }
.hidden { display: none; }
@media (max-width: 640px) {
  .account-test { gap: 16px; }
  .account-test-head { align-items: flex-start; }
  .account-test-advanced { grid-template-columns: minmax(0, 1fr); }
  .account-test-name { font-size: 13px; }
}
@media (prefers-reduced-motion: reduce) {
  .account-test-settings * { transition: none !important; }
}
</style>
