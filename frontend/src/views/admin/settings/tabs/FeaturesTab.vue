<template>
  <div class="flex flex-col gap-4 sm:gap-6 lg:gap-12">
        <SettingsSection id="settings-features-channel-monitor" :title="t('admin.settings.features.channelMonitor.title')">
          <template #description>
            <span class="block">
              {{ t('admin.settings.features.channelMonitor.description') }}
            </span>
            <span class="block mt-1">
              <router-link
                to="/admin/channels/monitor"
                class="inline-flex items-center gap-1 text-primary hover:underline"
              >
                {{ t('admin.settings.features.channelMonitor.configureLink') }}
                <span aria-hidden="true">→</span>
              </router-link>
            </span>
          </template>
          <SettingPanel>
            <SettingGroup>
              <SettingRow
                :label="t('admin.settings.features.channelMonitor.enabled')"
                :hint="t('admin.settings.features.channelMonitor.enabledHint')"
                :on="form.channel_monitor_enabled">
                <template #control>
                  <Toggle v-model="form.channel_monitor_enabled" />
                </template>
              </SettingRow>
              <template v-if="form.channel_monitor_enabled">
                <SettingRow
                  :label="t('admin.settings.features.channelMonitor.hideThroughput')"
                  :hint="t('admin.settings.features.channelMonitor.hideThroughputHint')"
                  :on="form.channel_monitor_hide_throughput">
                  <template #control>
                    <Toggle v-model="form.channel_monitor_hide_throughput" />
                  </template>
                </SettingRow>
                <SettingRow
                  :label="t('admin.settings.features.channelMonitor.hideUserRanking')"
                  :hint="t('admin.settings.features.channelMonitor.hideUserRankingHint')"
                  :on="form.channel_monitor_hide_user_ranking">
                  <template #control>
                    <Toggle v-model="form.channel_monitor_hide_user_ranking" />
                  </template>
                </SettingRow>
              </template>
            </SettingGroup>
          </SettingPanel>
        </SettingsSection>

        <SettingsSection :title="t('admin.settings.features.availableChannels.title')">
          <template #description>
            <span class="block">
              {{ t('admin.settings.features.availableChannels.description') }}
            </span>
            <span class="block mt-1">
              <router-link
                to="/admin/channels/pricing"
                class="inline-flex items-center gap-1 text-primary hover:underline"
              >
                {{ t('admin.settings.features.availableChannels.configureLink') }}
                <span aria-hidden="true">→</span>
              </router-link>
            </span>
          </template>
          <SettingPanel hide-summary>
            <SettingGroup>
              <SettingRow
                :label="t('admin.settings.features.availableChannels.enabled')"
                :hint="t('admin.settings.features.availableChannels.enabledHint')"
                :on="form.available_channels_enabled">
                <template #control>
                  <Toggle v-model="form.available_channels_enabled" />
                </template>
              </SettingRow>
            </SettingGroup>
          </SettingPanel>
        </SettingsSection>

        <SettingsSection :title="t('admin.settings.features.teams.title')">
          <template #description>
            <span class="block">
              {{ t('admin.settings.features.teams.description') }}
            </span>
            <span class="block mt-1">
              <router-link
                to="/admin/teams"
                class="inline-flex items-center gap-1 text-primary hover:underline"
              >
                {{ t('admin.settings.features.teams.configureLink') }}
                <span aria-hidden="true">→</span>
              </router-link>
            </span>
          </template>
          <SettingPanel hide-summary>
            <SettingGroup>
              <SettingRow
                :label="t('admin.settings.features.teams.enabled')"
                :hint="t('admin.settings.features.teams.enabledHint')"
                :on="form.teams_enabled">
                <template #control>
                  <Toggle v-model="form.teams_enabled" />
                </template>
              </SettingRow>
            </SettingGroup>
          </SettingPanel>
        </SettingsSection>

        <SettingsSection :title="t('admin.settings.features.subsite.title')">
          <template #description>
            <span class="block">
              {{ t('admin.settings.features.subsite.description') }}
            </span>
            <span v-if="form.subsite_enabled" class="block mt-1">
              <router-link
                to="/admin/subsites"
                class="inline-flex items-center gap-1 text-primary hover:underline"
              >
                {{ t('admin.settings.features.subsite.configureLink') }}
                <span aria-hidden="true">→</span>
              </router-link>
            </span>
          </template>
          <SettingPanel hide-summary>
            <SettingGroup>
              <SettingRow
                :label="t('admin.settings.features.subsite.enabled')"
                :hint="t('admin.settings.features.subsite.enabledHint')"
                :on="form.subsite_enabled">
                <template #control>
                  <Toggle v-model="form.subsite_enabled" data-testid="subsite-enabled-toggle" />
                </template>
              </SettingRow>
            </SettingGroup>
          </SettingPanel>
        </SettingsSection>

        <SettingsSection
          :title="t('admin.settings.features.aiTools.title')"
          :description="t('admin.settings.features.aiTools.description')"
        >
          <SettingPanel hide-summary>
            <SettingGroup>
              <SettingRow
                :label="t('admin.settings.features.aiTools.enabled')"
                :hint="t('admin.settings.features.aiTools.enabledHint')"
                :on="form.ai_tools_enabled">
                <template #control>
                  <Toggle v-model="form.ai_tools_enabled" data-testid="ai-tools-enabled-toggle" />
                </template>
              </SettingRow>
            </SettingGroup>
          </SettingPanel>
        </SettingsSection>

        <SettingsSection
          :title="t('admin.settings.features.userProfile.title')"
          :description="t('admin.settings.features.userProfile.description')"
        >
          <SettingPanel hide-summary>
            <SettingGroup>
              <SettingRow
                :label="t('admin.settings.features.userProfile.personalApiKey')"
                :hint="t('admin.settings.features.userProfile.personalApiKeyHint')"
                :on="form.personal_api_key_enabled">
                <template #control>
                  <Toggle v-model="form.personal_api_key_enabled" data-testid="personal-api-key-enabled-toggle" />
                </template>
              </SettingRow>
              <SettingRow
                :label="t('admin.settings.features.userProfile.apiKeyCreateVerification')"
                :hint="t('admin.settings.features.userProfile.apiKeyCreateVerificationHint')"
                :on="form.api_key_create_verification_enabled">
                <template #control>
                  <Toggle v-model="form.api_key_create_verification_enabled" data-testid="api-key-create-verification-enabled-toggle" />
                </template>
              </SettingRow>
              <SettingRow
                :label="t('admin.settings.features.userProfile.barkNotify')"
                :hint="t('admin.settings.features.userProfile.barkNotifyHint')"
                :on="form.bark_notify_enabled">
                <template #control>
                  <Toggle v-model="form.bark_notify_enabled" data-testid="bark-notify-enabled-toggle" />
                </template>
              </SettingRow>
              <SettingRow
                :label="t('admin.settings.features.userProfile.feishuNotify')"
                :hint="t('admin.settings.features.userProfile.feishuNotifyHint')"
                :on="form.feishu_notify_enabled">
                <template #control>
                  <Toggle
                    v-model="form.feishu_notify_enabled"
                    :aria-label="t('admin.settings.features.userProfile.feishuNotify')"
                    data-testid="feishu-notify-enabled-toggle"
                  />
                </template>
              </SettingRow>
              <SettingRow
                :label="t('admin.settings.features.userProfile.wecomNotify')"
                :hint="t('admin.settings.features.userProfile.wecomNotifyHint')"
                :on="form.wecom_notify_enabled">
                <template #control>
                  <Toggle
                    v-model="form.wecom_notify_enabled"
                    :aria-label="t('admin.settings.features.userProfile.wecomNotify')"
                    data-testid="wecom-notify-enabled-toggle"
                  />
                </template>
              </SettingRow>
            </SettingGroup>
          </SettingPanel>
        </SettingsSection>

        <SettingsSection
          :title="t('admin.settings.features.modelPlaza.title')"
          :description="t('admin.settings.features.modelPlaza.description')"
        >
          <SettingPanel hide-summary>
            <SettingGroup>
              <SettingRow
                :label="t('admin.settings.features.modelPlaza.enabled')"
                :hint="t('admin.settings.features.modelPlaza.enabledHint')"
                :on="form.model_plaza_enabled">
                <template #control>
                  <Toggle v-model="form.model_plaza_enabled" />
                </template>
              </SettingRow>
              <SettingRow
                v-if="form.model_plaza_enabled"
                :label="t('admin.settings.features.modelPlaza.requireAuth')"
                :hint="t('admin.settings.features.modelPlaza.requireAuthHint')"
                :on="form.model_plaza_require_auth">
                <template #control>
                  <Toggle v-model="form.model_plaza_require_auth" />
                </template>
              </SettingRow>
              <SettingRow
                v-if="form.model_plaza_enabled"
                :label="t('admin.settings.features.modelPlaza.priceDescription')"
                :hint="t('admin.settings.features.modelPlaza.priceDescriptionHint')"
                :on="true"
                :in-summary="false"
                persistent-summary
                :summary="form.model_plaza_description ? t('common.settingsSummary.configured') : t('common.settingsSummary.notSet')">
                <template #fields>
                  <UTextarea v-model="form.model_plaza_description" :rows="6" class="w-full font-mono" />
                </template>
              </SettingRow>
            </SettingGroup>
          </SettingPanel>
        </SettingsSection>

        <SettingsSection :title="t('admin.settings.features.riskControl.title')">
          <template #description>
            <span class="block">
              {{ t('admin.settings.features.riskControl.description') }}
            </span>
            <span class="block mt-1">
              <router-link to="/admin/risk-control" class="inline-flex items-center gap-1 text-primary hover:underline">
                {{ t('admin.settings.features.riskControl.configureLink') }}
                <span aria-hidden="true">→</span>
              </router-link>
            </span>
          </template>
          <SettingPanel hide-summary>
            <SettingGroup>
              <SettingRow
                :label="t('admin.settings.features.riskControl.enabled')"
                :hint="t('admin.settings.features.riskControl.enabledHint')"
                :on="form.risk_control_enabled">
                <template #control>
                  <Toggle v-model="form.risk_control_enabled" />
                </template>
              </SettingRow>
              <SettingRow
                :label="t('admin.settings.features.riskControl.cyberSessionBlock')"
                :hint="t('admin.settings.features.riskControl.cyberSessionBlockHint')"
                :on="form.cyber_session_block_enabled">
                <template #control>
                  <Toggle v-model="form.cyber_session_block_enabled" />
                </template>
              </SettingRow>
              <SettingRow
                v-if="form.cyber_session_block_enabled"
                :label="t('admin.settings.features.riskControl.cyberSessionBlockTTL')"
                :on="true"
                :in-summary="false">
                <template #control>
                  <UInput v-model.number="form.cyber_session_block_ttl_seconds" type="number" min="1" class="w-32" />
                </template>
              </SettingRow>
            </SettingGroup>
          </SettingPanel>
        </SettingsSection>

        <!-- Affiliate (邀请返利) feature card -->
        <SettingsSection
          :title="t('admin.settings.features.affiliate.title')"
          :description="t('admin.settings.features.affiliate.description')"
        >
          <SettingPanel hide-summary>
            <SettingGroup>
              <SettingRow
                :label="t('admin.settings.features.affiliate.enabled')"
                :hint="t('admin.settings.features.affiliate.enabledHint')"
                :on="form.affiliate_enabled">
                <template #control>
                  <Toggle v-model="form.affiliate_enabled" />
                </template>
              </SettingRow>
            <template v-if="form.affiliate_enabled">
              <SettingRow
                :label="t('admin.settings.features.affiliate.adminRechargeRebate')"
                :hint="t('admin.settings.features.affiliate.adminRechargeRebateHint')"
                :on="form.affiliate_admin_recharge_enabled">
                <template #control>
                  <Toggle v-model="form.affiliate_admin_recharge_enabled" />
                </template>
              </SettingRow>
              <SettingRow
                :label="t('admin.settings.features.affiliate.rebateRate')"
                :hint="t('admin.settings.features.affiliate.rebateRateHint')"
                :on="true"
                :in-summary="false">
                <template #control>
                  <div class="relative">
                    <UInput
                      v-model.number="form.affiliate_rebate_rate"
                      type="number"
                      step="0.01"
                      min="0"
                      max="100"
                      placeholder="20"
                      class="w-full"
                    />
                    <span class="pointer-events-none absolute right-3 top-1/2 -translate-y-1/2 text-dimmed">%</span>
                  </div>
                </template>
              </SettingRow>
              <SettingRow
                :label="t('admin.settings.features.affiliate.freezeHours')"
                :hint="t('admin.settings.features.affiliate.freezeHoursDesc')"
                :on="true"
                :in-summary="false">
                <template #control>
                  <UInput
                    v-model.number="form.affiliate_rebate_freeze_hours"
                    type="number"
                    step="1"
                    min="0"
                    max="720"
                    class="w-32"
                  />
                </template>
              </SettingRow>
              <SettingRow
                :label="t('admin.settings.features.affiliate.durationDays')"
                :hint="t('admin.settings.features.affiliate.durationDaysDesc')"
                :on="true"
                :in-summary="false">
                <template #control>
                  <UInput
                    v-model.number="form.affiliate_rebate_duration_days"
                    type="number"
                    step="1"
                    min="0"
                    max="3650"
                    class="w-32"
                  />
                </template>
              </SettingRow>
              <SettingRow
                :label="t('admin.settings.features.affiliate.perInviteeCap')"
                :hint="t('admin.settings.features.affiliate.perInviteeCapDesc')"
                :on="true"
                :in-summary="false">
                <template #control>
                  <UInput
                    v-model.number="form.affiliate_rebate_per_invitee_cap"
                    type="number"
                    step="0.01"
                    min="0"
                    class="w-32"
                  />
                </template>
              </SettingRow>
              <SettingRow
                :label="t('admin.settings.features.affiliate.withdrawalEnabled')"
                :hint="t('admin.settings.features.affiliate.withdrawalEnabledHint')"
                :on="Boolean(form.affiliate_withdrawal_enabled)">
                <template #control>
                  <div class="flex flex-wrap items-center gap-2">
                    <UButton
                      size="xs"
                      color="neutral"
                      variant="outline"
                      icon="i-kubai-banknote"
                      :label="t('admin.settings.features.affiliate.openWithdrawalsReview')"
                      data-testid="settings-open-affiliate-withdrawals-btn"
                      @click="goToAffiliateWithdrawals"
                    />
                    <Toggle
                      :model-value="Boolean(form.affiliate_withdrawal_enabled)"
                      data-testid="settings-affiliate-withdrawal-toggle"
                      @update:model-value="form.affiliate_withdrawal_enabled = $event"
                    />
                  </div>
                </template>
              </SettingRow>
              <SettingRow
                v-if="form.affiliate_withdrawal_enabled"
                :label="t('admin.settings.features.affiliate.minWithdrawalAmount')"
                :hint="t('admin.settings.features.affiliate.minWithdrawalAmountHint')"
                :on="true"
                :in-summary="false">
                <template #control>
                  <UInput
                    v-model.number="form.affiliate_min_withdrawal_amount"
                    type="number"
                    step="1"
                    min="1"
                    max="100000"
                    placeholder="10"
                    class="w-36"
                    :ui="{ base: 'tabular-nums' }"
                    data-testid="settings-affiliate-min-withdrawal-input"
                  >
                    <template #leading>
                      <span class="text-sm text-dimmed">$</span>
                    </template>
                  </UInput>
                </template>
              </SettingRow>
              <SettingRow
                v-if="form.affiliate_withdrawal_enabled"
                :label="t('admin.settings.features.affiliate.withdrawalAutoApprove')"
                :hint="t('admin.settings.features.affiliate.withdrawalAutoApproveHint')"
                :on="Boolean(form.affiliate_withdrawal_auto_approve)"
                :in-summary="false">
                <template #control>
                  <Toggle
                    :model-value="Boolean(form.affiliate_withdrawal_auto_approve)"
                    data-testid="settings-affiliate-withdrawal-auto-approve-toggle"
                    @update:model-value="form.affiliate_withdrawal_auto_approve = $event"
                  />
                </template>
              </SettingRow>
              <!-- 专属用户管理 -->
              <SettingRow
                :label="t('admin.settings.features.affiliate.customUsers.title')"
                :hint="t('admin.settings.features.affiliate.customUsers.description')"
                :on="true"
                :in-summary="false"
                persistent-summary
                :summary="t('common.settingsSummary.configured')">
                <template #fields>
                  <UButton @click="openAffiliateModal(null)" size="sm">
                    + {{ t('admin.settings.features.affiliate.customUsers.addButton') }}
                  </UButton>
                </template>
              </SettingRow>
              <!-- The custom-user list belongs to the row above: indented under it, closed by the group's last line. -->
              <div class="grid gap-3 ps-4 pb-3">
              <div class="flex items-center gap-2">
                <UInput
                  v-model="affiliateState.search"
                  type="text"
                  :placeholder="t('admin.settings.features.affiliate.customUsers.searchPlaceholder')"
                  @input="onAffiliateSearchInput"
                  class="flex-1"
                />
                <UButton
                  v-if="affiliateState.selected.length > 0"
                  @click="openAffiliateBatchModal"
                  color="neutral"
                  variant="outline"
                  size="sm"
                >
                  {{ t('admin.settings.features.affiliate.customUsers.batchButton', { count: affiliateState.selected.length }) }}
                </UButton>
              </div>
              <UTable
                :data="affiliateState.entries"
                :columns="affiliateTableColumns"
                :loading="affiliateState.loading"
                :empty="t('admin.settings.features.affiliate.customUsers.empty')"
                :ui="{ th: 'px-3 py-2 text-xs', td: 'px-3 py-2 text-sm' }"
              >
                <template #select-header>
                  <UCheckbox
                    :model-value="affiliateState.entries.length > 0 && affiliateState.selected.length === affiliateState.entries.length"
                    @update:model-value="toggleAffiliateSelectAll"
                  />
                </template>
                <template #select-cell="{ row }">
                  <UCheckbox
                    :model-value="affiliateState.selected.includes(row.original.user_id)"
                    @update:model-value="toggleAffiliateSelect(row.original.user_id)"
                  />
                </template>
                <template #email-cell="{ row }">
                  <span class="text-highlighted">{{ row.original.email }}</span>
                </template>
                <template #aff_code-cell="{ row }">
                  <span class="font-mono">{{ row.original.aff_code }}</span>
                  <UBadge v-if="row.original.aff_code_custom" color="primary" variant="subtle" size="sm" class="ml-1">
                    {{ t('admin.settings.features.affiliate.customUsers.customBadge') }}
                  </UBadge>
                </template>
                <template #rate-cell="{ row }">
                  <span v-if="row.original.aff_rebate_rate_percent != null">{{ row.original.aff_rebate_rate_percent }}%</span>
                  <span v-else class="text-dimmed">{{ t('admin.settings.features.affiliate.customUsers.useGlobal') }}</span>
                </template>
                <template #actions-cell="{ row }">
                  <div class="flex items-center gap-1">
                    <UButton
                      icon="i-kubai-pencil"
                      color="neutral"
                      variant="ghost"
                      size="sm"
                      square
                      :aria-label="t('common.edit')"
                      @click="openAffiliateModal(row.original)"
                    />
                    <UButton
                      icon="i-kubai-trash"
                      color="error"
                      variant="ghost"
                      size="sm"
                      square
                      :aria-label="t('common.delete')"
                      @click="askResetAffiliateUser(row.original)"
                    />
                  </div>
                </template>
              </UTable>
              <div
                v-if="affiliateState.total > affiliateState.pageSize"
                class="flex items-center justify-between text-sm"
              >
                <span class="text-muted">
                  {{ t('admin.settings.features.affiliate.customUsers.totalLabel', { total: affiliateState.total }) }}
                </span>
                <div class="flex items-center gap-2">
                  <UButton
                    :disabled="affiliateState.page <= 1"
                    @click="changeAffiliatePage(affiliateState.page - 1)"
                    color="neutral"
                    variant="outline"
                    size="sm"
                  >
                    {{ t('pagination.previous') }}
                  </UButton>
                  <span class="text-muted">{{ affiliateState.page }} / {{ Math.max(1, Math.ceil(affiliateState.total / affiliateState.pageSize)) }}</span>
                  <UButton
                    :disabled="affiliateState.page >= Math.ceil(affiliateState.total / affiliateState.pageSize)"
                    @click="changeAffiliatePage(affiliateState.page + 1)"
                    color="neutral"
                    variant="outline"
                    size="sm"
                  >
                    {{ t('pagination.next') }}
                  </UButton>
                </div>
              </div>
              </div>
            </template>
            </SettingGroup>
          </SettingPanel>
        </SettingsSection>

        <!-- Affiliate add/edit modal -->
        <BaseDialog
          :show="affiliateModal.open"
          :title="affiliateModal.mode === 'add' ? t('admin.settings.features.affiliate.modal.addTitle') : t('admin.settings.features.affiliate.modal.editTitle')"
          width="narrow"
          @close="closeAffiliateModal"
        >
          <SettingGroup>
            <!-- Picking the user is the first thing this dialog asks for, so its row starts open. -->
            <SettingRow
              v-if="affiliateModal.mode === 'add'"
              default-open
              :label="t('admin.settings.features.affiliate.modal.userLabel')"
              :on="true"
              :in-summary="false"
              persistent-summary
              :summary="affiliateModal.selectedUser ? affiliateModal.selectedUser.email : t('common.settingsSummary.notSet')">
              <template #fields>
                <div
                  v-if="affiliateModal.selectedUser"
                  class="flex min-w-0 items-center justify-between gap-3 rounded-md bg-elevated px-3 py-1.5"
                >
                  <span class="min-w-0 truncate text-sm text-highlighted">
                    {{ affiliateModal.selectedUser.email }}
                    <span class="text-muted">({{ affiliateModal.selectedUser.username }})</span>
                  </span>
                  <UButton
                    :title="t('admin.settings.features.affiliate.modal.changeUser')"
                    @click="clearSelectedAffiliateUser"
                    color="error"
                    variant="ghost"
                  >
                    ×
                  </UButton>
                </div>
                <template v-else>
                  <UInput
                    v-model="affiliateModal.userQuery"
                    type="text"
                    :placeholder="t('admin.settings.features.affiliate.modal.userPlaceholder')"
                    @input="onAffiliateUserSearchInput"
                    class="w-full"
                  />
                  <div
                    v-if="affiliateModal.userResults.length > 0"
                    class="mt-1 max-h-40 overflow-y-auto rounded-sm border border-default"
                  >
                    <UButton
                      v-for="u in affiliateModal.userResults"
                      :key="u.id"
                      @click="selectAffiliateUser(u)"
                      color="neutral"
                      variant="ghost"
                      size="sm"
                      class="w-full"
                    >
                      {{ u.email }} <span class="text-xs text-muted">({{ u.username }})</span>
                    </UButton>
                  </div>
                </template>
              </template>
            </SettingRow>
            <SettingRow
                  wide-control
              v-else
              :label="t('admin.settings.features.affiliate.modal.userLabel')"
              :on="true"
              :in-summary="false">
              <template #control>
                <UInput
                  type="text"
                  :value="affiliateModal.editingEntry ? affiliateModal.editingEntry.email : ''"
                  disabled
                  class="w-full"
                />
              </template>
            </SettingRow>

            <SettingRow
                  wide-control
              :label="t('admin.settings.features.affiliate.modal.codeLabel')"
              :hint="t('admin.settings.features.affiliate.modal.codeHint')"
              :on="true"
              :in-summary="false">
              <template #control>
                <UInput
                  v-model="affiliateModal.code"
                  type="text"
                  :placeholder="t('admin.settings.features.affiliate.modal.codePlaceholder')"
                  maxlength="32"
                  class="w-full font-mono"
                />
              </template>
            </SettingRow>

            <SettingRow
              :label="t('admin.settings.features.affiliate.modal.rateLabel')"
              :hint="t('admin.settings.features.affiliate.modal.rateHint')"
              :on="true"
              :in-summary="false">
              <template #control>
                <div class="relative">
                  <UInput
                    :model-value="(affiliateModal.rate as string)"
                    @update:model-value="affiliateModal.rate = $event"
                    type="number"
                    step="0.01"
                    min="0"
                    max="100"
                    :placeholder="t('admin.settings.features.affiliate.modal.ratePlaceholder')"
                    class="w-full"
                  />
                  <span class="pointer-events-none absolute right-3 top-1/2 -translate-y-1/2 text-dimmed">%</span>
                </div>
              </template>
            </SettingRow>
          </SettingGroup>
          <div
            v-if="affiliateModal.mode === 'edit' && affiliateModal.editingEntry"
            class="mt-5 border-t border-default pt-4"
          >
            <div class="flex items-center justify-between gap-2">
              <div class="flex items-center">
                <h4 class="text-sm font-semibold text-highlighted">
                  {{ t('admin.settings.features.affiliate.codes.title') }}
                </h4>
                <HelpTooltip
                  trigger="auto"
                  :content="t('admin.settings.features.affiliate.codes.hint', { max: affiliateModal.codesQuota.max })"
                  :aria-label="t('admin.settings.features.affiliate.codes.title')"
                />
              </div>
              <span>
                {{ t('admin.settings.features.affiliate.codes.quota', { used: affiliateModal.codesQuota.used, max: affiliateModal.codesQuota.max }) }}
              </span>
            </div>

            <!-- 默认码只读 -->
            <div class="mt-3 flex items-center gap-2 rounded-md border border-default bg-elevated px-3 py-2">
              <span class="shrink-0">{{ t('admin.settings.features.affiliate.codes.defaultBadge') }}</span>
              <code class="min-w-0 flex-1 truncate font-mono text-sm text-highlighted">{{ affiliateModal.editingEntry.aff_code }}</code>
              <span class="shrink-0 text-xs text-muted">
                {{ t('admin.settings.features.affiliate.codes.stats', { count: affiliateModal.defaultInviteCount, amount: formatCurrency(affiliateModal.defaultRebateAmount) }) }}
              </span>
            </div>

            <p v-if="affiliateModal.codesLoading" class="mt-3 text-xs text-dimmed">
              {{ t('admin.settings.features.affiliate.codes.loading') }}
            </p>
            <p v-else-if="affiliateModal.codes.length === 0" class="mt-3 text-xs text-dimmed">
              {{ t('admin.settings.features.affiliate.codes.empty') }}
            </p>
            <ul v-else class="mt-3 space-y-2">
              <li
                v-for="c in affiliateModal.codes"
                :key="c.code"
                class="flex items-center gap-2 rounded-md border border-default px-3 py-2"
              >
                <span class="shrink-0">
                  {{ c.created_by_admin ? t('admin.settings.features.affiliate.codes.adminBadge') : t('admin.settings.features.affiliate.codes.userBadge') }}
                </span>
                <code class="min-w-0 flex-1 truncate font-mono text-sm text-highlighted">{{ c.code }}</code>
                <span class="shrink-0 text-xs text-muted">
                  {{ t('admin.settings.features.affiliate.codes.stats', { count: c.invite_count ?? 0, amount: formatCurrency(c.rebate_amount ?? 0) }) }}
                </span>
                <span v-if="c.retired" class="shrink-0">{{ t('admin.settings.features.affiliate.codes.retiredBadge') }}</span>
                <UButton
                  v-if="!c.retired"
                  :disabled="affiliateModal.codesSaving"
                  @click="removeAffiliateCode(c.code)"
                  color="error"
                  variant="soft"
                  size="sm"
                  class="shrink-0"
                >
                  {{ affiliateModal.codesSaving ? t('admin.settings.features.affiliate.codes.removing') : t('admin.settings.features.affiliate.codes.remove') }}
                </UButton>
              </li>
            </ul>

            <div class="mt-3 flex items-center gap-2">
              <UInput
                v-model="affiliateModal.newCode"
                type="text"
                maxlength="32"
                :placeholder="t('admin.settings.features.affiliate.codes.placeholder')"
                @keyup.enter="addAffiliateCode"
                class="flex-1 font-mono"
              />
              <UButton
                :disabled="affiliateModal.codesSaving || !affiliateModal.newCode.trim() || affiliateModal.codesQuota.limit <= 0"
                @click="addAffiliateCode"
                color="neutral"
                variant="outline"
                class="shrink-0"
              >
                {{ affiliateModal.codesSaving ? t('admin.settings.features.affiliate.codes.adding') : t('admin.settings.features.affiliate.codes.addButton') }}
              </UButton>
            </div>
          </div>
          <div class="mt-6 flex items-center justify-between gap-3">
            <p v-if="!affiliateModalCanSubmit" class="text-xs text-muted">
              {{ t('admin.settings.features.affiliate.modal.errorEmpty') }}
            </p>
            <span v-else></span>
            <div class="flex gap-2">
              <UButton @click="closeAffiliateModal" color="neutral" variant="outline">
                {{ t('common.cancel') }}
              </UButton>
              <UButton :disabled="affiliateModal.saving || !affiliateModalCanSubmit" @click="submitAffiliateModal">
                {{ affiliateModal.saving ? t('common.saving') : t('common.save') }}
              </UButton>
            </div>
          </div>
        </BaseDialog>

        <!-- Affiliate batch rate modal -->
        <BaseDialog
          :show="affiliateBatchModal.open"
          :title="t('admin.settings.features.affiliate.batchModal.title', { count: affiliateState.selected.length })"
          :help="t('admin.settings.features.affiliate.batchModal.hint')"
          width="narrow"
          @close="affiliateBatchModal.open = false"
        >
          <HintFormField
            :label="t('admin.settings.features.affiliate.modal.rateLabel')"
            :hint="t('admin.settings.features.affiliate.batchModal.clearHint')"
          >
            <div class="relative">
              <UInput
                :model-value="(affiliateBatchModal.rate as string)"
                @update:model-value="affiliateBatchModal.rate = $event"
                type="number"
                step="0.01"
                min="0"
                max="100"
                :placeholder="t('admin.settings.features.affiliate.batchModal.placeholder')"
                class="w-full"
              />
              <span class="pointer-events-none absolute right-3 top-1/2 -translate-y-1/2 text-dimmed">%</span>
            </div>
          </HintFormField>
          <template #footer>
            <div class="flex justify-end gap-3">
              <UButton @click="affiliateBatchModal.open = false" color="neutral" variant="outline">
                {{ t('common.cancel') }}
              </UButton>
              <UButton :disabled="affiliateBatchModal.saving" @click="submitAffiliateBatchModal">
                {{ affiliateBatchModal.saving ? t('common.saving') : t('common.save') }}
              </UButton>
            </div>
          </template>
        </BaseDialog>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from "vue-i18n";
