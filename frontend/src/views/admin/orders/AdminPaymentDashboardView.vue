<template>
  <AppLayout>
    <div class="space-y-6">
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
            variant="outline"
            icon="i-lucide-refresh-cw"
            square
            :disabled="loading"
            :ui="{ leadingIcon: loading ? 'animate-spin' : '' }"
            :title="t('common.refresh')"
            :aria-label="t('common.refresh')"
            @click="loadDashboard()"
          />
        </template>
      </AdminPageHeader>

      <div v-if="showInitialLoading" class="flex items-center justify-center py-12">
        <LoadingSpinner />
      </div>
      <template v-else-if="stats">
        <OrderStatsCards :stats="stats" />
        <DailyRevenueChart :data="stats.daily_series || []" :loading="showChartLoading" />
        <div class="grid grid-cols-1 gap-6 lg:grid-cols-2">
          <UCard :ui="{ header: 'p-4 sm:px-6', body: 'p-4 sm:p-6' }">
            <template #header>
              <p class="text-sm font-semibold text-highlighted">{{ t('payment.admin.paymentDistribution') }}</p>
            </template>
            <p v-if="!stats.payment_methods?.length" class="flex h-32 items-center justify-center text-sm text-muted">{{ t('payment.admin.noData') }}</p>
            <ul v-else class="space-y-3">
              <li v-for="method in stats.payment_methods" :key="method.type" class="flex items-center justify-between gap-3">
                <span class="flex items-center gap-2 text-sm text-default">
                  <span :class="['inline-block size-2.5 rounded-full', methodColor(method.type)]"></span>
                  {{ t('payment.methods.' + method.type, method.type) }}
                </span>
                <span class="text-right">
                  <span v-for="[currency, amount] in sortedAmounts(method.amount)" :key="currency" class="block text-sm font-medium tabular-nums text-highlighted">{{ formatMoney(currency, amount) }}</span>
                  <span class="text-xs tabular-nums text-muted">({{ method.count }})</span>
                </span>
              </li>
            </ul>
          </UCard>
          <UCard :ui="{ header: 'p-4 sm:px-6', body: 'p-4 sm:p-6' }">
            <template #header>
              <p class="text-sm font-semibold text-highlighted">{{ t('payment.admin.topUsers') }}</p>
            </template>
            <p v-if="!hasTopUsers(stats.top_users)" class="flex h-32 items-center justify-center text-sm text-muted">{{ t('payment.admin.noData') }}</p>
            <div v-else class="space-y-3">
              <div v-for="[currency, users] in sortedTopUsers(stats.top_users)" :key="currency" class="space-y-1">
                <p class="text-xs font-medium text-muted">{{ currency }}</p>
                <div v-for="(user, idx) in users" :key="user.user_id" class="flex items-center justify-between gap-3 py-1.5">
                  <span class="flex min-w-0 items-center gap-3">
                    <UBadge :color="idx === 0 ? 'primary' : 'neutral'" :variant="idx < 3 ? 'subtle' : 'outline'" size="sm" class="w-6 justify-center tabular-nums" :label="String(idx + 1)" />
                    <span class="truncate text-sm text-default">{{ user.email }}</span>
                  </span>
                  <span class="text-sm font-medium tabular-nums text-highlighted">{{ formatMoney(currency, user.amount) }}</span>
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
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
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
    alipay: 'bg-blue-500', wxpay: 'bg-green-500',
    alipay_direct: 'bg-blue-400', wxpay_direct: 'bg-green-400',
    stripe: 'bg-purple-500',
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
