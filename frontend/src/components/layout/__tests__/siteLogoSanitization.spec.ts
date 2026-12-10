import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

import { describe, expect, it } from 'vitest'

const dir = dirname(fileURLToPath(import.meta.url))
const sidebarSource = readFileSync(resolve(dir, '../AppSidebar.vue'), 'utf8')
const homeViewSource = readFileSync(resolve(dir, '../../../views/HomeView.vue'), 'utf8')
const keyUsageViewSource = readFileSync(resolve(dir, '../../../views/KeyUsageView.vue'), 'utf8')

describe('site_logo sanitization', () => {
  it('AppSidebar imports sanitizeUrl and applies it to effectiveSiteLogo', () => {
    expect(sidebarSource).toContain("import { sanitizeUrl } from '@/utils/url'")
    expect(sidebarSource).toContain('appStore.effectiveSiteLogo')
    expect(sidebarSource).toContain('sanitizeUrl(rawLogo,')
  })

  it('HomeView applies sanitizeUrl to effectiveSiteLogo', () => {
    expect(homeViewSource).toContain('appStore.effectiveSiteLogo')
    expect(homeViewSource).toContain('sanitizeUrl(rawLogo,')
  })

  it('KeyUsageView applies sanitizeUrl to effectiveSiteLogo', () => {
    expect(keyUsageViewSource).toContain('appStore.effectiveSiteLogo')
    expect(keyUsageViewSource).toContain('sanitizeUrl(rawLogo,')
  })

  it('all three pass allowRelative and allowDataUrl options', () => {
    for (const src of [sidebarSource, homeViewSource, keyUsageViewSource]) {
      expect(src).toContain('allowRelative: true')
      expect(src).toContain('allowDataUrl: true')
    }
  })
})
