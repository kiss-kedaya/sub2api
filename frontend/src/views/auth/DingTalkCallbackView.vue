<template>
  <AuthLayout>
    <div class="space-y-6">
      <div class="text-center">
        <h2 class="text-2xl font-bold text-highlighted">
          {{ t('auth.dingtalk.callbackTitle') }}
        </h2>
        <p class="mt-2 text-sm text-muted">
          {{ isProcessing ? t('auth.dingtalk.callbackProcessing') : t('auth.dingtalk.callbackHint') }}
        </p>
      </div>

      <transition name="fade">
        <div
          v-if="
            needsInvitation ||
            needsAdoptionConfirmation ||
            needsChooser ||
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
              {{ t('auth.dingtalk.invitationRequired') }}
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
              {{ isSubmitting ? t('auth.dingtalk.completing') : t('auth.dingtalk.completeRegistration') }}
            </button>
          </template>

          <template v-else-if="needsAdoptionConfirmation">
            <p class="text-sm text-default">
              {{ t('auth.oauthFlow.reviewProfileBeforeContinue', { providerName }) }}
            </p>
            <button type="button" class="btn btn-primary w-full" :disabled="isSubmitting" @click="handleContinueLogin">
              {{ isSubmitting ? t('common.processing') : t('auth.continue') }}
            </button>
          </template>

          <template v-else-if="needsChooser">
            <div class="rounded-xl border border-default bg-muted p-4">
              <div class="space-y-4">
                <div class="space-y-1">
                  <p class="text-sm font-medium text-highlighted">
                    {{ t('auth.oauthFlow.chooseHowToContinue') }}
                  </p>
                  <p class="text-xs text-muted">
                    {{
                      pendingAccountEmail
                        ? t('auth.oauthFlow.suggestedEmail', { email: pendingAccountEmail })
                        : t('auth.oauthFlow.chooseAccountActionHint')
                    }}
                  </p>
                </div>

                <div class="grid gap-3 sm:grid-cols-2">
                  <button
                    type="button"
                    class="btn btn-secondary w-full"
                    :disabled="isSubmitting"
                    @click="switchToBindLoginMode()"
                  >
                    {{ t('auth.oauthFlow.bindExistingAccount') }}
                  </button>
                  <button
                    type="button"
                    class="btn btn-primary w-full"
                    :disabled="isSubmitting"
                    @click="switchToCreateAccountMode"
                  >
                    {{ t('auth.oauthFlow.createNewAccount') }}
                  </button>
                </div>
              </div>
            </div>
          </template>

          <template v-else-if="needsCreateAccount">
            <p class="text-sm text-default">
              {{ t('auth.oauthFlow.createAccountHint') }}
            </p>
            <PendingOAuthCreateAccountForm
              test-id-prefix="dingtalk"
              :initial-email="pendingAccountEmail"
              :is-submitting="isSubmitting"
              :error-message="accountActionError"
              @submit="handleCreateAccount"
              @switch-to-bind="switchToBindLoginMode"
            />
          </template>

          <template v-else-if="needsBindLogin">
            <p class="text-sm text-default">
              {{ t('auth.oauthFlow.bindLoginHint', { providerName }) }}
            </p>
            <div class="space-y-3">
              <input
                v-model="bindLoginEmail"
                data-testid="dingtalk-bind-login-email"
                type="email"
                class="input w-full"
                :placeholder="t('auth.emailPlaceholder')"
                :disabled="isSubmitting"
                @keyup.enter="handleBindLogin"
              />
              <input
                v-model="bindLoginPassword"
                data-testid="dingtalk-bind-login-password"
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
                data-testid="dingtalk-bind-login-submit"
                class="btn btn-primary w-full"
                :disabled="isSubmitting || !bindLoginEmail.trim() || !bindLoginPassword || (bindTurnstileReady && !bindCaptchaToken)"
                @click="handleBindLogin"
              >
                {{ isSubmitting ? t('common.processing') : t('auth.oauthFlow.logInAndBind') }}
              </button>
              <button
                v-if="canReturnToCreateAccount"
                type="button"
                class="btn btn-secondary w-full"
                :disabled="isSubmitting"
                @click="switchToCreateAccountMode"
              >
                {{ t('auth.oauthFlow.useDifferentEmail') }}
              </button>
            </div>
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
                  data-testid="dingtalk-bind-login-totp"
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
                  data-testid="dingtalk-bind-login-totp-submit"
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
  exchangeOAuthLoginCode,
  exchangePendingOAuthCompletion,
  getOAuthCompletionKind,
  getPublicSettings,
  isOAuthLoginCompletion,
  isTotp2FARequired,
  login2FA,
  login2FAPasskeyFinish,
  persistOAuthTokenContext,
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

const route = useRoute()
const router = useRouter()
const { t, te } = useI18n()

const authStore = useAuthStore()
const appStore = useAppStore()

const isProcessing = ref(true)
const errorMessage = ref('')

