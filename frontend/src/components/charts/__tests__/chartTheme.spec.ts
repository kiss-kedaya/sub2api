import { afterEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h, nextTick } from 'vue'
import { mount } from '@vue/test-utils'
import { Chart as ChartJS } from 'chart.js'
import { THEME_SWITCHING_ATTR } from '@/theme/switching'
import {
  aggregateDoughnutSlices,
  clearChartThemeCache,
  createCompactTimeTickCallback,
  formatTrendAxisLabel,
  themeSwitchNoReplay,
  useChartTheme
} from '../chartTheme'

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
    clearChartThemeCache()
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

  it('caches resolved themes by (isDark, siteThemeCss) so toggling back uses zero getComputedStyle calls', async () => {
    const uaSpy = vi.spyOn(window.navigator, 'userAgent', 'get').mockReturnValue('Mozilla/5.0 Chrome/159.0.0.0')
    const gcsSpy = vi.spyOn(window, 'getComputedStyle').mockImplementation(() => {
      const dark = document.documentElement.classList.contains('dark')
      return {
        color: dark ? 'color(srgb 0.380392 0.639216 0.960784)' : 'color(srgb 0.184314 0.388235 0.811765)',
      } as CSSStyleDeclaration
    })

    let resolved: ReturnType<typeof useChartTheme> | undefined
    const ChartStub = defineComponent({
      setup() {
        resolved = useChartTheme()
        return () => h('div', resolved!.value.primary)
      },
    })

    document.documentElement.classList.remove('dark')
    const wrapper = mount(ChartStub)
    await nextTick()
    const lightTheme = resolved!.value
    expect(lightTheme.primary).toBe('#2f63cf')
    const afterFirstLight = gcsSpy.mock.calls.length
    expect(afterFirstLight).toBeGreaterThan(0)

    // First switch to dark resolves and caches dark theme.
    document.documentElement.classList.add('dark')
    await Promise.resolve()
    await nextTick()
    const darkTheme = resolved!.value
    expect(darkTheme.primary).toBe('#61a3f5')
    const afterFirstDark = gcsSpy.mock.calls.length
    expect(afterFirstDark).toBeGreaterThan(afterFirstLight)

    // Switching back to light hits cache with 0 getComputedStyle calls.
    document.documentElement.classList.remove('dark')
    await Promise.resolve()
    await nextTick()
    expect(resolved!.value).toBe(lightTheme)
    expect(gcsSpy.mock.calls.length).toBe(afterFirstDark)

    // Switching back to dark also hits cache with 0 getComputedStyle calls.
    document.documentElement.classList.add('dark')
    await Promise.resolve()
    await nextTick()
    expect(resolved!.value).toBe(darkTheme)
    expect(gcsSpy.mock.calls.length).toBe(afterFirstDark)

    // Changing #site-theme-vars invalidates cache key and re-resolves.
    const styleEl = document.createElement('style')
    styleEl.id = 'site-theme-vars'
    styleEl.textContent = ':root { --ui-primary: #10b981; }'
    document.head.appendChild(styleEl)
    await Promise.resolve()
    await nextTick()
    expect(gcsSpy.mock.calls.length).toBeGreaterThan(afterFirstDark)

    wrapper.unmount()
    uaSpy.mockRestore()
  })
})

describe('curated categorical palette & shared data-viz helpers', () => {
  afterEach(() => {
    document.documentElement.classList.remove('dark')
    clearChartThemeCache()
  })

  it('provides distinct Light and Dark curated categorical palettes free of muddy brown/black tones', async () => {
    let resolved: ReturnType<typeof useChartTheme> | undefined
    const Comp = defineComponent({
      setup() {
        resolved = useChartTheme()
        return () => h('div')
      },
    })
    document.documentElement.classList.remove('dark')
    const wrapper = mount(Comp)
    await nextTick()
    const lightCat = resolved!.value.categorical
    expect(lightCat.length).toBeGreaterThanOrEqual(12)
    expect(new Set(lightCat).size).toBe(lightCat.length)
    for (const muddy of ['#995a19', '#bc3b3b', '#18181b', '#c78c44', '#7ea448', '#bfa13b']) {
      expect(lightCat).not.toContain(muddy)
    }

    document.documentElement.classList.add('dark')
    await Promise.resolve()
    await nextTick()
    const darkCat = resolved!.value.categorical
    expect(darkCat.length).toBe(lightCat.length)
    expect(new Set(darkCat).size).toBe(darkCat.length)
    expect(darkCat[0]).not.toBe(lightCat[0])
    wrapper.unmount()
  })

  it('aggregates long-tail doughnut slices into a single Other slice while mapping tail table rows to theme.other', async () => {
    let resolved: ReturnType<typeof useChartTheme> | undefined
    const Comp = defineComponent({
      setup() {
        resolved = useChartTheme()
        return () => h('div')
      },
    })
    const wrapper = mount(Comp)
    await nextTick()
    const theme = resolved!.value

    const items = Array.from({ length: 10 }, (_, idx) => ({
      name: `item-${idx + 1}`,
      value: (10 - idx) * 100,
    }))
    const agg = aggregateDoughnutSlices(items, (i) => i.name, (i) => i.value, theme, 'Others')
    expect(agg.labels).toEqual(['item-1', 'item-2', 'item-3', 'item-4', 'item-5', 'item-6', 'item-7', 'Others'])
    expect(agg.data).toEqual([1000, 900, 800, 700, 600, 500, 400, 300 + 200 + 100])
    expect(agg.backgroundColor[7]).toBe(theme.other)
    expect(agg.rowColorForIndex(0)).toBe(theme.categorical[0])
    expect(agg.rowColorForIndex(8)).toBe(theme.other)
    wrapper.unmount()
  })

  it('formats hourly and daily timestamps into compact horizontal axis labels', () => {
    expect(formatTrendAxisLabel('2026-12-30 00:00')).toBe('12-30 00:00')
    expect(formatTrendAxisLabel('2026-12-30 04:00', '2026-12-30 00:00')).toBe('04:00')
    expect(formatTrendAxisLabel('2026-12-31 00:00', '2026-12-30 20:00')).toBe('12-31 00:00')
    expect(formatTrendAxisLabel('2026-12-30')).toBe('12-30')

    const labels = ['2026-12-30 00:00', '2026-12-30 02:00', '2026-12-31 00:00']
    const cb = createCompactTimeTickCallback(labels)
    const ticks = [{ value: 0 }, { value: 1 }, { value: 2 }]
    expect(cb.call({}, 0, 0, ticks)).toBe('12-30 00:00')
    expect(cb.call({}, 1, 1, ticks)).toBe('02:00')
    expect(cb.call({}, 2, 2, ticks)).toBe('12-31 00:00')

    const keepDates = createCompactTimeTickCallback(labels, { preserveDates: true })
    expect(keepDates.call({}, 0, 0, ticks)).toBe('12-30 00:00')
    expect(keepDates.call({}, 1, 1, ticks)).toBe('12-30 02:00')
    expect(keepDates.call({}, 2, 2, ticks)).toBe('12-31 00:00')
  })
})
