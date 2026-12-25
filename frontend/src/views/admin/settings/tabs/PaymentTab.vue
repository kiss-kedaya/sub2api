<template>
  <div class="flex flex-col gap-4 sm:gap-6 lg:gap-12">
          <!-- Payment System Settings -->
          <SettingsSection id="settings-payment" :title="t('admin.settings.payment.title')">
            <template #description>
              <span>
                {{ t("admin.settings.payment.description") }}
                <a
                  :href="paymentGuideHref"
                  target="_blank"
                  rel="noopener noreferrer"
                  class="ml-2 inline-flex items-center text-primary hover:underline"
                >
                  <UIcon name="i-kubai-external-link" class="size-3.5 mr-0.5" />
                  {{ t("admin.settings.payment.configGuide") }}
                </a>
              </span>
            </template>
            <SettingPanel>
              <!-- Enable toggle -->
              <SettingGroup>
                <SettingRow
                  :label="t('admin.settings.payment.enabled')"
                  :hint="t('admin.settings.payment.enabledHint')"
                  :on="form.payment_enabled">
                  <template #control>
                    <Toggle v-model="form.payment_enabled" />
                  </template>
                </SettingRow>
                <template v-if="form.payment_enabled">
                  <SettingRow
                    :label="t('admin.settings.payment.rechargeCenterEnabled')"
                    :hint="t('admin.settings.payment.rechargeCenterEnabledHint')"
                    :on="form.payment_recharge_center_enabled">
                    <template #control>
                      <Toggle
                        v-model="form.payment_recharge_center_enabled"
                        :aria-label="t('admin.settings.payment.rechargeCenterEnabled')"
                      />
                    </template>
                  </SettingRow>
                  <!-- Product name -->
                  <SettingRow
                    :label="t('admin.settings.payment.productNamePrefix') + ' / ' + t('admin.settings.payment.productNameSuffix')"
                    :hint="t('admin.settings.payment.preview') + ': ' + (form.payment_product_name_prefix || 'Sub2API') + ' 100 ' + (form.payment_product_name_suffix || 'CNY')"
                    :on="true"
                    :in-summary="false"
                    persistent-summary
                    :summary="t('common.settingsSummary.configured')">
                    <template #fields>
                      <div class="flex gap-2">
                        <UInput v-model="form.payment_product_name_prefix" type="text" placeholder="Sub2API" :aria-label="t('admin.settings.payment.productNamePrefix')" class="w-36" />
                        <UInput v-model="form.payment_product_name_suffix" type="text" placeholder="CNY" :aria-label="t('admin.settings.payment.productNameSuffix')" class="w-28" />
                      </div>
                    </template>
                  </SettingRow>
                  <!-- Amounts -->
                  <SettingRow
                    :label="t('admin.settings.payment.minAmount')"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <UInput
                        :value="form.payment_min_amount || ''"
                        @input="form.payment_min_amount = parseFloat(($event.target as HTMLInputElement).value) || 0"
                        type="number"
                        step="0.01"
                        min="0"
                        :placeholder="t('admin.settings.payment.noLimit')"
                        class="w-40"
                      />
                    </template>
                  </SettingRow>
                  <SettingRow
                    :label="t('admin.settings.payment.maxAmount')"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <UInput
                        :value="form.payment_max_amount || ''"
                        @input="form.payment_max_amount = parseFloat(($event.target as HTMLInputElement).value) || 0"
                        type="number"
                        step="0.01"
                        min="0"
                        :placeholder="t('admin.settings.payment.noLimit')"
                        class="w-40"
                      />
                    </template>
                  </SettingRow>
                  <SettingRow
                    :label="t('admin.settings.payment.dailyLimit')"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <UInput
                        :value="form.payment_daily_limit || ''"
                        @input="form.payment_daily_limit = parseFloat(($event.target as HTMLInputElement).value) || 0"
                        type="number"
                        step="0.01"
                        min="0"
                        :placeholder="t('admin.settings.payment.noLimit')"
                        class="w-40"
                      />
                    </template>
                  </SettingRow>
                  <SettingRow
                    :label="t('admin.settings.payment.balanceRechargeMultiplier')"
                    :hint="[t('admin.settings.payment.balanceRechargeMultiplierHint'), t('admin.settings.payment.balanceRechargePreview', { usd: (Number(form.payment_balance_recharge_multiplier) || 1).toFixed(2) })]"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <UInput
                        :value="form.payment_balance_recharge_multiplier || ''"
                        @input="form.payment_balance_recharge_multiplier = parseFloat(($event.target as HTMLInputElement).value) || 1"
                        type="number"
                        step="0.01"
                        min="0.01"
                        class="w-40"
                      />
                    </template>
                  </SettingRow>
                  <SettingRow
                    :label="t('admin.settings.payment.subscriptionUsdToCnyRate')"
                    :hint="t('admin.settings.payment.subscriptionUsdToCnyRateHint')"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <UInput
                        :value="form.payment_subscription_usd_to_cny_rate || ''"
                        @input="form.payment_subscription_usd_to_cny_rate = parseFloat(($event.target as HTMLInputElement).value) || 0"
                        type="number"
                        step="0.01"
                        min="0"
                        :placeholder="t('admin.settings.payment.subscriptionUsdToCnyRateDisabled')"
                        class="w-56"
                      />
                    </template>
                  </SettingRow>
                  <SettingRow
                    :label="t('admin.settings.payment.rechargeFeeRate')"
                    :hint="[t('admin.settings.payment.rechargeFeeRateHint'), (Number(form.payment_recharge_fee_rate) || 0) > 0 ? t('admin.settings.payment.rechargeFeePreview', { fee: (Number(form.payment_recharge_fee_rate) || 0).toFixed(2) }) : '']"
                    :on="true"
                    :in-summary="false"
                    persistent-summary
                    :summary="t('common.settingsSummary.configured')">
                    <template #fields>
                      <UInput
                        :value="form.payment_recharge_fee_rate ?? ''"
                        @input="form.payment_recharge_fee_rate = Math.min(100, Math.max(0, Math.round(parseFloat(($event.target as HTMLInputElement).value || '0') * 100) / 100))"
                        type="number"
                        step="0.01"
                        min="0"
                        max="100"
                        class="w-40"
                      >
                        <template #trailing><span class="text-xs text-dimmed">%</span></template>
                      </UInput>
                    </template>
                  </SettingRow>
                  <SettingRow
                    :label="t('admin.settings.payment.orderTimeout')"
                    :hint="t('admin.settings.payment.orderTimeoutHint')"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <UInput v-model.number="form.payment_order_timeout_minutes" type="number" min="1" required class="w-40" />
                    </template>
                  </SettingRow>
                  <SettingRow
                    :label="t('admin.settings.payment.maxPendingOrders')"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <UInput v-model.number="form.payment_max_pending_orders" type="number" min="1" class="w-40" />
                    </template>
                  </SettingRow>
                  <SettingRow
                    :label="t('admin.settings.payment.loadBalanceStrategy')"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <Select v-model="form.payment_load_balance_strategy" :options="loadBalanceOptions" class="w-40" />
                    </template>
                  </SettingRow>
                  <!-- Cancel rate limit -->
                  <SettingRow
                    :label="t('admin.settings.payment.cancelRateLimit')"
                    :on="true"
                    :in-summary="false"
                    persistent-summary
                    :summary="t('common.settingsSummary.configured')">
                    <template #fields>
                      <div class="flex flex-wrap items-center gap-2 text-sm">
                        <Toggle v-model="form.payment_cancel_rate_limit_enabled" :aria-label="t('admin.settings.payment.cancelRateLimit')" />
                        <Select
                          v-model="form.payment_cancel_rate_limit_window_mode"
                          :options="cancelRateLimitModeOptions"
                          class="w-24"
                          :disabled="!form.payment_cancel_rate_limit_enabled"
                        />
                        <span :class="form.payment_cancel_rate_limit_enabled ? 'text-toned' : 'text-dimmed'">{{ t("admin.settings.payment.cancelRateLimitEvery") }}</span>
                        <UInput
                          v-model.number="form.payment_cancel_rate_limit_window"
                          type="number"
                          min="1"
                          required
                          :disabled="!form.payment_cancel_rate_limit_enabled"
                          class="w-16"
                        />
                        <Select
                          v-model="form.payment_cancel_rate_limit_unit"
                          :options="cancelRateLimitUnitOptions"
                          class="w-28"
                          :disabled="!form.payment_cancel_rate_limit_enabled"
                        />
                        <span :class="form.payment_cancel_rate_limit_enabled ? 'text-toned' : 'text-dimmed'">{{ t("admin.settings.payment.cancelRateLimitAllowMax") }}</span>
                        <UInput
                          v-model.number="form.payment_cancel_rate_limit_max"
                          type="number"
                          min="1"
                          required
                          :disabled="!form.payment_cancel_rate_limit_enabled"
                          class="w-16"
                        />
                        <span :class="form.payment_cancel_rate_limit_enabled ? 'text-toned' : 'text-dimmed'">{{ t("admin.settings.payment.cancelRateLimitTimes") }}</span>
                      </div>
                    </template>
                  </SettingRow>
                  <SettingRow
                    :label="t('admin.settings.payment.alipayForceQRCode')"
                    :hint="t('admin.settings.payment.alipayForceQRCodeHint')"
                    :on="form.payment_alipay_force_qrcode ?? false">
                    <template #control>
                      <Toggle
                        :model-value="form.payment_alipay_force_qrcode ?? false"
                        @update:model-value="form.payment_alipay_force_qrcode = $event"
                      />
                    </template>
                  </SettingRow>
                  <SettingRow
                    :label="t('admin.settings.payment.alipayMobilePrecreateDeepLink')"
                    :hint="t('admin.settings.payment.alipayMobilePrecreateDeepLinkHint')"
                    :on="form.payment_alipay_mobile_precreate_deep_link ?? false">
                    <template #control>
                      <Toggle
                        :model-value="form.payment_alipay_mobile_precreate_deep_link ?? false"
                        @update:model-value="form.payment_alipay_mobile_precreate_deep_link = $event"
                      />
                    </template>
                  </SettingRow>
                  <!-- Auto-refund review switch -->
                  <SettingRow
                    :label="t('admin.settings.payment.autoRefundEnabled')"
                    :hint="t('admin.settings.payment.autoRefundEnabledHint')"
                    :on="Boolean(form.payment_auto_refund_enabled)"
                    :summary="form.payment_auto_refund_enabled
                      ? (Number(form.payment_auto_refund_max_amount) > 0
                        ? t('admin.settings.payment.autoRefundMaxAmountSummary', { amount: Number(form.payment_auto_refund_max_amount).toFixed(2) })
                        : t('admin.settings.payment.autoRefundUnlimitedSummary'))
                      : undefined"
                    test-id="payment-auto-refund-row">
                    <template #control>
                      <Toggle
                        :model-value="Boolean(form.payment_auto_refund_enabled)"
                        :aria-label="t('admin.settings.payment.autoRefundEnabled')"
                        data-testid="payment-auto-refund-toggle"
                        @update:model-value="form.payment_auto_refund_enabled = $event"
                      />
                    </template>
                    <template #status>
                      <div v-if="form.payment_auto_refund_enabled" class="pb-2.5">
                        <UAlert
                          color="warning"
                          variant="subtle"
                          icon="i-kubai-triangle-alert"
                          :title="t('admin.settings.payment.autoRefundWarningTitle')"
                          :description="t('admin.settings.payment.autoRefundWarningDesc')"
                          class="rounded-xl"
                          data-testid="payment-auto-refund-warning"
                        />
                      </div>
                    </template>
                  </SettingRow>
                  <SettingRow
                    v-if="form.payment_auto_refund_enabled"
                    :label="t('admin.settings.payment.autoRefundMaxAmount')"
                    :hint="t('admin.settings.payment.autoRefundMaxAmountHint')"
                    :on="true"
                    :in-summary="false"
                    test-id="payment-auto-refund-max-amount-row">
                    <template #control>
                      <UInput
                        :model-value="form.payment_auto_refund_max_amount === 0 ? '' : form.payment_auto_refund_max_amount"
                        type="number"
                        step="0.01"
                        min="0"
                        :placeholder="t('admin.settings.payment.autoRefundMaxAmountPlaceholder')"
                        :aria-label="t('admin.settings.payment.autoRefundMaxAmount')"
                        class="w-40"
                        :ui="{ base: 'rounded-xl tabular-nums' }"
                        data-testid="payment-auto-refund-max-amount-input"
                        @update:model-value="form.payment_auto_refund_max_amount = $event === '' || $event === null || $event === undefined ? 0 : Number($event)"
                      />
                    </template>
                  </SettingRow>
                  <!-- Row 4: Enabled payment types (provider badges like sub2apipay) -->
                  <SettingRow
                    :label="t('admin.settings.payment.enabledPaymentTypes')"
                    :on="true"
                    :in-summary="false"
                    persistent-summary
                    :summary="t('common.settingsSummary.itemCount', { count: (allPaymentTypes).length })">
                    <template #hint>
                      <span>
                        {{ t("admin.settings.payment.enabledPaymentTypesHint") }}
                        <a
                          :href="paymentMethodsHref"
                          target="_blank"
                          rel="noopener noreferrer"
                          class="ml-1 text-primary hover:underline"
                        >
                          {{ t("admin.settings.payment.findProvider") }}
                          <UIcon name="i-kubai-external-link" class="size-3.5 mb-0.5 ml-0.5 inline" />
                        </a>
                      </span>
                    </template>
                    <template #fields>
                      <div class="mt-1.5 flex flex-wrap gap-2">
                        <UButton
                          v-for="pt in allPaymentTypes"
                          :key="pt.value"
                          @click="togglePaymentType(pt.value)"
                          :color="isPaymentTypeEnabled(pt.value) ? 'primary' : 'neutral'"
                          :variant="isPaymentTypeEnabled(pt.value) ? 'subtle' : 'outline'"
                        >
                          {{ pt.label }}
                        </UButton>
                      </div>
                    </template>
                  </SettingRow>
                  <!-- Row 5: Help image + text -->
                  <div class="grid">
                    <SettingRow
                      :label="t('admin.settings.payment.helpImage')"
                      :on="true"
                      :in-summary="false"
                      persistent-summary
                      :summary="form.payment_help_image_url ? t('common.settingsSummary.configured') : t('common.settingsSummary.notSet')">
                      <template #fields>
                        <ImageUpload
                          v-model="form.payment_help_image_url"
                          :upload-label="t('admin.settings.site.uploadImage')"
                          :remove-label="t('admin.settings.site.remove')"
                          :placeholder="
                            t('admin.settings.payment.helpImagePlaceholder')
                          "
                        />
                      </template>
                    </SettingRow>
                    <SettingRow
                      :label="t('admin.settings.payment.helpText')"
                      :on="true"
                      :in-summary="false"
                      persistent-summary
                      :summary="form.payment_help_text ? t('common.settingsSummary.configured') : t('common.settingsSummary.notSet')">
                      <template #fields>
                        <UTextarea
                          v-model="form.payment_help_text"
                          :rows="3"
                          :placeholder="
                            t('admin.settings.payment.helpTextPlaceholder')
                          "
                          class="w-full"
                        />
                      </template>
                    </SettingRow>
                  </div>
                </template>
              </SettingGroup>
            </SettingPanel>
          </SettingsSection>

          <!-- Provider Management -->
          <PaymentProviderList
            v-if="form.payment_enabled"
            :providers="providers"
            :loading="providersLoading"
            :can-create="hasAnyPaymentTypeEnabled"
            :enabled-payment-types="form.payment_enabled_types"
            :all-payment-types="allPaymentTypes"
            :redirect-label="t('admin.settings.payment.easypayRedirect')"
            @refresh="loadProviders"
            @create="openCreateProvider"
            @edit="openEditProvider"
            @delete="confirmDeleteProvider"
            @toggle-field="handleToggleField"
            @toggle-type="handleToggleType"
            @reorder="handleReorderProviders"
          />

          <!-- Invoice Integration Settings -->
          <InvoiceSettingsSection
            v-model="invoiceFormModel"
            :api-key-configured="Boolean(form.invoice_api_key_configured)"
            :webhook-secret-configured="Boolean(form.invoice_webhook_secret_configured)"
            :webhook-url="String(form.invoice_webhook_url || '')"
            :frontend-url="form.frontend_url"
            :disabled="loadFailed"
            @webhook-synced="handleInvoiceWebhookSynced"
          />
  </div>
