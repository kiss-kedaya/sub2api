import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { defineComponent } from 'vue'

import AccountsView from '../AccountsView.vue'

const {
  listAccounts,
  listWithEtag,
  getBatchTodayStats,
  getUpstreamBillingProbeSettings,
  getAllProxies,
  getAllGroups,
  batchSummary,
  listTimers,
  previewTimer,
  saveTimer,
  cancelTimer
} = vi.hoisted(() => ({
  listAccounts: vi.fn(),
  listWithEtag: vi.fn(),
  getBatchTodayStats: vi.fn(),
  getUpstreamBillingProbeSettings: vi.fn(),
  getAllProxies: vi.fn(),
  getAllGroups: vi.fn(),
  batchSummary: vi.fn(),
  listTimers: vi.fn(),
  previewTimer: vi.fn(),
  saveTimer: vi.fn(),
  cancelTimer: vi.fn()
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      list: listAccounts,
      listWithEtag,
      getById: vi.fn(),
      refreshCredentials: vi.fn(),
      getBatchTodayStats,
      getUpstreamBillingProbeSettings,
      delete: vi.fn(),
      batchClearError: vi.fn(),
      batchRefresh: vi.fn(),
      setSchedulable: vi.fn()
    },
    proxies: { getAll: getAllProxies },
    groups: { getAll: getAllGroups }
  }
}))

vi.mock('@/api/admin/schedulableTimers', () => ({
  schedulableTimersAPI: {
    batchSummary,
    list: listTimers,
    preview: previewTimer,
    save: saveTimer,
    cancel: cancelTimer
  }
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showError: vi.fn(), showWarning: vi.fn(), showSuccess: vi.fn(), showInfo: vi.fn() })
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({ token: 'test-token', isSimpleMode: false, isAdmin: true, isAdminObserver: false })
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

const DataTableStub = defineComponent({
  props: { data: { type: Array, default: () => [] } },
  template: `
    <div>
      <div v-for="row in data" :key="row.id" :data-row-id="row.id">
        <slot name="cell-schedulable" :row="row" />
      </div>
    </div>
  `
})

const rows = Array.from({ length: 20 }, (_, index) => ({
  id: index + 1,
  name: `account-${index + 1}`,
  platform: 'openai',
  type: 'oauth',
  status: 'active',
  schedulable: true,
  concurrency: 2,
  priority: 1,
  group_ids: [7],
  extra: {},
  credentials: {}
}))

describe('AccountsView schedulable timer batch summary', () => {
  beforeEach(() => {
    localStorage.clear()
    vi.clearAllMocks()
    listAccounts.mockResolvedValue({ items: rows, total: rows.length, page: 1, page_size: 20, pages: 1 })
    listWithEtag.mockResolvedValue({ notModified: true, etag: null, data: null })
    getBatchTodayStats.mockResolvedValue({ stats: {} })
    getUpstreamBillingProbeSettings.mockResolvedValue({ enabled: false })
    getAllProxies.mockResolvedValue([])
    getAllGroups.mockResolvedValue([])
    batchSummary.mockResolvedValue({
      summaries: {
        '1': {
          account_id: 1,
          has_schedule: true,
          pending: [{
            account_id: 1,
            action: 'close',
            version: 1,
            execute_at: '2026-10-23T00:00:00Z',
            timezone: 'Asia/Shanghai',
            local_date: '2026-10-23',
            local_time: '08:00',
            offset: '+08:00',
            requested_by: 1,
            status: 'pending',
            attempts: 0,
            actual_at: null,
            reason: ''
          }],
          recurring: null
        }
      },
      server_now: '2026-10-22T00:00:00Z'
    })
    listTimers.mockResolvedValue({
      tasks: [],
      recurring: null,
      history: [],
      server_now: '2026-10-22T00:00:00Z',
      poll_seconds: 30,
      open_grace_seconds: 900,
      max_delay_minutes: 527040
    })
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('loads 20 rows with 1 batch-summary call, 0 per-row timer GETs, and lazily loads only on click', async () => {
    const wrapper = mount(AccountsView, {
      attachTo: document.body,
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          TablePageLayout: { template: '<div><slot name="filters" /><slot name="table" /><slot name="pagination" /></div>' },
          DataTable: DataTableStub,
          BaseDialog: { props: ['show'], template: '<div v-if="show"><slot /></div>' },
          AccountTableActions: { template: '<div><slot name="after" /></div>' },
          AccountTableFilters: true,
          AccountBulkActionsBar: true,
          Pagination: true,
          ConfirmDialog: true,
          AccountActionMenu: true,
          ImportDataModal: true,
          ReAuthAccountModal: true,
          AccountTestModal: true,
          AccountBatchTestModal: true,
          AccountStatsModal: true,
          AccountDetailSlideover: true,
          ScheduledTestsPanel: true,
          SyncFromCrsModal: true,
          TempUnschedStatusModal: true,
          ErrorPassthroughRulesModal: true,
          TLSFingerprintProfilesModal: true,
          CreateAccountModal: true,
          EditAccountModal: true,
          BulkEditAccountModal: true,
          PlatformTypeBadge: true,
          AccountCapacityCell: true,
          AccountStatusIndicator: true,
          AccountTodayStatsCell: true,
          AccountGroupsCell: true,
          AccountUsageCell: true,
          UpstreamBillingRateCell: true,
          HelpTooltip: true,
          Icon: true,
          Teleport: true
        }
      }
    })
    await flushPromises()

    expect(batchSummary).toHaveBeenCalledTimes(1)
    expect(batchSummary).toHaveBeenCalledWith(rows.map(r => r.id))
    expect(listTimers).not.toHaveBeenCalled()

    const entries = wrapper.findAll('[data-test="timer-entry"]')
    expect(entries).toHaveLength(20)
    expect(entries[0].attributes('data-scheduled')).toBe('true')
    expect(entries[1].attributes('data-scheduled')).toBe('false')

    await entries[0].trigger('click')
    await flushPromises()
    expect(listTimers).toHaveBeenCalledTimes(1)
    expect(listTimers).toHaveBeenCalledWith(1)

    wrapper.unmount()
  })
})
