<template>
  <AuthLayout>
    <div class="space-y-6">
      <!-- Title -->
      <div class="text-center">
        <div
          class="mx-auto mb-3 inline-flex size-11 items-center justify-center rounded-xl bg-primary/10 text-primary ring-1 ring-inset ring-primary/20"
          aria-hidden="true"
        >
          <Icon name="lock" size="md" />
        </div>
        <h2 class="auth-heading">
          {{ t('auth.resetPasswordTitle') }}
        </h2>
        <p class="auth-sub mt-1.5">
          {{ t('auth.resetPasswordHint') }}
        </p>
      </div>

      <Transition name="auth-state" mode="out-in">
        <!-- Invalid Link State -->
        <div v-if="isInvalidLink" key="invalid" class="space-y-5" data-testid="reset-password-invalid">
          <div class="rounded-xl border border-amber-500/25 bg-amber-500/8 p-5">
            <div class="flex flex-col items-center gap-3 text-center">
              <div
                class="auth-success-badge flex size-12 items-center justify-center rounded-full bg-amber-500/15 text-amber-600 ring-1 ring-inset ring-amber-500/25 dark:text-amber-400"
              >
                <Icon name="exclamationCircle" size="lg" />
              </div>
              <div class="space-y-1.5">
                <h3 class="text-base font-semibold text-highlighted">
                  {{ t('auth.invalidResetLink') }}
                </h3>
                <p class="text-xs leading-5 text-muted">
                  {{ t('auth.invalidResetLinkHint') }}
                </p>
              </div>
            </div>
          </div>

          <router-link
            to="/forgot-password"
            class="btn btn-primary inline-flex w-full items-center justify-center gap-2"
          >
            {{ t('auth.requestNewResetLink') }}
          </router-link>
        </div>

        <!-- Success State -->
        <div v-else-if="isSuccess" key="success" class="space-y-5" data-testid="reset-password-success">
          <div class="rounded-xl border border-emerald-500/25 bg-emerald-500/8 p-5">
            <div class="flex flex-col items-center gap-3 text-center">
              <div
                class="auth-success-badge flex size-12 items-center justify-center rounded-full bg-emerald-500/15 text-emerald-600 ring-1 ring-inset ring-emerald-500/25 dark:text-emerald-400"
              >
                <Icon name="checkCircle" size="lg" />
              </div>
              <div class="space-y-1.5">
                <h3 class="text-base font-semibold text-highlighted">
                  {{ t('auth.passwordResetSuccess') }}
                </h3>
                <p class="text-xs leading-5 text-muted">
                  {{ t('auth.passwordResetSuccessHint') }}
                </p>
              </div>
            </div>
          </div>

          <router-link
            to="/login"
            class="btn btn-primary inline-flex w-full items-center justify-center gap-2"
          >
            <Icon name="login" size="md" />
            {{ t('auth.signIn') }}
          </router-link>
        </div>

        <!-- Form State -->
        <form v-else key="form" @submit.prevent="handleSubmit" class="space-y-5">
          <!-- Email (readonly) -->
          <div>
            <label for="email" class="input-label">
              {{ t('auth.emailLabel') }}
            </label>
            <div class="relative">
              <div
                class="pointer-events-none absolute inset-y-0 left-0 flex items-center pl-3.5 text-dimmed"
                aria-hidden="true"
              >
                <Icon name="mail" size="md" />
              </div>
              <input
                id="email"
                :value="email"
                type="email"
                readonly
                disabled
                class="input bg-muted! pl-11 opacity-75"
              />
            </div>
          </div>

          <!-- New Password Input -->
          <div>
            <label for="password" class="input-label">
              {{ t('auth.newPassword') }}
            </label>
            <div class="group relative">
              <div
                class="pointer-events-none absolute inset-y-0 left-0 flex items-center pl-3.5 text-dimmed transition-colors duration-150 group-focus-within:text-primary"
                :class="{ 'text-error group-focus-within:text-error': errors.password }"
                aria-hidden="true"
              >
                <Icon name="lock" size="md" />
              </div>
              <input
                id="password"
                v-model="formData.password"
                :type="showPassword ? 'text' : 'password'"
                required
                autocomplete="new-password"
                :disabled="isLoading"
                :aria-invalid="Boolean(errors.password) || undefined"
                class="input pl-11 pr-11"
                :class="{ 'input-error': errors.password }"
                :placeholder="t('auth.newPasswordPlaceholder')"
                @input="errors.password = ''"
              />
              <button
                type="button"
                :aria-pressed="showPassword"
                :aria-label="t('auth.newPassword')"
                @click="showPassword = !showPassword"
                class="absolute inset-y-0 right-0 flex w-11 items-center justify-center rounded-md text-dimmed transition-[color,transform] duration-150 hover:text-default active:scale-95 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary motion-reduce:transition-none motion-reduce:active:scale-100"
              >
                <Icon v-if="showPassword" name="eyeOff" size="md" />
                <Icon v-else name="eye" size="md" />
              </button>
            </div>
            <Transition name="fade" mode="out-in">
              <p
                v-if="errors.password"
                key="error"
                role="alert"
                class="mt-1.5 flex items-center gap-1.5 text-xs text-error"
                data-testid="reset-password-error"
              >
                <Icon name="exclamationCircle" size="xs" class="shrink-0" />
                <span>{{ errors.password }}</span>
              </p>
              <p
                v-else
                key="hint"
                class="mt-1.5 flex items-center gap-1.5 text-xs transition-colors duration-150"
                :class="passwordLengthValid ? 'text-emerald-600 dark:text-emerald-400' : 'text-muted'"
              >
                <Icon
                  :name="passwordLengthValid ? 'checkCircle' : 'infoCircle'"
                  size="xs"
                  class="shrink-0"
                />
                <span>{{ t('auth.passwordHint') }}</span>
              </p>
            </Transition>
          </div>

          <!-- Confirm Password Input -->
          <div>
            <label for="confirmPassword" class="input-label">
              {{ t('auth.confirmPassword') }}
            </label>
            <div class="group relative">
              <div
                class="pointer-events-none absolute inset-y-0 left-0 flex items-center pl-3.5 transition-colors duration-150"
                :class="
                  errors.confirmPassword || confirmMismatch
                    ? 'text-error'
                    : passwordsMatch
                      ? 'text-emerald-600 dark:text-emerald-400'
                      : 'text-dimmed group-focus-within:text-primary'
                "
                aria-hidden="true"
              >
                <Icon :name="passwordsMatch ? 'checkCircle' : 'lock'" size="md" />
              </div>
              <input
                id="confirmPassword"
                v-model="formData.confirmPassword"
                :type="showConfirmPassword ? 'text' : 'password'"
                required
                autocomplete="new-password"
                :disabled="isLoading"
                :aria-invalid="Boolean(errors.confirmPassword || confirmMismatch) || undefined"
                class="input pl-11 pr-11"
                :class="{ 'input-error': errors.confirmPassword || confirmMismatch }"
                :placeholder="t('auth.confirmPasswordPlaceholder')"
                @input="errors.confirmPassword = ''"
              />
              <button
                type="button"
                :aria-pressed="showConfirmPassword"
                :aria-label="t('auth.confirmPassword')"
                @click="showConfirmPassword = !showConfirmPassword"
                class="absolute inset-y-0 right-0 flex w-11 items-center justify-center rounded-md text-dimmed transition-[color,transform] duration-150 hover:text-default active:scale-95 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary motion-reduce:transition-none motion-reduce:active:scale-100"
              >
                <Icon v-if="showConfirmPassword" name="eyeOff" size="md" />
                <Icon v-else name="eye" size="md" />
              </button>
            </div>
            <Transition name="fade">
              <p
                v-if="errors.confirmPassword || confirmMismatch"
                role="alert"
                class="mt-1.5 flex items-center gap-1.5 text-xs text-error"
                data-testid="reset-confirm-password-error"
              >
                <Icon name="exclamationCircle" size="xs" class="shrink-0" />
                <span>{{ errors.confirmPassword || t('auth.passwordsDoNotMatch') }}</span>
              </p>
            </Transition>
          </div>

          <!-- Submit Button -->
          <button
            type="submit"
            :disabled="isLoading"
            class="btn btn-primary w-full"
          >
            <svg
              v-if="isLoading"
              class="-ml-1 mr-1.5 h-4 w-4 animate-spin text-white motion-reduce:animate-none"
              fill="none"
              viewBox="0 0 24 24"
            >
              <circle
                class="opacity-25"
                cx="12"
                cy="12"
                r="10"
                stroke="currentColor"
                stroke-width="4"
              ></circle>
              <path
                class="opacity-75"
                fill="currentColor"
                d="M4 12a8 8 0 018-8V0C5.373 0 0 5.373 0 12h4zm2 5.291A7.962 7.962 0 014 12H0c0 3.042 1.135 5.824 3 7.938l3-2.647z"
              ></path>
            </svg>
            <Icon v-else name="checkCircle" size="md" class="mr-1" />
            {{ isLoading ? t('auth.resettingPassword') : t('auth.resetPassword') }}
          </button>
        </form>
      </Transition>
    </div>

    <!-- Footer -->
    <template #footer>
      <p class="text-muted">
        {{ t('auth.rememberedPassword') }}
        <router-link
          to="/login"
          class="rounded-sm font-medium text-primary transition-colors hover:text-primary/80 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
        >
          {{ t('auth.signIn') }}
        </router-link>
      </p>
    </template>
  </AuthLayout>
