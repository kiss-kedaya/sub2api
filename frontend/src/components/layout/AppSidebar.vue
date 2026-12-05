<template>
  <!-- UDashboardSidebar: a fixed 16rem desktop rail (the main sidebar's reading width),
       collapsible to a 4rem rail, and a slideover on phones. -->
  <UDashboardSidebar
    id="console"
    v-model:open="mobileOpen"
    v-model:collapsed="sidebarCollapsed"
    collapsible
    class="console-sidebar bg-(--app-sidebar-bg)"
    :ui="{
      body: 'min-h-0 overflow-visible',
      footer: 'sidebar-footer lg:border-t lg:border-default',
      content: 'console-sidebar-drawer w-[80vw] max-w-[18.5rem] sm:w-80 sm:max-w-80'
    }"
  >
    <!-- Header (TeamsMenu in the template): logo, site name and version. -->
    <template #header="{ collapsed }">
      <div class="sidebar-brand" :class="{ 'sidebar-brand--collapsed': collapsed }">
        <router-link :to="homePath" class="sidebar-brand-link" :title="siteName" @click="closeMobile">
          <span class="sidebar-logo">
            <img v-if="settingsLoaded" :src="siteLogo || '/logo.svg'" alt="Logo" class="size-full object-contain" />
          </span>
        </router-link>
        <div v-if="!collapsed" class="sidebar-brand-meta">
          <router-link :to="homePath" class="sidebar-brand-title-link" :title="siteName" @click="closeMobile">
            <span class="sidebar-brand-title">{{ siteName }}</span>
          </router-link>
          <VersionBadge v-if="!isSubsite" class="sidebar-version" :version="siteVersion" />
        </div>
      </div>
    </template>

    <template #default="{ collapsed }">
      <!-- Fixed-height top slot (exact h-9 shrink-0) so swapping Search <-> Back never jitters the content below. -->
      <div v-if="!collapsed" class="sidebar-top-slot flex h-9 shrink-0 items-center">
        <button
          v-if="activeSubPanel"
          key="back"
          type="button"
          data-testid="sidebar-subpanel-back"
          class="sidebar-subpanel-enter sidebar-subpanel-back flex h-9 w-full items-center gap-2 rounded-xl border border-transparent px-2.5 text-[13px] font-medium text-muted transition-colors hover:border-default/70 hover:bg-elevated/80 hover:text-highlighted focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
          @click="backToMainSidebar"
        >
          <UIcon name="i-lucide-arrow-left" class="size-4 shrink-0" aria-hidden="true" />
          <span class="truncate">{{ t('connectHub.sidebar.backToMain') }}</span>
          <span
            v-if="activeSubPanelTitle"
            data-testid="sidebar-subpanel-title"
            class="ml-auto max-w-[9.5rem] truncate rounded-md border border-default/80 bg-elevated/80 px-2 py-0.5 text-[11px] font-medium leading-4 text-toned"
          >
            {{ activeSubPanelTitle }}
          </span>
        </button>
        <div v-else key="search" class="sidebar-subpanel-enter sidebar-subpanel-enter--back w-full">
          <UDashboardSearchButton
            :collapsed="false"
            tooltip
            class="console-search-trigger h-9 w-full bg-transparent ring-default"
          />
        </div>
      </div>
      <UDashboardSearchButton
        v-else
        collapsed
        tooltip
        class="console-search-trigger shrink-0 bg-transparent ring-default"
      />

      <!-- Fixed compact balance + today-used card (with live sync breathing ring) & Recharge + Usage links. -->
      <div
        v-if="!collapsed && showSidebarBalanceCard"
        data-testid="sidebar-balance-card"
        class="sidebar-balance-wrap shrink-0 space-y-1.5 border-b border-default/60 pb-2"
      >
        <div
          class="sidebar-balance-card relative rounded-xl border bg-default transition-colors"
          :class="isActive('/billing') || isActive('/orders') ? 'border-accented' : 'border-default'"
          :data-sync="balanceSync"
          :aria-busy="balanceSync === 'loading'"
          :style="{ '--balance-flash': `${FLASH_CYCLE_MS}ms` }"
        >
          <router-link
            to="/billing"
            data-testid="sidebar-balance-link"
            class="block overflow-hidden rounded-[inherit] px-3 py-2.5 transition-colors hover:bg-elevated/60 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
            @click="handleBalanceCardClick"
          >
            <div class="flex min-w-0 items-center justify-between gap-2 text-[12.5px] leading-5">
              <span class="min-w-0 truncate text-muted">{{ t('connectHub.sidebar.balanceLabel') }}</span>
              <span
                class="shrink-0 font-mono font-semibold tabular-nums"
                :class="sidebarBalance <= 0 ? 'text-warning' : 'text-highlighted'"
                data-testid="sidebar-balance-value"
              >
                {{ sidebarFormattedBalance }}
              </span>
            </div>
            <div class="mt-1 flex min-w-0 items-center justify-between gap-2 text-[12.5px] leading-5">
              <span class="min-w-0 truncate text-muted">{{ t('connectHub.sidebar.todayUsedLabel') }}</span>
              <span class="shrink-0 font-mono font-semibold tabular-nums text-highlighted" data-testid="sidebar-today-used-value">
                {{ sidebarFormattedTodayUsed }}
              </span>
            </div>
            <div v-if="sidebarFrozenBalance > 0" class="mt-1 flex min-w-0 items-center justify-between gap-2 text-[12px] leading-5">
              <span class="min-w-0 truncate text-muted">{{ t('connectHub.sidebar.frozenLabel') }}</span>
              <span class="shrink-0 font-mono font-medium tabular-nums text-warning">{{ formatSidebarMoney(sidebarFrozenBalance) }}</span>
            </div>
            <div v-else-if="sidebarBonusBalance > 0" class="mt-1 flex min-w-0 items-center justify-between gap-2 text-[12px] leading-5">
              <span class="min-w-0 truncate text-muted">{{ t('connectHub.sidebar.bonusLabel') }}</span>
              <span class="shrink-0 font-mono font-medium tabular-nums text-success">{{ formatSidebarMoney(sidebarBonusBalance) }}</span>
            </div>
          </router-link>
        </div>

        <!-- Quick actions under balance: L1 Recharge (-> unified Billing & Account L2 + /billing) + Usage.
             Inside the unified L2 'account' panel, the expanded "充值方式" group below replaces the single
             Recharge button so /purchase is never duplicated and active states never double-highlight. -->
        <div class="space-y-0.5">
          <button
            v-if="activeSubPanel !== 'account' && sidebarRechargePath"
            type="button"
            data-testid="sidebar-quick-recharge"
            class="flex min-h-9 w-full min-w-0 items-center justify-between gap-2 rounded-full px-3 text-[13.5px] font-medium transition-colors focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
            :class="isRechargeRouteActive
              ? 'bg-elevated text-highlighted ring-1 ring-inset ring-default'
              : 'bg-elevated/75 text-highlighted hover:bg-elevated'"
            @click="handleQuickRechargeClick"
          >
            <span class="flex min-w-0 items-center gap-2.5">
              <UIcon name="i-lucide-circle-dollar-sign" class="size-4 shrink-0 text-toned" aria-hidden="true" />
              <span class="min-w-0 truncate">{{ t('connectHub.sidebar.recharge') }}</span>
            </span>
            <UIcon name="i-lucide-chevron-right" class="size-3.5 shrink-0 text-dimmed" aria-hidden="true" />
          </button>

          <router-link
            to="/usage"
            data-testid="sidebar-quick-usage"
            class="flex min-h-9 w-full min-w-0 items-center gap-2.5 rounded-xl px-3 text-[13.5px] font-medium transition-colors focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
            :class="isActive('/usage')
              ? 'bg-elevated text-highlighted'
              : 'text-muted hover:bg-elevated/60 hover:text-highlighted'"
            @click="closeMobile"
          >
            <UIcon name="i-lucide-chart-line" class="size-4 shrink-0" aria-hidden="true" />
            <span class="min-w-0 truncate">{{ t('connectHub.sidebar.usage') }}</span>
          </router-link>
        </div>
      </div>

      <!-- The links scroll on their own; the bottom group stays in view. -->
      <nav ref="sidebarNavRef" class="sidebar-nav scrollbar-hide" :aria-label="t('common.toggleMenu')">
        <div
          v-if="mainNavItems.length"
          :key="activeSubPanel || 'l1'"
          class="sidebar-subpanel-enter min-w-0"
          :class="{ 'sidebar-subpanel-enter--back': subPanelDirection === 'back' }"
        >
          <UNavigationMenu
            v-model="expandedGroups"
            :items="toMenuItems(mainNavItems, collapsed)"
            :collapsed="collapsed"
            orientation="vertical"
            tooltip
            :popover="{ mode: 'click' }"
          >
            <!-- Leading icon: custom admin SVG, real monochrome brand SVG, or lucide icon. -->
            <template #item-leading="{ item, active, ui }">
              <span
                v-if="item.iconSvg"
                data-slot="linkLeadingIcon"
                class="sidebar-svg-icon"
                :class="ui.linkLeadingIcon({ active })"
                v-html="sanitizeSvg(String(item.iconSvg))"
              ></span>
              <AgentBrandIcon
                v-else-if="item.brandIcon"
                :icon-key="String(item.brandIcon)"
                size="inherit"
                inherit-color
                data-slot="linkLeadingIcon"
                :class="ui.linkLeadingIcon({ active, disabled: !!item.disabled })"
              />
              <UIcon
                v-else-if="item.icon"
                :name="item.icon"
                data-slot="linkLeadingIcon"
                :class="ui.linkLeadingIcon({ active, disabled: !!item.disabled })"
              />
            </template>

            <!-- Collapsed rail: a group opens its children (with tier headers) beside the rail. -->
            <template #item-content="{ item, close, ui }">
              <ul data-slot="childList" :class="ui.childList({ class: 'console-flyout-list' })">
                <li data-slot="childLabel" :class="ui.childLabel()">{{ item.label }}</li>
                <template v-for="row in flyoutRows(item)" :key="row.key">
                  <li v-if="row.section" data-slot="childLabel" :class="ui.childLabel({ class: 'sidebar-flyout-section' })">{{ row.label }}</li>
                  <li v-else data-slot="childItem" :class="ui.childItem()">
                    <ULink
                      :to="row.path"
                      :active="row.active"
                      raw
                      data-slot="childLink"
                      :class="ui.childLink({ active: row.active })"
                      @click="onFlyoutSelect(row.path, close)"
                    >
                      <span data-slot="childLinkLabel" :class="ui.childLinkLabel()">{{ row.label }}</span>
                    </ULink>
                  </li>
                </template>
              </ul>
            </template>
          </UNavigationMenu>
        </div>
      </nav>

      <!-- Bottom group: subscription status, docs and model plaza. -->
      <div class="sidebar-secondary">
        <div v-if="showSubscriptions" class="sidebar-subscriptions" :class="{ 'sidebar-subscriptions--collapsed': collapsed }">
          <SubscriptionProgressMini />
          <span v-if="!collapsed" class="sidebar-subscriptions-label" aria-hidden="true">{{ t('nav.mySubscriptions') }}</span>
        </div>
        <UNavigationMenu
          v-if="secondaryNavItems.length"
          :items="secondaryNavItems"
          :collapsed="collapsed"
          orientation="vertical"
          tooltip
        />
      </div>
    </template>

    <!-- Footer: the user menu (account, theme, language, logout). -->
    <template #footer="{ collapsed }">
      <UserMenu v-if="authStore.user" variant="sidebar" :collapsed="collapsed" />
    </template>
  </UDashboardSidebar>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import type { NavigationMenuItem } from '@nuxt/ui'
