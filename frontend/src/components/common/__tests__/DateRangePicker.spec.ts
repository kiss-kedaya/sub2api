import { afterEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { ref } from 'vue'

import DateRangePicker from '../DateRangePicker.vue'
import { bodyFindAll, bodyGet } from './overlay-helpers'

// The range panel is a Nuxt UI popover teleported to <body>.
// after-hooks run last-registered-first: unmount the wrappers, then clear what is left in <body>.
afterEach(() => {
  document.body.innerHTML = ''
})
enableAutoUnmount(afterEach)

const presetButton = (label: string) => bodyFindAll('[data-test="date-range-preset"]').find((node) => node.text() === label)
const applyButton = () => bodyGet('[data-test="date-range-apply"]')

async function openPicker(wrapper: { find: (selector: string) => { trigger: (event: string) => Promise<void> } }) {
  await wrapper.find('[data-test="date-range-trigger"]').trigger('click')
  await flushPromises()
}

const messages: Record<string, string> = {
  'dates.today': 'Today',
  'dates.yesterday': 'Yesterday',
  'dates.last24Hours': 'Last 24 Hours',
  'dates.last7Days': 'Last 7 Days',
  'dates.last14Days': 'Last 14 Days',
  'dates.last30Days': 'Last 30 Days',
  'dates.thisMonth': 'This Month',
  'dates.lastMonth': 'Last Month',
  'dates.startDate': 'Start Date',
  'dates.endDate': 'End Date',
  'dates.apply': 'Apply',
  'dates.selectDateRange': 'Select date range'
}

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string) => messages[key] ?? key,
    locale: ref('en')
  })
}))

const formatLocalDate = (date: Date): string => {
  const year = date.getFullYear()
  const month = String(date.getMonth() + 1).padStart(2, '0')
  const day = String(date.getDate()).padStart(2, '0')
  return `${year}-${month}-${day}`
}

describe('DateRangePicker', () => {
  it('uses last 24 hours as the default recognized preset', () => {
    const now = new Date()
    const yesterday = new Date(now.getTime() - 24 * 60 * 60 * 1000)

    const wrapper = mount(DateRangePicker, {
      props: {
        startDate: formatLocalDate(yesterday),
        endDate: formatLocalDate(now)
      },
      global: {
        stubs: {
          Icon: true
        }
      }
    })

    expect(wrapper.text()).toContain('Last 24 Hours')
  })

  it('keeps a long custom range readable on hover through a title', async () => {
    const wrapper = mount(DateRangePicker, {
      props: { startDate: '2026-05-01T00:00:00', endDate: '2026-05-28T23:59:59', includeTime: true },
      global: { stubs: { Icon: true } }
    })
    await wrapper.vm.$nextTick()

    // 自定义时间范围很长，窄列里会被截断；完整文本要能靠悬停读到
    const label = wrapper.get('[data-test="date-range-trigger"] span.truncate')
    expect(label.text().length).toBeGreaterThan(20)
    expect(label.attributes('title')).toBe(label.text())
  })

  it('immediately applies and closes when a quick preset is clicked', async () => {
    const now = new Date()
    const today = formatLocalDate(now)

    const wrapper = mount(DateRangePicker, {
      attachTo: document.body,
      props: {
        startDate: today,
        endDate: today
      },
      global: {
        stubs: {
          Icon: true
        }
      }
    })

    await openPicker(wrapper)
    const last24 = bodyFindAll('[data-test="date-range-preset"]').find((node) =>
      node.text().includes('Last 24 Hours')
    )
    expect(last24).toBeDefined()
    // The calendar grid renders next to the presets.
    expect(document.body.querySelector('[data-test="date-range-panel"] [data-slot="grid"]')).not.toBeNull()

    await last24!.trigger('click')
    await flushPromises()

    // Quick preset applies immediately and closes the panel.
    expect(document.body.querySelector('[data-test="date-range-panel"]')).toBeNull()

    const nowAfterClick = new Date()
    const yesterdayAfterClick = new Date(nowAfterClick.getTime() - 24 * 60 * 60 * 1000)
    const expectedStart = formatLocalDate(yesterdayAfterClick)
    const expectedEnd = formatLocalDate(nowAfterClick)

    expect(wrapper.emitted('update:startDate')?.[0]).toEqual([expectedStart])
    expect(wrapper.emitted('update:endDate')?.[0]).toEqual([expectedEnd])
    expect(wrapper.emitted('change')?.[0]).toEqual([
      {
        startDate: expectedStart,
        endDate: expectedEnd,
        preset: 'last24Hours'
      }
    ])

    // Reopening shows the selected preset marked active.
    await openPicker(wrapper)
    expect(presetButton('Last 24 Hours')?.attributes('aria-pressed')).toBe('true')
  })

  it('keeps trigger label truthful while editing a draft and resets draft on dismiss', async () => {
    const wrapper = mount(DateRangePicker, {
      attachTo: document.body,
      props: {
        startDate: '2026-05-01',
        endDate: '2026-05-03'
      },
      global: {
        stubs: {
          Icon: true
        }
      }
    })

    const initialLabel = wrapper.get('[data-test="date-range-trigger"] span.truncate').text()
    await openPicker(wrapper)
    const inputs = bodyFindAll<HTMLInputElement>('[data-test="date-range-panel"] input')
    await inputs[0].setValue('2026-05-02')
    await flushPromises()

    // Draft edit must not mutate the trigger label or emit change before Apply.
    expect(wrapper.get('[data-test="date-range-trigger"] span.truncate').text()).toBe(initialLabel)
    expect(wrapper.emitted('change')).toBeUndefined()

    // Dismiss popover via trigger toggle without clicking Apply.
    await wrapper.find('[data-test="date-range-trigger"]').trigger('click')
    await flushPromises()
    expect(wrapper.emitted('change')).toBeUndefined()

    // Reopening shows the committed startDate restored instead of the discarded draft.
    await openPicker(wrapper)
    const reopenedInputs = bodyFindAll<HTMLInputElement>('[data-test="date-range-panel"] input')
    expect(reopenedInputs[0].element.value).toBe('2026-05-01')
  })
})

