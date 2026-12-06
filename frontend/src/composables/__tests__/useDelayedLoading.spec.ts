import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { effectScope, ref } from 'vue'
import { useDelayedLoading } from '../useDelayedLoading'

describe('useDelayedLoading', () => {
  beforeEach(() => {
    vi.useFakeTimers()
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('defaults to a 180ms delay and never flashes for fast loads', () => {
    const scope = effectScope()
    const loading = ref(false)
    const showSkeleton = scope.run(() => useDelayedLoading(loading))!

    expect(showSkeleton.value).toBe(false)

    loading.value = true
    expect(showSkeleton.value).toBe(false)

    vi.advanceTimersByTime(179)
    expect(showSkeleton.value).toBe(false)

    // Finishes before 180ms -> cancels timer and never flashes true.
    loading.value = false
    vi.advanceTimersByTime(500)
    expect(showSkeleton.value).toBe(false)

    scope.stop()
  })

  it('turns true after delayMs when still loading without data, and clears immediately on finish', () => {
    const scope = effectScope()
    const loading = ref(true)
    const showSkeleton = scope.run(() => useDelayedLoading(loading, { delayMs: 180 }))!

    expect(showSkeleton.value).toBe(false)
    vi.advanceTimersByTime(179)
    expect(showSkeleton.value).toBe(false)

    vi.advanceTimersByTime(1)
    expect(showSkeleton.value).toBe(true)

    loading.value = false
    expect(showSkeleton.value).toBe(false)

    scope.stop()
  })

  it('always stays false while hasData is true, suppressing background refresh skeletons', () => {
    const scope = effectScope()
    const loading = ref(true)
    const hasData = ref(true)
    const showSkeleton = scope.run(() =>
      useDelayedLoading(() => loading.value, { delayMs: 120, hasData: () => hasData.value })
    )!

    expect(showSkeleton.value).toBe(false)
    vi.advanceTimersByTime(1_000)
    expect(showSkeleton.value).toBe(false)

    // If data is cleared while still loading, the delay starts cleanly.
    hasData.value = false
    expect(showSkeleton.value).toBe(false)
    vi.advanceTimersByTime(119)
    expect(showSkeleton.value).toBe(false)
    vi.advanceTimersByTime(1)
    expect(showSkeleton.value).toBe(true)

    // As soon as data arrives, skeleton hides immediately even if loading flag has not cleared yet.
    hasData.value = true
    expect(showSkeleton.value).toBe(false)

    scope.stop()
  })

  it('cleans up pending timers on scope dispose so disposed scopes never mutate state', () => {
    const scope = effectScope()
    const loading = ref(true)
    const showSkeleton = scope.run(() => useDelayedLoading(loading, { delayMs: 180 }))!

    vi.advanceTimersByTime(100)
    expect(showSkeleton.value).toBe(false)

    scope.stop()
    vi.advanceTimersByTime(500)
    expect(showSkeleton.value).toBe(false)
  })
})
