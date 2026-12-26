<template>
  <div :class="props.embedded ? 'space-y-4' : 'overflow-hidden rounded-lg bg-default shadow-xs ring ring-default dark:shadow-none'">
    <div
      v-if="!props.embedded"
      class="border-b border-default px-5 py-4 sm:px-6"
    >
      <h2 class="text-base font-semibold text-highlighted">
        {{ t('profile.changePassword') }}
      </h2>
    </div>
    <div :class="props.embedded ? '' : 'p-5 sm:p-6'">
      <div
        v-if="props.emailPasswordResetEligible"
        role="tablist"
        class="mb-5 grid grid-cols-2 gap-1 rounded-xl border border-default bg-elevated/60 p-1"
        data-testid="password-mode-tabs"
      >
        <UButton
          type="button"
          role="tab"
          block
          size="sm"
          color="neutral"
          :variant="mode === 'password' ? 'solid' : 'ghost'"
          :aria-selected="mode === 'password'"
          class="min-h-9 rounded-lg font-medium"
          :class="mode === 'password'
            ? 'bg-default! text-highlighted! shadow-xs ring-1 ring-default/70 dark:shadow-none'
            : 'text-muted hover:text-highlighted'"
          data-testid="password-mode-tab-password"
          @click="() => switchMode('password')"
        >
          {{ t('profile.passwordModePassword') }}
        </UButton>
        <UButton
          type="button"
          role="tab"
          block
          size="sm"
          color="neutral"
          :variant="mode === 'email' ? 'solid' : 'ghost'"
          :aria-selected="mode === 'email'"
          class="min-h-9 rounded-lg font-medium"
          :class="mode === 'email'
            ? 'bg-default! text-highlighted! shadow-xs ring-1 ring-default/70 dark:shadow-none'
            : 'text-muted hover:text-highlighted'"
          data-testid="password-mode-tab-email"
          @click="() => switchMode('email')"
        >
          {{ t('profile.passwordModeEmail') }}
        </UButton>
      </div>

      <form v-if="mode === 'password'" novalidate @submit.prevent="handleChangePassword" class="space-y-4">
        <div v-if="props.embedded">
          <p class="text-sm font-semibold text-highlighted">
            {{ t('profile.changePassword') }}
          </p>
        </div>

        <UAlert
          v-if="formError"
          role="alert"
          color="error"
          variant="subtle"
          icon="i-kubai-circle-alert"
          :description="formError"
          data-testid="password-form-error"
        />

        <div>
          <label for="old_password" class="input-label">
            {{ t('profile.currentPassword') }}
          </label>
          <UInput
            id="old_password"
            ref="oldPasswordRef"
            v-model="form.old_password"
            :type="showOldPassword ? 'text' : 'password'"
            required
            autocomplete="current-password"
            :aria-invalid="Boolean(errors.old_password) || undefined"
            :color="errors.old_password ? 'error' : undefined"
            :highlight="Boolean(errors.old_password)"
            :ui="{ trailing: 'pe-1' }"
            class="w-full"
            @update:model-value="errors.old_password = ''; formError = ''"
          >
            <template #trailing>
              <UButton
                type="button"
                color="neutral"
                variant="link"
                size="sm"
                :icon="showOldPassword ? 'i-kubai-eye-off' : 'i-kubai-eye'"
                :aria-pressed="showOldPassword"
                :aria-label="t('profile.currentPassword')"
                class="[@media(pointer:coarse)]:min-h-11 [@media(pointer:coarse)]:min-w-11"
                data-testid="toggle-old-password"
                @click="showOldPassword = !showOldPassword"
              />
            </template>
          </UInput>
          <p
            v-if="errors.old_password"
            role="alert"
            class="mt-1.5 flex items-center gap-1.5 text-xs text-error"
            data-testid="old-password-error"
          >
            <UIcon name="i-kubai-circle-alert" class="size-3.5 shrink-0" aria-hidden="true" />
            <span>{{ errors.old_password }}</span>
          </p>
        </div>

        <div>
          <div class="mb-1.5 flex items-center gap-1">
            <label for="new_password" class="input-label mb-0">
              {{ t('profile.newPassword') }}
            </label>
            <HelpTooltip
              trigger="auto"
              side="bottom"
              :content="t('profile.passwordHint')"
              :aria-label="t('profile.newPassword')"
            />
          </div>
          <UInput
            id="new_password"
            ref="newPasswordRef"
            v-model="form.new_password"
            :type="showNewPassword ? 'text' : 'password'"
            required
            autocomplete="new-password"
            :aria-invalid="Boolean(errors.new_password) || undefined"
            :color="errors.new_password ? 'error' : undefined"
            :highlight="Boolean(errors.new_password)"
            :ui="{ trailing: 'pe-1' }"
            class="w-full"
            @update:model-value="errors.new_password = ''; errors.confirm_password = ''; formError = ''"
          >
            <template #trailing>
              <UButton
                type="button"
                color="neutral"
                variant="link"
                size="sm"
                :icon="showNewPassword ? 'i-kubai-eye-off' : 'i-kubai-eye'"
                :aria-pressed="showNewPassword"
                :aria-label="t('profile.newPassword')"
                class="[@media(pointer:coarse)]:min-h-11 [@media(pointer:coarse)]:min-w-11"
                data-testid="toggle-new-password"
                @click="showNewPassword = !showNewPassword"
              />
            </template>
          </UInput>
          <p
            v-if="errors.new_password"
            role="alert"
            class="mt-1.5 flex items-center gap-1.5 text-xs text-error"
            data-testid="new-password-error"
          >
            <UIcon name="i-kubai-circle-alert" class="size-3.5 shrink-0" aria-hidden="true" />
            <span>{{ errors.new_password }}</span>
          </p>
        </div>

        <div>
          <label for="confirm_password" class="input-label">
            {{ t('profile.confirmNewPassword') }}
          </label>
          <UInput
            id="confirm_password"
            ref="confirmPasswordRef"
            v-model="form.confirm_password"
            :type="showConfirmPassword ? 'text' : 'password'"
            required
            autocomplete="new-password"
            :aria-invalid="Boolean(errors.confirm_password) || undefined"
            :color="errors.confirm_password ? 'error' : undefined"
            :highlight="Boolean(errors.confirm_password)"
            :ui="{ trailing: 'pe-1' }"
            class="w-full"
            @update:model-value="errors.confirm_password = ''; formError = ''"
          >
            <template #trailing>
              <UButton
                type="button"
                color="neutral"
                variant="link"
                size="sm"
                :icon="showConfirmPassword ? 'i-kubai-eye-off' : 'i-kubai-eye'"
                :aria-pressed="showConfirmPassword"
                :aria-label="t('profile.confirmNewPassword')"
                class="[@media(pointer:coarse)]:min-h-11 [@media(pointer:coarse)]:min-w-11"
                data-testid="toggle-confirm-password"
                @click="showConfirmPassword = !showConfirmPassword"
              />
            </template>
          </UInput>
          <p
            v-if="errors.confirm_password"
            role="alert"
            class="mt-1.5 flex items-center gap-1.5 text-xs text-error"
            data-testid="confirm-password-error"
          >
            <UIcon name="i-kubai-circle-alert" class="size-3.5 shrink-0" aria-hidden="true" />
            <span>{{ errors.confirm_password }}</span>
          </p>
        </div>

        <div class="flex justify-end pt-4">
          <UButton type="submit" class="max-sm:min-h-11" :disabled="loading" :loading="loading">
            {{ loading ? t('profile.changingPassword') : t('profile.changePasswordButton') }}
          </UButton>
        </div>
      </form>

      <form
        v-else
        novalidate
        class="space-y-4"
        data-testid="email-password-form"
        @submit.prevent="handleSetPasswordByEmail"
      >
        <div v-if="props.embedded">
          <p class="text-sm font-semibold text-highlighted">
            {{ t('profile.passwordModeEmail') }}
          </p>
        </div>

        <p class="text-xs leading-5 text-muted" data-testid="email-password-hint">
          {{ t('profile.emailPasswordHint', { email: displayMaskedEmail }) }}
        </p>

        <UAlert
          v-if="emailFormError"
          role="alert"
          color="error"
          variant="subtle"
          icon="i-kubai-circle-alert"
          :description="emailFormError"
          data-testid="email-password-form-error"
        />

        <div>
          <label for="email_verify_code" class="input-label">
            {{ t('profile.emailVerifyCode') }}
          </label>
          <div class="flex items-stretch gap-2">
            <UInput
              id="email_verify_code"
              ref="verifyCodeRef"
              v-model="emailForm.verify_code"
              type="text"
              inputmode="numeric"
              autocomplete="one-time-code"
              maxlength="6"
              :placeholder="t('profile.emailVerifyCodePlaceholder')"
              :aria-invalid="Boolean(emailErrors.verify_code) || undefined"
              :color="emailErrors.verify_code ? 'error' : undefined"
              :highlight="Boolean(emailErrors.verify_code)"
              class="min-w-0 flex-1"
              data-testid="email-password-code-input"
              @update:model-value="emailErrors.verify_code = ''; emailFormError = ''"
            />
            <UButton
              type="button"
              color="neutral"
              variant="outline"
              class="shrink-0 whitespace-nowrap max-sm:min-h-11"
              :loading="sendingEmailCode"
              :disabled="sendingEmailCode || emailCodeCountdown > 0"
              data-testid="send-password-email-code-btn"
              @click="() => handleSendEmailCode()"
            >
              {{ emailCodeCountdown > 0
                ? t('profile.resendEmailCode', { seconds: emailCodeCountdown })
                : t('profile.sendEmailCode') }}
            </UButton>
          </div>
          <p
            v-if="emailErrors.verify_code"
            role="alert"
            class="mt-1.5 flex items-center gap-1.5 text-xs text-error"
            data-testid="email-verify-code-error"
          >
            <UIcon name="i-kubai-circle-alert" class="size-3.5 shrink-0" aria-hidden="true" />
            <span>{{ emailErrors.verify_code }}</span>
          </p>
        </div>

        <div>
          <div class="mb-1.5 flex items-center gap-1">
            <label for="email_new_password" class="input-label mb-0">
              {{ t('profile.newPassword') }}
            </label>
            <HelpTooltip
              trigger="auto"
              side="bottom"
              :content="t('profile.passwordHint')"
              :aria-label="t('profile.newPassword')"
            />
          </div>
          <UInput
            id="email_new_password"
            ref="emailNewPasswordRef"
            v-model="emailForm.new_password"
            :type="showEmailNewPassword ? 'text' : 'password'"
            required
            autocomplete="new-password"
            :aria-invalid="Boolean(emailErrors.new_password) || undefined"
            :color="emailErrors.new_password ? 'error' : undefined"
            :highlight="Boolean(emailErrors.new_password)"
            :ui="{ trailing: 'pe-1' }"
            class="w-full"
            data-testid="email-new-password-input"
            @update:model-value="emailErrors.new_password = ''; emailErrors.confirm_password = ''; emailFormError = ''"
          >
            <template #trailing>
              <UButton
                type="button"
                color="neutral"
                variant="link"
                size="sm"
                :icon="showEmailNewPassword ? 'i-kubai-eye-off' : 'i-kubai-eye'"
                :aria-pressed="showEmailNewPassword"
                :aria-label="t('profile.newPassword')"
                class="[@media(pointer:coarse)]:min-h-11 [@media(pointer:coarse)]:min-w-11"
                @click="showEmailNewPassword = !showEmailNewPassword"
              />
            </template>
          </UInput>
          <p
            v-if="emailErrors.new_password"
            role="alert"
            class="mt-1.5 flex items-center gap-1.5 text-xs text-error"
            data-testid="email-new-password-error"
          >
            <UIcon name="i-kubai-circle-alert" class="size-3.5 shrink-0" aria-hidden="true" />
            <span>{{ emailErrors.new_password }}</span>
          </p>
        </div>

        <div>
          <label for="email_confirm_password" class="input-label">
            {{ t('profile.confirmNewPassword') }}
          </label>
          <UInput
            id="email_confirm_password"
            ref="emailConfirmPasswordRef"
            v-model="emailForm.confirm_password"
            :type="showEmailConfirmPassword ? 'text' : 'password'"
            required
            autocomplete="new-password"
            :aria-invalid="Boolean(emailErrors.confirm_password) || undefined"
            :color="emailErrors.confirm_password ? 'error' : undefined"
            :highlight="Boolean(emailErrors.confirm_password)"
            :ui="{ trailing: 'pe-1' }"
            class="w-full"
            data-testid="email-confirm-password-input"
            @update:model-value="emailErrors.confirm_password = ''; emailFormError = ''"
          >
            <template #trailing>
              <UButton
                type="button"
                color="neutral"
                variant="link"
                size="sm"
                :icon="showEmailConfirmPassword ? 'i-kubai-eye-off' : 'i-kubai-eye'"
                :aria-pressed="showEmailConfirmPassword"
                :aria-label="t('profile.confirmNewPassword')"
                class="[@media(pointer:coarse)]:min-h-11 [@media(pointer:coarse)]:min-w-11"
                @click="showEmailConfirmPassword = !showEmailConfirmPassword"
              />
            </template>
          </UInput>
          <p
            v-if="emailErrors.confirm_password"
            role="alert"
            class="mt-1.5 flex items-center gap-1.5 text-xs text-error"
            data-testid="email-confirm-password-error"
          >
            <UIcon name="i-kubai-circle-alert" class="size-3.5 shrink-0" aria-hidden="true" />
            <span>{{ emailErrors.confirm_password }}</span>
          </p>
        </div>

        <div class="flex justify-end pt-4">
          <UButton
            type="submit"
            class="max-sm:min-h-11"
            :disabled="emailSubmitting"
            :loading="emailSubmitting"
            data-testid="submit-email-password-btn"
          >
            {{ emailSubmitting ? t('profile.settingPasswordByEmail') : t('profile.setPasswordByEmailButton') }}
          </UButton>
        </div>
      </form>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onUnmounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import { useAppStore } from '@/stores/app'
