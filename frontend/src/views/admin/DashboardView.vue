<template>
  <AppLayout>
    <div class="signal-admin-dashboard flex min-w-0 flex-col gap-4 sm:gap-6">
      <DashboardToolbar
        ref="toolbarRef"
        v-model:startDate="startDate"
        v-model:endDate="endDate"
        :granularity="granularity"
        :granularity-items="granularityOptions"
        :granularity-label="t('admin.dashboard.granularity')"
        :refresh-label="t('common.refresh')"
        :refreshing="isDashboardRefreshing"
        @update:granularity="setGranularity"
        @dateRangeChange="onDateRangeChange"
        @granularityChange="onGranularityChange"
        @refresh="onRefresh"
      />

      <!-- Loading State -->
      <div
        v-if="showInitialSkeleton"
        class="flex flex-col gap-4 sm:gap-6"
        role="status"
        aria-busy="true"
        :aria-label="t('common.loading')"
        data-testid="admin-dashboard-skeleton"
      >
        <div class="grid grid-cols-2 gap-3 sm:gap-4 lg:grid-cols-4 lg:gap-px">
          <div
            v-for="i in 8"
            :key="i"
            class="h-32 animate-pulse motion-reduce:animate-none bg-default p-4 ring-1 ring-default sm:p-5"
            :class="corner(i - 1)"
          >
            <div class="mb-3 size-8 rounded-lg bg-elevated/80" />
            <div class="h-3 w-20 rounded bg-elevated/80" />
            <div class="mt-3 h-7 w-28 rounded bg-elevated/80" />
          </div>
        </div>
        <div class="grid grid-cols-2 gap-3 lg:grid-cols-4">
          <div v-for="i in 4" :key="i" class="h-16 animate-pulse motion-reduce:animate-none rounded-xl bg-default ring-1 ring-default" />
        </div>
        <div class="h-72 animate-pulse motion-reduce:animate-none rounded-xl bg-default ring-1 ring-default" />
        <div class="h-64 animate-pulse motion-reduce:animate-none rounded-xl bg-default ring-1 ring-default" />
      </div>

      <UAlert
        v-else-if="dashboardError"
        role="alert"
        color="error"
        variant="subtle"
        orientation="horizontal"
        icon="i-kubai-circle-alert"
        :title="t('admin.dashboard.failedToLoad')"
      >
        <template #actions>
          <UButton color="neutral" variant="outline" size="sm" @click="onRefresh">
            {{ t('common.refresh') }}
          </UButton>
        </template>
      </UAlert>

      <template v-else-if="stats">
        <!-- Active selected range indicator so mobile & desktop immediately reflect range switches above the fold -->
        <div
          v-if="rangeSelected"
          class="flex flex-wrap items-center justify-between gap-2 rounded-lg bg-elevated/60 px-3 py-2 text-xs text-muted ring-1 ring-inset ring-default"
          data-testid="admin-dashboard-range-banner"
        >
          <div class="flex min-w-0 flex-wrap items-center gap-2">
            <UIcon
              :name="chartsLoading ? 'i-kubai-loader-circle' : 'i-kubai-calendar-range'"
              :class="['size-3.5 shrink-0 text-primary', chartsLoading ? 'animate-spin motion-reduce:animate-none' : '']"
              aria-hidden="true"
            />
            <span class="font-medium text-highlighted">{{ t('admin.dashboard.selectedRange') }}</span>
            <span class="tabular-nums text-toned">{{ formattedSelectedRange }}</span>
            <UBadge v-if="selectedPresetLabel" color="primary" variant="subtle" size="xs">{{ selectedPresetLabel }}</UBadge>
          </div>
          <UButton
            color="neutral"
            variant="ghost"
            size="xs"
            icon="i-kubai-rotate-ccw"
            data-testid="admin-dashboard-range-reset"
            @click="resetToDefaultRange"
          >
            {{ t('admin.dashboard.resetRange') }}
          </UButton>
        </div>

        <!-- Stats: two rows of four, joined matte-carbon KPI grid -->
        <UPageGrid :class="statGridClass">
          <DashboardStat icon="i-kubai-key-round" :title="t('admin.dashboard.apiKeys')" :value="formatNumber(stats.total_api_keys)" :class="corner(0)">
            <template #badge>
              <UBadge color="success" variant="subtle" size="xs">{{ stats.active_api_keys }} {{ t('common.active') }}</UBadge>
            </template>
          </DashboardStat>
          <DashboardStat
            icon="i-kubai-server"
            :title="t('admin.dashboard.accounts')"
            :value="formatNumber(stats.total_accounts)"
            :tone="accountPoolTone"
            :class="corner(1)"
          >
            <template #badge>
              <UBadge color="success" variant="subtle" size="xs">{{ stats.normal_accounts }} {{ t('common.active') }}</UBadge>
              <button
                v-if="stats.error_accounts > 0 && !authStore.isAdminObserver"
                type="button"
                class="inline-flex cursor-pointer"
                data-testid="admin-dashboard-error-accounts-link"
                @click="goToAccountsStatus('error')"
              >
                <UBadge color="error" variant="subtle" size="xs">{{ stats.error_accounts }} {{ t('common.error') }}</UBadge>
              </button>
              <UBadge v-else-if="stats.error_accounts > 0" color="error" variant="subtle" size="xs">{{ stats.error_accounts }} {{ t('common.error') }}</UBadge>
              <button
                v-if="stats.ratelimit_accounts > 0 && !authStore.isAdminObserver"
                type="button"
                class="inline-flex cursor-pointer"
                data-testid="admin-dashboard-ratelimit-accounts-link"
                @click="goToAccountsStatus('rate_limited')"
              >
                <UBadge color="warning" variant="subtle" size="xs">{{ stats.ratelimit_accounts }} {{ t('opsCenter.rateLimited') }}</UBadge>
              </button>
              <UBadge v-else-if="stats.ratelimit_accounts > 0" color="warning" variant="subtle" size="xs">{{ stats.ratelimit_accounts }} {{ t('opsCenter.rateLimited') }}</UBadge>
              <button
                v-if="stats.overload_accounts > 0 && !authStore.isAdminObserver"
                type="button"
                class="inline-flex cursor-pointer"
                data-testid="admin-dashboard-overload-accounts-link"
                @click="goToAccountsStatus('overloaded')"
              >
                <UBadge color="warning" variant="subtle" size="xs">{{ stats.overload_accounts }} {{ t('opsCenter.overloaded') }}</UBadge>
              </button>
              <UBadge v-else-if="stats.overload_accounts > 0" color="warning" variant="subtle" size="xs">{{ stats.overload_accounts }} {{ t('opsCenter.overloaded') }}</UBadge>
            </template>
            <template v-if="stats.total_accounts > 0" #sub>
              <div class="flex items-center gap-2 pt-0.5">
                <span class="h-1.5 flex-1 overflow-hidden rounded-full bg-elevated">
                  <span
                    class="block h-full rounded-full transition-[width] duration-300"
                    :class="accountHealthBarClass"
                    :style="{ width: `${accountHealthRate}%` }"
                  />
                </span>
                <span class="shrink-0 font-medium" :class="accountHealthTextClass">
                  {{ accountPoolHealthy ? t('dashboard.adminWorkbench.accountPoolHealthy') : t('dashboard.adminWorkbench.accountPoolHealthRate', { rate: accountHealthRate }) }}
                </span>
              </div>
            </template>
          </DashboardStat>

          <DashboardStat
            icon="i-kubai-chart-column-increasing"
            :title="rangeSelected ? t('admin.dashboard.rangeRequests') : t('admin.dashboard.todayRequests')"
            :class="corner(2)"
            data-testid="admin-stat-requests"
          >
            <template #value>
              <span
                v-if="rangeSelected && rangeKpiLoading"
                class="inline-block h-6 w-16 animate-pulse motion-reduce:animate-none rounded bg-elevated align-middle"
                aria-hidden="true"
              />
              <template v-else-if="rangeSelected">
                {{ chartsError ? '-' : formatNumber(rangeSummary.requests) }}
              </template>
              <template v-else>
                {{ formatNumber(stats.today_requests) }}
              </template>
            </template>
            <template v-if="rangeSelected" #badge>
              <UBadge color="primary" variant="subtle" size="xs">{{ selectedRangeShortLabel }}</UBadge>
            </template>
            <template #sub>
              <div v-if="rangeSelected" class="flex flex-wrap items-center gap-x-2.5 gap-y-0.5">
                <span>{{ t('admin.dashboard.todayShort') }}: <span class="font-medium text-toned">{{ formatNumber(stats.today_requests) }}</span></span>
                <span>{{ t('common.total') }}: <span class="font-medium text-highlighted">{{ formatNumber(stats.total_requests) }}</span></span>
              </div>
              <template v-else>
                {{ t('common.total') }}: <span class="font-medium text-highlighted">{{ formatNumber(stats.total_requests) }}</span>
              </template>
            </template>
          </DashboardStat>
          <DashboardStat icon="i-kubai-users" :title="t('admin.dashboard.users')" :value="formatNumber(stats.total_users)" :class="corner(3)">
            <template #badge>
              <UBadge :color="stats.today_new_users > 0 ? 'success' : 'neutral'" variant="subtle" size="xs" :title="t('admin.dashboard.newUsersToday')">+{{ stats.today_new_users }}</UBadge>
            </template>
            <template v-if="stats.active_users > 0" #sub>
              {{ t('admin.dashboard.activeUsers') }}: <span class="font-medium text-highlighted">{{ formatNumber(stats.active_users) }}</span>
            </template>
          </DashboardStat>

          <DashboardStat
            icon="i-kubai-cube"
            :title="rangeSelected ? t('admin.dashboard.rangeTokens') : t('admin.dashboard.todayTokens')"
            :class="corner(4)"
            data-testid="admin-stat-tokens"
          >
            <template #value>
              <span
                v-if="rangeSelected && rangeKpiLoading"
                class="inline-block h-6 w-20 animate-pulse motion-reduce:animate-none rounded bg-elevated align-middle"
                aria-hidden="true"
              />
              <template v-else-if="rangeSelected">
                {{ chartsError ? '-' : formatTokens(rangeSummary.total_tokens) }}
              </template>
              <template v-else>
                {{ formatTokens(stats.today_tokens) }}
              </template>
            </template>
            <template v-if="rangeSelected" #badge>
              <UBadge color="primary" variant="subtle" size="xs">{{ selectedRangeShortLabel }}</UBadge>
            </template>
            <template #sub>
              <div v-if="rangeSelected && (rangeKpiLoading || chartsError)" class="text-dimmed">-</div>
              <div v-else-if="rangeSelected" class="flex flex-wrap items-center gap-x-2.5 gap-y-1">
                <span class="inline-flex items-baseline gap-1">{{ t('admin.dashboard.actual') }} <span class="font-medium text-highlighted">${{ formatCost(rangeSummary.actual_cost) }}</span></span>
                <span class="inline-flex items-baseline gap-1">{{ t('admin.dashboard.accountCost') }} <span class="font-medium text-toned">${{ formatCost(rangeSummary.account_cost) }}</span></span>
                <span class="inline-flex items-baseline gap-1 text-dimmed">{{ t('admin.dashboard.standard') }} ${{ formatCost(rangeSummary.cost) }}</span>
              </div>
              <div v-else class="flex flex-wrap items-center gap-x-2.5 gap-y-1">
                <span class="inline-flex items-baseline gap-1">{{ t('admin.dashboard.actual') }} <span class="font-medium text-highlighted">${{ formatCost(stats.today_actual_cost) }}</span></span>
                <span class="inline-flex items-baseline gap-1">{{ t('admin.dashboard.accountCost') }} <span class="font-medium text-toned">${{ formatCost(stats.today_account_cost) }}</span></span>
                <span class="inline-flex items-baseline gap-1 text-dimmed">{{ t('admin.dashboard.standard') }} ${{ formatCost(stats.today_cost) }}</span>
              </div>
            </template>
          </DashboardStat>

          <DashboardStat icon="i-kubai-database" :title="t('admin.dashboard.totalTokens')" :value="formatTokens(stats.total_tokens)" :class="corner(5)">
            <template #sub>
              <div class="flex flex-wrap items-center gap-x-2.5 gap-y-1">
                <span class="inline-flex items-baseline gap-1">{{ t('admin.dashboard.actual') }} <span class="font-medium text-highlighted">${{ formatCost(stats.total_actual_cost) }}</span></span>
                <span class="inline-flex items-baseline gap-1">{{ t('admin.dashboard.accountCost') }} <span class="font-medium text-toned">${{ formatCost(stats.total_account_cost) }}</span></span>
                <span class="inline-flex items-baseline gap-1 text-dimmed">{{ t('admin.dashboard.standard') }} ${{ formatCost(stats.total_cost) }}</span>
              </div>
            </template>
          </DashboardStat>

          <DashboardStat icon="i-kubai-zap" :title="t('admin.dashboard.performance')" :class="corner(6)">
            <template #value>{{ formatTokens(stats.rpm) }} <span class="text-sm font-normal text-muted">RPM</span></template>
            <template #sub>
              <div class="flex flex-wrap items-center gap-x-2 gap-y-0.5">
                <span><span class="font-medium text-highlighted">{{ formatTokens(stats.tpm) }}</span> TPM</span>
                <span v-if="stats.average_duration_ms > 0" class="text-dimmed">· {{ formatDuration(stats.average_duration_ms) }}</span>
              </div>
            </template>
          </DashboardStat>
          <!-- 余额卡：上面是有余额用户的总余额，下面是这些用户的数量。 -->
          <DashboardStat icon="i-kubai-wallet" :title="t('admin.dashboard.usersWithBalance')" :value="formatCost(stats.users_with_balance_total)" :class="corner(7)">
            <template #sub><span class="font-medium text-toned">{{ stats.users_with_balance }}</span> {{ t('admin.dashboard.usersWithBalanceUnit') }}</template>
          </DashboardStat>
        </UPageGrid>

        <!-- Quick Management Command Grid -->
        <section v-if="quickLinks.length" class="space-y-3" :aria-label="t('admin.dashboard.quickActions')" data-testid="admin-quick-actions">
          <div class="flex flex-wrap items-baseline justify-between gap-2 px-0.5">
            <h2 class="text-xs font-medium text-muted">
              {{ t('admin.dashboard.quickActions') }}
            </h2>
            <span class="hidden text-xs text-muted sm:inline">
              {{ t('dashboard.adminWorkbench.quickHint') }}
            </span>
          </div>
          <DashboardQuickLinks :items="quickLinks" :label="t('admin.dashboard.quickActions')" />
        </section>

        <!-- #1237/#1236: Cached Upstream Balance & Anomalies Summary (non-observer admins only) -->
        <section
          v-if="showUpstreamBalanceCard && upstreamOverview"
          class="rounded-xl bg-default p-4 ring-1 ring-default sm:p-5"
          data-testid="admin-dashboard-upstream-balance"
          :aria-label="t('admin.dashboard.upstreamBalance.title')"
        >
          <div class="flex flex-wrap items-start justify-between gap-3">
            <div class="min-w-0">
              <div class="flex flex-wrap items-center gap-2">
                <UIcon name="i-kubai-wallet" class="size-4 shrink-0 text-primary" aria-hidden="true" />
                <h2 class="text-sm font-semibold text-highlighted">
                  {{ t('admin.dashboard.upstreamBalance.title') }}
                </h2>
                <span class="text-xs tabular-nums text-muted">
                  {{ t('admin.dashboard.upstreamBalance.withBalanceCount', { count: upstreamOverview.with_balance }) }}
                </span>
                <UBadge
                  v-if="upstreamOverview.unique_wallets != null && upstreamOverview.unique_wallets > 0 && upstreamOverview.unique_wallets < upstreamOverview.with_balance"
                  color="primary"
                  variant="subtle"
                  size="xs"
                  class="rounded-sm tabular-nums"
                  data-testid="admin-dashboard-upstream-unique-badge"
                >
                  {{ t('admin.dashboard.upstreamBalance.uniqueUpstreamsCount', { count: upstreamOverview.unique_wallets }) }}
                </UBadge>
              </div>
              <p class="mt-1 text-xs text-muted">
                {{ t('admin.dashboard.upstreamBalance.subtitle') }}
              </p>
            </div>
            <div class="flex flex-wrap items-center gap-1.5">
              <UButton
                v-if="upstreamOverview.failed > 0 || upstreamOverview.open_alerts > 0 || upstreamOverview.rate_changes_24h > 0"
                size="xs"
                color="error"
                variant="soft"
                trailing-icon="i-kubai-arrow-right"
                :to="{ path: '/admin/accounts', query: { status: 'anomalous' } }"
                data-testid="admin-dashboard-upstream-anomalies-btn"
              >
                {{ t('admin.dashboard.upstreamBalance.viewAnomalies') }}
              </UButton>
              <UButton
                size="xs"
                :color="(upstreamOverview.failed > 0 || upstreamOverview.open_alerts > 0 || upstreamOverview.rate_changes_24h > 0) ? 'neutral' : 'primary'"
                variant="ghost"
                trailing-icon="i-kubai-arrow-right"
                :to="{ path: '/admin/accounts', query: { has_upstream_balance: '1' } }"
                data-testid="admin-dashboard-upstream-accounts-btn"
              >
                {{ t('admin.dashboard.upstreamBalance.viewAccounts') }}
              </UButton>
              <UButton
                size="xs"
                color="neutral"
                variant="ghost"
                trailing-icon="i-kubai-external-link"
                to="/admin/accounts/upstream-ops"
                data-testid="admin-dashboard-upstream-monitor-btn"
              >
                {{ t('admin.dashboard.upstreamBalance.viewMonitor') }}
              </UButton>
            </div>
          </div>

          <div
            v-if="upstreamOverview.currencies.length > 0"
            class="mt-4 grid grid-cols-2 gap-3 sm:grid-cols-4"
            data-testid="admin-dashboard-upstream-currencies"
          >
            <RouterLink
              v-for="item in upstreamOverview.currencies"
              :key="item.unit"
              :to="{ path: '/admin/accounts', query: { has_upstream_balance: '1' } }"
              class="flex min-w-0 flex-col rounded-lg border border-default/80 bg-muted/40 px-3 py-3 transition-colors hover:bg-muted/75"
            >
              <span class="text-[11px] font-medium uppercase tracking-[0.04em] text-muted">{{ item.unit || 'USD' }}</span>
              <span class="mt-1 text-xl font-semibold tracking-tight tabular-nums text-highlighted break-words">
                {{ formatUpstreamCurrency(item.unit, item.total) }}
              </span>
              <span class="mt-1 text-xs tabular-nums text-muted">
                {{ item.unique_wallets != null && item.unique_wallets > 0 && item.unique_wallets < item.accounts
                  ? t('admin.dashboard.upstreamBalance.dedupedBalanceCount', { upstreams: item.unique_wallets, accounts: item.accounts })
                  : t('admin.dashboard.upstreamBalance.withBalanceCount', { count: item.accounts }) }}
              </span>
            </RouterLink>
          </div>
          <p v-else class="mt-3 text-xs text-muted">
            {{ t('admin.dashboard.upstreamBalance.noBalanceData') }}
          </p>

          <div class="mt-3 flex flex-wrap items-center gap-2 border-t border-default/70 pt-3">
            <span class="text-xs font-medium tabular-nums text-muted">
              {{ t('admin.dashboard.upstreamBalance.healthyCount', { count: upstreamOverview.healthy }) }}
            </span>
            <UBadge v-if="upstreamOverview.stale > 0" color="warning" variant="subtle" size="xs" class="rounded-sm tabular-nums">
              {{ t('admin.dashboard.upstreamBalance.staleCount', { count: upstreamOverview.stale }) }}
            </UBadge>
            <RouterLink
              v-if="upstreamOverview.failed > 0"
              :to="{ path: '/admin/accounts', query: { status: 'rate_probe_failed' } }"
              class="inline-flex"
            >
              <UBadge color="error" variant="subtle" size="xs" class="rounded-sm tabular-nums">
                {{ t('admin.dashboard.upstreamBalance.failedCount', { count: upstreamOverview.failed }) }}
              </UBadge>
            </RouterLink>
            <RouterLink
              v-if="upstreamOverview.open_alerts > 0"
              to="/admin/accounts/upstream-ops"
              class="inline-flex"
            >
              <UBadge color="error" variant="subtle" size="xs" class="rounded-sm tabular-nums">
                {{ t('admin.dashboard.upstreamBalance.openAlertsCount', { count: upstreamOverview.open_alerts }) }}
              </UBadge>
            </RouterLink>
            <RouterLink
              v-if="upstreamOverview.rate_changes_24h > 0"
              to="/admin/accounts/upstream-ops"
              class="inline-flex"
            >
              <UBadge color="warning" variant="subtle" size="xs" class="rounded-sm tabular-nums">
                {{ t('admin.dashboard.upstreamBalance.rateChanges24h', { count: upstreamOverview.rate_changes_24h }) }}
              </UBadge>
            </RouterLink>
          </div>
        </section>

        <!-- Charts: trend first (HomeChart), then the model table, then the per-user trend -->
        <DashboardChartCard
          class="admin-trend-card"
          :title="t('admin.dashboard.tokenUsageTrend')"
          :value="showChartsLoading || chartsError ? '-' : formatTokens(trendTotalTokens)"
        >
          <template #subtitle>
            <span class="tabular-nums">{{ formattedSelectedRange }}</span>
          </template>
          <div class="admin-chart-body px-3 pb-4 pt-4 sm:px-5">
            <p v-if="chartsError" role="alert" class="py-12 text-center text-sm text-muted">
              {{ t('admin.dashboard.failedToLoad') }}
            </p>
            <TokenUsageTrend v-else bare :trend-data="trendData" :loading="showChartsLoading" />
          </div>
        </DashboardChartCard>

        <ModelDistributionChart
          class="admin-model-card"
          :model-stats="modelStats"
          :enable-ranking-view="true"
          :ranking-items="rankingItems"
          :ranking-total-actual-cost="rankingTotalActualCost"
          :ranking-total-requests="rankingTotalRequests"
          :ranking-total-tokens="rankingTotalTokens"
          :loading="showChartsLoading"
          :model-stats-error="chartsError"
          :ranking-loading="showRankingLoading"
          :ranking-error="rankingError"
          :start-date="startDate"
          :end-date="endDate"
          @ranking-click="goToUserUsage"
        />

        <!-- User Usage Trend (Top 12) -->
        <DashboardChartCard
          :title="`${t('admin.dashboard.recentUsage')} (Top 12)`"
          :value="showUserTrendLoading || userTrendError ? '-' : formatTokens(userTrendTotalTokens)"
        >
          <template #subtitle>
            <span class="tabular-nums">{{ formattedSelectedRange }}</span>
          </template>
          <div class="px-3 pb-4 pt-4 sm:px-5">
            <div v-if="showUserTrendLoading" class="h-64 w-full animate-pulse motion-reduce:animate-none rounded-lg bg-elevated/60 ring ring-default sm:h-72" role="status" :aria-label="t('common.loading')"></div>
            <p v-else-if="userTrendError" role="alert" class="flex h-64 items-center justify-center text-sm text-muted sm:h-72">
              {{ t('admin.dashboard.failedToLoad') }}
            </p>
            <template v-else-if="userTrendChartData">
              <div
                class="admin-user-trend-legend mb-3 flex flex-nowrap items-center gap-1 overflow-x-auto pb-1 sm:flex-wrap sm:overflow-visible sm:pb-0"
                data-testid="admin-user-trend-legend"
                @mouseleave="hoveredUserTrendId = null"
              >
                <button
                  v-for="series in userTrendSeriesMeta"
                  :key="series.userId"
                  type="button"
                  :aria-pressed="!hiddenUserTrendIds.has(series.userId)"
                  :title="`${series.name}: ${formatTokens(series.totalTokens)}`"
                  class="inline-flex shrink-0 max-w-[10.5rem] items-center gap-1.5 rounded-md border border-transparent px-2 py-1 text-xs font-medium transition-colors focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-primary"
                  :class="hiddenUserTrendIds.has(series.userId)
                    ? 'text-dimmed line-through opacity-55'
                    : hoveredUserTrendId === series.userId
                      ? 'bg-elevated text-highlighted'
                      : 'text-toned [@media(hover:hover)_and_(pointer:fine)]:hover:bg-elevated/70 [@media(hover:hover)_and_(pointer:fine)]:hover:text-highlighted'"
                  @mouseenter="hoveredUserTrendId = series.userId"
                  @focus="hoveredUserTrendId = series.userId"
                  @blur="hoveredUserTrendId = null"
                  @click="toggleUserTrendSeries(series.userId)"
                >
                  <span
                    class="size-2 shrink-0 rounded-full"
                    aria-hidden="true"
                    :style="{ backgroundColor: series.color }"
                  />
                  <span class="truncate">{{ series.name }}</span>
                </button>
              </div>
              <div class="h-64 sm:h-72">
                <Line :data="userTrendChartData" :options="lineOptions" />
              </div>
            </template>
            <div v-else class="flex h-64 items-center justify-center text-sm text-muted sm:h-72">
              {{ t('admin.dashboard.noDataAvailable') }}
            </div>
          </div>
        </DashboardChartCard>
      </template>
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { ref, computed, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRouter } from 'vue-router'

