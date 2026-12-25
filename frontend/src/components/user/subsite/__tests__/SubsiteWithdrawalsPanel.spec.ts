import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import SubsiteWithdrawalsPanel, { __resetUnresolvedWithdrawalStoreForTest } from '../SubsiteWithdrawalsPanel.vue'
import type {
  SubsitePayoutAccount,
  SubsiteWithdrawalItem,
  SubsiteWithdrawalListResponse,
} from '@/api/subsiteAdmin'

const {
  apiMock,
  passkeyApiMock,
  showSuccessMock,
  showErrorMock,
  copyToClipboardMock,
} = vi.hoisted(() => ({
  apiMock: {
    getSubsitePayoutAccount: vi.fn(),
    sendSubsitePayoutVerifyCode: vi.fn(),
    updateSubsitePayoutAccount: vi.fn(),
    uploadSubsitePayoutAlipayQR: vi.fn(),
    fetchSubsitePayoutAlipayQRBlob: vi.fn(),
    listSubsiteWithdrawals: vi.fn(),
    createSubsiteWithdrawal: vi.fn(),
    cancelSubsiteWithdrawal: vi.fn(),
    fetchSubsiteWithdrawalAlipayQRBlob: vi.fn(),
  },
  passkeyApiMock: {
    isSupported: vi.fn(() => true),
    stepUp: vi.fn(),
  },
  showSuccessMock: vi.fn(),
  showErrorMock: vi.fn(),
  copyToClipboardMock: vi.fn(),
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
    te: (key: string) => key.startsWith('subsiteAdmin.errors.'),
    locale: { value: 'en' },
  }),
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showSuccess: showSuccessMock,
    showError: showErrorMock,
  }),
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({
    user: { id: 901 },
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

vi.mock('@/api/passkey', () => ({
  passkeyAPI: passkeyApiMock,
}))

vi.mock('@/api/crypto', () => ({
  getCryptoCreditRate: vi.fn().mockResolvedValue({
    enabled: true,
    mode: 'okx_c2c',
    source: 'okx_c2c',
    base_rate: 6.66,
    effective_rate: 6.66,
    bonus_percent: 0,
  }),
}))

const VALID_TRC20_ADDR = 'TQn9Y2khEsLJW1ChVWFMSMeRDow5KcbLSE'
const VALID_EVM_ADDR = '0x71C7656EC7ab88b098defB751B7401B5f6d8976F'
const VALID_SOLANA_ADDR = '9xQeWvG816bUx9EPjHmaT23yvVM2ZWbrrpZb9PusVFin'

function makePayoutAccount(overrides: Partial<SubsitePayoutAccount> = {}): SubsitePayoutAccount {
  return {
    usdt_configured: true,
    usdt_network: 'trc20',
    usdt_address: VALID_TRC20_ADDR,
    usdt_label: 'Main TRC20',
    usdt_version: 'ver-usdt-001',
    alipay_configured: true,
    alipay_account_name: 'Owner Alipay',
    alipay_qr_mime: 'image/png',
    alipay_qr_sha256: 'abcdef1234567890abcdef1234567890',
    alipay_qr_width: 320,
    alipay_qr_height: 320,
    alipay_qr_updated_at: '2026-12-08T06:00:00Z',
    alipay_version: 'ver-alipay-001',
    last_verified_method: 'totp',
    last_verified_at: '2026-12-08T06:00:00Z',
    updated_at: '2026-12-08T06:00:00Z',
    verification: {
      owner_email_masked: 'o***@partner.test',
      email_available: true,
      totp_enabled: true,
      passkey_enabled: false,
    },
    ...overrides,
  }
}

const sampleWithdrawals: SubsiteWithdrawalItem[] = [
  {
    id: 101,
    request_no: 'WD-20261208-0001',
    subsite_id: 12,
    owner_user_id: 901,
    amount: 128.5,
    payout_method: 'alipay',
    snapshot_alipay_account_name: 'Owner Alipay',
    has_snapshot_alipay_qr: true,
    snapshot_alipay_qr_mime: 'image/png',
    snapshot_alipay_qr_sha256: '11223344556677889900aabbccddeeff',
    owner_note: 'December settlement',
    status: 'pending',
    created_at: '2026-12-08T05:00:00Z',
    updated_at: '2026-12-08T05:00:00Z',
  },
  {
    id: 102,
    request_no: 'WD-20261207-0002',
    subsite_id: 12,
    owner_user_id: 901,
    amount: 420,
    payout_method: 'usdt',
    snapshot_usdt_network: 'trc20',
    snapshot_usdt_address: VALID_TRC20_ADDR,
    snapshot_usdt_label: 'Main TRC20',
    has_snapshot_alipay_qr: false,
    status: 'paid',
    payout_reference: '0xtxhashdemoref99887766',
    paid_at: '2026-12-07T14:20:00Z',
    created_at: '2026-12-07T10:00:00Z',
    updated_at: '2026-12-07T14:20:00Z',
  },
  {
    id: 103,
    request_no: 'WD-20261206-0003',
    subsite_id: 12,
    owner_user_id: 901,
    amount: 50,
    payout_method: 'alipay',
    snapshot_alipay_account_name: 'Owner Alipay',
    has_snapshot_alipay_qr: false,
    status: 'rejected',
    reject_reason: 'QR image blurry',
    created_at: '2026-12-06T09:00:00Z',
    updated_at: '2026-12-06T12:00:00Z',
  },
]

function makeListResponse(overrides: Partial<SubsiteWithdrawalListResponse> = {}): SubsiteWithdrawalListResponse {
  return {
    items: sampleWithdrawals,
    total: sampleWithdrawals.length,
    page: 1,
    page_size: 20,
    pages: 1,
    summary: {
      available_commission: 320.5,
      frozen_commission: 48.25,
      pending_withdrawal: 128.5,
      total_withdrawn: 420,
      debt_balance: 0,
      min_withdrawal_amount: 10,
      pending_count: 1,
    },
    ...overrides,
  }
}

function mountPanel(readOnly = false) {
  return mount(SubsiteWithdrawalsPanel, {
    props: { readOnly },
    global: {
      stubs: {
        BaseDialog: {
          props: ['show', 'title', 'width'],
          emits: ['close'],
          template:
            '<div v-if="show" data-testid="base-dialog"><h3>{{ title }}</h3><slot /><slot name="footer" /><button data-testid="dialog-close-stub" @click="$emit(\'close\')">close</button></div>',
        },
        ConfirmDialog: {
          props: ['show', 'title', 'message', 'danger'],
          emits: ['confirm', 'cancel'],
          template:
            '<div v-if="show" data-testid="confirm-dialog"><p>{{ message }}</p><button data-testid="confirm-yes" @click="$emit(\'confirm\')">yes</button><button data-testid="confirm-no" @click="$emit(\'cancel\')">no</button></div>',
        },
        Select: {
          props: ['modelValue', 'options'],
          emits: ['update:modelValue'],
          template: '<div class="select-stub" />',
        },
        SearchInput: {
          props: ['modelValue', 'placeholder'],
          emits: ['update:modelValue', 'search'],
          template:
            '<input class="search-stub" :value="modelValue" @input="$emit(\'update:modelValue\', $event.target.value); $emit(\'search\', $event.target.value)" />',
        },
        DataTable: {
          props: ['columns', 'data', 'loading', 'rowKey'],
          template: `
            <div data-testid="withdrawals-table-stub">
              <div v-if="!data || data.length === 0" data-testid="withdrawals-empty-slot"><slot name="empty" /></div>
              <div v-for="row in data" :key="row.id" :data-testid="'withdrawal-row-' + row.id">
                <slot name="cell-request" :row="row" />
                <slot name="cell-amount" :row="row" />
                <slot name="cell-payout" :row="row" />
                <slot name="cell-status" :row="row" />
                <slot name="cell-receipt" :row="row" />
                <slot name="cell-actions" :row="row" />
              </div>
            </div>
          `,
        },
        Pagination: {
          props: ['page', 'total', 'pageSize'],
          template: '<div data-testid="withdrawals-pagination-stub" />',
        },
        EmptyState: {
          props: ['title', 'actionText'],
          emits: ['action'],
          template: '<div data-testid="empty-state-stub">{{ title }}</div>',
        },
      },
    },
  })
}

describe('SubsiteWithdrawalsPanel', () => {
  let blobSeq = 0
  let createObjectURLSpy: ReturnType<typeof vi.fn>
  let revokeObjectURLSpy: ReturnType<typeof vi.fn>
  const originalCreateObjectURL = URL.createObjectURL
  const originalRevokeObjectURL = URL.revokeObjectURL

  beforeEach(() => {
    vi.clearAllMocks()
    __resetUnresolvedWithdrawalStoreForTest()
    blobSeq = 0
    createObjectURLSpy = vi.fn(() => `blob:test-qr-${++blobSeq}`)
    revokeObjectURLSpy = vi.fn()
    URL.createObjectURL = createObjectURLSpy as unknown as typeof URL.createObjectURL
    URL.revokeObjectURL = revokeObjectURLSpy as unknown as typeof URL.revokeObjectURL

    apiMock.getSubsitePayoutAccount.mockResolvedValue(makePayoutAccount())
    apiMock.fetchSubsitePayoutAlipayQRBlob.mockResolvedValue(new Blob(['png-bytes'], { type: 'image/png' }))
    apiMock.fetchSubsiteWithdrawalAlipayQRBlob.mockResolvedValue(new Blob(['snapshot-png'], { type: 'image/png' }))
    apiMock.listSubsiteWithdrawals.mockResolvedValue(makeListResponse())
    apiMock.sendSubsitePayoutVerifyCode.mockResolvedValue({
      cooldown_seconds: 60,
      expires_in_seconds: 600,
      masked_email: 'o***@partner.test',
    })
    apiMock.updateSubsitePayoutAccount.mockResolvedValue(makePayoutAccount())
    apiMock.uploadSubsitePayoutAlipayQR.mockResolvedValue(makePayoutAccount())
    apiMock.createSubsiteWithdrawal.mockResolvedValue({
      withdrawal: {
        ...sampleWithdrawals[0],
        id: 201,
        request_no: 'WD-20261208-0201',
        payout_method: 'usdt',
        amount: 160.25,
      },
      wallet: {
        frozen_commission: 48.25,
        available_commission: 160.25,
        total_earned: 800,
        debt_balance: 0,
        owner_balance: 100,
        pending_withdrawal: 288.75,
        total_withdrawn: 420,
      },
    })
    apiMock.cancelSubsiteWithdrawal.mockResolvedValue({
      withdrawal: { ...sampleWithdrawals[0], status: 'cancelled' },
      wallet: {
        frozen_commission: 48.25,
        available_commission: 449,
        total_earned: 800,
        debt_balance: 0,
        owner_balance: 100,
        pending_withdrawal: 0,
        total_withdrawn: 420,
      },
    })
  })

  afterEach(() => {
    vi.useRealTimers()
    URL.createObjectURL = originalCreateObjectURL
    URL.revokeObjectURL = originalRevokeObjectURL
  })

  it('renders 4 wallet KPIs, USDT & Alipay payout cards, authenticated QR blob, and revokes ObjectURL on unmount', async () => {
    const wrapper = mountPanel()
    await flushPromises()

    expect(wrapper.get('[data-testid="kpi-available-commission"]').text()).toContain('$320.50')
    expect(wrapper.get('[data-testid="kpi-pending-withdrawal"]').text()).toContain('$128.50')
    expect(wrapper.find('[data-testid="kpi-pending-count-badge"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="kpi-frozen-commission"]').text()).toContain('$48.25')
    expect(wrapper.get('[data-testid="kpi-total-withdrawn"]').text()).toContain('$420.00')

    expect(wrapper.get('[data-testid="usdt-address-display"]').text()).toBe(VALID_TRC20_ADDR)
    await wrapper.get('[data-testid="copy-usdt-address-btn"]').trigger('click')
    expect(copyToClipboardMock).toHaveBeenCalledWith(VALID_TRC20_ADDR)

    expect(apiMock.fetchSubsitePayoutAlipayQRBlob).toHaveBeenCalledTimes(1)
    expect(wrapper.get('[data-testid="payout-alipay-qr-img"]').attributes('src')).toBe('blob:test-qr-1')

    wrapper.unmount()
    expect(revokeObjectURLSpy).toHaveBeenCalledWith('blob:test-qr-1')
  })

  it('validates USDT addresses client-side across TRC20, ERC20, and Solana networks', async () => {
    const wrapper = mountPanel()
    await flushPromises()

    await wrapper.get('[data-testid="edit-usdt-btn"]').trigger('click')
    await flushPromises()

    const addrInput = wrapper.get('[data-testid="usdt-address-input"]')
    await addrInput.setValue('not-a-valid-trc20')
    expect(wrapper.find('[data-testid="usdt-address-error"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="usdt-save-submit-btn"]').attributes('disabled')).toBeDefined()

    // Switch to ERC20 and reject zero address
    await wrapper.get('[data-testid="usdt-network-erc20"]').trigger('click')
    await addrInput.setValue('0x0000000000000000000000000000000000000000')
    expect(wrapper.find('[data-testid="usdt-address-error"]').exists()).toBe(true)

    await addrInput.setValue(VALID_EVM_ADDR)
    expect(wrapper.find('[data-testid="usdt-address-error"]').exists()).toBe(false)

    // Switch to Solana and verify Base58 validation
    await wrapper.get('[data-testid="usdt-network-solana"]').trigger('click')
    await addrInput.setValue('short')
    expect(wrapper.find('[data-testid="usdt-address-error"]').exists()).toBe(true)

    await addrInput.setValue(VALID_SOLANA_ADDR)
    expect(wrapper.find('[data-testid="usdt-address-error"]').exists()).toBe(false)

    wrapper.unmount()
  })

  it('sends email verification code with 60s countdown and saves USDT when 2FA is disabled', async () => {
    vi.useFakeTimers()
    apiMock.getSubsitePayoutAccount.mockResolvedValue(
      makePayoutAccount({
        usdt_configured: false,
        usdt_network: '',
        usdt_address: '',
        usdt_label: '',
        alipay_configured: false,
        verification: {
          owner_email_masked: 'o***@partner.test',
          email_available: true,
          totp_enabled: false,
          passkey_enabled: false,
        },
      }),
    )

    const wrapper = mountPanel()
    await flushPromises()

    await wrapper.get('[data-testid="edit-usdt-btn"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="verify-no-totp-tip"]').exists()).toBe(true)
    const sendBtn = wrapper.get('[data-testid="send-payout-verify-code-btn"]')
    await sendBtn.trigger('click')
    await flushPromises()

    expect(apiMock.sendSubsitePayoutVerifyCode).toHaveBeenCalledTimes(1)
    expect(sendBtn.attributes('disabled')).toBeDefined()
    expect(sendBtn.text()).toContain('60')

    vi.advanceTimersByTime(5000)
    await flushPromises()
    expect(sendBtn.text()).toContain('55')

    await wrapper.get('[data-testid="usdt-address-input"]').setValue(VALID_TRC20_ADDR)
    await wrapper.get('[data-testid="usdt-label-input"]').setValue('Exchange Wallet')
    await wrapper.get('[data-testid="payout-verify-code-input"]').setValue('654321')
    await wrapper.get('#subsite-usdt-payout-form').trigger('submit')
    await flushPromises()

    expect(apiMock.updateSubsitePayoutAccount).toHaveBeenCalledWith({
      usdt_network: 'trc20',
      usdt_address: VALID_TRC20_ADDR,
      usdt_label: 'Exchange Wallet',
      verify_method: 'email_code',
      verify_code: '654321',
    })
    expect(showSuccessMock).toHaveBeenCalled()

    vi.advanceTimersByTime(56000)
    await flushPromises()
    wrapper.unmount()
  })

  it('defaults to 2FA TOTP verification when enabled and saves USDT payout account', async () => {
    const wrapper = mountPanel()
    await flushPromises()

    await wrapper.get('[data-testid="edit-usdt-btn"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="verify-method-totp"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="send-payout-verify-code-btn"]').exists()).toBe(false)

    await wrapper.get('[data-testid="usdt-address-input"]').setValue(VALID_TRC20_ADDR)
    await wrapper.get('[data-testid="payout-verify-code-input"]').setValue('112233')
    await wrapper.get('#subsite-usdt-payout-form').trigger('submit')
    await flushPromises()

    expect(apiMock.updateSubsitePayoutAccount).toHaveBeenCalledWith({
      usdt_network: 'trc20',
      usdt_address: VALID_TRC20_ADDR,
      usdt_label: 'Main TRC20',
      verify_method: 'totp',
      verify_code: '112233',
    })
    wrapper.unmount()
  })

  it('rejects SVG uploads and uploads valid PNG Alipay QR with verification', async () => {
    const wrapper = mountPanel()
    await flushPromises()

    await wrapper.get('[data-testid="upload-alipay-qr-btn"]').trigger('click')
    await flushPromises()

    const fileInput = wrapper.get('[data-testid="alipay-qr-file-input"]').element as HTMLInputElement

    // Reject SVG
    const svgFile = new File(['<svg></svg>'], 'bad.svg', { type: 'image/svg+xml' })
    Object.defineProperty(fileInput, 'files', { value: [svgFile], configurable: true })
    await wrapper.get('[data-testid="alipay-qr-file-input"]').trigger('change')
    await flushPromises()

    expect(wrapper.find('[data-testid="alipay-file-error"]').exists()).toBe(true)
    expect(showErrorMock).toHaveBeenCalled()
    expect(wrapper.find('[data-testid="alipay-selected-preview"]').exists()).toBe(false)
    expect(apiMock.uploadSubsitePayoutAlipayQR).not.toHaveBeenCalled()

    // Accept valid PNG
    const pngFile = new File([new Uint8Array([137, 80, 78, 71])], 'alipay-qr.png', { type: 'image/png' })
    Object.defineProperty(fileInput, 'files', { value: [pngFile], configurable: true })
    await wrapper.get('[data-testid="alipay-qr-file-input"]').trigger('change')
    await flushPromises()

    expect(wrapper.find('[data-testid="alipay-file-error"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="alipay-selected-preview"]').exists()).toBe(true)

    await wrapper.get('[data-testid="alipay-account-name-input"]').setValue('Alice Alipay')
    await wrapper.get('[data-testid="alipay-verify-code-input"]').setValue('778899')
    await wrapper.get('#subsite-alipay-qr-form').trigger('submit')
    await flushPromises()

    expect(apiMock.uploadSubsitePayoutAlipayQR).toHaveBeenCalledWith({
      file: pngFile,
      alipay_account_name: 'Alice Alipay',
      verify_method: 'totp',
      verify_code: '778899',
    })
    wrapper.unmount()
  })

  it('submits withdrawal with locked snapshot preview, quick percentage pill, idempotency key, and emits overview-changed', async () => {
    const wrapper = mountPanel()
    await flushPromises()

    await wrapper.get('[data-testid="open-withdrawal-apply-btn"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="withdrawal-apply-modal"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="apply-snapshot-preview"]').text()).toContain(VALID_TRC20_ADDR)

    await wrapper.get('[data-testid="apply-quick-50"]').trigger('click')
    await wrapper.get('[data-testid="apply-owner-note-input"]').setValue('Urgent payout please')
    await wrapper.get('#subsite-withdrawal-apply-form').trigger('submit')
    await flushPromises()

    expect(apiMock.createSubsiteWithdrawal).toHaveBeenCalledTimes(1)
    const callArg = apiMock.createSubsiteWithdrawal.mock.calls[0][0]
    expect(callArg.amount).toBe(160)
    expect(callArg.payout_method).toBe('usdt')
    expect(callArg.owner_note).toBe('Urgent payout please')
    expect(callArg.expected_payout_version).toBe('ver-usdt-001')
    expect(typeof callArg.idempotency_key).toBe('string')
    expect(callArg.idempotency_key.length).toBeGreaterThan(8)
    expect(wrapper.emitted('overview-changed')).toBeTruthy()

    wrapper.unmount()
  })

  it('supports Passkey-only verification, preserves idempotency key on unchanged retry, invalidates stale QR on replacement fetch failure, and reloads on payout-version conflict', async () => {
    passkeyApiMock.isSupported.mockReturnValue(true)
    passkeyApiMock.stepUp.mockResolvedValue({ verified: true, factor: 'passkey', expires_at: 0, expires_in: 300 })

    // 1. Passkey-only owner (no TOTP, no email_available) can verify with Passkey and save without verify_code
    const passkeyOnlyVerification = {
      owner_email_masked: 'o***@partner.test',
      email_available: false,
      totp_enabled: false,
      passkey_enabled: true,
    }
    apiMock.getSubsitePayoutAccount.mockResolvedValue(
      makePayoutAccount({
        verification: passkeyOnlyVerification,
      }),
    )
    apiMock.updateSubsitePayoutAccount.mockResolvedValueOnce(
      makePayoutAccount({
        verification: passkeyOnlyVerification,
      }),
    )

    const wrapper = mountPanel()
    await flushPromises()

    await wrapper.get('[data-testid="edit-usdt-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="payout-verify-passkey-box"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="payout-verify-code-input"]').exists()).toBe(false)

    await wrapper.get('[data-testid="verify-passkey-btn"]').trigger('click')
    await flushPromises()
    expect(passkeyApiMock.stepUp).toHaveBeenCalledTimes(1)

    await wrapper.get('[data-testid="usdt-address-input"]').setValue(VALID_TRC20_ADDR)
    await wrapper.get('#subsite-usdt-payout-form').trigger('submit')
    await flushPromises()

    expect(apiMock.updateSubsitePayoutAccount).toHaveBeenCalledWith({
      usdt_network: 'trc20',
      usdt_address: VALID_TRC20_ADDR,
      usdt_label: 'Main TRC20',
      verify_method: 'passkey',
    })

    // 2. Replacement Alipay QR upload invalidates & revokes previous preview URL when replacement blob fetch fails
    const originalQrSrc = wrapper.get('[data-testid="payout-alipay-qr-img"]').attributes('src')
    expect(originalQrSrc).toBeTruthy()
    apiMock.uploadSubsitePayoutAlipayQR.mockResolvedValueOnce(
      makePayoutAccount({
        alipay_account_name: 'New Recipient',
        alipay_qr_sha256: 'newsha99999999999999999999999999',
        alipay_qr_updated_at: '2026-12-08T09:00:00Z',
        alipay_version: 'ver-alipay-002',
        verification: passkeyOnlyVerification,
      }),
    )
    apiMock.fetchSubsitePayoutAlipayQRBlob.mockRejectedValueOnce(new Error('503 temporary'))

    await wrapper.get('[data-testid="upload-alipay-qr-btn"]').trigger('click')
    await flushPromises()
    const fileInput = wrapper.get('[data-testid="alipay-qr-file-input"]').element as HTMLInputElement
    const pngFile = new File([new Uint8Array([137, 80, 78, 71])], 'new-qr.png', { type: 'image/png' })
    Object.defineProperty(fileInput, 'files', { value: [pngFile], configurable: true })
    await wrapper.get('[data-testid="alipay-qr-file-input"]').trigger('change')
    await wrapper.get('[data-testid="alipay-verify-passkey-btn"]').trigger('click')
    await flushPromises()
    await wrapper.get('#subsite-alipay-qr-form').trigger('submit')
    await flushPromises()

    expect(revokeObjectURLSpy).toHaveBeenCalledWith(originalQrSrc)
    expect(wrapper.find('[data-testid="payout-alipay-qr-img"]').exists()).toBe(false)

    // 3. Cent-precision guard blocks 3-decimal input; idempotency key stays unchanged when re-selecting same method or retrying after timeout; 409 payout-changed reloads payout account
    await wrapper.get('[data-testid="open-withdrawal-apply-btn"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="apply-amount-input"]').setValue('20.005')
    await flushPromises()
    expect(wrapper.find('[data-testid="apply-amount-error"]').exists()).toBe(true)

    await wrapper.get('[data-testid="apply-amount-input"]').setValue('20')
    await flushPromises()

    apiMock.createSubsiteWithdrawal
      .mockRejectedValueOnce(new Error('network timeout'))
      .mockRejectedValueOnce({ response: { status: 409, data: { reason: 'SUBSITE_PAYOUT_ACCOUNT_CHANGED' } } })

    await wrapper.get('#subsite-withdrawal-apply-form').trigger('submit')
    await flushPromises()
    const firstKey = apiMock.createSubsiteWithdrawal.mock.calls[0][0].idempotency_key

    // Re-clicking already-selected USDT card must NOT regenerate idempotency key
    await wrapper.get('[data-testid="apply-method-usdt"]').trigger('click')
    await wrapper.get('#subsite-withdrawal-apply-form').trigger('submit')
    await flushPromises()
    const secondKey = apiMock.createSubsiteWithdrawal.mock.calls[1][0].idempotency_key
    expect(secondKey).toBe(firstKey)
    expect(apiMock.getSubsitePayoutAccount).toHaveBeenCalledTimes(2)

    wrapper.unmount()
  })

  it('preserves unresolved withdrawal attempt across unmount/remount, keeps it when another withdrawal succeeds, and allows retry after balance drops', async () => {
    const wrapper = mountPanel()
    await flushPromises()

    await wrapper.get('[data-testid="open-withdrawal-apply-btn"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="apply-amount-input"]').setValue('30')
    apiMock.createSubsiteWithdrawal.mockRejectedValueOnce(new Error('gateway timeout'))
    await wrapper.get('#subsite-withdrawal-apply-form').trigger('submit')
    await flushPromises()

    const unresolvedKey = apiMock.createSubsiteWithdrawal.mock.calls[0][0].idempotency_key
    expect(wrapper.find('[data-testid="apply-unresolved-attempt-banner"]').exists()).toBe(true)

    // Submit a DIFFERENT amount ($20) successfully: must NOT clear the unresolved $30 attempt
    await wrapper.get('[data-testid="apply-amount-input"]').setValue('20')
    await wrapper.get('#subsite-withdrawal-apply-form').trigger('submit')
    await flushPromises()

    // Unmount and remount (simulating finance subtab switch) with lower available balance ($15 < $30)
    wrapper.unmount()
    apiMock.listSubsiteWithdrawals.mockResolvedValue(
      makeListResponse({
        summary: {
          available_commission: 15,
          frozen_commission: 0,
          pending_withdrawal: 20,
          total_withdrawn: 0,
          debt_balance: 0,
          min_withdrawal_amount: 10,
          pending_count: 1,
        },
      }),
    )
    const remounted = mountPanel()
    await flushPromises()
    await remounted.get('[data-testid="open-withdrawal-apply-btn"]').trigger('click')
    await flushPromises()

    // Unresolved $30 attempt survived unmount AND stays preserved on 429 rate-limit before succeeding
    apiMock.createSubsiteWithdrawal.mockRejectedValueOnce({ response: { status: 429, data: { message: 'rate limited' } } })
    const retryBtn = remounted.get(`[data-testid="retry-unresolved-attempt-${unresolvedKey}"]`)
    await retryBtn.trigger('click')
    await flushPromises()
    expect(remounted.find(`[data-testid="retry-unresolved-attempt-${unresolvedKey}"]`).exists()).toBe(true)

    await remounted.get(`[data-testid="retry-unresolved-attempt-${unresolvedKey}"]`).trigger('click')
    await flushPromises()

    const lastCall = apiMock.createSubsiteWithdrawal.mock.calls.at(-1)?.[0]
    expect(lastCall).toMatchObject({
      amount: 30,
      payout_method: 'usdt',
      idempotency_key: unresolvedKey,
      expected_payout_version: 'ver-usdt-001',
    })

    remounted.unmount()
  })

  it('blocks withdrawal requests when refund debt is outstanding', async () => {
    apiMock.listSubsiteWithdrawals.mockResolvedValue(
      makeListResponse({
        summary: {
          available_commission: 120,
          frozen_commission: 0,
          pending_withdrawal: 0,
          total_withdrawn: 0,
          debt_balance: 25.5,
          min_withdrawal_amount: 10,
          pending_count: 0,
        },
      }),
    )

    const wrapper = mountPanel()
    await flushPromises()

    expect(wrapper.find('[data-testid="withdrawal-debt-alert"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="open-withdrawal-apply-btn"]').attributes('disabled')).toBeDefined()
    wrapper.unmount()
  })

  it('opens authenticated QR snapshot lightbox with white quiet-zone frame and cancels pending withdrawal', async () => {
    const wrapper = mountPanel()
    await flushPromises()

    // Non-pending rows must not render cancel button; rejected row displays reject reason
    expect(wrapper.find('[data-testid="cancel-withdrawal-101"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="cancel-withdrawal-102"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="cancel-withdrawal-103"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="withdrawal-reject-reason-103"]').text()).toContain('QR image blurry')

    // Open snapshot QR lightbox for row 101
    await wrapper.get('[data-testid="view-withdrawal-qr-101"]').trigger('click')
    await flushPromises()

    expect(apiMock.fetchSubsiteWithdrawalAlipayQRBlob).toHaveBeenCalledWith(101, expect.any(AbortSignal))
    expect(wrapper.find('[data-testid="qr-lightbox-white-frame"]').exists()).toBe(true)
    const snapshotSrc = wrapper.get('[data-testid="qr-lightbox-img"]').attributes('src')
    expect(snapshotSrc).toBe('blob:test-qr-2')

    // Close lightbox and verify owned snapshot URL is revoked (while payout card blob-1 stays alive)
    await wrapper.get('[data-testid="dialog-close-stub"]').trigger('click')
    await flushPromises()
    expect(revokeObjectURLSpy).toHaveBeenCalledWith('blob:test-qr-2')
    expect(revokeObjectURLSpy).not.toHaveBeenCalledWith('blob:test-qr-1')

    // Cancel pending withdrawal 101
    await wrapper.get('[data-testid="cancel-withdrawal-101"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="confirm-dialog"]').exists()).toBe(true)

    await wrapper.get('[data-testid="confirm-yes"]').trigger('click')
    await flushPromises()
    expect(apiMock.cancelSubsiteWithdrawal).toHaveBeenCalledWith(101)
    expect(wrapper.emitted('overview-changed')).toBeTruthy()

    wrapper.unmount()
  })

  it('forwards wallet paid_withdrawn and clawback_deducted and renders split KPI without conflating clawbacks with payouts', async () => {
    let resolveList!: (value: SubsiteWithdrawalListResponse) => void
    apiMock.listSubsiteWithdrawals.mockImplementation(
      () =>
        new Promise<SubsiteWithdrawalListResponse>((resolve) => {
          resolveList = resolve
        }),
    )

    const wrapper = mount(SubsiteWithdrawalsPanel, {
      props: {
        readOnly: false,
        wallet: {
          frozen_commission: 0,
          available_commission: 12.5,
          total_earned: 13.34,
          debt_balance: 0,
          owner_balance: 100,
          pending_withdrawal: 0,
          total_withdrawn: 0.84,
          paid_withdrawn: 0,
          clawback_deducted: 0.84,
        },
      },
      global: {
        stubs: {
          BaseDialog: true,
          ConfirmDialog: true,
          Select: true,
          SearchInput: true,
          DataTable: true,
          Pagination: true,
          EmptyState: true,
        },
      },
    })
    await flushPromises()

    // Initial summary from wallet prop immediately reflects $0.00 paid + $0.84 clawback note.
    expect(wrapper.get('[data-testid="kpi-total-withdrawn"]').text()).toContain('$0.00')
    expect(wrapper.get('[data-testid="kpi-clawback-deducted-note"]').text()).toContain('$0.84')

    resolveList(
      makeListResponse({
        summary: {
          available_commission: 12.5,
          frozen_commission: 0,
          pending_withdrawal: 0,
          total_withdrawn: 0.84,
          paid_withdrawn: 0,
          clawback_deducted: 0.84,
          debt_balance: 0,
          min_withdrawal_amount: 10,
          pending_count: 0,
        },
      }),
    )
    await flushPromises()

    expect(wrapper.get('[data-testid="kpi-total-withdrawn"]').text()).toContain('$0.00')
    expect(wrapper.get('[data-testid="kpi-clawback-deducted-note"]').text()).toContain('$0.84')
    wrapper.unmount()
  })
})
