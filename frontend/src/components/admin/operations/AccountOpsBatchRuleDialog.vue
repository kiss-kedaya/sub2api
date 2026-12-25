<template>
  <BaseDialog
    :show="show"
    :title="t('accountOps.batchRuleTitle')"
    :width="isMixed ? 'wide' : 'normal'"
    @close="close"
  >
    <form id="account-ops-batch-rule-form" class="max-h-[70dvh] space-y-5 overflow-y-auto pr-1 [scrollbar-gutter:stable]" @submit.prevent="save">
      <div class="space-y-2">
        <p class="text-sm font-medium text-highlighted">
          {{ isMixed ? t('accountOps.batchMixedRuleScope') : t('accountOps.batchRuleScope', { count: accounts.length }) }}
        </p>
        <p class="rounded-lg bg-warning/10 px-2.5 py-1.5 text-xs text-warning">
          {{ t('accountOps.batchReplaceHint') }}
        </p>
        <p v-if="!validSelection" role="alert" class="text-sm text-error">
          {{ t('accountOps.batchInvalidSelection') }}
        </p>
        <p v-else-if="mixedUnits" role="alert" class="text-sm text-error">
          {{ t('accountOps.batchMixedUnits') }}
        </p>
      </div>

      <div class="grid gap-x-8 gap-y-5" :class="{ 'sm:grid-cols-2': isMixed }">
        <fieldset
          v-for="section in sections"
          :key="section.metric"
          :disabled="busy"
          class="min-w-0 space-y-5"
        >
          <legend class="inline-flex items-center text-sm font-semibold text-highlighted">
            <span>{{ t(section.metric === 'quota' ? 'accountOps.batchQuotaRules' : 'accountOps.batchBalanceRules') }}</span>
            <HelpTooltip
              trigger="auto"
              :content="t(section.metric === 'quota' ? 'accountOps.quotaOnceHint' : 'accountOps.balanceOnceHint')"
              :aria-label="t(section.metric === 'quota' ? 'accountOps.batchQuotaRules' : 'accountOps.batchBalanceRules')"
            />
          </legend>
          <UCollapsible :unmount-on-hide="false" class="pt-3">
            <UButton color="neutral" variant="link" size="xs" class="p-0" trailing-icon="i-kubai-chevron-down" :label="t('accountOps.selectedAccounts', { count: section.accounts.length })" />
            <template #content>
              <ul class="mt-2 max-h-32 space-y-2 overflow-y-auto">
                <li v-for="account in section.accounts" :key="account.account_id" class="wrap-break-word text-sm text-default">
                  <span class="font-medium">{{ account.account_name }}</span>
                  <span class="ml-2 text-xs text-muted">
                    #{{ account.account_id }}<template v-if="account.type === 'apikey'"> · {{ account.unit }}</template>
                  </span>
                </li>
              </ul>
            </template>
          </UCollapsible>
          <USwitch v-model="section.form.enabled" :label="t('accountOps.ruleEnabled')" :data-testid="`${section.testIdPrefix}-enabled`" />
          <UFormField :label="t('accountOps.thresholdValue')">
            <UInput
              :model-value="String(section.form.threshold)"
              type="number"
              :min="section.metric === 'quota' ? 0.01 : 0"
              :max="section.metric === 'quota' ? 100 : 1e12"
              step="any"
              class="w-full"
              :data-testid="`${section.testIdPrefix}-threshold`"
              @update:model-value="section.form.threshold = $event as string | number"
            >
              <template #trailing>
                <span class="text-xs text-muted">{{ section.metric === 'quota' ? '%' : mixedUnits ? '—' : unit }}</span>
              </template>
            </UInput>
          </UFormField>
          <UFormField v-if="section.metric === 'quota'" :label="t('accountOps.quotaWindow')">
            <USelect
              v-model="section.form.window"
              :items="windowItems"
              class="w-full"
              :data-testid="`${section.testIdPrefix}-window`"
            />
          </UFormField>

          <!-- Balance-specific: Repeat interval (0 or >=30m) + 60/30/20/10/5m runway tier timeline selector -->
          <template v-if="section.metric === 'balance'">
            <div class="space-y-2.5 rounded-xl border border-default bg-elevated/40 p-3.5">
              <div class="flex flex-wrap items-center justify-between gap-2">
                <p class="inline-flex items-center text-xs font-semibold text-highlighted">
                  <span>{{ t('accountOps.repeatIntervalLabel') }}</span>
                  <HelpTooltip trigger="auto" :content="t('accountOps.repeatIntervalHint')" :aria-label="t('accountOps.repeatIntervalLabel')" />
                </p>
                <span class="text-[11px] tabular-nums text-muted">
                  {{ section.form.repeatMinutes === 0 ? t('accountOps.repeatIntervalOnce') : t('accountOps.policyRepeatEvery', { minutes: section.form.repeatMinutes }) }}
                </span>
              </div>
              <div class="flex flex-wrap items-center gap-1.5" role="group" :aria-label="t('accountOps.repeatIntervalLabel')">
                <button
                  v-for="opt in repeatOptions"
                  :key="opt.value"
                  type="button"
                  class="min-h-8 rounded-full border px-2.5 text-xs font-medium tabular-nums transition-colors max-sm:min-h-10"
                  :class="section.form.repeatMinutes === opt.value
                    ? 'border-primary bg-primary/10 text-primary'
                    : 'border-default bg-default text-muted hover:text-highlighted'"
                  :data-testid="`${section.testIdPrefix}-repeat-${opt.value}`"
                  @click="selectRepeat(section.form, opt.value)"
                >
                  {{ opt.label }}
                </button>
                <UInput
                  :model-value="section.form.repeatRaw"
                  type="number"
                  min="0"
                  max="1440"
                  step="1"
                  size="xs"
                  class="w-20 tabular-nums"
                  :data-testid="`${section.testIdPrefix}-repeat-input`"
                  :aria-label="t('accountOps.repeatIntervalLabel')"
                  @update:model-value="setRepeatInput(section.form, $event)"
                />
              </div>
            </div>

            <div class="space-y-3 rounded-xl border border-default bg-elevated/40 p-3.5">
              <div class="flex items-center justify-between gap-2">
                <USwitch
                  v-model="section.form.etaEnabled"
                  size="sm"
                  :label="t('accountOps.etaRuleToggle')"
                  :data-testid="`${section.testIdPrefix}-eta-enabled`"
                  @update:model-value="section.form.etaDirty = true"
                />
                <div class="flex flex-wrap items-center gap-1">
                  <button
                    v-for="preset in etaPresets"
                    :key="preset.key"
                    type="button"
                    class="rounded-full border px-2 py-0.5 text-[11px] font-medium transition-colors"
                    :class="isEtaPresetActive(section.form, preset)
                      ? 'border-primary bg-primary/10 text-primary'
                      : 'border-default bg-default text-muted hover:text-highlighted'"
                    :data-testid="`${section.testIdPrefix}-eta-preset-${preset.key}`"
                    @click="applyEtaPreset(section.form, preset)"
                  >
                    {{ preset.label }}
                  </button>
                </div>
              </div>

              <div v-if="section.form.etaEnabled" class="space-y-2">
                <p class="text-[11px] font-medium text-muted">{{ t('accountOps.etaTiersLabel') }}</p>
                <!-- Interactive continuous timeline selector -->
                <div class="relative flex items-center justify-between gap-1.5 pt-1">
                  <div class="pointer-events-none absolute inset-x-3 top-5 h-0.5 bg-accented" aria-hidden="true" />
                  <button
                    v-for="tier in allEtaTiers"
                    :key="tier"
                    type="button"
                    class="relative z-10 flex min-w-12 flex-col items-center gap-1 rounded-lg border px-2 py-1.5 text-xs font-medium tabular-nums transition-colors max-sm:min-h-11"
                    :class="section.form.etaTiers.includes(tier)
                      ? (tier <= 10 ? 'border-error/50 bg-error/10 text-error' : tier <= 30 ? 'border-warning/50 bg-warning/10 text-warning' : 'border-primary/50 bg-primary/10 text-primary')
                      : 'border-default bg-default text-muted hover:text-highlighted'"
                    :aria-pressed="section.form.etaTiers.includes(tier)"
                    :data-testid="`${section.testIdPrefix}-eta-tier-${tier}`"
                    @click="toggleEtaTier(section.form, tier)"
                  >
                    <span>{{ tier }}m</span>
                    <span v-if="sampleBurnRate > 0" class="text-[10px] opacity-80">
                      {{ formatTierPreview(tier) }}
                    </span>
                  </button>
                </div>
                <p class="text-[11px] text-muted">
                  {{ sampleBurnRate > 0
                    ? t('accountOps.etaPreviewBalance', { amount: formatRateSummary })
                    : t('accountOps.etaPreviewNoRate') }}
                </p>
              </div>
            </div>
          </template>

          <div class="space-y-2.5">
            <p class="text-sm font-medium text-highlighted">{{ t('accountOps.transitionNotices') }}</p>
            <div class="flex items-center gap-1">
              <UCheckbox
                v-model="section.form.notifyAlert"
                :label="t('accountOps.notifyAlert')"
                :data-testid="`${section.testIdPrefix}-notify-alert`"
              />
              <HelpTooltip trigger="auto" :content="t('accountOps.notifyAlertHint')" :aria-label="t('accountOps.notifyAlert')" />
            </div>
            <div class="flex items-center gap-1">
              <UCheckbox
                v-model="section.form.notifyRecovery"
                :label="t('accountOps.notifyRecovery')"
                :data-testid="`${section.testIdPrefix}-notify-recovery`"
              />
              <HelpTooltip trigger="auto" :content="t('accountOps.notifyRecoveryHint')" :aria-label="t('accountOps.notifyRecovery')" />
            </div>
          </div>
        </fieldset>
      </div>
    </form>
    <template #footer>
      <div class="flex justify-end gap-2">
        <UButton color="neutral" variant="subtle" data-testid="cancel-batch-rules" :label="t('common.cancel')" @click="close" />
        <UButton
          type="submit"
          form="account-ops-batch-rule-form"
          data-testid="save-batch-rules"
          :disabled="busy || !validSelection || mixedUnits"
          :label="busy ? t('common.loading') : t('accountOps.saveBatchRules', { count: accounts.length })"
        />
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { accountOpsMessages } from './accountOpsMessages'
import { accountOpsRuleLookup } from './accountOpsRuleLookup'
import BaseDialog from '@/components/common/BaseDialog.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import { saveAccountOpsRuleGroups, saveAccountOpsRulesBatch } from '@/api/admin/accountOps'
import type { AccountOpsConfig, AccountOpsRuleBatchGroup, AccountOpsRuleInput, AccountOpsThresholdAccount } from '@/api/admin/accountOps'
import { extractApiErrorMessage } from '@/utils/apiError'

