import type {
  AdminUsageLog,
  DashboardStats,
  GroupStat,
  ModelStat,
  TrendDataPoint,
  UserSpendingRankingResponse,
  UserUsageTrendPoint,
  ApiKey,
} from '../src/types'
import type { MonitorMatrixGroupBy, MonitorMatrixRow } from '../src/api/channelMonitorV2'
import { VENDOR_STATUS_CATALOG, type VendorStatusSnapshot } from '../src/api/vendorStatusCatalog'
import { parsePositiveSearchId } from '../src/utils/searchId'
import {
  accountMatchesUpstreamUrlSearch,
  buildUpstreamHostSummariesFromAccounts,
  normalizeUpstreamHostFilterInput,
  resolveAccountUpstreamGroup,
} from '../src/utils/accountUpstreamGroup'
import { isSolanaChain, isValidDepositTxHash, normalizeDepositTxHash } from '../src/utils/cryptoValidation'
import type { DashboardStats as PaymentDashboardStats, PaymentOrder } from '../src/types/payment'
import type { TrafficDeliveryHealth, TrafficPeriod, TrafficReport } from '../src/api/traffic'
import type { PenaltyConfig, PenaltySummary } from '../src/api/securityPenalties'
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
import type { ConnectionTrace } from '../src/api/admin/usageConnections'
import type { OpsErrorDetail } from '../src/api/admin/ops'
import { operationsPreviewRead } from './operations-fixtures'
import { createUpstreamMonitorMock } from './upstream-monitor-mock'

const DEMO_RELEASE_CHANGELOG = {
  published_at: '2026-12-16',
  summary_zh: '全面强化安全防护、支付计费一致性与渠道监控准确度，并支持查看完整历史更新日志。',
  summary_en: 'Hardened gateway security, billing consistency, and channel monitoring accuracy, plus full historical release notes.',
  items: [
    {
      category: 'feature',
      title_zh: '更新日志支持历史版本时间线查看',
      title_en: 'Historical release notes timeline',
      detail_zh: '点击侧边栏「更新日志」或版本号即可浏览最近 20 个版本的详细更新说明。',
      detail_en: 'Click Changelog in the sidebar or the version badge anytime to browse recent releases.',
    },
    {
      category: 'security',
      title_zh: '网关与鉴权安全防护全面加固',
      title_en: 'Hardened gateway and authentication security',
      detail_zh: '强化深层 JSON 防过载、内容审核校验与全路径两步验证防重放保护。',
      detail_en: 'Strengthened deep JSON payload limits, moderation checks, and replay-resistant two-factor verification.',
    },
    {
      category: 'fix',
      title_zh: '统一分组倍率与上游倍率保护四位小数精度',
      title_en: 'Unified 4-decimal rate multiplier precision',
      detail_zh: '分组售价倍率与上游自定义倍率上限均支持精确输入四位小数（如 0.1875、0.168）。',
      detail_en: 'Both group rate multipliers and upstream custom rate guard ceilings accept 4-decimal precision.',
    },
  ],
  releases: [
    {
      version: '2.5.10',
      published_at: '2026-12-16',
      summary_zh: '全面强化安全防护、支付计费一致性与渠道监控准确度，并支持查看完整历史更新日志。',
      summary_en: 'Hardened gateway security, billing consistency, and channel monitoring accuracy, plus full historical release notes.',
      items: [
        {
          category: 'feature',
          title_zh: '更新日志支持历史版本时间线查看',
          title_en: 'Historical release notes timeline',
          detail_zh: '点击侧边栏「更新日志」或版本号即可浏览最近 20 个版本的详细更新说明。',
          detail_en: 'Click Changelog in the sidebar or the version badge anytime to browse recent releases.',
        },
        {
          category: 'security',
          title_zh: '网关与鉴权安全防护全面加固',
          title_en: 'Hardened gateway and authentication security',
          detail_zh: '强化深层 JSON 防过载、内容审核校验与全路径两步验证防重放保护。',
          detail_en: 'Strengthened deep JSON payload limits, moderation checks, and replay-resistant two-factor verification.',
        },
        {
          category: 'fix',
          title_zh: '统一分组倍率与上游倍率保护四位小数精度',
          title_en: 'Unified 4-decimal rate multiplier precision',
          detail_zh: '分组售价倍率与上游自定义倍率上限均支持精确输入四位小数（如 0.1875、0.168）。',
          detail_en: 'Both group rate multipliers and upstream custom rate guard ceilings accept 4-decimal precision.',
        },
      ],
    },
    {
      version: '2.5.9',
      published_at: '2026-12-16',
      summary_zh: '新增注册安全策略开关，优化邮箱白名单配置体验。',
      summary_en: 'Added registration safety controls and improved email whitelist behavior.',
      items: [
        {
          category: 'feature',
          title_zh: '支持同 IP 注册限制与邮箱白名单策略',
          title_en: 'Same-IP registration guard and email whitelist controls',
          detail_zh: '支持独立开关同 IP 注册频率限制，并在关闭邮箱验证时仍可生效邮箱后缀白名单。',
          detail_en: 'Added a toggle for per-IP registration limits and enforced email suffix whitelists even when email verification is off.',
        },
      ],
    },
    {
      version: '2.5.8',
      published_at: '2026-12-15',
      summary_zh: '优化账单与侧边栏深浅色视觉层次，完善上游状态监控与工具调用切换。',
      summary_en: 'Refined billing and sidebar light/dark contrast, plus monitoring and tool failover polish.',
      items: [
        {
          category: 'improvement',
          title_zh: '优化账单页卡片层次与浅色侧边栏选中态',
          title_en: 'Elevated billing cards and light-mode sidebar active contrast',
          detail_zh: '提升充值记录、发票与流水卡片的边缘层次感，并优化浅色模式下当前导航项的可辨识度。',
          detail_en: 'Improved visual depth on billing lists and light-mode active navigation pills.',
        },
        {
          category: 'fix',
          title_zh: '修复视频读取工具遇上游不支持时的自动切换',
          title_en: 'Improved tool fallback when upstream lacks capability',
          detail_zh: '遇到不支持对应工具能力的上游报错时自动切换至可用线路，降低请求中断率。',
          detail_en: 'Automatically fails over to capable accounts when an upstream reports unsupported tool calls.',
        },
      ],
    },
    {
      version: '2.5.7',
      published_at: '2026-12-15',
      summary_zh: '整合侧边栏充值入口，修复 DeepSeek 输出上限参数兼容与更新日志加载问题。',
      summary_en: 'Unified recharge navigation, fixed DeepSeek output token limits, and stabilized changelog loading.',
      items: [
        {
          category: 'improvement',
          title_zh: '侧边栏充值入口合而为一',
          title_en: 'Unified recharge navigation',
          detail_zh: '侧边栏精简为单个「在线充值」入口，进入后可在页面顶部自由切换充值方式。',
          detail_en: 'Merged recharge links into a single Online Top-up entry with instant in-page method switching.',
        },
        {
          category: 'fix',
          title_zh: '修复版本更新日志弹窗加载失败',
          title_en: 'Fixed in-app changelog loading',
          detail_zh: '修复打开版本更新日志时加载失败的问题，确保更新说明稳定展示。',
          detail_en: 'Resolved an authentication and fallback issue preventing release notes from loading.',
        },
      ],
    },
    {
      version: '2.5.6',
      published_at: '2026-12-15',
      summary_zh: '上线应用内更新日志与异常空响应零扣费保护。',
      summary_en: 'Introduced in-app release notes and zero-charge protection for incomplete empty responses.',
      items: [
        {
          category: 'feature',
          title_zh: '工作台新增应用内版本更新日志',
          title_en: 'Added in-app release changelog',
          detail_zh: '无需跳转外部页面，即可在工作台内直接查看每次版本的功能更新与修复说明。',
          detail_en: 'Review new features, improvements, and bug fixes directly inside the console.',
        },
        {
          category: 'fix',
          title_zh: '修复上游异常空响应误扣费问题',
          title_en: 'Waived billing on upstream empty/unavailable stream failures',
          detail_zh: '遇到上游伪成功空响应或任务不可用中断时自动免单并切换可用线路。',
          detail_en: 'Zeroes out billing and rotates routing when upstream streams terminate with empty or unavailable responses.',
        },
      ],
    },
  ],
} as const
import { createSubsiteMock } from './subsite-mock'
import { createTeamsMock } from './teams-mock'
import { createFixtures, makeKey, settings } from './fixtures'
import { createUsageDraft, supportsCustomUsage, usagePayload, usageTemplate, validateUsageDraft } from '../src/utils/customUsage'
import type { CustomUsageConfig, CustomUsageResult, CustomUsageTemplate } from '../src/api/admin/customUsage'
import {
  DAY_MS,
  HOUR_MS,
  MIN_MS,
  PreviewError,
  chartSummary,
  clone as copy,
  createClock,
  dateLabel,
  groupBuckets as buckets,
  paginateStrict as page,
  parseStrictPageInt as integer,
  prioritizeExactId,
  sortByQuery as sort,
  summarizeUsage as summarize,
} from './mock-kit'

export { PreviewError } from './mock-kit'

// Preview-only deposit address: a syntactically valid EVM address, not a real
// wallet. One address serves every network because the channel derives one HD
// address per user, exactly like production.
const demoDepositAddress = '0x' + '12'.repeat(20)
const demoSharedReceiveAddress = '0x' + 'ab'.repeat(20)
// Preview-only Base58 fixtures (syntactically valid Solana Base58, never real wallets).
const demoSolanaDepositAddress = 'So1anaDemoDepositAddr11111111111111111111111'
const demoSolanaHotAddress = 'So1anaDemoHotWa11etAddr111111111111111111111'
const demoSolanaSeededSig = '5xDemoSo1anaTxSigAbCdEfGhJkMnPqRsTuVwXyZ123456789aBcDeFgHjKmNpQrStUvWxYz23456789AbCdEfGh'

// Minimal static preview fixture for quality artwork endpoints (replaces removed legacy animated HTML).
const qualityDemoArtwork = '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 120 40"><text x="8" y="24">quality-preview</text></svg>'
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
  created_at: new Date(Date.now() - entry.minutesAgo * MIN_MS).toISOString(),
}))

const EMPTY_PAGE_ROUTES = new Set([
  '/api/v1/admin/affiliates/users',
  '/api/v1/admin/affiliates/invites',
  '/api/v1/admin/affiliates/transfers',
  '/api/v1/admin/security-penalties/events',
  '/api/v1/admin/prompt-audit/events',
  '/api/v1/admin/settings/ip-risk/events',
  '/api/v1/admin/redeem-codes',
  '/api/v1/admin/promo-codes',
  '/api/v1/admin/audit-logs',
  '/api/v1/admin/risk-control/logs',
  '/api/v1/admin/ops/system-logs',
  '/api/v1/user/security/events',
])

const EMPTY_ITEMS_ROUTES = new Set([
  '/api/v1/admin/settings/admin-api-keys',
  '/api/v1/admin/settings/ip-risk/bans',
  '/api/v1/admin/settings/ip-risk/anonymous-bans',
  '/api/v1/admin/excel-grants',
])

const EMPTY_DATA_ARRAY_ROUTES = new Set([
  '/api/v1/admin/crypto/sweep/records',
  '/api/v1/admin/crypto/sweep/blocked',
  '/api/v1/admin/crypto/sweep/runs',
  '/api/v1/admin/crypto/scan/runs',
  '/api/v1/admin/crypto/hot-wallet',
])

const EMPTY_ARRAY_ROUTES = new Set([
  '/api/v1/announcements/popups',
  '/api/v1/admin/payment/providers',
  '/api/v1/admin/user-attributes',
  '/api/v1/admin/ops/alert-events',
  '/api/v1/admin/ops/alert-rules',
  '/api/v1/announcements',
  '/api/v1/user/custom-endpoints',
  '/api/v1/user/passkeys',
])

