<template>
  <div class="flex flex-col gap-4 sm:gap-6 lg:gap-12">
          <!-- Overload Cooldown (529) Settings -->
          <SettingsSection
            :title="t('admin.settings.overloadCooldown.title')"
            :description="t('admin.settings.overloadCooldown.description')"
            :loading="overloadCooldownLoading"
          >
            <template #actions>
              <UButton
                :loading="overloadCooldownSaving"
                @click="saveOverloadCooldownSettings"
                :disabled="overloadCooldownSaving"
              >
                {{ overloadCooldownSaving ? t("common.saving") : t("common.save") }}
              </UButton>
            </template>
            <SettingPanel hide-summary>
              <SettingGroup flush>
                <SettingRow
                  :label="t('admin.settings.overloadCooldown.enabled')"
                  :hint="t('admin.settings.overloadCooldown.enabledHint')"
                  :on="overloadCooldownForm.enabled">
                  <template #control>
                    <Toggle v-model="overloadCooldownForm.enabled" />
                  </template>
                </SettingRow>
                <template v-if="overloadCooldownForm.enabled">
                  <SettingRow
                    :label="t('admin.settings.overloadCooldown.cooldownMinutes')"
                    :hint="t('admin.settings.overloadCooldown.cooldownMinutesHint')"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <UInput
                        v-model.number="overloadCooldownForm.cooldown_minutes"
                        type="number"
                        min="1"
                        max="120"
                        class="w-28"
                      />
                    </template>
                  </SettingRow>
                </template>
              </SettingGroup>
            </SettingPanel>
          </SettingsSection>

          <!-- Rate Limit Cooldown (429) Settings -->
          <SettingsSection
            :title="t('admin.settings.rateLimit429Cooldown.title')"
            :description="t('admin.settings.rateLimit429Cooldown.description')"
            :loading="rateLimit429CooldownLoading"
          >
            <template #actions>
              <UButton
                :loading="rateLimit429CooldownSaving"
                @click="saveRateLimit429CooldownSettings"
                :disabled="rateLimit429CooldownSaving"
              >
                {{ rateLimit429CooldownSaving ? t("common.saving") : t("common.save") }}
              </UButton>
            </template>
            <SettingPanel hide-summary>
              <SettingGroup flush>
                <SettingRow
                  :label="t('admin.settings.rateLimit429Cooldown.enabled')"
                  :hint="t('admin.settings.rateLimit429Cooldown.enabledHint')"
                  :on="rateLimit429CooldownForm.enabled">
                  <template #control>
                    <Toggle v-model="rateLimit429CooldownForm.enabled" />
                  </template>
                </SettingRow>
                <template v-if="rateLimit429CooldownForm.enabled">
                  <SettingRow
                    :label="t('admin.settings.rateLimit429Cooldown.cooldownSeconds')"
                    :hint="t('admin.settings.rateLimit429Cooldown.cooldownSecondsHint')"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <UInput
                        v-model.number="rateLimit429CooldownForm.cooldown_seconds"
                        type="number"
                        min="1"
                        max="7200"
                        class="w-28"
                      />
                    </template>
                  </SettingRow>
                </template>
              </SettingGroup>
            </SettingPanel>
          </SettingsSection>

          <!-- Stream Timeout Settings -->
          <SettingsSection
            :title="t('admin.settings.streamTimeout.title')"
            :description="t('admin.settings.streamTimeout.description')"
            :loading="streamTimeoutLoading"
          >
            <template #actions>
              <UButton
                :loading="streamTimeoutSaving"
                @click="saveStreamTimeoutSettings"
                :disabled="streamTimeoutSaving"
              >
                {{ streamTimeoutSaving ? t("common.saving") : t("common.save") }}
              </UButton>
            </template>
            <SettingPanel hide-summary>
              <!-- Loading State -->
              <!-- Enable Stream Timeout -->
              <SettingGroup flush>
                <SettingRow
                  :label="t('admin.settings.streamTimeout.enabled')"
                  :hint="t('admin.settings.streamTimeout.enabledHint')"
                  :on="streamTimeoutForm.enabled">
                  <template #control>
                    <Toggle v-model="streamTimeoutForm.enabled" />
                  </template>
                </SettingRow>
                <template v-if="streamTimeoutForm.enabled">
                  <!-- Action -->
                  <SettingRow
                    :label="t('admin.settings.streamTimeout.action')"
                    :hint="t('admin.settings.streamTimeout.actionHint')"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <Select
                        v-model="streamTimeoutForm.action"
                        :options="[{ value: 'temp_unsched', label: t('admin.settings.streamTimeout.actionTempUnsched') }, { value: 'error', label: t('admin.settings.streamTimeout.actionError') }, { value: 'none', label: t('admin.settings.streamTimeout.actionNone') }]"
                        class="w-36 sm:w-56"
                      />
                    </template>
                  </SettingRow>
                  <!-- Temp Unsched Minutes (only show when action is temp_unsched) -->
                  <SettingRow
                    v-if="streamTimeoutForm.action === 'temp_unsched'"
                    :label="t('admin.settings.streamTimeout.tempUnschedMinutes')"
                    :hint="t('admin.settings.streamTimeout.tempUnschedMinutesHint')"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <UInput
                        v-model.number="streamTimeoutForm.temp_unsched_minutes"
                        type="number"
                        min="1"
                        max="60"
                        class="w-28"
                      />
                    </template>
                  </SettingRow>
                  <!-- Threshold Count -->
                  <SettingRow
                    :label="t('admin.settings.streamTimeout.thresholdCount')"
                    :hint="t('admin.settings.streamTimeout.thresholdCountHint')"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <UInput
                        v-model.number="streamTimeoutForm.threshold_count"
                        type="number"
                        min="1"
                        max="10"
                        class="w-28"
                      />
                    </template>
                  </SettingRow>
                  <!-- Threshold Window Minutes -->
                  <SettingRow
                    :label="t('admin.settings.streamTimeout.thresholdWindowMinutes')"
                    :hint="t('admin.settings.streamTimeout.thresholdWindowMinutesHint')"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <UInput
                        v-model.number="streamTimeoutForm.threshold_window_minutes"
                        type="number"
                        min="1"
                        max="60"
                        class="w-28"
                      />
                    </template>
                  </SettingRow>
                </template>
              </SettingGroup>
              <!-- Save Button -->
            </SettingPanel>
          </SettingsSection>

          <!-- OpenAI Fast/Flex Policy Settings -->
          <SettingsSection
            :title="t('admin.settings.openaiFastPolicy.title')"
            :description="t('admin.settings.openaiFastPolicy.description')"
          >
            <SettingPanel hide-summary>
              <!-- Empty state -->
              <div
                v-if="openaiFastPolicyForm.rules.length === 0"
                class="flex flex-col items-center gap-1 rounded-lg border border-dashed border-default px-4 py-6 text-center"
              >
                <UIcon name="i-kubai-filter" class="size-5 text-dimmed" />
                <p class="text-sm text-muted">{{ t("admin.settings.openaiFastPolicy.empty") }}</p>
              </div>
              <!-- Rule Rows: the row line carries the rule's own summary; tier / action / scope and the rest unfold. -->
              <SettingGroup flush>
                <SettingRow
                  v-for="(rule, ruleIndex) in openaiFastPolicyForm.rules"
                  :key="ruleIndex"
                  :label="t('admin.settings.openaiFastPolicy.ruleHeader', { index: ruleIndex + 1, })"
                  :on="rule.action !== 'pass'"
                  :in-summary="false"
                >
                  <template #title>
                    <span class="shrink-0">{{ t("admin.settings.openaiFastPolicy.ruleHeader", { index: ruleIndex + 1, }) }}</span>
                    <span
                      class="flex min-w-0 items-center gap-x-1.5 overflow-hidden text-xs font-normal text-muted max-sm:[mask-image:linear-gradient(to_right,black_80%,transparent)]"
                      :data-testid="`openai-fast-policy-summary-${ruleIndex}`"
                    >
                      <span class="shrink-0 rounded-sm bg-elevated px-1.5 font-mono leading-5 text-toned">
                        {{ openaiFastPolicyTierOptions.find((o) => o.value === rule.service_tier)?.label ?? rule.service_tier }}
                      </span>
                      <span class="shrink-0 text-toned">
                        {{
                          t(
                            hasOpenAIFastPolicyTargetModels(rule)
                              ? "admin.settings.openaiFastPolicy.summaryTargetModels"
                              : "admin.settings.openaiFastPolicy.summaryAllModels",
                          )
                        }}
                      </span>
                      <span aria-hidden="true">→</span>
                      <span class="shrink-0 rounded-sm bg-primary/10 px-1.5 leading-5 font-medium text-primary">
                        {{ openaiFastPolicyActionSummary(rule.action) }}
                      </span>
                      <template v-if="hasOpenAIFastPolicyTargetModels(rule)">
                        <span aria-hidden="true">·</span>
                        <span class="truncate text-toned">
                          {{ t( "admin.settings.openaiFastPolicy.summaryOtherModels", ) }}
                        </span>
                        <span aria-hidden="true">→</span>
                        <span class="shrink-0 rounded-sm bg-elevated px-1.5 leading-5 font-medium text-toned">
                          {{ openaiFastPolicyActionSummary( rule.fallback_action || "pass", ) }}
                        </span>
                      </template>
                    </span>
                  </template>
                  <template #control>
                    <UButton
                      icon="i-kubai-trash"
                      square
                      :aria-label="t('admin.settings.openaiFastPolicy.removeRule')"
                      @click="removeOpenAIFastPolicyRule(ruleIndex)"
                      :title="t('admin.settings.openaiFastPolicy.removeRule')"
                      color="error"
                      variant="ghost"
                      size="sm"
                    />
                  </template>
                  <template #fields>
                    <div class="grid grid-cols-1 gap-4 sm:grid-cols-3">
                      <!-- Service Tier -->
                      <UFormField :label="t('admin.settings.openaiFastPolicy.serviceTier')">
                        <Select
                          :modelValue="rule.service_tier"
                          @update:modelValue="
                            rule.service_tier = $event as
                              | 'all'
                              | 'priority'
                              | 'flex'
                              | 'missing'
                          "
                          :options="openaiFastPolicyTierOptions"
                          class="w-full"
                        />
                      </UFormField>

                      <!-- Action -->
                      <UFormField :label="t('admin.settings.openaiFastPolicy.action')">
                        <Select
                          :modelValue="rule.action"
                          @update:modelValue="
                            rule.action = $event as
                              | 'pass'
                              | 'filter'
                              | 'block'
                              | 'force_priority'
                          "
                          :options="openaiFastPolicyActionOptions"
                          class="w-full"
                        />
                      </UFormField>

                      <!-- Scope -->
                      <UFormField :label="t('admin.settings.openaiFastPolicy.scope')">
                        <Select
                          :modelValue="rule.scope"
                          @update:modelValue="
                            rule.scope = $event as
                              | 'all'
                              | 'oauth'
                              | 'apikey'
                              | 'bedrock'
                          "
                          :options="openaiFastPolicyScopeOptions"
                          class="w-full"
                        />
                      </UFormField>
                    </div>

                    <!-- Error Message (only when action=block) -->
                    <HintFormField
                      v-if="rule.action === 'block'"
                      :label="t('admin.settings.openaiFastPolicy.errorMessage')"
                      :hint="t('admin.settings.openaiFastPolicy.errorMessageHint')"
                    >
                      <UInput
                        v-model="rule.error_message"
                        type="text"
                        :placeholder="
                          t(
                            'admin.settings.openaiFastPolicy.errorMessagePlaceholder',
                          )
                        "
                        class="w-full"
                      />
                    </HintFormField>

                    <!-- User Scope -->
                    <HintFormField
                      :label="t('admin.settings.openaiFastPolicy.userIds')"
                      :hint="t('admin.settings.openaiFastPolicy.userIdsHint')"
                    >
                      <OpenAIFastPolicyUserSelector
                        :model-value="rule.user_ids || []"
                        @update:model-value="rule.user_ids = $event"
                      />
                    </HintFormField>

                    <!-- Target Models -->
                    <UFormField
                      role="group"
                      :aria-labelledby="`openai-fast-policy-models-label-${ruleIndex}`"
                      :ui="{ container: 'grid gap-1.5 w-full' }"
                    >
                      <template #label>
                        <span class="inline-flex items-center">
                          <span :id="`openai-fast-policy-models-label-${ruleIndex}`">{{ t("admin.settings.openaiFastPolicy.modelWhitelist") }}</span>
                          <HelpTooltip
                            trigger="auto"
                            :aria-label="t('admin.settings.openaiFastPolicy.modelWhitelist')"
                            width-class="w-72"
                          >
                            {{ t("admin.settings.openaiFastPolicy.modelWhitelistHint") }}
                          </HelpTooltip>
                        </span>
                      </template>
                      <div
                        v-for="(_, patternIdx) in rule.model_whitelist || []"
                        :key="patternIdx"
                        class="flex items-center gap-2"
                      >
                        <UInput
                          v-model="rule.model_whitelist![patternIdx]"
                          type="text"
                          :placeholder="
                            t(
                              'admin.settings.openaiFastPolicy.modelPatternPlaceholder',
                            )
                          "
                          size="sm"
                          class="min-w-0 flex-1 font-mono"
                        />
                        <UButton
                          icon="i-kubai-x"
                          square
                          @click="
                            removeOpenAIFastPolicyModelPattern(rule, patternIdx)
                          "
                          color="error"
                          variant="ghost"
                          size="xs"
                          class="shrink-0"
                        />
                      </div>
                      <UButton
                        icon="i-kubai-plus"
                        @click="addOpenAIFastPolicyModelPattern(rule)"
                        color="neutral"
                        variant="outline"
                        size="xs"
                        class="w-fit"
                      >
                        {{ t("admin.settings.openaiFastPolicy.addModelPattern") }}
                      </UButton>
                    </UFormField>

                    <!-- Other Models Action (only when target models are non-empty) -->
                    <HintFormField
                      v-if="hasOpenAIFastPolicyTargetModels(rule)"
                      :label="t('admin.settings.openaiFastPolicy.fallbackAction')"
                      :hint="t('admin.settings.openaiFastPolicy.fallbackActionHint')"
                    >
                      <Select
                        :modelValue="rule.fallback_action || 'pass'"
                        @update:modelValue="
                          rule.fallback_action = $event as
                            | 'pass'
                            | 'filter'
                            | 'block'
                            | 'force_priority'
                        "
                        :options="openaiFastPolicyActionOptions"
                        class="w-full sm:w-56"
                      />
                      <div v-if="rule.fallback_action === 'block'" class="mt-2">
                        <UInput
                          v-model="rule.fallback_error_message"
                          type="text"
                          :placeholder="
                            t(
                              'admin.settings.openaiFastPolicy.fallbackErrorMessagePlaceholder',
                            )
                          "
                          class="w-full"
                        />
                      </div>
                    </HintFormField>
                  </template>
                </SettingRow>
              </SettingGroup>
              <!-- Add Rule Button -->
              <div class="flex flex-wrap items-center gap-x-3 gap-y-1">
                <UButton
                  icon="i-kubai-plus"
                  @click="addOpenAIFastPolicyRule"
                  color="neutral"
                  variant="outline"
                  size="sm"
                >
                  {{ t("admin.settings.openaiFastPolicy.addRule") }}
                </UButton>
              </div>
            </SettingPanel>
          </SettingsSection>

          <!-- Claude Code Settings -->
          <SettingsSection
            :title="t('admin.settings.claudeCode.title')"
            :description="t('admin.settings.claudeCode.description')"
          >
            <SettingPanel hide-summary>
              <SettingGroup flush>
                <SettingRow
                  :label="t('admin.settings.claudeCode.minVersion')"
                  :hint="t('admin.settings.claudeCode.minVersionHint')"
                  :on="true"
                  :in-summary="false">
                  <template #control>
                    <UInput
                      v-model="form.min_claude_code_version"
                      type="text"
                      :placeholder="
                        t('admin.settings.claudeCode.minVersionPlaceholder')
                      "
                      class="w-40 font-mono"
                    />
                  </template>
                </SettingRow>
                <SettingRow
                  :label="t('admin.settings.claudeCode.maxVersion')"
                  :hint="t('admin.settings.claudeCode.maxVersionHint')"
                  :on="true"
                  :in-summary="false">
                  <template #control>
                    <UInput
                      v-model="form.max_claude_code_version"
                      type="text"
                      :placeholder="
                        t('admin.settings.claudeCode.maxVersionPlaceholder')
                      "
                      class="w-40 font-mono"
                    />
                  </template>
                </SettingRow>
              </SettingGroup>
            </SettingPanel>
          </SettingsSection>

          <!-- Codex Settings -->
          <SettingsSection :title="t('admin.settings.gatewayForwarding.codexHardeningTitle')">
            <SettingPanel>
              <SettingGroup flush>
                <SettingRow
                  :label="t('admin.settings.gatewayForwarding.codexTicketEnabled')"
                  :hint="t('admin.settings.gatewayForwarding.codexTicketEnabledDesc')"
                  :on="form.openai_codex_ticket_enabled">
                  <template #control>
                    <Toggle id="codex-ticket-enabled" v-model="form.openai_codex_ticket_enabled" />
                  </template>
                </SettingRow>
                <!-- 292 ticket harvest proxy -->
                <SettingRow
                  wide-control
                  :label="t('admin.settings.gatewayForwarding.codexTicketHarvestProxy')"
                  :hint="t('admin.settings.gatewayForwarding.codexTicketHarvestProxyDesc')"
                  :on="true"
                  :in-summary="false">
                  <template #control>
                    <UInput
                      id="codex-ticket-harvest-proxy"
                      v-model="form.openai_codex_ticket_harvest_proxy_url"
                      type="text"
                      :placeholder="t('admin.settings.gatewayForwarding.codexTicketHarvestProxyPlaceholder')"
                      autocomplete="off"
                      class="w-full font-mono"
                    />
                  </template>
                  <template #status>
                    <p v-if="form.openai_codex_ticket_harvest_proxy_configured" class="pb-2.5 text-xs text-muted">
                      {{ t("admin.settings.gatewayForwarding.codexTicketHarvestProxyConfigured") }}
                    </p>
                  </template>
                </SettingRow>
              </SettingGroup>
              <SettingGroup
                :title="t('admin.settings.gatewayForwarding.codexClientRestrictionTitle')"
                :description="t('admin.settings.gatewayForwarding.codexHardeningDesc')"
              >
                <SettingRow
                  :label="t('admin.settings.gatewayForwarding.minCodexVersion')"
                  :hint="t('admin.settings.gatewayForwarding.codexVersionHint')"
                  :on="true"
                  :in-summary="false">
                  <template #control>
                    <UInput
                      v-model="form.min_codex_version"
                      type="text"
                      :placeholder="
                        t(
                          'admin.settings.gatewayForwarding.minCodexVersionPlaceholder',
                        )
                      "
                      class="w-40 font-mono"
                    />
                  </template>
                </SettingRow>
                <SettingRow
                  :label="t('admin.settings.gatewayForwarding.maxCodexVersion')"
                  :hint="t('admin.settings.gatewayForwarding.codexVersionHint')"
                  :on="true"
                  :in-summary="false">
                  <template #control>
                    <UInput
                      v-model="form.max_codex_version"
                      type="text"
                      :placeholder="
                        t(
                          'admin.settings.gatewayForwarding.maxCodexVersionPlaceholder',
                        )
                      "
                      class="w-40 font-mono"
                    />
                  </template>
                </SettingRow>
              </SettingGroup>
            </SettingPanel>
          </SettingsSection>

          <!-- Custom / API-Key Account Creation Global Defaults (#1256) -->
          <SettingsSection
            data-testid="apikey-account-create-defaults-settings"
            :title="t('admin.settings.apiKeyAccountCreateDefaults.title')"
            :description="t('admin.settings.apiKeyAccountCreateDefaults.description')"
            :loading="apiKeyAccountCreateDefaultsLoading"
          >
            <template #actions>
              <UButton
                :loading="apiKeyAccountCreateDefaultsSaving"
                :disabled="apiKeyAccountCreateDefaultsSaving"
                data-testid="apikey-account-create-defaults-save"
                @click="saveAPIKeyAccountCreateDefaults"
              >
                {{ apiKeyAccountCreateDefaultsSaving ? t("common.saving") : t("common.save") }}
              </UButton>
            </template>
            <SettingPanel hide-summary>
              <SettingGroup flush>
                <SettingRow
                  :label="t('admin.settings.apiKeyAccountCreateDefaults.poolModeEnabled')"
                  :hint="t('admin.settings.apiKeyAccountCreateDefaults.poolModeEnabledHint')"
                  :on="apiKeyAccountCreateDefaultsForm.pool_mode_enabled"
                >
                  <template #control>
                    <Toggle
                      v-model="apiKeyAccountCreateDefaultsForm.pool_mode_enabled"
                      :aria-label="t('admin.settings.apiKeyAccountCreateDefaults.poolModeEnabled')"
                      data-testid="apikey-create-default-pool-mode"
                    />
                  </template>
                </SettingRow>
                <SettingRow
                  v-if="apiKeyAccountCreateDefaultsForm.pool_mode_enabled"
                  :label="t('admin.settings.apiKeyAccountCreateDefaults.poolModeRetryCount')"
                  :hint="t('admin.settings.apiKeyAccountCreateDefaults.poolModeRetryCountHint')"
                  :on="true"
                  :in-summary="false"
                >
                  <template #control>
                    <UInput
                      v-model.number="apiKeyAccountCreateDefaultsForm.pool_mode_retry_count"
                      type="number"
                      min="0"
                      max="10"
                      data-testid="apikey-create-default-pool-retry-count"
                      class="w-28"
                    />
                  </template>
                </SettingRow>
                <SettingRow
                  :label="t('admin.settings.apiKeyAccountCreateDefaults.upstreamBillingProbeEnabled')"
                  :hint="t('admin.settings.apiKeyAccountCreateDefaults.upstreamBillingProbeEnabledHint')"
                  :on="apiKeyAccountCreateDefaultsForm.upstream_billing_probe_enabled"
                >
                  <template #control>
                    <Toggle
                      :model-value="apiKeyAccountCreateDefaultsForm.upstream_billing_probe_enabled"
                      :aria-label="t('admin.settings.apiKeyAccountCreateDefaults.upstreamBillingProbeEnabled')"
                      data-testid="apikey-create-default-probe"
                      @update:model-value="(val: boolean) => { apiKeyAccountCreateDefaultsForm.upstream_billing_probe_enabled = val; if (!val) apiKeyAccountCreateDefaultsForm.upstream_billing_rate_sync_enabled = false; }"
                    />
                  </template>
                </SettingRow>
                <SettingRow
                  v-if="apiKeyAccountCreateDefaultsForm.upstream_billing_probe_enabled"
                  :label="t('admin.settings.apiKeyAccountCreateDefaults.upstreamBillingRateSyncEnabled')"
                  :hint="t('admin.settings.apiKeyAccountCreateDefaults.upstreamBillingRateSyncEnabledHint')"
                  :on="apiKeyAccountCreateDefaultsForm.upstream_billing_rate_sync_enabled"
                  :in-summary="false"
                >
                  <template #control>
                    <Toggle
                      v-model="apiKeyAccountCreateDefaultsForm.upstream_billing_rate_sync_enabled"
                      :aria-label="t('admin.settings.apiKeyAccountCreateDefaults.upstreamBillingRateSyncEnabled')"
                      data-testid="apikey-create-default-rate-sync"
                    />
                  </template>
                </SettingRow>
                <SettingRow
                  :label="t('admin.settings.apiKeyAccountCreateDefaults.upstreamBalanceAlertEnabled')"
                  :hint="t('admin.settings.apiKeyAccountCreateDefaults.upstreamBalanceAlertEnabledHint')"
                  :on="apiKeyAccountCreateDefaultsForm.upstream_balance_alert_enabled"
                >
                  <template #control>
                    <Toggle
                      v-model="apiKeyAccountCreateDefaultsForm.upstream_balance_alert_enabled"
                      :aria-label="t('admin.settings.apiKeyAccountCreateDefaults.upstreamBalanceAlertEnabled')"
                      data-testid="apikey-create-default-balance-alert"
                    />
                  </template>
                </SettingRow>
                <template v-if="apiKeyAccountCreateDefaultsForm.upstream_balance_alert_enabled">
                  <SettingRow
                    :label="t('admin.settings.apiKeyAccountCreateDefaults.upstreamBalanceAlertThreshold')"
                    :hint="t('admin.settings.apiKeyAccountCreateDefaults.upstreamBalanceAlertThresholdHint')"
                    :on="true"
                    :in-summary="false"
                  >
                    <template #control>
                      <UInput
                        v-model.number="apiKeyAccountCreateDefaultsForm.upstream_balance_alert_threshold"
                        type="number"
                        min="0"
                        max="10000000"
                        step="any"
                        data-testid="apikey-create-default-balance-threshold"
                        class="w-32"
                      />
                    </template>
                  </SettingRow>
                  <SettingRow
                    :label="t('admin.settings.apiKeyAccountCreateDefaults.upstreamBalanceAlertCooldownMinutes')"
                    :hint="t('admin.settings.apiKeyAccountCreateDefaults.upstreamBalanceAlertCooldownMinutesHint')"
                    :on="true"
                    :in-summary="false"
                  >
                    <template #control>
                      <UInput
                        v-model.number="apiKeyAccountCreateDefaultsForm.upstream_balance_alert_cooldown_minutes"
                        type="number"
                        min="5"
                        max="10080"
                        data-testid="apikey-create-default-balance-cooldown"
                        class="w-32"
                      />
                    </template>
                  </SettingRow>
                  <SettingRow
                    :label="t('admin.settings.apiKeyAccountCreateDefaults.upstreamBalanceAlertNotifyEmail')"
                    :on="apiKeyAccountCreateDefaultsForm.upstream_balance_alert_notify_email"
                    :in-summary="false"
                  >
                    <template #control>
                      <Toggle
                        v-model="apiKeyAccountCreateDefaultsForm.upstream_balance_alert_notify_email"
                        data-testid="apikey-create-default-balance-email"
                      />
                    </template>
                  </SettingRow>
                  <SettingRow
                    :label="t('admin.settings.apiKeyAccountCreateDefaults.upstreamBalanceAlertNotifyBark')"
                    :on="apiKeyAccountCreateDefaultsForm.upstream_balance_alert_notify_bark"
                    :in-summary="false"
                  >
                    <template #control>
                      <Toggle
                        v-model="apiKeyAccountCreateDefaultsForm.upstream_balance_alert_notify_bark"
                        data-testid="apikey-create-default-balance-bark"
                      />
                    </template>
                  </SettingRow>
                  <SettingRow
                    :label="t('admin.settings.apiKeyAccountCreateDefaults.upstreamBalanceAutoPauseEnabled')"
                    :hint="t('admin.settings.apiKeyAccountCreateDefaults.upstreamBalanceAutoPauseEnabledHint')"
                    :on="apiKeyAccountCreateDefaultsForm.upstream_balance_auto_pause_enabled"
                    :in-summary="false"
                  >
                    <template #control>
                      <Toggle
                        v-model="apiKeyAccountCreateDefaultsForm.upstream_balance_auto_pause_enabled"
                        data-testid="apikey-create-default-balance-auto-pause"
                      />
                    </template>
                  </SettingRow>
                  <template v-if="apiKeyAccountCreateDefaultsForm.upstream_balance_auto_pause_enabled">
                    <SettingRow
                      :label="t('admin.settings.apiKeyAccountCreateDefaults.upstreamBalanceAutoPauseThreshold')"
                      :on="true"
                      :in-summary="false"
                    >
                      <template #control>
                        <UInput
                          v-model.number="apiKeyAccountCreateDefaultsForm.upstream_balance_auto_pause_threshold"
                          type="number"
                          min="0"
                          max="10000000"
                          step="any"
                          :placeholder="t('admin.settings.apiKeyAccountCreateDefaults.upstreamBalanceAutoPauseThresholdPlaceholder')"
                          data-testid="apikey-create-default-balance-auto-pause-threshold"
                          class="w-32"
                        />
                      </template>
                    </SettingRow>
                    <SettingRow
                      :label="t('admin.settings.apiKeyAccountCreateDefaults.upstreamBalanceAutoPauseConfirmCount')"
                      :on="true"
                      :in-summary="false"
                    >
                      <template #control>
                        <UInput
                          v-model.number="apiKeyAccountCreateDefaultsForm.upstream_balance_auto_pause_confirm_count"
                          type="number"
                          min="1"
                          max="10"
                          class="w-28"
                        />
                      </template>
                    </SettingRow>
                    <SettingRow
                      :label="t('admin.settings.apiKeyAccountCreateDefaults.upstreamBalanceAutoResumeEnabled')"
                      :on="apiKeyAccountCreateDefaultsForm.upstream_balance_auto_resume_enabled"
                      :in-summary="false"
                    >
                      <template #control>
                        <Toggle v-model="apiKeyAccountCreateDefaultsForm.upstream_balance_auto_resume_enabled" />
                      </template>
                    </SettingRow>
                  </template>
                </template>
                <SettingRow
                  :label="t('admin.settings.apiKeyAccountCreateDefaults.upstreamRateGuardEnabled')"
                  :hint="t('admin.settings.apiKeyAccountCreateDefaults.upstreamRateGuardEnabledHint')"
                  :on="apiKeyAccountCreateDefaultsForm.upstream_rate_guard_enabled"
                >
                  <template #control>
                    <Toggle
                      v-model="apiKeyAccountCreateDefaultsForm.upstream_rate_guard_enabled"
                      :aria-label="t('admin.settings.apiKeyAccountCreateDefaults.upstreamRateGuardEnabled')"
                      data-testid="apikey-create-default-rate-guard"
                    />
                  </template>
                </SettingRow>
                <template v-if="apiKeyAccountCreateDefaultsForm.upstream_rate_guard_enabled">
                  <SettingRow
                    :label="t('admin.settings.apiKeyAccountCreateDefaults.upstreamRateGuardMode')"
                    :on="true"
                    :in-summary="false"
                  >
                    <template #control>
                      <Select
                        v-model="apiKeyAccountCreateDefaultsForm.upstream_rate_guard_mode"
                        :options="upstreamRateGuardModeOptions"
                        data-testid="apikey-create-default-rate-guard-mode"
                        class="w-56"
                      />
                    </template>
                  </SettingRow>
                  <SettingRow
                    v-if="apiKeyAccountCreateDefaultsForm.upstream_rate_guard_mode === 'custom' || apiKeyAccountCreateDefaultsForm.upstream_rate_guard_mode === 'both'"
                    :label="t('admin.settings.apiKeyAccountCreateDefaults.upstreamRateGuardMaxRate')"
                    :on="true"
                    :in-summary="false"
                  >
                    <template #control>
                      <UInput
                        v-model.number="apiKeyAccountCreateDefaultsForm.upstream_rate_guard_max_rate_multiplier"
                        type="number"
                        min="0"
                        max="1000"
                        step="any"
                        :placeholder="t('admin.settings.apiKeyAccountCreateDefaults.upstreamRateGuardMaxRatePlaceholder')"
                        data-testid="apikey-create-default-rate-guard-max"
                        class="w-32"
                      />
                    </template>
                  </SettingRow>
                  <SettingRow
                    :label="t('admin.settings.apiKeyAccountCreateDefaults.upstreamRateGuardAutoResume')"
                    :on="apiKeyAccountCreateDefaultsForm.upstream_rate_guard_auto_resume"
                    :in-summary="false"
                  >
                    <template #control>
                      <Toggle v-model="apiKeyAccountCreateDefaultsForm.upstream_rate_guard_auto_resume" />
                    </template>
                  </SettingRow>
                </template>
              </SettingGroup>
            </SettingPanel>
          </SettingsSection>

          <!-- Upstream Billing Probe Settings -->
          <SettingsSection
            data-testid="upstream-billing-probe-settings"
            :title="t('admin.settings.upstreamBillingProbe.title')"
            :description="t('admin.settings.upstreamBillingProbe.description')"
            :loading="upstreamBillingProbeLoading"
          >
            <template #actions>
              <div class="flex flex-wrap items-center gap-2">
                <UButton
                  color="neutral"
                  variant="outline"
                  :loading="upstreamBillingProbeApplying"
                  :disabled="upstreamBillingProbeApplying || upstreamBillingProbeSaving"
                  data-testid="upstream-billing-probe-apply-defaults"
                  @click="applyUpstreamBillingProbeDefaultsToExisting"
                >
                  {{ t("admin.settings.upstreamBillingProbe.applyToAll") }}
                </UButton>
                <UButton
                  :disabled="upstreamBillingProbeSaving"
                  data-testid="upstream-billing-probe-save"
                  @click="saveUpstreamBillingProbeSettings"
                >
                  {{ upstreamBillingProbeSaving ? t("common.saving") : t("common.save") }}
                </UButton>
              </div>
            </template>
            <SettingPanel hide-summary>
              <SettingGroup flush>
                <SettingRow
                  :label="t('admin.settings.upstreamBillingProbe.enabled')"
                  :hint="t('admin.settings.upstreamBillingProbe.enabledHint')"
                  :on="upstreamBillingProbeForm.enabled">
                  <template #control>
                    <Toggle
                      v-model="upstreamBillingProbeForm.enabled"
                      :aria-label="t('admin.settings.upstreamBillingProbe.enabled')"
                      data-testid="upstream-billing-probe-enabled"
                    />
                  </template>
                </SettingRow>
                <SettingRow
                  v-if="upstreamBillingProbeForm.enabled"
                  :label="t('admin.settings.upstreamBillingProbe.intervalMinutes')"
                  :hint="t('admin.settings.upstreamBillingProbe.intervalHint')"
                  :on="true"
                  :in-summary="false">
                  <template #control>
                    <UInput
                      id="upstream-billing-probe-interval"
                      v-model.number="upstreamBillingProbeForm.interval_minutes"
                      type="number"
                      min="5"
                      max="1440"
                      data-testid="upstream-billing-probe-interval"
                      @keydown.enter.prevent="saveUpstreamBillingProbeSettings"
                      class="w-32"
                    />
                  </template>
                </SettingRow>
                <SettingRow
                  v-if="upstreamBillingProbeForm.enabled"
                  :label="t('admin.settings.upstreamBillingProbe.balanceIntervalMinutes')"
                  :hint="t('admin.settings.upstreamBillingProbe.balanceIntervalHint')"
                  :on="true"
                  :in-summary="false">
                  <template #control>
                    <UInput
                      id="upstream-billing-probe-balance-interval"
                      v-model.number="upstreamBillingProbeForm.balance_interval_minutes"
                      type="number"
                      min="5"
                      max="1440"
                      data-testid="upstream-billing-probe-balance-interval"
                      @keydown.enter.prevent="saveUpstreamBillingProbeSettings"
                      class="w-32"
                    />
                  </template>
                </SettingRow>
              </SettingGroup>
            </SettingPanel>
          </SettingsSection>

          <!-- Model Whitelist Auto-Sync Settings (#872, #1256) -->
          <SettingsSection
            data-testid="model-whitelist-auto-sync-settings"
            :title="t('admin.settings.modelWhitelistAutoSync.title')"
            :description="t('admin.settings.modelWhitelistAutoSync.description')"
            :loading="modelWhitelistAutoSyncLoading"
          >
            <template #actions>
              <div class="flex flex-wrap items-center gap-2">
                <UButton
                  color="neutral"
                  variant="outline"
                  :loading="modelWhitelistAutoSyncApplying"
                  :disabled="modelWhitelistAutoSyncApplying || modelWhitelistAutoSyncSaving"
                  data-testid="model-whitelist-auto-sync-apply-defaults"
                  @click="applyModelWhitelistAutoSyncDefaultsToExisting"
                >
                  {{ t("admin.settings.modelWhitelistAutoSync.applyToAll") }}
                </UButton>
                <UButton
                  :disabled="modelWhitelistAutoSyncSaving"
                  data-testid="model-whitelist-auto-sync-save"
                  @click="saveModelWhitelistAutoSyncSettings"
                >
                  {{ modelWhitelistAutoSyncSaving ? t("common.saving") : t("common.save") }}
                </UButton>
              </div>
            </template>
            <SettingPanel hide-summary>
              <SettingGroup flush>
                <SettingRow
                  :label="t('admin.settings.modelWhitelistAutoSync.enabled')"
                  :hint="t('admin.settings.modelWhitelistAutoSync.enabledHint')"
                  :on="modelWhitelistAutoSyncForm.enabled">
                  <template #control>
                    <Toggle
                      v-model="modelWhitelistAutoSyncForm.enabled"
                      :aria-label="t('admin.settings.modelWhitelistAutoSync.enabled')"
                      data-testid="model-whitelist-auto-sync-enabled"
                    />
                  </template>
                </SettingRow>
                <SettingRow
                  v-if="modelWhitelistAutoSyncForm.enabled"
                  :label="t('admin.settings.modelWhitelistAutoSync.defaultEnabled')"
                  :hint="t('admin.settings.modelWhitelistAutoSync.defaultEnabledHint')"
                  :on="modelWhitelistAutoSyncForm.default_enabled"
                  :in-summary="false">
                  <template #control>
                    <Toggle
                      v-model="modelWhitelistAutoSyncForm.default_enabled"
                      :aria-label="t('admin.settings.modelWhitelistAutoSync.defaultEnabled')"
                      data-testid="model-whitelist-auto-sync-default-enabled"
                    />
                  </template>
                </SettingRow>
                <SettingRow
                  v-if="modelWhitelistAutoSyncForm.enabled"
                  :label="t('admin.settings.modelWhitelistAutoSync.defaultIntervalHours')"
                  :hint="t('admin.settings.modelWhitelistAutoSync.defaultIntervalHint')"
                  :on="true"
                  :in-summary="false">
                  <template #control>
                    <UInput
                      id="model-whitelist-auto-sync-interval"
                      v-model.number="modelWhitelistAutoSyncForm.default_interval_hours"
                      type="number"
                      min="1"
                      max="720"
                      data-testid="model-whitelist-auto-sync-interval"
                      @keydown.enter.prevent="saveModelWhitelistAutoSyncSettings"
                      class="w-32"
                    />
                  </template>
                </SettingRow>
              </SettingGroup>
            </SettingPanel>
          </SettingsSection>

          <!-- Ollama Cloud Usage Settings -->
          <SettingsSection
            data-testid="ollama-cloud-usage-global-settings"
            :title="t('admin.settings.ollamaCloudUsage.title')"
            :description="t('admin.settings.ollamaCloudUsage.description')"
            :loading="ollamaCloudUsageLoading"
          >
            <template #actions>
              <UButton
                :disabled="ollamaCloudUsageSaving"
                data-testid="ollama-cloud-usage-global-save"
                @click="saveOllamaCloudUsageSettings"
              >
                {{ ollamaCloudUsageSaving ? t("common.saving") : t("common.save") }}
              </UButton>
            </template>
            <SettingPanel hide-summary>
              <SettingGroup flush>
                <SettingRow
                  :label="t('admin.settings.ollamaCloudUsage.enabled')"
                  :hint="t('admin.settings.ollamaCloudUsage.enabledHint')"
                  :on="ollamaCloudUsageForm.enabled">
                  <template #control>
                    <Toggle
                      v-model="ollamaCloudUsageForm.enabled"
                      :aria-label="t('admin.settings.ollamaCloudUsage.enabled')"
                      data-testid="ollama-cloud-usage-global-enabled"
                    />
                  </template>
                </SettingRow>
                <template v-if="ollamaCloudUsageForm.enabled">
                  <SettingRow
                    :label="t('admin.settings.ollamaCloudUsage.debounceMinutes')"
                    :hint="t('admin.settings.ollamaCloudUsage.debounceHint')"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <UInput
                        id="ollama-cloud-usage-debounce"
                        v-model.number="ollamaCloudUsageForm.debounce_minutes"
                        type="number"
                        min="1"
                        max="60"
                        data-testid="ollama-cloud-usage-global-debounce"
                        @keydown.enter.prevent="saveOllamaCloudUsageSettings"
                        class="w-28"
                      />
                    </template>
                  </SettingRow>
                  <SettingRow
                    :label="t('admin.settings.ollamaCloudUsage.intervalMinutes')"
                    :hint="t('admin.settings.ollamaCloudUsage.intervalHint')"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <UInput
                        id="ollama-cloud-usage-interval"
                        v-model.number="ollamaCloudUsageForm.interval_minutes"
                        type="number"
                        min="15"
                        max="1440"
                        data-testid="ollama-cloud-usage-global-interval"
                        @keydown.enter.prevent="saveOllamaCloudUsageSettings"
                        class="w-28"
                      />
                    </template>
                  </SettingRow>
                </template>
              </SettingGroup>
            </SettingPanel>
          </SettingsSection>
          <!-- Gateway Scheduling Settings -->
          <SettingsSection
            :title="t('admin.settings.scheduling.title')"
            :description="t('admin.settings.scheduling.description')"
          >
            <SettingPanel>
              <SettingGroup flush>
                <SettingRow
                  :label="t('admin.settings.scheduling.allowUngroupedKey')"
                  :hint="t('admin.settings.scheduling.allowUngroupedKeyHint')"
                  :on="form.allow_ungrouped_key_scheduling">
                  <template #control>
                    <Toggle v-model="form.allow_ungrouped_key_scheduling" />
                  </template>
                </SettingRow>
                <SettingRow
                  :label="t(
                          'admin.settings.scheduling.accountSchedulingThresholdsTitle',
                        )"
                  :on="true"
                  :in-summary="false"
                  persistent-summary
                  :summary="t('common.settingsSummary.itemCount', { count: (schedulingThresholdPlatforms).length })">
                  <template #hint>
                    <span class="block">
                      {{ t( "admin.settings.scheduling.accountSchedulingThresholdsDescription", ) }}
                    </span>
                    <span class="block mt-1">
                      {{ t( "admin.settings.scheduling.accountSchedulingThresholdsGlobalHint", ) }}
                    </span>
                    <span class="block mt-1">
                      {{ t( "admin.settings.scheduling.accountSchedulingThresholdsRangeHint", ) }}
                    </span>
                    <span class="block mt-1 text-warning">
                      {{ t( "admin.settings.scheduling.accountSchedulingThresholdsDisabledHint", ) }}
                    </span>
                  </template>
                  <template #fields>
                    <div class="grid grid-cols-2 gap-x-4 gap-y-3 sm:grid-cols-3">
                      <label
                        v-for="platform in schedulingThresholdPlatforms"
                        :key="platform"
                        class="grid min-w-0 gap-1"
                      >
                        <span class="truncate text-xs font-medium text-toned">{{ platform }}</span>
                        <span class="relative">
                          <UInput
                            v-model.number="form.account_scheduling_thresholds[platform]"
                            type="number"
                            min="1"
                            max="100"
                            step="1"
                            :data-testid="`account-scheduling-threshold-${platform}`"
                            placeholder="100"
                            class="w-full"
                          />
                          <span class="pointer-events-none absolute right-3 top-1/2 -translate-y-1/2 text-sm text-dimmed">%</span>
                        </span>
                      </label>
                    </div>
                  </template>                </SettingRow>
                <SettingRow
                  v-if="!form.openai_advanced_scheduler_enabled"
                  :label="t('admin.settings.openaiExperimentalScheduler.lowRatePriorityTitle')"
                  :hint="t('admin.settings.openaiExperimentalScheduler.lowRatePriorityDescription')"
                  :on="form.openai_low_upstream_rate_priority_enabled">
                  <template #control>
                    <Toggle
                      v-model="form.openai_low_upstream_rate_priority_enabled"
                      data-testid="openai-low-rate-priority-toggle"
                    />
                  </template>
                </SettingRow>
                <SettingRow
                  v-if="!form.openai_advanced_scheduler_enabled && form.openai_low_upstream_rate_priority_enabled"
                  :label="t('admin.settings.openaiExperimentalScheduler.oauthRateTitle')"
                  :hint="t('admin.settings.openaiExperimentalScheduler.oauthRatePriorityDescription')"
                  :on="true"
                  :in-summary="false">
                  <template #control>
                    <div class="relative w-full shrink-0 sm:w-32">
                      <UInput
                        id="openai-oauth-scheduling-rate-multiplier"
                        v-model.number="form.openai_oauth_scheduling_rate_multiplier"
                        data-testid="openai-oauth-scheduling-rate-multiplier"
                        min="0"
                        required
                        step="0.01"
                        type="number"
                        class="w-full"
                      />
                      <span class="pointer-events-none absolute right-3 top-1/2 -translate-y-1/2 text-sm text-dimmed">x</span>
                    </div>
                  </template>
                </SettingRow>
                <SettingRow
                  :label="t('admin.settings.openaiExperimentalScheduler.capabilityAutoDetectTitle')"
                  :hint="t('admin.settings.openaiExperimentalScheduler.capabilityAutoDetectDescription')"
                  :on="form.openai_capability_auto_detect_enabled">
                  <template #control>
                    <Toggle
                      v-model="form.openai_capability_auto_detect_enabled"
                      data-testid="openai-capability-auto-detect-toggle"
                    />
                  </template>
                </SettingRow>
              </SettingGroup>
            </SettingPanel>
          </SettingsSection>

          <!-- Gateway Forwarding Behavior -->
          <SettingsSection
            id="settings-gateway-forwarding"
            :title="t('admin.settings.gatewayForwarding.title')"
            :description="t('admin.settings.gatewayForwarding.description')"
          >
            <SettingPanel>
              <SettingGroup flush>
                  <SettingRow
                    :label="t('admin.settings.gatewayForwarding.grokDefaultTextModel')"
                    :hint="t('admin.settings.gatewayForwarding.grokDefaultTextModelHint')"
                    :on="true"
                    :in-summary="false"
                    persistent-summary
                    :summary="form.grok_default_text_model == null ? '' : String(form.grok_default_text_model)">
                    <template #fields>
                      <UInput
                        id="grok-default-text-model"
                        v-model.trim="form.grok_default_text_model"
                        type="text"
                        list="grok-default-text-model-options"
                        data-testid="grok-default-text-model"
                        placeholder="grok-4.5"
                        class="w-full"
                      />
                      <datalist id="grok-default-text-model-options">
                        <option value="grok-4.5" />
                        <option value="grok-4.1-fast" />
                        <option value="grok-4" />
                      </datalist>
                    </template>
                  </SettingRow>
                  <SettingRow
                    :label="t('admin.settings.gatewayForwarding.grokCrossClientMap')"
                    :hint="t('admin.settings.gatewayForwarding.grokCrossClientMapHint')"
                    :on="form.grok_cross_client_model_map_enabled">
                    <template #control>
                      <Toggle
                        v-model="form.grok_cross_client_model_map_enabled"
                        data-testid="grok-cross-client-model-map-toggle"
                      />
                    </template>
                  </SettingRow>
                <SettingRow
                  :label="t('admin.settings.gatewayForwarding.grokDefaultBaseURLMode')"
                  :hint="t('admin.settings.gatewayForwarding.grokDefaultBaseURLModeHint')"
                  :on="true"
                  :in-summary="false">
                  <template #control>
                    <Select
                      id="grok-default-base-url-mode"
                      v-model="form.grok_default_base_url_mode"
                      data-testid="grok-default-base-url-mode"
                      :options="[{ value: 'cli', label: t('admin.settings.gatewayForwarding.grokBaseURLModeCLI') }, { value: 'api', label: t('admin.settings.gatewayForwarding.grokBaseURLModeAPI') }, { value: 'us-east-1', label: t('admin.settings.gatewayForwarding.grokBaseURLModeUSEast1') }, { value: 'us-west-2', label: t('admin.settings.gatewayForwarding.grokBaseURLModeUSWest2') }, { value: 'eu-west-1', label: t('admin.settings.gatewayForwarding.grokBaseURLModeEUWest1') }]"
                      class="w-40 sm:w-48"
                    />
                  </template>
                </SettingRow>
                <!-- OpenAI Responses 首 token 统计 -->
                <SettingRow
                  :label="t('admin.settings.gatewayForwarding.openaiTTFTMode')"
                  :hint="t('admin.settings.gatewayForwarding.openaiTTFTModeHint')"
                  :on="true"
                  :in-summary="false">
                  <template #control>
                    <Select
                      id="openai-ttft-mode"
                      v-model="form.openai_ttft_mode"
                      data-testid="openai-ttft-mode"
                      :options="[{ value: 'semantic', label: t('admin.settings.gatewayForwarding.openaiTTFTModeSemantic') }, { value: 'visible', label: t('admin.settings.gatewayForwarding.openaiTTFTModeVisible') }]"
                      class="w-40 sm:w-48"
                    />
                  </template>
                </SettingRow>
              </SettingGroup>
            </SettingPanel>
          </SettingsSection>

          <!-- Web Search Emulation -->
          <SettingsSection
            :title="t('admin.settings.webSearchEmulation.title')"
            :description="t('admin.settings.webSearchEmulation.description')"
          >
            <SettingPanel hide-summary>
              <!-- Global Toggle -->
              <SettingGroup flush>
                <SettingRow
                  :label="t('admin.settings.webSearchEmulation.enabled')"
                  :hint="t('admin.settings.webSearchEmulation.enabledHint')"
                  :on="webSearchConfig.enabled">
                  <template #control>
                    <Toggle v-model="webSearchConfig.enabled" />
                  </template>
                </SettingRow>
                <template v-if="webSearchConfig.enabled">
                  <!-- Providers: the list label carries the add button; each provider below is its own line. -->
                  <UFormField
                    :label="t('admin.settings.webSearchEmulation.providers')"
                    class="flex items-center justify-between gap-4 border-t border-default py-2"
                    :ui="{ label: 'text-[11px] font-semibold tracking-[0.06em] text-dimmed' }"
                  >
                    <UButton @click="addWebSearchProvider" icon="i-kubai-plus" color="neutral" variant="outline" size="xs">
                      {{ t("admin.settings.webSearchEmulation.addProvider") }}
                    </UButton>
                  </UFormField>
                  <div
                    v-if="webSearchConfig.providers.length === 0"
                    class="rounded-lg border border-dashed border-default px-4 py-4 text-center text-sm text-muted"
                  >
                    {{ t("admin.settings.webSearchEmulation.noProviders") }}
                  </div>
                  <div
                    v-for="(provider, pIdx) in webSearchConfig.providers"
                    :key="pIdx"
                    class="border-t border-default"
                  >
                    <!-- Collapsible header -->
                    <div
                      class="flex min-h-10 cursor-pointer items-center justify-between gap-3"
                      @click="toggleProviderExpand(pIdx)"
                    >
                      <div class="flex min-w-0 flex-1 flex-wrap items-center gap-x-2.5 gap-y-1 py-1.5">
                        <UIcon
                          name="i-kubai-chevron-right"
                          class="size-3.5 shrink-0 text-dimmed transition-[rotate] duration-150 motion-reduce:transition-none"
                          :class="expandedProviders[pIdx] ? 'rotate-90' : ''"
                        />
                        <Select
                          v-model="provider.type"
                          :options="[
                            { value: 'brave', label: 'Brave Search' },
                            { value: 'tavily', label: 'Tavily' },
                          ]"
                          class="w-32 shrink-0 sm:w-36"
                          @click.stop
                        />
                        <!-- Quota summary (always visible) -->
                        <span class="shrink-0 font-mono text-xs text-muted tabular-nums">
                          {{ provider.quota_used ?? 0 }} /
                          {{ provider.quota_limit != null && provider.quota_limit > 0 ? provider.quota_limit : "∞" }}
                        </span>
                        <span
                          v-if="
                            !expandedProviders[pIdx] &&
                            provider.api_key_configured
                          "
                          class="truncate text-xs text-success"
                        >
                          {{ t( "admin.settings.webSearchEmulation.apiKeyConfigured", ) }}
                        </span>
                      </div>
                      <UButton @click.stop="removeWebSearchProvider(pIdx)" color="error" variant="ghost" size="sm" class="shrink-0">
                        {{ t("admin.settings.webSearchEmulation.removeProvider") }}
                      </UButton>
                    </div>

                    <!-- Expanded content -->
                    <!-- Expanded content: the provider's own fields are the same Dense lines as the
                         rest of the page — name, value inline, control on the right. -->
                    <div v-if="expandedProviders[pIdx]" class="pb-4 ps-6">
                      <SettingGroup flush>
                        <SettingRow
                          wide-control
                          :label="t('admin.settings.webSearchEmulation.apiKey')"
                          :summary="provider.api_key_configured ? t('common.settingsSummary.configured') : t('common.settingsSummary.notSet')"
                          :on="true"
                          :in-summary="false"
                          persistent-summary
                        >
                          <template #control>
                            <div class="relative w-full">
                              <UInput
                                v-model="provider.api_key"
                                :type="apiKeyVisible[pIdx] ? 'text' : 'password'"
                                :class="
                                  provider.api_key || provider.api_key_configured
                                    ? 'pr-16'
                                    : ''
                                "
                                :placeholder="
                                  provider.api_key_configured
                                    ? '••••••••'
                                    : t(
                                        'admin.settings.webSearchEmulation.apiKeyPlaceholder',
                                      )
                                "
                                class="w-full"
                              />
                              <div
                                v-if="provider.api_key || provider.api_key_configured"
                                class="absolute inset-y-0 right-0 flex items-center pr-1.5"
                              >
                                <UButton
                                  :title="
                                    apiKeyVisible[pIdx]
                                      ? t(
                                          'admin.settings.webSearchEmulation.hideApiKey',
                                        )
                                      : t(
                                          'admin.settings.webSearchEmulation.showApiKey',
                                        )
                                  "
                                  @click="apiKeyVisible[pIdx] = !apiKeyVisible[pIdx]"
                                  color="neutral"
                                  variant="ghost"
                                >
                                  <UIcon v-if="!apiKeyVisible[pIdx]" name="i-kubai-eye" class="size-4" />
                                  <UIcon v-else name="i-kubai-eye-off" class="size-4" />
                                </UButton>
                                <UButton
                                  icon="i-kubai-copy"
                                  square
                                  :aria-label="
                                    t('admin.settings.webSearchEmulation.copyApiKey')
                                  "
                                  :title="
                                    t('admin.settings.webSearchEmulation.copyApiKey')
                                  "
                                  :disabled="!provider.api_key"
                                  @click="copyApiKey(pIdx)"
                                  :class="{
                                    'opacity-30 cursor-not-allowed':
                                      !provider.api_key,
                                  }"
                                  color="neutral"
                                  variant="ghost"
                                />
                              </div>
                            </div>
                          </template>
                        </SettingRow>

                        <!-- The quota bar is live state, so it stays outside the collapsible body. -->
                        <SettingRow
                          :label="t('admin.settings.webSearchEmulation.quotaLimit')"
                          :hint="t('admin.settings.webSearchEmulation.quotaLimitHint')"
                          :summary="webSearchQuotaSummary(provider)"
                          :on="true"
                          :in-summary="false"
                          persistent-summary
                        >
                          <template #control>
                            <UInput v-model="provider.quota_limit" type="number" min="1" :placeholder="'∞'" class="w-28" />
                          </template>
                          <template #status>
                            <div class="flex items-center gap-2 pb-2">
                              <div
                                v-if="
                                  provider.quota_limit != null &&
                                  provider.quota_limit > 0
                                "
                                class="flex-1 rounded-full bg-accented"
                                style="height: 6px"
                              >
                                <div
                                  class="h-full rounded-full"
                                  :class="
                                    quotaPercentage(provider) > 90
                                      ? 'bg-error'
                                      : quotaPercentage(provider) > 70
                                        ? 'bg-warning'
                                        : 'bg-success'
                                  "
                                  :style="{
                                    width:
                                      Math.min(quotaPercentage(provider), 100) + '%',
                                  }"
                                />
                              </div>
                              <div v-else class="flex-1" />
                              <UButton
                                v-if="(provider.quota_used ?? 0) > 0"
                                @click="resetWebSearchUsage(pIdx)"
                                variant="link"
                                size="sm"
                              >
                                {{ t("admin.settings.webSearchEmulation.resetUsage") }}
                              </UButton>
                            </div>
                          </template>
                        </SettingRow>

                        <SettingRow
                          wide-control
                          :label="t('admin.settings.webSearchEmulation.subscribedAt')"
                          :hint="t('admin.settings.webSearchEmulation.subscribedAtHint')"
                          :summary="formatSubscribedAt(provider.subscribed_at) || t('common.settingsSummary.notSet')"
                          :on="true"
                          :in-summary="false"
                          persistent-summary
                        >
                          <template #control>
                            <UInput
                              :value="formatSubscribedAt(provider.subscribed_at)"
                              type="date"
                              @input="
                                provider.subscribed_at = parseSubscribedAt(
                                  ($event.target as HTMLInputElement).value,
                                )
                              "
                              class="w-full"
                            />
                          </template>
                        </SettingRow>

                        <SettingRow
                          wide-control
                          :label="t('admin.settings.webSearchEmulation.proxy')"
                          :summary="provider.proxy_id ? t('common.settingsSummary.configured') : t('common.settingsSummary.notSet')"
                          :on="true"
                          :in-summary="false"
                          persistent-summary
                        >
                          <template #control>
                            <ProxySelector v-model="provider.proxy_id" :proxies="webSearchProxies" />
                          </template>
                        </SettingRow>
                      </SettingGroup>
                      <div class="mt-3 flex flex-wrap gap-2">
                        <UButton @click="openTestDialog()" color="neutral" variant="outline" size="sm">
                          {{ t("admin.settings.webSearchEmulation.test") }}
                        </UButton>
                      </div>
                    </div>
                      </div>
                </template>
              </SettingGroup>
              <!-- Providers -->
            </SettingPanel>
          </SettingsSection>

          <!-- Web Search Test Dialog -->
          <BaseDialog
            :show="wsTestDialogOpen"
            :title="t('admin.settings.webSearchEmulation.testResultTitle')"
            width="normal"
            @close="wsTestDialogOpen = false"
          >
            <div class="flex items-center gap-2">
              <UInput
                v-model="wsTestQuery"
                type="text"
                :placeholder="
                  t('admin.settings.webSearchEmulation.testDefaultQuery')
                "
                @keyup.enter="testWebSearchProvider()"
                class="flex-1"
              />
              <UButton :disabled="wsTestLoading" @click="testWebSearchProvider()" size="sm">
                {{
                  wsTestLoading
                    ? t("admin.settings.webSearchEmulation.testing")
                    : t("admin.settings.webSearchEmulation.test")
                }}
              </UButton>
            </div>
            <div v-if="wsTestResult" class="mt-4 max-h-80 overflow-y-auto rounded-lg bg-elevated p-4">
              <p class="mb-2 text-sm font-medium text-toned">
                {{ t("admin.settings.webSearchEmulation.testResultProvider") }}: {{ wsTestResult.provider }}
              </p>
              <div v-if="wsTestResult.results.length === 0" class="text-sm text-dimmed">
                {{ t("admin.settings.webSearchEmulation.testNoResults") }}
              </div>
              <div
                v-for="(r, rIdx) in wsTestResult.results"
                :key="rIdx"
                class="mt-2 border-t border-default pt-2 first:mt-0 first:border-0 first:pt-0"
              >
                <a :href="r.url" target="_blank" class="text-sm font-medium text-info hover:underline">{{ r.title }}</a>
                <p class="mt-0.5 text-xs text-muted">
                  {{ r.snippet }}
                </p>
              </div>
            </div>
            <template #footer>
              <div class="flex justify-end gap-3">
                <UButton @click="wsTestDialogOpen = false" color="neutral" variant="outline" size="sm">
                  {{ t("common.close") }}
                </UButton>
              </div>
            </template>
          </BaseDialog>

        <!-- Usage Records Settings -->
        <SettingsSection
          :title="t('admin.settings.usageRecords.title')"
          :description="t('admin.settings.usageRecords.description')"
        >
          <SettingPanel hide-summary>
            <!-- User error requests visibility -->
            <SettingGroup flush>
              <SettingRow
                :label="t('admin.settings.user_error_view.label')"
                :hint="t('admin.settings.user_error_view.description')"
                :on="form.allow_user_view_error_requests">
                <template #control>
                  <Toggle v-model="form.allow_user_view_error_requests" />
                </template>
              </SettingRow>
              <SettingRow
                :label="t('admin.settings.usage_user_ranking.label')"
                :hint="t('admin.settings.usage_user_ranking.description')"
                :on="form.usage_user_ranking_enabled">
                <template #control>
                  <Toggle v-model="form.usage_user_ranking_enabled" />
                </template>
              </SettingRow>
            </SettingGroup>
          </SettingPanel>
        </SettingsSection>

          <!-- 高级工程参数 / 风险区（默认收起，防误点炸站） -->
          <AdvancedEngineeringPanel
            id="settings-gateway-advanced-engineering"
            v-model:open="gatewayAdvancedEngineeringOpen"
            :title="t('admin.settings.advancedEngineering.gatewayTitle')"
            :description="t('admin.settings.advancedEngineering.gatewayDescription')"
            :warning="t('admin.settings.advancedEngineering.warning')"
            :badge="t('admin.settings.advancedEngineering.gatewayBadge')"
            toggle-test-id="gateway-advanced-engineering-toggle"
            content-test-id="gateway-advanced-engineering-content"
          >
            <!-- 生产红线与计费保护 -->
            <SettingsSection
              id="settings-gateway-redline-billing"
              :title="t('admin.settings.advancedEngineering.redlineBillingTitle')"
              :description="t('admin.settings.advancedEngineering.redlineBillingDescription')"
            >
              <SettingPanel>
                <SettingGroup flush>
                <!-- 预扣费系统运行时开关：两套互相独立的提前占钱机制，默认都关 -->
                <SettingRow
                  :label="t(
                          'admin.settings.gatewayForwarding.balancePreauthorizationEnabled',
                        )"
                  :hint="t(
                          'admin.settings.gatewayForwarding.balancePreauthorizationEnabledHint',
                        )"
                  :on="form.billing_balance_preauthorization_enabled">
                  <template #control>
                    <Toggle v-model="form.billing_balance_preauthorization_enabled" />
                  </template>
                </SettingRow>
                <SettingRow
                  :label="t(
                          'admin.settings.gatewayForwarding.inflightReservationEnabled',
                        )"
                  :hint="t(
                          'admin.settings.gatewayForwarding.inflightReservationEnabledHint',
                        )"
                  :on="form.billing_inflight_reservation_enabled">
                  <template #control>
                    <Toggle v-model="form.billing_inflight_reservation_enabled" />
                  </template>
                </SettingRow>
                <!-- 0 输出客户端撤单全局默认策略与高频撤单守卫 -->
                <SettingRow
                  :label="t('admin.settings.gatewayForwarding.zeroOutputCancelDefaultPolicy')"
                  :hint="t('admin.settings.gatewayForwarding.zeroOutputCancelDefaultPolicyHint')"
                  :on="true"
                  :in-summary="false">
                  <template #control>
                    <div
                      class="w-full max-w-xs"
                      data-testid="zero-output-default-policy-select"
                    >
                      <Select
                        :model-value="form.zero_output_client_cancel_default_policy"
                        :options="zeroOutputDefaultPolicyOptions"
                        :searchable="false"
                        @update:model-value="form.zero_output_client_cancel_default_policy = normalizeZeroOutputEffectivePolicy($event)"
                      />
                    </div>
                  </template>
                </SettingRow>
                <SettingRow
                  :label="t('admin.settings.gatewayForwarding.zeroOutputCancelGuardEnabled')"
                  :hint="t('admin.settings.gatewayForwarding.zeroOutputCancelGuardEnabledHint')"
                  :on="form.zero_output_cancel_guard_enabled">
                  <template #control>
                    <Toggle
                      v-model="form.zero_output_cancel_guard_enabled"
                      data-testid="zero-output-cancel-guard-enabled"
                    />
                  </template>
                </SettingRow>
                <SettingRow
                  :label="t('admin.settings.gatewayForwarding.zeroOutputCancelGuardHourlyThreshold')"
                  :hint="t('admin.settings.gatewayForwarding.zeroOutputCancelGuardHourlyThresholdHint')"
                  :on="form.zero_output_cancel_guard_enabled"
                  :in-summary="false">
                  <template #control>
                    <UInput
                      v-model.number="form.zero_output_cancel_guard_hourly_threshold"
                      type="number"
                      min="1"
                      max="100000"
                      step="1"
                      data-testid="zero-output-cancel-guard-hourly-threshold"
                      class="max-w-xs tabular-nums"
                    />
                  </template>
                </SettingRow>
                <SettingRow
                  :label="t('admin.settings.gatewayForwarding.zeroOutputCancelGuardRatioThreshold')"
                  :hint="t('admin.settings.gatewayForwarding.zeroOutputCancelGuardRatioThresholdHint')"
                  :on="form.zero_output_cancel_guard_enabled"
                  :in-summary="false">
                  <template #control>
                    <div class="flex max-w-xs items-center gap-2">
                      <UInput
                        v-model.number="form.zero_output_cancel_guard_ratio_threshold"
                        type="number"
                        min="0.05"
                        max="1"
                        step="0.05"
                        data-testid="zero-output-cancel-guard-ratio-threshold"
                        class="min-w-0 flex-1 tabular-nums"
                      />
                      <span
                        data-testid="zero-output-cancel-guard-ratio-percent"
                        class="shrink-0 rounded-lg border border-default bg-elevated px-2 py-1 font-mono text-xs font-semibold tabular-nums text-highlighted"
                      >
                        {{ Math.round(Math.min(1, Math.max(0, Number(form.zero_output_cancel_guard_ratio_threshold) || 0)) * 100) }}%
                      </span>
                    </div>
                  </template>
                </SettingRow>
                <!-- 出站最大输出 Token 自动钳制保护 -->
                <SettingRow
                  :label="t('admin.settings.gatewayForwarding.maxOutputTokensCapEnabled')"
                  :hint="t('admin.settings.gatewayForwarding.maxOutputTokensCapEnabledHint')"
                  :on="form.max_output_tokens_cap_enabled">
                  <template #control>
                    <Toggle
                      v-model="form.max_output_tokens_cap_enabled"
                      data-testid="max-output-tokens-cap-enabled"
                    />
                  </template>
                </SettingRow>
                <SettingRow
                  v-if="form.max_output_tokens_cap_enabled"
                  :label="t('admin.settings.gatewayForwarding.maxOutputTokensGlobalCap')"
                  :hint="t('admin.settings.gatewayForwarding.maxOutputTokensGlobalCapHint')"
                  :on="form.max_output_tokens_cap_enabled"
                  :in-summary="false">
                  <template #control>
                    <UInput
                      v-model.number="form.max_output_tokens_global_cap"
                      type="number"
                      min="1024"
                      max="10000000"
                      step="1024"
                      data-testid="max-output-tokens-global-cap"
                      class="max-w-xs tabular-nums"
                    />
                  </template>
                </SettingRow>
                <SettingRow
                  :label="t('admin.settings.gatewayForwarding.codexOverdraftTitle')"
                  :hint="t('admin.settings.gatewayForwarding.codexOverdraftDescription')"
                  :on="form.codex_quota_overdraft_enabled">
                  <template #control>
                    <Toggle v-model="form.codex_quota_overdraft_enabled" data-testid="codex-quota-overdraft-toggle" />
                  </template>
                </SettingRow>
                <SettingRow
                  :label="t('admin.settings.gatewayForwarding.codexOverdraftBusinessInjection')"
                  :hint="t('admin.settings.gatewayForwarding.codexOverdraftBusinessInjectionHint')"
                  :on="form.codex_quota_overdraft_business_injection_enabled">
                  <template #control>
                    <Toggle
                      v-model="form.codex_quota_overdraft_business_injection_enabled"
                      :disabled="!form.codex_quota_overdraft_enabled"
                      data-testid="codex-quota-overdraft-business-toggle"
                    />
                  </template>
                  <template #status>
                    <p
                      v-if="form.codex_quota_overdraft_business_injection_enabled"
                      class="flex items-start gap-1.5 pb-2.5 text-xs text-warning"
                    >
                      <UIcon name="i-kubai-triangle-alert" class="mt-0.5 size-3.5 shrink-0" />
                      <span>{{ t("admin.settings.gatewayForwarding.codexOverdraftBusinessInjectionHint") }}</span>
                    </p>
                  </template>
                </SettingRow>
                </SettingGroup>
              </SettingPanel>
            </SettingsSection>

            <!-- 缺失定价守卫与计费回退策略 (#1158 / #1159) -->
            <SettingsSection
              id="settings-gateway-pricing-guard"
              :title="t('admin.settings.gatewayForwarding.pricingGuardTitle')"
              :description="t('admin.settings.gatewayForwarding.pricingGuardDescription')"
            >
              <SettingPanel>
                <SettingGroup flush>
                  <SettingRow
                    :label="t('admin.settings.gatewayForwarding.pricingGuardMode')"
                    :hint="t('admin.settings.gatewayForwarding.pricingGuardModeHint')"
                    :on="form.billing_pricing_guard_settings.mode !== 'legacy'"
                    :in-summary="false"
                  >
                    <template #control>
                      <div class="w-full max-w-xs" data-testid="pricing-guard-mode-select">
                        <Select
                          v-model="form.billing_pricing_guard_settings.mode"
                          :options="pricingGuardModeOptions"
                          :searchable="false"
                        />
                      </div>
                    </template>
                    <template #status>
                      <div
                        v-if="form.billing_pricing_guard_settings.mode === 'reject'"
                        data-testid="pricing-guard-reject-warning"
                        class="mb-2 flex items-start gap-2 rounded-xl border border-warning/40 bg-warning/10 px-3 py-2 text-xs text-default"
                      >
                        <UIcon name="i-kubai-triangle-alert" class="mt-0.5 size-3.5 shrink-0 text-warning" />
                        <span>{{ t('admin.settings.gatewayForwarding.pricingGuardRejectWarning') }}</span>
                      </div>
                    </template>
                  </SettingRow>

                  <SettingRow
                    :label="t('admin.settings.gatewayForwarding.pricingGuardFallbackPolicy')"
                    :hint="t('admin.settings.gatewayForwarding.pricingGuardFallbackPolicyHint')"
                    :on="true"
                    :in-summary="false"
                  >
                    <template #control>
                      <div class="w-full max-w-xs" data-testid="pricing-guard-fallback-policy-select">
                        <Select
                          v-model="form.billing_pricing_guard_settings.fallback_policy"
                          :options="pricingGuardFallbackPolicyOptions"
                          :searchable="false"
                        />
                      </div>
                    </template>
                  </SettingRow>

                  <SettingRow
                    :label="t('admin.settings.gatewayForwarding.pricingGuardFreeModels')"
                    :hint="t('admin.settings.gatewayForwarding.pricingGuardFreeModelsHint')"
                    :on="form.billing_pricing_guard_settings.free_models.length > 0"
                    :in-summary="false"
                  >
                    <template #fields>
                      <div class="flex flex-wrap gap-2">
                        <UInput
                          v-model="pricingGuardFreeModelDraft"
                          type="text"
                          class="min-w-0 flex-1 font-mono"
                          :placeholder="t('admin.settings.gatewayForwarding.pricingGuardFreeModelsPlaceholder')"
                          data-testid="pricing-guard-free-model-input"
                          @keyup.enter.prevent="addPricingGuardFreeModel"
                        />
                        <UButton
                          color="neutral"
                          variant="outline"
                          size="sm"
                          :label="t('common.add', 'Add')"
                          @click="addPricingGuardFreeModel"
                        />
                      </div>
                      <div v-if="form.billing_pricing_guard_settings.free_models.length > 0" class="flex flex-wrap gap-1.5 pt-1">
                        <UBadge
                          v-for="modelName in form.billing_pricing_guard_settings.free_models"
                          :key="modelName"
                          color="info"
                          variant="subtle"
                          class="gap-1 font-mono"
                        >
                          <span>{{ modelName }}</span>
                          <button
                            type="button"
                            class="ml-0.5 text-muted hover:text-highlighted"
                            :aria-label="t('common.remove', 'Remove')"
                            @click="removePricingGuardFreeModel(modelName)"
                          >
                            ×
                          </button>
                        </UBadge>
                      </div>
                    </template>
                  </SettingRow>

                  <SettingRow
                    :label="t('admin.settings.gatewayForwarding.pricingGuardGroupOverrides')"
                    :hint="t('admin.settings.gatewayForwarding.pricingGuardGroupOverridesHint')"
                    :on="pricingGuardGroupOverrideRows.length > 0"
                    :in-summary="false"
                  >
                    <template #fields>
                      <div class="space-y-2">
                        <div
                          v-for="row in pricingGuardGroupOverrideRows"
                          :key="row.groupId"
                          class="flex flex-wrap items-center gap-2 rounded-xl border border-default bg-elevated/40 p-2.5"
                        >
                          <span class="min-w-[5rem] font-mono text-xs font-semibold text-highlighted">
                            #{{ row.groupId }}
                          </span>
                          <div class="w-36">
                            <Select
                              :model-value="row.mode"
                              :options="pricingGuardOverrideModeOptions"
                              :searchable="false"
                              @update:model-value="updatePricingGuardGroupOverride(row.groupId, 'mode', String($event ?? ''))"
                            />
                          </div>
                          <div class="w-40">
                            <Select
                              :model-value="row.fallback_policy"
                              :options="pricingGuardOverrideFallbackOptions"
                              :searchable="false"
                              @update:model-value="updatePricingGuardGroupOverride(row.groupId, 'fallback_policy', String($event ?? ''))"
                            />
                          </div>
                          <UButton
                            color="error"
                            variant="soft"
                            size="xs"
                            :label="t('common.remove', 'Remove')"
                            @click="removePricingGuardGroupOverride(row.groupId)"
                          />
                        </div>
                        <div class="flex flex-wrap items-center gap-2">
                          <UInput
                            v-model="pricingGuardNewOverrideGroupId"
                            type="number"
                            min="1"
                            class="w-36 font-mono tabular-nums"
                            :placeholder="t('admin.settings.gatewayForwarding.pricingGuardGroupIdPlaceholder')"
                          />
                          <UButton
                            color="neutral"
                            variant="outline"
                            size="sm"
                            :label="t('admin.settings.gatewayForwarding.pricingGuardAddGroupOverride')"
                            @click="addPricingGuardGroupOverride"
                          />
                        </div>
                      </div>
                    </template>
                  </SettingRow>
                </SettingGroup>
              </SettingPanel>
            </SettingsSection>

            <!-- OpenAI 实验调度策略与 10 维微观权重 -->
            <SettingsSection
              id="settings-gateway-experimental-scheduler"
              :title="t('admin.settings.advancedEngineering.experimentalSchedulerTitle')"
              :description="t('admin.settings.advancedEngineering.experimentalSchedulerDescription')"
            >
              <SettingPanel>
                <SettingGroup flush>
                <SettingRow
                  :label="t('admin.settings.openaiExperimentalScheduler.title')"
                  :hint="t('admin.settings.openaiExperimentalScheduler.description')"
                  :on="form.openai_advanced_scheduler_enabled">
                  <template #control>
                    <Toggle v-model="form.openai_advanced_scheduler_enabled" data-testid="openai-advanced-scheduler-toggle" />
                  </template>
                </SettingRow>
                <SettingRow
                  v-if="form.openai_advanced_scheduler_enabled"
                  :label="t('admin.settings.openaiExperimentalScheduler.stickyWeightedTitle')"
                  :hint="t('admin.settings.openaiExperimentalScheduler.stickyWeightedDescription')"
                  :on="form.openai_advanced_scheduler_sticky_weighted_enabled">
                  <template #control>
                    <Toggle v-model="form.openai_advanced_scheduler_sticky_weighted_enabled" />
                  </template>
                </SettingRow>
                <SettingRow
                  v-if="form.openai_advanced_scheduler_enabled"
                  :label="t('admin.settings.openaiExperimentalScheduler.subscriptionPriorityTitle')"
                  :hint="t('admin.settings.openaiExperimentalScheduler.subscriptionPriorityDescription')"
                  :on="form.openai_advanced_scheduler_subscription_priority_enabled">
                  <template #control>
                    <Toggle v-model="form.openai_advanced_scheduler_subscription_priority_enabled" />
                  </template>
                </SettingRow>
                <SettingRow
                  v-if="form.openai_advanced_scheduler_enabled"
                  :label="t('admin.settings.openaiExperimentalScheduler.oauthRateTitle')"
                  :hint="t('admin.settings.openaiExperimentalScheduler.oauthRateWeightedDescription')"
                  :on="true"
                  :in-summary="false">
                  <template #control>
                    <div class="relative w-full shrink-0 sm:w-32">
                      <UInput
                        id="openai-oauth-scheduling-rate-multiplier"
                        v-model.number="form.openai_oauth_scheduling_rate_multiplier"
                        data-testid="openai-oauth-scheduling-rate-multiplier"
                        min="0"
                        required
                        step="0.01"
                        type="number"
                        class="w-full"
                      />
                      <span class="pointer-events-none absolute right-3 top-1/2 -translate-y-1/2 text-sm text-dimmed">x</span>
                    </div>
                  </template>
                </SettingRow>
                <SettingRow
                  v-if="form.openai_advanced_scheduler_enabled"
                  :label="t('admin.settings.openaiExperimentalScheduler.weightsTitle')"
                  :hint="t('admin.settings.openaiExperimentalScheduler.weightsDescription')"
                  :on="true"
                  :in-summary="false"
                  persistent-summary
                  :summary="t('common.settingsSummary.itemCount', { count: (openAIAdvancedSchedulerWeightFields).length })">
                  <template #fields>
                    <div class="grid grid-cols-2 gap-x-4 gap-y-3 sm:grid-cols-3 xl:grid-cols-5">
                      <label v-for="field in openAIAdvancedSchedulerWeightFields" :key="field.key" class="grid min-w-0 gap-1">
                        <span class="truncate text-xs font-medium text-toned" :title="field.label">
                          {{ field.label }}
                        </span>
                        <UInput
                          v-model="form[field.key]"
                          inputmode="decimal"
                          :placeholder="field.placeholder"
                          type="text"
                          class="w-full font-mono"
                        />
                      </label>
                    </div>
                  </template>
                </SettingRow>
                </SettingGroup>
              </SettingPanel>
            </SettingsSection>

            <!-- 底层协议指纹、Header 与 Prompt 注入 -->
            <SettingsSection
              id="settings-gateway-protocol-fingerprint"
              :title="t('admin.settings.advancedEngineering.protocolFingerprintTitle')"
              :description="t('admin.settings.advancedEngineering.protocolFingerprintDescription')"
            >
              <SettingPanel>
                <SettingGroup flush>
                <!-- Fingerprint Unification -->
                <SettingRow
                  :label="t(
                          'admin.settings.gatewayForwarding.fingerprintUnification',
                        )"
                  :hint="t(
                          'admin.settings.gatewayForwarding.fingerprintUnificationHint',
                        )"
                  :on="form.enable_fingerprint_unification">
                  <template #control>
                    <Toggle v-model="form.enable_fingerprint_unification" />
                  </template>
                </SettingRow>
                <!-- Metadata Passthrough -->
                <SettingRow
                  :label="t('admin.settings.gatewayForwarding.metadataPassthrough')"
                  :hint="t(
                          'admin.settings.gatewayForwarding.metadataPassthroughHint',
                        )"
                  :on="form.enable_metadata_passthrough">
                  <template #control>
                    <Toggle v-model="form.enable_metadata_passthrough" />
                  </template>
                </SettingRow>
                <!-- CCH Signing -->
                <SettingRow
                  :label="t('admin.settings.gatewayForwarding.cchSigning')"
                  :hint="t('admin.settings.gatewayForwarding.cchSigningHint')"
                  :on="form.enable_cch_signing">
                  <template #control>
                    <Toggle v-model="form.enable_cch_signing" />
                  </template>
                </SettingRow>
                <!-- Claude OAuth System Prompt Injection -->
                <SettingRow
                  :label="t(
                          'admin.settings.gatewayForwarding.claudeOAuthSystemPromptInjection',
                        )"
                  :hint="t(
                          'admin.settings.gatewayForwarding.claudeOAuthSystemPromptInjectionHint',
                        )"
                  :on="form.enable_claude_oauth_system_prompt_injection">
                  <template #control>
                    <Toggle v-model="form.enable_claude_oauth_system_prompt_injection" />
                  </template>
                </SettingRow>
                <SettingRow
                  :label="t(
                        'admin.settings.gatewayForwarding.claudeOAuthSystemPromptBlocks',
                      )"
                  :hint="t(
                        'admin.settings.gatewayForwarding.claudeOAuthSystemPromptBlocksHint',
                      )"
                  :on="true"
                  :in-summary="false"
                  persistent-summary
                  :summary="t('common.settingsSummary.itemCount', { count: (claudeOAuthSystemPromptBlocks).length })">
                  <template #fields>
                    <div class="space-y-3">
                      <div
                        v-for="(block, index) in claudeOAuthSystemPromptBlocks"
                        :key="block.id"
                        class="border-t border-default pt-4 first:border-t-0 first:pt-0"
                      >
                        <div
                          :class="[
                            'flex min-h-10 flex-wrap items-center justify-between gap-3',
                            block.expanded && 'mb-1',
                          ]"
                        >
                          <div class="min-w-0">
                            <div class="text-[13px] font-medium leading-5 text-highlighted">
                              {{ t( "admin.settings.gatewayForwarding.systemBlockTitle", { index: index + 1 }, ) }}
                            </div>
                            <div class="mt-0.5 text-xs leading-[18px] text-muted">
                              {{ getClaudeOAuthPresetLabel(block.preset) }}
                            </div>
                          </div>
                          <div class="flex items-center gap-2">
                            <UButton
                              :title="
                                block.expanded
                                  ? t(
                                      'admin.settings.gatewayForwarding.systemBlockHide',
                                    )
                                  : t(
                                      'admin.settings.gatewayForwarding.systemBlockShow',
                                    )
                              "
                              :aria-label="
                                block.expanded
                                  ? t(
                                      'admin.settings.gatewayForwarding.systemBlockHide',
                                    )
                                  : t(
                                      'admin.settings.gatewayForwarding.systemBlockShow',
                                    )
                              "
                              @click="toggleClaudeOAuthSystemPromptBlock(index)"
                              color="neutral"
                              variant="outline"
                              size="sm"
                            >
                              <UIcon :name="block.expanded ? 'i-kubai-eye-off' : 'i-kubai-eye'" class="size-3 shrink-0" />
                            </UButton>
                            <UButton
                              icon="i-kubai-arrow-up"
                              square
                              :disabled="index === 0"
                              @click="moveClaudeOAuthSystemPromptBlock(index, -1)"
                              color="neutral"
                              variant="outline"
                              size="sm"
                            />
                            <UButton
                              icon="i-kubai-arrow-down"
                              square
                              :disabled="
                                index === claudeOAuthSystemPromptBlocks.length - 1
                              "
                              @click="moveClaudeOAuthSystemPromptBlock(index, 1)"
                              color="neutral"
                              variant="outline"
                              size="sm"
                            />
                            <Toggle v-model="block.enabled" />
                            <UButton
                              icon="i-kubai-trash"
                              square
                              @click="removeClaudeOAuthSystemPromptBlock(index)"
                              color="error"
                              variant="soft"
                              size="sm"
                            />
                          </div>
                        </div>

                        <div v-show="block.expanded">
                          <!-- One Dense line per block field: name, current value inline, control on the
                               right, the long text under the line. -->
                          <SettingGroup flush>
                            <SettingRow
                              :label="t('admin.settings.gatewayForwarding.systemBlockPreset')"
                              :summary="getClaudeOAuthPresetLabel(block.preset)"
                              :on="true"
                              :in-summary="false"
                              persistent-summary
                            >
                              <template #control>
                                <Select
                                  v-model="block.preset"
                                  :options="claudeOAuthSystemPromptPresetOptions"
                                  :disabled="saving || loadFailed"
                                  :aria-label="t('admin.settings.gatewayForwarding.systemBlockPreset')"
                                  class="w-40"
                                  @change="(value) => applyClaudeOAuthSystemPromptPreset(index, value)"
                                />
                              </template>
                            </SettingRow>
                            <SettingRow
                              :label="t('admin.settings.gatewayForwarding.systemBlockType')"
                              :summary="getClaudeOAuthBlockTypeLabel(block.type)"
                              :on="true"
                              :in-summary="false"
                              persistent-summary
                            >
                              <template #control>
                                <Select
                                  v-model="block.type"
                                  :options="claudeOAuthSystemPromptBlockTypeOptions"
                                  :disabled="saving || loadFailed"
                                  :aria-label="t('admin.settings.gatewayForwarding.systemBlockType')"
                                  class="w-40"
                                />
                              </template>
                            </SettingRow>
                            <SettingRow
                              :label="t('admin.settings.gatewayForwarding.systemBlockText')"
                              :summary="block.text.trim() ? t('common.settingsSummary.configured') : t('common.settingsSummary.notSet')"
                              :on="true"
                              :in-summary="false"
                              persistent-summary
                            >
                              <template #fields>
                                <UTextarea
                                  v-model="block.text"
                                  :rows="6"
                                  :disabled="saving || loadFailed"
                                  @input="markClaudeOAuthSystemPromptBlockCustom(block)"
                                  class="w-full font-mono"
                                />
                              </template>
                            </SettingRow>
                            <SettingRow
                              :label="t('admin.settings.gatewayForwarding.systemBlockCacheControl')"
                              :on="block.cacheControlEnabled"
                              :in-summary="false"
                            >
                              <template #control>
                                <Toggle v-model="block.cacheControlEnabled" />
                              </template>
                            </SettingRow>
                            <SettingRow
                              v-if="block.cacheControlEnabled"
                              :label="t('admin.settings.gatewayForwarding.systemBlockCacheTTL')"
                              :on="true"
                              :in-summary="false"
                            >
                              <template #control>
                                <Select
                                  v-model="block.cacheControlTTL"
                                  :options="claudeOAuthSystemPromptCacheTTLOptions"
                                  :disabled="saving || loadFailed"
                                  :aria-label="t('admin.settings.gatewayForwarding.systemBlockCacheTTL')"
                                  class="w-32"
                                />
                              </template>
                            </SettingRow>
                          </SettingGroup>
                        </div>
                      </div>
                    </div>
                    <div class="mt-3 flex flex-wrap gap-2">
                      <UButton
                        icon="i-kubai-plus"
                        @click="addClaudeOAuthSystemPromptBlock"
                        color="neutral"
                        variant="outline"
                        size="sm"
                      >
                        {{ t("admin.settings.gatewayForwarding.addSystemBlock") }}
                      </UButton>
                      <UButton
                        icon="i-kubai-rotate-cw"
                        @click="resetClaudeOAuthSystemPromptBlocks"
                        color="neutral"
                        variant="outline"
                        size="sm"
                      >
                        {{ t("admin.settings.gatewayForwarding.resetSystemBlocks") }}
                      </UButton>
                    </div>
                  </template>
                </SettingRow>
                <!-- Anthropic Cache TTL 1h Injection -->
                <SettingRow
                  :label="t(
                          'admin.settings.gatewayForwarding.anthropicCacheTTL1hInjection',
                        )"
                  :hint="t(
                          'admin.settings.gatewayForwarding.anthropicCacheTTL1hInjectionHint',
                        )"
                  :on="form.enable_anthropic_cache_ttl_1h_injection">
                  <template #control>
                    <Toggle v-model="form.enable_anthropic_cache_ttl_1h_injection" />
                  </template>
                </SettingRow>
                <!-- messages cache_control 改写 -->
                <SettingRow
                  :label="t(
                          'admin.settings.gatewayForwarding.rewriteMessageCacheControl',
                        )"
                  :hint="t(
                          'admin.settings.gatewayForwarding.rewriteMessageCacheControlHint',
                        )"
                  :on="form.rewrite_message_cache_control">
                  <template #control>
                    <Toggle v-model="form.rewrite_message_cache_control" />
                  </template>
                </SettingRow>
                <!-- 客户端 dateline 归一化（仅 Anthropic OAuth/SetupToken） -->
                <SettingRow
                  :label="t(
                          'admin.settings.gatewayForwarding.clientDatelineNormalization',
                        )"
                  :hint="t(
                          'admin.settings.gatewayForwarding.clientDatelineNormalizationHint',
                        )"
                  :on="form.enable_client_dateline_normalization">
                  <template #control>
                    <Toggle v-model="form.enable_client_dateline_normalization" />
                  </template>
                </SettingRow>
                <!-- Antigravity UA 版本 -->
                <SettingRow
                  :label="t(
                        'admin.settings.gatewayForwarding.antigravityUserAgentVersion',
                      )"
                  :hint="t(
                        'admin.settings.gatewayForwarding.antigravityUserAgentVersionHint',
                      )"
                  :on="true"
                  :in-summary="false">
                  <template #control>
                    <UInput
                      v-model="form.antigravity_user_agent_version"
                      type="text"
                      :placeholder="
                        t(
                          'admin.settings.gatewayForwarding.antigravityUserAgentVersionPlaceholder',
                        )
                      "
                      class="max-w-xs font-mono"
                    />
                  </template>
                </SettingRow>
                <!-- OpenAI Codex UA -->
                <SettingRow
                  wide-control
                  :label="t(
                        'admin.settings.gatewayForwarding.openaiCodexUserAgent',
                      )"
                  :hint="t(
                        'admin.settings.gatewayForwarding.openaiCodexUserAgentHint',
                      )"
                  :on="true"
                  :in-summary="false">
                  <template #control>
                    <UInput
                      v-model="form.openai_codex_user_agent"
                      type="text"
                      :placeholder="
                        t(
                          'admin.settings.gatewayForwarding.openaiCodexUserAgentPlaceholder',
                        )
                      "
                      class="w-full font-mono"
                    />
                  </template>
                </SettingRow>
                <!-- Codex 客户端版本号 -->
                <SettingRow
                  wide-control
                  :label="t(
                        'admin.settings.gatewayForwarding.openaiCodexClientVersion',
                      )"
                  :hint="t(
                        'admin.settings.gatewayForwarding.openaiCodexClientVersionHint',
                      )"
                  :on="true"
                  :in-summary="false">
                  <template #control>
                    <UInput
                      v-model="form.openai_codex_client_version"
                      type="text"
                      :placeholder="
                        t(
                          'admin.settings.gatewayForwarding.openaiCodexClientVersionPlaceholder',
                        )
                      "
                      class="w-full font-mono"
                    />
                  </template>
                </SettingRow>
                <!-- Codex 版本号自动同步 -->
                <SettingRow
                  :label="t(
                          'admin.settings.gatewayForwarding.openaiCodexVersionAutoSync',
                        )"
                  :on="form.openai_codex_version_auto_sync_enabled">
                  <template #hint>
                    <span class="block">
                      {{ t( "admin.settings.gatewayForwarding.openaiCodexVersionAutoSyncHint", ) }}
                    </span>
                    <span v-if="codexSyncedVersionLabel" class="block mt-1">
                      {{ codexSyncedVersionLabel }}
                    </span>
                  </template>
                  <template #control>
                    <Toggle v-model="form.openai_codex_version_auto_sync_enabled" />
                  </template>
                </SettingRow>
                </SettingGroup>
                <SettingGroup
                  :title="t('admin.settings.gatewayForwarding.codexClientRestrictionTitle')"
                  :description="t('admin.settings.gatewayForwarding.codexHardeningDesc')"
                >
                <SettingRow
                  :label="t('admin.settings.gatewayForwarding.codexFingerprintSignals')"
                  :hint="t('admin.settings.gatewayForwarding.codexFingerprintSignalsDesc')"
                  :on="true"
                  :in-summary="false"
                  persistent-summary
                  :summary="t('common.settingsSummary.itemCount', { count: (codexFingerprintRows).length })">
                  <template #fields>
                    <div
                      v-for="(row, i) in codexFingerprintRows"
                      :key="`codex-fp-${i}`"
                      class="flex flex-wrap items-center gap-2 sm:flex-nowrap"
                    >
                      <Select
                        v-model="row.type"
                        :options="[{ value: 'header_exact', label: t('admin.settings.gatewayForwarding.codexFpTypeHeaderExact') }, { value: 'header_prefix', label: t('admin.settings.gatewayForwarding.codexFpTypeHeaderPrefix') }, { value: 'body_path', label: t('admin.settings.gatewayForwarding.codexFpTypeBodyPath') }]"
                        class="w-32"
                      />
                      <UInput
                        v-model="row.match"
                        type="text"
                        :placeholder="t('admin.settings.gatewayForwarding.codexFpMatchPlaceholder')"
                        class="min-w-0 flex-1 basis-40 font-mono"
                      />
                      <label class="flex shrink-0 cursor-pointer items-center gap-2 text-sm text-toned">
                        <Toggle v-model="row.required" />
                        {{ t('admin.settings.gatewayForwarding.codexFpRequired') }}
                      </label>
                      <UButton
                        @click="removeCodexFingerprintRow(i)"
                        color="error"
                        variant="soft"
                        size="sm"
                        class="shrink-0"
                      >
                        {{ t("admin.settings.gatewayForwarding.codexRemoveRow") }}
                      </UButton>
                    </div>
                    <UButton @click="addCodexFingerprintRow" color="neutral" variant="outline" size="sm" class="w-fit">
                      {{ t("admin.settings.gatewayForwarding.codexAddRow") }}
                    </UButton>
                    <p v-if="codexFingerprintNoRequired" class="text-xs text-warning">
                      {{ t("admin.settings.gatewayForwarding.codexFingerprintNoRequiredWarn") }}
                    </p>
                  </template>
                </SettingRow>
                <SettingRow
                  :label="t('admin.settings.gatewayForwarding.codexAllowAppServer')"
                  :hint="t(
                          'admin.settings.gatewayForwarding.codexAllowAppServerDesc',
                        )"
                  :on="form.codex_cli_only_allow_app_server_clients">
                  <template #control>
                    <Toggle v-model="form.codex_cli_only_allow_app_server_clients" />
                  </template>
                </SettingRow>
                <SettingRow
                  :label="t('admin.settings.gatewayForwarding.codexBlacklist')"
                  :hint="t('admin.settings.gatewayForwarding.codexBlacklistDesc')"
                  :on="true"
                  :in-summary="false"
                  persistent-summary
                  :summary="t('common.settingsSummary.itemCount', { count: (codexBlacklistRows).length })">
                  <template #fields>
                    <div v-for="(row, i) in codexBlacklistRows" :key="`codex-bl-${i}`" class="flex flex-wrap gap-2 sm:flex-nowrap">
                      <UInput
                        v-model="row.originator"
                        type="text"
                        :placeholder="
                          t(
                            'admin.settings.gatewayForwarding.codexOriginatorPlaceholder',
                          )
                        "
                        class="min-w-0 basis-full font-mono sm:basis-1/3"
                      />
                      <UInput
                        v-model="row.uaContains"
                        type="text"
                        :placeholder="
                          t(
                            'admin.settings.gatewayForwarding.codexUaContainsPlaceholder',
                          )
                        "
                        class="min-w-0 flex-1 basis-40 font-mono"
                      />
                      <UButton @click="removeCodexBlacklistRow(i)" color="error" variant="soft" size="sm" class="shrink-0">
                        {{ t("admin.settings.gatewayForwarding.codexRemoveRow") }}
                      </UButton>
                    </div>
                    <UButton @click="addCodexBlacklistRow" color="neutral" variant="outline" size="sm" class="w-fit">
                      {{ t("admin.settings.gatewayForwarding.codexAddRow") }}
                    </UButton>
                  </template>
                </SettingRow>
                <SettingRow
                  :label="t('admin.settings.gatewayForwarding.codexWhitelist')"
                  :hint="t('admin.settings.gatewayForwarding.codexWhitelistDesc')"
                  :on="true"
                  :in-summary="false"
                  persistent-summary
                  :summary="t('common.settingsSummary.itemCount', { count: (codexWhitelistRows).length })">
                  <template #fields>
                    <div v-for="(row, i) in codexWhitelistRows" :key="`codex-wl-${i}`" class="flex flex-wrap gap-2 sm:flex-nowrap">
                      <UInput
                        v-model="row.originator"
                        type="text"
                        :placeholder="
                          t(
                            'admin.settings.gatewayForwarding.codexOriginatorPlaceholder',
                          )
                        "
                        class="min-w-0 basis-full font-mono sm:basis-1/3"
                      />
                      <UInput
                        v-model="row.uaContains"
                        type="text"
                        :placeholder="
                          t(
                            'admin.settings.gatewayForwarding.codexUaContainsPlaceholder',
                          )
                        "
                        class="min-w-0 flex-1 basis-40 font-mono"
                      />
                      <label
                        class="flex shrink-0 cursor-pointer items-center gap-2 text-xs text-toned"
                        :title="t('admin.settings.gatewayForwarding.codexWhitelistSkipFingerprintTooltip')"
                      >
                        <Toggle :model-value="row.skipEngineFingerprint ?? false" @update:model-value="row.skipEngineFingerprint = $event" />
                        {{ t('admin.settings.gatewayForwarding.codexWhitelistSkipFingerprint') }}
                      </label>
                      <UButton @click="removeCodexWhitelistRow(i)" color="error" variant="soft" size="sm" class="shrink-0">
                        {{ t("admin.settings.gatewayForwarding.codexRemoveRow") }}
                      </UButton>
                    </div>
                    <UButton @click="addCodexWhitelistRow" color="neutral" variant="outline" size="sm" class="w-fit">
                      {{ t("admin.settings.gatewayForwarding.codexAddRow") }}
                    </UButton>
                  </template>
                </SettingRow>
                </SettingGroup>
              </SettingPanel>
            </SettingsSection>

          <!-- Request Rectifier Settings -->
          <SettingsSection
            id="settings-gateway-rectifier"
            :title="t('admin.settings.rectifier.title')"
            :description="t('admin.settings.rectifier.description')"
            :loading="rectifierLoading"
          >
            <template #actions>
              <UButton
                :loading="rectifierSaving"
                @click="saveRectifierSettings"
                :disabled="rectifierSaving"
              >
                {{ rectifierSaving ? t("common.saving") : t("common.save") }}
              </UButton>
            </template>
            <SettingPanel>
              <!-- Loading State -->
              <!-- Master Toggle -->
              <SettingGroup flush>
                <SettingRow
                  :label="t('admin.settings.rectifier.enabled')"
                  :hint="t('admin.settings.rectifier.enabledHint')"
                  :on="rectifierForm.enabled">
                  <template #control>
                    <Toggle v-model="rectifierForm.enabled" />
                  </template>
                </SettingRow>
                <!-- Anthropic thinking rewrite: default off = verbatim passthrough.
                     Kept outside the master-switch block so it stays visible and
                     independently controllable. -->
                <SettingRow
                  :label="t('admin.settings.rectifier.anthropicThinkingRewrite')"
                  :hint="t('admin.settings.rectifier.anthropicThinkingRewriteHint')"
                  :on="rectifierForm.anthropic_thinking_rewrite_enabled">
                  <template #control>
                    <Toggle
                      v-model="rectifierForm.anthropic_thinking_rewrite_enabled"
                      data-testid="rectifier-anthropic-thinking-rewrite" />
                  </template>
                </SettingRow>
                <!-- Sub-toggles (only show when master is enabled) -->
                <template v-if="rectifierForm.enabled">
                  <!-- Thinking Signature Rectifier -->
                  <SettingRow
                    :label="t('admin.settings.rectifier.thinkingSignature')"
                    :hint="t('admin.settings.rectifier.thinkingSignatureHint')"
                    :on="rectifierForm.thinking_signature_enabled">
                    <template #control>
                      <Toggle v-model="rectifierForm.thinking_signature_enabled" />
                    </template>
                  </SettingRow>
                  <!-- Thinking Budget Rectifier -->
                  <SettingRow
                    :label="t('admin.settings.rectifier.thinkingBudget')"
                    :hint="t('admin.settings.rectifier.thinkingBudgetHint')"
                    :on="rectifierForm.thinking_budget_enabled">
                    <template #control>
                      <Toggle v-model="rectifierForm.thinking_budget_enabled" />
                    </template>
                  </SettingRow>
                  <!-- API Key Signature Rectifier -->
                  <SettingRow
                    :label="t('admin.settings.rectifier.apikeySignature')"
                    :hint="t('admin.settings.rectifier.apikeySignatureHint')"
                    :on="rectifierForm.apikey_signature_enabled"
                    :summary="rectifierForm.apikey_signature_patterns.filter(Boolean).join(', ')">
                    <template #control>
                      <Toggle v-model="rectifierForm.apikey_signature_enabled" />
                    </template>
                    <template #fields>
                      <HintFormField
                        v-if="rectifierForm.apikey_signature_enabled"
                        :label="t('admin.settings.rectifier.apikeyPatterns')"
                        :hint="t('admin.settings.rectifier.apikeyPatternsHint')"
                        :ui="{ container: 'grid gap-2 w-full' }"
                      >
                        <div
                          v-for="(
                            _, index
                          ) in rectifierForm.apikey_signature_patterns"
                          :key="index"
                          class="flex items-center gap-2"
                        >
                          <UInput
                            v-model="rectifierForm.apikey_signature_patterns[index]"
                            type="text"
                            :placeholder="
                              t('admin.settings.rectifier.apikeyPatternPlaceholder')
                            "
                            size="sm"
                            class="min-w-0 flex-1 font-mono"
                          />
                          <UButton
                            icon="i-kubai-x"
                            square
                            @click="
                              rectifierForm.apikey_signature_patterns.splice(
                                index,
                                1,
                              )
                            "
                            color="error"
                            variant="ghost"
                            size="xs"
                            class="shrink-0"
                          />
                        </div>
                        <UButton
                          @click="rectifierForm.apikey_signature_patterns.push('')"
                          icon="i-kubai-plus"
                          color="neutral"
                          variant="outline"
                          size="xs"
                          class="w-fit"
                        >
                          {{ t("admin.settings.rectifier.addPattern") }}
                        </UButton>
                      </HintFormField>
                    </template>
                  </SettingRow>
                </template>
              </SettingGroup>
              <!-- Save Button -->
            </SettingPanel>
          </SettingsSection>

          <!-- Beta Policy Settings -->
          <SettingsSection
            id="settings-gateway-beta-policy"
            :title="t('admin.settings.betaPolicy.title')"
            :description="t('admin.settings.betaPolicy.description')"
            :loading="betaPolicyLoading"
          >
            <template #actions>
              <UButton
                :loading="betaPolicySaving"
                @click="saveBetaPolicySettings"
                :disabled="betaPolicySaving"
              >
                {{ betaPolicySaving ? t("common.saving") : t("common.save") }}
              </UButton>
            </template>
            <!-- Loading State -->
            <!-- Rule Rows: one row per Beta token; the action is the row's control, everything else unfolds. -->
            <SettingPanel hide-summary>
              <SettingGroup flush>
                <!-- Shown only while the list below renders no row (only-child ignores the v-for comment nodes). -->
                <p class="hidden rounded-lg border border-dashed border-default px-4 py-6 text-center text-sm text-muted only:block">
                  {{ t("admin.settings.betaPolicy.empty") }}
                </p>
                <SettingRow
                  v-for="rule in betaPolicyForm.rules"
                  :key="rule.beta_token"
                  :label="getBetaDisplayName(rule.beta_token)"
                  :on="rule.action !== 'pass'"
                  :in-summary="false"
                  persistent-summary
                  :summary="[
                    betaPolicyScopeOptions.find((o) => o.value === rule.scope)?.label,
                    (rule.model_whitelist || []).some((p) => p.trim() !== '') ? `${t('admin.settings.betaPolicy.modelWhitelist')} ${(rule.model_whitelist || []).filter((p) => p.trim() !== '').length}` : '',
                  ].filter(Boolean).join(' · ')"
                >
                  <template #title>
                    <span class="min-w-0 truncate">{{ getBetaDisplayName(rule.beta_token) }}</span>
                    <!-- The raw token, when the name above is a friendlier alias of it. -->
                    <span
                      :class="getBetaDisplayName(rule.beta_token) === rule.beta_token ? 'hidden' : 'hidden sm:inline'"
                      class="truncate rounded-sm bg-elevated px-1.5 font-mono text-[11px] leading-5 font-normal text-muted"
                    >{{ rule.beta_token }}</span>
                  </template>
                  <template #control>
                    <Select
                      :modelValue="rule.action"
                      @update:modelValue="rule.action = $event as any"
                      :options="betaPolicyActionOptions"
                      :aria-label="t('admin.settings.betaPolicy.action')"
                      class="w-40 sm:w-48"
                    />
                  </template>
                  <template #fields>
                    <div class="grid gap-4 sm:grid-cols-2">
                      <!-- Scope -->
                      <UFormField :label="t('admin.settings.betaPolicy.scope')">
                        <Select
                          :modelValue="rule.scope"
                          @update:modelValue="rule.scope = $event as any"
                          :options="betaPolicyScopeOptions"
                          class="w-full"
                        />
                      </UFormField>

                      <!-- Error Message (only when action=block) -->
                      <HintFormField
                        v-if="rule.action === 'block'"
                        :label="t('admin.settings.betaPolicy.errorMessage')"
                        :hint="t('admin.settings.betaPolicy.errorMessageHint')"
                      >
                        <UInput
                          v-model="rule.error_message"
                          type="text"
                          :placeholder="
                            t('admin.settings.betaPolicy.errorMessagePlaceholder')
                          "
                          class="w-full"
                        />
                      </HintFormField>
                    </div>

                    <!-- Quick Presets (only for tokens with presets) -->
                    <UFormField
                      v-if="betaPresets[rule.beta_token]?.length"
                      :label="t('admin.settings.betaPolicy.quickPresets')"
                    >
                      <div class="flex flex-wrap gap-2">
                        <UButton
                          v-for="preset in betaPresets[rule.beta_token]"
                          :key="preset.label"
                          @click="applyBetaPreset(rule, preset)"
                          :title="preset.description"
                          color="neutral"
                          variant="outline"
                          size="sm"
                        >
                          {{ preset.label }}
                        </UButton>
                      </div>
                    </UFormField>

                    <!-- Model Whitelist -->
                    <HintFormField
                      :label="t('admin.settings.betaPolicy.modelWhitelist')"
                      :hint="t('admin.settings.betaPolicy.modelWhitelistHint')"
                      :ui="{ container: 'grid gap-1.5 w-full' }"
                    >
                      <div
                        v-for="(_, index) in rule.model_whitelist || []"
                        :key="index"
                        class="flex items-center gap-2"
                      >
                        <UInput
                          v-model="rule.model_whitelist![index]"
                          type="text"
                          :placeholder="
                            t('admin.settings.betaPolicy.modelPatternPlaceholder')
                          "
                          size="sm"
                          class="min-w-0 flex-1 font-mono"
                        />
                        <UButton
                          icon="i-kubai-x"
                          square
                          @click="rule.model_whitelist!.splice(index, 1)"
                          color="error"
                          variant="ghost"
                          size="xs"
                          class="shrink-0"
                        />
                      </div>
                      <div class="flex flex-wrap items-center gap-1.5">
                        <UButton
                          icon="i-kubai-plus"
                          @click="
                            if (!rule.model_whitelist) rule.model_whitelist = [];
                            rule.model_whitelist.push('');
                          "
                          color="neutral"
                          variant="outline"
                          size="xs"
                        >
                          {{ t("admin.settings.betaPolicy.addModelPattern") }}
                        </UButton>
                        <span class="ms-2 text-xs text-dimmed">{{ t("admin.settings.betaPolicy.commonPatterns") }}:</span>
                        <UButton
                          v-for="pattern in commonModelPatterns"
                          :key="pattern"
                          @click="addQuickPattern(rule, pattern)"
                          color="neutral"
                          variant="soft"
                          size="xs"
                          class="font-mono"
                        >
                          {{ pattern }}
                        </UButton>
                      </div>
                    </HintFormField>

                    <!-- Fallback Action (only when model_whitelist is non-empty) -->
                    <HintFormField
                      v-if="
                        rule.model_whitelist && rule.model_whitelist.length > 0
                      "
                      :label="t('admin.settings.betaPolicy.fallbackAction')"
                      :hint="t('admin.settings.betaPolicy.fallbackActionHint')"
                    >
                      <Select
                        :modelValue="rule.fallback_action || 'pass'"
                        @update:modelValue="rule.fallback_action = $event as any"
                        :options="betaPolicyActionOptions"
                        class="w-full sm:w-56"
                      />
                      <div v-if="rule.fallback_action === 'block'" class="mt-2">
                        <UInput
                          v-model="rule.fallback_error_message"
                          type="text"
                          :placeholder="
                            t(
                              'admin.settings.betaPolicy.fallbackErrorMessagePlaceholder',
                            )
                          "
                          class="w-full"
                        />
                      </div>
                    </HintFormField>
                  </template>
                </SettingRow>
              </SettingGroup>
            </SettingPanel>
            <!-- Save Button -->
          </SettingsSection>
          </AdvancedEngineeringPanel>
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from "vue";
import { useI18n } from "vue-i18n";
import AdvancedEngineeringPanel from "@/views/admin/settings/AdvancedEngineeringPanel.vue";
import BaseDialog from "@/components/common/BaseDialog.vue";
import HelpTooltip from "@/components/common/HelpTooltip.vue";
import HintFormField from "@/components/common/HintFormField.vue";
import OpenAIFastPolicyUserSelector from "@/views/admin/settings/OpenAIFastPolicyUserSelector.vue";
import ProxySelector from "@/components/common/ProxySelector.vue";
import Select from "@/components/common/Select.vue";
import SettingGroup from "@/components/common/SettingGroup.vue";
import SettingPanel from "@/components/common/SettingPanel.vue";
import SettingRow from "@/components/common/SettingRow.vue";
import SettingsSection from "@/views/admin/settings/SettingsSection.vue";
import Toggle from "@/components/common/Toggle.vue";
import { normalizeZeroOutputEffectivePolicy } from "@/utils/zeroOutputBilling";
import { useSettingsContext } from "./settingsContext";

