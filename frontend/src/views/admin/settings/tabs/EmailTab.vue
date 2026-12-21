<template>
  <div class="flex flex-col gap-4 sm:gap-6 lg:gap-12">
          <!-- SMTP Settings (independent of registration email_verify_enabled so balance/ticket/expiry notifications work with email verification off) -->
          <SettingsSection
            id="settings-smtp"
            :title="t('admin.settings.smtp.title')"
            :description="t('admin.settings.smtp.description')"
          >
            <template #actions>
              <UButton
                :loading="testingSmtp"
                @click="testSmtpConnection"
                :disabled="testingSmtp || loadFailed"
                color="neutral"
                variant="outline"
              >
                {{ testingSmtp ? t("admin.settings.smtp.testing") : t("admin.settings.smtp.testConnection") }}
              </UButton>
            </template>
            <SettingPanel hide-summary>
              <SettingGroup>
                <div class="grid">
                  <SettingRow
                  wide-control
                    :label="t('admin.settings.smtp.host')"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <UInput
                        v-model="form.smtp_host"
                        type="text"
                        :placeholder="t('admin.settings.smtp.hostPlaceholder')"
                        class="w-full"
                      />
                    </template>
                  </SettingRow>
                  <SettingRow
                    :label="t('admin.settings.smtp.port')"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <UInput
                        v-model.number="form.smtp_port"
                        type="number"
                        min="1"
                        max="65535"
                        :placeholder="t('admin.settings.smtp.portPlaceholder')"
                        class="w-full"
                      />
                    </template>
                  </SettingRow>
                  <SettingRow
                  wide-control
                    :label="t('admin.settings.smtp.username')"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <UInput
                        v-model="form.smtp_username"
                        type="text"
                        :placeholder="t('admin.settings.smtp.usernamePlaceholder')"
                        class="w-full"
                      />
                    </template>
                  </SettingRow>
                  <SettingRow
                  wide-control
                    :label="t('admin.settings.smtp.password')"
                    :hint="form.smtp_password_configured
                          ? t('admin.settings.smtp.passwordConfiguredHint')
                          : t('admin.settings.smtp.passwordHint')"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <UInput
                        v-model="form.smtp_password"
                        type="password"
                        autocomplete="new-password"
                        autocapitalize="off"
                        spellcheck="false"
                        @keydown="smtpPasswordManuallyEdited = true"
                        @paste="smtpPasswordManuallyEdited = true"
                        :placeholder="
                          form.smtp_password_configured
                            ? t('admin.settings.smtp.passwordConfiguredPlaceholder')
                            : t('admin.settings.smtp.passwordPlaceholder')
                        "
                        class="w-full"
                      />
                    </template>
                  </SettingRow>
                  <SettingRow
                  wide-control
                    :label="t('admin.settings.smtp.fromEmail')"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <UInput
                        v-model="form.smtp_from_email"
                        type="email"
                        :placeholder="t('admin.settings.smtp.fromEmailPlaceholder')"
                        class="w-full"
                      />
                    </template>
                  </SettingRow>
                  <SettingRow
                  wide-control
                    :label="t('admin.settings.smtp.fromName')"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <UInput
                        v-model="form.smtp_from_name"
                        type="text"
                        :placeholder="t('admin.settings.smtp.fromNamePlaceholder')"
                        class="w-full"
                      />
                    </template>
                  </SettingRow>
                  <SettingRow
                  wide-control
                    :label="t('admin.settings.smtp.ticketAdminEmail')"
                    :hint="t('admin.settings.smtp.ticketAdminEmailHint')"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <UInput
                        v-model="form.ticket_admin_email"
                        type="email"
                        :placeholder="
                          t('admin.settings.smtp.ticketAdminEmailPlaceholder')
                        "
                        class="w-full"
                      />
                    </template>
                  </SettingRow>
                </div>
                <!-- Use TLS Toggle -->
                <SettingRow
                  :label="t('admin.settings.smtp.useTls')"
                  :hint="t('admin.settings.smtp.useTlsHint')"
                  :on="form.smtp_use_tls">
                  <template #control>
                    <Toggle v-model="form.smtp_use_tls" />
                  </template>
                </SettingRow>
              </SettingGroup>
            </SettingPanel>
          </SettingsSection>

          <!-- Multi-SMTP Relay Pool & Dispatch Strategy -->
          <SmtpRelaysPanel
            v-model:strategy="form.smtp_dispatch_strategy"
            v-model:relays="smtpRelayItems"
            :statuses="smtpRelayStatuses"
            :disabled="loadFailed"
          />

          <!-- Send Test Email -->
          <SettingsSection
            id="settings-test-email"
            :title="t('admin.settings.testEmail.title')"
            :description="t('admin.settings.testEmail.description')"
          >
            <SettingPanel hide-summary>
              <SettingGroup>
                <SettingRow
                  v-if="smtpRelayItems.length > 0"
                  wide-control
                  :label="t('admin.settings.testEmail.channel')"
                  :on="true"
                  :in-summary="false"
                >
                  <template #control>
                    <Select
                      v-model="testEmailChannel"
                      :options="testEmailChannelOptions"
                      :searchable="false"
                      class="w-full sm:w-96"
                      data-testid="test-email-channel-select"
                    />
                  </template>
                </SettingRow>
                <div class="flex flex-wrap items-center gap-x-4 gap-y-2 [&>.setting-row]:min-w-0 [&>.setting-row]:flex-1">
                  <SettingRow
                    wide-control
                    :label="t('admin.settings.testEmail.recipientEmail')"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <UInput
                        v-model="testEmailAddress"
                        type="email"
                        :placeholder="
                          t('admin.settings.testEmail.recipientEmailPlaceholder')
                        "
                        class="w-full"
                      />
                    </template>
                  </SettingRow>
                  <UButton
                    :loading="sendingTestEmail"
                    @click="sendTestEmail"
                    :disabled="
                      sendingTestEmail || !testEmailAddress || loadFailed
                    "
                    color="neutral"
                    variant="outline"
                  >
                    {{
                      sendingTestEmail
                        ? t("admin.settings.testEmail.sending")
                        : t("admin.settings.testEmail.sendTestEmail")
                    }}
                  </UButton>
                </div>
              </SettingGroup>
            </SettingPanel>
          </SettingsSection>

          <!-- 订阅到期提醒 -->
          <SettingsSection
            :title="t('admin.settings.subscriptionExpiryNotify.title')"
            :description="t('admin.settings.subscriptionExpiryNotify.description')"
          >
            <SettingPanel hide-summary>
              <SettingGroup>
                <SettingRow
                  :label="t('admin.settings.subscriptionExpiryNotify.enabled')"
                  :hint="t('admin.settings.subscriptionExpiryNotify.enabledHint')"
                  :on="form.subscription_expiry_notify_enabled">
                  <template #control>
                    <Toggle v-model="form.subscription_expiry_notify_enabled" />
                  </template>
                </SettingRow>
              </SettingGroup>
            </SettingPanel>
          </SettingsSection>

          <EmailTemplateEditor />

          <!-- Balance Low Notification -->
          <SettingsSection
            :title="t('admin.settings.balanceNotify.title')"
            :description="t('admin.settings.balanceNotify.description')"
          >
            <SettingPanel hide-summary>
              <SettingGroup>
                <SettingRow
                  :label="t('admin.settings.balanceNotify.enabled')"
                  :on="form.balance_low_notify_enabled">
                  <template #control>
                    <Toggle v-model="form.balance_low_notify_enabled" />
                  </template>
                </SettingRow>
                <SettingRow
                  v-if="form.balance_low_notify_enabled"
                  :label="t('admin.settings.balanceNotify.threshold')"
                  :hint="t('admin.settings.balanceNotify.thresholdHint')"
                  :on="true"
                  :in-summary="false">
                  <template #control>
                    <div class="relative">
                      <span class="pointer-events-none absolute left-3 top-1/2 z-10 -translate-y-1/2 text-dimmed">$</span>
                      <UInput
                        v-model.number="form.balance_low_notify_threshold"
                        type="number"
                        min="0"
                        step="0.01"
                        class="w-32"
                        :ui="{ base: 'ps-7' }"
                      />
                    </div>
                  </template>
                </SettingRow>
                <SettingRow
                  v-if="form.balance_low_notify_enabled"
                  :label="t('admin.settings.balanceNotify.cooldownMinutes')"
                  :hint="t('admin.settings.balanceNotify.cooldownMinutesHint')"
                  :on="true"
                  :in-summary="false">
                  <template #control>
                    <div class="flex items-center gap-2">
                      <UInput
                        v-model.number="form.balance_low_notify_cooldown_minutes"
                        type="number"
                        min="30"
                        max="1440"
                        step="5"
                        class="w-28 tabular-nums"
                      />
                      <span class="text-xs text-muted">{{ t('admin.settings.balanceNotify.cooldownMinutesUnit') }}</span>
                    </div>
                  </template>
                </SettingRow>
                <SettingRow
                  v-if="form.balance_low_notify_enabled"
                  :label="t('admin.settings.balanceNotify.runwayEnabled')"
                  :hint="t('admin.settings.balanceNotify.runwayEnabledHint')"
                  :on="form.balance_low_notify_runway_enabled !== false">
                  <template #control>
                    <Toggle
                      :model-value="form.balance_low_notify_runway_enabled !== false"
                      @update:model-value="form.balance_low_notify_runway_enabled = $event"
                    />
                  </template>
                </SettingRow>
                <SettingRow
                  v-if="form.balance_low_notify_enabled && form.balance_low_notify_runway_enabled !== false"
                  wide-control
                  :label="t('admin.settings.balanceNotify.runwayTiers')"
                  :hint="t('admin.settings.balanceNotify.runwayTiersHint')"
                  :on="true"
                  :in-summary="false">
                  <template #control>
                    <div class="w-full space-y-2">
                      <UInput
                        v-model="form.balance_low_notify_runway_tiers"
                        type="text"
                        placeholder="60,30,20,10,5"
                        class="w-full font-mono text-sm tabular-nums"
                      />
                      <div class="flex flex-wrap items-center gap-1.5">
                        <span class="text-xs text-muted">{{ t('admin.settings.balanceNotify.runwayTiersPreview') }}:</span>
                        <span
                          v-for="tier in parsedBalanceRunwayTiers"
                          :key="tier"
                          class="inline-flex items-center rounded-full px-2 py-0.5 text-[11px] font-medium tabular-nums ring-1 ring-inset"
                          :class="tier <= 10
                            ? 'bg-red-500/10 text-red-700 ring-red-500/25 dark:text-red-300 dark:ring-red-400/30'
                            : tier <= 20
                              ? 'bg-amber-500/10 text-amber-700 ring-amber-500/25 dark:text-amber-300 dark:ring-amber-400/30'
                              : 'bg-primary-500/10 text-primary-700 ring-primary-500/25 dark:text-primary-300 dark:ring-primary-400/30'"
                        >
                          {{ tier }}m
                        </span>
                      </div>
                    </div>
                  </template>
                </SettingRow>
                <SettingRow
                  wide-control
                  :label="t('admin.settings.balanceNotify.rechargeUrl')"
                  :hint="t('admin.settings.balanceNotify.rechargeUrlHint')"
                  :on="true"
                  :in-summary="false">
                  <template #control>
                    <UInput
                      v-model="form.balance_low_notify_recharge_url"
                      type="url"
                      :placeholder="currentOrigin"
                      class="w-full"
                    />
                  </template>
                </SettingRow>
              </SettingGroup>
            </SettingPanel>
          </SettingsSection>

          <!-- Account Quota Notification -->
          <SettingsSection
            :title="t('admin.settings.quotaNotify.title')"
            :description="t('admin.settings.quotaNotify.description')"
          >
            <SettingPanel hide-summary>
              <SettingGroup>
                <SettingRow
                  :label="t('admin.settings.quotaNotify.enabled')"
                  :on="form.account_quota_notify_enabled">
                  <template #control>
                    <Toggle v-model="form.account_quota_notify_enabled" />
                  </template>
                </SettingRow>
                <SettingRow
                  v-if="form.account_quota_notify_enabled"
                  :label="t('admin.settings.quotaNotify.emails')"
                  :hint="t('admin.settings.quotaNotify.emailsHint')"
                  :on="true"
                  :in-summary="false"
                  persistent-summary
                  :summary="t('common.settingsSummary.itemCount', { count: (form.account_quota_notify_emails ||
                      []).length })">
                  <template #fields>
                    <div class="space-y-2">
                      <div
                        v-for="(entry, index) in form.account_quota_notify_emails ||
                        []"
                        :key="index"
                        class="flex items-center gap-2"
                      >
                        <Toggle :model-value="!entry.disabled" class="shrink-0" @update:model-value="entry.disabled = !entry.disabled" />
                        <UInput
                          v-model="entry.email"
                          type="email"
                          :placeholder="t('admin.settings.quotaNotify.emailPlaceholder')"
                          class="flex-1"
                        />
                        <UButton
                          icon="i-lucide-x"
                          square
                          color="neutral"
                          variant="ghost"
                          :aria-label="t('common.delete')"
                          @click="form.account_quota_notify_emails.splice(index, 1)"
                        />
                      </div>
                      <UButton icon="i-lucide-plus" color="neutral" variant="outline" size="sm" @click="addQuotaNotifyEmail">
                        {{ t("admin.settings.quotaNotify.addEmail") }}
                      </UButton>
                    </div>
                  </template>
                </SettingRow>
              </SettingGroup>
            </SettingPanel>
          </SettingsSection>
  </div>
