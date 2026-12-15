import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { useAuthStore } from '@/stores/auth'
import DashboardView from '../DashboardView.vue'

const { getDashboardStats, getDashboardTrend, getDashboardModels, getSubsiteBonusSummary } = vi.hoisted(() => ({
  getDashboardStats: vi.fn(),
  getDashboardTrend: vi.fn(),
  getDashboardModels: vi.fn(),
  getSubsiteBonusSummary: vi.fn(),
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({ t: (key: string) => key }),
  }
})

vi.mock('@/api/usage', () => ({
  usageAPI: {
    getDashboardStats,
    getDashboardTrend,
    getDashboardModels,
    getDashboardSnapshotV2: vi.fn().mockResolvedValue({ trend: [], models: [] }),
    query: vi.fn().mockResolvedValue({ items: [] }),
  },
}))

vi.mock('@/api/user', () => ({
  getMyPlatformQuotas: vi.fn().mockResolvedValue([]),
  getSubsiteBonusSummary,
}))

vi.mock('@/stores/teams', () => ({
  useTeamsStore: () => ({
    pendingInvitesCount: 0,
    myTeams: [],
    activeTeam: null,
    fetchMyTeams: vi.fn().mockResolvedValue([]),
    fetchMyInvitations: vi.fn().mockResolvedValue([]),
  }),
}))

const stubs = {
  AppLayout: { template: '<div><slot /></div>' },
  DashboardToolbar: { template: '<div />' },
  UserDashboardStats: { template: '<div />' },
  UserDashboardQuickActions: { template: '<div />' },
  UserDashboardCharts: { template: '<div />' },
  UserDashboardModels: { template: '<div />' },
  UserDashboardRecentUsage: { template: '<div />' },
  BaseDialog: { props: ['show'], template: '<div v-if="show"><slot /></div>' },
  LoadingSpinner: { template: '<div />' },
  UAlert: { template: '<div />' },
  UBadge: { template: '<span><slot /></span>' },
  UButton: { template: '<button><slot /></button>' },
  UCollapsible: { template: '<div><slot /><slot name="content" /></div>' },
  UIcon: { template: '<i />' },
}

describe('DashboardView subsite bonus wallet visibility', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
    getDashboardStats.mockResolvedValue({
      total_api_keys: 1,
      active_api_keys: 1,
      total_requests: 0,
      today_requests: 0,
      total_cost: 0,
      today_cost: 0,
      total_actual_cost: 0,
      today_actual_cost: 0,
      total_tokens: 0,
      today_tokens: 0,
      total_input_tokens: 0,
      total_output_tokens: 0,
      total_cache_creation_tokens: 0,
      total_cache_read_tokens: 0,
      today_input_tokens: 0,
      today_output_tokens: 0,
      today_cache_creation_tokens: 0,
      today_cache_read_tokens: 0,
      average_duration_ms: 0,
      rpm: 0,
      tpm: 0,
    })
    getDashboardTrend.mockResolvedValue({ trend: [] })
    getDashboardModels.mockResolvedValue({ models: [] })
  })

  afterEach(() => {
    document.body.innerHTML = ''
  })

  it('hides bonus wallet card for subsite users with $0.00 bonus and no bonus history', async () => {
    const authStore = useAuthStore()
    authStore.user = {
      id: 11,
      email: 'u@partner.test',
      username: 'u',
      role: 'user',
      balance: 10,
      concurrency: 2,
      status: 'active',
      is_subsite_user: true,
      subsite_bonus_balance: 0,
    } as any
    vi.spyOn(authStore, 'refreshUser').mockResolvedValue(authStore.user as any)
    getSubsiteBonusSummary.mockResolvedValue({
      balance: 0,
      total_redeemed: 0,
      total_consumed: 0,
      ledger: { items: [], total: 0, page: 1, page_size: 10, pages: 0 },
    })

    const wrapper = mount(DashboardView, { global: { stubs } })
    await flushPromises()

    expect(wrapper.find('[data-testid="dashboard-subsite-bonus-card"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('shows bonus wallet card when user holds positive bonus balance', async () => {
    const authStore = useAuthStore()
    authStore.user = {
      id: 12,
      email: 'u2@partner.test',
      username: 'u2',
      role: 'user',
      balance: 10,
      concurrency: 2,
      status: 'active',
      is_subsite_user: true,
      subsite_bonus_balance: 12.5,
    } as any
    vi.spyOn(authStore, 'refreshUser').mockResolvedValue(authStore.user as any)
    getSubsiteBonusSummary.mockResolvedValue({
      balance: 12.5,
      total_redeemed: 15,
      total_consumed: 2.5,
      ledger: { items: [], total: 2, page: 1, page_size: 10, pages: 1 },
    })

    const wrapper = mount(DashboardView, { global: { stubs } })
    await flushPromises()

    const card = wrapper.find('[data-testid="dashboard-subsite-bonus-card"]')
    expect(card.exists()).toBe(true)
    expect(card.find('[data-testid="dashboard-subsite-bonus-balance"]').text()).toContain('$12.50')
    expect(wrapper.find('[data-testid="dashboard-kpi-strip"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('keeps bonus wallet card accessible when balance is $0.00 but user has historical bonus activity', async () => {
    const authStore = useAuthStore()
    authStore.user = {
      id: 13,
      email: 'u3@partner.test',
      username: 'u3',
      role: 'user',
      balance: 10,
      concurrency: 2,
      status: 'active',
      is_subsite_user: true,
      subsite_bonus_balance: 0,
    } as any
    vi.spyOn(authStore, 'refreshUser').mockResolvedValue(authStore.user as any)
    getSubsiteBonusSummary.mockResolvedValue({
      balance: 0,
      total_redeemed: 20,
      total_consumed: 20,
      ledger: { items: [], total: 3, page: 1, page_size: 10, pages: 1 },
    })

    const wrapper = mount(DashboardView, { global: { stubs } })
    await flushPromises()

    expect(wrapper.find('[data-testid="dashboard-subsite-bonus-card"]').exists()).toBe(true)
    wrapper.unmount()
  })
})