const { t } = useI18n()
import { adminAPI } from '@/api/admin'
import { getOverview as getUpstreamMonitorOverview, type UpstreamMonitorOverview } from '@/api/admin/upstreamMonitor'
import type {
  DashboardStats,
  TrendDataPoint,
  ModelStat,
  UserUsageTrendPoint,
  UserSpendingRankingItem
} from '@/types'
import AppLayout from '@/components/layout/AppLayout.vue'
import ModelDistributionChart from '@/components/charts/ModelDistributionChart.vue'
import TokenUsageTrend from '@/components/charts/TokenUsageTrend.vue'
import DashboardToolbar from '@/components/dashboard/DashboardToolbar.vue'
import DashboardStat from '@/components/dashboard/DashboardStat.vue'
import DashboardChartCard from '@/components/dashboard/DashboardChartCard.vue'
import DashboardQuickLinks from '@/components/dashboard/DashboardQuickLinks.vue'
import { statCorners, statGridClass, type DashboardQuickLink } from '@/components/dashboard/dashboardUi'
import { useBatchImageAccess } from '@/composables/useBatchImageAccess'
import { chartTooltipStyle, createCompactTimeTickCallback, useChartTheme } from '@/components/charts/chartTheme'
import { useAuthStore } from '@/stores/auth'
import { useAdminSettingsStore } from '@/stores/adminSettings'
import { useTicketNotificationStore } from '@/stores/ticketNotifications'
import { getViewCache, getViewCacheGeneration, isViewCacheGenerationCurrent, setViewCache } from '@/utils/viewCache'
import { useDelayedLoading } from '@/composables/useDelayedLoading'

