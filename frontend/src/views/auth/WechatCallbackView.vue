<template>
  <AuthLayout>
    <div class="space-y-6">
      <div class="text-center">
        <h2 class="text-2xl font-bold text-highlighted">
          {{ t('auth.oidc.callbackTitle', { providerName }) }}
        </h2>
        <p class="mt-2 text-sm text-muted">
          {{
            isProcessing
              ? t('auth.oidc.callbackProcessing', { providerName })
              : t('auth.oidc.callbackHint')
          }}
        </p>
      </div>

      <transition name="fade">
        <div
          v-if="
            needsInvitation ||
            needsChooser ||
            needsAdoptionConfirmation ||
            needsCreateAccount ||
            needsBindLogin ||
            needsTotpChallenge
          "
          class="space-y-4"
        >
          <div
            v-if="adoptionRequired && (suggestedDisplayName || suggestedAvatarUrl)"
            class="rounded-xl border border-default bg-muted p-4"
          >
            <div class="space-y-3">
              <div class="space-y-1">
                <p class="text-sm font-medium text-highlighted">
                  {{ t('auth.oauthFlow.profileDetailsTitle', { providerName }) }}
                </p>
                <p class="text-xs text-muted">
                  {{ t('auth.oauthFlow.profileDetailsDescription', { providerName }) }}
                </p>
              </div>

              <label
                v-if="suggestedDisplayName"
                class="flex min-h-11 cursor-pointer items-start gap-3 rounded-lg border border-default bg-default p-3 text-sm"
              >
                <input v-model="adoptDisplayName" type="checkbox" class="mt-1 h-4 w-4 shrink-0 accent-primary" />
                <span class="min-w-0 flex-1 space-y-1">
                  <span class="block font-medium text-highlighted">
                    {{ t('auth.oauthFlow.useDisplayName') }}
                  </span>
                  <span class="block wrap-anywhere text-muted">
                    {{ suggestedDisplayName }}
                  </span>
                </span>
              </label>

              <label
                v-if="suggestedAvatarUrl"
                class="flex min-h-11 cursor-pointer items-start gap-3 rounded-lg border border-default bg-default p-3 text-sm"
              >
                <input v-model="adoptAvatar" type="checkbox" class="mt-1 h-4 w-4 shrink-0 accent-primary" />
                <img
                  :src="suggestedAvatarUrl"
                  :alt="t('auth.oauthFlow.avatarAlt', { providerName })"
                  class="h-10 w-10 shrink-0 rounded-full border border-default object-cover"
                />
                <span class="min-w-0 flex-1 space-y-1">
                  <span class="block font-medium text-highlighted">
                    {{ t('auth.oauthFlow.useAvatar') }}
                  </span>
                  <span class="block wrap-anywhere text-muted">
                    {{ suggestedAvatarUrl }}
                  </span>
                </span>
              </label>
            </div>
          </div>

          <template v-if="needsInvitation">
            <p class="text-sm text-default">
              {{ t('auth.oidc.invitationRequired', { providerName }) }}
            </p>
            <div>
              <input
                v-model="invitationCode"
                type="text"
                class="input w-full"
                :placeholder="t('auth.invitationCodePlaceholder')"
                :disabled="isSubmitting"
                @keyup.enter="handleSubmitInvitation"
              />
            </div>
            <button
              type="button"
              class="btn btn-primary w-full"
              :disabled="isSubmitting || !invitationCode.trim()"
              @click="handleSubmitInvitation"
            >
              {{
                isSubmitting
                  ? t('auth.oidc.completing')
                : t('auth.oidc.completeRegistration')
              }}
            </button>

            <div
              class="rounded-xl border border-default bg-muted p-4"
            >
              <div class="space-y-3">
                <div class="space-y-1">
                  <p class="text-sm font-medium text-highlighted">
                    {{ t('auth.alreadyHaveAccount') }}
                  </p>
                  <p class="text-xs text-muted">
                    {{
                      hasCurrentAuthToken
                        ? t('auth.oauthFlow.bindCurrentAccountDescription', { providerName })
                        : t('auth.oauthFlow.signInThenBindDescription', { providerName })
                    }}
                  </p>
                </div>

                <input
                  v-if="!hasCurrentAuthToken"
                  v-model="existingAccountEmail"
                  data-testid="existing-account-email"
                  type="email"
                  class="input w-full"
                  :placeholder="t('auth.emailPlaceholder')"
                  :disabled="isSubmitting"
                />

                <button
                  data-testid="existing-account-submit"
                  type="button"
                  class="btn btn-secondary w-full"
                  :disabled="isSubmitting"
                  @click="handleExistingAccountBinding"
                >
                  {{ hasCurrentAuthToken ? t('auth.oauthFlow.bindCurrentAccount') : t('auth.signIn') }}
                </button>
              </div>
            </div>
          </template>

          <template v-else-if="needsChooser">
            <div
              class="rounded-xl border border-default bg-muted p-4"
            >
              <div class="space-y-4">
                <div class="space-y-1">
                  <p class="text-sm font-medium text-highlighted">
                    {{ t('auth.oauthFlow.chooseHowToContinue') }}
                  </p>
                  <p class="text-xs text-muted">
                    {{ t('auth.oauthFlow.chooseAccountActionHint') }}
                  </p>
                </div>

                <button
                  data-testid="wechat-choice-bind-existing"
                  type="button"
                  class="btn btn-primary w-full"
                  :disabled="isSubmitting"
                  @click="switchToBindLoginMode()"
                >
                  {{ t('auth.oauthFlow.bindExistingAccount') }}
                </button>

                <button
                  data-testid="wechat-choice-create-account"
                  type="button"
                  class="btn btn-secondary w-full"
                  :disabled="isSubmitting"
                  @click="switchToCreateAccountMode()"
                >
                  {{ t('auth.oauthFlow.createNewAccount') }}
                </button>
              </div>
            </div>
          </template>

          <template v-else-if="needsAdoptionConfirmation">
            <p class="text-sm text-default">
              {{ t('auth.oauthFlow.reviewProfileBeforeContinue', { providerName }) }}
            </p>
            <button type="button" class="btn btn-primary w-full" :disabled="isSubmitting" @click="handleContinueLogin">
              {{ isSubmitting ? t('common.processing') : t('auth.continue') }}
            </button>
          </template>

          <template v-else-if="needsCreateAccount">
            <p class="text-sm text-default">
              {{ t('auth.oauthFlow.createAccountHint') }}
            </p>
            <PendingOAuthCreateAccountForm
              test-id-prefix="wechat"
              :initial-email="pendingAccountEmail"
              :is-submitting="isSubmitting"
              :error-message="accountActionError"
              @submit="handleCreateAccount"
              @switch-to-bind="switchToBindLoginMode"
            />
            <button
              v-if="showBackToChooser"
              type="button"
              class="btn btn-secondary w-full"
              :disabled="isSubmitting"
              @click="switchToCreateAccountMode()"
            >
              {{ t('auth.oauthFlow.createNewAccount') }}
            </button>
          </template>

          <template v-else-if="needsBindLogin">
            <p class="text-sm text-default">
              {{ t('auth.oauthFlow.bindSignInToExistingAccount', { providerName }) }}
            </p>
            <div
              v-if="hasCurrentAuthToken"
              class="rounded-xl border border-default bg-muted p-4"
            >
              <div class="space-y-3">
                <div class="space-y-1">
                  <p class="text-sm font-medium text-highlighted">
                    {{ t('auth.oauthFlow.bindCurrentAccountTitle') }}
                  </p>
                  <p class="text-xs text-muted">
                    {{ t('auth.oauthFlow.bindCurrentAccountDescription', { providerName }) }}
                  </p>
                </div>

                <button
                  data-testid="existing-account-submit"
                  type="button"
                  class="btn btn-primary w-full"
                  :disabled="isSubmitting"
                  @click="handleBindCurrentAccount"
                >
                  {{ isSubmitting ? t('common.processing') : t('auth.oauthFlow.bindCurrentAccount') }}
                </button>
              </div>
            </div>
            <div v-else class="space-y-3">
              <input
                v-model="bindLoginEmail"
                data-testid="wechat-bind-login-email"
                type="email"
                class="input w-full"
                :placeholder="t('auth.emailPlaceholder')"
                :disabled="isSubmitting"
                @keyup.enter="handleBindLogin"
              />
              <input
                v-model="bindLoginPassword"
                data-testid="wechat-bind-login-password"
                type="password"
                class="input w-full"
                :placeholder="t('auth.passwordPlaceholder')"
                :disabled="isSubmitting"
                @keyup.enter="handleBindLogin"
              />
              <div v-if="bindCaptchaEnabled" class="space-y-2">
                <CaptchaChallenge
                  ref="bindCaptchaRef"
                  :site-key="bindTurnstileSiteKey"
                  :turnstile-enabled="bindTurnstileEnabled"
                  :turnstile-site-key="bindTurnstileSiteKey"
                  :tencent-enabled="bindTencentCaptchaEnabled"
                  :tencent-app-id="bindTencentCaptchaAppId"
                  :tencent-region="bindTencentCaptchaRegion"
                  :aliyun-enabled="bindAliyunCaptchaEnabled"
                  :aliyun-scene-id="bindAliyunCaptchaSceneId"
                  :aliyun-prefix="bindAliyunCaptchaPrefix"
                  :aliyun-region="bindAliyunCaptchaRegion"
                  @verify="onBindCaptchaVerify"
                  @expire="onBindCaptchaExpire"
                  @error="onBindCaptchaError"
                />
              </div>
              <button
                type="button"
                data-testid="wechat-bind-login-submit"
                class="btn btn-primary w-full"
                :disabled="isSubmitting || !bindLoginEmail.trim() || !bindLoginPassword || (bindTurnstileReady && !bindCaptchaToken)"
                @click="handleBindLogin"
              >
                {{ isSubmitting ? t('common.processing') : t('auth.oauthFlow.logInAndBind') }}
              </button>
            </div>
            <button
              v-if="showBackToChooser"
              type="button"
              class="btn btn-secondary w-full"
              :disabled="isSubmitting"
              @click="switchToCreateAccountMode()"
            >
              {{ t('auth.oauthFlow.createNewAccount') }}
            </button>
          </template>

          <template v-else-if="needsTotpChallenge">
            <template v-if="twoFactorNextFactor === 'passkey'">
              <PasskeyFactorPane
                :supported="passkeySupported"
                :verifying="passkeyVerifying"
                :user-email-masked="totpUserEmailMasked"
                @verify="handlePasskeyFactorVerify"
              />
            </template>
            <template v-else>
              <p class="text-sm text-default">
                {{
                  t('auth.oauthFlow.totpHint', {
                    providerName,
                    account: totpUserEmailMasked || t('auth.oauthFlow.yourAccount')
                  })
                }}
              </p>
              <div class="space-y-3">
                <input
                  v-model="totpCode"
                  data-testid="wechat-bind-login-totp"
                  type="text"
                  inputmode="numeric"
                  maxlength="6"
                  class="input w-full"
                  placeholder="123456"
                  :disabled="isSubmitting"
                  @keyup.enter="handleSubmitTotpChallenge"
                />
                <button
                  type="button"
                  data-testid="wechat-bind-login-totp-submit"
                  class="btn btn-primary w-full"
                  :disabled="isSubmitting || totpCode.trim().length !== 6"
                  @click="handleSubmitTotpChallenge"
                >
                  {{ isSubmitting ? t('common.processing') : t('auth.oauthFlow.verifyAndContinue') }}
                </button>
              </div>
            </template>
          </template>
        </div>
      </transition>
    </div>
  </AuthLayout>
