<template>
  <SettingGroup v-if="hasAnyVisible" :title="t('admin.accounts.formSections.forwarding')">
    <!-- Intercept Warmup Requests (Anthropic/Antigravity) -->
    <div v-if="showInterceptWarmup">
      <SettingRow
        :label="t('admin.accounts.interceptWarmupRequests')"
        :hint="t('admin.accounts.interceptWarmupRequestsDesc')"
        :on="interceptWarmupRequests"
      >
        <template #control>
          <Toggle v-model="interceptWarmupRequests" />
        </template>
      </SettingRow>
    </div>

    <!-- OpenAI 自动透传开关（OAuth/API Key） -->
    <div v-if="showOpenAIPassthrough">
      <SettingRow
        :label="t('admin.accounts.openai.oauthPassthrough')"
        :hint="t('admin.accounts.openai.oauthPassthroughDesc')"
        :on="openaiPassthroughEnabled"
      >
        <template #control>
          <Toggle v-model="openaiPassthroughEnabled" />
        </template>
      </SettingRow>
    </div>

    <!-- OpenAI Codex namespace 工具摊平（兼容开关，仅 OAuth） -->
    <div v-if="showOpenAIFlattenNamespaces">
      <SettingRow
        :label="t('admin.accounts.openai.flattenNamespaces')"
        :hint="t('admin.accounts.openai.flattenNamespacesDesc')"
        :on="openaiFlattenNamespacesEnabled"
      >
        <template #control>
          <Toggle
            v-model="openaiFlattenNamespacesEnabled"
            :data-testid="`${mode}-openai-flatten-namespaces-toggle`"
          />
        </template>
      </SettingRow>
    </div>

    <!-- Edit-only slot: Codex hosted image_generation bridge policy -->
    <slot name="codex-image-tool" />

    <!-- OpenAI 视频理解桥接（codex_video_read_bridge）三态开关 -->
    <div v-if="showCodexVideoReadBridge">
      <SettingRow
        :label="t('admin.accounts.openai.codexVideoReadBridge')"
        :hint="t('admin.accounts.openai.codexVideoReadBridgeDesc')"
        :on="codexVideoReadBridgeMode !== 'auto'"
        :summary="
          codexVideoReadBridgeModeOptions.find(
            (option) => option.value === codexVideoReadBridgeMode
          )?.label ?? ''
        "
        :persistent-summary="true"
      >
        <template #control>
          <div class="w-40">
            <Select
              v-model="codexVideoReadBridgeMode"
              :options="codexVideoReadBridgeModeOptions"
              :data-testid="`${mode}-codex-video-read-bridge-select`"
            />
          </div>
        </template>
      </SettingRow>
    </div>

    <!-- OpenAI WS Mode 三态（off/ctx_pool/passthrough） -->
    <div
      v-if="showOpenAIWSMode"
      :data-testid="mode === 'create' ? 'create-openai-ws-mode' : undefined"
    >
      <SettingRow
        :label="t('admin.accounts.openai.wsMode')"
        :hint="[t('admin.accounts.openai.wsModeDesc'), t(openAIWSModeConcurrencyHintKey)]"
        :on="openaiResponsesWebSocketV2Mode !== OPENAI_WS_MODE_OFF"
        :summary="
          openAIWSModeOptions.find((option) => option.value === openaiResponsesWebSocketV2Mode)
            ?.label ?? ''
        "
        :persistent-summary="true"
      >
        <template #control>
          <div class="w-44">
            <Select
              v-model="openaiResponsesWebSocketV2Mode"
              :data-testid="mode === 'edit' ? 'edit-openai-ws-mode-select' : undefined"
              :options="openAIWSModeOptions"
            />
          </div>
        </template>
      </SettingRow>
    </div>

    <!-- OpenAI APIKey Responses API support mode -->
    <div v-if="showOpenAIResponsesMode">
      <SettingRow
        :label="t('admin.accounts.openai.responsesMode')"
        :hint="t('admin.accounts.openai.responsesModeDesc')"
        :on="openAIResponsesMode !== 'auto'"
        :summary="
          openAIResponsesModeOptions.find((option) => option.value === openAIResponsesMode)
            ?.label ?? ''
        "
        :persistent-summary="true"
      >
        <template #control>
          <div class="w-44">
            <Select
              v-model="openAIResponsesMode"
              :options="openAIResponsesModeOptions"
              :disabled="!openAITextGenerationCapabilityEnabled"
              data-testid="openai-responses-mode-select"
            />
          </div>
        </template>
        <template #fields>
          <div class="space-y-3">
            <div
              v-if="openAIResponsesStatusKey && openAITextGenerationCapabilityEnabled"
              class="rounded-lg bg-elevated px-3 py-2 text-xs text-toned"
            >
              <span class="font-medium">{{ t(openAIResponsesStatusKey) }}</span>
            </div>
            <div
              v-else-if="!openAITextGenerationCapabilityEnabled"
              class="rounded-lg bg-warning/10 px-3 py-2 text-xs text-warning"
              data-testid="openai-responses-mode-not-applicable"
            >
              {{ t('admin.accounts.openai.responsesModeTextDisabledHint') }}
            </div>
            <div>
              <label class="mb-2 block text-sm font-medium text-default">
                {{ t('admin.accounts.openai.endpointCapabilities') }}
                <HelpTooltip
                  trigger="auto"
                  :aria-label="t('admin.accounts.openai.endpointCapabilities')"
                >
                  <span class="block">{{
                    t('admin.accounts.openai.endpointCapabilitiesDesc')
                  }}</span>
                </HelpTooltip>
              </label>
              <div class="grid grid-cols-1 gap-2 sm:grid-cols-2">
                <UCheckbox
                  v-for="option in openAIEndpointCapabilityOptions"
                  :key="option.value"
                  :data-testid="`openai-endpoint-capability-${option.value}`"
                  :model-value="openAIEndpointCapabilities.includes(option.value)"
                  @update:model-value="emit('toggle-openai-endpoint-capability', option.value)"
                  :label="option.label"
                />
              </div>
            </div>
          </div>
        </template>
      </SettingRow>
    </div>

    <!-- OpenAI APIKey images: backfill b64_json from url -->
    <div v-if="showOpenAIImagesUrlToB64Json">
      <SettingRow
        :label="t('admin.accounts.openai.imagesUrlToB64Json')"
        :hint="t('admin.accounts.openai.imagesUrlToB64JsonDesc')"
        :on="openAIImagesUrlToB64JsonEnabled"
      >
        <template #control>
          <Toggle
            v-model="openAIImagesUrlToB64JsonEnabled"
            data-testid="openai-images-url-to-b64-json-toggle"
          />
        </template>
      </SettingRow>
    </div>

    <!-- OpenAI images: size tier routing -->
    <div v-if="showOpenAIImageSizeTiers">
      <SettingRow
        :label="t('admin.accounts.openai.imageSizeTiers')"
        :hint="t('admin.accounts.openai.imageSizeTiersDesc')"
        :on="openAIImageSizeTiers.length < OPENAI_IMAGE_SIZE_TIERS.length"
        :summary="openAIImageSizeTiers.join(' / ')"
        :persistent-summary="true"
        wide-control
        :test-id="`${mode}-openai-image-size-tiers`"
      >
        <template #control>
          <OpenAIImageSizeTiersField v-model="openAIImageSizeTiers" hide-label />
        </template>
      </SettingRow>
    </div>

    <!-- Anthropic API Key 自动透传开关 -->
    <div v-if="showAnthropicAPIKeySettings">
      <SettingRow
        :label="t('admin.accounts.anthropic.apiKeyPassthrough')"
        :hint="t('admin.accounts.anthropic.apiKeyPassthroughDesc')"
        :on="anthropicPassthroughEnabled"
      >
        <template #control>
          <Toggle v-model="anthropicPassthroughEnabled" />
        </template>
      </SettingRow>
    </div>

    <div v-if="showAnthropicAPIKeySettings">
      <SettingRow
        :label="t('admin.accounts.anthropic.apiKeyAuthScheme')"
        :hint="t('admin.accounts.anthropic.apiKeyAuthSchemeDesc')"
        :on="anthropicAPIKeyAuthScheme !== 'x_api_key'"
        :summary="
          anthropicAPIKeyAuthScheme === 'authorization_bearer'
            ? t('admin.accounts.anthropic.apiKeyAuthSchemeBearer')
            : t('admin.accounts.anthropic.apiKeyAuthSchemeXApiKey')
        "
        :persistent-summary="true"
      >
        <template #control>
          <div class="w-44">
            <Select
              v-model="anthropicAPIKeyAuthScheme"
              :options="[
                { value: 'x_api_key', label: t('admin.accounts.anthropic.apiKeyAuthSchemeXApiKey') },
                {
                  value: 'authorization_bearer',
                  label: t('admin.accounts.anthropic.apiKeyAuthSchemeBearer')
                }
              ]"
            />
          </div>
        </template>
      </SettingRow>
    </div>

    <!-- Anthropic API Key: count_tokens 429 fallback mode -->
    <div v-if="showAnthropicAPIKeySettings">
      <SettingRow
        :label="t('admin.accounts.anthropic.countTokensRateLimitFallback')"
        :hint="t('admin.accounts.anthropic.countTokensRateLimitFallbackDesc')"
        :on="anthropicCountTokensFallbackMode !== 'off'"
        :summary="
          anthropicCountTokensFallbackOptions.find(
            (opt) => opt.value === anthropicCountTokensFallbackMode
          )?.label ?? ''
        "
        :persistent-summary="true"
        :test-id="`${mode}-anthropic-count-tokens-fallback`"
      >
        <template #control>
          <div class="w-44 max-w-full sm:w-52">
            <Select
              v-model="anthropicCountTokensFallbackMode"
              :options="anthropicCountTokensFallbackOptions"
            />
          </div>
        </template>
      </SettingRow>
    </div>

    <!-- Anthropic API Key: Web Search Emulation (hidden when global disabled) -->
    <div v-if="showWebSearchEmulation">
      <SettingRow
        :label="t('admin.accounts.anthropic.webSearchEmulation')"
        :hint="t('admin.accounts.anthropic.webSearchEmulationDesc')"
        :on="webSearchEmulationMode !== 'default'"
        :summary="
          webSearchEmulationMode === 'enabled'
            ? t('admin.accounts.anthropic.webSearchEnabled')
            : webSearchEmulationMode === 'disabled'
              ? t('admin.accounts.anthropic.webSearchDisabled')
              : t('admin.accounts.anthropic.webSearchDefault')
        "
        :persistent-summary="true"
      >
        <template #control>
          <div class="w-28">
            <Select
              v-model="webSearchEmulationMode"
              :options="[
                { value: 'default', label: t('admin.accounts.anthropic.webSearchDefault') },
                { value: 'enabled', label: t('admin.accounts.anthropic.webSearchEnabled') },
                { value: 'disabled', label: t('admin.accounts.anthropic.webSearchDisabled') }
              ]"
            />
          </div>
        </template>
      </SettingRow>
    </div>

    <!-- Codex CLI Only -->
    <div v-if="showCodexCLIOnly">
      <SettingRow
        :label="t('admin.accounts.openai.codexCLIOnly')"
        :hint="t('admin.accounts.openai.codexCLIOnlyDesc')"
        :on="codexCLIOnlyEnabled"
        :summary="
          codexCLIOnlyEnabled
            ? codexCLIOnlyAppServerEnabled
              ? t('admin.accounts.openai.codexCLIOnlyAppServer')
              : ''
            : ''
        "
      >
        <template #control>
          <Toggle v-model="codexCLIOnlyEnabled" />
        </template>
        <template #fields>
          <HintFormField
            v-if="codexCLIOnlyEnabled"
            :label="t('admin.accounts.openai.codexCLIOnlyAppServer')"
            :hint="t('admin.accounts.openai.codexCLIOnlyAppServerDesc')"
            class="flex items-center justify-between gap-4"
          >
            <Toggle v-model="codexCLIOnlyAppServerEnabled" />
          </HintFormField>
        </template>
      </SettingRow>
    </div>

    <!-- Codex Request Compression (zstd) -->
    <div v-if="showCodexRequestCompression">
      <SettingRow
        :label="t('admin.accounts.openai.codexRequestCompression')"
        :hint="t('admin.accounts.openai.codexRequestCompressionDesc')"
        :on="codexRequestCompressionEnabled"
      >
        <template #control>
          <Toggle
            v-model="codexRequestCompressionEnabled"
            :data-testid="`${mode}-codex-request-compression-toggle`"
          />
        </template>
      </SettingRow>
    </div>

    <!-- Edit-only slot: Codex 292 turn tickets -->
    <slot name="codex-turn-tickets" />

    <!-- Codex 指纹收敛模式（仅 OpenAI OAuth） -->
    <div v-if="showCodexFingerprintMode">
      <SettingRow
        :label="t('admin.accounts.openai.codexFingerprintMode')"
        :hint="t('admin.accounts.openai.codexFingerprintModeDesc')"
        :on="codexFingerprintMode !== 'off'"
        :summary="
          codexFingerprintModeOptions.find((option) => option.value === codexFingerprintMode)
            ?.label ?? ''
        "
        :persistent-summary="true"
      >
        <template #control>
          <div class="w-44">
            <Select
              v-model="codexFingerprintMode"
              :data-testid="`${mode}-codex-fingerprint-mode-select`"
              :options="codexFingerprintModeOptions"
            />
          </div>
        </template>
      </SettingRow>
    </div>

    <!-- OpenAI Compact 能力配置 -->
    <div v-if="showOpenAICompact">
      <SettingRow
        :label="t('admin.accounts.openai.compactMode')"
        :hint="t('admin.accounts.openai.compactModeDesc')"
        :on="openAICompactMode !== 'auto'"
        :summary="
          openAICompactModeOptions.find((option) => option.value === openAICompactMode)?.label ?? ''
        "
        :persistent-summary="true"
      >
        <template #control>
          <div class="w-40">
            <Select v-model="openAICompactMode" :options="openAICompactModeOptions" />
          </div>
        </template>
        <template #fields>
          <div class="space-y-3">
            <div
              v-if="openAICompactStatusKey"
              class="rounded-lg bg-elevated px-3 py-2 text-xs text-toned"
            >
              <span class="font-medium">{{ t(openAICompactStatusKey) }}</span>
              <span v-if="openAICompactLastCheckedText" class="ml-2 text-muted">
                {{ t('admin.accounts.openai.compactLastChecked') }}:
                {{ openAICompactLastCheckedText }}
              </span>
            </div>
            <div>
              <label class="mb-2 block text-sm font-medium text-default">
                {{ t('admin.accounts.openai.compactModelMapping') }}
                <HelpTooltip
                  trigger="auto"
                  :aria-label="t('admin.accounts.openai.compactModelMapping')"
                >
                  <span class="block">{{
                    t('admin.accounts.openai.compactModelMappingDesc')
                  }}</span>
                </HelpTooltip>
              </label>
              <div v-if="openAICompactModelMappings.length > 0" class="mb-3 space-y-2">
                <div
                  v-for="(mapping, index) in openAICompactModelMappings"
                  :key="getOpenAICompactModelMappingKey(mapping)"
                  class="flex items-center gap-2"
                >
                  <UInput
                    v-model="mapping.from"
                    type="text"
                    :placeholder="t('admin.accounts.fromModel')"
                    class="flex-1"
                  />
                  <span class="text-muted">→</span>
                  <UInput
                    v-model="mapping.to"
                    type="text"
                    :placeholder="t('admin.accounts.toModel')"
                    class="flex-1"
                  />
                  <UButton
                    color="error"
                    variant="ghost"
                    square
                    size="sm"
                    icon="i-kubai-trash"
                    :aria-label="t('admin.accounts.formActions.remove')"
                    type="button"
                    @click="emit('remove-openai-compact-mapping', index)"
                  />
                </div>
              </div>
              <UButton
                color="neutral"
                variant="outline"
                type="button"
                class="text-sm"
                @click="emit('add-openai-compact-mapping')"
              >
                + {{ t('admin.accounts.addMapping') }}
              </UButton>
            </div>
          </div>
        </template>
      </SettingRow>
    </div>

    <!-- OpenAI 多模态输入能力探测与分流 -->
    <div v-if="showOpenAIMultimodal">
      <SettingRow
        :label="t('admin.accounts.openai.multimodalMode')"
        :hint="t('admin.accounts.openai.multimodalModeDesc')"
        :on="openAIMultimodalMode !== 'auto' || !openAIMultimodalAutoProbeEnabled"
        :summary="
          openAIMultimodalModeOptions.find((option) => option.value === openAIMultimodalMode)
            ?.label ?? ''
        "
        :persistent-summary="true"
      >
        <template #control>
          <div class="w-40">
            <Select
              v-model="openAIMultimodalMode"
              :options="openAIMultimodalModeOptions"
              :data-testid="`${mode}-openai-multimodal-mode-select`"
            />
          </div>
        </template>
        <template #fields>
          <div class="space-y-3">
            <HintFormField
              v-if="openAIMultimodalMode === 'auto'"
              :label="t('admin.accounts.openai.multimodalAutoProbe')"
              :hint="t('admin.accounts.openai.multimodalAutoProbeDesc')"
              class="flex items-center justify-between gap-4"
            >
              <Toggle
                v-model="openAIMultimodalAutoProbeEnabled"
                :data-testid="`${mode}-openai-multimodal-auto-probe-toggle`"
              />
            </HintFormField>

            <div
              v-if="mode === 'edit' && openAIMultimodalStatusKey"
              class="flex flex-wrap items-center justify-between gap-2 rounded-lg bg-elevated px-3 py-2 text-xs text-toned"
              data-testid="edit-openai-multimodal-status"
            >
              <div class="min-w-0 space-y-1">
                <div class="flex flex-wrap items-center gap-2">
                  <span
                    class="size-2 shrink-0 rounded-full"
                    :class="
                      openAIMultimodalSupportedState === 'supported'
                        ? 'bg-emerald-500'
                        : openAIMultimodalSupportedState === 'unsupported'
                          ? 'bg-amber-500'
                          : 'bg-zinc-400 dark:bg-zinc-500'
                    "
                    aria-hidden="true"
                  />
                  <span class="font-medium">{{ t(openAIMultimodalStatusKey) }}</span>
                  <span v-if="openAIMultimodalLastCheckedText" class="text-muted">
                    {{ t('admin.accounts.openai.multimodalLastChecked') }}:
                    {{ openAIMultimodalLastCheckedText }}
                  </span>
                  <span v-if="openAIMultimodalNextProbeText" class="text-muted">
                    {{ t('admin.accounts.openai.multimodalNextProbe') }}:
                    {{ openAIMultimodalNextProbeText }}
                  </span>
                </div>
                <p
                  v-if="openAIMultimodalLastError"
                  class="truncate text-[11px] text-amber-600 dark:text-amber-400"
                  :title="openAIMultimodalLastError"
                >
                  {{ openAIMultimodalLastError }}
                </p>
              </div>
              <UButton
                v-if="showOpenAIMultimodalProbeButton"
                color="neutral"
                variant="outline"
                size="xs"
                type="button"
                icon="i-kubai-scan-search"
                :loading="openAIMultimodalProbing"
                :disabled="openAIMultimodalProbing"
                data-testid="edit-openai-multimodal-probe-btn"
                @click="emit('probe-openai-multimodal')"
              >
                {{
                  openAIMultimodalProbing
                    ? t('admin.accounts.openai.multimodalProbing')
                    : t('admin.accounts.openai.multimodalProbeNow')
                }}
              </UButton>
            </div>
          </div>
        </template>
      </SettingRow>
    </div>
  </SettingGroup>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import SettingGroup from '@/components/common/SettingGroup.vue'
