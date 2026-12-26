import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createSubsiteAccountsAdapter } from '../subsiteAccountsAdapter'
import SubsiteAccountBatchEditModal from '../SubsiteAccountBatchEditModal.vue'
import SubsiteSelfOperatedAccountsTab from '../SubsiteSelfOperatedAccountsTab.vue'

const {
  apiMock,
  adminApiCalls,
  showSuccessMock,
  showErrorMock,
  showWarningMock,
  copyToClipboardMock,
} = vi.hoisted(() => ({
  apiMock: {
    listSelfOperatedGroups: vi.fn(),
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
    probeSelfOperatedUpstreamBilling: vi.fn(),
    probeSelfOperatedUpstreamBillingBatch: vi.fn(),
    setSelfOperatedUpstreamBillingProbeConfig: vi.fn(),
    getSelfOperatedUpstreamBillingRatesWithEtag: vi.fn(),
  },
  adminApiCalls: [] as string[],
  showSuccessMock: vi.fn(),
  showErrorMock: vi.fn(),
  showWarningMock: vi.fn(),
  copyToClipboardMock: vi.fn(),
}))

function createAdminApiTrap(path: string): unknown {
  return new Proxy(
    (..._args: unknown[]) => {
      adminApiCalls.push(path)
      throw new Error(`Forbidden adminAPI call in subsite mode: ${path}`)
    },
    {
      get(_target, prop) {
        if (prop === 'then' || typeof prop === 'symbol') return undefined
        return createAdminApiTrap(`${path}.${String(prop)}`)
      },
    },
  )
}

vi.mock('@/api/admin', () => ({
  adminAPI: createAdminApiTrap('adminAPI'),
}))

