import { describe, expect, it, vi, beforeEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'

const apiMock = vi.hoisted(() => ({
  listAnnouncements: vi.fn(),
  createAnnouncement: vi.fn(),
  updateAnnouncement: vi.fn(),
  deleteAnnouncement: vi.fn(),
  batchUpdateAnnouncements: vi.fn(),
}))

const showSuccessMock = vi.hoisted(() => vi.fn())
const showErrorMock = vi.hoisted(() => vi.fn())

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string) => key,
    locale: { value: 'zh' },
  }),
}))

vi.mock('@/stores', () => ({
  useAppStore: () => ({
    showSuccess: showSuccessMock,
    showError: showErrorMock,
    showWarning: vi.fn(),
    showInfo: vi.fn(),
  }),
}))

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({
    copyToClipboard: vi.fn(),
  }),
}))

vi.mock('@/api/subsiteAdmin', () => ({
  subsiteAdminAPI: apiMock,
}))

import SubsiteAnnouncementsPanel from '../SubsiteAnnouncementsPanel.vue'

function mountPanel() {
  // Intentionally do NOT stub UInput / UTextarea so real @nuxt/ui v-model modifiers are tested.
  return mount(SubsiteAnnouncementsPanel, {
    global: {
      stubs: {
        BaseDialog: {
          props: ['show', 'title'],
          template: '<div v-if="show" data-testid="base-dialog"><slot /><slot name="footer" /></div>',
        },
        ConfirmDialog: { template: '<div />' },
        DataTable: {
          props: ['data'],
          template: '<div><slot name="empty" v-if="!data || !data.length" /></div>',
        },
        EmptyState: { template: '<div />' },
        Select: {
          props: ['modelValue', 'options'],
          emits: ['update:modelValue'],
          template: '<div />',
        },
        SubsiteBatchBar: { template: '<div />' },
        AdminRowAction: { template: '<button />' },
        Icon: { template: '<span />' },
      },
    },
  })
}

describe('SubsiteAnnouncementsPanel', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    apiMock.listAnnouncements.mockResolvedValue({ items: [] })
    apiMock.createAnnouncement.mockResolvedValue({ id: 1 })
    apiMock.updateAnnouncement.mockResolvedValue({ id: 1 })
  })

  it('preserves trailing blank line and caret position when editing line 1, trimming only on submit', async () => {
    const wrapper = mountPanel()
    await flushPromises()

    await wrapper.get('[data-testid="new-announcement-btn"]').trigger('click')
    await flushPromises()

    const titleEl = wrapper.get('[data-testid="announcement-title-input"]').element as HTMLInputElement
    const contentEl = wrapper.get('[data-testid="announcement-content-input"]').element as HTMLTextAreaElement

    // Enter title with trailing space (must not strip synchronously while typing)
    titleEl.value = '维护通知 '
    titleEl.dispatchEvent(new Event('input', { bubbles: true }))
    await flushPromises()
    expect(titleEl.value).toBe('维护通知 ')

    // Exact Issue #1001 repro: 2 lines + Enter leaving blank line 3
    contentEl.value = '第一行\n第二行\n'
    contentEl.dispatchEvent(new Event('input', { bubbles: true }))
    await flushPromises()
    expect(contentEl.value).toBe('第一行\n第二行\n')

    // Move caret to line 1 and insert text: trailing newline must stay intact and caret must stay on line 1
    contentEl.value = '第一行改\n第二行\n'
    contentEl.setSelectionRange(4, 4)
    contentEl.dispatchEvent(new Event('input', { bubbles: true }))
    await flushPromises()

    expect(contentEl.value).toBe('第一行改\n第二行\n')
    expect(contentEl.selectionStart).toBe(4)
    expect(contentEl.selectionEnd).toBe(4)

    // Submit trims leading/trailing whitespace before sending to API
    await wrapper.get('#subsite-announcement-form').trigger('submit')
    await flushPromises()

    expect(apiMock.createAnnouncement).toHaveBeenCalledWith(
      expect.objectContaining({
        title: '维护通知',
        content: '第一行改\n第二行',
      }),
    )
    wrapper.unmount()
  })

  it('disables save and blocks submit when title or content is whitespace-only', async () => {
    const wrapper = mountPanel()
    await flushPromises()

    await wrapper.get('[data-testid="new-announcement-btn"]').trigger('click')
    await flushPromises()

    const titleEl = wrapper.get('[data-testid="announcement-title-input"]').element as HTMLInputElement
    const contentEl = wrapper.get('[data-testid="announcement-content-input"]').element as HTMLTextAreaElement

    titleEl.value = '   '
    titleEl.dispatchEvent(new Event('input', { bubbles: true }))
    contentEl.value = '\n  \n'
    contentEl.dispatchEvent(new Event('input', { bubbles: true }))
    await flushPromises()

    expect((wrapper.get('[data-testid="announcement-save-btn"]').element as HTMLButtonElement).disabled).toBe(true)

    await wrapper.get('#subsite-announcement-form').trigger('submit')
    await flushPromises()
    expect(apiMock.createAnnouncement).not.toHaveBeenCalled()
    wrapper.unmount()
  })
})