import { userAPI } from '@/api'
import { extractApiErrorMessage } from '@/utils/apiError'
import { maskEmailDisplay } from '@/utils/emailDeliverable'
import { isStepUpCancelled } from '@/utils/stepUpErrors'

const { t } = useI18n()
const appStore = useAppStore()
const props = withDefaults(defineProps<{
  embedded?: boolean
  emailPasswordResetEligible?: boolean
  userEmail?: string
}>(), {
  embedded: false,
  emailPasswordResetEligible: false,
  userEmail: '',
})
const emit = defineEmits<{
  passwordSetByEmail: []
}>()

type InputRefTarget = { inputRef?: HTMLInputElement | null } | HTMLInputElement | null

const mode = ref<'password' | 'email'>('password')
const loading = ref(false)
const formError = ref('')
const showOldPassword = ref(false)
const showNewPassword = ref(false)
const showConfirmPassword = ref(false)
const oldPasswordRef = ref<InputRefTarget>(null)
const newPasswordRef = ref<InputRefTarget>(null)
const confirmPasswordRef = ref<InputRefTarget>(null)

const emailSubmitting = ref(false)
const sendingEmailCode = ref(false)
const emailFormError = ref('')
const emailCodeCountdown = ref(0)
const maskedEmailFromServer = ref('')
const showEmailNewPassword = ref(false)
const showEmailConfirmPassword = ref(false)
const verifyCodeRef = ref<InputRefTarget>(null)
const emailNewPasswordRef = ref<InputRefTarget>(null)
const emailConfirmPasswordRef = ref<InputRefTarget>(null)
let countdownTimer: ReturnType<typeof setInterval> | null = null

