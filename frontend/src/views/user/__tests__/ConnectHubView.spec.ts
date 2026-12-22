import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { reactive, ref } from 'vue'
import ConnectHubView from '../ConnectHubView.vue'
import { useEphemeralKeyStore } from '@/stores/ephemeralKeys'
import { useAppStore, useAuthStore } from '@/stores'

const { appState, authState, keysListMock, keysGetByIdMock } = vi.hoisted(() => ({
  appState: {
    siteName: 'Test Gateway',
    siteLogo: '/logo.svg',
    apiBaseUrl: 'https://relay.example.test',
    subsiteId: 0,
    get isSubsite() {
      return this.subsiteId > 0
    },
    subsiteDomain: '',
    cachedPublicSettings: {
      site_name: 'Test Gateway',
      payment_enabled: true,
      crypto_enabled: true,
    } as Record<string, unknown>,
    showSuccess: vi.fn(),
    showError: vi.fn(),
  },
  authState: {
    user: { id: 42, email: 'user@example.test', balance: 0 } as Record<string, unknown> | null,
    isAdmin: false,
    isSimpleMode: false,
    isSubsiteUser: false,
  },
  keysListMock: vi.fn(),
  keysGetByIdMock: vi.fn(),
}))

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) =>
        params ? `${key}:${JSON.stringify(params)}` : key,
      locale: ref('zh'),
    }),
  }
})

let appStoreSingleton: typeof appState | null = null
let authStoreSingleton: typeof authState | null = null

vi.mock('@/stores', () => ({
  useAppStore: () => (appStoreSingleton ??= reactive(appState)),
  useAuthStore: () => (authStoreSingleton ??= reactive(authState)),
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => (appStoreSingleton ??= reactive(appState)),
}))

vi.mock('@/api', () => ({
  keysAPI: {
    list: (...args: unknown[]) => keysListMock(...args),
    getById: (...args: unknown[]) => keysGetByIdMock(...args),
  },
}))

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({
    copyToClipboard: vi.fn().mockResolvedValue(true),
  }),
}))

enableAutoUnmount(afterEach)

async function mountAt(path: string) {
  const pinia = createPinia()
  setActivePinia(pinia)
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/connect/magpie', name: 'ConnectMagpie', component: ConnectHubView },
      { path: '/connect/cc-switch', name: 'ConnectCcSwitch', component: ConnectHubView },
      { path: '/connect/:agent', name: 'ConnectAgent', component: ConnectHubView },
      { path: '/:pathMatch(.*)*', component: { template: '<div />' } },
    ],
  })
  await router.push(path)
  await router.isReady()

  const wrapper = mount(ConnectHubView, {
    global: {
      plugins: [pinia, router],
      stubs: {
        AppLayout: { template: '<div><slot /></div>' },
        CreateApiKeyModal: {
          props: ['show'],
          emits: ['created', 'close'],
          template: '<div data-testid="create-modal" :data-show="show" />',
        },
        RevealApiKeyDialog: {
          props: ['show', 'apiKey', 'hideCcsImport'],
          emits: ['revealed', 'import-ccs', 'use', 'close'],
          template:
            '<div data-testid="reveal-modal" :data-show="show" :data-key-id="apiKey?.id ?? \'\'" :data-hide-ccs="String(Boolean(hideCcsImport))" />',
        },
        ApiKeySecretDialog: {
          props: ['show', 'apiKey', 'hideCcsImport'],
          emits: ['close', 'use', 'import-ccs', 'sealed'],
          template:
            '<div data-testid="secret-modal" :data-show="show" :data-hide-ccs="String(Boolean(hideCcsImport))" />',
        },
        CcsImportModal: {
          props: ['show'],
          emits: ['close'],
          template: '<div data-testid="ccs-modal" :data-show="show" />',
        },
      },
    },
  })
  await flushPromises()
  return { wrapper, router }
}

