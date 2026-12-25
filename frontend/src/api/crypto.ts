import { apiClient } from '@/api/client'

// Standalone crypto deposit API (independent of /purchase).

// One asset accepted on a deposit address. `native` marks the chain's mainnet
// coin (ETH on Ethereum, BNB on BSC), which has no token contract.
export interface DepositAsset {
  symbol: string
  native: boolean
  // True when the asset is credited at the market price observed at credit
  // time (ETH, BNB). The page must not render a fixed rate for it.
  market_priced?: boolean
  // Balance units per whole asset under the fixed rate. Null (or absent) for
  // market-priced assets, where a constant rate would misstate the payout.
  rate?: number | null
  // Display-only market quote. Best effort: absent whenever the price feed is
  // unavailable, and never used to compute a credit.
  reference_price_usd?: string | null
}

export interface DepositChain {
  chain: string
  address: string
  tokens: string[]
  // Older backends send only `tokens`; the view then treats every entry as an
  // ERC-20 token so it keeps working unchanged.
  assets?: DepositAsset[]
  // Seconds until a transfer on this chain is credited. Absent on backends
  // that predate the ETA contract; the page then shows no estimate instead of
  // inventing one.
  eta_seconds?: number | null
  // The chain credits as soon as the transfer is detected, and rolls that
  // credit back if the transaction ultimately fails. Absent means "unknown",
  // which is rendered as the regular confirmed-credit flow.
  instant_credit?: boolean
}

export interface SharedDepositChainInfo {
  chain: string
  tokens: string[]
  confirmations?: number
  eta_seconds?: number | null
}

export interface SharedDepositInfo {
  enabled: boolean
  min_amount: number
  max_amount: number
  order_ttl_minutes: number
  amount_step: '0.01' | '0.001' | '0.0001' | string
  max_active_orders_per_user: number
  rate_source?: 'custom' | 'okx_c2c'
  rate?: number | null
  bonus_percent?: number
  rate_updated_at?: string
  chains: SharedDepositChainInfo[]
}

export type SharedDepositOrderStatus = 'pending' | 'confirming' | 'paid' | 'expired' | 'cancelled'

export interface SharedDepositOrder {
  id: number
  order_no: string
  user_id?: number
  chain: string
  token_symbol: string
  token_contract: string
  receive_address: string
  base_amount: string
  payable_amount: string
  credit_rate: string
  credit_base_rate: string
  credit_bonus_percent: string
  credit_rate_source: string
  expected_credit: string
  status: SharedDepositOrderStatus
  tx_hash: string
  log_index: number
  from_address?: string
  block_number?: number
  confirmations: number
  required_confirmations: number
  expires_at: string
  paid_at?: string | null
  cancelled_at?: string | null
  created_at: string
  server_time?: string
}

export interface CreateSharedDepositOrderRequest {
  chain: string
  token: string
  amount: string | number
}

export interface DepositInfo {
  enabled: boolean
  hd_enabled?: boolean
  shared_address?: SharedDepositInfo
  chains: DepositChain[]
  // Deprecated: older backends send one asset-independent rate. New backends
  // send the rate per asset because native coins settle at market price.
  rate?: number
  // Credit thresholds. `min_amount` / `max_amount` are the fields every
  // backend sends; they are the same `credit_min_amount` /
  // `credit_max_amount` configured in the admin panel.
  min_amount: number
  max_amount: number
  // Optional aliases a newer backend may expose verbatim. The page prefers
  // them when present and falls back to min_amount / max_amount otherwise; it
  // never falls back to a hard-coded number, because a threshold invented by
  // the client would reject deposits the backend would have credited.
  credit_min_amount?: number | null
  credit_max_amount?: number | null
  // Stablecoin conversion rate origin ("custom" fixed rate or "okx_c2c" Binance & OKX sell-USDT top-5 trimmed avg).
  rate_source?: 'custom' | 'okx_c2c'
  // RFC3339 timestamp when the cached Binance & OKX C2C rate was last observed.
  rate_updated_at?: string
  // Optional extra bonus percentage applied on top of the base rate (e.g. 1 => +1%).
  bonus_percent?: number
}

// 'slow' is a moderate, still self-healing backlog; 'delayed' is a real delay.
// 'unknown' is the absence of fresh evidence and must not be shown as an alarm.
const DEPOSIT_NETWORK_STATES = ['available', 'slow', 'delayed', 'paused', 'stalled', 'unknown'] as const

export type DepositNetworkState = (typeof DEPOSIT_NETWORK_STATES)[number]

