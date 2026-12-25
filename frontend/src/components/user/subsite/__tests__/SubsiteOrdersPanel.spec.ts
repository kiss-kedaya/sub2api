import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import SubsiteOrdersPanel from '../SubsiteOrdersPanel.vue'

const {
  apiMock,
  saveAsMock,
  showSuccessMock,
  showErrorMock,
  showInfoMock,
  copyToClipboardMock,
} = vi.hoisted(() => ({
  apiMock: {
    listOrders: vi.fn(),
    getOrder: vi.fn(),
    requestOrderRefund: vi.fn(),
    getUser: vi.fn(),
  },
  saveAsMock: vi.fn(),
  showSuccessMock: vi.fn(),
  showErrorMock: vi.fn(),
  showInfoMock: vi.fn(),
  copyToClipboardMock: vi.fn(),
}))

vi.mock('@/utils/downloadBlob', () => ({
  downloadBlob: (...args: unknown[]) => saveAsMock(...args),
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
    t: (key: string, params?: Record<string, unknown>) =>
      params && Object.keys(params).length > 0 ? `${key}:${JSON.stringify(params)}` : key,
    te: (key: string) =>
      key.startsWith('subsiteAdmin.errors.') ||
      key.startsWith('payment.errors.') ||
      key.startsWith('payment.methods.') ||
      key.startsWith('subsiteAdmin.finance.orderAuditActions.'),
    locale: { value: 'en' },
  }),
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showSuccess: showSuccessMock,
    showError: showErrorMock,
    showInfo: showInfoMock,
  }),
}))

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({
    copyToClipboard: copyToClipboardMock,
  }),
}))

vi.mock('@/api/subsiteAdmin', () => ({
  subsiteAdminAPI: apiMock,
}))

const sampleOrders = [
  {
    id: 701,
    out_trade_no: 'SUB-DEMO-2026-001',
    user_id: 910001,
    user_email: 'sub-user-1@example.test',
    order_type: 'balance',
    amount: 14,
    pay_amount: 100,
    fee_rate: 0,
    currency: 'CNY',
    payment_type: 'alipay',
    status: 'COMPLETED',
    created_at: '2026-10-01T00:00:00Z',
    expires_at: '2026-10-01T00:30:00Z',
    refund_amount: 0,
    settled_refund_amount: 0,
    subsite_commission_reversed: 0,
  },
  {
    id: 702,
    out_trade_no: 'SUB-DEMO-2026-002',
    user_id: 910002,
    user_email: 'sub-user-2@example.test',
    order_type: 'balance',
    amount: 25,
    pay_amount: 25,
    fee_rate: 2.5,
    currency: 'USD',
    payment_type: 'stripe',
    status: 'REFUND_REQUESTED',
    refund_amount: 10,
    settled_refund_amount: 0,
    refund_decision: 'pending',
    refund_requested_at: '2026-10-02T00:00:00Z',
    refund_requested_by: 'subsite_owner',
    refund_request_reason: 'Duplicate top-up',
    created_at: '2026-10-01T00:00:00Z',
    expires_at: '2026-10-01T00:30:00Z',
    subsite_commission_reversed: 0,
  },
  {
    id: 703,
    out_trade_no: 'SUB-DEMO-2026-003',
    user_id: 910001,
    user_email: 'sub-user-1@example.test',
    order_type: 'balance',
    amount: 28,
    pay_amount: 200,
    fee_rate: 0,
    currency: 'CNY',
    payment_type: 'wxpay',
    status: 'PARTIALLY_REFUNDED',
    refund_amount: 8,
    settled_refund_amount: 8,
    refund_decision: 'rejected',
    refund_rejected_at: '2026-10-03T00:00:00Z',
    refund_reject_reason: 'Insufficient customer balance',
    created_at: '2026-10-01T00:00:00Z',
    expires_at: '2026-10-01T00:30:00Z',
    subsite_commission_reversed: 1.6,
  },
  {
    id: 704,
    out_trade_no: 'SUB-DEMO-2026-004',
    user_id: 910001,
    user_email: 'sub-user-1@example.test',
    order_type: 'balance',
    amount: 15,
    pay_amount: 15,
    fee_rate: 0,
    currency: 'USD',
    payment_type: 'stripe',
    status: 'REFUND_PENDING',
    refund_amount: 15,
    settled_refund_amount: 0,
    refund_reason: 'Gateway async refund',
    created_at: '2026-10-01T00:00:00Z',
    expires_at: '2026-10-01T00:30:00Z',
    subsite_commission_reversed: 0,
  },
  {
    id: 705,
    out_trade_no: 'SUB-DEMO-2026-005',
    user_id: 910002,
    user_email: 'sub-user-2@example.test',
    order_type: 'balance',
    amount: 7,
    pay_amount: 50,
    fee_rate: 0,
    currency: 'CNY',
    payment_type: 'epusdt',
    status: 'REFUND_FAILED',
    refund_amount: 0,
    failed_reason: 'Upstream timeout',
    created_at: '2026-10-01T00:00:00Z',
    expires_at: '2026-10-01T00:30:00Z',
    subsite_commission_reversed: 0,
  },
]

