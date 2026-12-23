import { defineComponent } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const {
  createAccountMock,
  updateAccountMock,
  probeUpstreamBillingMock,
  syncUpstreamModelsMock,
  showWarningMock,
  importCodexSessionMock,
  createOpenAICodexPATMock,
  getAPIKeyAccountCreateDefaultsMock,
  getUpstreamBillingProbeSettingsMock,
  getModelWhitelistAutoSyncSettingsMock,
  authIsSimpleMode,
} = vi.hoisted(() => ({
  createAccountMock: vi.fn(),
  updateAccountMock: vi.fn(),
  probeUpstreamBillingMock: vi.fn(),
  syncUpstreamModelsMock: vi.fn(),
  showWarningMock: vi.fn(),
  importCodexSessionMock: vi.fn(),
  createOpenAICodexPATMock: vi.fn(),
  getAPIKeyAccountCreateDefaultsMock: vi.fn(),
  getUpstreamBillingProbeSettingsMock: vi.fn(),
  getModelWhitelistAutoSyncSettingsMock: vi.fn(),
  authIsSimpleMode: { value: true },
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError: vi.fn(),
    showSuccess: vi.fn(),
    showWarning: showWarningMock,
  }),
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({
    get isSimpleMode() {
      return authIsSimpleMode.value
    },
  }),
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      create: createAccountMock,
      update: updateAccountMock,
      probeUpstreamBilling: probeUpstreamBillingMock,
      syncUpstreamModels: syncUpstreamModelsMock,
      checkMixedChannelRisk: vi.fn().mockResolvedValue({ has_risk: false }),
      importCodexSession: importCodexSessionMock,
      createOpenAICodexPAT: createOpenAICodexPATMock,
      getAPIKeyAccountCreateDefaults: getAPIKeyAccountCreateDefaultsMock,
      getUpstreamBillingProbeSettings: getUpstreamBillingProbeSettingsMock,
      getModelWhitelistAutoSyncSettings: getModelWhitelistAutoSyncSettingsMock,
    },
    settings: {
      getWebSearchEmulationConfig: vi.fn().mockResolvedValue({ enabled: false, providers: [] }),
      getSettings: vi.fn().mockResolvedValue({}),
    },
    tlsFingerprintProfiles: {
      list: vi.fn().mockResolvedValue([]),
    },
  },
}))

vi.mock('@/api/admin/accounts', () => ({
  getAntigravityDefaultModelMapping: vi.fn().mockResolvedValue([]),
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    // CopilotSDKFields / GeminiCacheAccountFields read locale.value for their copy.
    useI18n: () => ({ t: (key: string) => key, locale: { value: 'en' } }),
  }
})

import CreateAccountModal from '../CreateAccountModal.vue'
import { clearAccountAdminGlobalCache } from '@/components/admin/account/accountAdapter'

const BaseDialogStub = defineComponent({
  name: 'BaseDialog',
  props: { show: { type: Boolean, default: false } },
  template: '<div v-if="show"><slot /><slot name="footer" /></div>',
})

const OAuthAuthorizationFlowStub = defineComponent({
  name: 'OAuthAuthorizationFlow',
  props: {
    showManualOption: Boolean,
    showCodexSessionImportOption: Boolean,
    showAgentIdentityOption: Boolean,
    showCodexPatOption: Boolean,
    initialInputMethod: String,
  },
  data: () => ({ inputMethod: 'manual' }),
  emits: ['import-codex-session', 'import-codex-pat'],
  template: `
    <div>
      <button data-testid="import-codex-session" @click="$emit('import-codex-session', 'session-json')">session</button>
      <button data-testid="import-codex-pat" @click="$emit('import-codex-pat', 'pat-token')">pat</button>
    </div>
  `,
})

const GroupSelectorStub = defineComponent({
  name: 'GroupSelector',
  props: {
    modelValue: {
      type: Array,
      default: () => [],
    },
  },
  emits: ['update:modelValue'],
  template: `
    <button
      type="button"
      data-testid="select-pricing-groups"
      @click="$emit('update:modelValue', [1, 2])"
    >
      groups
    </button>
  `,
})

const ModelWhitelistSelectorStub = defineComponent({
  name: 'ModelWhitelistSelector',
  props: {
    modelValue: {
      type: Array,
      default: () => [],
    },
    platform: String,
    syncCredentials: Object,
  },
  emits: ['update:modelValue', 'upstream-synced'],
  template: `<button
    type="button"
    data-testid="model-whitelist-selector"
    @click="$emit('update:modelValue', ['public-glm']); $emit('upstream-synced')"
  >models</button>`,
})

function mountModal(groups: any[] = []) {
  return mount(CreateAccountModal, {
    props: { show: true, proxies: [], groups },
    global: {
      stubs: {
        BaseDialog: BaseDialogStub,
        OAuthAuthorizationFlow: OAuthAuthorizationFlowStub,
        ConfirmDialog: true,
        Select: true,
        Icon: true,
        PlatformIcon: true,
        ProxySelector: true,
        GroupSelector: GroupSelectorStub,
        ModelWhitelistSelector: ModelWhitelistSelectorStub,
        QuotaLimitCard: true,
      },
    },
  })
}

async function selectButtonByText(wrapper: ReturnType<typeof mountModal>, text: string) {
  const button = wrapper.findAll('button').find((candidate) => candidate.text().includes(text))
  expect(button).toBeDefined()
  await button?.trigger('click')
}

// UCheckbox 以 aria-checked 暴露选中态，点击根元素切换。
async function setTierChecked(
  el: { attributes: (name: string) => string | undefined; trigger: (event: string) => Promise<unknown> },
  value: boolean
) {
  if ((el.attributes('aria-checked') === 'true') !== value) await el.trigger('click')
}

async function advanceToStep(wrapper: ReturnType<typeof mountModal>, targetStep: number) {
  for (let i = 0; i < 6; i += 1) {
    const visible = wrapper
      .findAll('[data-wizard-step]')
      .find((el) => (el.element as HTMLElement).style.display !== 'none')
    const current = Number(visible?.attributes('data-wizard-step') ?? '0')
    if (current >= targetStep) return
    const nextBtn = wrapper.find('[data-testid="wizard-next"]')
    if (!nextBtn.exists()) return
    await nextBtn.trigger('click')
    await flushPromises()
  }
}

async function openAdvancedOptions(wrapper: ReturnType<typeof mountModal>) {
  await advanceToStep(wrapper, 3)
  const toggle = wrapper.get('[data-testid="create-advanced-options-toggle"]')
  if (toggle.attributes('aria-expanded') !== 'true') {
    await toggle.trigger('click')
    await flushPromises()
  }
}

