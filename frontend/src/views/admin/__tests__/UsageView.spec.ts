import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { defineComponent, ref } from 'vue'

import UsageView from '../UsageView.vue'
import DateRangePicker from '@/components/common/DateRangePicker.vue'

const observerAuth = vi.hoisted(() => ({ isAdminObserver: false }))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => observerAuth }))
beforeEach(() => { observerAuth.isAdminObserver = false })

const { list, exportList, createAdminExportJob, listAdminExportJobs, cancelAdminExportJob, downloadAdminExportJob, getStats, getSnapshotV2, getById, getAccountById, getModelStats, listErrorLogs, routeQuery } = vi.hoisted(() => {
  vi.stubGlobal('localStorage', {
    getItem: vi.fn(() => null),
    setItem: vi.fn(),
    removeItem: vi.fn(),
  })

  return {
    list: vi.fn(),
    exportList: vi.fn(),
    createAdminExportJob: vi.fn(),
    listAdminExportJobs: vi.fn(),
    cancelAdminExportJob: vi.fn(),
    downloadAdminExportJob: vi.fn(),
    getStats: vi.fn(),
    getSnapshotV2: vi.fn(),
    getById: vi.fn(),
    getAccountById: vi.fn(),
    getModelStats: vi.fn(),
    listErrorLogs: vi.fn(),
    routeQuery: {} as Record<string, string>,
  }
})

const messages: Record<string, string> = {
  'admin.dashboard.timeRange': 'Time Range',
  'admin.dashboard.day': 'Day',
  'admin.dashboard.hour': 'Hour',
  'admin.usage.failedToLoadUser': 'Failed to load user',
	'admin.usage.requestId': 'Request ID',
	'admin.usage.responseMsgId': 'Message ID',
	'admin.usage.upstreamRequestId': 'Upstream ID',
	'usage.requestedModel': 'Requested model',
	'usage.sentUpstreamModel': 'Sent upstream model',
	'usage.upstreamResponseModel': 'Upstream response model',
	'usage.upstreamModelMismatch': 'Upstream model mismatch',
	'common.yes': 'Yes',
	'common.no': 'No',
}

vi.mock('@/api/admin', () => ({
  adminAPI: {
    usage: {
      list,
      getStats,
    },
    dashboard: {
      getSnapshotV2,
      getModelStats,
    },
    users: {
      getById,
    },
    accounts: {
      getById: getAccountById,
    },
  },
}))

vi.mock('@/api/admin/usage', () => ({
  adminUsageAPI: {
    list: exportList,
    createExportJob: createAdminExportJob,
    listExportJobs: listAdminExportJobs,
    cancelExportJob: cancelAdminExportJob,
    downloadExportJob: downloadAdminExportJob,
  },
}))

vi.mock('@/api/admin/ops', () => ({
  listErrorLogs,
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError: vi.fn(),
    showWarning: vi.fn(),
    showSuccess: vi.fn(),
    showInfo: vi.fn(),
  }),
}))

vi.mock('@/utils/format', () => ({
  formatReasoningEffort: (value: string | null | undefined) => value ?? '-',
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => messages[key] ?? key,
    }),
  }
})

const routerPushMock = vi.fn()

vi.mock('vue-router', () => ({
  useRoute: () => ({
    query: routeQuery
  }),
  useRouter: () => ({
    push: routerPushMock
  })
}))

const AppLayoutStub = { template: '<div><slot /></div>' }
const UsageSpendHeroStub = { template: '<div><slot name="controls" /></div>' }
// 列设置现在是筛选卡「更多」菜单里的一项：页面通过 columnMenuItems 交给 UsageFilters 渲染。
// 桩把这些菜单项画成 usage-column-toggle-<key> 按钮，测试点它就是真实的切换列。
const UsageFiltersStub = defineComponent({
  props: {
    modelValue: { type: Object, default: () => ({}) },
    columnMenuItems: { type: Array, default: () => [] },
  },
  emits: ['update:modelValue', 'date-range-change', 'query', 'refresh', 'reset', 'export', 'export-csv', 'cleanup'],
  setup(_, { expose }) {
    const userKeyword = ref('')
    const accountKeyword = ref('')
    const advancedOpen = ref(false)
    let userSearchRevision = 0
    let accountSearchRevision = 0
    const setUserKeyword = (email: string) => {
      userSearchRevision += 1
      userKeyword.value = email
    }
    const setAccountKeyword = (name: string) => {
      accountSearchRevision += 1
      accountKeyword.value = name
    }
    const setAdvancedOpen = (open: boolean) => {
      advancedOpen.value = open
    }
    expose({
      getUserSearchRevision: () => userSearchRevision,
      getAccountSearchRevision: () => accountSearchRevision,
      setUserKeyword,
      setAccountKeyword,
      setAdvancedOpen,
      simulateUserInput: setUserKeyword,
    })
    return { userKeyword, accountKeyword, advancedOpen }
  },
  template: `
    <div>
      <span data-test="user-filter-label">{{ userKeyword }}</span>
      <span data-test="account-filter-label">{{ accountKeyword }}</span>
      <span data-test="advanced-open">{{ String(advancedOpen) }}</span>
      <button
        v-for="item in columnMenuItems"
        :key="item.value"
        :data-testid="'usage-column-toggle-' + item.value"
        @click="item.onUpdateChecked?.()"
      >{{ item.label }}</button>
      <slot name="after-reset" />
    </div>
  `,
})
const UsageTableStub = {
  props: ['columns'],
  emits: ['userClick'],
  template: '<div data-test="usage-table"><button class="user-click" @click="$emit(\'userClick\', 2)">user</button></div>',
}
const UserTokenRankingStub = {
  emits: ['select-user'],
  template: '<div data-test="ranking"><button class="pick-user" @click="$emit(\'select-user\', 5, \'rank@test.com\')">pick</button></div>',
}
const ModelDistributionChartStub = {
  props: ['metric'],
  emits: ['update:metric'],
  template: `
    <div data-test="model-chart">
      <span class="metric">{{ metric }}</span>
      <button class="switch-metric" @click="$emit('update:metric', 'actual_cost')">switch</button>
    </div>
  `,
}
const GroupDistributionChartStub = {
  props: ['metric'],
  emits: ['update:metric'],
  template: `
    <div data-test="group-chart">
      <span class="metric">{{ metric }}</span>
      <button class="switch-metric" @click="$emit('update:metric', 'actual_cost')">switch</button>
    </div>
  `,
}

const mountRouteFilteredUsageView = () => mount(UsageView, {
  global: { stubs: {
    AppLayout: AppLayoutStub, UsageStatsCards: true, UsageFilters: UsageFiltersStub,
    UsageTable: true, UsageCleanupDialog: true,
    UserBalanceHistoryModal: true, Pagination: true, Select: true,
    DateRangePicker: true, Icon: true, TokenUsageTrend: true, UsageSpendHero: UsageSpendHeroStub,
    ModelDistributionChart: true, GroupDistributionChart: true,
    EndpointDistributionChart: true, UserTokenRanking: true,
  } },
})

