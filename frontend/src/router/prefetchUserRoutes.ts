/**
 * Read-only GET route data prefetchers for User Console views.
 *
 * Cache keys and payload shapes MUST match the corresponding user views
 * (PaymentView, DepositView, BillingView, DashboardView, UsageView, KeysView,
 * ChannelStatusV3View / ChannelStatusV1View, AvailableChannelsView,
 * SubscriptionsView, AffiliateView, ProfileView, RedeemView, TicketsView,
 * TeamsView, SubsiteAdminView, SubsiteApplyView).
 *
 * Every prefetcher is strictly read-only, respects public feature flags and
 * tenant/subsite boundaries, and never triggers error toasts.
 */

import { getActivePinia } from 'pinia'
import { registerRouteDataPrefetcher } from '@/router/routePrefetchRegistry'
import { prefetchViewCache } from '@/utils/viewCache'
import { fetchUserDashboardStats } from '@/composables/useTodaySpendSummary'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import { useSubscriptionStore } from '@/stores/subscriptions'
import { paymentAPI } from '@/api/payment'
import {
  getDepositHistory,
  getDepositInfo,
  getDepositNetworkStatus,
} from '@/api/crypto'
import { invoiceAPI } from '@/api/invoice'
import { redeemAPI } from '@/api/redeem'
import { usageAPI } from '@/api/usage'
import { keysAPI } from '@/api/keys'
import userGroupsAPI from '@/api/groups'
import userChannelsAPI from '@/api/channels'
import * as channelMonitorV2API from '@/api/channelMonitorV2'
import { list as listChannelMonitorV1 } from '@/api/channelMonitor'
import { groupWatchAPI } from '@/api/groupWatch'
import subscriptionsAPI from '@/api/subscriptions'
import userAPI from '@/api/user'
import { ticketsAPI } from '@/api/tickets'
import { teamsAPI } from '@/api/teams'
import {
  FeatureFlags,
  isChannelMonitorRouteEnabled,
  isChannelMonitorV1Mode,
  isFeatureFlagEnabled,
} from '@/utils/featureFlags'
import { formatDateLocalInput } from '@/utils/format'
import { getPersistedPageSize } from '@/composables/usePersistedPageSize'

let registered = false

function formatLocalDate(date: Date): string {
  return `${date.getFullYear()}-${String(date.getMonth() + 1).padStart(2, '0')}-${String(date.getDate()).padStart(2, '0')}`
}

function getLast24HoursRange(): { start_date: string; end_date: string } {
  const end = new Date()
  const start = new Date(end.getTime() - 24 * 60 * 60 * 1000)
  return { start_date: formatLocalDate(start), end_date: formatLocalDate(end) }
}

function getStores() {
  if (!getActivePinia()) return null
  const appStore = useAppStore()
  const authStore = useAuthStore()
  if (!authStore.isAuthenticated) return null
  return { appStore, authStore }
}

