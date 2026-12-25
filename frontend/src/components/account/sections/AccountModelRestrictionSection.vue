<template>
  <div class="pt-2">
    <label class="mb-1.5 flex items-center text-sm font-medium text-default">
      <span>{{ t('admin.accounts.modelRestriction') }}</span>
      <HelpTooltip
        v-if="!disabledByPassthrough && (mappingOnly || mode === 'mapping')"
        trigger="auto"
        :content="t('admin.accounts.mapRequestModels')"
        :aria-label="t('admin.accounts.modelMapping')"
      />
    </label>

    <UAlert
      v-if="disabledByPassthrough"
      color="warning"
      variant="subtle"
      icon="i-kubai-triangle-alert"
      :description="t('admin.accounts.openai.modelRestrictionDisabledByPassthrough')"
      class="mb-3"
    />

    <template v-else>
      <!-- Mode Toggle (hidden for mapping-only platforms like Antigravity) -->
      <div v-if="!mappingOnly" class="mb-4 flex gap-1 rounded-lg bg-elevated p-1">
        <UButton
          :color="mode === 'whitelist' ? 'primary' : 'neutral'"
          :variant="mode === 'whitelist' ? 'solid' : 'ghost'"
          size="sm"
          :icon="showModeIcons ? 'i-kubai-circle-check' : undefined"
          block
          class="flex-1"
          type="button"
          @click="mode = 'whitelist'"
        >{{ t('admin.accounts.modelWhitelist') }}</UButton>
        <UButton
          :color="mode === 'mapping' ? 'primary' : 'neutral'"
          :variant="mode === 'mapping' ? 'solid' : 'ghost'"
          size="sm"
          :icon="showModeIcons ? 'i-kubai-arrow-left-right' : undefined"
          block
          class="flex-1"
          type="button"
          @click="mode = 'mapping'"
        >{{ t('admin.accounts.modelMapping') }}</UButton>
      </div>

      <!-- Whitelist Mode -->
      <div v-if="!mappingOnly && mode === 'whitelist'">
        <ModelWhitelistSelector
          v-model="allowedModels"
          :platform="platform"
          :account-id="accountId"
          :sync-credentials="syncCredentials"
          :sync-blocked-reason="syncBlockedReason"
          :sync-upstream-models-fn="syncUpstreamModelsFn"
          :sync-upstream-preview-fn="syncUpstreamPreviewFn"
          @upstream-models="emit('upstream-models', $event)"
          @upstream-synced="emit('upstream-synced')"
        />
        <slot name="whitelist-after" />
        <p class="text-xs text-muted">
          {{ t('admin.accounts.selectedModels', { count: allowedModels.length }) }}
          <span v-if="allowedModels.length === 0 && (!showHiddenMappingsHint || mappings.length === 0)">{{
            t('admin.accounts.supportsAllModels')
          }}</span>
        </p>
        <p v-if="showHiddenMappingsHint && mappings.length > 0" class="text-xs text-warning">
          {{ t('admin.accounts.hiddenMappingsHint', { count: mappings.length }) }}
        </p>
      </div>

      <!-- Mapping Mode -->
      <div v-else :class="compactVariant ? 'space-y-3' : undefined">
        <ModelWhitelistSelector
          sync-only
          :model-value="mappingFromKeys"
          :platform="platform"
          :account-id="accountId"
          :sync-credentials="syncCredentials"
          :sync-blocked-reason="syncBlockedReason"
          :sync-upstream-models-fn="syncUpstreamModelsFn"
          :sync-upstream-preview-fn="syncUpstreamPreviewFn"
          @upstream-models="emit('upstream-models', $event)"
        />

        <div v-if="mappings.length > 0" :class="compactVariant ? 'space-y-2' : 'mb-3 space-y-2'">
          <div
            v-for="(mapping, index) in mappings"
            :key="keyPrefix + getMappingKey(mapping, index)"
            :class="validateWildcards ? 'space-y-1' : undefined"
          >
            <div class="flex items-center gap-2">
              <UInput
                v-model="mapping.from"
                type="text"
                :placeholder="compactVariant ? t('admin.accounts.fromModel') : t('admin.accounts.requestModel')"
                :color="validateWildcards && !isValidWildcardPattern(mapping.from) ? 'error' : undefined"
                :highlight="validateWildcards && !isValidWildcardPattern(mapping.from)"
                class="flex-1"
              />
              <span v-if="compactVariant" class="text-muted">→</span>
              <UIcon v-else name="i-kubai-arrow-right" class="size-4 flex-shrink-0 text-muted" />
              <UInput
                v-model="mapping.to"
                type="text"
                :placeholder="compactVariant ? t('admin.accounts.toModel') : t('admin.accounts.actualModel')"
                :color="validateWildcards && mapping.to.includes('*') ? 'error' : undefined"
                :highlight="validateWildcards && mapping.to.includes('*')"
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
                @click="emit('remove-mapping', index)"
              />
            </div>
            <template v-if="validateWildcards">
              <p v-if="!isValidWildcardPattern(mapping.from)" class="text-xs text-error">
                {{ t('admin.accounts.wildcardOnlyAtEnd') }}
              </p>
              <p v-if="mapping.to.includes('*')" class="text-xs text-error">
                {{ t('admin.accounts.targetNoWildcard') }}
              </p>
            </template>
          </div>
        </div>

        <UButton
          v-if="compactVariant"
          color="neutral"
          variant="outline"
          type="button"
          class="text-sm"
          @click="emit('add-mapping')"
        >
          + {{ t('admin.accounts.addMapping') }}
        </UButton>
        <UButton
          v-else
          color="neutral"
          variant="soft"
          block
          icon="i-kubai-plus"
          class="mb-3"
          type="button"
          @click="emit('add-mapping')"
        >{{ t('admin.accounts.addMapping') }}</UButton>

        <div class="flex flex-wrap gap-2">
          <UButton
            v-for="preset in presets"
            :key="keyPrefix + (preset.label || preset.from)"
            color="neutral"
            variant="soft"
            size="xs"
            type="button"
            @click="emit('add-preset-mapping', preset.from, preset.to)"
          >
            + {{ preset.label }}
          </UButton>
        </div>
      </div>
    </template>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import ModelWhitelistSelector from '@/components/account/ModelWhitelistSelector.vue'
