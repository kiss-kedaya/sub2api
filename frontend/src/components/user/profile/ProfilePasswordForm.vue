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
      <form novalidate @submit.prevent="handleChangePassword" class="space-y-4">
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
    </div>
  </div>
</template>

<script setup lang="ts">
import { nextTick, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import { useAppStore } from '@/stores/app'
import { userAPI } from '@/api'
import { extractApiErrorMessage } from '@/utils/apiError'

const { t } = useI18n()
const appStore = useAppStore()
const props = withDefaults(defineProps<{
  embedded?: boolean
}>(), {
  embedded: false,
})

type InputRefTarget = { inputRef?: HTMLInputElement | null } | HTMLInputElement | null

const loading = ref(false)
const formError = ref('')
const showOldPassword = ref(false)
const showNewPassword = ref(false)
const showConfirmPassword = ref(false)
const oldPasswordRef = ref<InputRefTarget>(null)
const newPasswordRef = ref<InputRefTarget>(null)
const confirmPasswordRef = ref<InputRefTarget>(null)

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
