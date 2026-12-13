import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { defineComponent, h, nextTick, reactive } from 'vue'
import { createPinia, setActivePinia, type Pinia } from 'pinia'

import KeysView from '@/views/user/KeysView.vue'
import UsageView from '@/views/user/UsageView.vue'
import TeamInviteAcceptView from '@/views/user/TeamInviteAcceptView.vue'
import type { TeamInvitationPreview, TeamMember, TeamSummary } from '@/types/teams'

const {
  listKeys,
  createKey,
  deleteKey,
  deleteMany,
  getPublicSettings,
  getDashboardApiKeysUsage,
  getAvailableGroups,
  getUserGroupRates,
  usageQuery,
  usageGetStats,
  usageGetDashboardModels,
  usageGetDashboardSnapshotV2,
  listMyTeams,
  listTeamAPIKeys,
  getInvitationPreview,
  acceptInvitationByToken,
  showSuccess,
  showError,
  showWarning,
  showInfo,
  routerPush,
  routerReplace,
} = vi.hoisted(() => ({
  listKeys: vi.fn(),
  createKey: vi.fn(),
  deleteKey: vi.fn(),
  deleteMany: vi.fn(),
  getPublicSettings: vi.fn(),
  getDashboardApiKeysUsage: vi.fn(),
  getAvailableGroups: vi.fn(),
  getUserGroupRates: vi.fn(),
  usageQuery: vi.fn(),
  usageGetStats: vi.fn(),
  usageGetDashboardModels: vi.fn(),
  usageGetDashboardSnapshotV2: vi.fn(),
  listMyTeams: vi.fn(),
  listTeamAPIKeys: vi.fn(),
  getInvitationPreview: vi.fn(),
  acceptInvitationByToken: vi.fn(),
  showSuccess: vi.fn(),
  showError: vi.fn(),
  showWarning: vi.fn(),
  showInfo: vi.fn(),
  routerPush: vi.fn().mockResolvedValue(undefined),
  routerReplace: vi.fn().mockResolvedValue(undefined),
}))

const mockRoute = reactive({
  path: '/teams/invite/demo-invite-token-2',
  fullPath: '/teams/invite/demo-invite-token-2',
  params: { token: 'demo-invite-token-2' } as Record<string, string>,
  query: {} as Record<string, string>,
  hash: '',
})

vi.mock('vue-router', async () => {
  const actual = await vi.importActual<typeof import('vue-router')>('vue-router')
  return {
    ...actual,
    useRouter: () => ({
      push: routerPush,
      replace: routerReplace,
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

vi.mock('@/api', () => ({
  keysAPI: {
    list: listKeys,
    create: createKey,
    delete: deleteKey,
    deleteMany,
    getOverview: vi.fn().mockResolvedValue({ items: [], window_hours: 24 }),
    getVerificationFactors: vi.fn().mockResolvedValue({ available_methods: [] }),
  },
  authAPI: {
    getPublicSettings,
  },
  usageAPI: {
    query: usageQuery,
    getStats: usageGetStats,
    getDashboardModels: usageGetDashboardModels,
    getDashboardSnapshotV2: usageGetDashboardSnapshotV2,
    getDashboardApiKeysUsage,
    listMyErrorRequests: vi.fn().mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20, pages: 0 }),
  },
  userGroupsAPI: {
    getAvailable: getAvailableGroups,
    getUserGroupRates,
  },
  endpointsAPI: {
    getCustomEndpoints: vi.fn().mockResolvedValue([]),
  },
  keyRotationGateAPI: {
    getStatus: vi.fn().mockResolvedValue({ pending_key_count: 0 }),
  },
}))

vi.mock('@/api/teams', () => ({
  teamsAPI: {
    listMyTeams,
    listMyInvitations: vi.fn().mockResolvedValue([]),
    listTeamAPIKeys,
    getInvitationPreview,
    acceptInvitationByToken,
  },
}))

vi.mock('@/features/channel-monitor-v2/groupStatusDot', () => ({
  loadGroupStatusClasses: vi.fn().mockResolvedValue({}),
}))

const mockAppSettings = reactive({
  teams_enabled: true,
  allow_user_view_error_requests: false,
})

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    cachedPublicSettings: mockAppSettings,
    showSuccess,
    showError,
    showWarning,
    showInfo,
  }),
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({
    user: { id: 1, email: 'user@example.com', username: 'demo-user' },
    isAuthenticated: true,
  }),
}))

