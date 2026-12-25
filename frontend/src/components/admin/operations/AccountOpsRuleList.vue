<template>
  <section class="space-y-4" data-testid="account-ops-rules">
    <div class="flex flex-wrap items-end justify-between gap-3">
      <div class="flex items-center gap-1.5">
        <h3 class="text-base font-semibold text-highlighted">{{ t('accountOps.accountRules') }}</h3>
        <HelpTooltip :content="t('accountOps.rulesOnceSummary')" />
      </div>
      <div class="rule-filters grid w-full grid-cols-2 gap-2 sm:flex sm:w-auto sm:flex-wrap sm:items-center sm:gap-1.5">
        <UInput v-model="search" icon="i-kubai-search" class="col-span-2 w-full sm:w-56" :placeholder="t('accountOps.search')" :aria-label="t('accountOps.search')" />
        <USelect v-model="type" :items="typeItems" class="min-w-0 sm:min-w-36" :aria-label="t('accountOps.accountType')" />
        <USelect v-model="state" :items="stateItems" class="min-w-0 sm:min-w-32" :aria-label="t('accountOps.ruleState')" />
      </div>
    </div>

    <slot name="global-settings" />

    <!-- Quick filter chips strip (mobile horizontal scroll with dynamic edge fade mask, >=44px touch targets on narrow screens) -->
    <div
      ref="quickFilterStripRef"
      v-bind="quickFilterFadeAttrs"
      :style="quickFilterFadeMaskStyle"
      class="quick-filter-strip flex items-center gap-1.5 overflow-x-auto pb-1"
      role="tablist"
      :aria-label="t('accountOps.ruleState')"
    >
      <button
        v-for="chip in quickFilterChips"
        :key="chip.value"
        type="button"
        role="tab"
        :aria-selected="quickFilter === chip.value"
        :data-testid="`quick-filter-${chip.value}`"
        class="inline-flex shrink-0 items-center gap-1.5 whitespace-nowrap rounded-full border px-3 py-1.5 text-xs font-medium transition-colors max-sm:min-h-11"
        :class="quickFilter === chip.value
          ? chip.activeClass
          : 'border-default bg-default text-muted hover:border-accented hover:text-highlighted'"
        @click="quickFilter = chip.value"
      >
        <span v-if="chip.dotClass" class="size-1.5 rounded-full" :class="chip.dotClass" aria-hidden="true" />
        <span>{{ chip.label }}</span>
        <span class="rounded-full bg-elevated px-1.5 py-0.5 text-[11px] tabular-nums leading-none text-muted">{{ chip.count }}</span>
      </button>
    </div>

    <div class="flex flex-wrap items-center justify-between gap-3" :class="{ 'max-sm:hidden': !filtered.length && !selectedGroups.length }">
      <p class="text-sm text-muted" aria-live="polite">
        {{ t('accountOps.selectedGroups', { count: selectedGroups.length }) }}
        <span v-if="selectedTypes.length" class="ml-2 text-xs">{{ selectedTypes.join(' / ') }}</span>
        <span class="text-xs max-sm:mt-1 max-sm:block sm:ml-2 sm:text-dimmed">{{ t('accountOps.batchSelectionHint') }}</span>
      </p>
      <div class="flex flex-wrap items-center gap-1.5 sm:shrink-0">
        <UButton v-if="selectedGroups.length" color="neutral" variant="ghost" :disabled="busy" :label="t('accountOps.clearSelection')" @click="clearSelection" />
        <UButton color="neutral" variant="outline" icon="i-kubai-list-checks" data-testid="batch-edit-rules" :disabled="selectionUnavailable || !selectedGroups.length || !selectedAccounts.length" @click="editBatch">
          {{ t('accountOps.batchEditRules') }}
          <template v-if="selectedGroups.length" #trailing>
            <UBadge color="neutral" variant="subtle" size="sm" class="tabular-nums">{{ selectedGroups.length }}</UBadge>
          </template>
        </UButton>
      </div>
    </div>

    <!-- Rule rows: desktop grid table / mobile stacked cards with ETA & burn bar promoted to top -->
    <div class="overflow-x-auto" :class="{ 'max-sm:hidden': !filtered.length }">
      <div class="text-sm sm:min-w-[980px]">
        <div class="rule-grid rule-grid-header rounded-lg border border-default bg-elevated px-1 py-2 text-xs font-medium text-muted">
          <div class="flex items-center pl-3">
            <UCheckbox
              data-testid="select-visible-groups"
              :aria-label="t('accountOps.selectVisibleGroups')"
              :model-value="allVisibleSelected ? true : selectedGroups.length > 0 ? 'indeterminate' : false"
              :disabled="selectionUnavailable || !filtered.length"
              @update:model-value="selectVisible($event === true)"
            />
          </div>
          <div class="px-3"><span class="sm:hidden">{{ t('accountOps.selectVisibleGroups') }}</span><span class="max-sm:hidden">{{ t('accountOps.accountGroup') }}</span></div>
          <div class="px-3">{{ t('accountOps.currentValue') }}</div>
          <div class="px-3">{{ t('accountOps.etaColHeader') }}</div>
          <div class="px-3">{{ t('accountOps.ruleSummary') }}</div>
          <div class="px-3 text-right">{{ t('common.actions') }}</div>
        </div>
        <div
          v-for="row in filtered"
          :key="row.group.id"
          class="rule-grid rule-grid-row border-b border-default px-1 py-3 transition-colors hover:bg-elevated/35 last:border-b-0"
          :data-testid="`rule-row-${row.group.id}`"
        >
          <div class="flex items-start pl-3 pt-0.5">
            <UCheckbox
              :data-testid="`select-group-${row.group.id}`"
              :aria-label="t('accountOps.selectGroup', { name: row.group.name })"
              :model-value="selectedIds.has(row.group.id)"
              :disabled="selectionUnavailable"
              @update:model-value="selectGroup(row.group.id, $event === true)"
            />
          </div>
          <div class="min-w-0 px-3">
            <div class="flex flex-wrap items-center gap-1.5">
              <p class="font-medium text-highlighted">{{ row.group.name }}</p>
              <UBadge v-if="row.hasDualAlert" color="warning" variant="subtle" size="xs" :title="t('accountOps.dualAlertHint')" data-testid="dual-alert-badge">
                {{ t('accountOps.dualAlertBadge') }}
              </UBadge>
              <UBadge v-if="row.confidenceLabel" color="neutral" variant="outline" size="xs" class="font-normal">
                {{ row.confidenceLabel }}
              </UBadge>
            </div>
            <p class="mt-1 text-xs text-muted">{{ row.group.site || row.group.provider || '—' }} · {{ t('accountOps.groupMemberCount', { count: row.accounts.length }) }}</p>
            <p class="mt-1 max-w-72 text-xs text-muted max-sm:line-clamp-2 sm:truncate" :title="row.memberNames">{{ row.memberNames || t('accountOps.noAccountGroups') }}</p>
            <p v-if="row.hasDualAlert" class="mt-1 text-xs text-warning">{{ t('accountOps.dualAlertHint') }}</p>
          </div>
          <div class="min-w-0 px-3">
            <p class="mb-1 text-xs font-medium text-muted sm:hidden">{{ t('accountOps.currentValue') }}</p>
            <p v-if="row.balanceValue" class="break-words font-mono text-xs tabular-nums text-highlighted">{{ row.balanceValue }}</p>
            <!-- Relative burn bar vs threshold -->
            <div v-if="row.burnBarPercent !== null" class="mt-1.5 h-1.5 w-full max-w-44 overflow-hidden rounded-full bg-elevated">
              <div
                class="h-full rounded-full transition-transform duration-300 origin-left"
                :class="row.burnBarColor"
                :style="{ transform: `scaleX(${Math.max(0.03, Math.min(1, row.burnBarPercent / 100))})` }"
              />
            </div>
            <p v-if="row.balanceNote" class="mt-1 text-xs text-warning">{{ row.balanceNote }}</p>
            <p v-if="row.quotaValue" class="mt-1 break-words font-mono text-xs tabular-nums text-default">{{ row.quotaValue }}</p>
            <div class="mt-1.5 flex flex-wrap items-center gap-1.5">
              <UBadge :color="row.state === 'warning' ? 'error' : row.state === 'normal' ? 'success' : 'neutral'" variant="subtle" size="sm">
                {{ t(`accountOps.ruleStates.${row.state}`) }}
              </UBadge>
              <span v-if="row.nextAlertLabel" class="text-[11px] tabular-nums text-muted">{{ row.nextAlertLabel }}</span>
            </div>
          </div>
          <div class="min-w-0 px-3">
            <p class="mb-1 text-xs font-medium text-muted sm:hidden">{{ t('accountOps.etaColHeader') }}</p>
            <template v-if="row.representative && row.representative.type === 'apikey'">
              <button
                v-if="row.etaChipLabel"
                type="button"
                class="inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1 text-xs font-medium tabular-nums transition-colors max-sm:min-h-9"
                :class="row.etaChipClass"
                :aria-expanded="popoverRowId === row.group.id"
                :data-testid="`eta-chip-${row.group.id}`"
                @click="toggleBreakdown(row, $event)"
              >
                <span v-if="row.etaCriticalPulse" class="relative flex size-2">
                  <span class="absolute inline-flex size-full animate-ping rounded-full bg-error opacity-65" />
                  <span class="relative inline-flex size-2 rounded-full bg-error" />
                </span>
                <span>{{ row.etaChipLabel }}</span>
                <UIcon name="i-kubai-chevron-down" class="size-3 opacity-70" aria-hidden="true" />
              </button>
              <p v-if="row.burnRateLabel" class="mt-1 font-mono text-xs tabular-nums text-muted">{{ row.burnRateLabel }}</p>
              <UBadge v-if="row.representative.lowest_tier_notified" color="error" variant="soft" size="xs" class="mt-1 tabular-nums">
                {{ t('accountOps.etaTierBadge', { tier: row.representative.lowest_tier_notified }) }}
              </UBadge>
            </template>
            <span v-else class="text-xs text-dimmed">{{ row.quotaWindow || '—' }}</span>
          </div>
          <div class="min-w-0 px-3">
            <p class="mb-1 text-xs font-medium text-muted sm:hidden">{{ t('accountOps.ruleSummary') }}</p>
            <template v-if="row.balanceRule || row.quotaRule">
              <p v-if="row.balanceRule" class="break-words text-xs tabular-nums text-default">≤ {{ row.balanceRule.threshold.toFixed(2) }} {{ row.balanceRule.unit }}</p>
              <p v-if="row.quotaRule" class="mt-1 text-xs tabular-nums text-default">≥ {{ row.quotaRule.threshold_percent }}%</p>
              <p class="mt-1 text-xs text-muted">{{ policy(row) }}</p>
            </template>
            <span v-else class="text-xs text-dimmed">{{ t('accountOps.ruleStates.unconfigured') }}</span>
          </div>
          <div class="px-3">
            <div class="flex items-center justify-end gap-2">
              <USwitch
                v-if="row.balanceRule || row.quotaRule"
                size="sm"
                :model-value="(row.balanceRule?.enabled ?? row.quotaRule?.enabled) === true"
                :disabled="busy"
                :aria-label="`${row.group.name} ${t('accountOps.ruleEnabled')}`"
                :title="t('accountOps.channelEnabled')"
                @update:model-value="emit('toggle', row.group, row.accounts, $event === true)"
              />
              <UButton color="neutral" variant="ghost" size="xs" icon="i-kubai-pencil" class="max-sm:min-h-10" :data-testid="`edit-rule-${row.group.id}`" :label="t('common.edit')" @click="() => editRow(row)" />
            </div>
          </div>
        </div>
      </div>
    </div>

    <p v-if="loading" role="status" class="p-8 text-center text-sm text-muted">{{ t('common.loading') }}</p>
    <p v-else-if="!filtered.length && !error" role="status" class="p-8 text-center text-sm text-muted max-sm:rounded-xl max-sm:border max-sm:border-dashed max-sm:border-default">
      <UIcon name="i-kubai-filter" class="mx-auto mb-2 block size-5 sm:hidden" aria-hidden="true" />
      {{ t('accountOps.noThresholdAccounts') }}
    </p>

    <!-- Teleport breakdown popover for burn-rate decomposition & EWMA calibration factor k -->
    <Teleport to="body">
      <div
        v-if="activeBreakdownRow"
        class="fixed inset-0 z-50"
        data-testid="eta-breakdown-backdrop"
        @click="closeBreakdown"
      >
        <div
          class="fixed z-50 w-72 max-w-[calc(100vw_-_1.5rem)] rounded-xl border border-default bg-default p-4 shadow-xl"
          :style="popoverStyle"
          role="dialog"
          aria-modal="true"
          :aria-label="t('accountOps.etaBreakdownTitle')"
          data-testid="eta-breakdown-popover"
          @click.stop
        >
          <div class="flex items-center justify-between gap-2 border-b border-default pb-2">
            <p class="truncate text-xs font-semibold text-highlighted">{{ activeBreakdownRow.group.name }} · {{ t('accountOps.etaBreakdownTitle') }}</p>
            <button ref="popoverCloseBtn" type="button" class="rounded p-0.5 text-muted hover:text-highlighted" :aria-label="t('common.cancel')" @click="closeBreakdown">
              <UIcon name="i-kubai-x" class="size-3.5" aria-hidden="true" />
            </button>
          </div>
          <dl class="mt-3 space-y-2 text-xs">
            <div class="flex justify-between gap-3">
              <dt class="text-muted">{{ t('accountOps.etaBreakdownEstimated') }}</dt>
              <dd class="font-mono tabular-nums text-highlighted">{{ formatAmount(activeBreakdownRow.representative?.estimated_balance ?? activeBreakdownRow.representative?.balance, activeBreakdownRow.representative?.unit) }}</dd>
            </div>
            <div class="flex justify-between gap-3">
              <dt class="text-muted">{{ t('accountOps.etaBreakdown5m') }}</dt>
              <dd class="font-mono tabular-nums text-default">{{ formatRate(activeBreakdownRow.representative?.burn_rate_5m, activeBreakdownRow.representative?.unit) }}</dd>
            </div>
            <div class="flex justify-between gap-3">
              <dt class="text-muted">{{ t('accountOps.etaBreakdown15m') }}</dt>
              <dd class="font-mono tabular-nums text-default">{{ formatRate(activeBreakdownRow.representative?.burn_rate_15m, activeBreakdownRow.representative?.unit) }}</dd>
            </div>
            <div class="flex justify-between gap-3">
              <dt class="text-muted">{{ t('accountOps.etaBreakdownProbe') }}</dt>
              <dd class="font-mono tabular-nums text-default">{{ formatRate(activeBreakdownRow.representative?.burn_rate_probe, activeBreakdownRow.representative?.unit) }}</dd>
            </div>
            <div class="flex justify-between gap-3">
              <dt class="text-muted">{{ t('accountOps.etaBreakdownFactor') }}</dt>
              <dd class="font-mono tabular-nums text-default">{{ activeBreakdownRow.representative?.eta_unit_factor != null ? `${activeBreakdownRow.representative.eta_unit_factor.toFixed(2)}×` : '—' }}</dd>
            </div>
            <div class="flex justify-between gap-3">
              <dt class="text-muted">{{ t('accountOps.etaBreakdownConfidence') }}</dt>
              <dd class="text-highlighted">{{ activeBreakdownRow.confidenceLabel || '—' }}</dd>
            </div>
          </dl>
        </div>
      </div>
    </Teleport>
  </section>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useScrollFadeMask } from '@/composables/useScrollFadeMask'
