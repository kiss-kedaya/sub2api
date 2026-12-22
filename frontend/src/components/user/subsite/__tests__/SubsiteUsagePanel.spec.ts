import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import SubsiteUsagePanel from '../SubsiteUsagePanel.vue'

const {
  saveAsMock,
  showSuccessMock,
  showErrorMock,
  listUsageMock,
  listUsageErrorsMock,
  getUsageErrorDetailMock,
  getUsageStatsMock,
  getUsageTrendMock,
  getUsageModelsMock,
  getUsageUserBreakdownMock,
  getBrandMock,
  updateBrandMock,
  exportUsageCsvMock,
  searchUsageUsersMock,
  searchUsageApiKeysMock,
  listUsageGroupsMock,
  listSelfOperatedAccountsMock,
} = vi.hoisted(() => ({
  saveAsMock: vi.fn(),
  showSuccessMock: vi.fn(),
  showErrorMock: vi.fn(),
  listUsageMock: vi.fn(),
  listUsageErrorsMock: vi.fn(),
  getUsageErrorDetailMock: vi.fn(),
  getUsageStatsMock: vi.fn(),
  getUsageTrendMock: vi.fn(),
  getUsageModelsMock: vi.fn(),
  getUsageUserBreakdownMock: vi.fn(),
  getBrandMock: vi.fn(),
  updateBrandMock: vi.fn(),
  exportUsageCsvMock: vi.fn(),
  searchUsageUsersMock: vi.fn(),
  searchUsageApiKeysMock: vi.fn(),
  listUsageGroupsMock: vi.fn(),
  listSelfOperatedAccountsMock: vi.fn(),
}))

vi.mock('@/utils/downloadBlob', () => ({
  downloadBlob: (...args: unknown[]) => saveAsMock(...args),
}))

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) =>
        params ? `${key}:${JSON.stringify(params)}` : key,
      locale: { value: 'en' },
    }),
  }
})

vi.mock('@/stores', () => ({
  useAppStore: () => ({
    showSuccess: showSuccessMock,
    showError: showErrorMock,
  }),
}))

vi.mock('@/api/subsiteAdmin', () => ({
  subsiteAdminAPI: {
    listUsage: (...args: unknown[]) => listUsageMock(...args),
    listUsageErrors: (...args: unknown[]) => listUsageErrorsMock(...args),
    getUsageErrorDetail: (...args: unknown[]) => getUsageErrorDetailMock(...args),
    getUsageStats: (...args: unknown[]) => getUsageStatsMock(...args),
    getUsageTrend: (...args: unknown[]) => getUsageTrendMock(...args),
    getUsageModels: (...args: unknown[]) => getUsageModelsMock(...args),
    getUsageUserBreakdown: (...args: unknown[]) => getUsageUserBreakdownMock(...args),
    getBrand: (...args: unknown[]) => getBrandMock(...args),
    updateBrand: (...args: unknown[]) => updateBrandMock(...args),
    exportUsageCsv: (...args: unknown[]) => exportUsageCsvMock(...args),
    searchUsageUsers: (...args: unknown[]) => searchUsageUsersMock(...args),
    searchUsageApiKeys: (...args: unknown[]) => searchUsageApiKeysMock(...args),
    listUsageGroups: (...args: unknown[]) => listUsageGroupsMock(...args),
    listSelfOperatedAccounts: (...args: unknown[]) => listSelfOperatedAccountsMock(...args),
  },
}))

const setUserKeywordSpy = vi.fn()
const setAccountKeywordSpy = vi.fn()
const setAdvancedOpenSpy = vi.fn()
const refreshActivePresetSpy = vi.fn<() => { startDate: string; endDate: string } | null>(() => null)
const resetToPresetSpy = vi.fn<(preset: string) => { startDate: string; endDate: string } | null>(() => null)