const displayMaskedEmail = computed(() => maskedEmailFromServer.value || maskEmailDisplay(props.userEmail))

const emailForm = ref({
  verify_code: '',
  new_password: '',
  confirm_password: '',
})

const emailErrors = reactive({
  verify_code: '',
  new_password: '',
  confirm_password: '',
})

function clearCountdownTimer() {
  if (countdownTimer !== null) {
    clearInterval(countdownTimer)
    countdownTimer = null
  }
}

function startEmailCountdown(seconds: number) {
  clearCountdownTimer()
  emailCodeCountdown.value = Math.max(1, Math.floor(seconds || 60))
  countdownTimer = setInterval(() => {
    if (emailCodeCountdown.value <= 1) {
      emailCodeCountdown.value = 0
      clearCountdownTimer()
      return
    }
    emailCodeCountdown.value -= 1
  }, 1000)
}

function switchMode(next: 'password' | 'email') {
  mode.value = next
  formError.value = ''
  emailFormError.value = ''
}

watch(() => props.emailPasswordResetEligible, (eligible) => {
  if (!eligible && mode.value === 'email') {
    mode.value = 'password'
  }
})

onUnmounted(() => {
  clearCountdownTimer()
})

const handleSendEmailCode = async () => {
  if (sendingEmailCode.value || emailCodeCountdown.value > 0) return
  emailFormError.value = ''
  sendingEmailCode.value = true
  try {
    const res = await userAPI.sendPasswordEmailCode()
    if (res?.email_masked) maskedEmailFromServer.value = res.email_masked
    startEmailCountdown(res?.cooldown_seconds || 60)
    appStore.showSuccess(
      t('profile.emailCodeSent', {
        email: res?.email_masked || displayMaskedEmail.value,
        minutes: res?.expires_in_minutes || 15,
      })
    )
  } catch (error: unknown) {
    const message = extractApiErrorMessage(error, t('profile.emailCodeSendFailed'))
    emailFormError.value = message
    appStore.showError(message)
  } finally {
    sendingEmailCode.value = false
  }
}

