import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'

import AccountsView from '../AccountsView.vue'

const confirmMock = vi.hoisted(() => vi.fn())
vi.mock('@/composables/useConfirmation', () => ({ confirm: confirmMock }))

const {
  listAccounts,
  listWithEtag,
  listUpstreamHosts,
  getBatchTodayStats,
  getUpstreamBillingProbeSettings,
  getAllProxies,
  getAllGroups
} = vi.hoisted(() => ({
  listAccounts: vi.fn(),
  listWithEtag: vi.fn(),
  listUpstreamHosts: vi.fn(),
  getBatchTodayStats: vi.fn(),
  getUpstreamBillingProbeSettings: vi.fn(),
  getAllProxies: vi.fn(),
  getAllGroups: vi.fn()
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      list: listAccounts,
      listWithEtag,
      listUpstreamHosts,
      getBatchTodayStats,
      getUpstreamBillingProbeSettings,
      batchDelete: vi.fn(),
      batchClearError: vi.fn(),
      batchRefresh: vi.fn(),
      bulkUpdate: vi.fn()
    },
    proxies: { getAll: getAllProxies },
    groups: { getAll: getAllGroups }
  }
}))

vi.mock('@/api/admin/schedulableTimers', () => ({
  schedulableTimersAPI: {
    batchSummary: vi.fn().mockResolvedValue({})
  }
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError: vi.fn(),
    showSuccess: vi.fn(),
    showInfo: vi.fn()
  })
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({
    token: 'test-token',
    isAdmin: true,
    isAdminObserver: false,
    isSimpleMode: false
  })
}))

vi.mock('vue-router', () => ({
  useRouter: () => ({ push: vi.fn(), replace: vi.fn() }),
  useRoute: () => ({ query: {}, path: '/admin/accounts' })
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) =>
        params ? `${key}:${JSON.stringify(params)}` : key
    })
  }
})

const sampleAccounts = [
  {
    id: 101,
    name: 'relay-a-openai',
    platform: 'openai',
    type: 'apikey',
    status: 'active',
    schedulable: true,
    credentials: { base_url: 'https://relay-a.example.com/v1' },
    extra: { upstream_billing_probe: { upstream_kind: 'sub2api' } },
    created_at: '2026-12-01T00:00:00Z',
    updated_at: '2026-12-01T00:00:00Z'
  },
  {
    id: 102,
    name: 'relay-a-claude',
    platform: 'anthropic',
    type: 'apikey',
    status: 'error',
    schedulable: true,
    credentials: { base_url: 'https://RELAY-A.example.com:443/v1' },
    extra: { upstream_billing_probe: { upstream_kind: 'sub2api' } },
    created_at: '2026-12-01T00:00:00Z',
    updated_at: '2026-12-01T00:00:00Z'
  },
  {
    id: 103,
    name: 'relay-b-key',
    platform: 'openai',
    type: 'apikey',
    status: 'active',
    schedulable: true,
    credentials: { base_url: 'https://relay-b.example.com:8443/v1' },
    extra: {},
    created_at: '2026-12-01T00:00:00Z',
    updated_at: '2026-12-01T00:00:00Z'
  },
  {
    id: 104,
    name: 'official-oauth',
    platform: 'anthropic',
    type: 'oauth',
    status: 'active',
    schedulable: true,
    credentials: {},
    extra: {},
    created_at: '2026-12-01T00:00:00Z',
    updated_at: '2026-12-01T00:00:00Z'
  }
]

