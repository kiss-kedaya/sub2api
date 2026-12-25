<template>
  <BaseDialog
    :show="show"
    width="normal"
    :title="t('subsiteAdmin.selfOperated.accounts.batchEditTitle', { count: accountIds.length })"
    :help="t('subsiteAdmin.selfOperated.accounts.batchEditHint')"
    @close="emit('close')"
  >
    <form id="self-operated-accounts-batch-edit-form" class="space-y-3" @submit.prevent="handleSubmit">
      <div class="space-y-2.5">
        <div class="rounded-xl border border-default p-3">
          <div class="flex items-center justify-between gap-2">
            <UCheckbox
              v-model="form.applyRateMultiplier"
              :label="t('subsiteAdmin.selfOperated.accounts.rateLabel')"
              data-testid="batch-edit-toggle-rate"
            />
            <UInput
              v-model="form.rate_multiplier"
              type="text"
              inputmode="decimal"
              class="w-36"
              :disabled="!form.applyRateMultiplier || submitting"
              data-testid="batch-edit-rate-input"
            />
          </div>
          <p v-if="rateMultiplierError" class="mt-1.5 text-xs text-error" data-testid="batch-edit-rate-error">
            {{ rateMultiplierError }}
          </p>
        </div>

        <div class="rounded-xl border border-default p-3">
          <div class="flex items-center justify-between gap-2">
            <UCheckbox
              v-model="form.applyConcurrency"
              :label="t('subsiteAdmin.selfOperated.accounts.concurrencyLabel')"
              data-testid="batch-edit-toggle-concurrency"
            />
            <UInput
              v-model.number="form.concurrency"
              type="number"
              min="1"
              step="1"
              class="w-36"
              :disabled="!form.applyConcurrency || submitting"
              data-testid="batch-edit-concurrency-input"
            />
          </div>
        </div>

        <div class="rounded-xl border border-default p-3">
          <div class="flex items-center justify-between gap-2">
            <UCheckbox
              v-model="form.applyPriority"
              :label="t('subsiteAdmin.selfOperated.accounts.priorityLabel')"
              data-testid="batch-edit-toggle-priority"
            />
            <UInput
              v-model.number="form.priority"
              type="number"
              step="1"
              class="w-36"
              :disabled="!form.applyPriority || submitting"
              data-testid="batch-edit-priority-input"
            />
          </div>
        </div>

        <div class="rounded-xl border border-default p-3">
          <div class="flex items-center justify-between gap-2">
            <UCheckbox
              v-model="form.applySchedulable"
              :label="t('subsiteAdmin.selfOperated.accounts.schedulableLabel')"
              data-testid="batch-edit-toggle-schedulable"
            />
            <div class="w-40">
              <Select
                v-model="form.schedulable"
                :options="schedulableOptions"
                :searchable="false"
                :disabled="!form.applySchedulable || submitting"
                data-testid="batch-edit-schedulable-select"
              />
            </div>
          </div>
        </div>

        <div class="rounded-xl border border-default p-3">
          <div class="flex items-center justify-between gap-2">
            <div class="flex min-w-0 items-center gap-1">
              <UCheckbox
                v-model="form.applyProbeEnabled"
                :label="t('subsiteAdmin.selfOperated.accounts.probeEnabledLabel')"
                data-testid="batch-edit-toggle-probe"
              />
              <HelpTooltip
                trigger="auto"
                :content="t('subsiteAdmin.selfOperated.accounts.batchEditProbeHint')"
                :aria-label="t('subsiteAdmin.selfOperated.accounts.probeEnabledLabel')"
              />
            </div>
            <div class="w-40">
              <Select
                v-model="form.probe_enabled"
                :options="booleanToggleOptions"
                :searchable="false"
                :disabled="!form.applyProbeEnabled || submitting"
                data-testid="batch-edit-probe-select"
              />
            </div>
          </div>
        </div>

        <div class="rounded-xl border border-default p-3">
          <div class="flex items-center justify-between gap-2">
            <div class="flex min-w-0 items-center gap-1">
              <UCheckbox
                v-model="form.applyRateSyncEnabled"
                :label="t('subsiteAdmin.selfOperated.accounts.rateSyncEnabledLabel')"
                data-testid="batch-edit-toggle-rate-sync"
              />
              <HelpTooltip
                trigger="auto"
                :content="t('subsiteAdmin.selfOperated.accounts.batchEditRateSyncHint')"
                :aria-label="t('subsiteAdmin.selfOperated.accounts.rateSyncEnabledLabel')"
              />
            </div>
            <div class="w-40">
              <Select
                v-model="form.rate_sync_enabled"
                :options="booleanToggleOptions"
                :searchable="false"
                :disabled="!form.applyRateSyncEnabled || submitting"
                data-testid="batch-edit-rate-sync-select"
              />
            </div>
          </div>
          <p v-if="billingProbeConflictError" class="mt-1.5 text-xs text-error" data-testid="batch-edit-rate-sync-conflict">
            {{ billingProbeConflictError }}
          </p>
        </div>

        <div class="space-y-2 rounded-xl border border-default p-3">
          <div class="flex items-center gap-1">
            <UCheckbox
              v-model="form.applyProbeIntervals"
              :label="t('admin.accounts.upstreamBilling.customIntervalSection')"
              data-testid="batch-edit-toggle-probe-intervals"
            />
            <HelpTooltip
              trigger="auto"
              :content="t('admin.accounts.upstreamBilling.bulkIntervalHint')"
              :aria-label="t('admin.accounts.upstreamBilling.customIntervalSection')"
            />
          </div>
          <div class="grid grid-cols-1 gap-2 sm:grid-cols-2" :class="{ 'pointer-events-none opacity-55': !form.applyProbeIntervals || submitting }">
            <UFormField :label="t('admin.accounts.upstreamBilling.customRateInterval')">
              <UInput
                v-model="form.probe_interval_minutes"
                type="number"
                min="0"
                max="1440"
                step="1"
                class="w-full"
                :disabled="!form.applyProbeIntervals || submitting"
                :placeholder="t('admin.accounts.upstreamBilling.bulkIntervalPlaceholder')"
                data-testid="batch-edit-probe-interval-input"
              />
            </UFormField>
            <UFormField :label="t('admin.accounts.upstreamBilling.customBalanceInterval')">
              <UInput
                v-model="form.probe_balance_interval_minutes"
                type="number"
                min="0"
                max="1440"
                step="1"
                class="w-full"
                :disabled="!form.applyProbeIntervals || submitting"
                :placeholder="t('admin.accounts.upstreamBilling.bulkIntervalPlaceholder')"
                data-testid="batch-edit-probe-balance-interval-input"
              />
            </UFormField>
          </div>
          <p v-if="probeIntervalError" class="text-xs text-error" data-testid="batch-edit-probe-interval-error">
            {{ probeIntervalError }}
          </p>
        </div>

        <div class="space-y-2 rounded-xl border border-default p-3">
          <div class="flex items-center gap-1">
            <UCheckbox
              v-model="form.applyGroupIds"
              :label="t('subsiteAdmin.selfOperated.accounts.batchEditGroupsLabel')"
              data-testid="batch-edit-toggle-groups"
            />
            <HelpTooltip
              trigger="auto"
              :content="t('subsiteAdmin.selfOperated.accounts.batchEditGroupsHint')"
              :aria-label="t('subsiteAdmin.selfOperated.accounts.batchEditGroupsLabel')"
            />
          </div>
          <div :class="{ 'pointer-events-none opacity-55': !form.applyGroupIds || submitting }" data-testid="batch-edit-groups-select">
            <GroupSelector
              v-model="form.group_ids"
              :groups="groups"
              :platform="commonPlatform"
              :strict-platform-match="true"
            />
          </div>
        </div>

        <div class="space-y-2 rounded-xl border border-default p-3">
          <div class="flex items-center gap-1">
            <UCheckbox
              v-model="form.applyProxy"
              :label="t('subsiteAdmin.selfOperated.accounts.batchEditProxyLabel')"
              data-testid="batch-edit-toggle-proxy"
            />
            <HelpTooltip
              trigger="auto"
              :content="t('subsiteAdmin.selfOperated.accounts.batchEditProxyHint')"
              :aria-label="t('subsiteAdmin.selfOperated.accounts.batchEditProxyLabel')"
            />
          </div>
          <div :class="{ 'pointer-events-none opacity-55': !form.applyProxy || submitting }" data-testid="batch-edit-proxy-select">
            <ProxySelector
              v-model="form.proxy_id"
              :proxies="proxies"
              :disabled="!form.applyProxy || submitting"
              :test-proxy-fn="testProxyFn"
            />
          </div>
        </div>
      </div>
    </form>

    <template #footer>
      <div class="flex justify-end gap-2">
        <UButton color="neutral" variant="subtle" :label="t('common.cancel')" @click="emit('close')" />
        <UButton
          type="submit"
          form="self-operated-accounts-batch-edit-form"
          color="primary"
          :loading="submitting"
          :disabled="readOnly || !hasAnyFieldSelected || Boolean(rateMultiplierError) || Boolean(billingProbeConflictError) || Boolean(probeIntervalError) || accountIds.length === 0"
          :label="t('common.save')"
          data-testid="batch-edit-submit-btn"
        />
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import GroupSelector from '@/components/common/GroupSelector.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import ProxySelector from '@/components/common/ProxySelector.vue'
import Select from '@/components/common/Select.vue'
import { useAppStore } from '@/stores'
import type { Group, GroupPlatform, Proxy } from '@/types'
import { isStepUpCancelled } from '@/utils/stepUpErrors'
import { notifySubsiteBatchResult } from '@/utils/subsiteBatchFeedback'
import { extractSubsiteErrorMessage } from '@/utils/subsiteFormat'
import {
  subsiteAdminAPI,
  type BatchSelfOperatedAccountUpdates,
  type SubsiteBatchResult,
} from '@/api/subsiteAdmin'

