import { defineComponent } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { Account, Group } from '@/types'

const {
  adminCreateMock,
  adminUpdateMock,
  adminListMock,
  adminRevealMock,
  adminSyncMock,
  adminSyncPreviewMock,
  adminProbeMock,
  adminMixedRiskMock,
  adminTlsListMock,
  adminWebSearchMock,
  adminGetSettingsMock,
  adminGrokEligibilityGetMock,
  adminGrokEligibilityUpdateMock,
  adminAntigravityDefaultMock,
} = vi.hoisted(() => ({
  adminCreateMock: vi.fn(),
  adminUpdateMock: vi.fn(),
  adminListMock: vi.fn(),
  adminRevealMock: vi.fn(),
  adminSyncMock: vi.fn(),
  adminSyncPreviewMock: vi.fn(),
  adminProbeMock: vi.fn(),
  adminMixedRiskMock: vi.fn(),
  adminTlsListMock: vi.fn(),
  adminWebSearchMock: vi.fn(),
  adminGetSettingsMock: vi.fn(),
  adminGrokEligibilityGetMock: vi.fn(),
  adminGrokEligibilityUpdateMock: vi.fn(),
  adminAntigravityDefaultMock: vi.fn(),
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError: vi.fn(),
    showSuccess: vi.fn(),
    showWarning: vi.fn(),
  }),
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({
    isSimpleMode: false,
  }),
}))

vi.mock('@/stores', () => ({
  useAuthStore: () => ({
    isSimpleMode: false,
  }),
  useAppStore: () => ({
    showError: vi.fn(),
    showSuccess: vi.fn(),
    showWarning: vi.fn(),
  }),
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      create: adminCreateMock,
      update: adminUpdateMock,
      list: adminListMock,
      revealAPIKey: adminRevealMock,
      syncUpstreamModels: adminSyncMock,
      syncUpstreamModelsPreview: adminSyncPreviewMock,
      probeUpstreamBilling: adminProbeMock,
      checkMixedChannelRisk: adminMixedRiskMock,
      getGrokMediaEligibility: adminGrokEligibilityGetMock,
      updateGrokMediaEligibility: adminGrokEligibilityUpdateMock,
    },
    settings: {
      getWebSearchEmulationConfig: adminWebSearchMock,
      getSettings: adminGetSettingsMock,
    },
    tlsFingerprintProfiles: {
      list: adminTlsListMock,
    },
    geminiOAuth: {
      getCapabilities: vi.fn(() => {
        throw new Error('FORBIDDEN_ADMIN_API_CALL: geminiOAuth.getCapabilities')
      }),
    },
  },
}))

vi.mock('@/api/admin/accounts', () => ({
  getAntigravityDefaultModelMapping: adminAntigravityDefaultMock,
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({ t: (key: string) => key, locale: { value: 'en' } }),
  }
})

import {
  buildAccountTableColumns,
  clearAccountAdminGlobalCache,
  DEFAULT_SUBSITE_FORM_CAPABILITIES,
  DEFAULT_SUBSITE_TABLE_CAPABILITIES,
  getCachedQuotaNotifyGlobalEnabled,
  getCachedWebSearchEmulationEnabled,
  resolveAccountFormCapabilities,
  resolveAccountTableCapabilities,
  type AccountFormAdapter,
} from '../accountAdapter'
import GroupSelector from '@/components/common/GroupSelector.vue'
import CreateAccountModal from '@/components/account/CreateAccountModal.vue'
import EditAccountModal from '@/components/account/EditAccountModal.vue'
import AccountTableSection from '../AccountTableSection.vue'
import AccountTableFilters from '../AccountTableFilters.vue'
import AccountBulkActionsBar from '../AccountBulkActionsBar.vue'
import AccountActionMenu from '../AccountActionMenu.vue'
import AccountDetailSlideover from '../AccountDetailSlideover.vue'
import {
  normalizeSubsiteGroupToGroup,
  sanitizeSubsiteAccountExtra,
  SUBSITE_ADMIN_ONLY_EXTRA_KEYS,
} from '@/components/user/subsite/subsiteAccountsAdapter'

