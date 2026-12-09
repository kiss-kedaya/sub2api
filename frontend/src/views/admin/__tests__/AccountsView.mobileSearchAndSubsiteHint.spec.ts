import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { defineComponent } from 'vue'
import AccountsView from '../AccountsView.vue'

const {
  listAccounts,
  listSelfOperatedAccounts,
  getAllProxies,
  getAllGroups,
  getBatchTodayStats,
  getUpstreamBillingProbeSettings,
  routerPush,
  showError,
  authState,
  appState,
} = vi.hoisted(() => ({
  listAccounts: vi.fn(),
  listSelfOperatedAccounts: vi.fn(),
  getAllProxies: vi.fn(),
  getAllGroups: vi.fn(),
  getBatchTodayStats: vi.fn(),
  getUpstreamBillingProbeSettings: vi.fn(),
  routerPush: vi.fn(),
  showError: vi.fn(),
  authState: {
    token: 'test-token',
    isSimpleMode: false,
    isAdmin: true,
    isAdminObserver: false,
  },
  appState: {
    subsiteEnabled: true,
  },
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      list: listAccounts,
      getById: vi.fn(),
      refreshCredentials: vi.fn(),
      listWithEtag: vi.fn(),
      getBatchTodayStats,
      getUpstreamBillingProbeSettings,
      delete: vi.fn(),
      batchClearError: vi.fn(),
      batchRefresh: vi.fn(),
      toggleSchedulable: vi.fn(),
    },
    proxies: { getAll: getAllProxies },
    groups: { getAll: getAllGroups },
    subsites: { listSelfOperatedAccounts },
  },
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError,
    showWarning: vi.fn(),
    showSuccess: vi.fn(),
    showInfo: vi.fn(),
    get subsiteEnabled() {
      return appState.subsiteEnabled
    },
  }),
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => authState,
}))

vi.mock('vue-router', async () => {
  const actual = await vi.importActual<typeof import('vue-router')>('vue-router')
  return {
    ...actual,
    useRouter: () => ({ push: routerPush, replace: vi.fn() }),
    useRoute: () => ({ query: {}, path: '/admin/accounts' }),
  }
})

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) =>
        params ? `${key}:${JSON.stringify(params)}` : key,
    }),
  }
})

const DataTableStub = defineComponent({
  props: { data: { type: Array, default: () => [] }, loading: Boolean },
  template: `
    <div>
      <div v-if="data.length === 0 && !loading" data-test="table-empty">
        <slot name="empty" />
      </div>
      <div v-for="row in data" :key="row.id" data-test="account-row">
        <span data-test="account-name">{{ row.name }}</span>
      </div>
    </div>
  `,
})

const AccountTableFiltersStub = defineComponent({
  props: ['searchQuery', 'filters', 'groups'],
  emits: ['update:searchQuery', 'update:filters', 'change', 'search'],
  template: '<div data-test="filters-stub"><slot name="actions" /></div>',
})

const EditAccountModalStub = defineComponent({
  props: { show: Boolean, account: { type: Object, default: null } },
  emits: ['close', 'updated'],
  template: '<div data-test="edit-modal-stub" />',
})

function mountView() {
  return mount(AccountsView, {
    global: {
      stubs: {
        AppLayout: { template: '<div><slot /></div>' },
        TablePageLayout: {
          template: '<div><slot name="filters" /><slot name="table" /><slot name="pagination" /></div>',
        },
        DataTable: DataTableStub,
        AccountTableActions: { template: '<div><slot name="after" /></div>' },
        AccountTableFilters: AccountTableFiltersStub,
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
        CreateAccountModal: true,
        EditAccountModal: EditAccountModalStub,
        BulkEditAccountModal: true,
        SyncFromCrsModal: true,
        TempUnschedStatusModal: true,
        CustomUsageConfigModal: true,
        UpstreamOpsImportModal: true,
        TotpStepUpDialog: true,
        AdminPageHeader: true,
        AdminRowAction: true,
        HelpTooltip: true,
      },
    },
  })
}

