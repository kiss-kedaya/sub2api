import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { reactive, ref } from 'vue'
import { createMemoryHistory, createRouter } from 'vue-router'
import { createPinia } from 'pinia'
import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'

const {
  sidebarAppState,
  sidebarAuthState,
  sidebarOwnerState,
  sidebarApplyState,
  refreshSubsiteApplicationAccessMock,
} = vi.hoisted(() => ({
  sidebarAppState: {
    sidebarCollapsed: false,
    mobileOpen: false,
    sidebarScrollTop: 0,
    siteName: 'AI API Gateway',
    siteLogo: '',
    siteVersion: '2.4.7',
    publicSettingsLoaded: true,
    docUrl: '',
    backendModeEnabled: false,
    subsiteId: 0,
    cachedPublicSettings: {
      model_plaza_enabled: true,
      subsite_self_apply_enabled: true,
      custom_menu_items: [],
    } as Record<string, unknown>,
    setSidebarCollapsed: vi.fn(),
    setMobileOpen: vi.fn(),
  },
  sidebarAuthState: {
    user: { id: 900001, role: 'user', email: 'u@example.test', username: 'u' } as Record<string, unknown> | null,
    isAdmin: false,
    isAdminObserver: false,
    isSubsiteUser: false,
    isSimpleMode: false,
    ownsSubsite: false,
  },
  sidebarOwnerState: {
    ownsSubsite: false,
    refreshSubsiteOwnerAccess: vi.fn().mockResolvedValue(false),
  },
  sidebarApplyState: {
    subsiteAppPending: false,
    subsiteAppOwns: false,
  },
  refreshSubsiteApplicationAccessMock: vi.fn().mockResolvedValue(null),
}))

vi.mock('vue-i18n', () => ({
  createI18n: () => ({
    global: {
      t: (key: string) => key,
      locale: { value: 'zh' },
    },
  }),
  useI18n: () => ({
    t: (key: string) => key,
    locale: ref('zh'),
  }),
}))

vi.mock('@/stores', () => ({
  useAppStore: () => reactive(sidebarAppState),
  useAuthStore: () => reactive(sidebarAuthState),
  useAdminSettingsStore: () => reactive({
    paymentEnabled: true,
    customMenuItems: [],
    fetch: vi.fn(),
  }),
  useOnboardingStore: () => ({
    isCurrentStep: () => false,
    nextStep: vi.fn(),
  }),
  useSubscriptionStore: () => reactive({
    hasActiveSubscriptions: false,
  }),
  useTeamsStore: () => reactive({
    pendingInvitesCount: 0,
    fetchMyInvitations: vi.fn().mockResolvedValue([]),
  }),
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => reactive(sidebarAppState),
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => reactive(sidebarAuthState),
}))

vi.mock('@/stores/adminSettings', () => ({
  useAdminSettingsStore: () => reactive({
    paymentEnabled: true,
    customMenuItems: [],
    fetch: vi.fn(),
  }),
}))

vi.mock('@/stores/ticketNotifications', () => ({
  useTicketNotificationStore: () => ({
    errorFor: () => false,
    unreadFor: () => 0,
  }),
}))

vi.mock('@/composables/useBatchImageAccess', () => ({
  useBatchImageAccess: () => ({
    canUseBatchImage: ref(false),
    refreshBatchImageAccess: vi.fn().mockResolvedValue(false),
  }),
}))

vi.mock('@/composables/useSubsiteOwnerAccess', () => ({
  useSubsiteOwnerAccess: () => ({
    ownsSubsite: { get value() { return sidebarOwnerState.ownsSubsite } },
    refreshSubsiteOwnerAccess: (...args: unknown[]) => sidebarOwnerState.refreshSubsiteOwnerAccess(...args),
  }),
}))

vi.mock('@/composables/useSubsiteApplicationAccess', () => ({
  useSubsiteApplicationAccess: () => ({
    subsiteAppStatus: { get value() { return null } },
    subsiteAppPending: { get value() { return sidebarApplyState.subsiteAppPending } },
    subsiteAppOwns: { get value() { return sidebarApplyState.subsiteAppOwns } },
    refreshSubsiteApplicationAccess: (...args: unknown[]) => refreshSubsiteApplicationAccessMock(...args),
  }),
}))