describe('admin UsageView route filters', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    Object.keys(routeQuery).forEach((key) => delete routeQuery[key])
    list.mockReset().mockResolvedValue({ items: [], total: 0, pages: 0 })
    getStats.mockReset().mockResolvedValue({
      total_requests: 0,
      total_input_tokens: 0,
      total_output_tokens: 0,
      total_cache_tokens: 0,
      total_tokens: 0,
      total_cost: 0,
      total_actual_cost: 0,
      average_duration_ms: 0,
    })
    getSnapshotV2.mockReset().mockResolvedValue({ trend: [], models: [], groups: [] })
    getModelStats.mockReset().mockResolvedValue({ models: [] })
    getById.mockReset()
  })

  afterEach(() => {
    Object.keys(routeQuery).forEach((key) => delete routeQuery[key])
    vi.useRealTimers()
  })

  it('keeps observer usage available without identity lookups, privileged tabs or actions', async () => {
    observerAuth.isAdminObserver = true
    routeQuery.user_id = '42'
    listErrorLogs.mockClear()
    exportList.mockClear()
    const wrapper = mountRouteFilteredUsageView()
    await flushPromises()
    expect(list).toHaveBeenCalledWith(expect.objectContaining({ user_id: 42 }), expect.anything())
    expect(getById).not.toHaveBeenCalled()
    expect(wrapper.findAll('[data-testid="usage-detail-tab"]')).toHaveLength(1)
    expect(wrapper.findComponent({ name: 'UsageCleanupDialog' }).exists()).toBe(false)
    expect(wrapper.findComponent({ name: 'UserBalanceHistoryModal' }).exists()).toBe(false)
    const vm = wrapper.vm as any
    vm.switchTab('errors')
    vm.handleUserClick(42)
    vm.openCleanupDialog()
    await vm.exportToExcel()
    await flushPromises()
    expect(listErrorLogs).not.toHaveBeenCalled()
    expect(getById).not.toHaveBeenCalled()
    expect(exportList).not.toHaveBeenCalled()
    expect(createAdminExportJob).not.toHaveBeenCalled()
    expect(vm.activeTab).toBe('usage')
    expect(vm.visibleColumns.map((column: { key: string }) => column.key)).not.toEqual(expect.arrayContaining(['user_balance', 'ip_address', 'endpoint', 'request_id', 'response_msg_id']))
    wrapper.unmount()
  })

  it('searches clicked IDs exactly and keeps the filter across pages', async () => {
    const wrapper = mountRouteFilteredUsageView()
    await flushPromises()
    ;(wrapper.vm as any).pagination.page = 4
    wrapper.findAllComponents({ name: 'UsageTable' }).at(-1)!.vm.$emit('requestIdClick', 'up%_stream')
    await flushPromises()
    expect(list).toHaveBeenLastCalledWith(expect.objectContaining({ page: 1, request_id: '=up%_stream' }), expect.anything())
    ;(wrapper.vm as any).handlePageChange(2)
    await flushPromises()
    expect(list).toHaveBeenLastCalledWith(expect.objectContaining({ page: 2, request_id: '=up%_stream' }), expect.anything())
    wrapper.unmount()
  })

  it('keeps account and group visible in flight even when completed-record columns hide them', async () => {
    const inflight = { id: -1, request_id: 'client:inflight-ui', inflight: true, account: { id: 19, name: 'upstream-demo' }, group: { id: 7, name: 'group-demo' } }
    list.mockImplementation((params: { inflight_only?: boolean }) => Promise.resolve({
      items: params.inflight_only ? [inflight] : [], total: params.inflight_only ? 1 : 0,
    }))
    const wrapper = mountRouteFilteredUsageView()
    await flushPromises()
    const vm = wrapper.vm as any
    vm.toggleColumn('account')
    vm.toggleColumn('group')
    await wrapper.get('[data-testid="inflight-toggle"]').trigger('click')
    await flushPromises()

    const tables = wrapper.findAllComponents({ name: 'UsageTable' })
    const activeTable = tables.find(table => (table.props('data') as any[])?.some(row => row.inflight))!
    expect(activeTable).toBeDefined()
    expect(activeTable.props('columns')).toEqual(expect.arrayContaining([
      expect.objectContaining({ key: 'account', sortable: false }),
      expect.objectContaining({ key: 'group', sortable: false }),
    ]))
    expect(tables.at(-1)!.props('columns')).not.toEqual(expect.arrayContaining([
      expect.objectContaining({ key: 'account' }), expect.objectContaining({ key: 'group' }),
    ]))
    expect(activeTable.props('data')).toEqual([inflight])
    expect(list).toHaveBeenCalledWith(expect.objectContaining({ inflight_only: true, page: 1, page_size: 10 }))
    wrapper.unmount()
  })

  it('preserves the observer column boundary when opening in-flight requests', async () => {
    observerAuth.isAdminObserver = true
    list.mockResolvedValue({ items: [{ id: -1, inflight: true, account: { id: 19, name: 'Account #19' } }], total: 1 })
    const wrapper = mountRouteFilteredUsageView()
    await flushPromises()
    await wrapper.get('[data-testid="inflight-toggle"]').trigger('click')
    await flushPromises()
    const activeTable = wrapper.findAllComponents({ name: 'UsageTable' }).at(0)!
    expect(activeTable.props('observer')).toBe(true)
    expect(activeTable.props('columns').map((column: { key: string }) => column.key)).not.toEqual(
      expect.arrayContaining(['endpoint', 'request_id', 'upstream_request_id', 'user_agent', 'ip_address']),
    )
    wrapper.unmount()
  })

  it.each([
    ['  =550e8400-e29b-41d4-a716-446655440000  ', '=550e8400-e29b-41d4-a716-446655440000'],
    ['  ^client:abc  ', '^client:abc'],
    ['  fragment%_  ', 'fragment%_'],
    ['   ', undefined],
  ])('trims ID search %s without changing its mode', async (input, expected) => {
    const wrapper = mountRouteFilteredUsageView()
    await flushPromises()
    ;(wrapper.vm as any).filters.request_id = input
    ;(wrapper.vm as any).applyFilters()
    await flushPromises()
    expect(list).toHaveBeenLastCalledWith(expect.objectContaining({ page: 1, request_id: expected }), expect.anything())
    wrapper.unmount()
  })

  it('shows the routed user while applying user_id to usage requests', async () => {
    routeQuery.user_id = '42'
    getById.mockResolvedValue({ id: 42, email: 'route-user@test.com' })

    const wrapper = mountRouteFilteredUsageView()
    await flushPromises()

    expect(getById).toHaveBeenCalledWith(42, true)
    expect(list).toHaveBeenCalledWith(expect.objectContaining({ user_id: 42 }), expect.anything())
    expect(wrapper.find('[data-test="user-filter-label"]').text()).toBe('route-user@test.com')
  })

  it('applies the detail filter range to logs, statistics and charts and resets pagination', async () => {
    const wrapper = mountRouteFilteredUsageView()
    await flushPromises()
    ;(wrapper.vm as any).pagination.page = 4
    const range = { startDate: '2026-10-03T04:43:28', endDate: '2026-10-03T05:02:08', preset: null }
    wrapper.findComponent(UsageFiltersStub).vm.$emit('date-range-change', range)
    await flushPromises()
    expect(list).toHaveBeenLastCalledWith(expect.objectContaining({
      page: 1, start_date: range.startDate, end_date: range.endDate,
    }), expect.anything())
    expect(getStats).toHaveBeenLastCalledWith(expect.objectContaining({
      start_date: range.startDate, end_date: range.endDate,
    }))
    expect(getSnapshotV2).toHaveBeenLastCalledWith(expect.objectContaining({
      start_date: range.startDate, end_date: range.endDate,
    }))
    expect(wrapper.findComponent({ name: 'DateRangePicker' }).attributes()).toMatchObject({
      startdate: range.startDate, enddate: range.endDate,
    })
    wrapper.unmount()
  })

  it('does not apply a stale routed user label after user_id changes', async () => {
    routeQuery.user_id = '42'
    let resolveLookup!: (user: { id: number; email: string }) => void
    getById.mockReturnValue(new Promise((resolve) => { resolveLookup = resolve }))

    const wrapper = mountRouteFilteredUsageView()
    await wrapper.vm.$nextTick()
    ;(wrapper.vm as any).filters.user_id = 84
    ;(wrapper.findComponent(UsageFiltersStub).vm as any).setUserKeyword('current-user@test.com')

    resolveLookup({ id: 42, email: 'stale-user@test.com' })
    await flushPromises()

    expect(wrapper.find('[data-test="user-filter-label"]').text()).toBe('current-user@test.com')
  })

  it('does not overwrite newer user input when the routed user lookup succeeds', async () => {
    routeQuery.user_id = '42'
    let resolveLookup!: (user: { id: number; email: string }) => void
    getById.mockReturnValue(new Promise((resolve) => { resolveLookup = resolve }))

    const wrapper = mountRouteFilteredUsageView()
    await wrapper.vm.$nextTick()
    ;(wrapper.findComponent(UsageFiltersStub).vm as any).simulateUserInput('new-search@test.com')

    resolveLookup({ id: 42, email: 'route-user@test.com' })
    await flushPromises()

    expect((wrapper.vm as any).filters.user_id).toBe(42)
    expect(wrapper.find('[data-test="user-filter-label"]').text()).toBe('new-search@test.com')
  })

  it('does not overwrite newer user input when the routed user lookup fails', async () => {
    routeQuery.user_id = '42'
    let rejectLookup!: (error: Error) => void
    getById.mockReturnValue(new Promise((_, reject) => { rejectLookup = reject }))

    const wrapper = mountRouteFilteredUsageView()
    await wrapper.vm.$nextTick()
    ;(wrapper.findComponent(UsageFiltersStub).vm as any).simulateUserInput('new-search@test.com')

    rejectLookup(new Error('lookup failed'))
    await flushPromises()

    expect((wrapper.vm as any).filters.user_id).toBe(42)
    expect(wrapper.find('[data-test="user-filter-label"]').text()).toBe('new-search@test.com')
  })

  it('shows the routed user ID when its label lookup fails', async () => {
    routeQuery.user_id = '42'
    getById.mockRejectedValue(new Error('lookup failed'))

    const wrapper = mountRouteFilteredUsageView()
    await flushPromises()

    expect(list).toHaveBeenCalledWith(expect.objectContaining({ user_id: 42 }), expect.anything())
    expect(wrapper.find('[data-test="user-filter-label"]').text()).toBe('42')
  })

  it('hydrates routed account_id, expands advanced filters, and resolves account label (#1234)', async () => {
    routeQuery.account_id = '7001'
    getAccountById.mockResolvedValueOnce({ id: 7001, name: 'Primary-Anthropic' })

    const wrapper = mountRouteFilteredUsageView()
    await flushPromises()

    expect(getAccountById).toHaveBeenCalledWith(7001)
    expect(list).toHaveBeenCalledWith(expect.objectContaining({ account_id: 7001 }), expect.anything())
    expect(wrapper.find('[data-test="account-filter-label"]').text()).toBe('Primary-Anthropic')
    expect(wrapper.find('[data-test="advanced-open"]').text()).toBe('true')
    expect((wrapper.vm as any).visibleColumns.map((c: { key: string }) => c.key)).toContain('user_balance')
    wrapper.unmount()
  })
})

