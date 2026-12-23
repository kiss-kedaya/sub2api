<template>
  <AppLayout>
    <div
      data-testid="profile-shell"
      class="signal-account-page mx-auto max-w-[950px] space-y-6"
    >
      <UserPageHeader flush :title="t('profile.title')" />

      <!-- Horizontal tab groups matching Admin SettingsView -->
      <div
        ref="tabsToolbarRef"
        data-testid="profile-tabs-toolbar"
        class="profile-tabs-toolbar sticky top-0 z-20 flex min-h-12 items-center border-b border-default bg-(--app-page-bg)/90 px-1 backdrop-blur-md [@media(prefers-reduced-transparency:reduce)]:bg-(--app-page-bg) [@media(prefers-reduced-transparency:reduce)]:backdrop-blur-none"
      >
        <div
          ref="tabsScrollRef"
          class="profile-tabs-scroll min-w-0 flex-1 overflow-x-auto overflow-y-hidden [scrollbar-width:none] [&::-webkit-scrollbar]:hidden"
          :data-fade-start="tabsFadeStart ? 'true' : undefined"
          :data-fade-end="tabsFadeEnd ? 'true' : undefined"
          @scroll.passive="updateTabsFade"
        >
          <UTabs
            :model-value="activeTab"
            :items="profileTabItems"
            :content="false"
            variant="link"
            size="sm"
            class="w-max"
            :ui="{
              list: 'border-b-0 p-0 flex-nowrap w-max overflow-y-hidden [scrollbar-width:none] [&::-webkit-scrollbar]:hidden',
              trigger: 'shrink-0 py-3',
              indicator: 'bottom-0',
            }"
            @update:model-value="selectProfileTab($event as ProfileTab)"
          >
            <template #default="{ item }">
              <span :id="`profile-tab-${item.value}`">{{ item.label }}</span>
            </template>
          </UTabs>
        </div>
      </div>

      <!-- Tab: Profile Basics -->
      <div
        v-show="activeTab === 'profile'"
        data-testid="profile-tab-panel-profile"
        class="space-y-6"
      >
        <ProfileInfoCard
          section="profile"
          :user="user"
          :github-enabled="githubOAuthEnabled"
          :google-enabled="googleOAuthEnabled"
          :linuxdo-enabled="linuxdoOAuthEnabled"
          :dingtalk-enabled="dingtalkOAuthEnabled"
          :oidc-enabled="oidcOAuthEnabled"
          :oidc-provider-name="oidcOAuthProviderName"
          :wechat-enabled="wechatOAuthEnabled"
          :wechat-open-enabled="wechatOAuthOpenEnabled"
          :wechat-mp-enabled="wechatOAuthMPEnabled"
        />

        <ProfilePersonalApiKeyCard v-if="personalApiKeyEnabled" />

        <UAlert
          v-if="contactInfo"
          color="neutral"
          variant="outline"
          icon="i-lucide-message-circle"
          class="shadow-xs dark:shadow-none"
          :title="t('common.contactSupport')"
          :description="contactInfo"
          :ui="{ description: 'font-medium wrap-anywhere' }"
        />
      </div>

      <!-- Tab: Sign-In Methods & Bindings -->
      <div
        v-show="activeTab === 'bindings'"
        data-testid="profile-tab-panel-bindings"
        class="space-y-6"
      >
        <ProfileInfoCard
          section="bindings"
          :user="user"
          :github-enabled="githubOAuthEnabled"
          :google-enabled="googleOAuthEnabled"
          :linuxdo-enabled="linuxdoOAuthEnabled"
          :dingtalk-enabled="dingtalkOAuthEnabled"
          :oidc-enabled="oidcOAuthEnabled"
          :oidc-provider-name="oidcOAuthProviderName"
          :wechat-enabled="wechatOAuthEnabled"
          :wechat-open-enabled="wechatOAuthOpenEnabled"
          :wechat-mp-enabled="wechatOAuthMPEnabled"
        />
      </div>

      <!-- Tab: Account Security -->
      <div
        v-show="activeTab === 'security'"
        data-testid="profile-tab-panel-security"
        class="space-y-6"
      >
        <ProfilePasswordForm />
        <TwoFactorSuggestionBanner v-if="totpEnabled" storage-key="profile" />
        <ProfileTotpCard
          :hide-when-disabled="!totpEnabled"
          @status-change="onTotpStatusChange"
        />
        <ProfilePasskeyCard
          v-if="passkeyEnabled"
          :enabled="passkeyEnabled"
          :require-totp-before-add="isSubsiteUserOnMainHost"
          :totp-refresh-key="totpStatusVersion"
        />
        <ProfileKeyVerificationCard v-if="apiKeyCreateVerificationEnabled" />
      </div>

      <!-- Tab: Notifications -->
      <div
        v-if="hasNotificationsTab"
        v-show="activeTab === 'notifications'"
        data-testid="profile-tab-panel-notifications"
        class="space-y-6"
      >
        <ProfileBalanceNotifyCard
          v-if="user && balanceLowNotifyEnabled"
          :enabled="user.balance_notify_enabled ?? true"
          :threshold="user.balance_notify_threshold"
          :threshold-type="user.balance_notify_threshold_type ?? 'fixed'"
          :total-recharged="user.total_recharged ?? 0"
          :balance="user.balance ?? 0"
          :extra-emails="user.balance_notify_extra_emails ?? []"
          :system-default-threshold="systemDefaultThreshold"
          :cooldown-minutes="balanceLowNotifyCooldownMinutes"
          :runway-enabled="balanceLowNotifyRunwayEnabled"
          :runway-tiers="balanceLowNotifyRunwayTiers"
          :user-email="user.email"
        />
        <div id="profile-bark">
          <ProfileBarkCard v-if="barkNotifyEnabled" />
        </div>
        <div id="profile-webhooks">
          <ProfileWebhookChannelsSection
            v-if="feishuNotifyEnabled || wecomNotifyEnabled"
            :feishu-enabled="feishuNotifyEnabled"
            :wecom-enabled="wecomNotifyEnabled"
          />
        </div>
      </div>
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, getCurrentInstance, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { TabsItem } from '@nuxt/ui'
import UserPageHeader from '@/components/user/UserPageHeader.vue'
import AppLayout from '@/components/layout/AppLayout.vue'
import ProfileBalanceNotifyCard from '@/components/user/profile/ProfileBalanceNotifyCard.vue'
import ProfileInfoCard from '@/components/user/profile/ProfileInfoCard.vue'
import ProfilePasswordForm from '@/components/user/profile/ProfilePasswordForm.vue'
import ProfileTotpCard from '@/components/user/profile/ProfileTotpCard.vue'
import TwoFactorSuggestionBanner from '@/components/user/TwoFactorSuggestionBanner.vue'
import ProfilePasskeyCard from '@/components/user/profile/ProfilePasskeyCard.vue'
import ProfileKeyVerificationCard from '@/components/user/profile/ProfileKeyVerificationCard.vue'
import ProfilePersonalApiKeyCard from '@/components/user/profile/ProfilePersonalApiKeyCard.vue'
import ProfileBarkCard from '@/components/user/profile/ProfileBarkCard.vue'
import ProfileWebhookChannelsSection from '@/components/user/profile/ProfileWebhookChannelsSection.vue'
import { isWeChatWebOAuthEnabled } from '@/api/auth'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'

