import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { defineComponent, reactive, ref } from 'vue'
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
  openChangelogMock,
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
      subsite_enabled: true,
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
  openChangelogMock: vi.fn(),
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

vi.mock('@/composables/useReleaseChangelog', () => ({
  useReleaseChangelog: () => ({
    openChangelog: openChangelogMock,
  }),
}))

vi.mock('@/components/common/VersionBadge.vue', () => ({
  default: {
    name: 'VersionBadge',
    props: ['version'],
    template: '<span data-testid="sidebar-version-badge" />',
  },
}))

import AppSidebar from '@/components/layout/AppSidebar.vue'

const componentPath = resolve(dirname(fileURLToPath(import.meta.url)), '../AppSidebar.vue')
const componentSource = readFileSync(componentPath, 'utf8')
const wordmarkPath = resolve(dirname(fileURLToPath(import.meta.url)), '../SidebarBrandWordmark.vue')
const wordmarkSource = readFileSync(wordmarkPath, 'utf8')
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
  it('renders SidebarBrandWordmark cleanly without VersionBadge or clipping on .sidebar-brand', () => {
    const sidebarHeaderBlockMatch = styleSource.match(/@utility sidebar-header\s*\{[\s\S]*?\n\}/)
    const sidebarBrandBlockMatch = wordmarkSource.match(/\.sidebar-brand\s*\{[\s\S]*?\n\}/)

    expect(sidebarHeaderBlockMatch).toBeNull()
    expect(sidebarBrandBlockMatch).not.toBeNull()
    expect(sidebarBrandBlockMatch?.[0]).not.toContain('overflow: hidden;')
    expect(componentSource).toContain('<SidebarBrandWordmark')
    expect(componentSource).not.toContain('<VersionBadge')
    expect(componentSource).not.toContain('VersionBadge.vue')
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
      { path: '/redeem', component: { template: '<div />' } },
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
  const NavigationMenuStub = defineComponent({
    props: {
      items: { type: Array as () => Array<Record<string, any>>, default: () => [] },
      modelValue: { type: Array as () => string[], default: () => [] },
      collapsed: { type: Boolean, default: false },
    },
    emits: ['update:modelValue'],
    setup(props, { emit }) {
      const isOpen = (item: Record<string, any>) =>
        Boolean(item.children?.length && item.value && props.modelValue.includes(String(item.value)))
      const onItemClick = (item: Record<string, any>) => {
        if (item.children?.length && item.value) {
          const val = String(item.value)
          const next = props.modelValue.includes(val)
            ? props.modelValue.filter((v) => v !== val)
            : [...props.modelValue, val]
          emit('update:modelValue', next)
          return
        }
        item.onSelect?.()
      }
      return { isOpen, onItemClick }
    },
    template: `<ul data-testid="nav-menu"><li v-for="item in items" :key="item.value || item.label" class="nav-entry" :data-value="item.value || ''" :data-label="item.label" :data-to="typeof item.to === 'string' ? item.to : item.to?.path" :data-icon="item.icon" :data-brand-icon-prop="item.brandIcon || ''" :data-badge="item.badge?.label ?? ''" :data-target="item.target || ''" :data-rel="item.rel || ''" :data-type="item.type || ''" :data-active="String(Boolean(item.active))" :data-expanded="item.children?.length ? String(isOpen(item)) : undefined" :data-children-count="item.children?.length || 0" @click="onItemClick(item)"><slot name="item-leading" :item="item" :active="Boolean(item.active)" :ui="{ linkLeadingIcon: () => 'size-5 text-dimmed' }" />{{ item.label }}<ul v-if="item.children?.length && (isOpen(item) || collapsed)" data-testid="nav-children" :data-parent="item.value || ''"><li v-for="child in item.children" :key="child.value || child.label" class="nav-child-entry" :data-value="child.value || ''" :data-label="child.label" :data-to="typeof child.to === 'string' ? child.to : child.to?.path" :data-icon="child.icon" :data-brand-icon-prop="child.brandIcon || ''" :data-badge="child.badge?.label ?? ''" :data-type="child.type || ''" :data-active="String(Boolean(child.active))" @click.stop="child.onSelect?.()"><slot name="item-leading" :item="child" :active="Boolean(child.active)" :ui="{ linkLeadingIcon: () => 'size-5 text-dimmed' }" />{{ child.label }}</li></ul></li></ul>`,
  })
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
    sidebarAppState.publicSettingsLoaded = true
    sidebarAppState.cachedPublicSettings = {
      model_plaza_enabled: true,
      subsite_enabled: true,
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

  it('renders open-subsite entry directly after nav.docs on main site with icon i-kubai-store', async () => {
    const { wrapper } = mountSidebar()
    await flushPromises()
    const secondaryMenu = wrapper.findAll('[data-testid="nav-menu"]')[1]
    const entries = secondaryMenu.findAll('.nav-entry').map((el) => ({
      label: el.attributes('data-label'),
      to: el.attributes('data-to'),
      icon: el.attributes('data-icon'),
      badge: el.attributes('data-badge'),
    }))
    expect(entries.map((e) => e.label)).toEqual(['nav.modelPlaza', 'nav.docs', 'nav.openSubsite', 'nav.changelog'])
    expect(entries[2]).toEqual({
      label: 'nav.openSubsite',
      to: '/subsite-apply',
      icon: 'i-kubai-store',
      badge: '',
    })
    expect(entries[3]).toEqual({
      label: 'nav.changelog',
      to: undefined,
      icon: 'i-kubai-history',
      badge: '',
    })

    openChangelogMock.mockClear()
    sidebarAppState.setMobileOpen.mockClear()
    await secondaryMenu.get('[data-label="nav.changelog"]').trigger('click')
    expect(sidebarAppState.setMobileOpen).toHaveBeenCalledWith(false)
    expect(openChangelogMock).toHaveBeenCalledTimes(1)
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
    expect(ownerEntry.attributes('data-icon')).toBe('i-kubai-store')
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
      subsite_enabled: true,
      subsite_self_apply_enabled: false,
      custom_menu_items: [],
    }
    const { wrapper: w5 } = mountSidebar()
    await flushPromises()
    expect(w5.find('[data-label="nav.openSubsite"]').exists()).toBe(false)
    w5.unmount()
  })

  it('never renders VersionBadge in the sidebar header and isolates external main-site docUrl and /subsite-admin on subsites', async () => {
    // Main site omits VersionBadge from the top-left sidebar header
    sidebarAppState.subsiteId = 0
    const { wrapper: mainWrapper } = mountSidebar()
    await flushPromises()
    expect(mainWrapper.find('[data-testid="sidebar-version-badge"]').exists()).toBe(false)
    mainWrapper.unmount()

    // Subsite also omits VersionBadge, blocks /subsite-admin even if ownsSubsite is stale, and forces internal docs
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

    // Cold boot before publicSettingsLoaded must omit VersionBadge and skip subsite probes
    sidebarAppState.subsiteId = 0
    sidebarAppState.publicSettingsLoaded = false
    sidebarOwnerState.refreshSubsiteOwnerAccess.mockClear()
    refreshSubsiteApplicationAccessMock.mockClear()
    const { wrapper: coldWrapper } = mountSidebar()
    await flushPromises()
    expect(coldWrapper.find('[data-testid="sidebar-version-badge"]').exists()).toBe(false)
    expect(sidebarOwnerState.refreshSubsiteOwnerAccess).not.toHaveBeenCalled()
    expect(refreshSubsiteApplicationAccessMock).not.toHaveBeenCalled()
    coldWrapper.unmount()
    sidebarAppState.publicSettingsLoaded = true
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

    // Flat 1-click user sidebar exposes daily workspace, a single unified recharge entry + billing, AI tools, and account items directly,
    // while keeping the 6 Connect Guide tutorials collapsed into a single in-place accordion until needed.
    const mainMenu = wrapper.findAll('[data-testid="nav-menu"]')[0]
    expect(mainMenu.find('[data-to="/dashboard"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/keys"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/monitor"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/purchase"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/deposit"]').exists()).toBe(false)
    expect(mainMenu.find('[data-to="/redeem"]').exists()).toBe(false)
    expect(mainMenu.find('[data-to="/billing"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/infinite-canvas"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/tickets"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/profile"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/security"]').exists()).toBe(true)
    expect(mainMenu.get('[data-value="#group-connect"]').attributes('data-expanded')).toBe('false')
    expect(mainMenu.get('[data-value="#group-connect"]').attributes('data-children-count')).toBe('6')
    expect(mainMenu.find('[data-to="/connect/cc-switch"]').exists()).toBe(false)
    expect(mainMenu.find('[data-to="/usage"]').exists()).toBe(false)
    expect(mainMenu.find('[data-to="/orders"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('merges online payment, USDT, and redeem into a single sidebar recharge entry that routes to the first available tab and highlights across all recharge routes', async () => {
    // No UDropdownMenu popover wraps sidebar-quick-recharge, and no L2 back-button maze exists
    expect(componentSource).not.toMatch(/<UDropdownMenu[\s\S]{0,400}sidebar-quick-recharge/)
    expect(componentSource).not.toContain('sidebar-subpanel-back')

    const prevSettings = sidebarAppState.cachedPublicSettings
    sidebarAppState.cachedPublicSettings = { ...prevSettings, payment_enabled: true, crypto_enabled: true }

    const { wrapper, router } = mountSidebar('/dashboard')
    await router.isReady()
    await flushPromises()
    expect(wrapper.find('[data-testid="sidebar-subpanel-back"]').exists()).toBe(false)

    // Quick-recharge is a direct <router-link> (<a>) straight to /purchase with no popover
    const quickRecharge = wrapper.get('[data-testid="sidebar-quick-recharge"]')
    expect(quickRecharge.element.tagName.toLowerCase()).toBe('a')
    expect(quickRecharge.attributes('href')).toBe('/purchase')
    expect(quickRecharge.attributes('aria-haspopup')).toBeUndefined()
    expect(quickRecharge.attributes('data-active')).toBe('false')

    // Clicking quick-recharge goes directly to /purchase in 1 click and never disappears
    await quickRecharge.trigger('click')
    await vi.waitFor(() => expect(router.currentRoute.value.path).toBe('/purchase'))
    await flushPromises()
    expect(wrapper.find('[data-testid="sidebar-subpanel-back"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="sidebar-quick-recharge"]').attributes('data-active')).toBe('true')

    // Billing section exposes ONE single unified recharge entry (/purchase) + /billing (never separate /deposit or /redeem entries)
    const mainMenu = wrapper.findAll('[data-testid="nav-menu"]')[0]
    expect(mainMenu.find('[data-to="/purchase"]').exists()).toBe(true)
    expect(mainMenu.get('[data-to="/purchase"]').attributes('data-label')).toBe('billing.rechargeChannels.onlineTitle')
    expect(mainMenu.get('[data-to="/purchase"]').attributes('data-active')).toBe('true')
    expect(mainMenu.find('[data-to="/deposit"]').exists()).toBe(false)
    expect(mainMenu.find('[data-to="/redeem"]').exists()).toBe(false)
    expect(mainMenu.find('[data-to="/billing"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/orders"]').exists()).toBe(false)

    // Visiting /deposit or /redeem highlights both the unified sidebar recharge entry and quick-recharge CTA
    for (const altRechargePath of ['/deposit', '/redeem']) {
      await router.push(altRechargePath)
      await flushPromises()
      expect(mainMenu.get('[data-to="/purchase"]').attributes('data-active')).toBe('true')
      expect(wrapper.get('[data-testid="sidebar-quick-recharge"]').attributes('data-active')).toBe('true')
    }

    // /orders highlights /billing without duplicating /orders and never hides quick-recharge
    await router.push('/orders')
    await flushPromises()
    expect(wrapper.find('[data-testid="sidebar-quick-recharge"]').exists()).toBe(true)
    expect(mainMenu.get('[data-to="/purchase"]').attributes('data-active')).toBe('false')
    expect(mainMenu.get('[data-to="/billing"]').attributes('data-active')).toBe('true')
    wrapper.unmount()

    // Payment off + crypto on -> single unified entry falls back directly to /deposit and highlights on /deposit & /redeem
    sidebarAppState.cachedPublicSettings = { ...prevSettings, payment_enabled: false, crypto_enabled: true }
    const cryptoMount = mountSidebar('/dashboard')
    await cryptoMount.router.isReady()
    await flushPromises()
    expect(cryptoMount.wrapper.get('[data-testid="sidebar-quick-recharge"]').attributes('href')).toBe('/deposit')
    const cryptoMenu = cryptoMount.wrapper.findAll('[data-testid="nav-menu"]')[0]
    expect(cryptoMenu.find('[data-to="/deposit"]').exists()).toBe(true)
    expect(cryptoMenu.get('[data-to="/deposit"]').attributes('data-label')).toBe('billing.rechargeChannels.onlineTitle')
    expect(cryptoMenu.find('[data-to="/purchase"]').exists()).toBe(false)
    expect(cryptoMenu.find('[data-to="/redeem"]').exists()).toBe(false)
    await cryptoMount.router.push('/redeem')
    await flushPromises()
    expect(cryptoMenu.get('[data-to="/deposit"]').attributes('data-active')).toBe('true')
    cryptoMount.wrapper.unmount()

    // Both payment & crypto off -> single unified entry falls back directly to /redeem
    sidebarAppState.cachedPublicSettings = { ...prevSettings, payment_enabled: false, crypto_enabled: false }
    const redeemMount = mountSidebar('/dashboard')
    await redeemMount.router.isReady()
    await flushPromises()
    expect(redeemMount.wrapper.get('[data-testid="sidebar-quick-recharge"]').attributes('href')).toBe('/redeem')
    const redeemMenu = redeemMount.wrapper.findAll('[data-testid="nav-menu"]')[0]
    expect(redeemMenu.find('[data-to="/redeem"]').exists()).toBe(true)
    expect(redeemMenu.get('[data-to="/redeem"]').attributes('data-label')).toBe('billing.rechargeChannels.onlineTitle')
    expect(redeemMenu.find('[data-to="/purchase"]').exists()).toBe(false)
    expect(redeemMenu.find('[data-to="/deposit"]').exists()).toBe(false)
    redeemMount.wrapper.unmount()

    // Simple mode: shows unified entry (-> /deposit) only when crypto is enabled, hides when all 3 channels are unavailable
    sidebarAuthState.isSimpleMode = true
    sidebarAppState.cachedPublicSettings = { ...prevSettings, payment_enabled: true, crypto_enabled: true }
    const simpleCryptoMount = mountSidebar('/dashboard')
    await simpleCryptoMount.router.isReady()
    await flushPromises()
    const simpleCryptoMenu = simpleCryptoMount.wrapper.findAll('[data-testid="nav-menu"]')[0]
    expect(simpleCryptoMenu.find('[data-to="/deposit"]').exists()).toBe(true)
    expect(simpleCryptoMenu.find('[data-to="/purchase"]').exists()).toBe(false)
    expect(simpleCryptoMenu.find('[data-to="/redeem"]').exists()).toBe(false)
    simpleCryptoMount.wrapper.unmount()

    sidebarAppState.cachedPublicSettings = { ...prevSettings, payment_enabled: true, crypto_enabled: false }
    const simpleEmptyMount = mountSidebar('/dashboard')
    await simpleEmptyMount.router.isReady()
    await flushPromises()
    const simpleEmptyMenu = simpleEmptyMount.wrapper.findAll('[data-testid="nav-menu"]')[0]
    expect(simpleEmptyMenu.find('[data-to="/purchase"]').exists()).toBe(false)
    expect(simpleEmptyMenu.find('[data-to="/deposit"]').exists()).toBe(false)
    expect(simpleEmptyMenu.find('[data-to="/redeem"]').exists()).toBe(false)
    simpleEmptyMount.wrapper.unmount()

    sidebarAuthState.isSimpleMode = false
    sidebarAppState.cachedPublicSettings = prevSettings
  })

  it('keeps the flat user sidebar stable across all routes and auto-expands #group-connect only on /connect/* (with manual collapse)', async () => {
    sidebarAppState.cachedPublicSettings = {
      ...sidebarAppState.cachedPublicSettings,
      crypto_enabled: true,
      invoice_enabled: true,
      affiliate_enabled: true,
      available_channels_enabled: true,
    }
    const { wrapper, router } = mountSidebar('/dashboard')
    await router.isReady()
    await flushPromises()

    const snapshotTopEntries = () =>
      wrapper
        .findAll('[data-testid="nav-menu"]')[0]
        .findAll('.nav-entry')
        .map((li) => `${li.attributes('data-to') ?? li.attributes('data-value') ?? ''}:${li.attributes('data-label') ?? ''}`)

    const initialNavEl = wrapper.findAll('[data-testid="nav-menu"]')[0].element
    const initialItems = snapshotTopEntries()
    expect(initialItems).toContain('/dashboard:nav.dashboard')
    expect(initialItems).toContain('/keys:nav.apiKeys')
    expect(initialItems).toContain('/monitor:nav.channelStatus')
    expect(initialItems).toContain('/available-channels:nav.availableChannels')
    expect(initialItems).toContain('/purchase:billing.rechargeChannels.onlineTitle')
    expect(initialItems).not.toContain('/deposit:billing.rechargeChannels.usdtTitle')
    expect(initialItems).not.toContain('/redeem:billing.rechargeChannels.redeemTitle')
    expect(initialItems).toContain('/billing:connectHub.sidebar.viewBillingInvoices')
    expect(initialItems).toContain('/infinite-canvas:nav.infiniteCanvas')
    expect(initialItems).toContain('#group-connect:nav.connectGuide')
    expect(initialItems).toContain('/tickets:tickets.title')
    expect(initialItems).toContain('/affiliate:nav.affiliate')
    expect(initialItems).toContain('/profile:nav.profile')
    expect(initialItems).toContain('/security:nav.securityRecords')

    for (const nextPath of ['/billing', '/security', '/tickets', '/affiliate', '/purchase', '/deposit', '/redeem', '/profile', '/monitor']) {
      await router.push(nextPath)
      await flushPromises()
      expect(wrapper.findAll('[data-testid="nav-menu"]')[0].element).toBe(initialNavEl)
      expect(snapshotTopEntries()).toEqual(initialItems)
      expect(wrapper.find('[data-testid="sidebar-subpanel-back"]').exists()).toBe(false)
      expect(wrapper.findAll('[data-testid="nav-menu"]')[0].get('[data-value="#group-connect"]').attributes('data-expanded')).toBe('false')
    }

    // Navigating to /connect/* auto-expands #group-connect without wiping any daily links, and user can manually collapse it
    await router.push('/connect/claude-code')
    await flushPromises()
    const mainMenu = wrapper.findAll('[data-testid="nav-menu"]')[0]
    expect(mainMenu.get('[data-value="#group-connect"]').attributes('data-expanded')).toBe('true')
    expect(mainMenu.find('[data-to="/connect/claude-code"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/dashboard"]').exists()).toBe(true)
    await mainMenu.get('[data-value="#group-connect"]').trigger('click')
    await flushPromises()
    expect(mainMenu.get('[data-value="#group-connect"]').attributes('data-expanded')).toBe('false')
    wrapper.unmount()
  })

  it('#870: labels the user sidebar billing entry by invoice_enabled', async () => {
    const userBillingLabel = async () => {
      const { wrapper } = mountSidebar('/dashboard')
      await flushPromises()
      const label = wrapper.findAll('[data-testid="nav-menu"]')[0].get('[data-to="/billing"]').attributes('data-label')
      wrapper.unmount()
      return label
    }

    sidebarAppState.cachedPublicSettings = { ...sidebarAppState.cachedPublicSettings, invoice_enabled: false }
    expect(await userBillingLabel()).toBe('nav.billing')

    sidebarAppState.cachedPublicSettings = { ...sidebarAppState.cachedPublicSettings, invoice_enabled: true }
    expect(await userBillingLabel()).toBe('connectHub.sidebar.viewBillingInvoices')
  })

  it('surfaces user custom menu items directly on the user sidebar while hiding the legacy recharge slot', async () => {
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

describe('AppSidebar in-place collapsible admin navigation', () => {
  beforeEach(() => {
    sidebarAppState.sidebarCollapsed = false
    sidebarAppState.subsiteId = 0
    sidebarAppState.docUrl = ''
    sidebarAppState.backendModeEnabled = false
    sidebarAppState.publicSettingsLoaded = true
    sidebarAppState.cachedPublicSettings = {
      model_plaza_enabled: true,
      subsite_enabled: true,
      subsite_self_apply_enabled: false,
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

  it('renders always-visible Core links + 4 in-place collapsible module groups without user balance card', async () => {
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
    expect(labels).toEqual(['nav.adminSectionCore', 'nav.adminSectionModules'])

    // Core links (always visible) + 4 collapsible module triggers + custom admin menu
    expect(mainMenu.find('[data-to="/admin/dashboard"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/admin/users"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/admin/groups"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/admin/accounts"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/admin/usage"]').exists()).toBe(true)
    expect(mainMenu.get('[data-to="/admin/tickets"]').attributes('data-badge')).toBe('3')
    expect(mainMenu.find('[data-to="/admin/settings"]').exists()).toBe(true)
    expect(mainMenu.get('[data-value="/admin/ops-center"]').attributes('data-type')).toBe('trigger')
    expect(mainMenu.get('[data-value="/admin/commerce"]').attributes('data-type')).toBe('trigger')
    expect(mainMenu.get('[data-value="/admin/security-audit"]').attributes('data-type')).toBe('trigger')
    expect(mainMenu.get('[data-value="#admin-personal"]').attributes('data-type')).toBe('trigger')
    expect(mainMenu.get('[data-value="#admin-personal"]').attributes('data-badge')).toBe('3')
    expect(mainMenu.find('[data-to="/custom/ops-runbook"]').exists()).toBe(true)

    // Secondary module children start collapsed on /admin/dashboard
    expect(mainMenu.find('[data-to="/keys"]').exists()).toBe(false)
    expect(mainMenu.find('[data-to="/admin/orders"]').exists()).toBe(false)
    expect(mainMenu.find('[data-to="/admin/prompt-audit"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('expands each Admin module group in place while keeping Core links visible (zero L2 wipeout)', async () => {
    const { wrapper } = mountSidebar('/admin/dashboard')
    await flushPromises()
    const mainMenu = wrapper.findAll('[data-testid="nav-menu"]')[0]

    // 1. Operations Center accordion
    await mainMenu.get('[data-value="/admin/ops-center"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="sidebar-subpanel-back"]').exists()).toBe(false)
    expect(mainMenu.find('[data-to="/admin/dashboard"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/admin/settings"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/admin/ops-center"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/admin/account-ops"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/admin/channels/pricing"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/admin/proxies"]').exists()).toBe(true)

    // 2. Commerce accordion
    await mainMenu.get('[data-value="/admin/commerce"]').trigger('click')
    await flushPromises()
    expect(mainMenu.find('[data-to="/admin/dashboard"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/admin/orders/dashboard"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/admin/orders"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/admin/orders/plans"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/admin/orders/invoices"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/admin/crypto"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/admin/redeem"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/admin/promo-codes"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/admin/subscriptions"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/admin/affiliates/invites"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/admin/affiliates/rebates"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/admin/affiliates/transfers"]').exists()).toBe(true)

    // 3. Security & Governance accordion
    await mainMenu.get('[data-value="/admin/security-audit"]').trigger('click')
    await flushPromises()
    expect(mainMenu.find('[data-to="/admin/dashboard"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/admin/risk-control"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/admin/ip-risk"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/admin/ip-audit"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/admin/prompt-audit"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/admin/security-penalties"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/admin/subsites"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/admin/teams"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/admin/announcements"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/admin/audit-logs"]').exists()).toBe(true)

    // 4. My Account accordion
    await mainMenu.get('[data-value="#admin-personal"]').trigger('click')
    await flushPromises()
    expect(mainMenu.find('[data-to="/admin/dashboard"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/keys"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/usage"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/connect/cc-switch"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/connect/magpie"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/purchase"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/deposit"]').exists()).toBe(false)
    expect(mainMenu.find('[data-to="/redeem"]').exists()).toBe(false)
    expect(mainMenu.find('[data-to="/billing"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/orders"]').exists()).toBe(false)
    expect(mainMenu.find('[data-to="/tickets"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/profile"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/security"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('#870: hides the invoice review entry while invoice_enabled is off and keeps the other order entries', async () => {
    sidebarAppState.cachedPublicSettings = { ...sidebarAppState.cachedPublicSettings, invoice_enabled: false }
    const { wrapper } = mountSidebar('/admin/dashboard')
    await flushPromises()

    const mainMenu = wrapper.findAll('[data-testid="nav-menu"]')[0]
    await mainMenu.get('[data-value="/admin/commerce"]').trigger('click')
    await flushPromises()
    expect(mainMenu.find('[data-to="/admin/orders/invoices"]').exists()).toBe(false)
    expect(mainMenu.find('[data-to="/admin/orders/dashboard"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/admin/orders"]').exists()).toBe(true)
    expect(mainMenu.find('[data-to="/admin/orders/plans"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('auto-expands the matching Admin group on deep links while preserving Core links and exact /admin/orders active state', async () => {
    const { wrapper, router } = mountSidebar()
    await router.push('/admin/orders/invoices')
    await router.isReady()
    await flushPromises()

    const mainMenu = wrapper.findAll('[data-testid="nav-menu"]')[0]
    expect(wrapper.find('[data-testid="sidebar-subpanel-back"]').exists()).toBe(false)
    expect(mainMenu.find('[data-to="/admin/dashboard"]').exists()).toBe(true)
    expect(mainMenu.get('[data-value="/admin/commerce"]').attributes('data-expanded')).toBe('true')
    expect(mainMenu.get('[data-to="/admin/orders/invoices"]').attributes('data-active')).toBe('true')
    expect(mainMenu.get('[data-to="/admin/orders"]').attributes('data-active')).toBe('false')

    await router.push('/admin/account-ops/channels')
    await flushPromises()
    expect(mainMenu.get('[data-value="/admin/ops-center"]').attributes('data-expanded')).toBe('true')
    expect(mainMenu.get('[data-to="/admin/account-ops"]').attributes('data-active')).toBe('true')

    await router.push('/admin/prompt-audit')
    await flushPromises()
    expect(mainMenu.get('[data-value="/admin/security-audit"]').attributes('data-expanded')).toBe('true')

    await router.push('/keys')
    await flushPromises()
    expect(mainMenu.get('[data-value="#admin-personal"]').attributes('data-expanded')).toBe('true')
    wrapper.unmount()
  })

  it('restricts admin observers strictly to /admin/usage with zero collapsible modules', async () => {
    sidebarAuthState.isAdminObserver = true
    const { wrapper } = mountSidebar('/admin/usage')
    await flushPromises()

    expect(wrapper.find('[data-testid="sidebar-subpanel-back"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="sidebar-balance-card"]').exists()).toBe(false)
    const entries = wrapper.findAll('[data-testid="nav-menu"]')[0].findAll('.nav-entry')
    expect(entries.map((el) => el.attributes('data-to'))).toEqual(['/admin/usage'])
    expect(wrapper.find('[data-type="trigger"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('respects feature flags inside Admin collapsible modules (payment, affiliate, riskControl)', async () => {
    sidebarAppState.cachedPublicSettings = {
      model_plaza_enabled: true,
      subsite_enabled: true,
      subsite_self_apply_enabled: false,
      affiliate_enabled: false,
      risk_control_enabled: false,
      custom_menu_items: [],
    }
    sidebarAdminSettingsState.paymentEnabled = false
    const { wrapper } = mountSidebar('/admin/dashboard')
    await flushPromises()
    const mainMenu = wrapper.findAll('[data-testid="nav-menu"]')[0]

    await mainMenu.get('[data-value="/admin/ops-center"]').trigger('click')
    await flushPromises()
    expect(mainMenu.find('[data-to="/admin/proxies"]').exists()).toBe(true)

    await mainMenu.get('[data-value="/admin/commerce"]').trigger('click')
    await flushPromises()
    expect(mainMenu.find('[data-to="/admin/orders"]').exists()).toBe(false)
    expect(mainMenu.find('[data-to="/admin/affiliates/invites"]').exists()).toBe(false)
    expect(mainMenu.find('[data-to="/admin/crypto"]').exists()).toBe(true)

    await mainMenu.get('[data-value="/admin/security-audit"]').trigger('click')
    await flushPromises()
    expect(mainMenu.find('[data-to="/admin/risk-control"]').exists()).toBe(false)
    expect(mainMenu.find('[data-to="/admin/prompt-audit"]').exists()).toBe(false)
    expect(mainMenu.find('[data-to="/admin/subsites"]').exists()).toBe(true)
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
    expect(simpleMenu.find('[data-value="/admin/commerce"]').exists()).toBe(false)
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

  it('renders real monochrome brand SVGs for all 6 connect guide entries inside #group-connect in expanded and collapsed user modes', async () => {
    sidebarAuthState.isAdmin = false
    sidebarAuthState.isAdminObserver = false
    sidebarAuthState.isSimpleMode = false
    sidebarAuthState.user = { id: 900001, role: 'user', email: 'u@example.test', username: 'u' }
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
      if (!collapsed) {
        expect(mainMenu.get('[data-value="#group-connect"]').attributes('data-expanded')).toBe('false')
        await mainMenu.get('[data-value="#group-connect"]').trigger('click')
        await flushPromises()
      }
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

    // 2. Admin Security & Governance module also hides /admin/subsites when subsite_enabled is false.
    sidebarAuthState.isAdmin = true
    sidebarAuthState.user = { id: 1, role: 'admin', email: 'admin@example.test', username: 'admin' }
    const { wrapper: adminWrapper } = mountSidebar('/admin/dashboard')
    await flushPromises()
    const adminMenu = adminWrapper.findAll('[data-testid="nav-menu"]')[0]
    await adminMenu.get('[data-value="/admin/security-audit"]').trigger('click')
    await flushPromises()
    expect(adminMenu.find('[data-to="/admin/subsites"]').exists()).toBe(false)
    expect(adminMenu.find('[data-to="/admin/teams"]').exists()).toBe(true)
    adminWrapper.unmount()
  })

  it('hides AI tool entries when ai_tools_enabled is false while keeping teams controlled by teams_enabled', async () => {
    sidebarAuthState.isAdmin = false
    sidebarAuthState.isAdminObserver = false
    sidebarAuthState.isSimpleMode = false
    sidebarAuthState.user = { id: 900201, role: 'user', email: 'u@example.test', username: 'u' }
    sidebarAppState.cachedPublicSettings = {
      model_plaza_enabled: true,
      ai_tools_enabled: false,
      teams_enabled: true,
      custom_menu_items: [],
    }

    const { wrapper: withTeams } = mountSidebar('/dashboard')
    await flushPromises()
    expect(withTeams.find('[data-to="/infinite-canvas"]').exists()).toBe(false)
    expect(withTeams.find('[data-to="/batch-image"]').exists()).toBe(false)
    expect(withTeams.find('[data-to="/teams"]').exists()).toBe(true)
    withTeams.unmount()

    sidebarAppState.cachedPublicSettings = {
      model_plaza_enabled: true,
      ai_tools_enabled: false,
      teams_enabled: false,
      custom_menu_items: [],
    }
    const { wrapper: withoutTeams } = mountSidebar('/dashboard')
    await flushPromises()
    expect(withoutTeams.find('[data-to="/infinite-canvas"]').exists()).toBe(false)
    expect(withoutTeams.find('[data-to="/batch-image"]').exists()).toBe(false)
    expect(withoutTeams.find('[data-to="/teams"]').exists()).toBe(false)
    expect(withoutTeams.find('[data-value="#section-tools"]').exists()).toBe(false)
    withoutTeams.unmount()
  })

  it('omits top-left console logo images in expanded and collapsed states while keeping home link and site title', async () => {
    sidebarAuthState.isAdmin = false
    sidebarAuthState.isAdminObserver = false
    sidebarAuthState.isSubsiteUser = false
    sidebarAuthState.user = { id: 900201, role: 'user', email: 'u@example.test', username: 'u' }
    sidebarAppState.sidebarCollapsed = false
    sidebarAppState.subsiteId = 0
    sidebarAppState.siteName = 'Acme Console'
    sidebarAppState.siteLogo = 'https://cdn.example.test/logo.png'
    const { wrapper: expanded } = mountSidebar('/dashboard')
    await flushPromises()
    expect(expanded.find('.sidebar-logo').exists()).toBe(false)
    expect(expanded.find('.sidebar-brand img').exists()).toBe(false)
    const expandedHome = expanded.get('.sidebar-brand-link')
    expect(expandedHome.attributes('href')).toBe('/dashboard')
    expect(expanded.get('.sidebar-brand-title').text()).toBe('Acme Console')
    expect(expanded.find('[data-testid="sidebar-version-badge"]').exists()).toBe(false)
    expanded.unmount()

    sidebarAppState.sidebarCollapsed = true
    const { wrapper: collapsed } = mountSidebar('/dashboard')
    await flushPromises()
    expect(collapsed.find('.sidebar-logo').exists()).toBe(false)
    expect(collapsed.find('.sidebar-brand img').exists()).toBe(false)
    expect(collapsed.find('.sidebar-brand-title').exists()).toBe(false)
    const collapsedHome = collapsed.get('.sidebar-brand-home-link')
    expect(collapsedHome.classes()).toContain('sidebar-brand-link')
    expect(collapsedHome.attributes('href')).toBe('/dashboard')
    expect(collapsedHome.attributes('aria-label')).toBe('Acme Console')
    expect(collapsedHome.get('.sidebar-brand-monogram').text()).toBe('A')
    collapsed.unmount()

    // Admin collapsed rail also omits logo and points to /admin/dashboard
    sidebarAuthState.isAdmin = true
    sidebarAuthState.user = { id: 1, role: 'admin', email: 'admin@example.test', username: 'admin' }
    const { wrapper: adminCollapsed } = mountSidebar('/admin/dashboard')
    await flushPromises()
    expect(adminCollapsed.find('.sidebar-logo').exists()).toBe(false)
    expect(adminCollapsed.find('.sidebar-brand img').exists()).toBe(false)
    expect(adminCollapsed.get('.sidebar-brand-home-link').attributes('href')).toBe('/admin/dashboard')
    adminCollapsed.unmount()
  })

  it('lazy-loads SVG sanitizer only when a menu item has icon_svg and strips malicious SVG scripts', async () => {
    sidebarAuthState.isAdmin = false
    sidebarAuthState.isAdminObserver = false
    sidebarAuthState.isSubsiteUser = false
    sidebarAuthState.user = { id: 900202, role: 'user', email: 'svg@example.test', username: 'svg' }
    sidebarAppState.sidebarCollapsed = false
    sidebarAppState.subsiteId = 0
    sidebarAppState.cachedPublicSettings = {
      model_plaza_enabled: true,
      custom_menu_items: [
        {
          id: 'custom-svg-item',
          label: 'Custom SVG',
          icon_svg: '<svg viewBox="0 0 16 16"><script>alert(1)</script><circle cx="8" cy="8" r="6" /></svg>',
          url: 'https://custom.example.test',
          visibility: 'user',
          sort_order: 0,
        },
      ],
    }

    const { wrapper } = mountSidebar('/dashboard')
    // Before dynamic import settles, v-html must stay strictly gated (no raw SVG or script in DOM)
    expect(wrapper.find('[data-to="/custom/custom-svg-item"] .sidebar-svg-icon script').exists()).toBe(false)
    expect(wrapper.html()).not.toContain('alert(1)')

    await vi.waitFor(() => {
      expect(wrapper.find('[data-to="/custom/custom-svg-item"] .sidebar-svg-icon svg').exists()).toBe(true)
    })

    const svgIcon = wrapper.find('[data-to="/custom/custom-svg-item"] .sidebar-svg-icon')
    expect(svgIcon.exists()).toBe(true)
    expect(svgIcon.find('svg').exists()).toBe(true)
    expect(svgIcon.find('circle').exists()).toBe(true)
    expect(svgIcon.find('script').exists()).toBe(false)
    expect(svgIcon.html()).not.toContain('alert(1)')
    wrapper.unmount()
  })

  it('defines distinct three-step depth for light active pills while preserving dark matte-carbon active styling', () => {
    // Light mode active pill: elevated white surface, crisp shadow/ring, primary accent bar & icon, mirrored to mobile drawer
    expect(componentSource).toContain("html:not(.dark) .console-sidebar [data-slot='link'][aria-current='page']")
    expect(componentSource).toContain("html:not(.dark) .console-sidebar-drawer [data-slot='link'][aria-current='page']")
    expect(componentSource).toContain('background-color: var(--signal-nav-active, #ffffff) !important;')
    expect(componentSource).toContain("html:not(.dark) .console-sidebar:not([data-collapsed='true']) [data-slot='link'][aria-current='page']::after")
    expect(componentSource).toContain('color: var(--ui-primary) !important;')

    // Hover feedback stays gated behind fine-pointer hover capability
    expect(componentSource).toMatch(/@media \(hover: hover\) and \(pointer: fine\)[\s\S]*?:not\(\[aria-current='page'\]\):not\(\[data-active\]\):hover/)

    // Dark mode preserves matte-carbon elevated pill and highlighted icon
    expect(componentSource).toContain("html.dark .console-sidebar [data-slot='link'][aria-current='page']")
    expect(componentSource).toContain('box-shadow: inset 0 1px 0 rgb(255 255 255 / 0.055), inset 0 0 0 1px rgb(255 255 255 / 0.05);')
  })

  it('shows the sidebar version pill strictly to main-site admins in expanded state and hides it from users, subsites, and collapsed rail', async () => {
    sidebarAppState.siteName = 'Sixoner.ai'
    sidebarAppState.siteVersion = '2.5.70'
    sidebarAppState.subsiteId = 0
    sidebarAppState.sidebarCollapsed = false
    sidebarAppState.cachedPublicSettings = {
      model_plaza_enabled: true,
      subsite_enabled: true,
      custom_menu_items: [],
      version: '2.5.70',
    }

    // 1. Main-site admin expanded: renders formatted version pill
    sidebarAuthState.isAdmin = true
    sidebarAuthState.isAdminObserver = false
    sidebarAuthState.isSubsiteUser = false
    sidebarAuthState.ownsSubsite = false
    sidebarAuthState.user = { id: 1, role: 'admin', email: 'admin@example.test', username: 'admin' }
    const { wrapper: adminExpanded } = mountSidebar('/admin/dashboard')
    await flushPromises()
    expect(adminExpanded.get('[data-testid="sidebar-version-badge"]').text()).toBe('v2.5.70')
    adminExpanded.unmount()

    // 2. Main-site admin collapsed: hides body pill, keeps tooltip on monogram
    sidebarAppState.sidebarCollapsed = true
    const { wrapper: adminCollapsed } = mountSidebar('/admin/dashboard')
    await flushPromises()
    expect(adminCollapsed.find('[data-testid="sidebar-version-badge"]').exists()).toBe(false)
    expect(adminCollapsed.get('.sidebar-brand-home-link').attributes('title')).toBe('Sixoner.ai (v2.5.70)')
    adminCollapsed.unmount()

    // 3. Regular user (and subsite owner) expanded: zero version in DOM
    sidebarAppState.sidebarCollapsed = false
    sidebarAuthState.isAdmin = false
    sidebarAuthState.ownsSubsite = true
    sidebarAuthState.user = { id: 900301, role: 'user', email: 'owner@example.test', username: 'owner' }
    const { wrapper: userExpanded } = mountSidebar('/dashboard')
    await flushPromises()
    expect(userExpanded.find('[data-testid="sidebar-version-badge"]').exists()).toBe(false)
    expect(userExpanded.get('.sidebar-brand').text()).not.toContain('2.5.70')
    userExpanded.unmount()

    // 4. Subsite mode (tenant-isolated host or subsite user): zero version even if role were admin
    sidebarAuthState.isAdmin = true
    sidebarAppState.subsiteId = 12
    sidebarAppState.cachedPublicSettings = {
      ...sidebarAppState.cachedPublicSettings,
      tenant_isolated: true,
      subsite_id: 12,
    }
    const { wrapper: subsiteHost } = mountSidebar('/admin/dashboard')
    await flushPromises()
    expect(subsiteHost.find('[data-testid="sidebar-version-badge"]').exists()).toBe(false)
    expect(subsiteHost.get('.sidebar-brand').text()).not.toContain('2.5.70')
    subsiteHost.unmount()

    sidebarAppState.subsiteId = 0
    sidebarAppState.cachedPublicSettings = {
      ...sidebarAppState.cachedPublicSettings,
      tenant_isolated: false,
      subsite_id: 0,
    }
    sidebarAuthState.isSubsiteUser = true
    const { wrapper: subsiteUser } = mountSidebar('/dashboard')
    await flushPromises()
    expect(subsiteUser.find('[data-testid="sidebar-version-badge"]').exists()).toBe(false)
    expect(subsiteUser.get('.sidebar-brand').text()).not.toContain('2.5.70')
    subsiteUser.unmount()

    // 5. Read-only admin observer: zero version in DOM
    sidebarAuthState.isSubsiteUser = false
    sidebarAuthState.isAdmin = true
    sidebarAuthState.isAdminObserver = true
    sidebarAuthState.user = { id: 2, role: 'admin', email: 'observer@example.test', username: 'observer' }
    const { wrapper: adminObserver } = mountSidebar('/admin/usage')
    await flushPromises()
    expect(adminObserver.find('[data-testid="sidebar-version-badge"]').exists()).toBe(false)
    expect(adminObserver.get('.sidebar-brand').text()).not.toContain('2.5.70')
    adminObserver.unmount()

    // 6. Fail-closed before publicSettingsLoaded resolves (prevents subsite pre-load flash)
    sidebarAuthState.isAdminObserver = false
    sidebarAuthState.user = { id: 1, role: 'admin', email: 'admin@example.test', username: 'admin' }
    sidebarAppState.publicSettingsLoaded = false
    const { wrapper: preLoad } = mountSidebar('/admin/dashboard')
    await flushPromises()
    expect(preLoad.find('[data-testid="sidebar-version-badge"]').exists()).toBe(false)
    expect(preLoad.get('.sidebar-brand').text()).not.toContain('2.5.70')
    preLoad.unmount()
  })
})
