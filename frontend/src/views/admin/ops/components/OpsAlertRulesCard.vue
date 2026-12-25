<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useMediaQuery } from '@vueuse/core'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import BaseDialog from '@/components/common/BaseDialog.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import Select, { type SelectOption } from '@/components/common/Select.vue'
import { adminAPI } from '@/api/admin'
import { opsAPI } from '@/api/admin/ops'
import type { AlertRule, MetricType, Operator } from '../types'
import type { OpsSeverity } from '@/api/admin/ops'
import { formatDateTime } from '../utils/opsFormatters'

const { t } = useI18n()
const appStore = useAppStore()

// 与 DataTable 一致：< 768px 切换为卡片视图，避免宽表在移动端被截断。
const isDesktopViewport = useMediaQuery('(min-width: 768px)')

const loading = ref(false)
const rules = ref<AlertRule[]>([])

async function load() {
  loading.value = true
  try {
    rules.value = await opsAPI.listAlertRules()
  } catch (err: any) {
    console.error('[OpsAlertRulesCard] Failed to load rules', err)
    appStore.showError(err?.response?.data?.detail || t('admin.ops.alertRules.loadFailed'))
    rules.value = []
  } finally {
    loading.value = false
  }
}

onMounted(() => {
  load()
  loadGroups()
})

const sortedRules = computed(() => {
  return [...rules.value].sort((a, b) => (b.id || 0) - (a.id || 0))
})

const quickSavingId = ref<number | null>(null)

interface QuickRule {
  rule: AlertRule
  title: string
  hint: string
  unit: string
  presets: number[]
}

const quickRules = computed<QuickRule[]>(() => {
  const findRule = (metric: MetricType, nameHint: string) =>
    rules.value.find((rule) => rule.metric_type === metric && rule.name.includes(nameHint)) ||
    rules.value.find((rule) => rule.metric_type === metric)
  const out: QuickRule[] = []
  const errorRule = findRule('error_rate', '错误率过高')
  if (errorRule) {
    out.push({
      rule: errorRule,
      title: t('admin.ops.alertRules.quick.errorTitle'),
      hint: t('admin.ops.alertRules.quick.errorHint'),
      unit: '%',
      presets: [5, 8, 10, 15]
    })
  }
  const successRule = findRule('success_rate', '成功率过低')
  if (successRule) {
    out.push({
      rule: successRule,
      title: t('admin.ops.alertRules.quick.successTitle'),
      hint: t('admin.ops.alertRules.quick.successHint'),
      unit: '%',
      presets: [95, 92, 90, 85]
    })
  }
  return out
})

async function saveQuickThreshold(rule: AlertRule) {
  if (!rule.id) return
  quickSavingId.value = rule.id
  try {
    await opsAPI.updateAlertRule(rule.id, { threshold: Number(rule.threshold) })
    await load()
    appStore.showSuccess(t('admin.ops.alertRules.quick.saved'))
  } catch (err: any) {
    console.error('[OpsAlertRulesCard] Failed to update quick threshold', err)
    appStore.showError(err?.response?.data?.detail || t('admin.ops.alertRules.saveFailed'))
  } finally {
    quickSavingId.value = null
  }
}

const showEditor = ref(false)
const saving = ref(false)
const editingId = ref<number | null>(null)
const draft = ref<AlertRule | null>(null)

type MetricGroup = 'system' | 'group' | 'account' | 'billing' | 'deploy'

interface MetricDefinition {
  type: MetricType
  group: MetricGroup
  label: string
  description: string
  recommendedOperator: Operator
  recommendedThreshold: number
  unit?: string
}

const groupMetricTypes = new Set<MetricType>([
  'group_available_accounts',
  'group_available_ratio',
  'group_rate_limit_ratio'
])

function parsePositiveInt(value: unknown): number | null {
  if (value == null) return null
  if (typeof value === 'boolean') return null
  const n = typeof value === 'number' ? value : Number.parseInt(String(value), 10)
  return Number.isFinite(n) && n > 0 ? n : null
}

const groupOptionsBase = ref<SelectOption[]>([])

async function loadGroups() {
  try {
    const list = await adminAPI.groups.getAll()
    groupOptionsBase.value = list.map((g) => ({ value: g.id, label: g.name }))
  } catch (err) {
    console.error('[OpsAlertRulesCard] Failed to load groups', err)
    groupOptionsBase.value = []
  }
}

