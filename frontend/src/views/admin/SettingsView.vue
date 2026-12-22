<template>
  <AppLayout>
    <div class="mx-auto max-w-6xl space-y-6">
      <AdminPageHeader :title="t('admin.settings.title')" :description="t('admin.settings.description')" />
      <!-- Loading State -->
      <div v-if="loading" class="flex min-h-48 items-center justify-center py-12">
        <UIcon v-if="showInitialLoading" name="i-lucide-loader-circle" class="size-8 animate-spin text-muted" />
      </div>

      <!-- Settings Form -->
      <UForm v-else :state="form" :disabled="saving" class="space-y-6" novalidate @submit="saveSettings">
        <!-- Toolbar: sticky translucent tab bar on the left, the form save action on the right -->
        <div class="settings-toolbar sticky top-0 z-20 flex min-h-12 flex-wrap items-center gap-x-3 gap-y-2 border-b border-default bg-(--ui-bg)/90 px-1 py-1.5 backdrop-blur-md sm:min-h-14 sm:py-1">
          <UTabs
            :model-value="activeTab"
            :items="settingsTabItems"
            :content="false"
            variant="link"
            size="sm"
            class="settings-toolbar-tabs min-w-0 flex-1 basis-[40rem]"
            :ui="{
              list: 'overflow-x-auto overflow-y-hidden border-b-0 p-0 max-md:pe-6 max-md:[scrollbar-width:none] max-md:[&::-webkit-scrollbar]:hidden max-md:[mask-image:linear-gradient(to_right,black_calc(100%-24px),transparent)]',
              trigger: 'shrink-0 py-3',
              indicator: 'bottom-0',
            }"
            @update:model-value="selectSettingsTab($event as SettingsTab)"
          >
            <template #default="{ item }">
              <span :id="`settings-tab-${item.value}`">{{ item.label }}</span>
            </template>
          </UTabs>
          <UButton
            v-show="activeTab !== 'backup' && activeTab !== 'appearance'"
            type="submit"
            :loading="saving"
            :disabled="saving || loadFailed"
            class="settings-toolbar-save ml-auto shrink-0 max-sm:w-full max-sm:justify-center"
          >
            {{ saving ? t("admin.settings.saving") : t("admin.settings.saveSettings") }}
          </UButton>
        </div>

        <div class="settings-tabs-root mx-auto flex w-full max-w-3xl flex-col gap-4 sm:gap-6 lg:gap-12">
          <!-- Tab: Security -->
          <SecurityTab v-if="visitedTabs.has('security')" v-show="activeTab === 'security'" />

          <!-- Tab: Gateway -->
          <GatewayTab v-if="visitedTabs.has('gateway')" v-show="activeTab === 'gateway'" />

          <!-- Tab: Users -->
          <UsersTab v-if="visitedTabs.has('users')" v-show="activeTab === 'users'" />

          <!-- Tab: General -->
          <GeneralTab v-if="visitedTabs.has('general')" v-show="activeTab === 'general'" />

          <!-- Tab: Login Agreement -->
          <AgreementTab v-if="visitedTabs.has('agreement')" v-show="activeTab === 'agreement'" />

          <!-- Tab: Features -->
          <FeaturesTab v-if="visitedTabs.has('features')" v-show="activeTab === 'features'" />

          <!-- Tab: Payment -->
          <PaymentTab v-if="visitedTabs.has('payment')" v-show="activeTab === 'payment'" />

          <!-- Tab: Email -->
          <EmailTab v-if="visitedTabs.has('email')" v-show="activeTab === 'email'" />

          <!-- Tab: Backup -->
          <div v-if="visitedTabs.has('backup')" v-show="activeTab === 'backup'" id="settings-backup">
            <BackupSettings />
          </div>

          <!-- Tab: Appearance (site theme; the panel loads and saves on its own) -->
          <div v-if="visitedTabs.has('appearance')" v-show="activeTab === 'appearance'" data-testid="settings-appearance">
            <ThemeCustomizer />
          </div>
        </div>
      </UForm>

      <!-- Provider dialogs placed outside the settings form to prevent form submission bubbling -->
      <PaymentProviderDialog
        v-if="showProviderDialog"
        ref="providerDialogRef"
        :show="showProviderDialog"
        :saving="providerSaving"
        :editing="editingProvider"
        :all-key-options="providerKeyOptions"
        :enabled-key-options="enabledProviderKeyOptions"
        :all-payment-types="allPaymentTypes"
        :redirect-label="t('admin.settings.payment.easypayRedirect')"
        @close="showProviderDialog = false"
        @save="handleSaveProvider"
      />
      <ConfirmDialog
        :show="showDeleteProviderDialog"
        :title="t('admin.settings.payment.deleteProvider')"
        :message="t('admin.settings.payment.deleteProviderConfirm')"
        :confirm-text="t('common.delete')"
        danger
        @confirm="handleDeleteProvider"
        @cancel="showDeleteProviderDialog = false"
      />
      <ConfirmDialog
        :show="affiliateConfirmDialog.show"
        :title="affiliateConfirmDialog.title"
        :message="affiliateConfirmDialog.message"
        :confirm-text="affiliateConfirmDialog.confirmText"
        danger
        @confirm="handleAffiliateConfirm"
        @cancel="cancelAffiliateConfirm"
      />
      <!-- 关闭 step-up 开关等敏感保存操作触发的 TOTP 二次验证 -->
      <TotpStepUpDialog :controller="settingsStepUp" />
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { onMounted, provide } from "vue";
import { useI18n } from "vue-i18n";
import AppLayout from "@/components/layout/AppLayout.vue";
import ConfirmDialog from "@/components/common/ConfirmDialog.vue";
import BackupSettings from "@/views/admin/BackupView.vue";
import ThemeCustomizer from "@/components/admin/theme/ThemeCustomizer.vue";
import AdminPageHeader from "@/components/admin/page/AdminPageHeader.vue";
import TotpStepUpDialog from "@/components/auth/TotpStepUpDialog.vue";
import { defineAsyncModal, useIdleModalPrewarm } from "@/composables/useAsyncModal";
import { useSettingsViewState, type SettingsTab } from "@/views/admin/settings/useSettingsViewState";
import { SETTINGS_VIEW_CONTEXT_KEY } from "@/views/admin/settings/tabs/settingsContext";
import SecurityTab from "@/views/admin/settings/tabs/SecurityTab.vue";
import GatewayTab from "@/views/admin/settings/tabs/GatewayTab.vue";
import UsersTab from "@/views/admin/settings/tabs/UsersTab.vue";
import GeneralTab from "@/views/admin/settings/tabs/GeneralTab.vue";
import AgreementTab from "@/views/admin/settings/tabs/AgreementTab.vue";
import FeaturesTab from "@/views/admin/settings/tabs/FeaturesTab.vue";
import PaymentTab from "@/views/admin/settings/tabs/PaymentTab.vue";
import EmailTab from "@/views/admin/settings/tabs/EmailTab.vue";

