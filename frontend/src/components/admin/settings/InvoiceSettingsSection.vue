<template>
  <SettingsSection
    id="settings-invoice"
    :title="t('admin.settings.invoice.title')"
    :description="t('admin.settings.invoice.description')"
  >
    <template #actions>
      <UButton
        color="neutral"
        variant="outline"
        icon="i-kubai-activity"
        class="h-10 rounded-xl"
        :loading="checkingStatus"
        :disabled="checkingStatus || disabled"
        @click="checkUpstreamStatus"
      >
        {{ t('admin.settings.invoice.checkConnection') }}
      </UButton>
    </template>

    <SettingPanel>
      <SettingGroup>
        <SettingRow
          :label="t('admin.settings.invoice.enabled')"
          :hint="t('admin.settings.invoice.enabledHint')"
          :on="modelValue.invoice_enabled"
        >
          <template #control>
            <Toggle
              :model-value="modelValue.invoice_enabled"
              @update:model-value="updateField('invoice_enabled', $event)"
            />
          </template>
        </SettingRow>

        <SettingRow
          :label="t('admin.settings.invoice.apiBaseUrl')"
          :hint="t('admin.settings.invoice.apiBaseUrlHint')"
          :on="true"
          :in-summary="false"
          persistent-summary
          :summary="modelValue.invoice_api_base_url ? t('common.settingsSummary.configured') : t('common.settingsSummary.notSet')"
        >
          <template #fields>
            <UInput
              :model-value="modelValue.invoice_api_base_url"
              class="w-full font-mono text-sm"
              :ui="{ base: 'h-10 rounded-xl' }"
              placeholder="https://invoice.example.com"
              @update:model-value="updateField('invoice_api_base_url', String($event))"
            />
          </template>
        </SettingRow>

        <SettingRow
          :label="t('admin.settings.invoice.apiKey')"
          :hint="t('admin.settings.invoice.apiKeyHint')"
          :on="true"
          :in-summary="false"
          persistent-summary
          :summary="modelValue.invoice_clear_api_key ? t('admin.settings.invoice.clearApiKeyPending') : (apiKeyConfigured ? t('common.settingsSummary.configured') : t('common.settingsSummary.notSet'))"
        >
          <template #fields>
            <div class="flex w-full flex-wrap items-center gap-2">
              <UInput
                :model-value="modelValue.invoice_api_key"
                type="password"
                autocomplete="new-password"
                class="min-w-0 flex-1 basis-56 font-mono text-sm"
                :ui="{ base: 'h-10 rounded-xl' }"
                :placeholder="apiKeyConfigured ? t('admin.settings.invoice.apiKeyConfiguredPlaceholder') : t('admin.settings.invoice.apiKeyPlaceholder')"
                @update:model-value="handleApiKeyInput(String($event))"
              />
              <UBadge
                v-if="apiKeyConfigured && !modelValue.invoice_clear_api_key"
                color="success"
                variant="subtle"
                size="sm"
                class="rounded-full px-2.5 dark:text-emerald-300"
              >
                {{ t('common.settingsSummary.configured') }}
              </UBadge>
              <UButton
                v-if="apiKeyConfigured && !modelValue.invoice_clear_api_key"
                color="error"
                variant="soft"
                size="sm"
                icon="i-kubai-trash"
                class="h-10 rounded-xl px-3 dark:bg-rose-500/15 dark:text-rose-300 dark:hover:bg-rose-500/25"
                :disabled="disabled"
                @click="toggleClearApiKey(true)"
              >
                {{ t('admin.settings.invoice.clearApiKey') }}
              </UButton>
              <template v-else-if="apiKeyConfigured && modelValue.invoice_clear_api_key">
                <UBadge color="warning" variant="subtle" size="sm" class="rounded-full px-2.5 dark:text-amber-300">
                  {{ t('admin.settings.invoice.clearApiKeyPending') }}
                </UBadge>
                <UButton
                  color="neutral"
                  variant="outline"
                  size="sm"
                  class="h-10 rounded-xl px-3"
                  :disabled="disabled"
                  @click="toggleClearApiKey(false)"
                >
                  {{ t('admin.settings.invoice.undoClearApiKey') }}
                </UButton>
              </template>
            </div>
          </template>
        </SettingRow>

        <SettingRow
          :label="t('admin.settings.invoice.surchargePercent')"
          :hint="t('admin.settings.invoice.surchargePercentHint')"
          :on="true"
          :in-summary="false"
          persistent-summary
          :summary="`+${modelValue.invoice_fee_surcharge_percent}%`"
        >
          <template #fields>
            <UInput
              :model-value="modelValue.invoice_fee_surcharge_percent"
              type="number"
              min="0"
              max="100"
              step="0.01"
              class="w-full sm:w-44"
              :ui="{ base: 'h-10 rounded-xl' }"
              @update:model-value="updateField('invoice_fee_surcharge_percent', Number($event))"
            />
          </template>
        </SettingRow>

        <SettingRow
          :label="t('admin.settings.invoice.cnyToBalanceRate')"
          :hint="t('admin.settings.invoice.cnyToBalanceRateHint')"
          :on="true"
          :in-summary="false"
          persistent-summary
          :summary="Number(modelValue.invoice_cny_to_balance_rate) > 0 ? `1 CNY = $${modelValue.invoice_cny_to_balance_rate}` : t('admin.settings.invoice.autoOrderRatio')"
        >
          <template #fields>
            <UInput
              :model-value="modelValue.invoice_cny_to_balance_rate"
              type="number"
              min="0"
              step="0.0001"
              class="w-full sm:w-44"
              :ui="{ base: 'h-10 rounded-xl' }"
              @update:model-value="updateField('invoice_cny_to_balance_rate', Number($event))"
            />
          </template>
        </SettingRow>

        <SettingRow
          :label="t('admin.settings.invoice.defaultItem')"
          :hint="t('admin.settings.invoice.defaultItemHint')"
          :on="true"
          :in-summary="false"
          persistent-summary
          :summary="modelValue.invoice_default_item || t('admin.settings.invoice.defaultItemDefault')"
        >
          <template #fields>
            <UInput
              :model-value="modelValue.invoice_default_item"
              class="w-full sm:w-72"
              :ui="{ base: 'h-10 rounded-xl' }"
              :maxlength="200"
              :placeholder="t('admin.settings.invoice.defaultItemDefault')"
              @update:model-value="updateField('invoice_default_item', String($event))"
            />
          </template>
        </SettingRow>

        <SettingRow
          :label="t('admin.settings.invoice.minAmountCny')"
          :hint="t('admin.settings.invoice.minAmountCnyHint')"
          :on="true"
          :in-summary="false"
          persistent-summary
          :summary="`¥${Number(modelValue.invoice_min_amount_cny || 0.01).toFixed(2)}`"
        >
          <template #fields>
            <UInput
              :model-value="modelValue.invoice_min_amount_cny"
              type="number"
              min="0.01"
              step="0.01"
              class="w-full sm:w-44"
              :ui="{ base: 'h-10 rounded-xl' }"
              @update:model-value="updateField('invoice_min_amount_cny', Number($event))"
            />
          </template>
        </SettingRow>

        <SettingRow
          :label="t('admin.settings.invoice.autoApproveEnabled')"
          :hint="t('admin.settings.invoice.autoApproveEnabledHint')"
          :on="Boolean(modelValue.invoice_auto_approve_enabled)"
          :summary="modelValue.invoice_auto_approve_enabled
            ? (Number(modelValue.invoice_auto_approve_max_amount_cny) > 0
              ? t('admin.settings.invoice.autoApproveMaxAmountSummary', { amount: Number(modelValue.invoice_auto_approve_max_amount_cny).toFixed(2) })
              : t('admin.settings.invoice.autoApproveUnlimitedSummary'))
            : undefined"
          test-id="invoice-auto-approve-row"
        >
          <template #control>
            <Toggle
              :model-value="Boolean(modelValue.invoice_auto_approve_enabled)"
              data-testid="invoice-auto-approve-toggle"
              @update:model-value="updateField('invoice_auto_approve_enabled', $event)"
            />
          </template>
          <template #status>
            <div v-if="modelValue.invoice_auto_approve_enabled" class="pb-2.5">
              <UAlert
                color="warning"
                variant="subtle"
                icon="i-kubai-triangle-alert"
                :title="t('admin.settings.invoice.autoApproveWarningTitle')"
                :description="t('admin.settings.invoice.autoApproveWarningDesc')"
                class="rounded-xl"
                data-testid="invoice-auto-approve-warning"
              />
            </div>
          </template>
        </SettingRow>

        <SettingRow
          v-if="modelValue.invoice_auto_approve_enabled"
          :label="t('admin.settings.invoice.autoApproveMaxAmountCny')"
          :hint="t('admin.settings.invoice.autoApproveMaxAmountCnyHint')"
          :on="true"
          :in-summary="false"
          persistent-summary
          :summary="isAutoApproveMaxAmountInvalid
            ? '—'
            : (Number(modelValue.invoice_auto_approve_max_amount_cny) > 0
              ? `¥${Number(modelValue.invoice_auto_approve_max_amount_cny).toFixed(2)}`
              : t('admin.settings.invoice.autoApproveUnlimitedSummary'))"
          test-id="invoice-auto-approve-max-amount-row"
        >
          <template #fields>
            <div class="space-y-1.5">
              <UInput
                :model-value="modelValue.invoice_auto_approve_max_amount_cny === 0 ? undefined : modelValue.invoice_auto_approve_max_amount_cny"
                type="number"
                min="0"
                step="0.01"
                :color="isAutoApproveMaxAmountInvalid ? 'error' : undefined"
                :placeholder="t('admin.settings.invoice.autoApproveMaxAmountPlaceholder')"
                class="w-full sm:w-44"
                :ui="{ base: 'h-10 rounded-xl tabular-nums' }"
                data-testid="invoice-auto-approve-max-amount-input"
                @update:model-value="handleAutoApproveMaxAmountUpdate"
              />
              <p v-if="isAutoApproveMaxAmountInvalid" class="text-xs text-error">
                {{ t('invoice.errors.INVALID_INVOICE_AUTO_APPROVE_MAX_AMOUNT') }}
              </p>
            </div>
          </template>
        </SettingRow>

        <!-- Upstream Health & Webhook Registration Card -->
        <div class="border-t border-default pt-4">
          <div class="rounded-xl border border-default bg-elevated/50 p-4 space-y-3">
            <div class="flex flex-wrap items-center justify-between gap-2">
              <div class="flex items-center gap-2">
                <UIcon name="i-kubai-webhook" class="size-4 text-primary" />
                <span class="text-sm font-semibold text-highlighted">{{ t('admin.settings.invoice.webhookTitle') }}</span>
                <HelpTooltip
                  trigger="auto"
                  :content="t('admin.settings.invoice.webhookHint')"
                  :aria-label="t('admin.settings.invoice.webhookTitle')"
                />
              </div>
              <div class="flex flex-wrap items-center gap-2">
                <UBadge v-if="webhookSecretConfigured" color="success" variant="subtle" size="sm" class="rounded-full px-2.5 dark:text-emerald-300">
                  {{ t('admin.settings.invoice.webhookSecretReady') }}
                </UBadge>
                <UBadge v-else color="neutral" variant="subtle" size="sm" class="rounded-full px-2.5">
                  {{ t('admin.settings.invoice.webhookSecretNotSet') }}
                </UBadge>
              </div>
            </div>

            <div class="flex flex-col gap-2.5">
              <UInput
                v-model="webhookURLInput"
                class="w-full font-mono text-xs"
                :ui="{ base: 'h-10 rounded-xl' }"
                :placeholder="defaultCallbackURL"
              />
              <div class="flex flex-wrap items-center gap-2">
                <UButton
                  color="primary"
                  variant="soft"
                  size="sm"
                  icon="i-kubai-rotate-cw"
                  class="rounded-xl dark:bg-blue-500/15 dark:text-blue-300 dark:hover:bg-blue-500/25"
                  :loading="syncingWebhook"
                  :disabled="syncingWebhook || !apiKeyConfigured"
                  @click="handleSyncWebhook"
                >
                  {{ t('admin.settings.invoice.syncWebhookBtn') }}
                </UButton>
                <UButton
                  color="neutral"
                  variant="outline"
                  size="sm"
                  icon="i-kubai-send"
                  class="rounded-xl"
                  :loading="testingWebhook"
                  :disabled="testingWebhook || !webhookSecretConfigured"
                  @click="handleTestWebhook"
                >
                  {{ t('admin.settings.invoice.testWebhookBtn') }}
                </UButton>
              </div>
            </div>

            <!-- Live Upstream Status Result -->
            <div
              v-if="upstreamStatus"
              class="rounded-xl border px-3.5 py-2.5 text-xs"
              :class="
                upstreamStatus.connected
                  ? 'border-emerald-200/80 bg-emerald-50/75 text-emerald-900 dark:border-emerald-500/30 dark:bg-emerald-500/10 dark:text-emerald-200'
                  : 'border-rose-200/80 bg-rose-50/80 text-rose-800 dark:border-rose-500/30 dark:bg-rose-500/10 dark:text-rose-200'
              "
            >
              <div v-if="upstreamStatus.connected" class="flex flex-wrap items-center justify-between gap-2">
                <span class="inline-flex items-center gap-1.5 font-medium text-emerald-700 dark:text-emerald-300">
                  <UIcon name="i-kubai-circle-check" class="size-4 shrink-0" />
                  {{ t('admin.settings.invoice.connectedLabel') }}
                </span>
                <span class="tabular-nums text-emerald-950 dark:text-emerald-100">
                  {{ t('admin.settings.invoice.upstreamBalance') }}:
                  <strong>¥{{ upstreamStatus.balance || '0.00' }}</strong>
                </span>
                <span v-if="upstreamStatus.processing_days" class="text-emerald-700/85 dark:text-emerald-300/85">
                  {{ upstreamStatus.processing_days }}
                </span>
              </div>
              <div v-else class="wrap-anywhere font-medium text-rose-700 dark:text-rose-300">
                {{ upstreamStatus.error_message || t('admin.settings.invoice.disconnectedLabel') }}
              </div>
            </div>
          </div>
        </div>
      </SettingGroup>
    </SettingPanel>
  </SettingsSection>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores'
