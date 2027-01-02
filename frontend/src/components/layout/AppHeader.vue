<template>
  <!-- UDashboardNavbar: collapse + page title on the left; page actions, notifications,
       light / dark and balance on the right. Pages fill the targets below through their
       header component or <PageNavbar> / <PageToolbar> (see dashboardFrame.ts). -->
  <UDashboardNavbar
    as="header"
    class="console-navbar signal-header relative z-40 bg-(--app-page-bg)/98"
    :ui="{ right: 'gap-1.5 sm:gap-2', left: 'min-w-0 flex-1' }"
  >
    <!-- Phones: opens the sidebar drawer (UDashboardSidebarToggle). -->
    <template #toggle>
      <UDashboardSidebarToggle data-test="sidebar-toggle" class="-ms-1.5" />
    </template>

    <template #leading>
      <UDashboardSidebarCollapse
        data-test="sidebar-collapse"
        class="-ms-1.5"
        :title="sidebarCollapseTitle"
        :aria-label="sidebarCollapseTitle"
      />
    </template>

    <template #title>
      <span v-if="!titleClaim?.slot" class="min-w-0 truncate" :title="pageTitle">{{ pageTitle }}</span>
      <span :id="FRAME_TARGETS.title" class="console-navbar-target"></span>
    </template>

    <template #trailing>
      <span :id="FRAME_TARGETS.titleTrailing" class="console-navbar-trailing"></span>
    </template>

    <template #right>
      <span :id="FRAME_TARGETS.actions" class="console-navbar-actions"></span>

      <!-- The sidebar search is inside a drawer below lg. -->
      <UDashboardSearchButton
        collapsed
        :kbds="[]"
        :label="t('common.search')"
        data-test="header-search"
        class="header-search size-10 shrink-0 justify-center rounded-xl lg:hidden"
      />
      <AnnouncementBell v-if="user" class="header-bell" />

      <!-- Light / dark (UColorModeButton): the icon shows the mode in force on <html>. -->
      <UButton
        data-test="theme-toggle"
        color="neutral"
        variant="ghost"
        square
        class="hidden sm:inline-flex"
        :icon="colorMode.isDark.value ? 'i-kubai-moon' : 'i-kubai-sun'"
        :title="themeToggleLabel"
        :aria-label="themeToggleLabel"
        @click="colorMode.toggle()"
      />

      <!-- Balance; hidden on expanded desktop when the sidebar already displays the user's balance card.
           Opens on 500ms hover (with 200ms leave buffer) or click/tap, and toggles closed cleanly on touch. -->
      <div
        v-if="showHeaderBalance"
        ref="headerBalanceRef"
        class="header-balance group relative hidden items-center gap-1.5 sm:flex"
        :class="[
          hideHeaderBalanceOnExpandedDesktop ? 'lg:hidden' : '',
          {
            'header-balance--open': balancePopoverOpen,
            'header-balance--dismissed': balancePopoverDismissed,
          },
        ]"
        tabindex="0"
        role="button"
        :aria-expanded="balancePopoverOpen"
        :data-sync="balanceSync"
        :aria-busy="balanceSync === 'loading'"
        :style="{ '--balance-flash': `${FLASH_CYCLE_MS}ms` }"
        :aria-label="`${balanceAvailableText} ${formatHeaderMoney(availableBalance)}`"
        @mouseenter="onBalanceMouseEnter"
        @mouseleave="onBalanceMouseLeave"
        @click="onBalanceClick"
        @keydown.enter.prevent="onBalanceClick"
        @keydown.space.prevent="onBalanceClick"
        @keydown.esc.stop="closeBalancePopover"
        @focusout="onBalanceFocusOut"
      >
        <UIcon name="i-kubai-wallet" class="size-4 shrink-0 text-dimmed" />
        <span class="header-balance-value">{{ formatHeaderMoney(availableBalance) }}</span>
        <span v-if="frozenBalance > 0" class="header-balance-frozen hidden xl:inline">{{ balanceFrozenLabel }}</span>
        <div
          class="header-balance-detail"
          data-testid="header-balance-detail"
          @mouseenter="cancelBalanceCloseTimer"
          @mouseleave="onBalanceMouseLeave"
          @click.stop
        >
          <div class="flex items-center justify-between">
            <span class="text-muted">{{ balanceAvailableText }}</span>
            <span class="font-medium text-highlighted">{{ formatHeaderMoney(availableBalance) }}</span>
          </div>
          <div class="mt-2 flex items-center justify-between">
            <span class="text-muted">{{ balanceFrozenText }}</span>
            <span class="font-medium text-warning">{{ formatHeaderMoney(frozenBalance) }}</span>
          </div>
          <div class="mt-2 flex items-center justify-between border-t border-default pt-2">
            <span class="text-muted">{{ balanceTotalText }}</span>
            <span class="font-semibold text-highlighted">{{ formatHeaderMoney(totalBalance) }}</span>
          </div>
          <div
            v-if="showSubsiteBonus"
            class="mt-2 flex items-center justify-between border-t border-dashed border-default pt-2"
            data-testid="header-subsite-bonus"
          >
            <span class="text-muted">{{ balanceSubsiteBonusText }}</span>
            <span class="font-semibold text-(--app-amount-positive)">
              {{ formatHeaderMoney(subsiteBonusBalance) }}
            </span>
          </div>
          <div
            v-if="headerRechargeLinks.length > 0"
            class="mt-2.5 border-t border-default pt-2.5"
            data-testid="header-balance-quick-recharge"
          >
            <p class="mb-1.5 text-[11px] font-medium text-dimmed">{{ quickRechargeHeading }}</p>
            <div class="grid grid-cols-2 gap-1.5">
              <router-link
                v-for="item in headerRechargeLinks"
                :key="item.to"
                :to="item.to"
                class="flex items-center gap-1.5 rounded-lg border border-default/80 bg-elevated/45 px-2 py-1.5 text-[11.5px] font-medium text-default transition-colors hover:border-primary/45 hover:bg-elevated hover:text-highlighted focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-primary"
                @click="blurHeaderBalance"
              >
                <UIcon :name="item.icon" :class="['size-3.5 shrink-0', item.iconClass]" aria-hidden="true" />
                <span class="truncate">{{ item.label }}</span>
              </router-link>
            </div>
          </div>
        </div>
      </div>

      <!-- Phones: the user menu (the sidebar footer has it on desktop). -->
      <UserMenu variant="header" />
    </template>
  </UDashboardNavbar>

  <OperationsAreaNav />

  <!-- UDashboardToolbar: shown only while a page puts something in it (CSS :has below). -->
  <UDashboardToolbar
    class="console-toolbar relative z-30 bg-(--app-page-bg)"
    :ui="{ root: 'overflow-visible flex-wrap gap-y-2 py-2' }"
  >
    <div :id="FRAME_TARGETS.toolbarStart" class="console-toolbar-start"></div>
    <div :id="FRAME_TARGETS.toolbarEnd" class="console-toolbar-end"></div>
  </UDashboardToolbar>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { useLocale } from '@nuxt/ui/composables/useLocale'
