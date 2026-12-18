import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import nuxtUi from '@nuxt/ui/vue-plugin'
import TwoFactorSuggestionBanner from '../TwoFactorSuggestionBanner.vue'

const { getStatus } = vi.hoisted(() => ({
  getStatus: vi.fn(),
}))

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string) => key,
  }),
}))

vi.mock('@/api', () => ({
  totpAPI: {
    getStatus,
  },
}))

async function mountBanner(storageKey = 'keys') {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/', component: { template: '<div />' } },
      { path: '/profile', name: 'Profile', component: { template: '<div />' } },
    ],
  })
  await router.push('/')
  return mount(TwoFactorSuggestionBanner, {
    props: { storageKey },
    global: { plugins: [router, nuxtUi] },
  })
}

describe('TwoFactorSuggestionBanner', () => {
  beforeEach(() => {
    localStorage.clear()
    getStatus.mockReset()
  })

  afterEach(() => {
    localStorage.clear()
  })

  it('renders UBanner with Profile security link and persists dismissal to localStorage', async () => {
    getStatus.mockResolvedValueOnce({ feature_enabled: true, enabled: false })
    const wrapper = await mountBanner('keys')
    await flushPromises()

    const banner = wrapper.find('[data-test="two-factor-suggestion"]')
    expect(banner.exists()).toBe(true)
    expect(banner.text()).toContain('twoFactorSuggestion.title')
    expect(banner.text()).toContain('twoFactorSuggestion.body')

    const enableLink = banner.find('a')
    expect(enableLink.exists()).toBe(true)
    expect(enableLink.attributes('href')).toBe('/profile?tab=security')

    await banner.get('[data-slot="close"]').trigger('click')
    await flushPromises()
    expect(localStorage.getItem('totp-suggestion-dismissed:keys')).toBe('1')
    expect(wrapper.find('[data-test="two-factor-suggestion"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('stays hidden when previously dismissed, already enabled, or status call fails', async () => {
    localStorage.setItem('totp-suggestion-dismissed:payment', '1')
    getStatus.mockResolvedValueOnce({ feature_enabled: true, enabled: false })
    const dismissedWrapper = await mountBanner('payment')
    await flushPromises()
    expect(dismissedWrapper.find('[data-test="two-factor-suggestion"]').exists()).toBe(false)
    dismissedWrapper.unmount()

    localStorage.clear()
    getStatus.mockResolvedValueOnce({ feature_enabled: true, enabled: true })
    const enabledWrapper = await mountBanner('redeem')
    await flushPromises()
    expect(enabledWrapper.find('[data-test="two-factor-suggestion"]').exists()).toBe(false)
    enabledWrapper.unmount()

    getStatus.mockRejectedValueOnce(new Error('network'))
    const failedWrapper = await mountBanner('profile')
    await flushPromises()
    expect(failedWrapper.find('[data-test="two-factor-suggestion"]').exists()).toBe(false)
    failedWrapper.unmount()
  })

  it('uses UBanner and semantic tokens without hardcoded blue/slate/dark palette classes', () => {
    const source = readFileSync(resolve(__dirname, '../TwoFactorSuggestionBanner.vue'), 'utf8')
    expect(source).toContain('<UBanner')
    expect(source).not.toMatch(/\b(?:text|bg|border)-(?:blue|slate|gray|dark)-/)
  })

  it('cancels UBanner desktop lg:flex-1 left/right spacer defaults so desktop copy fills full width', async () => {
    getStatus.mockResolvedValueOnce({ feature_enabled: true, enabled: false })
    const wrapper = await mountBanner('keys')
    await flushPromises()

    const banner = wrapper.get('[data-test="two-factor-suggestion"]')
    const leftSlot = banner.get('[data-slot="left"]')
    const rightSlot = banner.get('[data-slot="right"]')
    expect(leftSlot.classes()).toContain('lg:hidden')
    expect(leftSlot.classes()).not.toContain('lg:flex')
    expect(rightSlot.classes()).toContain('lg:flex-none')
    expect(rightSlot.classes()).not.toContain('lg:flex-1')
    wrapper.unmount()
  })
})