import {
  Chart as ChartJS,
  CategoryScale,
  LinearScale,
  PointElement,
  LineElement,
  Tooltip,
  Legend,
  Filler
} from 'chart.js'
import { Line } from 'vue-chartjs'

// Register Chart.js components
ChartJS.register(
  CategoryScale,
  LinearScale,
  PointElement,
  LineElement,
  Tooltip,
  Legend,
  Filler
)

const router = useRouter()
const authStore = useAuthStore()
const adminSettingsStore = useAdminSettingsStore()
const ticketNotificationStore = useTicketNotificationStore()
const { canUseBatchImage, refreshBatchImageAccess } = useBatchImageAccess()
interface AdminDashboardCache {
  stats: DashboardStats
  upstreamOverview?: UpstreamMonitorOverview | null
  trend?: TrendDataPoint[]
  models?: ModelStat[]
  userTrend?: UserUsageTrendPoint[]
  ranking?: {
    items: UserSpendingRankingItem[]
    total_actual_cost: number
    total_requests: number
    total_tokens: number
  }
  rangeKey?: string
}

const DASHBOARD_CACHE_KEY = 'admin:dashboard:init'

// Helper function to format date in local timezone
const formatLocalDate = (date: Date): string => {
  return `${date.getFullYear()}-${String(date.getMonth() + 1).padStart(2, '0')}-${String(date.getDate()).padStart(2, '0')}`
}

