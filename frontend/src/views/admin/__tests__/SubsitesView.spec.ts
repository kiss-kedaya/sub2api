import { flushPromises, mount } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import SubsitesView from '@/views/admin/SubsitesView.vue'

const { apiMock, searchUsersMock, showSuccessMock, showErrorMock } = vi.hoisted(() => ({
  apiMock: {
    getConfig: vi.fn(),
    updateConfig: vi.fn(),
    list: vi.fn(),
    getById: vi.fn(),
    create: vi.fn(),
    approve: vi.fn(),
    suspend: vi.fn(),
    resume: vi.fn(),
    close: vi.fn(),
    updatePolicy: vi.fn(),
    activateDomain: vi.fn(),
    disableDomain: vi.fn(),
    deleteDomain: vi.fn(),
    listDistributableGroups: vi.fn(),
    updateDistributableGroup: vi.fn(),
    batchUpdateDistributableGroups: vi.fn(),
    listLedger: vi.fn(),
    listAuditLogs: vi.fn(),
    listApplications: vi.fn(),
    approveApplication: vi.fn(),
    rejectApplication: vi.fn(),
    closeApplication: vi.fn(),
    getSecurityStatus: vi.fn(),
    resetSecurity: vi.fn(),
    listSelfOperatedGroups: vi.fn(),
    updateSelfOperatedGroupStatus: vi.fn(),
    listSelfOperatedAccounts: vi.fn(),
    updateSelfOperatedAccountStatus: vi.fn(),
  },
  searchUsersMock: vi.fn(),
  showSuccessMock: vi.fn(),
  showErrorMock: vi.fn(),
}))

vi.mock('vue-i18n', () => ({
  createI18n: () => ({
    global: {
      t: (key: string, params?: Record<string, unknown>) =>
        key === 'admin.subsites.securityDialog.lastResetReason'
          ? `${key}:${String(params?.reason ?? '')}`
          : key,
      locale: { value: 'zh' },
    },
  }),
  useI18n: () => ({
    t: (key: string, params?: Record<string, unknown>) =>
      key === 'admin.subsites.securityDialog.lastResetReason'
        ? `${key}:${String(params?.reason ?? '')}`
        : key,
  }),
}))

vi.mock('@/stores', () => ({
  useAppStore: () => ({
    showSuccess: (...args: unknown[]) => showSuccessMock(...args),
    showError: (...args: unknown[]) => showErrorMock(...args),
  }),
}))

vi.mock('@/api/admin/subsites', () => ({
  default: apiMock,
  subsitesAPI: apiMock,
}))

vi.mock('@/api/admin/usage', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/admin/usage')>()
  return {
    ...actual,
    searchUsers: (...args: unknown[]) => searchUsersMock(...args),
    default: {
      ...actual.default,
      searchUsers: (...args: unknown[]) => searchUsersMock(...args),
    },
  }
})

function mountAdminView() {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/', component: { template: '<div />' } },
      { path: '/admin/subsites', component: { template: '<div />' } },
      { path: '/admin/dashboard', component: { template: '<div />' } },
    ],
  })
  return mount(SubsitesView, {
    global: {
      plugins: [router],
      stubs: {
        AppLayout: { template: '<div><slot /></div>' },
        PageToolbar: { template: '<div><slot name="left" /><slot name="right" /></div>' },
        AdminPageHeader: {
          props: ['title', 'description'],
          template: '<header><h1>{{ title }}</h1><slot name="actions" /></header>',
        },
        BaseDialog: {
          props: ['show', 'title'],
          emits: ['close'],
          template: '<div v-if="show" data-testid="base-dialog"><h3>{{ title }}</h3><button type="button" data-testid="base-dialog-close" @click="$emit(\'close\')">close</button><slot /><slot name="footer" /></div>',
        },
        ConfirmDialog: {
          props: ['show'],
          emits: ['confirm', 'cancel'],
          template: '<div v-if="show" data-testid="confirm-dialog"><button data-testid="confirm-yes" @click="$emit(\'confirm\')">yes</button><button data-testid="confirm-no" @click="$emit(\'cancel\')">no</button></div>',
        },
        Select: {
          props: ['modelValue', 'options'],
          emits: ['update:modelValue'],
          template: '<div class="select-stub" />',
        },
      },
    },
  })
}

async function clickAdminTab(wrapper: ReturnType<typeof mountAdminView>, label: string) {
  const tab = wrapper.findAll('[role="tab"]').find((el) => el.text().includes(label))
  expect(tab, `expected tab "${label}" to exist`).toBeTruthy()
  await tab!.trigger('mousedown', { button: 0 })
  await tab!.trigger('click')
  await flushPromises()
}