const isGroupMetricSelected = computed(() => {
  const metricType = draft.value?.metric_type
  return metricType ? groupMetricTypes.has(metricType) : false
})

const draftGroupId = computed<number | null>({
  get() {
    return parsePositiveInt(draft.value?.filters?.group_id)
  },
  set(value) {
    if (!draft.value) return
    if (value == null) {
      if (!draft.value.filters) return
      delete draft.value.filters.group_id
      if (Object.keys(draft.value.filters).length === 0) {
        delete draft.value.filters
      }
      return
    }
    if (!draft.value.filters) draft.value.filters = {}
    draft.value.filters.group_id = value
  }
})

const groupOptions = computed<SelectOption[]>(() => {
  if (isGroupMetricSelected.value) return groupOptionsBase.value
  return [{ value: null, label: t('admin.ops.alertRules.form.allGroups') }, ...groupOptionsBase.value]
})

const metricDefinitions = computed(() => {
  return [
    // System-level metrics
    {
      type: 'success_rate',
      group: 'system',
      label: t('admin.ops.alertRules.metrics.successRate'),
      description: t('admin.ops.alertRules.metricDescriptions.successRate'),
      recommendedOperator: '<',
      recommendedThreshold: 99,
      unit: '%'
    },
    {
      type: 'error_rate',
      group: 'system',
      label: t('admin.ops.alertRules.metrics.errorRate'),
      description: t('admin.ops.alertRules.metricDescriptions.errorRate'),
      recommendedOperator: '>',
      recommendedThreshold: 1,
      unit: '%'
    },
    {
      type: 'upstream_error_rate',
      group: 'system',
      label: t('admin.ops.alertRules.metrics.upstreamErrorRate'),
      description: t('admin.ops.alertRules.metricDescriptions.upstreamErrorRate'),
      recommendedOperator: '>',
      recommendedThreshold: 1,
      unit: '%'
    },
    // 5xx 分源计数/比率：上游透传与网关自产分开，避免上游抖动或客户端 4xx 误报网关故障。
    {
      type: 'gateway_5xx',
      group: 'system',
      label: t('admin.ops.alertRules.metrics.gateway5xx'),
      description: t('admin.ops.alertRules.metricDescriptions.gateway5xx'),
      recommendedOperator: '>',
      recommendedThreshold: 500
    },
    {
      type: 'gateway_5xx_rate',
      group: 'system',
      label: t('admin.ops.alertRules.metrics.gateway5xxRate'),
      description: t('admin.ops.alertRules.metricDescriptions.gateway5xxRate'),
      recommendedOperator: '>',
      recommendedThreshold: 10,
      unit: '%'
    },
    {
      type: 'upstream_5xx',
      group: 'system',
      label: t('admin.ops.alertRules.metrics.upstream5xx'),
      description: t('admin.ops.alertRules.metricDescriptions.upstream5xx'),
      recommendedOperator: '>',
      recommendedThreshold: 30000
    },
    {
      type: 'upstream_5xx_spike_ratio',
      group: 'system',
      label: t('admin.ops.alertRules.metrics.upstream5xxSpikeRatio'),
      description: t('admin.ops.alertRules.metricDescriptions.upstream5xxSpikeRatio'),
      recommendedOperator: '>',
      recommendedThreshold: 3
    },
    {
      type: 'cpu_usage_percent',
      group: 'system',
      label: t('admin.ops.alertRules.metrics.cpu'),
      description: t('admin.ops.alertRules.metricDescriptions.cpu'),
      recommendedOperator: '>',
      recommendedThreshold: 80,
      unit: '%'
    },
    {
      type: 'memory_usage_percent',
      group: 'system',
      label: t('admin.ops.alertRules.metrics.memory'),
      description: t('admin.ops.alertRules.metricDescriptions.memory'),
      recommendedOperator: '>',
      recommendedThreshold: 80,
      unit: '%'
    },
    {
      type: 'concurrency_queue_depth',
      group: 'system',
      label: t('admin.ops.alertRules.metrics.queueDepth'),
      description: t('admin.ops.alertRules.metricDescriptions.queueDepth'),
      recommendedOperator: '>',
      recommendedThreshold: 10
    },
    // 延迟分位数：此前只存在于 i18n 与数据库规则里，前后端都没有定义，
    // 导致「P95/P99 延迟过高」两条规则永远不会触发。
    {
      type: 'p95_latency_ms',
      group: 'system',
      label: t('admin.ops.alertRules.metrics.p95'),
      description: t('admin.ops.alertRules.metricDescriptions.p95'),
      recommendedOperator: '>',
      recommendedThreshold: 2000
    },
    {
      type: 'p99_latency_ms',
      group: 'system',
      label: t('admin.ops.alertRules.metrics.p99'),
      description: t('admin.ops.alertRules.metricDescriptions.p99'),
      recommendedOperator: '>',
      recommendedThreshold: 3000
    },
    // 首字延迟才是用户感知的「网关快不快」；总时长主要取决于模型生成长度。
    {
      type: 'p95_first_token_ms',
      group: 'system',
      label: t('admin.ops.alertRules.metrics.p95FirstToken'),
      description: t('admin.ops.alertRules.metricDescriptions.p95FirstToken'),
      recommendedOperator: '>',
      recommendedThreshold: 60000
    },
    {
      type: 'p99_first_token_ms',
      group: 'system',
      label: t('admin.ops.alertRules.metrics.p99FirstToken'),
      description: t('admin.ops.alertRules.metricDescriptions.p99FirstToken'),
      recommendedOperator: '>',
      recommendedThreshold: 120000
    },

    // Group-level metrics (requires group_id filter)
    {
      type: 'group_available_accounts',
      group: 'group',
      label: t('admin.ops.alertRules.metrics.groupAvailableAccounts'),
      description: t('admin.ops.alertRules.metricDescriptions.groupAvailableAccounts'),
      recommendedOperator: '<',
      recommendedThreshold: 1
    },
    {
      type: 'group_available_ratio',
      group: 'group',
      label: t('admin.ops.alertRules.metrics.groupAvailableRatio'),
      description: t('admin.ops.alertRules.metricDescriptions.groupAvailableRatio'),
      recommendedOperator: '<',
      recommendedThreshold: 50,
      unit: '%'
    },
    {
      type: 'group_rate_limit_ratio',
      group: 'group',
      label: t('admin.ops.alertRules.metrics.groupRateLimitRatio'),
      description: t('admin.ops.alertRules.metricDescriptions.groupRateLimitRatio'),
      recommendedOperator: '>',
      recommendedThreshold: 10,
      unit: '%'
    },

    // Account-level metrics
    {
      type: 'account_rate_limited_count',
      group: 'account',
      label: t('admin.ops.alertRules.metrics.accountRateLimitedCount'),
      description: t('admin.ops.alertRules.metricDescriptions.accountRateLimitedCount'),
      recommendedOperator: '>',
      recommendedThreshold: 0
    },
    {
      type: 'account_error_count',
      group: 'account',
      label: t('admin.ops.alertRules.metrics.accountErrorCount'),
      description: t('admin.ops.alertRules.metricDescriptions.accountErrorCount'),
      recommendedOperator: '>',
      recommendedThreshold: 0
    },
    {
      type: 'account_error_ratio',
      group: 'account',
      label: t('admin.ops.alertRules.metrics.accountErrorRatio'),
      description: t('admin.ops.alertRules.metricDescriptions.accountErrorRatio'),
      recommendedOperator: '>',
      recommendedThreshold: 5,
      unit: '%'
    },
    {
      type: 'account_temp_unscheduled_count',
      group: 'account',
      label: t('admin.ops.alertRules.metrics.accountTempUnscheduledCount'),
      description: t('admin.ops.alertRules.metricDescriptions.accountTempUnscheduledCount'),
      recommendedOperator: '>',
      recommendedThreshold: 0
    },
    {
      type: 'overload_account_count',
      group: 'account',
      label: t('admin.ops.alertRules.metrics.overloadAccountCount'),
      description: t('admin.ops.alertRules.metricDescriptions.overloadAccountCount'),
      recommendedOperator: '>',
      recommendedThreshold: 0
    },

    // Billing watchdog metrics (read-only aggregates; never mutate balances).
    {
      type: 'billing_zero_cost_requests',
      group: 'billing',
      label: t('admin.ops.alertRules.metrics.billingZeroCostRequests'),
      description: t('admin.ops.alertRules.metricDescriptions.billingZeroCostRequests'),
      recommendedOperator: '>',
      recommendedThreshold: 0
    },
    {
      type: 'billing_zero_cost_ratio',
      group: 'billing',
      label: t('admin.ops.alertRules.metrics.billingZeroCostRatio'),
      description: t('admin.ops.alertRules.metricDescriptions.billingZeroCostRatio'),
      recommendedOperator: '>',
      recommendedThreshold: 5,
      unit: '%'
    },
    {
      type: 'billing_negative_balance_users',
      group: 'billing',
      label: t('admin.ops.alertRules.metrics.billingNegativeBalanceUsers'),
      description: t('admin.ops.alertRules.metricDescriptions.billingNegativeBalanceUsers'),
      recommendedOperator: '>',
      recommendedThreshold: 0
    },
    {
      type: 'billing_cost_spike_ratio',
      group: 'billing',
      label: t('admin.ops.alertRules.metrics.billingCostSpikeRatio'),
      description: t('admin.ops.alertRules.metricDescriptions.billingCostSpikeRatio'),
      recommendedOperator: '>',
      recommendedThreshold: 200,
      unit: '%'
    },
    {
      type: 'billing_stuck_holds',
      group: 'billing',
      label: t('admin.ops.alertRules.metrics.billingStuckHolds'),
      description: t('admin.ops.alertRules.metricDescriptions.billingStuckHolds'),
      recommendedOperator: '>',
      recommendedThreshold: 0
    },
    // 增量指标：绝对量在生产上长期非零，用绝对值告警会变成每小时一封的骚扰。
    {
      type: 'billing_zero_cost_requests_delta',
      group: 'billing',
      label: t('admin.ops.alertRules.metrics.billingZeroCostRequestsDelta'),
      description: t('admin.ops.alertRules.metricDescriptions.billingZeroCostRequestsDelta'),
      recommendedOperator: '>',
      recommendedThreshold: 300
    },
    {
      type: 'billing_negative_balance_users_delta',
      group: 'billing',
      label: t('admin.ops.alertRules.metrics.billingNegativeBalanceUsersDelta'),
      description: t('admin.ops.alertRules.metricDescriptions.billingNegativeBalanceUsersDelta'),
      recommendedOperator: '>',
      recommendedThreshold: 50
    },

    // Deploy consistency metrics (fed by the host-side systemd timer).
    {
      type: 'deploy_version_mismatch',
      group: 'deploy',
      label: t('admin.ops.alertRules.metrics.deployVersionMismatch'),
      description: t('admin.ops.alertRules.metricDescriptions.deployVersionMismatch'),
      recommendedOperator: '>',
      recommendedThreshold: 0
    },
    {
      type: 'deploy_check_age_seconds',
      group: 'deploy',
      label: t('admin.ops.alertRules.metrics.deployCheckAgeSeconds'),
      description: t('admin.ops.alertRules.metricDescriptions.deployCheckAgeSeconds'),
      recommendedOperator: '>',
      recommendedThreshold: 1200
    }
  ] satisfies MetricDefinition[]
})

