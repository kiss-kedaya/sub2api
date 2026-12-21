<template>
  <AppLayout>
    <div class="ops-center mx-auto w-full max-w-[1440px] min-w-0 space-y-6">
      <AdminPageHeader :title="t('opsCenter.title')" :description="t('opsCenter.description')">
        <template #actions>
          <UButton v-if="navigation.length" to="/admin/account-ops" color="neutral" variant="outline" :label="t('accountOps.title')" />
          <UButton icon="i-lucide-refresh-cw" color="neutral" variant="outline" :loading="loading" :label="t('common.refresh')" @click="refresh" />
        </template>
      </AdminPageHeader>
      <UAlert v-if="error" color="warning" variant="subtle" icon="i-lucide-triangle-alert" :title="error" role="alert" />
      <UAlert v-if="observer" color="neutral" variant="subtle" :title="t('opsCenter.observer')" />

      <section class="grid grid-cols-1 gap-3 sm:grid-cols-2 xl:grid-cols-4" :aria-label="t('opsCenter.areas.overview')" :aria-busy="loading">
        <UPageCard variant="subtle" icon="i-lucide-wallet" :title="t('opsCenter.balance')" :ui="statUi">
          <div class="space-y-0.5 text-2xl font-semibold tracking-[-0.02em] leading-tight tabular-nums text-highlighted">
            <p v-for="total in balanceTotals.slice(0, 2)" :key="total.unit">{{ formatMoney(total.total, total.unit) }}</p>
            <p v-if="!balanceTotals.length">—</p>
          </div>
          <p v-if="balanceTotals.length > 2" class="text-xs text-muted">{{ t('opsCenter.currencies', { count: balanceTotals.length - 2 }) }}</p>
          <p class="text-xs text-muted tabular-nums">{{ t('opsCenter.balanceSnapshots', { count: accountsWithBalance }) }}</p>
        </UPageCard>

        <UPageCard variant="subtle" icon="i-lucide-circle-dollar-sign" :title="t('opsCenter.spend')" :ui="statUi">
          <p class="text-2xl font-semibold tracking-[-0.02em] leading-tight tabular-nums text-highlighted">${{ formatCost(stats?.today_actual_cost) }}</p>
          <p class="text-xs text-muted tabular-nums">
            {{ t('opsCenter.requests') }} <span class="font-medium text-highlighted">{{ stats?.today_requests ?? 0 }}</span>
          </p>
        </UPageCard>

        <UPageCard variant="subtle" icon="i-lucide-activity" :title="t('opsCenter.health')" :ui="healthStatUi">
          <p class="text-2xl font-semibold tracking-[-0.02em] leading-tight tabular-nums text-highlighted">
            {{ stats?.normal_accounts ?? 0 }} <span class="text-sm font-normal text-muted">/ {{ stats?.total_accounts ?? 0 }}</span>
          </p>
          <div class="flex flex-wrap items-center gap-x-2.5 gap-y-1 text-xs tabular-nums">
            <span :class="(stats?.error_accounts ?? 0) > 0 ? 'font-medium text-error' : 'text-muted'">
              {{ t('opsCenter.errors') }} {{ stats?.error_accounts ?? 0 }}
            </span>
            <span class="text-dimmed" aria-hidden="true">·</span>
            <span :class="(stats?.ratelimit_accounts ?? 0) > 0 ? 'font-medium text-warning' : 'text-muted'">
              {{ t('opsCenter.rateLimited') }} {{ stats?.ratelimit_accounts ?? 0 }}
            </span>
            <span class="text-dimmed" aria-hidden="true">·</span>
            <span :class="(stats?.overload_accounts ?? 0) > 0 ? 'font-medium text-warning' : 'text-muted'">
              {{ t('opsCenter.overloaded') }} {{ stats?.overload_accounts ?? 0 }}
            </span>
          </div>
        </UPageCard>

        <UPageCard variant="subtle" icon="i-lucide-shield-alert" :title="t('opsCenter.attention')" :ui="attentionStatUi">
          <div class="flex flex-wrap items-center gap-2">
            <p
              class="text-2xl font-semibold tracking-[-0.02em] leading-tight tabular-nums"
              :class="hasCriticalAttention ? 'text-error' : attentionAll.length ? 'text-warning' : 'text-highlighted'"
            >
              {{ attentionAll.length }}
            </p>
            <UBadge
              v-if="settings"
              :color="settings.config.enabled ? 'success' : 'neutral'"
              variant="subtle"
              size="xs"
            >
              {{ t('opsCenter.notifications') }} {{ settings.config.enabled ? t('opsCenter.on') : t('opsCenter.off') }}
            </UBadge>
          </div>
          <p class="text-xs text-muted tabular-nums">
            {{ t('opsCenter.alerts') }} <span class="font-medium text-toned">{{ pendingEvents }}</span>
            · {{ t('opsCenter.risks') }} <span class="font-medium text-toned">{{ riskAccounts.length }}</span>
            <template v-if="!settings"> · {{ t('opsCenter.notifications') }} —</template>
          </p>
        </UPageCard>
      </section>

      <section
        v-if="navigation.length"
        class="overflow-hidden rounded-xl border border-default bg-default shadow-(--app-shadow-card)"
        :aria-label="t('opsCenter.attention')"
        data-testid="ops-attention-queue"
      >
        <div class="flex flex-wrap items-center justify-between gap-3 border-b border-default bg-muted/35 px-4 py-3.5 sm:px-5 sm:py-4">
          <div class="min-w-0">
            <div class="flex flex-wrap items-center gap-2">
              <h2 class="text-sm font-semibold text-highlighted">{{ t('opsCenter.attention') }}</h2>
              <UBadge
                :color="hasCriticalAttention ? 'error' : attentionAll.length ? 'warning' : 'success'"
                variant="subtle"
                size="xs"
                class="rounded-full tabular-nums"
              >
                {{ attentionAll.length ? t('opsCenter.attentionCount', { count: attentionAll.length }) : t('opsCenter.allHealthy') }}
              </UBadge>
            </div>
            <p class="mt-1 text-xs text-muted">{{ t('opsCenter.attentionDescription') }}</p>
          </div>
          <UButton
            to="/admin/account-ops"
            color="neutral"
            variant="outline"
            size="sm"
            trailing-icon="i-lucide-arrow-right"
            :label="t('opsCenter.openNotifications')"
          />
        </div>
        <div v-if="showAttentionSkeleton" class="divide-y divide-default" role="status" :aria-label="t('common.loading')">
          <div v-for="i in 3" :key="i" class="flex items-center gap-3 px-4 py-3.5 sm:px-5">
            <div class="h-5 w-14 animate-pulse motion-reduce:animate-none rounded-full bg-elevated/80" />
            <div class="min-w-0 flex-1 space-y-1.5">
              <div class="h-4 w-40 animate-pulse motion-reduce:animate-none rounded bg-elevated/80" />
              <div class="h-3 w-64 max-w-full animate-pulse motion-reduce:animate-none rounded bg-elevated/60" />
            </div>
            <div class="h-7 w-16 animate-pulse motion-reduce:animate-none rounded-lg bg-elevated/80" />
          </div>
          <span class="sr-only">{{ t('common.loading') }}</span>
        </div>
        <ul v-else-if="attention.length" class="divide-y divide-default">
          <li
            v-for="item in attention"
            :key="item.key"
            class="flex flex-wrap items-center gap-3 px-4 py-3.5 transition-colors hover:bg-muted/45 sm:px-5"
          >
            <UBadge
              :color="item.severity === 'critical' ? 'error' : 'warning'"
              variant="subtle"
              size="xs"
              class="shrink-0 gap-1 rounded-full"
            >
              <UIcon
                :name="item.severity === 'critical' ? 'i-lucide-circle-alert' : 'i-lucide-triangle-alert'"
                class="size-3 shrink-0"
                aria-hidden="true"
              />
              {{ item.severity === 'critical' ? t('common.critical') : t('common.warning') }}
            </UBadge>
            <div class="min-w-0 flex-1">
              <p class="text-sm font-medium text-highlighted">{{ item.title }}</p>
              <p class="mt-0.5 break-words text-xs text-muted">{{ item.detail }}</p>
            </div>
            <div class="ml-auto flex shrink-0 items-center gap-2">
              <span class="rounded-md bg-elevated/80 px-2 py-0.5 font-mono text-xs tabular-nums text-muted ring-1 ring-inset ring-default">#{{ item.accountId }}</span>
              <UButton
                :to="item.href"
                color="neutral"
                variant="outline"
                size="xs"
                trailing-icon="i-lucide-arrow-up-right"
                :label="t('opsCenter.resolve')"
              />
            </div>
          </li>
        </ul>
        <div v-else class="flex flex-col items-center justify-center gap-2 px-5 py-9 text-center" role="status">
          <span class="inline-flex size-9 items-center justify-center rounded-xl bg-success/10 text-success ring-1 ring-inset ring-success/25">
            <UIcon name="i-lucide-check-circle-2" class="size-4.5" aria-hidden="true" />
          </span>
          <p class="text-sm text-muted">{{ t('opsCenter.noAttention') }}</p>
        </div>
      </section>

      <section v-if="navigation.length" class="space-y-3" :aria-label="t('opsCenter.workspaces')">
        <div class="flex flex-wrap items-baseline justify-between gap-2 px-0.5">
          <h2 class="text-[11px] font-medium tracking-[0.04em] uppercase text-muted">{{ t('opsCenter.workspaces') }}</h2>
        </div>
        <div class="grid gap-4 md:grid-cols-2">
          <UPageCard
            v-for="area in workspaces"
            :key="area.id"
            variant="outline"
            :ui="workspaceCardUi"
            :data-testid="`ops-workspace-${area.id}`"
          >
            <div class="flex items-center gap-3">
              <span class="inline-flex size-9 shrink-0 items-center justify-center rounded-xl bg-elevated/80 text-highlighted ring-1 ring-inset ring-default">
                <UIcon :name="area.icon" class="size-4.5" aria-hidden="true" />
              </span>
              <div class="min-w-0 flex-1">
                <h3 class="truncate text-sm font-semibold text-highlighted">{{ t(area.labelKey) }}</h3>
                <p class="text-xs text-dimmed tabular-nums">{{ t('opsCenter.workspacePages', { count: area.items.length }) }}</p>
              </div>
              <UButton
                :to="area.items[0].path"
                icon="i-lucide-arrow-up-right"
                color="neutral"
                variant="ghost"
                size="sm"
                class="ml-auto shrink-0 rounded-lg"
                :aria-label="`${t('opsCenter.openWorkspace')}: ${t(area.labelKey)}`"
              />
            </div>
            <p class="text-sm leading-6 text-muted">{{ t(area.descriptionKey) }}</p>
            <div class="mt-auto flex flex-wrap gap-2 border-t border-default pt-3">
              <RouterLink
                v-for="item in area.items"
                :key="item.path"
                :to="item.path"
                class="inline-flex items-center rounded-lg border border-default bg-muted/60 px-2.5 py-1 text-xs font-medium text-toned transition-colors hover:border-accented hover:bg-elevated hover:text-highlighted focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
              >
                {{ t(item.labelKey) }}
              </RouterLink>
            </div>
          </UPageCard>
        </div>
      </section>
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import AppLayout from '@/components/layout/AppLayout.vue'
import AdminPageHeader from '@/components/admin/page/AdminPageHeader.vue'
import { useOperationsNavigation } from '@/components/admin/operations/opsNavigation'
import {
  getAccountOpsEvents,
  getAccountOpsSettings,
  getAccountOpsThresholdAccounts,
  type AccountOpsEvent,
  type AccountOpsSettings,
  type AccountOpsThresholdAccount,
} from '@/api/admin/accountOps'
import { getStats } from '@/api/admin/dashboard'
import type { DashboardStats } from '@/types'
import { useAuthStore } from '@/stores/auth'
import { extractApiErrorMessage } from '@/utils/apiError'
import { buildAttentionItems, maxUsedPercent, summarizeBalances } from '@/utils/opsCenter'
import { getViewCache, getViewCacheGeneration, isViewCacheGenerationCurrent, setViewCache } from '@/utils/viewCache'
import { useDelayedLoading } from '@/composables/useDelayedLoading'