const handleSetPasswordByEmail = async () => {
  emailErrors.verify_code = ''
  emailErrors.new_password = ''
  emailErrors.confirm_password = ''
  emailFormError.value = ''

  let firstInvalid: InputRefTarget | null = null
  const code = emailForm.value.verify_code.trim()

  if (!code) {
    emailErrors.verify_code = t('profile.emailVerifyCodeRequired')
    firstInvalid = firstInvalid ?? verifyCodeRef.value
  } else if (!/^\d{6}$/.test(code)) {
    emailErrors.verify_code = t('profile.emailVerifyCodeInvalid')
    firstInvalid = firstInvalid ?? verifyCodeRef.value
  }

  if (!emailForm.value.new_password) {
    emailErrors.new_password = t('auth.passwordRequired')
    firstInvalid = firstInvalid ?? emailNewPasswordRef.value
  } else if (Array.from(emailForm.value.new_password).length < 8) {
    emailErrors.new_password = t('profile.passwordTooShort')
    firstInvalid = firstInvalid ?? emailNewPasswordRef.value
  }

  if (emailForm.value.new_password !== emailForm.value.confirm_password) {
    emailErrors.confirm_password = t('profile.passwordsNotMatch')
    firstInvalid = firstInvalid ?? emailConfirmPasswordRef.value
  }

  if (firstInvalid) {
    await nextTick()
    focusField(firstInvalid)
    return
  }

  emailSubmitting.value = true
  try {
    await userAPI.setPasswordByEmail(code, emailForm.value.new_password)
    emailForm.value = { verify_code: '', new_password: '', confirm_password: '' }
    appStore.showSuccess(t('profile.setPasswordByEmailSuccess'))
    emit('passwordSetByEmail')
  } catch (error: unknown) {
    if (isStepUpCancelled(error)) {
      return
    }
    const message = extractApiErrorMessage(error, t('profile.passwordChangeFailed'))
    emailFormError.value = message
    appStore.showError(message)
  } finally {
    emailSubmitting.value = false
  }
}