const getLast24HoursRangeDates = (): { start: string; end: string } => {
  const end = new Date()
  const start = new Date(end.getTime() - 24 * 60 * 60 * 1000)
  return {
    start: formatLocalDate(start),
    end: formatLocalDate(end)
  }
}

// Date range
const toolbarRef = ref<InstanceType<typeof DashboardToolbar> | null>(null)
const granularity = ref<'day' | 'hour'>('hour')
const defaultRange = getLast24HoursRangeDates()
const startDate = ref(defaultRange.start)
const endDate = ref(defaultRange.end)
const rangeSelected = ref(false)
const selectedPreset = ref<string | null>('last24Hours')
const defaultRangeKey = `${defaultRange.start}|${defaultRange.end}|hour`

const cachedDashboard = getViewCache<AdminDashboardCache>(DASHBOARD_CACHE_KEY)
const cachedRangeMatches = Boolean(
  cachedDashboard && (!cachedDashboard.rangeKey || cachedDashboard.rangeKey === defaultRangeKey)
)

const stats = ref<DashboardStats | null>(cachedDashboard?.stats ?? null)
const upstreamOverview = ref<UpstreamMonitorOverview | null>(
  authStore.isAdminObserver ? null : (cachedDashboard?.upstreamOverview ?? null)
)
const showUpstreamBalanceCard = computed(() => {
  if (authStore.isAdminObserver || !upstreamOverview.value) return false
  const ov = upstreamOverview.value
  return (
    ov.with_balance > 0 ||
    ov.currencies.length > 0 ||
    ov.failed > 0 ||
    ov.stale > 0 ||
    ov.open_alerts > 0 ||
    ov.rate_changes_24h > 0
  )
})
const manualRefreshing = ref(false)
const loading = ref(false)
const dashboardError = ref(false)
const chartsLoading = ref(false)
const chartsError = ref(false)
const userTrendLoading = ref(false)
const userTrendError = ref(false)
const rankingLoading = ref(false)
const rankingError = ref(false)

