import { defineComponent, h, nextTick, ref } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineAsyncModal, useIdleModalPrewarm } from '../useAsyncModal'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string) => key }),
}))

const BaseDialogStub = defineComponent({
  name: 'BaseDialog',
  props: {
    show: Boolean,
    title: { type: String, default: '' },
    width: { type: String, default: 'wide' },
  },
  emits: ['close'],
  template: `
    <div v-if="show" data-testid="base-dialog-stub" :data-title="title" :data-width="width">
      <button data-testid="shell-close" @click="$emit('close')">close</button>
      <slot />
    </div>
  `,
})

const USkeletonStub = defineComponent({
  name: 'USkeleton',
  template: '<div class="skeleton-stub" />',
})

const UButtonStub = defineComponent({
  name: 'UButton',
  props: { label: { type: String, default: '' } },
  emits: ['click'],
  template: '<button type="button" @click="$emit(\'click\')">{{ label }}<slot /></button>',
})

const originalRequestIdleCallback = (window as Window & { requestIdleCallback?: unknown }).requestIdleCallback
const originalCancelIdleCallback = (window as Window & { cancelIdleCallback?: unknown }).cancelIdleCallback
const originalConnection = Object.getOwnPropertyDescriptor(navigator, 'connection')

function setSaveData(saveData: boolean | undefined) {
  Object.defineProperty(navigator, 'connection', {
    configurable: true,
    value: saveData === undefined ? undefined : { saveData },
  })
}