const props = withDefaults(
  defineProps<{
    show: boolean
    accountIds: number[]
    selectedPlatforms?: string[]
    groups: (Group & { account_count?: number })[]
    proxies?: Proxy[]
    testProxyFn?: (id: number) => Promise<{
      success: boolean
      message: string
      latency_ms?: number
      ip_address?: string
      city?: string
      region?: string
      country?: string
    }>
    readOnly?: boolean
  }>(),
  {
    selectedPlatforms: () => [],
    proxies: () => [],
    testProxyFn: undefined,
    readOnly: false,
  },
)

const emit = defineEmits<{
  close: []
  updated: [result: SubsiteBatchResult]
}>()

const { t } = useI18n()
const appStore = useAppStore()
const submitting = ref(false)

const form = reactive({
  applyRateMultiplier: false,
  rate_multiplier: '1',
  applyConcurrency: false,
  concurrency: 10,
  applyPriority: false,
  priority: 50,
  applySchedulable: false,
  schedulable: true,
  applyProbeEnabled: false,
  probe_enabled: true,
  applyRateSyncEnabled: false,
  rate_sync_enabled: true,
  applyProbeIntervals: false,
  probe_interval_minutes: '',
  probe_balance_interval_minutes: '',
  applyGroupIds: false,
  group_ids: [] as number[],
  applyProxy: false,
  proxy_id: null as number | null,
})