</template>

<script setup lang="ts">
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import AuthLayout from '@/components/layout/AuthLayout.vue'
import PendingOAuthCreateAccountForm, {
  type PendingOAuthCreateAccountPayload
} from '@/components/auth/PendingOAuthCreateAccountForm.vue'
import PasskeyFactorPane from '@/components/auth/PasskeyFactorPane.vue'
import CaptchaChallenge from '@/components/CaptchaChallenge.vue'
import { apiClient } from '@/api/client'
import { sanitizeInternalRedirectPath } from '@/utils/url'
import { useAuthStore, useAppStore } from '@/stores'
import {
  completeWeChatOAuthRegistration,
  exchangeOAuthLoginCode,
  exchangePendingOAuthCompletion,
  getAuthToken,
  getPublicSettings,
  hasExplicitWeChatOAuthCapabilities,
  getOAuthCompletionKind,
  isOAuthLoginCompletion,
  isSubsiteCustomOAuthProvider,
  isTotp2FARequired,
  login2FA,
  login2FAPasskeyFinish,
  prepareOAuthBindAccessTokenCookie,
  persistOAuthTokenContext,
  resolveWeChatOAuthStartStrict,
  type OAuthAdoptionDecision,
  type OAuthTokenResponse,
  type PendingOAuthExchangeResponse
} from '@/api/auth'
import { passkeyAPI } from '@/api/passkey'
import {
  clearAllAffiliateReferralCodes,
  loadOAuthAffiliateCode,
  oauthAffiliatePayload
} from '@/utils/oauthAffiliate'
import {
  completeSubsiteHandoffIfNeeded,
  consumeOAuthFragment,
  hasSubsiteHandoffTarget,
  maybePerformSubsiteHandoff
} from '@/utils/oauthCallback'
import { resolveOAuthFragmentSecurityError } from '@/utils/subsiteSecurityErrors'
import { isStepUpCancelled } from '@/utils/stepUpErrors'

