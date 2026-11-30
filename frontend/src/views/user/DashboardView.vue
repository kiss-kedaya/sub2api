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
        @granularityChange="loadCharts"
        @refresh="refreshAll"
      />
      <!-- Skeleton while the first stats payload is in flight: the dashboard used to sit on a
           bare spinner and then snap the whole page in at once. -->
      <div
        v-if="loading && !stats"
        class="flex flex-col gap-4"
        role="status"
        :aria-label="t('common.loading')"
        data-testid="dashboard-skeleton"
      >
        <div class="grid grid-cols-2 gap-4 xl:grid-cols-4">
          <div v-for="i in 4" :key="i" class="h-28 animate-pulse motion-reduce:animate-none rounded-lg bg-elevated/60 ring ring-default"></div>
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
        <UserDashboardStats section="summary" :stats="stats" :balance="user?.balance || 0" :is-simple="authStore.isSimpleMode" />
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
          class="flex flex-wrap items-center justify-between gap-3 rounded-lg bg-default px-4 py-3 ring ring-default"
          data-test="dashboard-teams-banner"
        >
          <div class="flex min-w-0 items-center gap-3">
            <div class="flex size-9 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary">
              <UIcon name="i-lucide-users-round" class="size-4.5" aria-hidden="true" />
            </div>
            <div class="min-w-0">
              <div class="flex flex-wrap items-center gap-2">
                <p class="text-sm font-medium text-highlighted">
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
              <p class="mt-0.5 text-xs text-muted">{{ t('teams.adapters.dashboardWorkspaceDesc') }}</p>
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
        <UserDashboardCharts :loading="loadingCharts" :error="chartsError" :trend="trendData" @refresh="loadCharts" />
        <UserDashboardModels :models="modelStats" :start-date="startDate" :end-date="endDate" :loading="loadingCharts" :error="chartsError" />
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
  </AppLayout>
</template>

<script setup lang="ts">
import { ref, computed, onMounted, onUnmounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { getActivePinia } from 'pinia'
import { useAuthStore } from '@/stores/auth'
import { useAppStore } from '@/stores/app'
import { useTeamsStore } from '@/stores/teams'
import { usageAPI, type UserDashboardStats as UserStatsType } from '@/api/usage'
import { getMyPlatformQuotas } from '@/api/user'
import { formatDateLocalInput } from '@/utils/format'
import type { UsageLog, TrendDataPoint, ModelStat, PlatformQuotaItem } from '@/types'
import AppLayout from '@/components/layout/AppLayout.vue'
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
// The balance may legitimately be negative after a provisional credit is
// clawed back; show the explanation instead of treating it as a display bug.
const isNegativeBalance = computed(() => (user.value?.balance ?? 0) < 0)
const stats = ref<UserStatsType | null>(null)
const trendData = ref<TrendDataPoint[]>([])
const modelStats = ref<ModelStat[]>([])
const recentUsage = ref<UsageLog[]>([])
const platformQuotas = ref<PlatformQuotaItem[]>([])
const loading = ref(false)
const loadingCharts = ref(false)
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
let disposed = false
let chartsRequest: AbortController | undefined
let recentRequest: AbortController | undefined

// 默认时间窗 24 小时（原 7 天）：首屏只拉一天的数据，按小时聚合。
// 后端 date_range + granularity=hour 已支持，前端显式传参，不改查询语义。
const startDate = ref(formatDateLocalInput(new Date(Date.now() - 86400000)))
const endDate = ref(formatDateLocalInput(new Date()))
const granularity = ref('hour')
const granularityItems = computed(() => [
  { value: 'day', label: t('dashboard.day') },
  { value: 'hour', label: t('dashboard.hour') },
])

async function loadStats() {
  if (loading.value) return
  loading.value = true
  statsError.value = false
  try {
    const [, result] = await Promise.all([authStore.refreshUser(), usageAPI.getDashboardStats()])
    if (!disposed) stats.value = result
  } catch {
    if (!disposed) statsError.value = true
  } finally {
    if (!disposed) loading.value = false
  }
}

async function loadCharts() {
  chartsRequest?.abort()
  const request = new AbortController()
  chartsRequest = request
  loadingCharts.value = true
  chartsError.value = false
  trendData.value = []
  modelStats.value = []
  try {
    const result = await usageAPI.getDashboardSnapshotV2({
      start_date: startDate.value, end_date: endDate.value,
      granularity: granularity.value === 'hour' ? 'hour' : 'day',
      include_trend: true, include_model_stats: true, include_group_stats: false,
    }, { signal: request.signal })
    if (disposed || request !== chartsRequest) return
    trendData.value = result.trend ?? []
    modelStats.value = result.models ?? []
  } catch {
    if (!disposed && request === chartsRequest && !request.signal.aborted) chartsError.value = true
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
  void loadStats()
  void loadCharts()
  invalidateRecent()
  quotasLoaded = false
  if (recentOpen.value) void loadRecent()
  if (platformsOpen.value) void loadQuotas(true)
}

onMounted(() => {
  refreshAll()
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
.user-dashboard { color: var(--ui-text); }
</style>
