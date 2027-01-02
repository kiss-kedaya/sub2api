<template>
  <AppLayout>
    <div class="flex min-w-0 flex-col gap-4 sm:gap-6">
      <AdminPageHeader :title="t('nav.paymentDashboard')">
        <template #actions>
          <UTabs
            :model-value="String(days)"
            :items="daysTabs"
            :content="false"
            size="xs"
            @update:model-value="(value: string | number) => (days = Number(value))"
          />
          <UButton
            color="neutral"
            variant="ghost"
            icon="i-kubai-rotate-cw"
            square
            class="justify-center max-sm:h-11 max-sm:w-11"
            :disabled="loading"
            :ui="{ leadingIcon: loading ? 'animate-spin motion-reduce:animate-none' : '' }"
            :title="t('common.refresh')"
            :aria-label="t('common.refresh')"
            @click="() => loadDashboard()"
          />
        </template>
      </AdminPageHeader>

      <div
        v-if="showInitialLoading"
        class="flex flex-col gap-4 sm:gap-6"
        role="status"
        aria-busy="true"
        :aria-label="t('common.loading')"
      >
        <div class="grid grid-cols-2 gap-3 sm:gap-4 lg:grid-cols-4 lg:gap-px">
          <div v-for="i in 4" :key="i" class="h-28 animate-pulse motion-reduce:animate-none rounded-xl bg-default p-4 ring-1 ring-default lg:rounded-none lg:first:rounded-l-lg lg:last:rounded-r-lg" />
        </div>
        <div class="h-64 animate-pulse motion-reduce:animate-none rounded-xl bg-default ring-1 ring-default" />
        <div class="grid grid-cols-1 gap-4 sm:gap-6 lg:grid-cols-2">
          <div v-for="i in 2" :key="i" class="h-56 animate-pulse motion-reduce:animate-none rounded-xl bg-default ring-1 ring-default" />
        </div>
      </div>
      <template v-else-if="stats">
        <OrderStatsCards :stats="stats" />
        <DailyRevenueChart :data="stats.daily_series || []" :loading="showChartLoading" />
        <div class="grid grid-cols-1 gap-4 sm:gap-6 lg:grid-cols-2">
          <UCard :ui="{ root: 'bg-default ring-default shadow-none rounded-xl dark:shadow-[inset_0_1px_0_rgb(255_255_255/0.035)]', header: 'px-4 py-4 sm:px-5', body: 'p-4 sm:p-5' }">
            <template #header>
              <p class="text-sm font-semibold text-highlighted">{{ t('payment.admin.paymentDistribution') }}</p>
            </template>
            <p v-if="!stats.payment_methods?.length" class="flex h-32 items-center justify-center text-sm text-muted">{{ t('payment.admin.noData') }}</p>
            <ul v-else class="divide-y divide-default">
              <li v-for="method in stats.payment_methods" :key="method.type" class="flex items-center justify-between gap-3 py-3 first:pt-0 last:pb-0">
                <span class="flex min-w-0 items-center gap-2 text-sm text-default">
                  <span :class="['inline-block size-2 shrink-0 rounded-full', methodColor(method.type)]" aria-hidden="true"></span>
                  <span class="truncate">{{ t('payment.methods.' + method.type, method.type) }}</span>
                </span>
                <span class="shrink-0 text-right">
                  <span v-for="[currency, amount] in sortedAmounts(method.amount)" :key="currency" class="block text-sm font-medium tabular-nums text-highlighted">{{ formatMoney(currency, amount) }}</span>
                  <span class="text-xs tabular-nums text-muted">{{ method.count }}</span>
                </span>
              </li>
            </ul>
          </UCard>
          <UCard :ui="{ root: 'bg-default ring-default shadow-none rounded-xl dark:shadow-[inset_0_1px_0_rgb(255_255_255/0.035)]', header: 'px-4 py-4 sm:px-5', body: 'p-4 sm:p-5' }">
            <template #header>
              <p class="text-sm font-semibold text-highlighted">{{ t('payment.admin.topUsers') }}</p>
            </template>
            <p v-if="!hasTopUsers(stats.top_users)" class="flex h-32 items-center justify-center text-sm text-muted">{{ t('payment.admin.noData') }}</p>
            <div v-else class="space-y-4">
              <div v-for="[currency, users] in sortedTopUsers(stats.top_users)" :key="currency" class="space-y-1">
                <p class="pb-1 text-xs font-medium text-muted">{{ currency }}</p>
                <div class="divide-y divide-default">
                  <div v-for="(user, idx) in users" :key="user.user_id" class="flex items-center justify-between gap-3 py-3 first:pt-0 last:pb-0">
                    <span class="flex min-w-0 items-center gap-3">
                      <UBadge
                        v-if="idx < 3"
                        :color="idx === 0 ? 'primary' : 'neutral'"
                        variant="subtle"
                        size="sm"
                        class="w-6 shrink-0 justify-center rounded-sm tabular-nums"
                        :label="String(idx + 1)"
                      />
                      <span v-else class="inline-flex w-6 shrink-0 items-center justify-center text-xs font-medium tabular-nums text-muted">
                        {{ idx + 1 }}
                      </span>
                      <span class="truncate text-sm text-default">{{ user.email }}</span>
                    </span>
                    <span class="shrink-0 text-sm font-medium tabular-nums text-highlighted">{{ formatMoney(currency, user.amount) }}</span>
                  </div>
                </div>
              </div>
            </div>
          </UCard>
        </div>
      </template>
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, ref, watch, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import { adminPaymentAPI } from '@/api/admin/payment'
import { extractI18nErrorMessage } from '@/utils/apiError'
import type { CurrencyAmounts, DashboardStats, TopUserPaymentStats } from '@/types/payment'
import AppLayout from '@/components/layout/AppLayout.vue'
import AdminPageHeader from '@/components/admin/page/AdminPageHeader.vue'
import OrderStatsCards from '@/components/admin/payment/OrderStatsCards.vue'
import DailyRevenueChart from '@/components/admin/payment/DailyRevenueChart.vue'
import { useDelayedLoading } from '@/composables/useDelayedLoading'
import { getViewCache, getViewCacheGeneration, isViewCacheGenerationCurrent, setViewCache } from '@/utils/viewCache'