async function prefetchBillingData(): Promise<void> {
  const stores = getStores()
  if (!stores) return
  const { appStore, authStore } = stores
  const paymentEnabled = isFeatureFlagEnabled(FeatureFlags.payment)
  const cryptoEnabled = isFeatureFlagEnabled(FeatureFlags.crypto)
  const isSubsite = Boolean(appStore.isSubsite || (appStore.subsiteId ?? 0) > 0)
  const invoiceEnabled =
    !isSubsite &&
    !authStore.isSubsiteUser &&
    !authStore.isSimpleMode &&
    isFeatureFlagEnabled(FeatureFlags.invoice)

  const tasks: Promise<unknown>[] = []

  if (paymentEnabled) {
    tasks.push(
      prefetchViewCache('user:billing:orders', async () => {
        const res = await paymentAPI.getMyOrders({ page: 1, page_size: 20 })
        return {
          items: Array.isArray(res.data?.items) ? res.data.items : [],
          total: Number(res.data?.total ?? 0),
          page_size: (res.data?.page_size ?? 0) > 0 ? res.data.page_size : 20,
        }
      }),
      prefetchViewCache('user:billing:ledgerOrders', async () => {
        const res = await paymentAPI.getMyOrders({ page: 1, page_size: 20, status: 'COMPLETED' })
        return {
          items: Array.isArray(res.data?.items) ? res.data.items : [],
          total: Number(res.data?.total ?? 0),
          page_size: (res.data?.page_size ?? 0) > 0 ? res.data.page_size : 20,
        }
      }),
      prefetchViewCache('user:billing:refundProviders', async () => {
        const res = await paymentAPI.getRefundEligibleProviders()
        return res.data?.provider_instance_ids ?? []
      }),
    )
  }

  if (cryptoEnabled) {
    tasks.push(prefetchViewCache('user:deposit:history', () => getDepositHistory()))
  }

  if (!authStore.isSimpleMode) {
    tasks.push(
      prefetchViewCache('user:billing:redeem', async () => {
        const res = await redeemAPI.getHistory(1, 20)
        return {
          items: Array.isArray(res?.items) ? res.items : [],
          total: Number(res?.total ?? 0),
        }
      }),
    )
  }

  if (invoiceEnabled) {
    tasks.push(
      prefetchViewCache('user:billing:invoices', async () => {
        const res = await invoiceAPI.listMyInvoices({ page: 1, page_size: 10 })
        return {
          items: Array.isArray(res.data?.items) ? res.data.items : [],
          total: Number(res.data?.total ?? 0),
          page_size: (res.data?.page_size ?? 0) > 0 ? res.data.page_size : 10,
        }
      }),
    )
  }

  await Promise.allSettled(tasks)
}

async function prefetchChannelStatusData(): Promise<void> {
  const stores = getStores()
  if (!stores) return
  if (!isChannelMonitorRouteEnabled()) return

  if (isChannelMonitorV1Mode()) {
    await prefetchViewCache('user:monitor:v1:list', async () => {
      const res = await listChannelMonitorV1()
      return res.items || []
    })
    return
  }

  const defaultFilter: channelMonitorV2API.MonitorFilter = {
    range: '90m',
    platforms: [],
    groupIds: [],
    models: [],
  }

  await Promise.allSettled([
    prefetchViewCache('user:monitor:v3:90m', async () => {
      const [snapshot, matrix] = await Promise.all([
        channelMonitorV2API.getSnapshot(defaultFilter, false),
        channelMonitorV2API.getMatrix(defaultFilter, 'platform_group', false),
      ])
      return { snapshot, matrix }
    }),
    prefetchViewCache('user:groups:available', () => userGroupsAPI.getAvailable()),
    prefetchViewCache('user:groups:rates', () => userGroupsAPI.getUserGroupRates()),
    prefetchViewCache('user:monitor:watchSubs', () => groupWatchAPI.listSubscriptions()),
  ])
}

/**
 * Register all read-only User Console data prefetchers.
 * Idempotent — subsequent calls are a no-op.
 */
