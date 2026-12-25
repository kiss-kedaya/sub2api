<script setup lang="ts">
import { ref, computed, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import { opsAPI } from '@/api/admin/ops'
import BaseDialog from '@/components/common/BaseDialog.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import HintFormField from '@/components/common/HintFormField.vue'
import Select from '@/components/common/Select.vue'
import Toggle from '@/components/common/Toggle.vue'
import type { OpsAlertRuntimeSettings, EmailNotificationConfig, AlertSeverity, OpsAdvancedSettings, OpsMetricThresholds } from '../types'

const { t } = useI18n()
const appStore = useAppStore()

const props = defineProps<{
  show: boolean
}>()

const emit = defineEmits<{
  close: []
  saved: []
}>()

const loading = ref(false)
const saving = ref(false)

// 运行时设置
const runtimeSettings = ref<OpsAlertRuntimeSettings | null>(null)
// 邮件通知配置
const emailConfig = ref<EmailNotificationConfig | null>(null)
// 高级设置
const advancedSettings = ref<OpsAdvancedSettings | null>(null)
// 指标阈值配置
const metricThresholds = ref<OpsMetricThresholds>({
  sla_percent_min: 99.5,
  ttft_p99_ms_max: 500,
  request_error_rate_percent_max: 5,
  upstream_error_rate_percent_max: 5
})

// 加载所有配置
async function loadAllSettings() {
  loading.value = true
  try {
    const [runtime, email, advanced, thresholds] = await Promise.all([
      opsAPI.getAlertRuntimeSettings(),
      opsAPI.getEmailNotificationConfig(),
      opsAPI.getAdvancedSettings(),
      opsAPI.getMetricThresholds()
    ])
    runtimeSettings.value = runtime
    emailConfig.value = email
    advancedSettings.value = advanced
    // 兼容旧 payload：后端未返回该字段时补默认值，保证表单可绑定
    if (advancedSettings.value && !advancedSettings.value.openai_account_quota_auto_pause) {
      advancedSettings.value.openai_account_quota_auto_pause = { default_threshold_5h: 0, default_threshold_7d: 0 }
    }
    // 如果后端返回了阈值，使用后端的值；否则保持默认值
    if (thresholds && Object.keys(thresholds).length > 0) {
        metricThresholds.value = {
          sla_percent_min: thresholds.sla_percent_min ?? 99.5,
          ttft_p99_ms_max: thresholds.ttft_p99_ms_max ?? 500,
          request_error_rate_percent_max: thresholds.request_error_rate_percent_max ?? 5,
          upstream_error_rate_percent_max: thresholds.upstream_error_rate_percent_max ?? 5
        }
    }
  } catch (err: any) {
    console.error('[OpsSettingsDialog] Failed to load settings', err)
    appStore.showError(err?.response?.data?.detail || t('admin.ops.settings.loadFailed'))
  } finally {
    loading.value = false
  }
}

// 监听弹窗打开
watch(() => props.show, (show) => {
  if (show) {
    loadAllSettings()
  }
}, { immediate: true })

// 邮件输入
const alertRecipientInput = ref('')
const reportRecipientInput = ref('')

// 严重级别选项
const severityOptions: Array<{ value: AlertSeverity | ''; label: string }> = [
  { value: '', label: t('admin.ops.email.minSeverityAll') },
  { value: 'critical', label: t('common.critical') },
  { value: 'warning', label: t('common.warning') },
  { value: 'info', label: t('common.info') }
]

// 验证邮箱
function isValidEmailAddress(email: string): boolean {
  return /^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(email)
}

// 添加收件人
function addRecipient(target: 'alert' | 'report') {
  if (!emailConfig.value) return
  const raw = (target === 'alert' ? alertRecipientInput.value : reportRecipientInput.value).trim()
  if (!raw) return

  if (!isValidEmailAddress(raw)) {
    appStore.showError(t('common.invalidEmail'))
    return
  }

  const normalized = raw.toLowerCase()
  const list = target === 'alert' ? emailConfig.value.alert.recipients : emailConfig.value.report.recipients
  if (!list.includes(normalized)) {
    list.push(normalized)
  }
  if (target === 'alert') alertRecipientInput.value = ''
  else reportRecipientInput.value = ''
}

// 移除收件人
function removeRecipient(target: 'alert' | 'report', email: string) {
  if (!emailConfig.value) return
  const list = target === 'alert' ? emailConfig.value.alert.recipients : emailConfig.value.report.recipients
  const idx = list.indexOf(email)
  if (idx >= 0) list.splice(idx, 1)
}

// OpenAI 账号配额自动暂停：后端按 0~1 分数存储，UI 按百分比(0~100)展示
const quotaAutoPause5hPercent = computed<number | null>({
  get() {
    const v = advancedSettings.value?.openai_account_quota_auto_pause?.default_threshold_5h
    return v && v > 0 ? Math.round(v * 1000) / 10 : null
  },
  set(val) {
    if (!advancedSettings.value?.openai_account_quota_auto_pause) return
    advancedSettings.value.openai_account_quota_auto_pause.default_threshold_5h = val != null && val > 0 ? val / 100 : 0
  }
})
const quotaAutoPause7dPercent = computed<number | null>({
  get() {
    const v = advancedSettings.value?.openai_account_quota_auto_pause?.default_threshold_7d
    return v && v > 0 ? Math.round(v * 1000) / 10 : null
  },
  set(val) {
    if (!advancedSettings.value?.openai_account_quota_auto_pause) return
    advancedSettings.value.openai_account_quota_auto_pause.default_threshold_7d = val != null && val > 0 ? val / 100 : 0
  }
})

// 验证
const validation = computed(() => {
  const errors: string[] = []

  // 验证运行时设置
  if (runtimeSettings.value) {
    const evalSeconds = runtimeSettings.value.evaluation_interval_seconds
    if (!Number.isFinite(evalSeconds) || evalSeconds < 1 || evalSeconds > 86400) {
      errors.push(t('admin.ops.runtime.validation.evalIntervalRange'))
    }
  }

  // 邮件配置: 启用但无收件人时不阻断保存, 保存时会自动禁用

  // 验证高级设置
  if (advancedSettings.value) {
    const { error_log_retention_days, minute_metrics_retention_days, hourly_metrics_retention_days } = advancedSettings.value.data_retention
    if (error_log_retention_days < 0 || error_log_retention_days > 365) {
      errors.push(t('admin.ops.settings.validation.retentionDaysRange'))
    }
    if (minute_metrics_retention_days < 0 || minute_metrics_retention_days > 365) {
      errors.push(t('admin.ops.settings.validation.retentionDaysRange'))
    }
    if (hourly_metrics_retention_days < 0 || hourly_metrics_retention_days > 365) {
      errors.push(t('admin.ops.settings.validation.retentionDaysRange'))
    }

    const { default_threshold_5h, default_threshold_7d } = advancedSettings.value.openai_account_quota_auto_pause
    if (default_threshold_5h < 0 || default_threshold_5h > 1 || default_threshold_7d < 0 || default_threshold_7d > 1) {
      errors.push(t('admin.ops.settings.validation.openaiQuotaAutoPauseRange'))
    }
  }

  // 验证指标阈值
  if (metricThresholds.value.sla_percent_min != null && (metricThresholds.value.sla_percent_min < 0 || metricThresholds.value.sla_percent_min > 100)) {
    errors.push(t('admin.ops.settings.validation.slaMinPercentRange'))
  }
  if (metricThresholds.value.ttft_p99_ms_max != null && metricThresholds.value.ttft_p99_ms_max < 0) {
    errors.push(t('admin.ops.settings.validation.ttftP99MaxRange'))
  }
  if (metricThresholds.value.request_error_rate_percent_max != null && (metricThresholds.value.request_error_rate_percent_max < 0 || metricThresholds.value.request_error_rate_percent_max > 100)) {
    errors.push(t('admin.ops.settings.validation.requestErrorRateMaxRange'))
  }
  if (metricThresholds.value.upstream_error_rate_percent_max != null && (metricThresholds.value.upstream_error_rate_percent_max < 0 || metricThresholds.value.upstream_error_rate_percent_max > 100)) {
    errors.push(t('admin.ops.settings.validation.upstreamErrorRateMaxRange'))
  }

  return { valid: errors.length === 0, errors }
})

// 保存所有配置
async function saveAllSettings() {
  if (!validation.value.valid) {
    appStore.showError(validation.value.errors[0])
    return
  }

  saving.value = true
  try {
    // 无收件人时自动禁用邮件通知
    if (emailConfig.value) {
      if (emailConfig.value.alert.enabled && emailConfig.value.alert.recipients.length === 0) {
        emailConfig.value.alert.enabled = false
      }
      if (emailConfig.value.report.enabled && emailConfig.value.report.recipients.length === 0) {
        emailConfig.value.report.enabled = false
      }
    }
    await Promise.all([
      runtimeSettings.value ? opsAPI.updateAlertRuntimeSettings(runtimeSettings.value) : Promise.resolve(),
      emailConfig.value ? opsAPI.updateEmailNotificationConfig(emailConfig.value) : Promise.resolve(),
      advancedSettings.value ? opsAPI.updateAdvancedSettings(advancedSettings.value) : Promise.resolve(),
      opsAPI.updateMetricThresholds(metricThresholds.value)
    ])
    appStore.showSuccess(t('admin.ops.settings.saveSuccess'))
    emit('saved')
    emit('close')
  } catch (err: any) {
    console.error('[OpsSettingsDialog] Failed to save settings', err)
    appStore.showError(err?.response?.data?.message || err?.response?.data?.detail || t('admin.ops.settings.saveFailed'))
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <BaseDialog :show="show" :title="t('admin.ops.settings.title')" width="extra-wide" @close="emit('close')">
    <div v-if="loading" class="py-10 text-center text-sm text-muted">
      {{ t('common.loading') }}
    </div>

    <div v-else-if="runtimeSettings && emailConfig && advancedSettings" class="space-y-6">
      <!-- 验证错误 -->
      <div v-if="!validation.valid" class="rounded-xl border border-amber-200 bg-amber-50 p-3 text-xs text-amber-800 dark:border-amber-900/50 dark:bg-amber-900/20 dark:text-amber-200">
        <div class="font-bold">{{ t('admin.ops.settings.validation.title') }}</div>
        <ul class="mt-1 list-disc space-y-1 pl-4">
          <li v-for="msg in validation.errors" :key="msg">{{ msg }}</li>
        </ul>
      </div>

      <!-- 数据采集频率 -->
      <div class="rounded-xl border border-default bg-muted p-4">
        <h4 class="mb-3 text-sm font-semibold text-highlighted">{{ t('admin.ops.settings.dataCollection') }}</h4>
        <HintFormField :label="t('admin.ops.settings.evaluationInterval')" :hint="t('admin.ops.settings.evaluationIntervalHint')">
          <input
            v-model.number="runtimeSettings.evaluation_interval_seconds"
            type="number"
            min="1"
            max="86400"
            class="input tabular-nums"
          />
        </HintFormField>
      </div>

      <!-- 预警配置 -->
      <div class="rounded-xl border border-default bg-muted p-4">
        <h4 class="mb-3 text-sm font-semibold text-highlighted">{{ t('admin.ops.settings.alertConfig') }}</h4>

        <div class="space-y-4">
          <div class="flex items-center justify-between">
            <div>
              <label class="font-medium text-highlighted">{{ t('admin.ops.settings.enableAlert') }}</label>
            </div>
            <Toggle v-model="emailConfig.alert.enabled" />
          </div>

          <div v-if="emailConfig.alert.enabled">
            <label class="input-label inline-flex items-center">
              <span>{{ t('admin.ops.settings.alertRecipients') }}</span>
              <HelpTooltip trigger="auto" :content="t('admin.ops.settings.recipientsHint')" :aria-label="t('admin.ops.settings.alertRecipients')" />
            </label>
            <div class="flex gap-2">
              <input
                v-model="alertRecipientInput"
                type="email"
                autocapitalize="none"
                inputmode="email"
                class="input"
                :placeholder="t('admin.ops.settings.emailPlaceholder')"
                @keydown.enter.prevent="addRecipient('alert')"
              />
              <button class="btn btn-secondary min-h-11 sm:min-h-0 whitespace-nowrap" type="button" @click="addRecipient('alert')">
                {{ t('common.add') }}
              </button>
            </div>
            <div class="mt-2 flex flex-wrap gap-2">
              <span
                v-for="email in emailConfig.alert.recipients"
                :key="email"
                class="inline-flex items-center gap-2 rounded-full bg-primary/10 px-3 py-1 text-xs font-medium wrap-anywhere text-primary ring-1 ring-inset ring-primary/20"
              >
                {{ email }}
                <button
                  type="button"
                  class="inline-flex min-h-11 min-w-11 sm:min-h-6 sm:min-w-6 [@media(pointer:coarse)]:min-h-11 [@media(pointer:coarse)]:min-w-11 items-center justify-center rounded-full text-primary/80 transition-colors duration-150 [@media(hover:hover)_and_(pointer:fine)]:hover:text-primary focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
                  @click="removeRecipient('alert', email)"
                >
                  ×
                </button>
              </span>
            </div>
          </div>

          <div v-if="emailConfig.alert.enabled">
            <label class="input-label">{{ t('admin.ops.settings.minSeverity') }}</label>
            <Select v-model="emailConfig.alert.min_severity" :options="severityOptions" />
          </div>
        </div>
      </div>

      <!-- 评估报告配置 -->
      <div class="rounded-xl border border-default bg-muted p-4">
        <h4 class="mb-3 text-sm font-semibold text-highlighted">{{ t('admin.ops.settings.reportConfig') }}</h4>

        <div class="space-y-4">
          <div class="flex items-center justify-between">
            <div>
              <label class="font-medium text-highlighted">{{ t('admin.ops.settings.enableReport') }}</label>
            </div>
            <Toggle v-model="emailConfig.report.enabled" />
          </div>

          <div v-if="emailConfig.report.enabled">
            <label class="input-label inline-flex items-center">
              <span>{{ t('admin.ops.settings.reportRecipients') }}</span>
              <HelpTooltip trigger="auto" :content="t('admin.ops.settings.recipientsHint')" :aria-label="t('admin.ops.settings.reportRecipients')" />
            </label>
            <div class="flex gap-2">
              <input
                v-model="reportRecipientInput"
                type="email"
                autocapitalize="none"
                inputmode="email"
                class="input"
                :placeholder="t('admin.ops.settings.emailPlaceholder')"
                @keydown.enter.prevent="addRecipient('report')"
              />
              <button class="btn btn-secondary min-h-11 sm:min-h-0 whitespace-nowrap" type="button" @click="addRecipient('report')">
                {{ t('common.add') }}
              </button>
            </div>
            <div class="mt-2 flex flex-wrap gap-2">
              <span
                v-for="email in emailConfig.report.recipients"
                :key="email"
                class="inline-flex items-center gap-2 rounded-full bg-primary/10 px-3 py-1 text-xs font-medium wrap-anywhere text-primary ring-1 ring-inset ring-primary/20"
              >
                {{ email }}
                <button
                  type="button"
                  class="inline-flex min-h-11 min-w-11 sm:min-h-6 sm:min-w-6 [@media(pointer:coarse)]:min-h-11 [@media(pointer:coarse)]:min-w-11 items-center justify-center rounded-full text-primary/80 transition-colors duration-150 [@media(hover:hover)_and_(pointer:fine)]:hover:text-primary focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
                  @click="removeRecipient('report', email)"
                >
                  ×
                </button>
              </span>
            </div>
          </div>

          <div v-if="emailConfig.report.enabled" class="grid grid-cols-1 gap-4 md:grid-cols-2">
            <div class="flex items-center justify-between">
              <label class="text-sm font-medium text-default">{{ t('admin.ops.settings.dailySummary') }}</label>
              <Toggle v-model="emailConfig.report.daily_summary_enabled" />
            </div>
            <div v-if="emailConfig.report.daily_summary_enabled">
              <input v-model="emailConfig.report.daily_summary_schedule" type="text" class="input" placeholder="0 9 * * *" />
            </div>
            <div class="flex items-center justify-between">
              <label class="text-sm font-medium text-default">{{ t('admin.ops.settings.weeklySummary') }}</label>
              <Toggle v-model="emailConfig.report.weekly_summary_enabled" />
            </div>
            <div v-if="emailConfig.report.weekly_summary_enabled">
              <input v-model="emailConfig.report.weekly_summary_schedule" type="text" class="input" placeholder="0 9 * * 1" />
            </div>
          </div>
        </div>
      </div>

      <!-- 指标阈值配置 -->
      <div class="rounded-xl border border-default bg-muted p-4">
        <h4 class="mb-3 inline-flex items-center text-sm font-semibold text-highlighted">
          <span>{{ t('admin.ops.settings.metricThresholds') }}</span>
          <HelpTooltip trigger="auto" :content="t('admin.ops.settings.metricThresholdsHint')" :aria-label="t('admin.ops.settings.metricThresholds')" />
        </h4>

        <div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
          <HintFormField :label="t('admin.ops.settings.slaMinPercent')" :hint="t('admin.ops.settings.slaMinPercentHint')">
            <input
              v-model.number="metricThresholds.sla_percent_min"
              type="number"
              min="0"
              max="100"
              step="0.1"
              class="input tabular-nums"
            />
          </HintFormField>

          <HintFormField :label="t('admin.ops.settings.ttftP99MaxMs')" :hint="t('admin.ops.settings.ttftP99MaxMsHint')">
            <input
              v-model.number="metricThresholds.ttft_p99_ms_max"
              type="number"
              min="0"
              step="50"
              class="input tabular-nums"
            />
          </HintFormField>

          <HintFormField :label="t('admin.ops.settings.requestErrorRateMaxPercent')" :hint="t('admin.ops.settings.requestErrorRateMaxPercentHint')">
            <input
              v-model.number="metricThresholds.request_error_rate_percent_max"
              type="number"
              min="0"
              max="100"
              step="0.1"
              class="input tabular-nums"
            />
          </HintFormField>

          <HintFormField :label="t('admin.ops.settings.upstreamErrorRateMaxPercent')" :hint="t('admin.ops.settings.upstreamErrorRateMaxPercentHint')">
            <input
              v-model.number="metricThresholds.upstream_error_rate_percent_max"
              type="number"
              min="0"
              max="100"
              step="0.1"
              class="input tabular-nums"
            />
          </HintFormField>
        </div>
      </div>

      <!-- 高级设置 -->
      <details class="rounded-xl border border-default bg-muted">
        <summary class="cursor-pointer p-4 text-sm font-semibold text-highlighted">
          {{ t('admin.ops.settings.advancedSettings') }}
        </summary>
        <div class="space-y-4 px-4 pb-4">
          <!-- 数据保留策略 -->
          <div class="space-y-3">
            <h5 class="inline-flex items-center text-xs font-semibold text-default">
              <span>{{ t('admin.ops.settings.dataRetention') }}</span>
              <HelpTooltip trigger="auto" :content="t('admin.ops.settings.retentionDaysHint')" :aria-label="t('admin.ops.settings.dataRetention')" />
            </h5>

            <div class="flex items-center justify-between">
              <label class="text-sm font-medium text-default">{{ t('admin.ops.settings.enableCleanup') }}</label>
              <Toggle v-model="advancedSettings.data_retention.cleanup_enabled" />
            </div>

            <HintFormField
              v-if="advancedSettings.data_retention.cleanup_enabled"
              :label="t('admin.ops.settings.cleanupSchedule')"
              :hint="t('admin.ops.settings.cleanupScheduleHint')"
            >
              <input
                v-model="advancedSettings.data_retention.cleanup_schedule"
                type="text"
                class="input"
                placeholder="0 2 * * *"
              />
            </HintFormField>

            <div class="grid grid-cols-1 gap-4 md:grid-cols-3">
              <div>
                <label class="input-label">{{ t('admin.ops.settings.errorLogRetentionDays') }}</label>
                <input
                  v-model.number="advancedSettings.data_retention.error_log_retention_days"
                  type="number"
                  min="0"
                  max="365"
                  class="input tabular-nums"
                />
              </div>
              <div>
                <label class="input-label">{{ t('admin.ops.settings.minuteMetricsRetentionDays') }}</label>
                <input
                  v-model.number="advancedSettings.data_retention.minute_metrics_retention_days"
                  type="number"
                  min="0"
                  max="365"
                  class="input tabular-nums"
                />
              </div>
              <div>
                <label class="input-label">{{ t('admin.ops.settings.hourlyMetricsRetentionDays') }}</label>
                <input
                  v-model.number="advancedSettings.data_retention.hourly_metrics_retention_days"
                  type="number"
                  min="0"
                  max="365"
                  class="input tabular-nums"
                />
              </div>
            </div>
          </div>

          <!-- 预聚合任务 -->
          <div class="space-y-3">
            <h5 class="text-xs font-semibold text-default">{{ t('admin.ops.settings.aggregation') }}</h5>

            <div class="flex items-center justify-between gap-3">
              <label class="inline-flex items-center text-sm font-medium text-default">
                <span>{{ t('admin.ops.settings.enableAggregation') }}</span>
                <HelpTooltip trigger="auto" :content="t('admin.ops.settings.aggregationHint')" :aria-label="t('admin.ops.settings.enableAggregation')" />
              </label>
              <Toggle v-model="advancedSettings.aggregation.aggregation_enabled" />
            </div>
          </div>

          <!-- OpenAI 账号配额自动暂停（全局默认阈值） -->
          <div class="space-y-3">
            <h5 class="inline-flex items-center text-xs font-semibold text-default">
              <span>{{ t('admin.ops.settings.openaiQuotaAutoPause') }}</span>
              <HelpTooltip
                trigger="auto"
                width-class="w-72"
                :content="`${t('admin.ops.settings.openaiQuotaAutoPauseHint')} ${t('admin.ops.settings.openaiQuotaAutoPauseThresholdHint')}`"
                :aria-label="t('admin.ops.settings.openaiQuotaAutoPause')"
              />
            </h5>

            <div class="grid grid-cols-1 gap-4 md:grid-cols-2">
              <div>
                <label class="input-label">{{ t('admin.ops.settings.openaiQuotaAutoPauseDefault5h') }}</label>
                <input
                  v-model.number="quotaAutoPause5hPercent"
                  type="number"
                  min="0"
                  max="100"
                  step="0.1"
                  class="input tabular-nums"
                  data-testid="ops-quota-auto-pause-5h"
                />
              </div>
              <div>
                <label class="input-label">{{ t('admin.ops.settings.openaiQuotaAutoPauseDefault7d') }}</label>
                <input
                  v-model.number="quotaAutoPause7dPercent"
                  type="number"
                  min="0"
                  max="100"
                  step="0.1"
                  class="input tabular-nums"
                  data-testid="ops-quota-auto-pause-7d"
                />
              </div>
            </div>
          </div>

          <!-- Error Filtering -->
          <div class="space-y-3">
            <h5 class="text-xs font-semibold text-default">{{ t('admin.ops.settings.errorFiltering') }}</h5>

            <div class="flex items-center justify-between gap-3">
              <label class="inline-flex items-center text-sm font-medium text-default">
                <span>{{ t('admin.ops.settings.ignoreCountTokensErrors') }}</span>
                <HelpTooltip trigger="auto" :content="t('admin.ops.settings.ignoreCountTokensErrorsHint')" :aria-label="t('admin.ops.settings.ignoreCountTokensErrors')" />
              </label>
              <Toggle v-model="advancedSettings.ignore_count_tokens_errors" />
            </div>

            <div class="flex items-center justify-between gap-3">
              <label class="inline-flex items-center text-sm font-medium text-default">
                <span>{{ t('admin.ops.settings.ignoreContextCanceled') }}</span>
                <HelpTooltip trigger="auto" :content="t('admin.ops.settings.ignoreContextCanceledHint')" :aria-label="t('admin.ops.settings.ignoreContextCanceled')" />
              </label>
              <Toggle v-model="advancedSettings.ignore_context_canceled" />
            </div>

            <div class="flex items-center justify-between gap-3">
              <label class="inline-flex items-center text-sm font-medium text-default">
                <span>{{ t('admin.ops.settings.ignoreNoAvailableAccounts') }}</span>
                <HelpTooltip trigger="auto" :content="t('admin.ops.settings.ignoreNoAvailableAccountsHint')" :aria-label="t('admin.ops.settings.ignoreNoAvailableAccounts')" />
              </label>
              <Toggle v-model="advancedSettings.ignore_no_available_accounts" />
            </div>

            <div class="flex items-center justify-between gap-3">
              <label class="inline-flex items-center text-sm font-medium text-default">
                <span>{{ t('admin.ops.settings.ignoreInsufficientBalanceErrors') }}</span>
                <HelpTooltip trigger="auto" :content="t('admin.ops.settings.ignoreInsufficientBalanceErrorsHint')" :aria-label="t('admin.ops.settings.ignoreInsufficientBalanceErrors')" />
              </label>
              <Toggle v-model="advancedSettings.ignore_insufficient_balance_errors" />
            </div>
          </div>

          <!-- Auto Refresh -->
          <div class="space-y-3">
            <h5 class="text-xs font-semibold text-default">{{ t('admin.ops.settings.autoRefresh') }}</h5>

            <div class="flex items-center justify-between gap-3">
              <label class="inline-flex items-center text-sm font-medium text-default">
                <span>{{ t('admin.ops.settings.enableAutoRefresh') }}</span>
                <HelpTooltip trigger="auto" :content="t('admin.ops.settings.enableAutoRefreshHint')" :aria-label="t('admin.ops.settings.enableAutoRefresh')" />
              </label>
              <Toggle v-model="advancedSettings.auto_refresh_enabled" />
            </div>

            <div v-if="advancedSettings.auto_refresh_enabled">
              <label class="input-label">{{ t('admin.ops.settings.refreshInterval') }}</label>
              <Select
                v-model="advancedSettings.auto_refresh_interval_seconds"
                :options="[
                  { value: 15, label: t('admin.ops.settings.refreshInterval15s') },
                  { value: 30, label: t('admin.ops.settings.refreshInterval30s') },
                  { value: 60, label: t('admin.ops.settings.refreshInterval60s') }
                ]"
              />
            </div>
          </div>

          <!-- Dashboard Cards -->
          <div class="space-y-3">
            <h5 class="text-xs font-semibold text-default">{{ t('admin.ops.settings.dashboardCards') }}</h5>

            <div class="flex items-center justify-between gap-3">
              <label class="inline-flex items-center text-sm font-medium text-default">
                <span>{{ t('admin.ops.settings.displayAlertEvents') }}</span>
                <HelpTooltip trigger="auto" :content="t('admin.ops.settings.displayAlertEventsHint')" :aria-label="t('admin.ops.settings.displayAlertEvents')" />
              </label>
              <Toggle v-model="advancedSettings.display_alert_events" />
            </div>

            <div class="flex items-center justify-between gap-3">
              <label class="inline-flex items-center text-sm font-medium text-default">
                <span>{{ t('admin.ops.settings.displayOpenAITokenStats') }}</span>
                <HelpTooltip trigger="auto" :content="t('admin.ops.settings.displayOpenAITokenStatsHint')" :aria-label="t('admin.ops.settings.displayOpenAITokenStats')" />
              </label>
              <Toggle v-model="advancedSettings.display_openai_token_stats" />
            </div>
          </div>
        </div>
      </details>
    </div>

    <template #footer>
      <div class="flex justify-end gap-2">
        <button class="btn btn-secondary min-h-11 sm:min-h-0" @click="emit('close')">{{ t('common.cancel') }}</button>
        <button class="btn btn-primary min-h-11 sm:min-h-0" :disabled="saving || !validation.valid" @click="saveAllSettings">
          {{ saving ? t('common.saving') : t('common.save') }}
        </button>
      </div>
    </template>
  </BaseDialog>
</template>
