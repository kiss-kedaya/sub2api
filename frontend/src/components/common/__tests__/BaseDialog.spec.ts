import { afterEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { defineComponent, h, inject, nextTick, type Ref } from 'vue'
import { portalTargetInjectionKey } from '@nuxt/ui/composables/usePortal'
import BaseDialog from '../BaseDialog.vue'

enableAutoUnmount(afterEach)

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string) => key })
}))

describe('BaseDialog', () => {
  afterEach(() => {
    document.body.innerHTML = ''
    document.body.classList.remove('modal-open')
  })

  it('resets body scroll position when reopened', async () => {
    const wrapper = mount(BaseDialog, {
      attachTo: document.body,
      props: { show: false, title: 'Details' },
      slots: { default: '<div style="height: 2000px">content</div>' },
      global: { stubs: { Icon: true } }
    })

    await wrapper.setProps({ show: true })
    await nextTick()
    const body = document.body.querySelector<HTMLElement>('.base-dialog-body')
    expect(body).not.toBeNull()
    body!.scrollTop = 480

    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    await nextTick()

    expect(document.body.querySelector<HTMLElement>('.base-dialog-body')?.scrollTop).toBe(0)
    wrapper.unmount()
  })

  it('orders dialogs by opening time even when teleports mounted in the opposite order', async () => {
    const verification = mount(BaseDialog, { attachTo: document.body, props: { show: false, title: 'Verify' }, slots: { default: '<input aria-label="Code" />' } })
    const original = mount(BaseDialog, { attachTo: document.body, props: { show: true, title: 'Original' }, slots: { default: '<input aria-label="Original input" />' } })
    await flushPromises()
    await verification.setProps({ show: true })
    await flushPromises()
    const overlays = Array.from(document.body.querySelectorAll<HTMLElement>('.modal-overlay'))
    const top = overlays.find(overlay => overlay.textContent?.includes('Verify'))!
    const lower = overlays.find(overlay => overlay.textContent?.includes('Original'))!
    expect(Number(top.style.zIndex)).toBeGreaterThan(Number(lower.style.zIndex))
    expect(top.hasAttribute('inert')).toBe(false)
    expect(lower.hasAttribute('inert')).toBe(true)
    expect(lower.getAttribute('aria-hidden')).toBe('true')
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    expect(verification.emitted('close')).toHaveLength(1)
    expect(original.emitted('close')).toBeUndefined()
    await verification.setProps({ show: false })
    expect(document.body.classList.contains('modal-open')).toBe(true)
    expect(lower.hasAttribute('inert')).toBe(false)
    await original.setProps({ show: false })
    expect(document.body.classList.contains('modal-open')).toBe(false)
  })

  it('closes from the header close button', async () => {
    const wrapper = mount(BaseDialog, { attachTo: document.body, props: { show: true, title: 'Details' } })
    await flushPromises()
    const close = document.querySelector<HTMLButtonElement>('.base-dialog-header [data-slot="close"]')!
    // Nuxt UI's localized close label (English when no app locale is provided).
    expect(close.getAttribute('aria-label')).toBe('Close')
    expect(document.querySelector<HTMLElement>('.base-dialog-header')!.className).toContain('shrink-0')
    expect(close.className).toContain('justify-center')
    expect(close.className).toContain('max-sm:top-2.5')
    expect(close.className).toContain('max-sm:end-2.5')
    close.click()
    expect(wrapper.emitted('close')).toHaveLength(1)
  })

  it('lets an open menu or popover inside the dialog take Escape first', async () => {
    const wrapper = mount(BaseDialog, { attachTo: document.body, props: { show: true, title: 'Menu host' }, slots: { default: '<div data-dismissable-layer>menu</div>' } })
    await flushPromises()
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    expect(wrapper.emitted('close')).toBeUndefined()
    document.querySelector('[data-dismissable-layer]')!.remove()
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    expect(wrapper.emitted('close')).toHaveLength(1)
  })

  it('keeps the header close button visible but inert when closeButtonDisabled is set', async () => {
    const wrapper = mount(BaseDialog, {
      attachTo: document.body,
      props: { show: true, title: 'One-time receipt', closeButtonDisabled: true }
    })
    await flushPromises()
    const close = document.querySelector<HTMLButtonElement>('.base-dialog-header [data-slot="close"]')!
    expect(close.disabled).toBe(true)
    close.click()
    expect(wrapper.emitted('close')).toBeUndefined()
  })

  it('makes the overlay the portal target of Nuxt UI popovers opened inside it', async () => {
    let target: Ref<string | HTMLElement | boolean> | undefined
    const Probe = defineComponent({ setup() { target = inject(portalTargetInjectionKey); return () => h('span') } })
    mount(BaseDialog, { attachTo: document.body, props: { show: true, title: 'Host' }, slots: { default: Probe } })
    await flushPromises()
    expect(target?.value).toBe(document.querySelector('.modal-overlay [data-base-dialog-portal]'))
  })

  it('renders a Nuxt UI modal panel with title, description, body and footer', async () => {
    mount(BaseDialog, {
      attachTo: document.body,
      props: { show: true, title: 'New customer', description: 'Add a new customer' },
      slots: { default: '<p>body text</p>', footer: '<button>Create</button>' }
    })
    await flushPromises()
    const panel = document.querySelector<HTMLElement>('.base-dialog-panel')!
    expect(panel.getAttribute('role')).toBe('dialog')
    expect(panel.getAttribute('aria-modal')).toBe('true')
    expect(document.getElementById(panel.getAttribute('aria-labelledby')!)?.textContent).toBe('New customer')
    expect(panel.querySelector('[data-slot="description"]')?.textContent).toBe('Add a new customer')
    expect(panel.querySelector('.base-dialog-body')?.textContent).toBe('body text')
    expect(panel.querySelector('.base-dialog-footer button')?.textContent).toBe('Create')
  })

  it('closes from the veil only when closeOnClickOutside is set', async () => {
    const wrapper = mount(BaseDialog, { attachTo: document.body, props: { show: true, title: 'Veil' } })
    await flushPromises()
    const overlay = document.querySelector<HTMLElement>('.modal-overlay')!
    overlay.click()
    document.querySelector<HTMLElement>('.base-dialog-panel')!.click()
    expect(wrapper.emitted('close')).toBeUndefined()

    await wrapper.setProps({ closeOnClickOutside: true })
    document.querySelector<HTMLElement>('.base-dialog-panel')!.click()
    expect(wrapper.emitted('close')).toBeUndefined()
    overlay.click()
    expect(wrapper.emitted('close')).toHaveLength(1)
  })

  it('removes the layer after the panel has left', async () => {
    const wrapper = mount(BaseDialog, { attachTo: document.body, props: { show: true, title: 'Leaving' } })
    await flushPromises()
    await wrapper.setProps({ show: false })
    await flushPromises()
    expect(document.querySelector('.modal-overlay')).toBeNull()
    expect(document.body.classList.contains('modal-open')).toBe(false)
  })

  it('keeps keyboard focus within the top dialog', async () => {    mount(BaseDialog, { attachTo: document.body, props: { show: true, title: 'Verify', showCloseButton: false }, slots: { default: '<input aria-label="Code" /><button>Cancel</button>' } })
    await flushPromises()
    const input = document.querySelector<HTMLInputElement>('input')!
    const button = document.querySelector<HTMLButtonElement>('.base-dialog-body button')!
    button.focus()
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true }))
    expect(document.activeElement).toBe(input)
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', shiftKey: true, bubbles: true, cancelable: true }))
    expect(document.activeElement).toBe(button)
  })

  it('shows the restored-draft notice and emits discard-draft', async () => {
    const wrapper = mount(BaseDialog, {
      attachTo: document.body,
      props: { show: true, title: 'Draft', draftNotice: 'Restored' },
      slots: { default: '<input aria-label="Note" />' }
    })
    await flushPromises()

    const notice = document.body.querySelector<HTMLElement>('[data-test="dialog-draft-notice"]')
    expect(notice?.textContent).toContain('Restored')

    // Without a label the discard action is not rendered, so a generic dialog stays clean.
    expect(document.body.querySelector('[data-test="dialog-draft-discard"]')).toBeNull()

    await wrapper.setProps({ draftDiscardLabel: 'Discard' })
    await flushPromises()
    document.body.querySelector<HTMLElement>('[data-test="dialog-draft-discard"]')!.click()
    expect(wrapper.emitted('discard-draft')).toHaveLength(1)
    wrapper.unmount()
  })

  it('hides the restored-draft notice when no text is given', async () => {
    const wrapper = mount(BaseDialog, {
      attachTo: document.body,
      props: { show: true, title: 'Plain' },
      slots: { default: '<input aria-label="Note" />' }
    })
    await flushPromises()
    expect(document.body.querySelector('[data-test="dialog-draft-notice"]')).toBeNull()
    wrapper.unmount()
  })

  it('defaults to sheet mobileVariant and exposes center override plus scrolled header state', async () => {
    const wrapper = mount(BaseDialog, {
      attachTo: document.body,
      props: { show: true, title: 'Mobile Sheet' },
      slots: { default: '<div style="height: 2000px">long</div>' }
    })
    await flushPromises()

    const overlay = document.body.querySelector<HTMLElement>('.modal-overlay')!
    expect(overlay.getAttribute('data-mobile-variant')).toBe('sheet')
    expect(overlay.getAttribute('data-scrolled')).toBeNull()

    const body = document.body.querySelector<HTMLElement>('.base-dialog-body')!
    body.scrollTop = 48
    body.dispatchEvent(new Event('scroll'))
    await flushPromises()
    expect(overlay.getAttribute('data-scrolled')).toBe('true')

    await wrapper.setProps({ mobileVariant: 'center' })
    await flushPromises()
    expect(overlay.getAttribute('data-mobile-variant')).toBe('center')
    wrapper.unmount()
  })

  it('prioritizes [data-autofocus] and first body form input over the header close button', async () => {
    const formDialog = mount(BaseDialog, {
      attachTo: document.body,
      props: { show: true, title: 'Edit' },
      slots: { default: '<input id="first-field" /><button type="button">Action</button>' }
    })
    await flushPromises()
    expect(document.activeElement?.id).toBe('first-field')
    formDialog.unmount()

    const autoFocusDialog = mount(BaseDialog, {
      attachTo: document.body,
      props: { show: true, title: 'Confirm' },
      slots: {
        default: '<input id="hidden-field" style="display: none" /><input id="secondary-field" />',
        footer: '<button id="cancel-btn" data-autofocus>Cancel</button><button id="ok-btn">OK</button>'
      }
    })
    await flushPromises()
    expect(document.activeElement?.id).toBe('cancel-btn')
    autoFocusDialog.unmount()

    const skipHiddenDialog = mount(BaseDialog, {
      attachTo: document.body,
      props: { show: true, title: 'Skip hidden' },
      slots: {
        default: '<div hidden><input id="ancestor-hidden" /></div><input id="css-hidden" style="display: none" /><input id="visible-field" />'
      }
    })
    await flushPromises()
    expect(document.activeElement?.id).toBe('visible-field')
    skipHiddenDialog.unmount()
  })

  it('does not dismiss mobile sheet when touch gesture is cancelled', async () => {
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
      const wrapper = mount(BaseDialog, {
        attachTo: document.body,
        props: { show: true, title: 'Swipe cancel' }
      })
      await flushPromises()
      const header = document.body.querySelector<HTMLElement>('.base-dialog-header')!
      const makeTouchEvent = (type: string, y: number) =>
        Object.assign(new Event(type, { bubbles: true }), { touches: [{ clientX: 100, clientY: y }] })

      header.dispatchEvent(makeTouchEvent('touchstart', 10))
      header.dispatchEvent(makeTouchEvent('touchmove', 140))
      header.dispatchEvent(new Event('touchcancel', { bubbles: true }))
      await flushPromises()

      expect(wrapper.emitted('close')).toBeUndefined()
      wrapper.unmount()
    } finally {
      window.matchMedia = originalMatchMedia
    }
  })

  it('renders :help beside title without polluting aria-labelledby, skips [data-hint-trigger] on initial focus, and supports #title-extra', async () => {
    const wrapper = mount(BaseDialog, {
      attachTo: document.body,
      props: {
        show: true,
        title: 'Priority rules',
        help: 'Sorted by effective rate ascending.',
        helpWidthClass: 'w-72'
      },
      slots: {
        'title-extra': '<span data-test="title-badge">Beta</span>',
        default: '<p>Loading…</p>',
        footer: '<button id="primary-action" type="button">Apply</button>'
      }
    })
    await flushPromises()

    const panel = document.body.querySelector<HTMLElement>('.base-dialog-panel')!
    expect(document.getElementById(panel.getAttribute('aria-labelledby')!)?.textContent).toBe('Priority rules')
    expect(panel.querySelector('[data-test="title-badge"]')?.textContent).toBe('Beta')

    // Initial focus skips the header HelpTooltip trigger so the bubble never auto-opens on mount.
    expect(document.activeElement?.id).toBe('primary-action')
    expect(document.body.querySelector('[role="tooltip"]')).toBeNull()

    // Clicking the help trigger opens the bubble inside the dialog portal; Escape closes the bubble first.
    const hintBtn = panel.querySelector<HTMLButtonElement>('.base-dialog-header [data-hint-trigger]')!
    expect(hintBtn).not.toBeNull()
    hintBtn.click()
    await flushPromises()

    const tooltip = document.body.querySelector<HTMLElement>('[role="tooltip"]')
    expect(tooltip?.textContent).toContain('Sorted by effective rate ascending.')
    expect(tooltip?.className).toContain('w-72')
    expect(tooltip?.closest('[data-base-dialog-portal]')).not.toBeNull()

    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await flushPromises()
    expect(document.body.querySelector('[role="tooltip"]')).toBeNull()
    expect(wrapper.emitted('close')).toBeUndefined()

    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await flushPromises()
    expect(wrapper.emitted('close')).toHaveLength(1)
    wrapper.unmount()
  })

  it('ignores mobile sheet swipe gestures originating on header buttons or help triggers', async () => {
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
      const wrapper = mount(BaseDialog, {
        attachTo: document.body,
        props: { show: true, title: 'Sheet help', help: 'Header hint' }
      })
      await flushPromises()
      const hintBtn = document.body.querySelector<HTMLButtonElement>('.base-dialog-header [data-hint-trigger]')!
      const header = document.body.querySelector<HTMLElement>('.base-dialog-header')!
      const makeTouchEvent = (type: string, y: number) =>
        Object.assign(new Event(type, { bubbles: true }), { touches: [{ clientX: 100, clientY: y }] })

      hintBtn.dispatchEvent(makeTouchEvent('touchstart', 10))
      header.dispatchEvent(makeTouchEvent('touchmove', 140))
      header.dispatchEvent(new Event('touchend', { bubbles: true }))
      await flushPromises()

      expect(wrapper.emitted('close')).toBeUndefined()
      wrapper.unmount()
    } finally {
      window.matchMedia = originalMatchMedia
    }
  })
})
