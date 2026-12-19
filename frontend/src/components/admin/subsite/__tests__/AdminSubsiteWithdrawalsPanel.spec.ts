import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import AdminSubsiteWithdrawalsPanel from '@/components/admin/withdrawals/AdminWithdrawalsPanel.vue'
import type { AdminSubsiteWithdrawalItem, AdminSubsiteWithdrawalListResponse } from '@/api/admin/subsites'

const { apiMock, showSuccessMock, showErrorMock, mockAuthUser } = vi.hoisted(() => ({
  apiMock: {
    listWithdrawals: vi.fn(),
    fetchWithdrawalAlipayQRBlob: vi.fn(),
    approveWithdrawal: vi.fn(),
    markWithdrawalPaid: vi.fn(),
    rejectWithdrawal: vi.fn(),
  },
  showSuccessMock: vi.fn(),
  showErrorMock: vi.fn(),
  mockAuthUser: { id: 1 },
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
    user: mockAuthUser,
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

const SAMPLE_TRC20_ADDRESS = 'TBXoTbWzjcYRJctYNGakstXYqrgjMP9gpR'
const SAMPLE_ERC20_ADDRESS = '0x11223344556677889900aabbccddeeff00112233'

const SAMPLE_ITEMS: AdminSubsiteWithdrawalItem[] = [
  {
    id: 7101,
    request_no: 'WD202612080001',
    subsite_id: 101,
    subsite_name: 'Partner Demo AI',
    owner_user_id: 900001,
    owner_email: 'owner@example.test',
    owner_username: 'OwnerOne',
    amount: 128.5,
    payout_method: 'alipay',
    snapshot_alipay_account_name: 'Demo Alipay Recipient',
    has_snapshot_alipay_qr: true,
    snapshot_alipay_qr_mime: 'image/png',
    snapshot_alipay_qr_sha256: '4d9f1a8c2b7e6d5c3a1f0e8b9c7d6a5f4e3d2c1b0a9f8e7d6c5b4a3f2e1d0c9b',
    owner_note: 'Weekly settlement via Alipay',
    status: 'pending',
    reviewed_by: null,
    reviewed_at: null,
    paid_by: null,
    paid_at: null,
    created_at: '2026-12-08T06:00:00Z',
    updated_at: '2026-12-08T06:00:00Z',
  },
  {
    id: 7102,
    request_no: 'WD202612080002',
    subsite_id: 101,
    subsite_name: 'Partner Demo AI',
    owner_user_id: 900001,
    owner_email: 'owner@example.test',
    owner_username: 'OwnerOne',
    amount: 260,
    payout_method: 'usdt',
    snapshot_usdt_network: 'trc20',
    snapshot_usdt_address: SAMPLE_TRC20_ADDRESS,
    snapshot_usdt_label: 'Main TRC20 Wallet',
    has_snapshot_alipay_qr: false,
    owner_note: 'Please use TRC20',
    status: 'pending',
    reviewed_by: null,
    reviewed_at: null,
    paid_by: null,
    paid_at: null,
    created_at: '2026-12-08T05:00:00Z',
    updated_at: '2026-12-08T05:00:00Z',
  },
  {
    id: 7103,
    request_no: 'WD202612070003',
    subsite_id: 101,
    subsite_name: 'Partner Demo AI',
    owner_user_id: 900001,
    owner_email: 'owner@example.test',
    owner_username: 'OwnerOne',
    amount: 95,
    payout_method: 'usdt',
    snapshot_usdt_network: 'erc20',
    snapshot_usdt_address: SAMPLE_ERC20_ADDRESS,
    snapshot_usdt_label: 'ERC20 Wallet',
    has_snapshot_alipay_qr: false,
    status: 'approved',
    reviewed_by: 1,
    reviewed_by_email: 'admin@example.test',
    reviewed_at: '2026-12-07T10:00:00Z',
    paid_by: null,
    paid_at: null,
    admin_note: 'Approved for manual transfer',
    created_at: '2026-12-07T08:00:00Z',
    updated_at: '2026-12-07T10:00:00Z',
  },
  {
    id: 7104,
    request_no: 'WD202612040004',
    subsite_id: 101,
    subsite_name: 'Partner Demo AI',
    owner_user_id: 900001,
    owner_email: 'owner@example.test',
    owner_username: 'OwnerOne',
    amount: 420,
    payout_method: 'usdt',
    snapshot_usdt_network: 'trc20',
    snapshot_usdt_address: SAMPLE_TRC20_ADDRESS,
    has_snapshot_alipay_qr: false,
    status: 'paid',
    reviewed_by: 1,
    reviewed_by_email: 'admin@example.test',
    reviewed_at: '2026-12-04T09:00:00Z',
    paid_by: 1,
    paid_by_email: 'admin@example.test',
    paid_at: '2026-12-04T10:00:00Z',
    payout_reference: 'demo-tx-hash-9a8b7c6d',
    admin_note: 'Paid on TRC20',
    created_at: '2026-12-04T08:00:00Z',
    updated_at: '2026-12-04T10:00:00Z',
  },
]

function makeListResponse(items = SAMPLE_ITEMS): AdminSubsiteWithdrawalListResponse {
  return {
    items: items.map((item) => ({ ...item })),
    total: items.length,
    page: 1,
    page_size: 20,
    pages: 1,
    summary: {
      pending_count: 2,
      approved_count: 1,
      pending_amount: 388.5,
      approved_amount: 95,
      paid_total_amount: 420,
    },
  }
}

function mountPanel(props?: { visible?: boolean }) {
  return mount(AdminSubsiteWithdrawalsPanel, {
    props,
    global: {
      stubs: {
        BaseDialog: {
          props: ['show', 'title', 'width'],
          emits: ['close'],
          template:
            '<div v-if="show" data-testid="base-dialog"><h3>{{ title }}</h3><button type="button" data-testid="base-dialog-close" @click="$emit(\'close\')">close</button><slot /><slot name="footer" /></div>',
        },
        Select: {
          props: ['modelValue', 'options'],
          emits: ['update:modelValue'],
          template:
            '<select :value="modelValue" @change="$emit(\'update:modelValue\', ($event.target).value)"><option v-for="opt in options" :key="opt.value" :value="opt.value">{{ opt.label }}</option></select>',
        },
      },
    },
  })
}

describe('AdminSubsiteWithdrawalsPanel', () => {
  const createObjectUrlMock = vi.fn()
  const revokeObjectUrlMock = vi.fn()
  const clipboardWriteTextMock = vi.fn()

  beforeEach(() => {
    Object.values(apiMock).forEach((fn) => fn.mockReset())
    showSuccessMock.mockReset()
    showErrorMock.mockReset()
    createObjectUrlMock.mockReset()
    revokeObjectUrlMock.mockReset()
    clipboardWriteTextMock.mockReset()
    mockAuthUser.id = 1

    let urlSeq = 0
    createObjectUrlMock.mockImplementation(() => `blob:demo-qr-${++urlSeq}`)
    clipboardWriteTextMock.mockResolvedValue(undefined)

    vi.stubGlobal('URL', {
      ...URL,
      createObjectURL: createObjectUrlMock,
      revokeObjectURL: revokeObjectUrlMock,
    })
    Object.defineProperty(window, 'isSecureContext', {
      configurable: true,
      value: true,
    })
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText: clipboardWriteTextMock },
    })

    apiMock.listWithdrawals.mockResolvedValue(makeListResponse())
    apiMock.fetchWithdrawalAlipayQRBlob.mockResolvedValue(new Blob(['png'], { type: 'image/png' }))
    apiMock.approveWithdrawal.mockResolvedValue({ ...SAMPLE_ITEMS[1], status: 'approved' })
    apiMock.markWithdrawalPaid.mockResolvedValue({ ...SAMPLE_ITEMS[2], status: 'paid' })
    apiMock.rejectWithdrawal.mockResolvedValue({ ...SAMPLE_ITEMS[1], status: 'rejected', reject_reason: 'Bad address' })
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('renders summary KPI strip, emits pending-count-change, and filters by status and payout method', async () => {
    const wrapper = mountPanel()
    await flushPromises()

    expect(apiMock.listWithdrawals).toHaveBeenCalledTimes(1)
    expect(wrapper.emitted('pending-count-change')).toEqual([[2]])

    expect(wrapper.get('[data-testid="admin-withdrawals-kpi-pending"]').text()).toContain('$388.50')
    expect(wrapper.get('[data-testid="admin-withdrawals-kpi-approved"]').text()).toContain('$95.00')
    expect(wrapper.get('[data-testid="admin-withdrawals-kpi-obligation"]').text()).toContain('$483.50')
    expect(wrapper.get('[data-testid="admin-withdrawals-kpi-paid"]').text()).toContain('$420.00')

    await wrapper.get('[data-testid="admin-withdrawals-status-pill-pending"]').trigger('click')
    await flushPromises()
    expect(apiMock.listWithdrawals).toHaveBeenLastCalledWith(
      expect.objectContaining({ page: 1, status: 'pending' }),
    )

    await wrapper.get('[data-testid="admin-withdrawals-method-select"]').setValue('alipay')
    await flushPromises()
    expect(apiMock.listWithdrawals).toHaveBeenLastCalledWith(
      expect.objectContaining({ page: 1, status: 'pending', payout_method: 'alipay' }),
    )

    await wrapper.get('[data-testid="admin-withdrawals-reset-filters"]').trigger('click')
    await flushPromises()
    expect(apiMock.listWithdrawals).toHaveBeenLastCalledWith(
      expect.objectContaining({ page: 1, status: undefined, payout_method: undefined }),
    )

    wrapper.unmount()
  })

  it('loads Alipay QR via authenticated blob inside white quiet-zone and revokes objectURL on close and unmount', async () => {
    const wrapper = mountPanel()
    await flushPromises()

    await wrapper.get('[data-testid="admin-withdrawal-review-btn-7101"]').trigger('click')
    await flushPromises()

    expect(apiMock.fetchWithdrawalAlipayQRBlob).toHaveBeenCalledWith(7101)
    expect(createObjectUrlMock).toHaveBeenCalledTimes(1)

    const qrContainer = wrapper.get('[data-testid="admin-withdrawal-qr-container"]')
    expect(qrContainer.classes()).toContain('bg-white')
    expect(wrapper.get('[data-testid="admin-withdrawal-qr-img"]').attributes('src')).toBe('blob:demo-qr-1')

    await wrapper.get('[data-testid="base-dialog-close"]').trigger('click')
    expect(revokeObjectUrlMock).toHaveBeenCalledWith('blob:demo-qr-1')

    // Re-open and unmount to ensure onUnmounted also cleans up active object URLs
    await wrapper.get('[data-testid="admin-withdrawal-review-btn-7101"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="admin-withdrawal-qr-img"]').attributes('src')).toBe('blob:demo-qr-2')

    wrapper.unmount()
    expect(revokeObjectUrlMock).toHaveBeenCalledWith('blob:demo-qr-2')
  })

  it('displays USDT network warning badge and copies destination address in review modal', async () => {
    const wrapper = mountPanel()
    await flushPromises()

    await wrapper.get('[data-testid="admin-withdrawal-review-btn-7102"]').trigger('click')
    await flushPromises()

    expect(apiMock.fetchWithdrawalAlipayQRBlob).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="admin-withdrawal-usdt-network-warning"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="admin-withdrawal-modal-network-badge"]').text()).toContain(
      'admin.subsites.withdrawals.networks.trc20',
    )
    expect(wrapper.get('[data-testid="admin-withdrawal-modal-usdt-address"]').text()).toContain(SAMPLE_TRC20_ADDRESS)

    await wrapper.get('[data-testid="admin-withdrawal-copy-address-btn"]').trigger('click')
    await flushPromises()
    expect(clipboardWriteTextMock).toHaveBeenCalledWith(SAMPLE_TRC20_ADDRESS)
    expect(showSuccessMock).toHaveBeenCalledWith('admin.subsites.withdrawals.actions.copied')

    wrapper.unmount()
  })

  it('enforces 2-step approve-and-lock before manual payout and supports mark-paid on approved withdrawals', async () => {
    const wrapper = mountPanel()
    await flushPromises()

    // 1. Pending withdrawal defaults to approve-only (pay shortcut is not offered before claim/lock)
    await wrapper.get('[data-testid="admin-withdrawal-review-btn-7101"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="admin-withdrawal-mode-pay"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="admin-withdrawal-mode-approve-only"]').exists()).toBe(true)
    await wrapper.get('[data-testid="admin-withdrawal-admin-note-input"]').setValue('Locked for afternoon transfer')
    // Submit via the modal footer submit button (form="admin-withdrawal-action-form")
    const submitBtn = wrapper.get('[data-testid="admin-withdrawal-submit-btn"]')
    expect(submitBtn.attributes('form')).toBe('admin-withdrawal-action-form')
    await wrapper.get('#admin-withdrawal-action-form').trigger('submit')
    await flushPromises()

    expect(apiMock.approveWithdrawal).toHaveBeenCalledWith(7101, {
      mark_paid: false,
      admin_note: 'Locked for afternoon transfer',
    })
    expect(showSuccessMock).toHaveBeenCalledWith('admin.subsites.withdrawals.modal.approveSuccess')

    // 2. Claimed (approved) withdrawal owned by current admin (id=1) allows mark-paid AND confirmed-unpaid reject recovery (no approve-only)
    await wrapper.get('[data-testid="admin-withdrawal-review-btn-7103"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="admin-withdrawal-mode-approve-only"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="admin-withdrawal-mode-reject"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="admin-withdrawal-mode-pay"]').exists()).toBe(true)
    await wrapper.get('[data-testid="admin-withdrawal-payout-ref-input"]').setValue('0xerc20tx999')
    await wrapper.get('#admin-withdrawal-action-form').trigger('submit')
    await flushPromises()

    expect(apiMock.markWithdrawalPaid).toHaveBeenCalledWith(7103, {
      payout_reference: '0xerc20tx999',
      admin_note: 'Approved for manual transfer',
    })
    expect(showSuccessMock).toHaveBeenCalledWith('admin.subsites.withdrawals.modal.markPaidSuccess')

    // 3. Another admin (id=2) sees read-only claimant notice on an approved claim owned by admin 1
    mockAuthUser.id = 2
    const otherWrapper = mountPanel()
    await flushPromises()
    await otherWrapper.get('[data-testid="admin-withdrawal-review-btn-7103"]').trigger('click')
    await flushPromises()
    expect(otherWrapper.find('[data-testid="admin-withdrawal-action-workspace"]').exists()).toBe(false)
    expect(otherWrapper.find('[data-testid="admin-withdrawal-claimed-other-notice"]').exists()).toBe(true)
    otherWrapper.unmount()

    wrapper.unmount()
  })

  it('shows exact sub-cent precision in payout modal, ignores superseded list responses, applies mutation locally on refresh error, and adopts effective page_size', async () => {
    const exactItem: AdminSubsiteWithdrawalItem = {
      ...SAMPLE_ITEMS[2],
      id: 7199,
      amount: 10.004,
      status: 'approved',
    }
    apiMock.listWithdrawals.mockResolvedValueOnce({
      ...makeListResponse([exactItem]),
      total: 150,
      page: 1,
      page_size: 100,
      pages: 2,
    })

    const wrapper = mountPanel()
    await flushPromises()

    // Exact amount preserved in table & modal; effective page_size=100 adopted by Pagination
    expect(wrapper.text()).toContain('$10.004')
    const paginationStub = wrapper.findComponent({ name: 'Pagination' })
    expect(paginationStub.exists()).toBe(true)
    expect(paginationStub.props('pageSize')).toBe(100)
    apiMock.listWithdrawals.mockResolvedValueOnce({
      ...makeListResponse([exactItem]),
      total: 150,
      page: 2,
      page_size: 100,
      pages: 2,
    })
    paginationStub.vm.$emit('update:page', 2)
    await flushPromises()
    expect(apiMock.listWithdrawals).toHaveBeenLastCalledWith(
      expect.objectContaining({ page: 2, page_size: 100 }),
    )
    await wrapper.get('[data-testid="admin-withdrawal-review-btn-7199"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="admin-withdrawal-modal-amount"]').text()).toContain('$10.004')

    // Apply mutation locally even when follow-up list refresh fails
    apiMock.markWithdrawalPaid.mockResolvedValueOnce({ ...exactItem, status: 'paid', payout_reference: 'tx-exact' })
    apiMock.listWithdrawals.mockRejectedValueOnce(new Error('network blip'))
    await wrapper.get('[data-testid="admin-withdrawal-payout-ref-input"]').setValue('tx-exact')
    await wrapper.get('#admin-withdrawal-action-form').trigger('submit')
    await flushPromises()

    // Row 7199 should now be read-only detail (paid) instead of stale actionable review button
    expect(wrapper.find('[data-testid="admin-withdrawal-review-btn-7199"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="admin-withdrawal-detail-btn-7199"]').exists()).toBe(true)

    // Superseded list request must not overwrite newer filter result
    let resolveSlow!: (v: AdminSubsiteWithdrawalListResponse) => void
    const slowPromise = new Promise<AdminSubsiteWithdrawalListResponse>((resolve) => {
      resolveSlow = resolve
    })
    apiMock.listWithdrawals
      .mockReturnValueOnce(slowPromise)
      .mockResolvedValueOnce(makeListResponse([SAMPLE_ITEMS[3]]))

    await wrapper.get('[data-testid="admin-withdrawals-status-pill-pending"]').trigger('click')
    await wrapper.get('[data-testid="admin-withdrawals-status-pill-paid"]').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('WD202612040004')

    resolveSlow(makeListResponse([SAMPLE_ITEMS[0]]))
    await flushPromises()
    expect(wrapper.text()).toContain('WD202612040004')
    expect(wrapper.text()).not.toContain('WD202612080001')

    wrapper.unmount()
  })

  it('requires non-empty reject_reason before rejecting and shows read-only audit trail for paid items', async () => {
    const wrapper = mountPanel()
    await flushPromises()

    await wrapper.get('[data-testid="admin-withdrawal-review-btn-7102"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="admin-withdrawal-mode-reject"]').trigger('click')
    expect(wrapper.find('[data-testid="admin-withdrawal-reject-warning"]').exists()).toBe(true)

    // Empty reason is blocked client-side
    await wrapper.get('#admin-withdrawal-action-form').trigger('submit')
    await flushPromises()
    expect(apiMock.rejectWithdrawal).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="admin-withdrawal-reject-reason-error"]').exists()).toBe(true)

    // Non-empty reason succeeds
    await wrapper.get('[data-testid="admin-withdrawal-reject-reason-input"]').setValue('Invalid destination wallet')
    await wrapper.get('[data-testid="admin-withdrawal-admin-note-input"]').setValue('Asked owner to re-verify')
    await wrapper.get('#admin-withdrawal-action-form').trigger('submit')
    await flushPromises()

    expect(apiMock.rejectWithdrawal).toHaveBeenCalledWith(7102, {
      reject_reason: 'Invalid destination wallet',
      admin_note: 'Asked owner to re-verify',
    })
    expect(showSuccessMock).toHaveBeenCalledWith('admin.subsites.withdrawals.modal.rejectSuccess')

    // Paid withdrawal opens read-only audit trail with copyable payout reference
    await wrapper.get('[data-testid="admin-withdrawal-detail-btn-7104"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="admin-withdrawal-action-workspace"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="admin-withdrawal-audit-trail"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="admin-withdrawal-audit-reference"]').text()).toContain('demo-tx-hash-9a8b7c6d')

    wrapper.unmount()
  })

  it('uses synchronous iOS copy inside modal and shares Alipay QR via Web Share API on iOS', async () => {
    const origUA = navigator.userAgent
    const origShare = (navigator as any).share
    const origCanShare = (navigator as any).canShare
    const origExecCommand = (document as any).execCommand
    const shareMock = vi.fn().mockResolvedValue(undefined)
    const canShareMock = vi.fn().mockReturnValue(true)
    const execCommandMock = vi.fn().mockReturnValue(true)
    const anchorClickSpy = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})

    try {
      Object.defineProperty(navigator, 'userAgent', {
        configurable: true,
        value: 'Mozilla/5.0 (iPhone; CPU iPhone OS 18_2 like Mac OS X) AppleWebKit/605.1.15 Mobile/15E148 Safari/604.1',
      })
      Object.defineProperty(navigator, 'share', { configurable: true, value: shareMock })
      Object.defineProperty(navigator, 'canShare', { configurable: true, value: canShareMock })
      ;(document as any).execCommand = execCommandMock
      clipboardWriteTextMock.mockRejectedValue(new Error('iOS WebKit denied'))

      const wrapper = mountPanel()
      await flushPromises()

      // 1. Copy USDT address synchronously on iOS without failing on rejected Clipboard API
      await wrapper.get('[data-testid="admin-withdrawal-review-btn-7102"]').trigger('click')
      await flushPromises()
      await wrapper.get('[data-testid="admin-withdrawal-copy-address-btn"]').trigger('click')
      await flushPromises()

      expect(execCommandMock).toHaveBeenCalledWith('copy')
      expect(clipboardWriteTextMock).not.toHaveBeenCalled()
      expect(showSuccessMock).toHaveBeenCalledWith('admin.subsites.withdrawals.actions.copied')
      expect(showErrorMock).not.toHaveBeenCalled()

      // 2. Open Alipay QR on iOS -> shows iOS save hint and uses navigator.share({ files })
      await wrapper.get('[data-testid="admin-withdrawal-review-btn-7101"]').trigger('click')
      await flushPromises()
      expect(wrapper.find('[data-testid="admin-withdrawal-ios-qr-hint"]').exists()).toBe(true)
      expect(wrapper.get('[data-testid="admin-withdrawal-qr-download"]').text()).toContain(
        'admin.subsites.withdrawals.actions.saveQr',
      )

      await wrapper.get('[data-testid="admin-withdrawal-qr-download"]').trigger('click')
      await flushPromises()
      expect(canShareMock).toHaveBeenCalledTimes(1)
      expect(shareMock).toHaveBeenCalledTimes(1)
      const sharedArg = shareMock.mock.calls[0]?.[0] as { files?: File[] }
      expect(sharedArg.files).toHaveLength(1)
      expect(sharedArg.files?.[0]?.name).toBe('WD202612080001.png')
      expect(anchorClickSpy).not.toHaveBeenCalled()

      // 3. Cancel share sheet (AbortError) stays silent
      const abortErr = Object.assign(new Error('cancelled'), { name: 'AbortError' })
      shareMock.mockRejectedValueOnce(abortErr)
      await wrapper.get('[data-testid="admin-withdrawal-qr-download"]').trigger('click')
      await flushPromises()
      expect(showErrorMock).not.toHaveBeenCalled()

      // 4. Unsupported canShare on iOS shows long-press hint instead of silent <a download>
      canShareMock.mockReturnValueOnce(false)
      await wrapper.get('[data-testid="admin-withdrawal-qr-download"]').trigger('click')
      await flushPromises()
      expect(showErrorMock).toHaveBeenCalledWith('admin.subsites.withdrawals.modal.alipaySaveIosFallbackHint')
      expect(anchorClickSpy).not.toHaveBeenCalled()

      wrapper.unmount()
    } finally {
      anchorClickSpy.mockRestore()
      Object.defineProperty(navigator, 'userAgent', { configurable: true, value: origUA })
      Object.defineProperty(navigator, 'share', { configurable: true, value: origShare })
      Object.defineProperty(navigator, 'canShare', { configurable: true, value: origCanShare })
      if (origExecCommand === undefined) {
        delete (document as any).execCommand
      } else {
        ;(document as any).execCommand = origExecCommand
      }
    }
  })

  it('keeps anchor download with sanitized filename on desktop for Alipay QR', async () => {
    const anchorClickSpy = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
    let capturedDownload = ''
    anchorClickSpy.mockImplementation(function (this: HTMLAnchorElement) {
      capturedDownload = this.download
    })

    try {
      const weirdItem: AdminSubsiteWithdrawalItem = {
        ...SAMPLE_ITEMS[0],
        id: 7188,
        request_no: 'WD/2026:12*08',
      }
      apiMock.listWithdrawals.mockResolvedValueOnce(makeListResponse([weirdItem]))

      const wrapper = mountPanel()
      await flushPromises()
      await wrapper.get('[data-testid="admin-withdrawal-review-btn-7188"]').trigger('click')
      await flushPromises()
      expect(wrapper.find('[data-testid="admin-withdrawal-ios-qr-hint"]').exists()).toBe(false)

      await wrapper.get('[data-testid="admin-withdrawal-qr-download"]').trigger('click')
      await flushPromises()
      expect(anchorClickSpy).toHaveBeenCalledTimes(1)
      expect(capturedDownload).toBe('WD_2026_12_08.png')
      wrapper.unmount()
    } finally {
      anchorClickSpy.mockRestore()
    }
  })
})
