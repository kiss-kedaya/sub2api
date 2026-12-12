<template>
  <div data-testid="upstream-balance-alert-card">
    <SettingRow
      :label="t(`${i18nPrefix}.title`)"
      :hint="t(`${i18nPrefix}.hint`)"
      :on="config.enabled"
      :summary="summaryText"
    >
      <template #control>
        <Toggle
          :model-value="config.enabled"
          :disabled="disabled"
          data-testid="upstream-balance-alert-enabled"
          :aria-label="t(`${i18nPrefix}.title`)"
          @update:model-value="handleEnabledChange(Boolean($event))"
        />
      </template>

      <template #fields>
        <div v-if="config.enabled" class="space-y-3 pt-1">
          <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div>
              <label class="mb-1 block text-xs font-medium text-muted">
                {{ t(`${i18nPrefix}.thresholdLabel`) }}
              </label>
              <UInput
                v-model="thresholdInput"
                type="number"
                min="0"
                max="10000000"
                step="any"
                :disabled="disabled"
                :placeholder="t(`${i18nPrefix}.thresholdPlaceholder`)"
                data-testid="upstream-balance-alert-threshold"
                class="w-full"
                :ui="{ base: 'h-10' }"
              />
              <p class="mt-1 text-[11px] text-muted">
                {{ t(`${i18nPrefix}.thresholdHint`) }}
              </p>
            </div>

            <div>
              <label class="mb-1 block text-xs font-medium text-muted">
                {{ t(`${i18nPrefix}.cooldownLabel`) }}
              </label>
              <Select
                :model-value="String(effectiveCooldownMinutes)"
                :options="cooldownOptions"
                :disabled="disabled"
                :searchable="false"
                data-testid="upstream-balance-alert-cooldown"
                @update:model-value="handleCooldownChange"
              />
              <p class="mt-1 text-[11px] text-muted">
                {{ t(`${i18nPrefix}.cooldownHint`) }}
              </p>
            </div>
          </div>

          <div class="grid grid-cols-1 gap-2 sm:grid-cols-2">
            <div class="flex items-center justify-between gap-3 rounded-xl border border-default bg-default/60 px-3 py-2">
              <div class="min-w-0">
                <p class="text-xs font-medium text-default">
                  {{ t(`${i18nPrefix}.notifyEmailLabel`) }}
                </p>
                <p class="text-[11px] text-muted">
                  {{ t(`${i18nPrefix}.notifyEmailHint`) }}
                </p>
              </div>
              <Toggle
                :model-value="notifyEmailEnabled"
                :disabled="disabled"
                data-testid="upstream-balance-alert-notify-email"
                :aria-label="t(`${i18nPrefix}.notifyEmailLabel`)"
                @update:model-value="updateField('notify_email', Boolean($event))"
              />
            </div>

            <div class="flex items-center justify-between gap-3 rounded-xl border border-default bg-default/60 px-3 py-2">
              <div class="min-w-0">
                <p class="text-xs font-medium text-default">
                  {{ t(`${i18nPrefix}.notifyBarkLabel`) }}
                </p>
                <p class="text-[11px] text-muted">
                  {{ t(`${i18nPrefix}.notifyBarkHint`) }}
                </p>
              </div>
              <Toggle
                :model-value="notifyBarkEnabled"
                :disabled="disabled"
                data-testid="upstream-balance-alert-notify-bark"
                :aria-label="t(`${i18nPrefix}.notifyBarkLabel`)"
                @update:model-value="updateField('notify_bark', Boolean($event))"
              />
            </div>
          </div>

          <p
            v-if="!notifyEmailEnabled && !notifyBarkEnabled"
            class="text-xs text-error"
            data-testid="upstream-balance-alert-channel-error"
          >
            {{ t(`${i18nPrefix}.channelRequired`) }}
          </p>

          <div v-if="notifyEmailEnabled" class="space-y-2 rounded-xl border border-default bg-default/40 p-3">
            <div class="flex items-center justify-between gap-2">
              <label class="text-xs font-medium text-default">
                {{ t(`${i18nPrefix}.customEmailsLabel`) }}
              </label>
              <span class="text-[11px] tabular-nums text-muted">
                {{ customEmails.length }} / {{ MAX_CUSTOM_EMAILS }}
              </span>
            </div>
            <p class="text-[11px] text-muted">
              {{ t(`${i18nPrefix}.customEmailsHint`) }}
            </p>

            <div class="flex items-center gap-2">
              <UInput
                v-model="emailDraft"
                type="email"
                :disabled="disabled || customEmails.length >= MAX_CUSTOM_EMAILS"
                :placeholder="t(`${i18nPrefix}.customEmailsPlaceholder`)"
                data-testid="upstream-balance-alert-email-input"
                class="min-w-0 flex-1"
                @keydown.enter.prevent="handleAddEmail"
              />
              <UButton
                type="button"
                color="neutral"
                variant="outline"
                size="sm"
                class="h-8 shrink-0"
                :disabled="disabled || !emailDraft.trim() || customEmails.length >= MAX_CUSTOM_EMAILS"
                :label="t(`${i18nPrefix}.addEmailButton`)"
                data-testid="upstream-balance-alert-email-add"
                @click="handleAddEmail"
              />
            </div>

            <p
              v-if="emailError"
              class="text-xs text-error"
              data-testid="upstream-balance-alert-email-error"
            >
              {{ emailError }}
            </p>

            <div v-if="customEmails.length > 0" class="flex flex-wrap gap-1.5 pt-0.5">
              <UBadge
                v-for="email in customEmails"
                :key="email"
                color="primary"
                variant="subtle"
                size="sm"
                class="max-w-full gap-1 pr-1"
                data-testid="upstream-balance-alert-email-tag"
              >
                <span class="truncate font-mono text-[11px]">{{ email }}</span>
                <button
                  v-if="!disabled"
                  type="button"
                  class="inline-flex h-4 w-4 shrink-0 items-center justify-center rounded-full text-current/70 transition-colors hover:bg-primary/15 hover:text-current"
                  :aria-label="t(`${i18nPrefix}.removeEmailAria`, { email })"
                  :data-testid="`upstream-balance-alert-email-remove-${email}`"
                  @click="handleRemoveEmail(email)"
                >
                  <UIcon name="i-lucide-x" class="h-3 w-3" />
                </button>
              </UBadge>
            </div>
          </div>

          <div
            class="space-y-3 rounded-xl border border-default bg-default/40 p-3"
            data-testid="upstream-balance-alert-auto-pause-section"
          >
            <div class="flex items-start justify-between gap-3">
              <div class="min-w-0 space-y-0.5">
                <p class="text-xs font-medium text-default">
                  {{ t(`${i18nPrefix}.autoPauseTitle`) }}
                </p>
                <p class="text-[11px] leading-relaxed text-muted">
                  {{ t(`${i18nPrefix}.autoPauseHint`) }}
                </p>
              </div>
              <Toggle
                :model-value="autoPauseEnabled"
                :disabled="disabled"
                data-testid="upstream-balance-alert-auto-pause-enabled"
                :aria-label="t(`${i18nPrefix}.autoPauseTitle`)"
                @update:model-value="handleAutoPauseEnabledChange(Boolean($event))"
              />
            </div>

            <div v-if="autoPauseEnabled" class="space-y-3 pt-1">
              <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <div>
                  <label class="mb-1 block text-xs font-medium text-muted">
                    {{ t(`${i18nPrefix}.autoPauseThresholdLabel`) }}
                  </label>
                  <UInput
                    v-model="autoPauseThresholdInput"
                    type="number"
                    min="0"
                    max="10000000"
                    step="any"
                    :disabled="disabled"
                    :placeholder="t(`${i18nPrefix}.autoPauseThresholdPlaceholder`)"
                    data-testid="upstream-balance-alert-auto-pause-threshold"
                    class="w-full"
                    :ui="{ base: 'h-10' }"
                  />
                  <p class="mt-1 text-[11px] text-muted">
                    {{ t(`${i18nPrefix}.autoPauseThresholdHint`) }}
                  </p>
                </div>

                <div>
                  <label class="mb-1 block text-xs font-medium text-muted">
                    {{ t(`${i18nPrefix}.autoPauseConfirmCountLabel`) }}
                  </label>
                  <Select
                    :model-value="String(effectiveAutoPauseConfirmCount)"
                    :options="confirmCountOptions"
                    :disabled="disabled"
                    :searchable="false"
                    data-testid="upstream-balance-alert-auto-pause-confirm-count"
                    @update:model-value="handleAutoPauseConfirmCountChange"
                  />
                  <p class="mt-1 text-[11px] text-muted">
                    {{ t(`${i18nPrefix}.autoPauseConfirmCountHint`) }}
                  </p>
                </div>
              </div>

              <div class="flex items-center justify-between gap-3 rounded-xl border border-default bg-default/60 px-3 py-2">
                <div class="min-w-0">
                  <p class="text-xs font-medium text-default">
                    {{ t(`${i18nPrefix}.autoResumeLabel`) }}
                  </p>
                  <p class="text-[11px] text-muted">
                    {{ t(`${i18nPrefix}.autoResumeHint`) }}
                  </p>
                </div>
                <Toggle
                  :model-value="autoResumeEnabled"
                  :disabled="disabled"
                  data-testid="upstream-balance-alert-auto-resume-enabled"
                  :aria-label="t(`${i18nPrefix}.autoResumeLabel`)"
                  @update:model-value="updateField('auto_resume_enabled', Boolean($event))"
                />
              </div>
            </div>
          </div>
        </div>
      </template>
    </SettingRow>

    <UAlert
      v-if="pause"
      color="warning"
      variant="subtle"
      icon="i-lucide-pause-circle"
      class="mt-2"
      data-testid="upstream-balance-alert-auto-paused-banner"
      :title="t(`${i18nPrefix}.autoPausedBannerTitle`)"
      :description="autoPausedDescription"
    />

    <UAlert
      v-if="state?.alerting"
      color="warning"
      variant="subtle"
      icon="i-lucide-triangle-alert"
      class="mt-2"
      data-testid="upstream-balance-alert-active-banner"
      :title="t(`${i18nPrefix}.alertingBannerTitle`)"
      :description="alertingDescription"
    />

    <UAlert
      v-if="state?.last_error"
      color="error"
      variant="subtle"
      icon="i-lucide-circle-alert"
      class="mt-2"
      data-testid="upstream-balance-alert-error-banner"
      :title="t(`${i18nPrefix}.lastErrorTitle`)"
      :description="state.last_error"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import SettingRow from '@/components/common/SettingRow.vue'
