import { _api, addCollection } from '@iconify/vue'
import ui from '@nuxt/ui/vue-plugin'
import { kubaiCollection } from '@/components/icons/kubaiCollection'
export { useNuxtUiLocale } from './nuxtUiLocale'

/**
 * Offline icon registration:
 * - Register the build-time single-weight `kubai` Iconify collection synchronously
 *   so all `@nuxt/ui` built-in `i-kubai-*` icons and `<Icon>` render with zero network traffic.
 * - Explicit non-Kubai fallbacks (`i-lucide-github`, `i-lucide-gavel`) are embedded at build time
 *   from `@iconify-json/lucide` via `icon.clientBundle.scan` in `nuxt-ui.config.ts`.
 * - Disable Iconify's runtime API so an unbundled icon never hits `api.iconify.design`.
 */
addCollection(kubaiCollection)

_api.setFetch((async (input: RequestInfo | URL) => {
  if (import.meta.env.DEV) {
    console.warn(`[nuxt-ui] icon not bundled, not fetching from the Iconify API: ${String(input)}`)
  }
  throw new Error('Iconify API disabled')
}) as typeof fetch)

export default ui
