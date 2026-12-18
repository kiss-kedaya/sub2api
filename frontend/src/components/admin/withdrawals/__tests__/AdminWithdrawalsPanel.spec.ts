import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import AdminWithdrawalsPanel from '../AdminWithdrawalsPanel.vue'
import type { AdminWithdrawalItem, AdminWithdrawalListResponse } from '@/api/admin/withdrawals'

const { apiMock, showSuccessMock, showErrorMock } = vi.hoisted(() => ({
  apiMock: {
    listWithdrawals: vi.fn(),
    fetchWithdrawalAlipayQRBlob: vi.fn(),
    approveWithdrawal: vi.fn(),
    markWithdrawalPaid: vi.fn(),
    rejectWithdrawal: vi.fn(),
  },
  showSuccessMock: vi.fn(),
  showErrorMock: vi.fn(),
}))

vi.mock('vue-i18n', () => ({
  createI18n: () => ({
    global: {
      t: (key: string, params?: Record<string, unknown>) =>
        params ? `${key}:${JSON.stringify(params)}` : key,
      locale: { value: 'zh' },
    },
  }),
  useI18n: () => ({
    t: (key: string, params?: Record<string, unknown>) =>
      params ? `${key}:${JSON.stringify(params)}` : key,
  }),
}))

vi.mock('@/stores', () => ({
  useAppStore: () => ({
    showSuccess: (...args: unknown[]) => showSuccessMock(...args),
    showError: (...args: unknown[]) => showErrorMock(...args),
  }),
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({
    user: { id: 1 },
  }),
}))

vi.mock('@/api/admin/withdrawals', () => ({
  default: apiMock,
  adminWithdrawalsAPI: apiMock,
  listAdminWithdrawals: (...args: unknown[]) => apiMock.listWithdrawals(...args),
  fetchAdminWithdrawalAlipayQRBlob: (...args: unknown[]) => apiMock.fetchWithdrawalAlipayQRBlob(...args),
  approveAdminWithdrawal: (...args: unknown[]) => apiMock.approveWithdrawal(...args),
  markAdminWithdrawalPaid: (...args: unknown[]) => apiMock.markWithdrawalPaid(...args),
  rejectAdminWithdrawal: (...args: unknown[]) => apiMock.rejectWithdrawal(...args),
}))

const MIXED_ITEMS: AdminWithdrawalItem[] = [
  {
    id: 8101,
    request_no: 'WD202612180001',
    source_type: 'subsite',
    subsite_id: 101,
    subsite_name: 'Partner Alpha',
    owner_user_id: 901,
    owner_email: 'owner@example.test',
    owner_username: 'AlphaOwner',
    owner_debt_balance: 0,
    amount: 120,
    payout_method: 'usdt',
    snapshot_usdt_network: 'trc20',
    snapshot_usdt_address: 'TBXoTbWzjcYRJctYNGakstXYqrgjMP9gpR',
    has_snapshot_alipay_qr: false,
    status: 'pending',
    created_at: '2026-12-18T06:00:00Z',
    updated_at: '2026-12-18T06:00:00Z',
  },
  {
    id: 8201,
    request_no: 'AW202612180002',
    source_type: 'affiliate',
    subsite_id: 0,
    subsite_name: '',
    owner_user_id: 902,
    owner_email: 'aff-debt@example.test',
    owner_username: 'AffiliateDebtUser',
    owner_debt_balance: 18.5,
    amount: 50,
    payout_method: 'usdt',
    snapshot_usdt_network: 'trc20',
    snapshot_usdt_address: 'TQn9Y2khEsLJW1ChVWFMSMeRDow5KcbLSE',
    has_snapshot_alipay_qr: false,
    status: 'pending',
    created_at: '2026-12-18T05:00:00Z',
    updated_at: '2026-12-18T05:00:00Z',
  },
]

function makeMixedResponse(items = MIXED_ITEMS): AdminWithdrawalListResponse {
  return {
    items,
    total: items.length,
    page: 1,
    page_size: 20,
    pages: 1,
    summary: {
      pending_count: 2,
      approved_count: 0,
      pending_amount: 170,
      approved_amount: 0,
      paid_total_amount: 0,
      subsite_pending_count: 1,
      affiliate_pending_count: 1,
    },
  }
}

