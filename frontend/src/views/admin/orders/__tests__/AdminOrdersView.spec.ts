import { flushPromises, mount } from '@vue/test-utils'
import { reactive } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import AdminOrdersView from '../AdminOrdersView.vue'

const { apiMock, showSuccessMock, showErrorMock, mockRoute } = vi.hoisted(() => ({
  apiMock: {
    getOrders: vi.fn(),
    getOrder: vi.fn(),
    cancelOrder: vi.fn(),
    retryRecharge: vi.fn(),
    refundOrder: vi.fn(),
    rejectRefund: vi.fn(),
    queryRefund: vi.fn(),
  },
  showSuccessMock: vi.fn(),
  showErrorMock: vi.fn(),
  mockRoute: { query: {} as Record<string, string | string[] | undefined> },
}))

vi.mock('vue-router', () => ({
  useRoute: () => mockRoute,
}))

vi.mock('vue-i18n', () => ({
  createI18n: () => ({
    global: {
      t: (key: string) => key,
      te: () => false,
      locale: { value: 'en' },
    },
  }),
  useI18n: () => ({
    t: (key: string, fallback?: string) => (typeof fallback === 'string' && fallback !== key ? key : key),
  }),
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showSuccess: showSuccessMock,
    showError: showErrorMock,
  }),
}))

vi.mock('@/api/admin/payment', () => ({
  default: apiMock,
  adminPaymentAPI: apiMock,
}))

vi.mock('@/composables/useStepUp', () => ({
  useStepUp: () => ({
    visible: { value: false },
    run: <T>(fn: () => Promise<T>) => fn(),
  }),
  isStepUpCancelled: (err: unknown) => (err as { code?: string })?.code === 'STEP_UP_CANCELLED',
  isStepUpBlocked: () => false,
  stepUpBlockReason: () => '',
}))

const sampleOrders = [
  {
    id: 51000,
    user_id: 910002,
    amount: 25,
    pay_amount: 25,
    currency: 'USD',
    fee_rate: 2.5,
    payment_type: 'stripe',
    out_trade_no: 'LOCAL-DEMO-20260918-000',
    status: 'REFUND_REQUESTED',
    order_type: 'balance',
    created_at: '2026-10-01T00:00:00Z',
    expires_at: '2026-10-01T00:30:00Z',
    refund_amount: 10,
    settled_refund_amount: 0,
    refund_requested_at: '2026-10-02T00:00:00Z',
    refund_requested_by: 'subsite_owner:101',
    refund_request_reason: 'Customer requested partial refund',
  },
]

function mountView() {
  return mount(AdminOrdersView, {
    global: {
      stubs: {
        AppLayout: { template: '<div><slot /></div>' },
        AdminPageHeader: { props: ['title'], template: '<h1>{{ title }}</h1>' },
        PageToolbar: { template: '<div><slot name="left" /><slot name="right" /></div>' },
        Pagination: { template: '<div />' },
        Select: {
          props: ['modelValue', 'options'],
          emits: ['update:modelValue', 'change'],
          template: '<div class="select-stub" />',
        },
        AdminRowAction: {
          props: ['label'],
          emits: ['click'],
          template: '<button type="button" @click="$emit(\'click\')">{{ label }}</button>',
        },
        OrderTable: {
          props: ['orders', 'loading', 'showUser'],
          template: `
            <div data-testid="admin-order-table">
              <div v-for="row in orders" :key="row.id" :data-testid="'admin-order-row-' + row.id">
                <slot name="actions" :row="row" />
              </div>
            </div>
          `,
        },
        BaseDialog: {
          props: ['show', 'title'],
          emits: ['close'],
          template: '<div v-if="show" data-testid="base-dialog"><h3>{{ title }}</h3><slot /><slot name="footer" /></div>',
        },
        AdminRefundDialog: {
          props: ['show', 'order', 'submitting'],
          emits: ['confirm', 'cancel'],
          template: `
            <div v-if="show" data-testid="admin-refund-dialog-stub">
              <button data-testid="confirm-approve-stub" @click="$emit('confirm', { amount: 10, reason: 'Approved', deduct_balance: true, force: false })">approve</button>
            </div>
          `,
        },
        TotpStepUpDialog: { template: '<div />' },
      },
    },
  })
}

