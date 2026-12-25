import { apiClient } from '@/api/client'
import type { CryptoGrant } from '@/composables/cryptoGrant'
import type { SignerShardStatus } from '@/api/admin/cryptoSigner'
import { isValidEvmAddress } from '@/utils/cryptoValidation'

// Crypto deposit channel admin API. The channel is additive and gated by
// the server-side config; the UI simply reflects what the API returns.

export type CreditRateMode = 'custom' | 'okx_c2c'

export type CryptoSharedAmountStep = '0.01' | '0.001' | '0.0001'

export const EVM_FORWARDER_CHAINS = [
  'bsc',
  'ethereum',
  'polygon',
  'plasma',
  'arbitrum',
  'base',
  'xlayer'
] as const

export type EVMForwarderChain = (typeof EVM_FORWARDER_CHAINS)[number]

export type EVMForwarderMode = 'hd_eoa' | 'create2_forwarder'

export type EVMForwarderChainStatusState =
  | 'verified'
  | 'mismatch'
  | 'paused'
  | 'unconfigured'
  | 'rpc_error'

export interface EVMForwarderRetiredHub {
  treasury: string
  hub_addresses: Record<string, string>
  init_code_hash: string
}

export interface EVMForwarderConfig {
  enabled: boolean
  auto_rotate_legacy?: boolean
  treasury: string
  init_code_hash: string
  hub_addresses?: Record<string, string>
  allowed_tokens?: Record<string, string[]>
  retired_hubs?: EVMForwarderRetiredHub[]
  retired_treasuries?: string[]
}

export interface EVMForwarderChainStatus {
  chain: string
  hub_address: string
  status: EVMForwarderChainStatusState
  verified: boolean
  paused: boolean
  operator_authorized: boolean
  on_chain_treasury?: string
  on_chain_init_code_hash?: string
  error?: string
  // Mode 3 v2 UUPS & timelock governance metadata (omitted on v1 hubs / older backends).
  hub_version?: number
  implementation?: string
  governance_delay_seconds?: number
  pending_treasury?: string
  treasury_effective_at?: number
  pending_implementation?: string
  upgrade_effective_at?: number
  governance_delay_pending?: boolean
  pending_governance_delay_seconds?: number
  governance_delay_effective_at?: number
  pending_owner?: string
  ownership_effective_at?: number
  timelock_warning?: string
}

export interface EVMForwarderStatus {
  enabled: boolean
  mode: EVMForwarderMode
  treasury: string
  init_code_hash: string
  operator_configured: boolean
  operator_address: string
  legacy_hd_eoa_count: number
  forwarder_count: number
  chains: EVMForwarderChainStatus[]
  env_pinned?: boolean
  retired_hubs_count?: number
  is_crypto_worker?: boolean
}

export interface CryptoSharedChainConfig {
  enabled: boolean
  receive_address: string
  tokens: string[]
}

export interface CryptoSharedAddressConfig {
  enabled: boolean
  chains: Record<string, CryptoSharedChainConfig>
  min_amount: number
  max_amount: number
  order_ttl_minutes: number
  amount_step: CryptoSharedAmountStep
  max_active_orders_per_user: number
  user_cooldown_seconds: number
  slot_reuse_cooldown_minutes: number
}

export interface CryptoCreditRatePreview {
  mode: CreditRateMode
  configured_mode: CreditRateMode
  custom_rate: number
  bonus_percent?: number
  base_rate?: number | null
  effective_rate?: number | null
  okx_rate?: number | null
  binance_rate?: number | null
  okx_sample_count?: number
  binance_sample_count?: number
  source?: string
  cached: boolean
  cache_ttl_seconds: number
  observed_at?: string
  expires_at?: string
  sample_count?: number
  total_orders?: number
  sample_prices?: string[]
  error?: string
}

export interface CryptoConfig {
  enabled: boolean
  chains: string[]
  rpc: Record<string, string>
  rpc_configured?: string[]
  sweep_global_threshold: number
  sweep_min_per_address: Record<string, number>
  gas_topup: Record<string, number>
  hot_wallet_evm: string
  hot_wallet_solana: string
  hot_index: 0
  sweep_auto: boolean
  auto_gas_on_deposit?: boolean
  sweep_concurrency?: number
  confirmations: Record<string, number>
  scan_range: Record<string, number>
  scan_concurrency: Record<string, number>
  scan_interval_seconds?: number
  scan_interval_by_chain?: Record<string, number>
  observe_head_enabled?: boolean
  observe_head_interval_seconds?: number
  recent_replay_interval_seconds?: number
  recent_replay_window?: number
  recent_replay_batch_blocks?: number
  get_logs_address_batch_size?: number
  credited_recheck_interval_seconds?: number
  provisional_recheck_interval_seconds?: number
  credited_recheck_window_minutes?: number
  idle_guard_interval_seconds?: number
  chain_proof_ttl_seconds?: number
  node_status_tick_seconds?: number
  node_status_cache_ttl_seconds?: number
  credit_min_amount: number
  credit_max_amount: number
  credit_multiplier: number
  // Optional percentage bonus added on top of the resolved credit rate (0 = disabled, e.g. 1 => +1%).
  credit_bonus_percent?: number
  // USDT-to-balance conversion mode: fixed custom multiplier or Binance & OKX C2C sell-USDT top-5 trimmed average (10m cache).
  credit_rate_mode?: CreditRateMode
  // Optional override for OKX's public C2C order-book URL; blank keeps the stored URL.
  okx_c2c_price_url?: string
  // Optional override for Binance's public C2C search URL; blank keeps the stored URL.
  binance_c2c_price_url?: string
  // Ticker endpoint that settles native-coin (ETH/BNB) credits. Empty uses the
  // server's public default.
  native_price_url: string
  // Embedded shared-address (unique decimal amount) USDT/USDC payment mode.
  shared_address?: CryptoSharedAddressConfig
  // Optional CREATE2 forwarder auto-sweep mode for EVM deposit addresses.
  evm_forwarder?: EVMForwarderConfig
  // Present when signer shards have pinned the sweep destination / forwarder config.
  sweep_destination_lock?: {
    evm?: string
    solana?: string
    forwarder_enabled?: boolean
    forwarder_treasury?: string
    forwarder_hub_addresses?: Record<string, string>
    forwarder_init_code_hash?: string
    locked_at?: string
    locked_by_user_id?: number
  } | null
}

