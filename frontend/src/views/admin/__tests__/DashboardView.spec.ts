import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'

import type { DashboardStats } from '@/types'
import { useAuthStore } from '@/stores/auth'
import { useAdminSettingsStore } from '@/stores/adminSettings'
import { useTicketNotificationStore } from '@/stores/ticketNotifications'
import DashboardView from '../DashboardView.vue'

const { getSnapshotV2, getUserUsageTrend, getUserSpendingRanking, ticketsStats, getUpstreamMonitorOverview } = vi.hoisted(() => ({
  getSnapshotV2: vi.fn(),
  getUserUsageTrend: vi.fn(),
  getUserSpendingRanking: vi.fn(),
  ticketsStats: vi.fn(),
  getUpstreamMonitorOverview: vi.fn()
}))

vi.mock('@/api/admin/upstreamMonitor', () => ({
  getOverview: getUpstreamMonitorOverview
}))

vi.mock('@/api/tickets', () => ({
  ticketsAPI: () => ({
    stats: ticketsStats
  })
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    dashboard: {
      getSnapshotV2,
      getUserUsageTrend,
      getUserSpendingRanking
    }
  }
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError: vi.fn()
  })
}))

// UButton / UPageCard links render through Nuxt UI's router-aware ULink (useRoute, RouterLink).
vi.mock('vue-router', () => ({
  useRouter: () => ({
    push: vi.fn()
  }),
  useRoute: () => ({ path: '/admin/dashboard', query: {}, hash: '' }),
  RouterLink: { name: 'RouterLink', props: ['to', 'custom'], template: '<a><slot /></a>' }
}))

vi.mock('@/composables/useBatchImageAccess', async () => {
  const { ref } = await vi.importActual<typeof import('vue')>('vue')
  const canUseBatchImage = ref(false)
  return { useBatchImageAccess: () => ({ canUseBatchImage, refreshBatchImageAccess: vi.fn() }) }
})

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  const { ref } = await vi.importActual<typeof import('vue')>('vue')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => key,
      locale: ref('zh')
    })
  }
})

const formatLocalDate = (date: Date): string => {
  const year = date.getFullYear()
  const month = String(date.getMonth() + 1).padStart(2, '0')
  const day = String(date.getDate()).padStart(2, '0')
  return `${year}-${month}-${day}`
}

const createDashboardStats = (): DashboardStats => ({
  total_users: 0,
  today_new_users: 0,
  active_users: 0,
  hourly_active_users: 0,
  users_with_balance: 0,
  users_with_balance_total: 0,
  stats_updated_at: '',
  stats_stale: false,
  total_api_keys: 0,
  active_api_keys: 0,
  total_accounts: 0,
  normal_accounts: 0,
  error_accounts: 0,
  ratelimit_accounts: 0,
  overload_accounts: 0,
  total_requests: 0,
  total_input_tokens: 0,
  total_output_tokens: 0,
  total_cache_creation_tokens: 0,
  total_cache_read_tokens: 0,
  total_tokens: 0,
  total_cost: 0,
  total_actual_cost: 0,
  today_requests: 0,
  today_input_tokens: 0,
  today_output_tokens: 0,
  today_cache_creation_tokens: 0,
  today_cache_read_tokens: 0,
  today_tokens: 0,
  today_cost: 0,
  today_actual_cost: 0,
  average_duration_ms: 0,
  uptime: 0,
  rpm: 0,
  tpm: 0
})

