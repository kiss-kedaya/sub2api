<template>
  <div
    class="mt-3 rounded-xl border border-default bg-elevated/40 p-3 text-xs"
    data-testid="model-whitelist-auto-sync-panel"
  >
    <div class="flex flex-wrap items-center justify-between gap-2">
      <div class="flex items-center gap-1.5">
        <UCheckbox
          :model-value="enabled"
          data-testid="model-auto-sync-enabled"
          :label="t('admin.accounts.modelAutoSync.label')"
          @update:model-value="emit('update:enabled', Boolean($event))"
        />
        <HelpTooltip
          trigger="auto"
          :aria-label="t('admin.accounts.modelAutoSync.label')"
          width-class="w-72"
        >
          {{ t('admin.accounts.modelAutoSync.hint') }}
        </HelpTooltip>
      </div>

      <div v-if="enabled" class="flex flex-wrap items-center gap-2">
        <label class="text-xs text-muted">{{ t('admin.accounts.modelAutoSync.intervalLabel') }}</label>
        <Select
          :model-value="selectedIntervalValue"
          :options="intervalOptions"
          class="w-44"
          data-testid="model-auto-sync-interval"
          @update:model-value="handleIntervalChange"
        />
        <div v-if="customIntervalMode" class="flex items-center gap-1">
          <UInput
            v-model="customIntervalInput"
            type="number"
            min="1"
            max="720"
            step="1"
            size="xs"
            class="w-20"
            :placeholder="t('admin.accounts.modelAutoSync.intervalCustomPlaceholder')"
            data-testid="model-auto-sync-custom-interval"
            @update:model-value="handleCustomIntervalInput"
          />
          <span class="text-xs text-muted">{{ t('admin.accounts.modelAutoSync.intervalUnitHours') }}</span>
        </div>
        <UButton
          v-if="showSyncNow"
          type="button"
          size="xs"
          color="neutral"
          variant="outline"
          icon="i-lucide-refresh-cw"
          :loading="running"
          :disabled="running || hasCustomMapping"
          data-testid="model-auto-sync-run-now"
          @click="handleRunNow"
        >
          {{ running ? t('admin.accounts.modelAutoSync.running') : t('admin.accounts.modelAutoSync.runNow') }}
        </UButton>
      </div>
    </div>

    <div v-if="globalDisabled" class="mt-2 flex items-center gap-1.5 text-warning" data-testid="model-auto-sync-global-disabled">
      <UIcon name="i-lucide-triangle-alert" class="size-3.5 shrink-0" />
      <span>{{ t('admin.accounts.modelAutoSync.globalDisabledHint') }}</span>
    </div>

    <div
      v-if="accountId && effectiveState"
      class="mt-2 flex flex-wrap items-center gap-x-3 gap-y-1 border-t border-default/70 pt-2 text-muted"
      data-testid="model-auto-sync-status"
    >
      <span v-if="effectiveState.last_success_at" class="inline-flex items-center gap-1">
        <UIcon name="i-lucide-check-circle-2" class="size-3.5 text-success" />
        <span>
          {{
            t('admin.accounts.modelAutoSync.lastSuccess', {
              time: formatDateTime(effectiveState.last_success_at),
              count: effectiveState.last_applied_models ?? 0
            })
          }}
        </span>
      </span>
      <span v-if="enabled && effectiveState.next_run_at" class="tabular-nums">
        {{ t('admin.accounts.modelAutoSync.nextRun', { time: formatDateTime(effectiveState.next_run_at) }) }}
      </span>
      <UBadge
        v-if="effectiveState.last_skipped_reason"
        color="warning"
        variant="subtle"
        size="sm"
        data-testid="model-auto-sync-skipped-badge"
      >
        {{ skippedReasonLabel(effectiveState.last_skipped_reason) }}
      </UBadge>
      <UBadge
        v-if="effectiveState.last_error"
        color="error"
        variant="subtle"
        size="sm"
        :title="effectiveState.last_error"
        data-testid="model-auto-sync-error-badge"
      >
        {{
          t('admin.accounts.modelAutoSync.lastErrorBadge', {
            count: effectiveState.consecutive_failures ?? 1
          })
        }}
      </UBadge>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api/admin'
