import { computed, onUnmounted, ref, type Ref } from 'vue'
import { passkeyAPI } from '@/api/passkey'
import type {
  PayoutAccount,
  PayoutTranslateFn,
  PayoutVerifyMethod,
  PayoutVerifyPurpose,
  SendPayoutVerifyCodeResponse,
} from '@/types/payout'
import { extractPayoutErrorMessage } from '@/utils/payoutFormat'
import { isStepUpCancelled } from '@/utils/stepUpErrors'

export interface UsePayoutVerificationOptions {
  payoutAccount: Ref<PayoutAccount | null>
  t: PayoutTranslateFn
  onSuccess: (message: string) => void
  onError: (message: string) => void
  extractErrorCode: (error: unknown) => string
  sendVerifyCode: (purpose?: PayoutVerifyPurpose) => Promise<SendPayoutVerifyCodeResponse>
  formatError?: (error: unknown, fallback: string) => string
  i18nPrefix?: string
  defaultPurpose?: PayoutVerifyPurpose
}

export function usePayoutVerification(options: UsePayoutVerificationOptions) {
  const prefix = options.i18nPrefix || 'payoutWithdrawals.verify'
  const formatErr = (error: unknown, fallback: string): string =>
    options.formatError
      ? options.formatError(error, fallback)
      : extractPayoutErrorMessage(error, fallback, options.t)

  let isUnmounted = false
  const verifyMethod = ref<PayoutVerifyMethod>('email_code')
  const verifyCode = ref('')
  const verifyError = ref('')
  const sendingVerifyCode = ref(false)
  const verifyCooldown = ref(0)
  const sentMaskedEmail = ref('')
  const verifyingPasskey = ref(false)
  const passkeyVerified = ref(false)
  let passkeyGrantExpiresAt = 0
  let passkeyExpiryTimer: ReturnType<typeof setTimeout> | null = null
  let verifyTimer: ReturnType<typeof setInterval> | null = null

  function clearPasskeyVerification() {
    passkeyVerified.value = false
    passkeyGrantExpiresAt = 0
    if (passkeyExpiryTimer) {
      clearTimeout(passkeyExpiryTimer)
      passkeyExpiryTimer = null
    }
  }

  function isPasskeyGrantValid(): boolean {
    if (!passkeyVerified.value) return false
    if (passkeyGrantExpiresAt > 0 && Date.now() >= passkeyGrantExpiresAt) {
      clearPasskeyVerification()
      return false
    }
    return true
  }

  const totpAvailable = computed(() => Boolean(options.payoutAccount.value?.verification?.totp_enabled))
  const passkeyAvailable = computed(() => Boolean(options.payoutAccount.value?.verification?.passkey_enabled))
  const emailAvailable = computed(() => {
    if (!options.payoutAccount.value?.verification) return true
    return Boolean(options.payoutAccount.value.verification.email_available)
  })
  const availableVerifyMethods = computed<PayoutVerifyMethod[]>(() => {
    const list: PayoutVerifyMethod[] = []
    if (totpAvailable.value) list.push('totp')
    if (passkeyAvailable.value) list.push('passkey')
    if (emailAvailable.value) list.push('email_code')
    return list
  })
  const effectiveMaskedEmail = computed(
    () => sentMaskedEmail.value || options.payoutAccount.value?.verification?.owner_email_masked || '',
  )
  const normalizedVerifyCode = computed(() => String(verifyCode.value ?? '').replace(/\s+/g, ''))
  const isVerifyCodeReady = computed(() => {
    if (verifyMethod.value === 'passkey') return passkeyAvailable.value && passkeyVerified.value
    if (verifyMethod.value === 'email_code' && !emailAvailable.value) return false
    return /^\d{6}$/.test(normalizedVerifyCode.value)
  })

  function resetVerifyForm(forceEmailOnly = false) {
    if (forceEmailOnly) {
      verifyMethod.value = 'email_code'
    } else if (totpAvailable.value) {
      verifyMethod.value = 'totp'
    } else if (passkeyAvailable.value) {
      verifyMethod.value = 'passkey'
    } else {
      verifyMethod.value = 'email_code'
    }
    verifyCode.value = ''
    verifyError.value = ''
    clearPasskeyVerification()
  }

  function switchVerifyMethod(next: PayoutVerifyMethod) {
    if (next === 'email_code' && !emailAvailable.value) return
    if (next === 'totp' && !totpAvailable.value) return
    if (next === 'passkey' && !passkeyAvailable.value) return
    verifyMethod.value = next
    verifyCode.value = ''
    verifyError.value = ''
    clearPasskeyVerification()
  }

  async function handleVerifyPasskey() {
    if (verifyingPasskey.value || !passkeyAvailable.value) return
    if (typeof passkeyAPI.isSupported === 'function' && !passkeyAPI.isSupported()) {
      verifyError.value = options.t(`${prefix}.passkeyUnsupported`)
      return
    }
    verifyingPasskey.value = true
    verifyError.value = ''
    try {
      const grant = await passkeyAPI.stepUp()
      if (isUnmounted) return
      clearPasskeyVerification()
      passkeyVerified.value = true
      const expiresAtMs =
        grant && typeof grant.expires_at === 'number' && grant.expires_at > 0
          ? grant.expires_at > 1e12
            ? grant.expires_at
            : grant.expires_at * 1000
          : grant && typeof grant.expires_in === 'number' && grant.expires_in > 0
            ? Date.now() + grant.expires_in * 1000
            : 0
      if (expiresAtMs > Date.now()) {
        passkeyGrantExpiresAt = expiresAtMs
        const delayMs = Math.max(250, expiresAtMs - Date.now())
        passkeyExpiryTimer = setTimeout(() => {
          if (!isUnmounted) {
            clearPasskeyVerification()
          }
        }, delayMs)
      }
    } catch (error) {
      if (!isUnmounted && !isStepUpCancelled(error)) {
        verifyError.value = formatErr(error, options.t('common.unknownError'))
      }
    } finally {
      if (!isUnmounted) verifyingPasskey.value = false
    }
  }

  function handlePayoutMutationError(error: unknown) {
    if (isUnmounted || isStepUpCancelled(error)) return
    const code = options.extractErrorCode(error)
    if (
      verifyMethod.value === 'passkey' &&
      (code === 'PAYOUT_PASSKEY_STEP_UP_REQUIRED' || code === 'PAYOUT_VERIFY_PASSKEY_REQUIRED')
    ) {
      clearPasskeyVerification()
      verifyError.value = options.t(`${prefix}.passkeyExpired`)
      options.onError(verifyError.value)
      return
    }
    options.onError(formatErr(error, options.t('common.unknownError')))
  }

  function startVerifyCooldown(seconds: number) {
    verifyCooldown.value = Math.max(1, Math.trunc(seconds))
    if (verifyTimer) clearInterval(verifyTimer)
    verifyTimer = setInterval(() => {
      if (verifyCooldown.value <= 1) {
        verifyCooldown.value = 0
        if (verifyTimer) {
          clearInterval(verifyTimer)
          verifyTimer = null
        }
        return
      }
      verifyCooldown.value -= 1
    }, 1000)
  }

  async function handleSendVerifyCode(purpose?: PayoutVerifyPurpose) {
    if (sendingVerifyCode.value || verifyCooldown.value > 0 || !emailAvailable.value) return
    sendingVerifyCode.value = true
    verifyError.value = ''
    const resolvedPurpose = typeof purpose === 'string' ? purpose : options.defaultPurpose
    try {
      const res = await options.sendVerifyCode(resolvedPurpose)
      if (isUnmounted) return
      if (res.masked_email) sentMaskedEmail.value = res.masked_email
      startVerifyCooldown(res.cooldown_seconds || 60)
      options.onSuccess(
        options.t(`${prefix}.codeSent`, {
          email: res.masked_email || effectiveMaskedEmail.value,
        }),
      )
    } catch (error) {
      if (!isUnmounted && !isStepUpCancelled(error)) {
        options.onError(formatErr(error, options.t('common.unknownError')))
      }
    } finally {
      if (!isUnmounted) sendingVerifyCode.value = false
    }
  }

  function validateVerifyCodeBeforeSubmit(): boolean {
    if (verifyMethod.value === 'passkey') {
      if (!isPasskeyGrantValid()) {
        verifyError.value = options.t(`${prefix}.passkeyRequired`)
        return false
      }
      verifyError.value = ''
      return true
    }
    if (!isVerifyCodeReady.value) {
      verifyError.value = options.t(`${prefix}.codeRequired`)
      return false
    }
    verifyError.value = ''
    return true
  }

  onUnmounted(() => {
    isUnmounted = true
    clearPasskeyVerification()
    if (verifyTimer) {
      clearInterval(verifyTimer)
      verifyTimer = null
    }
  })

  return {
    verifyMethod,
    verifyCode,
    verifyError,
    sendingVerifyCode,
    verifyCooldown,
    verifyingPasskey,
    passkeyVerified,
    totpAvailable,
    passkeyAvailable,
    emailAvailable,
    availableVerifyMethods,
    effectiveMaskedEmail,
    normalizedVerifyCode,
    isVerifyCodeReady,
    clearPasskeyVerification,
    resetVerifyForm,
    switchVerifyMethod,
    handleVerifyPasskey,
    handlePayoutMutationError,
    handleSendVerifyCode,
    validateVerifyCodeBeforeSubmit,
  }
}