import Toggle from '@/components/common/Toggle.vue'
import Select from '@/components/common/Select.vue'
import { formatDateTime } from '@/utils/format'
import type {
  UpstreamBalanceAlertConfig,
  UpstreamBalanceAlertState,
  UpstreamBalancePause,
} from '@/types'

const MAX_CUSTOM_EMAILS = 5
const DEFAULT_COOLDOWN_MINUTES = 60
const DEFAULT_AUTO_PAUSE_CONFIRM_COUNT = 2
const COOLDOWN_PRESETS = [15, 30, 60, 180, 360, 720, 1440] as const
const AUTO_PAUSE_CONFIRM_COUNTS = [1, 2, 3, 4, 5, 6, 7, 8, 9, 10] as const
const SIMPLE_EMAIL_PATTERN = /^[^\s@\\<>]+@[^\s@\\<>]+\.[^\s@\\<>]+$/

const props = withDefaults(
  defineProps<{
    config: UpstreamBalanceAlertConfig
    state?: UpstreamBalanceAlertState | null
    pause?: UpstreamBalancePause | null
    unit?: string | null
    disabled?: boolean
    i18nPrefix?: string
  }>(),
  {
    state: null,
    pause: null,
    unit: null,
    disabled: false,
    i18nPrefix: 'admin.accounts.upstreamBalanceAlert',
  },
)

