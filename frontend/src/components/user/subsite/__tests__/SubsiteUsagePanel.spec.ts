import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import SubsiteUsagePanel from '../SubsiteUsagePanel.vue'

const {
  saveAsMock,
  showSuccessMock,
  showErrorMock,
  listUsageMock,
  getUsageStatsMock,
  exportUsageCsvMock,
  searchUsageUsersMock,
  searchUsageApiKeysMock,
  listUsageGroupsMock,
} = vi.hoisted(() => ({
  saveAsMock: vi.fn(),
  showSuccessMock: vi.fn(),
  showErrorMock: vi.fn(),
  listUsageMock: vi.fn(),
  getUsageStatsMock: vi.fn(),
  exportUsageCsvMock: vi.fn(),
  searchUsageUsersMock: vi.fn(),
  searchUsageApiKeysMock: vi.fn(),
  listUsageGroupsMock: vi.fn(),
}))

vi.mock('file-saver', () => ({
  saveAs: (...args: unknown[]) => saveAsMock(...args),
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
    getUsageStats: (...args: unknown[]) => getUsageStatsMock(...args),
    exportUsageCsv: (...args: unknown[]) => exportUsageCsvMock(...args),
    searchUsageUsers: (...args: unknown[]) => searchUsageUsersMock(...args),
    searchUsageApiKeys: (...args: unknown[]) => searchUsageApiKeysMock(...args),
    listUsageGroups: (...args: unknown[]) => listUsageGroupsMock(...args),
  },
}))

function mountPanel() {
  return mount(SubsiteUsagePanel, {
    global: {
      stubs: {
        UsageStatsCards: {
          name: 'UsageStatsCards',
          props: ['stats', 'loading', 'showAccountCost', 'strikeStandardCost'],
          template: '<div data-testid="usage-stats-cards-stub" />',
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
            'loadGroupsFn',
            'showCleanup',
            'showAccountFilter',
            'showUpstreamAuditFilter',
            'showBillingModeFilter',
            'showExcelExport',
          ],
          emits: ['query', 'refresh', 'reset', 'export-csv', 'date-range-change'],
          template: '<div data-testid="usage-filters-stub"><slot name="after-reset" /></div>',
        },
        UsageTable: {
          name: 'UsageTable',
          props: ['data', 'loading', 'columns', 'showAccountBilling', 'showUpstreamEndpoint'],
          emits: ['sort', 'user-click'],
          template: '<div data-testid="usage-table-stub"><button data-testid="trigger-user-click" @click="$emit(\'user-click\', 910001)">user</button></div>',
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
    searchUsageUsersMock.mockResolvedValue([])
    searchUsageApiKeysMock.mockResolvedValue([])
    listUsageGroupsMock.mockResolvedValue([])
  })

  it('loads usage & stats on mount with isolated props and redacted columns', async () => {
    const wrapper = mountPanel()
    await flushPromises()

    expect(listUsageMock).toHaveBeenCalledTimes(1)
    expect(getUsageStatsMock).toHaveBeenCalledTimes(1)

    const statsCards = wrapper.findComponent({ name: 'UsageStatsCards' })
    expect(statsCards.props('showAccountCost')).toBe(false)
    expect(statsCards.props('strikeStandardCost')).toBe(false)

    const filters = wrapper.findComponent({ name: 'UsageFilters' })
    expect(filters.props('showCleanup')).toBe(false)
    expect(filters.props('showAccountFilter')).toBe(false)
    expect(filters.props('showUpstreamAuditFilter')).toBe(false)
    expect(filters.props('showBillingModeFilter')).toBe(false)
    expect(filters.props('showExcelExport')).toBe(false)

    const table = wrapper.findComponent({ name: 'UsageTable' })
    expect(table.props('showAccountBilling')).toBe(false)
    expect(table.props('showUpstreamEndpoint')).toBe(false)
    const columnKeys = (table.props('columns') as Array<{ key: string }>).map((c) => c.key)
    expect(columnKeys).not.toContain('account')
    expect(columnKeys).not.toContain('upstream_request_id')

    wrapper.unmount()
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
})