import { isValidWildcardPattern } from '@/composables/useModelWhitelist'
import type { AccountModelMapping } from './useAccountFormPayload'

withDefaults(
  defineProps<{
    platform: string
    accountId?: number
    mappings: AccountModelMapping[]
    mappingFromKeys: string[]
    presets: Array<{ label: string; from: string; to: string }>
    getMappingKey: (mapping: AccountModelMapping, index: number) => string | number
    syncCredentials?: {
      platform: string
      type: string
      base_url?: string
      account_id?: string
      api_key: string
      api_protocol?: string
      api_base_urls?: Record<string, string>
    }
    syncBlockedReason?: string
    syncUpstreamModelsFn?: (accountId: number) => Promise<any>
    syncUpstreamPreviewFn?: (params: any) => Promise<any>
    mappingOnly?: boolean
    validateWildcards?: boolean
    disabledByPassthrough?: boolean
    showModeIcons?: boolean
    showHiddenMappingsHint?: boolean
    compactVariant?: boolean
    keyPrefix?: string
  }>(),
  {
    mappingOnly: false,
    validateWildcards: false,
    disabledByPassthrough: false,
    showModeIcons: false,
    showHiddenMappingsHint: false,
    compactVariant: false,
    keyPrefix: ''
  }
)

const mode = defineModel<'whitelist' | 'mapping'>('mode', { default: 'whitelist' })
const allowedModels = defineModel<string[]>('allowedModels', { default: () => [] })

const emit = defineEmits<{
  'upstream-models': [models: string[]]
  'upstream-synced': []
  'add-mapping': []
  'remove-mapping': [index: number]
  'add-preset-mapping': [from: string, to: string]
}>()

const { t } = useI18n()
</script>
