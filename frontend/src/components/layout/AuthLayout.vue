<template>
  <!--
    min-h-svh: `100vh` is the tallest viewport (browser chrome collapsed), so on a phone
    the page is taller than the visible area before any content loads.
    overflow-x-hidden + top alignment: a login card with OAuth buttons can be taller than
    the viewport; `overflow-hidden` + `items-center` used to clip its top edge and make it
    unreachable. Vertical scrolling stays available, horizontal stays clipped for the art.
  -->
  <div class="auth-paper relative flex min-h-svh items-start justify-center overflow-x-hidden p-4 pb-[calc(1rem+env(safe-area-inset-bottom))] sm:items-center">
    <!-- Background: plain white paper by day; the night background and grid are unchanged -->
    <div
      class="absolute inset-0 hidden bg-linear-to-br/srgb dark:block dark:from-dark-950 dark:via-dark-900 dark:to-dark-950"
    ></div>
    <div class="pointer-events-none absolute inset-0 hidden overflow-hidden dark:block">
      <!-- The mask stays still; the grid inside is one tile (3rem) larger than the screen on every side so it can slide. -->
      <div class="auth-grid-mask absolute inset-0">
        <div class="auth-grid absolute -inset-12"></div>
      </div>
    </div>

    <!-- Content: brand above a centred card, as in Nuxt UI's auth pages -->
    <div class="relative z-10 w-full max-w-md">
      <!-- Logo/Brand -->
      <div class="mb-6 flex flex-col items-center text-center">
        <!-- Custom Logo or Default Logo -->
        <template v-if="settingsLoaded">
          <div
            class="mb-4 inline-flex h-12 w-12 items-center justify-center overflow-hidden rounded-xl dark:shadow-lg dark:shadow-primary-500/30"
          >
            <img :src="siteLogo || '/logo.svg'" alt="Logo" class="h-full w-full object-contain" />
          </div>
          <!-- Brand text must stay readable in both themes: use the semantic text
               tokens instead of a hardcoded colour. The old scoped title style
               painted the site name transparent and it could vanish on the dark
               auth background. -->
          <h1 class="max-w-full text-highlighted">
            <SidebarBrandWordmark :name="siteName" variant="hero" />
          </h1>
          <p class="mt-1 text-sm text-muted">
            {{ siteSubtitle }}
          </p>
        </template>
      </div>

      <!-- Card Container: Quiet variant — one card, 2xl corners, hairline-free, light shadow -->
      <div class="auth-card overflow-hidden rounded-2xl bg-default p-5 sm:p-6">
        <slot />
      </div>

      <!-- Footer Links -->
      <div class="mt-6 text-center text-sm">
        <slot name="footer" />
      </div>

      <div class="mt-5 text-muted">
        <LegalFooterLinks />
      </div>

      <!-- Copyright -->
      <div class="mt-8 text-center text-xs text-muted">
        <div class="space-y-1.5">
          <p v-if="subsiteFooterText" class="wrap-anywhere">{{ subsiteFooterText }}</p>
          <p v-if="subsiteContactUrl">
            <a
              :href="subsiteContactUrl"
              target="_blank"
              rel="noopener noreferrer"
              class="font-medium text-primary transition-colors hover:text-primary/80"
            >
              {{ t('common.contactSupport') }}
            </a>
          </p>
          <p v-else-if="subsiteContactText" data-testid="auth-subsite-contact-text" class="wrap-anywhere">
            {{ t('common.contactSupport') }}: <span class="font-medium text-default select-all">{{ subsiteContactText }}</span>
          </p>
          <p>&copy; {{ currentYear }} {{ siteName }}. {{ t('home.footer.allRightsReserved') }}</p>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAppStore, useAuthStore } from '@/stores'
import LegalFooterLinks from '@/components/legal/LegalFooterLinks.vue'
import SidebarBrandWordmark from '@/components/layout/SidebarBrandWordmark.vue'
import '@/styles/console-elevation.css'
import '@/styles/auth-quiet.css'
import { sanitizeHttpsUrl, sanitizeSupportContactText, sanitizeUrl } from '@/utils/url'
import { resolveSiteDisplayName } from '@/utils/siteBrand'

const { t } = useI18n()
const appStore = useAppStore()
let authStore: ReturnType<typeof useAuthStore> | null = null
try {
  authStore = useAuthStore()
} catch {
  authStore = null
}