export type CryptoConfigPatch = Partial<Omit<CryptoConfig, 'hot_index' | 'rpc_configured'>>

export interface DepositAddress {
  id: number
  user_id: number
  family: string
  address: string
  status: string
  has_active_sibling?: boolean
  address_kind?: EVMForwarderMode | string
  forwarder_hub?: string
  credited_total: number
  swept_total: number
  deposit_count: number
}

export interface SweepRecord {
  id: number
  chain: string
  from_address: string
  to_address: string
  token: string
  amount: string
  gas_tx_hash: string
  sweep_tx_hash: string
  status: string
  error: string
  created_at: string
  // 0 marks a record written before durable jobs (or handled by hand); the
  // console archives those instead of mixing them with current work.
  job_version?: number
  // Added by the paged records endpoint; absent from older backends.
  token_symbol?: string
  updated_at?: string
}

export interface DepositRecord {
  id: number
  chain: string
  tx_hash: string
  log_index: number
  from_address: string
  to_address: string
  token: string
  token_symbol?: string
  amount: string
  status: string
  created_at: string
  // Settlement basis for native-coin deposits (ETH/BNB); absent for
  // stablecoins, whose token amount is already USD.
  native_price_usd?: string
  native_price_at?: string
  native_price_source?: string
  // Instant-credit reconciliation state. provisional = balance was credited at
  // 0 confirmations and is still inside the risk window; revoked_at non-empty =
  // the credit was clawed back and revoke_reason says why. Older backends omit
  // these fields, so the table must degrade to the plain status.
  provisional?: boolean
  provisional_amount?: number
  credited_at?: string
  revoked_at?: string
  revoke_reason?: string
}

export interface SweepPlan {
  Entries: Array<{
    Chain: string
    Address: string
    Token: string
    AmountDecimal: number
  }> | null
  TotalUSD: number
  DryRun: boolean
}

export interface SweepEntry {
  chain: string
  address: string
  amount: string
  gas_tx_hash: string
  sweep_tx_hash: string
  status: string
  error?: string
}

export interface SweepSummary {
  dry_run: boolean
  planned: number
  swept: number
  failed: number
  pending: number
  gas_topups: number
  entries: SweepEntry[]
}

export async function getCryptoConfig(): Promise<CryptoConfig> {
  const { data } = await apiClient.get('/admin/crypto/config', cryptoRequestOptions())
  return data.data
}

// Private RPC settings require a current server-verified payment credential.
export async function getCryptoConfigPrivate(verification: CryptoVerification): Promise<CryptoConfig> {
  const { data } = await apiClient.get('/admin/crypto/config/private', cryptoRequestOptions(verification))
  return data.data
}

export async function getCryptoCreditRate(options?: {
  mode?: CreditRateMode
  refresh?: boolean
}): Promise<CryptoCreditRatePreview> {
  const params: Record<string, string> = {}
  if (options?.mode) params.mode = options.mode
  if (options?.refresh) params.refresh = '1'
  const { data } = await apiClient.get('/admin/crypto/rate', {
    ...cryptoRequestOptions(),
    params
  })
  return data.data
}

export const adminCryptoAPI = {
  getCreditRate: getCryptoCreditRate,
}

export interface CryptoConfigSaveResult {
  saved: true
  // false: the config is stored, but the running service has not picked it up yet
  // (typically a sweep or scan is in progress); it applies by itself when that ends.
  // Older backends never send the field, which means nothing is pending.
  applied: boolean
}

// The backend applies a pointer patch: omitted keys keep their stored value.
// Sending only the changed fields is what prevents a full-object write from
// silently rewriting maps the console never rendered.
export async function updateCryptoConfig(cfg: CryptoConfigPatch, verification?: CryptoVerification): Promise<CryptoConfigSaveResult> {
  const { data } = await apiClient.put('/admin/crypto/config', cfg, cryptoRequestOptions(verification))
  return { saved: true, applied: data?.data?.applied !== false }
}

// The shared client reports a request that never got an answer (dropped
// connection, gateway timeout, browser gave up) as status 0. For a write that
// says nothing about whether the server stored it.
export function isCryptoNoResponseError(error: unknown): boolean {
  return typeof error === 'object' && error !== null && (error as { status?: unknown }).status === 0
}

export async function listDepositAddresses(userId: number): Promise<DepositAddress[]> {
  const { data } = await apiClient.get('/admin/crypto/addresses', { params: { user_id: userId } })
  return data.data ?? []
}

// AdminAddressSummary totals the filtered set, not just the current page.
export interface AdminAddressSummary {
  address_count: number
  deposit_count: number
  credited_total: number
  swept_total: number
}

export type AddressSortKey = 'id' | 'user_id' | 'credited_total' | 'swept_total' | 'deposit_count'

export interface AddressQuery {
  userId?: number | null
  page?: number
  pageSize?: number
  sortBy?: AddressSortKey
  sortDir?: 'asc' | 'desc'
}

// listAllAddresses returns every address with aggregated credited/swept
// totals — the operator's main view. Sorting is server-side so it covers the
// whole set rather than the loaded page.
export async function listAllAddresses(
  query: AddressQuery = {}
): Promise<{ items: DepositAddress[]; total: number; summary: AdminAddressSummary }> {
  const { userId, page = 1, pageSize = 50, sortBy = 'id', sortDir = 'desc' } = query
  const { data } = await apiClient.get('/admin/crypto/addresses', {
    params: {
      page,
      page_size: pageSize,
      sort_by: sortBy,
      sort_dir: sortDir,
      ...(userId ? { user_id: userId } : {})
    }
  })
  return {
    items: data.data?.items ?? [],
    total: data.data?.total ?? 0,
    summary: data.data?.summary ?? {
      address_count: 0,
      deposit_count: 0,
      credited_total: 0,
      swept_total: 0
    }
  }
}



export async function setAddressStatus(id: number, status: string, verification?: CryptoVerification): Promise<void> {
  await apiClient.post(`/admin/crypto/addresses/${id}/status`, { status }, cryptoRequestOptions(verification))
}

export interface CryptoPrivateKeyExport {
  address_id: number
  address: string
  family: 'evm' | 'solana'
  derivation_index: number
  private_key: string
  format: 'hex' | 'base58'
}

