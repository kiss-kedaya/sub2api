import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, shallowMount } from '@vue/test-utils'
import axios, { AxiosHeaders, type AxiosAdapter, type InternalAxiosRequestConfig } from 'axios'

const routeState = vi.hoisted(() => ({
  query: {} as Record<string, unknown>,
}))
const loadStripe = vi.hoisted(() => vi.fn())
const stripeInstance = vi.hoisted(() => ({
  confirmAlipayPayment: vi.fn(),
  confirmWechatPayPayment: vi.fn(),
}))
const mockRefreshAuthTokens = vi.hoisted(() => vi.fn())

vi.mock('vue-router', async () => {
  const actual = await vi.importActual<typeof import('vue-router')>('vue-router')
  return {
    ...actual,
    useRoute: () => routeState,
  }
})

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => key,
    }),
  }
})

vi.mock('@stripe/stripe-js/pure', () => ({
  loadStripe,
}))

vi.mock('@/api/tokenRefresh', async () => {
  const actual = await vi.importActual<typeof import('@/api/tokenRefresh')>('@/api/tokenRefresh')
  return {
    ...actual,
    refreshAuthTokens: (...args: unknown[]) => mockRefreshAuthTokens(...args),
  }
})

import { apiClient } from '@/api/client'
import StripePopupView from '../StripePopupView.vue'

function mountPopup() {
  return shallowMount(StripePopupView, {
    global: {
      stubs: {
        UIcon: true,
      },
    },
  })
}

function dispatchInit(
  origin = window.location.origin,
  data: Record<string, unknown> = {
    type: 'STRIPE_POPUP_INIT',
    clientSecret: 'pi_secret_123',
    publishableKey: 'pk_test_123',
  },
) {
  window.dispatchEvent(new MessageEvent('message', { origin, data }))
}

function makeAxiosResponse(config: InternalAxiosRequestConfig, status: number, data: unknown) {
  return {
    data,
    status,
    statusText: status === 200 ? 'OK' : 'Unauthorized',
    headers: new AxiosHeaders(),
    config,
  }
}

