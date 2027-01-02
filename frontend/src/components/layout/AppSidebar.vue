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
      header: 'sidebar-header-slot',
      body: 'sidebar-body-slot min-h-0 overflow-visible',
      footer: 'sidebar-footer lg:border-t lg:border-default',
      content: 'console-sidebar-drawer w-[80vw] max-w-[18.5rem] sm:w-80 sm:max-w-80'
    }"
  >
    <!-- Header: large artistic display wordmark (expanded) or sculptural initial monogram (collapsed). -->
    <template #header="{ collapsed }">
      <SidebarBrandWordmark
        :name="siteName"
        :to="homePath"
        :collapsed="collapsed"
        :version="adminSidebarVersion"
        @navigate="closeMobile"
      />
    </template>

    <template #default="{ collapsed }">
      <!-- Fixed-height top search trigger (exact h-9 shrink-0). -->
      <div v-if="!collapsed" class="sidebar-top-slot flex h-9 shrink-0 items-center">
        <UDashboardSearchButton
          :collapsed="false"
          tooltip
          class="console-search-trigger h-9 w-full rounded-xl px-3 text-[13px] text-muted ring-default focus-visible:ring-primary"
        />
      </div>
      <UDashboardSearchButton
        v-else
        collapsed
        tooltip
        class="console-search-trigger console-search-trigger--collapsed size-9 shrink-0 justify-center rounded-xl ring-default"
      />

      <!-- Fixed compact balance + today-used card (with live sync breathing ring) & 1-click Recharge + Usage CTAs.
           Keep the vertical slot height consistent when collapsed so main navigation icons never jump on the Y axis. -->
      <div
        v-if="showSidebarBalanceCard"
        class="sidebar-balance-slot shrink-0 border-b border-default/65 pb-3"
      >
        <div
          v-if="!collapsed"
          data-testid="sidebar-balance-card"
          class="sidebar-balance-wrap shrink-0 space-y-2"
        >
          <div
            class="sidebar-balance-card relative rounded-xl border transition-colors"
            :class="isActive('/billing') || isActive('/orders') ? 'sidebar-balance-card--active border-accented' : 'border-default'"
            :data-sync="balanceSync"
            :aria-busy="balanceSync === 'loading'"
            :style="{ '--balance-flash': `${FLASH_CYCLE_MS}ms` }"
          >
            <router-link
              to="/billing"
              data-testid="sidebar-balance-link"
              class="sidebar-balance-link block overflow-hidden rounded-[inherit] px-3 py-2.5 transition-colors focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
              @click="closeMobile"
            >
              <div class="flex min-w-0 items-baseline justify-between gap-2">
                <span class="flex min-w-0 items-center gap-1.5 text-[12px] font-medium leading-5 text-muted">
                  <span
                    class="sidebar-balance-dot size-1.5 shrink-0 rounded-full"
                    :class="sidebarBalance <= 0 ? 'bg-warning' : balanceSync === 'loading' ? 'bg-primary' : 'bg-success'"
                    aria-hidden="true"
                  ></span>
                  <span class="min-w-0 truncate">{{ t('connectHub.sidebar.balanceLabel') }}</span>
                </span>
                <span
                  class="shrink-0 font-mono text-[15px] font-semibold leading-5 tracking-tight tabular-nums"
                  :class="sidebarBalance <= 0 ? 'text-warning' : 'text-highlighted'"
                  data-testid="sidebar-balance-value"
                >
                  {{ sidebarFormattedBalance }}
                </span>
              </div>
              <div class="mt-2 flex min-w-0 items-center justify-between gap-2 border-t border-default/60 pt-2 text-[12px] leading-4">
                <span class="min-w-0 truncate text-muted">{{ t('connectHub.sidebar.todayUsedLabel') }}</span>
                <span class="shrink-0 font-mono text-[12.5px] font-medium tabular-nums text-toned" data-testid="sidebar-today-used-value">
                  {{ sidebarFormattedTodayUsed }}
                </span>
              </div>
              <div v-if="sidebarFrozenBalance > 0" class="mt-1.5 flex min-w-0 items-center justify-between gap-2 text-[12px] leading-4">
                <span class="min-w-0 truncate text-muted">{{ t('connectHub.sidebar.frozenLabel') }}</span>
                <span class="shrink-0 font-mono font-medium tabular-nums text-warning">{{ formatSidebarMoney(sidebarFrozenBalance) }}</span>
              </div>
              <div v-else-if="sidebarBonusBalance > 0" class="mt-1.5 flex min-w-0 items-center justify-between gap-2 text-[12px] leading-4">
                <span class="min-w-0 truncate text-muted">{{ t('connectHub.sidebar.bonusLabel') }}</span>
                <span class="shrink-0 font-mono font-medium tabular-nums text-success">{{ formatSidebarMoney(sidebarBonusBalance) }}</span>
              </div>
            </router-link>
          </div>

          <!-- Direct 1-click quick actions under balance: Primary Recharge CTA + Usage. -->
          <div class="grid gap-2" :class="sidebarRechargePath ? 'grid-cols-2' : 'grid-cols-1'">
            <router-link
              v-if="sidebarRechargePath"
              :to="sidebarRechargePath"
              data-testid="sidebar-quick-recharge"
              :data-active="String(isRechargeRouteActive)"
              class="sidebar-cta-primary flex min-h-9 min-w-0 items-center justify-center gap-1.5 rounded-xl px-2.5 text-[13px] font-semibold transition-colors focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
              :class="isRechargeRouteActive
                ? 'bg-primary text-inverted ring-2 ring-primary/35 ring-offset-1 ring-offset-(--app-sidebar-bg)'
                : 'bg-primary text-inverted'"
              @click="closeMobile"
            >
              <UIcon name="i-kubai-currency-dollar" class="size-4 shrink-0" aria-hidden="true" />
              <span class="min-w-0 truncate">{{ t('connectHub.sidebar.recharge') }}</span>
            </router-link>

            <router-link
              to="/usage"
              data-testid="sidebar-quick-usage"
              :data-active="String(isActive('/usage'))"
              class="sidebar-cta-secondary flex min-h-9 min-w-0 items-center justify-center gap-1.5 rounded-xl border px-2.5 text-[13px] font-medium transition-colors focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
              :class="isActive('/usage')
                ? 'sidebar-cta-secondary--active border-accented font-semibold text-highlighted'
                : 'border-default text-toned'"
              @click="closeMobile"
            >
              <UIcon name="i-kubai-chart-line" class="size-4 shrink-0" aria-hidden="true" />
              <span class="min-w-0 truncate">{{ t('connectHub.sidebar.usage') }}</span>
            </router-link>
          </div>
        </div>

        <!-- Collapsed mini balance stack preserving Y-axis alignment of the navigation list below. -->
        <div
          v-else
          data-testid="sidebar-balance-mini"
          class="flex h-[120px] flex-col items-center justify-center gap-2"
        >
          <router-link
            to="/billing"
            :title="`${t('connectHub.sidebar.balanceLabel')} ${sidebarFormattedBalance}`"
            :aria-label="`${t('connectHub.sidebar.balanceLabel')} ${sidebarFormattedBalance}`"
            class="sidebar-mini-wallet flex size-9 items-center justify-center rounded-xl border border-default text-toned transition-colors focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
            @click="closeMobile"
          >
            <UIcon name="i-kubai-wallet" class="size-4" aria-hidden="true" />
          </router-link>
          <router-link
            v-if="sidebarRechargePath"
            :to="sidebarRechargePath"
            :title="t('connectHub.sidebar.recharge')"
            :aria-label="t('connectHub.sidebar.recharge')"
            class="sidebar-cta-primary flex size-9 items-center justify-center rounded-xl bg-primary text-inverted transition-colors focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
            @click="closeMobile"
          >
            <UIcon name="i-kubai-currency-dollar" class="size-4" aria-hidden="true" />
          </router-link>
        </div>
      </div>

      <!-- Expanded desktop & mobile scroll as one continuous nav list (including bottom secondary links)
           so long menus never get sliced by a tall pinned footer; collapsed 4rem rail keeps secondary pinned below. -->
      <nav ref="sidebarNavRef" class="sidebar-nav" :class="{ 'scrollbar-hide': collapsed }" :aria-label="t('common.toggleMenu')">
        <UNavigationMenu
          v-if="mainNavItems.length"
          v-model="expandedGroups"
          :items="collapsed ? collapsedMenuItems : expandedMenuItems"
          :collapsed="collapsed"
          orientation="vertical"
          tooltip
          :popover="{ mode: 'click' }"
        >
          <!-- Leading icon: custom admin SVG, real monochrome brand SVG, or lucide icon. -->
          <template #item-leading="{ item, active, ui }">
            <span
              v-if="item.iconSvg && svgSanitizer"
              data-slot="linkLeadingIcon"
              class="sidebar-svg-icon"
              :class="ui.linkLeadingIcon({ active })"
              v-html="renderSanitizedSvg(item.iconSvg)"
            ></span>
            <span
              v-else-if="item.iconSvg"
              data-slot="linkLeadingIcon"
              class="sidebar-svg-icon"
              :class="ui.linkLeadingIcon({ active })"
              aria-hidden="true"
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

          <!-- Collapsed rail: a group opens its children (with tier headers & icons) beside the rail. -->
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
                    <span
                      v-if="row.iconSvg && svgSanitizer"
                      data-slot="childLinkIcon"
                      class="sidebar-svg-icon"
                      :class="ui.childLinkIcon({ active: row.active })"
                      v-html="renderSanitizedSvg(row.iconSvg)"
                    ></span>
                    <span
                      v-else-if="row.iconSvg"
                      data-slot="childLinkIcon"
                      class="sidebar-svg-icon"
                      :class="ui.childLinkIcon({ active: row.active })"
                      aria-hidden="true"
                    ></span>
                    <AgentBrandIcon
                      v-else-if="row.brandIcon"
                      :icon-key="row.brandIcon"
                      size="inherit"
                      inherit-color
                      data-slot="childLinkIcon"
                      :class="ui.childLinkIcon({ active: row.active })"
                    />
                    <UIcon
                      v-else-if="row.icon"
                      :name="row.icon"
                      data-slot="childLinkIcon"
                      :class="ui.childLinkIcon({ active: row.active })"
                    />
                    <span data-slot="childLinkLabel" :class="ui.childLinkLabel()">{{ row.label }}</span>
                  </ULink>
                </li>
              </template>
            </ul>
          </template>
        </UNavigationMenu>

        <!-- Bottom group inside the continuous scroll container when expanded so middle nav items never get crushed. -->
        <div v-if="!collapsed && (showSubscriptions || secondaryNavItems.length)" class="sidebar-secondary">
          <div v-if="showSubscriptions" class="sidebar-subscriptions">
            <SubscriptionProgressMini />
            <span class="sidebar-subscriptions-label" aria-hidden="true">{{ t('nav.mySubscriptions') }}</span>
          </div>
          <UNavigationMenu
            v-if="secondaryNavItems.length"
            :items="secondaryNavItems"
            :collapsed="false"
            orientation="vertical"
            tooltip
          />
        </div>
      </nav>

      <!-- Collapsed 4rem icon rail keeps secondary links outside overflow-y:auto so right-side flyouts never clip. -->
      <div v-if="collapsed && (showSubscriptions || secondaryNavItems.length)" class="sidebar-secondary">
        <div v-if="showSubscriptions" class="sidebar-subscriptions sidebar-subscriptions--collapsed">
          <SubscriptionProgressMini />
        </div>
        <UNavigationMenu
          v-if="secondaryNavItems.length"
          :items="secondaryNavItems"
          collapsed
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
import { computed, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import type { NavigationMenuItem } from '@nuxt/ui'
import { useAppStore, useAuthStore, useOnboardingStore, useSubscriptionStore, useTeamsStore } from '@/stores'
import { useAdminSettingsStore } from '@/stores/adminSettings'
import { useTicketNotificationStore, type TicketScope } from '@/stores/ticketNotifications'
import SubscriptionProgressMini from '@/components/common/SubscriptionProgressMini.vue'
import AgentBrandIcon from '@/components/docs/AgentBrandIcon.vue'
import { isExternalDocsUrl, INTERNAL_DOCS_URL, resolveDocsUrl } from '@/utils/docsUrl'
import { resolveSiteDisplayName } from '@/utils/siteBrand'
import { LEGACY_RECHARGE_CENTER_MENU_ID } from '@/utils/rechargeCenter'
import { FeatureFlags, isFeatureFlagEnabled, makeSidebarFlag } from '@/utils/featureFlags'
import { useBatchImageAccess } from '@/composables/useBatchImageAccess'
import { useSubsiteOwnerAccess } from '@/composables/useSubsiteOwnerAccess'
import { useSubsiteApplicationAccess } from '@/composables/useSubsiteApplicationAccess'
import { resetTodaySpendCache, useTodaySpendSummary } from '@/composables/useTodaySpendSummary'
import { FLASH_CYCLE_MS, useBalanceSyncIndicator } from '@/composables/useBalanceSyncIndicator'
import { useReleaseChangelog } from '@/composables/useReleaseChangelog'
import { SIDEBAR_TOUR_ANCHORS, SIDEBAR_TOUR_SELECTORS } from '@/components/Guide/anchors'
import SidebarBrandWordmark from './SidebarBrandWordmark.vue'
import UserMenu from './UserMenu.vue'
import { applyFeatureFlags, isOperationsPageActive, useOperationsNavigation } from '@/components/admin/operations/opsNavigation'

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
  /** Optional badge override shown on a collapsible group trigger while closed or collapsed. */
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
const { openChangelog } = useReleaseChangelog()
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
const isTenantIsolated = computed(() => isSubsite.value || authStore.isSubsiteUser)
// Strictly main-site super admins only (and fail-closed until public settings confirm non-subsite):
// never expose platform version to regular users, admin observers, subsite owners, or tenant-isolated sessions.
const adminSidebarVersion = computed(() => {
  if (!settingsLoaded.value || !isAdmin.value || authStore.isAdminObserver || isTenantIsolated.value) return ''
  return (appStore.currentVersion || appStore.siteVersion || appStore.cachedPublicSettings?.version || '').trim()
})
const siteName = computed(() => {
  if (!isSubsite.value && authStore.isSubsiteUser) {
    return resolveSiteDisplayName(
      authStore.user?.tenant_profile?.site_name || appStore.effectiveSiteName || '',
      { isSubsite: true },
    )
  }
  return resolveSiteDisplayName(
    appStore.effectiveSiteName || appStore.cachedPublicSettings?.site_name || appStore.siteName,
    {
      isSubsite: isSubsite.value,
      subsiteDomain: appStore.subsiteDomain,
    },
  )
})
const settingsLoaded = computed(() => appStore.publicSettingsLoaded)
const canProbeSubsiteAccess = computed(
  () =>
    settingsLoaded.value &&
    appStore.cachedPublicSettings?.subsite_enabled === true &&
    !isSubsite.value &&
    !authStore.isSubsiteUser,
)
const showSubscriptions = computed(() => !!authStore.user && subscriptionStore.hasActiveSubscriptions)

// Public-settings flags go through the registry in utils/featureFlags.ts,
// which handles the opt-in vs opt-out fallback when settings haven't loaded
// yet. Admin-only flags (not in public settings) stay inline below.
const flagChannelMonitor = makeSidebarFlag(FeatureFlags.channelMonitor)
const flagPayment = makeSidebarFlag(FeatureFlags.payment)
const flagCrypto = makeSidebarFlag(FeatureFlags.crypto)
const flagAvailableChannels = () =>
  !isTenantIsolated.value && isFeatureFlagEnabled(FeatureFlags.availableChannels)
const flagAffiliate = () => {
  if (!isSubsite.value && authStore.isSubsiteUser) {
    return authStore.user?.tenant_profile?.affiliate_enabled === true
  }
  return isFeatureFlagEnabled(FeatureFlags.affiliate)
}
const flagTeams = makeSidebarFlag(FeatureFlags.teams)
const flagSubsite = makeSidebarFlag(FeatureFlags.subsite)
const flagAITools = makeSidebarFlag(FeatureFlags.aiTools)
const flagRiskControl = makeSidebarFlag(FeatureFlags.riskControl)
const operationsNavigation = useOperationsNavigation()
const flagAdminPayment = () => adminSettingsStore.paymentEnabled
const flagInvoice = () => isFeatureFlagEnabled(FeatureFlags.invoice)
const flagAdminInvoice = () => !isTenantIsolated.value && flagAdminPayment() && flagInvoice()
const flagBatchImageAccess = () => flagAITools() && canUseBatchImage.value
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
const unifiedRechargePath = computed(() => {
  if (!authStore.isSimpleMode && flagPayment()) return '/purchase'
  if (flagCrypto()) return '/deposit'
  if (!authStore.isSimpleMode) return '/redeem'
  return ''
})
const sidebarRechargePath = computed(() => (authStore.isSimpleMode ? '' : unifiedRechargePath.value))
const isRechargeRouteActive = computed(
  () => isActive('/purchase') || isActive('/deposit') || isActive('/redeem'),
)

function buildRechargeNavItem(): NavItem[] {
  if (!unifiedRechargePath.value) return []
  return [{
    path: unifiedRechargePath.value,
    label: t('billing.rechargeChannels.onlineTitle'),
    icon: 'i-kubai-credit-card',
    active: isRechargeRouteActive.value,
  }]
}
const showSidebarBalanceCard = computed(
  () => Boolean(authStore.user) && !isAdmin.value && !authStore.isSimpleMode && !appStore.backendModeEnabled,
)
// Subscription and team-billed calls increase today_actual_cost without changing personal users.balance,
// so tab-return / auto-refresh ticks for those accounts also pass fresh=1 past the 5s reuse window.
const hasAlternativeSpendWallet = computed(
  () => subscriptionStore.hasActiveSubscriptions || (teamsStore?.myTeams?.length ?? 0) > 0,
)

// Custom menu items filtered by visibility (keep legacy embedded recharge-center slot hidden from sidebar)
const customMenuItemsForUser = computed(() => {
  if (isTenantIsolated.value) return []
  const items = appStore.effectiveCustomMenuItems ?? appStore.cachedPublicSettings?.custom_menu_items ?? []
  return items
    .filter((item) => item.visibility === 'user' && item.id !== LEGACY_RECHARGE_CENTER_MENU_ID)
    .sort((a, b) => a.sort_order - b.sort_order)
})

const customUserNavItems = computed<NavItem[]>(() =>
  customMenuItemsForUser.value.map((item): NavItem => ({
    path: `/custom/${item.id}`,
    label: item.label,
    icon: 'i-kubai-file-text',
    iconSvg: item.icon_svg?.trim() || undefined,
  })),
)

interface NavSection {
  id: string
  label: string
  items: NavItem[]
}

// finalizeNav 合并过滤：featureFlag 过滤 + simple 模式过滤。
function finalizeNav(items: NavItem[]): NavItem[] {
  const visible = applyFeatureFlags(items)
  return authStore.isSimpleMode ? visible.filter(item => !item.hideInSimpleMode) : visible
}

// All 6 connect & quick-start guides (monochrome brand icons).
const connectGuideItems = computed<NavItem[]>(() =>
  finalizeNav([
    { path: '/connect/cc-switch', label: t('nav.connectCcSwitch'), brandIcon: 'ccswitch', featureFlag: flagCcsImportVisible },
    { path: '/connect/magpie', label: t('nav.connectMagpie'), brandIcon: 'magpie' },
    { path: '/connect/claude-code', label: t('nav.connectClaudeCode'), brandIcon: 'claude-code' },
    { path: '/connect/codex', label: t('nav.connectCodex'), brandIcon: 'codex' },
    { path: '/connect/deepseek-harness', label: t('nav.connectDeepSeekHarness'), brandIcon: 'deepseek-harness' },
    { path: '/connect/pi', label: t('nav.connectPi'), brandIcon: 'pi' },
  ]),
)

// Flat, 1-click user navigation: daily features live directly in clear sections
// (Workspace -> Recharge & Billing -> AI Tools -> Connect Guide accordion -> Account & Support)
// with zero L2 sub-panel page-swaps.
function buildUserNavItems(): NavItem[] {
  const workspaceItems: NavItem[] = [
    { path: '/dashboard', label: t('nav.dashboard'), icon: 'i-kubai-layout-dashboard' },
    { path: '/keys', label: t('nav.apiKeys'), icon: 'i-kubai-key-round' },
    ...(sidebarCollapsed.value
      ? [{ path: '/usage', label: t('nav.usage'), icon: 'i-kubai-chart-column-increasing', hideInSimpleMode: true }]
      : []),
    { path: '/monitor', label: t('nav.channelStatus'), icon: 'i-kubai-activity', featureFlag: flagChannelMonitor },
    { path: '/available-channels', label: t('nav.availableChannels'), icon: 'i-kubai-layers', hideInSimpleMode: true, featureFlag: flagAvailableChannels },
  ]
  const billingItems: NavItem[] = [
    ...buildRechargeNavItem(),
    {
      path: '/billing',
      label: flagInvoice() ? t('connectHub.sidebar.viewBillingInvoices') : t('nav.billing'),
      icon: 'i-kubai-receipt',
      hideInSimpleMode: true,
      active: isActive('/billing') || isActive('/orders'),
    },
  ]
  const toolItems: NavItem[] = [
    { path: '/infinite-canvas', label: t('nav.infiniteCanvas'), icon: 'i-kubai-frame', featureFlag: flagAITools },
    { path: '/batch-image', label: t('nav.batchImage'), icon: 'i-kubai-images', hideInSimpleMode: true, featureFlag: flagBatchImageAccess },
    { path: '/teams', label: t('nav.teams'), icon: 'i-kubai-users-round', hideInSimpleMode: true, featureFlag: flagTeams },
  ]
  const connectGroup: NavItem[] = connectGuideItems.value.length > 0
    ? [{
        path: '#group-connect',
        label: t('nav.connectGuide'),
        icon: 'i-kubai-plug',
        expandOnly: true,
        children: connectGuideItems.value,
      }]
    : []
  const accountItems: NavItem[] = [
    { path: '/tickets', label: t('tickets.title'), icon: 'i-kubai-message-circle' },
    { path: '/affiliate', label: t('nav.affiliate'), icon: 'i-kubai-user-plus', hideInSimpleMode: true, featureFlag: flagAffiliate },
    { path: '/subsite-admin', label: t('nav.subsiteAdmin'), icon: 'i-kubai-store', hideInSimpleMode: true, featureFlag: flagSubsiteOwner },
    { path: '/profile', label: t('nav.profile'), icon: 'i-kubai-user' },
    { path: '/security', label: t('nav.securityRecords'), icon: 'i-kubai-shield-check' },
    ...customUserNavItems.value,
  ]

  if (authStore.isSimpleMode) {
    return finalizeNav([
      ...workspaceItems,
      ...billingItems,
      ...toolItems,
      ...connectGroup,
      ...accountItems,
    ])
  }

  const result: NavItem[] = []
  const appendSection = (id: string, label: string, items: NavItem[]) => {
    const visible = finalizeNav(items)
    if (visible.length > 0) {
      result.push({ path: id, label, section: true }, ...visible)
    }
  }

  appendSection('#section-workspace', t('nav.sectionWorkspace'), workspaceItems)
  appendSection('#section-billing', t('nav.sectionBilling'), billingItems)
  appendSection('#section-tools', t('nav.sectionTools'), toolItems)
  result.push(...connectGroup)
  appendSection('#section-account', t('nav.sectionAccount'), accountItems)
  return result
}

// Flat children list for admin's in-place collapsible "My Account" group (and collapsed rail flyout).
function buildPersonalNavItems(): NavItem[] {
  return flattenNavSections([
    {
      id: '#section-workspace',
      label: t('nav.sectionWorkspace'),
      items: [
        { path: '/keys', label: t('nav.apiKeys'), icon: 'i-kubai-key-round' },
        { path: '/usage', label: t('nav.usage'), icon: 'i-kubai-chart-column-increasing', hideInSimpleMode: true },
        { path: '/monitor', label: t('nav.channelStatus'), icon: 'i-kubai-activity', featureFlag: flagChannelMonitor },
        { path: '/available-channels', label: t('nav.availableChannels'), icon: 'i-kubai-layers', hideInSimpleMode: true, featureFlag: flagAvailableChannels },
      ],
    },
    {
      id: '#section-billing',
      label: t('nav.sectionBilling'),
      items: [
        ...buildRechargeNavItem(),
        {
          path: '/billing',
          label: flagInvoice() ? t('connectHub.sidebar.viewBillingInvoices') : t('nav.billing'),
          icon: 'i-kubai-receipt',
          hideInSimpleMode: true,
          active: isActive('/billing') || isActive('/orders'),
        },
      ],
    },
    {
      id: '#section-tools',
      label: t('nav.sectionTools'),
      items: [
        { path: '/infinite-canvas', label: t('nav.infiniteCanvas'), icon: 'i-kubai-frame', featureFlag: flagAITools },
        { path: '/batch-image', label: t('nav.batchImage'), icon: 'i-kubai-images', hideInSimpleMode: true, featureFlag: flagBatchImageAccess },
        { path: '/teams', label: t('nav.teams'), icon: 'i-kubai-users-round', hideInSimpleMode: true, featureFlag: flagTeams },
      ],
    },
    {
      id: '#section-connect',
      label: t('nav.connectGuide'),
      items: connectGuideItems.value,
    },
    {
      id: '#section-account',
      label: t('nav.sectionAccount'),
      items: [
        { path: '/tickets', label: t('tickets.title'), icon: 'i-kubai-message-circle' },
        { path: '/affiliate', label: t('nav.affiliate'), icon: 'i-kubai-user-plus', hideInSimpleMode: true, featureFlag: flagAffiliate },
        { path: '/subsite-admin', label: t('nav.subsiteAdmin'), icon: 'i-kubai-store', hideInSimpleMode: true, featureFlag: flagSubsiteOwner },
        { path: '/profile', label: t('nav.profile'), icon: 'i-kubai-user' },
        { path: '/security', label: t('nav.securityRecords'), icon: 'i-kubai-shield-check' },
        ...customUserNavItems.value,
      ],
    },
  ])
}

// User navigation items (for regular users)
const userNavItems = computed((): NavItem[] => buildUserNavItems())

// Personal navigation items (for admin's "My Account" collapsible group & collapsed rail flyout, without Dashboard).
// Admins access 可用渠道 from this section just like regular users — there is no
// separate admin entry, since the page is purely a user-facing view.
const personalNavItems = computed((): NavItem[] => buildPersonalNavItems())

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
    icon: 'i-kubai-file-text',
    iconSvg: cm.icon_svg?.trim() || undefined,
  })),
)

