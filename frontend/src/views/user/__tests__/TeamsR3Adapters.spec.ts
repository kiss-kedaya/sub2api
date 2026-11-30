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

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    cachedPublicSettings: {
      teams_enabled: true,
      allow_user_view_error_requests: false,
    },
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
  name: 'Select',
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
          UserPageHeader: PassThroughStub,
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
    expect(wrapper.find('[data-test="keys-team-scope-strip"]').exists()).toBe(true)

    const scopeSelect = wrapper.get('[data-test="keys-team-scope-strip"] select')
    await scopeSelect.setValue('7')
    await flushPromises()
    await nextTick()

    expect(listTeamAPIKeys).toHaveBeenCalledWith(
      7,
      expect.objectContaining({ page: 1 }),
    )
    expect(wrapper.text()).toContain('Team Prod Key')
    expect(wrapper.find('[data-test="keys-open-team-workspace"]').exists()).toBe(true)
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
})