const route = useRoute()
const router = useRouter()
const { t } = useI18n()

const authStore = useAuthStore()
const appStore = useAppStore()

const isProcessing = ref(true)
const errorMessage = ref('')
const needsInvitation = ref(false)
const needsChooser = ref(false)
const invitationCode = ref('')
const isSubmitting = ref(false)
const invitationError = ref('')
const redirectTo = ref('/dashboard')
const adoptionRequired = ref(false)
const suggestedDisplayName = ref('')
const suggestedAvatarUrl = ref('')
const existingAccountEmail = ref('')
const adoptDisplayName = ref(true)
const adoptAvatar = ref(true)
const needsAdoptionConfirmation = ref(false)
const pendingAccountAction = ref<'none' | 'choice' | 'create_account' | 'bind_login'>('none')
const pendingAccountEmail = ref('')
const bindLoginEmail = ref('')
const bindLoginPassword = ref('')
const legacyPendingOAuthToken = ref('')
const accountActionError = ref('')
const needsTotpChallenge = ref(false)
const totpTempToken = ref('')
const totpCode = ref('')
const totpError = ref('')
const totpUserEmailMasked = ref('')
const twoFactorNextFactor = ref<'totp' | 'passkey'>('totp')
const passkeySessionToken = ref('')
const passkeyOptions = ref<{ publicKey: Record<string, unknown> } | undefined>(undefined)
const passkeyVerifying = ref(false)
const passkeySupported = computed(() => passkeyAPI.isSupported())
const pendingSubsiteDomain = ref('')
const bindCaptchaRef = ref<InstanceType<typeof CaptchaChallenge> | null>(null)
const bindCaptchaSettingsLoaded = ref(false)
const bindTurnstileEnabled = ref(false)
const bindTurnstileSiteKey = ref('')
const bindTencentCaptchaEnabled = ref(false)
const bindTencentCaptchaAppId = ref('')
const bindTencentCaptchaRegion = ref('cn')
const bindAliyunCaptchaEnabled = ref(false)
const bindAliyunCaptchaSceneId = ref('')
const bindAliyunCaptchaPrefix = ref('')
const bindAliyunCaptchaRegion = ref('cn')
const bindCaptchaToken = ref('')
const bindTencentRandstr = ref('')
const bindTurnstileReady = computed(
  () => bindTurnstileEnabled.value && Boolean(bindTurnstileSiteKey.value)
)
const bindActionCaptchaEnabled = computed(
  () =>
    (bindTencentCaptchaEnabled.value && Boolean(bindTencentCaptchaAppId.value)) ||
    (bindAliyunCaptchaEnabled.value && Boolean(bindAliyunCaptchaSceneId.value) && Boolean(bindAliyunCaptchaPrefix.value))
)
const bindCaptchaEnabled = computed(
  () => bindTurnstileReady.value || bindActionCaptchaEnabled.value
)
const bindSuccessMessage = t('profile.authBindings.bindSuccess')

const providerName = t('auth.wechatProviderName')
const showBackToChooser = computed(
  () => pendingAccountAction.value === 'create_account' || pendingAccountAction.value === 'bind_login'
)
const needsCreateAccount = computed(() => pendingAccountAction.value === 'create_account')
const needsBindLogin = computed(() => pendingAccountAction.value === 'bind_login')
const hasCurrentAuthToken = computed(() => Boolean(getAuthToken()) || authStore.isAuthenticated)

let bindCaptchaSettingsPromise: Promise<boolean> | null = null

async function loadBindCaptchaSettings(): Promise<boolean> {
  if (bindCaptchaSettingsLoaded.value) return true
  if (bindCaptchaSettingsPromise) return bindCaptchaSettingsPromise
  bindCaptchaSettingsPromise = (async () => {
    try {
      const settings = appStore.cachedPublicSettings ?? (await getPublicSettings())
      if (!settings) {
        bindCaptchaSettingsLoaded.value = false
        return false
      }
      bindTurnstileEnabled.value = Boolean(settings.turnstile_enabled)
      bindTurnstileSiteKey.value = settings.turnstile_site_key || ''
      bindTencentCaptchaEnabled.value = Boolean(settings.tencent_captcha_enabled)
      bindTencentCaptchaAppId.value = settings.tencent_captcha_app_id || ''
      bindTencentCaptchaRegion.value = settings.tencent_captcha_region || 'cn'
      bindAliyunCaptchaEnabled.value = Boolean(settings.aliyun_captcha_enabled)
      bindAliyunCaptchaSceneId.value = settings.aliyun_captcha_scene_id || ''
      bindAliyunCaptchaPrefix.value = settings.aliyun_captcha_prefix || ''
      bindAliyunCaptchaRegion.value = settings.aliyun_captcha_region || 'cn'
      bindCaptchaSettingsLoaded.value = true
      return true
    } catch {
      bindCaptchaSettingsLoaded.value = false
      return false
    } finally {
      bindCaptchaSettingsPromise = null
    }
  })()
  return bindCaptchaSettingsPromise
}

watch(needsBindLogin, active => {
  if (active) {
    void loadBindCaptchaSettings()
  }
}, { immediate: true })

