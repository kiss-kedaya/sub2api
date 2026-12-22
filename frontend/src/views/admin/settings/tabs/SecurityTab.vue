<template>
  <div class="flex flex-col gap-4 sm:gap-6 lg:gap-12">
          <GatewayIPNoticeSettings />
          <KeyRotationRiskAckSettings />
          <!-- 分权管理密钥：多 key、范围/过期/IP 白名单/撤销审计 -->
          <AdminAccessKeysSettings />
          <!-- Admin API Key Settings -->
          <SettingsSection
            id="settings-admin-api-key"
            :title="t('admin.settings.adminApiKey.title')"
            :description="t('admin.settings.adminApiKey.description')"
          >
            <SettingPanel hide-summary>
              <!-- Security Warning -->
              <UAlert
                color="warning"
                variant="subtle"
                icon="i-lucide-triangle-alert"
                :description="t('admin.settings.adminApiKey.securityWarning')"
              />
              <!-- Loading State -->
              <div v-if="adminApiKeyLoading" class="flex items-center gap-2 text-sm text-muted">
                <UIcon name="i-lucide-loader-circle" class="size-4 animate-spin text-muted" />
                {{ t("common.loading") }}
              </div>
              <!-- No Key Configured -->
              <SettingGroup v-else-if="!adminApiKeyExists">
                <SettingRow
                  :label="t('admin.settings.adminApiKey.currentKey')"
                  :summary="t('admin.settings.adminApiKey.notConfigured')"
                  persistent-summary
                  :in-summary="false"
                >
                  <template #control>
                    <UBadge color="neutral" variant="subtle" size="sm">
                      {{ t("admin.settings.adminApiKey.retiredBadge") }}
                    </UBadge>
                  </template>
                  <template #status>
                    <p class="pb-3 text-sm text-muted">
                      {{ t("admin.settings.adminApiKey.retiredHint") }}
                    </p>
                  </template>
                </SettingRow>
              </SettingGroup>
              <!-- Key Exists -->
              <SettingGroup v-else>
                <SettingRow
                  :label="t('admin.settings.adminApiKey.currentKey')"
                  :summary="adminApiKeyMasked"
                  :on="true"
                  persistent-summary
                  :in-summary="false"
                >
                  <template #control>
                    <div class="flex flex-col gap-2">
                      <div class="flex gap-2">
                        <UButton
                          @click="deleteAdminApiKey"
                          :disabled="adminApiKeyOperating"
                          color="error"
                          variant="soft"
                          size="sm"
                        >
                          {{ t("admin.settings.adminApiKey.delete") }}
                        </UButton>
                      </div>
                      <p class="text-sm text-muted">
                        {{ t("admin.settings.adminApiKey.retiredHint") }}
                      </p>
                    </div>
                  </template>
                  <!-- Newly Generated Key Display: live state, never folded away -->
                  <template #status>
                    <div v-if="newAdminApiKey" class="grid gap-2 pb-3">
                      <p class="text-sm font-medium text-success">
                        {{ t("admin.settings.adminApiKey.keyWarning") }}
                      </p>
                      <div class="flex items-center gap-2">
                        <code
                          class="min-w-0 flex-1 select-all wrap-anywhere rounded-sm border border-success/30 bg-default px-3 py-2 font-mono text-sm"
                        >
                          {{ newAdminApiKey }}
                        </code>
                        <UButton @click="copyNewKey" size="sm">
                          {{ t("admin.settings.adminApiKey.copyKey") }}
                        </UButton>
                      </div>
                      <p class="text-xs text-success">
                        {{ t("admin.settings.adminApiKey.usage") }}
                      </p>
                    </div>
                  </template>
                </SettingRow>
              </SettingGroup>
            </SettingPanel>
          </SettingsSection>

          <!-- Registration Settings -->
          <SettingsSection
            id="settings-registration"
            :title="t('admin.settings.registration.title')"
            :description="t('admin.settings.registration.description')"
          >
            <SettingPanel>
              <!-- Enable Registration -->
              <SettingGroup>
                <SettingRow
                  :label="t('admin.settings.registration.enableRegistration')"
                  :hint="t('admin.settings.registration.enableRegistrationHint')"
                  :on="form.registration_enabled">
                  <template #control>
                    <Toggle v-model="form.registration_enabled" />
                  </template>
                </SettingRow>
                <!-- Email Verification -->
                <SettingRow
                  :label="t('admin.settings.registration.emailVerification')"
                  :hint="t('admin.settings.registration.emailVerificationHint')"
                  :on="form.email_verify_enabled">
                  <template #control>
                    <Toggle v-model="form.email_verify_enabled" />
                  </template>
                </SettingRow>
                <!-- Email Suffix Whitelist -->
                <SettingRow
                  :label="t('admin.settings.registration.emailSuffixWhitelist')"
                  :on="true"
                  :in-summary="false"
                  persistent-summary
                  :summary="t('common.settingsSummary.itemCount', { count: (registrationEmailSuffixWhitelistTags).length })">
                  <template #hint>
                    <span class="block">
                      {{ t("admin.settings.registration.emailSuffixWhitelistHint") }}
                    </span>
                    <span class="block mt-1">
                      {{ t("admin.settings.registration.emailSuffixWhitelistInputHint") }}
                    </span>
                  </template>
                  <template #fields>
                    <div class="mt-3 rounded-lg border border-default bg-default p-2">
                      <div class="flex flex-wrap items-center gap-2">
                        <span
                          v-for="suffix in registrationEmailSuffixWhitelistTags"
                          :key="suffix"
                          class="inline-flex items-center gap-1 rounded-sm bg-elevated px-2 py-1 text-xs font-mono text-toned"
                        >
                          <span>{{ suffix }}</span>
                          <UButton
                            icon="i-lucide-x"
                            square
                            @click="
                              removeRegistrationEmailSuffixWhitelistTag(suffix)
                            "
                            color="neutral"
                            variant="ghost"
                          />
                        </span>

                        <div
                          class="flex min-w-[220px] flex-1 items-center gap-1 rounded-sm border border-transparent px-2 py-1 focus-within:border-primary-300"
                        >
                          <UInput
                            v-model="registrationEmailSuffixWhitelistDraft"
                            type="text"
                            :placeholder="
                              t(
                                'admin.settings.registration.emailSuffixWhitelistPlaceholder',
                              )
                            "
                            @input="
                              handleRegistrationEmailSuffixWhitelistDraftInput
                            "
                            @keydown="
                              handleRegistrationEmailSuffixWhitelistDraftKeydown
                            "
                            @blur="commitRegistrationEmailSuffixWhitelistDraft"
                            @paste="handleRegistrationEmailSuffixWhitelistPaste"
                            class="w-full font-mono"
                          />
                        </div>
                      </div>
                    </div>
                  </template>
                </SettingRow>
                <!-- Exact Email Blacklist -->
                <RegistrationEmailBlacklistEditor />
                <!-- Email Domain Quota -->
                <SettingRow
                  :label="t('admin.settings.registration.emailDomainQuota')"
                  :hint="t('admin.settings.registration.emailDomainQuotaHint')"
                  :on="form.registration_email_domain_quota_enabled">
                  <template #control>
                    <Toggle v-model="form.registration_email_domain_quota_enabled" />
                  </template>
                </SettingRow>
                <SettingRow
                  :label="t('admin.settings.registration.emailAliasBlock')"
                  :hint="t('admin.settings.registration.emailAliasBlockHint')"
                  :on="form.registration_email_alias_block_enabled">
                  <template #control>
                    <Toggle v-model="form.registration_email_alias_block_enabled" />
                  </template>
                </SettingRow>
                <!-- Same-IP Registration Limit -->
                <SettingRow
                  :label="t('admin.settings.registration.ipLimit')"
                  :hint="t('admin.settings.registration.ipLimitHint')"
                  :on="form.registration_ip_limit_enabled">
                  <template #control>
                    <Toggle
                      v-model="form.registration_ip_limit_enabled"
                      data-testid="registration-ip-limit-toggle"
                    />
                  </template>
                </SettingRow>
                <SettingRow
                  v-if="form.registration_ip_limit_enabled"
                  :label="t('admin.settings.registration.ipLimitCount')"
                  :hint="t('admin.settings.registration.ipLimitCountHint')"
                  :on="true"
                  :in-summary="false">
                  <template #control>
                    <UInput
                      v-model.number="form.registration_ip_limit_count"
                      type="number"
                      min="1"
                      max="1000"
                      class="w-28 text-right tabular-nums"
                      data-testid="registration-ip-limit-count-input"
                    />
                  </template>
                </SettingRow>
                <SettingRow
                  v-if="form.registration_ip_limit_enabled"
                  :label="t('admin.settings.registration.ipLimitWindowHours')"
                  :hint="t('admin.settings.registration.ipLimitWindowHoursHint')"
                  :on="true"
                  :in-summary="false">
                  <template #control>
                    <UInput
                      v-model.number="form.registration_ip_limit_window_hours"
                      type="number"
                      min="0"
                      max="8760"
                      class="w-28 text-right tabular-nums"
                      data-testid="registration-ip-limit-window-hours-input"
                    />
                  </template>
                </SettingRow>
                <!-- Promo Code -->
                <SettingRow
                  :label="t('admin.settings.registration.promoCode')"
                  :hint="t('admin.settings.registration.promoCodeHint')"
                  :on="form.promo_code_enabled">
                  <template #control>
                    <Toggle v-model="form.promo_code_enabled" />
                  </template>
                </SettingRow>
                <!-- Invitation Code -->
                <SettingRow
                  :label="t('admin.settings.registration.invitationCode')"
                  :hint="t('admin.settings.registration.invitationCodeHint')"
                  :on="form.invitation_code_enabled">
                  <template #control>
                    <Toggle v-model="form.invitation_code_enabled" />
                  </template>
                </SettingRow>
                <!-- Password Reset - Only show when email verification is enabled -->
                <SettingRow
                  v-if="form.email_verify_enabled"
                  :label="t('admin.settings.registration.passwordReset')"
                  :hint="t('admin.settings.registration.passwordResetHint')"
                  :on="form.password_reset_enabled">
                  <template #control>
                    <Toggle v-model="form.password_reset_enabled" />
                  </template>
                </SettingRow>
                <!-- Frontend URL - Only show when password reset is enabled -->
                <SettingRow
                  wide-control
                  v-if="form.email_verify_enabled && form.password_reset_enabled"
                  :label="t('admin.settings.registration.frontendUrl')"
                  :hint="t('admin.settings.registration.frontendUrlHint')"
                  :on="true"
                  :in-summary="false">
                  <template #control>
                    <UInput
                      v-model="form.frontend_url"
                      type="url"
                      :placeholder="
                        t('admin.settings.registration.frontendUrlPlaceholder')
                      "
                      class="w-full"
                    />
                  </template>
                </SettingRow>
                <!-- TOTP 2FA -->
                <SettingRow
                  :label="t('admin.settings.registration.totp')"
                  :hint="t('admin.settings.registration.totpHint')"
                  :on="form.totp_enabled">
                  <template #control>
                    <Toggle v-model="form.totp_enabled" :disabled="!form.totp_encryption_key_configured" />
                  </template>
                  <template #status>
                    <p v-if="!form.totp_encryption_key_configured" class="settings-row-status text-warning">
                      {{ t("admin.settings.registration.totpKeyNotConfigured") }}
                    </p>
                  </template>
                </SettingRow>
              <!-- Passkey sign-in -->
              <div class="grid" data-testid="passkey-settings">
                <SettingRow
                  :label="t('admin.settings.security.passkey')"
                  :hint="t('admin.settings.security.passkeyHint')"
                  :on="form.passkey_enabled">
                  <template #control>
                    <Toggle
                      v-model="form.passkey_enabled"
                      data-testid="passkey-toggle"
                      :disabled="!form.passkey_configured"
                    />
                  </template>
                  <!-- Deployment state belongs to this row: it is why the switch above may be disabled. -->
                  <template #status>
                    <div
                      class="settings-row-status"
                      :class="form.passkey_configured ? 'text-success' : 'text-warning'"
                      data-testid="passkey-config-status"
                    >
                      <p class="font-medium">
                        {{
                          form.passkey_configured
                            ? t("admin.settings.security.passkeyConfigured")
                            : t("admin.settings.security.passkeyNotConfigured")
                        }}
                      </p>
                      <p class="wrap-anywhere text-muted">
                        {{ t("admin.settings.security.passkeyRPID") }}:
                        {{ form.passkey_rp_id || t("admin.settings.security.passkeyValueNotConfigured") }}
                      </p>
                      <p class="wrap-anywhere text-muted">
                        {{ t("admin.settings.security.passkeyOrigins") }}:
                        {{
                          form.passkey_rp_origins.length > 0
                            ? form.passkey_rp_origins.join(", ")
                            : t(
                                "admin.settings.security.passkeyValueNotConfigured",
                              )
                        }}
                      </p>
                      <p v-if="!form.passkey_configured">
                        {{ t("admin.settings.security.passkeyDeploymentHint") }}
                      </p>
                    </div>
                  </template>
                </SettingRow>
              </div>
              </SettingGroup>
              <!-- 敏感操作 step-up 2FA -->
              <SettingGroup>
                <SettingRow
                  :label="t('admin.settings.security.stepUp')"
                  :hint="t('admin.settings.security.stepUpHint')"
                  :on="form.step_up_enabled">
                  <template #control>
                    <Toggle v-model="form.step_up_enabled" />
                  </template>
                </SettingRow>
                <!-- 登录首步凭据无效挑战稳定伪装（审计 A-P1-02，默认关闭） -->
                <SettingRow
                  :label="t('admin.settings.security.loginShapeDisguise')"
                  :hint="t('admin.settings.security.loginShapeDisguiseHint')"
                  :on="form.login_shape_disguise_enabled">
                  <template #control>
                    <Toggle v-model="form.login_shape_disguise_enabled" data-testid="login-shape-disguise-toggle" />
                  </template>
                </SettingRow>
                <!-- 会话 IP/UA 绑定 -->
                <SettingRow
                  :label="t('admin.settings.security.sessionBinding')"
                  :hint="t('admin.settings.security.sessionBindingHint')"
                  :on="form.session_binding_enabled">
                  <template #control>
                    <Toggle v-model="form.session_binding_enabled" />
                  </template>
                </SettingRow>
                <!-- 审计日志保留天数 -->
                <SettingRow
                  :label="t('admin.settings.security.auditRetention')"
                  :hint="t('admin.settings.security.auditRetentionHint')"
                  :on="true"
                  :in-summary="false">
                  <template #control>
                    <UInput v-model.number="form.audit_log_retention_days" type="number" min="0" class="w-28 text-right" />
                  </template>
                </SettingRow>
              </SettingGroup>
            </SettingPanel>
          </SettingsSection>

          <!-- API Key IP ACL Settings -->
          <SettingsSection
            :title="t('admin.settings.apiKeyAcl.title')"
            :description="t('admin.settings.apiKeyAcl.description')"
          >
            <SettingPanel hide-summary>
              <SettingGroup>
                <SettingRow
                  :label="t('admin.settings.apiKeyAcl.trustForwardedIp')"
                  :hint="t('admin.settings.apiKeyAcl.trustForwardedIpHint')"
                  :on="form.api_key_acl_trust_forwarded_ip">
                  <template #control>
                    <Toggle v-model="form.api_key_acl_trust_forwarded_ip" />
                  </template>
                </SettingRow>
                <SettingRow
                  v-if="form.api_key_acl_trust_forwarded_ip"
                  :label="t('admin.settings.apiKeyAcl.forwardedClientIpHeaders')"
                  :on="true"
                  :in-summary="false"
                  persistent-summary
                  :summary="t('common.settingsSummary.itemCount', { count: (form.forwarded_client_ip_headers).length })">
                  <template #hint>
                    <span class="block">
                      {{ t("admin.settings.apiKeyAcl.forwardedClientIpHeadersHint") }}
                    </span>
                    <span class="block mt-1">
                      {{ t("admin.settings.apiKeyAcl.forwardedClientIpHeadersRiskHint") }}
                    </span>
                  </template>
                  <template #fields>
                    <div class="mt-3 rounded-lg border border-default bg-default p-2">
                      <div class="flex flex-wrap items-center gap-2">
                        <span
                          v-for="header in form.forwarded_client_ip_headers"
                          :key="header"
                          data-testid="forwarded-client-ip-header-tag"
                          class="inline-flex items-center gap-1 rounded-sm bg-elevated px-2 py-1 text-xs font-mono text-toned"
                        >
                          <span>{{ header }}</span>
                          <UButton
                            icon="i-lucide-x"
                            square
                            :aria-label="t('admin.settings.apiKeyAcl.removeForwardedClientIpHeader', { header })"
                            @click="removeForwardedClientIpHeader(header)"
                            color="neutral"
                            variant="ghost"
                          />
                        </span>
                        <div
                          class="flex min-w-[220px] flex-1 items-center gap-1 rounded-sm border border-transparent px-2 py-1 focus-within:border-primary-300"
                        >
                          <UInput
                            id="forwarded-client-ip-headers"
                            v-model="forwardedClientIpHeaderDraft"
                            data-testid="forwarded-client-ip-headers-input"
                            type="text"
                            :placeholder="t('admin.settings.apiKeyAcl.forwardedClientIpHeadersPlaceholder')"
                            @keydown="handleForwardedClientIpHeaderKeydown"
                            @blur="commitForwardedClientIpHeaderDraft"
                            @paste="handleForwardedClientIpHeaderPaste"
                            class="w-full font-mono"
                          />
                        </div>
                      </div>
                    </div>
                  </template>
                </SettingRow>
              </SettingGroup>
            </SettingPanel>
          </SettingsSection>

          <!-- Panel API Rate Limit Settings -->
          <SettingsSection
            :title="t('admin.settings.panelRateLimit.title')"
            :description="t('admin.settings.panelRateLimit.description')"
            :loading="panelRateLimitLoading"
          >
            <template #actions>
              <UButton
                :loading="panelRateLimitSaving"
                data-testid="panel-rate-limit-save"
                @click="savePanelRateLimitSettings"
                :disabled="panelRateLimitSaving || panelRateLimitLoading || !panelRateLimitLoaded"
              >
                {{ panelRateLimitSaving ? t("common.saving") : t("common.save") }}
              </UButton>
            </template>
            <SettingPanel hide-summary>
              <UAlert
                v-if="panelRateLimitLoadError"
                color="error"
                variant="subtle"
                icon="i-lucide-triangle-alert"
                data-testid="panel-rate-limit-load-error"
                :description="t('admin.settings.panelRateLimit.loadFailed')"
              >
                <template #actions>
                  <UButton
                    color="error"
                    variant="outline"
                    size="xs"
                    :loading="panelRateLimitLoading"
                    data-testid="panel-rate-limit-retry"
                    @click="loadPanelRateLimitSettings"
                  >
                    {{ t("admin.settings.panelRateLimit.retry") }}
                  </UButton>
                </template>
              </UAlert>
              <!-- 计数维度说明：按账号计数，反代部署无误伤 -->
              <UAlert
                color="info"
                variant="subtle"
                icon="i-lucide-info"
                :description="t('admin.settings.panelRateLimit.proxySafeNote')"
              />
              <SettingGroup v-if="panelRateLimitLoaded">
                <SettingRow
                  :label="t('admin.settings.panelRateLimit.enabled')"
                  :hint="t('admin.settings.panelRateLimit.enabledHint')"
                  :on="panelRateLimitForm.enabled">
                  <template #control>
                    <Toggle v-model="panelRateLimitForm.enabled" />
                  </template>
                </SettingRow>
                <template v-if="panelRateLimitForm.enabled">
                  <div class="grid">
                    <SettingRow
                      :label="t('admin.settings.panelRateLimit.userRpm')"
                      :hint="t('admin.settings.panelRateLimit.userRpmHint')"
                      :on="true"
                      :in-summary="false"
                      persistent-summary
                      :summary="panelRateLimitForm.user_rpm == null ? '' : String(panelRateLimitForm.user_rpm)">
                      <template #fields>
                        <div class="flex items-center gap-2">
                          <UInput
                            v-model.number="panelRateLimitForm.user_rpm"
                            data-testid="panel-rate-limit-user-rpm"
                            type="number"
                            min="0"
                            max="100000"
                            class="w-32"
                          />
                          <span class="text-sm text-muted">
                            {{ t("admin.settings.panelRateLimit.perMinute") }}
                          </span>
                        </div>
                      </template>
                    </SettingRow>

                    <SettingRow
                      :label="t('admin.settings.panelRateLimit.heavyRpm')"
                      :hint="t('admin.settings.panelRateLimit.heavyRpmHint')"
                      :on="true"
                      :in-summary="false"
                      persistent-summary
                      :summary="panelRateLimitForm.heavy_rpm == null ? '' : String(panelRateLimitForm.heavy_rpm)">
                      <template #fields>
                        <div class="flex items-center gap-2">
                          <UInput
                            v-model.number="panelRateLimitForm.heavy_rpm"
                            type="number"
                            min="0"
                            max="100000"
                            class="w-32"
                          />
                          <span class="text-sm text-muted">
                            {{ t("admin.settings.panelRateLimit.perMinute") }}
                          </span>
                        </div>
                      </template>
                    </SettingRow>

                    <SettingRow
                      :label="t('admin.settings.panelRateLimit.publicIpRpm')"
                      :hint="t('admin.settings.panelRateLimit.publicIpRpmHint')"
                      :on="true"
                      :in-summary="false"
                      persistent-summary
                      :summary="panelRateLimitForm.public_ip_rpm == null ? '' : String(panelRateLimitForm.public_ip_rpm)">
                      <template #fields>
                        <div class="flex items-center gap-2">
                          <UInput
                            v-model.number="panelRateLimitForm.public_ip_rpm"
                            type="number"
                            min="0"
                            max="100000"
                            class="w-32"
                          />
                          <span class="text-sm text-muted">
                            {{ t("admin.settings.panelRateLimit.perMinute") }}
                          </span>
                        </div>
                      </template>
                    </SettingRow>
                  </div>
                  <SettingRow
                    :label="t('admin.settings.panelRateLimit.exemptAdmin')"
                    :hint="t('admin.settings.panelRateLimit.exemptAdminHint')"
                    :on="panelRateLimitForm.exempt_admin">
                    <template #control>
                      <Toggle v-model="panelRateLimitForm.exempt_admin" />
                    </template>
                  </SettingRow>
                </template>
              </SettingGroup>
            </SettingPanel>
          </SettingsSection>

          <!-- Admin 401/403 Probe Alert Settings -->
          <SettingsSection
            id="settings-admin-auth-probe"
            :title="t('admin.settings.adminAuthProbe.title')"
            :description="t('admin.settings.adminAuthProbe.description')"
            :loading="adminAuthProbeLoading"
          >
            <template #actions>
              <UButton
                :loading="adminAuthProbeSaving"
                data-testid="admin-auth-probe-save"
                @click="saveAdminAuthProbeSettings"
                :disabled="adminAuthProbeSaving"
              >
                {{ adminAuthProbeSaving ? t("common.saving") : t("common.save") }}
              </UButton>
            </template>
            <SettingPanel hide-summary>
              <UAlert
                color="warning"
                variant="subtle"
                icon="i-lucide-shield-alert"
                :description="t('admin.settings.adminAuthProbe.privacyNote')"
              />
              <SettingGroup>
                <SettingRow
                  :label="t('admin.settings.adminAuthProbe.enabled')"
                  :hint="t('admin.settings.adminAuthProbe.enabledHint')"
                  :on="adminAuthProbeForm.enabled">
                  <template #control>
                    <Toggle v-model="adminAuthProbeForm.enabled" data-testid="admin-auth-probe-enabled" />
                  </template>
                </SettingRow>
                <template v-if="adminAuthProbeForm.enabled">
                  <SettingRow
                    :label="t('admin.settings.adminAuthProbe.threshold')"
                    :hint="t('admin.settings.adminAuthProbe.thresholdHint')"
                    :on="true"
                    :in-summary="false"
                    persistent-summary
                    :summary="String(adminAuthProbeForm.threshold)">
                    <template #fields>
                      <div class="flex items-center gap-2">
                        <UInput
                          v-model.number="adminAuthProbeForm.threshold"
                          data-testid="admin-auth-probe-threshold"
                          type="number"
                          min="1"
                          max="100000"
                          class="w-32"
                        />
                        <span class="text-sm text-muted">
                          {{ t("admin.settings.adminAuthProbe.times") }}
                        </span>
                      </div>
                    </template>
                  </SettingRow>
                  <SettingRow
                    :label="t('admin.settings.adminAuthProbe.distinctPaths')"
                    :hint="t('admin.settings.adminAuthProbe.distinctPathsHint')"
                    :on="true"
                    :in-summary="false"
                    persistent-summary
                    :summary="String(adminAuthProbeForm.distinct_paths)">
                    <template #fields>
                      <div class="flex items-center gap-2">
                        <UInput
                          v-model.number="adminAuthProbeForm.distinct_paths"
                          data-testid="admin-auth-probe-distinct-paths"
                          type="number"
                          min="1"
                          max="10000"
                          class="w-32"
                        />
                        <span class="text-sm text-muted">
                          {{ t("admin.settings.adminAuthProbe.pathsUnit") }}
                        </span>
                      </div>
                    </template>
                  </SettingRow>
                  <SettingRow
                    :label="t('admin.settings.adminAuthProbe.windowMinutes')"
                    :hint="t('admin.settings.adminAuthProbe.windowMinutesHint')"
                    :on="true"
                    :in-summary="false"
                    persistent-summary
                    :summary="String(adminAuthProbeForm.window_minutes)">
                    <template #fields>
                      <div class="flex items-center gap-2">
                        <UInput
                          v-model.number="adminAuthProbeForm.window_minutes"
                          data-testid="admin-auth-probe-window-minutes"
                          type="number"
                          min="1"
                          max="1440"
                          class="w-32"
                        />
                        <span class="text-sm text-muted">
                          {{ t("admin.settings.adminAuthProbe.minutesUnit") }}
                        </span>
                      </div>
                    </template>
                  </SettingRow>
                  <SettingRow
                    :label="t('admin.settings.adminAuthProbe.cooldownMinutes')"
                    :hint="t('admin.settings.adminAuthProbe.cooldownMinutesHint')"
                    :on="true"
                    :in-summary="false"
                    persistent-summary
                    :summary="String(adminAuthProbeForm.cooldown_minutes)">
                    <template #fields>
                      <div class="flex items-center gap-2">
                        <UInput
                          v-model.number="adminAuthProbeForm.cooldown_minutes"
                          data-testid="admin-auth-probe-cooldown-minutes"
                          type="number"
                          min="1"
                          max="1440"
                          class="w-32"
                        />
                        <span class="text-sm text-muted">
                          {{ t("admin.settings.adminAuthProbe.minutesUnit") }}
                        </span>
                      </div>
                    </template>
                  </SettingRow>
                </template>
              </SettingGroup>
            </SettingPanel>
          </SettingsSection>

          <!-- 人机验证 Settings -->
          <SettingsSection
            id="settings-captcha"
            :title="t('admin.settings.captcha.title')"
            :description="t('admin.settings.captcha.description')"
          >
            <SettingPanel hide-summary>
              <!-- Enable Captcha -->
              <SettingGroup>
                <SettingRow
                  :label="t('admin.settings.captcha.enable')"
                  :hint="t('admin.settings.captcha.enableHint')"
                  :on="captchaMasterEnabled">
                  <template #control>
                    <Toggle v-model="captchaMasterEnabled" data-testid="captcha-enabled-toggle" />
                  </template>
                  <template #fields>
                    <template v-if="captchaMasterEnabled">
                      <!-- Provider Selector -->
                      <SettingGroup>
                        <SettingRow class="settings-row-stack" :label="t('admin.settings.captcha.provider')" :on="true" :in-summary="false">
                          <template #control>
                            <div class="settings-segmented rounded-lg" role="group" :aria-label="t('admin.settings.captcha.provider')">
                              <UButton
                                data-testid="captcha-provider-turnstile"
                                @click="selectCaptchaProvider('turnstile')"
                                color="neutral"
                                :variant="captchaProviderSelection === 'turnstile' ? 'outline' : 'ghost'"
                                :aria-pressed="captchaProviderSelection === 'turnstile'"
                                size="sm"
                                class="justify-center"
                              >
                                {{ t("admin.settings.captcha.providerTurnstile") }}
                              </UButton>
                              <UButton
                                data-testid="captcha-provider-tencent"
                                @click="selectCaptchaProvider('tencent')"
                                color="neutral"
                                :variant="captchaProviderSelection === 'tencent' ? 'outline' : 'ghost'"
                                :aria-pressed="captchaProviderSelection === 'tencent'"
                                size="sm"
                                class="justify-center"
                              >
                                {{ t("admin.settings.captcha.providerTencent") }}
                              </UButton>
                              <UButton
                                data-testid="captcha-provider-aliyun"
                                @click="selectCaptchaProvider('aliyun')"
                                color="neutral"
                                :variant="captchaProviderSelection === 'aliyun' ? 'outline' : 'ghost'"
                                :aria-pressed="captchaProviderSelection === 'aliyun'"
                                size="sm"
                                class="justify-center"
                              >
                                {{ t("admin.settings.captcha.providerAliyun") }}
                              </UButton>
                            </div>
                          </template>
                        </SettingRow>
                        <!-- Cloudflare Turnstile fields -->
                        <template v-if="captchaProviderSelection === 'turnstile'">
                          <SettingRow wide-control :label="t('admin.settings.turnstile.siteKey')" :on="true" :in-summary="false">
                            <template #hint>
                              {{ t("admin.settings.turnstile.siteKeyHint") }}
                              <a href="https://dash.cloudflare.com/" target="_blank" class="text-primary hover:underline">{{ t("admin.settings.turnstile.cloudflareDashboard") }}</a>
                            </template>
                            <template #control>
                              <UInput
                                v-model="form.turnstile_site_key"
                                type="text"
                                placeholder="0x4AAAAAAA..."
                                class="w-full font-mono"
                              />
                            </template>
                          </SettingRow>
                          <SettingRow
                            wide-control
                            :label="t('admin.settings.turnstile.secretKey')"
                            :hint="form.turnstile_secret_key_configured
                              ? t(
                                  'admin.settings.turnstile.secretKeyConfiguredHint',
                                )
                              : t('admin.settings.turnstile.secretKeyHint')"
                            :on="true"
                            :in-summary="false"
                          >
                            <template #control>
                              <UInput
                                v-model="form.turnstile_secret_key"
                                type="password"
                                placeholder="0x4AAAAAAA..."
                                class="w-full font-mono"
                              />
                            </template>
                          </SettingRow>
                        </template>
                        <!-- Tencent Captcha fields -->
                        <template v-else-if="captchaProviderSelection === 'tencent'">
                          <SettingRow
                            :label="t('admin.settings.tencentCaptcha.region')"
                            :hint="t('admin.settings.tencentCaptcha.regionHint')"
                            :on="true"
                            :in-summary="false"
                          >
                            <template #control>
                              <div class="settings-segmented rounded-lg" role="group" :aria-label="t('admin.settings.tencentCaptcha.region')">
                                <UButton
                                  data-testid="tencent-captcha-region-cn"
                                  @click="form.tencent_captcha_region = 'cn'"
                                  color="neutral"
                                  :variant="form.tencent_captcha_region !== 'intl' ? 'outline' : 'ghost'"
                                  :aria-pressed="form.tencent_captcha_region !== 'intl'"
                                  size="sm"
                                  class="justify-center"
                                >
                                  {{ t("admin.settings.tencentCaptcha.regionCn") }}
                                </UButton>
                                <UButton
                                  data-testid="tencent-captcha-region-intl"
                                  @click="form.tencent_captcha_region = 'intl'"
                                  color="neutral"
                                  :variant="form.tencent_captcha_region === 'intl' ? 'outline' : 'ghost'"
                                  :aria-pressed="form.tencent_captcha_region === 'intl'"
                                  size="sm"
                                  class="justify-center"
                                >
                                  {{ t("admin.settings.tencentCaptcha.regionIntl") }}
                                </UButton>
                              </div>
                            </template>
                          </SettingRow>
                          <div class="settings-subhead">
                            <h5>{{ t("admin.settings.tencentCaptcha.appCredentialsTitle") }}</h5>
                            <p>{{ t("admin.settings.tencentCaptcha.appCredentialsHint") }}</p>
                          </div>
                          <SettingRow wide-control :label="t('admin.settings.tencentCaptcha.appId')" :on="true" :in-summary="false">
                            <template #control>
                              <UInput
                                v-model="form.tencent_captcha_app_id"
                                type="text"
                                inputmode="numeric"
                                placeholder="123456789"
                                class="w-full font-mono"
                              />
                            </template>
                          </SettingRow>
                          <SettingRow
                            wide-control
                            :label="t('admin.settings.tencentCaptcha.appSecretKey')"
                            :hint="form.tencent_captcha_app_secret_key_configured ? t('admin.settings.tencentCaptcha.configured') : t('admin.settings.tencentCaptcha.required')"
                            :on="true"
                            :in-summary="false"
                          >
                            <template #control>
                              <UInput
                                v-model="form.tencent_captcha_app_secret_key"
                                type="password"
                                autocomplete="new-password"
                                :placeholder="t('admin.settings.tencentCaptcha.keepExisting')"
                                class="w-full font-mono"
                              />
                            </template>
                          </SettingRow>
                          <div class="settings-subhead">
                            <h5>{{ t("admin.settings.tencentCaptcha.cloudCredentialsTitle") }}</h5>
                            <p>{{ t("admin.settings.tencentCaptcha.cloudCredentialsHint") }}</p>
                          </div>
                          <SettingRow
                            wide-control
                            :label="t('admin.settings.tencentCaptcha.cloudSecretId')"
                            :hint="form.tencent_captcha_cloud_secret_id_configured ? t('admin.settings.tencentCaptcha.configured') : t('admin.settings.tencentCaptcha.required')"
                            :on="true"
                            :in-summary="false"
                          >
                            <template #control>
                              <UInput
                                v-model="form.tencent_captcha_cloud_secret_id"
                                type="password"
                                autocomplete="new-password"
                                :placeholder="t('admin.settings.tencentCaptcha.keepExisting')"
                                class="w-full font-mono"
                              />
                            </template>
                          </SettingRow>
                          <SettingRow
                            wide-control
                            :label="t('admin.settings.tencentCaptcha.cloudSecretKey')"
                            :hint="form.tencent_captcha_cloud_secret_key_configured ? t('admin.settings.tencentCaptcha.configured') : t('admin.settings.tencentCaptcha.required')"
                            :on="true"
                            :in-summary="false"
                          >
                            <template #control>
                              <UInput
                                v-model="form.tencent_captcha_cloud_secret_key"
                                type="password"
                                autocomplete="new-password"
                                :placeholder="t('admin.settings.tencentCaptcha.keepExisting')"
                                class="w-full font-mono"
                              />
                            </template>
                          </SettingRow>
                        <div class="settings-footnote">
                          <p>{{ t("admin.settings.tencentCaptcha.camPermissionHint") }}</p>
                          <p>{{ t("admin.settings.tencentCaptcha.aidEncryptedHint") }}</p>
                          <div class="flex flex-wrap gap-x-4 gap-y-1">
                            <a
                              :href="tencentCaptchaLinks.console"
                              target="_blank"
                              rel="noopener noreferrer"
                              class="text-primary hover:underline"
                            >
                              {{ t("admin.settings.tencentCaptcha.openCaptchaConsole") }}
                            </a>
                            <a
                              :href="tencentCaptchaLinks.cloudKeys"
                              target="_blank"
                              rel="noopener noreferrer"
                              class="text-primary hover:underline"
                            >
                              {{ t("admin.settings.tencentCaptcha.createCloudKeys") }}
                            </a>
                            <a
                              :href="tencentCaptchaLinks.webDocs"
                              target="_blank"
                              rel="noopener noreferrer"
                              class="text-primary hover:underline"
                            >
                              {{ t("admin.settings.tencentCaptcha.openWebDocs") }}
                            </a>
                          </div>
                        </div>
                        </template>
                        <!-- Aliyun Captcha 2.0 fields -->
                        <template v-else>
                        <SettingRow
                          :label="t('admin.settings.aliyunCaptcha.region')"
                          :hint="t('admin.settings.aliyunCaptcha.regionHint')"
                          :on="true"
                          :in-summary="false"
                        >
                          <template #control>
                            <div class="settings-segmented rounded-lg" role="group" :aria-label="t('admin.settings.aliyunCaptcha.region')">
                              <UButton
                                @click="form.aliyun_captcha_region = 'cn'"
                                color="neutral"
                                :variant="form.aliyun_captcha_region !== 'sgp' ? 'outline' : 'ghost'"
                                :aria-pressed="form.aliyun_captcha_region !== 'sgp'"
                                size="sm"
                                class="justify-center"
                              >
                                {{ t("admin.settings.aliyunCaptcha.regionCn") }}
                              </UButton>
                              <UButton
                                @click="form.aliyun_captcha_region = 'sgp'"
                                color="neutral"
                                :variant="form.aliyun_captcha_region === 'sgp' ? 'outline' : 'ghost'"
                                :aria-pressed="form.aliyun_captcha_region === 'sgp'"
                                size="sm"
                                class="justify-center"
                              >
                                {{ t("admin.settings.aliyunCaptcha.regionSgp") }}
                              </UButton>
                            </div>
                          </template>
                        </SettingRow>
                        <SettingRow
                          wide-control
                          :label="t('admin.settings.aliyunCaptcha.prefix')"
                          :hint="t('admin.settings.aliyunCaptcha.prefixHint')"
                          :on="true"
                          :in-summary="false"
                        >
                          <template #control>
                            <UInput
                              v-model="form.aliyun_captcha_prefix"
                              type="text"
                              placeholder="14xxxxx"
                              class="w-full font-mono"
                            />
                          </template>
                        </SettingRow>
                        <SettingRow
                          wide-control
                          :label="t('admin.settings.aliyunCaptcha.sceneId')"
                          :hint="t('admin.settings.aliyunCaptcha.sceneIdHint')"
                          :on="true"
                          :in-summary="false"
                        >
                          <template #control>
                            <UInput
                              v-model="form.aliyun_captcha_scene_id"
                              type="text"
                              placeholder="1cxxxxxx"
                              class="w-full font-mono"
                            />
                          </template>
                        </SettingRow>
                        <SettingRow
                          wide-control
                          :label="t('admin.settings.aliyunCaptcha.accessKeyId')"
                          :hint="t('admin.settings.aliyunCaptcha.accessKeyIdHint')"
                          :on="true"
                          :in-summary="false"
                        >
                          <template #control>
                            <UInput
                              v-model="form.aliyun_captcha_access_key_id"
                              type="text"
                              placeholder="LTAI..."
                              class="w-full font-mono"
                            />
                          </template>
                        </SettingRow>
                        <SettingRow
                          wide-control
                          :label="t('admin.settings.aliyunCaptcha.accessKeySecret')"
                          :hint="form.aliyun_captcha_access_key_secret_configured
                            ? t(
                                'admin.settings.aliyunCaptcha.accessKeySecretConfiguredHint',
                              )
                            : t('admin.settings.aliyunCaptcha.accessKeySecretHint')"
                          :on="true"
                          :in-summary="false"
                        >
                          <template #control>
                            <UInput
                              v-model="form.aliyun_captcha_access_key_secret"
                              type="password"
                              autocomplete="new-password"
                              placeholder="••••••••"
                              class="w-full font-mono"
                            />
                          </template>
                        </SettingRow>
                        </template>
                      </SettingGroup>
                    </template>
                  </template>
                </SettingRow>
              </SettingGroup>
              <!-- Provider fields - Only show when enabled -->
            </SettingPanel>
          </SettingsSection>
          <!-- GitHub / Google 邮箱快捷登录 -->
          <SettingsSection
            id="settings-email-oauth"
            :title="localText('邮箱快捷登录', 'Email OAuth Sign-in')"
            :description="localText(
                    '开启 GitHub 或 Google 邮箱授权登录后，系统会读取已验证邮箱，存在则直接登录，不存在则自动注册。',
                    'After GitHub or Google email OAuth is enabled, the system reads a verified email, signs in matching users, and auto-registers missing users.',
                  )"
          >
            <template #actions>
              <span class="flex items-center gap-1.5">
                <span class="inline-flex size-9 items-center justify-center rounded-lg bg-elevated" aria-hidden="true">
                  <GitHubMark class="size-5" />
                </span>
                <span class="inline-flex size-9 items-center justify-center rounded-lg bg-elevated" aria-hidden="true">
                  <GoogleMark class="size-5" />
                </span>
              </span>
            </template>
            <SettingPanel hide-summary>
              <div class="grid">
                <div class="">
                  <SettingRow
                    label="GitHub"
                    :hint="localText(
                            'GitHub OAuth App 需要 read:user user:email 权限，回调地址填写下方后端地址。',
                            'GitHub OAuth App needs read:user user:email scopes. Use the backend callback URL below.',
                          )"
                    :on="form.github_oauth_enabled">
                    <template #control>
                      <Toggle v-model="form.github_oauth_enabled" />
                    </template>
                  </SettingRow>

                  <div v-if="form.github_oauth_enabled" class="mt-4 space-y-4">
                    <div class="rounded-lg bg-elevated px-3 py-2 text-xs text-toned">
                      <template v-if="isZhLocale">
                        开通引导：GitHub Settings → Developer settings →
                        <a
                          data-testid="github-oauth-apps-guide-link"
                          href="https://github.com/settings/developers"
                          target="_blank"
                          rel="noopener noreferrer"
                          class="font-medium text-primary hover:underline"
                        >OAuth Apps</a>
                        → New OAuth App；Homepage URL 填站点域名，Authorization callback URL 填下面的后端回调地址。
                      </template>
                      <template v-else>
                        Setup guide: GitHub Settings → Developer settings →
                        <a
                          data-testid="github-oauth-apps-guide-link"
                          href="https://github.com/settings/developers"
                          target="_blank"
                          rel="noopener noreferrer"
                          class="font-medium text-primary hover:underline"
                        >OAuth Apps</a>
                        → New OAuth App. Use your site origin as Homepage URL and the backend callback URL below as Authorization callback URL.
                      </template>
                    </div>

                    <div class="grid">
                      <SettingRow
                  wide-control
                        label="Client ID"
                        :on="true"
                        :in-summary="false">
                        <template #control>
                          <UInput
                            v-model="form.github_oauth_client_id"
                            type="text"
                            placeholder="GitHub OAuth Client ID"
                            class="w-full font-mono"
                          />
                        </template>
                      </SettingRow>
                      <SettingRow
                  wide-control
                        label="Client Secret"
                        :on="true"
                        :in-summary="false">
                        <template #control>
                          <UInput
                            v-model="form.github_oauth_client_secret"
                            type="password"
                            :placeholder="
                              form.github_oauth_client_secret_configured
                                ? localText('密钥已配置，留空以保留当前值。', 'Secret configured. Leave empty to keep the current value.')
                                : 'GitHub OAuth Client Secret'
                            "
                            class="w-full font-mono"
                          />
                        </template>
                      </SettingRow>
                    </div>

                    <SettingRow
                      :label="localText('后端回调地址', 'Backend Callback URL')"
                      :on="true"
                      :in-summary="false"
                      persistent-summary
                      :summary="form.github_oauth_redirect_url == null ? '' : String(form.github_oauth_redirect_url)">
                      <template #fields>
                        <UInput
                          v-model="form.github_oauth_redirect_url"
                          type="url"
                          placeholder="https://your-domain.com/api/v1/auth/oauth/github/callback"
                          class="w-full font-mono"
                        />
                        <div class="mt-2 flex flex-col gap-2 sm:flex-row sm:items-center sm:gap-3">
                          <UButton
                            @click="setAndCopyEmailOAuthRedirectUrl('github')"
                            color="neutral"
                            variant="outline"
                            size="sm"
                            class="w-fit"
                          >
                            {{ localText("生成并复制", "Generate and copy") }}
                          </UButton>
                          <code
                            v-if="githubOAuthRedirectUrlSuggestion"
                            class="select-all wrap-anywhere rounded-sm bg-elevated px-2 py-1 font-mono text-xs text-toned"
                          >
                            {{ githubOAuthRedirectUrlSuggestion }}
                          </code>
                        </div>
                      </template>
                    </SettingRow>

                    <SettingRow
                  wide-control
                      :label="localText('前端回跳地址', 'Frontend Callback URL')"
                      :on="true"
                      :in-summary="false">
                      <template #control>
                        <UInput
                          v-model="form.github_oauth_frontend_redirect_url"
                          type="text"
                          placeholder="/auth/oauth/callback"
                          class="w-full font-mono"
                        />
                      </template>
                    </SettingRow>
                  </div>
                </div>

                <div class="">
                  <SettingRow
                    label="Google"
                    :hint="localText(
                            'Google OAuth 客户端需要 openid email profile 范围，并在凭据里登记后端回调地址。',
                            'Google OAuth client needs openid email profile scopes and the backend callback URL registered in credentials.',
                          )"
                    :on="form.google_oauth_enabled">
                    <template #control>
                      <Toggle v-model="form.google_oauth_enabled" />
                    </template>
                  </SettingRow>

                  <div v-if="form.google_oauth_enabled" class="mt-4 space-y-4">
                    <div class="rounded-lg bg-elevated px-3 py-2 text-xs text-toned">
                      {{
                        localText(
                          "开通引导：Google Cloud Console → APIs & Services → OAuth consent screen 完成同意屏幕；Credentials → Create Credentials → OAuth client ID，类型选择 Web application，并把下面地址加入 Authorized redirect URIs。",
                          "Setup guide: Google Cloud Console → APIs & Services → OAuth consent screen, then Credentials → Create Credentials → OAuth client ID, choose Web application, and add the URL below to Authorized redirect URIs.",
                        )
                      }}
                    </div>

                    <div class="grid">
                      <SettingRow
                  wide-control
                        label="Client ID"
                        :on="true"
                        :in-summary="false">
                        <template #control>
                          <UInput
                            v-model="form.google_oauth_client_id"
                            type="text"
                            placeholder="Google OAuth Client ID"
                            class="w-full font-mono"
                          />
                        </template>
                      </SettingRow>
                      <SettingRow
                  wide-control
                        label="Client Secret"
                        :on="true"
                        :in-summary="false">
                        <template #control>
                          <UInput
                            v-model="form.google_oauth_client_secret"
                            type="password"
                            :placeholder="
                              form.google_oauth_client_secret_configured
                                ? localText('密钥已配置，留空以保留当前值。', 'Secret configured. Leave empty to keep the current value.')
                                : 'Google OAuth Client Secret'
                            "
                            class="w-full font-mono"
                          />
                        </template>
                      </SettingRow>
                    </div>

                    <SettingRow
                      :label="localText('后端回调地址', 'Backend Callback URL')"
                      :on="true"
                      :in-summary="false"
                      persistent-summary
                      :summary="form.google_oauth_redirect_url == null ? '' : String(form.google_oauth_redirect_url)">
                      <template #fields>
                        <UInput
                          v-model="form.google_oauth_redirect_url"
                          type="url"
                          placeholder="https://your-domain.com/api/v1/auth/oauth/google/callback"
                          class="w-full font-mono"
                        />
                        <div class="mt-2 flex flex-col gap-2 sm:flex-row sm:items-center sm:gap-3">
                          <UButton
                            @click="setAndCopyEmailOAuthRedirectUrl('google')"
                            color="neutral"
                            variant="outline"
                            size="sm"
                            class="w-fit"
                          >
                            {{ localText("生成并复制", "Generate and copy") }}
                          </UButton>
                          <code
                            v-if="googleOAuthRedirectUrlSuggestion"
                            class="select-all wrap-anywhere rounded-sm bg-elevated px-2 py-1 font-mono text-xs text-toned"
                          >
                            {{ googleOAuthRedirectUrlSuggestion }}
                          </code>
                        </div>
                      </template>
                    </SettingRow>

                    <SettingRow
                  wide-control
                      :label="localText('前端回跳地址', 'Frontend Callback URL')"
                      :on="true"
                      :in-summary="false">
                      <template #control>
                        <UInput
                          v-model="form.google_oauth_frontend_redirect_url"
                          type="text"
                          placeholder="/auth/oauth/callback"
                          class="w-full font-mono"
                        />
                      </template>
                    </SettingRow>
                  </div>
                </div>
              </div>
            </SettingPanel>
          </SettingsSection>

          <!-- 高级工程参数 / 风险区（现网未启用的 4 家 OAuth 高级映射，默认收起） -->
          <AdvancedEngineeringPanel
            id="settings-security-advanced-engineering"
            v-model:open="securityAdvancedEngineeringOpen"
            :title="t('admin.settings.advancedEngineering.securityTitle')"
            :description="t('admin.settings.advancedEngineering.securityDescription')"
            :warning="t('admin.settings.advancedEngineering.warning')"
            :badge="t('admin.settings.advancedEngineering.securityBadge')"
            toggle-test-id="security-advanced-engineering-toggle"
            content-test-id="security-advanced-engineering-content"
          >
          <!-- LinuxDo Connect OAuth 登录 -->
          <SettingsSection
            id="settings-linuxdo"
            :title="t('admin.settings.linuxdo.title')"
            :description="t('admin.settings.linuxdo.description')"
          >
            <template #actions>
              <span class="inline-flex size-9 items-center justify-center rounded-lg bg-elevated" aria-hidden="true">
                <svg class="size-5" viewBox="0 0 16 16">
                  <path fill="#EFEFEF" d="m7.44,0s.09,0,.13,0c.09,0,.19,0,.28,0,.14,0,.29,0,.43,0,.09,0,.18,0,.27,0q.12,0,.25,0t.26.08c.15.03.29.06.44.08,1.97.38,3.78,1.47,4.95,3.11.04.06.09.12.13.18.67.96,1.15,2.11,1.3,3.28q0,.19.09.26c0,.15,0,.29,0,.44,0,.04,0,.09,0,.13,0,.09,0,.19,0,.28,0,.14,0,.29,0,.43,0,.09,0,.18,0,.27,0,.08,0,.17,0,.25q0,.19-.08.26c-.03.15-.06.29-.08.44-.38,1.97-1.47,3.78-3.11,4.95-.06.04-.12.09-.18.13-.96.67-2.11,1.15-3.28,1.3q-.19,0-.26.09c-.15,0-.29,0-.44,0-.04,0-.09,0-.13,0-.09,0-.19,0-.28,0-.14,0-.29,0-.43,0-.09,0-.18,0-.27,0-.08,0-.17,0-.25,0q-.19,0-.26-.08c-.15-.03-.29-.06-.44-.08-1.97-.38-3.78-1.47-4.95-3.11q-.07-.09-.13-.18c-.67-.96-1.15-2.11-1.3-3.28q0-.19-.09-.26c0-.15,0-.29,0-.44,0-.04,0-.09,0-.13,0-.09,0-.19,0-.28,0-.14,0-.29,0-.43,0-.09,0-.18,0-.27,0-.08,0-.17,0-.25q0-.19.08-.26c.03-.15.06-.29.08-.44.38-1.97,1.47-3.78,3.11-4.95.06-.04.12-.09.18-.13C4.42.73,5.57.26,6.74.1,7,.07,7.15,0,7.44,0Z" />
                  <path fill="#FEB005" d="m1.27,11.33h13.45c-.94,1.89-2.51,3.21-4.51,3.88-1.99.59-3.96.37-5.8-.57-1.25-.7-2.67-1.9-3.14-3.3Z" />
                  <path fill="#1D1D1F" d="m12.54,1.99c.87.7,1.82,1.59,2.18,2.68H1.27c.87-1.74,2.33-3.13,4.2-3.78,2.44-.79,5-.47,7.07,1.1Z" />
                </svg>
              </span>
            </template>
            <SettingPanel hide-summary>
              <SettingGroup>
                <SettingRow
                  :label="t('admin.settings.linuxdo.enable')"
                  :hint="t('admin.settings.linuxdo.enableHint')"
                  :on="form.linuxdo_connect_enabled">
                  <template #control>
                    <Toggle v-model="form.linuxdo_connect_enabled" />
                  </template>
                  <template #fields>
                    <template v-if="form.linuxdo_connect_enabled">
                      <SettingGroup>
                        <SettingRow
                          wide-control
                          :label="t('admin.settings.linuxdo.clientId')"
                          :hint="t('admin.settings.linuxdo.clientIdHint')"
                          :on="true"
                          :in-summary="false"
                        >
                          <template #control>
                            <UInput
                              v-model="form.linuxdo_connect_client_id"
                              type="text"
                              :placeholder="
                                t('admin.settings.linuxdo.clientIdPlaceholder')
                              "
                              class="w-full font-mono"
                            />
                          </template>
                        </SettingRow>
                        <SettingRow
                          wide-control
                          :label="t('admin.settings.linuxdo.clientSecret')"
                          :hint="form.linuxdo_connect_client_secret_configured
                            ? t(
                                'admin.settings.linuxdo.clientSecretConfiguredHint',
                              )
                            : t('admin.settings.linuxdo.clientSecretHint')"
                          :on="true"
                          :in-summary="false"
                        >
                          <template #control>
                            <UInput
                              v-model="form.linuxdo_connect_client_secret"
                              type="password"
                              :placeholder="
                                form.linuxdo_connect_client_secret_configured
                                  ? t(
                                      'admin.settings.linuxdo.clientSecretConfiguredPlaceholder',
                                    )
                                  : t('admin.settings.linuxdo.clientSecretPlaceholder')
                              "
                              class="w-full font-mono"
                            />
                          </template>
                        </SettingRow>
                        <SettingRow
                          wide-control
                          :label="t('admin.settings.linuxdo.redirectUrl')"
                          :hint="t('admin.settings.linuxdo.redirectUrlHint')"
                          :on="true"
                          :in-summary="false"
                        >
                          <template #control>
                            <UInput
                              v-model="form.linuxdo_connect_redirect_url"
                              type="url"
                              :placeholder="
                                t('admin.settings.linuxdo.redirectUrlPlaceholder')
                              "
                              class="w-full font-mono"
                            />
                          </template>
                          <template #fields>
                            <div class="flex flex-col gap-2 sm:flex-row sm:items-center sm:gap-3">
                              <UButton
                                @click="setAndCopyLinuxdoRedirectUrl"
                                color="neutral"
                                variant="outline"
                                size="sm"
                                class="w-fit"
                              >
                                {{ t("admin.settings.linuxdo.quickSetCopy") }}
                              </UButton>
                              <code
                                v-if="linuxdoRedirectUrlSuggestion"
                                class="select-all wrap-anywhere rounded-sm bg-elevated px-2 py-1 font-mono text-xs text-toned"
                              >
                                {{ linuxdoRedirectUrlSuggestion }}
                              </code>
                            </div>
                          </template>
                        </SettingRow>
                      </SettingGroup>
                    </template>
                  </template>
                </SettingRow>
              </SettingGroup>
            </SettingPanel>
          </SettingsSection>

          <!-- WeChat Connect OAuth 登录 -->
          <SettingsSection
            id="settings-wechat"
            :title="t('admin.settings.wechatConnect.title')"
            :description="t('admin.settings.wechatConnect.description')"
          >
            <template #actions>
              <span class="inline-flex size-9 items-center justify-center rounded-lg bg-elevated" aria-hidden="true">
                <svg class="size-5" viewBox="0 0 24 24">
                  <path fill="#07C160" d="M9.4 3.6c-4.3 0-7.8 2.9-7.8 6.5 0 2.1 1.2 4 3.1 5.2l-.8 2.4 2.7-1.4c.8.2 1.7.4 2.6.4h.4a5.4 5.4 0 0 1-.2-1.4c0-3.4 3.2-6.1 7.2-6.1h.5c-.8-3.2-3.9-5.6-7.7-5.6Z" />
                  <path fill="#07C160" opacity=".85" d="M15.8 10.1c-3.4 0-6.2 2.2-6.2 5s2.8 5 6.2 5c.7 0 1.4-.1 2.1-.3l2.2 1.1-.6-1.9c1.2-1 1.9-2.3 1.9-3.9 0-2.8-2.8-5-5.6-5Z" />
                </svg>
              </span>
            </template>
            <SettingPanel>
              <SettingGroup>
                <SettingRow
                  :label="t('admin.settings.wechatConnect.enabledLabel')"
                  :hint="t('admin.settings.wechatConnect.enabledHint')"
                  :on="form.wechat_connect_enabled">
                  <template #control>
                    <Toggle v-model="form.wechat_connect_enabled" data-testid="wechat-connect-enabled" />
                  </template>
                </SettingRow>
              </SettingGroup>
              <template v-if="form.wechat_connect_enabled">
                <SettingRow
                  :label="localText('PC 应用', 'PC App')"
                  :hint="localText(
                          '桌面浏览器通过微信开放平台扫码登录。可与公众号或移动应用同时存在。',
                          'Desktop browsers sign in through WeChat Open Platform QR login. This can coexist with Official Account or Mobile App.',
                        )"
                  :on="form.wechat_connect_open_enabled">
                  <template #control>
                    <Toggle
                      :model-value="form.wechat_connect_open_enabled"
                      data-testid="wechat-connect-open-enabled"
                      @update:model-value="handleWeChatOpenEnabledChange"
                    />
                  </template>
                </SettingRow>
                <div v-if="form.wechat_connect_open_enabled" class="grid">
                  <SettingRow
                  wide-control
                    :label="localText('PC AppID', 'PC App ID')"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <UInput
                        v-model="form.wechat_connect_open_app_id"
                        data-testid="wechat-connect-open-app-id"
                        type="text"
                        :placeholder="
                          localText(
                            '微信开放平台 PC 应用 AppID',
                            'WeChat Open Platform PC App ID',
                          )
                        "
                        class="w-full font-mono"
                      />
                    </template>
                  </SettingRow>
                  <SettingRow
                  wide-control
                    :label="localText('PC AppSecret', 'PC App Secret')"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <UInput
                        v-model="form.wechat_connect_open_app_secret"
                        data-testid="wechat-connect-open-app-secret"
                        type="password"
                        :placeholder="
                          form.wechat_connect_open_app_secret_configured
                            ? localText(
                                '密钥已配置，留空以保留当前值。',
                                'Secret configured. Leave empty to keep the current value.',
                              )
                            : localText(
                                '微信开放平台 PC 应用 AppSecret',
                                'WeChat Open Platform PC App Secret',
                              )
                        "
                        class="w-full font-mono"
                      />
                    </template>
                  </SettingRow>
                </div>
                <SettingRow
                  :label="localText('公众号', 'Official Account')"
                  :hint="localText(
                          '仅在微信内浏览器可用；非微信环境下会显示不可用。',
                          'Only available inside the WeChat browser. It is shown as unavailable outside WeChat.',
                        )"
                  :on="form.wechat_connect_mp_enabled">
                  <template #control>
                    <Toggle
                      :model-value="form.wechat_connect_mp_enabled"
                      data-testid="wechat-connect-mp-enabled"
                      @update:model-value="handleWeChatMPEnabledChange"
                    />
                  </template>
                </SettingRow>
                <div v-if="form.wechat_connect_mp_enabled" class="grid">
                  <SettingRow
                  wide-control
                    :label="localText('公众号 AppID', 'Official Account App ID')"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <UInput
                        v-model="form.wechat_connect_mp_app_id"
                        data-testid="wechat-connect-mp-app-id"
                        type="text"
                        :placeholder="
                          localText(
                            '公众号 AppID',
                            'Official Account App ID',
                          )
                        "
                        class="w-full font-mono"
                      />
                    </template>
                  </SettingRow>
                  <SettingRow
                  wide-control
                    :label="localText(
                          '公众号 AppSecret',
                          'Official Account App Secret',
                        )"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <UInput
                        v-model="form.wechat_connect_mp_app_secret"
                        data-testid="wechat-connect-mp-app-secret"
                        type="password"
                        :placeholder="
                          form.wechat_connect_mp_app_secret_configured
                            ? localText(
                                '密钥已配置，留空以保留当前值。',
                                'Secret configured. Leave empty to keep the current value.',
                              )
                            : localText(
                                '公众号 AppSecret',
                                'Official Account App Secret',
                              )
                        "
                        class="w-full font-mono"
                      />
                    </template>
                  </SettingRow>
                </div>
                <SettingRow
                  :label="localText('移动应用', 'Mobile App')"
                  :hint="localText(
                          '原生移动端通过微信 SDK 唤起授权，网页端不会直接发起该流程。',
                          'Native mobile clients start authorization through the WeChat SDK. The web UI does not launch this flow directly.',
                        )"
                  :on="form.wechat_connect_mobile_enabled">
                  <template #control>
                    <Toggle
                      :model-value="form.wechat_connect_mobile_enabled"
                      data-testid="wechat-connect-mobile-enabled"
                      @update:model-value="handleWeChatMobileEnabledChange"
                    />
                  </template>
                </SettingRow>
                <div v-if="form.wechat_connect_mobile_enabled" class="grid">
                  <SettingRow
                  wide-control
                    :label="localText('移动应用 AppID', 'Mobile App ID')"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <UInput
                        v-model="form.wechat_connect_mobile_app_id"
                        data-testid="wechat-connect-mobile-app-id"
                        type="text"
                        :placeholder="
                          localText(
                            '移动应用 AppID',
                            'Mobile App ID',
                          )
                        "
                        class="w-full font-mono"
                      />
                    </template>
                  </SettingRow>
                  <SettingRow
                  wide-control
                    :label="localText('移动应用 AppSecret', 'Mobile App Secret')"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <UInput
                        v-model="form.wechat_connect_mobile_app_secret"
                        data-testid="wechat-connect-mobile-app-secret"
                        type="password"
                        :placeholder="
                          form.wechat_connect_mobile_app_secret_configured
                            ? localText(
                                '密钥已配置，留空以保留当前值。',
                                'Secret configured. Leave empty to keep the current value.',
                              )
                            : localText(
                                '移动应用 AppSecret',
                                'Mobile App Secret',
                              )
                        "
                        class="w-full font-mono"
                      />
                    </template>
                  </SettingRow>
                </div>
                <UAlert
                  v-if="
                    form.wechat_connect_open_enabled &&
                    (form.wechat_connect_mp_enabled ||
                      form.wechat_connect_mobile_enabled)
                  "
                  color="warning"
                  variant="subtle"
                  icon="i-lucide-triangle-alert"
                >
                  <template #description>

                  </template>
                </UAlert>
                <div class="grid">
                  <SettingRow
                    :label="localText(
                          '浏览器回调地址',
                          'Browser Redirect URL',
                        )"
                    :hint="localText(
                          '用于 PC 应用和公众号的网页回调。移动应用走原生 SDK 时不直接使用这个浏览器回调。',
                          'Used by PC App and Official Account browser callbacks. Native mobile SDK flows do not start from this browser callback directly.',
                        )"
                    :on="true"
                    :in-summary="false"
                    persistent-summary
                    :summary="form.wechat_connect_redirect_url == null ? '' : String(form.wechat_connect_redirect_url)">
                    <template #fields>
                      <UInput
                        data-testid="wechat-connect-redirect-url"
                        v-model="form.wechat_connect_redirect_url"
                        type="url"
                        :placeholder="t('admin.settings.wechatConnect.redirectUrlPlaceholder')"
                        class="w-full font-mono"
                      />
                      <div class="mt-2 flex flex-col gap-2 sm:flex-row sm:items-center sm:gap-3">
                        <UButton
                          @click="setAndCopyWeChatRedirectUrl"
                          color="neutral"
                          variant="outline"
                          size="sm"
                          class="w-fit"
                        >
                          {{ t("admin.settings.wechatConnect.generateAndCopy") }}
                        </UButton>
                        <code
                          v-if="wechatRedirectUrlSuggestion"
                          class="select-all wrap-anywhere rounded-sm bg-elevated px-2 py-1 font-mono text-xs text-toned"
                        >
                          {{ wechatRedirectUrlSuggestion }}
                        </code>
                      </div>
                    </template>
                  </SettingRow>
                </div>
                <SettingRow
                  wide-control
                  :label="t('admin.settings.wechatConnect.frontendRedirectUrlLabel')"
                  :hint="t('admin.settings.wechatConnect.frontendRedirectUrlHint')"
                  :on="true"
                  :in-summary="false">
                  <template #control>
                    <UInput
                      data-testid="wechat-connect-frontend-redirect-url"
                      v-model="form.wechat_connect_frontend_redirect_url"
                      type="text"
                      :placeholder="t('admin.settings.wechatConnect.frontendRedirectUrlPlaceholder')"
                      class="w-full font-mono"
                    />
                  </template>
                </SettingRow>
              </template>
            </SettingPanel>
          </SettingsSection>

          <!-- DingTalk Connect OAuth 登录 -->
          <SettingsSection
            id="settings-dingtalk"
            :title="t('admin.settings.dingtalk.title')"
            :description="t('admin.settings.dingtalk.description')"
          >
            <template #actions>
              <span class="inline-flex size-9 items-center justify-center rounded-lg bg-elevated" aria-hidden="true">
                <svg class="size-5" viewBox="0 0 24 24">
                  <rect width="24" height="24" rx="6" fill="#1677FF" />
                  <path fill="#FFFFFF" d="M7.4 6.2h5a4.2 4.2 0 0 1 0 8.4h-2.2v3.2H7.4V6.2Zm2.8 2.4v3.6h2a1.8 1.8 0 0 0 0-3.6h-2Z" />
                </svg>
              </span>
            </template>
            <SettingPanel>
              <SettingGroup>
                <SettingRow
                  :label="t('admin.settings.dingtalk.enable')"
                  :hint="t('admin.settings.dingtalk.enableHint')"
                  :on="form.dingtalk_connect_enabled">
                  <template #control>
                    <Toggle v-model="form.dingtalk_connect_enabled" />
                  </template>
                </SettingRow>
              </SettingGroup>
              <template v-if="form.dingtalk_connect_enabled">
                <div class="grid grid-cols-1 gap-6">
                  <SettingRow
                  wide-control
                    :label="t('admin.settings.dingtalk.clientId')"
                    :hint="t('admin.settings.dingtalk.clientIdHint')"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <UInput
                        v-model="form.dingtalk_connect_client_id"
                        type="text"
                        :placeholder="
                          t('admin.settings.dingtalk.clientIdPlaceholder')
                        "
                        class="w-full font-mono"
                      />
                    </template>
                  </SettingRow>

                  <SettingRow
                  wide-control
                    :label="t('admin.settings.dingtalk.clientSecret')"
                    :hint="form.dingtalk_connect_client_secret_configured
                          ? t(
                              'admin.settings.dingtalk.clientSecretConfiguredHint',
                            )
                          : t('admin.settings.dingtalk.clientSecretHint')"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <UInput
                        v-model="form.dingtalk_connect_client_secret"
                        type="password"
                        :placeholder="
                          form.dingtalk_connect_client_secret_configured
                            ? t(
                                'admin.settings.dingtalk.clientSecretConfiguredPlaceholder',
                              )
                            : t('admin.settings.dingtalk.clientSecretPlaceholder')
                        "
                        class="w-full font-mono"
                      />
                    </template>
                  </SettingRow>

                  <SettingRow
                  wide-control
                    :label="t('admin.settings.dingtalk.redirectUrl')"
                    :hint="t('admin.settings.dingtalk.redirectUrlHint')"
                    :on="true"
                    :in-summary="false">
                    <template #control>
                      <UInput
                        v-model="form.dingtalk_connect_redirect_url"
                        type="url"
                        :placeholder="
                          t('admin.settings.dingtalk.redirectUrlPlaceholder')
                        "
                        class="w-full font-mono"
                      />
                    </template>
                  </SettingRow>

                  <!-- Corp Restriction Policy -->
                  <SettingRow
                    :label="t('admin.settings.dingtalk.corpPolicy.label')"
                    :hint="t('admin.settings.dingtalk.corpPolicy.hint')"
                    :on="true"
                    :in-summary="false"
                    persistent-summary
                    :summary="form.dingtalk_connect_corp_restriction_policy == null ? '' : String(form.dingtalk_connect_corp_restriction_policy)">
                    <template #fields>
                      <URadioGroup
                        v-model="form.dingtalk_connect_corp_restriction_policy"
                        :items="[{ value: 'none', label: t('admin.settings.dingtalk.corpPolicy.none') }, { value: 'internal_only', label: t('admin.settings.dingtalk.corpPolicy.internalOnly') }]"
                      />
                    </template>
                  </SettingRow>

                  <!-- bypass_registration toggle（仅 internal_only 模式下可见可用） -->
                  <SettingRow
                    v-if="form.dingtalk_connect_corp_restriction_policy === 'internal_only'"
                    :label="t('admin.settings.dingtalk.bypassRegistration')"
                    :hint="t('admin.settings.dingtalk.bypassRegistrationHint')"
                    :on="form.dingtalk_connect_bypass_registration">
                    <template #control>
                      <Toggle v-model="form.dingtalk_connect_bypass_registration" />
                    </template>
                  </SettingRow>

                  <!-- 身份同步开关（仅 internal_only 模式下可见） -->
                  <div
                    v-if="form.dingtalk_connect_corp_restriction_policy === 'internal_only'"
                    class="pt-4 border-t border-default space-y-2"
                  >
                    <SettingRow
                      :label="t('admin.settings.dingtalk.syncDisplayName')"
                      :hint="t('admin.settings.dingtalk.syncDisplayNameHint')"
                      :on="form.dingtalk_connect_sync_display_name">
                      <template #control>
                        <Toggle v-model="form.dingtalk_connect_sync_display_name" />
                      </template>
                    </SettingRow>
                    <div v-if="form.dingtalk_connect_sync_display_name" class="space-y-2">
                      <SettingRow
                        :label="t('admin.settings.dingtalk.syncDisplayNameTarget')"
                        :on="true"
                        :in-summary="false">
                        <template #control>
                          <UInput
                            v-model="form.dingtalk_connect_sync_display_name_attr_key"
                            type="text"
                            placeholder="dingtalk_name"
                            class="flex-1 max-w-xs"
                          />
                        </template>
                      </SettingRow>
                      <SettingRow
                        :label="t('admin.settings.dingtalk.syncAttrDisplayName')"
                        :on="true"
                        :in-summary="false">
                        <template #control>
                          <UInput
                            v-model="form.dingtalk_connect_sync_display_name_attr_name"
                            type="text"
                            :placeholder="localText('钉钉姓名', 'DingTalk Name')"
                            class="flex-1 max-w-xs"
                          />
                        </template>
                      </SettingRow>
                    </div>
                    <p v-if="form.dingtalk_connect_sync_display_name" class="text-xs text-dimmed">
                      {{ t("admin.settings.dingtalk.syncDisplayNameTargetHint") }}
                    </p>
                  </div>
                  <div
                    v-if="form.dingtalk_connect_corp_restriction_policy === 'internal_only'"
                    class="pt-4 border-t border-default space-y-2"
                  >
                    <SettingRow
                      :label="t('admin.settings.dingtalk.syncCorpEmail')"
                      :hint="t('admin.settings.dingtalk.syncCorpEmailHint')"
                      :on="form.dingtalk_connect_sync_corp_email">
                      <template #control>
                        <Toggle v-model="form.dingtalk_connect_sync_corp_email" />
                      </template>
                      <template #status>
                        <p class="text-xs text-warning mt-2">
                          {{ t("admin.settings.dingtalk.syncCorpEmailPermissionHint") }}
                        </p>
                      </template>
                    </SettingRow>
                    <div v-if="form.dingtalk_connect_sync_corp_email" class="space-y-2">
                      <SettingRow
                        :label="t('admin.settings.dingtalk.syncCorpEmailTarget')"
                        :on="true"
                        :in-summary="false">
                        <template #control>
                          <UInput
                            v-model="form.dingtalk_connect_sync_corp_email_attr_key"
                            type="text"
                            placeholder="dingtalk_email"
                            class="flex-1 max-w-xs"
                          />
                        </template>
                      </SettingRow>
                      <SettingRow
                        :label="t('admin.settings.dingtalk.syncAttrDisplayName')"
                        :on="true"
                        :in-summary="false">
                        <template #control>
                          <UInput
                            v-model="form.dingtalk_connect_sync_corp_email_attr_name"
                            type="text"
                            :placeholder="localText('钉钉企业邮箱', 'DingTalk Corporate Email')"
                            class="flex-1 max-w-xs"
                          />
                        </template>
                      </SettingRow>
                    </div>
                    <p v-if="form.dingtalk_connect_sync_corp_email" class="text-xs text-dimmed">
                      {{ t("admin.settings.dingtalk.syncCorpEmailTargetHint") }}
                    </p>
                  </div>
                  <div
                    v-if="form.dingtalk_connect_corp_restriction_policy === 'internal_only'"
                    class="pt-4 border-t border-default space-y-2"
                  >
                    <SettingRow
                      :label="t('admin.settings.dingtalk.syncDept')"
                      :hint="t('admin.settings.dingtalk.syncDeptHint')"
                      :on="form.dingtalk_connect_sync_dept">
                      <template #control>
                        <Toggle v-model="form.dingtalk_connect_sync_dept" />
                      </template>
                      <template #status>
                        <p class="text-xs text-warning mt-2">
                          {{ t("admin.settings.dingtalk.syncDeptPermissionHint") }}
                        </p>
                      </template>
                    </SettingRow>
                    <div v-if="form.dingtalk_connect_sync_dept" class="space-y-2">
                      <SettingRow
                        :label="t('admin.settings.dingtalk.syncDeptTarget')"
                        :on="true"
                        :in-summary="false">
                        <template #control>
                          <UInput
                            v-model="form.dingtalk_connect_sync_dept_attr_key"
                            type="text"
                            placeholder="dingtalk_department"
                            class="flex-1 max-w-xs"
                          />
                        </template>
                      </SettingRow>
                      <SettingRow
                        :label="t('admin.settings.dingtalk.syncAttrDisplayName')"
                        :on="true"
                        :in-summary="false">
                        <template #control>
                          <UInput
                            v-model="form.dingtalk_connect_sync_dept_attr_name"
                            type="text"
                            :placeholder="localText('钉钉部门', 'DingTalk Department')"
                            class="flex-1 max-w-xs"
                          />
                        </template>
                      </SettingRow>
                    </div>
                    <p v-if="form.dingtalk_connect_sync_dept" class="text-xs text-dimmed">
                      {{ t("admin.settings.dingtalk.syncDeptTargetHint") }}
                    </p>
                  </div>
                </div>
              </template>
            </SettingPanel>
          </SettingsSection>

          <!-- Generic OIDC OAuth 登录 -->
          <SettingsSection id="settings-oidc" :title="t('admin.settings.oidc.title')" :description="t('admin.settings.oidc.description')">
            <template #actions>
              <span class="inline-flex size-9 items-center justify-center rounded-lg bg-elevated" aria-hidden="true">
                <UIcon name="i-lucide-fingerprint" class="size-5 text-muted" />
              </span>
            </template>
            <SettingPanel>
              <SettingGroup>
                <SettingRow
                  :label="t('admin.settings.oidc.enable')"
                  :hint="t('admin.settings.oidc.enableHint')"
                  :on="form.oidc_connect_enabled">
                  <template #control>
                    <Toggle v-model="form.oidc_connect_enabled" />
                  </template>
                </SettingRow>
                <template v-if="form.oidc_connect_enabled">
                  <div class="grid grid-cols-1 gap-6 lg:grid-cols-3">
                    <SettingRow
                  wide-control
                      :label="t('admin.settings.oidc.providerName')"
                      :on="true"
                      :in-summary="false">
                      <template #control>
                        <UInput
                          v-model="form.oidc_connect_provider_name"
                          type="text"
                          :placeholder="
                            t('admin.settings.oidc.providerNamePlaceholder')
                          "
                          class="w-full"
                        />
                      </template>
                    </SettingRow>

                    <SettingRow
                  wide-control
                      :label="t('admin.settings.oidc.clientId')"
                      :on="true"
                      :in-summary="false">
                      <template #control>
                        <UInput
                          v-model="form.oidc_connect_client_id"
                          type="text"
                          :placeholder="
                            t('admin.settings.oidc.clientIdPlaceholder')
                          "
                          class="w-full font-mono"
                        />
                      </template>
                    </SettingRow>

                    <SettingRow
                  wide-control
                      :label="t('admin.settings.oidc.clientSecret')"
                      :hint="form.oidc_connect_client_secret_configured
                            ? t('admin.settings.oidc.clientSecretConfiguredHint')
                            : t('admin.settings.oidc.clientSecretHint')"
                      :on="true"
                      :in-summary="false">
                      <template #control>
                        <UInput
                          v-model="form.oidc_connect_client_secret"
                          type="password"
                          :placeholder="
                            form.oidc_connect_client_secret_configured
                              ? t(
                                  'admin.settings.oidc.clientSecretConfiguredPlaceholder',
                                )
                              : t('admin.settings.oidc.clientSecretPlaceholder')
                          "
                          class="w-full font-mono"
                        />
                      </template>
                    </SettingRow>
                  </div>
                  <div class="grid">
                    <SettingRow
                  wide-control
                      :label="t('admin.settings.oidc.issuerUrl')"
                      :on="true"
                      :in-summary="false">
                      <template #control>
                        <UInput
                          v-model="form.oidc_connect_issuer_url"
                          type="url"
                          :placeholder="
                            t('admin.settings.oidc.issuerUrlPlaceholder')
                          "
                          class="w-full font-mono"
                        />
                      </template>
                    </SettingRow>

                    <SettingRow
                  wide-control
                      :label="t('admin.settings.oidc.discoveryUrl')"
                      :on="true"
                      :in-summary="false">
                      <template #control>
                        <UInput
                          v-model="form.oidc_connect_discovery_url"
                          type="url"
                          :placeholder="
                            t('admin.settings.oidc.discoveryUrlPlaceholder')
                          "
                          class="w-full font-mono"
                        />
                      </template>
                    </SettingRow>

                    <SettingRow
                  wide-control
                      :label="t('admin.settings.oidc.authorizeUrl')"
                      :on="true"
                      :in-summary="false">
                      <template #control>
                        <UInput
                          v-model="form.oidc_connect_authorize_url"
                          type="url"
                          :placeholder="
                            t('admin.settings.oidc.authorizeUrlPlaceholder')
                          "
                          class="w-full font-mono"
                        />
                      </template>
                    </SettingRow>

                    <SettingRow
                  wide-control
                      :label="t('admin.settings.oidc.tokenUrl')"
                      :on="true"
                      :in-summary="false">
                      <template #control>
                        <UInput
                          v-model="form.oidc_connect_token_url"
                          type="url"
                          :placeholder="
                            t('admin.settings.oidc.tokenUrlPlaceholder')
                          "
                          class="w-full font-mono"
                        />
                      </template>
                    </SettingRow>

                    <SettingRow
                  wide-control
                      :label="t('admin.settings.oidc.userinfoUrl')"
                      :on="true"
                      :in-summary="false">
                      <template #control>
                        <UInput
                          v-model="form.oidc_connect_userinfo_url"
                          type="url"
                          :placeholder="
                            t('admin.settings.oidc.userinfoUrlPlaceholder')
                          "
                          class="w-full font-mono"
                        />
                      </template>
                    </SettingRow>

                    <SettingRow
                  wide-control
                      :label="t('admin.settings.oidc.jwksUrl')"
                      :on="true"
                      :in-summary="false">
                      <template #control>
                        <UInput
                          v-model="form.oidc_connect_jwks_url"
                          type="url"
                          :placeholder="t('admin.settings.oidc.jwksUrlPlaceholder')"
                          class="w-full font-mono"
                        />
                      </template>
                    </SettingRow>
                  </div>
                  <div class="grid">
                    <SettingRow
                  wide-control
                      :label="t('admin.settings.oidc.scopes')"
                      :hint="t('admin.settings.oidc.scopesHint')"
                      :on="true"
                      :in-summary="false">
                      <template #control>
                        <UInput
                          v-model="form.oidc_connect_scopes"
                          type="text"
                          :placeholder="t('admin.settings.oidc.scopesPlaceholder')"
                          class="w-full font-mono"
                        />
                      </template>
                    </SettingRow>

                    <SettingRow
                      :label="t('admin.settings.oidc.redirectUrl')"
                      :hint="t('admin.settings.oidc.redirectUrlHint')"
                      :on="true"
                      :in-summary="false"
                      persistent-summary
                      :summary="form.oidc_connect_redirect_url == null ? '' : String(form.oidc_connect_redirect_url)">
                      <template #fields>
                        <UInput
                          v-model="form.oidc_connect_redirect_url"
                          type="url"
                          :placeholder="
                            t('admin.settings.oidc.redirectUrlPlaceholder')
                          "
                          class="w-full font-mono"
                        />
                        <div class="mt-2 flex flex-col gap-2 sm:flex-row sm:items-center sm:gap-3">
                          <UButton
                            @click="setAndCopyOIDCRedirectUrl"
                            color="neutral"
                            variant="outline"
                            size="sm"
                            class="w-fit"
                          >
                            {{ t("admin.settings.oidc.quickSetCopy") }}
                          </UButton>
                          <code
                            v-if="oidcRedirectUrlSuggestion"
                            class="select-all wrap-anywhere rounded-sm bg-elevated px-2 py-1 font-mono text-xs text-toned"
                          >
                            {{ oidcRedirectUrlSuggestion }}
                          </code>
                        </div>
                      </template>
                    </SettingRow>

                    <SettingRow
                  wide-control
                      :label="t('admin.settings.oidc.frontendRedirectUrl')"
                      :hint="t('admin.settings.oidc.frontendRedirectUrlHint')"
                      :on="true"
                      :in-summary="false">
                      <template #control>
                        <UInput
                          v-model="form.oidc_connect_frontend_redirect_url"
                          type="text"
                          :placeholder="
                            t('admin.settings.oidc.frontendRedirectUrlPlaceholder')
                          "
                          class="w-full font-mono"
                        />
                      </template>
                    </SettingRow>
                  </div>
                  <div class="grid grid-cols-1 gap-6 lg:grid-cols-3">
                    <SettingRow
                      :label="t('admin.settings.oidc.tokenAuthMethod')"
                      :on="true"
                      :in-summary="false">
                      <template #control>
                        <Select
                          v-model="form.oidc_connect_token_auth_method"
                          :options="[{ value: 'client_secret_post', label: 'client_secret_post' }, { value: 'client_secret_basic', label: 'client_secret_basic' }, { value: 'none', label: 'none' }]"
                          class="w-64 font-mono"
                        />
                      </template>
                    </SettingRow>

                    <SettingRow
                      :label="t('admin.settings.oidc.clockSkewSeconds')"
                      :on="true"
                      :in-summary="false">
                      <template #control>
                        <UInput
                          v-model.number="form.oidc_connect_clock_skew_seconds"
                          type="number"
                          min="0"
                          max="600"
                          class="w-full"
                        />
                      </template>
                    </SettingRow>

                    <SettingRow
                  wide-control
                      :label="t('admin.settings.oidc.allowedSigningAlgs')"
                      :on="true"
                      :in-summary="false">
                      <template #control>
                        <UInput
                          v-model="form.oidc_connect_allowed_signing_algs"
                          type="text"
                          :placeholder="
                            t('admin.settings.oidc.allowedSigningAlgsPlaceholder')
                          "
                          class="w-full font-mono"
                        />
                      </template>
                    </SettingRow>
                  </div>
                  <div class="grid grid-cols-1 gap-6 lg:grid-cols-3">
                    <SettingRow
                      :label="t('admin.settings.oidc.usePkce')"
                      :on="form.oidc_connect_use_pkce">
                      <template #control>
                        <Toggle v-model="form.oidc_connect_use_pkce" data-testid="oidc-connect-use-pkce" />
                      </template>
                    </SettingRow>

                    <SettingRow
                      :label="t('admin.settings.oidc.validateIdToken')"
                      :on="form.oidc_connect_validate_id_token">
                      <template #control>
                        <Toggle v-model="form.oidc_connect_validate_id_token" data-testid="oidc-connect-validate-id-token" />
                      </template>
                    </SettingRow>

                    <SettingRow
                      :label="t('admin.settings.oidc.requireEmailVerified')"
                      :on="form.oidc_connect_require_email_verified">
                      <template #control>
                        <Toggle v-model="form.oidc_connect_require_email_verified" />
                      </template>
                    </SettingRow>
                  </div>
                  <div class="grid grid-cols-1 gap-6 lg:grid-cols-3">
                    <SettingRow
                  wide-control
                      :label="t('admin.settings.oidc.userinfoEmailPath')"
                      :on="true"
                      :in-summary="false">
                      <template #control>
                        <UInput
                          v-model="form.oidc_connect_userinfo_email_path"
                          type="text"
                          :placeholder="
                            t('admin.settings.oidc.userinfoEmailPathPlaceholder')
                          "
                          class="w-full font-mono"
                        />
                      </template>
                    </SettingRow>

                    <SettingRow
                  wide-control
                      :label="t('admin.settings.oidc.userinfoIdPath')"
                      :on="true"
                      :in-summary="false">
                      <template #control>
                        <UInput
                          v-model="form.oidc_connect_userinfo_id_path"
                          type="text"
                          :placeholder="
                            t('admin.settings.oidc.userinfoIdPathPlaceholder')
                          "
                          class="w-full font-mono"
                        />
                      </template>
                    </SettingRow>

                    <SettingRow
                  wide-control
                      :label="t('admin.settings.oidc.userinfoUsernamePath')"
                      :on="true"
                      :in-summary="false">
                      <template #control>
                        <UInput
                          v-model="form.oidc_connect_userinfo_username_path"
                          type="text"
                          :placeholder="
                            t('admin.settings.oidc.userinfoUsernamePathPlaceholder')
                          "
                          class="w-full font-mono"
                        />
                      </template>
                    </SettingRow>
                  </div>
                </template>
              </SettingGroup>
            </SettingPanel>
          </SettingsSection>
          </AdvancedEngineeringPanel>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from "vue-i18n";