const isHostSubsite = computed(() => appStore.isSubsite)
const isSubsiteUser = computed(() => Boolean(authStore?.isSubsiteUser))
const siteName = computed(() => {
  if (!isHostSubsite.value && isSubsiteUser.value) {
    return resolveSiteDisplayName(
      authStore?.user?.tenant_profile?.site_name || appStore.effectiveSiteName || '',
      { isSubsite: true },
    )
  }
  return resolveSiteDisplayName(
    appStore.effectiveSiteName || appStore.cachedPublicSettings?.site_name || appStore.siteName,
    {
      isSubsite: isHostSubsite.value,
      subsiteDomain: appStore.subsiteDomain,
    },
  )
})
const siteLogo = computed(() => {
  const rawLogo =
    !isHostSubsite.value && isSubsiteUser.value
      ? (authStore?.user?.tenant_profile?.site_logo ?? appStore.effectiveSiteLogo ?? '')
      : (appStore.effectiveSiteLogo ?? appStore.siteLogo ?? '')
  return sanitizeUrl(rawLogo, { allowRelative: true, allowDataUrl: true, forbidSvg: true })
})
const siteSubtitle = computed(() => {
  const subtitle =
    !isHostSubsite.value && isSubsiteUser.value
      ? (authStore?.user?.tenant_profile?.site_subtitle ?? appStore.effectiveSiteSubtitle ?? '')
      : (appStore.effectiveSiteSubtitle ?? appStore.cachedPublicSettings?.site_subtitle ?? '')
  return subtitle || t('auth.defaultSubtitle')
})
const subsiteFooterText = computed(() => {
  if (!isHostSubsite.value && isSubsiteUser.value) {
    return (authStore?.user?.tenant_profile?.footer_text ?? appStore.effectiveFooterText ?? '').trim()
  }
  return (appStore.effectiveFooterText ?? appStore.subsiteFooterText ?? '').trim()
})
const subsiteContactUrl = computed(() => {
  if (!isHostSubsite.value && isSubsiteUser.value) {
    return sanitizeHttpsUrl(authStore?.user?.tenant_profile?.contact_url ?? appStore.effectiveContactUrl ?? '')
  }
  return sanitizeHttpsUrl(appStore.effectiveContactUrl ?? appStore.subsiteContactUrl ?? '')
})
const subsiteContactText = computed(() => {
  if (subsiteContactUrl.value) return ''
  if (!isHostSubsite.value && isSubsiteUser.value) {
    return sanitizeSupportContactText(authStore?.user?.tenant_profile?.contact_url ?? appStore.effectiveContactText ?? '')
  }
  return sanitizeSupportContactText(appStore.effectiveContactText ?? appStore.subsiteContactUrl ?? '')
})
const settingsLoaded = computed(() => appStore.publicSettingsLoaded)

const currentYear = computed(() => new Date().getFullYear())

onMounted(() => {
  appStore.fetchPublicSettings()
})
</script>

<style scoped>
@reference "../../style.css";
/* The grid used to move by animating `background-position` under a mask: the browser had to repaint the whole masked
   screen on every frame for as long as the page stayed open (measured on a phone-sized viewport: about 100 repaints a
   second while the page was idle, none in light mode). Now the mask sits on a still parent and the grid slides by exactly
   one tile with `transform`, which is composited and repaints nothing. Touch devices get no drift at all. */
.auth-grid-mask {
  mask-image: radial-gradient(circle at center, black 0%, transparent 78%);
}

.auth-grid {
  background-image:
    linear-gradient(rgba(58, 83, 117, 0.07) 1px, transparent 1px),
    linear-gradient(90deg, rgba(58, 83, 117, 0.07) 1px, transparent 1px);
  background-size: 48px 48px;
  animation: auth-grid-drift 28s linear infinite;
  will-change: transform;
}

html.dark .auth-grid {
  background-image:
    linear-gradient(rgba(145, 169, 201, 0.11) 1px, transparent 1px),
    linear-gradient(90deg, rgba(145, 169, 201, 0.11) 1px, transparent 1px);
}

@keyframes auth-grid-drift {
  from { transform: translate3d(0, 0, 0); }
  to { transform: translate3d(48px, 48px, 0); }
}

@media (prefers-reduced-motion: reduce), (pointer: coarse) {
  .auth-grid {
    animation: none;
    will-change: auto;
  }
}
</style>