function onBindCaptchaVerify(token: string, randstr = '') {
  bindCaptchaToken.value = token
  bindTencentRandstr.value = randstr
}

function onBindCaptchaExpire() {
  bindCaptchaToken.value = ''
  bindTencentRandstr.value = ''
}

function onBindCaptchaError() {
  bindCaptchaToken.value = ''
  bindTencentRandstr.value = ''
}

function resetBindCaptcha() {
  bindCaptchaToken.value = ''
  bindTencentRandstr.value = ''
  bindCaptchaRef.value?.reset()
}

watch(invitationError, value => {
  if (value) {
    appStore.showError(value)
  }
})

watch(accountActionError, value => {
  if (value) {
    appStore.showError(value)
  }
})

watch(totpError, value => {
  if (value) {
    appStore.showError(value)
  }
})

function reportCallbackError(message: string) {
  if (!message) return
  errorMessage.value = message
  appStore.showError(message)
}

type PendingWeChatCompletion = PendingOAuthExchangeResponse & {
  step?: string
  status?: string
  state?: string
  pending_email?: string
  resolved_email?: string
  existing_account_email?: string
  email?: string
  intent?: string
  requires_2fa?: boolean
  temp_token?: string
  user_email_masked?: string
  required_factors?: string[]
  passed_factors?: string[]
  next_factor?: string
  passkey_session_token?: string
  passkey_options?: { publicKey: Record<string, unknown> }
}

function persistPendingAuthSession(redirect?: string) {
  authStore.setPendingAuthSession({
    token: '',
    token_field: 'pending_oauth_token',
    provider: 'wechat',
    redirect: sanitizeRedirectPath(redirect || redirectTo.value)
  })
}

function clearPendingAuthSession() {
  authStore.clearPendingAuthSession()
}

function parseFragmentParams(): URLSearchParams {
  return consumeOAuthFragment()
}

function readLegacyFragmentLogin(params: URLSearchParams): OAuthTokenResponse | null {
  const accessToken = params.get('access_token')?.trim() || ''
  const sessionManaged = params.get('session_managed') === '1'
  if (!accessToken && !sessionManaged) {
    return null
  }

  const completion: OAuthTokenResponse = {
    access_token: accessToken,
    ...(sessionManaged ? { session_managed: true } : {})
  }
  const refreshToken = params.get('refresh_token')?.trim() || ''
  if (refreshToken) {
    completion.refresh_token = refreshToken
  }
  const expiresIn = Number.parseInt(params.get('expires_in')?.trim() || '', 10)
  if (Number.isFinite(expiresIn) && expiresIn > 0) {
    completion.expires_in = expiresIn
  }
  const tokenType = params.get('token_type')?.trim() || ''
  if (tokenType) {
    completion.token_type = tokenType
  }
  return completion
}

function sanitizeRedirectPath(path: unknown): string {
  return sanitizeInternalRedirectPath(path, '/dashboard')
}

async function ensurePublicSettingsLoaded(): Promise<void> {
  if (hasExplicitWeChatOAuthCapabilities(appStore.cachedPublicSettings)) {
    return
  }

  if (appStore.publicSettingsLoaded) {
    return
  }

  await appStore.fetchPublicSettings()
}

function resolveConfiguredWeChatOAuthMode(): 'open' | 'mp' | null {
  if (!hasExplicitWeChatOAuthCapabilities(appStore.cachedPublicSettings)) {
    return null
  }

  return resolveWeChatOAuthStartStrict(appStore.cachedPublicSettings).mode
}

function resolveWeChatOAuthUnavailableMessage(): string {
  const resolved = resolveWeChatOAuthStartStrict(appStore.cachedPublicSettings)

  switch (resolved.unavailableReason) {
    case 'capability_unknown':
      return t('auth.oauthFlow.wechatAvailabilityUnknown')
    case 'external_browser_required':
      return t('auth.oauthFlow.wechatSystemBrowserOnly')
    case 'wechat_browser_required':
      return t('auth.oauthFlow.wechatBrowserOnly')
    case 'native_app_required':
      return 'This WeChat sign-in flow is only available from the native mobile app.'
    case 'not_configured':
      return t('auth.oauthFlow.wechatNotConfigured')
    default:
      return t('auth.loginFailed')
  }
}

function resolveRuntimeWeChatOAuthMode(): 'open' | 'mp' {
  if (typeof navigator === 'undefined') {
    return 'open'
  }
  return /MicroMessenger/i.test(navigator.userAgent) ? 'mp' : 'open'
}

function normalizeWeChatOAuthMode(value: unknown): 'open' | 'mp' | null {
  return value === 'open' || value === 'mp' ? value : null
}

function resolveRequestedWeChatOAuthMode(): 'open' | 'mp' | null {
  const configuredMode = resolveConfiguredWeChatOAuthMode()
  if (configuredMode) {
    return configuredMode
  }

  const queryMode = normalizeWeChatOAuthMode(route.query.mode)
  if (queryMode) {
    return queryMode
  }

  return resolveRuntimeWeChatOAuthMode()
}

function resolveRedirectTarget(): string {
  const fallback = sanitizeRedirectPath(redirectTo.value)
  return sanitizeInternalRedirectPath(route.query.redirect, fallback)
}

function resolveWeChatStartURL(intent: 'bind_current_user' | 'adopt_existing_user_by_email'): string | null {
  const apiBase = (import.meta.env.VITE_API_BASE_URL as string | undefined) || '/api/v1'
  const normalized = apiBase.replace(/\/$/, '')
  const mode = resolveRequestedWeChatOAuthMode()
  if (!mode) {
    return null
  }
  const params = new URLSearchParams({
    mode,
    redirect: resolveRedirectTarget(),
    intent,
  })

  return `${normalized}/auth/oauth/wechat/bind/start?${params.toString()}`
}

function buildExistingAccountResumePath(): string | null {
  const mode = resolveRequestedWeChatOAuthMode()
  if (!mode) {
    return null
  }

  const params = new URLSearchParams({
    wechat_bind_existing: '1',
    redirect: resolveRedirectTarget(),
    mode,
  })

  const email = existingAccountEmail.value.trim()
  if (email) {
    params.set('email', email)
  }

  return `/auth/wechat/callback?${params.toString()}`
}

