import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { usePaymentStore } from '../payment'
import type { PaymentConfig } from '@/types/payment'

const getConfig = vi.hoisted(() => vi.fn())
vi.mock('@/api/payment', () => ({ paymentAPI: { getConfig } }))

const config = { stripe_publishable_key: 'pk_test_example', payment_enabled: true } as PaymentConfig
function deferred() {
  let resolve!: (value: { data: PaymentConfig }) => void
  let reject!: (error: Error) => void
  const promise = new Promise<{ data: PaymentConfig }>((yes, no) => { resolve = yes; reject = no })
  return { promise, resolve, reject }
}

beforeEach(() => {
  setActivePinia(createPinia())
  getConfig.mockReset()
  vi.spyOn(console, 'error').mockImplementation(() => {})
})
afterEach(() => vi.restoreAllMocks())

describe('payment configuration requests', () => {
  it('waits for the same response for concurrent initial callers', async () => {
    const pending = deferred()
    getConfig.mockReturnValue(pending.promise)
    const store = usePaymentStore()
    const first = store.fetchConfig()
    let finished = false
    const second = store.fetchConfig().then(value => { finished = true; return value })
    await Promise.resolve()
    await Promise.resolve()
    expect(finished).toBe(false)
    expect(store.configLoading).toBe(true)
    expect(getConfig).toHaveBeenCalledTimes(1)
    pending.resolve({ data: config })
    expect(await Promise.all([first, second])).toEqual([config, config])
    expect(store.configLoading).toBe(false)
  })

  it('shares a forced refresh instead of returning stale cached configuration', async () => {
    getConfig.mockResolvedValueOnce({ data: config })
    const store = usePaymentStore()
    await store.fetchConfig()
    const pending = deferred()
    getConfig.mockReturnValueOnce(pending.promise)
    const first = store.fetchConfig(true)
    const second = store.fetchConfig(true)
    const updated = { ...config, stripe_publishable_key: 'pk_test_updated' }
    pending.resolve({ data: updated })
    expect(await Promise.all([first, second])).toEqual([updated, updated])
    expect(getConfig).toHaveBeenCalledTimes(2)
  })

  it('releases the shared request after failure so a later call can retry', async () => {
    const pending = deferred()
    getConfig.mockReturnValueOnce(pending.promise)
    const store = usePaymentStore()
    const first = store.fetchConfig()
    const second = store.fetchConfig()
    pending.reject(new Error('offline'))
    expect(await Promise.all([first, second])).toEqual([null, null])
    expect(store.configLoading).toBe(false)
    expect(store.configLoaded).toBe(false)
    getConfig.mockResolvedValueOnce({ data: config })
    expect(await store.fetchConfig()).toEqual(config)
    expect(getConfig).toHaveBeenCalledTimes(2)
  })

  it('returns cached configuration without another request', async () => {
    getConfig.mockResolvedValue({ data: config })
    const store = usePaymentStore()
    await store.fetchConfig()
    expect(await store.fetchConfig()).toEqual(config)
    expect(getConfig).toHaveBeenCalledTimes(1)
  })

  it('clear() resets cached config and drops stale in-flight loadConfig responses', async () => {
    const stale = deferred()
    getConfig.mockReturnValueOnce(stale.promise)
    const store = usePaymentStore()

    const staleRequest = store.fetchConfig()
    expect(store.configLoading).toBe(true)

    store.clear()
    expect(store.config).toBeNull()
    expect(store.configLoaded).toBe(false)
    expect(store.configLoading).toBe(false)

    // Start a fresh request for the new tenant before the stale one finishes
    const fresh = deferred()
    getConfig.mockReturnValueOnce(fresh.promise)
    const freshRequest = store.fetchConfig()
    expect(store.configLoading).toBe(true)

    stale.resolve({ data: config })
    expect(await staleRequest).toBeNull()
    expect(store.config).toBeNull()
    expect(store.configLoaded).toBe(false)
    expect(store.configLoading).toBe(true)

    const updated = { ...config, stripe_publishable_key: 'pk_test_tenant_b' } as PaymentConfig
    fresh.resolve({ data: updated })
    expect(await freshRequest).toEqual(updated)
    expect(store.config).toEqual(updated)
    expect(store.configLoaded).toBe(true)
    expect(store.configLoading).toBe(false)
  })
})
