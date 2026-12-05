<template>
  <section class="space-y-5" data-testid="subsite-panel-security">
    <div v-if="securityLoading && !securityConfig" class="grid grid-cols-1 gap-4">
      <div v-for="n in 3" :key="n" class="surface-card space-y-3 p-5">
        <Skeleton variant="text" width="36%" height="18px" />
        <Skeleton variant="text" width="80%" height="14px" />
        <Skeleton variant="text" width="100%" height="40px" />
      </div>
    </div>

    <template v-else-if="securityConfig">
      <UAlert
        v-if="securityConfig.admin_reset_reason"
        color="warning"
        variant="subtle"
        icon="i-lucide-shield-alert"
        :title="t('subsiteAdmin.security.adminResetBanner', { reason: securityConfig.admin_reset_reason })"
        data-testid="security-admin-reset-banner"
      />

      <!-- 1. Captcha Isolation -->
      <form class="surface-card space-y-4 p-4 sm:p-5" data-testid="security-captcha-card" @submit.prevent="handleSaveSecurityCaptcha">
        <div class="flex flex-wrap items-start justify-between gap-3">
          <div class="space-y-1">
            <h2 class="text-base font-semibold text-highlighted">{{ t('subsiteAdmin.security.captcha.title') }}</h2>
            <p class="text-xs text-muted">{{ t('subsiteAdmin.security.captcha.description') }}</p>
          </div>
          <UBadge
            :color="securityConfig.admin_disabled_captcha ? 'error' : captchaForm.captcha_provider === 'disabled' ? 'neutral' : 'success'"
            variant="subtle"
            size="sm"
          >
            {{ t(`subsiteAdmin.security.captcha.providers.${captchaForm.captcha_provider}`) }}
          </UBadge>
        </div>

        <UAlert
          v-if="securityConfig.admin_disabled_captcha"
          color="error"
          variant="subtle"
          icon="i-lucide-shield-off"
          :title="t('subsiteAdmin.security.captcha.adminDisabledBanner')"
          data-testid="security-captcha-admin-disabled"
        />

        <UFormField :label="t('subsiteAdmin.security.captcha.providerLabel')">
          <Select
            v-model="captchaForm.captcha_provider"
            :options="captchaProviderOptions"
            :searchable="false"
            :disabled="Boolean(securityConfig.admin_disabled_captcha)"
            data-testid="security-captcha-provider-select"
          />
        </UFormField>

        <div v-if="captchaForm.captcha_provider === 'turnstile'" class="grid grid-cols-1 gap-4 sm:grid-cols-2">
          <UFormField :label="t('subsiteAdmin.security.captcha.turnstileSiteKey')" required>
            <UInput
              v-model.trim="captchaForm.turnstile_site_key"
              class="w-full"
              :disabled="Boolean(securityConfig.admin_disabled_captcha)"
              placeholder="0x4AAAAAAA..."
              data-testid="security-turnstile-site-key"
            />
          </UFormField>
          <UFormField>
            <template #label>
              <div class="flex items-center gap-2">
                <span>{{ t('subsiteAdmin.security.captcha.turnstileSecretKey') }}</span>
                <UBadge
                  :color="securityConfig.turnstile_secret_key_configured ? 'success' : 'neutral'"
                  variant="subtle"
                  size="xs"
                  data-testid="security-turnstile-secret-badge"
                >
                  {{ securityConfig.turnstile_secret_key_configured ? t('subsiteAdmin.security.configuredBadge') : t('subsiteAdmin.security.notConfiguredBadge') }}
                </UBadge>
              </div>
            </template>
            <UInput
              v-model="captchaForm.turnstile_secret_key"
              type="password"
              autocomplete="new-password"
              class="w-full"
              :disabled="Boolean(securityConfig.admin_disabled_captcha)"
              :placeholder="securityConfig.turnstile_secret_key_configured ? t('subsiteAdmin.security.secretPlaceholder') : t('subsiteAdmin.security.secretEmptyPlaceholder')"
              data-testid="security-turnstile-secret-key"
            />
          </UFormField>
        </div>

        <div v-else-if="captchaForm.captcha_provider === 'tencent'" class="grid grid-cols-1 gap-4 sm:grid-cols-2">
          <UFormField :label="t('subsiteAdmin.security.captcha.tencentAppId')" required>
            <UInput
              v-model.trim="captchaForm.tencent_app_id"
              class="w-full"
              :disabled="Boolean(securityConfig.admin_disabled_captcha)"
              data-testid="security-tencent-app-id"
            />
          </UFormField>
          <UFormField :label="t('subsiteAdmin.security.captcha.tencentRegion')">
            <Select
              v-model="captchaForm.tencent_region"
              :options="tencentRegionOptions"
              :searchable="false"
              :disabled="Boolean(securityConfig.admin_disabled_captcha)"
              data-testid="security-tencent-region-select"
            />
          </UFormField>
          <UFormField>
            <template #label>
              <div class="flex items-center gap-2">
                <span>{{ t('subsiteAdmin.security.captcha.tencentAppSecretKey') }}</span>
                <UBadge
                  :color="securityConfig.tencent_app_secret_key_configured ? 'success' : 'neutral'"
                  variant="subtle"
                  size="xs"
                >
                  {{ securityConfig.tencent_app_secret_key_configured ? t('subsiteAdmin.security.configuredBadge') : t('subsiteAdmin.security.notConfiguredBadge') }}
                </UBadge>
              </div>
            </template>
            <UInput
              v-model="captchaForm.tencent_app_secret_key"
              type="password"
              autocomplete="new-password"
              class="w-full"
              :disabled="Boolean(securityConfig.admin_disabled_captcha)"
              :placeholder="securityConfig.tencent_app_secret_key_configured ? t('subsiteAdmin.security.secretPlaceholder') : t('subsiteAdmin.security.secretEmptyPlaceholder')"
              data-testid="security-tencent-app-secret"
            />
          </UFormField>
          <UFormField>
            <template #label>
              <div class="flex items-center gap-2">
                <span>{{ t('subsiteAdmin.security.captcha.tencentCloudSecretId') }}</span>
                <UBadge
                  :color="securityConfig.tencent_cloud_secret_id_configured ? 'success' : 'neutral'"
                  variant="subtle"
                  size="xs"
                >
                  {{ securityConfig.tencent_cloud_secret_id_configured ? t('subsiteAdmin.security.configuredBadge') : t('subsiteAdmin.security.notConfiguredBadge') }}
                </UBadge>
              </div>
            </template>
            <UInput
              v-model="captchaForm.tencent_cloud_secret_id"
              type="password"
              autocomplete="new-password"
              class="w-full"
              :disabled="Boolean(securityConfig.admin_disabled_captcha)"
              :placeholder="securityConfig.tencent_cloud_secret_id_configured ? t('subsiteAdmin.security.secretPlaceholder') : t('subsiteAdmin.security.secretEmptyPlaceholder')"
              data-testid="security-tencent-cloud-id"
            />
          </UFormField>
          <UFormField class="sm:col-span-2">
            <template #label>
              <div class="flex items-center gap-2">
                <span>{{ t('subsiteAdmin.security.captcha.tencentCloudSecretKey') }}</span>
                <UBadge
                  :color="securityConfig.tencent_cloud_secret_key_configured ? 'success' : 'neutral'"
                  variant="subtle"
                  size="xs"
                >
                  {{ securityConfig.tencent_cloud_secret_key_configured ? t('subsiteAdmin.security.configuredBadge') : t('subsiteAdmin.security.notConfiguredBadge') }}
                </UBadge>
              </div>
            </template>
            <UInput
              v-model="captchaForm.tencent_cloud_secret_key"
              type="password"
              autocomplete="new-password"
              class="w-full"
              :disabled="Boolean(securityConfig.admin_disabled_captcha)"
              :placeholder="securityConfig.tencent_cloud_secret_key_configured ? t('subsiteAdmin.security.secretPlaceholder') : t('subsiteAdmin.security.secretEmptyPlaceholder')"
              data-testid="security-tencent-cloud-key"
            />
          </UFormField>
        </div>

        <div v-else-if="captchaForm.captcha_provider === 'aliyun'" class="grid grid-cols-1 gap-4 sm:grid-cols-2">
          <UFormField :label="t('subsiteAdmin.security.captcha.aliyunSceneId')" required>
            <UInput
              v-model.trim="captchaForm.aliyun_scene_id"
              class="w-full"
              :disabled="Boolean(securityConfig.admin_disabled_captcha)"
              data-testid="security-aliyun-scene-id"
            />
          </UFormField>
          <UFormField :label="t('subsiteAdmin.security.captcha.aliyunPrefix')" required>
            <UInput
              v-model.trim="captchaForm.aliyun_prefix"
              class="w-full"
              :disabled="Boolean(securityConfig.admin_disabled_captcha)"
              data-testid="security-aliyun-prefix"
            />
          </UFormField>
          <UFormField :label="t('subsiteAdmin.security.captcha.aliyunRegion')">
            <Select
              v-model="captchaForm.aliyun_region"
              :options="aliyunRegionOptions"
              :searchable="false"
              :disabled="Boolean(securityConfig.admin_disabled_captcha)"
              data-testid="security-aliyun-region-select"
            />
          </UFormField>
          <UFormField>
            <template #label>
              <div class="flex items-center gap-2">
                <span>{{ t('subsiteAdmin.security.captcha.aliyunAccessKeyId') }}</span>
                <UBadge
                  :color="securityConfig.aliyun_access_key_id_configured ? 'success' : 'neutral'"
                  variant="subtle"
                  size="xs"
                >
                  {{ securityConfig.aliyun_access_key_id_configured ? t('subsiteAdmin.security.configuredBadge') : t('subsiteAdmin.security.notConfiguredBadge') }}
                </UBadge>
              </div>
            </template>
            <UInput
              v-model="captchaForm.aliyun_access_key_id"
              type="password"
              autocomplete="new-password"
              class="w-full"
              :disabled="Boolean(securityConfig.admin_disabled_captcha)"
              :placeholder="securityConfig.aliyun_access_key_id_configured ? t('subsiteAdmin.security.secretPlaceholder') : t('subsiteAdmin.security.secretEmptyPlaceholder')"
              data-testid="security-aliyun-ak"
            />
          </UFormField>
          <UFormField class="sm:col-span-2">
            <template #label>
              <div class="flex items-center gap-2">
                <span>{{ t('subsiteAdmin.security.captcha.aliyunAccessKeySecret') }}</span>
                <UBadge
                  :color="securityConfig.aliyun_access_key_secret_configured ? 'success' : 'neutral'"
                  variant="subtle"
                  size="xs"
                >
                  {{ securityConfig.aliyun_access_key_secret_configured ? t('subsiteAdmin.security.configuredBadge') : t('subsiteAdmin.security.notConfiguredBadge') }}
                </UBadge>
              </div>
            </template>
            <UInput
              v-model="captchaForm.aliyun_access_key_secret"
              type="password"
              autocomplete="new-password"
              class="w-full"
              :disabled="Boolean(securityConfig.admin_disabled_captcha)"
              :placeholder="securityConfig.aliyun_access_key_secret_configured ? t('subsiteAdmin.security.secretPlaceholder') : t('subsiteAdmin.security.secretEmptyPlaceholder')"
              data-testid="security-aliyun-sk"
            />
          </UFormField>
        </div>

        <div class="flex flex-col gap-3 pt-1 sm:flex-row sm:items-center sm:justify-between">
          <p class="text-xs text-muted">{{ t('subsiteAdmin.security.captcha.originWipeNote') }}</p>
          <UButton
            type="submit"
            color="primary"
            class="w-full shrink-0 justify-center sm:w-auto"
            :loading="savingSecurityCaptcha"
            :disabled="savingSecurityCaptcha || Boolean(securityConfig.admin_disabled_captcha)"
            :label="t('subsiteAdmin.security.captcha.save')"
            data-testid="security-captcha-save-btn"
          />
        </div>
      </form>

      <!-- 2. OAuth 6-Provider Isolation -->
      <form class="surface-card space-y-4 p-4 sm:p-5" data-testid="security-oauth-card" @submit.prevent="handleSaveSecurityOAuth">
        <div class="space-y-1">
          <h2 class="text-base font-semibold text-highlighted">{{ t('subsiteAdmin.security.oauth.title') }}</h2>
          <p class="text-xs text-muted">{{ t('subsiteAdmin.security.oauth.description') }}</p>
        </div>

        <UAlert
          v-if="securityConfig.admin_disabled_oauth"
          color="error"
          variant="subtle"
          icon="i-lucide-shield-off"
          :title="t('subsiteAdmin.security.oauth.adminDisabledBanner')"
          data-testid="security-oauth-admin-disabled"
        />

        <div class="space-y-4">
          <div
            v-for="providerKey in SUBSITE_OAUTH_PROVIDER_KEYS"
            :key="providerKey"
            class="space-y-3 rounded-xl border border-default bg-muted/20 p-4"
            :data-testid="`security-oauth-provider-${providerKey}`"
          >
            <div class="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
              <div class="flex flex-wrap items-center gap-2">
                <h3 class="text-sm font-semibold text-highlighted">
                  {{ t(`subsiteAdmin.security.oauth.providers.${providerKey}`) }}
                </h3>
                <UBadge
                  :color="oauthForms[providerKey].mode === 'custom' ? 'primary' : oauthForms[providerKey].mode === 'inherit_platform' ? 'success' : 'neutral'"
                  variant="subtle"
                  size="xs"
                >
                  {{ t(`subsiteAdmin.security.oauth.modes.${oauthForms[providerKey].mode}`) }}
                </UBadge>
              </div>
              <div class="w-full sm:w-56">
                <Select
                  v-model="oauthForms[providerKey].mode"
                  :options="oauthModeOptions"
                  :searchable="false"
                  size="sm"
                  :disabled="Boolean(securityConfig.admin_disabled_oauth)"
                  :data-testid="`security-oauth-${providerKey}-mode`"
                />
              </div>
            </div>

            <p v-if="oauthForms[providerKey].mode === 'inherit_platform'" class="text-xs text-muted">
              {{ t('subsiteAdmin.security.oauth.inheritHint') }}
            </p>
            <p v-else-if="oauthForms[providerKey].mode === 'disabled'" class="text-xs text-muted">
              {{ t('subsiteAdmin.security.oauth.disabledHint') }}
            </p>

            <div v-else class="space-y-3">
              <div class="rounded-lg border border-default bg-default px-3 py-2">
                <p class="text-[11px] font-medium text-muted">{{ t('subsiteAdmin.security.oauth.callbackUrlLabel') }}</p>
                <div v-if="securityConfig.oauth_providers?.[providerKey]?.callback_url" class="mt-1 flex items-center gap-2">
                  <code class="min-w-0 flex-1 font-mono text-xs text-highlighted wrap-anywhere" :data-testid="`security-oauth-${providerKey}-callback`">
                    {{ securityConfig.oauth_providers[providerKey].callback_url }}
                  </code>
                  <UButton
                    type="button"
                    size="xs"
                    color="neutral"
                    variant="outline"
                    icon="i-lucide-copy"
                    :label="t('common.copy')"
                    :data-testid="`security-oauth-${providerKey}-copy-callback`"
                    @click="copyOAuthCallbackUrl(securityConfig.oauth_providers[providerKey].callback_url || '')"
                  />
                </div>
                <p v-else class="mt-1 text-xs text-muted">{{ t('subsiteAdmin.security.oauth.callbackUrlEmpty') }}</p>
              </div>

              <div v-if="providerKey === 'wechat'" class="space-y-3">
                <div class="flex items-center justify-between gap-3 rounded-lg border border-default bg-default px-3 py-2">
                  <span class="text-xs font-medium text-highlighted">{{ t('subsiteAdmin.security.oauth.wechatOpenEnabled') }}</span>
                  <USwitch v-model="oauthForms.wechat.open_enabled" :disabled="Boolean(securityConfig.admin_disabled_oauth)" />
                </div>
                <div v-if="oauthForms.wechat.open_enabled" class="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <UFormField :label="t('subsiteAdmin.security.oauth.wechatOpenAppId')" required>
                    <UInput v-model.trim="oauthForms.wechat.open_app_id" class="w-full" :disabled="Boolean(securityConfig.admin_disabled_oauth)" data-testid="security-oauth-wechat-open-appid" />
                  </UFormField>
                  <UFormField>
                    <template #label>
                      <div class="flex items-center gap-2">
                        <span>{{ t('subsiteAdmin.security.oauth.wechatOpenAppSecret') }}</span>
                        <UBadge :color="securityConfig.oauth_providers?.wechat?.open_app_secret_configured ? 'success' : 'neutral'" variant="subtle" size="xs">
                          {{ securityConfig.oauth_providers?.wechat?.open_app_secret_configured ? t('subsiteAdmin.security.configuredBadge') : t('subsiteAdmin.security.notConfiguredBadge') }}
                        </UBadge>
                      </div>
                    </template>
                    <UInput
                      v-model="oauthForms.wechat.open_app_secret"
                      type="password"
                      autocomplete="new-password"
                      class="w-full"
                      :disabled="Boolean(securityConfig.admin_disabled_oauth)"
                      :placeholder="securityConfig.oauth_providers?.wechat?.open_app_secret_configured ? t('subsiteAdmin.security.secretPlaceholder') : t('subsiteAdmin.security.secretEmptyPlaceholder')"
                      data-testid="security-oauth-wechat-open-secret"
                    />
                  </UFormField>
                </div>

                <div class="flex items-center justify-between gap-3 rounded-lg border border-default bg-default px-3 py-2">
                  <span class="text-xs font-medium text-highlighted">{{ t('subsiteAdmin.security.oauth.wechatMpEnabled') }}</span>
                  <USwitch v-model="oauthForms.wechat.mp_enabled" :disabled="Boolean(securityConfig.admin_disabled_oauth)" />
                </div>
                <div v-if="oauthForms.wechat.mp_enabled" class="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <UFormField :label="t('subsiteAdmin.security.oauth.wechatMpAppId')" required>
                    <UInput v-model.trim="oauthForms.wechat.mp_app_id" class="w-full" :disabled="Boolean(securityConfig.admin_disabled_oauth)" data-testid="security-oauth-wechat-mp-appid" />
                  </UFormField>
                  <UFormField>
                    <template #label>
                      <div class="flex items-center gap-2">
                        <span>{{ t('subsiteAdmin.security.oauth.wechatMpAppSecret') }}</span>
                        <UBadge :color="securityConfig.oauth_providers?.wechat?.mp_app_secret_configured ? 'success' : 'neutral'" variant="subtle" size="xs">
                          {{ securityConfig.oauth_providers?.wechat?.mp_app_secret_configured ? t('subsiteAdmin.security.configuredBadge') : t('subsiteAdmin.security.notConfiguredBadge') }}
                        </UBadge>
                      </div>
                    </template>
                    <UInput
                      v-model="oauthForms.wechat.mp_app_secret"
                      type="password"
                      autocomplete="new-password"
                      class="w-full"
                      :disabled="Boolean(securityConfig.admin_disabled_oauth)"
                      :placeholder="securityConfig.oauth_providers?.wechat?.mp_app_secret_configured ? t('subsiteAdmin.security.secretPlaceholder') : t('subsiteAdmin.security.secretEmptyPlaceholder')"
                      data-testid="security-oauth-wechat-mp-secret"
                    />
                  </UFormField>
                </div>
              </div>

              <div v-else class="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <UFormField v-if="providerKey === 'oidc'" :label="t('subsiteAdmin.security.oauth.oidcProviderName')">
                  <UInput v-model.trim="oauthForms.oidc.provider_name" class="w-full" placeholder="OIDC" :disabled="Boolean(securityConfig.admin_disabled_oauth)" data-testid="security-oauth-oidc-name" />
                </UFormField>
                <UFormField v-if="providerKey === 'oidc'" :label="t('subsiteAdmin.security.oauth.oidcIssuerUrl')" required>
                  <UInput v-model.trim="oauthForms.oidc.issuer_url" class="w-full" placeholder="https://idp.example.com" :disabled="Boolean(securityConfig.admin_disabled_oauth)" data-testid="security-oauth-oidc-issuer" />
                </UFormField>

                <UFormField :label="t('subsiteAdmin.security.oauth.clientIdLabel')" required>
                  <UInput
                    v-model.trim="oauthForms[providerKey].client_id"
                    class="w-full"
                    :disabled="Boolean(securityConfig.admin_disabled_oauth)"
                    :data-testid="`security-oauth-${providerKey}-client-id`"
                  />
                </UFormField>

                <UFormField>
                  <template #label>
                    <div class="flex items-center gap-2">
                      <span>{{ t('subsiteAdmin.security.oauth.clientSecretLabel') }}</span>
                      <UBadge
                        :color="securityConfig.oauth_providers?.[providerKey]?.client_secret_configured ? 'success' : 'neutral'"
                        variant="subtle"
                        size="xs"
                        :data-testid="`security-oauth-${providerKey}-secret-badge`"
                      >
                        {{ securityConfig.oauth_providers?.[providerKey]?.client_secret_configured ? t('subsiteAdmin.security.configuredBadge') : t('subsiteAdmin.security.notConfiguredBadge') }}
                      </UBadge>
                    </div>
                  </template>
                  <UInput
                    v-model="oauthForms[providerKey].client_secret"
                    type="password"
                    autocomplete="new-password"
                    class="w-full"
                    :disabled="Boolean(securityConfig.admin_disabled_oauth)"
                    :placeholder="securityConfig.oauth_providers?.[providerKey]?.client_secret_configured ? t('subsiteAdmin.security.secretPlaceholder') : t('subsiteAdmin.security.secretEmptyPlaceholder')"
                    :data-testid="`security-oauth-${providerKey}-client-secret`"
                  />
                </UFormField>

                <UFormField :label="t('subsiteAdmin.security.oauth.scopesLabel')">
                  <UInput
                    v-model.trim="oauthForms[providerKey].scopes"
                    class="w-full"
                    :disabled="Boolean(securityConfig.admin_disabled_oauth)"
                    :placeholder="providerKey === 'oidc' ? 'openid profile email' : ''"
                    :data-testid="`security-oauth-${providerKey}-scopes`"
                  />
                </UFormField>

                <UFormField v-if="providerKey === 'linuxdo'" :label="t('subsiteAdmin.security.oauth.tokenAuthMethodLabel')">
                  <Select
                    v-model="oauthForms.linuxdo.token_auth_method"
                    :options="linuxdoTokenAuthOptions"
                    :searchable="false"
                    :disabled="Boolean(securityConfig.admin_disabled_oauth)"
                  />
                </UFormField>

                <template v-if="providerKey === 'dingtalk'">
                  <UFormField :label="t('subsiteAdmin.security.oauth.dingtalkCorpPolicy')">
                    <Select
                      v-model="oauthForms.dingtalk.corp_restriction_policy"
                      :options="dingtalkCorpPolicyOptions"
                      :searchable="false"
                      :disabled="Boolean(securityConfig.admin_disabled_oauth)"
                    />
                  </UFormField>
                  <UFormField
                    v-if="oauthForms.dingtalk.corp_restriction_policy === 'internal_only'"
                    :label="t('subsiteAdmin.security.oauth.dingtalkInternalCorpId')"
                    required
                  >
                    <UInput
                      v-model.trim="oauthForms.dingtalk.internal_corp_id"
                      class="w-full"
                      :disabled="Boolean(securityConfig.admin_disabled_oauth)"
                      data-testid="security-oauth-dingtalk-corp-id"
                    />
                  </UFormField>
                </template>

                <template v-if="providerKey === 'oidc'">
                  <UFormField :label="t('subsiteAdmin.security.oauth.tokenAuthMethodLabel')">
                    <Select
                      v-model="oauthForms.oidc.token_auth_method"
                      :options="oidcTokenAuthOptions"
                      :searchable="false"
                      :disabled="Boolean(securityConfig.admin_disabled_oauth)"
                    />
                  </UFormField>
                  <UFormField :label="t('subsiteAdmin.security.oauth.oidcDiscoveryUrl')">
                    <UInput v-model.trim="oauthForms.oidc.discovery_url" class="w-full" :disabled="Boolean(securityConfig.admin_disabled_oauth)" />
                  </UFormField>
                  <UFormField :label="t('subsiteAdmin.security.oauth.oidcAuthorizeUrl')">
                    <UInput v-model.trim="oauthForms.oidc.authorize_url" class="w-full" :disabled="Boolean(securityConfig.admin_disabled_oauth)" />
                  </UFormField>
                  <UFormField :label="t('subsiteAdmin.security.oauth.oidcTokenUrl')">
                    <UInput v-model.trim="oauthForms.oidc.token_url" class="w-full" :disabled="Boolean(securityConfig.admin_disabled_oauth)" />
                  </UFormField>
                  <UFormField :label="t('subsiteAdmin.security.oauth.oidcUserInfoUrl')">
                    <UInput v-model.trim="oauthForms.oidc.userinfo_url" class="w-full" :disabled="Boolean(securityConfig.admin_disabled_oauth)" />
                  </UFormField>
                  <UFormField :label="t('subsiteAdmin.security.oauth.oidcJwksUrl')">
                    <UInput v-model.trim="oauthForms.oidc.jwks_url" class="w-full" :disabled="Boolean(securityConfig.admin_disabled_oauth)" />
                  </UFormField>
                  <UFormField :label="t('subsiteAdmin.security.oauth.oidcUserInfoEmailPath')">
                    <UInput
                      v-model.trim="oauthForms.oidc.userinfo_email_path"
                      class="w-full"
                      placeholder="email"
                      :disabled="Boolean(securityConfig.admin_disabled_oauth)"
                      data-testid="security-oauth-oidc-userinfo-email-path"
                    />
                  </UFormField>
                  <UFormField :label="t('subsiteAdmin.security.oauth.oidcUserInfoIdPath')">
                    <UInput
                      v-model.trim="oauthForms.oidc.userinfo_id_path"
                      class="w-full"
                      placeholder="sub"
                      :disabled="Boolean(securityConfig.admin_disabled_oauth)"
                      data-testid="security-oauth-oidc-userinfo-id-path"
                    />
                  </UFormField>
                  <UFormField :label="t('subsiteAdmin.security.oauth.oidcUserInfoUsernamePath')">
                    <UInput
                      v-model.trim="oauthForms.oidc.userinfo_username_path"
                      class="w-full"
                      placeholder="preferred_username"
                      :disabled="Boolean(securityConfig.admin_disabled_oauth)"
                      data-testid="security-oauth-oidc-userinfo-username-path"
                    />
                  </UFormField>
                  <UFormField :label="t('subsiteAdmin.security.oauth.oidcAllowedSigningAlgs')">
                    <UInput v-model.trim="oauthForms.oidc.allowed_signing_algs" class="w-full" placeholder="RS256,ES256" :disabled="Boolean(securityConfig.admin_disabled_oauth)" />
                  </UFormField>
                  <UFormField :label="t('subsiteAdmin.security.oauth.oidcClockSkew')">
                    <UInput v-model.number="oauthForms.oidc.clock_skew_seconds" type="number" min="0" max="600" class="w-full" :disabled="Boolean(securityConfig.admin_disabled_oauth)" />
                  </UFormField>
                  <div class="sm:col-span-2 grid grid-cols-1 gap-2 sm:grid-cols-3">
                    <div class="flex items-center justify-between gap-2 rounded-lg border border-default bg-default px-3 py-2">
                      <span class="text-xs text-default">{{ t('subsiteAdmin.security.oauth.oidcUsePkce') }}</span>
                      <USwitch v-model="oauthForms.oidc.use_pkce" :disabled="Boolean(securityConfig.admin_disabled_oauth)" />
                    </div>
                    <div class="flex items-center justify-between gap-2 rounded-lg border border-default bg-default px-3 py-2">
                      <span class="text-xs text-default">{{ t('subsiteAdmin.security.oauth.oidcValidateIdToken') }}</span>
                      <USwitch v-model="oauthForms.oidc.validate_id_token" :disabled="Boolean(securityConfig.admin_disabled_oauth)" />
                    </div>
                    <div class="flex items-center justify-between gap-2 rounded-lg border border-default bg-default px-3 py-2">
                      <span class="text-xs text-default">{{ t('subsiteAdmin.security.oauth.oidcRequireEmailVerified') }}</span>
                      <USwitch v-model="oauthForms.oidc.require_email_verified" :disabled="Boolean(securityConfig.admin_disabled_oauth)" />
                    </div>
                  </div>
                </template>
              </div>
            </div>
          </div>
        </div>

        <div class="flex flex-col gap-3 pt-1 sm:flex-row sm:items-center sm:justify-between">
          <p class="text-xs text-muted">{{ t('subsiteAdmin.security.oauth.originWipeNote') }}</p>
          <UButton
            type="submit"
            color="primary"
            class="w-full shrink-0 justify-center sm:w-auto"
            :loading="savingSecurityOAuth"
            :disabled="savingSecurityOAuth || Boolean(securityConfig.admin_disabled_oauth)"
            :label="t('subsiteAdmin.security.oauth.save')"
            data-testid="security-oauth-save-btn"
          />
        </div>
      </form>

      <!-- 3. Custom SMTP / Cloudflare Email Isolation -->
      <form class="surface-card space-y-4 p-4 sm:p-5" data-testid="security-smtp-card" @submit.prevent="handleSaveSecuritySMTP">
        <div class="flex flex-wrap items-start justify-between gap-3">
          <div class="space-y-1">
            <h2 class="text-base font-semibold text-highlighted">{{ t('subsiteAdmin.security.smtp.title') }}</h2>
            <p class="text-xs text-muted">{{ t('subsiteAdmin.security.smtp.description') }}</p>
          </div>
          <div class="flex flex-wrap items-center gap-1.5">
            <UBadge
              v-if="smtpForm.smtp_mode === 'custom' && smtpForm.smtp_provider === 'cloudflare'"
              color="warning"
              variant="subtle"
              size="sm"
              data-testid="security-smtp-provider-badge"
            >
              {{ t('subsiteAdmin.security.smtp.providerBadgeCloudflare') }}
            </UBadge>
            <UBadge
              :color="securityConfig.admin_disabled_smtp ? 'error' : smtpForm.smtp_mode === 'custom' ? 'primary' : 'neutral'"
              variant="subtle"
              size="sm"
            >
              {{ t(`subsiteAdmin.security.smtp.modes.${smtpForm.smtp_mode}`) }}
            </UBadge>
          </div>
        </div>

        <UAlert
          v-if="securityConfig.admin_disabled_smtp"
          color="error"
          variant="subtle"
          icon="i-lucide-shield-off"
          :title="t('subsiteAdmin.security.smtp.adminDisabledBanner')"
          data-testid="security-smtp-admin-disabled"
        />

        <UFormField :label="t('subsiteAdmin.security.smtp.modeLabel')">
          <Select
            v-model="smtpForm.smtp_mode"
            :options="smtpModeOptions"
            :searchable="false"
            :disabled="Boolean(securityConfig.admin_disabled_smtp)"
            data-testid="security-smtp-mode-select"
          />
        </UFormField>

        <div class="flex items-start justify-between gap-3 rounded-xl border border-default bg-muted/30 px-3.5 py-2.5">
          <div class="min-w-0 space-y-0.5">
            <p class="text-sm font-medium text-highlighted">{{ t('subsiteAdmin.security.smtp.emailVerifyLabel') }}</p>
            <p class="text-xs text-muted">
              {{
                smtpForm.smtp_mode === 'disabled'
                  ? t('subsiteAdmin.security.smtp.emailVerifyDisabledBySmtpHint')
                  : t('subsiteAdmin.security.smtp.emailVerifyHint')
              }}
            </p>
          </div>
          <USwitch
            v-model="smtpForm.email_verify_enabled"
            :aria-label="t('subsiteAdmin.security.smtp.emailVerifyLabel')"
            :disabled="Boolean(securityConfig.admin_disabled_smtp) || smtpForm.smtp_mode === 'disabled'"
            data-testid="security-smtp-email-verify"
          />
        </div>

        <div v-if="smtpForm.smtp_mode === 'custom'" class="space-y-4">
          <UFormField :label="t('subsiteAdmin.security.smtp.providerLabel')">
            <Select
              v-model="smtpForm.smtp_provider"
              :options="smtpProviderOptions"
              :searchable="false"
              :disabled="Boolean(securityConfig.admin_disabled_smtp)"
              data-testid="security-smtp-provider-select"
            />
          </UFormField>

          <!-- Step-by-Step Cloudflare Email Service Setup Tutorial -->
          <CloudflareEmailGuide
            v-if="smtpForm.smtp_provider === 'cloudflare'"
            :default-open="true"
          />

          <div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
            <template v-if="smtpForm.smtp_provider === 'cloudflare'">
              <UFormField
                :label="t('subsiteAdmin.security.smtp.cloudflareAccountIdLabel')"
                :help="t('subsiteAdmin.security.smtp.cloudflareAccountIdHint')"
                required
              >
                <UInput
                  v-model.trim="smtpForm.smtp_cloudflare_account_id"
                  autocomplete="off"
                  autocapitalize="off"
                  spellcheck="false"
                  class="w-full font-mono"
                  :placeholder="t('subsiteAdmin.security.smtp.cloudflareAccountIdPlaceholder')"
                  :disabled="Boolean(securityConfig.admin_disabled_smtp)"
                  data-testid="security-smtp-cf-account-id"
                />
              </UFormField>
              <UFormField>
                <template #label>
                  <div class="flex items-center gap-2">
                    <span>{{ t('subsiteAdmin.security.smtp.cloudflareApiTokenLabel') }}</span>
                    <UBadge
                      :color="securityConfig.smtp_password_configured && (securityConfig.smtp_provider || 'smtp') === 'cloudflare' ? 'success' : 'neutral'"
                      variant="subtle"
                      size="xs"
                      data-testid="security-smtp-password-badge"
                    >
                      {{
                        securityConfig.smtp_password_configured && (securityConfig.smtp_provider || 'smtp') === 'cloudflare'
                          ? t('subsiteAdmin.security.configuredBadge')
                          : t('subsiteAdmin.security.notConfiguredBadge')
                      }}
                    </UBadge>
                  </div>
                </template>
                <UInput
                  v-model="smtpForm.cloudflare_api_token"
                  type="password"
                  autocomplete="new-password"
                  autocapitalize="off"
                  spellcheck="false"
                  class="w-full"
                  :disabled="Boolean(securityConfig.admin_disabled_smtp)"
                  :placeholder="
                    securityConfig.smtp_password_configured && (securityConfig.smtp_provider || 'smtp') === 'cloudflare'
                      ? t('subsiteAdmin.security.secretPlaceholder')
                      : t('subsiteAdmin.security.smtp.cloudflareApiTokenPlaceholder')
                  "
                  data-testid="security-smtp-password"
                />
              </UFormField>
            </template>

            <template v-else>
              <UFormField :label="t('subsiteAdmin.security.smtp.hostLabel')" required>
                <UInput
                  v-model.trim="smtpForm.smtp_host"
                  class="w-full"
                  :placeholder="t('subsiteAdmin.security.smtp.hostPlaceholder')"
                  :disabled="Boolean(securityConfig.admin_disabled_smtp)"
                  data-testid="security-smtp-host"
                />
              </UFormField>
              <UFormField :label="t('subsiteAdmin.security.smtp.portLabel')" required>
                <UInput
                  v-model.number="smtpForm.smtp_port"
                  type="number"
                  min="1"
                  max="65535"
                  class="w-full"
                  :disabled="Boolean(securityConfig.admin_disabled_smtp)"
                  data-testid="security-smtp-port"
                />
              </UFormField>
              <UFormField :label="t('subsiteAdmin.security.smtp.usernameLabel')">
                <UInput
                  v-model.trim="smtpForm.smtp_username"
                  class="w-full"
                  :disabled="Boolean(securityConfig.admin_disabled_smtp)"
                  data-testid="security-smtp-username"
                />
              </UFormField>
              <UFormField>
                <template #label>
                  <div class="flex items-center gap-2">
                    <span>{{ t('subsiteAdmin.security.smtp.passwordLabel') }}</span>
                    <UBadge
                      :color="securityConfig.smtp_password_configured && (securityConfig.smtp_provider || 'smtp') === 'smtp' ? 'success' : 'neutral'"
                      variant="subtle"
                      size="xs"
                      data-testid="security-smtp-password-badge"
                    >
                      {{
                        securityConfig.smtp_password_configured && (securityConfig.smtp_provider || 'smtp') === 'smtp'
                          ? t('subsiteAdmin.security.configuredBadge')
                          : t('subsiteAdmin.security.notConfiguredBadge')
                      }}
                    </UBadge>
                  </div>
                </template>
                <UInput
                  v-model="smtpForm.smtp_password"
                  type="password"
                  autocomplete="new-password"
                  class="w-full"
                  :disabled="Boolean(securityConfig.admin_disabled_smtp)"
                  :placeholder="
                    securityConfig.smtp_password_configured && (securityConfig.smtp_provider || 'smtp') === 'smtp'
                      ? t('subsiteAdmin.security.secretPlaceholder')
                      : t('subsiteAdmin.security.secretEmptyPlaceholder')
                  "
                  data-testid="security-smtp-password"
                />
              </UFormField>
            </template>

            <UFormField
              :label="t('subsiteAdmin.security.smtp.fromEmailLabel')"
              :help="smtpForm.smtp_provider === 'cloudflare' ? t('subsiteAdmin.security.smtp.cloudflareFromEmailHint') : undefined"
              required
            >
              <UInput
                v-model.trim="smtpForm.smtp_from_email"
                type="email"
                class="w-full"
                :disabled="Boolean(securityConfig.admin_disabled_smtp)"
                data-testid="security-smtp-from-email"
              />
            </UFormField>
            <UFormField :label="t('subsiteAdmin.security.smtp.fromNameLabel')">
              <UInput
                v-model.trim="smtpForm.smtp_from_name"
                class="w-full"
                maxlength="120"
                :disabled="Boolean(securityConfig.admin_disabled_smtp)"
                data-testid="security-smtp-from-name"
              />
            </UFormField>
          </div>

          <div
            v-if="smtpForm.smtp_provider !== 'cloudflare'"
            class="flex items-center justify-between gap-3 rounded-xl border border-default bg-muted/30 px-3.5 py-2.5"
          >
            <span class="text-sm font-medium text-highlighted">{{ t('subsiteAdmin.security.smtp.useTlsLabel') }}</span>
            <USwitch
              v-model="smtpForm.smtp_use_tls"
              :disabled="Boolean(securityConfig.admin_disabled_smtp)"
              data-testid="security-smtp-use-tls"
            />
          </div>

          <div class="space-y-3 rounded-xl border border-default bg-muted/20 p-3.5">
            <p class="text-xs font-semibold uppercase tracking-wide text-muted">
              {{ t('subsiteAdmin.security.smtp.testSectionTitle') }}
            </p>
            <div class="flex flex-col gap-2 sm:flex-row sm:items-end">
              <UFormField :label="t('subsiteAdmin.security.smtp.testEmailLabel')" class="min-w-0 flex-1">
                <UInput
                  v-model.trim="smtpForm.test_email"
                  type="email"
                  class="w-full"
                  :placeholder="
                    smtpForm.smtp_provider === 'cloudflare'
                      ? t('subsiteAdmin.security.smtp.cloudflareTestEmailPlaceholder')
                      : t('subsiteAdmin.security.smtp.testEmailPlaceholder')
                  "
                  :disabled="Boolean(securityConfig.admin_disabled_smtp)"
                  data-testid="security-smtp-test-email"
                />
              </UFormField>
              <UButton
                type="button"
                color="neutral"
                variant="outline"
                icon="i-lucide-send"
                class="w-full shrink-0 justify-center sm:w-auto"
                :loading="testingSecuritySMTP"
                :disabled="testingSecuritySMTP || Boolean(securityConfig.admin_disabled_smtp) || !canTestSecuritySMTP"
                :label="t('subsiteAdmin.security.smtp.testSend')"
                data-testid="security-smtp-test-btn"
                @click="handleTestSecuritySMTP"
              />
            </div>
          </div>
        </div>

        <div class="flex flex-col gap-3 pt-1 sm:flex-row sm:items-center sm:justify-between">
          <p class="text-xs text-muted">
            {{
              smtpForm.smtp_provider === 'cloudflare'
                ? t('subsiteAdmin.security.smtp.cloudflareOriginWipeNote')
                : t('subsiteAdmin.security.smtp.originWipeNote')
            }}
          </p>
          <UButton
            type="submit"
            color="primary"
            class="w-full shrink-0 justify-center sm:w-auto"
            :loading="savingSecuritySMTP"
            :disabled="savingSecuritySMTP || Boolean(securityConfig.admin_disabled_smtp)"
            :label="t('subsiteAdmin.security.smtp.save')"
            data-testid="security-smtp-save-btn"
          />
        </div>
      </form>
    </template>
  </section>