const { t } = useI18n()
const auth = useAuthStore()
const navigation = useOperationsNavigation()
// The overview is this page; a card that links to itself is noise.
const workspaces = computed(() => navigation.value.filter(area => area.id !== 'overview'))
const statUi = {
  root: 'bg-default transition-colors duration-150 hover:bg-muted/60 dark:shadow-[inset_0_1px_0_rgb(255_255_255/0.035)]',
  container: 'gap-y-2 p-4 sm:p-5 content-start',
  wrapper: 'flex-none items-start',
  leading: 'mb-1 inline-flex items-center justify-center rounded-lg bg-elevated/80 p-2 text-toned ring-1 ring-inset ring-default',
  leadingIcon: 'size-4 text-toned',
  title: 'text-[11px] font-medium tracking-[0.04em] uppercase text-muted',
}
const workspaceCardUi = {
  root: 'bg-default ring-default transition-colors duration-150 hover:ring-accented dark:shadow-[inset_0_1px_0_rgb(255_255_255/0.035)]',
  container: 'gap-y-3.5 h-full p-4 sm:p-5',
  body: 'flex h-full flex-col gap-3',
}
interface OpsCenterCache {
  stats: DashboardStats | null
  accounts?: AccountOpsThresholdAccount[]
  events?: AccountOpsEvent[]
  settings?: AccountOpsSettings | null
}