const emit = defineEmits<{
  (e: 'update:config', value: UpstreamBalanceAlertConfig): void
}>()

const { t } = useI18n()
const emailDraft = ref('')
const emailError = ref('')

const notifyEmailEnabled = computed(() => props.config.notify_email !== false)
const notifyBarkEnabled = computed(() => props.config.notify_bark !== false)
const autoPauseEnabled = computed(() => props.config.auto_pause_enabled === true)
const autoResumeEnabled = computed(() => props.config.auto_resume_enabled === true)
const customEmails = computed(() =>
  Array.isArray(props.config.custom_emails) ? props.config.custom_emails : [],
)

const effectiveAutoPauseConfirmCount = computed(() => {
  const raw = props.config.auto_pause_confirm_count
  if (typeof raw === 'number' && Number.isFinite(raw)) {
    const rounded = Math.round(raw)
    if (rounded >= 1 && rounded <= 10) return rounded
  }
  return DEFAULT_AUTO_PAUSE_CONFIRM_COUNT
})

const confirmCountOptions = computed(() =>
  AUTO_PAUSE_CONFIRM_COUNTS.map((count) => ({
    value: String(count),
    label: t(`${props.i18nPrefix}.autoPauseConfirmCountOption`, { count }),
  })),
)

const effectiveCooldownMinutes = computed(() => {
  const raw = props.config.cooldown_minutes
  if (typeof raw === 'number' && Number.isFinite(raw) && raw >= 5) {
    return Math.min(10080, Math.round(raw))
  }
  return DEFAULT_COOLDOWN_MINUTES
})

