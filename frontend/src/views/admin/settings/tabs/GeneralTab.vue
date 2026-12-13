<template>
  <div class="flex flex-col gap-4 sm:gap-6 lg:gap-12">
          <!-- Site Settings -->
          <SettingsSection id="settings-site" :title="t('admin.settings.site.title')" :description="t('admin.settings.site.description')">
            <SettingPanel>
              <!-- Backend Mode -->
              <SettingGroup>
                <SettingRow
                  :label="t('admin.settings.site.backendMode')"
                  :hint="t('admin.settings.site.backendModeDescription')"
                  :on="form.backend_mode_enabled">
                  <template #control>
                    <Toggle v-model="form.backend_mode_enabled" />
                  </template>
                </SettingRow>
                <div class="grid">
                 <SettingRow
                  wide-control
                   :label="t('admin.settings.site.siteName')"
                   :hint="t('admin.settings.site.siteNameHint')"
                   :on="true"
                   :in-summary="false">
                   <template #control>
                     <UInput
                       v-model="form.site_name"
                       type="text"
                       :placeholder="t('admin.settings.site.siteNamePlaceholder')"
                       class="w-full"
                     />
                   </template>
                 </SettingRow>
                 <SettingRow
                  wide-control
                   :label="t('admin.settings.site.siteSubtitle')"
                   :hint="t('admin.settings.site.siteSubtitleHint')"
                   :on="true"
                   :in-summary="false">
                   <template #control>
                     <UInput
                       v-model="form.site_subtitle"
                       type="text"
                       :placeholder="
                         t('admin.settings.site.siteSubtitlePlaceholder')
                       "
                       class="w-full"
                     />
                   </template>
                 </SettingRow>
               </div>
                <!-- API Base URL -->
                <SettingRow
                  wide-control
                  :label="t('admin.settings.site.apiBaseUrl')"
                  :hint="t('admin.settings.site.apiBaseUrlHint')"
                  :on="true"
                  :in-summary="false">
                  <template #control>
                    <UInput
                      v-model="form.api_base_url"
                      type="text"
                      :placeholder="t('admin.settings.site.apiBaseUrlPlaceholder')"
                      class="w-full font-mono"
                    />
                  </template>
                </SettingRow>
                <!-- Global Table Preferences -->
                <SettingRow
                  :label="t('admin.settings.site.tablePreferencesTitle') + ' · ' + t('admin.settings.site.tableDefaultPageSize')"
                  :hint="[t('admin.settings.site.tablePreferencesDescription'), t('admin.settings.site.tableDefaultPageSizeHint')]"
                  :on="true"
                  :in-summary="false">
                  <template #control>
                    <UInput
                      v-model.number="form.table_default_page_size"
                      type="number"
                      min="5"
                      max="1000"
                      step="1"
                      class="w-40"
                    />
                  </template>
                </SettingRow>
                <SettingRow
                  wide-control
                  :label="t('admin.settings.site.tablePreferencesTitle') + ' · ' + t('admin.settings.site.tablePageSizeOptions')"
                  :hint="t('admin.settings.site.tablePageSizeOptionsHint')"
                  :on="true"
                  :in-summary="false">
                  <template #control>
                    <UInput
                      v-model="tablePageSizeOptionsInput"
                      type="text"
                      :placeholder="t('admin.settings.site.tablePageSizeOptionsPlaceholder')"
                      class="w-full font-mono"
                    />
                  </template>
                </SettingRow>
                <!-- Custom Endpoints -->
                <SettingRow
                  :label="t('admin.settings.site.customEndpoints.title')"
                  :hint="t('admin.settings.site.customEndpoints.description')"
                  :on="true"
                  :in-summary="false"
                  persistent-summary
                  :summary="t('common.settingsSummary.itemCount', { count: (form.custom_endpoints).length })">
                  <template #fields>
                    <div class="space-y-3">
                      <div
                        v-for="(ep, index) in form.custom_endpoints"
                        :key="index"
                        class="border-t border-default pt-4 first:border-t-0 first:pt-0"
                      >
                        <div class="flex items-center justify-between pb-1">
                          <span class="text-xs font-semibold text-toned">
                            {{ t("admin.settings.site.customEndpoints.itemLabel", { n: index + 1, }) }}
                          </span>
                          <UButton
                            icon="i-lucide-trash-2"
                            square
                            @click="removeEndpoint(index)"
                            color="error"
                            variant="ghost"
                          />
                        </div>
                        <div class="grid">
                          <SettingRow wide-control :label="t('admin.settings.site.customEndpoints.name')" :on="true" :in-summary="false">
                            <template #control>
                              <UInput
                                v-model="ep.name"
                                type="text"
                                :placeholder="
                                  t(
                                    'admin.settings.site.customEndpoints.namePlaceholder',
                                  )
                                "
                                class="w-full"
                              />
                            </template>
                          </SettingRow>
                          <SettingRow wide-control :label="t('admin.settings.site.customEndpoints.endpointUrl')" :on="true" :in-summary="false">
                            <template #control>
                              <UInput
                                v-model="ep.endpoint"
                                type="url"
                                :placeholder="
                                  t(
                                    'admin.settings.site.customEndpoints.endpointUrlPlaceholder',
                                  )
                                "
                                class="w-full font-mono"
                              />
                            </template>
                          </SettingRow>
                          <SettingRow
                            :label="t( 'admin.settings.site.customEndpoints.visibilityTitle', )"
                            :hint="t( 'admin.settings.site.customEndpoints.visibilityHint', )"
                            :on="Number(ep.min_recharge) > 0"
                            :in-summary="false"
                            persistent-summary
                            :summary="
                              Number(ep.min_recharge) > 0
                                ? t(
                                    'admin.settings.site.customEndpoints.visibilityTier',
                                    { amount: ep.min_recharge },
                                  )
                                : t(
                                    'admin.settings.site.customEndpoints.visibilityAll',
                                  )
                            "
                          >
                            <template #control>
                              <div class="settings-segmented rounded-lg" role="group" :aria-label="t( 'admin.settings.site.customEndpoints.visibilityTitle', )">
                                <UButton
                                  @click="ep.min_recharge = 0"
                                  color="neutral"
                                  :variant="Number(ep.min_recharge) <= 0 ? 'outline' : 'ghost'"
                                  :aria-pressed="Number(ep.min_recharge) <= 0"
                                  size="sm"
                                >
                                  {{ t( "admin.settings.site.customEndpoints.visibilityEveryone", ) }}
                                </UButton>
                                <UButton
                                  @click="
                                    ep.min_recharge =
                                      Number(ep.min_recharge) > 0
                                        ? ep.min_recharge
                                        : 1000
                                  "
                                  color="neutral"
                                  :variant="Number(ep.min_recharge) > 0 ? 'outline' : 'ghost'"
                                  :aria-pressed="Number(ep.min_recharge) > 0"
                                  size="sm"
                                >
                                  {{ t( "admin.settings.site.customEndpoints.visibilityThreshold", ) }}
                                </UButton>
                              </div>
                            </template>
                            <template #fields>
                              <div class="flex flex-wrap items-center gap-2">
                                <template v-if="Number(ep.min_recharge) > 0">
                                  <span class="text-sm text-muted">
                                    {{ t( "admin.settings.site.customEndpoints.visibilityRechargePrefix", ) }}
                                  </span>
                                  <UInput
                                    :model-value="ep.min_recharge ?? undefined"
                                    @update:model-value="ep.min_recharge = $event as number"
                                    type="number"
                                    min="1"
                                    step="1"
                                    @blur="normalizeEndpointThreshold(ep)"
                                    class="w-28"
                                  />
                                  <span class="text-sm text-muted">
                                    {{ t( "admin.settings.site.customEndpoints.visibilityRechargeSuffix", ) }}
                                  </span>
                                </template>
                              </div>
                            </template>
                          </SettingRow>
                          <SettingRow
                            wide-control
                            :label="t(
                                  'admin.settings.site.customEndpoints.descriptionLabel',
                                )"
                            :on="true"
                            :in-summary="false"
                          >
                            <template #control>
                              <UInput
                                v-model="ep.description"
                                type="text"
                                :placeholder="
                                  t(
                                    'admin.settings.site.customEndpoints.descriptionPlaceholder',
                                  )
                                "
                                class="w-full"
                              />
                            </template>
                          </SettingRow>
                        </div>
                      </div>
                    </div>
                    <UButton icon="i-lucide-plus" @click="addEndpoint" variant="link" class="mt-3 w-full justify-center">
                      {{ t("admin.settings.site.customEndpoints.add") }}
                    </UButton>
                  </template>
                </SettingRow>
                <!-- Contact Info -->
                <SettingRow
                  wide-control
                  :label="t('admin.settings.site.contactInfo')"
                  :hint="t('admin.settings.site.contactInfoHint')"
                  :on="true"
                  :in-summary="false">
                  <template #control>
                    <UInput
                      v-model="form.contact_info"
                      type="text"
                      :placeholder="t('admin.settings.site.contactInfoPlaceholder')"
                      class="w-full"
                    />
                  </template>
                </SettingRow>
                <!-- Doc URL -->
                <SettingRow
                  wide-control
                  :label="t('admin.settings.site.docUrl')"
                  :hint="t('admin.settings.site.docUrlHint')"
                  :on="true"
                  :in-summary="false">
                  <template #control>
                    <UInput
                      v-model="form.doc_url"
                      type="url"
                      :placeholder="t('admin.settings.site.docUrlPlaceholder')"
                      class="w-full font-mono"
                    />
                  </template>
                </SettingRow>
                <!-- Site Logo Upload -->
                <SettingRow
                  :label="t('admin.settings.site.siteLogo')"
                  :on="true"
                  :in-summary="false"
                  persistent-summary
                  :summary="form.site_logo ? t('common.settingsSummary.configured') : t('common.settingsSummary.notSet')">
                  <template #fields>
                    <ImageUpload
                      v-model="form.site_logo"
                      mode="image"
                      :upload-label="t('admin.settings.site.uploadImage')"
                      :remove-label="t('admin.settings.site.remove')"
                      :hint="t('admin.settings.site.logoHint')"
                      :max-size="300 * 1024"
                    />
                  </template>
                </SettingRow>
                <!-- Home Content -->
                <SettingRow
                  :label="t('admin.settings.site.homeContent')"
                  :hint="t('admin.settings.site.homeContentHint')"
                  :on="true"
                  :in-summary="false"
                  persistent-summary
                  :summary="form.home_content ? t('common.settingsSummary.configured') : t('common.settingsSummary.notSet')">
                  <template #fields>
                    <UTextarea
                      v-model="form.home_content"
                      :rows="6"
                      :placeholder="t('admin.settings.site.homeContentPlaceholder')"
                      class="w-full font-mono"
                    />
                    <p class="text-xs text-warning mt-2">
                      {{ t("admin.settings.site.homeContentIframeWarning") }}
                    </p>
                  </template>
                </SettingRow>
                <!-- Compact Home Page -->
                <SettingRow
                  :label="t('admin.settings.site.compactHome')"
                  :hint="t('admin.settings.site.compactHomeHint')"
                  :on="form.compact_home_enabled">
                  <template #control>
                    <Toggle v-model="form.compact_home_enabled" data-testid="compact-home-toggle" />
                  </template>
                </SettingRow>
                <!-- Hide CCS Import Button -->
                <SettingRow
                  :label="t('admin.settings.site.hideCcsImportButton')"
                  :hint="t('admin.settings.site.hideCcsImportButtonHint')"
                  :on="form.hide_ccs_import_button">
                  <template #control>
                    <Toggle v-model="form.hide_ccs_import_button" />
                  </template>
                </SettingRow>
              </SettingGroup>
            </SettingPanel>
          </SettingsSection>

          <!-- Custom Menu Items -->
          <SettingsSection
            id="settings-custom-menu"
            :title="t('admin.settings.customMenu.title')"
            :description="t('admin.settings.customMenu.description')"
          >
            <SettingPanel hide-summary>
              <!-- Existing menu items -->
              <div
                v-for="(item, index) in form.custom_menu_items"
                :key="item.id || index"
                class="border-t border-default pt-4 first:border-t-0 first:pt-0"
              >
                <div class="mb-3 flex items-center justify-between">
                  <span class="text-sm font-medium text-toned">
                    {{ t("admin.settings.customMenu.itemLabel", { n: index + 1 }) }}
                  </span>
                  <div class="flex items-center gap-2">
                    <!-- Move up -->
                    <UButton
                      icon="i-lucide-chevron-up"
                      square
                      :aria-label="t('admin.settings.customMenu.moveUp')"
                      v-if="index > 0"
                      :title="t('admin.settings.customMenu.moveUp')"
                      @click="moveMenuItem(index, -1)"
                      color="neutral"
                      variant="ghost"
                    />
                    <!-- Move down -->
                    <UButton
                      icon="i-lucide-chevron-down"
                      square
                      :aria-label="t('admin.settings.customMenu.moveDown')"
                      v-if="index < form.custom_menu_items.length - 1"
                      :title="t('admin.settings.customMenu.moveDown')"
                      @click="moveMenuItem(index, 1)"
                      color="neutral"
                      variant="ghost"
                    />
                    <!-- Delete -->
                    <UButton
                      icon="i-lucide-trash-2"
                      square
                      :aria-label="t('admin.settings.customMenu.remove')"
                      :title="t('admin.settings.customMenu.remove')"
                      @click="removeMenuItem(index)"
                      color="error"
                      variant="ghost"
                    />
                  </div>
                </div>

                <div class="grid">
                  <!-- Label -->
                  <SettingRow
                  wide-control
                    :label="t('admin.settings.customMenu.name')"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <UInput
                        v-model="item.label"
                        type="text"
                        :placeholder="
                          t('admin.settings.customMenu.namePlaceholder')
                        "
                        class="w-full"
                      />
                    </template>
                  </SettingRow>

                  <!-- Visibility -->
                  <SettingRow
                    :label="t('admin.settings.customMenu.visibility')"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <Select
                        v-model="item.visibility"
                        :options="[{ value: 'user', label: t('admin.settings.customMenu.visibilityUser') }, { value: 'admin', label: t('admin.settings.customMenu.visibilityAdmin') }]"
                        class="w-64"
                      />
                    </template>
                  </SettingRow>

                  <!-- URL (full width) -->
                  <SettingRow
                  wide-control
                    :label="t('admin.settings.customMenu.url')"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <UInput
                        v-model="item.url"
                        type="url"
                        :placeholder="
                          t('admin.settings.customMenu.urlPlaceholder')
                        "
                        class="w-full font-mono"
                      />
                    </template>
                  </SettingRow>

                  <SettingRow
                    :label="t('admin.settings.customMenu.hideOpenButton')"
                    :on="item.hide_open_button ?? false">
                    <template #control>
                      <Toggle :model-value="item.hide_open_button ?? false" data-testid="custom-menu-hide-open-button" @update:model-value="item.hide_open_button = $event" />
                    </template>
                  </SettingRow>

                  <!-- SVG Icon (full width) -->
                  <SettingRow
                    :label="t('admin.settings.customMenu.iconSvg')"
                    :on="true"
                    :in-summary="false"
                    persistent-summary
                    :summary="t('common.settingsSummary.configured')">
                    <template #fields>
                      <ImageUpload
                        :model-value="item.icon_svg"
                        mode="svg"
                        size="sm"
                        :upload-label="t('admin.settings.customMenu.uploadSvg')"
                        :remove-label="t('admin.settings.customMenu.removeSvg')"
                        @update:model-value="(v: string) => (item.icon_svg = v)"
                      />
                    </template>
                  </SettingRow>
                </div>
              </div>
              <!-- Add button -->
              <UButton icon="i-lucide-plus" @click="addMenuItem" variant="link" class="w-full justify-center">
                {{ t("admin.settings.customMenu.add") }}
              </UButton>
            </SettingPanel>
          </SettingsSection>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from "vue-i18n";
import ImageUpload from "@/components/common/ImageUpload.vue";
import Select from "@/components/common/Select.vue";
import SettingGroup from "@/components/common/SettingGroup.vue";
import SettingPanel from "@/components/common/SettingPanel.vue";
import SettingRow from "@/components/common/SettingRow.vue";
import SettingsSection from "@/views/admin/settings/SettingsSection.vue";
import Toggle from "@/components/common/Toggle.vue";
import { useSettingsContext } from "./settingsContext";

const { t } = useI18n();
const {
  addEndpoint,
  addMenuItem,
  form,
  moveMenuItem,
  normalizeEndpointThreshold,
  removeEndpoint,
  removeMenuItem,
  tablePageSizeOptionsInput,
} = useSettingsContext();
</script>