function resetForm() {
  form.applyRateMultiplier = false
  form.rate_multiplier = '1'
  form.applyConcurrency = false
  form.concurrency = 10
  form.applyPriority = false
  form.priority = 50
  form.applySchedulable = false
  form.schedulable = true
  form.applyProbeEnabled = false
  form.probe_enabled = true
  form.applyRateSyncEnabled = false
  form.rate_sync_enabled = true
  form.applyProbeIntervals = false
  form.probe_interval_minutes = ''
  form.probe_balance_interval_minutes = ''
  form.applyGroupIds = false
  form.group_ids = []
  form.applyProxy = false
  form.proxy_id = null
}

watch(
  () => props.show,
  (open) => {
    if (open) {
      resetForm()
    }
  },
  { immediate: true },
)

const schedulableOptions = computed(() => [
  { value: true, label: t('subsiteAdmin.selfOperated.accounts.schedulableOn') },
  { value: false, label: t('subsiteAdmin.selfOperated.accounts.schedulableOff') },
])

const booleanToggleOptions = computed(() => [
  { value: true, label: t('admin.accounts.upstreamBilling.enabled') },
  { value: false, label: t('admin.accounts.upstreamBilling.disabled') },
])

const commonPlatform = computed<GroupPlatform | undefined>(() => {
  const unique = Array.from(
    new Set(
      (props.selectedPlatforms ?? [])
        .map((p) => p.trim())
        .filter((p) => p !== '' && p !== 'composite'),
    ),
  )
  return unique.length === 1 ? (unique[0] as GroupPlatform) : undefined
})

const hasAnyFieldSelected = computed(
  () =>
    form.applyRateMultiplier ||
    form.applyConcurrency ||
    form.applyPriority ||
    form.applySchedulable ||
    form.applyProbeEnabled ||
    form.applyRateSyncEnabled ||
    form.applyProbeIntervals ||
    form.applyGroupIds ||
    form.applyProxy,
)

const billingProbeConflictError = computed<string>(() => {
  if (form.applyRateSyncEnabled && form.rate_sync_enabled) {
    if (form.applyProbeEnabled && !form.probe_enabled) {
      return t('subsiteAdmin.selfOperated.accounts.batchEditRateSyncRequiresProbe')
    }
    if (form.applyRateMultiplier) {
      return t('subsiteAdmin.selfOperated.accounts.batchEditRateSyncConflict')
    }
  }
  return ''
})

const parsedRateMultiplier = computed<number | null>(() => {
  const raw = String(form.rate_multiplier ?? '').trim()
  if (raw === '') return null
  const val = Number(raw)
  return Number.isFinite(val) ? val : null
})

const rateMultiplierError = computed<string>(() => {
  if (!form.applyRateMultiplier) return ''
  const val = parsedRateMultiplier.value
  if (val === null || val < 0.0001 || val > 999999) {
    return t('subsiteAdmin.selfOperated.accounts.batchEditInvalidInput')
  }
  return ''
})