// Lazy-load DOMPurify SVG sanitizer only when at least one visible custom menu item actually
// carries a non-empty icon_svg; v-html stays strictly gated until the sanitizer finishes loading.
const svgSanitizer = shallowRef<((svg: string) => string) | null>(null)
let svgSanitizerLoadPromise: Promise<void> | null = null

function ensureSvgSanitizer() {
  if (svgSanitizer.value || svgSanitizerLoadPromise) return
  svgSanitizerLoadPromise = import('@/utils/sanitize')
    .then(({ sanitizeSvg }) => {
      svgSanitizer.value = sanitizeSvg
    })
    .catch(() => {
      svgSanitizerLoadPromise = null
    })
}

const hasCustomSvgIcon = computed(() =>
  customUserNavItems.value.some((item) => Boolean(item.iconSvg)) ||
  (isAdmin.value && customAdminNavItems.value.some((item) => Boolean(item.iconSvg))),
)

watch(
  hasCustomSvgIcon,
  (needed) => {
    if (needed) ensureSvgSanitizer()
  },
  { immediate: true },
)

const SANITIZED_SVG_CACHE_LIMIT = 100
const sanitizedSvgCache = new Map<string, string>()

function renderSanitizedSvg(rawSvg: unknown): string {
  const sanitizer = svgSanitizer.value
  if (!sanitizer || typeof rawSvg !== 'string') return ''
  const trimmed = rawSvg.trim()
  if (!trimmed) return ''
  const cached = sanitizedSvgCache.get(trimmed)
  if (cached !== undefined) return cached
  const clean = sanitizer(trimmed)
  if (sanitizedSvgCache.size >= SANITIZED_SVG_CACHE_LIMIT) {
    const oldestKey = sanitizedSvgCache.keys().next().value
    if (oldestKey !== undefined) sanitizedSvgCache.delete(oldestKey)
  }
  sanitizedSvgCache.set(trimmed, clean)
  return clean
}

