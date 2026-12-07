import {
  defineAsyncComponent,
  defineComponent,
  getCurrentInstance,
  h,
  onUnmounted,
  ref,
  shallowRef,
  watch,
  type AsyncComponentLoader,
  type Component,
} from 'vue'
import AsyncDialogShell from '@/components/common/AsyncDialogShell.vue'

export type AsyncDialogWidth = 'narrow' | 'normal' | 'wide' | 'extra-wide' | 'full'

export interface DefineAsyncModalOptions {
  /** Component name exposed for DevTools / shell diagnostics. */
  name?: string
  /** Optional i18n key rendered as the loading shell title. */
  titleKey?: string
  /** Optional plain title rendered as the loading shell title. */
  title?: string
  /** Optional i18n key rendered as a subtle loading caption inside the shell. */
  loadingTextKey?: string
  /** Width forwarded to BaseDialog inside the loading shell (default: 'wide'). */
  width?: AsyncDialogWidth
  /** Optional data-testid on the loading shell body. */
  shellTestId?: string
  /** Delay in ms before displaying the loading shell (default: 0 for frame-0 paint). */
  delay?: number
}

export interface AsyncModalPrefetchHandlers {
  pointerenter: () => void
  focus: () => void
  pointerdown: (event?: PointerEvent) => void
}

export interface AsyncModalHandle<T extends Component = Component> {
  component: T
  preload: () => Promise<unknown>
  prefetchHandlers: AsyncModalPrefetchHandlers
}

export interface IdleModalPrewarmOptions {
  /** Initial delay before scheduling the first idle slice (ms). */
  delayMs?: number
  /** Gap between sequential chunk prewarms (ms). */
  stepGapMs?: number
  /** requestIdleCallback deadline timeout (ms). */
  timeoutMs?: number
}

export interface IdleModalPrewarmController {
  start: () => void
  cancel: () => void
}

type IdleCallbackWindow = Window & {
  requestIdleCallback?: (callback: () => void, options?: { timeout: number }) => number
  cancelIdleCallback?: (handle: number) => void
}

function shouldSkipForDataSaver(): boolean {
  if (typeof navigator === 'undefined') return false
  const connection = (navigator as Navigator & { connection?: { saveData?: boolean } }).connection
  return connection?.saveData === true
}

/**
 * Defines a lazy-loaded modal with:
 * - Single-flight memoized dynamic import (retries cleanly if a fetch fails)
 * - Frame-0 skeleton shell via AsyncDialogShell (delay: 0)
 * - Trigger-intent prefetch listeners (`v-on="modal.prefetchHandlers"`)
 */
export function defineAsyncModal<T extends Component = Component>(
  loader: AsyncComponentLoader<T>,
  options: DefineAsyncModalOptions = {},
): AsyncModalHandle<T> {
  let inflight: ReturnType<AsyncComponentLoader<T>> | null = null
  let resolved = false

  const memoizedLoader: AsyncComponentLoader<T> = () => {
    if (inflight) return inflight
    const pending = Promise.resolve(loader())
      .then((mod) => {
        resolved = true
        return mod
      })
      .catch((error) => {
        if (!resolved) inflight = null
        throw error
      })
    inflight = pending
    return pending
  }

  const preload = (): Promise<unknown> => {
    if (typeof window === 'undefined') return Promise.resolve()
    return memoizedLoader().catch(() => undefined)
  }

  const prefetchHandlers: AsyncModalPrefetchHandlers = {
    pointerenter: () => {
      void preload()
    },
    focus: () => {
      void preload()
    },
    pointerdown: (event?: PointerEvent) => {
      if (event && event.pointerType === 'mouse' && event.button !== 0) return
      void preload()
    },
  }

  const emitCloseFromAttrs = (attrs: Record<string, unknown>) => {
    const onClose = attrs.onClose as (() => void) | undefined
    onClose?.()
    const onUpdateShow = attrs['onUpdate:show'] as ((value: boolean) => void) | undefined
    onUpdateShow?.(false)
    const onUpdateOpen = attrs['onUpdate:open'] as ((value: boolean) => void) | undefined
    onUpdateOpen?.(false)
    const onUpdateModelValue = attrs['onUpdate:modelValue'] as ((value: boolean) => void) | undefined
    onUpdateModelValue?.(false)
  }

  const loadingComponent = defineComponent({
    name: options.name ? `${options.name}Shell` : 'AsyncDialogShellWrapper',
    inheritAttrs: false,
    setup(_props, { attrs }) {
      return () =>
        h(AsyncDialogShell, {
          show: Boolean(attrs.show ?? attrs.open ?? attrs.modelValue),
          title: options.title,
          titleKey: options.titleKey,
          loadingTextKey: options.loadingTextKey,
          width: options.width ?? 'wide',
          testId: options.shellTestId,
          onClose: () => emitCloseFromAttrs(attrs),
        })
    },
  })

  const component = defineComponent({
    name: options.name ?? 'AsyncModalHost',
    inheritAttrs: false,
    setup(_props, { attrs, slots }) {
      const attempt = ref(0)
      const loadFailed = ref(false)

      const buildInnerAsync = () =>
        defineAsyncComponent<T>({
          loader: () =>
            Promise.resolve(memoizedLoader())
              .then((mod) => {
                loadFailed.value = false
                return mod
              })
              .catch((error) => {
                loadFailed.value = true
                throw error
              }),
          loadingComponent,
          errorComponent: defineComponent({
            name: options.name ? `${options.name}ErrorShell` : 'AsyncDialogErrorShellWrapper',
            inheritAttrs: false,
            setup(_errProps, { attrs: errAttrs }) {
              return () =>
                h(AsyncDialogShell, {
                  show: Boolean(errAttrs.show ?? errAttrs.open ?? errAttrs.modelValue),
                  title: options.title,
                  titleKey: options.titleKey,
                  width: options.width ?? 'wide',
                  testId: options.shellTestId,
                  error: true,
                  onClose: () => emitCloseFromAttrs(errAttrs),
                  onRetry: retryLoad,
                })
            },
          }),
          delay: options.delay ?? 0,
        })

      const innerComponent = shallowRef<Component>(buildInnerAsync())

      function retryLoad() {
        if (!resolved) {
          inflight = null
        }
        loadFailed.value = false
        attempt.value += 1
        innerComponent.value = buildInnerAsync()
      }

      watch(
        () => Boolean(attrs.show ?? attrs.open ?? attrs.modelValue),
        (open, prevOpen) => {
          if (open && !prevOpen && loadFailed.value) {
            retryLoad()
          }
        },
      )

      return () => h(innerComponent.value, { ...attrs, key: attempt.value }, slots)
    },
  }) as unknown as T

  return {
    component,
    preload,
    prefetchHandlers,
  }
}

