import { flushPromises, mount } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import SubsiteAdminView from '@/views/user/SubsiteAdminView.vue'

const { apiMock, showSuccessMock, showErrorMock, showWarningMock, copyToClipboardMock } = vi.hoisted(() => ({
  apiMock: {
    getOverview: vi.fn(),
    getBrand: vi.fn(),
    updateBrand: vi.fn(),
    listDomains: vi.fn(),
    addDomain: vi.fn(),
    verifyDomainDNS: vi.fn(),
    checkDomainCNAME: vi.fn(),
    checkDomainHTTPS: vi.fn(),
    deleteDomain: vi.fn(),
    listGroups: vi.fn(),
    updateGroup: vi.fn(),
    batchUpdateGroups: vi.fn(),
    listAnnouncements: vi.fn(),
    createAnnouncement: vi.fn(),
    updateAnnouncement: vi.fn(),
    deleteAnnouncement: vi.fn(),
    listUsers: vi.fn(),
    getUser: vi.fn(),
    updateUserStatus: vi.fn(),
    updateUserAllowedGroups: vi.fn(),
    setUserGroupRate: vi.fn(),
    deleteUserGroupRate: vi.fn(),
    resetUserPassword: vi.fn(),
    listUserApiKeys: vi.fn(),
    disableUserApiKey: vi.fn(),
    listOrders: vi.fn(),
    listCommissionLedger: vi.fn(),
    transferCommissionToBalance: vi.fn(),
    listRedeemCodes: vi.fn(),
    createRedeemCodes: vi.fn(),
    revokeRedeemCode: vi.fn(),
    createBalanceTransfer: vi.fn(),
    listTickets: vi.fn(),
    createTicket: vi.fn(),
    getTicket: vi.fn(),
    replyTicket: vi.fn(),
    updateTicketStatus: vi.fn(),
    listAuditLogs: vi.fn(),
  },
  showSuccessMock: vi.fn(),
  showErrorMock: vi.fn(),
  showWarningMock: vi.fn(),
  copyToClipboardMock: vi.fn(),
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
    showWarning: (...args: unknown[]) => showWarningMock(...args),
  }),
}))

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({
    copyToClipboard: (...args: unknown[]) => copyToClipboardMock(...args),
  }),
}))

vi.mock('@/api/subsiteAdmin', () => ({
  default: apiMock,
  subsiteAdminAPI: apiMock,
}))

const sampleOverview = {
  subsite: {
    id: 101,
    owner_user_id: 900001,
    status: 'active',
    site_name: 'Partner Demo AI',
    logo_url: '',
    contact_url: 'https://support.example.test',
    footer_text: 'Partner Footer',
    rebate_mode: 'spread_only',
    max_markup_ratio: 3,
    commission_freeze_days: 7,
    created_at: '2026-10-01T00:00:00Z',
    updated_at: '2026-10-02T00:00:00Z',
  },
  wallet: {
    frozen_commission: 12.5,
    available_commission: 30.0,
    total_earned: 145.5,
    debt_balance: 0,
    owner_balance: 100.0,
  },
  stats: {
    total_users: 12,
    active_users: 9,
    today_requests: 120,
    today_tokens: 50000,
    today_billed: 15,
    today_spread: 3,
    today_recharge: 50,
    d7_requests: 900,
    d7_billed: 110,
    d7_spread: 22,
    d7_recharge: 200,
    d30_requests: 3200,
    d30_billed: 420,
    d30_spread: 84,
    d30_recharge: 600,
  },
  daily_trend: [
    { date: '2026-10-01', requests: 100, tokens: 10000, billed_amount: 12, spread_amount: 2.4, recharge_amount: 0 },
  ],
  primary_domain: 'partner.example.test',
  cname_target: 'cname.example.test',
  active_groups_count: 1,
  open_tickets_count: 1,
  two_factor_enabled: true,
}