import SettingRow from '@/components/common/SettingRow.vue'
import Toggle from '@/components/common/Toggle.vue'
import Select from '@/components/common/Select.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import HintFormField from '@/components/common/HintFormField.vue'
import OpenAIImageSizeTiersField from '@/components/account/OpenAIImageSizeTiersField.vue'
import {
  OPENAI_IMAGE_SIZE_TIERS,
  type OpenAIImageSizeTier
} from '@/components/account/openaiImageSizeTiers'
import {
  OPENAI_WS_MODE_CTX_POOL,
  OPENAI_WS_MODE_HTTP_BRIDGE,
  OPENAI_WS_MODE_OFF,
  OPENAI_WS_MODE_PASSTHROUGH,
  resolveOpenAIWSModeConcurrencyHintKey,
  type OpenAIWSMode
} from '@/utils/openaiWsMode'
import type {
  OpenAICompactMode,
  OpenAIEndpointCapability,
  OpenAIMultimodalMode,
  OpenAIResponsesMode,
  OpenAIVideoReadBridgeMode
} from '@/types'
import type {
  AccountModelMapping,
  AnthropicAPIKeyAuthScheme,
  AnthropicCountTokensFallbackMode,
  CodexFingerprintMode
} from './useAccountFormPayload'

const props = withDefaults(
  defineProps<{
    mode: 'create' | 'edit'
    showInterceptWarmup?: boolean
    showOpenAIPassthrough?: boolean
    showOpenAIFlattenNamespaces?: boolean
    showOpenAIWSMode?: boolean
    showOpenAIResponsesMode?: boolean
    showOpenAIImagesUrlToB64Json?: boolean
    showOpenAIImageSizeTiers?: boolean
    showAnthropicAPIKeySettings?: boolean
    showWebSearchEmulation?: boolean
    showCodexCLIOnly?: boolean
    showCodexRequestCompression?: boolean
    showCodexFingerprintMode?: boolean
    showCodexVideoReadBridge?: boolean
    showOpenAICompact?: boolean
    showOpenAIMultimodal?: boolean
    hasExtraSlots?: boolean
    openAIEndpointCapabilities: OpenAIEndpointCapability[]
    openAIEndpointCapabilityOptions: Array<{ value: OpenAIEndpointCapability; label: string }>
    openAITextGenerationCapabilityEnabled: boolean
    openAIResponsesStatusKey?: string
    openAICompactModelMappings: AccountModelMapping[]
    getOpenAICompactModelMappingKey: (mapping: AccountModelMapping) => string
    openAICompactStatusKey?: string
    openAICompactLastCheckedText?: string
    openAIMultimodalStatusKey?: string
    openAIMultimodalSupportedState?: 'supported' | 'unsupported' | 'unknown'
    openAIMultimodalLastCheckedText?: string
    openAIMultimodalNextProbeText?: string
    openAIMultimodalLastError?: string
    openAIMultimodalProbing?: boolean
    showOpenAIMultimodalProbeButton?: boolean
  }>(),
  {
    showInterceptWarmup: false,
    showOpenAIPassthrough: false,
    showOpenAIFlattenNamespaces: false,
    showOpenAIWSMode: false,
    showOpenAIResponsesMode: false,
    showOpenAIImagesUrlToB64Json: false,
    showOpenAIImageSizeTiers: false,
    showAnthropicAPIKeySettings: false,
    showWebSearchEmulation: false,
    showCodexCLIOnly: false,
    showCodexRequestCompression: false,
    showCodexFingerprintMode: false,
    showCodexVideoReadBridge: false,
    showOpenAICompact: false,
    showOpenAIMultimodal: false,
    hasExtraSlots: false,
    openAIMultimodalSupportedState: 'unknown',
    openAIMultimodalProbing: false,
    showOpenAIMultimodalProbeButton: true
  }
)