describe('useAsyncModal', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    setSaveData(false)
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
    Object.defineProperty(window, 'requestIdleCallback', {
      configurable: true,
      writable: true,
      value: originalRequestIdleCallback,
    })
    Object.defineProperty(window, 'cancelIdleCallback', {
      configurable: true,
      writable: true,
      value: originalCancelIdleCallback,
    })
    if (originalConnection) {
      Object.defineProperty(navigator, 'connection', originalConnection)
    } else {
      delete (navigator as Navigator & { connection?: unknown }).connection
    }
  })

  it('paints the AsyncDialogShell immediately at delay: 0 and swaps in the real modal once loaded', async () => {
    let resolveModal!: (comp: ReturnType<typeof defineComponent>) => void
    const loader = vi.fn(
      () =>
        new Promise<ReturnType<typeof defineComponent>>((resolve) => {
          resolveModal = resolve
        }),
    )

    const modal = defineAsyncModal(loader, {
      name: 'SampleModal',
      titleKey: 'admin.accounts.createAccount',
      width: 'wide',
      shellTestId: 'sample-shell',
    })
    const onClose = vi.fn()

    const Host = defineComponent({
      setup() {
        const SampleModal = modal.component
        return () => h(SampleModal, { show: true, onClose })
      },
    })

    const wrapper = mount(Host, {
      global: {
        stubs: {
          BaseDialog: BaseDialogStub,
          USkeleton: USkeletonStub,
        },
      },
    })
    await nextTick()

    expect(loader).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="sample-shell"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="base-dialog-stub"]').attributes('data-title')).toBe(
      'admin.accounts.createAccount',
    )

    // Clicking close on the shell forwards close cleanly before the chunk resolves.
    await wrapper.get('[data-testid="shell-close"]').trigger('click')
    expect(onClose).toHaveBeenCalledTimes(1)

    resolveModal(
      defineComponent({
        name: 'SampleModal',
        props: { show: Boolean },
        template: '<div data-testid="real-modal">loaded</div>',
      }),
    )
    await flushPromises()

    expect(wrapper.find('[data-testid="sample-shell"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="real-modal"]').text()).toBe('loaded')
    wrapper.unmount()
  })

  it('deduplicates concurrent preload calls and allows retry after a chunk failure', async () => {
    const resolvedComp = defineComponent({ template: '<div />' })
    const loader = vi
      .fn<() => Promise<ReturnType<typeof defineComponent>>>()
      .mockRejectedValueOnce(new Error('network blip'))
      .mockResolvedValueOnce(resolvedComp)

    const modal = defineAsyncModal(loader)

    // First failure is swallowed by preload and resets inflight so a retry succeeds.
    await modal.preload()
    expect(loader).toHaveBeenCalledTimes(1)

    // Concurrent calls share one in-flight promise.
    await Promise.all([modal.preload(), modal.preload()])
    expect(loader).toHaveBeenCalledTimes(2)

    // Right-click pointerdown must NOT trigger speculative preload.
    const rightClickLoader = vi.fn().mockResolvedValue(resolvedComp)
    const rightClickModal = defineAsyncModal(rightClickLoader)
    rightClickModal.prefetchHandlers.pointerdown({ pointerType: 'mouse', button: 2 } as PointerEvent)
    expect(rightClickLoader).not.toHaveBeenCalled()

    rightClickModal.prefetchHandlers.pointerdown({ pointerType: 'mouse', button: 0 } as PointerEvent)
    expect(rightClickLoader).toHaveBeenCalledTimes(1)
  })

  it('recovers a mounted async modal after import failure via retry button and via close/reopen', async () => {
    const RealModal = defineComponent({
      name: 'RecoveredModal',
      props: { show: Boolean },
      template: '<div v-if="show" data-testid="recovered-modal">recovered</div>',
    })

    // Case 1: explicit retry button click
    const retryLoader = vi
      .fn<() => Promise<ReturnType<typeof defineComponent>>>()
      .mockRejectedValueOnce(new Error('chunk 404'))
      .mockResolvedValueOnce(RealModal)
    const retryModal = defineAsyncModal(retryLoader, {
      name: 'RetryModal',
      shellTestId: 'retry-shell',
    })
    const RetryHost = defineComponent({
      setup() {
        const Comp = retryModal.component
        return () => h(Comp, { show: true })
      },
    })
    const retryWrapper = mount(RetryHost, {
      global: {
        stubs: {
          BaseDialog: BaseDialogStub,
          USkeleton: USkeletonStub,
          UButton: UButtonStub,
        },
      },
    })
    await flushPromises()
    expect(retryLoader).toHaveBeenCalledTimes(1)
    expect(retryWrapper.find('[data-testid="retry-shell-error"]').exists()).toBe(true)

    await retryWrapper.get('[data-testid="async-dialog-retry"]').trigger('click')
    await flushPromises()
    expect(retryLoader).toHaveBeenCalledTimes(2)
    expect(retryWrapper.find('[data-testid="recovered-modal"]').exists()).toBe(true)
    retryWrapper.unmount()

    // Case 2: persistently mounted modal (like ConnectHubView) recovers on close -> reopen
    const reopenLoader = vi
      .fn<() => Promise<ReturnType<typeof defineComponent>>>()
      .mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValueOnce(RealModal)
    const reopenModal = defineAsyncModal(reopenLoader, {
      name: 'ReopenModal',
      shellTestId: 'reopen-shell',
    })
    const showRef = ref(true)
    const ReopenHost = defineComponent({
      setup() {
        const Comp = reopenModal.component
        return () => h(Comp, { show: showRef.value })
      },
    })
    const reopenWrapper = mount(ReopenHost, {
      global: {
        stubs: {
          BaseDialog: BaseDialogStub,
          USkeleton: USkeletonStub,
          UButton: UButtonStub,
        },
      },
    })
    await flushPromises()
    expect(reopenLoader).toHaveBeenCalledTimes(1)
    expect(reopenWrapper.find('[data-testid="reopen-shell-error"]').exists()).toBe(true)

    showRef.value = false
    await nextTick()
    showRef.value = true
    await flushPromises()
    expect(reopenLoader).toHaveBeenCalledTimes(2)
    expect(reopenWrapper.find('[data-testid="recovered-modal"]').exists()).toBe(true)
    reopenWrapper.unmount()
  })

  it('staggers idle modal prewarm, skips saveData, and cancels idle handles on unmount', async () => {
    const idleCallbacks = new Map<number, () => void>()
    let nextHandle = 1
    const requestIdle = vi.fn((cb: () => void) => {
      const id = nextHandle++
      idleCallbacks.set(id, cb)
      return id
    })
    const cancelIdle = vi.fn((id: number) => {
      idleCallbacks.delete(id)
    })
    Object.defineProperty(window, 'requestIdleCallback', { configurable: true, writable: true, value: requestIdle })
    Object.defineProperty(window, 'cancelIdleCallback', { configurable: true, writable: true, value: cancelIdle })

    const first = vi.fn().mockResolvedValue(undefined)
    const second = vi.fn().mockResolvedValue(undefined)

    const Host = defineComponent({
      setup() {
        const prewarm = useIdleModalPrewarm([first, second], { delayMs: 500, stepGapMs: 100 })
        prewarm.start()
        return () => h('div')
      },
    })

    const wrapper = mount(Host)
    await vi.advanceTimersByTimeAsync(500)
    expect(requestIdle).toHaveBeenCalledTimes(1)
    expect(first).not.toHaveBeenCalled()

    // Execute first idle slice.
    idleCallbacks.get(1)?.()
    expect(first).toHaveBeenCalledTimes(1)
    expect(second).not.toHaveBeenCalled()

    // Schedule second idle slice, then unmount before it runs -> cancelIdleCallback must fire.
    await vi.advanceTimersByTimeAsync(100)
    expect(requestIdle).toHaveBeenCalledTimes(2)
    wrapper.unmount()
    expect(cancelIdle).toHaveBeenCalledWith(2)
    expect(second).not.toHaveBeenCalled()

    // With saveData=true, nothing is scheduled.
    setSaveData(true)
    const savedLoader = vi.fn().mockResolvedValue(undefined)
    const saveDataPrewarm = useIdleModalPrewarm([savedLoader], { delayMs: 100 })
    saveDataPrewarm.start()
    await vi.advanceTimersByTimeAsync(1000)
    expect(savedLoader).not.toHaveBeenCalled()
  })
})