import { useAuthStore, useAppStore } from '@/stores'
import { useAdminSettingsStore } from '@/stores/adminSettings'
import { FLASH_CYCLE_MS, useBalanceSyncIndicator } from '@/composables/useBalanceSyncIndicator'
import AnnouncementBell from '@/components/common/AnnouncementBell.vue'
import { useSiteColorMode } from '@/composables/useSiteTheme'
import UserMenu from './UserMenu.vue'
import OperationsAreaNav from './OperationsAreaNav.vue'
import { FRAME_TARGETS, useDashboardFrame } from './dashboardFrame'

const route = useRoute()
const { t } = useI18n()
const { t: uiT } = useLocale()
const appStore = useAppStore()
const authStore = useAuthStore()
const adminSettingsStore = useAdminSettingsStore()
const colorMode = useSiteColorMode()
const frame = useDashboardFrame()

const user = computed(() => authStore.user)
const isAdminRoute = computed(() => route.path === '/admin' || route.path.startsWith('/admin/'))
const showHeaderBalance = computed(() => Boolean(user.value) && !(authStore.isAdmin && isAdminRoute.value))
const sidebarShowsBalanceCard = computed(
  () => Boolean(user.value) && !authStore.isAdmin && !authStore.isSimpleMode && !appStore.backendModeEnabled
)
const hideHeaderBalanceOnExpandedDesktop = computed(
  () => sidebarShowsBalanceCard.value && !appStore.sidebarCollapsed
)
const isMacPlatform = typeof navigator !== 'undefined' && /mac|iphone|ipad|ipod/i.test(navigator.platform || navigator.userAgent || '')
const sidebarShortcutText = isMacPlatform ? '⌘\\' : 'Ctrl+\\'
const sidebarCollapseTitle = computed(() => `${t('common.toggleMenu')} (${sidebarShortcutText})`)
const balanceSync = useBalanceSyncIndicator(() => authStore.userSyncState)
const availableBalance = computed(() => Number(user.value?.balance || 0))
const frozenBalance = computed(() => Number(user.value?.frozen_balance || 0))
const totalBalance = computed(() => availableBalance.value + frozenBalance.value)
const subsiteBonusBalance = computed(() =>
  Number(user.value?.bonus_balance ?? user.value?.subsite_bonus_balance ?? 0)
)
const showSubsiteBonus = computed(() => subsiteBonusBalance.value > 0)
const balanceAvailableText = computed(() => t('common.availableBalance'))
const balanceFrozenText = computed(() => t('common.frozenBalance'))
const balanceTotalText = computed(() => t('common.totalBalance'))
const balanceSubsiteBonusText = computed(() => t('common.bonusBalance'))
const balanceFrozenLabel = computed(() => `${balanceFrozenText.value} ${formatHeaderMoney(frozenBalance.value)}`)
const quickRechargeHeading = computed(() => t('common.quickRecharge.heading'))
const headerRechargeLinks = computed(() => {
  if (!user.value || authStore.isAdmin || authStore.isSimpleMode || appStore.backendModeEnabled) return []
  const links: Array<{ to: string; label: string; icon: string; iconClass: string }> = []
  if (appStore.cachedPublicSettings?.payment_enabled !== false) {
    links.push({
      to: '/purchase',
      label: t('common.quickRecharge.online'),
      icon: 'i-kubai-credit-card',
      iconClass: 'text-primary',
    })
  }
  if (appStore.cachedPublicSettings?.crypto_enabled === true) {
    links.push({
      to: '/deposit',
      label: t('common.quickRecharge.usdt'),
      icon: 'i-kubai-wallet',
      iconClass: 'text-toned',
    })
  }
  links.push({
    to: '/redeem',
    label: t('common.quickRecharge.redeemCode'),
    icon: 'i-kubai-gift',
    iconClass: 'text-toned',
  })
  links.push({
    to: '/billing',
    label: t('common.quickRecharge.billing'),
    icon: 'i-kubai-receipt',
    iconClass: 'text-toned',
  })
  return links
})

