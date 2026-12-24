import { afterEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h, nextTick } from 'vue'
import { mount } from '@vue/test-utils'
import { Chart as ChartJS } from 'chart.js'
import { THEME_SWITCHING_ATTR } from '@/theme/switching'
import { themeSwitchNoReplay, useChartTheme } from '../chartTheme'

type FakeChart = { config: { options: Record<string, unknown> }; options: Record<string, unknown> }

/** Chart.js hands plugins a resolver over config.options; for these hooks a plain object behaves the same. */
function fakeChart(options: Record<string, unknown>): FakeChart {
  return { config: { options }, options }
}

const update = (chart: FakeChart) => {
  themeSwitchNoReplay.beforeUpdate?.(chart as never, { mode: 'default', cancelable: true } as never, {})
  const during = chart.options.animation
  themeSwitchNoReplay.afterUpdate?.(chart as never, { mode: 'default' } as never, {})
  return during
}

describe('themeSwitchNoReplay', () => {
  afterEach(() => {
    document.documentElement.removeAttribute(THEME_SWITCHING_ATTR)
  })

  it('is registered on Chart.js, so charts built anywhere pick it up', () => {
    expect(ChartJS.registry.plugins.get('themeSwitchNoReplay')).toBe(themeSwitchNoReplay)
  })

  it('leaves the animation alone outside a day/night switch', () => {
    const chart = fakeChart({ animation: { duration: 400 } })
    expect(update(chart)).toEqual({ duration: 400 })
    expect(chart.options.animation).toEqual({ duration: 400 })
  })

  it('repaints without animating during a switch, then puts the chart back as it was', () => {
    document.documentElement.setAttribute(THEME_SWITCHING_ATTR, '')
    const withAnimation = fakeChart({ animation: { duration: 400 } })
    expect(update(withAnimation)).toBe(false)
    expect(withAnimation.options.animation).toEqual({ duration: 400 })

    const withoutAnimation = fakeChart({})
    expect(update(withoutAnimation)).toBe(false)
    expect(withoutAnimation.options.animation).toBeUndefined()
  })

  it('keeps animating the updates after the switch has ended', () => {
    document.documentElement.setAttribute(THEME_SWITCHING_ATTR, '')
    const chart = fakeChart({ animation: { duration: 250 } })
    expect(update(chart)).toBe(false)
    document.documentElement.removeAttribute(THEME_SWITCHING_ATTR)
    expect(update(chart)).toEqual({ duration: 250 })
  })
})

describe('useChartTheme singleton & sRGB probe', () => {
  afterEach(() => {
    document.documentElement.classList.remove('dark', 'unrelated-class')
    document.getElementById('site-theme-vars')?.remove()
    document.documentElement.querySelector('[data-chart-theme-probe]')?.remove()
    vi.restoreAllMocks()
  })

  it('shares one module-level computed ref across multiple charts and ignores unrelated html class changes', async () => {
    const refs: Array<ReturnType<typeof useChartTheme>> = []
    const ChartStub = defineComponent({
      setup() {
        const theme = useChartTheme()
        refs.push(theme)
        return () => h('div', theme.value.primary)
      },
    })

    const w1 = mount(ChartStub)
    const w2 = mount(ChartStub)
    expect(refs[0]).toBe(refs[1])
    const initialThemeObj = refs[0].value

    // Adding/removing an unrelated class on <html> must not bump themeVersion or recreate ChartTheme.
    document.documentElement.classList.add('unrelated-class')
    await Promise.resolve()
    await nextTick()
    expect(refs[0].value).toBe(initialThemeObj)

    // Flipping `.dark` updates the shared theme once for all mounted charts.
    document.documentElement.classList.add('dark')
    await Promise.resolve()
    await nextTick()
    expect(refs[0].value).not.toBe(initialThemeObj)
    expect(refs[0].value).toBe(refs[1].value)

    w1.unmount()
    w2.unmount()
  })

  it('resolves color(srgb ...) on documentElement probe without touching document.body or canvas.getImageData', async () => {
    const uaSpy = vi.spyOn(window.navigator, 'userAgent', 'get').mockReturnValue('Mozilla/5.0 Chrome/159.0.0.0')
    const bodyAppendSpy = vi.spyOn(document.body, 'appendChild')
    const getImageDataSpy = vi.fn()
    const origCreateElement = document.createElement.bind(document)
    vi.spyOn(document, 'createElement').mockImplementation(((tag: string) => {
      if (tag === 'canvas') {
        return { width: 0, height: 0, getContext: () => ({ getImageData: getImageDataSpy }) } as unknown as HTMLCanvasElement
      }
      return origCreateElement(tag)
    }) as typeof document.createElement)
    vi.spyOn(window, 'getComputedStyle').mockReturnValue({ color: 'color(srgb 0.184314 0.388235 0.811765)' } as CSSStyleDeclaration)

    let resolved: ReturnType<typeof useChartTheme> | undefined
    const ChartStub = defineComponent({
      setup() {
        resolved = useChartTheme()
        return () => h('div', resolved!.value.primary)
      },
    })

    // `afterEach` of the previous test left `dark=false` while cached `lastDark` was `true`, so
    // mounting under the mocked rendering engine invalidates and resolves via the sRGB probe.
    document.documentElement.classList.remove('dark')
    const wrapper = mount(ChartStub)
    await nextTick()

    expect(resolved!.value.primary).toBe('#2f63cf')
    expect(bodyAppendSpy).not.toHaveBeenCalled()
    expect(getImageDataSpy).not.toHaveBeenCalled()
    expect(document.documentElement.querySelector('[data-chart-theme-probe]')).not.toBeNull()

    wrapper.unmount()
    expect(document.documentElement.querySelector('[data-chart-theme-probe]')).toBeNull()
    uaSpy.mockRestore()
  })
})
