import { nextTick, ref } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import DataTable from '@/components/common/DataTable.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import SubsiteAdminView from '@/views/user/SubsiteAdminView.vue'

const {
  apiMock,
  showSuccessMock,
  showErrorMock,
  showWarningMock,
  showInfoMock,
  fetchPublicSettingsMock,
  refreshUserMock,
  copyToClipboardMock,
} = vi.hoisted(() => ({
  apiMock: {
    getOverview: vi.fn(),
    getBrand: vi.fn(),
    updateBrand: vi.fn(),
    getDisplayPreferences: vi.fn(),
    updateDisplayPreferences: vi.fn(),
    listDomains: vi.fn(),
    addDomain: vi.fn(),
    verifyDomainDNS: vi.fn(),
    checkDomainCNAME: vi.fn(),
    checkDomainHTTPS: vi.fn(),
    deleteDomain: vi.fn(),
    listGroups: vi.fn(),
    getGroupAutoSyncRule: vi.fn(),
    updateGroupAutoSyncRule: vi.fn(),
    listAssignableGroups: vi.fn(),
    listGroupModels: vi.fn(),
    updateGroup: vi.fn(),
    batchUpdateGroups: vi.fn(),
    listGroupToggleHistory: vi.fn(),
    listAnnouncements: vi.fn(),
    createAnnouncement: vi.fn(),
    updateAnnouncement: vi.fn(),
    deleteAnnouncement: vi.fn(),
    listUsers: vi.fn(),
    createUser: vi.fn(),
    getUser: vi.fn(),
    updateUserStatus: vi.fn(),
    updateUserAllowedGroups: vi.fn(),
    updateUserNote: vi.fn(),
    setUserGroupRate: vi.fn(),
    deleteUserGroupRate: vi.fn(),
    resetUserPassword: vi.fn(),
    listUserApiKeys: vi.fn(),
    disableUserApiKey: vi.fn(),
    restoreUserApiKey: vi.fn(),
    softDeleteUser: vi.fn(),
    listOrders: vi.fn(),
    getOrder: vi.fn(),
    requestOrderRefund: vi.fn(),
    getUserClawbackPreview: vi.fn(),
    clawbackUserBonus: vi.fn(),
    clawbackUserBalance: vi.fn(),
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
    uploadTicketAttachment: vi.fn(),
    deletePendingTicketAttachment: vi.fn(),
    fetchTicketAttachmentBlob: vi.fn(),
    updateTicketStatus: vi.fn(),
    listAuditLogs: vi.fn(),
    getSecurityConfig: vi.fn(),
    updateSecurityCaptcha: vi.fn(),
    updateSecurityOAuth: vi.fn(),
    updateSecuritySMTP: vi.fn(),
    testSecuritySMTP: vi.fn(),
    getAffiliateConfig: vi.fn(),
    updateAffiliateConfig: vi.fn(),
    listAffiliateUserRates: vi.fn(),
    setUserAffiliateRate: vi.fn(),
    deleteUserAffiliateRate: vi.fn(),
    listSelfOperatedAccounts: vi.fn(),
    getSelfOperatedAccount: vi.fn(),
    createSelfOperatedAccount: vi.fn(),
    updateSelfOperatedAccount: vi.fn(),
    toggleSelfOperatedAccountStatus: vi.fn(),
    deleteSelfOperatedAccount: vi.fn(),
    listSelfOperatedGroups: vi.fn(),
    getSelfOperatedGroup: vi.fn(),
    createSelfOperatedGroup: vi.fn(),
    updateSelfOperatedGroup: vi.fn(),
    toggleSelfOperatedGroupStatus: vi.fn(),
    switchSelfOperatedGroupFundingMode: vi.fn(),
    bindSelfOperatedGroupAccounts: vi.fn(),
    deleteSelfOperatedGroup: vi.fn(),
    getSelfOperatedAccountTestUrl: vi.fn((id: number) => `/api/v1/subsite-admin/self-operated/accounts/${id}/test`),
    getSelfOperatedAccountModels: vi.fn(),
    syncSelfOperatedAccountModels: vi.fn(),
    syncSelfOperatedAccountModelsPreview: vi.fn(),
    setSelfOperatedUpstreamBillingProbeConfig: vi.fn(),
    probeSelfOperatedUpstreamBilling: vi.fn(),
    probeSelfOperatedUpstreamBillingBatch: vi.fn(),
    getSelfOperatedUpstreamBillingRatesWithEtag: vi.fn(),
    listSelfOperatedChannels: vi.fn(),
    getSelfOperatedChannel: vi.fn(),
    createSelfOperatedChannel: vi.fn(),
    updateSelfOperatedChannel: vi.fn(),
    deleteSelfOperatedChannel: vi.fn(),
    getSelfOperatedChannelModelPricing: vi.fn(),
    syncSelfOperatedChannelPricingModels: vi.fn(),
    listBonusRedeemCodes: vi.fn(),
    createBonusRedeemCodes: vi.fn(),
    revokeBonusRedeemCode: vi.fn(),
    duplicateSelfOperatedAccount: vi.fn(),
    batchSelfOperatedAccounts: vi.fn(),
    duplicateSelfOperatedGroup: vi.fn(),
    batchSelfOperatedGroups: vi.fn(),
    batchUpdateUsers: vi.fn(),
    batchRevokeRedeemCodes: vi.fn(),
    batchRevokeBonusRedeemCodes: vi.fn(),
    batchUpdateTickets: vi.fn(),
    batchUpdateAffiliateUserRates: vi.fn(),
    batchUpdateAnnouncements: vi.fn(),
    listUsage: vi.fn(),
    getUsageStats: vi.fn(),
    getUsageTrend: vi.fn(),
    getUsageModels: vi.fn(),
    exportUsageCsv: vi.fn(),
    searchUsageUsers: vi.fn(),
    searchUsageApiKeys: vi.fn(),
    listUsageGroups: vi.fn(),
  },
  showSuccessMock: vi.fn(),
  showErrorMock: vi.fn(),
  showWarningMock: vi.fn(),
  showInfoMock: vi.fn(),
  fetchPublicSettingsMock: vi.fn(),
  refreshUserMock: vi.fn(),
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
    t: (key: string) =>
      key === 'subsiteAdmin.finance.auditTargets.wallet' ? 'LocalizedWallet' : key,
    locale: ref('en'),
  }),
}))