describe('AccountsView mobile ID search & subsite self-operated account hint', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.useFakeTimers()
    authState.isAdmin = true
    authState.isAdminObserver = false
    appState.subsiteEnabled = true

    listAccounts.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20, pages: 0 })
    listSelfOperatedAccounts.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 5, pages: 0 })
    getAllProxies.mockResolvedValue([])
    getAllGroups.mockResolvedValue([])
    getBatchTodayStats.mockResolvedValue({ stats: {} })
    getUpstreamBillingProbeSettings.mockResolvedValue({ enabled: false, interval_minutes: 60 })
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('shows subsite self-operated hint and navigates on click when main pool returns 0 for a subsite account ID', async () => {
    listSelfOperatedAccounts.mockResolvedValueOnce({
      items: [
        {
          id: 42001,
          subsite_id: 101,
          subsite_name: 'Partner Alpha',
          name: 'partner-claude-pool',
          platform: 'anthropic',
          type: 'oauth',
          status: 'active',
          schedulable: true,
          concurrency: 5,
          priority: 1,
          created_at: '2026-12-01T00:00:00Z',
          updated_at: '2026-12-01T00:00:00Z',
        },
      ],
      total: 1,
      page: 1,
      page_size: 5,
      pages: 1,
    })

    const wrapper = mountView()
    await flushPromises()
    expect(listSelfOperatedAccounts).not.toHaveBeenCalled()

    // Trigger immediate search with full-width mobile IME input "＃４２００１"
    const filters = wrapper.getComponent(AccountTableFiltersStub)
    filters.vm.$emit('update:searchQuery', '＃４２００１')
    filters.vm.$emit('search', '＃４２００１')
    await flushPromises()

    // Immediate search cancels the pending debounce so only one search request fires
    vi.advanceTimersByTime(500)
    await flushPromises()
    expect(listAccounts).toHaveBeenCalledTimes(2) // 1 initial mount + 1 immediate search

    expect(listSelfOperatedAccounts).toHaveBeenCalledTimes(1)
    expect(listSelfOperatedAccounts).toHaveBeenCalledWith(
      { page: 1, page_size: 5, search: '42001' },
      { silentStepUp: true },
    )

    const hint = wrapper.get('[data-testid="accounts-subsite-self-operated-hint"]')
    expect(hint.text()).toContain('42001')
    expect(hint.text()).toContain('partner-claude-pool')
    expect(hint.text()).toContain('Partner Alpha')
    expect(hint.text()).toContain('101')

    await wrapper.get('[data-testid="accounts-go-subsite-self-operated"]').trigger('click')
    expect(routerPush).toHaveBeenCalledWith({
      path: '/admin/subsites',
      query: {
        tab: 'self-operated',
        subtab: 'accounts',
        search: '42001',
      },
    })
    wrapper.unmount()
  })

  it('swallows subsite lookup errors silently and skips lookup for observer admins or disabled subsite feature', async () => {
    listSelfOperatedAccounts.mockRejectedValueOnce(new Error('403 STEP_UP_REQUIRED'))
    const wrapper = mountView()
    await flushPromises()

    const filters = wrapper.getComponent(AccountTableFiltersStub)
    filters.vm.$emit('update:searchQuery', '#42001')
    filters.vm.$emit('search', '#42001')
    await flushPromises()

    expect(listSelfOperatedAccounts).toHaveBeenCalledTimes(1)
    expect(showError).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="accounts-subsite-self-operated-hint"]').exists()).toBe(false)
    wrapper.unmount()

    // Observer admin must not query subsite self-operated endpoint
    vi.clearAllMocks()
    authState.isAdminObserver = true
    const observerWrapper = mountView()
    await flushPromises()
    observerWrapper.getComponent(AccountTableFiltersStub).vm.$emit('update:searchQuery', '#42001')
    observerWrapper.getComponent(AccountTableFiltersStub).vm.$emit('search', '#42001')
    await flushPromises()
    expect(listSelfOperatedAccounts).not.toHaveBeenCalled()
    observerWrapper.unmount()
  })

  it('keeps an account matched by ID in the list after local edit/patch even when its name does not contain the ID', async () => {
    const account = {
      id: 42001,
      name: 'prod-anthropic-alpha',
      platform: 'anthropic',
      type: 'oauth',
      status: 'active',
      schedulable: true,
      priority: 1,
      concurrency: 5,
      created_at: '2026-12-01T00:00:00Z',
      updated_at: '2026-12-01T00:00:00Z',
    }
    listAccounts.mockResolvedValue({
      items: [account],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })

    const wrapper = mountView()
    await flushPromises()

    const filters = wrapper.getComponent(AccountTableFiltersStub)
    filters.vm.$emit('update:searchQuery', '#42001')
    filters.vm.$emit('search', '#42001')
    await flushPromises()
    expect(wrapper.findAll('[data-test="account-row"]')).toHaveLength(1)

    // Invoke handleAccountUpdated (via vm) to simulate editing/toggling the ID-searched row
    ;(wrapper.vm as unknown as { handleAccountUpdated: (acc: typeof account) => void }).handleAccountUpdated({
      ...account,
      name: 'renamed-still-no-digits',
    })
    await flushPromises()

    const rows = wrapper.findAll('[data-test="account-row"]')
    expect(rows).toHaveLength(1)
    expect(rows[0].text()).toContain('renamed-still-no-digits')
    wrapper.unmount()
  })
})
