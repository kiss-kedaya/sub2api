import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ref } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import AgentSetupGuide from '../AgentSetupGuide.vue'
import CcsImportModal from '@/components/keys/CcsImportModal.vue'
import RevealApiKeyDialog from '@/components/keys/RevealApiKeyDialog.vue'
import ApiKeySecretDialog from '@/components/keys/ApiKeySecretDialog.vue'
import Select from '@/components/common/Select.vue'
import { useEphemeralKeyStore } from '@/stores/ephemeralKeys'
import english from '@/i18n/locales/en/docs'

const mocks = vi.hoisted(() => ({
  copy: vi.fn().mockResolvedValue(true),
  listKeys: vi.fn().mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20, pages: 0 }),
  createKey: vi.fn(),
  getVerificationFactors: vi.fn().mockResolvedValue({
    password_available: true,
    totp_enabled: false,
    passkey_count: 0,
    preferred: 'password',
    available_methods: ['password'],
    seal_available: true,
    create_verification_required: false,
  }),
  getAvailableGroups: vi.fn().mockResolvedValue([
    { id: 1, name: 'Claude Group', platform: 'anthropic', rate_multiplier: 1, subscription_type: 'standard', peak_rate_enabled: false, peak_start: '', peak_end: '', peak_rate_multiplier: 1, description: '' },
    { id: 2, name: 'OpenAI Group', platform: 'openai', rate_multiplier: 1, subscription_type: 'standard', peak_rate_enabled: false, peak_start: '', peak_end: '', peak_rate_multiplier: 1, description: '' },
  ]),
  getUserGroupRates: vi.fn().mockResolvedValue({}),
  showSuccess: vi.fn(),
  showError: vi.fn(),
}))

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({ copyToClipboard: mocks.copy }),
}))

vi.mock('@/api', () => ({
  keysAPI: {
    list: mocks.listKeys,
    create: mocks.createKey,
    getVerificationFactors: mocks.getVerificationFactors,
    putSecretSeal: vi.fn().mockResolvedValue({ message: 'ok' }),
    authorizeReveal: vi.fn(),
    getSecretSeal: vi.fn(),
  },
  userGroupsAPI: {
    getAvailable: mocks.getAvailableGroups,
    getUserGroupRates: mocks.getUserGroupRates,
  },
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showSuccess: mocks.showSuccess,
    showError: mocks.showError,
    showWarning: vi.fn(),
  }),
}))

const accountDataEpoch = ref(0)

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({
    user: { id: 1, email: 'user@example.test', role: 'user' },
    get accountDataEpoch() { return accountDataEpoch.value },
    isAuthenticated: true,
  }),
}))

function resolveEn(key: string, params?: Record<string, unknown>): string {
  const raw = key
    .split('.')
    .reduce<unknown>((value, part) => (value as Record<string, unknown>)?.[part], english)
  if (typeof raw !== 'string') return key
  if (!params) return raw
  return raw.replace(/\{(\w+)\}/g, (_, name: string) => String(params[name] ?? ''))
}

vi.mock('vue-i18n', async (importOriginal) => ({
  ...(await importOriginal<typeof import('vue-i18n')>()),
  useI18n: () => ({
    locale: { value: 'en' },
    t: (key: string, params?: Record<string, unknown>) => resolveEn(key, params),
  }),
}))

async function mountGuide(props: {
  origin?: string
  siteName?: string
  isAuthenticated?: boolean
  selectedAgentId?: string
  selectedDevice?: 'desktop' | 'mobile' | ''
  routeHash?: string
  initialUrl?: string
} = {}) {
  const pinia = createPinia()
  setActivePinia(pinia)
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/docs', component: { template: '<div />' } },
      { path: '/keys', component: { template: '<div />' } },
      { path: '/login', component: { template: '<div />' } },
      { path: '/model-plaza', component: { template: '<div />' } },
      { path: '/usage', component: { template: '<div />' } },
      { path: '/monitor', component: { template: '<div />' } },
    ],
  })
  await router.push(props.initialUrl ?? '/docs?page=agent-setup')
  await router.isReady()

  const wrapper = mount(AgentSetupGuide, {
    attachTo: document.body,
    props: {
      origin: props.origin ?? 'https://gateway.example.test',
      siteName: props.siteName ?? 'Example Gateway',
      isAuthenticated: props.isAuthenticated ?? false,
      selectedAgentId: props.selectedAgentId ?? '',
      selectedDevice: props.selectedDevice,
      routeHash: props.routeHash,
    },
    global: {
      plugins: [pinia, router],
      stubs: {
        Transition: { template: '<slot />' },
        teleport: true,
      },
    },
  })
  await vi.dynamicImportSettled()
  await flushPromises()
  return { wrapper, router, pinia }
}

