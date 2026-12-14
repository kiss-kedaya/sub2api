import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'

const { updateAccountMock, probeOpenAIMultimodalMock, showSuccessMock, showWarningMock } = vi.hoisted(() => ({
  updateAccountMock: vi.fn(),
  probeOpenAIMultimodalMock: vi.fn(),
  showSuccessMock: vi.fn(),
  showWarningMock: vi.fn()
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError: vi.fn(),
    showSuccess: showSuccessMock,
    showWarning: showWarningMock,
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
      probeOpenAIMultimodal: probeOpenAIMultimodalMock,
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
      locale: { value: 'en' }
    })
  }
})

import EditAccountModal from '../EditAccountModal.vue'

const BaseDialogStub = defineComponent({
  name: 'BaseDialog',
  props: { show: { type: Boolean, default: false } },
  template: '<div v-if="show"><slot /><slot name="footer" /></div>'
})

const SelectStub = defineComponent({
  name: 'SelectStub',
  props: {
    modelValue: { type: [String, Number, Boolean, null], default: '' },
    options: { type: Array, default: () => [] }
  },
  emits: ['update:modelValue'],
  template: `
    <select v-bind="$attrs" :value="modelValue" @change="$emit('update:modelValue', $event.target.value)">
      <option v-for="option in options" :key="option.value" :value="option.value">{{ option.label }}</option>
    </select>
  `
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

function buildOpenAIAccount(extra: Record<string, unknown> = {}) {
  return {
    id: 42,
    name: 'openai-mm-test',
    notes: '',
    platform: 'openai',
    type: 'apikey',
    credentials: { api_key: 'test-key', base_url: 'https://api.example.com' },
    extra,
    proxy_id: null,
    concurrency: 5,
    priority: 10,
    rate_multiplier: 1,
    status: 'active',
    schedulable: true,
    group_ids: [],
    expires_at: null,
    auto_pause_on_expired: false,
    created_at: '2026-12-01T00:00:00Z',
    updated_at: '2026-12-01T00:00:00Z'
  }
}

describe('EditAccountModal OpenAI multimodal probe controls', () => {
  beforeEach(() => {
    updateAccountMock.mockReset().mockResolvedValue({ id: 42 })
    probeOpenAIMultimodalMock.mockReset()
    showSuccessMock.mockReset()
    showWarningMock.mockReset()
  })

  it('triggers on-demand multimodal probe and updates displayed status immediately', async () => {
    probeOpenAIMultimodalMock.mockResolvedValueOnce({
      account_id: 42,
      supported: true,
      status: 'supported',
      http_status: 200,
      checked_at: '2026-12-14T16:00:00Z',
      mode: 'auto',
      auto_probe_enabled: true
    })

    const wrapper = mount(EditAccountModal, {
      props: {
        show: true,
        account: buildOpenAIAccount({
          openai_multimodal_supported: false,
          openai_multimodal_last_error: 'does not support image input'
        }) as any,
        proxies: [],
        groups: []
      },
      global: {
        stubs: {
          BaseDialog: BaseDialogStub,
          Select: SelectStub,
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
    await flushPromises()

    expect(wrapper.get('[data-testid="edit-openai-multimodal-status"]').text()).toContain(
      'admin.accounts.openai.multimodalStatusUnsupported'
    )

    await wrapper.get('[data-testid="edit-openai-multimodal-probe-btn"]').trigger('click')
    await flushPromises()

    expect(probeOpenAIMultimodalMock).toHaveBeenCalledWith(42)
    expect(showSuccessMock).toHaveBeenCalledWith('admin.accounts.openai.multimodalProbeSuccessSupported')
    expect(wrapper.get('[data-testid="edit-openai-multimodal-status"]').text()).toContain(
      'admin.accounts.openai.multimodalStatusSupported'
    )
  })

  it('persists auto_probe=false and force_off mode into extra on submit', async () => {
    const wrapper = mount(EditAccountModal, {
      props: {
        show: true,
        account: buildOpenAIAccount() as any,
        proxies: [],
        groups: []
      },
      global: {
        stubs: {
          BaseDialog: BaseDialogStub,
          Select: SelectStub,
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
    await flushPromises()

    const autoProbeToggle = wrapper.get('[data-testid="edit-openai-multimodal-auto-probe-toggle"]')
    expect((autoProbeToggle.element as HTMLInputElement).checked).toBe(true)
    await autoProbeToggle.setValue(false)
    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0][1].extra.openai_multimodal_auto_probe).toBe(false)
    expect(updateAccountMock.mock.calls[0][1].extra.openai_multimodal_mode).toBeUndefined()

    const modeSelect = wrapper.get('[data-testid="edit-openai-multimodal-mode-select"]')
    await modeSelect.setValue('force_off')
    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(updateAccountMock).toHaveBeenCalledTimes(2)
    expect(updateAccountMock.mock.calls[1][1].extra.openai_multimodal_mode).toBe('force_off')
    expect(updateAccountMock.mock.calls[1][1].extra.openai_multimodal_auto_probe).toBeUndefined()
  })
})