interface RuleForm {
  enabled: boolean
  threshold: string | number
  window: string
  notifyAlert: boolean
  notifyRecovery: boolean
  repeatMinutes: number
  repeatRaw: string
  repeatDirty: boolean
  etaEnabled: boolean
  etaTiers: number[]
  etaDirty: boolean
}
interface RuleSection {
  metric: 'balance' | 'quota'
  form: RuleForm
  accounts: AccountOpsThresholdAccount[]
  testIdPrefix: string
}

const allEtaTiers = [60, 30, 20, 10, 5]
const props = defineProps<{ show: boolean; accounts: AccountOpsThresholdAccount[]; config?: AccountOpsConfig }>()
const emit = defineEmits<{
  (event: 'close'): void
  (event: 'saved', config: AccountOpsConfig): void
  (event: 'error', message: string): void
}>()
const { t } = useI18n({ useScope: 'local', messages: accountOpsMessages })
const repeatOptions = computed(() => [
  { value: 0, label: t('accountOps.repeatIntervalOnce') },
  { value: 30, label: '30m' },
  { value: 60, label: '60m' },
  { value: 120, label: '120m' },
])
const etaPresets = computed(() => [
  { key: 'all', label: t('accountOps.etaPresetAll'), enabled: true, tiers: [60, 30, 20, 10, 5] },
  { key: 'urgent', label: t('accountOps.etaPresetUrgent'), enabled: true, tiers: [20, 10, 5] },
  { key: 'critical', label: t('accountOps.etaPresetCritical'), enabled: true, tiers: [10, 5] },
  { key: 'off', label: t('accountOps.etaPresetOff'), enabled: false, tiers: [] as number[] },
])
const newForm = (): RuleForm => ({
  enabled: true, threshold: '', window: 'any', notifyAlert: true, notifyRecovery: true,
  repeatMinutes: 30, repeatRaw: '30', repeatDirty: false, etaEnabled: true, etaTiers: [...allEtaTiers], etaDirty: false,
})
const balanceForm = reactive(newForm())
const quotaForm = reactive(newForm())
const busy = ref(false)
const balanceAccounts = computed(() => props.accounts.filter(account => account.type === 'apikey'))
const quotaAccounts = computed(() => props.accounts.filter(account => account.type === 'oauth'))
const isMixed = computed(() => balanceAccounts.value.length > 0 && quotaAccounts.value.length > 0)
const validSelection = computed(() => props.accounts.length > 0
  && props.accounts.length === balanceAccounts.value.length + quotaAccounts.value.length)
