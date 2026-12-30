<template>
  <header class="plaza-public-nav">
    <div class="plaza-public-nav-inner">
      <RouterLink to="/home" class="plaza-public-brand flex min-w-0 items-center gap-2.5 transition-opacity">
        <template v-if="settings">
          <span class="plaza-public-logo rounded-lg">
            <img :src="siteLogo || '/logo.svg'" alt="Logo" class="h-full w-full object-contain" />
          </span>
          <SidebarBrandWordmark :name="siteName" variant="header" />
        </template>
        <template v-else>
          <span class="h-9 w-9 shrink-0 animate-pulse motion-reduce:animate-none rounded-lg bg-elevated" aria-hidden="true"></span>
          <span class="h-5 w-28 animate-pulse motion-reduce:animate-none rounded-sm bg-elevated" aria-hidden="true"></span>
        </template>
      </RouterLink>

      <div class="flex shrink-0 items-center gap-3">
        <RouterLink
          to="/docs?page=agent-setup"
          class="hidden text-sm font-medium text-(--signal-muted) transition-colors hover:text-(--signal-text) sm:inline-flex"
        >
          {{ t('nav.docs') }}
        </RouterLink>
        <RouterLink
          v-if="isAuthenticated"
          :to="backTarget"
          class="btn btn-primary min-h-11 sm:min-h-0"
        >
          {{ t('modelPlaza.nav.backToDashboard') }}
        </RouterLink>
        <RouterLink
          v-else
          :to="{ path: '/login', query: { redirect: '/model-plaza' } }"
          class="btn btn-primary min-h-11 sm:min-h-0"
        >
          {{ t('modelPlaza.nav.login') }}
        </RouterLink>
      </div>
    </div>
  </header>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { sanitizeUrl } from '@/utils/url'
import { resolveSiteDisplayName } from '@/utils/siteBrand'
import SidebarBrandWordmark from '@/components/layout/SidebarBrandWordmark.vue'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'

const { t } = useI18n()
const appStore = useAppStore()
const authStore = useAuthStore()

const settings = computed(() => appStore.cachedPublicSettings)
const isHostSubsite = computed(
  () => Boolean(settings.value?.tenant_isolated) || (settings.value?.subsite_id ?? 0) > 0 || appStore.isSubsite
)
const siteName = computed(() => {
  if (!isHostSubsite.value && authStore.isSubsiteUser) {
    return resolveSiteDisplayName(
      authStore.user?.tenant_profile?.site_name || appStore.effectiveSiteName || '',
      { isSubsite: true },
    )
  }
  return resolveSiteDisplayName(
    appStore.effectiveSiteName || settings.value?.site_name || appStore.siteName,
    {
      isSubsite: isHostSubsite.value,
      subsiteDomain: settings.value?.subsite_domain || appStore.subsiteDomain,
    },
  )
})
const siteLogo = computed(() => {
  const rawLogo =
    !isHostSubsite.value && authStore.isSubsiteUser
      ? (authStore.user?.tenant_profile?.site_logo ?? appStore.effectiveSiteLogo ?? '')
      : (appStore.effectiveSiteLogo ?? settings.value?.site_logo ?? '')
  return sanitizeUrl(rawLogo, { allowRelative: true, allowDataUrl: true, forbidSvg: true })
})
const isAuthenticated = computed(() => authStore.isAuthenticated)
const backTarget = computed(() => (authStore.isAdmin ? '/admin/dashboard' : '/dashboard'))
</script>

<style scoped>
.plaza-public-nav {
  position: sticky;
  top: 0;
  z-index: 40;
  background: var(--signal-surface, #ffffff);
  border-bottom: 1px solid var(--signal-line, #dedee4);
  color: var(--signal-text, #1c1c1e);
}

.plaza-public-nav-inner {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  max-width: 90rem;
  margin-inline: auto;
  padding: 10px 16px;
}

.plaza-public-logo {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 36px;
  height: 36px;
  overflow: hidden;
  border: 1px solid var(--signal-line, #dedee4);
  background: var(--signal-surface, #ffffff);
}

@media (hover: hover) and (pointer: fine) {
  .plaza-public-brand:hover {
    opacity: 0.85;
  }
}

@media (min-width: 640px) {
  .plaza-public-nav-inner {
    gap: 16px;
    padding: 12px 24px;
  }
}

@media (min-width: 1024px) {
  .plaza-public-nav-inner {
    padding: 12px 32px;
  }
}
</style>