</template>

<script setup lang="ts">
import { ref, reactive, computed, onMounted, watch } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import AuthLayout from '@/components/layout/AuthLayout.vue'
import Icon from '@/components/icons/Icon.vue'
import { useAppStore } from '@/stores'
import { resetPassword } from '@/api/auth'

const { t } = useI18n()

// ==================== Router & Stores ====================

const route = useRoute()
const appStore = useAppStore()

// ==================== State ====================

const isLoading = ref<boolean>(false)
const isSuccess = ref<boolean>(false)
const errorMessage = ref<string>('')
const showPassword = ref<boolean>(false)
const showConfirmPassword = ref<boolean>(false)

// URL parameters (initialized synchronously to avoid an initial invalid-link flash before mount)
const email = ref<string>((route.query.email as string) || '')
const token = ref<string>((route.query.token as string) || '')

const formData = reactive({
  password: '',
  confirmPassword: ''
})

const errors = reactive({
  password: '',
  confirmPassword: ''
})

const validationToastMessage = computed(
  () => errors.password || errors.confirmPassword || ''
)

watch(validationToastMessage, (value, previousValue) => {
  if (value && value !== previousValue) {
    appStore.showError(value)
  }
})

// Check if the reset link is valid (has email and token)
const isInvalidLink = computed(() => !email.value || !token.value)
const passwordLengthValid = computed(() => Array.from(formData.password).length >= 8)
const passwordsMatch = computed(
  () =>
    passwordLengthValid.value &&
    formData.confirmPassword.length > 0 &&
    formData.password === formData.confirmPassword
)
const confirmMismatch = computed(
  () =>
    formData.confirmPassword.length > 0 &&
    formData.password !== formData.confirmPassword
)