const unit = computed(() => balanceAccounts.value[0]?.unit ?? '')
const mixedUnits = computed(() => balanceAccounts.value.some(account => account.unit !== unit.value))
const sampleBurnRate = computed(() => {
  const withRate = balanceAccounts.value.find(account => (account.burn_rate_per_min ?? 0) > 0)
  return withRate?.burn_rate_per_min ?? 0
})
const formatTierPreview = (tier: number) => {
  const amount = sampleBurnRate.value * tier
  return unit.value.toUpperCase() === 'USD' ? `$${amount.toFixed(1)}` : amount.toFixed(1)
}
const formatRateSummary = computed(() => {
  const r = sampleBurnRate.value
  return unit.value.toUpperCase() === 'USD' ? `$${r.toFixed(2)}/m` : `${r.toFixed(2)} ${unit.value}/m`
})
const commonWindows = computed(() => (quotaAccounts.value[0]?.usage_windows ?? [])
  .filter(window => window.window !== 'any'
    && quotaAccounts.value.every(account => account.usage_windows.some(candidate => candidate.window === window.window))))
const windowItems = computed(() => [{ value: 'any', label: t('accountOps.anyWindow') }, ...commonWindows.value.map(window => ({ value: window.window, label: window.label }))])
const sections = computed<RuleSection[]>(() => {
  const result: RuleSection[] = []
  if (balanceAccounts.value.length) result.push({
    metric: 'balance', form: balanceForm, accounts: balanceAccounts.value,
    testIdPrefix: isMixed.value ? 'batch-balance-rule' : 'batch-rule'
  })
  if (quotaAccounts.value.length) result.push({
    metric: 'quota', form: quotaForm, accounts: quotaAccounts.value,
    testIdPrefix: isMixed.value ? 'batch-quota-rule' : 'batch-rule'
  })
  return result
})
const scopeKey = computed(() => JSON.stringify(props.accounts.map(account => ({
  id: account.account_id,
  type: account.type,
  unit: account.type === 'apikey' ? account.unit : undefined,
  windows: account.type === 'oauth' ? account.usage_windows.map(window => window.window) : undefined
}))))
let sequence = 0

