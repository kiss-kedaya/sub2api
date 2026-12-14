import { afterEach, describe, expect, it } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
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
})