export interface DepositNetworkStatus {
  chain: string
  status: DepositNetworkState
  observed_at?: string
  expires_at?: string
  // Seconds until the chain's backlog is cleared, when the backend can measure
  // it. Only positive values are meaningful; everything else is "no estimate".
  eta_seconds?: number
  // How far the scanner trails the chain head, in seconds.
  backlog_seconds?: number
  // Confirmations a transfer needs on this chain, for transparency. Zero means
  // the chain credits on detection.
  required_confirmations?: number
  // True when HD 0-conf instant credit is active on this chain; its ETA must not
  // be reused as a fallback for Shared-Address mode (which requires full finality).
  instant_credit?: boolean
}

export interface DepositRecord {
  chain: string
  tx_hash: string
  token: string
  amount: string
  status: string
  reason?: string
  created_at: string
  credited: number
  // False means the backend could not resolve the original settlement amount.
  credited_known?: boolean
  // Confirmation progress. Older backends omit these fields; the page then
  // shows the plain status without a progress line.
  confirmations?: number
  required_confirmations?: number
  block_number?: number
  // Instant-credit state. The backend rewrites `status` to "provisional" while a
  // 0-confirmation credit is still inside the risk window, and to "revoked" once
  // the chain invalidated it and the credit was clawed back. Older backends omit
  // these fields, so they are optional.
  provisional?: boolean
  credited_at?: string
  revoked_at?: string
  revoke_reason?: string
}

export async function getDepositInfo(): Promise<DepositInfo> {
  const { data } = await apiClient.get('/crypto/deposit-info')
  const raw = data.data
  if (raw?.shared_address && typeof raw.shared_address === 'object') {
    return {
      ...raw,
      chains: Array.isArray(raw.chains) ? raw.chains : [],
      shared_address: {
        ...raw.shared_address,
        chains: Array.isArray(raw.shared_address.chains) ? raw.shared_address.chains : []
      }
    }
  }
  return { ...raw, chains: Array.isArray(raw.chains) ? raw.chains : [] }
}

function isDepositNetworkState(value: unknown): value is DepositNetworkState {
  return DEPOSIT_NETWORK_STATES.some(status => status === value)
}

// Optional numeric evidence. A malformed field must not discard the whole row:
// the status is still usable, only the estimate is lost.
function optionalNumber(value: unknown): number | undefined {
  const n = typeof value === 'number' ? value : typeof value === 'string' && value.trim() !== '' ? Number(value) : Number.NaN
  return Number.isFinite(n) ? n : undefined
}

export interface PublicCryptoCreditRate {
  enabled: boolean
  mode?: 'custom' | 'okx_c2c' | string
  source?: string
  base_rate?: number | null
  effective_rate?: number | null
  bonus_percent?: number
  observed_at?: string
  custom_rate?: number
  error?: string
}

export async function getCryptoCreditRate(signal?: AbortSignal): Promise<PublicCryptoCreditRate | null> {
  try {
    const { data } = await apiClient.get('/crypto/credit-rate', { signal })
    const raw = data && typeof data === 'object' && 'data' in data ? data.data : data
    if (!raw || typeof raw !== 'object') return null
    const record = raw as Record<string, unknown>
    const enabled = record.enabled !== false
    const baseRate = optionalNumber(record.base_rate) ?? null
    const effectiveRate = optionalNumber(record.effective_rate) ?? null
    const bonusPercent = optionalNumber(record.bonus_percent)
    const customRate = optionalNumber(record.custom_rate)
    return {
      enabled,
      mode: typeof record.mode === 'string' ? record.mode : undefined,
      source: typeof record.source === 'string' ? record.source : undefined,
      base_rate: baseRate,
      effective_rate: effectiveRate,
      ...(bonusPercent !== undefined ? { bonus_percent: bonusPercent } : {}),
      observed_at: typeof record.observed_at === 'string' ? record.observed_at : undefined,
      ...(customRate !== undefined ? { custom_rate: customRate } : {}),
      error: typeof record.error === 'string' ? record.error : undefined,
    }
  } catch {
    return null
  }
}