function mountPanel(readOnly = false) {
  return mount(SubsiteOrdersPanel, {
    props: { readOnly },
    global: {
      stubs: {
        BaseDialog: {
          props: ['show', 'title', 'help'],
          emits: ['close'],
          template: '<div v-if="show" data-testid="base-dialog"><h3>{{ title }}</h3><span v-if="help" data-testid="base-dialog-help">{{ help }}</span><slot /><slot name="footer" /></div>',
        },
        Select: {
          props: ['modelValue', 'options'],
          emits: ['update:modelValue'],
          template: '<div class="select-stub" />',
        },
        SearchInput: {
          props: ['modelValue', 'placeholder'],
          emits: ['update:modelValue', 'search'],
          template: '<input class="search-stub" :value="modelValue" @input="$emit(\'update:modelValue\', $event.target.value); $emit(\'search\', $event.target.value)" />',
        },
        DataTable: {
          props: ['columns', 'data', 'loading', 'rowKey', 'stickyActionsColumn'],
          template: `
            <div data-testid="orders-table-stub">
              <div v-if="!data || data.length === 0" data-testid="orders-empty-slot"><slot name="empty" /></div>
              <div v-for="row in data" :key="row.id" :data-testid="'order-row-' + row.id">
                <slot name="cell-id" :row="row" />
                <slot name="cell-out_trade_no" :row="row" />
                <slot name="cell-user" :row="row" />
                <slot name="cell-amount" :row="row" />
                <slot name="cell-subsite_commission_reversed" :row="row" />
                <slot name="cell-pay_amount" :row="row" />
                <slot name="cell-payment_type" :row="row" />
                <slot name="cell-status" :row="row" />
                <slot name="cell-actions" :row="row" />
              </div>
            </div>
          `,
        },
        Pagination: {
          props: ['page', 'total', 'pageSize'],
          template: '<div data-testid="orders-pagination-stub" />',
        },
        EmptyState: {
          props: ['title'],
          template: '<div data-testid="empty-state-stub">{{ title }}<slot name="action" /></div>',
        },
      },
    },
  })
}