function currentAdoptionDecision(): OAuthAdoptionDecision {
  return {
    adoptDisplayName: adoptDisplayName.value,
    adoptAvatar: adoptAvatar.value
  }
}

function resolveResumeEmail(): string {
  return typeof route.query.email === 'string' ? route.query.email.trim() : ''
}

function serializeAdoptionDecision(decision: OAuthAdoptionDecision): Record<string, boolean> {
  const payload: Record<string, boolean> = {}
  if (typeof decision.adoptDisplayName === 'boolean') {
    payload.adopt_display_name = decision.adoptDisplayName
  }
  if (typeof decision.adoptAvatar === 'boolean') {
    payload.adopt_avatar = decision.adoptAvatar
  }
  return payload
}

function isCrossOriginURL(targetURL: string, currentOrigin: string): boolean {
  if (!targetURL) {
    return false
  }
  if (targetURL.startsWith('/') && !targetURL.startsWith('//')) {
    return false
  }
  if (!currentOrigin) {
    return true
  }
  try {
    return new URL(targetURL, currentOrigin).origin !== currentOrigin
  } catch {
    return true
  }
}

async function handleBindCurrentAccount() {
  const brokerOrigin = appStore.oauthBrokerOrigin
  let currentOrigin = typeof window !== 'undefined' ? window.location?.origin || '' : ''
  if (!currentOrigin && typeof window !== 'undefined' && window.location?.href) {
    try {
      currentOrigin = new URL(window.location.href).origin
    } catch {
      currentOrigin = ''
    }
  }
  const unavailableMessage = resolveConfiguredWeChatOAuthMode() === null
    ? resolveWeChatOAuthUnavailableMessage()
    : ''
  const startURL = resolveWeChatStartURL('bind_current_user')
  const startIsCrossOrigin = startURL ? isCrossOriginURL(startURL, currentOrigin) : false

  const isSubsiteContext = Boolean(appStore.isSubsite || (appStore.subsiteId ?? 0) > 0)
  const isCustomSubsiteProvider = isSubsiteCustomOAuthProvider('wechat', {
    tenant_isolated: isSubsiteContext,
    subsite_id: appStore.subsiteId,
    oauth_providers: appStore.oauthCustomProviders,
    oauth_custom_providers: appStore.cachedPublicSettings?.oauth_custom_providers
  })
  const allowCustomSameOrigin = isCustomSubsiteProvider && !startIsCrossOrigin
  const isCrossOriginSubsite =
    !allowCustomSameOrigin &&
    isSubsiteContext &&
    (startIsCrossOrigin || (Boolean(brokerOrigin) && (!currentOrigin || brokerOrigin !== currentOrigin)))
  if (isCrossOriginSubsite) {
    reportCallbackError(t('profile.authBindings.bindUnsupported'))
    isProcessing.value = false
    return
  }

  if (!startURL) {
    reportCallbackError(unavailableMessage || resolveWeChatOAuthUnavailableMessage())
    isProcessing.value = false
    return
  }

  try {
    await prepareOAuthBindAccessTokenCookie()
    window.location.href = startURL
  } catch (e: unknown) {
    isProcessing.value = false
    if (isStepUpCancelled(e)) return
    reportCallbackError(getRequestErrorMessage(e, t('auth.loginFailed')))
  }
}

async function handleExistingAccountBinding() {
  if (getAuthToken() || authStore.isAuthenticated) {
    await handleBindCurrentAccount()
    return
  }

  const resumePath = buildExistingAccountResumePath()
  if (!resumePath) {
    reportCallbackError(resolveWeChatOAuthUnavailableMessage())
    return
  }

  const params = new URLSearchParams({
    redirect: resumePath,
  })
  const email = existingAccountEmail.value.trim()
  if (email) {
    params.set('email', email)
  }
  await router.replace(`/login?${params.toString()}`)
}

function applyAdoptionSuggestionState(completion: PendingOAuthExchangeResponse) {
  adoptionRequired.value = completion.adoption_required === true
  suggestedDisplayName.value = completion.suggested_display_name || ''
  suggestedAvatarUrl.value = completion.suggested_avatar_url || ''

  if (!suggestedDisplayName.value) {
    adoptDisplayName.value = false
  }
  if (!suggestedAvatarUrl.value) {
    adoptAvatar.value = false
  }
}

function hasSuggestedProfile(completion: PendingOAuthExchangeResponse): boolean {
  return Boolean(completion.suggested_display_name || completion.suggested_avatar_url)
}

function normalizedPendingState(value: string | null | undefined): string {
  return value?.trim().toLowerCase() || ''
}

function extractPendingAccountEmail(completion: PendingWeChatCompletion): string {
  return (
    completion.pending_email ||
    completion.existing_account_email ||
    completion.resolved_email ||
    completion.email ||
    resolveResumeEmail() ||
    ''
  ).trim()
}

function resolvePendingAccountAction(
  completion: PendingWeChatCompletion
): 'none' | 'choice' | 'create_account' | 'bind_login' {
  const raw = normalizedPendingState(
    completion.step || completion.status || completion.state || completion.error || completion.intent
  )
  if (
    raw === 'choice' ||
    raw === 'choose_account_action_required' ||
    raw === 'choose_account_action' ||
    raw === 'choose_account' ||
    raw === 'choose'
  ) {
    return 'choice'
  }
  if (raw === 'email_required' || raw === 'create_account_required' || raw === 'create_account') {
    return 'create_account'
  }
  if (
    raw === 'existing_account' ||
    raw === 'existing_account_required' ||
    raw === 'existing_account_binding_required' ||
    raw === 'adopt_existing_user_by_email' ||
    raw === 'bind_login_required' ||
    raw === 'bind_login'
  ) {
    return 'bind_login'
  }
  return 'none'
}

function applyPendingAccountAction(completion: PendingWeChatCompletion) {
  const action = resolvePendingAccountAction(completion)
  pendingAccountAction.value = action
  accountActionError.value = ''
  needsChooser.value = false
  needsTotpChallenge.value = false
  totpTempToken.value = ''
  totpCode.value = ''
  totpError.value = ''
  totpUserEmailMasked.value = ''

  const email = extractPendingAccountEmail(completion)
  pendingAccountEmail.value = email
  if (action === 'create_account') {
    return
  }

  if (action === 'bind_login') {
    bindLoginEmail.value = email
    bindLoginPassword.value = ''
    return
  }

  if (action === 'choice') {
    needsChooser.value = true
    bindLoginPassword.value = ''
    return
  }
}