export async function exportAddressPrivateKey(
  id: number,
  verification: CryptoVerification,
  signal?: AbortSignal,
  share?: string
): Promise<CryptoPrivateKeyExport> {
  const request = cryptoRequestOptions(verification)
  const { data } = await apiClient.post<CryptoPrivateKeyExport>(`/admin/crypto/addresses/${id}/export-private-key`, share ? { share } : {}, {
    ...request,
    signal,
    headers: { ...request.headers, 'Cache-Control': 'no-store', Pragma: 'no-cache' }
  })
  return data
}

export async function getSweepPlan(): Promise<SweepPlan> {
  const { data } = await apiClient.get('/admin/crypto/sweep/plan')
  return data.data
}

/**
 * Stable reason codes for a blocked real sweep. The backend owns the verdict
 * (one function, one order); the console only maps these to copy.
 */
export type SweepGateReason =
  | ''
  | 'wallet_unavailable'
  | 'destination_missing'
  | 'destination_mismatch'
  | 'destination_invalid'
  | 'channel_disabled'
  | 'security_locked'
  | 'signer_locked'
  | 'wallet_not_ready'

/**
 * GET /admin/crypto/sweep/readiness — the single backend judgement of whether
 * 执行归集 may run. `ready` is false when a prerequisite is missing and
 * `reason` names the one the operator should fix first.
 */
export interface SweepGate {
  ready: boolean
  reason: SweepGateReason
  channel_enabled: boolean
  wallet_ok: boolean
  wallet_ready: boolean
  signer_locked: boolean
  security_locked: boolean
  destination_configured: boolean
  destination_locked: boolean
  /** RFC3339 end of the 15-minute resident data-key window; empty when locked. */
  signer_unlocked_until?: string
}

export async function getSweepReadiness(): Promise<SweepGate> {
  const { data } = await apiClient.get('/admin/crypto/sweep/readiness', {
    headers: { 'Cache-Control': 'no-store', Pragma: 'no-cache' }
  })
  return data.data
}

// runSweep executes the sweep. dryRun defaults to true server-side; the
// caller must pass dryRun=false to move funds. A vault sealed with a browser
// data key (v3) requires a recovery share in the body.
export async function runSweep(dryRun: boolean, verification?: CryptoVerification, share?: string): Promise<SweepSummary> {
  const { data } = await apiClient.post('/admin/crypto/sweep/run', share ? { share } : null, {
    ...cryptoRequestOptions(verification),
    // The server waits up to 90s for this operation's gas/token receipts.
    timeout: dryRun ? 30000 : 180000,
    params: { dry_run: dryRun ? '1' : '0' }
  })
  return data.data
}

export interface SweepRunProgress {
  round: number
  max_rounds: number
  planned: number
  swept: number
  failed: number
  pending: number
  gas_topups: number
  advanced: number
  updated_at: string
}

export interface SweepRun {
  id: string
  dry_run: boolean
  chains: string[] | null
  started_at: string
  finished: boolean
  error?: string
  summary?: SweepSummary
  progress?: SweepRunProgress | null
}

export type SweepRunState = SweepRun

// A 202 response means the run was accepted, not that the transfer finished.
// `chains` reuses the existing repeated ?chain= scope of the run endpoint; an
// empty list keeps the historical "every configured chain" behaviour.
export async function startSweep(dryRun: boolean, verification?: CryptoVerification, chains?: string[], share?: string): Promise<SweepRun> {
  const scope = (chains ?? []).filter(Boolean)
    .map(chain => `chain=${encodeURIComponent(chain)}`)
    .join('&')
  const { data } = await apiClient.post(`/admin/crypto/sweep/run${scope ? `?${scope}` : ''}`, share ? { share } : null, {
    ...cryptoRequestOptions(verification),
    timeout: 30000,
    params: { dry_run: dryRun ? '1' : '0', async: '1' }
  })
  return data.data
}

export async function getSweepRun(id: string, signal?: AbortSignal): Promise<SweepRun> {
  const { data } = await apiClient.get(`/admin/crypto/sweep/runs/${encodeURIComponent(id)}`, { signal })
  return data.data
}

export async function listSweepRuns(): Promise<SweepRun[]> {
  const { data } = await apiClient.get('/admin/crypto/sweep/runs')
  return data.data
}

export async function waitForSweepRun(
  initial: SweepRun,
  signal: AbortSignal,
  update: (run: SweepRun) => void
): Promise<SweepRun> {
  let run = initial
  while (!signal.aborted) {
    update(run)
    if (run.finished) return run
    await new Promise<void>((resolve, reject) => {
      const abort = () => { clearTimeout(timer); reject(new DOMException('Polling stopped', 'AbortError')) }
      const timer = setTimeout(() => { signal.removeEventListener('abort', abort); resolve() }, 2000)
      signal.addEventListener('abort', abort, { once: true })
      if (signal.aborted) abort()
    })
    run = await getSweepRun(initial.id, signal)
  }
  throw new DOMException('Polling stopped', 'AbortError')
}

export type ScanRunStatus = 'running' | 'completed' | 'failed' | 'cancelled'

export interface ScanChainState {
  chain: string
  cursor: number
  confirmed_head: number
  remaining: number
  head_known: boolean
}

// In-memory background catch-up scan. A restart of the server loses the record,
// not the scan cursor, so a lost run is simply started again.
export interface ScanRun {
  id: string
  status: ScanRunStatus
  started_at: string
  finished_at?: string
  from_block: number
  chain_scope?: string[] // Empty means all enabled chains; absent on older servers.
  rounds: number
  busy_retries: number
  stalled_rounds: number
  chains: ScanChainState[] | null
  last_error?: string
  stop_reason?: 'caught_up' | 'stalled' | 'deadline' | 'cancelled' | 'error' | 'internal' | string
}

// Starts a background catch-up that repeats scan passes until every chain's
// cursor reaches its confirmed head. A server that predates async scanning
// ignores the flag and answers after one synchronous pass; that comes back as
// null: the scan already ran, there is nothing to follow.
export async function startCryptoScan(fromBlock = 0, verification?: CryptoVerification, chains?: string[]): Promise<ScanRun | null> {
  const { data } = await apiClient.post('/admin/crypto/scan/run', { from_block: fromBlock }, {
    ...cryptoRequestOptions(verification),
    timeout: 30000,
    params: { async: '1', ...(chains?.length ? { chain: chains.join(',') } : {}) }
  })
  const run = data?.data
  return run && typeof run.id === 'string' ? run : null
}

export async function getScanRun(id: string, signal?: AbortSignal): Promise<ScanRun> {
  const { data } = await apiClient.get(`/admin/crypto/scan/runs/${encodeURIComponent(id)}`, { signal })
  return data.data
}