describe('admin UsageView native compaction filter', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    list.mockReset().mockResolvedValue({ items: [], total: 0, pages: 0 })
    getStats.mockReset().mockResolvedValue({
      total_requests: 0,
      total_input_tokens: 0,
      total_output_tokens: 0,
      total_cache_tokens: 0,
      total_tokens: 0,
      total_cost: 0,
      total_actual_cost: 0,
      average_duration_ms: 0,
    })
    getSnapshotV2.mockReset().mockResolvedValue({ trend: [], models: [], groups: [] })
    getModelStats.mockReset().mockResolvedValue({ models: [] })
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('propagates the filter to list/stats/model/snapshot requests and clears it on reset', async () => {
    const wrapper = mountRouteFilteredUsageView()
    vi.advanceTimersByTime(120)
    await flushPromises()

    list.mockClear()
    getStats.mockClear()
    getModelStats.mockClear()
    getSnapshotV2.mockClear()

    ;(wrapper.vm as any).filters.native_compaction_v2 = true
    ;(wrapper.vm as any).applyFilters()
    await flushPromises()

    expect((wrapper.vm as any).breakdownFilters.native_compaction_v2).toBe(true)
    expect(list).toHaveBeenCalledWith(
      expect.objectContaining({ native_compaction_v2: true }),
      expect.anything()
    )
    expect(getStats).toHaveBeenCalledWith(expect.objectContaining({ native_compaction_v2: true }))
    expect(getModelStats).toHaveBeenCalledWith(expect.objectContaining({ native_compaction_v2: true }))
    expect(getSnapshotV2).toHaveBeenCalledWith(expect.objectContaining({ native_compaction_v2: true }))

    list.mockClear()
    getStats.mockClear()
    getModelStats.mockClear()
    getSnapshotV2.mockClear()

    ;(wrapper.vm as any).resetFilters()
    await flushPromises()

    expect((wrapper.vm as any).filters.native_compaction_v2).toBeNull()
    expect((wrapper.vm as any).breakdownFilters).not.toHaveProperty('native_compaction_v2')
    expect(list).toHaveBeenCalledWith(
      expect.objectContaining({ native_compaction_v2: null }),
      expect.anything()
    )
    expect(getStats).toHaveBeenCalledWith(expect.objectContaining({ native_compaction_v2: null }))
    expect(getModelStats).toHaveBeenCalledWith(expect.objectContaining({ native_compaction_v2: null }))
    expect(getSnapshotV2).toHaveBeenCalledWith(expect.objectContaining({ native_compaction_v2: null }))
  })
})