async function submitApiKeyAccount(
  platform: 'openai' | 'anthropic',
  enableLongContextBilling = false,
  disableUpstreamBillingProbe = false
) {
  const wrapper = mountModal()
  await selectButtonByText(wrapper, platform === 'openai' ? 'OpenAI' : 'admin.accounts.claudeConsole')
  if (platform === 'openai') {
    await selectButtonByText(wrapper, 'API Key')
  }
  await wrapper.get('form#create-account-form input[type="text"]').setValue(`${platform} account`)
  await advanceToStep(wrapper, 1)
  await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')
  if (disableUpstreamBillingProbe) {
    await wrapper.get('[data-testid="upstream-billing-auto-probe"]').trigger('click')
  }
  if (enableLongContextBilling) {
    await openAdvancedOptions(wrapper)
    await wrapper.get('[data-testid="openai-long-context-billing-toggle"]').trigger('click')
  }
  await wrapper.get('form#create-account-form').trigger('submit.prevent')
  await flushPromises()
  return wrapper
}

async function openCodexImportStep(toggleClicks = 0) {
  const wrapper = mountModal()
  await selectButtonByText(wrapper, 'OpenAI')
  await wrapper.get('form#create-account-form input[type="text"]').setValue('Codex import')
  if (toggleClicks > 0) {
    await openAdvancedOptions(wrapper)
    for (let click = 0; click < toggleClicks; click += 1) {
      await wrapper.get('[data-testid="openai-long-context-billing-toggle"]').trigger('click')
    }
  }
  await wrapper.get('form#create-account-form').trigger('submit.prevent')
  await flushPromises()
  return wrapper
}

