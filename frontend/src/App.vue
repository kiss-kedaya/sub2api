<script setup lang="ts">
import { useRouter, useRoute } from 'vue-router'
import { computed, defineAsyncComponent, onMounted, onBeforeUnmount, shallowRef, watch } from 'vue'
import Toast from '@/components/common/Toast.vue'
import NavigationProgress from '@/components/common/NavigationProgress.vue'
import { applyDocumentTitle, readLoadedAdminCustomMenuItems } from '@/router/documentTitle'
import ConfirmHost from '@/components/common/ConfirmHost.vue'
import StepUpGate from '@/components/auth/StepUpGate.vue'
import AppUpdateBanner from '@/components/common/AppUpdateBanner.vue'
import { useAppUpdate } from '@/composables/useAppUpdate'
import { useReleaseChangelog } from '@/composables/useReleaseChangelog'
import { stepUpSkipVisible } from '@/composables/useStepUpSkip'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import { getSetupStatus } from '@/api/setup'
import { resetFavicon, updateFavicon } from '@/utils/branding'
import { applyPlatformProfile } from '@/utils/platform'
import { useNuxtUiLocale } from '@/plugins/nuxtUiLocale'
import { applySiteTheme, normalizeSiteTheme, useSiteTheme } from '@/composables/useSiteTheme'
import RoutePageTransition from '@/components/layout/RoutePageTransition.vue'
import { isConsoleLayoutRoute } from '@/components/layout/consoleShell'
import { useClientAnchorNavigation } from '@/composables/useClientAnchorNavigation'
import { useRouteIntentPrefetch } from '@/composables/useRouteIntentPrefetch'
import { ensureLocaleScopes, type LocaleScope } from '@/i18n/scopes'

// 懒加载控制台外壳与按需弹窗，避免公开首页/登录页首屏提前下载重型侧边栏、Markdown、图标与合规文档
const AppLayout = defineAsyncComponent(() => import('@/components/layout/AppLayout.vue'))
const AnnouncementPopup = defineAsyncComponent(() => import('@/components/common/AnnouncementPopup.vue'))
const AdminComplianceDialog = defineAsyncComponent(() => import('@/components/admin/AdminComplianceDialog.vue'))
const AppUpdateDialog = defineAsyncComponent(() => import('@/components/common/AppUpdateDialog.vue'))
const loadReleaseChangelogModal = () => import('@/components/common/ReleaseChangelogModal.vue')
const ReleaseChangelogModal = defineAsyncComponent(loadReleaseChangelogModal)
const StepUpSkipNotice = defineAsyncComponent(() => import('@/components/auth/StepUpSkipNotice.vue'))

type SubscriptionStore = ReturnType<typeof import('@/stores/subscriptions').useSubscriptionStore>
type AnnouncementStore = ReturnType<typeof import('@/stores/announcements').useAnnouncementStore>
type TicketNotificationStore = ReturnType<typeof import('@/stores/ticketNotifications').useTicketNotificationStore>
type AdminComplianceStore = ReturnType<typeof import('@/stores/adminCompliance').useAdminComplianceStore>

interface AuthSessionStores {
  subscriptions: SubscriptionStore
  announcements: AnnouncementStore
  tickets: TicketNotificationStore
}

const router = useRouter()
useClientAnchorNavigation(router)
useRouteIntentPrefetch(router)
// 标签页开着不刷新会一直跑旧代码；发现服务端有新版前端就提示，并在下一次跳转时整页加载。
const appUpdate = useAppUpdate()
const releaseChangelog = useReleaseChangelog()
let stopAppUpdate: (() => void) | null = null
const nuxtUiLocale = useNuxtUiLocale()
const route = useRoute()
const appStore = useAppStore()
const authStore = useAuthStore()
const consoleShell = computed(() => isConsoleLayoutRoute(route.meta, route, authStore.isAuthenticated))
const PREFERS_REDUCED_MOTION =
  typeof window !== 'undefined' && typeof window.matchMedia === 'function'
    ? window.matchMedia('(prefers-reduced-motion: reduce)').matches
    : false
const SHELL_TRANSITION_MS = PREFERS_REDUCED_MOTION ? { enter: 120, leave: 120 } : { enter: 150, leave: 80 }

const sessionStores = shallowRef<AuthSessionStores | null>(null)
let sessionStoresLoadPromise: Promise<AuthSessionStores> | null = null