const OPS_CENTER_CACHE_KEY = 'admin:ops-center:init'
const observer = computed(() => auth.isAdminObserver)
const cachedOpsCenter = getViewCache<OpsCenterCache>(OPS_CENTER_CACHE_KEY)

const loading = ref(false)
const error = ref('')
const stats = ref<DashboardStats | null>(cachedOpsCenter?.stats ?? null)
const accounts = ref<AccountOpsThresholdAccount[]>(!observer.value ? (cachedOpsCenter?.accounts ?? []) : [])
const events = ref<AccountOpsEvent[]>(!observer.value ? (cachedOpsCenter?.events ?? []) : [])
const settings = ref<AccountOpsSettings | null>(!observer.value ? (cachedOpsCenter?.settings ?? null) : null)
const hasLoadedOnce = ref(Boolean(cachedOpsCenter && (observer.value ? cachedOpsCenter.stats : cachedOpsCenter.accounts !== undefined)))
let alive = true
let polling = false
let timer: number | undefined
let sequence = 0

const balanceTotals = computed(() => summarizeBalances(accounts.value))
const accountsWithBalance = computed(() => accounts.value.filter(account => typeof account.balance === 'number' && Number.isFinite(account.balance)).length)
const attentionAll = computed(() => buildAttentionItems(accounts.value, events.value, 100, t))
const attention = computed(() => attentionAll.value.slice(0, 8))
const showAttentionSkeleton = useDelayedLoading(loading, {
  delayMs: 180,
  hasData: () => hasLoadedOnce.value || attention.value.length > 0
})
const hasCriticalAttention = computed(() => attentionAll.value.some(item => item.severity === 'critical'))
const healthStatUi = computed(() => {
  const s = stats.value
  if (!s || !s.total_accounts) return statUi
  if (s.error_accounts > 0) {
    return {
      ...statUi,
      leading: 'mb-1 inline-flex items-center justify-center rounded-lg bg-error/10 p-2 text-error ring-1 ring-inset ring-error/25',
      leadingIcon: 'size-4 text-error',
    }
  }
  if (s.ratelimit_accounts > 0 || s.overload_accounts > 0) {
    return {
      ...statUi,
      leading: 'mb-1 inline-flex items-center justify-center rounded-lg bg-warning/10 p-2 text-warning ring-1 ring-inset ring-warning/25',
      leadingIcon: 'size-4 text-warning',
    }
  }
  return {
    ...statUi,
    leading: 'mb-1 inline-flex items-center justify-center rounded-lg bg-success/10 p-2 text-success ring-1 ring-inset ring-success/25',
    leadingIcon: 'size-4 text-success',
  }
})
const attentionStatUi = computed(() => {
  if (hasCriticalAttention.value) {
    return {
      ...statUi,
      leading: 'mb-1 inline-flex items-center justify-center rounded-lg bg-error/10 p-2 text-error ring-1 ring-inset ring-error/25',
      leadingIcon: 'size-4 text-error',
    }
  }
  if (attentionAll.value.length > 0) {
    return {
      ...statUi,
      leading: 'mb-1 inline-flex items-center justify-center rounded-lg bg-warning/10 p-2 text-warning ring-1 ring-inset ring-warning/25',
      leadingIcon: 'size-4 text-warning',
    }
  }
  return {
    ...statUi,
    leading: 'mb-1 inline-flex items-center justify-center rounded-lg bg-success/10 p-2 text-success ring-1 ring-inset ring-success/25',
    leadingIcon: 'size-4 text-success',
  }
})
const pendingEvents = computed(() => events.value.filter(event => ['pending', 'sending', 'failed'].includes(event.state)).length)
const riskAccounts = computed(() => accounts.value.filter(account => riskScore(account) > 0))

