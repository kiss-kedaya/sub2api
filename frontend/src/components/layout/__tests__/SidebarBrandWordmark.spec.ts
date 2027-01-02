import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { createMemoryHistory, createRouter } from 'vue-router'
import { mount } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'
import SidebarBrandWordmark from '../SidebarBrandWordmark.vue'
import { extractBrandMonogram, parseBrandWordmark } from '@/utils/brandWordmark'

const dir = dirname(fileURLToPath(import.meta.url))
const wordmarkSource = readFileSync(resolve(dir, '../SidebarBrandWordmark.vue'), 'utf8')
const fontsCssSource = readFileSync(resolve(dir, '../../../styles/fonts.css'), 'utf8')
const tokensCssSource = readFileSync(resolve(dir, '../../../styles/tokens.css'), 'utf8')

function mountWordmark(props: {
  name: string
  to?: string
  collapsed?: boolean
  variant?: 'sidebar' | 'header' | 'hero'
  version?: string
}) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/dashboard', component: { template: '<div />' } },
      { path: '/admin/dashboard', component: { template: '<div />' } },
      { path: '/home', component: { template: '<div />' } },
      { path: '/:pathMatch(.*)*', component: { template: '<div />' } },
    ],
  })
  return mount(SidebarBrandWordmark, {
    props: {
      name: props.name,
      to: props.variant && props.variant !== 'sidebar' ? props.to : (props.to ?? '/dashboard'),
      collapsed: props.collapsed ?? false,
      variant: props.variant,
      version: props.version,
    },
    global: {
      plugins: [router],
    },
  })
}

describe('parseBrandWordmark utility', () => {
  it('splits domain-shaped brands into sculpted stem and .tld suffix without hardcoding brand names', () => {
    const parsed = parseBrandWordmark('Sixoner.ai')
    expect(parsed).toMatchObject({
      fullText: 'Sixoner.ai',
      stem: 'Sixoner',
      suffix: '.ai',
      isDomain: true,
      hasCjk: false,
      isCjkPrimary: false,
      size: 'xl',
      monogram: 'S',
      isCjkMonogram: false,
    })

    expect(parseBrandWordmark('SoGPT.app')).toMatchObject({
      stem: 'SoGPT',
      suffix: '.app',
      isDomain: true,
      size: 'xl',
    })
  })

  it('detects CJK subsite names and steps fluidly across length tiers', () => {
    expect(parseBrandWordmark('测试分站')).toMatchObject({
      fullText: '测试分站',
      stem: '测试分站',
      suffix: '',
      isDomain: false,
      hasCjk: true,
      isCjkPrimary: true,
      size: 'xl',
      monogram: '测',
      isCjkMonogram: true,
    })

    expect(parseBrandWordmark('星海智算中心')).toMatchObject({
      isCjkPrimary: true,
      size: 'lg',
      monogram: '星',
    })

    expect(parseBrandWordmark('Acme Console')).toMatchObject({
      isDomain: false,
      isCjkPrimary: false,
      size: 'lg',
      monogram: 'A',
    })

    expect(parseBrandWordmark('Enterprise Cloud Gateway Studio')).toMatchObject({
      size: 'sm',
      monogram: 'E',
    })
  })

  it('extracts clean uppercase Latin or CJK initial monograms with safe empty fallback', () => {
    expect(extractBrandMonogram('studio.dev')).toBe('S')
    expect(extractBrandMonogram('  测试分站  ')).toBe('测')
    expect(extractBrandMonogram('   ')).toBe('A')
  })
})

