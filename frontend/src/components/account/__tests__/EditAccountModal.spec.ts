import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'

const { updateAccountMock, checkMixedChannelRiskMock, revealAPIKeyMock, probeUpstreamBillingMock, authIsSimpleMode } = vi.hoisted(() => ({
  updateAccountMock: vi.fn(),
  checkMixedChannelRiskMock: vi.fn(),
  revealAPIKeyMock: vi.fn(),
  probeUpstreamBillingMock: vi.fn(),
  authIsSimpleMode: { value: true }
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError: vi.fn(),
    showSuccess: vi.fn(),
    showInfo: vi.fn()
  })
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({
    get isSimpleMode() {
      return authIsSimpleMode.value
    }
  })
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      update: updateAccountMock,
      checkMixedChannelRisk: checkMixedChannelRiskMock,
      revealAPIKey: revealAPIKeyMock,
      probeUpstreamBilling: probeUpstreamBillingMock,
      getModelWhitelistAutoSync: vi.fn().mockResolvedValue({
        account_id: 1,
        supported: true,
        config: { enabled: false, interval_hours: 1, mode: 'whitelist' },
        has_config: false,
        runner_available: true,
        global_settings: { enabled: true, default_interval_hours: 1 }
      }),
      runModelWhitelistAutoSync: vi.fn()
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

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    // CopilotSDKFields / GeminiCacheAccountFields read locale.value for their copy.
    useI18n: () => ({
      t: (key: string) => key,
      locale: { value: 'en' }
    })
  }
})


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

import EditAccountModal from '../EditAccountModal.vue'

// UCheckbox renders a role="checkbox" button: click only when the state has to change.
async function setChecked(el: { attributes: (name: string) => string | undefined; trigger: (event: string) => Promise<unknown> }, value: boolean) {
  if ((el.attributes('aria-checked') === 'true') !== value) await el.trigger('click')
}
const isChecked = (el: { attributes: (name: string) => string | undefined }) => el.attributes('aria-checked') === 'true'


const BaseDialogStub = defineComponent({
  name: 'BaseDialog',
  props: {
    show: {
      type: Boolean,
      default: false
    }
  },
  template: '<div v-if="show"><slot /><slot name="footer" /></div>'
})

const ModelWhitelistSelectorStub = defineComponent({
  name: 'ModelWhitelistSelector',
  props: {
    modelValue: {
      type: Array,
      default: () => []
    }
  },
  emits: ['update:modelValue'],
  template: `
    <div>
      <button
        type="button"
        data-testid="rewrite-to-snapshot"
        @click="$emit('update:modelValue', ['gpt-5.2-2025-12-11'])"
      >
        rewrite
      </button>
      <span data-testid="model-whitelist-value">
        {{ Array.isArray(modelValue) ? modelValue.join(',') : '' }}
      </span>
    </div>
  `
})

const SelectStub = defineComponent({
  name: 'SelectStub',
  props: {
    modelValue: {
      type: [String, Number, Boolean, null],
      default: ''
    },
    options: {
      type: Array,
      default: () => []
    }
  },
  emits: ['update:modelValue'],
  template: `
    <select
      v-bind="$attrs"
      :value="modelValue"
      @change="$emit('update:modelValue', $event.target.value)"
    >
      <option v-for="option in options" :key="option.value" :value="option.value">
        {{ option.label }}
      </option>
    </select>
  `
})

const GroupSelectorStub = defineComponent({
  name: 'GroupSelector',
  props: {
    modelValue: {
      type: Array,
      default: () => []
    }
  },
  emits: ['update:modelValue'],
  template: `
    <div data-testid="group-selector">
      <button
        type="button"
        data-testid="set-shadow-group"
        @click="$emit('update:modelValue', [7])"
      >
        group
      </button>
    </div>
  `
})

function buildAccount() {
  return {
    id: 1,
    name: 'OpenAI Key',
    notes: '',
    platform: 'openai',
    type: 'apikey',
    credentials: {
      api_key: 'sk-test',
      base_url: 'https://api.openai.com',
      model_mapping: {
        'gpt-5.2': 'gpt-5.2'
      }
    },
    extra: {},
    proxy_id: null,
    concurrency: 1,
    priority: 1,
    rate_multiplier: 1,
    status: 'active',
    group_ids: [],
    expires_at: null,
    auto_pause_on_expired: false
  } as any
}

function buildOpenAISparkShadowAccount() {
  const account = buildAccount()
  return {
    ...account,
    id: 4,
    name: 'OpenAI Spark Shadow',
    type: 'oauth',
    parent_account_id: 1,
    credentials: {
      access_token: 'parent-access-token',
      refresh_token: 'parent-refresh-token',
      api_key: 'sk-parent',
      base_url: 'https://api.openai.com',
      model_mapping: {
        'gpt-5.3-codex-spark': 'gpt-5.3-codex-spark'
      },
      compact_model_mapping: {
        'gpt-5.3-codex-spark': 'gpt-5.3-codex-spark-compact'
      }
    },
    group_ids: []
  } as any
}

function buildVertexAccount() {
  return {
    id: 2,
    name: 'Vertex SA',
    notes: '',
    platform: 'gemini',
    type: 'service_account',
    credentials: {
      // EditAccountModal only checks that legacy plaintext JSON is present; it never parses the key.
      service_account_json: '{"type":"service_account","client_email":"sa@example.iam.gserviceaccount.com","private_key":"placeholder-not-a-real-key"}',
      project_id: 'demo-project',
      client_email: 'sa@example.iam.gserviceaccount.com',
      location: 'us-central1',
      tier_id: 'vertex'
    },
    extra: {},
    proxy_id: null,
    concurrency: 1,
    priority: 1,
    rate_multiplier: 1,
    status: 'active',
    group_ids: [],
    expires_at: null,
    auto_pause_on_expired: false
  } as any
}

function buildAntigravityAccount(projectId = 'configured-project') {
  return {
    id: 3,
    name: 'Antigravity OAuth',
    notes: '',
    platform: 'antigravity',
    type: 'oauth',
    credentials: {
      antigravity_project_id: projectId,
      model_mapping: {
        'gemini-2.5-flash': 'gemini-2.5-flash'
      }
    },
    extra: {},
    proxy_id: null,
    concurrency: 1,
    priority: 1,
    rate_multiplier: 1,
    status: 'active',
    group_ids: [],
    expires_at: null,
    auto_pause_on_expired: false
  } as any
}

function buildGrokOAuthAccount() {
  return {
    id: 5,
    name: 'Grok OAuth',
    notes: '',
    platform: 'grok',
    type: 'oauth',
    credentials: {
      refresh_token: 'grok-rt',
      base_url: 'https://api.x.ai/v1',
      model_mapping: {
        'grok-latest': 'grok-4.3'
      }
    },
    extra: {},
    proxy_id: null,
    concurrency: 1,
    priority: 1,
    rate_multiplier: 1,
    status: 'active',
    group_ids: [],
    expires_at: null,
    auto_pause_on_expired: false
  } as any
}

function buildGrokAPIKeyAccount() {
  return {
    ...buildAccount(),
    id: 6,
    name: 'Grok API Key',
    platform: 'grok',
    credentials: {},
    credentials_status: { has_api_key: true },
    concurrency: 2
  } as any
}

function buildOpenAISetupTokenAccount() {
  return {
    ...buildAccount(),
    type: 'setup-token',
    extra: {
      openai_oauth_responses_websockets_v2_mode: 'ctx_pool',
      openai_oauth_responses_websockets_v2_enabled: true
    }
  } as any
}

function buildOpenAIOAuthParentAccount() {
  return {
    ...buildAccount(),
    id: 7,
    name: 'OpenAI OAuth Parent',
    type: 'oauth',
    parent_account_id: null,
    credentials: { access_token: 'oauth-token' },
    extra: {}
  } as any
}

function mountModal(account = buildAccount(), renderGroupSelector = false) {
  return mount(EditAccountModal, {
    props: {
      show: true,
      account,
      proxies: [],
      groups: []
    },
    global: {
      stubs: {
        BaseDialog: BaseDialogStub,
        TotpStepUpDialog: true,
        Select: SelectStub,
        Icon: true,
        ProxySelector: true,
        GroupSelector: renderGroupSelector ? false : GroupSelectorStub,
        ModelWhitelistSelector: ModelWhitelistSelectorStub
      }
    }
  })
}

// Field hints live in a HelpTooltip bubble now. The trigger carries the field label as its aria-label, so open it
// by that and read the popover it renders into <body>.
async function helpTextFor(wrapper: ReturnType<typeof mountModal>, fieldLabelKey: string): Promise<string> {
  const trigger = wrapper.get(`[data-hint-trigger][aria-label="${fieldLabelKey}"]`)
  await trigger.trigger('click')
  await flushPromises()
  const tooltip = document.body.querySelector<HTMLElement>('[role="tooltip"]')
  return tooltip?.textContent ?? ''
}

// Settings on the 转发与错误 / 高级选项 tabs are SettingRow lines: the explanation sits in the row body that the
// row header expands. Find the row by its label and read that body.
function settingRowHintFor(wrapper: ReturnType<typeof mountModal>, labelKey: string): string {
  const row = wrapper.findAll('.setting-row').find((el) => el.get('.setting-row__label').text().startsWith(labelKey))
  if (!row) throw new Error(`no setting row labelled ${labelKey}`)
  return row.findAll('.setting-row__hint').map((p) => p.text()).join('\n')
}

