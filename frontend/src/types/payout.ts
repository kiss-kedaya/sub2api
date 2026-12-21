export type PayoutMethod = 'usdt' | 'alipay'
export type UsdtNetwork = 'trc20' | 'erc20' | 'bep20' | 'polygon' | 'solana'
export type WithdrawalStatus = 'pending' | 'approved' | 'paid' | 'rejected' | 'cancelled'
export type PayoutVerifyMethod = 'email_code' | 'totp' | 'passkey'
export type PayoutVerifyPurpose = 'payout_account' | 'payout_withdraw'
export type WithdrawalSourceType = 'subsite' | 'affiliate'

export interface PayoutVerificationInfo {
  owner_email_masked: string
  email_available: boolean
  totp_enabled: boolean
  passkey_enabled: boolean
}

export interface PayoutAccount {
  usdt_configured: boolean
  usdt_network: UsdtNetwork | ''
  usdt_address: string
  usdt_label: string
  usdt_version?: string
  alipay_configured: boolean
  alipay_account_name: string
  alipay_qr_mime?: string
  alipay_qr_sha256?: string
  alipay_qr_width?: number
  alipay_qr_height?: number
  alipay_qr_updated_at?: string | null
  alipay_version?: string
  last_verified_method?: string
  last_verified_at?: string | null
  updated_at?: string | null
  verification: PayoutVerificationInfo
}

export interface SendPayoutVerifyCodeResponse {
  cooldown_seconds: number
  expires_in_seconds: number
  masked_email: string
}

export interface UpdatePayoutAccountRequest {
  usdt_network?: UsdtNetwork | ''
  usdt_address?: string
  usdt_label?: string
  clear_usdt?: boolean
  alipay_account_name?: string
  clear_alipay_qr?: boolean
  verify_method: PayoutVerifyMethod
  verify_code?: string
}

export interface UploadPayoutAlipayQRRequest {
  file: File
  alipay_account_name?: string
  verify_method: PayoutVerifyMethod
  verify_code?: string
}

export interface WithdrawalItem {
  id: number
  request_no: string
  source_type?: WithdrawalSourceType
  owner_user_id: number
  owner_email?: string
  owner_username?: string
  amount: number
  payout_method: PayoutMethod
  snapshot_usdt_network?: UsdtNetwork | ''
  snapshot_usdt_address?: string
  snapshot_usdt_label?: string
  snapshot_alipay_account_name?: string
  has_snapshot_alipay_qr: boolean
  snapshot_alipay_qr_mime?: string
  snapshot_alipay_qr_sha256?: string
  owner_note?: string
  status: WithdrawalStatus
  reviewed_by?: number | null
  reviewed_by_email?: string
  reviewed_at?: string | null
  paid_by?: number | null
  paid_by_email?: string
  paid_at?: string | null
  payout_reference?: string
  reject_reason?: string
  created_at: string
  updated_at: string
}

export interface WithdrawalSummary {
  available_commission: number
  frozen_commission: number
  pending_withdrawal: number
  total_withdrawn: number
  paid_withdrawn?: number
  clawback_deducted?: number
  debt_balance: number
  min_withdrawal_amount: number
  pending_count: number
}

export interface WithdrawalListParams {
  page?: number
  page_size?: number
  status?: WithdrawalStatus | ''
  payout_method?: PayoutMethod | ''
  search?: string
}

export interface WithdrawalListResponse {
  items: WithdrawalItem[]
  total: number
  page: number
  page_size: number
  pages: number
  summary: WithdrawalSummary
}

export interface CreateWithdrawalRequest {
  amount: number
  payout_method: PayoutMethod
  owner_note?: string
  idempotency_key?: string
  expected_payout_version?: string
  email_code?: string
  verify_method?: PayoutVerifyMethod
  verify_code?: string
}

export interface WithdrawalMutationResponse {
  withdrawal: WithdrawalItem
  wallet?: unknown
}

export type PayoutTranslateFn = (key: string, params?: Record<string, unknown>) => string

export interface PayoutWithdrawalAdapter {
  getPayoutAccount: () => Promise<PayoutAccount>
  sendVerifyCode: (purpose?: PayoutVerifyPurpose) => Promise<SendPayoutVerifyCodeResponse>
  updatePayoutAccount: (payload: UpdatePayoutAccountRequest) => Promise<PayoutAccount>
  uploadAlipayQR: (payload: UploadPayoutAlipayQRRequest, signal?: AbortSignal) => Promise<PayoutAccount>
  fetchPayoutAlipayQRBlob: (signal?: AbortSignal, expectedSha256?: string) => Promise<Blob>
  listWithdrawals: (params?: WithdrawalListParams) => Promise<WithdrawalListResponse>
  createWithdrawal: (payload: CreateWithdrawalRequest) => Promise<WithdrawalMutationResponse>
  cancelWithdrawal: (id: number) => Promise<WithdrawalMutationResponse>
  fetchWithdrawalAlipayQRBlob: (id: number, signal?: AbortSignal) => Promise<Blob>
  formatError?: (error: unknown, fallback: string, t: PayoutTranslateFn) => string
  requireEmailCodeOnWithdrawWithout2FA?: boolean
}