describe('Admin SubsitesView', () => {
  beforeEach(() => {
    Object.values(apiMock).forEach((fn) => fn.mockReset())
    searchUsersMock.mockReset()
    searchUsersMock.mockResolvedValue([])
    showSuccessMock.mockReset()
    showErrorMock.mockReset()

    apiMock.getConfig.mockResolvedValue({
      cname_target: 'cname.example.test',
      db_cname_target: 'cname.example.test',
      env_cname_target: '',
    })
    apiMock.updateConfig.mockResolvedValue({
      cname_target: 'edge.example.test',
      db_cname_target: 'edge.example.test',
      env_cname_target: '',
    })

    apiMock.list.mockResolvedValue({
      items: [
        {
          id: 101,
          owner_user_id: 900001,
          owner_email: 'owner1@example.test',
          owner_username: 'Owner 1',
          status: 'active',
          site_name: 'Partner Alpha',
          rebate_mode: 'spread_only',
          max_markup_ratio: 3,
          commission_freeze_days: 7,
          domains: [
            {
              id: 201,
              subsite_id: 101,
              domain: 'alpha.example.test',
              verify_token: 'tok-201',
              cert_status: 'pending_cert',
              is_primary: true,
              status: 'dns_verified',
              created_at: '2026-10-01T00:00:00Z',
              updated_at: '2026-10-01T00:00:00Z',
            },
          ],
          downstream_users_count: 5,
          available_commission: 12,
          frozen_commission: 4,
          total_earned: 40,
          debt_balance: 0,
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-01T00:00:00Z',
        },
        {
          id: 102,
          owner_user_id: 900002,
          owner_email: 'owner2@example.test',
          owner_username: 'Owner 2',
          status: 'pending',
          site_name: 'Partner Beta',
          rebate_mode: 'spread_only',
          max_markup_ratio: 2.5,
          commission_freeze_days: 7,
          domains: [],
          downstream_users_count: 0,
          available_commission: 0,
          frozen_commission: 0,
          total_earned: 0,
          debt_balance: 0,
          created_at: '2026-10-02T00:00:00Z',
          updated_at: '2026-10-02T00:00:00Z',
        },
      ],
      total: 2,
      page: 1,
      page_size: 20,
      pages: 1,
    })

    apiMock.listDistributableGroups.mockResolvedValue([
      {
        group_id: 1,
        group_name: 'Claude Core',
        platform: 'anthropic',
        status: 'active',
        rate_multiplier: 1.0,
        subsite_distributable: true,
        subsite_min_rate_multiplier: 1.1,
        effective_floor_rate: 1.1,
      },
    ])
    apiMock.listLedger.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20, pages: 1 })
    apiMock.listAuditLogs.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20, pages: 1 })
    apiMock.listApplications.mockResolvedValue({
      items: [
        {
          id: 3003,
          user_id: 900303,
          user_email: 'nebula@example.test',
          user_username: 'NebulaUser',
          site_name: 'Nebula Relay',
          apply_reason: 'Dedicated enterprise relay deployment plan',
          status: 'pending',
          qualification_type: 'balance_fee',
          threshold_snapshot: 1000,
          total_recharged_snapshot: 240,
          fee_amount: 188,
          created_at: '2026-11-29T08:00:00Z',
          updated_at: '2026-11-29T08:00:00Z',
        },
        {
          id: 3004,
          user_id: 900304,
          user_email: 'free@example.test',
          user_username: 'FreeUser',
          site_name: 'Free Tier Subsite',
          apply_reason: 'Met 1000 recharge threshold',
          status: 'pending',
          qualification_type: 'cumulative_recharge',
          threshold_snapshot: 1000,
          total_recharged_snapshot: 1500,
          fee_amount: 0,
          created_at: '2026-11-29T09:00:00Z',
          updated_at: '2026-11-29T09:00:00Z',
        },
      ],
      total: 2,
      page: 1,
      page_size: 20,
      pages: 1,
    })
  })

  it('approves pending subsite, activates domain, updates policy, and suspends with reason', async () => {
    apiMock.approve.mockResolvedValue({ id: 102, status: 'active' })
    apiMock.activateDomain.mockResolvedValue({ id: 201, status: 'active', cert_status: 'active' })
    apiMock.updatePolicy.mockResolvedValue({ id: 101 })
    apiMock.suspend.mockResolvedValue({ id: 101, status: 'suspended' })

    const wrapper = mountAdminView()
    await flushPromises()

    await wrapper.get('[data-testid="approve-subsite-102"]').trigger('click')
    await flushPromises()
    expect(apiMock.approve).toHaveBeenCalledWith(102)

    await wrapper.get('[data-testid="domains-subsite-101"]').trigger('click')
    await wrapper.get('[data-testid="admin-activate-domain-201"]').trigger('click')
    await flushPromises()
    expect(apiMock.activateDomain).toHaveBeenCalledWith(101, 201)

    await wrapper.get('[data-testid="policy-subsite-101"]').trigger('click')
    expect(wrapper.find('[data-testid="policy-max-markup-input"]').exists()).toBe(false)
    await wrapper.get('[data-testid="policy-freeze-days-input"]').setValue('10')
    await wrapper.get('#admin-subsite-policy-form').trigger('submit')
    await flushPromises()
    expect(apiMock.updatePolicy).toHaveBeenCalledWith(101, expect.objectContaining({ commission_freeze_days: 10 }))
    expect(apiMock.updatePolicy.mock.calls[0][1]).not.toHaveProperty('max_markup_ratio')

    await wrapper.get('[data-testid="suspend-subsite-101"]').trigger('click')
    await wrapper.get('[data-testid="suspend-reason-input"]').setValue('Policy violation')
    await wrapper.get('#admin-suspend-subsite-form').trigger('submit')
    await flushPromises()
    expect(apiMock.suspend).toHaveBeenCalledWith(101, { reason: 'Policy violation' })
    wrapper.unmount()
  })

  it('saves distributable group floor rate and rejects non-positive floor override', async () => {
    apiMock.updateDistributableGroup.mockResolvedValue({
      group_id: 1,
      subsite_distributable: true,
      subsite_min_rate_multiplier: 1.25,
      effective_floor_rate: 1.25,
    })

    const wrapper = mountAdminView()
    await flushPromises()

    await clickAdminTab(wrapper, 'admin.subsites.tabs.groups')

    await wrapper.get('[data-testid="group-floor-input-1"]').setValue('0')
    await wrapper.get('[data-testid="save-distributable-group-1"]').trigger('click')
    expect(apiMock.updateDistributableGroup).not.toHaveBeenCalled()
    expect(showErrorMock).toHaveBeenCalledWith('admin.subsites.groups.invalidFloor')

    await wrapper.get('[data-testid="group-floor-input-1"]').setValue('1.25')
    await wrapper.get('[data-testid="save-distributable-group-1"]').trigger('click')
    await flushPromises()
    expect(apiMock.updateDistributableGroup).toHaveBeenCalledWith(1, {
      subsite_distributable: true,
      subsite_min_rate_multiplier: 1.25,
    })

    // One-click quick apply enables all groups and resets floor overrides after confirm dialog
    apiMock.batchUpdateDistributableGroups.mockResolvedValue({
      items: [
        {
          group_id: 1,
          group_name: 'Claude Pro',
          platform: 'anthropic',
          status: 'active',
          rate_multiplier: 1.0,
          subsite_distributable: true,
          subsite_min_rate_multiplier: null,
          effective_floor_rate: 1.0,
        },
      ],
      updated_count: 1,
    })
    await wrapper.get('[data-testid="admin-quick-apply-groups-btn"]').trigger('click')
    expect(wrapper.find('[data-testid="confirm-dialog"]').exists()).toBe(true)
    await wrapper.get('[data-testid="confirm-no"]').trigger('click')
    expect(apiMock.batchUpdateDistributableGroups).not.toHaveBeenCalled()

    await wrapper.get('[data-testid="admin-quick-apply-groups-btn"]').trigger('click')
    await wrapper.get('[data-testid="confirm-yes"]').trigger('click')
    await flushPromises()
    expect(apiMock.batchUpdateDistributableGroups).toHaveBeenCalledWith([
      {
        group_id: 1,
        subsite_distributable: true,
        subsite_min_rate_multiplier: null,
      },
    ])

    // Editing a row reveals Save Modified button and submits only dirty rows via batch endpoint after confirm
    await wrapper.get('[data-testid="group-floor-input-1"]').setValue('1.35')
    expect(wrapper.find('[data-testid="admin-save-dirty-groups-btn"]').exists()).toBe(true)
    await wrapper.get('[data-testid="admin-save-dirty-groups-btn"]').trigger('click')
    await wrapper.get('[data-testid="confirm-yes"]').trigger('click')
    await flushPromises()
    expect(apiMock.batchUpdateDistributableGroups).toHaveBeenLastCalledWith([
      {
        group_id: 1,
        subsite_distributable: true,
        subsite_min_rate_multiplier: 1.35,
      },
    ])
    wrapper.unmount()
  })

  it('loads global ledger and audit logs when switching tabs', async () => {
    const wrapper = mountAdminView()
    await flushPromises()

    await clickAdminTab(wrapper, 'admin.subsites.tabs.ledger')
    expect(apiMock.listLedger).toHaveBeenCalledTimes(1)

    await clickAdminTab(wrapper, 'admin.subsites.tabs.audit')
    expect(apiMock.listAuditLogs).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })

  it('rejects out-of-range policy values and submits close subsite dialog with migration policy', async () => {
    apiMock.close.mockResolvedValue({ id: 101, status: 'closed' })
    const wrapper = mountAdminView()
    await flushPromises()

    await wrapper.get('[data-testid="policy-subsite-101"]').trigger('click')
    await wrapper.get('[data-testid="policy-freeze-days-input"]').setValue('400')
    await wrapper.get('#admin-subsite-policy-form').trigger('submit')
    expect(apiMock.updatePolicy).not.toHaveBeenCalled()
    expect(showErrorMock).toHaveBeenCalledWith('admin.subsites.policyDialog.validationError')

    await wrapper.get('[data-testid="close-subsite-101"]').trigger('click')
    await wrapper.get('[data-testid="close-reason-input"]').setValue('Partner requested closure')
    await wrapper.get('#admin-close-subsite-form').trigger('submit')
    await flushPromises()
    expect(apiMock.close).toHaveBeenCalledWith(101, {
      reason: 'Partner requested closure',
      user_migration_policy: 'fallback_main_standard',
    })
    wrapper.unmount()
  })

  it('warns when CNAME target is unset, saves new CNAME target, and supports 1-click quick-activate for dns_verified domains', async () => {
    apiMock.getConfig.mockResolvedValueOnce({
      cname_target: '',
      db_cname_target: '',
      env_cname_target: '',
      awaiting_domains_count: 1,
    })
    apiMock.activateDomain.mockResolvedValue({ id: 201, status: 'active', cert_status: 'pending_cert' })

    const wrapper = mountAdminView()
    await flushPromises()

    expect(wrapper.find('[data-testid="admin-cname-unset-alert"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="admin-kpi-awaiting-domains"]').text()).toContain('1')

    await wrapper.get('[data-testid="admin-cname-target-input"]').setValue('edge.example.test')
    await wrapper.get('[data-testid="admin-cname-config-card"] form').trigger('submit')
    await flushPromises()
    expect(apiMock.updateConfig).toHaveBeenCalledWith('edge.example.test')
    expect(wrapper.find('[data-testid="admin-cname-unset-alert"]').exists()).toBe(false)

    // Server-side awaiting_domains filter sends query param before pagination
    apiMock.list.mockResolvedValueOnce({
      items: [
        {
          id: 101,
          owner_user_id: 900001,
          owner_email: 'owner1@example.test',
          owner_username: 'Owner 1',
          status: 'active',
          site_name: 'Partner Alpha',
          rebate_mode: 'spread_only',
          max_markup_ratio: 3,
          commission_freeze_days: 7,
          domains: [
            {
              id: 201,
              subsite_id: 101,
              domain: 'alpha.example.test',
              verify_token: 'tok-201',
              cert_status: 'pending_dns',
              is_primary: true,
              status: 'dns_verified',
              created_at: '2026-10-01T00:00:00Z',
              updated_at: '2026-10-01T00:00:00Z',
            },
          ],
          dns_verified_domains_count: 1,
          downstream_users_count: 5,
          available_commission: 12,
          frozen_commission: 4,
          total_earned: 40,
          debt_balance: 0,
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-01T00:00:00Z',
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    await wrapper.get('[data-testid="filter-awaiting-domains"]').trigger('click')
    await flushPromises()
    expect(apiMock.list).toHaveBeenLastCalledWith(
      expect.objectContaining({ page: 1, page_size: 20, awaiting_domains: true }),
    )
    expect(wrapper.text()).toContain('Partner Alpha')
    expect(wrapper.text()).not.toContain('Partner Beta')

    // After activating the last awaiting domain, count drops to 0 but active filter toggle stays visible so admin can clear it
    apiMock.list.mockResolvedValueOnce({ items: [], total: 0, page: 1, page_size: 20, pages: 1 })
    apiMock.getConfig.mockResolvedValueOnce({
      cname_target: 'edge.example.test',
      db_cname_target: 'edge.example.test',
      env_cname_target: '',
      awaiting_domains_count: 0,
    })
    await wrapper.get('[data-testid="quick-activate-domain-201"]').trigger('click')
    await flushPromises()
    expect(apiMock.activateDomain).toHaveBeenCalledWith(101, 201)
    expect(wrapper.find('[data-testid="filter-awaiting-domains"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('shows unconfigured badge, edge_secret readiness badge, collapsible setup guide, confirms before clearing CNAME, and suppresses unset alert on config load error', async () => {
    // 1. Config API error must NOT flash false-positive unset alert
    apiMock.getConfig.mockRejectedValueOnce({ status: 500, message: 'Server error' })
    const wrapperErr = mountAdminView()
    await flushPromises()
    expect(wrapperErr.find('[data-testid="admin-cname-unset-alert"]').exists()).toBe(false)
    expect(showErrorMock).toHaveBeenCalled()
    wrapperErr.unmount()

    showErrorMock.mockReset()
    // 2. Unconfigured CNAME + edge_secret_configured: false + collapsible 3-step guide
    apiMock.getConfig.mockResolvedValueOnce({
      cname_target: '',
      db_cname_target: '',
      env_cname_target: '',
      edge_secret_configured: false,
      awaiting_domains_count: 0,
    })
    const wrapper = mountAdminView()
    await flushPromises()
    expect(wrapper.get('[data-testid="admin-cname-status-badge"]').text()).toBe(
      'admin.subsites.cnameConfig.unconfigured',
    )
    expect(wrapper.get('[data-testid="admin-edge-secret-badge"]').text()).toBe(
      'admin.subsites.cnameConfig.edgeSecretUnconfigured',
    )
    expect(wrapper.find('[data-testid="admin-cname-guide-panel"]').exists()).toBe(false)
    await wrapper.get('[data-testid="admin-cname-guide-toggle"]').trigger('click')
    expect(wrapper.find('[data-testid="admin-cname-guide-panel"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="admin-cname-guide-panel"]').text()).toContain(
      'admin.subsites.cnameConfig.guideStep1',
    )
    expect(wrapper.get('[data-testid="admin-cname-guide-panel"]').text()).toContain(
      'admin.subsites.cnameConfig.guideStep3',
    )
    wrapper.unmount()

    // 3. Clearing an existing DB CNAME target opens confirm dialog before submitting
    apiMock.getConfig.mockResolvedValueOnce({
      cname_target: 'edge.example.test',
      db_cname_target: 'edge.example.test',
      env_cname_target: '',
      edge_secret_configured: true,
    })
    apiMock.updateConfig.mockResolvedValueOnce({
      cname_target: '',
      db_cname_target: '',
      env_cname_target: '',
      edge_secret_configured: true,
    })
    const wrapperClear = mountAdminView()
    await flushPromises()
    expect(wrapperClear.get('[data-testid="admin-edge-secret-badge"]').text()).toBe(
      'admin.subsites.cnameConfig.edgeSecretReady',
    )
    await wrapperClear.get('[data-testid="admin-cname-target-input"]').setValue('')
    await wrapperClear.get('[data-testid="admin-cname-config-card"] form').trigger('submit')
    expect(wrapperClear.find('[data-testid="confirm-dialog"]').exists()).toBe(true)
    expect(apiMock.updateConfig).not.toHaveBeenCalled()

    await wrapperClear.get('[data-testid="confirm-yes"]').trigger('click')
    await flushPromises()
    expect(apiMock.updateConfig).toHaveBeenCalledWith('')
    wrapperClear.unmount()
  })

  it('localizes cert_error in admin domains dialog, silences STEP_UP_CANCELLED, and allows free groups (rate_multiplier=0) in batch apply', async () => {
    apiMock.list.mockResolvedValueOnce({
      items: [
        {
          id: 101,
          owner_user_id: 900001,
          owner_email: 'owner1@example.test',
          owner_username: 'Owner 1',
          status: 'active',
          site_name: 'Partner Alpha',
          rebate_mode: 'spread_only',
          max_markup_ratio: 3,
          commission_freeze_days: 7,
          domains: [
            {
              id: 201,
              subsite_id: 101,
              domain: 'alpha.example.test',
              verify_token: 'tok-201',
              cert_status: 'error',
              cert_error: 'Domain resolved to a disallowed address or unsafe network',
              cert_error_code: 'disallowed_address',
              is_primary: true,
              status: 'active',
              created_at: '2026-10-01T00:00:00Z',
              updated_at: '2026-10-01T00:00:00Z',
            },
          ],
          downstream_users_count: 5,
          available_commission: 12,
          frozen_commission: 4,
          total_earned: 40,
          debt_balance: 0,
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-01T00:00:00Z',
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    apiMock.listDistributableGroups.mockResolvedValueOnce([
      {
        group_id: 9,
        group_name: 'Free Tier',
        platform: 'openai',
        status: 'active',
        rate_multiplier: 0,
        subsite_distributable: false,
        subsite_min_rate_multiplier: null,
        effective_floor_rate: 0,
      },
    ])
    apiMock.batchUpdateDistributableGroups.mockResolvedValueOnce({
      items: [
        {
          group_id: 9,
          group_name: 'Free Tier',
          platform: 'openai',
          status: 'active',
          rate_multiplier: 0,
          subsite_distributable: true,
          subsite_min_rate_multiplier: null,
          effective_floor_rate: 0,
        },
      ],
      updated_count: 1,
    })
    apiMock.disableDomain.mockRejectedValueOnce({ status: 403, code: 'STEP_UP_CANCELLED' })

    const wrapper = mountAdminView()
    await flushPromises()

    await wrapper.get('[data-testid="domains-subsite-101"]').trigger('click')
    expect(wrapper.text()).toContain('subsiteAdmin.domains.errors.disallowed_address')
    expect(wrapper.text()).not.toContain('Domain resolved to a disallowed address')

    // STEP_UP_CANCELLED stays silent (no error toast)
    await wrapper.get('[data-testid="admin-disable-domain-201"]').trigger('click')
    await flushPromises()
    expect(showErrorMock).not.toHaveBeenCalled()

    // Free group with rate_multiplier = 0 inherits null cleanly instead of blocking batch apply
    await clickAdminTab(wrapper, 'admin.subsites.tabs.groups')
    await wrapper.get('[data-testid="admin-quick-apply-groups-btn"]').trigger('click')
    await wrapper.get('[data-testid="confirm-yes"]').trigger('click')
    await flushPromises()
    expect(apiMock.batchUpdateDistributableGroups).toHaveBeenCalledWith([
      {
        group_id: 9,
        subsite_distributable: true,
        subsite_min_rate_multiplier: null,
      },
    ])
    wrapper.unmount()
  })

  it('supports debounced owner search in createDialog (filters deleted, selects, clears, numeric fallback, no-match)', async () => {
    vi.useFakeTimers()
    try {
      apiMock.create.mockResolvedValue({ id: 103, site_name: 'Partner Gamma', status: 'active' })
      searchUsersMock
        .mockResolvedValueOnce([
          { id: 900010, email: 'deleted@example.test', username: 'DeletedUser', deleted: true },
          { id: 900011, email: 'alice@example.test', username: 'AliceOps', deleted: false },
        ])
        .mockResolvedValueOnce([])
        .mockResolvedValueOnce([])

      const wrapper = mountAdminView()
      await flushPromises()

      await wrapper.get('[data-testid="admin-subsites-create-btn"]').trigger('click')
      await flushPromises()

      // Debounced search filters out deleted: true and shows email/username/#id
      const ownerInput = wrapper.get('[data-testid="create-subsite-owner-id"]')
      await ownerInput.setValue('alice')
      expect(searchUsersMock).not.toHaveBeenCalled()
      await vi.advanceTimersByTimeAsync(300)
      await flushPromises()
      expect(searchUsersMock).toHaveBeenCalledWith('alice')
      expect(wrapper.find('[data-testid="create-subsite-owner-option-900010"]').exists()).toBe(false)
      const aliceOption = wrapper.get('[data-testid="create-subsite-owner-option-900011"]')
      expect(aliceOption.text()).toContain('alice@example.test')
      expect(aliceOption.text()).toContain('AliceOps')
      expect(aliceOption.text()).toContain('#900011')

      // Selecting populates owner_user_id and shows selected hint
      await aliceOption.trigger('click')
      await flushPromises()
      expect((ownerInput.element as HTMLInputElement).value).toBe('alice@example.test')
      expect(wrapper.get('[data-testid="create-subsite-owner-selected"]').text()).toContain(
        'admin.subsites.createDialog.ownerSelectedHint',
      )
      expect(wrapper.get('[data-testid="create-subsite-owner-selected"]').text()).toContain('AliceOps')

      // Clear button resets selection and input
      await wrapper.get('[data-testid="create-subsite-clear-owner"]').trigger('click')
      await flushPromises()
      expect(wrapper.find('[data-testid="create-subsite-owner-selected"]').exists()).toBe(false)
      expect((ownerInput.element as HTMLInputElement).value).toBe('')

      // Non-numeric no-match renders empty message
      await ownerInput.setValue('missing-user')
      await vi.advanceTimersByTimeAsync(300)
      await flushPromises()
      expect(wrapper.get('[data-testid="create-subsite-owner-empty"]').text()).toContain(
        'admin.subsites.createDialog.ownerNoMatch',
      )

      // Numeric ID direct entry works even when search returns empty
      await ownerInput.setValue('900123')
      await vi.advanceTimersByTimeAsync(300)
      await flushPromises()
      await wrapper.get('[data-testid="create-subsite-name"]').setValue('Partner Gamma')
      await wrapper.get('#admin-create-subsite-form').trigger('submit')
      await flushPromises()
      expect(apiMock.create).toHaveBeenCalledWith(
        expect.objectContaining({
          owner_user_id: 900123,
          site_name: 'Partner Gamma',
          rebate_mode: 'hybrid',
        }),
      )
      wrapper.unmount()
    } finally {
      vi.useRealTimers()
    }
  })

  it('prefills site_name in policyDialog, rejects whitespace-only site_name, and submits trimmed site_name', async () => {
    apiMock.updatePolicy.mockResolvedValue({ id: 101, site_name: 'Partner Alpha Pro' })
    const wrapper = mountAdminView()
    await flushPromises()

    await wrapper.get('[data-testid="policy-subsite-101"]').trigger('click')
    await flushPromises()

    const siteNameInput = wrapper.get('[data-testid="policy-site-name-input"]')
    expect((siteNameInput.element as HTMLInputElement).value).toBe('Partner Alpha')

    await siteNameInput.setValue('   ')
    await wrapper.get('#admin-subsite-policy-form').trigger('submit')
    expect(apiMock.updatePolicy).not.toHaveBeenCalled()
    expect(showErrorMock).toHaveBeenCalledWith('admin.subsites.policyDialog.validationError')

    await siteNameInput.setValue('  Partner Alpha Pro  ')
    await wrapper.get('#admin-subsite-policy-form').trigger('submit')
    await flushPromises()
    expect(apiMock.updatePolicy).toHaveBeenCalledWith(101, {
      site_name: 'Partner Alpha Pro',
      rebate_mode: 'spread_only',
      main_site_aff_policy: 'keep_main_site',
      commission_freeze_days: 7,
      allow_online_balance_clawback: false,
    })
    // Redundant auto_approve_domains toggle is removed from policy dialog
    expect(wrapper.text()).not.toContain('admin.subsites.policyDialog.autoApproveDomainsLabel')
    wrapper.unmount()
  })

  it('toggles allow_online_balance_clawback in policyDialog (default false) and renders policy badge when enabled', async () => {
    apiMock.list.mockResolvedValueOnce({
      items: [
        {
          id: 101,
          owner_user_id: 900001,
          owner_email: 'owner1@example.test',
          owner_username: 'Owner 1',
          status: 'active',
          site_name: 'Partner Alpha',
          rebate_mode: 'spread_only',
          max_markup_ratio: 3,
          commission_freeze_days: 7,
          allow_online_balance_clawback: true,
          domains: [],
          downstream_users_count: 5,
          available_commission: 12,
          frozen_commission: 4,
          total_earned: 40,
          debt_balance: 0,
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-01T00:00:00Z',
        },
        {
          id: 102,
          owner_user_id: 900002,
          owner_email: 'owner2@example.test',
          owner_username: 'Owner 2',
          status: 'active',
          site_name: 'Partner Beta',
          rebate_mode: 'hybrid',
          max_markup_ratio: 2.5,
          commission_freeze_days: 7,
          allow_online_balance_clawback: false,
          domains: [],
          downstream_users_count: 0,
          available_commission: 0,
          frozen_commission: 0,
          total_earned: 0,
          debt_balance: 0,
          created_at: '2026-10-02T00:00:00Z',
          updated_at: '2026-10-02T00:00:00Z',
        },
      ],
      total: 2,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    apiMock.updatePolicy.mockResolvedValue({ id: 102, allow_online_balance_clawback: true })

    const wrapper = mountAdminView()
    await flushPromises()

    expect(wrapper.find('[data-testid="subsite-online-clawback-badge-101"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="subsite-online-clawback-badge-102"]').exists()).toBe(false)

    await wrapper.get('[data-testid="policy-subsite-102"]').trigger('click')
    await flushPromises()

    const switchEl = wrapper.get('[data-testid="policy-allow-online-clawback-switch"]')
    await switchEl.trigger('click')
    await flushPromises()

    await wrapper.get('#admin-subsite-policy-form').trigger('submit')
    await flushPromises()

    expect(apiMock.updatePolicy).toHaveBeenCalledWith(102, {
      site_name: 'Partner Beta',
      rebate_mode: 'hybrid',
      main_site_aff_policy: 'keep_main_site',
      commission_freeze_days: 7,
      allow_online_balance_clawback: true,
    })
    wrapper.unmount()
  })

  it('supports wholesale discount_ratio & discount_percent quick setup, low-rate precision (0.02 -> 0.016), and emerald discount badge', async () => {
    apiMock.listDistributableGroups.mockResolvedValue([
      {
        group_id: 10,
        group_name: 'Claude 0.3x',
        platform: 'anthropic',
        status: 'active',
        rate_multiplier: 0.3,
        subsite_distributable: true,
        subsite_min_rate_multiplier: null,
        effective_floor_rate: 0.3,
      },
      {
        group_id: 120,
        group_name: 'Team Low Rate',
        platform: 'openai',
        status: 'active',
        rate_multiplier: 0.02,
        subsite_distributable: true,
        subsite_min_rate_multiplier: null,
        effective_floor_rate: 0.02,
      },
      {
        group_id: 121,
        group_name: 'Free Pool',
        platform: 'openai',
        status: 'active',
        rate_multiplier: 0,
        subsite_distributable: true,
        subsite_min_rate_multiplier: null,
        effective_floor_rate: 0,
      },
    ])
    apiMock.batchUpdateDistributableGroups.mockResolvedValue({
      items: [
        {
          group_id: 10,
          group_name: 'Claude 0.3x',
          platform: 'anthropic',
          status: 'active',
          rate_multiplier: 0.3,
          subsite_distributable: true,
          subsite_min_rate_multiplier: 0.24,
          effective_floor_rate: 0.24,
        },
        {
          group_id: 120,
          group_name: 'Team Low Rate',
          platform: 'openai',
          status: 'active',
          rate_multiplier: 0.02,
          subsite_distributable: true,
          subsite_min_rate_multiplier: 0.016,
          effective_floor_rate: 0.016,
        },
        {
          group_id: 121,
          group_name: 'Free Pool',
          platform: 'openai',
          status: 'active',
          rate_multiplier: 0,
          subsite_distributable: true,
          subsite_min_rate_multiplier: null,
          effective_floor_rate: 0,
        },
      ],
      updated_count: 3,
    })
    apiMock.updateDistributableGroup.mockResolvedValue({
      group_id: 120,
      group_name: 'Team Low Rate',
      platform: 'openai',
      status: 'active',
      rate_multiplier: 0.02,
      subsite_distributable: true,
      subsite_min_rate_multiplier: 0.008,
      effective_floor_rate: 0.008,
    })

    const wrapper = mountAdminView()
    await flushPromises()
    await clickAdminTab(wrapper, 'admin.subsites.tabs.groups')

    // 1. discount_ratio validation rejects >= 1 and <= 0, accepts 0.8 (20% off)
    const floorModeSelect = wrapper.getComponent('[data-testid="admin-quick-floor-mode"]')
    floorModeSelect.vm.$emit('update:modelValue', 'discount_ratio')
    await flushPromises()

    await wrapper.get('[data-testid="admin-quick-floor-value"]').setValue('1.1')
    await wrapper.get('[data-testid="admin-quick-apply-groups-btn"]').trigger('click')
    expect(apiMock.batchUpdateDistributableGroups).not.toHaveBeenCalled()
    expect(showErrorMock).toHaveBeenCalledWith('admin.subsites.groups.quickSetup.invalidDiscountRatio')

    showErrorMock.mockReset()
    await wrapper.get('[data-testid="admin-quick-floor-value"]').setValue('0.8')
    await wrapper.get('[data-testid="admin-quick-apply-groups-btn"]').trigger('click')
    await wrapper.get('[data-testid="confirm-yes"]').trigger('click')
    await flushPromises()

    expect(apiMock.batchUpdateDistributableGroups).toHaveBeenCalledWith([
      { group_id: 10, subsite_distributable: true, subsite_min_rate_multiplier: 0.24 },
      { group_id: 120, subsite_distributable: true, subsite_min_rate_multiplier: 0.016 },
      { group_id: 121, subsite_distributable: true, subsite_min_rate_multiplier: null },
    ])

    // Effective floor column displays emerald discount badge for discounted groups (10 & 120), not for free group (121)
    expect(wrapper.find('[data-testid="group-discount-badge-10"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="group-discount-badge-120"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="group-discount-badge-121"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="group-effective-floor-120"]').text()).toBe('0.016x')

    // 2. discount_percent validation rejects 100 and accepts 20 (-20%)
    floorModeSelect.vm.$emit('update:modelValue', 'discount_percent')
    await flushPromises()
    await wrapper.get('[data-testid="admin-quick-floor-value"]').setValue('100')
    await wrapper.get('[data-testid="admin-quick-apply-groups-btn"]').trigger('click')
    expect(showErrorMock).toHaveBeenCalledWith('admin.subsites.groups.quickSetup.invalidDiscountPercent')

    showErrorMock.mockReset()
    await wrapper.get('[data-testid="admin-quick-floor-value"]').setValue('20')
    await wrapper.get('[data-testid="admin-quick-apply-groups-btn"]').trigger('click')
    await wrapper.get('[data-testid="confirm-yes"]').trigger('click')
    await flushPromises()
    expect(apiMock.batchUpdateDistributableGroups).toHaveBeenLastCalledWith([
      { group_id: 10, subsite_distributable: true, subsite_min_rate_multiplier: 0.24 },
      { group_id: 120, subsite_distributable: true, subsite_min_rate_multiplier: 0.016 },
      { group_id: 121, subsite_distributable: true, subsite_min_rate_multiplier: null },
    ])

    // 3. Single-row low-rate save (0.008 on 0.02 base) works with min=0.0001
    const lowInput = wrapper.get('[data-testid="group-floor-input-120"]')
    expect(lowInput.attributes('min')).toBe('0.0001')
    await lowInput.setValue('0.008')
    await wrapper.get('[data-testid="save-distributable-group-120"]').trigger('click')
    await flushPromises()
    expect(apiMock.updateDistributableGroup).toHaveBeenCalledWith(120, {
      subsite_distributable: true,
      subsite_min_rate_multiplier: 0.008,
    })
    wrapper.unmount()
  })

  it('saves self-apply threshold config including auto_approve and validates negative inputs', async () => {
    apiMock.getConfig.mockResolvedValueOnce({
      cname_target: 'cname.example.test',
      db_cname_target: 'cname.example.test',
      env_cname_target: '',
      self_apply_enabled: true,
      auto_approve: true,
      min_total_recharged: 1000,
      balance_fee: 188,
    })
    apiMock.updateConfig.mockResolvedValueOnce({
      cname_target: 'cname.example.test',
      db_cname_target: 'cname.example.test',
      env_cname_target: '',
      self_apply_enabled: false,
      auto_approve: false,
      min_total_recharged: 2000,
      balance_fee: 288,
    })

    const wrapper = mountAdminView()
    await flushPromises()

    expect(wrapper.find('[data-testid="admin-subsite-apply-config-card"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="admin-self-apply-auto-approve-badge"]').exists()).toBe(true)
    await wrapper.get('[data-testid="admin-self-apply-min-recharged-input"]').setValue('-5')
    await wrapper.get('[data-testid="admin-subsite-apply-config-card"] form').trigger('submit')
    expect(apiMock.updateConfig).not.toHaveBeenCalled()
    expect(showErrorMock).toHaveBeenCalledWith('admin.subsites.selfApplyConfig.validationError')

    // Cleared / empty inputs must NOT coerce "" to 0
    showErrorMock.mockReset()
    await wrapper.get('[data-testid="admin-self-apply-min-recharged-input"]').setValue('')
    await wrapper.get('[data-testid="admin-subsite-apply-config-card"] form').trigger('submit')
    expect(apiMock.updateConfig).not.toHaveBeenCalled()
    expect(showErrorMock).toHaveBeenCalledWith('admin.subsites.selfApplyConfig.validationError')

    showErrorMock.mockReset()
    await wrapper.get('[data-testid="admin-self-apply-min-recharged-input"]').setValue('1000')
    await wrapper.get('[data-testid="admin-self-apply-balance-fee-input"]').setValue('')
    await wrapper.get('[data-testid="admin-subsite-apply-config-card"] form').trigger('submit')
    expect(apiMock.updateConfig).not.toHaveBeenCalled()
    expect(showErrorMock).toHaveBeenCalledWith('admin.subsites.selfApplyConfig.validationError')

    await wrapper.get('[data-testid="admin-self-apply-enabled-switch"]').trigger('click')
    await wrapper.get('[data-testid="admin-self-apply-auto-approve-switch"]').trigger('click')
    await wrapper.get('[data-testid="admin-self-apply-min-recharged-input"]').setValue('2000')
    await wrapper.get('[data-testid="admin-self-apply-balance-fee-input"]').setValue('288')
    await wrapper.get('[data-testid="admin-subsite-apply-config-card"] form').trigger('submit')
    await flushPromises()

    expect(apiMock.updateConfig).toHaveBeenCalledWith({
      self_apply_enabled: false,
      auto_approve: false,
      min_total_recharged: 2000,
      balance_fee: 288,
    })
    expect(showSuccessMock).toHaveBeenCalledWith('admin.subsites.selfApplyConfig.saveSuccess')
    wrapper.unmount()
  })

  it('saves default rebate mode and freeze days (0-365), validates invalid days, and pre-fills create dialog', async () => {
    apiMock.getConfig.mockResolvedValueOnce({
      cname_target: 'cname.example.test',
      db_cname_target: 'cname.example.test',
      env_cname_target: '',
      self_apply_enabled: true,
      auto_approve: true,
      min_total_recharged: 1000,
      balance_fee: 188,
      min_withdrawal_amount: 10,
      default_rebate_mode: 'hybrid',
      default_commission_freeze_days: 7,
    })
    apiMock.updateConfig.mockResolvedValueOnce({
      cname_target: 'cname.example.test',
      db_cname_target: 'cname.example.test',
      env_cname_target: '',
      self_apply_enabled: true,
      auto_approve: true,
      min_total_recharged: 1000,
      balance_fee: 188,
      min_withdrawal_amount: 10,
      default_rebate_mode: 'spread_only',
      default_commission_freeze_days: 120,
    })

    const wrapper = mountAdminView()
    await flushPromises()

    expect(wrapper.find('[data-testid="admin-self-apply-defaults-hint"]').exists()).toBe(true)

    const freezeInput = wrapper.get('[data-testid="admin-self-apply-default-freeze-days-input"]')
    for (const invalid of ['', '-1', '366', '1.5']) {
      showErrorMock.mockReset()
      await freezeInput.setValue(invalid)
      await wrapper.get('[data-testid="admin-subsite-apply-config-card"] form').trigger('submit')
      expect(apiMock.updateConfig).not.toHaveBeenCalled()
      expect(showErrorMock).toHaveBeenCalledWith('admin.subsites.selfApplyConfig.defaultFreezeDaysValidationError')
    }

    const defaultModeSelect = wrapper.findComponent('[data-testid="admin-self-apply-default-rebate-mode-select"]')
    expect(defaultModeSelect.exists()).toBe(true)
    defaultModeSelect.vm.$emit('update:modelValue', 'spread_only')
    await freezeInput.setValue('120')
    await wrapper.get('[data-testid="admin-subsite-apply-config-card"] form').trigger('submit')
    await flushPromises()

    expect(apiMock.updateConfig).toHaveBeenCalledWith({
      self_apply_enabled: true,
      auto_approve: true,
      min_total_recharged: 1000,
      balance_fee: 188,
      min_withdrawal_amount: 10,
      default_rebate_mode: 'spread_only',
      default_commission_freeze_days: 120,
    })
    expect(showSuccessMock).toHaveBeenCalledWith('admin.subsites.selfApplyConfig.saveSuccess')

    await wrapper.get('[data-testid="admin-subsites-create-btn"]').trigger('click')
    await flushPromises()
    const createFreezeInput = wrapper.get('[data-testid="create-subsite-freeze-days-input"]').element as HTMLInputElement
    expect(createFreezeInput.value).toBe('120')
    wrapper.unmount()
  })

  it('loads and toggles subsite withdrawal_auto_approve independently from self-apply auto_approve', async () => {
    apiMock.getConfig.mockResolvedValueOnce({
      cname_target: 'cname.example.test',
      db_cname_target: 'cname.example.test',
      env_cname_target: '',
      self_apply_enabled: true,
      auto_approve: false,
      min_total_recharged: 1000,
      balance_fee: 188,
      min_withdrawal_amount: 10,
      withdrawal_auto_approve: false,
      default_rebate_mode: 'hybrid',
      default_commission_freeze_days: 7,
    })
    apiMock.updateConfig.mockResolvedValueOnce({
      cname_target: 'cname.example.test',
      db_cname_target: 'cname.example.test',
      env_cname_target: '',
      self_apply_enabled: true,
      auto_approve: false,
      min_total_recharged: 1000,
      balance_fee: 188,
      min_withdrawal_amount: 10,
      withdrawal_auto_approve: true,
      default_rebate_mode: 'hybrid',
      default_commission_freeze_days: 7,
    })

    const wrapper = mountAdminView()
    await flushPromises()

    const switchEl = wrapper.get('[data-testid="admin-subsite-withdrawal-auto-approve-switch"]')
    await switchEl.trigger('click')
    await wrapper.get('[data-testid="admin-subsite-apply-config-card"] form').trigger('submit')
    await flushPromises()

    expect(apiMock.updateConfig).toHaveBeenCalledWith({
      self_apply_enabled: true,
      auto_approve: false,
      min_total_recharged: 1000,
      balance_fee: 188,
      min_withdrawal_amount: 10,
      withdrawal_auto_approve: true,
      default_rebate_mode: 'hybrid',
      default_commission_freeze_days: 7,
    })
    expect(showSuccessMock).toHaveBeenCalledWith('admin.subsites.selfApplyConfig.saveSuccess')
    wrapper.unmount()
  })

  it('omits default policy fields on create when config has not loaded yet and preserves dirty edits on late config load', async () => {
    let resolveConfig!: (val: unknown) => void
    apiMock.getConfig.mockImplementationOnce(
      () => new Promise((resolve) => { resolveConfig = resolve }),
    )
    apiMock.create.mockResolvedValueOnce({ id: 999 })

    const wrapper = mountAdminView()
    await flushPromises()

    // Open create dialog before config finishes loading, then submit without touching defaults.
    await wrapper.get('[data-testid="admin-subsites-create-btn"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="create-subsite-owner-id"]').setValue('777')
    await wrapper.get('[data-testid="create-subsite-name"]').setValue('EarlySub')
    await wrapper.get('#admin-create-subsite-form').trigger('submit')
    await flushPromises()

    expect(apiMock.create).toHaveBeenCalledWith({
      owner_user_id: 777,
      site_name: 'EarlySub',
    })

    // Mark defaults dirty before the delayed GET /config resolves; dirty values must survive.
    const defaultModeSelect = wrapper.findComponent('[data-testid="admin-self-apply-default-rebate-mode-select"]')
    defaultModeSelect.vm.$emit('update:modelValue', 'spread_only')
    await wrapper.get('[data-testid="admin-self-apply-default-freeze-days-input"]').setValue('45')
    resolveConfig({
      cname_target: 'cname.example.test',
      db_cname_target: 'cname.example.test',
      env_cname_target: '',
      self_apply_enabled: true,
      auto_approve: true,
      min_total_recharged: 1000,
      balance_fee: 188,
      min_withdrawal_amount: 10,
      default_rebate_mode: 'hybrid',
      default_commission_freeze_days: 7,
    })
    await flushPromises()

    expect((wrapper.get('[data-testid="admin-self-apply-default-freeze-days-input"]').element as HTMLInputElement).value).toBe('45')
    expect(defaultModeSelect.props('modelValue')).toBe('spread_only')
    wrapper.unmount()
  })

  it('lists applications, inspects reason, approves, and rejects/closes with refund notice', async () => {
    apiMock.approveApplication.mockResolvedValue({
      application: { id: 3004, status: 'approved' },
      subsite: { id: 105, status: 'active' },
    })
    apiMock.rejectApplication.mockResolvedValue({
      id: 3003,
      status: 'rejected',
      fee_refunded_at: '2026-11-29T10:00:00Z',
    })
    apiMock.closeApplication.mockResolvedValue({
      id: 3003,
      status: 'closed',
      fee_refunded_at: '2026-11-29T10:00:00Z',
    })

    const wrapper = mountAdminView()
    await flushPromises()

    await clickAdminTab(wrapper, 'admin.subsites.tabs.applications')
    expect(apiMock.listApplications).toHaveBeenCalledTimes(1)
    expect(wrapper.text()).toContain('Nebula Relay')
    expect(wrapper.text()).toContain('Dedicated enterprise relay deployment plan')

    // Inspect detail modal
    await wrapper.get('[data-testid="view-application-3003"]').trigger('click')
    expect(wrapper.find('[data-testid="application-detail-dialog"]').exists()).toBe(true)

    // Approve free-tier application 3004 with note
    await wrapper.get('[data-testid="approve-application-3004"]').trigger('click')
    await wrapper.get('[data-testid="approve-application-note-input"]').setValue('Welcome aboard')
    await wrapper.get('#admin-approve-application-form').trigger('submit')
    await flushPromises()
    expect(apiMock.approveApplication).toHaveBeenCalledWith(3004, { note: 'Welcome aboard' })

    // Reject fee-paid application 3003 shows refund notice and requires reason
    expect(wrapper.text()).toContain('$188.00')
    await wrapper.get('[data-testid="reject-application-3003"]').trigger('click')
    expect(wrapper.get('[data-testid="application-refund-notice"]').text()).toContain(
      'admin.subsites.applications.refundNotice',
    )
    await wrapper.get('[data-testid="review-application-reason-input"]').setValue('Insufficient details')
    await wrapper.get('#admin-review-application-form').trigger('submit')
    await flushPromises()
    expect(apiMock.rejectApplication).toHaveBeenCalledWith(3003, { reason: 'Insufficient details' })

    // Close fee-paid application 3003
    await wrapper.get('[data-testid="close-application-3003"]').trigger('click')
    await wrapper.get('[data-testid="review-application-reason-input"]').setValue('Duplicate request')
    await wrapper.get('#admin-review-application-form').trigger('submit')
    await flushPromises()
    expect(apiMock.closeApplication).toHaveBeenCalledWith(3003, { reason: 'Duplicate request' })
    wrapper.unmount()
  })

  it('opens subsite security modal with redacted status and executes reset / force disable', async () => {
    const baseSec = {
      subsite_id: 101,
      captcha_provider: 'turnstile' as const,
      turnstile_site_key: '0x4AAAAAAATestKey',
      turnstile_secret_key_configured: true,
      tencent_app_id: '',
      tencent_region: 'cn',
      tencent_app_secret_key_configured: false,
      tencent_cloud_secret_id_configured: false,
      tencent_cloud_secret_key_configured: false,
      aliyun_scene_id: '',
      aliyun_prefix: '',
      aliyun_region: 'cn',
      aliyun_access_key_id_configured: false,
      aliyun_access_key_secret_configured: false,
      oauth_providers: {
        github: { provider: 'github', mode: 'custom' as const, client_id: 'gh-client-101', client_secret_configured: true, scopes: '' },
        google: { provider: 'google', mode: 'inherit_platform' as const, client_id: '', client_secret_configured: false, scopes: '' },
        linuxdo: { provider: 'linuxdo', mode: 'inherit_platform' as const, client_id: '', client_secret_configured: false, scopes: '' },
        oidc: { provider: 'oidc', mode: 'disabled' as const, client_id: '', client_secret_configured: false, scopes: '' },
        wechat: { provider: 'wechat', mode: 'inherit_platform' as const, client_id: '', client_secret_configured: false, scopes: '' },
        dingtalk: { provider: 'dingtalk', mode: 'inherit_platform' as const, client_id: '', client_secret_configured: false, scopes: '' },
      },
      smtp_mode: 'custom' as const,
      smtp_host: 'smtp.partner.example.test',
      smtp_port: 587,
      smtp_username: 'mailer@partner.example.test',
      smtp_from_email: 'noreply@partner.example.test',
      smtp_from_name: 'Partner Alpha',
      smtp_use_tls: true,
      smtp_password_configured: true,
      admin_disabled_captcha: false,
      admin_disabled_oauth: false,
      admin_disabled_smtp: false,
      admin_reset_reason: '',
    }
    apiMock.getSecurityStatus.mockResolvedValueOnce(baseSec)
    apiMock.resetSecurity.mockResolvedValueOnce({
      ...baseSec,
      smtp_mode: 'inherit_platform',
      smtp_host: '',
      smtp_password_configured: false,
      admin_disabled_smtp: true,
      admin_reset_reason: 'SSRF probe attempt',
    })

    const wrapper = mountAdminView()
    await flushPromises()

    await wrapper.get('[data-testid="security-subsite-101"]').trigger('click')
    await flushPromises()

    expect(apiMock.getSecurityStatus).toHaveBeenCalledWith(101)
    const dialog = wrapper.get('[data-testid="admin-subsite-security-dialog"]')
    expect(dialog.text()).toContain('0x4AAAAAAATestKey')
    expect(dialog.text()).toContain('gh-client-101')
    expect(dialog.text()).toContain('smtp.partner.example.test:587')

    // Reason is required; submit disabled until filled
    expect(wrapper.get('[data-testid="admin-security-submit-btn"]').attributes('disabled')).toBeDefined()

    wrapper.getComponent('[data-testid="admin-security-scope-select"]').vm.$emit('update:modelValue', 'smtp')
    wrapper.getComponent('[data-testid="admin-security-mode-select"]').vm.$emit('update:modelValue', 'disable')
    await wrapper.get('[data-testid="admin-security-reason-input"]').setValue('SSRF probe attempt')
    await wrapper.get('#admin-subsite-security-reset-form').trigger('submit')
    await flushPromises()

    expect(apiMock.resetSecurity).toHaveBeenCalledWith(101, {
      scope: 'smtp',
      mode: 'disable',
      reason: 'SSRF probe attempt',
    })
    expect(showSuccessMock).toHaveBeenCalledWith('admin.subsites.securityDialog.disableSuccess')
    expect(wrapper.get('[data-testid="admin-security-reset-reason"]').text()).toContain('SSRF probe attempt')
    expect(wrapper.get('[data-testid="admin-security-smtp-lock-badge"]').text()).toContain(
      'admin.subsites.securityDialog.adminDisabledFlag',
    )

    wrapper.unmount()
  })

  it('ignores stale security status response when dialog is closed and reopened for another subsite', async () => {
    let resolveFirst!: (val: Record<string, unknown>) => void
    const firstPromise = new Promise<Record<string, unknown>>((resolve) => {
      resolveFirst = resolve
    })
    const secondSec = {
      subsite_id: 102,
      captcha_provider: 'turnstile' as const,
      turnstile_site_key: '0xSecondKey102',
      turnstile_secret_key_configured: true,
      tencent_app_id: '',
      tencent_region: 'cn',
      tencent_app_secret_key_configured: false,
      tencent_cloud_secret_id_configured: false,
      tencent_cloud_secret_key_configured: false,
      aliyun_scene_id: '',
      aliyun_prefix: '',
      aliyun_region: 'cn',
      aliyun_access_key_id_configured: false,
      aliyun_access_key_secret_configured: false,
      oauth_providers: {
        github: { provider: 'github', mode: 'inherit_platform' as const, client_id: '', client_secret_configured: false, scopes: '' },
        google: { provider: 'google', mode: 'inherit_platform' as const, client_id: '', client_secret_configured: false, scopes: '' },
        linuxdo: { provider: 'linuxdo', mode: 'inherit_platform' as const, client_id: '', client_secret_configured: false, scopes: '' },
        oidc: { provider: 'oidc', mode: 'disabled' as const, client_id: '', client_secret_configured: false, scopes: '' },
        wechat: { provider: 'wechat', mode: 'inherit_platform' as const, client_id: '', client_secret_configured: false, scopes: '' },
        dingtalk: { provider: 'dingtalk', mode: 'inherit_platform' as const, client_id: '', client_secret_configured: false, scopes: '' },
      },
      smtp_mode: 'inherit_platform' as const,
      smtp_host: '',
      smtp_port: 587,
      smtp_username: '',
      smtp_from_email: '',
      smtp_from_name: '',
      smtp_use_tls: true,
      smtp_password_configured: false,
      admin_disabled_captcha: false,
      admin_disabled_oauth: false,
      admin_disabled_smtp: false,
      admin_reset_reason: '',
    }
    apiMock.getSecurityStatus
      .mockReturnValueOnce(firstPromise)
      .mockResolvedValueOnce(secondSec)

    const wrapper = mountAdminView()
    await flushPromises()

    await wrapper.get('[data-testid="security-subsite-101"]').trigger('click')
    await wrapper.get('[data-testid="base-dialog-close"]').trigger('click')
    await wrapper.get('[data-testid="security-subsite-102"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-testid="admin-subsite-security-dialog"]').text()).toContain('0xSecondKey102')

    // Late resolution of subsite 101 must NOT overwrite subsite 102's status
    resolveFirst({
      ...secondSec,
      subsite_id: 101,
      turnstile_site_key: '0xStaleKey101',
    })
    await flushPromises()

    const dialogText = wrapper.get('[data-testid="admin-subsite-security-dialog"]').text()
    expect(dialogText).toContain('0xSecondKey102')
    expect(dialogText).not.toContain('0xStaleKey101')
    wrapper.unmount()
  })

  it('filters distributable groups by status/search and scopes quick setup to filtered rows', async () => {
    apiMock.listDistributableGroups.mockResolvedValue([
      {
        group_id: 1,
        group_name: 'Claude Core',
        platform: 'anthropic',
        status: 'active',
        rate_multiplier: 1.0,
        subsite_distributable: true,
        subsite_min_rate_multiplier: 1.1,
        effective_floor_rate: 1.1,
      },
      {
        group_id: 2,
        group_name: 'OpenAI Internal',
        platform: 'openai',
        status: 'active',
        rate_multiplier: 1.2,
        subsite_distributable: false,
        subsite_min_rate_multiplier: null,
        effective_floor_rate: 1.2,
      },
      {
        group_id: 3,
        group_name: 'Gemini Pro',
        platform: 'gemini',
        status: 'active',
        rate_multiplier: 0.8,
        subsite_distributable: true,
        subsite_min_rate_multiplier: null,
        effective_floor_rate: 0.8,
      },
    ])
    apiMock.batchUpdateDistributableGroups.mockResolvedValue({
      items: [],
      updated_count: 1,
    })

    const wrapper = mountAdminView()
    await flushPromises()
    await clickAdminTab(wrapper, 'admin.subsites.tabs.groups')

    expect(wrapper.get('[data-testid="admin-groups-filter-all"]').text()).toContain('3')
    expect(wrapper.get('[data-testid="admin-groups-filter-distributable"]').text()).toContain('2')
    expect(wrapper.get('[data-testid="admin-groups-filter-closed"]').text()).toContain('1')

    // Filter to closed -> only group 2 shown, quick setup targets only group 2
    await wrapper.get('[data-testid="admin-groups-filter-closed"]').trigger('click')
    expect(wrapper.find('[data-testid="save-distributable-group-2"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="save-distributable-group-1"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="save-distributable-group-3"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="admin-groups-filtered-scope-hint"]').exists()).toBe(true)

    await wrapper.get('[data-testid="admin-quick-apply-groups-btn"]').trigger('click')
    await wrapper.get('[data-testid="confirm-yes"]').trigger('click')
    await flushPromises()
    expect(apiMock.batchUpdateDistributableGroups).toHaveBeenCalledWith([
      {
        group_id: 2,
        subsite_distributable: true,
        subsite_min_rate_multiplier: null,
      },
    ])

    // Search non-matching query shows filtered empty state with reset button
    await wrapper.get('[data-testid="admin-groups-search"]').setValue('nonexistent-xyz')
    expect(wrapper.find('[data-testid="admin-groups-empty-reset"]').exists()).toBe(true)
    await wrapper.get('[data-testid="admin-groups-empty-reset"]').trigger('click')
    expect(wrapper.find('[data-testid="save-distributable-group-1"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="save-distributable-group-2"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="save-distributable-group-3"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('supervises subsite self-operated groups and accounts with force status toggles', async () => {
    apiMock.listSelfOperatedGroups.mockResolvedValue({
      items: [
        {
          id: 8101,
          subsite_id: 101,
          subsite_name: 'Partner Alpha',
          name: 'Self Claude Bonus',
          platform: 'anthropic',
          rate_multiplier: 1.0,
          is_exclusive: false,
          status: 'active',
          is_self_operated: true,
          self_operated_funding_mode: 'bonus_only',
          account_count: 1,
          active_account_count: 1,
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-02T00:00:00Z',
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    apiMock.listSelfOperatedAccounts.mockResolvedValue({
      items: [
        {
          id: 9101,
          subsite_id: 101,
          subsite_name: 'Partner Alpha',
          name: 'Upstream Node #1',
          platform: 'anthropic',
          type: 'apikey',
          status: 'active',
          schedulable: true,
          concurrency: 20,
          priority: 50,
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-02T00:00:00Z',
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    apiMock.updateSelfOperatedGroupStatus.mockResolvedValue({ id: 8101, status: 'disabled' })

    const wrapper = mountAdminView()
    await flushPromises()

    await clickAdminTab(wrapper, 'admin.subsites.tabs.selfOperated')
    expect(apiMock.listSelfOperatedGroups).toHaveBeenCalledTimes(1)
    expect(wrapper.text()).toContain('Self Claude Bonus')

    await wrapper.get('[data-testid="admin-toggle-self-operated-group-8101"]').trigger('click')
    await wrapper.get('[data-testid="admin-self-operated-status-reason"]').setValue('Policy audit')
    await wrapper.get('#admin-self-operated-status-form').trigger('submit')
    await flushPromises()
    expect(apiMock.updateSelfOperatedGroupStatus).toHaveBeenCalledWith(8101, {
      status: 'disabled',
      reason: 'Policy audit',
    })

    await wrapper.get('[data-testid="admin-self-operated-subtab-accounts"]').trigger('click')
    await flushPromises()
    expect(apiMock.listSelfOperatedAccounts).toHaveBeenCalledTimes(1)
    expect(wrapper.text()).toContain('Upstream Node #1')
    wrapper.unmount()
  })

  it('deep-links directly to self-operated accounts tab with search filter from URL query', async () => {
    apiMock.listSelfOperatedAccounts.mockResolvedValue({
      items: [
        {
          id: 42001,
          subsite_id: 101,
          subsite_name: 'Partner Alpha',
          name: 'Self-Op Target Account',
          platform: 'anthropic',
          type: 'oauth',
          status: 'active',
          schedulable: true,
          concurrency: 10,
          priority: 1,
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-02T00:00:00Z',
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })

    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/', component: { template: '<div />' } },
        { path: '/admin/subsites', component: { template: '<div />' } },
        { path: '/admin/dashboard', component: { template: '<div />' } },
      ],
    })
    await router.push('/admin/subsites?tab=self-operated&subtab=accounts&search=42001')
    await router.isReady()

    const wrapper = mount(SubsitesView, {
      global: {
        plugins: [router],
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          PageToolbar: { template: '<div><slot name="left" /><slot name="right" /></div>' },
          AdminPageHeader: {
            props: ['title', 'description'],
            template: '<header><h1>{{ title }}</h1><slot name="actions" /></header>',
          },
          BaseDialog: {
            props: ['show', 'title'],
            emits: ['close'],
            template: '<div v-if="show"><slot /><slot name="footer" /></div>',
          },
          ConfirmDialog: true,
          Select: {
            props: ['modelValue', 'options'],
            emits: ['update:modelValue'],
            template: '<div class="select-stub" />',
          },
        },
      },
    })
    await flushPromises()

    expect(apiMock.listSelfOperatedGroups).not.toHaveBeenCalled()
    expect(apiMock.listSelfOperatedAccounts).toHaveBeenCalledWith(
      expect.objectContaining({
        page: 1,
        page_size: 20,
        search: '42001',
      }),
    )
    expect(wrapper.text()).toContain('Self-Op Target Account')
    expect(wrapper.text()).toContain('Partner Alpha')
    const searchInput = wrapper.get('[data-testid="admin-self-operated-search"] input')
    expect((searchInput.element as HTMLInputElement).value).toBe('42001')

    // Navigating back (dropping `search` query param) clears the search box and ignores slower stale responses.
    let resolveStale!: (value: unknown) => void
    apiMock.listSelfOperatedAccounts.mockImplementationOnce(
      () => new Promise((resolve) => { resolveStale = resolve }),
    )
    apiMock.listSelfOperatedAccounts.mockResolvedValueOnce({
      items: [
        {
          id: 99999,
          subsite_id: 102,
          subsite_name: 'Partner Beta',
          name: 'Fresh Unfiltered Account',
          platform: 'openai',
          type: 'apikey',
          status: 'active',
          schedulable: true,
          concurrency: 5,
          priority: 2,
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-02T00:00:00Z',
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })

    // Fire an older search request that resolves late, then navigate back to unfiltered query.
    await router.push('/admin/subsites?tab=self-operated&subtab=accounts&search=stale')
    await router.push('/admin/subsites?tab=self-operated&subtab=accounts')
    await flushPromises()
    expect((searchInput.element as HTMLInputElement).value).toBe('')
    expect(wrapper.text()).toContain('Fresh Unfiltered Account')

    // Resolve the stale earlier request late — it must NOT clobber the newer list.
    resolveStale({
      items: [
        {
          id: 11111,
          subsite_id: 103,
          subsite_name: 'Stale Partner',
          name: 'Stale Overwrite Account',
          platform: 'anthropic',
          type: 'oauth',
          status: 'active',
          schedulable: true,
          concurrency: 1,
          priority: 1,
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-02T00:00:00Z',
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    await flushPromises()
    expect(wrapper.text()).toContain('Fresh Unfiltered Account')
    expect(wrapper.text()).not.toContain('Stale Overwrite Account')

    wrapper.unmount()
  })
})
