<template>
  <SettingGroup :title="t('admin.accounts.formSections.errors')">
    <SettingRow
      :label="t('admin.accounts.poolMode')"
      :hint="t('admin.accounts.poolModeHint')"
      :on="poolModeEnabled"
      :summary="poolModeEnabled ? `${t('admin.accounts.poolModeRetryCount')} ${poolModeRetryCount}` : ''"
    >
      <template #control>
        <Toggle
          v-model="poolModeEnabled"
          data-testid="account-pool-mode-toggle"
          :aria-label="t('admin.accounts.poolMode')"
        />
      </template>
      <template #fields>
        <UAlert
          v-if="poolModeEnabled"
          color="neutral"
          variant="subtle"
          icon="i-lucide-info"
          :description="t('admin.accounts.poolModeInfo')"
        />
        <div v-show="poolModeEnabled" class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <HintFormField
            v-if="poolModeEnabled"
            :label="t('admin.accounts.poolModeRetryCount')"
            :hint="
              t('admin.accounts.poolModeRetryCountHint', {
                default: DEFAULT_POOL_MODE_RETRY_COUNT,
                max: MAX_POOL_MODE_RETRY_COUNT
              })
            "
          >
            <UInput
              v-model.number="poolModeRetryCount"
              type="number"
              min="0"
              :max="MAX_POOL_MODE_RETRY_COUNT"
              step="1"
              class="w-full"
            />
          </HintFormField>
          <HintFormField
            v-if="poolModeEnabled"
            :label="t('admin.accounts.poolModeRetryStatusCodes')"
            :hint="
              t('admin.accounts.poolModeRetryStatusCodesHint', {
                default: DEFAULT_POOL_MODE_RETRY_STATUS_CODES.join(', ')
              })
            "
          >
            <UInput
              v-model="poolModeRetryStatusCodesInput"
              type="text"
              :placeholder="DEFAULT_POOL_MODE_RETRY_STATUS_CODES.join(', ')"
              class="w-full"
            />
          </HintFormField>
        </div>
      </template>
    </SettingRow>

    <!-- Custom Error Codes Section -->
    <template v-if="showCustomErrorCodes">
      <SettingRow
        :label="t('admin.accounts.customErrorCodes')"
        :hint="t('admin.accounts.customErrorCodesHint')"
        :on="customErrorCodesEnabled"
        :summary="
          customErrorCodesEnabled && selectedErrorCodes.length
            ? selectedErrorCodes.slice().sort((a, b) => a - b).join(', ')
            : ''
        "
      >
        <template #control>
          <Toggle v-model="customErrorCodesEnabled" />
        </template>
      </SettingRow>

      <div v-if="customErrorCodesEnabled" class="space-y-3 pb-3 ps-4">
        <UAlert
          color="warning"
          variant="subtle"
          icon="i-lucide-triangle-alert"
          :description="t('admin.accounts.customErrorCodesWarning')"
        />

        <!-- Error Code Buttons -->
        <div class="flex flex-wrap gap-2">
          <UButton
            v-for="code in commonErrorCodes"
            :key="code.value"
            :color="selectedErrorCodes.includes(code.value) ? 'error' : 'neutral'"
            :variant="selectedErrorCodes.includes(code.value) ? 'soft' : 'outline'"
            size="sm"
            type="button"
            @click="emit('toggle-error-code', code.value)"
          >{{ code.value }} {{ code.label }}</UButton>
        </div>

        <!-- Manual input -->
        <div class="flex items-center gap-2">
          <UInput
            v-model.number="customErrorCodeInput"
            type="number"
            min="100"
            max="599"
            :placeholder="t('admin.accounts.enterErrorCode')"
            @keyup.enter="emit('add-custom-error-code')"
            class="flex-1"
          />
          <UButton
            color="neutral"
            variant="outline"
            type="button"
            @click="emit('add-custom-error-code')"
            class="px-3"
          >
            <UIcon name="i-lucide-plus" class="size-4" />
          </UButton>
        </div>

        <!-- Selected codes summary -->
        <div class="flex flex-wrap gap-1.5">
          <span
            v-for="code in [...selectedErrorCodes].sort((a, b) => a - b)"
            :key="code"
            class="inline-flex items-center gap-1 rounded-full bg-error/10 px-2.5 py-0.5 text-sm font-medium text-error"
          >
            {{ code }}
            <UButton
              color="neutral"
              variant="link"
              square
              size="xs"
              icon="i-lucide-x"
              :aria-label="t('admin.accounts.formActions.remove')"
              class="-me-1 p-0"
              type="button"
              @click="emit('remove-error-code', code)"
            />
          </span>
          <span v-if="selectedErrorCodes.length === 0" class="text-xs text-muted">
            {{ t('admin.accounts.noneSelectedUsesDefault') }}
          </span>
        </div>
      </div>
    </template>
  </SettingGroup>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import SettingGroup from '@/components/common/SettingGroup.vue'
import SettingRow from '@/components/common/SettingRow.vue'
import Toggle from '@/components/common/Toggle.vue'
import HintFormField from '@/components/common/HintFormField.vue'
import { commonErrorCodes } from '@/composables/useModelWhitelist'
import {
  DEFAULT_POOL_MODE_RETRY_COUNT,
  DEFAULT_POOL_MODE_RETRY_STATUS_CODES,
  MAX_POOL_MODE_RETRY_COUNT
} from './useAccountFormPayload'

withDefaults(
  defineProps<{
    showCustomErrorCodes?: boolean
    selectedErrorCodes?: number[]
  }>(),
  {
    showCustomErrorCodes: true,
    selectedErrorCodes: () => []
  }
)

const poolModeEnabled = defineModel<boolean>('poolModeEnabled', { required: true })
const poolModeRetryCount = defineModel<number>('poolModeRetryCount', { required: true })
const poolModeRetryStatusCodesInput = defineModel<string>('poolModeRetryStatusCodesInput', {
  required: true
})
const customErrorCodesEnabled = defineModel<boolean>('customErrorCodesEnabled', { default: false })
const customErrorCodeInput = defineModel<number | null>('customErrorCodeInput', { default: null })

const emit = defineEmits<{
  'toggle-error-code': [code: number]
  'add-custom-error-code': []
  'remove-error-code': [code: number]
}>()

const { t } = useI18n()
</script>
