import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { defineComponent, h, nextTick, reactive } from 'vue'
import TeamsView from '@/views/user/TeamsView.vue'
import TeamWorkspaceView from '@/views/user/TeamWorkspaceView.vue'
import { getViewCache, setViewCache } from '@/utils/viewCache'
import type {
  Team,
  TeamAPIKey,
  TeamDetail,
  TeamInvitation,
  TeamInvitationCreated,
  TeamMember,
  TeamSummary,
  TeamUsageSummary,
  TeamWalletTransferResult,
} from '@/types/teams'

const mockPush = vi.fn().mockResolvedValue(undefined)
const mockReplace = vi.fn().mockResolvedValue(undefined)
const mockRoute = reactive({
  params: { id: '1' } as Record<string, string>,
  query: {} as Record<string, string>,
})

vi.mock('vue-router', async () => {
  const actual = await vi.importActual<typeof import('vue-router')>('vue-router')
  return {
    ...actual,
    useRouter: () => ({
      push: mockPush,
      replace: mockReplace,
    }),
    useRoute: () => mockRoute,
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

const mockShowSuccess = vi.fn()
const mockShowError = vi.fn()
const mockShowWarning = vi.fn()

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    apiBaseUrl: 'https://api.example.com',
    cachedPublicSettings: { api_base_url: 'https://api.example.com' },
    showSuccess: mockShowSuccess,
    showError: mockShowError,
    showWarning: mockShowWarning,
  }),
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({
    user: { id: 10, email: 'owner@example.com', username: 'owner' },
    isAuthenticated: true,
    refreshUser: vi.fn().mockResolvedValue(undefined),
  }),
}))

const mockTeamsStoreState = reactive({
  myTeams: [] as TeamSummary[],
  pendingInvites: [] as TeamInvitation[],
  activeTeamId: null as number | null,
  loading: false,
})

const mockFetchMyTeams = vi.fn()
const mockFetchMyInvitations = vi.fn()
const mockSetActiveTeamId = vi.fn((id: number | null) => {
  mockTeamsStoreState.activeTeamId = id
})

vi.mock('@/stores/teams', () => ({
  useTeamsStore: () => ({
    get myTeams() {
      return mockTeamsStoreState.myTeams
    },
    get pendingInvites() {
      return mockTeamsStoreState.pendingInvites
    },
    get pendingInvitesCount() {
      return mockTeamsStoreState.pendingInvites.filter((i) => i.status === 'pending').length
    },
    get activeTeamId() {
      return mockTeamsStoreState.activeTeamId
    },
    get loading() {
      return mockTeamsStoreState.loading
    },
    fetchMyTeams: mockFetchMyTeams,
    fetchMyInvitations: mockFetchMyInvitations,
    removeInvitation: (id: number) => {
      mockTeamsStoreState.pendingInvites = mockTeamsStoreState.pendingInvites.filter((i) => i.id !== id)
    },
    setActiveTeamId: mockSetActiveTeamId,
  }),
}))

const mockCreateTeam = vi.fn()
const mockAcceptInvitationById = vi.fn()
const mockDeclineInvitation = vi.fn()
const mockGetTeamDetail = vi.fn()
const mockUpdateTeam = vi.fn()
const mockLeaveTeam = vi.fn()
const mockGetTeamMembers = vi.fn()
const mockGetTeamInvitations = vi.fn()
const mockCreateTeamInvitation = vi.fn()
const mockDepositToTeam = vi.fn()
const mockWithdrawFromTeam = vi.fn()
const mockGetTeamWalletLedger = vi.fn()
const mockGetTeamUsageSummary = vi.fn()
const mockGetTeamUsageLogs = vi.fn()
const mockGetTeamAPIKeys = vi.fn()
const mockCreateTeamAPIKey = vi.fn()
const mockUpdateTeamAPIKey = vi.fn()

vi.mock('@/api/teams', () => ({
  teamsAPI: {
    createTeam: (...args: unknown[]) => mockCreateTeam(...args),
    acceptInvitationById: (...args: unknown[]) => mockAcceptInvitationById(...args),
    declineInvitation: (...args: unknown[]) => mockDeclineInvitation(...args),
    getTeamDetail: (...args: unknown[]) => mockGetTeamDetail(...args),
    updateTeam: (...args: unknown[]) => mockUpdateTeam(...args),
    leaveTeam: (...args: unknown[]) => mockLeaveTeam(...args),
    listMembers: (...args: unknown[]) => mockGetTeamMembers(...args),
    listTeamInvitations: (...args: unknown[]) => mockGetTeamInvitations(...args),
    createInvitation: (...args: unknown[]) => mockCreateTeamInvitation(...args),
    depositToTeam: (...args: unknown[]) => mockDepositToTeam(...args),
    withdrawFromTeam: (...args: unknown[]) => mockWithdrawFromTeam(...args),
    listWalletLedger: (...args: unknown[]) => mockGetTeamWalletLedger(...args),
    getTeamUsageSummary: (...args: unknown[]) => mockGetTeamUsageSummary(...args),
    getTeamMemberUsageBreakdown: vi.fn().mockResolvedValue([]),
    getTeamUsage: (...args: unknown[]) => mockGetTeamUsageLogs(...args),
    listTeamAPIKeys: (...args: unknown[]) => mockGetTeamAPIKeys(...args),
    createTeamAPIKey: (...args: unknown[]) => mockCreateTeamAPIKey(...args),
    updateTeamAPIKey: (...args: unknown[]) => mockUpdateTeamAPIKey(...args),
  },
}))

const mockGetVerificationFactors = vi.fn().mockResolvedValue({ available_methods: [] })

vi.mock('@/api/keys', () => ({
  keysAPI: {
    getVerificationFactors: (...args: unknown[]) => mockGetVerificationFactors(...args),
  },
}))

