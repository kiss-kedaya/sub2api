import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { defineComponent, nextTick } from 'vue'
import UDropdownMenu from '@nuxt/ui/components/DropdownMenu.vue'

import UsageView from '../UsageView.vue'
import Select, { type SelectOption } from '@/components/common/Select.vue'
import DateRangePicker from '@/components/common/DateRangePicker.vue'
import UsageTable from '@/components/admin/usage/UsageTable.vue'

const {
  query,
  getStats,
  getDashboardModels,
  getDashboardSnapshotV2,
  listMyErrorRequests,
  list,
  getAvailable,
  showError,
  showWarning,
  showSuccess,
  showInfo,
} = vi.hoisted(() => ({
  query: vi.fn(),
  getStats: vi.fn(),
  getDashboardModels: vi.fn(),
  getDashboardSnapshotV2: vi.fn(),
  listMyErrorRequests: vi.fn(),
  list: vi.fn(),
  getAvailable: vi.fn(),
  showError: vi.fn(),
  showWarning: vi.fn(),
  showSuccess: vi.fn(),
  showInfo: vi.fn(),
}))

const messages: Record<string, string> = {
  'admin.dashboard.timeRange': 'Time range',
  'admin.dashboard.granularity': 'Granularity',
  'admin.dashboard.day': 'Day',
  'admin.dashboard.hour': 'Hour',
  'admin.users.columnSettings': 'Columns',
  'admin.usage.requestId': 'Request ID',
  'admin.usage.responseMsgId': 'Message ID',
  'admin.usage.group': 'Group',
  'admin.usage.billingType': 'Billing type',
  'admin.usage.billingMode': 'Billing mode',
  'admin.usage.allTypes': 'All types',
  'admin.usage.allBillingTypes': 'All billing types',
  'admin.usage.billingTypeBalance': 'Balance',
  'admin.usage.billingTypeSubscription': 'Subscription',
  'admin.usage.allBillingModes': 'All billing modes',
  'admin.usage.billingModeToken': 'Token',
  'admin.usage.billingModePerRequest': 'Per request',
  'admin.usage.billingModeImage': 'Image',
  'admin.usage.allGroups': 'All groups',
  'admin.usage.allModels': 'All models',
  'usage.allApiKeys': 'All API Keys',
  'usage.title': 'Usage',
  'usage.errors.allKeys': 'All API Keys',
  'usage.tabs.usage': 'Usage records',
  'usage.tabs.errors': 'Error records',
  'usage.apiKeyFilter': 'API Key',
  'usage.model': 'Model',
  'usage.type': 'Type',
  'usage.ws': 'WS',
  'usage.live': 'Live',
  'usage.stream': 'Stream',
  'usage.sync': 'Sync',
  'usage.cyber': 'Cyber',
  'usage.claudeRefusal': 'Claude policy refusal',
  'usage.upstreamZeroOutput': 'Upstream zero output',
  'usage.compactionFilter': 'Request Kind',
  'usage.allCompactionTypes': 'All Requests',
  'usage.compactionOnly': 'Compaction Only',
  'usage.exporting': 'Exporting',
  'usage.exportCsv': 'Export CSV',
  'usage.exportExcel': 'Export Excel',
  'usage.failedToLoad': 'Failed to load',
  'usage.statsBusy': 'Statistics are busy, retrying shortly',
  'usage.statsBusyGaveUp': 'Statistics are still busy, showing the previous data',
  'usage.noDataToExport': 'No data',
  'usage.preparingExport': 'Preparing export',
  'usage.exportSuccess': 'Export success',
  'usage.exportFailed': 'Export failed',
  'common.export': 'Export',
  'common.refresh': 'Refresh',
  'common.reset': 'Reset',
}

