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

const SelectStub = defineComponent({
  name: 'SelectStub',
  props: {
    modelValue: { type: [String, Number, Boolean], default: '' },
    options: { type: Array, default: () => [] }
  },
  emits: ['update:modelValue'],
  template: `
    <select
      :value="modelValue"
      @change="$emit('update:modelValue', $event.target.value)"
    >
      <option v-for="opt in options" :key="opt.value" :value="opt.value">{{ opt.label }}</option>
    </select>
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
    id: 30802,
    name: 'ccmax',
    notes: '',
    platform: 'anthropic',
    type: 'apikey',
    credentials: { api_key: 'test-key-must-not-leak', base_url: 'https://relay.example.test' },
    extra,
    proxy_id: null,
    concurrency: 10,
    priority: 1,
    rate_multiplier: 1,
    status: 'active',
    schedulable: true,
    group_ids: [106],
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
        Select: SelectStub,
        Toggle: true,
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

describe('EditAccountModal Anthropic count_tokens 429 fallback mode', () => {
  beforeEach(() => {
    updateAccountMock.mockReset().mockResolvedValue({ id: 30802 })
  })

  it('defaults to off and persists selected fallback mode into extra', async () => {
    const wrapper = mountEditModal({ anthropic_passthrough: true })
    await flushPromises()

    const row = wrapper.get('[data-testid="edit-anthropic-count-tokens-fallback"]')
    const select = row.get('select')
    expect((select.element as HTMLSelectElement).value).toBe('off')

    await select.setValue('local_estimate')
    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0][1].extra.count_tokens_rate_limit_fallback).toBe('local_estimate')
    expect(updateAccountMock.mock.calls[0][1].extra.anthropic_passthrough).toBe(true)
  })

  it('hydrates persisted mode and deletes extra key when reset to off', async () => {
    const wrapper = mountEditModal({ count_tokens_rate_limit_fallback: 'return_404' })
    await flushPromises()

    const row = wrapper.get('[data-testid="edit-anthropic-count-tokens-fallback"]')
    const select = row.get('select')
    expect((select.element as HTMLSelectElement).value).toBe('return_404')

    await select.setValue('off')
    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0][1].extra.count_tokens_rate_limit_fallback).toBeUndefined()
  })
})
