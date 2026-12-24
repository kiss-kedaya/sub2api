<template>
  <AppLayout>
    <div class="mx-auto max-w-6xl space-y-6">
      <AdminPageHeader :title="t('admin.settings.title')" :description="t('admin.settings.description')" />
      <!-- Loading State -->
      <div v-if="loading" class="flex min-h-48 items-center justify-center py-12">
        <UIcon v-if="showInitialLoading" name="i-kubai-loader-circle" class="size-8 animate-spin text-muted" />
      </div>

      <!-- Settings Form -->
      <UForm v-else :state="form" :disabled="saving" class="space-y-6" novalidate @submit="saveSettings">
        <!-- Toolbar: sticky matte tab bar on the left, desktop save action on the right -->
        <div class="settings-toolbar sticky top-0 z-20 flex min-h-12 flex-wrap items-center gap-x-3 gap-y-2 border-b border-default bg-(--ui-bg)/98 px-1 py-1.5 sm:min-h-14 sm:py-1">
          <div
            ref="tabsScrollWrapRef"
            v-bind="tabsFadeAttrs"
            :style="tabsFadeMaskStyle"
            class="settings-toolbar-tabs min-w-0 flex-1 basis-[40rem] overflow-x-auto overflow-y-hidden [scrollbar-width:none] [&::-webkit-scrollbar]:hidden"
          >
            <UTabs
              :model-value="activeTab"
              :items="settingsTabItems"
              :content="false"
              variant="link"
              size="sm"
              class="w-max"
              :ui="{
                list: 'border-b-0 p-0 flex-nowrap w-max',
                trigger: 'shrink-0 py-3 max-sm:min-h-11',
                indicator: 'bottom-0',
              }"
              @update:model-value="selectSettingsTab($event as SettingsTab)"
            >
              <template #default="{ item }">
                <span :id="`settings-tab-${item.value}`">{{ item.label }}</span>
              </template>
            </UTabs>
          </div>
          <UButton
            v-show="activeTab !== 'backup' && activeTab !== 'appearance'"
            type="submit"
            :loading="saving"
            :disabled="saving || loadFailed"
            class="settings-toolbar-save ml-auto shrink-0 max-sm:hidden"
          >
            {{ saving ? t("admin.settings.saving") : t("admin.settings.saveSettings") }}
          </UButton>
        </div>

        <!-- Persistent unsaved-changes banner: stays visible even when switching to Backup / Appearance tabs -->
        <div
          v-if="hasUnsavedChanges"
          role="status"
          data-testid="settings-unsaved-bar"
          class="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-warning/40 bg-warning/10 px-4 py-2.5 text-sm"
        >
          <div class="flex min-w-0 items-center gap-2 text-highlighted">
            <UIcon name="i-kubai-circle-alert" class="size-4 shrink-0 text-warning" aria-hidden="true" />
            <span class="font-medium">{{ t("admin.settings.unsavedChangesCount", { count: unsavedChangesCount }) }}</span>
          </div>
          <div class="flex shrink-0 items-center gap-2">
            <UButton
              type="button"
              color="neutral"
              variant="outline"
              size="sm"
              class="max-sm:min-h-11"
              :disabled="saving"
              data-testid="settings-discard-btn"
              @click="discardSettingsEdits"
            >
              {{ t("admin.settings.discardChanges") }}
            </UButton>
            <UButton
              type="submit"
              color="primary"
              size="sm"
              class="max-sm:min-h-11"
              :loading="saving"
              :disabled="saving || loadFailed"
              data-testid="settings-unsaved-save-btn"
            >
              {{ saving ? t("admin.settings.saving") : t("admin.settings.saveSettings") }}
            </UButton>
          </div>
        </div>

        <div class="settings-tabs-root mx-auto flex w-full max-w-3xl flex-col gap-4 sm:gap-6 lg:gap-12">
          <!-- Tab: Security (kept mounted once visited for child drafts/API state; skipped by layout/style when hidden) -->
          <SecurityTab
            v-if="visitedTabs.has('security')"
            v-show="activeTab === 'security'"
            :class="{ 'settings-tab-hidden': activeTab !== 'security' }"
          />

          <!-- Tab: Gateway (state lives in useSettingsViewState; unmounted when inactive to prevent ~1.7k DOM bloat) -->
          <GatewayTab v-if="activeTab === 'gateway'" />

          <!-- Tab: Users -->
          <UsersTab v-if="activeTab === 'users'" />

          <!-- Tab: General (kept mounted once visited; skipped by layout/style when hidden) -->
          <GeneralTab
            v-if="visitedTabs.has('general')"
            v-show="activeTab === 'general'"
            :class="{ 'settings-tab-hidden': activeTab !== 'general' }"
          />

          <!-- Tab: Login Agreement -->
          <AgreementTab v-if="activeTab === 'agreement'" />

          <!-- Tab: Features -->
          <FeaturesTab v-if="activeTab === 'features'" />

          <!-- Tab: Payment -->
          <PaymentTab v-if="activeTab === 'payment'" />

          <!-- Tab: Email (kept mounted once visited so EmailTemplateEditor preserves loaded templates & drafts) -->
          <EmailTab
            v-if="visitedTabs.has('email')"
            v-show="activeTab === 'email'"
            :class="{ 'settings-tab-hidden': activeTab !== 'email' }"
          />

          <!-- Tab: Backup (kept mounted once visited so BackupSettings preserves drafts & avoids re-fetching 5 APIs) -->
          <div
            v-if="visitedTabs.has('backup')"
            v-show="activeTab === 'backup'"
            id="settings-backup"
            :class="{ 'settings-tab-hidden': activeTab !== 'backup' }"
          >
            <BackupSettings />
          </div>

          <!-- Tab: Appearance (kept mounted once visited so ThemeCustomizer preserves live preview & unsaved drafts) -->
          <div
            v-if="visitedTabs.has('appearance')"
            v-show="activeTab === 'appearance'"
            data-testid="settings-appearance"
            :class="{ 'settings-tab-hidden': activeTab !== 'appearance' }"
          >
            <ThemeCustomizer />
          </div>
        </div>

        <!-- Mobile sticky bottom save bar with safe-area padding -->
        <div
          v-if="hasUnsavedChanges || (activeTab !== 'backup' && activeTab !== 'appearance')"
          data-testid="settings-mobile-save-bar"
          class="settings-mobile-save-bar sticky bottom-0 z-20 -mx-4 flex items-center gap-2 border-t border-default bg-(--ui-bg)/98 px-4 pt-3 sm:hidden"
        >
          <UButton
            v-if="hasUnsavedChanges"
            type="button"
            color="neutral"
            variant="outline"
            class="min-h-11 shrink-0 justify-center"
            :disabled="saving"
            @click="discardSettingsEdits"
          >
            {{ t("admin.settings.discardChanges") }}
          </UButton>
          <UButton
            type="submit"
            :loading="saving"
            :disabled="saving || loadFailed"
            class="min-h-11 flex-1 justify-center"
          >
            {{ saving ? t("admin.settings.saving") : t("admin.settings.saveSettings") }}
          </UButton>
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
import { nextTick, onBeforeUnmount, onMounted, provide, ref, watch } from "vue";
import { onBeforeRouteLeave } from "vue-router";
import { useI18n } from "vue-i18n";
import { useScrollFadeMask } from "@/composables/useScrollFadeMask";
import AppLayout from "@/components/layout/AppLayout.vue";
import ConfirmDialog from "@/components/common/ConfirmDialog.vue";
import BackupSettings from "@/views/admin/BackupView.vue";
import ThemeCustomizer from "@/components/admin/theme/ThemeCustomizer.vue";
import AdminPageHeader from "@/components/admin/page/AdminPageHeader.vue";
import TotpStepUpDialog from "@/components/auth/TotpStepUpDialog.vue";
import { confirm } from "@/composables/useConfirmation";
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
  hasUnsavedChanges,
  unsavedChangesCount,
  discardSettingsEdits,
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