function mountPanel() {
  return mount(SubsiteUsagePanel, {
    global: {
      stubs: {
        UsageStatsCards: {
          name: 'UsageStatsCards',
          props: ['stats', 'loading', 'showAccountCost', 'strikeStandardCost', 'ownerCostLabel'],
          template: '<div data-testid="usage-stats-cards-stub" />',
        },
        TokenUsageTrend: {
          name: 'TokenUsageTrend',
          props: ['trendData', 'loading', 'error'],
          template: '<div data-testid="token-usage-trend-stub" :data-error="String(Boolean(error))" />',
        },
        ModelDistributionChart: {
          name: 'ModelDistributionChart',
          props: [
            'modelStats',
            'loading',
            'modelStatsError',
            'metric',
            'showSourceToggle',
            'showMetricToggle',
            'enableBreakdown',
            'showAccountCost',
          ],
          template: '<div data-testid="model-distribution-chart-stub" :data-error="String(Boolean(modelStatsError))" />',
        },
        Select: {
          name: 'Select',
          props: ['modelValue', 'options'],
          emits: ['update:modelValue'],
          template: '<select data-testid="granularity-select-stub" :value="modelValue" @change="$emit(\'update:modelValue\', $event.target.value)"><option v-for="o in options" :key="o.value" :value="o.value">{{ o.label }}</option></select>',
        },
        UsageFilters: {
          name: 'UsageFilters',
          props: [
            'modelValue',
            'startDate',
            'endDate',
            'exporting',
            'modelOptions',
            'searchUsersFn',
            'searchApiKeysFn',
            'searchAccountsFn',
            'loadGroupsFn',
            'showCleanup',
            'showAccountFilter',
            'showUpstreamAuditFilter',
            'showBillingModeFilter',
            'showExcelExport',
            'showUsageDetailFilters',
            'columnMenuItems',
          ],
          methods: {
            setUserKeyword: (...args: unknown[]) => setUserKeywordSpy(...args),
            setAccountKeyword: (...args: unknown[]) => setAccountKeywordSpy(...args),
            setAdvancedOpen: (...args: unknown[]) => setAdvancedOpenSpy(...args),
            getUserSearchRevision: () => 0,
            refreshActivePreset: () => refreshActivePresetSpy(),
            resetToPreset: (preset: string) => resetToPresetSpy(preset),
          },
          emits: ['query', 'refresh', 'reset', 'export-csv', 'date-range-change'],
          template: '<div data-testid="usage-filters-stub"><slot name="after-reset" /></div>',
        },
        UsageTable: {
          name: 'UsageTable',
          props: ['data', 'loading', 'columns', 'showAccountBilling', 'showUpstreamEndpoint', 'ownerCostLabel', 'distributedUpstreamLabel'],
          emits: ['sort', 'user-click'],
          template: '<div data-testid="usage-table-stub"><button data-testid="trigger-user-click" @click="$emit(\'user-click\', 910001)">user</button></div>',
        },
        UserErrorRequestsTable: {
          name: 'UserErrorRequestsTable',
          props: ['rows', 'total', 'loading', 'page', 'pageSize', 'pageSizeOptions', 'showUserColumn', 'userColumnLabel', 'fetchDetailFn', 'detailLabels', 'flat'],
          emits: ['update:page', 'update:pageSize', 'sort', 'user-click'],
          template: '<div data-testid="user-error-requests-table-stub"><button data-testid="trigger-error-user-click" @click="$emit(\'user-click\', 910002)">err-user</button></div>',
        },
        Pagination: {
          props: ['page', 'total', 'pageSize'],
          template: '<div data-testid="pagination-stub" />',
        },
        UButton: {
          props: ['label', 'loading'],
          emits: ['click'],
          template: '<button @click="$emit(\'click\')">{{ label }}</button>',
        },
      },
    },
  })
}