const isDashboardRefreshing = computed(
  () => manualRefreshing.value || loading.value || chartsLoading.value || userTrendLoading.value || rankingLoading.value
)
// Only show pulse placeholders when switching to a new range without data yet;
// manual refresh keeps the current range numbers visible until fresh values land.
const rangeKpiLoading = computed(() => chartsLoading.value && !hasChartsData.value)

const PRESET_LABEL_KEYS: Record<string, string> = {
  today: 'dates.today',
  yesterday: 'dates.yesterday',
  last24Hours: 'dates.last24Hours',
  '7days': 'dates.last7Days',
  '14days': 'dates.last14Days',
  '30days': 'dates.last30Days',
  thisMonth: 'dates.thisMonth',
  lastMonth: 'dates.lastMonth'
}

const selectedPresetLabel = computed(() => {
  const key = selectedPreset.value ? PRESET_LABEL_KEYS[selectedPreset.value] : ''
  return key ? t(key) : ''
})

const formattedSelectedRange = computed(() => {
  if (!startDate.value && !endDate.value) return ''
  if (startDate.value === endDate.value) return startDate.value
  return `${startDate.value} ~ ${endDate.value}`
})

const formatCompactDate = (value: string): string => {
  const match = /^\d{4}-(\d{2})-(\d{2})/.exec(value || '')
  return match ? `${match[1]}/${match[2]}` : value
}

const selectedRangeShortLabel = computed(() => {
  if (selectedPresetLabel.value) return selectedPresetLabel.value
  if (!startDate.value && !endDate.value) return ''
  if (startDate.value === endDate.value) return formatCompactDate(startDate.value)
  return `${formatCompactDate(startDate.value)}-${formatCompactDate(endDate.value)}`
})

// Chart data
const trendData = ref<TrendDataPoint[]>(cachedRangeMatches ? (cachedDashboard?.trend ?? []) : [])
const modelStats = ref<ModelStat[]>(cachedRangeMatches ? (cachedDashboard?.models ?? []) : [])
const userTrend = ref<UserUsageTrendPoint[]>(cachedRangeMatches ? (cachedDashboard?.userTrend ?? []) : [])
const rankingItems = ref<UserSpendingRankingItem[]>(cachedRangeMatches ? (cachedDashboard?.ranking?.items ?? []) : [])
const rankingTotalActualCost = ref(cachedRangeMatches ? (cachedDashboard?.ranking?.total_actual_cost ?? 0) : 0)
const rankingTotalRequests = ref(cachedRangeMatches ? (cachedDashboard?.ranking?.total_requests ?? 0) : 0)
const rankingTotalTokens = ref(cachedRangeMatches ? (cachedDashboard?.ranking?.total_tokens ?? 0) : 0)
const hasChartsData = ref(Boolean(cachedRangeMatches && cachedDashboard?.trend !== undefined && cachedDashboard?.models !== undefined))
const hasUserTrendData = ref(Boolean(cachedRangeMatches && cachedDashboard?.userTrend !== undefined))
const hasRankingData = ref(Boolean(cachedRangeMatches && cachedDashboard?.ranking !== undefined))

const showInitialSkeleton = useDelayedLoading(loading, {
  delayMs: 180,
  hasData: () => Boolean(stats.value)
})
const showChartsLoading = useDelayedLoading(chartsLoading, {
  delayMs: 180,
  hasData: () => hasChartsData.value
})
const showUserTrendLoading = useDelayedLoading(userTrendLoading, {
  delayMs: 180,
  hasData: () => hasUserTrendData.value
})
const showRankingLoading = useDelayedLoading(rankingLoading, {
  delayMs: 180,
  hasData: () => hasRankingData.value
})

let overviewLoadSeq = 0
let upstreamOverviewSeq = 0
let chartLoadSeq = 0
let usersTrendLoadSeq = 0
let rankingLoadSeq = 0
const rankingLimit = 12

const persistDashboardCache = (
  cacheGen: number,
  patch: Partial<AdminDashboardCache>,
  sectionRangeKey?: string
) => {
  if (!isViewCacheGenerationCurrent(cacheGen)) return
  const existing = getViewCache<AdminDashboardCache>(DASHBOARD_CACHE_KEY)
  const nextStats = patch.stats ?? stats.value ?? existing?.stats
  if (!nextStats) return

  const existingMatchesDefault = Boolean(
    existing && (!existing.rangeKey || existing.rangeKey === defaultRangeKey)
  )
  const next: AdminDashboardCache = existingMatchesDefault
    ? { ...existing!, stats: nextStats }
    : { stats: nextStats }

  if (!authStore.isAdminObserver && patch.upstreamOverview !== undefined) {
    next.upstreamOverview = patch.upstreamOverview
  }

  if (sectionRangeKey !== undefined) {
    if (sectionRangeKey !== defaultRangeKey) return
    next.rangeKey = defaultRangeKey
    if (patch.trend !== undefined) next.trend = patch.trend
    if (patch.models !== undefined) next.models = patch.models
    if (patch.userTrend !== undefined) next.userTrend = patch.userTrend
    if (patch.ranking !== undefined) next.ranking = patch.ranking
  }

  setViewCache(DASHBOARD_CACHE_KEY, next, { generation: cacheGen })
}

// Granularity options for the toolbar select
const granularityOptions = computed(() => [
  { value: 'day', label: t('admin.dashboard.day') },
  { value: 'hour', label: t('admin.dashboard.hour') }
])

const setGranularity = (value: string) => {
  granularity.value = value === 'day' ? 'day' : 'hour'
}

// Eight stat tiles, two rows of four
const corner = (index: number) => statCorners(index, 8)

const accountHealthRate = computed(() => {
  const total = toFiniteNumber(stats.value?.total_accounts)
  if (total <= 0) return 0
  const normal = toFiniteNumber(stats.value?.normal_accounts)
  return Math.min(100, Math.max(0, Math.round((normal / total) * 100)))
})

const accountPoolHealthy = computed(() => {
  const s = stats.value
  if (!s || s.total_accounts <= 0) return false
  return s.error_accounts === 0 && s.ratelimit_accounts === 0 && s.overload_accounts === 0 && s.normal_accounts >= s.total_accounts
})

const accountPoolTone = computed<'default' | 'success' | 'warning' | 'error'>(() => {
  const s = stats.value
  if (!s || s.total_accounts <= 0) return 'default'
  if (s.error_accounts > 0) return 'error'
  if (s.ratelimit_accounts > 0 || s.overload_accounts > 0) return 'warning'
  return 'success'
})