import { useAppStore } from '@/stores/app'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import Select from '@/components/common/Select.vue'
import { formatDateTime } from '@/utils/format'
import type {
  ModelWhitelistAutoSyncRunResult,
  ModelWhitelistAutoSyncSettings,
  ModelWhitelistAutoSyncState
} from '@/types'

const props = withDefaults(
  defineProps<{
    enabled: boolean
    intervalHours: number | null
    accountId?: number | null
    accountType?: string
    state?: ModelWhitelistAutoSyncState | null
    hasCustomMapping?: boolean
    persistedEnabled?: boolean
    globalSettings?: ModelWhitelistAutoSyncSettings | null
  }>(),
  {
    intervalHours: null,
    accountId: null,
    accountType: 'apikey',
    state: null,
    hasCustomMapping: false,
    persistedEnabled: true,
    globalSettings: undefined
  }
)

const emit = defineEmits<{
  (e: 'update:enabled', value: boolean): void
  (e: 'update:intervalHours', value: number | null): void
  (e: 'synced', result: ModelWhitelistAutoSyncRunResult): void
  (e: 'global-settings', settings: ModelWhitelistAutoSyncSettings): void
}>()

const { t } = useI18n()
const appStore = useAppStore()

const PRESET_INTERVAL_HOURS = [1, 6, 12, 24, 72] as const
const running = ref(false)
const liveState = ref<ModelWhitelistAutoSyncState | null>(null)
const fetchedGlobalSettings = ref<ModelWhitelistAutoSyncSettings | null>(null)
const customIntervalMode = ref(false)
const customIntervalInput = ref('')

const resolvedGlobalSettings = computed(
  () => props.globalSettings ?? fetchedGlobalSettings.value
)
const effectiveState = computed(() => liveState.value ?? props.state ?? null)
const globalDisabled = computed(
  () => resolvedGlobalSettings.value !== null && !resolvedGlobalSettings.value.enabled
)
const showSyncNow = computed(() => Boolean(props.accountId) && props.accountType === 'apikey')
const effectiveDefaultHours = computed(
  () => resolvedGlobalSettings.value?.default_interval_hours ?? 1
)
const isPresetHours = (hours: number | null): boolean =>
  hours !== null && (PRESET_INTERVAL_HOURS as readonly number[]).includes(hours)

const selectedIntervalValue = computed(() => {
  if (customIntervalMode.value) return 'custom'
  if (props.intervalHours === null) return 'default'
  if (isPresetHours(props.intervalHours)) return String(props.intervalHours)
  return 'custom'
})

watch(
  () => props.intervalHours,
  (next) => {
    if (next === null) {
      customIntervalMode.value = false
      customIntervalInput.value = ''
    } else if (!isPresetHours(next)) {
      customIntervalMode.value = true
      customIntervalInput.value = String(next)
    }
  },
  { immediate: true }
)

const intervalOptions = computed(() => [
  {
    value: 'default',
    label: t('admin.accounts.modelAutoSync.intervalDefault', { hours: effectiveDefaultHours.value })
  },
  ...PRESET_INTERVAL_HOURS.map((hours) => ({
    value: String(hours),
    label: t('admin.accounts.bulkEdit.autoSyncIntervalHours', { hours })
  })),
  {
    value: 'custom',
    label: t('admin.accounts.modelAutoSync.intervalCustom')
  }
])

