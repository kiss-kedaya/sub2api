import { getCurrentScope, onScopeDispose, ref, watch, type Ref } from 'vue'

export interface UseDelayedLoadingOptions {
  delayMs?: number
  minVisibleMs?: number
  hasData?: Ref<boolean> | (() => boolean)
}

const DEFAULT_DELAY_MS = 260
const DEFAULT_MIN_VISIBLE_MS = 500

function readBooleanSource(source?: Ref<boolean> | (() => boolean)): boolean {
  if (!source) return false
  return typeof source === 'function' ? Boolean(source()) : Boolean(source.value)
}

/**
 * Delays showing a skeleton/loading placeholder so fast loads (<260ms) never flash,
 * holds an already-shown skeleton for at least `minVisibleMs` (500ms) to avoid a
 * single-frame blink, and suppresses loading indicators completely while cached or
 * previously loaded data is already rendered (`hasData` is true).
 */
export function useDelayedLoading(
  loading: Ref<boolean> | (() => boolean),
  options?: UseDelayedLoadingOptions
): Ref<boolean> {
  const rawDelay = options?.delayMs ?? DEFAULT_DELAY_MS
  const delayMs = Number.isFinite(rawDelay) ? Math.max(0, rawDelay) : DEFAULT_DELAY_MS
  const rawMinVisible = options?.minVisibleMs ?? DEFAULT_MIN_VISIBLE_MS
  const minVisibleMs = Number.isFinite(rawMinVisible) ? Math.max(0, rawMinVisible) : DEFAULT_MIN_VISIBLE_MS
  const visible = ref(false)

  let delayTimer: ReturnType<typeof setTimeout> | null = null
  let hideTimer: ReturnType<typeof setTimeout> | null = null
  let shownAt: number | null = null

  const clearDelayTimer = (): void => {
    if (delayTimer !== null) {
      clearTimeout(delayTimer)
      delayTimer = null
    }
  }

  const clearHideTimer = (): void => {
    if (hideTimer !== null) {
      clearTimeout(hideTimer)
      hideTimer = null
    }
  }

  const clearAllTimers = (): void => {
    clearDelayTimer()
    clearHideTimer()
  }

  const showNow = (): void => {
    clearHideTimer()
    if (!visible.value) {
      visible.value = true
      shownAt = Date.now()
    }
  }

  const hideNow = (): void => {
    clearAllTimers()
    visible.value = false
    shownAt = null
  }

  watch(
    [() => readBooleanSource(loading), () => readBooleanSource(options?.hasData)],
    ([isLoading, hasData]) => {
      // Real data arrived or is already rendered: hide skeleton immediately.
      if (hasData) {
        hideNow()
        return
      }

      if (!isLoading) {
        clearDelayTimer()
        if (!visible.value) {
          return
        }
        if (minVisibleMs === 0 || shownAt === null) {
          hideNow()
          return
        }
        const remaining = minVisibleMs - (Date.now() - shownAt)
        if (remaining <= 0) {
          hideNow()
          return
        }
        if (hideTimer === null) {
          hideTimer = setTimeout(() => {
            hideTimer = null
            if (!readBooleanSource(loading) || readBooleanSource(options?.hasData)) {
              visible.value = false
              shownAt = null
            }
          }, remaining)
        }
        return
      }

      // Loading resumed while still inside the minimum visible window: cancel pending hide.
      clearHideTimer()
      if (visible.value || delayTimer !== null) {
        return
      }

      if (delayMs === 0) {
        showNow()
        return
      }

      delayTimer = setTimeout(() => {
        delayTimer = null
        if (readBooleanSource(loading) && !readBooleanSource(options?.hasData)) {
          showNow()
        }
      }, delayMs)
    },
    { immediate: true, flush: 'sync' }
  )

  if (getCurrentScope()) {
    onScopeDispose(clearAllTimers)
  }

  return visible
}
