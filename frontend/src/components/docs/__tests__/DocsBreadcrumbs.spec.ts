import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import DocsBreadcrumbs from '../DocsBreadcrumbs.vue'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string, params?: Record<string, unknown>) =>
      params?.minutes ? `${key}:${params.minutes}` : key,
  }),
}))

async function mountBreadcrumbs(props: InstanceType<typeof DocsBreadcrumbs>['$props']) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/:pathMatch(.*)*', component: { template: '<div />' } }],
  })
  await router.push('/docs/start')
  return mount(DocsBreadcrumbs, {
    props,
    global: {
      plugins: [router],
    },
  })
}

describe('DocsBreadcrumbs', () => {
  it('renders UBreadcrumb items with home, category, active page, and reading time badge', async () => {
    const wrapper = await mountBreadcrumbs({
      homeLocation: '/docs',
      categoryLocation: '/docs/start',
      categoryLabel: 'Get started',
      pageTitle: 'Quickstart',
      readingMinutes: 4,
    })

    expect(wrapper.find('[data-testid="docs-breadcrumbs"]').exists()).toBe(true)
    expect(wrapper.find('nav[aria-label="docs.breadcrumbsLabel"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="docs-breadcrumb-category"]').text()).toBe('Get started')
    expect(wrapper.get('[aria-current="page"]').text()).toBe('Quickstart')
    expect(wrapper.get('[data-testid="docs-reading-time"]').text()).toContain('docs.readingTime:4')
    wrapper.unmount()
  })

  it('links pageTitle when subPageLabel and pageLocation are provided and omits reading time when 0', async () => {
    const wrapper = await mountBreadcrumbs({
      homeLocation: '/docs',
      categoryLocation: '/docs/guides',
      categoryLabel: 'Guides',
      pageTitle: 'Streaming',
      pageLocation: '/docs/guides/streaming',
      subPageLabel: 'SSE Events',
      readingMinutes: 0,
    })

    const links = wrapper.findAll('a')
    expect(links.some((link) => link.text() === 'Streaming' && link.attributes('href') === '/docs/guides/streaming')).toBe(true)
    expect(wrapper.get('[aria-current="page"]').text()).toBe('SSE Events')
    expect(wrapper.find('[data-testid="docs-reading-time"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('uses UBreadcrumb and semantic tokens without hardcoded slate/dark/blue classes', () => {
    const source = readFileSync(resolve(__dirname, '../DocsBreadcrumbs.vue'), 'utf8')
    expect(source).toContain('<UBreadcrumb')
    expect(source).not.toMatch(/\b(?:text|bg|border)-(?:slate|gray|dark|blue)-/)
  })
})