</template>

<script setup lang="ts">
import { useI18n } from "vue-i18n";
import ImageUpload from "@/components/common/ImageUpload.vue";
import InvoiceSettingsSection from "@/components/admin/settings/InvoiceSettingsSection.vue";
import PaymentProviderList from "@/components/payment/PaymentProviderList.vue";
import Select from "@/components/common/Select.vue";
import SettingGroup from "@/components/common/SettingGroup.vue";
import SettingPanel from "@/components/common/SettingPanel.vue";
import SettingRow from "@/components/common/SettingRow.vue";
import SettingsSection from "@/views/admin/settings/SettingsSection.vue";
import Toggle from "@/components/common/Toggle.vue";
import { useSettingsContext } from "./settingsContext";

const { t } = useI18n();
const {
  allPaymentTypes,
  cancelRateLimitModeOptions,
  cancelRateLimitUnitOptions,
  confirmDeleteProvider,
  form,
  handleInvoiceWebhookSynced,
  handleReorderProviders,
  handleToggleField,
  handleToggleType,
  hasAnyPaymentTypeEnabled,
  invoiceFormModel,
  isPaymentTypeEnabled,
  loadBalanceOptions,
  loadFailed,
  loadProviders,
  openCreateProvider,
  openEditProvider,
  paymentGuideHref,
  paymentMethodsHref,
  providers,
  providersLoading,
  togglePaymentType,
} = useSettingsContext();
</script>
