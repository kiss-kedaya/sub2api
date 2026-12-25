<template>
  <template v-for="channel in visibleChannels" :key="channel">
    <div
      :data-testid="`profile-webhook-card-${channel}`"
      class="overflow-hidden rounded-lg bg-default shadow-xs ring ring-default dark:shadow-none"
    >
      <div class="border-b border-default px-5 py-4 sm:px-6">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <div class="flex items-center gap-1.5">
            <h2 class="text-base font-semibold text-highlighted">
              {{ channelTitle(channel) }}
            </h2>
            <HelpTooltip
              trigger="auto"
              side="bottom"
              width-class="w-72"
              :content="channelDescription(channel)"
              :aria-label="channelTitle(channel)"
            />
          </div>
          <div class="flex items-center gap-2 text-xs">
            <span
              class="inline-block h-2 w-2 shrink-0 rounded-full"
              :class="channels[channel].configured ? 'bg-emerald-500' : 'bg-dimmed'"
            ></span>
            <span class="text-muted">
              {{ channels[channel].configured ? t('profile.webhookChannels.configured') : t('profile.webhookChannels.notConfigured') }}
            </span>
          </div>
        </div>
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
            :data-test="`webhook-refresh-${channel}`"
            @click="refresh"
          >
            {{ t('common.refresh') }}
          </UButton>
        </div>

        <div>
          <div class="mb-1.5 flex items-center gap-1">
            <label :for="`webhook-url-${channel}`" class="input-label mb-0">
              {{ t('profile.webhookChannels.webhookUrl') }}
            </label>
            <HelpTooltip
              trigger="auto"
              side="bottom"
              width-class="w-72"
              :content="channels[channel].configured ? t('profile.webhookChannels.keepUrlHint') : channelUrlHint(channel)"
              :aria-label="t('profile.webhookChannels.webhookUrl')"
            />
          </div>
          <UInput
            :id="`webhook-url-${channel}`"
            v-model="drafts[channel].url"
            type="password"
            autocomplete="new-password"
            spellcheck="false"
            :disabled="isChannelBusy(channel) || !!loadError"
            class="w-full"
            :placeholder="channelUrlPlaceholder(channel)"
            :data-test="`webhook-url-${channel}`"
          />
        </div>

        <div v-if="channel === 'feishu'" class="space-y-2.5">
          <div>
            <div class="mb-1.5 flex items-center gap-1">
              <label for="webhook-secret-feishu" class="input-label mb-0">
                {{ t('profile.webhookChannels.signingSecret') }}
              </label>
              <HelpTooltip
                trigger="auto"
                side="bottom"
                width-class="w-72"
                :content="t('profile.webhookChannels.signingSecretHint')"
                :aria-label="t('profile.webhookChannels.signingSecret')"
              />
            </div>
            <UInput
              id="webhook-secret-feishu"
              v-model="drafts.feishu.secret"
              type="password"
              autocomplete="new-password"
              spellcheck="false"
              :disabled="isChannelBusy('feishu') || !!loadError || (drafts.feishu.clearSecret && !drafts.feishu.url.trim())"
              class="w-full"
              :placeholder="channels.feishu.secret_configured && !drafts.feishu.url.trim()
                ? t('profile.webhookChannels.keepSecretPlaceholder')
                : t('profile.webhookChannels.signingSecretPlaceholder')"
              data-test="webhook-secret-feishu"
            />
          </div>
          <UCheckbox
            v-if="channels.feishu.secret_configured && !drafts.feishu.url.trim()"
            v-model="drafts.feishu.clearSecret"
            :disabled="isChannelBusy('feishu') || !!loadError"
            :label="t('profile.webhookChannels.clearSecret')"
            data-test="webhook-clear-secret-feishu"
          />
        </div>

        <div class="flex items-center justify-between gap-3">
          <label :for="`webhook-enabled-${channel}`" class="input-label mb-0">
            {{ t('profile.webhookChannels.enabled') }}
          </label>
          <USwitch
            :id="`webhook-enabled-${channel}`"
            v-model="drafts[channel].enabled"
            size="xl"
            :disabled="isChannelBusy(channel) || !!loadError"
            :data-test="`webhook-enabled-${channel}`"
          />
        </div>

        <div class="flex flex-wrap items-center gap-2">
          <UButton
            type="button"
            size="sm"
            :disabled="isChannelBusy(channel) || !!loadError || (!drafts[channel].url.trim() && !channels[channel].configured)"
            :loading="saving[channel]"
            :data-test="`webhook-save-${channel}`"
            @click="save(channel)"
          >
            {{ saving[channel] ? t('common.saving') : t('profile.webhookChannels.save') }}
          </UButton>
          <UButton
            v-if="channels[channel].configured"
            type="button"
            color="neutral"
            variant="outline"
            size="sm"
            icon="i-kubai-send"
            :disabled="isChannelBusy(channel) || !!loadError || hasUnsavedCredentialChanges(channel)"
            :loading="testing[channel]"
            :data-test="`webhook-test-${channel}`"
            @click="sendTest(channel)"
          >
            {{ testing[channel] ? t('profile.webhookChannels.testing') : t('profile.webhookChannels.test') }}
          </UButton>
          <UButton
            v-if="channels[channel].configured"
            type="button"
            color="neutral"
            variant="outline"
            size="sm"
            :disabled="isChannelBusy(channel) || !!loadError"
            :data-test="`webhook-clear-${channel}`"
            @click="clear(channel)"
          >
            {{ t('profile.webhookChannels.clear') }}
          </UButton>
        </div>

        <p
          v-if="channels[channel].configured && hasUnsavedCredentialChanges(channel)"
          class="text-xs text-dimmed"
        >
          {{ t('profile.webhookChannels.saveBeforeTest') }}
        </p>
      </div>
    </div>
  </template>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import { useAppStore } from '@/stores/app'
