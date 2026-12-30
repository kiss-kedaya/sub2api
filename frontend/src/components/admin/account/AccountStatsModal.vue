<template>
  <BaseDialog
    :show="show"
    :title="t('admin.accounts.usageStatistics')"
    width="extra-wide"
    @close="handleClose"
  >
    <div class="space-y-6">
      <!-- Account Info Header -->
      <div
        v-if="account"
        class="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-primary-200 bg-linear-to-r/srgb from-primary-50 to-primary-100 p-3 dark:border-primary-700/50 dark:from-primary-900/20 dark:to-primary-800/20"
      >
        <div class="flex items-center gap-3">
          <div
            class="flex h-10 w-10 items-center justify-center rounded-lg bg-linear-to-br/srgb from-primary-500 to-primary-600"
          >
            <Icon name="chartBar" size="md" class="text-white" />
          </div>
          <div>
            <div class="font-semibold text-highlighted">{{ account.name }}</div>
            <div class="text-xs text-muted">
              {{ t('admin.accounts.lastNDaysUsage', { days: selectedDays }) }}
            </div>
          </div>
        </div>
        <div class="flex items-center gap-2">
          <div
            class="inline-flex items-center gap-1 rounded-lg bg-default/70 p-0.5 ring ring-default"
            role="group"
            :aria-label="t('admin.accounts.usageStatistics')"
          >
            <UButton
              v-for="option in DAY_WINDOW_OPTIONS"
              :key="option"
              size="xs"
              :color="selectedDays === option ? 'primary' : 'neutral'"
              :variant="selectedDays === option ? 'solid' : 'ghost'"
              :disabled="loading && selectedDays === option"
              :data-testid="`account-stats-days-${option}`"
              @click="() => selectDays(option)"
            >
              {{ t('admin.accounts.stats.rangeDays', { days: option }) }}
            </UButton>
          </div>
          <span
            :class="[
              'rounded-full px-2.5 py-1 text-xs font-semibold',
              account.status === 'active'
                ? 'bg-green-100 text-green-700 dark:bg-green-500/20 dark:text-green-400'
                : 'bg-elevated text-muted'
            ]"
          >
            {{ account.status }}
          </span>
        </div>
      </div>

      <!-- Loading State -->
      <div v-if="loading" class="flex items-center justify-center py-12">
        <LoadingSpinner />
      </div>

      <template v-else-if="stats">
        <!-- Row 1: Main Stats Cards -->
        <div class="grid grid-cols-2 gap-4 lg:grid-cols-4">
          <!-- 30-Day Total Cost -->
          <div
            class="card border-emerald-200 bg-linear-to-br/srgb from-emerald-50 to-white p-4 dark:border-emerald-800/30 dark:from-emerald-900/10 dark:to-(--ui-bg-elevated)"
          >
            <div class="mb-2 flex items-center justify-between">
              <span class="text-xs font-medium text-muted">{{
                t('admin.accounts.stats.totalCostWindow', { days: selectedDays })
              }}</span>
              <div class="rounded-lg bg-emerald-100 p-1.5 dark:bg-emerald-900/30">
                <Icon name="dollar" size="sm" class="text-emerald-600 dark:text-emerald-400" />
              </div>
            </div>
            <p class="text-2xl font-bold tabular-nums text-highlighted">
              ${{ formatCost(stats.summary.total_cost) }}
            </p>
            <p class="mt-1 text-xs tabular-nums text-muted">
              {{ t('admin.accounts.stats.accumulatedCost') }}
              <span class="text-dimmed">
                ({{ t('usage.userBilled') }}: ${{ formatCost(stats.summary.total_user_cost) }} ·
                {{ t('admin.accounts.stats.standardCost') }}: ${{
                  formatCost(stats.summary.total_standard_cost)
                }})
              </span>
            </p>
          </div>

          <!-- 30-Day Total Requests -->
          <div
            class="card border-blue-200 bg-linear-to-br/srgb from-blue-50 to-white p-4 dark:border-blue-800/30 dark:from-blue-900/10 dark:to-(--ui-bg-elevated)"
          >
            <div class="mb-2 flex items-center justify-between">
              <span class="text-xs font-medium text-muted">{{
                t('admin.accounts.stats.totalRequestsWindow', { days: selectedDays })
              }}</span>
              <div class="rounded-lg bg-blue-100 p-1.5 dark:bg-blue-900/30">
                <Icon name="bolt" size="sm" class="text-blue-600 dark:text-blue-400" />
              </div>
            </div>
            <p class="text-2xl font-bold tabular-nums text-highlighted">
              {{ formatNumber(stats.summary.total_requests) }}
            </p>
            <p class="mt-1 text-xs text-muted">
              {{ t('admin.accounts.stats.totalCalls') }}
            </p>
          </div>

          <!-- Daily Average Cost -->
          <div
            class="card border-amber-200 bg-linear-to-br/srgb from-amber-50 to-white p-4 dark:border-amber-800/30 dark:from-amber-900/10 dark:to-(--ui-bg-elevated)"
          >
            <div class="mb-2 flex items-center justify-between">
              <span class="text-xs font-medium text-muted">{{
                t('admin.accounts.stats.avgDailyCost')
              }}</span>
              <div class="rounded-lg bg-amber-100 p-1.5 dark:bg-amber-900/30">
                <Icon
                  name="calculator"
                  size="sm"
                  class="text-amber-600 dark:text-amber-400"
                />
              </div>
            </div>
            <p class="text-2xl font-bold tabular-nums text-highlighted">
              ${{ formatCost(stats.summary.avg_daily_cost) }}
            </p>
             <p class="mt-1 text-xs tabular-nums text-muted">
              {{
                t('admin.accounts.stats.basedOnActualDays', {
                  days: stats.summary.actual_days_used
                })
              }}
              <span class="text-dimmed">
                ({{ t('usage.userBilled') }}: ${{ formatCost(stats.summary.avg_daily_user_cost) }})
              </span>
            </p>
          </div>

          <!-- Daily Average Requests -->
          <div
            class="card border-purple-200 bg-linear-to-br/srgb from-purple-50 to-white p-4 dark:border-purple-800/30 dark:from-purple-900/10 dark:to-(--ui-bg-elevated)"
          >
            <div class="mb-2 flex items-center justify-between">
              <span class="text-xs font-medium text-muted">{{
                t('admin.accounts.stats.avgDailyRequests')
              }}</span>
              <div class="rounded-lg bg-purple-100 p-1.5 dark:bg-purple-900/30">
                <svg
                  class="h-4 w-4 text-purple-600 dark:text-purple-400"
                  fill="none"
                  viewBox="0 0 24 24"
                  stroke="currentColor"
                >
                  <path
                    stroke-linecap="round"
                    stroke-linejoin="round"
                    stroke-width="2"
                    d="M7 12l3-3 3 3 4-4M8 21l4-4 4 4M3 4h18M4 4h16v12a1 1 0 01-1 1H5a1 1 0 01-1-1V4z"
                  />
                </svg>
              </div>
            </div>
            <p class="text-2xl font-bold tabular-nums text-highlighted">
              {{ formatNumber(Math.round(stats.summary.avg_daily_requests)) }}
            </p>
            <p class="mt-1 text-xs text-muted">
              {{ t('admin.accounts.stats.avgDailyUsage') }}
            </p>
          </div>
        </div>

        <!-- Row 2: Today, Highest Cost, Highest Requests -->
        <div class="grid grid-cols-1 gap-4 lg:grid-cols-3">
          <!-- Today Overview -->
          <div class="card p-4">
            <div class="mb-3 flex items-center gap-2">
              <div class="rounded-lg bg-cyan-100 p-1.5 dark:bg-cyan-900/30">
                <Icon name="clock" size="sm" class="text-cyan-600 dark:text-cyan-400" />
              </div>
              <span class="text-sm font-semibold text-highlighted">{{
                t('admin.accounts.stats.todayOverview')
              }}</span>
            </div>
            <div class="space-y-2 tabular-nums">
              <div class="flex items-center justify-between">
                <span class="text-xs text-muted">{{ t('usage.accountBilled') }}</span>
                <span class="text-sm font-semibold text-highlighted"
                  >${{ formatCost(stats.summary.today?.cost || 0) }}</span
                >
              </div>
              <div class="flex items-center justify-between">
                <span class="text-xs text-muted">{{ t('usage.userBilled') }}</span>
                <span class="text-sm font-semibold text-highlighted"
                  >${{ formatCost(stats.summary.today?.user_cost || 0) }}</span
                >
              </div>
              <div class="flex items-center justify-between">
                <span class="text-xs text-muted">{{
                  t('admin.accounts.stats.requests')
                }}</span>
                <span class="text-sm font-semibold text-highlighted">{{
                  formatNumber(stats.summary.today?.requests || 0)
                }}</span>
              </div>
              <div class="flex items-center justify-between">
                <span class="text-xs text-muted">{{
                  t('admin.accounts.stats.tokens')
                }}</span>
                <span class="text-sm font-semibold text-highlighted">{{
                  formatTokens(stats.summary.today?.tokens || 0)
                }}</span>
              </div>
            </div>
          </div>

          <!-- Highest Cost Day -->
          <div class="card p-4">
            <div class="mb-3 flex items-center gap-2">
              <div class="rounded-lg bg-orange-100 p-1.5 dark:bg-orange-900/30">
                <Icon name="fire" size="sm" class="text-orange-600 dark:text-orange-400" />
              </div>
              <span class="text-sm font-semibold text-highlighted">{{
                t('admin.accounts.stats.highestCostDay')
              }}</span>
            </div>
            <div class="space-y-2 tabular-nums">
              <div class="flex items-center justify-between">
                <span class="text-xs text-muted">{{
                  t('admin.accounts.stats.date')
                }}</span>
                <span class="text-sm font-semibold text-highlighted">{{
                  stats.summary.highest_cost_day?.label || '-'
                }}</span>
              </div>
              <div class="flex items-center justify-between">
                <span class="text-xs text-muted">{{ t('usage.accountBilled') }}</span>
                <span class="text-sm font-semibold text-orange-600 dark:text-orange-400"
                  >${{ formatCost(stats.summary.highest_cost_day?.cost || 0) }}</span
                >
              </div>
              <div class="flex items-center justify-between">
                <span class="text-xs text-muted">{{ t('usage.userBilled') }}</span>
                <span class="text-sm font-semibold text-highlighted"
                  >${{ formatCost(stats.summary.highest_cost_day?.user_cost || 0) }}</span
                >
              </div>
              <div class="flex items-center justify-between">
                <span class="text-xs text-muted">{{
                  t('admin.accounts.stats.requests')
                }}</span>
                <span class="text-sm font-semibold text-highlighted">{{
                  formatNumber(stats.summary.highest_cost_day?.requests || 0)
                }}</span>
              </div>
            </div>
          </div>

          <!-- Highest Request Day -->
          <div class="card p-4">
            <div class="mb-3 flex items-center gap-2">
              <div class="rounded-lg bg-indigo-100 p-1.5 dark:bg-indigo-900/30">
                <Icon
                  name="trendingUp"
                  size="sm"
                  class="text-indigo-600 dark:text-indigo-400"
                />
              </div>
              <span class="text-sm font-semibold text-highlighted">{{
                t('admin.accounts.stats.highestRequestDay')
              }}</span>
            </div>
            <div class="space-y-2 tabular-nums">
              <div class="flex items-center justify-between">
                <span class="text-xs text-muted">{{
                  t('admin.accounts.stats.date')
                }}</span>
                <span class="text-sm font-semibold text-highlighted">{{
                  stats.summary.highest_request_day?.label || '-'
                }}</span>
              </div>
              <div class="flex items-center justify-between">
                <span class="text-xs text-muted">{{
                  t('admin.accounts.stats.requests')
                }}</span>
                <span class="text-sm font-semibold text-indigo-600 dark:text-indigo-400">{{
                  formatNumber(stats.summary.highest_request_day?.requests || 0)
                }}</span>
              </div>
              <div class="flex items-center justify-between">
                <span class="text-xs text-muted">{{ t('usage.accountBilled') }}</span>
                <span class="text-sm font-semibold text-highlighted"
                  >${{ formatCost(stats.summary.highest_request_day?.cost || 0) }}</span
                >
              </div>
              <div class="flex items-center justify-between">
                <span class="text-xs text-muted">{{ t('usage.userBilled') }}</span>
                <span class="text-sm font-semibold text-highlighted"
                  >${{ formatCost(stats.summary.highest_request_day?.user_cost || 0) }}</span
                >
              </div>
            </div>
          </div>
        </div>

        <!-- Row 3: Token Stats -->
        <div class="grid grid-cols-1 gap-4 lg:grid-cols-3">
          <!-- Accumulated Tokens -->
          <div class="card p-4">
            <div class="mb-3 flex items-center gap-2">
              <div class="rounded-lg bg-teal-100 p-1.5 dark:bg-teal-900/30">
                <Icon name="cube" size="sm" class="text-teal-600 dark:text-teal-400" />
              </div>
              <span class="text-sm font-semibold text-highlighted">{{
                t('admin.accounts.stats.accumulatedTokens')
              }}</span>
            </div>
            <div class="space-y-2 tabular-nums">
              <div class="flex items-center justify-between">
                <span class="text-xs text-muted">{{
                  t('admin.accounts.stats.totalTokensWindow', { days: selectedDays })
                }}</span>
                <span class="text-sm font-semibold text-highlighted">{{
                  formatTokens(stats.summary.total_tokens)
                }}</span>
              </div>
              <div class="flex items-center justify-between">
                <span class="text-xs text-muted">{{
                  t('admin.accounts.stats.dailyAvgTokens')
                }}</span>
                <span class="text-sm font-semibold text-highlighted">{{
                  formatTokens(Math.round(stats.summary.avg_daily_tokens))
                }}</span>
              </div>
            </div>
          </div>

          <!-- Performance -->
          <div class="card p-4">
            <div class="mb-3 flex items-center gap-2">
              <div class="rounded-lg bg-rose-100 p-1.5 dark:bg-rose-900/30">
                <Icon name="bolt" size="sm" class="text-rose-600 dark:text-rose-400" />
              </div>
              <span class="text-sm font-semibold text-highlighted">{{
                t('admin.accounts.stats.performance')
              }}</span>
            </div>
            <div class="space-y-2 tabular-nums">
              <div class="flex items-center justify-between">
                <span class="text-xs text-muted">{{
                  t('admin.accounts.stats.avgResponseTime')
                }}</span>
                <span class="text-sm font-semibold text-highlighted">{{
                  formatDuration(stats.summary.avg_duration_ms)
                }}</span>
              </div>
              <div class="flex items-center justify-between">
                <span class="text-xs text-muted">{{
                  t('admin.accounts.stats.daysActive')
                }}</span>
                <span class="text-sm font-semibold text-highlighted"
                  >{{ stats.summary.actual_days_used }} / {{ stats.summary.days }}</span
                >
              </div>
            </div>
          </div>

          <!-- Recent Activity -->
          <div class="card p-4">
            <div class="mb-3 flex items-center gap-2">
              <div class="rounded-lg bg-lime-100 p-1.5 dark:bg-lime-900/30">
                <Icon
                  name="clipboard"
                  size="sm"
                  class="text-lime-600 dark:text-lime-400"
                />
              </div>
              <span class="text-sm font-semibold text-highlighted">{{
                t('admin.accounts.stats.recentActivity')
              }}</span>
            </div>
            <div class="space-y-2 tabular-nums">
              <div class="flex items-center justify-between">
                <span class="text-xs text-muted">{{
                  t('admin.accounts.stats.todayRequests')
                }}</span>
                <span class="text-sm font-semibold text-highlighted">{{
                  formatNumber(stats.summary.today?.requests || 0)
                }}</span>
              </div>
              <div class="flex items-center justify-between">
                <span class="text-xs text-muted">{{
                  t('admin.accounts.stats.todayTokens')
                }}</span>
                <span class="text-sm font-semibold text-highlighted">{{
                  formatTokens(stats.summary.today?.tokens || 0)
                }}</span>
              </div>
              <div class="flex items-center justify-between">
                <span class="text-xs text-muted">{{
                  t('admin.accounts.stats.todayCost')
                }}</span>
                <span class="text-sm font-semibold text-highlighted"
                  >${{ formatCost(stats.summary.today?.cost || 0) }}</span
                >
              </div>
            </div>
          </div>
        </div>

        <!-- Usage Trend Chart -->
        <div class="card p-4">
          <h3 class="mb-4 text-sm font-semibold text-highlighted">
            {{ t('admin.accounts.stats.usageTrendWindow', { days: selectedDays }) }}
          </h3>
          <div class="h-64">
            <Line v-if="trendChartData" :data="trendChartData" :options="lineChartOptions" />
            <div
              v-else
              class="flex h-full items-center justify-center text-sm text-muted"
            >
              {{ t('admin.dashboard.noDataAvailable') }}
            </div>
          </div>
        </div>

        <!-- Model Distribution -->
        <ModelDistributionChart :model-stats="stats.models" :loading="false" />

        <EndpointDistributionChart
          :endpoint-stats="stats.endpoints || []"
          :loading="false"
          :title="t('usage.inboundEndpoint')"
        />

        <EndpointDistributionChart
          :endpoint-stats="stats.upstream_endpoints || []"
          :loading="false"
          :title="t('usage.upstreamEndpoint')"
        />
      </template>

      <!-- Error State -->
      <div
        v-else-if="loadError"
        class="py-4"
        data-testid="account-stats-error"
      >
        <UAlert
          color="error"
          variant="soft"
          icon="i-kubai-triangle-alert"
          role="alert"
          :title="isTimeoutError ? t('admin.accounts.stats.timeoutTitle', { days: selectedDays }) : t('admin.accounts.stats.loadFailed')"
          :description="loadError"
        >
          <template #actions>
            <div class="flex flex-wrap items-center gap-2">
              <UButton
                v-if="isTimeoutError && selectedDays > 7"
                size="xs"
                color="primary"
                variant="solid"
                data-testid="account-stats-fallback-7d"
                @click="() => selectDays(7)"
              >
                {{ t('admin.accounts.stats.retryWith7Days') }}
              </UButton>
              <UButton
                size="xs"
                color="neutral"
                variant="outline"
                data-testid="account-stats-retry"
                @click="() => retryLoad()"
              >
                {{ t('admin.accounts.stats.retry') }}
              </UButton>
            </div>
          </template>
        </UAlert>
      </div>

      <!-- No Data State -->
      <div
        v-else-if="!loading"
        class="flex flex-col items-center justify-center py-12 text-muted"
      >
        <Icon name="chartBar" size="xl" class="mb-4 h-12 w-12" />
        <p class="text-sm">{{ t('admin.accounts.stats.noData') }}</p>
      </div>
    </div>

    <template #footer>
      <div class="flex justify-end">
        <UButton color="neutral" variant="subtle" :label="t('common.close')" @click="handleClose" />
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { ref, watch, computed } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  Chart as ChartJS,
  CategoryScale,
  LinearScale,
  PointElement,
  LineElement,
  Title,
  Tooltip,
  Legend,
  Filler
} from 'chart.js'
import { Line } from 'vue-chartjs'
import BaseDialog from '@/components/common/BaseDialog.vue'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
import ModelDistributionChart from '@/components/charts/ModelDistributionChart.vue'
import EndpointDistributionChart from '@/components/charts/EndpointDistributionChart.vue'
import Icon from '@/components/icons/Icon.vue'
import {
  chartTooltipStyle,
  makeAreaGradient,
  solidPointLegendLabels,
  useChartTheme
} from '@/components/charts/chartTheme'
import { adminAPI } from '@/api/admin'
import type { Account, AccountUsageStatsResponse } from '@/types'

