import { afterEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import BaseDialog from '../BaseDialog.vue'

enableAutoUnmount(afterEach)
afterEach(() => {
  vi.unstubAllGlobals()
  document.body.innerHTML = ''
  document.body.classList.remove('modal-open')
})

const mountDialog = (props: Record<string, unknown>) =>
  mount(BaseDialog, {
    attachTo: document.body,
    props: { title: 'Edit user', ...props } as any,
    global: {
      stubs: {
        Icon: true
      }
    }
  })

describe('BaseDialog visual viewport (#9323)', () => {
  it('follows keyboard resize and viewport panning only while open', async () => {
    const viewport = Object.assign(new EventTarget(), {
      width: 393,
      height: 650,
      offsetTop: 0,
      offsetLeft: 0
    })
    const remove = vi.spyOn(viewport, 'removeEventListener')
    vi.stubGlobal('visualViewport', viewport)

    const wrapper = mountDialog({ show: false, zIndex: 70 })
    await wrapper.setProps({ show: true })
    await nextTick()

    const overlay = document.body.querySelector<HTMLElement>('.modal-overlay')!
    expect(overlay).not.toBeNull()
    expect(overlay.style.getPropertyValue('--dialog-viewport-height')).toBe('650px')
    expect(Number(overlay.style.zIndex)).toBeGreaterThanOrEqual(70)

    viewport.height = 320
    viewport.dispatchEvent(new Event('resize'))
    await nextTick()
    expect(overlay.style.getPropertyValue('--dialog-viewport-height')).toBe('320px')

    viewport.offsetTop = 80
    viewport.offsetLeft = 12
    viewport.dispatchEvent(new Event('scroll'))
    await nextTick()
    expect(overlay.style.getPropertyValue('--dialog-viewport-top')).toBe('80px')
    expect(overlay.style.getPropertyValue('--dialog-viewport-left')).toBe('12px')

    await wrapper.setProps({ show: false })
    await nextTick()
    expect(remove).toHaveBeenCalledWith('resize', expect.any(Function))
    expect(remove).toHaveBeenCalledWith('scroll', expect.any(Function))

    viewport.height = 650
    viewport.offsetTop = 0
    await wrapper.setProps({ show: true })
    await nextTick()
    expect(
      document.body
        .querySelector<HTMLElement>('.modal-overlay')!
        .style.getPropertyValue('--dialog-viewport-height')
    ).toBe('650px')

    remove.mockClear()
    wrapper.unmount()
    expect(remove).toHaveBeenCalledTimes(2)
  })

  it('uses CSS viewport sizing when VisualViewport is unavailable', async () => {
    vi.stubGlobal('visualViewport', undefined)
    const wrapper = mountDialog({ show: true })
    await nextTick()
    const overlay = document.body.querySelector<HTMLElement>('.modal-overlay')!
    expect(overlay).not.toBeNull()
    expect(overlay.style.getPropertyValue('--dialog-viewport-height')).toBe('')
    wrapper.unmount()
  })
})