function mountView() {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/', component: { template: '<div />' } },
      { path: '/subsite-admin', component: { template: '<div />' } },
      { path: '/dashboard', component: { template: '<div />' } },
    ],
  })
  return mount(SubsiteAdminView, {
    global: {
      plugins: [router],
      stubs: {
        AppLayout: { template: '<div><slot /></div>' },
        PageToolbar: { template: '<div><slot name="left" /><slot name="right" /></div>' },
        UserPageHeader: {
          props: ['title', 'description'],
          template: '<header><h1>{{ title }}</h1><slot name="badge" /><slot name="actions" /></header>',
        },
        BaseDialog: {
          props: ['show', 'title'],
          template: '<div v-if="show" data-testid="base-dialog"><h3>{{ title }}</h3><slot /><slot name="footer" /></div>',
        },
        ConfirmDialog: {
          props: ['show', 'title', 'message'],
          emits: ['confirm', 'cancel'],
          template: '<div v-if="show" data-testid="confirm-dialog"><button data-testid="confirm-yes" @click="$emit(\'confirm\')">yes</button></div>',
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

async function clickTab(wrapper: ReturnType<typeof mountView>, label: string) {
  const tab = wrapper.findAll('[role="tab"]').find((el) => el.text().includes(label))
  expect(tab, `expected tab "${label}" to exist`).toBeTruthy()
  await tab!.trigger('mousedown', { button: 0 })
  await tab!.trigger('click')
  await flushPromises()
}

describe('SubsiteAdminView', () => {
  beforeEach(() => {
    localStorage.clear()
    Object.values(apiMock).forEach((fn) => fn.mockReset())
    showSuccessMock.mockReset()
    showErrorMock.mockReset()
    showWarningMock.mockReset()
    apiMock.getOverview.mockResolvedValue(sampleOverview)
    apiMock.listDomains.mockResolvedValue({
      items: [
        {
          id: 201,
          subsite_id: 101,
          domain: 'partner.example.test',
          verify_token: 'tok-201',
          cert_status: 'active',
          is_primary: true,
          status: 'active',
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-01T00:00:00Z',
        },
      ],
      cname_target: 'cname.example.test',
    })
    apiMock.getBrand.mockResolvedValue({
      site_name: 'Partner Demo AI',
      logo_url: '',
      contact_url: 'https://support.example.test',
      footer_text: 'Partner Footer',
      show_main_announcements: true,
    })
    apiMock.listAnnouncements.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 50, pages: 1 })
    apiMock.listGroups.mockResolvedValue({
      items: [
        {
          group_id: 1,
          group_name: 'Claude Core',
          platform: 'anthropic',
          floor_rate_multiplier: 1.1,
          max_rate_multiplier: 3.3,
          rate_multiplier: 1.4,
          enabled: true,
          display_name: 'Claude Subsite',
          description: 'Fast',
          sort_order: 1,
        },
      ],
    })
    apiMock.listUsers.mockResolvedValue({
      items: [
        {
          id: 910001,
          email: 'sub-user-1@example.test',
          username: 'user1',
          status: 'active',
          balance: 20,
          total_spent: 50,
          total_recharged: 70,
          allowed_groups: null,
          group_rates: {},
          created_at: '2026-10-01T00:00:00Z',
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    apiMock.getUser.mockResolvedValue({
      id: 910001,
      email: 'sub-user-1@example.test',
      username: 'user1',
      status: 'active',
      balance: 20,
      total_spent: 50,
      total_recharged: 70,
      allowed_groups: null,
      group_rates: {},
      created_at: '2026-10-01T00:00:00Z',
    })
    apiMock.listUserApiKeys.mockResolvedValue([
      {
        id: 401,
        name: 'App Key',
        key_prefix: 'demo-key-',
        key_masked: 'demo-key-****1001',
        status: 'active',
        created_at: '2026-10-01T00:00:00Z',
      },
    ])
    apiMock.listRedeemCodes.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20, pages: 1 })
    apiMock.listTickets.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20, pages: 1 })
  })

  it('renders not-owner state cleanly when overview returns 403', async () => {
    apiMock.getOverview.mockRejectedValueOnce({ status: 403, message: 'Forbidden' })
    const wrapper = mountView()
    await flushPromises()
    expect(wrapper.find('[data-testid="subsite-not-owner"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('renders retryable load error instead of not-owner when 403 is STEP_UP_CANCELLED', async () => {
    apiMock.getOverview.mockRejectedValueOnce({ status: 403, code: 'STEP_UP_CANCELLED', message: 'Step-up cancelled' })
    const wrapper = mountView()
    await flushPromises()
    expect(wrapper.find('[data-testid="subsite-not-owner"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('Step-up cancelled')
    wrapper.unmount()
  })

  it('enforces FQDN domain validation and verifies TXT on pending domain', async () => {
    apiMock.addDomain.mockResolvedValue({
      id: 202,
      subsite_id: 101,
      domain: 'new.example.test',
      verify_token: 'tok-202',
      cert_status: 'pending_dns',
      is_primary: false,
      status: 'pending',
      created_at: '2026-10-01T00:00:00Z',
      updated_at: '2026-10-01T00:00:00Z',
    })
    apiMock.verifyDomainDNS.mockResolvedValue({
      verified: true,
      domain: { id: 202, status: 'dns_verified', cert_status: 'pending_dns' },
    })
    const wrapper = mountView()
    await flushPromises()

    await clickTab(wrapper, 'subsiteAdmin.tabs.domains')

    await wrapper.get('[data-testid="add-domain-input"]').setValue('127.0.0.1')
    await wrapper.get('[data-testid="domain-wizard-step-1"]').trigger('submit')
    expect(apiMock.addDomain).not.toHaveBeenCalled()
    expect(showErrorMock).toHaveBeenCalledWith('subsiteAdmin.domains.invalidDomain')

    apiMock.listDomains.mockResolvedValueOnce({
      items: [
        {
          id: 201,
          subsite_id: 101,
          domain: 'partner.example.test',
          verify_token: 'tok-201',
          cert_status: 'active',
          is_primary: true,
          status: 'active',
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-01T00:00:00Z',
        },
        {
          id: 202,
          subsite_id: 101,
          domain: 'new.example.test',
          verify_token: 'tok-202',
          cert_status: 'pending_dns',
          is_primary: false,
          status: 'pending',
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-01T00:00:00Z',
        },
      ],
      cname_target: 'cname.example.test',
    })

    await wrapper.get('[data-testid="add-domain-input"]').setValue('new.example.test')
    await wrapper.get('[data-testid="domain-wizard-step-1"]').trigger('submit')
    await flushPromises()
    expect(apiMock.addDomain).toHaveBeenCalledWith({ domain: 'new.example.test', is_primary: false })

    await wrapper.get('[data-testid="verify-domain-202"]').trigger('click')
    await flushPromises()
    expect(apiMock.verifyDomainDNS).toHaveBeenCalledWith(202)
    wrapper.unmount()
  })

  it('persists, resumes, and discards localStorage domain drafts and toggles provider host format', async () => {
    localStorage.setItem(
      'subsite_domain_wizard_draft:101',
      JSON.stringify({
        version: 1,
        domain: 'draft.partner.example.test',
        provider: 'aliyun',
        is_primary: true,
        step: 1,
        activeDomainId: null,
        updatedAt: Date.now(),
      }),
    )

    const wrapper = mountView()
    await flushPromises()
    await clickTab(wrapper, 'subsiteAdmin.tabs.domains')

    expect(wrapper.find('[data-testid="domain-draft-banner"]').exists()).toBe(true)
    await wrapper.get('[data-testid="resume-domain-draft-btn"]').trigger('click')
    await flushPromises()
    expect((wrapper.get('[data-testid="add-domain-input"]').element as HTMLInputElement).value).toBe('draft.partner.example.test')
    expect((wrapper.get('[data-testid="dns-provider-aliyun"]').element as HTMLInputElement).checked).toBe(true)

    localStorage.setItem(
      'subsite_domain_wizard_draft:101',
      JSON.stringify({
        version: 1,
        domain: 'discard-me.example.test',
        provider: 'cloudflare',
        is_primary: false,
        step: 1,
        activeDomainId: null,
        updatedAt: Date.now(),
      }),
    )
    const wrapper2 = mountView()
    await flushPromises()
    await clickTab(wrapper2, 'subsiteAdmin.tabs.domains')
    await wrapper2.get('[data-testid="discard-domain-draft-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper2.find('[data-testid="domain-draft-banner"]').exists()).toBe(false)
    expect(localStorage.getItem('subsite_domain_wizard_draft:101')).toBeNull()
    wrapper.unmount()
    wrapper2.unmount()
  })

  it('resumes multi-stage server domains, toggles prefix/full TXT host, runs check-cname and check-https, and collapses live DNS details', async () => {
    apiMock.listDomains.mockResolvedValue({
      items: [
        {
          id: 201,
          subsite_id: 101,
          domain: 'partner.example.test',
          verify_token: 'tok-201',
          cert_status: 'active',
          is_primary: true,
          status: 'active',
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-01T00:00:00Z',
        },
        {
          id: 202,
          subsite_id: 101,
          domain: 'staging.partner.example.test',
          verify_token: 'tok-202',
          cert_status: 'pending_dns',
          is_primary: false,
          status: 'pending',
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-01T00:00:00Z',
        },
        {
          id: 204,
          subsite_id: 101,
          domain: 'api-eu.partner.example.test',
          verify_token: 'tok-204',
          cert_status: 'pending_dns',
          is_primary: false,
          status: 'dns_verified',
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-01T00:00:00Z',
        },
        {
          id: 205,
          subsite_id: 101,
          domain: 'edge.partner.example.test',
          verify_token: 'tok-205',
          cert_status: 'pending_cert',
          is_primary: false,
          status: 'active',
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-01T00:00:00Z',
        },
      ],
      cname_target: 'cname.example.test',
    })
    apiMock.checkDomainCNAME.mockResolvedValue({
      domain: { id: 204, status: 'dns_verified', cert_status: 'pending_dns' },
      matched: true,
      cname_target: 'cname.example.test',
      resolved_cname: 'cname.example.test',
      target_configured: true,
      message: 'CNAME matched',
    })
    apiMock.checkDomainHTTPS.mockResolvedValue({
      domain: { id: 205, status: 'active', cert_status: 'active' },
      reachable: true,
      status_code: 200,
      cert_status: 'active',
      message: 'HTTPS active',
    })

    const wrapper = mountView()
    await flushPromises()
    await clickTab(wrapper, 'subsiteAdmin.tabs.domains')

    // Live domain 201 has DNS collapsed by default until toggled
    expect(wrapper.find('[data-testid="domain-dns-details-201"]').exists()).toBe(false)
    await wrapper.get('[data-testid="toggle-dns-domain-201"]').trigger('click')
    expect(wrapper.find('[data-testid="domain-dns-details-201"]').exists()).toBe(true)

    // Auto-resumed pending domain 202 on Step 2; check full vs prefix toggle
    expect(wrapper.find('[data-testid="domain-wizard-step-2"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="wizard-txt-host"]').text()).toBe('_kedaya-verify.staging.partner.example.test')
    await wrapper.get('[data-testid="dns-host-mode-prefix"]').trigger('click')
    expect(wrapper.get('[data-testid="wizard-txt-host"]').text()).toBe('_kedaya-verify.staging.partner')

    // Resume dns_verified domain 204 -> Step 3 + proxy-off badge + check-cname
    await wrapper.get('[data-testid="resume-domain-204"]').trigger('click')
    expect(wrapper.find('[data-testid="domain-wizard-step-3"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="cname-proxy-off-badge"]').exists()).toBe(true)
    await wrapper.get('[data-testid="wizard-check-cname-btn"]').trigger('click')
    await flushPromises()
    expect(apiMock.checkDomainCNAME).toHaveBeenCalledWith(204)
    expect(wrapper.find('[data-testid="wizard-cname-check-result"]').exists()).toBe(true)

    // Resume active + pending_cert domain 205 -> keeps Step 3 CNAME reachable, advances to Step 4 HTTPS, and supports Back to Step 3
    await wrapper.get('[data-testid="resume-domain-205"]').trigger('click')
    expect(wrapper.find('[data-testid="domain-wizard-step-3"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="wizard-auto-activated-badge"]').exists()).toBe(true)
    await wrapper.get('[data-testid="wizard-next-https-btn"]').trigger('click')
    expect(wrapper.find('[data-testid="domain-wizard-step-4"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="wizard-step4-back-btn"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="wizard-visit-https-link"]').attributes('href')).toBe('https://edge.partner.example.test')
    await wrapper.get('[data-testid="wizard-check-https-btn"]').trigger('click')
    await flushPromises()
    expect(apiMock.checkDomainHTTPS).toHaveBeenCalledWith(205)
    wrapper.unmount()
  })

  it('preserves edited drafts after going Back, guards against late verify responses, and keeps CNAME step on auto-approve', async () => {
    const { extractSubsiteDnsHostPrefix } = await import('@/utils/subsiteFormat')
    expect(extractSubsiteDnsHostPrefix('api.example.id.au')).toBe('api')
    expect(extractSubsiteDnsHostPrefix('_kedaya-verify.api.example.id.au')).toBe('_kedaya-verify.api')
    expect(extractSubsiteDnsHostPrefix('example.id.au')).toBe('@')

    apiMock.listDomains.mockResolvedValue({
      items: [
        {
          id: 301,
          subsite_id: 101,
          domain: 'a.partner.example.test',
          verify_token: 'tok-301',
          cert_status: 'pending_dns',
          is_primary: false,
          status: 'pending',
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-01T00:00:00Z',
        },
        {
          id: 302,
          subsite_id: 101,
          domain: 'b.partner.example.test',
          verify_token: 'tok-302',
          cert_status: 'pending_dns',
          is_primary: false,
          status: 'pending',
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-01T00:00:00Z',
        },
      ],
      cname_target: 'cname.example.test',
    })

    let resolveVerifyA!: (val: unknown) => void
    apiMock.verifyDomainDNS.mockImplementationOnce(
      () => new Promise((resolve) => {
        resolveVerifyA = resolve
      }),
    )

    const wrapper = mountView()
    await flushPromises()
    await clickTab(wrapper, 'subsiteAdmin.tabs.domains')

    // Start verifying domain 301 (pending), then switch wizard selection to domain 302 before 301 resolves
    expect(wrapper.find('[data-testid="domain-wizard-step-2"]').exists()).toBe(true)
    const verifyClick = wrapper.get('[data-testid="wizard-verify-txt-btn"]').trigger('click')
    await wrapper.get('[data-testid="resume-domain-302"]').trigger('click')
    resolveVerifyA({
      verified: true,
      domain: { id: 301, status: 'active', cert_status: 'pending_cert' },
    })
    await verifyClick
    await flushPromises()
    // Wizard must stay on domain 302 (Step 2) instead of snapping back to 301
    expect(wrapper.get('[data-testid="wizard-txt-host"]').text()).toContain('b.partner.example.test')

    // Auto-approved TXT verification for currently selected 302 advances to Step 3 (CNAME), not skipping to Step 4
    apiMock.verifyDomainDNS.mockResolvedValueOnce({
      verified: true,
      domain: { id: 302, status: 'active', cert_status: 'pending_cert' },
    })
    apiMock.listDomains.mockResolvedValueOnce({
      items: [
        {
          id: 301,
          subsite_id: 101,
          domain: 'a.partner.example.test',
          verify_token: 'tok-301',
          cert_status: 'pending_dns',
          is_primary: false,
          status: 'pending',
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-01T00:00:00Z',
        },
        {
          id: 302,
          subsite_id: 101,
          domain: 'b.partner.example.test',
          verify_token: 'tok-302',
          cert_status: 'pending_cert',
          is_primary: false,
          status: 'active',
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-01T00:00:00Z',
        },
      ],
      cname_target: 'cname.example.test',
    })
    await wrapper.get('[data-testid="wizard-verify-txt-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="domain-wizard-step-3"]').exists()).toBe(true)

    // Going Back to Step 1 and editing domain name clears activeDomainId in saved draft
    await wrapper.get('[data-testid="resume-domain-301"]').trigger('click')
    const backBtn = wrapper
      .findAll('[data-testid="domain-wizard-step-2"] button')
      .find((b) => b.text().includes('subsiteAdmin.domains.backStep'))
    expect(backBtn).toBeTruthy()
    await backBtn!.trigger('click')
    await wrapper.get('[data-testid="add-domain-input"]').setValue('edited-new.example.test')
    await flushPromises()

    const saved = JSON.parse(localStorage.getItem('subsite_domain_wizard_draft:101') || '{}') as {
      domain?: string
      activeDomainId?: number | null
    }
    expect(saved.domain).toBe('edited-new.example.test')
    expect(saved.activeDomainId).toBeNull()
    wrapper.unmount()
  })

  it('displays self-hiding onboarding checklist on overview and hides after completion or dismiss', async () => {
    const wrapper = mountView()
    await flushPromises()

    expect(wrapper.find('[data-testid="subsite-onboarding-checklist"]').exists()).toBe(true)
    await wrapper.get('[data-testid="onboarding-copy-share-btn"]').trigger('click')
    await flushPromises()
    expect(copyToClipboardMock).toHaveBeenCalledWith('https://partner.example.test', 'subsiteAdmin.overview.onboarding.linkCopied')
    expect(wrapper.find('[data-testid="subsite-onboarding-checklist"]').exists()).toBe(false)

    localStorage.clear()
    const wrapper2 = mountView()
    await flushPromises()
    expect(wrapper2.find('[data-testid="subsite-onboarding-checklist"]').exists()).toBe(true)
    await wrapper2.get('[data-testid="onboarding-dismiss-btn"]').trigger('click')
    expect(wrapper2.find('[data-testid="subsite-onboarding-checklist"]').exists()).toBe(false)
    wrapper.unmount()
    wrapper2.unmount()
  })

  it('blocks SVG logos and non-HTTPS contact URLs on brand update', async () => {
    const wrapper = mountView()
    await flushPromises()

    await clickTab(wrapper, 'subsiteAdmin.tabs.brand')

    await wrapper.get('[data-testid="brand-logo-url"]').setValue('https://cdn.example.test/evil.svg')
    expect(wrapper.get('[data-testid="brand-save-btn"]').attributes('disabled')).toBeDefined()

    await wrapper.get('[data-testid="brand-logo-url"]').setValue('https://cdn.example.test/logo.png')
    await wrapper.get('[data-testid="brand-contact-url"]').setValue('javascript:alert(1)')
    await wrapper.get('[data-testid="subsite-panel-brand"] form').trigger('submit')
    expect(apiMock.updateBrand).not.toHaveBeenCalled()
    expect(showErrorMock).toHaveBeenCalledWith('subsiteAdmin.brand.invalidContactUrl')
    wrapper.unmount()
  })

  it('enforces floor and cap markup guardrails when editing group pricing', async () => {
    apiMock.updateGroup.mockResolvedValue({ group_id: 1, rate_multiplier: 1.8 })
    const wrapper = mountView()
    await flushPromises()

    await clickTab(wrapper, 'subsiteAdmin.tabs.pricing')

    await wrapper.get('[data-testid="edit-group-1"]').trigger('click')
    await flushPromises()

    await wrapper.get('[data-testid="edit-group-rate-input"]').setValue('0.9')
    expect(wrapper.find('[data-testid="edit-group-rate-error"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="edit-group-save-btn"]').attributes('disabled')).toBeDefined()

    await wrapper.get('[data-testid="edit-group-rate-input"]').setValue('1.8')
    await wrapper.get('#subsite-group-form').trigger('submit')
    await flushPromises()
    expect(apiMock.updateGroup).toHaveBeenCalledWith(1, expect.objectContaining({ rate_multiplier: 1.8 }))
    wrapper.unmount()
  })

  it('supports 2FA-gated password reset with receipt and masked API key disable for downstream users', async () => {
    apiMock.resetUserPassword.mockResolvedValue({
      message: 'ok',
      temp_password: 'TempOnce#99',
    })
    apiMock.disableUserApiKey.mockResolvedValue({ message: 'disabled' })

    const wrapper = mountView()
    await flushPromises()

    await clickTab(wrapper, 'subsiteAdmin.tabs.users')

    await wrapper.get('[data-testid="manage-user-910001"]').trigger('click')
    await flushPromises()

    expect(wrapper.text()).toContain('demo-key-****1001')

    await wrapper.get('[data-testid="reset-password-reason-input"]').setValue('User lost access')
    await wrapper.get('[data-testid="reset-password-submit"]').trigger('click')
    await flushPromises()
    expect(apiMock.resetUserPassword).toHaveBeenCalledWith(910001, {
      mode: 'reset_link',
      reason: 'User lost access',
    })
    expect(wrapper.find('[data-testid="reset-password-receipt"]').exists()).toBe(true)

    await wrapper.get('[data-testid="disable-user-key-401"]').trigger('click')
    await wrapper.get('[data-testid="confirm-yes"]').trigger('click')
    await flushPromises()
    expect(apiMock.disableUserApiKey).toHaveBeenCalledWith(910001, 401)
    wrapper.unmount()
  })

  it('blocks http:// and percent-encoded SVG logos, validates redeem bounds/funds, and creates support tickets', async () => {
    apiMock.createTicket.mockResolvedValue({ id: 1002, subject: 'Cert help', status: 'open', messages: [] })
    const wrapper = mountView()
    await flushPromises()

    await clickTab(wrapper, 'subsiteAdmin.tabs.brand')
    await wrapper.get('[data-testid="brand-logo-url"]').setValue('http://cdn.example.test/logo.png')
    expect(wrapper.find('[data-testid="brand-logo-error"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="brand-save-btn"]').attributes('disabled')).toBeDefined()

    await wrapper.get('[data-testid="brand-logo-url"]').setValue('https://cdn.example.test/logo.%73vg')
    expect(wrapper.find('[data-testid="brand-logo-error"]').exists()).toBe(true)

    await clickTab(wrapper, 'subsiteAdmin.tabs.tickets')
    await wrapper.get('[data-testid="open-create-ticket-btn"]').trigger('click')
    await wrapper.get('[data-testid="create-ticket-subject-input"]').setValue('Cert help')
    await wrapper.get('[data-testid="create-ticket-content-input"]').setValue('Please check DNS propagation')
    await wrapper.get('#create-subsite-ticket-form').trigger('submit')
    await flushPromises()
    expect(apiMock.createTicket).toHaveBeenCalledWith({
      subject: 'Cert help',
      content: 'Please check DNS propagation',
    })

    await clickTab(wrapper, 'subsiteAdmin.tabs.finance')
    await wrapper.get('[data-testid="open-create-redeem-btn"]').trigger('click')
    await wrapper.get('[data-testid="redeem-value-input"]').setValue('50')
    await wrapper.get('[data-testid="redeem-count-input"]').setValue('5')
    await wrapper.get('#create-redeem-form').trigger('submit')
    expect(apiMock.createRedeemCodes).not.toHaveBeenCalled()
    expect(showErrorMock).toHaveBeenCalledWith('subsiteAdmin.finance.insufficientFunds')
    wrapper.unmount()
  })

  it('applies one-click bulk pricing setup with guardrail clamping in a single batch call', async () => {
    apiMock.listGroups.mockResolvedValue({
      items: [
        {
          group_id: 10,
          group_name: 'DeepSeek Official',
          platform: 'deepseek',
          floor_rate_multiplier: 0.3,
          max_rate_multiplier: 0.9,
          rate_multiplier: 0.3,
          enabled: false,
          display_name: 'DeepSeek Official',
          description: '',
          sort_order: 0,
        },
        {
          group_id: 11,
          group_name: 'Team Stable',
          platform: 'openai',
          floor_rate_multiplier: 0.02,
          max_rate_multiplier: 0.06,
          rate_multiplier: 0.02,
          enabled: false,
          display_name: 'Team Stable',
          description: 'Fast',
          sort_order: 2,
        },
      ],
      max_markup_ratio: 3,
    })
    apiMock.batchUpdateGroups.mockResolvedValue({
      items: [
        {
          group_id: 10,
          group_name: 'DeepSeek Official',
          platform: 'deepseek',
          floor_rate_multiplier: 0.3,
          max_rate_multiplier: 0.9,
          rate_multiplier: 0.9,
          enabled: true,
          display_name: 'DeepSeek Official',
          description: '',
          sort_order: 0,
        },
        {
          group_id: 11,
          group_name: 'Team Stable',
          platform: 'openai',
          floor_rate_multiplier: 0.02,
          max_rate_multiplier: 0.06,
          rate_multiplier: 0.06,
          enabled: true,
          display_name: 'Team Stable',
          description: 'Fast',
          sort_order: 2,
        },
      ],
      updated_count: 2,
      max_markup_ratio: 3,
    })

    const wrapper = mountView()
    await flushPromises()
    await clickTab(wrapper, 'subsiteAdmin.tabs.pricing')

    // Default: show_all + 20% over floor -> 0.36 and 0.024
    await wrapper.get('[data-testid="owner-quick-apply-groups-btn"]').trigger('click')
    await flushPromises()
    expect(apiMock.batchUpdateGroups).toHaveBeenCalledWith([
      {
        group_id: 10,
        enabled: true,
        display_name: 'DeepSeek Official',
        description: '',
        rate_multiplier: 0.36,
        sort_order: 0,
      },
      {
        group_id: 11,
        enabled: true,
        display_name: 'Team Stable',
        description: 'Fast',
        rate_multiplier: 0.024,
        sort_order: 2,
      },
    ])

    // Setting 500% markup auto-clamps safely to each group's 3x ceiling (0.9 and 0.06)
    // and closes any open single-group editor so stale pre-batch rates cannot overwrite it.
    await wrapper.get('[data-testid="edit-group-10"]').trigger('click')
    expect(wrapper.find('#subsite-group-form').exists()).toBe(true)

    await wrapper.get('[data-testid="owner-quick-pricing-value"]').setValue('   ')
    await wrapper.get('[data-testid="owner-quick-apply-groups-btn"]').trigger('click')
    expect(apiMock.batchUpdateGroups).toHaveBeenCalledTimes(1)
    expect(showErrorMock).toHaveBeenCalledWith('subsiteAdmin.pricing.quickSetup.invalidPercent')

    await wrapper.get('[data-testid="owner-quick-pricing-value"]').setValue('500')
    await wrapper.get('[data-testid="owner-quick-apply-groups-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('#subsite-group-form').exists()).toBe(false)
    expect(apiMock.batchUpdateGroups).toHaveBeenLastCalledWith([
      expect.objectContaining({ group_id: 10, enabled: true, rate_multiplier: 0.9 }),
      expect.objectContaining({ group_id: 11, enabled: true, rate_multiplier: 0.06 }),
    ])
    wrapper.unmount()
  })
})