const BALANCE_HOVER_OPEN_DELAY_MS = 500
const BALANCE_HOVER_CLOSE_DELAY_MS = 200
const headerBalanceRef = ref<HTMLElement | null>(null)
const balancePopoverOpen = ref(false)
const balancePopoverDismissed = ref(false)
let balanceOpenTimer: ReturnType<typeof setTimeout> | null = null
let balanceCloseTimer: ReturnType<typeof setTimeout> | null = null

function clearBalanceTimers() {
  if (balanceOpenTimer) {
    clearTimeout(balanceOpenTimer)
    balanceOpenTimer = null
  }
  if (balanceCloseTimer) {
    clearTimeout(balanceCloseTimer)
    balanceCloseTimer = null
  }
}

function cancelBalanceCloseTimer() {
  if (balanceCloseTimer) {
    clearTimeout(balanceCloseTimer)
    balanceCloseTimer = null
  }
}

function isFineHoverPointer(): boolean {
  if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return true
  return window.matchMedia('(hover: hover) and (pointer: fine)').matches
}

function onBalanceMouseEnter() {
  balancePopoverDismissed.value = false
  if (!isFineHoverPointer()) return
  cancelBalanceCloseTimer()
  if (balancePopoverOpen.value) return
  if (balanceOpenTimer) clearTimeout(balanceOpenTimer)
  balanceOpenTimer = setTimeout(() => {
    balanceOpenTimer = null
    balancePopoverOpen.value = true
  }, BALANCE_HOVER_OPEN_DELAY_MS)
}

function onBalanceMouseLeave() {
  if (balanceOpenTimer) {
    clearTimeout(balanceOpenTimer)
    balanceOpenTimer = null
  }
  if (!balancePopoverOpen.value) return
  cancelBalanceCloseTimer()
  balanceCloseTimer = setTimeout(() => {
    balanceCloseTimer = null
    balancePopoverOpen.value = false
  }, BALANCE_HOVER_CLOSE_DELAY_MS)
}