const selectedMetricDefinition = computed(() => {
  const metricType = draft.value?.metric_type
  if (!metricType) return null
  return metricDefinitions.value.find((m) => m.type === metricType) ?? null
})

const metricOptions = computed(() => {
  const buildGroup = (group: MetricGroup): SelectOption[] => {
    const items = metricDefinitions.value.filter((m) => m.group === group)
    if (items.length === 0) return []
    const headerValue = `__group__${group}`
    return [
      {
        value: headerValue,
        label: t(`admin.ops.alertRules.metricGroups.${group}`),
        disabled: true,
        kind: 'group'
      },
      ...items.map((m) => ({ value: m.type, label: m.label }))
    ]
  }

  return [
    ...buildGroup('system'),
    ...buildGroup('group'),
    ...buildGroup('account'),
    ...buildGroup('billing'),
    ...buildGroup('deploy')
  ]
})

const operatorOptions = computed(() => {
  const ops: Operator[] = ['>', '>=', '<', '<=', '==', '!=']
  return ops.map((o) => ({ value: o, label: o }))
})

const severityOptions = computed(() => {
  const sev: OpsSeverity[] = ['P0', 'P1', 'P2', 'P3']
  return sev.map((s) => ({ value: s, label: s }))
})

const windowOptions = computed(() => {
  const windows = [1, 5, 60]
  return windows.map((m) => ({ value: m, label: `${m}m` }))
})

