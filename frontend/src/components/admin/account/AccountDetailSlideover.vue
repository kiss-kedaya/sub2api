<template>
  <!-- Account detail: the full usage windows, today's stats, the upstream rate and the
       schedule live here, so the list keeps only its key columns. -->
  <USlideover
    :open="open && !!account"
    :title="account?.name ?? ''"
    :description="account ? `${account.platform} · ${account.type} · #${account.id}` : ''"
    :ui="{ content: 'max-w-xl', header: 'pe-14 sm:pe-14', wrapper: 'min-w-0 flex-1' }"
    @update:open="onOpenChange"
  >
    <template #body>
      <UTabs
        v-if="account"
        :items="tabItems"
        default-value="overview"
        variant="link"
        class="w-full"
        :ui="{ list: 'mb-4' }"
        data-testid="account-detail-tabs"
      >
        <template #overview>
          <dl class="divide-y divide-default text-sm">
            <div class="detail-row">
              <dt>{{ t('admin.accounts.columns.status') }}</dt>
              <dd><AccountStatusIndicator :account="account" @show-temp-unsched="emit('show-temp-unsched', $event)" /></dd>
            </div>
            <div class="detail-row">
              <dt>{{ t('admin.accounts.columns.platformType') }}</dt>
              <dd><PlatformTypeBadge :platform="account.platform" :type="account.type" /></dd>
            </div>
            <div class="detail-row">
              <dt>{{ t('admin.accounts.columns.capacity') }}</dt>
              <dd><AccountCapacityCell :account="account" /></dd>
            </div>
            <div class="detail-row">
              <dt>{{ t('admin.accounts.columns.groups') }}</dt>
              <dd><AccountGroupsCell :groups="groups" :max-display="12" /></dd>
            </div>
            <div v-if="caps.allowProxyColumn" class="detail-row">
              <dt>{{ t('admin.accounts.columns.proxy') }}</dt>
              <dd>
                <span v-if="account.proxy" class="text-default">{{ account.proxy.name }}<span v-if="account.proxy.country_code" class="text-muted"> ({{ account.proxy.country_code }})</span></span>
                <span v-else class="text-dimmed">-</span>
              </dd>
            </div>
            <div class="detail-row">
              <dt>{{ t('admin.accounts.columns.priority') }}</dt>
              <dd class="tabular-nums">{{ account.priority }}</dd>
            </div>
            <div class="detail-row">
              <dt>{{ t('admin.accounts.columns.billingRateMultiplier') }}</dt>
              <dd class="font-mono tabular-nums">{{ formatMultiplier(account.rate_multiplier ?? 1) }}x</dd>
            </div>
            <div class="detail-row">
              <dt>{{ t('admin.accounts.columns.lastUsed') }}</dt>
              <dd class="text-muted">{{ formatRelativeTime(account.last_used_at) }}</dd>
            </div>
            <div class="detail-row">
              <dt>{{ t('admin.accounts.columns.createdAt') }}</dt>
              <dd class="tabular-nums text-muted">{{ formatDateTime(account.created_at) }}</dd>
            </div>
            <div class="detail-row">
              <dt>{{ t('admin.accounts.columns.notes') }}</dt>
              <dd class="whitespace-pre-wrap wrap-break-word">{{ account.notes || '-' }}</dd>
            </div>
          </dl>
        </template>

        <template #usage>
          <div class="space-y-5">
            <template v-if="caps.allowDetailUsageWindows">
              <section class="space-y-2">
                <h4 class="text-xs font-medium text-muted">{{ t('admin.accounts.columns.usageWindows') }}</h4>
                <AccountUsageCell :account="account" :manual-refresh-token="usageRefreshKey" @account-updated="emit('account-updated', $event)" />
              </section>
              <USeparator v-if="caps.allowTodayStatsColumn || account.type === 'apikey'" />
            </template>
            <template v-if="caps.allowTodayStatsColumn">
              <section class="space-y-2">
                <h4 class="text-xs font-medium text-muted">
                  {{ t('admin.accounts.cacheRate.sectionTitle', { window: cacheWindowMinutes === 60 ? '1h' : `${cacheWindowMinutes}m` }) }}
                </h4>
                <AccountCacheRateCell
                  :stats="cacheStats"
                  :window-minutes="cacheWindowMinutes"
                  :group-label="cacheGroupLabel"
                  compact
                />
              </section>
              <USeparator />
              <section class="space-y-2">
                <h4 class="text-xs font-medium text-muted">{{ t('admin.accounts.columns.todayStats') }}</h4>
                <AccountTodayStatsCell :stats="todayStats" />
              </section>
              <USeparator v-if="account.type === 'apikey'" />
            </template>
            <template v-if="account.type === 'apikey'">
              <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <section class="detail-metric-card space-y-2 rounded-xl border border-default bg-elevated/35 p-3">
                  <div class="flex items-center justify-between gap-2">
                    <h4 class="text-xs font-medium text-muted">{{ t('admin.accounts.columns.upstreamBillingRate') }}</h4>
                    <span class="font-mono text-[11px] tabular-nums text-dimmed">
                      {{ t('admin.accounts.upstreamBilling.compareConfigured') }} {{ formatMultiplier(account.rate_multiplier ?? 1) }}x
                    </span>
                  </div>
                  <UpstreamBillingRateCell
                    :account="account"
                    :now="now"
                    :probing="probingUpstreamBilling"
                    :global-probe-enabled="globalProbeEnabled"
                    :read-only="readOnly"
                    :can-edit-account="!readOnly"
                    @probe="emit('probe-upstream-billing', account)"
                    @edit-account="emit('edit', account)"
                  />
                </section>
                <section class="detail-metric-card space-y-2 rounded-xl border border-default bg-elevated/35 p-3" data-testid="account-detail-upstream-balance">
                  <div class="flex items-center justify-between gap-2">
                    <h4 class="text-xs font-medium text-muted">{{ t('admin.accounts.columns.upstreamBalance') }}</h4>
                    <UpstreamKindBadge v-if="upstreamKindOf(account)" :kind="upstreamKindOf(account)!" />
                  </div>
                  <UpstreamBalanceCell
                    :account="account"
                    :now="now"
                    :probing="probingUpstreamBilling"
                    align="start"
                    :read-only="readOnly"
                    :white-label="mode === 'subsite'"
                    @probe="emit('probe-upstream-billing', account)"
                  />
                </section>
              </div>
              <section class="space-y-1.5" data-testid="account-detail-upstream-balance-alert">
                <h4 class="text-xs font-medium text-muted">{{ t('admin.accounts.upstreamBalanceAlert.detailTitle') }}</h4>
                <div class="flex flex-wrap items-center gap-2 text-xs">
                  <UBadge
                    v-if="balanceAlertInfo.alerting"
                    color="warning"
                    variant="subtle"
                    size="sm"
                    icon="i-lucide-triangle-alert"
                    data-testid="account-detail-upstream-balance-alert-alerting"
                  >
                    {{ t('admin.accounts.upstreamBalanceAlert.statusAlerting') }}
                  </UBadge>
                  <UBadge
                    :color="balanceAlertInfo.enabled ? 'primary' : 'neutral'"
                    variant="subtle"
                    size="sm"
                    data-testid="account-detail-upstream-balance-alert-status"
                  >
                    {{
                      balanceAlertInfo.enabled
                        ? t('admin.accounts.upstreamBalanceAlert.statusArmed', {
                            threshold: balanceAlertInfo.thresholdText,
                            cooldown: balanceAlertInfo.cooldownText
                          })
                        : t('admin.accounts.upstreamBalanceAlert.statusDisabled')
                    }}
                  </UBadge>
                  <span v-if="balanceAlertInfo.state?.last_notified_at" class="text-muted">
                    {{ t('admin.accounts.upstreamBalanceAlert.lastNotified', { time: formatDateTime(balanceAlertInfo.state.last_notified_at) }) }}
                  </span>
                  <span v-if="balanceAlertInfo.state?.last_recovered_at" class="text-muted">
                    {{ t('admin.accounts.upstreamBalanceAlert.lastRecovered', { time: formatDateTime(balanceAlertInfo.state.last_recovered_at) }) }}
                  </span>
                  <UBadge
                    v-if="balanceAlertInfo.state?.last_error"
                    color="error"
                    variant="subtle"
                    size="sm"
                    :title="balanceAlertInfo.state.last_error"
                  >
                    {{ t('admin.accounts.upstreamBalanceAlert.lastErrorTitle') }}
                  </UBadge>
                </div>
              </section>
              <template v-if="caps.allowDetailModelAutoSync">
                <USeparator />
                <section class="space-y-1.5" data-testid="account-detail-model-auto-sync">
                  <h4 class="text-xs font-medium text-muted">{{ t('admin.accounts.modelAutoSync.statusTitle') }}</h4>
                  <div class="flex flex-wrap items-center gap-2 text-xs">
                    <UBadge :color="modelAutoSyncInfo.enabled ? 'success' : 'neutral'" variant="subtle" size="sm">
                      {{
                        modelAutoSyncInfo.enabled
                          ? modelAutoSyncInfo.intervalHours !== null
                            ? t('admin.accounts.modelAutoSync.statusEnabled', { hours: modelAutoSyncInfo.intervalHours })
                            : t('admin.accounts.modelAutoSync.statusEnabledDefault')
                          : t('admin.accounts.modelAutoSync.statusDisabled')
                      }}
                    </UBadge>
                    <span v-if="modelAutoSyncInfo.state?.last_success_at" class="text-muted">
                      {{
                        t('admin.accounts.modelAutoSync.lastSuccess', {
                          time: formatDateTime(modelAutoSyncInfo.state.last_success_at),
                          count: modelAutoSyncInfo.state.last_applied_models ?? 0
                        })
                      }}
                    </span>
                    <UBadge v-if="modelAutoSyncInfo.state?.last_error" color="error" variant="subtle" size="sm" :title="modelAutoSyncInfo.state.last_error">
                      {{ t('admin.accounts.modelAutoSync.lastErrorBadge', { count: modelAutoSyncInfo.state.consecutive_failures ?? 1 }) }}
                    </UBadge>
                  </div>
                </section>
              </template>
            </template>
          </div>
        </template>

        <template #schedule>
          <div class="space-y-5">
            <section class="space-y-2">
              <h4 class="text-xs font-medium text-muted">{{ t('admin.accounts.columns.schedulable') }}</h4>
              <div class="flex flex-wrap items-center gap-2">
                <UBadge :color="account.schedulable ? 'success' : 'neutral'" variant="subtle">
                  {{ account.schedulable ? t('admin.accounts.schedulableEnabled') : t('admin.accounts.schedulableDisabled') }}
                </UBadge>
                <UBadge
                  v-if="rateGuardPause"
                  color="error"
                  variant="subtle"
                  icon="i-lucide-shield-alert"
                  data-testid="account-detail-rate-guard-pause"
                  :title="rateGuardPauseHint"
                >
                  {{ t('admin.accounts.schedulableRateGuardPause') }}
                </UBadge>
                <SchedulableTimerControl
                  v-if="showTimer && caps.allowSchedulableTimer"
                  :account-id="account.id"
                  :refresh-key="timerRefreshKey"
                  :batch-mode="timerSummary !== undefined"
                  :summary="timerSummary ?? null"
                  @executed="emit('timer-executed')"
                  @summary-updated="emit('timer-summary-updated', account.id, $event)"
                />
              </div>
            </section>
            <USeparator />
            <div class="flex flex-wrap gap-2">
              <UButton color="neutral" variant="outline" icon="i-lucide-play" :disabled="readOnly" :label="t('admin.accounts.testConnection')" @click="emit('test', account)" />
              <UButton v-if="caps.allowViewModels" color="neutral" variant="outline" icon="i-lucide-cpu" :label="t('admin.accounts.viewModels')" @click="emit('view-models', account)" />
              <UButton v-if="caps.allowSchedule && (mode !== 'subsite' || (account.type === 'apikey' && account.parent_account_id == null))" color="neutral" variant="outline" icon="i-lucide-calendar-clock" :label="t(mode === 'subsite' ? 'subsiteAdmin.selfOperated.scheduledTests.schedule' : 'admin.scheduledTests.schedule')" @click="emit('schedule', account)" />
            </div>
          </div>
        </template>
      </UTabs>
    </template>

    <template #footer>
      <div v-if="account" class="flex w-full justify-end gap-2">
        <UButton v-if="caps.allowStats" color="neutral" variant="outline" icon="i-lucide-chart-column" :label="t('admin.accounts.viewStats')" @click="emit('stats', account)" />
        <UButton v-if="!readOnly" icon="i-lucide-pencil" :label="t('common.edit')" @click="emit('edit', account)" />
      </div>
    </template>
  </USlideover>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { Account, AccountCacheStats, AccountCacheWindowMinutes, AdminGroup, WindowStats } from '@/types'