beforeEach(() => {
  appStoreSingleton = null
  authStoreSingleton = null
  appState.subsiteId = 0
  appState.subsiteDomain = ''
  appState.apiBaseUrl = 'https://relay.example.test'
  appState.siteName = 'Test Gateway'
  appState.cachedPublicSettings = {
    site_name: 'Test Gateway',
    payment_enabled: true,
    crypto_enabled: true,
  }
  authState.user = { id: 42, email: 'user@example.test', balance: 0 }
  authState.isSimpleMode = false
  keysListMock.mockReset()
  keysListMock.mockResolvedValue({ items: [] })
  keysGetByIdMock.mockReset()
  keysGetByIdMock.mockRejectedValue(new Error('not found'))
})

describe('ConnectHubView', () => {
  it('renders /connect/magpie with low-balance banner, native magpie:// deeplink and calm fallback after timeout', async () => {
    vi.useFakeTimers()
    try {
      const pinia = createPinia()
      setActivePinia(pinia)
      const ephemeral = useEphemeralKeyStore()
      ephemeral.remember(10, 'test-key-must-not-leak')
      keysListMock.mockResolvedValue({
        items: [{ id: 10, name: 'magpie', key_masked: 'sk-***1234', has_sealed_secret: true }],
      })

      const router = createRouter({
        history: createMemoryHistory(),
        routes: [
          { path: '/connect/magpie', name: 'ConnectMagpie', component: ConnectHubView },
          { path: '/:pathMatch(.*)*', component: { template: '<div />' } },
        ],
      })
      await router.push('/connect/magpie')
      await router.isReady()

      const wrapper = mount(ConnectHubView, {
        global: {
          plugins: [pinia, router],
          stubs: {
            AppLayout: { template: '<div><slot /></div>' },
            CreateApiKeyModal: { template: '<div />' },
            RevealApiKeyDialog: { template: '<div />' },
            ApiKeySecretDialog: { template: '<div />' },
            CcsImportModal: { template: '<div />' },
          },
        },
      })
      await flushPromises()

      expect(wrapper.find('[data-testid="connect-low-balance-banner"]').exists()).toBe(true)
      const importLink = wrapper.get('[data-testid="connect-magpie-import-link"]')
      const href = importLink.attributes('href') ?? ''
      expect(href.startsWith('magpie://import?')).toBe(true)
      const qs = new URLSearchParams(href.slice('magpie://import?'.length))
      expect(qs.get('name')).toBe('Test Gateway')
      expect(qs.get('chat')).toBe('https://relay.example.test/v1')
      expect(qs.get('responses')).toBe('https://relay.example.test/v1')
      expect(qs.get('anthropic')).toBe('https://relay.example.test')
      expect(qs.get('gemini')).toBe('https://relay.example.test/v1beta')
      expect(qs.get('key')).toBe('test-key-must-not-leak')

      // Click does not preventDefault and shows calm fallback after 1.3s when page stays focused
      await importLink.trigger('click')
      expect(wrapper.find('[data-testid="connect-magpie-fallback"]').exists()).toBe(false)
      vi.advanceTimersByTime(1350)
      await flushPromises()
      expect(wrapper.find('[data-testid="connect-magpie-fallback"]').exists()).toBe(true)
      expect(wrapper.get('[data-testid="connect-magpie-web-fallback"]').attributes('href')).toMatch(
        /^https:\/\/usemagpie\.ai\/import#/,
      )
    } finally {
      vi.useRealTimers()
    }
  })

  it('renders /connect/cc-switch with agent cards linking into agent setup', async () => {
    const { wrapper } = await mountAt('/connect/cc-switch')
    expect(wrapper.find('[data-testid="connect-agent-grid"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="connect-agent-card-claude-code"]').attributes('href')).toBe(
      '/connect/claude-code?tool=cc-switch',
    )
    expect(wrapper.get('[data-testid="connect-agent-card-codex"]').attributes('href')).toBe(
      '/connect/codex?tool=cc-switch',
    )
  })

  it('renders /connect/claude-code with 3-step guide, variant switcher, tool switcher and inline create-key button', async () => {
    const { wrapper } = await mountAt('/connect/claude-code')
    expect(wrapper.findAll('[data-testid="connect-agent-steps"] > li')).toHaveLength(3)
    expect(wrapper.find('[data-testid="connect-variant-claude-desktop"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="connect-manual-code"]').text()).toContain('https://relay.example.test')
    expect(wrapper.find('[data-testid="connect-manual-create-key"]').exists()).toBe(true)

    await wrapper.get('[data-testid="connect-tool-magpie"]').trigger('click')
    expect(wrapper.find('[data-testid="connect-agent-magpie-create"]').exists()).toBe(true)

    await wrapper.get('[data-testid="connect-variant-claude-desktop"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="connect-manual-code"]').text()).toContain('Provider: Test Gateway')
  })

  it('uses active subsite domain and strips main brand on subsites', async () => {
    appState.subsiteId = 99
    appState.subsiteDomain = 'partner.example.test'
    appState.siteName = 'Sub2API'
    appState.cachedPublicSettings = { site_name: '', payment_enabled: true }

    const { wrapper } = await mountAt('/connect/magpie')
    const noKeyHref = wrapper.get('[data-testid="connect-magpie-import-nokey"]').attributes('href') ?? ''
    const qs = new URLSearchParams(noKeyHref.slice('magpie://import?'.length))
    expect(qs.get('name')).toBe('partner.example.test')
    expect(qs.get('anthropic')).toBe('https://partner.example.test')
    expect(noKeyHref).not.toMatch(/sub2api|kedaya/i)
  })

  it('preserves selected Codex manual file tab when toggling key visibility', async () => {
    const pinia = createPinia()
    setActivePinia(pinia)
    const ephemeral = useEphemeralKeyStore()
    ephemeral.remember(10, 'test-key-must-not-leak')
    keysListMock.mockResolvedValue({
      items: [{ id: 10, name: 'codex-key', key_masked: 'sk-***1234', has_sealed_secret: true, status: 'active' }],
    })

    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/connect/:agent', name: 'ConnectAgent', component: ConnectHubView },
        { path: '/:pathMatch(.*)*', component: { template: '<div />' } },
      ],
    })
    await router.push('/connect/codex')
    await router.isReady()

    const wrapper = mount(ConnectHubView, {
      global: {
        plugins: [pinia, router],
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          CreateApiKeyModal: { template: '<div />' },
          RevealApiKeyDialog: { template: '<div />' },
          ApiKeySecretDialog: { template: '<div />' },
          CcsImportModal: { template: '<div />' },
        },
      },
    })
    await flushPromises()

    const authTab = wrapper.findAll('button[role="tab"]').find((b) => b.text().includes('auth.json'))
    expect(authTab).toBeDefined()
    await authTab!.trigger('click')
    expect(wrapper.get('[data-testid="connect-manual-code"]').text()).toContain('OPENAI_API_KEY')

    const toggleMaskBtn = wrapper
      .findAll('button')
      .find((b) => b.text().includes('connectHub.agent.showPlainKey'))
    expect(toggleMaskBtn).toBeDefined()
    await toggleMaskBtn!.trigger('click')
    await flushPromises()

    // Must stay on auth.json instead of resetting back to config.toml
    const codeText = wrapper.get('[data-testid="connect-manual-code"]').text()
    expect(codeText).toContain('OPENAI_API_KEY')
    expect(codeText).toContain('test-key-must-not-leak')
  })

  it('keeps selected key consistent when remembered key is outside page 1', async () => {
    const pinia = createPinia()
    setActivePinia(pinia)
    const ephemeral = useEphemeralKeyStore()
    ephemeral.remember(21, 'test-key-21-must-not-leak')
    keysListMock.mockResolvedValue({
      items: [{ id: 10, name: 'page1-key', key_masked: 'sk-***0010', has_sealed_secret: true, status: 'active' }],
    })
    // Simulate getById failing: must NOT export key 21's secret while key 10 is selected
    keysGetByIdMock.mockRejectedValue(new Error('not found'))

    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/connect/magpie', name: 'ConnectMagpie', component: ConnectHubView },
        { path: '/:pathMatch(.*)*', component: { template: '<div />' } },
      ],
    })
    await router.push('/connect/magpie')
    await router.isReady()

    const wrapper = mount(ConnectHubView, {
      global: {
        plugins: [pinia, router],
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          CreateApiKeyModal: { template: '<div />' },
          RevealApiKeyDialog: { template: '<div />' },
          ApiKeySecretDialog: { template: '<div />' },
          CcsImportModal: { template: '<div />' },
        },
      },
    })
    await flushPromises()

    expect(wrapper.find('[data-testid="connect-magpie-import-link"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="connect-magpie-import-nokey"]').exists()).toBe(true)
  })

  it('includes selectable models in pi and opencode manual configs', async () => {
    const piRes = await mountAt('/connect/pi')
    expect(piRes.wrapper.get('[data-testid="connect-manual-code"]').text()).toContain('"models"')
    expect(piRes.wrapper.get('[data-testid="connect-manual-code"]').text()).toContain('YOUR_MODEL_ID')

    const ocRes = await mountAt('/connect/opencode')
    expect(ocRes.wrapper.get('[data-testid="connect-manual-code"]').text()).toContain('"models"')
    expect(ocRes.wrapper.get('[data-testid="connect-manual-code"]').text()).toContain('YOUR_MODEL_ID')
  })

  it('SEC-3: clears fallbackNotice and pending timer on key switch, sanitizes siteLogo and normalizes endpointOrigin', async () => {
    vi.useFakeTimers()
    try {
      appState.cachedPublicSettings = {
        site_name: 'Test Gateway',
        site_logo: 'javascript:alert(1)',
        api_base_url: 'https://user:secret@relay.example.test/v1?leak=1#frag',
        payment_enabled: true,
        crypto_enabled: true,
      }
      appState.apiBaseUrl = 'https://user:secret@relay.example.test/v1?leak=1#frag'

      const pinia = createPinia()
      setActivePinia(pinia)
      const ephemeral = useEphemeralKeyStore()
      ephemeral.remember(10, 'test-key-10-must-not-leak')
      keysListMock.mockResolvedValue({
        items: [
          { id: 10, name: 'key-10', key_masked: 'sk-***0010', has_sealed_secret: true, status: 'active' },
          { id: 11, name: 'key-11', key_masked: 'sk-***0011', has_sealed_secret: true, status: 'active' },
        ],
      })

      const router = createRouter({
        history: createMemoryHistory(),
        routes: [
          { path: '/connect/magpie', name: 'ConnectMagpie', component: ConnectHubView },
          { path: '/:pathMatch(.*)*', component: { template: '<div />' } },
        ],
      })
      await router.push('/connect/magpie')
      await router.isReady()

      const wrapper = mount(ConnectHubView, {
        global: {
          plugins: [pinia, router],
          stubs: {
            AppLayout: { template: '<div><slot /></div>' },
            CreateApiKeyModal: { template: '<div />' },
            RevealApiKeyDialog: { template: '<div />' },
            ApiKeySecretDialog: { template: '<div />' },
            CcsImportModal: { template: '<div />' },
          },
        },
      })
      await flushPromises()

      const importLink = wrapper.get('[data-testid="connect-magpie-import-link"]')
      const href = importLink.attributes('href') ?? ''
      const qs = new URLSearchParams(href.slice('magpie://import?'.length))
      expect(qs.get('anthropic')).toBe('https://relay.example.test')
      expect(qs.get('icon')).toBe('https://relay.example.test/logo.svg')
      expect(href).not.toContain('user:secret')
      expect(href).not.toContain('javascript:')

      // Trigger fallback timer, then switch key BEFORE 1.3s elapses -> timer must be cancelled
      await importLink.trigger('click')
      const selectComp = wrapper.findComponent({ name: 'Select' })
      selectComp.vm.$emit('change', 11, { value: 11, label: 'key-11' })
      await flushPromises()
      vi.advanceTimersByTime(1400)
      await flushPromises()
      expect(wrapper.find('[data-testid="connect-magpie-fallback"]').exists()).toBe(false)

      // Malformed/injection api_base_url falls back safely instead of interpolating quotes/spaces/shell metachars
      const reactiveApp = useAppStore()
      reactiveApp.apiBaseUrl = 'https://evil.test" && curl'
      if (reactiveApp.cachedPublicSettings) {
        reactiveApp.cachedPublicSettings.api_base_url = 'https://evil.test" && curl'
      }
      await flushPromises()
      const noKeyHref = wrapper.get('[data-testid="connect-magpie-import-nokey"]').attributes('href') ?? ''
      expect(noKeyHref).not.toContain('evil.test')

      reactiveApp.apiBaseUrl = 'https://evil.test/$(id);whoami'
      if (reactiveApp.cachedPublicSettings) {
        reactiveApp.cachedPublicSettings.api_base_url = 'https://evil.test/$(id);whoami'
      }
      await flushPromises()
      const shellHref = wrapper.get('[data-testid="connect-magpie-import-nokey"]').attributes('href') ?? ''
      expect(shellHref).not.toContain('evil.test')
      expect(shellHref).not.toContain('$(id)')
    } finally {
      vi.useRealTimers()
    }
  })

  it('SEC-5: prevents in-flight getById race from overwriting user-picked key and captures revealTargetKey', async () => {
    const pinia = createPinia()
    setActivePinia(pinia)
    const ephemeral = useEphemeralKeyStore()
    ephemeral.remember(21, 'test-key-21-must-not-leak')
    keysListMock.mockResolvedValue({
      items: [{ id: 10, name: 'key-10', key_masked: 'sk-***0010', has_sealed_secret: true, status: 'active' }],
    })

    let resolveGetById!: (val: unknown) => void
    keysGetByIdMock.mockImplementation(
      () =>
        new Promise((resolve) => {
          resolveGetById = resolve
        }),
    )

    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/connect/magpie', name: 'ConnectMagpie', component: ConnectHubView },
        { path: '/:pathMatch(.*)*', component: { template: '<div />' } },
      ],
    })
    await router.push('/connect/magpie')
    await router.isReady()

    const wrapper = mount(ConnectHubView, {
      global: {
        plugins: [pinia, router],
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          CreateApiKeyModal: { template: '<div data-testid="create-modal" />' },
          RevealApiKeyDialog: {
            props: ['show', 'apiKey', 'hideCcsImport'],
            emits: ['revealed', 'close'],
            template: '<div data-testid="reveal-modal" :data-show="show" :data-key-id="apiKey?.id ?? \'\'" />',
          },
          ApiKeySecretDialog: { template: '<div data-testid="secret-modal" />' },
          CcsImportModal: { template: '<div data-testid="ccs-modal" />' },
        },
      },
    })
    await flushPromises()

    // While getById(21) is still in flight, user explicitly selects key 10 (locked)
    const selectComp = wrapper.findComponent({ name: 'Select' })
    selectComp.vm.$emit('change', 10, { value: 10, label: 'key-10' })
    await flushPromises()

    // Now resolve stale getById(21) -> must NOT overwrite key 10 selection or expose key 21 secret
    resolveGetById({ id: 21, name: 'key-21', key_masked: 'sk-***0021', status: 'active' })
    await flushPromises()
    expect(wrapper.find('[data-testid="connect-magpie-import-link"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="connect-magpie-import-nokey"]').exists()).toBe(true)

    // Unlock key 10 -> revealTargetKey captures key 10
    await wrapper.get('[data-testid="connect-unlock-key-btn"]').trigger('click')
    await flushPromises()
    const revealModal = wrapper.get('[data-testid="reveal-modal"]')
    expect(revealModal.attributes('data-show')).toBe('true')
    expect(revealModal.attributes('data-key-id')).toBe('10')

    // Emit revealed -> applies key 10 secret
    const revealComp = wrapper.findAllComponents({ name: 'RevealApiKeyDialog' })[0]
      ?? wrapper.findComponent('[data-testid="reveal-modal"]')
    revealComp.vm.$emit('revealed', 'test-revealed-key-10-secret')
    await flushPromises()
    expect(wrapper.find('[data-testid="connect-magpie-import-link"]').exists()).toBe(true)

    // Account switch closes modals, wipes key state, and reloads for new user
    useAuthStore().user = { id: 99, email: 'other@example.test', balance: 5 } as never
    await flushPromises()
    expect(wrapper.get('[data-testid="reveal-modal"]').attributes('data-show')).toBe('false')
    expect(wrapper.find('[data-testid="connect-magpie-import-link"]').exists()).toBe(false)
  })

  it('SEC-5: ignores stale revealed event after closing reveal-modal and switching to another key, and ignores null/empty Select picks', async () => {
    const pinia = createPinia()
    setActivePinia(pinia)
    const ephemeral = useEphemeralKeyStore()
    keysListMock.mockResolvedValue({
      items: [
        { id: 10, name: 'key-10', key_masked: 'sk-***0010', has_sealed_secret: true, status: 'active' },
        { id: 11, name: 'key-11', key_masked: 'sk-***0011', has_sealed_secret: true, status: 'active' },
      ],
    })

    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/connect/magpie', name: 'ConnectMagpie', component: ConnectHubView },
        { path: '/:pathMatch(.*)*', component: { template: '<div />' } },
      ],
    })
    await router.push('/connect/magpie')
    await router.isReady()

    const wrapper = mount(ConnectHubView, {
      global: {
        plugins: [pinia, router],
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          CreateApiKeyModal: { template: '<div data-testid="create-modal" />' },
          RevealApiKeyDialog: {
            props: ['show', 'apiKey', 'hideCcsImport'],
            emits: ['revealed', 'close'],
            template: '<div data-testid="reveal-modal" :data-show="show" :data-key-id="apiKey?.id ?? \'\'" />',
          },
          ApiKeySecretDialog: { template: '<div data-testid="secret-modal" />' },
          CcsImportModal: { template: '<div data-testid="ccs-modal" />' },
        },
      },
    })
    await flushPromises()

    // Open unlock dialog for key 10
    await wrapper.get('[data-testid="connect-unlock-key-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="reveal-modal"]').attributes('data-show')).toBe('true')
    expect(wrapper.get('[data-testid="reveal-modal"]').attributes('data-key-id')).toBe('10')

    // Close dialog, switch to key 11, then emit stale revealed for key 10
    const revealComp =
      wrapper.findAllComponents({ name: 'RevealApiKeyDialog' })[0] ??
      wrapper.findComponent('[data-testid="reveal-modal"]')
    revealComp.vm.$emit('close')
    await flushPromises()

    const selectComp = wrapper.findComponent({ name: 'Select' })
    selectComp.vm.$emit('change', 11, { value: 11, label: 'key-11' })
    await flushPromises()

    revealComp.vm.$emit('revealed', 'test-key-10-must-not-leak')
    await flushPromises()

    expect(ephemeral.recall(11)).toBeUndefined()
    expect(ephemeral.recall(10)).toBeUndefined()
    expect(wrapper.find('[data-testid="connect-magpie-import-link"]').exists()).toBe(false)

    // Null/empty/invalid Select values must be ignored instead of coercing to 0 (key 11 stays selected)
    selectComp.vm.$emit('change', null, null)
    selectComp.vm.$emit('change', '', null)
    await flushPromises()
    await wrapper.get('[data-testid="connect-unlock-key-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="reveal-modal"]').attributes('data-show')).toBe('true')
    expect(wrapper.get('[data-testid="reveal-modal"]').attributes('data-key-id')).toBe('11')
  })

  it('SEC-5: respects autoFillSuppressed for pastedPlaintext when userKeys is empty', async () => {
    const pinia = createPinia()
    setActivePinia(pinia)
    const ephemeral = useEphemeralKeyStore()
    ephemeral.setPastedPlaintext('test-pasted-key-must-not-leak')
    ephemeral.suppressAutoFill(true)
    keysListMock.mockResolvedValue({ items: [] })

    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/connect/magpie', name: 'ConnectMagpie', component: ConnectHubView },
        { path: '/:pathMatch(.*)*', component: { template: '<div />' } },
      ],
    })
    await router.push('/connect/magpie')
    await router.isReady()

    const wrapper = mount(ConnectHubView, {
      global: {
        plugins: [pinia, router],
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          CreateApiKeyModal: { template: '<div />' },
          RevealApiKeyDialog: { template: '<div />' },
          ApiKeySecretDialog: { template: '<div />' },
          CcsImportModal: { template: '<div />' },
        },
      },
    })
    await flushPromises()

    expect(wrapper.find('[data-testid="connect-magpie-import-link"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="connect-magpie-import-nokey"]').exists()).toBe(true)
  })

  it('SEC-11 & R2 UX: enforces hide_ccs_import_button reactively and renders compact key selector in Step 2', async () => {
    appState.cachedPublicSettings = {
      site_name: 'Test Gateway',
      payment_enabled: true,
      hide_ccs_import_button: true,
    }
    keysListMock.mockResolvedValue({
      items: [{ id: 10, name: 'agent-key', key_masked: 'sk-***0010', has_sealed_secret: true, status: 'active' }],
    })

    // Visiting /connect/cc-switch with hide_ccs_import_button=true redirects to /connect/magpie
    const { wrapper, router } = await mountAt('/connect/cc-switch')
    expect(router.currentRoute.value.path).toBe('/connect/magpie')
    expect(wrapper.get('[data-testid="reveal-modal"]').attributes('data-hide-ccs')).toBe('true')
    expect(wrapper.get('[data-testid="secret-modal"]').attributes('data-hide-ccs')).toBe('true')
    wrapper.unmount()

    // Visiting /connect/claude-code?tool=cc-switch hides CC Switch tab, falls back to magpie, and shows Step 2 key bar
    const agentRes = await mountAt('/connect/claude-code?tool=cc-switch')
    expect(agentRes.wrapper.find('[data-testid="connect-tool-cc-switch"]').exists()).toBe(false)
    expect(agentRes.wrapper.find('[data-testid="connect-agent-magpie-create"]').exists()).toBe(true)
    expect(agentRes.wrapper.find('[data-testid="connect-agent-key-bar"]').exists()).toBe(true)
    expect(agentRes.wrapper.find('[data-testid="connect-key-select"]').exists()).toBe(true)
    agentRes.wrapper.unmount()

    // Reactive flip: settings finish loading after mount on /connect/cc-switch -> redirects to /connect/magpie
    appState.cachedPublicSettings = {
      site_name: 'Test Gateway',
      payment_enabled: true,
      hide_ccs_import_button: false,
    }
    const lateRes = await mountAt('/connect/cc-switch')
    expect(lateRes.router.currentRoute.value.path).toBe('/connect/cc-switch')
    useAppStore().cachedPublicSettings = {
      site_name: 'Test Gateway',
      payment_enabled: true,
      hide_ccs_import_button: true,
    } as never
    await flushPromises()
    expect(lateRes.router.currentRoute.value.path).toBe('/connect/magpie')
  })

  it('ignores stale created key payload after modal closes or account switches (CWE-362)', async () => {
    const { wrapper } = await mountAt('/connect/magpie')
    const ephemeral = useEphemeralKeyStore()

    // Open create modal under account 42, then switch to account 99 before modal emits created
    await wrapper.get('[data-testid="connect-magpie-create-key"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="create-modal"]').attributes('data-show')).toBe('true')

    useAuthStore().user = { id: 99, email: 'other@example.test', balance: 10 } as never
    await flushPromises()
    expect(wrapper.get('[data-testid="create-modal"]').attributes('data-show')).toBe('false')

    const createComp =
      wrapper.findAllComponents({ name: 'CreateApiKeyModal' })[0] ??
      wrapper.findComponent('[data-testid="create-modal"]')
    createComp.vm.$emit('created', {
      key: { id: 777, user_id: 42, name: 'stale-acct-42-key', key_masked: 'sk-***0777', status: 'active' },
      secret: 'test-stale-secret-must-not-leak',
      canSeal: true,
      authFactor: 'password',
      verifiedPassword: '',
    })
    await flushPromises()

    expect(ephemeral.recall(777)).toBeUndefined()
    expect(wrapper.get('[data-testid="secret-modal"]').attributes('data-show')).toBe('false')
    expect(wrapper.find('[data-testid="connect-magpie-import-link"]').exists()).toBe(false)
  })

  it('preserves query-ampersand base URLs, validates endpoint on launch fallback, and switches Claude Code on claude-desktop alias', async () => {
    vi.useFakeTimers()
    try {
      appState.apiBaseUrl = 'https://relay.example.test/prefix/v1?a=1&b=2'
      const { wrapper, router } = await mountAt('/connect/claude-desktop?variant=claude-desktop')

      // Configured gateway with & in query string must not fall back to console origin
      expect(wrapper.text()).toContain('https://relay.example.test/prefix')

      // Clicking Claude Code variant on /connect/claude-desktop alias stays on Claude Code
      const claudeCodeBtn = wrapper.get('[data-testid="connect-variant-claude-code"]')
      await claudeCodeBtn.trigger('click')
      await flushPromises()
      expect(claudeCodeBtn.attributes('aria-selected')).toBe('true')
      expect(router.currentRoute.value.path).toBe('/connect/claude-code')

      // Launch fallback must not display if endpoint changes before timer fires
      const magpieTab = wrapper.get('[data-testid="connect-tool-magpie"]')
      await magpieTab.trigger('click')
      await flushPromises()
      const nokeyLink = wrapper.find('a[href^="magpie://import?"]')
      expect(nokeyLink.exists()).toBe(true)
      await nokeyLink.trigger('click')

      useAppStore().apiBaseUrl = 'https://other.example.test'
      await flushPromises()
      vi.advanceTimersByTime(1500)
      await flushPromises()
      expect(wrapper.find('[data-testid="connect-agent-magpie-fallback"]').exists()).toBe(false)
    } finally {
      vi.useRealTimers()
    }
  })

  it('uses group.ccs_preferred_model in directCcSwitchDeeplink and passes it to CcsImportModal', async () => {
    const pinia = createPinia()
    setActivePinia(pinia)
    const ephemeral = useEphemeralKeyStore()
    ephemeral.remember(21, 'demo-live-secret-21')

    keysListMock.mockResolvedValue({
      items: [
        {
          id: 21,
          name: 'preset-key',
          key_masked: 'sk-***0021',
          status: 'active',
          group: {
            id: 501,
            name: 'Claude VIP',
            platform: 'anthropic',
            ccs_preferred_model: 'claude-opus-5-5',
          },
        },
      ],
    })

    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/connect/:agent', name: 'ConnectAgent', component: ConnectHubView },
        { path: '/:pathMatch(.*)*', component: { template: '<div />' } },
      ],
    })
    await router.push('/connect/claude-code?tool=cc-switch')
    await router.isReady()

    const wrapper = mount(ConnectHubView, {
      global: {
        plugins: [pinia, router],
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          CreateApiKeyModal: { template: '<div />' },
          RevealApiKeyDialog: { template: '<div />' },
          ApiKeySecretDialog: { template: '<div />' },
          CcsImportModal: {
            props: ['show', 'preferredModel'],
            template: '<div data-testid="ccs-modal-stub" :data-preferred-model="preferredModel" />',
          },
        },
      },
    })
    await flushPromises()

    const directLink = wrapper.get('a[href^="ccswitch://v1/import?"]')
    const params = new URLSearchParams((directLink.attributes('href') || '').split('?')[1] || '')
    expect(params.get('model')).toBe('claude-opus-5-5')
    expect(wrapper.get('[data-testid="ccs-modal-stub"]').attributes('data-preferred-model')).toBe('claude-opus-5-5')
    wrapper.unmount()
  })
})
