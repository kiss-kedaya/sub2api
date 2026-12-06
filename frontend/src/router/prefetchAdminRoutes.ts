import { registerRouteDataPrefetcher } from '@/router/routePrefetchRegistry'
import { prefetchViewCache } from '@/utils/viewCache'
import { useAuthStore } from '@/stores/auth'
import { useAdminSettingsStore } from '@/stores/adminSettings'
import { useAppStore } from '@/stores/app'
import { adminAPI } from '@/api/admin'
import { opsAPI, type OpsQueryMode } from '@/api/admin/ops'
import { adminPaymentAPI } from '@/api/admin/payment'
import { adminInvoicesAPI } from '@/api/admin/invoices'
import { getPersistedPageSize } from '@/composables/usePersistedPageSize'

let registered = false

const USER_SORT_STORAGE_KEY = 'admin-users-table-sort'
const USER_HIDDEN_COLUMNS_KEY = 'user-hidden-columns'
const USER_FILTER_VALUES_KEY = 'user-filter-values'
const USER_DEFAULT_HIDDEN_COLUMNS = new Set([
  'notes',
  'groups',
  'subscriptions',
  'usage',
  'concurrency',
  'usage_anthropic',
  'usage_openai',
  'usage_gemini',
  'usage_antigravity',
  'balance_platform_quota',
])
const USER_SORTABLE_KEYS = new Set([
  'email',
  'id',
  'username',
  'role',
  'balance',
  'concurrency',
  'status',
  'last_used_at',
  'last_active_at',
  'created_at',
])

const ACCOUNT_SORT_STORAGE_KEY = 'account-table-sort'
const ACCOUNT_HIDDEN_COLUMNS_KEY = 'account-hidden-columns'
const ACCOUNT_HIDDEN_COLUMNS_VERSION_KEY = 'account-hidden-columns-version'
const ACCOUNT_HIDDEN_COLUMNS_CURRENT_VERSION = 'scheduler-score-hidden-by-default'
const ACCOUNT_SORTABLE_KEYS = new Set([
  'id',
  'name',
  'status',
  'schedulable',
  'priority',
  'rate_multiplier',
  'upstream_billing_rate',
  'last_used_at',
  'created_at',
  'expires_at',
])

function readSavedSort(
  storageKey: string,
  allowedKeys: Set<string>,
  fallback: { sort_by: string; sort_order: 'asc' | 'desc' },
): { sort_by: string; sort_order: 'asc' | 'desc' } {
  try {
    if (typeof localStorage === 'undefined') return fallback
    const raw = localStorage.getItem(storageKey)
    if (!raw) return fallback
    const parsed = JSON.parse(raw) as { key?: string; order?: string }
    const key = typeof parsed.key === 'string' ? parsed.key : ''
    if (!allowedKeys.has(key)) return fallback
    return {
      sort_by: key,
      sort_order: parsed.order === 'asc' ? 'asc' : parsed.order === 'desc' ? 'desc' : fallback.sort_order,
    }
  } catch {
    return fallback
  }
}

function hasSavedUserFilters(): boolean {
  try {
    if (typeof localStorage === 'undefined') return false
    const raw = localStorage.getItem(USER_FILTER_VALUES_KEY)
    if (!raw) return false
    const parsed = JSON.parse(raw) as Record<string, unknown>
    if (parsed.role || parsed.status || parsed.group) return true
    if (typeof parsed.apiKeyGroup === 'number') return true
    if (parsed.attributes && typeof parsed.attributes === 'object') {
      return Object.values(parsed.attributes as Record<string, unknown>).some((value) => Boolean(value))
    }
    return false
  } catch {
    return false
  }
}