import { accountOpsMessages } from './accountOpsMessages'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import { accountOpsRuleLookup } from './accountOpsRuleLookup'
import type { AccountOpsConfig, AccountOpsGroup, AccountOpsThresholdAccount } from '@/api/admin/accountOps'

type QuickFilterKey = 'all' | 'eta_1h' | 'warning' | 'unknown' | 'unconfigured'

interface GroupRow {
  group: AccountOpsGroup
  accounts: AccountOpsThresholdAccount[]
  balanceAccounts: AccountOpsThresholdAccount[]
  quotaAccounts: AccountOpsThresholdAccount[]
  representative?: AccountOpsThresholdAccount
  balanceRule?: NonNullable<AccountOpsConfig['balance_thresholds']>[number]
  quotaRule?: NonNullable<AccountOpsConfig['quota_thresholds']>[number]
  balanceValue: string
  balanceNote: string
  quotaValue: string
  quotaWindow: string
  memberNames: string
  state: string
  burnBarPercent: number | null
  burnBarColor: string
  etaMinutes: number | null
  etaChipLabel: string
  etaChipClass: string
  etaCriticalPulse: boolean
  burnRateLabel: string
  confidenceLabel: string
  nextAlertLabel: string
  hasDualAlert: boolean
}

const props = withDefaults(defineProps<{
  accounts: AccountOpsThresholdAccount[]
  groups?: AccountOpsGroup[]
  config: AccountOpsConfig
  loading: boolean
  ready: boolean
  error: string
  busy?: boolean
  initialFilter?: QuickFilterKey
}>(), { groups: () => [], initialFilter: 'all' })
const emit = defineEmits<{
  (event: 'batch-edit', accounts: AccountOpsThresholdAccount[]): void
  (event: 'edit-group', group: AccountOpsGroup): void
  (event: 'toggle', group: AccountOpsGroup, accounts: AccountOpsThresholdAccount[], enabled: boolean): void
}>()
const { t } = useI18n({ useScope: 'local', messages: accountOpsMessages })

