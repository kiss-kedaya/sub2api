import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'

import type { AdminUser } from '@/types'
import UsersView from '../UsersView.vue'

const {
  listUsers,
  deleteUser,
  showError,
  showSuccess,
  getAllGroups,
  getBatchUsersUsage,
  listEnabledDefinitions,
  getBatchUserAttributes,
  getPlatformQuotas,
  routerPush
} = vi.hoisted(() => ({
  listUsers: vi.fn(),
  deleteUser: vi.fn(),
  showError: vi.fn(),
  showSuccess: vi.fn(),
  getAllGroups: vi.fn(),
  getBatchUsersUsage: vi.fn(),
  listEnabledDefinitions: vi.fn(),
  getBatchUserAttributes: vi.fn(),
  getPlatformQuotas: vi.fn(),
  routerPush: vi.fn()
}))

vi.mock('vue-router', () => ({
  useRouter: () => ({
    push: routerPush
  }),
  useRoute: () => ({
    query: {},
    path: '/admin/users'
  })
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    users: {
      list: listUsers,
      toggleStatus: vi.fn(),
      delete: deleteUser,
      getPlatformQuotas
    },
    groups: {
      getAll: getAllGroups
    },
    subscriptions: {
      listByUser: vi.fn().mockResolvedValue([])
    },
    dashboard: {
      getBatchUsersUsage
    },
    userAttributes: {
      listEnabledDefinitions,
      getBatchUserAttributes
    }
  }
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError,
    showSuccess
  })
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: { count?: number }) =>
        params?.count === undefined ? key : `${key}:${params.count}`
    })
  }
})

const createAdminUser = (overrides: Partial<AdminUser> = {}): AdminUser => ({
  id: 42,
  username: 'scoped-user',
  email: 'scoped@example.com',
  role: 'user',
  balance: 0,
  concurrency: 1,
  status: 'active',
  allowed_groups: [],
  balance_notify_enabled: false,
  balance_notify_threshold: null,
  balance_notify_extra_emails: [],
  created_at: '2026-04-17T00:00:00Z',
  updated_at: '2026-04-17T00:00:00Z',
  notes: '',
  last_active_at: '2026-04-16T02:00:00Z',
  last_used_at: '2026-04-17T02:00:00Z',
  current_concurrency: 0,
  ...overrides
})

const DataTableStub = {
  props: ['columns', 'data', 'selectedKeys'],
  emits: ['sort', 'update:selectedKeys'],
  template: `
    <div>
      <div data-test="columns">{{ columns.map(col => col.key).join(',') }}</div>
      <div data-test="row-order">{{ data.map(row => row.email).join(',') }}</div>
      <div data-test="selected-keys">{{ (selectedKeys || []).join(',') }}</div>
      <button data-test="sort-last-used" @click="$emit('sort', 'last_used_at', 'desc')">sort</button>
      <button
        v-for="row in data"
        :key="'select-' + row.id"
        :data-test="'select-' + row.id"
        @click="$emit('update:selectedKeys', Array.from(new Set([...(selectedKeys || []), row.id])))"
      >
        select
      </button>
      <template v-for="col in columns" :key="col.key">
        <slot :name="'header-' + col.key" :column="col" />
      </template>
      <div v-for="row in data" :key="row.id">
        <slot name="cell-username" :value="row.username" :row="row" />
        <slot name="cell-balance" :value="row.balance" :row="row" />
        <slot name="cell-last_used_at" :value="row.last_used_at" :row="row" />
        <slot name="cell-total_spent" :row="row" />
      </div>
    </div>
  `
}

const PaginationStub = {
  emits: ['update:page'],
  template: '<button data-test="next-page" @click="$emit(\'update:page\', 2)">next</button>'
}

const BulkEditUserModalStub = {
  props: ['show', 'selectedIds'],
  emits: ['close', 'success'],
  template: `
    <div v-if="show" data-test="bulk-modal">
      <span data-test="bulk-modal-ids">{{ selectedIds.join(',') }}</span>
      <button data-test="bulk-success" @click="$emit('success', selectedIds.length)">success</button>
    </div>
  `
}