const { t } = useI18n();
const {
  addClaudeOAuthSystemPromptBlock,
  addCodexBlacklistRow,
  addCodexFingerprintRow,
  addCodexWhitelistRow,
  addOpenAIFastPolicyModelPattern,
  addOpenAIFastPolicyRule,
  addQuickPattern,
  addWebSearchProvider,
  apiKeyVisible,
  applyBetaPreset,
  applyClaudeOAuthSystemPromptPreset,
  betaPolicyActionOptions,
  betaPolicyForm,
  betaPolicyLoading,
  betaPolicySaving,
  betaPolicyScopeOptions,
  betaPresets,
  claudeOAuthSystemPromptBlockTypeOptions,
  claudeOAuthSystemPromptBlocks,
  claudeOAuthSystemPromptCacheTTLOptions,
  claudeOAuthSystemPromptPresetOptions,
  codexBlacklistRows,
  codexFingerprintNoRequired,
  codexFingerprintRows,
  codexSyncedVersionLabel,
  codexWhitelistRows,
  commonModelPatterns,
  copyApiKey,
  expandedProviders,
  form,
  formatSubscribedAt,
  gatewayAdvancedEngineeringOpen,
  getBetaDisplayName,
  getClaudeOAuthBlockTypeLabel,
  getClaudeOAuthPresetLabel,
  hasOpenAIFastPolicyTargetModels,
  loadFailed,
  apiKeyAccountCreateDefaultsForm,
  apiKeyAccountCreateDefaultsLoading,
  apiKeyAccountCreateDefaultsSaving,
  applyModelWhitelistAutoSyncDefaultsToExisting,
  applyUpstreamBillingProbeDefaultsToExisting,
  markClaudeOAuthSystemPromptBlockCustom,
  modelWhitelistAutoSyncApplying,
  modelWhitelistAutoSyncForm,
  modelWhitelistAutoSyncLoading,
  modelWhitelistAutoSyncSaving,
  moveClaudeOAuthSystemPromptBlock,
  ollamaCloudUsageForm,
  ollamaCloudUsageLoading,
  ollamaCloudUsageSaving,
  openAIAdvancedSchedulerWeightFields,
  openTestDialog,
  openaiFastPolicyActionOptions,
  openaiFastPolicyActionSummary,
  openaiFastPolicyForm,
  openaiFastPolicyScopeOptions,
  openaiFastPolicyTierOptions,
  overloadCooldownForm,
  overloadCooldownLoading,
  overloadCooldownSaving,
  parseSubscribedAt,
  quotaPercentage,
  rateLimit429CooldownForm,
  rateLimit429CooldownLoading,
  rateLimit429CooldownSaving,
  rectifierForm,
  rectifierLoading,
  rectifierSaving,
  removeClaudeOAuthSystemPromptBlock,
  removeCodexBlacklistRow,
  removeCodexFingerprintRow,
  removeCodexWhitelistRow,
  removeOpenAIFastPolicyModelPattern,
  removeOpenAIFastPolicyRule,
  removeWebSearchProvider,
  resetClaudeOAuthSystemPromptBlocks,
  resetWebSearchUsage,
  saveAPIKeyAccountCreateDefaults,
  saveBetaPolicySettings,
  saveModelWhitelistAutoSyncSettings,
  saveOllamaCloudUsageSettings,
  saveOverloadCooldownSettings,
  saveRateLimit429CooldownSettings,
  saveRectifierSettings,
  saveStreamTimeoutSettings,
  saveUpstreamBillingProbeSettings,
  saving,
  schedulingThresholdPlatforms,
  streamTimeoutForm,
  streamTimeoutLoading,
  streamTimeoutSaving,
  testWebSearchProvider,
  toggleClaudeOAuthSystemPromptBlock,
  toggleProviderExpand,
  upstreamBillingProbeApplying,
  upstreamBillingProbeForm,
  upstreamBillingProbeLoading,
  upstreamBillingProbeSaving,
  webSearchConfig,
  webSearchProxies,
  webSearchQuotaSummary,
  wsTestDialogOpen,
  wsTestLoading,
  wsTestQuery,
  wsTestResult,
  zeroOutputDefaultPolicyOptions,
} = useSettingsContext();