const search = ref('')
const type = ref('all')
const state = ref('all')
const quickFilter = ref<QuickFilterKey>(props.initialFilter ?? 'all')
const quickFilterStripRef = ref<HTMLElement | null>(null)
const {
  fadeAttrs: quickFilterFadeAttrs,
  fadeMaskStyle: quickFilterFadeMaskStyle,
  scrollActiveIntoView: scrollQuickFilterIntoView,
} = useScrollFadeMask(quickFilterStripRef)
watch(
  quickFilter,
  () => {
    void scrollQuickFilterIntoView('[role="tab"][aria-selected="true"]')
  },
  { immediate: true, flush: 'post' },
)
const selectedIds = ref(new Set<string>())
const popoverRowId = ref<string | null>(null)
const popoverPos = ref({ top: 120, left: 24 })
const popoverCloseBtn = ref<HTMLButtonElement | null>(null)
let popoverTriggerEl: HTMLElement | null = null
function closeBreakdown() {
  popoverRowId.value = null
  const trigger = popoverTriggerEl
  popoverTriggerEl = null
  if (trigger && typeof trigger.focus === 'function') trigger.focus()
}

// Single reactive 30s tick for live age/countdown strings.
const nowTick = ref(Date.now())
let tickTimer: ReturnType<typeof setInterval> | null = null
onMounted(() => {
  tickTimer = setInterval(() => {
    if (document.visibilityState === 'visible') nowTick.value = Date.now()
  }, 30_000)
  window.addEventListener('keydown', onEscape)
})
onBeforeUnmount(() => {
  if (tickTimer) clearInterval(tickTimer)
  window.removeEventListener('keydown', onEscape)
})
function onEscape(event: KeyboardEvent) {
  if (event.key === 'Escape' && popoverRowId.value) closeBreakdown()
}
watch(() => props.initialFilter, next => {
  if (next) quickFilter.value = next
})

