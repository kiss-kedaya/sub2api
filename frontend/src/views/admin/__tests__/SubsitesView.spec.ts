import { flushPromises, mount } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import SubsitesView from '@/views/admin/SubsitesView.vue'

const { apiMock, showSuccessMock, showErrorMock } = vi.hoisted(() => ({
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
  },
  showSuccessMock: vi.fn(),
  showErrorMock: vi.fn(),
}))

vi.mock('vue-i18n', () => ({
  createI18n: () => ({
    global: {
      t: (key: string) => key,
      locale: { value: 'zh' },
    },
  }),
  useI18n: () => ({
    t: (key: string) => key,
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
          template: '<div v-if="show" data-testid="base-dialog"><h3>{{ title }}</h3><slot /><slot name="footer" /></div>',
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
    await wrapper.get('[data-testid="policy-max-markup-input"]').setValue('4')
    await wrapper.get('#admin-subsite-policy-form').trigger('submit')
    await flushPromises()
    expect(apiMock.updatePolicy).toHaveBeenCalledWith(101, expect.objectContaining({ max_markup_ratio: 4 }))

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
    await wrapper.get('[data-testid="policy-max-markup-input"]').setValue('25')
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
})