function loadSessionStores(): Promise<AuthSessionStores> {
  if (sessionStores.value) return Promise.resolve(sessionStores.value)
  if (!sessionStoresLoadPromise) {
    sessionStoresLoadPromise = Promise.all([
      import('@/stores/subscriptions'),
      import('@/stores/announcements'),
      import('@/stores/ticketNotifications'),
    ])
      .then(([{ useSubscriptionStore }, { useAnnouncementStore }, { useTicketNotificationStore }]) => {
        const loaded: AuthSessionStores = {
          subscriptions: useSubscriptionStore(),
          announcements: useAnnouncementStore(),
          tickets: useTicketNotificationStore(),
        }
        sessionStores.value = loaded
        return loaded
      })
      .finally(() => {
        sessionStoresLoadPromise = null
      })
  }
  return sessionStoresLoadPromise
}

const adminComplianceStore = shallowRef<AdminComplianceStore | null>(null)
let adminComplianceLoadPromise: Promise<AdminComplianceStore> | null = null

function loadAdminComplianceStore(): Promise<AdminComplianceStore> {
  if (adminComplianceStore.value) return Promise.resolve(adminComplianceStore.value)
  if (!adminComplianceLoadPromise) {
    adminComplianceLoadPromise = import('@/stores/adminCompliance')
      .then(({ useAdminComplianceStore }) => {
        const store = useAdminComplianceStore()
        adminComplianceStore.value = store
        return store
      })
      .finally(() => {
        adminComplianceLoadPromise = null
      })
  }
  return adminComplianceLoadPromise
}

const showAdminComplianceDialog = computed(
  () =>
    authStore.isAuthenticated &&
    authStore.isAdmin &&
    !authStore.isAdminObserver &&
    Boolean(adminComplianceStore.value?.shouldShow)
)
const hasAnnouncementPopup = computed(() => Boolean(sessionStores.value?.announcements.currentPopup))
const showStepUpSkipNotice = computed(() => stepUpSkipVisible.value)
const showAppUpdateDialog = computed(() => appUpdate.blockingOpen.value)
const showReleaseChangelogModal = computed(() => releaseChangelog.modalOpen.value)

// Warm the changelog modal chunk once the console shell is active so clicking
// "更新日志" still opens reliably even after a newer frontend build rolls out.
watch(
  consoleShell,
  (active) => {
    if (active) {
      void loadReleaseChangelogModal().catch(() => {})
    }
  },
  { immediate: true },
)

watch(
  [
    () => authStore.isAuthenticated,
    () => authStore.isAdmin,
    () => appStore.isSubsite || authStore.isSubsiteUser,
  ],
  ([isAuthed, isAdmin, isTenantIsolated]) => {
    if (!isAuthed) return
    const scopes: LocaleScope[] = ['console', 'docs']
    if (!isTenantIsolated) {
      scopes.push('partnerNav')
      if (isAdmin) scopes.push('admin')
    }
    void ensureLocaleScopes(scopes)
  },
  { immediate: true }
)

function updateDocumentTitle() {
  applyDocumentTitle(route)
}

// main.ts applies the site theme before mounting. Apply it again when the public
// settings bring a different one (first fetch without injected config, or a save).
// An unchanged theme is left alone so an admin's live preview is not overwritten;
// the light/dark class is only reset when the site default mode itself changed.
const { theme: appliedSiteTheme } = useSiteTheme()
watch(
  [
    () => appStore.cachedPublicSettings?.theme_primary,
    () => appStore.cachedPublicSettings?.theme_neutral,
    () => appStore.cachedPublicSettings?.theme_radius,
    () => appStore.cachedPublicSettings?.theme_font,
    () => appStore.cachedPublicSettings?.theme_default_mode,
  ],
  () => {
    const theme = normalizeSiteTheme(appStore.cachedPublicSettings)
    const applied = appliedSiteTheme.value
    if (
      theme.theme_primary === applied.theme_primary &&
      theme.theme_neutral === applied.theme_neutral &&
      theme.theme_radius === applied.theme_radius &&
      theme.theme_font === applied.theme_font &&
      theme.theme_default_mode === applied.theme_default_mode
    ) {
      return
    }
    applySiteTheme(theme, { colorMode: theme.theme_default_mode !== applied.theme_default_mode })
  }
)

// Watch for effective site brand changes and update favicon/title
watch(
  () => appStore.effectiveSiteLogo,
  (newLogo, oldLogo) => {
    if (newLogo) {
      updateFavicon(newLogo)
    } else if (oldLogo) {
      resetFavicon()
    }
  },
  { immediate: true }
)

const activeCustomMenuLabel = computed(() => {
  if (route.name !== 'CustomPage') return ''
  const id = typeof route.params.id === 'string' ? route.params.id : ''
  if (!id || appStore.isSubsite || authStore.isSubsiteUser) return ''
  const publicItems = appStore.effectiveCustomMenuItems ?? appStore.cachedPublicSettings?.custom_menu_items ?? []
  const matchedPublic = publicItems.find((item) => item.id === id)
  if (matchedPublic) return matchedPublic.label
  if (authStore.isAdmin) {
    return readLoadedAdminCustomMenuItems().find((item) => item.id === id)?.label ?? ''
  }
  return ''
})

