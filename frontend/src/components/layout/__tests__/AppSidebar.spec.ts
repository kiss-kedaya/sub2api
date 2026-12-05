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
  sidebarAdminSettingsState,
  sidebarTeamsState,
  sidebarTicketState,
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
  sidebarAdminSettingsState: {
    paymentEnabled: true,
    opsMonitoringEnabled: true,
    customMenuItems: [] as Array<Record<string, unknown>>,
    fetch: vi.fn(),
  },
  sidebarTeamsState: {
    pendingInvitesCount: 0,
    fetchMyInvitations: vi.fn().mockResolvedValue([]),
  },
  sidebarTicketState: {
    unreadAdmin: 0,
    unreadUser: 0,
    errorAdmin: false,
    errorUser: false,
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
  useAdminSettingsStore: () => reactive(sidebarAdminSettingsState),
  useOnboardingStore: () => ({
    isCurrentStep: () => false,
    nextStep: vi.fn(),
  }),
  useSubscriptionStore: () => reactive({
    hasActiveSubscriptions: false,
  }),
  useTeamsStore: () => reactive(sidebarTeamsState),
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => reactive(sidebarAppState),
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => reactive(sidebarAuthState),
}))

vi.mock('@/stores/adminSettings', () => ({
  useAdminSettingsStore: () => reactive(sidebarAdminSettingsState),
}))