export async function getDepositNetworkStatus(signal?: AbortSignal): Promise<DepositNetworkStatus[]> {
  const { data } = await apiClient.get<unknown>('/crypto/deposit-network-status', { signal })
  // Crypto's legacy envelope leaves `data` in place; the standard API envelope is
  // already unwrapped by apiClient. A legacy app shell is not status data.
  const payload = data && typeof data === 'object' && 'data' in data ? data.data : data
  if (!payload || typeof payload !== 'object' || !('networks' in payload) || !Array.isArray(payload.networks)) return []

  const networks: unknown[] = payload.networks
  const statuses: DepositNetworkStatus[] = []
  for (const network of networks) {
    if (!network || typeof network !== 'object' || !('chain' in network) ||
        typeof network.chain !== 'string' || !network.chain || !('status' in network) ||
        !isDepositNetworkState(network.status)) continue

    // `null` is how some encoders spell "absent"; both mean no expiry evidence.
    const raw_expires_at = 'expires_at' in network ? network.expires_at : undefined
    if (raw_expires_at !== undefined && raw_expires_at !== null && typeof raw_expires_at !== 'string') continue
    const expires_at = typeof raw_expires_at === 'string' ? raw_expires_at : undefined
    const observed_at = 'observed_at' in network && typeof network.observed_at === 'string' ? network.observed_at : undefined
    const instant_credit = 'instant_credit' in network && typeof network.instant_credit === 'boolean' ? network.instant_credit : undefined
    statuses.push({
      chain: network.chain,
      status: network.status,
      observed_at,
      expires_at,
      eta_seconds: 'eta_seconds' in network ? optionalNumber(network.eta_seconds) : undefined,
      backlog_seconds: 'backlog_seconds' in network ? optionalNumber(network.backlog_seconds) : undefined,
      required_confirmations: 'required_confirmations' in network ? optionalNumber(network.required_confirmations) : undefined,
      ...(instant_credit !== undefined ? { instant_credit } : {})
    })
  }
  return statuses
}

export async function getDepositHistory(signal?: AbortSignal): Promise<DepositRecord[]> {
  const { data } = await apiClient.get('/crypto/deposit-history', { signal })
  return data.data ?? []
}

export type VerifyUserDepositTxStatus =
  | 'credited'
  | 'provisional'
  | 'pending'
  | 'already_credited'
  | 'not_found_yet'
  | 'below_min'
  | 'above_max'

export interface VerifyUserDepositTxRequest {
  chain: string
  tx_hash: string
}

export interface VerifyUserDepositTxResult {
  status: VerifyUserDepositTxStatus
  chain: string
  tx_hash: string
  token?: string
  amount?: string
  credited?: number
  provisional?: boolean
  confirmations?: number
  required_confirmations?: number
  min_amount?: number
  reason?: string
}

export async function verifyUserDepositTx(
  payload: VerifyUserDepositTxRequest
): Promise<VerifyUserDepositTxResult> {
  const { data } = await apiClient.post('/crypto/deposits/verify-tx', payload)
  return data?.data ?? data
}

export async function createSharedDepositOrder(
  payload: CreateSharedDepositOrderRequest
): Promise<SharedDepositOrder> {
  const { data } = await apiClient.post('/crypto/shared-orders', payload)
  return data?.data ?? data
}

export async function getActiveSharedDepositOrders(
  signal?: AbortSignal
): Promise<{ orders: SharedDepositOrder[]; server_time?: string }> {
  const { data } = await apiClient.get('/crypto/shared-orders/active', { signal })
  const body = data?.data ?? data
  return {
    orders: Array.isArray(body?.orders) ? body.orders : [],
    server_time: typeof body?.server_time === 'string' ? body.server_time : undefined
  }
}

export async function listSharedDepositOrders(
  params?: { limit?: number; offset?: number; status?: string },
  signal?: AbortSignal
): Promise<{ items: SharedDepositOrder[]; total: number; server_time?: string }> {
  const query: Record<string, string | number> = {}
  if (params?.limit !== undefined) query.limit = params.limit
  if (params?.offset !== undefined) query.offset = params.offset
  if (params?.status) query.status = params.status
  const { data } = await apiClient.get('/crypto/shared-orders', { params: query, signal })
  const body = data?.data ?? data
  return {
    items: Array.isArray(body?.items) ? body.items : [],
    total: Number.isFinite(Number(body?.total)) ? Number(body.total) : 0,
    server_time: typeof body?.server_time === 'string' ? body.server_time : undefined
  }
}

export async function getSharedDepositOrder(
  id: number,
  signal?: AbortSignal
): Promise<SharedDepositOrder> {
  const { data } = await apiClient.get(`/crypto/shared-orders/${id}`, { signal })
  return data?.data ?? data
}

export async function cancelSharedDepositOrder(id: number): Promise<SharedDepositOrder> {
  const { data } = await apiClient.post(`/crypto/shared-orders/${id}/cancel`)
  return data?.data ?? data
}
