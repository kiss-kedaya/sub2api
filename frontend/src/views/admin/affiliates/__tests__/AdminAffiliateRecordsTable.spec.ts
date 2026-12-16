import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import Select from '@/components/common/Select.vue'
import AdminAffiliateRecordsTable from '../AdminAffiliateRecordsTable.vue'

const { listRebateRecords, listInviteRecords, listTransferRecords, getUserOverview, showError } = vi.hoisted(() => ({
  listRebateRecords: vi.fn(),
  listInviteRecords: vi.fn(),
  listTransferRecords: vi.fn(),
  getUserOverview: vi.fn(),
  showError: vi.fn(),
}))

vi.mock('@/api/admin/affiliates', () => ({
  affiliatesAPI: {
    listRebateRecords,
    listInviteRecords,
    listTransferRecords,
    getUserOverview,
  },
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError,
  }),
}))

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown> | string) => {
        if (typeof params === 'string') return params || key
        return params ? `${key}:${JSON.stringify(params)}` : key
      },
    }),
  }
})

describe('AdminAffiliateRecordsTable (rebates)', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    localStorage.clear()
    listRebateRecords.mockResolvedValue({
      items: [
        {
          id: 1001,
          action: 'accrue',
          source_type: 'payment_order',
          status: 'frozen',
          frozen_until: '2026-12-22T08:00:00Z',
          order_id: 5001,
          out_trade_no: 'ORD-5001',
          inviter_id: 10,
          inviter_email: 'inviter@example.test',
          inviter_username: 'inviter',
          invitee_id: 20,
          invitee_email: 'invitee@example.test',
          invitee_username: 'invitee',
          order_amount: 100,
          pay_amount: 720,
          rebate_amount: 10,
          payment_type: 'alipay',
          order_status: 'PAID',
          created_at: '2026-12-16T08:00:00Z',
        },
        {
          id: 1002,
          action: 'accrue',
          source_type: 'redeem_code',
          status: 'available',
          frozen_until: null,
          order_id: 0,
          out_trade_no: '',
          inviter_id: 10,
          inviter_email: 'inviter@example.test',
          inviter_username: 'inviter',
          invitee_id: 21,
          invitee_email: 'redeemer@example.test',
          invitee_username: 'redeemer',
          order_amount: 40,
          pay_amount: 0,
          rebate_amount: 3.2,
          payment_type: '',
          order_status: '',
          created_at: '2026-12-15T08:00:00Z',
        },
        {
          id: 1003,
          action: 'refund_reversal',
          source_type: 'adjustment',
          status: 'reversed',
          frozen_until: null,
          order_id: 0,
          out_trade_no: '',
          inviter_id: 10,
          inviter_email: 'inviter@example.test',
          inviter_username: 'inviter',
          invitee_id: 22,
          invitee_email: 'rev@example.test',
          invitee_username: 'rev',
          order_amount: 0,
          pay_amount: 0,
          rebate_amount: -2.5,
          payment_type: '',
          order_status: '',
          created_at: '2026-12-14T08:00:00Z',
        },
      ],
      total: 3,
      page: 1,
      page_size: 20,
      pages: 1,
    })
  })

  it('renders source_type, status/frozen_until, non-order fallbacks, signed reversal amount, and sends filter params', async () => {
    const wrapper = mount(AdminAffiliateRecordsTable, {
      props: { type: 'rebates' },
      global: {
        stubs: {
          AppLayout: { template: '<main><slot /></main>' },
          AdminPageHeader: { template: '<div />' },
          OrderStatusBadge: { props: ['status'], template: '<span class="order-status-stub">{{ status }}</span>' },
        },
      },
    })
    await flushPromises()

    expect(listRebateRecords).toHaveBeenCalledTimes(1)
    const text = wrapper.text()
    expect(text).toContain('#5001')
    expect(text).toContain('ORD-5001')
    expect(text).toContain('admin.affiliates.records.noOrder')
    expect(text).not.toContain('#0')
    expect(text).toContain('admin.affiliates.records.sources.payment_order')
    expect(text).toContain('admin.affiliates.records.sources.redeem_code')
    expect(text).toContain('admin.affiliates.records.sources.adjustment')
    expect(text).toContain('admin.affiliates.records.statuses.frozen')
    expect(text).toContain('admin.affiliates.records.frozenUntilShort')
    expect(text).toContain('-$2.50')
    expect(text).not.toContain('--$')

    // Trigger action filter Select -> sends action='refund_reversal'
    const selects = wrapper.findAllComponents(Select)
    expect(selects.length).toBeGreaterThanOrEqual(3)
    selects[0].vm.$emit('update:modelValue', 'refund_reversal')
    selects[0].vm.$emit('change', 'refund_reversal')
    await flushPromises()

    expect(listRebateRecords).toHaveBeenLastCalledWith(
      expect.objectContaining({
        action: 'refund_reversal',
        page: 1,
      }),
    )
    wrapper.unmount()
  })
})
