<template>
  <section
    class="space-y-3"
    data-testid="subsite-overview-self-operated"
    :aria-label="t('subsiteAdmin.overview.selfOperated.sectionTitle')"
  >
    <div class="flex flex-wrap items-center justify-between gap-2 px-0.5">
      <div class="flex min-w-0 items-center gap-1.5">
        <h2 class="text-base font-semibold text-highlighted">
          {{ t('subsiteAdmin.overview.selfOperated.sectionTitle') }}
        </h2>
        <HelpTooltip
          trigger="auto"
          side="bottom"
          :content="t('subsiteAdmin.overview.selfOperated.sectionSubtitle')"
          width-class="w-72"
        />
      </div>
      <div class="flex flex-wrap items-center gap-2">
        <UButton
          size="xs"
          color="neutral"
          variant="outline"
          icon="i-kubai-layers"
          :label="t('subsiteAdmin.overview.selfOperated.manageGroups')"
          data-testid="subsite-overview-manage-groups"
          @click="emit('manage-groups')"
        />
        <UButton
          size="xs"
          color="neutral"
          variant="outline"
          icon="i-kubai-server"
          :label="t('subsiteAdmin.overview.selfOperated.manageAllAccounts')"
          data-testid="subsite-overview-manage-accounts"
          @click="emit('inspect-accounts', {})"
        />
      </div>
    </div>

    <div class="grid grid-cols-1 gap-4 lg:grid-cols-12">
      <!-- #1237: Cached Upstream Balance Summary -->
      <div
        class="surface-card flex min-w-0 flex-col gap-3.5 p-4 sm:p-5 lg:col-span-5"
        data-testid="subsite-overview-upstream-balance"
      >
        <div class="flex flex-wrap items-center justify-between gap-2">
          <div class="flex min-w-0 items-center gap-1.5">
            <UIcon name="i-kubai-wallet" class="size-4 shrink-0 text-primary" aria-hidden="true" />
            <h3 class="text-sm font-semibold text-highlighted">
              {{ t('subsiteAdmin.overview.selfOperated.upstreamBalanceTitle') }}
            </h3>
            <HelpTooltip
              trigger="auto"
              side="bottom"
              :content="t('subsiteAdmin.overview.selfOperated.upstreamBalanceHint')"
              width-class="w-72"
            />
          </div>
          <UButton
            size="xs"
            color="primary"
            variant="soft"
            trailing-icon="i-kubai-arrow-right"
            :label="t('subsiteAdmin.overview.selfOperated.viewUpstreamBalanceAccounts')"
            data-testid="subsite-overview-jump-upstream-balance"
            @click="emit('inspect-accounts', { has_upstream_balance: true })"
          />
        </div>

        <div
          v-if="balanceSummary.currencies.length > 0"
          class="grid grid-cols-1 gap-2 sm:grid-cols-2"
          data-testid="subsite-overview-balance-currencies"
        >
          <button
            v-for="item in balanceSummary.currencies"
            :key="item.currency"
            type="button"
            class="flex min-w-0 cursor-pointer flex-col items-start rounded-xl bg-elevated/60 px-3 py-2.5 text-left ring-1 ring-inset ring-default transition-colors hover:bg-elevated"
            @click="emit('inspect-accounts', { has_upstream_balance: true })"
          >
            <span class="text-[11px] font-medium uppercase tracking-wide text-muted">
              {{ item.currency }}
            </span>
            <span class="mt-0.5 text-lg font-semibold tabular-nums text-highlighted">
              {{ formatCurrencyAmount(item.currency, item.total) }}
            </span>
            <span class="mt-0.5 text-[11px] tabular-nums text-muted">
              {{ t('subsiteAdmin.overview.selfOperated.balanceAccountsCount', { count: item.accounts }) }}
            </span>
          </button>
        </div>
        <p
          v-else
          class="rounded-xl bg-elevated/40 px-3 py-3 text-xs leading-5 text-muted ring-1 ring-inset ring-default"
          data-testid="subsite-overview-balance-empty"
        >
          {{ t('subsiteAdmin.overview.selfOperated.balanceEmpty') }}
        </p>

        <div
          v-if="upstreamBalanceItems.length > 0"
          class="space-y-1.5 border-t border-default pt-3"
          data-testid="subsite-overview-balance-upstreams"
        >
          <div class="flex items-center gap-1.5">
            <div class="text-xs font-medium text-muted">
              {{ t('subsiteAdmin.overview.selfOperated.upstreamsTitle') }}
            </div>
            <HelpTooltip
              trigger="auto"
              side="bottom"
              :content="t('subsiteAdmin.overview.selfOperated.upstreamsHint')"
              width-class="w-72"
            />
          </div>
          <div class="max-h-64 space-y-1.5 overflow-y-auto pr-1">
            <button
              v-for="item in upstreamBalanceItems"
              :key="item.key"
              type="button"
              class="flex w-full min-w-0 cursor-pointer items-center justify-between gap-2 rounded-lg bg-elevated/50 px-2.5 py-2 text-left text-xs ring-1 ring-inset ring-default transition-colors hover:bg-elevated"
              :data-testid="`subsite-overview-upstream-balance-${item.key}`"
              @click="emit('inspect-accounts', upstreamJumpPreset(item))"
            >
              <div class="min-w-0 flex-1">
                <div class="truncate font-medium text-highlighted">
                  {{ item.label }}
                </div>
                <div class="mt-0.5 text-[11px] tabular-nums text-muted">
                  {{ item.currency }} · {{ t('subsiteAdmin.overview.selfOperated.balanceAccountsCount', { count: item.accounts }) }}
                </div>
              </div>
              <div class="flex shrink-0 items-center gap-1.5 tabular-nums">
                <span class="font-semibold text-highlighted">
                  {{ formatCurrencyAmount(item.currency, item.total) }}
                </span>
                <UIcon name="i-kubai-chevron-right" class="size-3.5 text-muted" aria-hidden="true" />
              </div>
            </button>
          </div>
        </div>

        <div class="flex flex-wrap items-center gap-1.5">
          <button
            type="button"
            class="cursor-pointer rounded-md focus-visible:outline-2 focus-visible:outline-primary"
            @click="emit('inspect-accounts', { has_upstream_balance: true })"
          >
            <UBadge color="success" variant="subtle" size="sm" class="tabular-nums">
              {{ t('subsiteAdmin.overview.selfOperated.balanceHealthy', { count: balanceSummary.healthy }) }}
            </UBadge>
          </button>
          <button
            v-if="balanceSummary.alerting > 0"
            type="button"
            class="cursor-pointer rounded-md focus-visible:outline-2 focus-visible:outline-primary"
            data-testid="subsite-overview-balance-alerting-btn"
            @click="emit('inspect-accounts', { status: 'balance_alerting' })"
          >
            <UBadge color="warning" variant="subtle" size="sm" class="tabular-nums">
              {{ t('subsiteAdmin.overview.selfOperated.balanceAlerting', { count: balanceSummary.alerting }) }}
            </UBadge>
          </button>
          <button
            v-if="balanceSummary.paused > 0"
            type="button"
            class="cursor-pointer rounded-md focus-visible:outline-2 focus-visible:outline-primary"
            data-testid="subsite-overview-balance-paused-btn"
            @click="emit('inspect-accounts', { status: 'balance_paused' })"
          >
            <UBadge color="error" variant="subtle" size="sm" class="tabular-nums">
              {{ t('subsiteAdmin.overview.selfOperated.balancePaused', { count: balanceSummary.paused }) }}
            </UBadge>
          </button>
          <button
            v-if="balanceSummary.probe_failed > 0"
            type="button"
            class="cursor-pointer rounded-md focus-visible:outline-2 focus-visible:outline-primary"
            data-testid="subsite-overview-probe-failed-btn"
            @click="emit('inspect-accounts', { status: 'rate_probe_failed' })"
          >
            <UBadge color="error" variant="subtle" size="sm" class="tabular-nums">
              {{ t('subsiteAdmin.overview.selfOperated.balanceProbeFailed', { count: balanceSummary.probe_failed }) }}
            </UBadge>
          </button>
        </div>

        <div
          v-if="lowBalanceAccounts.length > 0"
          class="space-y-1.5 border-t border-default pt-3"
          data-testid="subsite-overview-low-balance-list"
        >
          <div class="text-xs font-medium text-muted">
            {{ t('subsiteAdmin.overview.selfOperated.lowBalanceTitle') }}
          </div>
          <div class="space-y-1.5">
            <button
              v-for="acc in lowBalanceAccounts"
              :key="acc.id"
              type="button"
              class="flex w-full min-w-0 cursor-pointer items-center justify-between gap-2 rounded-lg bg-elevated/50 px-2.5 py-2 text-left text-xs ring-1 ring-inset ring-default transition-colors hover:bg-elevated"
              :data-testid="`subsite-overview-low-balance-account-${acc.id}`"
              @click="emit('inspect-accounts', { search: String(acc.id), status: acc.status_filter || (acc.status === 'paused' ? 'balance_paused' : acc.status === 'failed' ? 'rate_probe_failed' : 'balance_alerting') })"
            >
              <div class="min-w-0 flex-1">
                <div class="truncate font-medium text-highlighted">{{ acc.name }}</div>
                <div v-if="acc.upstream_host" class="truncate font-mono text-[11px] text-muted">
                  {{ acc.upstream_host }}
                </div>
              </div>
              <div class="flex shrink-0 items-center gap-1.5 tabular-nums">
                <span
                  v-if="typeof acc.balance === 'number' && Number.isFinite(acc.balance)"
                  class="font-semibold"
                  :class="acc.status === 'paused' || acc.status === 'failed' ? 'text-error' : 'text-amber-600 dark:text-amber-400'"
                >
                  {{ formatCurrencyAmount(acc.currency || 'USD', acc.balance) }}
                </span>
                <UBadge v-else color="error" variant="subtle" size="xs">
                  {{ anomalyLabel('rate_probe_failed') }}
                </UBadge>
                <UIcon name="i-kubai-chevron-right" class="size-3.5 text-muted" aria-hidden="true" />
              </div>
            </button>
          </div>
        </div>
      </div>

      <!-- #1236: Self-Operated Groups & Per-Group Anomalous Accounts -->
      <div
        class="surface-card flex min-w-0 flex-col gap-3.5 p-4 sm:p-5 lg:col-span-7"
        data-testid="subsite-overview-self-operated-groups"
      >
        <div class="flex flex-wrap items-center justify-between gap-2">
          <div class="flex min-w-0 items-center gap-2">
            <UIcon name="i-kubai-layers" class="size-4 shrink-0 text-primary" aria-hidden="true" />
            <h3 class="text-sm font-semibold text-highlighted">
              {{ t('subsiteAdmin.overview.selfOperated.groupsTitle') }}
            </h3>
            <UBadge color="neutral" variant="subtle" size="xs" class="tabular-nums">
              {{ summary.total_groups }}
            </UBadge>
            <UBadge
              v-if="summary.anomalous_accounts > 0"
              color="error"
              variant="subtle"
              size="xs"
              class="tabular-nums"
              data-testid="subsite-overview-total-anomalies-badge"
            >
              {{ t('subsiteAdmin.overview.selfOperated.groupAnomalyBadge', { count: summary.anomalous_accounts }) }}
            </UBadge>
          </div>
          <UButton
            v-if="summary.anomalous_accounts > 0"
            size="xs"
            color="error"
            variant="soft"
            trailing-icon="i-kubai-arrow-right"
            :label="t('subsiteAdmin.overview.selfOperated.inspectGroupAnomalies')"
            data-testid="subsite-overview-inspect-all-anomalies"
            @click="emit('inspect-accounts', { status: 'anomalous' })"
          />
        </div>

        <div
          v-if="summary.groups.length === 0 && ungroupedAnomalies.length === 0"
          class="rounded-xl bg-elevated/40 px-3 py-4 text-center text-xs text-muted ring-1 ring-inset ring-default"
        >
          {{ t('subsiteAdmin.overview.selfOperated.groupsEmpty') }}
        </div>

        <div v-else class="space-y-2.5">
          <div
            v-for="group in summary.groups"
            :key="group.id"
            class="rounded-xl bg-elevated/45 p-3 ring-1 ring-inset ring-default"
            :data-testid="`subsite-overview-group-${group.id}`"
          >
            <div class="flex flex-wrap items-center justify-between gap-2">
              <div class="flex min-w-0 flex-wrap items-center gap-1.5">
                <span class="truncate text-sm font-medium text-highlighted">{{ group.name }}</span>
                <UBadge color="neutral" variant="subtle" size="xs" class="uppercase">
                  {{ group.platform }}
                </UBadge>
                <span class="text-xs tabular-nums text-muted">
                  {{ t('subsiteAdmin.overview.selfOperated.groupActiveAccounts', { active: group.active_accounts, total: group.total_accounts }) }}
                </span>
                <UBadge
                  v-if="group.anomalous_accounts > 0"
                  color="error"
                  variant="subtle"
                  size="xs"
                  class="tabular-nums"
                >
                  {{ t('subsiteAdmin.overview.selfOperated.groupAnomalyBadge', { count: group.anomalous_accounts }) }}
                </UBadge>
                <UBadge v-else color="success" variant="subtle" size="xs">
                  {{ t('subsiteAdmin.overview.selfOperated.groupHealthy') }}
                </UBadge>
              </div>
              <div class="flex shrink-0 items-center gap-1.5">
                <UButton
                  v-if="group.anomalous_accounts > 0"
                  size="xs"
                  color="error"
                  variant="subtle"
                  :label="t('subsiteAdmin.overview.selfOperated.inspectGroupAnomalies')"
                  :data-testid="`subsite-overview-group-anomalies-btn-${group.id}`"
                  @click="emit('inspect-accounts', { group: String(group.id), status: 'anomalous' })"
                />
                <UButton
                  size="xs"
                  color="neutral"
                  variant="ghost"
                  trailing-icon="i-kubai-chevron-right"
                  :label="t('subsiteAdmin.overview.selfOperated.inspectGroup')"
                  :data-testid="`subsite-overview-group-open-btn-${group.id}`"
                  @click="emit('inspect-accounts', { group: String(group.id) })"
                />
              </div>
            </div>

            <div v-if="group.anomalies && group.anomalies.length > 0" class="mt-2.5 space-y-1.5 border-t border-default pt-2.5">
              <div
                v-for="acc in group.anomalies"
                :key="acc.id"
                class="flex flex-wrap items-center justify-between gap-2 rounded-lg bg-default/80 px-2.5 py-2 text-xs ring-1 ring-inset ring-default"
                :data-testid="`subsite-overview-anomaly-account-${acc.id}`"
              >
                <div class="min-w-0 flex-1 space-y-0.5">
                  <div class="flex flex-wrap items-center gap-1.5">
                    <span class="truncate font-medium text-highlighted">{{ acc.name }}</span>
                    <UBadge :color="anomalyBadgeColor(acc.anomaly_type)" variant="subtle" size="xs">
                      {{ anomalyLabel(acc.anomaly_type) }}
                    </UBadge>
                    <span v-if="acc.upstream_host" class="truncate font-mono text-[11px] text-muted">
                      {{ acc.upstream_host }}
                    </span>
                  </div>
                  <p v-if="acc.reason" class="truncate text-[11px] text-muted" :title="acc.reason">
                    {{ acc.reason }}
                  </p>
                </div>
                <UButton
                  size="xs"
                  color="primary"
                  variant="soft"
                  trailing-icon="i-kubai-arrow-right"
                  :label="t('subsiteAdmin.overview.selfOperated.inspectAccount')"
                  :data-testid="`subsite-overview-inspect-account-${acc.id}`"
                  @click="emit('inspect-accounts', { group: String(group.id), status: acc.status_filter, search: String(acc.id) })"
                />
              </div>

              <button
                v-if="group.anomalous_accounts > group.anomalies.length"
                type="button"
                class="inline-flex cursor-pointer items-center gap-1 text-xs font-medium text-primary hover:underline"
                @click="emit('inspect-accounts', { group: String(group.id), status: 'anomalous' })"
              >
                <span>{{ t('subsiteAdmin.overview.selfOperated.moreAnomalies', { count: group.anomalous_accounts - group.anomalies.length }) }}</span>
                <UIcon name="i-kubai-chevron-right" class="size-3.5" aria-hidden="true" />
              </button>
            </div>
          </div>

          <div
            v-if="ungroupedAnomalies.length > 0"
            class="rounded-xl bg-elevated/45 p-3 ring-1 ring-inset ring-default"
            data-testid="subsite-overview-ungrouped-anomalies"
          >
            <div class="flex flex-wrap items-center justify-between gap-2">
              <div class="flex items-center gap-1.5">
                <span class="text-sm font-medium text-highlighted">
                  {{ t('subsiteAdmin.overview.selfOperated.ungroupedTitle') }}
                </span>
                <UBadge color="error" variant="subtle" size="xs" class="tabular-nums">
                  {{ ungroupedAnomalies.length }}
                </UBadge>
              </div>
              <UButton
                size="xs"
                color="error"
                variant="subtle"
                :label="t('subsiteAdmin.overview.selfOperated.inspectGroupAnomalies')"
                @click="emit('inspect-accounts', { group: 'ungrouped', status: 'anomalous' })"
              />
            </div>
            <div class="mt-2.5 space-y-1.5 border-t border-default pt-2.5">
              <div
                v-for="acc in ungroupedAnomalies"
                :key="acc.id"
                class="flex flex-wrap items-center justify-between gap-2 rounded-lg bg-default/80 px-2.5 py-2 text-xs ring-1 ring-inset ring-default"
                :data-testid="`subsite-overview-anomaly-account-${acc.id}`"
              >
                <div class="min-w-0 flex-1 space-y-0.5">
                  <div class="flex flex-wrap items-center gap-1.5">
                    <span class="truncate font-medium text-highlighted">{{ acc.name }}</span>
                    <UBadge :color="anomalyBadgeColor(acc.anomaly_type)" variant="subtle" size="xs">
                      {{ anomalyLabel(acc.anomaly_type) }}
                    </UBadge>
                    <span v-if="acc.upstream_host" class="truncate font-mono text-[11px] text-muted">
                      {{ acc.upstream_host }}
                    </span>
                  </div>
                  <p v-if="acc.reason" class="truncate text-[11px] text-muted" :title="acc.reason">
                    {{ acc.reason }}
                  </p>
                </div>
                <UButton
                  size="xs"
                  color="primary"
                  variant="soft"
                  trailing-icon="i-kubai-arrow-right"
                  :label="t('subsiteAdmin.overview.selfOperated.inspectAccount')"
                  :data-testid="`subsite-overview-inspect-account-${acc.id}`"
                  @click="emit('inspect-accounts', { group: 'ungrouped', status: acc.status_filter, search: String(acc.id) })"
                />
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import type { SubsiteSelfOperatedOverviewSummary } from '@/api/subsiteAdmin'
import { UPSTREAM_DEFAULT_GROUP_KEY } from '@/utils/accountUpstreamGroup'