function riskScore(account: AccountOpsThresholdAccount): number {
  let score = 0
  if (account.balance_status === 'failed') score += 100
  else if (account.balance_status === 'stale') score += 60
  const used = maxUsedPercent(account)
  if (used !== null) {
    if (used >= 95) score += 40
    else if (used >= 90) score += 30
    else if (used >= 70) score += 10
  }
  return score
}

function formatMoney(value: number | null | undefined, unit?: string): string {
  if (typeof value !== 'number' || !Number.isFinite(value)) return '—'
  const symbols: Record<string, string> = { USD: '$', CNY: '¥', EUR: '€', GBP: '£' }
  const normalized = String(unit || '').trim().toUpperCase()
  const amount = value.toLocaleString(undefined, { minimumFractionDigits: 2, maximumFractionDigits: 2 })
  return symbols[normalized] ? `${symbols[normalized]}${amount}` : `${amount} ${normalized}`.trim()
}

function formatCost(value: number | null | undefined): string {
  const amount = Number(value)
  if (!Number.isFinite(amount)) return '0.0000'
  if (amount >= 1000) return `${(amount / 1000).toFixed(2)}K`
  if (amount >= 1) return amount.toFixed(2)
  if (amount >= 0.01) return amount.toFixed(3)
  return amount.toFixed(4)
}

