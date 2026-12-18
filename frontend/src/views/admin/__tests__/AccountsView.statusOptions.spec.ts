import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { defineComponent } from 'vue'
import { createMemoryHistory, createRouter } from 'vue-router'
import AccountsView from '../AccountsView.vue'
import zhAccounts from '@/i18n/locales/zh/admin/accounts'
import enAccounts from '@/i18n/locales/en/admin/accounts'

const mocks = vi.hoisted(() => ({
  listAccounts: vi.fn(),
  listWithEtag: vi.fn(),
  getBatchTodayStats: vi.fn(),
  getUpstreamBillingProbeSettings: vi.fn(),
  getAllProxies: vi.fn(),
  getAllGroups: vi.fn(),
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      list: mocks.listAccounts,
      listWithEtag: mocks.listWithEtag,
      getBatchTodayStats: mocks.getBatchTodayStats,
      getUpstreamBillingProbeSettings: mocks.getUpstreamBillingProbeSettings,
      delete: vi.fn(),
      batchClearError: vi.fn(),
      batchRefresh: vi.fn(),
      toggleSchedulable: vi.fn(),
    },
    proxies: { getAll: mocks.getAllProxies },
    groups: { getAll: mocks.getAllGroups },
  },
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showError: vi.fn(), showWarning: vi.fn(), showSuccess: vi.fn(), showInfo: vi.fn() }),
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({ token: 'test-token', isSimpleMode: false }),
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

const AccountTableFiltersCapture = defineComponent({
  name: 'AccountTableFilters',
  props: {
    searchQuery: { type: String, default: '' },
    filters: { type: Object, required: true },
    groups: { type: Array, default: () => [] },
    statusOptions: { type: Array, default: undefined },
  },
  template: '<div data-test="filters-capture"><slot name="actions" /></div>',
})

async function mountAt(path: string) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/admin/accounts', component: { template: '<div />' } }],
  })
  await router.push(path)
  await router.isReady()

  const wrapper = mount(AccountsView, {
    global: {
      plugins: [router],
      stubs: {
        AppLayout: { template: '<div><slot /></div>' },
        TablePageLayout: { template: '<div><slot name="filters" /><slot name="table" /><slot name="pagination" /></div>' },
        AccountTableFilters: AccountTableFiltersCapture,
        AccountTableSection: true,
        AccountTableActions: true,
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
        AdminPageHeader: true,
        UDropdownMenu: true,
        UButton: true,
        Teleport: true,
      },
    },
  })
  await flushPromises()
  return { wrapper, router }
}

describe('AccountsView complete localized status options (#1247)', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mocks.listAccounts.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20, pages: 1 })
    mocks.listWithEtag.mockResolvedValue({ notModified: false, data: { items: [], total: 0, page: 1, page_size: 20, pages: 1 } })
    mocks.getBatchTodayStats.mockResolvedValue({ stats: {} })
    mocks.getUpstreamBillingProbeSettings.mockResolvedValue({ enabled: true })
    mocks.getAllProxies.mockResolvedValue([])
    mocks.getAllGroups.mockResolvedValue([])
  })

  afterEach(() => {
    localStorage.clear()
  })

  it('passes complete localized statusOptions covering every operational & anomaly filter to AccountTableFilters', async () => {
    const { wrapper } = await mountAt('/admin/accounts?status=balance_paused')
    const filtersComp = wrapper.getComponent(AccountTableFiltersCapture)
    const statusOptions = filtersComp.props('statusOptions') as Array<{ value: string; label: string }>

    expect(Array.isArray(statusOptions)).toBe(true)
    const values = statusOptions.map((opt) => opt.value)
    expect(values).toEqual(
      expect.arrayContaining([
        '',
        'anomalous',
        'active',
        'inactive',
        'error',
        'rate_limited',
        'overloaded',
        'temp_unschedulable',
        'unschedulable',
        'expired',
        'rate_sync_enabled',
        'rate_sync_anomaly',
        'rate_probe_failed',
        'probe_enabled',
        'rate_guard_paused',
        'balance_paused',
        'balance_alerting',
        'quality_paused',
        'pool_mode',
      ]),
    )
    expect(filtersComp.props('filters')).toMatchObject({ status: 'balance_paused' })
    const balancePausedOpt = statusOptions.find((opt) => opt.value === 'balance_paused')
    expect(balancePausedOpt?.label).toBe('admin.accounts.statusFilters.balancePaused')

    // Keep zh/en locale keys 1:1 aligned under admin.accounts.statusFilters
    expect(Object.keys(zhAccounts.accounts.statusFilters).sort()).toEqual(
      Object.keys(enAccounts.accounts.statusFilters).sort(),
    )
    wrapper.unmount()
  })

  it('normalizes ?status=disabled deep-link to inactive so it matches the localized inactive option', async () => {
    const { wrapper } = await mountAt('/admin/accounts?status=disabled')
    const filtersComp = wrapper.getComponent(AccountTableFiltersCapture)
    expect(filtersComp.props('filters')).toMatchObject({ status: 'inactive' })
    wrapper.unmount()
  })
})
