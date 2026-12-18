import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { useAuthStore } from '@/stores/auth'
import { useAppStore } from '@/stores/app'
import { useAdminSettingsStore } from '@/stores/adminSettings'
import ConsoleNavigationSearch from '../ConsoleNavigationSearch.vue'

// UModal teleports its content; render it in place so the palette can be driven.
const ModalStub = {
  props: ['open'],
  emits: ['update:open'],
  template: '<div v-if="open" data-test="palette"><slot name="content" /></div>'
}

let wrapper: VueWrapper | undefined

async function render(role: 'user' | 'admin', simpleMode = false, userId = role === 'admin' ? 1 : 900001) {
  const pinia = createPinia()
  setActivePinia(pinia)
  const auth = useAuthStore()
  auth.user = { id: userId, role } as NonNullable<typeof auth.user>
  vi.spyOn(auth, 'isSimpleMode', 'get').mockReturnValue(simpleMode)
  const app = useAppStore()
  app.cachedPublicSettings = { payment_enabled: false, channel_monitor_enabled: false } as NonNullable<typeof app.cachedPublicSettings>
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:pathMatch(.*)*', component: { template: '<div />' } }] })
  await router.push('/dashboard')
  const push = vi.spyOn(router, 'push')
  wrapper = mount(ConsoleNavigationSearch, {
    // Reka only clicks a highlighted item that is connected to the document.
    attachTo: document.body,
    global: {
      plugins: [pinia, router, createI18n({ legacy: false, locale: 'en', missingWarn: false, fallbackWarn: false, messages: { en: {} } })],
      // Nuxt UI's UModal is the SFC Modal.vue; stubs match the component name.
      stubs: { Modal: ModalStub }
    }
  })
  // The trigger is the sidebar's UDashboardSearchButton; the palette also opens with Ctrl/⌘ K.
  await pressCtrlK()
  return { wrapper, push, router }
}

async function pressCtrlK() {
  const wasOpen = !!wrapper?.find('[data-test="palette"]').exists()
  document.dispatchEvent(new KeyboardEvent('keydown', { key: 'k', ctrlKey: true, bubbles: true }))
  // UDashboardSearch loads its modal and command palette lazily.
  await vi.waitFor(() => {
    expect(wrapper!.find('[data-test="palette"]').exists()).toBe(!wasOpen)
    if (!wasOpen) expect(wrapper!.find('input').exists()).toBe(true)
  })
  await flushPromises()
}

async function search(term: string) {
  await wrapper!.get('input').setValue(term)
  await flushPromises()
}

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  vi.restoreAllMocks()
  localStorage.clear()
  document.documentElement.classList.remove('dark')
})