function newRuleDraft(): AlertRule {
  return {
    name: '',
    description: '',
    enabled: true,
    metric_type: 'error_rate',
    operator: '>',
    threshold: 1,
    window_minutes: 1,
    sustained_minutes: 2,
    severity: 'P1',
    cooldown_minutes: 10,
    notify_email: true
  }
}

function openCreate() {
  editingId.value = null
  draft.value = newRuleDraft()
  showEditor.value = true
}

function openEdit(rule: AlertRule) {
  editingId.value = rule.id ?? null
  draft.value = JSON.parse(JSON.stringify(rule))
  showEditor.value = true
}

const editorValidation = computed(() => {
  const errors: string[] = []
  const r = draft.value
  if (!r) return { valid: true, errors }
  if (!r.name || !r.name.trim()) errors.push(t('admin.ops.alertRules.validation.nameRequired'))
  if (!r.metric_type) errors.push(t('admin.ops.alertRules.validation.metricRequired'))
  if (groupMetricTypes.has(r.metric_type) && !parsePositiveInt(r.filters?.group_id)) {
    errors.push(t('admin.ops.alertRules.validation.groupIdRequired'))
  }
  if (!r.operator) errors.push(t('admin.ops.alertRules.validation.operatorRequired'))
  if (!(typeof r.threshold === 'number' && Number.isFinite(r.threshold)))
    errors.push(t('admin.ops.alertRules.validation.thresholdRequired'))
  if (!(typeof r.window_minutes === 'number' && Number.isFinite(r.window_minutes) && [1, 5, 60].includes(r.window_minutes))) {
    errors.push(t('admin.ops.alertRules.validation.windowRange'))
  }
  if (!(typeof r.sustained_minutes === 'number' && Number.isFinite(r.sustained_minutes) && r.sustained_minutes >= 1 && r.sustained_minutes <= 1440)) {
    errors.push(t('admin.ops.alertRules.validation.sustainedRange'))
  }
  if (!(typeof r.cooldown_minutes === 'number' && Number.isFinite(r.cooldown_minutes) && r.cooldown_minutes >= 0 && r.cooldown_minutes <= 1440)) {
    errors.push(t('admin.ops.alertRules.validation.cooldownRange'))
  }
  return { valid: errors.length === 0, errors }
})

