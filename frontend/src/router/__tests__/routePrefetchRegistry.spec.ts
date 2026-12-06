import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  _resetRoutePrefetchRegistryForTests,
  normalizeRoutePrefetchPath,
  registerRouteDataPrefetcher,
  resetRouteDataPrefetchCooldowns,
  triggerRouteDataPrefetch,
} from '../routePrefetchRegistry'

describe('routePrefetchRegistry', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-12-06T00:00:00Z'))
    _resetRoutePrefetchRegistryForTests()
  })

  afterEach(() => {
    _resetRoutePrefetchRegistryForTests()
    vi.useRealTimers()
  })

  it('normalizes query strings, hashes, and trailing slashes', () => {
    expect(normalizeRoutePrefetchPath('/purchase/?tab=balance#plans')).toBe('/purchase')
    expect(normalizeRoutePrefetchPath('/admin/users///?page=1')).toBe('/admin/users')
    expect(normalizeRoutePrefetchPath('billing/')).toBe('/billing')
    expect(normalizeRoutePrefetchPath('/')).toBe('/')
    expect(normalizeRoutePrefetchPath('')).toBe('/')
  })

  it('triggers registered prefetcher and throttles repeat triggers within 5s cooldown', async () => {
    const prefetcher = vi.fn().mockResolvedValue(undefined)
    registerRouteDataPrefetcher('/purchase/', prefetcher)

    triggerRouteDataPrefetch('/purchase?tab=balance#top')
    expect(prefetcher).toHaveBeenCalledTimes(1)

    // Flush microtasks so `.finally()` clears inflightPaths while cooldown remains active.
    await vi.advanceTimersByTimeAsync(4_999)
    triggerRouteDataPrefetch('/purchase')
    expect(prefetcher).toHaveBeenCalledTimes(1)

    // After 5s cooldown -> runs again
    await vi.advanceTimersByTimeAsync(1)
    triggerRouteDataPrefetch('/purchase')
    expect(prefetcher).toHaveBeenCalledTimes(2)

    // Cooldown reset allows immediate re-trigger (e.g. after account switch)
    await vi.advanceTimersByTimeAsync(0)
    resetRouteDataPrefetchCooldowns()
    triggerRouteDataPrefetch('/purchase')
    expect(prefetcher).toHaveBeenCalledTimes(3)
  })

  it('prevents overlapping runs while a prefetcher promise is still in flight', async () => {
    let resolveRun!: () => void
    const prefetcher = vi.fn(
      () =>
        new Promise<void>((resolve) => {
          resolveRun = resolve
        })
    )
    registerRouteDataPrefetcher('/billing', prefetcher)

    triggerRouteDataPrefetch('/billing')
    vi.advanceTimersByTime(10_000)
    triggerRouteDataPrefetch('/billing')
    expect(prefetcher).toHaveBeenCalledTimes(1)

    resolveRun()
    await Promise.resolve()
    await Promise.resolve()

    triggerRouteDataPrefetch('/billing')
    expect(prefetcher).toHaveBeenCalledTimes(2)
  })

  it('swallows both rejected promises and synchronous errors without unhandled rejections', async () => {
    const syncThrow = vi.fn(() => {
      throw new Error('sync error')
    })
    const asyncReject = vi.fn().mockRejectedValue(new Error('async error'))

    registerRouteDataPrefetcher('/sync-err', syncThrow)
    registerRouteDataPrefetcher('/async-err', asyncReject)

    expect(() => triggerRouteDataPrefetch('/sync-err')).not.toThrow()
    expect(() => triggerRouteDataPrefetch('/async-err')).not.toThrow()

    await Promise.resolve()
    await Promise.resolve()

    expect(syncThrow).toHaveBeenCalledTimes(1)
    expect(asyncReject).toHaveBeenCalledTimes(1)
  })
})