const paymentProviderDialog = defineAsyncModal(
  () => import("@/components/payment/PaymentProviderDialog.vue"),
  { name: "PaymentProviderDialog", width: "wide" },
);
const PaymentProviderDialog = paymentProviderDialog.component;
const idleSettingsModalsPrewarm = useIdleModalPrewarm([paymentProviderDialog]);

const { t } = useI18n();
const state = useSettingsViewState();
provide(SETTINGS_VIEW_CONTEXT_KEY, state);

const {
  loading,
  showInitialLoading,
  form,
  saving,
  loadFailed,
  saveSettings,
  activeTab,
  visitedTabs,
  settingsTabItems,
  selectSettingsTab,
  showProviderDialog,
  providerDialogRef,
  providerSaving,
  editingProvider,
  providerKeyOptions,
  enabledProviderKeyOptions,
  allPaymentTypes,
  handleSaveProvider,
  showDeleteProviderDialog,
  handleDeleteProvider,
  affiliateConfirmDialog,
  handleAffiliateConfirm,
  cancelAffiliateConfirm,
  settingsStepUp,
  // Exposed for SettingsView.spec.ts compatibility
  claudeOAuthSystemPromptBlocks: _claudeOAuthSystemPromptBlocks,
  saveRectifierSettings: _saveRectifierSettings,
} = state;