export function createMockApi(now = new Date()) {
  const clock = createClock(now)
  const data = createFixtures(now)
  const subsiteMock = createSubsiteMock(now, data.user, data.groups, data.affiliateDetail)
  const teamsMock = createTeamsMock(now, data.user, data.groups, data.adminUsers)
  const upstreamMonitorMock = createUpstreamMonitorMock(now)
  const customUsageConfigs = new Map<number, CustomUsageConfig>()
  const customUsageCache = new Map<number, CustomUsageResult>()
  let demoModelWhitelistAutoSyncSettings = { enabled: true, default_enabled: true, default_interval_hours: 6 }
  let demoAPIKeyAccountCreateDefaults = {
    pool_mode_enabled: true,
    pool_mode_retry_count: 3,
    upstream_billing_probe_enabled: true,
    upstream_billing_rate_sync_enabled: true,
    upstream_balance_alert_enabled: true,
    upstream_balance_alert_threshold: 10,
    upstream_balance_alert_cooldown_minutes: 60,
    upstream_balance_alert_notify_email: true,
    upstream_balance_alert_notify_bark: true,
    upstream_balance_auto_pause_enabled: false,
    upstream_balance_auto_pause_threshold: null as number | null,
    upstream_balance_auto_pause_confirm_count: 2,
    upstream_balance_auto_resume_enabled: false,
    upstream_rate_guard_enabled: false,
    upstream_rate_guard_mode: 'selling_price' as 'selling_price' | 'custom' | 'both',
    upstream_rate_guard_max_rate_multiplier: null as number | null,
    upstream_rate_guard_auto_resume: true,
  }
  const demoAdminAnnouncements: Array<{
    id: number
    title: string
    content: string
    status: 'draft' | 'active' | 'archived'
    notify_mode: 'silent' | 'popup'
    show_on_subsites: boolean
    subsite_id?: number | null
    subsite_name?: string
    subsite_domain?: string
    targeting: { any_of: unknown[] }
    starts_at?: string
    ends_at?: string
    created_at: string
    updated_at: string
  }> = [
    {
      id: 101,
      title: '主站 GPT / Claude 缓存节点升级完成',
      content: '主站已完成新一轮上游路由优化，默认仅向主站用户展示，不会向分站透出。',
      status: 'active',
      notify_mode: 'popup',
      show_on_subsites: false,
      targeting: { any_of: [] },
      created_at: new Date(now.getTime() - 2 * 3_600_000).toISOString(),
      updated_at: new Date(now.getTime() - 2 * 3_600_000).toISOString(),
    },
    {
      id: 100,
      title: '主站维护计划（仅主站可见）',
      content: '本周日凌晨 03:00 进行例行数据库索引巡检，期间网关零中断。',
      status: 'active',
      notify_mode: 'silent',
      show_on_subsites: false,
      targeting: { any_of: [] },
      created_at: new Date(now.getTime() - 26 * 3_600_000).toISOString(),
      updated_at: new Date(now.getTime() - 26 * 3_600_000).toISOString(),
    },
    {
      id: 99,
      title: '主站草稿：新模型限时特惠',
      content: '内部草稿示例，用于本地演示主站公告列表筛选。',
      status: 'draft',
      notify_mode: 'silent',
      show_on_subsites: false,
      targeting: { any_of: [] },
      created_at: new Date(now.getTime() - 50 * 3_600_000).toISOString(),
      updated_at: new Date(now.getTime() - 50 * 3_600_000).toISOString(),
    },
    {
      id: 73,
      title: '客服通知 @DemoSupport',
      content: '分站自定义公告示例 1：仅在该分站内展示。',
      status: 'active',
      notify_mode: 'silent',
      show_on_subsites: false,
      subsite_id: 101,
      subsite_name: '星辰云演示站',
      subsite_domain: 'star.demo.test',
      targeting: { any_of: [] },
      created_at: new Date(now.getTime() - 4 * 3_600_000).toISOString(),
      updated_at: new Date(now.getTime() - 4 * 3_600_000).toISOString(),
    },
    {
      id: 72,
      title: '分站充值返利活动说明',
      content: '分站自定义公告示例 2：归属 102 号分站。',
      status: 'active',
      notify_mode: 'popup',
      show_on_subsites: false,
      subsite_id: 102,
      subsite_name: '极光节点演示站',
      subsite_domain: 'aurora.demo.test',
      targeting: { any_of: [] },
      created_at: new Date(now.getTime() - 18 * 3_600_000).toISOString(),
      updated_at: new Date(now.getTime() - 18 * 3_600_000).toISOString(),
    },
  ]
  let nextAdminAnnouncementId = 102
  const sharedContracts: Record<string, Record<string, string>> = {
    bsc: { USDT: '0x55d398326f99059ff775485246999027b3197955', USDC: '0x8ac76a51cc950d9822d68b83fe1ad97b32cd580d' },
    ethereum: { USDT: '0xdac17f958d2ee523a2206206994597c13d831ec7', USDC: '0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48' },
    polygon: { USDT: '0xc2132d05d31c914a87c6611c10748aeb04b58e8f', USDC: '0x3c499c542cef5e3811e1192ce70d8cc03d5c3359' },
    plasma: { USDT: '0xb8ce59fc3717ada4c02eadf9682a9e934f625ebb', USDC: '0x2d661c89d812261039af9764eceaaee884f5f67f' },
    base: { USDC: '0x833589fcd6edb6e08f4c7c32d4f71b54bda02913' },
  }
  const sharedMeta: Record<string, { conf: number; eta: number }> = {
    bsc: { conf: 3, eta: 35 }, ethereum: { conf: 12, eta: 90 }, polygon: { conf: 30, eta: 120 },
    plasma: { conf: 5, eta: 45 }, arbitrum: { conf: 5, eta: 40 }, base: { conf: 5, eta: 40 }, xlayer: { conf: 5, eta: 45 },
  }
  const demoCryptoConfig: CryptoConfig = {
    enabled: true, chains: ['bsc', 'ethereum', 'polygon', 'plasma', 'solana'], rpc: {}, rpc_configured: ['bsc', 'ethereum', 'polygon', 'plasma', 'solana'],
    sweep_global_threshold: 50, sweep_min_per_address: { bsc: 5, ethereum: 10, polygon: 5, plasma: 5, solana: 5 },
    gas_topup: { bsc: 0.002, ethereum: 0.008, polygon: 0.5, plasma: 0.01 }, hot_wallet_evm: demoDepositAddress, hot_wallet_solana: demoSolanaHotAddress,
    hot_index: 0, sweep_auto: false, auto_gas_on_deposit: true, sweep_concurrency: 4,
    confirmations: { bsc: 3, ethereum: 12, polygon: 30, plasma: 5, solana: 1 }, scan_range: { bsc: 1000, ethereum: 500, polygon: 1000, plasma: 1000 },
    scan_concurrency: { bsc: 2, ethereum: 2, polygon: 2, plasma: 2, solana: 2 }, scan_interval_seconds: 5, scan_interval_by_chain: { ethereum: 12 },
    observe_head_enabled: true, observe_head_interval_seconds: 5, recent_replay_interval_seconds: 20,
    recent_replay_window: 2000, recent_replay_batch_blocks: 500, get_logs_address_batch_size: 200,
    credited_recheck_interval_seconds: 60, provisional_recheck_interval_seconds: 10, credited_recheck_window_minutes: 60,
    idle_guard_interval_seconds: 5, chain_proof_ttl_seconds: 300, node_status_tick_seconds: 15, node_status_cache_ttl_seconds: 5,
    credit_min_amount: 0.001, credit_max_amount: 10000, credit_multiplier: 6.7, credit_bonus_percent: 1,
    credit_rate_mode: 'okx_c2c', okx_c2c_price_url: '', binance_c2c_price_url: '', native_price_url: '',
    shared_address: {
      enabled: true,
      chains: Object.fromEntries(['bsc', 'ethereum', 'polygon', 'plasma'].map(c => [c, { enabled: true, receive_address: demoSharedReceiveAddress, tokens: ['USDT', 'USDC'] }])),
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
  interface DemoDepositHistoryRecord {
    chain: string
    tx_hash: string
    token: string
    amount: string
    status: string
    credited: number
    credited_known: boolean
    provisional?: boolean
    confirmations?: number
    required_confirmations?: number
    block_number?: number
    created_at: string
  }
  const demoVerifiedDepositHistory: DemoDepositHistoryRecord[] = []
  const buildDemoSeededDepositHistory = (): DemoDepositHistoryRecord[] => [
    // 0.5 ETH at the quoted $3210.12, credited at the settlement
    // multiplier: (0.5 × 3210.12) × 6.7 = 10753.902.
    { chain: 'ethereum', tx_hash: '0x' + 'a1'.repeat(32), token: 'ETH', amount: '0.5', status: 'credited',
      credited: 10753.902, credited_known: true, confirmations: 12, required_confirmations: 12, created_at: new Date(Date.now() - 8 * 60_000).toISOString() },
    { chain: 'bsc', tx_hash: '0x' + 'b2'.repeat(32), token: 'BNB', amount: '1.25', status: 'pending',
      credited: 0, credited_known: true, confirmations: 1, required_confirmations: 3, block_number: 49_812_004,
      created_at: new Date(Date.now() - 2 * 60_000).toISOString() },
    { chain: 'ethereum', tx_hash: '0x' + 'c3'.repeat(32), token: 'USDT', amount: '100', status: 'credited',
      credited: 670, credited_known: true, confirmations: 12, required_confirmations: 12, created_at: new Date(Date.now() - 55 * 60_000).toISOString() },
    { chain: 'solana', tx_hash: demoSolanaSeededSig, token: 'USDT', amount: '50', status: 'credited',
      credited: 335, credited_known: true, confirmations: 1, required_confirmations: 1, created_at: new Date(Date.now() - 95 * 60_000).toISOString() }
  ]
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
  // Enrich page-1 admin demo accounts with realistic upstream billing/balance scenarios so QA covers:
  // duplicate wallet mirror, key-vs-wallet diff, 2-day stale cache, failed-retaining-last-value,
  // upside loss-risk & downside rate drift, per-model time pricing, unlimited+wallet, low-balance alert, and CNY/USD.
  {
    const atIso = (offsetMs: number) => new Date(now.getTime() + offsetMs).toISOString()
    const makeDeclared = (
      rate: number,
      opts?: { peak?: boolean; models?: Record<string, { timezone: string; periods: Array<{ start_time: string; end_time: string; multiplier: number }> }> }
    ) => ({
      object: 'sub2api.key_billing' as const,
      schema_version: 1 as const,
      billing_scope: 'token' as const,
      group_rate_multiplier: rate,
      resolved_rate_multiplier: rate,
      peak_rate_enabled: Boolean(opts?.peak),
      ...(opts?.peak ? { peak_start: '00:00', peak_end: '23:59', peak_rate_multiplier: 1.25, applied_peak_multiplier: 1.25, timezone: 'Asia/Shanghai' } : {}),
      effective_rate_multiplier: opts?.peak ? Number((rate * 1.25).toPrecision(6)) : rate,
      observed_at: atIso(-15 * 60_000),
      ...(opts?.models ? { model_time_pricing: opts.models } : {}),
    })
    const applyScenario = (id: number, patch: { rateMultiplier?: number; extra: Record<string, unknown> }) => {
      const target = data.adminAccounts.find(item => item.id === id)
      if (!target) return
      if (patch.rateMultiplier !== undefined) target.rate_multiplier = patch.rateMultiplier
      target.extra = { ...(target.extra ?? {}), ...patch.extra }
    }
    // 920001: Sub2API unrestricted wallet mirror ($4,780.34 == wallet_balance) -> single clean line, zero duplicate
    applyScenario(920001, {
      rateMultiplier: 0.144,
      extra: {
        upstream_billing_probe_enabled: true,
        upstream_billing_rate_sync_enabled: true,
        upstream_billing_probe: {
          status: 'ok',
          upstream_kind: 'sub2api',
          data: makeDeclared(0.144),
          received_at: atIso(-12 * 60_000),
          fresh_until: atIso(90 * 60_000),
          last_attempt_at: atIso(-12 * 60_000),
          next_probe_at: atIso(18 * 60_000),
          synced_rate_multiplier: 0.144,
          balance: {
            status: 'ok',
            source: 'sub2api_usage',
            received_at: atIso(-12 * 60_000),
            fresh_until: atIso(90 * 60_000),
            last_attempt_at: atIso(-12 * 60_000),
            http_status: 200,
            data: { is_valid: true, mode: 'unrestricted', balance_scope: 'wallet', unit: 'USD', remaining: 4780.34, wallet_balance: 4780.34 },
          },
        },
      },
    })
    // 920002: Upside loss-risk rate drift (0.25x declared vs 0.15x configured, +67%) + low-balance alert + per-model pricing
    applyScenario(920002, {
      rateMultiplier: 0.15,
      extra: {
        upstream_billing_probe_enabled: true,
        upstream_billing_probe: {
          status: 'ok',
          upstream_kind: 'sub2api',
          data: makeDeclared(0.25, {
            models: {
              'gpt-5': { timezone: 'Asia/Shanghai', periods: [{ start_time: '09:00', end_time: '23:00', multiplier: 1.2 }, { start_time: '23:00', end_time: '09:00', multiplier: 0.8 }] },
              'gpt-5-mini': { timezone: 'Asia/Shanghai', periods: [{ start_time: '00:00', end_time: '24:00', multiplier: 0.6 }] },
            },
          }),
          received_at: atIso(-8 * 60_000),
          fresh_until: atIso(90 * 60_000),
          last_attempt_at: atIso(-8 * 60_000),
          next_probe_at: atIso(22 * 60_000),
          balance: {
            status: 'ok',
            source: 'sub2api_usage',
            received_at: atIso(-8 * 60_000),
            fresh_until: atIso(90 * 60_000),
            last_attempt_at: atIso(-8 * 60_000),
            http_status: 200,
            data: { is_valid: true, mode: 'quota_limited', balance_scope: 'key_quota', unit: 'USD', remaining: 12.5, quota_limit: 200, quota_used: 187.5 },
          },
        },
      },
    })
    // 920003: Failed retaining 2-day-old value ($4,110.88, HTTP 502, 18 retries) + failed rate probe (timeout)
    applyScenario(920003, {
      rateMultiplier: 0.13,
      extra: {
        upstream_billing_probe_enabled: true,
        upstream_billing_probe: {
          status: 'failed',
          upstream_kind: 'sub2api',
          data: makeDeclared(0.13),
          received_at: atIso(-50 * 60 * 60_000),
          fresh_until: atIso(-48 * 60 * 60_000),
          last_attempt_at: atIso(-4 * 60_000),
          next_probe_at: atIso(16 * 60_000),
          http_status: 504,
          error_code: 'timeout',
          last_error: 'timeout',
          balance: {
            status: 'failed',
            source: 'sub2api_usage',
            received_at: atIso(-50 * 60 * 60_000),
            fresh_until: atIso(-48 * 60 * 60_000),
            last_attempt_at: atIso(-4 * 60_000),
            next_probe_at: atIso(16 * 60_000),
            http_status: 502,
            last_error: 'http_error',
            retry_count: 18,
            data: { is_valid: true, mode: 'unrestricted', balance_scope: 'wallet', unit: 'USD', remaining: 4110.88, wallet_balance: 4110.88 },
          },
        },
      },
    })
    // 920004: Stale pending update (2 days old, auto-probe off, no error) + CNY currency + downside rate drift (-35%)
    applyScenario(920004, {
      rateMultiplier: 0.2,
      extra: {
        upstream_billing_probe_enabled: false,
        upstream_billing_probe: {
          status: 'ok',
          upstream_kind: 'sub2api',
          data: makeDeclared(0.13),
          received_at: atIso(-49 * 60 * 60_000),
          fresh_until: atIso(-47 * 60 * 60_000),
          last_attempt_at: atIso(-49 * 60 * 60_000),
          next_probe_at: atIso(-48 * 60 * 60_000),
          balance: {
            status: 'ok',
            source: 'sub2api_usage',
            received_at: atIso(-49 * 60 * 60_000),
            fresh_until: atIso(-47 * 60 * 60_000),
            last_attempt_at: atIso(-49 * 60 * 60_000),
            http_status: 200,
            data: { is_valid: true, mode: 'unrestricted', balance_scope: 'wallet', unit: 'CNY', remaining: 6840.5, wallet_balance: 6840.5 },
          },
        },
      },
    })
    // 920007: New API distinct Key quota ($37.50) vs Account wallet ($412.09)
    applyScenario(920007, {
      rateMultiplier: 0.8,
      extra: {
        upstream_billing_probe_enabled: true,
        upstream_billing_probe: {
          status: 'unsupported',
          upstream_kind: 'newapi',
          last_attempt_at: atIso(-15 * 60_000),
          next_probe_at: atIso(15 * 60_000),
          balance: {
            status: 'ok',
            source: 'newapi_token_usage',
            received_at: atIso(-15 * 60_000),
            fresh_until: atIso(75 * 60_000),
            last_attempt_at: atIso(-15 * 60_000),
            http_status: 200,
            data: { is_valid: true, balance_scope: 'key_and_wallet', unit: 'USD', unit_assumed: true, plan_name: 'team-shared', remaining: 37.5, quota_limit: 50, quota_used: 12.5, wallet_balance: 412.09, wallet_used: 87.91, wallet_status: 'available' },
          },
        },
      },
    })
    // 920008: CNY quota-limited with peak active & mild upward drift (+12%)
    applyScenario(920008, {
      rateMultiplier: 0.45,
      extra: {
        upstream_billing_probe_enabled: true,
        upstream_billing_probe: {
          status: 'ok',
          upstream_kind: 'sub2api',
          data: makeDeclared(0.4, { peak: true }),
          received_at: atIso(-10 * 60_000),
          fresh_until: atIso(80 * 60_000),
          last_attempt_at: atIso(-10 * 60_000),
          next_probe_at: atIso(20 * 60_000),
          balance: {
            status: 'ok',
            source: 'sub2api_usage',
            received_at: atIso(-10 * 60_000),
            fresh_until: atIso(80 * 60_000),
            last_attempt_at: atIso(-10 * 60_000),
            http_status: 200,
            data: { is_valid: true, mode: 'quota_limited', balance_scope: 'key_quota', unit: 'CNY', remaining: 680.4, quota_limit: 1000, quota_used: 319.6 },
          },
        },
      },
    })
    // 920009: New API unlimited key with binding account wallet ($209.88) -> clean single wallet headline
    applyScenario(920009, {
      rateMultiplier: 0.5,
      extra: {
        upstream_billing_probe_enabled: true,
        upstream_billing_probe: {
          status: 'unsupported',
          upstream_kind: 'newapi',
          last_attempt_at: atIso(-20 * 60_000),
          next_probe_at: atIso(25 * 60_000),
          balance: {
            status: 'ok',
            source: 'newapi_token_usage',
            received_at: atIso(-20 * 60_000),
            fresh_until: atIso(70 * 60_000),
            last_attempt_at: atIso(-20 * 60_000),
            http_status: 200,
            data: { is_valid: true, balance_scope: 'wallet', unit: 'USD', unit_assumed: true, unlimited: true, wallet_balance: 209.88, wallet_used: 104.32, wallet_status: 'available' },
          },
        },
      },
    })
  }
  const demoInvoiceConfig = {
    invoice_enabled: true,
    invoice_api_base_url: 'https://invoice.example.com',
    invoice_api_key_configured: true,
    invoice_fee_surcharge_percent: 1,
    invoice_cny_to_balance_rate: 0,
    invoice_default_item: '技术服务费',
    invoice_min_amount_cny: 0.01,
    invoice_auto_approve_enabled: false,
    invoice_auto_approve_max_amount_cny: 0,
    invoice_webhook_url: 'https://preview.example.com/api/v1/payment/webhook/invoice',
    invoice_webhook_secret_configured: true,
  }
  const demoZeroOutputSettings = {
    zero_output_client_cancel_default_policy: 'bill_after_accepted' as 'waive_always' | 'bill_after_accepted' | 'bill_always',
    zero_output_cancel_guard_enabled: true,
    zero_output_cancel_guard_hourly_threshold: 100,
    zero_output_cancel_guard_ratio_threshold: 0.6,
  }
  const demoMaxOutputTokensCapSettings = {
    max_output_tokens_cap_enabled: true,
    max_output_tokens_global_cap: 1100000,
  }
  const demoRegistrationIPLimitSettings = {
    registration_ip_limit_enabled: false,
    registration_ip_limit_count: 3,
    registration_ip_limit_window_hours: 24,
  }
  const demoBillingPricingGuardSettings: {
    mode: 'legacy' | 'allow_warn' | 'reject'
    fallback_policy: 'default' | 'strict' | 'mapping_chain'
    free_models: string[]
    group_overrides: Record<string, { mode?: 'legacy' | 'allow_warn' | 'reject' | ''; fallback_policy?: 'default' | 'strict' | 'mapping_chain' | '' }>
  } = {
    mode: 'legacy',
    fallback_policy: 'default',
    free_models: [],
    group_overrides: {},
  }
  const adminSettings = () => ({
    ...settings, ops_monitoring_enabled: true, ops_realtime_monitoring_enabled: false,
    ops_query_mode_default: 'auto', custom_menu_items: [],
    payment_recharge_center_enabled: data.checkoutInfo.recharge_center_enabled === true,
    payment_enabled_types: data.paymentConfig.enabled_payment_types,
    ...demoInvoiceConfig,
    ...demoZeroOutputSettings,
    ...demoMaxOutputTokensCapSettings,
    ...demoRegistrationIPLimitSettings,
    affiliate_withdrawal_enabled: subsiteMock.getAffiliateWithdrawalEnabled(),
    affiliate_withdrawal_auto_approve: subsiteMock.getAffiliateWithdrawalAutoApprove(),
    affiliate_min_withdrawal_amount: subsiteMock.getAffiliateMinWithdrawalAmount(),
    billing_pricing_guard_settings: copy(demoBillingPricingGuardSettings),
  })
  const demoInvoiceRates: Record<string, number> = { EXEMPT: 3, '6%': 10, '13%': 17 }
  const demoInvoiceTaxRates: Record<string, string[]> = {
    default_normal: ['EXEMPT', '6%', '13%'],
    default_special: ['6%', '13%'],
    tech_normal: ['EXEMPT'],
    tech_special: ['6%', '13%'],
  }
  let nextDemoInvoiceId = 7103
  const makeDemoInvoice = (
    id: number,
    invoiceNo: string,
    createdAt: string,
    updatedAt: string,
    orderSpecs: Array<[number, number, string, number]>,
    extra: Record<string, unknown>,
  ): Record<string, unknown> => ({
    id, invoice_no: invoiceNo, user_id: data.user.id, user_email: data.user.email,
    upstream_invoice_id: '', upstream_status: '', red_flush_status: 'NONE', downloadable: false,
    upstream_refunded: false, order_count: orderSpecs.length, surcharge_fee_rate: 1, cny_to_balance_rate: 1,
    upstream_charge_cny: 0, fee_deducted: true, fee_refunded: false, seller: 'default', item_name: '技术服务费',
    created_at: createdAt, updated_at: updatedAt,
    orders: orderSpecs.map(([oid, payOrderId, tradeNo, amt]) => ({
      id: oid, invoice_request_id: id, payment_order_id: payOrderId, user_id: data.user.id,
      order_out_trade_no: tradeNo, order_type: 'balance', order_pay_amount_cny: amt,
      order_credited_amount: amt, active: true, created_at: createdAt,
    })),
    ...extra,
  })
  const demoInvoices: Array<Record<string, unknown>> = [
    makeDemoInvoice(7103, 'INV202612140003SUB', clock.hoursAgo(1), clock.hoursAgo(1), [[4, 51002, 'LOCAL-DEMO-20261214-SUB', 360]], {
      user_id: 2042, user_email: 'partner-member@example.test',
      subsite_id: 12, subsite_name: '星辰代理云', subsite_domain: 'star-demo.example.test',
      status: 'PENDING_REVIEW', invoice_amount_cny: 360.0, credited_amount_total: 360.0,
      upstream_fee_rate: 3, user_fee_rate: 4, fee_amount_cny: 14.4, fee_balance_amount: 14.4,
      buyer_name: '星辰数字科技有限公司', buyer_tax_id: '91330100MA00000012', category: 'normal', tax_rate: 'EXEMPT',
    }),
    makeDemoInvoice(7102, 'INV202612040002DEMO', clock.hoursAgo(2), clock.hoursAgo(2), [[1, 50998, 'LOCAL-DEMO-20260910-098', 128]], {
      status: 'PENDING_REVIEW', invoice_amount_cny: 128.0, credited_amount_total: 128.0,
      upstream_fee_rate: 3, user_fee_rate: 4, fee_amount_cny: 5.12, fee_balance_amount: 5.12,
      buyer_name: '示例智能科技有限公司', buyer_tax_id: '91310000MA00000001', category: 'normal', tax_rate: 'EXEMPT',
    }),
    makeDemoInvoice(7101, 'INV202612010001DEMO', clock.daysAgo(4), clock.daysAgo(3), [
      [2, 50991, 'LOCAL-DEMO-20260901-091', 200],
      [3, 50992, 'LOCAL-DEMO-20260902-092', 300],
    ], {
      status: 'COMPLETED', upstream_invoice_id: 'inv_demo_completed', upstream_status: 'COMPLETED', downloadable: true,
      invoice_amount_cny: 500.0, credited_amount_total: 500.0, upstream_fee_rate: 6, user_fee_rate: 7,
      fee_amount_cny: 35.0, fee_balance_amount: 35.0, upstream_charge_cny: 30.0,
      buyer_name: '星河云计算有限公司', buyer_tax_id: '91440300MA00000088', category: 'special', tax_rate: '6%',
    }),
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
  const callerSubsiteId = () => (data.user.subsite_id && data.user.subsite_id > 0 ? Number(data.user.subsite_id) : 0)
  const isInvoiceActive = () => demoInvoiceConfig.invoice_enabled === true
  const stripUserInvoiceSubsiteMeta = (item: Record<string, unknown>): Record<string, unknown> => {
    const cloned = copy(item)
    delete cloned.subsite_id
    delete cloned.subsite_name
    delete cloned.subsite_domain
    return cloned
  }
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
    const itemSubsiteId = cloned.subsite_id != null && cloned.subsite_id > 0 ? Number(cloned.subsite_id) : 0
    if (itemSubsiteId !== callerSubsiteId()) return cloned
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
      const orderSubsiteId = Number(order.subsite_id || 0)
      if (orderSubsiteId !== callerSubsiteId()) throw new PreviewError(403, '发票功能暂未开启', 'INVOICE_DISABLED')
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
      const itemSubsiteId = item.subsite_id != null && item.subsite_id > 0 ? Number(item.subsite_id) : 0
      if (itemSubsiteId !== callerSubsiteId()) {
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
      if (date && (!/^\d{4}-\d{2}-\d{2}(?:T\d{2}:\d{2}:\d{2})?$/.test(date) || !Number.isFinite(Date.parse(date)))) {
        throw new PreviewError(400, '无效的日期')
      }
    }
    const startBound = start ? (start.includes('T') ? start : `${start}T00:00:00`) : null
    const endBound = end ? (end.includes('T') ? end : `${end}T23:59:59`) : null
    if (startBound && endBound && startBound > endBound) throw new PreviewError(400, '开始日期不能晚于结束日期')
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
      if (startBound || endBound) {
        const date = dateLabel(row.created_at, timezone, false, true)
        if ((startBound && date < startBound) || (endBound && date > endBound)) return false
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
    const customGroupOrder = subsiteMock.getDisplayPreferences().channel_status_group_order
    const rankMap = new Map<number, number>()
    customGroupOrder.forEach((gid, idx) => {
      if (!rankMap.has(gid)) rankMap.set(gid, idx)
    })
    const rows = data.monitorMatrixRows.flatMap((row, index) => {
      const model = data.monitorModels[index]?.model
      if (platforms.length && !platforms.includes(row.platform)) return []
      if (groupIds.length && (!row.group_id || !groupIds.includes(row.group_id))) return []
      if (models.length && (!model || !models.includes(model))) return []
      const customRank = row.group_id != null && rankMap.has(row.group_id)
        ? rankMap.get(row.group_id)!
        : customGroupOrder.length + index
      return [{
        ...row,
        group_id: groupBy.includes('group') ? row.group_id : undefined,
        group_name: groupBy.includes('group') ? row.group_name : undefined,
        display_order: groupBy.includes('group') && customGroupOrder.length > 0 ? customRank : undefined,
        model: groupBy.includes('model') ? model : undefined,
        // Keep both card shapes on screen: the first group shows the layout
        // without degradation detection enabled.
        quality_enabled: groupBy.includes('group') ? Boolean(row.group_id) && index > 0 : false,
      }]
    })
    if (groupBy.includes('group') && customGroupOrder.length > 0) {
      rows.sort((a, b) => (a.display_order ?? Number.MAX_SAFE_INTEGER) - (b.display_order ?? Number.MAX_SAFE_INTEGER))
    }
    return rows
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
  const backupDateStamp = now.toISOString().slice(0, 10).replaceAll('-', '')
  const makeBackup = (
    id: string,
    stamp: string,
    suffix: string,
    startHoursAgo: number,
    durMs: number,
    extra: Record<string, unknown>,
  ): Record<string, unknown> => ({
    id, status: 'completed', backup_type: 'postgres', scope: 'critical', encrypted: true, storage_provider: 's3',
    file_name: `sub2api_${backupDateStamp}_${stamp}${suffix}`,
    s3_key: `backups/2026/12/01/sub2api_${backupDateStamp}_${stamp}${suffix}`,
    size_bytes: 78_019_550, triggered_by: 'scheduled',
    started_at: clock.at(-startHoursAgo * HOUR_MS),
    finished_at: clock.at(-startHoursAgo * HOUR_MS + durMs),
    expires_at: '',
    ...extra,
  })
  const demoBackups: Array<Record<string, unknown>> = [
    makeBackup('bk-demo-gh', '040200', '.critical.sql.gz.age', 2, 31_000, {
      storage_provider: 'github',
      storage_location: 'demo-ops/demo-preview-backups@sub2api-backup-2026-12',
      preserve_remote: true,
      s3_key: `asset:9001/sub2api-backup-2026-12/sub2api_${backupDateStamp}_040200_bk-demo-gh.critical.sql.gz.age`,
    }),
    makeBackup('bk-demo-crit', '030200', '.critical.sql.gz.age', 6, 24_000, { expires_at: clock.at(7 * DAY_MS) }),
    makeBackup('bk-demo-full', '010000', '.sql.gz', 26, 185_000, {
      scope: '', encrypted: false, size_bytes: 642_180_096, triggered_by: 'manual', expires_at: clock.at(14 * DAY_MS),
    }),
  ]
  let nextBackupSeq = 1
  const demoCleanupTasks: Array<Record<string, unknown>> = [{
    id: 401, status: 'succeeded',
    filters: { start_time: clock.hoursAgo(48), end_time: clock.hoursAgo(24), model: 'claude-sonnet-4-5', upstream_model_mismatch: true },
    created_by: 1, deleted_rows: 128,
    started_at: clock.hoursAgo(2), finished_at: clock.at(-2 * HOUR_MS + 4_200),
    created_at: clock.hoursAgo(2), updated_at: clock.at(-2 * HOUR_MS + 4_200),
  }]
  let nextCleanupTaskId = 402
  let nextUsageExportJobId = 903
  const XLSX_MIME = 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet'
  const makeExportJob = (id: number, scope: 'user' | 'admin', format: 'xlsx' | 'csv', extra: Record<string, unknown>): Record<string, unknown> => ({
    id, scope, actor_user_id: scope === 'admin' ? 1 : data.user.id, format, locale: 'zh',
    status: 'completed', total_rows: 0, processed_rows: 0, truncated: false,
    content_type: format === 'xlsx' ? XLSX_MIME : 'text/csv; charset=utf-8', file_size_bytes: 0,
    ...extra,
  })
  const demoUsageExportJobs: Array<Record<string, unknown>> = [
    makeExportJob(902, 'user', 'xlsx', {
      status: 'running', processed_rows: 3420, file_name: 'usage_2026-12-04_to_2026-12-11.xlsx',
      started_at: clock.at(-12_000), created_at: clock.at(-15_000), updated_at: clock.at(-2_000),
    }),
    makeExportJob(901, 'user', 'csv', {
      total_rows: 12800, processed_rows: 12800, file_name: 'usage_2026-12-01_to_2026-12-10.csv', file_size_bytes: 2_384_120,
      started_at: clock.hoursAgo(1), finished_at: clock.at(-3592_000), expires_at: clock.at(23 * HOUR_MS),
      created_at: clock.hoursAgo(1), updated_at: clock.at(-3592_000),
    }),
    makeExportJob(900, 'admin', 'xlsx', {
      total_rows: 48620, processed_rows: 48620, file_name: 'usage_2026-12-04_to_2026-12-11.xlsx', file_size_bytes: 5_421_900,
      started_at: clock.at(-1800_000), finished_at: clock.at(-1785_000), expires_at: clock.at(23.5 * HOUR_MS),
      created_at: clock.at(-1800_000), updated_at: clock.at(-1785_000),
    }),
  ]
  const demoTicketAttachmentMeta = new Map<number, Record<string, unknown>>([[501, {
    id: 501, ticket_id: 1001, message_id: 2002, file_name: 'billing-receipt-preview.png',
    content_type: 'image/png', size_bytes: 4820, width: 640, height: 360, created_at: clock.minsAgo(18),
  }]])
  let nextTicketId = 1003
  let nextTicketMsgId = 2004
  const makeTicketMsg = (
    id: number, ticketId: number, isAdmin: boolean, content: string, createdAt: string, attachments: Array<Record<string, unknown>> = [],
  ): Record<string, unknown> => ({
    id, ticket_id: ticketId, author_id: isAdmin ? 1 : data.user.id, author_role: isAdmin ? 'admin' : 'user',
    author_name: isAdmin ? '本地预览管理员' : data.user.username, content, kind: 'reply', attachments, created_at: createdAt,
  })
  const makeTicketRecord = (overrides: Record<string, unknown>): Record<string, unknown> => ({
    user_id: data.user.id, contact: 'console-preview@example.test', category: 'other', priority: 'normal',
    status: 'open', assignee_id: 1, assignee_name: '本地预览管理员', user_name: data.user.username, user_email: data.user.email,
    unread_count: 0, ...overrides,
  })
  const demoTickets: Array<{ ticket: Record<string, unknown>; messages: Array<Record<string, unknown>> }> = [
    {
      ticket: makeTicketRecord({
        id: 1001, subject: '链上充值入账核对与截图凭证', category: 'billing', priority: 'high', status: 'waiting_user',
        created_at: clock.minsAgo(45), updated_at: clock.minsAgo(18), last_message_at: clock.minsAgo(18),
        last_message_preview: '已核查日志并定位到 **503 限流** 原因，建议切换分组立即恢复。', last_message_id: 2002, unread_count: 1,
      }),
      messages: [
        makeTicketMsg(2001, 1001, false, '你好，刚才用手机客户端调 Claude 模型连续报 503，并且有一笔 50 USDT 充值麻烦帮忙一起核对一下。', clock.minsAgo(45)),
        makeTicketMsg(2002, 1001, true, [
          '您好，已核查您提供的截图与近两天日志，客户端配置没有问题，具体排查结果如下：', '',
          '1. **连续 503 (`No available accounts`) 原因**：当前密钥绑定在**「Claude 混合号池」**分组，该分组上游触及 5 小时限流冷却（`429`），暂时无可用通道。',
          '2. **充值核对**：该笔 `50 USDT` 链上记录已确认入账，**无需重复提交**。', '',
          '**立即可用解决方法**（改完即生效，无需重配客户端）：',
          '- 在控制台「API 密钥」页编辑当前密钥，将分组切换为高可用分组：',
          '  - **Claude「特价」**（0.8x）— 当前号池充裕稳定',
          '  - **Claude「特价蒸馏」**（0.8x）— 0 报错、低延迟', '',
          '> 注：上述 429/503 失败请求均为 **0 扣费**，如切换后仍有异常请随时回复。',
        ].join('\n'), clock.minsAgo(18), [demoTicketAttachmentMeta.get(501)!]),
      ],
    },
    {
      ticket: makeTicketRecord({
        id: 1002, subject: 'Claude Code 接入模型列表确认', category: 'api', status: 'closed',
        created_at: clock.daysAgo(3), updated_at: clock.daysAgo(2), last_message_at: clock.daysAgo(2),
        last_message_preview: '问题已解决，感谢支持。', last_message_id: 2003,
      }),
      messages: [makeTicketMsg(2003, 1002, false, '问题已解决，感谢支持。', clock.daysAgo(2))],
    },
    {
      ticket: makeTicketRecord({
        id: 1484, user_id: 13402, subsite_id: 12, subsite_name: '星辰中转站', subsite_domain: 'star.example.test',
        user_name: 'sub_customer_13402', user_email: 'sub13402@example.test',
        subject: '如何联系站长', category: 'api', status: 'resolved',
        created_at: clock.hoursAgo(6), updated_at: clock.hoursAgo(4), last_message_at: clock.hoursAgo(4),
        last_message_preview: '请联系分站客服邮箱 support@star.example.test。', last_message_id: 2485, unread_count: 1,
      }),
      messages: [
        makeTicketMsg(2484, 1484, false, '咨询一下分站充值与大额采购怎么联系站长？', clock.hoursAgo(6)),
        makeTicketMsg(2485, 1484, true, '您好，请联系分站专属客服邮箱 support@star.example.test 处理。', clock.hoursAgo(4)),
      ],
    },
  ]
  const TICKET_MIN_CREATE_BALANCE = 20
  function filterDemoTicketsForScope(admin: boolean, query?: URLSearchParams) {
    if (!admin) {
      return demoTickets.filter(entry => !entry.ticket.subsite_id)
    }
    const rawScope = (query?.get('scope') || query?.get('source') || '').trim().toLowerCase()
    const rawSubsiteID = Number(query?.get('subsite_id') || 0)
    const effectiveScope = rawScope || (rawSubsiteID > 0 ? 'subsite' : 'main')
    return demoTickets.filter((entry) => {
      const sid = Number(entry.ticket.subsite_id || 0)
      if (rawSubsiteID > 0) return sid === rawSubsiteID
      if (effectiveScope === 'main') return sid <= 0
      if (effectiveScope === 'subsite') return sid > 0
      return true
    })
  }
  function ticketStatsSnapshot(admin = false, query?: URLSearchParams) {
    const scoped = filterDemoTicketsForScope(admin, query)
    const counts: Record<string, number> = {
      total: scoped.length,
      unread: 0,
      open: 0,
      in_progress: 0,
      waiting_user: 0,
      resolved: 0,
      closed: 0,
    }
    for (const entry of scoped) {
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
  const staticGetRoutes: Record<string, unknown> = {
    '/setup/status': { needs_setup: false, step: 'complete' },
    '/api/v1/announcements/summary': { total: 0, unread: 0 },
    '/api/v1/admin/compliance': { required: false, version: 'local-preview', document_path_zh: '', document_path_en: '', document_url_zh: '', document_url_en: '', ack_phrase_zh: '', ack_phrase_en: '' },
    '/api/v1/admin/quality-check/groups': {},
    '/api/v1/admin/settings/admin-api-key': { exists: false, masked_key: '' },
    '/api/v1/admin/settings/overload-cooldown': { enabled: false, cooldown_minutes: 10 },
    '/api/v1/admin/settings/rate-limit-429-cooldown': { enabled: false, cooldown_minutes: 5 },
    '/api/v1/admin/settings/registration-email-blacklist': { domains: [] },
    '/api/v1/admin/settings/panel-rate-limit': { enabled: false, max_requests: 120, window_seconds: 60 },
    '/api/v1/admin/settings/admin-auth-probe': { enabled: false, interval_minutes: 15 },
    '/api/v1/admin/settings/stream-timeout': { enabled: true, first_token_timeout_seconds: 60, idle_timeout_seconds: 120 },
    '/api/v1/admin/settings/rectifier': { enabled: false, rules: [] },
    '/api/v1/admin/settings/beta-policy': { enabled: false, rules: [] },
    '/api/v1/admin/settings/email-templates': { events: [], locales: ['zh', 'en'], placeholders: [] },
    '/api/v1/admin/accounts/ollama-cloud-usage/settings': { enabled: false, interval_minutes: 30 },
    '/api/v1/admin/access-keys': { items: [], permissions: [] },
    '/api/v1/admin/settings/gateway-ip-notice': { enabled: false, ips: [], message: '', rpm: 0, auto_add_enabled: false, sharing_window_minutes: 60, sharing_threshold: 3, key_disable_enabled: false, auto_entries: [] },
    '/api/v1/admin/settings/key-rotation-risk-ack': { enabled: false, hours: 24 },
    '/api/v1/admin/backups/s3-config': { endpoint: 'https://demo.r2.cloudflarestorage.com', region: 'auto', bucket: 'demo-preview-backups', access_key_id: 'DEMOKEY', prefix: 'backups/', force_path_style: false },
    '/api/v1/admin/backups/image-storage': { config: { enabled: false, reuse_backup_s3: false, bucket: '', prefix: '', public_base_url: '', presign_expiry_hours: 24, max_download_bytes: 10485760, endpoint: '', region: '', access_key_id: '', force_path_style: false }, secret_configured: false },
    '/api/v1/admin/payment/config': { enabled: true },
    '/api/v1/admin/security-penalties/config': { enabled: false, observe_only: true, policy: 'session_block', threshold: 5, window_hours: 24, duration_hours: 24, target_group_id: null, all_groups: true, group_ids: [], exempt_user_ids: [], version: 1, risk_control_enabled: true } satisfies PenaltyConfig,
    '/api/v1/admin/prompt-audit/config': { enabled: false, blocking_enabled: false, blocking_latest_turn_only: false, store_pass_events: false, effective_mode: 'off', strategy: 'priority', worker_count: 2, queue_capacity: 256, scanners: ['prompt_injection', 'pii'], all_groups: true, group_ids: [], endpoints: [], config_version: 1, updated_at: data.now, updated_by: 1, change_summary: '' } satisfies PromptAuditConfig,
    '/api/v1/admin/prompt-audit/runtime': { process_status: 'disabled', effective_mode: 'off', expected_config_version: 1, active_config_version: 1, worker_total: 2, worker_active: 0, queue_capacity: 256, queue: { staging: 0, queued: 0, processing: 0, retry: 0, done: 0, failed: 0, active: 0 }, processed_total: 0, failed_total: 0, enqueued_total: 0, dropped_total: 0, database_status: 'ok', redis_status: 'ok', endpoints: {}, guard_metrics: { total: 0, allowed: 0, flagged: 0, blocked: 0, unavailable: 0, invalid: 0, timeouts: 0, failovers: 0, bulkhead_full: 0, record_failed: 0 } } satisfies PromptAuditRuntime,
    '/api/v1/admin/settings/ip-risk': { config: { anonymous_api: { enabled: false, threshold: 20, window_seconds: 60, ban_seconds: 600, max_tracked_ips: 10000, reset_on_success: true }, enabled: true, observe_only: true, whitelist: ['127.0.0.1'], blacklist: [], allowed_countries: [], blocked_countries: [], block_unknown_country: false, deny_user_agents: [], block_empty_ua: false, ipv6_prefix: 64, ban_seconds: 3600, login_attempts: { limit: 10, window_seconds: 60 }, login_failures: { limit: 5, window_seconds: 300 }, register_attempts: { limit: 5, window_seconds: 300 }, register_failures: { limit: 5, window_seconds: 300 }, verification_attempts: { limit: 5, window_seconds: 300 }, event_retention_hours: 72 }, health: { redis_available: true, emergency_disabled: false, config_error: '' }, current_ip: '127.0.0.1', trusted_proxies_configured: true } satisfies IPRiskSnapshot,
    '/api/v1/admin/settings/ip-audit': { items: [], sources: [{ id: 'anonymous_api', scope: 'invalid_credentials', storage: 'redis', enumeration: 'indexed', can_release: true, manage_url: '/admin/ip-risk' }], has_more: false, next_cursor: 0, partial: false, unrestricted: false } satisfies AuditPage,
    '/api/v1/admin/settings/web-search-emulation': { enabled: false, providers: [] },
    '/api/v1/admin/system/check-updates': { current_version: 'local-preview', latest_version: 'local-preview', has_update: false, cached: true, build_type: 'source' },
    '/api/v1/admin/risk-control/config': { engine: 'openai', enabled: false, mode: 'off', base_url: 'https://api.openai.com', model: 'omni-moderation-latest', proxy_id: null, api_key_configured: false, api_key_masked: '', api_key_count: 0, api_key_masks: [], api_key_statuses: [], timeout_ms: 3000, sample_rate: 100, all_groups: true, group_ids: [], record_non_hits: false, thresholds: {}, worker_count: 4, queue_size: 32768, block_status: 403, block_message: 'Content rejected by moderation policy', email_on_hit: false, auto_ban_enabled: false, ban_threshold: 10, violation_window_hours: 720, retry_count: 2, hit_retention_days: 180, non_hit_retention_days: 3, pre_hash_check_enabled: false, blocked_keywords: [], keyword_blocking_mode: 'keyword_and_api', model_filter: { type: 'all', models: [] }, cyber_policy_exclude_from_ban_count: true } satisfies ContentModerationConfig,
    '/api/v1/admin/risk-control/status': { engine: 'openai', enabled: false, risk_control_enabled: true, mode: 'off', keyword_blocking_mode: 'keyword_and_api', worker_count: 4, max_workers: 8, active_workers: 0, idle_workers: 4, queue_size: 32768, queue_length: 0, queue_usage_percent: 0, enqueued: 0, dropped: 0, processed: 0, errors: 0, pre_block_active: 0, pre_block_checked: 0, pre_block_allowed: 0, pre_block_blocked: 0, pre_block_errors: 0, pre_block_avg_latency_ms: 0, pre_block_api_key_active: 0, pre_block_api_key_available_count: 0, pre_block_api_key_total_calls: 0, pre_block_api_key_loads: [], api_key_statuses: [], flagged_hash_count: 0, last_cleanup_deleted_hit: 0, last_cleanup_deleted_non_hit: 0 } satisfies ContentModerationRuntimeStatus,
    '/api/v1/admin/crypto/security/status': { enabled: true, feature_enabled: true, can_setup: true, read_only: false },
    '/api/v1/admin/crypto/wallet/status': { data: { ok: true, configured: true, ready: true, enabled: true, signer_locked: false } satisfies WalletStatus },
    '/api/v1/admin/crypto/wallet/security': { enabled: true, initialized: true, locked: false, deposits_paused: false, alert_pending: false } satisfies WalletSecurityStatus,
    '/api/v1/admin/crypto/signer/status': { configured: false, vault_version: 2, locked: false, auto_enabled: false } satisfies SignerShardStatus,
    '/api/v1/admin/crypto/signer/risk-notice': { points: { zh: [], en: [] }, phrases: { zh: '', en: '' }, display_once: false, schemes: [] } satisfies SignerRiskNotice,
    '/api/v1/admin/crypto/sweep/readiness': { data: { ready: true, reason: '', channel_enabled: true, wallet_ok: true, wallet_ready: true, signer_locked: false, security_locked: false, destination_configured: true, destination_locked: false } satisfies SweepGate },
    '/api/v1/admin/crypto/deposits': { data: { items: [], summary: { total: 0, credited: 0, pending: 0, ignored: 0, amount: 0, provisional: 0, revoked: 0 } satisfies DepositSummary } },
    '/api/v1/admin/crypto/pool': { data: { free: { evm: 20, solana: 20 }, low_watermark: 5 } satisfies PoolStatus },
    '/api/v1/admin/crypto/hot-wallet/address': { data: { index: 0, evm: demoDepositAddress, solana: demoSolanaHotAddress } satisfies HotWalletAddress },
    '/api/v1/admin/dashboard/realtime': { active_requests: 7, requests_per_minute: 42, average_response_time: 1380, error_rate: 0.018 },
    '/api/v1/admin/accounts/upstream-billing-probe/settings': { enabled: false, interval_minutes: 60 },
    '/api/v1/admin/groups/live-capability': { supported: true },
    '/api/v1/admin/usage/traffic/health': { status: 'ok', pending_events: 0, quarantined_events: 0, oldest_pending_at: null, oldest_pending_age_seconds: 0, delivered_events: 128, delivery_failures: 0, staging_failures: 0, persistence_failures: 0, last_delivery_at: data.now, checked_at: data.now, queued_events: 0, queue_capacity: 1024, processing_events: 0, dropped_events: 0, queue_dropped_events: 0, shutdown_dropped_events: 0, spool_limit_dropped_events: 0, invalid_dropped_events: 0, unavailable_dropped_events: 0, worker_panics: 0, worker_running: true, storage_available: true } satisfies TrafficDeliveryHealth,
    '/api/v1/admin/ops/settings/metric-thresholds': { sla_percent_min: 99, ttft_p99_ms_max: 2500, request_error_rate_percent_max: 5, upstream_error_rate_percent_max: 5 },
    '/api/v1/admin/ops/advanced-settings': { data_retention: { cleanup_enabled: true, cleanup_schedule: '0 3 * * *', error_log_retention_days: 30, minute_metrics_retention_days: 7, hourly_metrics_retention_days: 30 }, aggregation: { aggregation_enabled: true }, openai_account_quota_auto_pause: { default_threshold_5h: 0, default_threshold_7d: 0 }, ignore_count_tokens_errors: false, ignore_context_canceled: false, ignore_no_available_accounts: false, ignore_invalid_api_key_errors: false, ignore_insufficient_balance_errors: false, display_openai_token_stats: false, display_alert_events: true, auto_refresh_enabled: false, auto_refresh_interval_seconds: 30 },
    '/api/v1/admin/ops/concurrency': { enabled: true, platform: {}, group: {}, account: {}, timestamp: data.now },
    '/api/v1/admin/ops/user-concurrency': { enabled: true, user: {}, timestamp: data.now },
    '/api/v1/admin/ops/account-availability': { enabled: true, platform: {}, group: {}, account: {}, timestamp: data.now },
    '/api/v1/admin/ops/realtime-traffic': { enabled: false, summary: null, timestamp: data.now },
    '/api/v1/admin/ops/system-logs/health': { queue_depth: 0, queue_capacity: 1024, dropped_count: 0, write_failed_count: 0, written_count: 128, avg_write_delay_ms: 1.2 },
    '/api/v1/admin/ops/runtime/logging': { level: 'info', persist_access_logs: false, enable_sampling: false, sampling_initial: 100, sampling_thereafter: 100, caller: false, stacktrace_level: 'error', retention_days: 7 },
    '/api/v1/admin/ops/runtime/alert': { evaluation_interval_seconds: 60, distributed_lock: { enabled: true, key: 'ops:alert:lock', ttl_seconds: 30 }, silencing: { enabled: false, global_until_rfc3339: '', global_reason: '', entries: [] }, thresholds: { sla_percent_min: 99 } },
    '/api/v1/admin/ops/email-notification/config': { alert: { enabled: false, recipients: [], min_severity: 'critical', rate_limit_per_hour: 10, batching_window_seconds: 60, include_resolved_alerts: false }, report: { enabled: false, recipients: [], daily_summary_enabled: false, daily_summary_schedule: '0 9 * * *', weekly_summary_enabled: false, weekly_summary_schedule: '0 9 * * 1', error_digest_enabled: false, error_digest_schedule: '0 * * * *', error_digest_min_count: 5, account_health_enabled: false, account_health_schedule: '0 9 * * *', account_health_error_rate_threshold: 5 } },
    '/api/v1/groups/rates': {},
    '/api/v1/user/platform-quotas': { platform_quotas: [] },
    '/api/v1/payment/orders/refund-eligible-providers': { provider_instance_ids: ['local-demo-alipay', 'local-demo-wxpay'] },
    '/api/v1/user/totp/status': { enabled: false, enabled_at: null, feature_enabled: false },
    '/api/v1/user/totp/verification-method': { method: 'password' },
    '/api/v1/user/security/summary': { enabled: false, observe_only: true, policy: 'session_block', threshold: 5, restricted: false, states: [] } satisfies PenaltySummary,
    '/api/v1/keys/concurrency': { queue_policy: { max_waiting: 8, timeout_seconds: 30 }, items: [] } satisfies KeyQueueSnapshot,
  }
  const makeOpsError = (overrides: Partial<OpsErrorDetail> & Pick<OpsErrorDetail, 'id' | 'created_at' | 'phase' | 'type' | 'error_owner' | 'error_source' | 'severity' | 'status_code' | 'platform' | 'model' | 'duration_ms' | 'message' | 'user_id' | 'user_email' | 'api_key_id' | 'api_key_name' | 'group_id' | 'group_name' | 'client_ip' | 'request_path' | 'user_agent'>): OpsErrorDetail => ({
    upstream_status_code: null, requested_model: overrides.model, upstream_model: overrides.model, resolved: false,
    client_request_id: '', request_id: '', upstream_request_id: '', provider_error_code: null, network_error_type: null,
    error_body: '', upstream_error_message: '', upstream_error_detail: '', upstream_errors: '[]',
    account_id: null, account_name: '', inbound_endpoint: overrides.request_path, upstream_endpoint: overrides.request_path,
    stream: true, request_type: 2, is_business_limited: false, ...overrides,
  })
  const buildDemoOpsErrors = (): OpsErrorDetail[] => [
    makeOpsError({
      id: 8801, created_at: clock.minsAgo(2), phase: 'upstream', type: 'upstream_http', error_owner: 'provider', error_source: 'upstream_http',
      severity: 'P1', status_code: 503, upstream_status_code: 529, platform: 'anthropic', model: 'claude-sonnet-4-5', upstream_model: 'claude-sonnet-4-5-20250929',
      client_request_id: 'cli_20261204_session_8801_alpha', request_id: 'req_550e8400e29b41d4a716446655448801', upstream_request_id: '202612040343110636313488268d9d6hBPJEqUy',
      duration_ms: 1840, provider_error_code: 'overloaded_error', message: 'Upstream provider returned 529 overloaded_error',
      error_body: JSON.stringify({ error: { type: 'overloaded_error', message: 'Overloaded' } }), upstream_error_message: 'Overloaded',
      upstream_error_detail: JSON.stringify({ type: 'error', error: { type: 'overloaded_error', message: 'Overloaded' } }),
      user_id: 910002, user_email: 'member-02@example.test', api_key_id: 1, api_key_name: 'preview-key-01', api_key_prefix: 'demo-key-01',
      account_id: 920001, account_name: '演示账号-Anthropic-01', group_id: 1, group_name: 'Claude 演示分组',
      client_ip: '198.51.100.21', request_path: '/v1/messages', user_agent: 'demo-cli/2.1',
      request_headers: { 'x-request-id': 'req_550e8400e29b41d4a716446655448801', 'content-type': 'application/json' },
      upstream_request_headers: { 'x-request-id': 'gw_out_8801', 'anthropic-version': '2023-06-01' },
      upstream_response_headers: { 'x-oneapi-request-id': '202612040343110636313488268d9d6hBPJEqUy', 'content-type': 'application/json' },
    }),
    makeOpsError({
      id: 8802, created_at: clock.minsAgo(9), phase: 'upstream', type: 'rate_limit', error_owner: 'provider', error_source: 'upstream_http',
      severity: 'P2', status_code: 429, upstream_status_code: 429, platform: 'openai', model: 'gpt-5',
      request_id: 'req_demo_429_8802', upstream_request_id: 'demo-upstream-beta-8802', duration_ms: 465, provider_error_code: 'rate_limit_exceeded',
      message: 'Rate limit reached for gpt-5 on tokens per min', error_body: JSON.stringify({ error: { type: 'rate_limit_error', message: 'Rate limit reached' } }),
      upstream_error_message: 'Rate limit reached for gpt-5', user_id: 910003, user_email: 'member-03@example.test',
      api_key_id: 2, api_key_name: 'preview-key-02', account_id: 920002, account_name: '演示账号-OpenAI-02',
      group_id: 2, group_name: 'OpenAI 演示分组', client_ip: '198.51.100.34', request_path: '/v1/responses', user_agent: 'demo-sdk/1.4',
      upstream_response_headers: { 'x-request-id': 'req_019a2f8c7b6d5e4f3a2b1c0d' },
    }),
    makeOpsError({
      id: 8803, created_at: clock.minsAgo(18), phase: 'request', type: 'client_disconnected', error_owner: 'client', error_source: 'client_request',
      severity: 'P3', status_code: 499, duration_ms: 14250, network_error_type: 'client_canceled', platform: 'gemini', model: 'gemini-2.5-pro',
      client_request_id: 'cli_only_demo_8803_xyz', message: 'context canceled', user_id: 910004, user_email: 'member-04@example.test',
      api_key_id: 3, api_key_name: 'preview-key-03', group_id: 3, group_name: 'Gemini 演示分组',
      client_ip: '198.51.100.47', request_path: '/v1/chat/completions', upstream_endpoint: '', user_agent: 'demo-client/0.9',
    }),
  ]
  const syncInvoiceLinkedRecords = (invoiceId: number, next?: Partial<NonNullable<PaymentOrder['invoice']>>) => {
    for (const o of data.paymentOrders) {
      if (o.invoice?.invoice_request_id === invoiceId) o.invoice = next ? { ...o.invoice, ...next } : undefined
    }
    for (const r of data.redeemHistory) {
      if (r.invoice?.invoice_request_id === invoiceId) r.invoice = next ? { ...r.invoice, ...next } : undefined
    }
  }
  const hasVerificationMethod = (body: Record<string, unknown>) => {
    const v = body.verification as Record<string, unknown> | undefined
    return Boolean(v && typeof v === 'object' && typeof v.method === 'string' && v.method.trim())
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
    uploadAffiliatePayoutAlipayQR(input: {
      mime: string
      sha256: string
      width: number
      height: number
      alipay_account_name?: string
      verify_method: string
      verify_code?: string
      blobKey: string
    }) {
      return subsiteMock.uploadAffiliatePayoutAlipayQR(input)
    },
    getAffiliatePayoutAlipayQRKey() {
      return subsiteMock.getAffiliatePayoutAlipayQRKey()
    },
    getSubsiteWithdrawalAlipayQRKey(id: number, isAdmin: boolean) {
      return subsiteMock.getWithdrawalAlipayQRKey(id, isAdmin)
    },
    getWithdrawalAlipayQRKey(id: number, scope: 'admin' | 'subsite' | 'affiliate') {
      return subsiteMock.getWithdrawalAlipayQRKey(id, scope)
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
      if (path === '/api/v1/admin/accounts/create-defaults') {
        if (method === 'GET') return copy(demoAPIKeyAccountCreateDefaults)
        if (method === 'PUT') {
          demoAPIKeyAccountCreateDefaults = {
            ...demoAPIKeyAccountCreateDefaults,
            ...(body as Record<string, unknown>),
          } as typeof demoAPIKeyAccountCreateDefaults
          return copy(demoAPIKeyAccountCreateDefaults)
        }
      }
      if (path === '/api/v1/admin/accounts/upstream-billing-probe/apply-defaults' && method === 'POST') {
        const resetOverrides = body.reset_overrides === true
        let affected = 0
        for (const acc of data.adminAccounts) {
          if (acc.type !== 'apikey') continue
          if (resetOverrides && acc.extra) {
            const extra = acc.extra as Record<string, unknown>
            if ('upstream_billing_probe_interval_minutes' in extra || 'upstream_billing_probe_balance_interval_minutes' in extra) {
              delete extra.upstream_billing_probe_interval_minutes
              delete extra.upstream_billing_probe_balance_interval_minutes
              affected++
            }
          }
        }
        return { affected }
      }
      if (path === '/api/v1/admin/accounts/model-whitelist-auto-sync/settings') {
        if (method === 'GET') return copy(demoModelWhitelistAutoSyncSettings)
        if (method === 'PUT') {
          const enabled = typeof body.enabled === 'boolean' ? body.enabled : demoModelWhitelistAutoSyncSettings.enabled
          const defaultEnabled =
            typeof body.default_enabled === 'boolean' ? body.default_enabled : demoModelWhitelistAutoSyncSettings.default_enabled
          const rawHours = Number(body.default_interval_hours)
          if (!Number.isInteger(rawHours) || rawHours < 1 || rawHours > 720) {
            throw new PreviewError(400, 'default_interval_hours must be between 1 and 720')
          }
          demoModelWhitelistAutoSyncSettings = {
            enabled,
            default_enabled: defaultEnabled,
            default_interval_hours: rawHours,
          }
          return copy(demoModelWhitelistAutoSyncSettings)
        }
      }
      if (path === '/api/v1/admin/accounts/model-whitelist-auto-sync/apply-defaults' && method === 'POST') {
        const resetOverrides = body.reset_overrides === true
        let affected = 0
        for (const acc of data.adminAccounts) {
          if (acc.type !== 'apikey') continue
          if (resetOverrides && acc.extra && 'model_whitelist_auto_sync' in (acc.extra as Record<string, unknown>)) {
            delete (acc.extra as Record<string, unknown>).model_whitelist_auto_sync
            affected++
          }
        }
        return { affected, settings: copy(demoModelWhitelistAutoSyncSettings) }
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
      if (method === 'GET' && path === '/api/v1/admin/announcements') {
        const rawScope = (query.get('scope') || query.get('source') || '').trim().toLowerCase()
        const rawSubsiteId = (query.get('subsite_id') || '').trim()
        const subsiteId = rawSubsiteId ? Number(rawSubsiteId) : 0
        if (rawSubsiteId && (!Number.isInteger(subsiteId) || subsiteId <= 0)) {
          throw new PreviewError(400, 'Invalid subsite_id parameter')
        }
        if (rawScope && !['main', 'subsite', 'all'].includes(rawScope)) {
          throw new PreviewError(400, 'Invalid scope parameter')
        }
        if (rawScope === 'main' && subsiteId > 0) {
          throw new PreviewError(400, 'subsite_id cannot be combined with scope=main')
        }
        const statusFilter = (query.get('status') || '').trim()
        const search = (query.get('search') || '').trim().toLowerCase()
        const sortBy = (query.get('sort_by') || 'created_at').trim().toLowerCase()
        const sortDir = (query.get('sort_order') || 'desc').trim().toLowerCase() === 'asc' ? 1 : -1
        const filtered = demoAdminAnnouncements.filter((item) => {
          const isSubsite = Boolean(item.subsite_id && item.subsite_id > 0)
          if (subsiteId > 0) {
            if (item.subsite_id !== subsiteId) return false
          } else if (rawScope === 'subsite') {
            if (!isSubsite) return false
          } else if (rawScope === '' || rawScope === 'main') {
            if (isSubsite) return false
          }
          if (statusFilter && item.status !== statusFilter) return false
          if (search && !`${item.title} ${item.content}`.toLowerCase().includes(search)) return false
          return true
        }).sort((a, b) => {
          const cmpStr = (x: string, y: string) => x.localeCompare(y) * sortDir
          if (sortBy === 'title') return cmpStr(a.title, b.title) || (a.id - b.id) * sortDir
          if (sortBy === 'status') return cmpStr(a.status, b.status) || (a.id - b.id) * sortDir
          if (sortBy === 'notify_mode') return cmpStr(a.notify_mode, b.notify_mode) || (a.id - b.id) * sortDir
          if (sortBy === 'id') return (a.id - b.id) * sortDir
          return cmpStr(a.created_at, b.created_at) || (a.id - b.id) * sortDir
        })
        return page(copy(filtered), query)
      }
      if (method === 'POST' && path === '/api/v1/admin/channels/billing-preview') {
        const groupId = Number(body.group_id) || 1
        const reqModel = typeof body.requested_model === 'string' && body.requested_model.trim() ? body.requested_model.trim() : 'claude-sonnet-4-5'
        const channelMapped = typeof body.channel_mapped_model === 'string' && body.channel_mapped_model.trim() ? body.channel_mapped_model.trim() : reqModel
        const accountMapped = typeof body.account_mapped_model === 'string' ? body.account_mapped_model.trim() : ''
        const upstreamModel = accountMapped || channelMapped
        const isUnpriced = reqModel.includes('unpriced')
        return {
          group_id: groupId,
          group_name: `Demo Group #${groupId}`,
          platform: 'anthropic',
          channel_id: 1,
          channel_name: 'Demo Channel',
          requested_model: reqModel,
          channel_mapped_model: channelMapped,
          account_mapped_model: accountMapped || undefined,
          upstream_model: upstreamModel,
          billing_model_source: 'channel_mapped',
          billing_model: channelMapped,
          pricing_model: channelMapped,
          pricing_source: isUnpriced ? 'none' : 'channel',
          billing_mode: 'token',
          fallback_policy: demoBillingPricingGuardSettings.fallback_policy,
          fallback_applied: false,
          pricing_status: isUnpriced ? 'missing_price' : 'ok',
          explicit_free: false,
          guard_mode: demoBillingPricingGuardSettings.mode,
          guard_action: isUnpriced ? (demoBillingPricingGuardSettings.mode === 'reject' ? 'reject' : demoBillingPricingGuardSettings.mode === 'allow_warn' ? 'allow_warn' : 'legacy_noop') : 'allow',
          effective_rates: isUnpriced ? { rate_multiplier: 1 } : {
            input_price_per_token: 0.000003,
            output_price_per_token: 0.000015,
            cache_write_price_per_token: 0.00000375,
            cache_read_price_per_token: 0.0000003,
            rate_multiplier: 1,
          },
          account_stats_preview: {
            upstream_model: upstreamModel,
            apply_pricing_to_account_stats: false,
            source: isUnpriced ? 'default_multiplier' : 'model_file',
            priced: !isUnpriced,
          },
          candidates: [channelMapped],
          trace: [
            { stage: 'primary', model: channelMapped, action: 'selected', detail: 'channel_mapped' },
            { stage: 'candidate_eval', model: channelMapped, action: isUnpriced ? 'unpriced' : 'matched', detail: isUnpriced ? 'missing_price' : 'ok' },
          ],
        }
      }
      if (method === 'POST' && path === '/api/v1/admin/announcements') {
        const nowIso = new Date().toISOString()
        const startsAtNum = Number(body.starts_at || 0)
        const endsAtNum = Number(body.ends_at || 0)
        const created = {
          id: nextAdminAnnouncementId++,
          title: String(body.title || '').trim(),
          content: String(body.content || '').trim(),
          status: (body.status === 'active' || body.status === 'archived' ? body.status : 'draft') as 'draft' | 'active' | 'archived',
          notify_mode: (body.notify_mode === 'popup' ? 'popup' : 'silent') as 'silent' | 'popup',
          show_on_subsites: false,
          targeting: (body.targeting as { any_of: unknown[] }) || { any_of: [] },
          starts_at: startsAtNum > 0 ? new Date(startsAtNum * 1000).toISOString() : undefined,
          ends_at: endsAtNum > 0 ? new Date(endsAtNum * 1000).toISOString() : undefined,
          created_at: nowIso,
          updated_at: nowIso,
        }
        demoAdminAnnouncements.unshift(created)
        return copy(created)
      }
      const adminAnnMatch = path.match(/^\/api\/v1\/admin\/announcements\/(\d+)$/)
      if (adminAnnMatch && (method === 'PUT' || method === 'DELETE' || method === 'GET')) {
        const id = Number(adminAnnMatch[1])
        const idx = demoAdminAnnouncements.findIndex(item => item.id === id)
        if (idx < 0) throw new PreviewError(404, 'Announcement not found')
        if (method === 'GET') return copy(demoAdminAnnouncements[idx])
        if (method === 'DELETE') {
          demoAdminAnnouncements.splice(idx, 1)
          return { message: 'Announcement deleted successfully' }
        }
        const cur = demoAdminAnnouncements[idx]
        const nextStartsAt = body.starts_at === undefined
          ? cur.starts_at
          : (Number(body.starts_at) > 0 ? new Date(Number(body.starts_at) * 1000).toISOString() : undefined)
        const nextEndsAt = body.ends_at === undefined
          ? cur.ends_at
          : (Number(body.ends_at) > 0 ? new Date(Number(body.ends_at) * 1000).toISOString() : undefined)
        const updated = {
          ...cur,
          title: body.title !== undefined ? String(body.title) : cur.title,
          content: body.content !== undefined ? String(body.content) : cur.content,
          status: body.status !== undefined ? (body.status as 'draft' | 'active' | 'archived') : cur.status,
          notify_mode: body.notify_mode !== undefined ? (body.notify_mode as 'silent' | 'popup') : cur.notify_mode,
          targeting: body.targeting !== undefined ? (body.targeting as { any_of: unknown[] }) : cur.targeting,
          starts_at: nextStartsAt,
          ends_at: nextEndsAt,
          show_on_subsites: false,
          updated_at: new Date().toISOString(),
        }
        demoAdminAnnouncements[idx] = updated
        return copy(updated)
      }
      if (method === 'GET' && path === '/api/v1/user/bonus-wallet') {
        const bonusSummary = subsiteMock.handle('GET', '/api/v1/user/subsite-bonus', query, body, headers)
        if (bonusSummary !== undefined) return bonusSummary
      }
      const subsiteResult = subsiteMock.handle(method, path, query, body, headers)
      if (subsiteResult !== undefined) return subsiteResult
      if (method === 'GET' && path === '/api/v1/subsite-admin/self-operated/proxies/all') {
        return []
      }
      const teamsResult = teamsMock.handle(method, path, query, body)
      if (teamsResult !== undefined) return teamsResult
      const upstreamMonitorResult = upstreamMonitorMock.handle(method, path, query, body)
      if (upstreamMonitorResult !== undefined) return upstreamMonitorResult
      if (method === 'GET') {
        const operations = operationsPreviewRead(path, query, now.toISOString())
        if (operations !== undefined) return operations
        if (EMPTY_PAGE_ROUTES.has(path)) return page([], query)
        if (EMPTY_ITEMS_ROUTES.has(path)) return { items: [] }
        if (EMPTY_DATA_ARRAY_ROUTES.has(path)) return { data: [] }
        if (EMPTY_ARRAY_ROUTES.has(path)) return []
        if (path in staticGetRoutes) return copy(staticGetRoutes[path])
        if (path === '/api/v1/settings/public') {
          if (query.get('changelog') === '1') {
            return copy({ version: settings.version, ...DEMO_RELEASE_CHANGELOG })
          }
          const displayPrefs = subsiteMock.getDisplayPreferences()
          return {
            ...settings,
            usage_user_ranking_enabled: true,
            affiliate_enabled: settings.affiliate_enabled && subsiteMock.getAffiliateEnabled(),
            affiliate_withdrawal_enabled: subsiteMock.getAffiliateWithdrawalEnabled(),
            subsite_self_apply_enabled: subsiteMock.getSelfApplyEnabled(),
            ...(displayPrefs.api_key_platform_order.length > 0
              ? { api_key_platform_order: displayPrefs.api_key_platform_order }
              : {}),
            default_smart_routing_enabled: displayPrefs.default_smart_routing_enabled,
          }
        }
        if (path === '/api/v1/settings/release-changelog') {
          return copy({ version: settings.version, ...DEMO_RELEASE_CHANGELOG })
        }
        if (path === '/api/v1/tickets/stats' || path === '/api/v1/admin/tickets/stats') {
          return ticketStatsSnapshot(path.startsWith('/api/v1/admin/'), query)
        }
        if (path === '/api/v1/tickets' || path === '/api/v1/admin/tickets') {
          const isAdminTicketPath = path.startsWith('/api/v1/admin/')
          const status = query.get('status') || ''
          const search = (query.get('search') || '').trim().toLowerCase()
          const category = query.get('category') || ''
          const priority = query.get('priority') || ''
          const rows = filterDemoTicketsForScope(isAdminTicketPath, query)
            .map(entry => entry.ticket)
            .filter((t) => {
              if (status === 'unread' && Number(t.unread_count || 0) <= 0) return false
              if (status === 'active' && t.status === 'closed') return false
              if (status && status !== 'unread' && status !== 'active' && t.status !== status) return false
              if (category && t.category !== category) return false
              if (priority && t.priority !== priority) return false
              if (search && !`${t.subject} ${t.last_message_preview} ${t.id} ${t.user_name || ''} ${t.user_email || ''}`.toLowerCase().includes(search)) return false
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
            email_password_reset_eligible: data.user.role !== 'admin',
            run_mode: 'standard',
            is_subsite_user: Boolean(data.user.subsite_id && data.user.subsite_id > 0),
          }
        }
        if (path === '/api/v1/admin/channel-monitor-v2/config') return data.monitorConfig
        if (path === '/api/v1/admin/settings') return adminSettings()
        if (path === '/api/v1/admin/channels/pricing/integrity') {
          return {
            catalog_degraded: false,
            guard_mode: demoBillingPricingGuardSettings.mode,
            fallback_policy: demoBillingPricingGuardSettings.fallback_policy,
            summary: {
              total: 3,
              ok: 1,
              explicit_free: 0,
              missing_price: 0,
              mode_mismatch: 0,
              incomplete_tier: 0,
              runtime_resolved: 0,
              config_warning: 2,
            },
            items: [
              {
                scope: 'channel_mapping',
                status: 'config_warning',
                channel_id: 32,
                channel_name: 'Demo Relay Channel',
                platform: 'openai',
                model: 'model-1',
                mapped_model: '',
                billing_model_source: 'channel_mapped',
                reason: 'dangling_empty_mapping_target',
                detail: 'Mapping "model-1" has an empty target model',
              },
              {
                scope: 'channel_pricing',
                status: 'config_warning',
                channel_id: 36,
                channel_name: 'Demo DeepSeek Channel',
                platform: 'deepseek',
                model: 'deepseek-v4',
                billing_model_source: 'channel_mapped',
                pricing_source: 'channel',
                billing_mode: 'token',
                reason: 'empty_token_card',
                detail: 'Token card has NULL prices, 0 intervals, and no time_pricing',
              },
              {
                scope: 'channel_pricing',
                status: 'ok',
                channel_id: 1,
                channel_name: 'Primary Anthropic',
                platform: 'anthropic',
                model: 'claude-sonnet-4-5',
                billing_model_source: 'channel_mapped',
                pricing_source: 'channel',
                billing_mode: 'token',
              },
            ],
          }
        }
        if (path === '/api/v1/admin/backups/github-config') return copy(demoBackupGitHubConfig)
        if (path === '/api/v1/admin/backups/schedule') return copy(demoBackupSchedule)
        if (path === '/api/v1/admin/backups') return { items: copy(demoBackups) }
        const getBackupMatch = path.match(/^\/api\/v1\/admin\/backups\/([^/]+)$/)
        if (getBackupMatch) {
          const found = demoBackups.find(item => item.id === getBackupMatch[1])
          if (!found) throw new PreviewError(404, 'backup not found')
          return copy(found)
        }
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
        if (path === '/api/v1/admin/payment/invoices') {
          const st = (query.get('status') || '').toUpperCase()
          const src = (query.get('source') || '').trim().toLowerCase()
          const subsiteFilter = integer(query.get('subsite_id'), 0, 1_000_000_000)
          const q = (query.get('search') || '').trim().toLowerCase()
          const filtered = demoInvoices.filter(item => {
            if (st && st !== 'PROCESSING' && String(item.status) !== st) return false
            if (st === 'PROCESSING' && !['SUBMITTING', 'QUEUED', 'UNKNOWN', 'PENDING'].includes(String(item.status))) return false
            const sid = Number(item.subsite_id || 0)
            if (src === 'main' && sid > 0) return false
            if (src === 'subsite' && sid <= 0) return false
            if (subsiteFilter > 0 && sid !== subsiteFilter) return false
            if (q && !`${item.invoice_no} ${item.buyer_name} ${item.user_email} ${item.subsite_name || ''} ${item.subsite_domain || ''}`.toLowerCase().includes(q)) return false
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
        if (path === '/api/v1/admin/subscriptions') return page(data.subscriptions, query)
        if (path === '/api/v1/admin/proxies') return page(data.adminProxies, query)
        if (path === '/api/v1/admin/usage/connections') {
          return { items: [] as ConnectionTrace[], has_more: false, page: integer(query.get('page'), 1, 1_000_000), page_size: integer(query.get('page_size'), 20, 100), retention_days: 7 }
        }
        // Admin crypto endpoints: security + signer endpoints use the standard envelope,
        // while legacy crypto endpoints return `{ data: ... }` because `admin/crypto.ts` reads `data.data`.
        if (path === '/api/v1/admin/crypto/chains/status') {
          const specs = [
            { chain: 'bsc', state: 'synced' as const, conf: 3, scanRange: 1000, head: 49_812_010, cursor: 49_812_007, unscanned: 0, pct: 100, scanBpm: 45, headBpm: 20, eta: 0, stalled: 2, pending: 1, label: 'bsc-primary#1', host: 'rpc-bsc.example.test', latency: 28 },
            { chain: 'ethereum', state: 'synced' as const, conf: 12, scanRange: 500, head: 21_480_120, cursor: 21_480_108, unscanned: 0, pct: 100, scanBpm: 18, headBpm: 5, eta: 0, stalled: 4, pending: 0, label: 'eth-primary#1', host: 'rpc-eth.example.test', latency: 42 },
            { chain: 'polygon', state: 'catching_up' as const, conf: 30, scanRange: 1000, head: 64_120_500, cursor: 64_120_350, unscanned: 120, pct: 99.2, scanBpm: 60, headBpm: 30, eta: 180, stalled: 6, pending: 0, label: 'polygon-primary#1', host: 'rpc-polygon.example.test', latency: 65 },
            { chain: 'plasma', state: 'synced' as const, conf: 5, scanRange: 1000, head: 18_340_900, cursor: 18_340_895, unscanned: 0, pct: 100, scanBpm: 80, headBpm: 60, eta: 0, stalled: 2, pending: 0, label: 'plasma-primary#1', host: 'rpc-plasma.example.test', latency: 31 },
            { chain: 'solana', state: 'synced' as const, conf: 1, scanRange: 0, head: 320_450_120, cursor: 320_450_119, unscanned: 0, pct: 100, scanBpm: 150, headBpm: 150, eta: 0, stalled: 3, pending: 0, label: 'solana-primary#1', host: 'rpc-solana.example.test', latency: 54 },
          ]
          const report: ChainStatusReport = {
            generated_at: data.now,
            summary: { enabled: 5, lagging: 0, stalled: 0, error: 0 },
            chains: specs.map((s) => ({
              chain: s.chain, enabled: true, state: s.state, confirmations: s.conf, scan_range: s.scanRange,
              head: s.head, confirmed_head: s.head - s.conf, cursor: s.cursor, unscanned: s.unscanned,
              progress_pct: s.pct, scan_speed_bpm: s.scanBpm, head_speed_bpm: s.headBpm, eta_seconds: s.eta,
              cursor_updated_at: data.now, stalled_seconds: s.stalled, pending_deposits: s.pending, last_error: null,
              nodes: [{ label: s.label, host: s.host, status: 'ok' as const, latency_ms: s.latency, head: s.head, behind: 0, error_kind: null }],
            })),
          }
          return { data: report }
        }
        if (path === '/api/v1/admin/crypto/config') return { data: copy(demoCryptoConfig) }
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
                okx_rate: 6.622,
                binance_rate: 6.612,
                okx_sample_count: 3,
                binance_sample_count: 3,
                source: 'okx_c2c',
                cached: !refresh,
                cache_ttl_seconds: 600,
                observed_at: new Date(observedMs).toISOString(),
                expires_at: new Date(observedMs + 10 * 60_000).toISOString(),
                sample_count: 6,
                total_orders: 40,
                sample_prices: ['6.63', '6.62', '6.62', '6.616', '6.61', '6.606'],
              }
          return { data: preview }
        }
        if (path === '/api/v1/admin/crypto/addresses') {
          if (query.has('user_id') && !query.has('page')) return { data: [] }
          const summary: AdminAddressSummary = { address_count: 0, deposit_count: 0, credited_total: 0, swept_total: 0 }
          return { data: { items: [], total: 0, summary } }
        }
        if (path === '/api/v1/admin/dashboard/stats') {
          maybeRecordManualDashboardRefresh(query)
          return adminDashboardStats()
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
        const filterDemoAdminAccounts = (includeUpstreamHost: boolean) => {
          const rawSearch = query.get('search')?.trim() ?? ''
          const search = rawSearch.toLowerCase()
          const searchId = parsePositiveSearchId(rawSearch)
          const normalizedUpstreamHost = includeUpstreamHost
            ? normalizeUpstreamHostFilterInput(query.get('upstream_host'))
            : ''
          const groupParam = query.get('group')
          return data.adminAccounts.filter(account =>
            (!search || (searchId !== null && account.id === searchId) || `${account.name} ${account.notes ?? ''}`.toLowerCase().includes(search) || accountMatchesUpstreamUrlSearch(account, rawSearch)) &&
            (!query.get('platform') || account.platform === query.get('platform')) &&
            (!query.get('type') || account.type === query.get('type')) &&
            (!query.get('status') || account.status === query.get('status')) &&
            (!groupParam || (groupParam === 'ungrouped'
              ? !(account.group_ids && account.group_ids.length > 0)
              : account.group_ids?.includes(Number(groupParam)))) &&
            (!normalizedUpstreamHost || resolveAccountUpstreamGroup(account).key === normalizedUpstreamHost))
        }
        if (path === '/api/v1/admin/accounts') {
          const rawSearch = query.get('search')?.trim() ?? ''
          const searchId = parsePositiveSearchId(rawSearch)
          const items = filterDemoAdminAccounts(true)
          const sorted = sort(items, query, ['id', 'name', 'platform', 'type', 'status', 'priority', 'created_at', 'last_used_at'], 'id')
          return page(prioritizeExactId(sorted, searchId), query)
        }
        if (path === '/api/v1/admin/accounts/upstream-hosts') {
          const items = filterDemoAdminAccounts(false)
          const summaries = buildUpstreamHostSummariesFromAccounts(items)
          return { items: summaries, total: items.length }
        }
        if (path === '/api/v1/admin/accounts/upstream-billing-rates') {
          return page(data.adminAccounts.map(account => ({
            account_id: account.id,
            schedulable: Boolean(account.schedulable),
            snapshot: account.extra?.upstream_billing_probe ?? null,
            balance_alert_state: account.extra?.upstream_balance_alert_state ?? null,
            ...(account.extra?.upstream_balance_pause ? { balance_pause: account.extra.upstream_balance_pause } : {}),
            ...(account.extra?.upstream_rate_guard_pause ? { rate_guard_pause: account.extra.upstream_rate_guard_pause } : {}),
          })), query)
        }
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
        if (path === '/api/v1/admin/accounts/group-cache-summary') {
          const groupId = Number(query.get('group_id') ?? 0)
          const rawWindow = Number(query.get('window_minutes') ?? 5)
          const windowMinutes = rawWindow === 15 || rawWindow === 60 ? rawWindow : 5
          const group = data.adminGroups.find(item => item.id === groupId)
          if (!group) throw new PreviewError(404, '本地演示分组不存在')
          const scale = windowMinutes === 60 ? 10 : windowMinutes === 15 ? 3 : 1
          const members = data.adminAccounts.filter(acc => acc.group_ids?.includes(groupId))
          const profiles: Array<{ reqs: number; hitRatio: number; cacheRate: number; inTok: number; ccTok: number }> = [
            { reqs: 514, hitRatio: 0.81, cacheRate: 0.742, inTok: 15_300_000, ccTok: 0 },
            { reqs: 244, hitRatio: 0.64, cacheRate: 0.465, inTok: 9_550_000, ccTok: 0 },
            { reqs: 102, hitRatio: 0.56, cacheRate: 0.268, inTok: 5_880_000, ccTok: 0 },
            { reqs: 38, hitRatio: 0.87, cacheRate: 0.796, inTok: 924_000, ccTok: 120_000 },
            { reqs: 3, hitRatio: 0.33, cacheRate: 0.18, inTok: 112_000, ccTok: 0 },
            { reqs: 0, hitRatio: 0, cacheRate: 0, inTok: 0, ccTok: 0 },
          ]
          let totalReqs = 0
          let totalHitReqs = 0
          let totalIn = 0
          let totalCr = 0
          let totalCc = 0
          let activeAccounts = 0
          let lowCacheAccounts = 0
          let idleAccounts = 0
          const accounts = members.map((acc, idx) => {
            const p = profiles[idx % profiles.length]
            const requests = p.reqs * scale
            if (requests === 0) {
              idleAccounts += 1
              return {
                account_id: acc.id,
                name: acc.name,
                platform: acc.platform,
                type: acc.type,
                status: acc.status,
                schedulable: acc.schedulable,
                priority: acc.priority,
                requests: 0,
                cache_hit_requests: 0,
                input_tokens: 0,
                cache_read_tokens: 0,
                cache_creation_tokens: 0,
                cache_rate: null,
                request_hit_rate: null,
                low_cache: false,
              }
            }
            activeAccounts += 1
            const cacheHitRequests = Math.round(requests * p.hitRatio)
            const inputTokens = p.inTok * scale
            const cacheCreationTokens = p.ccTok * scale
            const cacheReadTokens = Math.round(((inputTokens + cacheCreationTokens) * p.cacheRate) / Math.max(0.01, 1 - p.cacheRate))
            const denom = inputTokens + cacheCreationTokens + cacheReadTokens
            const cacheRate = denom > 0 ? cacheReadTokens / denom : null
            const requestHitRate = requests > 0 ? cacheHitRequests / requests : null
            const lowCache = requests >= 5 && cacheRate !== null && cacheRate < 0.30
            if (lowCache) lowCacheAccounts += 1
            totalReqs += requests
            totalHitReqs += cacheHitRequests
            totalIn += inputTokens
            totalCr += cacheReadTokens
            totalCc += cacheCreationTokens
            return {
              account_id: acc.id,
              name: acc.name,
              platform: acc.platform,
              type: acc.type,
              status: acc.status,
              schedulable: acc.schedulable,
              priority: acc.priority,
              requests,
              cache_hit_requests: cacheHitRequests,
              input_tokens: inputTokens,
              cache_read_tokens: cacheReadTokens,
              cache_creation_tokens: cacheCreationTokens,
              cache_rate: cacheRate,
              request_hit_rate: requestHitRate,
              low_cache: lowCache,
            }
          })
          const sumDenom = totalIn + totalCc + totalCr
          return {
            window_minutes: windowMinutes,
            group: { id: group.id, name: group.name, platform: group.platform },
            summary: {
              total_accounts: members.length,
              active_accounts: activeAccounts,
              low_cache_accounts: lowCacheAccounts,
              idle_accounts: idleAccounts,
              requests: totalReqs,
              cache_hit_requests: totalHitReqs,
              input_tokens: totalIn,
              cache_read_tokens: totalCr,
              cache_creation_tokens: totalCc,
              cache_rate: sumDenom > 0 ? totalCr / sumDenom : null,
              request_hit_rate: totalReqs > 0 ? totalHitReqs / totalReqs : null,
            },
            accounts,
            computed_at: data.now,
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
        if (path.startsWith('/api/v1/admin/ops/dashboard/')) {
          const endIso = data.now
          const startIso = clock.hoursAgo(1)
          const overview = {
            start_time: startIso, end_time: endIso, platform: query.get('platform') || '',
            group_id: query.get('group_id') ? Number(query.get('group_id')) : null, health_score: 99.2,
            system_metrics: {
              id: 1, created_at: endIso, window_minutes: 5, cpu_usage_percent: 18.4, memory_used_mb: 640, memory_total_mb: 4096,
              memory_usage_percent: 15.6, db_ok: true, redis_ok: true, db_max_open_conns: 50, redis_pool_size: 64, redis_conn_total: 12,
              redis_conn_idle: 10, db_conn_active: 3, db_conn_idle: 8, db_conn_waiting: 0, goroutine_count: 142, concurrency_queue_depth: 0, account_switch_count: 2,
            },
            job_heartbeats: [], success_count: 1420, error_count_total: 3, business_limited_count: 1, error_count_sla: 2,
            request_count_total: 1423, request_count_sla: 1422, token_consumed: 284600, sla: 0.9986, error_rate: 0.0021,
            upstream_error_rate: 0.0014, upstream_error_count_excl_429_529: 2, upstream_429_count: 1, upstream_529_count: 0,
            qps: { current: 1.8, peak: 4.2, avg: 1.5 }, tps: { current: 820, peak: 1940, avg: 680 },
            duration: { p50_ms: 420, p90_ms: 980, p95_ms: 1240, p99_ms: 1850, avg_ms: 510, max_ms: 2300 },
            ttft: { p50_ms: 210, p90_ms: 480, p95_ms: 620, p99_ms: 910, avg_ms: 260, max_ms: 1120 },
          }
          const throughputTrend = {
            bucket: '15m',
            points: [
              [45, 340, 68000, 0, 1.4, 620], [30, 375, 75400, 1, 1.6, 710], [15, 360, 71200, 1, 1.7, 760], [0, 348, 70000, 0, 1.8, 820],
            ].map(([m, request_count, token_consumed, switch_count, qps, tps]) => ({ bucket_start: m ? clock.minsAgo(m) : endIso, request_count, token_consumed, switch_count, qps, tps })),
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
              [45, 1, 0, 1, 1, 0], [30, 1, 1, 0, 0, 1], [15, 0, 0, 0, 0, 0], [0, 1, 0, 1, 1, 0],
            ].map(([m, error_count_total, business_limited_count, error_count_sla, upstream_error_count_excl_429_529, upstream_429_count]) => ({
              bucket_start: m ? clock.minsAgo(m) : endIso, error_count_total, business_limited_count, error_count_sla, upstream_error_count_excl_429_529, upstream_429_count, upstream_529_count: 0,
            })),
          }
          const sub = path.slice('/api/v1/admin/ops/dashboard/'.length)
          if (sub === 'overview') return overview
          if (sub === 'throughput-trend') return throughputTrend
          if (sub === 'system-metrics-trend') {
            return {
              bucket: '5m',
              points: [
                [45, 28.4, 34.1, 44.2, 45.0, 7240, 16384, 312, 8, 12, 0, 14, 11, 0],
                [30, 41.8, 53.6, 48.9, 50.1, 8012, 16384, 428, 13, 7, 0, 18, 12, 1],
                [15, 36.2, 42.0, 47.5, 48.2, 7782, 16384, 390, 10, 10, 0, 16, 13, 0],
                [0, 32.5, 36.9, 46.8, 47.4, 7668, 16384, 356, 9, 11, 0, 15, 12, 0],
              ].map(([m, cpu_usage_percent, cpu_usage_peak_percent, memory_usage_percent, memory_usage_peak_percent, memory_used_mb, memory_total_mb, goroutine_count, db_conn_active, db_conn_idle, db_conn_waiting, redis_conn_total, redis_conn_idle, concurrency_queue_depth]) => ({
                bucket_start: m ? clock.minsAgo(m) : endIso,
                cpu_usage_percent,
                cpu_usage_peak_percent,
                memory_usage_percent,
                memory_usage_peak_percent,
                memory_used_mb,
                memory_total_mb,
                goroutine_count,
                db_conn_active,
                db_conn_idle,
                db_conn_waiting,
                redis_conn_total,
                redis_conn_idle,
                concurrency_queue_depth,
                sample_count: 5,
              })),
            }
          }
          if (sub === 'error-trend') return errorTrend
          if (sub === 'snapshot-v2') return { generated_at: endIso, overview, throughput_trend: throughputTrend, error_trend: errorTrend }
          if (sub === 'latency-histogram') {
            return {
              start_time: startIso, end_time: endIso, platform: query.get('platform') || '',
              group_id: query.get('group_id') ? Number(query.get('group_id')) : null, total_requests: 1423,
              buckets: [['0-200ms', 310], ['200-500ms', 680], ['500-1000ms', 320], ['1000-2000ms', 95], ['2000ms+', 18]].map(([range, count]) => ({ range, count })),
            }
          }
          if (sub === 'error-distribution') {
            return { total: 3, items: [{ status_code: 502, total: 2, sla: 2, business_limited: 0 }, { status_code: 429, total: 1, sla: 0, business_limited: 1 }] }
          }
          if (sub === 'openai-token-stats') {
            return { time_range: '1h', start_time: startIso, end_time: endIso, items: [], total: 0, page: 1, page_size: 10 }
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
              { chain: 'bsc', address: demoDepositAddress, tokens: ['USDT', 'USDC', 'BNB'], instant_credit: true, assets: [{ symbol: 'BNB', native: true, market_priced: true, rate: null, reference_price_usd: '640.5' }, { symbol: 'USDT', native: false, ...stable }, { symbol: 'USDC', native: false, ...stable }] },
              { chain: 'ethereum', address: demoDepositAddress, tokens: ['USDT', 'USDC', 'ETH'], assets: [{ symbol: 'ETH', native: true, market_priced: true, rate: null, reference_price_usd: '3210.12' }, { symbol: 'USDT', native: false, ...stable }, { symbol: 'USDC', native: false, ...stable }] },
              { chain: 'polygon', address: demoDepositAddress, tokens: ['USDT', 'USDC'], assets: [{ symbol: 'USDT', native: false, ...stable }, { symbol: 'USDC', native: false, ...stable }] },
              { chain: 'plasma', address: demoDepositAddress, tokens: ['USDT', 'USDC'], instant_credit: true, assets: [{ symbol: 'USDT', native: false, ...stable }, { symbol: 'USDC', native: false, ...stable }] },
              { chain: 'solana', address: demoSolanaDepositAddress, tokens: ['USDT', 'USDC', 'SOL'], assets: [{ symbol: 'SOL', native: true, market_priced: true, rate: null, reference_price_usd: '185.40' }, { symbol: 'USDT', native: false, ...stable }, { symbol: 'USDC', native: false, ...stable }] }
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
        if (path === '/api/v1/crypto/credit-rate') {
          const mode = demoCryptoConfig.credit_rate_mode ?? 'okx_c2c'
          const baseRate = mode === 'okx_c2c' ? 6.617 : demoCryptoConfig.credit_multiplier
          const bonusPercent = demoCryptoConfig.credit_bonus_percent ?? 0
          const effectiveRate = Number((baseRate * (1 + bonusPercent / 100)).toFixed(5))
          const observedAt = new Date(Math.max(now.getTime(), Date.now()) - 2 * 60_000).toISOString()
          return {
            data: {
              enabled: true,
              mode,
              source: mode,
              base_rate: baseRate,
              effective_rate: effectiveRate,
              bonus_percent: bonusPercent,
              observed_at: observedAt,
              custom_rate: demoCryptoConfig.credit_multiplier,
            },
          }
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
          return { data: [...demoVerifiedDepositHistory, ...buildDemoSeededDepositHistory()] }
        }
        if (path === '/api/v1/crypto/deposit-network-status') {
          const baseMs = Math.max(now.getTime(), Date.now())
          const observed_at = new Date(baseMs - 30_000).toISOString()
          const expires_at = new Date(baseMs + 5 * MIN_MS).toISOString()
          const networks: DepositNetworkStatus[] = (
            [['bsc', 'available', 35, 3, 3], ['ethereum', 'available', 90, 12, 12], ['polygon', 'slow', 180, 48, 30], ['plasma', 'available', 15, 2, 5], ['solana', 'available', 15, 2, 1]] as const
          ).map(([chain, status, eta_seconds, backlog_seconds, required_confirmations]) => ({
            chain, status, observed_at, expires_at, eta_seconds, backlog_seconds, required_confirmations,
          }))
          return { data: { networks } }
        }
        if (path === '/api/v1/payment/orders/my') {
          const status = query.get('status')
          const orders = data.paymentOrders
            .filter(order => order.user_id === data.user.id && (!status || order.status === status))
            .sort((a, b) => b.id - a.id)
          return page(orders, query)
        }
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
          const mine = demoInvoices
            .filter(item => Number(item.user_id) === data.user.id && (!st || (st === 'PROCESSING' ? ['SUBMITTING', 'QUEUED', 'UNKNOWN', 'PENDING'].includes(String(item.status)) : String(item.status) === st)))
            .map(stripUserInvoiceSubsiteMeta)
          return page(mine, query)
        }
        const myInvDetail = path.match(/^\/api\/v1\/payment\/invoices\/(\d+)$/)
        if (myInvDetail) {
          const found = demoInvoices.find(i => Number(i.id) === Number(myInvDetail[1]) && Number(i.user_id) === data.user.id)
          if (!found) throw new PreviewError(404, '本地演示发票记录不存在')
          return stripUserInvoiceSubsiteMeta(found)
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
        if (path === '/api/v1/admin/affiliates/rebates') {
          const actionRaw = (query.get('action') || '').trim()
          const sourceRaw = (query.get('source_type') || '').trim()
          const statusRaw = (query.get('status') || '').trim()
          const action = actionRaw === 'all' ? '' : actionRaw
          const sourceType = sourceRaw === 'all' ? '' : sourceRaw
          const status = statusRaw === 'all' ? '' : statusRaw
          if (action && !['accrue', 'refund_reversal'].includes(action)) {
            throw new PreviewError(400, 'Invalid action', 'INVALID_ACTION')
          }
          if (sourceType && !['payment_order', 'redeem_code', 'sub_user_transfer', 'adjustment'].includes(sourceType)) {
            throw new PreviewError(400, 'Invalid source_type', 'INVALID_SOURCE_TYPE')
          }
          if (status && !['frozen', 'available', 'reversed'].includes(status)) {
            throw new PreviewError(400, 'Invalid status', 'INVALID_STATUS')
          }
          const search = (query.get('search') || '').trim().toLowerCase()
          const startAt = (query.get('start_at') || '').trim()
          const endAt = (query.get('end_at') || '').trim()
          const startMs = startAt ? Date.parse(startAt.includes('T') ? startAt : `${startAt}T00:00:00Z`) : Number.NaN
          const endMs = endAt ? Date.parse(endAt.includes('T') ? endAt : `${endAt}T23:59:59.999Z`) : Number.NaN
          const filtered = data.adminAffiliateRebates.filter((item) => {
            if (action && item.action !== action) return false
            if (sourceType && item.source_type !== sourceType) return false
            if (status && item.status !== status) return false
            if (search) {
              const hay = `${item.inviter_email} ${item.inviter_username} ${item.inviter_id} ${item.invitee_email} ${item.invitee_username} ${item.invitee_id} ${item.out_trade_no} ${item.order_id}`.toLowerCase()
              if (!hay.includes(search)) return false
            }
            const ts = Date.parse(item.created_at)
            if (Number.isFinite(startMs) && ts < startMs) return false
            if (Number.isFinite(endMs) && ts > endMs) return false
            return true
          })
          const sortAliasMap: Record<string, string> = {
            order: 'order_id',
            inviter: 'inviter_id',
            invitee: 'invitee_id',
          }
          const rawSortBy = (query.get('sort_by') || '').trim()
          const sortQuery = rawSortBy && sortAliasMap[rawSortBy]
            ? (() => {
                const next = new URLSearchParams(query)
                next.set('sort_by', sortAliasMap[rawSortBy])
                return next
              })()
            : query
          return page(
            sort(
              filtered,
              sortQuery,
              ['created_at', 'order_id', 'inviter_id', 'invitee_id', 'order_amount', 'pay_amount', 'rebate_amount', 'payment_type', 'order_status', 'frozen_until', 'platform_amount', 'subsite_owner_excess_amount'],
              'created_at',
            ),
            query,
          )
        }
        if (path === '/api/v1/user/aff') {
          return {
            ...data.affiliateDetail,
            effective_rebate_rate_percent: subsiteMock.getEffectiveAffiliateRate(),
            withdrawal_enabled: subsiteMock.getAffiliateWithdrawalEnabled(),
            min_withdrawal_amount: subsiteMock.getAffiliateMinWithdrawalAmount(),
          }
        }
        if (path === '/api/v1/user/aff/records') {
          const actionRaw = (query.get('action') || '').trim()
          const sourceRaw = (query.get('source_type') || '').trim()
          const statusRaw = (query.get('status') || '').trim()
          const action = actionRaw === 'all' ? '' : actionRaw
          const sourceType = sourceRaw === 'all' ? '' : sourceRaw
          const status = statusRaw === 'all' ? '' : statusRaw
          if (action && !['accrue', 'transfer', 'refund_reversal'].includes(action)) {
            throw new PreviewError(400, 'Invalid action', 'INVALID_ACTION')
          }
          if (sourceType && !['payment_order', 'redeem_code', 'sub_user_transfer', 'adjustment', 'transfer'].includes(sourceType)) {
            throw new PreviewError(400, 'Invalid source_type', 'INVALID_SOURCE_TYPE')
          }
          if (status && !['frozen', 'available', 'reversed', 'transferred'].includes(status)) {
            throw new PreviewError(400, 'Invalid status', 'INVALID_STATUS')
          }
          const rawSourceUserId = (query.get('source_user_id') || '').trim()
          let sourceUserId: number | null = null
          if (rawSourceUserId) {
            const parsed = Number(rawSourceUserId)
            if (!Number.isSafeInteger(parsed) || parsed <= 0) {
              throw new PreviewError(400, 'Invalid source_user_id', 'INVALID_SOURCE_USER_ID')
            }
            sourceUserId = parsed
          }
          const search = (query.get('search') || '').trim().toLowerCase()
          const startAt = (query.get('start_at') || '').trim()
          const endAt = (query.get('end_at') || '').trim()
          const startMs = startAt ? Date.parse(startAt.includes('T') ? startAt : `${startAt}T00:00:00Z`) : Number.NaN
          const endMs = endAt ? Date.parse(endAt.includes('T') ? endAt : `${endAt}T23:59:59.999Z`) : Number.NaN
          const filtered = data.affiliateRecords.filter((item) => {
            if (action && item.action !== action) return false
            if (sourceType && item.source_type !== sourceType) return false
            if (status && item.status !== status) return false
            if (sourceUserId !== null && item.source_user_id !== sourceUserId) return false
            if (search) {
              const hay = `${item.invitee_email} ${item.invitee_username}`.toLowerCase()
              if (!hay.includes(search)) return false
            }
            const ts = Date.parse(item.created_at)
            if (Number.isFinite(startMs) && ts < startMs) return false
            if (Number.isFinite(endMs) && ts > endMs) return false
            return true
          })
          const paged = page(
            sort(filtered, query, ['created_at', 'amount', 'order_amount', 'frozen_until'], 'created_at'),
            query,
          )
          const totalAccrued = data.affiliateRecords
            .filter(r => r.action === 'accrue')
            .reduce((sum, r) => sum + Math.abs(r.amount), 0)
          const totalTransferred = data.affiliateRecords
            .filter(r => r.action === 'transfer')
            .reduce((sum, r) => sum + Math.abs(r.amount), 0)
          const totalReversed = data.affiliateRecords
            .filter(r => r.action === 'refund_reversal')
            .reduce((sum, r) => sum + Math.abs(r.amount), 0)
          return {
            ...paged,
            summary: {
              total_accrued: Math.round(totalAccrued * 100) / 100,
              total_transferred: Math.round(totalTransferred * 100) / 100,
              total_reversed: Math.round(totalReversed * 100) / 100,
              frozen_amount: data.affiliateDetail.aff_frozen_quota,
              available_amount: data.affiliateDetail.aff_quota,
            },
          }
        }
        if (path === '/api/v1/user/balance-notify/status') {
          const demoState = (query.get('demo_state') || 'tracking').trim()
          const tiers = [60, 30, 20, 10, 5]
          const totalRecharged = Number(data.user.total_recharged ?? 320)
          const thresholdType = data.user.balance_notify_threshold_type === 'percentage' ? 'percentage' : 'fixed'
          const sysDefault = Number(settings.balance_low_notify_threshold ?? 20)
          const customThreshold = data.user.balance_notify_threshold ?? null
          const rawThr = customThreshold && customThreshold > 0 ? customThreshold : sysDefault
          const effectiveThreshold = thresholdType === 'percentage' && totalRecharged > 0
            ? Math.round((totalRecharged * rawThr) / 100 * 100) / 100
            : rawThr
          const nowMs = Date.now()
          const presets: Record<string, {
            balance: number
            burn: number
            s10: number
            s60: number
            buckets: number
            eta: number | null
            cooldownSec: number
            status: string
            sent: number[]
            skipped: number[]
          }> = {
            idle: { balance: data.user.balance, burn: 0, s10: 0, s60: 0.12, buckets: 2, eta: null, cooldownSec: 0, status: 'idle', sent: [], skipped: [] },
            warming_up: { balance: data.user.balance, burn: 0, s10: 0.03, s60: 0.03, buckets: 1, eta: null, cooldownSec: 0, status: 'warming_up', sent: [], skipped: [] },
            tracking: { balance: data.user.balance, burn: 28.4, s10: 5.1, s60: 26.8, buckets: 41, eta: 44.5, cooldownSec: 0, status: 'tracking', sent: [60], skipped: [] },
            critical: { balance: 3.65, burn: 27.2, s10: 4.8, s60: 24.5, buckets: 38, eta: 8.1, cooldownSec: 1120, status: 'critical', sent: [10], skipped: [60, 30, 20] },
            below_threshold: { balance: 14.2, burn: 6.4, s10: 1.2, s60: 6.1, buckets: 19, eta: 133, cooldownSec: 1460, status: 'below_threshold', sent: [], skipped: [] },
            exhausted: { balance: 0, burn: 18.5, s10: 2.9, s60: 17.6, buckets: 33, eta: 0, cooldownSec: 1620, status: 'exhausted', sent: [], skipped: [] },
          }
          const preset = presets[demoState] || presets.tracking!
          return {
            enabled: Boolean(data.user.balance_notify_enabled ?? true),
            global_enabled: Boolean(settings.balance_low_notify_enabled ?? true),
            balance: preset.balance,
            total_recharged: totalRecharged,
            threshold_type: thresholdType,
            custom_threshold: customThreshold,
            system_default_threshold: sysDefault,
            effective_threshold: effectiveThreshold,
            cooldown_minutes: Math.max(30, Number(settings.balance_low_notify_cooldown_minutes ?? 30)),
            cooldown_until: preset.cooldownSec > 0 ? new Date(nowMs + preset.cooldownSec * 1000).toISOString() : null,
            cooldown_remaining_seconds: preset.cooldownSec,
            runway_enabled: settings.balance_low_notify_runway_enabled !== false,
            runway_tiers: tiers,
            burn_rate_per_hour: preset.burn,
            spend_10m: preset.s10,
            spend_60m: preset.s60,
            active_buckets_60m: preset.buckets,
            eta_minutes: preset.eta,
            status: preset.status,
            active_tiers: tiers.map((tier) => ({
              tier_minutes: tier,
              status: preset.sent.includes(tier)
                ? 'sent'
                : preset.skipped.includes(tier)
                  ? 'superseded'
                  : 'pending',
              sent_at: preset.sent.includes(tier) ? new Date(nowMs - 4 * 60_000).toISOString() : null,
            })),
            channels: {
              email: {
                global_enabled: true,
                configured: Boolean(data.user.email),
                enabled: Boolean(data.user.balance_notify_enabled ?? true) && Boolean(data.user.email),
                ready: Boolean(data.user.balance_notify_enabled ?? true) && Boolean(data.user.email),
              },
              bark: {
                global_enabled: settings.bark_notify_enabled !== false,
                configured: demoBarkSettings.configured,
                enabled: demoBarkSettings.enabled,
                ready: settings.bark_notify_enabled !== false && demoBarkSettings.configured && demoBarkSettings.enabled,
              },
              feishu: {
                global_enabled: settings.feishu_notify_enabled !== false,
                configured: demoNotifyChannels.feishu.configured,
                enabled: demoNotifyChannels.feishu.enabled,
                ready: settings.feishu_notify_enabled !== false && demoNotifyChannels.feishu.configured && demoNotifyChannels.feishu.enabled,
              },
              wecom: {
                global_enabled: settings.wecom_notify_enabled !== false,
                configured: demoNotifyChannels.wecom.configured,
                enabled: demoNotifyChannels.wecom.enabled,
                ready: settings.wecom_notify_enabled !== false && demoNotifyChannels.wecom.configured && demoNotifyChannels.wecom.enabled,
              },
            },
            updated_at: new Date(nowMs).toISOString(),
          }
        }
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
            enabled: false, required: false, cutoff: '2026-01-01T00:00:00Z',
            active_key_count: activeCount, compliant_key_count: activeCount, pending_key_count: 0,
            reason: '', remediation_path: '/keys', risk_ack_enabled: false, risk_ack_hours: 24,
          }
          return gate
        }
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
        if (path === '/api/v1/usage/exports') {
          return { items: copy(demoUsageExportJobs.filter(item => item.scope === 'user')) }
        }
        if (path === '/api/v1/usage/errors') {
          const baseTime = now.getTime() - 4 * MIN_MS
          const demoKey = data.keys[0]
          const demoGroup = data.groups[0]
          const retryId = 9001
          const sharedRequestId = '2026121814552091846273915a7c9e2f'
          const retryAttemptsDesc = [
            {
              id: retryId,
              row_key: `${retryId}:2`,
              request_id: sharedRequestId,
              created_at: new Date(baseTime + 1000).toISOString(),
              model: 'claude-sonnet-4-5',
              inbound_endpoint: '/v1/messages',
              status_code: 400,
              category: 'invalid_request',
              platform: 'anthropic',
              message: 'invalid request',
              key_name: demoKey?.name || 'Production Key',
              key_deleted: false,
              client_ip: '203.0.113.42',
              group_name: demoGroup?.name || 'Claude Pro',
              request_type: 2,
              stream: true,
              user_agent: 'claude-cli/2.1.0',
              duration_ms: 1000,
              attempt_index: 2,
              attempt_total: 2,
            },
            {
              id: retryId,
              row_key: `${retryId}:1`,
              request_id: sharedRequestId,
              created_at: new Date(baseTime + 420).toISOString(),
              model: 'claude-sonnet-4-5',
              inbound_endpoint: '/v1/messages',
              status_code: 429,
              category: 'rate_limit',
              platform: 'anthropic',
              message: 'Number of request tokens has exceeded your rate limit',
              key_name: demoKey?.name || 'Production Key',
              key_deleted: false,
              client_ip: '203.0.113.42',
              group_name: demoGroup?.name || 'Claude Pro',
              request_type: 2,
              stream: true,
              user_agent: 'claude-cli/2.1.0',
              duration_ms: 420,
              attempt_index: 1,
              attempt_total: 2,
            },
          ]
          const singleRow = {
            id: 9002,
            row_key: '9002',
            request_id: '2026121814481041209834128b3d1a4c',
            created_at: new Date(baseTime - 7 * MIN_MS).toISOString(),
            model: 'gpt-5',
            inbound_endpoint: '/v1/responses',
            status_code: 502,
            category: 'upstream',
            platform: 'openai',
            message: 'Upstream service temporarily unavailable',
            key_name: demoKey?.name || 'Production Key',
            key_deleted: false,
            client_ip: '203.0.113.42',
            group_name: data.groups[1]?.name || demoGroup?.name || 'OpenAI Plus',
            request_type: 1,
            stream: false,
            user_agent: 'codex-cli/0.18.0',
            duration_ms: 680,
          }
          const sortOrder = (query.get('sort_order') || 'desc').toLowerCase()
          const expanded = sortOrder === 'asc'
            ? [singleRow, retryAttemptsDesc[1], retryAttemptsDesc[0]]
            : [retryAttemptsDesc[0], retryAttemptsDesc[1], singleRow]
          const modelQ = (query.get('model') || '').trim().toLowerCase()
          const statusQ = query.get('status_code')?.trim() || ''
          const categoryQ = query.get('category')?.trim() || ''
          const reqIdQ = (query.get('request_id') || '').trim().toLowerCase()
          const filtered = expanded.filter((item) => {
            if (modelQ && !item.model.toLowerCase().includes(modelQ)) return false
            if (statusQ && String(item.status_code) !== statusQ) return false
            if (categoryQ && item.category !== categoryQ) return false
            if (reqIdQ && !item.request_id.toLowerCase().includes(reqIdQ)) return false
            return true
          })
          const uniqueRequests = new Set(filtered.map(item => item.id)).size
          const size = integer(query.get('page_size'), 20, 100)
          const currentPage = integer(query.get('page'), 1, 10_000)
          return {
            items: filtered,
            total: uniqueRequests,
            page: currentPage,
            page_size: size,
            pages: Math.max(1, Math.ceil(uniqueRequests / size)),
          }
        }
        const userErrorDetailMatch = path.match(/^\/api\/v1\/usage\/errors\/(\d+)$/)
        if (userErrorDetailMatch) {
          const id = Number(userErrorDetailMatch[1])
          const rawAttempt = query.get('attempt')?.trim() || ''
          let attempt = 0
          if (rawAttempt !== '') {
            const parsed = Number(rawAttempt)
            if (!Number.isInteger(parsed) || parsed <= 0) {
              throw new PreviewError(400, 'Invalid attempt')
            }
            if (parsed > 100) {
              throw new PreviewError(404, '错误记录不存在')
            }
            attempt = parsed
          }
          const baseTime = now.getTime() - 4 * MIN_MS
          const demoKey = data.keys[0]
          const demoGroup = data.groups[0]
          if (id === 9001) {
            const attempts = [
              {
                id: 9001,
                row_key: '9001:1',
                request_id: '2026121814552091846273915a7c9e2f',
                created_at: new Date(baseTime + 420).toISOString(),
                model: 'claude-sonnet-4-5',
                inbound_endpoint: '/v1/messages',
                status_code: 429,
                upstream_status_code: 429,
                category: 'rate_limit',
                platform: 'anthropic',
                message: 'Number of request tokens has exceeded your rate limit',
                error_body: JSON.stringify({
                  type: 'error',
                  error: {
                    type: 'rate_limit_error',
                    message: 'Number of request tokens has exceeded your rate limit',
                  },
                }),
                key_name: demoKey?.name || 'Production Key',
                key_deleted: false,
                client_ip: '203.0.113.42',
                group_name: demoGroup?.name || 'Claude Pro',
                request_type: 2,
                stream: true,
                user_agent: 'claude-cli/2.1.0',
                duration_ms: 420,
                attempt_index: 1,
                attempt_total: 2,
              },
              {
                id: 9001,
                row_key: '9001:2',
                request_id: '2026121814552091846273915a7c9e2f',
                created_at: new Date(baseTime + 1000).toISOString(),
                model: 'claude-sonnet-4-5',
                inbound_endpoint: '/v1/messages',
                status_code: 400,
                upstream_status_code: 400,
                category: 'invalid_request',
                platform: 'anthropic',
                message: 'invalid request',
                error_body: JSON.stringify({
                  type: 'error',
                  error: {
                    type: 'invalid_request_error',
                    message: 'invalid request',
                  },
                }),
                key_name: demoKey?.name || 'Production Key',
                key_deleted: false,
                client_ip: '203.0.113.42',
                group_name: demoGroup?.name || 'Claude Pro',
                request_type: 2,
                stream: true,
                user_agent: 'claude-cli/2.1.0',
                duration_ms: 1000,
                attempt_index: 2,
                attempt_total: 2,
              },
            ]
            if (attempt > attempts.length) {
              throw new PreviewError(404, '错误记录不存在')
            }
            return attempts[attempt === 0 ? attempts.length - 1 : attempt - 1]
          }
          if (id === 9002) {
            if (attempt > 1) {
              throw new PreviewError(404, '错误记录不存在')
            }
            return {
              id: 9002,
              row_key: '9002',
              request_id: '2026121814481041209834128b3d1a4c',
              created_at: new Date(baseTime - 7 * MIN_MS).toISOString(),
              model: 'gpt-5',
              inbound_endpoint: '/v1/responses',
              status_code: 502,
              upstream_status_code: 502,
              category: 'upstream',
              platform: 'openai',
              message: 'Upstream service temporarily unavailable',
              error_body: JSON.stringify({
                error: {
                  type: 'upstream_error',
                  message: 'Upstream service temporarily unavailable',
                },
              }),
              key_name: demoKey?.name || 'Production Key',
              key_deleted: false,
              client_ip: '203.0.113.42',
              group_name: data.groups[1]?.name || demoGroup?.name || 'OpenAI Plus',
              request_type: 1,
              stream: false,
              user_agent: 'codex-cli/0.18.0',
              duration_ms: 680,
            }
          }
          throw new PreviewError(404, '错误记录不存在')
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
      if (method === 'POST' && path === '/api/v1/admin/accounts/cache-stats/batch') {
        if (!Array.isArray(body.account_ids) || body.account_ids.some(id => !Number.isSafeInteger(id))) throw new PreviewError(422, '无效的账号列表')
        const rawWindow = Number(body.window_minutes ?? 5)
        const windowMinutes = rawWindow === 15 || rawWindow === 60 ? rawWindow : 5
        const groupId = Number(body.group_id ?? 0) > 0 ? Number(body.group_id) : 0
        const scale = windowMinutes === 60 ? 10 : windowMinutes === 15 ? 3 : 1
        const profiles: Array<{ reqs: number; hitRatio: number; cacheRate: number; inTok: number; ccTok: number }> = [
          { reqs: 514, hitRatio: 0.81, cacheRate: 0.742, inTok: 15_300_000, ccTok: 0 },
          { reqs: 244, hitRatio: 0.64, cacheRate: 0.465, inTok: 9_550_000, ccTok: 0 },
          { reqs: 102, hitRatio: 0.56, cacheRate: 0.268, inTok: 5_880_000, ccTok: 0 },
          { reqs: 38, hitRatio: 0.87, cacheRate: 0.796, inTok: 924_000, ccTok: 120_000 },
          { reqs: 3, hitRatio: 0.33, cacheRate: 0.18, inTok: 112_000, ccTok: 0 },
          { reqs: 0, hitRatio: 0, cacheRate: 0, inTok: 0, ccTok: 0 },
        ]
        const stats = Object.fromEntries(body.account_ids.map((id, idx) => {
          const p = profiles[(Number(id) + idx) % profiles.length]
          const requests = p.reqs * scale
          if (requests === 0) {
            return [String(id), {
              requests: 0,
              cache_hit_requests: 0,
              input_tokens: 0,
              cache_read_tokens: 0,
              cache_creation_tokens: 0,
              cache_rate: null,
              request_hit_rate: null,
            }]
          }
          const cacheHitRequests = Math.round(requests * p.hitRatio)
          const inputTokens = p.inTok * scale
          const cacheCreationTokens = p.ccTok * scale
          const cacheReadTokens = Math.round(((inputTokens + cacheCreationTokens) * p.cacheRate) / Math.max(0.01, 1 - p.cacheRate))
          const denom = inputTokens + cacheCreationTokens + cacheReadTokens
          return [String(id), {
            requests,
            cache_hit_requests: cacheHitRequests,
            input_tokens: inputTokens,
            cache_read_tokens: cacheReadTokens,
            cache_creation_tokens: cacheCreationTokens,
            cache_rate: denom > 0 ? cacheReadTokens / denom : null,
            request_hit_rate: requests > 0 ? cacheHitRequests / requests : null,
          }]
        }))
        return { window_minutes: windowMinutes, group_id: groupId, stats, computed_at: data.now }
      }
      if (method === 'POST' && path === '/api/v1/admin/accounts/upstream-billing-probe/batch') {
        const ids = Array.isArray(body.account_ids) ? body.account_ids.filter((id): id is number => Number.isSafeInteger(id)) : []
        const nowIso = new Date().toISOString()
        const freshIso = new Date(Date.now() + 90 * 60_000).toISOString()
        const nextIso = new Date(Date.now() + 30 * 60_000).toISOString()
        const results = ids.map(id => {
          const acc = data.adminAccounts.find(item => item.id === id)
          if (!acc || acc.type !== 'apikey') return { account_id: id, error: 'account is not an API key account' }
          const prev = acc.extra?.upstream_billing_probe as Record<string, unknown> | undefined
          const prevBal = (prev?.balance ?? {}) as Record<string, unknown>
          const nextSnap = {
            ...(prev ?? {}),
            status: prev?.status === 'unsupported' ? 'unsupported' : 'ok',
            received_at: nowIso,
            fresh_until: freshIso,
            last_attempt_at: nowIso,
            next_probe_at: nextIso,
            error_code: undefined,
            last_error: undefined,
            ...(prevBal && Object.keys(prevBal).length > 0 ? {
              balance: {
                ...prevBal,
                status: prevBal.status === 'unsupported' ? 'unsupported' : 'ok',
                received_at: nowIso,
                fresh_until: freshIso,
                last_attempt_at: nowIso,
                next_probe_at: nextIso,
                http_status: 200,
                last_error: undefined,
                retry_count: 0,
              },
            } : {}),
          }
          acc.extra = { ...(acc.extra ?? {}), upstream_billing_probe: nextSnap as never }
          return { account_id: id, snapshot: copy(nextSnap) }
        })
        return { results }
      }
      const probeAdminMatch = method === 'POST' ? path.match(/^\/api\/v1\/admin\/accounts\/(\d+)\/upstream-billing-probe$/) : null
      if (probeAdminMatch) {
        const accountId = Number(probeAdminMatch[1])
        const acc = data.adminAccounts.find(item => item.id === accountId)
        if (!acc) throw new PreviewError(404, '本地演示账号不存在')
        if (acc.type !== 'apikey') throw new PreviewError(400, '仅 API Key 账号支持上游计费探测')
        const nowIso = new Date().toISOString()
        const freshIso = new Date(Date.now() + 90 * 60_000).toISOString()
        const nextIso = new Date(Date.now() + 30 * 60_000).toISOString()
        const prev = acc.extra?.upstream_billing_probe as Record<string, unknown> | undefined
        const prevBal = (prev?.balance ?? {}) as Record<string, unknown>
        const nextSnap = {
          ...(prev ?? {
            upstream_kind: 'sub2api',
            data: {
              object: 'sub2api.key_billing', schema_version: 1, billing_scope: 'token',
              group_rate_multiplier: acc.rate_multiplier ?? 1, resolved_rate_multiplier: acc.rate_multiplier ?? 1,
              peak_rate_enabled: false, effective_rate_multiplier: acc.rate_multiplier ?? 1, observed_at: nowIso,
            },
          }),
          status: prev?.status === 'unsupported' ? 'unsupported' : 'ok',
          received_at: nowIso,
          fresh_until: freshIso,
          last_attempt_at: nowIso,
          next_probe_at: nextIso,
          error_code: undefined,
          last_error: undefined,
          balance: Object.keys(prevBal).length > 0
            ? {
                ...prevBal,
                status: prevBal.status === 'unsupported' ? 'unsupported' : 'ok',
                received_at: nowIso,
                fresh_until: freshIso,
                last_attempt_at: nowIso,
                next_probe_at: nextIso,
                http_status: 200,
                last_error: undefined,
                retry_count: 0,
              }
            : {
                status: 'ok', source: 'sub2api_usage', received_at: nowIso, fresh_until: freshIso,
                last_attempt_at: nowIso, next_probe_at: nextIso, http_status: 200,
                data: { is_valid: true, mode: 'unrestricted', balance_scope: 'wallet', unit: 'USD', remaining: 520.0, wallet_balance: 520.0 },
              },
        }
        acc.extra = { ...(acc.extra ?? {}), upstream_billing_probe: nextSnap as never }
        return { account_id: accountId, snapshot: copy(nextSnap) }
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
      if (method === 'POST' && path === '/api/v1/crypto/deposits/verify-tx') {
        if (!demoCryptoConfig.enabled) throw new PreviewError(403, '链上充值通道未开启')
        const chain = String(body.chain || '').trim().toLowerCase()
        const rawHash = String(body.tx_hash || '').trim()
        const enabledChains = new Set(demoCryptoConfig.chains)
        if (!enabledChains.has(chain)) {
          throw new PreviewError(400, '不支持或未启用的充值网络')
        }
        if (!isValidDepositTxHash(chain, rawHash)) {
          throw new PreviewError(
            400,
            isSolanaChain(chain)
              ? 'Solana 交易签名格式无效，请输入 80–96 位区分大小写的 Base58 签名'
              : '交易哈希格式无效，请输入 0x 开头的 64 位十六进制哈希'
          )
        }
        // Preserve original Base58 case for Solana; lowercase only EVM hashes.
        const txHash = normalizeDepositTxHash(chain, rawHash)
        const existingDeposit = [...demoVerifiedDepositHistory, ...buildDemoSeededDepositHistory()].find(
          row => row.chain === chain && (isSolanaChain(chain) ? row.tx_hash === txHash : row.tx_hash.toLowerCase() === txHash)
        )
        const defaultRequiredConfs = isSolanaChain(chain) ? 1 : chain === 'ethereum' ? 12 : chain === 'polygon' ? 5 : chain === 'plasma' ? (demoCryptoConfig.confirmations.plasma ?? 5) : 3
        if (existingDeposit) {
          const reqConfs = existingDeposit.required_confirmations ?? defaultRequiredConfs
          if (existingDeposit.status === 'pending') {
            return {
              status: 'pending',
              chain,
              tx_hash: txHash,
              token: existingDeposit.token,
              amount: existingDeposit.amount,
              confirmations: existingDeposit.confirmations ?? 1,
              required_confirmations: reqConfs,
            }
          }
          return {
            status: 'already_credited',
            chain,
            tx_hash: txHash,
            token: existingDeposit.token,
            amount: existingDeposit.amount,
            credited: existingDeposit.credited,
            provisional: Boolean(existingDeposit.provisional),
            confirmations: existingDeposit.confirmations ?? reqConfs,
            required_confirmations: reqConfs,
          }
        }
        if (txHash.endsWith('0000') || (isSolanaChain(chain) && txHash.endsWith('NotFound'))) {
          return { status: 'not_found_yet', chain, tx_hash: txHash }
        }
        if (txHash.endsWith('1111')) {
          return { status: 'below_min', chain, tx_hash: txHash, token: 'USDT', amount: '0.1', min_amount: demoCryptoConfig.credit_min_amount, reason: 'below_min' }
        }
        const requiredConfs = defaultRequiredConfs
        if (txHash.endsWith('2222')) {
          return { status: 'pending', chain, tx_hash: txHash, token: 'USDT', amount: '25', confirmations: 1, required_confirmations: requiredConfs }
        }
        const baseRate = demoCryptoConfig.credit_rate_mode === 'okx_c2c' ? 6.617 : demoCryptoConfig.credit_multiplier
        const effectiveRate = Number((baseRate * (1 + (demoCryptoConfig.credit_bonus_percent ?? 0) / 100)).toFixed(5))
        const credited = Number((20 * effectiveRate).toFixed(3))
        const isProvisional = chain === 'bsc'
        demoVerifiedDepositHistory.unshift({
          chain,
          tx_hash: txHash,
          token: 'USDT',
          amount: '20',
          status: isProvisional ? 'provisional' : 'credited',
          credited,
          credited_known: true,
          provisional: isProvisional,
          confirmations: isProvisional ? 1 : requiredConfs,
          required_confirmations: requiredConfs,
          created_at: new Date().toISOString(),
        })
        data.user.balance = Number((data.user.balance + credited).toFixed(3))
        return {
          status: isProvisional ? 'provisional' : 'credited',
          chain,
          tx_hash: txHash,
          token: 'USDT',
          amount: '20',
          credited,
          provisional: isProvisional,
          confirmations: isProvisional ? 1 : requiredConfs,
          required_confirmations: requiredConfs,
        }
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
        return { invoice: stripUserInvoiceSubsiteMeta(created), idempotent_replay: false }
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
          syncInvoiceLinkedRecords(Number(found.id), { status: 'COMPLETED', downloadable: true })
        }
        return stripUserInvoiceSubsiteMeta(found)
      }
      const adminInvAction = path.match(/^\/api\/v1\/admin\/payment\/invoices\/(\d+)\/(approve|reject|sync|cancel)$/)
      if (method === 'POST' && adminInvAction) {
        const found = demoInvoices.find(i => Number(i.id) === Number(adminInvAction[1]))
        if (!found) throw new PreviewError(404, '本地演示发票记录不存在')
        const action = adminInvAction[2]
        const invoiceId = Number(found.id)
        const refundAndRelease = () => {
          const refundAmt = Number(found.fee_balance_amount || 0)
          if (found.fee_deducted && !found.fee_refunded && refundAmt > 0) {
            data.user.balance = Number((data.user.balance + refundAmt).toFixed(4))
            found.fee_refunded = true
          }
          syncInvoiceLinkedRecords(invoiceId)
          for (const key of ['orders', 'redeem_items'] as const) {
            if (Array.isArray(found[key])) for (const item of found[key] as Array<{ active?: boolean }>) item.active = false
          }
        }
        if (action === 'approve') {
          found.status = 'QUEUED'
          found.upstream_invoice_id = `inv_demo_${found.id}`
          found.upstream_status = 'QUEUED'
          syncInvoiceLinkedRecords(invoiceId, { status: 'QUEUED' })
        } else if (action === 'sync') {
          if (['QUEUED', 'PENDING', 'SUBMITTING', 'UNKNOWN'].includes(String(found.status))) {
            found.status = 'COMPLETED'
            found.upstream_invoice_id = found.upstream_invoice_id || `inv_demo_${found.id}`
            found.upstream_status = 'COMPLETED'
            found.downloadable = true
            syncInvoiceLinkedRecords(invoiceId, { status: 'COMPLETED', downloadable: true })
          }
        } else if (action === 'reject') {
          found.status = 'REJECTED'
          found.reject_reason = String(body.reason || '管理员拒绝')
          refundAndRelease()
        } else if (action === 'cancel') {
          if (!['PENDING_REVIEW', 'QUEUED', 'PENDING', 'SUBMITTING', 'UNKNOWN'].includes(String(found.status))) {
            throw new PreviewError(409, 'invoice request cannot be cancelled in its current state', 'INVOICE_CANNOT_CANCEL')
          }
          found.status = 'CANCELLED'
          refundAndRelease()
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
        const nextId = (data.affiliateRecords[0]?.id ?? 970100) + 1
        data.affiliateRecords.unshift({
          id: nextId,
          action: 'transfer',
          source_type: 'transfer',
          status: 'transferred',
          amount: -Math.abs(amount),
          order_amount: null,
          source_user_id: null,
          invitee_email: '',
          invitee_username: '',
          frozen_until: null,
          balance_after: data.user.balance,
          available_quota_after: data.affiliateDetail.aff_quota,
          frozen_quota_after: data.affiliateDetail.aff_frozen_quota,
          history_quota_after: data.affiliateDetail.aff_history_quota,
          snapshot_available: true,
          created_at: now.toISOString(),
        })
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
          ticket: makeTicketRecord({
            id: ticketId, user_id: isAdminRoute ? Number(body.user_id || data.user.id) : data.user.id,
            subject: typeof body.subject === 'string' && body.subject.trim() ? body.subject.trim() : '新工单',
            contact: typeof body.contact === 'string' ? body.contact.trim() : data.user.email,
            category: typeof body.category === 'string' && body.category ? body.category : 'other',
            priority: typeof body.priority === 'string' && body.priority ? body.priority : 'normal',
            status: isAdminRoute ? 'waiting_user' : 'open', assignee_id: isAdminRoute ? 1 : null,
            assignee_name: isAdminRoute ? '本地预览管理员' : '',
            created_at: ts, updated_at: ts, last_message_at: ts, last_message_preview: content, last_message_id: msgId,
          }),
          messages: [makeTicketMsg(msgId, ticketId, isAdminRoute, content, ts, attachments)],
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
        entry.messages.push(makeTicketMsg(msgId, Number(entry.ticket.id), isAdminRoute, content, ts, attachments))
        Object.assign(entry.ticket, { last_message_id: msgId, last_message_at: ts, updated_at: ts, last_message_preview: content })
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
        const hasMaxOutputCapPatch = Object.keys(body).some(k => k.startsWith('max_output_tokens_'))
        const hasRegistrationIPLimitPatch = Object.keys(body).some(k => k.startsWith('registration_ip_limit_'))
        const hasAffiliateWithdrawalPatch =
          'affiliate_withdrawal_enabled' in body ||
          'affiliate_withdrawal_auto_approve' in body ||
          'affiliate_min_withdrawal_amount' in body
        const hasPricingGuardPatch = 'billing_pricing_guard_settings' in body
        if (!('payment_recharge_center_enabled' in body) && !hasInvoicePatch && !hasFeatureTogglePatch && !hasZeroOutputPatch && !hasMaxOutputCapPatch && !hasRegistrationIPLimitPatch && !hasAffiliateWithdrawalPatch && !hasPricingGuardPatch) throw new PreviewError(405, '演示不支持修改其他系统设置')
        if (hasAffiliateWithdrawalPatch) {
          if ('affiliate_withdrawal_enabled' in body) {
            if (typeof body.affiliate_withdrawal_enabled !== 'boolean') {
              throw new PreviewError(422, 'affiliate_withdrawal_enabled 必须是布尔值')
            }
            subsiteMock.setAffiliateWithdrawalSettings({ enabled: body.affiliate_withdrawal_enabled })
            settings.affiliate_withdrawal_enabled = body.affiliate_withdrawal_enabled
          }
          if ('affiliate_withdrawal_auto_approve' in body) {
            if (typeof body.affiliate_withdrawal_auto_approve !== 'boolean') {
              throw new PreviewError(422, 'affiliate_withdrawal_auto_approve 必须是布尔值')
            }
            subsiteMock.setAffiliateWithdrawalSettings({ autoApprove: body.affiliate_withdrawal_auto_approve })
          }
          if ('affiliate_min_withdrawal_amount' in body) {
            const minAmt = Number(body.affiliate_min_withdrawal_amount)
            if (!Number.isFinite(minAmt) || minAmt < 1 || minAmt > 100000) {
              throw new PreviewError(422, '最低提现门槛须为 1 至 100000 之间的数字')
            }
            subsiteMock.setAffiliateWithdrawalSettings({ minAmount: minAmt })
          }
        }
        if (typeof body.registration_ip_limit_enabled === 'boolean') {
          demoRegistrationIPLimitSettings.registration_ip_limit_enabled = body.registration_ip_limit_enabled
        }
        if (typeof body.registration_ip_limit_count === 'number' && Number.isFinite(body.registration_ip_limit_count)) {
          demoRegistrationIPLimitSettings.registration_ip_limit_count = Math.min(1000, Math.max(1, Math.trunc(body.registration_ip_limit_count)))
        }
        if (typeof body.registration_ip_limit_window_hours === 'number' && Number.isFinite(body.registration_ip_limit_window_hours)) {
          demoRegistrationIPLimitSettings.registration_ip_limit_window_hours = Math.min(8760, Math.max(0, Math.trunc(body.registration_ip_limit_window_hours)))
        }
        if (hasPricingGuardPatch && body.billing_pricing_guard_settings && typeof body.billing_pricing_guard_settings === 'object') {
          const next = body.billing_pricing_guard_settings as Record<string, unknown>
          if (next.mode === 'legacy' || next.mode === 'allow_warn' || next.mode === 'reject') {
            demoBillingPricingGuardSettings.mode = next.mode
          }
          if (next.fallback_policy === 'default' || next.fallback_policy === 'strict' || next.fallback_policy === 'mapping_chain') {
            demoBillingPricingGuardSettings.fallback_policy = next.fallback_policy
          }
          if (Array.isArray(next.free_models)) {
            demoBillingPricingGuardSettings.free_models = next.free_models.filter((item): item is string => typeof item === 'string' && item.trim().length > 0)
          }
          if (next.group_overrides && typeof next.group_overrides === 'object') {
            demoBillingPricingGuardSettings.group_overrides = { ...(next.group_overrides as typeof demoBillingPricingGuardSettings.group_overrides) }
          }
        }
        if (typeof body.max_output_tokens_cap_enabled === 'boolean') {
          demoMaxOutputTokensCapSettings.max_output_tokens_cap_enabled = body.max_output_tokens_cap_enabled
        }
        if (typeof body.max_output_tokens_global_cap === 'number' && Number.isFinite(body.max_output_tokens_global_cap)) {
          demoMaxOutputTokensCapSettings.max_output_tokens_global_cap = Math.min(10000000, Math.max(1024, Math.trunc(body.max_output_tokens_global_cap)))
        }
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
        if (typeof body.invoice_auto_approve_enabled === 'boolean') demoInvoiceConfig.invoice_auto_approve_enabled = body.invoice_auto_approve_enabled
        if (typeof body.invoice_auto_approve_max_amount_cny === 'number') demoInvoiceConfig.invoice_auto_approve_max_amount_cny = body.invoice_auto_approve_max_amount_cny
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
      if (method === 'PUT' && path === '/api/v1/user') {
        if ('username' in body) {
          if (typeof body.username !== 'string' || !body.username.trim() || body.username.length > 100) throw new PreviewError(422, '演示用户名须为 1 至 100 个字符')
          data.user.username = body.username.trim()
        }
        if ('avatar_url' in body) data.user.avatar_url = typeof body.avatar_url === 'string' && body.avatar_url ? body.avatar_url : null
        if ('balance_notify_enabled' in body) data.user.balance_notify_enabled = body.balance_notify_enabled === true
        if ('balance_notify_threshold_type' in body) {
          const tType = typeof body.balance_notify_threshold_type === 'string' ? body.balance_notify_threshold_type.trim().toLowerCase() : ''
          if (tType !== '' && tType !== 'fixed' && tType !== 'percentage') {
            throw new PreviewError(400, 'balance_notify_threshold_type must be fixed or percentage')
          }
          data.user.balance_notify_threshold_type = (tType || 'fixed') as 'fixed' | 'percentage'
        }
        if ('balance_notify_threshold' in body) {
          const threshold = body.balance_notify_threshold
          if (threshold !== null && (typeof threshold !== 'number' || !Number.isFinite(threshold) || threshold < 0)) {
            throw new PreviewError(400, '演示提醒阈值无效')
          }
          if (threshold !== null && data.user.balance_notify_threshold_type === 'percentage' && threshold > 100) {
            throw new PreviewError(400, '百分比阈值须在 0 至 100 之间')
          }
          data.user.balance_notify_threshold = (threshold === 0 ? null : threshold) as number | null
        }
        data.user.updated_at = now.toISOString()
        return data.user
      }
      if (method === 'PUT' && path === '/api/v1/user/password') return { message: '本地演示密码未写入任何账户' }
      if (method === 'POST' && path === '/api/v1/user/password/email-code') {
        return { email_masked: 'd***o@kedaya.demo', expires_in_minutes: 15, cooldown_seconds: 60 }
      }
      if (method === 'PUT' && path === '/api/v1/user/password/email') {
        return { message: '本地演示密码未写入任何账户' }
      }
      const adminResetLinkMatch = path.match(/^\/api\/v1\/admin\/users\/(\d+)\/send-password-reset$/)
      if (method === 'POST' && adminResetLinkMatch) {
        const targetId = Number(adminResetLinkMatch[1])
        const target = data.adminUsers.find((u) => u.id === targetId)
        const email = target?.email || 'user@demo.test'
        const atIdx = email.indexOf('@')
        const masked = atIdx > 1 ? `${email[0]}***${email[atIdx - 1]}${email.slice(atIdx)}` : email
        return { user_id: targetId, email_masked: masked, expires_in_minutes: 30 }
      }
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
      if (method === 'POST' && path === '/api/v1/announcements/read-all') {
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
        if (mode !== 'auto' && mode !== 'on' && mode !== 'off') throw new PreviewError(422, '无效的身份验证模式')
        const rank: Record<'off' | 'auto' | 'on', number> = { off: 0, auto: 1, on: 2 }
        if (rank[mode] < rank[createVerificationMode] && !hasVerificationMethod(body)) {
          throw new PreviewError(400, '请先完成身份验证')
        }
        createVerificationMode = mode
        return verificationFactors()
      }
      if (method === 'POST' && path === '/api/v1/user/personal-api-key') {
        if (!hasVerificationMethod(body)) throw new PreviewError(400, '请先完成身份验证', 'VERIFY_REQUIRED')
        const allowWrite = body.allow_api_key_write === true
        const regenerated = demoPersonalApiKey.exists
        const suffix = String(demoPersonalKeySeq++).padStart(8, '0')
        const hexBody = `${suffix}${'a1b2c3d4e5f60718'.repeat(3)}${suffix}`.slice(0, 64)
        const plaintext = `uak_${hexBody}`
        const nowIso = new Date().toISOString()
        demoPersonalApiKey = {
          exists: true, key_prefix: `${plaintext.slice(0, 12)}...${plaintext.slice(-4)}`,
          allow_api_key_write: allowWrite, created_at: nowIso, updated_at: nowIso,
          last_used_at: null, last_used_ip: '', rate_limit_rpm: 240, write_rate_limit_rpm: 60,
        }
        return { key: plaintext, regenerated, status: copy(demoPersonalApiKey) }
      }
      if (method === 'PUT' && path === '/api/v1/user/personal-api-key') {
        if (typeof body.allow_api_key_write !== 'boolean') throw new PreviewError(400, 'Invalid request')
        if (!demoPersonalApiKey.exists) throw new PreviewError(404, 'Personal API key not found', 'PERSONAL_API_KEY_NOT_FOUND')
        const desired = body.allow_api_key_write
        if (desired && !demoPersonalApiKey.allow_api_key_write && !hasVerificationMethod(body)) {
          throw new PreviewError(400, '请先完成身份验证', 'VERIFY_REQUIRED')
        }
        demoPersonalApiKey = { ...demoPersonalApiKey, allow_api_key_write: desired, updated_at: new Date().toISOString() }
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
