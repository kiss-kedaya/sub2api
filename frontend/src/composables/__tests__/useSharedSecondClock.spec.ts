import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { effectScope, nextTick, ref } from 'vue'
import {
  getSharedSecondClockSubscriberCount,
  syncSharedSecondClockNow,
  useSharedSecondClock,
} from '../useSharedSecondClock'

function setDocumentHidden(hidden: boolean) {
  Object.defineProperty(document, 'hidden', { value: hidden, configurable: true })
  Object.defineProperty(document, 'visibilityState', {
    value: hidden ? 'hidden' : 'visible',
    configurable: true,
  })
}

describe('useSharedSecondClock', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-12-14T10:00:00.000Z'))
    setDocumentHidden(false)
  })

  afterEach(() => {
    setDocumentHidden(false)
    expect(getSharedSecondClockSubscriberCount()).toBe(0)
    expect(vi.getTimerCount()).toBe(0)
    vi.useRealTimers()
  })

  it('ref-counts multiple subscribers onto a single 1s interval and cleans up at 0', () => {
    const addListenerSpy = vi.spyOn(document, 'addEventListener')
    const removeListenerSpy = vi.spyOn(document, 'removeEventListener')
    try {
      const s1 = useSharedSecondClock()
      const s2 = useSharedSecondClock()
      const s3 = useSharedSecondClock()

      expect(getSharedSecondClockSubscriberCount()).toBe(3)
      expect(vi.getTimerCount()).toBe(1)
      expect(
        addListenerSpy.mock.calls.filter(([event]) => event === 'visibilitychange'),
      ).toHaveLength(1)

      const start = s1.now.value
      expect(s2.now.value).toBe(start)
      expect(s3.now.value).toBe(start)

      vi.advanceTimersByTime(3000)
      expect(s1.now.value).toBe(start + 3000)
      expect(s2.now.value).toBe(start + 3000)
      expect(s3.now.value).toBe(start + 3000)

      // Partial unsubscribe keeps the single shared timer running
      s1.stop()
      s2.stop()
      expect(getSharedSecondClockSubscriberCount()).toBe(1)
      expect(vi.getTimerCount()).toBe(1)

      vi.advanceTimersByTime(1000)
      expect(s3.now.value).toBe(start + 4000)

      // Last subscriber stops: timer and visibilitychange listener are cleaned up
      s3.stop()
      // Idempotent double-stop must not underflow
      s3.stop()
      expect(getSharedSecondClockSubscriberCount()).toBe(0)
      expect(vi.getTimerCount()).toBe(0)
      expect(
        removeListenerSpy.mock.calls.filter(([event]) => event === 'visibilitychange'),
      ).toHaveLength(1)
    } finally {
      addListenerSpy.mockRestore()
      removeListenerSpy.mockRestore()
    }
  })

  it('pauses on document.hidden and snaps immediately on visibilitychange back to visible', () => {
    const sub = useSharedSecondClock()
    try {
      const t0 = sub.now.value
      expect(vi.getTimerCount()).toBe(1)

      vi.advanceTimersByTime(2000)
      expect(sub.now.value).toBe(t0 + 2000)

      // Hide tab -> interval cleared immediately, now stays frozen while hidden
      setDocumentHidden(true)
      document.dispatchEvent(new Event('visibilitychange'))
      expect(vi.getTimerCount()).toBe(0)

      vi.advanceTimersByTime(15_000)
      expect(sub.now.value).toBe(t0 + 2000)

      // Tab returns -> snaps immediately to Date.now() and restarts single 1s interval
      setDocumentHidden(false)
      document.dispatchEvent(new Event('visibilitychange'))
      expect(sub.now.value).toBe(t0 + 17_000)
      expect(vi.getTimerCount()).toBe(1)

      vi.advanceTimersByTime(1000)
      expect(sub.now.value).toBe(t0 + 18_000)
    } finally {
      sub.stop()
    }
  })

  it('defers starting the interval when subscribed while document is already hidden', () => {
    setDocumentHidden(true)
    const sub = useSharedSecondClock()
    try {
      expect(getSharedSecondClockSubscriberCount()).toBe(1)
      expect(vi.getTimerCount()).toBe(0)

      const t0 = sub.now.value
      vi.advanceTimersByTime(10_000)
      expect(sub.now.value).toBe(t0)

      setDocumentHidden(false)
      document.dispatchEvent(new Event('visibilitychange'))
      expect(sub.now.value).toBe(t0 + 10_000)
      expect(vi.getTimerCount()).toBe(1)
    } finally {
      sub.stop()
    }
  })

  it('tracks reactive enabled state and automatically cleans up on effectScope disposal', async () => {
    const enabled = ref(false)
    const scope = effectScope()
    let clock!: ReturnType<typeof useSharedSecondClock>

    scope.run(() => {
      clock = useSharedSecondClock(enabled)
    })

    expect(getSharedSecondClockSubscriberCount()).toBe(0)
    expect(vi.getTimerCount()).toBe(0)

    enabled.value = true
    await nextTick()
    expect(getSharedSecondClockSubscriberCount()).toBe(1)
    expect(vi.getTimerCount()).toBe(1)

    const beforeTick = clock.now.value
    vi.advanceTimersByTime(2000)
    expect(clock.now.value).toBe(beforeTick + 2000)

    enabled.value = false
    await nextTick()
    expect(getSharedSecondClockSubscriberCount()).toBe(0)
    expect(vi.getTimerCount()).toBe(0)

    enabled.value = true
    await nextTick()
    expect(getSharedSecondClockSubscriberCount()).toBe(1)
    expect(vi.getTimerCount()).toBe(1)

    // Disposing the Vue scope unsubscribes automatically
    scope.stop()
    expect(getSharedSecondClockSubscriberCount()).toBe(0)
    expect(vi.getTimerCount()).toBe(0)

    // Manual snap refreshes shared timestamp even with 0 subscribers
    vi.advanceTimersByTime(5000)
    expect(syncSharedSecondClockNow()).toBe(beforeTick + 7000)
  })
})
