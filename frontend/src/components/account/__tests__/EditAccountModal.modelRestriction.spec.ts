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

const AccountSchedulingFieldsStub = defineComponent({
  name: 'AccountSchedulingFields',
  setup(_, { expose }) {
    expose({ getConcurrencyInputEl: () => null })
    return {}
  },
  template: '<div />'
})

const AccountModelRestrictionSectionStub = defineComponent({
  name: 'AccountModelRestrictionSection',
  props: {
    mode: { type: String, required: true },
    allowedModels: { type: Array as () => string[], required: true },
    mappings: { type: Array as () => Array<{ from: string; to: string }>, required: true }
  },
  emits: ['update:mode', 'update:allowedModels', 'add-mapping', 'remove-mapping', 'add-preset-mapping', 'upstream-models'],
  template: `
    <div data-testid="model-restriction-section">
      <button type="button" data-testid="mode-whitelist" @click="$emit('update:mode', 'whitelist')">whitelist</button>
      <button type="button" data-testid="mode-mapping" @click="$emit('update:mode', 'mapping')">mapping</button>
      <button type="button" data-testid="add-mapping" @click="$emit('add-mapping')">add</button>
      <button
        type="button"
        data-testid="add-whitelist-opus"
        @click="$emit('update:allowedModels', [...allowedModels, 'claude-opus-4-5'])"
      >add-opus</button>
      <div v-for="(m, idx) in mappings" :key="idx" :data-testid="'mapping-row-' + idx">
        <input :data-testid="'mapping-from-' + idx" :value="m.from" @input="m.from = $event.target.value" />
        <input :data-testid="'mapping-to-' + idx" :value="m.to" @input="m.to = $event.target.value" />
        <button type="button" :data-testid="'mapping-remove-' + idx" @click="$emit('remove-mapping', idx)">rm</button>
      </div>
    </div>
  `
})

function buildAPIKeyAccount(modelMapping: Record<string, string>) {
  return {
    id: 35100,
    name: 'deepseek-relay',
    notes: '',
    platform: 'anthropic',
    type: 'apikey',
    credentials: {
      api_key: 'test-key',
      base_url: 'https://relay.example.test',
      model_mapping: modelMapping
    },
    extra: {},
    proxy_id: null,
    concurrency: 10,
    priority: 1,
    rate_multiplier: 1,
    status: 'active',
    schedulable: true,
    group_ids: [1],
    expires_at: null,
    auto_pause_on_expired: false,
    created_at: '2026-12-01T00:00:00Z',
    updated_at: '2026-12-01T00:00:00Z'
  }
}

function mountEditModal(modelMapping: Record<string, string>) {
  return mount(EditAccountModal, {
    props: {
      show: true,
      account: buildAPIKeyAccount(modelMapping) as any,
      proxies: [],
      groups: []
    },
    global: {
      stubs: {
        BaseDialog: BaseDialogStub,
        Select: true,
        Toggle: true,
        GroupSelector: true,
        ModelWhitelistSelector: true,
        AccountModelRestrictionSection: AccountModelRestrictionSectionStub,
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

describe('EditAccountModal model restriction conflict resolution (Issue #1417)', () => {
  beforeEach(() => {
    updateAccountMock.mockReset().mockResolvedValue({ id: 35100 })
  })

  it('persists newly added mapping when same-name model already exists in whitelist (including after peeking back at whitelist tab)', async () => {
    const wrapper = mountEditModal({
      'DeepSeek-v4.1-flash1214': 'DeepSeek-v4.1-flash1214',
      'deepseek-flash': 'deepseek-flash'
    })
    await flushPromises()

    await wrapper.get('[data-testid="mode-mapping"]').trigger('click')
    await wrapper.get('[data-testid="add-mapping"]').trigger('click')
    await wrapper.get('[data-testid="mapping-from-0"]').setValue('deepseek-flash')
    await wrapper.get('[data-testid="mapping-to-0"]').setValue('DeepSeek-v4.1-flash1214')

    // Even if user switches back to whitelist tab to review before saving, the new mapping must survive.
    await wrapper.get('[data-testid="mode-whitelist"]').trigger('click')
    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0][1].credentials.model_mapping).toEqual({
      'DeepSeek-v4.1-flash1214': 'DeepSeek-v4.1-flash1214',
      'deepseek-flash': 'DeepSeek-v4.1-flash1214'
    })
  })

  it('does not destructively erase existing whitelist model if user corrects a typo in mapping from-key', async () => {
    const wrapper = mountEditModal({
      'DeepSeek-v4.1-flash1214': 'DeepSeek-v4.1-flash1214',
      'deepseek-flash': 'deepseek-flash'
    })
    await flushPromises()

    await wrapper.get('[data-testid="mode-mapping"]').trigger('click')
    await wrapper.get('[data-testid="add-mapping"]').trigger('click')
    await wrapper.get('[data-testid="mapping-from-0"]').setValue('deepseek-flash')
    await wrapper.get('[data-testid="mapping-to-0"]').setValue('DeepSeek-v4.1-flash1214')
    // User realizes typo and edits mapping `from` to a distinct alias
    await wrapper.get('[data-testid="mapping-from-0"]').setValue('deepseek-flash-alias')

    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0][1].credentials.model_mapping).toEqual({
      'DeepSeek-v4.1-flash1214': 'DeepSeek-v4.1-flash1214',
      'deepseek-flash': 'deepseek-flash',
      'deepseek-flash-alias': 'DeepSeek-v4.1-flash1214'
    })
  })

  it('still lets freshly whitelisted model override a stale same-key mapping while keeping unrelated mappings', async () => {
    const wrapper = mountEditModal({
      'claude-opus-4-5': 'claude-opus-4-5-20251101',
      'claude-sonnet-4-6': 'claude-sonnet-5'
    })
    await flushPromises()

    await wrapper.get('[data-testid="mode-whitelist"]').trigger('click')
    await wrapper.get('[data-testid="add-whitelist-opus"]').trigger('click')

    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0][1].credentials.model_mapping).toEqual({
      'claude-opus-4-5': 'claude-opus-4-5',
      'claude-sonnet-4-6': 'claude-sonnet-5'
    })
  })
})