function readUserHiddenColumns(): Set<string> {
  try {
    if (typeof localStorage === 'undefined') return new Set(USER_DEFAULT_HIDDEN_COLUMNS)
    const raw = localStorage.getItem(USER_HIDDEN_COLUMNS_KEY)
    if (!raw) return new Set(USER_DEFAULT_HIDDEN_COLUMNS)
    const parsed = JSON.parse(raw)
    if (Array.isArray(parsed)) {
      return new Set(parsed.filter((item): item is string => typeof item === 'string'))
    }
  } catch {
    // ignore storage errors
  }
  return new Set(USER_DEFAULT_HIDDEN_COLUMNS)
}

function shouldPrefetchAccountSchedulerScore(): boolean {
  try {
    if (typeof localStorage === 'undefined') return false
    const raw = localStorage.getItem(ACCOUNT_HIDDEN_COLUMNS_KEY)
    if (!raw) return false
    if (localStorage.getItem(ACCOUNT_HIDDEN_COLUMNS_VERSION_KEY) !== ACCOUNT_HIDDEN_COLUMNS_CURRENT_VERSION) {
      return false
    }
    const parsed = JSON.parse(raw)
    if (Array.isArray(parsed)) {
      return !parsed.includes('scheduler_score')
    }
  } catch {
    // ignore storage errors
  }
  return false
}

function formatLocalDateTime(d: Date): string {
  const year = d.getFullYear()
  const month = String(d.getMonth() + 1).padStart(2, '0')
  const day = String(d.getDate()).padStart(2, '0')
  const time = [d.getHours(), d.getMinutes(), d.getSeconds()]
    .map((value) => String(value).padStart(2, '0'))
    .join(':')
  return `${year}-${month}-${day}T${time}`
}

function normalizeOpsQueryMode(value: string | undefined): OpsQueryMode {
  if (value === 'raw' || value === 'preagg') return value
  return 'auto'
}

function canPrefetchPrimaryAdmin(): boolean {
  const authStore = useAuthStore()
  return authStore.isAuthenticated && authStore.isAdmin && !authStore.isAdminObserver
}

function canPrefetchStandardAdmin(): boolean {
  const authStore = useAuthStore()
  return authStore.isAuthenticated && authStore.isAdmin && !authStore.isAdminObserver && !authStore.isSimpleMode
}

