import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import SubsiteSelfOperatedPanel from '../SubsiteSelfOperatedPanel.vue'

const {
  apiMock,
  showSuccessMock,
  showErrorMock,
  showWarningMock,
  copyToClipboardMock,
  channelPanelRefreshMock,
  monitorPanelReloadMock,
} = vi.hoisted(() => ({
  apiMock: {
    listSelfOperatedGroups: vi.fn(),
    getSelfOperatedGroup: vi.fn(),
    createSelfOperatedGroup: vi.fn(),
    updateSelfOperatedGroup: vi.fn(),
    toggleSelfOperatedGroupStatus: vi.fn(),
    duplicateSelfOperatedGroup: vi.fn(),
    batchSelfOperatedGroups: vi.fn(),
    switchSelfOperatedGroupFundingMode: vi.fn(),
    bindSelfOperatedGroupAccounts: vi.fn(),
    deleteSelfOperatedGroup: vi.fn(),
    listSelfOperatedAccounts: vi.fn(),
    getSelfOperatedAccount: vi.fn(),
    createSelfOperatedAccount: vi.fn(),
    updateSelfOperatedAccount: vi.fn(),
    toggleSelfOperatedAccountStatus: vi.fn(),
    duplicateSelfOperatedAccount: vi.fn(),
    batchSelfOperatedAccounts: vi.fn(),
    deleteSelfOperatedAccount: vi.fn(),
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
    duplicateSelfOperatedChannel: vi.fn(),
    batchSelfOperatedChannels: vi.fn(),
    deleteSelfOperatedChannel: vi.fn(),
    getSelfOperatedChannelModelPricing: vi.fn(),
    syncSelfOperatedChannelPricingModels: vi.fn(),
    getBrand: vi.fn().mockResolvedValue({
      site_name: 'Sub72',
      logo_url: '',
      contact_url: '',
      footer_text: '',
      show_self_operated_monitor: true,
    }),
    updateBrand: vi.fn().mockResolvedValue({
      site_name: 'Sub72',
      logo_url: '',
      contact_url: '',
      footer_text: '',
      show_self_operated_monitor: false,
    }),
  },
  showSuccessMock: vi.fn(),
  showErrorMock: vi.fn(),
  showWarningMock: vi.fn(),
  copyToClipboardMock: vi.fn(),
  channelPanelRefreshMock: vi.fn().mockResolvedValue(undefined),
  monitorPanelReloadMock: vi.fn().mockResolvedValue(undefined),
}))

vi.mock('vue-i18n', () => ({
  createI18n: () => ({
    global: {
      t: (key: string) => key,
      locale: { value: 'en' },
    },
  }),
  useI18n: () => ({
    t: (key: string, params?: Record<string, unknown>) =>
      params ? `${key}:${JSON.stringify(params)}` : key,
    locale: { value: 'en' },
  }),
}))

vi.mock('@/stores', () => ({
  useAppStore: () => ({
    showSuccess: showSuccessMock,
    showError: showErrorMock,
    showWarning: showWarningMock,
  }),
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showSuccess: showSuccessMock,
    showError: showErrorMock,
    showWarning: showWarningMock,
  }),
}))

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({
    copyToClipboard: copyToClipboardMock,
  }),
}))

vi.mock('@/api/subsiteAdmin', () => ({
  subsiteAdminAPI: apiMock,
}))

function mountPanel() {
  return mount(SubsiteSelfOperatedPanel, {
    global: {
      stubs: {
        DataTable: {
          name: 'DataTable',
          props: ['columns', 'data', 'loading', 'selectable', 'selectedKeys', 'rowKey'],
          emits: ['update:selectedKeys'],
          template: `
            <div data-testid="datatable-stub">
              <div v-for="row in data" :key="row.id">
                <input
                  v-if="selectable"
                  type="checkbox"
                  :data-testid="'select-row-' + row.id"
                  :checked="(selectedKeys || []).includes(row.id)"
                  @change="$emit('update:selectedKeys', ($event.target.checked ? [...(selectedKeys || []), row.id] : (selectedKeys || []).filter((id) => id !== row.id)))"
                />
                <slot name="cell-name" :row="row" />
                <slot name="cell-concurrency" :row="row" />
                <slot name="cell-rate_multiplier" :row="row" />
                <slot name="cell-upstream_billing" :row="row" />
                <slot name="cell-upstream_balance" :row="row" />
                <slot name="cell-groups" :row="row" />
                <slot name="cell-status" :row="row" />
                <slot name="cell-actions" :row="row" />
              </div>
            </div>
          `,
        },
        AccountTestModal: {
          name: 'AccountTestModal',
          props: ['show', 'account', 'fetchModels', 'buildTestUrl', 'onFixAccount'],
          emits: ['close'],
          template: '<div v-if="show" data-testid="subsite-account-test-modal" :data-account-id="account?.id"><button data-testid="trigger-fix-account" @click="onFixAccount?.(account.id)">fix</button></div>',
        },
        AccountBatchTestModal: {
          name: 'AccountBatchTestModal',
          props: ['show', 'accounts', 'variant', 'fetchModels', 'buildTestUrl', 'onFixAccount'],
          emits: ['close'],
          template: '<div v-if="show" data-testid="subsite-account-batch-test-modal" :data-count="accounts?.length || 0" />',
        },
        SubsiteAccountModelsModal: {
          name: 'SubsiteAccountModelsModal',
          props: ['show', 'account', 'readOnly'],
          emits: ['close', 'synced'],
          template: '<div v-if="show" data-testid="subsite-account-models-modal" :data-account-id="account?.id" />',
        },
        UpstreamBillingRateCell: {
          name: 'UpstreamBillingRateCell',
          props: ['account', 'now', 'probing', 'globalProbeEnabled'],
          emits: ['probe'],
          template: '<button type="button" :data-testid="\'probe-billing-\' + account.id" :data-synced-rate="String(account?.extra?.upstream_billing_probe?.synced_rate_multiplier ?? \'\')" @click="$emit(\'probe\')">probe</button>',
        },
        UpstreamBalanceCell: {
          name: 'UpstreamBalanceCell',
          props: ['account', 'now', 'probing', 'readOnly'],
          emits: ['probe'],
          template: '<button type="button" :data-testid="\'probe-balance-\' + account.id" :data-read-only="String(Boolean(readOnly))" :data-remaining="String(account?.extra?.upstream_billing_probe?.balance?.data?.remaining ?? \'\')" @click="$emit(\'probe\')">balance</button>',
        },
        AccountCapacityCell: {
          name: 'AccountCapacityCell',
          props: ['account'],
          template: '<span :data-testid="\'account-capacity-cell-\' + account.id">{{ account.concurrency }}</span>',
        },
        AccountGroupsCell: {
          name: 'AccountGroupsCell',
          props: ['groups', 'maxDisplay'],
          template: '<span data-testid="account-groups-cell">{{ (groups || []).map((g) => g.name).join(",") }}</span>',
        },
        AccountStatusIndicator: {
          name: 'AccountStatusIndicator',
          props: ['account'],
          template: '<span :data-testid="\'account-status-indicator-\' + account.id">{{ account.status }}</span>',
        },
        ModelWhitelistSelector: {
          name: 'ModelWhitelistSelector',
          props: ['modelValue', 'platform', 'accountId', 'syncCredentials', 'syncBlockedReason', 'syncOnly', 'syncUpstreamModelsFn', 'syncUpstreamPreviewFn'],
          emits: ['update:modelValue', 'upstream-models'],
          template: '<div data-testid="model-whitelist-selector-stub" :data-sync-only="String(Boolean(syncOnly))" :data-has-preview-fn="String(Boolean(syncUpstreamPreviewFn))" :data-has-account-fn="String(Boolean(syncUpstreamModelsFn))"><button type="button" data-testid="select-demo-models" @click="$emit(\'update:modelValue\', [\'claude-sonnet-4-5\', \'claude-opus-4-6\'])">pick</button></div>',
        },
        ChannelManagementPanel: {
          name: 'ChannelManagementPanel',
          props: ['adapter', 'embedded', 'readOnly'],
          methods: {
            refresh: channelPanelRefreshMock,
          },
          template: '<div data-testid="subsite-channels-panel-stub" :data-allow-composite="String(adapter?.allowCompositeGroups)" :data-allow-platform-toggles="String(adapter?.allowPlatformFeatureToggles)" :data-allow-account-stats="String(adapter?.allowAccountStatsRules)" />',
        },
        MonitorDashboardPanel: {
          name: 'MonitorDashboardPanel',
          props: ['scope', 'showThroughput', 'showUserRanking', 'showErrorDetails', 'syncRouteQuery', 'showHeader', 'embedded', 'emptyNoGroupsTitle', 'emptyNoGroupsDescription', 'emptyNoGroupsActionLabel'],
          emits: ['empty-action'],
          methods: {
            reload: monitorPanelReloadMock,
          },
          template: '<div data-testid="subsite-monitor-panel-stub" :data-scope="scope" :data-throughput="String(showThroughput)" :data-user-ranking="String(showUserRanking)" :data-error-details="String(showErrorDetails)" :data-sync-query="String(syncRouteQuery)"><button data-testid="monitor-empty-cta" @click="$emit(\'empty-action\')">cta</button></div>',
        },
        BaseDialog: {
          props: ['show', 'title'],
          emits: ['close'],
          template: '<div v-if="show" data-testid="base-dialog"><button type="button" data-testid="base-dialog-close" @click="$emit(\'close\')">close</button><slot /><slot name="footer" /></div>',
        },
        ConfirmDialog: {
          props: ['show', 'title', 'message'],
          emits: ['confirm', 'cancel'],
          template: '<div v-if="show" data-testid="confirm-dialog"><p data-testid="confirm-message">{{ message }}</p><button data-testid="confirm-yes" @click="$emit(\'confirm\')">yes</button><button data-testid="confirm-no" @click="$emit(\'cancel\')">no</button></div>',
        },
        Pagination: { template: '<div />' },
        SearchInput: {
          props: ['modelValue', 'placeholder'],
          emits: ['update:modelValue'],
          template: '<input :value="modelValue" @input="$emit(\'update:modelValue\', $event.target.value)" />',
        },
        Select: { template: '<div />' },
        PlatformTypeBadge: { template: '<span />' },
        EmptyState: { template: '<div />' },
        LoadingSpinner: { template: '<div />' },
        AdminRowAction: {
          props: ['label', 'icon', 'disabled'],
          emits: ['click'],
          template: '<button :disabled="disabled" @click="$emit(\'click\')">{{ label }}</button>',
        },
        UButton: {
          props: ['label', 'disabled', 'loading'],
          emits: ['click'],
          template: '<button :disabled="disabled" @click="$emit(\'click\')">{{ label }}</button>',
        },
        UBadge: { template: '<span><slot /></span>' },
        UForm: { template: '<form><slot /></form>' },
        UFormField: { props: ['label', 'hint'], template: '<div><slot /><span v-if="hint">{{ hint }}</span></div>' },
        UInput: {
          props: ['modelValue', 'disabled'],
          emits: ['update:modelValue'],
          template: '<input :value="modelValue" :disabled="disabled" @input="$emit(\'update:modelValue\', $event.target.value)" />',
        },
        UTextarea: {
          props: ['modelValue'],
          emits: ['update:modelValue'],
          template: '<textarea :value="modelValue" @input="$emit(\'update:modelValue\', $event.target.value)" />',
        },
        USwitch: {
          props: ['modelValue', 'disabled'],
          emits: ['update:modelValue'],
          template: '<input type="checkbox" :checked="modelValue" :disabled="disabled" @change="$emit(\'update:modelValue\', $event.target.checked)" />',
        },
        UAlert: { template: '<div />' },
        UCheckbox: {
          props: ['modelValue'],
          emits: ['update:modelValue'],
          template: '<input type="checkbox" :checked="modelValue" @change="$emit(\'update:modelValue\', $event.target.checked)" />',
        },
      },
    },
  })
}