describe('StripePopupView (FEUSR-03)', () => {
  let originalAdapter: typeof apiClient.defaults.adapter
  let openerPostMessage: ReturnType<typeof vi.fn>
  let windowCloseSpy: ReturnType<typeof vi.spyOn>
  const originalOpener = window.opener

  beforeEach(() => {
    vi.useFakeTimers()
    originalAdapter = apiClient.defaults.adapter
    routeState.query = {
      order_id: '42',
      method: 'wechat_pay',
      amount: '100',
    }
    localStorage.clear()
    sessionStorage.clear()
    loadStripe.mockReset().mockResolvedValue(stripeInstance)
    stripeInstance.confirmAlipayPayment.mockReset().mockResolvedValue({})
    stripeInstance.confirmWechatPayPayment.mockReset().mockResolvedValue({
      paymentIntent: { status: 'requires_action' },
    })
    mockRefreshAuthTokens.mockReset()
    openerPostMessage = vi.fn()
    Object.defineProperty(window, 'opener', {
      configurable: true,
      value: { postMessage: openerPostMessage },
    })
    windowCloseSpy = vi.spyOn(window, 'close').mockImplementation(() => undefined)
  })

  afterEach(() => {
    apiClient.defaults.adapter = originalAdapter
    Object.defineProperty(window, 'opener', {
      configurable: true,
      value: originalOpener,
    })
    windowCloseSpy.mockRestore()
    vi.useRealTimers()
  })

  it('rejects empty, control-char, path-traversal, and query-injection order_id values without initializing or polling', async () => {
    const invalidOrderIds = [
      '',
      '   ',
      '../admin/users',
      '..',
      '42/cancel',
      '42\\evil',
      '42\r\nX-Inject: 1',
      '42\x00',
      '42&status=success',
      '42?foo=1',
      '42#frag',
      '%2e%2e',
    ]

    for (const badId of invalidOrderIds) {
      routeState.query = { order_id: badId, method: 'alipay', amount: '50' }
      openerPostMessage.mockClear()
      loadStripe.mockClear()
      const wrapper = mountPopup()
      await flushPromises()

      expect(wrapper.text()).toContain('payment.stripeMissingParams')
      expect(openerPostMessage).not.toHaveBeenCalled()

      // Even if a parent posts INIT, invalid order_id must never call loadStripe
      dispatchInit()
      await flushPromises()
      expect(loadStripe).not.toHaveBeenCalled()

      wrapper.unmount()
    }
  })

  it('enforces same-origin postMessage and encodes order_id in Alipay return_url', async () => {
    routeState.query = { order_id: 'ord_42-ok', method: 'alipay', amount: '99' }
    const wrapper = mountPopup()
    await flushPromises()

    expect(openerPostMessage).toHaveBeenCalledWith(
      { type: 'STRIPE_POPUP_READY' },
      window.location.origin,
    )

    // Cross-origin message must be ignored
    dispatchInit('https://evil.example')
    await flushPromises()
    expect(loadStripe).not.toHaveBeenCalled()

    // Same-origin message initializes Alipay with encoded order_id
    dispatchInit(window.location.origin)
    await flushPromises()

    expect(loadStripe).toHaveBeenCalledWith('pk_test_123')
    expect(stripeInstance.confirmAlipayPayment).toHaveBeenCalledWith('pi_secret_123', {
      return_url: `${window.location.origin}/payment/result?order_id=ord_42-ok&status=success`,
    })

    wrapper.unmount()
  })

  it('polls via apiClient until COMPLETED/PAID, shows success, and closes window after 2s', async () => {
    const requests: string[] = []
    const adapter: AxiosAdapter = async (config) => {
      requests.push(String(config.url || ''))
      const status = requests.length >= 2 ? 'COMPLETED' : 'PENDING'
      return makeAxiosResponse(config, 200, { code: 0, message: 'ok', data: { id: 42, status } })
    }
    apiClient.defaults.adapter = adapter

    const wrapper = mountPopup()
    dispatchInit()
    await flushPromises()

    // First poll at 3s -> PENDING
    await vi.advanceTimersByTimeAsync(3_000)
    await flushPromises()
    expect(requests).toHaveLength(1)
    expect(requests[0]).toBe('/payment/orders/42')
    expect(wrapper.text()).not.toContain('payment.result.success')

    // Second poll at 6s -> COMPLETED
    await vi.advanceTimersByTimeAsync(3_000)
    await flushPromises()
    expect(requests).toHaveLength(2)
    expect(wrapper.text()).toContain('payment.result.success')
    expect(windowCloseSpy).not.toHaveBeenCalled()

    // Auto-close after 2s, and no further polls afterwards
    await vi.advanceTimersByTimeAsync(2_000)
    expect(windowCloseSpy).toHaveBeenCalledTimes(1)

    await vi.advanceTimersByTimeAsync(9_000)
    expect(requests).toHaveLength(2)

    wrapper.unmount()
  })

  it('refreshes expired 401 token transparently via apiClient interceptor and completes polling', async () => {
    localStorage.setItem('auth_token', 'expired-access-token')
    localStorage.setItem('refresh_token', 'valid-refresh-token')
    localStorage.setItem('auth_user', JSON.stringify({ id: 7 }))

    mockRefreshAuthTokens.mockResolvedValueOnce({
      access_token: 'refreshed-access-token',
      refresh_token: 'rotated-refresh-token',
      expires_in: 3600,
      token_type: 'Bearer',
    })

    const authHeadersSeen: string[] = []
    const adapter: AxiosAdapter = async (config) => {
      const auth = String(config.headers?.Authorization ?? config.headers?.authorization ?? '')
      authHeadersSeen.push(auth)
      if (authHeadersSeen.length === 1) {
        const res = makeAxiosResponse(config, 401, { code: 401, reason: 'TOKEN_EXPIRED', message: 'expired' })
        throw new axios.AxiosError('Unauthorized', 'ERR_BAD_REQUEST', config, undefined, res)
      }
      return makeAxiosResponse(config, 200, { code: 0, message: 'ok', data: { id: 42, status: 'PAID' } })
    }
    apiClient.defaults.adapter = adapter

    const wrapper = mountPopup()
    dispatchInit()
    await flushPromises()

    await vi.advanceTimersByTimeAsync(3_000)
    await flushPromises()

    expect(mockRefreshAuthTokens).toHaveBeenCalledTimes(1)
    expect(authHeadersSeen).toEqual([
      'Bearer expired-access-token',
      'Bearer refreshed-access-token',
    ])
    expect(wrapper.text()).toContain('payment.result.success')

    await vi.advanceTimersByTimeAsync(2_000)
    expect(windowCloseSpy).toHaveBeenCalledTimes(1)

    wrapper.unmount()
  })

  it('clears polling interval, aborts in-flight poll, and cancels auto-close & init timers on unmount', async () => {
    // 1. Unmount while polling is active and a request is in flight
    let capturedSignal: AbortSignal | undefined
    let resolveInFlight!: (res: ReturnType<typeof makeAxiosResponse>) => void
    let pollCalls = 0
    const adapter: AxiosAdapter = (config) => {
      pollCalls += 1
      capturedSignal = config.signal as AbortSignal | undefined
      return new Promise((resolve) => {
        resolveInFlight = (r) => resolve(r)
        // Store config for resolution below
        ;(resolveInFlight as unknown as { config?: InternalAxiosRequestConfig }).config = config
      })
    }
    apiClient.defaults.adapter = adapter

    const wrapper = mountPopup()
    dispatchInit()
    await flushPromises()

    await vi.advanceTimersByTimeAsync(3_000)
    expect(pollCalls).toBe(1)
    expect(capturedSignal?.aborted).toBe(false)

    // Unmount while poll request is still pending
    wrapper.unmount()
    expect(capturedSignal?.aborted).toBe(true)

    // Late resolution after unmount must NOT schedule window.close()
    const cfg = (resolveInFlight as unknown as { config: InternalAxiosRequestConfig }).config
    resolveInFlight(makeAxiosResponse(cfg, 200, { code: 0, message: 'ok', data: { id: 42, status: 'PAID' } }))
    await flushPromises()

    await vi.advanceTimersByTimeAsync(15_000)
    expect(pollCalls).toBe(1)
    expect(windowCloseSpy).not.toHaveBeenCalled()

    // 2. Unmount during the 2000ms auto-close timer after immediate WeChat Pay success
    stripeInstance.confirmWechatPayPayment.mockResolvedValueOnce({
      paymentIntent: { status: 'succeeded' },
    })
    const wrapper2 = mountPopup()
    dispatchInit()
    await flushPromises()
    expect(wrapper2.text()).toContain('payment.result.success')

    wrapper2.unmount()
    await vi.advanceTimersByTimeAsync(5_000)
    expect(windowCloseSpy).not.toHaveBeenCalled()

    // 3. Unmount before STRIPE_POPUP_INIT removes message listener and cancels 15s timeout
    loadStripe.mockClear()
    const wrapper3 = mountPopup()
    wrapper3.unmount()
    dispatchInit()
    await vi.advanceTimersByTimeAsync(20_000)
    expect(loadStripe).not.toHaveBeenCalled()
  })

  it('stops polling immediately on terminal 401/4xx errors (no infinite /auth/refresh storm) while retrying transient 5xx and TOKEN_REFRESH_UNAVAILABLE errors', async () => {
    // 1. Terminal 401 after apiClient refreshes once and retry still returns 401
    localStorage.setItem('auth_token', 'expired-tok')
    localStorage.setItem('refresh_token', 'revoked-refresh')
    localStorage.setItem('auth_user', JSON.stringify({ id: 7 }))

    mockRefreshAuthTokens.mockResolvedValue({
      access_token: 'still-rejected-tok',
      refresh_token: 'still-rejected-refresh',
      expires_in: 3600,
      token_type: 'Bearer',
    })

    let httpCalls = 0
    apiClient.defaults.adapter = async (config) => {
      httpCalls += 1
      const res = makeAxiosResponse(config, 401, {
        code: 401,
        reason: 'TOKEN_REVOKED',
        message: 'Session revoked',
      })
      throw new axios.AxiosError('Unauthorized', 'ERR_BAD_REQUEST', config, undefined, res)
    }

    const wrapper1 = mountPopup()
    dispatchInit()
    await flushPromises()

    // First 3s tick: initial 401 -> 1 refresh -> 1 retry -> 401 -> terminal stop
    await vi.advanceTimersByTimeAsync(3_000)
    await flushPromises()
    expect(mockRefreshAuthTokens).toHaveBeenCalledTimes(1)
    expect(httpCalls).toBe(2)
    expect(wrapper1.text()).toContain('Session revoked')

    // Subsequent 30s must trigger ZERO further polls or token refreshes
    await vi.advanceTimersByTimeAsync(30_000)
    await flushPromises()
    expect(mockRefreshAuthTokens).toHaveBeenCalledTimes(1)
    expect(httpCalls).toBe(2)
    wrapper1.unmount()

    // 2. Terminal 404 stops polling immediately
    let notFoundCalls = 0
    apiClient.defaults.adapter = async (config) => {
      notFoundCalls += 1
      const res = makeAxiosResponse(config, 404, { code: 404, message: 'Order not found' })
      throw new axios.AxiosError('Not Found', 'ERR_BAD_REQUEST', config, undefined, res)
    }

    const wrapper2 = mountPopup()
    dispatchInit()
    await flushPromises()

    await vi.advanceTimersByTimeAsync(3_000)
    await flushPromises()
    expect(notFoundCalls).toBe(1)
    expect(wrapper2.text()).toContain('Order not found')

    await vi.advanceTimersByTimeAsync(15_000)
    expect(notFoundCalls).toBe(1)
    wrapper2.unmount()

    // 3. Transient 503 and TOKEN_REFRESH_UNAVAILABLE keep polling until PAID
    mockRefreshAuthTokens.mockReset()
    mockRefreshAuthTokens.mockRejectedValueOnce(
      Object.assign(new Error('Network Error'), { code: 'ERR_NETWORK' }),
    )
    let transientAttempt = 0
    apiClient.defaults.adapter = async (config) => {
      transientAttempt += 1
      if (transientAttempt === 1) {
        const res = makeAxiosResponse(config, 503, { code: 503, message: 'Temporary overload' })
        throw new axios.AxiosError('Service Unavailable', 'ERR_BAD_RESPONSE', config, undefined, res)
      }
      if (transientAttempt === 2) {
        const res = makeAxiosResponse(config, 401, { code: 401, reason: 'TOKEN_EXPIRED', message: 'expired' })
        throw new axios.AxiosError('Unauthorized', 'ERR_BAD_REQUEST', config, undefined, res)
      }
      return makeAxiosResponse(config, 200, { code: 0, message: 'ok', data: { id: 42, status: 'PAID' } })
    }

    const wrapper3 = mountPopup()
    dispatchInit()
    await flushPromises()

    // Tick 1 (503) -> continues polling
    await vi.advanceTimersByTimeAsync(3_000)
    await flushPromises()
    expect(transientAttempt).toBe(1)
    expect(wrapper3.text()).not.toContain('Temporary overload')

    // Tick 2 (401 + refresh network error => TOKEN_REFRESH_UNAVAILABLE) -> continues polling
    await vi.advanceTimersByTimeAsync(3_000)
    await flushPromises()
    expect(transientAttempt).toBe(2)
    expect(wrapper3.text()).not.toContain('payment.result.success')

    // Tick 3 (200 PAID) -> succeeds and schedules close
    await vi.advanceTimersByTimeAsync(3_000)
    await flushPromises()
    expect(transientAttempt).toBe(3)
    expect(wrapper3.text()).toContain('payment.result.success')

    await vi.advanceTimersByTimeAsync(2_000)
    expect(windowCloseSpy).toHaveBeenCalledTimes(1)
    wrapper3.unmount()
  })
})
