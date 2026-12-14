<template>
  <BaseDialog
    :show="show"
    :title="t('subsiteAdmin.users.createTitle')"
    width="normal"
    @close="emit('close')"
  >
    <UForm
      id="subsite-create-user-form"
      :state="form"
      class="space-y-4"
      data-testid="subsite-create-user-dialog"
      @submit="handleSubmit"
    >
      <UFormField :label="t('subsiteAdmin.users.createEmailLabel')" required>
        <UInput
          v-model="form.email"
          type="email"
          required
          autocomplete="off"
          :disabled="readOnly || submitting"
          class="w-full"
          :placeholder="t('subsiteAdmin.users.createEmailPlaceholder')"
          data-testid="subsite-create-user-email"
        />
      </UFormField>

      <UFormField
        :label="t('subsiteAdmin.users.createPasswordLabel')"
        :help="t('subsiteAdmin.users.createPasswordHint')"
        required
      >
        <div class="flex gap-2">
          <UInput
            v-model="form.password"
            :type="showPassword ? 'text' : 'password'"
            required
            minlength="8"
            autocomplete="new-password"
            :disabled="readOnly || submitting"
            class="flex-1"
            :placeholder="t('subsiteAdmin.users.createPasswordPlaceholder')"
            data-testid="subsite-create-user-password"
          />
          <UButton
            type="button"
            color="neutral"
            variant="outline"
            :icon="showPassword ? 'i-lucide-eye-off' : 'i-lucide-eye'"
            square
            class="min-h-9 min-w-9 shrink-0"
            :aria-label="showPassword ? t('subsiteAdmin.users.createHidePassword') : t('subsiteAdmin.users.createShowPassword')"
            :title="showPassword ? t('subsiteAdmin.users.createHidePassword') : t('subsiteAdmin.users.createShowPassword')"
            :disabled="readOnly || submitting"
            data-testid="subsite-create-user-toggle-password"
            @click="showPassword = !showPassword"
          />
          <UButton
            type="button"
            color="neutral"
            variant="outline"
            icon="i-lucide-refresh-cw"
            square
            class="min-h-9 min-w-9 shrink-0"
            :aria-label="t('subsiteAdmin.users.createGeneratePassword')"
            :title="t('subsiteAdmin.users.createGeneratePassword')"
            :disabled="readOnly || submitting"
            data-testid="subsite-create-user-generate-password"
            @click="generateRandomPassword"
          />
          <UButton
            type="button"
            color="neutral"
            variant="outline"
            icon="i-lucide-copy"
            square
            class="min-h-9 min-w-9 shrink-0"
            :aria-label="t('subsiteAdmin.users.createCopyPassword')"
            :title="t('subsiteAdmin.users.createCopyPassword')"
            :disabled="!form.password || submitting"
            data-testid="subsite-create-user-copy-password"
            @click="copyPassword"
          />
        </div>
      </UFormField>

      <UFormField :label="t('subsiteAdmin.users.createUsernameLabel')">
        <UInput
          v-model="form.username"
          maxlength="50"
          autocomplete="off"
          :disabled="readOnly || submitting"
          class="w-full"
          :placeholder="t('subsiteAdmin.users.createUsernamePlaceholder')"
          data-testid="subsite-create-user-username"
        />
      </UFormField>

      <div class="space-y-1.5 rounded-xl border border-default bg-elevated/45 p-3 text-xs text-muted">
        <p class="flex items-start gap-2">
          <UIcon name="i-lucide-info" class="mt-0.5 size-4 shrink-0 text-primary" />
          <span>{{ t('subsiteAdmin.users.createZeroBalanceNote') }}</span>
        </p>
        <p class="flex items-start gap-2">
          <UIcon name="i-lucide-shield-check" class="mt-0.5 size-4 shrink-0 text-warning" />
          <span>{{ t('subsiteAdmin.users.createStepUpNote') }}</span>
        </p>
      </div>
    </UForm>

    <template #footer>
      <div class="grid w-full grid-cols-2 gap-2 sm:flex sm:w-auto sm:justify-end">
        <UButton
          type="button"
          color="neutral"
          variant="subtle"
          class="min-h-10 justify-center"
          :label="t('common.cancel')"
          @click="emit('close')"
        />
        <UButton
          type="submit"
          form="subsite-create-user-form"
          color="primary"
          class="min-h-10 justify-center"
          :loading="submitting"
          :disabled="submitDisabled"
          :label="submitting ? t('subsiteAdmin.users.createSubmitting') : t('subsiteAdmin.users.createSubmit')"
          data-testid="subsite-create-user-submit"
        />
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import { useAppStore } from '@/stores/app'
import { useClipboard } from '@/composables/useClipboard'
import { isStepUpCancelled } from '@/composables/useStepUp'
import { subsiteAdminAPI, type SubsiteDownstreamUser } from '@/api/subsiteAdmin'
import { extractSubsiteErrorMessage } from '@/utils/subsiteFormat'
import { isRegistrationEmailFormatValid } from '@/utils/registrationEmailPolicy'
import { isUsernameValid } from '@/utils/usernamePolicy'