const parseBatchProbeInterval = (raw: string | number | null | undefined): 'empty' | 'invalid' | number => {
  const s = String(raw ?? '').trim()
  if (s === '') return 'empty'
  const n = Number(s)
  if (!Number.isFinite(n) || !Number.isInteger(n) || (n !== 0 && (n < 5 || n > 1440))) {
    return 'invalid'
  }
  return n
}

const probeIntervalError = computed<string>(() => {
  if (!form.applyProbeIntervals) return ''
  const r = parseBatchProbeInterval(form.probe_interval_minutes)
  const b = parseBatchProbeInterval(form.probe_balance_interval_minutes)
  if (r === 'invalid' || b === 'invalid' || (r === 'empty' && b === 'empty')) {
    return t('admin.accounts.upstreamBilling.bulkIntervalInvalid')
  }
  return ''
})

async function handleSubmit() {
  if (
    props.readOnly ||
    submitting.value ||
    props.accountIds.length === 0 ||
    !hasAnyFieldSelected.value ||
    Boolean(billingProbeConflictError.value) ||
    Boolean(probeIntervalError.value)
  ) {
    return
  }

  const updates: BatchSelfOperatedAccountUpdates = {}
  if (form.applyRateMultiplier) {
    const rate = parsedRateMultiplier.value
    if (rate === null || rate < 0.0001 || rate > 999999) {
      appStore.showError(t('subsiteAdmin.selfOperated.accounts.batchEditInvalidInput'))
      return
    }
    updates.rate_multiplier = rate
  }
  if (form.applyConcurrency) {
    const concurrency = Number(form.concurrency)
    if (!Number.isInteger(concurrency) || concurrency < 1) {
      appStore.showError(t('subsiteAdmin.selfOperated.accounts.batchEditInvalidInput'))
      return
    }
    updates.concurrency = concurrency
  }
  if (form.applyPriority) {
    const priority = Number(form.priority)
    if (!Number.isInteger(priority)) {
      appStore.showError(t('subsiteAdmin.selfOperated.accounts.batchEditInvalidInput'))
      return
    }
    updates.priority = priority
  }
  if (form.applySchedulable) {
    updates.schedulable = Boolean(form.schedulable)
  }
  if (form.applyProbeEnabled) {
    updates.probe_enabled = Boolean(form.probe_enabled)
  }
  if (form.applyRateSyncEnabled) {
    updates.rate_sync_enabled = Boolean(form.rate_sync_enabled)
  }
  if (form.applyProbeIntervals) {
    const r = parseBatchProbeInterval(form.probe_interval_minutes)
    const b = parseBatchProbeInterval(form.probe_balance_interval_minutes)
    if (typeof r === 'number') updates.probe_interval_minutes = r
    if (typeof b === 'number') updates.probe_balance_interval_minutes = b
  }
  if (form.applyGroupIds) {
    updates.group_ids = Array.from(
      new Set(form.group_ids.map(Number).filter((id) => Number.isInteger(id) && id > 0)),
    )
  }
  if (form.applyProxy) {
    if (form.proxy_id === null) {
      updates.proxy_id = null
      updates.clear_proxy = true
    } else {
      updates.proxy_id = form.proxy_id
    }
  }

  const CHUNK_SIZE = 100
  const targetIds = [...props.accountIds]
  const aggregated: SubsiteBatchResult = {
    total: 0,
    success_count: 0,
    failed_count: 0,
    success_ids: [],
    failed_ids: [],
    results: [],
  }
  submitting.value = true
  try {
    for (let offset = 0; offset < targetIds.length; offset += CHUNK_SIZE) {
      const chunk = targetIds.slice(offset, offset + CHUNK_SIZE)
      const result = await subsiteAdminAPI.batchSelfOperatedAccounts({
        ids: chunk,
        action: 'batch_update',
        updates,
      })
      aggregated.total += result.total ?? chunk.length
      aggregated.success_count += result.success_count ?? 0
      aggregated.failed_count += result.failed_count ?? 0
      if (Array.isArray(result.success_ids)) aggregated.success_ids.push(...result.success_ids)
      if (Array.isArray(result.failed_ids)) aggregated.failed_ids.push(...result.failed_ids)
      if (result.results?.length) {
        aggregated.results!.push(...result.results)
      }
    }
    notifySubsiteBatchResult(aggregated, appStore, t)
    emit('updated', aggregated)
    emit('close')
  } catch (error) {
    if (aggregated.success_ids.length > 0) {
      emit('updated', aggregated)
    }
    if (isStepUpCancelled(error)) return
    appStore.showError(extractSubsiteErrorMessage(error, t('common.unknownError'), t))
  } finally {
    submitting.value = false
  }
}
</script>
