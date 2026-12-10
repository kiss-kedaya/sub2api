import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import OpsErrorDetailsModal from '../OpsErrorDetailsModal.vue'

const opsApiMocks = vi.hoisted(() => ({
  listRequestErrors: vi.fn(),
  listUpstreamErrors: vi.fn(),
}))

vi.mock('@/api/admin/ops', () => ({
  opsAPI: opsApiMocks,
}))

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => key,
    }),
  }
})

const BaseDialogStub = {
  props: ['show', 'title'],
  emits: ['close'],
  template: '<div v-if="show"><slot /></div>',
}

const SelectStub = {
  props: ['modelValue', 'options'],
  emits: ['update:modelValue'],
  template: '<div />',
}

const OpsErrorLogTableStub = {
  props: ['rows', 'total'],
  template: '<div data-testid="ops-error-log-table-stub">{{ total }}</div>',
}

describe('OpsErrorDetailsModal client_request_id & upstream_request_id filters', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    opsApiMocks.listRequestErrors.mockReset()
    opsApiMocks.listUpstreamErrors.mockReset()
    opsApiMocks.listRequestErrors.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 10, pages: 0 })
    opsApiMocks.listUpstreamErrors.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 10, pages: 0 })
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('initializes from client_request_id & upstream_request_id props and sends them to API', async () => {
    const wrapper = mount(OpsErrorDetailsModal, {
      props: {
        show: true,
        timeRange: '24h',
        errorType: 'request',
        initialClientRequestId: 'cli-corr-001',
        initialUpstreamRequestId: 'demo-upstream-alpha-8801',
      },
      global: {
        stubs: {
          BaseDialog: BaseDialogStub,
          Select: SelectStub,
          OpsErrorLogTable: OpsErrorLogTableStub,
        },
      },
    })
    await flushPromises()

    expect(opsApiMocks.listRequestErrors).toHaveBeenCalledWith(
      expect.objectContaining({
        client_request_id: 'cli-corr-001',
        upstream_request_id: 'demo-upstream-alpha-8801',
      }),
    )

    const upstreamInput = wrapper.get('[data-testid="ops-errors-upstream-request-id-filter"]')
    await upstreamInput.setValue('demo-upstream-beta-9902')
    vi.advanceTimersByTime(400)
    await flushPromises()

    expect(wrapper.emitted('update:upstreamRequestId')?.at(-1)).toEqual(['demo-upstream-beta-9902'])
    expect(opsApiMocks.listRequestErrors).toHaveBeenLastCalledWith(
      expect.objectContaining({
        client_request_id: 'cli-corr-001',
        upstream_request_id: 'demo-upstream-beta-9902',
      }),
    )

    wrapper.unmount()
  })
})