import AdminAccessKeysSettings from "@/components/admin/settings/AdminAccessKeysSettings.vue";
import AdvancedEngineeringPanel from "@/views/admin/settings/AdvancedEngineeringPanel.vue";
import GatewayIPNoticeSettings from "@/views/admin/settings/GatewayIPNoticeSettings.vue";
import GitHubMark from "@/components/auth/GitHubMark.vue";
import GoogleMark from "@/components/auth/GoogleMark.vue";
import KeyRotationRiskAckSettings from "@/views/admin/settings/KeyRotationRiskAckSettings.vue";
import RegistrationEmailBlacklistEditor from "@/components/admin/settings/RegistrationEmailBlacklistEditor.vue";
import Select from "@/components/common/Select.vue";
import SettingGroup from "@/components/common/SettingGroup.vue";
import SettingPanel from "@/components/common/SettingPanel.vue";
import SettingRow from "@/components/common/SettingRow.vue";
import SettingsSection from "@/views/admin/settings/SettingsSection.vue";
import Toggle from "@/components/common/Toggle.vue";
import { useSettingsContext } from "./settingsContext";

const { t } = useI18n();
const {
  adminApiKeyExists,
  adminApiKeyLoading,
  adminApiKeyMasked,
  adminApiKeyOperating,
  adminAuthProbeForm,
  adminAuthProbeLoading,
  adminAuthProbeSaving,
  captchaMasterEnabled,
  captchaProviderSelection,
  commitForwardedClientIpHeaderDraft,
  commitRegistrationEmailSuffixWhitelistDraft,
  copyNewKey,
  deleteAdminApiKey,
  form,
  forwardedClientIpHeaderDraft,
  githubOAuthRedirectUrlSuggestion,
  googleOAuthRedirectUrlSuggestion,
  handleForwardedClientIpHeaderKeydown,
  handleForwardedClientIpHeaderPaste,
  handleRegistrationEmailSuffixWhitelistDraftInput,
  handleRegistrationEmailSuffixWhitelistDraftKeydown,
  handleRegistrationEmailSuffixWhitelistPaste,
  handleWeChatMPEnabledChange,
  handleWeChatMobileEnabledChange,
  handleWeChatOpenEnabledChange,
  isZhLocale,
  linuxdoRedirectUrlSuggestion,
  loadPanelRateLimitSettings,
  localText,
  newAdminApiKey,
  oidcRedirectUrlSuggestion,
  panelRateLimitForm,
  panelRateLimitLoadError,
  panelRateLimitLoaded,
  panelRateLimitLoading,
  panelRateLimitSaving,
  registrationEmailSuffixWhitelistDraft,
  registrationEmailSuffixWhitelistTags,
  removeForwardedClientIpHeader,
  removeRegistrationEmailSuffixWhitelistTag,
  saveAdminAuthProbeSettings,
  savePanelRateLimitSettings,
  securityAdvancedEngineeringOpen,
  selectCaptchaProvider,
  setAndCopyEmailOAuthRedirectUrl,
  setAndCopyLinuxdoRedirectUrl,
  setAndCopyOIDCRedirectUrl,
  setAndCopyWeChatRedirectUrl,
  tencentCaptchaLinks,
  wechatRedirectUrlSuggestion,
} = useSettingsContext();
</script>