vi.mock('@/composables/useTodaySpendSummary', () => ({
  resetTodaySpendCache: vi.fn(),
  useTodaySpendSummary: () => ({
    todayCost: ref(0),
    todayCostUserId: ref<number | null>(900001),
    refreshTodaySpend: vi.fn().mockResolvedValue(0),
  }),
}))

import AppSidebar from '@/components/layout/AppSidebar.vue'

const componentPath = resolve(dirname(fileURLToPath(import.meta.url)), '../AppSidebar.vue')
const componentSource = readFileSync(componentPath, 'utf8')
const stylePath = resolve(dirname(fileURLToPath(import.meta.url)), '../../../style.css')
const styleSource = readFileSync(stylePath, 'utf8')

describe('AppSidebar custom SVG styles', () => {
  it('does not override uploaded SVG fill or stroke colors', () => {
    expect(componentSource).toContain('.sidebar-svg-icon {')
    expect(componentSource).toContain('color: currentColor;')
    expect(componentSource).toContain('display: block;')
    expect(componentSource).not.toContain('stroke: currentColor;')
    expect(componentSource).not.toContain('fill: none;')
  })
})

describe('AppSidebar scroll position persistence', () => {
  it('binds a template ref to the sidebar nav element', () => {
    expect(componentSource).toContain('ref="sidebarNavRef"')
    expect(componentSource).toContain('sidebar-nav')
  })

  it('declares sidebarNavRef in script setup', () => {
    expect(componentSource).toContain("const sidebarNavRef = ref<HTMLElement | null>(null)")
  })

  it('saves scroll position on beforeUnmount', () => {
    expect(componentSource).toContain('onBeforeUnmount')
    expect(componentSource).toContain('appStore.sidebarScrollTop')
    expect(componentSource).toContain('sidebarNavRef.value.scrollTop')
  })

  it('restores scroll position on mount', () => {
    expect(componentSource).toContain('onMounted')
    expect(componentSource).toContain('appStore.sidebarScrollTop')
    expect(componentSource).toContain('nextTick')
  })
})

describe('AppSidebar collapsible groups', () => {
  it('lets the user collapse a group even while a child route is active', () => {
    // The expand state must come from the user's override first, falling back
    // to the active-route heuristic only when the user has not clicked yet.
    expect(componentSource).toContain('const groupExpandOverrides = ref<Map<string, boolean>>(new Map())')
    expect(componentSource).not.toContain('expandedGroups.value.has(item.path) || isGroupActive(item)')
  })
})

describe('AppSidebar operations center group', () => {
  it('renders tier headers inside a collapsible group', () => {
    // Section children become UNavigationMenu label items (expanded) and flyout headers (rail).
    expect(componentSource).toContain("child.section\n          ? { type: 'label'")
    expect(componentSource).toContain('sidebar-child-section')
    expect(componentSource).toContain('v-if="row.section"')
  })

  it('uses the shared five workspaces instead of maintaining another page directory', () => {
    expect(componentSource).toContain("path: '/admin/ops-center'")
    expect(componentSource).toContain("label: t('opsCenter.title')")
    expect(componentSource).toContain('children: operationsNavigation.value.map(area => ({')
    expect(componentSource).toContain('path: area.items[0].path')
    expect(componentSource).not.toContain('#ops-tier-')
    expect(componentSource).not.toContain('/admin/ops?alertRules=1')
  })

  it('no longer shows the standalone ops entry next to the group', () => {
    expect(componentSource).not.toContain("{ path: '/admin/ops', label: t('nav.ops')")
  })
})

describe('AppSidebar header styles', () => {
  it('does not clip the version badge dropdown', () => {
    // The header is UDashboardSidebar's own (no overflow); the old `@utility sidebar-header`
    // is gone from style.css, so nothing there can clip the badge either.
    const sidebarHeaderBlockMatch = styleSource.match(/@utility sidebar-header\s*\{[\s\S]*?\n\}/)
    const sidebarBrandBlockMatch = componentSource.match(/\.sidebar-brand\s*\{[\s\S]*?\n\}/)

    expect(sidebarHeaderBlockMatch).toBeNull()
    expect(sidebarBrandBlockMatch).not.toBeNull()
    expect(sidebarBrandBlockMatch?.[0]).not.toContain('overflow: hidden;')
    expect(componentSource).toContain('<VersionBadge')
  })
})