vi.mock('@/stores', () => ({
  useAppStore: () => ({
    showSuccess: (...args: unknown[]) => showSuccessMock(...args),
    showError: (...args: unknown[]) => showErrorMock(...args),
    showWarning: (...args: unknown[]) => showWarningMock(...args),
    showInfo: (...args: unknown[]) => showInfoMock(...args),
    fetchPublicSettings: (...args: unknown[]) => fetchPublicSettingsMock(...args),
  }),
  useAuthStore: () => ({
    refreshUser: (...args: unknown[]) => refreshUserMock(...args),
  }),
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showSuccess: (...args: unknown[]) => showSuccessMock(...args),
    showError: (...args: unknown[]) => showErrorMock(...args),
    showWarning: (...args: unknown[]) => showWarningMock(...args),
    showInfo: (...args: unknown[]) => showInfoMock(...args),
    fetchPublicSettings: (...args: unknown[]) => fetchPublicSettingsMock(...args),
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

const ASYNC_TAB_READY_SELECTORS: Record<string, string> = {
  'subsiteAdmin.tabs.tickets': '[data-testid="open-create-ticket-btn"]',
  'subsiteAdmin.tabs.finance':
    '[data-testid="open-create-redeem-btn"], [data-testid="subsite-panel-orders"], [data-testid="open-create-bonus-redeem-btn"]',
  'subsiteAdmin.tabs.security': '[data-testid="subsite-panel-security"]',
  'subsiteAdmin.tabs.affiliate': '[data-testid="subsite-panel-affiliate"]',
  'subsiteAdmin.tabs.selfOperated': '[data-testid="subsite-panel-self-operated"]',
  'subsiteAdmin.tabs.usage': '[data-testid="subsite-usage-charts"]',
}

async function clickTab(wrapper: ReturnType<typeof mountView>, label: string) {
  const tab = wrapper.findAll('[role="tab"]').find((el) => el.text().includes(label))
  expect(tab, `expected tab "${label}" to exist`).toBeTruthy()
  await tab!.trigger('mousedown', { button: 0 })
  await tab!.trigger('click')
  await flushPromises()
  const readySelector = ASYNC_TAB_READY_SELECTORS[label]
  if (readySelector) {
    await vi.waitFor(
      async () => {
        await flushPromises()
        expect(wrapper.find(readySelector).exists()).toBe(true)
      },
      { timeout: 5000 },
    )
  }
  await flushPromises()
}

describe('SubsiteAdminView', () => {
  beforeEach(() => {
    localStorage.clear()
    Object.values(apiMock).forEach((fn) => fn.mockReset())
    showSuccessMock.mockReset()
    showErrorMock.mockReset()
    showWarningMock.mockReset()
    showInfoMock.mockReset()
    fetchPublicSettingsMock.mockReset()
    refreshUserMock.mockReset()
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
    apiMock.getDisplayPreferences.mockResolvedValue({
      api_key_platform_order: [],
      channel_status_group_order: [],
      default_smart_routing_enabled: false,
    })
    apiMock.updateDisplayPreferences.mockResolvedValue({
      api_key_platform_order: [],
      channel_status_group_order: [],
      default_smart_routing_enabled: false,
    })
    apiMock.restoreUserApiKey.mockResolvedValue({ id: 401, status: 'active' })
    apiMock.softDeleteUser.mockResolvedValue({ id: 910004, deleted: true })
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
    apiMock.listAssignableGroups.mockResolvedValue({ items: [] })
    apiMock.listGroupModels.mockResolvedValue({ models: [] })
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
    apiMock.listOrders.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20, pages: 1 })
    apiMock.getOrder.mockResolvedValue({
      order: {
        id: 701,
        out_trade_no: 'SUB-DEMO-2026-001',
        user_id: 910001,
        user_email: 'sub-user-1@example.test',
        order_type: 'balance',
        amount: 14,
        pay_amount: 100,
        fee_rate: 0,
        currency: 'CNY',
        payment_type: 'alipay',
        status: 'COMPLETED',
        created_at: '2026-10-01T00:00:00Z',
        refund_amount: 0,
      },
      user_balance: 64.5,
      auditLogs: [],
    })
    apiMock.requestOrderRefund.mockResolvedValue({
      order: { id: 701, status: 'REFUND_REQUESTED', refund_amount: 14 },
      idempotent_replay: false,
    })
    apiMock.getUserClawbackPreview.mockResolvedValue({
      user_id: 910001,
      user_email: 'sub-user-1@example.test',
      username: 'user1',
      bonus_balance: 25,
      user_balance: 20,
      unsettled_balance: 0,
      available_balance: 20,
      owner_net_funded: 15,
      max_balance_clawback: 15,
      owner_debt_balance: 0,
    })
    apiMock.clawbackUserBonus.mockResolvedValue({
      user_id: 910001,
      deducted_amount: 10,
      before_balance: 25,
      after_balance: 15,
      zero_out: false,
    })
    apiMock.clawbackUserBalance.mockResolvedValue({
      user_id: 910001,
      deducted_amount: 5,
      before_balance: 20,
      after_balance: 15,
      debt_offset: 0,
      owner_refunded: 5,
      owner_net_funded_remaining: 10,
      max_deductible_remaining: 10,
    })
    apiMock.listTickets.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20, pages: 1 })
    apiMock.getAffiliateConfig.mockResolvedValue({
      enabled: true,
      rate_percent: 5,
      platform_baseline_percent: 3,
      available_commission: 30,
      owner_balance: 100,
    })
    apiMock.updateAffiliateConfig.mockResolvedValue({
      enabled: true,
      rate_percent: 8,
      platform_baseline_percent: 3,
      available_commission: 30,
      owner_balance: 100,
    })
    apiMock.listAffiliateUserRates.mockResolvedValue({
      items: [
        {
          subsite_id: 101,
          user_id: 910001,
          email: 'sub-user-1@example.test',
          username: 'user1',
          status: 'active',
          rate_percent: 8,
          updated_at: '2026-10-02T00:00:00Z',
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    apiMock.setUserAffiliateRate.mockResolvedValue({ subsite_id: 101, user_id: 910001, rate_percent: 12 })
    apiMock.deleteUserAffiliateRate.mockResolvedValue({ message: 'deleted' })
    apiMock.listSelfOperatedGroups.mockResolvedValue({
      items: [
        {
          id: 8101,
          name: 'Self Claude Bonus',
          description: 'Bonus self-operated',
          platform: 'anthropic',
          rate_multiplier: 1.0,
          is_exclusive: false,
          status: 'active',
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
    apiMock.getSelfOperatedGroup.mockResolvedValue({
      id: 8101,
      name: 'Self Claude Bonus',
      platform: 'anthropic',
      rate_multiplier: 1.0,
      is_exclusive: false,
      status: 'active',
      self_operated_funding_mode: 'bonus_only',
      account_count: 1,
      active_account_count: 1,
      bound_accounts: [
        {
          account_id: 9101,
          name: 'Anthropic Key #1',
          platform: 'anthropic',
          type: 'apikey',
          status: 'active',
          schedulable: true,
          priority: 50,
          rate_multiplier: 1,
        },
      ],
    })
    apiMock.listSelfOperatedAccounts.mockResolvedValue({
      items: [
        {
          id: 9101,
          name: 'Anthropic Key #1',
          platform: 'anthropic',
          type: 'apikey',
          concurrency: 10,
          priority: 50,
          rate_multiplier: 1,
          status: 'active',
          schedulable: true,
          group_ids: [8101],
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-02T00:00:00Z',
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    apiMock.listBonusRedeemCodes.mockResolvedValue({
      items: [
        {
          id: 6201,
          code_prefix: 'BONUS-DEMO',
          code: 'BONUS-DEMO-15',
          value: 15,
          status: 'unused',
          notes: 'Promo',
          created_at: '2026-10-01T00:00:00Z',
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    apiMock.batchSelfOperatedGroups.mockResolvedValue({ total: 1, success_count: 1, failed_count: 0, success_ids: [8101], failed_ids: [] })
    apiMock.batchSelfOperatedAccounts.mockResolvedValue({ total: 1, success_count: 1, failed_count: 0, success_ids: [9101], failed_ids: [] })
    apiMock.batchUpdateUsers.mockResolvedValue({ total: 1, success_count: 1, failed_count: 0, success_ids: [910001], failed_ids: [] })
    apiMock.batchRevokeRedeemCodes.mockResolvedValue({ total: 1, success_count: 1, failed_count: 0, success_ids: [901], failed_ids: [], refunded_amount: 10 })
    apiMock.batchRevokeBonusRedeemCodes.mockResolvedValue({ total: 1, success_count: 1, failed_count: 0, success_ids: [6201], failed_ids: [] })
    apiMock.batchUpdateTickets.mockResolvedValue({ total: 1, success_count: 1, failed_count: 0, success_ids: [1001], failed_ids: [] })
    apiMock.batchUpdateAffiliateUserRates.mockResolvedValue({ total: 1, success_count: 1, failed_count: 0, success_ids: [910001], failed_ids: [] })
    apiMock.batchUpdateAnnouncements.mockResolvedValue({
      total: 1,
      success_count: 1,
      failed_count: 0,
      success_ids: [301],
      failed_ids: [],
      results: [{ id: 301, success: true }],
    })
    apiMock.listUsage.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20, pages: 1 })
    apiMock.getUsageStats.mockResolvedValue({
      total_requests: 0,
      total_input_tokens: 0,
      total_output_tokens: 0,
      total_cache_tokens: 0,
      total_cache_creation_tokens: 0,
      total_cache_read_tokens: 0,
      total_tokens: 0,
      total_cost: 0,
      total_actual_cost: 0,
      total_account_cost: 0,
      average_duration_ms: 0,
    })
    apiMock.getUsageTrend.mockResolvedValue({
      trend: [],
      start_date: '2026-10-01',
      end_date: '2026-10-07',
      granularity: 'day',
    })
    apiMock.getUsageModels.mockResolvedValue({
      models: [],
      start_date: '2026-10-01',
      end_date: '2026-10-07',
    })
    apiMock.exportUsageCsv.mockResolvedValue(new Blob(['\ufeffid\n'], { type: 'text/csv' }))
    apiMock.searchUsageUsers.mockResolvedValue([])
    apiMock.searchUsageApiKeys.mockResolvedValue([])
    apiMock.listUsageGroups.mockResolvedValue([])
  })

  it('renders not-owner state strictly on SUBSITE_NOT_OWNER and retryable load error on generic 403', async () => {
    apiMock.getOverview.mockRejectedValueOnce({ status: 403, reason: 'SUBSITE_NOT_OWNER', message: 'Forbidden' })
    const wrapper = mountView()
    await flushPromises()
    expect(wrapper.find('[data-testid="subsite-not-owner"]').exists()).toBe(true)
    wrapper.unmount()

    apiMock.getOverview.mockRejectedValueOnce({ status: 403, message: 'Forbidden without owner code' })
    const wrapperGeneric = mountView()
    await flushPromises()
    expect(wrapperGeneric.find('[data-testid="subsite-not-owner"]').exists()).toBe(false)
    expect(wrapperGeneric.text()).toContain('Forbidden without owner code')
    wrapperGeneric.unmount()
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

  it('resumes multi-stage server domains in the 3-step TXT-free wizard, toggles prefix/full CNAME host, runs check-cname (including A-record match) and check-https, and collapses live DNS details', async () => {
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
      resolved_cname: '',
      target_configured: true,
      reason_code: 'a_record_matched',
      message: 'A/AAAA matched edge IP',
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

    // Live domain 201 has DNS collapsed by default until toggled (CNAME-only, no TXT block)
    expect(wrapper.find('[data-testid="domain-dns-details-201"]').exists()).toBe(false)
    await wrapper.get('[data-testid="toggle-dns-domain-201"]').trigger('click')
    const dnsDetails = wrapper.get('[data-testid="domain-dns-details-201"]')
    expect(dnsDetails.exists()).toBe(true)
    expect(dnsDetails.text()).not.toContain('_kedaya-verify')
    expect(dnsDetails.text()).toContain('CNAME')
    expect(dnsDetails.text()).toContain('partner.example.test')
    expect(dnsDetails.text()).toContain('cname.example.test')
    const copyButtons = dnsDetails.findAll('button[aria-label="common.copy"]')
    expect(copyButtons).toHaveLength(2)
    await copyButtons[0].trigger('click')
    expect(copyToClipboardMock).toHaveBeenCalledWith('partner.example.test')
    await copyButtons[1].trigger('click')
    expect(copyToClipboardMock).toHaveBeenCalledWith('cname.example.test')

    // Auto-resumed pending domain 202 on Step 2 (TXT-free); check full vs prefix toggle on CNAME host
    expect(wrapper.find('[data-testid="domain-wizard-step-2"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="wizard-no-txt-badge"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="wizard-cname-host"]').text()).toBe('staging.partner.example.test')
    await wrapper.get('[data-testid="dns-host-mode-prefix"]').trigger('click')
    expect(wrapper.get('[data-testid="wizard-cname-host"]').text()).toBe('staging.partner')

    // Resume dns_verified domain 204 -> Step 2 with dns_verified badge + proxy-off badge + check-cname (a_record_matched)
    await wrapper.get('[data-testid="resume-domain-204"]').trigger('click')
    expect(wrapper.find('[data-testid="domain-wizard-step-2"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="wizard-dns-verified-badge"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="cname-proxy-off-badge"]').exists()).toBe(true)
    await wrapper.get('[data-testid="wizard-check-cname-btn"]').trigger('click')
    await flushPromises()
    expect(apiMock.checkDomainCNAME).toHaveBeenCalledWith(204)
    expect(wrapper.get('[data-testid="wizard-cname-check-result"]').text()).toContain(
      'subsiteAdmin.domains.aRecordMatched',
    )

    // Resume active + pending_cert domain 205 -> Step 3 HTTPS, supports Back to Step 2 and nextCheckHttps back to Step 3
    await wrapper.get('[data-testid="resume-domain-205"]').trigger('click')
    expect(wrapper.find('[data-testid="domain-wizard-step-3"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="wizard-step3-back-btn"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="wizard-visit-https-link"]').attributes('href')).toBe('https://edge.partner.example.test')
    await wrapper.get('[data-testid="wizard-step3-back-btn"]').trigger('click')
    expect(wrapper.find('[data-testid="domain-wizard-step-2"]').exists()).toBe(true)
    await wrapper.get('[data-testid="wizard-next-https-btn"]').trigger('click')
    expect(wrapper.find('[data-testid="domain-wizard-step-3"]').exists()).toBe(true)
    await wrapper.get('[data-testid="wizard-check-https-btn"]').trigger('click')
    await flushPromises()
    expect(apiMock.checkDomainHTTPS).toHaveBeenCalledWith(205)
    wrapper.unmount()
  })

  it('preserves edited drafts after going Back, guards against late verify responses, and advances directly to Step 3 on auto-activate', async () => {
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
    const verifyClick = wrapper.get('[data-testid="wizard-verify-dns-btn"]').trigger('click')
    await wrapper.get('[data-testid="resume-domain-302"]').trigger('click')
    resolveVerifyA({
      verified: true,
      domain: { id: 301, status: 'active', cert_status: 'pending_cert' },
    })
    await verifyClick
    await flushPromises()
    // Wizard must stay on domain 302 (Step 2) instead of snapping back to 301
    expect(wrapper.get('[data-testid="wizard-cname-host"]').text()).toContain('b.partner.example.test')

    // Unmatched DNS surfaces localized verifyDnsNotMatched warning
    apiMock.verifyDomainDNS.mockResolvedValueOnce({
      verified: false,
      reason_code: 'dns_not_matched',
      domain: { id: 302, status: 'pending', cert_status: 'pending_dns' },
    })
    await wrapper.get('[data-testid="wizard-verify-dns-btn"]').trigger('click')
    await flushPromises()
    expect(showWarningMock).toHaveBeenCalledWith(
      expect.stringContaining('subsiteAdmin.domains.verifyDnsNotMatched'),
    )
    expect(wrapper.find('[data-testid="domain-wizard-step-2"]').exists()).toBe(true)

    // Auto-activated DNS verification for currently selected 302 advances directly to Step 3 (Active & HTTPS)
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
    await wrapper.get('[data-testid="wizard-verify-dns-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="domain-wizard-step-3"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="wizard-visit-https-link"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="wizard-check-https-btn"]').exists()).toBe(true)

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

    // Plain-text contact info (WeChat/QQ/Email) is accepted on brand update.
    apiMock.updateBrand.mockResolvedValueOnce({
      site_name: 'Partner AI',
      site_subtitle: '',
      logo_url: 'https://cdn.example.test/logo.png',
      contact_url: '微信号：kedaya_support',
      footer_text: '',
      model_plaza_description: '',
      show_main_announcements: true,
    })
    await wrapper.get('[data-testid="brand-contact-url"]').setValue('微信号：kedaya_support')
    expect(wrapper.find('[data-testid="brand-contact-error"]').exists()).toBe(false)
    await wrapper.get('[data-testid="subsite-panel-brand"] form').trigger('submit')
    await flushPromises()
    expect(apiMock.updateBrand).toHaveBeenCalledWith(
      expect.objectContaining({ contact_url: '微信号：kedaya_support' }),
    )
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

  it('opens the group publish/hide history modal from the pricing panel', async () => {
    apiMock.listGroupToggleHistory.mockResolvedValue({
      items: [
        {
          id: 7,
          subsite_id: 101,
          group_id: 1,
          group_name: 'Claude Core',
          display_name: 'Claude Subsite',
          old_enabled: false,
          new_enabled: true,
          changed_at: '2026-12-16T08:30:00Z',
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    const wrapper = mountView()
    await flushPromises()

    await clickTab(wrapper, 'subsiteAdmin.tabs.pricing')
    await wrapper.get('[data-testid="open-subsite-group-toggle-history-btn"]').trigger('click')
    await flushPromises()

    expect(apiMock.listGroupToggleHistory).toHaveBeenCalledWith({
      page: 1,
      page_size: 20,
      action: undefined,
      search: undefined,
    })
    expect(wrapper.find('[data-testid="subsite-toggle-history-modal"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="toggle-history-row-7"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('shows user notes in the users table and saves note edits from the manage dialog', async () => {
    apiMock.listUsers.mockResolvedValue({
      items: [
        {
          id: 910001,
          email: 'noted-user@example.test',
          username: 'noted',
          status: 'active',
          balance: 20,
          total_spent: 50,
          total_recharged: 70,
          allowed_groups: null,
          group_rates: {},
          note: 'VIP customer',
          created_at: '2026-10-01T00:00:00Z',
        },
        {
          id: 910002,
          email: 'plain-user@example.test',
          username: 'plain',
          status: 'active',
          balance: 0,
          total_spent: 0,
          total_recharged: 0,
          allowed_groups: null,
          group_rates: {},
          note: '',
          created_at: '2026-10-01T00:00:00Z',
        },
      ],
      total: 2,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    apiMock.getUser.mockResolvedValue({
      id: 910001,
      email: 'noted-user@example.test',
      username: 'noted',
      status: 'active',
      balance: 20,
      total_spent: 50,
      total_recharged: 70,
      allowed_groups: null,
      group_rates: {},
      note: 'VIP customer',
      created_at: '2026-10-01T00:00:00Z',
    })
    apiMock.updateUserNote.mockResolvedValue({
      id: 910001,
      email: 'noted-user@example.test',
      username: 'noted',
      status: 'active',
      balance: 20,
      total_spent: 50,
      total_recharged: 70,
      allowed_groups: null,
      group_rates: {},
      note: 'Updated note',
      created_at: '2026-10-01T00:00:00Z',
    })

    const wrapper = mountView()
    await flushPromises()
    await clickTab(wrapper, 'subsiteAdmin.tabs.users')

    expect(wrapper.get('[data-testid="subsite-user-note-910001"]').text()).toBe('VIP customer')
    expect(wrapper.get('[data-testid="subsite-user-note-910002"]').text()).toBe('-')

    await wrapper.get('[data-testid="manage-user-910001"]').trigger('click')
    await flushPromises()
    const noteInput = wrapper.get('[data-testid="manage-user-note-input"]')
    expect((noteInput.element as HTMLTextAreaElement).value).toBe('VIP customer')
    await noteInput.setValue('Updated note')
    await wrapper.get('[data-testid="manage-user-note-save-btn"]').trigger('click')
    await flushPromises()

    expect(apiMock.updateUserNote).toHaveBeenCalledWith(910001, 'Updated note')
    expect(showSuccessMock).toHaveBeenCalledWith('subsiteAdmin.users.noteSaved')
    expect(wrapper.get('[data-testid="subsite-user-note-910001"]').text()).toBe('Updated note')
    wrapper.unmount()
  })

  it('supports 2FA-gated password reset via email link only and masked API key disable for downstream users', async () => {
    apiMock.resetUserPassword.mockResolvedValue({
      message: 'ok',
      email_sent: true,
      sessions_revoked: true,
    })
    apiMock.disableUserApiKey.mockResolvedValue({ message: 'disabled' })

    const wrapper = mountView()
    await flushPromises()

    await clickTab(wrapper, 'subsiteAdmin.tabs.users')

    await wrapper.get('[data-testid="manage-user-910001"]').trigger('click')
    await flushPromises()

    expect(wrapper.text()).toContain('demo-key-****1001')
    expect(wrapper.find('[data-testid="reset-password-link-only-hint"]').exists()).toBe(true)

    await wrapper.get('[data-testid="reset-password-reason-input"]').setValue('User lost access')
    await wrapper.get('[data-testid="reset-password-submit"]').trigger('click')
    await flushPromises()
    expect(apiMock.resetUserPassword).toHaveBeenCalledWith(910001, {
      mode: 'reset_link',
      reason: 'User lost access',
    })
    expect(wrapper.find('[data-testid="reset-password-receipt"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="reset-password-email-sent"]').exists()).toBe(true)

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

    // Default: show_all + 20% over floor -> 0.36 and 0.024 (now requires explicit confirm)
    await wrapper.get('[data-testid="owner-quick-apply-groups-btn"]').trigger('click')
    expect(wrapper.find('[data-testid="confirm-dialog"]').exists()).toBe(true)
    // Cancelling confirm does NOT submit
    await wrapper.get('[data-testid="confirm-no"]').trigger('click')
    expect(apiMock.batchUpdateGroups).not.toHaveBeenCalled()

    await wrapper.get('[data-testid="owner-quick-apply-groups-btn"]').trigger('click')
    await wrapper.get('[data-testid="confirm-yes"]').trigger('click')
    await flushPromises()
    expect(apiMock.batchUpdateGroups).toHaveBeenCalledWith([
      {
        group_id: 10,
        enabled: true,
        display_name: 'DeepSeek Official',
        description: '',
        hide_description: false,
        rate_multiplier: 0.36,
        sort_order: 0,
      },
      {
        group_id: 11,
        enabled: true,
        display_name: 'Team Stable',
        description: 'Fast',
        hide_description: false,
        rate_multiplier: 0.024,
        sort_order: 2,
      },
    ])

    // Setting 500% markup applies uncapped rates (1.8 and 0.12) without clamping at old 3x ceiling
    // and closes any open single-group editor so stale pre-batch rates cannot overwrite it.
    await wrapper.get('[data-testid="edit-group-10"]').trigger('click')
    expect(wrapper.find('#subsite-group-form').exists()).toBe(true)
    await wrapper.get('[data-testid="edit-group-rate-input"]').setValue('10')
    expect(wrapper.find('[data-testid="edit-group-rate-error"]').exists()).toBe(false)

    await wrapper.get('[data-testid="owner-quick-pricing-value"]').setValue('   ')
    await wrapper.get('[data-testid="owner-quick-apply-groups-btn"]').trigger('click')
    expect(apiMock.batchUpdateGroups).toHaveBeenCalledTimes(1)
    expect(showErrorMock).toHaveBeenCalledWith('subsiteAdmin.pricing.quickSetup.invalidPercent')

    await wrapper.get('[data-testid="owner-quick-pricing-value"]').setValue('500')
    await wrapper.get('[data-testid="owner-quick-apply-groups-btn"]').trigger('click')
    await wrapper.get('[data-testid="confirm-yes"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('#subsite-group-form').exists()).toBe(false)
    expect(apiMock.batchUpdateGroups).toHaveBeenLastCalledWith([
      expect.objectContaining({ group_id: 10, enabled: true, rate_multiplier: 1.8 }),
      expect.objectContaining({ group_id: 11, enabled: true, rate_multiplier: 0.12 }),
    ])
    wrapper.unmount()
  })

  it('supports inline custom group display_name editing, customized badge, modal default reset, and preserves custom names during bulk pricing', async () => {
    apiMock.listGroups.mockResolvedValue({
      items: [
        {
          group_id: 10,
          group_name: 'DeepSeek Official',
          platform: 'deepseek',
          floor_rate_multiplier: 0.3,
          max_rate_multiplier: 0.9,
          rate_multiplier: 0.5,
          enabled: true,
          display_name: 'DeepSeek Official',
          description: 'Original desc',
          sort_order: 1,
        },
      ],
      max_markup_ratio: 3,
    })
    apiMock.updateGroup.mockResolvedValue({
      group_id: 10,
      group_name: 'DeepSeek Official',
      platform: 'deepseek',
      floor_rate_multiplier: 0.3,
      max_rate_multiplier: 0.9,
      rate_multiplier: 0.7,
      enabled: true,
      display_name: 'MAGNECT DeepSeek Pro',
      description: 'Original desc',
      sort_order: 1,
    })
    apiMock.batchUpdateGroups.mockResolvedValue({
      items: [
        {
          group_id: 10,
          group_name: 'DeepSeek Official',
          platform: 'deepseek',
          floor_rate_multiplier: 0.3,
          max_rate_multiplier: 0.9,
          rate_multiplier: 0.36,
          enabled: true,
          display_name: 'MAGNECT DeepSeek Pro',
          description: 'Original desc',
          sort_order: 1,
        },
      ],
      updated_count: 1,
      max_markup_ratio: 3,
    })

    const wrapper = mountView()
    await flushPromises()
    await clickTab(wrapper, 'subsiteAdmin.tabs.pricing')

    // Initially uses platform default name -> no customized badge
    expect(wrapper.find('[data-testid="custom-group-name-badge-10"]').exists()).toBe(false)

    // Inline edit: Enter during IME composition must NOT save; Escape cancels without API call
    await wrapper.get('[data-testid="rename-group-10"]').trigger('click')
    expect(wrapper.find('[data-testid="inline-group-name-editor-10"]').exists()).toBe(true)
    await wrapper.get('[data-testid="inline-group-name-input-10"]').setValue('Temp Draft')
    await wrapper.get('[data-testid="inline-group-name-input-10"]').trigger('keydown.enter', { isComposing: true })
    expect(apiMock.updateGroup).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="inline-group-name-editor-10"]').exists()).toBe(true)
    await wrapper.get('[data-testid="inline-group-name-input-10"]').trigger('keydown.esc')
    expect(wrapper.find('[data-testid="inline-group-name-editor-10"]').exists()).toBe(false)
    expect(apiMock.updateGroup).not.toHaveBeenCalled()

    // Inline edit sends name-only payload (never overwrites concurrent rate_multiplier changes)
    // and adopts authoritative server-returned rate (0.7)
    await wrapper.get('[data-testid="rename-group-10"]').trigger('click')
    await wrapper.get('[data-testid="inline-group-name-input-10"]').setValue('MAGNECT DeepSeek Pro')
    await wrapper.get('[data-testid="inline-group-name-save-10"]').trigger('click')
    await flushPromises()
    expect(apiMock.updateGroup).toHaveBeenCalledWith(10, {
      display_name: 'MAGNECT DeepSeek Pro',
    })
    expect(showSuccessMock).toHaveBeenCalledWith('subsiteAdmin.pricing.renameSuccess')
    expect(wrapper.get('[data-testid="group-display-name-10"]').text()).toBe('MAGNECT DeepSeek Pro')
    expect(wrapper.find('[data-testid="custom-group-name-badge-10"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('0.7x')

    // Quick bulk pricing preserves customized display_name
    await wrapper.get('[data-testid="owner-quick-apply-groups-btn"]').trigger('click')
    await wrapper.get('[data-testid="confirm-yes"]').trigger('click')
    await flushPromises()
    expect(apiMock.batchUpdateGroups).toHaveBeenCalledWith([
      expect.objectContaining({
        group_id: 10,
        display_name: 'MAGNECT DeepSeek Pro',
      }),
    ])

    // Full edit modal offers 1-click reset to platform default name
    await wrapper.get('[data-testid="edit-group-10"]').trigger('click')
    expect(wrapper.find('[data-testid="reset-group-display-name-btn"]').exists()).toBe(true)
    await wrapper.get('[data-testid="reset-group-display-name-btn"]').trigger('click')
    expect((wrapper.get('[data-testid="edit-group-display-name-input"]').element as HTMLInputElement).value).toBe(
      'DeepSeek Official',
    )
    wrapper.unmount()
  })

  it('supports 3-state custom group description (inline edit, hide platform default, reset, modal platform preview, and batch preservation)', async () => {
    apiMock.listGroups.mockResolvedValue({
      items: [
        {
          group_id: 10,
          group_name: 'DeepSeek Official',
          group_description: 'Platform default DeepSeek description',
          platform: 'deepseek',
          floor_rate_multiplier: 0.3,
          max_rate_multiplier: 0.9,
          rate_multiplier: 0.5,
          enabled: true,
          configured: true,
          display_name: 'DeepSeek Official',
          description: '',
          hide_description: false,
          sort_order: 1,
        },
      ],
      max_markup_ratio: 3,
    })
    apiMock.updateGroup
      .mockResolvedValueOnce({
        group_id: 10,
        group_name: 'DeepSeek Official',
        group_description: 'Platform default DeepSeek description',
        platform: 'deepseek',
        floor_rate_multiplier: 0.3,
        max_rate_multiplier: 0.9,
        rate_multiplier: 0.5,
        enabled: true,
        configured: true,
        display_name: 'DeepSeek Official',
        description: 'Fast partner DeepSeek route',
        hide_description: false,
        sort_order: 1,
      })
      .mockResolvedValueOnce({
        group_id: 10,
        group_name: 'DeepSeek Official',
        group_description: 'Platform default DeepSeek description',
        platform: 'deepseek',
        floor_rate_multiplier: 0.3,
        max_rate_multiplier: 0.9,
        rate_multiplier: 0.5,
        enabled: true,
        configured: true,
        display_name: 'DeepSeek Official',
        description: 'Fast partner DeepSeek route',
        hide_description: true,
        sort_order: 1,
      })
    apiMock.batchUpdateGroups.mockResolvedValue({
      items: [
        {
          group_id: 10,
          group_name: 'DeepSeek Official',
          group_description: 'Platform default DeepSeek description',
          platform: 'deepseek',
          floor_rate_multiplier: 0.3,
          max_rate_multiplier: 0.9,
          rate_multiplier: 0.36,
          enabled: true,
          configured: true,
          display_name: 'DeepSeek Official',
          description: 'Fast partner DeepSeek route',
          hide_description: true,
          sort_order: 1,
        },
      ],
      updated_count: 1,
      max_markup_ratio: 3,
    })

    const wrapper = mountView()
    await flushPromises()
    await clickTab(wrapper, 'subsiteAdmin.tabs.pricing')

    // Initially inherits platform default description
    expect(wrapper.find('[data-testid="group-desc-inherit-badge-10"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="group-desc-preview-10"]').text()).toContain(
      'Platform default DeepSeek description',
    )

    // Inline custom description edit sends description + hide_description only (never overwrites rate)
    await wrapper.get('[data-testid="edit-group-desc-10"]').trigger('click')
    expect(wrapper.find('[data-testid="inline-group-desc-editor-10"]').exists()).toBe(true)
    await wrapper.get('[data-testid="inline-group-desc-input-10"]').setValue('  Fast partner DeepSeek route  ')
    await wrapper.get('[data-testid="inline-group-desc-save-10"]').trigger('click')
    await flushPromises()
    expect(apiMock.updateGroup).toHaveBeenNthCalledWith(1, 10, {
      description: 'Fast partner DeepSeek route',
      hide_description: false,
    })
    expect(showSuccessMock).toHaveBeenCalledWith('subsiteAdmin.pricing.descriptionSaveSuccess')
    expect(wrapper.find('[data-testid="group-desc-custom-badge-10"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="group-desc-preview-10"]').text()).toContain('Fast partner DeepSeek route')

    // Inline hide platform description toggle
    await wrapper.get('[data-testid="edit-group-desc-10"]').trigger('click')
    await wrapper.get('[data-testid="inline-group-desc-hide-10"]').trigger('click')
    await wrapper.get('[data-testid="inline-group-desc-save-10"]').trigger('click')
    await flushPromises()
    expect(apiMock.updateGroup).toHaveBeenNthCalledWith(2, 10, {
      description: 'Fast partner DeepSeek route',
      hide_description: true,
    })
    expect(wrapper.find('[data-testid="group-desc-hidden-badge-10"]').exists()).toBe(true)

    // Quick bulk pricing preserves both description and hide_description
    await wrapper.get('[data-testid="owner-quick-apply-groups-btn"]').trigger('click')
    await wrapper.get('[data-testid="confirm-yes"]').trigger('click')
    await flushPromises()
    expect(apiMock.batchUpdateGroups).toHaveBeenCalledWith([
      expect.objectContaining({
        group_id: 10,
        description: 'Fast partner DeepSeek route',
        hide_description: true,
      }),
    ])

    // Full edit modal displays platform default reference and supports 1-click reset
    await wrapper.get('[data-testid="edit-group-10"]').trigger('click')
    expect(wrapper.get('[data-testid="edit-group-platform-description"]').text()).toContain(
      'Platform default DeepSeek description',
    )
    expect(wrapper.find('[data-testid="reset-group-description-btn"]').exists()).toBe(true)
    await wrapper.get('[data-testid="reset-group-description-btn"]').trigger('click')
    expect(
      (wrapper.get('[data-testid="edit-group-description-input"]').element as HTMLTextAreaElement).value,
    ).toBe('')
    wrapper.unmount()
  })

  it('gives visible feedback on clicking resume for an active wizard domain, localizes all domain errors without raw English leaks, disables CNAME check when unset, and handles Step 3 cert errors', async () => {
    apiMock.getOverview.mockResolvedValue({
      ...sampleOverview,
      cname_target: '',
    })
    apiMock.listDomains.mockResolvedValue({
      items: [
        {
          id: 311,
          subsite_id: 101,
          domain: 'err.partner.example.test',
          verify_token: 'tok-311',
          cert_status: 'error',
          cert_error: 'Domain resolved to a disallowed address or unsafe network',
          cert_error_code: 'disallowed_address',
          cert_checked_at: '2026-10-02T00:00:00Z',
          is_primary: false,
          status: 'active',
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-02T00:00:00Z',
        },
        {
          id: 312,
          subsite_id: 101,
          domain: 'wait.partner.example.test',
          verify_token: 'tok-312',
          cert_status: 'pending_dns',
          is_primary: false,
          status: 'dns_verified',
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-02T00:00:00Z',
        },
      ],
      cname_target: '',
    })

    const scrollIntoViewMock = vi.fn()
    const origScrollIntoView = Element.prototype.scrollIntoView
    Element.prototype.scrollIntoView = scrollIntoViewMock
    try {
      const wrapper = mountView()
      await flushPromises()
      await clickTab(wrapper, 'subsiteAdmin.tabs.domains')

      // Domain 311 (active + cert error) auto-resumes to Step 3 with error title + localized error code (never raw English)
      expect(wrapper.find('[data-testid="domain-wizard-step-3"]').exists()).toBe(true)
      expect(wrapper.text()).toContain('subsiteAdmin.domains.errors.disallowed_address')
      expect(wrapper.text()).not.toContain('Domain resolved to a disallowed address')
      expect(wrapper.find('[data-testid="domain-wizard-active-badge-311"]').exists()).toBe(true)

      // Clicking "继续配置" on the already-loaded domain triggers smooth scroll + calm info toast
      await wrapper.get('[data-testid="resume-domain-311"]').trigger('click')
      await flushPromises()
      expect(scrollIntoViewMock).toHaveBeenCalled()
      expect(showInfoMock).toHaveBeenCalledWith('subsiteAdmin.domains.alreadyInWizardToast')

      // Switching to dns_verified domain 312 with unset CNAME target loads Step 2, disables check-cname button, and shows single unset alert
      await wrapper.get('[data-testid="resume-domain-312"]').trigger('click')
      await flushPromises()
      expect(wrapper.find('[data-testid="domain-wizard-step-2"]').exists()).toBe(true)
      expect(wrapper.find('[data-testid="wizard-cname-unset-alert"]').exists()).toBe(true)
      expect(wrapper.get('[data-testid="wizard-check-cname-btn"]').attributes('disabled')).toBeDefined()
      expect(wrapper.find('[data-testid="wizard-cname-check-result"]').exists()).toBe(false)

      // Going back to Step 1 and re-submitting unchanged domain advances straight to Step 2 without duplicate POST /domains
      const backStep2 = wrapper
        .findAll('[data-testid="domain-wizard-step-2"] button')
        .find((b) => b.text().includes('subsiteAdmin.domains.backStep'))
      await backStep2!.trigger('click')
      expect(wrapper.find('[data-testid="domain-wizard-step-1"]').exists()).toBe(true)
      await wrapper.get('[data-testid="domain-wizard-step-1"]').trigger('submit')
      await flushPromises()
      expect(apiMock.addDomain).not.toHaveBeenCalled()
      expect(wrapper.find('[data-testid="domain-wizard-step-2"]').exists()).toBe(true)

      wrapper.unmount()
    } finally {
      Element.prototype.scrollIntoView = origScrollIntoView
    }
  })

  it('prevents cross-user API key race (S2), supports explicit restrictAllowedGroups=[] vs null (N3), and shows email-sent password reset notice', async () => {
    apiMock.listUsers.mockResolvedValue({
      items: [
        {
          id: 910001,
          email: 'user-a@example.test',
          username: 'UserA',
          status: 'active',
          balance: 20,
          total_spent: 50,
          total_recharged: 70,
          allowed_groups: null,
          group_rates: {},
          created_at: '2026-10-01T00:00:00Z',
        },
        {
          id: 910002,
          email: 'user-b@example.test',
          username: 'UserB',
          status: 'active',
          balance: 10,
          total_spent: 5,
          total_recharged: 15,
          allowed_groups: [],
          group_rates: {},
          created_at: '2026-10-01T00:00:00Z',
        },
      ],
      total: 2,
      page: 1,
      page_size: 20,
      pages: 1,
    })

    let resolveKeysA!: (value: unknown) => void
    apiMock.getUser
      .mockResolvedValueOnce({
        id: 910001,
        email: 'user-a@example.test',
        username: 'UserA',
        status: 'active',
        balance: 20,
        total_spent: 50,
        total_recharged: 70,
        allowed_groups: null,
        group_rates: {},
        created_at: '2026-10-01T00:00:00Z',
      })
      .mockResolvedValueOnce({
        id: 910002,
        email: 'user-b@example.test',
        username: 'UserB',
        status: 'active',
        balance: 10,
        total_spent: 5,
        total_recharged: 15,
        allowed_groups: [],
        group_rates: {},
        created_at: '2026-10-01T00:00:00Z',
      })
    apiMock.listUserApiKeys
      .mockImplementationOnce(() => new Promise((resolve) => { resolveKeysA = resolve }))
      .mockResolvedValueOnce([
        {
          id: 502,
          name: 'User B Key',
          key_prefix: 'b-key-',
          key_masked: 'b-key-****2002',
          status: 'disabled',
          created_at: '2026-10-01T00:00:00Z',
        },
      ])
    apiMock.updateUserAllowedGroups.mockResolvedValue({ id: 910002, allowed_groups: [] })
    apiMock.resetUserPassword.mockResolvedValue({
      message: 'Password reset email sent',
      email_sent: true,
      sessions_revoked: true,
    })

    const wrapper = mountView()
    await flushPromises()
    await clickTab(wrapper, 'subsiteAdmin.tabs.users')

    // Table clearly labels allowed_groups: [] as noGroupsAllowedLabel
    expect(wrapper.text()).toContain('subsiteAdmin.users.noGroupsAllowedLabel')

    // Open User A (slow keys response), then immediately switch to User B before User A resolves
    await wrapper.get('[data-testid="manage-user-910001"]').trigger('click')
    await wrapper.get('[data-testid="manage-user-910002"]').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('b-key-****2002')

    // Now resolve stale User A keys -> must NOT overwrite User B's keys!
    resolveKeysA([
      {
        id: 501,
        name: 'User A Stale Key',
        key_prefix: 'a-key-',
        key_masked: 'a-key-****1001',
        status: 'active',
        created_at: '2026-10-01T00:00:00Z',
      },
    ])
    await flushPromises()
    expect(wrapper.text()).toContain('b-key-****2002')
    expect(wrapper.text()).not.toContain('a-key-****1001')

    // User B has allowed_groups: [] (restrictAllowedGroups = true) -> saving sends [] instead of widening to null!
    await wrapper.get('[data-testid="save-allowed-groups-btn"]').trigger('click')
    await flushPromises()
    expect(apiMock.updateUserAllowedGroups).toHaveBeenCalledWith(910002, [])

    // Email-only password reset renders resetEmailSentNotice cleanly without expecting reset_url
    await wrapper.get('[data-testid="reset-password-reason-input"]').setValue('User forgot password')
    await wrapper.get('[data-testid="reset-password-submit"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="reset-password-email-sent"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('requires confirm dialog for balance transfer, resets form, and refreshes auth user balance', async () => {
    apiMock.createBalanceTransfer.mockResolvedValue({
      transfer_id: 901,
      user_id: 910001,
      amount: 15,
      user_balance_after: 35,
      owner_balance_after: 85,
      available_commission_after: 30,
    })

    const wrapper = mountView()
    await flushPromises()
    await clickTab(wrapper, 'subsiteAdmin.tabs.finance')

    await wrapper.get('[data-testid="balance-transfer-user-id"]').setValue('910001')
    await wrapper.get('[data-testid="balance-transfer-amount"]').setValue('15')
    const transferForm = wrapper
      .findAll('form')
      .find((f) => f.find('[data-testid="balance-transfer-submit"]').exists())
    expect(transferForm).toBeTruthy()
    await transferForm!.trigger('submit')
    expect(wrapper.find('[data-testid="confirm-dialog"]').exists()).toBe(true)
    expect(apiMock.createBalanceTransfer).not.toHaveBeenCalled()

    await wrapper.get('[data-testid="confirm-yes"]').trigger('click')
    await flushPromises()
    expect(apiMock.createBalanceTransfer).toHaveBeenCalledWith(
      expect.objectContaining({ user_id: 910001, amount: 15 }),
    )
    expect(refreshUserMock).toHaveBeenCalledWith({ force: true })

    // Also supports transferring by downstream user email and rejects malformed target strings.
    apiMock.createBalanceTransfer.mockClear()
    showErrorMock.mockClear()
    await wrapper.get('[data-testid="balance-transfer-user-id"]').setValue('not-an-id-or-email')
    await wrapper.get('[data-testid="balance-transfer-amount"]').setValue('15')
    await transferForm!.trigger('submit')
    expect(showErrorMock).toHaveBeenCalledWith('subsiteAdmin.finance.invalidTransferInput')
    expect(apiMock.createBalanceTransfer).not.toHaveBeenCalled()

    apiMock.createBalanceTransfer.mockResolvedValueOnce({
      transfer_id: 902,
      user_id: 910001,
      user_email: 'alice@partner.test',
      amount: 20,
      user_balance_after: 55,
      owner_balance_after: 65,
      available_commission_after: 30,
    })
    await wrapper.get('[data-testid="balance-transfer-user-id"]').setValue('Alice@Partner.Test')
    await wrapper.get('[data-testid="balance-transfer-amount"]').setValue('20')
    await transferForm!.trigger('submit')
    expect(wrapper.find('[data-testid="confirm-dialog"]').exists()).toBe(true)
    await wrapper.get('[data-testid="confirm-yes"]').trigger('click')
    await flushPromises()
    expect(apiMock.createBalanceTransfer).toHaveBeenCalledWith(
      expect.objectContaining({ email: 'alice@partner.test', amount: 20 }),
    )

    // Trailing-dot FQDN emails accepted by CreateOwnerUser are also transferable by email.
    apiMock.createBalanceTransfer.mockClear()
    apiMock.createBalanceTransfer.mockResolvedValueOnce({
      transfer_id: 903,
      user_id: 910002,
      user_email: 'dot@partner.test.',
      amount: 5,
      user_balance_after: 10,
      owner_balance_after: 60,
      available_commission_after: 30,
    })
    await wrapper.get('[data-testid="balance-transfer-user-id"]').setValue('Dot@Partner.Test.')
    await wrapper.get('[data-testid="balance-transfer-amount"]').setValue('5')
    await transferForm!.trigger('submit')
    expect(wrapper.find('[data-testid="confirm-dialog"]').exists()).toBe(true)
    await wrapper.get('[data-testid="confirm-yes"]').trigger('click')
    await flushPromises()
    expect(apiMock.createBalanceTransfer).toHaveBeenCalledWith(
      expect.objectContaining({ email: 'dot@partner.test.', amount: 5 }),
    )
    wrapper.unmount()
  })

  it('disables owner delete on admin-disabled domains, clears stale CNAME target when backend reports target_not_configured, localizes wallet audit target, and guards modal mutations after close', async () => {
    apiMock.listDomains.mockResolvedValue({
      items: [
        {
          id: 401,
          subsite_id: 101,
          domain: 'locked.partner.example.test',
          verify_token: 'tok-401',
          cert_status: 'error',
          is_primary: false,
          status: 'disabled',
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-02T00:00:00Z',
        },
        {
          id: 402,
          subsite_id: 101,
          domain: 'stale-cname.partner.example.test',
          verify_token: 'tok-402',
          cert_status: 'pending_dns',
          is_primary: false,
          status: 'dns_verified',
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-02T00:00:00Z',
        },
      ],
      cname_target: 'old-edge.example.test',
    })
    apiMock.checkDomainCNAME.mockResolvedValue({
      domain: {
        id: 402,
        subsite_id: 101,
        domain: 'stale-cname.partner.example.test',
        verify_token: 'tok-402',
        cert_status: 'pending_dns',
        is_primary: false,
        status: 'dns_verified',
        created_at: '2026-10-01T00:00:00Z',
        updated_at: '2026-10-02T00:00:00Z',
      },
      cname_target: '',
      target_configured: false,
      matched: false,
      resolved_cname: '',
      reason_code: 'target_not_configured',
      message: 'Platform CNAME target is not configured yet',
    })
    apiMock.listAuditLogs.mockResolvedValue({
      items: [
        {
          id: 801,
          action: 'subsite.commission.transfer_to_balance',
          target_type: 'wallet',
          target_id: 101,
          ip: '198.51.100.1',
          detail_json: { amount: 10 },
          created_at: '2026-10-02T00:00:00Z',
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })

    let resolveAllowedGroups!: (val: unknown) => void
    apiMock.listUsers.mockResolvedValue({
      items: [
        {
          id: 920001,
          email: 'midflight@example.test',
          username: 'Midflight',
          status: 'active',
          balance: 10,
          total_spent: 0,
          total_recharged: 10,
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
      id: 920001,
      email: 'midflight@example.test',
      username: 'Midflight',
      status: 'active',
      balance: 10,
      total_spent: 0,
      total_recharged: 10,
      allowed_groups: null,
      group_rates: {},
      created_at: '2026-10-01T00:00:00Z',
    })
    apiMock.listUserApiKeys.mockResolvedValue([])
    apiMock.updateUserAllowedGroups.mockImplementationOnce(
      () => new Promise((resolve) => { resolveAllowedGroups = resolve }),
    )

    const wrapper = mountView()
    await flushPromises()

    // 1. Domains tab: disabled domain delete button is disabled and does not open confirm dialog
    await clickTab(wrapper, 'subsiteAdmin.tabs.domains')
    const disabledDelete = wrapper.get('[data-testid="delete-domain-401"]')
    expect(disabledDelete.attributes('disabled')).toBeDefined()
    await disabledDelete.trigger('click')
    expect(wrapper.find('[data-testid="confirm-dialog"]').exists()).toBe(false)

    // 2. Checking CNAME when backend reports target_not_configured clears stale cname_target and shows single unset alert
    await wrapper.get('[data-testid="wizard-check-cname-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="wizard-cname-unset-alert"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="wizard-cname-check-result"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('Platform CNAME target is not configured yet')

    // 3. Finance -> Audit subtab localizes target_type = "wallet"
    await clickTab(wrapper, 'subsiteAdmin.tabs.finance')
    await wrapper.get('[data-testid="finance-subtab-audit"]').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('LocalizedWallet#101')

    // 4. Closing user management modal mid-flight during allowed_groups save must not throw or showError
    await clickTab(wrapper, 'subsiteAdmin.tabs.users')
    await wrapper.get('[data-testid="manage-user-920001"]').trigger('click')
    await flushPromises()
    showErrorMock.mockClear()
    await wrapper.get('[data-testid="save-allowed-groups-btn"]').trigger('click')
    const closeBtn = wrapper
      .findAll('[data-testid="base-dialog"] button')
      .find((btn) => btn.text().includes('common.close'))
    expect(closeBtn).toBeTruthy()
    await closeBtn!.trigger('click')
    resolveAllowedGroups({ id: 920001, allowed_groups: null })
    await flushPromises()
    expect(showErrorMock).not.toHaveBeenCalled()

    wrapper.unmount()
  })

  it('manages Security tab: Captcha, OAuth 6-provider isolation, Custom SMTP & Test Send, and admin_disabled banners without echoing secrets', async () => {
    const sampleSecurity = {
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
        github: {
          provider: 'github',
          mode: 'custom' as const,
          client_id: 'gh-client-101',
          client_secret_configured: true,
          scopes: 'user:email',
          callback_url: 'https://partner.example.test/api/v1/auth/oauth/github/callback',
        },
        google: { provider: 'google', mode: 'inherit_platform' as const, client_id: '', client_secret_configured: false, scopes: '' },
        linuxdo: { provider: 'linuxdo', mode: 'inherit_platform' as const, client_id: '', client_secret_configured: false, scopes: '' },
        oidc: {
          provider: 'oidc',
          mode: 'custom' as const,
          client_id: 'oidc-client-101',
          client_secret_configured: true,
          scopes: 'openid profile email',
          issuer_url: 'https://idp.example.test',
          token_auth_method: 'client_secret_post',
          userinfo_email_path: 'attributes.email',
          userinfo_id_path: 'attributes.uid',
          userinfo_username_path: 'attributes.login',
        },
        wechat: { provider: 'wechat', mode: 'inherit_platform' as const, client_id: '', client_secret_configured: false, scopes: '' },
        dingtalk: { provider: 'dingtalk', mode: 'inherit_platform' as const, client_id: '', client_secret_configured: false, scopes: '' },
      },
      smtp_mode: 'custom' as const,
      smtp_host: 'smtp.partner.example.test',
      smtp_port: 587,
      smtp_username: 'mailer@partner.example.test',
      smtp_from_email: 'noreply@partner.example.test',
      smtp_from_name: 'Partner AI',
      smtp_use_tls: true,
      smtp_password_configured: true,
      admin_disabled_captcha: false,
      admin_disabled_oauth: false,
      admin_disabled_smtp: false,
      admin_reset_reason: '',
    }
    apiMock.getSecurityConfig.mockResolvedValue(sampleSecurity)
    apiMock.updateSecurityCaptcha.mockResolvedValue({
      ...sampleSecurity,
      captcha_provider: 'aliyun',
      aliyun_scene_id: 'scene-1',
      aliyun_prefix: 'prefix-1',
      aliyun_region: 'cn',
      aliyun_access_key_id_configured: true,
      aliyun_access_key_secret_configured: true,
    })
    apiMock.updateSecurityOAuth.mockResolvedValue(sampleSecurity)
    apiMock.updateSecuritySMTP.mockResolvedValue(sampleSecurity)
    apiMock.testSecuritySMTP.mockResolvedValue({ ok: true })

    const wrapper = mountView()
    await flushPromises()

    await clickTab(wrapper, 'subsiteAdmin.tabs.security')
    expect(apiMock.getSecurityConfig).toHaveBeenCalledTimes(1)

    // Secrets are never prefilled in inputs; *_configured badges render cleanly
    expect((wrapper.get('[data-testid="security-turnstile-secret-key"]').element as HTMLInputElement).value).toBe('')
    expect(wrapper.get('[data-testid="security-turnstile-secret-badge"]').text()).toContain('subsiteAdmin.security.configuredBadge')
    expect((wrapper.get('[data-testid="security-oauth-github-client-secret"]').element as HTMLInputElement).value).toBe('')
    expect((wrapper.get('[data-testid="security-smtp-password"]').element as HTMLInputElement).value).toBe('')
    expect(wrapper.get('[data-testid="security-smtp-password-badge"]').text()).toContain('subsiteAdmin.security.configuredBadge')

    // All 6 OAuth providers are present + read-only callback URL copy works
    for (const p of ['github', 'google', 'linuxdo', 'oidc', 'wechat', 'dingtalk']) {
      expect(wrapper.find(`[data-testid="security-oauth-provider-${p}"]`).exists()).toBe(true)
    }
    expect(wrapper.get('[data-testid="security-oauth-github-callback"]').text()).toBe(
      'https://partner.example.test/api/v1/auth/oauth/github/callback',
    )
    await wrapper.get('[data-testid="security-oauth-github-copy-callback"]').trigger('click')
    expect(copyToClipboardMock).toHaveBeenCalledWith(
      'https://partner.example.test/api/v1/auth/oauth/github/callback',
      'subsiteAdmin.security.oauth.copyCallbackSuccess',
    )

    // Switch Captcha to Aliyun and save
    wrapper.getComponent('[data-testid="security-captcha-provider-select"]').vm.$emit('update:modelValue', 'aliyun')
    await flushPromises()
    await wrapper.get('[data-testid="security-aliyun-scene-id"]').setValue('scene-1')
    await wrapper.get('[data-testid="security-aliyun-prefix"]').setValue('prefix-1')
    await wrapper.get('[data-testid="security-aliyun-ak"]').setValue('ak-demo-1')
    await wrapper.get('[data-testid="security-aliyun-sk"]').setValue('sk-demo-1')
    await wrapper.get('[data-testid="security-captcha-card"]').trigger('submit')
    await flushPromises()
    expect(apiMock.updateSecurityCaptcha).toHaveBeenCalledWith(
      expect.objectContaining({
        captcha_provider: 'aliyun',
        aliyun_scene_id: 'scene-1',
        aliyun_prefix: 'prefix-1',
        aliyun_access_key_id: 'ak-demo-1',
        aliyun_access_key_secret: 'sk-demo-1',
      }),
    )
    expect(showSuccessMock).toHaveBeenCalledWith('subsiteAdmin.security.captcha.saveSuccess')

    // OIDC custom userinfo_*_path fields are hydrated and preserved/updated on save
    expect((wrapper.get('[data-testid="security-oauth-oidc-userinfo-email-path"]').element as HTMLInputElement).value).toBe('attributes.email')
    expect((wrapper.get('[data-testid="security-oauth-oidc-userinfo-id-path"]').element as HTMLInputElement).value).toBe('attributes.uid')
    expect((wrapper.get('[data-testid="security-oauth-oidc-userinfo-username-path"]').element as HTMLInputElement).value).toBe('attributes.login')
    await wrapper.get('[data-testid="security-oauth-oidc-userinfo-email-path"]').setValue('profile.mail')

    // Save OAuth & SMTP + Test SMTP
    await wrapper.get('[data-testid="security-oauth-card"]').trigger('submit')
    await flushPromises()
    expect(apiMock.updateSecurityOAuth).toHaveBeenCalledWith(
      expect.objectContaining({
        oauth_providers: expect.objectContaining({
          github: expect.objectContaining({ mode: 'custom', client_id: 'gh-client-101' }),
          google: { mode: 'inherit_platform' },
          oidc: expect.objectContaining({
            mode: 'custom',
            client_id: 'oidc-client-101',
            userinfo_email_path: 'profile.mail',
            userinfo_id_path: 'attributes.uid',
            userinfo_username_path: 'attributes.login',
          }),
        }),
      }),
    )

    await wrapper.get('[data-testid="security-smtp-test-email"]').setValue('qa@example.test')
    await wrapper.get('[data-testid="security-smtp-test-btn"]').trigger('click')
    await flushPromises()
    expect(apiMock.testSecuritySMTP).toHaveBeenCalledWith(
      expect.objectContaining({
        smtp_host: 'smtp.partner.example.test',
        smtp_port: 587,
        to_email: 'qa@example.test',
      }),
    )
    expect(showSuccessMock).toHaveBeenCalledWith('subsiteAdmin.security.smtp.testSuccess')

    // Switch custom email delivery to Cloudflare Email Service: tutorial renders collapsed by default and expands on click, SMTP fields hide, Cloudflare payload saves & tests
    wrapper.getComponent('[data-testid="security-smtp-provider-select"]').vm.$emit('update:modelValue', 'cloudflare')
    await flushPromises()
    expect(wrapper.find('[data-testid="cloudflare-email-guide"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="cloudflare-email-guide-body"]').exists()).toBe(false)
    await wrapper.get('[data-testid="cloudflare-email-guide-toggle"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="cloudflare-email-guide-body"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="security-smtp-host"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="security-smtp-use-tls"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="security-smtp-provider-badge"]').exists()).toBe(true)

    await wrapper.get('[data-testid="security-smtp-cf-account-id"]').setValue('0123456789abcdef0123456789abcdef')
    await wrapper.get('[data-testid="security-smtp-password"]').setValue('cf-subsite-token-demo')
    await wrapper.get('[data-testid="security-smtp-from-email"]').setValue('noreply@partner.example.test')
    await wrapper.get('[data-testid="security-smtp-test-email"]').setValue('qa@example.test')

    apiMock.updateSecuritySMTP.mockResolvedValueOnce({
      ...sampleSecurity,
      smtp_mode: 'custom',
      smtp_provider: 'cloudflare',
      smtp_cloudflare_account_id: '0123456789abcdef0123456789abcdef',
      smtp_host: '',
      smtp_from_email: 'noreply@partner.example.test',
      smtp_password_configured: true,
    })
    await wrapper.get('[data-testid="security-smtp-card"]').trigger('submit')
    await flushPromises()
    expect(apiMock.updateSecuritySMTP).toHaveBeenCalledWith(
      expect.objectContaining({
        smtp_mode: 'custom',
        smtp_provider: 'cloudflare',
        smtp_cloudflare_account_id: '0123456789abcdef0123456789abcdef',
        smtp_from_email: 'noreply@partner.example.test',
        smtp_password: 'cf-subsite-token-demo',
        email_verify_enabled: false,
      }),
    )

    await wrapper.get('[data-testid="security-smtp-test-btn"]').trigger('click')
    await flushPromises()
    expect(apiMock.testSecuritySMTP).toHaveBeenLastCalledWith(
      expect.objectContaining({
        smtp_provider: 'cloudflare',
        smtp_cloudflare_account_id: '0123456789abcdef0123456789abcdef',
        smtp_from_email: 'noreply@partner.example.test',
        to_email: 'qa@example.test',
      }),
    )

    // Typing an unsaved Cloudflare API token and switching back to SMTP must never send that token as smtp_password
    await wrapper.get('[data-testid="security-smtp-password"]').setValue('unsaved-cf-token-do-not-leak')
    wrapper.getComponent('[data-testid="security-smtp-provider-select"]').vm.$emit('update:modelValue', 'smtp')
    await flushPromises()
    expect((wrapper.get('[data-testid="security-smtp-password"]').element as HTMLInputElement).value).toBe('')
    await wrapper.get('[data-testid="security-smtp-host"]').setValue('smtp.partner.example.test')
    await wrapper.get('[data-testid="security-smtp-card"]').trigger('submit')
    await flushPromises()
    expect(apiMock.updateSecuritySMTP).toHaveBeenLastCalledWith(
      expect.not.objectContaining({
        smtp_password: 'unsaved-cf-token-do-not-leak',
      }),
    )

    // Admin disabled flags show banners & disable saves
    apiMock.getSecurityConfig.mockResolvedValueOnce({
      ...sampleSecurity,
      admin_disabled_captcha: true,
      admin_disabled_oauth: true,
      admin_disabled_smtp: true,
      admin_reset_reason: 'Suspicious abuse detected',
    })
    await wrapper.get('[data-testid="subsite-refresh-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="security-admin-reset-banner"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="security-captcha-admin-disabled"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="security-oauth-admin-disabled"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="security-smtp-admin-disabled"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="security-captcha-save-btn"]').attributes('disabled')).toBeDefined()
    expect(wrapper.get('[data-testid="security-oauth-save-btn"]').attributes('disabled')).toBeDefined()
    expect(wrapper.get('[data-testid="security-smtp-save-btn"]').attributes('disabled')).toBeDefined()

    wrapper.unmount()
  })

  it('filters groups by status/unconfigured/search, scopes quick setup to filtered rows, and protects unconfigured groups on toggle', async () => {
    apiMock.listGroups.mockResolvedValue({
      items: [
        {
          group_id: 10,
          group_name: 'Claude Visible',
          platform: 'anthropic',
          floor_rate_multiplier: 1.0,
          max_rate_multiplier: 3.0,
          rate_multiplier: 1.5,
          enabled: true,
          configured: true,
          display_name: 'Partner Claude',
          description: '',
          sort_order: 2,
          updated_at: '2026-12-01T00:00:00Z',
        },
        {
          group_id: 11,
          group_name: 'OpenAI Newly Added',
          platform: 'openai',
          floor_rate_multiplier: 1.2,
          max_rate_multiplier: 3.6,
          rate_multiplier: 1.2,
          enabled: false,
          configured: false,
          display_name: 'OpenAI Newly Added',
          description: '',
          sort_order: 1,
        },
        {
          group_id: 12,
          group_name: 'Gemini Hidden',
          platform: 'gemini',
          floor_rate_multiplier: 0.8,
          max_rate_multiplier: 2.4,
          rate_multiplier: 1.1,
          enabled: false,
          configured: true,
          display_name: 'Partner Gemini',
          description: '',
          sort_order: 3,
          updated_at: '2026-11-30T00:00:00Z',
        },
      ],
      max_markup_ratio: 3,
    })
    apiMock.updateGroup.mockImplementation(async (groupId: number, payload: Record<string, unknown>) => ({
      group_id: groupId,
      enabled: Boolean(payload.enabled),
      configured: true,
      display_name: String(payload.display_name || ''),
      description: String(payload.description || ''),
      rate_multiplier: Number(payload.rate_multiplier),
      sort_order: Number(payload.sort_order || 0),
    }))
    apiMock.batchUpdateGroups.mockResolvedValue({
      items: [],
      updated_count: 1,
      max_markup_ratio: 3,
    })

    const wrapper = mountView()
    await flushPromises()
    await clickTab(wrapper, 'subsiteAdmin.tabs.pricing')

    // Status pill counts reflect all=3, visible=1, hidden=2, unconfigured=1
    expect(wrapper.get('[data-testid="owner-pricing-filter-all"]').text()).toContain('3')
    expect(wrapper.get('[data-testid="owner-pricing-filter-visible"]').text()).toContain('1')
    expect(wrapper.get('[data-testid="owner-pricing-filter-hidden"]').text()).toContain('2')
    expect(wrapper.get('[data-testid="owner-pricing-filter-unconfigured"]').text()).toContain('1')

    // Unconfigured badge is shown only for group 11
    expect(wrapper.find('[data-testid="group-unconfigured-badge-11"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="group-unconfigured-badge-10"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="group-unconfigured-badge-12"]').exists()).toBe(false)

    // Filter to visible -> only group 10 rendered
    await wrapper.get('[data-testid="owner-pricing-filter-visible"]').trigger('click')
    expect(wrapper.find('[data-testid="edit-group-10"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="edit-group-11"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="edit-group-12"]').exists()).toBe(false)

    // Filter to unconfigured -> only group 11 rendered, and quick setup scopes strictly to group 11
    await wrapper.get('[data-testid="owner-pricing-filter-unconfigured"]').trigger('click')
    expect(wrapper.find('[data-testid="edit-group-11"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="edit-group-10"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="owner-pricing-filtered-scope-hint"]').exists()).toBe(true)

    await wrapper.get('[data-testid="owner-quick-apply-groups-btn"]').trigger('click')
    await wrapper.get('[data-testid="confirm-yes"]').trigger('click')
    await flushPromises()
    expect(apiMock.batchUpdateGroups).toHaveBeenCalledWith([
      expect.objectContaining({ group_id: 11, enabled: true, rate_multiplier: 1.44 }),
    ])

    // Clicking quick toggle on an unconfigured group opens modal with warning instead of leaking floor rate
    await wrapper.get('[data-testid="toggle-group-visibility-11"]').trigger('click')
    await flushPromises()
    expect(apiMock.updateGroup).not.toHaveBeenCalled()
    expect(wrapper.find('#subsite-group-form').exists()).toBe(true)
    expect(wrapper.find('[data-testid="edit-group-unconfigured-hint"]').exists()).toBe(true)

    // Reset filter and search by display_name (debounced 150ms for filteredGroups)
    await wrapper.get('[data-testid="owner-pricing-filter-reset"]').trigger('click')
    vi.useFakeTimers()
    try {
      await wrapper.get('[data-testid="owner-pricing-search"]').setValue('Gemini')
      vi.advanceTimersByTime(150)
      await nextTick()
      expect(wrapper.find('[data-testid="edit-group-12"]').exists()).toBe(true)
      expect(wrapper.find('[data-testid="edit-group-10"]').exists()).toBe(false)
    } finally {
      vi.useRealTimers()
    }

    // Configured hidden group with markup > floor publishes directly on one-click toggle
    await wrapper.get('[data-testid="toggle-group-visibility-12"]').trigger('click')
    await flushPromises()
    expect(apiMock.updateGroup).toHaveBeenCalledWith(
      12,
      expect.objectContaining({ enabled: true, rate_multiplier: 1.1 }),
    )

    // Reset filter and hide already-visible group 10 directly on one-click toggle
    await wrapper.get('[data-testid="owner-pricing-filter-reset"]').trigger('click')
    await wrapper.get('[data-testid="toggle-group-visibility-10"]').trigger('click')
    await flushPromises()
    expect(apiMock.updateGroup).toHaveBeenCalledWith(
      10,
      expect.objectContaining({ enabled: false, rate_multiplier: 1.5 }),
    )
    wrapper.unmount()
  })

  it('manages R1 custom invite rebate config and per-user overrides', async () => {
    const wrapper = mountView()
    await flushPromises()

    await clickTab(wrapper, 'subsiteAdmin.tabs.affiliate')
    expect(apiMock.getAffiliateConfig).toHaveBeenCalledTimes(1)
    expect(apiMock.listAffiliateUserRates).toHaveBeenCalledTimes(1)

    await wrapper.get('[data-testid="affiliate-rate-input"]').setValue('8')
    await wrapper.get('[data-testid="affiliate-config-form"]').trigger('submit')
    await flushPromises()
    expect(apiMock.updateAffiliateConfig).toHaveBeenCalledWith({
      enabled: true,
      rate_percent: 8,
    })
    expect(showSuccessMock).toHaveBeenCalledWith('subsiteAdmin.affiliate.saveSuccess')

    await wrapper.get('[data-testid="affiliate-set-user-rate-910001"]').trigger('click')
    await wrapper.get('[data-testid="affiliate-user-rate-dialog-input"]').setValue('12')
    await wrapper.get('#subsite-affiliate-user-form').trigger('submit')
    await flushPromises()
    expect(apiMock.setUserAffiliateRate).toHaveBeenCalledWith(910001, 12)

    await wrapper.get('[data-testid="affiliate-clear-user-rate-910001"]').trigger('click')
    await wrapper.get('[data-testid="confirm-yes"]').trigger('click')
    await flushPromises()
    expect(apiMock.deleteUserAffiliateRate).toHaveBeenCalledWith(910001)
    wrapper.unmount()
  })

  it('manages R2 self-operated groups, funding mode switch, account binding, and upstream accounts', async () => {
    apiMock.createSelfOperatedGroup.mockResolvedValue({ id: 8102, name: 'OpenAI Direct' })
    apiMock.switchSelfOperatedGroupFundingMode.mockResolvedValue({
      id: 8101,
      self_operated_funding_mode: 'balance_only',
    })
    apiMock.bindSelfOperatedGroupAccounts.mockResolvedValue({ group_id: 8101, account_ids: [9101] })
    apiMock.createSelfOperatedAccount.mockResolvedValue({
      id: 9102,
      name: 'Anthropic Key #2',
      platform: 'anthropic',
      type: 'apikey',
      status: 'active',
      schedulable: true,
      concurrency: 5,
      priority: 50,
    })

    const wrapper = mountView()
    await flushPromises()

    await clickTab(wrapper, 'subsiteAdmin.tabs.selfOperated')
    expect(apiMock.listSelfOperatedGroups).toHaveBeenCalledTimes(1)
    expect(wrapper.text()).toContain('Self Claude Bonus')

    await wrapper.get('[data-testid="switch-self-operated-group-mode-8101"]').trigger('click')
    await wrapper.get('[data-testid="confirm-yes"]').trigger('click')
    await flushPromises()
    expect(apiMock.switchSelfOperatedGroupFundingMode).toHaveBeenCalledWith(8101, 'balance_only')

    await wrapper.get('[data-testid="bind-self-operated-group-accounts-8101"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="self-operated-bind-accounts-save-btn"]').trigger('click')
    await flushPromises()
    expect(apiMock.bindSelfOperatedGroupAccounts).toHaveBeenCalledWith(8101, [9101])

    await wrapper.get('[data-testid="self-operated-subtab-accounts"]').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('Anthropic Key #1')

    await wrapper.get('[data-testid="open-create-self-operated-account-btn"]').trigger('click')
    await vi.dynamicImportSettled()
    await flushPromises()
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Anthropic Key #2')
    await wrapper.get('[data-testid="wizard-next"]').trigger('click')
    await flushPromises()
    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-key-must-not-leak')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(apiMock.createSelfOperatedAccount).toHaveBeenCalledWith(
      expect.objectContaining({
        name: 'Anthropic Key #2',
        platform: 'anthropic',
        type: 'apikey',
      }),
    )
    wrapper.unmount()
  })

  it('issues and revokes R3 zero-cost bonus redeem codes in finance bonusCodes subtab', async () => {
    apiMock.createBonusRedeemCodes.mockResolvedValue({
      codes: ['BONUS-NEW-1', 'BONUS-NEW-2'],
      count: 2,
      value: 10,
    })
    apiMock.revokeBonusRedeemCode.mockResolvedValue({
      code: {
        id: 6201,
        code_prefix: 'BONUS-DEMO',
        code: 'BONUS-DEMO-15',
        value: 15,
        status: 'revoked',
        created_at: '2026-10-01T00:00:00Z',
      },
    })

    const wrapper = mountView()
    await flushPromises()

    await clickTab(wrapper, 'subsiteAdmin.tabs.finance')
    await wrapper.get('[data-testid="finance-subtab-bonusCodes"]').trigger('click')
    await vi.waitFor(
      async () => {
        await flushPromises()
        expect(wrapper.find('[data-testid="open-create-bonus-redeem-btn"]').exists()).toBe(true)
      },
      { timeout: 5000 },
    )
    expect(apiMock.listBonusRedeemCodes).toHaveBeenCalledTimes(1)

    await wrapper.get('[data-testid="open-create-bonus-redeem-btn"]').trigger('click')
    await wrapper.get('[data-testid="bonus-code-value-input"]').setValue('10')
    await wrapper.get('[data-testid="bonus-code-count-input"]').setValue('2')
    await wrapper.get('#subsite-bonus-codes-form').trigger('submit')
    await flushPromises()
    expect(apiMock.createBonusRedeemCodes).toHaveBeenCalledWith(
      expect.objectContaining({ value: 10, count: 2 }),
    )
    expect(wrapper.get('[data-testid="bonus-codes-receipt"]').text()).toContain('BONUS-NEW-1')

    await wrapper.get('[data-testid="revoke-bonus-code-6201"]').trigger('click')
    await wrapper.get('[data-testid="confirm-yes"]').trigger('click')
    await flushPromises()
    expect(apiMock.revokeBonusRedeemCode).toHaveBeenCalledWith(6201, 'BONUS-DEMO-15')
    wrapper.unmount()
  })

  it('renders ticket message attachments with authenticated blob preview, lightbox download, and image-enabled reply/create', async () => {
    const origCreateObjectURL = URL.createObjectURL
    const origRevokeObjectURL = URL.revokeObjectURL
    URL.createObjectURL = vi.fn(() => 'blob:mock-subsite-img')
    URL.revokeObjectURL = vi.fn()
    try {
      apiMock.listTickets.mockResolvedValue({
        items: [
          {
            id: 55,
            user_id: 301,
            user_email: 'subuser@example.test',
            subject: '带图工单测试',
            status: 'open',
            unread_count: 1,
            created_at: '2026-12-01T00:00:00Z',
            updated_at: '2026-12-01T00:00:00Z',
          },
        ],
        total: 1,
        page: 1,
        page_size: 20,
        pages: 1,
      })
      apiMock.getTicket.mockResolvedValue({
        id: 55,
        user_id: 301,
        user_email: 'subuser@example.test',
        subject: '带图工单测试',
        status: 'open',
        created_at: '2026-12-01T00:00:00Z',
        updated_at: '2026-12-01T00:00:00Z',
        messages: [
          {
            id: 501,
            sender_id: 301,
            sender_role: 'user',
            sender_name: 'subuser',
            content: '[图片]',
            image_only: true,
            attachments: [
              {
                id: 901,
                ticket_id: 55,
                message_id: 501,
                file_name: 'error-shot.png',
                content_type: 'image/png',
                size_bytes: 128,
                width: 640,
                height: 480,
                created_at: '2026-12-01T00:00:00Z',
              },
            ],
            created_at: '2026-12-01T00:00:00Z',
          },
        ],
      })
      apiMock.fetchTicketAttachmentBlob.mockResolvedValue(new Blob(['png'], { type: 'image/png' }))
      apiMock.uploadTicketAttachment.mockResolvedValue({
        id: 902,
        file_name: 'reply.png',
        content_type: 'image/png',
        size_bytes: 64,
        width: 100,
        height: 100,
        created_at: '2026-12-01T00:01:00Z',
      })
      apiMock.replyTicket.mockResolvedValue({
        id: 502,
        sender_id: 900001,
        sender_role: 'subsite_owner',
        sender_name: 'owner',
        content: '[图片]',
        image_only: true,
        attachments: [
          {
            id: 902,
            ticket_id: 55,
            message_id: 502,
            file_name: 'reply.png',
            content_type: 'image/png',
            size_bytes: 64,
            width: 100,
            height: 100,
            created_at: '2026-12-01T00:01:00Z',
          },
        ],
        created_at: '2026-12-01T00:01:00Z',
      })
      apiMock.createTicket.mockResolvedValue({
        id: 56,
        user_id: 900001,
        subject: '新建带图工单',
        status: 'open',
        created_at: '2026-12-01T00:02:00Z',
        updated_at: '2026-12-01T00:02:00Z',
        messages: [],
      })
      apiMock.deletePendingTicketAttachment.mockResolvedValue(undefined)

      const wrapper = mountView()
      await flushPromises()

      await clickTab(wrapper, 'subsiteAdmin.tabs.tickets')
      await wrapper.get('[data-testid="open-ticket-55"]').trigger('click')
      await flushPromises()

      expect(apiMock.fetchTicketAttachmentBlob).toHaveBeenCalledWith(55, 901, expect.any(AbortSignal))
      const thumb = wrapper.get('[data-testid="subsite-ticket-message-attachments"] button.timeline-image-thumb')
      await thumb.trigger('click')
      await flushPromises()

      const lightbox = document.body.querySelector('[data-testid="subsite-ticket-lightbox"]')
      expect(lightbox).toBeTruthy()
      const downloadLink = document.body.querySelector('[data-testid="subsite-ticket-lightbox-download"]') as HTMLAnchorElement | null
      expect(downloadLink?.getAttribute('download')).toBe('error-shot.png')
      const initialCloseBtn = document.body.querySelector('[data-testid="subsite-ticket-lightbox-close"]') as HTMLButtonElement | null
      expect(document.activeElement).toBe(initialCloseBtn)
      // Tab from close button wraps to download link inside the lightbox instead of getting trapped in BaseDialog
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true }))
      expect(document.activeElement).toBe(downloadLink)
      // Pressing Escape while lightbox is open must close ONLY the lightbox (not the underlying ticket dialog)
      const escEvent = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
      const docBubbleSpy = vi.fn()
      document.addEventListener('keydown', docBubbleSpy)
      try {
        document.dispatchEvent(escEvent)
      } finally {
        document.removeEventListener('keydown', docBubbleSpy)
      }
      await flushPromises()
      expect(document.body.querySelector('[data-testid="subsite-ticket-lightbox"]')).toBeNull()
      expect(docBubbleSpy).not.toHaveBeenCalled()
      expect(wrapper.find('[data-testid="ticket-reply-form"]').exists()).toBe(true)

      // Re-open lightbox and verify close button works as well
      await thumb.trigger('click')
      await flushPromises()
      expect(document.body.querySelector('[data-testid="subsite-ticket-lightbox"]')).toBeTruthy()
      const closeBtn = document.body.querySelector('[data-testid="subsite-ticket-lightbox-close"]') as HTMLButtonElement | null
      closeBtn?.click()
      await flushPromises()
      expect(document.body.querySelector('[data-testid="subsite-ticket-lightbox"]')).toBeNull()

      // Upload image in reply form and submit image-only reply
      const replyPicker = wrapper.getComponent('[data-testid="ticket-reply-image-picker"]')
      const file = new File([new Uint8Array([1, 2, 3])], 'reply.png', { type: 'image/png' })
      replyPicker.vm.$emit('select', [file])
      await flushPromises()
      expect(apiMock.uploadTicketAttachment).toHaveBeenCalledWith(file, expect.any(AbortSignal))

      await wrapper.get('[data-testid="ticket-reply-form"]').trigger('submit')
      await flushPromises()
      expect(apiMock.replyTicket).toHaveBeenCalledWith(55, { content: '', attachment_ids: [902] })

      // Create ticket with image attachment
      apiMock.uploadTicketAttachment.mockResolvedValueOnce({
        id: 903,
        file_name: 'new.png',
        content_type: 'image/png',
        size_bytes: 64,
        width: 100,
        height: 100,
        created_at: '2026-12-01T00:02:00Z',
      })
      await wrapper.get('[data-testid="open-create-ticket-btn"]').trigger('click')
      await flushPromises()
      await wrapper.get('[data-testid="create-ticket-subject-input"]').setValue('新建带图工单')
      const createPicker = wrapper.getComponent('[data-testid="create-ticket-image-picker"]')
      createPicker.vm.$emit('select', [file])
      await flushPromises()
      await wrapper.get('#create-subsite-ticket-form').trigger('submit')
      await flushPromises()
      expect(apiMock.createTicket).toHaveBeenCalledWith({
        subject: '新建带图工单',
        content: '',
        attachment_ids: [903],
      })

      wrapper.unmount()
    } finally {
      URL.createObjectURL = origCreateObjectURL
      URL.revokeObjectURL = origRevokeObjectURL
    }
  })

  it('edits, safely previews, clears, and saves custom model plaza pricing description in brand tab', async () => {
    apiMock.getBrand.mockResolvedValueOnce({
      site_name: 'Partner Demo AI',
      site_subtitle: 'Fast relay',
      logo_url: '',
      contact_url: 'https://support.example.test',
      footer_text: 'Partner Footer',
      model_plaza_description: '### 初始价格说明\n- **1R=1USD**',
      show_main_announcements: true,
    })
    apiMock.updateBrand.mockImplementationOnce(async (payload: any) => ({
      ...payload,
    }))

    const wrapper = mountView()
    await flushPromises()
    await clickTab(wrapper, 'subsiteAdmin.tabs.brand')
    await flushPromises()

    const textarea = wrapper.get('[data-testid="brand-model-plaza-description"]')
    expect((textarea.element as HTMLTextAreaElement).value).toBe('### 初始价格说明\n- **1R=1USD**')
    expect(wrapper.get('[data-testid="brand-model-plaza-description-badge"]').text()).toContain(
      'subsiteAdmin.brand.modelPlazaDescriptionCustomBadge',
    )

    // Update Markdown including an untrusted external image and switch to Preview
    await textarea.setValue('### 分站定价\n- 按倍率 **1.2x** 折算\n![pixel](https://evil.example.test/beacon.png)')
    await wrapper.get('[data-testid="brand-model-plaza-desc-preview-btn"]').trigger('click')
    await flushPromises()

    const preview = wrapper.get('[data-testid="brand-model-plaza-description-preview"]')
    expect(preview.html()).toContain('分站定价')
    expect(preview.html()).toContain('<strong>1.2x</strong>')
    expect(preview.find('img').exists()).toBe(false)

    // Save brand persists model_plaza_description
    await wrapper.get('[data-testid="brand-save-btn"]').trigger('submit')
    await flushPromises()
    expect(apiMock.updateBrand).toHaveBeenCalledWith(
      expect.objectContaining({
        site_name: 'Partner Demo AI',
        model_plaza_description: '### 分站定价\n- 按倍率 **1.2x** 折算\n![pixel](https://evil.example.test/beacon.png)',
      }),
    )

    // Clear resets badge to inherit-main and shows empty preview hint
    await wrapper.get('[data-testid="brand-model-plaza-desc-clear-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="brand-model-plaza-description-badge"]').text()).toContain(
      'subsiteAdmin.brand.modelPlazaDescriptionInheritBadge',
    )
    expect(wrapper.get('[data-testid="brand-model-plaza-description-preview"]').text()).toContain(
      'subsiteAdmin.brand.modelPlazaDescriptionEmptyPreview',
    )

    wrapper.unmount()
  })

  it('guides novice users through apex HTTPS errors, inline DNS checks, URL cleaning, Step 2 verify failures, and prefilled support tickets', async () => {
    apiMock.listDomains.mockResolvedValue({
      items: [
        {
          id: 401,
          subsite_id: 101,
          domain: 'demo-apex.example',
          verify_token: 'tok-401',
          cert_status: 'error',
          cert_error_code: 'dns_not_resolved',
          cert_error: 'Domain DNS is not resolved yet; verify CNAME record propagation and retry',
          is_primary: true,
          status: 'active',
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-02T00:00:00Z',
        },
        {
          id: 402,
          subsite_id: 101,
          domain: 'pending.partner.example.test',
          verify_token: 'tok-402',
          cert_status: 'pending_dns',
          is_primary: false,
          status: 'pending',
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-02T00:00:00Z',
        },
      ],
      cname_target: 'cname.example.test',
    })
    apiMock.checkDomainCNAME.mockResolvedValue({
      domain: { id: 401, status: 'active', cert_status: 'error' },
      matched: false,
      cname_target: 'cname.example.test',
      resolved_cname: '',
      target_configured: true,
      reason_code: 'cname_not_detected',
      message: 'Not detected',
    })
    apiMock.verifyDomainDNS.mockResolvedValue({
      verified: false,
      reason_code: 'dns_not_matched',
      domain: { id: 402, status: 'pending', cert_status: 'pending_dns' },
    })

    const wrapper = mountView()
    await flushPromises()
    await clickTab(wrapper, 'subsiteAdmin.tabs.domains')

    // 1. Auto-resumed apex HTTPS error renders full troubleshooting card with apex warning + 3 fix steps + inline DNS check
    expect(wrapper.find('[data-testid="wizard-step3-troubleshoot-card"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="troubleshoot-apex-warning"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="troubleshoot-fix-steps"]').exists()).toBe(true)

    // Switch DNS provider inline to Aliyun -> host format updates from full domain to '@'
    await wrapper.get('[data-testid="troubleshoot-provider-aliyun"]').trigger('click')
    expect(wrapper.get('[data-testid="troubleshoot-dns-host"]').text()).toBe('@')

    // Run inline DNS probe right inside Step 3 without navigating away
    await wrapper.get('[data-testid="troubleshoot-check-dns-btn"]').trigger('click')
    await flushPromises()
    expect(apiMock.checkDomainCNAME).toHaveBeenCalledWith(401)
    expect(wrapper.get('[data-testid="troubleshoot-dns-check-result"]').text()).toContain(
      'subsiteAdmin.domains.cnameNotDetected',
    )

    // 2. One-click support ticket pre-fills subject & diagnostic content
    await wrapper.get('[data-testid="troubleshoot-support-ticket-btn"]').trigger('click')
    await flushPromises()
    expect((wrapper.get('[data-testid="create-ticket-subject-input"]').element as HTMLInputElement).value).toBe(
      'subsiteAdmin.domains.troubleshoot.supportTicketSubject',
    )
    expect((wrapper.get('[data-testid="create-ticket-content-input"]').element as HTMLTextAreaElement).value).toBe(
      'subsiteAdmin.domains.troubleshoot.supportTicketTemplate',
    )

    // 3. One-click switch from failing apex domain to suggested subdomain in Step 1 + URL paste cleaner
    await wrapper.get('[data-testid="troubleshoot-switch-subdomain-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="domain-wizard-step-1"]').exists()).toBe(true)
    expect((wrapper.get('[data-testid="add-domain-input"]').element as HTMLInputElement).value).toBe('api.demo-apex.example')

    await wrapper.get('[data-testid="add-domain-input"]').setValue('https://sub.demo-apex.example/login')
    await flushPromises()
    expect(wrapper.find('[data-testid="domain-clean-url-hint"]').exists()).toBe(true)
    await wrapper.get('[data-testid="domain-clean-url-btn"]').trigger('click')
    expect((wrapper.get('[data-testid="add-domain-input"]').element as HTMLInputElement).value).toBe('sub.demo-apex.example')

    // 4. Step 2 verification failure renders persistent inline troubleshoot card with inline Check DNS button,
    // and successful DNS check clears the stale failure card
    await wrapper.get('[data-testid="resume-domain-402"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="domain-provider-guide"]').exists()).toBe(true)
    await wrapper.get('[data-testid="wizard-verify-dns-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="wizard-step2-troubleshoot-card"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="troubleshoot-step2-inline-probe"]').exists()).toBe(true)

    apiMock.checkDomainCNAME.mockResolvedValueOnce({
      domain: { id: 402, status: 'pending', cert_status: 'pending_dns' },
      matched: true,
      cname_target: 'cname.example.test',
      resolved_cname: 'cname.example.test',
      target_configured: true,
      reason_code: 'cname_matched',
      message: 'Matched',
    })
    await wrapper.get('[data-testid="troubleshoot-step2-inline-probe"] [data-testid="troubleshoot-check-dns-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="wizard-step2-troubleshoot-card"]').exists()).toBe(false)

    // 5. FAQ accordion toggles answers cleanly
    expect(wrapper.find('[data-testid="domain-faq-panel"]').exists()).toBe(true)
    await wrapper.get('[data-testid="domain-faq-item-apexDomain"]').trigger('click')
    expect(wrapper.find('[data-testid="domain-faq-answer-apexDomain"]').exists()).toBe(true)

    wrapper.unmount()
  })

  it('shows initial overview domain error alert & mobile alert dot before visiting Domains and deep-jumps directly to errored domain', async () => {
    const origMatchMedia = window.matchMedia
    window.matchMedia = ((query: string) => ({
      matches: false,
      media: query,
      onchange: null,
      addListener: vi.fn(),
      removeListener: vi.fn(),
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      dispatchEvent: vi.fn(),
    })) as unknown as typeof window.matchMedia

    try {
      apiMock.getOverview.mockResolvedValueOnce({
        ...sampleOverview,
        errored_domains_count: 1,
      })
      apiMock.listDomains.mockResolvedValue({
        items: [
          {
            id: 601,
            subsite_id: 101,
            domain: 'pending-first.example.test',
            verify_token: 'tok-601',
            cert_status: 'pending_dns',
            is_primary: false,
            status: 'pending',
            created_at: '2026-10-01T00:00:00Z',
            updated_at: '2026-10-02T00:00:00Z',
          },
          {
            id: 602,
            subsite_id: 101,
            domain: 'broken-apex.example',
            verify_token: 'tok-602',
            cert_status: 'error',
            cert_error_code: 'dns_not_resolved',
            is_primary: true,
            status: 'active',
            created_at: '2026-10-01T00:00:00Z',
            updated_at: '2026-10-02T00:00:00Z',
          },
          {
            id: 603,
            subsite_id: 101,
            domain: 'banned.example.test',
            verify_token: 'tok-603',
            cert_status: 'error',
            is_primary: false,
            status: 'disabled',
            created_at: '2026-10-01T00:00:00Z',
            updated_at: '2026-10-02T00:00:00Z',
          },
        ],
        cname_target: 'cname.example.test',
      })

      const wrapper = mountView()
      await flushPromises()

      // Immediately visible on Overview BEFORE domains have ever been fetched
      expect(apiMock.listDomains).not.toHaveBeenCalled()
      expect(wrapper.find('[data-testid="overview-domain-error-alert"]').exists()).toBe(true)
      expect(wrapper.find('[data-testid="mobile-section-switcher-btn"] .bg-error').exists()).toBe(true)

      // Clicking "Fix Now" fetches domains ONCE and jumps straight to broken-apex.example (602), not pending-first (601)
      await wrapper.get('[data-testid="overview-fix-domain-btn"]').trigger('click')
      await flushPromises()
      expect(apiMock.listDomains).toHaveBeenCalledTimes(1)
      expect(wrapper.find('[data-testid="wizard-step3-troubleshoot-card"]').exists()).toBe(true)
      expect(wrapper.get('[data-testid="domain-wizard-card"]').text()).toContain('broken-apex.example')

      // Mobile expanded DNS card shows explicit field labels + apex hint tooltip; disabled domain omits empty action row
      await wrapper.get('[data-testid="toggle-dns-domain-602"]').trigger('click')
      const dnsPanel = wrapper.get('[data-testid="domain-dns-details-602"]')
      const dnsPanelText = dnsPanel.text()
      expect(dnsPanelText).toContain('subsiteAdmin.domains.tableHeaders.name')
      expect(dnsPanelText).toContain('subsiteAdmin.domains.tableHeaders.value')
      const apexTooltip = dnsPanel.findComponent(HelpTooltip)
      expect(apexTooltip.exists()).toBe(true)
      expect(apexTooltip.props('content')).toContain('subsiteAdmin.domains.apexRecordHint')
      expect(wrapper.find('[data-testid="mobile-domain-card-603"] .border-t').exists()).toBe(false)

      // Step 2 proactive apex tip shows on pending apex domain before verification fails
      apiMock.listDomains.mockResolvedValueOnce({
        items: [
          {
            id: 604,
            subsite_id: 101,
            domain: 'new-apex.example',
            verify_token: 'tok-604',
            cert_status: 'pending_dns',
            is_primary: false,
            status: 'pending',
            created_at: '2026-10-01T00:00:00Z',
            updated_at: '2026-10-02T00:00:00Z',
          },
        ],
        cname_target: 'cname.example.test',
      })
      await wrapper.get('[data-testid="subsite-refresh-btn"]').trigger('click')
      await flushPromises()
      await wrapper.get('[data-testid="resume-domain-604"]').trigger('click')
      await flushPromises()
      expect(wrapper.find('[data-testid="wizard-step2-apex-tip"]').exists()).toBe(true)

      wrapper.unmount()
    } finally {
      window.matchMedia = origMatchMedia
    }
  })

  it('renders dedicated single-level mobile domain cards and section switcher on narrow viewports', async () => {
    const origMatchMedia = window.matchMedia
    window.matchMedia = ((query: string) => ({
      matches: false,
      media: query,
      onchange: null,
      addListener: vi.fn(),
      removeListener: vi.fn(),
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      dispatchEvent: vi.fn(),
    })) as unknown as typeof window.matchMedia

    try {
      apiMock.listDomains.mockResolvedValue({
        items: [
          {
            id: 501,
            subsite_id: 101,
            domain: 'mobile-apex.example',
            verify_token: 'tok-501',
            cert_status: 'error',
            cert_error_code: 'dns_not_resolved',
            is_primary: true,
            status: 'active',
            created_at: '2026-10-01T00:00:00Z',
            updated_at: '2026-10-02T00:00:00Z',
          },
        ],
        cname_target: 'cname.example.test',
      })

      const wrapper = mountView()
      await flushPromises()
      expect(wrapper.find('[data-testid="mobile-section-switcher-btn"]').exists()).toBe(true)
      expect(wrapper.find('[data-testid="subsite-refresh-btn"]').exists()).toBe(true)

      await clickTab(wrapper, 'subsiteAdmin.tabs.domains')
      expect(wrapper.find('[data-testid="mobile-domains-list"]').exists()).toBe(true)
      expect(wrapper.find('[data-testid="mobile-domain-card-501"]').exists()).toBe(true)
      // Deduplicates error message when domain 501 is already active in Step 3 wizard above
      expect(wrapper.get('[data-testid="domain-cert-error-501"]').text()).toContain(
        'subsiteAdmin.domains.inWizardAboveHint',
      )

      // Expand DNS details inline in mobile card
      await wrapper.get('[data-testid="toggle-dns-domain-501"]').trigger('click')
      expect(wrapper.find('[data-testid="domain-dns-details-501"]').exists()).toBe(true)

      wrapper.unmount()
    } finally {
      window.matchMedia = origMatchMedia
    }
  })

  it('mounts Usage tab lazily and invokes subsite usage endpoints', async () => {
    const wrapper = mountView()
    await flushPromises()

    expect(apiMock.listUsage).not.toHaveBeenCalled()
    expect(apiMock.getUsageStats).not.toHaveBeenCalled()

    await clickTab(wrapper, 'subsiteAdmin.tabs.usage')
    await flushPromises()

    expect(wrapper.find('[data-testid="subsite-panel-usage"]').exists()).toBe(true)
    expect(apiMock.listUsage).toHaveBeenCalledTimes(1)
    expect(apiMock.getUsageStats).toHaveBeenCalledTimes(1)

    wrapper.unmount()
  })

  it('supports copy buttons and batch actions across overview, tickets, and redeem codes', async () => {
    apiMock.listTickets.mockResolvedValue({
      items: [
        {
          id: 1001,
          user_id: 910001,
          user_email: 'sub-user-1@example.test',
          subject: 'Need billing help',
          status: 'open',
          priority: 'normal',
          unread_count: 1,
          last_reply_at: '2026-10-02T00:00:00Z',
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-02T00:00:00Z',
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    apiMock.listRedeemCodes.mockResolvedValue({
      items: [
        {
          id: 901,
          code: 'SUB-DEMO-CODE-901',
          value: 10,
          status: 'unused',
          created_at: '2026-10-01T00:00:00Z',
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })

    const wrapper = mountView()
    await flushPromises()

    await wrapper.get('[data-testid="copy-overview-primary-domain"]').trigger('click')
    expect(copyToClipboardMock).toHaveBeenCalledWith('partner.example.test')

    await clickTab(wrapper, 'subsiteAdmin.tabs.tickets')
    await wrapper.get('[data-testid="copy-ticket-id-1001"]').trigger('click')
    expect(copyToClipboardMock).toHaveBeenCalledWith('1001')

    const ticketCheckbox = wrapper.get('[data-testid="subsite-panel-tickets"] [data-test="select-row"]')
    await ticketCheckbox.trigger('click')
    await wrapper.get('[data-testid="tickets-batch-resolve"]').trigger('click')
    await wrapper.get('[data-testid="confirm-yes"]').trigger('click')
    await flushPromises()
    expect(apiMock.batchUpdateTickets).toHaveBeenCalledWith({ ids: [1001], action: 'resolve' })

    await clickTab(wrapper, 'subsiteAdmin.tabs.finance')
    await wrapper.get('[data-testid="copy-redeem-code-901"]').trigger('click')
    expect(copyToClipboardMock).toHaveBeenCalledWith('SUB-DEMO-CODE-901')

    const redeemCheckbox = wrapper.get('[data-testid="subsite-panel-finance"] [data-test="select-row"]')
    await redeemCheckbox.trigger('click')
    await wrapper.get('[data-testid="redeem-codes-batch-revoke"]').trigger('click')
    await wrapper.get('[data-testid="confirm-yes"]').trigger('click')
    await flushPromises()
    expect(apiMock.batchRevokeRedeemCodes).toHaveBeenCalledWith([901])

    const ordersTabBtn = wrapper.findAll('button').find((b) => b.text().includes('subsiteAdmin.finance.subtabs.orders'))
    expect(ordersTabBtn).toBeTruthy()
    await ordersTabBtn!.trigger('click')
    await vi.waitFor(
      async () => {
        await flushPromises()
        expect(wrapper.find('[data-testid="subsite-panel-orders"]').exists()).toBe(true)
      },
      { timeout: 5000 },
    )
    expect(apiMock.listOrders).toHaveBeenCalled()

    // Users tab & Manage User modal open SubsiteClawbackDialog
    await clickTab(wrapper, 'subsiteAdmin.tabs.users')
    await wrapper.get('[data-testid="clawback-user-910001"]').trigger('click')
    await flushPromises()
    expect(apiMock.getUserClawbackPreview).toHaveBeenCalledWith(910001)
    expect(wrapper.find('[data-testid="subsite-clawback-dialog"]').exists()).toBe(true)

    wrapper.unmount()
  })

  it('refreshes default L2 user rate from refreshed assignable groups unless user edited rate or switched group while loading', async () => {
    const initialGroups = [
      {
        group_id: 1,
        group_name: 'Claude Core',
        display_name: 'Claude Subsite',
        platform: 'anthropic',
        floor_rate_multiplier: 1.1,
        rate_multiplier: 1.4,
        enabled: true,
        is_self_operated: false,
      },
      {
        group_id: 2,
        group_name: 'Self DeepSeek',
        display_name: 'Self DeepSeek',
        platform: 'deepseek',
        floor_rate_multiplier: 0,
        rate_multiplier: 0.8,
        enabled: true,
        is_self_operated: true,
      },
    ]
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
        {
          group_id: 2,
          group_name: 'Self DeepSeek',
          platform: 'deepseek',
          floor_rate_multiplier: 0.5,
          max_rate_multiplier: 3,
          rate_multiplier: 0.8,
          enabled: true,
          display_name: 'Self DeepSeek',
          description: '',
          sort_order: 2,
        },
      ],
    })

    // Case 1: Untouched dialog updates stale cached rate (1.4) to refreshed group base rate (2.3).
    let resolveAssignable1!: (val: unknown) => void
    apiMock.listAssignableGroups.mockImplementationOnce(
      () => new Promise((resolve) => { resolveAssignable1 = resolve }),
    )
    const wrapper = mountView()
    await flushPromises()
    await clickTab(wrapper, 'subsiteAdmin.tabs.users')

    const openClick1 = wrapper.get('[data-testid="manage-user-910001"]').trigger('click')
    await flushPromises()
    expect((wrapper.get('[data-testid="user-exclusive-rate-input"]').element as HTMLInputElement).value).toBe('1.4')

    resolveAssignable1({
      items: [
        { ...initialGroups[0], rate_multiplier: 2.3 },
        initialGroups[1],
      ],
    })
    await openClick1
    await flushPromises()
    expect((wrapper.get('[data-testid="user-exclusive-rate-input"]').element as HTMLInputElement).value).toBe('2.3')

    // Case 2: Manually editing rate while refresh is in flight preserves user input (1.95).
    const closeBtn1 = wrapper
      .findAll('[data-testid="base-dialog"] button')
      .find((btn) => btn.text().includes('common.close'))
    await closeBtn1!.trigger('click')
    await flushPromises()

    let resolveAssignable2!: (val: unknown) => void
    apiMock.listAssignableGroups.mockImplementationOnce(
      () => new Promise((resolve) => { resolveAssignable2 = resolve }),
    )
    const openClick2 = wrapper.get('[data-testid="manage-user-910001"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="user-exclusive-rate-input"]').setValue('1.95')
    resolveAssignable2({
      items: [
        { ...initialGroups[0], rate_multiplier: 3.1 },
        initialGroups[1],
      ],
    })
    await openClick2
    await flushPromises()
    expect((wrapper.get('[data-testid="user-exclusive-rate-input"]').element as HTMLInputElement).value).toBe('1.95')

    // Case 3: Switching selected group while refresh is in flight preserves selected group & its rate (0.8).
    const closeBtn2 = wrapper
      .findAll('[data-testid="base-dialog"] button')
      .find((btn) => btn.text().includes('common.close'))
    await closeBtn2!.trigger('click')
    await flushPromises()

    let resolveAssignable3!: (val: unknown) => void
    apiMock.listAssignableGroups.mockImplementationOnce(
      () => new Promise((resolve) => { resolveAssignable3 = resolve }),
    )
    const openClick3 = wrapper.get('[data-testid="manage-user-910001"]').trigger('click')
    await flushPromises()
    wrapper.getComponent('[data-testid="user-exclusive-rate-group-select"]').vm.$emit('update:modelValue', 2)
    await flushPromises()
    expect((wrapper.get('[data-testid="user-exclusive-rate-input"]').element as HTMLInputElement).value).toBe('0.8')

    resolveAssignable3({
      items: [
        { ...initialGroups[0], rate_multiplier: 4.2 },
        { ...initialGroups[1], rate_multiplier: 0.9 },
      ],
    })
    await openClick3
    await flushPromises()
    expect((wrapper.get('[data-testid="user-exclusive-rate-input"]').element as HTMLInputElement).value).toBe('0.8')

    wrapper.unmount()
  })

  it('preserves lastGeneratedCodes receipt across finance subtab switches and emits overview refresh before reload finishes', async () => {
    apiMock.createRedeemCodes.mockResolvedValueOnce({
      codes: [
        {
          id: 9501,
          code: 'SUB-RECEIPT-ALPHA',
          value: 10,
          status: 'unused',
          created_at: '2026-10-01T00:00:00Z',
        },
      ],
      total_deducted: 10,
    })

    let resolveReloadAfterCreate!: (value: unknown) => void
    apiMock.listRedeemCodes
      .mockResolvedValueOnce({ items: [], total: 0, page: 1, page_size: 20, pages: 1 })
      .mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            resolveReloadAfterCreate = resolve
          }),
      )
      .mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20, pages: 1 })

    const wrapper = mountView()
    await flushPromises()
    await clickTab(wrapper, 'subsiteAdmin.tabs.finance')

    const overviewCallsBefore = apiMock.getOverview.mock.calls.length
    await wrapper.get('[data-testid="open-create-redeem-btn"]').trigger('click')
    await wrapper.get('[data-testid="redeem-value-input"]').setValue('10')
    await wrapper.get('[data-testid="redeem-count-input"]').setValue('1')
    await wrapper.get('#create-redeem-form').trigger('submit')
    await flushPromises()

    // overview-changed must fire BEFORE listRedeemCodes reload finishes
    expect(apiMock.getOverview.mock.calls.length).toBeGreaterThan(overviewCallsBefore)
    expect(wrapper.text()).toContain('SUB-RECEIPT-ALPHA')

    resolveReloadAfterCreate({ items: [], total: 0, page: 1, page_size: 20, pages: 1 })
    await flushPromises()

    // Switch away to Ledger subtab and return to Codes & Transfer -> receipt must persist
    await wrapper.get('[data-testid="finance-subtab-ledger"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="finance-subtab-codesAndTransfer"]').trigger('click')
    await flushPromises()

    expect(wrapper.text()).toContain('SUB-RECEIPT-ALPHA')
    wrapper.unmount()
  })

  it('retries failed announcements on Brand tab revisit without clobbering loaded brand form while Refresh reloads both', async () => {
    apiMock.getBrand
      .mockResolvedValueOnce({
        site_name: 'Initial Brand Name',
        site_subtitle: 'Subtitle',
        logo_url: '',
        contact_url: 'https://support.example.test',
        footer_text: 'Footer',
        model_plaza_description: '',
        show_main_announcements: true,
      })
      .mockResolvedValueOnce({
        site_name: 'Refreshed Brand Name',
        site_subtitle: 'Subtitle',
        logo_url: '',
        contact_url: 'https://support.example.test',
        footer_text: 'Footer',
        model_plaza_description: '',
        show_main_announcements: true,
      })

    apiMock.listAnnouncements
      .mockRejectedValueOnce(new Error('announcements temporary outage'))
      .mockResolvedValueOnce({
        items: [
          {
            id: 401,
            title: 'Recovered Announcement',
            content: 'Now loaded on revisit',
            status: 'active',
            notify_mode: 'silent',
            created_at: '2026-10-01T00:00:00Z',
            updated_at: '2026-10-01T00:00:00Z',
          },
        ],
        total: 1,
        page: 1,
        page_size: 50,
        pages: 1,
      })
      .mockResolvedValueOnce({
        items: [
          {
            id: 402,
            title: 'Refreshed Announcement',
            content: 'After explicit refresh',
            status: 'active',
            notify_mode: 'silent',
            created_at: '2026-10-01T00:00:00Z',
            updated_at: '2026-10-01T00:00:00Z',
          },
        ],
        total: 1,
        page: 1,
        page_size: 50,
        pages: 1,
      })

    const wrapper = mountView()
    await flushPromises()

    // First visit to Brand tab: getBrand succeeds, listAnnouncements fails
    await clickTab(wrapper, 'subsiteAdmin.tabs.brand')
    expect(apiMock.getBrand).toHaveBeenCalledTimes(1)
    expect(apiMock.listAnnouncements).toHaveBeenCalledTimes(1)
    expect((wrapper.get('[data-testid="brand-site-name"]').element as HTMLInputElement).value).toBe('Initial Brand Name')

    // User edits brand form locally
    await wrapper.get('[data-testid="brand-site-name"]').setValue('Unsaved Owner Edit')

    // Switch away to Overview and return to Brand tab
    await clickTab(wrapper, 'subsiteAdmin.tabs.overview')
    await clickTab(wrapper, 'subsiteAdmin.tabs.brand')

    // Announcements must retry, while getBrand is NOT re-called and unsaved brand edit is preserved
    expect(apiMock.listAnnouncements).toHaveBeenCalledTimes(2)
    expect(apiMock.getBrand).toHaveBeenCalledTimes(1)
    expect((wrapper.get('[data-testid="brand-site-name"]').element as HTMLInputElement).value).toBe('Unsaved Owner Edit')
    expect(wrapper.text()).toContain('Recovered Announcement')

    // Explicit Refresh reloads both brand and announcements
    await wrapper.get('[data-testid="subsite-refresh-btn"]').trigger('click')
    await flushPromises()

    expect(apiMock.getBrand).toHaveBeenCalledTimes(2)
    expect(apiMock.listAnnouncements).toHaveBeenCalledTimes(3)
    expect((wrapper.get('[data-testid="brand-site-name"]').element as HTMLInputElement).value).toBe('Refreshed Brand Name')
    expect(wrapper.text()).toContain('Refreshed Announcement')
    wrapper.unmount()
  })

  it('allows Security tab ensureLoaded retry when an earlier pending load later fails', async () => {
    let rejectFirstSecurity!: (err: unknown) => void
    apiMock.getSecurityConfig
      .mockImplementationOnce(
        () =>
          new Promise((_resolve, reject) => {
            rejectFirstSecurity = reject
          }),
      )
      .mockResolvedValueOnce({
        captcha_provider: 'turnstile',
        turnstile_site_key: 'site-key-retry-ok',
        has_turnstile_secret_key: false,
        tencent_app_id: '',
        tencent_region: 'cn',
        has_tencent_app_secret_key: false,
        has_tencent_cloud_secret_id: false,
        has_tencent_cloud_secret_key: false,
        aliyun_scene_id: '',
        aliyun_prefix: '',
        aliyun_region: 'cn',
        has_aliyun_access_key_id: false,
        has_aliyun_access_key_secret: false,
        oauth_providers: {},
        smtp_mode: 'inherit_platform',
        smtp_provider: 'smtp',
        smtp_port: 587,
        smtp_use_tls: true,
        has_smtp_password: false,
      })

    const wrapper = mountView()
    await flushPromises()

    // First entry starts slow security config request
    await clickTab(wrapper, 'subsiteAdmin.tabs.security')
    expect(apiMock.getSecurityConfig).toHaveBeenCalledTimes(1)

    // Leave and revisit Security tab while first request is still pending -> must retry
    await clickTab(wrapper, 'subsiteAdmin.tabs.overview')
    await clickTab(wrapper, 'subsiteAdmin.tabs.security')
    expect(apiMock.getSecurityConfig).toHaveBeenCalledTimes(2)

    // First stale request fails later -> must be ignored without clobbering or popping stale error
    rejectFirstSecurity(new Error('stale security failure'))
    await flushPromises()
    expect(showErrorMock).not.toHaveBeenCalled()

    // Revisit again after successful load -> skipped because securityLoaded is now true
    await clickTab(wrapper, 'subsiteAdmin.tabs.overview')
    await clickTab(wrapper, 'subsiteAdmin.tabs.security')
    expect(apiMock.getSecurityConfig).toHaveBeenCalledTimes(2)
    wrapper.unmount()
  })

  it('guards auto-sync rule hydration, reconciles after non-cancel save errors, and ignores stale reads', async () => {
    let resolveFirstGroups!: (val: {
      items: unknown[]
      auto_sync_rule: { enabled: boolean; visibility: 'show' | 'hide'; pricing_mode: 'percent' | 'fixed_delta' | 'floor'; pricing_value: number }
    }) => void
    apiMock.listGroups
      .mockRejectedValueOnce(new Error('initial groups fetch failed'))
      .mockResolvedValueOnce({
        items: [
          {
            group_id: 10,
            group_name: 'OpenAI Default',
            platform: 'openai',
            floor_rate_multiplier: 1.0,
            max_rate_multiplier: 0,
            rate_multiplier: 1.0,
            enabled: false,
            configured: false,
            display_name: 'OpenAI Default',
            description: '',
            sort_order: 1,
          },
        ],
        auto_sync_rule: {
          enabled: false,
          visibility: 'show',
          pricing_mode: 'percent',
          pricing_value: 0,
        },
      })
      .mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            resolveFirstGroups = resolve
          }),
      )

    const wrapper = mountView()
    await flushPromises()

    // 1. Initial loadGroups failure keeps auto-sync switch disabled until hydration succeeds.
    await clickTab(wrapper, 'subsiteAdmin.tabs.pricing')
    await flushPromises()
    const switchEl = () => wrapper.find('[data-testid="auto-sync-enabled-switch"]')
    expect(switchEl().attributes('disabled')).toBeDefined()

    // Retry loading groups (leave & revisit pricing tab since groupsLoaded is still false) -> succeeds & enables bar.
    await clickTab(wrapper, 'subsiteAdmin.tabs.overview')
    await clickTab(wrapper, 'subsiteAdmin.tabs.pricing')
    await flushPromises()
    expect(switchEl().attributes('disabled')).toBeUndefined()

    // 2. Non-cancellation save error triggers getGroupAutoSyncRule reconciliation and syncs committed server state.
    apiMock.updateGroupAutoSyncRule.mockRejectedValueOnce(new Error('apply_existing partial failure'))
    apiMock.getGroupAutoSyncRule.mockResolvedValueOnce({
      enabled: true,
      visibility: 'show',
      pricing_mode: 'percent',
      pricing_value: 20,
    })

    await switchEl().trigger('click')
    await wrapper.find('[data-testid="auto-sync-pricing-value"]').setValue('20')
    await wrapper.find('[data-testid="auto-sync-save-btn"]').trigger('click')
    await flushPromises()

    expect(apiMock.getGroupAutoSyncRule).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="auto-sync-status-badge"]').text()).toContain(
      'subsiteAdmin.pricing.autoSync.statusOn',
    )
    expect(
      (wrapper.find('[data-testid="auto-sync-pricing-value"]').element as HTMLInputElement).value,
    ).toBe('20')
    expect(switchEl().attributes('disabled')).toBeUndefined()

    // 3. When reconciliation itself fails after save error, bar stays disabled instead of showing stale state.
    apiMock.updateGroupAutoSyncRule.mockRejectedValueOnce(new Error('save failed'))
    apiMock.getGroupAutoSyncRule.mockRejectedValueOnce(new Error('reconcile failed'))

    await switchEl().trigger('click')
    await wrapper.find('[data-testid="auto-sync-save-btn"]').trigger('click')
    await flushPromises()

    expect(apiMock.getGroupAutoSyncRule).toHaveBeenCalledTimes(2)
    expect(switchEl().attributes('disabled')).toBeDefined()

    // Recover via fresh listGroups and verify stale in-flight read cannot overwrite a newly saved rule.
    await clickTab(wrapper, 'subsiteAdmin.tabs.overview')
    await clickTab(wrapper, 'subsiteAdmin.tabs.pricing')
    if (resolveFirstGroups) {
      resolveFirstGroups({
        items: [],
        auto_sync_rule: {
          enabled: false,
          visibility: 'show',
          pricing_mode: 'percent',
          pricing_value: 0,
        },
      })
      await flushPromises()
    }
    expect(switchEl().attributes('disabled')).toBeUndefined()

    // 4. Start a save, trigger a stale concurrent listGroups refresh while save is pending,
    // resolve save first, then resolve stale listGroups -> committed save must NOT be clobbered.
    let resolveSave!: (val: {
      rule: { enabled: boolean; visibility: 'show' | 'hide'; pricing_mode: 'percent' | 'fixed_delta' | 'floor'; pricing_value: number }
      synced_count: number
    }) => void
    let resolveStaleRefresh!: (val: {
      items: unknown[]
      auto_sync_rule: { enabled: boolean; visibility: 'show' | 'hide'; pricing_mode: 'percent' | 'fixed_delta' | 'floor'; pricing_value: number }
    }) => void
    apiMock.updateGroupAutoSyncRule.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveSave = resolve
        }),
    )
    apiMock.listGroups.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveStaleRefresh = resolve
        }),
    )

    await switchEl().trigger('click')
    await wrapper.find('[data-testid="auto-sync-pricing-value"]').setValue('35')
    await wrapper.find('[data-testid="auto-sync-save-btn"]').trigger('click')

    // Trigger refresh directly via data-testid while save is in flight.
    await wrapper.get('[data-testid="subsite-refresh-btn"]').trigger('click')
    expect(resolveStaleRefresh).toBeTypeOf('function')

    resolveSave({
      rule: {
        enabled: true,
        visibility: 'show',
        pricing_mode: 'percent',
        pricing_value: 35,
      },
      synced_count: 0,
    })
    await flushPromises()
    expect(wrapper.find('[data-testid="auto-sync-status-badge"]').text()).toContain(
      'subsiteAdmin.pricing.autoSync.statusOn',
    )
    expect(
      (wrapper.find('[data-testid="auto-sync-pricing-value"]').element as HTMLInputElement).value,
    ).toBe('35')

    resolveStaleRefresh({
      items: [],
      auto_sync_rule: {
        enabled: false,
        visibility: 'show',
        pricing_mode: 'percent',
        pricing_value: 0,
      },
    })
    await flushPromises()
    expect(wrapper.find('[data-testid="auto-sync-status-badge"]').text()).toContain(
      'subsiteAdmin.pricing.autoSync.statusOn',
    )
    expect(
      (wrapper.find('[data-testid="auto-sync-pricing-value"]').element as HTMLInputElement).value,
    ).toBe('35')
    wrapper.unmount()
  })

  it('renders funding breakdown alongside total_spent in the Users tab for desktop and mobile cards', async () => {
    apiMock.listUsers.mockResolvedValueOnce({
      items: [
        {
          id: 910099,
          email: 'transfer-user@example.test',
          username: 'TransferUser',
          status: 'active',
          balance: 35,
          bonus_balance: 0,
          owner_net_funded: 50,
          max_refundable_clawback: 35,
          max_balance_clawback: 35,
          total_spent: 15,
          total_recharged: 0,
          funding_breakdown: {
            owner_transfer_in: 50,
            owner_redeem_in: 0,
            owner_clawback_out: 0,
            owner_net_funded: 50,
            user_recharged: 0,
            total_funded: 50,
          },
          allowed_groups: null,
          group_rates: {},
          created_at: '2026-12-09T00:00:00Z',
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })

    const wrapper = mountView()
    await flushPromises()
    await clickTab(wrapper, 'subsiteAdmin.tabs.users')

    expect(wrapper.get('[data-testid="mobile-user-total-funded-910099"]').text()).toBe('$50.00')
    expect(wrapper.get('[data-testid="user-total-funded-910099"]').text()).toBe('$50.00')
    expect(wrapper.get('[data-testid="user-funding-hints-910099"]').text()).toContain(
      'subsiteAdmin.users.funding.shortTransfer $50.00',
    )
    expect(wrapper.text()).toContain('$15.00')
    wrapper.unmount()
  })

  it('configures main-site distributed group image generation, validates floor, previews live retail price, and preserves Chinese spaces', async () => {
    apiMock.listGroups.mockResolvedValue({
      items: [
        {
          group_id: 21,
          group_name: '主站生图分组',
          platform: 'gemini',
          floor_rate_multiplier: 1.0,
          max_rate_multiplier: 0,
          rate_multiplier: 1.2,
          enabled: true,
          configured: true,
          display_name: '主站生图分组',
          description: '',
          hide_description: false,
          sort_order: 1,
          group_allow_image_generation: true,
          group_allow_batch_image_generation: true,
          group_image_rate_independent: true,
          group_image_rate_multiplier: 1.5,
          image_floor_rate_multiplier: 1.5,
          group_image_price_1k: 0.1,
          group_image_price_2k: 0.2,
          group_image_price_4k: 0.4,
          allow_image_generation: null,
          effective_allow_image_generation: true,
          image_rate_multiplier: null,
          effective_image_rate_multiplier: 1.5,
        },
        {
          group_id: 22,
          group_name: '主站纯文本分组',
          platform: 'openai',
          floor_rate_multiplier: 1.0,
          max_rate_multiplier: 0,
          rate_multiplier: 1.2,
          enabled: true,
          configured: true,
          display_name: '主站纯文本分组',
          description: '',
          hide_description: false,
          sort_order: 2,
          group_allow_image_generation: false,
          effective_allow_image_generation: false,
        },
      ],
      max_markup_ratio: 3.0,
    })
    apiMock.updateGroup.mockResolvedValue({
      group_id: 21,
      group_name: '主站生图分组',
      platform: 'gemini',
      floor_rate_multiplier: 1.0,
      max_rate_multiplier: 0,
      rate_multiplier: 1.2,
      enabled: true,
      configured: true,
      display_name: '「分站」中文 生图通道',
      description: '',
      hide_description: false,
      sort_order: 1,
      group_allow_image_generation: true,
      image_floor_rate_multiplier: 1.5,
      allow_image_generation: false,
      effective_allow_image_generation: false,
      image_rate_multiplier: 2.5,
      effective_image_rate_multiplier: 2.5,
    })

    const wrapper = mountView()
    await flushPromises()
    await clickTab(wrapper, 'subsiteAdmin.tabs.pricing')

    // Open image-enabled group edit modal
    await wrapper.get('[data-testid="edit-group-21"]').trigger('click')
    await flushPromises()

    // Base preview initially uses main-site independent image floor 1.5x -> 1K $0.10 * 1.5 = $0.1500
    expect(wrapper.get('[data-testid="edit-group-image-config"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="edit-group-image-retail-1k"]').text()).toBe('$0.1500')

    // Chinese name input preserves trailing spaces while typing (no v-model.trim IME breakage)
    const displayNameInput = wrapper.get('[data-testid="edit-group-display-name-input"]')
    await displayNameInput.setValue('「分站」中文 生图通道 ')
    expect((displayNameInput.element as HTMLInputElement).value).toBe('「分站」中文 生图通道 ')

    // Setting image rate below floor (1.4 < 1.5) shows error and disables save
    const imageRateInput = wrapper.get('[data-testid="edit-group-image-rate-input"]')
    await imageRateInput.setValue('1.4')
    await flushPromises()
    expect(wrapper.get('[data-testid="edit-group-image-rate-error"]').exists()).toBe(true)
    expect((wrapper.get('[data-testid="edit-group-save-btn"]').element as HTMLButtonElement).disabled).toBe(true)

    // Setting valid image rate 2.5 updates live retail preview -> 1K $0.10 * 2.5 = $0.2500
    await imageRateInput.setValue('2.5')
    await flushPromises()
    expect(wrapper.find('[data-testid="edit-group-image-rate-error"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="edit-group-image-retail-1k"]').text()).toBe('$0.2500')
    expect(wrapper.get('[data-testid="edit-group-image-retail-4k"]').text()).toBe('$1.0000')

    // Toggle subsite allow_image_generation off and submit
    await wrapper.get('[data-testid="edit-group-allow-image-switch"]').trigger('click')
    await wrapper.get('#subsite-group-form').trigger('submit')
    await flushPromises()

    expect(apiMock.updateGroup).toHaveBeenCalledWith(
      21,
      expect.objectContaining({
        display_name: '「分站」中文 生图通道',
        allow_image_generation: false,
        image_rate_multiplier: 2.5,
      }),
    )

    // Saving an unrelated description change on an image-enabled group omits untouched image fields
    apiMock.updateGroup.mockClear()
    await wrapper.get('[data-testid="edit-group-21"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="edit-group-display-name-input"]').setValue('「分站」仅改名称')
    await wrapper.get('#subsite-group-form').trigger('submit')
    await flushPromises()
    expect(apiMock.updateGroup).toHaveBeenCalledTimes(1)
    const untouchedPayload = apiMock.updateGroup.mock.calls[0][1]
    expect(untouchedPayload.display_name).toBe('「分站」仅改名称')
    expect('allow_image_generation' in untouchedPayload).toBe(false)
    expect('image_rate_multiplier' in untouchedPayload).toBe(false)

    // Opening upstream-disabled group shows read-only notice and omits image fields on save
    await wrapper.get('[data-testid="edit-group-22"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="edit-group-image-main-disabled-notice"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="edit-group-allow-image-switch"]').exists()).toBe(false)

    wrapper.unmount()
  })

  it('displays owner wholesale discount badge and strikethrough standard floor in table and edit modal', async () => {
    apiMock.listGroups.mockResolvedValue({
      items: [
        {
          group_id: 31,
          group_name: 'Claude Partner Pool',
          platform: 'anthropic',
          floor_rate_multiplier: 0.75,
          base_floor_rate_multiplier: 0.8,
          owner_discount_rate_multiplier: 0.75,
          max_rate_multiplier: 0,
          rate_multiplier: 0.8,
          enabled: true,
          configured: true,
          display_name: 'Claude Partner Pool',
          description: '',
          hide_description: false,
          sort_order: 1,
        },
        {
          group_id: 32,
          group_name: 'Standard Pool',
          platform: 'openai',
          floor_rate_multiplier: 1.0,
          base_floor_rate_multiplier: 1.0,
          owner_discount_rate_multiplier: null,
          max_rate_multiplier: 0,
          rate_multiplier: 1.2,
          enabled: true,
          configured: true,
          display_name: 'Standard Pool',
          description: '',
          hide_description: false,
          sort_order: 2,
        },
      ],
      max_markup_ratio: 3.0,
    })
    apiMock.updateGroup.mockResolvedValue({
      group_id: 31,
      group_name: 'Claude Partner Pool',
      platform: 'anthropic',
      floor_rate_multiplier: 0.75,
      base_floor_rate_multiplier: 0.8,
      owner_discount_rate_multiplier: 0.75,
      max_rate_multiplier: 0,
      rate_multiplier: 0.76,
      enabled: true,
      configured: true,
      display_name: 'Claude Partner Pool',
      description: '',
      hide_description: false,
      sort_order: 1,
    })

    const wrapper = mountView()
    await flushPromises()
    await clickTab(wrapper, 'subsiteAdmin.tabs.pricing')

    // Discounted group shows strikethrough base floor, active discounted floor, and wholesale badge
    expect(wrapper.get('[data-testid="group-base-floor-31"]').text()).toContain('0.8')
    expect(wrapper.get('[data-testid="group-effective-floor-31"]').text()).toContain('0.75')
    expect(wrapper.get('[data-testid="group-owner-discount-badge-31"]').text()).toContain(
      'subsiteAdmin.pricing.ownerDiscountBadge',
    )
    // Retail equal to main-site 0.80 earns +0.0500x spread against 0.75 wholesale floor
    expect(wrapper.text()).toContain('+0.0500x')

    // Non-discounted group does NOT show wholesale badge or strikethrough base floor
    expect(wrapper.find('[data-testid="group-base-floor-32"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="group-owner-discount-badge-32"]').exists()).toBe(false)

    // Open edit modal for discounted group: banner renders and allows setting retail 0.76 (>= 0.75, < 0.80)
    await wrapper.get('[data-testid="edit-group-31"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="edit-group-owner-discount-banner"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="edit-group-base-floor"]').text()).toContain('0.8')
    expect(wrapper.get('[data-testid="edit-group-discount-floor"]').text()).toContain('0.75')

    const rateInput = wrapper.get('[data-testid="edit-group-rate-input"]')
    await rateInput.setValue('0.74')
    await flushPromises()
    expect(wrapper.get('[data-testid="edit-group-rate-error"]').exists()).toBe(true)

    await rateInput.setValue('0.76')
    await flushPromises()
    expect(wrapper.find('[data-testid="edit-group-rate-error"]').exists()).toBe(false)

    await wrapper.get('#subsite-group-form').trigger('submit')
    await flushPromises()
    expect(apiMock.updateGroup).toHaveBeenCalledWith(
      31,
      expect.objectContaining({
        rate_multiplier: 0.76,
      }),
    )

    // Non-discounted group modal does NOT show discount banner
    await wrapper.get('[data-testid="edit-group-32"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="edit-group-owner-discount-banner"]').exists()).toBe(false)

    wrapper.unmount()
  })

  it('does not coerce decimal rate inputs to 0 on Backspace across group edit, quick setup, auto-sync, and L2 exclusive rate', async () => {
    apiMock.listGroups.mockResolvedValue({
      items: [
        {
          group_id: 31,
          group_name: 'LowRateGroup',
          platform: 'anthropic',
          floor_rate_multiplier: 0.05,
          rate_multiplier: 0.08,
          enabled: true,
          configured: true,
          display_name: 'LowRateGroup',
          description: '',
          hide_description: false,
          sort_order: 1,
          group_allow_image_generation: true,
          group_image_rate_independent: true,
          group_image_rate_multiplier: 0.05,
          image_floor_rate_multiplier: 0.05,
          image_rate_multiplier: 0.08,
          effective_allow_image_generation: true,
          effective_image_rate_multiplier: 0.08,
        },
      ],
    })
    apiMock.listAssignableGroups.mockResolvedValue({
      items: [
        {
          group_id: 31,
          group_name: 'LowRateGroup',
          display_name: 'LowRateGroup',
          platform: 'anthropic',
          floor_rate_multiplier: 0.05,
          rate_multiplier: 0.08,
          enabled: true,
          is_self_operated: false,
        },
      ],
    })
    apiMock.updateGroup.mockResolvedValue({ group_id: 31, rate_multiplier: 0.09 })
    apiMock.setUserGroupRate.mockResolvedValue({ message: 'ok' })

    const wrapper = mountView()
    await flushPromises()
    await clickTab(wrapper, 'subsiteAdmin.tabs.pricing')

    // 1. Group edit modal rate input & image rate input
    await wrapper.get('[data-testid="edit-group-31"]').trigger('click')
    await flushPromises()

    const rateInput = wrapper.get('[data-testid="edit-group-rate-input"]')
    const rateEl = rateInput.element as HTMLInputElement
    expect(rateEl.type).toBe('text')
    expect(rateEl.getAttribute('inputmode')).toBe('decimal')

    // Simulate Backspace on "0.08" -> "0.0" -> "0." -> "" (real @nuxt/ui UInput must NEVER snap to "0")
    await rateInput.setValue('0.0')
    await flushPromises()
    expect(rateEl.value).toBe('0.0')

    await rateInput.setValue('0.')
    await flushPromises()
    expect(rateEl.value).toBe('0.')

    await rateInput.setValue('')
    await flushPromises()
    expect(rateEl.value).toBe('')
    expect(wrapper.find('[data-testid="edit-group-rate-error"]').exists()).toBe(true)
    expect((wrapper.get('[data-testid="edit-group-save-btn"]').element as HTMLButtonElement).disabled).toBe(true)

    // Image rate input also preserves "0.0" without snapping to "0"
    const imageRateInput = wrapper.get('[data-testid="edit-group-image-rate-input"]')
    const imageRateEl = imageRateInput.element as HTMLInputElement
    expect(imageRateEl.type).toBe('text')
    await imageRateInput.setValue('0.0')
    await flushPromises()
    expect(imageRateEl.value).toBe('0.0')
    await imageRateInput.setValue('0.09')
    await flushPromises()

    await rateInput.setValue('0.09')
    await flushPromises()
    expect(wrapper.find('[data-testid="edit-group-rate-error"]').exists()).toBe(false)
    expect((wrapper.get('[data-testid="edit-group-save-btn"]').element as HTMLButtonElement).disabled).toBe(false)

    await wrapper.get('#subsite-group-form').trigger('submit')
    await flushPromises()
    expect(apiMock.updateGroup).toHaveBeenCalledWith(31, expect.objectContaining({ rate_multiplier: 0.09 }))

    // 2. Quick-setup pricing input preserves "0.0" without snapping to "0"
    const quickInput = wrapper.get('[data-testid="owner-quick-pricing-value"]')
    const quickEl = quickInput.element as HTMLInputElement
    expect(quickEl.type).toBe('text')
    await quickInput.setValue('0.0')
    await flushPromises()
    expect(quickEl.value).toBe('0.0')

    // 3. L2 exclusive user rate input preserves "0.0" and "" without snapping to "0"
    await clickTab(wrapper, 'subsiteAdmin.tabs.users')
    await wrapper.get('[data-testid="manage-user-910001"]').trigger('click')
    await flushPromises()

    const userRateInput = wrapper.get('[data-testid="user-exclusive-rate-input"]')
    const userRateEl = userRateInput.element as HTMLInputElement
    expect(userRateEl.type).toBe('text')
    expect(userRateEl.getAttribute('inputmode')).toBe('decimal')

    await userRateInput.setValue('0.0')
    await flushPromises()
    expect(userRateEl.value).toBe('0.0')

    await userRateInput.setValue('')
    await flushPromises()
    expect(userRateEl.value).toBe('')
    expect(wrapper.find('[data-testid="user-exclusive-rate-error"]').exists()).toBe(true)
    expect((wrapper.get('[data-testid="user-exclusive-rate-submit"]').element as HTMLButtonElement).disabled).toBe(true)

    await userRateInput.setValue('0.09')
    await flushPromises()
    expect(wrapper.find('[data-testid="user-exclusive-rate-error"]').exists()).toBe(false)
    expect((wrapper.get('[data-testid="user-exclusive-rate-submit"]').element as HTMLButtonElement).disabled).toBe(false)

    await wrapper.get('[data-testid="user-exclusive-rate-submit"]').trigger('click')
    await flushPromises()
    expect(apiMock.setUserGroupRate).toHaveBeenCalledWith(910001, 31, 0.09)

    wrapper.unmount()
  })

  it('Issue #945: manages per-group disabled_models blacklist and omits disabled_models on untouched edits', async () => {
    apiMock.listGroups.mockResolvedValue({
      items: [
        {
          group_id: 31,
          group_name: 'OpenAI Core',
          platform: 'openai',
          floor_rate_multiplier: 1.0,
          max_rate_multiplier: 0,
          rate_multiplier: 1.2,
          enabled: true,
          configured: true,
          display_name: 'OpenAI Sub',
          description: '',
          hide_description: false,
          sort_order: 1,
          disabled_models: ['gpt-4o'],
        },
      ],
      max_markup_ratio: 3.0,
    })
    apiMock.listGroupModels.mockResolvedValue({
      models: ['gpt-4o', 'gpt-5.4', 'gpt-5.4-mini'],
    })
    apiMock.updateGroup.mockResolvedValue({
      group_id: 31,
      group_name: 'OpenAI Core',
      platform: 'openai',
      floor_rate_multiplier: 1.0,
      max_rate_multiplier: 0,
      rate_multiplier: 1.2,
      enabled: true,
      configured: true,
      display_name: 'OpenAI Sub',
      description: '',
      hide_description: false,
      sort_order: 1,
      disabled_models: ['gpt-5.4', 'o3-pro'],
    })

    const wrapper = mountView()
    await flushPromises()
    await clickTab(wrapper, 'subsiteAdmin.tabs.pricing')

    // Pricing table renders disabled models badge
    expect(wrapper.get('[data-testid="pricing-group-disabled-models-badge-31"]').exists()).toBe(true)

    // Opening edit modal loads candidate models and shows existing chip
    await wrapper.get('[data-testid="edit-group-31"]').trigger('click')
    await flushPromises()
    expect(apiMock.listGroupModels).toHaveBeenCalledWith(31)
    expect(wrapper.get('[data-testid="disabled-model-chip-gpt-4o"]').exists()).toBe(true)

    // Saving an unrelated display_name change omits disabled_models from payload
    await wrapper.get('[data-testid="edit-group-display-name-input"]').setValue('OpenAI Sub Renamed')
    await wrapper.get('#subsite-group-form').trigger('submit')
    await flushPromises()
    expect(apiMock.updateGroup).toHaveBeenCalledTimes(1)
    const untouchedPayload = apiMock.updateGroup.mock.calls[0][1]
    expect(untouchedPayload.display_name).toBe('OpenAI Sub Renamed')
    expect('disabled_models' in untouchedPayload).toBe(false)

    // Re-open, remove gpt-4o, toggle candidate gpt-5.4, add custom o3-pro, and save
    apiMock.updateGroup.mockClear()
    await wrapper.get('[data-testid="edit-group-31"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="remove-disabled-model-gpt-4o"]').trigger('click')
    await wrapper.get('[data-testid="toggle-disabled-model-candidate-gpt-5.4"]').trigger('click')
    await wrapper.get('[data-testid="edit-group-disabled-models-custom-input"]').setValue('o3-pro, GPT-5.4')
    await wrapper.get('[data-testid="edit-group-disabled-models-add-btn"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="disabled-model-chip-gpt-4o"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="disabled-model-chip-gpt-5.4"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="disabled-model-chip-o3-pro"]').exists()).toBe(true)

    await wrapper.get('#subsite-group-form').trigger('submit')
    await flushPromises()
    expect(apiMock.updateGroup).toHaveBeenCalledWith(
      31,
      expect.objectContaining({
        disabled_models: ['gpt-5.4', 'o3-pro'],
      }),
    )

    wrapper.unmount()
  })

  it('edits, quick-picks, and clears ccs_preferred_model for a distributed subsite group', async () => {
    apiMock.listGroups.mockResolvedValue({
      items: [
        {
          group_id: 32,
          group_name: 'Claude Dist',
          platform: 'anthropic',
          floor_rate_multiplier: 1.0,
          max_rate_multiplier: 0,
          rate_multiplier: 1.25,
          enabled: true,
          configured: true,
          display_name: 'Claude VIP',
          description: '',
          ccs_preferred_model: 'claude-sonnet-5-5',
          sort_order: 1,
        },
      ],
      max_markup_ratio: 0,
    })
    apiMock.listGroupModels.mockResolvedValue({
      models: ['claude-sonnet-5-5', 'claude-opus-5-5'],
    })
    apiMock.updateGroup.mockResolvedValue({
      group_id: 32,
      group_name: 'Claude Dist',
      platform: 'anthropic',
      floor_rate_multiplier: 1.0,
      max_rate_multiplier: 0,
      rate_multiplier: 1.25,
      enabled: true,
      configured: true,
      display_name: 'Claude VIP',
      description: '',
      ccs_preferred_model: 'claude-opus-5-5',
      sort_order: 1,
    })

    const wrapper = mountView()
    await flushPromises()
    await clickTab(wrapper, 'subsiteAdmin.tabs.pricing')

    // Badge renders existing preset model in table
    expect(wrapper.get('[data-testid="group-ccs-preferred-model-badge-32"]').text()).toContain(
      'subsiteAdmin.pricing.ccsPreferredModelBadge',
    )

    // Open edit modal, click quick-pick candidate claude-opus-5-5, save
    await wrapper.get('[data-testid="edit-group-32"]').trigger('click')
    await flushPromises()
    const input = wrapper.get('[data-testid="edit-group-ccs-preferred-model-input"]')
    expect((input.element as HTMLInputElement).value).toBe('claude-sonnet-5-5')
    await wrapper.get('[data-testid="pick-ccs-preferred-model-claude-opus-5-5"]').trigger('click')
    await flushPromises()
    await wrapper.get('#subsite-group-form').trigger('submit')
    await flushPromises()

    expect(apiMock.updateGroup).toHaveBeenCalledWith(
      32,
      expect.objectContaining({
        ccs_preferred_model: 'claude-opus-5-5',
      }),
    )

    wrapper.unmount()
  })

  it('jumps from Users tab username to Usage tab filtered by user_id and balance to Finance/Orders filtered by search without leaking main-site routes', async () => {
    apiMock.listUsers.mockResolvedValue({
      items: [
        {
          id: 910555,
          email: 'jump-user@example.test',
          username: 'jump_alice',
          status: 'active',
          balance: 42.5,
          total_spent: 10,
          created_at: '2026-10-01T00:00:00Z',
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    apiMock.listUsage.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20, pages: 0 })
    apiMock.getUsageStats.mockResolvedValue({
      total_requests: 0,
      total_input_tokens: 0,
      total_output_tokens: 0,
      total_cache_tokens: 0,
      total_tokens: 0,
      total_cost: 0,
      total_actual_cost: 0,
      average_duration_ms: 0,
    })
    apiMock.getUsageTrend.mockResolvedValue({ trend: [] })
    apiMock.getUsageModels.mockResolvedValue({ models: [] })
    apiMock.listOrders.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20, pages: 0 })

    const wrapper = mountView()
    await flushPromises()

    await clickTab(wrapper, 'subsiteAdmin.tabs.users')
    expect(wrapper.get('[data-testid="subsite-panel-users"]').isVisible()).toBe(true)

    // Desktop click username -> switches to Usage tab with user_id=910555
    await wrapper.get('[data-testid="subsite-user-usage-link-910555"]').trigger('click')
    await vi.waitFor(
      async () => {
        await flushPromises()
        expect(apiMock.listUsage).toHaveBeenLastCalledWith(
          expect.objectContaining({
            user_id: 910555,
          }),
        )
      },
      { timeout: 5000 },
    )

    expect(wrapper.find('[data-testid="subsite-panel-usage"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="subsite-panel-usage"]').isVisible()).toBe(true)

    // Back to Users tab, click mobile balance -> switches to Finance/Orders filtered by email
    await clickTab(wrapper, 'subsiteAdmin.tabs.users')
    await wrapper.get('[data-testid="mobile-subsite-user-orders-link-910555"]').trigger('click')
    await vi.waitFor(
      async () => {
        await flushPromises()
        expect(apiMock.listOrders).toHaveBeenLastCalledWith(
          expect.objectContaining({
            search: 'jump-user@example.test',
          }),
        )
      },
      { timeout: 5000 },
    )

    expect(wrapper.get('[data-testid="subsite-panel-finance"]').isVisible()).toBe(true)
    expect(wrapper.find('[data-testid="subsite-panel-orders"]').exists()).toBe(true)

    // Ensure router stayed on local subsite route (no main-site /admin/* navigation)
    expect(wrapper.vm.$route.path).not.toContain('/admin/')
    wrapper.unmount()
  })

  it('keeps heavy tabs unmounted on initial overview load while rendering overview charts linked to selectedPeriod', async () => {
    const wrapper = mountView()
    await flushPromises()

    // Heavy panels must NOT mount on initial overview render (#1047)
    expect(wrapper.find('[data-testid="subsite-panel-usage"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="subsite-panel-finance"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="subsite-panel-security"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="subsite-panel-self-operated"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="subsite-panel-affiliate"]').exists()).toBe(false)

    // Overview charts async component loads and links to selectedPeriod (#1043)
    await vi.waitFor(
      async () => {
        await flushPromises()
        expect(wrapper.find('[data-testid="subsite-overview-charts"]').exists()).toBe(true)
      },
      { timeout: 5000 },
    )
    expect(apiMock.getUsageTrend).toHaveBeenCalledWith(
      expect.objectContaining({
        granularity: 'day',
      }),
    )
    expect(apiMock.getUsageModels).toHaveBeenCalled()

    await wrapper.get('[data-testid="period-today"]').trigger('click')
    await flushPromises()
    expect(apiMock.getUsageTrend).toHaveBeenLastCalledWith(
      expect.objectContaining({
        granularity: 'hour',
      }),
    )

    wrapper.unmount()
  })

  it('supports hide-disabled toggle with persistence and exposes Add User button in users tab (#1171)', async () => {
    apiMock.listUsers.mockResolvedValue({
      items: [],
      total: 0,
      page: 1,
      page_size: 20,
      pages: 0,
    })

    const wrapper = mountView()
    await flushPromises()
    await clickTab(wrapper, 'subsiteAdmin.tabs.users')

    expect(wrapper.find('[data-testid="open-create-user-btn"]').exists()).toBe(true)
    expect(apiMock.listUsers).toHaveBeenLastCalledWith(
      expect.not.objectContaining({ exclude_disabled: true }),
    )

    const toggle = wrapper.get('[data-testid="users-hide-disabled-toggle"]')
    const switchBtn = toggle.find('button[role="switch"], input[type="checkbox"]')
    expect(switchBtn.exists()).toBe(true)
    await switchBtn.trigger('click')
    await flushPromises()

    expect(apiMock.listUsers).toHaveBeenLastCalledWith(
      expect.objectContaining({ exclude_disabled: true }),
    )
    expect(localStorage.getItem('subsite-admin-users-hide-disabled')).toBe('true')
    wrapper.unmount()
  })

  it('supports hide-unrecharged toggle with persistence (#1406)', async () => {
    apiMock.listUsers.mockResolvedValue({
      items: [],
      total: 0,
      page: 1,
      page_size: 20,
      pages: 0,
    })

    const wrapper = mountView()
    await flushPromises()
    await clickTab(wrapper, 'subsiteAdmin.tabs.users')

    expect(apiMock.listUsers).toHaveBeenLastCalledWith(
      expect.not.objectContaining({ exclude_unrecharged: true }),
    )

    const toggle = wrapper.get('[data-testid="users-hide-unrecharged-toggle"]')
    const switchBtn = toggle.find('button[role="switch"], input[type="checkbox"]')
    expect(switchBtn.exists()).toBe(true)

    await switchBtn.trigger('click')
    await flushPromises()
    expect(apiMock.listUsers).toHaveBeenLastCalledWith(
      expect.objectContaining({ exclude_unrecharged: true }),
    )
    expect(localStorage.getItem('subsite-admin-users-hide-unrecharged')).toBe('true')

    await switchBtn.trigger('click')
    await flushPromises()
    expect(apiMock.listUsers).toHaveBeenLastCalledWith(
      expect.not.objectContaining({ exclude_unrecharged: true }),
    )
    expect(localStorage.getItem('subsite-admin-users-hide-unrecharged')).toBe('false')
    wrapper.unmount()
  })

  it('supports desktop header sort and mobile sort controls with page reset and filter preservation (#1203)', async () => {
    apiMock.listUsers.mockResolvedValue({
      items: [
        {
          id: 901,
          email: 'refunded@sub.test',
          username: 'Refunded',
          status: 'active',
          balance: 60,
          total_spent: 25,
          total_recharged: 60,
          refunded_amount: 40,
          funding_breakdown: {
            owner_transfer_in: 0,
            owner_redeem_in: 0,
            owner_clawback_out: 0,
            owner_net_funded: 0,
            user_recharged: 60,
            refunded_amount: 40,
            total_funded: 60,
          },
          allowed_groups: null,
          created_at: '2026-12-10T00:00:00Z',
        },
      ],
      total: 40,
      page: 1,
      page_size: 20,
      pages: 2,
    })

    const wrapper = mountView()
    await flushPromises()
    await clickTab(wrapper, 'subsiteAdmin.tabs.users')

    expect(apiMock.listUsers).toHaveBeenLastCalledWith(
      expect.objectContaining({
        page: 1,
        sort_by: 'created_at',
        sort_order: 'desc',
      }),
    )

    // Set status filter first and verify sort changes preserve active filters and reset page to 1
    const statusSelect = wrapper.findComponent('[data-testid="users-status-filter"]')
    expect(statusSelect.exists()).toBe(true)
    statusSelect.vm.$emit('update:modelValue', 'active')
    await flushPromises()
    expect(apiMock.listUsers).toHaveBeenLastCalledWith(
      expect.objectContaining({
        page: 1,
        status: 'active',
        sort_by: 'created_at',
        sort_order: 'desc',
      }),
    )

    // Toggle mobile sort direction -> switches to asc, resets page to 1, preserves status filter
    const sortOrderBtn = wrapper.get('[data-testid="mobile-users-sort-order-btn"]')
    await sortOrderBtn.trigger('click')
    await flushPromises()
    expect(apiMock.listUsers).toHaveBeenLastCalledWith(
      expect.objectContaining({
        page: 1,
        status: 'active',
        sort_by: 'created_at',
        sort_order: 'asc',
      }),
    )

    // Switch mobile sort field to total_recharged via Select.vue
    const sortSelect = wrapper.findComponent('[data-testid="mobile-users-sort-select"]')
    expect(sortSelect.exists()).toBe(true)
    sortSelect.vm.$emit('update:modelValue', 'total_recharged')
    await flushPromises()
    expect(apiMock.listUsers).toHaveBeenLastCalledWith(
      expect.objectContaining({
        page: 1,
        status: 'active',
        sort_by: 'total_recharged',
        sort_order: 'asc',
      }),
    )

    // Desktop DataTable sort emission for funding_breakdown maps to total_funded
    const usersPanel = wrapper.get('[data-testid="subsite-panel-users"]')
    const dt = usersPanel.findComponent(DataTable)
    expect(dt.exists()).toBe(true)
    dt.vm.$emit('sort', 'funding_breakdown', 'desc')
    await flushPromises()
    expect(apiMock.listUsers).toHaveBeenLastCalledWith(
      expect.objectContaining({
        page: 1,
        status: 'active',
        sort_by: 'total_funded',
        sort_order: 'desc',
      }),
    )

    wrapper.unmount()
  })

  it('ignores out-of-order loadUsers responses when sorting rapidly (#1203)', async () => {
    let resolveSlow!: (val: unknown) => void
    let resolveFast!: (val: unknown) => void
    const slowPromise = new Promise((r) => { resolveSlow = r })
    const fastPromise = new Promise((r) => { resolveFast = r })

    apiMock.listUsers
      .mockResolvedValueOnce({ items: [], total: 0, page: 1, page_size: 20, pages: 1 })
      .mockReturnValueOnce(slowPromise)
      .mockReturnValueOnce(fastPromise)

    const wrapper = mountView()
    await flushPromises()
    await clickTab(wrapper, 'subsiteAdmin.tabs.users')

    const usersPanel = wrapper.get('[data-testid="subsite-panel-users"]')
    const dt = usersPanel.findComponent(DataTable)

    // Trigger slow sort first, then fast sort second
    dt.vm.$emit('sort', 'balance', 'asc')
    dt.vm.$emit('sort', 'balance', 'desc')

    // Fast (newer) response resolves first
    resolveFast({
      items: [
        {
          id: 902,
          email: 'newest@sub.test',
          username: 'Newest',
          status: 'active',
          balance: 200,
          total_spent: 0,
          total_recharged: 200,
          allowed_groups: null,
          created_at: '2026-12-10T00:00:00Z',
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    await flushPromises()
    expect(wrapper.text()).toContain('newest@sub.test')

    // Slow (stale) response resolves later and must be discarded
    resolveSlow({
      items: [
        {
          id: 901,
          email: 'stale@sub.test',
          username: 'Stale',
          status: 'active',
          balance: 10,
          total_spent: 0,
          total_recharged: 10,
          allowed_groups: null,
          created_at: '2026-12-10T00:00:00Z',
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    await flushPromises()
    expect(wrapper.text()).toContain('newest@sub.test')
    expect(wrapper.text()).not.toContain('stale@sub.test')

    wrapper.unmount()
  })

  it('refreshes overview when switching back to overview after self-operated panel emits updated (#1258)', async () => {
    apiMock.listSelfOperatedGroups.mockResolvedValue({
      items: [
        {
          id: 8801,
          name: 'Self Ops',
          platform: 'anthropic',
          rate_multiplier: 1,
          is_exclusive: false,
          status: 'active',
          self_operated_funding_mode: 'bonus_only',
          account_count: 0,
          active_account_count: 0,
          created_at: '2026-12-10T00:00:00Z',
          updated_at: '2026-12-10T00:00:00Z',
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })

    const wrapper = mountView()
    await flushPromises()
    const overviewCallsBefore = apiMock.getOverview.mock.calls.length

    await clickTab(wrapper, 'subsiteAdmin.tabs.selfOperated')
    const panel = wrapper.findComponent({ name: 'SubsiteSelfOperatedPanel' })
    expect(panel.exists()).toBe(true)

    // Mutation on selfOperated tab marks overview dirty without spamming getOverview immediately
    panel.vm.$emit('updated')
    await flushPromises()
    expect(apiMock.getOverview).toHaveBeenCalledTimes(overviewCallsBefore)

    // Switching back to overview triggers a fresh getOverview
    await clickTab(wrapper, 'subsiteAdmin.tabs.overview')
    await flushPromises()
    expect(apiMock.getOverview).toHaveBeenCalledTimes(overviewCallsBefore + 1)

    // Switching away and back again without new mutations does not re-fetch unnecessarily
    await clickTab(wrapper, 'subsiteAdmin.tabs.selfOperated')
    await clickTab(wrapper, 'subsiteAdmin.tabs.overview')
    await flushPromises()
    expect(apiMock.getOverview).toHaveBeenCalledTimes(overviewCallsBefore + 1)

    wrapper.unmount()
  })

  it('preserves user-edited managingUserNote when slow openManageUserModal getUser resolves later (#1274)', async () => {
    const initialUser = {
      id: 910001,
      email: 'vip@sub.test',
      username: 'VIP',
      status: 'active',
      balance: 50,
      total_spent: 0,
      total_recharged: 50,
      allowed_groups: null,
      note: 'Original note',
      created_at: '2026-12-10T00:00:00Z',
    }
    let resolveSlowDetail!: (val: unknown) => void
    apiMock.listUsers.mockResolvedValueOnce({
      items: [initialUser],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    apiMock.listGroups.mockResolvedValue({ items: [], total: 0 })
    apiMock.getUser.mockImplementationOnce(
      () => new Promise((resolve) => { resolveSlowDetail = resolve }),
    )
    apiMock.listUserApiKeys.mockResolvedValueOnce([])

    const wrapper = mountView()
    await flushPromises()
    await clickTab(wrapper, 'subsiteAdmin.tabs.users')

    await wrapper.get('[data-testid="manage-user-910001"]').trigger('click')
    await flushPromises()

    const noteInput = wrapper.get('[data-testid="manage-user-note-input"]')
    expect((noteInput.element as HTMLTextAreaElement).value).toBe('Original note')

    // Owner starts editing the note BEFORE slow getUser() resolves
    await noteInput.setValue('Freshly edited by owner')
    await noteInput.trigger('input')

    resolveSlowDetail({ ...initialUser, note: 'Stale server note' })
    await flushPromises()

    expect((wrapper.get('[data-testid="manage-user-note-input"]').element as HTMLTextAreaElement).value).toBe(
      'Freshly edited by owner',
    )

    wrapper.unmount()
  })

  it('honors ?tab=finance&subtab=ledger and ?tab=finance&subtab=withdrawals deep links and renders ledger source_type badge', async () => {
    apiMock.listCommissionLedger.mockResolvedValue({
      items: [
        {
          id: 901,
          subsite_id: 101,
          source_type: 'main_site_invite_rebate',
          source_ref_id: 'aff:order-901',
          user_id: 900101,
          user_email: 'invitee@example.test',
          group_id: 0,
          group_name: '',
          billed_amount: 10,
          platform_cost: 0,
          spread_amount: 2,
          status: 'thawed',
          thaw_at: '2026-12-10T00:00:00Z',
          created_at: '2026-12-08T00:00:00Z',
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
        { path: '/subsite-admin', component: { template: '<div />' } },
      ],
    })
    await router.push('/subsite-admin?tab=finance&subtab=ledger')
    await router.isReady()

    const wrapper = mount(SubsiteAdminView, {
      global: {
        plugins: [router],
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          PageToolbar: { template: '<div><slot name="left" /><slot name="right" /></div>' },
          UserPageHeader: { template: '<header><slot name="badge" /><slot name="actions" /></header>' },
          BaseDialog: { template: '<div v-if="show"><slot /><slot name="footer" /></div>', props: ['show'] },
          ConfirmDialog: { template: '<div />' },
          SubsiteWithdrawalsPanel: {
            template: '<div data-testid="stub-subsite-withdrawals-panel" />',
            methods: { ensureLoaded: () => Promise.resolve(), refresh: () => Promise.resolve() },
          },
          Select: {
            props: ['modelValue', 'options'],
            emits: ['update:modelValue'],
            template: '<select :value="modelValue" @change="$emit(\'update:modelValue\', ($event.target).value)"><option v-for="o in options" :key="o.value" :value="o.value">{{ o.label }}</option></select>',
          },
        },
      },
    })
    await flushPromises()

    expect(apiMock.listCommissionLedger).toHaveBeenCalled()
    expect(wrapper.text()).toContain('subsiteAdmin.finance.ledgerSourceTypes.main_site_invite_rebate')

    // Reactive route query change to withdrawals subtab mounts SubsiteWithdrawalsPanel
    await router.push('/subsite-admin?tab=finance&subtab=withdrawals')
    await flushPromises()
    await vi.waitFor(async () => {
      await flushPromises()
      expect(wrapper.find('[data-testid="stub-subsite-withdrawals-panel"]').exists()).toBe(true)
    })

    wrapper.unmount()
  })

  it('keeps the top tab strip free of negative-margin overflow and desktop scrollbars', async () => {
    const wrapper = mountView()
    await flushPromises()

    const scrollWrap = wrapper.find('.overflow-x-auto.overflow-y-hidden.scrollbar-hide')
    expect(scrollWrap.exists()).toBe(true)
    const tabsRoot = scrollWrap.find('[role="tablist"]').element.parentElement
    expect(tabsRoot?.classList.contains('-mx-1')).toBe(false)

    wrapper.unmount()
  })

  it('mounts non-overview tabs lazily on first visit and debounces ownerPricingSearch by 150ms', async () => {
    apiMock.listGroups.mockResolvedValue({
      items: [
        {
          group_id: 10,
          group_name: 'Claude Pro',
          display_name: 'Claude Pro',
          platform: 'anthropic',
          enabled: true,
          floor_rate_multiplier: 1.0,
          rate_multiplier: 1.5,
          sort_order: 1,
        },
        {
          group_id: 12,
          group_name: 'Gemini Ultra',
          display_name: 'Gemini Ultra',
          platform: 'gemini',
          enabled: true,
          floor_rate_multiplier: 1.0,
          rate_multiplier: 1.2,
          sort_order: 2,
        },
      ],
    })
    const wrapper = mountView()
    await flushPromises()

    // On initial Overview load, heavy sibling tabs remain unmounted until first visit.
    expect(wrapper.find('[data-testid="subsite-panel-overview"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="subsite-panel-domains"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="subsite-panel-brand"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="subsite-panel-pricing"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="subsite-panel-users"]').exists()).toBe(false)

    await clickTab(wrapper, 'subsiteAdmin.tabs.pricing')
    expect(wrapper.find('[data-testid="subsite-panel-pricing"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="edit-group-10"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="edit-group-12"]').exists()).toBe(true)

    vi.useFakeTimers()
    try {
      const searchInput = wrapper.get('[data-testid="owner-pricing-search"]')
      await searchInput.setValue('Gemini')
      // Input value echoes immediately while filteredGroups waits 150ms.
      expect((searchInput.element as HTMLInputElement).value).toBe('Gemini')
      expect(wrapper.find('[data-testid="edit-group-10"]').exists()).toBe(true)

      vi.advanceTimersByTime(150)
      await nextTick()
      expect(wrapper.find('[data-testid="edit-group-12"]').exists()).toBe(true)
      expect(wrapper.find('[data-testid="edit-group-10"]').exists()).toBe(false)

      // Clearing search restores the full list immediately.
      await searchInput.setValue('')
      await nextTick()
      expect(wrapper.find('[data-testid="edit-group-10"]').exists()).toBe(true)
      expect(wrapper.find('[data-testid="edit-group-12"]').exists()).toBe(true)
    } finally {
      vi.useRealTimers()
    }

    wrapper.unmount()
  })

  it('toggles show_rate_change_hints from pricing tab and rolls back on failure', async () => {
    apiMock.getOverview.mockResolvedValueOnce({
      ...sampleOverview,
      subsite: {
        ...sampleOverview.subsite,
        show_rate_change_hints: true,
      },
    })
    apiMock.listGroups.mockResolvedValueOnce({ items: [] })
    apiMock.updateBrand
      .mockResolvedValueOnce({
        site_name: sampleOverview.subsite.site_name,
        logo_url: '',
        contact_url: '',
        footer_text: '',
        show_rate_change_hints: false,
      })
      .mockRejectedValueOnce(new Error('network fail'))

    const wrapper = mountView()
    await flushPromises()
    await clickTab(wrapper, 'subsiteAdmin.tabs.pricing')

    const toggleWrap = wrapper.find('[data-testid="subsite-pricing-rate-change-hints-toggle"]')
    expect(toggleWrap.exists()).toBe(true)

    const switchBtn = wrapper.get('[data-testid="subsite-pricing-rate-change-hints-switch"]')
    expect(switchBtn.attributes('aria-checked')).toBe('true')

    // Turn off -> calls updateBrand({ show_rate_change_hints: false }) and persists false.
    await switchBtn.trigger('click')
    await flushPromises()
    expect(apiMock.updateBrand).toHaveBeenCalledWith({ show_rate_change_hints: false })
    expect(switchBtn.attributes('aria-checked')).toBe('false')
    expect(showSuccessMock).toHaveBeenCalledWith('subsiteAdmin.pricing.rateChangeHints.savedOff')

    // Turn back on fails -> rolls back to false and shows error.
    await switchBtn.trigger('click')
    await flushPromises()
    expect(apiMock.updateBrand).toHaveBeenLastCalledWith({ show_rate_change_hints: true })
    expect(switchBtn.attributes('aria-checked')).toBe('false')
    expect(showErrorMock).toHaveBeenCalled()

    wrapper.unmount()
  })

  it('supports Items 2, 6, 7: restores subsite-disabled keys, locks platform-disabled keys, shows last_active_at, and soft-deletes eligible test users (single & batch)', async () => {
    apiMock.listUsers.mockResolvedValue({
      items: [
        {
          id: 910001,
          email: 'active-paid@example.test',
          username: 'PaidUser',
          status: 'active',
          balance: 25,
          total_spent: 10,
          total_recharged: 35,
          allowed_groups: null,
          last_login_at: new Date(Date.now() - 10 * 86_400_000).toISOString(),
          last_active_at: new Date(Date.now() - 5 * 60_000).toISOString(),
          can_soft_delete: false,
          soft_delete_block_reasons: ['non_zero_balance', 'has_usage_logs'],
          created_at: '2026-10-01T00:00:00Z',
        },
        {
          id: 910004,
          email: 'zombie-test@example.test',
          username: 'ZombieUser',
          status: 'active',
          balance: 0,
          bonus_balance: 0,
          total_spent: 0,
          total_recharged: 0,
          total_requests: 0,
          allowed_groups: null,
          last_login_at: null,
          last_active_at: null,
          can_soft_delete: true,
          created_at: '2026-10-05T00:00:00Z',
        },
      ],
      total: 2,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    apiMock.listUserApiKeys.mockResolvedValue([
      {
        id: 411,
        name: 'Restorable Key',
        key_prefix: 'demo-key-',
        key_masked: 'demo-key-****1011',
        status: 'disabled',
        disable_reason: 'Suspected leak',
        can_restore: true,
        created_at: '2026-10-02T00:00:00Z',
      },
      {
        id: 412,
        name: 'Platform Locked Key',
        key_prefix: 'demo-key-',
        key_masked: 'demo-key-****1012',
        status: 'disabled',
        disable_reason: 'Risk control lock',
        can_restore: false,
        restore_blocked_reason: 'platform_locked',
        created_at: '2026-10-03T00:00:00Z',
      },
    ])
    apiMock.restoreUserApiKey.mockResolvedValue({ id: 411, status: 'active' })
    apiMock.softDeleteUser.mockResolvedValue({ id: 910004, deleted: true })

    const wrapper = mountView()
    await flushPromises()
    await clickTab(wrapper, 'subsiteAdmin.tabs.users')

    // Item 6: last_active_at shows fresher API activity over stale last_login_at, neverActive for null,
    // and both last_active_at and last_login_at are selectable in mobile & desktop sort
    expect(wrapper.get('[data-testid="subsite-user-last-active-910001"]').text()).toContain('subsiteAdmin.users.relativeTime')
    expect(wrapper.get('[data-testid="subsite-user-last-active-910004"]').text()).toContain('subsiteAdmin.users.neverActive')
    const mobileSortSelect = wrapper.findComponent('[data-testid="mobile-users-sort-select"]')
    expect(mobileSortSelect.exists()).toBe(true)
    expect(
      (mobileSortSelect.props('options') as Array<{ value: string }>).some((opt) => opt.value === 'last_active_at'),
    ).toBe(true)
    expect(
      (mobileSortSelect.props('options') as Array<{ value: string }>).some((opt) => opt.value === 'last_login_at'),
    ).toBe(true)
    mobileSortSelect.vm.$emit('update:modelValue', 'last_active_at')
    await flushPromises()
    expect(apiMock.listUsers).toHaveBeenLastCalledWith(
      expect.objectContaining({ sort_by: 'last_active_at', page: 1 }),
    )
    const usersTable = wrapper.get('[data-testid="subsite-panel-users"]').findComponent(DataTable)
    usersTable.vm.$emit('sort', 'last_active_at', 'asc')
    await flushPromises()
    expect(apiMock.listUsers).toHaveBeenLastCalledWith(
      expect.objectContaining({ sort_by: 'last_active_at', sort_order: 'asc', page: 1 }),
    )

    // Item 7 (batch): selecting mixed paid + zombie users shows batch delete count=1 and only deletes eligible zombie
    usersTable.vm.$emit('update:selected-keys', [910001, 910004])
    await flushPromises()
    const batchDeleteBtn = wrapper.get('[data-testid="users-batch-soft-delete"]')
    expect(batchDeleteBtn.attributes('disabled')).toBeUndefined()
    await batchDeleteBtn.trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="soft-delete-batch-item-910004"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="soft-delete-batch-item-910001"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="soft-delete-batch-skipped-note"]').exists()).toBe(true)
    await wrapper.get('[data-testid="confirm-soft-delete-user-btn"]').trigger('click')
    await flushPromises()
    expect(apiMock.softDeleteUser).toHaveBeenCalledTimes(1)
    expect(apiMock.softDeleteUser).toHaveBeenCalledWith(910004)

    // Item 7 (single): ineligible user delete button is disabled; eligible user opens checklist dialog and deletes
    apiMock.softDeleteUser.mockClear()
    expect(wrapper.get('[data-testid="soft-delete-user-910001"]').attributes('disabled')).toBeDefined()
    expect(wrapper.get('[data-testid="soft-delete-user-910004"]').attributes('disabled')).toBeUndefined()
    await wrapper.get('[data-testid="soft-delete-user-910004"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="confirm-soft-delete-user-btn"]').trigger('click')
    await flushPromises()
    expect(apiMock.softDeleteUser).toHaveBeenCalledWith(910004)

    // Item 2: Manage user keys shows disable_reason, locks platform-locked restore, restores subsite-disabled key
    await wrapper.get('[data-testid="manage-user-910001"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="user-key-disable-reason-411"]').text()).toContain('Suspected leak')
    expect(wrapper.get('[data-testid="user-key-locked-badge-412"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="restore-user-key-412"]').attributes('disabled')).toBeDefined()
    expect(wrapper.get('[data-testid="restore-user-key-411"]').attributes('disabled')).toBeUndefined()

    await wrapper.get('[data-testid="restore-user-key-411"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="confirm-yes"]').trigger('click')
    await flushPromises()
    expect(apiMock.restoreUserApiKey).toHaveBeenCalledWith(910001, 411)
    expect(showSuccessMock).toHaveBeenCalledWith('subsiteAdmin.users.restoreKeySuccess')

    // CodeRabbit #19: Batch disable updates can_restore=true consistently and avoids stale platform_locked badge
    apiMock.listUserApiKeys.mockResolvedValueOnce([
      {
        id: 411,
        name: 'Restorable Key',
        key_prefix: 'demo-key-',
        key_masked: 'demo-key-****1011',
        status: 'disabled',
        disable_reason: '',
        can_restore: true,
        created_at: '2026-10-02T00:00:00Z',
      },
      {
        id: 412,
        name: 'Platform Locked Key',
        key_prefix: 'demo-key-',
        key_masked: 'demo-key-****1012',
        status: 'disabled',
        disable_reason: 'Risk control lock',
        can_restore: false,
        restore_blocked_reason: 'platform_locked',
        created_at: '2026-10-03T00:00:00Z',
      },
    ])
    const userKeysTable = wrapper
      .findAllComponents(DataTable)
      .find((table) => table.find('[data-testid="copy-user-key-name-411"]').exists())
    expect(userKeysTable).toBeDefined()
    userKeysTable!.vm.$emit('update:selectedKeys', [411])
    await flushPromises()
    await wrapper.get('[data-testid="user-keys-batch-disable"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="confirm-yes"]').trigger('click')
    await flushPromises()
    expect(apiMock.disableUserApiKey).toHaveBeenCalledWith(910001, 411)
    expect(wrapper.find('[data-testid="user-key-locked-badge-411"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="restore-user-key-411"]').attributes('disabled')).toBeUndefined()

    wrapper.unmount()
  })
})