const interceptWarmupRequests = defineModel<boolean>('interceptWarmupRequests', { default: false })
const openaiPassthroughEnabled = defineModel<boolean>('openaiPassthroughEnabled', {
  default: false
})
const openaiFlattenNamespacesEnabled = defineModel<boolean>('openaiFlattenNamespacesEnabled', {
  default: false
})
const openaiResponsesWebSocketV2Mode = defineModel<OpenAIWSMode>(
  'openaiResponsesWebSocketV2Mode',
  { default: OPENAI_WS_MODE_OFF }
)
const openAIResponsesMode = defineModel<OpenAIResponsesMode>('openAIResponsesMode', {
  default: 'auto'
})
const openAIImagesUrlToB64JsonEnabled = defineModel<boolean>('openAIImagesUrlToB64JsonEnabled', {
  default: false
})
const openAIImageSizeTiers = defineModel<OpenAIImageSizeTier[]>('openAIImageSizeTiers', {
  default: () => [...OPENAI_IMAGE_SIZE_TIERS]
})
const anthropicPassthroughEnabled = defineModel<boolean>('anthropicPassthroughEnabled', {
  default: false
})
const anthropicAPIKeyAuthScheme = defineModel<AnthropicAPIKeyAuthScheme>(
  'anthropicAPIKeyAuthScheme',
  { default: 'x_api_key' }
)
const anthropicCountTokensFallbackMode = defineModel<AnthropicCountTokensFallbackMode>(
  'anthropicCountTokensFallbackMode',
  { default: 'off' }
)
const webSearchEmulationMode = defineModel<string>('webSearchEmulationMode', {
  default: 'default'
})
const codexCLIOnlyEnabled = defineModel<boolean>('codexCLIOnlyEnabled', { default: false })
const codexCLIOnlyAppServerEnabled = defineModel<boolean>('codexCLIOnlyAppServerEnabled', {
  default: false
})
const codexRequestCompressionEnabled = defineModel<boolean>('codexRequestCompressionEnabled', {
  default: false
})
const codexFingerprintMode = defineModel<CodexFingerprintMode>('codexFingerprintMode', {
  default: 'off'
})
const codexVideoReadBridgeMode = defineModel<OpenAIVideoReadBridgeMode>(
  'codexVideoReadBridgeMode',
  { default: 'auto' }
)
const openAICompactMode = defineModel<OpenAICompactMode>('openAICompactMode', { default: 'auto' })
const openAIMultimodalMode = defineModel<OpenAIMultimodalMode>('openAIMultimodalMode', {
  default: 'auto'
})
const openAIMultimodalAutoProbeEnabled = defineModel<boolean>('openAIMultimodalAutoProbeEnabled', {
  default: true
})