describe('AppSidebar user navigation', () => {
  it('hides the legacy subscriptions entry while keeping the route available', () => {
    expect(componentSource).not.toContain("{ path: '/subscriptions'")
  })

  it('includes Infinite Canvas next to API keys', () => {
    expect(componentSource).toContain("{ path: '/infinite-canvas'")
    expect(componentSource).toContain("t('nav.infiniteCanvas')")
  })
})

describe('AppSidebar desktop sizing', () => {
  it('pins the expanded rail to a readable width instead of the resizable default', () => {
    // UDashboardSidebar's resizable size defaulted to 15rem with a 10rem floor, and the
    // stored value survived reloads, so the console sidebar could collapse into a strip.
    expect(componentSource).toContain(".console-sidebar:not([data-collapsed='true']) {\n    width: 16rem;")
    expect(componentSource).toContain('@media (min-width: 1024px)')
    expect(componentSource).not.toMatch(/\n\s+resizable\b/)
  })

  it('restores the main-branch row density for expanded navigation links', () => {
    expect(componentSource).toContain('min-height: 2.5rem;')
    expect(componentSource).toContain("gap: 0.75rem;")
    expect(componentSource).toContain(".console-sidebar:not([data-collapsed='true']) [data-slot='link']")
  })
})

describe('AppSidebar rail size and density', () => {
  it('pins the expanded rail to the main sidebar width (16rem = 256px)', () => {
    expect(componentSource).toContain('width: 16rem;')
    expect(componentSource).not.toContain('width: 14rem;')
  })

  it('keeps 40px rows on desktop and 44px rows on touch', () => {
    expect(componentSource).toContain('min-height: 2.5rem;')
    expect(componentSource).toMatch(/@media \(pointer: coarse\)[\s\S]*min-height: 2\.75rem;/)
  })

  it('marks second-level section headers as non-interactive labels with their own density', () => {
    expect(componentSource).toContain('.sidebar-child-section,')
    expect(componentSource).toMatch(/\.sidebar-child-section,[\s\S]*?pointer-events: none;/)
    expect(componentSource).toContain('sidebar-flyout-section')
  })

  it('highlights a nested child route, not only an exact match', () => {
    expect(componentSource).toContain('children.some(child => !child.section && (child.active ?? isActive(child.path)))')
    expect(componentSource).toContain('active: child.active ?? isActive(child.path),')
  })
})

describe('AppSidebar ticket badge', () => {
  it('renders a quiet neutral badge from the authenticated stats counts', () => {
    expect(componentSource).toContain('ticketStore.unreadFor(scope)')
    expect(componentSource).toContain("color: 'neutral'")
    expect(componentSource).toContain('badge: ticketBadge(item.path),')
    expect(componentSource).toContain('badge: ticketBadge(child.path),')
  })

  it('shows a warning badge when the count could not be loaded', () => {
    expect(componentSource).toContain('ticketStore.errorFor(scope)')
    expect(componentSource).toContain("color: 'warning'")
  })

  it('never renders a badge for scopes without unread messages', () => {
    expect(componentSource).toContain('if (!unread) return undefined')
  })
})