const pricingGuardFreeModelDraft = ref("");
const pricingGuardNewOverrideGroupId = ref("");

const pricingGuardModeOptions = computed(() => [
  { value: "legacy", label: t("admin.settings.gatewayForwarding.pricingGuardModes.legacy") },
  { value: "allow_warn", label: t("admin.settings.gatewayForwarding.pricingGuardModes.allow_warn") },
  { value: "reject", label: t("admin.settings.gatewayForwarding.pricingGuardModes.reject") },
]);

const pricingGuardFallbackPolicyOptions = computed(() => [
  { value: "default", label: t("admin.settings.gatewayForwarding.pricingGuardFallbacks.default") },
  { value: "mapping_chain", label: t("admin.settings.gatewayForwarding.pricingGuardFallbacks.mapping_chain") },
  { value: "strict", label: t("admin.settings.gatewayForwarding.pricingGuardFallbacks.strict") },
]);

const pricingGuardOverrideModeOptions = computed(() => [
  { value: "", label: t("admin.settings.gatewayForwarding.pricingGuardInheritGlobal") },
  ...pricingGuardModeOptions.value,
]);

const upstreamRateGuardModeOptions = computed(() => [
  { value: "selling_price", label: t("admin.accounts.upstreamRateGuard.modes.sellingPrice") },
  { value: "custom", label: t("admin.accounts.upstreamRateGuard.modes.custom") },
  { value: "both", label: t("admin.accounts.upstreamRateGuard.modes.both") },
]);