import { useAdminSettingsStore, useAppStore, useAuthStore, useOnboardingStore, useSubscriptionStore, useTeamsStore } from '@/stores'
import { useTicketNotificationStore, type TicketScope } from '@/stores/ticketNotifications'
import VersionBadge from '@/components/common/VersionBadge.vue'
import SubscriptionProgressMini from '@/components/common/SubscriptionProgressMini.vue'
import AgentBrandIcon from '@/components/docs/AgentBrandIcon.vue'
import { sanitizeSvg } from '@/utils/sanitize'
import { sanitizeUrl } from '@/utils/url'
import { isExternalDocsUrl, INTERNAL_DOCS_URL, resolveDocsUrl } from '@/utils/docsUrl'
import { resolveSiteDisplayName } from '@/utils/siteBrand'
import { LEGACY_RECHARGE_CENTER_MENU_ID } from '@/utils/rechargeCenter'
import { FeatureFlags, isFeatureFlagEnabled, makeSidebarFlag } from '@/utils/featureFlags'
import { useBatchImageAccess } from '@/composables/useBatchImageAccess'
import { useSubsiteOwnerAccess } from '@/composables/useSubsiteOwnerAccess'
import { useSubsiteApplicationAccess } from '@/composables/useSubsiteApplicationAccess'
import { resetTodaySpendCache, useTodaySpendSummary } from '@/composables/useTodaySpendSummary'
import { FLASH_CYCLE_MS, useBalanceSyncIndicator } from '@/composables/useBalanceSyncIndicator'
import { SIDEBAR_TOUR_ANCHORS, SIDEBAR_TOUR_SELECTORS } from '@/components/Guide/anchors'
import UserMenu from './UserMenu.vue'
import { applyFeatureFlags, isOperationsPageActive, useOperationsNavigation } from '@/components/admin/operations/opsNavigation'

type UserSidebarSubPanel = 'tools' | 'account'
type AdminSidebarSubPanel = 'admin-ops' | 'admin-commerce' | 'admin-security' | 'admin-personal'
type SidebarSubPanel = UserSidebarSubPanel | AdminSidebarSubPanel

function isAdminSubPanel(panel: SidebarSubPanel): panel is AdminSidebarSubPanel {
  return panel.startsWith('admin-')
}

interface NavItem {
  path: string
  label: string
  /** Iconify name (lucide set, bundled at build time). */
  icon?: string
  /** Real monochrome brand icon key rendered via AgentBrandIcon. */
  brandIcon?: string
  /** Admin-uploaded custom menu icon, sanitized before rendering. */
  iconSvg?: string
  hideInSimpleMode?: boolean
  children?: NavItem[]
  active?: boolean
  /**
   * Section header rendered inside an expanded group. The item does not
   * navigate; `path` is only a stable key.
   */
  section?: boolean
  /**
   * When true, the parent item only toggles the expand/collapse state and
   * does NOT navigate to its `path`. The `path` is purely a stable key.
   */
  expandOnly?: boolean
  /** When set, clicking switches the regular-user sidebar into this focused Level-2 sub-panel. */
  subPanel?: SidebarSubPanel
  /** Optional badge override for sub-panel entry triggers. */
  customBadge?: NavigationMenuItem['badge']
  /**
   * 可选的功能开关 getter。返回 false 时菜单项被隐藏；返回 undefined/true 时显示。
   * 宽容策略（undefined → 显示）避免 public settings 未加载完成时菜单闪烁消失。
   * Getter 里访问的 reactive 来源（store / composable）会被 computed 自动追踪，
   * 开关切换时菜单自动更新。
   */
  featureFlag?: () => boolean | undefined
}

const { t } = useI18n()

const route = useRoute()
const router = useRouter()
const appStore = useAppStore()
const authStore = useAuthStore()
const onboardingStore = useOnboardingStore()
const adminSettingsStore = useAdminSettingsStore()
const subscriptionStore = useSubscriptionStore()
const teamsStore = useTeamsStore()
const ticketStore = useTicketNotificationStore()
const { canUseBatchImage, refreshBatchImageAccess } = useBatchImageAccess()
const { ownsSubsite, refreshSubsiteOwnerAccess } = useSubsiteOwnerAccess()
const { subsiteAppPending, subsiteAppOwns, refreshSubsiteApplicationAccess } = useSubsiteApplicationAccess()
const { todayCost, todayCostUserId, refreshTodaySpend } = useTodaySpendSummary()
const balanceSync = useBalanceSyncIndicator(() => authStore.userSyncState ?? 'fresh')

// The store stays the source of truth (UDashboardGroup persists the collapsed state too).
const sidebarCollapsed = computed({
  get: () => appStore.sidebarCollapsed,
  set: (value: boolean) => appStore.setSidebarCollapsed(value)
})
const mobileOpen = computed({
  get: () => appStore.mobileOpen,
  set: (value: boolean) => appStore.setMobileOpen(value)
})
const isAdmin = computed(() => authStore.isAdmin)
const sidebarNavRef = ref<HTMLElement | null>(null)

const homePath = computed(() => authStore.isAdminObserver ? '/admin/usage' : isAdmin.value ? '/admin/dashboard' : '/dashboard')

// Site settings from appStore (cached, no flicker)
const isSubsite = computed(() => Boolean(appStore.isSubsite || (appStore.subsiteId ?? 0) > 0))
const siteName = computed(() =>
  resolveSiteDisplayName(appStore.cachedPublicSettings?.site_name || appStore.siteName, {
    isSubsite: isSubsite.value,
    subsiteDomain: appStore.subsiteDomain
  })
)
const siteLogo = computed(() => sanitizeUrl(appStore.siteLogo || '', { allowRelative: true, allowDataUrl: true }))
const siteVersion = computed(() => appStore.siteVersion)
const settingsLoaded = computed(() => appStore.publicSettingsLoaded)
const showSubscriptions = computed(() => !!authStore.user && subscriptionStore.hasActiveSubscriptions)

// Public-settings flags go through the registry in utils/featureFlags.ts,
// which handles the opt-in vs opt-out fallback when settings haven't loaded
// yet. Admin-only flags (not in public settings) stay inline below.
const flagChannelMonitor = makeSidebarFlag(FeatureFlags.channelMonitor)
const flagPayment = makeSidebarFlag(FeatureFlags.payment)
const flagCrypto = makeSidebarFlag(FeatureFlags.crypto)
const flagAvailableChannels = makeSidebarFlag(FeatureFlags.availableChannels)
const flagAffiliate = makeSidebarFlag(FeatureFlags.affiliate)
const flagTeams = makeSidebarFlag(FeatureFlags.teams)
const flagSubsite = makeSidebarFlag(FeatureFlags.subsite)
const flagRiskControl = makeSidebarFlag(FeatureFlags.riskControl)
const flagPluginManagement = makeSidebarFlag(FeatureFlags.pluginManagement)
const operationsNavigation = useOperationsNavigation()
const flagAdminPayment = () => adminSettingsStore.paymentEnabled
const flagInvoice = makeSidebarFlag(FeatureFlags.invoice)
const flagAdminInvoice = () => flagAdminPayment() && flagInvoice()
const flagBatchImageAccess = () => canUseBatchImage.value
const flagCcsImportVisible = () => appStore.cachedPublicSettings?.hide_ccs_import_button !== true
const flagSubsiteOwner = () =>
  flagSubsite() && !isSubsite.value && !authStore.isSubsiteUser && ownsSubsite.value && !showSubsiteSecondaryEntry.value