async function save() {
  if (!draft.value) return
  if (!editorValidation.value.valid) {
    appStore.showError(editorValidation.value.errors[0] || t('admin.ops.alertRules.validation.invalid'))
    return
  }
  saving.value = true
  try {
    if (editingId.value) {
      await opsAPI.updateAlertRule(editingId.value, draft.value)
    } else {
      await opsAPI.createAlertRule(draft.value)
    }
    showEditor.value = false
    draft.value = null
    editingId.value = null
    await load()
    appStore.showSuccess(t('admin.ops.alertRules.saveSuccess'))
  } catch (err: any) {
    console.error('[OpsAlertRulesCard] Failed to save rule', err)
    appStore.showError(err?.response?.data?.detail || t('admin.ops.alertRules.saveFailed'))
  } finally {
    saving.value = false
  }
}

const showDeleteConfirm = ref(false)
const pendingDelete = ref<AlertRule | null>(null)

function requestDelete(rule: AlertRule) {
  pendingDelete.value = rule
  showDeleteConfirm.value = true
}

async function confirmDelete() {
  if (!pendingDelete.value?.id) return
  try {
    await opsAPI.deleteAlertRule(pendingDelete.value.id)
    showDeleteConfirm.value = false
    pendingDelete.value = null
    await load()
    appStore.showSuccess(t('admin.ops.alertRules.deleteSuccess'))
  } catch (err: any) {
    console.error('[OpsAlertRulesCard] Failed to delete rule', err)
    appStore.showError(err?.response?.data?.detail || t('admin.ops.alertRules.deleteFailed'))
  }
}

function cancelDelete() {
  showDeleteConfirm.value = false
  pendingDelete.value = null
}
</script>