const pricingGuardOverrideFallbackOptions = computed(() => [
  { value: "", label: t("admin.settings.gatewayForwarding.pricingGuardInheritGlobal") },
  ...pricingGuardFallbackPolicyOptions.value,
]);

const pricingGuardGroupOverrideRows = computed(() =>
  Object.entries(form.billing_pricing_guard_settings.group_overrides || {})
    .map(([groupId, ov]) => ({
      groupId,
      mode: ov?.mode ?? "",
      fallback_policy: ov?.fallback_policy ?? "",
    }))
    .sort((a, b) => Number(a.groupId) - Number(b.groupId)),
);

function addPricingGuardFreeModel() {
  const value = pricingGuardFreeModelDraft.value.trim();
  if (!value) return;
  const exists = form.billing_pricing_guard_settings.free_models.some(
    (m) => m.toLowerCase() === value.toLowerCase(),
  );
  if (!exists) {
    form.billing_pricing_guard_settings.free_models.push(value);
  }
  pricingGuardFreeModelDraft.value = "";
}

function removePricingGuardFreeModel(modelName: string) {
  form.billing_pricing_guard_settings.free_models =
    form.billing_pricing_guard_settings.free_models.filter((m) => m !== modelName);
}

function addPricingGuardGroupOverride() {
  const id = Number(pricingGuardNewOverrideGroupId.value);
  if (!Number.isInteger(id) || id <= 0) return;
  const key = String(id);
  if (!form.billing_pricing_guard_settings.group_overrides[key]) {
    form.billing_pricing_guard_settings.group_overrides[key] = {
      mode: "allow_warn",
      fallback_policy: "",
    };
  }
  pricingGuardNewOverrideGroupId.value = "";
}

function updatePricingGuardGroupOverride(
  groupId: string,
  field: "mode" | "fallback_policy",
  value: string,
) {
  const current = form.billing_pricing_guard_settings.group_overrides[groupId] || {};
  if (field === "mode") {
    current.mode = (value === "legacy" || value === "allow_warn" || value === "reject" ? value : "") as
      | "legacy"
      | "allow_warn"
      | "reject"
      | "";
  } else {
    current.fallback_policy = (
      value === "default" || value === "strict" || value === "mapping_chain" ? value : ""
    ) as "default" | "strict" | "mapping_chain" | "";
  }
  form.billing_pricing_guard_settings.group_overrides[groupId] = { ...current };
}

function removePricingGuardGroupOverride(groupId: string) {
  delete form.billing_pricing_guard_settings.group_overrides[groupId];
}
</script>