const sidebarBalance = computed(() => Number(authStore.user?.balance ?? 0))
const sidebarFrozenBalance = computed(() => Number(authStore.user?.frozen_balance ?? 0))
const sidebarBonusBalance = computed(() =>
  Number(authStore.user?.bonus_balance ?? authStore.user?.subsite_bonus_balance ?? 0),
)
const formatSidebarMoney = (value: number) => (Number.isFinite(value) ? `$${value.toFixed(2)}` : '$0.00')
const sidebarFormattedBalance = computed(() => formatSidebarMoney(sidebarBalance.value))
const sidebarFormattedTodayUsed = computed(() => {
  const currentUserId = authStore.user?.id ?? null
  if (!currentUserId || !todayCostUserId || todayCostUserId.value !== currentUserId) {
    return formatSidebarMoney(0)
  }
  return formatSidebarMoney(todayCost.value ?? 0)
})
const sidebarRechargeMethods = computed(() => {
  if (authStore.isSimpleMode) return []
  const methods: Array<{ id: string; label: string; description: string; icon: string; to: string }> = []
  if (isFeatureFlagEnabled(FeatureFlags.payment)) {
    methods.push({
      id: 'payment',
      label: t('connectHub.sidebar.rechargeOnline'),
      description: t('connectHub.sidebar.rechargeOnlineDesc'),
      icon: 'i-lucide-credit-card',
      to: '/purchase',
    })
  }
  if (isFeatureFlagEnabled(FeatureFlags.crypto)) {
    methods.push({
      id: 'crypto',
      label: t('connectHub.sidebar.rechargeUsdt'),
      description: t('connectHub.sidebar.rechargeUsdtDesc'),
      icon: 'i-lucide-wallet',
      to: '/deposit',
    })
  }
  methods.push({
    id: 'redeem',
    label: t('connectHub.sidebar.rechargeRedeem'),
    description: t('connectHub.sidebar.rechargeRedeemDesc'),
    icon: 'i-lucide-gift',
    to: '/redeem',
  })
  return methods
})
const sidebarRechargePath = computed(() => sidebarRechargeMethods.value[0]?.to ?? '')
const isRechargeRouteActive = computed(
  () => isActive('/purchase') || isActive('/deposit') || isActive('/redeem'),
)
function handleQuickRechargeClick() {
  openSubPanel('account')
  void router.push('/billing')
  closeMobile()
}
function handleBalanceCardClick() {
  if (activeSubPanel.value !== 'account') {
    openSubPanel('account')
  }
  closeMobile()
}
const showSidebarBalanceCard = computed(
  () => Boolean(authStore.user) && !isAdmin.value && !authStore.isSimpleMode && !appStore.backendModeEnabled,
)

// Custom menu items filtered by visibility (keep legacy embedded recharge-center slot hidden from sidebar)
const customMenuItemsForUser = computed(() => {
  const items = appStore.cachedPublicSettings?.custom_menu_items ?? []
  return items
    .filter((item) => item.visibility === 'user' && item.id !== LEGACY_RECHARGE_CENTER_MENU_ID)
    .sort((a, b) => a.sort_order - b.sort_order)
})

// Focused Level-2 sub-sidebar state (shared clean L1 main rail + L2 focused rail for both users and admins).
const subPanelOverride = ref<SidebarSubPanel | 'main' | null>(null)
const isAdminOpsRoute = computed(() =>
  operationsNavigation.value.some(area => area.items.some(item => isOperationsPageActive(item.path, route.path))) ||
  isActive('/admin/proxies') ||
  isActive('/admin/plugins'),
)
const isAdminCommerceRoute = computed(() =>
  isActive('/admin/orders') ||
  isActive('/admin/crypto') ||
  isActive('/admin/redeem') ||
  isActive('/admin/promo-codes') ||
  isActive('/admin/subscriptions') ||
  isActive('/admin/affiliates'),
)
const isAdminSecurityRoute = computed(() =>
  isActive('/admin/risk-control') ||
  isActive('/admin/ip-risk') ||
  isActive('/admin/ip-audit') ||
  isActive('/admin/prompt-audit') ||
  isActive('/admin/security-penalties') ||
  isActive('/admin/subsites') ||
  isActive('/admin/teams') ||
  isActive('/admin/announcements') ||
  isActive('/admin/audit-logs'),
)
const isAdminPersonalRoute = computed(() =>
  isActive('/keys') ||
  isActive('/usage') ||
  isActive('/teams') ||
  isActive('/traffic') ||
  isActive('/connect') ||
  isActive('/infinite-canvas') ||
  isActive('/batch-image') ||
  isActive('/available-channels') ||
  isActive('/monitor') ||
  isActive('/billing') ||
  isActive('/deposit') ||
  isActive('/purchase') ||
  isActive('/orders') ||
  isActive('/redeem') ||
  isActive('/affiliate') ||
  isActive('/subscriptions') ||
  isActive('/subsite-admin') ||
  isActive('/tickets') ||
  isActive('/profile') ||
  isActive('/security') ||
  customMenuItemsForUser.value.some(item => isActive(`/custom/${item.id}`)),
)
const routeSubPanel = computed<SidebarSubPanel | null>(() => {
  if (isAdmin.value) {
    if (authStore.isAdminObserver) return null
    if (isAdminOpsRoute.value) return 'admin-ops'
    if (isAdminCommerceRoute.value) return 'admin-commerce'
    if (isAdminSecurityRoute.value) return 'admin-security'
    if (isAdminPersonalRoute.value) return 'admin-personal'
    return null
  }
  if (
    isActive('/infinite-canvas') ||
    isActive('/batch-image') ||
    isActive('/available-channels') ||
    isActive('/monitor') ||
    isActive('/teams')
  ) {
    return 'tools'
  }
  if (
    isActive('/billing') ||
    isActive('/orders') ||
    isActive('/purchase') ||
    isActive('/deposit') ||
    isActive('/redeem') ||
    isActive('/profile') ||
    isActive('/security') ||
    isActive('/tickets') ||
    isActive('/affiliate')
  ) {
    return 'account'
  }
  return null
})
const activeSubPanel = computed<SidebarSubPanel | null>(() => {
  if (authStore.isSimpleMode || sidebarCollapsed.value) {
    return null
  }
  if (isAdmin.value) {
    if (authStore.isAdminObserver) return null
    if (subPanelOverride.value === 'main') return null
    const candidate = subPanelOverride.value ?? routeSubPanel.value
    return candidate && isAdminSubPanel(candidate) ? candidate : null
  }
  if (appStore.backendModeEnabled) {
    return null
  }
  if (subPanelOverride.value === 'main') return null
  const candidate = subPanelOverride.value ?? routeSubPanel.value
  return candidate && !isAdminSubPanel(candidate) ? candidate : null
})
const activeSubPanelTitle = computed(() => {
  switch (activeSubPanel.value) {
    case 'account':
      return t('connectHub.sidebar.entryBillingAccount')
    case 'tools':
      return t('connectHub.sidebar.entryTools')
    case 'admin-ops':
      return t('opsCenter.title')
    case 'admin-commerce':
      return t('nav.adminModuleCommerce')
    case 'admin-security':
      return t('nav.adminModuleSecurity')
    case 'admin-personal':
      return t('nav.myAccount')
    default:
      return ''
  }
})
const subPanelDirection = ref<'forward' | 'back'>('forward')

watch(
  activeSubPanel,
  (next, prev) => {
    if (next === prev) return
    if (next && !prev) {
      subPanelDirection.value = 'forward'
    } else if (!next && prev) {
      subPanelDirection.value = 'back'
    }
    if (sidebarNavRef.value) sidebarNavRef.value.scrollTop = 0
  },
  { flush: 'sync' },
)

function openSubPanel(panel: SidebarSubPanel) {
  subPanelDirection.value = 'forward'
  subPanelOverride.value = panel
  if (sidebarNavRef.value) sidebarNavRef.value.scrollTop = 0
}

function backToMainSidebar() {
  subPanelDirection.value = 'back'
  subPanelOverride.value = 'main'
  if (sidebarNavRef.value) sidebarNavRef.value.scrollTop = 0
}

watch(
  () => route.path,
  () => {
    subPanelOverride.value = null
  },
)

interface NavSection {
  id: string
  label: string
  items: NavItem[]
}

// buildSelfNavItems 构造用户自己的导航项（用户端主菜单和管理员的"我的账户"子菜单共享这组声明）。
// withDashboard=true 时包含仪表盘（用户端），false 时不含（管理员的个人区已经有独立仪表盘入口）。
//
// 分组结构：工作台 → AI 工具与渠道 → 计费与额度 → 账户与支持；
// 精简模式或折叠栏下隐藏分组标题，保持导航简洁。
function buildSelfNavItems(withDashboard: boolean, includeFirstSection = withDashboard): NavItem[] {
  const sections: NavSection[] = [
    {
      id: '#section-workspace',
      label: t('nav.sectionWorkspace'),
      items: [
        ...(withDashboard ? [{ path: '/dashboard', label: t('nav.dashboard'), icon: 'i-lucide-layout-dashboard' }] : []),
        { path: '/keys', label: t('nav.apiKeys'), icon: 'i-lucide-key-round' },
        { path: '/usage', label: t('nav.usage'), icon: 'i-lucide-chart-column', hideInSimpleMode: true },
        { path: '/teams', label: t('nav.teams'), icon: 'i-lucide-users-round', hideInSimpleMode: true, featureFlag: flagTeams },
      ],
    },
    {
      id: '#section-connect',
      label: t('nav.sectionConnect'),
      items: [
        { path: '/connect/cc-switch', label: t('nav.connectCcSwitch'), brandIcon: 'ccswitch', featureFlag: flagCcsImportVisible },
        { path: '/connect/magpie', label: t('nav.connectMagpie'), brandIcon: 'magpie' },
      ],
    },
    ...(withDashboard
      ? [
          {
            id: '#section-quickstart',
            label: t('nav.sectionQuickStart'),
            items: [
              { path: '/connect/claude-code', label: t('nav.connectClaudeCode'), brandIcon: 'claude-code' },
              { path: '/connect/codex', label: t('nav.connectCodex'), brandIcon: 'codex' },
              { path: '/connect/deepseek-harness', label: t('nav.connectDeepSeekHarness'), brandIcon: 'deepseek-harness' },
              { path: '/connect/pi', label: t('nav.connectPi'), brandIcon: 'pi' },
            ],
          },
        ]
      : []),
    {
      id: '#section-tools',
      label: t('nav.sectionTools'),
      items: [
        { path: '/infinite-canvas', label: t('nav.infiniteCanvas'), icon: 'i-lucide-frame' },
        { path: '/batch-image', label: t('nav.batchImage'), icon: 'i-lucide-images', hideInSimpleMode: true, featureFlag: flagBatchImageAccess },
        { path: '/available-channels', label: t('nav.availableChannels'), icon: 'i-lucide-layers', hideInSimpleMode: true, featureFlag: flagAvailableChannels },
        { path: '/monitor', label: t('nav.channelStatus'), icon: 'i-lucide-activity', featureFlag: flagChannelMonitor },
      ],
    },
    {
      id: '#section-billing',
      label: t('nav.sectionBilling'),
      items: [
        { path: '/billing', label: t('nav.billing'), icon: 'i-lucide-receipt', hideInSimpleMode: true, active: isActive('/billing') || isActive('/orders') },
        { path: '/deposit', label: t('nav.cryptoDeposit'), icon: 'i-lucide-wallet', featureFlag: flagCrypto },
        { path: '/purchase', label: t('nav.buySubscription'), icon: 'i-lucide-circle-dollar-sign', hideInSimpleMode: true, featureFlag: flagPayment },
        { path: '/redeem', label: t('nav.redeem'), icon: 'i-lucide-gift', hideInSimpleMode: true },
        { path: '/affiliate', label: t('nav.affiliate'), icon: 'i-lucide-user-plus', hideInSimpleMode: true, featureFlag: flagAffiliate },
        { path: '/subsite-admin', label: t('nav.subsiteAdmin'), icon: 'i-lucide-store', hideInSimpleMode: true, featureFlag: flagSubsiteOwner },
      ],
    },
    {
      id: '#section-account',
      label: t('nav.sectionAccount'),
      items: [
        { path: '/tickets', label: t('tickets.title'), icon: 'i-lucide-message-circle' },
        { path: '/profile', label: t('nav.profile'), icon: 'i-lucide-user' },
        { path: '/security', label: t('nav.securityRecords'), icon: 'i-lucide-shield-check' },
        ...customUserNavItems.value,
      ],
    },
  ]

  if (authStore.isSimpleMode) {
    return finalizeNav(sections.flatMap(section => section.items))
  }

  return sections.flatMap((section, index) => {
    const visible = finalizeNav(section.items)
    if (visible.length === 0) return []
    if (!includeFirstSection && index === 0) return visible
    return [{ path: section.id, label: section.label, section: true }, ...visible]
  })
}