watch(
  [() => props.accountId, () => props.accountType, () => props.globalSettings],
  async ([id, accountType, externalGlobal]) => {
    running.value = false
    liveState.value = null
    if (accountType !== 'apikey') return
    if (id) {
      if (typeof adminAPI.accounts.getModelWhitelistAutoSync !== 'function') return
      try {
        const status = await adminAPI.accounts.getModelWhitelistAutoSync(id)
        if (props.accountId !== id) return
        if (status?.state) {
          liveState.value = status.state
        }
        if (status?.global_settings) {
          fetchedGlobalSettings.value = status.global_settings
          emit('global-settings', status.global_settings)
        }
      } catch {
        // Non-blocking status refresh; fallback to account.extra snapshot.
      }
      return
    }
    if (externalGlobal !== undefined) return
    if (typeof adminAPI.accounts.getModelWhitelistAutoSyncSettings !== 'function') return
    try {
      const settings = await adminAPI.accounts.getModelWhitelistAutoSyncSettings()
      if (!props.accountId && settings) {
        fetchedGlobalSettings.value = settings
        emit('global-settings', settings)
      }
    } catch {
      // Non-blocking global default hydration.
    }
  },
  { immediate: true }
)

const handleIntervalChange = (value: string | number | boolean | null) => {
  if (value === 'default' || value === '' || value === null) {
    customIntervalMode.value = false
    customIntervalInput.value = ''
    emit('update:intervalHours', null)
    return
  }
  if (value === 'custom') {
    customIntervalMode.value = true
    const seed = props.intervalHours ?? effectiveDefaultHours.value
    customIntervalInput.value = String(seed)
    emit('update:intervalHours', seed)
    return
  }
  const parsed = Number(value)
  if (Number.isFinite(parsed) && parsed >= 1 && parsed <= 720) {
    customIntervalMode.value = false
    customIntervalInput.value = ''
    emit('update:intervalHours', Math.trunc(parsed))
  }
}

const handleCustomIntervalInput = (raw: string | number) => {
  customIntervalInput.value = String(raw ?? '')
  const parsed = Number(raw)
  if (Number.isInteger(parsed) && parsed >= 1 && parsed <= 720) {
    emit('update:intervalHours', parsed)
  }
}

const skippedReasonLabel = (reason: string) => {
  switch (reason) {
    case 'custom_mapping':
      return t('admin.accounts.modelAutoSync.skipReasons.customMapping')
    case 'empty_catalog':
      return t('admin.accounts.modelAutoSync.skipReasons.emptyCatalog')
    case 'concurrent_edit':
      return t('admin.accounts.modelAutoSync.skipReasons.concurrentEdit')
    case 'locked':
      return t('admin.accounts.modelAutoSync.skipReasons.locked')
    case 'disabled':
      return t('admin.accounts.modelAutoSync.skipReasons.disabled')
    default:
      return reason
  }
}

const handleRunNow = async () => {
  if (!props.accountId || running.value) return
  if (!props.persistedEnabled) {
    appStore.showWarning(t('admin.accounts.modelAutoSync.saveBeforeRunHint'))
    return
  }
  const requestedAccountId = props.accountId
  running.value = true
  try {
    const result = await adminAPI.accounts.runModelWhitelistAutoSync(requestedAccountId)
    if (props.accountId !== requestedAccountId) return
    if (result?.state) {
      liveState.value = result.state
    }
    if (result?.applied) {
      appStore.showSuccess(
        t('admin.accounts.modelAutoSync.runSuccess', { count: result.model_count })
      )
      emit('synced', result)
    } else if (result?.error) {
      appStore.showError(
        t('admin.accounts.modelAutoSync.runFailed', { message: result.error })
      )
    } else if (result?.skipped_reason) {
      appStore.showWarning(
        t('admin.accounts.modelAutoSync.runSkipped', {
          reason: skippedReasonLabel(result.skipped_reason)
        })
      )
    }
  } catch (error: unknown) {
    if (props.accountId !== requestedAccountId) return
    const message = error instanceof Error ? error.message : String(error ?? '')
    appStore.showError(
      message
        ? t('admin.accounts.modelAutoSync.runFailed', { message })
        : t('admin.accounts.syncUpstreamModelsFailed')
    )
  } finally {
    if (props.accountId === requestedAccountId) {
      running.value = false
    }
  }
}
</script>