export async function listScanRuns(): Promise<ScanRun[]> {
  const { data } = await apiClient.get('/admin/crypto/scan/runs')
  return Array.isArray(data?.data) ? data.data : []
}

// Cancelling is a payment operation: it needs the same fresh proof as a sweep.
// Saved progress stays saved. The run reports "cancelled" on a later poll.
export async function cancelScanRun(id: string, verification?: CryptoVerification): Promise<ScanRun> {
  const { data } = await apiClient.post(`/admin/crypto/scan/runs/${encodeURIComponent(id)}/cancel`, null, {
    ...cryptoRequestOptions(verification),
    timeout: 30000
  })
  return data.data
}

// Polls until the run leaves "running". Leaving the page aborts only the
// polling; it never cancels the scan.
export async function waitForScanRun(
  initial: ScanRun,
  signal: AbortSignal,
  update: (run: ScanRun) => void
): Promise<ScanRun> {
  let run = initial
  while (!signal.aborted) {
    update(run)
    if (run.status !== 'running') return run
    await new Promise<void>((resolve, reject) => {
      const abort = () => { clearTimeout(timer); reject(new DOMException('Polling stopped', 'AbortError')) }
      const timer = setTimeout(() => { signal.removeEventListener('abort', abort); resolve() }, 2000)
      signal.addEventListener('abort', abort, { once: true })
      if (signal.aborted) abort()
    })
    run = await getScanRun(initial.id, signal)
  }
  throw new DOMException('Polling stopped', 'AbortError')
}



export interface BlockedSweep {
  job_id: number
  chain: string
  address: string
  status: string
  error: string
  age_minutes: number
  can_reconcile: boolean
}

export interface ReconcileResult {
  job_id: number
  chain: string
  status: string
  action: 'confirmed' | 'released' | 'observed'
  message: string
}

// listBlockedSweeps returns jobs that hold a reserved transaction and are
// therefore stopping the chain from sweeping further addresses.
export async function listBlockedSweeps(): Promise<BlockedSweep[]> {
  const { data } = await apiClient.get('/admin/crypto/sweep/blocked')
  // The endpoint answers {"data": [...]} without a `code`, which the client does
  // not unwrap; returning it as is left the blocked table permanently empty.
  const list = Array.isArray(data) ? data : data?.data
  return Array.isArray(list) ? list : []
}

// reconcileSweep observes the chain without signing or broadcasting. A missing
// receipt retains the reservation and original signed bytes for safe resumption.
export async function reconcileSweep(jobId: number, verification?: CryptoVerification): Promise<ReconcileResult> {
  const { data } = await apiClient.post(`/admin/crypto/sweep/records/${jobId}/reconcile`, null, cryptoRequestOptions(verification))
  return data.data
}

export async function listSweepRecords(
  chain?: string,
  page?: { limit?: number; beforeId?: number }
): Promise<SweepRecord[]> {
  const { data } = await apiClient.get('/admin/crypto/sweep/records', {
    params: { chain, limit: page?.limit, before_id: page?.beforeId }
  })
  return data.data ?? []
}

export interface AddressOwner {
  user_id: number
  username: string
  email: string
  deleted: boolean
}

// getAddressOwners maps deposit addresses to the user they were assigned to,
// keyed by lower-case address. Addresses without an owner are absent. The
// email in the answer is personal data: show it, never log it.
export async function getAddressOwners(addresses: string[]): Promise<Record<string, AddressOwner>> {
  const { data } = await apiClient.get('/admin/crypto/address-owners', {
    params: { address: addresses },
    // address=a&address=b, the repeated form the backend reads (no brackets).
    paramsSerializer: { indexes: null }
  })
  const owners = data?.data?.owners
  return owners && typeof owners === 'object' ? owners : {}
}

export async function listDeposits(chain?: string, status?: string): Promise<DepositRecord[]> {
  const { data } = await apiClient.get('/admin/crypto/deposits', { params: { chain, status } })
  return data.data ?? []
}

export interface DepositSummary {
  total: number
  credited: number
  pending: number
  ignored: number
  amount: number
  // Instant-credit counters. provisional = credits still inside the risk
  // window; revoked = credits that were clawed back (a subset of reverted).
  provisional?: number
  revoked?: number
}

// listDepositsPaged returns one page of the deposit ledger plus whole-set
// counters, so the header stays correct while paging.
export async function listDepositsPaged(
  chain: string,
  status: string,
  page = 1,
  pageSize = 50
): Promise<{ items: DepositRecord[]; summary: DepositSummary }> {
  const { data } = await apiClient.get('/admin/crypto/deposits', {
    params: { chain, status, page, page_size: pageSize }
  })
  return {
    items: data.data?.items ?? [],
    summary: data.data?.summary ?? { total: 0, credited: 0, pending: 0, ignored: 0, amount: 0, provisional: 0, revoked: 0 }
  }
}

// Forward catch-up uses the existing idempotent scanner and ledger path. The
// server still requires an administrator JWT session and HTTPS; no client
// credential is accepted as a substitute for the session.
export async function runCryptoScan(fromBlock = 0): Promise<void> {
  await apiClient.post('/admin/crypto/scan/run', { from_block: fromBlock }, { timeout: 15 * 60 * 1000 })
}

export type DepositConfirmStatus = 'credited' | 'already_credited' | 'rejected' | 'error'

export interface DepositConfirmResult {
  id: number
  status: DepositConfirmStatus | string
  order_id?: number
  message?: string
}

export interface DepositConfirmOutcome {
  results: DepositConfirmResult[]
  credited: number
  failed: number
}

// Manual credit for pending deposits. The server skips the confirmation-depth
// and outflow-scan gates and only checks the on-chain receipt, then adds the
// user's balance at once. It is a payment mutation, so the caller must pass a
// fresh proof (X-Crypto-TOTP or X-Crypto-Grant), exactly like sweep.
export async function confirmDeposits(
  ids: number[],
  verification: CryptoVerification,
  note?: string
): Promise<DepositConfirmOutcome> {
  const trimmedNote = note?.trim()
  const { data } = await apiClient.post('/admin/crypto/deposits/confirm', {
    ids,
    ...(trimmedNote ? { note: trimmedNote } : {})
  }, {
    ...cryptoRequestOptions(verification),
    // The server reads one receipt per deposit before it credits.
    timeout: 120_000
  })
  const body = data?.data ?? data
  const results: DepositConfirmResult[] = Array.isArray(body?.results) ? body.results : []
  return {
    results,
    credited: Number.isFinite(body?.credited) ? body.credited : results.filter(item => item.status === 'credited').length,
    failed: Number.isFinite(body?.failed) ? body.failed : results.filter(item => item.status === 'rejected' || item.status === 'error').length
  }
}