interface AdminPaymentDashboardCache {
  days: number
  stats: DashboardStats
}

const PAYMENT_DASHBOARD_CACHE_KEY = 'admin:payment-dashboard:init'
const { t } = useI18n()
const appStore = useAppStore()

const DAYS_OPTIONS = [7, 30, 90] as const
const days = ref<number>(30)
const daysTabs = computed(() => DAYS_OPTIONS.map((d) => ({ label: d + t('payment.admin.daySuffix'), value: String(d) })))
const cachedPaymentDashboard = getViewCache<AdminPaymentDashboardCache>(PAYMENT_DASHBOARD_CACHE_KEY)
const loading = ref(false)
const stats = ref<DashboardStats | null>(
  cachedPaymentDashboard && cachedPaymentDashboard.days === days.value ? cachedPaymentDashboard.stats : null,
)
const showInitialLoading = useDelayedLoading(loading, {
  delayMs: 180,
  hasData: () => Boolean(stats.value),
})
const showChartLoading = useDelayedLoading(loading, {
  delayMs: 180,
  hasData: () => Boolean(stats.value),
})

function methodColor(type: string): string {
  const c: Record<string, string> = {
    alipay: 'bg-(--ui-chart-1)',
    alipay_direct: 'bg-(--ui-chart-5)',
    wxpay: 'bg-(--ui-chart-2)',
    wxpay_direct: 'bg-(--ui-chart-3)',
    stripe: 'bg-(--ui-chart-4)',
  }
  return c[type] || 'bg-(--ui-text-dimmed)'
}

function sortedAmounts(amounts?: CurrencyAmounts | null): [string, number][] {
  return Object.entries(amounts ?? {}).sort(([left], [right]) => left.localeCompare(right))
}

function sortedTopUsers(usersByCurrency?: Record<string, TopUserPaymentStats[]> | null): [string, TopUserPaymentStats[]][] {
  return Object.entries(usersByCurrency ?? {}).sort(([left], [right]) => left.localeCompare(right))
}

function hasTopUsers(usersByCurrency?: Record<string, TopUserPaymentStats[]> | null): boolean {
  return Object.values(usersByCurrency ?? {}).some(users => Array.isArray(users) && users.length > 0)
}

function formatMoney(currency: string, amount: number): string {
  return new Intl.NumberFormat(undefined, { style: 'currency', currency }).format(amount)
}

let dashboardRequestSeq = 0

async function loadDashboard(silent = false) {
  const seq = ++dashboardRequestSeq
  const cacheGen = getViewCacheGeneration()
  const requestedDays = days.value
  const isSilent = silent === true && Boolean(stats.value)
  if (!isSilent) {
    loading.value = true
  }
  try {
    const res = await adminPaymentAPI.getDashboard(requestedDays)
    if (seq !== dashboardRequestSeq || !isViewCacheGenerationCurrent(cacheGen)) return
    stats.value = res.data
    if (requestedDays === 30) {
      setViewCache<AdminPaymentDashboardCache>(PAYMENT_DASHBOARD_CACHE_KEY, {
        days: requestedDays,
        stats: res.data,
      }, { generation: cacheGen })
    }
  } catch (err: unknown) {
    if (seq !== dashboardRequestSeq || !isViewCacheGenerationCurrent(cacheGen)) return
    if (!isSilent) {
      appStore.showError(extractI18nErrorMessage(err, t, 'payment.errors', t('common.error')))
    }
  } finally {
    if (seq === dashboardRequestSeq) {
      loading.value = false
    }
  }
}

watch(days, () => void loadDashboard(false))
onMounted(() => void loadDashboard(Boolean(stats.value)))
</script>
