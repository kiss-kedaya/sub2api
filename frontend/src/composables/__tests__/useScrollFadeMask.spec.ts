import { afterEach, describe, expect, it, vi } from 'vitest'
import { effectScope, nextTick, ref } from 'vue'
import { buildScrollFadeMaskStyle, useScrollFadeMask } from '../useScrollFadeMask'

function makeScrollableElement(metrics: { scrollWidth: number; clientWidth: number; scrollLeft: number }) {
  const el = document.createElement('div')
  let scrollLeft = metrics.scrollLeft
  Object.defineProperties(el, {
    scrollWidth: { configurable: true, get: () => metrics.scrollWidth },
    clientWidth: { configurable: true, get: () => metrics.clientWidth },
    scrollLeft: {
      configurable: true,
      get: () => scrollLeft,
      set: (value: number) => {
        scrollLeft = value
      },
    },
  })
  return {
    el,
    setScrollLeft: (value: number) => {
      scrollLeft = value
      el.dispatchEvent(new Event('scroll'))
    },
  }
}

describe('useScrollFadeMask', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('produces no mask when content does not overflow', async () => {
    const scope = effectScope()
    const { el } = makeScrollableElement({ scrollWidth: 200, clientWidth: 200, scrollLeft: 0 })
    const elRef = ref<HTMLElement | null>(el)

    const api = scope.run(() => useScrollFadeMask(elRef))!
    await nextTick()

    expect(api.canScrollStart.value).toBe(false)
    expect(api.canScrollEnd.value).toBe(false)
    expect(api.fadeAttrs.value).toEqual({ 'data-fade-start': undefined, 'data-fade-end': undefined })
    expect(api.fadeMaskStyle.value).toEqual({})

    scope.stop()
  })

  it('dynamically switches start and end edge fades as scrollLeft changes and clears end fade at the end', async () => {
    const scope = effectScope()
    const { el, setScrollLeft } = makeScrollableElement({ scrollWidth: 400, clientWidth: 160, scrollLeft: 0 })
    const elRef = ref<HTMLElement | null>(el)

    const api = scope.run(() => useScrollFadeMask(elRef))!
    await nextTick()

    // At start: only trailing fade is active.
    expect(api.canScrollStart.value).toBe(false)
    expect(api.canScrollEnd.value).toBe(true)
    expect(api.fadeAttrs.value).toEqual({ 'data-fade-start': undefined, 'data-fade-end': '' })
    expect(String(api.fadeMaskStyle.value.maskImage)).toContain('calc(100% - 24px), transparent')

    // In the middle: both edges fade.
    setScrollLeft(80)
    expect(api.canScrollStart.value).toBe(true)
    expect(api.canScrollEnd.value).toBe(true)
    expect(api.fadeAttrs.value).toEqual({ 'data-fade-start': '', 'data-fade-end': '' })
    expect(String(api.fadeMaskStyle.value.maskImage)).toContain('transparent, #000 24px, #000 calc(100% - 24px), transparent')

    // Scrolled all the way to the end: trailing fade disappears so last tab is never obscured.
    setScrollLeft(240)
    expect(api.canScrollStart.value).toBe(true)
    expect(api.canScrollEnd.value).toBe(false)
    expect(api.fadeAttrs.value).toEqual({ 'data-fade-start': '', 'data-fade-end': undefined })
    expect(String(api.fadeMaskStyle.value.maskImage)).toBe('linear-gradient(to right, transparent, #000 24px)')

    scope.stop()
  })

  it('scrolls the active item into view with nearest alignment', async () => {
    const scope = effectScope()
    const { el } = makeScrollableElement({ scrollWidth: 400, clientWidth: 160, scrollLeft: 0 })
    const tab = document.createElement('button')
    tab.setAttribute('aria-selected', 'true')
    const scrollIntoView = vi.fn()
    tab.scrollIntoView = scrollIntoView
    el.appendChild(tab)

    const elRef = ref<HTMLElement | null>(el)
    const api = scope.run(() => useScrollFadeMask(elRef))!
    await api.scrollActiveIntoView()

    expect(scrollIntoView).toHaveBeenCalledWith(
      expect.objectContaining({ inline: 'nearest', block: 'nearest' })
    )

    scope.stop()
  })

  it('cleans up scroll listeners on scope dispose', async () => {
    const scope = effectScope()
    const { el, setScrollLeft } = makeScrollableElement({ scrollWidth: 400, clientWidth: 160, scrollLeft: 0 })
    const removeSpy = vi.spyOn(el, 'removeEventListener')
    const elRef = ref<HTMLElement | null>(el)

    const api = scope.run(() => useScrollFadeMask(elRef))!
    await nextTick()
    expect(api.canScrollEnd.value).toBe(true)

    scope.stop()
    expect(removeSpy).toHaveBeenCalledWith('scroll', expect.any(Function))

    setScrollLeft(240)
    // State does not mutate after disposal.
    expect(api.canScrollStart.value).toBe(false)
  })

  it('builds consistent maskImage and WebkitMaskImage styles', () => {
    expect(buildScrollFadeMaskStyle(false, false)).toEqual({})
    const both = buildScrollFadeMaskStyle(true, true, 16)
    expect(both.maskImage).toBe(both.WebkitMaskImage)
    expect(String(both.maskImage)).toContain('16px')
  })
})
