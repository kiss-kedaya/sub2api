<template>
  <AppLayout>
    <section class="user-dashboard flex min-w-0 flex-col gap-4 sm:gap-6" :aria-label="t('dashboard.overview')">
      <DashboardToolbar
        v-model:startDate="startDate"
        v-model:endDate="endDate"
        v-model:granularity="granularity"
        :granularity-items="granularityItems"
        :granularity-label="t('dashboard.granularity')"
        :refresh-label="t('common.refresh')"
        :refreshing="loading || loadingCharts"
        @dateRangeChange="changeChartRange"
        @granularityChange="() => loadCharts()"
        @refresh="refreshAll"
      />
      <!-- Skeleton while the first stats payload is in flight: the dashboard used to sit on a
           bare spinner and then snap the whole page in at once. -->
      <div
        v-if="showStatsSkeleton"
        class="flex flex-col gap-4"
        role="status"
        :aria-label="t('common.loading')"
        data-testid="dashboard-skeleton"
      >
        <div
          class="grid grid-cols-1 gap-3 sm:grid-cols-2 sm:gap-4 lg:grid-cols-4 lg:gap-px"
          data-testid="dashboard-kpi-skeleton"
        >
          <div
            v-for="i in 8"
            :key="i"
            class="h-28 animate-pulse motion-reduce:animate-none rounded-lg bg-elevated/60 ring ring-default lg:rounded-none"
            :class="{
              'lg:rounded-tl-lg': i === 1,
              'lg:rounded-tr-lg': i === 4,
              'lg:rounded-bl-lg': i === 5,
              'lg:rounded-br-lg': i === 8,
            }"
          />
        </div>
        <div class="h-64 animate-pulse motion-reduce:animate-none rounded-lg bg-elevated/60 ring ring-default"></div>
        <div class="h-48 animate-pulse motion-reduce:animate-none rounded-lg bg-elevated/60 ring ring-default"></div>
      </div>
      <UAlert
        v-if="statsError"
        role="alert"
        color="error"
        variant="subtle"
        orientation="horizontal"
        icon="i-lucide-circle-alert"
        :title="t('dashboard.loadFailed')"
      >
        <template #actions>
          <UButton color="neutral" variant="outline" size="sm" @click="refreshAll">{{ t('common.refresh') }}</UButton>
        </template>
      </UAlert>
      <template v-if="stats">
        <div class="user-dashboard-kpi-strip min-w-0" data-testid="dashboard-kpi-strip">
          <UserDashboardStats section="summary" :stats="stats" :balance="user?.balance || 0" :is-simple="authStore.isSimpleMode" />
        </div>
        <div
          v-if="showSubsiteBonusCard"
          class="flex flex-col gap-3.5 rounded-xl border border-success/25 bg-success/[0.06] px-4 py-3.5 transition-colors hover:border-success/40 sm:flex-row sm:flex-wrap sm:items-center sm:justify-between dark:bg-success/[0.1]"
          data-testid="dashboard-subsite-bonus-card"
        >
          <div class="flex min-w-0 items-start gap-3">
            <div class="flex size-9 shrink-0 items-center justify-center rounded-lg bg-success/15 text-success ring-1 ring-inset ring-success/25">
              <UIcon name="i-lucide-gift" class="size-4.5" aria-hidden="true" />
            </div>
            <div class="min-w-0">
              <div class="flex flex-wrap items-center gap-2">
                <p class="text-sm font-semibold tracking-tight text-highlighted text-pretty">
                  {{ t('dashboard.bonusWallet.title') }}
                </p>
                <UBadge color="success" variant="subtle" size="sm" class="font-semibold tracking-tight tabular-nums" data-testid="dashboard-subsite-bonus-balance">
                  ${{ effectiveSubsiteBonusBalance.toFixed(2) }}
                </UBadge>
              </div>
              <p class="mt-0.5 text-xs text-muted text-pretty">{{ t('dashboard.bonusWallet.subtitle') }}</p>
              <p class="mt-0.5 text-xs text-success text-pretty">{{ t('dashboard.bonusWallet.isolationHint') }}</p>
            </div>
          </div>
          <div class="flex flex-wrap items-center justify-between gap-3 sm:justify-end sm:gap-4">
            <div v-if="subsiteBonusSummary" class="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs">
              <div class="min-w-0">
                <span class="text-muted">{{ t('dashboard.bonusWallet.totalRedeemed') }}: </span>
                <span class="font-medium tracking-tight tabular-nums text-highlighted">${{ Number(subsiteBonusSummary.total_redeemed || 0).toFixed(2) }}</span>
              </div>
              <div class="min-w-0">
                <span class="text-muted">{{ t('dashboard.bonusWallet.totalConsumed') }}: </span>
                <span class="font-medium tracking-tight tabular-nums text-highlighted">${{ Number(subsiteBonusSummary.total_consumed || 0).toFixed(2) }}</span>
              </div>
            </div>
            <UButton
              color="neutral"
              variant="outline"
              size="sm"
              icon="i-lucide-list"
              class="shrink-0"
              data-testid="dashboard-subsite-bonus-ledger-btn"
              @click="openSubsiteBonusLedger"
            >
              {{ t('dashboard.bonusWallet.viewLedger') }}
            </UButton>
          </div>
        </div>
        <UAlert
          v-if="user?.balance_disabled"
          color="warning"
          variant="subtle"
          orientation="horizontal"
          icon="i-lucide-snowflake"
          :title="t('billing.balanceDisabledTitle')"
          :description="t('billing.balanceDisabledNotice')"
          data-testid="dashboard-balance-disabled-alert"
        />
        <!-- 负余额 = 临时入账被链上回滚 + 已消费，余额口径保持为负，这里只解释原因。 -->
        <UAlert
          v-if="isNegativeBalance"
          color="warning"
          variant="subtle"
          orientation="horizontal"
          icon="i-lucide-triangle-alert"
          :title="t('redeem.negativeBalanceTitle')"
          :description="t('redeem.negativeBalanceNotice')"
          data-testid="dashboard-negative-balance"
        />
        <UserDashboardQuickActions />
        <div
          v-if="showTeamsBanner"
          class="flex flex-col gap-3 rounded-lg bg-default px-4 py-3 ring ring-default sm:flex-row sm:flex-wrap sm:items-center sm:justify-between"
          data-test="dashboard-teams-banner"
        >
          <div class="flex min-w-0 items-center gap-3">
            <div class="flex size-9 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary">
              <UIcon name="i-lucide-users-round" class="size-4.5" aria-hidden="true" />
            </div>
            <div class="min-w-0">
              <div class="flex flex-wrap items-center gap-2">
                <p class="text-sm font-medium tracking-tight text-highlighted text-pretty">
                  {{
                    pendingInvitesCount > 0
                      ? t('teams.adapters.dashboardPendingInvites', { count: pendingInvitesCount }, pendingInvitesCount)
                      : t('teams.adapters.dashboardTeamSummary', { count: myTeamsCount, name: activeTeamName }, myTeamsCount)
                  }}
                </p>
                <UBadge v-if="pendingInvitesCount > 0" color="warning" variant="subtle" size="xs" class="tabular-nums">
                  {{ pendingInvitesCount }}
                </UBadge>
              </div>
              <p class="mt-0.5 text-xs text-muted text-pretty">{{ t('teams.adapters.dashboardWorkspaceDesc') }}</p>
            </div>
          </div>
          <div class="flex flex-wrap items-center gap-2">
            <UButton
              v-if="activeTeamId"
              :to="`/teams/${activeTeamId}`"
              size="sm"
              color="primary"
              variant="soft"
              icon="i-lucide-arrow-right"
            >
              {{ t('teams.adapters.openActiveTeam', { name: activeTeamName }) }}
            </UButton>
            <UButton
              to="/teams"
              size="sm"
              color="neutral"
              variant="outline"
            >
              {{ t('teams.adapters.openTeams') }}
            </UButton>
          </div>
        </div>
        <UserDashboardCharts :loading="showChartsLoading" :error="chartsError" :trend="trendData" @refresh="loadCharts()" />
        <UserDashboardModels :models="modelStats" :start-date="startDate" :end-date="endDate" :loading="showChartsLoading" :error="chartsError" />
        <!-- Two folds; each loads its data only when opened (UCollapsible unmounts closed content). -->
        <div class="divide-y divide-default overflow-hidden rounded-lg bg-default ring ring-default">
          <UCollapsible v-if="!authStore.isSimpleMode" :open="platformsOpen" data-detail="platforms" @update:open="setPlatformsOpen">
            <UButton v-bind="foldTrigger">
              <UIcon name="i-lucide-layout-grid" class="size-4 shrink-0 text-muted" />
              <span class="min-w-0 flex-1 truncate text-start">{{ t('dashboard.platformBreakdown') }}</span>
              <UIcon name="i-lucide-chevron-down" :class="foldChevron" />
            </UButton>
            <template #content>
            <div class="border-t border-default px-4 pb-4 sm:px-5">
              <div v-if="loadingQuotas" class="flex justify-center py-10"><LoadingSpinner /></div>
              <UAlert
                v-else-if="quotasError"
                role="alert"
                class="mt-4"
                color="error"
                variant="subtle"
                orientation="horizontal"
                icon="i-lucide-circle-alert"
                :title="t('dashboard.chartsFailed')"
              >
                <template #actions>
                  <UButton color="neutral" variant="outline" size="sm" @click="loadQuotas(true)">{{ t('common.refresh') }}</UButton>
                </template>
              </UAlert>
              <UserDashboardStats v-else section="platforms" :stats="stats" :balance="user?.balance || 0" :is-simple="false" :platform-quotas="platformQuotas" />
            </div>
            </template>
          </UCollapsible>
          <UCollapsible :open="recentOpen" data-detail="recent" @update:open="setRecentOpen">
            <UButton v-bind="foldTrigger">
              <UIcon name="i-lucide-clock" class="size-4 shrink-0 text-muted" />
              <span class="min-w-0 flex-1 truncate text-start">{{ t('dashboard.recentUsage') }}</span>
              <UIcon name="i-lucide-chevron-down" :class="foldChevron" />
            </UButton>
            <template #content>
            <div class="border-t border-default px-4 pb-4 sm:px-5">
              <UAlert
                v-if="recentError"
                role="alert"
                class="mt-4"
                color="error"
                variant="subtle"
                orientation="horizontal"
                icon="i-lucide-circle-alert"
                :title="t('dashboard.chartsFailed')"
              >
                <template #actions>
                  <UButton color="neutral" variant="outline" size="sm" @click="loadRecent()">{{ t('common.refresh') }}</UButton>
                </template>
              </UAlert>
              <UserDashboardRecentUsage v-else :data="recentUsage" :loading="loadingUsage" :start-date="startDate" :end-date="endDate" />
            </div>
            </template>
          </UCollapsible>
        </div>
      </template>
    </section>

    <BaseDialog
      :show="showSubsiteBonusDialog"
      :title="t('dashboard.bonusWallet.ledgerTitle')"
      width="wide"
      @close="showSubsiteBonusDialog = false"
    >
      <div class="space-y-4">
        <UAlert
          color="info"
          variant="subtle"
          icon="i-lucide-shield-check"
          :description="t('dashboard.bonusWallet.isolationHint')"
        />
        <div v-if="loadingBonusLedger" class="flex justify-center py-8">
          <LoadingSpinner />
        </div>
        <div v-else-if="bonusLedgerItems.length === 0" class="py-8 text-center text-sm text-muted">
          {{ t('dashboard.bonusWallet.ledgerEmpty') }}
        </div>
        <div v-else class="overflow-x-auto rounded-lg ring ring-default">
          <table class="min-w-full divide-y divide-default text-sm">
            <thead class="bg-elevated/50 text-left text-xs font-medium text-muted">
              <tr>
                <th class="px-3 py-2">{{ t('dashboard.bonusWallet.columns.time') }}</th>
                <th class="px-3 py-2">{{ t('dashboard.bonusWallet.columns.action') }}</th>
                <th class="px-3 py-2 text-right">{{ t('dashboard.bonusWallet.columns.amount') }}</th>
                <th class="px-3 py-2 text-right">{{ t('dashboard.bonusWallet.columns.balanceAfter') }}</th>
                <th class="px-3 py-2">{{ t('dashboard.bonusWallet.columns.remark') }}</th>
              </tr>
            </thead>
            <tbody class="divide-y divide-default">
              <tr v-for="entry in bonusLedgerItems" :key="entry.id">
                <td class="whitespace-nowrap px-3 py-2 text-xs text-muted">{{ formatDateTime(entry.created_at) }}</td>
                <td class="whitespace-nowrap px-3 py-2">
                  <UBadge :color="entry.amount >= 0 ? 'success' : 'neutral'" variant="subtle" size="xs">
                    {{ formatBonusAction(entry.action) }}
                  </UBadge>
                </td>
                <td
                  class="whitespace-nowrap px-3 py-2 text-right font-medium tabular-nums"
                  :class="entry.amount >= 0 ? 'text-success' : 'text-highlighted'"
                >
                  {{ entry.amount >= 0 ? '+' : '' }}${{ Number(entry.amount).toFixed(4) }}
                </td>
                <td class="whitespace-nowrap px-3 py-2 text-right tabular-nums text-muted">
                  ${{ Number(entry.balance_after).toFixed(4) }}
                </td>
                <td class="max-w-xs truncate px-3 py-2 text-xs text-muted">{{ entry.remark || '-' }}</td>
              </tr>
            </tbody>
          </table>
        </div>
        <div v-if="bonusLedgerTotal > bonusLedgerPageSize" class="flex items-center justify-end gap-2">
          <UButton
            size="xs"
            color="neutral"
            variant="outline"
            :disabled="bonusLedgerPage <= 1 || loadingBonusLedger"
            @click="loadSubsiteBonusSummary(bonusLedgerPage - 1)"
          >
            {{ t('pagination.previous') }}
          </UButton>
          <span class="text-xs text-muted tabular-nums">{{ bonusLedgerPage }} / {{ Math.ceil(bonusLedgerTotal / bonusLedgerPageSize) }}</span>
          <UButton
            size="xs"
            color="neutral"
            variant="outline"
            :disabled="bonusLedgerPage * bonusLedgerPageSize >= bonusLedgerTotal || loadingBonusLedger"
            @click="loadSubsiteBonusSummary(bonusLedgerPage + 1)"
          >
            {{ t('pagination.next') }}
          </UButton>
        </div>
      </div>
    </BaseDialog>
  </AppLayout>