const form = ref({
  old_password: '',
  new_password: '',
  confirm_password: ''
})

const errors = reactive({
  old_password: '',
  new_password: '',
  confirm_password: ''
})

function focusField(target: InputRefTarget) {
  const el = target instanceof HTMLInputElement ? target : target?.inputRef ?? null
  el?.focus?.()
}

const handleChangePassword = async () => {
  errors.old_password = ''
  errors.new_password = ''
  errors.confirm_password = ''
  formError.value = ''

  let firstInvalid: InputRefTarget | null = null

  if (!form.value.old_password) {
    errors.old_password = t('auth.passwordRequired')
    firstInvalid = firstInvalid ?? oldPasswordRef.value
  }

  if (!form.value.new_password) {
    errors.new_password = t('auth.passwordRequired')
    firstInvalid = firstInvalid ?? newPasswordRef.value
  } else if (Array.from(form.value.new_password).length < 8) {
    errors.new_password = t('profile.passwordTooShort')
    firstInvalid = firstInvalid ?? newPasswordRef.value
  }

  if (form.value.new_password !== form.value.confirm_password) {
    errors.confirm_password = t('profile.passwordsNotMatch')
    firstInvalid = firstInvalid ?? confirmPasswordRef.value
  }

  if (firstInvalid) {
    await nextTick()
    focusField(firstInvalid)
    return
  }

  loading.value = true
  try {
    await userAPI.changePassword(form.value.old_password, form.value.new_password)
    form.value = { old_password: '', new_password: '', confirm_password: '' }
    appStore.showSuccess(t('profile.passwordChangeSuccess'))
  } catch (error: unknown) {
    const message = extractApiErrorMessage(error, t('profile.passwordChangeFailed'))
    formError.value = message
    appStore.showError(message)
  } finally {
    loading.value = false
  }
}
</script>
