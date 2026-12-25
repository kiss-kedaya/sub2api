<template>
  <div class="overflow-hidden rounded-lg bg-default shadow-xs ring ring-default dark:shadow-none">
    <div class="flex items-center gap-1.5 border-b border-default px-5 py-4 sm:px-6">
      <h2 class="text-base font-semibold text-highlighted">
        {{ title || t('profile.bark.title') }}
      </h2>
      <HelpTooltip
        trigger="auto"
        side="bottom"
        width-class="w-72"
        :content="`${description || t('profile.bark.description')} ${t('profile.bark.changeVerificationHint')}`"
        :aria-label="title || t('profile.bark.title')"
      />
    </div>
    <div class="space-y-5 p-5 sm:p-6">
      <div v-if="loadError" role="alert" class="text-sm text-red-600 dark:text-red-400">
        <p>{{ loadError }}</p>
        <UButton
          type="button"
          color="neutral"
          variant="outline"
          size="sm"
          class="mt-2"
          :disabled="loading"
          :loading="loading"
          data-test="bark-refresh"
          @click="refresh"
        >
          {{ t('common.refresh') }}
        </UButton>
      </div>
      <div class="flex items-center gap-2 text-sm">
        <span
          class="inline-block h-2 w-2 rounded-full"
          :class="status.configured ? 'bg-green-500' : 'bg-dimmed'"
        ></span>
        <span class="text-muted">
          {{ status.configured ? t('profile.bark.configured') : t('profile.bark.notConfigured') }}
        </span>
      </div>

      <div>
        <div class="mb-1.5 flex items-center gap-1">
          <label for="bark-device-key" class="input-label mb-0">{{ t('profile.bark.deviceKey') }}</label>
          <HelpTooltip
            trigger="auto"
            side="bottom"
            width-class="w-72"
            :content="t(status.configured ? 'profile.bark.keepKeyHint' : 'profile.bark.deviceKeyHint')"
            :aria-label="t('profile.bark.deviceKey')"
          />
        </div>
        <UInput
          id="bark-device-key"
          v-model="deviceKey"
          type="password"
          autocomplete="off"
          spellcheck="false"
          :disabled="loading || saving || !!loadError"
          class="w-full"
          :placeholder="t('profile.bark.deviceKeyPlaceholder')"
        />
      </div>

      <div class="flex items-center justify-between">
        <label for="bark-enabled" class="input-label mb-0">{{ t('profile.bark.enabled') }}</label>
        <USwitch
          id="bark-enabled"
          v-model="enabled"
          size="xl"
          :disabled="loading || saving || !!loadError"
          data-test="bark-enabled"
        />
      </div>

      <div class="flex items-center gap-2">
        <UButton
          type="button"
          size="sm"
          :disabled="loading || saving || !!loadError || (!deviceKey.trim() && !status.configured)"
          :loading="saving"
          data-test="bark-save"
          @click="save"
        >
          {{ saving ? t('common.saving') : t('profile.bark.save') }}
        </UButton>
        <UButton
          v-if="status.configured"
          type="button"
          color="neutral"
          variant="outline"
          size="sm"
          :disabled="loading || saving || !!loadError"
          data-test="bark-clear"
          @click="clear"
        >
          {{ t('profile.bark.clear') }}
        </UButton>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted, onUnmounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import { useAppStore } from '@/stores/app'
import { userAPI, type BarkSettings } from '@/api/user'
import { extractApiErrorMessage } from '@/utils/apiError'

const { t } = useI18n()
const appStore = useAppStore()
defineProps<{ title?: string; description?: string }>()

const status = ref<BarkSettings>({ configured: false, enabled: false })
const deviceKey = ref('')
const enabled = ref(false)
const saving = ref(false)
const loading = ref(true)
const loadError = ref('')
let disposed = false

async function refresh() {
  loading.value = true
  loadError.value = ''
  try {
    status.value = await userAPI.getBarkSettings()
    enabled.value = status.value.enabled
  } catch {
    loadError.value = t('profile.bark.loadFailed')
  } finally {
    loading.value = false
  }
}
onMounted(refresh)
onUnmounted(() => {
  disposed = true
  deviceKey.value = ''
})

async function requestChange(key: string | undefined, nextEnabled: boolean, successKey: string) {
  saving.value = true
  try {
    // The backend keeps this endpoint step-up free: the Bark key only controls
    // where this user's own notifications go, it is encrypted at rest, and the
    // original device is notified before the change is applied.
    await userAPI.updateBarkSettings(key, nextEnabled)
    deviceKey.value = ''
    await refresh()
    if (!disposed) appStore.showSuccess(t(successKey))
  } catch (err: unknown) {
    if (!disposed) appStore.showError(extractApiErrorMessage(err, t('common.error')))
  } finally {
    saving.value = false
  }
}

async function save() {
  if (loading.value || saving.value || loadError.value || (!deviceKey.value.trim() && !status.value.configured)) return
  await requestChange(deviceKey.value.trim() || undefined, enabled.value, 'profile.bark.saved')
}

async function clear() {
  if (loading.value || saving.value || loadError.value || !status.value.configured) return
  await requestChange('', false, 'profile.bark.cleared')
}
</script>
