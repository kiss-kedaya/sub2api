import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import PayoutWithdrawalsPanel, { __resetUnresolvedWithdrawalStoreForTest } from '../PayoutWithdrawalsPanel.vue'
import { formatUsd, normalizePayoutErrorCode } from '@/utils/payoutFormat'
import { formatSubsiteUsd } from '@/utils/subsiteFormat'
import zhPayoutWithdrawals from '@/i18n/locales/zh/payoutWithdrawals'
import enPayoutWithdrawals from '@/i18n/locales/en/payoutWithdrawals'
import type {
  PayoutAccount,
  PayoutWithdrawalAdapter,
  WithdrawalItem,
  WithdrawalListResponse,
} from '@/types/payout'

const { passkeyApiMock, showSuccessMock, showErrorMock, copyToClipboardMock } = vi.hoisted(() => ({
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
    te: (key: string) => key.startsWith('payoutWithdrawals.errors.'),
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
    user: { id: 777 },
  }),
}))

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({
    copyToClipboard: copyToClipboardMock,
  }),
}))

vi.mock('@/api/passkey', () => ({
  passkeyAPI: passkeyApiMock,
}))

const VALID_TRC20_ADDR = 'TQn9Y2khEsLJW1ChVWFMSMeRDow5KcbLSE'

function makeAccount(overrides: Partial<PayoutAccount> = {}): PayoutAccount {
  return {
    usdt_configured: true,
    usdt_network: 'trc20',
    usdt_address: VALID_TRC20_ADDR,
    usdt_label: 'Rebate TRC20',
    usdt_version: 'ver-usdt-aff-1',
    alipay_configured: false,
    alipay_account_name: '',
    alipay_qr_updated_at: null,
    last_verified_method: 'email_code',
    last_verified_at: '2026-12-18T06:00:00Z',
    updated_at: '2026-12-18T06:00:00Z',
    verification: {
      owner_email_masked: 'u***@example.test',
      email_available: true,
      totp_enabled: false,
      passkey_enabled: false,
    },
    ...overrides,
  }
}

const sampleItems: WithdrawalItem[] = [
  {
    id: 501,
    request_no: 'AW202612180001',
    source_type: 'affiliate',
    owner_user_id: 777,
    amount: 25,
    payout_method: 'usdt',
    snapshot_usdt_network: 'trc20',
    snapshot_usdt_address: VALID_TRC20_ADDR,
    snapshot_usdt_label: 'Rebate TRC20',
    has_snapshot_alipay_qr: false,
    owner_note: 'Monthly rebate payout',
    status: 'pending',
    created_at: '2026-12-18T05:00:00Z',
    updated_at: '2026-12-18T05:00:00Z',
  },
]

function makeListResponse(overrides: Partial<WithdrawalListResponse> = {}): WithdrawalListResponse {
  return {
    items: sampleItems,
    total: sampleItems.length,
    page: 1,
    page_size: 20,
    pages: 1,
    summary: {
      available_commission: 120.5,
      frozen_commission: 15,
      pending_withdrawal: 25,
      total_withdrawn: 80,
      debt_balance: 0,
      min_withdrawal_amount: 10,
      pending_count: 1,
    },
    ...overrides,
  }
}

function createMockAdapter(overrides: Partial<PayoutWithdrawalAdapter> = {}) {
  const adapter: PayoutWithdrawalAdapter = {
    getPayoutAccount: vi.fn().mockResolvedValue(makeAccount()),
    sendVerifyCode: vi.fn().mockResolvedValue({
      cooldown_seconds: 60,
      expires_in_seconds: 600,
      masked_email: 'u***@example.test',
    }),
    updatePayoutAccount: vi.fn().mockResolvedValue(makeAccount()),
    uploadAlipayQR: vi.fn().mockResolvedValue(makeAccount()),
    fetchPayoutAlipayQRBlob: vi.fn().mockResolvedValue(new Blob(['png'], { type: 'image/png' })),
    listWithdrawals: vi.fn().mockResolvedValue(makeListResponse()),
    createWithdrawal: vi.fn().mockResolvedValue({
      withdrawal: { ...sampleItems[0], id: 502, request_no: 'AW202612180002', amount: 30 },
      wallet: {
        available_commission: 90.5,
        frozen_commission: 15,
        pending_withdrawal: 55,
        total_withdrawn: 80,
        debt_balance: 0,
      },
    }),
    cancelWithdrawal: vi.fn().mockResolvedValue({
      withdrawal: { ...sampleItems[0], status: 'cancelled' },
      wallet: {
        available_commission: 145.5,
        frozen_commission: 15,
        pending_withdrawal: 0,
        total_withdrawn: 80,
        debt_balance: 0,
      },
    }),
    fetchWithdrawalAlipayQRBlob: vi.fn().mockResolvedValue(new Blob(['png'], { type: 'image/png' })),
    requireEmailCodeOnWithdrawWithout2FA: true,
    ...overrides,
  }
  return adapter
}

