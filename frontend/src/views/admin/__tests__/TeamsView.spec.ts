import { describe, it, expect, vi, beforeEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { defineComponent, h } from 'vue'
import AdminTeamsView from '@/views/admin/TeamsView.vue'
import type {
  Team,
  TeamAdminDetail,
  TeamAdminListItem,
  TeamDissolveResult,
  TeamUsageSummary,
  TeamWalletTransferResult,
} from '@/types/teams'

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

const mockShowSuccess = vi.fn()
const mockShowError = vi.fn()

vi.mock('@/stores', () => ({
  useAppStore: () => ({
    showSuccess: mockShowSuccess,
    showError: mockShowError,
  }),
}))

const mockStepUpRun = vi.fn(async <T>(fn: () => Promise<T>) => await fn())
let stepUpCancelled = false

vi.mock('@/composables/useStepUp', () => ({
  useStepUp: () => ({
    run: <T>(fn: () => Promise<T>) => mockStepUpRun(fn),
    active: { value: false },
    close: vi.fn(),
  }),
}))

vi.mock('@/utils/stepUpErrors', async () => {
  const actual = await vi.importActual<typeof import('@/utils/stepUpErrors')>('@/utils/stepUpErrors')
  return {
    ...actual,
    isStepUpCancelled: () => stepUpCancelled,
  }
})

const mockAdminList = vi.fn()
const mockAdminGetById = vi.fn()
const mockAdminUpdate = vi.fn()
const mockAdminSetStatus = vi.fn()
const mockAdminAdjustBalance = vi.fn()
const mockAdminRemoveMember = vi.fn()
const mockAdminListUsage = vi.fn()
const mockAdminGetUsageSummary = vi.fn()
const mockAdminListLedger = vi.fn()
const mockAdminDissolve = vi.fn()

vi.mock('@/api/admin/teams', () => {
  const api = {
    list: (...args: unknown[]) => mockAdminList(...args),
    getById: (...args: unknown[]) => mockAdminGetById(...args),
    update: (...args: unknown[]) => mockAdminUpdate(...args),
    setStatus: (...args: unknown[]) => mockAdminSetStatus(...args),
    adjustBalance: (...args: unknown[]) => mockAdminAdjustBalance(...args),
    removeMember: (...args: unknown[]) => mockAdminRemoveMember(...args),
    listUsage: (...args: unknown[]) => mockAdminListUsage(...args),
    getUsageSummary: (...args: unknown[]) => mockAdminGetUsageSummary(...args),
    listLedger: (...args: unknown[]) => mockAdminListLedger(...args),
    dissolve: (...args: unknown[]) => mockAdminDissolve(...args),
  }
  return {
    adminTeamsAPI: api,
    default: api,
  }
})

const PassThroughSlotStub = defineComponent({
  setup(_, { slots }) {
    return () => h('div', slots.default?.())
  },
})

const TablePageLayoutStub = defineComponent({
  setup(_, { slots }) {
    return () =>
      h('div', { class: 'table-page-layout-stub' }, [
        slots.actions?.(),
        slots.filters?.(),
        slots.table?.(),
        slots.pagination?.(),
      ])
  },
})

const PageToolbarStub = defineComponent({
  setup(_, { slots }) {
    return () =>
      h('div', { class: 'page-toolbar-stub' }, [
        slots.left?.(),
        slots.right?.(),
      ])
  },
})

const AdminPageHeaderStub = defineComponent({
  props: {
    title: { type: String, default: '' },
    description: { type: String, default: '' },
  },
  setup(props, { slots }) {
    return () =>
      h('header', [
        h('h1', props.title),
        slots.meta?.(),
        slots.actions?.(),
      ])
  },
})

const DataTableStub = defineComponent({
  props: {
    columns: { type: Array, default: () => [] },
    data: { type: Array, default: () => [] },
    loading: { type: Boolean, default: false },
  },
  setup(props, { slots }) {
    return () =>
      h('div', { class: 'data-table-stub' }, [
        ...(props.data as Array<Record<string, unknown>>).map((row, idx) =>
          h(
            'div',
            { key: idx, class: 'data-table-row' },
            (props.columns as Array<{ key: string }>).map((col) =>
              slots[`cell-${col.key}`]
                ? slots[`cell-${col.key}`]!({ row, value: row[col.key] })
                : h('span', String(row[col.key] ?? '')),
            ),
          ),
        ),
        (props.data as unknown[]).length === 0 ? slots.empty?.() : null,
      ])
  },
})

const BaseDialogStub = defineComponent({
  props: {
    show: { type: Boolean, default: false },
    title: { type: String, default: '' },
  },
  emits: ['close'],
  setup(props, { slots }) {
    return () =>
      props.show
        ? h('div', { class: 'dialog-stub', 'data-title': props.title }, [
            slots.default?.(),
            slots.footer?.(),
          ])
        : null
  },
})

const ConfirmDialogStub = defineComponent({
  props: {
    show: { type: Boolean, default: false },
    title: { type: String, default: '' },
    message: { type: String, default: '' },
  },
  emits: ['confirm', 'cancel'],
  setup(props, { emit }) {
    return () =>
      props.show
        ? h('div', { class: 'confirm-dialog-stub', 'data-title': props.title }, [
            h('p', props.message),
            h(
              'button',
              { type: 'button', class: 'confirm-btn', onClick: () => emit('confirm') },
              'confirm',
            ),
          ])
        : null
  },
})

const ConsoleTabsStub = defineComponent({
  props: {
    modelValue: { type: String, default: '' },
    items: { type: Array, default: () => [] },
  },
  emits: ['update:modelValue'],
  setup(props, { emit }) {
    return () =>
      h(
        'div',
        { class: 'console-tabs-stub' },
        (props.items as Array<{ key: string; label: string }>).map((item) =>
          h(
            'button',
            {
              type: 'button',
              'data-tab': item.key,
              onClick: () => emit('update:modelValue', item.key),
            },
            item.label,
          ),
        ),
      )
  },
})

const SelectStub = defineComponent({
  props: {
    modelValue: { type: [String, Number], default: '' },
    options: { type: Array, default: () => [] },
  },
  emits: ['update:modelValue'],
  setup(props, { emit }) {
    return () =>
      h(
        'select',
        {
          value: props.modelValue,
          onChange: (e: Event) =>
            emit('update:modelValue', (e.target as HTMLSelectElement).value),
        },
        (props.options as Array<{ value: string | number; label: string }>).map((opt) =>
          h('option', { value: opt.value }, opt.label),
        ),
      )
  },
})

const adminStubs = {
  AppLayout: PassThroughSlotStub,
  TablePageLayout: TablePageLayoutStub,
  PageToolbar: PageToolbarStub,
  AdminPageHeader: AdminPageHeaderStub,
  DataTable: DataTableStub,
  BaseDialog: BaseDialogStub,
  ConfirmDialog: ConfirmDialogStub,
  ConsoleTabs: ConsoleTabsStub,
  Select: SelectStub,
  SearchInput: {
    props: ['modelValue'],
    emits: ['update:modelValue', 'search'],
    template:
      '<input class="search-stub" :value="modelValue" @input="$emit(\'update:modelValue\', $event.target.value); $emit(\'search\')" />',
  },
  EmptyState: {
    props: ['title'],
    template: '<div class="empty-stub">{{ title }}</div>',
  },
  Pagination: true,
  TotpStepUpDialog: {
    props: ['controller'],
    template: '<div class="totp-stepup-stub" />',
  },
}

const sampleTeamRow: TeamAdminListItem = {
  id: 12,
  name: 'Enterprise AI',
  description: 'Shared corporate inference team',
  owner_user_id: 100,
  owner_username: 'corp_owner',
  owner_email: 'corp@example.com',
  subsite_id: 4,
  status: 'active',
  balance: 250,
  frozen_balance: 5,
  max_members: 50,
  max_api_keys: 100,
  allow_member_key_creation: true,
  daily_usage_usd: 12.4,
  monthly_usage_usd: 88.2,
  member_count: 8,
  api_key_count: 15,
  created_at: '2026-11-25T00:00:00Z',
  updated_at: '2026-11-29T00:00:00Z',
}

const sampleTeamDetail: TeamAdminDetail = {
  team: sampleTeamRow,
  owner_username: 'corp_owner',
  owner_email: 'corp@example.com',
  member_count: 8,
  api_key_count: 15,
  members: [
    {
      id: 1,
      team_id: 12,
      user_id: 100,
      username: 'corp_owner',
      email: 'corp@example.com',
      role: 'owner',
      status: 'active',
      quota_limit: 0,
      quota_used: 20,
      joined_at: '2026-11-25T00:00:00Z',
      created_at: '2026-11-25T00:00:00Z',
      updated_at: '2026-11-25T00:00:00Z',
    },
    {
      id: 2,
      team_id: 12,
      user_id: 101,
      username: 'dev_member',
      email: 'dev@example.com',
      role: 'member',
      status: 'active',
      quota_limit: 50,
      quota_used: 10,
      joined_at: '2026-11-26T00:00:00Z',
      created_at: '2026-11-26T00:00:00Z',
      updated_at: '2026-11-26T00:00:00Z',
    },
  ],
}

describe('TeamsView (Admin)', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    stepUpCancelled = false
    mockAdminList.mockResolvedValue({
      items: [sampleTeamRow],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    mockAdminGetById.mockResolvedValue(sampleTeamDetail)
    mockAdminGetUsageSummary.mockResolvedValue({
      team_id: 12,
      start_date: '2026-11-01',
      end_date: '2026-11-30',
      requests: 30,
      input_tokens: 4000,
      output_tokens: 1500,
      cache_tokens: 0,
      total_cost: 3.5,
      actual_cost: 3.2,
      members: [],
    } satisfies TeamUsageSummary)
    mockAdminListUsage.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 10, pages: 0 })
    mockAdminListLedger.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 10, pages: 0 })
  })

  it('loads and renders admin team rows plus step-up dialog mount', async () => {
    const wrapper = mount(AdminTeamsView, {
      global: { stubs: adminStubs },
    })
    await flushPromises()

    expect(mockAdminList).toHaveBeenCalledTimes(1)
    expect(wrapper.text()).toContain('Enterprise AI')
    expect(wrapper.text()).toContain('corp_owner')
    expect(wrapper.find('.totp-stepup-stub').exists()).toBe(true)
  })

  it('opens detail dialog and loads usage and ledger tabs', async () => {
    const wrapper = mount(AdminTeamsView, {
      global: { stubs: adminStubs },
    })
    await flushPromises()

    const detailBtn = wrapper
      .findAll('button')
      .find((btn) => btn.text().includes('admin.teams.actions.detail'))
    expect(detailBtn).toBeDefined()
    await detailBtn!.trigger('click')
    await flushPromises()

    expect(mockAdminGetById).toHaveBeenCalledWith(12)
    expect(wrapper.text()).toContain('dev_member')
    expect(wrapper.get('[data-testid="admin-team-member-quota-inline"]').text()).toContain('10.00 / 50.00 $')
    expect(wrapper.get('.dialog-stub').text()).not.toContain('admin.teams.unlimited')

    await wrapper.find('[data-tab="usage"]').trigger('click')
    await flushPromises()
    expect(mockAdminGetUsageSummary).toHaveBeenCalledWith(12, expect.any(Object))
    expect(mockAdminListUsage).toHaveBeenCalledWith(12, expect.any(Object))

    await wrapper.find('[data-tab="ledger"]').trigger('click')
    await flushPromises()
    expect(mockAdminListLedger).toHaveBeenCalledWith(12, expect.any(Object))
  })

  it('adjusts team balance via TotpStepUpDialog controller', async () => {
    const transferRes: TeamWalletTransferResult = {
      ledger: null,
      team_balance: 300,
      user_balance: 0,
    }
    mockAdminAdjustBalance.mockResolvedValue(transferRes)

    const wrapper = mount(AdminTeamsView, {
      global: { stubs: adminStubs },
    })
    await flushPromises()

    const adjustBtn = wrapper
      .findAll('button')
      .find((btn) => btn.text().includes('admin.teams.actions.adjustBalance'))
    expect(adjustBtn).toBeDefined()
    await adjustBtn!.trigger('click')

    const balanceDialog = wrapper.find('[data-title="admin.teams.balanceDialog.title"]')
    expect(balanceDialog.exists()).toBe(true)

    await balanceDialog.find('input[type="number"]').setValue('50')
    const submitBtn = balanceDialog
      .findAll('button')
      .find((btn) => btn.text().includes('admin.teams.balanceDialog.submit'))
    expect(submitBtn).toBeDefined()
    await submitBtn!.trigger('click')
    await flushPromises()

    expect(mockStepUpRun).toHaveBeenCalledTimes(1)
    expect(mockAdminAdjustBalance).toHaveBeenCalledWith(
      12,
      expect.objectContaining({
        amount: 50,
        ref_id: expect.stringMatching(/^adm-adj-12-/),
      }),
    )
    expect(mockShowSuccess).toHaveBeenCalledWith('admin.teams.messages.balanceAdjusted')
  })

  it('reuses the same client ref_id across balance adjustment retries', async () => {
    mockAdminAdjustBalance
      .mockRejectedValueOnce(new Error('network lost'))
      .mockResolvedValueOnce({ ledger: null, team_balance: 300, user_balance: 0 } satisfies TeamWalletTransferResult)

    const wrapper = mount(AdminTeamsView, {
      global: { stubs: adminStubs },
    })
    await flushPromises()

    const adjustBtn = wrapper
      .findAll('button')
      .find((btn) => btn.text().includes('admin.teams.actions.adjustBalance'))
    await adjustBtn!.trigger('click')

    const balanceDialog = wrapper.find('[data-title="admin.teams.balanceDialog.title"]')
    await balanceDialog.find('input[type="number"]').setValue('25')
    const submitBtn = balanceDialog
      .findAll('button')
      .find((btn) => btn.text().includes('admin.teams.balanceDialog.submit'))

    await submitBtn!.trigger('click')
    await flushPromises()
    expect(mockShowError).toHaveBeenCalled()

    await submitBtn!.trigger('click')
    await flushPromises()

    expect(mockAdminAdjustBalance).toHaveBeenCalledTimes(2)
    const firstRefId = mockAdminAdjustBalance.mock.calls[0][1].ref_id
    const secondRefId = mockAdminAdjustBalance.mock.calls[1][1].ref_id
    expect(firstRefId).toBeTruthy()
    expect(secondRefId).toBe(firstRefId)
    expect(mockShowSuccess).toHaveBeenCalledWith('admin.teams.messages.balanceAdjusted')
  })

  it('ignores step-up cancellation quietly without error toast', async () => {
    stepUpCancelled = true
    mockStepUpRun.mockRejectedValueOnce(new Error('step-up cancelled'))

    const wrapper = mount(AdminTeamsView, {
      global: { stubs: adminStubs },
    })
    await flushPromises()

    const toggleBtn = wrapper
      .findAll('button')
      .find((btn) => btn.text().includes('admin.teams.actions.disable'))
    await toggleBtn!.trigger('click')

    const confirmDialog = wrapper.find('.confirm-dialog-stub')
    await confirmDialog.find('.confirm-btn').trigger('click')
    await flushPromises()

    expect(mockStepUpRun).toHaveBeenCalledTimes(1)
    expect(mockShowError).not.toHaveBeenCalled()
  })

  it('toggles team status and dissolves team via step-up confirmation', async () => {
    const disabledTeam: Team = { ...sampleTeamRow, status: 'disabled' }
    const dissolveRes: TeamDissolveResult = {
      team_id: 12,
      owner_user_id: 100,
      refunded_amount: 250,
      owner_balance: 500,
    }
    mockAdminSetStatus.mockResolvedValue(disabledTeam)
    mockAdminDissolve.mockResolvedValue(dissolveRes)

    const wrapper = mount(AdminTeamsView, {
      global: { stubs: adminStubs },
    })
    await flushPromises()

    const disableBtn = wrapper
      .findAll('button')
      .find((btn) => btn.text().includes('admin.teams.actions.disable'))
    await disableBtn!.trigger('click')
    await wrapper.find('.confirm-dialog-stub .confirm-btn').trigger('click')
    await flushPromises()

    expect(mockAdminSetStatus).toHaveBeenCalledWith(12, 'disabled')
    expect(mockShowSuccess).toHaveBeenCalledWith('admin.teams.messages.statusUpdated')

    const dissolveBtn = wrapper
      .findAll('button')
      .find((btn) => btn.text().includes('admin.teams.actions.dissolve'))
    await dissolveBtn!.trigger('click')
    await wrapper
      .find('[data-title="admin.teams.dissolveDialog.title"] .confirm-btn')
      .trigger('click')
    await flushPromises()

    expect(mockAdminDissolve).toHaveBeenCalledWith(12)
    expect(mockShowSuccess).toHaveBeenCalled()
  })

  it('ignores stale fetchTeamDetail after switching selected team while settings save is pending', async () => {
    const secondTeamRow: TeamAdminListItem = {
      ...sampleTeamRow,
      id: 13,
      name: 'Gamma Cloud',
    }
    const secondTeamDetail: TeamAdminDetail = {
      ...sampleTeamDetail,
      team: secondTeamRow,
      members: [],
    }
    mockAdminList.mockResolvedValue({
      items: [sampleTeamRow, secondTeamRow],
      total: 2,
      page: 1,
      page_size: 20,
      pages: 1,
    })

    let resolveUpdate!: (value: Team) => void
    mockAdminUpdate.mockImplementationOnce(
      () =>
        new Promise<Team>((resolve) => {
          resolveUpdate = resolve
        }),
    )

    const wrapper = mount(AdminTeamsView, {
      global: { stubs: adminStubs },
    })
    await flushPromises()

    const detailButtons = wrapper
      .findAll('button')
      .filter((btn) => btn.text().includes('admin.teams.actions.detail'))
    expect(detailButtons).toHaveLength(2)

    await detailButtons[0].trigger('click')
    await flushPromises()

    await wrapper.find('[data-tab="settings"]').trigger('click')
    await flushPromises()

    const saveBtn = wrapper
      .findAll('button')
      .find((btn) => btn.text().includes('admin.teams.detail.saveSettings'))
    expect(saveBtn).toBeDefined()
    await saveBtn!.trigger('click')

    const closeBtn = wrapper
      .findAll('button')
      .find((btn) => btn.text().includes('admin.teams.actions.close'))
    expect(closeBtn).toBeDefined()
    await closeBtn!.trigger('click')

    let resolveTeam13Detail!: (value: TeamAdminDetail) => void
    mockAdminGetById.mockImplementationOnce(
      () =>
        new Promise<TeamAdminDetail>((resolve) => {
          resolveTeam13Detail = resolve
        }),
    )
    await detailButtons[1].trigger('click')
    expect(mockAdminGetById).toHaveBeenLastCalledWith(13)

    const getByIdCountBeforeResolve = mockAdminGetById.mock.calls.length
    resolveUpdate({ ...sampleTeamRow, name: 'Enterprise AI Updated' })
    await flushPromises()

    expect(mockAdminGetById.mock.calls.length).toBe(getByIdCountBeforeResolve)

    resolveTeam13Detail(secondTeamDetail)
    await flushPromises()
    expect(wrapper.find('.dialog-stub').attributes('data-title')).toBe('Gamma Cloud (#13)')
    expect(wrapper.text()).toContain('admin.teams.detail.noMembers')
  })
})