vi.mock('@/api/groups', () => ({
  userGroupsAPI: {
    getAvailable: vi.fn().mockResolvedValue([
      { id: 1, name: 'Claude Standard', platform: 'anthropic', rate_multiplier: 1, status: 'active', subscription_type: 'standard' },
    ]),
  },
}))

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({
    copyToClipboard: vi.fn().mockResolvedValue(true),
  }),
}))

const PassThroughSlotStub = defineComponent({
  setup(_, { slots }) {
    return () => h('div', slots.default?.())
  },
})

const PageHeaderStub = defineComponent({
  props: {
    title: { type: String, default: '' },
    description: { type: String, default: '' },
  },
  setup(props, { slots }) {
    return () =>
      h('header', [
        h('h1', props.title),
        slots.badge?.(),
        slots.actions?.(),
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
              'data-testid': `tab-${item.key}`,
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

const EmptyStateStub = defineComponent({
  props: { title: { type: String, default: '' } },
  emits: ['action'],
  setup(props) {
    return () => h('div', { class: 'empty-state-stub' }, props.title)
  },
})

const commonStubs = {
  AppLayout: PassThroughSlotStub,
  UserPageHeader: PageHeaderStub,
  BaseDialog: BaseDialogStub,
  ConfirmDialog: ConfirmDialogStub,
  DataTable: DataTableStub,
  ConsoleTabs: ConsoleTabsStub,
  Select: SelectStub,
  EmptyState: EmptyStateStub,
  Pagination: true,
  SearchInput: true,
  GroupBadge: true,
  KeyFactorVerification: true,
  ApiKeySecretDialog: {
    props: ['show', 'apiKey', 'secret'],
    template:
      '<div v-if="show" data-testid="secret-dialog-stub" :data-secret="secret">{{ apiKey?.name }}</div>',
  },
  UseKeyModal: true,
  RouterLink: {
    props: ['to'],
    template: '<a :href="to"><slot /></a>',
  },
}

const sampleTeamSummary: TeamSummary = {
  id: 1,
  name: 'Alpha Research',
  description: 'Core model research workspace',
  owner_user_id: 10,
  subsite_id: null,
  status: 'active',
  my_role: 'owner',
  my_status: 'active',
  my_quota_limit: 0,
  my_quota_used: 12.5,
  member_count: 3,
  allow_member_key_creation: true,
  balance: 150.25,
  created_at: '2026-11-28T00:00:00Z',
  updated_at: '2026-11-28T00:00:00Z',
}

const samplePendingInvite: TeamInvitation = {
  id: 77,
  team_id: 9,
  team_name: 'Beta Guild',
  inviter_user_id: 22,
  inviter_name: 'alice',
  invite_type: 'direct',
  role: 'admin',
  token_prefix: 'tinv_abc',
  max_uses: 1,
  used_count: 0,
  status: 'pending',
  expires_at: '2026-12-05T00:00:00Z',
  created_at: '2026-11-29T00:00:00Z',
  updated_at: '2026-11-29T00:00:00Z',
}

describe('TeamsView (User)', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockGetVerificationFactors.mockResolvedValue({ available_methods: [] })
    mockRoute.params = { id: '1' }
    mockRoute.query = {}
    mockTeamsStoreState.myTeams = [sampleTeamSummary]
    mockTeamsStoreState.pendingInvites = [samplePendingInvite]
    mockTeamsStoreState.activeTeamId = null
    mockFetchMyTeams.mockResolvedValue(mockTeamsStoreState.myTeams)
    mockFetchMyInvitations.mockResolvedValue(mockTeamsStoreState.pendingInvites)
  })

  it('renders pending invitations and active team cards', async () => {
    const wrapper = mount(TeamsView, {
      global: { stubs: commonStubs },
    })
    await flushPromises()

    expect(wrapper.find('[data-testid="pending-invitations-section"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('Beta Guild')
    expect(wrapper.find('[data-testid="team-card-1"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('Alpha Research')
  })

  it('shows retry error banner when initial load fails and retries cleanly', async () => {
    mockTeamsStoreState.myTeams = []
    mockTeamsStoreState.pendingInvites = []
    mockFetchMyTeams.mockRejectedValueOnce(new Error('network timeout'))

    const wrapper = mount(TeamsView, {
      global: { stubs: commonStubs },
    })
    await flushPromises()

    expect(wrapper.find('[data-testid="teams-error-alert"]').exists()).toBe(true)

    mockFetchMyTeams.mockImplementationOnce(async () => {
      mockTeamsStoreState.myTeams = [sampleTeamSummary]
      return [sampleTeamSummary]
    })
    await wrapper.find('[data-testid="teams-retry-btn"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="teams-error-alert"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="team-card-1"]').exists()).toBe(true)
  })

  it('creates a new team via dialog and navigates to its workspace', async () => {
    const createdTeam: Team = {
      id: 42,
      name: 'Gamma Ops',
      description: 'Production ops team',
      owner_user_id: 10,
      status: 'active',
      balance: 0,
      frozen_balance: 0,
      max_members: 20,
      max_api_keys: 50,
      allow_member_key_creation: true,
      daily_usage_usd: 0,
      monthly_usage_usd: 0,
      created_at: '2026-11-30T00:00:00Z',
      updated_at: '2026-11-30T00:00:00Z',
    }
    mockCreateTeam.mockResolvedValue(createdTeam)

    const wrapper = mount(TeamsView, {
      global: { stubs: commonStubs },
    })
    await flushPromises()

    await wrapper.find('[data-testid="create-team-btn"]').trigger('click')
    await wrapper.find('[data-testid="create-team-name-input"]').setValue('Gamma Ops')
    await wrapper.find('[data-testid="create-team-desc-input"]').setValue('Production ops team')
    await wrapper.find('[data-testid="create-team-form"]').trigger('submit')
    await flushPromises()

    expect(mockCreateTeam).toHaveBeenCalledWith(
      expect.objectContaining({
        name: 'Gamma Ops',
        description: 'Production ops team',
        allow_member_key_creation: true,
      }),
    )
    expect(mockShowSuccess).toHaveBeenCalledWith('teams.messages.created')
    expect(mockSetActiveTeamId).toHaveBeenCalledWith(42)
    expect(mockPush).toHaveBeenCalledWith('/teams/42')
  })

  it('accepts and declines pending direct invitations', async () => {
    const secondInvite: TeamInvitation = {
      ...samplePendingInvite,
      id: 78,
      team_id: 9,
      team_name: 'Gamma Guild',
    }
    mockTeamsStoreState.pendingInvites = [samplePendingInvite, secondInvite]

    const joinedMember: TeamMember = {
      id: 5,
      team_id: 9,
      user_id: 10,
      username: 'owner',
      role: 'admin',
      status: 'active',
      joined_at: '2026-11-30T00:00:00Z',
      created_at: '2026-11-30T00:00:00Z',
      updated_at: '2026-11-30T00:00:00Z',
    }
    mockDeclineInvitation.mockResolvedValue({ declined: true })
    mockAcceptInvitationById.mockResolvedValue(joinedMember)

    const wrapper = mount(TeamsView, {
      global: { stubs: commonStubs },
    })
    await flushPromises()

    await wrapper.find('[data-testid="decline-invite-77"]').trigger('click')
    await flushPromises()
    expect(mockDeclineInvitation).toHaveBeenCalledWith(77)
    expect(wrapper.find('[data-testid="pending-invite-77"]').exists()).toBe(false)

    await wrapper.find('[data-testid="accept-invite-78"]').trigger('click')
    await flushPromises()
    expect(mockAcceptInvitationById).toHaveBeenCalledWith(78)
    expect(mockPush).toHaveBeenCalledWith('/teams/9')
  })

  it('shows invitation load error even when myTeams is non-empty and handles decline refresh failure cleanly', async () => {
    mockFetchMyInvitations.mockRejectedValueOnce(new Error('invites down'))

    const wrapper = mount(TeamsView, {
      global: { stubs: commonStubs },
    })
    await flushPromises()

    expect(wrapper.find('[data-testid="team-card-1"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="teams-invitations-error-alert"]').exists()).toBe(true)

    mockDeclineInvitation.mockResolvedValueOnce({ message: 'declined' })
    mockFetchMyInvitations.mockRejectedValueOnce(new Error('refresh failed'))
    await wrapper.find('[data-testid="decline-invite-77"]').trigger('click')
    await flushPromises()

    expect(mockShowSuccess).toHaveBeenCalledWith('teams.invitationsInbox.declined')
    expect(wrapper.find('[data-testid="pending-invite-77"]').exists()).toBe(false)
    expect(mockShowError).not.toHaveBeenCalledWith('teams.invitationsInbox.declineFailed')
  })

  it('still navigates to created workspace when fetchMyTeams refresh fails', async () => {
    const createdTeam: Team = {
      id: 43,
      name: 'Delta Ops',
      description: '',
      owner_user_id: 10,
      status: 'active',
      balance: 0,
      frozen_balance: 0,
      max_members: 20,
      max_api_keys: 50,
      allow_member_key_creation: true,
      daily_usage_usd: 0,
      monthly_usage_usd: 0,
      created_at: '2026-11-30T00:00:00Z',
      updated_at: '2026-11-30T00:00:00Z',
    }
    mockCreateTeam.mockResolvedValue(createdTeam)

    const wrapper = mount(TeamsView, {
      global: { stubs: commonStubs },
    })
    await flushPromises()

    mockFetchMyTeams.mockRejectedValueOnce(new Error('list refresh timeout'))
    await wrapper.find('[data-testid="create-team-btn"]').trigger('click')
    await wrapper.find('[data-testid="create-team-name-input"]').setValue('Delta Ops')
    await wrapper.find('[data-testid="create-team-form"]').trigger('submit')
    await flushPromises()

    expect(mockShowSuccess).toHaveBeenCalledWith('teams.messages.created')
    expect(mockPush).toHaveBeenCalledWith('/teams/43')
  })
})

describe('TeamWorkspaceView (Deposit & Invite Flows)', () => {
  const sampleDetail: TeamDetail = {
    id: 1,
    name: 'Alpha Research',
    description: 'Workspace description',
    owner_user_id: 10,
    subsite_id: null,
    status: 'active',
    max_members: 20,
    max_api_keys: 50,
    allow_member_key_creation: true,
    member_count: 2,
    my_role: 'owner',
    my_status: 'active',
    my_quota_limit: 0,
    my_quota_used: 5.5,
    balance: 100,
    frozen_balance: 2.5,
    daily_usage_usd: 1.25,
    monthly_usage_usd: 14.5,
    created_at: '2026-11-28T00:00:00Z',
    updated_at: '2026-11-28T00:00:00Z',
  }

  const sampleUsageSummary: TeamUsageSummary = {
    team_id: 1,
    start_date: '2026-11-01',
    end_date: '2026-11-30',
    requests: 12,
    input_tokens: 1000,
    output_tokens: 500,
    cache_tokens: 0,
    total_cost: 1.5,
    actual_cost: 1.5,
    members: [],
  }

  const activeWrappers: Array<{ unmount: () => void }> = []
  function mountWorkspace() {
    const wrapper = mount(TeamWorkspaceView, {
      global: { stubs: commonStubs },
    })
    activeWrappers.push(wrapper)
    return wrapper
  }

  afterEach(() => {
    while (activeWrappers.length > 0) {
      activeWrappers.pop()?.unmount()
    }
  })

  beforeEach(() => {
    vi.clearAllMocks()
    mockGetVerificationFactors.mockResolvedValue({ available_methods: [] })
    mockRoute.params = { id: '1' }
    mockRoute.query = {}
    mockTeamsStoreState.myTeams = [sampleTeamSummary]
    mockGetTeamDetail.mockResolvedValue(sampleDetail)
    mockGetTeamUsageSummary.mockResolvedValue(sampleUsageSummary)
    mockGetTeamAPIKeys.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20, pages: 0 })
    mockGetTeamMembers.mockResolvedValue([])
    mockGetTeamInvitations.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 10, pages: 0 })
    mockGetTeamWalletLedger.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 10, pages: 0 })
    mockGetTeamUsageLogs.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20, pages: 0 })
  })

  it('creates an invitation on the members tab and displays the one-time token', async () => {
    const createdInvite: TeamInvitationCreated = {
      invitation: {
        ...samplePendingInvite,
        id: 88,
        team_id: 1,
        invitee_email: 'teammate@example.com',
      },
      token: 'tinv_test_token_once_only',
    }
    mockCreateTeamInvitation.mockResolvedValue(createdInvite)

    const wrapper = mountWorkspace()
    await flushPromises()

    await wrapper.find('[data-testid="tab-members"]').trigger('click')
    await flushPromises()

    await wrapper.find('[data-testid="create-invite-btn"]').trigger('click')
    await wrapper.find('[data-testid="invite-email-input"]').setValue('teammate@example.com')
    await wrapper.find('#create-team-invite-form').trigger('submit')
    await flushPromises()

    expect(mockCreateTeamInvitation).toHaveBeenCalledWith(
      1,
      expect.objectContaining({
        invite_type: 'direct',
        invitee_email: 'teammate@example.com',
      }),
    )
    expect(wrapper.find('[data-testid="created-invite-token"]').text()).toContain(
      'tinv_test_token_once_only',
    )
  })

  it('deposits funds from personal wallet on the billing tab', async () => {
    const transferResult: TeamWalletTransferResult = {
      ledger: {
        id: 501,
        team_id: 1,
        actor_user_id: 10,
        action: 'deposit',
        amount: 25,
        team_balance_after: 125,
        user_balance_after: 75,
        ref_id: 'ref-1',
        note: 'Top up',
        created_at: '2026-11-30T00:00:00Z',
      },
      team_balance: 125,
      user_balance: 75,
    }
    mockDepositToTeam.mockResolvedValue(transferResult)

    const wrapper = mountWorkspace()
    await flushPromises()

    await wrapper.find('[data-testid="tab-billing"]').trigger('click')
    await flushPromises()

    await wrapper.find('[data-testid="open-deposit-btn"]').trigger('click')
    await wrapper.find('[data-testid="deposit-amount-input"]').setValue('25')
    await wrapper.find('#team-deposit-form').trigger('submit')
    await flushPromises()

    expect(mockDepositToTeam).toHaveBeenCalledWith(
      1,
      expect.objectContaining({
        amount: 25,
      }),
    )
    expect(mockShowSuccess).toHaveBeenCalledWith('teams.billing.depositSuccess')
  })

  it('switches across all six workspace tabs and triggers tab-specific loaders', async () => {
    const wrapper = mountWorkspace()
    await flushPromises()

    expect(wrapper.find('[data-testid="team-panel-overview"]').attributes('style') || '').not.toContain('display: none')

    const tabOrder = ['members', 'keys', 'usage', 'billing', 'settings', 'overview'] as const
    for (const tab of tabOrder) {
      await wrapper.find(`[data-testid="tab-${tab}"]`).trigger('click')
      await flushPromises()
      const panel = wrapper.find(`[data-testid="team-panel-${tab}"]`)
      expect(panel.exists()).toBe(true)
      expect(panel.attributes('style') || '').not.toContain('display: none')
    }

    expect(mockGetTeamMembers).toHaveBeenCalledWith(1)
    expect(mockGetTeamInvitations).toHaveBeenCalledWith(1, expect.any(Object))
    expect(mockGetTeamAPIKeys).toHaveBeenCalledWith(1, expect.any(Object))
    expect(mockGetTeamUsageSummary).toHaveBeenCalledWith(1, expect.any(Object))
    expect(mockGetTeamUsageLogs).toHaveBeenCalledWith(1, expect.any(Object))
    expect(mockGetTeamWalletLedger).toHaveBeenCalledWith(1, expect.any(Object))
  })

  it('disables Use button without session plaintext, preserves admin-disabled status on rename, and navigates on leave even if refresh fails', async () => {
    mockGetTeamAPIKeys.mockResolvedValue({
      items: [
        {
          id: 410,
          user_id: 10,
          team_id: 1,
          key_prefix: 'sub2_team_',
          key_masked: 'sub2_team_****0410',
          name: 'Disabled Key',
          group_id: 1,
          status: 'disabled',
          ip_whitelist: [],
          ip_blacklist: [],
          last_used_at: null,
          last_used_ip: null,
          quota: 0,
          quota_used: 0,
          expires_at: null,
          created_at: '2026-11-30T00:00:00Z',
          updated_at: '2026-11-30T00:00:00Z',
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    mockUpdateTeamAPIKey.mockResolvedValue({ id: 410, name: 'Renamed Key', status: 'disabled' })
    mockGetTeamDetail.mockResolvedValue({ ...sampleDetail, my_role: 'admin' })
    mockLeaveTeam.mockResolvedValue({ message: 'left' })

    const wrapper = mountWorkspace()
    await flushPromises()

    await wrapper.find('[data-testid="tab-keys"]').trigger('click')
    await flushPromises()

    const useBtn = wrapper.find('[data-testid="use-team-key-410"]')
    expect(useBtn.attributes('disabled')).toBeDefined()

    await wrapper.find('[data-testid="edit-team-key-410"]').trigger('click')
    await wrapper.find('[data-testid="team-key-name-input"]').setValue('Renamed Key')
    await wrapper.find('#team-api-key-form').trigger('submit')
    await flushPromises()

    expect(mockUpdateTeamAPIKey).toHaveBeenCalledWith(
      1,
      410,
      expect.not.objectContaining({ status: expect.anything() }),
    )

    mockFetchMyTeams.mockRejectedValueOnce(new Error('refresh failed'))
    await wrapper.find('[data-testid="tab-settings"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="leave-team-btn"]').trigger('click')
    await wrapper.find('[data-title="teams.settings.leaveTitle"] .confirm-btn').trigger('click')
    await flushPromises()

    expect(mockLeaveTeam).toHaveBeenCalledWith(1)
    expect(mockShowSuccess).toHaveBeenCalledWith('teams.settings.leftSuccess')
    expect(mockPush).toHaveBeenCalledWith('/teams')
    expect(mockShowError).not.toHaveBeenCalledWith('teams.settings.leaveFailed')
    wrapper.unmount()
  })

  it('preserves one-time create and rotate receipts in a team-labeled detached dialog on team switch', async () => {
    let resolveCreate!: (value: TeamAPIKey) => void
    mockCreateTeamAPIKey.mockImplementationOnce(
      () =>
        new Promise<TeamAPIKey>((resolve) => {
          resolveCreate = resolve
        }),
    )

    const wrapper = mountWorkspace()
    await flushPromises()

    await wrapper.find('[data-testid="tab-keys"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="create-team-key-btn"]').trigger('click')
    await wrapper.find('[data-testid="team-key-name-input"]').setValue('Late Created Key')
    await wrapper.find('#team-api-key-form').trigger('submit')

    const team2Key: TeamAPIKey = {
      id: 410,
      user_id: 10,
      team_id: 2,
      key_prefix: 'sub2_team_',
      key_masked: 'sub2_team_****0410',
      name: 'Team Two Key',
      group_id: 1,
      status: 'active',
      ip_whitelist: [],
      ip_blacklist: [],
      last_used_at: null,
      last_used_ip: null,
      quota: 0,
      quota_used: 0,
      expires_at: null,
      created_at: '2026-11-30T00:00:00Z',
      updated_at: '2026-11-30T00:00:00Z',
    }
    mockGetTeamDetail.mockResolvedValueOnce({ ...sampleDetail, id: 2, name: 'Beta Compute' })
    mockGetTeamAPIKeys.mockResolvedValueOnce({
      items: [team2Key],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    mockRoute.params.id = '2'
    await nextTick()
    await flushPromises()

    resolveCreate({
      ...team2Key,
      id: 901,
      team_id: 1,
      name: 'Late Created Key',
      key: 'test-key-must-not-leak-0901',
    })
    await flushPromises()

    expect(wrapper.find('[data-testid="secret-dialog-stub"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="detached-secret-receipt-dialog"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="detached-secret-receipt-team"]').text()).toContain('Alpha Research')
    expect(wrapper.find('[data-testid="detached-secret-receipt-team"]').text()).toContain('#1')
    expect(wrapper.find('[data-testid="detached-secret-receipt-key-name"]').text()).toContain('Late Created Key')
    expect(wrapper.find('[data-testid="detached-secret-receipt-value"]').text()).toBe('test-key-must-not-leak-0901')
    expect(wrapper.find('[data-testid="use-team-key-901"]').exists()).toBe(false)

    await wrapper.find('[data-testid="detached-secret-receipt-done"]').trigger('click')
    expect(wrapper.find('[data-testid="detached-secret-receipt-dialog"]').exists()).toBe(false)

    let resolveRotate!: (value: TeamAPIKey) => void
    mockUpdateTeamAPIKey.mockImplementationOnce(
      () =>
        new Promise<TeamAPIKey>((resolve) => {
          resolveRotate = resolve
        }),
    )
    await wrapper.find('[data-testid="regenerate-team-key-410"]').trigger('click')
    await wrapper.find('#regenerate-team-key-form').trigger('submit')

    mockGetTeamDetail.mockResolvedValueOnce({ ...sampleDetail, id: 3, name: 'Gamma Lab' })
    mockRoute.params.id = '3'
    await nextTick()
    await flushPromises()

    resolveRotate({
      ...team2Key,
      key: 'test-key-must-not-leak-0410',
    })
    await flushPromises()

    expect(wrapper.find('[data-testid="secret-dialog-stub"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="detached-secret-receipt-dialog"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="detached-secret-receipt-team"]').text()).toContain('Beta Compute')
    expect(wrapper.find('[data-testid="detached-secret-receipt-team"]').text()).toContain('#2')
    expect(wrapper.find('[data-testid="detached-secret-receipt-value"]').text()).toBe('test-key-must-not-leak-0410')
    wrapper.unmount()
  })

  it('ignores stale loadTeamDetailOnly and scopes refreshing flag to the active refresh generation', async () => {
    let resolveSave!: (value: TeamDetail) => void
    mockUpdateTeam.mockImplementationOnce(
      () =>
        new Promise<TeamDetail>((resolve) => {
          resolveSave = resolve
        }),
    )

    const wrapper = mountWorkspace()
    await flushPromises()

    await wrapper.find('[data-testid="tab-settings"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="team-settings-form"]').trigger('submit')

    let resolveTeam2Detail!: (value: TeamDetail) => void
    mockGetTeamDetail.mockImplementationOnce(
      () =>
        new Promise<TeamDetail>((resolve) => {
          resolveTeam2Detail = resolve
        }),
    )
    mockRoute.params.id = '2'
    await nextTick()

    const detailCallsBeforeResolve = mockGetTeamDetail.mock.calls.length
    resolveSave({ ...sampleDetail, name: 'Updated Alpha' })
    await flushPromises()

    expect(mockGetTeamDetail.mock.calls.length).toBe(detailCallsBeforeResolve)

    resolveTeam2Detail({ ...sampleDetail, id: 2, name: 'Beta Compute' })
    await flushPromises()
    expect(wrapper.find('h1').text()).toBe('Beta Compute')

    let resolveRefreshTeam2!: (value: TeamDetail) => void
    mockGetTeamDetail.mockImplementationOnce(
      () =>
        new Promise<TeamDetail>((resolve) => {
          resolveRefreshTeam2 = resolve
        }),
    )
    await wrapper.find('[data-testid="workspace-refresh-btn"]').trigger('click')
    expect(wrapper.find('[data-testid="workspace-refresh-btn"]').attributes('disabled')).toBeDefined()

    let resolveRefreshTeam3!: (value: TeamDetail) => void
    mockGetTeamDetail.mockResolvedValueOnce({ ...sampleDetail, id: 3, name: 'Gamma Lab' })
    mockRoute.params.id = '3'
    await nextTick()
    await flushPromises()

    mockGetTeamDetail.mockImplementationOnce(
      () =>
        new Promise<TeamDetail>((resolve) => {
          resolveRefreshTeam3 = resolve
        }),
    )
    await wrapper.find('[data-testid="workspace-refresh-btn"]').trigger('click')
    expect(wrapper.find('[data-testid="workspace-refresh-btn"]').attributes('disabled')).toBeDefined()

    resolveRefreshTeam2({ ...sampleDetail, id: 2, name: 'Beta Compute' })
    await flushPromises()
    expect(wrapper.find('[data-testid="workspace-refresh-btn"]').attributes('disabled')).toBeDefined()

    resolveRefreshTeam3({ ...sampleDetail, id: 3, name: 'Gamma Lab' })
    await flushPromises()
    expect(wrapper.find('[data-testid="workspace-refresh-btn"]').attributes('disabled')).toBeUndefined()
    wrapper.unmount()
  })

  it('preserves one-time invitation token in a team-labeled detached dialog when switching teams mid-flight', async () => {
    let resolveInvite!: (value: TeamInvitationCreated) => void
    mockCreateTeamInvitation.mockImplementationOnce(
      () =>
        new Promise<TeamInvitationCreated>((resolve) => {
          resolveInvite = resolve
        }),
    )

    const wrapper = mountWorkspace()
    await flushPromises()

    await wrapper.find('[data-testid="tab-members"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="create-invite-btn"]').trigger('click')
    await wrapper.find('[data-testid="invite-email-input"]').setValue('late@example.com')
    await wrapper.find('#create-team-invite-form').trigger('submit')

    mockGetTeamDetail.mockResolvedValueOnce({ ...sampleDetail, id: 2, name: 'Beta Compute' })
    mockRoute.params.id = '2'
    await nextTick()
    await flushPromises()

    resolveInvite({
      invitation: {
        ...samplePendingInvite,
        id: 99,
        team_id: 1,
        invitee_email: 'late@example.com',
      },
      token: 'tinv_detached_alpha_only',
    })
    await flushPromises()

    expect(wrapper.find('[data-testid="created-invite-token"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="detached-invite-receipt-dialog"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="detached-invite-receipt-team"]').text()).toContain('Alpha Research')
    expect(wrapper.find('[data-testid="detached-invite-receipt-team"]').text()).toContain('#1')
    expect(wrapper.find('[data-testid="detached-invite-receipt-token"]').text()).toBe('tinv_detached_alpha_only')

    await wrapper.find('[data-testid="detached-invite-receipt-done"]').trigger('click')
    expect(wrapper.find('[data-testid="detached-invite-receipt-dialog"]').exists()).toBe(false)
  })

  it('reuses stable ref_id across failed deposit and withdrawal retries and rotates on fresh submission', async () => {
    const transferResult: TeamWalletTransferResult = {
      ledger: {
        id: 601,
        team_id: 1,
        actor_user_id: 10,
        action: 'deposit',
        amount: 25,
        team_balance_after: 125,
        user_balance_after: 75,
        ref_id: 'dep_ok',
        note: '',
        created_at: '2026-11-30T00:00:00Z',
      },
      team_balance: 125,
      user_balance: 75,
    }
    mockDepositToTeam
      .mockRejectedValueOnce(new Error('network lost'))
      .mockResolvedValueOnce(transferResult)
      .mockResolvedValueOnce(transferResult)
    mockWithdrawFromTeam
      .mockRejectedValueOnce(new Error('timeout'))
      .mockResolvedValueOnce({ ...transferResult, ledger: { ...transferResult.ledger, action: 'withdraw' } })

    const wrapper = mountWorkspace()
    await flushPromises()
    await wrapper.find('[data-testid="tab-billing"]').trigger('click')
    await flushPromises()

    // Deposit retry preserves the exact same ref_id; a new dialog generates a fresh ref_id.
    await wrapper.find('[data-testid="open-deposit-btn"]').trigger('click')
    await wrapper.find('[data-testid="deposit-amount-input"]').setValue('25')
    await wrapper.find('#team-deposit-form').trigger('submit')
    await flushPromises()
    await wrapper.find('#team-deposit-form').trigger('submit')
    await flushPromises()

    const firstDepRef = mockDepositToTeam.mock.calls[0][1].ref_id
    const retryDepRef = mockDepositToTeam.mock.calls[1][1].ref_id
    expect(firstDepRef).toBeTruthy()
    expect(retryDepRef).toBe(firstDepRef)

    await wrapper.find('[data-testid="open-deposit-btn"]').trigger('click')
    await wrapper.find('[data-testid="deposit-amount-input"]').setValue('10')
    await wrapper.find('#team-deposit-form').trigger('submit')
    await flushPromises()
    expect(mockDepositToTeam.mock.calls[2][1].ref_id).toBeTruthy()
    expect(mockDepositToTeam.mock.calls[2][1].ref_id).not.toBe(firstDepRef)

    // Withdraw retry preserves the exact same ref_id.
    await wrapper.find('[data-testid="open-withdraw-btn"]').trigger('click')
    await wrapper.find('[data-testid="withdraw-amount-input"]').setValue('15')
    await wrapper.find('#team-withdraw-form').trigger('submit')
    await flushPromises()
    await wrapper.find('#team-withdraw-form').trigger('submit')
    await flushPromises()

    const firstWdRef = mockWithdrawFromTeam.mock.calls[0][1].ref_id
    const retryWdRef = mockWithdrawFromTeam.mock.calls[1][1].ref_id
    expect(firstWdRef).toBeTruthy()
    expect(retryWdRef).toBe(firstWdRef)
  })

  it('prevents settings save from an earlier visit to the same team from calling loadTeamDetailOnly on a newer visit', async () => {
    let resolveSave!: (value: TeamDetail) => void
    mockUpdateTeam.mockImplementationOnce(
      () =>
        new Promise<TeamDetail>((resolve) => {
          resolveSave = resolve
        }),
    )

    const wrapper = mountWorkspace()
    await flushPromises()

    await wrapper.find('[data-testid="tab-settings"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="team-settings-form"]').trigger('submit')

    // Switch Team 1 (visit 1) -> Team 2 (visit 2) -> back to Team 1 (visit 3).
    mockGetTeamDetail.mockResolvedValueOnce({ ...sampleDetail, id: 2, name: 'Beta Compute' })
    mockRoute.params.id = '2'
    await nextTick()
    await flushPromises()

    mockGetTeamDetail.mockResolvedValueOnce({ ...sampleDetail, id: 1, name: 'Alpha Research' })
    mockRoute.params.id = '1'
    await nextTick()
    await flushPromises()

    const detailCallsBeforeResolve = mockGetTeamDetail.mock.calls.length
    resolveSave({ ...sampleDetail, name: 'Stale Save Alpha' })
    await flushPromises()

    expect(mockGetTeamDetail.mock.calls.length).toBe(detailCallsBeforeResolve)
  })

  it('does not render internal subsite ID badge for subsite-scoped teams in end-user views', async () => {
    mockTeamsStoreState.myTeams = [{ ...sampleTeamSummary, subsite_id: 12 }]
    mockGetTeamDetail.mockResolvedValueOnce({ ...sampleDetail, subsite_id: 12 })

    const listWrapper = mount(TeamsView, { global: { stubs: commonStubs } })
    await flushPromises()
    expect(listWrapper.text()).not.toContain('teams.badges.subsite')
    listWrapper.unmount()

    const wsWrapper = mountWorkspace()
    await flushPromises()
    expect(wsWrapper.text()).not.toContain('teams.badges.subsite')
  })

  it('sends verification payload on team deposit when verification factors are available', async () => {
    mockGetVerificationFactors.mockResolvedValue({
      available_methods: ['password'],
      password_available: true,
      totp_enabled: false,
      passkey_count: 0,
      preferred: 'password',
    })
    const transferResult: TeamWalletTransferResult = {
      ledger: {
        id: 502,
        team_id: 1,
        actor_user_id: 10,
        action: 'deposit',
        amount: 30,
        team_balance_after: 130,
        user_balance_after: 70,
        ref_id: 'dep-verified',
        note: '',
        created_at: '2026-12-02T00:00:00Z',
      },
      team_balance: 130,
      user_balance: 70,
    }
    mockDepositToTeam.mockResolvedValue(transferResult)

    const VerificationStub = defineComponent({
      name: 'KeyFactorVerification',
      setup(_, { expose }) {
        expose({
          buildVerification: () => ({ method: 'password', password: 'owner-login-pass' }),
        })
        return () => h('div', { 'data-testid': 'key-factor-verification-stub' })
      },
    })
    const wrapper = mount(TeamWorkspaceView, {
      global: {
        stubs: {
          ...commonStubs,
          KeyFactorVerification: VerificationStub,
        },
      },
    })
    activeWrappers.push(wrapper)
    await flushPromises()

    await wrapper.find('[data-testid="tab-billing"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="open-deposit-btn"]').trigger('click')
    await nextTick()
    expect(wrapper.find('[data-testid="key-factor-verification-stub"]').exists()).toBe(true)

    await wrapper.find('[data-testid="deposit-amount-input"]').setValue('30')
    await wrapper.find('#team-deposit-form').trigger('submit')
    await flushPromises()

    expect(mockDepositToTeam).toHaveBeenCalledWith(
      1,
      expect.objectContaining({
        amount: 30,
        verification: { method: 'password', password: 'owner-login-pass' },
      }),
    )
    expect(mockShowSuccess).toHaveBeenCalledWith('teams.billing.depositSuccess')
  })

  it('omits owner-only quota and status fields when a team admin saves settings', async () => {
    const adminDetail: TeamDetail = {
      ...sampleDetail,
      my_role: 'admin',
      max_members: 20,
      max_api_keys: 50,
      daily_limit_usd: 15,
      monthly_limit_usd: 100,
    }
    mockGetTeamDetail.mockResolvedValue(adminDetail)
    mockUpdateTeam.mockResolvedValue(adminDetail)

    const wrapper = mountWorkspace()
    await flushPromises()

    await wrapper.find('[data-testid="tab-settings"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="team-settings-form"]').trigger('submit')
    await flushPromises()

    expect(mockUpdateTeam).toHaveBeenCalledTimes(1)
    const sentPayload = mockUpdateTeam.mock.calls[0][1]
    expect(sentPayload).toEqual({
      name: 'Alpha Research',
      description: 'Workspace description',
      allow_member_key_creation: true,
    })
    expect(sentPayload).not.toHaveProperty('status')
    expect(sentPayload).not.toHaveProperty('max_members')
    expect(sentPayload).not.toHaveProperty('max_api_keys')
    expect(sentPayload).not.toHaveProperty('daily_limit_usd')
    expect(sentPayload).not.toHaveProperty('monthly_limit_usd')
  })

  it('preserves user-edited settings fields when warm-mount silent detail refresh resolves', async () => {
    setViewCache('user:teams:detail:1', sampleDetail)
    let resolveFresh!: (detail: TeamDetail) => void
    mockGetTeamDetail.mockImplementationOnce(
      () => new Promise<TeamDetail>((resolve) => { resolveFresh = resolve }),
    )

    const wrapper = mountWorkspace()
    await nextTick()
    await wrapper.find('[data-testid="tab-settings"]').trigger('click')
    await nextTick()

    const form = wrapper.get('[data-testid="team-settings-form"]')
    const nameInput = form.get('input')
    await nameInput.setValue('User Renamed Team')
    await nextTick()

    resolveFresh({
      ...sampleDetail,
      name: 'Stale Server Name',
      description: 'Updated Server Description',
      balance: 250,
    })
    await flushPromises()

    // Untouched field and team summary update from fresh server detail, while dirty name stays intact.
    expect((form.get('input').element as HTMLInputElement).value).toBe('User Renamed Team')
    expect((form.get('textarea').element as HTMLTextAreaElement).value).toBe('Updated Server Description')
    expect(wrapper.get('[data-testid="kpi-team-balance"]').text()).toContain('250.0000')
    expect(wrapper.get('h1').text()).toBe('Stale Server Name')
  })

  it('does not pollute viewCache when a stale loadTeamDetailOnly resolves after switching teams', async () => {
    setViewCache('user:teams:detail:1', { ...sampleDetail, id: 1, name: 'Fresh Alpha' })
    let resolveStaleTeam1!: (detail: TeamDetail) => void
    mockGetTeamDetail.mockImplementationOnce(
      () => new Promise<TeamDetail>((resolve) => { resolveStaleTeam1 = resolve }),
    )

    const wrapper = mountWorkspace()
    await nextTick()

    mockGetTeamDetail.mockResolvedValueOnce({ ...sampleDetail, id: 2, name: 'Beta Compute' })
    mockRoute.params.id = '2'
    await nextTick()
    await flushPromises()

    resolveStaleTeam1({ ...sampleDetail, id: 1, name: 'Stale Alpha' })
    await flushPromises()

    expect(getViewCache<TeamDetail>('user:teams:detail:1')?.name).toBe('Fresh Alpha')
    expect(wrapper.find('h1').text()).toBe('Beta Compute')
    wrapper.unmount()
  })

  it('hides scrollbars and blocks vertical overflow on workspace tabs bar', async () => {
    const wrapper = mountWorkspace()
    await flushPromises()

    const tabsClasses = wrapper.get('[data-testid="workspace-tabs-bar"]').classes()
    expect(tabsClasses).toContain('overflow-y-hidden')
    expect(tabsClasses).toContain('[scrollbar-width:none]')
    expect(tabsClasses).toContain('[&::-webkit-scrollbar]:hidden')
    expect(tabsClasses).not.toContain('max-md:[scrollbar-width:none]')
    expect(tabsClasses).not.toContain('max-md:[&::-webkit-scrollbar]:hidden')
    wrapper.unmount()
  })

  it('renders inline quota progress bars for limited members/keys and omits noisy unlimited labels', async () => {
    mockGetTeamMembers.mockResolvedValue([
      {
        id: 1,
        team_id: 1,
        user_id: 10,
        username: 'owner',
        email: 'owner@example.com',
        role: 'owner',
        status: 'active',
        quota_limit: 0,
        quota_used: 0,
        joined_at: '2026-11-28T00:00:00Z',
        created_at: '2026-11-28T00:00:00Z',
        updated_at: '2026-11-28T00:00:00Z',
      },
      {
        id: 2,
        team_id: 1,
        user_id: 11,
        username: 'capped_dev',
        email: 'dev@example.com',
        role: 'member',
        status: 'active',
        quota_limit: 50,
        quota_used: 12.5,
        joined_at: '2026-11-29T00:00:00Z',
        created_at: '2026-11-29T00:00:00Z',
        updated_at: '2026-11-29T00:00:00Z',
      },
    ])
    mockGetTeamAPIKeys.mockResolvedValue({
      items: [
        {
          id: 501,
          user_id: 10,
          team_id: 1,
          key_prefix: 'sub2_team_',
          key_masked: 'sub2_team_****0501',
          name: 'Capped Prod Key',
          group_id: 1,
          status: 'active',
          ip_whitelist: [],
          ip_blacklist: [],
          last_used_at: null,
          last_used_ip: null,
          quota: 100,
          quota_used: 40,
          expires_at: null,
          created_at: '2026-11-30T00:00:00Z',
          updated_at: '2026-11-30T00:00:00Z',
        },
        {
          id: 502,
          user_id: 10,
          team_id: 1,
          key_prefix: 'sub2_team_',
          key_masked: 'sub2_team_****0502',
          name: 'Unlimited Key',
          group_id: 1,
          status: 'active',
          ip_whitelist: [],
          ip_blacklist: [],
          last_used_at: null,
          last_used_ip: null,
          quota: 0,
          quota_used: 0,
          expires_at: null,
          created_at: '2026-11-30T00:00:00Z',
          updated_at: '2026-11-30T00:00:00Z',
        },
      ],
      total: 2,
      page: 1,
      page_size: 20,
      pages: 1,
    })

    const wrapper = mountWorkspace()
    await flushPromises()

    await wrapper.find('[data-testid="tab-members"]').trigger('click')
    await flushPromises()
    const membersPanel = wrapper.get('[data-testid="team-panel-members"]')
    expect(membersPanel.find('[data-testid="team-member-quota-inline"]').exists()).toBe(true)
    expect(membersPanel.get('[data-testid="team-member-quota-inline"]').text()).toContain('12.50 / 50.00 $')
    expect(membersPanel.text()).not.toContain('teams.common.unlimited')

    await wrapper.find('[data-testid="tab-keys"]').trigger('click')
    await flushPromises()
    const keysPanel = wrapper.get('[data-testid="team-panel-keys"]')
    expect(keysPanel.find('[data-testid="team-key-quota-inline"]').exists()).toBe(true)
    expect(keysPanel.get('[data-testid="team-key-quota-inline"]').text()).toContain('40.00 / 100.00 $')
    expect(keysPanel.text()).not.toContain('teams.common.unlimited')
    wrapper.unmount()
  })
})
