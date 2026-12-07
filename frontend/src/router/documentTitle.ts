import type { RouteLocationNormalizedLoaded } from 'vue-router'
import { getActivePinia } from 'pinia'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import type { CustomMenuItem } from '@/types'
import { resolveRouteDocumentTitle } from './title'
import { syncRouteSeo } from './seo'

/**
 * Read admin-only custom menu items from Pinia's state map without statically
 * importing `useAdminSettingsStore` (and its admin API dependency) into boot.
 */
export function readLoadedAdminCustomMenuItems(): CustomMenuItem[] {
  const pinia = getActivePinia()
  const adminSettings = pinia?.state.value?.adminSettings as
    | { customMenuItems?: CustomMenuItem[] }
    | undefined
  return Array.isArray(adminSettings?.customMenuItems) ? adminSettings.customMenuItems : []
}

/**
 * The one place that writes `document.title` for a route: translated title key, custom-menu page labels and the site name.
 * The navigation guard, the locale switch, the App shell and the boot sequence all call this, so they cannot drift apart.
 * Safe to call again whenever its inputs change (messages arrived, settings arrived, locale switched).
 */
export function applyDocumentTitle(
  route: Pick<RouteLocationNormalizedLoaded, 'name' | 'params' | 'meta'> &
    Partial<Pick<RouteLocationNormalizedLoaded, 'path' | 'query'>>,
): void {
  if (typeof document === 'undefined') return
  const appStore = useAppStore()
  const authStore = useAuthStore()
  const customMenuItems = [
    ...(appStore.cachedPublicSettings?.custom_menu_items ?? []),
    ...(authStore.isAdmin ? readLoadedAdminCustomMenuItems() : []),
  ]
  const resolvedTitle = resolveRouteDocumentTitle(route, appStore.siteName, customMenuItems)
  document.title = resolvedTitle
  syncRouteSeo(route, appStore.siteName, appStore.cachedPublicSettings?.site_subtitle, resolvedTitle)
}
