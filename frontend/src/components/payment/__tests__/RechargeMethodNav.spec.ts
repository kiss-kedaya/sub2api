import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import RechargeMethodNav from '../RechargeMethodNav.vue'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string) => key,
  }),
}))

function createTestRouter() {
  return createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/purchase', component: { template: '<div />' } },
      { path: '/deposit', component: { template: '<div />' } },
      { path: '/redeem', component: { template: '<div />' } },
    ],
  })
}

describe('RechargeMethodNav', () => {
  it('renders all 3 recharge channels with active aria-current when all flags are enabled', async () => {
    const router = createTestRouter()
    await router.push('/purchase')
    await router.isReady()

    const wrapper = mount(RechargeMethodNav, {
      props: {
        active: 'payment',
        paymentEnabled: true,
        cryptoEnabled: true,
        redeemEnabled: true,
      },
      global: {
        plugins: [router],
        stubs: { UIcon: true },
      },
    })

    expect(wrapper.find('[data-testid="recharge-method-nav"]').exists()).toBe(true)
    const paymentTab = wrapper.get('[data-testid="recharge-method-tab-payment"]')
    const cryptoTab = wrapper.get('[data-testid="recharge-method-tab-crypto"]')
    const redeemTab = wrapper.get('[data-testid="recharge-method-tab-redeem"]')

    expect(paymentTab.attributes('href')).toBe('/purchase')
    expect(paymentTab.attributes('aria-current')).toBe('page')
    expect(paymentTab.text()).toContain('billing.rechargeChannels.activeTag')

    expect(cryptoTab.attributes('href')).toBe('/deposit')
    expect(cryptoTab.attributes('aria-current')).toBeUndefined()

    expect(redeemTab.attributes('href')).toBe('/redeem')
    expect(redeemTab.attributes('aria-current')).toBeUndefined()
  })

  it('shows only 2 channels when crypto is disabled and adapts grid columns', async () => {
    const router = createTestRouter()
    await router.push('/redeem')
    await router.isReady()

    const wrapper = mount(RechargeMethodNav, {
      props: {
        active: 'redeem',
        paymentEnabled: true,
        cryptoEnabled: false,
        redeemEnabled: true,
      },
      global: {
        plugins: [router],
        stubs: { UIcon: true },
      },
    })

    expect(wrapper.find('[data-testid="recharge-method-tab-payment"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="recharge-method-tab-crypto"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="recharge-method-tab-redeem"]').attributes('aria-current')).toBe('page')
    expect(wrapper.html()).toContain('sm:grid-cols-2')
  })

  it('hides the switcher entirely when 1 or fewer channels are enabled', async () => {
    const router = createTestRouter()
    await router.push('/redeem')
    await router.isReady()

    const wrapper = mount(RechargeMethodNav, {
      props: {
        active: 'redeem',
        paymentEnabled: false,
        cryptoEnabled: false,
        redeemEnabled: true,
      },
      global: {
        plugins: [router],
        stubs: { UIcon: true },
      },
    })

    expect(wrapper.find('[data-testid="recharge-method-nav"]').exists()).toBe(false)
  })

  it('falls back to plain anchor links when mounted without Vue Router', () => {
    const wrapper = mount(RechargeMethodNav, {
      props: {
        active: 'crypto',
        paymentEnabled: true,
        cryptoEnabled: true,
        redeemEnabled: true,
      },
      global: {
        stubs: { UIcon: true },
      },
    })

    const cryptoTab = wrapper.get('[data-testid="recharge-method-tab-crypto"]')
    expect(cryptoTab.element.tagName.toLowerCase()).toBe('a')
    expect(cryptoTab.attributes('href')).toBe('/deposit')
    expect(cryptoTab.attributes('aria-current')).toBe('page')
  })
})