vi.mock('@/api/subsiteAdmin', () => ({
  subsiteAdminAPI: apiMock,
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
  useAuthStore: () => ({
    isSimpleMode: false,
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

const sampleGroups = [
  {
    id: 8101,
    name: 'Self Claude',
    platform: 'anthropic',
    rate_multiplier: 1.5,
    is_exclusive: false,
    status: 'active',
    self_operated_funding_mode: 'bonus_only' as const,
    account_count: 1,
    active_account_count: 1,
    created_at: '2026-10-01T00:00:00Z',
    updated_at: '2026-10-01T00:00:00Z',
  },
  {
    id: 8102,
    name: 'Self OpenAI',
    platform: 'openai',
    rate_multiplier: 1.2,
    is_exclusive: false,
    status: 'active',
    self_operated_funding_mode: 'balance_only' as const,
    account_count: 1,
    active_account_count: 1,
    created_at: '2026-10-01T00:00:00Z',
    updated_at: '2026-10-01T00:00:00Z',
  },
]

function mountTab(extraProps: Record<string, unknown> = {}, extraStubs: Record<string, unknown> = {}) {
  return mount(SubsiteSelfOperatedAccountsTab, {
    props: {
      groups: sampleGroups,
      groupsTotal: sampleGroups.length,
      ...extraProps,
    },
    global: {
      stubs: {
        DataTable: {
          name: 'DataTable',
          props: ['columns', 'data', 'loading', 'rowKey', 'serverSideSort'],
          emits: ['sort'],
          template: `
            <div data-testid="datatable-stub">
              <button type="button" data-testid="trigger-sort-priority" @click="$emit('sort', 'priority', 'desc')">sort</button>
              <div v-for="row in data" :key="row.id" :data-testid="'acct-row-' + row.id">
                <slot name="cell-select" :row="row" />
                <slot name="cell-name" :row="row" :value="row.name" />
                <slot name="cell-platform_type" :row="row" />
                <slot name="cell-capacity" :row="row" />
                <slot name="cell-status" :row="row" />
                <slot name="cell-schedulable" :row="row" />
                <slot name="cell-groups" :row="row" />
                <slot name="cell-proxy" :row="row" />
                <slot name="cell-priority" :row="row" :value="row.priority" />
                <slot name="cell-rate_multiplier" :row="row" />
                <slot name="cell-upstream_billing_rate" :row="row" />
                <slot name="cell-upstream_balance" :row="row" />
                <slot name="cell-actions" :row="row" />
              </div>
            </div>
          `,
        },
        AccountActionMenu: {
          name: 'AccountActionMenu',
          props: ['show', 'account', 'anchorRect', 'mode', 'capabilities'],
          emits: ['close', 'test', 'view-models', 'duplicate', 'recover-state', 'probe-upstream-billing', 'toggle-rate-sync', 'toggle-auto-probe', 'delete'],
          template: `
            <div v-if="show && account" data-testid="account-action-menu-stub" :data-mode="mode">
              <button type="button" data-testid="menu-test" @click="$emit('test', account)">test</button>
              <button type="button" data-testid="menu-models" @click="$emit('view-models', account)">models</button>
              <button type="button" data-testid="menu-duplicate" @click="$emit('duplicate', account)">dup</button>
              <button type="button" data-testid="menu-recover" @click="$emit('recover-state', account)">recover</button>
              <button type="button" data-testid="menu-probe-billing" @click="$emit('probe-upstream-billing', account)">probe</button>
              <button type="button" data-testid="menu-toggle-rate-sync" @click="$emit('toggle-rate-sync', account)">toggle-rate-sync</button>
              <button type="button" data-testid="menu-toggle-auto-probe" @click="$emit('toggle-auto-probe', account)">toggle-auto-probe</button>
              <button type="button" data-testid="menu-delete" @click="$emit('delete', account)">delete</button>
            </div>
          `,
        },
        AccountDetailSlideover: {
          name: 'AccountDetailSlideover',
          props: ['open', 'account', 'mode', 'capabilities', 'readOnly', 'groups', 'updatingProbeConfig'],
          emits: ['close', 'edit', 'test', 'view-models', 'probe-upstream-billing', 'override-rate-anomaly', 'update-probe-config', 'show-temp-unsched'],
          template: `
            <div v-if="open && account" data-testid="account-detail-slideover-stub" :data-mode="mode" :data-allow-usage="String(Boolean(capabilities?.allowDetailUsageWindows))">
              {{ account.name }}
              <button type="button" data-testid="detail-enable-rate-sync" @click="$emit('update-probe-config', account, { enabled: true, rate_sync_enabled: true })">enable-sync</button>
            </div>
          `,
        },
        CreateAccountModal: {
          name: 'CreateAccountModal',
          props: ['show', 'groups', 'adapter'],
          emits: ['close', 'created', 'created-and-test'],
          template: `
            <div v-if="show" data-testid="create-account-modal-stub" :data-adapter-mode="adapter?.mode">
              <button type="button" data-testid="emit-created-and-test" @click="$emit('created-and-test', { id: 9200, name: 'New Claude Key', platform: 'anthropic', type: 'apikey', status: 'active' })">save-and-test</button>
            </div>
          `,
        },
        EditAccountModal: {
          name: 'EditAccountModal',
          props: ['show', 'account', 'groups', 'adapter', 'loading'],
          emits: ['close', 'updated'],
          template: `
            <div v-if="show" data-testid="edit-account-modal-stub" :data-account-id="account?.id" :data-adapter-mode="adapter?.mode" />
          `,
        },
        SubsiteAccountBatchEditModal: {
          name: 'SubsiteAccountBatchEditModal',
          props: ['show', 'accountIds', 'selectedPlatforms', 'groups', 'readOnly'],
          emits: ['close', 'updated'],
          template: `
            <div v-if="show" data-testid="batch-edit-modal-stub" :data-count="accountIds?.length || 0" :data-ids="(accountIds || []).join(',')">
              <button
                type="button"
                data-testid="emit-partial-batch-edit"
                @click="$emit('updated', { total: 1, success_count: 1, failed_count: 0, success_ids: accountIds.slice(0, 1), failed_ids: [] })"
              >partial</button>
              <button type="button" data-testid="close-batch-edit-modal" @click="$emit('close')">close</button>
            </div>
          `,
        },
        AccountTestModal: {
          name: 'AccountTestModal',
          props: ['show', 'account', 'fetchModels', 'buildTestUrl', 'onFixAccount'],
          emits: ['close'],
          template: `
            <div v-if="show" data-testid="subsite-account-test-modal" :data-account-id="account?.id">
              <button type="button" data-testid="trigger-fix-account" @click="onFixAccount?.(account.id)">fix</button>
            </div>
          `,
        },
        AccountBatchTestModal: {
          name: 'AccountBatchTestModal',
          props: ['show', 'accounts', 'variant', 'fetchModels', 'buildTestUrl', 'onFixAccount'],
          emits: ['close'],
          template: `<div v-if="show" data-testid="subsite-account-batch-test-modal" :data-count="accounts?.length || 0" />`,
        },
        SubsiteAccountModelsModal: {
          name: 'SubsiteAccountModelsModal',
          props: ['show', 'account', 'readOnly'],
          emits: ['close', 'synced'],
          template: `<div v-if="show" data-testid="subsite-account-models-modal" :data-account-id="account?.id" />`,
        },
        UpstreamBillingRateCell: {
          name: 'UpstreamBillingRateCell',
          props: ['account', 'now', 'probing', 'globalProbeEnabled', 'readOnly'],
          emits: ['probe'],
          template: `<button type="button" :data-testid="'probe-billing-' + account.id" :data-synced-rate="String(account?.extra?.upstream_billing_probe?.synced_rate_multiplier ?? '')" @click="$emit('probe')">probe</button>`,
        },
        UpstreamBalanceCell: {
          name: 'UpstreamBalanceCell',
          props: ['account', 'now', 'probing', 'readOnly'],
          emits: ['probe'],
          template: `<button type="button" :data-testid="'probe-balance-' + account.id" :data-remaining="String(account?.extra?.upstream_billing_probe?.balance?.data?.remaining ?? '')" @click="$emit('probe')">balance</button>`,
        },
        AccountGroupsCell: {
          name: 'AccountGroupsCell',
          props: ['groups', 'maxDisplay'],
          template: `<span data-testid="account-groups-cell">{{ (groups || []).map((g) => g.name).join(',') }}</span>`,
        },
        AccountStatusIndicator: {
          name: 'AccountStatusIndicator',
          props: ['account'],
          template: `<span :data-testid="'account-status-indicator-' + account.id">{{ account.status }}</span>`,
        },
        PlatformTypeBadge: { template: '<span />' },
        UpstreamKindBadge: { template: '<span />' },
        HelpTooltip: { template: '<span><slot name="trigger" /></span>' },
        ConfirmDialog: {
          props: ['show', 'title', 'message'],
          emits: ['confirm', 'cancel'],
          template: `
            <div v-if="show" data-testid="confirm-dialog">
              <p data-testid="confirm-message">{{ message }}</p>
              <button type="button" data-testid="confirm-yes" @click="$emit('confirm')">yes</button>
              <button type="button" data-testid="confirm-no" @click="$emit('cancel')">no</button>
            </div>
          `,
        },
        Pagination: { template: '<div />' },
        SearchInput: {
          props: ['modelValue', 'placeholder'],
          emits: ['update:modelValue'],
          template: `<input data-testid="accounts-search-input" :value="modelValue" @input="$emit('update:modelValue', $event.target.value)" />`,
        },
        Select: {
          props: ['modelValue', 'options', 'ariaLabel'],
          emits: ['update:modelValue', 'change'],
          template: '<div />',
        },
        EmptyState: { template: '<div />' },
        Icon: { template: '<i />' },
        UIcon: { template: '<i />' },
        UBadge: { template: '<span><slot /></span>' },
        UDropdownMenu: {
          props: ['items'],
          template: `
            <div v-bind="$attrs">
              <slot />
              <template v-for="(section, sIdx) in (items || [])" :key="sIdx">
                <button
                  v-for="(item, iIdx) in (Array.isArray(section) ? section : [section])"
                  :key="sIdx + '-' + iIdx"
                  type="button"
                  :data-testid="'dropdown-item-' + item.label"
                  @click="item.onSelect?.()"
                >
                  {{ item.label }}
                </button>
              </template>
            </div>
          `,
        },
        UButton: {
          props: ['label', 'disabled', 'loading'],
          emits: ['click'],
          template: `<button type="button" :disabled="disabled" @click="$emit('click')">{{ label }}<slot /></button>`,
        },
        USwitch: {
          props: ['modelValue', 'disabled'],
          emits: ['update:modelValue'],
          template: `<input type="checkbox" :checked="modelValue" :disabled="disabled" @change="$emit('update:modelValue', $event.target.checked)" />`,
        },
        UCheckbox: {
          props: ['modelValue', 'disabled'],
          emits: ['update:modelValue'],
          template: `<input type="checkbox" :checked="Boolean(modelValue)" :disabled="disabled" @change="$emit('update:modelValue', $event.target.checked)" />`,
        },
        AdminRowAction: {
          props: ['label', 'icon', 'disabled'],
          emits: ['click'],
          template: `<button type="button" :disabled="disabled" @click="$emit('click', $event)">{{ label }}</button>`,
        },
        ...extraStubs,
      },
    },
  })
}

describe('subsiteAccountsAdapter', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    adminApiCalls.length = 0
  })

  afterEach(() => {
    expect(adminApiCalls).toEqual([])
  })

  it('enforces fail-closed capabilities, strips forbidden keys, and translates probe/status/filter payloads', async () => {
    const adapter = createSubsiteAccountsAdapter((key) => key)

    expect(adapter.mode).toBe('subsite')
    expect(adapter.capabilities.strictGroupPlatformMatch).toBe(true)
    expect(adapter.capabilities.disabledStatusValue).toBe('disabled')
    expect(adapter.capabilities.allowInteractiveOAuth).toBe(false)
    expect(adapter.capabilities.allowProxy).toBe(true)
    expect(adapter.capabilities.allowTLSFingerprint).toBe(false)
    expect(adapter.capabilities.allowWebSearchEmulation).toBe(false)
    expect(adapter.capabilities.allowQuotaNotify).toBe(false)
    expect(adapter.capabilities.allowMixedScheduling).toBe(false)
    expect(adapter.capabilities.showOriginChangeSecretWarning).toBe(true)
    expect(adapter.capabilities.allowSaveAndTest).toBe(true)

    // Fail-closed: all admin-only adapter hooks must be undefined
    expect(adapter.checkMixedChannelRisk).toBeUndefined()
    expect(adapter.getAntigravityDefaultMappings).toBeUndefined()
    expect(adapter.listTlsFingerprintProfiles).toBeUndefined()
    expect(adapter.getWebSearchEmulationEnabled).toBeUndefined()
    expect(adapter.getQuotaNotifyGlobalEnabled).toBeUndefined()
    expect(adapter.revealApiKey).toBeUndefined()
    expect(adapter.getGrokMediaEligibility).toBeUndefined()
    expect(adapter.updateGrokMediaEligibility).toBeUndefined()

    // createAccount translation & sanitization
    apiMock.createSelfOperatedAccount.mockResolvedValueOnce({
      id: 9501,
      name: 'Created',
      platform: 'openai',
      type: 'apikey',
      concurrency: 10,
      priority: 50,
      status: 'active',
      schedulable: true,
      created_at: '2026-12-01T00:00:00Z',
      updated_at: '2026-12-01T00:00:00Z',
    })
    await adapter.createAccount({
      name: 'Created',
      platform: 'openai',
      type: 'apikey',
      credentials: { api_key: 'test-key-must-not-leak', base_url: 'https://relay.example.test' },
      proxy_id: 99,
      confirm_mixed_channel_risk: true,
      upstream_billing_probe_enabled: true,
      extra: {
        pool_mode: 'session',
        upstream_billing_rate_sync_enabled: true,
        enable_tls_fingerprint: true,
        tls_fingerprint_profile_id: 7,
        web_search_emulation: true,
        quota_notify_daily_enabled: true,
        mixed_scheduling: true,
        auto_reset_credit_enabled: true,
        openai_auto_reset_credit_enabled: true,
      },
    })
    const createPayload = apiMock.createSelfOperatedAccount.mock.calls[0][0]
    expect(createPayload.probe_enabled).toBe(true)
    expect(createPayload.rate_sync_enabled).toBe(true)
    expect(createPayload.proxy_id).toBe(99)
    expect(createPayload.confirm_mixed_channel_risk).toBeUndefined()
    expect(createPayload.extra).toEqual({ pool_mode: 'session' })

    // updateAccount translation (inactive -> disabled, probe/rate_sync, strip forbidden)
    apiMock.updateSelfOperatedAccount.mockResolvedValueOnce({
      id: 9501,
      name: 'Updated',
      platform: 'openai',
      type: 'apikey',
      concurrency: 10,
      priority: 50,
      status: 'disabled',
      schedulable: false,
      created_at: '2026-12-01T00:00:00Z',
      updated_at: '2026-12-01T00:00:00Z',
    })
    const updated = await adapter.updateAccount(9501, {
      name: 'Updated',
      status: 'inactive',
      proxy_id: 42,
      confirm_mixed_channel_risk: true,
      upstream_billing_probe_enabled: false,
      upstream_billing_rate_sync_enabled: false,
      extra: {
        pool_mode: 'sticky',
        enable_tls_fingerprint: true,
        quota_notify_weekly_threshold: 50,
      },
    })
    const updatePayload = apiMock.updateSelfOperatedAccount.mock.calls[0][1]
    expect(updatePayload.status).toBe('disabled')
    expect(updatePayload.probe_enabled).toBe(false)
    expect(updatePayload.rate_sync_enabled).toBe(false)
    expect(updatePayload.proxy_id).toBe(42)
    expect(updatePayload.confirm_mixed_channel_risk).toBeUndefined()
    expect(updatePayload.extra).toEqual({ pool_mode: 'sticky' })
    expect(updated.status).toBe('inactive')

    // listAccounts translates group -> group_id, inactive -> disabled, forwards sort & upstream_host, drops privacy_mode
    apiMock.listSelfOperatedAccounts.mockResolvedValueOnce({ items: [], total: 0, page: 1, page_size: 20, pages: 0 })
    await adapter.listAccounts!(1, 20, {
      platform: 'openai',
      status: 'inactive',
      group: '8102',
      privacy_mode: 'training_off',
      upstream_host: 'relay.example.test',
      sort_by: 'priority',
      sort_order: 'desc',
    })
    expect(apiMock.listSelfOperatedAccounts).toHaveBeenCalledWith(
      {
        page: 1,
        page_size: 20,
        platform: 'openai',
        status: 'disabled',
        group_id: 8102,
        upstream_host: 'relay.example.test',
        sort_by: 'priority',
        sort_order: 'desc',
      },
      undefined,
    )
  })

  it('normalizes legacy non-positive load_factor to null on read and omits non-positive load_factor on create', async () => {
    const { normalizeSubsiteAccountToAccount } = await import('../subsiteAccountsAdapter')
    const baseRaw = {
      id: 9502,
      name: 'LF Test',
      platform: 'openai',
      type: 'apikey',
      concurrency: 5,
      priority: 50,
      status: 'active',
      schedulable: true,
      created_at: '2026-12-01T00:00:00Z',
      updated_at: '2026-12-01T00:00:00Z',
    }
    expect(normalizeSubsiteAccountToAccount({ ...baseRaw, load_factor: 0 }).load_factor).toBeNull()
    expect(normalizeSubsiteAccountToAccount({ ...baseRaw, load_factor: -2 }).load_factor).toBeNull()
    expect(normalizeSubsiteAccountToAccount({ ...baseRaw, load_factor: null }).load_factor).toBeNull()
    expect(normalizeSubsiteAccountToAccount({ ...baseRaw, load_factor: 16 }).load_factor).toBe(16)

    const adapter = createSubsiteAccountsAdapter((key) => key)
    apiMock.createSelfOperatedAccount.mockResolvedValueOnce({ ...baseRaw, load_factor: 0 })
    const createdZero = await adapter.createAccount({
      name: 'LF Zero Create',
      platform: 'openai',
      type: 'apikey',
      credentials: { api_key: 'test-key' },
      load_factor: 0,
    })
    expect(apiMock.createSelfOperatedAccount.mock.calls[0][0].load_factor).toBeUndefined()
    expect(createdZero.load_factor).toBeNull()

    apiMock.createSelfOperatedAccount.mockResolvedValueOnce({ ...baseRaw, load_factor: 20 })
    const createdPos = await adapter.createAccount({
      name: 'LF Pos Create',
      platform: 'openai',
      type: 'apikey',
      credentials: { api_key: 'test-key' },
      load_factor: 20,
    })
    expect(apiMock.createSelfOperatedAccount.mock.calls[1][0].load_factor).toBe(20)
    expect(createdPos.load_factor).toBe(20)

    // Update must still forward explicit 0 clear sentinel so backend resets DB column to NULL.
    apiMock.updateSelfOperatedAccount.mockResolvedValueOnce({ ...baseRaw, load_factor: null })
    const cleared = await adapter.updateAccount(9502, { load_factor: 0 })
    expect(apiMock.updateSelfOperatedAccount.mock.calls[0][1].load_factor).toBe(0)
    expect(cleared.load_factor).toBeNull()
  })
})

describe('SubsiteAccountBatchEditModal', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    adminApiCalls.length = 0
  })

  afterEach(() => {
    expect(adminApiCalls).toEqual([])
  })

  it('passes strict-platform-match to GroupSelector and submits allowlisted 5-field batch_update', async () => {
    apiMock.batchSelfOperatedAccounts.mockResolvedValueOnce({
      total: 1,
      success_count: 1,
      failed_count: 0,
      success_ids: [9101],
      failed_ids: [],
    })
    const wrapper = mount(SubsiteAccountBatchEditModal, {
      props: {
        show: true,
        accountIds: [9101],
        selectedPlatforms: ['anthropic'],
        groups: [
          {
            id: 8101,
            name: 'Self Claude',
            description: null,
            platform: 'anthropic',
            rate_multiplier: 1.5,
            is_exclusive: false,
            status: 'active',
            subscription_type: 'standard',
            daily_limit_usd: null,
            weekly_limit_usd: null,
            monthly_limit_usd: null,
            created_at: '',
            updated_at: '',
          },
        ],
      },
      global: {
        stubs: {
          BaseDialog: {
            props: ['show', 'title'],
            template: '<div v-if="show"><slot /><slot name="footer" /></div>',
          },
          GroupSelector: {
            name: 'GroupSelector',
            props: ['modelValue', 'groups', 'platform', 'strictPlatformMatch'],
            emits: ['update:modelValue'],
            template: '<div data-testid="group-selector-stub" :data-strict="String(Boolean(strictPlatformMatch))" :data-platform="platform || \'\'" />',
          },
          Select: { template: '<div />' },
          UCheckbox: {
            props: ['modelValue', 'label'],
            emits: ['update:modelValue'],
            template: '<input type="checkbox" :checked="modelValue" @change="$emit(\'update:modelValue\', $event.target.checked)" />',
          },
          UInput: {
            props: ['modelValue', 'disabled'],
            emits: ['update:modelValue'],
            template: '<input :value="modelValue" :disabled="disabled" @input="$emit(\'update:modelValue\', Number($event.target.value))" />',
          },
          UButton: {
            props: ['label', 'disabled', 'loading'],
            emits: ['click'],
            template: '<button :disabled="disabled" @click="$emit(\'click\')">{{ label }}</button>',
          },
        },
      },
    })

    const gs = wrapper.get('[data-testid="group-selector-stub"]')
    expect(gs.attributes('data-strict')).toBe('true')
    expect(gs.attributes('data-platform')).toBe('anthropic')

    await wrapper.get('[data-testid="batch-edit-toggle-priority"]').trigger('click')
    await wrapper.get('[data-testid="batch-edit-priority-input"]').setValue('77')
    await wrapper.get('#self-operated-accounts-batch-edit-form').trigger('submit')
    await flushPromises()

    expect(apiMock.batchSelfOperatedAccounts).toHaveBeenCalledWith({
      ids: [9101],
      action: 'batch_update',
      updates: { priority: 77 },
    })
    wrapper.unmount()
  })
})