export function registerUserRoutePrefetchers(): void {
  if (registered) return
  registered = true

  // /purchase — PaymentView
  registerRouteDataPrefetcher('/purchase', async () => {
    const stores = getStores()
    if (!stores) return
    const { authStore } = stores
    if (authStore.isSimpleMode || !isFeatureFlagEnabled(FeatureFlags.payment)) return

    const subscriptionStore = useSubscriptionStore()
    await Promise.allSettled([
      prefetchViewCache('user:purchase:init', async () => {
        const res = await paymentAPI.getCheckoutInfo()
        return res.data
      }),
      subscriptionStore.fetchActiveSubscriptions().catch(() => undefined),
    ])
  })

  // /deposit — DepositView
  registerRouteDataPrefetcher('/deposit', async () => {
    const stores = getStores()
    if (!stores) return
    if (!isFeatureFlagEnabled(FeatureFlags.crypto)) return

    await Promise.allSettled([
      prefetchViewCache('user:deposit:info', () => getDepositInfo()),
      prefetchViewCache('user:deposit:history', () => getDepositHistory()),
      prefetchViewCache('user:deposit:network', () => getDepositNetworkStatus()),
    ])
  })

  // /billing and /orders — BillingView / UserOrdersView
  registerRouteDataPrefetcher('/billing', prefetchBillingData)
  registerRouteDataPrefetcher('/orders', prefetchBillingData)

  // /redeem — RedeemView
  registerRouteDataPrefetcher('/redeem', async () => {
    const stores = getStores()
    if (!stores) return
    if (stores.authStore.isSimpleMode) return

    await prefetchViewCache('user:redeem:history', async () => {
      const res = await redeemAPI.getHistory(1, 20)
      return {
        page_size: 20,
        items: Array.isArray(res?.items) ? res.items : [],
        total: Number(res?.total ?? 0),
      }
    })
  })

  // /dashboard — DashboardView
  registerRouteDataPrefetcher('/dashboard', async () => {
    const stores = getStores()
    if (!stores) return

    const start_date = formatDateLocalInput(new Date(Date.now() - 86400000))
    const end_date = formatDateLocalInput(new Date())

    await Promise.allSettled([
      prefetchViewCache('user:dashboard:stats', () => fetchUserDashboardStats(stores.authStore.user?.id)),
      prefetchViewCache('user:dashboard:charts', async () => {
        const res = await usageAPI.getDashboardSnapshotV2({
          start_date,
          end_date,
          granularity: 'hour',
          include_trend: true,
          include_model_stats: true,
          include_group_stats: false,
        })
        return {
          start_date,
          end_date,
          granularity: 'hour',
          trend: res.trend ?? [],
          models: res.models ?? [],
        }
      }),
    ])
  })

  // /usage — UsageView (lightweight summary + page 1 logs + groups; skips heavy endpoints breakdown)
  registerRouteDataPrefetcher('/usage', async () => {
    const stores = getStores()
    if (!stores) return

    const { start_date, end_date } = getLast24HoursRange()
    const pageSize = getPersistedPageSize()

    await Promise.allSettled([
      prefetchViewCache('user:usage:summary', async () => {
        const stats = await usageAPI.getStats({ start_date, end_date, scope: 'summary' })
        return { start_date, end_date, stats }
      }),
      prefetchViewCache('user:usage:logs', async () => {
        const res = await usageAPI.query({
          page: 1,
          page_size: pageSize,
          start_date,
          end_date,
          include_inflight: false,
          sort_by: 'created_at',
          sort_order: 'desc',
        })
        return {
          start_date,
          end_date,
          page_size: pageSize,
          items: res.items ?? [],
          total: res.total ?? 0,
        }
      }),
      prefetchViewCache('user:groups:available', () => userGroupsAPI.getAvailable()),
    ])
  })

  // /keys — KeysView
  registerRouteDataPrefetcher('/keys', async () => {
    const stores = getStores()
    if (!stores) return

    const pageSize = getPersistedPageSize()

    await Promise.allSettled([
      prefetchViewCache('user:keys:list', async () => {
        const res = await keysAPI.list(1, pageSize, {
          sort_by: 'created_at',
          sort_order: 'desc',
        })
        return {
          page_size: pageSize,
          items: res.items ?? [],
          total: res.total ?? 0,
          pages: res.pages ?? 0,
        }
      }),
      prefetchViewCache('user:groups:available', () => userGroupsAPI.getAvailable()),
      prefetchViewCache('user:groups:rates', () => userGroupsAPI.getUserGroupRates()),
    ])
  })

  // /monitor & /channel-status — ChannelStatusView (V3 / V1)
  registerRouteDataPrefetcher('/monitor', prefetchChannelStatusData)
  registerRouteDataPrefetcher('/channel-status', prefetchChannelStatusData)

  // /available-channels — AvailableChannelsView
  registerRouteDataPrefetcher('/available-channels', async () => {
    const stores = getStores()
    if (!stores) return
    if (!isFeatureFlagEnabled(FeatureFlags.availableChannels)) return

    await Promise.allSettled([
      prefetchViewCache('user:available-channels:list', () => userChannelsAPI.getAvailable()),
      prefetchViewCache('user:groups:rates', () => userGroupsAPI.getUserGroupRates()),
    ])
  })

  // /subscriptions — SubscriptionsView
  registerRouteDataPrefetcher('/subscriptions', async () => {
    const stores = getStores()
    if (!stores) return
    if (stores.authStore.isSimpleMode) return

    await prefetchViewCache('user:subscriptions:list', () => subscriptionsAPI.getMySubscriptions())
  })

  // /affiliate — AffiliateView
  registerRouteDataPrefetcher('/affiliate', async () => {
    const stores = getStores()
    if (!stores) return
    if (!isFeatureFlagEnabled(FeatureFlags.affiliate)) return

    await prefetchViewCache('user:affiliate:detail', () => userAPI.getAffiliateDetail())
  })

  // /profile — ProfileView
  registerRouteDataPrefetcher('/profile', async () => {
    const stores = getStores()
    if (!stores) return
    const { appStore, authStore } = stores

    await Promise.allSettled([
      appStore.fetchPublicSettings().catch(() => undefined),
      authStore.refreshUser().catch(() => undefined),
    ])
  })

  // /tickets — TicketsView (user inbox)
  registerRouteDataPrefetcher('/tickets', async () => {
    const stores = getStores()
    if (!stores) return

    const api = ticketsAPI(false)
    await prefetchViewCache('user:tickets:init', async () => {
      const [list, stats] = await Promise.all([
        api.list({
          page: 1,
          page_size: 20,
          search: '',
          status: '',
          category: '',
          priority: '',
        }),
        api.stats(),
      ])
      return {
        items: list.items ?? [],
        total: list.total ?? 0,
        page_size: list.page_size > 0 ? list.page_size : 20,
        stats,
      }
    })
  })

  // /teams — TeamsView (read-only into scoped viewCache; never mutate unscoped teamsStore on hover)
  registerRouteDataPrefetcher('/teams', async () => {
    const stores = getStores()
    if (!stores) return
    if (!isFeatureFlagEnabled(FeatureFlags.teams)) return

    await prefetchViewCache('user:teams:list', async () => {
      const [teams, invitations] = await Promise.all([
        teamsAPI.listMyTeams(),
        teamsAPI.listMyInvitations(),
      ])
      return {
        teams: Array.isArray(teams) ? teams : [],
        invitations: Array.isArray(invitations) ? invitations : [],
      }
    })
  })

  // /subsite-admin — SubsiteAdminView (main-site owners only)
  registerRouteDataPrefetcher('/subsite-admin', async () => {
    const stores = getStores()
    if (!stores) return
    const { appStore, authStore } = stores
    if (appStore.isSubsite || authStore.isSubsiteUser) return
    if (!isFeatureFlagEnabled(FeatureFlags.subsite)) return

    await prefetchViewCache('user:subsite-admin:overview', async () => {
      const { default: subsiteAdminAPI } = await import('@/api/subsiteAdmin')
      return subsiteAdminAPI.getOverview({ silentStepUp: true })
    })
  })

  // /subsite-apply — SubsiteApplyView (main-site only)
  registerRouteDataPrefetcher('/subsite-apply', async () => {
    const stores = getStores()
    if (!stores) return
    const { appStore, authStore } = stores
    if (appStore.isSubsite || authStore.isSubsiteUser) return
    if (!isFeatureFlagEnabled(FeatureFlags.subsite) || !isFeatureFlagEnabled(FeatureFlags.subsiteSelfApply)) return

    await prefetchViewCache('user:subsite-apply:status', async () => {
      const { getMySubsiteApplication } = await import('@/api/subsiteApplication')
      return getMySubsiteApplication()
    })
  })
}