<template>
  <section class="card p-6">
    <div class="mb-4 flex flex-wrap items-start justify-between gap-3 sm:gap-4">
      <div class="flex items-center gap-1.5">
        <h3 class="text-sm font-bold text-highlighted">{{ t('admin.ops.alertRules.title') }}</h3>
        <HelpTooltip :content="t('admin.ops.alertRules.description')" width-class="w-72" />
      </div>

      <div class="flex items-center gap-2">
        <button class="btn btn-sm btn-primary min-h-11 sm:min-h-0" :disabled="loading" @click="openCreate">
          {{ t('admin.ops.alertRules.create') }}
        </button>
        <button
          class="btn btn-sm btn-secondary min-h-11 sm:min-h-0"
          :disabled="loading"
          @click="load"
        >
          <UIcon name="i-kubai-rotate-cw" class="size-3.5" :class="{ 'animate-spin motion-reduce:animate-none': loading }" aria-hidden="true" />
          {{ t('common.refresh') }}
        </button>
      </div>
    </div>

    <div v-if="quickRules.length" class="mb-4 grid gap-3 md:grid-cols-2">
      <div
        v-for="item in quickRules"
        :key="item.rule.id"
        class="rounded-xl border border-default bg-muted p-4"
      >
        <div class="flex items-start justify-between gap-3">
          <div class="flex min-w-0 items-center gap-1">
            <p class="text-xs font-bold text-highlighted">{{ item.title }}</p>
            <HelpTooltip v-if="item.hint" :content="item.hint" />
          </div>
          <span
            class="shrink-0 rounded-md bg-default px-2 py-1 font-mono text-[11px] font-bold tabular-nums text-default ring-1 ring-default"
          >
            {{ item.rule.operator }} {{ item.rule.threshold }}{{ item.unit }}
          </span>
        </div>
        <div class="mt-3 flex flex-wrap items-center gap-2">
          <button
            v-for="preset in item.presets"
            :key="preset"
            type="button"
            class="min-h-11 sm:min-h-8 rounded-lg px-2.5 py-1 text-xs font-semibold tabular-nums transition-[color,background-color,transform] duration-150 active:scale-[0.97] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
            :class="
              Number(item.rule.threshold) === preset
                ? 'bg-primary text-inverted'
                : 'bg-default text-muted ring-1 ring-default [@media(hover:hover)_and_(pointer:fine)]:hover:bg-elevated [@media(hover:hover)_and_(pointer:fine)]:hover:text-highlighted'
            "
            @click="item.rule.threshold = preset"
          >
            {{ preset }}{{ item.unit }}
          </button>
          <div class="flex items-center gap-1.5">
            <input
              v-model.number="item.rule.threshold"
              type="number"
              min="0"
              step="0.1"
              class="input w-24 text-sm tabular-nums"
            />
            <button
              type="button"
              class="btn btn-sm btn-primary min-h-11 sm:min-h-0"
              :disabled="quickSavingId === item.rule.id"
              @click="saveQuickThreshold(item.rule)"
            >
              {{ quickSavingId === item.rule.id ? t('common.saving') : t('common.save') }}
            </button>
          </div>
        </div>
      </div>
    </div>

    <div v-if="loading" class="py-10 text-center text-sm text-muted">
      {{ t('admin.ops.alertRules.loading') }}
    </div>

    <div v-else-if="sortedRules.length === 0" class="rounded-xl border border-dashed border-default p-8 text-center text-sm text-muted">
      {{ t('admin.ops.alertRules.empty') }}
    </div>

    <div v-else class="max-h-[520px] overflow-hidden rounded-xl border border-default">
      <div class="max-h-[520px] overflow-x-auto overflow-y-auto overscroll-contain">
        <div v-if="!isDesktopViewport" class="divide-y divide-muted">
          <div v-for="row in sortedRules" :key="row.id" class="space-y-2 p-4">
            <div class="flex items-start justify-between gap-2">
              <div class="min-w-0">
                <div class="wrap-anywhere text-xs font-bold text-highlighted">{{ row.name }}</div>
                <div v-if="row.description" class="mt-0.5 line-clamp-2 text-[11px] text-muted">
                  {{ row.description }}
                </div>
              </div>
              <span class="shrink-0 text-xs font-bold text-default">{{ row.severity }}</span>
            </div>
            <div class="text-xs text-default">
              <span class="font-mono">{{ row.metric_type }}</span>
              <span class="mx-1 text-dimmed">{{ row.operator }}</span>
              <span class="font-mono tabular-nums">{{ row.threshold }}</span>
            </div>
            <div class="flex items-center justify-between gap-2">
              <span class="text-xs text-default">
                {{ row.enabled ? t('common.enabled') : t('common.disabled') }}
              </span>
              <div class="flex items-center gap-2">
                <button class="btn btn-sm btn-secondary min-h-11 sm:min-h-0" @click="openEdit(row)">{{ t('common.edit') }}</button>
                <button class="btn btn-sm btn-danger min-h-11 sm:min-h-0" @click="requestDelete(row)">{{ t('common.delete') }}</button>
              </div>
            </div>
            <div v-if="row.updated_at" class="tabular-nums text-[10px] text-dimmed">
              {{ formatDateTime(row.updated_at) }}
            </div>
          </div>
        </div>
        <table v-else class="min-w-full divide-y divide-default">
          <thead class="sticky top-0 z-10 bg-muted">
            <tr>
              <th class="px-4 py-3 text-left text-[11px] font-bold uppercase tracking-wider text-muted">
                {{ t('admin.ops.alertRules.table.name') }}
              </th>
              <th class="px-4 py-3 text-left text-[11px] font-bold uppercase tracking-wider text-muted">
                {{ t('admin.ops.alertRules.table.metric') }}
              </th>
              <th class="px-4 py-3 text-left text-[11px] font-bold uppercase tracking-wider text-muted">
                {{ t('admin.ops.alertRules.table.severity') }}
              </th>
              <th class="px-4 py-3 text-left text-[11px] font-bold uppercase tracking-wider text-muted">
                {{ t('admin.ops.alertRules.table.enabled') }}
              </th>
              <th class="px-4 py-3 text-right text-[11px] font-bold uppercase tracking-wider text-muted">
                {{ t('admin.ops.alertRules.table.actions') }}
              </th>
            </tr>
          </thead>
          <tbody class="divide-y divide-default bg-default">
            <tr v-for="row in sortedRules" :key="row.id" class="transition-colors duration-150 [@media(hover:hover)_and_(pointer:fine)]:hover:bg-elevated/50">
              <td class="px-4 py-3">
                <div class="wrap-anywhere text-xs font-bold text-highlighted">{{ row.name }}</div>
                <div v-if="row.description" class="mt-0.5 line-clamp-2 text-[11px] text-muted">
                  {{ row.description }}
                </div>
                <div v-if="row.updated_at" class="mt-1 tabular-nums text-[10px] text-dimmed">
                  {{ formatDateTime(row.updated_at) }}
                </div>
              </td>
              <td class="whitespace-nowrap px-4 py-3 text-xs text-default">
                <span class="font-mono">{{ row.metric_type }}</span>
                <span class="mx-1 text-dimmed">{{ row.operator }}</span>
                <span class="font-mono tabular-nums">{{ row.threshold }}</span>
              </td>
              <td class="whitespace-nowrap px-4 py-3 text-xs font-bold text-default">
                {{ row.severity }}
              </td>
              <td class="whitespace-nowrap px-4 py-3 text-xs text-default">
                {{ row.enabled ? t('common.enabled') : t('common.disabled') }}
              </td>
              <td class="whitespace-nowrap px-4 py-3 text-right text-xs">
                <button class="btn btn-sm btn-secondary min-h-11 sm:min-h-0" @click="openEdit(row)">{{ t('common.edit') }}</button>
                <button class="ml-2 btn btn-sm btn-danger min-h-11 sm:min-h-0" @click="requestDelete(row)">{{ t('common.delete') }}</button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>

    <BaseDialog
      :show="showEditor"
      :title="editingId ? t('admin.ops.alertRules.editTitle') : t('admin.ops.alertRules.createTitle')"
      width="wide"
      @close="showEditor = false"
    >
      <div class="space-y-4">
        <div v-if="!editorValidation.valid" class="rounded-xl bg-red-50 p-4 text-xs text-red-700 dark:bg-red-900/30 dark:text-red-300">
          <div class="font-bold">{{ t('admin.ops.alertRules.validation.title') }}</div>
          <ul class="mt-1 list-disc pl-5">
            <li v-for="e in editorValidation.errors" :key="e">{{ e }}</li>
          </ul>
        </div>

        <div class="grid grid-cols-1 gap-4 md:grid-cols-2">
          <div class="md:col-span-2">
            <label class="input-label">{{ t('admin.ops.alertRules.form.name') }}</label>
            <input v-model="draft!.name" class="input" type="text" />
          </div>

          <div class="md:col-span-2">
            <label class="input-label">{{ t('admin.ops.alertRules.form.description') }}</label>
            <input v-model="draft!.description" class="input" type="text" />
          </div>

          <div>
            <div class="mb-1 flex items-center gap-1">
              <label class="input-label mb-0">{{ t('admin.ops.alertRules.form.metric') }}</label>
              <HelpTooltip v-if="selectedMetricDefinition" width-class="w-72">
                <p>{{ selectedMetricDefinition.description }}</p>
                <p class="mt-1.5">
                  {{
                    t('admin.ops.alertRules.hints.recommended', {
                      operator: selectedMetricDefinition.recommendedOperator,
                      threshold: selectedMetricDefinition.recommendedThreshold,
                      unit: selectedMetricDefinition.unit || ''
                    })
                  }}
                </p>
              </HelpTooltip>
            </div>
            <Select v-model="draft!.metric_type" :options="metricOptions" />
          </div>

          <div>
            <label class="input-label">{{ t('admin.ops.alertRules.form.operator') }}</label>
            <Select v-model="draft!.operator" :options="operatorOptions" />
          </div>

          <div class="md:col-span-2">
            <div class="mb-1 flex items-center gap-1">
              <label class="input-label mb-0">
                {{ t('admin.ops.alertRules.form.groupId') }}
                <span v-if="isGroupMetricSelected" class="ml-1 text-red-500">*</span>
              </label>
              <HelpTooltip :content="isGroupMetricSelected ? t('admin.ops.alertRules.hints.groupRequired') : t('admin.ops.alertRules.hints.groupOptional')" />
            </div>
            <Select
              v-model="draftGroupId"
              :options="groupOptions"
              searchable
              :placeholder="t('admin.ops.alertRules.form.groupPlaceholder')"
              :error="isGroupMetricSelected && !draftGroupId"
            />
          </div>

          <div>
            <label class="input-label">{{ t('admin.ops.alertRules.form.threshold') }}</label>
            <input v-model.number="draft!.threshold" class="input tabular-nums" type="number" />
          </div>

          <div>
            <label class="input-label">{{ t('admin.ops.alertRules.form.severity') }}</label>
            <Select v-model="draft!.severity" :options="severityOptions" />
          </div>

          <div>
            <label class="input-label">{{ t('admin.ops.alertRules.form.window') }}</label>
            <Select v-model="draft!.window_minutes" :options="windowOptions" />
          </div>

          <div>
            <label class="input-label">{{ t('admin.ops.alertRules.form.sustained') }}</label>
            <input v-model.number="draft!.sustained_minutes" class="input tabular-nums" type="number" min="1" max="1440" />
          </div>

          <div>
            <label class="input-label">{{ t('admin.ops.alertRules.form.cooldown') }}</label>
            <input v-model.number="draft!.cooldown_minutes" class="input tabular-nums" type="number" min="0" max="1440" />
          </div>

          <div class="flex items-center justify-between rounded-xl border border-default bg-muted px-4 py-3 md:col-span-2">
            <span class="text-xs font-bold text-default">{{ t('admin.ops.alertRules.form.enabled') }}</span>
            <UCheckbox v-model="draft!.enabled" />
          </div>

          <div class="flex items-center justify-between rounded-xl border border-default bg-muted px-4 py-3 md:col-span-2">
            <span class="text-xs font-bold text-default">{{ t('admin.ops.alertRules.form.notifyEmail') }}</span>
            <UCheckbox v-model="draft!.notify_email" />
          </div>
        </div>
      </div>

      <template #footer>
        <div class="flex items-center justify-end gap-2">
          <button class="btn btn-secondary min-h-11 sm:min-h-0" :disabled="saving" @click="showEditor = false">
            {{ t('common.cancel') }}
          </button>
          <button class="btn btn-primary min-h-11 sm:min-h-0" :disabled="saving" @click="save">
            {{ saving ? t('common.saving') : t('common.save') }}
          </button>
        </div>
      </template>
    </BaseDialog>

    <ConfirmDialog
      :show="showDeleteConfirm"
      :title="t('admin.ops.alertRules.deleteConfirmTitle')"
      :message="t('admin.ops.alertRules.deleteConfirmMessage')"
      :confirmText="t('common.delete')"
      :cancelText="t('common.cancel')"
      @confirm="confirmDelete"
      @cancel="cancelDelete"
    />
  </section>
</template>
