import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

import { describe, expect, it } from 'vitest'

const dir = dirname(fileURLToPath(import.meta.url))
const sidebarSource = readFileSync(resolve(dir, '../AppSidebar.vue'), 'utf8')
const authLayoutSource = readFileSync(resolve(dir, '../AuthLayout.vue'), 'utf8')
const plazaNavBarSource = readFileSync(resolve(dir, '../../modelPlaza/PlazaNavBar.vue'), 'utf8')
const homeViewSource = readFileSync(resolve(dir, '../../../views/HomeView.vue'), 'utf8')
const keyUsageViewSource = readFileSync(resolve(dir, '../../../views/KeyUsageView.vue'), 'utf8')

describe('site_logo sanitization and console header', () => {
  it('AppSidebar no longer renders a top-left console logo image', () => {
    expect(sidebarSource).not.toContain('sidebar-logo')
    expect(sidebarSource).not.toContain('siteLogo')
    expect(sidebarSource).not.toContain('/logo.svg')
  })

  it('public brand surfaces apply sanitizeUrl to effectiveSiteLogo', () => {
    for (const src of [authLayoutSource, plazaNavBarSource, homeViewSource, keyUsageViewSource]) {
      expect(src).toContain('appStore.effectiveSiteLogo')
      expect(src).toContain('sanitizeUrl(rawLogo,')
      expect(src).toContain('allowRelative: true')
      expect(src).toContain('allowDataUrl: true')
      expect(src).toContain('forbidSvg: true')
    }
  })
})
