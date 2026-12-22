import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'

const { updateAccountMock } = vi.hoisted(() => ({
  updateAccountMock: vi.fn()
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError: vi.fn(),
    showSuccess: vi.fn(),
    showWarning: vi.fn(),
    showInfo: vi.fn()
  })
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({
    isSimpleMode: true
  })
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      update: updateAccountMock,
      checkMixedChannelRisk: vi.fn().mockResolvedValue({ has_risk: false }),
      revealAPIKey: vi.fn()
    },
    settings: {
      getWebSearchEmulationConfig: vi.fn().mockResolvedValue({ enabled: false, providers: [] }),
      getSettings: vi.fn().mockResolvedValue({})
    },
    tlsFingerprintProfiles: {
      list: vi.fn().mockResolvedValue([])
    }
  }
}))

vi.mock('@/api/admin/accounts', () => ({
  getAntigravityDefaultModelMapping: vi.fn()
}))

vi.mock('@/composables/useStepUp', () => ({
  useStepUp: () => ({
    visible: { value: false },
    blockedReason: { value: '' },
    run: (action: () => Promise<unknown>) => action(),
    prompt: vi.fn(),
    onVerified: vi.fn(),
    onCancel: vi.fn()
  }),
  isStepUpBlocked: () => false,
  isStepUpCancelled: () => false
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => key,
      locale: { value: 'zh' }
    })
  }
})

import EditAccountModal from '../EditAccountModal.vue'

const BaseDialogStub = defineComponent({
  name: 'BaseDialog',
  props: { show: { type: Boolean, default: false } },
  template: '<div v-if="show"><slot /><slot name="footer" /></div>'
})

const ToggleStub = defineComponent({
  name: 'ToggleStub',
  props: { modelValue: { type: Boolean, default: false } },
  emits: ['update:modelValue'],
  template: `
    <input
      type="checkbox"
      v-bind="$attrs"
      :checked="modelValue"
      @change="$emit('update:modelValue', $event.target.checked)"
    />
  `
})

const AccountSchedulingFieldsStub = defineComponent({
  name: 'AccountSchedulingFields',
  setup(_, { expose }) {
    expose({ getConcurrencyInputEl: () => null })
    return {}
  },
  template: '<div />'
})

function buildAnthropicAccount(extra: Record<string, unknown> = {}) {
  return {
    id: 34727,
    name: 'vibe-coding',
    notes: '',
    platform: 'anthropic',
    type: 'apikey',
    credentials: { api_key: 'test-key', base_url: 'https://relay.example.test' },
    extra,
    proxy_id: null,
    concurrency: 10,
    priority: 1,
    rate_multiplier: 1,
    status: 'active',
    schedulable: true,
    group_ids: [97],
    expires_at: null,
    auto_pause_on_expired: false,
    created_at: '2026-12-01T00:00:00Z',
    updated_at: '2026-12-01T00:00:00Z'
  }
}

function mountEditModal(extra: Record<string, unknown> = {}) {
  return mount(EditAccountModal, {
    props: {
      show: true,
      account: buildAnthropicAccount(extra) as any,
      proxies: [],
      groups: []
    },
    global: {
      stubs: {
        BaseDialog: BaseDialogStub,
        Select: true,
        Toggle: ToggleStub,
        GroupSelector: true,
        ModelWhitelistSelector: true,
        AccountModelRestrictionSection: true,
        AccountSchedulingFields: AccountSchedulingFieldsStub,
        AccountQuotaControlSection: true,
        AccountErrorPolicySection: true,
        AccountTempUnschedSection: true,
        UpstreamRateGuardCard: true,
        UpstreamBalanceAlertCard: true,
        ZeroOutputBillingPolicySection: true,
        HeaderOverrideEditor: true,
        ModelWhitelistAutoSyncPanel: true,
        UpstreamRequestIdHeaderField: true,
        ConfirmDialog: true,
        HelpTooltip: true,
        Icon: true
      }
    }
  })
}

describe('EditAccountModal circuit breaker toggle', () => {
  beforeEach(() => {
    updateAccountMock.mockReset().mockResolvedValue({ id: 34727 })
  })

  it('defaults to enabled and persists circuit_breaker_enabled=false when turned off', async () => {
    const wrapper = mountEditModal({ anthropic_passthrough: true })
    await flushPromises()

    const toggle = wrapper.get('[data-testid="edit-account-circuit-breaker-enabled"]')
    expect((toggle.element as HTMLInputElement).checked).toBe(true)

    await toggle.setValue(false)
    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0][1].extra.circuit_breaker_enabled).toBe(false)
    expect(updateAccountMock.mock.calls[0][1].extra.anthropic_passthrough).toBe(true)
  })

  it('hydrates disabled state and clears circuit_breaker_enabled when re-enabled', async () => {
    const wrapper = mountEditModal({ circuit_breaker_enabled: false, anthropic_passthrough: true })
    await flushPromises()

    const toggle = wrapper.get('[data-testid="edit-account-circuit-breaker-enabled"]')
    expect((toggle.element as HTMLInputElement).checked).toBe(false)

    await toggle.setValue(true)
    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0][1].extra.circuit_breaker_enabled).toBeUndefined()
    expect(updateAccountMock.mock.calls[0][1].extra.anthropic_passthrough).toBe(true)
  })
})