function onBalanceClick() {
  clearBalanceTimers()
  balancePopoverDismissed.value = false
  balancePopoverOpen.value = !balancePopoverOpen.value
}

function closeBalancePopover() {
  clearBalanceTimers()
  balancePopoverOpen.value = false
  balancePopoverDismissed.value = true
}

function onBalanceFocusOut(event: FocusEvent) {
  const related = event.relatedTarget as Node | null
  if (related && headerBalanceRef.value?.contains(related)) return
  onBalanceMouseLeave()
}

function handleDocumentPointerDown(event: PointerEvent) {
  if (!balancePopoverOpen.value) return
  const target = event.target as Node | null
  if (target && headerBalanceRef.value?.contains(target)) return
  balancePopoverOpen.value = false
}

onMounted(() => {
  if (typeof document !== 'undefined') {
    document.addEventListener('pointerdown', handleDocumentPointerDown)
  }
})

onBeforeUnmount(() => {
  clearBalanceTimers()
  if (typeof document !== 'undefined') {
    document.removeEventListener('pointerdown', handleDocumentPointerDown)
  }
})

function blurHeaderBalance() {
  clearBalanceTimers()
  balancePopoverOpen.value = false
  balancePopoverDismissed.value = true
  if (typeof document !== 'undefined' && document.activeElement instanceof HTMLElement) {
    document.activeElement.blur()
  }
}

// Nuxt UI's own strings (zh_cn / en follow the app locale through UApp).
const themeToggleLabel = computed(() => colorMode.isDark.value ? uiT('colorMode.switchToLight') : uiT('colorMode.switchToDark'))

// The newest page header that names the page (its title prop or its own #title slot).
const titleClaim = computed(() => frame?.titles.at(-1) ?? null)

const routeTitle = computed(() => {
  // For custom pages, use the menu item's label instead of generic "自定义页面"
  if (route.name === 'CustomPage') {
    const id = route.params.id as string
    const isTenantIsolated = Boolean(appStore.isSubsite || authStore.isSubsiteUser)
    const publicItems = isTenantIsolated
      ? []
      : (appStore.effectiveCustomMenuItems ?? appStore.cachedPublicSettings?.custom_menu_items ?? [])
    const menuItem = publicItems.find((item) => item.id === id)
      ?? (authStore.isAdmin && !isTenantIsolated ? adminSettingsStore.customMenuItems.find((item) => item.id === id) : undefined)
    if (menuItem?.label) return menuItem.label
  }
  const titleKey = route.meta.titleKey as string
  if (titleKey) {
    return t(titleKey)
  }
  return (route.meta.title as string) || ''
})

const pageTitle = computed(() => titleClaim.value?.text() || routeTitle.value)

function formatHeaderMoney(value: number) {
  if (!Number.isFinite(value)) return '$0.00'
  return `$${value.toFixed(2)}`
}
</script>

<style>
/* Align the operations toolbar strip with the 1440px centered content rail on wide displays. */
.operations-area-nav ~ .console-toolbar {
  padding-inline: max(1rem, calc((100% - 1440px) / 2));
}

@media (min-width: 640px) {
  .operations-area-nav ~ .console-toolbar {
    padding-inline: max(1.5rem, calc((100% - 1440px) / 2));
  }
}

/* The toolbar row exists only while a page teleports something into it. */
.console-toolbar:not(:has(> .console-toolbar-start:not(:empty), > .console-toolbar-end:not(:empty))) {
  display: none;
}

/* Empty teleport targets take no room in the navbar row. */
.console-navbar-target:empty,
.console-navbar-trailing:empty,
.console-navbar-actions:empty,
.console-toolbar-start:empty,
.console-toolbar-end:empty {
  display: none;
}

.console-navbar-target {
  display: flex;
  min-width: 0;
  align-items: center;
  gap: 6px;
}

.console-navbar-trailing {
  display: flex;
  min-width: 0;
  align-items: center;
  gap: 8px;
  overflow: hidden;
  color: var(--ui-text-muted);
  font-size: 14px;
  white-space: nowrap;
}

