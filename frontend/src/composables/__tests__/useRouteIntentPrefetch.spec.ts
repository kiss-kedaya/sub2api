import { defineComponent, h, nextTick } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useAuthStore } from '@/stores/auth'
import {
  _resetRoutePrefetchRegistryForTests,
  registerRouteDataPrefetcher,
} from '@/router/routePrefetchRegistry'
import { useRouteIntentPrefetch } from '../useRouteIntentPrefetch'

const prefetchMocks = vi.hoisted(() => ({
  registerUserRoutePrefetchers: vi.fn(),
  registerAdminRoutePrefetchers: vi.fn(),
}))

vi.mock('@/router/prefetchUserRoutes', () => ({
  registerUserRoutePrefetchers: prefetchMocks.registerUserRoutePrefetchers,
}))

vi.mock('@/router/prefetchAdminRoutes', () => ({
  registerAdminRoutePrefetchers: prefetchMocks.registerAdminRoutePrefetchers,
}))

describe('useRouteIntentPrefetch', () => {
  beforeEach(() => {
    _resetRoutePrefetchRegistryForTests()
    prefetchMocks.registerUserRoutePrefetchers.mockReset()
    prefetchMocks.registerAdminRoutePrefetchers.mockReset()
  })

  afterEach(() => {
    document.body.innerHTML = ''
    vi.useRealTimers()
    vi.restoreAllMocks()
    Reflect.deleteProperty(navigator, 'connection')
    setActivePinia(undefined)
  })

  it('prefetches lazy route chunks once on pointer hover or keyboard focus and ignores external links', async () => {
    const keysLoader = vi.fn().mockResolvedValue({ default: defineComponent({ render: () => h('div') }) })
    const docsLoader = vi.fn().mockResolvedValue({ default: defineComponent({ render: () => h('div') }) })

    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/', component: defineComponent({ render: () => h('div') }) },
        { path: '/keys', component: keysLoader },
        { path: '/docs', component: docsLoader },
      ],
    })
    await router.push('/')
    await router.isReady()

    const Host = defineComponent({
      setup() {
        useRouteIntentPrefetch(router)
        return () =>
          h('div', [
            h('a', { id: 'keys-link', href: '/keys' }, 'Keys'),
            h('a', { id: 'docs-link', href: '/docs?page=agent-setup' }, 'Docs'),
            h('a', { id: 'ext-link', href: 'https://example.com', target: '_blank' }, 'External'),
          ])
      },
    })

    const wrapper = mount(Host, { attachTo: document.body, global: { plugins: [router] } })
    await nextTick()

    // Pointer hover warms /keys once
    const keysEl = wrapper.get('#keys-link').element
    keysEl.dispatchEvent(new MouseEvent('pointerover', { bubbles: true }))
    keysEl.dispatchEvent(new MouseEvent('pointerover', { bubbles: true }))
    await flushPromises()
    expect(keysLoader).toHaveBeenCalledTimes(1)

    // Keyboard focus warms /docs once
    const docsEl = wrapper.get('#docs-link').element
    docsEl.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
    await flushPromises()
    expect(docsLoader).toHaveBeenCalledTimes(1)

    // External link never triggers anything
    const extEl = wrapper.get('#ext-link').element
    extEl.dispatchEvent(new MouseEvent('pointerover', { bubbles: true }))
    await flushPromises()
    expect(keysLoader).toHaveBeenCalledTimes(1)
    expect(docsLoader).toHaveBeenCalledTimes(1)

    wrapper.unmount()
  })

  it('triggers instant pointerdown and 65ms debounced hover data prefetch when authenticated, and cancels on pointerout', async () => {
    vi.useFakeTimers()
    const pinia = createPinia()
    setActivePinia(pinia)
    const authStore = useAuthStore()
    authStore.token = 'tok-1'
    authStore.user = { id: 1, role: 'user', email: 'u@example.test' } as never

    const purchaseData = vi.fn().mockResolvedValue(undefined)
    const billingData = vi.fn().mockResolvedValue(undefined)
    registerRouteDataPrefetcher('/purchase', purchaseData)
    registerRouteDataPrefetcher('/billing', billingData)

    const purchaseLoader = vi.fn().mockResolvedValue({ default: defineComponent({ render: () => h('div') }) })
    const billingLoader = vi.fn().mockResolvedValue({ default: defineComponent({ render: () => h('div') }) })

    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/dashboard', component: defineComponent({ render: () => h('div') }) },
        { path: '/purchase', component: purchaseLoader },
        { path: '/billing', component: billingLoader },
      ],
    })
    await router.push('/dashboard')
    await router.isReady()

    const Host = defineComponent({
      setup() {
        useRouteIntentPrefetch(router)
        return () =>
          h('div', [
            h('a', { id: 'purchase-link', href: '/purchase' }, 'Purchase'),
            h('a', { id: 'billing-link', href: '/billing' }, 'Billing'),
          ])
      },
    })

    const wrapper = mount(Host, { attachTo: document.body, global: { plugins: [pinia, router] } })
    await flushPromises()

    // User prefetchers registered lazily; admin prefetchers NOT registered for regular user.
    expect(prefetchMocks.registerUserRoutePrefetchers).toHaveBeenCalledTimes(1)
    expect(prefetchMocks.registerAdminRoutePrefetchers).not.toHaveBeenCalled()

    const purchaseEl = wrapper.get('#purchase-link').element
    const billingEl = wrapper.get('#billing-link').element

    // Quick sweep over /billing (< 65ms) followed by pointerout cancels data prefetch.
    billingEl.dispatchEvent(new MouseEvent('pointerover', { bubbles: true }))
    vi.advanceTimersByTime(30)
    billingEl.dispatchEvent(new MouseEvent('pointerout', { bubbles: true, relatedTarget: document.body }))
    vi.advanceTimersByTime(100)
    expect(billingData).not.toHaveBeenCalled()

    // Sustained hover (>= 65ms) triggers debounced data prefetch.
    billingEl.dispatchEvent(new MouseEvent('pointerover', { bubbles: true }))
    vi.advanceTimersByTime(64)
    expect(billingData).not.toHaveBeenCalled()
    vi.advanceTimersByTime(1)
    expect(billingData).toHaveBeenCalledTimes(1)

    // pointerdown triggers data prefetch immediately (0ms).
    purchaseEl.dispatchEvent(new MouseEvent('pointerdown', { bubbles: true, button: 0 }))
    expect(purchaseData).toHaveBeenCalledTimes(1)
    expect(purchaseLoader).toHaveBeenCalledTimes(1)

    // Right-click pointerdown does NOT trigger speculative data prefetch.
    purchaseData.mockClear()
    vi.advanceTimersByTime(6_000)
    purchaseEl.dispatchEvent(new MouseEvent('pointerdown', { bubbles: true, button: 2 }))
    expect(purchaseData).not.toHaveBeenCalled()

    wrapper.unmount()
  })

  it('staggers idle JS chunk warming for role routes, wires admin prefetchers for admins, and respects saveData', async () => {
    vi.useFakeTimers()
    const pinia = createPinia()
    setActivePinia(pinia)
    const authStore = useAuthStore()
    authStore.token = 'admin-tok'
    authStore.user = { id: 1, role: 'admin', email: 'admin@example.test' } as never

    const purchaseLoader = vi.fn().mockResolvedValue({ default: defineComponent({ render: () => h('div') }) })
    const adminUsersLoader = vi.fn().mockResolvedValue({ default: defineComponent({ render: () => h('div') }) })
    const notFoundLoader = vi.fn().mockResolvedValue({ default: defineComponent({ render: () => h('div') }) })

    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/admin/dashboard', component: defineComponent({ render: () => h('div') }) },
        { path: '/admin/users', component: adminUsersLoader, meta: { requiresAuth: true, requiresAdmin: true } },
        { path: '/purchase', component: purchaseLoader, meta: { requiresAuth: true } },
        { path: '/:pathMatch(.*)*', name: 'NotFound', component: notFoundLoader },
      ],
    })
    await router.push('/admin/dashboard')
    await router.isReady()

    const Host = defineComponent({
      setup() {
        useRouteIntentPrefetch(router)
        return () => h('div', [h('a', { id: 'users-link', href: '/admin/users' }, 'Users')])
      },
    })

    const wrapper = mount(Host, { attachTo: document.body, global: { plugins: [pinia, router] } })
    await flushPromises()

    expect(prefetchMocks.registerUserRoutePrefetchers).toHaveBeenCalledTimes(1)
    expect(prefetchMocks.registerAdminRoutePrefetchers).toHaveBeenCalledTimes(1)

    // Idle pre-warming does not fire immediately before settle delay.
    expect(adminUsersLoader).not.toHaveBeenCalled()
    expect(purchaseLoader).not.toHaveBeenCalled()

    // Advance past initial settle + staggered idle steps.
    await vi.advanceTimersByTimeAsync(2_000)
    expect(adminUsersLoader).toHaveBeenCalledTimes(1)
    expect(purchaseLoader).toHaveBeenCalledTimes(1)
    // Unmatched paths (e.g. /channel-status) must never warm NotFoundView.
    expect(notFoundLoader).not.toHaveBeenCalled()

    wrapper.unmount()

    // With saveData=true, neither data prefetch nor idle JS warming runs.
    Object.defineProperty(navigator, 'connection', {
      configurable: true,
      value: { saveData: true },
    })
    const blockedData = vi.fn().mockResolvedValue(undefined)
    const blockedLoader = vi.fn().mockResolvedValue({ default: defineComponent({ render: () => h('div') }) })
    registerRouteDataPrefetcher('/deposit', blockedData)

    const router2 = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/dashboard', component: defineComponent({ render: () => h('div') }) },
        { path: '/deposit', component: blockedLoader, meta: { requiresAuth: true } },
      ],
    })
    await router2.push('/dashboard')
    await router2.isReady()

    const Host2 = defineComponent({
      setup() {
        useRouteIntentPrefetch(router2)
        return () => h('div', [h('a', { id: 'deposit-link', href: '/deposit' }, 'Deposit')])
      },
    })
    const wrapper2 = mount(Host2, { attachTo: document.body, global: { plugins: [pinia, router2] } })
    await flushPromises()

    wrapper2.get('#deposit-link').element.dispatchEvent(new MouseEvent('pointerdown', { bubbles: true, button: 0 }))
    await vi.advanceTimersByTimeAsync(2_000)

    expect(blockedData).not.toHaveBeenCalled()
    expect(blockedLoader).not.toHaveBeenCalled()
    wrapper2.unmount()
  })
})