function selectRepeat(form: RuleForm, value: number) {
  form.repeatMinutes = value
  form.repeatRaw = String(value)
  form.repeatDirty = true
}
function setRepeatInput(form: RuleForm, raw: unknown) {
  const str = String(raw ?? '').trim()
  form.repeatRaw = str
  form.repeatDirty = true
  if (str === '') {
    form.repeatMinutes = Number.NaN
    return
  }
  const parsed = Number(str)
  form.repeatMinutes = Number.isInteger(parsed) ? parsed : Number.NaN
}
function toggleEtaTier(form: RuleForm, tier: number) {
  const set = new Set(form.etaTiers)
  if (set.has(tier)) {
    if (set.size > 1) set.delete(tier)
  } else {
    set.add(tier)
  }
  form.etaTiers = [...set].sort((a, b) => b - a)
  form.etaDirty = true
}
function applyEtaPreset(form: RuleForm, preset: { enabled: boolean; tiers: number[] }) {
  form.etaEnabled = preset.enabled
  if (preset.enabled) form.etaTiers = [...preset.tiers]
  form.etaDirty = true
}
function isEtaPresetActive(form: RuleForm, preset: { enabled: boolean; tiers: number[] }): boolean {
  if (!preset.enabled) return !form.etaEnabled
  return form.etaEnabled && form.etaTiers.length === preset.tiers.length && preset.tiers.every((v, i) => form.etaTiers[i] === v)
}

