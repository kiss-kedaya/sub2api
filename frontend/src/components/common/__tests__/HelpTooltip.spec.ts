import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import HelpTooltip from '@/components/common/HelpTooltip.vue'

// The tooltip renders through a Nuxt UI popover: it is mounted only while open (closed = absent).
function findTooltip(): HTMLDivElement | null {
  const tooltip = document.body.querySelector('[role="tooltip"]')
  return tooltip instanceof HTMLDivElement ? tooltip : null
}

function getTooltipElement(): HTMLDivElement {
  const tooltip = findTooltip()
  if (!tooltip) {
    throw new Error('tooltip element not found')
  }
  return tooltip
}

const isOpen = () => findTooltip() !== null

describe('HelpTooltip', () => {
  afterEach(() => {
    document.body.innerHTML = ''
  })

  it('keeps the existing hover interaction by default', async () => {
    const wrapper = mount(HelpTooltip, {
      attachTo: document.body,
      props: {
        content: 'hover details',
      },
    })

    const trigger = wrapper.get('.group')

    expect(isOpen()).toBe(false)

    await trigger.trigger('mouseenter')
    await flushPromises()
    expect(isOpen()).toBe(true)
    expect(getTooltipElement().textContent).toContain('hover details')

    await trigger.trigger('mouseleave')
    await flushPromises()
    expect(isOpen()).toBe(false)

    wrapper.unmount()
  })

  it('keeps a hover tooltip open while the pointer moves between the trigger and the tooltip', async () => {
    const wrapper = mount(HelpTooltip, {
      attachTo: document.body,
      props: {
        content: 'copyable details',
      },
    })

    const trigger = wrapper.get('.group')

    await trigger.trigger('mouseenter')
    await flushPromises()
    const tooltip = getTooltipElement()
    expect(isOpen()).toBe(true)

    await trigger.trigger('mouseleave', { relatedTarget: tooltip })
    await flushPromises()
    expect(isOpen()).toBe(true)

    tooltip.dispatchEvent(new MouseEvent('mouseleave', { relatedTarget: trigger.element }))
    await flushPromises()
    expect(isOpen()).toBe(true)

    tooltip.dispatchEvent(new MouseEvent('mouseleave', { relatedTarget: null }))
    await flushPromises()
    expect(isOpen()).toBe(false)

    wrapper.unmount()
  })

  it('supports click-to-toggle details and closes on outside click', async () => {
    const wrapper = mount(HelpTooltip, {
      attachTo: document.body,
      props: {
        content: 'click details',
        trigger: 'click',
      },
    })

    const trigger = wrapper.get('.group')

    expect(isOpen()).toBe(false)

    await trigger.trigger('click')
    await flushPromises()
    expect(isOpen()).toBe(true)
    expect(getTooltipElement().textContent).toContain('click details')

    const closeButton = getTooltipElement().querySelector('button[aria-label="Close"]')
    if (!(closeButton instanceof HTMLButtonElement)) {
      throw new Error('close button not found')
    }
    closeButton.click()
    await flushPromises()
    expect(isOpen()).toBe(false)

    await trigger.trigger('click')
    await flushPromises()
    expect(isOpen()).toBe(true)

    document.body.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    await flushPromises()
    expect(isOpen()).toBe(false)

    wrapper.unmount()
  })

  it('closes a click tooltip on Escape and when the trigger is clicked again', async () => {
    const wrapper = mount(HelpTooltip, {
      attachTo: document.body,
      props: { content: 'esc details', trigger: 'click' },
    })
    const trigger = wrapper.get('.group')

    await trigger.trigger('click')
    await flushPromises()
    expect(isOpen()).toBe(true)
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()
    expect(isOpen()).toBe(false)

    await trigger.trigger('click')
    await flushPromises()
    expect(isOpen()).toBe(true)
    await trigger.trigger('click')
    await flushPromises()
    expect(isOpen()).toBe(false)

    wrapper.unmount()
  })

  it('renders a button trigger with 44px coarse-pointer hit-area expansion in click mode', () => {
    const wrapper = mount(HelpTooltip, {
      attachTo: document.body,
      props: { content: 'touch details', trigger: 'click', ariaLabel: 'Help' },
    })

    const button = wrapper.get('button[type="button"]')
    expect(button.attributes('aria-label')).toBe('Help')
    expect(button.classes()).toContain('size-5')
    expect(button.classes()).toContain("[@media(pointer:coarse)]:after:absolute")
    expect(button.classes()).toContain("[@media(pointer:coarse)]:after:-inset-3")
    expect(button.classes()).toContain("[@media(pointer:coarse)]:after:content-['']")

    wrapper.unmount()
  })

  it('renders both default slot and named #content slot fallback without blanking out', async () => {
    const defaultWrapper = mount(HelpTooltip, {
      attachTo: document.body,
      props: { trigger: 'auto', ariaLabel: 'Default slot' },
      slots: { default: '<span class="text-highlighted">default body</span>' },
    })

    await defaultWrapper.get('.group').trigger('mouseenter')
    await flushPromises()
    expect(getTooltipElement().textContent?.trim()).toBe('default body')
    defaultWrapper.unmount()

    const namedWrapper = mount(HelpTooltip, {
      attachTo: document.body,
      props: { trigger: 'auto', ariaLabel: 'Named slot' },
      slots: { content: '<span class="text-highlighted">named content body</span>' },
    })

    await namedWrapper.get('.group').trigger('mouseenter')
    await flushPromises()
    expect(getTooltipElement().textContent?.trim()).toBe('named content body')
    namedWrapper.unmount()
  })

  it('defaults to auto trigger so touch/click pins it open and buffers mouse pointer hover by 300ms/200ms', async () => {
    vi.useFakeTimers()
    const wrapper = mount(HelpTooltip, {
      attachTo: document.body,
      props: { content: 'buffered details' },
    })

    // Default trigger is now 'auto': button with 44px coarse hit expansion is rendered.
    const btn = wrapper.get('button[data-hint-trigger]')
    expect(btn.classes()).toContain("[@media(pointer:coarse)]:after:-inset-3")

    // Mouse pointer hover opens after 300ms delay.
    const trigger = wrapper.get('.group')
    await trigger.trigger('pointerenter', { pointerType: 'mouse' })
    await trigger.trigger('mouseenter')
    vi.advanceTimersByTime(299)
    await flushPromises()
    expect(isOpen()).toBe(false)

    vi.advanceTimersByTime(1)
    await flushPromises()
    expect(isOpen()).toBe(true)

    // Pointer leaving starts a 200ms close buffer; moving into the tooltip cancels close.
    await trigger.trigger('pointerleave', { pointerType: 'mouse', relatedTarget: null })
    await trigger.trigger('mouseleave', { relatedTarget: null })
    vi.advanceTimersByTime(150)
    await flushPromises()
    expect(isOpen()).toBe(true)

    const tooltip = getTooltipElement()
    tooltip.dispatchEvent(new Event('pointerenter'))
    vi.advanceTimersByTime(300)
    await flushPromises()
    expect(isOpen()).toBe(true)

    // Leaving tooltip finally closes after 200ms.
    tooltip.dispatchEvent(Object.assign(new MouseEvent('pointerleave', { relatedTarget: null }), { pointerType: 'mouse' }))
    vi.advanceTimersByTime(200)
    await flushPromises()
    expect(isOpen()).toBe(false)

    // Click still pins it open on touch devices.
    await trigger.trigger('click')
    await flushPromises()
    expect(isOpen()).toBe(true)

    vi.useRealTimers()
    wrapper.unmount()
  })

  it('uses localized common.close aria-label when vue-i18n is installed', async () => {
    const i18n = createI18n({
      legacy: false,
      locale: 'zh',
      messages: { zh: { common: { close: '关闭', info: '信息' } } },
    })
    const wrapper = mount(HelpTooltip, {
      attachTo: document.body,
      props: { content: '详情', trigger: 'click' },
      global: { plugins: [i18n] },
    })

    await wrapper.get('.group').trigger('click')
    await flushPromises()
    expect(getTooltipElement().querySelector('button[aria-label="关闭"]')).not.toBeNull()
    wrapper.unmount()
  })

  it('registers zero document listeners while closed and shares a single capture click listener while open', async () => {
    const addSpy = vi.spyOn(document, 'addEventListener')
    const removeSpy = vi.spyOn(document, 'removeEventListener')
    const countCaptureClick = (spy: typeof addSpy) =>
      spy.mock.calls.filter(([type, , options]) => type === 'click' && options === true).length

    const w1 = mount(HelpTooltip, { attachTo: document.body, props: { content: 'one', trigger: 'click' } })
    const w2 = mount(HelpTooltip, { attachTo: document.body, props: { content: 'two', trigger: 'hover' } })

    // Mounting closed tooltips attaches zero global click/keydown listeners and defers mounting UPopover.
    expect(addSpy.mock.calls.filter(([type]) => type === 'click' || type === 'keydown')).toHaveLength(0)
    expect(w1.findComponent({ name: 'Popover' }).exists()).toBe(false)
    expect(w2.findComponent({ name: 'Popover' }).exists()).toBe(false)

    // Opening one attaches one shared capture click listener; opening a second concurrently does not duplicate it.
    await w1.get('.group').trigger('click')
    await flushPromises()
    expect(countCaptureClick(addSpy)).toBe(1)
    expect(countCaptureClick(removeSpy)).toBe(0)

    await w2.get('.group').trigger('mouseenter')
    await flushPromises()
    expect(countCaptureClick(addSpy)).toBe(1)
    expect(countCaptureClick(removeSpy)).toBe(0)

    // Closing both detaches the shared listener cleanly back to 0.
    await w2.get('.group').trigger('mouseleave')
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()
    expect(countCaptureClick(removeSpy)).toBe(1)

    w1.unmount()
    w2.unmount()
    vi.restoreAllMocks()
  })

  it('clamps wide bubbles with max-w-full and forwards configurable side placement', async () => {
    const wrapper = mount(HelpTooltip, {
      attachTo: document.body,
      props: { content: 'bottom details', side: 'bottom', widthClass: 'w-80' },
    })

    await wrapper.get('.group').trigger('click')
    await flushPromises()

    const tooltip = getTooltipElement()
    expect(tooltip.className).toContain('max-w-full')
    expect(tooltip.className).toContain('w-80')
    expect(wrapper.findComponent({ name: 'Popover' }).props('content')?.side).toBe('bottom')

    wrapper.unmount()
  })
})