import { adminInvoicesAPI } from '@/api/admin/invoices'
import { extractApiErrorCode, extractI18nErrorMessage } from '@/utils/apiError'
import type { InvoiceUpstreamStatusResponse } from '@/types/invoice'
import SettingsSection from '@/views/admin/settings/SettingsSection.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import SettingPanel from '@/components/common/SettingPanel.vue'
import SettingGroup from '@/components/common/SettingGroup.vue'
import SettingRow from '@/components/common/SettingRow.vue'
import Toggle from '@/components/common/Toggle.vue'

export interface InvoiceSettingsFormModel {
  invoice_enabled: boolean
  invoice_api_base_url: string
  invoice_api_key: string
  invoice_clear_api_key: boolean
  invoice_fee_surcharge_percent: number
  invoice_cny_to_balance_rate: number
  invoice_default_item: string
  invoice_min_amount_cny: number
  invoice_auto_approve_enabled: boolean
  invoice_auto_approve_max_amount_cny: number
}

const props = defineProps<{
  modelValue: InvoiceSettingsFormModel
  apiKeyConfigured: boolean
  webhookSecretConfigured: boolean
  webhookUrl: string
  frontendUrl?: string
  disabled?: boolean
}>()

const emit = defineEmits<{
  (e: 'update:modelValue', value: InvoiceSettingsFormModel): void
  (e: 'webhook-synced', url: string): void
}>()