type ProfileTab = 'profile' | 'bindings' | 'security' | 'notifications'

const profileTabs: ReadonlyArray<{ key: ProfileTab; icon: string }> = [
  { key: 'profile', icon: 'i-lucide-user' },
  { key: 'bindings', icon: 'i-lucide-link-2' },
  { key: 'security', icon: 'i-lucide-shield-check' },
  { key: 'notifications', icon: 'i-lucide-bell' },
]
const knownProfileTabs = new Set<ProfileTab>(profileTabs.map((tab) => tab.key))

const { t } = useI18n()
const appStore = useAppStore()
const authStore = useAuthStore()
const user = computed(() => authStore.user)
const isSubsiteUserOnMainHost = computed(
  () => !appStore.isSubsite && Boolean(authStore.isSubsiteUser),
)
const totpStatusVersion = ref(0)
function onTotpStatusChange(): void {
  totpStatusVersion.value += 1
}
const activeTab = ref<ProfileTab>('profile')
const tabsToolbarRef = ref<HTMLElement | null>(null)

function scrollActiveTabIntoView(): void {
  const activeTrigger = tabsToolbarRef.value?.querySelector<HTMLElement>(
    '[role="tab"][data-state="active"], [role="tab"][aria-selected="true"]',
  )
  if (activeTrigger && typeof activeTrigger.scrollIntoView === 'function') {
    activeTrigger.scrollIntoView({ block: 'nearest', inline: 'nearest' })
  }
}