describe('SubsiteSelfOperatedAccountsTab', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    adminApiCalls.length = 0
    window.localStorage.clear()
    apiMock.listSelfOperatedAccounts.mockResolvedValue({
      items: [
        {
          id: 9101,
          name: 'Anthropic Key #1',
          platform: 'anthropic',
          type: 'apikey',
          credentials: { base_url: 'https://api.anthropic.com' },
          concurrency: 10,
          current_concurrency: 3,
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
              balance: {
                status: 'ok',
                last_attempt_at: '2026-10-01T00:00:00Z',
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
          concurrency: 12,
          priority: 40,
          rate_multiplier: 1.0,
          status: 'error',
          error_message: 'upstream 401',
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
    apiMock.duplicateSelfOperatedAccount.mockResolvedValue({ id: 9199, name: 'Anthropic Key #1 (Copy)', platform: 'anthropic', type: 'apikey', status: 'active', concurrency: 10, priority: 50, schedulable: false, created_at: '', updated_at: '' })
    apiMock.batchSelfOperatedAccounts.mockResolvedValue({
      total: 1,
      success_count: 1,
      failed_count: 0,
      success_ids: [9103],
      failed_ids: [],
    })
  })

  afterEach(() => {
    expect(adminApiCalls).toEqual([])
  })

  it('mounts with ZERO adminAPI calls, omits admin-only columns, renders live vs unknown capacity, and wires sort/detail/menu/recover-state/create-and-test', async () => {
    const wrapper = mountTab()
    await flushPromises()

    // Admin-only columns omitted
    const table = wrapper.findComponent({ name: 'DataTable' })
    const columnKeys = (table.props('columns') as Array<{ key: string }>).map((c) => c.key)
    expect(columnKeys).toContain('proxy')
    expect(columnKeys).not.toContain('usage')
    expect(columnKeys).not.toContain('today_stats')
    expect(columnKeys).not.toContain('scheduler_score')
    expect(columnKeys).toContain('upstream_billing_rate')
    expect(columnKeys).toContain('upstream_balance')

    // Real AccountCapacityCell renders live 3/10 for 9101 and unknown —/12 for 9103
    const liveMeter = wrapper.get('[data-testid="acct-row-9101"] [data-tone]')
    expect(liveMeter.attributes('data-tone')).toBe('active')
    expect(liveMeter.text().replace(/\s+/g, '')).toBe('3/10')
    const unknownMeter = wrapper.get('[data-testid="acct-row-9103"] [data-tone]')
    expect(unknownMeter.attributes('data-tone')).toBe('unknown')
    expect(unknownMeter.text().replace(/\s+/g, '')).toBe('—/12')

    // CNY balance alert badge renders ¥50
    expect(wrapper.get('[data-testid="account-balance-alert-badge-9101"]').text()).toContain('¥50')

    // Server-side sort passes sort_by & sort_order
    await wrapper.get('[data-testid="trigger-sort-priority"]').trigger('click')
    await flushPromises()
    expect(apiMock.listSelfOperatedAccounts).toHaveBeenLastCalledWith(
      expect.objectContaining({
        sort_by: 'priority',
        sort_order: 'desc',
      }),
      undefined,
    )

    // Detail slideover opens in subsite mode with allowDetailUsageWindows=false
    await wrapper.get('[data-testid="acct-row-9101"] [data-test="open-account-detail"]').trigger('click')
    await flushPromises()
    const detail = wrapper.get('[data-testid="account-detail-slideover-stub"]')
    expect(detail.attributes('data-mode')).toBe('subsite')
    expect(detail.attributes('data-allow-usage')).toBe('false')

    // Action menu recover-state maps to batch action: 'clear_error'
    await wrapper.get('[data-testid="more-account-9103"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="account-action-menu-stub"]').attributes('data-mode')).toBe('subsite')
    await wrapper.get('[data-testid="menu-recover"]').trigger('click')
    await flushPromises()
    expect(apiMock.batchSelfOperatedAccounts).toHaveBeenCalledWith({
      ids: [9103],
      action: 'clear_error',
    })

    // CreateAccountModal mounts in subsite mode & Save & Test opens test modal + post-create banner
    await wrapper.get('[data-testid="open-create-self-operated-account-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="create-account-modal-stub"]').attributes('data-adapter-mode')).toBe('subsite')
    await wrapper.get('[data-testid="emit-created-and-test"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="subsite-account-test-modal"]').attributes('data-account-id')).toBe('9200')
    expect(wrapper.find('[data-testid="self-operated-account-post-create-banner"]').exists()).toBe(true)

    // Fix tested account opens EditAccountModal in subsite mode
    apiMock.getSelfOperatedAccount.mockResolvedValueOnce({
      id: 9200,
      name: 'New Claude Key',
      platform: 'anthropic',
      type: 'apikey',
      status: 'active',
      concurrency: 10,
      priority: 50,
      schedulable: true,
      created_at: '',
      updated_at: '',
    })
    await wrapper.get('[data-testid="trigger-fix-account"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="edit-account-modal-stub"]').attributes('data-account-id')).toBe('9200')
    expect(wrapper.get('[data-testid="edit-account-modal-stub"]').attributes('data-adapter-mode')).toBe('subsite')

    wrapper.unmount()
  })

  it('discards stale ETag polls after foreground probe and refreshes balance_alert_state during 30s background polling', async () => {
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
          notModified: false,
          etag: '"fresh-alert-etag"',
          data: {
            total: 2,
            items: [
              {
                account_id: 9101,
                snapshot: { status: 'ok', synced_rate_multiplier: 2.25 },
                balance_alert_state: {
                  alerting: true,
                  last_balance: 12,
                  unit: 'CNY',
                  last_notified_at: '2026-12-06T10:05:00Z',
                },
              },
              {
                account_id: 9103,
                snapshot: null,
              },
            ],
          },
        })

      apiMock.probeSelfOperatedUpstreamBilling.mockResolvedValueOnce({
        account_id: 9101,
        snapshot: {
          status: 'ok',
          synced_rate_multiplier: 2.25,
        },
      })

      const wrapper = mountTab()
      await flushPromises()

      // Advance 30s -> triggers stale background poll #1 (in-flight)
      await vi.advanceTimersByTimeAsync(30_000)
      expect(apiMock.getSelfOperatedUpstreamBillingRatesWithEtag).toHaveBeenCalledTimes(1)

      // Foreground probe supersedes poll #1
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
              upstream_billing_probe: { status: 'ok', synced_rate_multiplier: 2.25 },
              upstream_balance_alert: { enabled: true, threshold: 50, cooldown_minutes: 60 },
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
            concurrency: 12,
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
      expect(wrapper.emitted('accounts-mutated')).toHaveLength(1)

      // Stale poll #1 resolves late -> ignored
      resolveStalePoll({
        notModified: false,
        etag: '"stale-etag"',
        data: {
          total: 2,
          items: [
            { account_id: 9101, snapshot: { status: 'ok', synced_rate_multiplier: 1.1 } },
            { account_id: 9103, snapshot: null },
          ],
        },
      })
      await flushPromises()
      expect(wrapper.get('[data-testid="probe-billing-9101"]').attributes('data-synced-rate')).toBe('2.25')

      // Poll #2 sends null etag (not '"stale-etag"') and updates balance_alert_state to alerting
      await vi.advanceTimersByTimeAsync(30_000)
      await flushPromises()
      expect(apiMock.getSelfOperatedUpstreamBillingRatesWithEtag.mock.calls[1][3]?.etag).toBeNull()
      expect(wrapper.find('[data-testid="account-balance-alerting-9101"]').exists()).toBe(true)

      wrapper.unmount()
    } finally {
      vi.useRealTimers()
    }
  })

  it('re-prompts with new candidate rate when anomaly override detects upstream rate drift', async () => {
    apiMock.probeSelfOperatedUpstreamBilling
      .mockResolvedValueOnce({
        account_id: 9101,
        snapshot: {
          status: 'ok',
          rate_sync_rejected_reason: 'upstream rate changed to 12.5x',
          rate_sync_rejected_value: 12.5,
        },
      })
      .mockResolvedValueOnce({
        account_id: 9101,
        snapshot: {
          status: 'ok',
          synced_rate_multiplier: 12.5,
        },
      })

    const wrapper = mountTab()
    await flushPromises()

    await wrapper.get('[data-testid="account-rate-override-9101"]').trigger('click')
    expect(wrapper.get('[data-testid="confirm-message"]').text()).toContain('"value":"9.50"')
    await wrapper.get('[data-testid="confirm-yes"]').trigger('click')
    await flushPromises()

    expect(apiMock.probeSelfOperatedUpstreamBilling).toHaveBeenNthCalledWith(1, 9101, {
      confirm_rate_anomaly: true,
      expected_rate_multiplier: 9.5,
    })
    expect(showWarningMock).toHaveBeenCalledTimes(1)
    expect(wrapper.get('[data-testid="confirm-message"]').text()).toContain('"value":"12.50"')

    await wrapper.get('[data-testid="confirm-yes"]').trigger('click')
    await flushPromises()
    expect(apiMock.probeSelfOperatedUpstreamBilling).toHaveBeenNthCalledWith(2, 9101, {
      confirm_rate_anomaly: true,
      expected_rate_multiplier: 12.5,
    })
    expect(showSuccessMock).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })

  it('drops acknowledged successful IDs from batchEditIds on partial chunk failure while preserving remaining snapshot IDs', async () => {
    const wrapper = mountTab(
      {},
      {
        AccountBulkActionsBar: {
          name: 'AccountBulkActionsBar',
          props: ['selectedIds', 'totalResults'],
          emits: ['select-page', 'edit-selected', 'clear'],
          template: `
            <div data-testid="bulk-bar-stub" :data-selected="(selectedIds || []).join(',')">
              <button type="button" data-testid="bulk-select-page" @click="$emit('select-page')">select-page</button>
              <button type="button" data-testid="bulk-edit-selected" @click="$emit('edit-selected')">edit</button>
              <button type="button" data-testid="bulk-clear" @click="$emit('clear')">clear</button>
            </div>
          `,
        },
      },
    )
    await flushPromises()

    await wrapper.get('[data-testid="bulk-select-page"]').trigger('click')
    expect(wrapper.get('[data-testid="bulk-bar-stub"]').attributes('data-selected')).toBe('9101,9103')

    await wrapper.get('[data-testid="bulk-edit-selected"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="batch-edit-modal-stub"]').attributes('data-ids')).toBe('9101,9103')

    // Unrelated selection change while batch-edit modal stays open must not mutate batchEditIds snapshot.
    await wrapper.get('[data-testid="bulk-clear"]').trigger('click')
    expect(wrapper.get('[data-testid="bulk-bar-stub"]').attributes('data-selected')).toBe('')
    expect(wrapper.get('[data-testid="batch-edit-modal-stub"]').attributes('data-ids')).toBe('9101,9103')

    // Chunk 1 succeeds for 9101, chunk 2 fails so modal remains open -> only unattempted 9103 remains for retry.
    await wrapper.get('[data-testid="emit-partial-batch-edit"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="batch-edit-modal-stub"]').attributes('data-ids')).toBe('9103')
    expect(wrapper.get('[data-testid="batch-edit-modal-stub"]').attributes('data-count')).toBe('1')

    await wrapper.get('[data-testid="close-batch-edit-modal"]').trigger('click')
    expect(wrapper.find('[data-testid="batch-edit-modal-stub"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('sanitizes non-positive and duplicate group_ids in subsite account adapter payloads', async () => {
    const { createSubsiteAccountsAdapter, normalizeSubsiteAccountToAccount } = await import('../subsiteAccountsAdapter')
    const normalized = normalizeSubsiteAccountToAccount({
      id: 9201,
      name: 'Sanitized',
      platform: 'openai',
      type: 'apikey',
      status: 'active',
      schedulable: true,
      priority: 10,
      concurrency: 5,
      group_ids: [0, -5, 8101, 8101, Number.NaN] as number[],
      created_at: '2026-12-09T00:00:00Z',
      updated_at: '2026-12-09T00:00:00Z',
    })
    expect(normalized.group_ids).toEqual([8101])

    apiMock.createSelfOperatedAccount.mockResolvedValue({
      id: 9202,
      name: 'Created',
      platform: 'openai',
      type: 'apikey',
      status: 'active',
      schedulable: true,
      priority: 10,
      concurrency: 5,
      group_ids: [8101],
      created_at: '2026-12-09T00:00:00Z',
      updated_at: '2026-12-09T00:00:00Z',
    })
    apiMock.updateSelfOperatedAccount.mockResolvedValue({
      id: 9202,
      name: 'Updated',
      platform: 'openai',
      type: 'apikey',
      status: 'active',
      schedulable: true,
      priority: 10,
      concurrency: 5,
      group_ids: [8101],
      created_at: '2026-12-09T00:00:00Z',
      updated_at: '2026-12-09T00:00:00Z',
    })

    const adapter = createSubsiteAccountsAdapter((k) => k)
    await adapter.createAccount({
      name: 'Created',
      platform: 'openai',
      type: 'apikey',
      credentials: { api_key: 'test-key-placeholder' },
      group_ids: [0, -1, 8101, 8101] as number[],
    } as never)
    expect(apiMock.createSelfOperatedAccount).toHaveBeenCalledWith(
      expect.objectContaining({ group_ids: [8101] }),
    )

    await adapter.updateAccount(9202, {
      name: 'Updated',
      group_ids: [0, -2, 8101, 8101, 'bad'],
    })
    expect(apiMock.updateSelfOperatedAccount).toHaveBeenCalledWith(
      9202,
      expect.objectContaining({ group_ids: [8101] }),
    )
  })

  it('updates toggled status, schedulable, and recovered state in place without reloading the full account list', async () => {
    apiMock.listSelfOperatedAccounts.mockResolvedValue({
      items: [
        {
          id: 9301,
          name: 'InPlace Claude',
          platform: 'anthropic',
          type: 'apikey',
          status: 'active',
          schedulable: true,
          concurrency: 10,
          priority: 50,
          group_ids: [8101],
          created_at: '2026-12-01T00:00:00Z',
          updated_at: '2026-12-01T00:00:00Z',
        },
        {
          id: 9302,
          name: 'Error OpenAI',
          platform: 'openai',
          type: 'apikey',
          status: 'error',
          error_message: 'rate limit',
          schedulable: true,
          concurrency: 5,
          priority: 40,
          group_ids: [8102],
          created_at: '2026-12-01T00:00:00Z',
          updated_at: '2026-12-01T00:00:00Z',
        },
      ],
      total: 2,
      page: 1,
      page_size: 20,
      pages: 1,
    })

    const wrapper = mountTab()
    await flushPromises()
    expect(apiMock.listSelfOperatedAccounts).toHaveBeenCalledTimes(1)

    // Open detail slideover on 9301 to verify detailAccount stays synced in place
    await wrapper.get('[data-testid="acct-row-9301"] [data-test="open-account-detail"]').trigger('click')
    await flushPromises()

    // Toggle status active -> disabled
    apiMock.toggleSelfOperatedAccountStatus.mockResolvedValueOnce({
      id: 9301,
      name: 'InPlace Claude',
      platform: 'anthropic',
      type: 'apikey',
      status: 'disabled',
      schedulable: true,
      concurrency: 10,
      priority: 50,
      group_ids: [8101],
      created_at: '2026-12-01T00:00:00Z',
      updated_at: '2026-12-02T00:00:00Z',
    })
    const statusSwitch = wrapper.get('[data-testid="toggle-account-status-9301"]')
    await statusSwitch.trigger('click')
    await flushPromises()

    expect(apiMock.toggleSelfOperatedAccountStatus).toHaveBeenCalledWith(9301, { status: 'disabled' })
    expect(apiMock.listSelfOperatedAccounts).toHaveBeenCalledTimes(1)
    expect(wrapper.get('[data-testid="account-status-indicator-9301"]').text()).toBe('inactive')

    // Toggle schedulable true -> false
    apiMock.toggleSelfOperatedAccountStatus.mockResolvedValueOnce({
      id: 9301,
      name: 'InPlace Claude',
      platform: 'anthropic',
      type: 'apikey',
      status: 'disabled',
      schedulable: false,
      concurrency: 10,
      priority: 50,
      group_ids: [8101],
      created_at: '2026-12-01T00:00:00Z',
      updated_at: '2026-12-02T00:01:00Z',
    })
    const schedSwitch = wrapper.get('[data-testid="toggle-account-schedulable-9301"]')
    await schedSwitch.trigger('click')
    await flushPromises()

    expect(apiMock.toggleSelfOperatedAccountStatus).toHaveBeenCalledWith(9301, { schedulable: false })
    expect(apiMock.listSelfOperatedAccounts).toHaveBeenCalledTimes(1)
    expect(schedSwitch.attributes('aria-checked')).toBe('false')

    // Recover error state on 9302
    apiMock.batchSelfOperatedAccounts.mockResolvedValueOnce({
      total: 1,
      success_count: 1,
      failed_count: 0,
      success_ids: [9302],
      failed_ids: [],
    })
    apiMock.getSelfOperatedAccount.mockResolvedValueOnce({
      id: 9302,
      name: 'Error OpenAI',
      platform: 'openai',
      type: 'apikey',
      status: 'active',
      error_message: '',
      schedulable: true,
      concurrency: 5,
      priority: 40,
      group_ids: [8102],
      created_at: '2026-12-01T00:00:00Z',
      updated_at: '2026-12-02T00:02:00Z',
    })
    await wrapper.get('[data-testid="more-account-9302"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="menu-recover"]').trigger('click')
    await flushPromises()

    expect(apiMock.batchSelfOperatedAccounts).toHaveBeenCalledWith({
      ids: [9302],
      action: 'clear_error',
    })
    expect(apiMock.getSelfOperatedAccount).toHaveBeenCalledWith(9302)
    expect(apiMock.listSelfOperatedAccounts).toHaveBeenCalledTimes(1)
    expect(wrapper.get('[data-testid="account-status-indicator-9302"]').text()).toBe('active')
  })

  it('supports confirmed upstream-group batch actions and hides them in readOnly mode', async () => {
    apiMock.listSelfOperatedAccounts.mockResolvedValue({
      items: [
        {
          id: 9401,
          name: 'Relay A Key 1',
          platform: 'openai',
          type: 'apikey',
          status: 'active',
          schedulable: true,
          concurrency: 10,
          priority: 50,
          credentials: { base_url: 'https://relay-a.example.test/v1' },
          group_ids: [8102],
          created_at: '2026-12-01T00:00:00Z',
          updated_at: '2026-12-01T00:00:00Z',
        },
        {
          id: 9402,
          name: 'Relay A Key 2',
          platform: 'openai',
          type: 'apikey',
          status: 'active',
          schedulable: true,
          concurrency: 10,
          priority: 50,
          credentials: { base_url: 'https://relay-a.example.test/v1' },
          group_ids: [8102],
          created_at: '2026-12-01T00:00:00Z',
          updated_at: '2026-12-01T00:00:00Z',
        },
      ],
      total: 2,
      page: 1,
      page_size: 20,
      pages: 1,
    })

    localStorage.clear()
    // Read-only mode hides group batch dropdown
    const roWrapper = mountTab({ readOnly: true })
    await flushPromises()
    await roWrapper.get('[data-test="account-upstream-group-toggle"]').trigger('click')
    await flushPromises()
    expect(roWrapper.find('[data-test="upstream-group-batch-trigger"]').exists()).toBe(false)
    roWrapper.unmount()

    localStorage.clear()
    // Writable mode shows group batch dropdown and confirms before batchSelfOperatedAccounts
    const wrapper = mount(SubsiteSelfOperatedAccountsTab, {
      attachTo: document.body,
      props: {
        groups: sampleGroups,
        groupsTotal: sampleGroups.length,
      },
      global: {
        stubs: {
          DataTable: {
            name: 'DataTable',
            props: ['columns', 'data', 'loading', 'rowKey', 'serverSideSort'],
            emits: ['sort'],
            template: `<div data-testid="datatable-stub"><div v-for="row in data" :key="row.id">{{ row.name }}</div></div>`,
          },
          ConfirmDialog: {
            props: ['show', 'title', 'message'],
            emits: ['confirm', 'cancel'],
            template: `
              <div v-if="show" data-testid="confirm-dialog">
                <p data-testid="confirm-message">{{ message }}</p>
                <button type="button" data-testid="confirm-yes" @click="$emit('confirm')">yes</button>
                <button type="button" data-testid="confirm-no" @click="$emit('cancel')">no</button>
              </div>
            `,
          },
          Pagination: { template: '<div />' },
          SearchInput: { template: '<input />' },
          Select: { template: '<div />' },
          EmptyState: { template: '<div />' },
          Icon: { template: '<i />' },
        },
      },
    })
    await flushPromises()
    await wrapper.get('[data-test="account-upstream-group-toggle"]').trigger('click')
    await flushPromises()

    const groupCard = wrapper.get('[data-test="upstream-group-card"]')
    await groupCard.get('[data-test="upstream-group-batch-trigger"]').trigger('keydown', { key: 'Enter' })
    await flushPromises()
    const disableItem = Array.from(document.body.querySelectorAll<HTMLElement>('[role="menuitem"]'))
      .find((el) => el.textContent?.includes('admin.accounts.upstreamGrouping.disableAll'))
    expect(disableItem).toBeTruthy()
    disableItem!.click()
    await flushPromises()

    expect(wrapper.find('[data-testid="confirm-dialog"]').exists()).toBe(true)
    expect(apiMock.batchSelfOperatedAccounts).not.toHaveBeenCalled()

    apiMock.batchSelfOperatedAccounts.mockResolvedValueOnce({
      total: 2,
      success_count: 2,
      failed_count: 0,
      success_ids: [9401, 9402],
      failed_ids: [],
    })
    await wrapper.get('[data-testid="confirm-yes"]').trigger('click')
    await flushPromises()

    expect(apiMock.batchSelfOperatedAccounts).toHaveBeenCalledWith({
      ids: [9401, 9402],
      action: 'disable',
      schedulable: undefined,
    })
    wrapper.unmount()
    document.body.innerHTML = ''
  })

  it('supports quick status chips (rate_sync_enabled / pool_mode / balance_paused), toolbar batch probe, and quick rate-sync toggles', async () => {
    apiMock.listSelfOperatedAccounts.mockResolvedValue({
      items: [
        {
          id: 9501,
          name: 'Synced Pool Key',
          platform: 'openai',
          type: 'apikey',
          status: 'active',
          schedulable: true,
          pool_mode: true,
          concurrency: 10,
          priority: 50,
          rate_multiplier: 1.2,
          credentials: { base_url: 'https://relay.example.test/v1', pool_mode: true },
          proxy: {
            id: 77,
            name: 'US Static 01',
            protocol: 'http',
            host: '203.0.113.10',
            port: 8080,
            status: 'active',
          },
          extra: {
            upstream_billing_probe_enabled: true,
            upstream_billing_rate_sync_enabled: true,
            upstream_rate_guard: { enabled: true, mode: 'selling_price', auto_resume: true },
          },
          group_ids: [8102],
          created_at: '2026-12-01T00:00:00Z',
          updated_at: '2026-12-01T00:00:00Z',
        },
        {
          id: 9502,
          name: 'Paused Balance Key',
          platform: 'anthropic',
          type: 'apikey',
          status: 'active',
          schedulable: false,
          concurrency: 5,
          priority: 40,
          rate_multiplier: 1,
          extra: {
            upstream_billing_probe_enabled: true,
            upstream_billing_rate_sync_enabled: false,
            upstream_balance_pause: { threshold: 5, balance: 2, unit: 'USD', at: '2026-12-01T01:00:00Z' },
            quality_pauses: { p1: { reason: 'degraded' } },
          },
          group_ids: [8101],
          created_at: '2026-12-01T00:00:00Z',
          updated_at: '2026-12-01T00:00:00Z',
        },
      ],
      total: 2,
      page: 1,
      page_size: 20,
      pages: 1,
    })

    const wrapper = mountTab()
    await flushPromises()

    // Status badges: pool mode, rate sync, auto-probe, rate-guard armed, balance pause, quality pause
    expect(wrapper.find('[data-testid="account-pool-mode-badge"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="account-rate-sync-indicator"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="account-auto-probe-indicator"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="account-rate-guard-armed"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="schedulable-balance-pause"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="schedulable-quality-pause"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="account-proxy-cell-9501"]').text()).toContain('US Static 01')

    // Clicking quick status chip "rate_sync_enabled" reloads list with status='rate_sync_enabled'
    await wrapper.get('[data-testid="status-quick-chip-rate_sync_enabled"]').trigger('click')
    await flushPromises()
    expect(apiMock.listSelfOperatedAccounts).toHaveBeenLastCalledWith(
      expect.objectContaining({ status: 'rate_sync_enabled', page: 1 }),
      undefined,
    )

    // Clicking the active quick status chip again resets status filter to all
    await wrapper.get('[data-testid="status-quick-chip-rate_sync_enabled"]').trigger('click')
    await flushPromises()
    const lastCallQuery = apiMock.listSelfOperatedAccounts.mock.calls.at(-1)?.[0]
    expect(lastCallQuery?.status).toBeUndefined()

    // Toolbar one-click batch probe probes visible API Key accounts
    apiMock.probeSelfOperatedUpstreamBillingBatch.mockResolvedValueOnce([
      { account_id: 9501, snapshot: { status: 'ok' } },
      { account_id: 9502, snapshot: { status: 'ok' } },
    ])
    await wrapper.get('[data-testid="batch-probe-upstream-billing-btn"]').trigger('click')
    await flushPromises()
    expect(apiMock.probeSelfOperatedUpstreamBillingBatch).toHaveBeenCalledWith([9501, 9502])
    expect(wrapper.emitted('accounts-mutated')).toHaveLength(1)

    // Quick toggle rate sync from action menu calls PUT /upstream-billing-probe and patches account in place
    apiMock.setSelfOperatedUpstreamBillingProbeConfig.mockResolvedValueOnce({
      account_id: 9502,
      enabled: true,
      rate_sync_enabled: true,
    })
    await wrapper.get('[data-testid="more-account-9502"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="menu-toggle-rate-sync"]').trigger('click')
    await flushPromises()
    expect(apiMock.setSelfOperatedUpstreamBillingProbeConfig).toHaveBeenCalledWith(9502, {
      enabled: true,
      rate_sync_enabled: true,
    })
    expect(adminApiCalls).toEqual([])
    wrapper.unmount()
  })

  it('chunks batch probe requests at <=20 eligible apikey accounts, reloads on probe disable, and aligns rateLimited chip count', async () => {
    const futureIso = new Date(Date.now() + 30 * 60 * 1000).toISOString()
    const items: any[] = Array.from({ length: 22 }, (_, i) => ({
      id: 9601 + i,
      name: `Batch API Key #${i + 1}`,
      platform: 'openai',
      type: 'apikey',
      status: 'active',
      schedulable: true,
      concurrency: 5,
      priority: 50,
      rate_multiplier: 1,
      rate_limit_reset_at: i === 0 || i === 1 ? futureIso : null,
      temp_unschedulable_until: i === 1 ? futureIso : null,
      extra: {
        upstream_billing_probe_enabled: true,
        upstream_billing_rate_sync_enabled: false,
      },
      group_ids: [],
      created_at: '2026-12-01T00:00:00Z',
      updated_at: '2026-12-01T00:00:00Z',
    }))
    items.push({
      id: 9699,
      name: 'Non-APIKey Upstream',
      platform: 'openai',
      type: 'upstream',
      status: 'active',
      schedulable: true,
      concurrency: 5,
      priority: 50,
      rate_multiplier: 1,
      group_ids: [],
      created_at: '2026-12-01T00:00:00Z',
      updated_at: '2026-12-01T00:00:00Z',
    })
    apiMock.listSelfOperatedAccounts.mockResolvedValue({
      items,
      total: items.length,
      page: 1,
      page_size: 50,
      pages: 1,
    })

    const wrapper = mountTab(
      {},
      {
        AccountBulkActionsBar: {
          name: 'AccountBulkActionsBar',
          props: ['selectedIds', 'totalResults'],
          emits: ['select-page'],
          template: `<button type="button" data-testid="bulk-select-all-page" @click="$emit('select-page')">select-page</button>`,
        },
      },
    )
    await flushPromises()

    // rate_limited chip excludes account with future temp_unschedulable_until (count=1, not 2)
    expect(wrapper.get('[data-testid="status-quick-chip-rate_limited"]').text()).toContain('1')
    expect(wrapper.get('[data-testid="status-quick-chip-rate_limited"]').text()).not.toContain('2')

    // Select all 23 rows (22 apikey + 1 upstream) -> button shows 22 eligible and chunks 20 + 2
    await wrapper.get('[data-testid="bulk-select-all-page"]').trigger('click')
    await flushPromises()
    const batchBtn = wrapper.get('[data-testid="batch-probe-upstream-billing-btn"]')
    expect(batchBtn.text()).toContain('"count":22')

    apiMock.probeSelfOperatedUpstreamBillingBatch
      .mockResolvedValueOnce(Array.from({ length: 20 }, (_, i) => ({ account_id: 9601 + i, snapshot: { status: 'ok' } })))
      .mockResolvedValueOnce([
        { account_id: 9621, snapshot: { status: 'ok' } },
        { account_id: 9622, snapshot: { status: 'ok' } },
      ])
    await batchBtn.trigger('click')
    await flushPromises()
    expect(apiMock.probeSelfOperatedUpstreamBillingBatch).toHaveBeenCalledTimes(2)
    expect(apiMock.probeSelfOperatedUpstreamBillingBatch.mock.calls[0][0]).toHaveLength(20)
    expect(apiMock.probeSelfOperatedUpstreamBillingBatch.mock.calls[1][0]).toEqual([9621, 9622])

    // Disabling auto-probe triggers silent reload so cleared balance pause / schedulable refreshes
    const listCallsBefore = apiMock.listSelfOperatedAccounts.mock.calls.length
    apiMock.setSelfOperatedUpstreamBillingProbeConfig.mockResolvedValueOnce({
      account_id: 9601,
      enabled: false,
      rate_sync_enabled: false,
    })
    await wrapper.get('[data-testid="more-account-9601"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="menu-toggle-auto-probe"]').trigger('click')
    await flushPromises()
    expect(apiMock.setSelfOperatedUpstreamBillingProbeConfig).toHaveBeenCalledWith(9601, {
      enabled: false,
      rate_sync_enabled: false,
    })
    expect(apiMock.listSelfOperatedAccounts.mock.calls.length).toBeGreaterThan(listCallsBefore)
    wrapper.unmount()
  })

  it('applyExternalFilter forwards upstream_host and has_upstream_balance to the account query', async () => {
    const wrapper = mountTab()
    await flushPromises()
    apiMock.listSelfOperatedAccounts.mockClear()

    await (wrapper.vm as unknown as {
      applyExternalFilter: (preset: { upstream_host?: string; has_upstream_balance?: boolean }) => Promise<void>
    }).applyExternalFilter({
      upstream_host: 'api.vendor-b.example',
      has_upstream_balance: true,
    })
    await flushPromises()

    expect(apiMock.listSelfOperatedAccounts).toHaveBeenLastCalledWith(
      expect.objectContaining({
        upstream_host: 'api.vendor-b.example',
        has_upstream_balance: true,
        page: 1,
      }),
      undefined,
    )
    wrapper.unmount()
  })

  it('supports batch toggling upstream probe and rate sync in SubsiteAccountBatchEditModal with conflict guards', async () => {
    apiMock.batchSelfOperatedAccounts.mockResolvedValueOnce({
      total: 2,
      success_count: 2,
      failed_count: 0,
      success_ids: [9501, 9502],
      failed_ids: [],
    })
    const wrapper = mount(SubsiteAccountBatchEditModal, {
      props: {
        show: true,
        accountIds: [9501, 9502],
        selectedPlatforms: ['openai', 'anthropic'],
        groups: [],
      },
      global: {
        stubs: {
          BaseDialog: {
            props: ['show', 'title'],
            template: '<div><slot /><slot name="footer" /></div>',
          },
          GroupSelector: { template: '<div />' },
          ProxySelector: { template: '<div />' },
          Select: {
            props: ['modelValue', 'disabled'],
            emits: ['update:modelValue'],
            template:
              '<button type="button" :disabled="disabled" @click="$emit(\'update:modelValue\', !modelValue)">{{ String(modelValue) }}</button>',
          },
          UCheckbox: {
            props: ['modelValue'],
            emits: ['update:modelValue'],
            template:
              '<input type="checkbox" :checked="modelValue" @change="$emit(\'update:modelValue\', $event.target.checked)" />',
          },
          UInput: {
            props: ['modelValue', 'disabled'],
            emits: ['update:modelValue'],
            template: '<input :value="modelValue" :disabled="disabled" />',
          },
          UButton: {
            props: ['disabled', 'type', 'label'],
            emits: ['click'],
            template: '<button :type="type || \'button\'" :disabled="disabled" @click="$emit(\'click\')">{{ label }}</button>',
          },
        },
      },
    })

    // Enable both rate_multiplier and rate_sync_enabled=true -> conflict disables submit
    await wrapper.get('[data-testid="batch-edit-toggle-rate"]').trigger('click')
    await wrapper.get('[data-testid="batch-edit-toggle-rate-sync"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="batch-edit-rate-sync-conflict"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="batch-edit-submit-btn"]').attributes('disabled')).toBeDefined()

    // Uncheck rate_multiplier -> submit succeeds with rate_sync_enabled: true
    await wrapper.get('[data-testid="batch-edit-toggle-rate"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="batch-edit-rate-sync-conflict"]').exists()).toBe(false)
    await wrapper.get('#self-operated-accounts-batch-edit-form').trigger('submit')
    await flushPromises()
    expect(apiMock.batchSelfOperatedAccounts).toHaveBeenCalledWith({
      ids: [9501, 9502],
      action: 'batch_update',
      updates: { rate_sync_enabled: true },
    })
    wrapper.unmount()
  })
})
