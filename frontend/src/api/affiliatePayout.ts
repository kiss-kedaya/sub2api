import { apiClient } from './client'
import { newClientID } from './tickets'
import type {
  CreateWithdrawalRequest,
  PayoutAccount,
  PayoutTranslateFn,
  PayoutVerifyPurpose,
  PayoutWithdrawalAdapter,
  SendPayoutVerifyCodeResponse,
  UpdatePayoutAccountRequest,
  UploadPayoutAlipayQRRequest,
  WithdrawalListParams,
  WithdrawalListResponse,
  WithdrawalMutationResponse,
} from '@/types/payout'
import { extractPayoutErrorMessage } from '@/utils/payoutFormat'

export async function getAffiliatePayoutAccount(): Promise<PayoutAccount> {
  const { data } = await apiClient.get<PayoutAccount>('/user/aff/payout-account')
  return data
}

export async function fetchAffiliatePayoutAlipayQRBlob(
  signal?: AbortSignal,
  expectedSha256?: string,
): Promise<Blob> {
  const { data } = await apiClient.get<Blob>('/user/aff/payout-account/alipay-qr', {
    responseType: 'blob',
    ...(expectedSha256 ? { params: { sha256: expectedSha256 } } : {}),
    signal,
  })
  return data
}

export async function sendAffiliatePayoutVerifyCode(
  purpose?: PayoutVerifyPurpose,
): Promise<SendPayoutVerifyCodeResponse> {
  const body = purpose ? { purpose } : {}
  const { data } = await apiClient.post<SendPayoutVerifyCodeResponse>(
    '/user/aff/payout-account/send-verify-code',
    body,
  )
  return data
}

export async function updateAffiliatePayoutAccount(
  payload: UpdatePayoutAccountRequest,
): Promise<PayoutAccount> {
  const { data } = await apiClient.put<PayoutAccount>('/user/aff/payout-account', payload)
  return data
}

export async function uploadAffiliatePayoutAlipayQR(
  payload: UploadPayoutAlipayQRRequest,
  signal?: AbortSignal,
): Promise<PayoutAccount> {
  const form = new FormData()
  form.append('file', payload.file)
  if (payload.alipay_account_name !== undefined) {
    form.append('alipay_account_name', payload.alipay_account_name)
  }
  form.append('verify_method', payload.verify_method)
  if (payload.verify_code !== undefined && payload.verify_code.trim() !== '') {
    form.append('verify_code', payload.verify_code.trim())
  }
  const { data } = await apiClient.post<PayoutAccount>('/user/aff/payout-account/alipay-qr', form, {
    headers: { 'Content-Type': 'multipart/form-data' },
    signal,
  })
  return data
}

export async function listAffiliateWithdrawals(
  params?: WithdrawalListParams,
): Promise<WithdrawalListResponse> {
  const { data } = await apiClient.get<WithdrawalListResponse>('/user/aff/withdrawals', {
    params,
  })
  return data
}

export async function createAffiliateWithdrawal(
  payload: CreateWithdrawalRequest,
): Promise<WithdrawalMutationResponse> {
  const key = payload.idempotency_key?.trim() || newClientID()
  const trimmedCode = (payload.email_code ?? payload.verify_code ?? '').trim()
  const body: CreateWithdrawalRequest = {
    amount: payload.amount,
    payout_method: payload.payout_method,
    ...(payload.owner_note?.trim() ? { owner_note: payload.owner_note.trim() } : {}),
    ...(payload.expected_payout_version?.trim()
      ? { expected_payout_version: payload.expected_payout_version.trim() }
      : {}),
    ...(trimmedCode
      ? {
          email_code: trimmedCode,
          verify_method: payload.verify_method || 'email_code',
        }
      : {}),
    idempotency_key: key,
  }
  const { data } = await apiClient.post<WithdrawalMutationResponse>('/user/aff/withdrawals', body, {
    headers: { 'Idempotency-Key': key },
  })
  return data
}

export async function cancelAffiliateWithdrawal(id: number): Promise<WithdrawalMutationResponse> {
  const { data } = await apiClient.post<WithdrawalMutationResponse>(`/user/aff/withdrawals/${id}/cancel`)
  return data
}

export async function fetchAffiliateWithdrawalAlipayQRBlob(
  id: number,
  signal?: AbortSignal,
): Promise<Blob> {
  const { data } = await apiClient.get<Blob>(`/user/aff/withdrawals/${id}/alipay-qr`, {
    responseType: 'blob',
    signal,
  })
  return data
}

export function formatAffiliatePayoutError(
  error: unknown,
  fallback: string,
  t: PayoutTranslateFn,
): string {
  return extractPayoutErrorMessage(error, fallback, t, 'payoutWithdrawals.errors')
}

export const affiliatePayoutAdapter: PayoutWithdrawalAdapter = {
  getPayoutAccount: getAffiliatePayoutAccount,
  sendVerifyCode: sendAffiliatePayoutVerifyCode,
  updatePayoutAccount: updateAffiliatePayoutAccount,
  uploadAlipayQR: uploadAffiliatePayoutAlipayQR,
  fetchPayoutAlipayQRBlob: fetchAffiliatePayoutAlipayQRBlob,
  listWithdrawals: listAffiliateWithdrawals,
  createWithdrawal: createAffiliateWithdrawal,
  cancelWithdrawal: cancelAffiliateWithdrawal,
  fetchWithdrawalAlipayQRBlob: fetchAffiliateWithdrawalAlipayQRBlob,
  formatError: formatAffiliatePayoutError,
  requireEmailCodeOnWithdrawWithout2FA: true,
}

export const affiliatePayoutAPI = {
  getPayoutAccount: getAffiliatePayoutAccount,
  fetchPayoutAlipayQRBlob: fetchAffiliatePayoutAlipayQRBlob,
  sendVerifyCode: sendAffiliatePayoutVerifyCode,
  updatePayoutAccount: updateAffiliatePayoutAccount,
  uploadAlipayQR: uploadAffiliatePayoutAlipayQR,
  listWithdrawals: listAffiliateWithdrawals,
  createWithdrawal: createAffiliateWithdrawal,
  cancelWithdrawal: cancelAffiliateWithdrawal,
  fetchWithdrawalAlipayQRBlob: fetchAffiliateWithdrawalAlipayQRBlob,
}

export default affiliatePayoutAPI
