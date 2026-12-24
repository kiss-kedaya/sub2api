import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h, nextTick } from 'vue'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import UApp from '@nuxt/ui/components/App.vue'
import { useAppStore, useAuthStore, useSubscriptionStore } from '@/stores'
import { useAdminSettingsStore } from '@/stores/adminSettings'
import UserPageHeader from '@/components/user/UserPageHeader.vue'
import AppLayout from '../AppLayout.vue'

vi.mock('@/composables/useOnboardingTour', () => ({
  useOnboardingTour: () => ({ replayTour: vi.fn() })
}))

vi.mock('@/composables/useBatchImageAccess', () => ({
  useBatchImageAccess: () => ({ canUseBatchImage: false, refreshBatchImageAccess: vi.fn() })
}))

const userPaths = ['/dashboard', '/keys', '/usage', '/monitor', '/available-channels', '/purchase',
  '/billing', '/orders', '/subscriptions', '/profile', '/redeem', '/affiliate',
  '/payment/qrcode', '/payment/result', '/payment/stripe', '/payment/airwallex',
  '/model-plaza', '/batch-image', '/infinite-canvas', '/custom/demo']
const adminPaths = ['/admin/dashboard', '/admin/accounts', '/admin/groups', '/admin/users', '/admin/keys', '/admin/usage']
const leftoverPaths = ['/login', '/keys/other', '/usage-extra']
let wrapper: VueWrapper | undefined

// The page puts its title and one action in the frame through the shared header.
const PAGE = `
  <UserPageHeader title="Content title">
    <template #actions><button id="header-action">Header action</button></template>
  </UserPageHeader>
  <button id="page-action">Page action</button>`

async function renderShell(path: string, role: 'user' | 'admin' = 'user') {
  const pinia = createPinia()
  setActivePinia(pinia)
  const app = useAppStore()
  app.siteName = 'SIGNAL'
  app.publicSettingsLoaded = true
  app.docUrl = '/docs'
  app.cachedPublicSettings = { model_plaza_enabled: true } as NonNullable<typeof app.cachedPublicSettings>
  const auth = useAuthStore()
  auth.user = {
    id: 1,
    role,
    username: 'Local Test',
    email: 'test@example.test',
    balance: 20,
    frozen_balance: 3
  } as NonNullable<typeof auth.user>
  useAdminSettingsStore().fetch = vi.fn().mockResolvedValue(undefined)
  useSubscriptionStore().activeSubscriptions = [{ id: 7, group_id: 1 }] as never

  const router = createRouter({
    history: createMemoryHistory(),
    routes: [...new Set([...userPaths, ...adminPaths, ...leftoverPaths, '/:pathMatch(.*)*'])].map((routePath) => ({
      path: routePath,
      component: { template: '<div />' },
      meta: { title: routePath === '/keys' ? 'API Keys' : routePath }
    }))
  })
  await router.push(path)
  await router.isReady()

  // UApp provides the tooltip / overlay context the sidebar rail and menus need.
  const Harness = defineComponent({
    components: { AppLayout, UserPageHeader },
    template: `<AppLayout>${PAGE}</AppLayout>`
  })
  wrapper = mount({ render: () => h(UApp, null, { default: () => h(Harness) }) }, {
    attachTo: document.body,
    global: {
      plugins: [pinia, router, createI18n({ legacy: false, locale: 'en', missingWarn: false, fallbackWarn: false, messages: { en: {} } })],
      stubs: { AnnouncementBell: true, SubscriptionProgressMini: true, VersionBadge: true }
    }
  })
  await flushPromises()
  return { router, app }
}

const frame = () => wrapper!.get('.console-frame')
const navbar = () => wrapper!.get('header.console-navbar')

beforeEach(() => {
  localStorage.clear()
  document.documentElement.classList.remove('dark')
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  vi.restoreAllMocks()
})