const accountHealthBarClass = computed(() => {
  if (accountPoolTone.value === 'error') return 'bg-error'
  if (accountPoolTone.value === 'warning') return 'bg-warning'
  return 'bg-success'
})

const accountHealthTextClass = computed(() => {
  if (accountPoolTone.value === 'error') return 'text-error'
  if (accountPoolTone.value === 'warning') return 'text-warning'
  return 'text-success'
})

const quickLinks = computed<DashboardQuickLink[]>(() => {
  if (authStore.isAdminObserver) {
    return [
      {
        label: t('dashboard.adminWorkbench.usageTitle'),
        description: t('dashboard.adminWorkbench.usageDesc'),
        to: '/admin/usage',
        icon: 'i-kubai-chart-column-increasing',
      },
    ]
  }

  const links: DashboardQuickLink[] = []
  if (!authStore.isSimpleMode) {
    links.push({
      label: t('dashboard.adminWorkbench.usersTitle'),
      description: t('admin.dashboard.viewUserAccounts'),
      to: '/admin/users',
      icon: 'i-kubai-users',
    })
  }

  const errorAccounts = stats.value?.error_accounts ?? 0
  links.push(
    {
      label: t('dashboard.adminWorkbench.accountsTitle'),
      description: t('admin.dashboard.configureAiAccounts'),
      to: '/admin/accounts',
      icon: 'i-kubai-server',
      ...(errorAccounts > 0
        ? { badge: t('dashboard.adminWorkbench.accountsErrorsBadge', { count: errorAccounts }), badgeColor: 'error' as const }
        : {}),
    },
    {
      label: t('dashboard.adminWorkbench.groupsTitle'),
      description: t('admin.dashboard.groupPricingDesc'),
      to: '/admin/groups',
      icon: 'i-kubai-layout-grid',
    },
    {
      label: t('dashboard.adminWorkbench.opsCenterTitle'),
      description: t('dashboard.adminWorkbench.opsCenterDesc'),
      to: '/admin/ops-center',
      icon: 'i-kubai-gauge',
    },
  )

  if (!authStore.isSimpleMode && adminSettingsStore.paymentEnabled) {
    links.push({
      label: t('dashboard.adminWorkbench.ordersTitle'),
      description: t('dashboard.adminWorkbench.ordersDesc'),
      to: '/admin/orders',
      icon: 'i-kubai-receipt',
    })
  }

  const unreadTickets = ticketNotificationStore.unreadFor('admin') ?? 0
  links.push(
    {
      label: t('dashboard.adminWorkbench.ticketsTitle'),
      description: t('dashboard.adminWorkbench.ticketsDesc'),
      to: '/admin/tickets',
      icon: 'i-kubai-lifebuoy',
      ...(unreadTickets > 0
        ? { badge: unreadTickets > 99 ? '99+' : unreadTickets, badgeColor: 'warning' as const }
        : {}),
    },
    {
      label: t('dashboard.adminWorkbench.settingsTitle'),
      description: t('admin.dashboard.configureSystem'),
      to: '/admin/settings',
      icon: 'i-kubai-sliders',
    },
  )

  if (canUseBatchImage.value) {
    links.push({
      label: t('admin.dashboard.batchImage'),
      description: t('admin.dashboard.batchImageDesc'),
      to: '/batch-image',
      icon: 'i-kubai-sparkles',
    })
  }

  return links
})

// Chart header numbers: tokens over the chosen range
const trendTotalTokens = computed(() =>
  trendData.value.reduce((sum, point) => sum + toFiniteNumber(point.total_tokens), 0)
)
const userTrendTotalTokens = computed(() =>
  userTrend.value.reduce((sum, point) => sum + toFiniteNumber(point.tokens), 0)
)

// Selected range KPI totals derived from rollup-backed trend & model stats (zero extra SQL queries)
const rangeSummary = computed(() => {
  const useTrend = trendData.value.length > 0
  const source = useTrend ? trendData.value : modelStats.value
  return {
    requests: source.reduce((sum, item) => sum + toFiniteNumber(item.requests), 0),
    total_tokens: source.reduce((sum, item) => sum + toFiniteNumber(item.total_tokens), 0),
    cost: source.reduce((sum, item) => sum + toFiniteNumber(item.cost), 0),
    actual_cost: source.reduce((sum, item) => sum + toFiniteNumber(item.actual_cost), 0),
    account_cost: modelStats.value.reduce((sum, item) => sum + toFiniteNumber(item.account_cost), 0)
  }
})

// Chart palette & tooltip follow the active site theme (light / dark + Appearance)
const chartTheme = useChartTheme()
const hoveredUserTrendId = ref<number | null>(null)
const hiddenUserTrendIds = ref<Set<number>>(new Set())

const toggleUserTrendSeries = (userId: number) => {
  const next = new Set(hiddenUserTrendIds.value)
  if (next.has(userId)) next.delete(userId)
  else next.add(userId)
  hiddenUserTrendIds.value = next
}

const getUserTrendDisplayName = (point: UserUsageTrendPoint): string => {
  const username = point.username?.trim()
  if (username) return username
  const email = point.email?.trim()
  if (email) return email
  return t('admin.redeem.userPrefix', { id: point.user_id })
}

const userTrendPrepared = computed(() => {
  if (!userTrend.value?.length) return null

  // Group by user_id to avoid merging different users with the same display name
  const userGroups = new Map<number, { userId: number; name: string; totalTokens: number; data: Map<string, number> }>()
  const allDates = new Set<string>()

  userTrend.value.forEach((point) => {
    allDates.add(point.date)
    const key = point.user_id
    const tokens = toFiniteNumber(point.tokens)
    let entry = userGroups.get(key)
    if (!entry) {
      entry = { userId: key, name: getUserTrendDisplayName(point), totalTokens: 0, data: new Map() }
      userGroups.set(key, entry)
    }
    entry.totalTokens += tokens
    entry.data.set(point.date, (entry.data.get(point.date) || 0) + tokens)
  })

  const sortedDates = Array.from(allDates).sort()
  const sortedGroups = Array.from(userGroups.values()).sort((a, b) => b.totalTokens - a.totalTokens)
  return { sortedDates, sortedGroups }
})

const userTrendSeriesMeta = computed(() => {
  const prepared = userTrendPrepared.value
  if (!prepared) return []
  const colors = chartTheme.value.categorical
  return prepared.sortedGroups.map((group, idx) => ({
    userId: group.userId,
    name: group.name,
    totalTokens: group.totalTokens,
    color: colors[idx % colors.length]
  }))
})