export function registerAdminRoutePrefetchers(): void {
  if (registered) return
  registered = true

  // /admin/dashboard — lightweight overview stats only (no heavy report aggregations on hover)
  registerRouteDataPrefetcher('/admin/dashboard', async () => {
    if (!canPrefetchPrimaryAdmin()) return
    await prefetchViewCache('admin:dashboard:init', async () => {
      const response = await adminAPI.dashboard.getSnapshotV2({
        include_stats: true,
        include_trend: false,
        include_model_stats: false,
        include_group_stats: false,
        include_users_trend: false,
      })
      if (!response.stats) throw new Error('Missing dashboard overview')
      return { stats: response.stats }
    })
  })

  // /admin/users — default page-1 list matching saved sort/column preferences
  registerRouteDataPrefetcher('/admin/users', async () => {
    if (!canPrefetchStandardAdmin() || hasSavedUserFilters()) return
    const pageSize = getPersistedPageSize()
    const sort = readSavedSort(USER_SORT_STORAGE_KEY, USER_SORTABLE_KEYS, {
      sort_by: 'created_at',
      sort_order: 'desc',
    })
    const hidden = readUserHiddenColumns()
    await prefetchViewCache('admin:users:init', async () => {
      const response = await adminAPI.users.list(1, pageSize, {
        include_subscriptions: !hidden.has('subscriptions'),
        include_allowed_groups: !hidden.has('groups'),
        include_platform_quotas: !hidden.has('balance_platform_quota'),
        include_last_used_at: !hidden.has('last_used_at') || sort.sort_by === 'last_used_at',
        sort_by: sort.sort_by,
        sort_order: sort.sort_order,
      })
      return {
        items: response.items || [],
        total: response.total || 0,
        pages: response.pages || 0,
        pageSize,
        sortBy: sort.sort_by,
        sortOrder: sort.sort_order,
      }
    })
  })

  // /admin/accounts — default lite page-1 list (uses SILENT_STEP_UP internally)
  registerRouteDataPrefetcher('/admin/accounts', async () => {
    if (!canPrefetchPrimaryAdmin()) return
    const pageSize = getPersistedPageSize()
    const sort = readSavedSort(ACCOUNT_SORT_STORAGE_KEY, ACCOUNT_SORTABLE_KEYS, {
      sort_by: 'name',
      sort_order: 'asc',
    })
    const includeSchedulerScore = shouldPrefetchAccountSchedulerScore() ? '1' : '0'
    await prefetchViewCache('admin:accounts:init', async () => {
      const response = await adminAPI.accounts.list(1, pageSize, {
        lite: '1',
        include_scheduler_score: includeSchedulerScore,
        sort_by: sort.sort_by,
        sort_order: sort.sort_order,
      })
      return {
        items: response.items || [],
        total: response.total || 0,
        pages: response.pages || 0,
        pageSize: response.page_size > 0 ? response.page_size : pageSize,
        sortBy: sort.sort_by,
        sortOrder: sort.sort_order,
        includeSchedulerScore,
      }
    })
  })

  // /admin/groups — default page-1 list
  registerRouteDataPrefetcher('/admin/groups', async () => {
    if (!canPrefetchPrimaryAdmin()) return
    const pageSize = getPersistedPageSize()
    await prefetchViewCache('admin:groups:init', async () => {
      const response = await adminAPI.groups.list(1, pageSize, {
        sort_by: 'sort_order',
        sort_order: 'asc',
      })
      return {
        items: response.items || [],
        total: response.total || 0,
        pages: response.pages || 0,
        pageSize,
        sortBy: 'sort_order',
        sortOrder: 'asc' as const,
      }
    })
  })

  // /admin/usage — allowed for both full admin and admin observer; fast page-1 logs only (no heavy stats/charts on hover)
  registerRouteDataPrefetcher('/admin/usage', async () => {
    const authStore = useAuthStore()
    if (!authStore.isAuthenticated || !authStore.isAdmin) return
    const pageSize = getPersistedPageSize()
    const end = new Date()
    const start = new Date(end.getTime() - 24 * 60 * 60 * 1000)
    await prefetchViewCache('admin:usage:init', async () => {
      const response = await adminAPI.usage.list({
        page: 1,
        page_size: pageSize,
        exact_total: false,
        start_date: formatLocalDateTime(start),
        end_date: formatLocalDateTime(end),
        sort_by: 'created_at',
        sort_order: 'desc',
        include_inflight: false,
      })
      return {
        logs: response.items || [],
        total: response.total || 0,
        pageSize,
      }
    })
  })

  // /admin/settings — single settings snapshot GET
  registerRouteDataPrefetcher('/admin/settings', async () => {
    if (!canPrefetchPrimaryAdmin()) return
    await prefetchViewCache('admin:settings:init', () => adminAPI.settings.getSettings())
  })

  // /admin/ops — core 1h snapshot only when ops monitoring is enabled
  registerRouteDataPrefetcher('/admin/ops', async () => {
    if (!canPrefetchPrimaryAdmin()) return
    const adminSettingsStore = useAdminSettingsStore()
    if (!adminSettingsStore.opsMonitoringEnabled) return
    const mode = normalizeOpsQueryMode(adminSettingsStore.opsQueryModeDefault)
    await prefetchViewCache('admin:ops:init', async () => {
      const snapshot = await opsAPI.getDashboardSnapshotV2({
        time_range: '1h',
        mode,
      })
      return {
        overview: snapshot.overview,
        throughputTrend: snapshot.throughput_trend,
        errorTrend: snapshot.error_trend,
        timeRange: '1h' as const,
        queryMode: mode,
      }
    })
  })

  // /admin/ops-center — lightweight dashboard stats summary
  registerRouteDataPrefetcher('/admin/ops-center', async () => {
    if (!canPrefetchPrimaryAdmin()) return
    await prefetchViewCache('admin:ops-center:init', async () => {
      const stats = await adminAPI.dashboard.getStats()
      return { stats }
    })
  })

  // /admin/proxies — default page-1 list (uses SILENT_STEP_UP internally)
  registerRouteDataPrefetcher('/admin/proxies', async () => {
    if (!canPrefetchPrimaryAdmin()) return
    const pageSize = getPersistedPageSize()
    await prefetchViewCache('admin:proxies:init', async () => {
      const response = await adminAPI.proxies.list(1, pageSize, {
        sort_by: 'id',
        sort_order: 'desc',
      })
      return {
        items: response.items || [],
        total: response.total || 0,
        pages: response.pages || 0,
        pageSize,
        sortBy: 'id',
        sortOrder: 'desc' as const,
      }
    })
  })

  // /admin/redeem — default page-1 masked redeem code list
  registerRouteDataPrefetcher('/admin/redeem', async () => {
    if (!canPrefetchStandardAdmin()) return
    const pageSize = getPersistedPageSize()
    await prefetchViewCache('admin:redeem:init', async () => {
      const response = await adminAPI.redeem.list(1, pageSize, {
        sort_by: 'id',
        sort_order: 'desc',
      })
      return {
        items: response.items || [],
        total: response.total || 0,
        pages: response.pages || 0,
        pageSize,
        sortBy: 'id',
        sortOrder: 'desc' as const,
      }
    })
  })

  // /admin/subscriptions — default page-1 active list (matches SubscriptionsView initial filter)
  registerRouteDataPrefetcher('/admin/subscriptions', async () => {
    if (!canPrefetchStandardAdmin()) return
    const pageSize = getPersistedPageSize()
    await prefetchViewCache('admin:subscriptions:init', async () => {
      const response = await adminAPI.subscriptions.list(1, pageSize, {
        status: 'active',
        sort_by: 'created_at',
        sort_order: 'desc',
      })
      return {
        items: response.items || [],
        total: response.total || 0,
        pages: response.pages || 0,
        pageSize,
        status: 'active',
        sortBy: 'created_at',
        sortOrder: 'desc' as const,
      }
    })
  })

  // /admin/orders — default page-1 orders when payment module is active
  registerRouteDataPrefetcher('/admin/orders', async () => {
    if (!canPrefetchStandardAdmin()) return
    const adminSettingsStore = useAdminSettingsStore()
    if (!adminSettingsStore.paymentEnabled) return
    await prefetchViewCache('admin:orders:init', async () => {
      const res = await adminPaymentAPI.getOrders({ page: 1, page_size: 20 })
      return {
        items: res.data.items || [],
        total: res.data.total || 0,
        pageSize: res.data.page_size > 0 ? res.data.page_size : 20,
      }
    })
  })

  // /admin/orders/invoices (canonical route) + /admin/invoices (alias) — default page-1 invoice list only
  const prefetchAdminInvoices = async () => {
    if (!canPrefetchStandardAdmin()) return
    const authStore = useAuthStore()
    const adminSettingsStore = useAdminSettingsStore()
    const appStore = useAppStore()
    if (authStore.isSubsiteUser || !adminSettingsStore.paymentEnabled) return
    if (appStore.cachedPublicSettings && appStore.cachedPublicSettings.invoice_enabled === false) return
    await prefetchViewCache('admin:invoices:init', async () => {
      const res = await adminInvoicesAPI.list({ page: 1, page_size: 20 })
      return {
        items: res.data.items || [],
        total: res.data.total || 0,
        pageSize: res.data.page_size > 0 ? res.data.page_size : 20,
      }
    })
  }
  registerRouteDataPrefetcher('/admin/orders/invoices', prefetchAdminInvoices)
  registerRouteDataPrefetcher('/admin/invoices', prefetchAdminInvoices)
}