function applyTotpChallenge(completion: PendingWeChatCompletion): boolean {
  if (completion.subsite_domain?.trim()) {
    pendingSubsiteDomain.value = completion.subsite_domain.trim().toLowerCase()
  }
  if (completion.requires_2fa !== true || !completion.temp_token) {
    return false
  }
  const required = completion.required_factors?.length ? completion.required_factors : ['totp']
  const passed = completion.passed_factors ?? []
  const next = completion.next_factor || required.find(factor => !passed.includes(factor)) || 'totp'

  pendingAccountAction.value = 'none'
  needsChooser.value = false
  needsInvitation.value = false
  needsAdoptionConfirmation.value = false
  needsTotpChallenge.value = true
  totpTempToken.value = completion.temp_token
  totpCode.value = ''
  totpError.value = ''
  totpUserEmailMasked.value = completion.user_email_masked || ''
  twoFactorNextFactor.value = next === 'passkey' ? 'passkey' : 'totp'
  passkeySessionToken.value = completion.passkey_session_token || ''
  passkeyOptions.value = completion.passkey_options
  isProcessing.value = false
  return true
}

function switchToBindLoginMode(nextEmail?: string) {
  pendingAccountAction.value = 'bind_login'
  needsChooser.value = false
  bindLoginEmail.value = bindLoginEmail.value.trim() || nextEmail?.trim() || pendingAccountEmail.value.trim()
  bindLoginPassword.value = ''
  accountActionError.value = ''
}

function switchToCreateAccountMode() {
  pendingAccountAction.value = 'create_account'
  needsChooser.value = false
  pendingAccountEmail.value = pendingAccountEmail.value.trim() || bindLoginEmail.value.trim()
  accountActionError.value = ''
}

function getRequestErrorMessage(error: unknown, fallback: string): string {
  const err = error as { message?: string; response?: { data?: { detail?: string; message?: string } } }
  return err.response?.data?.detail || err.response?.data?.message || err.message || fallback
}

function isCreateAccountRecoveryError(error: unknown): boolean {
  const data = (error as {
    response?: {
      data?: {
        reason?: string
        error?: string
        code?: string
        step?: string
        intent?: string
      }
    }
  }).response?.data
  const states = [data?.reason, data?.error, data?.code, data?.step, data?.intent]
    .map(value => value?.trim().toLowerCase())
    .filter((value): value is string => Boolean(value))

  return states.includes('email_exists') ||
    states.includes('bind_login_required') ||
    states.includes('bind_login') ||
    states.includes('adopt_existing_user_by_email') ||
    states.includes('existing_account_required') ||
    states.includes('existing_account_binding_required')
}

async function finalizeCompletion(completion: PendingOAuthExchangeResponse, redirect: string) {
  if (completion.subsite_domain?.trim()) {
    pendingSubsiteDomain.value = completion.subsite_domain.trim().toLowerCase()
  }
  if (maybePerformSubsiteHandoff(completion, { expectedDomain: pendingSubsiteDomain.value || undefined })) {
    clearPendingAuthSession()
    clearAllAffiliateReferralCodes()
    return
  }
  if (getOAuthCompletionKind(completion) === 'bind') {
    if (hasSubsiteHandoffTarget(completion) && completion.binding !== true) {
      throw new Error(t('auth.oidc.callbackMissingToken'))
    }
    const bindRedirect = sanitizeRedirectPath(completion.redirect || '/profile')
    clearPendingAuthSession()
    clearAllAffiliateReferralCodes()
    appStore.showSuccess(bindSuccessMessage)
    await router.replace(bindRedirect)
    return
  }

  if (!isOAuthLoginCompletion(completion)) {
    throw new Error(t('auth.oidc.callbackMissingToken'))
  }

  if (
    await completeSubsiteHandoffIfNeeded(completion, {
      fallbackSubsiteDomain: pendingSubsiteDomain.value,
      redirect
    })
  ) {
    clearPendingAuthSession()
    clearAllAffiliateReferralCodes()
    return
  }

  persistOAuthTokenContext(completion)
  await authStore.setToken(completion.access_token)
  clearAllAffiliateReferralCodes()
  appStore.showSuccess(t('auth.loginSuccess'))
  await router.replace(redirect)
}

async function finalizePendingAccountResponse(completion: PendingWeChatCompletion) {
  if (completion.subsite_domain?.trim()) {
    pendingSubsiteDomain.value = completion.subsite_domain.trim().toLowerCase()
  }
  applyAdoptionSuggestionState(completion)
  const redirect = sanitizeRedirectPath(completion.redirect || redirectTo.value)

  if (completion.error === 'invitation_required') {
    pendingAccountAction.value = 'none'
    needsInvitation.value = true
    needsAdoptionConfirmation.value = false
    isProcessing.value = false
    persistPendingAuthSession(redirect)
    return
  }

  if (applyTotpChallenge(completion)) {
    persistPendingAuthSession(redirect)
    return
  }

  applyPendingAccountAction(completion)
  if (pendingAccountAction.value !== 'none') {
    needsInvitation.value = false
    needsAdoptionConfirmation.value = false
    isProcessing.value = false
    persistPendingAuthSession(redirect)
    return
  }

  if (completion.auth_result === 'pending_session') {
    needsInvitation.value = false
    needsAdoptionConfirmation.value = false
    isProcessing.value = false
    persistPendingAuthSession(redirect)
    return
  }

  await finalizeCompletion(completion, redirect)
}

async function handleSubmitInvitation() {
  invitationError.value = ''
  if (!invitationCode.value.trim()) return

  isSubmitting.value = true
  try {
    const affCode = loadOAuthAffiliateCode()
    const decision = currentAdoptionDecision()
    const completion: PendingWeChatCompletion = legacyPendingOAuthToken.value
      ? (
          await apiClient.post<PendingWeChatCompletion>('/auth/oauth/wechat/complete-registration', {
            pending_oauth_token: legacyPendingOAuthToken.value,
            invitation_code: invitationCode.value.trim(),
            ...oauthAffiliatePayload(affCode),
            ...serializeAdoptionDecision(decision)
          })
        ).data
      : affCode
        ? await completeWeChatOAuthRegistration(invitationCode.value.trim(), decision, affCode)
        : await completeWeChatOAuthRegistration(invitationCode.value.trim(), decision)
    await finalizePendingAccountResponse(completion)
  } catch (e: unknown) {
    const err = e as { message?: string; response?: { data?: { message?: string } } }
    invitationError.value =
      err.response?.data?.message || err.message || t('auth.oidc.completeRegistrationFailed')
  } finally {
    isSubmitting.value = false
  }
}