describe('SubsiteUsagePanel', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    localStorage.clear()
    listUsageMock.mockResolvedValue({
      items: [
        {
          id: 7001,
          user_id: 910001,
          model: 'claude-sonnet-4-6',
          actual_cost: 0.02,
          total_cost: 0.015,
          created_at: '2026-10-01T00:00:00Z',
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    listUsageErrorsMock.mockResolvedValue({
      items: [
        {
          id: 8001,
          user_id: 910002,
          user_email: 'buyer@sub.test',
          model: 'claude-sonnet-4-6',
          inbound_endpoint: '/v1/messages',
          status_code: 502,
          category: 'upstream',
          platform: 'anthropic',
          message: 'upstream failed',
          key_name: 'buyer-key',
          key_deleted: false,
          is_self_operated: false,
          created_at: '2026-10-01T01:00:00Z',
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    getUsageStatsMock.mockResolvedValue({
      total_requests: 1,
      total_input_tokens: 100,
      total_output_tokens: 50,
      total_cache_tokens: 0,
      total_cache_creation_tokens: 0,
      total_cache_read_tokens: 0,
      total_tokens: 150,
      total_cost: 0.015,
      total_actual_cost: 0.02,
      total_account_cost: 0,
      average_duration_ms: 420,
    })
    exportUsageCsvMock.mockResolvedValue(new Blob(['\ufeffid\n7001\n'], { type: 'text/csv' }))
    getUsageTrendMock.mockResolvedValue({
      trend: [
        {
          date: '2026-10-01',
          requests: 1,
          input_tokens: 100,
          output_tokens: 50,
          cache_creation_tokens: 0,
          cache_read_tokens: 0,
          total_tokens: 150,
          cost: 0.015,
          actual_cost: 0.02,
        },
      ],
      start_date: '2026-10-01',
      end_date: '2026-10-01',
      granularity: 'hour',
    })
    getUsageModelsMock.mockResolvedValue({
      models: [
        {
          model: 'claude-sonnet-4-6',
          requests: 1,
          input_tokens: 100,
          output_tokens: 50,
          cache_creation_tokens: 0,
          cache_read_tokens: 0,
          total_tokens: 150,
          cost: 0.015,
          actual_cost: 0.02,
        },
      ],
      start_date: '2026-10-01',
      end_date: '2026-10-01',
    })
    searchUsageUsersMock.mockResolvedValue([])
    searchUsageApiKeysMock.mockResolvedValue([])
    listUsageGroupsMock.mockResolvedValue([])
    listSelfOperatedAccountsMock.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20, pages: 1 })
    setUserKeywordSpy.mockReset()
    setAccountKeywordSpy.mockReset()
    setAdvancedOpenSpy.mockReset()
    refreshActivePresetSpy.mockReset().mockReturnValue(null)
    resetToPresetSpy.mockReset().mockReturnValue(null)
    getUsageUserBreakdownMock.mockResolvedValue({
      users: [
        {
          user_id: 910001,
          email: 'sub-user@example.test',
          requests: 10,
          input_tokens: 1000,
          output_tokens: 500,
          cache_tokens: 0,
          total_tokens: 1500,
          cost: 0.15,
          actual_cost: 0.2,
        },
      ],
      start_date: '2026-10-01',
      end_date: '2026-10-01',
    })
    getBrandMock.mockResolvedValue({
      site_name: 'Sub72',
      logo_url: '',
      contact_url: '',
      footer_text: '',
      usage_ranking_public_enabled: false,
    })
    updateBrandMock.mockResolvedValue({
      site_name: 'Sub72',
      logo_url: '',
      contact_url: '',
      footer_text: '',
      usage_ranking_public_enabled: true,
    })
  })

  it('loads usage & stats on mount with isolated props and redacted columns', async () => {
    const wrapper = mountPanel()
    await flushPromises()

    expect(listUsageMock).toHaveBeenCalledTimes(1)
    expect(getUsageStatsMock).toHaveBeenCalledTimes(1)
    expect(getUsageTrendMock).toHaveBeenCalledTimes(1)
    expect(getUsageModelsMock).toHaveBeenCalledTimes(1)

    const statsCards = wrapper.findComponent({ name: 'UsageStatsCards' })
    expect(statsCards.props('showAccountCost')).toBe(false)
    expect(statsCards.props('strikeStandardCost')).toBe(false)
    expect(statsCards.props('ownerCostLabel')).toBe('subsiteAdmin.usage.ownerCost')

    const trendChart = wrapper.findComponent({ name: 'TokenUsageTrend' })
    expect(trendChart.exists()).toBe(true)
    expect(trendChart.props('trendData')).toHaveLength(1)

    const modelChart = wrapper.findComponent({ name: 'ModelDistributionChart' })
    expect(modelChart.exists()).toBe(true)
    expect(modelChart.props('showAccountCost')).toBe(false)
    expect(modelChart.props('showSourceToggle')).toBe(false)
    expect(modelChart.props('enableBreakdown')).toBe(false)
    expect(modelChart.props('modelStats')).toHaveLength(1)

    const filters = wrapper.findComponent({ name: 'UsageFilters' })
    expect(filters.props('showCleanup')).toBe(false)
    expect(filters.props('showAccountFilter')).toBe(true)
    expect(typeof filters.props('searchAccountsFn')).toBe('function')
    expect(filters.props('showUpstreamAuditFilter')).toBe(false)
    expect(filters.props('showBillingModeFilter')).toBe(false)
    expect(filters.props('showExcelExport')).toBe(false)

    const table = wrapper.findComponent({ name: 'UsageTable' })
    expect(table.props('showAccountBilling')).toBe(false)
    expect(table.props('showUpstreamEndpoint')).toBe(false)
    expect(table.props('ownerCostLabel')).toBe('subsiteAdmin.usage.ownerCost')
    expect(table.props('distributedUpstreamLabel')).toBe('admin.usage.distributedUpstream')
    const columnKeys = (table.props('columns') as Array<{ key: string }>).map((c) => c.key)
    expect(columnKeys).toContain('user_balance')
    expect(columnKeys).toContain('account')
    expect(columnKeys).not.toContain('note')
    expect(columnKeys).not.toContain('upstream_request_id')
    const columnMenu = filters.props('columnMenuItems') as Array<{ label: string; checked?: boolean }>
    const noteMenuItem = columnMenu.find((item) => item.label === 'subsiteAdmin.usage.columns.note')
    expect(noteMenuItem).toBeTruthy()
    expect(noteMenuItem?.checked).toBe(false)

    wrapper.unmount()
  })

  it('shows the note column when it was explicitly enabled', async () => {
    localStorage.setItem('subsite-usage-note-column-hidden-v1', '1')
    localStorage.setItem('subsite-usage-hidden-columns', JSON.stringify(['reasoning_effort', 'request_id', 'user_agent']))
    const wrapper = mountPanel()
    await flushPromises()

    const table = wrapper.findComponent({ name: 'UsageTable' })
    const columnKeys = (table.props('columns') as Array<{ key: string }>).map((c) => c.key)
    expect(columnKeys).toContain('note')
    wrapper.unmount()
  })

  it('toggles owner cost visibility across stats cards and usage table and persists in localStorage', async () => {
    const wrapper = mountPanel()
    await flushPromises()

    const checkboxBtn = wrapper.get('[data-testid="subsite-usage-show-owner-cost-toggle"] button[role="checkbox"]')
    const statsCards = wrapper.findComponent({ name: 'UsageStatsCards' })
    const table = wrapper.findComponent({ name: 'UsageTable' })

    expect(checkboxBtn.attributes('aria-checked')).toBe('true')
    expect(statsCards.props('ownerCostLabel')).toBe('subsiteAdmin.usage.ownerCost')
    expect(table.props('ownerCostLabel')).toBe('subsiteAdmin.usage.ownerCost')

    await checkboxBtn.trigger('click')
    await flushPromises()

    expect(checkboxBtn.attributes('aria-checked')).toBe('false')
    expect(localStorage.getItem('subsite-usage-show-owner-cost')).toBe('0')
    expect(statsCards.props('ownerCostLabel')).toBe('')
    expect(table.props('ownerCostLabel')).toBe('')
    wrapper.unmount()

    // Persisted hidden preference survives remount and can be re-enabled.
    const remounted = mountPanel()
    await flushPromises()
    const remountedBtn = remounted.get('[data-testid="subsite-usage-show-owner-cost-toggle"] button[role="checkbox"]')
    const remountedStats = remounted.findComponent({ name: 'UsageStatsCards' })
    const remountedTable = remounted.findComponent({ name: 'UsageTable' })

    expect(remountedBtn.attributes('aria-checked')).toBe('false')
    expect(remountedStats.props('ownerCostLabel')).toBe('')
    expect(remountedTable.props('ownerCostLabel')).toBe('')

    await remountedBtn.trigger('click')
    await flushPromises()

    expect(remountedBtn.attributes('aria-checked')).toBe('true')
    expect(localStorage.getItem('subsite-usage-show-owner-cost')).toBe('1')
    expect(remountedStats.props('ownerCostLabel')).toBe('subsiteAdmin.usage.ownerCost')
    expect(remountedTable.props('ownerCostLabel')).toBe('subsiteAdmin.usage.ownerCost')
    remounted.unmount()
  })

  it('exports CSV via saveAs and emits view-user when clicking a user row', async () => {
    const wrapper = mountPanel()
    await flushPromises()

    await wrapper.get('[data-testid="subsite-usage-export-csv"]').trigger('click')
    await flushPromises()

    expect(exportUsageCsvMock).toHaveBeenCalledTimes(1)
    expect(saveAsMock).toHaveBeenCalledWith(expect.any(Blob), expect.stringMatching(/^subsite_usage_.*\.csv$/))
    expect(showSuccessMock).toHaveBeenCalledWith('subsiteAdmin.usage.exportSuccess')

    await wrapper.get('[data-testid="trigger-user-click"]').trigger('click')
    expect(wrapper.emitted('view-user')).toEqual([[910001]])

    wrapper.unmount()
  })

  it('populates sorted modelOptions from usageStats.models keys unioned with distinct usageLogs models', async () => {
    listUsageMock.mockResolvedValueOnce({
      items: [
        {
          id: 7001,
          user_id: 910001,
          model: 'gpt-5',
          actual_cost: 0.02,
          total_cost: 0.015,
          created_at: '2026-10-01T00:00:00Z',
        },
        {
          id: 7002,
          user_id: 910001,
          model: 'claude-sonnet-4-6',
          actual_cost: 0.01,
          total_cost: 0.008,
          created_at: '2026-10-01T00:00:00Z',
        },
        {
          id: 7003,
          user_id: 910001,
          model: 'gpt-5',
          actual_cost: 0.01,
          total_cost: 0.008,
          created_at: '2026-10-01T00:00:00Z',
        },
      ],
      total: 3,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    getUsageStatsMock.mockResolvedValueOnce({
      total_requests: 3,
      total_input_tokens: 100,
      total_output_tokens: 50,
      total_cache_tokens: 0,
      total_cache_creation_tokens: 0,
      total_cache_read_tokens: 0,
      total_tokens: 150,
      total_cost: 0.031,
      total_actual_cost: 0.04,
      total_account_cost: 0,
      average_duration_ms: 420,
      models: {
        'deepseek-chat': { requests: 1 },
        'claude-sonnet-4-6': { requests: 1 },
      },
    })

    const wrapper = mountPanel()
    await flushPromises()

    const filters = wrapper.findComponent({ name: 'UsageFilters' })
    expect(filters.props('modelOptions')).toEqual([
      'claude-sonnet-4-6',
      'deepseek-chat',
      'gpt-5',
    ])

    wrapper.unmount()
  })

  it('tracks trendError and modelStatsError independently and suppresses step-up cancellation errors', async () => {
    // 1. Trend fails while model stats succeeds
    getUsageTrendMock.mockRejectedValueOnce(new Error('trend backend timeout'))
    const wrapper1 = mountPanel()
    await flushPromises()

    expect(wrapper1.findComponent({ name: 'TokenUsageTrend' }).props('error')).toBe(true)
    expect(wrapper1.findComponent({ name: 'TokenUsageTrend' }).props('trendData')).toEqual([])
    expect(wrapper1.findComponent({ name: 'ModelDistributionChart' }).props('modelStatsError')).toBe(false)
    expect(wrapper1.findComponent({ name: 'ModelDistributionChart' }).props('modelStats')).toHaveLength(1)
    expect(showErrorMock).toHaveBeenCalledWith('trend backend timeout')
    wrapper1.unmount()

    vi.clearAllMocks()

    // 2. Model stats fails while trend succeeds
    getUsageModelsMock.mockRejectedValueOnce(new Error('models backend failure'))
    const wrapper2 = mountPanel()
    await flushPromises()

    expect(wrapper2.findComponent({ name: 'TokenUsageTrend' }).props('error')).toBe(false)
    expect(wrapper2.findComponent({ name: 'TokenUsageTrend' }).props('trendData')).toHaveLength(1)
    expect(wrapper2.findComponent({ name: 'ModelDistributionChart' }).props('modelStatsError')).toBe(true)
    expect(wrapper2.findComponent({ name: 'ModelDistributionChart' }).props('modelStats')).toEqual([])
    expect(showErrorMock).toHaveBeenCalledWith('models backend failure')
    wrapper2.unmount()

    vi.clearAllMocks()

    // 3. Step-up cancellation errors are suppressed (neither error prop nor error toast)
    getUsageTrendMock.mockRejectedValueOnce({ code: 'STEP_UP_CANCELLED' })
    getUsageModelsMock.mockRejectedValueOnce({ code: 'STEP_UP_CANCELLED' })
    const wrapper3 = mountPanel()
    await flushPromises()

    expect(wrapper3.findComponent({ name: 'TokenUsageTrend' }).props('error')).toBe(false)
    expect(wrapper3.findComponent({ name: 'ModelDistributionChart' }).props('modelStatsError')).toBe(false)
    expect(showErrorMock).not.toHaveBeenCalled()
    wrapper3.unmount()
  })

  it('switches to user ranking tab, loads tenant breakdown, and persists customer masked ranking toggle', async () => {
    const wrapper = mountPanel()
    await flushPromises()

    expect(getBrandMock).toHaveBeenCalledTimes(1)
    await wrapper.get('[data-testid="subsite-usage-tab-ranking"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="subsite-usage-ranking-panel"]').exists()).toBe(true)
    expect(getUsageUserBreakdownMock).toHaveBeenCalledTimes(1)

    await wrapper.get('[data-testid="subsite-usage-ranking-public-switch"]').trigger('click')
    await flushPromises()
    expect(updateBrandMock).toHaveBeenCalledWith({ usage_ranking_public_enabled: true })
    expect(showSuccessMock).toHaveBeenCalledWith('subsiteAdmin.usage.rankingPublicSavedOn')
    wrapper.unmount()
  })

  it('lazy-loads customer error requests tab, passes showUserColumn + getUsageErrorDetail, and forwards user click', async () => {
    const wrapper = mountPanel()
    await flushPromises()

    expect(listUsageErrorsMock).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="subsite-usage-errors-panel"]').exists()).toBe(false)

    await wrapper.get('[data-testid="subsite-usage-tab-errors"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="subsite-usage-errors-panel"]').exists()).toBe(true)
    expect(listUsageErrorsMock).toHaveBeenCalledTimes(1)
    expect(wrapper.findComponent({ name: 'UsageFilters' }).props('showUsageDetailFilters')).toBe(false)
    const table = wrapper.findComponent({ name: 'UserErrorRequestsTable' })
    expect(table.props('showUserColumn')).toBe(true)
    expect(table.props('pageSizeOptions')).toEqual([10, 20, 50, 100])
    expect(table.props('rows')).toHaveLength(1)
    expect(typeof table.props('fetchDetailFn')).toBe('function')

    await wrapper.get('[data-testid="trigger-error-user-click"]').trigger('click')
    expect(wrapper.emitted('view-user')).toEqual([[910002]])
    wrapper.unmount()
  })

  it('syncs server page/page_size and caps error pagination at 500 pages with a hint', async () => {
    listUsageErrorsMock.mockResolvedValueOnce({
      items: [],
      total: 80000,
      page: 2,
      page_size: 50,
      pages: 1600,
    })
    const wrapper = mountPanel()
    await flushPromises()

    expect(wrapper.findComponent({ name: 'UsageFilters' }).props('showUsageDetailFilters')).toBe(true)
    await wrapper.get('[data-testid="subsite-usage-tab-errors"]').trigger('click')
    await flushPromises()

    const table = wrapper.findComponent({ name: 'UserErrorRequestsTable' })
    expect(table.props('page')).toBe(2)
    expect(table.props('pageSize')).toBe(50)
    // Capped at 500 * 50 = 25000
    expect(table.props('total')).toBe(25000)
    expect(wrapper.find('[data-testid="subsite-usage-errors-cap-hint"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('hydrates visible filter keywords when jumped via filterByUser or filterByAccount (#1234)', async () => {
    searchUsageUsersMock.mockResolvedValueOnce([
      { id: 910001, email: 'jumped-user@sub.test', username: 'jumped' },
    ])
    const wrapper = mountPanel()
    await flushPromises()

    ;(wrapper.vm as any).filterByUser(910001, 'alice@sub.test')
    await flushPromises()
    expect(setUserKeywordSpy).toHaveBeenCalledWith('alice@sub.test')
    expect(listUsageMock).toHaveBeenLastCalledWith(expect.objectContaining({ user_id: 910001 }))

    // When called without a label, falls back to #id immediately then resolves email
    setUserKeywordSpy.mockClear()
    ;(wrapper.vm as any).filterByUser(910001)
    await flushPromises()
    expect(setUserKeywordSpy).toHaveBeenNthCalledWith(1, '#910001')
    expect(setUserKeywordSpy).toHaveBeenNthCalledWith(2, 'jumped-user@sub.test')

    // Jumping by self-operated account opens advanced filters and displays account label
    ;(wrapper.vm as any).filterByAccount(7001, 'SelfOp-Claude')
    await flushPromises()
    expect(setAdvancedOpenSpy).toHaveBeenCalledWith(true)
    expect(setAccountKeywordSpy).toHaveBeenCalledWith('SelfOp-Claude')
    expect(listUsageMock).toHaveBeenLastCalledWith(expect.objectContaining({ account_id: 7001 }))

    wrapper.unmount()
  })

  it('slides an active rolling preset and forces fresh list/stats/charts reload when clicking Query without editing filters (#1366)', async () => {
    const wrapper = mountPanel()
    await flushPromises()

    listUsageMock.mockClear()
    getUsageStatsMock.mockClear()
    getUsageTrendMock.mockClear()
    getUsageModelsMock.mockClear()

    refreshActivePresetSpy.mockReturnValue({
      startDate: '2026-10-16T12:30:00',
      endDate: '2026-10-17T12:30:00',
    })

    const filtersComp = wrapper.findComponent({ name: 'UsageFilters' })
    filtersComp.vm.$emit('query')
    await flushPromises()

    expect(refreshActivePresetSpy).toHaveBeenCalledTimes(1)
    expect(listUsageMock).toHaveBeenCalledTimes(1)
    expect(listUsageMock).toHaveBeenLastCalledWith(
      expect.objectContaining({
        page: 1,
        start_date: '2026-10-16T12:30:00',
        end_date: '2026-10-17T12:30:00',
      }),
    )
    expect(getUsageStatsMock).toHaveBeenCalledTimes(1)
    expect(getUsageStatsMock).toHaveBeenLastCalledWith(
      expect.objectContaining({
        start_date: '2026-10-16T12:30:00',
        end_date: '2026-10-17T12:30:00',
      }),
    )
    expect(getUsageTrendMock).toHaveBeenCalledTimes(1)
    expect(getUsageTrendMock).toHaveBeenLastCalledWith(
      expect.objectContaining({
        start_date: '2026-10-16T12:30:00',
        end_date: '2026-10-17T12:30:00',
      }),
    )
    expect(getUsageModelsMock).toHaveBeenCalledTimes(1)
    expect(getUsageModelsMock).toHaveBeenLastCalledWith(
      expect.objectContaining({
        start_date: '2026-10-16T12:30:00',
        end_date: '2026-10-17T12:30:00',
      }),
    )
    expect(filtersComp.props('startDate')).toBe('2026-10-16T12:30:00')
    expect(filtersComp.props('endDate')).toBe('2026-10-17T12:30:00')

    wrapper.unmount()
  })

  it('keeps a custom date range untouched on Query while forcing fresh reload of logs, stats, charts, and ranking (#1366)', async () => {
    const wrapper = mountPanel()
    await flushPromises()

    // Switch to ranking tab so UserTokenRanking mounts and loads once.
    await wrapper.get('[data-testid="subsite-usage-tab-ranking"]').trigger('click')
    await flushPromises()
    expect(getUsageUserBreakdownMock).toHaveBeenCalledTimes(1)

    const initialCall = listUsageMock.mock.calls.at(-1)?.[0] as Record<string, unknown>
    listUsageMock.mockClear()
    getUsageStatsMock.mockClear()
    getUsageTrendMock.mockClear()
    getUsageModelsMock.mockClear()
    getUsageUserBreakdownMock.mockClear()

    // Custom range -> refreshActivePreset returns null
    refreshActivePresetSpy.mockReturnValue(null)
    wrapper.findComponent({ name: 'UsageFilters' }).vm.$emit('query')
    await flushPromises()

    expect(listUsageMock).toHaveBeenCalledTimes(1)
    expect(listUsageMock.mock.calls[0][0]).toEqual(
      expect.objectContaining({
        start_date: initialCall.start_date,
        end_date: initialCall.end_date,
      }),
    )
    expect(getUsageStatsMock).toHaveBeenCalledTimes(1)
    expect(getUsageTrendMock).toHaveBeenCalledTimes(1)
    expect(getUsageModelsMock).toHaveBeenCalledTimes(1)
    expect(getUsageUserBreakdownMock).toHaveBeenCalledTimes(1)

    wrapper.unmount()
  })

  it('slides active preset on Refresh without committing unsaved non-date draft filters (#1366)', async () => {
    const wrapper = mountPanel()
    await flushPromises()

    const filtersComp = wrapper.findComponent({ name: 'UsageFilters' })
    ;(filtersComp.props('modelValue') as Record<string, unknown>).model = 'unsaved-draft-model'
    await flushPromises()

    listUsageMock.mockClear()
    refreshActivePresetSpy.mockReturnValue({
      startDate: '2026-10-16T13:00:00',
      endDate: '2026-10-17T13:00:00',
    })

    filtersComp.vm.$emit('refresh')
    await flushPromises()

    expect(listUsageMock).toHaveBeenCalledTimes(1)
    const params = listUsageMock.mock.calls[0][0] as Record<string, unknown>
    expect(params.start_date).toBe('2026-10-16T13:00:00')
    expect(params.end_date).toBe('2026-10-17T13:00:00')
    expect(params.model).toBeUndefined()

    wrapper.unmount()
  })
})