describe('admin UsageView distribution metric toggles', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    list.mockReset()
    getStats.mockReset()
    getSnapshotV2.mockReset()
    getById.mockReset()
    getModelStats.mockReset()

    list.mockResolvedValue({
      items: [],
      total: 0,
      pages: 0,
    })
    getStats.mockResolvedValue({
      total_requests: 0,
      total_input_tokens: 0,
      total_output_tokens: 0,
      total_cache_tokens: 0,
      total_tokens: 0,
      total_cost: 0,
      total_actual_cost: 0,
      average_duration_ms: 0,
    })
    getSnapshotV2.mockResolvedValue({
      trend: [],
      models: [],
      groups: [],
    })
    getModelStats.mockResolvedValue({ models: [] })
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('keeps previous model stats visible during refresh until new data arrives', async () => {
    // 首次加载返回 A
    getModelStats.mockResolvedValueOnce({ models: [{ model: 'A', total_tokens: 10 }] })

    const wrapper = mount(UsageView, {
      global: { stubs: {
        AppLayout: AppLayoutStub, UsageStatsCards: true, UsageFilters: UsageFiltersStub,
        UsageTable: true, UsageCleanupDialog: true,
        UserBalanceHistoryModal: true, AuditLogModal: true, Pagination: true, Select: true,
        DateRangePicker: true, Icon: true, TokenUsageTrend: true, UsageSpendHero: UsageSpendHeroStub,
        ModelDistributionChart: ModelDistributionChartStub, GroupDistributionChart: GroupDistributionChartStub,
        EndpointDistributionChart: true, UserTokenRanking: true,
      } },
    })
    vi.advanceTimersByTime(120)
    await flushPromises()
    expect((wrapper.vm as any).requestedModelStats).toEqual([{ model: 'A', total_tokens: 10 }])

    // 刷新:让第二次 getModelStats 处于 pending,断言旧数据 A 仍在(不被清空成 [])
    let resolveSecond: (v: any) => void = () => {}
    getModelStats.mockReturnValueOnce(new Promise((res) => { resolveSecond = res }))
    ;(wrapper.vm as any).refreshData()
    await flushPromises()
    expect((wrapper.vm as any).requestedModelStats).toEqual([{ model: 'A', total_tokens: 10 }])

    // 新数据到达后替换为 B
    resolveSecond({ models: [{ model: 'B', total_tokens: 20 }] })
    await flushPromises()
    expect((wrapper.vm as any).requestedModelStats).toEqual([{ model: 'B', total_tokens: 20 }])
  })

  it('keeps model and group metric toggles independent without refetching chart data', async () => {
    const wrapper = mount(UsageView, {
      global: {
        stubs: {
          AppLayout: AppLayoutStub,
          UsageStatsCards: true,
          UsageFilters: UsageFiltersStub,
          UsageTable: true,
          UsageCleanupDialog: true,
          UserBalanceHistoryModal: true,
          Pagination: true,
          Select: true,
          DateRangePicker: true,
          Icon: true,
          TokenUsageTrend: true,
          UsageSpendHero: UsageSpendHeroStub,
          ModelDistributionChart: ModelDistributionChartStub,
          GroupDistributionChart: GroupDistributionChartStub,
          UserTokenRanking: true,
        },
      },
    })

    vi.advanceTimersByTime(120)
    await flushPromises()

    expect(getSnapshotV2).toHaveBeenCalledTimes(1)
    const snapshotArgs = getSnapshotV2.mock.calls[0][0] as { start_date: string; end_date: string; granularity: string }
    expect(snapshotArgs.granularity).toBe('hour')
    expect(new Date(snapshotArgs.end_date).getTime() - new Date(snapshotArgs.start_date).getTime()).toBe(24 * 60 * 60 * 1000)

    const modelChart = wrapper.find('[data-test="model-chart"]')
    const groupChart = wrapper.find('[data-test="group-chart"]')

    expect(modelChart.find('.metric').text()).toBe('tokens')
    expect(groupChart.find('.metric').text()).toBe('tokens')

    await modelChart.find('.switch-metric').trigger('click')
    await flushPromises()

    expect(modelChart.find('.metric').text()).toBe('actual_cost')
    expect(groupChart.find('.metric').text()).toBe('tokens')
    expect(getSnapshotV2).toHaveBeenCalledTimes(1)

    await groupChart.find('.switch-metric').trigger('click')
    await flushPromises()

    expect(modelChart.find('.metric').text()).toBe('actual_cost')
    expect(groupChart.find('.metric').text()).toBe('actual_cost')
    expect(getSnapshotV2).toHaveBeenCalledTimes(1)
  })
})