async function handleContinueLogin() {
  isSubmitting.value = true
  try {
    const completion = await exchangePendingOAuthCompletion(currentAdoptionDecision()) as PendingWeChatCompletion
    await finalizePendingAccountResponse(completion)
  } catch (e: unknown) {
    reportCallbackError(getRequestErrorMessage(e, t('auth.loginFailed')))
    needsAdoptionConfirmation.value = false
  } finally {
    isSubmitting.value = false
  }
}

async function handleCreateAccount(payload: PendingOAuthCreateAccountPayload) {
  accountActionError.value = ''
  if (!payload.email || !payload.password) return

  isSubmitting.value = true
  try {
    const { data } = await apiClient.post<PendingWeChatCompletion>('/auth/oauth/pending/create-account', {
      email: payload.email,
      password: payload.password,
      verify_code: payload.verifyCode || undefined,
      ...(payload.turnstileToken ? { turnstile_token: payload.turnstileToken } : {}),
      ...(payload.tencentCaptchaTicket
        ? {
            tencent_captcha_ticket: payload.tencentCaptchaTicket,
            tencent_captcha_randstr: payload.tencentCaptchaRandstr
        }
        : {}),
      invitation_code: payload.invitationCode || undefined,
      ...oauthAffiliatePayload(payload.affCode || loadOAuthAffiliateCode()),
      ...serializeAdoptionDecision(currentAdoptionDecision())
    })
    await finalizePendingAccountResponse(data)
  } catch (e: unknown) {
    if (isCreateAccountRecoveryError(e)) {
      switchToBindLoginMode(payload.email.trim())
      return
    }
    accountActionError.value = getRequestErrorMessage(e, t('auth.loginFailed'))
  } finally {
    isSubmitting.value = false
  }
}

async function handleBindLogin() {
  accountActionError.value = ''
  const email = bindLoginEmail.value.trim()
  const password = bindLoginPassword.value
  if (!email || !password) return

  if (!bindCaptchaSettingsLoaded.value) {
    const loaded = await loadBindCaptchaSettings()
    if (!loaded) {
      accountActionError.value = t('auth.completeVerification')
      return
    }
    await nextTick()
  }

  if (bindTurnstileReady.value && !bindCaptchaToken.value) {
    accountActionError.value = t('auth.completeVerification')
    return
  }
  if (bindActionCaptchaEnabled.value) {
    const proof = await bindCaptchaRef.value?.verifyAction()
    if (!proof) return
    bindCaptchaToken.value = proof.token
    bindTencentRandstr.value = proof.randstr
  }

  isSubmitting.value = true
  try {
    const { data } = await apiClient.post<PendingWeChatCompletion>('/auth/oauth/pending/bind-login', {
      email,
      password,
      ...((bindTurnstileReady.value || bindAliyunCaptchaEnabled.value) && bindCaptchaToken.value
        ? { turnstile_token: bindCaptchaToken.value }
        : {}),
      ...(bindTencentCaptchaEnabled.value && bindCaptchaToken.value
        ? {
            tencent_captcha_ticket: bindCaptchaToken.value,
            tencent_captcha_randstr: bindTencentRandstr.value
          }
        : {}),
      ...serializeAdoptionDecision(currentAdoptionDecision())
    })
    await finalizePendingAccountResponse(data)
  } catch (e: unknown) {
    accountActionError.value = getRequestErrorMessage(e, t('auth.loginFailed'))
  } finally {
    if (bindCaptchaEnabled.value) {
      resetBindCaptcha()
    }
    isSubmitting.value = false
  }
}

async function handleSubmitTotpChallenge() {
  totpError.value = ''
  const code = totpCode.value.trim()
  if (!totpTempToken.value || code.length !== 6) return

  isSubmitting.value = true
  try {
    const loginRequest = {
      temp_token: totpTempToken.value,
      totp_code: code
    }
    const completionResponse = pendingSubsiteDomain.value
      ? await login2FA(loginRequest, { skipPersist: true })
      : await login2FA(loginRequest)
    if (isTotp2FARequired(completionResponse)) {
      applyTotpChallenge(completionResponse as PendingWeChatCompletion)
      return
    }
    const completion = completionResponse
    if (
      await completeSubsiteHandoffIfNeeded(completion, {
        fallbackSubsiteDomain: pendingSubsiteDomain.value,
        redirect: redirectTo.value
      })
    ) {
      clearPendingAuthSession()
      clearAllAffiliateReferralCodes()
      return
    }
    persistOAuthTokenContext(completion)
    await authStore.setToken(completion.access_token)
    clearPendingAuthSession()
    clearAllAffiliateReferralCodes()
    appStore.showSuccess(t('auth.loginSuccess'))
    await router.replace(redirectTo.value)
  } catch (e: unknown) {
    totpError.value = getRequestErrorMessage(e, t('auth.loginFailed'))
  } finally {
    isSubmitting.value = false
  }
}

async function handlePasskeyFactorVerify() {
  totpError.value = ''
  if (!passkeySupported.value) {
    totpError.value = t('auth.passkeyUnsupported')
    return
  }
  if (!totpTempToken.value || !passkeySessionToken.value || !passkeyOptions.value) {
    totpError.value = t('auth.passkeyFailed')
    return
  }

  passkeyVerifying.value = true
  try {
    const credential = await passkeyAPI.acceptLoginChallenge(passkeyOptions.value)
    const passkeyRequest = {
      temp_token: totpTempToken.value,
      session_token: passkeySessionToken.value,
      credential
    }
    const completion = pendingSubsiteDomain.value
      ? await login2FAPasskeyFinish(passkeyRequest, { skipPersist: true })
      : await login2FAPasskeyFinish(passkeyRequest)
    if (
      await completeSubsiteHandoffIfNeeded(completion, {
        fallbackSubsiteDomain: pendingSubsiteDomain.value,
        redirect: redirectTo.value
      })
    ) {
      clearPendingAuthSession()
      clearAllAffiliateReferralCodes()
      return
    }
    persistOAuthTokenContext(completion)
    await authStore.setToken(completion.access_token)
    clearPendingAuthSession()
    clearAllAffiliateReferralCodes()
    appStore.showSuccess(t('auth.loginSuccess'))
    await router.replace(redirectTo.value)
  } catch (e: unknown) {
    const fallback =
      e instanceof DOMException && e.name === 'NotAllowedError'
        ? t('auth.passkeyCancelled')
        : t('auth.passkeyFailed')
    totpError.value = getRequestErrorMessage(e, fallback)
  } finally {
    passkeyVerifying.value = false
  }
}