describe('AgentSetupGuide', () => {
  beforeEach(() => {
    accountDataEpoch.value = 0
    mocks.copy.mockClear()
    mocks.showSuccess.mockClear()
    mocks.showError.mockClear()
    mocks.listKeys.mockReset()
    mocks.listKeys.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20, pages: 0 })
    mocks.getVerificationFactors.mockReset()
    mocks.getVerificationFactors.mockResolvedValue({
      password_available: true,
      totp_enabled: false,
      passkey_count: 0,
      preferred: 'password',
      available_methods: ['password'],
      seal_available: true,
      create_verification_required: false,
    })
    mocks.getAvailableGroups.mockReset()
    mocks.getAvailableGroups.mockResolvedValue([
      { id: 1, name: 'Claude Group', platform: 'anthropic', rate_multiplier: 1, subscription_type: 'standard', peak_rate_enabled: false, peak_start: '', peak_end: '', peak_rate_multiplier: 1, description: '' },
      { id: 2, name: 'OpenAI Group', platform: 'openai', rate_multiplier: 1, subscription_type: 'standard', peak_rate_enabled: false, peak_start: '', peak_end: '', peak_rate_multiplier: 1, description: '' },
    ])
    mocks.getUserGroupRates.mockReset()
    mocks.getUserGroupRates.mockResolvedValue({})
    mocks.createKey.mockReset()
    mocks.createKey.mockResolvedValue({
      id: 77,
      user_id: 1,
      key_prefix: 'sk-demo-',
      key_masked: 'sk-demo-****-7777',
      name: 'Agent Key',
      group_id: 1,
      group_ids: [1, 2],
      status: 'active',
      ip_whitelist: [],
      ip_blacklist: [],
      quota: 0,
      quota_used: 0,
      expires_at: null,
      created_at: '2026-11-27T00:00:00Z',
      updated_at: '2026-11-27T00:00:00Z',
      key: 'test-key-must-not-leak-000077',
    })
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue({
        ok: true,
        status: 200,
        json: async () => ({ data: [{ id: 'claude-sonnet-4-6' }, { id: 'gpt-5.6-sol' }] }),
      }),
    )
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.unstubAllGlobals()
    vi.restoreAllMocks()
    document.body.innerHTML = ''
  })

  it('renders the interactive CC Switch simulator, preserves guest redirect query, and filters agents by workflow', async () => {
    const { wrapper, router } = await mountGuide()

    expect(wrapper.find('[data-testid="site-ccswitch-workflow"]').exists()).toBe(true)
    expect(wrapper.findAll('[data-testid="site-ccswitch-workflow"] ol > li')).toHaveLength(4)
    expect(wrapper.find('[data-testid="ccswitch-interactive-demo"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="ccs-demo-apps-pane"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="overview-active-shot"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-testid="agent-card-grid"] > a')).toHaveLength(10)

    const loginHref = wrapper.get('[data-testid="agent-overview-keys-cta"]').attributes('href')!
    expect(router.resolve(loginHref).path).toBe('/login')
    expect(router.resolve(loginHref).query.redirect).toBe('/docs?page=agent-setup')

    const usageHref = wrapper.get('[data-testid="agent-quick-usage"]').attributes('href')!
    expect(router.resolve(usageHref).path).toBe('/login')
    expect(router.resolve(usageHref).query.redirect).toBe('/docs?page=agent-setup')

    await wrapper.get('[data-testid="agent-filter-ide"]').trigger('click')
    const ideCards = wrapper.findAll('[data-testid="agent-card-grid"] > a')
    expect(ideCards.length).toBeGreaterThanOrEqual(2)
    expect(ideCards.some((card) => card.text().includes('Cursor'))).toBe(true)

    await wrapper.get('[data-testid="agent-filter-ccswitch"]').trigger('click')
    const ccsCards = wrapper.findAll('[data-testid="agent-card-grid"] > a')
    expect(ccsCards.some((card) => card.text().includes('Claude Code'))).toBe(true)
    expect(ccsCards.some((card) => card.text().includes('Cursor'))).toBe(false)

    await wrapper.get('[data-testid="agent-copy-gateway"]').trigger('click')
    await flushPromises()
    expect(mocks.copy).toHaveBeenCalledWith('https://gateway.example.test', 'Copied')
    wrapper.unmount()
  })

  it.each(['success', 'failure'])('ignores late key creation %s after a same-user session change', async (outcome) => {
    let finish!: () => void
    const pending = new Promise<void>((resolve) => { finish = resolve })
    mocks.createKey.mockImplementationOnce(async () => {
      await pending
      if (outcome === 'failure') throw new Error('previous session')
      return { id: 88, key: 'previous-session' }
    })

    const { wrapper, pinia } = await mountGuide({ isAuthenticated: true })
    await wrapper.get('[data-testid="workflow-step-2"]').trigger('click')
    await wrapper.get('[data-testid="ccs-guided-create-key-btn"]').trigger('click')
    await flushPromises()
    const submit = wrapper.get('[data-testid="create-key-submit-btn"]')
    await submit.trigger('click')
    expect(mocks.createKey).toHaveBeenCalledTimes(1)
    expect(submit.attributes('disabled')).toBeDefined()

    accountDataEpoch.value += 1
    await flushPromises()
    expect(wrapper.find('[data-testid="create-api-key-modal-form"]').exists()).toBe(false)

    // A fresh modal must not receive the previous operation's completion.
    await wrapper.get('[data-testid="ccs-guided-create-key-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="create-key-submit-btn"]').attributes('disabled')).toBeUndefined()

    finish()
    await flushPromises()
    expect(useEphemeralKeyStore(pinia).recall(88)).toBeUndefined()
    expect(mocks.showSuccess).not.toHaveBeenCalled()
    expect(mocks.showError).not.toHaveBeenCalled()
    expect(wrapper.find('[data-test="api-key-secret-dialog"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="create-api-key-modal-form"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('completes real in-page key creation -> ApiKeySecretDialog -> real ccswitch:// import from Overview', async () => {
    const { wrapper } = await mountGuide({ isAuthenticated: true })

    // Primary hero CTA opens in-page CreateApiKeyModal; secondary link goes to /keys
    expect(wrapper.get('[data-testid="agent-overview-manage-keys"]').attributes('href')).toBe('/keys')
    expect(wrapper.get('[data-testid="agent-quick-plaza"]').attributes('href')).toBe('/model-plaza')
    expect(wrapper.get('[data-testid="agent-quick-usage"]').attributes('href')).toBe('/usage')

    // Persistent 导入到 CCS button is visible even before creating a key, and STEP 03 bottom CTA says Import to CC Switch
    expect(wrapper.find('[data-testid="docs-apikey-import-ccs-btn"]').exists()).toBe(true)
    await wrapper.get('[data-testid="workflow-step-3"]').trigger('click')
    expect(wrapper.get('[data-testid="overview-step-import-ccs"]').text()).toContain('Import to CC Switch')
    await wrapper.get('[data-testid="workflow-step-1"]').trigger('click')

    // Step 1: Apps view — install OpenClaw
    expect(wrapper.find('[data-testid="ccs-demo-apps-pane"]').exists()).toBe(true)
    await wrapper.get('[data-testid="demo-install-app-openclaw"]').trigger('click')
    await new Promise((r) => setTimeout(r, 450))
    await flushPromises()
    expect(wrapper.find('[data-testid="demo-sidebar-app-openclaw"]').exists()).toBe(true)

    // Step 2: Click workflow step 2 -> click guided Create Key button -> opens real CreateApiKeyModal
    await wrapper.get('[data-testid="workflow-step-2"]').trigger('click')
    await wrapper.get('[data-testid="ccs-guided-create-key-btn"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="create-api-key-modal-form"]').exists()).toBe(true)
    await wrapper.get('[data-testid="create-key-submit-btn"]').trigger('click')
    await flushPromises()

    expect(mocks.createKey).toHaveBeenCalled()
    expect(wrapper.find('[data-test="api-key-secret-dialog"]').exists()).toBe(true)
    expect(wrapper.get('[data-test="api-key-secret-value"]').text()).toBe('test-key-must-not-leak-000077')

    // Click Import to CCS inside ApiKeySecretDialog -> opens real CcsImportModal -> triggers ccswitch:// deeplink
    await wrapper.get('[data-test="api-key-secret-import-ccs"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-test="ccs-import-modal"]').exists()).toBe(true)

    const confirmLink = wrapper.get('[data-test="ccs-import-confirm"]')
    expect(confirmLink.element.tagName).toBe('A')
    expect(confirmLink.attributes('href')).toMatch(/^ccswitch:\/\/v1\/import\?/)
    document.addEventListener('click', (e) => e.preventDefault(), { once: true })
    await confirmLink.trigger('click')
    window.dispatchEvent(new Event('blur'))
    await flushPromises()

    // Simulator advances to Step 4 showing Example Gateway provider card first with zero competitor brands
    expect(wrapper.find('[data-testid="ccs-demo-provider-pane"]').exists()).toBe(true)
    const providerText = wrapper.get('[data-testid="ccs-demo-provider-pane"]').text()
    expect(providerText).toContain('Example Gateway')
    expect(providerText).not.toMatch(/AICodeMirror|PackyCode|APINebula|PatewayAI/i)

    // Sidebar Usage view works inside the simulator without competitor brands
    await wrapper.get('[data-testid="demo-sidebar-usage"]').trigger('click')
    const usagePane = wrapper.get('[data-testid="ccs-demo-usage-pane"]')
    expect(usagePane.exists()).toBe(true)
    expect(usagePane.text()).not.toMatch(/PackyCode/i)

    wrapper.unmount()
  })

  it('defaults agent detail pages (opencode & claude-code) to manual setup, preserves live key across agent switch, and supports 7-app ccswitch-ecosystem import', async () => {
    const { wrapper, router } = await mountGuide({
      selectedAgentId: 'opencode',
      isAuthenticated: false,
    })

    expect(wrapper.get('[data-testid="agent-detail-header"]').text()).toContain('OpenCode + Example Gateway')
    const detailLoginHref = wrapper.get('[data-testid="agent-detail-keys-cta"]').attributes('href')!
    expect(router.resolve(detailLoginHref).path).toBe('/login')
    expect(router.resolve(detailLoginHref).query.redirect).toBe('/docs?page=agent-setup&agent=opencode')

    // Must default to Manual setup!
    expect(wrapper.find('[data-testid="agent-manual-panel"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="agent-ccswitch-panel"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="setup-mode-manual"]').attributes('aria-selected')).toBe('true')

    // Apply a live key in DocsApiKeyBar
    const demoKey = 'demo-user-key-9876543210'
    await wrapper.get('[data-testid="docs-apikey-paste-input"]').setValue(demoKey)
    await wrapper.get('[data-testid="docs-apikey-apply-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="docs-apikey-display"]').text()).toBe(demoKey)

    // Switching to another agent resets mode to manual AND preserves liveApiKey!
    await wrapper.get('[data-testid="setup-mode-ccswitch"]').trigger('click')
    expect(wrapper.find('[data-testid="agent-ccswitch-panel"]').exists()).toBe(true)

    await wrapper.setProps({ selectedAgentId: 'claude-code' })
    await flushPromises()
    expect(wrapper.find('[data-testid="agent-manual-panel"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="docs-apikey-display"]').text()).toBe(demoKey)

    await wrapper.get('[data-testid="agent-os-powershell"]').trigger('click')
    expect(wrapper.get('[data-testid="agent-manual-panel"]').text()).toContain('$env:ANTHROPIC_BASE_URL="https://gateway.example.test"')
    expect(wrapper.get('[data-testid="agent-manual-panel"]').text()).toContain('%USERPROFILE%\\.claude\\settings.json')

    await wrapper.get('[data-testid="agent-model-input"]').setValue('claude-opus-5-5')
    expect(wrapper.get('[data-testid="agent-manual-panel"]').text()).toContain('$env:ANTHROPIC_MODEL="claude-opus-5-5"')

    // Switch to ccswitch-ecosystem and verify CcsImportModal offers all 7 ecosystem apps
    await wrapper.setProps({ selectedAgentId: 'ccswitch-ecosystem' })
    await flushPromises()
    await wrapper.get('[data-testid="setup-mode-ccswitch"]').trigger('click')
    await wrapper.get('[data-testid="agent-direct-ccs-import"]').trigger('click')
    await flushPromises()
    const ccsModal = wrapper.getComponent(CcsImportModal)
    const platformSelect = ccsModal.findAllComponents(Select)[0]
    const optionValues = (platformSelect.props('options') as Array<{ value: string }>).map((o) => o.value)
    expect(optionValues).toEqual(['hermes', 'pi', 'mcode', 'kimi', 'dsh', 'agy', 'omp'])

    wrapper.unmount()
  })

  it('auto-fills remembered keys from useEphemeralKeyStore on authenticated mount without password prompt', async () => {
    mocks.listKeys.mockResolvedValue({
      items: [
        {
          id: 501,
          user_id: 1,
          key_prefix: 'sk-demo-',
          key_masked: 'sk-demo-****-0501',
          name: 'Remembered Key',
          group_id: 1,
          group: { id: 1, name: 'Claude', platform: 'anthropic' },
          status: 'active',
          ip_whitelist: [],
          ip_blacklist: [],
          quota: 0,
          quota_used: 0,
          expires_at: null,
          created_at: '2026-11-27T00:00:00Z',
          updated_at: '2026-11-27T00:00:00Z',
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })

    const pinia = createPinia()
    setActivePinia(pinia)
    const ephemeralKeys = useEphemeralKeyStore()
    ephemeralKeys.remember(501, 'demo-remembered-0501')

    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/docs', component: { template: '<div />' } },
        { path: '/keys', component: { template: '<div />' } },
        { path: '/login', component: { template: '<div />' } },
        { path: '/model-plaza', component: { template: '<div />' } },
        { path: '/usage', component: { template: '<div />' } },
      ],
    })
    await router.push('/docs?page=agent-setup&agent=opencode')
    await router.isReady()

    const wrapper = mount(AgentSetupGuide, {
      attachTo: document.body,
      props: {
        origin: 'https://gateway.example.test',
        siteName: 'Example Gateway',
        isAuthenticated: true,
        selectedAgentId: 'opencode',
      },
      global: {
        plugins: [pinia, router],
        stubs: { Transition: { template: '<slot />' }, teleport: true },
      },
    })
    await flushPromises()

    expect(wrapper.get('[data-testid="docs-apikey-display"]').text()).toBe('demo-remembered-0501')
    expect(wrapper.text()).not.toContain('YOUR_API_KEY')
    wrapper.unmount()
  })

  it('renders per-field copyable param cards for VS Code (Cline / Roo Code) and copies unmasked raw snippets even when masked on screen', async () => {
    const { wrapper } = await mountGuide({ selectedAgentId: 'vscode' })

    const card0 = wrapper.get('[data-testid="agent-param-card-0-0"]')
    const card1 = wrapper.get('[data-testid="agent-param-card-0-1"]')
    expect(card0.text()).toContain('OpenAI Compatible')
    expect(card1.text()).toContain('Anthropic')
    expect(wrapper.find('[data-testid="agent-copy-step-0-0"]').exists()).toBe(false)

    await wrapper.get('[data-testid="agent-copy-param-0-0-1"]').trigger('click')
    await flushPromises()
    expect(mocks.copy).toHaveBeenCalledWith('https://gateway.example.test/v1', 'Copied')

    expect(wrapper.find('[data-testid="param-fill-key-btn-0-0-2"]').exists()).toBe(true)

    const demoKey = 'demo-user-key-9876543210'
    await wrapper.get('[data-testid="docs-apikey-paste-input"]').setValue(demoKey)
    await wrapper.get('[data-testid="docs-apikey-apply-btn"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-testid="param-apikey-value-0-0-2"]').text()).toBe(demoKey)
    expect(wrapper.get('[data-testid="param-apikey-value-0-1-2"]').text()).toBe(demoKey)
    expect(wrapper.text()).not.toContain('YOUR_API_KEY')

    // Masking display still copies the real raw key via rawCatalog without string reverse-replacement
    await wrapper.get('[data-testid="docs-apikey-toggle-mask"]').trigger('click')
    expect(wrapper.get('[data-testid="param-apikey-value-0-0-2"]').text()).toContain('••••••••')
    mocks.copy.mockClear()
    await wrapper.get('[data-testid="agent-copy-param-0-0-2"]').trigger('click')
    await flushPromises()
    expect(mocks.copy).toHaveBeenCalledWith(demoKey, 'Copied')

    mocks.copy.mockClear()
    await wrapper.get('[data-testid="agent-copy-verify"]').trigger('click')
    await flushPromises()
    expect(mocks.copy.mock.calls[0][0]).toContain(demoKey)
    expect(mocks.copy.mock.calls[0][0]).not.toContain('••••••••')

    wrapper.unmount()
  })

  it('supports 1-click in-browser connectivity verification and reports success & 401 errors clearly', async () => {
    const fetchMock = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        status: 200,
        json: async () => ({ data: [{ id: 'claude-sonnet-4-6' }] }),
      })
      .mockResolvedValueOnce({
        ok: true,
        status: 200,
        json: async () => ({ data: [{ id: 'claude-sonnet-4-6' }, { id: 'gpt-5.6-sol' }] }),
      })
      .mockResolvedValueOnce({
        ok: false,
        status: 401,
        json: async () => ({}),
      })
    vi.stubGlobal('fetch', fetchMock)

    const { wrapper } = await mountGuide({ selectedAgentId: 'vscode' })
    const demoKey = 'demo-verify-key-11223344'
    await wrapper.get('[data-testid="docs-apikey-paste-input"]').setValue(demoKey)
    await wrapper.get('[data-testid="docs-apikey-apply-btn"]').trigger('click')
    await flushPromises()

    await wrapper.get('[data-testid="agent-browser-verify-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="agent-browser-verify-result"]').text()).toContain('2')

    await wrapper.get('[data-testid="agent-browser-verify-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="agent-browser-verify-result"]').text()).toContain('401')

    wrapper.unmount()
  })

  it('opens IDE-only agents (Cursor) directly in in-app setup mode with structured param cards and no redundant CC Switch tabs', async () => {
    const { wrapper } = await mountGuide({ selectedAgentId: 'cursor' })

    expect(wrapper.get('[data-testid="agent-detail-header"]').text()).toContain('Cursor + Example Gateway')
    expect(wrapper.find('[data-testid="setup-mode-ccswitch"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="agent-manual-panel"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="agent-param-card-0-0"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="agent-manual-panel"]').text()).toContain('https://gateway.example.test/v1')
    wrapper.unmount()
  })

  it('emits updated TOC items when switching between overview and agent detail', async () => {
    const { wrapper } = await mountGuide()
    const emitted = wrapper.emitted('toc-change')
    expect(emitted).toBeTruthy()
    expect(emitted![0][0]).toEqual(
      expect.arrayContaining([
        expect.objectContaining({ id: 'site-ccswitch-workflow' }),
        expect.objectContaining({ id: 'pick-your-agent' }),
      ]),
    )

    await wrapper.setProps({ selectedAgentId: 'codex' })
    const latest = wrapper.emitted('toc-change')!.at(-1)![0]
    expect(latest).toEqual(
      expect.arrayContaining([
        expect.objectContaining({ id: 'quick-start' }),
        expect.objectContaining({ id: 'verify-connection' }),
        expect.objectContaining({ id: 'other-agents' }),
      ]),
    )
    wrapper.unmount()
  })

  it('uses Nuxt UI Select (no native <select>), prevents clearKey refill across Overview/Detail, and preserves activeKeyName on Overview->Detail navigation', async () => {
    mocks.listKeys.mockResolvedValue({
      items: [
        {
          id: 601,
          user_id: 1,
          key_prefix: 'sk-demo-',
          key_masked: 'sk-demo-****-0601',
          name: 'First Key',
          group_id: 1,
          has_sealed_secret: true,
          group: { id: 1, name: 'Claude', platform: 'anthropic' },
          status: 'active',
          ip_whitelist: [],
          ip_blacklist: [],
          quota: 0,
          quota_used: 0,
          expires_at: null,
          created_at: '2026-11-27T00:00:00Z',
          updated_at: '2026-11-27T00:00:00Z',
        },
        {
          id: 602,
          user_id: 1,
          key_prefix: 'sk-demo-',
          key_masked: 'sk-demo-****-0602',
          name: 'Second Key',
          group_id: 2,
          has_sealed_secret: false,
          group: { id: 2, name: 'OpenAI', platform: 'openai' },
          status: 'active',
          ip_whitelist: [],
          ip_blacklist: [],
          quota: 0,
          quota_used: 0,
          expires_at: null,
          created_at: '2026-11-27T00:00:00Z',
          updated_at: '2026-11-27T00:00:00Z',
        },
      ],
      total: 2,
      page: 1,
      page_size: 20,
      pages: 1,
    })

    const pinia = createPinia()
    setActivePinia(pinia)
    const ephemeralKeys = useEphemeralKeyStore()
    ephemeralKeys.remember(601, 'demo-remembered-0601')
    ephemeralKeys.remember(602, 'demo-remembered-0602')

    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/docs', component: { template: '<div />' } },
        { path: '/keys', component: { template: '<div />' } },
        { path: '/login', component: { template: '<div />' } },
        { path: '/model-plaza', component: { template: '<div />' } },
        { path: '/usage', component: { template: '<div />' } },
      ],
    })
    await router.push('/docs?page=agent-setup')
    await router.isReady()

    const wrapper = mount(AgentSetupGuide, {
      attachTo: document.body,
      props: {
        origin: 'https://gateway.example.test',
        siteName: 'Example Gateway',
        isAuthenticated: true,
        selectedAgentId: '',
      },
      global: {
        plugins: [pinia, router],
        stubs: { Transition: { template: '<slot />' }, teleport: true },
      },
    })
    await flushPromises()

    // Should auto-fill Second Key (activeKeyId = 602) and preserve activeKeyName when switching to Detail
    expect(wrapper.get('[data-testid="docs-apikey-display"]').text()).toBe('demo-remembered-0602')
    await wrapper.setProps({ selectedAgentId: 'opencode' })
    await flushPromises()
    expect(wrapper.get('[data-testid="docs-apikey-bar"]').text()).toContain('Second Key')

    // Clearing key sets autoFillSuppressed so navigating back to Overview does NOT silently refill
    await wrapper.get('[data-testid="docs-apikey-clear"]').trigger('click')
    await flushPromises()
    expect(ephemeralKeys.autoFillSuppressed).toBe(true)
    expect(wrapper.find('[data-testid="docs-apikey-display"]').exists()).toBe(false)
    expect(wrapper.find('select').exists()).toBe(false)
    expect(wrapper.find('[data-testid="docs-apikey-select"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="docs-apikey-import-ccs-btn"]').exists()).toBe(true)

    await wrapper.setProps({ selectedAgentId: '' })
    await flushPromises()
    expect(wrapper.find('[data-testid="docs-apikey-display"]').exists()).toBe(false)

    wrapper.unmount()
  })

  it('does not re-open CcsImportModal on ApiKeySecretDialog Done after cancelling an in-dialog CcsImportModal', async () => {
    vi.useFakeTimers()
    const { wrapper } = await mountGuide({ isAuthenticated: true })

    await wrapper.get('[data-testid="workflow-step-3"]').trigger('click')
    await wrapper.get('[data-testid="overview-step-import-ccs"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="create-api-key-modal-form"]').exists()).toBe(true)
    await wrapper.get('[data-testid="create-key-submit-btn"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-test="api-key-secret-dialog"]').exists()).toBe(true)
    expect(wrapper.get('[data-test="api-key-secret-value"]').text()).toBe('test-key-must-not-leak-000077')

    // User clicks Import to CCS inside ApiKeySecretDialog -> CcsImportModal opens
    await wrapper.get('[data-test="api-key-secret-import-ccs"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-test="ccs-import-modal"]').exists()).toBe(true)

    // User cancels CcsImportModal
    const ccsModal = wrapper.getComponent(CcsImportModal)
    const cancelBtn = ccsModal
      .findAll('button')
      .find((btn) => btn.text().includes('common.cancel') || btn.text().includes('Cancel'))
    expect(cancelBtn).toBeDefined()
    await cancelBtn!.trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-test="ccs-import-modal"]').exists()).toBe(false)

    // Wait for ApiKeySecretDialog MIN_VISIBLE_MS (1000ms) so Done unlocks, then click Done
    vi.advanceTimersByTime(1100)
    await flushPromises()
    await wrapper.get('[data-test="api-key-secret-done"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-test="api-key-secret-dialog"]').exists()).toBe(false)
    expect(wrapper.find('[data-test="ccs-import-modal"]').exists()).toBe(false)

    wrapper.unmount()
  })

  it('still opens CcsImportModal once when clicking ApiKeySecretDialog Done directly after Create Key without in-dialog import', async () => {
    vi.useFakeTimers()
    const { wrapper } = await mountGuide({ isAuthenticated: true })

    await wrapper.get('[data-testid="workflow-step-3"]').trigger('click')
    await wrapper.get('[data-testid="overview-step-import-ccs"]').trigger('click')
    await flushPromises()

    await wrapper.get('[data-testid="create-key-submit-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-test="api-key-secret-dialog"]').exists()).toBe(true)

    vi.advanceTimersByTime(1100)
    await flushPromises()
    await wrapper.get('[data-test="api-key-secret-done"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-test="api-key-secret-dialog"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-test="ccs-import-modal"]')).toHaveLength(1)

    wrapper.unmount()
  })

  it('opens CcsImportModal after guest pastes and applies a key following agent-direct-ccs-import (Defect A)', async () => {
    const { wrapper } = await mountGuide({
      isAuthenticated: false,
      selectedAgentId: 'opencode',
    })

    await wrapper.get('[data-testid="setup-mode-ccswitch"]').trigger('click')
    await wrapper.get('[data-testid="agent-direct-ccs-import"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-test="ccs-import-modal"]').exists()).toBe(false)

    await wrapper.get('[data-testid="docs-apikey-paste-input"]').setValue('test-key-must-not-leak-guest-01')
    await wrapper.get('[data-testid="docs-apikey-apply-btn"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-test="ccs-import-modal"]').exists()).toBe(true)
    const confirmLink = wrapper.get('[data-test="ccs-import-confirm"]')
    expect(confirmLink.element.tagName).toBe('A')
    expect(confirmLink.attributes('href')).toMatch(/^ccswitch:\/\/v1\/import\?/)

    wrapper.unmount()
  })

  it('does not re-open CcsImportModal when cancelling RevealApiKeyDialog without unlocking after prior sealed key clear (Defect B)', async () => {
    mocks.listKeys.mockResolvedValue({
      items: [
        {
          id: 601,
          user_id: 1,
          key_prefix: 'sk-demo-',
          key_masked: 'sk-demo-****-0601',
          name: 'Sealed Key',
          group_id: 1,
          has_sealed_secret: true,
          group: { id: 1, name: 'Claude', platform: 'anthropic' },
          status: 'active',
          ip_whitelist: [],
          ip_blacklist: [],
          quota: 0,
          quota_used: 0,
          expires_at: null,
          created_at: '2026-11-27T00:00:00Z',
          updated_at: '2026-11-27T00:00:00Z',
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })

    const pinia = createPinia()
    setActivePinia(pinia)
    const ephemeralKeys = useEphemeralKeyStore()
    ephemeralKeys.remember(601, 'test-key-must-not-leak-sealed-601')

    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/docs', component: { template: '<div />' } },
        { path: '/keys', component: { template: '<div />' } },
        { path: '/login', component: { template: '<div />' } },
        { path: '/model-plaza', component: { template: '<div />' } },
        { path: '/usage', component: { template: '<div />' } },
      ],
    })
    await router.push('/docs?page=agent-setup')
    await router.isReady()

    const wrapper = mount(AgentSetupGuide, {
      attachTo: document.body,
      props: {
        origin: 'https://gateway.example.test',
        siteName: 'Example Gateway',
        isAuthenticated: true,
        selectedAgentId: '',
      },
      global: {
        plugins: [pinia, router],
        stubs: { Transition: { template: '<slot />' }, teleport: true },
      },
    })
    await flushPromises()

    // Clear the pre-remembered sealed key
    await wrapper.get('[data-testid="docs-apikey-clear"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="docs-apikey-display"]').exists()).toBe(false)

    // Path 1: persistent docs-apikey-import-ccs-btn -> RevealApiKeyDialog -> Cancel without unlocking
    await wrapper.get('[data-testid="docs-apikey-import-ccs-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-test="api-key-reveal-dialog"]').exists()).toBe(true)

    await wrapper.get('[data-test="api-key-reveal-cancel"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-test="api-key-reveal-dialog"]').exists()).toBe(false)
    expect(wrapper.find('[data-test="ccs-import-modal"]').exists()).toBe(false)

    // Path 2: overview-step-import-ccs -> RevealApiKeyDialog -> Cancel without unlocking -> must clear pending state
    await wrapper.get('[data-testid="workflow-step-3"]').trigger('click')
    await wrapper.get('[data-testid="overview-step-import-ccs"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-test="api-key-reveal-dialog"]').exists()).toBe(true)

    await wrapper.get('[data-test="api-key-reveal-cancel"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-test="api-key-reveal-dialog"]').exists()).toBe(false)
    expect(wrapper.find('[data-test="ccs-import-modal"]').exists()).toBe(false)

    // Subsequent key paste must NOT trigger the cancelled overview-step-import-ccs flow
    await wrapper.get('[data-testid="docs-apikey-paste-input"]').setValue('test-key-must-not-leak-after-cancel-02')
    await wrapper.get('[data-testid="docs-apikey-apply-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-test="ccs-import-modal"]').exists()).toBe(false)

    wrapper.unmount()
  })

  it('switches cleanly to mobile mode, removes all CC Switch UI, updates URL & TOC, and preserves device=mobile in login redirect', async () => {
    const { wrapper, router } = await mountGuide({ isAuthenticated: false })

    expect(wrapper.get('[data-testid="agent-device-desktop"]').attributes('aria-selected')).toBe('true')
    // Gateway origin code in Hero must remain visible on narrow mobile viewports (no hidden sm:inline)
    const originCode = wrapper.get('[data-testid="agent-overview-origin-code"]')
    expect(originCode.classes()).not.toContain('hidden')
    expect(originCode.text()).toBe('https://gateway.example.test')

    // Click Mobile tab
    await wrapper.get('[data-testid="agent-device-mobile"]').trigger('click')
    await flushPromises()

    expect(router.currentRoute.value.query.device).toBe('mobile')
    expect(wrapper.get('[data-testid="agent-device-mobile"]').attributes('aria-selected')).toBe('true')

    // Zero CC Switch controls in Mobile Overview
    expect(wrapper.find('[data-testid="site-ccswitch-workflow"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="ccswitch-interactive-demo"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="agent-overview-download-ccs"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="docs-apikey-import-ccs-btn"]').exists()).toBe(false)

    // Mobile overview sections render: 3 steps, 4 mobile cards, 4x3 matrix, mobile FAQ
    expect(wrapper.findAll('[data-testid="mobile-workflow-steps"] > li')).toHaveLength(3)
    expect(wrapper.findAll('[data-testid="mobile-agent-card-grid"] > a')).toHaveLength(4)
    expect(wrapper.find('[data-testid="mobile-protocol-matrix"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="mobile-faq-section"]').exists()).toBe(true)

    // TOC updated to mobile anchors
    const latestToc = wrapper.emitted('toc-change')!.at(-1)![0]
    expect(latestToc).toEqual(
      expect.arrayContaining([
        expect.objectContaining({ id: 'mobile-quickstart' }),
        expect.objectContaining({ id: 'mobile-apps' }),
        expect.objectContaining({ id: 'mobile-protocols' }),
        expect.objectContaining({ id: 'mobile-faq' }),
      ]),
    )

    // Guest login CTA preserves device=mobile in redirect
    const heroLoginHref = wrapper.get('[data-testid="agent-overview-keys-cta"]').attributes('href')!
    expect(router.resolve(heroLoginHref).path).toBe('/login')
    expect(router.resolve(heroLoginHref).query.redirect).toBe('/docs?page=agent-setup&device=mobile')

    const keyBarLoginHref = wrapper.get('[data-testid="docs-apikey-login-cta"]').attributes('href')!
    expect(router.resolve(keyBarLoginHref).query.redirect).toBe('/docs?page=agent-setup&device=mobile')

    wrapper.unmount()
  })

  it('copies raw unmasked key from DocsApiKeyBar in mobile mode and forwards hideCcsImport=true to ApiKeySecretDialog & RevealApiKeyDialog', async () => {
    mocks.listKeys.mockResolvedValue({
      items: [
        {
          id: 701,
          user_id: 1,
          key_prefix: 'sk-demo-',
          key_masked: 'sk-demo-****-0701',
          name: 'Mobile Sealed Key',
          group_id: 1,
          has_sealed_secret: true,
          group: { id: 1, name: 'Smart', platform: 'anthropic' },
          status: 'active',
          ip_whitelist: [],
          ip_blacklist: [],
          quota: 0,
          quota_used: 0,
          expires_at: null,
          created_at: '2026-11-27T00:00:00Z',
          updated_at: '2026-11-27T00:00:00Z',
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })

    const { wrapper } = await mountGuide({
      isAuthenticated: true,
      initialUrl: '/docs?page=agent-setup&device=mobile',
    })

    // No CCS button in DocsApiKeyBar
    expect(wrapper.find('[data-testid="docs-apikey-import-ccs-btn"]').exists()).toBe(false)

    // Both RevealApiKeyDialog and ApiKeySecretDialog receive hideCcsImport = true
    expect(wrapper.getComponent(RevealApiKeyDialog).props('hideCcsImport')).toBe(true)
    expect(wrapper.getComponent(ApiKeySecretDialog).props('hideCcsImport')).toBe(true)

    // Create a key in-page -> ApiKeySecretDialog hides Import to CCS button
    await wrapper.get('[data-testid="docs-apikey-create-btn"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="create-key-submit-btn"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-test="api-key-secret-dialog"]').exists()).toBe(true)
    expect(wrapper.find('[data-test="api-key-secret-import-ccs"]').exists()).toBe(false)

    // Active key preview strip has prominent Copy Key button and copies unmasked key even when masked
    expect(wrapper.find('[data-testid="docs-apikey-copy-btn"]').exists()).toBe(true)
    await wrapper.get('[data-testid="docs-apikey-toggle-mask"]').trigger('click')
    expect(wrapper.get('[data-testid="docs-apikey-display"]').text()).toContain('••••••••')

    mocks.copy.mockClear()
    await wrapper.get('[data-testid="docs-apikey-copy-btn"]').trigger('click')
    await flushPromises()
    expect(mocks.copy).toHaveBeenCalledWith('test-key-must-not-leak-000077', 'Copied')

    wrapper.unmount()
  })

  it('renders mobile client detail pages with protocol switching, bare-origin vs /v1beta Gemini URLs, isolated other-agents, and protocol-aware connectivity test', async () => {
    const fetchMock = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        status: 200,
        json: async () => ({ data: [{ id: 'claude-sonnet-4-6' }, { id: 'gpt-5.6-sol' }] }),
      })
      .mockResolvedValueOnce({
        ok: true,
        status: 200,
        json: async () => ({ data: [{ id: 'claude-sonnet-4-6' }] }),
      })
      .mockResolvedValueOnce({
        ok: true,
        status: 200,
        json: async () => ({ models: [{ name: 'models/gemini-2.5-pro' }, { name: 'models/gemini-2.5-flash' }] }),
      })
    vi.stubGlobal('fetch', fetchMock)

    const { wrapper, router } = await mountGuide({
      selectedAgentId: 'chatbox',
      initialUrl: '/docs?page=agent-setup&device=mobile&agent=chatbox',
    })

    // Detail header, downloads, no OS selector, no CCS controls
    expect(wrapper.get('[data-testid="agent-detail-header"]').text()).toContain('Chatbox + Example Gateway')
    expect(wrapper.find('[data-testid="mobile-download-links"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="agent-os-powershell"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="setup-mode-ccswitch"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="docs-apikey-import-ccs-btn"]').exists()).toBe(false)

    // Back link preserves device=mobile; other-agents shows only the other 3 mobile apps
    const backHref = wrapper.get('[data-testid="agent-back-all"]').attributes('href')!
    expect(router.resolve(backHref).query).toEqual({ page: 'agent-setup', device: 'mobile' })
    const otherLinks = wrapper.findAll('[data-testid="mobile-other-agents-grid"] > a')
    expect(otherLinks).toHaveLength(3)
    expect(wrapper.get('[data-testid="mobile-other-agents-grid"]').text()).not.toContain('Claude Code')

    // Default OpenAI protocol -> /v1
    expect(wrapper.get('[data-testid="mobile-protocol-baseurl"]').text()).toBe('https://gateway.example.test/v1')
    expect(wrapper.get('[data-testid="mobile-protocol-baseurl"]').classes()).toContain('break-all')

    // Fill key and test OpenAI connectivity -> hits /v1/models with Bearer
    const demoKey = 'demo-mobile-key-123456'
    await wrapper.get('[data-testid="docs-apikey-paste-input"]').setValue(demoKey)
    await wrapper.get('[data-testid="docs-apikey-apply-btn"]').trigger('click')
    await flushPromises()

    await wrapper.get('[data-testid="agent-browser-verify-btn"]').trigger('click')
    await flushPromises()
    expect(fetchMock).toHaveBeenLastCalledWith(
      'https://gateway.example.test/v1/models',
      expect.objectContaining({ headers: { Authorization: `Bearer ${demoKey}` } }),
    )

    // Switch Chatbox to Gemini -> bare origin ONLY + pitfall warning + hits /v1beta/models with x-goog-api-key
    await wrapper.get('[data-testid="mobile-protocol-gemini"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="mobile-protocol-baseurl"]').text()).toBe('https://gateway.example.test')
    expect(wrapper.find('[data-testid="mobile-protocol-pitfall"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="mobile-verify-endpoint"]').text()).toContain('/v1beta/models')

    await wrapper.get('[data-testid="agent-browser-verify-btn"]').trigger('click')
    await flushPromises()
    expect(fetchMock).toHaveBeenLastCalledWith(
      'https://gateway.example.test/v1beta/models',
      expect.objectContaining({ headers: { 'x-goog-api-key': demoKey } }),
    )
    expect(wrapper.get('[data-testid="agent-browser-verify-result"]').text()).toContain('2')

    // Check Kelivo, RikkaHub, and Cherry Studio Mobile Gemini protocol -> /v1beta
    for (const appId of ['kelivo', 'rikkahub', 'cherry-studio-mobile']) {
      await wrapper.setProps({ selectedAgentId: appId })
      await flushPromises()
      await wrapper.get('[data-testid="mobile-protocol-gemini"]').trigger('click')
      await flushPromises()
      expect(wrapper.get('[data-testid="mobile-protocol-baseurl"]').text(), `${appId} gemini baseUrl`).toBe(
        'https://gateway.example.test/v1beta',
      )
    }

    wrapper.unmount()
  })

  it('respects device mode priority: explicit ?device= > desktop hash (#site-ccswitch-workflow) > mobile UA auto-detection', async () => {
    const uaSpy = vi
      .spyOn(window.navigator, 'userAgent', 'get')
      .mockReturnValue('Mozilla/5.0 (Linux; Android 15; Pixel 9) AppleWebKit/537.36 Mobile Safari/537.36')

    try {
      // Priority 4: Mobile UA with no query/hash -> defaults to mobile
      const autoMobile = await mountGuide({ initialUrl: '/docs?page=agent-setup' })
      expect(autoMobile.wrapper.get('[data-testid="agent-device-mobile"]').attributes('aria-selected')).toBe('true')
      expect(autoMobile.wrapper.find('[data-testid="mobile-quickstart-section"]').exists()).toBe(true)
      autoMobile.wrapper.unmount()

      // Priority 2: Desktop anchor hash (#site-ccswitch-workflow) overrides mobile UA
      // and preserves device=desktop on agent cards & login redirects so navigation never snaps back to mobile.
      const hashDesktop = await mountGuide({
        initialUrl: '/docs?page=agent-setup#site-ccswitch-workflow',
        routeHash: '#site-ccswitch-workflow',
      })
      expect(hashDesktop.wrapper.get('[data-testid="agent-device-desktop"]').attributes('aria-selected')).toBe('true')
      expect(hashDesktop.wrapper.find('[data-testid="site-ccswitch-workflow"]').exists()).toBe(true)
      expect(
        hashDesktop.router.resolve(hashDesktop.wrapper.get('[data-testid="agent-card-claude-code"]').attributes('href')!).query,
      ).toEqual({
        page: 'agent-setup',
        device: 'desktop',
        agent: 'claude-code',
      })
      expect(
        hashDesktop.router.resolve(hashDesktop.wrapper.get('[data-testid="agent-overview-keys-cta"]').attributes('href')!).query.redirect,
      ).toBe('/docs?page=agent-setup&device=desktop')
      hashDesktop.wrapper.unmount()

      // Priority 3: Direct desktop ?agent=claude-code on mobile UA (e.g. from HomeView card)
      // keeps device=desktop on "All agents" back link & login redirect.
      const directDesktopAgent = await mountGuide({
        initialUrl: '/docs?page=agent-setup&agent=claude-code',
        selectedAgentId: 'claude-code',
      })
      expect(
        directDesktopAgent.router.resolve(directDesktopAgent.wrapper.get('[data-testid="agent-back-all"]').attributes('href')!).query,
      ).toEqual({
        page: 'agent-setup',
        device: 'desktop',
      })
      expect(
        directDesktopAgent.router.resolve(directDesktopAgent.wrapper.get('[data-testid="agent-detail-keys-cta"]').attributes('href')!).query.redirect,
      ).toBe('/docs?page=agent-setup&device=desktop&agent=claude-code')
      directDesktopAgent.wrapper.unmount()

      // Priority 1: Explicit ?device=desktop overrides mobile UA and stays sticky on links
      const explicitDesktop = await mountGuide({
        initialUrl: '/docs?page=agent-setup&device=desktop',
        selectedDevice: 'desktop',
      })
      expect(explicitDesktop.wrapper.get('[data-testid="agent-device-desktop"]').attributes('aria-selected')).toBe('true')
      const claudeCardHref = explicitDesktop.wrapper.get('[data-testid="agent-card-claude-code"]').attributes('href')!
      expect(explicitDesktop.router.resolve(claudeCardHref).query).toEqual({
        page: 'agent-setup',
        device: 'desktop',
        agent: 'claude-code',
      })
      explicitDesktop.wrapper.unmount()
    } finally {
      uaSpy.mockRestore()
    }
  })

  it('opens Magpie panel on agents without CC Switch support (e.g. cursor) and clears fallback links when the key changes', async () => {
    vi.useFakeTimers()
    try {
      const { wrapper } = await mountGuide({
        selectedAgentId: 'cursor',
        isAuthenticated: false,
      })

      expect(wrapper.find('[data-testid="setup-mode-ccswitch"]').exists()).toBe(false)
      expect(wrapper.find('[data-testid="agent-manual-panel"]').exists()).toBe(true)

      await wrapper.get('[data-testid="setup-mode-magpie"]').trigger('click')
      await flushPromises()
      expect(wrapper.find('[data-testid="agent-magpie-panel"]').exists()).toBe(true)
      expect(wrapper.find('[data-testid="agent-manual-panel"]').exists()).toBe(false)

      // Fill key A, trigger Magpie import, wait for fallback to display, then change key -> fallback must clear
      await wrapper.get('[data-testid="docs-apikey-paste-input"]').setValue('test-key-alpha-123456')
      await wrapper.get('[data-testid="docs-apikey-apply-btn"]').trigger('click')
      await flushPromises()

      const importLink = wrapper.get('[data-testid="agent-direct-magpie-import"]')
      expect(importLink.attributes('href')).toContain('key=test-key-alpha-123456')
      document.addEventListener('click', (e) => e.preventDefault(), { once: true })
      await importLink.trigger('click')
      vi.advanceTimersByTime(1400)
      await flushPromises()

      expect(wrapper.find('[data-testid="docs-magpie-fallback"]').exists()).toBe(true)
      expect(wrapper.get('[data-testid="docs-magpie-fallback"] a[href^="https://usemagpie.ai/import#"]').attributes('href')).toContain('test-key-alpha-123456')

      // Clearing or replacing the key must immediately dismiss the old fallback strip
      await wrapper.get('[data-testid="docs-apikey-clear"]').trigger('click')
      await flushPromises()
      expect(wrapper.find('[data-testid="docs-magpie-fallback"]').exists()).toBe(false)

      // Apply key B, launch Magpie, then clear before the timer fires -> pending fallback must be cancelled
      await wrapper.get('[data-testid="docs-apikey-paste-input"]').setValue('test-key-beta-999999')
      await wrapper.get('[data-testid="docs-apikey-apply-btn"]').trigger('click')
      await flushPromises()
      document.addEventListener('click', (e) => e.preventDefault(), { once: true })
      await wrapper.get('[data-testid="agent-direct-magpie-import"]').trigger('click')
      await wrapper.get('[data-testid="docs-apikey-clear"]').trigger('click')
      vi.advanceTimersByTime(1400)
      await flushPromises()
      expect(wrapper.find('[data-testid="docs-magpie-fallback"]').exists()).toBe(false)

      wrapper.unmount()
    } finally {
      vi.useRealTimers()
    }
  })

  it('keeps mobile effectiveMobileModel synced to the verified key model list and updates desktop launchCommand on CC Switch import', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue({
        ok: true,
        status: 200,
        json: async () => ({ data: [{ id: 'gemini-2.5-pro' }, { id: 'gemini-2.0-flash' }] }),
      }),
    )

    const { wrapper } = await mountGuide({
      selectedAgentId: 'chatbox',
      initialUrl: '/docs?page=agent-setup&device=mobile&agent=chatbox',
    })

    await wrapper.get('[data-testid="mobile-protocol-gemini"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="docs-apikey-paste-input"]').setValue('demo-mobile-verified-key-01')
    await wrapper.get('[data-testid="docs-apikey-apply-btn"]').trigger('click')
    await flushPromises()

    const modelInput = wrapper.get('[data-testid="agent-model-input"]')
    expect((modelInput.element as HTMLInputElement).value).toBe('gemini-2.5-pro')
    expect(wrapper.get('[data-testid="mobile-protocol-param-card"]').text()).toContain('gemini-2.5-pro')

    // Clearing the manual input while the key is still verified keeps the verified default (not unverified static/Plaza default)
    await modelInput.setValue('')
    await flushPromises()
    expect(wrapper.get('[data-testid="mobile-protocol-param-card"]').text()).toContain('gemini-2.5-pro')

    // Switch to desktop Gemini CLI and verify CC Switch import updates launchCommand to the imported model
    await wrapper.setProps({ selectedAgentId: 'gemini-cli' })
    await flushPromises()
    await wrapper.get('[data-testid="setup-mode-ccswitch"]').trigger('click')
    await flushPromises()
    wrapper.findComponent({ name: 'DocsApiKeyBar' }).vm.$emit('ccs-imported', {
      app: 'gemini',
      model: 'gemini-2.0-flash',
      deeplink: 'ccswitch://v1/import?app=gemini',
    })
    await flushPromises()
    expect(wrapper.get('[data-testid="agent-ccswitch-panel"]').text()).toContain('gemini -m gemini-2.0-flash')

    wrapper.unmount()
  })

  it('clears stale mobile auto-filled model when key changes and discards late connectivity results after protocol switch', async () => {
    let resolveLateCheck!: (val: unknown) => void
    const fetchMock = vi.fn().mockImplementation((url: string) => {
      if (url.endsWith('/v1beta/models')) {
        return new Promise((resolve) => {
          resolveLateCheck = resolve
        })
      }
      return Promise.resolve({
        ok: true,
        status: 200,
        json: async () => ({ data: [{ id: 'claude-only-key-a' }] }),
      })
    })
    vi.stubGlobal('fetch', fetchMock)

    const { wrapper } = await mountGuide({
      selectedAgentId: 'chatbox',
      initialUrl: '/docs?page=agent-setup&device=mobile&agent=chatbox',
    })

    // Key A returns only Claude models -> OpenAI tab auto-fills it, Gemini tab must NOT recommend Claude from /v1/models
    await wrapper.get('[data-testid="docs-apikey-paste-input"]').setValue('demo-key-alpha-01')
    await wrapper.get('[data-testid="docs-apikey-apply-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="mobile-protocol-param-card"]').text()).toContain('claude-only-key-a')

    await wrapper.get('[data-testid="mobile-protocol-gemini"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="mobile-protocol-param-card"]').text()).not.toContain('claude-only-key-a')

    // Start Gemini connectivity check, then switch to Claude and enter a custom Claude model before it resolves
    await wrapper.get('[data-testid="agent-browser-verify-btn"]').trigger('click')
    await wrapper.get('[data-testid="mobile-protocol-claude"]').trigger('click')
    await wrapper.get('[data-testid="agent-model-input"]').setValue('claude-opus-5-5')
    await flushPromises()

    resolveLateCheck({
      ok: true,
      status: 200,
      json: async () => ({ models: [{ name: 'models/gemini-late-stale' }] }),
    })
    await flushPromises()

    // Late Gemini response must be discarded and never overwrite the active Claude model
    expect((wrapper.get('[data-testid="agent-model-input"]').element as HTMLInputElement).value).toBe('claude-opus-5-5')
    expect(wrapper.get('[data-testid="mobile-protocol-param-card"]').text()).not.toContain('gemini-late-stale')

    wrapper.unmount()
  })

  it('ranks live models newest-first when a GPT key is pasted on the Claude Code guide', async () => {
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      json: async () => ({
        data: [
          { id: 'gpt-5.6-sol' },
          { id: 'gpt-6-astra' },
          { id: 'gpt-6-sol' },
          { id: 'gpt-6.1-sol' },
          { id: 'gpt-6.2-astra' },
          { id: 'gpt-6.2-sol' },
          { id: 'gpt-6.3-astra' },
        ],
      }),
    })
    vi.stubGlobal('fetch', fetchMock)

    const { wrapper } = await mountGuide({
      selectedAgentId: 'claude-code',
      initialUrl: '/docs?page=agent-setup&agent=claude-code',
    })

    await wrapper.get('[data-testid="docs-apikey-paste-input"]').setValue('demo-gpt-key-01')
    await wrapper.get('[data-testid="docs-apikey-apply-btn"]').trigger('click')
    await flushPromises()

    const modelInput = wrapper.get('[data-testid="agent-model-input"]').element as HTMLInputElement
    expect(modelInput.value).toBe('gpt-6.3-astra')

    const pillTexts = wrapper
      .findAll('button')
      .map((btn) => btn.text().trim())
      .filter((txt) => /^gpt-/.test(txt))
    expect(pillTexts).toEqual(['gpt-6.3-astra', 'gpt-6.2-astra', 'gpt-6.2-sol', 'gpt-6.1-sol'])

    wrapper.unmount()
  })
})