function flattenNavSections(sections: NavSection[]): NavItem[] {
  return sections.flatMap((section) => {
    const visible = finalizeNav(section.items)
    return visible.length ? [{ path: section.id, label: section.label, section: true }, ...visible] : []
  })
}

// Admin collapsible module item builders (also reused as flyout children in the collapsed 4rem icon rail).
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
    { path: '/admin/proxies', label: t('nav.proxies'), icon: 'i-kubai-server' },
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
        { path: '/admin/orders/dashboard', label: t('nav.paymentDashboard'), icon: 'i-kubai-chart-bar-increasing', hideInSimpleMode: true, featureFlag: flagAdminPayment },
        { path: '/admin/orders', label: t('nav.orderManagement'), icon: 'i-kubai-clipboard-list', hideInSimpleMode: true, active: route.path === '/admin/orders', featureFlag: flagAdminPayment },
        { path: '/admin/orders/plans', label: t('nav.paymentPlans'), icon: 'i-kubai-package', hideInSimpleMode: true, featureFlag: flagAdminPayment },
        { path: '/admin/orders/invoices', label: t('nav.invoiceManagement'), icon: 'i-kubai-file-text', hideInSimpleMode: true, featureFlag: flagAdminInvoice },
      ],
    },
    {
      id: '#commerce-topup',
      label: t('nav.adminSubPanelCommerceTopup'),
      items: [
        { path: '/admin/crypto', label: t('nav.cryptoDeposits'), icon: 'i-kubai-wallet', hideInSimpleMode: true },
        { path: '/admin/redeem', label: t('nav.redeemCodes'), icon: 'i-kubai-ticket', hideInSimpleMode: true },
        { path: '/admin/promo-codes', label: t('nav.promoCodes'), icon: 'i-kubai-badge-percent', hideInSimpleMode: true },
        { path: '/admin/subscriptions', label: t('nav.subscriptions'), icon: 'i-kubai-credit-card', hideInSimpleMode: true },
      ],
    },
    {
      id: '#commerce-affiliate',
      label: t('nav.affiliateManagement'),
      items: [
        { path: '/admin/affiliates/invites', label: t('nav.affiliateInviteRecords'), icon: 'i-kubai-user-plus', hideInSimpleMode: true, featureFlag: flagAffiliate },
        { path: '/admin/affiliates/rebates', label: t('nav.affiliateRebateRecords'), icon: 'i-kubai-coins', hideInSimpleMode: true, featureFlag: flagAffiliate },
        { path: '/admin/affiliates/transfers', label: t('nav.affiliateTransferRecords'), icon: 'i-kubai-arrow-left-right', hideInSimpleMode: true, featureFlag: flagAffiliate },
        { path: '/admin/affiliates/withdrawals', label: t('nav.affiliateWithdrawals'), icon: 'i-kubai-banknote', hideInSimpleMode: true, featureFlag: flagAffiliate },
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
        { path: '/admin/risk-control', label: t('nav.contentModeration'), icon: 'i-kubai-shield-alert', featureFlag: flagRiskControl },
        { path: '/admin/ip-risk', label: t('nav.ipRisk'), icon: 'i-kubai-shield-ban', featureFlag: flagRiskControl },
        { path: '/admin/ip-audit', label: t('nav.ipAudit'), icon: 'i-kubai-radar', featureFlag: flagRiskControl },
        { path: '/admin/prompt-audit', label: t('nav.promptAudit'), icon: 'i-kubai-file-search', featureFlag: flagRiskControl },
        { path: '/admin/security-penalties', label: t('nav.securityPenalties'), icon: 'i-lucide-gavel', featureFlag: flagRiskControl },
      ],
    },
    {
      id: '#security-ecosystem',
      label: t('nav.adminSubPanelSecurityEcosystem'),
      items: [
        { path: '/admin/subsites', label: t('nav.subsiteManagement'), icon: 'i-kubai-network', hideInSimpleMode: true, featureFlag: flagSubsite },
        { path: '/admin/teams', label: t('nav.teamManagement'), icon: 'i-kubai-users-round', hideInSimpleMode: true },
        { path: '/admin/announcements', label: t('nav.announcements'), icon: 'i-kubai-megaphone' },
        { path: '/admin/audit-logs', label: t('nav.auditLogs'), icon: 'i-kubai-scroll', hideInSimpleMode: true },
      ],
    },
  ]),
)

