import { afterEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import ConfirmDialog from '../ConfirmDialog.vue'

enableAutoUnmount(afterEach)

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string) => key }),
}))

describe('ConfirmDialog', () => {
  afterEach(() => {
    document.body.innerHTML = ''
    document.body.classList.remove('modal-open')
  })

  it('focuses the cancel button by default in danger mode', async () => {
    const wrapper = mount(ConfirmDialog, {
      attachTo: document.body,
      props: {
        show: true,
        title: 'Delete key',
        message: 'This action cannot be undone.',
        danger: true,
      },
    })
    await flushPromises()

    const cancelBtn = document.body.querySelector<HTMLButtonElement>('[data-test="confirm-dialog-cancel"]')!
    expect(document.activeElement).toBe(cancelBtn)
    wrapper.unmount()
  })

  it('locks confirm, cancel, close button and Escape while loading', async () => {
    const wrapper = mount(ConfirmDialog, {
      attachTo: document.body,
      props: {
        show: true,
        title: 'Revoke key',
        message: 'Confirm revocation?',
        danger: true,
        loading: true,
      },
    })
    await flushPromises()

    const confirmBtn = document.body.querySelector<HTMLButtonElement>('[data-test="confirm-dialog-confirm"]')!
    const cancelBtn = document.body.querySelector<HTMLButtonElement>('[data-test="confirm-dialog-cancel"]')!
    const closeBtn = document.body.querySelector<HTMLButtonElement>('.base-dialog-header [data-slot="close"]')!

    expect(confirmBtn.disabled).toBe(true)
    expect(cancelBtn.disabled).toBe(true)
    expect(closeBtn.disabled).toBe(true)

    confirmBtn.click()
    cancelBtn.click()
    closeBtn.click()
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await flushPromises()

    expect(wrapper.emitted('confirm')).toBeUndefined()
    expect(wrapper.emitted('cancel')).toBeUndefined()

    await wrapper.setProps({ loading: false })
    await flushPromises()
    confirmBtn.click()
    expect(wrapper.emitted('confirm')).toHaveLength(1)
    wrapper.unmount()
  })
})