function mountPanel(props?: { defaultSourceType?: '' | 'subsite' | 'affiliate' }) {
  return mount(AdminWithdrawalsPanel, {
    props,
    global: {
      stubs: {
        BaseDialog: {
          props: ['show', 'title', 'width'],
          emits: ['close'],
          template:
            '<div v-if="show" data-testid="base-dialog"><h3>{{ title }}</h3><slot /><slot name="footer" /></div>',
        },
        Select: {
          props: ['modelValue', 'options'],
          emits: ['update:modelValue'],
          template:
            '<select :value="modelValue" @change="$emit(\'update:modelValue\', ($event.target).value)"><option v-for="opt in options" :key="opt.value" :value="opt.value">{{ opt.label }}</option></select>',
        },
        Pagination: true,
      },
    },
  })
}

describe('AdminWithdrawalsPanel (unified subsite + affiliate workbench)', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    apiMock.listWithdrawals.mockResolvedValue(makeMixedResponse())
    apiMock.rejectWithdrawal.mockResolvedValue({ ...MIXED_ITEMS[1], status: 'rejected' })
  })

  it('renders segmented source tabs with pending badges, live debt warning, and dynamic copy per source_type', async () => {
    const wrapper = mountPanel({ defaultSourceType: '' })
    await flushPromises()

    expect(apiMock.listWithdrawals).toHaveBeenCalledWith(expect.objectContaining({ page: 1 }))
    expect(wrapper.get('[data-testid="admin-withdrawals-source-badge-subsite"]').text()).toBe('1')
    expect(wrapper.get('[data-testid="admin-withdrawals-source-badge-affiliate"]').text()).toBe('1')

    // Source tags & live debt warning badge rendered in table
    expect(wrapper.get('[data-testid="admin-withdrawal-source-tag-8101"]').text()).toContain(
      'admin.subsites.withdrawals.sources.subsite',
    )
    expect(wrapper.get('[data-testid="admin-withdrawal-source-tag-8201"]').text()).toContain(
      'admin.subsites.withdrawals.sources.affiliate',
    )
    expect(wrapper.find('[data-testid="admin-withdrawal-debt-badge-8101"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="admin-withdrawal-debt-badge-8201"]').text()).toContain('$18.50')

    // Open review modal on affiliate item with debt -> shows debt alert & affiliate-specific reject warning
    await wrapper.get('[data-testid="admin-withdrawal-review-btn-8201"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="admin-withdrawal-modal-source-badge"]').text()).toContain(
      'admin.subsites.withdrawals.sources.affiliate',
    )
    expect(wrapper.get('[data-testid="admin-withdrawal-modal-debt-alert"]').text()).toContain('$18.50')

    await wrapper.get('[data-testid="admin-withdrawal-mode-reject"]').trigger('click')
    expect(wrapper.get('[data-testid="admin-withdrawal-reject-warning"]').text()).toContain(
      'admin.subsites.withdrawals.modal.rejectWarningAffiliate',
    )

    // Switch segmented filter to affiliate only
    await wrapper.get('[data-testid="admin-withdrawals-source-affiliate"]').trigger('click')
    await flushPromises()
    expect(apiMock.listWithdrawals).toHaveBeenLastCalledWith(
      expect.objectContaining({ page: 1, source_type: 'affiliate' }),
    )
    wrapper.unmount()
  })

  it('respects defaultSourceType="affiliate" on initial load and reset', async () => {
    const wrapper = mountPanel({ defaultSourceType: 'affiliate' })
    await flushPromises()

    expect(apiMock.listWithdrawals).toHaveBeenCalledWith(
      expect.objectContaining({ page: 1, source_type: 'affiliate' }),
    )

    await wrapper.get('[data-testid="admin-withdrawals-source-subsite"]').trigger('click')
    await flushPromises()
    expect(apiMock.listWithdrawals).toHaveBeenLastCalledWith(
      expect.objectContaining({ source_type: 'subsite' }),
    )

    await wrapper.get('[data-testid="admin-withdrawals-reset-filters"]').trigger('click')
    await flushPromises()
    expect(apiMock.listWithdrawals).toHaveBeenLastCalledWith(
      expect.objectContaining({ source_type: 'affiliate' }),
    )
    wrapper.unmount()
  })
})