const states = ['warning', 'normal', 'unknown', 'unconfigured', 'disabled']
const typeItems = computed(() => [
  { value: 'all', label: t('accountOps.allAccounts') },
  { value: 'apikey', label: 'API Key' },
  { value: 'oauth', label: 'OAuth' },
  { value: 'mixed', label: 'API Key + OAuth' }
])
const stateItems = computed(() => [{ value: 'all', label: t('accountOps.allStates') }, ...states.map(value => ({ value, label: t(`accountOps.ruleStates.${value}`) }))])
const accountByID = computed(() => new Map(props.accounts.map(account => [account.account_id, account])))
const findBalanceRule = computed(() => accountOpsRuleLookup(props.config.balance_thresholds))
const findQuotaRule = computed(() => accountOpsRuleLookup(props.config.quota_thresholds))
const groups = computed(() => {
  const result = props.groups.filter(group => group.mode === 'manual').map(group => ({ ...group, account_ids: Array.isArray(group.account_ids) ? [...group.account_ids] : [] }))
  const known = new Set(result.map(group => group.id))
  for (const account of props.accounts) {
    if (account.group_mode !== 'manual' || !account.group_id || known.has(account.group_id)) continue
    result.push({ id: account.group_id, name: account.group_name || account.group_id, default_name: account.group_name || account.group_id, provider: account.platform, site: account.platform, mode: 'manual', account_ids: [] })
    known.add(account.group_id)
  }
  return result
})