// finalizeNav 合并三重过滤：featureFlag 过滤 + simple 模式过滤。
function finalizeNav(items: NavItem[]): NavItem[] {
  const visible = applyFeatureFlags(items)
  return authStore.isSimpleMode ? visible.filter(item => !item.hideInSimpleMode) : visible
}

// Focused regular-user sidebar: L1 stays minimal (Features + Connect + Quick Start);
// clicking Tools/Channels or Billing/Account switches into a dedicated L2 sub-sidebar with ← Back.
const userToolsSubPanelItems = computed<NavItem[]>(() =>
  finalizeNav([
    { path: '/infinite-canvas', label: t('nav.infiniteCanvas'), icon: 'i-lucide-frame' },
    { path: '/batch-image', label: t('nav.batchImage'), icon: 'i-lucide-images', hideInSimpleMode: true, featureFlag: flagBatchImageAccess },
    { path: '/available-channels', label: t('nav.availableChannels'), icon: 'i-lucide-layers', hideInSimpleMode: true, featureFlag: flagAvailableChannels },
    { path: '/monitor', label: t('nav.channelStatus'), icon: 'i-lucide-activity', featureFlag: flagChannelMonitor },
    { path: '/teams', label: t('nav.teams'), icon: 'i-lucide-users-round', hideInSimpleMode: true, featureFlag: flagTeams },
  ]),
)

function buildFocusedUserNavItems(): NavItem[] {
  if (authStore.isSimpleMode || sidebarCollapsed.value) {
    return buildSelfNavItems(true)
  }

  if (activeSubPanel.value === 'tools') {
    const visible = userToolsSubPanelItems.value
    return visible.length
      ? [{ path: '#sub-tools', label: t('connectHub.sidebar.subPanelTools'), section: true }, ...visible]
      : []
  }

  // Unified Billing & Account L2 panel: switching between /billing, /profile, /security, /tickets,
  // /affiliate, /purchase, /deposit, and /redeem keeps the exact same stable menu with zero renaming
  // or disappearing items.
  if (activeSubPanel.value === 'account') {
    const rechargeItems = finalizeNav([
      {
        path: '/purchase',
        label: t('billing.rechargeChannels.onlineTitle'),
        icon: 'i-lucide-credit-card',
        hideInSimpleMode: true,
        featureFlag: flagPayment,
      },
      {
        path: '/deposit',
        label: t('billing.rechargeChannels.usdtTitle'),
        icon: 'i-lucide-wallet',
        hideInSimpleMode: true,
        featureFlag: flagCrypto,
      },
      {
        path: '/redeem',
        label: t('billing.rechargeChannels.redeemTitle'),
        icon: 'i-lucide-gift',
        hideInSimpleMode: true,
      },
    ])
    const accountItems = finalizeNav([
      {
        path: '/billing',
        label: flagInvoice() ? t('connectHub.sidebar.viewBillingInvoices') : t('nav.billing'),
        icon: 'i-lucide-receipt',
        hideInSimpleMode: true,
        active: isActive('/billing') || isActive('/orders'),
      },
      { path: '/profile', label: t('nav.profile'), icon: 'i-lucide-user' },
      { path: '/security', label: t('nav.securityRecords'), icon: 'i-lucide-shield-check' },
      { path: '/tickets', label: t('tickets.title'), icon: 'i-lucide-message-circle' },
      { path: '/affiliate', label: t('nav.affiliate'), icon: 'i-lucide-user-plus', hideInSimpleMode: true, featureFlag: flagAffiliate },
      { path: '/subsite-admin', label: t('nav.subsiteAdmin'), icon: 'i-lucide-store', hideInSimpleMode: true, featureFlag: flagSubsiteOwner },
    ])
    const result: NavItem[] = []
    if (rechargeItems.length) {
      result.push({ path: '#sub-account-recharge', label: t('connectHub.sidebar.subPanelBillingRecharge'), section: true }, ...rechargeItems)
    }
    if (accountItems.length) {
      result.push({ path: '#sub-account', label: t('connectHub.sidebar.subPanelAccount'), section: true }, ...accountItems)
    }
    return result
  }

  // Level-1 Main Sidebar: minimal core features + direct Connect & Quick Start entries
  const mainSections: NavSection[] = [
    {
      id: '#main-features',
      label: t('connectHub.sidebar.groupFeatures'),
      items: [
        { path: '/dashboard', label: t('nav.dashboard'), icon: 'i-lucide-layout-dashboard' },
        { path: '/keys', label: t('nav.apiKeys'), icon: 'i-lucide-key-round' },
        ...(userToolsSubPanelItems.value.length > 0
          ? [{
              path: '#panel-tools',
              label: t('connectHub.sidebar.entryTools'),
              icon: 'i-lucide-sparkles',
              subPanel: 'tools' as const,
              active: routeSubPanel.value === 'tools',
              customBadge: teamsBadge(),
            }]
          : []),
        {
          path: '#panel-account',
          label: t('connectHub.sidebar.entryBillingAccount'),
          icon: 'i-lucide-sliders-vertical',
          subPanel: 'account' as const,
          active: routeSubPanel.value === 'account' && !isRechargeRouteActive.value,
          customBadge: ticketBadge('/tickets'),
        },
        ...customUserNavItems.value,
      ],
    },
    {
      id: '#main-connect',
      label: t('nav.sectionConnect'),
      items: [
        { path: '/connect/cc-switch', label: t('nav.connectCcSwitch'), brandIcon: 'ccswitch', featureFlag: flagCcsImportVisible },
        { path: '/connect/magpie', label: t('nav.connectMagpie'), brandIcon: 'magpie' },
      ],
    },
    {
      id: '#main-quickstart',
      label: t('nav.sectionQuickStart'),
      items: [
        { path: '/connect/claude-code', label: t('nav.connectClaudeCode'), brandIcon: 'claude-code' },
        { path: '/connect/codex', label: t('nav.connectCodex'), brandIcon: 'codex' },
        { path: '/connect/deepseek-harness', label: t('nav.connectDeepSeekHarness'), brandIcon: 'deepseek-harness' },
        { path: '/connect/pi', label: t('nav.connectPi'), brandIcon: 'pi' },
      ],
    },
  ]

  return mainSections.flatMap((section) => {
    const visible = finalizeNav(section.items)
    return visible.length ? [{ path: section.id, label: section.label, section: true }, ...visible] : []
  })
}

// User navigation items (for regular users)
const userNavItems = computed((): NavItem[] => buildFocusedUserNavItems())

// Personal navigation items (for admin's "My Account" L2 sub-panel & collapsed rail flyout, without Dashboard).
// Admins access 可用渠道 from this section just like regular users — there is no
// separate admin entry, since the page is purely a user-facing view.
const personalNavItems = computed((): NavItem[] => buildSelfNavItems(false, true))

const customUserNavItems = computed<NavItem[]>(() =>
  customMenuItemsForUser.value.map((item): NavItem => ({
    path: `/custom/${item.id}`,
    label: item.label,
    icon: 'i-lucide-file-text',
    iconSvg: item.icon_svg,
  })),
)

const customMenuItemsForAdmin = computed(() => {
  if (authStore.isAdminObserver) return []
  return adminSettingsStore.customMenuItems
    .filter((item) => item.visibility === 'admin')
    .sort((a, b) => a.sort_order - b.sort_order)
})

const customAdminNavItems = computed<NavItem[]>(() =>
  customMenuItemsForAdmin.value.map((cm): NavItem => ({
    path: `/custom/${cm.id}`,
    label: cm.label,
    icon: 'i-lucide-file-text',
    iconSvg: cm.icon_svg,
  })),
)

function flattenNavSections(sections: NavSection[]): NavItem[] {
  return sections.flatMap((section) => {
    const visible = finalizeNav(section.items)
    return visible.length ? [{ path: section.id, label: section.label, section: true }, ...visible] : []
  })
}