const props = defineProps<{
  show: boolean
  readOnly?: boolean
}>()

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'created', user: SubsiteDownstreamUser): void
}>()

const { t } = useI18n()
const appStore = useAppStore()
const { copyToClipboard } = useClipboard()

const form = reactive({
  email: '',
  password: '',
  username: '',
})
const showPassword = ref(false)
const submitting = ref(false)
let openSession = 0

const submitDisabled = computed(() =>
  Boolean(props.readOnly) || submitting.value || !form.email.trim() || !form.password,
)

watch(
  () => props.show,
  (visible) => {
    openSession++
    if (!visible) return
    form.email = ''
    form.password = ''
    form.username = ''
    showPassword.value = false
  },
  { immediate: true },
)

function generateRandomPassword() {
  const chars = 'ABCDEFGHJKLMNPQRSTUVWXYZabcdefghjkmnpqrstuvwxyz23456789!@#$%^&*'
  const length = 16
  let result = ''
  if (typeof globalThis.crypto?.getRandomValues === 'function') {
    const bytes = new Uint8Array(length)
    globalThis.crypto.getRandomValues(bytes)
    for (let i = 0; i < length; i++) {
      result += chars.charAt(bytes[i] % chars.length)
    }
  } else {
    for (let i = 0; i < length; i++) {
      result += chars.charAt(Math.floor(Math.random() * chars.length))
    }
  }
  form.password = result
  showPassword.value = true
}

function copyPassword() {
  if (!form.password) return
  void copyToClipboard(form.password, t('subsiteAdmin.users.createPasswordCopied'))
}

function utf8ByteLength(value: string): number {
  if (typeof TextEncoder !== 'undefined') {
    return new TextEncoder().encode(value).length
  }
  return value.length
}

async function handleSubmit() {
  if (submitDisabled.value) return
  const email = form.email.trim()
  if (!isRegistrationEmailFormatValid(email)) {
    appStore.showError(t('subsiteAdmin.users.createEmailInvalid'))
    return
  }
  const password = form.password
  if (!password.trim() || Array.from(password).length < 8 || utf8ByteLength(password) > 72) {
    appStore.showError(t('subsiteAdmin.users.createPasswordInvalid'))
    return
  }
  const username = form.username.trim()
  if (username && !isUsernameValid(username)) {
    appStore.showError(t('subsiteAdmin.users.createUsernameInvalid'))
    return
  }

  const session = openSession
  submitting.value = true
  try {
    const created = await subsiteAdminAPI.createUser({
      email,
      password,
      ...(username ? { username } : {}),
    })
    appStore.showSuccess(t('subsiteAdmin.users.createSuccess', { email: created.email }))
    emit('created', created)
    if (session === openSession) emit('close')
  } catch (error) {
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    submitting.value = false
  }
}
</script>