// ==================== Lifecycle ====================

onMounted(() => {
  if (!email.value || !token.value) {
    appStore.showError(t('auth.invalidResetLink'))
  }
})

// ==================== Validation ====================

function validateForm(): boolean {
  errors.password = ''
  errors.confirmPassword = ''

  let isValid = true

  // Password validation
  if (!formData.password) {
    errors.password = t('auth.passwordRequired')
    isValid = false
  } else if (Array.from(formData.password).length < 8) {
    errors.password = t('auth.passwordMinLength')
    isValid = false
  }

  // Confirm password validation
  if (!formData.confirmPassword) {
    errors.confirmPassword = t('auth.confirmPasswordRequired')
    isValid = false
  } else if (formData.password !== formData.confirmPassword) {
    errors.confirmPassword = t('auth.passwordsDoNotMatch')
    isValid = false
  }

  return isValid
}

// ==================== Form Handlers ====================

async function handleSubmit(): Promise<void> {
  errorMessage.value = ''

  if (!validateForm()) {
    return
  }

  isLoading.value = true

  try {
    await resetPassword({
      email: email.value,
      token: token.value,
      new_password: formData.password
    })

    isSuccess.value = true
    appStore.showSuccess(t('auth.passwordResetSuccess'))
  } catch (error: unknown) {
    const err = error as { message?: string; response?: { data?: { detail?: string; code?: string } } }

    // Check for invalid/expired token error
    if (err.response?.data?.code === 'INVALID_RESET_TOKEN') {
      errorMessage.value = t('auth.invalidOrExpiredToken')
    } else if (err.response?.data?.detail) {
      errorMessage.value = err.response.data.detail
    } else if (err.message) {
      errorMessage.value = err.message
    } else {
      errorMessage.value = t('auth.resetPasswordFailed')
    }

    appStore.showError(errorMessage.value)
  } finally {
    isLoading.value = false
  }
}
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