import AccountStatusIndicator from '@/components/account/AccountStatusIndicator.vue'
import AccountCapacityCell from '@/components/account/AccountCapacityCell.vue'
import AccountGroupsCell from '@/components/account/AccountGroupsCell.vue'
import AccountUsageCell from '@/components/account/AccountUsageCell.vue'
import AccountTodayStatsCell from '@/components/account/AccountTodayStatsCell.vue'
import AccountCacheRateCell from '@/components/account/AccountCacheRateCell.vue'
import UpstreamBillingRateCell from '@/components/account/UpstreamBillingRateCell.vue'
import UpstreamBalanceCell from '@/components/account/UpstreamBalanceCell.vue'
import UpstreamKindBadge from '@/components/account/UpstreamKindBadge.vue'
import { upstreamKindOf } from '@/components/account/upstreamBalance'
import SchedulableTimerControl from '@/components/account/SchedulableTimerControl.vue'
import type { TimerSummary } from '@/api/admin/schedulableTimers'
import PlatformTypeBadge from '@/components/common/PlatformTypeBadge.vue'
import { formatDateTime, formatRelativeTime } from '@/utils/format'
import { formatMultiplier } from '@/utils/formatters'
import {
  resolveAccountTableCapabilities,
  type AccountMode,
  type AccountTableCapabilities,
} from './accountCapabilities'