const rawContactInfo = ref('')
const contactInfo = computed(() => {
  if (isSubsiteUserOnMainHost.value) {
    return (appStore.effectiveContactInfo || '').trim()
  }
  return (appStore.effectiveContactInfo || rawContactInfo.value || '').trim()
})
const balanceLowNotifyEnabled = ref(false)
const systemDefaultThreshold = ref(0)
const balanceLowNotifyCooldownMinutes = ref(30)
const balanceLowNotifyRunwayEnabled = ref(true)
const balanceLowNotifyRunwayTiers = ref('60,30,20,10,5')
const rawGithubOAuthEnabled = ref(false)
const rawGoogleOAuthEnabled = ref(false)
const rawLinuxdoOAuthEnabled = ref(false)
const rawDingtalkOAuthEnabled = ref(false)
const rawWechatOAuthEnabled = ref(false)
const rawWechatOAuthOpenEnabled = ref<boolean | undefined>(undefined)
const rawWechatOAuthMPEnabled = ref<boolean | undefined>(undefined)
const rawOidcOAuthEnabled = ref(false)
const githubOAuthEnabled = computed(() => !isSubsiteUserOnMainHost.value && rawGithubOAuthEnabled.value)
const googleOAuthEnabled = computed(() => !isSubsiteUserOnMainHost.value && rawGoogleOAuthEnabled.value)
const linuxdoOAuthEnabled = computed(() => !isSubsiteUserOnMainHost.value && rawLinuxdoOAuthEnabled.value)
const dingtalkOAuthEnabled = computed(() => !isSubsiteUserOnMainHost.value && rawDingtalkOAuthEnabled.value)
const wechatOAuthEnabled = computed(() => !isSubsiteUserOnMainHost.value && rawWechatOAuthEnabled.value)
const wechatOAuthOpenEnabled = computed(() =>
  isSubsiteUserOnMainHost.value ? false : rawWechatOAuthOpenEnabled.value,
)
const wechatOAuthMPEnabled = computed(() =>
  isSubsiteUserOnMainHost.value ? false : rawWechatOAuthMPEnabled.value,
)
const oidcOAuthEnabled = computed(() => !isSubsiteUserOnMainHost.value && rawOidcOAuthEnabled.value)
const oidcOAuthProviderName = ref('OIDC')
const totpEnabled = ref(false)
const passkeyEnabled = ref(false)
const personalApiKeyEnabled = ref(true)
const apiKeyCreateVerificationEnabled = ref(true)
const barkNotifyEnabled = ref(true)
const feishuNotifyEnabled = ref(true)
const wecomNotifyEnabled = ref(true)

const hasNotificationsTab = computed(() =>
  balanceLowNotifyEnabled.value || barkNotifyEnabled.value || feishuNotifyEnabled.value || wecomNotifyEnabled.value
)

function isTabAvailable(tab: ProfileTab): boolean {
  if (tab === 'notifications') return hasNotificationsTab.value
  return knownProfileTabs.has(tab)
}

function applyPublicSettings(settings: typeof appStore.cachedPublicSettings): void {
  if (!settings) {
    return
  }
  rawContactInfo.value = settings.contact_info || ''
  balanceLowNotifyEnabled.value = settings.balance_low_notify_enabled ?? false
  systemDefaultThreshold.value = settings.balance_low_notify_threshold ?? 0
  balanceLowNotifyCooldownMinutes.value = Math.max(30, settings.balance_low_notify_cooldown_minutes ?? 30)
  balanceLowNotifyRunwayEnabled.value = settings.balance_low_notify_runway_enabled !== false
  balanceLowNotifyRunwayTiers.value = settings.balance_low_notify_runway_tiers || '60,30,20,10,5'
  rawGithubOAuthEnabled.value = settings.github_oauth_enabled ?? false
  rawGoogleOAuthEnabled.value = settings.google_oauth_enabled ?? false
  rawLinuxdoOAuthEnabled.value = settings.linuxdo_oauth_enabled ?? false
  rawDingtalkOAuthEnabled.value = settings.dingtalk_oauth_enabled ?? false
  rawWechatOAuthEnabled.value = isWeChatWebOAuthEnabled(settings)
  rawWechatOAuthOpenEnabled.value = typeof settings.wechat_oauth_open_enabled === 'boolean'
    ? settings.wechat_oauth_open_enabled
    : undefined
  rawWechatOAuthMPEnabled.value = typeof settings.wechat_oauth_mp_enabled === 'boolean'
    ? settings.wechat_oauth_mp_enabled
    : undefined
  rawOidcOAuthEnabled.value = settings.oidc_oauth_enabled ?? false
  oidcOAuthProviderName.value = settings.oidc_oauth_provider_name || 'OIDC'
  totpEnabled.value = settings.totp_enabled === true
  passkeyEnabled.value = settings.passkey_enabled === true
  personalApiKeyEnabled.value = settings.personal_api_key_enabled !== false
  apiKeyCreateVerificationEnabled.value = settings.api_key_create_verification_enabled !== false
  barkNotifyEnabled.value = settings.bark_notify_enabled !== false
  feishuNotifyEnabled.value = settings.feishu_notify_enabled !== false
  wecomNotifyEnabled.value = settings.wecom_notify_enabled !== false
}

// Hydrate synchronously from cachedPublicSettings so OAuth/passkey/notify cards
// render immediately on 0ms revisits without late pop-in.
applyPublicSettings(appStore.cachedPublicSettings)

