import {
  getCurrentScope,
  onScopeDispose,
  readonly,
  ref,
  toValue,
  watch,
  type MaybeRefOrGetter,
  type Ref,
} from 'vue'

const sharedNowMs = ref(Date.now())
let subscriberCount = 0
let intervalId: ReturnType<typeof setInterval> | null = null
let visibilityListenerBound = false

function isDocumentHidden(): boolean {
  return typeof document !== 'undefined' && (document.hidden || document.visibilityState === 'hidden')
}

function clearClockTimer() {
  if (intervalId !== null) {
    clearInterval(intervalId)
    intervalId = null
  }
}

function startClockTimer() {
  if (intervalId !== null || subscriberCount <= 0 || isDocumentHidden()) return
  intervalId = setInterval(() => {
    if (isDocumentHidden()) {
      clearClockTimer()
      return
    }
    sharedNowMs.value = Date.now()
  }, 1000)
}

function handleVisibilityChange() {
  if (subscriberCount <= 0) return
  if (isDocumentHidden()) {
    clearClockTimer()
    return
  }
  sharedNowMs.value = Date.now()
  startClockTimer()
}

function bindVisibilityListener() {
  if (visibilityListenerBound || typeof document === 'undefined') return
  document.addEventListener('visibilitychange', handleVisibilityChange)
  visibilityListenerBound = true
}

function unbindVisibilityListener() {
  if (!visibilityListenerBound || typeof document === 'undefined') return
  document.removeEventListener('visibilitychange', handleVisibilityChange)
  visibilityListenerBound = false
}

function subscribe() {
  subscriberCount += 1
  sharedNowMs.value = Date.now()
  if (subscriberCount === 1) {
    bindVisibilityListener()
  }
  startClockTimer()
}

function unsubscribe() {
  if (subscriberCount <= 0) return
  subscriberCount -= 1
  if (subscriberCount === 0) {
    clearClockTimer()
    unbindVisibilityListener()
  }
}

/**
 * Snap the shared clock to `Date.now()` immediately (useful before evaluating a
 * newly arrived deadline while no subscriber currently keeps the timer ticking).
 */
export function syncSharedSecondClockNow(): number {
  const current = Date.now()
  sharedNowMs.value = current
  return current
}

/** Current active subscriber count (exported for diagnostics & unit tests). */
export function getSharedSecondClockSubscriberCount(): number {
  return subscriberCount
}

/**
 * Ref-counted visibility-aware 1-second clock shared across all mounted subscribers.
 *
 * - Runs at most one `setInterval(..., 1000)` regardless of subscriber count.
 * - Pauses automatically when `document.hidden` / `visibilityState === 'hidden'`.
 * - Snaps `now` immediately to `Date.now()` and resumes ticking on `visibilitychange` back to visible.
 * - Tears down both the interval and the `visibilitychange` listener once subscriber count hits 0.
 */
export function useSharedSecondClock(enabled: MaybeRefOrGetter<boolean> = true): {
  now: Readonly<Ref<number>>
  stop: () => void
} {
  if (subscriberCount === 0) {
    sharedNowMs.value = Date.now()
  }

  let subscribed = false
  let stopWatch: (() => void) | null = null

  const activate = () => {
    if (subscribed) return
    subscribed = true
    subscribe()
  }

  const deactivate = () => {
    if (!subscribed) return
    subscribed = false
    unsubscribe()
  }

  if (typeof enabled === 'boolean') {
    if (enabled) activate()
  } else {
    stopWatch = watch(
      () => Boolean(toValue(enabled)),
      (active) => {
        if (active) activate()
        else deactivate()
      },
      { immediate: true },
    )
  }

  const stop = () => {
    stopWatch?.()
    stopWatch = null
    deactivate()
  }

  if (getCurrentScope()) {
    onScopeDispose(stop)
  }

  return {
    now: readonly(sharedNowMs) as Readonly<Ref<number>>,
    stop,
  }
}