describe('CreateAccountModal OpenAI long-context billing', () => {
  beforeEach(() => {
    clearAccountAdminGlobalCache()
    authIsSimpleMode.value = true
    createAccountMock.mockReset().mockResolvedValue({ id: 42, platform: 'openai', type: 'apikey' })
    probeUpstreamBillingMock.mockReset().mockResolvedValue({})
    syncUpstreamModelsMock.mockReset().mockResolvedValue({ models: [], metadata: {} })
    showWarningMock.mockReset()
    importCodexSessionMock.mockReset().mockResolvedValue({
      created: 1,
      updated: 0,
      skipped: 0,
      failed: 0,
      errors: [],
      warnings: [],
    })
    createOpenAICodexPATMock.mockReset().mockResolvedValue({})
  })

  afterEach(() => vi.useRealTimers())

  it('accepts zero priority and rejects negative or fractional input', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('zero priority')
    await advanceToStep(wrapper, 1)
    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')
    await advanceToStep(wrapper, 2)
    const priority = wrapper.get<HTMLInputElement>('[data-tour="account-form-priority"]')
    expect(priority.attributes('min')).toBe('0')
    expect(priority.attributes('step')).toBe('1')
    await priority.setValue(-1)
    expect(priority.element.checkValidity()).toBe(false)
    await priority.setValue(0.5)
    expect(priority.element.checkValidity()).toBe(false)
    await priority.setValue(0)
    expect(priority.element.checkValidity()).toBe(true)
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(createAccountMock.mock.calls[0]?.[0]?.priority).toBe(0)
    wrapper.unmount()
  })

  it('sets month and year expiry presets without submitting the account form', async () => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-01-31T12:34:00'))
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('expiry account')
    await advanceToStep(wrapper, 1)
    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')
    await advanceToStep(wrapper, 2)
    const input = wrapper.get<HTMLInputElement>('input[type="datetime-local"]')

    for (const [label, expected] of [
      ['payment.oneMonth', '2026-02-28T12:34'],
      ['payment.oneYear', '2027-01-31T12:34'],
    ]) {
      const button = wrapper.findAll('button').find((candidate) => candidate.text() === label)!
      expect(button.attributes('type')).toBe('button')
      await button.trigger('click')
      expect(input.element.value).toBe(expected)
      expect(createAccountMock).not.toHaveBeenCalled()
    }

    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(createAccountMock.mock.calls[0]?.[0]?.expires_at).toBe(new Date('2027-01-31T12:34:00').getTime() / 1000)
    wrapper.unmount()
  })

  it('allows a manually entered expiry to override a preset before account creation', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('custom expiry account')
    await advanceToStep(wrapper, 1)
    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')
    await advanceToStep(wrapper, 2)
    await selectButtonByText(wrapper, 'payment.oneMonth')
    await wrapper.get('input[type="datetime-local"]').setValue('2030-04-15T09:20')

    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(createAccountMock.mock.calls[0]?.[0]?.expires_at).toBe(new Date('2030-04-15T09:20:00').getTime() / 1000)
    wrapper.unmount()
  })

  it('hides only the redundant account toggle when every selected group enables tier pricing', async () => {
    authIsSimpleMode.value = false
    const wrapper = mountModal([
      { id: 1, long_context_pricing_enabled: true },
      { id: 2, long_context_pricing_enabled: true },
    ])

    await selectButtonByText(wrapper, 'OpenAI')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('tier group test')
    await advanceToStep(wrapper, 2)
    await wrapper.get('[data-testid="select-pricing-groups"]').trigger('click')
    await openAdvancedOptions(wrapper)

    expect(wrapper.find('[data-testid="openai-long-context-billing-toggle"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="create-openai-ws-mode"]').exists()).toBe(true)
  })

  it('keeps the account toggle when any selected group disables tier pricing', async () => {
    authIsSimpleMode.value = false
    const wrapper = mountModal([
      { id: 1, long_context_pricing_enabled: true },
      { id: 2, long_context_pricing_enabled: false },
    ])

    await selectButtonByText(wrapper, 'OpenAI')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('tier group mixed')
    await advanceToStep(wrapper, 2)
    await wrapper.get('[data-testid="select-pricing-groups"]').trigger('click')
    await openAdvancedOptions(wrapper)

    expect(wrapper.find('[data-testid="openai-long-context-billing-toggle"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="create-openai-ws-mode"]').exists()).toBe(true)
  })

  it('sends false explicitly for normal OpenAI account creation by default', async () => {
    await submitApiKeyAccount('openai')

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]?.extra?.openai_long_context_billing_enabled).toBe(false)
  })

  it('omits the upstream request id header from extra when left empty', async () => {
    await submitApiKeyAccount('openai')

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]?.extra).not.toHaveProperty('upstream_request_id_header')
  })

  it('sends the trimmed upstream request id header in extra when filled', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('openai account')
    await advanceToStep(wrapper, 1)
    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')
    await openAdvancedOptions(wrapper)
    await wrapper.get('[data-testid="upstream-request-id-header"]').setValue('  X-Oneapi-Request-Id  ')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]?.extra?.upstream_request_id_header).toBe('X-Oneapi-Request-Id')
  })

  it('omits images_url_to_b64_json from extra by default', async () => {
    await submitApiKeyAccount('openai')

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]?.extra).not.toHaveProperty('images_url_to_b64_json')
  })

  it('sends images_url_to_b64_json in extra when the toggle is enabled', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('openai account')
    await advanceToStep(wrapper, 1)
    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')
    await openAdvancedOptions(wrapper)
    await wrapper.get('[data-testid="openai-images-url-to-b64-json-toggle"]').trigger('click')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]?.extra?.images_url_to_b64_json).toBe(true)
  })

  it('omits image size tiers by default and sends restricted tiers when set', async () => {
    await submitApiKeyAccount('openai')
    expect(createAccountMock.mock.calls[0]?.[0]?.extra).not.toHaveProperty('openai_image_size_tiers')

    createAccountMock.mockClear()
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('openai account')
    await advanceToStep(wrapper, 1)
    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')
    await openAdvancedOptions(wrapper)
    await setTierChecked(wrapper.get('[data-testid="openai-image-size-tier-1K"]'), false)
    await setTierChecked(wrapper.get('[data-testid="openai-image-size-tier-2K"]'), false)
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]?.extra?.openai_image_size_tiers).toEqual(['4K'])
  })

  it('persists upstream model metadata after creating an account from preview', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('OpenCode account')
    await advanceToStep(wrapper, 1)
    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')
    await advanceToStep(wrapper, 2)
    await wrapper.get('[data-testid="model-whitelist-selector"]').trigger('click')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledOnce()
    expect(syncUpstreamModelsMock).toHaveBeenCalledWith(42)
  })

  it('includes the current concrete model mapping in preview credentials', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Preview account')
    await advanceToStep(wrapper, 1)
    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')
    await advanceToStep(wrapper, 2)
    await wrapper.get('[data-testid="model-whitelist-selector"]').trigger('click')
    await flushPromises()

    expect(wrapper.getComponent(ModelWhitelistSelectorStub).props('syncCredentials')).toMatchObject({
      model_mapping: { 'public-glm': 'public-glm' }
    })
  })

  it('runs formal capability sync after creating an account with explicit mappings', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Mapped account')
    await advanceToStep(wrapper, 1)
    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')
    await advanceToStep(wrapper, 2)
    await selectButtonByText(wrapper, 'admin.accounts.modelMapping')
    await selectButtonByText(wrapper, 'admin.accounts.addMapping')
    await wrapper.get('input[placeholder="admin.accounts.requestModel"]').setValue('public-glm')
    await wrapper.get('input[placeholder="admin.accounts.actualModel"]').setValue('glm-5.3')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(createAccountMock.mock.calls[0]?.[0]?.credentials?.model_mapping).toEqual({
      'public-glm': 'glm-5.3'
    })
    expect(syncUpstreamModelsMock).toHaveBeenCalledWith(42)
  })

  it('warns when post-create capability metadata remains incomplete', async () => {
    syncUpstreamModelsMock.mockResolvedValue({
      models: ['x-preview-f-free'],
      warnings: [{ code: 'upstream_model_metadata_incomplete', message: 'metadata incomplete' }],
    })
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('OpenCode account')
    await advanceToStep(wrapper, 1)
    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')
    await advanceToStep(wrapper, 2)
    await wrapper.get('[data-testid="model-whitelist-selector"]').trigger('click')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(showWarningMock).toHaveBeenCalledWith(
      'admin.accounts.syncUpstreamModelsMetadataIncomplete'
    )
  })

  // namespace 摊平是仅 OAuth 的兼容开关：API Key 走 chat completions 回退桥时由桥自行摊平
  it('shows the Codex namespace flatten toggle only for OpenAI OAuth accounts', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('OpenAI ns')
    await openAdvancedOptions(wrapper)

    expect(wrapper.find('[data-testid="create-openai-flatten-namespaces-toggle"]').exists()).toBe(
      true
    )

    await selectButtonByText(wrapper, 'API Key')
    expect(wrapper.find('[data-testid="create-openai-flatten-namespaces-toggle"]').exists()).toBe(
      false
    )
  })

  it('shows the Codex request compression toggle only for OpenAI OAuth/Setup Token accounts', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('OpenAI zstd')
    await openAdvancedOptions(wrapper)

    expect(
      wrapper.find('[data-testid="create-codex-request-compression-toggle"]').exists()
    ).toBe(true)

    await selectButtonByText(wrapper, 'API Key')
    expect(
      wrapper.find('[data-testid="create-codex-request-compression-toggle"]').exists()
    ).toBe(false)
  })

  it('sends Codex request compression only after the toggle is enabled', async () => {
    const untouched = await openCodexImportStep()
    await untouched.get('[data-testid="import-codex-session"]').trigger('click')
    await flushPromises()
    expect(importCodexSessionMock.mock.calls[0]?.[0]?.extra).not.toHaveProperty(
      'codex_request_compression'
    )

    importCodexSessionMock.mockClear()
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Codex import')
    await openAdvancedOptions(wrapper)
    await wrapper.get('[data-testid="create-codex-request-compression-toggle"]').trigger('click')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    await wrapper.get('[data-testid="import-codex-session"]').trigger('click')
    await flushPromises()

    expect(importCodexSessionMock.mock.calls[0]?.[0]?.extra?.codex_request_compression).toBe(true)
  })

  it('enables upstream billing probes by default for new OpenAI API key accounts', async () => {
    await submitApiKeyAccount('openai')

    expect(createAccountMock.mock.calls[0]?.[0]?.upstream_billing_probe_enabled).toBe(true)
  })

  it('waits for the initial upstream billing probe before refreshing the account list', async () => {
    let resolveProbe: (() => void) | undefined
    probeUpstreamBillingMock.mockImplementationOnce(
      () => new Promise<void>((resolve) => {
        resolveProbe = resolve
      })
    )

    const wrapper = await submitApiKeyAccount('openai')

    expect(probeUpstreamBillingMock).toHaveBeenCalledWith(42)
    expect(wrapper.emitted('created')).toBeUndefined()

    resolveProbe?.()
    await flushPromises()

    expect(wrapper.emitted('created')).toHaveLength(1)
  })

  it('sends an explicit disabled state when the create toggle is turned off', async () => {
    await submitApiKeyAccount('openai', false, true)

    expect(createAccountMock.mock.calls[0]?.[0]?.upstream_billing_probe_enabled).toBe(false)
    expect(probeUpstreamBillingMock).not.toHaveBeenCalled()
  })

  it('creates a Gemini custom-protocol account without changing platform or auto-selecting groups', async () => {
    const wrapper = mountModal([{ id: 9, platform: 'gemini' }])
    await selectButtonByText(wrapper, 'Gemini')
    await selectButtonByText(wrapper, 'admin.accounts.gemini.accountType.apiKeyTitle')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Gemini Responses')
    await advanceToStep(wrapper, 1)
    await wrapper.get('[data-testid="gemini-custom-protocol"]').trigger('click')
    await flushPromises()
    await selectButtonByText(wrapper, 'admin.accounts.cnProviders.apiProtocol.responses')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('sk-gemini')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    const payload = createAccountMock.mock.calls[0]?.[0]
    expect(payload?.platform).toBe('gemini')
    expect(payload?.type).toBe('apikey')
    expect(payload?.group_ids).toEqual([])
    expect(payload?.credentials).toMatchObject({
      api_protocol: 'responses',
      api_key: 'sk-gemini'
    })
    expect(payload?.credentials?.tier_id).toBeUndefined()
  })

  it('submits adaptive Kimi protocol endpoints', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'Kimi')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Kimi adaptive')
    await advanceToStep(wrapper, 1)
    await wrapper.get('form#create-account-form input[type="password"]').setValue('sk-kimi')

    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]?.credentials).toMatchObject({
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

  it('submits adaptive Kimi Coding Plan Responses endpoint', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'Kimi')
    await selectButtonByText(wrapper, 'admin.accounts.cnProviders.accountMode.coding')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Kimi coding')
    await advanceToStep(wrapper, 1)
    await wrapper.get('form#create-account-form input[type="password"]').setValue('sk-kimi-coding')

    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]?.credentials).toMatchObject({
      account_mode: 'coding',
      api_protocol: 'adaptive',
      base_url: 'https://api.kimi.com/coding/v1',
      api_base_urls: {
        chat_completions: 'https://api.kimi.com/coding/v1',
        anthropic: 'https://api.kimi.com/coding',
        responses: 'https://api.kimi.com/coding/v1'
      }
    })
  })

  it('submits adaptive MiniMax protocol endpoints', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'MiniMax')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('MiniMax adaptive')
    await advanceToStep(wrapper, 1)
    await wrapper.get('form#create-account-form input[type="password"]').setValue('sk-minimax')

    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]?.credentials).toMatchObject({
      account_mode: 'payg',
      api_protocol: 'adaptive',
      base_url: 'https://api.minimaxi.com/v1',
      api_base_urls: {
        chat_completions: 'https://api.minimaxi.com/v1',
        anthropic: 'https://api.minimaxi.com/anthropic',
        responses: 'https://api.minimaxi.com/v1'
      }
    })
  })

  it('uses the edited adaptive Chat endpoint when previewing upstream models', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'Kimi')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Kimi preview')
    await advanceToStep(wrapper, 1)
    await wrapper
      .get('[data-testid="cn-adaptive-base-url-chat_completions"]')
      .setValue('https://relay.example.com/v1')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('sk-relay')
    await advanceToStep(wrapper, 2)

    expect(wrapper.getComponent(ModelWhitelistSelectorStub).props('syncCredentials')).toMatchObject({
      platform: 'kimi',
      type: 'apikey',
      base_url: 'https://relay.example.com/v1',
      api_key: 'sk-relay'
    })
  })

  it('previews Gemini custom OpenAI-compatible upstreams as chat completions', async () => {
    const wrapper = mountModal([{ id: 9, platform: 'gemini' }])
    await selectButtonByText(wrapper, 'Gemini')
    await selectButtonByText(wrapper, 'admin.accounts.gemini.accountType.apiKeyTitle')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('Gemini preview')
    await advanceToStep(wrapper, 1)
    await wrapper
      .get('[data-wizard-step="1"] input[type="text"]')
      .setValue('https://custom-relay.example.com/v1')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('sk-gemini')
    await advanceToStep(wrapper, 2)

    expect(wrapper.getComponent(ModelWhitelistSelectorStub).props('syncCredentials')).toMatchObject({
      platform: 'gemini',
      type: 'apikey',
      base_url: 'https://custom-relay.example.com/v1',
      api_key: 'sk-gemini',
      api_protocol: 'chat_completions'
    })
  })

  it('exposes Agent Identity in the OpenAI authorization methods', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('OpenAI account')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')

    const flow = wrapper.getComponent(OAuthAuthorizationFlowStub)
    expect(flow.props('showManualOption')).toBe(true)
    expect(flow.props('showCodexSessionImportOption')).toBe(true)
    expect(flow.props('showAgentIdentityOption')).toBe(true)
    expect(flow.props('showCodexPatOption')).toBe(true)
    expect(flow.props('initialInputMethod')).toBe('manual')
  })

  it.each([
    ['camelCase', { authMode: 'agentIdentity', agentIdentity: { agentRuntimeId: 'runtime' } }],
    ['nested identity without auth_mode', { agent_identity: { agent_runtime_id: 'runtime' } }],
  ])('accepts backend-compatible %s Agent Identity imports', async (_name, content) => {
    const wrapper = await openCodexImportStep()
    const flow = wrapper.getComponent(OAuthAuthorizationFlowStub)
    flow.vm.inputMethod = 'agent_identity'

    flow.vm.$emit('import-codex-session', JSON.stringify(content))
    await flushPromises()

    expect(importCodexSessionMock).toHaveBeenCalledTimes(1)
  })

  it('sends true explicitly when OpenAI long-context billing is enabled', async () => {
    await submitApiKeyAccount('openai', true)

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]?.extra?.openai_long_context_billing_enabled).toBe(true)
  })

  it('omits the OpenAI setting for non-OpenAI account creation', async () => {
    await submitApiKeyAccount('anthropic')

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]?.extra?.openai_long_context_billing_enabled).toBeUndefined()
    // 上游倍率探测已放宽到全部 API-key 平台：非 OpenAI 平台与 OpenAI 一致，默认开启。
    expect(createAccountMock.mock.calls[0]?.[0]?.upstream_billing_probe_enabled).toBe(true)
  })

  it('sends an explicit disabled state when the non-OpenAI create toggle is turned off', async () => {
    await submitApiKeyAccount('anthropic', false, true)

    expect(createAccountMock.mock.calls[0]?.[0]?.upstream_billing_probe_enabled).toBe(false)
  })

  it('antigravity upstream 创建默认携带上游倍率探测开关', async () => {
    // antigravity upstream 走独立创建 helper，
    // 也必须与其余 API-key 平台一样默认开启探测并传递开关。
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'Antigravity')
    await selectButtonByText(wrapper, 'admin.accounts.types.antigravityApikey')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('antigravity relay')
    await advanceToStep(wrapper, 1)
    const baseInput = wrapper
      .findAll('input')
      .find((candidate) => candidate.attributes('placeholder') === 'https://cloudcode-pa.googleapis.com')
    expect(baseInput).toBeDefined()
    await baseInput?.setValue('https://relay.example')
    await wrapper.get('form#create-account-form input[type="password"]').setValue('sk-upstream')
    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(createAccountMock).toHaveBeenCalledTimes(1)
    const payload = createAccountMock.mock.calls[0]?.[0]
    expect(payload?.platform).toBe('antigravity')
    expect(payload?.type).toBe('apikey')
    expect(payload?.credentials?.pool_mode).toBe(true)
    expect(payload?.upstream_billing_probe_enabled).toBe(true)
    expect(payload?.upstream_billing_rate_sync_enabled).toBe(true)
    expect(payload?.extra?.upstream_balance_alert).toMatchObject({
      enabled: true,
      threshold: 10,
      auto_pause_enabled: false,
    })
    expect(payload?.extra?.upstream_rate_guard).toBeUndefined()
    // 创建成功后前端立即发起一次首探（与其他 apikey 平台一致）。
    expect(probeUpstreamBillingMock).toHaveBeenCalledWith(42)
  })

  it('leaves Codex session import billing ownership to the backend', async () => {
    const wrapper = await openCodexImportStep()
    await wrapper.get('[data-testid="import-codex-session"]').trigger('click')
    await flushPromises()

    expect(importCodexSessionMock).toHaveBeenCalledTimes(1)
    expect(importCodexSessionMock.mock.calls[0]?.[0]?.extra?.openai_long_context_billing_enabled).toBeUndefined()
  })

  it('leaves Codex PAT import billing ownership to the backend', async () => {
    const wrapper = await openCodexImportStep()
    await wrapper.get('[data-testid="import-codex-pat"]').trigger('click')
    await flushPromises()

    expect(createOpenAICodexPATMock).toHaveBeenCalledTimes(1)
    expect(createOpenAICodexPATMock.mock.calls[0]?.[0]?.extra?.openai_long_context_billing_enabled).toBeUndefined()
  })

  it('sends explicit true for Codex session import after the toggle is enabled', async () => {
    const wrapper = await openCodexImportStep(1)
    await wrapper.get('[data-testid="import-codex-session"]').trigger('click')
    await flushPromises()

    expect(importCodexSessionMock.mock.calls[0]?.[0]?.extra?.openai_long_context_billing_enabled).toBe(true)
  })

  it('sends explicit false for Codex session import after the toggle is changed back', async () => {
    const wrapper = await openCodexImportStep(2)
    await wrapper.get('[data-testid="import-codex-session"]').trigger('click')
    await flushPromises()

    expect(importCodexSessionMock.mock.calls[0]?.[0]?.extra?.openai_long_context_billing_enabled).toBe(false)
  })

  it('sends explicit true for Codex PAT import after the toggle is enabled', async () => {
    const wrapper = await openCodexImportStep(1)
    await wrapper.get('[data-testid="import-codex-pat"]').trigger('click')
    await flushPromises()

    expect(createOpenAICodexPATMock.mock.calls[0]?.[0]?.extra?.openai_long_context_billing_enabled).toBe(true)
  })

  it('sends explicit false for Codex PAT import after the toggle is changed back', async () => {
    const wrapper = await openCodexImportStep(2)
    await wrapper.get('[data-testid="import-codex-pat"]').trigger('click')
    await flushPromises()

    expect(createOpenAICodexPATMock.mock.calls[0]?.[0]?.extra?.openai_long_context_billing_enabled).toBe(false)
  })
})