vi.mock('@/stores/onboarding', () => ({
  useOnboardingStore: () => ({
    isCurrentStep: () => false,
    nextStep: vi.fn(),
  }),
}))

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({
    copyToClipboard: vi.fn().mockResolvedValue(true),
  }),
}))

const PassThroughStub = defineComponent({
  setup(_, { slots }) {
    return () => h('div', slots.default?.())
  },
})

const RouterLinkStub = {
  props: ['to'],
  template: '<a :href="to"><slot /></a>',
}

const SelectHarnessStub = defineComponent({
  name: 'SelectHarnessStub',
  props: {
    modelValue: { type: [String, Number, Boolean, Object], default: null },
    options: { type: Array, default: () => [] },
  },
  emits: ['update:modelValue', 'change'],
  setup(props, { emit }) {
    return () =>
      h(
        'select',
        {
          value: props.modelValue == null ? '' : String(props.modelValue),
          onChange: (event: Event) => {
            const raw = (event.target as HTMLSelectElement).value
            const next = raw === '' ? null : Number(raw)
            emit('update:modelValue', next)
            emit('change', next)
          },
        },
        (props.options as Array<{ value: string | number | null; label: string }>).map((opt) =>
          h('option', { value: opt.value == null ? '' : String(opt.value) }, opt.label),
        ),
      )
  },
})

const sampleTeams: TeamSummary[] = [
  {
    id: 7,
    name: 'Core Platform Team',
    description: 'Platform engineering',
    owner_user_id: 1,
    subsite_id: null,
    status: 'active',
    my_role: 'owner',
    my_status: 'active',
    my_quota_limit: 0,
    my_quota_used: 4.5,
    member_count: 3,
    allow_member_key_creation: true,
    balance: 120,
    created_at: '2026-11-28T00:00:00Z',
    updated_at: '2026-11-28T00:00:00Z',
  },
]