describe('admin UsageView request ID column visibility', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.mocked(localStorage.getItem).mockReset().mockReturnValue(null)
    vi.mocked(localStorage.setItem).mockReset()
    list.mockReset().mockResolvedValue({ items: [], total: 0, pages: 0 })
    getStats.mockReset().mockResolvedValue({
      total_requests: 0, total_input_tokens: 0, total_output_tokens: 0,
      total_cache_tokens: 0, total_tokens: 0, total_cost: 0, total_actual_cost: 0, average_duration_ms: 0,
    })
    getSnapshotV2.mockReset().mockResolvedValue({ trend: [], models: [], groups: [] })
    getModelStats.mockReset().mockResolvedValue({ models: [] })
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('keeps request ID hidden by default and allows enabling it from column settings', async () => {
    const wrapper = mount(UsageView, {
      global: {
        stubs: {
          AppLayout: AppLayoutStub,
          UsageStatsCards: true,
          UsageFilters: UsageFiltersStub,
          UsageTable: UsageTableStub,
          UsageCleanupDialog: true,
          UserBalanceHistoryModal: true,
          AuditLogModal: true,
          Pagination: true,
          Select: true,
          DateRangePicker: true,
          Icon: true,
          TokenUsageTrend: true,
          UsageSpendHero: UsageSpendHeroStub,
          ModelDistributionChart: true,
          GroupDistributionChart: true,
          EndpointDistributionChart: true,
          UserTokenRanking: true,
        },
      },
    })
    await wrapper.vm.$nextTick()

    const usageTable = wrapper.findComponent(UsageTableStub)
    expect(usageTable.props('columns')).not.toEqual(
      expect.arrayContaining([expect.objectContaining({ key: 'request_id' })]),
    )

    await wrapper.get('[data-testid="usage-column-toggle-request_id"]').trigger('click')

    expect(usageTable.props('columns')).toEqual(
      expect.arrayContaining([expect.objectContaining({ key: 'request_id', label: 'Request ID' })]),
    )
    expect(localStorage.setItem).toHaveBeenCalledWith(
      'usage-hidden-columns-version',
      'upstream-request-id-hidden-by-default',
    )
  })

  it('keeps upstream ID hidden by default and allows enabling it from column settings', async () => {
    const wrapper = mount(UsageView, {
      global: {
        stubs: {
          AppLayout: AppLayoutStub,
          UsageStatsCards: true,
          UsageFilters: UsageFiltersStub,
          UsageTable: UsageTableStub,
          UsageCleanupDialog: true,
          UserBalanceHistoryModal: true,
          AuditLogModal: true,
          Pagination: true,
          Select: true,
          DateRangePicker: true,
          Icon: true,
          TokenUsageTrend: true,
          UsageSpendHero: UsageSpendHeroStub,
          ModelDistributionChart: true,
          GroupDistributionChart: true,
          EndpointDistributionChart: true,
          UserTokenRanking: true,
        },
      },
    })
    await wrapper.vm.$nextTick()

    const usageTable = wrapper.findComponent(UsageTableStub)
    expect(usageTable.props('columns')).not.toEqual(
      expect.arrayContaining([expect.objectContaining({ key: 'upstream_request_id' })]),
    )

    await wrapper.get('[data-testid="usage-column-toggle-upstream_request_id"]').trigger('click')

    expect(usageTable.props('columns')).toEqual(
      expect.arrayContaining([expect.objectContaining({ key: 'upstream_request_id', label: 'Upstream ID' })]),
    )
  })
})

describe('admin UsageView handleUserClick', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    list.mockReset()
    getStats.mockReset()
    getSnapshotV2.mockReset()
    getById.mockReset()

    list.mockResolvedValue({ items: [], total: 0, pages: 0 })
    getStats.mockResolvedValue({
      total_requests: 0, total_input_tokens: 0, total_output_tokens: 0,
      total_cache_tokens: 0, total_tokens: 0, total_cost: 0, total_actual_cost: 0, average_duration_ms: 0,
    })
    getSnapshotV2.mockResolvedValue({ trend: [], models: [], groups: [] })
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('opens user via include_deleted when clicking a usage row user', async () => {
    getById.mockResolvedValue({ id: 2, email: 'd@test.com', deleted_at: '2026-05-28T00:00:00Z' })

    const wrapper = mount(UsageView, {
      global: {
        stubs: {
          AppLayout: AppLayoutStub,
          UsageStatsCards: true,
          UsageFilters: UsageFiltersStub,
          UsageTable: UsageTableStub,
          UsageCleanupDialog: true,
          UserBalanceHistoryModal: true,
          AuditLogModal: true,
          Pagination: true,
          Select: true,
          DateRangePicker: true,
          Icon: true,
          TokenUsageTrend: true,
          UsageSpendHero: UsageSpendHeroStub,
          ModelDistributionChart: true,
          GroupDistributionChart: true,
          EndpointDistributionChart: true,
          UserTokenRanking: true,
        },
      },
    })

    vi.advanceTimersByTime(120)
    await flushPromises()

    await wrapper.find('[data-test="usage-table"] .user-click').trigger('click')
    await flushPromises()

    expect(getById).toHaveBeenCalledWith(2, true)
  })
})

describe('admin UsageView errors tab filter forwarding', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    list.mockReset()
    getStats.mockReset()
    getSnapshotV2.mockReset()
    getModelStats.mockReset()
    listErrorLogs.mockReset()

    list.mockResolvedValue({ items: [], total: 0, pages: 0 })
    getStats.mockResolvedValue({
      total_requests: 0, total_input_tokens: 0, total_output_tokens: 0,
      total_cache_tokens: 0, total_tokens: 0, total_cost: 0, total_actual_cost: 0, average_duration_ms: 0,
    })
    getSnapshotV2.mockResolvedValue({ trend: [], models: [], groups: [] })
    getModelStats.mockResolvedValue({ models: [] })
    listErrorLogs.mockResolvedValue({ items: [], total: 0, pages: 0 })
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('forwards model/account_id/group_id to listErrorLogs on the errors tab', async () => {
    const wrapper = mount(UsageView, {
      global: { stubs: {
        AppLayout: AppLayoutStub, UsageStatsCards: true, UsageFilters: UsageFiltersStub,
        UsageTable: true, UsageCleanupDialog: true,
        UserBalanceHistoryModal: true, AuditLogModal: true, Pagination: true, Select: true,
        DateRangePicker: true, Icon: true, TokenUsageTrend: true, UsageSpendHero: UsageSpendHeroStub,
        ModelDistributionChart: true, GroupDistributionChart: true, EndpointDistributionChart: true,
        UserTokenRanking: true, OpsErrorLogTable: true, OpsErrorDetailModal: true,
      } },
    })
    vi.advanceTimersByTime(120)
    await flushPromises()

    // 模拟用户在过滤器里选择了模型/账户/分组
    const vm = wrapper.vm as any
    vm.filters.model = 'gpt-5.3-codex'
    vm.filters.account_id = 7
    vm.filters.group_id = 3
    vm.filters.start_date = '2026-10-03T04:43:28'
    vm.filters.end_date = '2026-10-03T05:02:08'
    await flushPromises()

    // 切换到「错误请求」标签（第二个 tab 按钮）触发 loadAdminErrors
    const tabs = wrapper.findAll('[data-testid="usage-detail-tab"]')
    await tabs[1].trigger('click')
    await flushPromises()

    expect(listErrorLogs).toHaveBeenCalledWith(expect.objectContaining({
      view: 'all',
      model: 'gpt-5.3-codex',
      account_id: 7,
      group_id: 3,
      start_time: new Date('2026-10-03T04:43:28').toISOString(),
      end_time: new Date(new Date('2026-10-03T05:02:08').getTime() + 1000).toISOString(),
    }))
  })
})