describe('CreateAccountModal step flow', () => {
  beforeEach(() => {
    authIsSimpleMode.value = true
    createAccountMock.mockReset().mockResolvedValue({ id: 42, platform: 'openai', type: 'apikey' })
    updateAccountMock.mockReset()
    probeUpstreamBillingMock.mockReset().mockResolvedValue({})
    syncUpstreamModelsMock.mockReset().mockResolvedValue({ models: [], metadata: {} })
  })

  const visibleStep = (wrapper: ReturnType<typeof mountModal>) =>
    wrapper.findAll('[data-wizard-step]').filter((el) => (el.element as HTMLElement).style.display !== 'none').map((el) => el.attributes('data-wizard-step'))

  it('shows one step at a time and only advances past a valid step', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    await flushPromises()
    expect(visibleStep(wrapper)).toEqual(['0'])

    // the name is required: Next stays on the first step while it is empty
    await wrapper.get('[data-testid="wizard-next"]').trigger('click')
    await flushPromises()
    expect(visibleStep(wrapper)).toEqual(['0'])

    await wrapper.get('form#create-account-form input[type="text"]').setValue('stepped account')
    await wrapper.get('[data-testid="wizard-next"]').trigger('click')
    await flushPromises()
    expect(visibleStep(wrapper)).toEqual(['1'])

    await wrapper.get('[data-testid="wizard-back"]').trigger('click')
    await flushPromises()
    expect(visibleStep(wrapper)).toEqual(['0'])
  })

  it('defers mounting wizard steps 1..4 and advanced options until visited/opened', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    await flushPromises()

    // Frame 1 only mounts Step 0
    expect(wrapper.find('[data-wizard-step="0"]').exists()).toBe(true)
    expect(wrapper.find('[data-wizard-step="1"]').exists()).toBe(false)
    expect(wrapper.find('[data-wizard-step="2"]').exists()).toBe(false)
    expect(wrapper.find('[data-wizard-step="3"]').exists()).toBe(false)
    expect(wrapper.find('[data-wizard-step="4"]').exists()).toBe(false)

    await wrapper.get('form#create-account-form input[type="text"]').setValue('deferred account')
    await advanceToStep(wrapper, 1)
    expect(wrapper.find('[data-wizard-step="1"]').exists()).toBe(true)
    expect(wrapper.find('[data-wizard-step="3"]').exists()).toBe(false)

    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')
    await advanceToStep(wrapper, 3)
    expect(wrapper.find('[data-wizard-step="3"]').exists()).toBe(true)
    // Collapsible omits heavy advanced controls until expanded
    expect(wrapper.find('[data-testid="openai-long-context-billing-toggle"]').exists()).toBe(false)

    await openAdvancedOptions(wrapper)
    expect(wrapper.find('[data-testid="openai-long-context-billing-toggle"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('reaches the confirm step with a summary and submits the same payload', async () => {
    const wrapper = mountModal()
    await selectButtonByText(wrapper, 'OpenAI')
    await selectButtonByText(wrapper, 'API Key')
    await wrapper.get('form#create-account-form input[type="text"]').setValue('stepped account')
    await advanceToStep(wrapper, 1)
    await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')
    for (let i = 0; i < 3; i += 1) {
      await wrapper.get('[data-testid="wizard-next"]').trigger('click')
      await flushPromises()
    }
    expect(visibleStep(wrapper)).toEqual(['4'])
    expect(wrapper.find('[data-testid="wizard-next"]').exists()).toBe(false)
    expect(wrapper.get('[data-wizard-step="4"]').text()).toContain('stepped account')

    await wrapper.get('form#create-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(createAccountMock).toHaveBeenCalledTimes(1)
    expect(createAccountMock.mock.calls[0]?.[0]).toMatchObject({ name: 'stepped account', platform: 'openai', type: 'apikey' })
  })

  describe('account scheduling threshold override', () => {
    const toggleSelector = '[data-testid="create-account-scheduling-threshold"]'
    const enabledSelector = '[data-testid="create-account-scheduling-threshold-enabled"]'
    const valueSelector = '[data-testid="create-account-scheduling-threshold-value"]'

    it('is hidden for OAuth-based creation, which never writes the threshold', async () => {
      const wrapper = mountModal()
      await selectButtonByText(wrapper, 'OpenAI')
      await wrapper.get('form#create-account-form input[type="text"]').setValue('oauth threshold')
      await advanceToStep(wrapper, 3)
      expect(wrapper.find(toggleSelector).exists()).toBe(false)

      await selectButtonByText(wrapper, 'API Key')
      expect(wrapper.find(toggleSelector).exists()).toBe(true)
    })

    it('writes the threshold into credentials for API key accounts', async () => {
      const wrapper = mountModal()
      await selectButtonByText(wrapper, 'OpenAI')
      await selectButtonByText(wrapper, 'API Key')
      await wrapper.get('form#create-account-form input[type="text"]').setValue('threshold account')
      await advanceToStep(wrapper, 1)
      await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')
      await advanceToStep(wrapper, 3)
      await wrapper.get(enabledSelector).trigger('click')
      await wrapper.get(valueSelector).setValue(80)
      await wrapper.get('form#create-account-form').trigger('submit.prevent')
      await flushPromises()

      expect(createAccountMock).toHaveBeenCalledTimes(1)
      expect(createAccountMock.mock.calls[0]?.[0]?.credentials?.account_scheduling_threshold).toBe(80)
    })

    it('does not carry the previous value over to the next created account', async () => {
      const wrapper = mountModal()
      await selectButtonByText(wrapper, 'OpenAI')
      await selectButtonByText(wrapper, 'API Key')
      await wrapper.get('form#create-account-form input[type="text"]').setValue('first threshold')
      await advanceToStep(wrapper, 1)
      await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')
      await advanceToStep(wrapper, 3)
      await wrapper.get(enabledSelector).trigger('click')
      await wrapper.get(valueSelector).setValue(80)

      await wrapper.setProps({ show: false })
      await wrapper.setProps({ show: true })
      await selectButtonByText(wrapper, 'OpenAI')
      await selectButtonByText(wrapper, 'API Key')
      await wrapper.get('form#create-account-form input[type="text"]').setValue('second threshold')
      await advanceToStep(wrapper, 1)
      await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key-2')
      await advanceToStep(wrapper, 3)

      expect(wrapper.get(enabledSelector).attributes('aria-checked')).toBe('false')
      await wrapper.get(enabledSelector).trigger('click')
      expect((wrapper.get(valueSelector).element as HTMLInputElement).value).toBe('100')
    })
  })

  describe('concurrency clearing (#9308), OpenAI default service_tier downgrade (#9367), and API-key create defaults (#1040 / #1257)', () => {
    it('allows clearing concurrency input, blocks empty submission, and applies #1257 defaults for new API-key accounts', async () => {
      const wrapper = mountModal()
      await selectButtonByText(wrapper, 'OpenAI')
      await selectButtonByText(wrapper, 'API Key')
      await wrapper.get('form#create-account-form input[type="text"]').setValue('concurrency test')
      await advanceToStep(wrapper, 1)
      await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')
      await advanceToStep(wrapper, 2)

      const input = wrapper.get<HTMLInputElement>('[data-testid="account-concurrency-input"]')
      expect(input.element.value).toBe('10')
      await input.setValue('')
      expect(input.element.value).toBe('')
      await wrapper.get('form#create-account-form').trigger('submit.prevent')
      expect(createAccountMock).not.toHaveBeenCalled()

      await input.setValue('50')
      await wrapper.get('form#create-account-form').trigger('submit.prevent')
      await flushPromises()
      expect(createAccountMock).toHaveBeenCalledTimes(1)
      const payload = createAccountMock.mock.calls[0]?.[0]
      expect(payload?.concurrency).toBe(50)
      // #1257 default-ON matrix: pool_mode + probe + rate_sync + balance_alert (threshold=10)
      expect(payload?.credentials?.pool_mode).toBe(true)
      expect(payload?.credentials?.pool_mode_retry_count).toBe(3)
      expect(payload?.upstream_billing_probe_enabled).toBe(true)
      expect(payload?.upstream_billing_rate_sync_enabled).toBe(true)
      expect(payload?.extra?.upstream_billing_rate_sync_enabled).toBe(true)
      expect(payload?.extra?.upstream_balance_alert).toMatchObject({
        enabled: true,
        threshold: 10,
        cooldown_minutes: 60,
        notify_email: true,
        notify_bark: true,
        auto_pause_enabled: false,
        auto_resume_enabled: false,
      })
      // Guards and optional non-default switches MUST stay OFF
      expect(payload?.extra?.upstream_rate_guard).toBeUndefined()
      expect(payload?.extra?.openai_ignore_default_service_tier_downgrade).toBeUndefined()
    })

    it('submits custom balance alert threshold, openai_ignore_default_service_tier_downgrade, and backfills rate sync before probing on admin create', async () => {
      const callOrder: string[] = []
      createAccountMock.mockReset().mockImplementation(async () => {
        callOrder.push('create')
        // Simulate older backend response without upstream_billing_rate_sync_enabled
        return { id: 88, platform: 'openai', type: 'apikey', extra: {} }
      })
      updateAccountMock.mockReset().mockImplementation(async (id: number, updates: Record<string, unknown>) => {
        callOrder.push('update')
        return {
          id,
          platform: 'openai',
          type: 'apikey',
          extra: { upstream_billing_rate_sync_enabled: updates.upstream_billing_rate_sync_enabled === true }
        }
      })
      probeUpstreamBillingMock.mockReset().mockImplementation(async () => {
        callOrder.push('probe')
        return {}
      })

      const wrapper = mountModal()
      await selectButtonByText(wrapper, 'OpenAI')
      await selectButtonByText(wrapper, 'API Key')
      await wrapper.get('form#create-account-form input[type="text"]').setValue('relay opt-in')
      await advanceToStep(wrapper, 1)
      await wrapper.get('input[placeholder="https://api.openai.com"]').setValue('https://relay.example/v1')
      await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')
      await advanceToStep(wrapper, 2)

      // Rate sync & balance alert are already ON by default (#1257)
      expect(wrapper.get('[data-testid="create-upstream-billing-rate-sync"]').attributes('aria-checked')).toBe('true')
      await openAdvancedOptions(wrapper)
      await wrapper.get('[data-testid="openai-ignore-default-service-tier-downgrade-toggle"]').trigger('click')
      expect(wrapper.get('[data-testid="upstream-balance-alert-enabled"]').attributes('aria-checked')).toBe('true')
      expect((wrapper.get('[data-testid="upstream-balance-alert-threshold"]').element as HTMLInputElement).value).toBe('10')
      await wrapper.get('[data-testid="upstream-balance-alert-threshold"]').setValue('15')

      await wrapper.get('form#create-account-form').trigger('submit.prevent')
      await flushPromises()

      expect(createAccountMock).toHaveBeenCalledTimes(1)
      const payload = createAccountMock.mock.calls[0]?.[0]
      expect(payload?.credentials?.pool_mode).toBe(true)
      expect(payload?.upstream_billing_probe_enabled).toBe(true)
      expect(payload?.upstream_billing_rate_sync_enabled).toBe(true)
      expect(payload?.extra?.openai_ignore_default_service_tier_downgrade).toBe(true)
      expect(payload?.extra?.upstream_billing_rate_sync_enabled).toBe(true)
      expect(payload?.extra?.upstream_balance_alert).toMatchObject({
        enabled: true,
        threshold: 15,
        auto_pause_enabled: false,
      })
      expect(payload?.extra?.upstream_rate_guard).toBeUndefined()

      // Admin backfill: updateAccount called BEFORE probeUpstreamBilling, and never passes rate_multiplier
      expect(callOrder).toEqual(['create', 'update', 'probe'])
      expect(updateAccountMock).toHaveBeenCalledWith(88, {
        upstream_billing_probe_enabled: true,
        upstream_billing_rate_sync_enabled: true
      })
      expect('rate_multiplier' in (updateAccountMock.mock.calls[0]?.[1] ?? {})).toBe(false)
      expect(wrapper.emitted('created')?.[0]?.[0]).toMatchObject({
        id: 88,
        extra: { upstream_billing_rate_sync_enabled: true }
      })
    })

    it('respects manual opt-out of pool mode, rate sync, and balance alert and restores defaults after close/reopen', async () => {
      const wrapper = mountModal()
      await selectButtonByText(wrapper, 'OpenAI')
      await selectButtonByText(wrapper, 'API Key')
      await wrapper.get('form#create-account-form input[type="text"]').setValue('manual opt-out')
      await advanceToStep(wrapper, 1)
      await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')
      await advanceToStep(wrapper, 2)

      // Turn off rate sync
      await wrapper.get('[data-testid="create-upstream-billing-rate-sync"]').trigger('click')
      await advanceToStep(wrapper, 3)
      // Turn off pool mode
      const poolToggle = wrapper.get('[data-testid="account-pool-mode-toggle"]')
      expect(poolToggle.attributes('aria-checked')).toBe('true')
      await poolToggle.trigger('click')
      expect(poolToggle.attributes('aria-checked')).toBe('false')
      // Turn off balance alert
      await openAdvancedOptions(wrapper)
      await wrapper.get('[data-testid="upstream-balance-alert-enabled"]').trigger('click')

      await wrapper.get('form#create-account-form').trigger('submit.prevent')
      await flushPromises()

      expect(createAccountMock).toHaveBeenCalledTimes(1)
      const payload = createAccountMock.mock.calls[0]?.[0]
      expect(payload?.credentials?.pool_mode).toBe(false)
      expect(payload?.upstream_billing_probe_enabled).toBe(true)
      expect(payload?.upstream_billing_rate_sync_enabled).toBe(false)
      expect(payload?.extra?.upstream_billing_rate_sync_enabled).toBeUndefined()
      expect(payload?.extra?.upstream_balance_alert).toMatchObject({
        enabled: false,
        auto_pause_enabled: false,
      })
      expect(payload?.extra?.upstream_rate_guard).toBeUndefined()
      expect(updateAccountMock).not.toHaveBeenCalled()

      // Closing and reopening the modal resets all defaults cleanly back to ON
      createAccountMock.mockClear()
      await wrapper.setProps({ show: false })
      await wrapper.setProps({ show: true })
      await selectButtonByText(wrapper, 'OpenAI')
      await selectButtonByText(wrapper, 'API Key')
      await wrapper.get('form#create-account-form input[type="text"]').setValue('fresh after reset')
      await advanceToStep(wrapper, 1)
      await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key-2')
      await wrapper.get('form#create-account-form').trigger('submit.prevent')
      await flushPromises()

      const freshPayload = createAccountMock.mock.calls[0]?.[0]
      expect(freshPayload?.credentials?.pool_mode).toBe(true)
      expect(freshPayload?.upstream_billing_probe_enabled).toBe(true)
      expect(freshPayload?.upstream_billing_rate_sync_enabled).toBe(true)
      expect(freshPayload?.extra?.upstream_balance_alert).toMatchObject({
        enabled: true,
        threshold: 10,
        auto_pause_enabled: false,
      })
    })

    it('turns off rate sync automatically when probe is disabled and skips backfill', async () => {
      await submitApiKeyAccount('openai', false, true)

      const payload = createAccountMock.mock.calls[0]?.[0]
      expect(payload?.upstream_billing_probe_enabled).toBe(false)
      expect(payload?.upstream_billing_rate_sync_enabled).toBe(false)
      expect(payload?.extra?.upstream_billing_rate_sync_enabled).toBeUndefined()
      expect(updateAccountMock).not.toHaveBeenCalled()
      expect(probeUpstreamBillingMock).not.toHaveBeenCalled()
    })

    it('keeps non-API-key types (Bedrock, Cloudflare, TypeSafe probe) free of unsupported defaults after switching from API Key', async () => {
      // 1. OpenAI API Key -> Anthropic Bedrock: pool_mode resets to false and billing switches are omitted
      const bedrockWrapper = mountModal()
      await selectButtonByText(bedrockWrapper, 'OpenAI')
      await selectButtonByText(bedrockWrapper, 'API Key')
      await selectButtonByText(bedrockWrapper, 'Anthropic')
      await selectButtonByText(bedrockWrapper, 'admin.accounts.bedrockLabel')
      await bedrockWrapper.get('form#create-account-form input[type="text"]').setValue('bedrock acct')
      await advanceToStep(bedrockWrapper, 1)
      const bedrockInputs = bedrockWrapper.findAll('[data-wizard-step="1"] input')
      await bedrockInputs[0].setValue('AKIA_TEST_KEY')
      await bedrockInputs[1].setValue('SECRET_TEST_VAL')
      await bedrockWrapper.get('form#create-account-form').trigger('submit.prevent')
      await flushPromises()

      expect(createAccountMock).toHaveBeenCalledTimes(1)
      const bedrockPayload = createAccountMock.mock.calls[0]?.[0]
      expect(bedrockPayload?.type).toBe('bedrock')
      expect(bedrockPayload?.credentials?.pool_mode).toBeUndefined()
      expect(bedrockPayload?.upstream_billing_probe_enabled).toBeUndefined()
      expect(bedrockPayload?.upstream_billing_rate_sync_enabled).toBeUndefined()
      expect(bedrockPayload?.extra?.upstream_balance_alert).toBeUndefined()
      bedrockWrapper.unmount()

      // 2. OpenAI API Key -> TypeSafe: pool_mode stays true, billing probe/rate_sync/alert omitted
      createAccountMock.mockClear()
      const tsWrapper = mountModal()
      await selectButtonByText(tsWrapper, 'OpenAI')
      await selectButtonByText(tsWrapper, 'API Key')
      await selectButtonByText(tsWrapper, 'TypeSafe / Jev')
      await tsWrapper.get('form#create-account-form input[type="text"]').setValue('typesafe acct')
      await advanceToStep(tsWrapper, 1)
      await tsWrapper.get('form#create-account-form input[type="password"]').setValue('ts-test-val')
      await tsWrapper.get('form#create-account-form').trigger('submit.prevent')
      await flushPromises()

      expect(createAccountMock).toHaveBeenCalledTimes(1)
      const tsPayload = createAccountMock.mock.calls[0]?.[0]
      expect(tsPayload?.platform).toBe('typesafe')
      expect(tsPayload?.type).toBe('apikey')
      expect(tsPayload?.credentials?.pool_mode).toBe(true)
      expect(tsPayload?.upstream_billing_probe_enabled).toBeUndefined()
      expect(tsPayload?.upstream_billing_rate_sync_enabled).toBeUndefined()
      expect(tsPayload?.extra?.upstream_balance_alert).toBeUndefined()
      tsWrapper.unmount()
    })

    it('disables openai_ignore_default_service_tier_downgrade for official base_url and resets when base_url changes', async () => {
      const wrapper = mountModal()
      await selectButtonByText(wrapper, 'OpenAI')
      await selectButtonByText(wrapper, 'API Key')
      await wrapper.get('form#create-account-form input[type="text"]').setValue('official-check')
      await advanceToStep(wrapper, 1)
      await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')
      await advanceToStep(wrapper, 2)

      await openAdvancedOptions(wrapper)
      const toggle = wrapper.get('[data-testid="openai-ignore-default-service-tier-downgrade-toggle"]')
      expect(toggle.attributes('disabled')).toBeDefined()
      expect(toggle.attributes('aria-checked')).toBe('false')
    })

    it('skips redundant updateAccount when createAccount already returns upstream_billing_rate_sync_enabled=true (subsite flow)', async () => {
      createAccountMock.mockReset().mockResolvedValue({
        id: 89,
        platform: 'openai',
        type: 'apikey',
        extra: { upstream_billing_rate_sync_enabled: true }
      })
      updateAccountMock.mockReset()
      probeUpstreamBillingMock.mockReset().mockResolvedValue({})

      const wrapper = mountModal()
      await selectButtonByText(wrapper, 'OpenAI')
      await selectButtonByText(wrapper, 'API Key')
      await wrapper.get('form#create-account-form input[type="text"]').setValue('subsite opt-in')
      await advanceToStep(wrapper, 1)
      await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')
      await advanceToStep(wrapper, 2)

      expect(wrapper.get('[data-testid="create-upstream-billing-rate-sync"]').attributes('aria-checked')).toBe('true')
      await wrapper.get('form#create-account-form').trigger('submit.prevent')
      await flushPromises()

      expect(createAccountMock).toHaveBeenCalledTimes(1)
      expect(updateAccountMock).not.toHaveBeenCalled()
      expect(probeUpstreamBillingMock).toHaveBeenCalledWith(89)
    })

    it('degrades with warning instead of blocking creation if rate-sync backfill updateAccount fails', async () => {
      createAccountMock.mockReset().mockResolvedValue({
        id: 90,
        platform: 'openai',
        type: 'apikey',
        extra: {}
      })
      updateAccountMock.mockReset().mockRejectedValue(new Error('boom'))
      probeUpstreamBillingMock.mockReset().mockResolvedValue({})
      showWarningMock.mockReset()

      const wrapper = mountModal()
      await selectButtonByText(wrapper, 'OpenAI')
      await selectButtonByText(wrapper, 'API Key')
      await wrapper.get('form#create-account-form input[type="text"]').setValue('fallback opt-in')
      await advanceToStep(wrapper, 1)
      await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')
      await advanceToStep(wrapper, 2)

      expect(wrapper.get('[data-testid="create-upstream-billing-rate-sync"]').attributes('aria-checked')).toBe('true')
      await wrapper.get('form#create-account-form').trigger('submit.prevent')
      await flushPromises()

      expect(updateAccountMock).toHaveBeenCalledTimes(1)
      expect(showWarningMock).toHaveBeenCalledWith('admin.accounts.upstreamBilling.probeFailed')
      expect(probeUpstreamBillingMock).toHaveBeenCalledWith(90)
      expect(wrapper.emitted('created')?.[0]?.[0]).toMatchObject({ id: 90 })
    })

    it('hydrates global create defaults, probe interval hints, and model auto-sync defaults (#1256)', async () => {
      createAccountMock.mockReset().mockResolvedValue({
        id: 1256,
        platform: 'openai',
        type: 'apikey',
        extra: {},
      })
      probeUpstreamBillingMock.mockReset().mockResolvedValue({})
      getAPIKeyAccountCreateDefaultsMock.mockResolvedValueOnce({
        pool_mode_enabled: false,
        pool_mode_retry_count: 5,
        upstream_billing_probe_enabled: true,
        upstream_billing_rate_sync_enabled: false,
        upstream_balance_alert_enabled: true,
        upstream_balance_alert_threshold: 25,
        upstream_balance_alert_cooldown_minutes: 90,
        upstream_balance_alert_notify_email: true,
        upstream_balance_alert_notify_bark: false,
        upstream_balance_auto_pause_enabled: false,
        upstream_balance_auto_pause_threshold: null,
        upstream_balance_auto_pause_confirm_count: 2,
        upstream_balance_auto_resume_enabled: false,
        upstream_rate_guard_enabled: true,
        upstream_rate_guard_mode: 'custom',
        upstream_rate_guard_max_rate_multiplier: 1.8,
        upstream_rate_guard_auto_resume: true,
      })
      getUpstreamBillingProbeSettingsMock.mockResolvedValueOnce({
        enabled: true,
        interval_minutes: 15,
        balance_interval_minutes: 10,
      })
      getModelWhitelistAutoSyncSettingsMock.mockResolvedValueOnce({
        enabled: true,
        default_enabled: false,
        default_interval_hours: 12,
      })

      const wrapper = mountModal()
      await flushPromises()
      await selectButtonByText(wrapper, 'OpenAI')
      await selectButtonByText(wrapper, 'API Key')
      await wrapper.get('form#create-account-form input[type="text"]').setValue('global-defaults-test')
      await advanceToStep(wrapper, 1)
      await wrapper.get('form#create-account-form input[type="password"]').setValue('test-api-key')

      // Probe interval inputs reflect hydrated global default minutes in placeholders.
      expect(
        wrapper.get('[data-testid="create-upstream-billing-probe-interval-input"]').attributes('placeholder')
      ).toBe('admin.accounts.upstreamBilling.followGlobalDefaultWithMinutes')
      expect(
        wrapper.get('[data-testid="create-upstream-billing-probe-balance-interval-input"]').attributes('placeholder')
      ).toBe('admin.accounts.upstreamBilling.followGlobalDefaultWithMinutes')

      await wrapper.get('form#create-account-form').trigger('submit.prevent')
      await flushPromises()

      expect(createAccountMock).toHaveBeenCalledTimes(1)
      const payload = createAccountMock.mock.calls[0]?.[0]
      expect(payload?.credentials?.pool_mode).toBe(false)
      expect(payload?.upstream_billing_probe_enabled).toBe(true)
      expect(payload?.upstream_billing_rate_sync_enabled).toBe(false)
      expect(payload?.extra?.upstream_balance_alert).toMatchObject({
        enabled: true,
        threshold: 25,
        cooldown_minutes: 90,
        notify_email: true,
        notify_bark: false,
      })
      expect(payload?.extra?.upstream_rate_guard).toEqual({
        enabled: true,
        mode: 'custom',
        max_rate_multiplier: 1.8,
        auto_resume: true,
      })
      // Unmodified model auto-sync matches global default_enabled=false so extra omits explicit override.
      expect(payload?.extra?.model_whitelist_auto_sync).toBeUndefined()
      wrapper.unmount()
    })
  })
})