ChartJS.register(
  CategoryScale,
  LinearScale,
  PointElement,
  LineElement,
  Title,
  Tooltip,
  Legend,
  Filler
)

const { t } = useI18n()

const props = defineProps<{
  show: boolean
  account: Account | null
}>()

const emit = defineEmits<{
  (e: 'close'): void
}>()

const DAY_WINDOW_OPTIONS = [7, 14, 30] as const
type DayWindowOption = (typeof DAY_WINDOW_OPTIONS)[number]

const loading = ref(false)
const stats = ref<AccountUsageStatsResponse | null>(null)
const selectedDays = ref<DayWindowOption>(30)
const loadError = ref<string | null>(null)
const isTimeoutError = ref(false)
let loadRequestSeq = 0

const chartTheme = useChartTheme()

// Line chart data
const trendChartData = computed(() => {
  if (!stats.value?.history?.length) return null
  const theme = chartTheme.value
  const pointRadius = stats.value.history.length <= 2 ? 3.5 : 0
  const reqColor = theme.cacheCreation

  return {
    labels: stats.value.history.map((h) => h.label),
    datasets: [
      {
        label: t('usage.accountBilled') + ' (USD)',
        data: stats.value.history.map((h) => h.actual_cost),
        borderColor: theme.primary,
        backgroundColor: makeAreaGradient(theme.primary, 0.16, 0.04),
        borderWidth: 2,
        pointRadius,
        pointHoverRadius: 4.5,
        pointHitRadius: 12,
        pointBackgroundColor: theme.primary,
        pointHoverBorderColor: theme.surface,
        pointHoverBorderWidth: 2,
        fill: true,
        tension: 0.35,
        cubicInterpolationMode: 'monotone' as const,
        yAxisID: 'y'
      },
      {
        label: t('usage.userBilled') + ' (USD)',
        data: stats.value.history.map((h) => h.user_cost),
        borderColor: theme.output,
        backgroundColor: theme.output,
        borderWidth: 2,
        pointRadius,
        pointHoverRadius: 4.5,
        pointHitRadius: 12,
        pointBackgroundColor: theme.output,
        pointHoverBorderColor: theme.surface,
        pointHoverBorderWidth: 2,
        fill: false,
        tension: 0.35,
        cubicInterpolationMode: 'monotone' as const,
        borderDash: [5, 4],
        yAxisID: 'y'
      },
      {
        label: t('admin.accounts.stats.requests'),
        data: stats.value.history.map((h) => h.requests),
        borderColor: reqColor,
        backgroundColor: reqColor,
        borderWidth: 2,
        pointRadius,
        pointHoverRadius: 4.5,
        pointHitRadius: 12,
        pointBackgroundColor: reqColor,
        pointHoverBorderColor: theme.surface,
        pointHoverBorderWidth: 2,
        fill: false,
        tension: 0.35,
        cubicInterpolationMode: 'monotone' as const,
        yAxisID: 'y1'
      }
    ]
  }
})