export interface WalletStatus {
  ok: boolean
  configured: boolean
  ready: boolean
  enabled: boolean
  security?: WalletSecurityStatus
  /** v3 vault is sealed and no recovery share was combined in this process. */
  signer_locked?: boolean
  shards?: SignerShardStatus
}

export interface WalletSecurityStatus {
  enabled: boolean
  initialized: boolean
  locked: boolean
  deposits_paused: boolean
  reason?: string
  locked_at?: string
  alert_pending: boolean
}

// These security endpoints use the standard envelope, unwrapped by apiClient.
export async function getWalletSecurity(): Promise<WalletSecurityStatus> {
  const { data } = await apiClient.get<WalletSecurityStatus>('/admin/crypto/wallet/security', {
    headers: { 'Cache-Control': 'no-store', Pragma: 'no-cache' }
  })
  return data
}

const FORWARDER_CHAIN_STATUSES = new Set<EVMForwarderChainStatusState>([
  'verified',
  'mismatch',
  'paused',
  'unconfigured',
  'rpc_error'
])

function normalizeOptionalNonZeroAddress(raw: unknown): string | undefined {
  if (typeof raw !== 'string') return undefined
  const trimmed = raw.trim()
  return isValidEvmAddress(trimmed) ? trimmed : undefined
}

function normalizeOptionalNonNegInt(raw: unknown): number | undefined {
  if (raw === undefined || raw === null || raw === '') return undefined
  const parsed = Number(raw)
  if (!Number.isFinite(parsed) || parsed < 0) return undefined
  return Math.trunc(parsed)
}

function normalizeForwarderChainStatus(raw: unknown): EVMForwarderChainStatus | null {
  if (!raw || typeof raw !== 'object') return null
  const item = raw as Record<string, unknown>
  const chain = typeof item.chain === 'string' ? item.chain.trim().toLowerCase() : ''
  if (!chain || chain === 'solana') return null
  const rawStatus = typeof item.status === 'string' ? item.status.trim() : 'unconfigured'
  const status: EVMForwarderChainStatusState = FORWARDER_CHAIN_STATUSES.has(
    rawStatus as EVMForwarderChainStatusState
  )
    ? (rawStatus as EVMForwarderChainStatusState)
    : 'unconfigured'
  const rawHubVersion = normalizeOptionalNonNegInt(item.hub_version)
  const hubVersion = rawHubVersion !== undefined && rawHubVersion >= 1 ? rawHubVersion : undefined
  const implementation = normalizeOptionalNonZeroAddress(item.implementation)
  const rawDelay = normalizeOptionalNonNegInt(item.governance_delay_seconds)
  const governanceDelaySeconds =
    rawDelay !== undefined ? rawDelay : hubVersion !== undefined && hubVersion >= 2 ? 0 : undefined
  const pendingTreasury = normalizeOptionalNonZeroAddress(item.pending_treasury)
  const rawTreasuryEffectiveAt = normalizeOptionalNonNegInt(item.treasury_effective_at)
  const treasuryEffectiveAt =
    pendingTreasury && rawTreasuryEffectiveAt !== undefined && rawTreasuryEffectiveAt > 0
      ? rawTreasuryEffectiveAt
      : undefined
  const pendingImplementation = normalizeOptionalNonZeroAddress(item.pending_implementation)
  const rawUpgradeEffectiveAt = normalizeOptionalNonNegInt(item.upgrade_effective_at)
  const upgradeEffectiveAt =
    pendingImplementation && rawUpgradeEffectiveAt !== undefined && rawUpgradeEffectiveAt > 0
      ? rawUpgradeEffectiveAt
      : undefined
  const governanceDelayPending = item.governance_delay_pending === true
  const rawPendingDelay = normalizeOptionalNonNegInt(item.pending_governance_delay_seconds)
  const pendingGovernanceDelaySeconds = governanceDelayPending ? (rawPendingDelay ?? 0) : undefined
  const rawDelayEffectiveAt = normalizeOptionalNonNegInt(item.governance_delay_effective_at)
  const governanceDelayEffectiveAt =
    governanceDelayPending && rawDelayEffectiveAt !== undefined && rawDelayEffectiveAt > 0
      ? rawDelayEffectiveAt
      : undefined
  const pendingOwner = normalizeOptionalNonZeroAddress(item.pending_owner)
  const rawOwnershipEffectiveAt = normalizeOptionalNonNegInt(item.ownership_effective_at)
  const ownershipEffectiveAt =
    pendingOwner && rawOwnershipEffectiveAt !== undefined && rawOwnershipEffectiveAt > 0
      ? rawOwnershipEffectiveAt
      : undefined
  const timelockWarning =
    typeof item.timelock_warning === 'string' && item.timelock_warning.trim()
      ? item.timelock_warning.trim()
      : undefined

  return {
    chain,
    hub_address: typeof item.hub_address === 'string' ? item.hub_address.trim() : '',
    status,
    verified: item.verified === true,
    paused: item.paused === true,
    operator_authorized: item.operator_authorized === true,
    ...(typeof item.on_chain_treasury === 'string' && item.on_chain_treasury.trim()
      ? { on_chain_treasury: item.on_chain_treasury.trim() }
      : {}),
    ...(typeof item.on_chain_init_code_hash === 'string' && item.on_chain_init_code_hash.trim()
      ? { on_chain_init_code_hash: item.on_chain_init_code_hash.trim() }
      : {}),
    ...(typeof item.error === 'string' && item.error.trim()
      ? { error: item.error.trim() }
      : {}),
    ...(hubVersion !== undefined ? { hub_version: hubVersion } : {}),
    ...(implementation ? { implementation } : {}),
    ...(governanceDelaySeconds !== undefined ? { governance_delay_seconds: governanceDelaySeconds } : {}),
    ...(pendingTreasury ? { pending_treasury: pendingTreasury } : {}),
    ...(treasuryEffectiveAt !== undefined ? { treasury_effective_at: treasuryEffectiveAt } : {}),
    ...(pendingImplementation ? { pending_implementation: pendingImplementation } : {}),
    ...(upgradeEffectiveAt !== undefined ? { upgrade_effective_at: upgradeEffectiveAt } : {}),
    ...(governanceDelayPending ? { governance_delay_pending: true } : {}),
    ...(pendingGovernanceDelaySeconds !== undefined
      ? { pending_governance_delay_seconds: pendingGovernanceDelaySeconds }
      : {}),
    ...(governanceDelayEffectiveAt !== undefined
      ? { governance_delay_effective_at: governanceDelayEffectiveAt }
      : {}),
    ...(pendingOwner ? { pending_owner: pendingOwner } : {}),
    ...(ownershipEffectiveAt !== undefined ? { ownership_effective_at: ownershipEffectiveAt } : {}),
    ...(timelockWarning ? { timelock_warning: timelockWarning } : {})
  }
}