const { t } = useI18n()
const appStore = useAppStore()

const checkingStatus = ref(false)
const syncingWebhook = ref(false)
const testingWebhook = ref(false)
const upstreamStatus = ref<InvoiceUpstreamStatusResponse | null>(null)

const defaultCallbackURL = computed(() => {
  const origin = (props.frontendUrl || (typeof window !== 'undefined' ? window.location.origin : '')).replace(/\/+$/, '')
  return origin ? `${origin}/api/v1/payment/webhook/invoice` : 'https://your-domain.example.com/api/v1/payment/webhook/invoice'
})

const webhookURLInput = ref(props.webhookUrl || defaultCallbackURL.value)

watch(
  () => props.webhookUrl,
  (val) => {
    if (val) {
      webhookURLInput.value = val
    } else if (!webhookURLInput.value) {
      webhookURLInput.value = defaultCallbackURL.value
    }
  },
  { immediate: true },
)

function updateField<K extends keyof InvoiceSettingsFormModel>(key: K, value: InvoiceSettingsFormModel[K]) {
  emit('update:modelValue', {
    ...props.modelValue,
    [key]: value,
  })
}

const isAutoApproveMaxAmountInvalid = computed(() => {
  const val = Number(props.modelValue.invoice_auto_approve_max_amount_cny)
  if (!Number.isFinite(val) || val < 0) return true
  return Math.abs(val * 100 - Math.round(val * 100)) > 1e-6
})