const mountBulkDeleteView = () => mount(UsersView, {
  global: {
    stubs: {
      AppLayout: { template: '<div><slot /></div>' },
      TablePageLayout: {
        template: '<div><slot name="filters" /><slot name="table" /><slot name="pagination" /></div>'
      },
      DataTable: DataTableStub,
      Pagination: PaginationStub,
      ConfirmDialog: {
        props: ['show', 'message'],
        emits: ['confirm', 'cancel'],
        template: `<div v-if="show" data-test="delete-dialog">
          <span>{{ message }}</span>
          <button data-test="confirm-delete" @click="$emit('confirm')">confirm</button>
          <button data-test="cancel-delete" @click="$emit('cancel')">cancel</button>
        </div>`
      },
      EmptyState: true,
      GroupBadge: true,
      Select: true,
      UserAttributesConfigModal: true,
      UserConcurrencyCell: true,
      UserCreateModal: true,
      UserEditModal: true,
      BulkEditUserModal: true,
      UserPlatformQuotaModal: true,
      UserApiKeysModal: true,
      UserAllowedGroupsModal: true,
      UserBalanceModal: true,
      UserBalanceHistoryModal: true,
      GroupReplaceModal: true,
      Icon: true,
      Teleport: true
    }
  }
})

describe('admin UsersView', () => {
  beforeEach(() => {
    vi.useRealTimers()
    localStorage.clear()

    listUsers.mockReset()
    deleteUser.mockReset()
    showError.mockReset()
    routerPush.mockReset()
    showSuccess.mockReset()
    getAllGroups.mockReset()
    getBatchUsersUsage.mockReset()
    listEnabledDefinitions.mockReset()
    getBatchUserAttributes.mockReset()
    getPlatformQuotas.mockReset()

    listUsers.mockResolvedValue({
      items: [createAdminUser()],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1
    })
    getAllGroups.mockResolvedValue([])
    getBatchUsersUsage.mockResolvedValue({ stats: {} })
    listEnabledDefinitions.mockResolvedValue([])
    getBatchUserAttributes.mockResolvedValue({ values: {} })
    getPlatformQuotas.mockResolvedValue({ platform_quotas: [] })
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('cancels bulk deletion without deleting or clearing selected users', async () => {
    const wrapper = mountBulkDeleteView()
    await flushPromises()

    expect(wrapper.find('[data-test="bulk-delete-users"]').exists()).toBe(false)
    await wrapper.get('[data-test="select-42"]').trigger('click')
    await wrapper.get('[data-test="bulk-delete-users"]').trigger('click')
    expect(wrapper.get('[data-test="delete-dialog"]').text()).toContain('admin.users.bulkDelete.confirm:1')
    expect(deleteUser).not.toHaveBeenCalled()

    await wrapper.get('[data-test="cancel-delete"]').trigger('click')
    expect(wrapper.find('[data-test="delete-dialog"]').exists()).toBe(false)
    expect(deleteUser).not.toHaveBeenCalled()
    expect(wrapper.get('[data-test="selected-keys"]').text()).toBe('42')
    wrapper.unmount()
  })

  it.each([
    { failedIds: [], remaining: '', deleted: 2 },
    { failedIds: [43], remaining: '43', deleted: 1 },
    { failedIds: [42, 43], remaining: '42,43', deleted: 0 }
  ])('deletes across pages and retains failures: $remaining', async ({ failedIds, remaining, deleted }) => {
    listUsers.mockImplementation(async (page: number) => ({
      items: [createAdminUser({ id: page === 2 ? 43 : 42 })],
      total: 2, page, page_size: 20, pages: 2
    }))
    deleteUser.mockImplementation(async (id: number) => {
      if (failedIds.includes(id)) throw new Error('Cannot delete user')
    })
    const wrapper = mountBulkDeleteView()
    await flushPromises()
    await wrapper.get('[data-test="select-42"]').trigger('click')
    await wrapper.get('[data-test="next-page"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="select-43"]').trigger('click')
    await wrapper.get('[data-test="bulk-delete-users"]').trigger('click')
    expect(deleteUser).not.toHaveBeenCalled()

    await wrapper.get('[data-test="confirm-delete"]').trigger('click')
    await flushPromises()

    expect(deleteUser.mock.calls).toEqual([[42], [43]])
    expect(wrapper.get('[data-test="selected-keys"]').text()).toBe(remaining)
    expect(wrapper.find('[data-test="delete-dialog"]').exists()).toBe(false)
    if (deleted) {
      expect(showSuccess).toHaveBeenCalledWith(`admin.users.bulkDelete.success:${deleted}`)
      expect(listUsers.mock.lastCall?.[0]).toBe(1)
    } else {
      expect(showSuccess).not.toHaveBeenCalled()
    }
    if (failedIds.length) expect(showError).toHaveBeenCalledWith(`admin.users.bulkDelete.failed:${failedIds.length}`)
    else expect(showError).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('deletes the confirmed selection while preserving users selected during deletion', async () => {
    listUsers.mockResolvedValue({
      items: [createAdminUser({ id: 42 }), createAdminUser({ id: 43 })],
      total: 2, page: 1, page_size: 20, pages: 1
    })
    let finishDelete!: () => void
    deleteUser.mockImplementation(() => new Promise<void>(resolve => { finishDelete = resolve }))
    const wrapper = mountBulkDeleteView()
    await flushPromises()
    await wrapper.get('[data-test="select-42"]').trigger('click')
    await wrapper.get('[data-test="bulk-delete-users"]').trigger('click')
    await wrapper.get('[data-test="confirm-delete"]').trigger('click')
    expect(wrapper.get('[data-test="bulk-delete-users"]').attributes('disabled')).toBeDefined()
    await wrapper.get('[data-test="select-43"]').trigger('click')
    finishDelete()
    await flushPromises()

    expect(deleteUser.mock.calls).toEqual([[42]])
    expect(wrapper.get('[data-test="selected-keys"]').text()).toBe('43')
    wrapper.unmount()
  })

  it('shows active, used, and created activity columns in order and requests last_used_at sort', async () => {
    const wrapper = mount(UsersView, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          TablePageLayout: {
            template: '<div><slot name="filters" /><slot name="table" /><slot name="pagination" /></div>'
          },
          DataTable: DataTableStub,
          Pagination: true,
          ConfirmDialog: true,
          EmptyState: true,
          GroupBadge: true,
          Select: true,
          UserAttributesConfigModal: true,
          UserConcurrencyCell: true,
          UserCreateModal: true,
          UserEditModal: true,
          BulkEditUserModal: BulkEditUserModalStub,
          UserPlatformQuotaModal: true,
          UserApiKeysModal: true,
          UserAllowedGroupsModal: true,
          UserBalanceModal: true,
          UserBalanceHistoryModal: true,
          GroupReplaceModal: true,
          Icon: true,
          Teleport: true
        }
      }
    })

    await flushPromises()

    const columns = wrapper.get('[data-test="columns"]').text()
    const visibleColumns = columns.split(',')
    expect(visibleColumns.slice(-4, -1)).toEqual(['last_active_at', 'last_used_at', 'created_at'])
    expect(visibleColumns).not.toContain('last_login_at')

    await wrapper.get('[data-test="sort-last-used"]').trigger('click')
    await flushPromises()

    expect(listUsers).toHaveBeenLastCalledWith(
      1,
      20,
      expect.objectContaining({
        sort_by: 'last_used_at',
        sort_order: 'desc'
      }),
      expect.any(Object)
    )
  })

  it('clears usage current-page sort when switching to last_used_at server sort', async () => {
    vi.useFakeTimers()
    localStorage.setItem('user-column-settings-version', '3')
    localStorage.setItem(
      'user-hidden-columns',
      JSON.stringify([
        'notes',
        'groups',
        'subscriptions',
        'concurrency',
        'usage_anthropic',
        'usage_openai',
        'usage_gemini',
        'usage_antigravity',
        'balance_platform_quota'
      ])
    )

    listUsers.mockResolvedValue({
      items: [
        createAdminUser({ id: 1, email: 'last-used-first@example.com' }),
        createAdminUser({ id: 2, email: 'usage-first@example.com' })
      ],
      total: 2,
      page: 1,
      page_size: 20,
      pages: 1
    })
    getBatchUsersUsage.mockResolvedValue({
      stats: {
        1: { user_id: 1, today_actual_cost: 1, total_actual_cost: 1, by_platform: [] },
        2: { user_id: 2, today_actual_cost: 9, total_actual_cost: 9, by_platform: [] }
      }
    })

    const wrapper = mount(UsersView, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          TablePageLayout: {
            template: '<div><slot name="filters" /><slot name="table" /><slot name="pagination" /></div>'
          },
          DataTable: DataTableStub,
          Pagination: true,
          ConfirmDialog: true,
          EmptyState: true,
          GroupBadge: true,
          Select: true,
          UserAttributesConfigModal: true,
          UserConcurrencyCell: true,
          UserCreateModal: true,
          UserEditModal: true,
          BulkEditUserModal: BulkEditUserModalStub,
          UserPlatformQuotaModal: true,
          UserApiKeysModal: true,
          UserAllowedGroupsModal: true,
          UserBalanceModal: true,
          UserBalanceHistoryModal: true,
          GroupReplaceModal: true,
          Icon: true
          // No Teleport stub: the usage sort menu (Nuxt UI dropdown) must render into document.body.
        }
      },
      attachTo: document.body
    })

    await flushPromises()
    await vi.advanceTimersByTimeAsync(50)
    await flushPromises()

    expect(wrapper.get('[data-test="row-order"]').text()).toBe('last-used-first@example.com,usage-first@example.com')

    // The sort menu is a Nuxt UI dropdown: its items teleport to document.body.
    await wrapper.get('[data-test="usage-sort-trigger-usage"]').trigger('click')
    await flushPromises()
    const todayItem = document.body.querySelector<HTMLElement>('[data-test="usage-sort-usage-today"]')
    expect(todayItem).not.toBeNull()
    todayItem!.click()
    await flushPromises()

    expect(wrapper.get('[data-test="row-order"]').text()).toBe('usage-first@example.com,last-used-first@example.com')
    expect(localStorage.getItem('admin-users-usage-sort')).toContain('"key":"usage"')

    await wrapper.get('[data-test="sort-last-used"]').trigger('click')
    await flushPromises()

    expect(localStorage.getItem('admin-users-usage-sort')).toBeNull()
    expect(wrapper.get('[data-test="row-order"]').text()).toBe('last-used-first@example.com,usage-first@example.com')
    expect(listUsers).toHaveBeenLastCalledWith(
      1,
      20,
      expect.objectContaining({
        sort_by: 'last_used_at',
        sort_order: 'desc'
      }),
      expect.any(Object)
    )
  })

  it('keeps selected user IDs across pages and clears them after a successful bulk update', async () => {
    let refreshed = false
    listUsers.mockImplementation(async (page: number) => {
      const user = page === 2
        ? createAdminUser({
            id: 43,
            email: refreshed ? 'refreshed-page-two@example.com' : 'page-two@example.com'
          })
        : createAdminUser({ id: 42, email: 'page-one@example.com' })
      return {
        items: [user],
        total: 2,
        page,
        page_size: 20,
        pages: 2
      }
    })

    const wrapper = mount(UsersView, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          TablePageLayout: {
            template: '<div><slot name="filters" /><slot name="table" /><slot name="pagination" /></div>'
          },
          DataTable: DataTableStub,
          Pagination: PaginationStub,
          ConfirmDialog: true,
          EmptyState: true,
          GroupBadge: true,
          Select: true,
          UserAttributesConfigModal: true,
          UserConcurrencyCell: true,
          UserCreateModal: true,
          UserEditModal: true,
          BulkEditUserModal: BulkEditUserModalStub,
          UserPlatformQuotaModal: true,
          UserApiKeysModal: true,
          UserAllowedGroupsModal: true,
          UserBalanceModal: true,
          UserBalanceHistoryModal: true,
          GroupReplaceModal: true,
          Icon: true,
          Teleport: true
        }
      }
    })

    await flushPromises()

    expect(wrapper.find('[data-test="bulk-edit-limits"]').exists()).toBe(false)
    await wrapper.get('[data-test="select-42"]').trigger('click')
    expect(wrapper.get('[data-test="selected-keys"]').text()).toBe('42')
    expect(wrapper.find('[data-test="bulk-edit-limits"]').exists()).toBe(true)

    await wrapper.get('[data-test="next-page"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-test="selected-keys"]').text()).toBe('42')

    await wrapper.get('[data-test="select-43"]').trigger('click')
    expect(wrapper.get('[data-test="selected-keys"]').text()).toBe('42,43')

    await wrapper.get('[data-test="bulk-edit-limits"]').trigger('click')
    expect(wrapper.get('[data-test="bulk-modal-ids"]').text()).toBe('42,43')

    const callsBeforeSuccess = listUsers.mock.calls.length
    refreshed = true
    await wrapper.get('[data-test="bulk-success"]').trigger('click')
    await flushPromises()

    expect(listUsers.mock.calls.length).toBeGreaterThan(callsBeforeSuccess)
    expect(wrapper.get('[data-test="row-order"]').text()).toBe('refreshed-page-two@example.com')
    expect(wrapper.find('[data-test="bulk-edit-limits"]').exists()).toBe(false)
    expect(wrapper.get('[data-test="selected-keys"]').text()).toBe('')
  })

  it('inlines platform quotas in the list response instead of per-row requests', async () => {
    // 显示配额列：从默认隐藏列表里去掉 balance_platform_quota
    localStorage.setItem('user-column-settings-version', '3')
    localStorage.setItem(
      'user-hidden-columns',
      JSON.stringify([
        'notes',
        'groups',
        'subscriptions',
        'usage',
        'concurrency',
        'usage_anthropic',
        'usage_openai',
        'usage_gemini',
        'usage_antigravity'
      ])
    )
    listUsers.mockResolvedValue({
      items: [
        createAdminUser({
          id: 42,
          platform_quotas: [
            {
              platform: 'anthropic',
              daily_limit_usd: 5,
              weekly_limit_usd: null,
              monthly_limit_usd: null,
              daily_usage_usd: 1,
              weekly_usage_usd: 0,
              monthly_usage_usd: 0
            }
          ]
        })
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1
    })

    const wrapper = mountBulkDeleteView()
    await flushPromises()

    expect(listUsers).toHaveBeenLastCalledWith(
      1,
      20,
      expect.objectContaining({ include_platform_quotas: true }),
      expect.any(Object)
    )
    // 列表页不再逐行打 /admin/users/:id/platform-quotas（100 行 = 100 次请求）
    expect(getPlatformQuotas).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('does not request platform quotas when the column is hidden', async () => {
    const wrapper = mountBulkDeleteView()
    await flushPromises()

    expect(listUsers).toHaveBeenLastCalledWith(
      1,
      20,
      expect.objectContaining({ include_platform_quotas: false }),
      expect.any(Object)
    )
    expect(getPlatformQuotas).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('loads the current page once and fetches attribute definitions only once', async () => {
    const wrapper = mountBulkDeleteView()
    await flushPromises()

    // 首屏只发一次列表请求（不再串行等待属性定义后重复拉取）
    expect(listUsers).toHaveBeenCalledTimes(1)
    expect(listEnabledDefinitions).toHaveBeenCalledTimes(1)

    await wrapper.get('[data-test="next-page"]').trigger('click')
    await flushPromises()

    expect(listUsers).toHaveBeenCalledTimes(2)
    // 翻页不重复拉属性定义
    expect(listEnabledDefinitions).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })

  it('lays the toolbar out for phones: full-width search, a create button that fills the row, finger-sized icon buttons', async () => {
    const wrapper = mountBulkDeleteView()
    await flushPromises()

    // A fixed 256px search box cut its own placeholder short on a 402px phone.
    const searchRoot = wrapper.get('input[placeholder="admin.users.searchUsers"]').element.closest('[data-slot="root"]')
    const searchBox = searchRoot?.parentElement ?? searchRoot
    expect(searchBox, 'the search field root').not.toBeNull()
    expect(searchBox!.classList.contains('w-full')).toBe(true)
    expect(searchBox!.classList.contains('sm:w-80')).toBe(true)
    expect(searchBox!.classList.contains('w-64')).toBe(false)

    const create = wrapper.findAll('button').find(b => b.text().includes('admin.users.createUser'))
    expect(create?.classes()).toEqual(expect.arrayContaining(['max-sm:flex-1', 'max-sm:justify-center']))

    // 32px is a mouse size; a finger needs 44px.
    const iconButtons = ['common.refresh', 'admin.users.filterSettings', 'admin.users.displayColumns', 'admin.users.attributes.configButton']
    for (const label of iconButtons) {
      expect(wrapper.get(`button[aria-label="${label}"]`).classes(), label).toEqual(expect.arrayContaining(['pointer-coarse:min-h-11', 'pointer-coarse:min-w-11']))
    }
    // These two show a text label on wide screens; on a phone they shrink to the same square as the others.
    for (const label of ['admin.users.filterSettings', 'admin.users.displayColumns']) {
      expect(wrapper.get(`button[aria-label="${label}"]`).classes(), label).toContain('max-sm:px-1.5')
    }
    wrapper.unmount()
  })

  it('navigates to admin usage by user_id when clicking username and to admin orders by search when clicking balance', async () => {
    listUsers.mockResolvedValue({
      items: [createAdminUser({ id: 77, username: 'alice', email: 'alice@example.com', balance: 18.5 })],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1
    })
    const wrapper = mountBulkDeleteView()
    await flushPromises()

    await wrapper.get('[data-testid="user-usage-link-77"]').trigger('click')
    expect(routerPush).toHaveBeenCalledWith({
      path: '/admin/usage',
      query: { user_id: '77' }
    })

    await wrapper.get('[data-testid="user-orders-link-77"]').trigger('click')
    expect(routerPush).toHaveBeenCalledWith({
      path: '/admin/orders',
      query: { search: 'alice@example.com' }
    })
    wrapper.unmount()
  })

  it('toggles hide-disabled filter, passes exclude_disabled=true, and persists preference', async () => {
    listUsers.mockResolvedValue({
      items: [createAdminUser({ id: 1, email: 'active@example.com', status: 'active' })],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1
    })
    const wrapper = mountBulkDeleteView()
    await flushPromises()

    expect(listUsers).toHaveBeenLastCalledWith(
      1,
      20,
      expect.not.objectContaining({ exclude_disabled: true }),
      expect.any(Object)
    )

    const toggle = wrapper.get('[data-testid="admin-users-hide-disabled-toggle"]')
    const switchBtn = toggle.find('button[role="switch"], input[type="checkbox"]')
    expect(switchBtn.exists()).toBe(true)
    await switchBtn.trigger('click')
    await flushPromises()

    expect(listUsers).toHaveBeenLastCalledWith(
      1,
      20,
      expect.objectContaining({ exclude_disabled: true }),
      expect.any(Object)
    )
    expect(localStorage.getItem('user-filter-values')).toContain('"hideDisabled":true')
    wrapper.unmount()
  })

  it('renders cumulative spend as its own column and requests rollup totals only for visible columns', async () => {
    vi.useFakeTimers()
    localStorage.setItem('user-column-settings-version', '5')
    localStorage.setItem(
      'user-hidden-columns',
      JSON.stringify([
        'notes',
        'groups',
        'subscriptions',
        'usage',
        'concurrency',
        'usage_anthropic',
        'usage_openai',
        'usage_gemini',
        'usage_antigravity',
        'balance_platform_quota',
        'total_recharged'
      ])
    )
    getBatchUsersUsage.mockResolvedValue({
      stats: {
        42: {
          user_id: 42,
          today_actual_cost: 0,
          total_actual_cost: 0,
          cumulative_actual_cost: 12.3456,
          by_platform: []
        }
      }
    })

    const wrapper = mountBulkDeleteView()
    await flushPromises()
    await vi.advanceTimersByTimeAsync(50)
    await flushPromises()

    expect(wrapper.get('[data-test="columns"]').text().split(',')).toContain('total_spent')
    expect(wrapper.get('[data-testid="user-total-spent-42"]').text()).toBe('$12.3456')
    expect(getBatchUsersUsage).toHaveBeenLastCalledWith(
      [42],
      expect.objectContaining({
        includePlatformBreakdown: false,
        includeCumulativeSpend: true
      })
    )
    wrapper.unmount()
  })

  it('guards attribute input blur with pending debounce timer, resets page on filter selects, and clears attribute timer on unmount', async () => {
    vi.useFakeTimers()
    localStorage.setItem('user-visible-filters', JSON.stringify(['role', 'apiKeyGroup', 'attr_10', 'attr_11']))
    localStorage.setItem('user-filter-values', JSON.stringify({ attributes: { 10: '', 11: '' } }))
    listEnabledDefinitions.mockResolvedValue([
      {
        id: 10,
        key: 'tier',
        name: 'Tier',
        type: 'select',
        options: [{ value: 'vip', label: 'VIP' }],
        enabled: true
      },
      {
        id: 11,
        key: 'wechat',
        name: 'WeChat',
        type: 'text',
        enabled: true
      }
    ])
    listUsers.mockImplementation(async (page: number) => ({
      items: [createAdminUser({ id: page === 2 ? 99 : 42 })],
      total: 40,
      page,
      page_size: 20,
      pages: 2
    }))

    const SelectStub = {
      props: ['modelValue', 'options'],
      emits: ['update:modelValue', 'change'],
      template: `<select class="select-stub" :value="modelValue ?? ''" @change="$emit('update:modelValue', $event.target.value); $emit('change', $event.target.value)">
        <option v-for="opt in options || []" :key="String(opt.value)" :value="opt.value">{{ opt.label }}</option>
      </select>`
    }

    const wrapper = mount(UsersView, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          TablePageLayout: {
            template: '<div><slot name="filters" /><slot name="table" /><slot name="pagination" /></div>'
          },
          DataTable: DataTableStub,
          Pagination: PaginationStub,
          Select: SelectStub,
          ConfirmDialog: true,
          EmptyState: true,
          GroupBadge: true,
          UserAttributesConfigModal: true,
          UserConcurrencyCell: true,
          UserCreateModal: true,
          UserEditModal: true,
          BulkEditUserModal: true,
          UserPlatformQuotaModal: true,
          UserApiKeysModal: true,
          UserAllowedGroupsModal: true,
          UserBalanceModal: true,
          UserBalanceHistoryModal: true,
          GroupReplaceModal: true,
          Icon: true,
          Teleport: true
        }
      }
    })
    await flushPromises()

    // Go to page 2
    await wrapper.get('[data-test="next-page"]').trigger('click')
    await flushPromises()
    expect(listUsers).toHaveBeenLastCalledWith(2, 20, expect.any(Object), expect.any(Object))
    const callsAfterPage2 = listUsers.mock.calls.length

    // 1. Blurring text attribute input with NO pending debounce timer must NOT reload or jump back to page 1.
    const wechatInput = wrapper.get('input[placeholder="WeChat"]')
    await wechatInput.trigger('blur')
    await flushPromises()
    expect(listUsers).toHaveBeenCalledTimes(callsAfterPage2)

    // 2. Typing in text attribute input schedules debounce, and blur flushes immediately once (page=1).
    await wechatInput.setValue('wx_alice')
    await wechatInput.trigger('blur')
    await flushPromises()
    expect(listUsers).toHaveBeenCalledTimes(callsAfterPage2 + 1)
    expect(listUsers).toHaveBeenLastCalledWith(
      1,
      20,
      expect.objectContaining({ attributes: { 11: 'wx_alice' } }),
      expect.any(Object)
    )
    // Advancing past 300ms must NOT fire a duplicate request.
    await vi.advanceTimersByTimeAsync(400)
    await flushPromises()
    expect(listUsers).toHaveBeenCalledTimes(callsAfterPage2 + 1)

    // 3. On page 2, changing select attribute filter resets page to 1.
    await wrapper.get('[data-test="next-page"]').trigger('click')
    await flushPromises()
    expect(listUsers).toHaveBeenLastCalledWith(2, 20, expect.any(Object), expect.any(Object))
    const selects = wrapper.findAll('select.select-stub')
    const tierSelect = selects[selects.length - 1]!
    await tierSelect.setValue('vip')
    await flushPromises()
    expect(listUsers).toHaveBeenLastCalledWith(
      1,
      20,
      expect.objectContaining({ attributes: { 10: 'vip', 11: 'wx_alice' } }),
      expect.any(Object)
    )

    // 4. On page 2, changing role select also resets page to 1.
    await wrapper.get('[data-test="next-page"]').trigger('click')
    await flushPromises()
    expect(listUsers).toHaveBeenLastCalledWith(2, 20, expect.any(Object), expect.any(Object))
    await selects[0]!.setValue('admin')
    await flushPromises()
    expect(listUsers).toHaveBeenLastCalledWith(
      1,
      20,
      expect.objectContaining({ role: 'admin' }),
      expect.any(Object)
    )

    // 5. Typing into text attribute input and unmounting before 300ms cancels the pending timer cleanly.
    const callsBeforeUnmount = listUsers.mock.calls.length
    await wechatInput.setValue('wx_pending_unmount')
    wrapper.unmount()
    await vi.advanceTimersByTimeAsync(500)
    await flushPromises()
    expect(listUsers).toHaveBeenCalledTimes(callsBeforeUnmount)
  })
})
