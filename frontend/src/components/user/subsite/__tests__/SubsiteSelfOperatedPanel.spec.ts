import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import SubsiteSelfOperatedPanel from '../SubsiteSelfOperatedPanel.vue'

const {
  apiMock,
  showSuccessMock,
  showErrorMock,
  showWarningMock,
  copyToClipboardMock,
  accountsTabRefreshMock,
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
    listSelfOperatedChannels: vi.fn(),
    getSelfOperatedChannel: vi.fn(),
    createSelfOperatedChannel: vi.fn(),
    updateSelfOperatedChannel: vi.fn(),
    duplicateSelfOperatedChannel: vi.fn(),
    batchSelfOperatedChannels: vi.fn(),
    deleteSelfOperatedChannel: vi.fn(),
    getSelfOperatedChannelModelPricing: vi.fn(),
    syncSelfOperatedChannelPricingModels: vi.fn(),
    syncSelfOperatedChannelUpstreamTimePricing: vi.fn(),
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
  accountsTabRefreshMock: vi.fn().mockResolvedValue(undefined),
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
                <slot name="cell-platform" :row="row" />
                <slot name="cell-funding_mode" :row="row" />
                <slot name="cell-rate_multiplier" :row="row" />
                <slot name="cell-accounts" :row="row" />
                <slot name="cell-status" :row="row" />
                <slot name="cell-actions" :row="row" />
              </div>
            </div>
          `,
        },
        SubsiteSelfOperatedAccountsTab: {
          name: 'SubsiteSelfOperatedAccountsTab',
          props: ['readOnly', 'groups', 'groupsTotal'],
          emits: ['accounts-mutated'],
          methods: {
            refresh: accountsTabRefreshMock,
            ensureLoaded: accountsTabRefreshMock,
          },
          template: `
            <div data-testid="subsite-accounts-tab-stub" :data-groups-count="groups?.length || 0" :data-read-only="String(Boolean(readOnly))">
              <button type="button" data-testid="emit-accounts-mutated" @click="$emit('accounts-mutated')">mutated</button>
            </div>
          `,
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
        Select: {
          props: ['modelValue', 'options', 'disabled'],
          emits: ['update:modelValue'],
          template: '<div />',
        },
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
    apiMock.duplicateSelfOperatedGroup.mockResolvedValue({ id: 8102, name: 'Self Claude (Copy)' })
    apiMock.batchSelfOperatedGroups.mockResolvedValue({
      total: 1,
      success_count: 1,
      failed_count: 0,
      success_ids: [8101],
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

  it('supports groups copy/duplicate/batch and delegates Subtab B accounts, channels, and monitor cleanly', async () => {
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

    // Subtab B delegates to SubsiteSelfOperatedAccountsTab
    await wrapper.get('[data-testid="self-operated-subtab-accounts"]').trigger('click')
    await flushPromises()
    const accountsTab = wrapper.get('[data-testid="subsite-accounts-tab-stub"]')
    expect(accountsTab.attributes('data-groups-count')).toBe('1')
    expect(accountsTab.attributes('data-read-only')).toBe('false')
    await (wrapper.vm as { refresh: () => Promise<void> }).refresh()
    expect(accountsTabRefreshMock).toHaveBeenCalledTimes(1)

    const prevGroupCalls = apiMock.listSelfOperatedGroups.mock.calls.length
    await wrapper.get('[data-testid="emit-accounts-mutated"]').trigger('click')
    await flushPromises()
    expect(apiMock.listSelfOperatedGroups.mock.calls.length).toBe(prevGroupCalls + 1)

    // Subtab C Channels adapter isolation flags & refresh()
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

    // Subtab D Monitor scope, customer visibility toggle, refresh(), & empty-action back to groups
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

    await wrapper.get('[data-testid="self-operated-subtab-monitor"]').trigger('click')
    await flushPromises()
    expect(apiMock.getBrand).toHaveBeenCalledTimes(1)

    const toggle = wrapper.get('[data-testid="self-operated-monitor-customer-visible-switch"]')
    expect(toggle.attributes('aria-checked')).toBe('true')
    await toggle.trigger('click')
    await flushPromises()
    expect(apiMock.updateBrand).toHaveBeenCalledWith({ show_self_operated_monitor: false })
    expect(toggle.attributes('aria-checked')).toBe('false')

    resolveDelayedBrand({ show_self_operated_monitor: true })
    await flushPromises()
    expect(toggle.attributes('aria-checked')).toBe('false')

    wrapper.unmount()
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

    rejectGroupA(new Error('stale Group A error'))
    await flushPromises()
    expect(showErrorMock).not.toHaveBeenCalled()
    expect((wrapper.get('[data-testid="self-operated-bind-accounts-save-btn"]').element as HTMLButtonElement).disabled).toBe(false)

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

  it('tracks duplicate requests per group row with a Set so parallel rows run independently', async () => {
    let resolveDupGroupA!: (value: unknown) => void
    let resolveDupGroupB!: (value: unknown) => void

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

    const wrapper = mountPanel()
    await (wrapper.vm as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()

    const dupGroupA = wrapper.get('[data-testid="duplicate-self-operated-group-8101"]')
    const dupGroupB = wrapper.get('[data-testid="duplicate-self-operated-group-8102"]')

    await dupGroupA.trigger('click')
    await dupGroupB.trigger('click')
    await dupGroupA.trigger('click')
    expect(apiMock.duplicateSelfOperatedGroup).toHaveBeenCalledTimes(2)
    expect(apiMock.duplicateSelfOperatedGroup.mock.calls.map((c) => c[0])).toEqual([8101, 8102])
    expect((dupGroupA.element as HTMLButtonElement).disabled).toBe(true)
    expect((dupGroupB.element as HTMLButtonElement).disabled).toBe(true)

    resolveDupGroupB({ id: 8202, name: 'Group B Copy' })
    await flushPromises()
    expect((wrapper.get('[data-testid="duplicate-self-operated-group-8102"]').element as HTMLButtonElement).disabled).toBe(false)
    expect((wrapper.get('[data-testid="duplicate-self-operated-group-8101"]').element as HTMLButtonElement).disabled).toBe(true)

    resolveDupGroupA({ id: 8201, name: 'Group A Copy' })
    await flushPromises()
    expect((wrapper.get('[data-testid="duplicate-self-operated-group-8101"]').element as HTMLButtonElement).disabled).toBe(false)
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

    await wrapper.get('[data-testid="bind-self-operated-group-accounts-8101"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="bind-account-loss-warning-9109"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="bind-account-loss-warning-9101"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="bind-accounts-loss-summary"]').exists()).toBe(false)

    await wrapper.get('[data-testid="bind-account-checkbox-9109"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="bind-accounts-loss-summary"]').exists()).toBe(true)
    await wrapper.get('[data-testid="base-dialog-close"]').trigger('click')
    await flushPromises()

    await wrapper.get('[data-testid="open-create-self-operated-group-btn"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="group-modal-goto-channels-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="subsite-channels-panel-stub"]').exists()).toBe(true)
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

  it('sends empty string instead of null when clearing a self-operated group description', async () => {
    apiMock.listSelfOperatedGroups.mockResolvedValue({
      items: [
        {
          id: 8105,
          name: 'Self Op Group',
          description: 'Old self description',
          platform: 'anthropic',
          rate_multiplier: 1.2,
          is_exclusive: false,
          status: 'active',
          self_operated_funding_mode: 'bonus_only',
          account_count: 0,
          active_account_count: 0,
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-01T00:00:00Z',
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    apiMock.updateSelfOperatedGroup.mockResolvedValue({
      id: 8105,
      name: 'Self Op Group',
      description: '',
      platform: 'anthropic',
      rate_multiplier: 1.2,
      is_exclusive: false,
      status: 'active',
      self_operated_funding_mode: 'bonus_only',
      created_at: '2026-10-01T00:00:00Z',
      updated_at: '2026-10-02T00:00:00Z',
    })

    const wrapper = mountPanel()
    await (wrapper.vm as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()

    await wrapper.get('[data-testid="edit-self-operated-group-8105"]').trigger('click')
    await flushPromises()
    const descInput = wrapper.get('[data-testid="self-operated-group-description-input"]')
    expect((descInput.element as HTMLTextAreaElement).value).toBe('Old self description')
    await descInput.setValue('   ')
    await wrapper.get('#self-operated-group-form').trigger('submit')
    await flushPromises()

    expect(apiMock.updateSelfOperatedGroup).toHaveBeenCalledWith(
      8105,
      expect.objectContaining({
        name: 'Self Op Group',
        description: '',
      }),
    )

    wrapper.unmount()
  })

  it('creates self-operated group with Chinese name and image generation config without breaking IME spaces', async () => {
    apiMock.createSelfOperatedGroup.mockResolvedValue({
      id: 8199,
      name: '「自营」中文 生图分组',
      platform: 'gemini',
      rate_multiplier: 1.5,
      is_exclusive: false,
      status: 'active',
      self_operated_funding_mode: 'bonus_only',
      allow_image_generation: true,
      allow_batch_image_generation: true,
      image_rate_independent: true,
      image_rate_multiplier: 2.2,
      account_count: 0,
      active_account_count: 0,
      created_at: '2026-10-01T00:00:00Z',
      updated_at: '2026-10-01T00:00:00Z',
    })

    const wrapper = mountPanel()
    await (wrapper.vm as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()

    await wrapper.get('[data-testid="open-create-self-operated-group-btn"]').trigger('click')
    await flushPromises()

    const nameInput = wrapper.get('[data-testid="self-operated-group-name-input"]')
    // Trailing space during Chinese IME composition is preserved in the live input (trimmed only on submit)
    await nameInput.setValue('「自营」中文 生图分组 ')
    expect((nameInput.element as HTMLInputElement).value).toBe('「自营」中文 生图分组 ')

    wrapper.getComponent('[data-testid="self-operated-group-platform-select"]').vm.$emit('update:modelValue', 'gemini')
    await flushPromises()
    await wrapper.get('[data-testid="self-operated-group-rate-input"]').setValue('1.5')
    await wrapper.get('[data-testid="self-operated-group-allow-image-switch"]').trigger('click')
    await wrapper.get('[data-testid="self-operated-group-allow-batch-image-switch"]').trigger('click')
    await wrapper.get('[data-testid="self-operated-group-image-rate-independent-switch"]').trigger('click')
    await wrapper.get('[data-testid="self-operated-group-image-rate-multiplier-input"]').setValue('2.2')

    await wrapper.get('#self-operated-group-form').trigger('submit')
    await flushPromises()

    expect(apiMock.createSelfOperatedGroup).toHaveBeenCalledWith(
      expect.objectContaining({
        name: '「自营」中文 生图分组',
        platform: 'gemini',
        rate_multiplier: 1.5,
        allow_image_generation: true,
        allow_batch_image_generation: true,
        image_rate_independent: true,
        image_rate_multiplier: 2.2,
      }),
    )

    wrapper.unmount()
  })

  it('keeps self-operated group rate as a string draft so Backspace does not snap to 0', async () => {
    apiMock.createSelfOperatedGroup.mockResolvedValue({
      id: 902,
      subsite_id: 101,
      name: 'DecimalRateGroup',
      description: '',
      platform: 'anthropic',
      rate_multiplier: 0.09,
      is_exclusive: false,
      status: 'active',
      self_operated_funding_mode: 'bonus_only',
      account_count: 0,
      active_account_count: 0,
      created_at: '2026-10-01T00:00:00Z',
      updated_at: '2026-10-01T00:00:00Z',
    })

    const wrapper = mountPanel()
    await (wrapper.vm as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()

    await wrapper.get('[data-testid="open-create-self-operated-group-btn"]').trigger('click')
    await flushPromises()

    await wrapper.get('[data-testid="self-operated-group-name-input"]').setValue('DecimalRateGroup')
    const rateInput = wrapper.get('[data-testid="self-operated-group-rate-input"]')
    const rateEl = rateInput.element as HTMLInputElement
    expect(rateEl.getAttribute('type')).toBe('text')
    expect(rateEl.getAttribute('inputmode')).toBe('decimal')

    // Clearing via Backspace leaves empty draft (never snaps to "0"), shows error and disables save
    await rateInput.setValue('0.0')
    await flushPromises()
    expect(rateEl.value).toBe('0.0')
    expect(wrapper.find('[data-testid="self-operated-group-rate-error"]').exists()).toBe(true)
    expect((wrapper.get('[data-testid="self-operated-group-save-btn"]').element as HTMLButtonElement).disabled).toBe(true)

    await rateInput.setValue('')
    await flushPromises()
    expect(rateEl.value).toBe('')
    expect(wrapper.find('[data-testid="self-operated-group-rate-error"]').exists()).toBe(true)
    expect((wrapper.get('[data-testid="self-operated-group-save-btn"]').element as HTMLButtonElement).disabled).toBe(true)

    await rateInput.setValue('0.09')
    await flushPromises()
    expect(wrapper.find('[data-testid="self-operated-group-rate-error"]').exists()).toBe(false)
    expect((wrapper.get('[data-testid="self-operated-group-save-btn"]').element as HTMLButtonElement).disabled).toBe(false)

    await wrapper.get('#self-operated-group-form').trigger('submit')
    await flushPromises()
    expect(apiMock.createSelfOperatedGroup).toHaveBeenCalledWith(
      expect.objectContaining({
        name: 'DecimalRateGroup',
        rate_multiplier: 0.09,
        long_context_pricing_enabled: false,
      }),
    )

    wrapper.unmount()
  })

  it('toggles long_context_pricing_enabled on create and hydrates it on edit', async () => {
    apiMock.createSelfOperatedGroup.mockResolvedValue({
      id: 8301,
      name: 'LongCtxGroup',
      platform: 'anthropic',
      rate_multiplier: 1,
      is_exclusive: false,
      status: 'active',
      long_context_pricing_enabled: true,
      self_operated_funding_mode: 'bonus_only',
      account_count: 0,
      active_account_count: 0,
      created_at: '2026-12-11T00:00:00Z',
      updated_at: '2026-12-11T00:00:00Z',
    })
    apiMock.updateSelfOperatedGroup.mockResolvedValue({
      id: 8101,
      name: 'Self Claude',
      platform: 'anthropic',
      rate_multiplier: 1.5,
      is_exclusive: false,
      status: 'active',
      long_context_pricing_enabled: false,
      self_operated_funding_mode: 'bonus_only',
      account_count: 1,
      active_account_count: 1,
      created_at: '2026-12-11T00:00:00Z',
      updated_at: '2026-12-11T00:00:00Z',
    })
    apiMock.listSelfOperatedGroups.mockResolvedValue({
      items: [
        {
          id: 8101,
          name: 'Self Claude',
          platform: 'anthropic',
          rate_multiplier: 1.5,
          is_exclusive: false,
          status: 'active',
          long_context_pricing_enabled: true,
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

    const wrapper = mountPanel()
    await (wrapper.vm as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()

    // Create with checkbox checked -> submits long_context_pricing_enabled: true
    await wrapper.get('[data-testid="open-create-self-operated-group-btn"]').trigger('click')
    await flushPromises()
    const checkboxBtn = wrapper.get('[data-testid="self-operated-group-long-context-checkbox"]')
    expect(checkboxBtn.attributes('aria-checked')).toBe('false')
    await wrapper.get('[data-testid="self-operated-group-name-input"]').setValue('LongCtxGroup')
    await checkboxBtn.trigger('click')
    await flushPromises()
    expect(checkboxBtn.attributes('aria-checked')).toBe('true')
    await wrapper.get('#self-operated-group-form').trigger('submit')
    await flushPromises()
    expect(apiMock.createSelfOperatedGroup).toHaveBeenCalledWith(
      expect.objectContaining({
        name: 'LongCtxGroup',
        long_context_pricing_enabled: true,
      }),
    )

    // Edit existing group with long_context_pricing_enabled=true -> hydrated as checked, unchecking submits false
    await wrapper.get('[data-testid="edit-self-operated-group-8101"]').trigger('click')
    await flushPromises()
    const editCheckboxBtn = wrapper.get('[data-testid="self-operated-group-long-context-checkbox"]')
    expect(editCheckboxBtn.attributes('aria-checked')).toBe('true')
    await editCheckboxBtn.trigger('click')
    await flushPromises()
    expect(editCheckboxBtn.attributes('aria-checked')).toBe('false')
    await wrapper.get('#self-operated-group-form').trigger('submit')
    await flushPromises()
    expect(apiMock.updateSelfOperatedGroup).toHaveBeenCalledWith(
      8101,
      expect.objectContaining({
        long_context_pricing_enabled: false,
      }),
    )

    wrapper.unmount()
  })

  it('toggles auto_priority_by_rate_enabled on create and hydrates it on edit', async () => {
    apiMock.createSelfOperatedGroup.mockResolvedValue({
      id: 8302,
      name: 'AutoPrioGroup',
      platform: 'anthropic',
      rate_multiplier: 1,
      is_exclusive: false,
      status: 'active',
      auto_priority_by_rate_enabled: true,
      self_operated_funding_mode: 'bonus_only',
      account_count: 0,
      active_account_count: 0,
      created_at: '2026-12-17T00:00:00Z',
      updated_at: '2026-12-17T00:00:00Z',
    })
    apiMock.updateSelfOperatedGroup.mockResolvedValue({
      id: 8101,
      name: 'Self Claude',
      platform: 'anthropic',
      rate_multiplier: 1.5,
      is_exclusive: false,
      status: 'active',
      auto_priority_by_rate_enabled: false,
      self_operated_funding_mode: 'bonus_only',
      account_count: 1,
      active_account_count: 1,
      created_at: '2026-12-17T00:00:00Z',
      updated_at: '2026-12-17T00:00:00Z',
    })
    apiMock.listSelfOperatedGroups.mockResolvedValue({
      items: [
        {
          id: 8101,
          name: 'Self Claude',
          platform: 'anthropic',
          rate_multiplier: 1.5,
          is_exclusive: false,
          status: 'active',
          auto_priority_by_rate_enabled: true,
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

    const wrapper = mountPanel()
    await (wrapper.vm as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()

    // Create defaults to false, toggling on displays shared warning and submits true
    await wrapper.get('[data-testid="open-create-self-operated-group-btn"]').trigger('click')
    await flushPromises()
    const createSwitch = wrapper.get('[data-testid="self-operated-group-auto-priority-switch"]')
    expect(createSwitch.attributes('aria-checked')).toBe('false')
    expect(wrapper.find('[data-testid="self-operated-group-auto-priority-warning"]').exists()).toBe(false)
    await wrapper.get('[data-testid="self-operated-group-name-input"]').setValue('AutoPrioGroup')
    await createSwitch.trigger('click')
    await flushPromises()
    expect(createSwitch.attributes('aria-checked')).toBe('true')
    expect(wrapper.find('[data-testid="self-operated-group-auto-priority-warning"]').exists()).toBe(true)
    await wrapper.get('#self-operated-group-form').trigger('submit')
    await flushPromises()
    expect(apiMock.createSelfOperatedGroup).toHaveBeenCalledWith(
      expect.objectContaining({
        name: 'AutoPrioGroup',
        auto_priority_by_rate_enabled: true,
      }),
    )

    // Edit hydrates true, toggling off submits false
    await wrapper.get('[data-testid="edit-self-operated-group-8101"]').trigger('click')
    await flushPromises()
    const editSwitch = wrapper.get('[data-testid="self-operated-group-auto-priority-switch"]')
    expect(editSwitch.attributes('aria-checked')).toBe('true')
    await editSwitch.trigger('click')
    await flushPromises()
    expect(editSwitch.attributes('aria-checked')).toBe('false')
    await wrapper.get('#self-operated-group-form').trigger('submit')
    await flushPromises()
    expect(apiMock.updateSelfOperatedGroup).toHaveBeenCalledWith(
      8101,
      expect.objectContaining({
        auto_priority_by_rate_enabled: false,
      }),
    )

    wrapper.unmount()
  })

  it('toggles cross_protocol_conversion_enabled and openai-only allow_messages_dispatch on create and edit', async () => {
    apiMock.createSelfOperatedGroup.mockResolvedValue({
      id: 8303,
      name: 'ProtocolGroup',
      platform: 'openai',
      rate_multiplier: 1,
      is_exclusive: false,
      status: 'active',
      cross_protocol_conversion_enabled: true,
      allow_messages_dispatch: true,
      self_operated_funding_mode: 'bonus_only',
      account_count: 0,
      active_account_count: 0,
      created_at: '2026-12-18T00:00:00Z',
      updated_at: '2026-12-18T00:00:00Z',
    })
    apiMock.updateSelfOperatedGroup.mockResolvedValue({
      id: 8103,
      name: 'Self OpenAI',
      platform: 'openai',
      rate_multiplier: 1,
      is_exclusive: false,
      status: 'active',
      cross_protocol_conversion_enabled: false,
      allow_messages_dispatch: false,
      self_operated_funding_mode: 'bonus_only',
      account_count: 0,
      active_account_count: 0,
      created_at: '2026-12-18T00:00:00Z',
      updated_at: '2026-12-18T00:00:00Z',
    })
    apiMock.listSelfOperatedGroups.mockResolvedValue({
      items: [
        {
          id: 8103,
          name: 'Self OpenAI',
          platform: 'openai',
          rate_multiplier: 1,
          is_exclusive: false,
          status: 'active',
          cross_protocol_conversion_enabled: true,
          allow_messages_dispatch: true,
          self_operated_funding_mode: 'bonus_only',
          account_count: 0,
          active_account_count: 0,
          created_at: '2026-12-18T00:00:00Z',
          updated_at: '2026-12-18T00:00:00Z',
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

    // Create: cross-protocol defaults off; messages dispatch only appears for OpenAI.
    await wrapper.get('[data-testid="open-create-self-operated-group-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="self-operated-group-allow-messages-dispatch-switch"]').exists()).toBe(false)
    const createCrossSwitch = wrapper.get('[data-testid="self-operated-group-cross-protocol-switch"]')
    expect(createCrossSwitch.attributes('aria-checked')).toBe('false')
    await wrapper.get('[data-testid="self-operated-group-name-input"]').setValue('ProtocolGroup')
    wrapper
      .getComponent('[data-testid="self-operated-group-platform-select"]')
      .vm.$emit('update:modelValue', 'openai')
    await flushPromises()
    const createDispatchSwitch = wrapper.get('[data-testid="self-operated-group-allow-messages-dispatch-switch"]')
    expect(createDispatchSwitch.attributes('aria-checked')).toBe('false')
    await createCrossSwitch.trigger('click')
    await createDispatchSwitch.trigger('click')
    await flushPromises()
    expect(createCrossSwitch.attributes('aria-checked')).toBe('true')
    expect(createDispatchSwitch.attributes('aria-checked')).toBe('true')
    await wrapper.get('#self-operated-group-form').trigger('submit')
    await flushPromises()
    expect(apiMock.createSelfOperatedGroup).toHaveBeenCalledWith(
      expect.objectContaining({
        name: 'ProtocolGroup',
        platform: 'openai',
        cross_protocol_conversion_enabled: true,
        allow_messages_dispatch: true,
      }),
    )

    // Edit: hydrates both toggles and submits disabled values.
    await wrapper.get('[data-testid="edit-self-operated-group-8103"]').trigger('click')
    await flushPromises()
    const editCrossSwitch = wrapper.get('[data-testid="self-operated-group-cross-protocol-switch"]')
    const editDispatchSwitch = wrapper.get('[data-testid="self-operated-group-allow-messages-dispatch-switch"]')
    expect(editCrossSwitch.attributes('aria-checked')).toBe('true')
    expect(editDispatchSwitch.attributes('aria-checked')).toBe('true')
    await editCrossSwitch.trigger('click')
    await editDispatchSwitch.trigger('click')
    await flushPromises()
    expect(editCrossSwitch.attributes('aria-checked')).toBe('false')
    expect(editDispatchSwitch.attributes('aria-checked')).toBe('false')
    await wrapper.get('#self-operated-group-form').trigger('submit')
    await flushPromises()
    expect(apiMock.updateSelfOperatedGroup).toHaveBeenCalledWith(
      8103,
      expect.objectContaining({
        cross_protocol_conversion_enabled: false,
        allow_messages_dispatch: false,
      }),
    )

    wrapper.unmount()
  })

  it('clears allow_messages_dispatch when switching platform from openai to deepseek', async () => {
    apiMock.createSelfOperatedGroup.mockResolvedValue({
      id: 8304,
      name: 'DeepSeekGroup',
      platform: 'deepseek',
      rate_multiplier: 1,
      is_exclusive: false,
      status: 'active',
      cross_protocol_conversion_enabled: false,
      allow_messages_dispatch: false,
      self_operated_funding_mode: 'bonus_only',
      account_count: 0,
      active_account_count: 0,
      created_at: '2026-12-19T00:00:00Z',
      updated_at: '2026-12-19T00:00:00Z',
    })

    const wrapper = mountPanel()
    await (wrapper.vm as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()

    await wrapper.get('[data-testid="open-create-self-operated-group-btn"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="self-operated-group-name-input"]').setValue('DeepSeekGroup')

    const platformSelect = wrapper.getComponent('[data-testid="self-operated-group-platform-select"]')
    platformSelect.vm.$emit('update:modelValue', 'openai')
    await flushPromises()

    const dispatchSwitch = wrapper.get('[data-testid="self-operated-group-allow-messages-dispatch-switch"]')
    expect(dispatchSwitch.attributes('aria-label')).toBe(
      'subsiteAdmin.selfOperated.groups.allowMessagesDispatchLabel',
    )
    expect(dispatchSwitch.attributes('aria-checked')).toBe('false')
    await dispatchSwitch.trigger('click')
    await flushPromises()
    expect(dispatchSwitch.attributes('aria-checked')).toBe('true')

    // Switching openai -> deepseek hides and clears allow_messages_dispatch.
    platformSelect.vm.$emit('update:modelValue', 'deepseek')
    await flushPromises()
    expect(wrapper.find('[data-testid="self-operated-group-allow-messages-dispatch-switch"]').exists()).toBe(false)

    // Returning to openai confirms the reactive flag was actually cleared (not only hidden by v-if).
    platformSelect.vm.$emit('update:modelValue', 'openai')
    await flushPromises()
    expect(
      wrapper.get('[data-testid="self-operated-group-allow-messages-dispatch-switch"]').attributes('aria-checked'),
    ).toBe('false')

    platformSelect.vm.$emit('update:modelValue', 'deepseek')
    await flushPromises()
    await wrapper.get('#self-operated-group-form').trigger('submit')
    await flushPromises()
    expect(apiMock.createSelfOperatedGroup).toHaveBeenCalledWith(
      expect.objectContaining({
        name: 'DeepSeekGroup',
        platform: 'deepseek',
        allow_messages_dispatch: false,
      }),
    )

    wrapper.unmount()
  })

  it('emits updated when self-operated accounts or groups mutate (#1258)', async () => {
    const groupRow = {
      id: 8201,
      name: 'Self Group',
      platform: 'anthropic',
      rate_multiplier: 1.2,
      is_exclusive: false,
      status: 'active',
      self_operated_funding_mode: 'bonus_only',
      account_count: 1,
      active_account_count: 1,
      created_at: '2026-10-01T00:00:00Z',
      updated_at: '2026-10-01T00:00:00Z',
    }
    apiMock.listSelfOperatedGroups.mockResolvedValue({
      items: [groupRow],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    apiMock.toggleSelfOperatedGroupStatus.mockResolvedValue({ ...groupRow, status: 'disabled' })
    apiMock.deleteSelfOperatedGroup.mockResolvedValue(undefined)

    const wrapper = mountPanel()
    await (wrapper.vm as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()

    // 1. Account mutation from child tab bubbles up as 'updated'
    await wrapper.get('[data-testid="self-operated-subtab-accounts"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="emit-accounts-mutated"]').trigger('click')
    await flushPromises()
    expect(wrapper.emitted('updated')).toHaveLength(1)

    // 2. Group delete emits 'updated'
    await wrapper.get('[data-testid="self-operated-subtab-groups"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="delete-self-operated-group-8201"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="confirm-yes"]').trigger('click')
    await flushPromises()
    expect(apiMock.deleteSelfOperatedGroup).toHaveBeenCalledWith(8201)
    expect(wrapper.emitted('updated')).toHaveLength(2)

    wrapper.unmount()
  })

  it('creates, edits, and clears ccs_preferred_model on self-operated groups', async () => {
    apiMock.listSelfOperatedGroups.mockResolvedValue({
      items: [
        {
          id: 8301,
          name: 'Self Op Preset',
          description: '',
          ccs_preferred_model: 'claude-sonnet-5-5',
          platform: 'anthropic',
          rate_multiplier: 1.2,
          is_exclusive: false,
          status: 'active',
          self_operated_funding_mode: 'bonus_only',
          account_count: 0,
          active_account_count: 0,
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-01T00:00:00Z',
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    apiMock.createSelfOperatedGroup.mockResolvedValue({
      id: 8302,
      name: 'New Self Preset',
      ccs_preferred_model: 'claude-opus-5-5',
      platform: 'anthropic',
      rate_multiplier: 1,
      is_exclusive: false,
      status: 'active',
      self_operated_funding_mode: 'bonus_only',
      created_at: '2026-10-01T00:00:00Z',
      updated_at: '2026-10-01T00:00:00Z',
    })
    apiMock.updateSelfOperatedGroup.mockResolvedValue({
      id: 8301,
      name: 'Self Op Preset',
      ccs_preferred_model: '',
      platform: 'anthropic',
      rate_multiplier: 1.2,
      is_exclusive: false,
      status: 'active',
      self_operated_funding_mode: 'bonus_only',
      created_at: '2026-10-01T00:00:00Z',
      updated_at: '2026-10-02T00:00:00Z',
    })

    const wrapper = mountPanel()
    await (wrapper.vm as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()

    // Create with preset model
    await wrapper.get('[data-testid="open-create-self-operated-group-btn"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="self-operated-group-name-input"]').setValue('New Self Preset')
    await wrapper.get('[data-testid="self-operated-group-ccs-preferred-model-input"]').setValue('  claude-opus-5-5  ')
    await wrapper.get('#self-operated-group-form').trigger('submit')
    await flushPromises()
    expect(apiMock.createSelfOperatedGroup).toHaveBeenCalledWith(
      expect.objectContaining({
        name: 'New Self Preset',
        ccs_preferred_model: 'claude-opus-5-5',
      }),
    )

    // Edit existing preset and clear it
    await wrapper.get('[data-testid="edit-self-operated-group-8301"]').trigger('click')
    await flushPromises()
    const modelInput = wrapper.get('[data-testid="self-operated-group-ccs-preferred-model-input"]')
    expect((modelInput.element as HTMLInputElement).value).toBe('claude-sonnet-5-5')
    await modelInput.setValue('   ')
    await wrapper.get('#self-operated-group-form').trigger('submit')
    await flushPromises()
    expect(apiMock.updateSelfOperatedGroup).toHaveBeenCalledWith(
      8301,
      expect.objectContaining({
        name: 'Self Op Preset',
        ccs_preferred_model: '',
      }),
    )

    wrapper.unmount()
  })

  it('shows ccs_preferred_model badge in table, loads candidate chips and clear button only in edit mode, and guards stale listGroupModels responses', async () => {
    const groupA = {
      id: 8401,
      name: 'Self Op A',
      description: '',
      ccs_preferred_model: 'claude-sonnet-5-5',
      platform: 'anthropic',
      rate_multiplier: 1.1,
      is_exclusive: false,
      status: 'active' as const,
      self_operated_funding_mode: 'bonus_only' as const,
      account_count: 1,
      active_account_count: 1,
      created_at: '2026-10-01T00:00:00Z',
      updated_at: '2026-10-01T00:00:00Z',
    }
    const groupB = {
      id: 8402,
      name: 'Self Op B',
      description: '',
      ccs_preferred_model: '',
      platform: 'openai',
      rate_multiplier: 1.0,
      is_exclusive: false,
      status: 'active' as const,
      self_operated_funding_mode: 'balance_only' as const,
      account_count: 1,
      active_account_count: 1,
      created_at: '2026-10-01T00:00:00Z',
      updated_at: '2026-10-01T00:00:00Z',
    }
    apiMock.listSelfOperatedGroups.mockResolvedValue({
      items: [groupA, groupB],
      total: 2,
      page: 1,
      page_size: 20,
      pages: 1,
    })

    let resolveSlowA!: (value: { models: string[] }) => void
    const slowA = new Promise<{ models: string[] }>((resolve) => {
      resolveSlowA = resolve
    })
    const listGroupModelsMock = vi
      .fn()
      .mockReturnValueOnce(slowA)
      .mockResolvedValueOnce({ models: ['gpt-5.4', 'GPT-5.4', 'qwen3-coder'] })
    ;(apiMock as Record<string, unknown>).listGroupModels = listGroupModelsMock

    const wrapper = mountPanel()
    try {
      await (wrapper.vm as { ensureLoaded: () => Promise<void> }).ensureLoaded()
      await flushPromises()

      // Table cell badge appears only when ccs_preferred_model is configured
      expect(wrapper.get('[data-testid="self-operated-group-ccs-preferred-model-badge-8401"]').text()).toContain(
        'claude-sonnet-5-5',
      )
      expect(wrapper.find('[data-testid="self-operated-group-ccs-preferred-model-badge-8402"]').exists()).toBe(false)

      // Create mode does NOT invoke listGroupModels or show candidate picker / clear button
      await wrapper.get('[data-testid="open-create-self-operated-group-btn"]').trigger('click')
      await flushPromises()
      expect(listGroupModelsMock).not.toHaveBeenCalled()
      expect(wrapper.find('[data-testid="self-operated-group-ccs-preferred-model-picker"]').exists()).toBe(false)
      expect(wrapper.find('[data-testid="self-operated-group-ccs-preferred-model-clear"]').exists()).toBe(false)

      // Open edit for A (slow response), then switch to edit for B (fast response)
      await wrapper.get('[data-testid="edit-self-operated-group-8401"]').trigger('click')
      await flushPromises()
      expect(listGroupModelsMock).toHaveBeenCalledWith(8401)
      expect(wrapper.find('[data-testid="self-operated-group-ccs-preferred-model-clear"]').exists()).toBe(true)

      await wrapper.get('[data-testid="edit-self-operated-group-8402"]').trigger('click')
      await flushPromises()
      expect(listGroupModelsMock).toHaveBeenCalledWith(8402)
      expect(wrapper.find('[data-testid="self-operated-group-ccs-preferred-model-picker"]').exists()).toBe(true)
      expect(wrapper.find('[data-testid="self-operated-pick-ccs-preferred-model-gpt-5.4"]').exists()).toBe(true)
      expect(wrapper.find('[data-testid="self-operated-pick-ccs-preferred-model-qwen3-coder"]').exists()).toBe(true)

      // Late resolution for group A must NOT overwrite group B's candidate chips
      resolveSlowA({ models: ['claude-stale-only'] })
      await flushPromises()
      expect(wrapper.find('[data-testid="self-operated-pick-ccs-preferred-model-claude-stale-only"]').exists()).toBe(false)
      expect(wrapper.find('[data-testid="self-operated-pick-ccs-preferred-model-qwen3-coder"]').exists()).toBe(true)

      // Clicking a candidate chip populates input; clicking clear resets it
      await wrapper.get('[data-testid="self-operated-pick-ccs-preferred-model-qwen3-coder"]').trigger('click')
      await flushPromises()
      const inputEl = wrapper.get('[data-testid="self-operated-group-ccs-preferred-model-input"]').element as HTMLInputElement
      expect(inputEl.value).toBe('qwen3-coder')

      await wrapper.get('[data-testid="self-operated-group-ccs-preferred-model-clear"]').trigger('click')
      await flushPromises()
      expect(inputEl.value).toBe('')
    } finally {
      delete (apiMock as Record<string, unknown>).listGroupModels
      wrapper.unmount()
    }
  })

  it('creates, edits, preserves explicit 0, clears to null, and validates search_price_per_1k on self-operated groups', async () => {
    apiMock.listSelfOperatedGroups.mockResolvedValue({
      items: [
        {
          id: 8501,
          name: 'Search Free Group',
          platform: 'openai',
          rate_multiplier: 1.2,
          is_exclusive: false,
          status: 'active',
          self_operated_funding_mode: 'bonus_only',
          search_price_per_1k: 0,
          account_count: 1,
          active_account_count: 1,
          created_at: '2026-10-01T00:00:00Z',
          updated_at: '2026-10-01T00:00:00Z',
        },
        {
          id: 8502,
          name: 'Search Paid Group',
          platform: 'gemini',
          rate_multiplier: 1.5,
          is_exclusive: false,
          status: 'active',
          self_operated_funding_mode: 'balance_only',
          search_price_per_1k: 12.5,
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
    apiMock.createSelfOperatedGroup.mockResolvedValue({
      id: 8503,
      name: 'Created Search Group',
      platform: 'anthropic',
      rate_multiplier: 1,
      is_exclusive: false,
      status: 'active',
      self_operated_funding_mode: 'bonus_only',
      search_price_per_1k: 0,
      account_count: 0,
      active_account_count: 0,
      created_at: '2026-10-01T00:00:00Z',
      updated_at: '2026-10-01T00:00:00Z',
    })
    apiMock.updateSelfOperatedGroup.mockResolvedValue({
      id: 8501,
      name: 'Search Free Group',
      platform: 'openai',
      rate_multiplier: 1.2,
      is_exclusive: false,
      status: 'active',
      self_operated_funding_mode: 'bonus_only',
      search_price_per_1k: null,
      account_count: 1,
      active_account_count: 1,
      created_at: '2026-10-01T00:00:00Z',
      updated_at: '2026-10-02T00:00:00Z',
    })

    const wrapper = mountPanel()
    await (wrapper.vm as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()

    // 1. Create with empty "" submits search_price_per_1k: null.
    await wrapper.get('[data-testid="open-create-self-operated-group-btn"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="self-operated-group-name-input"]').setValue('Default Search')
    await wrapper.get('#self-operated-group-form').trigger('submit')
    await flushPromises()
    expect(apiMock.createSelfOperatedGroup).toHaveBeenLastCalledWith(
      expect.objectContaining({
        name: 'Default Search',
        search_price_per_1k: null,
      }),
    )

    // 2. Create with explicit "0" submits numeric 0 (free, NOT null).
    await wrapper.get('[data-testid="open-create-self-operated-group-btn"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="self-operated-group-name-input"]').setValue('Zero Search')
    await wrapper.get('[data-testid="self-operated-group-search-price-input"]').setValue('0')
    await wrapper.get('#self-operated-group-form').trigger('submit')
    await flushPromises()
    expect(apiMock.createSelfOperatedGroup).toHaveBeenLastCalledWith(
      expect.objectContaining({
        name: 'Zero Search',
        search_price_per_1k: 0,
      }),
    )

    // 3. Create with positive "8.5" submits numeric 8.5, and negative "-1" shows inline error and blocks submit.
    await wrapper.get('[data-testid="open-create-self-operated-group-btn"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="self-operated-group-name-input"]').setValue('Positive Search')
    const searchInput = wrapper.get('[data-testid="self-operated-group-search-price-input"]')
    await searchInput.setValue('-1')
    await flushPromises()
    expect(wrapper.find('[data-testid="self-operated-group-search-price-error"]').exists()).toBe(true)
    const createCallsBefore = apiMock.createSelfOperatedGroup.mock.calls.length
    await wrapper.get('#self-operated-group-form').trigger('submit')
    await flushPromises()
    expect(apiMock.createSelfOperatedGroup).toHaveBeenCalledTimes(createCallsBefore)

    await searchInput.setValue('8.5')
    await flushPromises()
    expect(wrapper.find('[data-testid="self-operated-group-search-price-error"]').exists()).toBe(false)
    await wrapper.get('#self-operated-group-form').trigger('submit')
    await flushPromises()
    expect(apiMock.createSelfOperatedGroup).toHaveBeenLastCalledWith(
      expect.objectContaining({
        name: 'Positive Search',
        search_price_per_1k: 8.5,
      }),
    )

    // 4. Edit group with search_price_per_1k=0 hydrates "0", clearing to "" submits null.
    await wrapper.get('[data-testid="edit-self-operated-group-8501"]').trigger('click')
    await flushPromises()
    const editInput = wrapper.get('[data-testid="self-operated-group-search-price-input"]')
    expect((editInput.element as HTMLInputElement).value).toBe('0')
    await editInput.setValue('')
    await wrapper.get('#self-operated-group-form').trigger('submit')
    await flushPromises()
    expect(apiMock.updateSelfOperatedGroup).toHaveBeenLastCalledWith(
      8501,
      expect.objectContaining({
        search_price_per_1k: null,
      }),
    )

    // 5. Edit Gemini group with search_price_per_1k=12.5 hydrates "12.5" and allows switching to "0".
    await wrapper.get('[data-testid="edit-self-operated-group-8502"]').trigger('click')
    await flushPromises()
    const geminiInput = wrapper.get('[data-testid="self-operated-group-search-price-input"]')
    expect((geminiInput.element as HTMLInputElement).value).toBe('12.5')
    await geminiInput.setValue('0')
    await wrapper.get('#self-operated-group-form').trigger('submit')
    await flushPromises()
    expect(apiMock.updateSelfOperatedGroup).toHaveBeenLastCalledWith(
      8502,
      expect.objectContaining({
        search_price_per_1k: 0,
      }),
    )

    wrapper.unmount()
  })
})