function formatAmount(value?: number | null, unit = 'USD'): string {
  if (value == null || !Number.isFinite(value)) return '—'
  if (unit.toUpperCase() === 'USD' || unit === '$') return `$${value.toFixed(2)}`
  return `${value.toFixed(2)} ${unit}`
}
function formatRate(value?: number | null, unit = 'USD'): string {
  if (value == null || !Number.isFinite(value) || value <= 0) return '—'
  return t('accountOps.etaBurnRatePerMin', { rate: unit.toUpperCase() === 'USD' ? `$${value.toFixed(2)}` : value.toFixed(2), unit: unit.toUpperCase() === 'USD' ? '' : unit }).replace(' /m', '/m')
}
function formatEtaLabel(minutes: number): string {
  if (minutes < 1) return t('accountOps.etaCriticalNow')
  if (minutes >= 120) return t('accountOps.etaHoursLeft', { hours: (minutes / 60).toFixed(1) })
  return t('accountOps.etaMinutesLeft', { minutes: Math.round(minutes) })
}

function metricState(account: AccountOpsThresholdAccount, rule: GroupRow['balanceRule'] | GroupRow['quotaRule'] | undefined): string {
  if (!rule) return 'unconfigured'
  if (!rule.enabled) return 'disabled'
  if ('unit' in rule) {
    if (account.balance_status !== 'ok' || account.balance == null || rule.unit !== account.unit) return 'unknown'
    return account.balance <= rule.threshold ? 'warning' : 'normal'
  }
  const selected = rule.window || 'any'
  const windows = account.usage_windows.filter(item => selected === 'any' || selected === '' || selected === item.window)
  const valid = windows.filter(item => item.status === 'ok' && item.used_percent != null && Number.isFinite(item.used_percent))
  if (!windows.length || valid.length !== windows.length) return 'unknown'
  return valid.some(item => item.used_percent! >= rule.threshold_percent) ? 'warning' : 'normal'
}
function metricValue(account: AccountOpsThresholdAccount, rule: GroupRow['balanceRule'] | GroupRow['quotaRule'] | undefined): string {
  if (!rule) return ''
  if ('unit' in rule) {
    const observed = account.balance_status === 'ok' && account.balance != null ? `${account.balance.toFixed(2)} ${account.unit}` : t(`accountOps.observations.${account.balance_status}`)
    if (account.upstream_kind !== 'newapi') return observed
    const key = account.key_unlimited || account.wallet_status === 'unlimited' ? t('accountOps.observations.unlimited') : account.key_balance != null ? `${account.key_balance.toFixed(2)} ${account.unit}` : t('accountOps.observations.unknown')
    const wallet = account.wallet_status === 'forbidden' ? t('accountOps.observations.forbidden') : observed
    return `${t('accountOps.keyQuota')}: ${key} · ${t('accountOps.accountBalance')}: ${wallet}`
  }
  const selected = rule.window || 'any'
  const current = account.usage_windows.find(item => (selected === 'any' || selected === '' || selected === item.window) && item.status === 'ok' && item.used_percent != null)
  return current ? `${current.used_percent!.toFixed(1)}%` : t('accountOps.observations.unknown')
}

function rowPriority(row: GroupRow): number {
  if (row.state === 'warning') return 0
  if (row.etaMinutes !== null && row.etaMinutes <= 60) return 1
  if (row.state === 'unknown') return 2
  if (row.state === 'normal') return 3
  if (row.state === 'unconfigured') return 4
  return 5
}