function formatCooldownLabel(minutes: number): string {
  if (minutes >= 1440 && minutes % 1440 === 0) {
    return t(`${props.i18nPrefix}.cooldownDays`, { count: minutes / 1440 })
  }
  if (minutes >= 60 && minutes % 60 === 0) {
    return t(`${props.i18nPrefix}.cooldownHours`, { count: minutes / 60 })
  }
  return t(`${props.i18nPrefix}.cooldownMinutes`, { count: minutes })
}

function formatAmount(value: number, unit?: string): string {
  const formatted = Number(value.toFixed(4)).toString()
  const u = (unit || 'USD').trim().toUpperCase()
  if (u === 'USD' || u === '') return `$${formatted}`
  if (u === 'CNY' || u === 'RMB') return `¥${formatted}`
  return `${formatted} ${unit}`
}

const cooldownOptions = computed(() => {
  const values = new Set<number>(COOLDOWN_PRESETS)
  values.add(effectiveCooldownMinutes.value)
  return [...values]
    .sort((a, b) => a - b)
    .map((minutes) => ({
      value: String(minutes),
      label: formatCooldownLabel(minutes),
    }))
})

const effectiveUnit = computed(() => {
  const fromState = typeof props.state?.unit === 'string' ? props.state.unit.trim() : ''
  if (fromState) return fromState
  const fromProp = typeof props.unit === 'string' ? props.unit.trim() : ''
  return fromProp || undefined
})

const summaryText = computed(() => {
  if (!props.config.enabled) return undefined
  const parts: string[] = []
  if (props.config.threshold != null && Number.isFinite(props.config.threshold)) {
    parts.push(`< ${formatAmount(props.config.threshold, effectiveUnit.value)}`)
  }
  parts.push(formatCooldownLabel(effectiveCooldownMinutes.value))
  if (autoPauseEnabled.value) {
    parts.push(t(`${props.i18nPrefix}.autoPauseSummaryBadge`))
  }
  return parts.join(' · ')
})

const autoPausedDescription = computed(() => {
  if (!props.pause) return ''
  const pauseUnit =
    typeof props.pause.unit === 'string' && props.pause.unit.trim()
      ? props.pause.unit.trim()
      : effectiveUnit.value
  const rawThreshold =
    props.pause.threshold != null && Number.isFinite(props.pause.threshold)
      ? props.pause.threshold
      : props.config.auto_pause_threshold
  const thresholdStr =
    rawThreshold != null && Number.isFinite(rawThreshold)
      ? formatAmount(rawThreshold, pauseUnit)
      : '-'
  const timeStr = props.pause.at ? formatDateTime(props.pause.at) : '-'
  return t(`${props.i18nPrefix}.autoPausedBannerDesc`, {
    threshold: thresholdStr,
    time: timeStr,
  })
})

