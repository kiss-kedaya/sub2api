import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  clearViewCache,
  getViewCache,
  getViewCacheEntry,
  getViewCacheGeneration,
  invalidateViewCache,
  isViewCacheGenerationCurrent,
  prefetchViewCache,
  setViewCache,
  setViewCacheScope,
} from '../viewCache'

describe('viewCache', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-12-06T00:00:00Z'))
    setViewCacheScope('1:user:https://example.test')
    clearViewCache()
  })

  afterEach(() => {
    clearViewCache()
    setViewCacheScope('')
    vi.useRealTimers()
  })

  it('stores, retrieves, and tracks stale vs expired timestamps with default TTLs', () => {
    setViewCache('user:dashboard:init', { total: 42 })

    const fresh = getViewCacheEntry<{ total: number }>('user:dashboard:init')
    expect(fresh).toEqual({
      data: { total: 42 },
      updatedAt: Date.now(),
      isStale: false,
    })
    expect(getViewCache<{ total: number }>('user:dashboard:init')).toEqual({ total: 42 })

    // Default staleTimeMs = 15s
    vi.advanceTimersByTime(14_999)
    expect(getViewCacheEntry('user:dashboard:init')?.isStale).toBe(false)

    vi.advanceTimersByTime(1)
    expect(getViewCacheEntry('user:dashboard:init')?.isStale).toBe(true)
    expect(getViewCache('user:dashboard:init')).toEqual({ total: 42 })

    // Default maxAgeMs = 5min
    vi.advanceTimersByTime(5 * 60_000 - 15_001)
    expect(getViewCache('user:dashboard:init')).toEqual({ total: 42 })

    vi.advanceTimersByTime(1)
    expect(getViewCache('user:dashboard:init')).toBeUndefined()
    expect(getViewCacheEntry('user:dashboard:init')).toBeUndefined()
  })

  it('preserves falsy cached values (0, false, empty string, null)', () => {
    setViewCache('zero', 0)
    setViewCache('bool', false)
    setViewCache('empty', '')
    setViewCache('nil', null)

    expect(getViewCache<number>('zero')).toBe(0)
    expect(getViewCache<boolean>('bool')).toBe(false)
    expect(getViewCache<string>('empty')).toBe('')
    expect(getViewCache<null>('nil')).toBeNull()
  })

  it('enforces bounded LRU capacity of 80 entries and refreshes recency on reads', () => {
    for (let i = 0; i < 80; i += 1) {
      setViewCache(`k:${i}`, i)
    }

    // Touch k:0 so it becomes MRU and k:1 becomes the LRU victim.
    expect(getViewCache<number>('k:0')).toBe(0)

    setViewCache('k:80', 80)

    expect(getViewCache<number>('k:0')).toBe(0)
    expect(getViewCache<number>('k:1')).toBeUndefined()
    expect(getViewCache<number>('k:80')).toBe(80)
  })

  it('invalidates by exact key or prefix without affecting unrelated entries', () => {
    setViewCache('user:purchase:init', { plans: [1] })
    setViewCache('user:purchase:channels', ['alipay'])
    setViewCache('user:keys:init', ['k1'])

    invalidateViewCache('user:purchase')

    expect(getViewCache('user:purchase:init')).toBeUndefined()
    expect(getViewCache('user:purchase:channels')).toBeUndefined()
    expect(getViewCache('user:keys:init')).toEqual(['k1'])
  })

  it('clears all entries when scope changes and stays warm when scope is unchanged', () => {
    setViewCache('user:profile:init', { email: 'alice@example.test' })

    // Re-applying identical scope is a no-op.
    setViewCacheScope('1:user:https://example.test')
    expect(getViewCache('user:profile:init')).toEqual({ email: 'alice@example.test' })

    // Changing user id, role, or origin wipes all cached entries.
    setViewCacheScope('2:user:https://example.test')
    expect(getViewCache('user:profile:init')).toBeUndefined()

    setViewCache('user:profile:init', { email: 'bob@example.test' })
    setViewCacheScope('2:admin:https://example.test')
    expect(getViewCache('user:profile:init')).toBeUndefined()

    setViewCache('user:profile:init', { email: 'bob-admin@example.test' })
    setViewCacheScope('2:admin:https://subsite.example.test')
    expect(getViewCache('user:profile:init')).toBeUndefined()
  })

  it('deduplicates concurrent prefetchViewCache calls and skips refetch while fresh', async () => {
    let resolveFetch!: (value: { ok: number }) => void
    const fetcher = vi.fn(
      () =>
        new Promise<{ ok: number }>((resolve) => {
          resolveFetch = resolve
        })
    )

    const p1 = prefetchViewCache('user:billing:init', fetcher, { staleTimeMs: 10_000 })
    const p2 = prefetchViewCache('user:billing:init', fetcher, { staleTimeMs: 10_000 })

    expect(fetcher).toHaveBeenCalledTimes(1)

    resolveFetch({ ok: 1 })
    const [r1, r2] = await Promise.all([p1, p2])
    expect(r1).toEqual({ ok: 1 })
    expect(r2).toEqual({ ok: 1 })
    expect(getViewCache('user:billing:init')).toEqual({ ok: 1 })

    // Fresh cache hit does not trigger another fetch.
    const r3 = await prefetchViewCache('user:billing:init', fetcher, { staleTimeMs: 10_000 })
    expect(r3).toEqual({ ok: 1 })
    expect(fetcher).toHaveBeenCalledTimes(1)

    // Once stale, prefetch triggers a refresh.
    vi.advanceTimersByTime(10_000)
    fetcher.mockResolvedValueOnce({ ok: 2 })
    const r4 = await prefetchViewCache('user:billing:init', fetcher, { staleTimeMs: 10_000 })
    expect(r4).toEqual({ ok: 2 })
    expect(fetcher).toHaveBeenCalledTimes(2)
    expect(getViewCache('user:billing:init')).toEqual({ ok: 2 })
  })

  it('silently catches both async rejections and synchronous throws and clears inflight state', async () => {
    const failingAsync = vi.fn().mockRejectedValueOnce(new Error('network down'))
    const res1 = await prefetchViewCache('user:keys:init', failingAsync)
    expect(res1).toBeUndefined()
    expect(getViewCache('user:keys:init')).toBeUndefined()

    const failingSync = vi.fn(() => {
      throw new Error('sync boom')
    })
    const res2 = await prefetchViewCache('user:keys:init', failingSync)
    expect(res2).toBeUndefined()

    // Subsequent retry succeeds (inflight map was cleanly cleared).
    const retry = vi.fn().mockResolvedValueOnce(['key-1'])
    const res3 = await prefetchViewCache('user:keys:init', retry)
    expect(res3).toEqual(['key-1'])
    expect(getViewCache('user:keys:init')).toEqual(['key-1'])
  })

  it('blocks stale in-flight prefetch writes after scope change, clearViewCache, or invalidateViewCache', async () => {
    // 1. Scope change during in-flight fetch
    let resolveUserA!: (value: string) => void
    const fetchA = prefetchViewCache(
      'user:purchase:init',
      () => new Promise<string>((resolve) => { resolveUserA = resolve })
    )
    setViewCacheScope('2:user:https://example.test')
    resolveUserA('user-a-secret')
    expect(await fetchA).toBeUndefined()
    expect(getViewCache('user:purchase:init')).toBeUndefined()

    // 2. invalidateViewCache during in-flight fetch (unrelated key stays unaffected)
    let resolveStalePurchase!: (value: string) => void
    let resolveUnrelatedKeys!: (value: string) => void
    const purchasePromise = prefetchViewCache(
      'user:purchase:init',
      () => new Promise<string>((resolve) => { resolveStalePurchase = resolve })
    )
    const keysPromise = prefetchViewCache(
      'user:keys:init',
      () => new Promise<string>((resolve) => { resolveUnrelatedKeys = resolve })
    )

    invalidateViewCache('user:purchase')

    // A fresh prefetch started after invalidation must not coalesce onto the invalidated one.
    const freshPromise = prefetchViewCache('user:purchase:init', async () => 'fresh-purchase')
    expect(await freshPromise).toBe('fresh-purchase')

    resolveStalePurchase('stale-purchase')
    resolveUnrelatedKeys('valid-keys')
    expect(await purchasePromise).toBeUndefined()
    expect(await keysPromise).toBe('valid-keys')

    expect(getViewCache('user:purchase:init')).toBe('fresh-purchase')
    expect(getViewCache('user:keys:init')).toBe('valid-keys')

    // 3. clearViewCache during in-flight fetch
    let resolveBeforeClear!: (value: string) => void
    const clearedPromise = prefetchViewCache(
      'user:usage:init',
      () => new Promise<string>((resolve) => { resolveBeforeClear = resolve })
    )
    clearViewCache()
    resolveBeforeClear('stale-usage')
    expect(await clearedPromise).toBeUndefined()
    expect(getViewCache('user:usage:init')).toBeUndefined()
  })

  it('preserves cached data and refresh deduplication when an old request finishes after A -> B -> A', async () => {
    const key = 'user:dashboard:init'
    setViewCacheScope('A')
    let resolveOld!: (value: string) => void
    const old = prefetchViewCache(key, () => new Promise<string>((resolve) => { resolveOld = resolve }))

    setViewCacheScope('B')
    setViewCache(key, 'snapshot-b')
    setViewCacheScope('A')
    expect(getViewCache(key)).toBeUndefined()

    // Keep a new snapshot readable while the same key is being refreshed.
    setViewCache(key, 'snapshot-a', { staleTimeMs: 0 })
    let resolveRefresh!: (value: string) => void
    const fetcher = vi.fn(() => new Promise<string>((resolve) => { resolveRefresh = resolve }))
    const refresh = prefetchViewCache(key, fetcher)

    resolveOld('old-a')
    expect(await old).toBeUndefined()
    expect(getViewCache(key)).toBe('snapshot-a')

    const joined = prefetchViewCache(key, fetcher)
    expect(fetcher).toHaveBeenCalledTimes(1)
    resolveRefresh('fresh-a')
    expect(await Promise.all([refresh, joined])).toEqual(['fresh-a', 'fresh-a'])
    expect(getViewCache(key)).toBe('fresh-a')
  })

  it('prevents an older in-flight prefetch from overwriting a newer setViewCache write', async () => {
    let resolveOld!: (value: string) => void
    const pending = prefetchViewCache(
      'user:deposit:init',
      () => new Promise<string>((resolve) => { resolveOld = resolve })
    )

    setViewCache('user:deposit:init', 'newer-live-data')
    resolveOld('older-prefetch-data')
    expect(await pending).toBeUndefined()
    expect(getViewCache('user:deposit:init')).toBe('newer-live-data')
  })

  it('ignores late direct setViewCache writes whose generation predates clearViewCache or scope switch', async () => {
    setViewCacheScope('userA:user:https://example.test')
    const genA = getViewCacheGeneration()
    expect(isViewCacheGenerationCurrent(genA)).toBe(true)

    // Same-scope no-op keeps generation unchanged.
    setViewCacheScope('userA:user:https://example.test')
    expect(getViewCacheGeneration()).toBe(genA)
    expect(isViewCacheGenerationCurrent(genA)).toBe(true)

    // Switch to user B -> generation advances and user A's late direct write is ignored.
    setViewCacheScope('userB:user:https://example.test')
    const genB = getViewCacheGeneration()
    expect(genB).toBeGreaterThan(genA)
    expect(isViewCacheGenerationCurrent(genA)).toBe(false)
    expect(isViewCacheGenerationCurrent(genB)).toBe(true)

    // Even if user B has an in-flight prefetch on the same key, user A's stale direct write
    // must neither pollute user B's cache nor cancel user B's fresh in-flight prefetch.
    let resolveUserB!: (value: string) => void
    const userBPrefetch = prefetchViewCache(
      'user:deposit:info',
      () => new Promise<string>((resolve) => { resolveUserB = resolve })
    )

    setViewCache('user:deposit:info', 'userA-secret', { generation: genA })
    expect(getViewCache('user:deposit:info')).toBeUndefined()

    resolveUserB('userB-fresh')
    expect(await userBPrefetch).toBe('userB-fresh')
    expect(getViewCache('user:deposit:info')).toBe('userB-fresh')

    // After clearViewCache(), genB is also stale and ignored.
    clearViewCache()
    expect(isViewCacheGenerationCurrent(genB)).toBe(false)
    setViewCache('user:deposit:info', 'stale-after-clear', { generation: genB })
    expect(getViewCache('user:deposit:info')).toBeUndefined()

    // Current generation write succeeds normally.
    const genC = getViewCacheGeneration()
    setViewCache('user:deposit:info', 'fresh-after-clear', { generation: genC })
    expect(getViewCache('user:deposit:info')).toBe('fresh-after-clear')
  })
})