const rows = computed<GroupRow[]>(() => {
  const tick = nowTick.value
  const list = groups.value.map(group => {
    const accounts = group.account_ids.map(id => accountByID.value.get(id)).filter((account): account is AccountOpsThresholdAccount => !!account)
    const balanceAccounts = accounts.filter(account => account.type === 'apikey')
    const quotaAccounts = accounts.filter(account => account.type === 'oauth')
    const balanceRule = findBalanceRule.value(group.account_ids)
    const quotaRule = findQuotaRule.value(quotaAccounts)
    // Site-scoped manual groups may contain different wallets; only proven peers can substitute.
    const anchor = balanceRule ? accountByID.value.get(balanceRule.account_id) : balanceAccounts[0]
    const representative = balanceAccounts.find(account => (account === anchor || (!!anchor?.wallet_identity && account.wallet_identity === anchor.wallet_identity)) && account.balance_status === 'ok' && account.balance != null) ?? anchor
    const statesForGroup = [...(representative ? [metricState(representative, balanceRule)] : balanceRule ? ['unknown'] : []), ...quotaAccounts.map(account => metricState(account, quotaRule))]
    const partial = balanceAccounts.some(account => account.balance_status !== 'ok' || account.balance == null)
    let balanceNote = partial && representative?.balance_status === 'ok' ? t('accountOps.partialBalance') : ''
    if (representative?.balance_status === 'stale' && representative.received_at) {
      const minutes = Math.max(0, Math.floor((tick - Date.parse(representative.received_at)) / 60_000))
      if (Number.isFinite(minutes)) balanceNote = t('accountOps.balanceAge', { minutes })
    }
    const rowState = statesForGroup.includes('warning') ? 'warning' : statesForGroup.includes('unknown') ? 'unknown' : statesForGroup.length > 0 && statesForGroup.every(value => value === 'disabled') ? 'disabled' : statesForGroup.length > 0 && statesForGroup.every(value => value === 'unconfigured') ? 'unconfigured' : 'normal'

    const etaMinutes = representative?.eta_minutes != null && Number.isFinite(representative.eta_minutes) ? representative.eta_minutes : null
    const burnRateLabel = representative?.burn_rate_per_min != null && representative.burn_rate_per_min > 0
      ? formatRate(representative.burn_rate_per_min, representative.unit)
      : ''

    let etaChipLabel = ''
    let etaChipClass = 'border-default bg-elevated/60 text-muted hover:text-highlighted'
    let etaCriticalPulse = false
    if (representative?.eta_confidence === 'uncalibrated') {
      etaChipLabel = t('accountOps.etaUncalibrated')
    } else if (etaMinutes !== null) {
      etaChipLabel = formatEtaLabel(etaMinutes)
      if (etaMinutes <= 10) {
        etaChipClass = 'border-error/40 bg-error/10 text-error hover:bg-error/15'
        etaCriticalPulse = true
      } else if (etaMinutes <= 30) {
        etaChipClass = 'border-orange-500/40 bg-orange-500/10 text-orange-600 dark:text-orange-400 hover:bg-orange-500/15'
      } else if (etaMinutes <= 60) {
        etaChipClass = 'border-warning/40 bg-warning/10 text-warning hover:bg-warning/15'
      }
    } else if (representative?.eta_confidence === 'insufficient') {
      etaChipLabel = t('accountOps.etaInsufficient')
    } else if (representative?.eta_confidence === 'idle') {
      etaChipLabel = t('accountOps.etaIdle')
    }

    let burnBarPercent: number | null = null
    let burnBarColor = 'bg-success'
    if (balanceRule && representative?.balance_status === 'ok' && representative.balance != null) {
      const denom = Math.max(balanceRule.threshold * 2, representative.balance, 1)
      burnBarPercent = Math.max(0, Math.min(100, (representative.balance / denom) * 100))
      if (representative.balance <= balanceRule.threshold || (etaMinutes !== null && etaMinutes <= 10)) burnBarColor = 'bg-error'
      else if (etaMinutes !== null && etaMinutes <= 30) burnBarColor = 'bg-orange-500'
      else if (etaMinutes !== null && etaMinutes <= 60) burnBarColor = 'bg-warning'
      else burnBarColor = 'bg-primary'
    }

    const confidenceLabel = representative?.eta_confidence
      ? t(`accountOps.etaConfidenceLabels.${representative.eta_confidence}`)
      : ''

    let nextAlertLabel = ''
    if (representative?.next_alert_at) {
      const diffMin = Math.ceil((Date.parse(representative.next_alert_at) - tick) / 60_000)
      if (Number.isFinite(diffMin)) {
        nextAlertLabel = diffMin <= 0 ? t('accountOps.nextAlertReady') : t('accountOps.nextAlertIn', { minutes: diffMin })
      }
    }

    const hasDualAlert = !!balanceRule?.enabled && balanceAccounts.some(account => account.upstream_alert_enabled)

    return {
      group, accounts, balanceAccounts, quotaAccounts, representative, balanceRule, quotaRule,
      balanceValue: balanceRule && representative ? metricValue(representative, balanceRule) : representative?.balance_status === 'ok' && representative.balance != null ? formatAmount(representative.balance, representative.unit) : '',
      balanceNote,
      quotaValue: quotaRule && quotaAccounts[0] ? metricValue(quotaAccounts[0], quotaRule) : '',
      quotaWindow: quotaRule?.window && quotaRule.window !== 'any' ? quotaRule.window : '',
      memberNames: accounts.map(account => account.account_name).join('、'),
      state: rowState,
      burnBarPercent, burnBarColor,
      etaMinutes, etaChipLabel, etaChipClass, etaCriticalPulse,
      burnRateLabel, confidenceLabel, nextAlertLabel, hasDualAlert
    }
  })

  // Sort: below threshold -> shortest ETA -> unknown -> normal -> unconfigured -> disabled.
  return list.sort((a, b) => {
    const pa = rowPriority(a), pb = rowPriority(b)
    if (pa !== pb) return pa - pb
    if (a.etaMinutes !== null && b.etaMinutes !== null) {
      if (a.etaMinutes !== b.etaMinutes) return a.etaMinutes - b.etaMinutes
    } else if (a.etaMinutes !== null) {
      return -1
    } else if (b.etaMinutes !== null) {
      return 1
    }
    return a.group.name.localeCompare(b.group.name)
  })
})

