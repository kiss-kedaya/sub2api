import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'

import type { AdminGroup } from '@/types'
import GroupsView from '../GroupsView.vue'

const {
  listGroups,
  getAllGroups,
  getModelAllowlistCandidates,
  getUsageSummary,
  getCapacitySummary,
  getLiveCapability,
  listAccounts,
  showError,
  showSuccess,
  isCurrentStep,
  nextStep,
  authState,
} = vi.hoisted(() => ({
  listGroups: vi.fn(),
  getAllGroups: vi.fn(),
  getModelAllowlistCandidates: vi.fn(),
  getUsageSummary: vi.fn(),
  getCapacitySummary: vi.fn(),
  getLiveCapability: vi.fn(),
  listAccounts: vi.fn(),
  showError: vi.fn(),
  showSuccess: vi.fn(),
  isCurrentStep: vi.fn(),
  nextStep: vi.fn(),
  authState: { isSimpleMode: false },
}))

const messages: Record<string, string> = {
  'admin.groups.columnSettings': 'Column Settings',
  'admin.groups.displayColumns': 'Display',
  'admin.groups.columns.name': 'Name',
  'admin.groups.columns.id': 'ID',
  'admin.groups.columns.platform': 'Platform',
  'admin.groups.columns.billingType': 'Billing Type',
  'admin.groups.columns.rateMultiplier': 'Rate Multiplier',
  'admin.groups.columns.type': 'Type',
  'admin.groups.columns.accounts': 'Accounts',
  'admin.groups.columns.capacity': 'Capacity',
  'admin.groups.columns.usage': 'Usage',
  'admin.groups.columns.status': 'Status',
  'admin.groups.columns.actions': 'Actions',
  'admin.groups.usageToday': 'Today',
  'admin.groups.usageYesterday': 'Yesterday',
  'admin.groups.usageTotal': 'Total',
  'admin.groups.usageUnavailable': 'Unknown',
  'admin.groups.usageStale': 'Stale',
  'common.refresh': 'Refresh',
}

vi.mock('@/api/admin', () => ({
  adminAPI: {
    groups: {
      list: listGroups,
      getAll: getAllGroups,
      getModelAllowlistCandidates,
      getUsageSummary,
      getCapacitySummary,
      getLiveCapability,
      create: vi.fn(),
      update: vi.fn(),
      delete: vi.fn(),
      updateSortOrder: vi.fn(),
    },
    accounts: {
      list: listAccounts,
    },
  },
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError,
    showSuccess,
  }),
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => authState,
}))