import {
  userAPI,
  type UpdateUserNotifyChannelRequest,
  type UserNotifyChannelStatus,
  type UserNotifyChannelType,
} from '@/api/user'
import { extractApiErrorMessage } from '@/utils/apiError'

const props = withDefaults(defineProps<{
  feishuEnabled?: boolean
  wecomEnabled?: boolean
}>(), {
  feishuEnabled: true,
  wecomEnabled: true,
})

const { t } = useI18n()
const appStore = useAppStore()

const visibleChannels = computed<UserNotifyChannelType[]>(() => {
  const list: UserNotifyChannelType[] = []
  if (props.feishuEnabled) list.push('feishu')
  if (props.wecomEnabled) list.push('wecom')
  return list
})

const channels = reactive<Record<UserNotifyChannelType, UserNotifyChannelStatus>>({
  feishu: { channel_type: 'feishu', configured: false, secret_configured: false, enabled: false },
  wecom: { channel_type: 'wecom', configured: false, secret_configured: false, enabled: false },
})

const drafts = reactive<Record<UserNotifyChannelType, { url: string; secret: string; clearSecret: boolean; enabled: boolean }>>({
  feishu: { url: '', secret: '', clearSecret: false, enabled: false },
  wecom: { url: '', secret: '', clearSecret: false, enabled: false },
})

const saving = reactive<Record<UserNotifyChannelType, boolean>>({
  feishu: false,
  wecom: false,
})

const testing = reactive<Record<UserNotifyChannelType, boolean>>({
  feishu: false,
  wecom: false,
})

const loading = ref(false)
const loadError = ref('')
let disposed = false
let refreshSeq = 0

function channelTitle(channel: UserNotifyChannelType): string {
  return channel === 'feishu'
    ? t('profile.webhookChannels.feishu.title')
    : t('profile.webhookChannels.wecom.title')
}

function channelDescription(channel: UserNotifyChannelType): string {
  return channel === 'feishu'
    ? t('profile.webhookChannels.feishu.description')
    : t('profile.webhookChannels.wecom.description')
}

function channelUrlPlaceholder(channel: UserNotifyChannelType): string {
  return channel === 'feishu'
    ? t('profile.webhookChannels.feishu.urlPlaceholder')
    : t('profile.webhookChannels.wecom.urlPlaceholder')
}

function channelUrlHint(channel: UserNotifyChannelType): string {
  return channel === 'feishu'
    ? t('profile.webhookChannels.feishu.urlHint')
    : t('profile.webhookChannels.wecom.urlHint')
}

function isChannelBusy(channel: UserNotifyChannelType): boolean {
  return loading.value || saving[channel] || testing[channel]
}

function hasUnsavedCredentialChanges(channel: UserNotifyChannelType): boolean {
  const draft = drafts[channel]
  return draft.url.trim().length > 0 || draft.secret.trim().length > 0 || draft.clearSecret
}