const props = withDefaults(defineProps<{
  open: boolean
  account: Account | null
  groups?: (AdminGroup | Pick<AdminGroup, 'id' | 'name' | 'platform' | 'subscription_type' | 'rate_multiplier'>)[]
  todayStats?: WindowStats | null
  cacheStats?: AccountCacheStats | null
  cacheWindowMinutes?: AccountCacheWindowMinutes
  cacheGroupLabel?: string | null
  showTimer?: boolean
  timerRefreshKey?: number
  timerSummary?: TimerSummary | null
  usageRefreshKey?: number
  globalProbeEnabled?: boolean
  probingUpstreamBilling?: boolean
  now?: number
  mode?: AccountMode
  capabilities?: Partial<AccountTableCapabilities>
  readOnly?: boolean
}>(), {
  groups: () => [],
  todayStats: null,
  cacheStats: null,
  cacheWindowMinutes: 5,
  cacheGroupLabel: null,
  showTimer: false,
  timerRefreshKey: 0,
  usageRefreshKey: 0,
  globalProbeEnabled: true,
  probingUpstreamBilling: false,
  now: () => Date.now(),
  mode: 'admin',
  readOnly: false,
})

const caps = computed(() => resolveAccountTableCapabilities(props.capabilities, props.mode))

const rateGuardPause = computed(() => {
  if (!props.account || props.account.schedulable) return null
  const raw = props.account.extra?.upstream_rate_guard_pause
  return raw && typeof raw === 'object' && !Array.isArray(raw) ? raw : null
})