function mountSidebar() {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/', component: { template: '<div />' } },
      { path: '/dashboard', component: { template: '<div />' } },
      { path: '/billing', component: { template: '<div />' } },
      { path: '/purchase', component: { template: '<div />' } },
      { path: '/deposit', component: { template: '<div />' } },
      { path: '/usage', component: { template: '<div />' } },
      { path: '/subsite-apply', component: { template: '<div />' } },
      { path: '/subsite-admin', component: { template: '<div />' } },
      { path: '/model-plaza', component: { template: '<div />' } },
      { path: '/docs', component: { template: '<div />' } },
      { path: '/custom/:id', component: { template: '<div />' } },
    ],
  })
  const DashboardSidebarStub = {
    template: '<aside class="console-sidebar"><slot name="header" :collapsed="false" /><slot :collapsed="false" /><slot name="footer" :collapsed="false" /></aside>',
  }
  const NavigationMenuStub = {
    props: ['items'],
    template: `<ul data-testid="nav-menu"><li v-for="item in items" :key="item.label" class="nav-entry" :data-label="item.label" :data-to="typeof item.to === 'string' ? item.to : item.to?.path" :data-icon="item.icon" :data-badge="item.badge?.label || ''" :data-target="item.target || ''" :data-rel="item.rel || ''">{{ item.label }}</li></ul>`,
  }
  return mount(AppSidebar, {
    global: {
      plugins: [createPinia(), router],
      stubs: {
        UDashboardSidebar: DashboardSidebarStub,
        DashboardSidebar: DashboardSidebarStub,
        UDashboardSearchButton: { template: '<button />' },
        DashboardSearchButton: { template: '<button />' },
        UNavigationMenu: NavigationMenuStub,
        NavigationMenu: NavigationMenuStub,
        VersionBadge: { template: '<span data-testid="sidebar-version-badge" />' },
        SubscriptionProgressMini: { template: '<div />' },
        UserMenu: { template: '<div />' },
      },
    },
  })
}