describe('R3 Teams Console Adapters & Invite Acceptance', () => {
  let pinia: Pinia

  beforeEach(() => {
    pinia = createPinia()
    setActivePinia(pinia)
    vi.clearAllMocks()
    mockAppSettings.teams_enabled = true
    mockAppSettings.allow_user_view_error_requests = false
    mockRoute.path = '/teams/invite/demo-invite-token-2'
    mockRoute.fullPath = '/teams/invite/demo-invite-token-2'
    mockRoute.params = { token: 'demo-invite-token-2' }
    mockRoute.query = {}

    listMyTeams.mockResolvedValue(sampleTeams)
    listKeys.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20, pages: 0 })
    listTeamAPIKeys.mockResolvedValue({
      items: [
        {
          id: 401,
          user_id: 1,
          team_id: 7,
          key_prefix: 'sub2_mock_',
          key_masked: 'sub2_mock_****0401',
          name: 'Team Prod Key',
          group_id: 1,
          status: 'active',
          ip_whitelist: [],
          ip_blacklist: [],
          last_used_at: null,
          last_used_ip: null,
          quota: 50,
          quota_used: 2,
          expires_at: null,
          created_at: '2026-11-28T00:00:00Z',
          updated_at: '2026-11-28T00:00:00Z',
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    getPublicSettings.mockResolvedValue({})
    getDashboardApiKeysUsage.mockResolvedValue({ stats: {} })
    getAvailableGroups.mockResolvedValue([])
    getUserGroupRates.mockResolvedValue({})

    usageQuery.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20, pages: 0 })
    usageGetStats.mockResolvedValue({
      total_requests: 0,
      total_input_tokens: 0,
      total_output_tokens: 0,
      total_cache_tokens: 0,
      total_tokens: 0,
      total_cost: 0,
      total_actual_cost: 0,
      average_duration_ms: 0,
      endpoints: [],
    })
    usageGetDashboardModels.mockResolvedValue({ models: [] })
    usageGetDashboardSnapshotV2.mockResolvedValue({ trend: [], groups: [] })
  })

  it('KeysView switches to team scope and calls teamsAPI.listTeamAPIKeys', async () => {
    const wrapper = mount(KeysView, {
      global: {
        plugins: [pinia],
        stubs: {
          AppLayout: PassThroughStub,
          TablePageLayout: {
            template: '<div><slot name="filters" /><slot name="actions" /><slot name="table" /><slot name="pagination" /></div>',
          },
          UserPageHeader: {
            template: '<div><slot name="badge" /><slot name="actions" /><slot /></div>',
          },
          TwoFactorSuggestionBanner: true,
          EndpointPopover: true,
          SearchInput: true,
          DataTable: {
            props: ['data'],
            template: '<div data-test="keys-table"><span v-for="r in data" :key="r.id">{{ r.name }}</span></div>',
          },
          Pagination: true,
          BaseDialog: true,
          ConfirmDialog: true,
          KeyUsageDialog: true,
          UseKeyModal: true,
          ApiKeySecretDialog: true,
          RevealApiKeyDialog: true,
          CcsImportModal: true,
          EphemeralKeyBanner: true,
          BulkEditKeysModal: true,
          Select: SelectHarnessStub,
          RouterLink: RouterLinkStub,
          UIcon: true,
          UButton: {
            props: ['to'],
            template: '<a v-if="to" :href="to"><slot /></a><button v-else type="button"><slot /></button>',
          },
          UBadge: PassThroughStub,
          Teleport: true,
        },
      },
    })
    await flushPromises()
    await nextTick()

    expect(listKeys).toHaveBeenCalled()
    const scopeStrip = wrapper.get('[data-test="keys-team-scope-strip"]')
    const searchStub = wrapper.get('search-input-stub')
    expect(scopeStrip.element.parentElement).toBe(searchStub.element.parentElement)

    const scopeSelect = wrapper.get('[data-test="keys-team-scope-strip"] select')
    await scopeSelect.setValue('7')
    await flushPromises()
    await nextTick()

    expect(listTeamAPIKeys).toHaveBeenCalledWith(
      7,
      expect.objectContaining({ page: 1 }),
    )
    expect(wrapper.text()).toContain('Team Prod Key')
    const openTeamBtn = wrapper.get('[data-test="keys-open-team-workspace"]')
    expect(scopeStrip.element.parentElement?.contains(openTeamBtn.element)).toBe(true)
    expect(wrapper.find('[data-tour="keys-create-btn"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('KeysView keeps team scope read-only, shows unavailable usage as placeholder, and clears stale rows on failed switch', async () => {
    listKeys.mockResolvedValueOnce({
      items: [
        {
          id: 10,
          user_id: 1,
          key_prefix: 'sub2_pers_',
          key_masked: 'sub2_pers_****0010',
          name: 'Personal Key Ten',
          group_id: 1,
          status: 'active',
          ip_whitelist: [],
          ip_blacklist: [],
          last_used_at: null,
          last_used_ip: null,
          quota: 0,
          quota_used: 0,
          expires_at: null,
          created_at: '2026-11-28T00:00:00Z',
          updated_at: '2026-11-28T00:00:00Z',
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })

    const RichDataTableStub = defineComponent({
      props: {
        data: { type: Array, default: () => [] },
      },
      setup(props, { slots }) {
        return () =>
          h(
            'div',
            { 'data-test': 'keys-table' },
            (props.data as Array<Record<string, unknown>>).map((row) =>
              h('div', { key: String(row.id) }, [
                slots['cell-name']?.({ row, value: row.name }),
                slots['cell-usage']?.({ row }),
                slots['cell-overview']?.({ row }),
                slots['cell-actions']?.({ row }),
              ]),
            ),
          )
      },
    })

    const wrapper = mount(KeysView, {
      global: {
        plugins: [pinia],
        stubs: {
          AppLayout: PassThroughStub,
          TablePageLayout: {
            template: '<div><slot name="filters" /><slot name="actions" /><slot name="table" /><slot name="pagination" /></div>',
          },
          UserPageHeader: {
            template: '<div><slot name="badge" /><slot name="actions" /><slot /></div>',
          },
          TwoFactorSuggestionBanner: true,
          EndpointPopover: true,
          SearchInput: true,
          DataTable: RichDataTableStub,
          Pagination: true,
          BaseDialog: true,
          ConfirmDialog: true,
          KeyUsageDialog: true,
          UseKeyModal: true,
          ApiKeySecretDialog: true,
          RevealApiKeyDialog: true,
          CcsImportModal: true,
          EphemeralKeyBanner: true,
          BulkEditKeysModal: true,
          Select: SelectHarnessStub,
          RouterLink: RouterLinkStub,
          UIcon: true,
          UButton: {
            props: ['to'],
            template: '<a v-if="to" :href="to"><slot /></a><button v-else type="button"><slot /></button>',
          },
          UBadge: PassThroughStub,
          Teleport: true,
        },
      },
    })
    await flushPromises()
    await nextTick()

    expect(wrapper.text()).toContain('Personal Key Ten')

    // Switch to team scope: succeeds and renders read-only actions + '—' usage placeholders
    const scopeSelect = wrapper.get('[data-test="keys-team-scope-strip"] select')
    await scopeSelect.setValue('7')
    await flushPromises()
    await nextTick()

    expect(wrapper.find('[data-test="key-usage-today"]').text()).toBe('—')
    expect(wrapper.find('[data-test="key-overview-calls"]').text()).toBe('—')
    expect(wrapper.find('[data-test="team-key-open-workspace"]').exists()).toBe(true)
    expect(wrapper.find('[data-test="key-usage-details"]').exists()).toBe(false)

    // Switch back to personal with a populated row, then fail team switch: must clear personal rows instead of retaining them
    listKeys.mockResolvedValueOnce({
      items: [
        {
          id: 10,
          user_id: 1,
          key_prefix: 'sub2_pers_',
          key_masked: 'sub2_pers_****0010',
          name: 'Personal Key Ten',
          group_id: 1,
          status: 'active',
          ip_whitelist: [],
          ip_blacklist: [],
          last_used_at: null,
          last_used_ip: null,
          quota: 0,
          quota_used: 0,
          expires_at: null,
          created_at: '2026-11-28T00:00:00Z',
          updated_at: '2026-11-28T00:00:00Z',
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    await scopeSelect.setValue('')
    await flushPromises()
    expect(wrapper.text()).toContain('Personal Key Ten')

    listTeamAPIKeys.mockRejectedValueOnce(new Error('team keys failed'))
    await scopeSelect.setValue('7')
    await flushPromises()
    await nextTick()

    expect(showError).toHaveBeenCalledWith('keys.failedToLoad')
    expect(wrapper.find('[data-test="key-count"]').text()).toBe('0')
    expect(wrapper.find('[data-test="keys-table"]').text()).not.toContain('Personal Key Ten')
    wrapper.unmount()
  })

  it('UsageView hides team scope selector on the errors tab', async () => {
    mockAppSettings.allow_user_view_error_requests = true
    const wrapper = mount(UsageView, {
      global: {
        plugins: [pinia],
        stubs: {
          AppLayout: PassThroughStub,
          UserPageHeader: PassThroughStub,
          Pagination: true,
          DateRangePicker: true,
          UsageStatsCards: true,
          UsageTable: true,
          UserErrorRequestsTable: true,
          InflightUsagePanel: true,
          ModelDistributionChart: true,
          GroupDistributionChart: true,
          EndpointDistributionChart: true,
          TokenUsageTrend: true,
          Select: SelectHarnessStub,
          UIcon: true,
          UCard: PassThroughStub,
          UFormField: PassThroughStub,
          UInput: true,
          UButton: { template: '<button type="button"><slot /></button>' },
        },
      },
    })
    await flushPromises()
    expect(wrapper.find('[data-test="usage-team-scope"]').exists()).toBe(true)

    const tabs = wrapper.findAll('button[role="tab"]')
    expect(tabs.length).toBeGreaterThanOrEqual(2)
    await tabs[1].trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-test="usage-team-scope"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('UsageView passes team_id when selecting a team scope', async () => {
    const wrapper = mount(UsageView, {
      global: {
        plugins: [pinia],
        stubs: {
          AppLayout: PassThroughStub,
          UserPageHeader: PassThroughStub,
          Pagination: true,
          DateRangePicker: true,
          UsageStatsCards: true,
          UsageTable: true,
          UserErrorRequestsTable: true,
          InflightUsagePanel: true,
          ModelDistributionChart: true,
          GroupDistributionChart: true,
          EndpointDistributionChart: true,
          TokenUsageTrend: true,
          Select: SelectHarnessStub,
          UIcon: true,
          UCard: PassThroughStub,
          UFormField: PassThroughStub,
          UInput: true,
          UButton: { template: '<button type="button"><slot /></button>' },
        },
      },
    })
    await flushPromises()
    await nextTick()

    expect(wrapper.find('[data-test="usage-team-scope"]').exists()).toBe(true)
    usageQuery.mockClear()
    usageGetStats.mockClear()
    usageGetDashboardModels.mockClear()
    usageGetDashboardSnapshotV2.mockClear()

    const teamSelect = wrapper.get('[data-test="usage-team-scope"] select')
    await teamSelect.setValue('7')
    await flushPromises()
    await nextTick()

    expect(usageQuery).toHaveBeenLastCalledWith(
      expect.objectContaining({ team_id: 7, page: 1 }),
      expect.anything(),
    )
    expect(usageGetStats).toHaveBeenCalledWith(expect.objectContaining({ team_id: 7 }))
    expect(usageGetDashboardModels).toHaveBeenCalledWith(expect.objectContaining({ team_id: 7 }))
    expect(usageGetDashboardSnapshotV2).toHaveBeenCalledWith(expect.objectContaining({ team_id: 7 }))
    wrapper.unmount()
  })

  it('TeamInviteAcceptView previews and accepts an invitation token', async () => {
    const preview: TeamInvitationPreview = {
      team_id: 2,
      team_name: 'Model Evaluation Lab',
      team_description: 'Benchmark workspace',
      team_status: 'active',
      role: 'admin',
      invite_type: 'direct',
      inviter_name: 'alice',
      expires_at: '2026-12-05T00:00:00Z',
      valid: true,
      already_member: false,
    }
    const joined: TeamMember = {
      id: 210,
      team_id: 2,
      user_id: 1,
      username: 'demo-user',
      role: 'admin',
      status: 'active',
      joined_at: '2026-11-30T00:00:00Z',
      created_at: '2026-11-30T00:00:00Z',
      updated_at: '2026-11-30T00:00:00Z',
    }
    getInvitationPreview.mockResolvedValue(preview)
    acceptInvitationByToken.mockResolvedValue(joined)

    const wrapper = mount(TeamInviteAcceptView, {
      global: {
        plugins: [pinia],
        stubs: {
          AppLayout: PassThroughStub,
          AuthLayout: PassThroughStub,
          RouterLink: RouterLinkStub,
        },
      },
    })
    await flushPromises()

    expect(getInvitationPreview).toHaveBeenCalledWith('demo-invite-token-2')
    expect(wrapper.find('[data-testid="invite-preview-card"]').text()).toContain('Model Evaluation Lab')

    await wrapper.get('[data-testid="accept-invite-btn"]').trigger('click')
    await flushPromises()

    expect(acceptInvitationByToken).toHaveBeenCalledWith('demo-invite-token-2')
    expect(showSuccess).toHaveBeenCalledWith('teams.invitePage.joinedSuccess')
    expect(routerPush).toHaveBeenCalledWith('/teams/2')
    wrapper.unmount()
  })

  it('TeamInviteAcceptView reloads preview when route token changes', async () => {
    getInvitationPreview
      .mockResolvedValueOnce({
        team_id: 2,
        team_name: 'First Team',
        team_description: '',
        team_status: 'active',
        role: 'member',
        invite_type: 'link',
        inviter_name: 'alice',
        expires_at: '2026-12-05T00:00:00Z',
        valid: true,
        already_member: false,
      })
      .mockResolvedValueOnce({
        team_id: 3,
        team_name: 'Second Team',
        team_description: '',
        team_status: 'active',
        role: 'admin',
        invite_type: 'direct',
        inviter_name: 'bob',
        expires_at: '2026-12-05T00:00:00Z',
        valid: true,
        already_member: false,
      })
    acceptInvitationByToken.mockResolvedValue({
      id: 211,
      team_id: 3,
      user_id: 1,
      username: 'demo-user',
      role: 'admin',
      status: 'active',
      joined_at: '2026-11-30T00:00:00Z',
      created_at: '2026-11-30T00:00:00Z',
      updated_at: '2026-11-30T00:00:00Z',
    })

    const wrapper = mount(TeamInviteAcceptView, {
      global: {
        plugins: [pinia],
        stubs: {
          AppLayout: PassThroughStub,
          AuthLayout: PassThroughStub,
          RouterLink: RouterLinkStub,
        },
      },
    })
    await flushPromises()
    expect(wrapper.find('[data-testid="invite-preview-card"]').text()).toContain('First Team')

    mockRoute.params.token = 'demo-invite-token-3'
    await nextTick()
    await flushPromises()
    await nextTick()

    expect(getInvitationPreview).toHaveBeenCalledWith('demo-invite-token-3')
    expect(wrapper.find('[data-testid="invite-preview-card"]').text()).toContain('Second Team')

    await wrapper.get('[data-testid="accept-invite-btn"]').trigger('click')
    await flushPromises()
    expect(acceptInvitationByToken).toHaveBeenCalledWith('demo-invite-token-3')
    wrapper.unmount()
  })

  it('TeamInviteAcceptView scopes accept errors, active team updates, and navigation to the initiating visit', async () => {
    const previewA: TeamInvitationPreview = {
      team_id: 2,
      team_name: 'Alpha Lab',
      team_description: '',
      team_status: 'active',
      role: 'member',
      invite_type: 'link',
      inviter_name: 'alice',
      expires_at: '2026-12-05T00:00:00Z',
      valid: true,
      already_member: false,
    }
    const previewB: TeamInvitationPreview = {
      team_id: 3,
      team_name: 'Beta Lab',
      team_description: '',
      team_status: 'active',
      role: 'admin',
      invite_type: 'direct',
      inviter_name: 'bob',
      expires_at: '2026-12-05T00:00:00Z',
      valid: true,
      already_member: false,
    }
    getInvitationPreview
      .mockResolvedValueOnce(previewA)
      .mockResolvedValueOnce(previewB)
      .mockResolvedValueOnce(previewA)
      .mockResolvedValueOnce(previewB)

    let rejectAcceptA!: (err: Error) => void
    acceptInvitationByToken.mockImplementationOnce(
      () =>
        new Promise<TeamMember>((_, reject) => {
          rejectAcceptA = reject
        }),
    )

    const wrapper = mount(TeamInviteAcceptView, {
      global: {
        plugins: [pinia],
        stubs: {
          AppLayout: PassThroughStub,
          AuthLayout: PassThroughStub,
          RouterLink: RouterLinkStub,
        },
      },
    })
    await flushPromises()

    await wrapper.get('[data-testid="accept-invite-btn"]').trigger('click')

    mockRoute.params.token = 'demo-invite-token-3'
    await nextTick()
    await flushPromises()
    expect(wrapper.find('[data-testid="invite-preview-card"]').text()).toContain('Beta Lab')

    rejectAcceptA(new Error('invite A expired'))
    await flushPromises()
    expect(wrapper.find('[data-testid="invite-accept-error"]').exists()).toBe(false)
    expect(showError).not.toHaveBeenCalled()

    let resolveAcceptA2!: (member: TeamMember) => void
    acceptInvitationByToken.mockImplementationOnce(
      () =>
        new Promise<TeamMember>((resolve) => {
          resolveAcceptA2 = resolve
        }),
    )

    mockRoute.params.token = 'demo-invite-token-2'
    await nextTick()
    await flushPromises()
    await wrapper.get('[data-testid="accept-invite-btn"]').trigger('click')

    mockRoute.params.token = 'demo-invite-token-3'
    await nextTick()
    await flushPromises()

    listMyTeams.mockClear()
    resolveAcceptA2({
      id: 210,
      team_id: 2,
      user_id: 1,
      username: 'demo-user',
      role: 'member',
      status: 'active',
      joined_at: '2026-11-30T00:00:00Z',
      created_at: '2026-11-30T00:00:00Z',
      updated_at: '2026-11-30T00:00:00Z',
    })
    await flushPromises()

    expect(listMyTeams).toHaveBeenCalledTimes(1)
    expect(routerPush).not.toHaveBeenCalled()
    expect(showSuccess).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('KeysView skips personal create insert and delete/bulk-delete rollbacks after switching to team scope', async () => {
    const personalKey10 = {
      id: 10,
      user_id: 1,
      key_prefix: 'sub2_pers_',
      key_masked: 'sub2_pers_****0010',
      name: 'Personal Key Ten',
      group_id: null,
      status: 'active',
      ip_whitelist: [],
      ip_blacklist: [],
      last_used_at: null,
      last_used_ip: null,
      quota: 0,
      quota_used: 0,
      expires_at: null,
      created_at: '2026-11-28T00:00:00Z',
      updated_at: '2026-11-28T00:00:00Z',
    }
    const personalKey11 = {
      ...personalKey10,
      id: 11,
      key_masked: 'sub2_pers_****0011',
      name: 'Personal Key Eleven',
    }

    listKeys.mockResolvedValue({
      items: [personalKey10, personalKey11],
      total: 2,
      page: 1,
      page_size: 20,
      pages: 1,
    })

    let resolveCreate!: (value: unknown) => void
    createKey.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveCreate = resolve
        }),
    )

    let rejectDelete!: (err: Error) => void
    deleteKey.mockImplementationOnce(
      () =>
        new Promise((_, reject) => {
          rejectDelete = reject
        }),
    )

    let rejectBulkDelete!: (err: Error) => void
    deleteMany.mockImplementationOnce(
      () =>
        new Promise((_, reject) => {
          rejectBulkDelete = reject
        }),
    )

    const InteractiveTableStub = defineComponent({
      props: {
        data: { type: Array, default: () => [] },
        selectable: { type: Boolean, default: false },
      },
      emits: ['update:selectedKeys'],
      setup(props, { slots, emit }) {
        return () =>
          h('div', { 'data-test': 'keys-table' }, [
            props.selectable
              ? h(
                  'button',
                  {
                    type: 'button',
                    'data-test': 'select-all-keys',
                    onClick: () =>
                      emit(
                        'update:selectedKeys',
                        (props.data as Array<{ id: number }>).map((row) => row.id),
                      ),
                  },
                  'select-all',
                )
              : null,
            ...(props.data as Array<Record<string, unknown>>).map((row) =>
              h('div', { key: String(row.id) }, [
                slots['cell-name']?.({ row, value: row.name }),
                slots['cell-actions']?.({ row }),
              ]),
            ),
          ])
      },
    })

    const BaseDialogStub = defineComponent({
      props: { show: { type: Boolean, default: false } },
      emits: ['close'],
      setup(props, { slots }) {
        return () =>
          props.show
            ? h('div', { class: 'base-dialog-stub' }, [slots.default?.(), slots.footer?.()])
            : null
      },
    })

    const ConfirmDialogStub = defineComponent({
      props: { show: { type: Boolean, default: false } },
      emits: ['confirm', 'cancel'],
      setup(props, { emit }) {
        return () =>
          props.show
            ? h(
                'button',
                { type: 'button', 'data-test': 'confirm-dialog-ok', onClick: () => emit('confirm') },
                'confirm',
              )
            : null
      },
    })

    const UInputStub = defineComponent({
      props: { modelValue: { type: [String, Number], default: '' } },
      emits: ['update:modelValue'],
      setup(props, { attrs, emit }) {
        return () =>
          h('input', {
            ...attrs,
            value: props.modelValue ?? '',
            onInput: (e: Event) => emit('update:modelValue', (e.target as HTMLInputElement).value),
          })
      },
    })

    const wrapper = mount(KeysView, {
      global: {
        plugins: [pinia],
        stubs: {
          AppLayout: PassThroughStub,
          TablePageLayout: {
            template: '<div><slot name="filters" /><slot name="actions" /><slot name="table" /><slot name="pagination" /></div>',
          },
          UserPageHeader: {
            template: '<div><slot name="badge" /><slot name="actions" /><slot /></div>',
          },
          TwoFactorSuggestionBanner: true,
          EndpointPopover: true,
          SearchInput: true,
          DataTable: InteractiveTableStub,
          Pagination: true,
          BaseDialog: BaseDialogStub,
          ConfirmDialog: ConfirmDialogStub,
          KeyUsageDialog: true,
          UseKeyModal: true,
          ApiKeySecretDialog: true,
          RevealApiKeyDialog: true,
          CcsImportModal: true,
          EphemeralKeyBanner: true,
          BulkEditKeysModal: true,
          QuietStepHead: true,
          KeyFactorVerification: true,
          GroupOptionItem: true,
          GroupRateSignals: true,
          PlatformIcon: true,
          Toggle: true,
          USwitch: true,
          UFormField: PassThroughStub,
          UInput: UInputStub,
          UTextarea: UInputStub,
          Select: SelectHarnessStub,
          RouterLink: RouterLinkStub,
          UIcon: true,
          UButton: {
            props: ['to', 'type', 'form'],
            template: '<a v-if="to" :href="to"><slot /></a><button v-else :type="type || \'button\'" :form="form"><slot /></button>',
          },
          UBadge: PassThroughStub,
          Teleport: true,
        },
      },
    })
    await flushPromises()
    await nextTick()

    const scopeSelect = wrapper.get('[data-test="keys-team-scope-strip"] select')

    // 1. Personal create in-flight -> switch to team scope -> create resolves without polluting team table/total
    await wrapper.get('[data-tour="keys-create-btn"]').trigger('click')
    await wrapper.get('[data-tour="key-form-name"]').setValue('Personal Late Key')
    await wrapper.get('#key-form').trigger('submit')

    await scopeSelect.setValue('7')
    await flushPromises()
    await nextTick()

    resolveCreate({
      ...personalKey10,
      id: 901,
      name: 'Personal Late Key',
      key: 'test-key-must-not-leak-0901',
    })
    await flushPromises()
    await nextTick()

    expect(wrapper.find('[data-test="key-count"]').text()).toBe('1')
    expect(wrapper.find('[data-test="keys-table"]').text()).toContain('Team Prod Key')
    expect(wrapper.find('[data-test="keys-table"]').text()).not.toContain('Personal Late Key')

    // 2. Switch back to personal -> start single delete -> switch to team -> delete fails without restoring personal key
    await scopeSelect.setValue('')
    await flushPromises()
    await nextTick()

    await wrapper.get('.key-row-action--danger').trigger('click')
    await wrapper.get('[data-test="confirm-dialog-ok"]').trigger('click')

    await scopeSelect.setValue('7')
    await flushPromises()
    await nextTick()

    rejectDelete(new Error('delete failed'))
    await flushPromises()
    await nextTick()

    expect(wrapper.find('[data-test="key-count"]').text()).toBe('1')
    expect(wrapper.find('[data-test="keys-table"]').text()).not.toContain('Personal Key Ten')

    // 3. Switch back to personal -> start bulk delete -> switch to team -> bulk delete fails without restoring personal keys
    await scopeSelect.setValue('')
    await flushPromises()
    await nextTick()

    await wrapper.get('[data-test="select-all-keys"]').trigger('click')
    await wrapper.get('[data-test="keys-bulk-delete"]').trigger('click')
    await wrapper.get('[data-test="confirm-dialog-ok"]').trigger('click')

    await scopeSelect.setValue('7')
    await flushPromises()
    await nextTick()

    rejectBulkDelete(new Error('bulk delete failed'))
    await flushPromises()
    await nextTick()

    expect(wrapper.find('[data-test="key-count"]').text()).toBe('1')
    expect(wrapper.find('[data-test="keys-table"]').text()).not.toContain('Personal Key Ten')
    expect(wrapper.find('[data-test="keys-table"]').text()).not.toContain('Personal Key Eleven')
    wrapper.unmount()
  })
})