const tabsScrollWrapRef = ref<HTMLElement | null>(null);
const {
  fadeAttrs: tabsFadeAttrs,
  fadeMaskStyle: tabsFadeMaskStyle,
  scrollActiveIntoView: scrollActiveTabIntoView,
  update: updateTabsFade,
} = useScrollFadeMask(tabsScrollWrapRef);

watch(
  activeTab,
  () => {
    void scrollActiveTabIntoView('[role="tab"][data-state="active"], [role="tab"][aria-selected="true"]');
  },
  { immediate: true, flush: "post" },
);

watch(
  settingsTabItems,
  () => {
    void nextTick(updateTabsFade);
  },
  { flush: "post" },
);

function handleBeforeUnload(event: BeforeUnloadEvent): void {
  if (!hasUnsavedChanges.value) return;
  event.preventDefault();
  event.returnValue = "";
}

try {
  onBeforeRouteLeave(async () => {
    if (!hasUnsavedChanges.value || saving.value) return true;
    return await confirm({
      title: t("admin.settings.unsavedLeaveTitle"),
      message: t("admin.settings.unsavedLeaveConfirm"),
      confirmText: t("admin.settings.unsavedLeaveAction"),
      cancelText: t("common.cancel"),
      danger: true,
    });
  });
} catch {
  // Mounted in an isolated unit test without vue-router context.
}

onMounted(() => {
  idleSettingsModalsPrewarm.start();
  window.addEventListener("beforeunload", handleBeforeUnload);
});

onBeforeUnmount(() => {
  window.removeEventListener("beforeunload", handleBeforeUnload);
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

.settings-tabs-root :deep(.settings-tab-hidden) {
  content-visibility: hidden;
  contain: layout style;
}

.settings-toolbar {
  min-width: 0;
}

.settings-mobile-save-bar {
  padding-bottom: max(0.75rem, env(safe-area-inset-bottom));
}

@media (max-width: 767px) {
  .settings-toolbar-tabs {
    flex-basis: 100%;
    width: 100%;
  }

  .settings-toolbar-save {
    min-height: 44px;
  }
}
</style>