type PrewarmTarget = (() => unknown) | { preload: () => unknown }

/**
 * Gently prewarms lazy modal chunks during browser idle slices, respecting
 * `navigator.connection.saveData` and cancelling pending timers/idle callbacks on unmount.
 */
export function useIdleModalPrewarm(
  targets: readonly PrewarmTarget[],
  options: IdleModalPrewarmOptions = {},
): IdleModalPrewarmController {
  const delayMs = options.delayMs ?? 800
  const stepGapMs = options.stepGapMs ?? 150
  const timeoutMs = options.timeoutMs ?? 3000

  let runId = 0
  let started = false
  let initialTimer: ReturnType<typeof setTimeout> | null = null
  let gapTimer: ReturnType<typeof setTimeout> | null = null
  let idleHandle: number | null = null

  const clearHandles = () => {
    if (initialTimer !== null) {
      clearTimeout(initialTimer)
      initialTimer = null
    }
    if (gapTimer !== null) {
      clearTimeout(gapTimer)
      gapTimer = null
    }
    if (idleHandle !== null && typeof window !== 'undefined') {
      const idleWin = window as IdleCallbackWindow
      idleWin.cancelIdleCallback?.(idleHandle)
      idleHandle = null
    }
  }

  const cancel = () => {
    runId += 1
    started = false
    clearHandles()
  }

  const runTarget = (target: PrewarmTarget) => {
    try {
      const fn = typeof target === 'function' ? target : target.preload
      void Promise.resolve(fn()).catch(() => undefined)
    } catch {
      // Speculative warmups stay silent; click path handles real load errors.
    }
  }

  const scheduleNext = (queue: PrewarmTarget[], currentRunId: number) => {
    if (currentRunId !== runId || queue.length === 0 || typeof window === 'undefined') return
    if (shouldSkipForDataSaver()) {
      cancel()
      return
    }

    const executeStep = () => {
      idleHandle = null
      if (currentRunId !== runId || shouldSkipForDataSaver()) return
      const next = queue.shift()
      if (!next) return
      runTarget(next)
      if (queue.length > 0) {
        gapTimer = setTimeout(() => {
          gapTimer = null
          scheduleNext(queue, currentRunId)
        }, stepGapMs)
      }
    }

    const idleWin = window as IdleCallbackWindow
    if (typeof idleWin.requestIdleCallback === 'function') {
      idleHandle = idleWin.requestIdleCallback(executeStep, { timeout: timeoutMs })
    } else {
      gapTimer = setTimeout(() => {
        gapTimer = null
        executeStep()
      }, stepGapMs)
    }
  }

  const start = () => {
    if (started || targets.length === 0 || typeof window === 'undefined') return
    if (shouldSkipForDataSaver()) return
    started = true
    const currentRunId = ++runId
    const queue = [...targets]
    initialTimer = setTimeout(() => {
      initialTimer = null
      scheduleNext(queue, currentRunId)
    }, delayMs)
  }

  if (getCurrentInstance()) {
    onUnmounted(cancel)
  }

  return { start, cancel }
}