describe('console navigation search', () => {
  it('limits secondary administrators to anonymous usage and personal navigation', async () => {
    const { wrapper, push } = await render('admin', false, 2)
    expect(wrapper.text()).toContain('admin.usage.title')
    expect(wrapper.text()).not.toContain('admin.users.title')
    expect(wrapper.text()).not.toContain('admin.accounts.title')
    expect(wrapper.text()).not.toContain('admin.settings.title')
    await search('/admin/accounts')
    await vi.waitFor(() => expect(wrapper.findAll('.console-search-result')).toHaveLength(0))
    await wrapper.get('input').trigger('keydown.enter')
    expect(push).not.toHaveBeenCalled()
  })

  it('matches the sidebar by hiding users and retaining groups in simple admin mode', async () => {
    const { wrapper } = await render('admin', true)
    expect(wrapper.text()).not.toContain('admin.users.title')
    expect(wrapper.text()).toContain('admin.groups.title')
  })

  it('does not expose admin or disabled feature destinations to a user', async () => {
    const { wrapper } = await render('user')
    expect(wrapper.text()).not.toContain('admin.accounts.title')
    expect(wrapper.text()).not.toContain('nav.buySubscription')
    expect(wrapper.text()).not.toContain('nav.channelStatus')
    expect(wrapper.text()).toContain('nav.apiKeys')
  })

  it('filters admin destinations and navigates on Enter without triggering a business action', async () => {
    const { wrapper, push } = await render('admin')
    await search('/admin/accounts')
    expect(wrapper.findAll('.console-search-result')).toHaveLength(1)
    await wrapper.get('input').trigger('keydown.enter')
    await flushPromises()
    expect(push).toHaveBeenCalledWith('/admin/accounts')
    expect(wrapper.find('input').exists()).toBe(false)
  })

  it('matches terms in any order and restores typing focus when cleared', async () => {
    const { wrapper } = await render('user')
    expect(wrapper.get('.console-search-result').text()).toContain('commandPalette.currentPage')
    await search('  KEY    api ')
    expect(wrapper.findAll('.console-search-result')).toHaveLength(1)
    expect(wrapper.get('.console-search-result').text()).toContain('nav.apiKeys')
    const clear = wrapper.get('[data-test="palette-clear-input"]')
    ;(clear.element as HTMLButtonElement).focus()
    await clear.trigger('click')
    expect(document.activeElement).toBe(wrapper.get('input').element)
    expect((wrapper.get('input').element as HTMLInputElement).value).toBe('')
    expect(wrapper.find('[data-test="palette-clear-input"]').exists()).toBe(false)
  })

  it('keeps recents local to the shell, excludes the current page and rechecks visibility', async () => {
    const { wrapper, router } = await render('user')
    await router.push('/teams?view=members')
    await router.push('/keys')
    await flushPromises()
    expect(wrapper.text()).toContain('commandPalette.groups.recent')
    const destinations = () => wrapper.findAll('.console-search-result').map(el => el.text())
    expect(destinations()[0]).toContain('nav.teams')
    expect(destinations().filter(label => label.includes('nav.teams'))).toHaveLength(1)
    expect(wrapper.text()).not.toContain('view=members')
    await search('/keys')
    expect(wrapper.text()).not.toContain('commandPalette.groups.recent')
    await search('')
    useAppStore().cachedPublicSettings!.teams_enabled = false
    await flushPromises()
    expect(wrapper.text()).not.toContain('nav.teams')
    useAuthStore().user!.id = 900099
    await flushPromises()
    expect(wrapper.find('[data-test="palette"]').exists()).toBe(false)
    await pressCtrlK()
    expect(wrapper.text()).not.toContain('commandPalette.groups.recent')
  })

  it('resets search history and closes the palette on a tenant change without carrying over the previous route', async () => {
    const { wrapper, router } = await render('user')
    await router.push('/usage')
    await search('tokens')
    useAuthStore().user!.tenant_isolated = true
    await flushPromises()
    expect(wrapper.find('[data-test="palette"]').exists()).toBe(false)
    await router.push('/keys')
    await pressCtrlK()
    expect((wrapper.get('input').element as HTMLInputElement).value).toBe('')
    expect(wrapper.text()).not.toContain('commandPalette.groups.recent')
  })

  it('clears local search state and closes the palette when a fresh session belongs to the same user', async () => {
    const { wrapper, router } = await render('user')
    const auth = useAuthStore()
    await router.push('/usage')
    await search('tokens')
    auth.user = { ...auth.user!, balance: 20 }
    await flushPromises()
    expect((wrapper.get('input').element as HTMLInputElement).value).toBe('tokens')

    auth.setAuthFromResponse({ user: { ...auth.user! }, access_token: '', token_type: 'Bearer' })
    await flushPromises()
    expect(wrapper.find('[data-test="palette"]').exists()).toBe(false)
    await pressCtrlK()
    expect((wrapper.get('input').element as HTMLInputElement).value).toBe('')
    expect(wrapper.text()).not.toContain('commandPalette.groups.recent')
    auth.$dispose()
  })

  it('tracks the embedded plaza by path but never replays arbitrary query fields', async () => {
    const { wrapper, router, push } = await render('user')
    useAppStore().cachedPublicSettings!.model_plaza_enabled = true
    await router.push('/model-plaza?embedded=1&filter=private')
    await search('plaza')
    expect(wrapper.get('.console-search-result').text()).toContain('commandPalette.currentPage')
    await search('')
    await router.push('/keys')
    await flushPromises()
    const first = wrapper.get('.console-search-result')
    expect(first.text()).toContain('nav.modelPlaza')
    await first.trigger('click')
    expect(push).toHaveBeenLastCalledWith('/model-plaza?embedded=1')
  })

  it('keeps an empty query result open and ignores Enter', async () => {
    const { wrapper, push } = await render('user')
    await search('missing-destination')
    await vi.waitFor(() => expect(wrapper.findAll('[data-slot="item"]')).toHaveLength(0))
    await wrapper.get('input').trigger('keydown.enter')
    expect(wrapper.find('input').exists()).toBe(true)
    expect(push).not.toHaveBeenCalled()
  })

  it('opens and closes with Ctrl+K (⌘K on macOS), also while typing', async () => {
    const { wrapper } = await render('user')
    expect(wrapper.find('[data-test="palette"]').exists()).toBe(true)
    await pressCtrlK()
    expect(wrapper.find('[data-test="palette"]').exists()).toBe(false)
    await pressCtrlK()
    expect(wrapper.find('[data-test="palette"]').exists()).toBe(true)
    expect(wrapper.find('input').exists()).toBe(true)
  })

  it('finds settings sub-sections by brand keyword and deep-links to the section', async () => {
    const { wrapper, push } = await render('admin')
    await search('linuxdo')
    const item = wrapper
      .findAll('[data-slot="item"]')
      .find((node) => node.text().includes('admin.settings.linuxdo.title'))
    expect(item).toBeTruthy()
    await item!.trigger('click')
    await flushPromises()
    expect(push).toHaveBeenCalledWith('/admin/settings?tab=security&section=settings-linuxdo')
    expect(wrapper.find('[data-test="palette"]').exists()).toBe(false)
  })

  it('matches Chinese provider keywords in the settings group', async () => {
    const { wrapper } = await render('admin')
    await search('微信')
    const labels = wrapper.findAll('[data-slot="item"]').map((node) => node.text())
    expect(labels.some((label) => label.includes('admin.settings.wechatConnect.title'))).toBe(true)
    expect(labels.some((label) => label.includes('admin.settings.payment.title'))).toBe(true)
  })

  it('does not expose settings sub-sections to users or observers', async () => {
    const { wrapper } = await render('user')
    await search('linuxdo')
    const labels = wrapper.findAll('[data-slot="item"]').map((node) => node.text())
    expect(labels.some((label) => label.includes('admin.settings.linuxdo.title'))).toBe(false)
    expect(labels.some((label) => label.includes('admin.settings.wechatConnect.title'))).toBe(false)
  })

  it('finds operations pages and sub-pages while honoring the same feature flags', async () => {
    const { wrapper, push } = await render('admin')
    await search('/admin/account-ops/channels')
    expect(wrapper.findAll('.console-search-result')).toHaveLength(1)
    await wrapper.get('input').trigger('keydown.enter')
    await flushPromises()
    expect(push).toHaveBeenCalledWith('/admin/account-ops/channels')
    await pressCtrlK()
    useAdminSettingsStore().opsMonitoringEnabled = false
    await search('/admin/ops')
    expect(wrapper.text()).not.toContain('admin.ops.title')
    await search('/admin/channels/monitor')
    expect(wrapper.findAll('.console-search-result')).toHaveLength(0)
  })

  it('never exposes operations results to a secondary administrator', async () => {
    const { wrapper } = await render('admin', false, 2)
    await search('/admin/request-captures')
    expect(wrapper.findAll('.console-search-result')).toHaveLength(0)
  })

  it('switches the theme from the palette and closes it', async () => {
    const { wrapper, push } = await render('user')
    const dark = wrapper.findAll('[data-slot="item"]').find((item) => item.text().includes('admin.settings.siteTheme.modes.dark'))
    expect(dark).toBeTruthy()
    await dark!.trigger('click')
    await flushPromises()
    expect(document.documentElement.classList.contains('dark')).toBe(true)
    expect(localStorage.getItem('theme')).toBe('dark')
    expect(wrapper.find('[data-test="palette"]').exists()).toBe(false)
    expect(push).not.toHaveBeenCalled()
  })

  it('indexes /teams and /admin/teams and respects teams_enabled feature flag', async () => {
    const { wrapper } = await render('admin')
    await search('/teams')
    expect(wrapper.text()).toContain('nav.teams')
    await search('/admin/teams')
    expect(wrapper.text()).toContain('nav.teamManagement')

    useAppStore().cachedPublicSettings = { payment_enabled: false, channel_monitor_enabled: false, teams_enabled: false } as NonNullable<ReturnType<typeof useAppStore>['cachedPublicSettings']>
    await search('/teams')
    expect(wrapper.text()).not.toContain('nav.teams')
  })

  it('hides /subsite-apply, /subsite-admin, and /admin/subsites when subsite_enabled is false', async () => {
    const { wrapper } = await render('admin')
    const app = useAppStore()
    const auth = useAuthStore()
    app.cachedPublicSettings = {
      payment_enabled: false,
      channel_monitor_enabled: false,
      subsite_enabled: true,
      subsite_self_apply_enabled: true,
    } as NonNullable<typeof app.cachedPublicSettings>
    auth.user = { id: 1, role: 'admin', owns_subsite: false } as NonNullable<typeof auth.user>
    await flushPromises()

    await search('/admin/subsites')
    await vi.waitFor(() => {
      expect(wrapper.text()).toContain('nav.subsiteManagement')
    })
    await search('/subsite-apply')
    expect(wrapper.text()).toContain('nav.openSubsite')

    app.cachedPublicSettings = {
      payment_enabled: false,
      channel_monitor_enabled: false,
      subsite_enabled: false,
      subsite_self_apply_enabled: true,
    } as NonNullable<typeof app.cachedPublicSettings>
    auth.user = { id: 1, role: 'admin', owns_subsite: true } as NonNullable<typeof auth.user>

    await search('subsite')
    expect(wrapper.text()).not.toContain('nav.subsiteManagement')
    expect(wrapper.text()).not.toContain('nav.subsiteAdmin')
    expect(wrapper.text()).not.toContain('nav.openSubsite')
  })

  it('never exposes /subsite-admin or /subsite-apply on subsite domains or for subsite users', async () => {
    const { wrapper } = await render('user')
    const app = useAppStore()
    const auth = useAuthStore()
    app.cachedPublicSettings = {
      payment_enabled: false,
      channel_monitor_enabled: false,
      subsite_self_apply_enabled: true,
      subsite_id: 101,
    } as NonNullable<typeof app.cachedPublicSettings>
    auth.user = { id: 900001, role: 'user', owns_subsite: true } as NonNullable<typeof auth.user>
    await flushPromises()
    expect(wrapper.find('[data-test="palette"]').exists()).toBe(false)
    await pressCtrlK()

    await search('subsite')
    expect(wrapper.findAll('.console-search-result')).toHaveLength(0)
    expect(wrapper.text()).not.toContain('nav.subsiteAdmin')
    expect(wrapper.text()).not.toContain('nav.openSubsite')

    // On main host, tenant-isolated users also hide /subscriptions, /available-channels, and disabled affiliate.
    app.cachedPublicSettings = {
      payment_enabled: true,
      channel_monitor_enabled: true,
      available_channels_enabled: true,
      affiliate_enabled: true,
      invoice_enabled: true,
      tenant_isolated: false,
    } as NonNullable<typeof app.cachedPublicSettings>
    auth.user = {
      id: 900002,
      role: 'user',
      tenant_isolated: true,
      tenant_profile: {
        site_name: 'Partner',
        site_subtitle: '',
        site_logo: '',
        contact_url: '',
        footer_text: '',
        affiliate_enabled: false,
        usage_user_ranking_enabled: false,
        tenant_active: true,
      },
    } as NonNullable<typeof auth.user>
    await flushPromises()
    expect(wrapper.find('[data-test="palette"]').exists()).toBe(false)
    await pressCtrlK()

    await search('/subscriptions')
    expect(wrapper.text()).not.toContain('nav.mySubscriptions')
    await search('/available-channels')
    expect(wrapper.text()).not.toContain('nav.availableChannels')
    await search('/affiliate')
    expect(wrapper.text()).not.toContain('nav.affiliate')
  })

  it('hides /connect/cc-switch when hide_ccs_import_button is true while keeping /connect/magpie', async () => {
    const { wrapper } = await render('user')
    useAppStore().cachedPublicSettings = {
      payment_enabled: false,
      channel_monitor_enabled: false,
      hide_ccs_import_button: true,
    } as NonNullable<ReturnType<typeof useAppStore>['cachedPublicSettings']>

    await search('/connect/')
    expect(wrapper.text()).not.toContain('nav.connectCcSwitch')
    expect(wrapper.text()).toContain('nav.connectMagpie')
  })

  it('hides /billing in simple mode and hides personal navigation for simple-mode admin observers', async () => {
    const { wrapper } = await render('admin', true, 2)
    expect(wrapper.text()).toContain('admin.usage.title')
    expect(wrapper.text()).not.toContain('nav.billing')
    expect(wrapper.text()).not.toContain('nav.apiKeys')
  })

  it('indexes /admin/orders/invoices and /admin/ops-center for primary admins while honoring paymentEnabled', async () => {
    const { wrapper, push } = await render('admin')
    useAppStore().cachedPublicSettings = {
      payment_enabled: true,
      channel_monitor_enabled: false,
      invoice_enabled: true,
    } as NonNullable<ReturnType<typeof useAppStore>['cachedPublicSettings']>
    await search('/admin/ops-center')
    expect(wrapper.text()).toContain('opsCenter.title')

    useAdminSettingsStore().paymentEnabled = true
    await search('/admin/orders/invoices')
    expect(wrapper.findAll('.console-search-result')).toHaveLength(1)
    expect(wrapper.text()).toContain('nav.invoiceManagement')
    await wrapper.get('input').trigger('keydown.enter')
    await flushPromises()
    expect(push).toHaveBeenCalledWith('/admin/orders/invoices')

    await pressCtrlK()
    useAdminSettingsStore().paymentEnabled = false
    await search('/admin/orders/invoices')
    expect(wrapper.findAll('.console-search-result')).toHaveLength(0)
  })

  it('#870: drops the invoice review destination and invoice keywords while invoice_enabled is off', async () => {
    const { wrapper } = await render('admin')
    useAppStore().cachedPublicSettings = {
      payment_enabled: true,
      channel_monitor_enabled: false,
      invoice_enabled: false,
    } as NonNullable<ReturnType<typeof useAppStore>['cachedPublicSettings']>
    useAdminSettingsStore().paymentEnabled = true

    await search('/admin/orders/invoices')
    expect(wrapper.findAll('.console-search-result')).toHaveLength(0)
    await search('/admin/orders/plans')
    expect(wrapper.findAll('.console-search-result')).toHaveLength(1)
    await search('发票')
    expect(wrapper.text()).not.toContain('nav.invoiceManagement')
    expect(wrapper.text()).not.toContain('nav.billing')

    useAppStore().cachedPublicSettings = {
      payment_enabled: true,
      channel_monitor_enabled: false,
      invoice_enabled: true,
    } as NonNullable<ReturnType<typeof useAppStore>['cachedPublicSettings']>
    await search('')
    await search('发票')
    expect(wrapper.text()).toContain('nav.invoiceManagement')
    expect(wrapper.text()).toContain('nav.billing')
  })

  it('renders real monochrome brand SVGs for all 6 connect and quick-start search destinations', async () => {
    const { wrapper } = await render('user')
    await search('/connect/')
    const brandIcons = wrapper
      .findAll('[data-slot="item"] svg[data-brand-icon]')
      .map((el) => el.attributes('data-brand-icon'))
    expect(brandIcons).toEqual(['ccswitch', 'magpie', 'anthropic', 'openai', 'deepseek-harness', 'pi'])
    for (const svg of wrapper.findAll('[data-slot="item"] svg[data-brand-icon]')) {
      expect(svg.attributes('data-slot')).toBe('itemLeadingIcon')
      expect(svg.html()).not.toMatch(/#[0-9a-fA-F]{3,8}/)
    }
  })

  it('#953: hides AI tool destinations from command palette when ai_tools_enabled is false', async () => {
    const { wrapper } = await render('user')
    useAppStore().cachedPublicSettings = {
      payment_enabled: false,
      channel_monitor_enabled: false,
      ai_tools_enabled: false,
    } as NonNullable<ReturnType<typeof useAppStore>['cachedPublicSettings']>

    await search('/infinite-canvas')
    expect(wrapper.findAll('.console-search-result')).toHaveLength(0)
    await search('/batch-image')
    expect(wrapper.findAll('.console-search-result')).toHaveLength(0)

    useAppStore().cachedPublicSettings = {
      payment_enabled: false,
      channel_monitor_enabled: false,
      ai_tools_enabled: true,
    } as NonNullable<ReturnType<typeof useAppStore>['cachedPublicSettings']>
    await search('')
    await search('/infinite-canvas')
    expect(wrapper.findAll('.console-search-result')).toHaveLength(1)
  })

  it('renders UKbd shortcut hints in quick actions and footer, and clears query from the empty state', async () => {
    const pageSearch = document.createElement('input')
    pageSearch.type = 'search'
    document.body.appendChild(pageSearch)
    try {
      const { wrapper } = await render('user')
      const footer = wrapper.get('[data-testid="command-palette-footer"]')
      expect(footer.findAll('kbd').length).toBeGreaterThanOrEqual(5)

      const toggleAction = wrapper
        .findAll('[data-slot="item"]')
        .find((item) => item.text().includes('commandPalette.actions.toggleTheme'))
      expect(toggleAction).toBeTruthy()
      expect(toggleAction!.findAll('kbd').map((el) => el.text())).toContain('D')

      const searchAction = wrapper
        .findAll('[data-slot="item"]')
        .find((item) => item.text().includes('commandPalette.actions.focusSearch'))
      expect(searchAction).toBeTruthy()
      expect(searchAction!.findAll('kbd').map((el) => el.text())).toContain('/')

      await search('non-existent-route-xyz')
      await vi.waitFor(() => expect(wrapper.find('[data-testid="command-palette-empty"]').exists()).toBe(true))
      await wrapper.get('[data-testid="command-palette-clear"]').trigger('click')
      await flushPromises()
      expect((wrapper.get('input').element as HTMLInputElement).value).toBe('')
    } finally {
      pageSearch.remove()
    }
  })

  it('toggles theme on global "d" shortcut outside inputs and ignores it inside inputs or while palette is open', async () => {
    await render('user')
    // While palette is open, pressing "d" must not toggle theme
    expect(document.documentElement.classList.contains('dark')).toBe(false)
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'd', bubbles: true, cancelable: true }))
    expect(document.documentElement.classList.contains('dark')).toBe(false)

    // Close palette and press "d" on document body -> toggles to dark, then back to light
    await pressCtrlK()
    const darkEvent = new KeyboardEvent('keydown', { key: 'd', bubbles: true, cancelable: true })
    document.dispatchEvent(darkEvent)
    expect(darkEvent.defaultPrevented).toBe(true)
    expect(document.documentElement.classList.contains('dark')).toBe(true)
    expect(localStorage.getItem('theme')).toBe('dark')

    // Focused input blocks "d"
    const input = document.createElement('input')
    document.body.appendChild(input)
    try {
      input.focus()
      const blockedEvent = new KeyboardEvent('keydown', { key: 'd', bubbles: true, cancelable: true })
      input.dispatchEvent(blockedEvent)
      expect(blockedEvent.defaultPrevented).toBe(false)
      expect(document.documentElement.classList.contains('dark')).toBe(true)
    } finally {
      input.remove()
    }

    // Pressing "d" again outside inputs switches back to light
    const lightEvent = new KeyboardEvent('keydown', { key: 'd', bubbles: true, cancelable: true })
    document.dispatchEvent(lightEvent)
    expect(document.documentElement.classList.contains('dark')).toBe(false)
    expect(localStorage.getItem('theme')).toBe('light')
  })

  it('focuses visible page search input on global "/" shortcut and leaves "/" alone when no search input exists or an input is focused', async () => {
    await render('user')
    await pressCtrlK()

    // No page search input present -> "/" is not swallowed
    const noTargetEvent = new KeyboardEvent('keydown', { key: '/', bubbles: true, cancelable: true })
    document.dispatchEvent(noTargetEvent)
    expect(noTargetEvent.defaultPrevented).toBe(false)

    const pageSearch = document.createElement('input')
    pageSearch.type = 'search'
    const otherInput = document.createElement('textarea')
    document.body.appendChild(pageSearch)
    document.body.appendChild(otherInput)
    try {
      // Pressing "/" outside inputs focuses pageSearch
      pageSearch.readOnly = true
      const locked = new KeyboardEvent('keydown', { key: '/', bubbles: true, cancelable: true })
      document.dispatchEvent(locked)
      expect(locked.defaultPrevented).toBe(false)
      pageSearch.setAttribute('data-page-search', '')
      pageSearch.addEventListener('focus', () => { pageSearch.readOnly = false }, { once: true })
      const focusEvent = new KeyboardEvent('keydown', { key: '/', bubbles: true, cancelable: true })
      document.dispatchEvent(focusEvent)
      expect(focusEvent.defaultPrevented).toBe(true)
      expect(document.activeElement).toBe(pageSearch)

      // While another editable control is focused, "/" must not hijack focus
      otherInput.focus()
      const blockedEvent = new KeyboardEvent('keydown', { key: '/', bubbles: true, cancelable: true })
      otherInput.dispatchEvent(blockedEvent)
      expect(blockedEvent.defaultPrevented).toBe(false)
      expect(document.activeElement).toBe(otherInput)
    } finally {
      pageSearch.remove()
      otherInput.remove()
    }
  })
})