// Invitation code flow state
const needsInvitation = ref(false)
const invitationCode = ref('')
const isSubmitting = ref(false)
const invitationError = ref('')
const redirectTo = ref('/dashboard')
const adoptionRequired = ref(false)
const suggestedDisplayName = ref('')
const suggestedAvatarUrl = ref('')
const adoptDisplayName = ref(true)
const adoptAvatar = ref(true)
const needsAdoptionConfirmation = ref(false)
const pendingAccountAction = ref<'none' | 'choose_account_action' | 'create_account' | 'bind_login'>('none')
const pendingAccountEmail = ref('')
const bindLoginEmail = ref('')
const bindLoginPassword = ref('')
const legacyPendingOAuthToken = ref('')
const accountActionError = ref('')
const canReturnToCreateAccount = ref(false)
const bindSuccessMessage = t('profile.authBindings.bindSuccess')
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
const providerName = t('auth.dingtalkProviderName')

const needsCreateAccount = computed(() => pendingAccountAction.value === 'create_account')
const needsChooser = computed(() => pendingAccountAction.value === 'choose_account_action')
const needsBindLogin = computed(() => pendingAccountAction.value === 'bind_login')

let bindCaptchaSettingsPromise: Promise<boolean> | null = null

async function loadBindCaptchaSettings(): Promise<boolean> {
  if (bindCaptchaSettingsLoaded.value) return true
  if (bindCaptchaSettingsPromise) return bindCaptchaSettingsPromise
  bindCaptchaSettingsPromise = (async () => {
    try {
      const settings = await getPublicSettings()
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

watch(errorMessage, value => {
  if (value) {
    appStore.showError(value)
  }
})

type DingTalkPendingActionResponse = PendingOAuthExchangeResponse & {
  step?: string
  intent?: string
  email?: string
  resolved_email?: string
  pending_email?: string
  existing_account_email?: string
  suggested_email?: string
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
    provider: 'dingtalk',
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

function currentAdoptionDecision(): OAuthAdoptionDecision {
  return {
    adoptDisplayName: adoptDisplayName.value,
    adoptAvatar: adoptAvatar.value
  }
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

function applyAdoptionSuggestionState(completion: {
  adoption_required?: boolean
  suggested_display_name?: string
  suggested_avatar_url?: string
}) {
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

function hasSuggestedProfile(completion: {
  suggested_display_name?: string
  suggested_avatar_url?: string
}): boolean {
  return Boolean(completion.suggested_display_name || completion.suggested_avatar_url)
}

function normalizedPendingState(value: string | null | undefined): string {
  return value?.trim().toLowerCase() || ''
}

function extractPendingAccountEmail(completion: DingTalkPendingActionResponse): string {
  return (
    completion.pending_email ||
    completion.existing_account_email ||
    completion.email ||
    completion.resolved_email ||
    completion.suggested_email ||
    ''
  ).trim()
}

function resolvePendingAccountAction(
  completion: DingTalkPendingActionResponse
): 'none' | 'choose_account_action' | 'create_account' | 'bind_login' {
  const raw = normalizedPendingState(completion.step || completion.error || completion.intent)
  if (
    raw === 'choice' ||
    raw === 'choose_account_action_required' ||
    raw === 'choose_account_action' ||
    raw === 'choose_account' ||
    raw === 'choose'
  ) {
    return 'choose_account_action'
  }
  if (raw === 'email_required' || raw === 'create_account_required' || raw === 'create_account') {
    return 'create_account'
  }
  if (
    raw === 'bind_login_required' ||
    raw === 'bind_login' ||
    raw === 'existing_account' ||
    raw === 'existing_account_required' ||
    raw === 'existing_account_binding_required' ||
    raw === 'adopt_existing_user_by_email'
  ) {
    return 'bind_login'
  }
  return 'none'
}

function applyPendingAccountAction(completion: DingTalkPendingActionResponse) {
  const action = resolvePendingAccountAction(completion)
  pendingAccountAction.value = action
  accountActionError.value = ''
  needsTotpChallenge.value = false
  totpTempToken.value = ''
  totpCode.value = ''
  totpError.value = ''
  totpUserEmailMasked.value = ''

  const email = extractPendingAccountEmail(completion)
  if (action === 'choose_account_action') {
    pendingAccountEmail.value = email
    bindLoginEmail.value = email
    bindLoginPassword.value = ''
    canReturnToCreateAccount.value = false
    return
  }

  if (action === 'create_account') {
    pendingAccountEmail.value = email
    canReturnToCreateAccount.value = true
    return
  }

  if (action === 'bind_login') {
    bindLoginEmail.value = email
    bindLoginPassword.value = ''
    canReturnToCreateAccount.value = false
    return
  }

  canReturnToCreateAccount.value = false
}

function applyTotpChallenge(completion: DingTalkPendingActionResponse): boolean {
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
  bindLoginEmail.value = bindLoginEmail.value.trim() || nextEmail?.trim() || pendingAccountEmail.value.trim()
  bindLoginPassword.value = ''
  accountActionError.value = ''
  canReturnToCreateAccount.value = true
}

function switchToCreateAccountMode() {
  pendingAccountAction.value = 'create_account'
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
      throw new Error(t('auth.dingtalk.callbackMissingToken'))
    }
    const bindRedirect = sanitizeRedirectPath(completion.redirect || '/profile')
    clearPendingAuthSession()
    clearAllAffiliateReferralCodes()
    appStore.showSuccess(bindSuccessMessage)
    await router.replace(bindRedirect)
    return
  }

  if (!isOAuthLoginCompletion(completion)) {
    throw new Error(t('auth.dingtalk.callbackMissingToken'))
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

async function finalizePendingAccountResponse(completion: DingTalkPendingActionResponse) {
  if (completion.subsite_domain?.trim()) {
    pendingSubsiteDomain.value = completion.subsite_domain.trim().toLowerCase()
  }
  applyAdoptionSuggestionState(completion)
  const redirect = sanitizeRedirectPath(completion.redirect || redirectTo.value)

  // step=email_completion: 用户无邮箱，需要跳到补邮箱页面
  if (completion.step === 'email_completion' || (completion as Record<string, unknown>)['requires_email_completion'] === true) {
    await router.replace('/auth/dingtalk/email-completion?redirect=' + encodeURIComponent(redirect))
    return
  }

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
    const { data: completion } = await apiClient.post<DingTalkPendingActionResponse>(
      '/auth/oauth/dingtalk/complete-registration',
      {
        pending_oauth_token: legacyPendingOAuthToken.value || undefined,
        invitation_code: invitationCode.value.trim(),
        ...oauthAffiliatePayload(affCode),
        ...serializeAdoptionDecision(decision)
      }
    )
    await finalizePendingAccountResponse(completion)
  } catch (e: unknown) {
    const err = e as { message?: string; response?: { data?: { message?: string } } }
    invitationError.value =
      err.response?.data?.message || err.message || t('auth.dingtalk.completeRegistrationFailed')
  } finally {
    isSubmitting.value = false
  }
}

async function handleContinueLogin() {
  isSubmitting.value = true
  try {
    const completion = await exchangePendingOAuthCompletion(currentAdoptionDecision()) as DingTalkPendingActionResponse
    await finalizePendingAccountResponse(completion)
  } catch (e: unknown) {
    errorMessage.value = getRequestErrorMessage(e, t('auth.loginFailed'))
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
    const { data } = await apiClient.post<DingTalkPendingActionResponse>('/auth/oauth/pending/create-account', {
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
    const { data } = await apiClient.post<DingTalkPendingActionResponse>('/auth/oauth/pending/bind-login', {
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
      applyTotpChallenge(completionResponse as DingTalkPendingActionResponse)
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
  const params = parseFragmentParams()
  const fragmentSubsiteDomain =
    params.get('subsite_domain')?.trim() ||
    (typeof route.query.subsite_domain === 'string' ? route.query.subsite_domain.trim() : '')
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
        } as DingTalkPendingActionResponse)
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
      const securityLocalized = resolveOAuthFragmentSecurityError(error, errorDesc, t)
      const i18nKey = `auth.dingtalk.error.${error}`
      errorMessage.value = securityLocalized || (te(i18nKey) ? t(i18nKey) : (errorDesc || error))
      isProcessing.value = false
      return
    }

    const completion = await exchangePendingOAuthCompletion()
    if (typeof completion.subsite_domain === 'string' && completion.subsite_domain.trim()) {
      pendingSubsiteDomain.value = completion.subsite_domain.trim().toLowerCase()
    }
    const completionRedirect = sanitizeRedirectPath(
      completion.redirect || route.query.redirect || '/dashboard'
    )
    applyAdoptionSuggestionState(completion)
    redirectTo.value = completionRedirect

    const completionData = completion as DingTalkPendingActionResponse
    // 用户从补邮箱页"我已有账户"按钮跳回时携带 bind=1，跳过 email_completion 自动 redirect，
    // 直接进入 bind_login 输入密码绑定已有账户。
    const wantsBindExisting = (route.query.bind as string | undefined) === '1'
    const presetEmail = ((route.query.email as string | undefined) || '').trim()
    if (completionData.step === 'email_completion' || (completionData as unknown as Record<string, unknown>)['requires_email_completion'] === true) {
      if (wantsBindExisting) {
        pendingAccountAction.value = 'bind_login'
        bindLoginEmail.value = presetEmail
        bindLoginPassword.value = ''
        canReturnToCreateAccount.value = true
        isProcessing.value = false
        persistPendingAuthSession(completionRedirect)
        return
      }
      const nextQuery = new URLSearchParams({ redirect: completionRedirect })
      if (pendingSubsiteDomain.value) {
        nextQuery.set('subsite_domain', pendingSubsiteDomain.value)
      }
      await router.replace(`/auth/dingtalk/email-completion?${nextQuery.toString()}`)
      return
    }

    if (completion.error === 'invitation_required') {
      needsInvitation.value = true
      isProcessing.value = false
      persistPendingAuthSession(completionRedirect)
      return
    }

    if (applyTotpChallenge(completion as DingTalkPendingActionResponse)) {
      persistPendingAuthSession(completionRedirect)
      return
    }

    applyPendingAccountAction(completion as DingTalkPendingActionResponse)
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
    errorMessage.value = getRequestErrorMessage(e, t('auth.loginFailed'))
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