const rateGuardPauseHint = computed(() => {
  const pause = rateGuardPause.value
  if (!pause) return ''
  const rate = formatMultiplier(pause.upstream_rate ?? 0)
  const threshold = formatMultiplier(pause.threshold ?? 0)
  if (pause.reason === 'exceeded_selling_price') {
    return t('admin.accounts.schedulableRateGuardPauseHintSelling', {
      rate,
      threshold,
      group: pause.group_name || `#${pause.group_id ?? ''}`
    })
  }
  return t('admin.accounts.schedulableRateGuardPauseHintCustom', { rate, threshold })
})

const modelAutoSyncInfo = computed(() => {
  const cfg = props.account?.extra?.model_whitelist_auto_sync
  const state = props.account?.extra?.model_whitelist_auto_sync_state ?? null
  return {
    enabled: cfg ? cfg.enabled !== false : true,
    intervalHours: typeof cfg?.interval_hours === 'number' && cfg.interval_hours > 0 ? cfg.interval_hours : null,
    state
  }
})

const balanceAlertInfo = computed(() => {
  const cfg = props.account?.extra?.upstream_balance_alert
  const state = props.account?.extra?.upstream_balance_alert_state ?? null
  const enabled = cfg?.enabled === true
  const probeUnit = typeof props.account?.extra?.upstream_billing_probe?.balance?.data?.unit === 'string'
    ? props.account.extra.upstream_billing_probe.balance.data.unit.trim()
    : ''
  const rawUnit = state?.unit?.trim() || probeUnit || 'USD'
  const unit = rawUnit.toUpperCase()
  const rawThreshold = typeof cfg?.threshold === 'number' && Number.isFinite(cfg.threshold) ? cfg.threshold : 0
  const formattedThreshold = Number(rawThreshold.toFixed(4)).toString()
  const thresholdText = unit === 'USD' || unit === ''
    ? `$${formattedThreshold}`
    : unit === 'CNY' || unit === 'RMB'
      ? `¥${formattedThreshold}`
      : `${formattedThreshold} ${rawUnit}`
  const cooldownMinutes = typeof cfg?.cooldown_minutes === 'number' && Number.isFinite(cfg.cooldown_minutes) && cfg.cooldown_minutes >= 5
    ? Math.round(cfg.cooldown_minutes)
    : 60
  const cooldownText = cooldownMinutes >= 1440 && cooldownMinutes % 1440 === 0
    ? t('admin.accounts.upstreamBalanceAlert.cooldownDays', { count: cooldownMinutes / 1440 })
    : cooldownMinutes >= 60 && cooldownMinutes % 60 === 0
      ? t('admin.accounts.upstreamBalanceAlert.cooldownHours', { count: cooldownMinutes / 60 })
      : t('admin.accounts.upstreamBalanceAlert.cooldownMinutes', { count: cooldownMinutes })
  return {
    enabled,
    alerting: state?.alerting === true,
    thresholdText,
    cooldownText,
    state
  }
})