const mountView = () => mount(AccountsView, {
  attachTo: document.body,
  global: {
    stubs: {
      AppLayout: { template: '<div><slot /></div>' },
      AdminPageHeader: { template: '<div><slot name="actions" /></div>' },
      TablePageLayout: {
        template: '<div><slot name="actions" /><slot name="filters" /><slot name="table" /><slot name="pagination" /></div>'
      },
      DataTable: {
        props: ['data'],
        template: '<div data-test="data-table"><div v-for="row in data" :key="row.id" :data-row-id="row.id">{{ row.name }}<slot name="cell-select" :row="row" /></div></div>'
      },
      Pagination: true,
      ConfirmDialog: true,
      AccountTableActions: { template: '<div><slot name="after" /></div>' },
      AccountTableFilters: {
        props: ['filters', 'searchQuery', 'groups'],
        emits: ['update:filters', 'change', 'update:searchQuery'],
        template: '<div><slot name="actions" /></div>'
      },
      AccountBulkActionsBar: {
        props: ['selectedIds', 'totalResults'],
        emits: ['select-all-results'],
        template: '<div><span data-test="bulk-selected-count">{{ selectedIds.length }}</span><button type="button" data-test="trigger-select-all-results" @click="$emit(\'select-all-results\')" /></div>'
      },
      UButton: {
        props: ['label', 'icon', 'title'],
        emits: ['click'],
        template: '<button type="button" v-bind="$attrs" @click="$emit(\'click\', $event)">{{ label }}<slot /></button>'
      },
      UCheckbox: {
        props: ['modelValue'],
        emits: ['update:modelValue'],
        template: '<input type="checkbox" :checked="modelValue === true" @change="$emit(\'update:modelValue\', !modelValue)" />'
      },
      UBadge: { template: '<span><slot /></span>' },
      UIcon: { template: '<i />' },
      UDropdownMenu: {
        props: ['items'],
        template: `
          <div v-bind="$attrs">
            <slot />
            <template v-for="(section, sIdx) in (items || [])" :key="sIdx">
              <button
                v-for="(item, iIdx) in (Array.isArray(section) ? section : [section])"
                :key="sIdx + '-' + iIdx"
                type="button"
                :data-test="'dropdown-item-' + item.label"
                @click="item.onSelect?.()"
              >
                {{ item.label }}
              </button>
            </template>
          </div>
        `
      },
      UAlert: true,
      UpstreamKindBadge: { props: ['kind'], template: '<span data-test="upstream-kind">{{ kind }}</span>' },
      AccountDetailSlideover: true,
      AccountActionMenu: true,
      BulkEditAccountModal: true,
      CreateAccountModal: true,
      EditAccountModal: true,
      ReAuthAccountModal: true,
      AccountTestModal: true,
      AccountBatchTestModal: true,
      AccountStatsModal: true,
      ScheduledTestsPanel: true,
      CustomUsageConfigModal: true,
      SyncFromCrsModal: true,
      ImportDataModal: true,
      TempUnschedStatusModal: true,
      ErrorPassthroughRulesModal: true,
      TLSFingerprintProfilesModal: true,
      BalanceAlertConfigModal: true,
      UpstreamOpsImportPanel: true,
      TotpStepUpDialog: true
    }
  }
})