// Line chart options (for user trend chart)
const lineOptions = computed(() => {
  const labels = userTrendPrepared.value?.sortedDates ?? []
  return {
    animation: false as const,
    transitions: {
      active: {
        animation: {
          duration: 0
        }
      }
    },
    responsive: true,
    maintainAspectRatio: false,
    interaction: {
      intersect: false,
      mode: 'index' as const
    },
    plugins: {
      legend: {
        display: false
      },
      tooltip: {
        ...chartTooltipStyle(chartTheme.value),
        itemSort: (a: any, b: any) => {
          const aValue = typeof a?.raw === 'number' ? a.raw : Number(a?.parsed?.y ?? 0)
          const bValue = typeof b?.raw === 'number' ? b.raw : Number(b?.parsed?.y ?? 0)
          return bValue - aValue
        },
        callbacks: {
          title: (items: any) => {
            const idx = items[0]?.dataIndex
            return idx !== undefined && labels[idx] ? labels[idx] : ''
          },
          label: (context: any) => {
            return `${context.dataset.label}: ${formatTokens(context.raw)}`
          }
        }
      }
    },
    scales: {
      x: {
        border: { display: false },
        grid: {
          display: false
        },
        ticks: {
          color: chartTheme.value.text,
          maxRotation: 0,
          minRotation: 0,
          autoSkip: true,
          autoSkipPadding: 16,
          maxTicksLimit: 8,
          padding: 6,
          font: {
            size: 11
          },
          callback: createCompactTimeTickCallback(labels)
        }
      },
      y: {
        beginAtZero: true,
        border: { display: false },
        grid: {
          color: chartTheme.value.grid,
          drawTicks: false
        },
        ticks: {
          color: chartTheme.value.text,
          maxTicksLimit: 5,
          padding: 8,
          font: {
            size: 11
          },
          callback: (value: string | number) => formatTokens(Number(value))
        }
      }
    }
  }
})

// User trend chart data
const userTrendChartData = computed(() => {
  const prepared = userTrendPrepared.value
  if (!prepared) return null

  const { sortedDates, sortedGroups } = prepared
  const colors = chartTheme.value.categorical
  const surface = chartTheme.value.surface
  const hoveredId = hoveredUserTrendId.value
  const hiddenIds = hiddenUserTrendIds.value
  const hasFocus = hoveredId !== null && !hiddenIds.has(hoveredId)
  const singlePoint = sortedDates.length <= 1

  const datasets = sortedGroups.map((group, idx) => {
    const baseColor = colors[idx % colors.length]
    const isFocused = hasFocus && hoveredId === group.userId
    const isDimmed = hasFocus && hoveredId !== group.userId
    const strokeColor = isDimmed ? `${baseColor}38` : baseColor

    return {
      label: group.name,
      data: sortedDates.map((date) => group.data.get(date) || 0),
      hidden: hiddenIds.has(group.userId),
      borderColor: strokeColor,
      backgroundColor: baseColor,
      borderWidth: isFocused ? 2.6 : isDimmed ? 1.25 : 1.85,
      pointRadius: singlePoint ? 3.5 : 0,
      pointHoverRadius: 4.5,
      pointHitRadius: 12,
      pointHoverBackgroundColor: baseColor,
      pointHoverBorderColor: surface,
      pointHoverBorderWidth: 2,
      fill: false,
      tension: 0.35,
      cubicInterpolationMode: 'monotone' as const,
      order: isFocused ? 0 : idx + 1
    }
  })

  return {
    labels: sortedDates,
    datasets
  }
})

// Format helpers
const formatTokens = (value: number | undefined): string => {
  if (value === undefined || value === null) return '0'
  if (value >= 1_000_000_000) {
    return `${(value / 1_000_000_000).toFixed(2)}B`
  } else if (value >= 1_000_000) {
    return `${(value / 1_000_000).toFixed(2)}M`
  } else if (value >= 1_000) {
    return `${(value / 1_000).toFixed(2)}K`
  }
  return value.toLocaleString()
}

const toFiniteNumber = (value: unknown): number => {
  const numberValue = Number(value)
  return Number.isFinite(numberValue) ? numberValue : 0
}

const formatNumber = (value: number | null | undefined): string => {
  return toFiniteNumber(value).toLocaleString()
}

const formatCost = (value: number | null | undefined): string => {
  const safeValue = toFiniteNumber(value)
  if (safeValue >= 1000) {
    return (safeValue / 1000).toFixed(2) + 'K'
  } else if (safeValue >= 1) {
    return safeValue.toFixed(2)
  } else if (safeValue >= 0.01) {
    return safeValue.toFixed(3)
  }
  return safeValue.toFixed(4)
}

const formatDuration = (value: number | null | undefined): string => {
  const safeMs = toFiniteNumber(value)
  if (safeMs <= 0) return ''
  if (safeMs >= 1000) return `${(safeMs / 1000).toFixed(2)}s`
  return `${Math.round(safeMs)}ms`
}

const formatUpstreamCurrency = (unit: string, value: number): string => {
  const safe = toFiniteNumber(value)
  const formatted = Math.abs(safe) >= 1000
    ? safe.toLocaleString(undefined, { minimumFractionDigits: 2, maximumFractionDigits: 2 })
    : safe.toFixed(2)
  const upper = (unit || 'USD').trim().toUpperCase()
  if (upper === 'USD') return `$${formatted}`
  if (upper === 'CNY' || upper === 'RMB') return `¥${formatted}`
  if (upper === 'EUR') return `€${formatted}`
  return `${formatted} ${upper}`
}

const goToUserUsage = (item: UserSpendingRankingItem) => {
  void router.push({
    path: '/admin/usage',
    query: {
      user_id: String(item.user_id),
      start_date: startDate.value,
      end_date: endDate.value
    }
  })
}

const goToAccountsStatus = (status: string) => {
  void router.push({
    path: '/admin/accounts',
    query: { status }
  })
}

const invalidateChartSections = () => {
  hasChartsData.value = false
  hasUserTrendData.value = false
  hasRankingData.value = false
  chartsError.value = false
  userTrendError.value = false
  rankingError.value = false
}

// Date range change handler
const onDateRangeChange = (range: {
  startDate: string
  endDate: string
  preset: string | null
}) => {
  if (range.startDate) startDate.value = range.startDate
  if (range.endDate) endDate.value = range.endDate
  selectedPreset.value = range.preset
  rangeSelected.value = true

  // Auto-select granularity based on date range
  const start = new Date(startDate.value)
  const end = new Date(endDate.value)
  const daysDiff = Math.ceil((end.getTime() - start.getTime()) / (1000 * 60 * 60 * 24))

  // If range is 1 day, use hourly granularity
  if (Number.isFinite(daysDiff) && daysDiff <= 1) {
    granularity.value = 'hour'
  } else {
    granularity.value = 'day'
  }

  invalidateChartSections()
  void loadChartData(false)
}

const onGranularityChange = () => {
  hasChartsData.value = false
  hasUserTrendData.value = false
  chartsError.value = false
  userTrendError.value = false
  void loadChartData(false)
}

const resetToDefaultRange = () => {
  const resetRange = toolbarRef.value?.resetToPreset?.('last24Hours') ?? null
  const range = resetRange
    ? { start: resetRange.startDate, end: resetRange.endDate }
    : getLast24HoursRangeDates()
  startDate.value = range.start
  endDate.value = range.end
  granularity.value = 'hour'
  selectedPreset.value = 'last24Hours'
  rangeSelected.value = false
  invalidateChartSections()
  void loadChartData(false)
}

// Load data
const loadDashboardOverview = async (silent = false, forceRefresh = false) => {
  const currentSeq = ++overviewLoadSeq
  const cacheGen = getViewCacheGeneration()
  if (!silent || !stats.value) {
    loading.value = true
  }
  dashboardError.value = false
  try {
    const response = await adminAPI.dashboard.getSnapshotV2({
      include_stats: true,
      include_trend: false,
      include_model_stats: false,
      include_group_stats: false,
      include_users_trend: false,
      ...(forceRefresh ? { refresh: true } : {})
    })
    if (currentSeq !== overviewLoadSeq || !isViewCacheGenerationCurrent(cacheGen)) return false
    if (!response.stats) throw new Error('Missing dashboard overview')
    stats.value = response.stats
    persistDashboardCache(cacheGen, { stats: response.stats })
    return true
  } catch (error) {
    if (currentSeq === overviewLoadSeq && isViewCacheGenerationCurrent(cacheGen)) {
      if (!stats.value) {
        dashboardError.value = true
      }
      console.error('Error loading dashboard overview:', error)
    }
    return false
  } finally {
    if (currentSeq === overviewLoadSeq) loading.value = false
  }
}

