<template>
  <AuthLayout>
    <div class="space-y-6">
      <div v-if="isProcessing" class="py-4 text-center" data-testid="subsite-callback-loading">
        <div class="flex justify-center">
          <LoadingSpinner size="md" />
        </div>
        <h2 class="mt-4 text-lg font-semibold text-highlighted">
          {{ t('auth.handoffCallback.processingTitle') }}
        </h2>
        <p class="mt-2 text-sm text-muted">
          {{ t('auth.handoffCallback.processingHint') }}
        </p>
      </div>

      <div v-else class="space-y-5 text-center" data-testid="subsite-callback-error">
        <div
          class="icon-orb-reversal mx-auto size-12 ring-1 ring-inset ring-error/25"
          aria-hidden="true"
        >
          <UIcon name="i-lucide-shield-alert" class="size-6" />
        </div>
        <div class="space-y-1.5">
          <h2 class="text-lg font-semibold text-highlighted">
            {{ t('auth.handoffCallback.errorTitle') }}
          </h2>
          <p class="text-sm text-muted wrap-anywhere" data-testid="subsite-callback-error-message">
            {{ errorMessage || t('auth.handoffCallback.invalidTicketHint') }}
          </p>
        </div>

        <div class="flex flex-col gap-2.5 sm:flex-row sm:justify-center">
          <UButton
            v-if="canRetryExchange"
            type="button"
            color="neutral"
            variant="outline"
            size="lg"
            class="justify-center"
            data-testid="subsite-callback-retry"
            @click="retryExchange"
          >
            {{ t('common.tryAgain') }}
          </UButton>
          <UButton
            type="button"
            color="primary"
            size="lg"
            class="justify-center"
            data-testid="subsite-callback-back-login"
            @click="goToLogin"
          >
            {{ t('auth.backToLogin') }}
          </UButton>
        </div>
      </div>
    </div>
  </AuthLayout>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import AuthLayout from '@/components/layout/AuthLayout.vue'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
import { exchangeSubsiteTicket, persistOAuthTokenContext } from '@/api/auth'
import { useAppStore, useAuthStore } from '@/stores'
import { clearAllAffiliateReferralCodes } from '@/utils/oauthAffiliate'
import { consumeOAuthFragment } from '@/utils/oauthCallback'
import { sanitizeInternalRedirectPath } from '@/utils/url'

const route = useRoute()
const router = useRouter()
const { t } = useI18n()
const appStore = useAppStore()
const authStore = useAuthStore()

const isProcessing = ref(true)
const errorMessage = ref('')
const canRetryExchange = ref(false)
const pendingTicket = ref('')
const redirectTarget = ref('/dashboard')

async function runTicketExchange(ticket: string, redirect: string): Promise<void> {
  isProcessing.value = true
  errorMessage.value = ''
  canRetryExchange.value = false

  try {
    const response = await exchangeSubsiteTicket(ticket)
    if (response?.session_managed) {
      await authStore.adoptCookieSession()
    } else if (response?.access_token && response?.user) {
      authStore.setAuthFromResponse(response)
    } else if (response?.access_token) {
      persistOAuthTokenContext(response)
      await authStore.setToken(response.access_token)
    } else {
      throw new Error(t('auth.handoffCallback.missingSession'))
    }
    pendingTicket.value = ''
    clearAllAffiliateReferralCodes()
    appStore.showSuccess(t('auth.loginSuccess'))
    const finalRedirect = sanitizeInternalRedirectPath(response.redirect || redirect, '/dashboard')
    await router.replace(finalRedirect)
  } catch (error: unknown) {
    const err = error as { status?: number; message?: string; response?: { data?: { message?: string } } }
    errorMessage.value =
      err?.response?.data?.message || err?.message || t('auth.handoffCallback.exchangeFailed')
    // Network / 5xx failures may safely retry with the still-unconsumed ticket; 4xx ticket rejections should re-login.
    canRetryExchange.value = Boolean(pendingTicket.value) && (!err?.status || err.status >= 500)
    isProcessing.value = false
  }
}

