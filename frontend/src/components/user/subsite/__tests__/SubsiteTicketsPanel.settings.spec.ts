import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import SubsiteTicketsPanel from '../SubsiteTicketsPanel.vue'

const { apiMock, showSuccessMock, showErrorMock } = vi.hoisted(() => ({
  apiMock: {
    listTickets: vi.fn(),
    getTicketSettings: vi.fn(),
    updateTicketSettings: vi.fn(),
  },
  showSuccessMock: vi.fn(),
  showErrorMock: vi.fn(),
}))

vi.mock('@/api/subsiteAdmin', () => ({
  subsiteAdminAPI: apiMock,
}))

vi.mock('vue-i18n', () => ({
  createI18n: () => ({
    global: {
      t: (key: string) => key,
      locale: { value: 'en' },
    },
  }),
  useI18n: () => ({
    t: (key: string, params?: Record<string, unknown>) =>
      params ? `${key}:${JSON.stringify(params)}` : key,
    te: () => true,
  }),
}))

vi.mock('@/stores', () => ({
  useAppStore: () => ({
    showSuccess: showSuccessMock,
    showError: showErrorMock,
  }),
}))

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({
    copyToClipboard: vi.fn(),
  }),
}))

vi.mock('@/composables/useTicketImageUpload', () => ({
  useTicketImageUpload: () => ({
    items: { value: [] },
    hasUploading: { value: false },
    hasErrored: { value: false },
    readyIds: { value: [] },
    discardAll: vi.fn(),
    resetAfterSubmit: vi.fn(),
    addFiles: vi.fn(),
    removeItem: vi.fn(),
    retryItem: vi.fn(),
  }),
}))

const stubs = {
  UButton: {
    props: ['label', 'disabled', 'loading', 'type'],
    emits: ['click'],
    template:
      '<button :type="type || \'button\'" :disabled="disabled || loading" @click="$emit(\'click\', $event)">{{ label }}<slot /></button>',
  },
  UFormField: {
    template: '<div><slot /></div>',
  },
  UInput: {
    props: ['modelValue', 'disabled'],
    emits: ['update:modelValue'],
    template:
      '<input :value="modelValue" :disabled="disabled" @input="$emit(\'update:modelValue\', $event.target.value)" />',
  },
  SearchInput: { template: '<div />' },
  Select: { template: '<div />' },
  DataTable: { template: '<div />' },
  Pagination: { template: '<div />' },
  BaseDialog: { template: '<div />' },
  ConfirmDialog: { template: '<div />' },
  SubsiteBatchBar: { template: '<div />' },
  TicketImageLightbox: { template: '<div />' },
  TicketImagePicker: { template: '<div />' },
  TicketMessageImage: { template: '<div />' },
}

describe('SubsiteTicketsPanel ticket settings guards', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    apiMock.listTickets.mockResolvedValue({ items: [], total: 0 })
  })

  it('disables saving when initial load fails and recovers cleanly on retry', async () => {
    apiMock.getTicketSettings
      .mockRejectedValueOnce(new Error('network down'))
      .mockResolvedValueOnce({
        min_balance: 5,
        daily_limit: 3,
        global_min_balance: 20,
        global_daily_limit: 1,
        effective_min_balance: 5,
        effective_daily_limit: 3,
      })

    const wrapper = mount(SubsiteTicketsPanel, {
      props: { visible: true, readOnly: false },
      global: { stubs },
    })
    await flushPromises()

    await wrapper.get('[data-testid="subsite-ticket-settings-toggle"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="subsite-ticket-settings-error"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="subsite-ticket-settings-save"]').attributes('disabled')).toBeDefined()

    await wrapper.get('[data-testid="subsite-ticket-settings-form"]').trigger('submit.prevent')
    await flushPromises()
    expect(apiMock.updateTicketSettings).not.toHaveBeenCalled()

    await wrapper.get('[data-testid="subsite-ticket-settings-retry"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="subsite-ticket-settings-error"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="subsite-ticket-settings-save"]').attributes('disabled')).toBeUndefined()
    expect((wrapper.get('[data-testid="subsite-ticket-min-balance-input"]').element as HTMLInputElement).value).toBe('5')
    expect((wrapper.get('[data-testid="subsite-ticket-daily-limit-input"]').element as HTMLInputElement).value).toBe('3')
    wrapper.unmount()
  })

  it('ignores a stale GET response resolving after a save', async () => {
    let resolveSlowGet!: (value: unknown) => void
    const slowGetPromise = new Promise((resolve) => {
      resolveSlowGet = resolve
    })
    apiMock.getTicketSettings
      .mockResolvedValueOnce({
        min_balance: 10,
        daily_limit: 2,
        global_min_balance: 20,
        global_daily_limit: 1,
        effective_min_balance: 10,
        effective_daily_limit: 2,
      })
      .mockReturnValueOnce(slowGetPromise)
    apiMock.updateTicketSettings.mockResolvedValue({
      min_balance: 0,
      daily_limit: 5,
      global_min_balance: 20,
      global_daily_limit: 1,
      effective_min_balance: 0,
      effective_daily_limit: 5,
    })

    const wrapper = mount(SubsiteTicketsPanel, {
      props: { visible: true, readOnly: false },
      global: { stubs },
    })
    await flushPromises()

    await wrapper.get('[data-testid="subsite-ticket-settings-toggle"]').trigger('click')
    await flushPromises()

    await wrapper.get('[data-testid="subsite-ticket-min-balance-input"]').setValue('0')
    await wrapper.get('[data-testid="subsite-ticket-daily-limit-input"]').setValue('5')
    await wrapper.get('[data-testid="subsite-ticket-settings-form"]').trigger('submit.prevent')
    await flushPromises()

    resolveSlowGet({
      min_balance: 99,
      daily_limit: 99,
      global_min_balance: 20,
      global_daily_limit: 1,
      effective_min_balance: 99,
      effective_daily_limit: 99,
    })
    await flushPromises()

    expect((wrapper.get('[data-testid="subsite-ticket-min-balance-input"]').element as HTMLInputElement).value).toBe('0')
    expect((wrapper.get('[data-testid="subsite-ticket-daily-limit-input"]').element as HTMLInputElement).value).toBe('5')
    wrapper.unmount()
  })
})
