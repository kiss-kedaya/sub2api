import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { defineComponent } from 'vue'

import zhAccounts from '@/i18n/locales/zh/admin/accounts'
import enAccounts from '@/i18n/locales/en/admin/accounts'
import AccountsView from '../AccountsView.vue'

const {
  listAccounts,
  listWithEtag,
  getBatchTodayStats,
  getUpstreamBillingProbeSettings,
  getAllProxies,
  getAllGroups,
  batchSummary,
  batchClearError,
  batchRefresh,
  confirmAction,
  showSuccess,
  showError
} = vi.hoisted(() => ({
  listAccounts: vi.fn(),
  listWithEtag: vi.fn(),
  getBatchTodayStats: vi.fn(),
  getUpstreamBillingProbeSettings: vi.fn(),
  getAllProxies: vi.fn(),
  getAllGroups: vi.fn(),
  batchSummary: vi.fn(),
  batchClearError: vi.fn(),
  batchRefresh: vi.fn(),
  confirmAction: vi.fn(),
  showSuccess: vi.fn(),
  showError: vi.fn()
}))

vi.mock('@/composables/useConfirmation', () => ({
  confirm: confirmAction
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
      batchClearError,
      batchRefresh,
      setSchedulable: vi.fn()
    },
    proxies: { getAll: getAllProxies },
    groups: { getAll: getAllGroups }
  }
}))

vi.mock('@/api/admin/schedulableTimers', () => ({
  schedulableTimersAPI: {
    batchSummary,
    list: vi.fn(),
    preview: vi.fn(),
    save: vi.fn(),
    cancel: vi.fn()
  }
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showError, showWarning: vi.fn(), showSuccess, showInfo: vi.fn() })
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({ token: 'test-token', isSimpleMode: false, isAdmin: true, isAdminObserver: false })
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) =>
        params && 'count' in params ? `${key}(count=${String(params.count)})` : key
    })
  }
})

const DataTableStub = defineComponent({
  props: { data: { type: Array, default: () => [] } },
  template: '<div />'
})

function mountView() {
  return mount(AccountsView, {
    global: {
      stubs: {
        AppLayout: { template: '<div><slot /></div>' },
        TablePageLayout: { template: '<div><slot name="filters" /><slot name="table" /><slot name="pagination" /></div>' },
        DataTable: DataTableStub,
        BaseDialog: { props: ['show'], template: '<div v-if="show"><slot /></div>' },
        AccountTableActions: true,
        AccountTableFilters: { template: '<div><slot name="actions" /></div>' },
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
}

describe('AccountsView bulk action confirmations', () => {
  beforeEach(() => {
    localStorage.clear()
    vi.clearAllMocks()
    listAccounts.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20, pages: 0 })
    listWithEtag.mockResolvedValue({ notModified: true, etag: null, data: null })
    getBatchTodayStats.mockResolvedValue({ stats: {} })
    getUpstreamBillingProbeSettings.mockResolvedValue({ enabled: false })
    getAllProxies.mockResolvedValue([])
    getAllGroups.mockResolvedValue([])
    batchSummary.mockResolvedValue({ summaries: {}, server_now: '2026-10-22T00:00:00Z' })
    batchClearError.mockResolvedValue({ success: 2, failed: 0 })
    batchRefresh.mockResolvedValue({ success: 2, failed: 0 })
  })

  it('snapshots account IDs before awaiting confirm and uses dedicated zh/en messages with count', async () => {
    expect(zhAccounts.accounts.bulkActions.confirmResetStatus).toContain('{count}')
    expect(zhAccounts.accounts.bulkActions.confirmRefreshToken).toContain('{count}')
    expect(enAccounts.accounts.bulkActions.confirmResetStatus).toContain('{count}')
    expect(enAccounts.accounts.bulkActions.confirmRefreshToken).toContain('{count}')

    const wrapper = mountView()
    await flushPromises()
    const vm = wrapper.vm as unknown as {
      setSelectedIds: (ids: number[]) => void
      handleBulkResetStatus: () => Promise<void>
      handleBulkRefreshToken: () => Promise<void>
    }

    // Empty selection bails without confirming or invoking APIs.
    vm.setSelectedIds([])
    await vm.handleBulkResetStatus()
    await vm.handleBulkRefreshToken()
    expect(confirmAction).not.toHaveBeenCalled()
    expect(batchClearError).not.toHaveBeenCalled()
    expect(batchRefresh).not.toHaveBeenCalled()

    // Reset status snapshots [11, 22] even if selection mutates while confirm dialog is open.
    vm.setSelectedIds([11, 22])
    let resolveResetConfirm!: (ok: boolean) => void
    confirmAction.mockReturnValueOnce(new Promise<boolean>(resolve => { resolveResetConfirm = resolve }))
    const resetPromise = vm.handleBulkResetStatus()
    expect(confirmAction).toHaveBeenLastCalledWith('admin.accounts.bulkActions.confirmResetStatus(count=2)')
    vm.setSelectedIds([99])
    resolveResetConfirm(true)
    await resetPromise
    await flushPromises()
    expect(batchClearError).toHaveBeenCalledWith([11, 22])

    // Refresh token snapshots [33, 44] even if selection mutates while confirm dialog is open.
    vm.setSelectedIds([33, 44])
    let resolveRefreshConfirm!: (ok: boolean) => void
    confirmAction.mockReturnValueOnce(new Promise<boolean>(resolve => { resolveRefreshConfirm = resolve }))
    const refreshPromise = vm.handleBulkRefreshToken()
    expect(confirmAction).toHaveBeenLastCalledWith('admin.accounts.bulkActions.confirmRefreshToken(count=2)')
    vm.setSelectedIds([77])
    resolveRefreshConfirm(true)
    await refreshPromise
    await flushPromises()
    expect(batchRefresh).toHaveBeenCalledWith([33, 44])

    wrapper.unmount()
  })
})