const quickFilterChips = computed(() => [
  { value: 'all' as QuickFilterKey, label: t('accountOps.etaFilterAll'), count: rows.value.length, activeClass: 'border-primary bg-primary/10 text-primary', dotClass: '' },
  { value: 'eta_1h' as QuickFilterKey, label: t('accountOps.etaFilter1h'), count: rows.value.filter(r => r.etaMinutes !== null && r.etaMinutes <= 60).length, activeClass: 'border-error/40 bg-error/10 text-error', dotClass: 'bg-error' },
  { value: 'warning' as QuickFilterKey, label: t('accountOps.etaFilterLow'), count: rows.value.filter(r => r.state === 'warning').length, activeClass: 'border-warning/40 bg-warning/10 text-warning', dotClass: 'bg-warning' },
  { value: 'unknown' as QuickFilterKey, label: t('accountOps.etaFilterAbnormal'), count: rows.value.filter(r => r.state === 'unknown').length, activeClass: 'border-accented bg-elevated text-highlighted', dotClass: '' },
  { value: 'unconfigured' as QuickFilterKey, label: t('accountOps.etaFilterUnconfigured'), count: rows.value.filter(r => r.state === 'unconfigured').length, activeClass: 'border-accented bg-elevated text-highlighted', dotClass: '' },
])

const filtered = computed(() => {
  const needle = search.value.trim().toLowerCase()
  return rows.value.filter(row => {
    const hasType = type.value === 'all' || (type.value === 'apikey' && row.balanceAccounts.length > 0 && row.quotaAccounts.length === 0) || (type.value === 'oauth' && row.quotaAccounts.length > 0 && row.balanceAccounts.length === 0) || (type.value === 'mixed' && row.balanceAccounts.length > 0 && row.quotaAccounts.length > 0)
    const matches = !needle || `${row.group.name} ${row.group.id} ${row.group.site} ${row.memberNames}`.toLowerCase().includes(needle)
    const matchesQuick = quickFilter.value === 'all'
      || (quickFilter.value === 'eta_1h' && row.etaMinutes !== null && row.etaMinutes <= 60)
      || (quickFilter.value === 'warning' && row.state === 'warning')
      || (quickFilter.value === 'unknown' && row.state === 'unknown')
      || (quickFilter.value === 'unconfigured' && row.state === 'unconfigured')
    return hasType && (state.value === 'all' || row.state === state.value) && matchesQuick && matches
  })
})

const activeBreakdownRow = computed(() => popoverRowId.value ? rows.value.find(r => r.group.id === popoverRowId.value) ?? null : null)
const popoverStyle = computed(() => ({ top: `${popoverPos.value.top}px`, left: `${popoverPos.value.left}px` }))
function toggleBreakdown(row: GroupRow, event: MouseEvent) {
  if (popoverRowId.value === row.group.id) {
    closeBreakdown()
    return
  }
  const el = event.currentTarget as HTMLElement | null
  popoverTriggerEl = el
  const rect = el?.getBoundingClientRect()
  if (rect) {
    const vw = typeof window !== 'undefined' ? window.innerWidth : 1024
    const vh = typeof window !== 'undefined' ? window.innerHeight : 768
    const width = Math.min(288, vw - 24)
    popoverPos.value = {
      left: Math.max(12, Math.min(rect.left, vw - width - 12)),
      top: Math.max(12, Math.min(rect.bottom + 8, vh - 260))
    }
  }
  popoverRowId.value = row.group.id
  void nextTick(() => popoverCloseBtn.value?.focus())
}