describe('console frame (Nuxt UI dashboard)', () => {
  it.each([...userPaths, '/keys?search=test#active', '/keys/'])('opts in %s and names the page once, in the navbar', async (path) => {
    await renderShell(path)
    expect(frame().classes()).toContain('console-signal')
    expect(wrapper!.find('.bg-mesh-gradient').exists()).toBe(false)
    // One heading for the page: the navbar title, filled by the page header.
    expect(document.querySelectorAll('h1')).toHaveLength(1)
    expect(navbar().get('h1').text()).toBe('Content title')
    // The header's action joins the navbar; the rest of the page stays in the panel body.
    expect(navbar().find('#header-action').exists()).toBe(true)
    expect(wrapper!.get('main.signal-main #page-action').text()).toBe('Page action')
    expect(wrapper!.get('.sidebar-brand-link').attributes('href')).toBe('/dashboard')
  })

  it.each(leftoverPaths)('still applies the shared theme on leftover AppLayout routes like %s', async (path) => {
    await renderShell(path)
    expect(frame().classes()).toContain('console-signal')
    expect(wrapper!.find('.bg-mesh-gradient').exists()).toBe(false)
    expect(wrapper!.find('.signal-header').exists()).toBe(true)
  })

  it.each(adminPaths)('applies the admin workspace on %s and names it in the navbar', async (path) => {
    await renderShell(path, 'admin')
    expect(frame().classes()).toContain('signal-admin')
    expect(navbar().get('h1').text()).toBe('Content title')
    expect(wrapper!.get('.sidebar-brand-link').attributes('href')).toBe('/admin/dashboard')
  })

  it('switches between admin and personal workspace without leaving theme state behind', async () => {
    const { router } = await renderShell('/keys', 'admin')
    expect(frame().classes()).toContain('console-signal')
    expect(wrapper!.find('.console-sidebar a[href="/admin/dashboard"]').exists()).toBe(true)
    await router.push('/admin/dashboard')
    expect(frame().classes()).toContain('console-signal')
    expect(frame().classes()).toContain('signal-admin')
    expect(document.body.classList.contains('console-signal')).toBe(false)
    expect(document.body.classList.contains('has-console-signal')).toBe(true)
    await router.push('/usage')
    expect(frame().classes()).toContain('console-signal')
    expect(frame().classes()).not.toContain('signal-admin')
    wrapper!.unmount()
    wrapper = undefined
    expect(document.body.classList.contains('has-console-signal')).toBe(false)
  })

  it.each(['/model-plaza?embedded=1', '/infinite-canvas', '/batch-image', '/custom/demo'])('returns administrators to their dashboard from %s', async (path) => {
    const { router } = await renderShell(path, 'admin')
    const home = wrapper!.get('.sidebar-brand-link')
    expect(home.attributes('href')).toBe('/admin/dashboard')
    await home.trigger('click')
    await vi.waitFor(() => expect(router.currentRoute.value.path).toBe('/admin/dashboard'))
  })

  it('keeps collapse, mobile navigation, theme and balance semantics', async () => {
    const { app } = await renderShell('/keys')
    expect(wrapper!.get('.header-balance-value').text()).toBe('$20.00')
    expect(wrapper!.get('.header-balance-frozen').text()).toContain('$3.00')
    expect(wrapper!.get('.header-balance-detail').text()).toContain('$23.00')
    expect(wrapper!.get('.header-balance').attributes('tabindex')).toBe('0')

    // UDashboardSidebarCollapse sits in the navbar and folds the sidebar to its rail.
    await navbar().get('[data-test="sidebar-collapse"]').trigger('click')
    await nextTick()
    expect(app.sidebarCollapsed).toBe(true)
    expect(wrapper!.get('.console-sidebar').attributes('data-collapsed')).toBe('true')
    // Phones: UDashboardSidebarToggle opens the drawer.
    await navbar().get('[data-test="sidebar-toggle"]').trigger('click')
    await nextTick()
    expect(app.mobileOpen).toBe(true)
    const wasDark = document.documentElement.classList.contains('dark')
    await wrapper!.get('[data-test="theme-toggle"]').trigger('click')
    expect(document.documentElement.classList.contains('dark')).toBe(!wasDark)
    expect(wrapper!.find('.console-sidebar a[href="/keys"]').exists()).toBe(true)
    expect(wrapper!.find('.console-sidebar a[href="/usage"]').exists()).toBe(true)
  })

  it('keeps the light/dark toggle in step with the real dark class on <html>', async () => {
    await renderShell('/keys')
    // Icon (sun / moon) and label come from the same isDark, read from <html>.
    const label = () => wrapper!.get('[data-test="theme-toggle"]').attributes('aria-label')
    expect(label()).toBe('Switch to dark mode')
    // Something else (a preview, another page's toggle) switches the class directly.
    document.documentElement.classList.add('dark')
    await vi.waitFor(() => expect(label()).toBe('Switch to light mode'))
    await wrapper!.get('[data-test="theme-toggle"]').trigger('click')
    expect(document.documentElement.classList.contains('dark')).toBe(false)
    expect(localStorage.getItem('theme')).toBe('light')
    await vi.waitFor(() => expect(label()).toBe('Switch to dark mode'))
  })

  it('moves docs, the model plaza and subscription status to the sidebar bottom group', async () => {
    await renderShell('/keys')
    const bottom = wrapper!.get('.sidebar-secondary')
    expect(bottom.find('a[href="/docs"]').exists()).toBe(true)
    expect(bottom.find('a[href="/model-plaza?embedded=1"]').exists()).toBe(true)
    expect(bottom.find('.sidebar-subscriptions').exists()).toBe(true)
    // The navbar keeps only notifications, theme and balance besides page actions.
    expect(navbar().find('a[href="/docs"]').exists()).toBe(false)
    expect(navbar().find('a[href="/tickets"]').exists()).toBe(false)
  })

  it('opens the user menu with account, preferences (theme, language) and logout', async () => {
    await renderShell('/keys')
    await wrapper!.get('.sidebar-footer [data-test="user-menu"]').trigger('keydown', { key: 'Enter' })
    await vi.waitFor(() => expect(document.body.textContent).toContain('nav.logout'))
    for (const key of ['nav.profile', 'nav.apiKeys', 'nav.language', 'test@example.test']) {
      expect(document.body.textContent).toContain(key)
    }
  })

  it('puts the user menu in the sidebar footer and keeps every collapsed group reachable', async () => {
    const { app } = await renderShell('/admin/channels/pricing', 'admin')
    expect(wrapper!.find('.sidebar-footer [data-test="user-menu"]').exists()).toBe(true)
    expect(wrapper!.find('.sidebar-footer button:last-child').attributes('data-test')).toBe('user-menu')
    // Expanded: deep-linking into an operations page auto-expands Operations Center in place without wiping core links.
    expect(wrapper!.find('[data-testid="sidebar-subpanel-back"]').exists()).toBe(false)
    expect(wrapper!.find('.sidebar-nav a[href="/admin/dashboard"]').exists()).toBe(true)
    expect(wrapper!.find('.sidebar-nav a[href="/admin/channel-operations"]').exists()).toBe(true)
    app.sidebarCollapsed = true
    await flushPromises()
    // Collapsed rail: no inline children, the group becomes a popover trigger with its label.
    expect(wrapper!.find('.sidebar-nav [data-slot="childList"]').exists()).toBe(false)
    const trigger = wrapper!.get('.sidebar-nav [aria-label="opsCenter.title"]')
    expect(trigger.attributes('aria-haspopup')).toBe('dialog')
    // The rail button of the group holding the current page is drawn active (primary pill).
    expect(trigger.classes()).toContain('text-primary')
    await trigger.trigger('click')
    await vi.waitFor(() => expect(document.body.querySelector('.console-flyout-list a[href="/admin/channel-operations"]')).not.toBeNull())
  })

  it('expands five shared workspaces in place inside Operations Center and highlights a nested page', async () => {
    await renderShell('/admin/account-ops/channels', 'admin')
    expect(wrapper!.find('[data-testid="sidebar-subpanel-back"]').exists()).toBe(false)
    expect(wrapper!.find('.sidebar-nav a[href="/admin/dashboard"]').exists()).toBe(true)
    expect(wrapper!.find('.sidebar-nav a[href="/admin/ops-center"]').exists()).toBe(true)
    const sectionLabels = wrapper!.findAll('.sidebar-nav .sidebar-child-section').map(node => node.text())
    expect(sectionLabels).toEqual(expect.arrayContaining([
      'opsCenter.areas.accounts',
      'opsCenter.areas.channels',
      'opsCenter.areas.diagnostics',
      'opsCenter.areas.network',
    ]))
    expect(wrapper!.find('.sidebar-nav a[href="/admin/account-ops"][aria-current="page"]').exists()).toBe(true)
  })

  it('anchors the onboarding tour on the admin core links and personal keys inside My Account', async () => {
    await renderShell('/admin/dashboard', 'admin')
    expect(wrapper!.find('.sidebar-nav a[href="/admin/groups"][data-tour="sidebar-group-manage"]').exists()).toBe(true)
    expect(wrapper!.find('.sidebar-nav a[href="/admin/accounts"][data-tour="sidebar-channel-manage"]').exists()).toBe(true)
    const personalTrigger = wrapper!.findAll('.sidebar-nav button[data-slot="link"]').find(btn => btn.text().includes('nav.myAccount'))
    expect(personalTrigger).toBeTruthy()
    await personalTrigger!.trigger('click')
    await flushPromises()
    expect(wrapper!.find('.sidebar-nav a[href="/keys"][data-tour="sidebar-my-keys"]').exists()).toBe(true)
    expect(wrapper!.find('.sidebar-nav a[href="/admin/groups"][data-tour="sidebar-group-manage"]').exists()).toBe(true)
  })

  it('layers the navbar and toolbar above sticky content in the panel body', async () => {
    await renderShell('/purchase')
    expect(navbar().classes()).toEqual(expect.arrayContaining(['relative', 'z-40']))
    expect(wrapper!.get('.console-toolbar').classes()).toEqual(expect.arrayContaining(['relative', 'z-30']))
  })

  it('routes sidebar quick-recharge on /dashboard directly to /purchase in one click without popover or L2 wipeout', async () => {
    const { router } = await renderShell('/dashboard')
    expect(wrapper!.find('[data-testid="sidebar-subpanel-back"]').exists()).toBe(false)
    const rechargeLink = wrapper!.get('[data-testid="sidebar-quick-recharge"]')
    expect(rechargeLink.element.tagName.toLowerCase()).toBe('a')
    expect(rechargeLink.attributes('href')).toBe('/purchase')
    expect(rechargeLink.attributes('aria-haspopup')).toBeUndefined()

    await rechargeLink.trigger('click')
    await vi.waitFor(() => expect(router.currentRoute.value.path).toBe('/purchase'))
    await flushPromises()

    expect(wrapper!.find('[data-testid="sidebar-subpanel-back"]').exists()).toBe(false)
    expect(wrapper!.find('[data-testid="sidebar-quick-recharge"]').exists()).toBe(true)
    expect(wrapper!.find('.sidebar-nav a[href="/billing"]').exists()).toBe(true)
    expect(wrapper!.find('.sidebar-nav a[href="/orders"]').exists()).toBe(false)
  })
})