describe('AdminOrdersView (Channel C Approve & Reject)', () => {
  const reactiveQuery = reactive<Record<string, string | string[] | undefined>>({})
  mockRoute.query = reactiveQuery

  beforeEach(() => {
    vi.clearAllMocks()
    for (const key of Object.keys(reactiveQuery)) {
      delete reactiveQuery[key]
    }
    apiMock.getOrders.mockResolvedValue({
      data: {
        items: sampleOrders,
        total: sampleOrders.length,
        page: 1,
        page_size: 20,
      },
    })
    apiMock.getOrder.mockResolvedValue({
      data: {
        order: sampleOrders[0],
        auditLogs: [],
      },
    })
    apiMock.refundOrder.mockResolvedValue({ data: { success: true } })
    apiMock.rejectRefund.mockResolvedValue({ data: { order_id: 51000, restored_status: 'COMPLETED', restored_refund_amount: 0, rejected_at: '2026-10-02T01:00:00Z', reason: 'Outside refund window' } })
  })

  afterEach(() => {
    vi.clearAllMocks()
  })

  it('approves and rejects REFUND_REQUESTED orders and formats non-numeric refund_requested_by without #', async () => {
    const wrapper = mountView()
    await flushPromises()

    expect(wrapper.find('[data-testid="approve-refund-order-51000"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="reject-refund-order-51000"]').exists()).toBe(true)

    // Detail dialog omits redundant '#' prefix for 'subsite_owner:101'
    await wrapper.get('[data-testid="admin-order-row-51000"] button').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('subsite_owner:101')
    expect(wrapper.text()).not.toContain('#subsite_owner:101')

    // Reject from detail dialog -> requires reason -> STEP_UP_CANCELLED silent -> retry succeeds
    apiMock.rejectRefund
      .mockRejectedValueOnce({ code: 'STEP_UP_CANCELLED' })
      .mockResolvedValueOnce({ data: { order_id: 51000, restored_status: 'COMPLETED', restored_refund_amount: 0, rejected_at: '2026-10-02T01:00:00Z', reason: 'Outside refund window' } })

    await wrapper.get('[data-testid="detail-reject-refund-btn"]').trigger('click')
    expect(wrapper.find('[data-testid="admin-reject-refund-dialog"]').exists()).toBe(true)
    expect((wrapper.get('[data-testid="confirm-reject-refund-btn"]').element as HTMLButtonElement).disabled).toBe(true)

    await wrapper.get('[data-testid="reject-refund-reason-input"]').setValue('Outside refund window')
    expect((wrapper.get('[data-testid="confirm-reject-refund-btn"]').element as HTMLButtonElement).disabled).toBe(false)

    await wrapper.get('#reject-refund-form').trigger('submit')
    await flushPromises()
    expect(showErrorMock).not.toHaveBeenCalled()

    await wrapper.get('#reject-refund-form').trigger('submit')
    await flushPromises()
    expect(apiMock.rejectRefund).toHaveBeenLastCalledWith(51000, { reason: 'Outside refund window' })
    expect(showSuccessMock).toHaveBeenCalledWith('payment.admin.rejectRefundSuccess')

    // Approve button opens AdminRefundDialog and invokes refundOrder
    await wrapper.get('[data-testid="approve-refund-order-51000"]').trigger('click')
    await wrapper.get('[data-testid="confirm-approve-stub"]').trigger('click')
    await flushPromises()
    expect(apiMock.refundOrder).toHaveBeenCalledWith(51000, {
      amount: 10,
      reason: 'Approved',
      deduct_balance: true,
      force: false,
    })
    wrapper.unmount()
  })

  it('initializes and watches route.query.search to filter orders', async () => {
    reactiveQuery.search = 'alice@example.com'
    const wrapper = mountView()
    await flushPromises()

    expect(apiMock.getOrders).toHaveBeenCalledWith(
      expect.objectContaining({
        page: 1,
        keyword: 'alice@example.com',
      }),
    )

    apiMock.getOrders.mockClear()
    reactiveQuery.search = 'bob@example.com'
    await flushPromises()

    expect(apiMock.getOrders).toHaveBeenCalledWith(
      expect.objectContaining({
        page: 1,
        keyword: 'bob@example.com',
      }),
    )
    wrapper.unmount()
  })

  it('ignores stale getOrder detail response after closing detail and opening refund for another order', async () => {
    const orderA = { ...sampleOrders[0], id: 51000, out_trade_no: 'ORDER-A' }
    const orderB = { ...sampleOrders[0], id: 51001, out_trade_no: 'ORDER-B' }
    let resolveOrderA!: (value: unknown) => void
    apiMock.getOrders.mockResolvedValue({
      data: { items: [orderA, orderB], total: 2, page: 1, page_size: 20 },
    })
    apiMock.getOrder.mockReturnValueOnce(
      new Promise((resolve) => {
        resolveOrderA = resolve
      }),
    )

    const wrapper = mountView()
    await flushPromises()

    await wrapper.get('[data-testid="admin-order-row-51000"] button').trigger('click')
    const vm = wrapper.vm as unknown as {
      closeDetailDialog: () => void
      selectedOrder: { id: number } | null
    }
    vm.closeDetailDialog()
    await wrapper.get('[data-testid="approve-refund-order-51001"]').trigger('click')
    expect(vm.selectedOrder?.id).toBe(51001)

    resolveOrderA({ data: { order: { ...orderA, out_trade_no: 'ORDER-A-FRESH' }, auditLogs: [] } })
    await flushPromises()

    expect(vm.selectedOrder?.id).toBe(51001)
    await wrapper.get('[data-testid="confirm-approve-stub"]').trigger('click')
    await flushPromises()
    expect(apiMock.refundOrder).toHaveBeenCalledWith(51001, expect.any(Object))
    wrapper.unmount()
  })

  it('resets page to 1 on filter or debounced search and cancels pending debounce on unmount or route search', async () => {
    vi.useFakeTimers()
    try {
      const wrapper = mountView()
      await flushPromises()

      const vm = wrapper.vm as unknown as {
        orderPagination: { page: number }
        handleFilterChange: () => void
        debounceLoadOrders: () => void
      }

      vm.orderPagination.page = 3
      apiMock.getOrders.mockClear()
      vm.handleFilterChange()
      await flushPromises()
      expect(apiMock.getOrders).toHaveBeenCalledWith(expect.objectContaining({ page: 1 }))

      vm.orderPagination.page = 4
      apiMock.getOrders.mockClear()
      vm.debounceLoadOrders()
      vi.advanceTimersByTime(300)
      await flushPromises()
      expect(apiMock.getOrders).toHaveBeenCalledWith(expect.objectContaining({ page: 1 }))

      apiMock.getOrders.mockClear()
      vm.debounceLoadOrders()
      reactiveQuery.search = 'route-wins'
      await flushPromises()
      vi.advanceTimersByTime(300)
      await flushPromises()
      expect(apiMock.getOrders).toHaveBeenCalledTimes(1)
      expect(apiMock.getOrders).toHaveBeenCalledWith(expect.objectContaining({ page: 1, keyword: 'route-wins' }))

      apiMock.getOrders.mockClear()
      vm.debounceLoadOrders()
      wrapper.unmount()
      vi.advanceTimersByTime(300)
      await flushPromises()
      expect(apiMock.getOrders).not.toHaveBeenCalled()
    } finally {
      vi.useRealTimers()
    }
  })
})