describe('DateRangePicker second precision', () => {
  afterEach(() => vi.useRealTimers())

  const mountSeconds = () => mount(DateRangePicker, {
    attachTo: document.body,
    props: { startDate: '2026-10-03T04:43:28', endDate: '2026-10-03T05:02:08', includeTime: true },
    global: { stubs: { Icon: true } },
  })

  it('shows and emits seconds without truncating to dates or minutes', async () => {
    const wrapper = mountSeconds()
    await wrapper.vm.$nextTick()
    expect(wrapper.text()).toContain('04:43:28')
    expect(wrapper.text()).toContain('05:02:08')
    await openPicker(wrapper)
    const inputs = bodyFindAll<HTMLInputElement>('input[type="datetime-local"]')
    expect(inputs).toHaveLength(2)
    expect(inputs[0].attributes('step')).toBe('1')
    await inputs[1].setValue('2026-10-03T05:02:09')
    await applyButton().trigger('click')
    expect(wrapper.emitted('change')?.[0]).toEqual([{
      startDate: '2026-10-03T04:43:28', endDate: '2026-10-03T05:02:09', preset: null,
    }])
    wrapper.unmount()
  })

  it('rejects reversed and empty ranges but allows a single second', async () => {
    const wrapper = mountSeconds()
    await openPicker(wrapper)
    const inputs = bodyFindAll<HTMLInputElement>('[data-test="date-range-panel"] input')
    await inputs[1].setValue('2026-10-03T04:43:27')
    expect(applyButton().attributes('disabled')).toBeDefined()
    await inputs[1].setValue('')
    expect(applyButton().attributes('disabled')).toBeDefined()
    await inputs[1].setValue('2026-10-03T04:43:28')
    expect(applyButton().attributes('disabled')).toBeUndefined()
    await applyButton().trigger('click')
    expect(wrapper.emitted('change')?.[0]).toEqual([{
      startDate: '2026-10-03T04:43:28', endDate: '2026-10-03T04:43:28', preset: null,
    }])
    wrapper.unmount()
  })

  it('uses a real rolling 24-hour window including seconds', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date(2026, 9, 3, 15, 20, 37))
    const wrapper = mountSeconds()
    await openPicker(wrapper)
    await presetButton('Last 24 Hours')!.trigger('click')
    await flushPromises()
    expect(wrapper.emitted('change')?.[0]).toEqual([{
      startDate: '2026-10-02T15:20:37', endDate: '2026-10-03T15:20:37', preset: 'last24Hours',
    }])
    wrapper.unmount()
  })
})