/* Badges teleported into #trailing must stay intact while the page title truncates. */
.console-navbar-trailing:not(:has(.user-page-header__status)) {
  flex-shrink: 0;
  overflow: visible;
}

.console-navbar-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-inline-end: 4px;
}

.console-toolbar-start,
.console-toolbar-end {
  display: flex;
  min-width: 0;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}

.console-toolbar-end {
  margin-inline-start: auto;
}

/* Keep live page-header status (e.g. monitor timestamp + countdown) and its compact
   actions (vendor status + refresh) on one horizontal row instead of wrapping to two rows. */
.console-toolbar:has(> .console-toolbar-start .user-page-header__status) {
  flex-wrap: nowrap;
  gap: 8px;
}

.console-toolbar:has(> .console-toolbar-start .user-page-header__status) > .console-toolbar-start {
  flex: 1 1 0%;
  min-width: 0;
  overflow: hidden;
  flex-wrap: nowrap;
}

.console-toolbar:has(> .console-toolbar-start .user-page-header__status) > .console-toolbar-end {
  flex: 0 0 auto;
  flex-wrap: nowrap;
  gap: 6px;
}

/* Legacy page controls teleported into the bar get UButton / UInput md sizes (32px). */
@media (min-width: 640px) {
  :is(.console-navbar.console-navbar, .console-toolbar.console-toolbar) :is(.btn, .select-trigger, .date-picker-trigger) {
    min-height: 32px;
    padding: 5px 10px;
    gap: 6px;
    border-radius: calc(var(--ui-radius) * 1.5);
    font-size: 14px;
    line-height: 20px;
  }

  /* Match <Select> (USelectMenu) height and radius to sibling UInput/UButton inside navbar/toolbar
     while preserving USelectMenu's horizontal padding for its trailing chevron. */
  :is(.console-navbar.console-navbar, .console-toolbar.console-toolbar) .select-menu-trigger {
    min-height: 32px;
    padding-block: 5px;
    border-radius: calc(var(--ui-radius) * 1.5);
  }

  :is(.console-navbar.console-navbar, .console-toolbar.console-toolbar) .btn:has(> svg:only-child) {
    padding-inline: 6px;
  }
}

/* Give teleported page actions priority on crowded mobile headers. */
@media (max-width: 639px) {
  .console-navbar-actions:not(:empty) + .header-search {
    display: none;
  }
}

/* AnnouncementBell is a ghost neutral icon button here, like the template's bell. */
.console-navbar .header-bell > button {
  width: 32px;
  height: 32px;
  border-radius: calc(var(--ui-radius) * 1.5);
  color: var(--ui-text);
}

@media (hover: hover) and (pointer: fine) {
  .console-navbar .header-bell > button:hover {
    background: color-mix(in oklab, var(--ui-bg-elevated) 100%, transparent);
    color: var(--ui-text-highlighted);
    scale: none;
  }
}

/* Balance: an outline neutral chip; the details card opens on hover or keyboard focus. */
.console-navbar .header-balance {
  min-height: 32px;
  padding: 0 10px;
  border-radius: calc(var(--ui-radius) * 1.5);
  box-shadow: inset 0 0 0 1px var(--ui-border);
  font-size: 14px;
  font-variant-numeric: tabular-nums;
  cursor: default;
}

@media (hover: hover) and (pointer: fine) {
  .console-navbar .header-balance:hover {
    box-shadow: inset 0 0 0 1px var(--ui-border-accented);
  }
}

.console-navbar .header-balance:focus-visible {
  outline: 2px solid var(--ui-primary);
  outline-offset: 2px;
}

.console-navbar .header-balance-value {
  color: var(--ui-text-highlighted);
  font-weight: 600;
  white-space: nowrap;
}

.console-navbar .header-balance-frozen {
  padding: 0 6px;
  border-radius: var(--ui-radius);
  background: color-mix(in oklab, var(--ui-warning) 12%, transparent);
  color: var(--ui-warning);
  font-size: 12px;
  font-weight: 500;
  white-space: nowrap;
}

.console-navbar .header-balance-detail {
  position: absolute;
  top: 100%;
  right: 0;
  z-index: 50;
  display: none;
  width: 248px;
  max-width: calc(100dvw - 32px);
  margin-top: 8px;
  padding: 12px;
  border: 1px solid var(--ui-border);
  border-radius: calc(var(--ui-radius) * 1.5);
  background: var(--ui-bg);
  box-shadow: var(--app-shadow-popover);
  font-size: 12px;
  pointer-events: auto;
}