</template>

<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import EmailTemplateEditor from "@/views/admin/settings/EmailTemplateEditor.vue";
import Select from "@/components/common/Select.vue";
import SettingGroup from "@/components/common/SettingGroup.vue";
import SettingPanel from "@/components/common/SettingPanel.vue";
import SettingRow from "@/components/common/SettingRow.vue";
import SettingsSection from "@/views/admin/settings/SettingsSection.vue";
import SmtpRelaysPanel from "@/views/admin/settings/SmtpRelaysPanel.vue";
import Toggle from "@/components/common/Toggle.vue";
import { useSettingsContext } from "./settingsContext";

const { t } = useI18n();
const {
  addQuotaNotifyEmail,
  currentOrigin,
  form,
  loadFailed,
  sendTestEmail,
  sendingTestEmail,
  smtpPasswordManuallyEdited,
  smtpRelayItems,
  smtpRelayStatuses,
  testEmailAddress,
  testEmailChannel,
  testEmailChannelOptions,
  testSmtpConnection,
  testingSmtp,
} = useSettingsContext();

const parsedBalanceRunwayTiers = computed<number[]>(() => {
  const raw = (form.balance_low_notify_runway_tiers || "60,30,20,10,5").trim();
  const parsed = raw
    .split(",")
    .map((part) => Number.parseInt(part.trim(), 10))
    .filter((n) => Number.isInteger(n) && n >= 1 && n <= 1440);
  const unique = Array.from(new Set(parsed)).sort((a, b) => b - a);
  return unique.length > 0 ? unique : [60, 30, 20, 10, 5];
});
</script>
