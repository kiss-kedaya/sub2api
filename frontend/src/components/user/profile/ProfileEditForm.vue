<template>
  <div :class="props.embedded ? 'space-y-4' : 'overflow-hidden rounded-lg bg-default shadow-xs ring ring-default dark:shadow-none'">
    <div
      v-if="!props.embedded"
      class="border-b border-default px-5 py-4 sm:px-6"
    >
      <h2 class="text-base font-semibold text-highlighted">
        {{ t('profile.editProfile') }}
      </h2>
    </div>
    <div :class="props.embedded ? '' : 'p-5 sm:p-6'">
      <form @submit.prevent="handleUpdateProfile" class="space-y-4">
        <div v-if="props.embedded">
          <p class="text-sm font-semibold text-highlighted">
            {{ t('profile.editProfile') }}
          </p>
        </div>
        <div>
          <label for="username" class="input-label">
            {{ t('profile.username') }}
          </label>
          <UInput
            id="username"
            v-model="username"
            type="text"
            class="w-full"
            :placeholder="t('profile.enterUsername')"
          />
        </div>

        <div class="flex justify-end pt-4">
          <UButton type="submit" :disabled="loading" :loading="loading">
            {{ loading ? t('profile.updating') : t('profile.updateProfile') }}
          </UButton>
        </div>
      </form>
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAuthStore } from '@/stores/auth'
import { useAppStore } from '@/stores/app'
import { userAPI } from '@/api'
import { extractApiErrorMessage } from '@/utils/apiError'

const props = withDefaults(defineProps<{
  initialUsername: string
  embedded?: boolean
}>(), {
  embedded: false,
})

const { t } = useI18n()
const authStore = useAuthStore()
const appStore = useAppStore()

const username = ref(props.initialUsername)
const loading = ref(false)

watch(() => props.initialUsername, (val) => {
  username.value = val
})

const handleUpdateProfile = async () => {
  if (!username.value.trim()) {
    appStore.showError(t('profile.usernameRequired'))
    return
  }

  const userId = authStore.user?.id
  const epoch = authStore.accountDataEpoch
  loading.value = true
  try {
    const updatedUser = await userAPI.updateProfile({
      username: username.value
    })
    const current = authStore.user
    if (!current || current.id !== userId || updatedUser.id !== userId || authStore.accountDataEpoch !== epoch) return

    // PUT /user omits the tenant scope supplied by /auth/me. Explicit response values win.
    authStore.user = {
      tenant_isolated: current.tenant_isolated,
      is_subsite_user: current.is_subsite_user,
      subsite_id: current.subsite_id,
      tenant_profile: current.tenant_profile,
      ...updatedUser,
    }
    appStore.showSuccess(t('profile.updateSuccess'))
  } catch (error: unknown) {
    if (authStore.accountDataEpoch !== epoch) return
    appStore.showError(extractApiErrorMessage(error, t('profile.updateFailed')))
  } finally {
    loading.value = false
  }
}
</script>
