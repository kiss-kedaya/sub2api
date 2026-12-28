<template>
  <div class="flex flex-col gap-4 sm:gap-6 lg:gap-12">
          <!-- Default Settings -->
          <SettingsSection
            id="settings-defaults"
            :title="t('admin.settings.defaults.title')"
            :description="t('admin.settings.defaults.description')"
          >
            <SettingPanel hide-summary>
              <SettingGroup>
                <div class="grid">
                  <SettingRow
                    :label="t('admin.settings.defaults.defaultBalance')"
                    :hint="t('admin.settings.defaults.defaultBalanceHint')"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <UInput
                        v-model.number="form.default_balance"
                        type="number"
                        step="0.01"
                        min="0"
                        placeholder="0.00"
                        class="w-full"
                      />
                    </template>
                  </SettingRow>
                  <SettingRow
                    :label="t('admin.settings.defaults.defaultConcurrency')"
                    :hint="t('admin.settings.defaults.defaultConcurrencyHint')"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <UInput
                        v-model.number="form.default_concurrency"
                        type="number"
                        min="0"
                        step="1"
                        placeholder="0"
                        data-testid="settings-default-concurrency"
                        class="w-full"
                      />
                    </template>
                  </SettingRow>
                  <SettingRow
                    :label="t('admin.settings.defaults.defaultUserRpmLimit')"
                    :hint="t('admin.settings.defaults.defaultUserRpmLimitHint')"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <UInput
                        v-model.number="form.default_user_rpm_limit"
                        type="number"
                        min="0"
                        step="1"
                        placeholder="0"
                        class="w-full"
                      />
                    </template>
                  </SettingRow>
                </div>
                <SettingRow
                  :label="t('admin.settings.defaults.defaultSubscriptions')"
                  :hint="t('admin.settings.defaults.defaultSubscriptionsHint')"
                  :on="true"
                  :in-summary="false"
                  persistent-summary
                  :summary="t('common.settingsSummary.itemCount', { count: form.default_subscriptions.length })">
                  <template #fields>
                    <UButton
                      @click="addDefaultSubscription"
                      :disabled="subscriptionGroups.length === 0"
                      color="neutral"
                      variant="outline"
                      size="sm"
                    >
                      {{ t("admin.settings.defaults.addDefaultSubscription") }}
                    </UButton>
                  </template>
                </SettingRow>
              </SettingGroup>
              <div
                v-if="form.default_subscriptions.length === 0"
                class="settings-row-status ps-4 pt-2 text-muted"
              >
                {{ t("admin.settings.defaults.defaultSubscriptionsEmpty") }}
              </div>
              <template v-else>
                <div
                  v-for="(item, index) in form.default_subscriptions"
                  :key="`default-sub-${index}`"
                  class="grid"
                >
                  <SettingRow
                    :label="t('admin.settings.defaults.subscriptionGroup')"
                    :on="true"
                    :in-summary="false"
                    persistent-summary
                    :summary="item.group_id == null ? '' : String(item.group_id)">
                    <template #fields>
                      <Select
                        v-model="item.group_id"
                        class="default-sub-group-select"
                        :options="defaultSubscriptionGroupOptions"
                        :placeholder="
                          t('admin.settings.defaults.subscriptionGroup')
                        "
                      >
                        <template #selected="{ option }">
                          <GroupBadge
                            v-if="option"
                            :name="
                              (
                                option as unknown as DefaultSubscriptionGroupOption
                              ).label
                            "
                            :platform="
                              (
                                option as unknown as DefaultSubscriptionGroupOption
                              ).platform
                            "
                            :subscription-type="
                              (
                                option as unknown as DefaultSubscriptionGroupOption
                              ).subscriptionType
                            "
                            :rate-multiplier="
                              (
                                option as unknown as DefaultSubscriptionGroupOption
                              ).rate
                            "
                          />
                          <span v-else class="text-dimmed">
                            {{ t("admin.settings.defaults.subscriptionGroup") }}
                          </span>
                        </template>
                        <template #option="{ option, selected }">
                          <GroupOptionItem
                            :name="
                              (
                                option as unknown as DefaultSubscriptionGroupOption
                              ).label
                            "
                            :platform="
                              (
                                option as unknown as DefaultSubscriptionGroupOption
                              ).platform
                            "
                            :subscription-type="
                              (
                                option as unknown as DefaultSubscriptionGroupOption
                              ).subscriptionType
                            "
                            :rate-multiplier="
                              (
                                option as unknown as DefaultSubscriptionGroupOption
                              ).rate
                            "
                            :description="
                              (
                                option as unknown as DefaultSubscriptionGroupOption
                              ).description
                            "
                            :selected="selected"
                          />
                        </template>
                      </Select>
                    </template>
                  </SettingRow>
                  <SettingRow
                    :label="t('admin.settings.defaults.subscriptionValidityDays')"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <UInput v-model.number="item.validity_days" type="number" min="1" max="36500" class="w-full" />
                    </template>
                  </SettingRow>
                  <div class="flex items-end">
                    <UButton @click="removeDefaultSubscription(index)" color="error" variant="soft" class="w-full">
                      {{ t("common.delete") }}
                    </UButton>
                  </div>
                </div>
              </template>
              <!-- ★ 新增：系统全局默认平台限额矩阵 -->
              <SettingGroup>
                <SettingRow
                  :label="t('admin.settings.defaults.defaultPlatformQuotas')"
                  :hint="[t('admin.settings.defaults.defaultPlatformQuotasHint'), t('admin.settings.defaults.platformQuotaNotice')]"
                  :on="true"
                  :in-summary="false"
                  persistent-summary
                  :summary="t('common.settingsSummary.configured')">
                  <template #fields>
                    <UTable
                      :data="platformQuotaRows"
                      :columns="platformQuotaColumns"
                      :ui="{ th: 'px-2 py-2 text-xs', td: 'px-2 py-1.5' }"
                    >
                      <template #platform-cell="{ row: { original: { platform: p } } }">
                        <span class="font-mono text-xs text-toned">{{ p }}</span>
                      </template>
                      <template #daily-cell="{ row: { original: { platform: p } } }">
                        <UInput v-model.number="form.default_platform_quotas[p as keyof DefaultPlatformQuotasMap]!.daily" type="number" step="0.01" min="0" :placeholder="t('admin.settings.platformQuota.placeholder')" size="sm" class="w-28" />
                      </template>
                      <template #weekly-cell="{ row: { original: { platform: p } } }">
                        <UInput v-model.number="form.default_platform_quotas[p as keyof DefaultPlatformQuotasMap]!.weekly" type="number" step="0.01" min="0" :placeholder="t('admin.settings.platformQuota.placeholder')" size="sm" class="w-28" />
                      </template>
                      <template #monthly-cell="{ row: { original: { platform: p } } }">
                        <UInput v-model.number="form.default_platform_quotas[p as keyof DefaultPlatformQuotasMap]!.monthly" type="number" step="0.01" min="0" :placeholder="t('admin.settings.platformQuota.placeholder')" size="sm" class="w-28" />
                      </template>
                    </UTable>
                  </template>
                </SettingRow>
              </SettingGroup>
              <!-- /全局平台限额矩阵 -->
            </SettingPanel>
          </SettingsSection>

          <!-- Support Ticket Settings -->
          <SettingsSection
            id="settings-tickets"
            :title="t('admin.settings.tickets.title')"
            :description="t('admin.settings.tickets.description')"
          >
            <SettingPanel hide-summary>
              <SettingGroup>
                <div class="grid">
                  <SettingRow
                    :label="t('admin.settings.tickets.minBalance')"
                    :hint="t('admin.settings.tickets.minBalanceHint')"
                    :on="true"
                    :in-summary="false"
                  >
                    <template #control>
                      <UInput
                        v-model.number="form.ticket_min_balance"
                        type="number"
                        step="0.01"
                        min="0"
                        max="100000"
                        placeholder="20"
                        data-testid="settings-ticket-min-balance"
                        class="w-full"
                      />
                    </template>
                  </SettingRow>
                  <SettingRow
                    :label="t('admin.settings.tickets.dailyLimit')"
                    :hint="t('admin.settings.tickets.dailyLimitHint')"
                    :on="true"
                    :in-summary="false"
                  >
                    <template #control>
                      <UInput
                        v-model.number="form.ticket_daily_limit"
                        type="number"
                        step="1"
                        min="0"
                        max="100"
                        placeholder="1"
                        data-testid="settings-ticket-daily-limit"
                        class="w-full"
                      />
                    </template>
                  </SettingRow>
                </div>
              </SettingGroup>
            </SettingPanel>
          </SettingsSection>

          <SettingsSection
            :title="t('admin.settings.authSourceDefaults.title')"
            :description="t('admin.settings.authSourceDefaults.description')"
            :help="t('admin.settings.authSourceDefaults.enabledHint')"
          >
            <SettingPanel hide-summary>
              <SettingGroup>
                <SettingRow
                  :label="t('admin.settings.authSourceDefaults.requireEmailLabel')"
                  :hint="t('admin.settings.authSourceDefaults.requireEmailHint')"
                  :on="form.force_email_on_third_party_signup">
                  <template #control>
                    <Toggle v-model="form.force_email_on_third_party_signup" />
                  </template>
                </SettingRow>
              <div
                v-for="authSource in authSourceDefaultsMeta"
                :key="authSource.source"
                class="grid"
              >
                <SettingRow
                  :label="authSource.title"
                  :hint="authSource.description"
                  :on="authSourceDefaults[authSource.source].grant_on_signup">
                  <template #control>
                    <Toggle
                      v-model="
                        authSourceDefaults[authSource.source].grant_on_signup
                      "
                      :data-testid="`auth-source-${authSource.source}-enabled`"
                    />
                  </template>
                </SettingRow>

                <div
                  v-if="authSourceDefaults[authSource.source].grant_on_signup"
                  :data-testid="`auth-source-${authSource.source}-panel`"
                  class="mb-3 ms-4 space-y-3 border-s border-default ps-4"
                >
                  <div class="grid">
                    <SettingRow
                      :label="t('admin.settings.defaults.defaultBalance')"
                      :on="true"
                      :in-summary="false">
                      <template #control>
                        <UInput
                          v-model.number="
                            authSourceDefaults[authSource.source].balance
                          "
                          type="number"
                          step="0.01"
                          min="0"
                          placeholder="0.00"
                          class="w-full"
                        />
                      </template>
                    </SettingRow>
                    <SettingRow
                      :label="t('admin.settings.defaults.defaultConcurrency')"
                      :on="true"
                      :in-summary="false">
                      <template #control>
                        <UInput
                          v-model.number="
                            authSourceDefaults[authSource.source].concurrency
                          "
                          type="number"
                          min="1"
                          placeholder="5"
                          class="w-full"
                        />
                      </template>
                    </SettingRow>
                  </div>

                  <SettingRow
                    :label="t('admin.settings.authSourceDefaults.grantOnFirstBindLabel')"
                    :hint="t('admin.settings.authSourceDefaults.grantOnFirstBindHint')"
                    :on="
                        authSourceDefaults[authSource.source]
                          .grant_on_first_bind
                      ">
                    <template #control>
                      <Toggle
                        v-model="
                          authSourceDefaults[authSource.source]
                            .grant_on_first_bind
                        "
                      />
                    </template>
                  </SettingRow>

                  <SettingRow
                    :label="t('admin.settings.authSourceDefaults.defaultSubscriptionsLabel')"
                    :hint="t('admin.settings.authSourceDefaults.defaultSubscriptionsHint')"
                    :on="true"
                    :in-summary="false"
                    persistent-summary
                    :summary="t('common.settingsSummary.configured')">
                    <template #fields>
                      <UButton
                        @click="
                          addAuthSourceDefaultSubscription(authSource.source)
                        "
                        :disabled="subscriptionGroups.length === 0"
                        color="neutral"
                        variant="outline"
                        size="sm"
                      >
                        {{ t("admin.settings.defaults.addDefaultSubscription") }}
                      </UButton>
                    </template>
                  </SettingRow>

                  <div
                    v-if="
                      authSourceDefaults[authSource.source].subscriptions
                        .length === 0
                    "
                    class="py-2 text-sm text-muted"
                  >
                    {{ t("admin.settings.authSourceDefaults.noSourceSubscriptions") }}
                  </div>

                  <div v-else class="space-y-3">
                    <div
                      v-for="(item, index) in authSourceDefaults[
                        authSource.source
                      ].subscriptions"
                      :key="`${authSource.source}-sub-${index}`"
                      class="grid grid-cols-1 gap-3 md:grid-cols-[1fr_160px_auto] border-t border-default pt-4 first:border-t-0 first:pt-0"
                    >
                      <SettingRow
                        :label="t('admin.settings.defaults.subscriptionGroup')"
                        :on="true"
                        :in-summary="false"
                        persistent-summary
                        :summary="item.group_id == null ? '' : String(item.group_id)">
                        <template #fields>
                          <Select
                            v-model="item.group_id"
                            class="default-sub-group-select"
                            :options="defaultSubscriptionGroupOptions"
                            :placeholder="
                              t('admin.settings.defaults.subscriptionGroup')
                            "
                          >
                            <template #selected="{ option }">
                              <GroupBadge
                                v-if="option"
                                :name="
                                  (
                                    option as unknown as DefaultSubscriptionGroupOption
                                  ).label
                                "
                                :platform="
                                  (
                                    option as unknown as DefaultSubscriptionGroupOption
                                  ).platform
                                "
                                :subscription-type="
                                  (
                                    option as unknown as DefaultSubscriptionGroupOption
                                  ).subscriptionType
                                "
                                :rate-multiplier="
                                  (
                                    option as unknown as DefaultSubscriptionGroupOption
                                  ).rate
                                "
                              />
                              <span v-else class="text-dimmed">
                                {{ t("admin.settings.defaults.subscriptionGroup") }}
                              </span>
                            </template>
                            <template #option="{ option, selected }">
                              <GroupOptionItem
                                :name="
                                  (
                                    option as unknown as DefaultSubscriptionGroupOption
                                  ).label
                                "
                                :platform="
                                  (
                                    option as unknown as DefaultSubscriptionGroupOption
                                  ).platform
                                "
                                :subscription-type="
                                  (
                                    option as unknown as DefaultSubscriptionGroupOption
                                  ).subscriptionType
                                "
                                :rate-multiplier="
                                  (
                                    option as unknown as DefaultSubscriptionGroupOption
                                  ).rate
                                "
                                :description="
                                  (
                                    option as unknown as DefaultSubscriptionGroupOption
                                  ).description
                                "
                                :selected="selected"
                              />
                            </template>
                          </Select>
                        </template>
                      </SettingRow>
                      <SettingRow
                        :label="t(
                              'admin.settings.defaults.subscriptionValidityDays',
                            )"
                        :on="true"
                        :in-summary="false">
                        <template #control>
                          <UInput v-model.number="item.validity_days" type="number" min="1" max="36500" class="w-full" />
                        </template>
                      </SettingRow>
                      <div class="flex items-end">
                        <UButton
                          @click="
                            removeAuthSourceDefaultSubscription(
                              authSource.source,
                              index,
                            )
                          "
                          color="error"
                          variant="soft"
                          class="w-full"
                        >
                          {{ t("common.delete") }}
                        </UButton>
                      </div>
                    </div>
                  </div>

                  <!-- ★ 新增：auth source 平台限额覆盖区块 -->
                  <SettingRow
                    :label="t('admin.settings.authSourceDefaults.platformQuotasOverride')"
                    :hint="t('admin.settings.authSourceDefaults.platformQuotasOverrideHint')"
                    :on="true"
                    :in-summary="false"
                    persistent-summary
                    :summary="t('common.settingsSummary.configured')">
                    <template #fields>
                      <UTable
                        :data="platformQuotaRows"
                        :columns="platformQuotaColumns"
                        :ui="{ th: 'px-2 py-2 text-xs', td: 'px-2 py-1.5' }"
                      >
                        <template #platform-cell="{ row: { original: { platform: p } } }">
                          <span class="font-mono text-xs text-toned">{{ p }}</span>
                        </template>
                        <template #daily-cell="{ row: { original: { platform: p } } }">
                          <UInput v-model.number="authSourceDefaults[authSource.source].platform_quotas[p as keyof DefaultPlatformQuotasMap]!.daily" type="number" step="0.01" min="0" :placeholder="t('admin.settings.platformQuota.placeholder')" size="sm" class="w-28" />
                        </template>
                        <template #weekly-cell="{ row: { original: { platform: p } } }">
                          <UInput v-model.number="authSourceDefaults[authSource.source].platform_quotas[p as keyof DefaultPlatformQuotasMap]!.weekly" type="number" step="0.01" min="0" :placeholder="t('admin.settings.platformQuota.placeholder')" size="sm" class="w-28" />
                        </template>
                        <template #monthly-cell="{ row: { original: { platform: p } } }">
                          <UInput v-model.number="authSourceDefaults[authSource.source].platform_quotas[p as keyof DefaultPlatformQuotasMap]!.monthly" type="number" step="0.01" min="0" :placeholder="t('admin.settings.platformQuota.placeholder')" size="sm" class="w-28" />
                        </template>
                      </UTable>
                    </template>
                  </SettingRow>
                  <!-- /auth source 平台限额覆盖区块 -->
                </div>
              </div>
              </SettingGroup>
            </SettingPanel>
          </SettingsSection>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from "vue-i18n";
import GroupBadge from "@/components/common/GroupBadge.vue";
import GroupOptionItem from "@/components/common/GroupOptionItem.vue";
import Select from "@/components/common/Select.vue";
import SettingGroup from "@/components/common/SettingGroup.vue";
import SettingPanel from "@/components/common/SettingPanel.vue";
import SettingRow from "@/components/common/SettingRow.vue";
import SettingsSection from "@/views/admin/settings/SettingsSection.vue";
import Toggle from "@/components/common/Toggle.vue";
import type { DefaultPlatformQuotasMap } from "@/api/admin/settings";
import type { DefaultSubscriptionGroupOption } from "../useSettingsViewState";
import { useSettingsContext } from "./settingsContext";

const { t } = useI18n();
const {
  addAuthSourceDefaultSubscription,
  addDefaultSubscription,
  authSourceDefaults,
  authSourceDefaultsMeta,
  defaultSubscriptionGroupOptions,
  form,
  platformQuotaColumns,
  platformQuotaRows,
  removeAuthSourceDefaultSubscription,
  removeDefaultSubscription,
  subscriptionGroups,
} = useSettingsContext();
</script>
