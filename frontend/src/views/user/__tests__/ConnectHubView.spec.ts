import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { reactive, ref } from 'vue'
import ConnectHubView from '../ConnectHubView.vue'
import { useEphemeralKeyStore } from '@/stores/ephemeralKeys'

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

vi.mock('@/stores', () => ({
  useAppStore: () => reactive(appState),
  useAuthStore: () => reactive(authState),
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => reactive(appState),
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
        CreateApiKeyModal: { props: ['show'], template: '<div data-testid="create-modal" :data-show="show" />' },
        RevealApiKeyDialog: { props: ['show'], template: '<div data-testid="reveal-modal" :data-show="show" />' },
        ApiKeySecretDialog: { props: ['show'], template: '<div data-testid="secret-modal" :data-show="show" />' },
        CcsImportModal: { props: ['show'], template: '<div data-testid="ccs-modal" :data-show="show" />' },
      },
    },
  })
  await flushPromises()
  return { wrapper, router }
}

beforeEach(() => {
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
})