const selectionUnavailable = computed(() => props.busy || props.loading || !props.ready || !!props.error)
const selectedGroups = computed(() => filtered.value.filter(row => selectedIds.value.has(row.group.id)))
const selectedAccounts = computed(() => {
  const unique = new Map<number, AccountOpsThresholdAccount>()
  for (const row of selectedGroups.value) for (const account of row.accounts) unique.set(account.account_id, account)
  return [...unique.values()]
})
const selectedTypes = computed(() => [...(selectedAccounts.value.some(account => account.type === 'apikey') ? ['API Key'] : []), ...(selectedAccounts.value.some(account => account.type === 'oauth') ? ['OAuth'] : [])])
const allVisibleSelected = computed(() => filtered.value.length > 0 && filtered.value.every(row => selectedIds.value.has(row.group.id)))
const policy = (row: GroupRow) => {
  const parts: string[] = []
  const rules = [row.balanceRule, row.quotaRule].filter(Boolean)
  const alert = rules.some(rule => rule?.notify_alert ?? true), recovery = rules.some(rule => rule?.notify_recovery ?? true)
  parts.push(t(alert ? (recovery ? 'accountOps.policyBoth' : 'accountOps.policyAlert') : (recovery ? 'accountOps.policyRecovery' : 'accountOps.policyRecord')))
  if (row.balanceRule) {
    const rep = row.balanceRule.repeat_minutes ?? 30
    parts.push(rep === 0 ? t('accountOps.policyRepeatOnce') : t('accountOps.policyRepeatEvery', { minutes: rep }))
    if (row.balanceRule.eta_enabled === false) {
      parts.push(t('accountOps.policyEtaDisabled'))
    } else {
      const tiers = row.balanceRule.eta_tiers?.length ? row.balanceRule.eta_tiers : (props.config.eta_tiers?.length ? props.config.eta_tiers : [60, 30, 20, 10, 5])
      parts.push(`${tiers.join('/')}m`)
    }
  }
  return parts.join(' · ')
}
function clearSelection() { selectedIds.value = new Set() }
watch([type, state, quickFilter], clearSelection, { flush: 'sync' })
watch(filtered, visible => { const visibleIDs = new Set(visible.map(row => row.group.id)); selectedIds.value = new Set([...selectedIds.value].filter(id => visibleIDs.has(id))) }, { flush: 'sync' })
function selectGroup(id: string, checked: boolean) { if (selectionUnavailable.value) return; const next = new Set(selectedIds.value); if (checked) next.add(id); else next.delete(id); selectedIds.value = next }
function selectVisible(checked: boolean) { if (selectionUnavailable.value) return; selectedIds.value = new Set(checked ? filtered.value.map(row => row.group.id) : []) }
function editRow(row: GroupRow) {
  if (selectionUnavailable.value) return
  if (row.accounts.length) emit('batch-edit', row.accounts)
  else emit('edit-group', row.group)
}
function editBatch() { if (!selectionUnavailable.value && selectedAccounts.value.length) emit('batch-edit', selectedAccounts.value) }
defineExpose({ clearSelection })
</script>

<style scoped>
/* One grid for the header row and every rule row, so the columns line up like a table. */
.rule-grid {
  display: grid;
  grid-template-columns: 2.75rem minmax(12rem, 1.45fr) minmax(9.5rem, 1fr) minmax(8.5rem, 0.9fr) minmax(10rem, 1.05fr) minmax(8.5rem, auto);
  align-items: start;
}
@media (max-width: 767px) {
  .quick-filter-strip {
    scrollbar-width: none;
  }
  .quick-filter-strip::-webkit-scrollbar {
    display: none;
  }
}
@media (max-width: 639px) {
  .rule-filters :deep([data-slot='base']) { min-height: 2.5rem; }
  .rule-filters :deep([data-slot='value']) { white-space: normal; text-align: start; font-size: 0.875rem; }
  .rule-grid-header { grid-template-columns: 2rem minmax(0, 1fr); align-items: center; }
  .rule-grid-header > :nth-child(n+3) { display: none; }
  .rule-grid-row {
    grid-template-columns: 2rem minmax(0, 1fr) minmax(0, 1fr);
    row-gap: 0.75rem;
    overflow-wrap: anywhere;
  }
  .rule-grid-row > :nth-child(2) { grid-column: 2 / -1; }
  .rule-grid-row > :nth-child(4) { grid-column: 2 / -1; order: -1; }
  .rule-grid-row > :is(:nth-child(3), :nth-child(5)) { grid-column: 2; }
  .rule-grid-row > :nth-child(n+3) { min-width: 0; padding-inline: 0.75rem 0; }
  .rule-grid-row > :last-child { align-self: center; }
  .rule-grid-row > :last-child > div { flex-wrap: wrap; }
}
</style>
