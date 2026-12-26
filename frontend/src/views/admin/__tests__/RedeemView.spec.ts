import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'

import RedeemView from '../RedeemView.vue'
import { clearViewCache, getViewCache } from '@/utils/viewCache'

const { listRedeemCodes, generateRedeemCodes, getAllGroups, showSuccess, showError, showInfo, copyToClipboard } = vi.hoisted(() => ({
  listRedeemCodes: vi.fn(),
  generateRedeemCodes: vi.fn(),
  getAllGroups: vi.fn(),
  showSuccess: vi.fn(),
  showError: vi.fn(),
  showInfo: vi.fn(),
  copyToClipboard: vi.fn(),
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    redeem: {
      list: listRedeemCodes,
      generate: generateRedeemCodes,
      delete: vi.fn(),
      batchDelete: vi.fn(),
      batchUpdate: vi.fn(),
      exportCodes: vi.fn(),
    },
    groups: {
      getAll: getAllGroups,
    },
  },
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showSuccess, showError, showInfo }),
}))

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({ copyToClipboard }),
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
      class="redeem-filter-select"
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

function sampleResponse(codePrefix: string) {
  return {
    items: [
      {
        id: 1,
        code: `${codePrefix}****`,
        code_prefix: codePrefix,
        type: 'balance',
        value: 10,
        status: 'unused',
        used_by: null,
        used_at: null,
        created_at: '2026-01-01T00:00:00Z',
        expires_at: null,
      },
    ],
    total: 40,
    page: 1,
    page_size: 20,
    pages: 2,
  }
}

const BaseDialogStub = defineComponent({
  name: 'BaseDialog',
  props: ['show', 'title', 'help', 'closeButtonDisabled'],
  emits: ['close'],
  template: `
    <div v-if="show" data-test="base-dialog" :data-title="title" :data-help="help">
      <slot />
      <slot name="footer" />
    </div>
  `,
})

function mountView() {
  return mount(RedeemView, {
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
        BaseDialog: BaseDialogStub,
        ConfirmDialog: true,
        TotpStepUpDialog: true,
        GroupBadge: true,
        GroupOptionItem: true,
        Icon: true,
        Teleport: true,
      },
    },
  })
}

describe('admin RedeemView filter pagination reset and viewCache capture', () => {
  beforeEach(() => {
    localStorage.clear()
    clearViewCache()
    vi.clearAllMocks()
    getAllGroups.mockResolvedValue([])
    listRedeemCodes.mockResolvedValue(sampleResponse('DEFAULT1'))
  })

  it('resets pagination.page to 1 when type or status filter changes from page 2+', async () => {
    const wrapper = mountView()
    await flushPromises()
    expect(listRedeemCodes).toHaveBeenLastCalledWith(1, 20, expect.any(Object), expect.any(Object))

    const selects = wrapper.findAll('select.redeem-filter-select')
    expect(selects).toHaveLength(2)

    // Page 2 -> change type filter -> resets to page 1
    await wrapper.get('[data-testid="goto-page-2"]').trigger('click')
    await flushPromises()
    expect(listRedeemCodes).toHaveBeenLastCalledWith(2, 20, expect.any(Object), expect.any(Object))

    await selects[0]!.setValue('balance')
    await flushPromises()
    expect(listRedeemCodes).toHaveBeenLastCalledWith(
      1,
      20,
      expect.objectContaining({ type: 'balance' }),
      expect.any(Object),
    )

    // Page 2 -> change status filter -> resets to page 1
    await wrapper.get('[data-testid="goto-page-2"]').trigger('click')
    await flushPromises()
    expect(listRedeemCodes).toHaveBeenLastCalledWith(2, 20, expect.any(Object), expect.any(Object))

    await selects[1]!.setValue('used')
    await flushPromises()
    expect(listRedeemCodes).toHaveBeenLastCalledWith(
      1,
      20,
      expect.objectContaining({ type: 'balance', status: 'used' }),
      expect.any(Object),
    )
    wrapper.unmount()
  })

  it('captures wasDefaultQuery before await so non-default query never pollutes default viewCache', async () => {
    vi.useFakeTimers()
    try {
      let resolveFiltered!: (value: ReturnType<typeof sampleResponse>) => void
      const filteredPromise = new Promise<ReturnType<typeof sampleResponse>>((resolve) => {
        resolveFiltered = resolve
      })

      listRedeemCodes
        .mockResolvedValueOnce(sampleResponse('INITIAL0'))
        .mockReturnValueOnce(filteredPromise)

      const wrapper = mountView()
      await flushPromises()
      clearViewCache()

      // Trigger a debounced non-default search query ("FOO")
      const searchInput = wrapper.get('input')
      await searchInput.setValue('FOO')
      await vi.advanceTimersByTimeAsync(300)
      await flushPromises()
      expect(listRedeemCodes).toHaveBeenLastCalledWith(
        1,
        20,
        expect.objectContaining({ search: 'FOO' }),
        expect.any(Object),
      )

      // Clear search box while the "FOO" request is still in flight (before 300ms debounce aborts it).
      // State now looks like a default query, yet the in-flight response belongs to search="FOO".
      await searchInput.setValue('')
      resolveFiltered(sampleResponse('FILTERED'))
      await flushPromises()

      expect(getViewCache('admin:redeem:init')).toBeUndefined()
      wrapper.unmount()
    } finally {
      vi.useRealTimers()
    }
  })

  it('shows result dialog without amber warning banner and keeps Copy All immediately and repeatedly clickable', async () => {
    vi.useFakeTimers()
    try {
      copyToClipboard.mockResolvedValue(true)
      generateRedeemCodes.mockResolvedValue([
        {
          id: 99,
          code: 'PLAIN-CODE-1',
          type: 'balance',
          value: 10,
          status: 'unused',
          used_by: null,
          used_at: null,
          created_at: '2026-01-01T00:00:00Z',
          expires_at: null,
        },
      ])

      const wrapper = mountView()
      await flushPromises()

      await wrapper.get('[data-test="generate-open"]').trigger('click')
      await flushPromises()
      await wrapper.get('[data-test="generate-form"]').trigger('submit')
      await flushPromises()

      const dialog = wrapper.get('[data-test="base-dialog"][data-title="admin.redeem.generatedSuccessfully"]')
      expect(dialog.attributes('data-help')).toBe('admin.redeem.plaintextOnceOnly')
      expect(dialog.find('.bg-amber-50').exists()).toBe(false)
      expect(dialog.text()).not.toContain('admin.redeem.plaintextOnceOnly')

      // Immediately at t=0ms: Close is still guarded for 1s, while Copy All is immediately clickable.
      const copyBtn = dialog.get('[data-test="redeem-result-copy"]')
      const closeBtn = dialog.get('[data-test="redeem-result-close"]')
      expect(copyBtn.attributes('disabled')).toBeUndefined()
      expect(closeBtn.attributes('disabled')).toBeDefined()

      await copyBtn.trigger('click')
      await flushPromises()
      expect(copyToClipboard).toHaveBeenCalledTimes(1)
      expect(copyToClipboard).toHaveBeenLastCalledWith('PLAIN-CODE-1', 'admin.redeem.copied')
      // Even while copied visual feedback is active, Copy All remains clickable for repeat copy.
      expect(copyBtn.attributes('disabled')).toBeUndefined()

      await copyBtn.trigger('click')
      await flushPromises()
      expect(copyToClipboard).toHaveBeenCalledTimes(2)

      wrapper.unmount()
    } finally {
      vi.useRealTimers()
    }
  })
})