// Read-only CREATE2 forwarder status (no TOTP required, zero private keys).
// Returns null if the backend returns a legacy/incompatible payload.
export async function getEVMForwarderStatus(signal?: AbortSignal): Promise<EVMForwarderStatus | null> {
  const { data } = await apiClient.get('/admin/crypto/forwarder/status', {
    headers: { 'Cache-Control': 'no-store', Pragma: 'no-cache' },
    signal
  })
  const raw =
    data && typeof data === 'object' && 'data' in data && data.data && typeof data.data === 'object'
      ? (data.data as Record<string, unknown>)
      : (data as Record<string, unknown> | null)
  if (
    !raw ||
    typeof raw !== 'object' ||
    typeof raw.enabled !== 'boolean' ||
    (raw.mode !== 'hd_eoa' && raw.mode !== 'create2_forwarder') ||
    !Array.isArray(raw.chains)
  ) {
    return null
  }
  const chains = raw.chains
    .map(normalizeForwarderChainStatus)
    .filter((entry): entry is EVMForwarderChainStatus => entry !== null)
  return {
    enabled: raw.enabled,
    mode: raw.mode,
    treasury: typeof raw.treasury === 'string' ? raw.treasury.trim() : '',
    init_code_hash: typeof raw.init_code_hash === 'string' ? raw.init_code_hash.trim() : '',
    operator_configured: raw.operator_configured === true,
    operator_address: typeof raw.operator_address === 'string' ? raw.operator_address.trim() : '',
    legacy_hd_eoa_count: Number.isFinite(Number(raw.legacy_hd_eoa_count)) ? Math.max(0, Math.trunc(Number(raw.legacy_hd_eoa_count))) : 0,
    forwarder_count: Number.isFinite(Number(raw.forwarder_count)) ? Math.max(0, Math.trunc(Number(raw.forwarder_count))) : 0,
    chains,
    ...(typeof raw.env_pinned === 'boolean' ? { env_pinned: raw.env_pinned } : {}),
    ...(raw.retired_hubs_count !== undefined && Number.isFinite(Number(raw.retired_hubs_count))
      ? { retired_hubs_count: Math.max(0, Math.trunc(Number(raw.retired_hubs_count))) }
      : {}),
    ...(typeof raw.is_crypto_worker === 'boolean' ? { is_crypto_worker: raw.is_crypto_worker } : {})
  }
}

// Recovery validates the full trusted snapshot server-side. It never changes
// the channel's configured enabled flag; payment authorization remains mandatory.
export async function recoverWalletSecurity(verification: CryptoVerification): Promise<WalletSecurityStatus> {
  const request = cryptoRequestOptions(verification)
  const { data } = await apiClient.post<WalletSecurityStatus>('/admin/crypto/wallet/security/recover', {
    confirmation: 'RECOVER'
  }, {
    ...request,
    headers: { ...request.headers, 'Cache-Control': 'no-store', Pragma: 'no-cache' }
  })
  return data
}

// The main service automatically loads its encrypted, configured seeds.
export async function getWalletStatus(): Promise<WalletStatus> {
  const { data } = await apiClient.get('/admin/crypto/wallet/status')
  return data.data
}

export async function initializeWallet(
  depositMnemonic: string,
  hotMnemonic: string,
  verification: CryptoVerification
): Promise<void> {
  await apiClient.post('/admin/crypto/wallet/initialize', {
    deposit_mnemonic: depositMnemonic,
    hot_mnemonic: hotMnemonic
  }, cryptoRequestOptions(verification))
}

export interface PoolStatus {
  free: Record<string, number>
  low_watermark: number
}

export interface HotWalletStatus {
  address: string
  chain: string
  balance: string
  symbol: string
  enough: boolean
  error?: string
  rpc_source?: 'configured' | 'chainlist'
  rpc_ready?: boolean
  error_code?: 'RPC_DISCOVERY_PENDING' | 'RPC_UNAVAILABLE'
}

export interface HotWalletAddress {
  index: number
  evm: string
  solana: string
}

// getHotWalletAddress returns the address the hot seed actually derives to.
export async function getHotWalletAddress(): Promise<HotWalletAddress> {
  const { data } = await apiClient.get('/admin/crypto/hot-wallet/address', cryptoRequestOptions())
  return data.data
}

export interface RPCTestResult {
  endpoint: string
  ok: boolean
  chain_id?: string
  block?: number
  latency_ms: number
  error?: string
}

export interface ChainlistCandidate {
  url: string
  chain_id: number
  chain_name: string
}

// testRPCEndpoint probes one endpoint (chain id + head + latency).
export async function testRPCEndpoint(chain: string, endpoint: string, verification?: CryptoVerification): Promise<RPCTestResult> {
  const { data } = await apiClient.post('/admin/crypto/rpc/test', { chain, endpoint }, cryptoRequestOptions(verification))
  return data.data
}

// listRPCCandidates fetches the chain's public endpoints from chainlist.org.
export async function listRPCCandidates(chain: string): Promise<ChainlistCandidate[]> {
  const { data } = await apiClient.get('/admin/crypto/rpc/candidates', { params: { chain } })
  return data.data ?? []
}

export interface RPCAutoPickResult {
  picked: RPCTestResult[]
  probed: number
}

// autoPickRPC pulls the registry, probes every candidate in parallel and
// returns the fastest healthy endpoints, skipping ones already configured.
export async function autoPickRPC(
  chain: string,
  exclude: string[],
  want = 3,
  verification?: CryptoVerification
): Promise<RPCAutoPickResult> {
  const { data } = await apiClient.post(
    '/admin/crypto/rpc/auto-pick',
    { chain, exclude, want },
    { ...cryptoRequestOptions(verification), timeout: 60_000 }
  )
  return { picked: data.data?.picked ?? [], probed: data.data?.probed ?? 0 }
}