const profileTabItems = computed<TabsItem[]>(() =>
  profileTabs
    .filter((tab) => isTabAvailable(tab.key))
    .map((tab) => ({
      label: t(`profile.tabs.${tab.key}`),
      icon: tab.icon,
      value: tab.key,
    })),
)

// Deep links (/profile?tab=security) and query sync; stays a no-op when tests mount without vue-router.
const instance = getCurrentInstance()

function currentRoute():
  | { query?: Record<string, unknown>; fullPath?: string }
  | undefined {
  return instance?.appContext.config.globalProperties.$route as
    | { query?: Record<string, unknown>; fullPath?: string }
    | undefined
}

function currentRouter():
  | { replace?: (location: { query: Record<string, unknown> }) => unknown }
  | undefined {
  return instance?.appContext.config.globalProperties.$router as
    | { replace?: (location: { query: Record<string, unknown> }) => unknown }
    | undefined
}

function syncTabFromRoute(): void {
  const route = currentRoute()
  if (!route) return
  const queryTab = route.query?.tab
  const rawTab = typeof queryTab === 'string'
    ? queryTab
    : Array.isArray(queryTab) && typeof queryTab[0] === 'string'
      ? queryTab[0]
      : ''
  activeTab.value = isTabAvailable(rawTab as ProfileTab)
    ? (rawTab as ProfileTab)
    : 'profile'
}

function selectProfileTab(tab: ProfileTab): void {
  if (!isTabAvailable(tab)) return
  activeTab.value = tab
  const route = currentRoute()
  const router = currentRouter()
  if (!route || !router?.replace) return
  const nextQuery: Record<string, unknown> = { ...(route.query ?? {}) }
  if (tab === 'profile') {
    delete nextQuery.tab
  } else {
    nextQuery.tab = tab
  }
  const currentTabQuery = typeof route.query?.tab === 'string' ? route.query.tab : ''
  const nextTabQuery = typeof nextQuery.tab === 'string' ? nextQuery.tab : ''
  if (currentTabQuery !== nextTabQuery) {
    void router.replace({ query: nextQuery })
  }
}

syncTabFromRoute()
watch(
  () => currentRoute()?.fullPath,
  () => syncTabFromRoute(),
)
watch(hasNotificationsTab, (available) => {
  if (!available && activeTab.value === 'notifications') {
    selectProfileTab('profile')
  }
})
watch(
  () => appStore.cachedPublicSettings,
  (settings) => {
    applyPublicSettings(settings)
  },
)
watch(
  activeTab,
  async () => {
    await nextTick()
    scrollActiveTabIntoView()
  },
  { flush: 'post' },
)

const tabsScrollRef = ref<HTMLElement | null>(null)
const tabsFadeStart = ref(false)
const tabsFadeEnd = ref(false)

function updateTabsFade(): void {
  const el = tabsScrollRef.value
  if (!el) {
    tabsFadeStart.value = false
    tabsFadeEnd.value = false
    return
  }
  tabsFadeStart.value = el.scrollLeft > 2
  tabsFadeEnd.value = el.scrollLeft + el.clientWidth < el.scrollWidth - 2
}

onMounted(async () => {
  syncTabFromRoute()
  await nextTick()
  scrollActiveTabIntoView()
  updateTabsFade()
  window.addEventListener('resize', updateTabsFade)

  const profileRefresh = authStore.refreshUser({ force: true }).catch((error) => {
    console.error('Failed to refresh profile:', error)
  })

  const settingsLoad = appStore.fetchPublicSettings()
    .then((settings) => {
      applyPublicSettings(settings)
    })
    .catch((error) => {
      console.error('Failed to load settings:', error)
    })

  await Promise.all([profileRefresh, settingsLoad])
  await nextTick()
  updateTabsFade()
})

onBeforeUnmount(() => {
  window.removeEventListener('resize', updateTabsFade)
})
</script>

<style scoped>
.profile-tabs-scroll[data-fade-start='true']:not([data-fade-end='true']) {
  mask-image: linear-gradient(to right, transparent, #000 24px);
  -webkit-mask-image: linear-gradient(to right, transparent, #000 24px);
}

.profile-tabs-scroll[data-fade-end='true']:not([data-fade-start='true']) {
  mask-image: linear-gradient(to right, #000 calc(100% - 24px), transparent);
  -webkit-mask-image: linear-gradient(to right, #000 calc(100% - 24px), transparent);
}

.profile-tabs-scroll[data-fade-start='true'][data-fade-end='true'] {
  mask-image: linear-gradient(to right, transparent, #000 24px, #000 calc(100% - 24px), transparent);
  -webkit-mask-image: linear-gradient(to right, transparent, #000 24px, #000 calc(100% - 24px), transparent);
}
</style>