// Focused Admin L2 sub-panel builders (also reused as flyout children in the collapsed 4rem icon rail).
const adminOpsSubPanelItems = computed<NavItem[]>(() => {
  const items: NavItem[] = []
  for (const area of operationsNavigation.value) {
    if (area.id === 'overview') {
      const overview = area.items[0]
      if (overview) {
        items.push({
          path: overview.path,
          label: t(overview.labelKey),
          icon: area.icon,
          active: isOperationsPageActive(overview.path, route.path),
        })
      }
      continue
    }
    if (area.items.length === 0) continue
    items.push({ path: `#ops-area-${area.id}`, label: t(area.labelKey), section: true })
    for (const page of area.items) {
      items.push({
        path: page.path,
        label: t(page.labelKey),
        icon: area.icon,
        active: isOperationsPageActive(page.path, route.path),
      })
    }
  }
  const infra = finalizeNav([
    { path: '/admin/proxies', label: t('nav.proxies'), icon: 'i-lucide-server' },
    { path: '/admin/plugins', label: t('nav.plugins'), icon: 'i-lucide-box', featureFlag: flagPluginManagement },
  ])
  if (infra.length > 0) {
    items.push({ path: '#ops-infra', label: t('nav.adminSubPanelOpsInfra'), section: true }, ...infra)
  }
  return items
})

const adminCommerceSubPanelItems = computed<NavItem[]>(() =>
  flattenNavSections([
    {
      id: '#commerce-payments',
      label: t('nav.adminSubPanelCommercePayments'),
      items: [
        { path: '/admin/orders/dashboard', label: t('nav.paymentDashboard'), icon: 'i-lucide-bar-chart-3', hideInSimpleMode: true, featureFlag: flagAdminPayment },
        { path: '/admin/orders', label: t('nav.orderManagement'), icon: 'i-lucide-clipboard-list', hideInSimpleMode: true, active: route.path === '/admin/orders', featureFlag: flagAdminPayment },
        { path: '/admin/orders/plans', label: t('nav.paymentPlans'), icon: 'i-lucide-package', hideInSimpleMode: true, featureFlag: flagAdminPayment },
        { path: '/admin/orders/invoices', label: t('nav.invoiceManagement'), icon: 'i-lucide-file-text', hideInSimpleMode: true, featureFlag: flagAdminInvoice },
      ],
    },
    {
      id: '#commerce-topup',
      label: t('nav.adminSubPanelCommerceTopup'),
      items: [
        { path: '/admin/crypto', label: t('nav.cryptoDeposits'), icon: 'i-lucide-wallet', hideInSimpleMode: true },
        { path: '/admin/redeem', label: t('nav.redeemCodes'), icon: 'i-lucide-ticket', hideInSimpleMode: true },
        { path: '/admin/promo-codes', label: t('nav.promoCodes'), icon: 'i-lucide-badge-percent', hideInSimpleMode: true },
        { path: '/admin/subscriptions', label: t('nav.subscriptions'), icon: 'i-lucide-credit-card', hideInSimpleMode: true },
      ],
    },
    {
      id: '#commerce-affiliate',
      label: t('nav.affiliateManagement'),
      items: [
        { path: '/admin/affiliates/invites', label: t('nav.affiliateInviteRecords'), icon: 'i-lucide-user-plus', hideInSimpleMode: true, featureFlag: flagAffiliate },
        { path: '/admin/affiliates/rebates', label: t('nav.affiliateRebateRecords'), icon: 'i-lucide-coins', hideInSimpleMode: true, featureFlag: flagAffiliate },
        { path: '/admin/affiliates/transfers', label: t('nav.affiliateTransferRecords'), icon: 'i-lucide-arrow-left-right', hideInSimpleMode: true, featureFlag: flagAffiliate },
      ],
    },
  ]),
)

const adminSecuritySubPanelItems = computed<NavItem[]>(() =>
  flattenNavSections([
    {
      id: '#security-risk',
      label: t('nav.securityAudit'),
      items: [
        { path: '/admin/risk-control', label: t('nav.contentModeration'), icon: 'i-lucide-shield-alert', featureFlag: flagRiskControl },
        { path: '/admin/ip-risk', label: t('nav.ipRisk'), icon: 'i-lucide-shield-ban', featureFlag: flagRiskControl },
        { path: '/admin/ip-audit', label: t('nav.ipAudit'), icon: 'i-lucide-radar', featureFlag: flagRiskControl },
        { path: '/admin/prompt-audit', label: t('nav.promptAudit'), icon: 'i-lucide-file-search', featureFlag: flagRiskControl },
        { path: '/admin/security-penalties', label: t('nav.securityPenalties'), icon: 'i-lucide-gavel', featureFlag: flagRiskControl },
      ],
    },
    {
      id: '#security-ecosystem',
      label: t('nav.adminSubPanelSecurityEcosystem'),
      items: [
        { path: '/admin/subsites', label: t('nav.subsiteManagement'), icon: 'i-lucide-network', hideInSimpleMode: true, featureFlag: flagSubsite },
        { path: '/admin/teams', label: t('nav.teamManagement'), icon: 'i-lucide-users-round', hideInSimpleMode: true },
        { path: '/admin/announcements', label: t('nav.announcements'), icon: 'i-lucide-megaphone' },
        { path: '/admin/audit-logs', label: t('nav.auditLogs'), icon: 'i-lucide-scroll-text', hideInSimpleMode: true },
      ],
    },
  ]),
)

function buildSimpleAdminNavItems(): NavItem[] {
  const simpleItems: NavItem[] = [
    { path: '/admin/dashboard', label: t('nav.dashboard'), icon: 'i-lucide-layout-dashboard' },
    {
      path: '/admin/ops-center',
      label: t('opsCenter.title'),
      icon: 'i-lucide-gauge',
      expandOnly: true,
      children: operationsNavigation.value.map(area => ({
        path: area.items[0].path,
        label: t(area.labelKey),
        active: area.items.some(item => isOperationsPageActive(item.path, route.path)),
      })),
    },
    { path: '/admin/groups', label: t('nav.groups'), icon: 'i-lucide-folder' },
    { path: '/admin/accounts', label: t('nav.accounts'), icon: 'i-lucide-globe' },
    { path: '/admin/plugins', label: t('nav.plugins'), icon: 'i-lucide-box', featureFlag: flagPluginManagement },
    { path: '/admin/announcements', label: t('nav.announcements'), icon: 'i-lucide-megaphone' },
    { path: '/admin/tickets', label: t('tickets.adminTitle'), icon: 'i-lucide-message-circle' },
    { path: '/admin/proxies', label: t('nav.proxies'), icon: 'i-lucide-server' },
    {
      path: '/admin/security-audit',
      label: t('nav.securityAudit'),
      icon: 'i-lucide-shield',
      expandOnly: true,
      featureFlag: flagRiskControl,
      children: [
        { path: '/admin/risk-control', label: t('nav.contentModeration') },
        { path: '/admin/ip-risk', label: t('nav.ipRisk') },
        { path: '/admin/ip-audit', label: t('nav.ipAudit') },
        { path: '/admin/prompt-audit', label: t('nav.promptAudit') },
        { path: '/admin/security-penalties', label: t('nav.securityPenalties') },
      ],
    },
    { path: '/admin/usage', label: t('nav.usage'), icon: 'i-lucide-chart-column' },
    { path: '/keys', label: t('nav.apiKeys'), icon: 'i-lucide-key-round' },
    { path: '/admin/settings', label: t('nav.settings'), icon: 'i-lucide-settings' },
    ...customAdminNavItems.value,
  ]
  return finalizeNav(simpleItems)
}

function buildCollapsedAdminNavItems(): NavItem[] {
  return finalizeNav([
    { path: '/admin/dashboard', label: t('nav.dashboard'), icon: 'i-lucide-layout-dashboard' },
    { path: '/admin/users', label: t('nav.users'), icon: 'i-lucide-users', hideInSimpleMode: true },
    { path: '/admin/groups', label: t('nav.groups'), icon: 'i-lucide-folder' },
    { path: '/admin/accounts', label: t('nav.accounts'), icon: 'i-lucide-globe' },
    { path: '/admin/usage', label: t('nav.usage'), icon: 'i-lucide-chart-column' },
    { path: '/admin/tickets', label: t('tickets.adminTitle'), icon: 'i-lucide-message-circle' },
    ...(adminOpsSubPanelItems.value.length > 0
      ? [{
          path: '/admin/ops-center',
          label: t('opsCenter.title'),
          icon: 'i-lucide-gauge',
          expandOnly: true,
          children: adminOpsSubPanelItems.value,
        }]
      : []),
    ...(adminCommerceSubPanelItems.value.length > 0
      ? [{
          path: '/admin/commerce',
          label: t('nav.adminModuleCommerce'),
          icon: 'i-lucide-landmark',
          hideInSimpleMode: true,
          expandOnly: true,
          children: adminCommerceSubPanelItems.value,
        }]
      : []),
    ...(adminSecuritySubPanelItems.value.length > 0
      ? [{
          path: '/admin/security-audit',
          label: t('nav.adminModuleSecurity'),
          icon: 'i-lucide-shield',
          hideInSimpleMode: true,
          expandOnly: true,
          children: adminSecuritySubPanelItems.value,
        }]
      : []),
    { path: '/admin/settings', label: t('nav.settings'), icon: 'i-lucide-settings' },
    ...(personalNavItems.value.length > 0
      ? [{
          path: '#admin-personal-rail',
          label: t('nav.myAccount'),
          icon: 'i-lucide-user-cog',
          hideInSimpleMode: true,
          expandOnly: true,
          children: personalNavItems.value,
        }]
      : []),
    ...customAdminNavItems.value,
  ])
}

