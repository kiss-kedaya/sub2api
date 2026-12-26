import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import AdminInvoicesView from '../AdminInvoicesView.vue'
import { invalidateViewCache } from '@/utils/viewCache'

const { apiMock, showSuccessMock, showErrorMock, appStoreState } = vi.hoisted(() => ({
  apiMock: {
    list: vi.fn(),
    getDetail: vi.fn(),
    approve: vi.fn(),
    reject: vi.fn(),
    sync: vi.fn(),
    cancel: vi.fn(),
    download: vi.fn(),
    getUpstreamStatus: vi.fn(),
  },
  showSuccessMock: vi.fn(),
  showErrorMock: vi.fn(),
  appStoreState: { subsiteEnabled: true },
}))

vi.mock('vue-i18n', () => ({
  createI18n: () => ({
    global: {
      t: (key: string) => key,
      te: () => false,
      locale: { value: 'zh' },
    },
  }),
  useI18n: () => ({
    t: (key: string, params?: Record<string, unknown>) => {
      if (key === 'invoice.errors.INVOICE_UPSTREAM_REJECTED') return 'localized-upstream-rejected'
      return params && typeof params === 'object' && 'name' in params ? `${key}:${String(params.name)}` : key
    },
  }),
}))

vi.mock('@/stores', () => ({
  useAppStore: () => ({
    showSuccess: showSuccessMock,
    showError: showErrorMock,
    get subsiteEnabled() {
      return appStoreState.subsiteEnabled
    },
  }),
}))

vi.mock('@/api/admin/invoices', () => ({
  adminInvoicesAPI: apiMock,
  default: apiMock,
}))

const sampleInvoices = [
  {
    id: 7103,
    invoice_no: 'INV202612140003SUB',
    user_id: 2042,
    user_email: 'partner-member@example.test',
    subsite_id: 12,
    subsite_name: '星辰代理云',
    subsite_domain: 'star-demo.example.test',
    status: 'PENDING_REVIEW' as const,
    red_flush_status: 'NONE',
    downloadable: false,
    upstream_refunded: false,
    order_count: 1,
    invoice_amount_cny: 360,
    credited_amount_total: 360,
    upstream_fee_rate: 3,
    surcharge_fee_rate: 1,
    user_fee_rate: 4,
    cny_to_balance_rate: 1,
    fee_amount_cny: 14.4,
    fee_balance_amount: 14.4,
    upstream_charge_cny: 0,
    fee_deducted: true,
    fee_refunded: false,
    buyer_name: '星辰数字科技有限公司',
    buyer_tax_id: '91330100MA00000012',
    category: 'normal' as const,
    seller: 'default' as const,
    tax_rate: 'EXEMPT',
    item_name: '技术服务费',
    created_at: '2026-12-14T01:00:00Z',
    updated_at: '2026-12-14T01:00:00Z',
  },
  {
    id: 7102,
    invoice_no: 'INV202612040002DEMO',
    user_id: 7,
    user_email: 'main@example.test',
    status: 'PENDING_REVIEW' as const,
    red_flush_status: 'NONE',
    downloadable: false,
    upstream_refunded: false,
    order_count: 1,
    invoice_amount_cny: 128,
    credited_amount_total: 128,
    upstream_fee_rate: 3,
    surcharge_fee_rate: 1,
    user_fee_rate: 4,
    cny_to_balance_rate: 1,
    fee_amount_cny: 5.12,
    fee_balance_amount: 5.12,
    upstream_charge_cny: 0,
    fee_deducted: true,
    fee_refunded: false,
    buyer_name: '示例智能科技有限公司',
    category: 'normal' as const,
    seller: 'default' as const,
    tax_rate: 'EXEMPT',
    item_name: '技术服务费',
    created_at: '2026-12-14T00:00:00Z',
    updated_at: '2026-12-14T00:00:00Z',
  },
]

