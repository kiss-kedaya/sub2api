<template>
  <div id="settings-agreement" class="flex flex-col gap-4 sm:gap-6 lg:gap-12">
          <SettingsSection>
            <SettingPanel hide-summary>
              <SettingGroup>
                <SettingRow
                  :label="localText('登录条款确认', 'Login agreement')"
                  :hint="localText(
                          '控制登录页是否要求用户先阅读并同意服务条款、隐私政策或其他 Markdown 文档。',
                          'Control whether the login page requires users to accept Markdown policy documents first.',
                        )"
                  :on="!!form.login_agreement_enabled"
                  :in-summary="false">
                  <template #control>
                    <div class="flex items-center gap-3">
                      <span class="text-sm text-toned">
                        {{ form.login_agreement_enabled ? localText("已启用", "Enabled") : localText("未启用", "Disabled") }}
                      </span>
                      <Toggle v-model="form.login_agreement_enabled" />
                    </div>
                  </template>
                </SettingRow>
                <SettingRow
                  :label="localText('展示形式', 'Display mode')"
                  :hint="form.login_agreement_mode === 'checkbox'
                       ? localText('复选框会显示在登录按钮下方，未勾选前所有登录入口禁用。', 'The checkbox appears below the login button and gates all login actions.')
                       : localText('弹窗会在登录页打开，用户拒绝后所有登录入口保持禁用。', 'The modal opens on the login page and gates all login actions until accepted.')"
                  :on="true"
                  :in-summary="false">
                  <template #control>
                    <div class="settings-segmented rounded-lg" role="group" :aria-label="localText('展示形式', 'Display mode')">
                      <UButton
                        icon="i-lucide-shield"
                        @click="form.login_agreement_mode = 'modal'"
                        color="neutral"
                        :variant="form.login_agreement_mode === 'modal' ? 'outline' : 'ghost'"
                        :aria-pressed="form.login_agreement_mode === 'modal'"
                        size="sm"
                        class="justify-center"
                      >
                        {{ localText("弹窗", "Modal") }}
                      </UButton>
                      <UButton
                        icon="i-lucide-circle-check"
                        @click="form.login_agreement_mode = 'checkbox'"
                        color="neutral"
                        :variant="form.login_agreement_mode === 'checkbox' ? 'outline' : 'ghost'"
                        :aria-pressed="form.login_agreement_mode === 'checkbox'"
                        size="sm"
                        class="justify-center"
                      >
                        {{ localText("复选框", "Checkbox") }}
                      </UButton>
                    </div>
                  </template>
                </SettingRow>
                <SettingRow
                  :label="localText('条款更新日期', 'Updated date')"
                  :hint="localText('日期或文档内容变化后，用户需要重新同意。', 'Changing the date or content requires fresh consent.')"
                  :on="true"
                  :in-summary="false">
                  <template #control>
                    <UInput v-model="form.login_agreement_updated_at" type="date" class="w-44" />
                  </template>
                </SettingRow>
                <SettingRow
                  :label="localText('协议文档', 'Agreement documents')"
                  :hint="localText(
                          '文档名称可自定义。正文留空时前台自动使用内置条款（按 OpenLux 结构改写，主体为本站运营方）。可一键填入隐私政策、服务条款、可接受使用政策、免责条款、退款政策、DPA、合规说明和支持地区。',
                          'Titles are customizable. Empty bodies fall back to bundled terms adapted from the OpenLux structure for this site. You can fill Privacy, Terms, AUP, Disclaimer, Refund, DPA, Compliance and Supported regions in one click.',
                        )"
                  :on="true"
                  :in-summary="false"
                  persistent-summary
                  :summary="t('common.settingsSummary.itemCount', { count: form.login_agreement_documents.length })">
                  <template #control>
                    <div class="flex flex-wrap items-center justify-end gap-2">
                      <UButton @click="fillBundledLoginAgreementDocuments" color="neutral" variant="outline" size="sm">
                        {{ localText("填入内置条款", "Fill bundled terms") }}
                      </UButton>
                      <UButton icon="i-lucide-plus" @click="addLoginAgreementDocument" size="sm">
                        {{ localText("添加文档", "Add document") }}
                      </UButton>
                    </div>
                  </template>
                </SettingRow>
              </SettingGroup>
              <SettingGroup
                v-for="(doc, index) in form.login_agreement_documents"
                :key="doc.id || index"
              >
                <!-- One document = one small group: its name and route as the heading, its three fields as rows. -->
                <div class="flex min-w-0 items-center justify-between gap-3 pb-1">
                  <div class="flex min-w-0 items-center gap-2.5">
                    <UIcon
                      :name="
                        index === 1
                          ? 'i-lucide-shield'
                          : index === 2
                            ? 'i-lucide-globe'
                            : index === 3
                              ? 'i-lucide-settings'
                              : 'i-lucide-file-text'
                      "
                      class="size-4 shrink-0 text-dimmed"
                    />
                    <p class="min-w-0 truncate text-[13px] font-semibold text-highlighted">
                      {{ doc.title || localText("未命名文档", "Untitled document") }}
                      <span class="ms-2 font-mono text-xs font-normal text-muted">{{ loginAgreementRoutePath(doc, index) }}</span>
                    </p>
                  </div>
                  <UButton
                    icon="i-lucide-trash-2"
                    square
                    size="sm"
                    :disabled="
                      form.login_agreement_enabled &&
                      form.login_agreement_documents.length <= 1
                    "
                    @click="removeLoginAgreementDocument(index)"
                    color="error"
                    variant="ghost"
                  />
                </div>
                <SettingRow
                  wide-control
                  :label="localText('文档名称', 'Document title')"
                  :on="true"
                  :in-summary="false">
                  <template #control>
                    <UInput
                      v-model="doc.title"
                      type="text"
                      :placeholder="localText('例如：服务条款', 'Example: Terms of Service')"
                      class="w-full"
                    />
                  </template>
                </SettingRow>
                <SettingRow
                  wide-control
                  :label="localText('路由标识', 'Route slug')"
                  :on="true"
                  :in-summary="false">
                  <template #control>
                    <div class="flex w-full min-w-0 items-center gap-1.5">
                      <span class="shrink-0 font-mono text-sm text-muted">/legal/</span>
                      <UInput v-model="doc.id" type="text" placeholder="privacy" class="min-w-0 flex-1 font-mono" />
                    </div>
                  </template>
                </SettingRow>
                <SettingRow
                  :label="localText('Markdown 内容', 'Markdown content')"
                  :on="true"
                  :in-summary="false"
                  persistent-summary
                  :summary="doc.content_md ? t('common.settingsSummary.configured') : t('common.settingsSummary.notSet')">
                  <template #fields>
                    <UTextarea
                      v-model="doc.content_md"
                      :rows="8"
                      :placeholder="localText('在这里填写正式 Markdown 内容。', 'Write the final Markdown content here.')"
                      class="w-full font-mono"
                    />
                  </template>
                </SettingRow>
              </SettingGroup>
            </SettingPanel>
           </SettingsSection>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from "vue-i18n";
import SettingGroup from "@/components/common/SettingGroup.vue";
import SettingPanel from "@/components/common/SettingPanel.vue";
import SettingRow from "@/components/common/SettingRow.vue";
import SettingsSection from "@/views/admin/settings/SettingsSection.vue";
import Toggle from "@/components/common/Toggle.vue";
import { useSettingsContext } from "./settingsContext";

const { t } = useI18n();
const {
  addLoginAgreementDocument,
  fillBundledLoginAgreementDocuments,
  form,
  localText,
  loginAgreementRoutePath,
  removeLoginAgreementDocument,
} = useSettingsContext();
</script>