// Focused Two-Level Admin navigation: L1 stays crisp (~11 items across Core / Modules / System);
// clicking a module switches into its dedicated L2 sub-sidebar with ← Back in the fixed top slot.
const adminNavItems = computed((): NavItem[] => {
  if (authStore.isAdminObserver) {
    return [{ path: '/admin/usage', label: t('nav.usage'), icon: 'i-lucide-chart-column' }]
  }
  if (authStore.isSimpleMode) {
    return buildSimpleAdminNavItems()
  }
  if (sidebarCollapsed.value) {
    return buildCollapsedAdminNavItems()
  }

  if (activeSubPanel.value === 'admin-ops') {
    return adminOpsSubPanelItems.value
  }
  if (activeSubPanel.value === 'admin-commerce') {
    return adminCommerceSubPanelItems.value
  }
  if (activeSubPanel.value === 'admin-security') {
    return adminSecuritySubPanelItems.value
  }
  if (activeSubPanel.value === 'admin-personal') {
    return personalNavItems.value
  }

  const mainSections: NavSection[] = [
    {
      id: '#admin-core',
      label: t('nav.adminSectionCore'),
      items: [
        { path: '/admin/dashboard', label: t('nav.dashboard'), icon: 'i-lucide-layout-dashboard' },
        { path: '/admin/users', label: t('nav.users'), icon: 'i-lucide-users', hideInSimpleMode: true },
        { path: '/admin/groups', label: t('nav.groups'), icon: 'i-lucide-folder' },
        { path: '/admin/accounts', label: t('nav.accounts'), icon: 'i-lucide-globe' },
        { path: '/admin/usage', label: t('nav.usage'), icon: 'i-lucide-chart-column' },
        { path: '/admin/tickets', label: t('tickets.adminTitle'), icon: 'i-lucide-message-circle' },
      ],
    },
    {
      id: '#admin-modules',
      label: t('nav.adminSectionModules'),
      items: [
        ...(adminOpsSubPanelItems.value.length > 0
          ? [{
              path: '#panel-admin-ops',
              label: t('opsCenter.title'),
              icon: 'i-lucide-gauge',
              subPanel: 'admin-ops' as const,
              active: routeSubPanel.value === 'admin-ops',
            }]
          : []),
        ...(adminCommerceSubPanelItems.value.length > 0
          ? [{
              path: '#panel-admin-commerce',
              label: t('nav.adminModuleCommerce'),
              icon: 'i-lucide-landmark',
              hideInSimpleMode: true,
              subPanel: 'admin-commerce' as const,
              active: routeSubPanel.value === 'admin-commerce',
            }]
          : []),
        ...(adminSecuritySubPanelItems.value.length > 0
          ? [{
              path: '#panel-admin-security',
              label: t('nav.adminModuleSecurity'),
              icon: 'i-lucide-shield',
              hideInSimpleMode: true,
              subPanel: 'admin-security' as const,
              active: routeSubPanel.value === 'admin-security',
            }]
          : []),
      ],
    },
    {
      id: '#admin-system',
      label: t('nav.adminSectionSystem'),
      items: [
        { path: '/admin/settings', label: t('nav.settings'), icon: 'i-lucide-settings' },
        {
          path: '#panel-admin-personal',
          label: t('nav.myAccount'),
          icon: 'i-lucide-user-cog',
          hideInSimpleMode: true,
          subPanel: 'admin-personal' as const,
          active: routeSubPanel.value === 'admin-personal',
          customBadge: adminPersonalBadge(),
        },
        ...customAdminNavItems.value,
      ],
    },
  ]
  return flattenNavSections(mainSections)
})

/** Admins: focused two-level admin menu (usage-only for observers). Users: their focused menu. */
const mainNavItems = computed((): NavItem[] => {
  if (isAdmin.value) {
    return adminNavItems.value
  }
  return appStore.backendModeEnabled ? [] : userNavItems.value
})

// Expanded groups (UNavigationMenu's accordion v-model, keyed by group path). A group with
// no entry follows the automatic behavior (expanded while the active route is one of its
// children); a chevron click records the user's choice, which wins over the automatic
// state so an active group can still be collapsed manually.
const groupExpandOverrides = ref<Map<string, boolean>>(new Map())

function isGroupExpanded(item: NavItem): boolean {
  const override = groupExpandOverrides.value.get(item.path)
  if (override !== undefined) return override
  return isGroupActive(item)
}

const expandedGroups = computed<string[]>({
  get: () => mainNavItems.value.filter((item) => item.children?.length && isGroupExpanded(item)).map((item) => item.path),
  set: (open) => {
    for (const item of mainNavItems.value) {
      if (item.children?.length) groupExpandOverrides.value.set(item.path, open.includes(item.path))
    }
  }
})

function isActive(path: string): boolean {
  return route.path === path || route.path.startsWith(path + '/')
}

function isGroupActive(item: NavItem): boolean {
  if (!item.children) return false
  return item.children.some(child => !child.section && (child.active ?? isActive(child.path)))
}

/**
 * Counts come from the existing ticket stats endpoints (authenticated, counts
 * only). A failed fetch keeps the last number and shows a warning badge, so the
 * failure is visible instead of being reported as zero.
 */
function ticketBadge(path: string): NavigationMenuItem['badge'] | undefined {
  const scope: TicketScope | null = path === '/admin/tickets' ? 'admin' : path === '/tickets' ? 'user' : null
  if (!scope) return undefined
  if (ticketStore.errorFor(scope)) {
    return { label: '!', color: 'warning', variant: 'subtle', size: 'sm' }
  }
  const unread = ticketStore.unreadFor(scope)
  if (!unread) return undefined
  return { label: unread > 99 ? '99+' : unread, color: 'neutral', variant: 'subtle', size: 'sm' }
}

function teamsBadge(): NavigationMenuItem['badge'] | undefined {
  const pending = teamsStore.pendingInvitesCount
  if (!pending) return undefined
  return { label: pending > 99 ? '99+' : pending, color: 'primary', variant: 'subtle', size: 'sm' }
}

function adminPersonalBadge(): NavigationMenuItem['badge'] | undefined {
  if (ticketStore.errorFor('user')) {
    return { label: '!', color: 'warning', variant: 'subtle', size: 'sm' }
  }
  const unreadTickets = ticketStore.unreadFor('user') ?? 0
  const pendingTeams = isFeatureFlagEnabled(FeatureFlags.teams) ? teamsStore.pendingInvitesCount : 0
  const total = unreadTickets + pendingTeams
  if (!total) return undefined
  return { label: total > 99 ? '99+' : total, color: 'neutral', variant: 'subtle', size: 'sm' }
}

// Onboarding tour anchors (components/Guide/steps.ts) on the matching links.
function tourAttrs(path: string): Record<string, string> {
  const anchor = SIDEBAR_TOUR_ANCHORS[path]
  return anchor ? { 'data-tour': anchor } : {}
}

/** Maps our nav declarations onto UNavigationMenu items (the declarations stay the source). */
function toMenuItems(items: NavItem[], collapsed: boolean): NavigationMenuItem[] {
  return items
    .filter(item => !(collapsed && item.section))
    .map((item): NavigationMenuItem => {
    if (item.section) {
      return { type: 'label', label: item.label, value: item.path, class: 'sidebar-section-label' }
    }
    if (item.children?.length) {
      const active = isGroupActive(item)
      return {
        label: item.label,
        icon: item.icon,
        type: 'trigger',
        value: item.path,
        'aria-label': item.label,
        // The group button is highlighted when it hides the current page (rail, or closed).
        active: active && (collapsed || !isGroupExpanded(item)),
        children: item.children.map((child): NavigationMenuItem => child.section
          ? { type: 'label', label: child.label, value: child.path, class: 'sidebar-child-section' }
          : {
              label: child.label,
              to: child.path,
              value: child.path,
              active: child.active ?? isActive(child.path),
              badge: ticketBadge(child.path),
              onSelect: () => handleMenuItemClick(child.path)
            })
      }
    }
    if (item.subPanel) {
      const panel = item.subPanel
      return {
        label: item.label,
        icon: item.icon,
        trailingIcon: 'i-lucide-chevron-right',
        value: item.path,
        active: Boolean(item.active),
        badge: item.customBadge,
        'aria-label': item.label,
        'data-subpanel': panel,
        onSelect: () => openSubPanel(panel)
      }
    }
    return {
      label: item.label,
      icon: item.iconSvg || item.brandIcon ? undefined : item.icon,
      brandIcon: item.brandIcon,
      iconSvg: item.iconSvg,
      to: item.path,
      value: item.path,
      active: item.active ?? isActive(item.path),
      badge: ticketBadge(item.path),
      ...(item.path === '/teams' && teamsBadge() ? { badge: teamsBadge() } : {}),
      'aria-label': item.label,
      ...tourAttrs(item.path),
      onSelect: () => handleMenuItemClick(item.path)
    }
  })
}

interface FlyoutRow {
  key: string
  label: string
  path: string
  section: boolean
  active: boolean
}

/** Rows of a group's flyout on the collapsed rail: tier headers and child links. */
function flyoutRows(item: NavigationMenuItem): FlyoutRow[] {
  return (item.children ?? []).map((child, index) => ({
    key: String(child.value ?? index),
    label: String(child.label ?? ''),
    path: typeof child.to === 'string' ? child.to : '',
    section: child.type === 'label',
    active: !!child.active
  }))
}

function onFlyoutSelect(path: string, close?: () => void) {
  close?.()
  handleMenuItemClick(path)
}