watch(
  [
    () => route.fullPath,
    () => route.meta.title,
    () => route.meta.titleKey,
    () => appStore.effectiveSiteName,
    () => appStore.effectiveSiteSubtitle,
    () => authStore.isAdmin,
    activeCustomMenuLabel,
  ],
  updateDocumentTitle,
)

// Badge counts only. Announcement bodies, the announcement timeline and the
// ticket lists stay lazy and are fetched by the panel that shows them.
function refreshBadges(force = false) {
  if (!authStore.isAuthenticated || authStore.signingOut) return
  const loaded = sessionStores.value
  if (!loaded) return
  void loaded.announcements.fetchSummary(force)
  void loaded.tickets.fetchAll(authStore.isAdmin && !authStore.isAdminObserver, force)
}

// Watch for authentication state and manage subscription data + announcements
function onVisibilityChange() {
  if (document.visibilityState === 'visible' && authStore.isAuthenticated && !authStore.signingOut) {
    refreshBadges()
  }
}

function onAdminComplianceRequired(event: Event) {
  if (!authStore.isAuthenticated || authStore.signingOut || !authStore.isAdmin || authStore.isAdminObserver) return
  const detail = (event as CustomEvent<Record<string, string>>).detail || {}
  const expectedEpoch = authStore.accountDataEpoch
  void loadAdminComplianceStore()
    .then((store) => {
      if (
        !authStore.isAuthenticated ||
        authStore.signingOut ||
        !authStore.isAdmin ||
        authStore.isAdminObserver ||
        authStore.accountDataEpoch !== expectedEpoch
      ) {
        return
      }
      store.requireAcknowledgement(detail)
    })
    .catch((error) => {
      console.error('Failed to load admin compliance store:', error)
    })
}

let loginDelayTimers: Array<ReturnType<typeof setTimeout>> = []

function clearLoginDelayTimers() {
  for (const timer of loginDelayTimers) clearTimeout(timer)
  loginDelayTimers = []
}

watch(
  [
    () => authStore.isAuthenticated,
    () => authStore.user?.id ?? null,
    () => authStore.user?.role ?? null,
    () => authStore.isSubsiteUser,
    () => authStore.user?.tenant_profile?.profile_revision ?? '',
    () => authStore.accountDataEpoch,
  ],
  ([isAuthenticated, userId, userRole, isSubsiteUser, profileRevision, accountDataEpoch], oldValues) => {
    if (typeof document === 'undefined') return
    clearLoginDelayTimers()

    const [
      prevAuthenticated,
      prevUserId,
      prevUserRole,
      prevIsSubsiteUser,
      prevRevision,
      prevAccountDataEpoch,
    ] = oldValues ?? [undefined, undefined, undefined, undefined, undefined, undefined]
    const identityOrTenantChanged =
      oldValues !== undefined &&
      (prevUserId !== userId ||
        prevUserRole !== userRole ||
        prevIsSubsiteUser !== isSubsiteUser ||
        prevRevision !== profileRevision ||
        prevAccountDataEpoch !== accountDataEpoch)

    if (!isAuthenticated || authStore.signingOut || identityOrTenantChanged) {
      sessionStores.value?.subscriptions.clear()
      sessionStores.value?.announcements.reset()
      sessionStores.value?.tickets.reset()
      adminComplianceStore.value?.reset()
    }

    if (oldValues !== undefined) {
      updateDocumentTitle()
      if (appStore.effectiveSiteLogo) {
        updateFavicon(appStore.effectiveSiteLogo)
      } else {
        resetFavicon()
      }
    }

    if (isAuthenticated && !authStore.signingOut) {
      if (authStore.isAdmin && !authStore.isAdminObserver) {
        void loadAdminComplianceStore()
          .then((store) => {
            if (
              !authStore.isAuthenticated ||
              authStore.signingOut ||
              !authStore.isAdmin ||
              authStore.isAdminObserver ||
              (authStore.user?.id ?? null) !== userId ||
              (authStore.user?.role ?? null) !== userRole ||
              authStore.accountDataEpoch !== accountDataEpoch
            ) {
              return
            }
            return store.fetchStatus()
          })
          .catch((error) => {
            console.error('Failed to fetch admin compliance status:', error)
          })
      }

      const isNewLogin = prevAuthenticated === false
      const shouldForceRefresh = isNewLogin || identityOrTenantChanged
      void loadSessionStores()
        .then((loaded) => {
          if (
            !authStore.isAuthenticated ||
            authStore.signingOut ||
            (authStore.user?.id ?? null) !== userId ||
            (authStore.user?.role ?? null) !== userRole ||
            authStore.isSubsiteUser !== isSubsiteUser ||
            (authStore.user?.tenant_profile?.profile_revision ?? '') !== profileRevision ||
            authStore.accountDataEpoch !== accountDataEpoch
          ) {
            return
          }

          // User logged in: preload subscriptions and start polling
          loaded.subscriptions.fetchActiveSubscriptions(shouldForceRefresh).catch((error) => {
            console.error('Failed to preload subscriptions:', error)
          })
          loaded.subscriptions.startPolling()

          // Announcements: new login vs page refresh restore / in-tab tenant switch.
          // The summary carries the bell count; the popup bootstrap is the only
          // first-paint call that carries bodies, and the server bounds it.
          if (isNewLogin) {
            // New login: delay 3s so the session settles, then refetch counts.
            loginDelayTimers.push(
              setTimeout(() => refreshBadges(true), 3000),
              setTimeout(() => void loaded.announcements.fetchPopups(true), 3000),
            )
          } else {
            // Page refresh restore (oldValues was undefined) or account/tenant switch
            refreshBadges(identityOrTenantChanged)
            void loaded.announcements.fetchPopups(identityOrTenantChanged)
          }
        })
        .catch((error) => {
          console.error('Failed to load authenticated session stores:', error)
        })

      // Register visibility change listener
      document.addEventListener('visibilitychange', onVisibilityChange)
    } else {
      // User logged out (or sign-out in progress): remove visibility listener (stores already reset above)
      document.removeEventListener('visibilitychange', onVisibilityChange)
    }
  },
  { immediate: true }
)

