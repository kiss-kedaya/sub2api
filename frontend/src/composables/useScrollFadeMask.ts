import { computed, getCurrentScope, nextTick, onScopeDispose, ref, watch, type CSSProperties, type Ref } from 'vue'

export interface UseScrollFadeMaskOptions {
  /** Edge threshold in pixels before the fade mask hides on that side. */
  threshold?: number
  /** Width of the edge fade gradient in pixels. */
  fadePx?: number
}

/**
 * Computes a directional horizontal scroll fade mask that disappears once the container
 * reaches either edge, so active start/end items are never obscured.
 */
export function buildScrollFadeMaskStyle(
  canScrollStart: boolean,
  canScrollEnd: boolean,
  fadePx = 24
): CSSProperties {
  if (!canScrollStart && !canScrollEnd) {
    return {}
  }
  const size = `${Math.max(8, fadePx)}px`
  let gradient: string
  if (canScrollStart && canScrollEnd) {
    gradient = `linear-gradient(to right, transparent, #000 ${size}, #000 calc(100% - ${size}), transparent)`
  } else if (canScrollStart) {
    gradient = `linear-gradient(to right, transparent, #000 ${size})`
  } else {
    gradient = `linear-gradient(to right, #000 calc(100% - ${size}), transparent)`
  }
  return {
    maskImage: gradient,
    WebkitMaskImage: gradient,
  }
}

/**
 * Tracks a horizontal scroll container and exposes dynamic edge fade flags (`data-fade-start` /
 * `data-fade-end`), an inline mask style, and an active-item `scrollIntoView` helper.
 */
export function useScrollFadeMask(
  containerRef: Ref<HTMLElement | null>,
  options?: UseScrollFadeMaskOptions
) {
  const threshold = Math.max(0, options?.threshold ?? 2)
  const fadePx = options?.fadePx ?? 24

  const canScrollStart = ref(false)
  const canScrollEnd = ref(false)

  const update = () => {
    const el = containerRef.value
    if (!el) {
      canScrollStart.value = false
      canScrollEnd.value = false
      return
    }
    const maxScroll = el.scrollWidth - el.clientWidth
    if (maxScroll <= threshold) {
      canScrollStart.value = false
      canScrollEnd.value = false
      return
    }
    canScrollStart.value = el.scrollLeft > threshold
    canScrollEnd.value = el.scrollLeft + el.clientWidth < el.scrollWidth - threshold
  }

  let rafId = 0
  const scheduleUpdate = () => {
    if (typeof window === 'undefined' || typeof requestAnimationFrame !== 'function') {
      update()
      return
    }
    if (rafId) return
    rafId = requestAnimationFrame(() => {
      rafId = 0
      update()
    })
  }

  const cancelScheduled = () => {
    if (rafId && typeof cancelAnimationFrame === 'function') {
      cancelAnimationFrame(rafId)
      rafId = 0
    }
  }

  const scrollActiveIntoView = async (target?: string | HTMLElement | null) => {
    await nextTick()
    const el = containerRef.value
    if (!el) return
    const item =
      typeof target === 'string'
        ? el.querySelector<HTMLElement>(target)
        : target instanceof HTMLElement
          ? target
          : el.querySelector<HTMLElement>('[aria-selected="true"], [aria-current="page"], .active')
    if (item && typeof item.scrollIntoView === 'function') {
      const reduced =
        typeof window !== 'undefined' &&
        typeof window.matchMedia === 'function' &&
        window.matchMedia('(prefers-reduced-motion: reduce)').matches
      item.scrollIntoView({
        behavior: reduced ? 'auto' : 'smooth',
        inline: 'nearest',
        block: 'nearest',
      })
    }
    update()
  }

  const fadeAttrs = computed(() => ({
    'data-fade-start': canScrollStart.value ? '' : undefined,
    'data-fade-end': canScrollEnd.value ? '' : undefined,
  }))

  const fadeMaskStyle = computed<CSSProperties>(() =>
    buildScrollFadeMaskStyle(canScrollStart.value, canScrollEnd.value, fadePx)
  )

  let resizeObserver: ResizeObserver | null = null
  let mutationObserver: MutationObserver | null = null
  let currentEl: HTMLElement | null = null

  const detach = () => {
    cancelScheduled()
    if (currentEl) {
      currentEl.removeEventListener('scroll', scheduleUpdate)
      currentEl = null
    }
    resizeObserver?.disconnect()
    resizeObserver = null
    mutationObserver?.disconnect()
    mutationObserver = null
    if (typeof window !== 'undefined') {
      window.removeEventListener('resize', scheduleUpdate)
    }
  }

  watch(
    containerRef,
    (el) => {
      detach()
      if (!el) {
        update()
        return
      }
      currentEl = el
      el.addEventListener('scroll', scheduleUpdate, { passive: true })
      if (typeof ResizeObserver !== 'undefined') {
        resizeObserver = new ResizeObserver(scheduleUpdate)
        resizeObserver.observe(el)
      }
      if (typeof MutationObserver !== 'undefined') {
        mutationObserver = new MutationObserver(scheduleUpdate)
        mutationObserver.observe(el, { childList: true, subtree: true })
      }
      if (typeof window !== 'undefined') {
        window.addEventListener('resize', scheduleUpdate, { passive: true })
      }
      update()
    },
    { immediate: true, flush: 'post' }
  )

  if (getCurrentScope()) {
    onScopeDispose(detach)
  }

  return {
    canScrollStart,
    canScrollEnd,
    fadeAttrs,
    fadeMaskStyle,
    update,
    scrollActiveIntoView,
  }
}
