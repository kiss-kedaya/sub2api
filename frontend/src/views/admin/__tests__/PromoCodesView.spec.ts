import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'

import PromoCodesView from '../PromoCodesView.vue'

const { listPromoCodes, showSuccess, showError, showInfo } = vi.hoisted(() => ({
  listPromoCodes: vi.fn(),
  showSuccess: vi.fn(),
  showError: vi.fn(),
  showInfo: vi.fn(),
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    promo: {
      list: listPromoCodes,
      create: vi.fn(),
      update: vi.fn(),
      delete: vi.fn(),
      getUsages: vi.fn(),
    },
  },
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showSuccess, showError, showInfo }),
}))

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({ copyToClipboard: vi.fn() }),
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({ t: (key: string) => key }),
  }
})

const SelectStub = defineComponent({
  props: ['modelValue', 'options'],
  emits: ['update:modelValue', 'change'],
  template: `
    <select
      data-testid="promo-status-select"
      :value="modelValue ?? ''"
      @change="$emit('update:modelValue', $event.target.value); $emit('change', $event.target.value)"
    >
      <option v-for="option in options || []" :key="String(option.value ?? '')" :value="option.value ?? ''">
        {{ option.label }}
      </option>
    </select>
  `,
})

const PaginationStub = defineComponent({
  emits: ['update:page', 'update:pageSize'],
  template: '<button data-testid="goto-page-2" @click="$emit(\'update:page\', 2)">p2</button>',
})

describe('admin PromoCodesView filter pagination reset', () => {
  beforeEach(() => {
    localStorage.clear()
    vi.clearAllMocks()
    listPromoCodes.mockResolvedValue({
      items: [
        {
          id: 1,
          code: 'WELCOME10',
          bonus_amount: 10,
          max_uses: 100,
          used_count: 1,
          status: 'active',
          expires_at: null,
          notes: '',
          created_at: '2026-01-01T00:00:00Z',
        },
      ],
      total: 40,
      page: 1,
      page_size: 20,
      pages: 2,
    })
  })

  it('resets pagination.page to 1 when status filter changes from page 2+', async () => {
    const wrapper = mount(PromoCodesView, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          TablePageLayout: {
            template: '<div><slot name="filters" /><slot name="table" /><slot name="pagination" /></div>',
          },
          AdminPageHeader: { template: '<div><slot name="actions" /></div>' },
          PageToolbar: { template: '<div><slot name="left" /><slot name="right" /></div>' },
          DataTable: true,
          Pagination: PaginationStub,
          Select: SelectStub,
          BaseDialog: true,
          ConfirmDialog: true,
          TotpStepUpDialog: true,
          Icon: true,
          Teleport: true,
        },
      },
    })
    await flushPromises()
    expect(listPromoCodes).toHaveBeenLastCalledWith(1, 20, expect.any(Object), expect.any(Object))

    await wrapper.get('[data-testid="goto-page-2"]').trigger('click')
    await flushPromises()
    expect(listPromoCodes).toHaveBeenLastCalledWith(2, 20, expect.any(Object), expect.any(Object))

    await wrapper.get('[data-testid="promo-status-select"]').setValue('disabled')
    await flushPromises()
    expect(listPromoCodes).toHaveBeenLastCalledWith(
      1,
      20,
      expect.objectContaining({ status: 'disabled' }),
      expect.any(Object),
    )
    wrapper.unmount()
  })
})