function retryExchange(): void {
  if (isProcessing.value || !pendingTicket.value) return
  void runTicketExchange(pendingTicket.value, redirectTarget.value)
}

function goToLogin(): void {
  const safeRedirect = sanitizeInternalRedirectPath(redirectTarget.value, '')
  if (safeRedirect && safeRedirect !== '/dashboard') {
    void router.replace({ path: '/login', query: { redirect: safeRedirect } })
    return
  }
  void router.replace('/login')
}

const ALLOWED_FRAGMENT_ERROR_KEYS: Record<string, string> = {
  access_denied: 'auth.handoffCallback.errors.accessDenied',
  invalid_ticket: 'auth.handoffCallback.errors.invalidTicket',
  expired_ticket: 'auth.handoffCallback.errors.expiredTicket',
  invalid_state: 'auth.handoffCallback.errors.invalidState',
  oauth_failed: 'auth.handoffCallback.errors.oauthFailed',
  subsite_unavailable: 'auth.handoffCallback.errors.serviceUnavailable',
  oauth_unavailable: 'auth.handoffCallback.errors.serviceUnavailable',
  oauth_ticket_invalid: 'auth.handoffCallback.errors.invalidTicket',
  user_disabled: 'auth.handoffCallback.errors.userDisabled',
  account_disabled: 'auth.handoffCallback.errors.userDisabled',
  oauth_handoff_failed: 'auth.handoffCallback.errors.handoffFailed',
  oauth_domain_mismatch: 'auth.handoffCallback.errors.handoffFailed',
  subsite_handoff_failed: 'auth.handoffCallback.errors.handoffFailed',
  subsite_domain_mismatch: 'auth.handoffCallback.errors.handoffFailed',
  login_blocked: 'auth.errors.INVALID_CREDENTIALS',
  account_login_forbidden: 'auth.errors.INVALID_CREDENTIALS',
  invalid_credentials: 'auth.errors.INVALID_CREDENTIALS',
  admin_subsite_login_forbidden: 'auth.errors.INVALID_CREDENTIALS',
  subsite_main_account_login_forbidden: 'auth.errors.INVALID_CREDENTIALS',
  subsite_cross_tenant_login_forbidden: 'auth.errors.INVALID_CREDENTIALS',
  oauth_disabled: 'auth.errors.OAUTH_DISABLED',
  oauth_broker_required: 'auth.errors.OAUTH_BROKER_REQUIRED',
}

function resolveFragmentErrorMessage(rawCode: string, rawDesc = ''): string {
  const normalizedDesc = rawDesc.trim().toLowerCase()
  if (normalizedDesc && ALLOWED_FRAGMENT_ERROR_KEYS[normalizedDesc]) {
    return t(ALLOWED_FRAGMENT_ERROR_KEYS[normalizedDesc])
  }
  const normalized = rawCode.trim().toLowerCase()
  const key = ALLOWED_FRAGMENT_ERROR_KEYS[normalized]
  if (key) {
    return t(key)
  }
  return t('auth.handoffCallback.invalidTicketHint')
}

onMounted(async () => {
  // Read fragment and immediately scrub `#ticket=...` from URL/history before any network call.
  const params = consumeOAuthFragment()
  const fragmentError = (params.get('error') || '').trim()
  const fragmentErrorDesc = (params.get('error_description') || '').trim()

  redirectTarget.value = sanitizeInternalRedirectPath(
    params.get('redirect') || route.query.redirect,
    '/dashboard',
  )

  if (fragmentError) {
    // Never render untrusted free-form `#error_description` / `#error_message` text from the URL
    // fragment (prevents phishing/social-engineering text injection on the branded login page).
    errorMessage.value = resolveFragmentErrorMessage(fragmentError, fragmentErrorDesc)
    isProcessing.value = false
    return
  }

  const ticket = (params.get('ticket') || '').trim()
  if (!ticket) {
    errorMessage.value = t('auth.handoffCallback.missingTicket')
    isProcessing.value = false
    return
  }

  pendingTicket.value = ticket
  await runTicketExchange(ticket, redirectTarget.value)
})
</script>
