<template>
  <section v-if="state?.eligible" class="space-y-4 border-t border-default pt-4" data-testid="ollama-cloud-usage-settings">
    <div class="flex items-center justify-between gap-4">
      <h3 class="inline-flex items-center text-sm font-semibold text-highlighted">
        <span>{{ t('admin.accounts.ollamaCloud.title') }}</span>
        <HelpTooltip trigger="auto" width-class="w-72" :content="t('admin.accounts.ollamaCloud.sessionSecurityHint')" :aria-label="t('admin.accounts.ollamaCloud.title')" />
      </h3>
      <span
        class="whitespace-nowrap rounded-sm px-2 py-1 text-xs font-medium"
        :class="state.configured
          ? 'bg-success/15 text-success'
          : 'bg-elevated text-muted'"
      >
        {{ state.configured ? t('admin.accounts.ollamaCloud.configured') : t('admin.accounts.ollamaCloud.notConfigured') }}
      </span>
    </div>

    <div v-if="loading" class="flex h-20 items-center justify-center text-dimmed">
      <Icon name="refresh" size="sm" class="animate-spin motion-reduce:animate-none" />
    </div>
    <template v-else>
      <p v-if="!state.encryption_key_configured" class="flex items-center gap-1.5 text-xs text-warning">
        <UIcon name="i-kubai-triangle-alert" class="size-3.5 shrink-0" aria-hidden="true" />
        <span>{{ t('admin.accounts.ollamaCloud.encryptionKeyRequired') }}</span>
      </p>

      <div
        v-if="snapshot"
        class="border-y border-muted py-3"
        data-testid="ollama-cloud-usage-details"
      >
        <div class="grid grid-cols-[minmax(4rem,auto)_minmax(0,1fr)] gap-x-3 gap-y-2 text-xs">
          <span class="text-muted">{{ t('admin.accounts.ollamaCloud.plan') }}</span>
          <span class="wrap-break-word text-highlighted">{{ snapshot.data?.plan || '-' }}</span>
          <span class="text-muted">{{ t('admin.accounts.ollamaCloud.fiveHour') }}</span>
          <span class="wrap-break-word text-highlighted">{{ windowSummary(snapshot.data?.five_hour) }}</span>
          <span class="text-muted">{{ t('admin.accounts.ollamaCloud.sevenDay') }}</span>
          <span class="wrap-break-word text-highlighted">{{ windowSummary(snapshot.data?.seven_day) }}</span>
          <span class="text-muted">{{ t('admin.accounts.ollamaCloud.balance') }}</span>
          <span class="wrap-break-word text-highlighted">{{ snapshot.data?.balance || '-' }}</span>
          <span class="text-muted">{{ t('admin.accounts.ollamaCloud.models') }}</span>
          <span class="wrap-break-word text-highlighted">{{ modelSummary }}</span>
          <span class="text-muted">{{ t('admin.accounts.ollamaCloud.status') }}</span>
          <span class="wrap-break-word font-medium text-highlighted">{{ statusLabel }}</span>
          <span class="text-muted">{{ t('admin.accounts.ollamaCloud.updatedAt') }}</span>
          <span class="wrap-break-word text-highlighted">{{ formatDate(snapshot.fetched_at || snapshot.last_attempt_at) }}</span>
        </div>
        <p v-if="snapshot.last_error" class="mt-2 wrap-break-word border-t border-muted pt-2 text-xs text-warning">
          {{ t(`admin.accounts.ollamaCloud.errors.${snapshot.last_error}`, snapshot.last_error) }}
        </p>
      </div>

      <HintFormField
        :label="t('admin.accounts.ollamaCloud.sessionLabel')"
        :hint="t('admin.accounts.ollamaCloud.writeOnlyHint')"
      >
        <UTextarea
          id="ollama-cloud-session"
          v-model="session"
          :rows="3"
          class="w-full font-mono"
          autocomplete="new-password"
          data-1p-ignore
          data-lpignore="true"
          data-bwignore="true"
          :placeholder="t('admin.accounts.ollamaCloud.sessionPlaceholder')"
        />
      </HintFormField>

      <div class="flex flex-wrap items-center gap-2">
        <UButton size="sm" icon="i-kubai-check" :disabled="saving || !session.trim() || !state.encryption_key_configured" data-testid="ollama-cloud-session-save" :label="t('common.save')" @click="saveSession" />
        <UButton v-if="state.configured" color="error" variant="subtle" size="sm" icon="i-kubai-trash" :disabled="saving" data-testid="ollama-cloud-session-delete" :label="t('admin.accounts.ollamaCloud.deleteSession')" @click="showDeleteConfirm = true" />
        <UButton v-if="state.configured" color="neutral" variant="outline" size="sm" icon="i-kubai-rotate-cw" :loading="refreshing" :disabled="refreshing" data-testid="ollama-cloud-refresh" :label="t('admin.accounts.ollamaCloud.refreshNow')" @click="refreshUsage" />
      </div>

      <div v-if="state.configured" class="flex items-center justify-between gap-4 border-t border-muted pt-4">
        <label class="inline-flex items-center text-sm font-medium text-highlighted">
          <span>{{ t('admin.accounts.ollamaCloud.autoRefresh') }}</span>
          <HelpTooltip trigger="auto" :content="t('admin.accounts.ollamaCloud.autoRefreshHint')" :aria-label="t('admin.accounts.ollamaCloud.autoRefresh')" />
        </label>
        <Toggle
          :model-value="state.auto_refresh_enabled"
          :disabled="saving"
          data-testid="ollama-cloud-auto-refresh"
          @update:model-value="setAutoRefresh"
        />
      </div>
    </template>

    <ConfirmDialog
      :show="showDeleteConfirm"
      :title="t('admin.accounts.ollamaCloud.deleteSession')"
      :message="t('admin.accounts.ollamaCloud.deleteConfirm')"
      :confirm-text="t('common.delete')"
      :cancel-text="t('common.cancel')"
      :danger="true"
      @confirm="deleteSession"
      @cancel="showDeleteConfirm = false"
    />
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api/admin'
import { useAppStore } from '@/stores/app'
import { extractApiErrorMessage, extractI18nErrorMessage } from '@/utils/apiError'
import type { Account, OllamaCloudUsageState, OllamaCloudUsageWindow } from '@/types'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import HintFormField from '@/components/common/HintFormField.vue'
import Toggle from '@/components/common/Toggle.vue'
import Icon from '@/components/icons/Icon.vue'