describe('admin UsageView ranking tab', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    list.mockReset()
    getStats.mockReset()
    getSnapshotV2.mockReset()
    getModelStats.mockReset()

    list.mockResolvedValue({ items: [], total: 0, pages: 0 })
    getStats.mockResolvedValue({
      total_requests: 0, total_input_tokens: 0, total_output_tokens: 0,
      total_cache_tokens: 0, total_tokens: 0, total_cost: 0, total_actual_cost: 0, average_duration_ms: 0,
    })
    getSnapshotV2.mockResolvedValue({ trend: [], models: [], groups: [] })
    getModelStats.mockResolvedValue({ models: [] })
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('mounts ranking lazily and drill-down sets user filter then jumps back to usage tab', async () => {
    const wrapper = mount(UsageView, {
      global: { stubs: {
        AppLayout: AppLayoutStub, UsageStatsCards: true, UsageFilters: UsageFiltersStub,
        UsageTable: true, UsageCleanupDialog: true,
        UserBalanceHistoryModal: true, Pagination: true, Select: true,
        DateRangePicker: true, Icon: true, TokenUsageTrend: true, UsageSpendHero: UsageSpendHeroStub,
        ModelDistributionChart: true, GroupDistributionChart: true, EndpointDistributionChart: true,
        UserTokenRanking: UserTokenRankingStub, OpsErrorLogTable: true, OpsErrorDetailModal: true,
      } },
    })
    vi.advanceTimersByTime(120)
    await flushPromises()

    // 懒挂载:切到排行 tab 前不渲染
    expect(wrapper.find('[data-test="ranking"]').exists()).toBe(false)

    const tabs = wrapper.findAll('[data-testid="usage-detail-tab"]')
    expect(tabs).toHaveLength(3)
    await tabs[2].trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-test="ranking"]').exists()).toBe(true)

    // 下钻:设置 user_id、切回用量明细 tab 并按新筛选重新拉取列表
    list.mockClear()
    await wrapper.find('[data-test="ranking"] .pick-user').trigger('click')
    await flushPromises()

    expect((wrapper.vm as any).activeTab).toBe('usage')
    expect((wrapper.vm as any).filters.user_id).toBe(5)
    expect(list).toHaveBeenCalledWith(expect.objectContaining({ user_id: 5 }), expect.anything())
  })
})

describe('admin UsageView model audit export', () => {
	beforeEach(() => {
		vi.useFakeTimers()
		list.mockReset().mockResolvedValue({ items: [], total: 0, pages: 0 })
		exportList.mockReset().mockResolvedValue({
			items: [{
				id: 1,
				created_at: '2026-08-04T00:00:00Z',
				model: 'gpt-5.6-sol',
				upstream_model: 'gpt-5.5',
				upstream_response_model: 'gpt-5.4',
				upstream_model_mismatch: true,
				request_type: 'sync',
				input_tokens: 1,
				output_tokens: 1,
				cache_read_tokens: 0,
				cache_creation_tokens: 0,
				duration_ms: 10,
			}],
			total: 1,
			pages: 1,
		})
		getStats.mockReset().mockResolvedValue({
			total_requests: 0, total_input_tokens: 0, total_output_tokens: 0,
			total_cache_tokens: 0, total_tokens: 0, total_cost: 0, total_actual_cost: 0, average_duration_ms: 0,
		})
		getSnapshotV2.mockReset().mockResolvedValue({ trend: [], models: [], groups: [] })
		getModelStats.mockReset().mockResolvedValue({ models: [] })
		createAdminExportJob.mockReset().mockResolvedValue({
			id: 701,
			scope: 'admin',
			actor_user_id: 1,
			format: 'xlsx',
			locale: 'zh',
			status: 'pending',
			total_rows: 0,
			processed_rows: 0,
			truncated: false,
			file_name: 'usage_2026-08-03_to_2026-08-04.xlsx',
			content_type: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
			file_size_bytes: 0,
			created_at: '2026-08-04T00:00:00Z',
			updated_at: '2026-08-04T00:00:00Z',
		})
		listAdminExportJobs.mockReset().mockResolvedValue([])
		cancelAdminExportJob.mockReset()
		downloadAdminExportJob.mockReset()
	})

	afterEach(() => {
		vi.useRealTimers()
	})

	it('queues server-side async Excel and CSV exports with active filters', async () => {
		const wrapper = mountRouteFilteredUsageView()
		vi.advanceTimersByTime(120)
		await flushPromises()
		;(wrapper.vm as any).filters.native_compaction_v2 = true
		;(wrapper.vm as any).filters.upstream_model_mismatch = true

		await (wrapper.vm as any).exportToExcel('xlsx')
		await flushPromises()

		expect(createAdminExportJob).toHaveBeenCalledWith(
			expect.objectContaining({
				format: 'xlsx',
				native_compaction_v2: true,
				upstream_model_mismatch: true,
			})
		)
		expect(exportList).not.toHaveBeenCalled()

		await (wrapper.vm as any).exportToExcel('csv')
		await flushPromises()
		expect(createAdminExportJob).toHaveBeenLastCalledWith(
			expect.objectContaining({
				format: 'csv',
				native_compaction_v2: true,
			})
		)
		wrapper.unmount()
	})

	it('restores in-progress admin export tasks on mount after page refresh', async () => {
		listAdminExportJobs.mockResolvedValueOnce([
			{
				id: 702,
				scope: 'admin',
				actor_user_id: 1,
				format: 'xlsx',
				locale: 'zh',
				status: 'running',
				total_rows: 0,
				processed_rows: 5000,
				truncated: false,
				file_name: 'usage_2026-08-03_to_2026-08-04.xlsx',
				content_type: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
				file_size_bytes: 0,
				created_at: '2026-08-04T00:00:00Z',
				updated_at: '2026-08-04T00:00:05Z',
			},
		])
		const wrapper = mountRouteFilteredUsageView()
		await flushPromises()

		expect(listAdminExportJobs).toHaveBeenCalledWith(20)
		expect((wrapper.vm as any).asyncExport.activeCount.value).toBe(1)
		wrapper.unmount()
	})
})

const sliderDateRangeStub = (range: { startDate: string; endDate: string } | null) =>
  defineComponent({
    name: 'DateRangePicker',
    props: ['startDate', 'endDate', 'includeTime'],
    emits: ['update:startDate', 'update:endDate', 'change'],
    setup(_, { expose }) {
      expose({ refreshActivePreset: () => range })
      return () => null
    },
  })