vi.mock('@/api', () => ({
  usageAPI: {
    query,
    getStats,
    getDashboardModels,
    getDashboardSnapshotV2,
    listMyErrorRequests,
  },
  keysAPI: {
    list,
  },
  userGroupsAPI: {
    getAvailable,
  },
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError, showWarning, showSuccess, showInfo,
    cachedPublicSettings: { allow_user_view_error_requests: true },
  }),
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

const simpleStub = { template: '<div><slot /></div>' }
const chartStub = { template: '<div />' }
const statsCardsStub = { props: ['stats', 'loading'], template: '<div data-testid="stats-cards" />' }
const endpointChartStub = { props: ['endpointStats', 'loading'], template: '<div data-testid="endpoint-chart" />' }
const usageTableStub = {
  props: ['data', 'columns', 'showAccountBilling', 'showUpstreamEndpoint'],
  emits: ['sort', 'ipGeoBatchFailed', 'requestIdClick'],
  template: '<div />',
}

const usageLog = {
  id: 1,
  request_id: 'req-user-export',
  actual_cost: 0.092883,
  total_cost: 0.092883,
  rate_multiplier: 1,
  service_tier: 'priority',
  input_cost: 0.020285,
  output_cost: 0.00303,
  cache_creation_cost: 0.000001,
  cache_read_cost: 0.069568,
  input_tokens: 4057,
  output_tokens: 101,
  cache_creation_tokens: 4,
  cache_read_tokens: 278272,
  cache_creation_5m_tokens: 0,
  cache_creation_1h_tokens: 0,
  image_count: 0,
  image_size: null,
  first_token_ms: 12,
  duration_ms: 345,
  created_at: '2026-03-08T00:00:00Z',
  model: 'gpt-5.4',
  reasoning_effort: null,
  ip_address: '203.0.113.10',
  api_key: { name: 'demo-key' },
  billing_mode: 'token',
  request_type: 'sync',
  stream: false,
  native_compaction_v2: false,
}

function mountUsageView() {
  return mount(UsageView, {
    global: {
      stubs: {
        AppLayout: simpleStub,
        Pagination: true,
        Select: true,
        DateRangePicker: true,
        Icon: true,
        UsageStatsCards: statsCardsStub,
        UsageTable: usageTableStub,
        UserErrorRequestsTable: chartStub,
        ModelDistributionChart: chartStub,
        GroupDistributionChart: chartStub,
        EndpointDistributionChart: endpointChartStub,
        TokenUsageTrend: chartStub,
      },
    },
  })
}

describe('user UsageView', () => {
  beforeEach(() => {
    query.mockReset()
    getStats.mockReset()
    getDashboardModels.mockReset()
    getDashboardSnapshotV2.mockReset()
    listMyErrorRequests.mockReset()
    list.mockReset()
    getAvailable.mockReset()
    showError.mockReset()
    showWarning.mockReset()
    showSuccess.mockReset()
    showInfo.mockReset()

    query.mockResolvedValue({ items: [usageLog], total: 1, pages: 1 })
    getStats.mockResolvedValue({
      total_requests: 1,
      total_input_tokens: 10,
      total_output_tokens: 20,
      total_cache_tokens: 0,
      total_tokens: 30,
      total_cost: 0.1,
      total_actual_cost: 0.08,
      average_duration_ms: 12,
      endpoints: [],
      upstream_endpoints: [],
      endpoint_paths: [],
    })
    getDashboardModels.mockResolvedValue({
      models: [{ model: 'gpt-5.4', requests: 1, input_tokens: 10, output_tokens: 20, cache_creation_tokens: 0, cache_read_tokens: 0, total_tokens: 30, cost: 0.1, actual_cost: 0.08 }],
      start_date: '2026-03-08',
      end_date: '2026-03-08',
    })
    getDashboardSnapshotV2.mockResolvedValue({
      generated_at: '2026-03-08T00:00:00Z',
      start_date: '2026-03-08',
      end_date: '2026-03-08',
      granularity: 'hour',
      trend: [],
      groups: [],
    })
    listMyErrorRequests.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20, pages: 0 })
    list.mockResolvedValue({ items: [{ id: 1, name: 'demo-key' }], total: 1, page: 1, page_size: 100, pages: 1 })
    getAvailable.mockResolvedValue([{ id: 1, name: 'default' }])
  })

  it('lets the cache-detail popover escape the stats strip', async () => {
    const wrapper = mountUsageView()
    await flushPromises()

    const strip = wrapper.get('.usage-stats-strip')
    // Clipping the strip to its rounded corners also sliced the cache-detail popover that
    // opens out of the 总 Token cell (1440px: only 18.6% of it stayed visible, 390px: 15.1px
    // cut off the right edge). The rounded corner is painted by the strip's own background
    // and ring, so no content clipping is needed here.
    expect(strip.classes()).not.toContain('overflow-hidden')
    expect(strip.classes()).toContain('rounded-lg')
  })

  it('preserves named toolbar commands and a semantic page heading', async () => {
    const wrapper = mountUsageView()
    await flushPromises()
    expect(wrapper.get('h1').text()).toBe('Usage')
    const columns = wrapper.get('button[aria-label="Columns"]')
    expect(columns.attributes('aria-expanded')).toBe('false')
    await columns.trigger('click')
    expect(columns.attributes('aria-expanded')).toBe('true')
    query.mockClear()
    await wrapper.get('button[aria-label="Refresh"]').trigger('click')
    await flushPromises()
    expect(query).toHaveBeenCalled()
    expect(wrapper.get('button[aria-label="Reset"]').attributes('title')).toBe('Reset')
    expect(wrapper.get('[data-testid="usage-export-trigger"]').text()).toContain('Export')
    const exportMenu = wrapper.findAllComponents(UDropdownMenu).find((menu) =>
      (menu.props('items') as any[]).flat().some((item: any) => item?.label === 'Export CSV')
    )
    expect(exportMenu).toBeDefined()
    const exportLabels = (exportMenu!.props('items') as any[]).flat().map((item: any) => item?.label)
    expect(exportLabels).toEqual(['Export CSV', 'Export Excel'])
    wrapper.unmount()
  })

  it('keeps the in-flight group visible without adding upstream account columns', async () => {
    query.mockImplementation((params: { inflight_only?: boolean }) => Promise.resolve({
      items: params.inflight_only ? [{ ...usageLog, inflight: true, group: { id: 7, name: 'group-demo' } }] : [usageLog],
      total: 1,
    }))
    const wrapper = mountUsageView()
    await flushPromises()
    ;(wrapper.vm as any).toggleColumn('group')
    await wrapper.get('[data-testid="inflight-toggle"]').trigger('click')
    await flushPromises()
    const activeTable = wrapper.findAllComponents(UsageTable).at(0)!
    expect(activeTable.props('columns')).toEqual(expect.arrayContaining([
      expect.objectContaining({ key: 'group', sortable: false }),
    ]))
    expect(activeTable.props('columns').map((column: { key: string }) => column.key)).not.toContain('account')
    expect(activeTable.props('showAccountBilling')).toBe(false)
    expect(activeTable.props('showUpstreamEndpoint')).toBe(false)
    expect(wrapper.findAllComponents(UsageTable).at(-1)!.props('columns')).not.toEqual(
      expect.arrayContaining([expect.objectContaining({ key: 'group' })]),
    )
    wrapper.unmount()
  })

  it('loads logs, stats, model stats, and snapshot on first render', async () => {
    mountUsageView()
    await flushPromises()

    expect(query).toHaveBeenCalled()
    expect(getStats).toHaveBeenCalled()
    expect(getDashboardModels).toHaveBeenCalled()
    expect(getDashboardSnapshotV2).toHaveBeenCalledWith(expect.objectContaining({
      include_trend: true,
      include_model_stats: false,
      include_group_stats: true,
    }))
    expect(list).toHaveBeenCalledTimes(1)
    expect(list).toHaveBeenCalledWith(1, 100)
    expect(getAvailable).toHaveBeenCalled()
  })

  it('asks for the totals and the endpoint breakdown separately, so the cards do not wait for the slow half', async () => {
    mountUsageView()
    await flushPromises()

    const scopes = getStats.mock.calls.map(([params]) => (params as { scope?: string }).scope).sort()
    expect(scopes).toEqual(['endpoints', 'summary'])
    // Both carry the same filters.
    const [first, second] = getStats.mock.calls.map(([params]) => params as Record<string, unknown>)
    expect({ ...first, scope: undefined }).toEqual({ ...second, scope: undefined })
  })

  it('shows the totals as soon as they arrive, while the endpoint chart is still loading', async () => {
    vi.useFakeTimers()
    let wrapper: ReturnType<typeof mountUsageView> | null = null
    try {
      let finishEndpoints: (value: unknown) => void = () => {}
      getStats.mockImplementation((params: { scope?: string }) => params.scope === 'endpoints'
        ? new Promise((resolve) => { finishEndpoints = resolve })
        : Promise.resolve({ total_requests: 7, total_tokens: 70, total_cost: 1, total_actual_cost: 1, average_duration_ms: 5 }))
      wrapper = mountUsageView()
      await flushPromises()

      const cards = wrapper.getComponent('[data-testid="stats-cards"]')
      const chart = wrapper.getComponent('[data-testid="endpoint-chart"]')
      expect(cards.props('loading')).toBe(false)
      expect(cards.props('stats')).toMatchObject({ total_requests: 7 })
      expect(chart.props('loading')).toBe(false)

      await vi.advanceTimersByTimeAsync(180)
      await nextTick()
      expect(chart.props('loading')).toBe(true)

      finishEndpoints({ endpoints: [{ endpoint: '/v1/messages', requests: 7, total_tokens: 70, cost: 1, actual_cost: 1 }] })
      await flushPromises()

      expect(chart.props('loading')).toBe(false)
      expect(chart.props('endpointStats')).toEqual([expect.objectContaining({ endpoint: '/v1/messages' })])
      expect(cards.props('stats')).toMatchObject({ total_requests: 7 })
    } finally {
      wrapper?.unmount()
      vi.useRealTimers()
    }
  })

  it('marks the cards as loading until the totals arrive, and ignores a slower answer for older filters', async () => {
    vi.useFakeTimers()
    let wrapper: ReturnType<typeof mountUsageView> | null = null
    try {
      const pending: Array<(value: unknown) => void> = []
      getStats.mockImplementation((params: { scope?: string }) => params.scope === 'summary'
        ? new Promise((resolve) => { pending.push(resolve) })
        : Promise.resolve({ endpoints: [] }))
      wrapper = mountUsageView()
      await flushPromises()
      const cards = wrapper.getComponent('[data-testid="stats-cards"]')
      expect(cards.props('loading')).toBe(false)

      await vi.advanceTimersByTimeAsync(180)
      await nextTick()
      expect(cards.props('loading')).toBe(true)
      expect(cards.props('stats')).toBeNull()
      // The endpoint chart does not wait for the totals either.
      expect(wrapper.getComponent('[data-testid="endpoint-chart"]').props('loading')).toBe(false)

      ;(wrapper.vm as any).applyFilters()
      await flushPromises()
      expect(pending).toHaveLength(2)

      pending[1]({ total_requests: 2 }) // the newer request answers first
      await flushPromises()
      expect(cards.props('loading')).toBe(false)
      expect(cards.props('stats')).toMatchObject({ total_requests: 2 })

      pending[0]({ total_requests: 1 }) // the older one arrives late and must not win
      await flushPromises()
      expect(cards.props('stats')).toMatchObject({ total_requests: 2 })
      expect(cards.props('loading')).toBe(false)
    } finally {
      wrapper?.unmount()
      vi.useRealTimers()
    }
  })

  it('stops showing the loading placeholders when the totals request fails', async () => {
    getStats.mockImplementation((params: { scope?: string }) => params.scope === 'summary'
      ? Promise.reject(new Error('boom'))
      : Promise.resolve({ endpoints: [] }))
    const error = vi.spyOn(console, 'error').mockImplementation(() => {})
    const wrapper = mountUsageView()
    await flushPromises()

    const cards = wrapper.getComponent('[data-testid="stats-cards"]')
    expect(cards.props('loading')).toBe(false)
    expect(error).toHaveBeenCalledWith('Failed to load usage summary:', expect.any(Error))
    error.mockRestore()
    wrapper.unmount()
  })

  it('includes API keys after the first page in both record filters and queries by the selected key', async () => {
    const firstPageKeys = Array.from({ length: 100 }, (_, index) => ({
      id: index + 1,
      name: `key-${index + 1}`,
    }))
    const laterKey = { id: 101, name: 'key-from-second-page' }
    list
      .mockResolvedValueOnce({ items: firstPageKeys, total: 101, page: 1, page_size: 100, pages: 2 })
      .mockResolvedValueOnce({ items: [laterKey], total: 101, page: 2, page_size: 100, pages: 2 })

    const wrapper = mountUsageView()
    await flushPromises()

    expect(list.mock.calls).toEqual([[1, 100], [2, 100]])
    const usageKeySelect = wrapper.findAllComponents(Select).find((select) =>
      select.props('options').some((option: SelectOption) => option.label === 'All API Keys')
    )!
    expect(usageKeySelect.props('options')).toHaveLength(102)
    expect(usageKeySelect.props('options')).toContainEqual({ value: laterKey.id, label: laterKey.name })

    query.mockClear()
    usageKeySelect.vm.$emit('update:modelValue', laterKey.id)
    usageKeySelect.vm.$emit('change', laterKey.id)
    await flushPromises()

    expect(query).toHaveBeenCalledWith(
      expect.objectContaining({ api_key_id: laterKey.id, page: 1 }),
      expect.anything()
    )

    await wrapper.findAll('button').find((button) => button.text() === 'Error records')!.trigger('click')
    await flushPromises()

    const errorKeySelect = wrapper.findAllComponents(Select).find((select) =>
      select.props('options').some((option: SelectOption) => option.label === 'All API Keys')
    )!
    expect(errorKeySelect.props('options')).toHaveLength(102)
    expect(errorKeySelect.props('options')).toContainEqual({ value: laterKey.id, label: laterKey.name })

    listMyErrorRequests.mockClear()
    errorKeySelect.vm.$emit('update:modelValue', laterKey.id)
    errorKeySelect.vm.$emit('change', laterKey.id)
    await flushPromises()

    expect(listMyErrorRequests).toHaveBeenCalledWith(
      expect.objectContaining({ api_key_id: laterKey.id, page: 1 })
    )
    expect(list).toHaveBeenCalledTimes(2)
    wrapper.unmount()
  })

  it('does not request another API key page when the user has no keys', async () => {
    list.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 100, pages: 0 })

    const wrapper = mountUsageView()
    await flushPromises()

    expect(list.mock.calls).toEqual([[1, 100]])
    const keySelect = wrapper.findAllComponents(Select).find((select) =>
      select.props('options').some((option: SelectOption) => option.label === 'All API Keys')
    )!
    expect(keySelect.props('options')).toEqual([{ value: null, label: 'All API Keys' }])
    expect(getAvailable).toHaveBeenCalled()
    wrapper.unmount()
  })

  it('stops loading API keys when a later page is empty despite an outdated page count', async () => {
    const firstPageKeys = Array.from({ length: 100 }, (_, index) => ({
      id: index + 1,
      name: `key-${index + 1}`,
    }))
    list
      .mockResolvedValueOnce({ items: firstPageKeys, total: 201, page: 1, page_size: 100, pages: 3 })
      .mockResolvedValueOnce({ items: [], total: 201, page: 2, page_size: 100, pages: 3 })

    const wrapper = mountUsageView()
    await flushPromises()

    expect(list.mock.calls).toEqual([[1, 100], [2, 100]])
    const keySelect = wrapper.findAllComponents(Select).find((select) =>
      select.props('options').some((option: SelectOption) => option.label === 'All API Keys')
    )!
    expect(keySelect.props('options')).toHaveLength(101)
    expect(keySelect.props('options')).toContainEqual({ value: 100, label: 'key-100' })
    wrapper.unmount()
  })

  it('propagates and resets the native compaction filter across page requests', async () => {
    const wrapper = mountUsageView()
    await flushPromises()

    expect((wrapper.vm as any).compactionOptions).toEqual([
      { value: null, label: 'All Requests', icon: 'i-lucide-layers' },
      { value: true, label: 'Compaction Only', icon: 'i-lucide-minimize-2' },
    ])

    query.mockClear()
    getStats.mockClear()
    getDashboardModels.mockClear()
    getDashboardSnapshotV2.mockClear()

    ;(wrapper.vm as any).filters.native_compaction_v2 = true
    ;(wrapper.vm as any).applyFilters()
    await flushPromises()

    expect(query).toHaveBeenCalledWith(
      expect.objectContaining({ native_compaction_v2: true }),
      expect.anything()
    )
    expect(getStats).toHaveBeenCalledWith(expect.objectContaining({ native_compaction_v2: true }))
    expect(getDashboardModels).toHaveBeenCalledWith(expect.objectContaining({ native_compaction_v2: true }))
    expect(getDashboardSnapshotV2).toHaveBeenCalledWith(expect.objectContaining({ native_compaction_v2: true }))

    query.mockClear()
    getStats.mockClear()
    getDashboardModels.mockClear()
    getDashboardSnapshotV2.mockClear()

    ;(wrapper.vm as any).resetFilters()
    await flushPromises()

    expect((wrapper.vm as any).filters.native_compaction_v2).toBeNull()
    expect(query).toHaveBeenCalledWith(
      expect.objectContaining({ native_compaction_v2: null }),
      expect.anything()
    )
    expect(getStats).toHaveBeenCalledWith(expect.objectContaining({ native_compaction_v2: null }))
    expect(getDashboardModels).toHaveBeenCalledWith(expect.objectContaining({ native_compaction_v2: null }))
    expect(getDashboardSnapshotV2).toHaveBeenCalledWith(expect.objectContaining({ native_compaction_v2: null }))
  })

  it('exports csv with current filters and without admin-only fields', async () => {
    const wrapper = mountUsageView()
    await flushPromises()
    ;(wrapper.vm as any).filters.native_compaction_v2 = true

    let exportedBlob: Blob | null = null
    let csvContent = ''
    const OriginalBlob = globalThis.Blob
    vi.stubGlobal('Blob', vi.fn((parts: BlobPart[], options?: BlobPropertyBag) => {
      csvContent = parts.map((part) => String(part)).join('')
      return new OriginalBlob(parts, options)
    }))
    const originalCreateObjectURL = window.URL.createObjectURL
    const originalRevokeObjectURL = window.URL.revokeObjectURL
    window.URL.createObjectURL = vi.fn((blob: Blob | MediaSource) => {
      exportedBlob = blob as Blob
      return 'blob:usage-export'
    }) as typeof window.URL.createObjectURL
    window.URL.revokeObjectURL = vi.fn(() => {}) as typeof window.URL.revokeObjectURL
    const clickSpy = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})

    await (wrapper.vm as any).exportToCSV()

    expect(exportedBlob).not.toBeNull()
    expect(query).toHaveBeenCalledWith(expect.objectContaining({
      page_size: 100,
      sort_by: 'created_at',
      sort_order: 'desc',
      native_compaction_v2: true,
    }), expect.objectContaining({ signal: expect.any(AbortSignal) }))
    expect(clickSpy).toHaveBeenCalled()
    expect(showSuccess).toHaveBeenCalled()
    expect(csvContent.startsWith('\uFEFF')).toBe(true)
    expect(csvContent.slice(1)).toBe([
      'Time,API Key Name,Model,Reasoning Effort,Inbound Endpoint,IP Address,Type,Billing Mode,Input Tokens,Output Tokens,Cache Read Tokens,Cache Creation Tokens,Rate Multiplier,Billed Cost,Original Cost,First Token (ms),Duration (ms),X-Request-Id,X-Client-Request-Id,Message ID',
      '2026-03-08T00:00:00Z,demo-key,gpt-5.4,"\'-",,203.0.113.10,Sync,Token,4057,101,278272,4,1,0.09288300,0.09288300,12,345,,,',
    ].join('\n'))
    expect(csvContent).toContain('IP Address')
    expect(csvContent).toContain('203.0.113.10')
    expect(csvContent).toContain('Billed Cost')
    expect(csvContent).toContain('Original Cost')
    expect(csvContent).not.toContain('Upstream Endpoint')
    expect(csvContent).not.toContain('account_cost')
    expect(csvContent).not.toContain('account_rate_multiplier')

    window.URL.createObjectURL = originalCreateObjectURL
    window.URL.revokeObjectURL = originalRevokeObjectURL
    vi.unstubAllGlobals()
    clickSpy.mockRestore()
  })

  it('exports xlsx lazily with spreadsheet formula neutralization and without admin-only fields', async () => {
    query.mockResolvedValue({
      items: [{
        ...usageLog,
        api_key: { name: '=HYPERLINK("https://evil.example","click")' },
        model: '+gpt-5.4',
        response_request_id: '@req-formula',
      }],
      total: 1,
      pages: 1,
    })
    const wrapper = mountUsageView()
    await flushPromises()

    let xlsxBytes: ArrayBuffer | Uint8Array | null = null
    let exportedMime = ''
    let filename = ''
    const OriginalBlob = globalThis.Blob
    vi.stubGlobal('Blob', vi.fn((parts: BlobPart[], options?: BlobPropertyBag) => {
      exportedMime = options?.type ?? ''
      const first = parts[0]
      if (first instanceof Uint8Array || first instanceof ArrayBuffer) {
        xlsxBytes = first
      }
      return new OriginalBlob(parts, options)
    }))
    const originalCreateObjectURL = window.URL.createObjectURL
    const originalRevokeObjectURL = window.URL.revokeObjectURL
    window.URL.createObjectURL = vi.fn(() => 'blob:usage-xlsx') as typeof window.URL.createObjectURL
    window.URL.revokeObjectURL = vi.fn(() => {}) as typeof window.URL.revokeObjectURL
    const clickSpy = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (this: HTMLAnchorElement) {
      filename = this.download
    })

    try {
      const exportMenu = wrapper.findAllComponents(UDropdownMenu).find((menu) =>
        (menu.props('items') as any[]).flat().some((item: any) => item?.label === 'Export Excel')
      )
      expect(exportMenu).toBeDefined()
      const xlsxItem = (exportMenu!.props('items') as any[]).flat().find((item: any) => item?.label === 'Export Excel')
      xlsxItem.onSelect()
      await vi.waitFor(() => {
        expect(clickSpy).toHaveBeenCalled()
      })

      expect(exportedMime).toBe('application/vnd.openxmlformats-officedocument.spreadsheetml.sheet')
      expect(filename).toMatch(/^usage_\d{4}-\d{2}-\d{2}_to_\d{4}-\d{2}-\d{2}\.xlsx$/)
      expect(xlsxBytes).not.toBeNull()
      expect(clickSpy).toHaveBeenCalled()
      expect(showSuccess).toHaveBeenCalledWith('Export success')

      const XLSX = await import('xlsx')
      const wb = XLSX.read(xlsxBytes, { type: 'array', cellNF: true })
      const sheet = wb.Sheets['Usage']
      expect(sheet).toBeDefined()
      const aoa = XLSX.utils.sheet_to_json<(string | number)[]>(sheet, { header: 1 })
      expect(aoa).toHaveLength(2)
      const [headerRow, dataRow] = aoa
      expect(headerRow).toContain('Billed Cost')
      expect(headerRow).toContain('Original Cost')
      expect(headerRow).not.toContain('Upstream Endpoint')
      expect(headerRow).not.toContain('account_cost')
      expect(headerRow).not.toContain('account_rate_multiplier')
      expect(dataRow[1]).toBe(`'=HYPERLINK("https://evil.example","click")`)
      expect(dataRow[2]).toBe(`'+gpt-5.4`)
      expect(dataRow[3]).toBe(`'-`)
      expect(dataRow[8]).toBe(4057)
      expect(dataRow[13]).toBe(0.092883)
      expect(dataRow[14]).toBe(0.092883)
      expect(sheet['N2']).toMatchObject({ t: 'n', v: 0.092883, z: '0.00000000' })
      expect(sheet['O2']).toMatchObject({ t: 'n', v: 0.092883, z: '0.00000000' })
      expect(dataRow[17]).toBe(`'@req-formula`)
    } finally {
      window.URL.createObjectURL = originalCreateObjectURL
      window.URL.revokeObjectURL = originalRevokeObjectURL
      vi.unstubAllGlobals()
      clickSpy.mockRestore()
      wrapper.unmount()
    }
  })

  it('keeps the initial filters, sort, and filename while exporting multiple pages', async () => {
    const pageResponse = {
      items: Array.from({ length: 50 }, (_, id) => ({ ...usageLog, id: id + 1 })),
      total: 101, pages: 3, page_size: 50
    }
    query.mockResolvedValue(pageResponse)
    const wrapper = mountUsageView()
    await flushPromises()

    const datePicker = wrapper.findComponent(DateRangePicker)
    datePicker.vm.$emit('change', { startDate: '2026-03-01', endDate: '2026-03-08', preset: null })
    await flushPromises()

    let resolveFirstPage!: (value: typeof pageResponse) => void
    const firstPage = new Promise<typeof pageResponse>((resolve) => { resolveFirstPage = resolve })
    query.mockClear()
    let exportSignal: AbortSignal | undefined
    query.mockImplementation((params, options) => {
      if (params.page === 1 && params.page_size === 100) {
        exportSignal = options?.signal
        return firstPage
      }
      if (exportSignal && options?.signal === exportSignal && params.page === 2) {
        return Promise.resolve({ ...pageResponse, page: 2, items: Array.from({ length: 50 }, (_, id) => ({ ...usageLog, id: id + 51 })) })
      }
      if (exportSignal && options?.signal === exportSignal && params.page === 3) {
        return Promise.resolve({ ...pageResponse, page: 3, items: [{ ...usageLog, id: 101 }] })
      }
      return Promise.resolve(pageResponse)
    })
    const originalCreateObjectURL = window.URL.createObjectURL
    const originalRevokeObjectURL = window.URL.revokeObjectURL
    window.URL.createObjectURL = vi.fn(() => 'blob:usage-export')
    window.URL.revokeObjectURL = vi.fn()
    let filename = ''
    const clickSpy = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function () {
      filename = this.download
    })

    try {
      const exportMenu = wrapper.findAllComponents(UDropdownMenu).find((menu) =>
        (menu.props('items') as any[]).flat().some((item: any) => item?.label === 'Export CSV')
      )
      expect(exportMenu).toBeDefined()
      const csvItem = (exportMenu!.props('items') as any[]).flat().find((item: any) => item?.label === 'Export CSV')
      csvItem.onSelect()
      await nextTick()
      const initialParams = { ...query.mock.calls[0][0] }
      expect(initialParams).toMatchObject({
        page: 1, page_size: 100, start_date: '2026-03-01', end_date: '2026-03-08',
        sort_by: 'created_at', sort_order: 'desc',
      })

      const keySelect = wrapper.findAllComponents(Select).find((select) =>
        select.props('options').some((option: SelectOption) => option.label === 'All API Keys')
      )!
      keySelect.vm.$emit('update:modelValue', 1)
      keySelect.vm.$emit('change', 1)
      datePicker.vm.$emit('change', { startDate: '2026-04-01', endDate: '2026-04-08', preset: null })
      wrapper.findComponent(UsageTable).vm.$emit('sort', 'actual_cost', 'asc')
      await flushPromises()
      expect(query).toHaveBeenCalledWith(expect.objectContaining({
        api_key_id: 1, start_date: '2026-04-01', end_date: '2026-04-08',
        sort_by: 'actual_cost', sort_order: 'asc',
      }), expect.anything())

      resolveFirstPage(pageResponse)
      await flushPromises()

      expect(exportSignal).toBeInstanceOf(AbortSignal)
      const { cursor_mode: _probeCursorMode, ...offsetParams } = initialParams
      const exportCalls = query.mock.calls.filter(([, options]) => options?.signal === exportSignal).map(([params]) => params)
      expect.soft(exportCalls).toEqual([
        initialParams,
        { ...offsetParams, page: 2, page_size: 50 },
        { ...offsetParams, page: 3, page_size: 50 },
      ])
      expect.soft(filename).toBe('usage_2026-03-01_to_2026-03-08.csv')
      expect(showSuccess).toHaveBeenCalledWith('Export success')
      expect(showError).not.toHaveBeenCalled()
    } finally {
      window.URL.createObjectURL = originalCreateObjectURL
      window.URL.revokeObjectURL = originalRevokeObjectURL
      clickSpy.mockRestore()
      wrapper.unmount()
    }
  })

  it('exports historical image rows with image billing mode derived from image_count', async () => {
    query.mockResolvedValue({
      items: [
        {
          ...usageLog,
          request_id: 'req-user-export-legacy-image',
          actual_cost: 0.2,
          total_cost: 0.2,
          input_cost: 0,
          output_cost: 0,
          cache_creation_cost: 0,
          cache_read_cost: 0,
          input_tokens: 0,
          output_tokens: 0,
          cache_creation_tokens: 0,
          cache_read_tokens: 0,
          image_count: 1,
          model: 'gpt-image-2',
          billing_mode: null,
          ip_address: null,
        },
      ],
      total: 1,
      pages: 1,
    })

    const wrapper = mountUsageView()
    await flushPromises()

    let csvContent = ''
    const OriginalBlob = globalThis.Blob
    vi.stubGlobal('Blob', vi.fn((parts: BlobPart[], options?: BlobPropertyBag) => {
      csvContent = parts.map((part) => String(part)).join('')
      return new OriginalBlob(parts, options)
    }))
    const originalCreateObjectURL = window.URL.createObjectURL
    const originalRevokeObjectURL = window.URL.revokeObjectURL
    window.URL.createObjectURL = vi.fn(() => 'blob:usage-export') as typeof window.URL.createObjectURL
    window.URL.revokeObjectURL = vi.fn(() => {}) as typeof window.URL.revokeObjectURL
    const clickSpy = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})

    await (wrapper.vm as any).exportToCSV()

    expect(csvContent).toContain('Billing Mode')
    expect(csvContent).toContain('Image')
    expect(csvContent).not.toContain(',Token,0,0,0,0,')

    window.URL.createObjectURL = originalCreateObjectURL
    window.URL.revokeObjectURL = originalRevokeObjectURL
    vi.unstubAllGlobals()
    clickSpy.mockRestore()
  })

  it('exports multiple pages via cursor_mode without failing when live traffic arrives', async () => {
    query.mockResolvedValue({
      items: [{ ...usageLog, id: 10 }],
      total: 10,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    const wrapper = mountUsageView()
    await flushPromises()

    let csvContent = ''
    const OriginalBlob = globalThis.Blob
    vi.stubGlobal('Blob', vi.fn((parts: BlobPart[], options?: BlobPropertyBag) => {
      csvContent = parts.map((part) => String(part)).join('')
      return new OriginalBlob(parts, options)
    }))
    const originalCreateObjectURL = window.URL.createObjectURL
    const originalRevokeObjectURL = window.URL.revokeObjectURL
    window.URL.createObjectURL = vi.fn(() => 'blob:usage-export') as typeof window.URL.createObjectURL
    window.URL.revokeObjectURL = vi.fn(() => {}) as typeof window.URL.revokeObjectURL
    const clickSpy = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})

    query.mockClear()
    query
      .mockResolvedValueOnce({
        items: [{ ...usageLog, id: 10, request_id: 'req-10' }, { ...usageLog, id: 9, request_id: 'req-9' }],
        page_size: 2,
        has_more: true,
        next_cursor: 'cur-9',
      })
      .mockResolvedValueOnce({
        items: [{ ...usageLog, id: 8, request_id: 'req-8' }],
        page_size: 2,
        has_more: false,
      })

    try {
      await (wrapper.vm as any).exportToCSV()

      expect(query).toHaveBeenCalledTimes(2)
      expect(query.mock.calls[0][0]).toMatchObject({
        cursor_mode: true,
        page: 1,
        page_size: 100,
        sort_by: 'created_at',
        sort_order: 'desc',
      })
      expect(query.mock.calls[0][0]).not.toHaveProperty('cursor')
      expect(query.mock.calls[1][0]).toMatchObject({
        cursor_mode: true,
        cursor: 'cur-9',
        page: undefined,
        page_size: 2,
        sort_by: 'created_at',
        sort_order: 'desc',
      })
      expect(showSuccess).toHaveBeenCalledWith('Export success')
      expect(showError).not.toHaveBeenCalled()
      expect(csvContent.trim().split('\n')).toHaveLength(4)
    } finally {
      window.URL.createObjectURL = originalCreateObjectURL
      window.URL.revokeObjectURL = originalRevokeObjectURL
      vi.unstubAllGlobals()
      clickSpy.mockRestore()
      wrapper.unmount()
    }
  })

  it('handles mixed-version rolling canary in both directions without sending cursor_mode with page>1', async () => {
    query.mockResolvedValue({
      items: [{ ...usageLog, id: 10 }],
      total: 3,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    const wrapper = mountUsageView()
    await flushPromises()

    let csvContent = ''
    const OriginalBlob = globalThis.Blob
    vi.stubGlobal('Blob', vi.fn((parts: BlobPart[], options?: BlobPropertyBag) => {
      csvContent = parts.map((part) => String(part)).join('')
      return new OriginalBlob(parts, options)
    }))
    const originalCreateObjectURL = window.URL.createObjectURL
    const originalRevokeObjectURL = window.URL.revokeObjectURL
    window.URL.createObjectURL = vi.fn(() => 'blob:usage-export') as typeof window.URL.createObjectURL
    window.URL.revokeObjectURL = vi.fn(() => {}) as typeof window.URL.revokeObjectURL
    const clickSpy = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})

    try {
      // Direction 1: page 1 hits legacy node (no has_more), page 2 must omit cursor_mode so new nodes do not 400.
      query.mockClear()
      showSuccess.mockClear()
      showError.mockClear()
      query
        .mockResolvedValueOnce({
          items: [{ ...usageLog, id: 10 }, { ...usageLog, id: 9 }],
          total: 3,
          page: 1,
          page_size: 2,
          pages: 2,
        })
        .mockResolvedValueOnce({
          items: [{ ...usageLog, id: 8 }],
          total: 3,
          page: 2,
          page_size: 2,
          pages: 2,
        })

      await (wrapper.vm as any).exportToCSV()
      expect(query).toHaveBeenCalledTimes(2)
      expect(query.mock.calls[0][0]).toMatchObject({ page: 1, cursor_mode: true })
      expect(query.mock.calls[1][0]).toMatchObject({ page: 2, page_size: 2 })
      expect(query.mock.calls[1][0]).not.toHaveProperty('cursor_mode')
      expect(query.mock.calls[1][0]).not.toHaveProperty('cursor')
      expect(showSuccess).toHaveBeenCalledWith('Export success')
      expect(showError).not.toHaveBeenCalled()
      expect(csvContent.trim().split('\n')).toHaveLength(4)

      // Direction 2: page 1 hits new node (has_more=true), page 2 hits legacy node (no has_more) ->
      // restarts cleanly in pure offset mode without cursor_mode.
      query.mockClear()
      showSuccess.mockClear()
      showError.mockClear()
      query
        .mockResolvedValueOnce({
          items: [{ ...usageLog, id: 10 }, { ...usageLog, id: 9 }],
          page_size: 2,
          has_more: true,
          next_cursor: 'cur-9',
        })
        .mockResolvedValueOnce({
          items: [{ ...usageLog, id: 10 }, { ...usageLog, id: 9 }],
          total: 3,
          page: 1,
          page_size: 2,
          pages: 2,
        })
        .mockResolvedValueOnce({
          items: [{ ...usageLog, id: 10 }, { ...usageLog, id: 9 }],
          total: 3,
          page: 1,
          page_size: 2,
          pages: 2,
        })
        .mockResolvedValueOnce({
          items: [{ ...usageLog, id: 8 }],
          total: 3,
          page: 2,
          page_size: 2,
          pages: 2,
        })

      await (wrapper.vm as any).exportToCSV()
      expect(query).toHaveBeenCalledTimes(4)
      expect(query.mock.calls[0][0]).toMatchObject({ page: 1, cursor_mode: true })
      expect(query.mock.calls[1][0]).toMatchObject({ cursor_mode: true, cursor: 'cur-9', page: undefined })
      expect(query.mock.calls[2][0]).toMatchObject({ page: 1, page_size: 100 })
      expect(query.mock.calls[2][0]).not.toHaveProperty('cursor_mode')
      expect(query.mock.calls[3][0]).toMatchObject({ page: 2, page_size: 2 })
      expect(query.mock.calls[3][0]).not.toHaveProperty('cursor_mode')
      expect(showSuccess).toHaveBeenCalledWith('Export success')
      expect(showError).not.toHaveBeenCalled()
      expect(csvContent.trim().split('\n')).toHaveLength(4)
    } finally {
      window.URL.createObjectURL = originalCreateObjectURL
      window.URL.revokeObjectURL = originalRevokeObjectURL
      vi.unstubAllGlobals()
      clickSpy.mockRestore()
      wrapper.unmount()
    }
  })

  describe('when the backend turns an aggregate away (429 USAGE_STATS_BUSY)', () => {
    // What the API client rejects with for that answer: the Retry-After header is already read into retryAfter.
    const busy = (retryAfter = '2') => ({
      status: 429, code: 429, reason: 'USAGE_STATS_BUSY', retryAfter, message: 'Usage statistics are busy',
    })
    const trendPoint = (date: string) => ({
      date, requests: 1, input_tokens: 1, output_tokens: 1, cache_creation_tokens: 0, cache_read_tokens: 0,
      total_tokens: 2, cost: 0.1, actual_cost: 0.1,
    })
    const groupRow = { group_id: 1, group_name: 'default', requests: 1, total_tokens: 2, cost: 0.1, actual_cost: 0.1 }
    const hint = (wrapper: ReturnType<typeof mountUsageView>) => wrapper.find('[data-testid="usage-stats-busy"]')

    // The first load runs on real timers (flushPromises needs them); the busy answer arrives after fake timers
    // are installed, so Retry-After can be stepped through exactly.
    async function mountLoaded() {
      getDashboardSnapshotV2.mockResolvedValue({ trend: [trendPoint('2026-03-08')], groups: [groupRow] })
      const wrapper = mountUsageView()
      await flushPromises()
      const vm = wrapper.vm as any
      expect(vm.trendData).toHaveLength(1)
      expect(vm.groupStats).toHaveLength(1)
      vi.useFakeTimers()
      getDashboardSnapshotV2.mockClear()
      return { wrapper, vm }
    }
    async function settle() {
      await vi.advanceTimersByTimeAsync(0)
      await nextTick()
    }

    afterEach(() => {
      vi.useRealTimers()
    })

    it('keeps the charts on screen, shows a hint, and retries once after Retry-After', async () => {
      const { wrapper, vm } = await mountLoaded()
      const consoleError = vi.spyOn(console, 'error').mockImplementation(() => {})
      getDashboardSnapshotV2.mockRejectedValueOnce(busy('2'))

      vm.refreshData()
      await settle()

      expect(getDashboardSnapshotV2).toHaveBeenCalledTimes(1)
      expect(vm.trendData).toHaveLength(1)
      expect(vm.groupStats).toHaveLength(1)
      expect(hint(wrapper).text()).toBe('Statistics are busy, retrying shortly')
      expect(consoleError).not.toHaveBeenCalled()
      expect(showError).not.toHaveBeenCalled()

      await vi.advanceTimersByTimeAsync(1999)
      expect(getDashboardSnapshotV2).toHaveBeenCalledTimes(1)

      getDashboardSnapshotV2.mockResolvedValueOnce({ trend: [trendPoint('2026-03-09'), trendPoint('2026-03-10')], groups: [] })
      await vi.advanceTimersByTimeAsync(1)
      await nextTick()
      expect(getDashboardSnapshotV2).toHaveBeenCalledTimes(2)
      expect(vm.trendData).toHaveLength(2)
      expect(hint(wrapper).exists()).toBe(false)
      consoleError.mockRestore()
      wrapper.unmount()
    })

    it('retries only once: a second busy answer only changes the hint', async () => {
      const { wrapper, vm } = await mountLoaded()
      getDashboardSnapshotV2.mockRejectedValue(busy('1'))

      vm.refreshData()
      await settle()
      expect(getDashboardSnapshotV2).toHaveBeenCalledTimes(1)

      await vi.advanceTimersByTimeAsync(1000)
      await nextTick()
      expect(getDashboardSnapshotV2).toHaveBeenCalledTimes(2)
      expect(hint(wrapper).text()).toBe('Statistics are still busy, showing the previous data')

      await vi.advanceTimersByTimeAsync(120_000)
      expect(getDashboardSnapshotV2).toHaveBeenCalledTimes(2)
      expect(vm.trendData).toHaveLength(1)
      expect(vm.groupStats).toHaveLength(1)
      wrapper.unmount()
    })

    it('waits as long as Retry-After says', async () => {
      const { wrapper, vm } = await mountLoaded()
      getDashboardSnapshotV2.mockRejectedValueOnce(busy('5'))

      vm.refreshData()
      await settle()
      await vi.advanceTimersByTimeAsync(4999)
      expect(getDashboardSnapshotV2).toHaveBeenCalledTimes(1)
      await vi.advanceTimersByTimeAsync(1)
      expect(getDashboardSnapshotV2).toHaveBeenCalledTimes(2)
      wrapper.unmount()
    })

    it('retries every busy part of the page together, once, and keeps what each one already shows', async () => {
      const { wrapper, vm } = await mountLoaded()
      const statsBefore = vm.usageStats
      expect(statsBefore).not.toBeNull()
      const endpointStats = [{ endpoint: '/v1/messages', requests: 1, total_tokens: 2, cost: 0.1, actual_cost: 0.1 }]
      getStats.mockClear()
      getDashboardModels.mockClear()
      query.mockClear()
      getStats.mockRejectedValueOnce(busy('2')).mockRejectedValueOnce(busy('2'))
      getDashboardModels.mockRejectedValueOnce(busy('2'))
      query.mockRejectedValueOnce(busy('2'))
      getDashboardSnapshotV2.mockRejectedValueOnce(busy('2'))

      vm.refreshData()
      await settle()
      // Five answers turned away, one hint.
      expect(wrapper.findAll('[data-testid="usage-stats-busy"]')).toHaveLength(1)
      expect(vm.usageStats).toEqual(statsBefore)
      expect(vm.requestedModelStats).toHaveLength(1)
      expect(vm.usageLogs).toHaveLength(1)
      expect(showError).not.toHaveBeenCalled()

      getStats.mockResolvedValue({ total_requests: 9, endpoints: endpointStats })
      await vi.advanceTimersByTimeAsync(2000)
      await nextTick()
      // One automatic retry of each part (summary + endpoints, models, records, charts), not a loop.
      expect(getStats).toHaveBeenCalledTimes(4)
      expect(getDashboardModels).toHaveBeenCalledTimes(2)
      expect(query).toHaveBeenCalledTimes(2)
      expect(getDashboardSnapshotV2).toHaveBeenCalledTimes(2)
      expect(vm.usageStats).toMatchObject({ total_requests: 9 })
      expect(hint(wrapper).exists()).toBe(false)
      await vi.advanceTimersByTimeAsync(60_000)
      expect(getStats).toHaveBeenCalledTimes(4)
      wrapper.unmount()
    })

    it('does not show the load-failed toast when the record list is turned away, and retries it once', async () => {
      const { wrapper, vm } = await mountLoaded()
      const rows = vm.usageLogs
      query.mockClear()
      query.mockRejectedValueOnce(busy('2'))

      vm.refreshData()
      await settle()
      expect(showError).not.toHaveBeenCalled()
      expect(vm.usageLogs).toEqual(rows)
      expect(vm.loading).toBe(false)
      expect(hint(wrapper).exists()).toBe(true)

      query.mockResolvedValueOnce({ items: [usageLog, { ...usageLog, id: 2 }], total: 2, pages: 1 })
      await vi.advanceTimersByTimeAsync(2000)
      await nextTick()
      expect(query).toHaveBeenCalledTimes(2)
      expect(vm.usageLogs).toHaveLength(2)
      expect(vm.pagination.total).toBe(2)
      wrapper.unmount()
    })

    it('a refresh the user starts cancels the pending automatic retry', async () => {
      const { wrapper, vm } = await mountLoaded()
      getDashboardSnapshotV2.mockRejectedValueOnce(busy('2'))
      vm.refreshData()
      await settle()
      expect(hint(wrapper).exists()).toBe(true)

      await vi.advanceTimersByTimeAsync(500)
      vm.refreshData() // answered normally this time
      await settle()
      expect(hint(wrapper).exists()).toBe(false)
      expect(getDashboardSnapshotV2).toHaveBeenCalledTimes(2)

      await vi.advanceTimersByTimeAsync(60_000)
      expect(getDashboardSnapshotV2).toHaveBeenCalledTimes(2)
      wrapper.unmount()
    })

    it('leaves every other failure as it was: charts cleared, error logged, no hint, no retry', async () => {
      const { wrapper, vm } = await mountLoaded()
      const consoleError = vi.spyOn(console, 'error').mockImplementation(() => {})
      // The per-user panel limit is also a 429 but a different answer: it is not this page's busy state.
      getDashboardSnapshotV2.mockRejectedValueOnce({ status: 429, code: 429, reason: 'RATE_LIMITED', retryAfter: '30' })

      vm.refreshData()
      await settle()
      expect(vm.trendData).toEqual([])
      expect(vm.groupStats).toEqual([])
      expect(consoleError).toHaveBeenCalledWith('Failed to load chart data:', expect.objectContaining({ reason: 'RATE_LIMITED' }))
      expect(hint(wrapper).exists()).toBe(false)

      await vi.advanceTimersByTimeAsync(120_000)
      expect(getDashboardSnapshotV2).toHaveBeenCalledTimes(1)
      consoleError.mockRestore()
      wrapper.unmount()
    })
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

describe('user UsageView refresh window', () => {
  beforeEach(() => {
    query.mockReset()
    getStats.mockReset()
    getDashboardModels.mockReset()
    getDashboardSnapshotV2.mockReset()
    list.mockReset()
    getAvailable.mockReset()
    query.mockResolvedValue({ items: [], total: 0, pages: 0 })
    getStats.mockResolvedValue({})
    getDashboardModels.mockResolvedValue({ models: [] })
    getDashboardSnapshotV2.mockResolvedValue({ trend: [], groups: [] })
    list.mockResolvedValue({ items: [] })
    getAvailable.mockResolvedValue([])
  })

  const mountWithSlider = (stub: unknown) => mount(UsageView, {
    global: {
      stubs: {
        AppLayout: simpleStub,
        Pagination: true,
        Select: true,
        DateRangePicker: stub,
        Icon: true,
        UsageStatsCards: chartStub,
        UsageTable: chartStub,
        UserErrorRequestsTable: chartStub,
        ModelDistributionChart: chartStub,
        GroupDistributionChart: chartStub,
        EndpointDistributionChart: chartStub,
        TokenUsageTrend: chartStub,
      },
    },
  })

  it('slides an active preset window to now and reloads from page 1', async () => {
    const wrapper = mountWithSlider(sliderDateRangeStub({ startDate: '2026-10-17T10:44:00', endDate: '2026-10-17T10:44:00' }))
    await flushPromises()
    query.mockClear()
    ;(wrapper.vm as any).pagination.page = 3
    ;(wrapper.vm as any).refreshData()
    await flushPromises()
    expect(query).toHaveBeenLastCalledWith(
      expect.objectContaining({ page: 1, start_date: '2026-10-17T10:44:00', end_date: '2026-10-17T10:44:00' }),
      expect.anything(),
    )
    wrapper.unmount()
  })

  it('keeps a custom window untouched when refreshing', async () => {
    const wrapper = mountWithSlider(sliderDateRangeStub(null))
    await flushPromises()
    const initial = { ...(query.mock.calls.at(-1)?.[0] ?? {}) }
    query.mockClear()
    ;(wrapper.vm as any).refreshData()
    await flushPromises()
    const after = query.mock.calls.at(-1)?.[0] ?? {}
    expect(after.start_date).toBe(initial.start_date)
    expect(after.end_date).toBe(initial.end_date)
    expect(query).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })

  it('exposes request_id and response_msg_id columns and filters on requestIdClick', async () => {
    const wrapper = mountWithSlider(sliderDateRangeStub(null))
    await flushPromises()
    const vm = wrapper.vm as any
    const visibleKeys = vm.visibleColumns.map((col: { key: string }) => col.key)
    expect(visibleKeys).toEqual(expect.arrayContaining(['request_id', 'response_msg_id']))

    query.mockClear()
    getStats.mockClear()
    getDashboardModels.mockClear()
    getDashboardSnapshotV2.mockClear()
    vm.handleRequestIdClick('msg_011ChSwsWaLgTDX3Ay9jabZw')
    await flushPromises()
    expect(query).toHaveBeenLastCalledWith(
      expect.objectContaining({ page: 1, request_id: '=msg_011ChSwsWaLgTDX3Ay9jabZw' }),
      expect.anything(),
    )
    expect(getStats).not.toHaveBeenCalled()
    expect(getDashboardModels).not.toHaveBeenCalled()
    expect(getDashboardSnapshotV2).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('clamps the teleported column dropdown to available viewport height, flips origin-bottom, and tracks scroll', async () => {
    const originalInnerWidth = window.innerWidth
    const originalInnerHeight = window.innerHeight
    Object.defineProperty(window, 'innerWidth', { configurable: true, value: 667 })
    Object.defineProperty(window, 'innerHeight', { configurable: true, value: 375 })

    const wrapper = mountWithSlider(sliderDateRangeStub(null))
    await flushPromises()

    const triggerBtn = wrapper.get('[data-testid="usage-column-settings"]')
    const triggerWrap = triggerBtn.element.parentElement!
    let topPos = 315
    vi.spyOn(triggerWrap, 'getBoundingClientRect').mockImplementation(() => ({
      x: 580,
      y: topPos,
      top: topPos,
      bottom: topPos + 40,
      left: 580,
      right: 624,
      width: 44,
      height: 40,
      toJSON: () => ({}),
    }))

    await triggerBtn.trigger('click')
    await nextTick()

    const el = document.body.querySelector('[data-testid="usage-column-dropdown"]') as HTMLElement
    expect(el).not.toBeNull()
    expect(el.classList.contains('origin-bottom')).toBe(true)
    expect(el.classList.contains('origin-top')).toBe(false)
    expect(Number.parseFloat(el.style.bottom)).toBeGreaterThanOrEqual(8)
    expect(Number.parseFloat(el.style.maxHeight)).toBe(303)

    // Scroll shifts trigger toward the top -> flips downward and updates top/origin-top
    topPos = 40
    window.dispatchEvent(new Event('scroll'))
    await nextTick()

    expect(el.classList.contains('origin-top')).toBe(true)
    expect(Number.parseFloat(el.style.top)).toBe(84)
    expect(Number.parseFloat(el.style.maxHeight)).toBe(283)

    wrapper.unmount()
    Object.defineProperty(window, 'innerWidth', { configurable: true, value: originalInnerWidth })
    Object.defineProperty(window, 'innerHeight', { configurable: true, value: originalInnerHeight })
  })

  it('includes cyber and claude_refusal in request type filter options and queries with stream omitted', async () => {
    const wrapper = mountWithSlider(sliderDateRangeStub(null))
    await flushPromises()

    const typeSelect = wrapper
      .findAllComponents(Select)
      .find((comp) => (comp.props('options') as SelectOption[] | undefined)?.some((opt) => opt.value === 'ws_v2'))
    expect(typeSelect).toBeTruthy()
    expect(typeSelect!.props('placeholder')).toBe('All types')
    expect(typeSelect!.props('options')).toEqual([
      { value: null, label: 'All types', icon: 'i-lucide-layers' },
      { value: 'ws_v2', label: 'WS', icon: 'i-lucide-cable' },
      { value: 'live', label: 'Live', icon: 'i-lucide-radio' },
      { value: 'stream', label: 'Stream', icon: 'i-lucide-waves' },
      { value: 'sync', label: 'Sync', icon: 'i-lucide-arrow-left-right' },
      { value: 'cyber', label: 'Cyber', icon: 'i-lucide-shield-ban', iconClass: 'text-error' },
      { value: 'claude_refusal', label: 'Claude policy refusal', icon: 'i-lucide-shield-alert', iconClass: 'text-amber-500' },
      { value: 'upstream_zero_output', label: 'Upstream zero output', icon: 'i-lucide-alert-triangle', iconClass: 'text-orange-500' },
    ])

    for (const requestType of ['claude_refusal', 'upstream_zero_output', 'cyber'] as const) {
      query.mockClear()
      getStats.mockClear()
      getDashboardModels.mockClear()
      getDashboardSnapshotV2.mockClear()

      typeSelect!.vm.$emit('update:modelValue', requestType)
      typeSelect!.vm.$emit('change', requestType)
      await flushPromises()

      expect(query).toHaveBeenLastCalledWith(
        expect.objectContaining({ page: 1, request_type: requestType, stream: undefined }),
        expect.anything(),
      )
      expect(getStats).toHaveBeenCalledWith(
        expect.objectContaining({ request_type: requestType, stream: undefined }),
      )
      expect(getDashboardModels).toHaveBeenLastCalledWith(
        expect.objectContaining({ request_type: requestType, stream: undefined }),
      )
      expect(getDashboardSnapshotV2).toHaveBeenLastCalledWith(
        expect.objectContaining({ request_type: requestType, stream: undefined }),
      )
    }

    query.mockClear()
    typeSelect!.vm.$emit('update:modelValue', null)
    typeSelect!.vm.$emit('change', null)
    await flushPromises()
    expect(query).toHaveBeenLastCalledWith(
      expect.objectContaining({ page: 1, request_type: undefined, stream: undefined }),
      expect.anything(),
    )

    wrapper.unmount()
  })

  it('labels HTTP 499 clearly in the error tab status filter while keeping numeric query value 499', async () => {
    listMyErrorRequests.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20 })
    const wrapper = mountWithSlider(sliderDateRangeStub(null))
    await flushPromises()

    const errorTab = wrapper.findAll('[role="tab"]').find((btn) => btn.text().includes('Error records'))
    expect(errorTab).toBeTruthy()
    await errorTab!.trigger('click')
    await flushPromises()

    const statusSelect = wrapper
      .findAllComponents(Select)
      .find((comp) => (comp.props('options') as SelectOption[] | undefined)?.some((opt) => opt.value === 499))
    expect(statusSelect).toBeTruthy()
    expect(statusSelect!.props('options')).toContainEqual({
      value: 499,
      label: 'usage.errors.status499Badge',
    })

    wrapper.unmount()
  })
})