const emit = defineEmits<{
  close: []
  edit: [account: Account]
  test: [account: Account]
  'view-models': [account: Account]
  stats: [account: Account]
  schedule: [account: Account]
  'timer-executed': []
  'timer-summary-updated': [accountId: number, summary: TimerSummary]
  'show-temp-unsched': [account: Account]
  'account-updated': [account: Account]
  'probe-upstream-billing': [account: Account]
}>()

const { t } = useI18n()
const onOpenChange = (value: boolean) => { if (!value) emit('close') }

const tabItems = computed(() => {
  const showUsageTab =
    caps.value.allowDetailUsageWindows ||
    caps.value.allowTodayStatsColumn ||
    props.account?.type === 'apikey'
  const items: Array<{ label: string; slot: 'overview' | 'usage' | 'schedule'; value: 'overview' | 'usage' | 'schedule' }> = [
    { label: t('admin.accounts.accountDetail.overview'), slot: 'overview', value: 'overview' },
  ]
  if (showUsageTab) {
    items.push({ label: t('admin.accounts.accountDetail.usage'), slot: 'usage', value: 'usage' })
  }
  items.push({ label: t('admin.accounts.accountDetail.schedule'), slot: 'schedule', value: 'schedule' })
  return items
})
</script>

<style scoped>
.detail-row {
  display: grid;
  grid-template-columns: 7.5rem minmax(0, 1fr);
  align-items: start;
  gap: 12px;
  padding-block: 10px;
}

.detail-row dt {
  color: var(--ui-text-muted);
  font-size: 0.75rem;
  line-height: 1.25rem;
}

.detail-metric-card {
  corner-shape: inherit;
}
</style>