describe('EditAccountModal', () => {
  afterEach(() => {
    document.body.innerHTML = ''
  })
  beforeEach(() => {
    authIsSimpleMode.value = true
    revealAPIKeyMock.mockReset()
  })

  afterEach(() => vi.useRealTimers())

  it('saves zero priority without the previous minimum-one restriction', async () => {
    const account = buildAccount()
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    const wrapper = mountModal(account)
    const priority = wrapper.get<HTMLInputElement>('[data-tour="account-form-priority"]')
    expect(priority.attributes('min')).toBe('0')
    expect(priority.attributes('step')).toBe('1')
    await priority.setValue(-1)
    expect(priority.element.checkValidity()).toBe(false)
    await priority.setValue(0.5)
    expect(priority.element.checkValidity()).toBe(false)
    await priority.setValue(0)
    expect(priority.element.checkValidity()).toBe(true)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock.mock.calls[0]?.[1]?.priority).toBe(0)
    wrapper.unmount()
  })

  it('sets expiry presets from now instead of extending the saved expiry', async () => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2028-02-29T12:34:00'))
    const account = buildAccount()
    account.expires_at = new Date('2030-06-15T09:00:00').getTime() / 1000
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    const wrapper = mountModal(account)
    const input = wrapper.get<HTMLInputElement>('input[type="datetime-local"]')

    for (const [label, expected] of [
      ['payment.oneMonth', '2028-03-29T12:34'],
      ['payment.oneYear', '2029-02-28T12:34'],
    ]) {
      const button = wrapper.findAll('button').find((candidate) => candidate.text() === label)!
      expect(button.attributes('type')).toBe('button')
      await button.trigger('click')
      expect(input.element.value).toBe(expected)
      expect(updateAccountMock).not.toHaveBeenCalled()
    }

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    expect(updateAccountMock.mock.calls[0]?.[1]?.expires_at).toBe(new Date('2029-02-28T12:34:00').getTime() / 1000)
    wrapper.unmount()
  })

  it('can clear a selected expiry preset before saving the account', async () => {
    const account = buildAccount()
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    const wrapper = mountModal(account)
    const button = wrapper.findAll('button').find((candidate) => candidate.text() === 'payment.oneYear')!
    await button.trigger('click')
    const input = wrapper.get<HTMLInputElement>('input[type="datetime-local"]')
    expect(input.element.value).not.toBe('')
    await input.setValue('')

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    expect(updateAccountMock.mock.calls[0]?.[1]?.expires_at).toBe(0)
    wrapper.unmount()
  })

  it('allows removing assigned inactive groups and undoing the selection before saving', async () => {
    authIsSimpleMode.value = false
    const account = buildAccount()
    const activeGroup = {
      id: 1,
      name: 'Active group',
      platform: 'openai',
      status: 'active',
      subscription_type: 'standard',
      rate_multiplier: 1
    }
    const inactiveGroup = { ...activeGroup, id: 2, name: 'Paused group', status: 'inactive' }
    account.group_ids = [1, 2]
    account.groups = [
      { ...activeGroup, name: 'Outdated name' },
      inactiveGroup,
      inactiveGroup,
      { ...inactiveGroup, id: 3, name: 'Unassigned paused group' }
    ]
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account, true)
    await wrapper.setProps({ groups: [activeGroup] as any })
    // GroupSelector is a Nuxt UI select menu; its options are teleported to <body>.
    const selector = wrapper.get('[data-tour="account-form-groups"]')
    expect(selector.text()).toContain('Active group')
    expect(selector.text()).not.toContain('Outdated name')
    await selector.get('[data-test="group-selector"]').trigger('click')
    await flushPromises()
    const options = () => Array.from(document.body.querySelectorAll<HTMLElement>('[role="option"]'))
    const pausedSelected = () => options().find(option => option.textContent?.includes('Paused group'))?.getAttribute('aria-selected')
    const togglePaused = async () => {
      options().find(option => option.textContent?.includes('Paused group'))!.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await flushPromises()
    }
    expect(options().map(option => option.textContent?.includes('Active group') ? 1 : option.textContent?.includes('Paused group') ? 2 : 0))
      .toEqual([1, 2])
    expect(pausedSelected()).toBe('true')

    await togglePaused()
    expect(pausedSelected()).toBe('false')
    await togglePaused()
    expect(pausedSelected()).toBe('true')
    await togglePaused()
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.group_ids).toEqual([1])
    expect(account.group_ids).toEqual([1, 2])
  })

  it('reopening the same account rehydrates the OpenAI whitelist from props', async () => {
    const account = buildAccount()
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    expect(wrapper.get('[data-testid="model-whitelist-value"]').text()).toBe('gpt-5.2')

    await wrapper.get('[data-testid="rewrite-to-snapshot"]').trigger('click')
    expect(wrapper.get('[data-testid="model-whitelist-value"]').text()).toBe('gpt-5.2-2025-12-11')

    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })

    expect(wrapper.get('[data-testid="model-whitelist-value"]').text()).toBe('gpt-5.2')

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials?.model_mapping).toEqual({
      'gpt-5.2': 'gpt-5.2'
    })
  })

  it('preserves adaptive Kimi Responses endpoint on submit', async () => {
    const account = buildAccount()
    account.platform = 'kimi'
    account.credentials = {
      api_key: 'sk-kimi',
      account_mode: 'payg',
      api_protocol: 'adaptive',
      base_url: 'https://api.moonshot.cn/v1',
      api_base_urls: {
        chat_completions: 'https://api.moonshot.cn/v1',
        anthropic: 'https://api.moonshot.cn/anthropic',
        responses: 'https://api.moonshot.cn/v1'
      }
    }
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })

    const wrapper = mountModal(account)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials).toMatchObject({
      account_mode: 'payg',
      api_protocol: 'adaptive',
      base_url: 'https://api.moonshot.cn/v1',
      api_base_urls: {
        chat_completions: 'https://api.moonshot.cn/v1',
        anthropic: 'https://api.moonshot.cn/anthropic',
        responses: 'https://api.moonshot.cn/v1'
      }
    })
  })

  it('preserves adaptive GLM endpoints on submit', async () => {
    const account = buildAccount()
    account.platform = 'zhipu'
    account.credentials = {
      api_key: 'sk-glm',
      account_mode: 'coding',
      api_protocol: 'adaptive',
      base_url: 'https://open.bigmodel.cn/api/coding/paas/v4',
      api_base_urls: {
        chat_completions: 'https://open.bigmodel.cn/api/coding/paas/v4',
        anthropic: 'https://open.bigmodel.cn/api/anthropic'
      }
    }
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })

    const wrapper = mountModal(account)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials).toMatchObject({
      account_mode: 'coding',
      api_protocol: 'adaptive',
      base_url: 'https://open.bigmodel.cn/api/coding/paas/v4',
      api_base_urls: {
        chat_completions: 'https://open.bigmodel.cn/api/coding/paas/v4',
        anthropic: 'https://open.bigmodel.cn/api/anthropic'
      }
    })
  })

  it.each([
    ['explicit Chat Completions', 'chat_completions'],
    ['legacy missing protocol', undefined]
  ])('preserves a custom CN relay for %s accounts', async (_name, storedProtocol) => {
    const account = buildAccount()
    account.platform = 'zhipu'
    account.credentials = {
      api_key: 'sk-glm',
      account_mode: 'payg',
      base_url: 'https://relay.example.com/v1'
    }
    if (storedProtocol) {
      account.credentials.api_protocol = storedProtocol
    }
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })

    const wrapper = mountModal(account)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    const submittedCredentials = updateAccountMock.mock.calls[0]?.[1]?.credentials
    expect(submittedCredentials).toMatchObject({
      account_mode: 'payg',
      api_protocol: 'chat_completions',
      base_url: 'https://relay.example.com/v1'
    })
    expect(submittedCredentials).not.toHaveProperty('api_base_urls')
  })

  it('uses the legacy base_url when adaptive endpoints are missing', async () => {
    const account = buildAccount()
    account.platform = 'zhipu'
    account.credentials = {
      api_key: 'sk-glm',
      account_mode: 'payg',
      api_protocol: 'adaptive',
      base_url: 'https://relay.example.com/v1',
      api_base_urls: {
        chat_completions: '   '
      }
    }
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })

    const wrapper = mountModal(account)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials).toMatchObject({
      api_protocol: 'adaptive',
      base_url: 'https://relay.example.com/v1',
      api_base_urls: {
        chat_completions: 'https://relay.example.com/v1',
        anthropic: 'https://open.bigmodel.cn/api/anthropic'
      }
    })
  })

  it('carries a fixed Chat relay into Adaptive when the user switches protocols', async () => {
    const account = buildAccount()
    account.platform = 'zhipu'
    account.credentials = {
      api_key: 'sk-glm',
      account_mode: 'payg',
      api_protocol: 'chat_completions',
      base_url: 'https://relay.example.com/v1'
    }
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })

    const wrapper = mountModal(account)
    const adaptiveButton = wrapper
      .findAll('button')
      .find(button => button.text().includes('admin.accounts.cnProviders.apiProtocol.adaptive'))
    expect(adaptiveButton).toBeDefined()
    await adaptiveButton!.trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials).toMatchObject({
      api_protocol: 'adaptive',
      base_url: 'https://relay.example.com/v1',
      api_base_urls: {
        chat_completions: 'https://relay.example.com/v1'
      }
    })
  })

  it.each([
    {
      name: 'Anthropic',
      platform: 'zhipu',
      protocol: 'anthropic',
      baseUrl: 'https://relay.example.com/anthropic',
      expectedBaseUrl: 'https://open.bigmodel.cn/api/paas/v4',
      expectedProtocolUrls: {
        chat_completions: 'https://open.bigmodel.cn/api/paas/v4',
        anthropic: 'https://relay.example.com/anthropic'
      }
    },
    {
      name: 'Responses',
      platform: 'deepseek',
      protocol: 'responses',
      baseUrl: 'https://relay.example.com/responses',
      expectedBaseUrl: 'https://api.deepseek.com',
      expectedProtocolUrls: {
        chat_completions: 'https://api.deepseek.com',
        anthropic: 'https://api.deepseek.com/anthropic',
        responses: 'https://relay.example.com/responses'
      }
    }
  ])('keeps a fixed $name relay in its protocol slot when switching to Adaptive', async (testCase) => {
    const account = buildAccount()
    account.platform = testCase.platform
    account.credentials = {
      api_key: 'sk-cn',
      account_mode: 'payg',
      api_protocol: testCase.protocol,
      base_url: testCase.baseUrl
    }
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })

    const wrapper = mountModal(account)
    const adaptiveButton = wrapper
      .findAll('button')
      .find(button => button.text().includes('admin.accounts.cnProviders.apiProtocol.adaptive'))
    expect(adaptiveButton).toBeDefined()
    await adaptiveButton!.trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials).toMatchObject({
      api_protocol: 'adaptive',
      base_url: testCase.expectedBaseUrl,
      api_base_urls: testCase.expectedProtocolUrls
    })
  })

  it('preserves model mappings when editing the whitelist', async () => {
    const account = buildAccount()
    account.credentials.model_mapping = {
      'gpt-5.2': 'gpt-5.2',
      'gpt-latest': 'gpt-5.2'
    }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    expect(wrapper.get('[data-testid="model-whitelist-value"]').text()).toBe('gpt-5.2')

    await wrapper.get('[data-testid="rewrite-to-snapshot"]').trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials?.model_mapping).toEqual({
      'gpt-5.2-2025-12-11': 'gpt-5.2-2025-12-11',
      'gpt-latest': 'gpt-5.2'
    })
  })

  it('submits OpenAI compact mode and compact-only model mapping', async () => {
    const account = buildAccount()
    account.extra = {
      openai_compact_mode: 'force_on'
    }
    account.credentials = {
      ...account.credentials,
      compact_model_mapping: {
        'gpt-5.4': 'gpt-5.4-openai-compact'
      }
    }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.openai_compact_mode).toBe('force_on')
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials?.compact_model_mapping).toEqual({
      'gpt-5.4': 'gpt-5.4-openai-compact'
    })
  })

  it('loads and submits the per-account OpenAI long-context billing toggle', async () => {
    const account = buildAccount()
    account.extra = {
      openai_long_context_billing_enabled: true
    }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    const toggle = wrapper.get('[data-testid="openai-long-context-billing-toggle"]')
    expect(toggle.attributes('aria-checked')).toBe('true')

    await toggle.trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.openai_long_context_billing_enabled).toBe(false)
  })

  it('loads and clears the OAuth-only Codex namespace flatten toggle', async () => {
    const account = buildAccount()
    account.type = 'oauth'
    account.extra = {
      openai_responses_flatten_namespaces: true
    }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    const toggle = wrapper.get('[data-testid="edit-openai-flatten-namespaces-toggle"]')

    // 关闭后应从 extra 中删除该键，而不是写入 false
    await toggle.trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).not.toHaveProperty(
      'openai_responses_flatten_namespaces'
    )
  })

  it('submits the Codex namespace flatten toggle when switched on', async () => {
    const account = buildAccount()
    account.type = 'oauth'
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    await wrapper.get('[data-testid="edit-openai-flatten-namespaces-toggle"]').trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.openai_responses_flatten_namespaces).toBe(
      true
    )
  })

  it('loads the Codex request compression toggle and writes false when it is cleared', async () => {
    const account = buildAccount()
    account.type = 'oauth'
    account.extra = { codex_request_compression: true }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    const toggle = wrapper.get('[data-testid="edit-codex-request-compression-toggle"]')
    expect(toggle.attributes('aria-checked')).toBe('true')

    await toggle.trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.codex_request_compression).toBe(false)
  })

  it('submits the Codex request compression toggle when switched on for OAuth and setup-token accounts', async () => {
    for (const accountType of ['oauth', 'setup-token'] as const) {
      const account = buildAccount()
      account.type = accountType
      updateAccountMock.mockReset()
      checkMixedChannelRiskMock.mockReset()
      checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
      updateAccountMock.mockResolvedValue(account)

      const wrapper = mountModal(account)
      const toggle = wrapper.get('[data-testid="edit-codex-request-compression-toggle"]')
      expect(toggle.attributes('aria-checked')).toBe('false')

      await toggle.trigger('click')
      await wrapper.get('form#edit-account-form').trigger('submit.prevent')

      expect(updateAccountMock).toHaveBeenCalledTimes(1)
      expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.codex_request_compression).toBe(true)
    }
  })

  it('omits the Codex request compression toggle for OpenAI API key accounts', async () => {
    const account = buildAccount()
    account.type = 'apikey'
    const wrapper = mountModal(account)

    expect(
      wrapper.find('[data-testid="edit-codex-request-compression-toggle"]').exists()
    ).toBe(false)
  })

  it('writes the upstream request id header into extra only when it changes', async () => {
    const account = buildAccount()
    account.extra = { openai_compact_mode: 'force_on' }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const untouched = mountModal(account)
    await untouched.get('form#edit-account-form').trigger('submit.prevent')
    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.upstream_request_id_header).toBeUndefined()

    updateAccountMock.mockClear()
    const wrapper = mountModal(account)
    await wrapper.get('[data-testid="upstream-request-id-header"]').setValue(' X-Oneapi-Request-Id ')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).toMatchObject({
      openai_compact_mode: 'force_on',
      upstream_request_id_header: 'X-Oneapi-Request-Id'
    })
  })

  it('removes the upstream request id header from extra when cleared', async () => {
    const account = buildAccount()
    account.extra = { upstream_request_id_header: 'X-Request-ID' }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    expect((wrapper.get('[data-testid="upstream-request-id-header"]').element as HTMLInputElement).value).toBe('X-Request-ID')
    await wrapper.get('[data-testid="upstream-request-id-header"]').setValue('')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).toBeDefined()
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).not.toHaveProperty('upstream_request_id_header')
  })

  it('writes images_url_to_b64_json into extra when toggled on', async () => {
    const account = buildAccount()
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    const toggle = wrapper.get('[data-testid="openai-images-url-to-b64-json-toggle"]')
    expect(toggle.attributes('aria-checked')).toBe('false')
    await toggle.trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.images_url_to_b64_json).toBe(true)
  })

  it('removes images_url_to_b64_json from extra when toggled off', async () => {
    const account = buildAccount()
    account.extra = { images_url_to_b64_json: true }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    const toggle = wrapper.get('[data-testid="openai-images-url-to-b64-json-toggle"]')
    expect(toggle.attributes('aria-checked')).toBe('true')
    await toggle.trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).toBeDefined()
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).not.toHaveProperty('images_url_to_b64_json')
  })

  it('hides the Codex namespace flatten toggle for non-OAuth OpenAI accounts', async () => {
    const account = buildAccount()
    const wrapper = mountModal(account)

    expect(wrapper.find('[data-testid="edit-openai-flatten-namespaces-toggle"]').exists()).toBe(
      false
    )
  })

  it('defaults legacy OpenAI accounts to long-context billing disabled', async () => {
    const account = buildAccount()
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    const toggle = wrapper.get('[data-testid="openai-long-context-billing-toggle"]')
    expect(toggle.attributes('aria-checked')).toBe('false')

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.openai_long_context_billing_enabled).toBe(false)
  })

  it('does not render or submit the long-context billing toggle for Spark shadow accounts', async () => {
    const account = buildOpenAISparkShadowAccount()
    account.extra = {
      openai_long_context_billing_enabled: false
    }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)
    const wrapper = mountModal(account)

    expect(wrapper.find('[data-testid="openai-long-context-billing-toggle"]').exists()).toBe(false)

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).not.toHaveProperty(
      'openai_long_context_billing_enabled'
    )
  })

  it('preserves an explicit OpenAI long-context billing opt-out', async () => {
    const account = buildAccount()
    account.extra = {
      openai_long_context_billing_enabled: false
    }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    const toggle = wrapper.get('[data-testid="openai-long-context-billing-toggle"]')
    expect(toggle.attributes('aria-checked')).toBe('false')

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.openai_long_context_billing_enabled).toBe(false)
  })

  it('fails closed for malformed OpenAI long-context billing values', async () => {
    const account = buildAccount()
    account.extra = {
      openai_long_context_billing_enabled: 'false'
    }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    expect(wrapper.get('[data-testid="openai-long-context-billing-toggle"]').attributes('aria-checked')).toBe('false')

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.openai_long_context_billing_enabled).toBe(false)
  })

  it('loads and submits Grok OAuth model mapping edits', async () => {
    const account = buildGrokOAuthAccount()
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    expect(wrapper.text()).toContain('Imagine Image')
    expect(wrapper.text()).toContain('Imagine Video')

    const inputWithValue = (value: string) => {
      const input = wrapper
        .findAll('input')
        .find((input) => (input.element as HTMLInputElement).value === value)
      expect(input).toBeTruthy()
      return input!
    }

    await inputWithValue('grok-latest').setValue('grok')
    await inputWithValue('grok-4.3').setValue('grok-build-0.1')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials?.model_mapping).toEqual({
      grok: 'grok-build-0.1'
    })
  })

  it('uses the official xAI base URL when a Grok API-key account omits base_url', async () => {
    const account = buildGrokAPIKeyAccount()
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    expect((wrapper.get('input[placeholder="https://api.x.ai/v1"]').element as HTMLInputElement).value)
      .toBe('https://api.x.ai/v1')

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials?.base_url).toBe('https://api.x.ai/v1')
  })

  it('only submits model mapping credentials when saving an OpenAI spark shadow account', async () => {
    authIsSimpleMode.value = false
    const account = buildOpenAISparkShadowAccount()
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    await wrapper.get('[data-testid="set-shadow-group"]').trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    const payload = updateAccountMock.mock.calls[0]?.[1]
    expect(payload?.group_ids).toEqual([7])
    expect(payload?.credentials).toEqual({
      model_mapping: {
        'gpt-5.3-codex-spark': 'gpt-5.3-codex-spark'
      },
      compact_model_mapping: {
        'gpt-5.3-codex-spark': 'gpt-5.3-codex-spark-compact'
      }
    })
  })

  it('submits OpenAI APIKey Responses support override mode', async () => {
    const account = buildAccount()
    account.extra = {
      openai_responses_mode: 'force_chat_completions',
      openai_responses_supported: false
    }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    await wrapper.get('[data-testid="openai-responses-mode-select"]').setValue('force_responses')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.openai_responses_mode).toBe('force_responses')
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.openai_responses_supported).toBe(false)
  })

  it('submits the account upstream billing auto-probe setting', async () => {
    const account = buildAccount()
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    const toggle = wrapper.get('[data-testid="upstream-billing-auto-probe"]')
    expect(toggle.attributes('aria-checked')).toBe('false')

    await toggle.trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.upstream_billing_probe_enabled).toBe(true)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).not.toHaveProperty(
      'upstream_billing_probe_enabled'
    )
  })

  it('exposes the upstream billing auto-probe toggle for non-OpenAI API-key accounts', async () => {
    // 探测已放宽到全部 API-key 平台：grok 账号同样能开启并保存。
    const account = buildAccount()
    account.platform = 'grok'
    account.name = 'grok-relay'
    account.credentials = { api_key: 'sk-grok', base_url: 'https://relay.example/v1' }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    const toggle = wrapper.get('[data-testid="upstream-billing-auto-probe"]')
    expect(toggle.attributes('aria-checked')).toBe('false')

    await toggle.trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.upstream_billing_probe_enabled).toBe(true)
  })

  it('enabling rate sync also enables probing and stops submitting a manual rate', async () => {
    const account = buildAccount()
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    const syncToggle = wrapper.get('[data-testid="upstream-billing-rate-sync"]')
    const probeToggle = wrapper.get('[data-testid="upstream-billing-auto-probe"]')
    const rateInput = wrapper.get<HTMLInputElement>('[data-testid="account-rate-multiplier"]')
    expect(syncToggle.attributes('aria-checked')).toBe('false')
    expect(probeToggle.attributes('aria-checked')).toBe('false')
    expect(rateInput.element.disabled).toBe(false)
    // The rate hint moved from permanent copy under the field into the label's help bubble.
    expect(await helpTextFor(wrapper, 'admin.accounts.billingRateMultiplier')).toContain('admin.accounts.billingRateMultiplierHint')
    expect(await helpTextFor(wrapper, 'admin.accounts.billingRateMultiplier')).not.toContain('admin.accounts.upstreamBilling.syncRateManagedHint')

    await syncToggle.trigger('click')
    expect(syncToggle.attributes('aria-checked')).toBe('true')
    expect(probeToggle.attributes('aria-checked')).toBe('true')
    expect(rateInput.element.disabled).toBe(true)
    expect(await helpTextFor(wrapper, 'admin.accounts.billingRateMultiplier')).toContain('admin.accounts.upstreamBilling.syncRateManagedHint')
    expect(await helpTextFor(wrapper, 'admin.accounts.billingRateMultiplier')).not.toContain('admin.accounts.billingRateMultiplierHint')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    const payload = updateAccountMock.mock.calls[0]?.[1]
    expect(payload?.upstream_billing_probe_enabled).toBe(true)
    expect(payload?.upstream_billing_rate_sync_enabled).toBe(true)
    expect(payload).not.toHaveProperty('rate_multiplier')
  })

  it('disabling probing also disables rate sync and restores manual rate editing', async () => {
    const account = buildAccount()
    account.extra = {
      upstream_billing_probe_enabled: true,
      upstream_billing_rate_sync_enabled: true
    }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    const syncToggle = wrapper.get('[data-testid="upstream-billing-rate-sync"]')
    const probeToggle = wrapper.get('[data-testid="upstream-billing-auto-probe"]')
    const rateInput = wrapper.get<HTMLInputElement>('[data-testid="account-rate-multiplier"]')
    expect(syncToggle.attributes('aria-checked')).toBe('true')
    expect(rateInput.element.disabled).toBe(true)

    await probeToggle.trigger('click')
    expect(probeToggle.attributes('aria-checked')).toBe('false')
    expect(syncToggle.attributes('aria-checked')).toBe('false')
    expect(rateInput.element.disabled).toBe(false)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    const payload = updateAccountMock.mock.calls[0]?.[1]
    expect(payload?.upstream_billing_probe_enabled).toBe(false)
    expect(payload?.upstream_billing_rate_sync_enabled).toBe(false)
    expect(payload?.rate_multiplier).toBe(1)
  })

  it('disabling only rate sync keeps automatic probing enabled', async () => {
    const account = buildAccount()
    account.extra = {
      upstream_billing_probe_enabled: true,
      upstream_billing_rate_sync_enabled: true
    }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    await wrapper.get('[data-testid="upstream-billing-rate-sync"]').trigger('click')
    expect(wrapper.get('[data-testid="upstream-billing-auto-probe"]').attributes('aria-checked')).toBe(
      'true'
    )
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    const payload = updateAccountMock.mock.calls[0]?.[1]
    expect(payload?.upstream_billing_probe_enabled).toBe(true)
    expect(payload?.upstream_billing_rate_sync_enabled).toBe(false)
    expect(payload?.rate_multiplier).toBe(1)
  })

  it('clears OpenAI APIKey Responses override when set back to auto', async () => {
    const account = buildAccount()
    account.extra = {
      openai_responses_mode: 'force_chat_completions',
      openai_responses_supported: true
    }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    await wrapper.get('[data-testid="openai-responses-mode-select"]').setValue('auto')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).not.toHaveProperty('openai_responses_mode')
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.openai_responses_supported).toBe(true)
  })

  it('submits OpenAI APIKey endpoint capabilities from credentials', async () => {
    const account = buildAccount()
    account.credentials.openai_capabilities = ['chat_completions']
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    expect(wrapper.findAll('[role="checkbox"]').some((box) => isChecked(box))).toBe(true)

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials?.openai_capabilities).toEqual([
      'chat_completions'
    ])
  })

	it('submits OpenAI quota auto-pause thresholds in extra', async () => {
	  const account = buildAccount()
	  account.extra = {
		auto_pause_5h_threshold: 0.9,
		auto_pause_7d_threshold: 0.8
	  }
	  updateAccountMock.mockReset()
	  checkMixedChannelRiskMock.mockReset()
	  checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
	  updateAccountMock.mockResolvedValue(account)

	  const wrapper = mountModal(account)

	  await wrapper.get('[data-testid="auto-pause-5h-threshold"]').setValue('95')
	  await wrapper.get('[data-testid="auto-pause-7d-threshold"]').setValue('96')
	  await wrapper.get('form#edit-account-form').trigger('submit.prevent')

	  expect(updateAccountMock).toHaveBeenCalledTimes(1)
	  expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.auto_pause_5h_threshold).toBe(0.95)
	  expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.auto_pause_7d_threshold).toBe(0.96)
	})

	it('submits OpenAI quota auto-pause disable flag in extra', async () => {
	  // Toggling the per-account disable flag must persist as auto_pause_5h_disabled
	  // so an admin can exempt one account from auto-pause even when a global default
	  // threshold is configured (otherwise leaving the threshold blank would silently
	  // fall back to the global default).
	  const account = buildAccount()
	  updateAccountMock.mockReset()
	  checkMixedChannelRiskMock.mockReset()
	  checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
	  updateAccountMock.mockResolvedValue(account)

	  const wrapper = mountModal(account)

	  await wrapper.get('[data-testid="auto-pause-5h-disabled"]').trigger('click')
	  await wrapper.get('form#edit-account-form').trigger('submit.prevent')

	  expect(updateAccountMock).toHaveBeenCalledTimes(1)
	  expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.auto_pause_5h_disabled).toBe(true)
	  expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.auto_pause_7d_disabled).toBeUndefined()
	})

  it('writes restricted image size tiers into extra', async () => {
    const account = buildAccount()
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    await setChecked(wrapper.get('[data-testid="openai-image-size-tier-1K"]'), false)
    await setChecked(wrapper.get('[data-testid="openai-image-size-tier-2K"]'), false)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.openai_image_size_tiers).toEqual(['4K'])
  })

  it('removes image size tiers from extra when every tier is selected again', async () => {
    const account = buildAccount()
    account.extra = { openai_image_size_tiers: ['1K', '2K'] }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    const tier4K = wrapper.get('[data-testid="openai-image-size-tier-4K"]')
    expect(isChecked(tier4K)).toBe(false)
    await setChecked(tier4K, true)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).toBeDefined()
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).not.toHaveProperty('openai_image_size_tiers')
  })

  it('keeps at least one OpenAI APIKey endpoint capability selected', async () => {
    const account = buildAccount()
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    const chatCheckbox = wrapper.get(
      '[data-testid="openai-endpoint-capability-chat_completions"]'
    )
    const embeddingsCheckbox = wrapper.get(
      '[data-testid="openai-endpoint-capability-embeddings"]'
    )

    expect(isChecked(chatCheckbox)).toBe(true)
    expect(isChecked(embeddingsCheckbox)).toBe(true)

    await setChecked(embeddingsCheckbox, false)

    expect(isChecked(chatCheckbox)).toBe(true)
    expect(isChecked(embeddingsCheckbox)).toBe(false)

    await setChecked(chatCheckbox, false)

    expect(isChecked(chatCheckbox)).toBe(true)
    expect(isChecked(embeddingsCheckbox)).toBe(false)

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials?.openai_capabilities).toEqual([
      'chat_completions'
    ])
  })

  it('disables text generation protocol when only embeddings requests are accepted', async () => {
    const account = buildAccount()
    account.credentials.openai_capabilities = ['embeddings']
    account.extra = {
      openai_responses_mode: 'force_responses',
      openai_responses_supported: true
    }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    const responsesModeSelect = wrapper.get<HTMLSelectElement>(
      '[data-testid="openai-responses-mode-select"]'
    )

    expect(responsesModeSelect.element.disabled).toBe(true)
    expect(wrapper.find('[data-testid="openai-responses-mode-not-applicable"]').exists()).toBe(true)

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials?.openai_capabilities).toEqual([
      'embeddings'
    ])
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).not.toHaveProperty('openai_responses_mode')
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.openai_responses_supported).toBe(true)
  })

  it('submits Codex image tool force-inject mode as bridge override', async () => {
    const account = buildAccount()
    account.extra = {
      codex_image_generation_bridge: false,
      codex_image_generation_bridge_enabled: true
    }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    expect(wrapper.text()).toContain('admin.accounts.openai.codexImageTool')
    // The description now opens with the setting's row instead of from an info bubble.
    expect(settingRowHintFor(wrapper, 'admin.accounts.openai.codexImageTool')).toContain('admin.accounts.openai.codexImageToolDesc')
    expect(wrapper.text()).toContain('admin.accounts.openai.codexImageToolEnabledDesc')

    await wrapper.get('button[data-testid="codex-image-tool-enabled"]').trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.codex_image_generation_bridge).toBe(true)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).not.toHaveProperty('codex_image_generation_bridge_enabled')
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).not.toHaveProperty('codex_image_generation_explicit_tool_policy')
  })

  it('submits Codex image tool no-injection mode without strip policy', async () => {
    const account = buildAccount()
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    await wrapper.get('button[data-testid="codex-image-tool-disabled"]').trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.codex_image_generation_bridge).toBe(false)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).not.toHaveProperty('codex_image_generation_explicit_tool_policy')
  })

  it('submits Codex image tool block mode as strip policy and clears bridge override', async () => {
    const account = buildAccount()
    account.extra = {
      codex_image_generation_bridge: true
    }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    expect(wrapper.text()).toContain('admin.accounts.openai.codexImageToolBlock')
    expect(wrapper.text()).toContain('admin.accounts.openai.codexImageToolBlockDesc')

    await wrapper.get('button[data-testid="codex-image-tool-block"]').trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.codex_image_generation_explicit_tool_policy).toBe('strip')
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).not.toHaveProperty('codex_image_generation_bridge')
  })

  it('loads strip policy as block mode and clears both keys when reset to inherit', async () => {
    const account = buildAccount()
    account.extra = {
      codex_image_generation_explicit_tool_policy: 'strip'
    }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    await wrapper.get('button[data-testid="codex-image-tool-inherit"]').trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).not.toHaveProperty('codex_image_generation_explicit_tool_policy')
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).not.toHaveProperty('codex_image_generation_bridge')
  })

  it('setup-token account can select and submit OAuth WS mode', async () => {
    const account = buildOpenAISetupTokenAccount()
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    await wrapper.get('[data-testid="edit-openai-ws-mode-select"]').setValue('http_bridge')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.openai_oauth_responses_websockets_v2_mode).toBe('http_bridge')
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.openai_oauth_responses_websockets_v2_enabled).toBe(true)
  })

  it('allows saving apikey account when backend redacted api_key but credentials_status reports it exists', async () => {
    // 新前端 + 新后端：响应已脱敏，credentials 里没有 api_key，credentials_status.has_api_key=true
    const account = buildAccount()
    account.credentials = {
      base_url: 'https://api.openai.com',
      model_mapping: { 'gpt-5.2': 'gpt-5.2' }
    }
    account.credentials_status = { has_api_key: true }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    // 用户未输入新 key 时，payload 不应带 api_key，由后端合并保留旧值
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials).not.toHaveProperty('api_key')
  })

  it('allows saving apikey account against legacy backend without credentials_status', async () => {
    // 新前端 + 旧后端：credentials_status 缺失，但 credentials.api_key 仍是明文，应允许保存
    const account = buildAccount()
    // 显式确保没有 credentials_status
    expect(account.credentials_status).toBeUndefined()
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    // 旧后端响应未脱敏，原 api_key 会随 currentCredentials 一起传回去（旧行为，等价于无操作）
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials?.api_key).toBe('sk-test')
  })

  it('blocks apikey save when neither credentials_status nor legacy api_key indicates existence', async () => {
    const account = buildAccount()
    account.credentials = {
      base_url: 'https://api.openai.com'
    }
    // 既没有 credentials_status 也没有旧的 api_key
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })

    const wrapper = mountModal(account)

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).not.toHaveBeenCalled()
  })

  it('allows saving Vertex SA account when backend redacted service_account_json but credentials_status reports it exists', async () => {
    // 新前端 + 新后端：响应已脱敏，credentials 里没有 service_account_json，credentials_status.has_service_account_json=true
    const account = buildVertexAccount()
    account.credentials = {
      project_id: 'demo-project',
      client_email: 'sa@example.iam.gserviceaccount.com',
      location: 'us-central1',
      tier_id: 'vertex'
    }
    account.credentials_status = { has_service_account_json: true }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials?.project_id).toBe('demo-project')
  })

  it('allows saving Vertex SA account against legacy backend without credentials_status', async () => {
    // 新前端 + 旧后端：credentials_status 缺失，但 credentials.service_account_json 仍是明文，应允许保存
    const account = buildVertexAccount()
    expect(account.credentials_status).toBeUndefined()
    expect(account.credentials.service_account_json).toBeTruthy()
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
  })

  it('blocks Vertex SA save when neither credentials_status nor legacy json indicates existence', async () => {
    const account = buildVertexAccount()
    account.credentials = {
      project_id: 'demo-project',
      client_email: 'sa@example.iam.gserviceaccount.com',
      location: 'us-central1',
      tier_id: 'vertex'
    }
    // 既没有 credentials_status 也没有旧的 service_account_json
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })

    const wrapper = mountModal(account)

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).not.toHaveBeenCalled()
  })

  it('shows quota limit card for Vertex SA account and keeps quota limits on save', async () => {
    const account = buildVertexAccount()
    account.extra = { quota_limit: 200, quota_daily_limit: 20, quota_used: 35.5 }
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    expect(wrapper.findComponent({ name: 'QuotaLimitCard' }).exists()).toBe(true)

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    const extra = updateAccountMock.mock.calls[0]?.[1]?.extra
    expect(extra?.quota_limit).toBe(200)
    expect(extra?.quota_daily_limit).toBe(20)
    expect(extra?.quota_weekly_limit).toBeUndefined()
  })
  it('loads and submits Antigravity configured project fallback', async () => {
    const account = buildAntigravityAccount('configured-project')
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    const input = wrapper.get<HTMLInputElement>('[data-testid="antigravity-project-id-input"]')
    expect(input.element.value).toBe('configured-project')

    await input.setValue('  updated-project  ')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials?.antigravity_project_id).toBe(
      'updated-project'
    )
  })

  it('clears Antigravity configured project fallback when input is empty', async () => {
    const account = buildAntigravityAccount('configured-project')
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset()
    checkMixedChannelRiskMock.mockResolvedValue({ has_risk: false })
    updateAccountMock.mockResolvedValue(account)

    const wrapper = mountModal(account)
    const input = wrapper.get<HTMLInputElement>('[data-testid="antigravity-project-id-input"]')

    await input.setValue('')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials).not.toHaveProperty(
      'antigravity_project_id'
    )
  })

  it('renders a skeleton instead of the form while account details are loading', () => {
    const wrapper = mount(EditAccountModal, {
      props: { show: true, account: null, proxies: [], groups: [], loading: true },
      global: { stubs: { BaseDialog: BaseDialogStub, TotpStepUpDialog: true, Icon: true } }
    })
    expect(wrapper.find('[data-testid="edit-account-skeleton"]').exists()).toBe(true)
    expect(wrapper.find('form#edit-account-form').exists()).toBe(false)
    wrapper.unmount()
  })
})