describe('SubsiteSelfOperatedPanel', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    apiMock.listSelfOperatedGroups.mockResolvedValue({
      items: [
        {
          id: 8101,
          name: 'Self Claude',
          platform: 'anthropic',
          rate_multiplier: 1.5,
          is_exclusive: false,
          status: 'active',
          self_operated_funding_mode: 'bonus_only',
          account_count: 1,
          active_account_count: 1,
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-01T00:00:00Z',
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    apiMock.getSelfOperatedGroup.mockResolvedValue({
      id: 8101,
      name: 'Self Claude',
      platform: 'anthropic',
      rate_multiplier: 1.5,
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
          rate_multiplier: 1.25,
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
          credentials: { base_url: 'https://api.anthropic.com' },
          concurrency: 10,
          priority: 50,
          rate_multiplier: 1.25,
          extra: {
            upstream_billing_rate_sync_enabled: true,
          },
          status: 'active',
          schedulable: true,
          group_ids: [8101],
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-01T00:00:00Z',
        },
        {
          id: 9103,
          name: 'OpenAI Key #3',
          platform: 'openai',
          type: 'apikey',
          credentials: { base_url: 'https://api.openai.com' },
          concurrency: 10,
          priority: 40,
          rate_multiplier: 1.0,
          upstream_billing_rate_sync_enabled: true,
          status: 'active',
          schedulable: true,
          group_ids: [],
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-01T00:00:00Z',
        },
      ],
      total: 2,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    apiMock.duplicateSelfOperatedGroup.mockResolvedValue({ id: 8102, name: 'Self Claude (Copy)' })
    apiMock.batchSelfOperatedGroups.mockResolvedValue({
      total: 1,
      success_count: 1,
      failed_count: 0,
      success_ids: [8101],
      failed_ids: [],
    })
    apiMock.duplicateSelfOperatedAccount.mockResolvedValue({ id: 9102, name: 'Anthropic Key #1 (Copy)' })
    apiMock.batchSelfOperatedAccounts.mockResolvedValue({
      total: 1,
      success_count: 1,
      failed_count: 0,
      success_ids: [9101],
      failed_ids: [],
    })
  })

  it('hydrates bind accounts dialog from getSelfOperatedGroup and shows group/account multipliers', async () => {
    const wrapper = mountPanel()
    await (wrapper.vm as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()

    await wrapper.get('[data-testid="bind-self-operated-group-accounts-8101"]').trigger('click')
    await flushPromises()

    expect(apiMock.getSelfOperatedGroup).toHaveBeenCalledWith(8101)
    expect(wrapper.get('[data-testid="bind-group-rate-badge"]').text()).toContain('1.5')
    expect(wrapper.get('[data-testid="bind-account-rate-9101"]').text()).toContain('1.25x')

    apiMock.bindSelfOperatedGroupAccounts.mockResolvedValue({ group_id: 8101, account_ids: [9101] })
    await wrapper.get('[data-testid="self-operated-bind-accounts-save-btn"]').trigger('click')
    await flushPromises()
    expect(apiMock.bindSelfOperatedGroupAccounts).toHaveBeenCalledWith(8101, [9101])

    wrapper.unmount()
  })

  it('supports duplicate, copy, rate sync badge, and batch actions for groups and accounts', async () => {
    const wrapper = mountPanel()
    await (wrapper.vm as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()

    await wrapper.get('[data-testid="copy-self-operated-group-name-8101"]').trigger('click')
    expect(copyToClipboardMock).toHaveBeenCalledWith('Self Claude', 'subsiteAdmin.copy.copied')

    await wrapper.get('[data-testid="duplicate-self-operated-group-8101"]').trigger('click')
    await flushPromises()
    expect(apiMock.duplicateSelfOperatedGroup).toHaveBeenCalledWith(8101)

    await wrapper.get('[data-testid="select-row-8101"]').setValue(true)
    await wrapper.get('[data-testid="self-operated-groups-batch-disable"]').trigger('click')
    await wrapper.get('[data-testid="confirm-yes"]').trigger('click')
    await flushPromises()
    expect(apiMock.batchSelfOperatedGroups).toHaveBeenCalledWith({
      ids: [8101],
      action: 'disable',
      self_operated_funding_mode: undefined,
    })

    await wrapper.get('[data-testid="self-operated-subtab-accounts"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="self-operated-account-rate-sync-9101"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="self-operated-account-rate-sync-9103"]').exists()).toBe(false)
    await wrapper.get('[data-testid="copy-self-operated-account-url-9101"]').trigger('click')
    expect(copyToClipboardMock).toHaveBeenCalledWith(
      'https://api.anthropic.com',
      'subsiteAdmin.selfOperated.accounts.baseUrlCopied',
    )

    await wrapper.get('[data-testid="duplicate-self-operated-account-9101"]').trigger('click')
    await flushPromises()
    expect(apiMock.duplicateSelfOperatedAccount).toHaveBeenCalledWith(9101)

    await wrapper.get('[data-testid="select-row-9101"]').setValue(true)
    await wrapper.get('[data-testid="self-operated-accounts-batch-clear-error"]').trigger('click')
    await wrapper.get('[data-testid="confirm-yes"]').trigger('click')
    await flushPromises()
    expect(apiMock.batchSelfOperatedAccounts).toHaveBeenCalledWith({
      ids: [9101],
      action: 'clear_error',
      schedulable: undefined,
    })

    wrapper.unmount()
  })

  it('supports R4 account test, models modal, preview sync, billing probe & anomaly override, and R5 channels/monitor subtabs', async () => {
    apiMock.listSelfOperatedAccounts.mockResolvedValue({
      items: [
        {
          id: 9101,
          name: 'Anthropic Key #1',
          platform: 'anthropic',
          type: 'apikey',
          credentials: { base_url: 'https://api.anthropic.com' },
          concurrency: 10,
          priority: 50,
          rate_multiplier: 1.25,
          extra: {
            upstream_billing_probe_enabled: true,
            upstream_billing_rate_sync_enabled: true,
            upstream_billing_probe: {
              status: 'ok',
              last_attempt_at: '2026-10-01T00:00:00Z',
              next_probe_at: '2026-10-01T00:10:00Z',
              rate_sync_rejected_reason: 'spike 9.5x exceeds max delta',
              rate_sync_rejected_value: 9.5,
              rate_sync_rejected_at: '2026-10-01T00:00:00Z',
            },
          },
          status: 'active',
          schedulable: true,
          group_ids: [8101],
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-01T00:00:00Z',
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    apiMock.updateSelfOperatedAccount.mockResolvedValue({ id: 9101, name: 'Anthropic Key #1' })
    apiMock.setSelfOperatedUpstreamBillingProbeConfig.mockResolvedValue({
      account_id: 9101,
      enabled: true,
      rate_sync_enabled: true,
    })
    apiMock.probeSelfOperatedUpstreamBilling.mockResolvedValue({
      account_id: 9101,
      snapshot: {
        status: 'ok',
        last_attempt_at: '2026-10-01T00:05:00Z',
        next_probe_at: '2026-10-01T00:15:00Z',
        synced_rate_multiplier: 9.5,
      },
    })

    const wrapper = mountPanel()
    await (wrapper.vm as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()

    // Switch to accounts subtab
    await wrapper.get('[data-testid="self-operated-subtab-accounts"]').trigger('click')
    await flushPromises()

    // Single test modal & fix-account flow
    await wrapper.get('[data-testid="test-self-operated-account-9101"]').trigger('click')
    expect(wrapper.get('[data-testid="subsite-account-test-modal"]').attributes('data-account-id')).toBe('9101')
    await wrapper.get('[data-testid="trigger-fix-account"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="base-dialog"]').exists()).toBe(true)
    expect((wrapper.get('[data-testid="self-operated-account-rate-input"]').element as HTMLInputElement).disabled).toBe(true)
    await wrapper.get('[data-testid="self-operated-account-rate-sync-enabled"]').trigger('click')
    await flushPromises()
    expect((wrapper.get('[data-testid="self-operated-account-rate-input"]').element as HTMLInputElement).disabled).toBe(false)
    await wrapper.get('[data-testid="self-operated-account-rate-input"]').setValue('2.5')
    await wrapper.get('#self-operated-account-form').trigger('submit')
    await flushPromises()
    expect(apiMock.updateSelfOperatedAccount).toHaveBeenCalledWith(
      9101,
      expect.objectContaining({
        rate_multiplier: 2.5,
        probe_enabled: true,
        rate_sync_enabled: false,
      }),
    )
    expect(apiMock.setSelfOperatedUpstreamBillingProbeConfig).not.toHaveBeenCalled()

    // Models modal
    await wrapper.get('[data-testid="models-self-operated-account-9101"]').trigger('click')
    expect(wrapper.get('[data-testid="subsite-account-models-modal"]').attributes('data-account-id')).toBe('9101')

    // Batch test modal
    await wrapper.get('[data-testid="select-row-9101"]').setValue(true)
    await wrapper.get('[data-testid="self-operated-accounts-batch-test"]').trigger('click')
    expect(wrapper.get('[data-testid="subsite-account-batch-test-modal"]').attributes('data-count')).toBe('1')

    // Anomaly rejection warning & confirm override
    expect(wrapper.get('[data-testid="self-operated-account-rate-anomaly-9101"]').text()).toContain('9.5')
    await wrapper.get('[data-testid="self-operated-account-rate-override-9101"]').trigger('click')
    await wrapper.get('[data-testid="confirm-yes"]').trigger('click')
    await flushPromises()
    expect(apiMock.probeSelfOperatedUpstreamBilling).toHaveBeenCalledWith(9101, {
      confirm_rate_anomaly: true,
      expected_rate_multiplier: 9.5,
    })

    // Create dialog mounts preview model sync selector & submits probe/rate_sync inline
    apiMock.createSelfOperatedAccount.mockResolvedValue({ id: 9109, name: 'Created Key' })
    await wrapper.get('[data-testid="open-create-self-operated-account-btn"]').trigger('click')
    expect(wrapper.get('[data-testid="model-whitelist-selector-stub"]').attributes('data-has-preview-fn')).toBe('true')
    await wrapper.get('[data-testid="self-operated-account-name-input"]').setValue('Created Key')
    await wrapper.get('[data-testid="self-operated-account-apikey-input"]').setValue('test-key-must-not-leak')
    await wrapper.get('[data-testid="self-operated-account-rate-sync-enabled"]').trigger('click')
    await flushPromises()
    await wrapper.get('#self-operated-account-form').trigger('submit')
    await flushPromises()
    expect(apiMock.createSelfOperatedAccount).toHaveBeenCalledWith(
      expect.objectContaining({
        name: 'Created Key',
        probe_enabled: true,
        rate_sync_enabled: true,
      }),
    )
    expect(apiMock.setSelfOperatedUpstreamBillingProbeConfig).not.toHaveBeenCalled()

    // R5 Channels subtab isolation flags, searchAccounts signal forwarding & refresh()
    await wrapper.get('[data-testid="self-operated-subtab-channels"]').trigger('click')
    const chPanel = wrapper.get('[data-testid="subsite-channels-panel-stub"]')
    expect(chPanel.attributes('data-allow-composite')).toBe('false')
    expect(chPanel.attributes('data-allow-platform-toggles')).toBe('false')
    expect(chPanel.attributes('data-allow-account-stats')).toBe('true')
    const chAdapter = wrapper.getComponent({ name: 'ChannelManagementPanel' }).props('adapter') as {
      searchAccounts: (platform: string, keyword: string, options?: { signal?: AbortSignal }) => Promise<unknown[]>
    }
    const searchController = new AbortController()
    await chAdapter.searchAccounts('anthropic', 'Key', { signal: searchController.signal })
    expect(apiMock.listSelfOperatedAccounts).toHaveBeenLastCalledWith(
      { page: 1, page_size: 20, platform: 'anthropic', search: 'Key' },
      { signal: searchController.signal },
    )
    await (wrapper.vm as { refresh: () => Promise<void> }).refresh()
    expect(channelPanelRefreshMock).toHaveBeenCalledTimes(1)

    // R5 Monitor subtab scope, customer visibility toggle, refresh(), & empty-action back to groups
    await wrapper.get('[data-testid="self-operated-subtab-monitor"]').trigger('click')
    await flushPromises()
    const monPanel = wrapper.get('[data-testid="subsite-monitor-panel-stub"]')
    expect(monPanel.attributes('data-scope')).toBe('subsite')
    expect(monPanel.attributes('data-throughput')).toBe('true')
    expect(monPanel.attributes('data-user-ranking')).toBe('true')
    expect(monPanel.attributes('data-error-details')).toBe('true')
    expect(monPanel.attributes('data-sync-query')).toBe('false')
    expect(apiMock.getBrand).toHaveBeenCalledTimes(1)
    const customerVisibleSwitch = wrapper.get('[data-testid="self-operated-monitor-customer-visible-switch"]')
    await customerVisibleSwitch.trigger('click')
    await flushPromises()
    expect(apiMock.updateBrand).toHaveBeenCalledWith({ show_self_operated_monitor: false })
    await (wrapper.vm as { refresh: () => Promise<void> }).refresh()
    expect(monitorPanelReloadMock).toHaveBeenCalledWith(false)
    await wrapper.get('[data-testid="monitor-empty-cta"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="open-create-self-operated-group-btn"]').exists()).toBe(true)

    wrapper.unmount()
  })

  it('prevents a delayed initial getBrand response from overwriting a saved customer visibility toggle', async () => {
    let resolveDelayedBrand!: (value: { show_self_operated_monitor: boolean }) => void
    apiMock.getBrand.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveDelayedBrand = resolve
        }),
    )
    apiMock.updateBrand.mockResolvedValueOnce({ show_self_operated_monitor: false })

    const wrapper = mountPanel()
    await (wrapper.vm as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()

    // Switch to monitor tab: initial getBrand is now in-flight (not yet resolved).
    await wrapper.get('[data-testid="self-operated-subtab-monitor"]').trigger('click')
    await flushPromises()
    expect(apiMock.getBrand).toHaveBeenCalledTimes(1)

    // User toggles customer visibility OFF before the initial GET finishes.
    const toggle = wrapper.get('[data-testid="self-operated-monitor-customer-visible-switch"]')
    expect(toggle.attributes('aria-checked')).toBe('true')
    await toggle.trigger('click')
    await flushPromises()
    expect(apiMock.updateBrand).toHaveBeenCalledWith({ show_self_operated_monitor: false })
    expect(toggle.attributes('aria-checked')).toBe('false')

    // Delayed initial GET now resolves with stale `true`: saved `false` must remain displayed.
    resolveDelayedBrand({ show_self_operated_monitor: true })
    await flushPromises()
    expect(toggle.attributes('aria-checked')).toBe('false')

    wrapper.unmount()
  })

  it('discards stale background billing polls and their ETag after a foreground probe supersedes them', async () => {
    vi.useFakeTimers()
    try {
      let resolveStalePoll!: (value: unknown) => void
      apiMock.getSelfOperatedUpstreamBillingRatesWithEtag
        .mockImplementationOnce(
          () =>
            new Promise((resolve) => {
              resolveStalePoll = resolve
            }),
        )
        .mockResolvedValueOnce({
          notModified: true,
          etag: '"fresh-etag"',
          data: null,
        })

      apiMock.probeSelfOperatedUpstreamBilling.mockResolvedValueOnce({
        account_id: 9101,
        snapshot: {
          status: 'ok',
          last_attempt_at: '2026-10-01T00:05:00Z',
          next_probe_at: '2026-10-01T00:15:00Z',
          synced_rate_multiplier: 2.25,
        },
      })

      const wrapper = mountPanel()
      await (wrapper.vm as { ensureLoaded: () => Promise<void> }).ensureLoaded()
      await flushPromises()
      await wrapper.get('[data-testid="self-operated-subtab-accounts"]').trigger('click')
      await flushPromises()

      // Advance 30s to trigger background ETag poll #1 (in-flight)
      await vi.advanceTimersByTimeAsync(30_000)
      expect(apiMock.getSelfOperatedUpstreamBillingRatesWithEtag).toHaveBeenCalledTimes(1)

      // Foreground probe supersedes background poll #1
      apiMock.listSelfOperatedAccounts.mockResolvedValueOnce({
        items: [
          {
            id: 9101,
            name: 'Anthropic Key #1',
            platform: 'anthropic',
            type: 'apikey',
            credentials: { base_url: 'https://api.anthropic.com' },
            concurrency: 10,
            priority: 50,
            rate_multiplier: 2.25,
            extra: {
              upstream_billing_rate_sync_enabled: true,
              upstream_billing_probe: {
                status: 'ok',
                synced_rate_multiplier: 2.25,
              },
            },
            status: 'active',
            schedulable: true,
            group_ids: [8101],
            created_at: '2026-10-01T00:00:00Z',
            updated_at: '2026-10-01T00:05:00Z',
          },
          {
            id: 9103,
            name: 'OpenAI Key #3',
            platform: 'openai',
            type: 'apikey',
            credentials: { base_url: 'https://api.openai.com' },
            concurrency: 10,
            priority: 40,
            rate_multiplier: 1.0,
            status: 'active',
            schedulable: true,
            group_ids: [],
            created_at: '2026-10-01T00:00:00Z',
            updated_at: '2026-10-01T00:00:00Z',
          },
        ],
        total: 2,
        page: 1,
        page_size: 20,
        pages: 1,
      })
      await wrapper.get('[data-testid="probe-billing-9101"]').trigger('click')
      await flushPromises()
      expect(wrapper.get('[data-testid="probe-billing-9101"]').attributes('data-synced-rate')).toBe('2.25')

      // Stale background poll #1 resolves late with old rate 1.1 and stale ETag -> must be ignored
      resolveStalePoll({
        notModified: false,
        etag: '"stale-etag"',
        data: {
          total: 2,
          items: [
            {
              account_id: 9101,
              snapshot: { status: 'ok', synced_rate_multiplier: 1.1 },
            },
          ],
        },
      })
      await flushPromises()
      expect(wrapper.get('[data-testid="probe-billing-9101"]').attributes('data-synced-rate')).toBe('2.25')

      // Next background poll must NOT send '"stale-etag"'
      await vi.advanceTimersByTimeAsync(30_000)
      expect(apiMock.getSelfOperatedUpstreamBillingRatesWithEtag).toHaveBeenCalledTimes(2)
      expect(apiMock.getSelfOperatedUpstreamBillingRatesWithEtag.mock.calls[1][3]?.etag).toBeNull()
      wrapper.unmount()
    } finally {
      vi.useRealTimers()
    }
  })

  it('blocks binding save while loading or on load failure, and ignores stale binding dialog responses', async () => {
    let resolveGroupA!: (value: unknown) => void
    let rejectGroupA!: (err: unknown) => void
    apiMock.listSelfOperatedGroups.mockResolvedValue({
      items: [
        {
          id: 8101,
          name: 'Group A',
          platform: 'anthropic',
          rate_multiplier: 1.5,
          is_exclusive: false,
          status: 'active',
          self_operated_funding_mode: 'bonus_only',
          account_count: 1,
          active_account_count: 1,
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-01T00:00:00Z',
        },
        {
          id: 8102,
          name: 'Group B',
          platform: 'anthropic',
          rate_multiplier: 2.0,
          is_exclusive: false,
          status: 'active',
          self_operated_funding_mode: 'bonus_only',
          account_count: 1,
          active_account_count: 1,
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-01T00:00:00Z',
        },
      ],
      total: 2,
      page: 1,
      page_size: 20,
      pages: 1,
    })

    // 1. Slow load for Group A: Save disabled while loading; cancel ignores late resolution
    apiMock.getSelfOperatedGroup.mockImplementationOnce(
      () =>
        new Promise((resolve, reject) => {
          resolveGroupA = resolve
          rejectGroupA = reject
        }),
    )

    const wrapper = mountPanel()
    await (wrapper.vm as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()

    await wrapper.get('[data-testid="bind-self-operated-group-accounts-8101"]').trigger('click')
    const saveBtnLoading = wrapper.get('[data-testid="self-operated-bind-accounts-save-btn"]')
    expect((saveBtnLoading.element as HTMLButtonElement).disabled).toBe(true)
    await saveBtnLoading.trigger('click')
    expect(apiMock.bindSelfOperatedGroupAccounts).not.toHaveBeenCalled()

    // Cancel dialog before Group A resolves -> stale resolution must NOT reopen or mutate state
    await wrapper.get('[data-testid="base-dialog-close"]').trigger('click')
    expect(wrapper.find('[data-testid="self-operated-bind-accounts-save-btn"]').exists()).toBe(false)
    resolveGroupA({
      id: 8101,
      name: 'Group A',
      platform: 'anthropic',
      rate_multiplier: 1.5,
      bound_accounts: [{ account_id: 9101, name: 'Anthropic Key #1', platform: 'anthropic', type: 'apikey', status: 'active', schedulable: true, priority: 50, rate_multiplier: 1.25 }],
    })
    await flushPromises()
    expect(wrapper.find('[data-testid="self-operated-bind-accounts-save-btn"]').exists()).toBe(false)
    expect(showErrorMock).not.toHaveBeenCalled()

    // 2. Open Group A (slow -> later rejects) then immediately open Group B (fast -> succeeds)
    apiMock.getSelfOperatedGroup
      .mockImplementationOnce(
        () =>
          new Promise((_, reject) => {
            rejectGroupA = reject
          }),
      )
      .mockResolvedValueOnce({
        id: 8102,
        name: 'Group B',
        platform: 'anthropic',
        rate_multiplier: 2.0,
        bound_accounts: [
          {
            account_id: 9103,
            name: 'Anthropic Key #3',
            platform: 'anthropic',
            type: 'apikey',
            status: 'active',
            schedulable: true,
            priority: 40,
            rate_multiplier: 1.0,
          },
        ],
      })

    await wrapper.get('[data-testid="bind-self-operated-group-accounts-8101"]').trigger('click')
    await wrapper.get('[data-testid="bind-self-operated-group-accounts-8102"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="bind-group-rate-badge"]').text()).toContain('2')
    expect((wrapper.get('[data-testid="self-operated-bind-accounts-save-btn"]').element as HTMLButtonElement).disabled).toBe(false)

    // Stale Group A rejection must NOT show error or disable Group B's Save
    rejectGroupA(new Error('stale Group A error'))
    await flushPromises()
    expect(showErrorMock).not.toHaveBeenCalled()
    expect((wrapper.get('[data-testid="self-operated-bind-accounts-save-btn"]').element as HTMLButtonElement).disabled).toBe(false)

    // Close dialog, then open when getSelfOperatedGroup fails -> Save MUST remain disabled (preventing empty [] wipe)
    await wrapper.get('[data-testid="base-dialog-close"]').trigger('click')
    apiMock.getSelfOperatedGroup.mockRejectedValueOnce(new Error('group fetch failed'))
    await wrapper.get('[data-testid="bind-self-operated-group-accounts-8101"]').trigger('click')
    await flushPromises()

    expect(showErrorMock).toHaveBeenCalledTimes(1)
    expect((wrapper.get('[data-testid="self-operated-bind-accounts-save-btn"]').element as HTMLButtonElement).disabled).toBe(true)
    await wrapper.get('[data-testid="self-operated-bind-accounts-save-btn"]').trigger('click')
    expect(apiMock.bindSelfOperatedGroupAccounts).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('tracks duplicate requests per row with a Set so parallel rows run independently while repeat clicks on the same row are blocked', async () => {
    let resolveDupGroupA!: (value: unknown) => void
    let resolveDupGroupB!: (value: unknown) => void
    let resolveDupAccA!: (value: unknown) => void
    let resolveDupAccB!: (value: unknown) => void

    apiMock.listSelfOperatedGroups.mockResolvedValue({
      items: [
        {
          id: 8101,
          name: 'Group A',
          platform: 'anthropic',
          rate_multiplier: 1.5,
          is_exclusive: false,
          status: 'active',
          self_operated_funding_mode: 'bonus_only',
          account_count: 1,
          active_account_count: 1,
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-01T00:00:00Z',
        },
        {
          id: 8102,
          name: 'Group B',
          platform: 'openai',
          rate_multiplier: 1.2,
          is_exclusive: false,
          status: 'active',
          self_operated_funding_mode: 'bonus_only',
          account_count: 1,
          active_account_count: 1,
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-01T00:00:00Z',
        },
      ],
      total: 2,
      page: 1,
      page_size: 20,
      pages: 1,
    })

    apiMock.duplicateSelfOperatedGroup
      .mockImplementationOnce(() => new Promise((resolve) => { resolveDupGroupA = resolve }))
      .mockImplementationOnce(() => new Promise((resolve) => { resolveDupGroupB = resolve }))

    apiMock.duplicateSelfOperatedAccount
      .mockImplementationOnce(() => new Promise((resolve) => { resolveDupAccA = resolve }))
      .mockImplementationOnce(() => new Promise((resolve) => { resolveDupAccB = resolve }))

    const wrapper = mountPanel()
    await (wrapper.vm as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()

    const dupGroupA = wrapper.get('[data-testid="duplicate-self-operated-group-8101"]')
    const dupGroupB = wrapper.get('[data-testid="duplicate-self-operated-group-8102"]')

    await dupGroupA.trigger('click')
    await dupGroupB.trigger('click')
    // Clicking Group A again while both A and B are in-flight must be blocked
    await dupGroupA.trigger('click')
    expect(apiMock.duplicateSelfOperatedGroup).toHaveBeenCalledTimes(2)
    expect(apiMock.duplicateSelfOperatedGroup.mock.calls.map((c) => c[0])).toEqual([8101, 8102])
    expect((dupGroupA.element as HTMLButtonElement).disabled).toBe(true)
    expect((dupGroupB.element as HTMLButtonElement).disabled).toBe(true)

    // Resolving B first unlocks B only; A stays disabled until A resolves
    resolveDupGroupB({ id: 8202, name: 'Group B Copy' })
    await flushPromises()
    expect((wrapper.get('[data-testid="duplicate-self-operated-group-8102"]').element as HTMLButtonElement).disabled).toBe(false)
    expect((wrapper.get('[data-testid="duplicate-self-operated-group-8101"]').element as HTMLButtonElement).disabled).toBe(true)

    resolveDupGroupA({ id: 8201, name: 'Group A Copy' })
    await flushPromises()
    expect((wrapper.get('[data-testid="duplicate-self-operated-group-8101"]').element as HTMLButtonElement).disabled).toBe(false)

    // Same per-row Set protection for accounts
    await wrapper.get('[data-testid="self-operated-subtab-accounts"]').trigger('click')
    await flushPromises()

    const dupAccA = wrapper.get('[data-testid="duplicate-self-operated-account-9101"]')
    const dupAccB = wrapper.get('[data-testid="duplicate-self-operated-account-9103"]')
    await dupAccA.trigger('click')
    await dupAccB.trigger('click')
    await dupAccA.trigger('click')
    expect(apiMock.duplicateSelfOperatedAccount).toHaveBeenCalledTimes(2)
    expect(apiMock.duplicateSelfOperatedAccount.mock.calls.map((c) => c[0])).toEqual([9101, 9103])
    expect((dupAccA.element as HTMLButtonElement).disabled).toBe(true)
    expect((dupAccB.element as HTMLButtonElement).disabled).toBe(true)

    resolveDupAccB({ id: 9203, name: 'OpenAI Key #3 Copy' })
    await flushPromises()
    expect((wrapper.get('[data-testid="duplicate-self-operated-account-9103"]').element as HTMLButtonElement).disabled).toBe(false)
    expect((wrapper.get('[data-testid="duplicate-self-operated-account-9101"]').element as HTMLButtonElement).disabled).toBe(true)

    resolveDupAccA({ id: 9201, name: 'Anthropic Key #1 Copy' })
    await flushPromises()
    expect((wrapper.get('[data-testid="duplicate-self-operated-account-9101"]').element as HTMLButtonElement).disabled).toBe(false)
    wrapper.unmount()
  })

  it('re-prompts with the new candidate rate when backend rejects an anomaly override due to upstream rate change', async () => {
    const initialAccount = {
      id: 9101,
      name: 'Anthropic Key #1',
      platform: 'anthropic',
      type: 'apikey',
      credentials: { base_url: 'https://api.anthropic.com' },
      concurrency: 10,
      priority: 50,
      rate_multiplier: 1.25,
      extra: {
        upstream_billing_probe_enabled: true,
        upstream_billing_rate_sync_enabled: true,
        upstream_billing_probe: {
          status: 'ok',
          last_attempt_at: '2026-10-01T00:00:00Z',
          next_probe_at: '2026-10-01T00:10:00Z',
          rate_sync_rejected_reason: 'spike 9.5x exceeds max delta',
          rate_sync_rejected_value: 9.5,
          rate_sync_rejected_at: '2026-10-01T00:00:00Z',
        },
      },
      status: 'active',
      schedulable: true,
      group_ids: [8101],
      created_at: '2026-10-01T00:00:00Z',
      updated_at: '2026-10-01T00:00:00Z',
    }
    const changedAccount = {
      ...initialAccount,
      extra: {
        ...initialAccount.extra,
        upstream_billing_probe: {
          status: 'ok',
          last_attempt_at: '2026-10-01T00:05:00Z',
          next_probe_at: '2026-10-01T00:15:00Z',
          rate_sync_rejected_reason: 'upstream rate changed to 12.5x during confirm',
          rate_sync_rejected_value: 12.5,
          rate_sync_rejected_at: '2026-10-01T00:05:00Z',
        },
      },
    }

    apiMock.listSelfOperatedAccounts
      .mockResolvedValueOnce({ items: [initialAccount], total: 1, page: 1, page_size: 20, pages: 1 })
      .mockResolvedValueOnce({ items: [changedAccount], total: 1, page: 1, page_size: 20, pages: 1 })
      .mockResolvedValueOnce({
        items: [{ ...changedAccount, rate_multiplier: 12.5, extra: { upstream_billing_probe_enabled: true, upstream_billing_rate_sync_enabled: true, upstream_billing_probe: { status: 'ok', synced_rate_multiplier: 12.5 } } }],
        total: 1,
        page: 1,
        page_size: 20,
        pages: 1,
      })

    apiMock.probeSelfOperatedUpstreamBilling
      .mockResolvedValueOnce({
        account_id: 9101,
        snapshot: changedAccount.extra.upstream_billing_probe,
      })
      .mockResolvedValueOnce({
        account_id: 9101,
        snapshot: {
          status: 'ok',
          synced_rate_multiplier: 12.5,
        },
      })

    const wrapper = mountPanel()
    await (wrapper.vm as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()
    await wrapper.get('[data-testid="self-operated-subtab-accounts"]').trigger('click')
    await flushPromises()

    // Confirm first candidate (9.5) -> backend rejects because upstream changed to 12.5
    await wrapper.get('[data-testid="self-operated-account-rate-override-9101"]').trigger('click')
    expect(wrapper.get('[data-testid="confirm-message"]').text()).toContain('"value":"9.50"')
    await wrapper.get('[data-testid="confirm-yes"]').trigger('click')
    await flushPromises()

    expect(apiMock.probeSelfOperatedUpstreamBilling).toHaveBeenNthCalledWith(1, 9101, {
      confirm_rate_anomaly: true,
      expected_rate_multiplier: 9.5,
    })
    expect(showSuccessMock).not.toHaveBeenCalled()
    expect(showWarningMock).toHaveBeenCalledTimes(1)

    // Dialog MUST reopen showing the new candidate 12.5 for fresh confirmation
    expect(wrapper.find('[data-testid="confirm-dialog"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="confirm-message"]').text()).toContain('"value":"12.50"')

    // Fresh confirmation sends expected_rate_multiplier: 12.5 and succeeds
    await wrapper.get('[data-testid="confirm-yes"]').trigger('click')
    await flushPromises()
    expect(apiMock.probeSelfOperatedUpstreamBilling).toHaveBeenNthCalledWith(2, 9101, {
      confirm_rate_anomaly: true,
      expected_rate_multiplier: 12.5,
    })
    expect(showSuccessMock).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })

  it('persists model_mapping on create, opens test modal on Save & Test, and supports batch_update', async () => {
    const createdAcc = {
      id: 9200,
      name: 'New Claude Key',
      platform: 'anthropic',
      type: 'apikey',
      credentials: { base_url: 'https://api.anthropic.com', model_mapping: { 'claude-sonnet-4-5': 'claude-sonnet-4-5', 'claude-opus-4-6': 'claude-opus-4-6' } },
      concurrency: 10,
      priority: 50,
      rate_multiplier: 1,
      status: 'active',
      schedulable: true,
      group_ids: [],
      created_at: '2026-10-01T00:00:00Z',
      updated_at: '2026-10-01T00:00:00Z',
    }
    apiMock.createSelfOperatedAccount.mockResolvedValue(createdAcc)

    const wrapper = mountPanel()
    await (wrapper.vm as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()
    await wrapper.get('[data-testid="self-operated-subtab-accounts"]').trigger('click')
    await flushPromises()

    await wrapper.get('[data-testid="open-create-self-operated-account-btn"]').trigger('click')
    await flushPromises()

    // ModelWhitelistSelector is NO LONGER sync-only
    expect(wrapper.get('[data-testid="model-whitelist-selector-stub"]').attributes('data-sync-only')).toBe('false')
    await wrapper.get('[data-testid="self-operated-account-name-input"]').setValue('New Claude Key')
    await wrapper.get('[data-testid="self-operated-account-apikey-input"]').setValue('test-key-must-not-leak')
    await wrapper.get('[data-testid="select-demo-models"]').trigger('click')
    await flushPromises()

    // Click "Save & Test Connection" -> persists model_mapping AND opens AccountTestModal + shows post-create banner
    await wrapper.get('[data-testid="self-operated-account-save-and-test-btn"]').trigger('click')
    await flushPromises()

    expect(apiMock.createSelfOperatedAccount).toHaveBeenCalledWith(
      expect.objectContaining({
        name: 'New Claude Key',
        model_mapping: {
          'claude-sonnet-4-5': 'claude-sonnet-4-5',
          'claude-opus-4-6': 'claude-opus-4-6',
        },
      }),
    )
    expect(wrapper.find('[data-testid="subsite-account-test-modal"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="subsite-account-test-modal"]').attributes('data-account-id')).toBe('9200')
    expect(wrapper.find('[data-testid="self-operated-account-post-create-banner"]').exists()).toBe(true)

    // Batch edit allowlist flow -> calls batchSelfOperatedAccounts with action: 'batch_update'
    await wrapper.get('[data-testid="select-row-9101"]').setValue(true)
    await flushPromises()
    await wrapper.get('[data-testid="self-operated-accounts-batch-edit"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="batch-edit-toggle-priority"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="batch-edit-priority-input"]').setValue(77)
    await wrapper.get('#self-operated-accounts-batch-edit-form').trigger('submit')
    await flushPromises()

    expect(apiMock.batchSelfOperatedAccounts).toHaveBeenCalledWith({
      ids: [9101],
      action: 'batch_update',
      updates: { priority: 77 },
    })
    wrapper.unmount()
  })

  it('shows margin loss warning in bind-accounts dialog and links group modal to channels subtab', async () => {
    apiMock.listSelfOperatedAccounts.mockResolvedValue({
      items: [
        {
          id: 9101,
          name: 'Safe Account',
          platform: 'anthropic',
          type: 'apikey',
          concurrency: 10,
          priority: 50,
          rate_multiplier: 1.25,
          status: 'active',
          schedulable: true,
          group_ids: [8101],
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-01T00:00:00Z',
        },
        {
          id: 9109,
          name: 'Expensive Account',
          platform: 'anthropic',
          type: 'apikey',
          concurrency: 10,
          priority: 40,
          rate_multiplier: 2.2,
          status: 'active',
          schedulable: true,
          group_ids: [],
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-01T00:00:00Z',
        },
      ],
      total: 2,
      page: 1,
      page_size: 20,
      pages: 1,
    })

    const wrapper = mountPanel()
    await (wrapper.vm as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()

    // Bind accounts dialog flags 9109 (rate 2.2 > group rate 1.5) with loss warning badge, not 9101 (1.25 <= 1.5)
    await wrapper.get('[data-testid="bind-self-operated-group-accounts-8101"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="bind-account-loss-warning-9109"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="bind-account-loss-warning-9101"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="bind-accounts-loss-summary"]').exists()).toBe(false)

    // Selecting expensive account 9109 displays summary warning alert
    await wrapper.get('[data-testid="bind-account-checkbox-9109"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="bind-accounts-loss-summary"]').exists()).toBe(true)
    await wrapper.get('[data-testid="base-dialog-close"]').trigger('click')
    await flushPromises()

    // Group modal "Configure Time Pricing" button switches to Channels subtab
    await wrapper.get('[data-testid="open-create-self-operated-group-btn"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="group-modal-goto-channels-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="subsite-channels-panel-stub"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('reuses main-site AccountCapacityCell, AccountGroupsCell, and AccountStatusIndicator while omitting main-site-only columns', async () => {
    const wrapper = mountPanel()
    await (wrapper.vm as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()

    await wrapper.get('[data-testid="self-operated-subtab-accounts"]').trigger('click')
    await flushPromises()

    const table = wrapper.findComponent({ name: 'DataTable' })
    const columnKeys = (table.props('columns') as Array<{ key: string }>).map((c) => c.key)
    expect(columnKeys).not.toContain('proxy')
    expect(columnKeys).not.toContain('account_stats_cost')
    expect(columnKeys).not.toContain('today_stats')

    expect(wrapper.get('[data-testid="account-capacity-cell-9101"]').text()).toBe('10')
    expect(wrapper.get('[data-testid="self-operated-account-priority-9101"]').text()).toContain('P50')
    expect(wrapper.get('[data-testid="account-status-indicator-9101"]').text()).toBe('active')
    expect(wrapper.get('[data-testid="account-groups-cell"]').text()).toContain('Self Claude')
    wrapper.unmount()
  })

  it('shows the upstream balance column for owned self-operated accounts and refreshes it through the owned probe route', async () => {
    apiMock.probeSelfOperatedUpstreamBilling.mockResolvedValue({ account_id: 9301 })
    apiMock.listSelfOperatedAccounts.mockResolvedValue({
      items: [
        {
          id: 9301,
          name: 'Balance Pool',
          platform: 'openai',
          type: 'apikey',
          status: 'active',
          schedulable: true,
          concurrency: 2,
          priority: 50,
          rate_multiplier: 1,
          extra: {
            upstream_billing_probe: {
              status: 'ok',
              last_attempt_at: '2026-12-01T00:00:00Z',
              next_probe_at: '2026-12-01T00:10:00Z',
              balance: { status: 'ok', data: { remaining: 12.5 }, last_attempt_at: '2026-12-01T00:00:00Z' },
            },
          },
          account_groups: [],
          group_ids: [],
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-01T00:00:00Z',
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    const wrapper = mountPanel()
    await (wrapper.vm as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()
    await wrapper.get('[data-testid="self-operated-subtab-accounts"]').trigger('click')
    await flushPromises()

    const table = wrapper.findComponent({ name: 'DataTable' })
    const columnKeys = (table.props('columns') as Array<{ key: string }>).map((c) => c.key)
    expect(columnKeys).toContain('upstream_balance')
    expect(columnKeys.indexOf('upstream_balance')).toBe(columnKeys.indexOf('upstream_billing') + 1)

    const cell = wrapper.get('[data-testid="probe-balance-9301"]')
    expect(cell.attributes('data-remaining')).toBe('12.5')
    expect(cell.attributes('data-read-only')).toBe('false')
    await cell.trigger('click')
    await flushPromises()
    expect(apiMock.probeSelfOperatedUpstreamBilling).toHaveBeenCalledWith(9301, undefined)
    wrapper.unmount()
  })

  it('renders real AccountCapacityCell with unknown usage (—/limit) when current_concurrency is absent instead of 0', async () => {
    apiMock.listSelfOperatedAccounts.mockResolvedValueOnce({
      items: [
        {
          id: 9201,
          name: 'No Live Concurrency Key',
          platform: 'anthropic',
          type: 'apikey',
          status: 'active',
          schedulable: true,
          concurrency: 12,
          priority: 40,
          rate_multiplier: 1.2,
          group_ids: [8101],
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-01T00:00:00Z',
        },
        {
          id: 9202,
          name: 'Live Concurrency Key',
          platform: 'openai',
          type: 'apikey',
          status: 'active',
          schedulable: true,
          concurrency: 10,
          current_concurrency: 3,
          priority: 30,
          rate_multiplier: 1.0,
          group_ids: [8101],
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-01T00:00:00Z',
        },
      ],
      total: 2,
      page: 1,
      page_size: 20,
      pages: 1,
    })

    const wrapper = mount(SubsiteSelfOperatedPanel, {
      global: {
        stubs: {
          DataTable: {
            name: 'DataTable',
            props: ['columns', 'data', 'loading', 'selectable', 'selectedKeys', 'rowKey'],
            template: `
              <div data-testid="datatable-real-capacity">
                <div v-for="row in data" :key="row.id" :data-testid="'acct-row-' + row.id">
                  <slot name="cell-concurrency" :row="row" />
                </div>
              </div>
            `,
          },
          UIcon: { template: '<i />' },
          UBadge: { template: '<span><slot /></span>' },
          UButton: { props: ['label'], template: '<button @click="$emit(\'click\')">{{ label }}</button>' },
          UAlert: { template: '<div />' },
          BaseDialog: { template: '<div />' },
          ConfirmDialog: { template: '<div />' },
          Pagination: { template: '<div />' },
          SearchInput: { template: '<input />' },
          Select: { template: '<div />' },
          PlatformTypeBadge: { template: '<span />' },
          EmptyState: { template: '<div />' },
          LoadingSpinner: { template: '<div />' },
          AdminRowAction: { template: '<button />' },
          AccountGroupsCell: { template: '<span />' },
          AccountStatusIndicator: { template: '<span />' },
          UpstreamBillingRateCell: { template: '<span />' },
          AccountTestModal: { template: '<div />' },
          AccountBatchTestModal: { template: '<div />' },
          SubsiteAccountModelsModal: { template: '<div />' },
          ModelWhitelistSelector: { template: '<div />' },
          ChannelManagementPanel: { template: '<div />' },
          MonitorDashboardPanel: { template: '<div />' },
        },
      },
    })

    await (wrapper.vm as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()
    await wrapper.get('[data-testid="self-operated-subtab-accounts"]').trigger('click')
    await flushPromises()

    const unknownMeter = wrapper.get('[data-testid="acct-row-9201"] [data-tone]')
    expect(unknownMeter.attributes('data-tone')).toBe('unknown')
    expect(unknownMeter.text().replace(/\s+/g, '')).toBe('—/12')
    expect(unknownMeter.text().replace(/\s+/g, '')).not.toBe('0/12')

    const liveMeter = wrapper.get('[data-testid="acct-row-9202"] [data-tone]')
    expect(liveMeter.attributes('data-tone')).toBe('active')
    expect(liveMeter.text().replace(/\s+/g, '')).toBe('3/10')

    wrapper.unmount()
  })

  it('preserves explicit 0 (free) media prices instead of sending null when saving a self-operated group', async () => {
    apiMock.createSelfOperatedGroup.mockResolvedValue({
      id: 8199,
      name: 'Free Media Group',
      platform: 'openai',
      rate_multiplier: 1,
      is_exclusive: false,
      status: 'active',
      self_operated_funding_mode: 'bonus_only',
      image_price_1k: 0,
      video_price_480p: 0,
      created_at: '2026-10-01T00:00:00Z',
      updated_at: '2026-10-01T00:00:00Z',
    })

    const wrapper = mountPanel()
    await (wrapper.vm as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()

    await wrapper.get('[data-testid="open-create-self-operated-group-btn"]').trigger('click')
    await flushPromises()

    await wrapper.get('[data-testid="self-operated-group-name-input"]').setValue('Free Media Group')
    await wrapper.get('[data-testid="self-operated-group-image-1k"]').setValue('0')
    await wrapper.get('[data-testid="self-operated-group-video-480p"]').setValue('0')
    await wrapper.get('#self-operated-group-form').trigger('submit')
    await flushPromises()

    expect(apiMock.createSelfOperatedGroup).toHaveBeenCalledWith(
      expect.objectContaining({
        name: 'Free Media Group',
        image_price_1k: 0,
        image_price_2k: null,
        image_price_4k: null,
        video_price_480p: 0,
        video_price_720p: null,
        video_price_1080p: null,
      }),
    )

    wrapper.unmount()
  })

  it('uses preview sync credentials when editing a self-operated Grok account with an unsaved new API key', async () => {
    const grokAccount = {
      id: 9301,
      name: 'Grok Self-Op',
      platform: 'grok',
      type: 'apikey',
      credentials: {
        base_url: 'https://relay.example.test',
        model_mapping: { 'glm-5.3-flash': 'glm-5.3-flash' },
      },
      concurrency: 10,
      priority: 50,
      rate_multiplier: 1,
      status: 'active',
      schedulable: true,
      group_ids: [],
      created_at: '2026-10-01T00:00:00Z',
      updated_at: '2026-10-01T00:00:00Z',
    }
    apiMock.listSelfOperatedAccounts.mockResolvedValue({
      items: [grokAccount],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    apiMock.syncSelfOperatedAccountModelsPreview.mockResolvedValue({
      models: ['grok-4.7', 'grok-4.7-build-fast'],
    })

    const wrapper = mountPanel()
    await (wrapper.vm as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()

    await wrapper.get('[data-testid="self-operated-subtab-accounts"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="edit-self-operated-account-9301"]').trigger('click')
    await flushPromises()

    // Enter a new unsaved API key and click sync -> must hit preview endpoint with new key, not saved DB account 9301
    await wrapper.get('[data-testid="self-operated-account-apikey-input"]').setValue('test-new-grok-key-001')
    await flushPromises()

    const selector = wrapper.findComponent({ name: 'ModelWhitelistSelector' })
    expect(selector.exists()).toBe(true)
    expect(selector.props('accountId')).toBeUndefined()
    expect(selector.props('syncCredentials')).toEqual({
      platform: 'grok',
      type: 'apikey',
      api_key: 'test-new-grok-key-001',
      base_url: 'https://relay.example.test',
    })

    // Clearing the new key and changing Base URL blocks stale sync until key is re-entered
    await wrapper.get('[data-testid="self-operated-account-apikey-input"]').setValue('')
    await wrapper.get('[data-testid="self-operated-account-baseurl-input"]').setValue('https://other.example.test')
    await flushPromises()
    expect(selector.props('syncBlockedReason')).toBe('admin.accounts.syncUpstreamModelsReenterKeyForBaseUrl')

    wrapper.unmount()
  })

  it('displays upstream balance alert table badges and saves upstream_balance_alert config on edit', async () => {
    const alertingAccount = {
      id: 9401,
      name: 'Low Balance Self-Op',
      platform: 'anthropic',
      type: 'apikey',
      credentials: { base_url: 'https://relay.example.test' },
      extra: {
        custom_base_url: 'https://relay.example.test',
        upstream_billing_probe_enabled: true,
        upstream_balance_alert: {
          enabled: true,
          threshold: 20,
          cooldown_minutes: 30,
          notify_email: true,
          notify_bark: true,
          custom_emails: ['owner@example.test'],
        },
        upstream_balance_alert_state: {
          alerting: true,
          last_balance: 6.5,
          unit: 'USD',
          last_notified_at: '2026-12-06T09:00:00Z',
        },
      },
      concurrency: 10,
      priority: 50,
      rate_multiplier: 1,
      status: 'active',
      schedulable: true,
      group_ids: [],
      created_at: '2026-10-01T00:00:00Z',
      updated_at: '2026-10-01T00:00:00Z',
    }
    const armedAccount = {
      ...alertingAccount,
      id: 9402,
      name: 'Armed Self-Op',
      extra: {
        upstream_billing_probe_enabled: true,
        upstream_balance_alert: {
          enabled: true,
          threshold: 50,
          cooldown_minutes: 60,
          notify_email: true,
          notify_bark: true,
        },
      },
    }
    apiMock.listSelfOperatedAccounts.mockResolvedValue({
      items: [alertingAccount, armedAccount],
      total: 2,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    apiMock.updateSelfOperatedAccount.mockResolvedValue(alertingAccount)

    const wrapper = mountPanel()
    await (wrapper.vm as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()
    await wrapper.get('[data-testid="self-operated-subtab-accounts"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="self-operated-account-balance-alerting-9401"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="self-operated-account-balance-alert-badge-9402"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="self-operated-account-balance-alert-badge-9402"]').text()).toContain('$50')

    // Open edit dialog and submit -> preserves custom_base_url, sends normalized upstream_balance_alert, omits state
    await wrapper.get('[data-testid="edit-self-operated-account-9401"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="upstream-balance-alert-card"]').exists()).toBe(true)

    await wrapper.get('form#self-operated-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(apiMock.updateSelfOperatedAccount).toHaveBeenCalledTimes(1)
    const sentPayload = apiMock.updateSelfOperatedAccount.mock.calls[0]?.[1]
    expect(sentPayload?.extra?.custom_base_url).toBe('https://relay.example.test')
    expect(sentPayload?.extra?.upstream_balance_alert).toEqual({
      enabled: true,
      threshold: 20,
      cooldown_minutes: 30,
      notify_email: true,
      notify_bark: true,
      custom_emails: ['owner@example.test'],
    })
    expect(sentPayload?.extra?.upstream_balance_alert_state).toBeUndefined()
    wrapper.unmount()
  })

  it('uses live probe unit on armed badge and refreshes balance_alert_state during background polling', async () => {
    vi.useFakeTimers()
    try {
      const cnyArmedAccount = {
        id: 9410,
        name: 'CNY Armed Self-Op',
        platform: 'anthropic',
        type: 'apikey',
        credentials: { base_url: 'https://cny-relay.example.test' },
        extra: {
          upstream_billing_probe_enabled: true,
          upstream_billing_probe: {
            status: 'ok',
            last_attempt_at: '2026-12-06T10:00:00Z',
            next_probe_at: '2026-12-06T10:30:00Z',
            balance: {
              status: 'ok',
              last_attempt_at: '2026-12-06T10:00:00Z',
              data: { remaining: 80, unit: 'CNY' },
            },
          },
          upstream_balance_alert: {
            enabled: true,
            threshold: 50,
            cooldown_minutes: 60,
            notify_email: true,
            notify_bark: true,
          },
        },
        concurrency: 10,
        priority: 50,
        rate_multiplier: 1,
        status: 'active',
        schedulable: true,
        group_ids: [],
        created_at: '2026-10-01T00:00:00Z',
        updated_at: '2026-10-01T00:00:00Z',
      }
      apiMock.listSelfOperatedAccounts.mockResolvedValue({
        items: [cnyArmedAccount],
        total: 1,
        page: 1,
        page_size: 20,
        pages: 1,
      })
      apiMock.getSelfOperatedUpstreamBillingRatesWithEtag
        .mockResolvedValueOnce({
          notModified: false,
          etag: '"poll-alerting"',
          data: {
            total: 1,
            page: 1,
            page_size: 20,
            items: [
              {
                account_id: 9410,
                snapshot: cnyArmedAccount.extra.upstream_billing_probe,
                balance_alert_state: {
                  alerting: true,
                  last_balance: 12,
                  unit: 'CNY',
                  last_notified_at: '2026-12-06T10:05:00Z',
                },
              },
            ],
          },
        })
        .mockResolvedValueOnce({
          notModified: false,
          etag: '"poll-recovered"',
          data: {
            total: 1,
            page: 1,
            page_size: 20,
            items: [
              {
                account_id: 9410,
                snapshot: cnyArmedAccount.extra.upstream_billing_probe,
                balance_alert_state: {
                  alerting: false,
                  last_balance: 95,
                  unit: 'CNY',
                  last_recovered_at: '2026-12-06T10:10:00Z',
                },
              },
            ],
          },
        })

      const wrapper = mountPanel()
      await (wrapper.vm as { ensureLoaded: () => Promise<void> }).ensureLoaded()
      await flushPromises()
      await wrapper.get('[data-testid="self-operated-subtab-accounts"]').trigger('click')
      await flushPromises()

      // Before any alert state exists, armed badge must format threshold with probe unit (CNY -> ¥50).
      expect(wrapper.get('[data-testid="self-operated-account-balance-alert-badge-9410"]').text()).toContain('¥50')
      expect(wrapper.find('[data-testid="self-operated-account-balance-alerting-9410"]').exists()).toBe(false)

      // Poll #1 delivers balance_alert_state.alerting=true -> switches to alerting badge without reloading accounts.
      await vi.advanceTimersByTimeAsync(30_000)
      await flushPromises()
      expect(wrapper.find('[data-testid="self-operated-account-balance-alerting-9410"]').exists()).toBe(true)
      expect(wrapper.find('[data-testid="self-operated-account-balance-alert-badge-9410"]').exists()).toBe(false)

      // Poll #2 delivers balance_alert_state.alerting=false -> returns to armed badge (¥50).
      await vi.advanceTimersByTimeAsync(30_000)
      await flushPromises()
      expect(wrapper.find('[data-testid="self-operated-account-balance-alerting-9410"]').exists()).toBe(false)
      expect(wrapper.get('[data-testid="self-operated-account-balance-alert-badge-9410"]').text()).toContain('¥50')
      wrapper.unmount()
    } finally {
      vi.useRealTimers()
    }
  })
})