function handleAutoApproveMaxAmountUpdate(value: string | number | null | undefined) {
  if (value === '' || value === null || value === undefined) {
    updateField('invoice_auto_approve_max_amount_cny', 0)
    return
  }
  const parsed = Number(value)
  if (!Number.isFinite(parsed)) {
    return
  }
  // Never silently coerce negative inputs to 0 (unlimited); preserve the invalid value
  // so inline validation highlights it and backend pre-validation rejects saving.
  updateField('invoice_auto_approve_max_amount_cny', parsed)
}

function handleApiKeyInput(value: string) {
  emit('update:modelValue', {
    ...props.modelValue,
    invoice_api_key: value,
    invoice_clear_api_key: value.trim() ? false : props.modelValue.invoice_clear_api_key,
  })
}

function toggleClearApiKey(clear: boolean) {
  emit('update:modelValue', {
    ...props.modelValue,
    invoice_api_key: clear ? '' : props.modelValue.invoice_api_key,
    invoice_clear_api_key: clear,
  })
}

function formatAdminInvoiceError(err: unknown): string {
  if (extractApiErrorCode(err) === 'INVOICE_NOT_CONFIGURED') {
    return t('admin.settings.invoice.notConfigured')
  }
  return extractI18nErrorMessage(err, t, 'invoice.errors', t('common.error'))
}