const props = defineProps<{ account: Account }>()
const emit = defineEmits<{ updated: [state: OllamaCloudUsageState] }>()
const { t } = useI18n()
const appStore = useAppStore()
const state = ref<OllamaCloudUsageState | null>(props.account.ollama_cloud_usage ?? null)
const session = ref('')
const loading = ref(false)
const saving = ref(false)
const refreshing = ref(false)
const showDeleteConfirm = ref(false)
const snapshot = computed(() => state.value?.snapshot)
const statusLabel = computed(() => {
  if (!snapshot.value) return t('admin.accounts.ollamaCloud.notRefreshed')
  if (snapshot.value.status === 'unauthorized') return t('admin.accounts.ollamaCloud.unauthorized')
  if (snapshot.value.status === 'failed') return t('admin.accounts.ollamaCloud.failed')
  return t('admin.accounts.ollamaCloud.ok')
})
const modelSummary = computed(() => snapshot.value?.data?.models?.map(model => {
  const window = model.window === 'five_hour'
    ? t('admin.accounts.ollamaCloud.fiveHourShort')
    : t('admin.accounts.ollamaCloud.sevenDayShort')
  return `${window} ${model.model}: ${model.requests}`
}).join(', ') || '-')

const formatPercent = (value?: number) => typeof value === 'number' && Number.isFinite(value)
  ? `${value.toFixed(value % 1 ? 1 : 0)}%`
  : '-'
const formatDate = (value?: string) => {
  if (!value) return '-'
  const date = new Date(value)
  return Number.isNaN(date.getTime()) ? value : date.toLocaleString()
}
const windowSummary = (window?: OllamaCloudUsageWindow) => {
  if (!window) return '-'
  const reset = window.reset_at ? formatDate(window.reset_at) : window.reset_text
  return reset
    ? t('admin.accounts.ollamaCloud.windowWithReset', { percent: formatPercent(window.used_percent), reset })
    : formatPercent(window.used_percent)
}

const applyState = (next: OllamaCloudUsageState) => {
  state.value = next
  emit('updated', next)
}

const load = async () => {
  loading.value = true
  try {
    applyState(await adminAPI.accounts.getOllamaCloudUsage(props.account.id))
  } catch (error) {
    appStore.showError(extractApiErrorMessage(error, t('admin.accounts.ollamaCloud.loadFailed')))
  } finally {
    loading.value = false
  }
}

const saveSession = async () => {
  if (!session.value.trim()) return
  saving.value = true
  try {
    applyState(await adminAPI.accounts.saveOllamaCloudUsageSession(props.account.id, session.value))
    session.value = ''
    appStore.showSuccess(t('admin.accounts.ollamaCloud.sessionSaved'))
  } catch (error) {
    appStore.showError(extractApiErrorMessage(error, t('admin.accounts.ollamaCloud.sessionSaveFailed')))
  } finally {
    saving.value = false
  }
}

const deleteSession = async () => {
  saving.value = true
  showDeleteConfirm.value = false
  try {
    applyState(await adminAPI.accounts.deleteOllamaCloudUsageSession(props.account.id))
    session.value = ''
    appStore.showSuccess(t('admin.accounts.ollamaCloud.sessionDeleted'))
  } catch (error) {
    appStore.showError(extractApiErrorMessage(error, t('admin.accounts.ollamaCloud.sessionDeleteFailed')))
  } finally {
    saving.value = false
  }
}

const setAutoRefresh = async (enabled: boolean) => {
  saving.value = true
  try {
    applyState(await adminAPI.accounts.setOllamaCloudUsageAutoRefresh(props.account.id, enabled))
  } catch (error) {
    appStore.showError(extractApiErrorMessage(error, t('admin.accounts.ollamaCloud.autoRefreshFailed')))
  } finally {
    saving.value = false
  }
}

const refreshUsage = async () => {
  refreshing.value = true
  try {
    applyState(await adminAPI.accounts.refreshOllamaCloudUsage(props.account.id))
    appStore.showSuccess(t('admin.accounts.ollamaCloud.refreshSuccess'))
  } catch (error) {
    appStore.showError(extractI18nErrorMessage(
      error,
      t,
      'admin.accounts.ollamaCloud.errors',
      t('admin.accounts.ollamaCloud.refreshFailed')
    ))
  } finally {
    refreshing.value = false
  }
}

watch(() => props.account.id, () => {
  state.value = props.account.ollama_cloud_usage ?? null
  session.value = ''
  if (!state.value) void load()
})

onMounted(() => {
  if (!state.value) void load()
})
</script>