// Route change trigger (throttled by the stores). Counts only: navigating must
// never pull the announcement timeline or a ticket list.
router.afterEach(() => {
  refreshBadges()
})

onBeforeUnmount(() => {
  clearLoginDelayTimers()
  stopAppUpdate?.()
  stopAppUpdate = null
  if (typeof document === 'undefined') return
  document.removeEventListener('visibilitychange', onVisibilityChange)
  window.removeEventListener('admin-compliance-required', onAdminComplianceRequired)
})

onMounted(async () => {
  applyPlatformProfile()
  window.addEventListener('admin-compliance-required', onAdminComplianceRequired)
  // 放在第一个 await 之前：下面「需要安装向导」的分支会提前 return。
  stopAppUpdate = appUpdate.start(router)

  // 并行探测安装向导与公开配置，减少移动端弱网下的串行 RTT
  const publicSettingsPromise = appStore.fetchPublicSettings()

  // Check if setup is needed
  try {
    const status = await getSetupStatus()
    if (status.needs_setup && route.path !== '/setup') {
      router.replace('/setup')
      return
    }
  } catch {
    // If setup endpoint fails, assume normal mode and continue
  }

  // Load public settings into appStore (will be cached for other components)
  await publicSettingsPromise

  // Re-resolve document title now that site settings are available
  updateDocumentTitle()
})
const tooltipConfig = {
  delayDuration: 400,
  skipDelayDuration: 400,
}

const toasterConfig = {
  ui: {
    viewport: 'max-sm:bottom-[calc(1rem+var(--app-bottom-bar-offset,0px)+env(safe-area-inset-bottom,0px))]',
  },
}
</script>

<template>
  <!-- UApp provides Nuxt UI's tooltip/toast/overlay context; it renders no wrapper element.
       The app's own Toast and dialogs keep working alongside it. -->
  <UApp :locale="nuxtUiLocale" :tooltip="tooltipConfig" :toaster="toasterConfig">
    <NavigationProgress />
    <Transition name="shell-fade" mode="out-in" :duration="SHELL_TRANSITION_MS">
      <AppLayout v-if="consoleShell">
        <RoutePageTransition />
      </AppLayout>
      <RoutePageTransition v-else />
    </Transition>
    <Toast />
    <AnnouncementPopup v-if="hasAnnouncementPopup" />
    <AdminComplianceDialog v-if="showAdminComplianceDialog" />
    <ConfirmHost />
    <!-- 全局 step-up TOTP 门：管理端敏感接口 403 时统一弹码并自动重试一次 -->
    <StepUpGate />
    <!-- 5 分钟免授权窗口内跳过 2FA 时，右下角展示「已跳过 + 剩余倒计时」 -->
    <StepUpSkipNotice v-if="showStepUpSkipNotice" />
    <!-- 页面版本过期：底部提示条 + 敏感操作前的必须刷新对话框 + 脱敏更新日志弹窗 -->
    <AppUpdateBanner />
    <AppUpdateDialog v-if="showAppUpdateDialog" />
    <ReleaseChangelogModal v-if="showReleaseChangelogModal" />
  </UApp>
</template>