vi.mock('@/stores/onboarding', () => ({
  useOnboardingStore: () => ({
    isCurrentStep,
    nextStep,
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

const createGroup = (overrides: Partial<AdminGroup> = {}): AdminGroup => ({
  id: 1,
  name: 'Core Anthropic',
  description: null,
  platform: 'anthropic',
  rate_multiplier: 1,
  rpm_limit: 0,
  is_exclusive: false,
  status: 'active',
  subscription_type: 'standard',
  daily_limit_usd: null,
  weekly_limit_usd: null,
  monthly_limit_usd: null,
  allow_image_generation: false,
  image_rate_independent: false,
  image_rate_multiplier: 1,
  image_price_1k: null,
  image_price_2k: null,
  image_price_4k: null,
  claude_code_only: false,
  fallback_group_id: null,
  fallback_group_id_on_invalid_request: null,
  allow_messages_dispatch: false,
  default_mapped_model: '',
  messages_dispatch_model_config: undefined,
  require_oauth_only: false,
  require_privacy_set: false,
  created_at: '2026-07-01T00:00:00Z',
  updated_at: '2026-07-01T00:00:00Z',
  model_routing: null,
  model_routing_enabled: false,
  mcp_xml_inject: true,
  supported_model_scopes: [],
  account_count: 3,
  active_account_count: 2,
  rate_limited_account_count: 1,
  model_allowlist: undefined,
  sort_order: 10,
  ...overrides,
})

const AppLayoutStub = {
  template: '<div><slot /></div>',
}

const TablePageLayoutStub = {
  template: `
    <div>
      <slot name="filters" />
      <slot name="table" />
      <slot name="pagination" />
    </div>
  `,
}

const DataTableStub = {
  props: ['columns', 'data'],
  emits: ['sort'],
  template: `
    <div>
      <div data-test="columns">{{ columns.map((col) => col.key).join(',') }}</div>
      <div data-test="rows">{{ data.map((row) => row.name).join(',') }}</div>
      <div v-if="data.length && columns.some(col => col.key === 'usage')" data-test="usage-cell">
        <slot name="cell-usage" :row="data[0]" />
      </div>
      <div v-if="data.length && columns.some(col => col.key === 'billing_type')" data-test="billing-cell">
        <slot name="cell-billing_type" :row="data[0]" />
      </div>
    </div>
  `,
}

const SelectStub = {
  props: ['modelValue', 'options', 'placeholder'],
  emits: ['update:modelValue', 'change'],
  template: `
    <select
      :value="modelValue"
      @change="$emit('update:modelValue', $event.target.value); $emit('change')"
    >
      <option v-for="option in options" :key="String(option.value)" :value="option.value">
        {{ option.label }}
      </option>
    </select>
  `,
}

const BaseDialogStub = {
  props: ['show'],
  template: '<div v-if="show"><slot /><slot name="footer" /></div>',
}

const IconStub = {
  props: ['name'],
  template: '<span data-test="icon">{{ name }}</span>',
}

const mountView = async () => {
  const wrapper = mount(GroupsView, {
    global: {
      stubs: {
        AppLayout: AppLayoutStub,
        TablePageLayout: TablePageLayoutStub,
        DataTable: DataTableStub,
        Pagination: {
          props: ['page'],
          emits: ['update:page'],
          template: `<button data-test="next-page" @click="$emit('update:page', page + 1)">Next</button>`,
        },
        BaseDialog: BaseDialogStub,
        ConfirmDialog: true,
        EmptyState: true,
        Select: SelectStub,
        PlatformIcon: true,
        Icon: IconStub,
        GroupCapacityBadge: true,
        GroupRateMultipliersModal: true,
        GroupRPMOverridesModal: true,
        VueDraggable: { template: '<div><slot /></div>' },
      },
    },
  })
  await flushPromises()
  return wrapper
}

const columnKeys = (wrapper: ReturnType<typeof mount>) =>
  wrapper.get('[data-test="columns"]').text().split(',').filter(Boolean)

// Unmount after each test so teleported menus from earlier tests do not stay in <body>
// (ids restart per app, so a stale menu could answer getElementById).
enableAutoUnmount(afterEach)

// The "Display" (显示列) control is a Nuxt UI dropdown menu: its content teleports to <body>,
// so the checkbox items are looked up through the trigger's aria-controls id.
const displayTrigger = (wrapper: ReturnType<typeof mount>) => wrapper.get('[data-testid="groups-display-columns"]')

const openColumnSettings = async (wrapper: ReturnType<typeof mount>) => {
  const trigger = displayTrigger(wrapper)
  expect(trigger.text()).toContain('Display')
  await trigger.trigger('click')
  await flushPromises()
}

const clickColumnToggle = async (wrapper: ReturnType<typeof mount>, label: string) => {
  const menuId = displayTrigger(wrapper).attributes('aria-controls')
  expect(menuId, 'display columns menu is open').toBeTruthy()
  const menu = document.getElementById(menuId!)
  const item = Array.from(menu?.querySelectorAll<HTMLElement>('[role="menuitemcheckbox"]') ?? [])
    .find((el) => el.querySelector('[data-slot="itemLabel"]')?.textContent?.trim() === label)
  expect(item, `column toggle ${label}`).toBeTruthy()
  item!.click()
  await flushPromises()
}

const usageCell = (wrapper: ReturnType<typeof mount>) => wrapper.get('[data-test="usage-cell"]')
const billingCell = (wrapper: ReturnType<typeof mount>) => wrapper.get('[data-test="billing-cell"]')
const refresh = async (wrapper: ReturnType<typeof mount>) => {
  await wrapper.get('button[aria-label="Refresh"]').trigger('click')
  await flushPromises()
}

const usageRow = (today_cost: number, yesterday_cost: number, total_cost: number) => ({
  group_id: 1, today_cost, yesterday_cost, total_cost,
})

const deferredUsage = () => {
  let resolve!: (value: ReturnType<typeof usageRow>[]) => void
  let reject!: (reason: Error) => void
  const promise = new Promise<ReturnType<typeof usageRow>[]>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

describe('admin GroupsView column settings', () => {
  beforeEach(() => {
    localStorage.clear()

    listGroups.mockReset()
    getAllGroups.mockReset()
    getModelAllowlistCandidates.mockReset()
    getUsageSummary.mockReset()
    getCapacitySummary.mockReset()
    getLiveCapability.mockReset()
    listAccounts.mockReset()
    showError.mockReset()
    showSuccess.mockReset()
    isCurrentStep.mockReset()
    nextStep.mockReset()
    authState.isSimpleMode = false

    listGroups.mockResolvedValue({
      items: [createGroup()],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    getAllGroups.mockResolvedValue([])
    getModelAllowlistCandidates.mockResolvedValue([])
    getUsageSummary.mockResolvedValue([])
    getCapacitySummary.mockResolvedValue([])
    getLiveCapability.mockResolvedValue({ supported: false })
    listAccounts.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20, pages: 0 })
    isCurrentStep.mockReturnValue(false)
  })

  it('does not call advanced group APIs or expose the exclusive filter in simple mode', async () => {
    authState.isSimpleMode = true
    const wrapper = await mountView()

    expect(getLiveCapability).not.toHaveBeenCalled()
    expect(getModelAllowlistCandidates).not.toHaveBeenCalled()
    expect(getUsageSummary).not.toHaveBeenCalled()
    expect(getCapacitySummary).not.toHaveBeenCalled()
    expect(listGroups).toHaveBeenCalledWith(
      expect.any(Number),
      expect.any(Number),
      expect.objectContaining({ is_exclusive: undefined }),
      expect.anything(),
    )
    expect(wrapper.find('select').text()).not.toContain('admin.groups.allGroups')
  })

  afterEach(() => {
    localStorage.clear()
  })

  it('hides the id, capacity and type columns by default while keeping other group columns visible', async () => {
    const wrapper = await mountView()

    expect(columnKeys(wrapper)).toEqual([
      'name',
      'platform',
      'billing_type',
      'rate_multiplier',
      'account_count',
      'usage',
      'status',
      'actions',
    ])
    expect(localStorage.getItem('group-hidden-columns')).toBe(JSON.stringify(['id', 'capacity', 'is_exclusive']))
    expect(localStorage.getItem('group-column-settings-version')).toBe('2')
  })

  it('applies saved hidden columns on mount and ignores unknown keys', async () => {
    localStorage.setItem(
      'group-hidden-columns',
      JSON.stringify(['usage', 'capacity', 'removed_column', 'name', 'actions']),
    )
    localStorage.setItem('group-column-settings-version', '2')

    const wrapper = await mountView()

    expect(columnKeys(wrapper)).toEqual([
      'name',
      'id',
      'platform',
      'billing_type',
      'rate_multiplier',
      'is_exclusive',
      'account_count',
      'status',
      'actions',
    ])
  })

  it('auto-hides id for existing saved column prefs after version bump', async () => {
    localStorage.setItem('group-hidden-columns', JSON.stringify(['usage']))
    // No version key → treated as version 1, migrate to 2 and hide id.

    const wrapper = await mountView()

    expect(columnKeys(wrapper)).toEqual([
      'name',
      'platform',
      'billing_type',
      'rate_multiplier',
      'is_exclusive',
      'account_count',
      'capacity',
      'status',
      'actions',
    ])
    expect(JSON.parse(localStorage.getItem('group-hidden-columns')!)).toEqual(
      expect.arrayContaining(['usage', 'id']),
    )
    expect(localStorage.getItem('group-column-settings-version')).toBe('2')
  })

  it('keeps a saved layout exactly as saved: new default-hidden columns apply to fresh layouts only', async () => {
    localStorage.setItem('group-hidden-columns', JSON.stringify(['id']))
    localStorage.setItem('group-column-settings-version', '2')

    const wrapper = await mountView()

    expect(columnKeys(wrapper)).toContain('capacity')
    expect(columnKeys(wrapper)).toContain('is_exclusive')
    expect(localStorage.getItem('group-hidden-columns')).toBe(JSON.stringify(['id']))
    expect(localStorage.getItem('group-column-settings-version')).toBe('2')
  })

  it('toggles a column and persists hidden column keys', async () => {
    const wrapper = await mountView()

    await openColumnSettings(wrapper)
    await clickColumnToggle(wrapper, 'Usage')

    expect(columnKeys(wrapper)).toEqual([
      'name',
      'platform',
      'billing_type',
      'rate_multiplier',
      'account_count',
      'status',
      'actions',
    ])
    expect(JSON.parse(localStorage.getItem('group-hidden-columns')!)).toEqual(
      expect.arrayContaining(['id', 'capacity', 'is_exclusive', 'usage']),
    )
  })

  it('can show the id column from column settings', async () => {
    const wrapper = await mountView()

    await openColumnSettings(wrapper)
    await clickColumnToggle(wrapper, 'ID')

    expect(columnKeys(wrapper)).toEqual([
      'name',
      'id',
      'platform',
      'billing_type',
      'rate_multiplier',
      'account_count',
      'usage',
      'status',
      'actions',
    ])
    expect(localStorage.getItem('group-hidden-columns')).toBe(JSON.stringify(['capacity', 'is_exclusive']))
  })

  it('skips usage and capacity fetches until consuming columns are shown', async () => {
    localStorage.setItem(
      'group-hidden-columns',
      JSON.stringify(['billing_type', 'usage', 'capacity']),
    )

    const wrapper = await mountView()

    expect(getUsageSummary).not.toHaveBeenCalled()
    expect(getCapacitySummary).not.toHaveBeenCalled()

    await openColumnSettings(wrapper)
    await clickColumnToggle(wrapper, 'Usage')
    expect(getUsageSummary).toHaveBeenCalledTimes(1)
    expect(getCapacitySummary).not.toHaveBeenCalled()

    await clickColumnToggle(wrapper, 'Capacity')
    expect(getUsageSummary).toHaveBeenCalledTimes(1)
    expect(getCapacitySummary).toHaveBeenCalledTimes(1)
  })

  it('renders yesterday usage between today and total', async () => {
    getUsageSummary.mockResolvedValue([
      { group_id: 1, today_cost: 1.25, yesterday_cost: 2.5, total_cost: 9.75 },
    ])

    const wrapper = await mountView()
    const text = wrapper.get('[data-test="usage-cell"]').text()

    expect(text).toContain('Today$1.25')
    expect(text).toContain('Yesterday$2.50')
    expect(text).toContain('Total$9.75')
    expect(text.indexOf('Today')).toBeLessThan(text.indexOf('Yesterday'))
    expect(text.indexOf('Yesterday')).toBeLessThan(text.indexOf('Total'))
  })

  it('shows unknown on first failure and genuine zero after a successful refresh', async () => {
    listGroups.mockResolvedValue({
      items: [createGroup({ subscription_type: 'subscription', daily_limit_usd: 10 })],
      total: 1, page: 1, page_size: 20, pages: 1,
    })
    getUsageSummary.mockRejectedValueOnce(new Error('summary failed'))
      .mockResolvedValueOnce([usageRow(0, 0, 0)])

    const wrapper = await mountView()
    expect(usageCell(wrapper).text()).toBe('Unknown')
    expect(billingCell(wrapper).text()).toContain('Unknown')
    expect(billingCell(wrapper).text()).not.toContain('$0.00')

    await refresh(wrapper)
    expect(getUsageSummary).toHaveBeenCalledTimes(2)
    expect(usageCell(wrapper).text()).toBe('Today$0.00Yesterday$0.00Total$0.00')
    expect(billingCell(wrapper).text()).toContain('$0.00')
    expect(billingCell(wrapper).text()).not.toContain('Unknown')
  })

  it('preserves the last amounts and labels them stale after refresh fails', async () => {
    listGroups.mockResolvedValue({
      items: [createGroup({ subscription_type: 'subscription', daily_limit_usd: 10 })],
      total: 1, page: 1, page_size: 20, pages: 1,
    })
    const pending = deferredUsage()
    getUsageSummary.mockResolvedValueOnce([usageRow(1.25, 2.5, 9.75)])
      .mockReturnValueOnce(pending.promise)
      .mockResolvedValueOnce([usageRow(1.5, 2.5, 10)])

    const wrapper = await mountView()
    await refresh(wrapper)
    expect(usageCell(wrapper).text()).toContain('Today$1.25')
    expect(usageCell(wrapper).text()).not.toContain('Stale')

    pending.reject(new Error('refresh failed'))
    await flushPromises()
    expect(usageCell(wrapper).text()).toContain('Stale')
    expect(usageCell(wrapper).text()).toContain('Today$1.25Yesterday$2.50Total$9.75')
    expect(billingCell(wrapper).text()).toContain('Stale')
    expect(billingCell(wrapper).text()).toContain('$9.75')

    await refresh(wrapper)
    expect(usageCell(wrapper).text()).toContain('Today$1.50')
    expect(usageCell(wrapper).text()).not.toContain('Stale')
    expect(billingCell(wrapper).text()).not.toContain('Stale')
  })

  it('does not turn a missing group row in a successful summary into zero', async () => {
    const wrapper = await mountView()
    expect(usageCell(wrapper).text()).toBe('Unknown')
  })

  it('does not refetch for pagination or usage column changes during and after a request', async () => {
    listGroups.mockImplementation((page = 1) => Promise.resolve({
      items: [createGroup()],
      total: 60,
      page,
      page_size: 20,
      pages: 3,
    }))
    const pending = deferredUsage()
    getUsageSummary.mockReturnValueOnce(pending.promise)
    const wrapper = await mountView()
    expect(getUsageSummary).toHaveBeenCalledTimes(1)

    await wrapper.get('[data-test="next-page"]').trigger('click')
    await openColumnSettings(wrapper)
    await clickColumnToggle(wrapper, 'Billing Type')
    await clickColumnToggle(wrapper, 'Billing Type')
    expect(listGroups).toHaveBeenCalledTimes(2)
    expect(listGroups.mock.calls[1][0]).toBe(2)
    expect(getUsageSummary).toHaveBeenCalledTimes(1)

    pending.resolve([usageRow(1.25, 2.5, 9.75)])
    await flushPromises()
    await clickColumnToggle(wrapper, 'Usage')
    await clickColumnToggle(wrapper, 'Usage')
    await wrapper.get('[data-test="next-page"]').trigger('click')
    await flushPromises()
    expect(listGroups).toHaveBeenCalledTimes(3)
    expect(getUsageSummary).toHaveBeenCalledTimes(1)
    expect(usageCell(wrapper).text()).toContain('Today$1.25')
  })

  it('ignores a superseded success after the latest request failed', async () => {
    const old = deferredUsage()
    getUsageSummary.mockReturnValueOnce(old.promise)
      .mockRejectedValueOnce(new Error('latest request failed'))
    const wrapper = await mountView()

    await refresh(wrapper)
    const oldSignal = getUsageSummary.mock.calls[0][0]?.signal as AbortSignal | undefined
    old.resolve([usageRow(9, 9, 99)])
    await flushPromises()
    expect(usageCell(wrapper).text()).toBe('Unknown')
    expect(oldSignal?.aborted).toBe(true)
  })

  it('ignores a superseded failure after the latest request succeeded', async () => {
    const old = deferredUsage()
    getUsageSummary.mockReturnValueOnce(old.promise).mockResolvedValueOnce([usageRow(0, 1, 2)])
    const wrapper = await mountView()

    await refresh(wrapper)
    old.reject(new Error('superseded request failed'))
    await flushPromises()
    expect(usageCell(wrapper).text()).toBe('Today$0.00Yesterday$1.00Total$2.00')
  })
})