export interface SubsiteSelfOperatedAccountJumpPreset {
  group?: string
  status?: string
  search?: string
  has_upstream_balance?: boolean
  upstream_host?: string
}

const props = defineProps<{
  summary: SubsiteSelfOperatedOverviewSummary
}>()

const emit = defineEmits<{
  'inspect-accounts': [preset: SubsiteSelfOperatedAccountJumpPreset]
  'manage-groups': []
}>()

const { t, te } = useI18n()

const balanceSummary = computed(() => props.summary.upstream_balance ?? {
  total_accounts: 0,
  with_balance: 0,
  healthy: 0,
  alerting: 0,
  paused: 0,
  probe_failed: 0,
  currencies: [],
  low_balance_accounts: [],
})

const lowBalanceAccounts = computed(() => balanceSummary.value.low_balance_accounts ?? [])
const ungroupedAnomalies = computed(() => props.summary.ungrouped_anomalies ?? [])

const upstreamBalanceItems = computed(() => {
  const upstreams = balanceSummary.value.upstreams ?? []
  return upstreams.map((item) => {
    const host = (item.upstream_host ?? '').trim()
    return {
      key: `${host || UPSTREAM_DEFAULT_GROUP_KEY}|${item.currency || 'USD'}`,
      label: host || t('subsiteAdmin.overview.selfOperated.upstreamDefaultHost'),
      host,
      currency: item.currency || 'USD',
      total: item.total,
      accounts: item.accounts,
    }
  })
})