function mountView() {
  return mount(AdminInvoicesView, {
    global: {
      stubs: {
        AppLayout: { template: '<div><slot /></div>' },
        Pagination: { template: '<div />' },
        OpsCopyableId: { props: ['value'], template: '<span>{{ value }}</span>' },
        InvoiceStatusBadge: { props: ['status'], template: '<span>{{ status }}</span>' },
        UInput: {
          props: ['modelValue', 'placeholder'],
          emits: ['update:modelValue'],
          template: '<input :value="modelValue" :placeholder="placeholder" @input="$emit(\'update:modelValue\', $event.target.value)" />',
        },
        UTextarea: {
          props: ['modelValue'],
          emits: ['update:modelValue'],
          template: '<textarea :value="modelValue" @input="$emit(\'update:modelValue\', $event.target.value)" />',
        },
        UFormField: { template: '<div><slot /></div>' },
        UButton: {
          props: ['disabled', 'loading'],
          emits: ['click'],
          template: '<button :disabled="disabled" @click="$emit(\'click\')"><slot /></button>',
        },
        UBadge: { template: '<span class="u-badge"><slot /></span>' },
        Select: {
          props: ['modelValue', 'options'],
          emits: ['update:modelValue', 'change'],
          template: `<select class="select-stub" :value="modelValue" @change="$emit('update:modelValue', $event.target.value); $emit('change', $event.target.value)">
            <option v-for="opt in options" :key="opt.value" :value="opt.value">{{ opt.label }}</option>
          </select>`,
        },
        DataTable: {
          props: ['columns', 'data'],
          template: `<div>
            <div v-for="row in data" :key="row.id" class="invoice-row" :data-id="row.id">
              <slot name="cell-invoice_no" :row="row" />
              <slot name="cell-user_email" :row="row" />
              <slot name="cell-buyer_name" :row="row" />
              <slot name="cell-invoice_amount_cny" :row="row" />
              <slot name="cell-actions" :row="row" />
            </div>
          </div>`,
        },
        BaseDialog: {
          props: ['show', 'title'],
          template: '<div v-if="show" class="dialog-stub" :data-title="title"><slot /><slot name="footer" /></div>',
        },
      },
    },
  })
}