function assignIfChanged<T>(target: { value: T }, next: T) {
  if (JSON.stringify(target.value) !== JSON.stringify(next)) {
    target.value = next
  }
}

async function load(silent = false) {
  if (loading.value || (silent && polling)) return
  const current = ++sequence
  const cacheGen = getViewCacheGeneration()
  const isObserverSnapshot = observer.value
  if (silent) polling = true
  else loading.value = true
  const problems: string[] = []
  const jobs: Promise<void>[] = []
  jobs.push(getStats()
    .then(value => { if (alive && current === sequence && isViewCacheGenerationCurrent(cacheGen)) assignIfChanged(stats, value) })
    .catch(err => { problems.push(extractApiErrorMessage(err, t('opsCenter.loadOverviewFailed'))) }))
  if (!isObserverSnapshot) {
    jobs.push(getAccountOpsThresholdAccounts()
      .then(value => { if (alive && current === sequence && isViewCacheGenerationCurrent(cacheGen)) assignIfChanged(accounts, value) })
      .catch(err => { problems.push(extractApiErrorMessage(err, t('opsCenter.loadAssetsFailed'))) }))
    jobs.push(getAccountOpsEvents()
      .then(value => { if (alive && current === sequence && isViewCacheGenerationCurrent(cacheGen)) assignIfChanged(events, value.items) })
      .catch(err => { problems.push(extractApiErrorMessage(err, t('opsCenter.loadAlertsFailed'))) }))
    jobs.push(getAccountOpsSettings()
      .then(value => { if (alive && current === sequence && isViewCacheGenerationCurrent(cacheGen)) assignIfChanged(settings, value) })
      .catch(err => { problems.push(extractApiErrorMessage(err, t('opsCenter.loadSettingsFailed'))) }))
  }
  try {
    await Promise.allSettled(jobs)
    if (!alive || current !== sequence || !isViewCacheGenerationCurrent(cacheGen)) return
    hasLoadedOnce.value = true
    const nextError = problems.join(' · ')
    if (error.value !== nextError) error.value = nextError
    if (stats.value || (!isObserverSnapshot && (accounts.value.length > 0 || events.value.length > 0 || settings.value))) {
      setViewCache<OpsCenterCache>(OPS_CENTER_CACHE_KEY, isObserverSnapshot
        ? { stats: stats.value }
        : {
            stats: stats.value,
            accounts: accounts.value,
            events: events.value,
            settings: settings.value,
          }, { generation: cacheGen })
    }
  } finally {
    if (silent) polling = false
    else if (alive && current === sequence) loading.value = false
  }
}
function refresh() { void load(false) }
onMounted(() => {
  void load(hasLoadedOnce.value)
  timer = window.setInterval(() => {
    if (document.visibilityState === 'visible' && !loading.value && !polling) void load(true)
  }, 60_000)
})
onBeforeUnmount(() => {
  alive = false
  sequence++
  if (timer) window.clearInterval(timer)
})
</script>
