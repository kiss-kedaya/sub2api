import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

const here = dirname(fileURLToPath(import.meta.url))
const read = (path: string) => readFileSync(resolve(here, path), 'utf8')

describe('navigation contract', () => {
  it('does not hard-navigate from console navigation or ticket switching', () => {
    const owned = [
      '../AppSidebar.vue',
      '../AppHeader.vue',
      '../PageNavbar.vue',
      '../UserMenu.vue',
      '../ConsoleNavigationSearch.vue',
      '../../../views/TicketsView.vue',
      '../../../composables/useTicketWorkspace.ts'
    ]
    for (const path of owned) {
      const source = read(path)
      expect(source, path).not.toMatch(/window\.location\.(?:href|assign|replace)|location\.href\s*=/)
    }
  })

  it('mounts the console shell once and keys pages by route pattern', () => {
    const app = read('../../../App.vue')
    expect(app).toMatch(/<UApp\b[^>]*:locale="nuxtUiLocale"/)
    expect(app).toMatch(/<UApp\b[^>]*:tooltip="tooltipConfig"/)
    expect(app).toMatch(/<UApp\b[^>]*:toaster="toasterConfig"/)
    expect(app).toContain('<AppLayout v-if="consoleShell">')
    expect(app).toContain('useClientAnchorNavigation(router)')
    expect(read('../AppLayout.vue')).toContain('CONSOLE_SHELL_KEY')
  })

  it('wraps the resolved page, not <RouterView>, in the instant page transition', () => {
    const app = read('../../../App.vue')
    const routeTransition = read('../RoutePageTransition.vue')
    const routeTransitionCode = routeTransition.replace(/<!--[\s\S]*?-->/g, '')
    // vue-router 5 rejects <router-view> directly inside <transition> (R0060); that
    // shape is what stranded pages at opacity 0 after a few sidebar jumps.
    expect(app).not.toContain('<slot><RouterView /></slot>')
    expect(app).toContain('<RoutePageTransition />')
    expect(routeTransitionCode).toContain('<RouterView v-slot="{ Component, route: current }">')
    expect(routeTransitionCode).not.toContain('mode="out-in"')
    expect(routeTransitionCode).toContain('@leave="onInstantLeave"')
  })
})