</template>

<script setup lang="ts">
import { computed, onUnmounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import CloudflareEmailGuide from '@/components/common/CloudflareEmailGuide.vue'
import Select from '@/components/common/Select.vue'
import Skeleton from '@/components/common/Skeleton.vue'
import { useClipboard } from '@/composables/useClipboard'
import { useAppStore } from '@/stores'
import { isStepUpCancelled } from '@/utils/stepUpErrors'
import { extractSubsiteErrorMessage } from '@/utils/subsiteFormat'
import {
  subsiteAdminAPI,
  type SubsiteCaptchaProvider,
  type SubsiteOAuthMode,
  type SubsiteOAuthProviderKey,
  type SubsiteSecurityConfigDTO,
  type SubsiteSMTPMode,
  type SubsiteSMTPProvider,
  type UpdateSubsiteOAuthProviderItem,
} from '@/api/subsiteAdmin'

const { t } = useI18n()
const appStore = useAppStore()
const { copyToClipboard } = useClipboard()

const SUBSITE_OAUTH_PROVIDER_KEYS: SubsiteOAuthProviderKey[] = [
  'github',
  'google',
  'linuxdo',
  'oidc',
  'wechat',
  'dingtalk',
]

const securityConfig = ref<SubsiteSecurityConfigDTO | null>(null)
const securityLoading = ref(false)
const securityLoaded = ref(false)
const savingSecurityCaptcha = ref(false)
const savingSecurityOAuth = ref(false)
const savingSecuritySMTP = ref(false)
const testingSecuritySMTP = ref(false)

const captchaProviderOptions = computed(() => [
  { value: 'disabled', label: t('subsiteAdmin.security.captcha.providers.disabled') },
  { value: 'turnstile', label: t('subsiteAdmin.security.captcha.providers.turnstile') },
  { value: 'tencent', label: t('subsiteAdmin.security.captcha.providers.tencent') },
  { value: 'aliyun', label: t('subsiteAdmin.security.captcha.providers.aliyun') },
])

const tencentRegionOptions = computed(() => [
  { value: 'cn', label: t('subsiteAdmin.security.captcha.tencentRegions.cn') },
  { value: 'intl', label: t('subsiteAdmin.security.captcha.tencentRegions.intl') },
])

const aliyunRegionOptions = computed(() => [
  { value: 'cn', label: t('subsiteAdmin.security.captcha.aliyunRegions.cn') },
  { value: 'sgp', label: t('subsiteAdmin.security.captcha.aliyunRegions.sgp') },
])

const oauthModeOptions = computed(() => [
  { value: 'disabled', label: t('subsiteAdmin.security.oauth.modes.disabled') },
  { value: 'inherit_platform', label: t('subsiteAdmin.security.oauth.modes.inherit_platform') },
  { value: 'custom', label: t('subsiteAdmin.security.oauth.modes.custom') },
])

const linuxdoTokenAuthOptions = computed(() => [
  { value: '', label: t('subsiteAdmin.security.oauth.tokenAuthMethods.default') },
  { value: 'none', label: t('subsiteAdmin.security.oauth.tokenAuthMethods.none') },
])

const oidcTokenAuthOptions = computed(() => [
  { value: 'client_secret_post', label: t('subsiteAdmin.security.oauth.tokenAuthMethods.client_secret_post') },
  { value: 'client_secret_basic', label: t('subsiteAdmin.security.oauth.tokenAuthMethods.client_secret_basic') },
  { value: 'none', label: t('subsiteAdmin.security.oauth.tokenAuthMethods.none') },
])

const dingtalkCorpPolicyOptions = computed(() => [
  { value: 'none', label: t('subsiteAdmin.security.oauth.dingtalkPolicies.none') },
  { value: 'internal_only', label: t('subsiteAdmin.security.oauth.dingtalkPolicies.internal_only') },
])

const smtpModeOptions = computed(() => [
  { value: 'inherit_platform', label: t('subsiteAdmin.security.smtp.modes.inherit_platform') },
  { value: 'custom', label: t('subsiteAdmin.security.smtp.modes.custom') },
  { value: 'disabled', label: t('subsiteAdmin.security.smtp.modes.disabled') },
])

const smtpProviderOptions = computed(() => [
  { value: 'smtp', label: t('subsiteAdmin.security.smtp.providers.smtp') },
  { value: 'cloudflare', label: t('subsiteAdmin.security.smtp.providers.cloudflare') },
])

const captchaForm = reactive({
  captcha_provider: 'disabled' as SubsiteCaptchaProvider,
  turnstile_site_key: '',
  turnstile_secret_key: '',
  tencent_app_id: '',
  tencent_region: 'cn',
  tencent_app_secret_key: '',
  tencent_cloud_secret_id: '',
  tencent_cloud_secret_key: '',
  aliyun_scene_id: '',
  aliyun_prefix: '',
  aliyun_region: 'cn',
  aliyun_access_key_id: '',
  aliyun_access_key_secret: '',
})

interface SubsiteOAuthFormState {
  mode: SubsiteOAuthMode
  client_id: string
  client_secret: string
  scopes: string
  provider_name: string
  issuer_url: string
  discovery_url: string
  authorize_url: string
  token_url: string
  userinfo_url: string
  jwks_url: string
  token_auth_method: string
  use_pkce: boolean
  validate_id_token: boolean
  allowed_signing_algs: string
  clock_skew_seconds: number
  require_email_verified: boolean
  userinfo_email_path: string
  userinfo_id_path: string
  userinfo_username_path: string
  open_enabled: boolean
  open_app_id: string
  open_app_secret: string
  mp_enabled: boolean
  mp_app_id: string
  mp_app_secret: string
  corp_restriction_policy: string
  internal_corp_id: string
}

function defaultOAuthFormState(provider: SubsiteOAuthProviderKey): SubsiteOAuthFormState {
  return {
    mode: 'disabled',
    client_id: '',
    client_secret: '',
    scopes: provider === 'oidc' ? 'openid profile email' : '',
    provider_name: provider === 'oidc' ? 'OIDC' : '',
    issuer_url: '',
    discovery_url: '',
    authorize_url: '',
    token_url: '',
    userinfo_url: '',
    jwks_url: '',
    token_auth_method: provider === 'oidc' ? 'client_secret_post' : '',
    use_pkce: true,
    validate_id_token: true,
    allowed_signing_algs: '',
    clock_skew_seconds: 60,
    require_email_verified: false,
    userinfo_email_path: '',
    userinfo_id_path: '',
    userinfo_username_path: '',
    open_enabled: true,
    open_app_id: '',
    open_app_secret: '',
    mp_enabled: false,
    mp_app_id: '',
    mp_app_secret: '',
    corp_restriction_policy: 'none',
    internal_corp_id: '',
  }
}

const oauthForms = reactive<Record<SubsiteOAuthProviderKey, SubsiteOAuthFormState>>({
  github: defaultOAuthFormState('github'),
  google: defaultOAuthFormState('google'),
  linuxdo: defaultOAuthFormState('linuxdo'),
  oidc: defaultOAuthFormState('oidc'),
  wechat: defaultOAuthFormState('wechat'),
  dingtalk: defaultOAuthFormState('dingtalk'),
})

const smtpForm = reactive({
  smtp_mode: 'inherit_platform' as SubsiteSMTPMode,
  smtp_provider: 'smtp' as SubsiteSMTPProvider,
  smtp_cloudflare_account_id: '',
  smtp_host: '',
  smtp_port: 587,
  smtp_username: '',
  smtp_from_email: '',
  smtp_from_name: '',
  smtp_use_tls: true,
  smtp_password: '',
  cloudflare_api_token: '',
  email_verify_enabled: false,
  test_email: '',
})

watch(
  () => smtpForm.smtp_mode,
  (mode) => {
    if (mode === 'disabled') {
      smtpForm.email_verify_enabled = false
    }
  },
)

const canTestSecuritySMTP = computed(() => {
  if (smtpForm.smtp_provider === 'cloudflare') {
    return smtpForm.smtp_cloudflare_account_id.trim().length > 0
  }
  return smtpForm.smtp_host.trim().length > 0
})

function hydrateSecurityForm(dto: SubsiteSecurityConfigDTO) {
  securityConfig.value = dto
  captchaForm.captcha_provider = dto.captcha_provider || 'disabled'
  captchaForm.turnstile_site_key = dto.turnstile_site_key || ''
  captchaForm.turnstile_secret_key = ''
  captchaForm.tencent_app_id = dto.tencent_app_id || ''
  captchaForm.tencent_region = dto.tencent_region || 'cn'
  captchaForm.tencent_app_secret_key = ''
  captchaForm.tencent_cloud_secret_id = ''
  captchaForm.tencent_cloud_secret_key = ''
  captchaForm.aliyun_scene_id = dto.aliyun_scene_id || ''
  captchaForm.aliyun_prefix = dto.aliyun_prefix || ''
  captchaForm.aliyun_region = dto.aliyun_region || 'cn'
  captchaForm.aliyun_access_key_id = ''
  captchaForm.aliyun_access_key_secret = ''

  for (const key of SUBSITE_OAUTH_PROVIDER_KEYS) {
    const src = dto.oauth_providers?.[key]
    const target = oauthForms[key]
    const base = defaultOAuthFormState(key)
    target.mode = src?.mode || base.mode
    target.client_id = src?.client_id || ''
    target.client_secret = ''
    target.scopes = src?.scopes || base.scopes
    target.provider_name = src?.provider_name || base.provider_name
    target.issuer_url = src?.issuer_url || ''
    target.discovery_url = src?.discovery_url || ''
    target.authorize_url = src?.authorize_url || ''
    target.token_url = src?.token_url || ''
    target.userinfo_url = src?.userinfo_url || ''
    target.jwks_url = src?.jwks_url || ''
    target.token_auth_method = src?.token_auth_method ?? base.token_auth_method
    target.use_pkce = src?.use_pkce ?? true
    target.validate_id_token = src?.validate_id_token ?? true
    target.allowed_signing_algs = src?.allowed_signing_algs || ''
    target.clock_skew_seconds = typeof src?.clock_skew_seconds === 'number' && src.clock_skew_seconds >= 0 ? src.clock_skew_seconds : 60
    target.require_email_verified = Boolean(src?.require_email_verified)
    target.userinfo_email_path = src?.userinfo_email_path || ''
    target.userinfo_id_path = src?.userinfo_id_path || ''
    target.userinfo_username_path = src?.userinfo_username_path || ''
    target.open_enabled = src?.open_enabled ?? (key === 'wechat' ? true : false)
    target.open_app_id = src?.open_app_id || ''
    target.open_app_secret = ''
    target.mp_enabled = Boolean(src?.mp_enabled)
    target.mp_app_id = src?.mp_app_id || ''
    target.mp_app_secret = ''
    target.corp_restriction_policy = src?.corp_restriction_policy || 'none'
    target.internal_corp_id = src?.internal_corp_id || ''
  }

  smtpForm.smtp_mode = dto.smtp_mode || 'inherit_platform'
  smtpForm.smtp_provider = dto.smtp_provider === 'cloudflare' ? 'cloudflare' : 'smtp'
  smtpForm.smtp_cloudflare_account_id = dto.smtp_cloudflare_account_id || ''
  smtpForm.smtp_host = dto.smtp_host || ''
  smtpForm.smtp_port = dto.smtp_port > 0 ? dto.smtp_port : 587
  smtpForm.smtp_username = dto.smtp_username || ''
  smtpForm.smtp_from_email = dto.smtp_from_email || ''
  smtpForm.smtp_from_name = dto.smtp_from_name || ''
  smtpForm.smtp_use_tls = dto.smtp_use_tls ?? true
  smtpForm.smtp_password = ''
  smtpForm.cloudflare_api_token = ''
  smtpForm.email_verify_enabled = Boolean(dto.email_verify_enabled) && smtpForm.smtp_mode !== 'disabled'
}

let securityLoadSeq = 0

async function loadSecurityConfig() {
  const seq = ++securityLoadSeq
  securityLoading.value = true
  try {
    const dto = await subsiteAdminAPI.getSecurityConfig()
    if (seq !== securityLoadSeq) return
    hydrateSecurityForm(dto)
    securityLoaded.value = true
  } catch (error) {
    if (seq !== securityLoadSeq) return
    appStore.showError(extractSubsiteErrorMessage(error, t('subsiteAdmin.security.loadFailed'), t))
  } finally {
    if (seq === securityLoadSeq) {
      securityLoading.value = false
    }
  }
}

async function ensureLoaded() {
  if (securityLoaded.value) return
  await loadSecurityConfig()
}

onUnmounted(() => {
  securityLoadSeq += 1
})

async function handleSaveSecurityCaptcha() {
  savingSecurityCaptcha.value = true
  try {
    const updated = await subsiteAdminAPI.updateSecurityCaptcha({
      captcha_provider: captchaForm.captcha_provider,
      turnstile_site_key: captchaForm.turnstile_site_key,
      ...(captchaForm.turnstile_secret_key ? { turnstile_secret_key: captchaForm.turnstile_secret_key } : {}),
      tencent_app_id: captchaForm.tencent_app_id,
      tencent_region: captchaForm.tencent_region,
      ...(captchaForm.tencent_app_secret_key ? { tencent_app_secret_key: captchaForm.tencent_app_secret_key } : {}),
      ...(captchaForm.tencent_cloud_secret_id ? { tencent_cloud_secret_id: captchaForm.tencent_cloud_secret_id } : {}),
      ...(captchaForm.tencent_cloud_secret_key ? { tencent_cloud_secret_key: captchaForm.tencent_cloud_secret_key } : {}),
      aliyun_scene_id: captchaForm.aliyun_scene_id,
      aliyun_prefix: captchaForm.aliyun_prefix,
      aliyun_region: captchaForm.aliyun_region,
      ...(captchaForm.aliyun_access_key_id ? { aliyun_access_key_id: captchaForm.aliyun_access_key_id } : {}),
      ...(captchaForm.aliyun_access_key_secret ? { aliyun_access_key_secret: captchaForm.aliyun_access_key_secret } : {}),
    })
    hydrateSecurityForm(updated)
    appStore.showSuccess(t('subsiteAdmin.security.captcha.saveSuccess'))
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    savingSecurityCaptcha.value = false
  }
}

async function handleSaveSecurityOAuth() {
  savingSecurityOAuth.value = true
  try {
    const oauthProviders: Record<string, UpdateSubsiteOAuthProviderItem> = {}
    for (const key of SUBSITE_OAUTH_PROVIDER_KEYS) {
      const f = oauthForms[key]
      if (f.mode !== 'custom') {
        oauthProviders[key] = { mode: f.mode }
        continue
      }
      if (key === 'wechat') {
        oauthProviders[key] = {
          mode: 'custom',
          open_enabled: f.open_enabled,
          open_app_id: f.open_app_id,
          ...(f.open_app_secret ? { open_app_secret: f.open_app_secret } : {}),
          mp_enabled: f.mp_enabled,
          mp_app_id: f.mp_app_id,
          ...(f.mp_app_secret ? { mp_app_secret: f.mp_app_secret } : {}),
          scopes: f.scopes,
        }
      } else if (key === 'oidc') {
        oauthProviders[key] = {
          mode: 'custom',
          client_id: f.client_id,
          ...(f.client_secret ? { client_secret: f.client_secret } : {}),
          scopes: f.scopes,
          provider_name: f.provider_name,
          issuer_url: f.issuer_url,
          discovery_url: f.discovery_url,
          authorize_url: f.authorize_url,
          token_url: f.token_url,
          userinfo_url: f.userinfo_url,
          jwks_url: f.jwks_url,
          token_auth_method: f.token_auth_method,
          use_pkce: f.use_pkce,
          validate_id_token: f.validate_id_token,
          allowed_signing_algs: f.allowed_signing_algs,
          clock_skew_seconds: Number(f.clock_skew_seconds || 0),
          require_email_verified: f.require_email_verified,
          userinfo_email_path: f.userinfo_email_path,
          userinfo_id_path: f.userinfo_id_path,
          userinfo_username_path: f.userinfo_username_path,
        }
      } else {
        oauthProviders[key] = {
          mode: 'custom',
          client_id: f.client_id,
          ...(f.client_secret ? { client_secret: f.client_secret } : {}),
          scopes: f.scopes,
          ...(key === 'linuxdo' && f.token_auth_method ? { token_auth_method: f.token_auth_method } : {}),
          ...(key === 'dingtalk'
            ? {
                corp_restriction_policy: f.corp_restriction_policy,
                internal_corp_id: f.internal_corp_id,
              }
            : {}),
        }
      }
    }

    const updated = await subsiteAdminAPI.updateSecurityOAuth({
      oauth_providers: oauthProviders,
    })
    hydrateSecurityForm(updated)
    appStore.showSuccess(t('subsiteAdmin.security.oauth.saveSuccess'))
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    savingSecurityOAuth.value = false
  }
}

async function handleSaveSecuritySMTP() {
  savingSecuritySMTP.value = true
  try {
    const isCloudflare = smtpForm.smtp_provider === 'cloudflare'
    const emailVerifyEnabled = smtpForm.smtp_mode === 'disabled' ? false : smtpForm.email_verify_enabled
    const updated = await subsiteAdminAPI.updateSecuritySMTP(
      isCloudflare
        ? {
            smtp_mode: smtpForm.smtp_mode,
            smtp_provider: 'cloudflare',
            smtp_cloudflare_account_id: smtpForm.smtp_cloudflare_account_id,
            smtp_from_email: smtpForm.smtp_from_email,
            smtp_from_name: smtpForm.smtp_from_name,
            email_verify_enabled: emailVerifyEnabled,
            ...(smtpForm.cloudflare_api_token ? { smtp_password: smtpForm.cloudflare_api_token } : {}),
          }
        : {
            smtp_mode: smtpForm.smtp_mode,
            smtp_provider: 'smtp',
            smtp_host: smtpForm.smtp_host,
            smtp_port: Number(smtpForm.smtp_port || 587),
            smtp_username: smtpForm.smtp_username,
            smtp_from_email: smtpForm.smtp_from_email,
            smtp_from_name: smtpForm.smtp_from_name,
            smtp_use_tls: smtpForm.smtp_use_tls,
            email_verify_enabled: emailVerifyEnabled,
            ...(smtpForm.smtp_password ? { smtp_password: smtpForm.smtp_password } : {}),
          },
    )
    hydrateSecurityForm(updated)
    appStore.showSuccess(t('subsiteAdmin.security.smtp.saveSuccess'))
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    savingSecuritySMTP.value = false
  }
}

async function handleTestSecuritySMTP() {
  testingSecuritySMTP.value = true
  try {
    const isCloudflare = smtpForm.smtp_provider === 'cloudflare'
    await subsiteAdminAPI.testSecuritySMTP(
      isCloudflare
        ? {
            smtp_provider: 'cloudflare',
            smtp_cloudflare_account_id: smtpForm.smtp_cloudflare_account_id,
            smtp_from_email: smtpForm.smtp_from_email,
            smtp_from_name: smtpForm.smtp_from_name,
            ...(smtpForm.cloudflare_api_token ? { smtp_password: smtpForm.cloudflare_api_token } : {}),
            ...(smtpForm.test_email ? { to_email: smtpForm.test_email } : {}),
          }
        : {
            smtp_provider: 'smtp',
            smtp_host: smtpForm.smtp_host,
            smtp_port: Number(smtpForm.smtp_port || 587),
            smtp_username: smtpForm.smtp_username,
            smtp_from_email: smtpForm.smtp_from_email,
            smtp_from_name: smtpForm.smtp_from_name,
            smtp_use_tls: smtpForm.smtp_use_tls,
            ...(smtpForm.smtp_password ? { smtp_password: smtpForm.smtp_password } : {}),
            ...(smtpForm.test_email ? { to_email: smtpForm.test_email } : {}),
          },
    )
    appStore.showSuccess(t('subsiteAdmin.security.smtp.testSuccess'))
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    testingSecuritySMTP.value = false
  }
}

function copyOAuthCallbackUrl(url: string) {
  if (!url) return
  void copyToClipboard(url, t('subsiteAdmin.security.oauth.copyCallbackSuccess'))
}

defineExpose({
  ensureLoaded,
  reload: loadSecurityConfig,
})
</script>