describe('admin DashboardView', () => {
  beforeEach(() => {
    setActivePinia(createPinia())

    getSnapshotV2.mockReset()
    getUserUsageTrend.mockReset()
    getUserSpendingRanking.mockReset()
    ticketsStats.mockReset()
    getUpstreamMonitorOverview.mockReset()
    getUpstreamMonitorOverview.mockResolvedValue({
      generated_at: '2026-12-16T00:00:00Z',
      total_accounts: 0,
      with_balance: 0,
      healthy: 0,
      stale: 0,
      failed: 0,
      unsupported: 0,
      rate_known: 0,
      rate_changes_24h: 0,
      currencies: [],
      attention: [],
      spend: [],
      open_alerts: 0
    })
    ticketsStats.mockResolvedValue({ unread: 0, total: 0 })

    getSnapshotV2.mockResolvedValue({
      stats: createDashboardStats(),
      trend: [],
      models: []
    })
    getUserUsageTrend.mockResolvedValue({
      trend: [],
      start_date: '',
      end_date: '',
      granularity: 'hour'
    })
    getUserSpendingRanking.mockResolvedValue({
      ranking: [],
      total_actual_cost: 0,
      total_requests: 0,
      total_tokens: 0,
      start_date: '',
      end_date: ''
    })
  })

  it('uses last 24 hours as default dashboard range', async () => {
    mount(DashboardView, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          LoadingSpinner: true,
          Icon: true,
          DateRangePicker: true,
          Select: true,
          ModelDistributionChart: true,
          TokenUsageTrend: true,
          Line: true
        }
      }
    })

    await flushPromises()

    const now = new Date()
    const yesterday = new Date(now.getTime() - 24 * 60 * 60 * 1000)

    expect(getSnapshotV2).toHaveBeenCalledTimes(2)
    expect(getSnapshotV2).toHaveBeenNthCalledWith(1, expect.objectContaining({
      include_stats: true,
      include_trend: false,
      include_model_stats: false
    }))
    expect(getSnapshotV2).toHaveBeenNthCalledWith(2, expect.objectContaining({
      include_stats: false,
      start_date: formatLocalDate(yesterday),
      end_date: formatLocalDate(now),
      granularity: 'hour'
    }))
  })

  it('shows overview cards while reports wait and retains them on report failure', async () => {
    let failReport!: (error: Error) => void
    const pending = new Promise((_, reject) => { failReport = reject })
    getSnapshotV2.mockImplementation((params) => params.include_stats
      ? Promise.resolve({ stats: createDashboardStats() })
      : pending)
    const log = vi.spyOn(console, 'error').mockImplementation(() => {})
    const wrapper = mount(DashboardView, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          LoadingSpinner: true,
          TokenUsageTrend: true,
          ModelDistributionChart: true,
          Line: true
        }
      }
    })
    try {
      await flushPromises()
      expect(wrapper.findAllComponents({ name: 'DashboardStat' })).toHaveLength(8)
      expect(wrapper.findComponent({ name: 'TokenUsageTrend' }).exists()).toBe(true)
      failReport(new Error('report timeout'))
      await flushPromises()
      expect(wrapper.findAllComponents({ name: 'DashboardStat' })).toHaveLength(8)
      expect(wrapper.findComponent({ name: 'TokenUsageTrend' }).exists()).toBe(false)
      expect(wrapper.get('[role="alert"]').text()).toBe('admin.dashboard.failedToLoad')
      const chart = wrapper.getComponent({ name: 'ModelDistributionChart' })
      expect(chart.props('modelStatsError')).toBe(true)
      expect(chart.props('rankingError')).toBe(false)
    } finally {
      wrapper.unmount()
      log.mockRestore()
    }
  })

  it('keeps every stat number in the eight tiles and the group pricing link', async () => {
    getSnapshotV2.mockResolvedValue({
      stats: {
        ...createDashboardStats(),
        total_api_keys: 26, active_api_keys: 23,
        total_accounts: 24, normal_accounts: 19, error_accounts: 2,
        today_requests: 49, total_requests: 1233,
        total_users: 34, today_new_users: 4, active_users: 26,
        today_tokens: 564180, today_actual_cost: 2.35, today_account_cost: 2.25, today_cost: 2.4,
        total_tokens: 2450000, total_actual_cost: 10.02, total_account_cost: 9.58, total_cost: 10.5,
        rpm: 7, tpm: 2620, average_duration_ms: 1340,
        users_with_balance: 128, users_with_balance_total: 4321.5
      },
      trend: [],
      models: []
    })
    const wrapper = mount(DashboardView, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          LoadingSpinner: true,
          ModelDistributionChart: true,
          TokenUsageTrend: true,
          Line: true
        }
      }
    })
    await flushPromises()

    expect(wrapper.findAllComponents({ name: 'DashboardStat' })).toHaveLength(8)
    const text = wrapper.text()
    for (const value of [
      '26', '23 common.active', '24', '19 common.active', '2 common.error',
      '49', '1,233', '34', '+4',
      '564.18K', '$2.35', '$2.25', '$2.40', '2.45M', '$10.02', '$9.58', '$10.50',
      // 余额卡：总余额在上，有余额的用户数在下。
      '7', 'RPM', '2.62K', 'TPM', '4.32K', '128 admin.dashboard.usersWithBalanceUnit'
    ]) expect(text).toContain(value)
    const links = wrapper.findAllComponents({ name: 'RouterLink' }).map((link) => link.props('to'))
    expect(links).toContain('/admin/groups')
    expect(links).toContain('/admin/users')
    expect(links).toContain('/admin/accounts')
    expect(links).toContain('/admin/ops-center')
    expect(links).toContain('/admin/tickets')
    expect(links).toContain('/admin/settings')
    wrapper.unmount()
  })

  it('surfaces account pool ratelimit/overload badges and gates quick actions by role, simple mode, payment and unread tickets', async () => {
    const authStore = useAuthStore()
    const adminSettingsStore = useAdminSettingsStore()
    const ticketStore = useTicketNotificationStore()
    authStore.user = { id: 1, role: 'admin' } as NonNullable<typeof authStore.user>
    adminSettingsStore.setPaymentEnabledLocal(true)
    ticketsStats.mockResolvedValue({ unread: 5, total: 12 })
    await ticketStore.fetchSummary('admin', true)

    getSnapshotV2.mockResolvedValue({
      stats: {
        ...createDashboardStats(),
        total_accounts: 10,
        normal_accounts: 7,
        error_accounts: 1,
        ratelimit_accounts: 1,
        overload_accounts: 1
      },
      trend: [],
      models: []
    })

    const mountView = () =>
      mount(DashboardView, {
        global: {
          stubs: {
            AppLayout: { template: '<div><slot /></div>' },
            LoadingSpinner: true,
            ModelDistributionChart: true,
            TokenUsageTrend: true,
            Line: true
          }
        }
      })

    const wrapper = mountView()
    try {
      await flushPromises()

      expect(wrapper.text()).toContain('1 opsCenter.rateLimited')
      expect(wrapper.text()).toContain('1 opsCenter.overloaded')
      expect(wrapper.text()).toContain('5')
      const links = wrapper.findAllComponents({ name: 'RouterLink' }).map((link) => link.props('to'))
      expect(links).toEqual([
        '/admin/users',
        '/admin/accounts',
        '/admin/groups',
        '/admin/ops-center',
        '/admin/orders',
        '/admin/tickets',
        '/admin/settings'
      ])

      // Simple mode hides user management & orders
      authStore.setAuthFromResponse({
        access_token: 'test-token',
        token_type: 'Bearer',
        user: { id: 1, role: 'admin', run_mode: 'simple' } as NonNullable<typeof authStore.user>
      })
      await flushPromises()
      const simpleLinks = wrapper.findAllComponents({ name: 'RouterLink' }).map((link) => link.props('to'))
      expect(simpleLinks).not.toContain('/admin/users')
      expect(simpleLinks).not.toContain('/admin/orders')
      expect(simpleLinks).toContain('/admin/accounts')
      expect(simpleLinks).toContain('/admin/settings')

      // Admin observer sees usage only
      authStore.setAuthFromResponse({
        access_token: 'test-token',
        token_type: 'Bearer',
        user: { id: 2, role: 'admin', run_mode: 'standard' } as NonNullable<typeof authStore.user>
      })
      await flushPromises()
      const observerLinks = wrapper.findAllComponents({ name: 'RouterLink' }).map((link) => link.props('to'))
      expect(observerLinks).toEqual(['/admin/usage'])
    } finally {
      authStore.clearAuth()
      wrapper.unmount()
    }
  })

  it('updates above-the-fold range KPIs and chart loading feedback on date range selection, and passes refresh=true on manual refresh', async () => {
    getSnapshotV2.mockImplementation((params) => {
      if (params.include_stats) {
        return Promise.resolve({
          stats: {
            ...createDashboardStats(),
            today_requests: 12,
            total_requests: 500,
            today_tokens: 12000,
            today_actual_cost: 0.5,
            today_account_cost: 0.4,
            today_cost: 0.6
          }
        })
      }
      if (params.start_date === '2026-12-06' && params.end_date === '2026-12-06') {
        return Promise.resolve({
          trend: [
            {
              date: '2026-12-06 08:00',
              requests: 88,
              input_tokens: 40000,
              output_tokens: 10000,
              cache_creation_tokens: 0,
              cache_read_tokens: 5000,
              total_tokens: 55000,
              cost: 4.5,
              actual_cost: 3.8
            }
          ],
          models: [
            {
              model: 'claude-sonnet-4-5',
              requests: 88,
              input_tokens: 40000,
              output_tokens: 10000,
              cache_creation_tokens: 0,
              cache_read_tokens: 5000,
              total_tokens: 55000,
              cost: 4.5,
              actual_cost: 3.8,
              account_cost: 3.2
            }
          ]
        })
      }
      return Promise.resolve({ trend: [], models: [] })
    })

    const wrapper = mount(DashboardView, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          LoadingSpinner: true,
          ModelDistributionChart: true,
          TokenUsageTrend: true,
          Line: true
        }
      }
    })

    try {
      await flushPromises()
      expect(wrapper.find('[data-testid="admin-dashboard-range-banner"]').exists()).toBe(false)
      expect(wrapper.get('[data-testid="admin-stat-requests"]').text()).toContain('12')

      // Select Yesterday from DashboardToolbar
      const toolbar = wrapper.getComponent({ name: 'DashboardToolbar' })
      toolbar.vm.$emit('update:startDate', '2026-12-06')
      toolbar.vm.$emit('update:endDate', '2026-12-06')
      toolbar.vm.$emit('dateRangeChange', {
        startDate: '2026-12-06',
        endDate: '2026-12-06',
        preset: 'yesterday'
      })
      await flushPromises()

      expect(wrapper.get('[data-testid="admin-dashboard-range-banner"]').text()).toContain('2026-12-06')
      expect(wrapper.get('[data-testid="admin-stat-requests"]').text()).toContain('88')
      expect(wrapper.get('[data-testid="admin-stat-tokens"]').text()).toContain('55.00K')
      expect(wrapper.get('[data-testid="admin-stat-tokens"]').text()).toContain('$3.80')
      expect(wrapper.get('[data-testid="admin-stat-tokens"]').text()).toContain('$3.20')
      expect(wrapper.get('[data-testid="admin-stat-tokens"]').text()).toContain('$4.50')

      // Manual refresh passes refresh: true to all dashboard endpoints
      getSnapshotV2.mockClear()
      getUserUsageTrend.mockClear()
      getUserSpendingRanking.mockClear()

      toolbar.vm.$emit('refresh')
      await flushPromises()

      expect(getSnapshotV2).toHaveBeenCalledWith(expect.objectContaining({ include_stats: true, refresh: true }))
      expect(getSnapshotV2).toHaveBeenCalledWith(expect.objectContaining({
        include_stats: false,
        start_date: '2026-12-06',
        end_date: '2026-12-06',
        refresh: true
      }))
      expect(getUserUsageTrend).toHaveBeenCalledWith(expect.objectContaining({
        start_date: '2026-12-06',
        end_date: '2026-12-06',
        refresh: true
      }))
      expect(getUserSpendingRanking).toHaveBeenCalledWith(expect.objectContaining({
        start_date: '2026-12-06',
        end_date: '2026-12-06',
        refresh: true
      }))

      // Reset returns KPI tiles back to default Today stats
      await wrapper.get('[data-testid="admin-dashboard-range-reset"]').trigger('click')
      await flushPromises()
      expect(wrapper.find('[data-testid="admin-dashboard-range-banner"]').exists()).toBe(false)
      expect(wrapper.get('[data-testid="admin-stat-requests"]').text()).toContain('12')
    } finally {
      wrapper.unmount()
    }
  })

  it('keeps toolbar refreshing state active while user trend or spending ranking is still loading', async () => {
    let resolveRanking!: (value: any) => void
    getUserSpendingRanking.mockImplementationOnce(() => new Promise((resolve) => { resolveRanking = resolve }))

    const wrapper = mount(DashboardView, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          LoadingSpinner: true,
          ModelDistributionChart: true,
          TokenUsageTrend: true,
          Line: true
        }
      }
    })

    try {
      await flushPromises()
      const toolbar = wrapper.getComponent({ name: 'DashboardToolbar' })
      expect(toolbar.props('refreshing')).toBe(true)

      resolveRanking({
        ranking: [],
        total_actual_cost: 0,
        total_requests: 0,
        total_tokens: 0,
        start_date: '',
        end_date: ''
      })
      await flushPromises()
      expect(toolbar.props('refreshing')).toBe(false)
    } finally {
      wrapper.unmount()
    }
  })

  it('shows cached upstream balance summary for non-observer admins and skips it completely for observers (#1237)', async () => {
    getUpstreamMonitorOverview.mockResolvedValueOnce({
      generated_at: '2026-12-16T00:00:00Z',
      total_accounts: 4,
      with_balance: 3,
      healthy: 2,
      stale: 0,
      failed: 1,
      unsupported: 0,
      rate_known: 3,
      rate_changes_24h: 1,
      currencies: [
        { unit: 'USD', total: 240.5, accounts: 2 },
        { unit: 'CNY', total: 880, accounts: 1 }
      ],
      attention: [],
      spend: [],
      open_alerts: 1
    })

    const adminWrapper = mount(DashboardView, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          LoadingSpinner: true,
          ModelDistributionChart: true,
          TokenUsageTrend: true,
          Line: true
        }
      }
    })
    await flushPromises()

    expect(getUpstreamMonitorOverview).toHaveBeenCalledTimes(1)
    const card = adminWrapper.get('[data-testid="admin-dashboard-upstream-balance"]')
    expect(card.text()).toContain('$240.50')
    expect(card.text()).toContain('¥880.00')
    expect(adminWrapper.find('[data-testid="admin-dashboard-upstream-anomalies-btn"]').exists()).toBe(true)
    expect(adminWrapper.find('[data-testid="admin-dashboard-upstream-accounts-btn"]').exists()).toBe(true)
    adminWrapper.unmount()

    // Admin observer (non-primary admin ID != 1) MUST never call upstream monitor overview and MUST not see the card
    getUpstreamMonitorOverview.mockClear()
    const authStore = useAuthStore()
    authStore.setAuthFromResponse({
      access_token: 'test-token',
      token_type: 'Bearer',
      user: { id: 2, email: 'obs@test.com', role: 'admin', run_mode: 'standard' } as NonNullable<typeof authStore.user>
    })
    const observerWrapper = mount(DashboardView, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          LoadingSpinner: true,
          ModelDistributionChart: true,
          TokenUsageTrend: true,
          Line: true
        }
      }
    })
    try {
      await flushPromises()

      expect(getUpstreamMonitorOverview).not.toHaveBeenCalled()
      expect(observerWrapper.find('[data-testid="admin-dashboard-upstream-balance"]').exists()).toBe(false)
    } finally {
      authStore.clearAuth()
      observerWrapper.unmount()
    }
  })

  it('shows deduplicated upstream count badge when multiple accounts share fewer upstreams (#1368)', async () => {
    getUpstreamMonitorOverview.mockResolvedValueOnce({
      generated_at: '2026-12-22T00:00:00Z',
      total_accounts: 80,
      with_balance: 80,
      unique_wallets: 6,
      unique_sites: 6,
      dedup_mode: 'site',
      healthy: 80,
      stale: 0,
      failed: 0,
      unsupported: 0,
      rate_known: 80,
      rate_changes_24h: 0,
      currencies: [
        { unit: 'USD', total: 2850, accounts: 80, unique_wallets: 6, unique_sites: 6, collapsed_accounts: 74, dedup_mode: 'site' }
      ],
      attention: [],
      spend: [],
      open_alerts: 0
    })

    const wrapper = mount(DashboardView, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          LoadingSpinner: true,
          ModelDistributionChart: true,
          TokenUsageTrend: true,
          Line: true
        }
      }
    })
    await flushPromises()

    const card = wrapper.get('[data-testid="admin-dashboard-upstream-balance"]')
    expect(card.text()).toContain('$2,850.00')
    expect(wrapper.find('[data-testid="admin-dashboard-upstream-unique-badge"]').exists()).toBe(true)
    expect(card.text()).toContain('admin.dashboard.upstreamBalance.dedupedBalanceCount')
    wrapper.unmount()
  })
})
