import type {
  AdminUsageLog,
  DashboardStats,
  GroupStat,
  ModelStat,
  PaginatedResponse,
  TrendDataPoint,
  UsageLog,
  UserSpendingRankingResponse,
  UserUsageTrendPoint,
  ApiKey,
} from '../src/types'
import type { MonitorMatrixGroupBy, MonitorMatrixRow } from '../src/api/channelMonitorV2'
import { VENDOR_STATUS_CATALOG, type VendorStatusSnapshot } from '../src/api/vendorStatusCatalog'
import { parsePositiveSearchId } from '../src/utils/searchId'
import type { DashboardStats as PaymentDashboardStats, PaymentOrder } from '../src/types/payment'
import type { PluginInstallation } from '../src/api/admin/plugins'
import type { TrafficDeliveryHealth, TrafficPeriod, TrafficReport } from '../src/api/traffic'
import type { PenaltyConfig, PenaltyEvent, PenaltySummary } from '../src/api/securityPenalties'
import type { PromptAuditConfig, PromptAuditRuntime } from '../src/features/prompt-audit/types'
import type { IPRiskSnapshot } from '../src/features/ip-risk/api'
import type { AuditPage } from '../src/features/ip-audit/api'
import type { KeyRotationGateStatus } from '../src/api/keyRotationGate'
import type { KeyQueueSnapshot } from '../src/api/keys'
import type { DepositNetworkStatus, SharedDepositOrder } from '../src/api/crypto'
import type {
  AdminAddressSummary,
  AdminSharedOrder,
  ChainStatusReport,
  CreditRateMode,
  CryptoConfig,
  CryptoCreditRatePreview,
  DepositSummary,
  HotWalletAddress,
  PoolStatus,
  SweepGate,
  WalletSecurityStatus,
  WalletStatus,
} from '../src/api/admin/crypto'
import type { SignerRiskNotice, SignerShardStatus } from '../src/api/admin/cryptoSigner'
import type {
  ContentModerationConfig,
  ContentModerationRuntimeStatus,
} from '../src/api/admin/riskControl'
import type { UpstreamMonitorOverview } from '../src/api/admin/upstreamMonitor'
import type { ExcelGrantRecord } from '../src/api/admin/excelGrants'
import type { ConnectionTrace } from '../src/api/admin/usageConnections'
import type { OpsErrorDetail } from '../src/api/admin/ops'
import { readFileSync } from 'node:fs'
import { operationsPreviewRead } from './operations-fixtures'

// Preview-only deposit address: a syntactically valid EVM address, not a real
// wallet. One address serves every network because the channel derives one HD
// address per user, exactly like production.
const demoDepositAddress = '0x' + '12'.repeat(20)
const demoSharedReceiveAddress = '0x' + 'ab'.repeat(20)

// Local preview fixture: a real generated artwork so the hover player shows a
// lifelike animation instead of a placeholder.
const qualityDemoArtwork = readFileSync(new URL('./quality-demo-artwork.html', import.meta.url), 'utf8')
const qualityDemoEvents = [
  { id: 914, minutesAgo: 6, provider: 'chanshui' as const, model: 'gpt-6-astra', status: 'success' as const, score: 100, candidate: 'gpt-6-astra', errorMessage: '' },
  { id: 913, minutesAgo: 19, provider: 'pelican' as const, model: 'gpt-5.6-sol', status: 'degraded' as const, score: 0, candidate: '', errorMessage: 'feet do not plausibly contact crank pedals; pedaling and wheel motion are not coordinated' },
  { id: 912, minutesAgo: 35, provider: 'chanshui' as const, model: 'claude-opus-5-5', status: 'success' as const, score: 96, candidate: 'claude-opus-5-5', errorMessage: '' },
  { id: 911, minutesAgo: 54, provider: 'pelican' as const, model: 'gpt-5.6-sol', status: 'success' as const, score: 0, candidate: '', errorMessage: '' },
  { id: 910, minutesAgo: 82, provider: 'chanshui' as const, model: 'gpt-6-astra', status: 'degraded' as const, score: 42, candidate: 'gpt-5.6-luna', errorMessage: 'reasoning depth and tool-call structure diverged from baseline' },
  { id: 909, minutesAgo: 120, provider: 'pelican' as const, model: 'gpt-5.6-sol', status: 'success' as const, score: 0, candidate: '', errorMessage: '' },
  { id: 908, minutesAgo: 185, provider: 'chanshui' as const, model: 'claude-sonnet-5-5', status: 'success' as const, score: 98, candidate: 'claude-sonnet-5-5', errorMessage: '' },
  { id: 907, minutesAgo: 260, provider: 'pelican' as const, model: 'gpt-5.6-sol', status: 'success' as const, score: 0, candidate: '', errorMessage: '' },
  { id: 906, minutesAgo: 420, provider: 'chanshui' as const, model: 'gpt-6-astra', status: 'success' as const, score: 95, candidate: 'gpt-6-astra', errorMessage: '' },
  { id: 905, minutesAgo: 780, provider: 'pelican' as const, model: 'gpt-5.6-sol', status: 'degraded' as const, score: 0, candidate: '', errorMessage: 'bicycle structure is disconnected or incomplete' },
  { id: 904, minutesAgo: 1480, provider: 'chanshui' as const, model: 'claude-opus-5-5', status: 'success' as const, score: 99, candidate: 'claude-opus-5-5', errorMessage: '' },
  { id: 903, minutesAgo: 1620, provider: 'pelican' as const, model: 'gpt-5.6-sol', status: 'success' as const, score: 0, candidate: '', errorMessage: '' },
  { id: 902, minutesAgo: 1790, provider: 'chanshui' as const, model: 'gpt-6-astra', status: 'success' as const, score: 97, candidate: 'gpt-6-astra', errorMessage: '' },
  { id: 901, minutesAgo: 1940, provider: 'pelican' as const, model: 'gpt-5.6-sol', status: 'degraded' as const, score: 0, candidate: '', errorMessage: 'wheel spokes misaligned and frame proportions distorted' },
].map((entry, index) => ({
  id: entry.id,
  group_id: 1,
  account_id: 29170 - index,
  model_id: entry.model,
  quality_provider: entry.provider,
  // Synthetic public summary; no external audit request or private report.
  audit_summary: entry.provider === 'chanshui'
    ? {
        score: entry.score,
        candidate_model: entry.candidate,
        sections: [
          { name: 'fingerprint', status: '', score: null },
          { name: 'thinking', status: entry.status === 'degraded' ? 'degraded' : 'pass', score: entry.score },
        ],
      }
    : undefined,
  status: entry.status,
  error_message: entry.errorMessage,
  created_at: new Date(Date.now() - entry.minutesAgo * 60_000).toISOString(),
}))
import { createSmallRetentionDemo } from './small-retention'
import { createSubsiteMock } from './subsite-mock'
import { createTeamsMock } from './teams-mock'
import { createFixtures, makeKey, settings } from './fixtures'
import { createUsageDraft, supportsCustomUsage, usagePayload, usageTemplate, validateUsageDraft } from '../src/utils/customUsage'
import type { CustomUsageConfig, CustomUsageResult, CustomUsageTemplate } from '../src/api/admin/customUsage'

export class PreviewError extends Error {
  constructor(
    public status: number,
    message: string,
    public reason?: string,
    public metadata?: Record<string, unknown>,
  ) { super(message) }
}

function prioritizeExactId<T extends { id: number }>(items: T[], exactId: number | null): T[] {
  if (exactId === null) return items
  const idx = items.findIndex(item => item.id === exactId)
  if (idx <= 0) return items
  return [items[idx], ...items.slice(0, idx), ...items.slice(idx + 1)]
}

function integer(value: string | null, fallback: number, max: number) {
  if (value === null || value === '') return fallback
  const n = Number(value)
  if (!Number.isSafeInteger(n) || n < 1 || n > max) throw new PreviewError(400, '无效的分页参数')
  return n
}

function page<T>(items: T[], query: URLSearchParams, maxPageSize = 100): PaginatedResponse<T> {
  const current = integer(query.get('page'), 1, 1_000_000)
  const size = integer(query.get('page_size'), 20, maxPageSize)
  return { items: items.slice((current - 1) * size, current * size), total: items.length,
    page: current, page_size: size, pages: Math.ceil(items.length / size) }
}

function sort<T extends object>(items: T[], query: URLSearchParams, allowed: string[], fallback: string): T[] {
  const key = query.get('sort_by') || fallback
  if (!allowed.includes(key)) throw new PreviewError(400, '演示不支持此排序字段')
  const direction = query.get('sort_order') === 'asc' ? 1 : -1
  return [...items].sort((a, b) => {
    const left = a[key as keyof T] ?? ''
    const right = b[key as keyof T] ?? ''
    return (left < right ? -1 : left > right ? 1 : 0) * direction
  })
}

function dateLabel(timestamp: string, timezone: string, hourly = false, seconds = false) {
  const parts = new Intl.DateTimeFormat('en-CA', {
    timeZone: timezone, year: 'numeric', month: '2-digit', day: '2-digit',
    ...(hourly || seconds ? { hour: '2-digit', hourCycle: 'h23' as const } : {}),
    ...(seconds ? { minute: '2-digit', second: '2-digit' } as const : {}),
  }).formatToParts(new Date(timestamp))
  const value = (type: string) => parts.find(part => part.type === type)?.value
  const day = `${value('year')}-${value('month')}-${value('day')}`
  return seconds ? `${day}T${value('hour')}:${value('minute')}:${value('second')}` : `${day}${hourly ? ` ${value('hour')}:00` : ''}`
}

function summarize(rows: UsageLog[]) {
  const total = (field: 'input_tokens' | 'output_tokens' | 'cache_creation_tokens' | 'cache_read_tokens' | 'total_cost' | 'actual_cost') => rows.reduce((sum, row) => sum + row[field], 0)
  const input = total('input_tokens'), output = total('output_tokens')
  const creation = total('cache_creation_tokens'), read = total('cache_read_tokens')
  return {
    total_requests: rows.length, total_input_tokens: input, total_output_tokens: output,
    total_cache_creation_tokens: creation, total_cache_read_tokens: read,
    total_cache_tokens: creation + read, total_tokens: input + output + creation + read,
    total_cost: total('total_cost'), total_actual_cost: total('actual_cost'),
    average_duration_ms: rows.length ? rows.reduce((sum, row) => sum + (row.duration_ms ?? 0), 0) / rows.length : 0,
  }
}

function chartSummary(rows: UsageLog[]) {
  const s = summarize(rows)
  return { requests: s.total_requests, input_tokens: s.total_input_tokens, output_tokens: s.total_output_tokens,
    cache_creation_tokens: s.total_cache_creation_tokens, cache_read_tokens: s.total_cache_read_tokens,
    total_tokens: s.total_tokens, cost: s.total_cost, actual_cost: s.total_actual_cost }
}

function buckets<T extends UsageLog>(rows: T[], key: (row: T) => string) {
  const result = new Map<string, T[]>()
  for (const row of rows) {
    const label = key(row)
    const bucket = result.get(label) ?? []
    bucket.push(row)
    result.set(label, bucket)
  }
  return [...result]
}