describe('EditAccountModal OpenAI 自动使用重置卡', () => {
  beforeEach(() => {
    authIsSimpleMode.value = true
    updateAccountMock.mockReset()
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
  })

  afterEach(() => vi.useRealTimers())

  it('按最早未过期卡预览，并随分钟、小时和天的草稿实时更新', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-11-06T00:00:00Z'))
    const account = buildOpenAIOAuthParentAccount()
    account.extra = {
      auto_reset_credit_enabled: true,
      auto_reset_credit_expiry_enabled: true,
      auto_reset_credit_expiry_minutes: 1000,
      codex_reset_credit_snapshot: {
        available_count: 2,
        credits: [
          { expires_at: '2026-11-09T12:00:00Z' },
          { expires_at: '2026-11-05T12:00:00Z' },
          { expires_at: '2026-11-07T12:00:00Z' }
        ]
      }
    }
    const wrapper = mountModal(account)
    const triggerTime = () => wrapper.get('[data-testid="auto-reset-credit-trigger-at"]').attributes('datetime')
    expect(triggerTime()).toBe('2026-11-06T19:20:00.000Z')
    await wrapper.get('[data-testid="auto-reset-credit-expiry-value"]').setValue('2')
    await wrapper.get('[data-testid="auto-reset-credit-expiry-unit"]').setValue('60')
    expect(triggerTime()).toBe('2026-11-07T10:00:00.000Z')
    await wrapper.get('[data-testid="auto-reset-credit-expiry-value"]').setValue('1')
    await wrapper.get('[data-testid="auto-reset-credit-expiry-unit"]').setValue('1440')
    expect(triggerTime()).toBe('2026-11-06T12:00:00.000Z')
    await wrapper.get('[data-testid="auto-reset-credit-expiry-value"]').setValue('0')
    expect(wrapper.get('[data-testid="auto-reset-credit-expiry-preview"]').text()).toContain('autoResetCredit.expiryInvalid')
    expect(wrapper.find('[data-testid="auto-reset-credit-trigger-at"]').exists()).toBe(false)
    expect(updateAccountMock).not.toHaveBeenCalled()
    await setChecked(wrapper.get('[data-testid="auto-reset-credit-expiry-enabled"]'), false)
    expect(wrapper.find('[data-testid="auto-reset-credit-expiry-preview"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it.each([
    undefined,
    { available_count: 0, credits: [{ expires_at: '2026-11-07T12:00:00Z' }] },
    { available_count: 1, credits: [] },
    { available_count: 1, credits: [{ expires_at: 'invalid' }] },
    { available_count: 1, credits: [{ expires_at: '2026-11-07' }] },
    { available_count: 1, credits: [{ expires_at: '2026-11-07T12:00:00' }] },
    { available_count: 1, credits: [{ expires_at: '2027-02-30T12:00:00Z' }] },
    { available_count: 1, credits: [{}] },
    { available_count: 1, credits: [{ expires_at: '2026-11-06T00:00:00Z' }] }
  ])('缺失、无可用或无效卡信息时不编造触发时间：%j', (snapshot) => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-11-06T00:00:00Z'))
    const account = buildOpenAIOAuthParentAccount()
    account.extra = {
      auto_reset_credit_enabled: true,
      auto_reset_credit_expiry_enabled: true,
      codex_reset_credit_snapshot: snapshot
    }
    const wrapper = mountModal(account)
    expect(wrapper.get('[data-testid="auto-reset-credit-expiry-preview"]').text()).toContain('autoResetCredit.expiryPreviewUnavailable')
    expect(wrapper.find('[data-testid="auto-reset-credit-trigger-at"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('到达触发时间后提示下次检查，过期后移除时间，并在关闭弹窗后停止时钟', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-11-06T00:00:00Z'))
    const account = buildOpenAIOAuthParentAccount()
    account.extra = {
      auto_reset_credit_enabled: true,
      auto_reset_credit_expiry_enabled: true,
      auto_reset_credit_expiry_minutes: 1,
      codex_reset_credit_snapshot: {
        available_count: 1,
        credits: [{ expires_at: '2026-11-06T00:02:00Z' }]
      }
    }
    const wrapper = mountModal(account)
    expect(wrapper.get('[data-testid="auto-reset-credit-trigger-at"]').attributes('datetime')).toBe('2026-11-06T00:01:00.000Z')
    await vi.advanceTimersByTimeAsync(60_000)
    expect(wrapper.get('[data-testid="auto-reset-credit-expiry-preview"]').text()).toContain('autoResetCredit.expiryPreviewDue')
    expect(wrapper.find('[data-testid="auto-reset-credit-trigger-at"]').exists()).toBe(false)
    await vi.advanceTimersByTimeAsync(60_000)
    expect(wrapper.get('[data-testid="auto-reset-credit-expiry-preview"]').text()).toContain('autoResetCredit.expiryPreviewUnavailable')
    await wrapper.setProps({ show: false })
    expect(vi.getTimerCount()).toBe(0)
    wrapper.unmount()
  })

  it('仅对 OpenAI OAuth 母账号显示，默认关闭且阈值为 100/100', () => {
    const parent = mountModal(buildOpenAIOAuthParentAccount())
    expect(parent.find('[data-testid="auto-reset-credit-settings"]').exists()).toBe(true)
    expect((parent.get('[data-testid="auto-reset-credit-5h-threshold"]').element as HTMLInputElement).value).toBe('100')
    expect((parent.get('[data-testid="auto-reset-credit-7d-threshold"]').element as HTMLInputElement).value).toBe('100')
    expect(parent.get('[data-testid="auto-reset-credit-5h-threshold"]').attributes('disabled')).toBeDefined()
    expect(isChecked(parent.get('[data-testid="auto-reset-credit-5h-enabled"]'))).toBe(true)
    expect(isChecked(parent.get('[data-testid="auto-reset-credit-7d-enabled"]'))).toBe(true)
    expect(isChecked(parent.get('[data-testid="auto-reset-credit-expiry-enabled"]'))).toBe(false)
    parent.unmount()

    for (const account of [buildAccount(), buildOpenAISetupTokenAccount(), buildOpenAISparkShadowAccount()]) {
      const wrapper = mountModal(account)
      expect(wrapper.find('[data-testid="auto-reset-credit-settings"]').exists()).toBe(false)
      wrapper.unmount()
    }
  })

  it('独立保存两个阈值，并禁止把运行态回写到管理请求', async () => {
    const account = buildOpenAIOAuthParentAccount()
    account.extra = {
      codex_auto_reset_credit_state: {
        status: 'success',
        trigger_window: '5h',
        available_count: 1
      }
    }
    updateAccountMock.mockResolvedValue(account)
    const wrapper = mountModal(account)

    await wrapper.get('[data-testid="auto-reset-credit-enabled"]').trigger('click')
    await wrapper.get('[data-testid="auto-reset-credit-5h-threshold"]').setValue('75.5')
    await wrapper.get('[data-testid="auto-reset-credit-7d-threshold"]').setValue('92')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    const extra = updateAccountMock.mock.calls[0]?.[1]?.extra
    expect(extra).toMatchObject({
      auto_reset_credit_enabled: true,
      auto_reset_credit_5h_disabled: false,
      auto_reset_credit_7d_disabled: false,
      auto_reset_credit_expiry_enabled: false,
      auto_reset_credit_expiry_minutes: 60,
      auto_reset_credit_5h_threshold: 0.755,
      auto_reset_credit_7d_threshold: 0.92
    })
    expect(extra).not.toHaveProperty('codex_auto_reset_credit_state')
    wrapper.unmount()
  })

  it('开启后拒绝超出 0.1–100 范围的任一阈值', async () => {
    const wrapper = mountModal(buildOpenAIOAuthParentAccount())
    await wrapper.get('[data-testid="auto-reset-credit-enabled"]').trigger('click')
    await wrapper.get('[data-testid="auto-reset-credit-5h-threshold"]').setValue('0')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    expect(updateAccountMock).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('仅开启 7d 时禁用 5h 输入，忽略被关闭条件的无效草稿', async () => {
    const account = buildOpenAIOAuthParentAccount()
    updateAccountMock.mockResolvedValue(account)
    const wrapper = mountModal(account)
    await wrapper.get('[data-testid="auto-reset-credit-enabled"]').trigger('click')
    await wrapper.get('[data-testid="auto-reset-credit-5h-threshold"]').setValue('0')
    await setChecked(wrapper.get('[data-testid="auto-reset-credit-5h-enabled"]'), false)
    await wrapper.get('[data-testid="auto-reset-credit-7d-threshold"]').setValue('90')
    expect(wrapper.get('[data-testid="auto-reset-credit-5h-threshold"]').attributes('disabled')).toBeDefined()
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).toMatchObject({
      auto_reset_credit_5h_disabled: true,
      auto_reset_credit_7d_disabled: false,
      auto_reset_credit_5h_threshold: 1,
      auto_reset_credit_7d_threshold: 0.9,
      auto_reset_credit_expiry_enabled: false
    })
    wrapper.unmount()
  })

  it.each([
    { value: 15, unit: 1, minutes: 15 },
    { value: 2, unit: 60, minutes: 120 },
    { value: 3, unit: 1440, minutes: 4320 }
  ])('到期策略独立使用 $value × $unit 分钟并往返保存', async ({ value, unit, minutes }) => {
    const account = buildOpenAIOAuthParentAccount()
    updateAccountMock.mockResolvedValue(account)
    const wrapper = mountModal(account)
    await wrapper.get('[data-testid="auto-reset-credit-enabled"]').trigger('click')
    await setChecked(wrapper.get('[data-testid="auto-reset-credit-5h-enabled"]'), false)
    await setChecked(wrapper.get('[data-testid="auto-reset-credit-7d-enabled"]'), false)
    await setChecked(wrapper.get('[data-testid="auto-reset-credit-expiry-enabled"]'), true)
    await wrapper.get('[data-testid="auto-reset-credit-expiry-value"]').setValue(String(value))
    await wrapper.get('[data-testid="auto-reset-credit-expiry-unit"]').setValue(String(unit))
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    const extra = updateAccountMock.mock.calls[0]?.[1]?.extra
    expect(extra).toMatchObject({
      auto_reset_credit_enabled: true,
      auto_reset_credit_5h_disabled: true,
      auto_reset_credit_7d_disabled: true,
      auto_reset_credit_expiry_enabled: true,
      auto_reset_credit_expiry_minutes: minutes
    })
    wrapper.unmount()
    const loaded = mountModal({ ...account, extra })
    expect((loaded.get('[data-testid="auto-reset-credit-expiry-value"]').element as HTMLInputElement).value).toBe(String(value))
    expect((loaded.get('[data-testid="auto-reset-credit-expiry-unit"]').element as HTMLSelectElement).value).toBe(String(unit))
    loaded.unmount()
  })

  it.each(['0', '-1', '1.5', '525601', ''])('拒绝无效的到期提前分钟数 %s', async (value) => {
    const wrapper = mountModal(buildOpenAIOAuthParentAccount())
    await wrapper.get('[data-testid="auto-reset-credit-enabled"]').trigger('click')
    await setChecked(wrapper.get('[data-testid="auto-reset-credit-expiry-enabled"]'), true)
    await wrapper.get('[data-testid="auto-reset-credit-expiry-unit"]').setValue('1')
    await wrapper.get('[data-testid="auto-reset-credit-expiry-value"]').setValue(value)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    expect(updateAccountMock).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('允许关闭全部触发条件，并在切换账号后恢复该账号的配置', async () => {
    const account = buildOpenAIOAuthParentAccount()
    account.extra = {
      auto_reset_credit_enabled: true,
      auto_reset_credit_5h_disabled: true,
      auto_reset_credit_7d_disabled: true,
      auto_reset_credit_expiry_enabled: false,
      auto_reset_credit_expiry_minutes: 4320
    }
    updateAccountMock.mockResolvedValue(account)
    const wrapper = mountModal(account)
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).toMatchObject(account.extra)
    await wrapper.setProps({ account: { ...buildOpenAIOAuthParentAccount(), id: 999, extra: {} } })
    expect(wrapper.get('[data-testid="auto-reset-credit-enabled"]').attributes('aria-checked')).toBe('false')
    expect(isChecked(wrapper.get('[data-testid="auto-reset-credit-5h-enabled"]'))).toBe(true)
    expect(isChecked(wrapper.get('[data-testid="auto-reset-credit-7d-enabled"]'))).toBe(true)
    expect(isChecked(wrapper.get('[data-testid="auto-reset-credit-expiry-enabled"]'))).toBe(false)
    expect((wrapper.get('[data-testid="auto-reset-credit-expiry-value"]').element as HTMLInputElement).value).toBe('1')
    expect((wrapper.get('[data-testid="auto-reset-credit-expiry-unit"]').element as HTMLSelectElement).value).toBe('60')
    wrapper.unmount()
  })

  it('lets a native Gemini API key enable custom protocol without changing platform', async () => {
    const account = buildAccount()
    account.platform = 'gemini'
    account.type = 'apikey'
    account.credentials = {
      api_key: 'AIza-test',
      base_url: 'https://generativelanguage.googleapis.com',
      tier_id: 'aistudio_free'
    }
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })

    const wrapper = mountModal(account)
    expect(wrapper.find('[data-testid="gemini-custom-protocol"]').exists()).toBe(true)
    await setChecked(wrapper.get('[data-testid="gemini-custom-protocol"]'), true)
    await flushPromises()

    const responsesButton = wrapper.findAll('button').find((button) =>
      button.text() === 'admin.accounts.cnProviders.apiProtocol.responses'
    )
    expect(responsesButton).toBeTruthy()
    await responsesButton!.trigger('click')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.platform).toBeUndefined()
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials).toMatchObject({
      api_protocol: 'responses'
    })
    wrapper.unmount()
  })
})