.console-navbar .header-balance-detail::before {
  content: '';
  position: absolute;
  inset: -10px 0 auto 0;
  height: 10px;
}

.console-navbar .header-balance.header-balance--open .header-balance-detail {
  display: block;
}

.console-navbar .header-balance.header-balance--dismissed .header-balance-detail {
  display: none;
}

/* Sync light. A ring laid over the chip border; only its opacity is animated (composited, no repaint).
   - data-sync="loading": the number is being fetched -> a quick flash in the theme colour.
   - data-sync="fresh":   it is current -> a slow light-green breath.
   - data-sync="failed":  the last fetch failed -> no ring, nothing claims the number is live.
   The green is pinned (not --ui-success): it has to stay green when the admin re-points the palette. */
.console-navbar .header-balance {
  --balance-live: #4ade80;
}

.dark .console-navbar .header-balance {
  --balance-live: #9bd4b3;
}

.console-navbar .header-balance::after {
  content: '';
  position: absolute;
  inset: 0;
  border-radius: inherit;
  corner-shape: inherit;
  opacity: 0;
  pointer-events: none;
}

.console-navbar .header-balance[data-sync='loading']::after {
  box-shadow:
    inset 0 0 0 1px var(--ui-primary),
    0 0 10px 0 color-mix(in oklab, var(--ui-primary) 50%, transparent);
  animation: balance-sync-flash var(--balance-flash, 700ms) ease-in-out infinite;
}

.console-navbar .header-balance[data-sync='fresh']::after {
  box-shadow:
    inset 0 0 0 1px var(--balance-live),
    0 0 10px 0 color-mix(in oklab, var(--balance-live) 45%, transparent);
  animation: balance-sync-breathe 3.6s ease-in-out 2 forwards;
}

/* One flash cycle starts and ends at its quietest; the breathing starts there too, so the hand-over has no jump. */
@keyframes balance-sync-flash {
  0%,
  100% {
    opacity: 0.1;
  }
  50% {
    opacity: 1;
  }
}

@keyframes balance-sync-breathe {
  0%,
  100% {
    opacity: 0.2;
  }
  50% {
    opacity: 0.85;
  }
}

/* Reduced motion: no pulsing, the ring just stays on so the state is still readable. */
@media (prefers-reduced-motion: reduce) {
  .console-navbar .header-balance[data-sync='loading']::after,
  .console-navbar .header-balance[data-sync='fresh']::after {
    animation: none;
    opacity: 0.7;
  }
}

/* Phones (<=639px): keep the navbar single-row and let compact toolbars (e.g. date + granularity + refresh)
   stay on one line while multi-control filter bars wrap cleanly below. */
@media (max-width: 639px) {
  /* Notch inset: stays 0 until the document opts into viewport-fit=cover. */
  .console-navbar {
    height: auto;
    min-height: calc(var(--ui-header-height) + env(safe-area-inset-top, 0px));
    padding-top: env(safe-area-inset-top, 0px);
  }

  /* A long page title truncates instead of pushing the bell, badge, and avatar aside. */
  .console-navbar [data-slot='title'] {
    min-width: 0;
    flex: 0 1 auto;
    overflow: hidden;
  }

  .console-navbar-trailing {
    flex-shrink: 0;
    overflow: visible;
  }

  .console-navbar .header-bell > button {
    width: 40px;
    height: 40px;
  }

  .console-toolbar > .console-toolbar-start {
    flex: 1 1 auto;
    max-width: 100%;
  }

  .console-toolbar > .console-toolbar-end {
    flex: 0 1 auto;
    max-width: 100%;
    margin-inline-start: auto;
    justify-content: flex-end;
  }

  .console-toolbar:not(:has(> .console-toolbar-start:not(:empty))) > .console-toolbar-end {
    flex: 1 1 100%;
    margin-inline-start: 0;
  }

  .console-navbar-actions {
    margin-inline-end: 0;
  }
}

/* Touch screens: Nuxt UI's 32px icon button is a pointer size. A finger needs 44px. */
@media (pointer: coarse) {
  .console-navbar :is(button, [role='button']),
  .console-navbar .header-bell > button {
    min-width: 44px;
    min-height: 44px;
  }
}
</style>