export interface RPCTestResult {
  endpoint: string
  ok: boolean
  chain_id?: string
  block?: number
  latency_ms: number
  error?: string
}

export interface ChainlistCandidate {
  url: string
  chain_id: number
  chain_name: string
}

// getPoolStatus reports remaining unassigned addresses. An empty pool means
// new users cannot receive a deposit address.
export async function getPoolStatus(): Promise<PoolStatus> {
  const { data } = await apiClient.get('/admin/crypto/pool')
  return data.data
}

// topUpAddressPool derives count new free deposit addresses (default/max 500)
// while the wallet vault is unlocked and returns the refreshed pool counts.
export async function topUpAddressPool(
  count = 500,
  verification?: CryptoVerification
): Promise<PoolStatus> {
  const { data } = await apiClient.post(
    '/admin/crypto/pool/top-up',
    { count },
    cryptoRequestOptions(verification)
  )
  return data.data
}

// getHotWalletStatus reports gas readiness per chain.
export async function getHotWalletStatus(): Promise<HotWalletStatus[]> {
  const { data } = await apiClient.get('/admin/crypto/hot-wallet', cryptoRequestOptions())
  return data.data ?? []
}

// exportDepositsCSV downloads the deposit ledger for reconciliation.
export async function exportDepositsCSV(chain = '', status = '', verification?: CryptoVerification): Promise<Blob> {
  const response = await apiClient.get<Blob>('/admin/crypto/deposits.csv', {
    ...cryptoRequestOptions(verification),
    params: { chain, status },
    responseType: 'blob',
    validateStatus: () => true
  })
  return checkedDownload(response)
}

export type CryptoVerification = { totpCode: string; credential?: never } | { credential: string; totpCode?: never }

// Attach one proof to one request. _retry prevents automatic authentication
// refresh from replaying payment mutations or consuming the same TOTP twice.
function cryptoRequestOptions(verification?: CryptoVerification) {
  const headers: Record<string, string> = {}
  if (verification?.credential) headers['X-Crypto-Grant'] = verification.credential
  else if (verification?.totpCode) headers['X-Crypto-TOTP'] = verification.totpCode
  return { headers, _retry: true }
}

export async function verifyCryptoSecurity(totpCode: string): Promise<CryptoGrant> {
  const { data } = await apiClient.post('/admin/crypto/security/verify', { totp_code: totpCode }, {
    ...cryptoRequestOptions(), headers: { 'Cache-Control': 'no-store', Pragma: 'no-cache' }
  })
  return data.data
}

export interface CryptoSecurityStatus {
  enabled: boolean
  feature_enabled: boolean
  can_setup: boolean
  read_only: boolean
}

export interface CryptoSecuritySetup {
  secret: string
  qr_code_url: string
  setup_token: string
  countdown: number
}

// Security uses the standard response envelope, already unwrapped by apiClient.
// Existing crypto endpoints above use the legacy {data: ...} envelope instead.
export async function getCryptoSecurityStatus(): Promise<CryptoSecurityStatus> {
  const { data } = await apiClient.get<CryptoSecurityStatus>('/admin/crypto/security/status')
  return data
}

export async function setupCryptoSecurity(): Promise<CryptoSecuritySetup> {
  const { data } = await apiClient.post<CryptoSecuritySetup>('/admin/crypto/security/setup', {}, cryptoRequestOptions())
  return data
}

export async function enableCryptoSecurity(totpCode: string, setupToken: string): Promise<{ success: true }> {
  const { data } = await apiClient.post<{ success: true }>('/admin/crypto/security/enable', {
    totp_code: totpCode,
    setup_token: setupToken
  }, cryptoRequestOptions({ totpCode }))
  return data
}

async function checkedDownload(response: { data: Blob; status: number }): Promise<Blob> {
  if (response.status >= 200 && response.status < 300) return response.data
  // Keep JSON rejection reasons for blob requests; the shared interceptor cannot
  // read a Blob and would otherwise discard expired/replayed/rate-limit errors.
  let detail: Record<string, unknown> = {}
  try { detail = JSON.parse(await response.data.text()) } catch { /* Non-JSON error. */ }
  throw { ...detail, status: response.status }
}

export type WalletOperationAction = 'sweep' | 'destination_change' | 'shared_address_change' | 'forwarder_config_change' | 'export_mnemonics' | 'export_private_key'

// Intent notification precedes payment verification. The server sends the
// separate verified notification itself; the client cannot assert verification.
export async function reportWalletOperationIntent(action: WalletOperationAction): Promise<void> {
  const { data } = await apiClient.post<{ accepted: boolean }>('/admin/crypto/security/operation-intent', { action }, {
    ...cryptoRequestOptions(),
    headers: { 'Cache-Control': 'no-store', Pragma: 'no-cache' }
  })
  if (data?.accepted !== true) throw new Error('Wallet operation intent was not accepted')
}

export interface CryptoMnemonicExport {
  deposit_mnemonic: string
  hot_mnemonic: string
}

// Plaintext is returned only for this verified request, without browser caching.
// A v3 (browser data key) vault additionally needs one operator-held share.
export async function exportWalletMnemonics(verification: CryptoVerification, share?: string): Promise<CryptoMnemonicExport> {
  const request = cryptoRequestOptions(verification)
  const { data } = await apiClient.post<CryptoMnemonicExport>('/admin/crypto/wallet/export-mnemonics', share ? { share } : {}, {
    ...request,
    headers: { ...request.headers, 'Cache-Control': 'no-store', Pragma: 'no-cache' }
  })
  return data
}

export async function importHotMnemonic(hotMnemonic: string, verification?: CryptoVerification, share?: string): Promise<{ saved: true }> {
  const { data } = await apiClient.post<{ saved: true }>('/admin/crypto/wallet/hot-mnemonic', {
    hot_mnemonic: hotMnemonic,
    ...(share ? { share } : {})
  }, cryptoRequestOptions(verification))
  return data
}