const claudeOAuthSystemPromptBlocks = _claudeOAuthSystemPromptBlocks;
const saveRectifierSettings = _saveRectifierSettings;
void claudeOAuthSystemPromptBlocks;
void saveRectifierSettings;

onMounted(() => {
  idleSettingsModalsPrewarm.start();
});
</script>

<style scoped>
/* One look for every "pick one of a few" control on this page: a tinted track, the chosen option
   outlined. Sits in a dense row control, so it keeps the row height (two or three short labels). */
.settings-tabs-root :deep(.settings-segmented) {
  display: inline-flex;
  flex-wrap: nowrap;
  white-space: nowrap;
  gap: 2px;
  padding: 2px;
  background: var(--ui-bg-elevated);
}

/* A row whose control is wider than a phone can give it next to the name (three provider names):
   below 640px the control drops to its own line under the name instead of crushing either. */
@media (max-width: 639px) {
  .settings-tabs-root :deep(.settings-row-stack > .setting-row__head) {
    flex-wrap: wrap;
    row-gap: 0;
    padding-block-end: 8px;
  }

  .settings-tabs-root :deep(.settings-row-stack > .setting-row__head > .setting-row__control) {
    flex: 1 1 100%;
    min-width: 0;
  }

  .settings-tabs-root :deep(.settings-row-stack > .setting-row__head > .setting-row__control > .settings-segmented) {
    display: grid;
    width: 100%;
    min-width: 0;
  }

  .settings-tabs-root :deep(.settings-row-stack > .setting-row__head > .setting-row__control > .settings-segmented > *) {
    justify-content: flex-start;
    min-width: 0;
  }
}

/* A heading inside a group: a smaller sibling of the group title, for a run of rows that belong
   together (two credential pairs of one provider). */
.settings-tabs-root :deep(.settings-subhead) {
  display: grid;
  gap: 2px;
  padding-block: 14px 6px;
  border-top: 1px solid var(--ui-border);
}

.settings-tabs-root :deep(.settings-subhead h5) {
  font-size: 12px;
  font-weight: 600;
  line-height: 16px;
  color: var(--ui-text-toned);
}

.settings-tabs-root :deep(.settings-subhead p),
.settings-tabs-root :deep(.settings-footnote > p) {
  max-width: 64ch;
  font-size: 12px;
  line-height: 18px;
  color: var(--ui-text-muted);
  text-wrap: pretty;
}

/* A line of live state under a row (a key that is not configured, a deployment check): it says why
   the control looks the way it does, so it hangs off the row rather than floating below the group. */
.settings-tabs-root :deep(.settings-row-status) {
  display: grid;
  gap: 2px;
  max-width: 64ch;
  padding-block-end: 10px;
  font-size: 12px;
  line-height: 18px;
}

.settings-tabs-root :deep(.settings-footnote) {
  font-size: 12px;
  line-height: 18px;
  color: var(--ui-text-muted);
  display: grid;
  gap: 4px;
  padding-block: 10px 2px;
  border-top: 1px solid var(--ui-border);
}
@reference "../../style.css";
/* Command-palette deep links briefly outline the section they jump to. */
.settings-tabs-root :deep(.settings-section-highlight) {
  @apply rounded-2xl ring-2 ring-primary/60;
}
.settings-tabs-root :deep(.default-sub-group-select .select-trigger) {
  @apply h-[42px];
}

.settings-tabs-root :deep(.default-sub-delete-btn) {
  @apply h-[42px];
}

.settings-toolbar {
  min-width: 0;
}

@media (max-width: 767px) {
  .settings-toolbar-tabs {
    flex-basis: 100%;
    width: 100%;
  }

  .settings-toolbar-save {
    min-height: 40px;
  }
}
</style>