function buildSimpleAdminNavItems(): NavItem[] {
  const simpleItems: NavItem[] = [
    { path: '/admin/dashboard', label: t('nav.dashboard'), icon: 'i-kubai-layout-dashboard' },
    {
      path: '/admin/ops-center',
      label: t('opsCenter.title'),
      icon: 'i-kubai-gauge',
      expandOnly: true,
      children: operationsNavigation.value.map(area => ({
        path: area.items[0].path,
        label: t(area.labelKey),
        active: area.items.some(item => isOperationsPageActive(item.path, route.path)),
      })),
    },
    { path: '/admin/groups', label: t('nav.groups'), icon: 'i-kubai-folder' },
    { path: '/admin/accounts', label: t('nav.accounts'), icon: 'i-kubai-globe' },
    { path: '/admin/announcements', label: t('nav.announcements'), icon: 'i-kubai-megaphone' },
    { path: '/admin/tickets', label: t('tickets.adminTitle'), icon: 'i-kubai-message-circle' },
    { path: '/admin/proxies', label: t('nav.proxies'), icon: 'i-kubai-server' },
    {
      path: '/admin/security-audit',
      label: t('nav.securityAudit'),
      icon: 'i-kubai-shield',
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
    { path: '/admin/usage', label: t('nav.usage'), icon: 'i-kubai-chart-column-increasing' },
    { path: '/keys', label: t('nav.apiKeys'), icon: 'i-kubai-key-round' },
    { path: '/admin/settings', label: t('nav.settings'), icon: 'i-kubai-settings' },
    ...customAdminNavItems.value,
  ]
  return finalizeNav(simpleItems)
}

// Admin navigation: always-visible Core Management links + 4 in-place collapsible
// module groups (zero L2 wipeout; also renders as flyout triggers in the 4rem collapsed rail).
const adminNavItems = computed((): NavItem[] => {
  if (authStore.isAdminObserver) {
    return [{ path: '/admin/usage', label: t('nav.usage'), icon: 'i-kubai-chart-column-increasing' }]
  }
  if (authStore.isSimpleMode) {
    return buildSimpleAdminNavItems()
  }

  const mainSections: NavSection[] = [
    {
      id: '#admin-core',
      label: t('nav.adminSectionCore'),
      items: [
        { path: '/admin/dashboard', label: t('nav.dashboard'), icon: 'i-kubai-layout-dashboard' },
        { path: '/admin/users', label: t('nav.users'), icon: 'i-kubai-users', hideInSimpleMode: true },
        { path: '/admin/groups', label: t('nav.groups'), icon: 'i-kubai-folder' },
        { path: '/admin/accounts', label: t('nav.accounts'), icon: 'i-kubai-globe' },
        { path: '/admin/usage', label: t('nav.usage'), icon: 'i-kubai-chart-column-increasing' },
        { path: '/admin/tickets', label: t('tickets.adminTitle'), icon: 'i-kubai-message-circle' },
        { path: '/admin/settings', label: t('nav.settings'), icon: 'i-kubai-settings' },
      ],
    },
    {
      id: '#admin-modules',
      label: t('nav.adminSectionModules'),
      items: [
        ...(adminOpsSubPanelItems.value.length > 0
          ? [{
              path: '/admin/ops-center',
              label: t('opsCenter.title'),
              icon: 'i-kubai-gauge',
              expandOnly: true,
              children: adminOpsSubPanelItems.value,
            }]
          : []),
        ...(adminCommerceSubPanelItems.value.length > 0
          ? [{
              path: '/admin/commerce',
              label: t('nav.adminModuleCommerce'),
              icon: 'i-kubai-landmark',
              hideInSimpleMode: true,
              expandOnly: true,
              children: adminCommerceSubPanelItems.value,
            }]
          : []),
        ...(adminSecuritySubPanelItems.value.length > 0
          ? [{
              path: '/admin/security-audit',
              label: t('nav.adminModuleSecurity'),
              icon: 'i-kubai-shield',
              hideInSimpleMode: true,
              expandOnly: true,
              children: adminSecuritySubPanelItems.value,
            }]
          : []),
        ...(personalNavItems.value.length > 0
          ? [{
              path: '#admin-personal',
              label: t('nav.myAccount'),
              icon: 'i-kubai-user-cog',
              hideInSimpleMode: true,
              expandOnly: true,
              children: personalNavItems.value,
              customBadge: adminPersonalBadge(),
            }]
          : []),
        ...customAdminNavItems.value,
      ],
    },
  ]
  return flattenNavSections(mainSections)
})

/** Admins: in-place collapsible admin menu (usage-only for observers). Users: flat 1-click menu. */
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
      if (!item.children?.length) continue
      const wasOpen = isGroupExpanded(item)
      const isOpen = open.includes(item.path)
      if (wasOpen !== isOpen) {
        groupExpandOverrides.value.set(item.path, isOpen)
      }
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
      const hidden = collapsed || !isGroupExpanded(item)
      return {
        label: item.label,
        icon: item.icon,
        type: 'trigger',
        value: item.path,
        'aria-label': item.label,
        // The group button is highlighted when it hides the current page (rail, or closed).
        active: active && hidden,
        badge: item.customBadge && hidden ? item.customBadge : undefined,
        children: item.children.map((child): NavigationMenuItem => child.section
          ? { type: 'label', label: child.label, value: child.path, class: 'sidebar-child-section' }
          : {
              label: child.label,
              icon: child.iconSvg || child.brandIcon ? undefined : child.icon,
              brandIcon: child.brandIcon,
              iconSvg: child.iconSvg,
              to: child.path,
              value: child.path,
              active: child.active ?? isActive(child.path),
              badge: ticketBadge(child.path),
              ...(child.path === '/teams' && teamsBadge() ? { badge: teamsBadge() } : {}),
              ...tourAttrs(child.path),
              onSelect: () => handleMenuItemClick(child.path)
            })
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

const expandedMenuItems = computed<NavigationMenuItem[]>(() => toMenuItems(mainNavItems.value, false))
const collapsedMenuItems = computed<NavigationMenuItem[]>(() => toMenuItems(mainNavItems.value, true))

interface FlyoutRow {
  key: string
  label: string
  path: string
  icon?: string
  brandIcon?: string
  iconSvg?: string
  section: boolean
  active: boolean
}

/** Rows of a group's flyout on the collapsed rail: tier headers and child links. */
function flyoutRows(item: NavigationMenuItem): FlyoutRow[] {
  return (item.children ?? []).map((child, index) => ({
    key: String(child.value ?? index),
    label: String(child.label ?? ''),
    path: typeof child.to === 'string' ? child.to : '',
    icon: typeof child.icon === 'string' ? child.icon : undefined,
    brandIcon: typeof child.brandIcon === 'string' ? child.brandIcon : undefined,
    iconSvg: typeof child.iconSvg === 'string' ? child.iconSvg : undefined,
    section: child.type === 'label',
    active: !!child.active
  }))
}

function onFlyoutSelect(path: string, close?: () => void) {
  close?.()
  handleMenuItemClick(path)
}

// Bottom group, like the template's Feedback / Help links: docs and the model plaza.
const docUrl = computed(() =>
  isTenantIsolated.value
    ? INTERNAL_DOCS_URL
    : resolveDocsUrl(appStore.effectiveDocUrl ?? appStore.docUrl),
)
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
      icon: 'i-kubai-layout-grid',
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
      icon: 'i-kubai-book-open',
      to: docUrl.value,
      ...(external ? { target: '_blank' as const, rel: 'noopener noreferrer' } : { onSelect: closeMobile }),
      'aria-label': t('nav.docs')
    })
  }
  if (showSubsiteSecondaryEntry.value) {
    items.push({
      label: ownsSubsiteResolved.value ? t('nav.subsiteAdmin') : t('nav.openSubsite'),
      icon: 'i-kubai-store',
      to: ownsSubsiteResolved.value ? '/subsite-admin' : '/subsite-apply',
      active: ownsSubsiteResolved.value ? isActive('/subsite-admin') : isActive('/subsite-apply'),
      ...(subsiteAppPending.value && !ownsSubsiteResolved.value
        ? { badge: { label: t('nav.subsitePendingBadge'), color: 'warning', variant: 'subtle', size: 'sm' } }
        : {}),
      onSelect: closeMobile,
      'aria-label': ownsSubsiteResolved.value ? t('nav.subsiteAdmin') : t('nav.openSubsite')
    })
  }
  if (authStore.user) {
    items.push({
      label: t('nav.changelog'),
      icon: 'i-kubai-history',
      onSelect: () => {
        closeMobile()
        void openChangelog()
      },
      'aria-label': t('nav.changelog')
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
// or the main-site subsite feature flag becomes explicitly enabled after public settings hydrate.
watch(
  [() => authStore.user?.id ?? null, canProbeSubsiteAccess],
  ([userId, subsiteProbeAllowed], [prevUserId, prevSubsiteProbeAllowed]) => {
    const accountChanged = userId !== prevUserId
    const subsiteTurnedOn = subsiteProbeAllowed && !prevSubsiteProbeAllowed
    if (accountChanged) {
      if (showSidebarBalanceCard.value && userId) {
        void refreshTodaySpend(userId, { force: true, fresh: true })
      } else {
        resetTodaySpendCache()
      }
    }
    if ((accountChanged || subsiteTurnedOn) && subsiteProbeAllowed) {
      void refreshSubsiteOwnerAccess()
      if (authStore.user && !authStore.isAdminObserver && !ownsSubsite.value) {
        void refreshSubsiteApplicationAccess()
      }
    }
  }
)

// Keep sidebar "今日已用" in lockstep with every live balance refresh (/auth/me on focus,
// visibilitychange, background auto-refresh, or post-action forced refresh).
watch(
  () => authStore.userSyncSeq ?? 0,
  (seq, prevSeq) => {
    if (seq <= 0 || seq === prevSeq) return
    const userId = authStore.user?.id
    if (!showSidebarBalanceCard.value || !userId) return
    const walletChanged = Boolean(authStore.lastUserSyncWalletChanged)
    const needFresh = walletChanged || hasAlternativeSpendWallet.value
    void refreshTodaySpend(userId, { force: walletChanged, fresh: needFresh })
  }
)

watch(showSidebarBalanceCard, (visible) => {
  const userId = authStore.user?.id
  if (visible && userId && todayCostUserId.value !== userId) {
    void refreshTodaySpend(userId, { fresh: true })
  }
})

function isEditableEventTarget(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false
  const tag = target.tagName
  return tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || target.isContentEditable
}

function handleSidebarShortcut(event: KeyboardEvent) {
  if (!(event.metaKey || event.ctrlKey) || event.altKey || event.shiftKey) return
  if (event.key !== '\\' && event.code !== 'Backslash') return
  if (isEditableEventTarget(event.target)) return
  event.preventDefault()
  sidebarCollapsed.value = !sidebarCollapsed.value
}

onMounted(() => {
  if (typeof window !== 'undefined') {
    window.addEventListener('keydown', handleSidebarShortcut)
  }
  if (isFeatureFlagEnabled(FeatureFlags.aiTools)) {
    void refreshBatchImageAccess()
  }
  if (canProbeSubsiteAccess.value) {
    void refreshSubsiteOwnerAccess()
    if (authStore.user && !authStore.isAdminObserver && !ownsSubsite.value) {
      void refreshSubsiteApplicationAccess()
    }
  }
  if (authStore.user && !authStore.isSimpleMode && !appStore.backendModeEnabled && isFeatureFlagEnabled(FeatureFlags.teams)) {
    void teamsStore.fetchMyInvitations().catch(() => {})
  }
  if (showSidebarBalanceCard.value && authStore.user?.id) {
    void refreshTodaySpend(authStore.user.id, { fresh: true })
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
  if (typeof window !== 'undefined') {
    window.removeEventListener('keydown', handleSidebarShortcut)
  }
  if (sidebarNavRef.value) {
    appStore.sidebarScrollTop = sidebarNavRef.value.scrollTop
  }
})
</script>

<style>
/* Top-rail header & vertical rhythm across desktop expanded, collapsed 4rem rail, and mobile drawer. */
.console-sidebar .sidebar-header-slot,
.console-sidebar-drawer .sidebar-header-slot {
  padding-inline: 1rem;
}

.console-sidebar[data-collapsed='true'] .sidebar-header-slot {
  justify-content: center;
  padding-inline: 0.75rem;
}

.console-sidebar .sidebar-body-slot,
.console-sidebar-drawer .sidebar-body-slot {
  gap: 0.75rem;
  padding-top: 0.25rem;
}

.console-sidebar[data-collapsed='true'] .sidebar-body-slot {
  align-items: center;
  padding-inline: 0.75rem;
}

/* Search button: quiet hairline surface pill that stays distinct on the tinted rail without competing with primary CTAs. */
html:not(.dark) .console-sidebar .console-search-trigger,
html:not(.dark) .console-sidebar-drawer .console-search-trigger {
  background-color: var(--ui-bg);
  color: var(--ui-text-muted);
  box-shadow: inset 0 0 0 1px var(--ui-border);
}

html.dark .console-sidebar .console-search-trigger,
html.dark .console-sidebar-drawer .console-search-trigger {
  background-color: var(--ui-bg);
  color: var(--ui-text-muted);
  box-shadow:
    inset 0 1px 0 rgb(255 255 255 / 0.04),
    inset 0 0 0 1px var(--ui-border);
}

.console-sidebar .console-search-trigger--collapsed {
  width: 36px;
  height: 36px;
  padding: 0;
}

html:not(.dark) .console-sidebar .console-search-trigger kbd,
html:not(.dark) .console-sidebar-drawer .console-search-trigger kbd {
  min-width: 1.25rem;
  height: 1.25rem;
  padding-inline: 0.3125rem;
  background-color: var(--ui-bg-elevated);
  color: var(--ui-text-toned);
  font-size: 0.625rem;
  font-weight: 600;
  letter-spacing: 0.02em;
  box-shadow: inset 0 0 0 1px color-mix(in oklab, var(--ui-border-accented) 80%, transparent);
}

html.dark .console-sidebar .console-search-trigger kbd,
html.dark .console-sidebar-drawer .console-search-trigger kbd {
  min-width: 1.25rem;
  height: 1.25rem;
  padding-inline: 0.3125rem;
  background-color: var(--ui-bg-elevated);
  color: var(--ui-text-muted);
  font-size: 0.625rem;
  font-weight: 600;
  letter-spacing: 0.02em;
  box-shadow: inset 0 0 0 1px rgb(255 255 255 / 0.1);
}

@media (hover: hover) and (pointer: fine) {
  html:not(.dark) .console-sidebar .console-search-trigger:hover,
  html:not(.dark) .console-sidebar-drawer .console-search-trigger:hover {
    background-color: var(--ui-bg);
    color: var(--ui-text);
    box-shadow: inset 0 0 0 1px var(--ui-border-accented);
  }

  html.dark .console-sidebar .console-search-trigger:hover,
  html.dark .console-sidebar-drawer .console-search-trigger:hover {
    background-color: var(--ui-bg-muted);
    color: var(--ui-text);
    box-shadow:
      inset 0 1px 0 rgb(255 255 255 / 0.06),
      inset 0 0 0 1px var(--ui-border-accented);
  }
}

/* Balance card & quick CTAs: hairline hierarchy so the single primary Recharge CTA leads cleanly. */
.sidebar-balance-wrap {
  padding-top: 0;
}

html:not(.dark) .console-sidebar .sidebar-balance-card,
html:not(.dark) .console-sidebar-drawer .sidebar-balance-card {
  background-color: var(--ui-bg);
  border-color: var(--ui-border);
  box-shadow: 0 1px 2px rgb(15 23 42 / 0.04);
}

html.dark .console-sidebar .sidebar-balance-card,
html.dark .console-sidebar-drawer .sidebar-balance-card {
  background-color: var(--ui-bg);
  border-color: var(--ui-border);
  box-shadow: inset 0 1px 0 rgb(255 255 255 / 0.05);
}

html:not(.dark) .console-sidebar .sidebar-balance-card--active,
html:not(.dark) .console-sidebar-drawer .sidebar-balance-card--active {
  border-color: color-mix(in oklab, var(--ui-primary) 42%, var(--ui-border-accented));
}

html.dark .console-sidebar .sidebar-balance-card--active,
html.dark .console-sidebar-drawer .sidebar-balance-card--active {
  border-color: color-mix(in oklab, var(--ui-primary) 48%, var(--ui-border-accented));
}

html:not(.dark) .console-sidebar .sidebar-cta-primary,
html:not(.dark) .console-sidebar-drawer .sidebar-cta-primary {
  box-shadow:
    inset 0 1px 0 rgb(255 255 255 / 0.18),
    0 1px 2px color-mix(in oklab, var(--ui-primary) 28%, transparent);
}

html.dark .console-sidebar .sidebar-cta-primary,
html.dark .console-sidebar-drawer .sidebar-cta-primary {
  box-shadow:
    inset 0 1px 0 rgb(255 255 255 / 0.24),
    0 1px 3px rgb(0 0 0 / 0.45);
}

html:not(.dark) .console-sidebar .sidebar-cta-secondary,
html:not(.dark) .console-sidebar-drawer .sidebar-cta-secondary,
html:not(.dark) .console-sidebar .sidebar-mini-wallet {
  background-color: var(--ui-bg);
  border-color: var(--ui-border);
  box-shadow: none;
}

html.dark .console-sidebar .sidebar-cta-secondary,
html.dark .console-sidebar-drawer .sidebar-cta-secondary,
html.dark .console-sidebar .sidebar-mini-wallet {
  background-color: var(--ui-bg-muted);
  border-color: var(--ui-border);
  box-shadow: inset 0 1px 0 rgb(255 255 255 / 0.045);
}

html:not(.dark) .console-sidebar .sidebar-cta-secondary--active,
html:not(.dark) .console-sidebar-drawer .sidebar-cta-secondary--active {
  border-color: color-mix(in oklab, var(--ui-primary) 42%, var(--ui-border-accented));
  box-shadow: 0 0 0 1px color-mix(in oklab, var(--ui-border-accented) 85%, transparent);
}

html.dark .console-sidebar .sidebar-cta-secondary--active,
html.dark .console-sidebar-drawer .sidebar-cta-secondary--active {
  background-color: var(--ui-bg-elevated);
  border-color: var(--ui-border-accented);
  box-shadow: inset 0 1px 0 rgb(255 255 255 / 0.065);
}

@media (hover: hover) and (pointer: fine) {
  html:not(.dark) .console-sidebar .sidebar-balance-link:hover,
  html:not(.dark) .console-sidebar-drawer .sidebar-balance-link:hover {
    background-color: color-mix(in oklab, var(--ui-bg-elevated) 55%, var(--ui-bg));
  }

  html.dark .console-sidebar .sidebar-balance-link:hover,
  html.dark .console-sidebar-drawer .sidebar-balance-link:hover {
    background-color: var(--ui-bg-muted);
  }

  .console-sidebar .sidebar-cta-primary:hover,
  .console-sidebar-drawer .sidebar-cta-primary:hover {
    filter: brightness(1.06);
  }

  html:not(.dark) .console-sidebar .sidebar-cta-secondary:hover,
  html:not(.dark) .console-sidebar-drawer .sidebar-cta-secondary:hover,
  html:not(.dark) .console-sidebar .sidebar-mini-wallet:hover {
    background-color: color-mix(in oklab, var(--ui-bg-elevated) 72%, var(--ui-bg));
    border-color: var(--ui-border-accented);
    color: var(--ui-text-highlighted);
  }

  html.dark .console-sidebar .sidebar-cta-secondary:hover,
  html.dark .console-sidebar-drawer .sidebar-cta-secondary:hover,
  html.dark .console-sidebar .sidebar-mini-wallet:hover {
    background-color: var(--ui-bg-elevated);
    border-color: var(--ui-border-accented);
    color: var(--ui-text-highlighted);
  }
}

/* The link list scrolls by itself; the search button and the bottom group stay put. */

.sidebar-nav {
  display: flex;
  flex-direction: column;
  min-height: 0;
  flex: 1 1 auto;
  margin-inline: -16px;
  padding-inline: 16px;
  padding-bottom: 12px;
  overflow-y: auto;
  overscroll-behavior: contain;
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
  animation: sidebar-balance-breathe 3.6s ease-in-out 2 forwards;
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
  padding-top: 16px;
  color: var(--ui-text-muted);
  font-size: 12px;
  font-weight: 500;
  letter-spacing: 0.01em;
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

.sidebar-nav [data-slot='childList'] > [data-slot='childItem']:first-child .sidebar-child-section {
  padding-top: 4px;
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
  flex-shrink: 0;
  gap: 4px;
  margin-top: auto;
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

/* Nav density & three-step depth hierarchy:
   - Light mode: recessed sidebar rail -> clear hover tint -> elevated #ffffff active pill
     with crisp border + soft drop shadow + 3px theme-primary accent bar + primary leading icon.
   - Dark mode: calm matte-carbon #1e1e21 raised pill with subtle top light rim on #0c0c0c rail.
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
  transition: background-color 140ms cubic-bezier(0.23, 1, 0.32, 1), color 140ms cubic-bezier(0.23, 1, 0.32, 1), box-shadow 140ms cubic-bezier(0.23, 1, 0.32, 1), transform 120ms cubic-bezier(0.23, 1, 0.32, 1);
}

/* Harmonize collapsed 4rem icon-rail active/hover pills with the rounded-xl squircle tiles above. */
.console-sidebar[data-collapsed='true'] [data-slot='link'] {
  border-radius: 0.625rem;
  transition: background-color 140ms cubic-bezier(0.23, 1, 0.32, 1), color 140ms cubic-bezier(0.23, 1, 0.32, 1), box-shadow 140ms cubic-bezier(0.23, 1, 0.32, 1), transform 120ms cubic-bezier(0.23, 1, 0.32, 1);
}

.console-sidebar [data-slot='link']:active,
.console-sidebar [data-slot='childLink']:active,
.console-sidebar-drawer [data-slot='link']:active,
.console-sidebar-drawer [data-slot='childLink']:active {
  transform: scale(0.985);
}

/* Middle depth layer: clear hover feedback on unselected rows (mouse pointers only). */
@media (hover: hover) and (pointer: fine) {
  html:not(.dark) .console-sidebar [data-slot='link']:not([aria-current='page']):not([data-active]):hover,
  html:not(.dark) .console-sidebar [data-slot='childLink']:not([aria-current='page']):not([data-active]):hover,
  html:not(.dark) .console-sidebar-drawer [data-slot='link']:not([aria-current='page']):not([data-active]):hover,
  html:not(.dark) .console-sidebar-drawer [data-slot='childLink']:not([aria-current='page']):not([data-active]):hover {
    background-color: var(--signal-nav-hover, color-mix(in oklab, var(--ui-color-neutral-200) 70%, transparent)) !important;
    color: var(--ui-text-highlighted);
  }

  html.dark .console-sidebar [data-slot='link']:not([aria-current='page']):not([data-active]):hover,
  html.dark .console-sidebar [data-slot='childLink']:not([aria-current='page']):not([data-active]):hover,
  html.dark .console-sidebar-drawer [data-slot='link']:not([aria-current='page']):not([data-active]):hover,
  html.dark .console-sidebar-drawer [data-slot='childLink']:not([aria-current='page']):not([data-active]):hover {
    background-color: var(--signal-nav-hover, #17171a) !important;
    color: var(--ui-text-highlighted);
  }

  .console-sidebar [data-slot='link']:not([aria-current='page']):not([data-active]):hover::before,
  .console-sidebar [data-slot='childLink']:not([aria-current='page']):not([data-active]):hover::before,
  .console-sidebar-drawer [data-slot='link']:not([aria-current='page']):not([data-active]):hover::before,
  .console-sidebar-drawer [data-slot='childLink']:not([aria-current='page']):not([data-active]):hover::before {
    background-color: transparent !important;
  }
}

/* Top depth layer (Light): crisp lifted white capsule + hairline border + subtle shadow + primary accent. */
html:not(.dark) .console-sidebar [data-slot='link'][aria-current='page'],
html:not(.dark) .console-sidebar [data-slot='link'][data-active],
html:not(.dark) .console-sidebar-drawer [data-slot='link'][aria-current='page'],
html:not(.dark) .console-sidebar-drawer [data-slot='link'][data-active] {
  position: relative;
  background-color: var(--signal-nav-active, #ffffff) !important;
  color: var(--signal-nav-active-text, var(--ui-text-highlighted)) !important;
  font-weight: 600;
  box-shadow:
    0 1px 3px rgb(15 23 42 / 0.08),
    0 1px 1px rgb(15 23 42 / 0.04),
    0 0 0 1px color-mix(in oklab, var(--ui-border-accented) 90%, transparent);
}

html:not(.dark) .console-sidebar:not([data-collapsed='true']) [data-slot='link'][aria-current='page']::after,
html:not(.dark) .console-sidebar:not([data-collapsed='true']) [data-slot='link'][data-active]::after,
html:not(.dark) .console-sidebar-drawer [data-slot='link'][aria-current='page']::after,
html:not(.dark) .console-sidebar-drawer [data-slot='link'][data-active]::after {
  content: '';
  position: absolute;
  left: 0;
  top: 50%;
  width: 3px;
  height: 18px;
  transform: translateY(-50%);
  border-radius: 0 9999px 9999px 0;
  corner-shape: round;
  background-color: var(--ui-primary);
  pointer-events: none;
}

/* Top depth layer (Dark): preserve matte-carbon #1e1e21 raised capsule + top hairline rim. */
html.dark .console-sidebar [data-slot='link'][aria-current='page'],
html.dark .console-sidebar [data-slot='link'][data-active],
html.dark .console-sidebar-drawer [data-slot='link'][aria-current='page'],
html.dark .console-sidebar-drawer [data-slot='link'][data-active] {
  background-color: var(--signal-nav-active, var(--ui-bg-elevated)) !important;
  color: var(--signal-nav-active-text, var(--ui-text-highlighted)) !important;
  font-weight: 600;
  box-shadow: inset 0 1px 0 rgb(255 255 255 / 0.055), inset 0 0 0 1px rgb(255 255 255 / 0.05);
}

.console-sidebar [data-slot='link'][aria-current='page']::before,
.console-sidebar [data-slot='link'][data-active]::before,
.console-sidebar-drawer [data-slot='link'][aria-current='page']::before,
.console-sidebar-drawer [data-slot='link'][data-active]::before {
  background-color: transparent !important;
}

html:not(.dark) .console-sidebar [data-slot='link'][aria-current='page'] [data-slot='linkLeadingIcon'],
html:not(.dark) .console-sidebar [data-slot='link'][data-active] [data-slot='linkLeadingIcon'],
html:not(.dark) .console-sidebar-drawer [data-slot='link'][aria-current='page'] [data-slot='linkLeadingIcon'],
html:not(.dark) .console-sidebar-drawer [data-slot='link'][data-active] [data-slot='linkLeadingIcon'],
html:not(.dark) .console-sidebar [data-slot='childLink'][aria-current='page'] [data-slot='childLinkIcon'],
html:not(.dark) .console-sidebar [data-slot='childLink'][data-active] [data-slot='childLinkIcon'],
html:not(.dark) .console-sidebar-drawer [data-slot='childLink'][aria-current='page'] [data-slot='childLinkIcon'],
html:not(.dark) .console-sidebar-drawer [data-slot='childLink'][data-active] [data-slot='childLinkIcon'] {
  color: var(--ui-primary) !important;
}

html.dark .console-sidebar [data-slot='link'][aria-current='page'] [data-slot='linkLeadingIcon'],
html.dark .console-sidebar [data-slot='link'][data-active] [data-slot='linkLeadingIcon'],
html.dark .console-sidebar-drawer [data-slot='link'][aria-current='page'] [data-slot='linkLeadingIcon'],
html.dark .console-sidebar-drawer [data-slot='link'][data-active] [data-slot='linkLeadingIcon'],
html.dark .console-sidebar [data-slot='childLink'][aria-current='page'] [data-slot='childLinkIcon'],
html.dark .console-sidebar [data-slot='childLink'][data-active] [data-slot='childLinkIcon'],
html.dark .console-sidebar-drawer [data-slot='childLink'][aria-current='page'] [data-slot='childLinkIcon'],
html.dark .console-sidebar-drawer [data-slot='childLink'][data-active] [data-slot='childLinkIcon'] {
  color: var(--ui-text-highlighted) !important;
}

html:not(.dark) .console-sidebar [data-slot='childLink'][aria-current='page'],
html:not(.dark) .console-sidebar [data-slot='childLink'][data-active],
html:not(.dark) .console-sidebar-drawer [data-slot='childLink'][aria-current='page'],
html:not(.dark) .console-sidebar-drawer [data-slot='childLink'][data-active] {
  background-color: var(--signal-nav-active, #ffffff) !important;
  color: var(--signal-nav-active-text, var(--ui-text-highlighted)) !important;
  font-weight: 600;
  box-shadow:
    0 1px 3px rgb(15 23 42 / 0.08),
    0 0 0 1px color-mix(in oklab, var(--ui-border-accented) 90%, transparent);
}

html.dark .console-sidebar [data-slot='childLink'][aria-current='page'],
html.dark .console-sidebar [data-slot='childLink'][data-active],
html.dark .console-sidebar-drawer [data-slot='childLink'][aria-current='page'],
html.dark .console-sidebar-drawer [data-slot='childLink'][data-active] {
  background-color: var(--signal-nav-active, var(--ui-bg-elevated)) !important;
  color: var(--signal-nav-active-text, var(--ui-text-highlighted)) !important;
  font-weight: 600;
  box-shadow: inset 0 1px 0 rgb(255 255 255 / 0.055), inset 0 0 0 1px rgb(255 255 255 / 0.05);
}

.console-sidebar:not([data-collapsed='true']) [data-slot='childLink'],
.console-sidebar-drawer [data-slot='childLink'] {
  gap: 0.5rem;
  padding: 0.45rem 0.75rem;
  border-radius: 0.5rem;
  font-size: 0.875rem;
}

.console-sidebar:not([data-collapsed='true']) [data-slot='childList'] [data-slot='link'],
.console-sidebar-drawer [data-slot='childList'] [data-slot='link'] {
  min-height: 2.25rem;
  gap: 0.625rem;
  padding: 0.375rem 0.625rem;
  font-size: 0.8125rem;
}

.console-sidebar:not([data-collapsed='true']) [data-slot='childList'] [data-slot='linkLeadingIcon'],
.console-sidebar-drawer [data-slot='childList'] [data-slot='linkLeadingIcon'] {
  width: 1rem;
  height: 1rem;
}

/* Touch: finger-sized rows in the phone drawer (40px is a mouse target). */
@media (pointer: coarse) {
  .console-sidebar [data-slot='link'],
  .console-sidebar [data-slot='childLink'],
  .console-sidebar:not([data-collapsed='true']) [data-slot='childList'] [data-slot='link'],
  .console-sidebar-drawer [data-slot='link'],
  .console-sidebar-drawer [data-slot='childLink'],
  .console-sidebar-drawer [data-slot='childList'] [data-slot='link'] {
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
</style>