describe('AccountsView upstream grouping (#942)', () => {
  beforeEach(() => {
    localStorage.clear()
    listAccounts.mockReset().mockResolvedValue({
      items: sampleAccounts,
      total: 40,
      page: 1,
      page_size: 20,
      pages: 2
    })
    listWithEtag.mockReset().mockResolvedValue({ notModified: true, etag: null, data: null })
    listUpstreamHosts.mockReset().mockResolvedValue({
      items: [
        { key: 'relay-a.example.com', host: 'relay-a.example.com', is_default: false, account_count: 18 },
        { key: 'relay-page3.example.com', host: 'relay-page3.example.com', is_default: false, account_count: 11 },
        { key: 'relay-b.example.com:8443', host: 'relay-b.example.com:8443', is_default: false, account_count: 6 },
        { key: '__default__', host: '', is_default: true, account_count: 5 }
      ],
      total: 40
    })
    getBatchTodayStats.mockReset().mockResolvedValue({ stats: {} })
    getUpstreamBillingProbeSettings.mockReset().mockResolvedValue({
      enabled: true,
      interval_minutes: 30,
      balance_interval_minutes: 30
    })
    getAllProxies.mockReset().mockResolvedValue([])
    getAllGroups.mockReset().mockResolvedValue([])
  })

  afterEach(() => {
    localStorage.clear()
  })

  it('toggles upstream grouping view, collapses/expands groups, selects by group, and filters by upstream_host across pages', async () => {
    const wrapper = mountView()
    await flushPromises()

    // Flat table view by default
    expect(wrapper.find('[data-test="accounts-upstream-groups"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-test="data-table"]')).toHaveLength(1)

    // Switch to upstream grouped view
    await wrapper.get('[data-test="account-upstream-group-toggle"]').trigger('click')
    await flushPromises()

    expect(localStorage.getItem('admin_accounts_group_by_upstream')).toBe('1')
    const cards = wrapper.findAll('[data-test="upstream-group-card"]')
    expect(cards).toHaveLength(3)
    expect(cards.map(card => card.attributes('data-upstream-key'))).toEqual([
      'relay-a.example.com',
      'relay-b.example.com:8443',
      '__default__'
    ])
    // Pagination scope hint is shown because total (40) > current page rows (4)
    expect(wrapper.get('[data-test="upstream-group-toolbar"]').text()).toContain(
      'admin.accounts.upstreamGrouping.pageScopeSummary'
    )

    // Group checkbox selects all accounts inside relay-a.example.com
    const groupCheckboxRoot = cards[0].get('[data-test="upstream-group-select"]')
    const nestedRoleCheckbox = groupCheckboxRoot.find('button[role="checkbox"]')
    if (nestedRoleCheckbox.exists()) {
      await nestedRoleCheckbox.trigger('click')
    } else if (groupCheckboxRoot.element.tagName === 'INPUT') {
      await groupCheckboxRoot.trigger('change')
    } else {
      await groupCheckboxRoot.trigger('click')
    }
    await flushPromises()
    expect(wrapper.get('[data-test="bulk-selected-count"]').text()).toBe('2')

    // Collapse first group hides its embedded table
    expect(cards[0].find('[data-test="data-table"]').exists()).toBe(true)
    await cards[0].get('[data-test="upstream-group-header-toggle"]').trigger('click')
    expect(cards[0].find('[data-test="data-table"]').exists()).toBe(false)

    // Clicking "Only this upstream" clears prior selection and triggers backend reload with upstream_host
    listAccounts.mockResolvedValueOnce({
      items: sampleAccounts.slice(0, 2),
      total: 2,
      page: 1,
      page_size: 20,
      pages: 1
    })
    await cards[0].get('[data-test="upstream-group-filter"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-test="bulk-selected-count"]').text()).toBe('0')
    const lastCallParams = listAccounts.mock.calls.at(-1)?.[2]
    expect(lastCallParams).toMatchObject({ upstream_host: 'relay-a.example.com' })
    expect(wrapper.get('[data-test="upstream-group-toolbar"]').text()).toContain(
      'admin.accounts.upstreamGrouping.filteredScopeSummary'
    )

    // Re-select rows inside the filtered group, then clear upstream filter -> selection clears too
    const filteredCards = wrapper.findAll('[data-test="upstream-group-card"]')
    const filteredCheckbox = filteredCards[0].get('[data-test="upstream-group-select"]')
    if (filteredCheckbox.element.tagName === 'INPUT') {
      await filteredCheckbox.trigger('change')
    } else {
      await filteredCheckbox.trigger('click')
    }
    await flushPromises()
    expect(wrapper.get('[data-test="bulk-selected-count"]').text()).toBe('2')

    // Clicking clear upstream filter removes upstream_host cleanly and clears selection
    listAccounts.mockResolvedValueOnce({
      items: sampleAccounts,
      total: 40,
      page: 1,
      page_size: 20,
      pages: 2
    })
    await wrapper.get('[data-test="upstream-group-clear-filter"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-test="bulk-selected-count"]').text()).toBe('0')
    const clearedParams = listAccounts.mock.calls.at(-1)?.[2]
    expect(clearedParams.upstream_host).toBeUndefined()
    wrapper.unmount()
  })

  it('invalidates in-flight select-all-results when toggling or clearing upstream_host filter', async () => {
    const wrapper = mountView()
    await flushPromises()

    await wrapper.get('[data-test="account-upstream-group-toggle"]').trigger('click')
    await flushPromises()

    // Start an in-flight select-all-results fetch that resolves AFTER upstream filter toggles
    let resolveSelectAll!: (value: unknown) => void
    const pendingSelectAll = new Promise((resolve) => {
      resolveSelectAll = resolve
    })
    listAccounts.mockImplementationOnce(() => pendingSelectAll)

    await wrapper.get('[data-test="trigger-select-all-results"]').trigger('click')

    // Toggle upstream filter while select-all-results is still in flight
    listAccounts.mockResolvedValueOnce({
      items: sampleAccounts.slice(0, 2),
      total: 2,
      page: 1,
      page_size: 20,
      pages: 1
    })
    const cards = wrapper.findAll('[data-test="upstream-group-card"]')
    await cards[0].get('[data-test="upstream-group-filter"]').trigger('click')
    await flushPromises()

    // Resolve the stale select-all-results request -> must be ignored because clearSelection bumped requestVersion
    resolveSelectAll({
      items: sampleAccounts,
      total: 4,
      page: 1,
      page_size: 20,
      pages: 1
    })
    await flushPromises()

    expect(wrapper.get('[data-test="bulk-selected-count"]').text()).toBe('0')
    wrapper.unmount()
  })

  it('supports confirmed group-level batch disable and schedulable pause actions via adminAPI.accounts.bulkUpdate', async () => {
    const { adminAPI } = await import('@/api/admin')
    const bulkUpdateMock = vi.mocked(adminAPI.accounts.bulkUpdate)
    bulkUpdateMock.mockReset()
    confirmMock.mockReset()

    const wrapper = mountView()
    await flushPromises()
    await wrapper.get('[data-test="account-upstream-group-toggle"]').trigger('click')
    await flushPromises()

    const firstCard = wrapper.findAll('[data-test="upstream-group-card"]')[0]
    expect(firstCard.attributes('data-upstream-key')).toBe('relay-a.example.com')

    const clickGroupAction = async (label: string) => {
      const trigger = firstCard.get('[data-test="upstream-group-batch-trigger"]')
      await trigger.trigger('keydown', { key: 'Enter' })
      await flushPromises()
      const menuItem = Array.from(document.body.querySelectorAll<HTMLElement>('[role="menuitem"]'))
        .find((el) => el.textContent?.includes(label))
      expect(menuItem, `expected menu item "${label}"`).toBeTruthy()
      menuItem!.click()
      await flushPromises()
    }

    // Cancelling confirmation prevents API call
    confirmMock.mockResolvedValueOnce(false)
    await clickGroupAction('admin.accounts.upstreamGrouping.disableAll')
    expect(confirmMock).toHaveBeenCalledTimes(1)
    expect(bulkUpdateMock).not.toHaveBeenCalled()

    // Confirming disable sends bulkUpdate({ status: 'inactive' }) for all IDs in that upstream group
    confirmMock.mockResolvedValueOnce(true)
    bulkUpdateMock.mockResolvedValueOnce({
      success: 2,
      failed: 0,
      success_ids: [101, 102],
      failed_ids: [],
      results: []
    })
    await clickGroupAction('admin.accounts.upstreamGrouping.disableAll')
    expect(bulkUpdateMock).toHaveBeenCalledWith([101, 102], { status: 'inactive' })

    // Confirming pause scheduling sends bulkUpdate({ schedulable: false })
    confirmMock.mockResolvedValueOnce(true)
    bulkUpdateMock.mockResolvedValueOnce({
      success: 2,
      failed: 0,
      success_ids: [101, 102],
      failed_ids: [],
      results: []
    })
    await clickGroupAction('admin.accounts.upstreamGrouping.disableSchedulableAll')
    expect(bulkUpdateMock).toHaveBeenCalledWith([101, 102], { schedulable: false })
    wrapper.unmount()
    document.body.innerHTML = ''
  })

  it('loads cross-page upstream hosts on toggle and jumps directly to an off-page upstream (#1367)', async () => {
    const wrapper = mountView()
    await flushPromises()

    // No upstream-hosts call while grouped view is off
    expect(listUpstreamHosts).not.toHaveBeenCalled()

    // Toggle upstream grouping on -> fetches cross-page upstream host catalog
    await wrapper.get('[data-test="account-upstream-group-toggle"]').trigger('click')
    await flushPromises()

    expect(listUpstreamHosts).toHaveBeenCalledTimes(1)
    const locator = wrapper.findComponent({ name: 'Select' })
    expect(locator.exists()).toBe(true)
    expect(locator.props('searchable')).toBe(true)
    expect(locator.props('clearable')).toBe(true)
    const locatorOptions = locator.props('options') as Array<{ value: string; accountCount: number }>
    expect(locatorOptions.map((opt) => opt.value)).toEqual([
      'relay-a.example.com',
      'relay-page3.example.com',
      'relay-b.example.com:8443',
      '__default__'
    ])

    // Collapse relay-page3 beforehand to verify quick-locate expands it automatically
    const page3Account = {
      id: 301,
      name: 'relay-page3-claude',
      platform: 'anthropic',
      type: 'apikey',
      status: 'active',
      schedulable: true,
      credentials: { base_url: 'https://relay-page3.example.com/v1' },
      extra: {},
      created_at: '2026-12-01T00:00:00Z',
      updated_at: '2026-12-01T00:00:00Z'
    }
    listAccounts.mockResolvedValueOnce({
      items: [page3Account],
      total: 11,
      page: 1,
      page_size: 20,
      pages: 1
    })

    locator.vm.$emit('update:modelValue', 'relay-page3.example.com')
    await flushPromises()

    const lastCallParams = listAccounts.mock.calls.at(-1)?.[2]
    expect(lastCallParams).toMatchObject({ upstream_host: 'relay-page3.example.com' })
    // Selecting an upstream host must not redundantly re-query /upstream-hosts
    expect(listUpstreamHosts).toHaveBeenCalledTimes(1)

    const filteredCards = wrapper.findAll('[data-test="upstream-group-card"]')
    expect(filteredCards).toHaveLength(1)
    expect(filteredCards[0].attributes('data-upstream-key')).toBe('relay-page3.example.com')
    expect(filteredCards[0].find('[data-test="data-table"]').exists()).toBe(true)

    // Even when an active upstream filter yields 0 rows, toolbar + locator remain visible so admin is never stranded
    listAccounts.mockResolvedValueOnce({
      items: [],
      total: 0,
      page: 1,
      page_size: 20,
      pages: 0
    })
    locator.vm.$emit('update:modelValue', 'relay-b.example.com:8443')
    await flushPromises()

    expect(wrapper.find('[data-test="upstream-group-toolbar"]').exists()).toBe(true)
    expect(wrapper.find('[data-test="upstream-group-clear-filter"]').exists()).toBe(true)
    expect(wrapper.findAll('[data-test="upstream-group-card"]')).toHaveLength(0)

    // Clearing via locator null emission clears upstream_host and restores full list
    listAccounts.mockResolvedValueOnce({
      items: sampleAccounts,
      total: 40,
      page: 1,
      page_size: 20,
      pages: 2
    })
    wrapper.findComponent({ name: 'Select' }).vm.$emit('update:modelValue', null)
    await flushPromises()

    const restoredParams = listAccounts.mock.calls.at(-1)?.[2]
    expect(restoredParams.upstream_host).toBeUndefined()
    expect(wrapper.findAll('[data-test="upstream-group-card"]')).toHaveLength(3)
    wrapper.unmount()
  })

  it('falls back gracefully to current-page upstream groups when upstream-hosts API fails (#1367)', async () => {
    const consoleErrorSpy = vi.spyOn(console, 'error').mockImplementation(() => {})
    listUpstreamHosts.mockRejectedValueOnce(new Error('network error'))

    const wrapper = mountView()
    await flushPromises()

    await wrapper.get('[data-test="account-upstream-group-toggle"]').trigger('click')
    await flushPromises()

    const locator = wrapper.findComponent({ name: 'Select' })
    expect(locator.exists()).toBe(true)
    const fallbackOptions = locator.props('options') as Array<{ value: string; accountCount: number }>
    expect(fallbackOptions.map((opt) => [opt.value, opt.accountCount])).toEqual([
      ['relay-a.example.com', 2],
      ['relay-b.example.com:8443', 1],
      ['__default__', 1]
    ])

    consoleErrorSpy.mockRestore()
    wrapper.unmount()
  })
})