const loadDashboardCharts = async (silent = false, forceRefresh = false) => {
  const currentSeq = ++chartLoadSeq
  const cacheGen = getViewCacheGeneration()
  const reqStartDate = startDate.value
  const reqEndDate = endDate.value
  const reqGranularity = granularity.value
  const requestRangeKey = `${reqStartDate}|${reqEndDate}|${reqGranularity}`
  if (!silent || !hasChartsData.value) {
    chartsLoading.value = true
  }
  chartsError.value = false
  try {
    const response = await adminAPI.dashboard.getSnapshotV2({
      start_date: reqStartDate,
      end_date: reqEndDate,
      granularity: reqGranularity,
      include_stats: false,
      include_trend: true,
      include_model_stats: true,
      include_group_stats: false,
      include_users_trend: false,
      ...(forceRefresh ? { refresh: true } : {})
    })
    if (currentSeq !== chartLoadSeq || !isViewCacheGenerationCurrent(cacheGen)) return
    trendData.value = response.trend || []
    modelStats.value = response.models || []
    hasChartsData.value = true
    persistDashboardCache(
      cacheGen,
      { trend: trendData.value, models: modelStats.value },
      requestRangeKey
    )
  } catch (error) {
    if (currentSeq !== chartLoadSeq || !isViewCacheGenerationCurrent(cacheGen)) return
    if (!silent || !hasChartsData.value) {
      chartsError.value = true
      trendData.value = []
      modelStats.value = []
    }
    console.error('Error loading dashboard charts:', error)
  } finally {
    if (currentSeq === chartLoadSeq) chartsLoading.value = false
  }
}

const loadUsersTrend = async (silent = false, forceRefresh = false) => {
  const currentSeq = ++usersTrendLoadSeq
  const cacheGen = getViewCacheGeneration()
  const reqStartDate = startDate.value
  const reqEndDate = endDate.value
  const reqGranularity = granularity.value
  const requestRangeKey = `${reqStartDate}|${reqEndDate}|${reqGranularity}`
  if (!silent || !hasUserTrendData.value) {
    userTrendLoading.value = true
  }
  userTrendError.value = false
  try {
    const response = await adminAPI.dashboard.getUserUsageTrend({
      start_date: reqStartDate,
      end_date: reqEndDate,
      granularity: reqGranularity,
      limit: 12,
      ...(forceRefresh ? { refresh: true } : {})
    })
    if (currentSeq !== usersTrendLoadSeq || !isViewCacheGenerationCurrent(cacheGen)) return
    userTrend.value = response.trend || []
    hasUserTrendData.value = true
    persistDashboardCache(cacheGen, { userTrend: userTrend.value }, requestRangeKey)
  } catch (error) {
    if (currentSeq !== usersTrendLoadSeq || !isViewCacheGenerationCurrent(cacheGen)) return
    console.error('Error loading users trend:', error)
    if (!silent || !hasUserTrendData.value) {
      userTrendError.value = true
      userTrend.value = []
    }
  } finally {
    if (currentSeq === usersTrendLoadSeq) {
      userTrendLoading.value = false
    }
  }
}

const loadUserSpendingRanking = async (silent = false, forceRefresh = false) => {
  const currentSeq = ++rankingLoadSeq
  const cacheGen = getViewCacheGeneration()
  const reqStartDate = startDate.value
  const reqEndDate = endDate.value
  const requestRangeKey = `${reqStartDate}|${reqEndDate}|${granularity.value}`
  if (!silent || !hasRankingData.value) {
    rankingLoading.value = true
  }
  rankingError.value = false
  try {
    const response = await adminAPI.dashboard.getUserSpendingRanking({
      start_date: reqStartDate,
      end_date: reqEndDate,
      limit: rankingLimit,
      ...(forceRefresh ? { refresh: true } : {})
    })
    if (currentSeq !== rankingLoadSeq || !isViewCacheGenerationCurrent(cacheGen)) return
    rankingItems.value = response.ranking || []
    rankingTotalActualCost.value = response.total_actual_cost || 0
    rankingTotalRequests.value = response.total_requests || 0
    rankingTotalTokens.value = response.total_tokens || 0
    hasRankingData.value = true
    persistDashboardCache(
      cacheGen,
      {
        ranking: {
          items: rankingItems.value,
          total_actual_cost: rankingTotalActualCost.value,
          total_requests: rankingTotalRequests.value,
          total_tokens: rankingTotalTokens.value
        }
      },
      requestRangeKey
    )
  } catch (error) {
    if (currentSeq !== rankingLoadSeq || !isViewCacheGenerationCurrent(cacheGen)) return
    console.error('Error loading user spending ranking:', error)
    if (!silent || !hasRankingData.value) {
      rankingItems.value = []
      rankingTotalActualCost.value = 0
      rankingTotalRequests.value = 0
      rankingTotalTokens.value = 0
      rankingError.value = true
    }
  } finally {
    if (currentSeq === rankingLoadSeq) {
      rankingLoading.value = false
    }
  }
}

const loadDashboardStats = async (silent = false, forceRefresh = false) => {
  const initialChartSeq = chartLoadSeq
  if (await loadDashboardOverview(silent, forceRefresh) && initialChartSeq === chartLoadSeq) {
    await loadChartData(silent, forceRefresh)
  }
}

const loadChartData = async (silent = false, forceRefresh = false) => {
  await Promise.all([
    loadDashboardCharts(silent, forceRefresh),
    loadUsersTrend(silent, forceRefresh),
    loadUserSpendingRanking(silent, forceRefresh)
  ])
}

const loadUpstreamOverview = async () => {
  if (authStore.isAdminObserver) return
  if (typeof getUpstreamMonitorOverview !== 'function') return
  const currentSeq = ++upstreamOverviewSeq
  const cacheGen = getViewCacheGeneration()
  try {
    const res = await getUpstreamMonitorOverview()
    if (currentSeq !== upstreamOverviewSeq || !isViewCacheGenerationCurrent(cacheGen)) return
    upstreamOverview.value = res
    persistDashboardCache(cacheGen, { upstreamOverview: res })
  } catch {
    // Non-blocking supplementary card: never fail the primary dashboard on monitor errors.
  }
}

const onRefresh = async () => {
  manualRefreshing.value = true
  try {
    await Promise.all([
      loadDashboardOverview(false, true),
      loadChartData(false, true),
      loadUpstreamOverview()
    ])
  } finally {
    manualRefreshing.value = false
  }
}

onMounted(() => {
  void refreshBatchImageAccess()
  void loadDashboardStats(Boolean(stats.value))
  void loadUpstreamOverview()
})
</script>

<style scoped>
.admin-trend-card :deep(.h-48) {
  height: 280px;
}

.admin-model-card :deep(.max-h-56) {
  max-height: 300px;
}

@media (max-width: 639px) {
  .admin-user-trend-legend {
    padding-inline-end: 1.5rem;
    scrollbar-width: none;
    mask-image: linear-gradient(to right, black calc(100% - 24px), transparent);
  }

  .admin-user-trend-legend::-webkit-scrollbar {
    display: none;
  }
}
</style>