describe('DateRangePicker refreshActivePreset', () => {
  afterEach(() => vi.useRealTimers())

  it('slides a relative preset window to the current time', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date(2026, 9, 17, 10, 38, 14))
    const wrapper = mount(DateRangePicker, {
      props: { startDate: '2026-10-16T10:38:14', endDate: '2026-10-17T10:38:14', includeTime: true },
      global: { stubs: { Icon: true } },
    })
    await wrapper.vm.$nextTick()

    vi.setSystemTime(new Date(2026, 9, 17, 10, 44, 0))
    const range = (wrapper.vm as any).refreshActivePreset()
    expect(range).toEqual({ startDate: '2026-10-16T10:44:00', endDate: '2026-10-17T10:44:00' })
    // 组件只回传新范围；重新加载由调用方负责，不能额外触发一次 change 事件。
    expect(wrapper.emitted('change')).toBeUndefined()
    wrapper.unmount()
  })

  it('returns null for a custom range without touching it', async () => {
    const wrapper = mount(DateRangePicker, {
      props: { startDate: '2026-10-01T00:00:00', endDate: '2026-10-02T00:00:00', includeTime: true },
      global: { stubs: { Icon: true } },
    })
    await wrapper.vm.$nextTick()

    expect((wrapper.vm as any).refreshActivePreset()).toBeNull()
    expect(wrapper.emitted('change')).toBeUndefined()
    wrapper.unmount()
  })

  it('advances a relative day preset across midnight when refreshed', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date(2026, 11, 6, 23, 55, 0))
    const wrapper = mount(DateRangePicker, {
      props: { startDate: '2026-12-06', endDate: '2026-12-06' },
      global: { stubs: { Icon: true } },
    })
    await wrapper.vm.$nextTick()

    vi.setSystemTime(new Date(2026, 11, 7, 2, 9, 0))
    expect((wrapper.vm as any).refreshActivePreset()).toEqual({
      startDate: '2026-12-07',
      endDate: '2026-12-07',
    })
    wrapper.unmount()
  })

  it('resets preset label explicitly even when dates collide (e.g. thisMonth vs last24Hours on the 2nd)', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date(2026, 11, 2, 10, 0, 0))
    const wrapper = mount(DateRangePicker, {
      attachTo: document.body,
      props: { startDate: '2026-12-01', endDate: '2026-12-02' },
      global: { stubs: { Icon: true } },
    })
    await openPicker(wrapper)
    await presetButton('This Month')!.trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-test="date-range-trigger"]').text()).toContain('This Month')

    const reset = (wrapper.vm as any).resetToPreset('last24Hours')
    await flushPromises()
    expect(reset).toEqual({ startDate: '2026-12-01', endDate: '2026-12-02' })
    expect(wrapper.get('[data-test="date-range-trigger"]').text()).toContain('Last 24 Hours')
    wrapper.unmount()
  })

  it('recognizes last24Hours across a 1-second wall-clock tick when includeTime is enabled, while keeping older 24h ranges custom', async () => {
    vi.useFakeTimers()
    // Parent computed default range at 10:38:14; picker mounted 1s later at 10:38:15.
    vi.setSystemTime(new Date(2026, 9, 17, 10, 38, 15))
    const wrapper = mount(DateRangePicker, {
      props: { startDate: '2026-10-16T10:38:14', endDate: '2026-10-17T10:38:14', includeTime: true },
      global: { stubs: { Icon: true } },
    })
    await wrapper.vm.$nextTick()

    expect((wrapper.vm as any).getActivePreset()).toBe('last24Hours')
    vi.setSystemTime(new Date(2026, 9, 17, 10, 44, 0))
    expect((wrapper.vm as any).refreshActivePreset()).toEqual({
      startDate: '2026-10-16T10:44:00',
      endDate: '2026-10-17T10:44:00',
    })
    wrapper.unmount()

    // An older 24-hour range (5 minutes earlier) must still be treated as custom.
    vi.setSystemTime(new Date(2026, 9, 17, 10, 44, 0))
    const custom = mount(DateRangePicker, {
      props: { startDate: '2026-10-16T10:39:00', endDate: '2026-10-17T10:39:00', includeTime: true },
      global: { stubs: { Icon: true } },
    })
    await custom.vm.$nextTick()
    expect((custom.vm as any).getActivePreset()).toBeNull()
    expect((custom.vm as any).refreshActivePreset()).toBeNull()
    custom.unmount()
  })

  it('syncCommittedRange aligns preset and dates without emitting change', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date(2026, 11, 7, 10, 0, 0))
    const wrapper = mount(DateRangePicker, {
      props: { startDate: '2026-12-06T10:00:00', endDate: '2026-12-07T10:00:00', includeTime: true },
      global: { stubs: { Icon: true } },
    })
    await wrapper.vm.$nextTick()

    ;(wrapper.vm as any).syncCommittedRange('2026-12-01T00:00:00', '2026-12-07T23:59:59', 'thisMonth')
    await wrapper.vm.$nextTick()

    expect((wrapper.vm as any).getActivePreset()).toBe('thisMonth')
    expect(wrapper.get('[data-test="date-range-trigger"]').text()).toContain('This Month')
    expect(wrapper.emitted('change')).toBeUndefined()
    wrapper.unmount()
  })

  it('opens a mobile bottom sheet preserving date-range data-test hooks on <=639px viewports', async () => {
    const originalMatchMedia = window.matchMedia
    window.matchMedia = ((query: string) => ({
      matches: query.includes('max-width: 639px'),
      media: query,
      onchange: null,
      addListener: vi.fn(),
      removeListener: vi.fn(),
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      dispatchEvent: vi.fn(),
    })) as unknown as typeof window.matchMedia
    try {
      const wrapper = mount(DateRangePicker, {
        attachTo: document.body,
        props: { startDate: '2026-05-01', endDate: '2026-05-03' },
        global: { stubs: { Icon: true } },
      })
      await openPicker(wrapper)
      expect(document.body.querySelector('[data-test="date-range-panel"]')).not.toBeNull()
      expect(bodyFindAll('[data-test="date-range-preset"]').length).toBeGreaterThan(0)
      await applyButton().trigger('click')
      await flushPromises()
      expect(wrapper.emitted('change')).toHaveLength(1)
      wrapper.unmount()
    } finally {
      window.matchMedia = originalMatchMedia
    }
  })
})