const BaseDialogStub = defineComponent({
  name: 'BaseDialog',
  props: { show: { type: Boolean, default: false } },
  template: '<div v-if="show"><slot /><slot name="footer" /></div>',
})

const GroupSelectorCaptureStub = defineComponent({
  name: 'GroupSelector',
  props: {
    modelValue: { type: Array, default: () => [] },
    strictPlatformMatch: { type: Boolean, default: false },
    groups: { type: Array, default: () => [] },
    platform: { type: String, default: undefined },
  },
  template: '<div data-testid="group-selector-stub" :data-strict="String(strictPlatformMatch)" />',
})

const ModelWhitelistCaptureStub = defineComponent({
  name: 'ModelWhitelistSelector',
  props: {
    modelValue: { type: Array, default: () => [] },
    syncUpstreamModelsFn: { type: Function, default: undefined },
    syncUpstreamPreviewFn: { type: Function, default: undefined },
  },
  template: '<div data-testid="model-whitelist-stub" />',
})

function armForbiddenAdminMocks() {
  const forbid = (name: string) =>
    vi.fn(() => {
      throw new Error(`FORBIDDEN_ADMIN_API_CALL: ${name}`)
    })
  adminCreateMock.mockImplementation(forbid('accounts.create'))
  adminUpdateMock.mockImplementation(forbid('accounts.update'))
  adminListMock.mockImplementation(forbid('accounts.list'))
  adminRevealMock.mockImplementation(forbid('accounts.revealAPIKey'))
  adminSyncMock.mockImplementation(forbid('accounts.syncUpstreamModels'))
  adminSyncPreviewMock.mockImplementation(forbid('accounts.syncUpstreamModelsPreview'))
  adminProbeMock.mockImplementation(forbid('accounts.probeUpstreamBilling'))
  adminMixedRiskMock.mockImplementation(forbid('accounts.checkMixedChannelRisk'))
  adminTlsListMock.mockImplementation(forbid('tlsFingerprintProfiles.list'))
  adminWebSearchMock.mockImplementation(forbid('settings.getWebSearchEmulationConfig'))
  adminGetSettingsMock.mockImplementation(forbid('settings.getSettings'))
  adminGrokEligibilityGetMock.mockImplementation(forbid('accounts.getGrokMediaEligibility'))
  adminGrokEligibilityUpdateMock.mockImplementation(forbid('accounts.updateGrokMediaEligibility'))
  adminAntigravityDefaultMock.mockImplementation(forbid('getAntigravityDefaultModelMapping'))
}

function expectZeroAdminAPICalls() {
  expect(adminCreateMock).not.toHaveBeenCalled()
  expect(adminUpdateMock).not.toHaveBeenCalled()
  expect(adminListMock).not.toHaveBeenCalled()
  expect(adminRevealMock).not.toHaveBeenCalled()
  expect(adminSyncMock).not.toHaveBeenCalled()
  expect(adminSyncPreviewMock).not.toHaveBeenCalled()
  expect(adminProbeMock).not.toHaveBeenCalled()
  expect(adminMixedRiskMock).not.toHaveBeenCalled()
  expect(adminTlsListMock).not.toHaveBeenCalled()
  expect(adminWebSearchMock).not.toHaveBeenCalled()
  expect(adminGetSettingsMock).not.toHaveBeenCalled()
  expect(adminGrokEligibilityGetMock).not.toHaveBeenCalled()
  expect(adminGrokEligibilityUpdateMock).not.toHaveBeenCalled()
  expect(adminAntigravityDefaultMock).not.toHaveBeenCalled()
}

function makeSubsiteAccount(overrides: Partial<Account> = {}): Account {
  return {
    id: 101,
    name: 'Subsite OpenAI Relay',
    notes: 'tenant note',
    platform: 'openai',
    type: 'apikey',
    credentials: {
      base_url: 'https://relay-a.example.com/v1',
    },
    extra: {
      upstream_billing_probe: {
        status: 'ok',
        rate_multiplier: 0.8,
        rate_sync_rejected_reason: 'rate jumped > 2x',
        rate_sync_rejected_value: 2.5,
        balance: { remaining: 50, currency: 'USD' },
      },
    },
    proxy_id: null,
    concurrency: 5,
    current_concurrency: 1,
    priority: 10,
    rate_multiplier: 1,
    status: 'disabled' as unknown as Account['status'],
    schedulable: true,
    group_ids: [11],
    groups: [{ id: 11, name: 'Subsite OpenAI', platform: 'openai' } as Group],
    last_used_at: null,
    created_at: '2026-12-01T00:00:00Z',
    updated_at: '2026-12-01T00:00:00Z',
    expires_at: null,
    auto_pause_on_expired: false,
    ...overrides,
  } as Account
}