export function createMockApi(now = new Date()) {
  const data = createFixtures(now)
  const smallRetention = createSmallRetentionDemo(now)
  const subsiteMock = createSubsiteMock(now, data.user, data.groups)
  const teamsMock = createTeamsMock(now, data.user, data.groups, data.adminUsers)
  const customUsageConfigs = new Map<number, CustomUsageConfig>()
  const customUsageCache = new Map<number, CustomUsageResult>()
  let demoModelWhitelistAutoSyncSettings = { enabled: true, default_interval_hours: 6 }
  const copy = <T>(value: T): T => JSON.parse(JSON.stringify(value)) as T
  const sharedContracts: Record<string, Record<string, string>> = {
    bsc: { USDT: '0x55d398326f99059ff775485246999027b3197955', USDC: '0x8ac76a51cc950d9822d68b83fe1ad97b32cd580d' },
    ethereum: { USDT: '0xdac17f958d2ee523a2206206994597c13d831ec7', USDC: '0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48' },
    polygon: { USDT: '0xc2132d05d31c914a87c6611c10748aeb04b58e8f', USDC: '0x3c499c542cef5e3811e1192ce70d8cc03d5c3359' },
    base: { USDC: '0x833589fcd6edb6e08f4c7c32d4f71b54bda02913' },
  }
  const sharedMeta: Record<string, { conf: number; eta: number }> = {
    bsc: { conf: 3, eta: 35 }, ethereum: { conf: 12, eta: 90 }, polygon: { conf: 30, eta: 120 },
    plasma: { conf: 5, eta: 45 }, arbitrum: { conf: 5, eta: 40 }, base: { conf: 5, eta: 40 }, xlayer: { conf: 5, eta: 45 },
  }
  const demoCryptoConfig: CryptoConfig = {
    enabled: true, chains: ['ethereum', 'bsc', 'polygon'], rpc: {}, rpc_configured: ['ethereum', 'bsc', 'polygon'],
    sweep_global_threshold: 50, sweep_min_per_address: { ethereum: 10, bsc: 5, polygon: 5 },
    gas_topup: { ethereum: 0.008, bsc: 0.002, polygon: 0.5 }, hot_wallet_evm: demoDepositAddress, hot_wallet_solana: '',
    hot_index: 0, sweep_auto: false, auto_gas_on_deposit: true, sweep_concurrency: 4,
    confirmations: { ethereum: 12, bsc: 3, polygon: 30 }, scan_range: { ethereum: 500, bsc: 1000, polygon: 1000 },
    scan_concurrency: { ethereum: 2, bsc: 2, polygon: 2 }, scan_interval_seconds: 5, scan_interval_by_chain: { ethereum: 12 },
    observe_head_enabled: true, observe_head_interval_seconds: 5, recent_replay_interval_seconds: 20,
    recent_replay_window: 2000, recent_replay_batch_blocks: 500, get_logs_address_batch_size: 200,
    credited_recheck_interval_seconds: 60, provisional_recheck_interval_seconds: 10, credited_recheck_window_minutes: 60,
    idle_guard_interval_seconds: 5, chain_proof_ttl_seconds: 300, node_status_tick_seconds: 15, node_status_cache_ttl_seconds: 5,
    credit_min_amount: 0.001, credit_max_amount: 10000, credit_multiplier: 6.7, credit_bonus_percent: 1,
    credit_rate_mode: 'okx_c2c', okx_c2c_price_url: '', native_price_url: '',
    shared_address: {
      enabled: true,
      chains: Object.fromEntries(['bsc', 'ethereum', 'polygon'].map(c => [c, { enabled: true, receive_address: demoSharedReceiveAddress, tokens: ['USDT', 'USDC'] }])),
      min_amount: 10, max_amount: 5000, order_ttl_minutes: 15, amount_step: '0.01',
      max_active_orders_per_user: 1, user_cooldown_seconds: 60, slot_reuse_cooldown_minutes: 15,
    },
  }
  const makeSharedOrder = (o: Partial<AdminSharedOrder> & Pick<AdminSharedOrder, 'id' | 'order_no' | 'user_id' | 'chain' | 'token_symbol' | 'base_amount' | 'payable_amount' | 'expected_credit' | 'status' | 'expires_at' | 'created_at'>): AdminSharedOrder => ({
    receive_address: demoSharedReceiveAddress, token_contract: sharedContracts[o.chain]?.[o.token_symbol] ?? '0x' + '55'.repeat(20),
    credit_rate: '6.68317', credit_base_rate: '6.617', credit_bonus_percent: '1', credit_rate_source: 'okx_c2c',
    tx_hash: '', log_index: -1, confirmations: 0, required_confirmations: sharedMeta[o.chain]?.conf ?? 5, ...o,
  })
  let nextDemoSharedOrderId = 5003
  const demoSharedOrders: AdminSharedOrder[] = [
    makeSharedOrder({
      id: 5002, order_no: 'CSU20261205A1B2C3D4E5F60002', user_id: data.user.id, user_email: data.user.email,
      chain: 'bsc', token_symbol: 'USDT', base_amount: '50', payable_amount: '50.02', expected_credit: '334.292163',
      status: 'paid', tx_hash: '0x' + 'd4'.repeat(32), log_index: 4, from_address: '0x' + '99'.repeat(20), block_number: 49_811_920,
      confirmations: 3, expires_at: new Date(now.getTime() - 25 * 60_000).toISOString(),
      paid_at: new Date(now.getTime() - 32 * 60_000).toISOString(), created_at: new Date(now.getTime() - 40 * 60_000).toISOString(),
    }),
    makeSharedOrder({
      id: 5001, order_no: 'CSU20261205A1B2C3D4E5F60001', user_id: data.adminUsers[1]?.id ?? 102, user_email: data.adminUsers[1]?.email ?? 'member@example.test',
      chain: 'ethereum', token_symbol: 'USDC', base_amount: '100', payable_amount: '100.03', expected_credit: '668.517495',
      status: 'confirming', tx_hash: '0x' + 'e5'.repeat(32), log_index: 1, from_address: '0x' + '88'.repeat(20), block_number: 21_480_115,
      confirmations: 6, expires_at: new Date(Date.now() + 8 * 60_000).toISOString(), created_at: new Date(Date.now() - 5 * 60_000).toISOString(),
    }),
  ]
  const expireDemoSharedOrders = () => {
    const nowMs = Date.now()
    for (const o of demoSharedOrders) if (o.status === 'pending' && Date.parse(o.expires_at) <= nowMs) o.status = 'expired'
  }
  const toUserSharedOrder = (order: AdminSharedOrder): SharedDepositOrder => {
    const { user_email: _e, manual_confirm_note: _n, ...rest } = copy(order)
    return { ...rest, server_time: new Date().toISOString() }
  }
  const customUsageAccount = (id: number) => {
    const account = data.adminAccounts.find(item => item.id === id)
    if (!account) throw new PreviewError(404, '本地演示账号不存在')
    if (!supportsCustomUsage(account)) throw new PreviewError(422, '仅自定义地址的 API Key 账号支持用量查询')
    return account
  }
  const defaultCustomUsage = (id: number) => ({ ...createUsageDraft(String(customUsageAccount(id).credentials?.base_url)), configured: false, has_api_key: false, has_access_token: false })
  const readCustomUsageConfig = (id: number): CustomUsageConfig => {
    customUsageAccount(id)
    return copy(customUsageConfigs.get(id) ?? defaultCustomUsage(id))
  }
  function normalizePreviewUsage(id: number, body: Record<string, unknown>): CustomUsageConfig {
    const previous = readCustomUsageConfig(id)
    const config = copy(body) as unknown as CustomUsageConfig
    try {
      if (typeof config.enabled !== 'boolean' || !['custom', 'general', 'newapi', 'sub2api'].includes(config.template) || config.request?.method !== 'GET' || validateUsageDraft(config)) throw new Error('invalid')
      for (const key of ['api_key', 'access_token'] as const) if (config[key] !== undefined && typeof config[key] !== 'string') throw new Error('invalid')
      for (const key of ['clear_api_key', 'clear_access_token'] as const) if (config[key] !== undefined && typeof config[key] !== 'boolean') throw new Error('invalid')
    } catch { throw new PreviewError(422, '无效的本地用量查询配置') }
    const clean = usagePayload(config)
    const hasAPIKey = config.clear_api_key ? false : !!config.api_key?.trim() || !!previous.has_api_key
    const hasAccessToken = config.clear_access_token ? false : !!config.access_token?.trim() || !!previous.has_access_token
    // Fixture mode retains presence flags only. No actual credential is persisted or transmitted.
    delete clean.api_key; delete clean.access_token; delete clean.clear_api_key; delete clean.clear_access_token
    const url = new URL(clean.request.url.replace('{{baseUrl}}', clean.base_url))
    for (const key of [...url.searchParams.keys()]) {
      if (!url.searchParams.get(key)?.includes('{{')) url.searchParams.set(key, '')
    }
    clean.request.url = url.toString().replace(clean.base_url, '{{baseUrl}}').replace(/%7B/gi, '{').replace(/%7D/gi, '}')
    for (const [name, value] of Object.entries(clean.request.headers)) {
      if (!['{{apiKey}}', 'Bearer {{apiKey}}', '{{accessToken}}', 'Bearer {{accessToken}}', '{{userId}}', 'application/json'].includes(value)) clean.request.headers[name] = ''
    }
    return { ...clean, configured: true, has_api_key: hasAPIKey, has_access_token: hasAccessToken }
  }
  function previewUsageResult(config: CustomUsageConfig, configured = true): CustomUsageResult {
    const base = { enabled: config.enabled, configured, interval_minutes: config.interval_minutes, unit: '' }
    if (!config.enabled || !configured) return base
    const amounts: Record<CustomUsageTemplate, { remaining: number; used: number }> = {
      general: { remaining: 128.64, used: 21.36 },
      newapi: { remaining: 42.5, used: 7.5 },
      sub2api: { remaining: 80.25, used: 19.75 },
      custom: { remaining: 25, used: 5 },
    }
    return { ...base, ...amounts[config.template], unit: 'USD', plan_name: '本地演示 · ' + config.template, updated_at: now.toISOString() }
  }
  // Seed one example of each built-in template on the first account page.
  data.adminAccounts.filter(supportsCustomUsage).reverse().slice(0, 3).forEach((account, index) => {
    const template = (['general', 'newapi', 'sub2api'] as const)[index]
    const config: CustomUsageConfig = { ...createUsageDraft(String(account.credentials?.base_url)), ...usageTemplate(template), enabled: true, configured: true, template, has_api_key: template !== 'newapi', has_access_token: template === 'newapi', ...(template === 'newapi' ? { user_id: '3064' } : {}) }
    customUsageConfigs.set(account.id, config)
    customUsageCache.set(account.id, previewUsageResult(config))
  })
  const demoInvoiceConfig = {
    invoice_enabled: true,
    invoice_api_base_url: 'https://invoice.example.com',
    invoice_api_key_configured: true,
    invoice_fee_surcharge_percent: 1,
    invoice_cny_to_balance_rate: 0,
    invoice_default_item: '技术服务费',
    invoice_min_amount_cny: 0.01,
    invoice_webhook_url: 'https://preview.example.com/api/v1/payment/webhook/invoice',
    invoice_webhook_secret_configured: true,
  }
  const demoZeroOutputSettings = {
    zero_output_client_cancel_default_policy: 'bill_after_accepted' as 'waive_always' | 'bill_after_accepted' | 'bill_always',
    zero_output_cancel_guard_enabled: true,
    zero_output_cancel_guard_hourly_threshold: 100,
    zero_output_cancel_guard_ratio_threshold: 0.6,
  }
  const adminSettings = () => ({
    ...settings, ops_monitoring_enabled: true, ops_realtime_monitoring_enabled: false,
    ops_query_mode_default: 'auto', custom_menu_items: [],
    payment_recharge_center_enabled: data.checkoutInfo.recharge_center_enabled === true,
    payment_enabled_types: data.paymentConfig.enabled_payment_types,
    ...demoInvoiceConfig,
    ...demoZeroOutputSettings,
  })
  const demoInvoiceRates: Record<string, number> = { EXEMPT: 3, '6%': 10, '13%': 17 }
  const demoInvoiceTaxRates: Record<string, string[]> = {
    default_normal: ['EXEMPT', '6%', '13%'],
    default_special: ['6%', '13%'],
    tech_normal: ['EXEMPT'],
    tech_special: ['6%', '13%'],
  }
  let nextDemoInvoiceId = 7103
  const demoInvoices: Array<Record<string, unknown>> = [
    {
      id: 7102,
      invoice_no: 'INV202612040002DEMO',
      user_id: data.user.id,
      user_email: data.user.email,
      status: 'PENDING_REVIEW',
      upstream_invoice_id: '',
      upstream_status: '',
      red_flush_status: 'NONE',
      downloadable: false,
      upstream_refunded: false,
      order_count: 1,
      invoice_amount_cny: 128.0,
      credited_amount_total: 128.0,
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
      buyer_tax_id: '91310000MA00000001',
      category: 'normal',
      seller: 'default',
      tax_rate: 'EXEMPT',
      item_name: '技术服务费',
      created_at: new Date(now.getTime() - 2 * 3600_000).toISOString(),
      updated_at: new Date(now.getTime() - 2 * 3600_000).toISOString(),
      orders: [
        { id: 1, invoice_request_id: 7102, payment_order_id: 50998, user_id: data.user.id, order_out_trade_no: 'LOCAL-DEMO-20260910-098', order_type: 'balance', order_pay_amount_cny: 128, order_credited_amount: 128, active: true, created_at: new Date(now.getTime() - 2 * 3600_000).toISOString() },
      ],
    },
    {
      id: 7101,
      invoice_no: 'INV202612010001DEMO',
      user_id: data.user.id,
      user_email: data.user.email,
      status: 'COMPLETED',
      upstream_invoice_id: 'inv_demo_completed',
      upstream_status: 'COMPLETED',
      red_flush_status: 'NONE',
      downloadable: true,
      upstream_refunded: false,
      order_count: 2,
      invoice_amount_cny: 500.0,
      credited_amount_total: 500.0,
      upstream_fee_rate: 6,
      surcharge_fee_rate: 1,
      user_fee_rate: 7,
      cny_to_balance_rate: 1,
      fee_amount_cny: 35.0,
      fee_balance_amount: 35.0,
      upstream_charge_cny: 30.0,
      fee_deducted: true,
      fee_refunded: false,
      buyer_name: '星河云计算有限公司',
      buyer_tax_id: '91440300MA00000088',
      category: 'special',
      seller: 'default',
      tax_rate: '6%',
      item_name: '技术服务费',
      created_at: new Date(now.getTime() - 4 * 86400_000).toISOString(),
      updated_at: new Date(now.getTime() - 3 * 86400_000).toISOString(),
      orders: [
        { id: 2, invoice_request_id: 7101, payment_order_id: 50991, user_id: data.user.id, order_out_trade_no: 'LOCAL-DEMO-20260901-091', order_type: 'balance', order_pay_amount_cny: 200, order_credited_amount: 200, active: true, created_at: new Date(now.getTime() - 4 * 86400_000).toISOString() },
        { id: 3, invoice_request_id: 7101, payment_order_id: 50992, user_id: data.user.id, order_out_trade_no: 'LOCAL-DEMO-20260902-092', order_type: 'balance', order_pay_amount_cny: 300, order_credited_amount: 300, active: true, created_at: new Date(now.getTime() - 4 * 86400_000).toISOString() },
      ],
    },
  ]
  const ALLOWED_REDEEM_HISTORY_TYPES = new Set([
    'balance',
    'payment_balance',
    'admin_balance',
    'concurrency',
    'admin_concurrency',
    'subscription',
    'invitation',
    'subsite_bonus',
    'affiliate_balance',
    'crypto_revoke',
    'invoice_fee',
    'invoice_fee_refund',
  ])
  const isCallerSubsite = () => Boolean(data.user.subsite_id && data.user.subsite_id > 0)
  const isInvoiceActive = () => !isCallerSubsite() && demoInvoiceConfig.invoice_enabled === true
  const resolveDemoRedeemBalanceRate = (): { balancePerCNY: number; cnyPerBalance: number } => {
    if (Number.isFinite(demoInvoiceConfig.invoice_cny_to_balance_rate) && demoInvoiceConfig.invoice_cny_to_balance_rate > 0) {
      return { balancePerCNY: demoInvoiceConfig.invoice_cny_to_balance_rate, cnyPerBalance: 0 }
    }
    if (Number.isFinite(data.paymentConfig.balance_recharge_multiplier) && data.paymentConfig.balance_recharge_multiplier > 0) {
      return { balancePerCNY: data.paymentConfig.balance_recharge_multiplier, cnyPerBalance: 0 }
    }
    if (Number.isFinite(data.paymentConfig.subscription_usd_to_cny_rate) && data.paymentConfig.subscription_usd_to_cny_rate > 0) {
      return { balancePerCNY: 0, cnyPerBalance: data.paymentConfig.subscription_usd_to_cny_rate }
    }
    return { balancePerCNY: 1, cnyPerBalance: 0 }
  }
  const parseRedeemSourceRefCNY = (sourceRef?: string): number | null => {
    if (!sourceRef || !sourceRef.trim()) return null
    for (const part of sourceRef.split(/[|;,]/)) {
      const seg = part.trim()
      if (seg.length <= 4 || !seg.slice(0, 4).toLowerCase().startsWith('cny:')) continue
      const parsed = Number(seg.slice(4).trim())
      if (!Number.isFinite(parsed)) continue
      const rounded = Number(parsed.toFixed(2))
      if (rounded >= 0.01 && rounded <= 9_999_999_999.99) return rounded
    }
    return null
  }
  const resolveDemoRedeemPayCNY = (item: { value: number; source_ref?: string }): number => {
    const explicit = parseRedeemSourceRefCNY(item.source_ref)
    if (explicit !== null) return explicit
    const val = Number(item.value || 0)
    const rate = resolveDemoRedeemBalanceRate()
    if (rate.balancePerCNY > 0) {
      return Number((val / rate.balancePerCNY).toFixed(2))
    }
    if (rate.cnyPerBalance > 0) {
      return Number((val * rate.cnyPerBalance).toFixed(2))
    }
    return Number(val.toFixed(2))
  }
  const isLegacyShadowRedeemCode = (item: { code?: string; code_prefix?: string }) => {
    const code = String(item.code || '').trim()
    const prefix = String(item.code_prefix || '').trim()
    return (
      code.startsWith('PAY-') ||
      code.toLowerCase().startsWith('crypto-') ||
      prefix.startsWith('PAY-') ||
      prefix.toLowerCase().startsWith('crypto-')
    )
  }
  const enrichRedeemHistoryItem = (item: (typeof data.redeemHistory)[number]) => {
    const cloned = copy(item) as (typeof data.redeemHistory)[number] & {
      subsite_id?: number | null
      source_ref?: string
      code_prefix?: string
    }
    delete cloned.invoice
    delete cloned.invoice_eligible
    delete cloned.invoice_amount_cny
    if (!isInvoiceActive()) return cloned
    if (cloned.subsite_id != null && cloned.subsite_id > 0) return cloned
    if (cloned.status !== 'used' || cloned.type !== 'balance') {
      return cloned
    }
    if (isLegacyShadowRedeemCode(cloned)) {
      return cloned
    }
    if (!(Number(cloned.value || 0) > 0)) return cloned
    if (item.invoice) {
      cloned.invoice = copy(item.invoice)
      cloned.invoice_eligible = false
      return cloned
    }
    const payCNY = resolveDemoRedeemPayCNY(cloned)
    if (payCNY < 0.01) return cloned
    cloned.invoice_eligible = true
    cloned.invoice_amount_cny = payCNY
    return cloned
  }
  const parseUniquePositiveIds = (raw: unknown): number[] => {
    if (raw === undefined || raw === null) return []
    if (!Array.isArray(raw)) throw new PreviewError(400, '无效的开票条目参数', 'INVALID_ORDER_SELECTION')
    const seen = new Set<number>()
    for (const entry of raw) {
      const id = Number(entry)
      if (!Number.isSafeInteger(id) || id <= 0) {
        throw new PreviewError(400, '开票条目 ID 必须为正整数', 'INVALID_ORDER_SELECTION')
      }
      seen.add(id)
    }
    return [...seen]
  }
  const validateInvoiceSelections = (rawOrderIds: unknown, rawRedeemIds: unknown) => {
    if (!isInvoiceActive()) {
      throw new PreviewError(403, '发票功能暂未开启', 'INVOICE_DISABLED')
    }
    const orderIds = parseUniquePositiveIds(rawOrderIds)
    const redeemIds = parseUniquePositiveIds(rawRedeemIds)
    const totalCount = orderIds.length + redeemIds.length
    if (totalCount < 1 || totalCount > 100) {
      throw new PreviewError(400, '请至少选择 1 笔（最多 100 笔）符合条件的记录', 'INVALID_ORDER_SELECTION')
    }
    const matchedOrders = orderIds.map((id) => {
      const order = data.paymentOrders.find(o => o.id === id)
      if (!order) throw new PreviewError(404, '本地演示订单不存在', 'ORDER_NOT_FOUND')
      if (order.user_id !== data.user.id) throw new PreviewError(403, '订单不属于当前用户', 'ORDER_FORBIDDEN')
      if (order.subsite_id) throw new PreviewError(403, '发票功能暂未开启', 'INVOICE_DISABLED')
      if (order.invoice) throw new PreviewError(409, '所选订单中存在已申请开票的订单', 'ORDER_ALREADY_INVOICED')
      if (order.status !== 'COMPLETED') throw new PreviewError(400, '仅已完成订单支持开票', 'ORDER_NOT_COMPLETED')
      if (Number(order.refund_amount || 0) > 0) throw new PreviewError(400, '已退款订单不支持开票', 'ORDER_REFUNDED')
      if (order.currency && order.currency.toUpperCase() !== 'CNY') {
        throw new PreviewError(400, '仅人民币支付订单支持开票', 'ORDER_CURRENCY_UNSUPPORTED')
      }
      if (Number(order.pay_amount || 0) < 0.01) {
        throw new PreviewError(400, '订单金额低于最小开票金额', 'ORDER_AMOUNT_TOO_SMALL')
      }
      return order
    })
    const matchedRedeems = redeemIds.map((id) => {
      const item = data.redeemHistory.find(r => r.id === id) as ((typeof data.redeemHistory)[number] & { subsite_id?: number | null; source_ref?: string }) | undefined
      if (!item) throw new PreviewError(404, '本地演示充值记录不存在', 'REDEEM_NOT_FOUND')
      if (item.subsite_id != null && item.subsite_id > 0) {
        throw new PreviewError(403, '发票功能暂未开启', 'INVOICE_DISABLED')
      }
      if (item.invoice) throw new PreviewError(409, '所选充值记录已关联有效开票申请', 'ORDER_ALREADY_INVOICED')
      if (item.status !== 'used') throw new PreviewError(400, '仅已使用的充值记录支持开票', 'REDEEM_NOT_USED')
      if (item.type !== 'balance') {
        throw new PreviewError(400, '仅支持正向余额兑换码充值记录开票', 'REDEEM_TYPE_UNSUPPORTED')
      }
      if (isLegacyShadowRedeemCode(item)) {
        throw new PreviewError(400, '仅支持正向余额兑换码充值记录开票', 'REDEEM_TYPE_UNSUPPORTED')
      }
      if (!(Number(item.value || 0) > 0)) {
        throw new PreviewError(400, '仅正向入账金额支持开票', 'REDEEM_AMOUNT_NON_POSITIVE')
      }
      const payCNY = resolveDemoRedeemPayCNY(item)
      if (payCNY < 0.01) {
        throw new PreviewError(400, '记录折合人民币面额低于最小开票金额', 'ORDER_AMOUNT_TOO_SMALL')
      }
      return { item, payCNY }
    })
    return { matchedOrders, matchedRedeems }
  }
  const computeDemoInvoicePreview = (orderIds: number[], redeemIds: number[], taxRate: string) => {
    const { matchedOrders, matchedRedeems } = validateInvoiceSelections(orderIds, redeemIds)
    const orderPaySum = matchedOrders.reduce((s, o) => s + Number(o.pay_amount || 0), 0)
    const redeemPaySum = matchedRedeems.reduce((s, r) => s + r.payCNY, 0)
    const invoiceAmountCNY = Number((orderPaySum + redeemPaySum).toFixed(2))
    const orderCreditedSum = matchedOrders.reduce((s, o) => s + Number(o.amount || 0), 0)
    const redeemCreditedSum = matchedRedeems.reduce((s, r) => s + Number(r.item.value || 0), 0)
    const creditedTotal = Number((orderCreditedSum + redeemCreditedSum).toFixed(8))
    const upRate = demoInvoiceRates[taxRate] ?? 3
    const surRate = demoInvoiceConfig.invoice_fee_surcharge_percent
    const userRate = upRate + surRate
    const feeCNY = Number(((invoiceAmountCNY * userRate) / 100).toFixed(2))
    const usedOverride = demoInvoiceConfig.invoice_cny_to_balance_rate > 0
    const convRate = usedOverride
      ? demoInvoiceConfig.invoice_cny_to_balance_rate
      : (invoiceAmountCNY > 0 ? creditedTotal / invoiceAmountCNY : 1)
    const feeBal = Number((usedOverride ? feeCNY * convRate : (invoiceAmountCNY > 0 ? (feeCNY * creditedTotal) / invoiceAmountCNY : 0)).toFixed(4))
    const avail = Number(data.user.balance.toFixed(4))
    return {
      order_count: matchedOrders.length + matchedRedeems.length,
      invoice_amount_cny: invoiceAmountCNY,
      credited_amount_total: creditedTotal,
      upstream_fee_rate: upRate,
      surcharge_fee_rate: surRate,
      user_fee_rate: userRate,
      cny_to_balance_rate: Number(convRate.toFixed(6)),
      used_override_rate: usedOverride,
      fee_amount_cny: feeCNY,
      fee_balance_amount: feeBal,
      user_balance: avail,
      unsettled_balance: 0,
      available_balance: avail,
      remaining_balance: Number((avail - feeBal).toFixed(4)),
      sufficient_balance: avail >= feeBal,
      matchedOrders,
      matchedRedeems,
    }
  }
  const scheduledPlanOverrides = new Map<number, Record<string, unknown>>()
  let nextScheduledPlanID = 99
  let nextId = data.keys.length + 1
  const demoKeySecrets = new Map<string, number>()
  const demoSecretSeals = new Map<number, Record<string, unknown>>()
  const platformDemoModels: Record<string, string[]> = {
    anthropic: ['claude-sonnet-5-5', 'claude-opus-5-5', 'claude-sonnet-4-6'],
    openai: ['gpt-6.2-sol', 'gpt-6.1-sol', 'gpt-5.6-sol'],
    gemini: ['gemini-4-neon', 'gemini-4-hydrogen', 'gemini-4-carbon', 'gemini-3.8-flash'],
    grok: ['grok-4.7', 'grok-4.6', 'grok-4.5'],
    deepseek: ['deepseek-v4.1-flash', 'deepseek-v4-pro'],
    kimi: ['kimi-k3.1-pro', 'kimi-k3'],
  }
  const modelsForBearer = (authorization?: string): string[] => {
    const token = (authorization || '').replace(/^Bearer\s+/i, '').trim()
    const keyId = token ? demoKeySecrets.get(token) : undefined
    if (!keyId) return data.models
    const key = data.keys.find(item => item.id === keyId)
    if (!key) return data.models
    const ids = new Set<number>(key.group_ids?.length ? key.group_ids : key.group_id ? [key.group_id] : [])
    const matchedGroups = data.groups.filter(group => ids.has(group.id))
    const list: string[] = []
    for (const group of matchedGroups) {
      for (const model of platformDemoModels[group.platform] || []) {
        if (!list.includes(model)) list.push(model)
      }
    }
    return list.length ? list : data.models
  }
  let nextOrderId = Math.max(...data.paymentOrders.map(order => order.id)) + 1
  let nextRedeemId = Math.max(...data.redeemHistory.map(item => item.id)) + 1
  const usedDemoCodes = new Set<string>()
  let createVerificationMode: 'auto' | 'on' | 'off' = 'auto'
  const demoBarkSettings = { configured: false, enabled: false }
  const demoNotifyChannels: Record<'feishu' | 'wecom', { channel_type: 'feishu' | 'wecom'; configured: boolean; secret_configured: boolean; enabled: boolean }> = {
    feishu: { channel_type: 'feishu', configured: false, secret_configured: false, enabled: false },
    wecom: { channel_type: 'wecom', configured: false, secret_configured: false, enabled: false },
  }
  const demoGroupWatchSubscriptions = new Set<number>(
    data.groups.length > 0 ? [data.groups[0].id] : []
  )
  const demoGroupWatchNotifications: Array<{
    id: number
    group_id: number
    event_type: 'price_changed' | 'status_black' | 'status_green'
    title: string
    content: string
    metadata: Record<string, string>
    read_at: string | null
    created_at: string
  }> = [
    {
      id: 901,
      group_id: data.groups[0]?.id ?? 1,
      event_type: 'price_changed',
      title: `分组改价：${data.groups[0]?.name ?? 'Claude 混合号池'}`,
      content: `您订阅的分组「${data.groups[0]?.name ?? 'Claude 混合号池'}」（Anthropic）发生价格调整：基础倍率 0.80x → 0.90x（上涨 +0.10x）。`,
      metadata: { platform: 'anthropic', old_rate: '0.8', new_rate: '0.9' },
      read_at: null,
      created_at: new Date(now.getTime() - 12 * 60_000).toISOString(),
    },
    {
      id: 902,
      group_id: data.groups[0]?.id ?? 1,
      event_type: 'status_green',
      title: `分组已恢复（绿）：${data.groups[0]?.name ?? 'Claude 混合号池'}`,
      content: `您订阅的分组「${data.groups[0]?.name ?? 'Claude 混合号池'}」（Anthropic）已恢复绿色可用（当前可用率 96.4%，缓存率 42.0%）。`,
      metadata: { platform: 'anthropic', cache_rate: '42.0%', availability_rate: '96.4%' },
      read_at: null,
      created_at: new Date(now.getTime() - 28 * 60_000).toISOString(),
    },
    {
      id: 903,
      group_id: data.groups[0]?.id ?? 1,
      event_type: 'status_black',
      title: `分组不可用（黑）：${data.groups[0]?.name ?? 'Claude 混合号池'}`,
      content: `您订阅的分组「${data.groups[0]?.name ?? 'Claude 混合号池'}」（Anthropic）已变为黑色不可用（缓存率低于 30%；当前可用率 81.9%，缓存率 18.2%）。`,
      metadata: { platform: 'anthropic', cache_rate: '18.2%', availability_rate: '81.9%' },
      read_at: new Date(now.getTime() - 40 * 60_000).toISOString(),
      created_at: new Date(now.getTime() - 45 * 60_000).toISOString(),
    },
  ]
  let demoPersonalKeySeq = 1
  let demoPersonalApiKey: {
    exists: boolean
    key_prefix?: string
    allow_api_key_write: boolean
    created_at?: string | null
    updated_at?: string | null
    last_used_at?: string | null
    last_used_ip?: string
    rate_limit_rpm: number
    write_rate_limit_rpm: number
  } = {
    exists: false,
    allow_api_key_write: false,
    rate_limit_rpm: 240,
    write_rate_limit_rpm: 60,
  }
  const verificationFactors = () => {
    const defaultRequired = false
    const required = createVerificationMode === 'on'
      ? true
      : createVerificationMode === 'off'
        ? false
        : defaultRequired
    return {
      password_available: true,
      totp_enabled: false,
      passkey_count: 0,
      preferred: 'password',
      available_methods: ['password'],
      seal_available: true,
      create_verification_required: required,
      create_verification_mode: createVerificationMode,
      create_verification_configurable: true,
      create_verification_default_required: defaultRequired,
    }
  }
  const timezoneOf = (query: URLSearchParams) => {
    const timezone = query.get('timezone') || 'UTC'
    try { new Intl.DateTimeFormat('en', { timeZone: timezone }) } catch { throw new PreviewError(400, '无效的时区') }
    return timezone
  }
  const matchesUsageRequestId = (
    row: { request_id?: string | null; response_request_id?: string | null; client_request_id?: string | null; response_msg_id?: string | null; upstream_request_id?: string | null },
    rawInput: string | null,
    includeUpstream: boolean,
  ): boolean => {
    const input = rawInput?.trim() ?? ''
    if (!input) return true
    const candidates = [
      row.request_id,
      row.response_request_id,
      row.client_request_id,
      row.response_msg_id,
      ...(includeUpstream ? [row.upstream_request_id] : []),
    ].filter((val): val is string => typeof val === 'string' && val.trim().length > 0)
    if (input.startsWith('=')) {
      const target = input.slice(1).trim()
      const base = target.replace(/^(?:client:|local:)/, '')
      return candidates.some(val => val === target || val === base || val === `client:${base}` || val === `local:${base}`)
    }
    if (input.startsWith('^')) {
      const target = input.slice(1).trim().toLowerCase()
      const base = target.replace(/^(?:client:|local:)/, '')
      return candidates.some(val => {
        const lower = val.toLowerCase()
        return lower.startsWith(target) || lower.startsWith(base) || lower.startsWith(`client:${base}`) || lower.startsWith(`local:${base}`)
      })
    }
    const needle = input.toLowerCase()
    return candidates.some(val => val.toLowerCase().includes(needle))
  }
  function filteredUsage(query: URLSearchParams) {
    const timezone = timezoneOf(query)
    const start = query.get('start_date'), end = query.get('end_date')
    for (const date of [start, end]) {
      if (date && (!/^\d{4}-\d{2}-\d{2}$/.test(date) || !Number.isFinite(Date.parse(date)))) {
        throw new PreviewError(400, '无效的日期')
      }
    }
    if (start && end && start > end) throw new PreviewError(400, '开始日期不能晚于结束日期')
    const teamIdRaw = query.get('team_id')
    let sourceUsage = data.usage
    if (teamIdRaw !== null && teamIdRaw !== '') {
      const teamId = Number(teamIdRaw)
      if (!Number.isSafeInteger(teamId) || teamId <= 0) {
        throw new PreviewError(400, 'Invalid team_id')
      }
      sourceUsage = teamsMock.getTeamUsageLogs(teamId)
    }
    return sourceUsage.filter(row => {
      for (const field of ['api_key_id', 'group_id', 'billing_type', 'billing_mode', 'request_type', 'stream', 'native_compaction_v2'] as const) {
        const filter = query.get(field)
        if (filter !== null && filter !== '' && String(row[field]) !== filter) return false
      }
      if (!matchesUsageRequestId(row, query.get('request_id'), false)) return false
      const model = query.get('model')?.toLowerCase()
      if (model && !row.model.toLowerCase().includes(model)) return false
      if (start || end) {
        const date = dateLabel(row.created_at, timezone)
        if ((start && date < start) || (end && date > end)) return false
      }
      return true
    })
  }
  function charts(query: URLSearchParams) {
    const rows = filteredUsage(query)
    const timezone = timezoneOf(query)
    const granularity = query.get('granularity') || 'day'
    if (!['day', 'hour'].includes(granularity)) throw new PreviewError(400, '无效的时间粒度')
    return {
      generated_at: data.now, start_date: query.get('start_date') || dateLabel(data.usage[0].created_at, timezone),
      end_date: query.get('end_date') || dateLabel(data.now, timezone), granularity,
      trend: buckets(rows, row => dateLabel(row.created_at, timezone, granularity === 'hour'))
        .map(([date, items]) => ({ date, ...chartSummary(items) })).sort((a, b) => a.date.localeCompare(b.date)),
      models: buckets(rows, row => row.model).map(([model, items]) => ({ model, ...chartSummary(items) }))
        .sort((a, b) => b.total_tokens - a.total_tokens),
      groups: buckets(rows, row => String(row.group_id)).map(([id, items]) => ({ group_id: Number(id),
        group_name: data.groups.find(group => group.id === Number(id))?.name ?? '演示', ...chartSummary(items) })),
    }
  }
  function filteredAdminUsage(query: URLSearchParams): AdminUsageLog[] {
    const timezone = timezoneOf(query)
    const start = query.get('start_date'), end = query.get('end_date')
    for (const date of [start, end]) {
      if (date && (!/^\d{4}-\d{2}-\d{2}(?:T\d{2}:\d{2}:\d{2})?$/.test(date) || !Number.isFinite(Date.parse(date)))) {
        throw new PreviewError(400, '无效的日期')
      }
    }
    if (start && end && start > end) throw new PreviewError(400, '开始日期不能晚于结束日期')
    return data.adminUsage.filter(row => {
      for (const field of ['user_id', 'api_key_id', 'account_id', 'group_id', 'billing_type', 'billing_mode', 'request_type', 'stream', 'native_compaction_v2'] as const) {
        const filter = query.get(field)
        if (filter !== null && filter !== '' && String(row[field]) !== filter) return false
      }
      if (!matchesUsageRequestId(row, query.get('request_id'), true)) return false
      const model = query.get('model')?.toLowerCase()
      if (model && !row.model.toLowerCase().includes(model)) return false
      if (start || end) {
        const date = dateLabel(row.created_at, timezone, false, true)
        if ((start && date < (start.includes('T') ? start : start + 'T00:00:00')) ||
            (end && date > (end.includes('T') ? end : end + 'T23:59:59'))) return false
      }
      return true
    })
  }
  let dashboardRefreshCount = 0
  function isDashboardManualRefresh(query: URLSearchParams) {
    const refresh = query.get('refresh')?.trim().toLowerCase()
    const nocache = query.get('nocache')?.trim().toLowerCase()
    return refresh === 'true' || refresh === '1' || nocache === 'true' || nocache === '1'
  }
  function currentDashboardTimestamp() {
    return dashboardRefreshCount > 0
      ? new Date(now.getTime() + dashboardRefreshCount * 1000).toISOString()
      : data.now
  }
  function maybeRecordManualDashboardRefresh(query: URLSearchParams) {
    if (!isDashboardManualRefresh(query)) return
    dashboardRefreshCount += 1
    const base = data.adminUsage[data.adminUsage.length - 1]
    if (!base) return
    const nextId = base.id + dashboardRefreshCount
    const input = 12_400 + dashboardRefreshCount * 500
    const output = 3_200 + dashboardRefreshCount * 150
    const cacheRead = 6_400
    const cacheCreation = 400
    const inputCost = input * 3 / 1_000_000
    const outputCost = output * 12 / 1_000_000
    const cacheReadCost = cacheRead * 0.3 / 1_000_000
    const cacheCreationCost = cacheCreation * 3.75 / 1_000_000
    const totalCost = inputCost + outputCost + cacheReadCost + cacheCreationCost
    data.adminUsage.push({
      ...base,
      id: nextId,
      request_id: `admin-preview-refresh-${dashboardRefreshCount}`,
      upstream_request_id: `upstream-refresh-${dashboardRefreshCount}`,
      input_tokens: input,
      output_tokens: output,
      cache_read_tokens: cacheRead,
      cache_creation_tokens: cacheCreation,
      cache_creation_5m_tokens: cacheCreation,
      input_cost: inputCost,
      output_cost: outputCost,
      cache_read_cost: cacheReadCost,
      cache_creation_cost: cacheCreationCost,
      total_cost: totalCost,
      actual_cost: totalCost,
      account_stats_cost: totalCost * (base.account_rate_multiplier ?? 1),
      created_at: data.now,
    })
  }
  function adminCharts(query: URLSearchParams) {
    const rows = filteredAdminUsage(query)
    const timezone = timezoneOf(query)
    const granularity = query.get('granularity') || 'day'
    if (!['day', 'hour'].includes(granularity)) throw new PreviewError(400, '无效的时间粒度')
    const trend: TrendDataPoint[] = buckets(rows, row => dateLabel(row.created_at, timezone, granularity === 'hour'))
      .map(([date, items]) => ({ date, ...chartSummary(items) })).sort((a, b) => a.date.localeCompare(b.date))
    const models: ModelStat[] = buckets(rows, row => row.model).map(([model, items]) => ({
      model,
      ...chartSummary(items),
      account_cost: items.reduce((sum, row) => sum + (row.account_stats_cost ?? row.total_cost), 0),
    })).sort((a, b) => b.total_tokens - a.total_tokens)
    const groups: GroupStat[] = buckets(rows, row => String(row.group_id)).map(([id, items]) => ({
      group_id: Number(id),
      group_name: data.adminGroups.find(group => group.id === Number(id))?.name ?? '本地演示分组',
      ...chartSummary(items),
      account_cost: items.reduce((sum, row) => sum + (row.account_stats_cost ?? row.total_cost), 0),
    }))
    return {
      generated_at: currentDashboardTimestamp(),
      start_date: query.get('start_date') || dateLabel(data.adminUsage[0].created_at, timezone),
      end_date: query.get('end_date') || dateLabel(data.now, timezone),
      granularity,
      trend,
      models,
      groups,
    }
  }
  function adminDashboardStats(rows = data.adminUsage): DashboardStats {
    const all = summarize(rows)
    const todayLabel = dateLabel(data.now, 'UTC')
    const todayRows = rows.filter(row => dateLabel(row.created_at, 'UTC') === todayLabel)
    const today = summarize(todayRows)
    const recent = summarize(rows.filter(row => Date.parse(row.created_at) > now.getTime() - 5 * 60_000))
    return {
      total_users: data.adminUsers.length,
      today_new_users: data.adminUsers.filter(user => dateLabel(user.created_at, 'UTC') === todayLabel).length,
      active_users: new Set(todayRows.map(row => row.user_id)).size,
      hourly_active_users: new Set(todayRows.filter(row => Date.parse(row.created_at) > now.getTime() - 60 * 60_000).map(row => row.user_id)).size,
      users_with_balance: data.adminUsers.filter(user => (user.balance ?? 0) > 0).length,
      users_with_balance_total: data.adminUsers.reduce((sum, user) => sum + Math.max(user.balance ?? 0, 0), 0),
      stats_updated_at: currentDashboardTimestamp(),
      stats_stale: false,
      total_api_keys: data.adminKeys.length,
      active_api_keys: data.adminKeys.filter(key => key.status === 'active').length,
      total_accounts: data.adminAccounts.length,
      normal_accounts: data.adminAccounts.filter(account => account.status === 'active').length,
      error_accounts: data.adminAccounts.filter(account => account.status === 'error').length,
      ratelimit_accounts: data.adminAccounts.filter(account => account.rate_limit_reset_at && Date.parse(account.rate_limit_reset_at) > now.getTime()).length,
      overload_accounts: data.adminAccounts.filter(account => account.overload_until && Date.parse(account.overload_until) > now.getTime()).length,
      total_requests: all.total_requests,
      total_input_tokens: all.total_input_tokens,
      total_output_tokens: all.total_output_tokens,
      total_cache_creation_tokens: all.total_cache_creation_tokens,
      total_cache_read_tokens: all.total_cache_read_tokens,
      total_tokens: all.total_tokens,
      total_cost: all.total_cost,
      total_actual_cost: all.total_actual_cost,
      total_account_cost: rows.reduce((sum, row) => sum + (row.account_stats_cost ?? row.total_cost), 0),
      today_requests: today.total_requests,
      today_input_tokens: today.total_input_tokens,
      today_output_tokens: today.total_output_tokens,
      today_cache_creation_tokens: today.total_cache_creation_tokens,
      today_cache_read_tokens: today.total_cache_read_tokens,
      today_tokens: today.total_tokens,
      today_cost: today.total_cost,
      today_actual_cost: today.total_actual_cost,
      today_account_cost: todayRows.reduce((sum, row) => sum + (row.account_stats_cost ?? row.total_cost), 0),
      average_duration_ms: all.average_duration_ms,
      uptime: 18 * 86_400 + 13_260,
      rpm: recent.total_requests / 5,
      tpm: recent.total_tokens / 5,
    }
  }
  function adminUserTrend(query: URLSearchParams): UserUsageTrendPoint[] {
    const timezone = timezoneOf(query)
    const granularity = query.get('granularity') || 'day'
    const limit = integer(query.get('limit'), 12, 100)
    const selectedUsers = [...buckets(filteredAdminUsage(query), row => String(row.user_id))]
      .sort((a, b) => summarize(b[1]).total_tokens - summarize(a[1]).total_tokens).slice(0, limit)
    return selectedUsers.flatMap(([id, userRows]) => {
      const user = data.adminUsers.find(item => item.id === Number(id))
      return buckets(userRows, row => dateLabel(row.created_at, timezone, granularity === 'hour')).map(([date, items]) => {
        const summary = summarize(items)
        return { date, user_id: Number(id), email: user?.email ?? '', username: user?.username ?? '',
          requests: summary.total_requests, tokens: summary.total_tokens, cost: summary.total_cost, actual_cost: summary.total_actual_cost }
      })
    }).sort((a, b) => a.date.localeCompare(b.date) || a.user_id - b.user_id)
  }
  function adminRanking(query: URLSearchParams): UserSpendingRankingResponse {
    const limit = integer(query.get('limit'), 10, 100)
    const ranking = buckets(filteredAdminUsage(query), row => String(row.user_id)).map(([id, rows]) => {
      const user = data.adminUsers.find(item => item.id === Number(id))
      const summary = summarize(rows)
      return { user_id: Number(id), email: user?.email ?? '', username: user?.username ?? '',
        actual_cost: summary.total_actual_cost, requests: summary.total_requests, tokens: summary.total_tokens }
    }).sort((a, b) => b.actual_cost - a.actual_cost).slice(0, limit)
    return {
      ranking,
      total_actual_cost: ranking.reduce((sum, item) => sum + item.actual_cost, 0),
      total_requests: ranking.reduce((sum, item) => sum + item.requests, 0),
      total_tokens: ranking.reduce((sum, item) => sum + item.tokens, 0),
      start_date: query.get('start_date') || dateLabel(data.adminUsage[0].created_at, 'UTC'),
      end_date: query.get('end_date') || dateLabel(data.now, 'UTC'),
    }
  }
  function editKey(key: ApiKey, body: Record<string, unknown>) {
    const next = { ...key }
    if ('custom_key' in body) throw new PreviewError(422, '演示不支持自定义密钥，只生成无效的演示密钥')
    if ('name' in body) {
      if (typeof body.name !== 'string' || !body.name.trim() || body.name.length > 100) throw new PreviewError(422, '名称须为 1 至 100 个字符')
      next.name = body.name.trim()
    }
    if ('status' in body) {
      if (body.status !== 'active' && body.status !== 'inactive') throw new PreviewError(422, '无效的密钥状态')
      next.status = body.status
    }
    if ('group_id' in body || 'group_ids' in body) {
      const ids = body.group_ids ?? (body.group_id === null ? [] : [body.group_id])
      if (!Array.isArray(ids) || ids.some(id => !data.groups.some(group => group.id === id))) throw new PreviewError(422, '无效的演示分组')
      next.group_ids = [...new Set(ids)]
      next.group_id = next.group_ids[0] ?? null
      next.group = data.groups.find(group => group.id === next.group_id)
    }
    for (const field of ['quota', 'rate_limit_5h', 'rate_limit_1d', 'rate_limit_7d'] as const) {
      if (!(field in body)) continue
      const value = body[field]
      if (typeof value !== 'number' || !Number.isFinite(value) || value < 0) throw new PreviewError(422, '额度须为非负数字')
      next[field] = value
    }
    for (const field of ['ip_whitelist', 'ip_blacklist'] as const) {
      if (!(field in body)) continue
      const value = body[field]
      if (!Array.isArray(value) || value.length > 100 || value.some(item => typeof item !== 'string' || item.length > 100)) throw new PreviewError(422, '无效的 IP 列表')
      next[field] = [...value]
    }
    if ('expires_in_days' in body) {
      const days = body.expires_in_days
      if (typeof days !== 'number' || !Number.isInteger(days) || days < 1 || days > 3650) throw new PreviewError(422, '有效期须为 1 至 3650 天')
      next.expires_at = new Date(now.getTime() + days * 86_400_000).toISOString()
    }
    if ('expires_at' in body) {
      const expiration = body.expires_at === '' ? null : body.expires_at
      if (expiration !== null && (typeof expiration !== 'string' || !Number.isFinite(Date.parse(expiration)))) throw new PreviewError(422, '无效的过期时间')
      next.expires_at = expiration as string | null
    }
    if (body.reset_quota === true) next.quota_used = 0
    if (body.reset_rate_limit_usage === true) next.usage_5h = next.usage_1d = next.usage_7d = 0
    next.updated_at = new Date().toISOString()
    return next
  }
  function selectedMonitorRows(query: URLSearchParams): MonitorMatrixRow[] {
    const platforms = query.getAll('platform')
    const groupIds = query.getAll('group_id').map(Number)
    const models = query.getAll('model')
    const groupBy = (query.get('group_by') || 'platform_group') as MonitorMatrixGroupBy
    if (!['platform', 'platform_group', 'platform_model', 'platform_group_model'].includes(groupBy)) {
      throw new PreviewError(400, '无效的监控分组方式')
    }
    return data.monitorMatrixRows.flatMap((row, index) => {
      const model = data.monitorModels[index]?.model
      if (platforms.length && !platforms.includes(row.platform)) return []
      if (groupIds.length && (!row.group_id || !groupIds.includes(row.group_id))) return []
      if (models.length && (!model || !models.includes(model))) return []
      return [{
        ...row,
        group_id: groupBy.includes('group') ? row.group_id : undefined,
        group_name: groupBy.includes('group') ? row.group_name : undefined,
        model: groupBy.includes('model') ? model : undefined,
        // Keep both card shapes on screen: the first group shows the layout
        // without degradation detection enabled.
        quality_enabled: groupBy.includes('group') ? Boolean(row.group_id) && index > 0 : false,
      }]
    })
  }
  function publicOrder(order: PaymentOrder) {
    return {
      out_trade_no: order.out_trade_no,
      status: order.status,
      paid: ['PAID', 'RECHARGING', 'COMPLETED'].includes(order.status),
      created_at: order.created_at,
      expires_at: order.expires_at,
    }
  }
  function findOrder(id: number) {
    const order = data.paymentOrders.find(item => item.id === id)
    if (!order) throw new PreviewError(404, '本地演示订单不存在')
    return order
  }
  function findUserOrder(id: number) {
    const order = findOrder(id)
    if (order.user_id !== data.user.id) throw new PreviewError(404, '本地演示订单不存在')
    return order
  }
  function orderByTradeNo(value: unknown) {
    if (typeof value !== 'string' || !value) throw new PreviewError(422, '缺少演示订单号')
    const order = data.paymentOrders.find(item => item.out_trade_no === value)
    if (!order) throw new PreviewError(404, '本地演示订单不存在')
    return order
  }
  // Schedulable timers are demoed from memory: a plan, its pending switch and a history long
  // enough to exercise the "show all" control on the timer dialog's second page.
  const demoTimerStates = new Map<number, { tasks: Array<Record<string, unknown>>; recurring: Record<string, unknown> | null }>()
  const timerIso = (minutes: number) => new Date(now.getTime() + minutes * 60000).toISOString()
  function timerLocal(value: string, zone: string) {
    const parts = new Intl.DateTimeFormat('en-GB', { timeZone: zone, year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }).formatToParts(new Date(value))
    const find = (type: string) => parts.find(part => part.type === type)?.value ?? ''
    return { date: `${find('year')}-${find('month')}-${find('day')}`, time: `${find('hour')}:${find('minute')}` }
  }
  function demoTimers(id: number) {
    let state = demoTimerStates.get(id)
    if (!state) {
      state = { tasks: [], recurring: null }
      // Every third account gets a recurring window, the next one a pending one-shot switch,
      // and the rest stay unscheduled so both cell states are visible in one screenshot.
      if (id % 3 === 1) {
        state.recurring = { account_id: id, version: 1, timezone: 'Asia/Shanghai', weekdays_only: true, periods: [{ start: '09:00', end: '18:00' }], requested_by: 1, enabled: true, updated_at: timerIso(-1440), last_applied_state: null, last_applied_at: null }
      } else if (id % 3 === 2) {
        state.tasks.push({ account_id: id, action: 'close', version: 2, execute_at: timerIso(125), timezone: 'Asia/Shanghai', requested_by: 1, status: 'pending', attempts: 0, actual_at: null, reason: '' })
      }
      demoTimerStates.set(id, state)
    }
    return state
  }
  function demoTimerHistory() {
    const results = ['executed', 'executed', 'skipped', 'scheduled', 'executed', 'failed']
    const reasons = ['', '', 'manual_pause', '', '', 'execution_error']
    return Array.from({ length: 24 }, (_, index) => {
      const slot = timerIso(-180 * (index + 1))
      const result = results[index % results.length]!
      return {
        action: index % 2 ? 'recurring_close' : 'recurring_open',
        version: 1, actor_id: 1, execute_at: slot, timezone: 'Asia/Shanghai',
        // A plan change is logged when it was made; a run is logged when it ran.
        actual_at: result === 'scheduled' ? timerIso(-180 * (index + 1) + 30) : slot,
        result, reason: reasons[index % reasons.length]!,
      }
    })
  }
  // Stateful backup, usage cleanup, and ticket preview stores so every upgraded workflow works interactively.
  let demoBackupGitHubConfig = {
    repository: 'demo-ops/demo-preview-backups',
    token_configured: true,
    tag_prefix: 'sub2api-backup',
    api_base_url: 'https://api.github.com',
  }
  let demoBackupSchedule = {
    enabled: true,
    cron_expr: '2 * * * *',
    retain_days: 7,
    retain_count: 35,
    disable_cleanup: false,
    storage_provider: 's3' as 's3' | 'github',
    critical_only: true,
    age_recipients: [`age1${'q'.repeat(58)}`] as string[],
    max_rate_mbps: 15,
    server_critical_forced: false,
    age_encryption_enabled: true,
    server_age_encryption_forced: false,
    server_age_recipient_count: 0,
    s3_configured: true,
    github_configured: true,
  }
  const demoBackups: Array<Record<string, unknown>> = [
    {
      id: 'bk-demo-gh',
      status: 'completed',
      backup_type: 'postgres',
      scope: 'critical',
      encrypted: true,
      storage_provider: 'github',
      storage_location: 'demo-ops/demo-preview-backups@sub2api-backup-2026-12',
      preserve_remote: true,
      file_name: `sub2api_${now.toISOString().slice(0, 10).replaceAll('-', '')}_040200.critical.sql.gz.age`,
      s3_key: `asset:9001/sub2api-backup-2026-12/sub2api_${now.toISOString().slice(0, 10).replaceAll('-', '')}_040200_bk-demo-gh.critical.sql.gz.age`,
      size_bytes: 78_019_550,
      triggered_by: 'scheduled',
      started_at: new Date(now.getTime() - 2 * 3600_000).toISOString(),
      finished_at: new Date(now.getTime() - 2 * 3600_000 + 31_000).toISOString(),
      expires_at: '',
    },
    {
      id: 'bk-demo-crit',
      status: 'completed',
      backup_type: 'postgres',
      scope: 'critical',
      encrypted: true,
      storage_provider: 's3',
      file_name: `sub2api_${now.toISOString().slice(0, 10).replaceAll('-', '')}_030200.critical.sql.gz.age`,
      s3_key: `backups/2026/12/01/sub2api_${now.toISOString().slice(0, 10).replaceAll('-', '')}_030200.critical.sql.gz.age`,
      size_bytes: 78_019_550,
      triggered_by: 'scheduled',
      started_at: new Date(now.getTime() - 6 * 3600_000).toISOString(),
      finished_at: new Date(now.getTime() - 6 * 3600_000 + 24_000).toISOString(),
      expires_at: new Date(now.getTime() + 7 * 86_400_000).toISOString(),
    },
    {
      id: 'bk-demo-full',
      status: 'completed',
      backup_type: 'postgres',
      scope: '',
      encrypted: false,
      storage_provider: 's3',
      file_name: `sub2api_${now.toISOString().slice(0, 10).replaceAll('-', '')}_010000.sql.gz`,
      s3_key: `backups/2026/12/01/sub2api_${now.toISOString().slice(0, 10).replaceAll('-', '')}_010000.sql.gz`,
      size_bytes: 642_180_096,
      triggered_by: 'manual',
      started_at: new Date(now.getTime() - 26 * 3600_000).toISOString(),
      finished_at: new Date(now.getTime() - 26 * 3600_000 + 185_000).toISOString(),
      expires_at: new Date(now.getTime() + 14 * 86_400_000).toISOString(),
    },
  ]
  let nextBackupSeq = 1
  const demoCleanupTasks: Array<Record<string, unknown>> = [
    {
      id: 401,
      status: 'succeeded',
      filters: {
        start_time: new Date(now.getTime() - 48 * 3600_000).toISOString(),
        end_time: new Date(now.getTime() - 24 * 3600_000).toISOString(),
        model: 'claude-sonnet-4-5',
        upstream_model_mismatch: true,
      },
      created_by: 1,
      deleted_rows: 128,
      started_at: new Date(now.getTime() - 2 * 3600_000).toISOString(),
      finished_at: new Date(now.getTime() - 2 * 3600_000 + 4_200).toISOString(),
      created_at: new Date(now.getTime() - 2 * 3600_000).toISOString(),
      updated_at: new Date(now.getTime() - 2 * 3600_000 + 4_200).toISOString(),
    },
  ]
  let nextCleanupTaskId = 402
  let nextUsageExportJobId = 903
  const demoUsageExportJobs: Array<Record<string, unknown>> = [
    {
      id: 902,
      scope: 'user',
      actor_user_id: data.user.id,
      format: 'xlsx',
      locale: 'zh',
      status: 'running',
      total_rows: 0,
      processed_rows: 3420,
      truncated: false,
      file_name: 'usage_2026-12-04_to_2026-12-11.xlsx',
      content_type: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
      file_size_bytes: 0,
      started_at: new Date(now.getTime() - 12_000).toISOString(),
      created_at: new Date(now.getTime() - 15_000).toISOString(),
      updated_at: new Date(now.getTime() - 2_000).toISOString(),
    },
    {
      id: 901,
      scope: 'user',
      actor_user_id: data.user.id,
      format: 'csv',
      locale: 'zh',
      status: 'completed',
      total_rows: 12800,
      processed_rows: 12800,
      truncated: false,
      file_name: 'usage_2026-12-01_to_2026-12-10.csv',
      content_type: 'text/csv; charset=utf-8',
      file_size_bytes: 2_384_120,
      started_at: new Date(now.getTime() - 3600_000).toISOString(),
      finished_at: new Date(now.getTime() - 3592_000).toISOString(),
      expires_at: new Date(now.getTime() + 23 * 3600_000).toISOString(),
      created_at: new Date(now.getTime() - 3600_000).toISOString(),
      updated_at: new Date(now.getTime() - 3592_000).toISOString(),
    },
    {
      id: 900,
      scope: 'admin',
      actor_user_id: 1,
      format: 'xlsx',
      locale: 'zh',
      status: 'completed',
      total_rows: 48620,
      processed_rows: 48620,
      truncated: false,
      file_name: 'usage_2026-12-04_to_2026-12-11.xlsx',
      content_type: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
      file_size_bytes: 5_421_900,
      started_at: new Date(now.getTime() - 1800_000).toISOString(),
      finished_at: new Date(now.getTime() - 1785_000).toISOString(),
      expires_at: new Date(now.getTime() + 23.5 * 3600_000).toISOString(),
      created_at: new Date(now.getTime() - 1800_000).toISOString(),
      updated_at: new Date(now.getTime() - 1785_000).toISOString(),
    },
  ]
  const demoTicketAttachmentMeta = new Map<number, Record<string, unknown>>([
    [501, {
      id: 501,
      ticket_id: 1001,
      message_id: 2002,
      file_name: 'billing-receipt-preview.png',
      content_type: 'image/png',
      size_bytes: 4820,
      width: 640,
      height: 360,
      created_at: new Date(now.getTime() - 18 * 60_000).toISOString(),
    }],
  ])
  let nextTicketId = 1003
  let nextTicketMsgId = 2004
  const demoTickets: Array<{
    ticket: Record<string, unknown>
    messages: Array<Record<string, unknown>>
  }> = [
    {
      ticket: {
        id: 1001,
        user_id: data.user.id,
        subject: '链上充值入账核对与截图凭证',
        contact: 'console-preview@example.test',
        category: 'billing',
        priority: 'high',
        status: 'waiting_user',
        assignee_id: 1,
        assignee_name: '本地预览管理员',
        user_name: data.user.username,
        user_email: data.user.email,
        created_at: new Date(now.getTime() - 45 * 60_000).toISOString(),
        updated_at: new Date(now.getTime() - 18 * 60_000).toISOString(),
        last_message_at: new Date(now.getTime() - 18 * 60_000).toISOString(),
        last_message_preview: '已核查日志并定位到 **503 限流** 原因，建议切换分组立即恢复。',
        last_message_id: 2002,
        unread_count: 1,
      },
      messages: [
        {
          id: 2001,
          ticket_id: 1001,
          author_id: data.user.id,
          author_role: 'user',
          author_name: data.user.username,
          content: '你好，刚才用手机客户端调 Claude 模型连续报 503，并且有一笔 50 USDT 充值麻烦帮忙一起核对一下。',
          kind: 'reply',
          attachments: [],
          created_at: new Date(now.getTime() - 45 * 60_000).toISOString(),
        },
        {
          id: 2002,
          ticket_id: 1001,
          author_id: 1,
          author_role: 'admin',
          author_name: '本地预览管理员',
          content: [
            '您好，已核查您提供的截图与近两天日志，客户端配置没有问题，具体排查结果如下：',
            '',
            '1. **连续 503 (`No available accounts`) 原因**：当前密钥绑定在**「Claude 混合号池」**分组，该分组上游触及 5 小时限流冷却（`429`），暂时无可用通道。',
            '2. **充值核对**：该笔 `50 USDT` 链上记录已确认入账，**无需重复提交**。',
            '',
            '**立即可用解决方法**（改完即生效，无需重配客户端）：',
            '- 在控制台「API 密钥」页编辑当前密钥，将分组切换为高可用分组：',
            '  - **Claude「特价」**（0.8x）— 当前号池充裕稳定',
            '  - **Claude「特价蒸馏」**（0.8x）— 0 报错、低延迟',
            '',
            '> 注：上述 429/503 失败请求均为 **0 扣费**，如切换后仍有异常请随时回复。',
          ].join('\n'),
          kind: 'reply',
          attachments: [demoTicketAttachmentMeta.get(501)!],
          created_at: new Date(now.getTime() - 18 * 60_000).toISOString(),
        },
      ],
    },
    {
      ticket: {
        id: 1002,
        user_id: data.user.id,
        subject: 'Claude Code 接入模型列表确认',
        contact: 'console-preview@example.test',
        category: 'api',
        priority: 'normal',
        status: 'closed',
        assignee_id: 1,
        assignee_name: '本地预览管理员',
        user_name: data.user.username,
        user_email: data.user.email,
        created_at: new Date(now.getTime() - 3 * 86_400_000).toISOString(),
        updated_at: new Date(now.getTime() - 2 * 86_400_000).toISOString(),
        last_message_at: new Date(now.getTime() - 2 * 86_400_000).toISOString(),
        last_message_preview: '问题已解决，感谢支持。',
        last_message_id: 2003,
        unread_count: 0,
      },
      messages: [
        {
          id: 2003,
          ticket_id: 1002,
          author_id: data.user.id,
          author_role: 'user',
          author_name: data.user.username,
          content: '问题已解决，感谢支持。',
          kind: 'reply',
          attachments: [],
          created_at: new Date(now.getTime() - 2 * 86_400_000).toISOString(),
        },
      ],
    },
  ]
  const TICKET_MIN_CREATE_BALANCE = 20
  function ticketStatsSnapshot(admin = false) {
    const counts: Record<string, number> = {
      total: demoTickets.length,
      unread: 0,
      open: 0,
      in_progress: 0,
      waiting_user: 0,
      resolved: 0,
      closed: 0,
    }
    for (const entry of demoTickets) {
      const st = String(entry.ticket.status)
      if (st in counts) counts[st] += 1
      if (Number(entry.ticket.unread_count || 0) > 0) counts.unread += 1
    }
    if (admin) {
      return { ...counts, can_create: true }
    }
    const currentBalance = Number(data.user.balance || 0)
    const balanceInsufficient = data.user.role !== 'admin' && currentBalance < TICKET_MIN_CREATE_BALANCE
    return {
      ...counts,
      can_create: !balanceInsufficient,
      min_create_balance: TICKET_MIN_CREATE_BALANCE,
      current_balance: currentBalance,
      balance_insufficient: balanceInsufficient,
    }
  }
  function resolveCleanupWindow(payload: Record<string, unknown>) {
    const startRaw = typeof payload.start_date === 'string' && payload.start_date.trim()
      ? payload.start_date.trim()
      : new Date(now.getTime() - 7 * 86_400_000).toISOString()
    const endRaw = typeof payload.end_date === 'string' && payload.end_date.trim()
      ? payload.end_date.trim()
      : now.toISOString()
    const toIso = (val: string, endOfDay: boolean) => {
      if (/^\d{4}-\d{2}-\d{2}$/.test(val)) return `${val}T${endOfDay ? '23:59:59' : '00:00:00'}Z`
      const parsed = Date.parse(val.includes('T') ? val : val.replace(' ', 'T'))
      return Number.isNaN(parsed) ? now.toISOString() : new Date(parsed).toISOString()
    }
    return { start_time: toIso(startRaw, false), end_time: toIso(endRaw, true) }
  }
  function matchCleanupUsage(payload: Record<string, unknown>) {
    const { start_time, end_time } = resolveCleanupWindow(payload)
    const startMs = Date.parse(start_time)
    const endMs = Date.parse(end_time)
    const rows = data.adminUsage.filter((row) => {
      const ts = Date.parse(row.created_at)
      if (!Number.isNaN(startMs) && ts < startMs) return false
      if (!Number.isNaN(endMs) && ts > endMs) return false
      if (payload.user_id && row.user_id !== Number(payload.user_id)) return false
      if (payload.api_key_id && row.api_key_id !== Number(payload.api_key_id)) return false
      if (payload.account_id && row.account_id !== Number(payload.account_id)) return false
      if (payload.group_id && row.group_id !== Number(payload.group_id)) return false
      if (typeof payload.model === 'string' && payload.model.trim() && row.model !== payload.model.trim()) return false
      if (typeof payload.request_id === 'string' && payload.request_id.trim()) {
        const needle = payload.request_id.trim().replace(/^[=^]/, '').toLowerCase()
        if (!String(row.request_id || '').toLowerCase().includes(needle)) return false
      }
      if (typeof payload.stream === 'boolean' && row.stream !== payload.stream) return false
      if (typeof payload.billing_type === 'number' && row.billing_type !== payload.billing_type) return false
      if (typeof payload.billing_mode === 'string' && payload.billing_mode.trim() && row.billing_mode !== payload.billing_mode.trim()) return false
      return true
    })
    return { rows, start_time, end_time }
  }
  return {
    user: data.user,
    registerTicketAttachment(meta: Record<string, unknown>) {
      demoTicketAttachmentMeta.set(Number(meta.id), meta)
    },
    unregisterTicketAttachment(id: number) {
      demoTicketAttachmentMeta.delete(id)
    },
    exportSubsiteUsageCsv(query: URLSearchParams) {
      return subsiteMock.exportUsageCsv(query)
    },
    downloadUsageExport(id: number, admin = false) {
      const scope = admin ? 'admin' : 'user'
      const found = demoUsageExportJobs.find(item => Number(item.id) === id && item.scope === scope)
      if (!found) {
        throw new PreviewError(404, '演示导出任务不存在', 'USAGE_EXPORT_NOT_FOUND')
      }
      if (found.status !== 'completed') {
        throw new PreviewError(409, '导出文件尚未生成', 'USAGE_EXPORT_NOT_READY')
      }
      const filename = String(found.file_name || `usage_export_${id}.csv`).replace(/[^A-Za-z0-9._-]/g, '_')
      const contentType = String(found.content_type || 'text/csv; charset=utf-8')
      const isXlsx = filename.toLowerCase().endsWith('.xlsx') || contentType.includes('spreadsheetml')
      if (isXlsx) {
        // Minimal valid OOXML XLSX workbook (1 sheet "Usage", 1 header row + 1 demo row).
        const demoXlsxBase64 =
          'UEsDBBQAAAAIAPiTi12Go3gT/QAAAB8CAAATAAAAW0NvbnRlbnRfVHlwZXNdLnhtbKWRyU7DMBCGX8XytYqdckAIJe2B5QgcygMM9iSx4k0et6Rvj5MWDqjAgdPI/pdvZDfbyVl2wEQm+JavRc0ZehW08X3LX3eP1Q1nlMFrsMFjy49IfLtpdseIxErWU8uHnOOtlKQGdEAiRPRF6UJykMsx9TKCGqFHeVXX11IFn9HnKs8dfNPcYwd7m9nDVK5PeyS0xNndyTizWg4xWqMgF10evP5Gqc4EUZKLhwYTaVUMXF4kzMrPgHPuuTxMMhrZC6T8BK645GTle0jjWwij+L3kwpah64xCHdTelYigmBA0DYjZWbFM4cD41d/8xUxyGet/L/LV+EmWywdvPgBQSwMEFAAAAAgA+JOLXZja64uuAAAAJwEAAAsAAABfcmVscy8ucmVsc43PwQ6CMAwG4FdZepeBB2MMg4sx4WrwAeZWBgHWZZsKb++OYjx4bPr3+9OyXuaJPdGHgayAIsuBoVWkB2sE3NrL7ggsRGm1nMiigBUD1FV5xUnGdBL6wQWWDBsE9DG6E+dB9TjLkJFDmzYd+VnGNHrDnVSjNMj3eX7g/tOArckaLcA3ugDWrg7/sanrBoVnUo8ZbfxR8ZVIsvQGo4Bl4i/y451ozBIKvCr55sHqDVBLAwQUAAAACAD4k4tdRxHnG7oAAAAaAQAADwAAAHhsL3dvcmtib29rLnhtbI2PSW7DMAxFryJw38jJIigM29kUBbJPDsBatC3EIg1SmW5fNcO+K074j/83u1ua3YXUonAL61UFjriXEHls4Xj4/vgEZxk54CxMLdzJYNc1V9HTj8jJFTlbC1POS+299RMltJUsxOUyiCbMZdTR26KEwSainGa/qaqtTxgZnoRa/8OQYYg9fUl/TsT5CVGaMRfzNsXFoGseH+xVHWMqpo+GI5Ucf6t9KDHBaR1Lo/uwBt81/q3y72DdL1BLAwQUAAAACAD4k4tdWv2Ca7EAAAAoAQAAGgAAAHhsL19yZWxzL3dvcmtib29rLnhtbC5yZWxzjc/JCsJADAbgVxlyt2k9iEinXkToVeoDDNN0oZ2Fybj07R08iAUPnkLyky+kPD7NLO4UeHRWQpHlIMhq1462l3Btzps9CI7Ktmp2liQsxHCsygvNKqYVHkbPIhmWJQwx+gMi64GM4sx5sinpXDAqpjb06JWeVE+4zfMdhm8D1qaoWwmhbgsQzeLpH9t13ajp5PTNkI0/TuDDhYkHophQFXqKEj4jxncpsqQCViWuPqxeUEsDBBQAAAAIAPiTi13qVVrqIwEAAJUCAAAYAAAAeGwvd29ya3NoZWV0cy9zaGVldDEueG1sfZJNT8MwDIb/SpR7mzTABFOaiX0gcUAcKBduUWu2aGlSJd4G/55sQ9WYWqQc4td+LOd15OyrtWQPIRrvSlrknBJwtW+MW5f0vXrK7imJqF2jrXdQ0m+IdKbkwYdt3AAgSbyLJd0gdlPGYr2BVsfcd+BS5tOHVmMKw5rFLoBuTlBrmeB8wlptHFXypC01aiWDP5CQ5khqfbw8FpRgSY2zxsEbhqSbqCSqyrQgGSrJjjGrf+vnY/UvvgE7ACzGgGfX7ZBUfgsuDnDLMe51h/+CqzFwbqyFhix8xL8YS6b0zojeGTHSR3AxyQqRFUXFH6acp/Mx5NQYv+4wm+Qii37Qr+MAe1Wk/Um2vzTknLi9u9JXZ53nvBA3fer8JnaxedZ/KfUDUEsBAhQAFAAAAAgA+JOLXYajeBP9AAAAHwIAABMAAAAAAAAAAAAAAIABAAAAAFtDb250ZW50X1R5cGVzXS54bWxQSwECFAAUAAAACAD4k4tdmNrri64AAAAnAQAACwAAAAAAAAAAAAAAgAEuAQAAX3JlbHMvLnJlbHNQSwECFAAUAAAACAD4k4tdRxHnG7oAAAAaAQAADwAAAAAAAAAAAAAAgAEFAgAAeGwvd29ya2Jvb2sueG1sUEsBAhQAFAAAAAgA+JOLXVr9gmuxAAAAKAEAABoAAAAAAAAAAAAAAIAB7AIAAHhsL19yZWxzL3dvcmtib29rLnhtbC5yZWxzUEsBAhQAFAAAAAgA+JOLXepVWuojAQAAlQIAABgAAAAAAAAAAAAAAIAB1QMAAHhsL3dvcmtzaGVldHMvc2hlZXQxLnhtbFBLBQYAAAAABQAFAEUBAAAuBQAAAAA='
        return { filename, contentType, data: Buffer.from(demoXlsxBase64, 'base64') }
      }
      const body = '\uFEFFTime,Model,Input Tokens,Output Tokens,Billed Cost\n2026-12-11T09:00:00Z,gpt-6.2-sol,1200,450,0.01230000\n'
      return { filename, contentType, data: Buffer.from(body, 'utf8') }
    },
    uploadSubsitePayoutAlipayQR(input: {
      mime: string
      sha256: string
      width: number
      height: number
      alipay_account_name?: string
      verify_method: string
      verify_code?: string
      blobKey: string
    }) {
      return subsiteMock.uploadPayoutAlipayQR(input)
    },
    getSubsitePayoutAlipayQRKey() {
      return subsiteMock.getOwnerPayoutAlipayQRKey()
    },
    getSubsiteWithdrawalAlipayQRKey(id: number, isAdmin: boolean) {
      return subsiteMock.getWithdrawalAlipayQRKey(id, isAdmin)
    },
    downloadInvoice(id: number, admin = false, _format = 'pdf') {
      const found = demoInvoices.find(
        item => Number(item.id) === id && (admin || Number(item.user_id) === data.user.id),
      )
      if (!found) {
        throw new PreviewError(404, '本地演示发票记录不存在')
      }
      if (found.status !== 'COMPLETED' || !found.downloadable || found.red_flush_status === 'COMPLETED') {
        throw new PreviewError(409, '当前发票尚未生成可下载文件', 'INVOICE_NOT_DOWNLOADABLE')
      }
      const safeNo = String(found.invoice_no || id).replace(/[()\\]/g, '')
      const stream = `BT\n/F1 14 Tf\n50 750 Td\n(Demo Invoice #${id} - ${safeNo}) Tj\nET\n`
      const objects = [
        '1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n',
        '2 0 obj\n<< /Type /Pages /Kids [3 0 R] /Count 1 >>\nendobj\n',
        '3 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>\nendobj\n',
        `4 0 obj\n<< /Length ${Buffer.byteLength(stream, 'utf8')} >>\nstream\n${stream}endstream\nendobj\n`,
        '5 0 obj\n<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>\nendobj\n',
      ]
      let pdf = '%PDF-1.4\n'
      const offsets: number[] = []
      for (const obj of objects) {
        offsets.push(Buffer.byteLength(pdf, 'utf8'))
        pdf += obj
      }
      const xrefStart = Buffer.byteLength(pdf, 'utf8')
      pdf += `xref\n0 ${objects.length + 1}\n0000000000 65535 f \n`
      for (const offset of offsets) {
        pdf += `${String(offset).padStart(10, '0')} 00000 n \n`
      }
      pdf += `trailer\n<< /Size ${objects.length + 1} /Root 1 0 R >>\nstartxref\n${xrefStart}\n%%EOF\n`
      return {
        contentType: 'application/pdf',
        filename: `invoice-${id}.pdf`,
        data: Buffer.from(pdf, 'utf8'),
      }
    },
    assertCanUploadTicketAttachment(admin = false) {
      if (admin || data.user.role === 'admin') return
      const currentBalance = Number(data.user.balance || 0)
      const userTicketCount = demoTickets.filter(
        (item) => Number(item.ticket.user_id) === Number(data.user.id),
      ).length
      if (userTicketCount === 0 && currentBalance < TICKET_MIN_CREATE_BALANCE) {
        throw new PreviewError(
          403,
          `账户余额满 ${TICKET_MIN_CREATE_BALANCE} 元才可发起工单，请先充值后再提交`,
          'TICKET_MIN_BALANCE_REQUIRED',
          {
            min_balance: String(TICKET_MIN_CREATE_BALANCE),
            current_balance: currentBalance.toFixed(2),
          },
        )
      }
    },
    handle(
      method: string,
      path: string,
      query: URLSearchParams,
      body: Record<string, unknown> = {},
      headers: {
        authorization?: string
        'x-goog-api-key'?: string
        'idempotency-key'?: string
        'Idempotency-Key'?: string
      } = {},
    ): unknown {
      if (path === '/api/v1/admin/request-captures/config' || path.startsWith('/api/v1/admin/request-captures/small') || path === '/api/v1/__preview/small-retention') {
        return copy(smallRetention(method, path, query, body))
      }
      if (path === '/api/v1/admin/accounts/schedulable-timers/batch-summary' && method === 'POST') {
        const rawIds = Array.isArray(body.account_ids) ? body.account_ids : []
        if (rawIds.length > 200) throw new PreviewError(400, '批量查询账号数量超限')
        const summaries: Record<string, unknown> = {}
        for (const rawId of rawIds) {
          const id = Number(rawId)
          if (!Number.isInteger(id) || id <= 0) continue
          const state = demoTimers(id)
          const pending = state.tasks.filter(task => task.status === 'pending')
          const recurring = state.recurring && state.recurring.enabled ? copy(state.recurring) : null
          summaries[String(id)] = {
            account_id: id,
            has_schedule: pending.length > 0 || !!recurring,
            pending: copy(pending),
            recurring,
          }
        }
        return {
          summaries,
          server_now: new Date(now.getTime()).toISOString(),
        }
      }
      const timerPath = path.match(/^\/api\/v1\/admin\/accounts\/(\d+)\/schedulable-timers(?:\/(open|close|recurring))?$/)
      if (timerPath) {
        const id = Number(timerPath[1])
        const cancelAction = timerPath[2]
        const state = demoTimers(id)
        if (method === 'GET' && !cancelAction) {
          return {
            tasks: copy(state.tasks), recurring: state.recurring ? copy(state.recurring) : null,
            history: copy(demoTimerHistory()), server_now: new Date(now.getTime()).toISOString(),
            poll_seconds: 30, open_grace_seconds: 900, max_delay_minutes: 527040,
          }
        }
        if (method === 'POST' && !cancelAction) {
          const action = String(body.action ?? '')
          if (!['open', 'close', 'recurring'].includes(action)) throw new PreviewError(422, '无效的定时动作')
          const zone = String(body.timezone ?? 'Asia/Shanghai')
          const executeAt = body.mode === 'recurring'
            ? timerIso(60)
            : body.mode === 'absolute'
              ? timerIso(240)
              : timerIso(Number(body.hours ?? 0) * 60 + Number(body.minutes ?? 0))
          if (action === 'recurring') {
            state.recurring = { account_id: id, version: Number(state.recurring?.version ?? 0) + 1, timezone: zone, weekdays_only: !!body.weekdays_only, periods: Array.isArray(body.periods) && body.periods.length ? body.periods : [{ start: '09:00', end: '18:00' }], requested_by: 1, enabled: true, updated_at: timerIso(0), last_applied_state: null, last_applied_at: null }
            return copy(state.recurring)
          }
          state.tasks = state.tasks.filter(task => task.action !== action)
          const task = { account_id: id, action, version: 1, execute_at: executeAt, timezone: zone, requested_by: 1, status: 'pending', attempts: 0, actual_at: null, reason: '' }
          state.tasks.push(task)
          return copy(task)
        }
        if (method === 'DELETE' && cancelAction) {
          if (cancelAction === 'recurring') {
            if (!state.recurring) throw new PreviewError(404, '没有定时段计划')
            state.recurring.enabled = false
            return { message: 'cancelled' }
          }
          state.tasks = state.tasks.filter(task => task.action !== cancelAction)
          return { message: 'cancelled' }
        }
      }
      const timerPreviewPath = path.match(/^\/api\/v1\/admin\/accounts\/(\d+)\/schedulable-timers\/preview$/)
      if (timerPreviewPath && method === 'POST') {
        const zone = String(body.timezone ?? 'Asia/Shanghai')
        const executeAt = body.mode === 'recurring' ? timerIso(60) : body.mode === 'absolute' ? timerIso(240) : timerIso(Number(body.hours ?? 0) * 60 + Number(body.minutes ?? 0))
        const local = timerLocal(executeAt, zone)
        return { execute_at: executeAt, action: body.action === 'recurring' ? undefined : body.action, timezone: zone, local_date: local.date, local_time: local.time, offset: '+08:00', server_now: new Date(now.getTime()).toISOString() }
      }
      const usageConfigPath = path.match(/^\/api\/v1\/admin\/accounts\/(\d+)\/custom-usage-config$/)
      if (usageConfigPath && method === 'GET') return readCustomUsageConfig(Number(usageConfigPath[1]))
      if (usageConfigPath && method === 'PUT') {
        const id = Number(usageConfigPath[1])
        const config = normalizePreviewUsage(id, body)
        customUsageConfigs.set(id, config)
        customUsageCache.delete(id)
        return copy(config)
      }
      const usageQueryPath = path.match(/^\/api\/v1\/admin\/accounts\/(\d+)\/custom-usage-query$/)
      if (usageQueryPath && method === 'POST') {
        if (body.force !== undefined && typeof body.force !== 'boolean') throw new PreviewError(422, '无效的 force 参数')
        const id = Number(usageQueryPath[1])
        const saved = readCustomUsageConfig(id)
        if (body.config !== undefined && (!body.config || typeof body.config !== 'object' || Array.isArray(body.config))) throw new PreviewError(422, '无效的查询草稿')
        const config = body.config === undefined ? saved : normalizePreviewUsage(id, body.config as Record<string, unknown>)
        const result = previewUsageResult(config, !!config.configured)
        // Draft tests never save configuration or replace the persisted cache.
        if (body.config === undefined) customUsageCache.set(id, result)
        return copy(result)
      }
      if (method === 'POST' && path === '/api/v1/admin/accounts/custom-usage-batch') {
        if (!Array.isArray(body.account_ids) || body.account_ids.length === 0 || body.account_ids.length > 50 || body.account_ids.some(id => !Number.isSafeInteger(id) || Number(id) <= 0)) throw new PreviewError(422, '用量缓存批量查询最多 50 个账号')
        return { items: Object.fromEntries([...new Set(body.account_ids as number[])].map(id => {
          const config = readCustomUsageConfig(id)
          // A cache miss is metadata only; this path never performs a query.
          return [String(id), copy(customUsageCache.get(id) ?? { enabled: config.enabled, configured: !!config.configured, interval_minutes: config.interval_minutes, unit: '' })]
        })) }
      }
      if (path === '/api/v1/admin/accounts/model-whitelist-auto-sync/settings') {
        if (method === 'GET') return copy(demoModelWhitelistAutoSyncSettings)
        if (method === 'PUT') {
          const enabled = typeof body.enabled === 'boolean' ? body.enabled : demoModelWhitelistAutoSyncSettings.enabled
          const rawHours = Number(body.default_interval_hours)
          if (!Number.isInteger(rawHours) || rawHours < 1 || rawHours > 720) {
            throw new PreviewError(400, 'default_interval_hours must be between 1 and 720')
          }
          demoModelWhitelistAutoSyncSettings = { enabled, default_interval_hours: rawHours }
          return copy(demoModelWhitelistAutoSyncSettings)
        }
      }
      const autoSyncStatusMatch = path.match(/^\/api\/v1\/admin\/accounts\/(\d+)\/model-whitelist-auto-sync$/)
      if (autoSyncStatusMatch && method === 'GET') {
        const id = Number(autoSyncStatusMatch[1])
        const account = data.adminAccounts.find(item => item.id === id)
        if (!account) throw new PreviewError(404, '本地演示账号不存在')
        const supported = account.type === 'apikey'
        const rawCfg = (account.extra as Record<string, unknown> | undefined)?.model_whitelist_auto_sync as Record<string, unknown> | undefined
        const hasConfig = Boolean(rawCfg && typeof rawCfg === 'object')
        const config = hasConfig
          ? {
              enabled: rawCfg?.enabled !== false,
              interval_hours: typeof rawCfg?.interval_hours === 'number' ? rawCfg.interval_hours : demoModelWhitelistAutoSyncSettings.default_interval_hours,
              mode: 'whitelist' as const,
            }
          : {
              enabled: supported,
              interval_hours: demoModelWhitelistAutoSyncSettings.default_interval_hours,
              mode: 'whitelist' as const,
            }
        const state = ((account.extra as Record<string, unknown> | undefined)?.model_whitelist_auto_sync_state as Record<string, unknown> | undefined) ?? null
        return {
          account_id: id,
          supported,
          reason: supported ? '' : 'not_apikey_account',
          config,
          has_config: hasConfig,
          state: state ? copy(state) : null,
          runner_available: true,
          global_settings: copy(demoModelWhitelistAutoSyncSettings),
        }
      }
      const autoSyncRunMatch = path.match(/^\/api\/v1\/admin\/accounts\/(\d+)\/model-whitelist-auto-sync\/run$/)
      if (autoSyncRunMatch && method === 'POST') {
        const id = Number(autoSyncRunMatch[1])
        const account = data.adminAccounts.find(item => item.id === id)
        if (!account) throw new PreviewError(404, '本地演示账号不存在')
        const models = ['gpt-5', 'gpt-5-mini', 'claude-sonnet-4-5']
        const nextRunAt = new Date(now.getTime() + demoModelWhitelistAutoSyncSettings.default_interval_hours * 3_600_000).toISOString()
        const state = {
          last_run_at: data.now,
          last_success_at: data.now,
          next_run_at: nextRunAt,
          last_applied_models: models.length,
        }
        account.extra = { ...(account.extra ?? {}), model_whitelist_auto_sync_state: state }
        return { account_id: id, applied: true, models, model_count: models.length, state }
      }
      if (method === 'POST' && path === '/api/v1/admin/accounts/model-whitelist-auto-sync/run') {
        const ids = Array.isArray(body.account_ids) ? body.account_ids.map(Number).filter(id => Number.isInteger(id) && id > 0) : []
        return { results: ids.map(id => ({ account_id: id, applied: true, models: ['gpt-5', 'claude-sonnet-4-5'], model_count: 2 })) }
      }
      if (method === 'GET' && path === '/api/v1/user/bonus-wallet') {
        const bonusSummary = subsiteMock.handle('GET', '/api/v1/user/subsite-bonus', query, body, headers)
        if (bonusSummary !== undefined) return bonusSummary
      }
      const subsiteResult = subsiteMock.handle(method, path, query, body, headers)
      if (subsiteResult !== undefined) return subsiteResult
      const teamsResult = teamsMock.handle(method, path, query, body)
      if (teamsResult !== undefined) return teamsResult
      if (method === 'GET') {
        const operations = operationsPreviewRead(path, query, now.toISOString())
        if (operations !== undefined) return operations
        if (path === '/setup/status') return { needs_setup: false, step: 'complete' }
        if (path === '/api/v1/settings/public') {
          return {
            ...settings,
            usage_user_ranking_enabled: true,
            affiliate_enabled: settings.affiliate_enabled && subsiteMock.getAffiliateEnabled(),
            subsite_self_apply_enabled: subsiteMock.getSelfApplyEnabled(),
          }
        }
        if (path === '/api/v1/announcements/summary') return { total: 0, unread: 0 }
        if (path === '/api/v1/announcements/popups') return []
        if (path === '/api/v1/tickets/stats' || path === '/api/v1/admin/tickets/stats') {
          return ticketStatsSnapshot(path.startsWith('/api/v1/admin/'))
        }
        if (path === '/api/v1/tickets' || path === '/api/v1/admin/tickets') {
          const status = query.get('status') || ''
          const search = (query.get('search') || '').trim().toLowerCase()
          const category = query.get('category') || ''
          const priority = query.get('priority') || ''
          const rows = demoTickets
            .map(entry => entry.ticket)
            .filter((t) => {
              if (status === 'unread' && Number(t.unread_count || 0) <= 0) return false
              if (status === 'active' && t.status === 'closed') return false
              if (status && status !== 'unread' && status !== 'active' && t.status !== status) return false
              if (category && t.category !== category) return false
              if (priority && t.priority !== priority) return false
              if (search && !`${t.subject} ${t.last_message_preview} ${t.id}`.toLowerCase().includes(search)) return false
              return true
            })
          return page(copy(rows), query)
        }
        const ticketDetailPath = path.match(/^\/api\/v1\/(?:admin\/)?tickets\/(\d+)$/)
        if (ticketDetailPath) {
          const entry = demoTickets.find(item => Number(item.ticket.id) === Number(ticketDetailPath[1]))
          if (!entry) throw new PreviewError(404, '本地演示工单不存在')
          return copy({
            ticket: entry.ticket,
            messages: entry.messages,
            has_more: false,
            requester: path.startsWith('/api/v1/admin/')
              ? {
                  id: data.user.id,
                  username: data.user.username,
                  email: data.user.email,
                  balance: data.user.balance,
                  status: 'active',
                  created_at: data.user.created_at,
                  usage_stats_available: true,
                  recharge_stats_available: true,
                  today_tokens: 1820000,
                  today_cost: 0.77,
                  recharged_14d: 23.0,
                }
              : undefined,
          })
        }
        if (['/api/v1/auth/me', '/api/v1/user/profile'].includes(path)) {
          return {
            ...data.user,
            run_mode: 'standard',
            is_subsite_user: Boolean(data.user.subsite_id && data.user.subsite_id > 0),
          }
        }
        if (path === '/api/v1/admin/compliance') return {
          required: false, version: 'local-preview', document_path_zh: '', document_path_en: '',
          document_url_zh: '', document_url_en: '', ack_phrase_zh: '', ack_phrase_en: '',
        }
        if (path === '/api/v1/admin/quality-check/groups') return {}
        if (path === '/api/v1/admin/channel-monitor-v2/config') return data.monitorConfig
        if (path === '/api/v1/admin/settings') return adminSettings()
        if (path === '/api/v1/admin/settings/admin-api-key') return { exists: false, masked_key: '' }
        if (path === '/api/v1/admin/settings/admin-api-keys') return { items: [] }
        if (path === '/api/v1/admin/affiliates/users') return page([], query)
        if (path === '/api/v1/admin/affiliates/invites') return page([], query)
        if (path === '/api/v1/admin/affiliates/rebates') return page([], query)
        if (path === '/api/v1/admin/affiliates/transfers') return page([], query)
        if (path === '/api/v1/admin/settings/overload-cooldown') return { enabled: false, cooldown_minutes: 10 }
        if (path === '/api/v1/admin/settings/rate-limit-429-cooldown') return { enabled: false, cooldown_minutes: 5 }
        if (path === '/api/v1/admin/settings/registration-email-blacklist') return { domains: [] }
        if (path === '/api/v1/admin/settings/panel-rate-limit') return { enabled: false, max_requests: 120, window_seconds: 60 }
        if (path === '/api/v1/admin/settings/admin-auth-probe') return { enabled: false, interval_minutes: 15 }
        if (path === '/api/v1/admin/settings/stream-timeout') return { enabled: true, first_token_timeout_seconds: 60, idle_timeout_seconds: 120 }
        if (path === '/api/v1/admin/settings/rectifier') return { enabled: false, rules: [] }
        if (path === '/api/v1/admin/settings/beta-policy') return { enabled: false, rules: [] }
        if (path === '/api/v1/admin/settings/email-templates') return { events: [], locales: ['zh', 'en'], placeholders: [] }
        if (path === '/api/v1/admin/accounts/ollama-cloud-usage/settings') return { enabled: false, interval_minutes: 30 }
        if (path === '/api/v1/admin/access-keys') return { items: [], permissions: [] }
        if (path === '/api/v1/admin/settings/gateway-ip-notice') return { enabled: false, ips: [], message: '', rpm: 0, auto_add_enabled: false, sharing_window_minutes: 60, sharing_threshold: 3, key_disable_enabled: false, auto_entries: [] }
        if (path === '/api/v1/admin/settings/key-rotation-risk-ack') return { enabled: false, hours: 24 }
        if (path === '/api/v1/admin/backups/s3-config') return { endpoint: 'https://demo.r2.cloudflarestorage.com', region: 'auto', bucket: 'demo-preview-backups', access_key_id: 'DEMOKEY', prefix: 'backups/', force_path_style: false }
        if (path === '/api/v1/admin/backups/github-config') return copy(demoBackupGitHubConfig)
        if (path === '/api/v1/admin/backups/image-storage') return { config: { enabled: false, reuse_backup_s3: false, bucket: '', prefix: '', public_base_url: '', presign_expiry_hours: 24, max_download_bytes: 10485760, endpoint: '', region: '', access_key_id: '', force_path_style: false }, secret_configured: false }
        if (path === '/api/v1/admin/backups/schedule') return copy(demoBackupSchedule)
        if (path === '/api/v1/admin/backups') return { items: copy(demoBackups) }
        const getBackupMatch = path.match(/^\/api\/v1\/admin\/backups\/([^/]+)$/)
        if (getBackupMatch) {
          const found = demoBackups.find(item => item.id === getBackupMatch[1])
          if (!found) throw new PreviewError(404, 'backup not found')
          return copy(found)
        }
        if (path === '/api/v1/admin/payment/config') return { enabled: true }
        if (path === '/api/v1/admin/payment/dashboard') {
          const days = integer(query.get('days'), 30, 365)
          const seriesDays = Math.min(days, 7)
          const daily_series = Array.from({ length: seriesDays }, (_, idx) => {
            const d = new Date(now.getTime() - (seriesDays - 1 - idx) * 86_400_000)
            return {
              date: d.toISOString().slice(0, 10),
              amount: { CNY: 240 + idx * 45, USD: 29 + (idx % 3) * 15 },
              count: 2 + (idx % 3),
            }
          })
          const dashboard: PaymentDashboardStats = {
            today_amount: { CNY: 320, USD: 29 },
            total_amount: { CNY: 2460, USD: 174 },
            today_count: 3,
            total_count: data.paymentOrders.length,
            avg_amount: { CNY: 410, USD: 87 },
            daily_series,
            payment_methods: [
              { type: 'epusdt', amount: { CNY: 1680 }, count: 5 },
              { type: 'alipay', amount: { CNY: 780 }, count: 2 },
              { type: 'stripe', amount: { USD: 174 }, count: 1 },
            ],
            top_users: {
              CNY: [
                { user_id: data.user.id, email: data.user.email, amount: 1680 },
                { user_id: 910002, email: 'demo-user-2@example.test', amount: 780 },
              ],
              USD: [
                { user_id: data.user.id, email: data.user.email, amount: 174 },
              ],
            },
          }
          return dashboard
        }
        if (path === '/api/v1/admin/payment/orders') {
          const status = (query.get('status') || '').trim().toUpperCase()
          const paymentType = (query.get('payment_type') || '').trim().toLowerCase()
          const orderType = (query.get('order_type') || '').trim().toLowerCase()
          const keyword = (query.get('keyword') || '').trim().toLowerCase()
          const filtered = data.paymentOrders.filter((order) => {
            if (status && order.status.toUpperCase() !== status) return false
            if (paymentType && order.payment_type.toLowerCase() !== paymentType) return false
            if (orderType && order.order_type.toLowerCase() !== orderType) return false
            if (keyword) {
              const hay = `${order.id} ${order.out_trade_no} ${order.user_id}`.toLowerCase()
              if (!hay.includes(keyword)) return false
            }
            return true
          })
          return page(filtered, query)
        }
        const adminPaymentOrderMatch = path.match(/^\/api\/v1\/admin\/payment\/orders\/(\d+)$/)
        if (adminPaymentOrderMatch) {
          const order = findOrder(Number(adminPaymentOrderMatch[1]))
          const auditLogs = order.refund_requested_at
            ? [
                {
                  id: 1,
                  action: 'REFUND_REQUESTED',
                  detail: JSON.stringify({
                    requestedAmount: order.refund_amount,
                    reason: order.refund_request_reason || '',
                  }),
                  operator: order.refund_requested_by || 'user',
                  created_at: order.refund_requested_at,
                },
              ]
            : []
          return { order, auditLogs }
        }
        if (path === '/api/v1/admin/payment/plans') return data.paymentPlans
        if (path === '/api/v1/admin/payment/providers') return []
        if (path === '/api/v1/admin/payment/invoices') {
          const st = (query.get('status') || '').toUpperCase()
          const q = (query.get('search') || '').trim().toLowerCase()
          const filtered = demoInvoices.filter(item => {
            if (st && st !== 'PROCESSING' && String(item.status) !== st) return false
            if (st === 'PROCESSING' && !['SUBMITTING', 'QUEUED', 'UNKNOWN', 'PENDING'].includes(String(item.status))) return false
            if (q && !`${item.invoice_no} ${item.buyer_name} ${item.user_email}`.toLowerCase().includes(q)) return false
            return true
          })
          return page(copy(filtered), query)
        }
        if (path === '/api/v1/admin/payment/invoices/upstream/status') {
          const configured = Boolean(demoInvoiceConfig.invoice_api_base_url.trim() && demoInvoiceConfig.invoice_api_key_configured)
          return {
            configured,
            connected: configured,
            balance: configured ? '1280.50' : '',
            currency: 'CNY',
            processing_days: configured ? '2-3 个工作日' : '',
            rates: demoInvoiceRates,
            webhook_url: demoInvoiceConfig.invoice_webhook_url,
            webhook_enabled: demoInvoiceConfig.invoice_webhook_secret_configured,
          }
        }
        const adminInvDetail = path.match(/^\/api\/v1\/admin\/payment\/invoices\/(\d+)$/)
        if (adminInvDetail) {
          const found = demoInvoices.find(i => Number(i.id) === Number(adminInvDetail[1]))
          if (!found) throw new PreviewError(404, '本地演示发票记录不存在')
          return copy(found)
        }
        if (path === '/api/v1/admin/plugins') {
          const plugins: PluginInstallation[] = [
            {
              id: 1,
              plugin_key: 'demo.openai.outbound',
              name: 'OpenAI Outbound Preview Transport',
              version: '1.0.0',
              description: '本地预览占位插件（未启用，仅用于展示插件列表与兼容性结构）',
              author: 'sub2api-preview',
              manifest: {
                schema_version: 1,
                id: 'demo.openai.outbound',
                name: 'OpenAI Outbound Preview Transport',
                version: '1.0.0',
                requires: {
                  sub2api: '>=2.0.0',
                  recommended_sub2api_version: '2.3.0',
                  plugin_protocol: 1,
                  transport_api: 1,
                  ui_bridge: 1,
                },
                capabilities: [
                  { id: 'openai.oauth.outbound_transport.v1', platform: 'openai', account_type: 'oauth' },
                ],
                ui: { entrypoint: 'ui/index.html' },
              },
              binary_sha256: '0'.repeat(64),
              signature_status: 'trusted',
              state: 'disabled',
              last_error: '',
              installed_at: data.now,
              updated_at: data.now,
              bindings: [
                {
                  id: 1,
                  plugin_id: 1,
                  capability: 'openai.oauth.outbound_transport.v1',
                  platform: 'openai',
                  account_type: 'oauth',
                  enabled: false,
                  rollout_percent: 100,
                },
              ],
              compatibility: {
                compatible: true,
                tested: true,
                status: 'compatible',
                message: '',
                current_sub2api_version: '2.3.0',
                required_sub2api_version: '>=2.0.0',
                recommended_sub2api_version: '2.3.0',
                plugin_protocol: 1,
                transport_api: 1,
                ui_bridge: 1,
              },
              runtime_healthy: false,
              runtime_message: '',
            },
          ]
          return plugins
        }
        if (path === '/api/v1/admin/security-penalties/config') {
          const cfg: PenaltyConfig = {
            enabled: false,
            observe_only: true,
            policy: 'session_block',
            threshold: 5,
            window_hours: 24,
            duration_hours: 24,
            target_group_id: null,
            all_groups: true,
            group_ids: [],
            exempt_user_ids: [],
            version: 1,
            risk_control_enabled: true,
          }
          return cfg
        }
        if (path === '/api/v1/admin/security-penalties/events') {
          const events: PenaltyEvent[] = []
          return page(events, query)
        }
        if (path === '/api/v1/admin/prompt-audit/config') {
          const cfg: PromptAuditConfig = {
            enabled: false,
            blocking_enabled: false,
            blocking_latest_turn_only: false,
            store_pass_events: false,
            effective_mode: 'off',
            strategy: 'priority',
            worker_count: 2,
            queue_capacity: 256,
            scanners: ['prompt_injection', 'pii'],
            all_groups: true,
            group_ids: [],
            endpoints: [],
            config_version: 1,
            updated_at: data.now,
            updated_by: 1,
            change_summary: '',
          }
          return cfg
        }
        if (path === '/api/v1/admin/prompt-audit/runtime') {
          const runtime: PromptAuditRuntime = {
            process_status: 'disabled',
            effective_mode: 'off',
            expected_config_version: 1,
            active_config_version: 1,
            worker_total: 2,
            worker_active: 0,
            queue_capacity: 256,
            queue: { staging: 0, queued: 0, processing: 0, retry: 0, done: 0, failed: 0, active: 0 },
            processed_total: 0,
            failed_total: 0,
            enqueued_total: 0,
            dropped_total: 0,
            database_status: 'ok',
            redis_status: 'ok',
            endpoints: {},
            guard_metrics: {
              total: 0, allowed: 0, flagged: 0, blocked: 0, unavailable: 0,
              invalid: 0, timeouts: 0, failovers: 0, bulkhead_full: 0, record_failed: 0,
            },
          }
          return runtime
        }
        if (path === '/api/v1/admin/prompt-audit/events') {
          return page([], query)
        }
        if (path === '/api/v1/admin/settings/ip-risk') {
          const snapshot: IPRiskSnapshot = {
            config: {
              anonymous_api: { enabled: false, threshold: 20, window_seconds: 60, ban_seconds: 600, max_tracked_ips: 10000, reset_on_success: true },
              enabled: true,
              observe_only: true,
              whitelist: ['127.0.0.1'],
              blacklist: [],
              allowed_countries: [],
              blocked_countries: [],
              block_unknown_country: false,
              deny_user_agents: [],
              block_empty_ua: false,
              ipv6_prefix: 64,
              ban_seconds: 3600,
              login_attempts: { limit: 10, window_seconds: 60 },
              login_failures: { limit: 5, window_seconds: 300 },
              register_attempts: { limit: 5, window_seconds: 300 },
              register_failures: { limit: 5, window_seconds: 300 },
              verification_attempts: { limit: 5, window_seconds: 300 },
              event_retention_hours: 72,
            },
            health: { redis_available: true, emergency_disabled: false, config_error: '' },
            current_ip: '127.0.0.1',
            trusted_proxies_configured: true,
          }
          return snapshot
        }
        if (path === '/api/v1/admin/settings/ip-risk/events') return page([], query)
        if (path === '/api/v1/admin/settings/ip-risk/bans') return { items: [] }
        if (path === '/api/v1/admin/settings/ip-risk/anonymous-bans') return { items: [] }
        if (path === '/api/v1/admin/settings/ip-audit') {
          const auditPage: AuditPage = {
            items: [],
            sources: [
              { id: 'anonymous_api', scope: 'invalid_credentials', storage: 'redis', enumeration: 'indexed', can_release: true, manage_url: '/admin/ip-risk' },
            ],
            has_more: false,
            next_cursor: 0,
            partial: false,
            unrestricted: false,
          }
          return auditPage
        }
        if (path === '/api/v1/admin/subscriptions') return page(data.subscriptions, query)
        if (path === '/api/v1/admin/proxies') return page(data.adminProxies, query)
        if (path === '/api/v1/admin/redeem-codes') return page([], query)
        if (path === '/api/v1/admin/promo-codes') return page([], query)
        if (path === '/api/v1/admin/announcements') return page([], query)
        if (path === '/api/v1/admin/audit-logs') return page([], query)
        if (path === '/api/v1/admin/settings/web-search-emulation') return { enabled: false, providers: [] }
        if (path === '/api/v1/admin/system/check-updates') return {
          current_version: 'local-preview', latest_version: 'local-preview', has_update: false,
          cached: true, build_type: 'source',
        }
        if (path === '/api/v1/admin/system/mihomo') return {
          installed: false,
          running: false,
          busy: false,
          supported: false,
          phase: 'idle',
          nodes: 0,
          subscriptions: 0,
          subscription_items: [],
          dynamic_proxies: 0,
          endpoint: '',
          node_states: [],
          country_codes: [],
        }
        if (path === '/api/v1/admin/excel-grants') return { items: [] as ExcelGrantRecord[] }
        if (path === '/api/v1/admin/channel-monitors') return page([], query)
        if (path === '/api/v1/admin/usage/connections') {
          return {
            items: [] as ConnectionTrace[],
            has_more: false,
            page: integer(query.get('page'), 1, 1_000_000),
            page_size: integer(query.get('page_size'), 20, 100),
            retention_days: 7,
          }
        }
        if (path === '/api/v1/admin/risk-control/config') {
          const cfg: ContentModerationConfig = {
            engine: 'openai',
            enabled: false,
            mode: 'off',
            base_url: 'https://api.openai.com',
            model: 'omni-moderation-latest',
            proxy_id: null,
            api_key_configured: false,
            api_key_masked: '',
            api_key_count: 0,
            api_key_masks: [],
            api_key_statuses: [],
            timeout_ms: 3000,
            sample_rate: 100,
            all_groups: true,
            group_ids: [],
            record_non_hits: false,
            thresholds: {},
            worker_count: 4,
            queue_size: 32768,
            block_status: 403,
            block_message: 'Content rejected by moderation policy',
            email_on_hit: false,
            auto_ban_enabled: false,
            ban_threshold: 10,
            violation_window_hours: 720,
            retry_count: 2,
            hit_retention_days: 180,
            non_hit_retention_days: 3,
            pre_hash_check_enabled: false,
            blocked_keywords: [],
            keyword_blocking_mode: 'keyword_and_api',
            model_filter: { type: 'all', models: [] },
            cyber_policy_exclude_from_ban_count: true,
          }
          return cfg
        }
        if (path === '/api/v1/admin/risk-control/status') {
          const status: ContentModerationRuntimeStatus = {
            engine: 'openai',
            enabled: false,
            risk_control_enabled: true,
            mode: 'off',
            keyword_blocking_mode: 'keyword_and_api',
            worker_count: 4,
            max_workers: 8,
            active_workers: 0,
            idle_workers: 4,
            queue_size: 32768,
            queue_length: 0,
            queue_usage_percent: 0,
            enqueued: 0,
            dropped: 0,
            processed: 0,
            errors: 0,
            pre_block_active: 0,
            pre_block_checked: 0,
            pre_block_allowed: 0,
            pre_block_blocked: 0,
            pre_block_errors: 0,
            pre_block_avg_latency_ms: 0,
            pre_block_api_key_active: 0,
            pre_block_api_key_available_count: 0,
            pre_block_api_key_total_calls: 0,
            pre_block_api_key_loads: [],
            api_key_statuses: [],
            flagged_hash_count: 0,
            last_cleanup_deleted_hit: 0,
            last_cleanup_deleted_non_hit: 0,
          }
          return status
        }
        if (path === '/api/v1/admin/risk-control/logs') return page([], query)
        if (path === '/api/v1/admin/upstream-monitor/overview') {
          const overview: UpstreamMonitorOverview = {
            generated_at: data.now,
            total_accounts: 0,
            with_balance: 0,
            healthy: 0,
            stale: 0,
            failed: 0,
            unsupported: 0,
            rate_known: 0,
            rate_changes_24h: 0,
            currencies: [],
            attention: [],
            last_sample_at: null,
            spend: [],
            open_alerts: 0,
          }
          return overview
        }
        if (path === '/api/v1/admin/upstream-monitor/accounts') return page([], query)
        if (path === '/api/v1/admin/upstream-monitor/rate-changes') return page([], query)
        if (path === '/api/v1/admin/upstream-monitor/trend') {
          return { days: integer(query.get('days'), 7, 90), points: [] }
        }
        if (path === '/api/v1/admin/upstream-monitor/alerts') return page([], query)
        if (path === '/api/v1/admin/upstream-monitor/alert-rules') return { items: [] }
        // Admin crypto endpoints: security + signer endpoints use the standard envelope,
        // while legacy crypto endpoints return `{ data: ... }` because `admin/crypto.ts` reads `data.data`.
        if (path === '/api/v1/admin/crypto/chains/status') {
          const report: ChainStatusReport = {
            generated_at: data.now,
            summary: { enabled: 3, lagging: 0, stalled: 0, error: 0 },
            chains: [
              {
                chain: 'ethereum',
                enabled: true,
                state: 'synced',
                confirmations: 12,
                scan_range: 500,
                head: 21_480_120,
                confirmed_head: 21_480_108,
                cursor: 21_480_108,
                unscanned: 0,
                progress_pct: 100,
                scan_speed_bpm: 18,
                head_speed_bpm: 5,
                eta_seconds: 0,
                cursor_updated_at: data.now,
                stalled_seconds: 4,
                pending_deposits: 0,
                last_error: null,
                nodes: [
                  {
                    label: 'eth-primary#1',
                    host: 'rpc-eth.example.test',
                    status: 'ok',
                    latency_ms: 42,
                    head: 21_480_120,
                    behind: 0,
                    error_kind: null,
                  },
                ],
              },
              {
                chain: 'bsc',
                enabled: true,
                state: 'synced',
                confirmations: 3,
                scan_range: 1000,
                head: 49_812_010,
                confirmed_head: 49_812_007,
                cursor: 49_812_007,
                unscanned: 0,
                progress_pct: 100,
                scan_speed_bpm: 45,
                head_speed_bpm: 20,
                eta_seconds: 0,
                cursor_updated_at: data.now,
                stalled_seconds: 2,
                pending_deposits: 1,
                last_error: null,
                nodes: [
                  {
                    label: 'bsc-primary#1',
                    host: 'rpc-bsc.example.test',
                    status: 'ok',
                    latency_ms: 28,
                    head: 49_812_010,
                    behind: 0,
                    error_kind: null,
                  },
                ],
              },
              {
                chain: 'polygon',
                enabled: true,
                state: 'catching_up',
                confirmations: 30,
                scan_range: 1000,
                head: 64_120_500,
                confirmed_head: 64_120_470,
                cursor: 64_120_350,
                unscanned: 120,
                progress_pct: 99.2,
                scan_speed_bpm: 60,
                head_speed_bpm: 30,
                eta_seconds: 180,
                cursor_updated_at: data.now,
                stalled_seconds: 6,
                pending_deposits: 0,
                last_error: null,
                nodes: [
                  {
                    label: 'polygon-primary#1',
                    host: 'rpc-polygon.example.test',
                    status: 'ok',
                    latency_ms: 65,
                    head: 64_120_500,
                    behind: 0,
                    error_kind: null,
                  },
                ],
              },
            ],
          }
          return { data: report }
        }
        if (path === '/api/v1/admin/crypto/config') {
          return { data: copy(demoCryptoConfig) }
        }
        if (path === '/api/v1/admin/crypto/security/status') {
          return { enabled: true, feature_enabled: true, can_setup: true, read_only: false }
        }
        if (path === '/api/v1/admin/crypto/shared-orders') {
          expireDemoSharedOrders()
          const st = (query.get('status') || '').trim(), ch = (query.get('chain') || '').trim(), q = (query.get('search') || '').trim().toLowerCase()
          const currentPage = integer(query.get('page'), 1, 1_000_000), pageSize = integer(query.get('page_size'), 20, 100)
          const filtered = demoSharedOrders.filter(o => (!st || o.status === st) && (!ch || o.chain === ch) && (!q || `${o.order_no} ${o.user_id} ${o.user_email ?? ''} ${o.tx_hash} ${o.payable_amount} ${o.base_amount}`.toLowerCase().includes(q)))
          const count = (fn: (o: AdminSharedOrder) => boolean) => demoSharedOrders.filter(fn).length
          const summary = {
            pending_count: count(o => o.status === 'pending'), confirming_count: count(o => o.status === 'confirming'),
            paid_count: count(o => o.status === 'paid'), closed_count: count(o => o.status === 'expired' || o.status === 'cancelled'),
            total_paid_usdt: demoSharedOrders.filter(o => o.status === 'paid').reduce((s, o) => s + (Number(o.payable_amount) || 0), 0).toFixed(2),
          }
          return { data: { items: copy(filtered.slice((currentPage - 1) * pageSize, currentPage * pageSize)), total: filtered.length, page: currentPage, page_size: pageSize, summary } }
        }
        if (path === '/api/v1/admin/crypto/rate') {
          const requestedMode = (query.get('mode') === 'custom' || query.get('mode') === 'okx_c2c'
            ? query.get('mode')
            : 'okx_c2c') as CreditRateMode
          const refresh = query.get('refresh') === '1' || query.get('refresh') === 'true'
          const observedMs = Math.max(now.getTime(), Date.now()) - (refresh ? 0 : 2 * 60_000)
          const preview: CryptoCreditRatePreview = requestedMode === 'custom'
            ? {
                mode: 'custom',
                configured_mode: 'okx_c2c',
                custom_rate: 6.7,
                bonus_percent: 1,
                base_rate: 6.7,
                effective_rate: 6.767,
                source: 'custom',
                cached: false,
                cache_ttl_seconds: 600,
              }
            : {
                mode: 'okx_c2c',
                configured_mode: 'okx_c2c',
                custom_rate: 6.7,
                bonus_percent: 1,
                base_rate: 6.617,
                effective_rate: 6.68317,
                source: 'okx_c2c',
                cached: !refresh,
                cache_ttl_seconds: 600,
                observed_at: new Date(observedMs).toISOString(),
                expires_at: new Date(observedMs + 10 * 60_000).toISOString(),
                sample_count: 10,
                total_orders: 190,
                sample_prices: ['6.61', '6.61', '6.61', '6.62', '6.62', '6.62', '6.62', '6.62', '6.62', '6.62'],
              }
          return { data: preview }
        }
        if (path === '/api/v1/admin/crypto/addresses') {
          if (query.has('user_id') && !query.has('page')) return { data: [] }
          const summary: AdminAddressSummary = {
            address_count: 0,
            deposit_count: 0,
            credited_total: 0,
            swept_total: 0,
          }
          return { data: { items: [], total: 0, summary } }
        }
        if (path === '/api/v1/admin/crypto/wallet/status') {
          const status: WalletStatus = {
            ok: true,
            configured: true,
            ready: true,
            enabled: true,
            signer_locked: false,
          }
          return { data: status }
        }
        if (path === '/api/v1/admin/crypto/wallet/security') {
          const status: WalletSecurityStatus = {
            enabled: true,
            initialized: true,
            locked: false,
            deposits_paused: false,
            alert_pending: false,
          }
          return status
        }
        if (path === '/api/v1/admin/crypto/signer/status') {
          const status: SignerShardStatus = {
            configured: false,
            vault_version: 2,
            locked: false,
            auto_enabled: false,
          }
          return status
        }
        if (path === '/api/v1/admin/crypto/signer/risk-notice') {
          const notice: SignerRiskNotice = {
            points: { zh: [], en: [] },
            phrases: { zh: '', en: '' },
            display_once: false,
            schemes: [],
          }
          return notice
        }
        if (path === '/api/v1/admin/crypto/sweep/readiness') {
          const gate: SweepGate = {
            ready: true,
            reason: '',
            channel_enabled: true,
            wallet_ok: true,
            wallet_ready: true,
            signer_locked: false,
            security_locked: false,
            destination_configured: true,
            destination_locked: false,
          }
          return { data: gate }
        }
        if (path === '/api/v1/admin/crypto/sweep/records') return { data: [] }
        if (path === '/api/v1/admin/crypto/sweep/blocked') return { data: [] }
        if (path === '/api/v1/admin/crypto/sweep/runs') return { data: [] }
        if (path === '/api/v1/admin/crypto/deposits') {
          const summary: DepositSummary = {
            total: 0,
            credited: 0,
            pending: 0,
            ignored: 0,
            amount: 0,
            provisional: 0,
            revoked: 0,
          }
          return { data: { items: [], summary } }
        }
        if (path === '/api/v1/admin/crypto/scan/runs') return { data: [] }
        if (path === '/api/v1/admin/crypto/pool') {
          const pool: PoolStatus = { free: { evm: 20 }, low_watermark: 5 }
          return { data: pool }
        }
        if (path === '/api/v1/admin/crypto/hot-wallet/address') {
          const addr: HotWalletAddress = { index: 0, evm: demoDepositAddress, solana: '' }
          return { data: addr }
        }
        if (path === '/api/v1/admin/crypto/hot-wallet') return { data: [] }
        if (path === '/api/v1/admin/dashboard/stats') {
          maybeRecordManualDashboardRefresh(query)
          return adminDashboardStats()
        }
        if (path === '/api/v1/admin/dashboard/realtime') return {
          active_requests: 7, requests_per_minute: 42, average_response_time: 1380, error_rate: 0.018,
        }
        if (path === '/api/v1/admin/dashboard/snapshot-v2') {
          if (query.get('include_stats') !== 'false') {
            maybeRecordManualDashboardRefresh(query)
          }
          const snapshot = adminCharts(query)
          return {
            ...snapshot,
            stats: query.get('include_stats') === 'false' ? undefined : adminDashboardStats(filteredAdminUsage(query)),
            trend: query.get('include_trend') === 'false' ? undefined : snapshot.trend,
            models: query.get('include_model_stats') === 'false' ? undefined : snapshot.models,
            groups: query.get('include_group_stats') === 'false' ? undefined : snapshot.groups,
            users_trend: query.get('include_users_trend') === 'true' ? adminUserTrend(query) : undefined,
          }
        }
        if (path === '/api/v1/admin/dashboard/trend') {
          const snapshot = adminCharts(query)
          return { trend: snapshot.trend, start_date: snapshot.start_date, end_date: snapshot.end_date, granularity: snapshot.granularity }
        }
        if (path === '/api/v1/admin/dashboard/models') {
          const snapshot = adminCharts(query)
          return { models: snapshot.models, start_date: snapshot.start_date, end_date: snapshot.end_date }
        }
        if (path === '/api/v1/admin/dashboard/groups') {
          const snapshot = adminCharts(query)
          return { groups: snapshot.groups, start_date: snapshot.start_date, end_date: snapshot.end_date }
        }
        if (path === '/api/v1/admin/dashboard/users-trend') {
          const snapshot = adminCharts(query)
          return { trend: adminUserTrend(query), start_date: snapshot.start_date, end_date: snapshot.end_date, granularity: snapshot.granularity }
        }
        if (path === '/api/v1/admin/dashboard/users-ranking') return adminRanking(query)
        if (path === '/api/v1/admin/dashboard/user-breakdown') {
          const ranking = adminRanking(query)
          return { users: ranking.ranking.map(item => ({
            user_id: item.user_id, email: item.email, requests: item.requests,
            input_tokens: Math.round(item.tokens * 0.48), output_tokens: Math.round(item.tokens * 0.19),
            cache_tokens: Math.round(item.tokens * 0.33), total_tokens: item.tokens,
            cost: item.actual_cost, actual_cost: item.actual_cost, account_cost: item.actual_cost * 0.82,
          })), start_date: ranking.start_date, end_date: ranking.end_date }
        }
        if (path === '/api/v1/admin/accounts') {
          const rawSearch = query.get('search')?.trim() ?? ''
          const search = rawSearch.toLowerCase()
          const searchId = parsePositiveSearchId(rawSearch)
          const items = data.adminAccounts.filter(account =>
            (!search || (searchId !== null && account.id === searchId) || `${account.name} ${account.notes ?? ''}`.toLowerCase().includes(search)) &&
            (!query.get('platform') || account.platform === query.get('platform')) &&
            (!query.get('type') || account.type === query.get('type')) &&
            (!query.get('status') || account.status === query.get('status')) &&
            (!query.get('group') || account.group_ids?.includes(Number(query.get('group')))))
          const sorted = sort(items, query, ['id', 'name', 'platform', 'type', 'status', 'priority', 'created_at', 'last_used_at'], 'id')
          return page(prioritizeExactId(sorted, searchId), query)
        }
        if (path === '/api/v1/admin/accounts/upstream-billing-rates') {
          const result = page(data.adminAccounts.map(account => ({
            account_id: account.id, enabled: false, rate: account.rate_multiplier ?? 1, observed_at: data.now,
          })), query)
          return result
        }
        if (path === '/api/v1/admin/accounts/upstream-billing-probe/settings') return { enabled: false, interval_minutes: 60 }
        const accountZeroOutputProfile = path.match(/^\/api\/v1\/admin\/accounts\/(\d+)\/zero-output-profile$/)
        if (accountZeroOutputProfile) {
          const accountId = Number(accountZeroOutputProfile[1])
          const account = data.adminAccounts.find(item => item.id === accountId)
          if (!account) throw new PreviewError(404, '本地演示账号不存在')
          const extra = (account.extra || {}) as Record<string, unknown>
          const configuredRaw = typeof extra.zero_output_client_cancel_policy === 'string'
            ? extra.zero_output_client_cancel_policy
            : ''
          const configuredPolicy = (
            configuredRaw === 'waive_always' || configuredRaw === 'bill_after_accepted' || configuredRaw === 'bill_always'
              ? configuredRaw
              : ''
          ) as '' | 'waive_always' | 'bill_after_accepted' | 'bill_always'
          const defaultPolicy = demoZeroOutputSettings.zero_output_client_cancel_default_policy
          const effectivePolicy = configuredPolicy || defaultPolicy
          const vendorFingerprint = typeof extra.upstream_vendor_fingerprint === 'string' && extra.upstream_vendor_fingerprint.trim()
            ? extra.upstream_vendor_fingerprint.trim()
            : accountId % 2 === 0 ? 'new-api' : 'sub2api'
          const relayKeepaliveEvents = Array.isArray(extra.relay_keepalive_events)
            ? extra.relay_keepalive_events.filter((item): item is string => typeof item === 'string')
            : ['response.relay_ready']
          const recommendation = vendorFingerprint === 'new-api' ? 'waive_always' : 'bill_after_accepted'
          return {
            account_id: accountId,
            effective_policy: effectivePolicy,
            configured_policy: configuredPolicy,
            default_policy: defaultPolicy,
            vendor_fingerprint: vendorFingerprint,
            relay_keepalive_events: relayKeepaliveEvents,
            buckets: [
              {
                progress: 'none',
                phase: 'pre_header_client_cancel',
                count: 14,
                total_pre_waive_cost: 0.084215,
                sample_upstream_request_ids: ['demo-upstream-alpha-001', 'demo-upstream-alpha-002'],
              },
              {
                progress: 'accepted',
                phase: 'post_header_client_cancel',
                count: 5,
                total_pre_waive_cost: 0.06194,
                sample_upstream_request_ids: ['demo-upstream-beta-003', 'demo-upstream-beta-004'],
              },
              {
                progress: 'delivered',
                phase: 'stream_truncated',
                count: 1,
                total_pre_waive_cost: 0.0195,
                sample_upstream_request_ids: ['demo-upstream-beta-005'],
              },
            ],
            recommendation,
            recommendation_reason: recommendation === 'waive_always'
              ? 'Demo profile: upstream fingerprint new-api returned 0-output responses without upstream billing on pre-delivery cancels.'
              : 'Demo profile: upstream accepted lifecycle events before client cancel; recommend bill_after_accepted to protect margin.',
            recommendation_reason_code: recommendation === 'waive_always'
              ? 'vendor_new_api'
              : 'observed_accepted_cancels',
          }
        }
        const adminAccount = path.match(/^\/api\/v1\/admin\/accounts\/(\d+)$/)
        if (adminAccount) {
          const account = data.adminAccounts.find(item => item.id === Number(adminAccount[1]))
          if (!account) throw new PreviewError(404, '本地演示账号不存在')
          return { ...account, groups: data.adminGroups.filter(group => account.group_ids?.includes(group.id)) }
        }
        const accountUsage = path.match(/^\/api\/v1\/admin\/accounts\/(\d+)\/usage$/)
        if (accountUsage) return data.usageByAccount[accountUsage[1]] ?? { updated_at: null, five_hour: null, seven_day: null, seven_day_sonnet: null }
        const accountToday = path.match(/^\/api\/v1\/admin\/accounts\/(\d+)\/today-stats$/)
        if (accountToday) return data.todayStatsByAccount[accountToday[1]] ?? { requests: 0, tokens: 0, cost: 0 }
        const accountPlans = path.match(/^\/api\/v1\/admin\/accounts\/(\d+)\/scheduled-test-plans$/)
        if (accountPlans) {
          const accountId = Number(accountPlans[1])
          return [
            {
              id: 1, account_id: accountId, model_id: 'gpt-6-astra',
              prompt_text: '请生成可直接运行的单文件HTML，使用内联SVG绘制鹈鹕骑自行车的二维循环动画。',
              cron_expression: '*/5 * * * *', enabled: true, max_results: 100,
              auto_recover: true, quality_check_enabled: true, quality_provider: 'pelican',
              last_run_at: data.now, next_run_at: data.now, created_at: data.now, updated_at: data.now,
            },
            {
              id: 2, account_id: accountId, model_id: 'gpt-5.5',
              prompt_text: '请生成可直接运行的单文件HTML，使用内联SVG绘制鹈鹕骑自行车的二维循环动画。',
              cron_expression: '*/30 * * * *', enabled: false, max_results: 50,
              auto_recover: false, quality_check_enabled: true, quality_provider: 'chanshui',
              quality_config: { base_url: 'https://quality-audit.example.test', protocol: 'auto', timeout: 360, sections: ['fingerprint'],
                stop_condition: { match: 'any', rules: [{ type: 'fingerprint_mismatch' }] } },
              last_run_at: null, next_run_at: null, created_at: data.now, updated_at: data.now,
            },
          ].map(plan => ({ ...plan, ...scheduledPlanOverrides.get(plan.id) }))
            .filter(plan => !scheduledPlanOverrides.get(plan.id)?.deleted)
            .concat([...scheduledPlanOverrides.values()].filter(plan => Number(plan.id) >= 99 && plan.account_id === accountId && !plan.deleted) as any)
        }
        const planResults = path.match(/^\/api\/v1\/admin\/scheduled-test-plans\/(\d+)\/results$/)
        if (planResults) {
          if (Number(planResults[1]) === 2) return [{
            id: 21, plan_id: 2, status: 'audit_pass', latency_ms: 30000,
            response_text: JSON.stringify({ provider: 'chanshui', audit_id: 'demo-audit-no-remote-request',
              audit_status: 'done', decision: { status: 'audit_pass', reason: '演示：模型指纹一致，停止条件未命中；不是线上检测。' },
              verdict: { total: { score: 56, max: 100 }, integrity: { score: 78 },
                fingerprint: { top_model: 'gpt-5.5', note: '演示数据，不是在线检测。' },
                tools: { status: 'pass', reason: '演示：工具回传通过' },
                cache: { status: 'unknown', reason: '演示：缓存证据不足' }, iq: { score: null, complete: false } },
              probes: [{ id: 'Q1', status: 'queued' }], skipped: [{ id: 'thinking', reason: '非 Claude 模型跳过' }] }),
            error_message: '', started_at: data.now, finished_at: data.now, created_at: data.now,
          }]
          return [
            {
              id: 11, plan_id: Number(planResults[1]), status: 'success', latency_ms: 16420,
              response_text: '<!doctype html><html><body><svg viewBox="0 0 960 640"><circle cx="220" cy="470" r="70" fill="none" stroke="#333" stroke-width="6"/><circle cx="700" cy="470" r="70" fill="none" stroke="#333" stroke-width="6"/><animateTransform attributeName="transform" type="rotate" from="0 220 470" to="360 220 470" dur="2s" repeatCount="indefinite"/></svg></body></html>',
              error_message: '', started_at: data.now, finished_at: data.now, created_at: data.now,
            },
            {
              id: 12, plan_id: Number(planResults[1]), status: 'degraded', latency_ms: 15330,
              response_text: '<!doctype html><html><body><svg viewBox="0 0 960 640"><rect x="120" y="120" width="300" height="200" fill="#ddd"/></svg></body></html>',
              error_message: 'quality check failed: pelican anatomy is not recognizable', started_at: data.now, finished_at: data.now, created_at: data.now,
            },
            {
              id: 13, plan_id: Number(planResults[1]), status: 'unknown', latency_ms: 890,
              response_text: '',
              error_message: 'quality check inconclusive: upstream review unavailable', started_at: data.now, finished_at: data.now, created_at: data.now,
            },
          ]
        }
        if (path === '/api/v1/admin/groups') {
          const search = query.get('search')?.toLowerCase()
          const items = data.adminGroups.filter(group =>
            (!search || `${group.name} ${group.description ?? ''}`.toLowerCase().includes(search)) &&
            (!query.get('platform') || group.platform === query.get('platform')) &&
            (!query.get('status') || group.status === query.get('status')) &&
            (!query.get('is_exclusive') || String(group.is_exclusive) === query.get('is_exclusive')) &&
            (!query.get('redact_upstream_errors') || String(Boolean(group.redact_upstream_errors)) === query.get('redact_upstream_errors')))
          return page(sort(items, query, ['id', 'name', 'platform', 'status', 'rate_multiplier', 'redact_upstream_errors', 'sort_order', 'created_at'], 'sort_order'), query, 1000)
        }
        if (path === '/api/v1/admin/groups/all') return data.adminGroups.filter(group =>
          (query.get('include_inactive') === 'true' || group.status === 'active') &&
          (!query.get('platform') || group.platform === query.get('platform')))
        if (path === '/api/v1/admin/groups/live-capability') return { supported: true }
        if (path === '/api/v1/admin/groups/usage-summary') return data.adminGroups.map((group, index) => ({
          group_id: group.id, today_cost: 3.4 + index * 1.7, yesterday_cost: 4.1 + index * 1.5, total_cost: 420 + index * 187,
        }))
        if (path === '/api/v1/admin/groups/capacity-summary') return data.adminGroups.map((group, index) => ({
          group_id: group.id, concurrency_used: 4 + index * 18, concurrency_max: 24 + index * 100,
          sessions_used: 9 + index * 2, sessions_max: 60, rpm_used: 42 + index * 11, rpm_max: group.rpm_limit ?? 0,
          active_users: 12 + index * 5, active_users_known: true, active_users_window_seconds: 300, runtime_known: true,
        }))
        const groupLoad = path.match(/^\/api\/v1\/admin\/groups\/(\d+)\/load$/)
        if (groupLoad) {
          const groupId = Number(groupLoad[1])
          const group = data.adminGroups.find(item => item.id === groupId)
          if (!group) throw new PreviewError(404, '本地演示分组不存在')
          const demoUsers = [
            { user_id: 1001, email: 'studio-ops@demo.local', inflight: 18, models: ['claude-opus-4-6', 'claude-sonnet-4-6'] },
            { user_id: 1008, email: 'builder-team@demo.local', inflight: 13, models: ['gpt-5', 'gpt-5-mini'] },
            { user_id: 1015, email: 'agent-runner@demo.local', inflight: 10, models: ['claude-sonnet-4-6'] },
            { user_id: 1024, email: 'coding-cli@demo.local', inflight: 8, models: ['gpt-5'] },
            { user_id: 1039, email: 'qa-bot@demo.local', inflight: 5, models: ['claude-haiku-4-5'] },
          ]
          return {
            group_id: groupId,
            total_inflight: 68,
            active_user_count: 14,
            top_users: demoUsers,
          }
        }
        const modelCandidates = path.match(/^\/api\/v1\/admin\/groups\/(\d+)\/model-allowlist-candidates$/)
        if (modelCandidates) {
          const group = data.adminGroups.find(item => item.id === Number(modelCandidates[1]))
          return { models: group?.model_allowlist?.models ?? data.models }
        }
        const adminGroup = path.match(/^\/api\/v1\/admin\/groups\/(\d+)$/)
        if (adminGroup) {
          const group = data.adminGroups.find(item => item.id === Number(adminGroup[1]))
          if (!group) throw new PreviewError(404, '本地演示分组不存在')
          return group
        }
        if (path === '/api/v1/admin/users') {
          const rawSearch = query.get('search')?.trim() ?? ''
          const search = rawSearch.toLowerCase()
          const searchId = parsePositiveSearchId(rawSearch)
          const groupName = query.get('group_name')?.toLowerCase()
          const keyGroup = Number(query.get('api_key_group_id') || 0)
          const items = data.adminUsers.filter(user =>
            (!search || (searchId !== null && user.id === searchId) || `${user.email} ${user.username} ${user.notes}`.toLowerCase().includes(search)) &&
            (!query.get('status') || user.status === query.get('status')) &&
            (!query.get('role') || user.role === query.get('role')) &&
            (!groupName || data.adminGroups.some(group => user.allowed_groups?.includes(group.id) && group.name.toLowerCase().includes(groupName))) &&
            (!keyGroup || data.adminKeys.some(key => key.user_id === user.id && key.group_ids?.includes(keyGroup))))
          const sorted = sort(items, query, ['id', 'email', 'username', 'balance', 'status', 'role', 'created_at', 'last_active_at'], 'id')
          return page(prioritizeExactId(sorted, searchId), query)
        }
        const userApiKeys = path.match(/^\/api\/v1\/admin\/users\/(\d+)\/api-keys$/)
        if (userApiKeys) return page(data.adminKeys.filter(key => key.user_id === Number(userApiKeys[1])), query)
        const userUsage = path.match(/^\/api\/v1\/admin\/users\/(\d+)\/usage$/)
        if (userUsage) {
          const summary = summarize(data.adminUsage.filter(row => row.user_id === Number(userUsage[1])))
          return { total_requests: summary.total_requests, total_cost: summary.total_actual_cost, total_tokens: summary.total_tokens }
        }
        const platformQuotas = path.match(/^\/api\/v1\/admin\/users\/(\d+)\/platform-quotas$/)
        if (platformQuotas) return { platform_quotas: data.adminGroups.slice(0, 5).map((group, index) => ({
          platform: group.platform, daily_limit_usd: 20, weekly_limit_usd: 100, monthly_limit_usd: 320,
          daily_usage_usd: 2 + index, weekly_usage_usd: 18 + index * 2, monthly_usage_usd: 74 + index * 6,
        })) }
        const adminUser = path.match(/^\/api\/v1\/admin\/users\/(\d+)$/)
        if (adminUser) {
          const user = data.adminUsers.find(item => item.id === Number(adminUser[1]))
          if (!user) throw new PreviewError(404, '本地演示用户不存在')
          return user
        }
        if (path === '/api/v1/admin/user-attributes') return []
        if (path === '/api/v1/admin/proxies/all') return data.adminProxies
        if (path === '/api/v1/admin/keys' || path === '/api/v1/admin/api-keys') {
          const search = query.get('search')?.toLowerCase()
          return page(data.adminKeys.filter(key =>
            (!search || `${key.name} ${key.key_masked}`.toLowerCase().includes(search)) &&
            (!query.get('status') || key.status === query.get('status')) &&
            (!query.get('user_id') || key.user_id === Number(query.get('user_id'))) &&
            (!query.get('group_id') || key.group_ids?.includes(Number(query.get('group_id'))))), query)
        }
        const usageZeroOutputDiag = path.match(/^\/api\/v1\/admin\/usage\/(\d+)\/zero-output-diagnostic$/)
        if (usageZeroOutputDiag) {
          const usageId = Number(usageZeroOutputDiag[1])
          const matchedRow = data.adminUsage.find(row => row.id === usageId)
          if (!matchedRow) return { found: false, diagnostic: null }
          const waived = (matchedRow.actual_cost ?? 0) === 0
          return {
            found: true,
            diagnostic: {
              id: 70000 + (usageId % 1000),
              usage_log_id: matchedRow.id,
              request_id: matchedRow.request_id,
              client_request_id: matchedRow.client_request_id || 'cli_20261204_session_8801_alpha',
              account_id: matchedRow.account_id ?? 920001,
              group_id: matchedRow.group_id ?? 1,
              model: matchedRow.model,
              platform: 'openai',
              phase: waived ? 'pre_header_client_cancel' : 'post_header_client_cancel',
              request_written: true,
              upstream_status: 200,
              upstream_request_id: matchedRow.upstream_request_id || 'demo-upstream-alpha-req-01',
              upstream_headers: {
                'x-request-id': matchedRow.upstream_request_id || 'demo-upstream-alpha-req-01',
                'content-type': 'text/event-stream',
                authorization: '[redacted]',
              },
              upstream_body_snippet: waived
                ? ': keepalive\nevent: response.relay_ready\ndata: {"type":"response.relay_ready"}\n'
                : 'event: response.created\ndata: {"type":"response.created","response":{"id":"resp_demo_001"}}\n',
              body_bytes_total: waived ? 78 : 112,
              body_truncated: false,
              sse_event_count: waived ? 1 : 2,
              last_sse_event_type: waived ? 'response.relay_ready' : 'response.created',
              response_bytes: waived ? 78 : 112,
              downstream_bytes: 64,
              duration_ms: 4280,
              error_summary: 'context canceled',
              upstream_progress: waived ? 'none' : 'accepted',
              vendor_fingerprint: waived ? 'new-api' : 'sub2api',
              waive_reason: waived ? 'client_cancel_before_accepted' : '',
              pre_waive_cost: waived ? 0.01482 : matchedRow.total_cost,
              stop_reason: matchedRow.stop_reason || 'client_disconnect',
              delivered_content_bytes: 0,
              raw_usage_json: {
                input_tokens: matchedRow.input_tokens,
                output_tokens: 0,
                cache_read_input_tokens: matchedRow.cache_read_tokens,
                upstream_relay: waived ? 'demo-upstream-alpha' : 'demo-upstream-beta',
              },
              created_at: matchedRow.created_at,
            },
          }
        }
        if (path === '/api/v1/admin/usage') return page(sort(filteredAdminUsage(query), query,
          ['id', 'created_at', 'model', 'input_tokens', 'output_tokens', 'actual_cost', 'total_cost', 'duration_ms', 'first_token_ms'], 'created_at'), query)
        if (path === '/api/v1/admin/usage/stats') {
          const rows = filteredAdminUsage(query)
          const endpoints = buckets(rows, row => row.inbound_endpoint || '/v1/responses').map(([endpoint, items]) => ({ endpoint, ...chartSummary(items) }))
          return { ...summarize(rows), total_account_cost: rows.reduce((sum, row) => sum + (row.account_stats_cost ?? row.total_cost), 0), endpoints, upstream_endpoints: [], endpoint_paths: [] }
        }
        if (path === '/api/v1/admin/usage/search-users') {
          const rawKeyword = (query.get('q') ?? '').trim()
          const keyword = rawKeyword.toLowerCase()
          const searchId = parsePositiveSearchId(rawKeyword)
          const matched = data.adminUsers.filter(user =>
            !keyword ||
            (searchId !== null && user.id === searchId) ||
            user.email.toLowerCase().includes(keyword) ||
            (user.username || '').toLowerCase().includes(keyword)
          )
          return prioritizeExactId(matched, searchId).slice(0, 30)
            .map(user => ({ id: user.id, email: user.email, username: user.username || '', deleted: Boolean(user.deleted_at) }))
        }
        if (path === '/api/v1/admin/usage/search-api-keys') {
          const exactId = query.get('api_key_id') ? Number(query.get('api_key_id')) : null
          if (exactId && Number.isSafeInteger(exactId)) {
            return data.adminKeys.filter(key => key.id === exactId).map(key => ({ id: key.id, name: key.name, user_id: key.user_id }))
          }
          const keyword = query.get('q')?.toLowerCase() ?? ''
          return data.adminKeys.filter(key =>
            (!query.get('user_id') || key.user_id === Number(query.get('user_id'))) &&
            (!keyword || key.name.toLowerCase().includes(keyword))).slice(0, 30)
            .map(key => ({ id: key.id, name: key.name, user_id: key.user_id }))
        }
        if (path === '/api/v1/admin/usage/cleanup-tasks') return page(copy(demoCleanupTasks), query)
        if (path === '/api/v1/admin/usage/exports') {
          return { items: copy(demoUsageExportJobs.filter(item => item.scope === 'admin')) }
        }
        if (path === '/api/v1/admin/usage/traffic/health') {
          const health: TrafficDeliveryHealth = {
            status: 'ok',
            pending_events: 0,
            quarantined_events: 0,
            oldest_pending_at: null,
            oldest_pending_age_seconds: 0,
            delivered_events: 128,
            delivery_failures: 0,
            staging_failures: 0,
            persistence_failures: 0,
            last_delivery_at: data.now,
            checked_at: data.now,
            queued_events: 0,
            queue_capacity: 1024,
            processing_events: 0,
            dropped_events: 0,
            queue_dropped_events: 0,
            shutdown_dropped_events: 0,
            spool_limit_dropped_events: 0,
            invalid_dropped_events: 0,
            unavailable_dropped_events: 0,
            worker_panics: 0,
            worker_running: true,
            storage_available: true,
          }
          return health
        }
        if (path === '/api/v1/usage/traffic/keys' || path === '/api/v1/admin/usage/traffic/keys') {
          const isAdminTraffic = path.startsWith('/api/v1/admin/')
          const keyword = (query.get('q') || '').toLowerCase()
          const userId = query.get('user_id') ? Number(query.get('user_id')) : undefined
          const sourceKeys = isAdminTraffic ? data.adminKeys : data.keys
          return sourceKeys
            .filter(key => (!isAdminTraffic || !userId || key.user_id === userId) && (!keyword || key.name.toLowerCase().includes(keyword)))
            .slice(0, 30)
            .map(key => ({ id: key.id, name: key.name, deleted: false }))
        }
        if (path === '/api/v1/usage/traffic' || path === '/api/v1/admin/usage/traffic') {
          const isAdminTraffic = path.startsWith('/api/v1/admin/')
          const periodParam = query.get('period')
          const period: TrafficPeriod = periodParam === 'day' || periodParam === 'week' || periodParam === 'year' ? periodParam : 'month'
          const anchor = query.get('date') && /^\d{4}-\d{2}-\d{2}$/.test(query.get('date')!)
            ? new Date(`${query.get('date')}T00:00:00Z`)
            : new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), 1))
          const startDate = period === 'year'
            ? new Date(Date.UTC(anchor.getUTCFullYear(), 0, 1))
            : period === 'month'
              ? new Date(Date.UTC(anchor.getUTCFullYear(), anchor.getUTCMonth(), 1))
              : anchor
          const endDate = period === 'year'
            ? new Date(Date.UTC(startDate.getUTCFullYear() + 1, 0, 1))
            : period === 'month'
              ? new Date(Date.UTC(startDate.getUTCFullYear(), startDate.getUTCMonth() + 1, 1))
              : new Date(startDate.getTime() + (period === 'week' ? 7 : 1) * 86_400_000)
          const sourceRows = isAdminTraffic ? data.adminUsage : data.usage
          const userId = isAdminTraffic && query.get('user_id') ? Number(query.get('user_id')) : undefined
          const apiKeyId = query.get('api_key_id') ? Number(query.get('api_key_id')) : undefined
          const matchedRows = sourceRows
            .filter(row => (!userId || row.user_id === userId) && (!apiKeyId || row.api_key_id === apiKeyId))
            .slice(0, 20)
          const items = matchedRows.map((row, idx) => {
            const up = 1280 + (idx % 5) * 640
            const down = 4096 + (idx % 7) * 1536
            return {
              event_id: `evt-preview-${row.id}`,
              user_id: row.user_id,
              api_key_id: row.api_key_id,
              group_id: row.group_id ?? 0,
              request_id: row.request_id || `req-preview-${row.id}`,
              endpoint: row.inbound_endpoint || '/v1/responses',
              method: 'POST',
              started_at: row.created_at,
              finished_at: row.created_at,
              upload_bytes: up,
              download_bytes: down,
              status_code: 200,
              outcome: 'completed',
              request_complete: true,
              measurement_version: 1,
            }
          })
          const trend = Array.from({ length: 6 }, (_, idx) => {
            const bucketDate = new Date(now.getTime() - (5 - idx) * 86_400_000).toISOString().slice(0, 10)
            const up = items.length ? 4200 + idx * 900 : 0
            const down = items.length ? 12800 + idx * 2400 : 0
            return {
              bucket: bucketDate,
              upload_bytes: up,
              download_bytes: down,
              total_bytes: up + down,
              requests: items.length ? 12 + idx * 3 : 0,
            }
          })
          const totalUp = trend.reduce((sum, p) => sum + p.upload_bytes, 0)
          const totalDown = trend.reduce((sum, p) => sum + p.download_bytes, 0)
          const totalReqs = trend.reduce((sum, p) => sum + p.requests, 0)
          const report: TrafficReport = {
            upload_bytes: totalUp,
            download_bytes: totalDown,
            total_bytes: totalUp + totalDown,
            requests: totalReqs,
            items,
            trend,
            has_more: false,
            page: 1,
            page_size: integer(query.get('page_size'), 20, 100),
            period,
            start: startDate.toISOString(),
            end: endDate.toISOString(),
            timezone: 'UTC',
            recorded_since: new Date(now.getTime() - 30 * 86_400_000).toISOString(),
            measurement_version: 1,
          }
          return report
        }
        const buildDemoOpsErrors = (): OpsErrorDetail[] => [
          {
            id: 8801,
            created_at: new Date(now.getTime() - 2 * 60_000).toISOString(),
            phase: 'upstream',
            type: 'upstream_http',
            error_owner: 'provider',
            error_source: 'upstream_http',
            severity: 'P1',
            status_code: 503,
            upstream_status_code: 529,
            platform: 'anthropic',
            model: 'claude-sonnet-4-5',
            requested_model: 'claude-sonnet-4-5',
            upstream_model: 'claude-sonnet-4-5-20250929',
            resolved: false,
            client_request_id: 'cli_20261204_session_8801_alpha',
            request_id: 'req_550e8400e29b41d4a716446655448801',
            upstream_request_id: '202612040343110636313488268d9d6hBPJEqUy',
            duration_ms: 1840,
            provider_error_code: 'overloaded_error',
            network_error_type: null,
            message: 'Upstream provider returned 529 overloaded_error',
            error_body: JSON.stringify({ error: { type: 'overloaded_error', message: 'Overloaded' } }),
            upstream_error_message: 'Overloaded',
            upstream_error_detail: JSON.stringify({ type: 'error', error: { type: 'overloaded_error', message: 'Overloaded' } }),
            upstream_errors: '[]',
            user_id: 910002,
            user_email: 'member-02@example.test',
            api_key_id: 1,
            api_key_name: 'preview-key-01',
            api_key_prefix: 'demo-key-01',
            account_id: 920001,
            account_name: '演示账号-Anthropic-01',
            group_id: 1,
            group_name: 'Claude 演示分组',
            client_ip: '198.51.100.21',
            request_path: '/v1/messages',
            inbound_endpoint: '/v1/messages',
            upstream_endpoint: '/v1/messages',
            stream: true,
            request_type: 2,
            user_agent: 'demo-cli/2.1',
            is_business_limited: false,
            request_headers: { 'x-request-id': 'req_550e8400e29b41d4a716446655448801', 'content-type': 'application/json' },
            upstream_request_headers: { 'x-request-id': 'gw_out_8801', 'anthropic-version': '2023-06-01' },
            upstream_response_headers: { 'x-oneapi-request-id': '202612040343110636313488268d9d6hBPJEqUy', 'content-type': 'application/json' },
          },
          {
            id: 8802,
            created_at: new Date(now.getTime() - 9 * 60_000).toISOString(),
            phase: 'upstream',
            type: 'rate_limit',
            error_owner: 'provider',
            error_source: 'upstream_http',
            severity: 'P2',
            status_code: 429,
            upstream_status_code: 429,
            platform: 'openai',
            model: 'gpt-5',
            requested_model: 'gpt-5',
            upstream_model: 'gpt-5',
            resolved: false,
            client_request_id: '',
            request_id: 'req_demo_429_8802',
            upstream_request_id: 'demo-upstream-beta-8802',
            duration_ms: 465,
            provider_error_code: 'rate_limit_exceeded',
            network_error_type: null,
            message: 'Rate limit reached for gpt-5 on tokens per min',
            error_body: JSON.stringify({ error: { type: 'rate_limit_error', message: 'Rate limit reached' } }),
            upstream_error_message: 'Rate limit reached for gpt-5',
            upstream_error_detail: '',
            upstream_errors: '[]',
            user_id: 910003,
            user_email: 'member-03@example.test',
            api_key_id: 2,
            api_key_name: 'preview-key-02',
            account_id: 920002,
            account_name: '演示账号-OpenAI-02',
            group_id: 2,
            group_name: 'OpenAI 演示分组',
            client_ip: '198.51.100.34',
            request_path: '/v1/responses',
            inbound_endpoint: '/v1/responses',
            upstream_endpoint: '/v1/responses',
            stream: true,
            request_type: 2,
            user_agent: 'demo-sdk/1.4',
            is_business_limited: false,
            upstream_response_headers: { 'x-request-id': 'req_019a2f8c7b6d5e4f3a2b1c0d' },
          },
          {
            id: 8803,
            created_at: new Date(now.getTime() - 18 * 60_000).toISOString(),
            phase: 'request',
            type: 'client_disconnected',
            error_owner: 'client',
            error_source: 'client_request',
            severity: 'P3',
            status_code: 499,
            upstream_status_code: null,
            duration_ms: 14250,
            provider_error_code: null,
            network_error_type: 'client_canceled',
            platform: 'gemini',
            model: 'gemini-2.5-pro',
            requested_model: 'gemini-2.5-pro',
            upstream_model: 'gemini-2.5-pro',
            resolved: false,
            client_request_id: 'cli_only_demo_8803_xyz',
            request_id: '',
            upstream_request_id: '',
            message: 'context canceled',
            error_body: '',
            upstream_error_message: '',
            upstream_error_detail: '',
            upstream_errors: '[]',
            user_id: 910004,
            user_email: 'member-04@example.test',
            api_key_id: 3,
            api_key_name: 'preview-key-03',
            account_id: null,
            account_name: '',
            group_id: 3,
            group_name: 'Gemini 演示分组',
            client_ip: '198.51.100.47',
            request_path: '/v1/chat/completions',
            inbound_endpoint: '/v1/chat/completions',
            upstream_endpoint: '',
            stream: true,
            request_type: 2,
            user_agent: 'demo-client/0.9',
            is_business_limited: false,
          },
        ]
        if (path === '/api/v1/admin/ops/settings/metric-thresholds') {
          return {
            sla_percent_min: 99,
            ttft_p99_ms_max: 2500,
            request_error_rate_percent_max: 5,
            upstream_error_rate_percent_max: 5,
          }
        }
        if (path === '/api/v1/admin/ops/advanced-settings') {
          return {
            data_retention: {
              cleanup_enabled: true,
              cleanup_schedule: '0 3 * * *',
              error_log_retention_days: 30,
              minute_metrics_retention_days: 7,
              hourly_metrics_retention_days: 30,
            },
            aggregation: { aggregation_enabled: true },
            openai_account_quota_auto_pause: { default_threshold_5h: 0, default_threshold_7d: 0 },
            ignore_count_tokens_errors: false,
            ignore_context_canceled: false,
            ignore_no_available_accounts: false,
            ignore_invalid_api_key_errors: false,
            ignore_insufficient_balance_errors: false,
            display_openai_token_stats: false,
            display_alert_events: true,
            auto_refresh_enabled: false,
            auto_refresh_interval_seconds: 30,
          }
        }
        if (path.startsWith('/api/v1/admin/ops/dashboard/')) {
          const endIso = now.toISOString()
          const startIso = new Date(now.getTime() - 3600_000).toISOString()
          const overview = {
            start_time: startIso,
            end_time: endIso,
            platform: query.get('platform') || '',
            group_id: query.get('group_id') ? Number(query.get('group_id')) : null,
            health_score: 99.2,
            system_metrics: {
              id: 1,
              created_at: endIso,
              window_minutes: 5,
              cpu_usage_percent: 18.4,
              memory_used_mb: 640,
              memory_total_mb: 4096,
              memory_usage_percent: 15.6,
              db_ok: true,
              redis_ok: true,
              db_max_open_conns: 50,
              redis_pool_size: 64,
              redis_conn_total: 12,
              redis_conn_idle: 10,
              db_conn_active: 3,
              db_conn_idle: 8,
              db_conn_waiting: 0,
              goroutine_count: 142,
              concurrency_queue_depth: 0,
              account_switch_count: 2,
            },
            job_heartbeats: [],
            success_count: 1420,
            error_count_total: 3,
            business_limited_count: 1,
            error_count_sla: 2,
            request_count_total: 1423,
            request_count_sla: 1422,
            token_consumed: 284600,
            sla: 99.86,
            error_rate: 0.21,
            upstream_error_rate: 0.14,
            upstream_error_count_excl_429_529: 2,
            upstream_429_count: 1,
            upstream_529_count: 0,
            qps: { current: 1.8, peak: 4.2, avg: 1.5 },
            tps: { current: 820, peak: 1940, avg: 680 },
            duration: { p50_ms: 420, p90_ms: 980, p95_ms: 1240, p99_ms: 1850, avg_ms: 510, max_ms: 2300 },
            ttft: { p50_ms: 210, p90_ms: 480, p95_ms: 620, p99_ms: 910, avg_ms: 260, max_ms: 1120 },
          }
          const throughputTrend = {
            bucket: '15m',
            points: [
              { bucket_start: new Date(now.getTime() - 45 * 60_000).toISOString(), request_count: 340, token_consumed: 68000, switch_count: 0, qps: 1.4, tps: 620 },
              { bucket_start: new Date(now.getTime() - 30 * 60_000).toISOString(), request_count: 375, token_consumed: 75400, switch_count: 1, qps: 1.6, tps: 710 },
              { bucket_start: new Date(now.getTime() - 15 * 60_000).toISOString(), request_count: 360, token_consumed: 71200, switch_count: 1, qps: 1.7, tps: 760 },
              { bucket_start: endIso, request_count: 348, token_consumed: 70000, switch_count: 0, qps: 1.8, tps: 820 },
            ],
            by_platform: [
              { platform: 'anthropic', request_count: 820, token_consumed: 164000 },
              { platform: 'openai', request_count: 450, token_consumed: 91600 },
              { platform: 'gemini', request_count: 153, token_consumed: 29000 },
            ],
            top_groups: [
              { group_id: 1, group_name: 'Claude 混合号池', request_count: 820, token_consumed: 164000 },
              { group_id: 2, group_name: 'OpenAI 演示分组', request_count: 450, token_consumed: 91600 },
            ],
          }
          const errorTrend = {
            bucket: '15m',
            points: [
              { bucket_start: new Date(now.getTime() - 45 * 60_000).toISOString(), error_count_total: 1, business_limited_count: 0, error_count_sla: 1, upstream_error_count_excl_429_529: 1, upstream_429_count: 0, upstream_529_count: 0 },
              { bucket_start: new Date(now.getTime() - 30 * 60_000).toISOString(), error_count_total: 1, business_limited_count: 1, error_count_sla: 0, upstream_error_count_excl_429_529: 0, upstream_429_count: 1, upstream_529_count: 0 },
              { bucket_start: new Date(now.getTime() - 15 * 60_000).toISOString(), error_count_total: 0, business_limited_count: 0, error_count_sla: 0, upstream_error_count_excl_429_529: 0, upstream_429_count: 0, upstream_529_count: 0 },
              { bucket_start: endIso, error_count_total: 1, business_limited_count: 0, error_count_sla: 1, upstream_error_count_excl_429_529: 1, upstream_429_count: 0, upstream_529_count: 0 },
            ],
          }
          if (path === '/api/v1/admin/ops/dashboard/overview') return overview
          if (path === '/api/v1/admin/ops/dashboard/throughput-trend') return throughputTrend
          if (path === '/api/v1/admin/ops/dashboard/error-trend') return errorTrend
          if (path === '/api/v1/admin/ops/dashboard/snapshot-v2') {
            return { generated_at: endIso, overview, throughput_trend: throughputTrend, error_trend: errorTrend }
          }
          if (path === '/api/v1/admin/ops/dashboard/latency-histogram') {
            return {
              start_time: startIso,
              end_time: endIso,
              platform: query.get('platform') || '',
              group_id: query.get('group_id') ? Number(query.get('group_id')) : null,
              total_requests: 1423,
              buckets: [
                { range: '0-200ms', count: 310 },
                { range: '200-500ms', count: 680 },
                { range: '500-1000ms', count: 320 },
                { range: '1000-2000ms', count: 95 },
                { range: '2000ms+', count: 18 },
              ],
            }
          }
          if (path === '/api/v1/admin/ops/dashboard/error-distribution') {
            return {
              total: 3,
              items: [
                { status_code: 502, total: 2, sla: 2, business_limited: 0 },
                { status_code: 429, total: 1, sla: 0, business_limited: 1 },
              ],
            }
          }
          if (path === '/api/v1/admin/ops/dashboard/openai-token-stats') {
            return { time_range: '1h', start_time: startIso, end_time: endIso, items: [], total: 0, page: 1, page_size: 10 }
          }
        }
        if (path === '/api/v1/admin/ops/concurrency') {
          return { enabled: true, platform: {}, group: {}, account: {}, timestamp: now.toISOString() }
        }
        if (path === '/api/v1/admin/ops/user-concurrency') {
          return { enabled: true, user: {}, timestamp: now.toISOString() }
        }
        if (path === '/api/v1/admin/ops/account-availability') {
          return { enabled: true, platform: {}, group: {}, account: {}, timestamp: now.toISOString() }
        }
        if (path === '/api/v1/admin/ops/realtime-traffic') {
          return { enabled: false, summary: null, timestamp: now.toISOString() }
        }
        if (path === '/api/v1/admin/ops/alert-events') return []
        if (path === '/api/v1/admin/ops/alert-rules') return []
        if (path === '/api/v1/admin/ops/system-logs') return page([], query)
        if (path === '/api/v1/admin/ops/system-logs/health') {
          return { queue_depth: 0, queue_capacity: 1024, dropped_count: 0, write_failed_count: 0, written_count: 128, avg_write_delay_ms: 1.2 }
        }
        if (path === '/api/v1/admin/ops/runtime/logging') {
          return { level: 'info', persist_access_logs: false, enable_sampling: false, sampling_initial: 100, sampling_thereafter: 100, caller: false, stacktrace_level: 'error', retention_days: 7 }
        }
        if (path === '/api/v1/admin/ops/runtime/alert') {
          return { evaluation_interval_seconds: 60, distributed_lock: { enabled: true, key: 'ops:alert:lock', ttl_seconds: 30 }, silencing: { enabled: false, global_until_rfc3339: '', global_reason: '', entries: [] }, thresholds: { sla_percent_min: 99 } }
        }
        if (path === '/api/v1/admin/ops/email-notification/config') {
          return {
            alert: { enabled: false, recipients: [], min_severity: 'critical', rate_limit_per_hour: 10, batching_window_seconds: 60, include_resolved_alerts: false },
            report: { enabled: false, recipients: [], daily_summary_enabled: false, daily_summary_schedule: '0 9 * * *', weekly_summary_enabled: false, weekly_summary_schedule: '0 9 * * 1', error_digest_enabled: false, error_digest_schedule: '0 * * * *', error_digest_min_count: 5, account_health_enabled: false, account_health_schedule: '0 9 * * *', account_health_error_rate_threshold: 5 },
          }
        }
        if (path === '/api/v1/admin/ops/requests') {
          const allErrors = buildDemoOpsErrors()
          return page(
            allErrors.map((row) => ({
              kind: 'error' as const,
              created_at: row.created_at,
              request_id: row.request_id,
              platform: row.platform,
              model: row.model,
              duration_ms: row.upstream_latency_ms ?? 320,
              first_token_ms: null,
              status_code: row.status_code,
              error_id: row.id,
              phase: row.phase,
              severity: row.severity,
              message: row.message,
              user_id: row.user_id,
              api_key_id: row.api_key_id,
              account_id: row.account_id,
              group_id: row.group_id,
              stream: row.stream,
            })),
            query,
          )
        }
        if (path === '/api/v1/admin/ops/errors' || path === '/api/v1/admin/ops/request-errors' || path === '/api/v1/admin/ops/upstream-errors') {
          const allErrors = buildDemoOpsErrors()
          const qText = (query.get('q') || '').trim().toLowerCase()
          const clientReqFilter = (query.get('client_request_id') || '').trim().toLowerCase()
          const upstreamReqFilter = (query.get('upstream_request_id') || '').trim().toLowerCase()
          const filtered = allErrors.filter((row) => {
            if (clientReqFilter && !String(row.client_request_id || '').toLowerCase().includes(clientReqFilter)) {
              return false
            }
            if (upstreamReqFilter && !String(row.upstream_request_id || '').toLowerCase().includes(upstreamReqFilter)) {
              return false
            }
            if (qText) {
              return [row.request_id, row.client_request_id, row.upstream_request_id, row.message, row.model]
                .some((field) => String(field || '').toLowerCase().includes(qText))
            }
            return true
          })
          return page(filtered, query)
        }
        const opsErrorUpstreamMatch = path.match(/^\/api\/v1\/admin\/ops\/request-errors\/(\d+)\/upstream-errors$/)
        if (opsErrorUpstreamMatch) {
          const id = Number(opsErrorUpstreamMatch[1])
          const matched = buildDemoOpsErrors().find((row) => row.id === id)
          if (!matched || !matched.upstream_request_id) return page([], query)
          return page(
            [
              {
                ...matched,
                id: id * 10 + 1,
                phase: 'upstream',
                status_code: matched.upstream_status_code ?? matched.status_code,
              },
            ],
            query
          )
        }
        const opsErrorDetailMatch = path.match(/^\/api\/v1\/admin\/ops\/(?:errors|request-errors|upstream-errors)\/(\d+)$/)
        if (opsErrorDetailMatch) {
          const id = Number(opsErrorDetailMatch[1])
          const matched = buildDemoOpsErrors().find((row) => row.id === id)
          if (!matched) throw new PreviewError(404, '本地演示错误记录不存在')
          return matched
        }
        if (path === '/api/v1/groups/available') return data.groups
        if (path === '/api/v1/groups/rates') return {}
        if (path === '/api/v1/user/platform-quotas') return { platform_quotas: [] }
        if (['/api/v1/announcements', '/api/v1/user/custom-endpoints'].includes(path)) return []
        if (path === '/api/v1/channel-monitors') return { items: data.monitorViews }
        if (path === '/api/v1/vendor-status') {
          const checkedAt = now.toISOString()
          const vendors = VENDOR_STATUS_CATALOG.map((item) => {
            if (item.probe_mode === 'link_only') {
              return { ...item, platforms: [...item.platforms] }
            }
            if (item.id === 'anthropic') {
              return {
                ...item,
                platforms: [...item.platforms],
                status: 'degraded' as const,
                status_description: 'Minor Service Outage',
                incident_title: 'Elevated error rates on Claude API (preview fixture)',
                incident_url: 'https://status.claude.com',
                checked_at: checkedAt,
                stale: false,
              }
            }
            return {
              ...item,
              platforms: [...item.platforms],
              status: 'operational' as const,
              status_description: 'All Systems Operational',
              checked_at: checkedAt,
              stale: false,
            }
          })
          const snapshot: VendorStatusSnapshot = {
            updated_at: checkedAt,
            stale: false,
            refreshing: false,
            active_incident_count: vendors.filter((v) => v.status === 'degraded' || v.status === 'outage').length,
            vendors,
          }
          return snapshot
        }
        const monitorDetail = path.match(/^\/api\/v1\/channel-monitors\/(\d+)\/status$/)
        if (monitorDetail) {
          const detail = data.monitorDetails[Number(monitorDetail[1])]
          if (!detail) throw new PreviewError(404, '本地演示监控项不存在')
          return detail
        }
        if (path === '/api/v1/channel-monitor-v2/dimensions') return data.monitorDimensions
        if (path === '/api/v1/channel-monitor-v2/snapshot') {
          const rows = selectedMonitorRows(query)
          if (rows.length === 1) return { ...data.monitorSnapshot, metrics: rows[0].metrics, health: rows[0].health, trend: rows[0].buckets }
          return data.monitorSnapshot
        }
        if (path === '/api/v1/channel-monitor-v2/matrix') {
          return { coverage: data.monitorCoverage, group_by: query.get('group_by') || 'platform_group', items: selectedMonitorRows(query) }
        }
        if (path === '/api/v1/channel-monitor-v2/quality-events') {
          return { group_id: Number(query.get('group_id')), events: qualityDemoEvents }
        }
        const qualityArtwork = path.match(/^\/api\/v1\/channel-monitor-v2\/quality-events\/(\d+)\/artwork$/)
        if (qualityArtwork) {
          return { id: Number(qualityArtwork[1]), group_id: Number(query.get('group_id')), response_text: qualityDemoArtwork }
        }
        if (path === '/api/v1/channel-monitor-v2/models') {
          const platforms = query.getAll('platform'), models = query.getAll('model')
          return { coverage: data.monitorCoverage, items: data.monitorModels.filter(item =>
            (!platforms.length || platforms.includes(item.platform)) && (!models.length || models.includes(item.model))) }
        }
        if (path === '/api/v1/channel-monitor-v2/errors') return { coverage: data.monitorCoverage, items: [
          { category: 'rate_or_capacity', count: 184, rate: 0.054, details: [{ platform: 'grok', model: 'grok-4', status_code: 429, message: '本地演示：上游容量不足', count: 151 }] },
          { category: 'timeout', count: 42, rate: 0.012, details: [{ platform: 'gemini', model: 'gemini-2.5-pro', status_code: 504, message: '本地演示：响应较慢', count: 42 }] },
          { category: 'client_cancelled', count: 18, rate: 0.005, ignored: true },
        ] }
        if (path === '/api/v1/channel-monitor-v2/users') return { coverage: data.monitorCoverage, items: [
          { user_id: data.user.id, rank: 1, email: data.user.email, username: data.user.username, display_label: '我（本地演示）', is_self: true, can_drilldown: true, metrics: data.monitorSnapshot.metrics },
          { rank: 2, display_label: '匿名演示用户', is_self: false, can_drilldown: false, metrics: { ...data.monitorSnapshot.metrics, request_count: 680, success_requests: 648, error_requests: 32 } },
        ] }
        if (path === '/api/v1/channels/available') return data.availableChannels
        if (path === '/api/v1/model-plaza' || path === '/api/v1/admin/model-plaza') return data.modelPlaza
        if (path === '/api/v1/payment/config') return data.paymentConfig
        if (path === '/api/v1/payment/plans') return data.paymentPlans
        if (path === '/api/v1/payment/checkout-info') return data.checkoutInfo
        if (path === '/api/v1/payment/limits') return { methods: data.checkoutInfo.methods, global_min: data.checkoutInfo.global_min, global_max: data.checkoutInfo.global_max }
        // On-chain deposit preview: three networks, the two mainnet coins the
        // channel now accepts (ETH on Ethereum, BNB on BSC) and the stablecoins
        // that were already there. Polygon deliberately has no native coin yet.
        //
        // The real handlers answer `{"data": ...}` with no `code` field, so the
        // frontend's `data.data` read survives the response interceptor. The
        // preview envelope adds `data` here to reproduce exactly that shape.
        //
        // Pricing mirrors the current backend contract: the rate lives on each
        // asset, a native coin is market-priced (rate null, display-only quote)
        // and there is no response-wide rate any more.
        if (path === '/api/v1/crypto/deposit-info') {
          const base = demoCryptoConfig.credit_rate_mode === 'okx_c2c' ? 6.617 : demoCryptoConfig.credit_multiplier
          const effectiveRate = Number((base * (1 + (demoCryptoConfig.credit_bonus_percent ?? 0) / 100)).toFixed(5))
          const stable = { market_priced: false, rate: effectiveRate }
          const rateUpdatedAt = new Date(Math.max(now.getTime(), Date.now()) - 2 * 60_000).toISOString()
          const sharedCfg = demoCryptoConfig.shared_address
          const sharedChains = Object.entries(sharedCfg?.chains ?? {})
            .filter(([, e]) => e.enabled && e.receive_address && e.tokens.length > 0)
            .map(([chain, e]) => ({ chain, tokens: [...e.tokens], confirmations: sharedMeta[chain]?.conf ?? 5, eta_seconds: sharedMeta[chain]?.eta ?? 45 }))
          const sharedActive = Boolean(sharedCfg?.enabled && sharedChains.length > 0), hdActive = Boolean(demoCryptoConfig.enabled)
          return { data: {
            enabled: hdActive || sharedActive, hd_enabled: hdActive,
            chains: hdActive ? [
              { chain: 'ethereum', address: demoDepositAddress, tokens: ['USDT', 'USDC', 'ETH'], assets: [{ symbol: 'ETH', native: true, market_priced: true, rate: null, reference_price_usd: '3210.12' }, { symbol: 'USDT', native: false, ...stable }, { symbol: 'USDC', native: false, ...stable }] },
              { chain: 'bsc', address: demoDepositAddress, tokens: ['USDT', 'USDC', 'BNB'], assets: [{ symbol: 'BNB', native: true, market_priced: true, rate: null, reference_price_usd: '640.5' }, { symbol: 'USDT', native: false, ...stable }, { symbol: 'USDC', native: false, ...stable }] },
              { chain: 'polygon', address: demoDepositAddress, tokens: ['USDT', 'USDC'], assets: [{ symbol: 'USDT', native: false, ...stable }, { symbol: 'USDC', native: false, ...stable }] }
            ] : [],
            shared_address: {
              enabled: sharedActive, min_amount: sharedCfg?.min_amount ?? 10, max_amount: sharedCfg?.max_amount ?? 5000,
              order_ttl_minutes: sharedCfg?.order_ttl_minutes ?? 15, amount_step: sharedCfg?.amount_step ?? '0.01',
              max_active_orders_per_user: sharedCfg?.max_active_orders_per_user ?? 1, rate_source: demoCryptoConfig.credit_rate_mode ?? 'okx_c2c',
              rate: effectiveRate, bonus_percent: demoCryptoConfig.credit_bonus_percent ?? 0, rate_updated_at: rateUpdatedAt, chains: sharedChains,
            },
            min_amount: demoCryptoConfig.credit_min_amount, max_amount: demoCryptoConfig.credit_max_amount,
            rate_source: demoCryptoConfig.credit_rate_mode ?? 'okx_c2c', rate_updated_at: rateUpdatedAt, bonus_percent: demoCryptoConfig.credit_bonus_percent ?? 0
          } }
        }
        if (path === '/api/v1/crypto/shared-orders/active') {
          expireDemoSharedOrders()
          return { data: { orders: demoSharedOrders.filter(o => o.user_id === data.user.id && (o.status === 'pending' || o.status === 'confirming')).map(toUserSharedOrder), server_time: new Date().toISOString() } }
        }
        if (path === '/api/v1/crypto/shared-orders') {
          expireDemoSharedOrders()
          const st = (query.get('status') || '').trim(), limit = integer(query.get('limit'), 20, 100), offset = Math.max(0, Number(query.get('offset') || 0) || 0)
          const mine = demoSharedOrders.filter(o => o.user_id === data.user.id && (!st || o.status === st))
          return { data: { items: mine.slice(offset, offset + limit).map(toUserSharedOrder), total: mine.length, server_time: new Date().toISOString() } }
        }
        const userSharedOrderMatch = path.match(/^\/api\/v1\/crypto\/shared-orders\/(\d+)$/)
        if (userSharedOrderMatch) {
          expireDemoSharedOrders()
          const found = demoSharedOrders.find(o => o.id === Number(userSharedOrderMatch[1]) && o.user_id === data.user.id)
          if (!found) throw new PreviewError(404, '本地演示共享订单不存在')
          return { data: toUserSharedOrder(found) }
        }
        if (path === '/api/v1/crypto/deposit-history') {
          const hash = (seed: string) => '0x' + seed.repeat(64).slice(0, 64)
          return { data: [
            // 0.5 ETH at the quoted $3210.12, credited at the settlement
            // multiplier: (0.5 × 3210.12) × 6.7 = 10753.902.
            { chain: 'ethereum', tx_hash: hash('a1'), token: 'ETH', amount: '0.5', status: 'credited',
              credited: 10753.902, credited_known: true, created_at: new Date(Date.now() - 8 * 60_000).toISOString() },
            { chain: 'bsc', tx_hash: hash('b2'), token: 'BNB', amount: '1.25', status: 'pending',
              credited: 0, credited_known: true, confirmations: 1, required_confirmations: 3, block_number: 49_812_004,
              created_at: new Date(Date.now() - 2 * 60_000).toISOString() },
            { chain: 'ethereum', tx_hash: hash('c3'), token: 'USDT', amount: '100', status: 'credited',
              credited: 670, credited_known: true, created_at: new Date(Date.now() - 55 * 60_000).toISOString() }
          ] }
        }
        if (path === '/api/v1/crypto/deposit-network-status') {
          const baseMs = Math.max(now.getTime(), Date.now())
          const observedAt = new Date(baseMs - 30_000).toISOString()
          const expiresAt = new Date(baseMs + 5 * 60_000).toISOString()
          const networks: DepositNetworkStatus[] = [
            {
              chain: 'ethereum',
              status: 'available',
              observed_at: observedAt,
              expires_at: expiresAt,
              eta_seconds: 90,
              backlog_seconds: 12,
              required_confirmations: 12,
            },
            {
              chain: 'bsc',
              status: 'available',
              observed_at: observedAt,
              expires_at: expiresAt,
              eta_seconds: 35,
              backlog_seconds: 3,
              required_confirmations: 3,
            },
            {
              chain: 'polygon',
              status: 'slow',
              observed_at: observedAt,
              expires_at: expiresAt,
              eta_seconds: 180,
              backlog_seconds: 48,
              required_confirmations: 30,
            },
          ]
          return { data: { networks } }
        }
        if (path === '/api/v1/payment/orders/my') {
          const status = query.get('status')
          const orders = data.paymentOrders
            .filter(order => order.user_id === data.user.id && (!status || order.status === status))
            .sort((a, b) => b.id - a.id)
          return page(orders, query)
        }
        if (path === '/api/v1/payment/orders/refund-eligible-providers') return { provider_instance_ids: ['local-demo-alipay', 'local-demo-wxpay'] }
        if (path === '/api/v1/payment/invoices/options') {
          const userRates: Record<string, number> = {}
          for (const [k, v] of Object.entries(demoInvoiceRates)) {
            userRates[k] = v + demoInvoiceConfig.invoice_fee_surcharge_percent
          }
          return {
            enabled: demoInvoiceConfig.invoice_enabled,
            upstream_rates: demoInvoiceRates,
            user_rates: userRates,
            tax_rates: demoInvoiceTaxRates,
            surcharge_percent: demoInvoiceConfig.invoice_fee_surcharge_percent,
            cny_to_balance_rate: demoInvoiceConfig.invoice_cny_to_balance_rate,
            default_item: demoInvoiceConfig.invoice_default_item,
            min_amount_cny: demoInvoiceConfig.invoice_min_amount_cny,
            processing_days: '2–3 个工作日',
            available_balance: data.user.balance,
            user_balance: data.user.balance,
            unsettled_balance: 0,
          }
        }
        if (path === '/api/v1/payment/invoices') {
          const st = (query.get('status') || '').toUpperCase()
          const mine = demoInvoices.filter(item => Number(item.user_id) === data.user.id && (!st || (st === 'PROCESSING' ? ['SUBMITTING', 'QUEUED', 'UNKNOWN', 'PENDING'].includes(String(item.status)) : String(item.status) === st)))
          return page(copy(mine), query)
        }
        const myInvDetail = path.match(/^\/api\/v1\/payment\/invoices\/(\d+)$/)
        if (myInvDetail) {
          const found = demoInvoices.find(i => Number(i.id) === Number(myInvDetail[1]) && Number(i.user_id) === data.user.id)
          if (!found) throw new PreviewError(404, '本地演示发票记录不存在')
          return copy(found)
        }
        const paymentOrder = path.match(/^\/api\/v1\/payment\/orders\/(\d+)$/)
        if (paymentOrder) return findUserOrder(Number(paymentOrder[1]))
        if (path === '/api/v1/subscriptions') return data.subscriptions
        if (path === '/api/v1/subscriptions/active') return data.subscriptions.filter(item => item.status === 'active')
        if (path === '/api/v1/subscriptions/progress') return data.subscriptionProgress
        const subscriptionProgress = path.match(/^\/api\/v1\/subscriptions\/(\d+)\/progress$/)
        if (subscriptionProgress) {
          const progress = data.subscriptionProgress.find(item => item.id === Number(subscriptionProgress[1]))
          if (!progress) throw new PreviewError(404, '本地演示订阅不存在')
          return progress
        }
        if (path === '/api/v1/subscriptions/summary') {
          const active = data.subscriptions.filter(item => item.status === 'active')
          return { active_count: active.length, subscriptions: active.map(item => ({
            id: item.id, group_name: item.group?.name ?? `#${item.group_id}`, status: item.status,
            daily_progress: item.group?.daily_limit_usd ? item.daily_usage_usd / item.group.daily_limit_usd * 100 : null,
            weekly_progress: item.group?.weekly_limit_usd ? item.weekly_usage_usd / item.group.weekly_limit_usd * 100 : null,
            monthly_progress: item.group?.monthly_limit_usd ? item.monthly_usage_usd / item.group.monthly_limit_usd * 100 : null,
            expires_at: item.expires_at, days_remaining: item.expires_at ? Math.ceil((Date.parse(item.expires_at) - now.getTime()) / 86_400_000) : null,
          })) }
        }
        if (path === '/api/v1/redeem/history') {
          const rawType = query.get('type')?.trim() ?? ''
          if (rawType && !ALLOWED_REDEEM_HISTORY_TYPES.has(rawType)) {
            throw new PreviewError(400, 'Invalid type')
          }
          const filtered = data.redeemHistory
            .filter(item => !rawType || item.type === rawType)
            .map(enrichRedeemHistoryItem)
          return query.has('page') || query.has('page_size') ? page(filtered, query) : filtered
        }
        if (path === '/api/v1/user/aff') {
          return {
            ...data.affiliateDetail,
            effective_rebate_rate_percent: subsiteMock.getEffectiveAffiliateRate(),
          }
        }
        if (path === '/api/v1/user/totp/status') return { enabled: false, enabled_at: null, feature_enabled: false }
        if (path === '/api/v1/user/totp/verification-method') return { method: 'password' }
        if (path === '/api/v1/user/passkeys') return []
        if (path === '/api/v1/user/bark') return { data: { ...demoBarkSettings } }
        if (path === '/api/v1/user/notify-channels') {
          const channels = []
          if (settings.feishu_notify_enabled !== false) channels.push({ ...demoNotifyChannels.feishu })
          if (settings.wecom_notify_enabled !== false) channels.push({ ...demoNotifyChannels.wecom })
          return { data: { channels } }
        }
        if (path === '/api/v1/group-watch/subscriptions') {
          return { group_ids: [...demoGroupWatchSubscriptions].sort((a, b) => a - b) }
        }
        if (path === '/api/v1/group-watch/notifications/summary') {
          const unread = demoGroupWatchNotifications.filter(item => !item.read_at).length
          return { total: demoGroupWatchNotifications.length, unread }
        }
        if (path === '/api/v1/group-watch/notifications') {
          const unreadOnly = query.get('unread_only') === '1' || query.get('unread_only') === 'true'
          const items = unreadOnly
            ? demoGroupWatchNotifications.filter(item => !item.read_at)
            : demoGroupWatchNotifications
          return copy(items)
        }
        if (path === '/api/v1/user/security/verification-factors') return verificationFactors()
        if (path === '/api/v1/user/key-rotation-gate') {
          const activeCount = data.keys.filter(key => key.status === 'active').length
          const gate: KeyRotationGateStatus = {
            enabled: false,
            required: false,
            cutoff: '2026-01-01T00:00:00Z',
            active_key_count: activeCount,
            compliant_key_count: activeCount,
            pending_key_count: 0,
            reason: '',
            remediation_path: '/keys',
            risk_ack_enabled: false,
            risk_ack_hours: 24,
          }
          return gate
        }
        if (path === '/api/v1/user/security/summary') {
          const summary: PenaltySummary = {
            enabled: false,
            observe_only: true,
            policy: 'session_block',
            threshold: 5,
            restricted: false,
            states: [],
          }
          return summary
        }
        if (path === '/api/v1/user/security/events') return page([], query)
        if (path === '/api/v1/user/personal-api-key') return copy(demoPersonalApiKey)
        if (path === '/v1/models') {
          const ids = modelsForBearer(headers.authorization)
          return { object: 'list', data: ids.map(id => ({ id, object: 'model', owned_by: 'local-demo' })) }
        }
        if (path === '/v1beta/models') {
          const keyHeader = headers['x-goog-api-key']?.trim()
          const ids = modelsForBearer(keyHeader ? `Bearer ${keyHeader}` : headers.authorization)
          return {
            models: ids.map(id => ({ name: `models/${id}`, displayName: id })),
            data: ids.map(id => ({ id, object: 'model', owned_by: 'local-demo' })),
          }
        }
        const getSealPath = path.match(/^\/api\/v1\/user\/api-keys\/(\d+)\/secret-seal$/)
        if (getSealPath) {
          const id = Number(getSealPath[1])
          const seal = demoSecretSeals.get(id)
          if (!seal) throw new PreviewError(404, '演示密钥未封存密文')
          return copy(seal)
        }
        if (path === '/api/v1/keys/overview') {
          const ids = (query.get('ids') || '')
            .split(',')
            .map(Number)
            .filter((n) => Number.isSafeInteger(n) && n > 0)
          const cutoff = now.getTime() - 24 * 60 * 60 * 1000
          return {
            window_hours: 24,
            items: ids.map((id) => {
              const rows = data.usage.filter(
                (row) => row.api_key_id === id && Date.parse(row.created_at) >= cutoff
              )
              return {
                id,
                requests_24h: rows.length,
                cost_24h: summarize(rows).total_actual_cost,
              }
            }),
          }
        }
        if (path === '/api/v1/keys/concurrency') {
          const snapshot: KeyQueueSnapshot = {
            queue_policy: { max_waiting: 8, timeout_seconds: 30 },
            items: [],
          }
          return snapshot
        }
        if (path === '/api/v1/keys') {
          const items = data.keys.filter(key => {
            const search = query.get('search')?.toLowerCase()
            return (!search || `${key.name} ${key.key_masked}`.toLowerCase().includes(search)) &&
              (!query.get('status') || key.status === query.get('status')) &&
              (!query.get('group_id') || key.group_ids?.includes(Number(query.get('group_id'))))
          })
          return page(sort(items, query, ['id', 'name', 'created_at', 'last_used_at', 'quota_used', 'status', 'group_id', 'current_concurrency', 'expires_at'], 'id'), query)
        }
        if (/^\/api\/v1\/keys\/\d+$/.test(path)) {
          const key = data.keys.find(item => item.id === Number(path.split('/').pop()))
          if (!key) throw new PreviewError(404, '演示密钥不存在')
          return key
        }
        if (path === '/api/v1/usage/errors') return page([], query)
        if (path === '/api/v1/usage/exports') {
          return { items: copy(demoUsageExportJobs.filter(item => item.scope === 'user')) }
        }
        if (path === '/api/v1/usage') {
          const sorted = sort(filteredUsage(query), query,
            ['id', 'created_at', 'model', 'input_tokens', 'output_tokens', 'actual_cost', 'total_cost', 'duration_ms', 'first_token_ms'], 'created_at')
          const rawCursorMode = query.get('cursor_mode')?.trim() || ''
          const rawCursor = query.get('cursor')?.trim() || ''
          let cursorMode = false
          let cursorModeExplicitFalse = false
          if (rawCursorMode !== '') {
            const lower = rawCursorMode.toLowerCase()
            if (lower === 'true' || lower === '1') {
              cursorMode = true
            } else if (lower === 'false' || lower === '0') {
              cursorModeExplicitFalse = true
            } else {
              throw new PreviewError(400, 'Invalid cursor_mode value, use true or false')
            }
          }
          if (rawCursor !== '') {
            if (cursorModeExplicitFalse) throw new PreviewError(400, 'cursor cannot be combined with cursor_mode=false')
            cursorMode = true
          }
          if (!cursorMode) return page(sorted, query)
          const rawPage = query.get('page')?.trim() || ''
          if (rawPage !== '' && rawPage !== '1') {
            throw new PreviewError(400, 'cursor cannot be combined with page')
          }
          const rawInflightOnly = query.get('inflight_only')?.trim().toLowerCase() || ''
          if (rawInflightOnly === 'true' || rawInflightOnly === '1') {
            throw new PreviewError(400, 'cursor cannot be combined with inflight_only')
          }
          const size = integer(query.get('page_size'), 20, 100)
          const startIdx = rawCursor ? sorted.findIndex(item => String(item.id) === rawCursor) + 1 : 0
          if (rawCursor && startIdx === 0) throw new PreviewError(400, 'Invalid cursor')
          const slice = sorted.slice(startIdx, startIdx + size)
          const hasMore = startIdx + size < sorted.length
          return {
            items: slice,
            page_size: size,
            has_more: hasMore,
            ...(hasMore && slice.length > 0 ? { next_cursor: String(slice[slice.length - 1].id) } : {}),
          }
        }
        if (/^\/api\/v1\/usage\/\d+$/.test(path)) {
          const row = data.usage.find(item => item.id === Number(path.split('/').pop()))
          if (!row) throw new PreviewError(404, '演示记录不存在')
          return row
        }
        if (path === '/api/v1/usage/stats') {
          const rows = filteredUsage(query)
          const endpoints = buckets(rows, row => row.inbound_endpoint || '/v1/responses')
            .map(([endpoint, items]) => ({ endpoint, ...chartSummary(items) }))
          return { ...summarize(rows), endpoints, upstream_endpoints: [], endpoint_paths: [] }
        }
        if (path === '/api/v1/usage/dashboard/stats') {
          const timezone = timezoneOf(query)
          const month = data.usage.filter(row => new Date(row.created_at).getTime() >= now.getTime() - 30 * 86_400_000)
          const today = month.filter(row => dateLabel(row.created_at, timezone) === dateLabel(data.now, timezone))
          const todayStats = Object.fromEntries(Object.entries(summarize(today)).filter(([key]) => key.startsWith('total_')).map(([key, value]) => [key.replace('total_', 'today_'), value]))
          const recent = summarize(month.filter(row => new Date(row.created_at).getTime() > now.getTime() - 5 * 60_000))
          const byPlatform = data.groups.map(group => {
            const total = summarize(month.filter(row => row.group_id === group.id))
            const daily = summarize(today.filter(row => row.group_id === group.id))
            return { platform: group.platform, total_requests: total.total_requests,
              total_tokens: total.total_tokens, total_actual_cost: total.total_actual_cost,
              today_requests: daily.total_requests, today_tokens: daily.total_tokens,
              today_actual_cost: daily.total_actual_cost }
          })
          return { ...summarize(month), ...todayStats, total_api_keys: data.keys.length,
            active_api_keys: data.keys.filter(key => key.status === 'active').length,
            rpm: recent.total_requests / 5, tpm: recent.total_tokens / 5, by_platform: byPlatform }
        }
        if (['/api/v1/usage/dashboard/trend', '/api/v1/usage/dashboard/models', '/api/v1/usage/dashboard/snapshot-v2'].includes(path)) return charts(query)
        if (path === '/api/v1/usage/dashboard/ranking') {
          const start = query.get('start_date') || new Date(now.getTime() - 6 * 86_400_000).toISOString().slice(0, 10)
          const end = query.get('end_date') || now.toISOString().slice(0, 10)
          return {
            self_rank: 2,
            start_date: start,
            end_date: end,
            users: [
              { rank: 1, display_label: 'a***e@e***.test', is_self: false, requests: 186, input_tokens: 420_000, output_tokens: 185_000, cache_tokens: 92_000, total_tokens: 697_000, actual_cost: 12.48 },
              { rank: 2, display_label: 'c***w@e***.test', is_self: true, requests: 94, input_tokens: 210_000, output_tokens: 88_000, cache_tokens: 41_000, total_tokens: 339_000, actual_cost: 5.92 },
              { rank: 3, display_label: 'd***v@e***.test', is_self: false, requests: 52, input_tokens: 118_000, output_tokens: 46_000, cache_tokens: 19_000, total_tokens: 183_000, actual_cost: 3.15 },
            ],
          }
        }
        const daily = path.match(/^\/api\/v1\/user\/api-keys\/(\d+)\/usage\/daily$/)
        if (daily) {
          const days = integer(query.get('days'), 30, 90)
          const dailyQuery = new URLSearchParams(query)
          dailyQuery.set('api_key_id', daily[1])
          dailyQuery.set('start_date', new Date(now.getTime() - (days - 1) * 86_400_000).toISOString().slice(0, 10))
          const result = charts(dailyQuery)
          return { ...result, days, items: result.trend.map(row => ({ ...row, cache_write_tokens: row.cache_creation_tokens })) }
        }
        throw new PreviewError(404, '此接口未提供演示数据，不会连接真实后端')
      }
      if (method === 'POST' && path === '/api/v1/auth/oauth/pending/exchange') {
        return { error: 'invitation_required', resolved_email: 'preview@example.test' }
      }
      if (method === 'POST' && path === '/api/v1/__preview/role') {
        if (body.role !== 'admin' && body.role !== 'user') throw new PreviewError(422, '预览身份仅支持 admin 或 user')
        data.user.role = body.role
        data.user.username = body.role === 'admin' ? '本地预览管理员' : '演示用户'
        data.user.email = body.role === 'admin' ? 'admin-preview@example.test' : 'console-preview@example.test'
        return { ...data.user, run_mode: 'standard' }
      }
      if (method === 'POST' && path === '/api/v1/admin/dashboard/users-usage') {
        if (!Array.isArray(body.user_ids) || body.user_ids.length > 100 || body.user_ids.some(id => !Number.isSafeInteger(id))) {
          throw new PreviewError(422, '无效的用户列表')
        }
        const today = dateLabel(data.now, 'UTC')
        return { stats: Object.fromEntries(body.user_ids.map(id => {
          const rows = data.adminUsage.filter(row => row.user_id === id)
          const todayRows = rows.filter(row => dateLabel(row.created_at, 'UTC') === today)
          return [String(id), {
            user_id: id,
            total_actual_cost: summarize(rows).total_actual_cost,
            today_actual_cost: summarize(todayRows).total_actual_cost,
            by_platform: data.adminGroups.map(group => ({
              platform: group.platform,
              total_actual_cost: summarize(rows.filter(row => row.group_id === group.id)).total_actual_cost,
              today_actual_cost: summarize(todayRows.filter(row => row.group_id === group.id)).total_actual_cost,
            })),
          }]
        })) }
      }
      if (method === 'POST' && path === '/api/v1/admin/dashboard/api-keys-usage') {
        if (!Array.isArray(body.api_key_ids) || body.api_key_ids.length > 100 || body.api_key_ids.some(id => !Number.isSafeInteger(id))) {
          throw new PreviewError(422, '无效的密钥列表')
        }
        const today = dateLabel(data.now, 'UTC')
        return { stats: Object.fromEntries(body.api_key_ids.map(id => {
          const rows = data.adminUsage.filter(row => row.api_key_id === id)
          return [String(id), { api_key_id: id, total_actual_cost: summarize(rows).total_actual_cost,
            today_actual_cost: summarize(rows.filter(row => dateLabel(row.created_at, 'UTC') === today)).total_actual_cost }]
        })) }
      }
      if (method === 'POST' && path === '/api/v1/admin/accounts/usage/batch') {
        if (!Array.isArray(body.account_ids) || body.account_ids.some(id => !Number.isSafeInteger(id))) throw new PreviewError(422, '无效的账号列表')
        return { usage: Object.fromEntries(body.account_ids.map(id => [String(id), data.usageByAccount[String(id)] ?? null])), errors: {} }
      }
      if (method === 'POST' && path === '/api/v1/admin/accounts/today-stats/batch') {
        if (!Array.isArray(body.account_ids) || body.account_ids.some(id => !Number.isSafeInteger(id))) throw new PreviewError(422, '无效的账号列表')
        return { stats: Object.fromEntries(body.account_ids.map(id => [String(id), data.todayStatsByAccount[String(id)] ?? { requests: 0, tokens: 0, cost: 0 }])) }
      }
      if (method === 'POST' && path === '/api/v1/admin/accounts/upstream-request-id-header/detect-preview') {
        const baseUrl = typeof body.base_url === 'string' ? body.base_url.trim().toLowerCase() : ''
        if (baseUrl.includes('oneapi') || baseUrl.includes('newapi')) {
          return {
            detected_header: 'X-Oneapi-Request-Id',
            candidates: [
              { header: 'X-Oneapi-Request-Id', source: 'known' },
              { header: 'x-request-id', source: 'known' },
            ],
            status_code: 200,
            found: true,
          }
        }
        return {
          detected_header: 'X-Client-Request-ID',
          candidates: [
            { header: 'X-Client-Request-ID', source: 'known' },
            { header: 'x-request-id', source: 'known' },
          ],
          status_code: 200,
          found: true,
        }
      }
      const adminDetectReqIdMatch = path.match(/^\/api\/v1\/admin\/accounts\/(\d+)\/upstream-request-id-header\/detect$/)
      if (method === 'POST' && adminDetectReqIdMatch) {
        return {
          detected_header: 'X-Client-Request-ID',
          candidates: [
            { header: 'X-Client-Request-ID', source: 'known' },
            { header: 'x-request-id', source: 'known' },
          ],
          status_code: 200,
          found: true,
        }
      }
      if (method === 'POST' && path === '/api/v1/admin/user-attributes/batch') {
        if (!Array.isArray(body.user_ids) || body.user_ids.some(id => !Number.isSafeInteger(id))) throw new PreviewError(422, '无效的用户列表')
        return { attributes: Object.fromEntries(body.user_ids.map(id => [String(id), {}])) }
      }
      if (method === 'POST' && path === '/api/v1/usage/dashboard/api-keys-usage') {
        if (!Array.isArray(body.api_key_ids) || body.api_key_ids.length > 100 || body.api_key_ids.some(id => !Number.isSafeInteger(id))) throw new PreviewError(422, '无效的密钥列表')
        const today = dateLabel(data.now, 'UTC')
        return { stats: Object.fromEntries(body.api_key_ids.map(id => {
          const rows = data.usage.filter(row => row.api_key_id === id)
          return [String(id), { api_key_id: id, total_actual_cost: summarize(rows).total_actual_cost,
            today_actual_cost: summarize(rows.filter(row => dateLabel(row.created_at, 'UTC') === today)).total_actual_cost }]
        })) }
      }
      if (method === 'POST' && path === '/api/v1/admin/crypto/security/operation-intent') return { accepted: true }
      if (method === 'POST' && path === '/api/v1/admin/crypto/security/verify') {
        return { data: { credential: 'local-demo-crypto-grant-credential-32bytes', expires_at: new Date(Date.now() + 5 * 60_000).toISOString(), expires_in: 300 } }
      }
      if (method === 'PUT' && path === '/api/v1/admin/crypto/config') {
        Object.assign(demoCryptoConfig, copy(body))
        return { data: { saved: true, applied: true } }
      }
      const adminSharedMatch = path.match(/^\/api\/v1\/admin\/crypto\/shared-orders\/(\d+)\/(confirm|cancel)$/)
      if (method === 'POST' && adminSharedMatch) {
        const order = demoSharedOrders.find(o => o.id === Number(adminSharedMatch[1]))
        if (!order) throw new PreviewError(404, '本地演示共享订单不存在')
        if (adminSharedMatch[2] === 'cancel') {
          if (order.status !== 'pending') throw new PreviewError(409, '仅待支付订单可以取消')
          order.status = 'cancelled'; order.cancelled_at = new Date().toISOString()
          return { data: copy(order) }
        }
        if (order.status === 'paid') throw new PreviewError(409, '订单已完成入账')
        const txHash = typeof body.tx_hash === 'string' ? body.tx_hash.trim() : ''
        if (!/^0x[0-9a-fA-F]{64}$/.test(txHash)) throw new PreviewError(422, '请输入合法的 0x 交易哈希')
        Object.assign(order, {
          status: 'paid', tx_hash: txHash, log_index: typeof body.log_index === 'number' && Number.isInteger(body.log_index) ? body.log_index : 0,
          manual_confirm_note: typeof body.note === 'string' ? body.note.trim() : '', confirmations: order.required_confirmations || 3, paid_at: new Date().toISOString(),
        })
        if (order.user_id === data.user.id) data.user.balance = Number((data.user.balance + (Number(order.expected_credit) || 0)).toFixed(4))
        return { data: copy(order) }
      }
      if (method === 'POST' && path === '/api/v1/crypto/shared-orders') {
        expireDemoSharedOrders()
        const sharedCfg = demoCryptoConfig.shared_address
        if (!sharedCfg?.enabled) throw new PreviewError(403, '共享地址模式未开启')
        const chain = String(body.chain || '').trim().toLowerCase(), token = String(body.token || '').trim().toUpperCase()
        const chainCfg = sharedCfg.chains?.[chain]
        if (!chainCfg?.enabled || !chainCfg.receive_address || !chainCfg.tokens.includes(token)) throw new PreviewError(422, '所选链路或代币未启用')
        const baseAmount = Number(body.amount)
        if (!Number.isFinite(baseAmount) || baseAmount < sharedCfg.min_amount || baseAmount > sharedCfg.max_amount) throw new PreviewError(422, `充值金额必须在 ${sharedCfg.min_amount} – ${sharedCfg.max_amount} 之间`)
        if (demoSharedOrders.filter(o => o.user_id === data.user.id && (o.status === 'pending' || o.status === 'confirming')).length >= sharedCfg.max_active_orders_per_user) {
          throw new PreviewError(409, '您当前已有进行中的待支付订单，请先完成支付或取消')
        }
        const step = Number(sharedCfg.amount_step) || 0.01, decimals = sharedCfg.amount_step === '0.0001' ? 4 : sharedCfg.amount_step === '0.001' ? 3 : 2
        const used = new Set(demoSharedOrders.filter(o => o.chain === chain && o.token_symbol === token && (o.status === 'pending' || o.status === 'confirming')).map(o => o.payable_amount))
        let payable = (baseAmount + step).toFixed(decimals)
        for (let k = 1; k <= 100; k++) { const c = (baseAmount + step * k).toFixed(decimals); if (!used.has(c)) { payable = c; break } }
        const baseRate = demoCryptoConfig.credit_rate_mode === 'okx_c2c' ? 6.617 : demoCryptoConfig.credit_multiplier
        const bonusPct = demoCryptoConfig.credit_bonus_percent ?? 0, effRate = Number((baseRate * (1 + bonusPct / 100)).toFixed(6))
        const id = nextDemoSharedOrderId++
        const created = makeSharedOrder({
          id, order_no: `CSU${Date.now().toString(16).toUpperCase()}${String(id).padStart(6, '0')}`,
          user_id: data.user.id, user_email: data.user.email, chain, token_symbol: token, receive_address: chainCfg.receive_address,
          base_amount: String(body.amount).trim(), payable_amount: payable, credit_rate: String(effRate), credit_base_rate: String(baseRate),
          credit_bonus_percent: String(bonusPct), credit_rate_source: demoCryptoConfig.credit_rate_mode ?? 'okx_c2c',
          expected_credit: Number((Number(payable) * effRate).toFixed(6)).toString(), status: 'pending',
          expires_at: new Date(Date.now() + sharedCfg.order_ttl_minutes * 60_000).toISOString(), created_at: new Date().toISOString(),
        })
        demoSharedOrders.unshift(created)
        return { data: toUserSharedOrder(created) }
      }
      const userSharedCancel = path.match(/^\/api\/v1\/crypto\/shared-orders\/(\d+)\/cancel$/)
      if (method === 'POST' && userSharedCancel) {
        const order = demoSharedOrders.find(o => o.id === Number(userSharedCancel[1]) && o.user_id === data.user.id)
        if (!order) throw new PreviewError(404, '本地演示共享订单不存在')
        if (order.status !== 'pending') throw new PreviewError(409, '订单已在确认或已结束，无法取消')
        order.status = 'cancelled'; order.cancelled_at = new Date().toISOString()
        return { data: toUserSharedOrder(order) }
      }
      if (method === 'POST' && path === '/api/v1/payment/orders') {
        const amount = body.amount
        const paymentType = body.payment_type
        const orderType = body.order_type
        if (typeof amount !== 'number' || !Number.isFinite(amount) || amount <= 0) throw new PreviewError(422, '演示订单金额必须大于 0')
        if (typeof paymentType !== 'string' || !data.checkoutInfo.methods[paymentType]?.available) throw new PreviewError(422, '演示支付方式不可用')
        if (orderType !== 'balance' && orderType !== 'subscription') throw new PreviewError(422, '无效的演示订单类型')
        const plan = orderType === 'subscription' ? data.paymentPlans.find(item => item.id === body.plan_id) : undefined
        if (orderType === 'subscription' && !plan) throw new PreviewError(422, '本地演示套餐不存在')
        const limits = data.checkoutInfo.methods[paymentType]
        if (amount < limits.single_min || amount > limits.single_max) throw new PreviewError(422, '演示订单金额超出该方式限额')
        const currency = limits.currency || 'CNY'
        const converted = orderType === 'subscription' && currency === 'CNY' ? amount * data.checkoutInfo.subscription_usd_to_cny_rate : amount
        const feeRate = limits.recharge_fee_rate ?? data.checkoutInfo.recharge_fee_rate
        const payAmount = Math.round(converted * (1 + feeRate / 100) * 100) / 100
        const outTradeNo = `LOCAL-DEMO-${now.toISOString().slice(0, 10).replaceAll('-', '')}-${String(nextOrderId)}`
        const order: PaymentOrder = {
          id: nextOrderId++, user_id: data.user.id, amount, pay_amount: payAmount, currency,
          fee_rate: feeRate, payment_type: paymentType, out_trade_no: outTradeNo, status: 'PENDING',
          order_type: orderType, plan_id: plan?.id, created_at: now.toISOString(),
          expires_at: new Date(now.getTime() + 30 * 60_000).toISOString(), refund_amount: 0,
          provider_instance_id: `local-demo-${paymentType}`,
        }
        data.paymentOrders.unshift(order)
        return {
          order_id: order.id,
          amount: order.amount,
          pay_amount: order.pay_amount,
          fee_rate: order.fee_rate,
          currency: order.currency,
          expires_at: order.expires_at,
          payment_type: order.payment_type,
          out_trade_no: order.out_trade_no,
          payment_mode: 'qrcode',
          result_type: 'order_created',
          qr_code: `LOCAL-DEMO-PAYMENT:${order.out_trade_no}`,
          resume_token: `local-demo-resume-${order.id}`,
        }
      }
      const cancelOrder = path.match(/^\/api\/v1\/payment\/orders\/(\d+)\/cancel$/)
      if (method === 'POST' && cancelOrder) {
        const order = findUserOrder(Number(cancelOrder[1]))
        if (order.status !== 'PENDING') throw new PreviewError(409, '只有待支付的本地演示订单可以取消')
        order.status = 'CANCELLED'
        return { message: '本地演示订单已取消' }
      }
      const refundOrder = path.match(/^\/api\/v1\/payment\/orders\/(\d+)\/refund-request$/)
      if (method === 'POST' && refundOrder) {
        const order = findUserOrder(Number(refundOrder[1]))
        if (order.status !== 'COMPLETED') throw new PreviewError(409, '只有已完成的本地演示订单可以申请退款')
        if (typeof body.reason !== 'string' || !body.reason.trim()) throw new PreviewError(422, '请输入本地演示退款原因')
        order.status = 'REFUND_REQUESTED'
        order.refund_request_reason = body.reason.trim()
        order.refund_requested_at = now.toISOString()
        return order
      }
      if (method === 'POST' && path === '/api/v1/payment/orders/verify') return orderByTradeNo(body.out_trade_no)
      if (method === 'POST' && path === '/api/v1/payment/invoices/preview') {
        const orderIds = Array.isArray(body.payment_order_ids) ? body.payment_order_ids.map(Number) : []
        const redeemIds = Array.isArray(body.redeem_code_ids) ? body.redeem_code_ids.map(Number) : []
        const { matchedOrders: _o, matchedRedeems: _r, ...preview } = computeDemoInvoicePreview(orderIds, redeemIds, String(body.tax_rate || 'EXEMPT'))
        return preview
      }
      if (method === 'POST' && path === '/api/v1/payment/invoices') {
        const orderIds = Array.isArray(body.payment_order_ids) ? body.payment_order_ids.map(Number) : []
        const redeemIds = Array.isArray(body.redeem_code_ids) ? body.redeem_code_ids.map(Number) : []
        const taxRate = String(body.tax_rate || 'EXEMPT')
        const calc = computeDemoInvoicePreview(orderIds, redeemIds, taxRate)
        if (!calc.sufficient_balance) {
          throw new PreviewError(400, '账户可用余额不足，无法扣除开票服务费', 'INSUFFICIENT_BALANCE')
        }
        const id = nextDemoInvoiceId++
        const invoiceNo = `INV20261204${String(id).padStart(4, '0')}DEMO`
        const createdAt = new Date().toISOString()
        const created: Record<string, unknown> = {
          id,
          invoice_no: invoiceNo,
          user_id: data.user.id,
          user_email: data.user.email,
          status: 'PENDING_REVIEW',
          red_flush_status: 'NONE',
          downloadable: false,
          upstream_refunded: false,
          order_count: calc.order_count,
          invoice_amount_cny: calc.invoice_amount_cny,
          credited_amount_total: calc.credited_amount_total,
          upstream_fee_rate: calc.upstream_fee_rate,
          surcharge_fee_rate: calc.surcharge_fee_rate,
          user_fee_rate: calc.user_fee_rate,
          cny_to_balance_rate: calc.cny_to_balance_rate,
          fee_amount_cny: calc.fee_amount_cny,
          fee_balance_amount: calc.fee_balance_amount,
          upstream_charge_cny: 0,
          fee_deducted: true,
          fee_refunded: false,
          buyer_name: String(body.buyer_name || '本地演示企业'),
          buyer_tax_id: String(body.buyer_tax_id || ''),
          category: String(body.category || 'normal'),
          seller: String(body.seller || 'default'),
          tax_rate: taxRate,
          item_name: String(body.item_name || '技术服务费'),
          created_at: createdAt,
          updated_at: createdAt,
          orders: calc.matchedOrders.map((o, idx) => ({
            id: idx + 1, invoice_request_id: id, payment_order_id: o.id, user_id: data.user.id,
            order_out_trade_no: o.out_trade_no, order_type: o.order_type, order_pay_amount_cny: o.pay_amount,
            order_credited_amount: o.amount, active: true, created_at: createdAt,
          })),
          redeem_items: calc.matchedRedeems.map((entry, idx) => ({
            id: idx + 1, invoice_request_id: id, redeem_code_id: entry.item.id, user_id: data.user.id,
            code_display: entry.item.code, redeem_type: entry.item.type, item_pay_amount_cny: entry.payCNY,
            item_credited_amount: entry.item.value, active: true, created_at: createdAt,
          })),
        }
        data.user.balance = Math.max(0, Number((data.user.balance - calc.fee_balance_amount).toFixed(4)))
        const summary = { invoice_request_id: id, invoice_no: invoiceNo, status: 'PENDING_REVIEW' as const, red_flush_status: 'NONE', downloadable: false }
        for (const o of calc.matchedOrders) {
          o.invoice = { ...summary }
        }
        for (const entry of calc.matchedRedeems) {
          entry.item.invoice = { ...summary }
        }
        demoInvoices.unshift(created)
        return { invoice: copy(created), idempotent_replay: false }
      }
      const userInvSync = path.match(/^\/api\/v1\/payment\/invoices\/(\d+)\/sync$/)
      if (method === 'POST' && userInvSync) {
        const found = demoInvoices.find(i => Number(i.id) === Number(userInvSync[1]) && Number(i.user_id) === data.user.id)
        if (!found) throw new PreviewError(404, '本地演示发票记录不存在')
        if (['QUEUED', 'PENDING', 'SUBMITTING', 'UNKNOWN'].includes(String(found.status))) {
          found.status = 'COMPLETED'
          found.upstream_invoice_id = found.upstream_invoice_id || `inv_demo_${found.id}`
          found.upstream_status = 'COMPLETED'
          found.downloadable = true
          found.updated_at = new Date().toISOString()
          for (const o of data.paymentOrders) {
            if (o.invoice?.invoice_request_id === Number(found.id)) {
              o.invoice = { ...o.invoice, status: 'COMPLETED', downloadable: true }
            }
          }
          for (const r of data.redeemHistory) {
            if (r.invoice?.invoice_request_id === Number(found.id)) {
              r.invoice = { ...r.invoice, status: 'COMPLETED', downloadable: true }
            }
          }
        }
        return copy(found)
      }
      const adminInvAction = path.match(/^\/api\/v1\/admin\/payment\/invoices\/(\d+)\/(approve|reject|sync|cancel)$/)
      if (method === 'POST' && adminInvAction) {
        const found = demoInvoices.find(i => Number(i.id) === Number(adminInvAction[1]))
        if (!found) throw new PreviewError(404, '本地演示发票记录不存在')
        const action = adminInvAction[2]
        const invoiceId = Number(found.id)
        const releaseItems = () => {
          for (const o of data.paymentOrders) {
            if (o.invoice?.invoice_request_id === invoiceId) {
              o.invoice = undefined
            }
          }
          for (const r of data.redeemHistory) {
            if (r.invoice?.invoice_request_id === invoiceId) {
              r.invoice = undefined
            }
          }
          if (Array.isArray(found.orders)) {
            for (const o of found.orders as Array<{ active?: boolean }>) o.active = false
          }
          if (Array.isArray(found.redeem_items)) {
            for (const r of found.redeem_items as Array<{ active?: boolean }>) r.active = false
          }
        }
        if (action === 'approve') {
          found.status = 'QUEUED'
          found.upstream_invoice_id = `inv_demo_${found.id}`
          found.upstream_status = 'QUEUED'
          for (const o of data.paymentOrders) {
            if (o.invoice?.invoice_request_id === invoiceId) {
              o.invoice = { ...o.invoice, status: 'QUEUED' }
            }
          }
          for (const r of data.redeemHistory) {
            if (r.invoice?.invoice_request_id === invoiceId) {
              r.invoice = { ...r.invoice, status: 'QUEUED' }
            }
          }
        } else if (action === 'sync') {
          if (['QUEUED', 'PENDING', 'SUBMITTING', 'UNKNOWN'].includes(String(found.status))) {
            found.status = 'COMPLETED'
            found.upstream_invoice_id = found.upstream_invoice_id || `inv_demo_${found.id}`
            found.upstream_status = 'COMPLETED'
            found.downloadable = true
            for (const o of data.paymentOrders) {
              if (o.invoice?.invoice_request_id === invoiceId) {
                o.invoice = { ...o.invoice, status: 'COMPLETED', downloadable: true }
              }
            }
            for (const r of data.redeemHistory) {
              if (r.invoice?.invoice_request_id === invoiceId) {
                r.invoice = { ...r.invoice, status: 'COMPLETED', downloadable: true }
              }
            }
          }
        } else if (action === 'reject') {
          found.status = 'REJECTED'
          found.reject_reason = String(body.reason || '管理员拒绝')
          const refundAmt = Number(found.fee_balance_amount || 0)
          if (found.fee_deducted && !found.fee_refunded && refundAmt > 0) {
            data.user.balance = Number((data.user.balance + refundAmt).toFixed(4))
            found.fee_refunded = true
          }
          releaseItems()
        } else if (action === 'cancel') {
          const cancellableStatuses = ['PENDING_REVIEW', 'QUEUED', 'PENDING', 'SUBMITTING', 'UNKNOWN']
          if (!cancellableStatuses.includes(String(found.status))) {
            throw new PreviewError(409, 'invoice request cannot be cancelled in its current state', 'INVOICE_CANNOT_CANCEL')
          }
          found.status = 'CANCELLED'
          const refundAmt = Number(found.fee_balance_amount || 0)
          if (found.fee_deducted && !found.fee_refunded && refundAmt > 0) {
            data.user.balance = Number((data.user.balance + refundAmt).toFixed(4))
            found.fee_refunded = true
          }
          releaseItems()
        }
        found.updated_at = new Date().toISOString()
        return copy(found)
      }
      if (method === 'POST' && path === '/api/v1/admin/payment/invoices/upstream/webhook/sync') {
        demoInvoiceConfig.invoice_webhook_url = String(body.url || demoInvoiceConfig.invoice_webhook_url)
        demoInvoiceConfig.invoice_webhook_secret_configured = true
        return { url: demoInvoiceConfig.invoice_webhook_url, enabled: true, updated_at: Math.floor(Date.now() / 1000) }
      }
      if (method === 'POST' && path === '/api/v1/admin/payment/invoices/upstream/webhook/test') {
        return { queued: true }
      }
      if (method === 'POST' && path === '/api/v1/payment/public/orders/verify') return publicOrder(orderByTradeNo(body.out_trade_no))
      if (method === 'POST' && path === '/api/v1/payment/public/orders/resolve') {
        if (typeof body.resume_token !== 'string' || !/^local-demo-resume-\d+$/.test(body.resume_token)) throw new PreviewError(404, '本地演示恢复令牌不存在')
        return publicOrder(findOrder(Number(body.resume_token.split('-').pop())))
      }
      if (method === 'POST' && path === '/api/v1/redeem') {
        const code = typeof body.code === 'string' ? body.code.trim().toUpperCase() : ''
        const bonusRedeemed = subsiteMock.tryRedeemBonusCode(code)
        if (bonusRedeemed) {
          data.redeemHistory.unshift({
            id: nextRedeemId++,
            code,
            type: 'subsite_bonus',
            value: bonusRedeemed.value,
            status: 'used',
            used_at: now.toISOString(),
            created_at: now.toISOString(),
          })
          return {
            message: '本地演示分站赠金已到账',
            type: 'subsite_bonus',
            value: bonusRedeemed.value,
            new_subsite_bonus_balance: bonusRedeemed.new_subsite_bonus_balance,
            subsite_id: bonusRedeemed.subsite_id,
          }
        }
        if (!['DEMO-BALANCE-10', 'DEMO-SUB-30'].includes(code)) throw new PreviewError(422, '请输入本地演示兑换码 DEMO-BALANCE-10、DEMO-SUB-30 或 DEMO-BONUS-15')
        if (usedDemoCodes.has(code)) throw new PreviewError(409, '该本地演示兑换码已在当前进程使用')
        usedDemoCodes.add(code)
        if (code === 'DEMO-BALANCE-10') {
          data.user.balance += 10
          data.redeemHistory.unshift({ id: nextRedeemId++, code, type: 'balance', value: 10, status: 'used', used_at: now.toISOString(), created_at: now.toISOString() })
          return { message: '本地演示余额已增加', type: 'balance', value: 10, new_balance: data.user.balance }
        }
        const group = data.groups[2]
        if (!group) throw new PreviewError(500, '本地演示分组缺失')
        const subscription = {
          id: Math.max(...data.subscriptions.map(item => item.id)) + 1,
          user_id: data.user.id,
          group_id: group.id,
          status: 'active' as const,
          starts_at: now.toISOString(),
          daily_usage_usd: 0,
          weekly_usage_usd: 0,
          monthly_usage_usd: 0,
          daily_window_start: now.toISOString(),
          weekly_window_start: now.toISOString(),
          monthly_window_start: now.toISOString(),
          created_at: now.toISOString(),
          updated_at: now.toISOString(),
          expires_at: new Date(now.getTime() + 30 * 86_400_000).toISOString(),
          group,
        }
        data.subscriptions.unshift(subscription)
        data.redeemHistory.unshift({ id: nextRedeemId++, code, type: 'subscription', value: 30, status: 'used', used_at: now.toISOString(), created_at: now.toISOString(), group_id: group.id, validity_days: 30, group: { id: group.id, name: group.name } })
        return { message: '本地演示订阅已添加', type: 'subscription', value: 30, group_name: group.name, validity_days: 30 }
      }
      if (method === 'POST' && path === '/api/v1/user/aff/transfer') {
        const amount = data.affiliateDetail.aff_quota
        if (amount <= 0) throw new PreviewError(409, '当前没有可转入的本地演示额度')
        data.affiliateDetail.aff_quota = 0
        data.affiliateDetail.aff_history_quota += amount
        data.user.balance = Math.round((data.user.balance + amount) * 100) / 100
        return { transferred_quota: amount, balance: data.user.balance }
      }
      if (method === 'PUT' && path === '/api/v1/admin/backups/github-config') {
        const repo = typeof body.repository === 'string' ? body.repository.trim() : ''
        const token = typeof body.token === 'string' ? body.token.trim() : ''
        const tagPrefix = typeof body.tag_prefix === 'string' && body.tag_prefix.trim() ? body.tag_prefix.trim() : 'sub2api-backup'
        const apiBaseUrl = typeof body.api_base_url === 'string' && body.api_base_url.trim() ? body.api_base_url.trim() : 'https://api.github.com'
        demoBackupGitHubConfig = {
          repository: repo,
          token_configured: Boolean(token) || (demoBackupGitHubConfig.token_configured && apiBaseUrl === demoBackupGitHubConfig.api_base_url),
          tag_prefix: tagPrefix,
          api_base_url: apiBaseUrl,
        }
        demoBackupSchedule.github_configured = Boolean(demoBackupGitHubConfig.repository && demoBackupGitHubConfig.token_configured)
        return copy(demoBackupGitHubConfig)
      }
      if (method === 'POST' && path === '/api/v1/admin/backups/github-config/test') {
        const repo = typeof body.repository === 'string' ? body.repository.trim() : ''
        if (!repo || !repo.includes('/')) {
          return { ok: false, message: 'repository must be in owner/repo format' }
        }
        return { ok: true, message: 'connection successful' }
      }
      if (method === 'PUT' && path === '/api/v1/admin/backups/schedule') {
        const rawRecipients = Array.isArray(body.age_recipients) ? body.age_recipients : []
        for (const item of rawRecipients) {
          if (typeof item === 'string' && /age-secret-key-/i.test(item)) {
            throw new PreviewError(400, 'age private keys must never be stored on the server')
          }
        }
        const recipients: string[] = []
        const seen = new Set<string>()
        for (const item of rawRecipients) {
          if (typeof item !== 'string') continue
          const trimmed = item.trim()
          if (!trimmed) continue
          if (!/^age1[02-9ac-hj-np-z]{58}$/.test(trimmed)) {
            throw new PreviewError(400, 'invalid age X25519 public key')
          }
          if (!seen.has(trimmed)) {
            seen.add(trimmed)
            recipients.push(trimmed)
          }
        }
        if (recipients.length > 16) {
          throw new PreviewError(400, 'at most 16 age recipients are allowed')
        }
        const rawRate = body.max_rate_mbps === undefined ? demoBackupSchedule.max_rate_mbps : Number(body.max_rate_mbps)
        if (!Number.isInteger(rawRate) || rawRate < 0 || rawRate > 500) {
          throw new PreviewError(400, 'max_rate_mbps must be between 0 and 500')
        }
        const disableCleanup = Boolean(body.disable_cleanup)
        const storageProvider = body.storage_provider === 'github' ? 'github' : 's3'
        demoBackupSchedule = {
          ...demoBackupSchedule,
          enabled: Boolean(body.enabled),
          cron_expr: typeof body.cron_expr === 'string' && body.cron_expr.trim() ? body.cron_expr.trim() : demoBackupSchedule.cron_expr,
          retain_days: disableCleanup ? 0 : (Number.isFinite(Number(body.retain_days)) ? Number(body.retain_days) : demoBackupSchedule.retain_days),
          retain_count: disableCleanup ? 0 : (Number.isFinite(Number(body.retain_count)) ? Number(body.retain_count) : demoBackupSchedule.retain_count),
          disable_cleanup: disableCleanup,
          storage_provider: storageProvider,
          critical_only: Boolean(body.critical_only),
          age_recipients: recipients,
          max_rate_mbps: rawRate,
          age_encryption_enabled: demoBackupSchedule.server_age_encryption_forced || recipients.length > 0,
        }
        return copy(demoBackupSchedule)
      }
      if (method === 'POST' && path === '/api/v1/admin/backups') {
        const critical = Boolean(body.critical_only)
        const storageProvider = body.storage_provider === 'github' ? 'github' : 's3'
        const encrypted = Boolean(demoBackupSchedule.age_encryption_enabled)
        const expireDays = Number.isFinite(Number(body.expire_days)) ? Number(body.expire_days) : 14
        const id = `bk-demo-${nextBackupSeq++}`
        const stamp = now.toISOString().slice(0, 10).replaceAll('-', '')
        const baseSuffix = critical ? '.critical.sql.gz' : '.sql.gz'
        const fileName = `sub2api_${stamp}_${id}${baseSuffix}${encrypted ? '.age' : ''}`
        const rec = {
          id,
          status: 'completed',
          backup_type: 'postgres',
          scope: critical ? 'critical' : '',
          encrypted,
          storage_provider: storageProvider,
          storage_location: storageProvider === 'github' ? `${demoBackupGitHubConfig.repository}@${demoBackupGitHubConfig.tag_prefix}-${now.toISOString().slice(0, 7)}` : '',
          preserve_remote: storageProvider === 'github' && expireDays === 0,
          file_name: fileName,
          s3_key: storageProvider === 'github' ? `asset:${9100 + nextBackupSeq}/${demoBackupGitHubConfig.tag_prefix}-${now.toISOString().slice(0, 7)}/${fileName}` : `backups/2026/12/01/${fileName}`,
          size_bytes: critical ? 78_019_550 : 655_000_000,
          triggered_by: 'manual',
          started_at: new Date().toISOString(),
          finished_at: new Date().toISOString(),
          expires_at: expireDays > 0 ? new Date(Date.now() + expireDays * 86_400_000).toISOString() : '',
        }
        demoBackups.unshift(rec)
        return copy(rec)
      }
      const deleteBackupPath = path.match(/^\/api\/v1\/admin\/backups\/([^/]+)$/)
      if (method === 'DELETE' && deleteBackupPath) {
        const idx = demoBackups.findIndex(item => item.id === deleteBackupPath[1])
        if (idx >= 0) demoBackups.splice(idx, 1)
        return { message: 'deleted' }
      }
      if (method === 'POST' && path === '/api/v1/admin/usage/cleanup-tasks/preview') {
        const { rows, start_time, end_time } = matchCleanupUsage(body)
        return {
          matched_rows: rows.length,
          truncated: false,
          max_range_days: 31,
          start_time,
          end_time,
        }
      }
      if (method === 'POST' && path === '/api/v1/admin/usage/cleanup-tasks') {
        const { rows, start_time, end_time } = matchCleanupUsage(body)
        const task = {
          id: nextCleanupTaskId++,
          status: 'succeeded',
          filters: {
            start_time,
            end_time,
            user_id: body.user_id,
            api_key_id: body.api_key_id,
            account_id: body.account_id,
            group_id: body.group_id,
            model: body.model ?? null,
            request_id: body.request_id ?? null,
            request_type: body.request_type ?? null,
            stream: body.stream ?? null,
            native_compaction_v2: body.native_compaction_v2 ?? null,
            billing_type: body.billing_type ?? null,
            billing_mode: body.billing_mode ?? null,
            upstream_model_mismatch: body.upstream_model_mismatch ?? null,
          },
          created_by: 1,
          deleted_rows: rows.length,
          started_at: new Date().toISOString(),
          finished_at: new Date().toISOString(),
          created_at: new Date().toISOString(),
          updated_at: new Date().toISOString(),
        }
        demoCleanupTasks.unshift(task)
        return copy(task)
      }
      const cancelCleanupPath = path.match(/^\/api\/v1\/admin\/usage\/cleanup-tasks\/(\d+)\/cancel$/)
      if (method === 'POST' && cancelCleanupPath) {
        const task = demoCleanupTasks.find(item => Number(item.id) === Number(cancelCleanupPath[1]))
        if (!task) throw new PreviewError(404, '演示清理任务不存在')
        task.status = 'canceled'
        return { id: Number(task.id), status: 'canceled' }
      }
      if (method === 'POST' && (path === '/api/v1/usage/exports' || path === '/api/v1/admin/usage/exports')) {
        const isAdminRoute = path.startsWith('/api/v1/admin/')
        const format = body.format === 'xlsx' ? 'xlsx' : 'csv'
        const start = typeof body.start_date === 'string' && body.start_date ? body.start_date : '2026-12-04'
        const end = typeof body.end_date === 'string' && body.end_date ? body.end_date : '2026-12-11'
        const ts = new Date().toISOString()
        const job = {
          id: nextUsageExportJobId++,
          scope: isAdminRoute ? 'admin' : 'user',
          actor_user_id: isAdminRoute ? 1 : data.user.id,
          format,
          locale: typeof body.locale === 'string' ? body.locale : 'zh',
          status: 'completed',
          total_rows: isAdminRoute ? 1240 : 128,
          processed_rows: isAdminRoute ? 1240 : 128,
          truncated: false,
          file_name: `usage_${start}_to_${end}.${format}`.replace(/:/g, '-'),
          content_type: format === 'xlsx'
            ? 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet'
            : 'text/csv; charset=utf-8',
          file_size_bytes: isAdminRoute ? 184_320 : 24_576,
          started_at: ts,
          finished_at: ts,
          expires_at: new Date(Date.now() + 24 * 3600_000).toISOString(),
          created_at: ts,
          updated_at: ts,
        }
        demoUsageExportJobs.unshift(job)
        return copy(job)
      }
      const cancelExportPath = path.match(/^\/api\/v1\/(admin\/)?usage\/exports\/(\d+)\/cancel$/)
      if (method === 'POST' && cancelExportPath) {
        const scope = cancelExportPath[1] ? 'admin' : 'user'
        const job = demoUsageExportJobs.find(item => Number(item.id) === Number(cancelExportPath[2]) && item.scope === scope)
        if (!job) throw new PreviewError(404, '演示导出任务不存在', 'USAGE_EXPORT_NOT_FOUND')
        job.status = 'canceled'
        job.updated_at = new Date().toISOString()
        return copy(job)
      }
      if (method === 'POST' && (path === '/api/v1/tickets' || path === '/api/v1/admin/tickets')) {
        const isAdminRoute = path.startsWith('/api/v1/admin/')
        if (!isAdminRoute && data.user.role !== 'admin') {
          const currentBalance = Number(data.user.balance || 0)
          if (currentBalance < TICKET_MIN_CREATE_BALANCE) {
            throw new PreviewError(
              403,
              `账户余额满 ${TICKET_MIN_CREATE_BALANCE} 元才可发起工单，请先充值后再提交`,
              'TICKET_MIN_BALANCE_REQUIRED',
              {
                min_balance: String(TICKET_MIN_CREATE_BALANCE),
                current_balance: currentBalance.toFixed(2),
              },
            )
          }
        }
        const attachmentIds = Array.isArray(body.attachment_ids) ? body.attachment_ids.map(Number).filter(n => Number.isSafeInteger(n) && n > 0) : []
        const content = typeof body.content === 'string' && body.content.trim() ? body.content.trim() : (attachmentIds.length > 0 ? '[图片]' : '')
        const ticketId = nextTicketId++
        const msgId = nextTicketMsgId++
        const attachments = attachmentIds.map(id => demoTicketAttachmentMeta.get(id)).filter((item): item is Record<string, unknown> => Boolean(item))
        const ts = new Date().toISOString()
        const entry = {
          ticket: {
            id: ticketId,
            user_id: isAdminRoute ? Number(body.user_id || data.user.id) : data.user.id,
            subject: typeof body.subject === 'string' && body.subject.trim() ? body.subject.trim() : '新工单',
            contact: typeof body.contact === 'string' ? body.contact.trim() : data.user.email,
            category: typeof body.category === 'string' && body.category ? body.category : 'other',
            priority: typeof body.priority === 'string' && body.priority ? body.priority : 'normal',
            status: isAdminRoute ? 'waiting_user' : 'open',
            assignee_id: isAdminRoute ? 1 : null,
            assignee_name: isAdminRoute ? '本地预览管理员' : '',
            user_name: data.user.username,
            user_email: data.user.email,
            created_at: ts,
            updated_at: ts,
            last_message_at: ts,
            last_message_preview: content,
            last_message_id: msgId,
            unread_count: 0,
          },
          messages: [{
            id: msgId,
            ticket_id: ticketId,
            author_id: isAdminRoute ? 1 : data.user.id,
            author_role: isAdminRoute ? 'admin' : 'user',
            author_name: isAdminRoute ? '本地预览管理员' : data.user.username,
            content,
            kind: 'reply',
            attachments,
            created_at: ts,
          }],
        }
        demoTickets.unshift(entry)
        return copy({ ticket: entry.ticket, messages: entry.messages, has_more: false })
      }
      const ticketReadPath = path.match(/^\/api\/v1\/(?:admin\/)?tickets\/(\d+)\/read$/)
      if (method === 'POST' && ticketReadPath) {
        const entry = demoTickets.find(item => Number(item.ticket.id) === Number(ticketReadPath[1]))
        if (entry) entry.ticket.unread_count = 0
        return { ok: true }
      }
      const ticketReplyPath = path.match(/^\/api\/v1\/(?:admin\/)?tickets\/(\d+)\/replies$/)
      if (method === 'POST' && ticketReplyPath) {
        const entry = demoTickets.find(item => Number(item.ticket.id) === Number(ticketReplyPath[1]))
        if (!entry) throw new PreviewError(404, '本地演示工单不存在')
        const isAdminRoute = path.startsWith('/api/v1/admin/')
        const attachmentIds = Array.isArray(body.attachment_ids) ? body.attachment_ids.map(Number).filter(n => Number.isSafeInteger(n) && n > 0) : []
        const content = typeof body.content === 'string' && body.content.trim() ? body.content.trim() : (attachmentIds.length > 0 ? '[图片]' : '')
        const msgId = nextTicketMsgId++
        const attachments = attachmentIds.map(id => demoTicketAttachmentMeta.get(id)).filter((item): item is Record<string, unknown> => Boolean(item))
        const ts = new Date().toISOString()
        entry.messages.push({
          id: msgId,
          ticket_id: Number(entry.ticket.id),
          author_id: isAdminRoute ? 1 : data.user.id,
          author_role: isAdminRoute ? 'admin' : 'user',
          author_name: isAdminRoute ? '本地预览管理员' : data.user.username,
          content,
          kind: 'reply',
          attachments,
          created_at: ts,
        })
        entry.ticket.last_message_id = msgId
        entry.ticket.last_message_at = ts
        entry.ticket.updated_at = ts
        entry.ticket.last_message_preview = content
        if (typeof body.status === 'string' && body.status) entry.ticket.status = body.status
        return copy({ ticket: entry.ticket, messages: entry.messages, has_more: false })
      }
      const ticketUpdatePath = path.match(/^\/api\/v1\/(?:admin\/)?tickets\/(\d+)$/)
      if (method === 'PATCH' && ticketUpdatePath) {
        const entry = demoTickets.find(item => Number(item.ticket.id) === Number(ticketUpdatePath[1]))
        if (!entry) throw new PreviewError(404, '本地演示工单不存在')
        if (typeof body.status === 'string') entry.ticket.status = body.status
        if (typeof body.priority === 'string') entry.ticket.priority = body.priority
        entry.ticket.updated_at = new Date().toISOString()
        return copy({ ticket: entry.ticket, messages: entry.messages, has_more: false })
      }
      if (method === 'PUT' && path === '/api/v1/admin/settings') {
        const hasInvoicePatch = Object.keys(body).some(k => k.startsWith('invoice_'))
        const featureToggleKeys = [
          'subsite_enabled',
          'ai_tools_enabled',
          'personal_api_key_enabled',
          'api_key_create_verification_enabled',
          'bark_notify_enabled',
          'feishu_notify_enabled',
          'wecom_notify_enabled',
        ] as const
        const hasFeatureTogglePatch = featureToggleKeys.some(k => k in body)
        const hasZeroOutputPatch = Object.keys(body).some(k => k.startsWith('zero_output_'))
        if (!('payment_recharge_center_enabled' in body) && !hasInvoicePatch && !hasFeatureTogglePatch && !hasZeroOutputPatch) throw new PreviewError(405, '演示不支持修改其他系统设置')
        if (typeof body.zero_output_client_cancel_default_policy === 'string') {
          const nextPolicy = body.zero_output_client_cancel_default_policy.trim().toLowerCase()
          if (nextPolicy === 'waive_always' || nextPolicy === 'bill_after_accepted' || nextPolicy === 'bill_always') {
            demoZeroOutputSettings.zero_output_client_cancel_default_policy = nextPolicy
          }
        }
        if (typeof body.zero_output_cancel_guard_enabled === 'boolean') {
          demoZeroOutputSettings.zero_output_cancel_guard_enabled = body.zero_output_cancel_guard_enabled
        }
        if (typeof body.zero_output_cancel_guard_hourly_threshold === 'number' && Number.isFinite(body.zero_output_cancel_guard_hourly_threshold)) {
          demoZeroOutputSettings.zero_output_cancel_guard_hourly_threshold = Math.max(1, Math.trunc(body.zero_output_cancel_guard_hourly_threshold))
        }
        if (typeof body.zero_output_cancel_guard_ratio_threshold === 'number' && Number.isFinite(body.zero_output_cancel_guard_ratio_threshold)) {
          demoZeroOutputSettings.zero_output_cancel_guard_ratio_threshold = Math.min(1, Math.max(0, body.zero_output_cancel_guard_ratio_threshold))
        }
        if ('payment_recharge_center_enabled' in body) {
          if (typeof body.payment_recharge_center_enabled !== 'boolean') throw new PreviewError(422, '页面开关必须是布尔值')
          data.checkoutInfo.recharge_center_enabled = body.payment_recharge_center_enabled
        }
        for (const toggleKey of featureToggleKeys) {
          if (toggleKey in body) {
            if (typeof body[toggleKey] !== 'boolean') throw new PreviewError(422, `${toggleKey} 必须是布尔值`)
            settings[toggleKey] = body[toggleKey]
          }
        }
        if (typeof body.invoice_enabled === 'boolean') {
          demoInvoiceConfig.invoice_enabled = body.invoice_enabled
          settings.invoice_enabled = body.invoice_enabled
        }
        if (typeof body.invoice_api_base_url === 'string') demoInvoiceConfig.invoice_api_base_url = body.invoice_api_base_url
        if (body.invoice_clear_api_key === true) demoInvoiceConfig.invoice_api_key_configured = false
        if (typeof body.invoice_api_key === 'string' && body.invoice_api_key.trim()) demoInvoiceConfig.invoice_api_key_configured = true
        if (typeof body.invoice_fee_surcharge_percent === 'number') demoInvoiceConfig.invoice_fee_surcharge_percent = body.invoice_fee_surcharge_percent
        if (typeof body.invoice_cny_to_balance_rate === 'number') demoInvoiceConfig.invoice_cny_to_balance_rate = body.invoice_cny_to_balance_rate
        if (typeof body.invoice_default_item === 'string') demoInvoiceConfig.invoice_default_item = body.invoice_default_item
        if (typeof body.invoice_min_amount_cny === 'number') demoInvoiceConfig.invoice_min_amount_cny = body.invoice_min_amount_cny
        return adminSettings()
      }
      const planWrite = path.match(/^\/api\/v1\/admin\/scheduled-test-plans(?:\/(\d+))?$/)
      if (planWrite) {
        if (method === 'POST') {
          const plan = { ...body, id: nextScheduledPlanID++, last_run_at: null, next_run_at: data.now, created_at: data.now, updated_at: data.now }
          scheduledPlanOverrides.set(plan.id, plan)
          return plan
        }
        if (method === 'PUT') {
          const id = Number(planWrite[1])
          scheduledPlanOverrides.set(id, { ...scheduledPlanOverrides.get(id), ...body, id })
          return { ...body, id, account_id: 1, last_run_at: null, next_run_at: data.now, created_at: data.now, updated_at: data.now }
        }
        if (method === 'DELETE') { scheduledPlanOverrides.set(Number(planWrite[1]), { id: Number(planWrite[1]), deleted: true }); return { message: 'deleted' } }
      }
      if (method === 'PUT' && path === '/api/v1/settings/public') {
        if (body.channel_monitor_mode !== 'v1' && body.channel_monitor_mode !== 'v2') throw new PreviewError(422, '本地预览仅支持 v1 或 v2 监控模式')
        settings.channel_monitor_mode = body.channel_monitor_mode
        return settings
      }
      if (method === 'PUT' && path === '/api/v1/user') {
        if ('username' in body) {
          if (typeof body.username !== 'string' || !body.username.trim() || body.username.length > 100) throw new PreviewError(422, '演示用户名须为 1 至 100 个字符')
          data.user.username = body.username.trim()
        }
        if ('avatar_url' in body) data.user.avatar_url = typeof body.avatar_url === 'string' && body.avatar_url ? body.avatar_url : null
        if ('balance_notify_enabled' in body) data.user.balance_notify_enabled = body.balance_notify_enabled === true
        if ('balance_notify_threshold' in body) {
          const threshold = body.balance_notify_threshold
          if (threshold !== null && (typeof threshold !== 'number' || threshold < 0)) throw new PreviewError(422, '演示提醒阈值无效')
          data.user.balance_notify_threshold = threshold as number | null
        }
        data.user.updated_at = now.toISOString()
        return data.user
      }
      if (method === 'PUT' && path === '/api/v1/user/password') return { message: '本地演示密码未写入任何账户' }
      if (method === 'PUT' && path === '/api/v1/user/bark') {
        if (typeof body.enabled !== 'boolean') throw new PreviewError(422, '无效的 Bark 推送开关')
        if ('device_key' in body) {
          if (typeof body.device_key !== 'string') throw new PreviewError(422, '无效的 Bark 设备 Key')
          const trimmed = body.device_key.trim()
          demoBarkSettings.configured = trimmed.length > 0
          demoBarkSettings.enabled = trimmed.length > 0 && body.enabled
        } else {
          demoBarkSettings.enabled = demoBarkSettings.configured && body.enabled
        }
        return { data: { ...demoBarkSettings } }
      }
      const notifyChannelMatch = path.match(/^\/api\/v1\/user\/notify-channels\/(feishu|wecom)(\/test)?$/)
      if (notifyChannelMatch) {
        const ch = notifyChannelMatch[1] as 'feishu' | 'wecom'
        const isTest = Boolean(notifyChannelMatch[2])
        if (isTest && method === 'POST') {
          if (!demoNotifyChannels[ch].configured) throw new PreviewError(400, '请先保存 Webhook 地址再发送测试通知')
          return { data: { sent: true } }
        }
        if (!isTest && method === 'PUT') {
          if (typeof body.enabled !== 'boolean') throw new PreviewError(422, '无效的通知开关')
          if (typeof body.webhook_url === 'string') {
            const trimmed = body.webhook_url.trim()
            if (!trimmed) {
              demoNotifyChannels[ch] = { channel_type: ch, configured: false, secret_configured: false, enabled: false }
              return { data: { ...demoNotifyChannels[ch] } }
            }
            demoNotifyChannels[ch].configured = true
          }
          if (ch === 'feishu') {
            if (body.clear_secret === true) demoNotifyChannels[ch].secret_configured = false
            else if (typeof body.secret === 'string' && body.secret.trim()) demoNotifyChannels[ch].secret_configured = true
          }
          demoNotifyChannels[ch].enabled = demoNotifyChannels[ch].configured && body.enabled
          return { data: { ...demoNotifyChannels[ch] } }
        }
        if (!isTest && method === 'DELETE') {
          demoNotifyChannels[ch] = { channel_type: ch, configured: false, secret_configured: false, enabled: false }
          return { data: { ...demoNotifyChannels[ch] } }
        }
      }
      const groupWatchSubPath = path.match(/^\/api\/v1\/group-watch\/subscriptions\/(\d+)$/)
      if (groupWatchSubPath) {
        const groupId = Number(groupWatchSubPath[1])
        if (method === 'PUT') {
          demoGroupWatchSubscriptions.add(groupId)
          return { group_id: groupId, subscribed: true }
        }
        if (method === 'DELETE') {
          demoGroupWatchSubscriptions.delete(groupId)
          return { group_id: groupId, subscribed: false }
        }
      }
      const groupWatchNotifReadPath = path.match(/^\/api\/v1\/group-watch\/notifications\/(\d+)\/read$/)
      if (method === 'POST' && groupWatchNotifReadPath) {
        const id = Number(groupWatchNotifReadPath[1])
        const target = demoGroupWatchNotifications.find(item => item.id === id)
        if (target && !target.read_at) target.read_at = new Date().toISOString()
        return { message: 'ok' }
      }
      if (method === 'POST' && path === '/api/v1/group-watch/notifications/read-all') {
        const ts = new Date().toISOString()
        for (const item of demoGroupWatchNotifications) {
          if (!item.read_at) item.read_at = ts
        }
        return { message: 'ok' }
      }
      if (method === 'PUT' && path === '/api/v1/user/security/api-key-create-verification') {
        const mode = body.mode
        if (mode !== 'auto' && mode !== 'on' && mode !== 'off') {
          throw new PreviewError(422, '无效的身份验证模式')
        }
        const rank: Record<'off' | 'auto' | 'on', number> = { off: 0, auto: 1, on: 2 }
        if (rank[mode] < rank[createVerificationMode]) {
          const verification = body.verification as Record<string, unknown> | undefined
          const hasVerification = Boolean(
            verification &&
              typeof verification === 'object' &&
              typeof verification.method === 'string' &&
              verification.method.trim(),
          )
          if (!hasVerification) {
            throw new PreviewError(400, '请先完成身份验证')
          }
        }
        createVerificationMode = mode
        return verificationFactors()
      }
      if (method === 'POST' && path === '/api/v1/user/personal-api-key') {
        const verification = body.verification as Record<string, unknown> | undefined
        const hasVerification = Boolean(
          verification &&
            typeof verification === 'object' &&
            typeof verification.method === 'string' &&
            verification.method.trim(),
        )
        if (!hasVerification) {
          throw new PreviewError(400, '请先完成身份验证', 'VERIFY_REQUIRED')
        }
        const allowWrite = body.allow_api_key_write === true
        const regenerated = demoPersonalApiKey.exists
        const suffix = String(demoPersonalKeySeq++).padStart(8, '0')
        const hexBody = `${suffix}${'a1b2c3d4e5f60718'.repeat(3)}${suffix}`.slice(0, 64)
        const plaintext = `uak_${hexBody}`
        const nowIso = new Date().toISOString()
        demoPersonalApiKey = {
          exists: true,
          key_prefix: `${plaintext.slice(0, 12)}...${plaintext.slice(-4)}`,
          allow_api_key_write: allowWrite,
          created_at: nowIso,
          updated_at: nowIso,
          last_used_at: null,
          last_used_ip: '',
          rate_limit_rpm: 240,
          write_rate_limit_rpm: 60,
        }
        return {
          key: plaintext,
          regenerated,
          status: copy(demoPersonalApiKey),
        }
      }
      if (method === 'PUT' && path === '/api/v1/user/personal-api-key') {
        if (typeof body.allow_api_key_write !== 'boolean') {
          throw new PreviewError(400, 'Invalid request')
        }
        if (!demoPersonalApiKey.exists) {
          throw new PreviewError(404, 'Personal API key not found', 'PERSONAL_API_KEY_NOT_FOUND')
        }
        const desired = body.allow_api_key_write
        if (desired && !demoPersonalApiKey.allow_api_key_write) {
          const verification = body.verification as Record<string, unknown> | undefined
          const hasVerification = Boolean(
            verification &&
              typeof verification === 'object' &&
              typeof verification.method === 'string' &&
              verification.method.trim(),
          )
          if (!hasVerification) {
            throw new PreviewError(400, '请先完成身份验证', 'VERIFY_REQUIRED')
          }
        }
        demoPersonalApiKey = {
          ...demoPersonalApiKey,
          allow_api_key_write: desired,
          updated_at: new Date().toISOString(),
        }
        return copy(demoPersonalApiKey)
      }
      if (method === 'DELETE' && path === '/api/v1/user/personal-api-key') {
        const deleted = demoPersonalApiKey.exists
        demoPersonalApiKey = {
          exists: false,
          allow_api_key_write: false,
          rate_limit_rpm: 240,
          write_rate_limit_rpm: 60,
        }
        return { deleted, message: 'Personal API key deleted successfully' }
      }
      const revealAuthPath = path.match(/^\/api\/v1\/user\/api-keys\/(\d+)\/reveal-authorize$/)
      if (revealAuthPath && method === 'POST') {
        const key = data.keys.find(item => item.id === Number(revealAuthPath[1]))
        if (!key) throw new PreviewError(404, '演示密钥不存在')
        return { grant: `demo-reveal-grant-${key.id}`, factor: String(body.method || 'password'), expires_in: 300 }
      }
      const sealPath = path.match(/^\/api\/v1\/user\/api-keys\/(\d+)\/secret-seal$/)
      if (sealPath && method === 'PUT') {
        const key = data.keys.find(item => item.id === Number(sealPath[1]))
        if (!key) throw new PreviewError(404, '演示密钥不存在')
        const { password: _pw, auth_factor, ...sealPayload } = body
        demoSecretSeals.set(key.id, copy(sealPayload))
        key.has_sealed_secret = true
        key.seal_auth_factor =
          auth_factor === 'password' || auth_factor === 'totp' || auth_factor === 'passkey'
            ? auth_factor
            : 'password'
        return { message: '本地演示已封存密文' }
      }
      if (method === 'POST' && path === '/api/v1/keys') {
        if (!('name' in body)) throw new PreviewError(422, '请输入演示密钥名称')
        const key = editKey({ ...makeKey(nextId, undefined, new Date().toISOString()), status: 'active', quota: 0 }, body)
        data.keys.unshift(key)
        // 创建响应是唯一一次明文回执；列表里始终只有脱敏视图。
        const secret = `sk-demo-not-valid-${String(nextId).padStart(6, '0')}`
        demoKeySecrets.set(secret, key.id)
        nextId++
        return { ...key, key: secret }
      }
      if (['PUT', 'DELETE'].includes(method) && /^\/api\/v1\/keys\/\d+$/.test(path)) {
        const index = data.keys.findIndex(key => key.id === Number(path.split('/').pop()))
        if (index < 0) throw new PreviewError(404, '演示密钥不存在')
        if (method === 'DELETE') {
          data.keys.splice(index, 1)
          return { message: '已删除本地演示密钥' }
        }
        if (body.regenerate_key === true) {
          // Rotation preview: new credential, key reactivated, risk marker gone.
          // 列表行保持脱敏；明文只出现在这一次响应里。
          const rotated = editKey(data.keys[index], body)
          const rotatedRow = {
            ...rotated,
            key_prefix: 'sk-demo-',
            key_masked: `sk-demo-****${String(Date.now()).slice(-4)}`,
            status: 'active' as const,
            risk_disabled: false,
            risk_hit_ip: null,
            risk_hit_at: null,
          }
          data.keys[index] = rotatedRow
          const rotatedSecret = `sk-demo-rotated-${Date.now().toString(36)}`
          demoKeySecrets.set(rotatedSecret, rotatedRow.id)
          return { ...rotatedRow, key: rotatedSecret }
        }
        data.keys[index] = editKey(data.keys[index], body)
        return data.keys[index]
      }
      throw new PreviewError(501, '演示不支持此操作，不会写入或转发到真实后端')
    },
  }
}
