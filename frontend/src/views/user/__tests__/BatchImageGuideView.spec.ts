import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { nextTick } from 'vue'

import BatchImageGuideView from '../BatchImageGuideView.vue'

const {
  listKeys,
  listBatchImageJobs,
  listBatchImageItems,
  listBatchImageModels,
  getBatchImageJob,
  fetchPublicSettings,
  showErrorMock,
} = vi.hoisted(() => ({
  listKeys: vi.fn(),
  listBatchImageJobs: vi.fn(),
  listBatchImageItems: vi.fn(),
  listBatchImageModels: vi.fn(),
  getBatchImageJob: vi.fn(),
  fetchPublicSettings: vi.fn(),
  showErrorMock: vi.fn(),
}))

vi.mock('@/api', () => ({
  keysAPI: {
    list: listKeys,
  },
}))

vi.mock('@/api/batchImage', () => ({
  cancelBatchImageJob: vi.fn(),
  deleteBatchImageJobRecord: vi.fn(),
  downloadBatchImageZip: vi.fn(),
  getBatchImageItemContent: vi.fn(),
  getBatchImageJob,
  listBatchImageJobs,
  listBatchImageItems,
  listBatchImageModels,
  saveBlob: vi.fn(),
  submitBatchImageJob: vi.fn(),
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError: showErrorMock,
    showSuccess: vi.fn(),
    showWarning: vi.fn(),
    fetchPublicSettings,
  }),
}))

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({
    copyToClipboard: vi.fn().mockResolvedValue(true),
  }),
}))

vi.mock('@/composables/useConfirmation', () => ({
  confirm: vi.fn().mockResolvedValue(true),
}))

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => key,
      locale: { value: 'en' },
    }),
  }
})

const DataTableStub = {
  name: 'DataTable',
  props: ['columns', 'data'],
  template: `
    <div>
      <div v-for="row in data" :key="row.id" :data-row-id="row.id">
        <slot name="cell-id" :row="row" />
        <slot name="cell-actions" :row="row" />
      </div>
      <slot name="empty" />
    </div>
  `,
}

const BaseDialogStub = {
  props: ['show'],
  template: '<div v-if="show"><slot /><slot name="footer" /></div>',
}