describe('admin UsageView refresh window', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    Object.keys(routeQuery).forEach((key) => delete routeQuery[key])
    list.mockReset().mockResolvedValue({ items: [], total: 0, pages: 0 })
    getStats.mockReset().mockResolvedValue({
      total_requests: 0,
      total_input_tokens: 0,
      total_output_tokens: 0,
      total_cache_tokens: 0,
      total_tokens: 0,
      total_cost: 0,
      total_actual_cost: 0,
      average_duration_ms: 0,
    })
    getSnapshotV2.mockReset().mockResolvedValue({ trend: [], models: [], groups: [] })
    getModelStats.mockReset().mockResolvedValue({ models: [] })
    getById.mockReset()
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  const mountWithSlider = (stub: unknown) => mount(UsageView, {
    global: { stubs: {
      AppLayout: AppLayoutStub, UsageStatsCards: true, UsageFilters: UsageFiltersStub,
      UsageTable: true, UsageCleanupDialog: true,
      UserBalanceHistoryModal: true, Pagination: true, Select: true,
      DateRangePicker: stub, Icon: true, TokenUsageTrend: true, UsageSpendHero: UsageSpendHeroStub,
      ModelDistributionChart: true, GroupDistributionChart: true,
      EndpointDistributionChart: true, UserTokenRanking: true,
    } },
  })

  it('slides an active preset window to now and reloads from page 1', async () => {
    const wrapper = mountWithSlider(sliderDateRangeStub({ startDate: '2026-10-17T10:44:00', endDate: '2026-10-17T10:44:00' }))
    vi.advanceTimersByTime(120)
    await flushPromises()
    list.mockClear()
    ;(wrapper.vm as any).pagination.page = 3
    ;(wrapper.vm as any).refreshData()
    await flushPromises()
    expect(list).toHaveBeenLastCalledWith(
      expect.objectContaining({ page: 1, start_date: '2026-10-17T10:44:00', end_date: '2026-10-17T10:44:00' }),
      expect.anything(),
    )
    wrapper.unmount()
  })

  it('keeps a custom window untouched when refreshing', async () => {
    const wrapper = mountWithSlider(sliderDateRangeStub(null))
    vi.advanceTimersByTime(120)
    await flushPromises()
    const initial = { ...(list.mock.calls.at(-1)?.[0] ?? {}) }
    list.mockClear()
    ;(wrapper.vm as any).refreshData()
    await flushPromises()
    const after = list.mock.calls.at(-1)?.[0] ?? {}
    expect(after.start_date).toBe(initial.start_date)
    expect(after.end_date).toBe(initial.end_date)
    expect(list).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })

  it('slides an active preset window and forces fresh list/stats/model/charts reload when clicking Query without filter edits (#1366)', async () => {
    const wrapper = mountWithSlider(
      sliderDateRangeStub({ startDate: '2026-10-16T10:44:00', endDate: '2026-10-17T10:44:00' }),
    )
    vi.advanceTimersByTime(120)
    await flushPromises()

    list.mockClear()
    getStats.mockClear()
    getModelStats.mockClear()
    getSnapshotV2.mockClear()

    const vm = wrapper.vm as any
    vm.pagination.page = 3
    wrapper.findComponent(UsageFiltersStub).vm.$emit('query')
    await flushPromises()

    expect(list).toHaveBeenCalledTimes(1)
    expect(list).toHaveBeenLastCalledWith(
      expect.objectContaining({
        page: 1,
        start_date: '2026-10-16T10:44:00',
        end_date: '2026-10-17T10:44:00',
      }),
      expect.anything(),
    )
    expect(getStats).toHaveBeenCalledTimes(1)
    expect(getStats).toHaveBeenLastCalledWith(
      expect.objectContaining({
        start_date: '2026-10-16T10:44:00',
        end_date: '2026-10-17T10:44:00',
        nocache: 1,
      }),
    )
    expect(getModelStats).toHaveBeenCalledTimes(1)
    expect(getModelStats).toHaveBeenLastCalledWith(
      expect.objectContaining({
        start_date: '2026-10-16T10:44:00',
        end_date: '2026-10-17T10:44:00',
        refresh: true,
      }),
    )
    expect(getSnapshotV2).toHaveBeenCalledTimes(1)
    expect(getSnapshotV2).toHaveBeenLastCalledWith(
      expect.objectContaining({
        start_date: '2026-10-16T10:44:00',
        end_date: '2026-10-17T10:44:00',
        refresh: true,
      }),
    )
    expect(vm.filters.end_date).toBe('2026-10-17T10:44:00')
    expect(vm.draftFilters.end_date).toBe('2026-10-17T10:44:00')
    wrapper.unmount()
  })

  it('keeps a custom range untouched on Query while still forcing fresh list, stats, charts, and ranking reload (#1366)', async () => {
    const rankingReloadSpy = vi.fn()
    const ReloadableRankingStub = defineComponent({
      setup(_, { expose }) {
        expose({ reload: rankingReloadSpy })
        return () => null
      },
    })
    const wrapper = mount(UsageView, {
      global: {
        stubs: {
          AppLayout: AppLayoutStub,
          UsageStatsCards: true,
          UsageFilters: UsageFiltersStub,
          UsageTable: true,
          UsageCleanupDialog: true,
          UserBalanceHistoryModal: true,
          Pagination: true,
          Select: true,
          DateRangePicker: sliderDateRangeStub(null),
          Icon: true,
          TokenUsageTrend: true,
          UsageSpendHero: UsageSpendHeroStub,
          ModelDistributionChart: true,
          GroupDistributionChart: true,
          EndpointDistributionChart: true,
          UserTokenRanking: ReloadableRankingStub,
        },
      },
    })
    vi.advanceTimersByTime(120)
    await flushPromises()

    // Mount the ranking tab once so rankingMounted is true
    const tabs = wrapper.findAll('[data-testid="usage-detail-tab"]')
    await tabs[2].trigger('click')
    await flushPromises()

    const initial = { ...(list.mock.calls.at(-1)?.[0] ?? {}) }
    list.mockClear()
    getStats.mockClear()
    getModelStats.mockClear()
    getSnapshotV2.mockClear()
    rankingReloadSpy.mockClear()

    wrapper.findComponent(UsageFiltersStub).vm.$emit('query')
    await flushPromises()

    expect(list).toHaveBeenCalledTimes(1)
    expect(list.mock.calls[0][0].start_date).toBe(initial.start_date)
    expect(list.mock.calls[0][0].end_date).toBe(initial.end_date)
    expect(getStats).toHaveBeenCalledWith(expect.objectContaining({
      start_date: initial.start_date,
      end_date: initial.end_date,
      nocache: 1,
    }))
    expect(getModelStats).toHaveBeenCalledWith(expect.objectContaining({ refresh: true }))
    expect(getSnapshotV2).toHaveBeenCalledWith(expect.objectContaining({ refresh: true }))
    expect(rankingReloadSpy).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })

  it('advances the real DateRangePicker rolling 24h window to now when clicking Query minutes after page load (#1366)', async () => {
    vi.setSystemTime(new Date(2026, 9, 17, 10, 0, 0))
    const wrapper = mountWithSlider(DateRangePicker)
    vi.advanceTimersByTime(120)
    await flushPromises()

    expect(list).toHaveBeenLastCalledWith(
      expect.objectContaining({
        start_date: '2026-10-16T10:00:00',
        end_date: '2026-10-17T10:00:00',
      }),
      expect.anything(),
    )

    // 15 minutes pass; new usage arrives after 10:00:00.
    vi.setSystemTime(new Date(2026, 9, 17, 10, 15, 30))
    list.mockClear()
    getStats.mockClear()

    wrapper.findComponent(UsageFiltersStub).vm.$emit('query')
    await flushPromises()

    expect(list).toHaveBeenLastCalledWith(
      expect.objectContaining({
        page: 1,
        start_date: '2026-10-16T10:15:30',
        end_date: '2026-10-17T10:15:30',
      }),
      expect.anything(),
    )
    expect(getStats).toHaveBeenLastCalledWith(
      expect.objectContaining({
        start_date: '2026-10-16T10:15:30',
        end_date: '2026-10-17T10:15:30',
        nocache: 1,
      }),
    )
    wrapper.unmount()
  })
})