onMounted(async () => {
  try {
    await ensurePublicSettingsLoaded()
  } catch {
    // Binding recovery requires confirmed capability flags. Use the strict guard below.
  }

  if (typeof route.query.email === 'string') {
    const email = route.query.email.trim()
    existingAccountEmail.value = email
    bindLoginEmail.value = email
    pendingAccountEmail.value = email
  }

  if (route.query.wechat_bind_existing === '1') {
    if (getAuthToken() || authStore.isAuthenticated) {
      await handleBindCurrentAccount()
      return
    }

    const resumePath = buildExistingAccountResumePath()
    if (!resumePath) {
      reportCallbackError(resolveWeChatOAuthUnavailableMessage())
      isProcessing.value = false
      return
    }

    const params = new URLSearchParams({
      redirect: resumePath,
    })
    const email = existingAccountEmail.value.trim()
    if (email) {
      params.set('email', email)
    }
    await router.replace(`/login?${params.toString()}`)
    return
  }

  const params = parseFragmentParams()
  const fragmentSubsiteDomain = params.get('subsite_domain')?.trim().toLowerCase() || ''
  if (fragmentSubsiteDomain) {
    pendingSubsiteDomain.value = fragmentSubsiteDomain
  }
  const legacyLogin = readLegacyFragmentLogin(params)
  const oneTimeCode = params.get('code')?.trim() || ''
  const legacyPendingToken = params.get('pending_oauth_token')?.trim() || ''
  const error = params.get('error')
  const errorDesc = params.get('error_description') || params.get('error_message') || ''
  const redirect = sanitizeRedirectPath(
    params.get('redirect') || route.query.redirect || '/dashboard'
  )

  try {
    if (params.get('requires_2fa') === '1' && params.get('temp_token')) {
      redirectTo.value = redirect
      if (
        applyTotpChallenge({
          requires_2fa: true,
          temp_token: params.get('temp_token') || '',
          user_email_masked: params.get('user_email_masked') || '',
          required_factors: params.get('required_factors')
            ? params.get('required_factors')!.split(',').map(item => item.trim()).filter(Boolean)
            : undefined,
          next_factor: params.get('next_factor') || undefined
        } as PendingWeChatCompletion)
      ) {
        return
      }
    }

    if (oneTimeCode) {
      const exchanged = await exchangeOAuthLoginCode(oneTimeCode)
      if (
        await completeSubsiteHandoffIfNeeded(exchanged, {
          fallbackSubsiteDomain: pendingSubsiteDomain.value,
          redirect: sanitizeRedirectPath(exchanged.redirect || redirect)
        })
      ) {
        clearPendingAuthSession()
        clearAllAffiliateReferralCodes()
        return
      }
      persistOAuthTokenContext(exchanged)
      await authStore.setToken(exchanged.access_token)
      clearAllAffiliateReferralCodes()
      appStore.showSuccess(t('auth.loginSuccess'))
      await router.replace(sanitizeRedirectPath(exchanged.redirect || redirect))
      return
    }

    if (legacyLogin) {
      persistOAuthTokenContext(legacyLogin)
      await authStore.setToken(legacyLogin.access_token)
      clearAllAffiliateReferralCodes()
      appStore.showSuccess(t('auth.loginSuccess'))
      await router.replace(redirect)
      return
    }

    if (error === 'invitation_required' && legacyPendingToken) {
      legacyPendingOAuthToken.value = legacyPendingToken
      redirectTo.value = redirect
      needsInvitation.value = true
      isProcessing.value = false
      return
    }

    if (error) {
      reportCallbackError(
        resolveOAuthFragmentSecurityError(error, errorDesc, t) || errorDesc || error
      )
      isProcessing.value = false
      return
    }

    const completion = await exchangePendingOAuthCompletion() as PendingWeChatCompletion
    const completionRedirect = sanitizeRedirectPath(
      completion.redirect || route.query.redirect || '/dashboard'
    )
    applyAdoptionSuggestionState(completion)
    redirectTo.value = completionRedirect

    if (completion.error === 'invitation_required') {
      needsInvitation.value = true
      isProcessing.value = false
      persistPendingAuthSession(completionRedirect)
      return
    }

    if (applyTotpChallenge(completion)) {
      persistPendingAuthSession(completionRedirect)
      return
    }

    applyPendingAccountAction(completion)
    if (pendingAccountAction.value !== 'none') {
      isProcessing.value = false
      persistPendingAuthSession(completionRedirect)
      return
    }

    if (adoptionRequired.value && hasSuggestedProfile(completion)) {
      needsAdoptionConfirmation.value = true
      isProcessing.value = false
      persistPendingAuthSession(completionRedirect)
      return
    }

    await finalizeCompletion(completion, completionRedirect)
  } catch (e: unknown) {
    clearPendingAuthSession()
    reportCallbackError(getRequestErrorMessage(e, t('auth.loginFailed')))
    isProcessing.value = false
  }
})
</script>

<style scoped>
.fade-enter-active {
  transition:
    opacity 180ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1)),
    transform 180ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1));
}

.fade-leave-active {
  transition:
    opacity 140ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1)),
    transform 140ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1));
}

.fade-enter-from,
.fade-leave-to {
  opacity: 0;
  transform: translateY(-8px);
}

@media (prefers-reduced-motion: reduce) {
  .fade-enter-active,
  .fade-leave-active {
    transition: opacity 120ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1));
  }

  .fade-enter-from,
  .fade-leave-to {
    transform: none;
  }
}
</style>