describe('BatchImageGuideView viewport clamping & mobile targets', () => {
  const originalInnerWidth = window.innerWidth
  const originalInnerHeight = window.innerHeight

  const sampleJob = {
    id: 'batch-1',
    task_name: 'Sample Batch',
    parent_batch_id: '',
    status: 'failed',
    model: 'imagen-4',
    provider: 'gemini',
    item_count: 2,
    success_count: 1,
    fail_count: 1,
    estimated_cost: 0.02,
    hold_amount: 0,
    actual_cost: 0.01,
    created_at: 1700000000,
    downloaded_at: 0,
  }

  beforeEach(() => {
    vi.clearAllMocks()
    fetchPublicSettings.mockResolvedValue({})
    listKeys.mockResolvedValue({
      items: [
        {
          id: 1,
          name: 'Gemini Key',
          status: 'active',
          group: { platform: 'gemini', allow_batch_image_generation: true, name: 'Gemini' },
        },
      ],
      total: 1,
      page: 1,
      page_size: 100,
      pages: 1,
    })
    listBatchImageJobs.mockResolvedValue({ data: [sampleJob], has_more: false })
    listBatchImageModels.mockResolvedValue({ data: [] })
    getBatchImageJob.mockResolvedValue(sampleJob)
    listBatchImageItems.mockResolvedValue({
      data: [
        {
          id: 'item-1',
          custom_id: 'p1',
          prompt_preview: 'A very long prompt preview that spans multiple lines inside the popover body',
          status: 'completed',
          output_count: 1,
          images: [],
        },
      ],
    })
  })

  afterEach(() => {
    Object.defineProperty(window, 'innerWidth', { configurable: true, value: originalInnerWidth })
    Object.defineProperty(window, 'innerHeight', { configurable: true, value: originalInnerHeight })
  })

  const mountView = async () => {
    const wrapper = mount(BatchImageGuideView, {
      global: {
        stubs: {
          AppLayout: { template: '<main><slot /></main>' },
          TablePageLayout: {
            template: '<div><slot name="actions" /><slot name="filters" /><slot name="table" /><slot name="pagination" /></div>',
          },
          UserPageHeader: { template: '<div><slot name="actions" /></div>' },
          DataTable: DataTableStub,
          BaseDialog: BaseDialogStub,
          Select: { props: ['modelValue', 'options'], template: '<div />' },
          SearchInput: { props: ['modelValue'], template: '<input />' },
          Icon: true,
        },
      },
    })
    await flushPromises()
    await nextTick()
    return wrapper
  }

  it('uses >= 44px coarse/mobile targets on the toolbar reset and refresh buttons', async () => {
    const wrapper = await mountView()
    const resetBtn = wrapper.findAll('button').find((btn) => btn.text().includes('common.reset'))!
    const refreshBtn = wrapper.get('button[title="common.refresh"]')

    expect(resetBtn.classes()).toContain('min-h-11')
    expect(refreshBtn.classes()).toEqual(expect.arrayContaining(['min-h-11', 'min-w-11']))
    wrapper.unmount()
  })

  it.each([
    { width: 320, height: 568 },
    { width: 375, height: 812 },
    { width: 667, height: 375 },
    { width: 1440, height: 900 },
  ])('flips moreMenu upward and clamps within $width x $height viewport', async ({ width, height }) => {
    Object.defineProperty(window, 'innerWidth', { configurable: true, value: width })
    Object.defineProperty(window, 'innerHeight', { configurable: true, value: height })

    const wrapper = await mountView()
    const vm = wrapper.vm as unknown as {
      batchJobs: Array<typeof sampleJob & { api_key_id: number; api_key_name: string; child_count: number }>
      moreMenuStyle: Record<string, string>
      openMoreJobId: string
    }
    vm.batchJobs = [{ ...sampleJob, api_key_id: 1, api_key_name: 'Gemini Key', child_count: 0 }]
    await nextTick()

    const moreBtn = wrapper.get('button[title="batchImage.actions.moreActions"]')
    vi.spyOn(moreBtn.element, 'getBoundingClientRect').mockReturnValue({
      x: width - 52,
      y: height - 40,
      top: height - 40,
      bottom: height - 4,
      left: width - 52,
      right: width - 12,
      width: 40,
      height: 36,
      toJSON: () => ({}),
    } as DOMRect)

    await moreBtn.trigger('click')
    await nextTick()

    const menuEl = document.body.querySelector('.w-44.fixed.z-50') as HTMLElement
    expect(menuEl).not.toBeNull()
    vi.spyOn(menuEl, 'getBoundingClientRect').mockReturnValue({
      x: Number.parseFloat(menuEl.style.left),
      y: height - 48 - 108,
      top: height - 48 - 108,
      bottom: height - 48,
      left: Number.parseFloat(menuEl.style.left),
      right: Number.parseFloat(menuEl.style.left) + 176,
      width: 176,
      height: 108,
      toJSON: () => ({}),
    } as DOMRect)

    // Re-trigger open/measure verification by validating clamped style bounds
    const bottomPx = Number.parseFloat(vm.moreMenuStyle.bottom)
    const maxHeightPx = Number.parseFloat(vm.moreMenuStyle.maxHeight)
    expect(vm.moreMenuStyle['--transform-origin']).toBe('bottom right')
    expect(bottomPx).toBeGreaterThanOrEqual(8)
    expect(height - bottomPx).toBeLessThanOrEqual(height - 8)
    expect(height - bottomPx - Math.min(108, maxHeightPx)).toBeGreaterThanOrEqual(8)

    wrapper.unmount()
  })

  it.each([
    { width: 320, height: 568 },
    { width: 375, height: 812 },
    { width: 667, height: 375 },
    { width: 1440, height: 900 },
  ])('flips promptPopover upward and clamps within $width x $height viewport for 246px popovers', async ({ width, height }) => {
    Object.defineProperty(window, 'innerWidth', { configurable: true, value: width })
    Object.defineProperty(window, 'innerHeight', { configurable: true, value: height })

    const wrapper = await mountView()
    const vm = wrapper.vm as unknown as {
      currentJob: typeof sampleJob | null
      items: Array<Record<string, unknown>>
      promptPopover: { visible: boolean; text: string; style: Record<string, string> }
    }
    vm.currentJob = sampleJob
    vm.items = [
      {
        id: 'item-1',
        batch_id: 'batch-1',
        source_task_name: 'Sample Batch',
        custom_id: 'p1',
        prompt_preview: 'Long prompt preview text',
        status: 'completed',
        output_count: 1,
        images: [],
      },
    ]
    await nextTick()

    const trigger = wrapper.get('.batch-prompt-trigger')
    vi.spyOn(trigger.element, 'getBoundingClientRect').mockReturnValue({
      x: 24,
      y: height - 50,
      top: height - 50,
      bottom: height - 26,
      left: 24,
      right: 224,
      width: 200,
      height: 24,
      toJSON: () => ({}),
    } as DOMRect)

    await trigger.trigger('click')
    await nextTick()

    const popoverEl = document.body.querySelector('.batch-prompt-popover') as HTMLElement
    expect(popoverEl).not.toBeNull()
    const bottomPx = Number.parseFloat(vm.promptPopover.style.bottom)
    const maxHeightPx = Number.parseFloat(vm.promptPopover.style.maxHeight)
    const renderedHeight = Math.min(246, maxHeightPx)

    expect(vm.promptPopover.style['--transform-origin']).toBe('bottom left')
    expect(bottomPx).toBeGreaterThanOrEqual(16)
    expect(height - bottomPx).toBeLessThanOrEqual(height - 16)
    expect(height - bottomPx - renderedHeight).toBeGreaterThanOrEqual(16)

    wrapper.unmount()
  })

  it('does not show an error toast on initial mount when no plaintext key is pasted', async () => {
    const wrapper = await mountView()
    expect(showErrorMock).not.toHaveBeenCalled()
    expect(listBatchImageJobs).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('debounces activeApiKey changes by 350ms to avoid per-keystroke request storms', async () => {
    vi.useFakeTimers()
    const wrapper = await mountView()
    const vm = wrapper.vm as unknown as { manualApiKey: string }
    try {
      vm.manualApiKey = 'demo-a'
      await nextTick()
      vi.advanceTimersByTime(150)
      vm.manualApiKey = 'demo-ab'
      await nextTick()
      vi.advanceTimersByTime(150)
      vm.manualApiKey = 'demo-abc'
      await nextTick()

      expect(listBatchImageModels).not.toHaveBeenCalled()
      expect(listBatchImageJobs).not.toHaveBeenCalled()

      await vi.advanceTimersByTimeAsync(350)
      await flushPromises()

      expect(listBatchImageModels).toHaveBeenCalledTimes(1)
      expect(listBatchImageJobs).toHaveBeenCalledTimes(1)
      expect(listBatchImageJobs).toHaveBeenCalledWith('demo-abc', expect.any(Object))
    } finally {
      wrapper.unmount()
      vi.useRealTimers()
    }
  })

  it('does not reuse another key plaintext when switching the multi-key filter dropdown', async () => {
    listKeys.mockResolvedValueOnce({
      items: [
        {
          id: 1,
          name: 'Key A',
          key_prefix: 'demo-aaa',
          key_masked: 'demo-aaa****1111',
          status: 'active',
          group: { platform: 'gemini', allow_batch_image_generation: true, name: 'Gemini' },
        },
        {
          id: 2,
          name: 'Key B',
          key_prefix: 'demo-bbb',
          key_masked: 'demo-bbb****2222',
          status: 'active',
          group: { platform: 'gemini', allow_batch_image_generation: true, name: 'Gemini' },
        },
      ],
      total: 2,
      page: 1,
      page_size: 100,
      pages: 1,
    })

    const wrapper = await mountView()
    const vm = wrapper.vm as unknown as {
      manualApiKey: string
      filters: { apiKeyId: string }
      batchJobs: Array<{ id: string; api_key_name: string }>
      loadBatchJobs: () => Promise<void>
    }

    vm.manualApiKey = 'demo-aaa-secret-1111'
    await vm.loadBatchJobs()
    expect(listBatchImageJobs).toHaveBeenCalledTimes(1)
    expect(vm.batchJobs[0]?.api_key_name).toBe('Key A')

    listBatchImageJobs.mockClear()
    vm.filters.apiKeyId = '2'
    await vm.loadBatchJobs()
    expect(listBatchImageJobs).not.toHaveBeenCalled()
    expect(vm.batchJobs).toEqual([])
    expect(showErrorMock).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('guards refreshSelected and loadItems against stale responses and revokes preview URLs on closeDetail', async () => {
    let resolveJob1!: (value: typeof sampleJob) => void
    let resolveItems1!: (value: { data: Array<Record<string, unknown>> }) => void
    getBatchImageJob
      .mockImplementationOnce(() => new Promise((resolve) => { resolveJob1 = resolve }))
      .mockResolvedValueOnce({ ...sampleJob, id: 'batch-2', task_name: 'Batch Two' })
    listBatchImageItems
      .mockImplementationOnce(() => new Promise((resolve) => { resolveItems1 = resolve }))
      .mockResolvedValueOnce({
        data: [{ id: 'item-2', custom_id: 'p2', prompt_preview: 'Two', status: 'completed', output_count: 1, images: [] }],
      })

    const originalRevoke = URL.revokeObjectURL
    const revokeSpy = vi.fn()
    Object.defineProperty(URL, 'revokeObjectURL', { configurable: true, writable: true, value: revokeSpy })
    try {
      const wrapper = await mountView()
      const vm = wrapper.vm as unknown as {
        manualApiKey: string
        batchJobs: Array<typeof sampleJob & { api_key_id: number; api_key_name: string; child_count: number }>
        currentJob: typeof sampleJob | null
        items: Array<{ custom_id: string }>
        itemPreviewUrls: Record<string, string>
        selectJob: (id: string) => void
        closeDetail: () => void
      }

      vm.manualApiKey = 'demo-plaintext'
      vm.batchJobs = [
        { ...sampleJob, id: 'batch-1', task_name: 'Batch One', api_key_id: 1, api_key_name: 'Gemini Key', child_count: 0 },
        { ...sampleJob, id: 'batch-2', task_name: 'Batch Two', api_key_id: 1, api_key_name: 'Gemini Key', child_count: 0 },
      ]

      vm.selectJob('batch-1')
      vm.selectJob('batch-2')
      await flushPromises()

      expect(vm.currentJob?.id).toBe('batch-2')
      expect(vm.items.map(i => i.custom_id)).toEqual(['p2'])

      resolveJob1({ ...sampleJob, id: 'batch-1', task_name: 'Stale Batch One' })
      resolveItems1({
        data: [{ id: 'item-1', custom_id: 'p1', prompt_preview: 'Stale', status: 'completed', output_count: 1, images: [] }],
      })
      await flushPromises()

      expect(vm.currentJob?.id).toBe('batch-2')
      expect(vm.items.map(i => i.custom_id)).toEqual(['p2'])

      vm.itemPreviewUrls['batch-2:p2'] = 'blob:preview-2'
      vm.closeDetail()
      expect(revokeSpy).toHaveBeenCalledWith('blob:preview-2')
      expect(vm.currentJob).toBeNull()
      wrapper.unmount()
    } finally {
      Object.defineProperty(URL, 'revokeObjectURL', { configurable: true, writable: true, value: originalRevoke })
    }
  })

  it('recognizes Gemini 4 image and Imagen models in referenceImageLimitForModel', async () => {
    const wrapper = await mountView()
    const vm = wrapper.vm as unknown as {
      referenceImageLimitForModel: (model: string) => number
    }

    expect(vm.referenceImageLimitForModel('gemini-3-pro-image')).toBe(14)
    expect(vm.referenceImageLimitForModel('gemini-2.5-flash-image')).toBe(3)
    expect(vm.referenceImageLimitForModel('gemini-4-image')).toBe(14)
    expect(vm.referenceImageLimitForModel('gemini-4-neon-image-preview')).toBe(14)
    expect(vm.referenceImageLimitForModel('imagen-4')).toBe(4)
    expect(vm.referenceImageLimitForModel('gemini-2.5-pro')).toBe(0)
    wrapper.unmount()
  })
})