describe('AppSidebar secondary subsite application entry', () => {
  beforeEach(() => {
    refreshSubsiteApplicationAccessMock.mockReset()
    refreshSubsiteApplicationAccessMock.mockResolvedValue(null)
    sidebarAppState.subsiteId = 0
    sidebarAppState.docUrl = ''
    sidebarAppState.siteName = 'AI API Gateway'
    sidebarAppState.backendModeEnabled = false
    sidebarAppState.cachedPublicSettings = {
      model_plaza_enabled: true,
      subsite_self_apply_enabled: true,
      custom_menu_items: [],
    }
    sidebarAuthState.user = { id: 900001, role: 'user', email: 'u@example.test', username: 'u' }
    sidebarAuthState.isAdmin = false
    sidebarAuthState.isAdminObserver = false
    sidebarAuthState.isSubsiteUser = false
    sidebarAuthState.isSimpleMode = false
    sidebarOwnerState.ownsSubsite = false
    sidebarApplyState.subsiteAppPending = false
    sidebarApplyState.subsiteAppOwns = false
  })

  it('renders open-subsite entry directly after nav.docs on main site with icon i-lucide-store', async () => {
    const wrapper = mountSidebar()
    await flushPromises()
    const secondaryMenu = wrapper.findAll('[data-testid="nav-menu"]')[1]
    const entries = secondaryMenu.findAll('.nav-entry').map((el) => ({
      label: el.attributes('data-label'),
      to: el.attributes('data-to'),
      icon: el.attributes('data-icon'),
      badge: el.attributes('data-badge'),
    }))
    expect(entries.map((e) => e.label)).toEqual(['nav.modelPlaza', 'nav.docs', 'nav.openSubsite'])
    expect(entries[2]).toEqual({
      label: 'nav.openSubsite',
      to: '/subsite-apply',
      icon: 'i-lucide-store',
      badge: '',
    })
    wrapper.unmount()
  })

  it('routes to /subsite-admin when user already owns a subsite, and shows pending badge when pending', async () => {
    sidebarApplyState.subsiteAppPending = true
    const wrapperPending = mountSidebar()
    await flushPromises()
    const pendingMenu = wrapperPending.findAll('[data-testid="nav-menu"]')[1]
    const pendingEntry = pendingMenu.find('[data-label="nav.openSubsite"]')
    expect(pendingEntry.attributes('data-to')).toBe('/subsite-apply')
    expect(pendingEntry.attributes('data-badge')).toBe('nav.subsitePendingBadge')
    wrapperPending.unmount()

    sidebarApplyState.subsiteAppPending = false
    sidebarOwnerState.ownsSubsite = true
    const wrapperOwner = mountSidebar()
    await flushPromises()
    const mainMenu = wrapperOwner.findAll('[data-testid="nav-menu"]')[0]
    expect(mainMenu.find('[data-to="/subsite-admin"]').exists()).toBe(false)
    const ownerMenu = wrapperOwner.findAll('[data-testid="nav-menu"]')[1]
    const ownerEntry = ownerMenu.find('[data-label="nav.subsiteAdmin"]')
    expect(ownerEntry.attributes('data-to')).toBe('/subsite-admin')
    expect(ownerEntry.attributes('data-icon')).toBe('i-lucide-store')
    wrapperOwner.unmount()
  })

  it('hides entry on subsite domains, for downstream subsite users, admin observers, simple mode, and when disabled', async () => {
    // 1. Subsite domain
    sidebarAppState.subsiteId = 101
    const w1 = mountSidebar()
    await flushPromises()
    expect(w1.find('[data-label="nav.openSubsite"]').exists()).toBe(false)
    expect(refreshSubsiteApplicationAccessMock).not.toHaveBeenCalled()
    w1.unmount()

    // 2. Downstream subsite user
    sidebarAppState.subsiteId = 0
    sidebarAuthState.isSubsiteUser = true
    const w2 = mountSidebar()
    await flushPromises()
    expect(w2.find('[data-label="nav.openSubsite"]').exists()).toBe(false)
    w2.unmount()

    // 3. Admin observer
    sidebarAuthState.isSubsiteUser = false
    sidebarAuthState.isAdminObserver = true
    const w3 = mountSidebar()
    await flushPromises()
    expect(w3.find('[data-label="nav.openSubsite"]').exists()).toBe(false)
    w3.unmount()

    // 4. Simple mode
    sidebarAuthState.isAdminObserver = false
    sidebarAuthState.isSimpleMode = true
    const w4 = mountSidebar()
    await flushPromises()
    expect(w4.find('[data-label="nav.openSubsite"]').exists()).toBe(false)
    w4.unmount()

    // 5. Feature flag disabled when not owning and not pending
    sidebarAuthState.isSimpleMode = false
    sidebarAppState.cachedPublicSettings = {
      model_plaza_enabled: true,
      subsite_self_apply_enabled: false,
      custom_menu_items: [],
    }
    const w5 = mountSidebar()
    await flushPromises()
    expect(w5.find('[data-label="nav.openSubsite"]').exists()).toBe(false)
    w5.unmount()
  })

  it('hides VersionBadge, external main-site docUrl, and /subsite-admin on subsites', async () => {
    // Main site keeps VersionBadge
    sidebarAppState.subsiteId = 0
    const mainWrapper = mountSidebar()
    await flushPromises()
    expect(mainWrapper.find('[data-testid="sidebar-version-badge"]').exists()).toBe(true)
    mainWrapper.unmount()

    // Subsite hides VersionBadge, blocks /subsite-admin even if ownsSubsite is stale, and forces internal docs
    sidebarAppState.subsiteId = 101
    sidebarAppState.docUrl = 'https://docs.main-platform.test'
    sidebarAppState.siteName = 'Sub2API'
    sidebarOwnerState.ownsSubsite = true
    const subWrapper = mountSidebar()
    await flushPromises()
    expect(subWrapper.find('[data-testid="sidebar-version-badge"]').exists()).toBe(false)
    expect(subWrapper.find('[data-to="/subsite-admin"]').exists()).toBe(false)
    expect(subWrapper.find('[data-to="/subsite-apply"]').exists()).toBe(false)
    expect(subWrapper.get('[data-label="nav.docs"]').attributes('data-to')).toBe('/docs?page=quick-start')
    expect(subWrapper.get('.sidebar-brand-title').text()).not.toBe('Sub2API')
    subWrapper.unmount()
  })

  it('adds rel="noopener noreferrer" to external target="_blank" docs links and renders streamlined rounded-xl balance card', async () => {
    sidebarAppState.docUrl = 'https://docs.example.com'
    const wrapper = mountSidebar()
    await flushPromises()

    const docsEntry = wrapper.get('[data-label="nav.docs"]')
    expect(docsEntry.attributes('data-target')).toBe('_blank')
    expect(docsEntry.attributes('data-rel')).toBe('noopener noreferrer')

    const balanceCard = wrapper.get('[data-testid="sidebar-balance-card"]')
    expect(balanceCard.find('[data-testid="sidebar-balance-link"]').exists()).toBe(true)
    expect(balanceCard.find('[data-testid="sidebar-balance-value"]').exists()).toBe(true)
    expect(balanceCard.find('[data-testid="sidebar-today-used-value"]').exists()).toBe(true)
    expect(balanceCard.find('[data-testid="sidebar-quick-recharge"]').exists()).toBe(true)
    expect(balanceCard.find('[data-testid="sidebar-quick-usage"]').exists()).toBe(true)
    // Balance card carries the live sync breathing-light indicator & squircle parity
    expect(balanceCard.get('.sidebar-balance-card').attributes('data-sync')).toBe('fresh')
    expect(componentSource).toContain('corner-shape: inherit;')
    expect(styleSource).toContain('.sidebar-balance-card::after')
    expect(wrapper.get('.sidebar-top-slot').classes()).toContain('h-9')
    expect(balanceCard.classes()).toContain('shrink-0')

    // L1 main sidebar exposes CC Switch & magpie directly and keeps secondary tools collapsed into L2 sub-panels
    const mainMenu = wrapper.findAll('[data-testid="nav-menu"]')[0]
    expect(mainMenu.find('[data-to="/connect/cc-switch"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/connect/magpie"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/usage"]').exists()).toBe(false)
    expect(mainMenu.find('[data-to="/orders"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('switches into focused Level-2 billing sub-sidebar on billing routes and returns to Level-1 via back button', async () => {
    const wrapper = mountSidebar()
    await flushPromises()
    expect(wrapper.find('[data-testid="sidebar-subpanel-back"]').exists()).toBe(false)

    // Navigating to /billing activates the focused Level-2 billing sub-sidebar with all recharge methods
    const balanceLink = wrapper.get('[data-testid="sidebar-balance-link"]')
    await balanceLink.trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="sidebar-subpanel-back"]').exists()).toBe(true)
    const subMenu = wrapper.findAll('[data-testid="nav-menu"]')[0]
    expect(subMenu.find('[data-to="/purchase"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/redeem"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/billing"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/connect/magpie"]').exists()).toBe(false)

    // Clicking Back restores the Level-1 main sidebar immediately
    await wrapper.get('[data-testid="sidebar-subpanel-back"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="sidebar-subpanel-back"]').exists()).toBe(false)
    const restoredMain = wrapper.findAll('[data-testid="nav-menu"]')[0]
    expect(restoredMain.find('[data-to="/connect/magpie"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('surfaces user custom menu items directly on the Level-1 user sidebar while hiding the legacy recharge slot', async () => {
    sidebarAppState.cachedPublicSettings = {
      model_plaza_enabled: true,
      subsite_self_apply_enabled: true,
      custom_menu_items: [
        { id: 'c30d923cb086202b', label: '充值中心（100以上免手续费）', icon_svg: '', url: 'https://shop-a.example.test', visibility: 'user', sort_order: 0 },
        { id: 'fe4bcedb31be1e0a', label: '支付宝和微信充值入口', icon_svg: '', url: 'https://shop-b.example.test', visibility: 'user', sort_order: 1 },
        { id: '322273f5aaa4d036', label: 'Legacy Embedded Slot', icon_svg: '', url: 'https://legacy.example.test', visibility: 'user', sort_order: 2 },
        { id: 'admin-only-menu', label: 'Admin Tool', icon_svg: '', url: 'https://admin.example.test', visibility: 'admin', sort_order: 3 },
      ],
    }
    const wrapper = mountSidebar()
    await flushPromises()

    const mainMenu = wrapper.findAll('[data-testid="nav-menu"]')[0]
    expect(mainMenu.find('[data-to="/custom/c30d923cb086202b"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/custom/fe4bcedb31be1e0a"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/custom/322273f5aaa4d036"]').exists()).toBe(false)
    expect(mainMenu.find('[data-to="/custom/admin-only-menu"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="sidebar-subpanel-back"]').exists()).toBe(false)
    wrapper.unmount()
  })
})
