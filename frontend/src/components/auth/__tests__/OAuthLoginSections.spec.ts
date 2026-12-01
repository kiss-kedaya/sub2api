import { mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import LinuxDoOAuthSection from '@/components/auth/LinuxDoOAuthSection.vue'
import DingTalkOAuthSection from '@/components/auth/DingTalkOAuthSection.vue'
import OidcOAuthSection from '@/components/auth/OidcOAuthSection.vue'

const routeState = vi.hoisted(() => ({
  query: {} as Record<string, unknown>
}))

vi.mock('vue-router', () => ({
  useRoute: () => routeState
}))

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string) => key
  })
}))

describe('OAuth login sections', () => {
  beforeEach(() => {
    routeState.query = { redirect: '/billing?plan=pro', aff: 'AFF123' }
    window.sessionStorage.clear()
    window.localStorage.clear()
  })

  it.each([
    ['linuxdo', LinuxDoOAuthSection],
    ['dingtalk', DingTalkOAuthSection],
    ['oidc', OidcOAuthSection]
  ] as const)('emits a %s start request from the original button', async (provider, component) => {
    const originalHref = window.location.href
    const wrapper = mount(component, { props: { affCode: 'AFF456' } })

    await wrapper.get('button').trigger('click')

    expect(wrapper.emitted('start')?.[0]?.[0]).toEqual({
      provider,
      params: { redirect: '/billing?plan=pro', aff_code: 'AFF456' }
    })
    expect(window.sessionStorage.getItem('oauth_aff_code')).toBe('AFF456')
    expect(window.location.href).toBe(originalHref)
  })

  it('includes a trimmed promo code and aff_code in the LinuxDo OAuth request', async () => {
    const wrapper = mount(LinuxDoOAuthSection, {
      props: {
        affCode: 'AFF456',
        promoCode: ' PROMO789 '
      }
    })

    await wrapper.get('button').trigger('click')

    expect(wrapper.emitted('start')?.[0]?.[0]).toEqual({
      provider: 'linuxdo',
      params: {
        redirect: '/billing?plan=pro',
        aff_code: 'AFF456',
        promo_code: 'PROMO789'
      }
    })
  })

  it.each([
    ['linuxdo', LinuxDoOAuthSection],
    ['dingtalk', DingTalkOAuthSection],
    ['oidc', OidcOAuthSection]
  ] as const)('renders a real SVG mark instead of text initials for %s', (_provider, component) => {
    const wrapper = mount(component)
    const svg = wrapper.find('button svg')
    expect(svg.exists()).toBe(true)
    expect(svg.find('text').exists()).toBe(false)
  })

  it.each([
    ['linuxdo', LinuxDoOAuthSection],
    ['dingtalk', DingTalkOAuthSection],
    ['oidc', OidcOAuthSection]
  ] as const)('sanitizes repeated array and unsafe redirect query params for %s', async (provider, component) => {
    routeState.query = { redirect: ['/billing?plan=pro', '/orders'] }
    const arrWrapper = mount(component)
    await arrWrapper.get('button').trigger('click')
    expect(arrWrapper.emitted('start')?.[0]?.[0]).toEqual({
      provider,
      params: { redirect: '/billing?plan=pro' }
    })

    routeState.query = { redirect: ['//evil.example/phish', '/orders'] }
    const badWrapper = mount(component)
    await badWrapper.get('button').trigger('click')
    expect(badWrapper.emitted('start')?.[0]?.[0]).toEqual({
      provider,
      params: { redirect: '/dashboard' }
    })
  })
})
