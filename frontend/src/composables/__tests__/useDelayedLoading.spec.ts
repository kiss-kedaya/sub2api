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

  it('defaults to a 260ms delay and never flashes for fast loads', () => {
    const scope = effectScope()
    const loading = ref(false)
    const showSkeleton = scope.run(() => useDelayedLoading(loading))!

    expect(showSkeleton.value).toBe(false)

    loading.value = true
    expect(showSkeleton.value).toBe(false)

    vi.advanceTimersByTime(259)
    expect(showSkeleton.value).toBe(false)

    // Finishes before 260ms -> cancels timer and never flashes true.
    loading.value = false
    vi.advanceTimersByTime(600)
    expect(showSkeleton.value).toBe(false)

    scope.stop()
  })

  it('holds an already-visible skeleton for minVisibleMs (500ms default) to prevent single-frame blink', () => {
    const scope = effectScope()
    const loading = ref(true)
    const showSkeleton = scope.run(() => useDelayedLoading(loading))!

    expect(showSkeleton.value).toBe(false)
    vi.advanceTimersByTime(260)
    expect(showSkeleton.value).toBe(true)

    // Loading completes 100ms after skeleton appeared -> stays visible for remaining 400ms.
    vi.advanceTimersByTime(100)
    loading.value = false
    expect(showSkeleton.value).toBe(true)

    vi.advanceTimersByTime(399)
    expect(showSkeleton.value).toBe(true)

    vi.advanceTimersByTime(1)
    expect(showSkeleton.value).toBe(false)

    scope.stop()
  })

  it('hides immediately when minVisibleMs is 0 or already elapsed', () => {
    const scope = effectScope()
    const loading = ref(true)
    const showSkeleton = scope.run(() => useDelayedLoading(loading, { delayMs: 180, minVisibleMs: 0 }))!

    vi.advanceTimersByTime(180)
    expect(showSkeleton.value).toBe(true)

    loading.value = false
    expect(showSkeleton.value).toBe(false)

    // Also hides immediately once default minVisibleMs has already elapsed.
    const loadingLong = ref(true)
    const showLong = scope.run(() => useDelayedLoading(loadingLong, { delayMs: 100, minVisibleMs: 500 }))!
    vi.advanceTimersByTime(100)
    expect(showLong.value).toBe(true)
    vi.advanceTimersByTime(500)
    loadingLong.value = false
    expect(showLong.value).toBe(false)

    scope.stop()
  })

  it('cancels the pending minVisibleMs hide timer if loading resumes', () => {
    const scope = effectScope()
    const loading = ref(true)
    const showSkeleton = scope.run(() => useDelayedLoading(loading, { delayMs: 100, minVisibleMs: 500 }))!

    vi.advanceTimersByTime(100)
    expect(showSkeleton.value).toBe(true)

    vi.advanceTimersByTime(100)
    loading.value = false
    expect(showSkeleton.value).toBe(true)

    // Loading starts again before the 400ms hide window finishes.
    vi.advanceTimersByTime(200)
    loading.value = true
    vi.advanceTimersByTime(500)
    expect(showSkeleton.value).toBe(true)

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

    // As soon as data arrives, skeleton hides immediately even inside minVisibleMs.
    hasData.value = true
    expect(showSkeleton.value).toBe(false)

    scope.stop()
  })

  it('cleans up pending delay and hide timers on scope dispose so disposed scopes never mutate state', () => {
    const scope = effectScope()
    const loading = ref(true)
    const showSkeleton = scope.run(() => useDelayedLoading(loading, { delayMs: 180 }))!

    vi.advanceTimersByTime(100)
    expect(showSkeleton.value).toBe(false)

    scope.stop()
    vi.advanceTimersByTime(500)
    expect(showSkeleton.value).toBe(false)

    // Dispose while waiting on minVisibleMs hide timer.
    const scope2 = effectScope()
    const loading2 = ref(true)
    const showSkeleton2 = scope2.run(() => useDelayedLoading(loading2, { delayMs: 100, minVisibleMs: 500 }))!
    vi.advanceTimersByTime(100)
    expect(showSkeleton2.value).toBe(true)
    loading2.value = false
    scope2.stop()
    vi.advanceTimersByTime(600)
    expect(showSkeleton2.value).toBe(true)
  })
})