function upstreamJumpPreset(item: { host: string }): SubsiteSelfOperatedAccountJumpPreset {
  return {
    upstream_host: item.host || UPSTREAM_DEFAULT_GROUP_KEY,
    has_upstream_balance: true,
  }
}

function formatCurrencyAmount(currency: string, amount: number): string {
  const safe = Number.isFinite(amount) ? amount : 0
  const formatted = Math.abs(safe) >= 1000
    ? safe.toLocaleString(undefined, { minimumFractionDigits: 2, maximumFractionDigits: 2 })
    : safe.toFixed(2)
  const upper = (currency || 'USD').trim().toUpperCase()
  if (upper === 'USD') return `$${formatted}`
  if (upper === 'CNY' || upper === 'RMB') return `¥${formatted}`
  if (upper === 'EUR') return `€${formatted}`
  return `${formatted} ${upper}`
}

function anomalyLabel(anomalyType: string): string {
  const key = `subsiteAdmin.overview.selfOperated.anomalies.${anomalyType}`
  return te(key) ? t(key) : anomalyType
}

function anomalyBadgeColor(anomalyType: string): 'error' | 'warning' {
  switch (anomalyType) {
    case 'rate_guard_paused':
    case 'balance_paused':
    case 'rate_probe_failed':
    case 'error':
    case 'overloaded':
      return 'error'
    default:
      return 'warning'
  }
}
</script>