</template>

<script setup lang="ts">
import { ref, computed, watch, onMounted, onUnmounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { getActivePinia } from 'pinia'
import { useAuthStore } from '@/stores/auth'
import { useAppStore } from '@/stores/app'
import { useSubscriptionStore } from '@/stores/subscriptions'
import { useTeamsStore } from '@/stores/teams'
import { usageAPI, type UserDashboardStats as UserStatsType } from '@/api/usage'
import { fetchUserDashboardStats } from '@/composables/useTodaySpendSummary'
import { getMyPlatformQuotas, getSubsiteBonusSummary, type SubsiteBonusWalletSummary } from '@/api/user'
import { formatDateLocalInput, formatDateTime } from '@/utils/format'
import { useDelayedLoading } from '@/composables/useDelayedLoading'
import {
  getViewCache,
  getViewCacheGeneration,
  isViewCacheGenerationCurrent,
  setViewCache,
} from '@/utils/viewCache'
import type { UsageLog, TrendDataPoint, ModelStat, PlatformQuotaItem } from '@/types'
import AppLayout from '@/components/layout/AppLayout.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
import DashboardToolbar from '@/components/dashboard/DashboardToolbar.vue'
import UserDashboardStats from '@/components/user/dashboard/UserDashboardStats.vue'
import UserDashboardCharts from '@/components/user/dashboard/UserDashboardCharts.vue'
import UserDashboardModels from '@/components/user/dashboard/UserDashboardModels.vue'
import UserDashboardRecentUsage from '@/components/user/dashboard/UserDashboardRecentUsage.vue'
import UserDashboardQuickActions from '@/components/user/dashboard/UserDashboardQuickActions.vue'

const { t } = useI18n()
const authStore = useAuthStore()
const appStore = useAppStore()
const subscriptionStore = getActivePinia() ? useSubscriptionStore() : null
const teamsStore = getActivePinia() ? useTeamsStore() : null
const teamsEnabled = computed(() => appStore.cachedPublicSettings?.teams_enabled !== false)
const pendingInvitesCount = computed(() => teamsStore?.pendingInvitesCount ?? 0)
const myTeamsCount = computed(() => teamsStore?.myTeams.length ?? 0)
const activeTeamId = computed(() => teamsStore?.activeTeam?.id ?? null)
const activeTeamName = computed(() => teamsStore?.activeTeam?.name ?? '')
const showTeamsBanner = computed(
  () => teamsEnabled.value && !!teamsStore && (pendingInvitesCount.value > 0 || myTeamsCount.value > 0)
)
const user = computed(() => authStore.user)
const shouldFetchSubsiteBonus = computed(
  () => authStore.isSubsiteUser || (user.value?.bonus_balance ?? user.value?.subsite_bonus_balance ?? 0) > 0
)
const subsiteBonusSummary = ref<SubsiteBonusWalletSummary | null>(null)
const showSubsiteBonusDialog = ref(false)
const loadingBonusLedger = ref(false)
const bonusLedgerPage = ref(1)
const bonusLedgerPageSize = 10
const effectiveSubsiteBonusBalance = computed(() =>
  Number(subsiteBonusSummary.value?.balance ?? user.value?.bonus_balance ?? user.value?.subsite_bonus_balance ?? 0)
)
const showSubsiteBonusCard = computed(() =>
  effectiveSubsiteBonusBalance.value > 0 ||
  Number(subsiteBonusSummary.value?.total_redeemed ?? 0) > 0 ||
  Number(subsiteBonusSummary.value?.total_consumed ?? 0) > 0 ||
  Number(subsiteBonusSummary.value?.ledger?.total ?? 0) > 0
)
const bonusLedgerItems = computed(() => subsiteBonusSummary.value?.ledger?.items ?? [])
const bonusLedgerTotal = computed(() => subsiteBonusSummary.value?.ledger?.total ?? 0)
// The balance may legitimately be negative after a provisional credit is
// clawed back; show the explanation instead of treating it as a display bug.
const isNegativeBalance = computed(() => (user.value?.balance ?? 0) < 0)
// 默认时间窗 24 小时（原 7 天）：首屏只拉一天的数据，按小时聚合。
// 后端 date_range + granularity=hour 已支持，前端显式传参，不改查询语义。
const startDate = ref(formatDateLocalInput(new Date(Date.now() - 86400000)))
const endDate = ref(formatDateLocalInput(new Date()))
const granularity = ref('hour')
const granularityItems = computed(() => [
  { value: 'day', label: t('dashboard.day') },
  { value: 'hour', label: t('dashboard.hour') },
])

const DASHBOARD_STATS_CACHE_KEY = 'user:dashboard:stats'
const DASHBOARD_CHARTS_CACHE_KEY = 'user:dashboard:charts'
interface CachedDashboardCharts {
  start_date: string
  end_date: string
  granularity: string
  trend: TrendDataPoint[]
  models: ModelStat[]
}
const cachedStats = getViewCache<UserStatsType>(DASHBOARD_STATS_CACHE_KEY)
const rawCachedCharts = getViewCache<CachedDashboardCharts>(DASHBOARD_CHARTS_CACHE_KEY)
const cachedCharts = rawCachedCharts &&
  rawCachedCharts.start_date === startDate.value &&
  rawCachedCharts.end_date === endDate.value &&
  rawCachedCharts.granularity === granularity.value
  ? rawCachedCharts
  : undefined

const stats = ref<UserStatsType | null>(cachedStats ?? null)
const trendData = ref<TrendDataPoint[]>(cachedCharts?.trend ?? [])
const modelStats = ref<ModelStat[]>(cachedCharts?.models ?? [])
const recentUsage = ref<UsageLog[]>([])
const platformQuotas = ref<PlatformQuotaItem[]>([])
const loading = ref(false)
const loadingCharts = ref(false)
const hasChartsData = ref(Boolean(cachedCharts))
const showStatsSkeleton = useDelayedLoading(loading, {
  delayMs: 180,
  hasData: () => stats.value !== null,
})
const showChartsLoading = useDelayedLoading(loadingCharts, {
  delayMs: 180,
  hasData: () => hasChartsData.value,
})
const loadingUsage = ref(false)
const loadingQuotas = ref(false)
const statsError = ref(false)
const chartsError = ref(false)
const recentError = ref(false)
const quotasError = ref(false)
const recentOpen = ref(false)
const platformsOpen = ref(false)
let recentLoaded = false
let quotasLoaded = false
let statsInFlight = false
let statsInFlightFresh = false
let pendingFreshSync = false
let lastHandledSyncSeq = authStore.userSyncSeq ?? 0
let disposed = false
let chartsRequest: AbortController | undefined
let recentRequest: AbortController | undefined

async function loadStats(silent = false, options?: { skipAuthRefresh?: boolean; fresh?: boolean }) {
  const isSilent = silent === true
  if (statsInFlight) return
  statsInFlight = true
  statsInFlightFresh = options?.fresh === true
  const cacheGen = getViewCacheGeneration()
  if (!isSilent) {
    loading.value = true
  }
  statsError.value = false
  try {
    const authTask = options?.skipAuthRefresh
      ? Promise.resolve(undefined)
      : authStore.refreshUser(options?.fresh ? { force: true } : undefined)
    const [, result] = await Promise.all([
      authTask,
      fetchUserDashboardStats(authStore.user?.id, { fresh: options?.fresh }),
    ])
    lastHandledSyncSeq = authStore.userSyncSeq ?? lastHandledSyncSeq
    if (disposed || !isViewCacheGenerationCurrent(cacheGen)) return
    setViewCache(DASHBOARD_STATS_CACHE_KEY, result, { generation: cacheGen })
    stats.value = result
  } catch {
    if (!disposed && isViewCacheGenerationCurrent(cacheGen) && (!isSilent || !stats.value)) statsError.value = true
  } finally {
    const shouldFollowUpFresh = pendingFreshSync
    pendingFreshSync = false
    statsInFlight = false
    statsInFlightFresh = false
    if (!disposed) loading.value = false
    if (shouldFollowUpFresh && !disposed) {
      void loadStats(true, { skipAuthRefresh: true, fresh: true })
    }
  }
}

watch(
  () => authStore.userSyncSeq ?? 0,
  (seq) => {
    if (seq <= 0 || seq === lastHandledSyncSeq) return
    lastHandledSyncSeq = seq
    if (disposed) return
    const walletChanged = Boolean(authStore.lastUserSyncWalletChanged)
    const needFresh = walletChanged || Boolean(subscriptionStore?.hasActiveSubscriptions) || myTeamsCount.value > 0
    if (statsInFlight) {
      if (needFresh && !statsInFlightFresh) {
        pendingFreshSync = true
      }
      return
    }
    void loadStats(true, { skipAuthRefresh: true, fresh: needFresh })
  },
)

async function loadCharts(silent = false) {
  const isSilent = silent === true
  chartsRequest?.abort()
  const request = new AbortController()
  chartsRequest = request
  const cacheGen = getViewCacheGeneration()
  const requestedStart = startDate.value
  const requestedEnd = endDate.value
  const requestedGranularity: 'hour' | 'day' = granularity.value === 'hour' ? 'hour' : 'day'
  if (!isSilent) {
    loadingCharts.value = true
    hasChartsData.value = false
    trendData.value = []
    modelStats.value = []
  }
  chartsError.value = false
  try {
    const result = await usageAPI.getDashboardSnapshotV2({
      start_date: requestedStart, end_date: requestedEnd,
      granularity: requestedGranularity,
      include_trend: true, include_model_stats: true, include_group_stats: false,
    }, { signal: request.signal })
    if (disposed || request !== chartsRequest || !isViewCacheGenerationCurrent(cacheGen)) return
    const nextTrend = result.trend ?? []
    const nextModels = result.models ?? []
    trendData.value = nextTrend
    modelStats.value = nextModels
    hasChartsData.value = true
    setViewCache(
      DASHBOARD_CHARTS_CACHE_KEY,
      {
        start_date: requestedStart,
        end_date: requestedEnd,
        granularity: requestedGranularity,
        trend: nextTrend,
        models: nextModels,
      },
      { generation: cacheGen },
    )
  } catch {
    if (!disposed && request === chartsRequest && !request.signal.aborted && isViewCacheGenerationCurrent(cacheGen) && (!isSilent || !hasChartsData.value)) {
      chartsError.value = true
    }
  } finally {
    if (!disposed && request === chartsRequest) loadingCharts.value = false
  }
}

async function loadRecent() {
  recentRequest?.abort()
  const request = new AbortController()
  recentRequest = request
  loadingUsage.value = true
  recentError.value = false
  try {
    const result = await usageAPI.query({
      start_date: startDate.value, end_date: endDate.value,
      page: 1, page_size: 5, sort_by: 'created_at', sort_order: 'desc',
    }, { signal: request.signal })
    if (disposed || request !== recentRequest) return
    recentUsage.value = result.items ?? []
    recentLoaded = true
  } catch {
    if (!disposed && request === recentRequest && !request.signal.aborted) recentError.value = true
  } finally {
    if (!disposed && request === recentRequest) loadingUsage.value = false
  }
}

async function loadQuotas(force = false) {
  if (loadingQuotas.value || (quotasLoaded && !force)) return
  loadingQuotas.value = true
  quotasError.value = false
  try {
    const result = await getMyPlatformQuotas()
    if (disposed) return
    platformQuotas.value = result.platform_quotas ?? []
    quotasLoaded = true
  } catch {
    if (!disposed) quotasError.value = true
  } finally {
    if (!disposed) loadingQuotas.value = false
  }
}

// Fold rows: full-width ghost UButton as the UCollapsible trigger. `group` lets the chevron
// follow the trigger's data-state.
const foldTrigger = {
  color: 'neutral',
  variant: 'ghost',
  block: true,
  class: 'group justify-start gap-2.5 rounded-none px-4 py-0 min-h-13 text-sm font-medium text-highlighted sm:px-5',
} as const
const foldChevron = 'size-4 shrink-0 text-muted transition-transform duration-200 ease-out group-data-[state=open]:rotate-180 motion-reduce:transition-none'

function setPlatformsOpen(open: boolean) {
  platformsOpen.value = open
  if (open) void loadQuotas()
}

function setRecentOpen(open: boolean) {
  recentOpen.value = open
  if (open && !recentLoaded) void loadRecent()
}

function invalidateRecent() {
  recentRequest?.abort()
  recentRequest = undefined
  recentLoaded = false
  loadingUsage.value = false
}

function changeChartRange() {
  void loadCharts()
  invalidateRecent()
  if (recentOpen.value) void loadRecent()
}

function refreshAll() {
  void loadStats(false, { fresh: true })
  void loadCharts()
  invalidateRecent()
  quotasLoaded = false
  if (recentOpen.value) void loadRecent()
  if (platformsOpen.value) void loadQuotas(true)
  if (shouldFetchSubsiteBonus.value) void loadSubsiteBonusSummary(1)
}

async function loadSubsiteBonusSummary(page = 1) {
  if (!shouldFetchSubsiteBonus.value) return
  loadingBonusLedger.value = true
  try {
    const res = await getSubsiteBonusSummary({ page, page_size: bonusLedgerPageSize })
    if (!disposed) {
      subsiteBonusSummary.value = res
      bonusLedgerPage.value = page
    }
  } catch {
    // Subsite bonus summary is optional for standard users or partial test stubs.
  } finally {
    if (!disposed) loadingBonusLedger.value = false
  }
}

function openSubsiteBonusLedger() {
  showSubsiteBonusDialog.value = true
  void loadSubsiteBonusSummary(1)
}

function formatBonusAction(action: string): string {
  const key = `dashboard.bonusWallet.ledgerActions.${action}`
  const translated = t(key)
  return translated === key ? action : translated
}

onMounted(() => {
  void loadStats(Boolean(cachedStats))
  void loadCharts(Boolean(cachedCharts))
  invalidateRecent()
  quotasLoaded = false
  if (shouldFetchSubsiteBonus.value) void loadSubsiteBonusSummary(1)
  if (teamsEnabled.value && teamsStore) {
    void Promise.all([teamsStore.fetchMyTeams(), teamsStore.fetchMyInvitations()]).catch(() => {})
  }
})
onUnmounted(() => {
  disposed = true
  chartsRequest?.abort()
  recentRequest?.abort()
})
</script>

<style scoped>
.user-dashboard {
  color: var(--ui-text);
}

/* Seamless Nuxt UI HomeStats-inspired KPI strip:
 * - Mobile (<640px): clean single-column stacked cards with zero 390px overflow
 * - Tablet (sm): 2-column cards
 * - Desktop (lg+): joined 4-column hairline grid (gap: 1px) with hover:z-1 edge elevation
 */
.user-dashboard-kpi-strip :deep(.signal-stats > div) {
  overflow: visible;
}

@media (max-width: 639.98px) {
  .user-dashboard-kpi-strip :deep(.signal-stats > div) {
    grid-template-columns: minmax(0, 1fr);
    gap: 0.75rem;
  }
}

.user-dashboard-kpi-strip :deep(.signal-metric),
.user-dashboard-kpi-strip :deep(.signal-reading) {
  position: relative;
  min-width: 0;
  font-variant-numeric: tabular-nums;
}

.user-dashboard-kpi-strip :deep(.signal-metric:hover),
.user-dashboard-kpi-strip :deep(.signal-metric:focus-within),
.user-dashboard-kpi-strip :deep(.signal-reading:hover),
.user-dashboard-kpi-strip :deep(.signal-reading:focus-within) {
  z-index: 1;
  --tw-ring-color: var(--ui-border-accented);
}

.user-dashboard-kpi-strip :deep(.signal-metric [data-slot='title']),
.user-dashboard-kpi-strip :deep(.signal-reading [data-slot='title']) {
  letter-spacing: 0.02em;
  text-wrap: pretty;
}

.user-dashboard-kpi-strip :deep(.signal-metric [data-slot='container']),
.user-dashboard-kpi-strip :deep(.signal-reading [data-slot='container']) {
  min-width: 0;
}

.user-dashboard-kpi-strip :deep(.signal-metric span.tabular-nums),
.user-dashboard-kpi-strip :deep(.signal-reading span.tabular-nums) {
  letter-spacing: -0.025em;
  font-variant-numeric: tabular-nums;
}

.user-dashboard-kpi-strip :deep(.signal-metric .text-muted),
.user-dashboard-kpi-strip :deep(.signal-reading .text-muted) {
  text-wrap: pretty;
  overflow-wrap: anywhere;
}
</style>