// Line chart options with dual Y-axis
const lineChartOptions = computed(() => {
  const theme = chartTheme.value
  const reqColor = theme.cacheCreation
  return {
    responsive: true,
    maintainAspectRatio: false,
    animation: false as const,
    interaction: {
      intersect: false,
      mode: 'index' as const
    },
    plugins: {
      legend: {
        position: 'top' as const,
        align: 'end' as const,
        labels: solidPointLegendLabels(theme)
      },
      tooltip: {
        ...chartTooltipStyle(theme),
        callbacks: {
          label: (context: any) => {
            const label = context.dataset.label || ''
            const value = context.raw
            if (label.includes('USD')) {
              return `${label}: $${formatCost(value)}`
            }
            return `${label}: ${formatNumber(value)}`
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
          color: theme.text,
          font: {
            size: 11
          },
          maxRotation: 0,
          minRotation: 0,
          autoSkip: true,
          autoSkipPadding: 14,
          maxTicksLimit: 8
        }
      },
      y: {
        type: 'linear' as const,
        display: true,
        position: 'left' as const,
        beginAtZero: true,
        border: { display: false },
        grid: {
          color: theme.grid,
          drawTicks: false
        },
        ticks: {
          color: theme.primary,
          maxTicksLimit: 5,
          font: {
            size: 11
          },
          callback: (value: string | number) => '$' + formatCost(Number(value))
        },
        title: {
          display: true,
          text: t('usage.accountBilled') + ' (USD)',
          color: theme.primary,
          font: {
            size: 11
          }
        }
      },
      y1: {
        type: 'linear' as const,
        display: true,
        position: 'right' as const,
        beginAtZero: true,
        border: { display: false },
        grid: {
          drawOnChartArea: false
        },
        ticks: {
          color: reqColor,
          maxTicksLimit: 5,
          font: {
            size: 11
          },
          callback: (value: string | number) => formatNumber(Number(value))
        },
        title: {
          display: true,
          text: t('admin.accounts.stats.requests'),
          color: reqColor,
          font: {
            size: 11
          }
        }
      }
    }
  }
})

function parseStatsError(error: unknown, days: number): { timeout: boolean; message: string } {
  const errObj = error as {
    reason?: unknown
    code?: unknown
    status?: unknown
    message?: unknown
    response?: { status?: unknown; data?: { reason?: unknown; code?: unknown; message?: unknown } }
  } | null
  const reason = String(errObj?.reason ?? errObj?.response?.data?.reason ?? '')
  const status = Number(errObj?.status ?? errObj?.response?.status ?? errObj?.code ?? errObj?.response?.data?.code ?? 0)
  const timeout = reason === 'STATS_TIMEOUT' || status === 503
  if (timeout) {
    return {
      timeout: true,
      message: t('admin.accounts.stats.timeoutDescription', { days })
    }
  }
  const rawMessage = String(errObj?.response?.data?.message ?? errObj?.message ?? '').trim()
  return {
    timeout: false,
    message: rawMessage || t('admin.accounts.stats.loadFailed')
  }
}

// Load before registering the immediate watcher below.
const loadStats = async (accountId: number, days: DayWindowOption, isCurrent?: () => boolean) => {
  const reqSeq = ++loadRequestSeq
  const stillCurrent = () => reqSeq === loadRequestSeq && (!isCurrent || isCurrent())
  loading.value = true
  loadError.value = null
  isTimeoutError.value = false
  try {
    const data = await adminAPI.accounts.getStats(accountId, days)
    if (stillCurrent()) {
      stats.value = data
      loadError.value = null
      isTimeoutError.value = false
    }
  } catch (error) {
    if (stillCurrent()) {
      console.error('Failed to load account stats:', error)
      stats.value = null
      const parsed = parseStatsError(error, days)
      isTimeoutError.value = parsed.timeout
      loadError.value = parsed.message
    }
  } finally {
    if (stillCurrent()) loading.value = false
  }
}

const selectDays = (days: DayWindowOption) => {
  if (selectedDays.value === days && !loadError.value) return
  selectedDays.value = days
  if (props.show && props.account?.id) {
    void loadStats(props.account.id, days)
  }
}

const retryLoad = () => {
  if (props.show && props.account?.id) {
    void loadStats(props.account.id, selectedDays.value)
  }
}

watch(
  [() => props.show, () => props.account?.id],
  async ([visible, accountId], [wasVisible, previousAccountId], onCleanup) => {
    let active = true
    onCleanup(() => { active = false })
    if (visible && accountId && (!wasVisible || accountId !== previousAccountId)) {
      stats.value = null
      loadError.value = null
      isTimeoutError.value = false
      selectedDays.value = 30
      await loadStats(accountId, 30, () => active)
    } else if (!visible || !accountId) {
      loadRequestSeq++
      stats.value = null
      loadError.value = null
      isTimeoutError.value = false
      loading.value = false
    }
  },
  { immediate: true }
)

const handleClose = () => {
  emit('close')
}

// Format helpers
const formatCost = (value: number): string => {
  if (value >= 1000) {
    return (value / 1000).toFixed(2) + 'K'
  } else if (value >= 1) {
    return value.toFixed(2)
  } else if (value >= 0.01) {
    return value.toFixed(3)
  }
  return value.toFixed(4)
}

const formatNumber = (value: number): string => {
  if (value >= 1_000_000) {
    return (value / 1_000_000).toFixed(2) + 'M'
  } else if (value >= 1_000) {
    return (value / 1_000).toFixed(2) + 'K'
  }
  return value.toLocaleString()
}

const formatTokens = (value: number): string => {
  if (value >= 1_000_000_000) {
    return `${(value / 1_000_000_000).toFixed(2)}B`
  } else if (value >= 1_000_000) {
    return `${(value / 1_000_000).toFixed(2)}M`
  } else if (value >= 1_000) {
    return `${(value / 1_000).toFixed(2)}K`
  }
  return value.toLocaleString()
}

const formatDuration = (ms: number): string => {
  if (ms >= 1000) {
    return `${(ms / 1000).toFixed(2)}s`
  }
  return `${Math.round(ms)}ms`
}
</script>