import { useRouter } from "vue-router";
import BaseDialog from "@/components/common/BaseDialog.vue";
import HelpTooltip from "@/components/common/HelpTooltip.vue";
import HintFormField from "@/components/common/HintFormField.vue";
import SettingGroup from "@/components/common/SettingGroup.vue";
import SettingPanel from "@/components/common/SettingPanel.vue";
import SettingRow from "@/components/common/SettingRow.vue";
import SettingsSection from "@/views/admin/settings/SettingsSection.vue";
import Toggle from "@/components/common/Toggle.vue";
import { formatCurrency } from "@/utils/format";
import { useSettingsContext } from "./settingsContext";

const { t } = useI18n();
let router: ReturnType<typeof useRouter> | null = null;
try {
  router = useRouter();
} catch {
  router = null;
}

function goToAffiliateWithdrawals() {
  if (router && typeof router.push === "function") {
    void router.push("/admin/affiliates/withdrawals");
  } else if (typeof window !== "undefined") {
    window.location.assign("/admin/affiliates/withdrawals");
  }
}
const {
  addAffiliateCode,
  affiliateBatchModal,
  affiliateModal,
  affiliateModalCanSubmit,
  affiliateState,
  affiliateTableColumns,
  askResetAffiliateUser,
  changeAffiliatePage,
  clearSelectedAffiliateUser,
  closeAffiliateModal,
  form,
  onAffiliateSearchInput,
  onAffiliateUserSearchInput,
  openAffiliateBatchModal,
  openAffiliateModal,
  removeAffiliateCode,
  selectAffiliateUser,
  submitAffiliateBatchModal,
  submitAffiliateModal,
  toggleAffiliateSelect,
  toggleAffiliateSelectAll,
} = useSettingsContext();
</script>