// Bottom group, like the template's Feedback / Help links: docs and the model plaza.
const docUrl = computed(() => (isSubsite.value ? INTERNAL_DOCS_URL : resolveDocsUrl(appStore.docUrl)))
const modelPlazaEnabled = computed(() => isFeatureFlagEnabled(FeatureFlags.modelPlaza))
const ownsSubsiteResolved = computed(() => ownsSubsite.value || subsiteAppOwns.value)
const showSubsiteSecondaryEntry = computed(() => {
  if (!authStore.user) return false
  if (authStore.isAdminObserver) return false
  if (appStore.backendModeEnabled && !isAdmin.value) return false
  if (isSubsite.value || authStore.isSubsiteUser) return false
  if (authStore.isSimpleMode) return false
  if (!isFeatureFlagEnabled(FeatureFlags.subsite)) return false
  const enabled = isFeatureFlagEnabled(FeatureFlags.subsiteSelfApply)
  return enabled || ownsSubsiteResolved.value || subsiteAppPending.value
})
const secondaryNavItems = computed((): NavigationMenuItem[] => {
  const items: NavigationMenuItem[] = []
  if (authStore.user && modelPlazaEnabled.value) {
    items.push({
      label: t('nav.modelPlaza'),
      icon: 'i-lucide-layout-grid',
      to: { path: '/model-plaza', query: { embedded: '1' } },
      active: route.path === '/model-plaza',
      onSelect: closeMobile,
      'aria-label': t('nav.modelPlaza')
    })
  }
  if (docUrl.value) {
    const external = isExternalDocsUrl(docUrl.value)
    items.push({
      label: t('nav.docs'),
      icon: 'i-lucide-book-open',
      to: docUrl.value,
      ...(external ? { target: '_blank' as const, rel: 'noopener noreferrer' } : { onSelect: closeMobile }),
      'aria-label': t('nav.docs')
    })
  }
  if (showSubsiteSecondaryEntry.value) {
    items.push({
      label: ownsSubsiteResolved.value ? t('nav.subsiteAdmin') : t('nav.openSubsite'),
      icon: 'i-lucide-store',
      to: ownsSubsiteResolved.value ? '/subsite-admin' : '/subsite-apply',
      active: ownsSubsiteResolved.value ? isActive('/subsite-admin') : isActive('/subsite-apply'),
      ...(subsiteAppPending.value && !ownsSubsiteResolved.value
        ? { badge: { label: t('nav.subsitePendingBadge'), color: 'warning', variant: 'subtle', size: 'sm' } }
        : {}),
      onSelect: closeMobile,
      'aria-label': ownsSubsiteResolved.value ? t('nav.subsiteAdmin') : t('nav.openSubsite')
    })
  }
  return items
})

function closeMobile() {
  appStore.setMobileOpen(false)
}

function handleMenuItemClick(itemPath: string) {
  // The next page mounts a fresh layout, so close the phone drawer right away.
  closeMobile()

  const selector = SIDEBAR_TOUR_SELECTORS[itemPath]
  if (selector && onboardingStore.isCurrentStep(selector)) {
    onboardingStore.nextStep(500)
  }
}

// Fetch admin settings (for feature-gated nav items like Ops).
watch(
  () => isAdmin.value && !authStore.isAdminObserver,
  (v) => {
    if (v) {
      adminSettingsStore.fetch()
    }
  },
  { immediate: true }
)

// Re-probe subsite owner & application visibility whenever the authenticated account switches
// or the subsite feature flag is re-enabled.
watch(
  [() => authStore.user?.id ?? null, () => isFeatureFlagEnabled(FeatureFlags.subsite)],
  ([userId, subsiteOn], [prevUserId, prevSubsiteOn]) => {
    const accountChanged = userId !== prevUserId
    const subsiteTurnedOn = subsiteOn && !prevSubsiteOn
    if (accountChanged) {
      if (showSidebarBalanceCard.value && userId) {
        void refreshTodaySpend(userId, true)
      } else {
        resetTodaySpendCache()
      }
    }
    if ((accountChanged || subsiteTurnedOn) && subsiteOn) {
      void refreshSubsiteOwnerAccess()
      if (authStore.user && !authStore.isAdminObserver && !isSubsite.value && !authStore.isSubsiteUser && !ownsSubsite.value) {
        void refreshSubsiteApplicationAccess()
      }
    }
  }
)

onMounted(() => {
  void refreshBatchImageAccess()
  if (isFeatureFlagEnabled(FeatureFlags.subsite)) {
    void refreshSubsiteOwnerAccess()
    if (authStore.user && !authStore.isAdminObserver && !isSubsite.value && !authStore.isSubsiteUser && !ownsSubsite.value) {
      void refreshSubsiteApplicationAccess()
    }
  }
  if (authStore.user && !authStore.isSimpleMode && !appStore.backendModeEnabled && isFeatureFlagEnabled(FeatureFlags.teams)) {
    void teamsStore.fetchMyInvitations().catch(() => {})
  }
  if (showSidebarBalanceCard.value && authStore.user?.id) {
    void refreshTodaySpend(authStore.user.id)
  }
  if (isAdmin.value && !authStore.isAdminObserver) {
    adminSettingsStore.fetch()
  }
  // Restore sidebar scroll position after route change re-mounts the component
  if (appStore.sidebarScrollTop > 0 && sidebarNavRef.value) {
    void nextTick(() => {
      if (sidebarNavRef.value) {
        sidebarNavRef.value.scrollTop = appStore.sidebarScrollTop
      }
    })
  } else {
    // First visit: bring the current page's link into view (long admin lists).
    void nextTick(() => revealActiveLink(sidebarNavRef.value))
  }
})

// The phone drawer mounts its own copy of the list each time it opens.
watch(sidebarNavRef, (nav) => {
  if (nav?.closest('[role="dialog"]')) void nextTick(() => revealActiveLink(nav))
})

function revealActiveLink(nav: HTMLElement | null) {
  const link = nav?.querySelector<HTMLElement>('[aria-current="page"]')
  if (!nav || !link) return
  const top = link.getBoundingClientRect().top - nav.getBoundingClientRect().top
  if (top + link.offsetHeight > nav.clientHeight) nav.scrollTop += top - nav.clientHeight / 2
}

onBeforeUnmount(() => {
  if (sidebarNavRef.value) {
    appStore.sidebarScrollTop = sidebarNavRef.value.scrollTop
  }
})
</script>

<style>
/* Brand lockup in the sidebar header: fixed logo on the left, stacked brand title + compact
   version metadata on the right so long version labels never squeeze or clip the site name. */
.sidebar-brand {
  display: flex;
  min-width: 0;
  flex: 1 1 auto;
  align-items: center;
  gap: 10px;
}

.sidebar-brand--collapsed {
  justify-content: center;
}

.sidebar-brand-link {
  display: inline-flex;
  flex: 0 0 auto;
  align-items: center;
  justify-content: center;
  padding: 2px;
  border-radius: calc(var(--ui-radius) * 1.5);
  color: var(--ui-text-highlighted);
  transition: transform 140ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1)), background-color 150ms ease;
}

.sidebar-brand-link:active {
  transform: scale(0.96);
}

@media (hover: hover) and (pointer: fine) {
  .sidebar-brand-link:hover {
    background: color-mix(in oklab, var(--ui-bg-elevated) 55%, transparent);
  }
}

.sidebar-brand-link:focus-visible,
.sidebar-brand-title-link:focus-visible {
  outline: 2px solid var(--ui-border-inverted);
  outline-offset: 1px;
}

.sidebar-brand-meta {
  display: flex;
  min-width: 0;
  flex: 1 1 auto;
  flex-direction: column;
  align-items: flex-start;
  gap: 1px;
}

.sidebar-brand-title-link {
  display: block;
  max-width: 100%;
  border-radius: 4px;
  color: var(--ui-text-highlighted);
  transition: color 150ms ease;
}

.sidebar-logo {
  display: flex;
  width: 28px;
  height: 28px;
  flex: 0 0 28px;
  overflow: hidden;
  border-radius: calc(var(--ui-radius) * 1.5);
  border: 1px solid var(--ui-border-muted);
  background: var(--ui-bg);
}

.sidebar-brand-title {
  display: block;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: 14px;
  line-height: 18px;
  font-weight: 600;
  letter-spacing: -0.015em;
}

/* VersionBadge: quiet metadata line tucked under the site name (amber update state stays). */
.sidebar-version {
  max-width: 100%;
  min-width: 0;
}

.sidebar-version > button {
  gap: 4px;
  max-width: 100%;
  padding: 0 5px;
  border-radius: var(--ui-radius);
  font-size: 11px;
  line-height: 16px;
}

html:not(.dark) .sidebar-version > button:not([class*='bg-amber']) {
  background: var(--ui-bg-elevated);
  color: var(--ui-text-muted);
}

/* The link list scrolls by itself; the search button and the bottom group stay put. */
.sidebar-balance-wrap {
  padding-top: 2px;
}

.sidebar-nav {
  min-height: 0;
  flex: 1 1 auto;
  margin-inline: -16px;
  padding-inline: 16px;
  padding-bottom: 12px;
  overflow-y: auto;
}

/* Balance card live sync breathing ring: mirrors AppHeader's .header-balance indicator. */
.console-sidebar .sidebar-balance-card,
.console-sidebar-drawer .sidebar-balance-card {
  --balance-live: #4ade80;
}

.dark .console-sidebar .sidebar-balance-card,
.dark .console-sidebar-drawer .sidebar-balance-card {
  --balance-live: #9bd4b3;
}

.console-sidebar .sidebar-balance-card::after,
.console-sidebar-drawer .sidebar-balance-card::after {
  content: '';
  position: absolute;
  inset: 0;
  border-radius: inherit;
  corner-shape: inherit;
  opacity: 0;
  pointer-events: none;
}

.console-sidebar .sidebar-balance-card[data-sync='loading']::after,
.console-sidebar-drawer .sidebar-balance-card[data-sync='loading']::after {
  box-shadow:
    inset 0 0 0 1px var(--ui-primary),
    0 0 10px 0 color-mix(in oklab, var(--ui-primary) 50%, transparent);
  animation: sidebar-balance-flash var(--balance-flash, 700ms) ease-in-out infinite;
}

.console-sidebar .sidebar-balance-card[data-sync='fresh']::after,
.console-sidebar-drawer .sidebar-balance-card[data-sync='fresh']::after {
  box-shadow:
    inset 0 0 0 1px var(--balance-live),
    0 0 10px 0 color-mix(in oklab, var(--balance-live) 45%, transparent);
  animation: sidebar-balance-breathe 3.6s ease-in-out infinite;
}

@keyframes sidebar-balance-flash {
  0%,
  100% {
    opacity: 0.1;
  }
  50% {
    opacity: 1;
  }
}

@keyframes sidebar-balance-breathe {
  0%,
  100% {
    opacity: 0.2;
  }
  50% {
    opacity: 0.85;
  }
}

@media (prefers-reduced-motion: reduce) {
  .console-sidebar .sidebar-balance-card[data-sync='loading']::after,
  .console-sidebar .sidebar-balance-card[data-sync='fresh']::after,
  .console-sidebar-drawer .sidebar-balance-card[data-sync='loading']::after,
  .console-sidebar-drawer .sidebar-balance-card[data-sync='fresh']::after {
    animation: none;
    opacity: 0.7;
  }
}