function mountPanel(props: Record<string, unknown>) {
  return mount(PayoutWithdrawalsPanel, {
    props: props as any,
    global: {
      stubs: {
        BaseDialog: {
          props: ['show', 'title', 'width'],
          emits: ['close'],
          template:
            '<div v-if="show" data-testid="base-dialog"><h3>{{ title }}</h3><slot name="title-extra" /><slot /><slot name="footer" /><button data-testid="dialog-close-stub" @click="$emit(\'close\')">close</button></div>',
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
          template:
            '<select :value="modelValue" @change="$emit(\'update:modelValue\', ($event.target).value)"><option v-for="opt in options" :key="opt.value" :value="opt.value">{{ opt.label }}</option></select>',
        },
        Pagination: true,
      },
    },
  })
}

describe('PayoutWithdrawalsPanel (neutral Tier A shared component)', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    sessionStorage.clear()
    __resetUnresolvedWithdrawalStoreForTest()
  })

  afterEach(() => {
    sessionStorage.clear()
    __resetUnresolvedWithdrawalStoreForTest()
  })

  it('requires non-2FA payout_withdraw email code when totp/passkey are unbound and submits email_code', async () => {
    const adapter = createMockAdapter()
    const wrapper = mountPanel({
      adapter,
      storageScope: 'affiliate',
      showHeaderSummary: false,
      formIdPrefix: 'affiliate',
    })
    await flushPromises()

    // Header KPI strip is hidden when showHeaderSummary is false
    expect(wrapper.find('[data-testid="withdrawal-kpi-strip"]').exists()).toBe(false)

    // Open apply modal via compact history apply CTA
    await wrapper.get('[data-testid="open-withdrawal-apply-btn"]').trigger('click')
    await flushPromises()

    // Non-2FA email verification card is visible; 2FA hint is hidden
    expect(wrapper.find('[data-testid="apply-withdraw-verify-card"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="apply-withdraw-2fa-hint"]').exists()).toBe(false)

    // Request verification code with explicit purpose='payout_withdraw'
    await wrapper.get('[data-testid="apply-withdraw-send-code-btn"]').trigger('click')
    await flushPromises()
    expect(adapter.sendVerifyCode).toHaveBeenCalledWith('payout_withdraw')

    // Fill amount without email code -> submit button remains disabled
    await wrapper.get('[data-testid="apply-amount-input"]').setValue('30')
    expect(wrapper.get('[data-testid="withdrawal-apply-submit-btn"]').attributes('disabled')).toBeDefined()

    // Enter 6-digit email code -> submit succeeds with email_code & verify_method='email_code'
    await wrapper.get('[data-testid="apply-withdraw-verify-code-input"]').setValue('654321')
    expect(wrapper.get('[data-testid="withdrawal-apply-submit-btn"]').attributes('disabled')).toBeUndefined()

    await wrapper.get('#affiliate-withdrawal-apply-form').trigger('submit')
    await flushPromises()

    expect(adapter.createWithdrawal).toHaveBeenCalledWith(
      expect.objectContaining({
        amount: 30,
        payout_method: 'usdt',
        expected_payout_version: 'ver-usdt-aff-1',
        email_code: '654321',
        verify_method: 'email_code',
        idempotency_key: expect.any(String),
      }),
    )
    wrapper.unmount()
  })

  it('shows 2FA Step-Up hint instead of email code card when user has 2FA enabled', async () => {
    const adapter = createMockAdapter({
      getPayoutAccount: vi.fn().mockResolvedValue(
        makeAccount({
          verification: {
            owner_email_masked: 'u***@example.test',
            email_available: true,
            totp_enabled: true,
            passkey_enabled: false,
          },
        }),
      ),
    })
    const wrapper = mountPanel({
      adapter,
      storageScope: 'affiliate',
      formIdPrefix: 'affiliate',
    })
    await flushPromises()

    await wrapper.get('[data-testid="open-withdrawal-apply-btn"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="apply-withdraw-verify-card"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="apply-withdraw-2fa-hint"]').exists()).toBe(true)

    await wrapper.get('[data-testid="apply-amount-input"]').setValue('20')
    await wrapper.get('#affiliate-withdrawal-apply-form').trigger('submit')
    await flushPromises()

    expect(adapter.createWithdrawal).toHaveBeenCalledWith(
      expect.objectContaining({
        amount: 20,
        payout_method: 'usdt',
        expected_payout_version: 'ver-usdt-aff-1',
        idempotency_key: expect.any(String),
      }),
    )
    expect(adapter.createWithdrawal).toHaveBeenCalledWith(
      expect.not.objectContaining({ email_code: expect.anything() }),
    )
    wrapper.unmount()
  })

  it('scopes unresolved attempt persistence by storageScope in payout_unresolved_withdrawals_v1', async () => {
    const affiliateAdapter = createMockAdapter({
      createWithdrawal: vi.fn().mockRejectedValue({
        code: 'ECONNABORTED',
        message: 'timeout of 30000ms exceeded',
      }),
    })
    const affWrapper = mountPanel({
      adapter: affiliateAdapter,
      storageScope: 'affiliate',
      formIdPrefix: 'affiliate',
    })
    await flushPromises()

    await affWrapper.get('[data-testid="open-withdrawal-apply-btn"]').trigger('click')
    await flushPromises()
    await affWrapper.get('[data-testid="apply-amount-input"]').setValue('30')
    await affWrapper.get('[data-testid="apply-withdraw-verify-code-input"]').setValue('123456')
    await affWrapper.get('#affiliate-withdrawal-apply-form').trigger('submit')
    await flushPromises()

    const persistedRaw = sessionStorage.getItem('payout_unresolved_withdrawals_v1')
    expect(persistedRaw).toBeTruthy()
    expect(persistedRaw).toContain('affiliate:777:')

    // Mounting a subsite-scoped panel for the same user must NOT see the affiliate unresolved attempt
    const subsiteAdapter = createMockAdapter()
    const subWrapper = mountPanel({
      adapter: subsiteAdapter,
      storageScope: 'subsite',
      formIdPrefix: 'subsite',
    })
    await flushPromises()
    expect(subWrapper.find('[data-testid="panel-unresolved-attempt-banner"]').exists()).toBe(false)

    affWrapper.unmount()
    subWrapper.unmount()
  })

  it('requires the withdrawal email code before retrying an unresolved non-2FA affiliate attempt', async () => {
    const createWithdrawal = vi
      .fn()
      .mockRejectedValueOnce({
        code: 'ECONNABORTED',
        message: 'timeout of 30000ms exceeded',
      })
      .mockResolvedValueOnce({
        withdrawal: { ...sampleItems[0], id: 503, request_no: 'AW202612180003' },
        wallet: {},
      })
    const adapter = createMockAdapter({ createWithdrawal })
    const wrapper = mountPanel({
      adapter,
      storageScope: 'affiliate',
      showHeaderSummary: false,
      formIdPrefix: 'affiliate',
    })
    await flushPromises()

    await wrapper.get('[data-testid="open-withdrawal-apply-btn"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="apply-amount-input"]').setValue('30')
    await wrapper.get('[data-testid="apply-withdraw-verify-code-input"]').setValue('123456')
    await wrapper.get('#affiliate-withdrawal-apply-form').trigger('submit')
    await flushPromises()
    expect(createWithdrawal).toHaveBeenCalledTimes(1)

    // Clear the email code and retry from the top-level unresolved banner:
    // it must not send a withdrawal request without the required code.
    await wrapper.get('[data-testid="apply-withdraw-verify-code-input"]').setValue('')
    await wrapper.get('[data-testid^="panel-retry-unresolved-attempt-"]').trigger('click')
    await flushPromises()
    expect(createWithdrawal).toHaveBeenCalledTimes(1)
    expect(showErrorMock).toHaveBeenCalledWith('payoutWithdrawals.applyModal.verify.emailRequired')

    // After entering the code, the retry sends the original idempotency key with email_code.
    await wrapper.get('[data-testid="apply-withdraw-verify-code-input"]').setValue('654321')
    await wrapper.get('[data-testid^="retry-unresolved-attempt-"]').trigger('click')
    await flushPromises()
    expect(createWithdrawal).toHaveBeenCalledTimes(2)
    expect(createWithdrawal).toHaveBeenLastCalledWith(
      expect.objectContaining({
        amount: 30,
        payout_method: 'usdt',
        email_code: '654321',
        verify_method: 'email_code',
      }),
    )
    wrapper.unmount()
  })

  it('allows cancelling pending items in readOnly mode when allowCancelWhenReadOnly is true', async () => {
    const adapter = createMockAdapter()
    const wrapper = mountPanel({
      adapter,
      storageScope: 'affiliate',
      readOnly: true,
      allowCancelWhenReadOnly: true,
      hidePayoutConfig: true,
    })
    await flushPromises()

    expect(wrapper.find('[data-testid="withdrawal-readonly-alert"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="payout-card-usdt"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="cancel-withdrawal-501"]').exists()).toBe(true)

    await wrapper.get('[data-testid="cancel-withdrawal-501"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="confirm-yes"]').trigger('click')
    await flushPromises()

    expect(adapter.cancelWithdrawal).toHaveBeenCalledWith(501)
    wrapper.unmount()
  })

  it('clears unresolved attempt on Step-Up cancel and deterministic 403s, and closes modal + emits overview-changed on AFFILIATE_WALLET_UNIFIED_TO_SUBSITE', async () => {
    const adapter = createMockAdapter()
    const wrapper = mountPanel({
      adapter,
      storageScope: 'affiliate',
      formIdPrefix: 'affiliate',
    })
    await flushPromises()

    // 1. Step-Up cancel clears unresolved attempt without showing false unconfirmed banner or error toast
    const createWithdrawalMock = adapter.createWithdrawal as ReturnType<typeof vi.fn>
    createWithdrawalMock.mockRejectedValueOnce({
      code: 'STEP_UP_CANCELLED',
    })
    await wrapper.get('[data-testid="open-withdrawal-apply-btn"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="apply-amount-input"]').setValue('30')
    await wrapper.get('[data-testid="apply-withdraw-verify-code-input"]').setValue('123456')
    await wrapper.get('#affiliate-withdrawal-apply-form').trigger('submit')
    await flushPromises()
    expect(wrapper.find('[data-testid="apply-unresolved-attempt-banner"]').exists()).toBe(false)
    expect(showErrorMock).not.toHaveBeenCalled()

    // 2. Deterministic 403s (e.g. AFFILIATE_WITHDRAWAL_DISABLED, PAYOUT_EMAIL_FORBIDDEN_WITH_2FA, PAYOUT_PASSKEY_STEP_UP_REQUIRED) clear unresolved attempt
    for (const reason of [
      'AFFILIATE_WITHDRAWAL_DISABLED',
      'PAYOUT_EMAIL_FORBIDDEN_WITH_2FA',
      'PAYOUT_PASSKEY_STEP_UP_REQUIRED',
    ]) {
      createWithdrawalMock.mockRejectedValueOnce({
        response: { status: 403, data: { reason } },
      })
      await wrapper.get('#affiliate-withdrawal-apply-form').trigger('submit')
      await flushPromises()
      expect(wrapper.find('[data-testid="apply-unresolved-attempt-banner"]').exists()).toBe(false)
    }

    // 3. AFFILIATE_WALLET_UNIFIED_TO_SUBSITE closes modal, clears unresolved attempt, and emits overview-changed
    createWithdrawalMock.mockRejectedValueOnce({
      response: { status: 409, data: { reason: 'AFFILIATE_WALLET_UNIFIED_TO_SUBSITE' } },
    })
    await wrapper.get('#affiliate-withdrawal-apply-form').trigger('submit')
    await flushPromises()
    expect(wrapper.find('[data-testid="apply-unresolved-attempt-banner"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="withdrawal-apply-modal"]').exists()).toBe(false)
    expect(wrapper.emitted('overview-changed')).toHaveLength(1)

    wrapper.unmount()
  })

  it('keeps an unresolved attempt when Step-Up is cancelled during retry', async () => {
    const createWithdrawal = vi
      .fn()
      .mockRejectedValueOnce({
        code: 'ECONNABORTED',
        message: 'timeout of 30000ms exceeded',
      })
      .mockRejectedValueOnce({
        code: 'STEP_UP_CANCELLED',
      })
    const adapter = createMockAdapter({
      createWithdrawal,
      getPayoutAccount: vi.fn().mockResolvedValue(
        makeAccount({
          verification: {
            owner_email_masked: 'u***@example.test',
            email_available: true,
            totp_enabled: true,
            passkey_enabled: false,
          },
        }),
      ),
    })
    const wrapper = mountPanel({
      adapter,
      storageScope: 'affiliate',
      showHeaderSummary: false,
      formIdPrefix: 'affiliate',
    })
    await flushPromises()

    await wrapper.get('[data-testid="open-withdrawal-apply-btn"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="apply-amount-input"]').setValue('30')
    await wrapper.get('#affiliate-withdrawal-apply-form').trigger('submit')
    await flushPromises()
    expect(createWithdrawal).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="panel-unresolved-attempt-banner"]').exists()).toBe(true)

    const errorCountBeforeRetry = showErrorMock.mock.calls.length
    await wrapper.get('[data-testid^="panel-retry-unresolved-attempt-"]').trigger('click')
    await flushPromises()
    expect(createWithdrawal).toHaveBeenCalledTimes(2)
    expect(wrapper.find('[data-testid="panel-unresolved-attempt-banner"]').exists()).toBe(true)
    expect(showErrorMock.mock.calls.length).toBe(errorCountBeforeRetry)
    wrapper.unmount()
  })

  it('normalizes SUBSITE_* error codes with full PR #1304 key parity and formats negative USD with leading minus', () => {
    expect(normalizePayoutErrorCode('SUBSITE_WITHDRAWAL_APPROVE_FIRST')).toBe('WITHDRAWAL_APPROVE_FIRST')
    expect(normalizePayoutErrorCode('SUBSITE_WITHDRAWAL_CLAIMED_BY_OTHER')).toBe('WITHDRAWAL_CLAIMED_BY_OTHER')
    expect(normalizePayoutErrorCode('SUBSITE_WITHDRAWAL_STATUS_CONFLICT')).toBe('WITHDRAWAL_STATUS_CONFLICT')
    expect(normalizePayoutErrorCode('SUBSITE_WITHDRAWAL_REJECT_REASON_REQUIRED')).toBe('WITHDRAWAL_REJECT_REASON_REQUIRED')
    expect(normalizePayoutErrorCode('SUBSITE_WITHDRAWAL_DEBT_EXISTS')).toBe('WITHDRAWAL_DEBT_EXISTS')
    expect(normalizePayoutErrorCode('SUBSITE_PAYOUT_NOT_CONFIGURED')).toBe('PAYOUT_METHOD_NOT_CONFIGURED')
    expect(normalizePayoutErrorCode('SUBSITE_WITHDRAWAL_NOT_PENDING')).toBe('WITHDRAWAL_NOT_CANCELLABLE')
    expect(normalizePayoutErrorCode('SUBSITE_ALIPAY_QR_DIMENSIONS_TOO_LARGE')).toBe('ALIPAY_QR_DIMENSIONS_TOO_LARGE')
    expect(normalizePayoutErrorCode('AFFILIATE_WALLET_UNIFIED_TO_SUBSITE')).toBe('AFFILIATE_WALLET_UNIFIED')

    const requiredErrorKeys = [
      'PAYOUT_METHOD_INVALID',
      'PAYOUT_USDT_NETWORK_INVALID',
      'PAYOUT_USDT_ADDRESS_INVALID',
      'ALIPAY_QR_UNSUPPORTED',
      'ALIPAY_QR_INVALID',
      'ALIPAY_QR_DIMENSIONS_TOO_LARGE',
      'WITHDRAWAL_AMOUNT_INVALID',
      'WITHDRAWAL_AMOUNT_PRECISION',
      'WITHDRAWAL_IDEMPOTENCY_INVALID',
      'PAYOUT_VERIFY_PURPOSE_INVALID',
      'PAYOUT_TOTP_NOT_ENABLED',
      'INVALID_VERIFY_CODE',
      'VERIFY_CODE_TOO_FREQUENT',
      'VERIFY_CODE_MAX_ATTEMPTS',
      'WITHDRAWAL_APPROVE_FIRST',
      'WITHDRAWAL_CLAIMED_BY_OTHER',
      'WITHDRAWAL_STATUS_CONFLICT',
      'WITHDRAWAL_REJECT_REASON_REQUIRED',
      'WITHDRAWAL_DEBT_EXISTS',
    ] as const
    const zhErrors = zhPayoutWithdrawals.payoutWithdrawals.errors as Record<string, string>
    const enErrors = enPayoutWithdrawals.payoutWithdrawals.errors as Record<string, string>
    for (const key of requiredErrorKeys) {
      expect(zhErrors[key], `missing zh error key ${key}`).toBeTruthy()
      expect(enErrors[key], `missing en error key ${key}`).toBeTruthy()
    }

    expect(formatSubsiteUsd(-1.2, 4)).toBe('-$1.2000')
    expect(formatSubsiteUsd(1.2, 4)).toBe('$1.2000')
    expect(formatUsd(-1.2)).toBe('-$1.20')
    expect(formatUsd(1.2)).toBe('$1.20')
  })

  it('hides minHint and disables withdrawal submission until summary loads', async () => {
    let resolveList!: (res: WithdrawalListResponse) => void
    const pendingList = new Promise<WithdrawalListResponse>((resolve) => {
      resolveList = resolve
    })
    const adapter = createMockAdapter({
      listWithdrawals: vi.fn().mockReturnValue(pendingList),
    })

    const wrapper = mountPanel({
      adapter,
      storageScope: 'subsite',
      showHeaderSummary: true,
      formIdPrefix: 'subsite',
      initialSummary: {
        available_commission: 120.5,
        frozen_commission: 0,
        pending_withdrawal: 0,
        total_withdrawn: 0,
        debt_balance: 0,
        pending_count: 0,
      },
    })
    await flushPromises()

    // While summary is null: KPI minHint hidden and no $10.00 flash.
    expect(wrapper.find('[data-testid="kpi-min-withdrawal-hint"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('$10.00')

    await wrapper.get('[data-testid="open-withdrawal-apply-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="apply-min-withdrawal-hint"]').exists()).toBe(false)
    await wrapper.get('[data-testid="apply-amount-input"]').setValue('5')
    expect(wrapper.find('[data-testid="apply-amount-error"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="withdrawal-apply-submit-btn"]').attributes('disabled')).toBeDefined()

    // Once summary resolves with server min_withdrawal_amount=25, hint and validation activate.
    resolveList(
      makeListResponse({
        summary: {
          available_commission: 120.5,
          frozen_commission: 0,
          pending_withdrawal: 0,
          total_withdrawn: 0,
          debt_balance: 0,
          min_withdrawal_amount: 25,
          pending_count: 0,
        },
      }),
    )
    await flushPromises()

    expect(wrapper.get('[data-testid="kpi-min-withdrawal-hint"]').text()).toContain('$25.00')
    expect(wrapper.get('[data-testid="apply-min-withdrawal-hint"]').text()).toContain('$25.00')
    expect(wrapper.get('[data-testid="apply-amount-error"]').text()).toContain('$25.00')
    expect(wrapper.get('[data-testid="withdrawal-apply-submit-btn"]').attributes('disabled')).toBeDefined()

    wrapper.unmount()
  })

  it('displays real paid_withdrawn instead of total_withdrawn and shows calm clawback note when clawback_deducted > 0', async () => {
    const adapter = createMockAdapter({
      listWithdrawals: vi.fn().mockResolvedValue(
        makeListResponse({
          summary: {
            available_commission: 120.5,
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
      ),
    })

    const wrapper = mountPanel({
      adapter,
      storageScope: 'subsite',
      showHeaderSummary: true,
      formIdPrefix: 'subsite',
    })
    await flushPromises()

    const kpiCard = wrapper.get('[data-testid="kpi-total-withdrawn"]')
    expect(kpiCard.text()).toContain('$0.00')
    const clawbackNote = wrapper.get('[data-testid="kpi-clawback-deducted-note"]')
    expect(clawbackNote.text()).toContain('$0.84')

    wrapper.unmount()
  })

  it('falls back safely to total_withdrawn and hides clawback note on legacy backend responses', async () => {
    const adapter = createMockAdapter({
      listWithdrawals: vi.fn().mockResolvedValue(
        makeListResponse({
          summary: {
            available_commission: 120.5,
            frozen_commission: 15,
            pending_withdrawal: 25,
            total_withdrawn: 80,
            debt_balance: 0,
            min_withdrawal_amount: 10,
            pending_count: 1,
          },
        }),
      ),
    })

    const wrapper = mountPanel({
      adapter,
      storageScope: 'subsite',
      showHeaderSummary: true,
      formIdPrefix: 'subsite',
    })
    await flushPromises()

    expect(wrapper.get('[data-testid="kpi-total-withdrawn"]').text()).toContain('$80.00')
    expect(wrapper.find('[data-testid="kpi-clawback-deducted-note"]').exists()).toBe(false)

    wrapper.unmount()
  })
})