describe('SubsiteOrdersPanel (Channel C Request-Only)', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    apiMock.listOrders.mockResolvedValue({
      items: sampleOrders,
      total: sampleOrders.length,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    apiMock.getOrder.mockImplementation(async (id: number) => ({
      order: sampleOrders.find((o) => o.id === id) ?? sampleOrders[0],
      user_balance: id === 702 ? 18.2 : 64.5,
      auditLogs:
        id === 703
          ? [
              {
                id: 9706,
                action: 'REFUND_REJECTED_abc',
                detail: JSON.stringify({ reason: 'Insufficient customer balance' }),
                operator: 'platform_admin',
                created_at: '2026-10-03T00:00:00Z',
              },
            ]
          : [
              {
                id: 9701,
                action: 'REFUND_REQUESTED',
                detail: JSON.stringify({ requestedAmount: 10, reason: 'Duplicate top-up' }),
                operator: 'subsite_owner',
                created_at: '2026-10-02T00:00:00Z',
              },
            ],
    }))
    apiMock.requestOrderRefund.mockResolvedValue({
      order: { ...sampleOrders[0], status: 'REFUND_REQUESTED', refund_amount: 14 },
      idempotent_replay: false,
    })
  })

  afterEach(() => {
    vi.clearAllMocks()
  })

  it('never renders direct refund/query buttons on REFUND_REQUESTED, REFUND_PENDING, or REFUND_FAILED', async () => {
    const wrapper = mountPanel()
    await (wrapper.vm as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()

    expect(wrapper.find('[data-testid="request-refund-order-701"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="request-refund-order-703"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="order-refund-rejected-badge-703"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="order-refund-requested-badge-702"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="request-refund-order-702"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="request-refund-order-704"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="request-refund-order-705"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="refund-order-702"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="query-refund-order-704"]').exists()).toBe(false)
    expect(wrapper.find('#deduct-balance').exists()).toBe(false)
    wrapper.unmount()
  })

  it('submits Channel C refund request with amount, reason, and stable idempotency_key across retries', async () => {
    apiMock.requestOrderRefund
      .mockRejectedValueOnce({ code: 'STEP_UP_CANCELLED' })
      .mockResolvedValueOnce({
        order: { ...sampleOrders[2], status: 'REFUND_REQUESTED', refund_amount: 12 },
        idempotent_replay: false,
      })

    const wrapper = mountPanel()
    await (wrapper.vm as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()

    // Order 703 has amount=28 and settled_refund_amount=8 -> maxRefundable should be 20
    await wrapper.get('[data-testid="request-refund-order-703"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="subsite-refund-request-dialog"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="base-dialog-help"]').text()).toContain('subsiteAdmin.finance.ordersRefundRequestNote')
    expect((wrapper.get('[data-testid="refund-request-amount-input"]').element as HTMLInputElement).value).toBe('20')

    await wrapper.get('[data-testid="refund-request-amount-input"]').setValue('12')
    await wrapper.get('[data-testid="refund-request-reason-input"]').setValue('Customer follow-up refund')
    await wrapper.get('#subsite-refund-request-form').trigger('submit')
    await flushPromises()

    expect(showErrorMock).not.toHaveBeenCalled()
    expect(apiMock.requestOrderRefund).toHaveBeenCalledTimes(1)
    const firstKey = apiMock.requestOrderRefund.mock.calls[0][1].idempotency_key
    expect(typeof firstKey).toBe('string')
    expect(firstKey.length).toBeGreaterThan(4)

    // Retry keeps the exact same idempotency_key
    await wrapper.get('#subsite-refund-request-form').trigger('submit')
    await flushPromises()
    expect(apiMock.requestOrderRefund).toHaveBeenNthCalledWith(2, 703, {
      amount: 12,
      reason: 'Customer follow-up refund',
      idempotency_key: firstKey,
    })
    expect(showSuccessMock).toHaveBeenCalledWith('subsiteAdmin.finance.ordersRefundRequestSuccess')
    expect(wrapper.emitted('updated')).toBeTruthy()
    wrapper.unmount()
  })

  it('displays REFUND_REJECTED alert and localized audit logs inside Detail Dialog', async () => {
    const wrapper = mountPanel()
    await (wrapper.vm as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()

    await wrapper.get('[data-testid="view-order-703"]').trigger('click')
    await flushPromises()

    expect(apiMock.getOrder).toHaveBeenCalledWith(703)
    expect(wrapper.get('[data-testid="order-refund-rejected-alert"]').text()).toContain(
      'Insufficient customer balance',
    )
    expect(wrapper.find('[data-testid="detail-request-refund-btn"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('subsiteAdmin.finance.orderAuditActions.REFUND_REJECTED')

    await wrapper.get('[data-testid="detail-copy-order-no"]').trigger('click')
    expect(copyToClipboardMock).toHaveBeenCalledWith('SUB-DEMO-2026-003')
    wrapper.unmount()
  })

  it('does not render stale REFUND_REJECTED alert when order is currently REFUND_REQUESTED or REFUNDED', async () => {
    apiMock.getOrder.mockResolvedValueOnce({
      order: {
        ...sampleOrders[1],
        status: 'REFUND_REQUESTED',
        refund_reject_reason: 'Stale earlier rejection',
        refund_rejected_at: '2026-10-01T12:00:00Z',
      },
      user_balance: 18.2,
      auditLogs: [
        {
          id: 9702,
          action: 'REFUND_REJECTED',
          detail: JSON.stringify({ reason: 'Stale earlier rejection' }),
          operator: 'platform_admin',
          created_at: '2026-10-01T12:00:00Z',
        },
        {
          id: 9703,
          action: 'REFUND_REQUESTED',
          detail: JSON.stringify({ requestedAmount: 10, reason: 'Duplicate top-up' }),
          operator: 'subsite_owner',
          created_at: '2026-10-02T00:00:00Z',
        },
      ],
    })

    const wrapper = mountPanel()
    await (wrapper.vm as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()

    await wrapper.get('[data-testid="view-order-702"]').trigger('click')
    await flushPromises()

    expect(apiMock.getOrder).toHaveBeenCalledWith(702)
    expect(wrapper.find('[data-testid="order-refund-rejected-alert"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('disables request refund in readOnly mode and resets filters from empty state', async () => {
    apiMock.listOrders
      .mockResolvedValueOnce({ items: sampleOrders, total: sampleOrders.length, page: 1, page_size: 20, pages: 1 })
      .mockResolvedValueOnce({ items: [], total: 0, page: 1, page_size: 20, pages: 1 })
      .mockResolvedValueOnce({ items: sampleOrders, total: sampleOrders.length, page: 1, page_size: 20, pages: 1 })

    const wrapper = mountPanel(true)
    await (wrapper.vm as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()

    expect((wrapper.get('[data-testid="request-refund-order-701"]').element as HTMLButtonElement).disabled).toBe(true)

    await wrapper.get('[data-testid="subsite-orders-search"]').setValue('nonexistent')
    await flushPromises()
    await wrapper.get('[data-testid="subsite-orders-reset-filters"]').trigger('click')
    await flushPromises()
    expect(apiMock.listOrders).toHaveBeenLastCalledWith({ page: 1, page_size: 20 })
    wrapper.unmount()
  })

  it('discards stale detail drawer and refund request lookups when selected order changes or dialog closes', async () => {
    let rejectDetail701!: (err: unknown) => void
    let resolveDetail701Success!: (value: unknown) => void
    let resolveRefund701!: (value: unknown) => void
    let resolveRefundSameOrderStale!: (value: unknown) => void

    apiMock.getOrder
      .mockImplementationOnce(
        () =>
          new Promise((_resolve, reject) => {
            rejectDetail701 = reject
          }),
      )
      .mockResolvedValueOnce({
        order: sampleOrders[2],
        user_balance: 99.5,
        auditLogs: [
          {
            id: 9706,
            action: 'REFUND_REJECTED',
            detail: JSON.stringify({ reason: 'Insufficient customer balance' }),
            operator: 'platform_admin',
            created_at: '2026-10-03T00:00:00Z',
          },
        ],
      })
      .mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            resolveDetail701Success = resolve
          }),
      )
      .mockResolvedValueOnce({
        order: sampleOrders[2],
        user_balance: 99.5,
        auditLogs: [],
      })
      .mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            resolveRefund701 = resolve
          }),
      )
      .mockResolvedValueOnce({
        order: sampleOrders[2],
        user_balance: 88.25,
        auditLogs: [],
      })
      .mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            resolveRefundSameOrderStale = resolve
          }),
      )
      .mockResolvedValueOnce({
        order: { ...sampleOrders[0], amount: 14, settled_refund_amount: 0 },
        user_balance: 44.44,
        auditLogs: [],
      })
      .mockRejectedValueOnce(new Error('network error'))

    const wrapper = mountPanel()
    await (wrapper.vm as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()

    // 1a. Detail drawer: open 701 (slow failure), immediately open 703 (fast), then reject stale 701
    await wrapper.get('[data-testid="view-order-701"]').trigger('click')
    await wrapper.get('[data-testid="view-order-703"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-testid="subsite-order-detail-dialog"]').text()).toContain('#703')
    expect(wrapper.get('[data-testid="subsite-order-detail-dialog"]').text()).toContain('$99.50')

    rejectDetail701(new Error('stale 701 failure'))
    await flushPromises()

    expect(showErrorMock).not.toHaveBeenCalled()
    expect(wrapper.get('[data-testid="subsite-order-detail-dialog"]').text()).toContain('#703')

    // 1b. Detail drawer: open 701 (slow success), immediately open 703 (fast), then resolve stale 701
    await wrapper.get('[data-testid="view-order-701"]').trigger('click')
    await wrapper.get('[data-testid="view-order-703"]').trigger('click')
    await flushPromises()

    resolveDetail701Success({
      order: { ...sampleOrders[0], out_trade_no: 'STALE-701' },
      user_balance: 1.11,
      auditLogs: [],
    })
    await flushPromises()

    expect(wrapper.get('[data-testid="subsite-order-detail-dialog"]').text()).toContain('#703')
    expect(wrapper.get('[data-testid="subsite-order-detail-dialog"]').text()).toContain('$99.50')
    expect(wrapper.get('[data-testid="subsite-order-detail-dialog"]').text()).not.toContain('STALE-701')

    // 2a. Refund request dialog: open 701 (slow), switch to 703 (fast), then resolve stale 701
    await wrapper.get('[data-testid="request-refund-order-701"]').trigger('click')
    await wrapper.get('[data-testid="request-refund-order-703"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-testid="subsite-refund-request-dialog"]').text()).toContain('#703')
    expect((wrapper.get('[data-testid="refund-request-amount-input"]').element as HTMLInputElement).value).toBe('20')

    resolveRefund701({
      order: { ...sampleOrders[0], amount: 14, settled_refund_amount: 0 },
      user_balance: 5.55,
      auditLogs: [],
    })
    await flushPromises()

    expect(wrapper.get('[data-testid="subsite-refund-request-dialog"]').text()).toContain('#703')
    expect((wrapper.get('[data-testid="refund-request-amount-input"]').element as HTMLInputElement).value).toBe('20')
    expect(wrapper.get('[data-testid="subsite-refund-request-dialog"]').text()).toContain('$88.25')

    // 2b. Refund request dialog: close and reopen SAME order 701 while first lookup is pending
    await wrapper.get('[data-testid="request-refund-order-701"]').trigger('click')
    await wrapper.get('[data-testid="subsite-refund-request-dialog"]').trigger('keydown') // dialog open
    // Close via cancel button and reopen same order 701
    const cancelBtn = wrapper.findAll('button').find((b) => b.text() === 'common.cancel')
    await cancelBtn!.trigger('click')
    await wrapper.get('[data-testid="request-refund-order-701"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-testid="subsite-refund-request-dialog"]').text()).toContain('$44.44')

    resolveRefundSameOrderStale({
      order: { ...sampleOrders[0], out_trade_no: 'STALE-REOPEN-701', amount: 9, settled_refund_amount: 0 },
      user_balance: 1.23,
      auditLogs: [],
    })
    await flushPromises()

    expect(wrapper.get('[data-testid="subsite-refund-request-dialog"]').text()).toContain('$44.44')
    expect(wrapper.get('[data-testid="subsite-refund-request-dialog"]').text()).not.toContain('STALE-REOPEN-701')

    // 3. Active lookup failure still preserves cached row fallback
    await wrapper.get('[data-testid="request-refund-order-701"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="subsite-refund-request-dialog"]').text()).toContain('#701')
    expect((wrapper.get('[data-testid="refund-request-amount-input"]').element as HTMLInputElement).value).toBe('14')

    wrapper.unmount()
  })

  it('preserves operator-edited refund amount when slow detail lookup completes', async () => {
    let resolveDetail!: (value: unknown) => void
    apiMock.getOrder.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveDetail = resolve
        }),
    )

    const wrapper = mountPanel()
    await (wrapper.vm as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()

    await wrapper.get('[data-testid="request-refund-order-701"]').trigger('click')
    const amountInput = wrapper.get('[data-testid="refund-request-amount-input"]')
    await amountInput.setValue('5')

    resolveDetail({
      order: { ...sampleOrders[0], amount: 14, settled_refund_amount: 2 },
      user_balance: 60,
      auditLogs: [],
    })
    await flushPromises()

    // Operator-edited $5 must be preserved while max refundable updates to $12
    expect((amountInput.element as HTMLInputElement).value).toBe('5')
    expect(wrapper.get('[data-testid="subsite-refund-request-dialog"]').text()).toContain('$12.00')
    wrapper.unmount()
  })

  it('reuses AdminOrderTable in subsite mode with commission_reversed column, copy button, no cancel/retry, and formula-safe CSV export', async () => {
    apiMock.listOrders.mockResolvedValueOnce({
      items: [
        {
          ...sampleOrders[2],
          out_trade_no: '=CMD("calc")',
          user_email: '+evil@example.test',
        },
        {
          ...sampleOrders[0],
          id: 706,
          status: 'PENDING',
        },
        {
          ...sampleOrders[0],
          id: 707,
          status: 'FAILED',
        },
      ],
      total: 3,
      page: 1,
      page_size: 20,
      pages: 1,
    })

    const wrapper = mountPanel()
    await (wrapper.vm as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()

    // Shows subsite_commission_reversed cell and copy button
    expect(wrapper.get('[data-testid="order-commission-reversed-703"]').text()).toContain('$1.60')
    await wrapper.get('[data-testid="copy-order-id-703"]').trigger('click')
    expect(copyToClipboardMock).toHaveBeenCalledWith('703')

    // Never renders main-site cancel or retry buttons on PENDING / FAILED rows
    expect(wrapper.text()).not.toContain('payment.orders.cancel')
    expect(wrapper.text()).not.toContain('payment.admin.retry')

    // CSV export neutralizes spreadsheet formula injection
    await wrapper.get('[data-testid="subsite-orders-export-csv"]').trigger('click')
    await flushPromises()
    expect(saveAsMock).toHaveBeenCalledTimes(1)
    const [blob, filename] = saveAsMock.mock.calls[0] as [Blob, string]
    expect(filename).toMatch(/^subsite_orders_.*\.csv$/)
    const csvText = await new Promise<string>((resolve, reject) => {
      const reader = new FileReader()
      reader.onload = () => resolve(String(reader.result || ''))
      reader.onerror = () => reject(reader.error)
      reader.readAsText(blob)
    })
    expect(csvText).toContain("'=CMD(")
    expect(csvText).toContain("'+evil@example.test")
    expect(csvText).toContain('subsite_commission_reversed_usd')
    expect(showSuccessMock).toHaveBeenCalledWith('subsiteAdmin.finance.ordersExportSuccess')
    wrapper.unmount()
  })

  it('does not reuse stale cached rows for CSV export after a failed filter reload, snapshots filters, and uses keyset cursor pagination with dedup', async () => {
    const page1Items = Array.from({ length: 100 }, (_, i) => ({
      ...sampleOrders[0],
      id: 8100 - i,
      out_trade_no: `SUB-EXPORT-${8100 - i}`,
      status: 'COMPLETED',
      payment_type: 'stripe',
      created_at: new Date(Date.UTC(2026, 9, 10, 12, 0, 100 - i)).toISOString(),
    }))
    const lastPage1Item = page1Items[page1Items.length - 1]
    const page2Items = [
      // Even if a mock/lagging backend overlaps the boundary item, client dedup prevents duplicate rows
      lastPage1Item,
      {
        ...sampleOrders[0],
        id: 8000,
        out_trade_no: 'SUB-EXPORT-8000',
        status: 'COMPLETED',
        payment_type: 'stripe',
        created_at: new Date(Date.UTC(2026, 9, 10, 12, 0, 0)).toISOString(),
      },
    ]

    let resolveExportPage1!: (value: unknown) => void
    apiMock.listOrders
      // 1. Initial unfiltered load succeeds with 5 rows
      .mockResolvedValueOnce({
        items: sampleOrders,
        total: sampleOrders.length,
        page: 1,
        page_size: 20,
        pages: 1,
      })
      // 2. Filtered table load fails -> cached rows belong to old unfiltered query
      .mockRejectedValueOnce(new Error('filter load failed'))
      // 3. Export page 1 (must NOT reuse cached rows; must pass active filters)
      .mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            resolveExportPage1 = resolve
          }),
      )
      // 4. Mid-export table filter mutation triggers listOrders for the mutated filter
      .mockResolvedValueOnce({
        items: [],
        total: 0,
        page: 1,
        page_size: 20,
        pages: 1,
      })
      // 5. Export page 2 (must use keyset cursor + original filter snapshot, not offset page 2)
      .mockResolvedValueOnce({
        items: page2Items,
        total: 102,
        page: 1,
        page_size: 100,
        pages: 2,
      })

    const wrapper = mountPanel()
    await (wrapper.vm as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()

    // Trigger filter change whose load fails
    const orderTable = wrapper.findComponent({ name: 'AdminOrderTable' })
    orderTable.vm.$emit('filter', {
      keyword: '  alpha  ',
      status: 'COMPLETED',
      payment_type: 'stripe',
    })
    await flushPromises()
    expect(showErrorMock).toHaveBeenCalledTimes(1)

    // Start CSV export: must NOT reuse unfiltered sampleOrders cache
    const exportPromise = wrapper.get('[data-testid="subsite-orders-export-csv"]').trigger('click')
    await flushPromises()

    expect(apiMock.listOrders).toHaveBeenNthCalledWith(3, {
      page: 1,
      page_size: 100,
      search: 'alpha',
      status: 'COMPLETED',
      payment_type: 'stripe',
    })

    // Mutate filters mid-export before page 1 resolves
    orderTable.vm.$emit('filter', {
      keyword: 'beta',
      status: 'FAILED',
      payment_type: 'alipay',
    })
    await flushPromises()

    // Finish export page 1 -> page 2 must use keyset cursor and keep original snapshot ('alpha' / 'COMPLETED' / 'stripe')
    resolveExportPage1({
      items: page1Items,
      total: 101,
      page: 1,
      page_size: 100,
      pages: 2,
    })
    await exportPromise
    await flushPromises()

    expect(apiMock.listOrders).toHaveBeenNthCalledWith(5, {
      page: 1,
      page_size: 100,
      before_created_at: lastPage1Item.created_at,
      before_id: lastPage1Item.id,
      search: 'alpha',
      status: 'COMPLETED',
      payment_type: 'stripe',
    })
    expect(saveAsMock).toHaveBeenCalledTimes(1)
    const [blob] = saveAsMock.mock.calls[0] as [Blob, string]
    const csvText = await new Promise<string>((resolve, reject) => {
      const reader = new FileReader()
      reader.onload = () => resolve(String(reader.result || ''))
      reader.onerror = () => reject(reader.error)
      reader.readAsText(blob)
    })
    // 1 header row + 101 unique data rows (boundary duplicate stripped)
    const lines = csvText.trim().split(/\r?\n/)
    expect(lines).toHaveLength(102)
    expect(csvText.match(/SUB-EXPORT-8001/g)).toHaveLength(1)
    expect(csvText).toContain('SUB-EXPORT-8000')
    wrapper.unmount()
  })

  it('blocks balance-order refund request submission when requested amount exceeds customer available balance', async () => {
    apiMock.getOrder.mockResolvedValueOnce({
      order: sampleOrders[0], // balance order, amount=14
      user_balance: 5,
      auditLogs: [],
    })
    const wrapper = mountPanel()
    await (wrapper.vm as { ensureLoaded: () => Promise<void> }).ensureLoaded()
    await flushPromises()

    await wrapper.get('[data-testid="request-refund-order-701"]').trigger('click')
    await flushPromises()

    await wrapper.get('[data-testid="refund-request-reason-input"]').setValue('Insufficient balance test')
    expect(wrapper.find('[data-testid="refund-request-insufficient-balance-alert"]').exists()).toBe(true)
    expect((wrapper.get('[data-testid="refund-request-submit-btn"]').element as HTMLButtonElement).disabled).toBe(true)

    await wrapper.get('[data-testid="refund-request-amount-input"]').setValue('5')
    await flushPromises()
    expect(wrapper.find('[data-testid="refund-request-insufficient-balance-alert"]').exists()).toBe(false)
    expect((wrapper.get('[data-testid="refund-request-submit-btn"]').element as HTMLButtonElement).disabled).toBe(false)
    wrapper.unmount()
  })
})