async function checkUpstreamStatus() {
  checkingStatus.value = true
  try {
    const res = await adminInvoicesAPI.getUpstreamStatus()
    upstreamStatus.value = res.data
    if (res.data.connected) {
      appStore.showSuccess(t('admin.settings.invoice.connectionSuccess'))
    } else if (!res.data.configured) {
      appStore.showError(t('admin.settings.invoice.notConfigured'))
    } else {
      appStore.showError(res.data.error_message || t('admin.settings.invoice.disconnectedLabel'))
    }
  } catch (err: unknown) {
    appStore.showError(formatAdminInvoiceError(err))
  } finally {
    checkingStatus.value = false
  }
}

async function handleSyncWebhook() {
  const url = webhookURLInput.value.trim() || defaultCallbackURL.value
  syncingWebhook.value = true
  try {
    const res = await adminInvoicesAPI.syncWebhook({ url, enabled: true })
    webhookURLInput.value = res.data.url || url
    emit('webhook-synced', webhookURLInput.value)
    appStore.showSuccess(t('admin.settings.invoice.webhookSyncSuccess'))
  } catch (err: unknown) {
    appStore.showError(formatAdminInvoiceError(err))
  } finally {
    syncingWebhook.value = false
  }
}

async function handleTestWebhook() {
  testingWebhook.value = true
  try {
    await adminInvoicesAPI.testWebhook()
    appStore.showSuccess(t('admin.settings.invoice.webhookTestQueued'))
  } catch (err: unknown) {
    appStore.showError(formatAdminInvoiceError(err))
  } finally {
    testingWebhook.value = false
  }
}
</script>