/* Section headers read as quiet labels, never as links. */
.sidebar-section-label {
  padding-top: 14px;
  color: var(--ui-text-muted);
  font-size: 11px;
  font-weight: 600;
  letter-spacing: 0.04em;
}

.sidebar-nav [data-slot='list'] > [data-slot='item']:first-child .sidebar-section-label {
  padding-top: 6px;
}

.sidebar-child-section,
.sidebar-flyout-section {
  padding-top: 10px;
  padding-bottom: 2px;
  color: var(--ui-text-dimmed);
  font-size: 11px;
  font-weight: 500;
  letter-spacing: 0.02em;
  pointer-events: none;
}

/* Custom SVG icon in sidebar: constrain size without overriding uploaded SVG colors */
.sidebar-svg-icon {
  color: currentColor;
  display: block;
}

.sidebar-svg-icon > svg {
  display: block;
  width: 100%;
  height: 100%;
}

.sidebar-secondary {
  display: flex;
  flex-direction: column;
  gap: 4px;
  border-top: 1px solid color-mix(in oklab, var(--ui-border) 75%, transparent);
  padding-top: 8px;
}

/* Subscription status (SubscriptionProgressMini) drawn as a nav row: icon, label, dots. */
.sidebar-subscriptions {
  position: relative;
}

.sidebar-subscriptions > div > button {
  display: flex;
  width: 100%;
  min-height: 32px;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  padding: 6px 10px;
  border-radius: calc(var(--ui-radius) * 1.5);
  background: transparent;
  color: var(--ui-text-muted);
}

@media (hover: hover) and (pointer: fine) {
  .sidebar-subscriptions > div > button:hover {
    background: color-mix(in oklab, var(--ui-bg-elevated) 50%, transparent);
    color: var(--ui-text-highlighted);
  }
}

.sidebar-subscriptions > div > button > svg {
  width: 20px;
  height: 20px;
  color: var(--ui-text-dimmed);
}

.sidebar-subscriptions > div > button span {
  color: var(--ui-text-muted);
}

.sidebar-subscriptions-label {
  position: absolute;
  top: 50%;
  left: 36px;
  translate: 0 -50%;
  overflow: hidden;
  max-width: calc(100% - 96px);
  text-overflow: ellipsis;
  white-space: nowrap;
  pointer-events: none;
  color: var(--ui-text-muted);
  font-size: 14px;
  font-weight: 500;
}

.sidebar-subscriptions > div > div {
  top: auto;
  right: auto;
  bottom: 100%;
  left: 0;
  margin: 0 0 8px;
}

.sidebar-subscriptions--collapsed > div > button {
  justify-content: center;
  padding-inline: 6px;
}

.sidebar-subscriptions--collapsed > div > button > div {
  display: none;
}

.sidebar-subscriptions--collapsed > div > div {
  bottom: 0;
  left: 100%;
  margin: 0 0 0 10px;
}

.console-flyout-list {
  max-height: min(70dvh, 560px);
  overflow-y: auto;
}

/* Desktop width: UDashboardSidebar is resizable with a 15rem default and a 10rem
   minimum, and the stored size survives reloads - that is why the console sidebar
   could read as a narrow strip. Pin the expanded rail to the main sidebar's
   reading width (16rem = 256px) and let collapse alone change it.
   Unlayered CSS beats the component's `w-(--width)` utility, so this wins. */
@media (min-width: 1024px) {
  .console-sidebar:not([data-collapsed='true']) {
    width: 16rem;
  }
}

/* Nav density & Studio quiet active pill (aiforui / Antigravity style):
   clean neutral active surface + hairline edge + crisp highlighted text + primary leading icon.
   Mirror every rule onto `.console-sidebar-drawer` because UDashboardSidebar teleports the
   mobile slideover outside `.console-sidebar`. */
.console-sidebar:not([data-collapsed='true']) [data-slot='link'],
.console-sidebar-drawer [data-slot='link'] {
  min-height: 2.5rem;
  gap: 0.75rem;
  padding: 0.5rem 0.75rem;
  border-radius: 0.625rem;
  font-size: 0.875rem;
  font-weight: 500;
  transition: background-color 140ms cubic-bezier(0.23, 1, 0.32, 1), color 140ms cubic-bezier(0.23, 1, 0.32, 1), transform 120ms cubic-bezier(0.23, 1, 0.32, 1);
}

.console-sidebar [data-slot='link']:active,
.console-sidebar [data-slot='childLink']:active,
.console-sidebar-drawer [data-slot='link']:active,
.console-sidebar-drawer [data-slot='childLink']:active {
  transform: scale(0.985);
}

.console-sidebar [data-slot='link'][aria-current='page'],
.console-sidebar [data-slot='link'][data-active],
.console-sidebar-drawer [data-slot='link'][aria-current='page'],
.console-sidebar-drawer [data-slot='link'][data-active] {
  background-color: var(--signal-nav-active, var(--ui-bg-elevated)) !important;
  color: var(--signal-nav-active-text, var(--ui-text-highlighted)) !important;
  box-shadow: inset 0 0 0 1px var(--ui-border-muted);
}

html.dark .console-sidebar [data-slot='link'][aria-current='page'],
html.dark .console-sidebar [data-slot='link'][data-active],
html.dark .console-sidebar-drawer [data-slot='link'][aria-current='page'],
html.dark .console-sidebar-drawer [data-slot='link'][data-active] {
  background-color: var(--signal-nav-active, var(--ui-bg-elevated)) !important;
  color: var(--signal-nav-active-text, var(--ui-text-highlighted)) !important;
  box-shadow: inset 0 1px 0 rgb(255 255 255 / 0.045), inset 0 0 0 1px rgb(255 255 255 / 0.04);
}

.console-sidebar [data-slot='link'][aria-current='page']::before,
.console-sidebar [data-slot='link'][data-active]::before,
.console-sidebar-drawer [data-slot='link'][aria-current='page']::before,
.console-sidebar-drawer [data-slot='link'][data-active]::before {
  background-color: transparent !important;
}

.console-sidebar [data-slot='link'][aria-current='page'] [data-slot='linkLeadingIcon'],
.console-sidebar [data-slot='link'][data-active] [data-slot='linkLeadingIcon'],
.console-sidebar-drawer [data-slot='link'][aria-current='page'] [data-slot='linkLeadingIcon'],
.console-sidebar-drawer [data-slot='link'][data-active] [data-slot='linkLeadingIcon'] {
  color: var(--ui-text-highlighted) !important;
}

.console-sidebar [data-slot='childLink'][aria-current='page'],
.console-sidebar-drawer [data-slot='childLink'][aria-current='page'] {
  background-color: var(--signal-nav-active, var(--ui-bg-elevated)) !important;
  color: var(--signal-nav-active-text, var(--ui-text-highlighted)) !important;
  font-weight: 500;
}

.console-sidebar:not([data-collapsed='true']) [data-slot='childLink'],
.console-sidebar-drawer [data-slot='childLink'] {
  gap: 0.5rem;
  padding: 0.45rem 0.75rem;
  border-radius: 0.5rem;
  font-size: 0.875rem;
}

/* Touch: finger-sized rows in the phone drawer (40px is a mouse target). */
@media (pointer: coarse) {
  .console-sidebar [data-slot='link'],
  .console-sidebar [data-slot='childLink'],
  .console-sidebar-drawer [data-slot='link'],
  .console-sidebar-drawer [data-slot='childLink'] {
    min-height: 2.75rem;
  }
}

.console-sidebar [data-slot='label'],
.console-sidebar-drawer [data-slot='label'] {
  padding-inline: 0.75rem;
}

/* Phone / tablet drawer. Nuxt UI leaves the slideover at w-full below sm, so the drawer
   covered the whole viewport; cap it and leave a tappable strip of the page behind. */
.console-sidebar-drawer {
  background-color: var(--app-sidebar-bg);
  padding-top: env(safe-area-inset-top, 0px);
  padding-bottom: env(safe-area-inset-bottom, 0px);
  padding-left: env(safe-area-inset-left, 0px);
}

/* On phones, let the drawer body scroll as one continuous list so the pinned balance card
   and bottom secondary links never crush middle L2 nav items (e.g. Tickets / Affiliate). */
.console-sidebar-drawer [data-slot='body'] {
  overflow-y: auto;
  overscroll-behavior: contain;
}

.console-sidebar-drawer .sidebar-nav {
  flex: 0 0 auto;
  overflow-y: visible;
}

.console-sidebar-drawer .sidebar-secondary {
  flex-shrink: 0;
  margin-top: auto;
}

/* Touch screens and narrow phones: nav rows and drawer header button get a 44px target. */
@media (pointer: coarse), (max-width: 639px) {
  .console-sidebar-drawer [data-slot='body'] :is(a, button) {
    min-height: 44px;
  }

  .console-sidebar-drawer [data-slot='header'] button {
    min-width: 44px;
    min-height: 44px;
  }
}

/* Level-1 <-> Level-2 sub-sidebar enter animation: synchronous DOM swap in tests, smooth 140ms directional glide in browsers. */
@keyframes sidebar-subpanel-in {
  from {
    opacity: 0;
    transform: translateX(6px);
  }
  to {
    opacity: 1;
    transform: translateX(0);
  }
}

@keyframes sidebar-subpanel-back-in {
  from {
    opacity: 0;
    transform: translateX(-6px);
  }
  to {
    opacity: 1;
    transform: translateX(0);
  }
}

.sidebar-subpanel-enter {
  animation: sidebar-subpanel-in 140ms cubic-bezier(0.23, 1, 0.32, 1) both;
}

.sidebar-subpanel-enter--back {
  animation-name: sidebar-subpanel-back-in;
}

@media (prefers-reduced-motion: reduce) {
  .sidebar-subpanel-enter,
  .sidebar-subpanel-enter--back {
    animation: none;
  }
}
</style>