describe('SidebarBrandWordmark component', () => {
  it('renders a large artistic domain lockup with accented italic .tld and no logo image or version badge', () => {
    const wrapper = mountWordmark({ name: 'Sixoner.ai' })

    const link = wrapper.get('.sidebar-brand-link')
    expect(link.attributes('href')).toBe('/dashboard')
    expect(link.attributes('title')).toBe('Sixoner.ai')

    const title = wrapper.get('.sidebar-brand-title')
    expect(title.text()).toBe('Sixoner.ai')
    expect(title.classes()).toContain('sidebar-brand-title--xl')
    expect(title.classes()).toContain('sidebar-brand-title--domain')
    expect(wrapper.get('.sidebar-brand-stem').text()).toBe('Sixoner')
    expect(wrapper.get('.sidebar-brand-tld').text()).toBe('.ai')
    expect(wrapper.find('img').exists()).toBe(false)
    expect(wrapper.find('[data-testid="sidebar-version-badge"]').exists()).toBe(false)
  })

  it('renders sculpted calligraphic CJK typography for Chinese subsite names', () => {
    const wrapper = mountWordmark({ name: '测试分站' })

    const title = wrapper.get('.sidebar-brand-title')
    expect(title.text()).toBe('测试分站')
    expect(title.classes()).toContain('sidebar-brand-title--cjk')
    expect(title.classes()).toContain('sidebar-brand-title--xl')
    expect(wrapper.find('.sidebar-brand-tld').exists()).toBe(false)
  })

  it('renders a sculptural initial monogram tile in the collapsed 4rem rail and emits navigate on click', async () => {
    const latin = mountWordmark({ name: 'Sixoner.ai', to: '/admin/dashboard', collapsed: true })
    expect(latin.find('.sidebar-brand-title').exists()).toBe(false)
    const homeLink = latin.get('.sidebar-brand-home-link')
    expect(homeLink.classes()).toContain('sidebar-brand-link')
    expect(homeLink.attributes('href')).toBe('/admin/dashboard')
    expect(homeLink.attributes('aria-label')).toBe('Sixoner.ai')
    expect(latin.get('.sidebar-brand-monogram').text()).toBe('S')
    await homeLink.trigger('click')
    expect(latin.emitted('navigate')).toHaveLength(1)

    const cjk = mountWordmark({ name: '测试分站', collapsed: true })
    const cjkMonogram = cjk.get('.sidebar-brand-monogram')
    expect(cjkMonogram.text()).toBe('测')
    expect(cjkMonogram.classes()).toContain('sidebar-brand-monogram--cjk')
  })

  it('renders a restrained formatted version pill only in expanded sidebar mode and moves it to collapsed tooltip', () => {
    const numeric = mountWordmark({ name: 'Sixoner.ai', version: '2.5.70' })
    const badge = numeric.get('[data-testid="sidebar-version-badge"]')
    expect(badge.text()).toBe('v2.5.70')
    expect(badge.classes()).toContain('sidebar-version-pill')

    const prefixed = mountWordmark({ name: 'Sixoner.ai', version: 'v2.5.70' })
    expect(prefixed.get('[data-testid="sidebar-version-badge"]').text()).toBe('v2.5.70')

    const preview = mountWordmark({ name: 'Sixoner.ai', version: 'local-preview' })
    expect(preview.get('[data-testid="sidebar-version-badge"]').text()).toBe('local-preview')

    const collapsed = mountWordmark({ name: 'Sixoner.ai', collapsed: true, version: '2.5.70' })
    expect(collapsed.find('[data-testid="sidebar-version-badge"]').exists()).toBe(false)
    expect(collapsed.get('.sidebar-brand-home-link').attributes('title')).toBe('Sixoner.ai (v2.5.70)')

    const header = mountWordmark({ name: 'Sixoner.ai', variant: 'header', version: '2.5.70' })
    expect(header.find('[data-testid="sidebar-version-badge"]').exists()).toBe(false)

    const hero = mountWordmark({ name: 'Sixoner.ai', variant: 'hero', version: '2.5.70' })
    expect(hero.find('[data-testid="sidebar-version-badge"]').exists()).toBe(false)
  })

  it('supports header and hero variants cleanly as inline spans or standalone links without duplicating CSS', async () => {
    const headerInline = mountWordmark({ name: 'Sixoner.ai', variant: 'header' })
    expect(headerInline.element.tagName).toBe('SPAN')
    expect(headerInline.attributes('data-brand-variant')).toBe('header')
    expect(headerInline.classes()).toContain('sidebar-brand--header')
    expect(headerInline.find('a').exists()).toBe(false)
    expect(headerInline.get('.sidebar-brand-title').text()).toBe('Sixoner.ai')
    expect(headerInline.get('.sidebar-brand-tld').text()).toBe('.ai')

    const headerLink = mountWordmark({ name: '测试分站', variant: 'header', to: '/home' })
    const anchor = headerLink.get('a.sidebar-brand-link')
    expect(anchor.attributes('href')).toBe('/home')
    expect(headerLink.get('.sidebar-brand-title').classes()).toContain('sidebar-brand-title--cjk')
    await anchor.trigger('click')
    expect(headerLink.emitted('navigate')).toHaveLength(1)

    const hero = mountWordmark({ name: 'SoGPT.app', variant: 'hero' })
    expect(hero.element.tagName).toBe('SPAN')
    expect(hero.attributes('data-brand-variant')).toBe('hero')
    expect(hero.classes()).toContain('sidebar-brand--hero')
    expect(hero.find('a').exists()).toBe(false)
    expect(hero.get('.sidebar-brand-stem').text()).toBe('SoGPT')
    expect(hero.get('.sidebar-brand-tld').text()).toBe('.app')
  })

  it('keeps self-hosted Fraunces + CJK editorial serif stack with zero external font CDNs or hardcoded brands', () => {
    expect(fontsCssSource).toContain("font-family: 'Fraunces'")
    expect(fontsCssSource).toContain('@fontsource/fraunces/files/fraunces-latin-700-normal.woff2')
    expect(fontsCssSource).toContain('@fontsource/fraunces/files/fraunces-latin-600-italic.woff2')
    expect(fontsCssSource).not.toMatch(/fonts\.googleapis\.com|fonts\.gstatic\.com|cdn\./i)
    expect(tokensCssSource).toContain('--font-brand-display:')
    expect(tokensCssSource).toContain("'STZhongsong'")
    expect(tokensCssSource).toContain("'Songti SC'")
    expect(wordmarkSource).toContain('var(--font-brand-display)')
    expect(wordmarkSource).not.toContain('transition-all')
    expect(wordmarkSource).not.toContain('text-shadow')
    expect(wordmarkSource).not.toMatch(/kedaya/i)
  })
})
