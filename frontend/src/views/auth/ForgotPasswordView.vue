<template>
  <AuthLayout>
    <div class="space-y-6">
      <!-- Title -->
      <div class="text-center">
        <div
          class="mx-auto mb-3 inline-flex size-11 items-center justify-center rounded-xl bg-primary/10 text-primary ring-1 ring-inset ring-primary/20"
          aria-hidden="true"
        >
          <Icon name="mail" size="md" />
        </div>
        <h2 class="auth-heading">
          {{ t('auth.forgotPasswordTitle') }}
        </h2>
        <p class="auth-sub mt-1.5">
          {{ t('auth.forgotPasswordHint') }}
        </p>
      </div>

      <Transition name="auth-state" mode="out-in">
        <!-- Success State -->
        <div v-if="isSubmitted" key="submitted" class="space-y-5" data-testid="forgot-password-success">
          <div class="rounded-xl border border-emerald-500/25 bg-emerald-500/8 p-5">
            <div class="flex flex-col items-center gap-3 text-center">
              <div
                class="auth-success-badge flex size-12 items-center justify-center rounded-full bg-emerald-500/15 text-emerald-600 ring-1 ring-inset ring-emerald-500/25 dark:text-emerald-400"
              >
                <Icon name="checkCircle" size="lg" />
              </div>
              <div class="space-y-1.5">
                <h3 class="text-base font-semibold text-highlighted">
                  {{ t('auth.resetEmailSent') }}
                </h3>
                <p
                  v-if="submittedEmail"
                  class="inline-block max-w-full truncate rounded-lg bg-default px-2.5 py-1 font-mono text-xs text-highlighted ring-1 ring-inset ring-default"
                  data-testid="forgot-password-submitted-email"
                >
                  {{ submittedEmail }}
                </p>
                <p class="text-xs leading-5 text-muted">
                  {{ t('auth.resetEmailSentHint') }}
                </p>
              </div>
            </div>
          </div>

          <div class="space-y-2.5">
            <router-link
              to="/login"
              class="btn btn-primary inline-flex w-full items-center justify-center gap-2"
            >
              <Icon name="arrowLeft" size="sm" />
              {{ t('auth.backToLogin') }}
            </router-link>
            <button
              type="button"
              class="btn btn-secondary w-full"
              data-testid="forgot-password-retry"
              @click="resetToForm"
            >
              {{ t('auth.requestNewResetLink') }}
            </button>
          </div>
        </div>

        <!-- Form State -->
        <form v-else key="form" @submit.prevent="handleSubmit" class="space-y-5">
          <UAlert
            v-if="errorMessage"
            role="alert"
            color="error"
            variant="subtle"
            icon="i-lucide-circle-alert"
            :description="errorMessage"
            data-testid="forgot-password-error-alert"
          />

          <!-- Email Input -->
          <div>
            <label for="email" class="input-label">
              {{ t('auth.emailLabel') }}
            </label>
            <div class="group relative">
              <div
                class="pointer-events-none absolute inset-y-0 left-0 flex items-center pl-3.5 text-dimmed transition-colors duration-150 group-focus-within:text-primary"
                :class="{ 'text-error group-focus-within:text-error': errors.email }"
                aria-hidden="true"
              >
                <Icon name="mail" size="md" />
              </div>
              <input
                id="email"
                ref="emailInput"
                v-model="formData.email"
                type="email"
                required
                autocomplete="email"
                :disabled="isLoading"
                :aria-invalid="Boolean(errors.email) || undefined"
                class="input pl-11"
                :class="{ 'input-error': errors.email }"
                :placeholder="t('auth.emailPlaceholder')"
                @input="errors.email = ''; errorMessage = ''"
              />
            </div>
            <Transition name="fade">
              <p
                v-if="errors.email"
                role="alert"
                class="mt-1.5 flex items-center gap-1.5 text-xs text-error"
                data-testid="forgot-password-email-error"
              >
                <Icon name="exclamationCircle" size="xs" class="shrink-0" />
                <span>{{ errors.email }}</span>
              </p>
            </Transition>
          </div>

          <!-- Turnstile Widget -->
          <div v-if="captchaEnabled">
            <TurnstileWidget
              ref="turnstileRef"
              :turnstile-enabled="turnstileEnabled"
              :turnstile-site-key="turnstileSiteKey"
              :tencent-enabled="tencentCaptchaEnabled"
              :tencent-app-id="tencentCaptchaAppId"
              :tencent-region="tencentCaptchaRegion"
              :aliyun-enabled="aliyunCaptchaEnabled"
              :aliyun-scene-id="aliyunCaptchaSceneId"
              :aliyun-prefix="aliyunCaptchaPrefix"
              :aliyun-region="aliyunCaptchaRegion"
              @verify="onTurnstileVerify"
              @expire="onTurnstileExpire"
              @error="onTurnstileError"
            />
          </div>

          <!-- Submit Button -->
          <button
            type="submit"
            :disabled="isLoading || (turnstileEnabled && !turnstileToken)"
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
            <Icon v-else name="mail" size="md" class="mr-1" />
            {{ isLoading ? t('auth.sendingResetLink') : t('auth.sendResetLink') }}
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
import { computed, nextTick, ref, reactive, onMounted, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import AuthLayout from '@/components/layout/AuthLayout.vue'
import Icon from '@/components/icons/Icon.vue'
import TurnstileWidget from '@/components/CaptchaChallenge.vue'
import { useAppStore } from '@/stores'
import { getPublicSettings, forgotPassword } from '@/api/auth'

const { t } = useI18n()

// ==================== Stores ====================

const appStore = useAppStore()

// ==================== State ====================

const isLoading = ref<boolean>(false)
const isSubmitted = ref<boolean>(false)
const submittedEmail = ref<string>('')
const errorMessage = ref<string>('')
const emailInput = ref<HTMLInputElement | null>(null)

// Public settings
const turnstileEnabled = ref<boolean>(false)
const turnstileSiteKey = ref<string>('')
const tencentCaptchaEnabled = ref<boolean>(false)
const tencentCaptchaAppId = ref<string>('')
const tencentCaptchaRegion = ref<string>('cn')
const aliyunCaptchaEnabled = ref<boolean>(false)
const aliyunCaptchaSceneId = ref<string>('')
const aliyunCaptchaPrefix = ref<string>('')
const aliyunCaptchaRegion = ref<string>('cn')

// Turnstile
const turnstileRef = ref<InstanceType<typeof TurnstileWidget> | null>(null)
const turnstileToken = ref<string>('')
const tencentCaptchaRandstr = ref<string>('')
const aliyunCaptchaReady = computed(
  () =>
    aliyunCaptchaEnabled.value &&
    Boolean(aliyunCaptchaSceneId.value) &&
    Boolean(aliyunCaptchaPrefix.value)
)
// 动作触发式验证码（腾讯/阿里云）：提交时弹窗验证
const actionCaptchaEnabled = computed(
  () =>
    (tencentCaptchaEnabled.value && Boolean(tencentCaptchaAppId.value)) ||
    aliyunCaptchaReady.value
)
const captchaEnabled = computed(
  () =>
    (turnstileEnabled.value && Boolean(turnstileSiteKey.value)) || actionCaptchaEnabled.value
)

const formData = reactive({
  email: ''
})

const errors = reactive({
  email: '',
  turnstile: ''
})

const validationToastMessage = computed(() => errors.email || errors.turnstile || '')

watch(validationToastMessage, (value, previousValue) => {
  if (value && value !== previousValue) {
    appStore.showError(value)
  }
})

// ==================== Lifecycle ====================

onMounted(async () => {
  try {
    const settings = await getPublicSettings()
    turnstileEnabled.value = settings.turnstile_enabled
    turnstileSiteKey.value = settings.turnstile_site_key || ''
    tencentCaptchaEnabled.value = settings.tencent_captcha_enabled === true
    tencentCaptchaAppId.value = settings.tencent_captcha_app_id || ''
    tencentCaptchaRegion.value = settings.tencent_captcha_region || 'cn'
    aliyunCaptchaEnabled.value = settings.aliyun_captcha_enabled === true
    aliyunCaptchaSceneId.value = settings.aliyun_captcha_scene_id || ''
    aliyunCaptchaPrefix.value = settings.aliyun_captcha_prefix || ''
    aliyunCaptchaRegion.value = settings.aliyun_captcha_region || 'cn'
  } catch (error) {
    console.error('Failed to load public settings:', error)
  }

  if (window.matchMedia?.('(pointer: fine)').matches) {
    await nextTick()
    emailInput.value?.focus()
  }
})

// ==================== Turnstile Handlers ====================

function onTurnstileVerify(token: string, randstr = ''): void {
  turnstileToken.value = token
  tencentCaptchaRandstr.value = randstr
  errors.turnstile = ''
}

function onTurnstileExpire(): void {
  turnstileToken.value = ''
  tencentCaptchaRandstr.value = ''
  errors.turnstile = t('auth.turnstileExpired')
}

function onTurnstileError(): void {
  turnstileToken.value = ''
  tencentCaptchaRandstr.value = ''
  errors.turnstile = t('auth.turnstileFailed')
}

function resetCaptchaProof(): void {
  turnstileRef.value?.reset()
  turnstileToken.value = ''
  tencentCaptchaRandstr.value = ''
  errors.turnstile = ''
}

async function acquireActionProof(): Promise<boolean> {
  if (!actionCaptchaEnabled.value) return true

  const proof = await turnstileRef.value?.verifyAction()
  if (!proof) return false

  turnstileToken.value = proof.token
  tencentCaptchaRandstr.value = proof.randstr
  return true
}

// ==================== Validation ====================

function validateForm(): boolean {
  errors.email = ''
  errors.turnstile = ''

  let isValid = true

  // Email validation
  if (!formData.email.trim()) {
    errors.email = t('auth.emailRequired')
    isValid = false
  } else if (!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(formData.email)) {
    errors.email = t('auth.invalidEmail')
    isValid = false
  }

  // Turnstile validation
  if (turnstileEnabled.value && !turnstileToken.value) {
    errors.turnstile = t('auth.completeVerification')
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

  if (!(await acquireActionProof())) {
    return
  }

  isLoading.value = true

  try {
    await forgotPassword({
      email: formData.email,
      turnstile_token:
        turnstileEnabled.value || aliyunCaptchaEnabled.value ? turnstileToken.value : undefined,
      tencent_captcha_ticket: tencentCaptchaEnabled.value ? turnstileToken.value : undefined,
      tencent_captcha_randstr: tencentCaptchaEnabled.value ? tencentCaptchaRandstr.value : undefined
    })

    submittedEmail.value = formData.email.trim()
    isSubmitted.value = true
    appStore.showSuccess(t('auth.resetEmailSent'))
  } catch (error: unknown) {
    const err = error as { message?: string; response?: { data?: { detail?: string } } }

    if (err.response?.data?.detail) {
      errorMessage.value = err.response.data.detail
    } else if (err.message) {
      errorMessage.value = err.message
    } else {
      errorMessage.value = t('auth.sendResetLinkFailed')
    }

    appStore.showError(errorMessage.value)
  } finally {
    if (captchaEnabled.value) {
      resetCaptchaProof()
    }
    isLoading.value = false
  }
}

async function resetToForm(): Promise<void> {
  isSubmitted.value = false
  errorMessage.value = ''
  errors.email = ''
  if (window.matchMedia?.('(pointer: fine)').matches) {
    await nextTick()
    emailInput.value?.focus()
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