const emit = defineEmits<{
  'toggle-openai-endpoint-capability': [capability: OpenAIEndpointCapability]
  'add-openai-compact-mapping': []
  'remove-openai-compact-mapping': [index: number]
  'probe-openai-multimodal': []
}>()

const { t } = useI18n()

const hasAnyVisible = computed(() =>
  [
    props.showInterceptWarmup,
    props.showOpenAIPassthrough,
    props.showOpenAIFlattenNamespaces,
    props.showOpenAIWSMode,
    props.showOpenAIResponsesMode,
    props.showOpenAIImagesUrlToB64Json,
    props.showOpenAIImageSizeTiers,
    props.showAnthropicAPIKeySettings,
    props.showWebSearchEmulation,
    props.showCodexCLIOnly,
    props.showCodexRequestCompression,
    props.showCodexFingerprintMode,
    props.showCodexVideoReadBridge,
    props.showOpenAICompact,
    props.showOpenAIMultimodal,
    props.hasExtraSlots
  ].some(Boolean)
)

const openAIWSModeOptions = computed(() => [
  { value: OPENAI_WS_MODE_OFF, label: t('admin.accounts.openai.wsModeOff') },
  { value: OPENAI_WS_MODE_CTX_POOL, label: t('admin.accounts.openai.wsModeCtxPool') },
  { value: OPENAI_WS_MODE_PASSTHROUGH, label: t('admin.accounts.openai.wsModePassthrough') },
  { value: OPENAI_WS_MODE_HTTP_BRIDGE, label: t('admin.accounts.openai.wsModeHttpBridge') }
])