export function cryptoSecurityErrorKey(error: unknown): string | undefined {
  if (!error || typeof error !== 'object') return undefined
  const e = error as { reason?: string; code?: string | number; status?: number; message?: string }
  const reason = `${e.reason ?? ''} ${e.code ?? ''} ${e.message ?? ''}`.toLowerCase()
  if (/crypto_grant_required/.test(reason)) return 'securityExpired'
  if (/crypto_operator_required|configured payment administrator/.test(reason)) return 'securityOperatorRequired'
  if (e.status === 429 || /rate.limit|too.many/.test(reason)) return 'securityRateLimit'
  if (/replay|already.used|code.used/.test(reason)) return 'securityReplay'
  if (/expir/.test(reason)) return 'securityExpired'
  if (/not.configur|not.enabled|not.bound|setup.required|2fa.required|totp.required/.test(reason)) return 'securityNotConfigured'
  if (/totp|2fa|verification.code/.test(reason)) return 'securityInvalid'
  return undefined
}

// Node status page: GET /admin/crypto/chains/status. A null value means "unknown",
// never zero; the page shows "calculating" for the ones that need history.
export type ChainState = 'disabled' | 'no_rpc' | 'error' | 'stalled' | 'catching_up' | 'synced'
export type ChainNodeState = 'ok' | 'slow' | 'behind' | 'error' | 'wrong_chain'
export type ChainNodeErrorKind =
  | 'timeout' | 'connection' | 'http_429' | 'http_5xx' | 'http_4xx' | 'rpc_error' | 'bad_response' | 'wrong_chain'

export interface ChainNodeStatus {
  label: string
  host: string
  status: ChainNodeState
  latency_ms: number | null
  head: number | null
  behind: number | null
  error_kind: ChainNodeErrorKind | null
}

export interface ChainStatus {
  chain: string
  enabled: boolean
  state: ChainState
  confirmations: number
  scan_range: number
  head: number | null
  confirmed_head: number | null
  cursor: number | null
  unscanned: number | null
  progress_pct: number | null
  scan_speed_bpm: number | null
  head_speed_bpm: number | null
  eta_seconds: number | null
  cursor_updated_at: string | null
  stalled_seconds: number | null
  pending_deposits: number | null
  last_error: { kind: string; stage: string } | null
  nodes: ChainNodeStatus[]
}

export interface ChainStatusReport {
  generated_at: string
  summary: { enabled: number; lagging: number; stalled: number; error: number }
  chains: ChainStatus[]
}

// The server probes every node (cached 5 s, shared by all viewers), so allow a little
// more than the slowest probe before the poller gives up on one request.
export async function getChainStatus(signal?: AbortSignal): Promise<ChainStatusReport> {
  const { data } = await apiClient.get('/admin/crypto/chains/status', { timeout: 12_000, signal })
  const report = data?.data
  return {
    generated_at: typeof report?.generated_at === 'string' ? report.generated_at : '',
    summary: {
      enabled: report?.summary?.enabled ?? 0,
      lagging: report?.summary?.lagging ?? 0,
      stalled: report?.summary?.stalled ?? 0,
      error: report?.summary?.error ?? 0
    },
    chains: Array.isArray(report?.chains) ? report.chains : []
  }
}

export type SharedOrderStatus = 'pending' | 'confirming' | 'paid' | 'expired' | 'cancelled'

export interface AdminSharedOrder {
  id: number
  order_no: string
  user_id: number
  user_email?: string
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
  status: SharedOrderStatus
  tx_hash: string
  log_index: number
  from_address?: string
  block_number?: number
  confirmations: number
  required_confirmations: number
  manual_confirm_note?: string
  expires_at: string
  paid_at?: string | null
  cancelled_at?: string | null
  created_at: string
  server_time?: string
}

export interface AdminSharedOrderSummary {
  pending_count: number
  confirming_count: number
  paid_count: number
  closed_count: number
  total_paid_usdt: string
}

export interface AdminSharedOrderQuery {
  status?: string
  chain?: string
  search?: string
  page?: number
  pageSize?: number
}

export interface AdminSharedOrderListResponse {
  items: AdminSharedOrder[]
  total: number
  page: number
  page_size: number
  summary: AdminSharedOrderSummary
}

export async function listAdminSharedOrders(
  query: AdminSharedOrderQuery = {}
): Promise<AdminSharedOrderListResponse> {
  const { status = '', chain = '', search = '', page = 1, pageSize = 20 } = query
  const params: Record<string, string | number> = {
    page,
    page_size: pageSize
  }
  if (status) params.status = status
  if (chain) params.chain = chain
  if (search.trim()) params.search = search.trim()
  const { data } = await apiClient.get('/admin/crypto/shared-orders', { params })
  const body = data?.data ?? data
  const summary = body?.summary ?? {}
  return {
    items: Array.isArray(body?.items) ? body.items : [],
    total: Number.isFinite(Number(body?.total)) ? Number(body.total) : 0,
    page: Number.isFinite(Number(body?.page)) ? Number(body.page) : page,
    page_size: Number.isFinite(Number(body?.page_size)) ? Number(body.page_size) : pageSize,
    summary: {
      pending_count: Number(summary.pending_count ?? 0) || 0,
      confirming_count: Number(summary.confirming_count ?? 0) || 0,
      paid_count: Number(summary.paid_count ?? 0) || 0,
      closed_count: Number(summary.closed_count ?? 0) || 0,
      total_paid_usdt: typeof summary.total_paid_usdt === 'string'
        ? summary.total_paid_usdt
        : String(summary.total_paid_usdt ?? '0')
    }
  }
}

export interface AdminSharedOrderConfirmPayload {
  tx_hash: string
  log_index?: number | null
  note?: string
}

export async function confirmAdminSharedOrder(
  id: number,
  payload: AdminSharedOrderConfirmPayload,
  verification: CryptoVerification
): Promise<AdminSharedOrder> {
  const body: Record<string, unknown> = {
    tx_hash: payload.tx_hash.trim()
  }
  if (payload.log_index !== null && payload.log_index !== undefined && Number.isInteger(payload.log_index) && payload.log_index >= 0) {
    body.log_index = payload.log_index
  }
  const trimmedNote = payload.note?.trim()
  if (trimmedNote) body.note = trimmedNote
  const { data } = await apiClient.post(`/admin/crypto/shared-orders/${id}/confirm`, body, {
    ...cryptoRequestOptions(verification),
    timeout: 110_000
  })
  return data?.data ?? data
}

export async function cancelAdminSharedOrder(
  id: number,
  verification: CryptoVerification
): Promise<AdminSharedOrder> {
  const { data } = await apiClient.post(`/admin/crypto/shared-orders/${id}/cancel`, null, cryptoRequestOptions(verification))
  return data?.data ?? data
}