vi.mock('@/stores/ticketNotifications', () => ({
  useTicketNotificationStore: () => ({
    errorFor: (scope: 'admin' | 'user') => (scope === 'admin' ? sidebarTicketState.errorAdmin : sidebarTicketState.errorUser),
    unreadFor: (scope: 'admin' | 'user') => (scope === 'admin' ? sidebarTicketState.unreadAdmin : sidebarTicketState.unreadUser),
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
    expect(componentSource).toContain(".console-sidebar-drawer [data-slot='link']")
    expect(componentSource).toContain(".console-sidebar-drawer [data-slot='link'][aria-current='page']")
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

function mountSidebar(initialPath = '/') {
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
      { path: '/:pathMatch(.*)*', component: { template: '<div />' } },
    ],
  })
  if (initialPath !== '/') {
    void router.push(initialPath)
  }
  const DashboardSidebarStub = {
    props: ['collapsed'],
    template: '<aside class="console-sidebar" :data-collapsed="String(Boolean(collapsed))"><slot name="header" :collapsed="Boolean(collapsed)" /><slot :collapsed="Boolean(collapsed)" /><slot name="footer" :collapsed="Boolean(collapsed)" /></aside>',
  }
  const NavigationMenuStub = {
    props: ['items'],
    template: `<ul data-testid="nav-menu"><li v-for="item in items" :key="item.value || item.label" class="nav-entry" :data-label="item.label" :data-to="typeof item.to === 'string' ? item.to : item.to?.path" :data-icon="item.icon" :data-brand-icon-prop="item.brandIcon || ''" :data-badge="item.badge?.label ?? ''" :data-target="item.target || ''" :data-rel="item.rel || ''" :data-type="item.type || ''" :data-active="String(Boolean(item.active))" :data-subpanel="item['data-subpanel'] || undefined" :data-children-count="item.children?.length || 0" @click="item.onSelect?.()"><slot name="item-leading" :item="item" :active="Boolean(item.active)" :ui="{ linkLeadingIcon: () => 'size-5 text-dimmed' }" />{{ item.label }}</li></ul>`,
  }
  return {
    router,
    wrapper: mount(AppSidebar, {
      global: {
        plugins: [createPinia(), router],
        stubs: {
          UDashboardSidebar: DashboardSidebarStub,
          DashboardSidebar: DashboardSidebarStub,
          UDashboardSearchButton: { template: '<button data-testid="sidebar-search-btn" />' },
          DashboardSearchButton: { template: '<button data-testid="sidebar-search-btn" />' },
          UNavigationMenu: NavigationMenuStub,
          NavigationMenu: NavigationMenuStub,
          VersionBadge: { template: '<span data-testid="sidebar-version-badge" />' },
          SubscriptionProgressMini: { template: '<div />' },
          UserMenu: { template: '<div />' },
        },
      },
    }),
  }
}

describe('AppSidebar secondary subsite application entry', () => {
  beforeEach(() => {
    refreshSubsiteApplicationAccessMock.mockReset()
    refreshSubsiteApplicationAccessMock.mockResolvedValue(null)
    sidebarAppState.sidebarCollapsed = false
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
    sidebarAdminSettingsState.paymentEnabled = true
    sidebarAdminSettingsState.opsMonitoringEnabled = true
    sidebarAdminSettingsState.customMenuItems = []
    sidebarTeamsState.pendingInvitesCount = 0
    sidebarTicketState.unreadAdmin = 0
    sidebarTicketState.unreadUser = 0
    sidebarTicketState.errorAdmin = false
    sidebarTicketState.errorUser = false
    sidebarOwnerState.ownsSubsite = false
    sidebarApplyState.subsiteAppPending = false
    sidebarApplyState.subsiteAppOwns = false
  })

  it('renders open-subsite entry directly after nav.docs on main site with icon i-lucide-store', async () => {
    const { wrapper } = mountSidebar()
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
    const { wrapper: wrapperPending } = mountSidebar()
    await flushPromises()
    const pendingMenu = wrapperPending.findAll('[data-testid="nav-menu"]')[1]
    const pendingEntry = pendingMenu.find('[data-label="nav.openSubsite"]')
    expect(pendingEntry.attributes('data-to')).toBe('/subsite-apply')
    expect(pendingEntry.attributes('data-badge')).toBe('nav.subsitePendingBadge')
    wrapperPending.unmount()

    sidebarApplyState.subsiteAppPending = false
    sidebarOwnerState.ownsSubsite = true
    const { wrapper: wrapperOwner } = mountSidebar()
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
    const { wrapper: w1 } = mountSidebar()
    await flushPromises()
    expect(w1.find('[data-label="nav.openSubsite"]').exists()).toBe(false)
    expect(refreshSubsiteApplicationAccessMock).not.toHaveBeenCalled()
    w1.unmount()

    // 2. Downstream subsite user
    sidebarAppState.subsiteId = 0
    sidebarAuthState.isSubsiteUser = true
    const { wrapper: w2 } = mountSidebar()
    await flushPromises()
    expect(w2.find('[data-label="nav.openSubsite"]').exists()).toBe(false)
    w2.unmount()

    // 3. Admin observer
    sidebarAuthState.isSubsiteUser = false
    sidebarAuthState.isAdminObserver = true
    const { wrapper: w3 } = mountSidebar()
    await flushPromises()
    expect(w3.find('[data-label="nav.openSubsite"]').exists()).toBe(false)
    w3.unmount()

    // 4. Simple mode
    sidebarAuthState.isAdminObserver = false
    sidebarAuthState.isSimpleMode = true
    const { wrapper: w4 } = mountSidebar()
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
    const { wrapper: w5 } = mountSidebar()
    await flushPromises()
    expect(w5.find('[data-label="nav.openSubsite"]').exists()).toBe(false)
    w5.unmount()
  })

  it('hides VersionBadge, external main-site docUrl, and /subsite-admin on subsites', async () => {
    // Main site keeps VersionBadge
    sidebarAppState.subsiteId = 0
    const { wrapper: mainWrapper } = mountSidebar()
    await flushPromises()
    expect(mainWrapper.find('[data-testid="sidebar-version-badge"]').exists()).toBe(true)
    mainWrapper.unmount()

    // Subsite hides VersionBadge, blocks /subsite-admin even if ownsSubsite is stale, and forces internal docs
    sidebarAppState.subsiteId = 101
    sidebarAppState.docUrl = 'https://docs.main-platform.test'
    sidebarAppState.siteName = 'Sub2API'
    sidebarOwnerState.ownsSubsite = true
    const { wrapper: subWrapper } = mountSidebar()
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
    const { wrapper } = mountSidebar()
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

  it('switches into focused Level-2 billing sub-sidebar on quick-recharge click without popover and returns to Level-1 via back button', async () => {
    // R3: No UDropdownMenu popover wraps sidebar-quick-recharge; smooth CSS keyframe animation wraps L1<->L2 swap
    expect(componentSource).not.toMatch(/<UDropdownMenu[\s\S]{0,400}sidebar-quick-recharge/)
    expect(componentSource).toContain('sidebar-subpanel-enter')
    expect(componentSource).toContain('@keyframes sidebar-subpanel-in')
    expect(componentSource).toContain('@media (prefers-reduced-motion: reduce)')

    const { wrapper, router } = mountSidebar('/dashboard')
    await router.isReady()
    await flushPromises()
    expect(wrapper.find('[data-testid="sidebar-subpanel-back"]').exists()).toBe(false)

    // L1: quick-recharge is a button with trailing chevron, no popover/aria-haspopup
    const l1Recharge = wrapper.get('[data-testid="sidebar-quick-recharge"]')
    expect(l1Recharge.element.tagName.toLowerCase()).toBe('button')
    expect(l1Recharge.attributes('aria-haspopup')).toBeUndefined()
    expect(l1Recharge.find('.size-3\\.5').exists()).toBe(true)

    // Clicking quick-recharge switches directly into the unified L2 Billing & Account panel + /billing
    await l1Recharge.trigger('click')
    await flushPromises()

    expect(router.currentRoute.value.path).toBe('/billing')
    expect(wrapper.find('[data-testid="sidebar-subpanel-back"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="sidebar-subpanel-title"]').text()).toBe('connectHub.sidebar.entryBillingAccount')

    // Unified L2 'account': top quick-recharge collapses into the expanded recharge methods section
    // so /purchase is not duplicated and active states never double-highlight.
    expect(wrapper.find('[data-testid="sidebar-quick-recharge"]').exists()).toBe(false)

    // Unified L2 'account': surfaces recharge methods (/purchase, /redeem; /deposit gated by crypto_enabled)
    // alongside account/support items (/billing, /profile, /security, /tickets) with NO /orders duplicate.
    const subMenu = wrapper.findAll('[data-testid="nav-menu"]')[0]
    expect(subMenu.find('[data-to="/purchase"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/redeem"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/deposit"]').exists()).toBe(false)
    expect(subMenu.find('[data-to="/billing"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/profile"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/security"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/tickets"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/orders"]').exists()).toBe(false)
    expect(subMenu.find('[data-to="/connect/magpie"]').exists()).toBe(false)

    // Enabling crypto_enabled exposes /deposit right inside unified L2 recharge methods
    const prevSettings = sidebarAppState.cachedPublicSettings
    sidebarAppState.cachedPublicSettings = { ...prevSettings, crypto_enabled: true }
    const cryptoMount = mountSidebar('/dashboard')
    await cryptoMount.router.isReady()
    await cryptoMount.router.push('/billing')
    await flushPromises()
    expect(cryptoMount.wrapper.findAll('[data-testid="nav-menu"]')[0].find('[data-to="/deposit"]').exists()).toBe(true)
    cryptoMount.wrapper.unmount()
    sidebarAppState.cachedPublicSettings = prevSettings

    // /orders still activates unified L2 and highlights /billing without any duplicate /orders entry
    await router.push('/orders')
    await flushPromises()
    expect(wrapper.find('[data-testid="sidebar-subpanel-back"]').exists()).toBe(true)
    expect(wrapper.findAll('[data-testid="nav-menu"]')[0].get('[data-to="/billing"]').attributes('data-active')).toBe('true')

    // Clicking Back restores Level-1 with reverse glide direction and no double highlight on /orders
    await wrapper.get('[data-testid="sidebar-subpanel-back"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="sidebar-subpanel-back"]').exists()).toBe(false)
    expect(wrapper.get('.sidebar-nav .sidebar-subpanel-enter').classes()).toContain('sidebar-subpanel-enter--back')
    const restoredMain = wrapper.findAll('[data-testid="nav-menu"]')[0]
    expect(restoredMain.find('[data-to="/connect/magpie"]').exists()).toBe(true)
    expect(restoredMain.get('[data-subpanel="account"]').attributes('data-active')).toBe('true')

    // Clicking the Balance Card while already on /billing smoothly re-enters the unified L2 panel
    await router.push('/billing')
    await flushPromises()
    await wrapper.get('[data-testid="sidebar-subpanel-back"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="sidebar-subpanel-back"]').exists()).toBe(false)
    await wrapper.get('[data-testid="sidebar-balance-link"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="sidebar-subpanel-back"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('keeps the unified account/billing L2 sidebar stable with zero remount, renaming, or missing items across /profile, /billing, /security, /tickets, and recharge routes', async () => {
    sidebarAppState.cachedPublicSettings = {
      ...sidebarAppState.cachedPublicSettings,
      crypto_enabled: true,
      invoice_enabled: true,
      affiliate_enabled: true,
    }
    const { wrapper, router } = mountSidebar('/dashboard')
    await router.isReady()
    await router.push('/profile')
    await flushPromises()

    const snapshotItems = () =>
      wrapper
        .findAll('[data-testid="nav-menu"]')[0]
        .findAll('li')
        .map((li) => `${li.attributes('data-to') ?? ''}:${li.attributes('data-label') ?? ''}`)

    const initialPanelEl = wrapper.get('.sidebar-nav .sidebar-subpanel-enter').element
    const initialItems = snapshotItems()
    expect(initialItems).toContain('/purchase:billing.rechargeChannels.onlineTitle')
    expect(initialItems).toContain('/deposit:billing.rechargeChannels.usdtTitle')
    expect(initialItems).toContain('/redeem:billing.rechargeChannels.redeemTitle')
    expect(initialItems).toContain('/billing:connectHub.sidebar.viewBillingInvoices')
    expect(initialItems).toContain('/profile:nav.profile')
    expect(initialItems).toContain('/security:nav.securityRecords')
    expect(initialItems).toContain('/tickets:tickets.title')
    expect(initialItems).toContain('/affiliate:nav.affiliate')

    for (const nextPath of ['/billing', '/security', '/tickets', '/affiliate', '/purchase', '/deposit', '/redeem', '/profile']) {
      await router.push(nextPath)
      await flushPromises()
      expect(wrapper.get('.sidebar-nav .sidebar-subpanel-enter').element).toBe(initialPanelEl)
      expect(snapshotItems()).toEqual(initialItems)
      expect(wrapper.get('[data-testid="sidebar-subpanel-title"]').text()).toBe('connectHub.sidebar.entryBillingAccount')
    }
    wrapper.unmount()
  })

  it('#870: labels the account sub-panel billing entry by invoice_enabled', async () => {
    const accountBillingLabel = async () => {
      const { wrapper } = mountSidebar('/dashboard')
      await flushPromises()
      await wrapper.get('[data-subpanel="account"]').trigger('click')
      await flushPromises()
      const label = wrapper.findAll('[data-testid="nav-menu"]')[0].get('[data-to="/billing"]').attributes('data-label')
      wrapper.unmount()
      return label
    }

    sidebarAppState.cachedPublicSettings = { ...sidebarAppState.cachedPublicSettings, invoice_enabled: false }
    expect(await accountBillingLabel()).toBe('nav.billing')

    sidebarAppState.cachedPublicSettings = { ...sidebarAppState.cachedPublicSettings, invoice_enabled: true }
    expect(await accountBillingLabel()).toBe('connectHub.sidebar.viewBillingInvoices')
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
    const { wrapper } = mountSidebar()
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

describe('AppSidebar two-level focused admin navigation', () => {
  beforeEach(() => {
    sidebarAppState.sidebarCollapsed = false
    sidebarAppState.subsiteId = 0
    sidebarAppState.docUrl = ''
    sidebarAppState.backendModeEnabled = false
    sidebarAppState.cachedPublicSettings = {
      model_plaza_enabled: true,
      subsite_self_apply_enabled: false,
      plugin_management_enabled: true,
      affiliate_enabled: true,
      risk_control_enabled: true,
      invoice_enabled: true,
      custom_menu_items: [],
    }
    sidebarAuthState.user = { id: 1, role: 'admin', email: 'admin@example.test', username: 'Admin' }
    sidebarAuthState.isAdmin = true
    sidebarAuthState.isAdminObserver = false
    sidebarAuthState.isSubsiteUser = false
    sidebarAuthState.isSimpleMode = false
    sidebarAdminSettingsState.paymentEnabled = true
    sidebarAdminSettingsState.opsMonitoringEnabled = true
    sidebarAdminSettingsState.customMenuItems = []
    sidebarTeamsState.pendingInvitesCount = 0
    sidebarTicketState.unreadAdmin = 0
    sidebarTicketState.unreadUser = 0
    sidebarTicketState.errorAdmin = false
    sidebarTicketState.errorUser = false
  })

  it('renders a focused 3-section Level-1 rail without user balance card and keeps custom admin items in System', async () => {
    sidebarTicketState.unreadAdmin = 3
    sidebarTicketState.unreadUser = 2
    sidebarTeamsState.pendingInvitesCount = 1
    sidebarAdminSettingsState.customMenuItems = [
      { id: 'ops-runbook', label: 'Ops Runbook', icon_svg: '', url: 'https://ops.example.test', visibility: 'admin', sort_order: 0 },
    ]
    const { wrapper } = mountSidebar('/admin/dashboard')
    await flushPromises()

    // Admin NEVER renders the user balance / recharge / usage card
    expect(wrapper.find('[data-testid="sidebar-balance-card"]').exists()).toBe(false)
    expect(wrapper.get('.sidebar-top-slot').classes()).toContain('h-9')
    expect(wrapper.find('[data-testid="sidebar-subpanel-back"]').exists()).toBe(false)

    const mainMenu = wrapper.findAll('[data-testid="nav-menu"]')[0]
    const labels = mainMenu.findAll('.nav-entry[data-type="label"]').map((el) => el.attributes('data-label'))
    expect(labels).toEqual(['nav.adminSectionCore', 'nav.adminSectionModules', 'nav.adminSectionSystem'])

    // Core links + 3 modules + settings + personal + custom admin menu
    expect(mainMenu.find('[data-to="/admin/dashboard"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/admin/users"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/admin/groups"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/admin/accounts"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/admin/usage"]').exists()).toBe(true)
    expect(mainMenu.get('[data-to="/admin/tickets"]').attributes('data-badge')).toBe('3')
    expect(mainMenu.find('[data-subpanel="admin-ops"]').exists()).toBe(true)
    expect(mainMenu.find('[data-subpanel="admin-commerce"]').exists()).toBe(true)
    expect(mainMenu.find('[data-subpanel="admin-security"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/admin/settings"]').exists()).toBe(true)
    expect(mainMenu.get('[data-subpanel="admin-personal"]').attributes('data-badge')).toBe('3')
    expect(mainMenu.find('[data-to="/custom/ops-runbook"]').exists()).toBe(true)

    // Personal and secondary module items are NOT dumped onto L1
    expect(mainMenu.find('[data-to="/keys"]').exists()).toBe(false)
    expect(mainMenu.find('[data-to="/admin/orders"]').exists()).toBe(false)
    expect(mainMenu.find('[data-to="/admin/prompt-audit"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('switches into each focused Admin Level-2 module and returns cleanly to Level-1 via Back', async () => {
    const { wrapper } = mountSidebar('/admin/dashboard')
    await flushPromises()

    // 1. Operations Center L2
    await wrapper.get('[data-subpanel="admin-ops"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="sidebar-subpanel-back"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="sidebar-subpanel-title"]').text()).toBe('opsCenter.title')
    let subMenu = wrapper.findAll('[data-testid="nav-menu"]')[0]
    expect(subMenu.find('[data-to="/admin/ops-center"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/admin/account-ops"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/admin/channels/pricing"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/admin/proxies"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/admin/plugins"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/admin/dashboard"]').exists()).toBe(false)

    // Return to L1
    await wrapper.get('[data-testid="sidebar-subpanel-back"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="sidebar-subpanel-back"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-testid="nav-menu"]')[0].find('[data-to="/admin/dashboard"]').exists()).toBe(true)

    // 2. Commerce L2 (orders + crypto/redeem/promo/subscriptions + affiliates)
    await wrapper.get('[data-subpanel="admin-commerce"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="sidebar-subpanel-title"]').text()).toBe('nav.adminModuleCommerce')
    subMenu = wrapper.findAll('[data-testid="nav-menu"]')[0]
    expect(subMenu.find('[data-to="/admin/orders/dashboard"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/admin/orders"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/admin/orders/plans"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/admin/orders/invoices"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/admin/crypto"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/admin/redeem"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/admin/promo-codes"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/admin/subscriptions"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/admin/affiliates/invites"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/admin/affiliates/rebates"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/admin/affiliates/transfers"]').exists()).toBe(true)

    await wrapper.get('[data-testid="sidebar-subpanel-back"]').trigger('click')
    await flushPromises()

    // 3. Security & Governance L2
    await wrapper.get('[data-subpanel="admin-security"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="sidebar-subpanel-title"]').text()).toBe('nav.adminModuleSecurity')
    subMenu = wrapper.findAll('[data-testid="nav-menu"]')[0]
    expect(subMenu.find('[data-to="/admin/risk-control"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/admin/ip-risk"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/admin/ip-audit"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/admin/prompt-audit"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/admin/security-penalties"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/admin/subsites"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/admin/teams"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/admin/announcements"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/admin/audit-logs"]').exists()).toBe(true)

    await wrapper.get('[data-testid="sidebar-subpanel-back"]').trigger('click')
    await flushPromises()

    // 4. Personal L2
    await wrapper.get('[data-subpanel="admin-personal"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="sidebar-subpanel-title"]').text()).toBe('nav.myAccount')
    subMenu = wrapper.findAll('[data-testid="nav-menu"]')[0]
    expect(subMenu.find('[data-to="/keys"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/connect/cc-switch"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/connect/magpie"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/billing"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/orders"]').exists()).toBe(false)
    expect(subMenu.find('[data-to="/tickets"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/profile"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/security"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('#870: hides the invoice review entry while invoice_enabled is off and keeps the other order entries', async () => {
    sidebarAppState.cachedPublicSettings = { ...sidebarAppState.cachedPublicSettings, invoice_enabled: false }
    const { wrapper } = mountSidebar('/admin/dashboard')
    await flushPromises()

    await wrapper.get('[data-subpanel="admin-commerce"]').trigger('click')
    await flushPromises()
    const subMenu = wrapper.findAll('[data-testid="nav-menu"]')[0]
    expect(subMenu.find('[data-to="/admin/orders/invoices"]').exists()).toBe(false)
    expect(subMenu.find('[data-to="/admin/orders/dashboard"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/admin/orders"]').exists()).toBe(true)
    expect(subMenu.find('[data-to="/admin/orders/plans"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('auto-syncs deep links to the matching Level-2 sub-panel and keeps /admin/orders exact-active', async () => {
    const { wrapper, router } = mountSidebar()
    await router.push('/admin/orders/invoices')
    await router.isReady()
    await flushPromises()

    expect(wrapper.get('[data-testid="sidebar-subpanel-title"]').text()).toBe('nav.adminModuleCommerce')
    const commerceMenu = wrapper.findAll('[data-testid="nav-menu"]')[0]
    expect(commerceMenu.get('[data-to="/admin/orders/invoices"]').attributes('data-active')).toBe('true')
    expect(commerceMenu.get('[data-to="/admin/orders"]').attributes('data-active')).toBe('false')

    await router.push('/admin/account-ops/channels')
    await flushPromises()
    expect(wrapper.get('[data-testid="sidebar-subpanel-title"]').text()).toBe('opsCenter.title')
    expect(wrapper.findAll('[data-testid="nav-menu"]')[0].get('[data-to="/admin/account-ops"]').attributes('data-active')).toBe('true')

    await router.push('/admin/prompt-audit')
    await flushPromises()
    expect(wrapper.get('[data-testid="sidebar-subpanel-title"]').text()).toBe('nav.adminModuleSecurity')

    await router.push('/keys')
    await flushPromises()
    expect(wrapper.get('[data-testid="sidebar-subpanel-title"]').text()).toBe('nav.myAccount')
    wrapper.unmount()
  })

  it('restricts admin observers strictly to /admin/usage with zero L2 sub-panels', async () => {
    sidebarAuthState.isAdminObserver = true
    const { wrapper } = mountSidebar('/admin/usage')
    await flushPromises()

    expect(wrapper.find('[data-testid="sidebar-subpanel-back"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="sidebar-balance-card"]').exists()).toBe(false)
    const entries = wrapper.findAll('[data-testid="nav-menu"]')[0].findAll('.nav-entry')
    expect(entries.map((el) => el.attributes('data-to'))).toEqual(['/admin/usage'])
    expect(wrapper.find('[data-subpanel]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('respects feature flags inside Admin Level-2 modules (plugins, payment, affiliate, riskControl)', async () => {
    sidebarAppState.cachedPublicSettings = {
      model_plaza_enabled: true,
      subsite_self_apply_enabled: false,
      plugin_management_enabled: false,
      affiliate_enabled: false,
      risk_control_enabled: false,
      custom_menu_items: [],
    }
    sidebarAdminSettingsState.paymentEnabled = false
    const { wrapper } = mountSidebar('/admin/dashboard')
    await flushPromises()

    await wrapper.get('[data-subpanel="admin-ops"]').trigger('click')
    await flushPromises()
    expect(wrapper.findAll('[data-testid="nav-menu"]')[0].find('[data-to="/admin/plugins"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-testid="nav-menu"]')[0].find('[data-to="/admin/proxies"]').exists()).toBe(true)

    await wrapper.get('[data-testid="sidebar-subpanel-back"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-subpanel="admin-commerce"]').trigger('click')
    await flushPromises()
    expect(wrapper.findAll('[data-testid="nav-menu"]')[0].find('[data-to="/admin/orders"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-testid="nav-menu"]')[0].find('[data-to="/admin/affiliates/invites"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-testid="nav-menu"]')[0].find('[data-to="/admin/crypto"]').exists()).toBe(true)

    await wrapper.get('[data-testid="sidebar-subpanel-back"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-subpanel="admin-security"]').trigger('click')
    await flushPromises()
    expect(wrapper.findAll('[data-testid="nav-menu"]')[0].find('[data-to="/admin/risk-control"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-testid="nav-menu"]')[0].find('[data-to="/admin/prompt-audit"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-testid="nav-menu"]')[0].find('[data-to="/admin/subsites"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('keeps simple admin mode flat and compact and preserves flyout groups when collapsed', async () => {
    sidebarAuthState.isSimpleMode = true
    const { wrapper: simpleWrapper } = mountSidebar('/admin/dashboard')
    await flushPromises()
    const simpleMenu = simpleWrapper.findAll('[data-testid="nav-menu"]')[0]
    expect(simpleWrapper.find('[data-testid="sidebar-subpanel-back"]').exists()).toBe(false)
    expect(simpleMenu.find('[data-to="/keys"]').exists()).toBe(true)
    expect(simpleMenu.find('[data-to="/admin/settings"]').exists()).toBe(true)
    expect(simpleMenu.find('[data-to="/admin/users"]').exists()).toBe(false)
    expect(simpleMenu.find('[data-subpanel="admin-commerce"]').exists()).toBe(false)
    simpleWrapper.unmount()

    sidebarAuthState.isSimpleMode = false
    sidebarAppState.sidebarCollapsed = true
    const { wrapper: collapsedWrapper } = mountSidebar('/admin/orders/invoices')
    await flushPromises()
    expect(collapsedWrapper.find('[data-testid="sidebar-subpanel-back"]').exists()).toBe(false)
    const railMenu = collapsedWrapper.findAll('[data-testid="nav-menu"]')[0]
    expect(Number(railMenu.get('[data-label="opsCenter.title"]').attributes('data-children-count'))).toBeGreaterThan(0)
    expect(Number(railMenu.get('[data-label="nav.adminModuleCommerce"]').attributes('data-children-count'))).toBeGreaterThan(0)
    expect(Number(railMenu.get('[data-label="nav.adminModuleSecurity"]').attributes('data-children-count'))).toBeGreaterThan(0)
    expect(Number(railMenu.get('[data-label="nav.myAccount"]').attributes('data-children-count'))).toBeGreaterThan(0)
    collapsedWrapper.unmount()
  })

  it('renders real monochrome brand SVGs for all 6 connect and quick-start sidebar entries in expanded and collapsed user modes', async () => {
    sidebarAuthState.isAdmin = false
    sidebarAuthState.isAdminObserver = false
    sidebarAuthState.isSimpleMode = false
    sidebarAuthState.user = { id: 900001, role: 'user', email: 'u@example.test', username: 'u' }
    sidebarAppState.sidebarCollapsed = false
    const expected: Array<[string, string]> = [
      ['/connect/cc-switch', 'ccswitch'],
      ['/connect/magpie', 'magpie'],
      ['/connect/claude-code', 'anthropic'],
      ['/connect/codex', 'openai'],
      ['/connect/deepseek-harness', 'deepseek-harness'],
      ['/connect/pi', 'pi'],
    ]

    for (const collapsed of [false, true]) {
      sidebarAppState.sidebarCollapsed = collapsed
      const { wrapper } = mountSidebar('/dashboard')
      await flushPromises()
      const mainMenu = wrapper.findAll('[data-testid="nav-menu"]')[0]
      for (const [path, canonical] of expected) {
        const entry = mainMenu.get(`[data-to="${path}"]`)
        expect(entry.attributes('data-icon')).toBeUndefined()
        const svg = entry.get(`svg[data-brand-icon="${canonical}"]`)
        expect(svg.attributes('data-slot')).toBe('linkLeadingIcon')
        expect(svg.html()).not.toMatch(/#[0-9a-fA-F]{3,8}/)
      }
      wrapper.unmount()
    }
  })

  it('hides all user and admin subsite entries and skips probes when subsite_enabled is false', async () => {
    // 1. Regular user (even with ownsSubsite + pending app + subsite_self_apply_enabled=true) sees no subsite entries.
    sidebarAuthState.isAdmin = false
    sidebarAuthState.isAdminObserver = false
    sidebarAuthState.isSimpleMode = false
    sidebarAuthState.user = { id: 900101, role: 'user', email: 'owner@example.test', username: 'owner' }
    sidebarOwnerState.ownsSubsite = true
    sidebarApplyState.subsiteAppPending = true
    sidebarApplyState.subsiteAppOwns = true
    sidebarAppState.cachedPublicSettings = {
      model_plaza_enabled: true,
      subsite_enabled: false,
      subsite_self_apply_enabled: true,
      custom_menu_items: [],
    }
    sidebarOwnerState.refreshSubsiteOwnerAccess.mockClear()
    refreshSubsiteApplicationAccessMock.mockClear()

    const { wrapper: userWrapper } = mountSidebar('/billing')
    await flushPromises()
    expect(userWrapper.find('[data-to="/subsite-apply"]').exists()).toBe(false)
    expect(userWrapper.find('[data-to="/subsite-admin"]').exists()).toBe(false)
    expect(sidebarOwnerState.refreshSubsiteOwnerAccess).not.toHaveBeenCalled()
    expect(refreshSubsiteApplicationAccessMock).not.toHaveBeenCalled()
    userWrapper.unmount()

    // 2. Admin L2 Security & Ecosystem module also hides /admin/subsites when subsite_enabled is false.
    sidebarAuthState.isAdmin = true
    sidebarAuthState.user = { id: 1, role: 'admin', email: 'admin@example.test', username: 'admin' }
    const { wrapper: adminWrapper } = mountSidebar('/admin/dashboard')
    await flushPromises()
    await adminWrapper.get('[data-subpanel="admin-security"]').trigger('click')
    await flushPromises()
    expect(adminWrapper.findAll('[data-testid="nav-menu"]')[0].find('[data-to="/admin/subsites"]').exists()).toBe(false)
    expect(adminWrapper.findAll('[data-testid="nav-menu"]')[0].find('[data-to="/admin/teams"]').exists()).toBe(true)
    adminWrapper.unmount()
  })
})
