import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { _api as iconifyApi, iconLoaded } from '@iconify/vue'
import { nuxtUiOptions } from '../../../../nuxt-ui.config'
import '@/plugins/nuxtUi'
import Icon from '../Icon.vue'
import {
  LEGACY_ICON_ALIASES,
  LUCIDE_FALLBACK_ICONS,
  LUCIDE_TO_KUBAI_ALIASES,
  NUXT_UI_KUBAI_ICONS,
  resolveIcon,
} from '../iconAliases'
import {
  KUBAI_COLLECTION_META,
  KUBAI_ICON_NAMES,
  kubaiCollection,
} from '../kubaiCollection'

function mockReducedMotion(reduced: boolean) {
  vi.spyOn(window, 'matchMedia').mockImplementation((query: string) => ({
    matches: query.includes('prefers-reduced-motion') ? reduced : true,
    media: query,
    onchange: null,
    addListener: vi.fn(),
    removeListener: vi.fn(),
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
    dispatchEvent: vi.fn(),
  }) as unknown as MediaQueryList)
}

describe('Kubai Icons dual-track single source of truth', () => {
  beforeEach(() => {
    document.documentElement.classList.remove('motion-reduce')
    mockReducedMotion(false)
  })

  afterEach(() => {
    vi.restoreAllMocks()
    document.documentElement.classList.remove('motion-reduce')
  })

  it('maps 100% of the 85 legacy Icon.vue keys to bundled offline kubai icons', () => {
    const legacyEntries = Object.entries(LEGACY_ICON_ALIASES)
    expect(legacyEntries).toHaveLength(85)

    for (const [legacyKey, kubaiName] of legacyEntries) {
      const resolved = resolveIcon(legacyKey)
      expect(resolved.isFallback, `${legacyKey} should not fallback`).toBe(false)
      expect(resolved.kubaiName, `${legacyKey} -> ${kubaiName}`).toBe(kubaiName)
      expect(resolved.iconifyName).toBe(`kubai:${kubaiName}`)
      expect(KUBAI_ICON_NAMES.has(kubaiName), `${kubaiName} missing from kubaiCollection`).toBe(true)
      expect(iconLoaded(resolved.iconifyName), `${resolved.iconifyName} should be loaded offline`).toBe(true)
    }
  })

  it('switches all 43 Nuxt UI built-in defaultIcons to i-kubai-* with iconLoaded() === true', () => {
    const configIcons = nuxtUiOptions.ui.icons
    const configEntries = Object.entries(configIcons)
    expect(configEntries).toHaveLength(43)
    expect(configIcons).toEqual(NUXT_UI_KUBAI_ICONS)

    for (const [slotKey, iconName] of configEntries) {
      expect(iconName.startsWith('i-kubai-'), `${slotKey}: ${iconName}`).toBe(true)
      const iconifyId = iconName.replace(/^i-/, '')
      expect(iconLoaded(iconifyId), `Nuxt UI defaultIcon ${slotKey} (${iconifyId}) not loaded`).toBe(true)
      expect(iconLoaded(`kubai:${iconName.replace(/^i-kubai-/, '')}`)).toBe(true)
    }
  })

  it('covers 100% of Lucide -> Kubai semantic aliases and keeps offline bundle under 40 KB gz', () => {
    for (const [lucideName, kubaiName] of Object.entries(LUCIDE_TO_KUBAI_ALIASES)) {
      const resolved = resolveIcon(`i-lucide-${lucideName}`)
      expect(resolved.isFallback).toBe(false)
      expect(resolved.kubaiName).toBe(kubaiName)
      expect(KUBAI_ICON_NAMES.has(kubaiName), `${lucideName} -> ${kubaiName} missing`).toBe(true)
      expect(iconLoaded(`kubai:${kubaiName}`), `${lucideName} -> kubai:${kubaiName} not loaded`).toBe(true)
    }

    expect(kubaiCollection.prefix).toBe('kubai')
    expect(KUBAI_COLLECTION_META.iconCount).toBe(Object.keys(kubaiCollection.icons).length)
    expect(KUBAI_COLLECTION_META.iconCount).toBeGreaterThanOrEqual(250)
    expect(KUBAI_COLLECTION_META.jsonGzipBytes).toBeLessThan(40 * 1024)
  })

  it('routes explicit non-Kubai icons (gavel, github) to bundled Lucide fallbacks and keeps network fetch disabled', async () => {
    expect(resolveIcon('gavel')).toEqual({
      iconifyName: LUCIDE_FALLBACK_ICONS.gavel,
      kubaiName: null,
      isFallback: true,
    })
    expect(resolveIcon('i-lucide-github')).toEqual({
      iconifyName: LUCIDE_FALLBACK_ICONS.github,
      kubaiName: null,
      isFallback: true,
    })

    const fetchFn = iconifyApi.getFetch()
    expect(fetchFn).toBeTypeOf('function')
    await expect(fetchFn!('https://api.iconify.design/kubai.json' as unknown as RequestInfo)).rejects.toThrow()
  })

  it('renders Track A inline SVG synchronously for legacy camelCase, kebab-case, i-kubai-*, and i-lucide-* inputs', () => {
    for (const name of ['checkCircle', 'rotate-cw', 'i-kubai-sparkles', 'i-lucide-refresh-cw']) {
      const wrapper = mount(Icon, { props: { name, size: 'sm' } })
      const svg = wrapper.find('svg')
      expect(svg.exists(), `expected inline <svg> for "${name}"`).toBe(true)
      expect(svg.classes()).toContain('h-4')
      expect(svg.classes()).toContain('w-4')
      wrapper.unmount()
    }

    const numeric = mount(Icon, { props: { name: 'check', size: 18, strokeWidth: 2 } })
    const svg = numeric.get('svg')
    expect(svg.attributes('width')).toBe('18')
    expect(svg.attributes('height')).toBe('18')
    expect(svg.html()).toContain('stroke-width="2"')
    numeric.unmount()
  })

  it('supports opt-in Track B animated mode and respects prefers-reduced-motion', async () => {
    // Under prefers-reduced-motion: reduce, animated stays on static Track A SVG
    mockReducedMotion(true)
    const reduced = mount(Icon, { props: { name: 'check', animated: true, size: 'md' } })
    await flushPromises()
    expect(reduced.find('svg').exists()).toBe(true)
    expect(reduced.find('svg').classes()).toContain('h-5')
    reduced.unmount()

    // When motion is permitted, animated lazy-loads the kubai-icons-vue/line component
    mockReducedMotion(false)
    const animated = mount(Icon, { props: { name: 'check', animated: true, size: 'lg' } })
    await flushPromises()
    expect(animated.find('svg').exists()).toBe(true)
    animated.unmount()
  })
})