describe('EditAccountModal section nav', () => {
  beforeEach(() => {
    revealAPIKeyMock.mockReset()
  })

  it('shows one section at a time and switches from the nav', async () => {
    const wrapper = mountModal(buildAccount())
    await flushPromises()
    const visible = () => wrapper.findAll('[data-edit-section]').filter((el) => (el.element as HTMLElement).style.display !== 'none').map((el) => el.attributes('data-edit-section'))
    expect(visible()).toEqual(['basic'])

    const tab = wrapper.get('[data-testid="edit-section-nav"]').findAll('button').find((b) => b.text() === 'admin.accounts.formSections.models')
    expect(tab).toBeDefined()
    await tab!.trigger('mousedown')
    await tab!.trigger('click')
    await flushPromises()
    expect(visible()).toEqual(['models'])
    // fields in hidden sections stay mounted, so the payload does not depend on the visible section
    expect(wrapper.find('[data-edit-section="basic"] [data-tour="edit-account-form-name"]').exists()).toBe(true)
  })

  // The dense sections keep their SettingPanel mounted even when every group inside is hidden by
  // its own condition. Such a section has nothing to show, so it must not get a tab: an Anthropic
  // OAuth account has no forwarding setting at all, and used to land on an empty page.
  it('offers no tab for a section whose settings are all hidden', async () => {
    const tabs = (wrapper: ReturnType<typeof mountModal>) =>
      wrapper.get('[data-testid="edit-section-nav"]').findAll('button').map((b) => b.text())

    const anthropicOAuth = { ...buildAccount(), platform: 'anthropic', type: 'oauth', credentials: {} }
    const empty = mountModal(anthropicOAuth)
    await flushPromises()
    expect(empty.find('[data-edit-section="forwarding"] .setting-group').exists()).toBe(false)
    expect(tabs(empty)).not.toContain('admin.accounts.editSections.forwarding')
    expect(tabs(empty)).toContain('admin.accounts.advancedOptions')
    empty.unmount()

    // An API-key account does have forwarding settings: the tab stays.
    const withSettings = mountModal(buildAccount())
    await flushPromises()
    expect(withSettings.find('[data-edit-section="forwarding"] .setting-group').exists()).toBe(true)
    expect(tabs(withSettings)).toContain('admin.accounts.editSections.forwarding')
    withSettings.unmount()
  })
  it('reveals the stored API key through the backend and keeps it out of the save payload', async () => {
    const account = buildAccount()
    account.credentials = { base_url: 'https://api.openai.com' }
    account.credentials_status = { has_api_key: true }
    revealAPIKeyMock.mockResolvedValue({ credential_key: 'api_key', value: 'sk-live-secret' })
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })

    const wrapper = mountModal(account)
    const apiKeyInput = () => wrapper.get<HTMLInputElement>('input[autocomplete="new-password"]')
    expect(apiKeyInput().attributes('type')).toBe('password')

    await wrapper.get('[data-testid="edit-api-key-visibility"]').trigger('click')
    await flushPromises()

    expect(revealAPIKeyMock).toHaveBeenCalledWith(1)
    expect(apiKeyInput().attributes('type')).toBe('text')
    expect(apiKeyInput().element.value).toBe('sk-live-secret')

    await wrapper.get('[data-testid="edit-api-key-copy"]').trigger('click')
    await flushPromises()
    expect(writeText).toHaveBeenCalledWith('sk-live-secret')

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.credentials?.api_key).toBeUndefined()
    wrapper.unmount()
  })

  it('clears revealed key material after auto-hide and re-verifies before a later copy', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    const account = buildAccount()
    account.credentials = { base_url: 'https://api.openai.com' }
    account.credentials_status = { has_api_key: true }
    revealAPIKeyMock
      .mockResolvedValueOnce({ credential_key: 'api_key', value: 'sk-first-secret' })
      .mockResolvedValueOnce({ credential_key: 'api_key', value: 'sk-second-secret' })
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })

    const wrapper = mountModal(account)
    const apiKeyInput = () => wrapper.get<HTMLInputElement>('input[autocomplete="new-password"]')
    await wrapper.get('[data-testid="edit-api-key-visibility"]').trigger('click')
    await flushPromises()
    expect(apiKeyInput().element.value).toBe('sk-first-secret')

    await vi.advanceTimersByTimeAsync(60_001)
    await flushPromises()
    expect(apiKeyInput().attributes('type')).toBe('password')
    expect(apiKeyInput().element.value).toBe('')

    await wrapper.get('[data-testid="edit-api-key-copy"]').trigger('click')
    await flushPromises()
    expect(revealAPIKeyMock).toHaveBeenCalledTimes(2)
    expect(writeText).toHaveBeenCalledWith('sk-second-secret')
    wrapper.unmount()
  })

  it('does not offer API key reveal controls for OAuth accounts', async () => {
    const account = buildAccount()
    account.type = 'oauth'
    account.credentials = { access_token: 'hidden' }
    const wrapper = mountModal(account)
    expect(wrapper.find('[data-testid="edit-api-key-visibility"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="edit-api-key-copy"]').exists()).toBe(false)
    expect(revealAPIKeyMock).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('does not clobber unconfigured model_whitelist_auto_sync on unrelated apikey edits and saves explicit changes', async () => {
    updateAccountMock.mockReset().mockResolvedValue(buildAccount())
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })

    // Unconfigured apikey account inherits global default_interval_hours and must NOT stamp interval_hours: 1 on save.
    const unconfiguredAcc = buildAccount()
    unconfiguredAcc.extra = {}
    const unconfiguredWrapper = mountModal(unconfiguredAcc)
    await flushPromises()
    await unconfiguredWrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.model_whitelist_auto_sync).toBeUndefined()
    unconfiguredWrapper.unmount()

    // Explicit per-account interval change is persisted verbatim.
    updateAccountMock.mockReset().mockResolvedValue(buildAccount())
    const configuredAcc = buildAccount()
    configuredAcc.extra = {
      model_whitelist_auto_sync: {
        enabled: true,
        interval_hours: 12,
        mode: 'whitelist'
      }
    }
    const apiWrapper = mountModal(configuredAcc)
    await flushPromises()
    await apiWrapper.get('[data-testid="model-auto-sync-interval"]').setValue('24')
    await flushPromises()
    await apiWrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.model_whitelist_auto_sync).toEqual({
      enabled: true,
      interval_hours: 24,
      mode: 'whitelist'
    })
    apiWrapper.unmount()

    // Switching back to Follow global default clears the explicit override with null.
    updateAccountMock.mockReset().mockResolvedValue(buildAccount())
    const resetWrapper = mountModal(configuredAcc)
    await flushPromises()
    await resetWrapper.get('[data-testid="model-auto-sync-interval"]').setValue('default')
    await flushPromises()
    await resetWrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.model_whitelist_auto_sync).toBeNull()
    resetWrapper.unmount()

    // Non-apikey accounts never write model_whitelist_auto_sync.
    updateAccountMock.mockReset().mockResolvedValue(buildAccount())
    const oauthAcc = buildAccount()
    oauthAcc.type = 'oauth'
    oauthAcc.credentials = { access_token: 'hidden' }
    oauthAcc.extra = {}
    const oauthWrapper = mountModal(oauthAcc)
    await flushPromises()
    await oauthWrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.model_whitelist_auto_sync).toBeUndefined()
    oauthWrapper.unmount()
  })

  it('submits upstream_rate_guard config when enabled with custom threshold', async () => {
    updateAccountMock.mockReset().mockResolvedValue(buildAccount())
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })

    const account = buildAccount()
    account.extra = {
      upstream_rate_guard: {
        enabled: true,
        mode: 'custom',
        max_rate_multiplier: 1.35,
        auto_resume: false
      }
    }
    const wrapper = mountModal(account)
    await flushPromises()
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.upstream_rate_guard).toEqual({
      enabled: true,
      mode: 'custom',
      max_rate_multiplier: 1.35,
      auto_resume: false
    })
    wrapper.unmount()
  })

  it('hydrates and submits upstream_balance_alert config while stripping server state', async () => {
    updateAccountMock.mockReset().mockResolvedValue(buildAccount())
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })

    const account = buildAccount()
    account.extra = {
      upstream_balance_alert: {
        enabled: true,
        threshold: 25,
        cooldown_minutes: 120,
        notify_email: true,
        notify_bark: false,
        custom_emails: ['ops@example.com']
      },
      upstream_balance_alert_state: {
        alerting: true,
        last_balance: 5,
        unit: 'USD',
        last_notified_at: '2026-12-06T10:00:00Z'
      },
      upstream_balance_pause: {
        at: '2026-12-06T10:05:00Z',
        reason: 'low_balance',
        threshold: 2,
        balance: 1.5,
        unit: 'USD',
        consecutive_low_count: 2,
        observed_at: '2026-12-06T10:04:00Z'
      }
    }
    const wrapper = mountModal(account)
    await flushPromises()
    expect(wrapper.find('[data-testid="upstream-balance-alert-card"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="upstream-balance-alert-auto-paused-banner"]').exists()).toBe(true)

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.upstream_balance_alert).toEqual({
      enabled: true,
      threshold: 25,
      cooldown_minutes: 120,
      notify_email: true,
      notify_bark: false,
      custom_emails: ['ops@example.com'],
      auto_pause_enabled: false,
      auto_pause_confirm_count: 2,
      auto_resume_enabled: false
    })
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.upstream_balance_alert_state).toBeUndefined()
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.upstream_balance_pause).toBeUndefined()
    wrapper.unmount()
  })

  it('hydrates and submits low-balance auto-pause fields when enabled', async () => {
    updateAccountMock.mockReset().mockResolvedValue(buildAccount())
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })

    const account = buildAccount()
    account.extra = {
      upstream_balance_alert: {
        enabled: true,
        threshold: 20,
        cooldown_minutes: 60,
        notify_email: true,
        notify_bark: true,
        auto_pause_enabled: true,
        auto_pause_threshold: 2,
        auto_pause_confirm_count: 3,
        auto_resume_enabled: true
      }
    }
    const wrapper = mountModal(account)
    await flushPromises()

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.upstream_balance_alert).toEqual({
      enabled: true,
      threshold: 20,
      cooldown_minutes: 60,
      notify_email: true,
      notify_bark: true,
      auto_pause_enabled: true,
      auto_pause_threshold: 2,
      auto_pause_confirm_count: 3,
      auto_resume_enabled: true
    })
    wrapper.unmount()
  })

  it('forces auto_pause_enabled=false on submit when top-level upstream_balance_alert is turned off', async () => {
    updateAccountMock.mockReset().mockResolvedValue(buildAccount())
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })

    const account = buildAccount()
    account.extra = {
      upstream_balance_alert: {
        enabled: true,
        threshold: 20,
        cooldown_minutes: 60,
        notify_email: true,
        notify_bark: true,
        auto_pause_enabled: true,
        auto_pause_threshold: null,
        auto_pause_confirm_count: 3,
        auto_resume_enabled: true
      }
    }
    const wrapper = mountModal(account)
    await flushPromises()

    await wrapper.get('[data-testid="upstream-balance-alert-enabled"]').trigger('click')
    await flushPromises()
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.upstream_balance_alert).toEqual({
      enabled: false,
      threshold: 20,
      cooldown_minutes: 60,
      notify_email: true,
      notify_bark: true,
      auto_pause_enabled: false,
      auto_pause_confirm_count: 3,
      auto_resume_enabled: true
    })
    wrapper.unmount()
  })

  it('passes live probe balance unit to UpstreamBalanceAlertCard when alert state is absent', async () => {
    const account = buildAccount()
    account.extra = {
      upstream_billing_probe: {
        status: 'ok',
        last_attempt_at: '2026-12-06T10:00:00Z',
        next_probe_at: '2026-12-06T10:30:00Z',
        balance: {
          status: 'ok',
          last_attempt_at: '2026-12-06T10:00:00Z',
          data: { remaining: 88, unit: 'CNY' }
        }
      },
      upstream_balance_alert: {
        enabled: true,
        threshold: 25,
        cooldown_minutes: 60,
        notify_email: true,
        notify_bark: true,
        custom_emails: []
      }
    }
    const wrapper = mountModal(account)
    await flushPromises()
    expect(wrapper.get('[data-testid="upstream-balance-alert-card"]').text()).toContain('< ¥25')
    wrapper.unmount()
  })

  it('allows clearing concurrency (#9308) and toggles openai_ignore_default_service_tier_downgrade (#9367) for OpenAI API Key accounts', async () => {
    const account = buildAccount()
    account.platform = 'openai'
    account.type = 'apikey'
    account.concurrency = 10
    account.credentials = {
      ...(account.credentials as Record<string, unknown>),
      base_url: 'https://codex-relay.example.test/v1'
    }
    account.extra = {}
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    const wrapper = mountModal(account)
    await flushPromises()

    // Custom base URL shows the downgrade hint while toggle is off
    expect(wrapper.find('[data-testid="openai-ignore-default-service-tier-downgrade-hint"]').exists()).toBe(true)

    const concurrencyInput = wrapper.get<HTMLInputElement>('[data-testid="account-concurrency-input"]')
    await concurrencyInput.setValue('')
    expect(concurrencyInput.element.value).toBe('')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    expect(updateAccountMock).not.toHaveBeenCalled()

    await concurrencyInput.setValue('25')
    await wrapper.get('[data-testid="openai-ignore-default-service-tier-downgrade-toggle"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="openai-ignore-default-service-tier-downgrade-hint"]').exists()).toBe(false)

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.concurrency).toBe(25)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.openai_ignore_default_service_tier_downgrade).toBe(true)
    wrapper.unmount()
  })

  it('切回官方地址时停用并清除中转档位设置', async () => {
    const account = {
      ...buildAccount(),
      platform: 'openai' as const,
      type: 'apikey' as const,
      credentials: { api_key: 'test-key-must-not-leak', base_url: 'https://relay.example/v1' },
      extra: { openai_ignore_default_service_tier_downgrade: true }
    }
    updateAccountMock.mockReset().mockResolvedValue(account)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })
    const wrapper = mountModal(account)
    await flushPromises()
    const toggle = wrapper.get('[data-testid="openai-ignore-default-service-tier-downgrade-toggle"]')
    expect(toggle.attributes('aria-checked')).toBe('true')
    await wrapper.get('input[placeholder="https://api.openai.com"]').setValue('https://api.openai.com/v1')
    expect(toggle.attributes('disabled')).toBeDefined()
    expect(toggle.attributes('aria-checked')).toBe('false')
    await wrapper.get('input[placeholder="https://api.openai.com"]').setValue('https://another-relay.example/v1')
    expect(toggle.attributes('disabled')).toBeUndefined()
    expect(toggle.attributes('aria-checked')).toBe('false')
    await wrapper.get('input[placeholder="https://api.openai.com"]').setValue('https://api.openai.com/v1')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra).not.toHaveProperty(
      'openai_ignore_default_service_tier_downgrade'
    )
    wrapper.unmount()
  })

  it('auto-enables upstream billing probe when enabling upstream_balance_alert and does not disable unset probe on unrelated edits (#1068)', async () => {
    // 1. Legacy account with unset upstream_billing_probe_enabled: unrelated submit must NOT send false.
    const legacyAcc = buildAccount()
    legacyAcc.extra = {}
    updateAccountMock.mockReset().mockResolvedValue(legacyAcc)
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })

    const wrapper1 = mountModal(legacyAcc)
    await flushPromises()
    await wrapper1.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]).not.toHaveProperty('upstream_billing_probe_enabled')
    wrapper1.unmount()

    // 2. Enabling upstream_balance_alert automatically turns on upstream_billing_probe_enabled.
    const alertAcc = buildAccount()
    alertAcc.extra = {}
    updateAccountMock.mockReset().mockResolvedValue(alertAcc)
    const wrapper2 = mountModal(alertAcc)
    await flushPromises()
    const probeToggle = wrapper2.get('[data-testid="upstream-billing-auto-probe"]')
    expect(probeToggle.attributes('aria-checked')).toBe('false')

    await wrapper2.get('[data-testid="upstream-balance-alert-enabled"]').trigger('click')
    await flushPromises()
    expect(probeToggle.attributes('aria-checked')).toBe('true')

    await wrapper2.get<HTMLInputElement>('[data-testid="upstream-balance-alert-threshold"]').setValue('15')
    await flushPromises()
    await wrapper2.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.upstream_billing_probe_enabled).toBe(true)
    expect(updateAccountMock.mock.calls[0]?.[1]?.extra?.upstream_balance_alert).toMatchObject({
      enabled: true,
      threshold: 15,
      notify_email: true
    })
    wrapper2.unmount()
  })

  it('locks tabbed edit form minimum height to prevent centered modal bounce when deleting models', async () => {
    const wrapper = mountModal(buildAccount())
    await flushPromises()

    const form = wrapper.get('form#edit-account-form')
    expect(form.classes()).toContain('min-h-[min(680px,calc(95dvh_-_11rem))]')
    expect(form.classes()).toContain('sm:min-h-[min(680px,calc(90dvh_-_9.75rem))]')
    wrapper.unmount()
  })

  it('triggers immediate probe after API key rotation and merges synced_rate_multiplier + supports per-account probe intervals (#1232, #1238)', async () => {
    const account = {
      ...buildAccount(),
      id: 42,
      rate_multiplier: 0.3,
      credentials: { api_key: 'test-old-key', base_url: 'https://relay.example/v1' },
      extra: {
        upstream_billing_probe_enabled: true,
        upstream_billing_rate_sync_enabled: true,
        upstream_billing_probe_interval_minutes: 30,
      },
    }
    updateAccountMock.mockReset().mockResolvedValue({ ...account })
    probeUpstreamBillingMock.mockReset().mockResolvedValue({
      account_id: 42,
      snapshot: {
        status: 'ok',
        synced_rate_multiplier: 0.4,
        last_attempt_at: '2026-12-16T00:00:00Z',
        next_probe_at: '2026-12-16T00:15:00Z',
      },
    })
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })

    const wrapper = mountModal(account)
    await flushPromises()

    // Rotate API key and customize probe intervals
    const apiKeyInput = wrapper.find('input[type="password"]')
    await apiKeyInput.setValue('test-new-key-04')
    await wrapper.get<HTMLInputElement>('[data-testid="upstream-billing-probe-interval-input"]').setValue('15')
    await wrapper.get<HTMLInputElement>('[data-testid="upstream-billing-probe-balance-interval-input"]').setValue('45')
    await flushPromises()

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.upstream_billing_probe_interval_minutes).toBe(15)
    expect(updateAccountMock.mock.calls[0]?.[1]?.upstream_billing_probe_balance_interval_minutes).toBe(45)
    expect(updateAccountMock.mock.calls[0]?.[1]?.skip_auto_probe).toBe(true)
    expect(probeUpstreamBillingMock).toHaveBeenCalledTimes(1)
    expect(probeUpstreamBillingMock).toHaveBeenCalledWith(42)

    const emitted = wrapper.emitted('updated')
    expect(emitted).toBeTruthy()
    const updatedAcc = emitted?.[0]?.[0] as any
    expect(updatedAcc.rate_multiplier).toBe(0.4)
    expect(updatedAcc.extra?.upstream_billing_probe?.synced_rate_multiplier).toBe(0.4)
    wrapper.unmount()
  })

  it('does not overwrite manual rate_multiplier with probe synced_rate_multiplier when rate sync is disabled', async () => {
    const account = {
      ...buildAccount(),
      id: 43,
      rate_multiplier: 0.75,
      credentials: { api_key: 'test-old-key', base_url: 'https://relay.example/v1' },
      extra: {
        upstream_billing_probe_enabled: true,
        upstream_billing_rate_sync_enabled: false,
      },
    }
    updateAccountMock.mockReset().mockResolvedValue({ ...account, rate_multiplier: 0.75 })
    probeUpstreamBillingMock.mockReset().mockResolvedValue({
      account_id: 43,
      snapshot: {
        status: 'ok',
        synced_rate_multiplier: 0.99,
        last_attempt_at: '2026-12-16T00:00:00Z',
        next_probe_at: '2026-12-16T00:30:00Z',
      },
    })
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })

    const wrapper = mountModal(account)
    await flushPromises()

    const apiKeyInput = wrapper.find('input[type="password"]')
    await apiKeyInput.setValue('test-rotated-key-manual-rate')
    await flushPromises()

    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(probeUpstreamBillingMock).toHaveBeenCalledTimes(1)
    const emitted = wrapper.emitted('updated')
    expect(emitted).toBeTruthy()
    const updatedAcc = emitted?.[0]?.[0] as any
    expect(updatedAcc.rate_multiplier).toBe(0.75)
    expect(updatedAcc.extra?.upstream_billing_probe?.status).toBe('ok')
    wrapper.unmount()
  })

  it('normalizes legacy load_factor=0 to blank and preserves newly typed positive values', async () => {
    const account = {
      ...buildAccount(),
      id: 44,
      concurrency: 6,
      load_factor: 0
    }
    updateAccountMock.mockReset().mockResolvedValue({ ...account, load_factor: 25 })
    checkMixedChannelRiskMock.mockReset().mockResolvedValue({ has_risk: false })

    const wrapper = mountModal(account)
    await flushPromises()

    const lfInput = wrapper.get<HTMLInputElement>('[data-testid="account-load-factor-input"]')
    expect(lfInput.element.value).toBe('')
    expect(lfInput.attributes('placeholder')).toBe('6')

    // Typing a positive value from blank must not be wiped and submits that number.
    await lfInput.setValue('25')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(updateAccountMock).toHaveBeenCalledTimes(1)
    expect(updateAccountMock.mock.calls[0]?.[1]?.load_factor).toBe(25)

    // Clearing load_factor sends 0 (backend clear sentinel -> NULL).
    await lfInput.setValue('')
    await wrapper.get('form#edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(updateAccountMock).toHaveBeenCalledTimes(2)
    expect(updateAccountMock.mock.calls[1]?.[1]?.load_factor).toBe(0)
    wrapper.unmount()
  })

})