const alertingDescription = computed(() => {
  if (!props.state?.alerting) return ''
  const balanceStr =
    props.state.last_balance != null && Number.isFinite(props.state.last_balance)
      ? formatAmount(props.state.last_balance, effectiveUnit.value)
      : '-'
  const thresholdStr =
    props.config.threshold != null && Number.isFinite(props.config.threshold)
      ? formatAmount(props.config.threshold, effectiveUnit.value)
      : '-'
  const timeSuffix = props.state.last_notified_at
    ? ` (${formatDateTime(props.state.last_notified_at)})`
    : ''
  return (
    t(`${props.i18nPrefix}.alertingBannerDesc`, {
      balance: balanceStr,
      threshold: thresholdStr,
    }) + timeSuffix
  )
})

const updateField = <K extends keyof UpstreamBalanceAlertConfig>(
  key: K,
  value: UpstreamBalanceAlertConfig[K],
) => {
  emit('update:config', {
    ...props.config,
    [key]: value,
  })
}

const handleEnabledChange = (enabled: boolean) => {
  emailError.value = ''
  emit('update:config', {
    ...props.config,
    enabled,
    cooldown_minutes: effectiveCooldownMinutes.value,
    notify_email: notifyEmailEnabled.value,
    notify_bark: notifyBarkEnabled.value,
    custom_emails: [...customEmails.value],
    ...(!enabled ? { auto_pause_enabled: false } : {}),
  })
}

const handleCooldownChange = (value: string | number | boolean | null) => {
  const parsed = Number(value)
  if (Number.isFinite(parsed) && parsed >= 5) {
    updateField('cooldown_minutes', Math.min(10080, Math.round(parsed)))
  }
}

const handleAutoPauseEnabledChange = (enabled: boolean) => {
  const nextThreshold =
    props.config.auto_pause_threshold != null && Number.isFinite(props.config.auto_pause_threshold)
      ? props.config.auto_pause_threshold
      : enabled && props.config.threshold != null && Number.isFinite(props.config.threshold)
        ? props.config.threshold
        : null
  emit('update:config', {
    ...props.config,
    auto_pause_enabled: enabled,
    auto_pause_threshold: nextThreshold,
    auto_pause_confirm_count: effectiveAutoPauseConfirmCount.value,
    auto_resume_enabled: autoResumeEnabled.value,
  })
}

const handleAutoPauseConfirmCountChange = (value: string | number | boolean | null) => {
  const parsed = Number(value)
  if (Number.isFinite(parsed)) {
    const clamped = Math.max(1, Math.min(10, Math.round(parsed)))
    updateField('auto_pause_confirm_count', clamped)
  }
}

const autoPauseThresholdInput = computed<string>({
  get: () =>
    props.config.auto_pause_threshold == null ? '' : String(props.config.auto_pause_threshold),
  set: (value: string) => {
    if (value === '' || value === null || value === undefined) {
      updateField('auto_pause_threshold', null)
      return
    }
    const parsed = Number(value)
    updateField('auto_pause_threshold', Number.isFinite(parsed) ? parsed : null)
  },
})

const thresholdInput = computed<string>({
  get: () => (props.config.threshold == null ? '' : String(props.config.threshold)),
  set: (value: string) => {
    if (value === '' || value === null || value === undefined) {
      updateField('threshold', null)
      return
    }
    const parsed = Number(value)
    updateField('threshold', Number.isFinite(parsed) ? parsed : null)
  },
})

const handleAddEmail = () => {
  emailError.value = ''
  const normalized = emailDraft.value.trim().toLowerCase()
  if (!normalized) return
  if (!SIMPLE_EMAIL_PATTERN.test(normalized) || normalized.length > 254) {
    emailError.value = t(`${props.i18nPrefix}.invalidEmail`)
    return
  }
  if (customEmails.value.includes(normalized)) {
    emailDraft.value = ''
    return
  }
  if (customEmails.value.length >= MAX_CUSTOM_EMAILS) {
    emailError.value = t(`${props.i18nPrefix}.tooManyEmails`, { max: MAX_CUSTOM_EMAILS })
    return
  }
  updateField('custom_emails', [...customEmails.value, normalized])
  emailDraft.value = ''
}

const handleRemoveEmail = (target: string) => {
  emailError.value = ''
  updateField(
    'custom_emails',
    customEmails.value.filter((item) => item !== target),
  )
}
</script>