watch([() => props.show, scopeKey], () => {
  sequence++
  busy.value = false
  Object.assign(balanceForm, newForm())
  Object.assign(quotaForm, newForm())
  // Reuse accountOpsRuleLookup instead of only checking [0].account_id.
  const balance = accountOpsRuleLookup(props.config?.balance_thresholds)(balanceAccounts.value)
  if (balance) {
    Object.assign(balanceForm, {
      enabled: balance.enabled,
      threshold: balance.threshold,
      notifyAlert: balance.notify_alert ?? true,
      notifyRecovery: balance.notify_recovery ?? true,
      repeatMinutes: balance.repeat_minutes ?? 30,
      repeatRaw: String(balance.repeat_minutes ?? 30),
      repeatDirty: balance.repeat_minutes !== undefined,
      etaEnabled: balance.eta_enabled ?? true,
      etaTiers: balance.eta_tiers?.length ? [...balance.eta_tiers].sort((a, b) => b - a) : [...allEtaTiers],
      etaDirty: balance.eta_enabled !== undefined || (balance.eta_tiers?.length ?? 0) > 0,
    })
  }
  const quota = accountOpsRuleLookup(props.config?.quota_thresholds)(quotaAccounts.value)
  if (quota) {
    Object.assign(quotaForm, {
      enabled: quota.enabled,
      threshold: quota.threshold_percent,
      window: quota.window,
      notifyAlert: quota.notify_alert ?? true,
      notifyRecovery: quota.notify_recovery ?? true,
    })
  }
}, { immediate: true, flush: 'pre' })

function close() {
  sequence++
  busy.value = false
  emit('close')
}

onBeforeUnmount(() => { sequence++ })

function validThreshold(section: RuleSection): boolean {
  const value = Number(section.form.threshold)
  const quota = section.metric === 'quota'
  return String(section.form.threshold).trim() !== '' && Number.isFinite(value)
    && value >= (quota ? Number.MIN_VALUE : 0) && value <= (quota ? 100 : 1e12)
}

function validRepeat(section: RuleSection): boolean {
  if (section.metric !== 'balance') return true
  if (!section.form.repeatDirty) return true
  if (section.form.repeatRaw.trim() === '') return false
  const rep = section.form.repeatMinutes
  return Number.isInteger(rep) && (rep === 0 || (rep >= 30 && rep <= 1440))
}

function buildRule(section: RuleSection): AccountOpsRuleInput {
  const value = Number(section.form.threshold)
  if (section.metric === 'quota') {
    return {
      metric: 'quota',
      enabled: section.form.enabled,
      notify_alert: section.form.notifyAlert,
      notify_recovery: section.form.notifyRecovery,
      threshold_percent: value,
      window: section.form.window,
    }
  }
  const rule: AccountOpsRuleInput = {
    metric: 'balance',
    enabled: section.form.enabled,
    notify_alert: section.form.notifyAlert,
    notify_recovery: section.form.notifyRecovery,
    threshold: value,
    unit: unit.value,
  }
  if (section.form.repeatDirty) {
    rule.repeat_minutes = section.form.repeatMinutes
  }
  if (section.form.etaDirty) {
    rule.eta_enabled = section.form.etaEnabled
    rule.eta_tiers = [...section.form.etaTiers].sort((a, b) => b - a)
  }
  return rule
}

async function save() {
  if (!props.show || busy.value) return
  if (!validSelection.value) {
    emit('error', t('accountOps.batchInvalidSelection'))
    return
  }
  if (mixedUnits.value) {
    emit('error', t('accountOps.batchMixedUnits'))
    return
  }
  if (!sections.value.every(validThreshold)) {
    emit('error', t('accountOps.invalidThreshold'))
    return
  }
  if (!sections.value.every(validRepeat)) {
    emit('error', t('accountOps.repeatIntervalInvalid'))
    return
  }

  const groups: AccountOpsRuleBatchGroup[] = sections.value.map(section => ({
    account_ids: section.accounts.map(account => account.account_id),
    rule: buildRule(section)
  }))
  const current = sequence
  busy.value = true
  try {
    const config = groups.length === 1
      ? await saveAccountOpsRulesBatch(groups[0]!.account_ids, groups[0]!.rule)
      : await saveAccountOpsRuleGroups(groups)
    if (sequence === current) {
      emit('saved', config)
      close()
    }
  } catch (error) {
    if (sequence === current) emit('error', extractApiErrorMessage(error, t('accountOps.saveFailed')))
  } finally {
    if (sequence === current) busy.value = false
  }
}
</script>