describe('AdminInvoicesView subsite source attribution & filtering', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    invalidateViewCache('admin:invoices')
    apiMock.list.mockResolvedValue({
      data: { items: sampleInvoices, total: sampleInvoices.length, page: 1, page_size: 20 },
    })
    apiMock.getUpstreamStatus.mockResolvedValue({ data: { connected: true, balance: '1280.50' } })
    apiMock.getDetail.mockResolvedValue({ data: sampleInvoices[0] })
    apiMock.approve.mockResolvedValue({ data: { ...sampleInvoices[0], status: 'QUEUED' } })
  })

  it('renders both subsite and main-site source badges and passes source filter to API', async () => {
    const wrapper = mountView()
    await flushPromises()

    const rows = wrapper.findAll('.invoice-row')
    expect(rows).toHaveLength(2)
    expect(rows[0].text()).toContain('admin.settings.invoice.sourceSubsiteWithName:星辰代理云')
    expect(rows[1].text()).toContain('admin.settings.invoice.sourceMain')

    const selects = wrapper.findAll('select.select-stub')
    expect(selects).toHaveLength(2)
    await selects[1].setValue('subsite')
    await flushPromises()

    expect(apiMock.list).toHaveBeenLastCalledWith(
      expect.objectContaining({ page: 1, source: 'subsite' }),
    )
    wrapper.unmount()

    // When subsite feature is disabled, hide the subsite source filter select.
    appStoreState.subsiteEnabled = false
    try {
      const disabledWrapper = mountView()
      await flushPromises()
      expect(disabledWrapper.findAll('select.select-stub')).toHaveLength(1)
      disabledWrapper.unmount()
    } finally {
      appStoreState.subsiteEnabled = true
    }
  })

  it('shows subsite source site and domain in Approve and Detail dialogs and approves cleanly', async () => {
    const wrapper = mountView()
    await flushPromises()

    // Open Approve dialog for subsite invoice (row 0)
    const firstRow = wrapper.findAll('.invoice-row')[0]
    const approveBtn = firstRow.findAll('button').find((b) => b.text().includes('invoice.admin.approve'))
    expect(approveBtn).toBeDefined()
    await approveBtn!.trigger('click')
    await flushPromises()

    const approveDialog = wrapper.find('.dialog-stub[data-title="invoice.admin.approveConfirmTitle"]')
    expect(approveDialog.exists()).toBe(true)
    expect(approveDialog.text()).toContain('admin.settings.invoice.sourceSite')
    expect(approveDialog.text()).toContain('星辰代理云')
    expect(approveDialog.text()).toContain('star-demo.example.test')

    const confirmBtn = approveDialog.findAll('button').find((b) => b.text().includes('invoice.admin.approveSubmitBtn'))
    await confirmBtn!.trigger('click')
    await flushPromises()
    expect(apiMock.approve).toHaveBeenCalledWith(7103)

    // Open Detail dialog for subsite invoice
    const detailBtn = firstRow.findAll('button').find((b) => b.text().includes('invoice.actions.details'))
    await detailBtn!.trigger('click')
    await flushPromises()
    const detailDialog = wrapper.find('.dialog-stub[data-title="invoice.detail.title"]')
    expect(detailDialog.exists()).toBe(true)
    expect(detailDialog.text()).toContain('admin.settings.invoice.sourceSite')
    expect(detailDialog.text()).toContain('star-demo.example.test')
    wrapper.unmount()
  })

  it('shows include-fee badge only on include-fee invoices and avoids false positives on CNY->USD credited ratios', async () => {
    const includeFeeInvoice = {
      ...sampleInvoices[1],
      id: 7105,
      invoice_no: 'INV-INC-FEE-7105',
      base_amount_cny: 6000,
      invoice_amount_cny: 6240,
      credited_amount_total: 839.16,
      include_fee: true,
      fee_amount_cny: 240,
      fee_balance_amount: 33.5664,
    }
    const normalFxInvoice = {
      ...sampleInvoices[1],
      id: 7106,
      invoice_no: 'INV-FX-NORMAL-7106',
      base_amount_cny: 71.5,
      invoice_amount_cny: 71.5,
      credited_amount_total: 10, // USD balance < CNY face value, NOT include_fee!
      include_fee: false,
      fee_amount_cny: 2.86,
      fee_balance_amount: 0.4,
    }
    apiMock.list.mockResolvedValueOnce({
      data: { items: [includeFeeInvoice, normalFxInvoice], total: 2, page: 1, page_size: 20 },
    })
    apiMock.getDetail.mockResolvedValueOnce({ data: includeFeeInvoice })

    const wrapper = mountView()
    await flushPromises()

    const rows = wrapper.findAll('.invoice-row')
    expect(rows).toHaveLength(2)
    expect(rows[0].find('[data-testid="invoice-include-fee-badge"]').exists()).toBe(true)
    expect(rows[0].text()).toContain('¥6240.00')
    expect(rows[1].find('[data-testid="invoice-include-fee-badge"]').exists()).toBe(false)
    expect(rows[1].text()).toContain('¥71.50')

    const detailBtn = rows[0].findAll('button').find((b) => b.text().includes('invoice.actions.details'))
    await detailBtn!.trigger('click')
    await flushPromises()
    const detailDialog = wrapper.find('.dialog-stub[data-title="invoice.detail.title"]')
    expect(detailDialog.find('[data-testid="detail-include-fee-badge"]').exists()).toBe(true)
    expect(detailDialog.text()).toContain('invoice.admin.amountBreakdown')
    expect(detailDialog.text()).toContain('invoice.admin.rateDetail')
    wrapper.unmount()
  })

  it('surfaces upstream rejection detail on approve and announces recovery when sync reverts UNKNOWN to PENDING_REVIEW', async () => {
    const unknownInvoice = {
      ...sampleInvoices[1],
      id: 7107,
      invoice_no: 'INV-UNK-7107',
      status: 'UNKNOWN' as const,
    }
    apiMock.list.mockResolvedValue({
      data: { items: [sampleInvoices[1], unknownInvoice], total: 2, page: 1, page_size: 20 },
    })
    apiMock.approve.mockRejectedValueOnce({
      reason: 'INVOICE_UPSTREAM_REJECTED',
      message: '支持该票种和税率的同类出票公司均无足够可用额度，请稍后重试',
    })
    apiMock.sync.mockResolvedValueOnce({
      data: { ...unknownInvoice, status: 'PENDING_REVIEW' as const },
    })

    const wrapper = mountView()
    await flushPromises()

    const rows = wrapper.findAll('.invoice-row')
    const approveBtn = rows[0].findAll('button').find((b) => b.text().includes('invoice.admin.approve'))
    await approveBtn!.trigger('click')
    await flushPromises()
    const approveDialog = wrapper.find('.dialog-stub[data-title="invoice.admin.approveConfirmTitle"]')
    const confirmBtn = approveDialog.findAll('button').find((b) => b.text().includes('invoice.admin.approveSubmitBtn'))
    await confirmBtn!.trigger('click')
    await flushPromises()
    expect(showErrorMock).toHaveBeenCalledWith(
      expect.stringContaining('localized-upstream-rejected'),
    )
    expect(showErrorMock).toHaveBeenCalledWith(
      expect.stringContaining('支持该票种和税率的同类出票公司均无足够可用额度，请稍后重试'),
    )

    const syncBtn = rows[1].find('button[aria-label="invoice.actions.sync"]')
    expect(syncBtn.exists()).toBe(true)
    await syncBtn.trigger('click')
    await flushPromises()
    expect(apiMock.sync).toHaveBeenCalledWith(7107)
    expect(showSuccessMock).toHaveBeenCalledWith('invoice.messages.syncRevertedToPendingReview')
    wrapper.unmount()
  })
})