function applyStatus(status: UserNotifyChannelStatus): void {
  const ch = status.channel_type
  channels[ch] = {
    channel_type: ch,
    configured: Boolean(status.configured),
    secret_configured: Boolean(status.secret_configured),
    enabled: Boolean(status.enabled),
  }
  drafts[ch].enabled = channels[ch].enabled
}

function clearDraftSecrets(channel: UserNotifyChannelType): void {
  drafts[channel].url = ''
  drafts[channel].secret = ''
  drafts[channel].clearSecret = false
}

async function refresh(): Promise<void> {
  const seq = ++refreshSeq
  if (visibleChannels.value.length === 0) {
    loadError.value = ''
    loading.value = false
    return
  }
  loading.value = true
  loadError.value = ''
  try {
    const list = await userAPI.getNotifyChannels()
    if (disposed || seq !== refreshSeq) return
    const byType = new Map<UserNotifyChannelType, UserNotifyChannelStatus>(
      list.map((item) => [item.channel_type, item]),
    )
    for (const ch of ['feishu', 'wecom'] as const) {
      applyStatus(byType.get(ch) ?? {
        channel_type: ch,
        configured: false,
        secret_configured: false,
        enabled: false,
      })
    }
  } catch {
    if (!disposed && seq === refreshSeq) {
      loadError.value = t('profile.webhookChannels.loadFailed')
    }
  } finally {
    if (!disposed && seq === refreshSeq) {
      loading.value = false
    }
  }
}

watch(
  () => drafts.feishu.url,
  (nextUrl) => {
    if (nextUrl.trim() && drafts.feishu.clearSecret) {
      drafts.feishu.clearSecret = false
    }
  },
)

watch(
  () => visibleChannels.value.join(','),
  (next, prev) => {
    if (next && next !== prev) {
      void refresh()
    }
  },
)

onMounted(() => {
  if (visibleChannels.value.length > 0) {
    void refresh()
  }
})

onUnmounted(() => {
  disposed = true
  clearDraftSecrets('feishu')
  clearDraftSecrets('wecom')
})

async function save(channel: UserNotifyChannelType): Promise<void> {
  const draft = drafts[channel]
  if (isChannelBusy(channel) || loadError.value || (!draft.url.trim() && !channels[channel].configured)) {
    return
  }
  const payload: UpdateUserNotifyChannelRequest = {
    enabled: draft.enabled,
  }
  const trimmedUrl = draft.url.trim()
  if (trimmedUrl) {
    payload.webhook_url = trimmedUrl
  }
  if (channel === 'feishu') {
    if (draft.clearSecret && !trimmedUrl) {
      payload.clear_secret = true
    } else if (draft.secret.trim()) {
      payload.secret = draft.secret.trim()
    }
  }

  saving[channel] = true
  try {
    const updated = await userAPI.updateNotifyChannel(channel, payload)
    if (disposed) return
    refreshSeq++
    clearDraftSecrets(channel)
    applyStatus(updated)
    appStore.showSuccess(t('profile.webhookChannels.saved'))
  } catch (err: unknown) {
    if (!disposed) {
      appStore.showError(extractApiErrorMessage(err, t('common.error')))
    }
  } finally {
    if (!disposed) {
      saving[channel] = false
    }
  }
}

async function clear(channel: UserNotifyChannelType): Promise<void> {
  if (isChannelBusy(channel) || loadError.value || !channels[channel].configured) {
    return
  }
  saving[channel] = true
  try {
    const updated = await userAPI.deleteNotifyChannel(channel)
    if (disposed) return
    refreshSeq++
    clearDraftSecrets(channel)
    applyStatus(updated)
    appStore.showSuccess(t('profile.webhookChannels.cleared'))
  } catch (err: unknown) {
    if (!disposed) {
      appStore.showError(extractApiErrorMessage(err, t('common.error')))
    }
  } finally {
    if (!disposed) {
      saving[channel] = false
    }
  }
}

async function sendTest(channel: UserNotifyChannelType): Promise<void> {
  if (isChannelBusy(channel) || loadError.value || !channels[channel].configured || hasUnsavedCredentialChanges(channel)) {
    return
  }
  testing[channel] = true
  try {
    await userAPI.testNotifyChannel(channel)
    if (!disposed) {
      appStore.showSuccess(t('profile.webhookChannels.testSent'))
    }
  } catch (err: unknown) {
    if (!disposed) {
      appStore.showError(extractApiErrorMessage(err, t('profile.webhookChannels.testFailed')))
    }
  } finally {
    if (!disposed) {
      testing[channel] = false
    }
  }
}
</script>