// 手动查询：面板改动只落草稿，点「查询」/重置才请求；刷新、导出、清理只读已生效条件。
describe('admin UsageView manual query', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    Object.keys(routeQuery).forEach((key) => delete routeQuery[key])
    list.mockReset().mockResolvedValue({ items: [], total: 0, pages: 0 })
    exportList.mockReset().mockResolvedValue({ items: [], total: 0, pages: 0 })
    getStats.mockReset().mockResolvedValue({
      total_requests: 0, total_input_tokens: 0, total_output_tokens: 0,
      total_cache_tokens: 0, total_tokens: 0, total_cost: 0, total_actual_cost: 0, average_duration_ms: 0,
    })
    getSnapshotV2.mockReset().mockResolvedValue({ trend: [], models: [], groups: [] })
    getModelStats.mockReset().mockResolvedValue({ models: [] })
    listErrorLogs.mockReset().mockResolvedValue({ items: [], total: 0, pages: 0 })
    getById.mockReset()
    createAdminExportJob.mockReset()
    listAdminExportJobs.mockReset().mockResolvedValue([])
    cancelAdminExportJob.mockReset()
    downloadAdminExportJob.mockReset()
  })

  afterEach(() => {
    Object.keys(routeQuery).forEach((key) => delete routeQuery[key])
    vi.useRealTimers()
  })

  const mountView = async () => {
    const wrapper = mountRouteFilteredUsageView()
    vi.advanceTimersByTime(120)
    await flushPromises()
    // 清掉挂载期请求，只看用户操作产生的请求
    list.mockClear()
    getStats.mockClear()
    getSnapshotV2.mockClear()
    getModelStats.mockClear()
    return wrapper
  }

  it('keeps draft edits local and only requests after the query event', async () => {
    const wrapper = await mountView()
    const vm = wrapper.vm as any
    const panel = wrapper.findComponent(UsageFiltersStub)
    const draft = panel.props('modelValue') as Record<string, any>

    draft.model = 'gpt-draft'
    draft.billing_type = 1
    await flushPromises()

    expect(vm.filters.model).toBeUndefined()
    expect(vm.filters.billing_type).toBeNull()
    expect(list).not.toHaveBeenCalled()
    expect(getStats).not.toHaveBeenCalled()
    expect(getSnapshotV2).not.toHaveBeenCalled()
    expect(getModelStats).not.toHaveBeenCalled()

    vm.pagination.page = 4
    panel.vm.$emit('query')
    await flushPromises()

    expect(list).toHaveBeenCalledTimes(1)
    expect(list).toHaveBeenCalledWith(
      expect.objectContaining({ page: 1, model: 'gpt-draft', billing_type: 1 }),
      expect.anything(),
    )
    expect(getStats).toHaveBeenCalledWith(expect.objectContaining({ model: 'gpt-draft', billing_type: 1 }))
    expect(getSnapshotV2).toHaveBeenCalledWith(expect.objectContaining({ model: 'gpt-draft' }))
    expect(vm.filters.model).toBe('gpt-draft')
    expect(vm.pagination.page).toBe(1)
    wrapper.unmount()
  })

  it('reset clears the draft and immediately queries default conditions', async () => {
    const wrapper = await mountView()
    const vm = wrapper.vm as any
    const panel = wrapper.findComponent(UsageFiltersStub)

    ;(panel.props('modelValue') as Record<string, any>).model = 'stale-draft'
    panel.vm.$emit('reset')
    await flushPromises()

    expect(vm.filters.model).toBeUndefined()
    expect(vm.draftFilters.model).toBeUndefined()
    const lastParams = list.mock.calls.at(-1)?.[0] ?? {}
    expect(lastParams).toEqual(expect.objectContaining({ page: 1, billing_type: null }))
    expect(lastParams.model).toBeUndefined()
    wrapper.unmount()
  })

  it('exports with applied filters, not unsaved draft values', async () => {
    createAdminExportJob.mockReset().mockResolvedValue({
      id: 703,
      scope: 'admin',
      actor_user_id: 1,
      format: 'xlsx',
      locale: 'zh',
      status: 'pending',
      total_rows: 0,
      processed_rows: 0,
      truncated: false,
      file_name: 'usage.xlsx',
      content_type: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
      file_size_bytes: 0,
      created_at: '2026-08-04T00:00:00Z',
      updated_at: '2026-08-04T00:00:00Z',
    })
    listAdminExportJobs.mockReset().mockResolvedValue([])
    const wrapper = await mountView()
    const vm = wrapper.vm as any
    const panel = wrapper.findComponent(UsageFiltersStub)

    ;(panel.props('modelValue') as Record<string, any>).model = 'draft-only'
    await flushPromises()

    await vm.exportToExcel()
    await flushPromises()
    expect(createAdminExportJob).toHaveBeenCalledWith(
      expect.not.objectContaining({ model: 'draft-only' }),
    )

    createAdminExportJob.mockClear()
    panel.vm.$emit('query')
    await flushPromises()
    await vm.exportToExcel()
    await flushPromises()
    expect(createAdminExportJob).toHaveBeenCalledWith(
      expect.objectContaining({ model: 'draft-only' }),
    )
    wrapper.unmount()
  })

  it('refreshes and cleans up with applied filters while a newer draft is pending', async () => {
    const wrapper = await mountView()
    const vm = wrapper.vm as any
    const panel = wrapper.findComponent(UsageFiltersStub)

    ;(panel.props('modelValue') as Record<string, any>).model = 'draft-only'
    await flushPromises()

    vm.refreshData()
    await flushPromises()
    expect(list).toHaveBeenLastCalledWith(
      expect.not.objectContaining({ model: 'draft-only' }),
      expect.anything(),
    )

    const cleanupDialog = wrapper.findComponent({ name: 'UsageCleanupDialog' })
    expect(cleanupDialog.props('filters')).toEqual(expect.not.objectContaining({ model: 'draft-only' }))
    wrapper.unmount()
  })
})