const openAIWSModeConcurrencyHintKey = computed(() =>
  resolveOpenAIWSModeConcurrencyHintKey(openaiResponsesWebSocketV2Mode.value)
)

const openAIResponsesModeOptions = computed(() => [
  { value: 'auto', label: t('admin.accounts.openai.responsesModeAuto') },
  { value: 'force_responses', label: t('admin.accounts.openai.responsesModeForceResponses') },
  {
    value: 'force_chat_completions',
    label: t('admin.accounts.openai.responsesModeForceChatCompletions')
  }
])

const codexFingerprintModeOptions = computed(() => [
  { value: 'off' as CodexFingerprintMode, label: t('admin.accounts.openai.codexFingerprintOff') },
  {
    value: 'device' as CodexFingerprintMode,
    label: t('admin.accounts.openai.codexFingerprintDevice')
  },
  {
    value: 'session' as CodexFingerprintMode,
    label: t('admin.accounts.openai.codexFingerprintSession')
  },
  { value: 'full' as CodexFingerprintMode, label: t('admin.accounts.openai.codexFingerprintFull') }
])

const codexVideoReadBridgeModeOptions = computed(() => [
  { value: 'auto' as OpenAIVideoReadBridgeMode, label: t('admin.accounts.openai.codexVideoReadBridgeAuto') },
  {
    value: 'force_on' as OpenAIVideoReadBridgeMode,
    label: t('admin.accounts.openai.codexVideoReadBridgeForceOn')
  },
  {
    value: 'force_off' as OpenAIVideoReadBridgeMode,
    label: t('admin.accounts.openai.codexVideoReadBridgeForceOff')
  }
])