describe('accountAdapter capabilities, cache & subsite zero-adminAPI invariants', () => {
  beforeEach(() => {
    clearAccountAdminGlobalCache()
    vi.clearAllMocks()
  })

  it('resolves fail-closed subsite capabilities and hides admin-only table columns', () => {
    const formCaps = resolveAccountFormCapabilities({
      mode: 'subsite',
      capabilities: { ...DEFAULT_SUBSITE_FORM_CAPABILITIES },
    })
    expect(formCaps.allowInteractiveOAuth).toBe(false)
    expect(formCaps.allowProxy).toBe(true)
    expect(formCaps.allowRevealApiKey).toBe(false)
    expect(formCaps.strictGroupPlatformMatch).toBe(true)
    expect(formCaps.showOriginChangeSecretWarning).toBe(true)
    expect(formCaps.disabledStatusValue).toBe('disabled')

    const tableCaps = resolveAccountTableCapabilities(undefined, 'subsite')
    expect(tableCaps).toMatchObject(DEFAULT_SUBSITE_TABLE_CAPABILITIES)

    const subsiteCols = buildAccountTableColumns((k) => k, { mode: 'subsite' }).map((c) => c.key)
    expect(subsiteCols).not.toContain('usage')
    expect(subsiteCols).not.toContain('today_stats')
    expect(subsiteCols).toContain('proxy')
    expect(subsiteCols).not.toContain('scheduler_score')
    expect(subsiteCols).toContain('upstream_billing_rate')
    expect(subsiteCols).toContain('upstream_balance')

    const adminCols = buildAccountTableColumns((k) => k, { mode: 'admin' }).map((c) => c.key)
    expect(adminCols).toContain('usage')
    expect(adminCols).toContain('today_stats')
    expect(adminCols).toContain('proxy')
    expect(adminCols).toContain('scheduler_score')
  })

  it('deduplicates concurrent and repeat global feature fetches and clears cache cleanly', async () => {
    adminWebSearchMock.mockResolvedValue({ enabled: true, providers: [{ id: 1 }] })
    adminGetSettingsMock.mockResolvedValue({ account_quota_notify_enabled: true })

    const [ws1, ws2] = await Promise.all([
      getCachedWebSearchEmulationEnabled(),
      getCachedWebSearchEmulationEnabled(),
    ])
    expect(ws1).toBe(true)
    expect(ws2).toBe(true)
    expect(adminWebSearchMock).toHaveBeenCalledTimes(1)

    const ws3 = await getCachedWebSearchEmulationEnabled()
    expect(ws3).toBe(true)
    expect(adminWebSearchMock).toHaveBeenCalledTimes(1)

    const [qn1, qn2] = await Promise.all([
      getCachedQuotaNotifyGlobalEnabled(),
      getCachedQuotaNotifyGlobalEnabled(),
    ])
    expect(qn1).toBe(true)
    expect(qn2).toBe(true)
    expect(adminGetSettingsMock).toHaveBeenCalledTimes(1)

    clearAccountAdminGlobalCache()
    adminWebSearchMock.mockResolvedValue({ enabled: false, providers: [] })
    expect(await getCachedWebSearchEmulationEnabled()).toBe(false)
    expect(adminWebSearchMock).toHaveBeenCalledTimes(2)
  })

  it('enforces strictPlatformMatch in GroupSelector (excludes composite and cross-platform groups)', () => {
    const groups = [
      { id: 1, name: 'OpenAI Group', platform: 'openai' },
      { id: 2, name: 'Gemini Group', platform: 'gemini' },
      { id: 3, name: 'Composite Group', platform: 'composite' },
      { id: 4, name: 'Anthropic Group', platform: 'anthropic' },
    ] as Group[]

    const strictWrapper = mount(GroupSelector, {
      props: {
        modelValue: [1, 2, 3],
        groups,
        platform: 'openai',
        strictPlatformMatch: true,
      },
    })
    const strictItems = strictWrapper
      .findComponent({ name: 'SelectMenu' })
      .props('items') as { value: number }[]
    expect(strictItems.map((i) => i.value)).toEqual([1])

    const relaxedWrapper = mount(GroupSelector, {
      props: {
        modelValue: [],
        groups,
        platform: 'openai',
        strictPlatformMatch: false,
      },
    })
    // Default admin mode keeps openai + gemini + composite for OpenAI accounts
    const relaxedItems = relaxedWrapper
      .findComponent({ name: 'SelectMenu' })
      .props('items') as { value: number }[]
    expect(relaxedItems.map((i) => i.value)).toEqual([1, 2, 3])
  })

  it('mounts CreateAccountModal in subsite mode with ZERO adminAPI calls and emits created-and-test', async () => {
    armForbiddenAdminMocks()
    const createdAccount = makeSubsiteAccount({ id: 202, status: 'active' })
    const subsiteCreate = vi.fn().mockResolvedValue(createdAccount)
    const subsiteSync = vi.fn().mockResolvedValue({ models: ['gpt-5'] })
    const subsitePreview = vi.fn().mockResolvedValue({ models: ['gpt-5'] })
    const subsiteProbe = vi.fn().mockResolvedValue({})

    const adapter: AccountFormAdapter = {
      mode: 'subsite',
      capabilities: { ...DEFAULT_SUBSITE_FORM_CAPABILITIES },
      createAccount: subsiteCreate,
      updateAccount: vi.fn(),
      syncUpstreamModels: subsiteSync,
      syncUpstreamModelsPreview: subsitePreview,
      probeUpstreamBilling: subsiteProbe,
    }

    const wrapper = mount(CreateAccountModal, {
      props: {
        show: true,
        groups: [{ id: 11, name: 'Subsite OpenAI', platform: 'openai' }],
        adapter,
      },
      global: {
        stubs: {
          BaseDialog: BaseDialogStub,
          ConfirmDialog: true,
          Select: true,
          Icon: true,
          PlatformIcon: true,
          ProxySelector: defineComponent({ template: '<div data-testid="proxy-selector" />' }),
          GroupSelector: GroupSelectorCaptureStub,
          ModelWhitelistSelector: ModelWhitelistCaptureStub,
          QuotaLimitCard: true,
        },
      },
    })
    await flushPromises()

    // Select OpenAI platform
    const openaiBtn = wrapper.findAll('button').find((b) => b.text().includes('OpenAI'))
    expect(openaiBtn).toBeDefined()
    await openaiBtn!.trigger('click')
    await flushPromises()

    // OAuth cards hidden in subsite mode (allowInteractiveOAuth: false)
    expect(wrapper.text()).not.toContain('admin.accounts.oauthType')

    // Fill Step 0 name -> advance to Step 1 (Credentials)
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Subsite Channel')
    await wrapper.get('[data-testid="wizard-next"]').trigger('click')
    await flushPromises()

    // Fill Step 1 API key -> advance to Step 2 (Models & Groups)
    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-subsite-key')
    await wrapper.get('[data-testid="wizard-next"]').trigger('click')
    await flushPromises()

    // Strict group platform match + subsite sync callbacks forwarded
    expect(wrapper.get('[data-testid="group-selector-stub"]').attributes('data-strict')).toBe('true')
    const whitelistStub = wrapper.getComponent(ModelWhitelistCaptureStub)
    expect(whitelistStub.props('syncUpstreamModelsFn')).toBe(subsiteSync)
    expect(whitelistStub.props('syncUpstreamPreviewFn')).toBe(subsitePreview)

    // Advance to Step 4 (Confirm) and click Save & Test
    await wrapper.get('[data-testid="wizard-next"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="wizard-next"]').trigger('click')
    await flushPromises()

    const saveAndTestBtn = wrapper.get('[data-testid="create-account-save-and-test"]')
    await saveAndTestBtn.trigger('click')
    await flushPromises()

    expect(subsiteCreate).toHaveBeenCalledTimes(1)
    expect(subsiteCreate.mock.calls[0]?.[0]).toMatchObject({
      name: 'Subsite Channel',
      platform: 'openai',
      type: 'apikey',
    })
    expect(subsiteProbe).toHaveBeenCalledWith(202)
    expect(wrapper.emitted('created')).toBeUndefined()
    expect(wrapper.emitted('created-and-test')?.[0]).toEqual([createdAccount])
    expectZeroAdminAPICalls()
    wrapper.unmount()
  })

  it('mounts EditAccountModal in subsite mode with ZERO adminAPI calls, preserves disabled status, and warns on origin change', async () => {
    armForbiddenAdminMocks()
    const account = makeSubsiteAccount()
    const subsiteUpdate = vi.fn().mockResolvedValue(account)
    const subsiteSync = vi.fn().mockResolvedValue({ models: [] })

    const adapter: AccountFormAdapter = {
      mode: 'subsite',
      capabilities: { ...DEFAULT_SUBSITE_FORM_CAPABILITIES },
      createAccount: vi.fn(),
      updateAccount: subsiteUpdate,
      syncUpstreamModels: subsiteSync,
    }

    const wrapper = mount(EditAccountModal, {
      props: {
        show: true,
        account,
        groups: [{ id: 11, name: 'Subsite OpenAI', platform: 'openai' }],
        adapter,
      },
      global: {
        stubs: {
          BaseDialog: BaseDialogStub,
          ConfirmDialog: true,
          Select: true,
          Icon: true,
          PlatformIcon: true,
          ProxySelector: defineComponent({ template: '<div data-testid="proxy-selector" />' }),
          ApiKeyFieldActions: defineComponent({ template: '<div data-testid="reveal-actions" />' }),
          ModelWhitelistAutoSyncPanel: defineComponent({ template: '<div data-testid="auto-sync-panel" />' }),
          GroupSelector: GroupSelectorCaptureStub,
          ModelWhitelistSelector: ModelWhitelistCaptureStub,
          QuotaLimitCard: true,
          OllamaCloudUsageSettings: true,
        },
      },
    })
    await flushPromises()

    // Admin-only widgets absent; subsite static proxy selector is enabled
    expect(wrapper.find('[data-testid="proxy-selector"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="reveal-actions"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="auto-sync-panel"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="group-selector-stub"]').attributes('data-strict')).toBe('true')

    // Warning hidden before origin change
    expect(wrapper.find('[data-testid="edit-account-origin-change-warning"]').exists()).toBe(false)

    // Change base_url without entering new API key -> origin-change warning renders
    const baseUrlInput = wrapper
      .findAll('input[type="text"]')
      .find((input) => (input.element as HTMLInputElement).value === 'https://relay-a.example.com/v1')
    expect(baseUrlInput).toBeDefined()
    await baseUrlInput!.setValue('https://relay-b.example.com/v1')
    await flushPromises()
    expect(wrapper.find('[data-testid="edit-account-origin-change-warning"]').exists()).toBe(true)

    // Entering a new API key clears the warning
    await wrapper.get('input[type="password"]').setValue('test-key-must-not-leak')
    await flushPromises()
    expect(wrapper.find('[data-testid="edit-account-origin-change-warning"]').exists()).toBe(false)

    // Submitting preserves subsite 'disabled' status (does not fail validation or reset to active)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(subsiteUpdate).toHaveBeenCalledTimes(1)
    expect(subsiteUpdate.mock.calls[0]?.[0]).toBe(101)
    expect(subsiteUpdate.mock.calls[0]?.[1]).toMatchObject({
      status: 'disabled',
    })
    expectZeroAdminAPICalls()
    wrapper.unmount()
  })

  it('renders AccountTableSection, AccountDetailSlideover, AccountActionMenu, AccountBulkActionsBar, and AccountTableFilters in subsite mode with ZERO adminAPI calls', async () => {
    armForbiddenAdminMocks()
    const account = makeSubsiteAccount({ status: 'active' })
    const secondAccount = makeSubsiteAccount({
      id: 102,
      name: 'Relay B',
      credentials: { base_url: 'https://relay-b.example.com/v1' },
    })

    // 1. AccountTableSection (#942 upstream grouping + inline status toggle + anomaly override)
    const columns = buildAccountTableColumns((k) => k, { mode: 'subsite' })
    const tableWrapper = mount(AccountTableSection, {
      props: {
        accounts: [account, secondAccount],
        columns,
        mode: 'subsite',
        groupByUpstream: true,
        copyableNameId: true,
      },
      global: {
        stubs: {
          Icon: true,
          PlatformTypeBadge: true,
          AccountCapacityCell: true,
          AccountGroupsCell: true,
          AccountStatusIndicator: true,
          UpstreamBillingRateCell: true,
          UpstreamBalanceCell: true,
          UpstreamKindBadge: true,
          HelpTooltip: true,
        },
      },
    })
    expect(tableWrapper.findAll('[data-test="upstream-group-card"]')).toHaveLength(2)
    expect(tableWrapper.find('[data-testid="toggle-account-status-101"]').exists()).toBe(true)
    expect(tableWrapper.find('[data-testid="account-rate-override-101"]').exists()).toBe(true)
    await tableWrapper.get('[data-testid="account-rate-override-101"]').trigger('click')
    expect(tableWrapper.emitted('override-rate-anomaly')?.[0]).toEqual([account])
    tableWrapper.unmount()

    // 2. AccountDetailSlideover (subsite mode omits admin usage windows, stats & schedule actions)
    const slideoverWrapper = mount(AccountDetailSlideover, {
      props: {
        open: true,
        account,
        mode: 'subsite',
      },
      global: {
        stubs: {
          Teleport: true,
          AccountUsageCell: defineComponent({ template: '<div data-testid="admin-usage-cell" />' }),
          AccountTodayStatsCell: defineComponent({ template: '<div data-testid="admin-today-stats" />' }),
          PlatformTypeBadge: true,
          UpstreamBillingRateCell: true,
          UpstreamBalanceCell: true,
          UpstreamKindBadge: true,
          SchedulableTimerControl: true,
        },
      },
    })
    const usageTabBtn = slideoverWrapper
      .findAll('[role="tab"]')
      .find((b) => b.text().includes('admin.accounts.accountDetail.usage'))
    expect(usageTabBtn).toBeDefined()
    usageTabBtn!.element.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, button: 0 }))
    await flushPromises()
    expect(slideoverWrapper.find('[data-testid="admin-usage-cell"]').exists()).toBe(false)
    expect(slideoverWrapper.find('[data-testid="admin-today-stats"]').exists()).toBe(false)

    const scheduleTabBtn = slideoverWrapper
      .findAll('[role="tab"]')
      .find((b) => b.text().includes('admin.accounts.accountDetail.schedule'))
    expect(scheduleTabBtn).toBeDefined()
    scheduleTabBtn!.element.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, button: 0 }))
    await flushPromises()
    expect(slideoverWrapper.text()).toContain('admin.accounts.viewModels')
    expect(slideoverWrapper.text()).not.toContain('admin.scheduledTests.schedule')
    expect(slideoverWrapper.text()).not.toContain('admin.accounts.viewStats')
    slideoverWrapper.unmount()

    // 3. AccountBulkActionsBar (subsite mode shows enable/disable, hides edit-filtered & refresh-token)
    const bulkWrapper = mount(AccountBulkActionsBar, {
      props: {
        selectedIds: [101],
        totalResults: 2,
        selectingAll: false,
        allResultsSelected: false,
        mode: 'subsite',
      },
    })
    const bulkMenuItems = (
      bulkWrapper.findComponent({ name: 'DropdownMenu' }).props('items') as { label?: string }[][]
    )
      .flat()
      .map((item) => item.label)
    expect(bulkMenuItems).toContain('admin.accounts.bulkActions.enableAccount')
    expect(bulkMenuItems).toContain('admin.accounts.bulkActions.disableAccount')
    expect(bulkMenuItems).not.toContain('admin.accounts.bulkActions.refreshToken')
    expect(bulkWrapper.text()).not.toContain('admin.accounts.bulkEdit.submit')
    bulkWrapper.unmount()

    // 4. AccountTableFilters (embedded mode hides privacy_mode and skips PageToolbar)
    const filtersWrapper = mount(AccountTableFilters, {
      props: {
        searchQuery: '',
        filters: { platform: '', type: '', status: 'disabled', group: '' },
        groups: [{ id: 11, name: 'Subsite OpenAI', platform: 'openai' }],
        embedded: true,
        hidePrivacyMode: true,
        disabledStatusValue: 'disabled',
      },
      global: {
        stubs: {
          PageToolbar: defineComponent({ template: '<div data-testid="page-toolbar-stub" />' }),
          Select: true,
        },
      },
    })
    expect(filtersWrapper.find('[data-testid="page-toolbar-stub"]').exists()).toBe(false)
    expect(filtersWrapper.text()).not.toContain('admin.accounts.setPrivacy')
    expect(filtersWrapper.text()).toContain('admin.accounts.status.inactive')
    filtersWrapper.unmount()

    // 5. AccountActionMenu (subsite mode exposes view-models & hides admin-only actions)
    const menuWrapper = mount(AccountActionMenu, {
      props: {
        show: true,
        account,
        anchorRect: new DOMRect(10, 10, 20, 20),
        mode: 'subsite',
      },
      global: {
        stubs: {
          Teleport: true,
        },
      },
    })
    const actionMenuLabels = (
      menuWrapper.findComponent({ name: 'DropdownMenu' }).props('items') as { label?: string }[][]
    )
      .flat()
      .map((item) => item.label)
    expect(actionMenuLabels).toContain('admin.accounts.viewModels')
    expect(actionMenuLabels).not.toContain('admin.accounts.viewStats')
    expect(actionMenuLabels).not.toContain('admin.accounts.setPrivacy')
    expect(actionMenuLabels).not.toContain('admin.accounts.customUsage.action')
    menuWrapper.unmount()

    expectZeroAdminAPICalls()
  })

  it('prunes cross-platform group_ids when switching platform in CreateAccountModal subsite mode', async () => {
    armForbiddenAdminMocks()
    const subsiteGroups: Group[] = [
      { id: 8101, name: 'Subsite Anthropic', platform: 'anthropic' } as Group,
      { id: 8102, name: 'Subsite OpenAI', platform: 'openai' } as Group,
    ]
    const subsiteAdapter: AccountFormAdapter = {
      mode: 'subsite',
      capabilities: { ...DEFAULT_SUBSITE_FORM_CAPABILITIES },
      createAccount: vi.fn().mockResolvedValue(makeSubsiteAccount()),
      updateAccount: vi.fn().mockResolvedValue(makeSubsiteAccount()),
    }

    const wrapper = mount(CreateAccountModal, {
      props: {
        show: true,
        groups: subsiteGroups,
        proxies: [],
        adapter: subsiteAdapter,
      },
      global: {
        stubs: {
          BaseDialog: BaseDialogStub,
          GroupSelector: {
            name: 'GroupSelector',
            props: ['modelValue', 'strictPlatformMatch', 'groups', 'platform'],
            emits: ['update:modelValue'],
            template:
              '<div data-testid="group-selector-stub" :data-value="(modelValue || []).join(\',\')" />',
          },
          ModelWhitelistSelector: ModelWhitelistCaptureStub,
          Select: {
            name: 'Select',
            props: ['modelValue', 'options'],
            emits: ['update:modelValue'],
            template: '<div data-testid="select-stub" />',
          },
          HintFormField: { template: '<div><slot /></div>' },
        },
      },
    })
    await flushPromises()

    // Select an anthropic self-operated group while on default platform 'anthropic'
    const vm = wrapper.vm as unknown as { form: { platform: string; group_ids: number[] } }
    vm.form.group_ids = [8101]
    await flushPromises()
    expect(vm.form.group_ids).toEqual([8101])

    // Switch platform to 'openai' -> hidden anthropic group 8101 must be dropped automatically
    vm.form.platform = 'openai'
    await flushPromises()
    expect(vm.form.group_ids).toEqual([])

    wrapper.unmount()
    expectZeroAdminAPICalls()
  })

  it('strips server-managed upstream_balance_pause key and preserves group long_context_pricing_enabled', () => {
    expect(SUBSITE_ADMIN_ONLY_EXTRA_KEYS.has('upstream_balance_pause')).toBe(true)
    const sanitized = sanitizeSubsiteAccountExtra({
      upstream_balance_pause: { at: '2026-12-11T00:00:00Z', reason: 'low_balance', threshold: 1 },
      upstream_balance_alert_state: { alerting: true },
      upstream_balance_alert: {
        enabled: true,
        threshold: 5,
        auto_pause_enabled: true,
        auto_pause_threshold: 1,
        auto_pause_confirm_count: 3,
        auto_resume_enabled: true,
      },
    })
    expect(sanitized).toEqual({
      upstream_balance_alert: {
        enabled: true,
        threshold: 5,
        auto_pause_enabled: true,
        auto_pause_threshold: 1,
        auto_pause_confirm_count: 3,
        auto_resume_enabled: true,
      },
    })

    const enabledGroup = normalizeSubsiteGroupToGroup({
      id: 901,
      name: 'LongCtx Group',
      platform: 'anthropic',
      rate_multiplier: 1.2,
      is_exclusive: false,
      status: 'active',
      long_context_pricing_enabled: true,
      self_operated_funding_mode: 'bonus_only',
      account_count: 1,
      active_account_count: 1,
      created_at: '2026-12-11T00:00:00Z',
      updated_at: '2026-12-11T00:00:00Z',
    })
    expect(enabledGroup.long_context_pricing_enabled).toBe(true)

    const defaultGroup = normalizeSubsiteGroupToGroup({
      id: 902,
      name: 'Default Group',
      platform: 'anthropic',
      rate_multiplier: 1,
      is_exclusive: false,
      status: 'active',
      self_operated_funding_mode: 'bonus_only',
      account_count: 0,
      active_account_count: 0,
      created_at: '2026-12-11T00:00:00Z',
      updated_at: '2026-12-11T00:00:00Z',
    })
    expect(defaultGroup.long_context_pricing_enabled).toBe(false)
  })

  it('CreateAccountModal in subsite mode initializes with #1257 API-key defaults and honors manual opt-out', async () => {
    const createAccount = vi.fn().mockResolvedValue(
      makeSubsiteAccount({
        id: 702,
        extra: { upstream_billing_rate_sync_enabled: true },
      })
    )
    const updateAccount = vi.fn()
    const probeUpstreamBilling = vi.fn().mockResolvedValue({})
    const subsiteAdapter: AccountFormAdapter = {
      mode: 'subsite',
      capabilities: { ...DEFAULT_SUBSITE_FORM_CAPABILITIES },
      createAccount,
      updateAccount,
      probeUpstreamBilling,
    }

    const wrapper = mount(CreateAccountModal, {
      props: {
        show: true,
        groups: [],
        proxies: [],
        adapter: subsiteAdapter,
      },
      global: {
        stubs: {
          BaseDialog: BaseDialogStub,
          GroupSelector: GroupSelectorCaptureStub,
          ModelWhitelistSelector: ModelWhitelistCaptureStub,
          Select: { template: '<div />' },
          ConfirmDialog: true,
          Icon: true,
          PlatformIcon: true,
          ProxySelector: true,
          QuotaLimitCard: true,
        },
      },
    })
    await flushPromises()

    await wrapper.get('form#create-account-form input[type="text"]').setValue('Subsite Default Relay')
    await wrapper.get('[data-testid="wizard-next"]').trigger('click')
    await flushPromises()
    await wrapper.get('form#create-account-form input[type="password"]').setValue('local-test-val')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(createAccount).toHaveBeenCalledTimes(1)
    const payload = createAccount.mock.calls[0]?.[0]
    expect(payload?.type).toBe('apikey')
    expect(payload?.credentials?.pool_mode).toBe(true)
    expect(payload?.upstream_billing_probe_enabled).toBe(true)
    expect(payload?.upstream_billing_rate_sync_enabled).toBe(true)
    expect(payload?.extra?.upstream_balance_alert).toMatchObject({
      enabled: true,
      threshold: 10,
      auto_pause_enabled: false,
      auto_resume_enabled: false,
    })
    expect(payload?.extra?.upstream_rate_guard).toBeUndefined()
    expect(updateAccount).not.toHaveBeenCalled()
    expect(probeUpstreamBilling).toHaveBeenCalledWith(702)
    expectZeroAdminAPICalls()
    wrapper.unmount()
  })
})