const openAICompactModeOptions = computed(() => [
  { value: 'auto', label: t('admin.accounts.openai.compactModeAuto') },
  { value: 'force_on', label: t('admin.accounts.openai.compactModeForceOn') },
  { value: 'force_off', label: t('admin.accounts.openai.compactModeForceOff') }
])

const openAIMultimodalModeOptions = computed(() => [
  { value: 'auto', label: t('admin.accounts.openai.multimodalModeAuto') },
  { value: 'force_on', label: t('admin.accounts.openai.multimodalModeForceOn') },
  { value: 'force_off', label: t('admin.accounts.openai.multimodalModeForceOff') }
])

const anthropicCountTokensFallbackOptions = computed(() => [
  {
    value: 'off' as AnthropicCountTokensFallbackMode,
    label: t('admin.accounts.anthropic.countTokensRateLimitFallbackOff')
  },
  {
    value: 'local_estimate' as AnthropicCountTokensFallbackMode,
    label: t('admin.accounts.anthropic.countTokensRateLimitFallbackLocalEstimate')
  },
  {
    value: 'return_404' as AnthropicCountTokensFallbackMode,
    label: t('admin.accounts.anthropic.countTokensRateLimitFallbackReturn404')
  },
  {
    value: 'local_only' as AnthropicCountTokensFallbackMode,
    label: t('admin.accounts.anthropic.countTokensRateLimitFallbackLocalOnly')
  }
])
</script>
