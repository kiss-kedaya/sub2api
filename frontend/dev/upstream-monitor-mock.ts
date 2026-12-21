import type {
  PageResult,
  UpstreamAlert,
  UpstreamAlertRule,
  UpstreamMonitorAccount,
  UpstreamMonitorOverview,
  UpstreamRateChange,
  UpstreamTrendPoint,
} from '../src/api/admin/upstreamMonitor'
import type {
  UpstreamAnnouncement,
  UpstreamAPIKey,
  UpstreamAPIKeyGroup,
  UpstreamChannel,
  UpstreamChannelBalanceDetail,
  UpstreamRechargeInfo,
  UpstreamSubscriptionInfo,
  UpstreamSubscriptionUsage,
} from '../src/api/admin/upstreamChannel'
import { DAY_MS, HOUR_MS, MIN_MS, PreviewError, clone } from './mock-kit'

export interface UpstreamMonitorMock {
  handle: (method: string, path: string, query: URLSearchParams, body: Record<string, unknown>) => unknown
}

export function createUpstreamMonitorMock(now: Date): UpstreamMonitorMock {
  const nowMs = now.getTime()
  const iso = (offsetMs: number) => new Date(nowMs + offsetMs).toISOString()

  let nextChannelId = 4
  let nextKeyId = 405
  let nextAnnId = 905

  const accounts: UpstreamMonitorAccount[] = [
    {
      account_id: 101,
      name: 'Star Relay · Claude 主力',
      notes: '主力池 A',
      platform: 'anthropic',
      type: 'apikey',
      status: 'active',
      upstream_kind: 'sub2api',
      balance: 1842.5,
      unlimited: false,
      unit: 'USD',
      balance_status: 'ok',
      balance_read_at: iso(-4 * MIN_MS),
      balance_fresh_until: iso(56 * MIN_MS),
      rate: 0.72,
      rate_status: 'ok',
      rate_synced: 0.72,
      rate_read_at: iso(-4 * MIN_MS),
      rate_sync_enabled: true,
      last_sampled_at: iso(-2 * MIN_MS),
      alert_threshold: 300,
      alert_enabled: true,
      usage: {
        mode: 'unrestricted',
        key_status: 'active',
        plan_name: 'Pro 200',
        unit: 'USD',
        unlimited: false,
        min_remaining_pct: 14.5,
        windows: [
          { window: 'daily', limit: 200, used: 171, remaining: 29, remaining_pct: 14.5, reset_at: iso(8 * HOUR_MS) },
          { window: 'monthly', limit: 3000, used: 1120, remaining: 1880, remaining_pct: 62.7 },
        ],
        expires_at: iso(5 * DAY_MS),
        received_at: iso(-4 * MIN_MS),
        status: 'ok',
      },
    },
    {
      account_id: 102,
      name: 'Nova NewAPI · OpenAI Key-1',
      notes: '同钱包共享',
      platform: 'openai',
      type: 'apikey',
      status: 'active',
      upstream_kind: 'newapi',
      balance: null,
      wallet_balance: 620.4,
      wallet_status: 'available',
      unit_assumed: true,
      unlimited: true,
      unit: 'USD',
      balance_status: 'ok',
      balance_read_at: iso(-5 * MIN_MS),
      balance_fresh_until: iso(55 * MIN_MS),
      rate: 0.95,
      rate_status: 'ok',
      rate_synced: 0.95,
      rate_read_at: iso(-5 * MIN_MS),
      rate_sync_enabled: true,
      last_sampled_at: iso(-2 * MIN_MS),
      alert_threshold: 100,
      alert_enabled: true,
    },
    {
      account_id: 103,
      name: 'Nova NewAPI · OpenAI Key-2',
      notes: '独立限额子 Key',
      platform: 'openai',
      type: 'apikey',
      status: 'active',
      upstream_kind: 'newapi',
      balance: 48.2,
      wallet_balance: 620.4,
      wallet_status: 'available',
      unit_assumed: true,
      unlimited: false,
      unit: 'USD',
      balance_status: 'ok',
      balance_read_at: iso(-6 * MIN_MS),
      balance_fresh_until: iso(54 * MIN_MS),
      rate: 0.95,
      rate_status: 'ok',
      rate_synced: 0.95,
      rate_read_at: iso(-6 * MIN_MS),
      rate_sync_enabled: false,
      last_sampled_at: iso(-2 * MIN_MS),
      alert_threshold: 60,
      alert_enabled: true,
    },
    {
      account_id: 104,
      name: 'Harbor CNY · DeepSeek 专线',
      notes: '人民币结算',
      platform: 'deepseek',
      type: 'apikey',
      status: 'active',
      upstream_kind: 'sub2api',
      balance: 2480.0,
      unlimited: false,
      unit: 'CNY',
      balance_status: 'ok',
      balance_read_at: iso(-3 * MIN_MS),
      balance_fresh_until: iso(57 * MIN_MS),
      rate: 1.0,
      rate_status: 'ok',
      rate_synced: 1.0,
      rate_read_at: iso(-3 * MIN_MS),
      rate_sync_enabled: true,
      last_sampled_at: iso(-2 * MIN_MS),
      alert_threshold: 500,
      alert_enabled: true,
    },
    {
      account_id: 105,
      name: 'Edge Relay · 故障示例',
      notes: '需检查令牌权限',
      platform: 'openai',
      type: 'apikey',
      status: 'active',
      upstream_kind: 'newapi',
      balance: 312.0,
      wallet_status: 'forbidden',
      unlimited: false,
      unit: 'USD',
      balance_status: 'failed',
      balance_error: 'HTTP 401: invalid access token or expired session cookie',
      balance_read_at: iso(-4 * HOUR_MS),
      balance_fresh_until: iso(-3 * HOUR_MS),
      rate: 1.15,
      rate_status: 'failed',
      rate_sync_enabled: false,
      rate_read_at: iso(-4 * HOUR_MS),
      last_sampled_at: iso(-2 * MIN_MS),
      alert_threshold: 50,
      alert_enabled: true,
    },
    {
      account_id: 106,
      name: 'Cloudflare · Gemini 备用',
      notes: '超时重试中',
      platform: 'gemini',
      type: 'apikey',
      status: 'active',
      upstream_kind: 'sub2api',
      balance: 89.6,
      unlimited: false,
      unit: 'USD',
      balance_status: 'failed',
      balance_error: 'upstream timeout after 15s connecting to billing endpoint',
      balance_read_at: iso(-2 * HOUR_MS),
      balance_fresh_until: iso(-1 * HOUR_MS),
      rate: 0.85,
      rate_status: 'ok',
      rate_sync_enabled: true,
      rate_read_at: iso(-2 * HOUR_MS),
      last_sampled_at: iso(-2 * MIN_MS),
      alert_enabled: false,
    },
    {
      account_id: 107,
      name: 'Atlas · 过期快照',
      platform: 'anthropic',
      type: 'apikey',
      status: 'active',
      upstream_kind: 'sub2api',
      balance: 154.0,
      unlimited: false,
      unit: 'USD',
      balance_status: 'stale',
      balance_error: 'last sample older than freshness TTL (60m)',
      balance_read_at: iso(-95 * MIN_MS),
      balance_fresh_until: iso(-35 * MIN_MS),
      rate: 0.8,
      rate_status: 'ok',
      rate_sync_enabled: false,
      rate_read_at: iso(-95 * MIN_MS),
      last_sampled_at: iso(-2 * MIN_MS),
      alert_enabled: false,
    },
    {
      account_id: 108,
      name: 'QuickAPI · 待探测',
      platform: 'kimi',
      type: 'apikey',
      status: 'active',
      upstream_kind: 'openai_compatible',
      balance: null,
      unlimited: false,
      unit: 'USD',
      balance_status: 'pending',
      balance_read_at: null,
      balance_fresh_until: null,
      rate: null,
      rate_sync_enabled: false,
      rate_read_at: null,
      last_sampled_at: iso(-2 * MIN_MS),
      alert_enabled: false,
    },
    {
      account_id: 109,
      name: 'Official Direct · 不支持探测',
      platform: 'openai',
      type: 'apikey',
      status: 'active',
      upstream_kind: 'official',
      balance: null,
      unlimited: true,
      unit: 'USD',
      balance_status: 'unsupported',
      balance_read_at: null,
      balance_fresh_until: null,
      rate: 1.0,
      rate_status: 'ok',
      rate_sync_enabled: false,
      rate_read_at: iso(-10 * MIN_MS),
      last_sampled_at: iso(-2 * MIN_MS),
      alert_enabled: false,
    },
    {
      account_id: 110,
      name: 'New Sandbox · 未采集',
      platform: 'zhipu',
      type: 'apikey',
      status: 'active',
      upstream_kind: 'custom',
      balance: null,
      unlimited: false,
      unit: 'CNY',
      balance_status: 'unknown',
      balance_read_at: null,
      balance_fresh_until: null,
      rate: null,
      rate_sync_enabled: false,
      rate_read_at: null,
      last_sampled_at: null,
      alert_enabled: false,
    },
  ]

  const alerts: UpstreamAlert[] = [
    {
      id: 501,
      account_id: 103,
      name: 'Nova NewAPI · OpenAI Key-2',
      kind: 'balance_low',
      level: 'warning',
      balance: 48.2,
      threshold: 60,
      unit: 'USD',
      message: '余额 $48.20 低于告警阈值 $60.00',
      created_at: iso(-25 * MIN_MS),
      acked_at: null,
    },
    {
      id: 502,
      account_id: 101,
      name: 'Star Relay · Claude 主力',
      kind: 'quota_low',
      level: 'critical',
      unit: 'USD',
      message: 'Pro 200 日额度仅剩 14.5%（$29.00 / $200.00）',
      created_at: iso(-2 * HOUR_MS),
      acked_at: null,
    },
    {
      id: 503,
      account_id: 101,
      name: 'Star Relay · Claude 主力',
      kind: 'subscription_expiring',
      level: 'warning',
      unit: 'USD',
      message: '套餐 Pro 200 将于 5 天后到期，请提前续费',
      created_at: iso(-12 * HOUR_MS),
      acked_at: null,
    },
    {
      id: 504,
      account_id: 105,
      name: 'Edge Relay · 故障示例',
      kind: 'rate_jump',
      level: 'warning',
      old_rate: 0.9,
      new_rate: 1.15,
      unit: 'USD',
      message: '上游声明倍率从 ×0.9000 上调至 ×1.1500（+27.8%）',
      created_at: iso(-15 * DAY_MS),
      acked_at: null,
    },
    {
      id: 505,
      account_id: 104,
      name: 'Harbor CNY · DeepSeek 专线',
      kind: 'rate_jump',
      level: 'warning',
      old_rate: 0.85,
      new_rate: 1.0,
      unit: 'CNY',
      message: '上游声明倍率从 ×0.8500 上调至 ×1.0000（+17.6%）',
      created_at: iso(-42 * DAY_MS),
      acked_at: null,
    },
    {
      id: 506,
      account_id: 106,
      name: 'Cloudflare · Gemini 备用',
      kind: 'balance_depleted',
      level: 'critical',
      balance: 0,
      threshold: 20,
      unit: 'USD',
      message: '历史归零告警已处理',
      created_at: iso(-10 * DAY_MS),
      acked_at: iso(-9 * DAY_MS),
    },
  ]

  const rules: Record<number, UpstreamAlertRule> = {
    101: { account_id: 101, threshold: 300, unit: 'USD', rate_min_pct: 10, usage_min_pct: 20, expire_days: 7, enabled: true, updated_at: iso(-2 * DAY_MS) },
    102: { account_id: 102, threshold: 100, unit: 'USD', rate_min_pct: 10, usage_min_pct: 20, expire_days: 7, enabled: true, updated_at: iso(-3 * DAY_MS) },
    103: { account_id: 103, threshold: 60, unit: 'USD', rate_min_pct: 10, usage_min_pct: 20, expire_days: 7, enabled: true, updated_at: iso(-3 * DAY_MS) },
    104: { account_id: 104, threshold: 500, unit: 'CNY', rate_min_pct: 15, usage_min_pct: 20, expire_days: 7, enabled: true, updated_at: iso(-4 * DAY_MS) },
  }

  const rateChanges: UpstreamRateChange[] = [
    { id: 1, account_id: 105, name: 'Edge Relay · 故障示例', old_rate: 0.9, new_rate: 1.15, change_pct: 27.8, changed_at: iso(-18 * HOUR_MS) },
    { id: 2, account_id: 101, name: 'Star Relay · Claude 主力', old_rate: 0.8, new_rate: 0.72, change_pct: -10.0, changed_at: iso(-2 * DAY_MS) },
    { id: 3, account_id: 104, name: 'Harbor CNY · DeepSeek 专线', old_rate: 0.85, new_rate: 1.0, change_pct: 17.6, changed_at: iso(-5 * DAY_MS) },
  ]

  // Build 30-day realistic dual-currency trend
  const trendAll: UpstreamTrendPoint[] = []
  for (let i = 29; i >= 0; i -= 1) {
    const day = new Date(nowMs - i * DAY_MS).toISOString().slice(0, 10)
    const usdSpend = Number((68 + Math.sin(i * 0.7) * 18 + (i % 5) * 4.5).toFixed(2))
    const usdBal = Number((2520 - (29 - i) * 11.4 + (i < 10 ? 280 : 0) + Math.cos(i * 0.4) * 32).toFixed(2))
    trendAll.push({ day, unit: 'USD', spend: usdSpend, balance_close: usdBal, accounts: 5 })

    const cnySpend = Number((125 + Math.cos(i * 0.5) * 30 + (i % 4) * 12).toFixed(2))
    const cnyBal = Number((3150 - (29 - i) * 22.8 + Math.sin(i * 0.3) * 60).toFixed(2))
    trendAll.push({ day, unit: 'CNY', spend: cnySpend, balance_close: cnyBal, accounts: 1 })
  }

  // Managed channels (both Sub2API and New API)
  const channels: UpstreamChannel[] = [
    {
      id: 1,
      name: 'Star Relay (主力 Sub2API)',
      site_kind: 'sub2api',
      site_url: 'https://star-relay.example.test',
      username: 'ops@star-relay.test',
      has_password: true,
      has_access_token: false,
      has_session: true,
      session_expires_at: iso(12 * HOUR_MS),
      turnstile_enabled: false,
      has_captcha_key: false,
      sync_announcements: true,
      status: 'active',
      last_login_at: iso(-2 * HOUR_MS),
      last_sync_at: iso(-30 * MIN_MS),
      tags: ['主力', 'Claude'],
      notes: '支持在线充值与套餐续费',
      created_at: iso(-40 * DAY_MS),
      updated_at: iso(-30 * MIN_MS),
    },
    {
      id: 2,
      name: 'Nova Hub (New API)',
      site_kind: 'newapi',
      site_url: 'https://nova-api.example.test',
      username: 'uid:8821',
      auth_user_id: 8821,
      has_password: false,
      has_access_token: true,
      has_session: true,
      turnstile_enabled: false,
      has_captcha_key: false,
      sync_announcements: true,
      status: 'active',
      last_login_at: iso(-45 * MIN_MS),
      last_sync_at: iso(-20 * MIN_MS),
      tags: ['OpenAI', '令牌模式'],
      created_at: iso(-25 * DAY_MS),
      updated_at: iso(-20 * MIN_MS),
    },
    {
      id: 3,
      name: 'Harbor Standby',
      site_kind: 'sub2api',
      site_url: 'https://harbor.example.test',
      username: 'standby@harbor.test',
      has_password: true,
      has_access_token: false,
      has_session: false,
      session_error: 'Cookie session expired, please sign in again',
      turnstile_enabled: true,
      captcha_provider: 'capsolver',
      has_captcha_key: true,
      sync_announcements: false,
      status: 'active',
      last_login_at: iso(-3 * DAY_MS),
      last_login_error: 'Turnstile challenge rejected',
      tags: ['备用'],
      created_at: iso(-18 * DAY_MS),
      updated_at: iso(-3 * DAY_MS),
    },
  ]

  const channelBalances: Record<number, UpstreamChannelBalanceDetail> = {
    1: { channel_id: 1, site_kind: 'sub2api', balance: 1842.5, unit: 'USD', fetched_at: iso(-4 * MIN_MS) },
    2: { channel_id: 2, site_kind: 'newapi', balance: 620.4, used_balance: 148.25, request_count: 14820, group: 'vip', quota_per_unit: 500000, unit: 'USD', fetched_at: iso(-5 * MIN_MS) },
    3: { channel_id: 3, site_kind: 'sub2api', balance: 2480.0, unit: 'CNY', fetched_at: iso(-3 * MIN_MS) },
  }

  const announcements: UpstreamAnnouncement[] = [
    {
      id: 901,
      channel_id: 1,
      channel_name: 'Star Relay (主力 Sub2API)',
      source_key: 'star-1',
      title: 'Claude 4.6 线路升级维护通知',
      content: '北京时间本周六 02:00 - 03:00 进行上游路由集群扩容。\n期间可能会出现 10~30 秒短时重连。\n建议主力池保留多线路自动故障切换，感谢配合。\n维护完成后将自动恢复并同步最新倍率。',
      notify_mode: 'banner',
      published_at: iso(-3 * HOUR_MS),
      first_seen_at: iso(-2 * HOUR_MS),
      pushed_at: iso(-2 * HOUR_MS),
    },
    {
      id: 902,
      channel_id: 2,
      channel_name: 'Nova Hub (New API)',
      source_key: 'nova-1',
      title: 'VIP 分组倍率下调至 0.95x',
      content: '即日起 VIP 分组调用 GPT 系列模型统一享受 0.95 倍率计费，历史 Key 自动生效无需更换。',
      notify_mode: 'notice',
      published_at: iso(-1 * DAY_MS),
      first_seen_at: iso(-20 * HOUR_MS),
      pushed_at: null,
    },
    {
      id: 903,
      channel_id: 1,
      channel_name: 'Star Relay (主力 Sub2API)',
      source_key: 'star-2',
      title: '账单系统时区统一说明',
      content: '所有每日汇总报表与套餐重置时间已统一切换为 UTC+8。\n如发现余额提醒窗口差异请检查告警规则配置。\n如有疑问请联系客服工单。',
      notify_mode: 'popup',
      published_at: iso(-3 * DAY_MS),
      first_seen_at: iso(-3 * DAY_MS),
      pushed_at: iso(-3 * DAY_MS),
    },
  ]

  const keyGroupsByChannel: Record<number, UpstreamAPIKeyGroup[]> = {
    1: [
      { id: 11, name: 'claude-pro', description: '主力 Claude 池', ratio: 0.72 },
      { id: 12, name: 'claude-backup', description: '备用路由', ratio: 0.9 },
    ],
    2: [
      { id: 21, name: 'vip', description: 'VIP 折扣组', ratio: 0.95 },
      { id: 22, name: 'default', description: '默认分组', ratio: 1.0 },
    ],
    3: [{ id: 31, name: 'deepseek-cn', description: '国内直连', ratio: 1.0 }],
  }

  const keysByChannel: Record<number, UpstreamAPIKey[]> = {
    1: [
      {
        id: 401,
        name: 'prod-claude-main',
        key_masked: 'demo-key-...a1b2',
        status: 'active',
        group_id: 11,
        group_name: 'claude-pro',
        group_ratio: 0.72,
        quota: 500,
        quota_used: 432.5,
        remain_quota: 67.5,
        unlimited_quota: false,
        expires_at: iso(4 * DAY_MS),
        last_used_at: iso(-5 * MIN_MS),
        ip_whitelist: ['10.254.0.1'],
        ip_blacklist: [],
        rate_limit_5h: 50,
        rate_limit_1d: 200,
        rate_limit_7d: 1000,
        usage_5h: 18.4,
        usage_1d: 72.1,
        usage_7d: 432.5,
      },
      {
        id: 402,
        name: 'staging-unlimited',
        key_masked: 'demo-key-...c3d4',
        status: 'active',
        group_id: 12,
        group_name: 'claude-backup',
        group_ratio: 0.9,
        quota: 0,
        quota_used: 12.8,
        unlimited_quota: true,
        expires_at: null,
        last_used_at: iso(-2 * HOUR_MS),
        ip_whitelist: [],
        ip_blacklist: [],
        rate_limit_5h: 0,
        rate_limit_1d: 0,
        rate_limit_7d: 0,
        usage_5h: 0,
        usage_1d: 0,
        usage_7d: 0,
      },
    ],
    2: [
      {
        id: 403,
        name: 'openai-vip-pool',
        key_masked: 'demo-tok-...e5f6',
        status: 'active',
        group_id: 21,
        group_name: 'vip',
        group_ratio: 0.95,
        quota: 100,
        quota_used: 51.8,
        remain_quota: 48.2,
        unlimited_quota: false,
        expires_at: iso(30 * DAY_MS),
        last_used_at: iso(-1 * MIN_MS),
        ip_whitelist: [],
        ip_blacklist: [],
        rate_limit_5h: 0,
        rate_limit_1d: 0,
        rate_limit_7d: 0,
        usage_5h: 0,
        usage_1d: 0,
        usage_7d: 0,
      },
      {
        id: 404,
        name: 'openai-wallet-shared',
        key_masked: 'demo-tok-...g7h8',
        status: 'disabled',
        group_id: 22,
        group_name: 'default',
        group_ratio: 1.0,
        quota: 0,
        quota_used: 96.4,
        unlimited_quota: true,
        expires_at: null,
        ip_whitelist: [],
        ip_blacklist: [],
        rate_limit_5h: 0,
        rate_limit_1d: 0,
        rate_limit_7d: 0,
        usage_5h: 0,
        usage_1d: 0,
        usage_7d: 0,
      },
    ],
    3: [],
  }

  const rechargeInfo: UpstreamRechargeInfo = {
    min_amount: 10,
    max_amount: 5000,
    methods: [
      { type: 'alipay', name: '支付宝扫码', min_amount: 10, max_amount: 2000 },
      { type: 'usdt_trc20', name: 'USDT (TRC20)', min_amount: 20, max_amount: 5000 },
    ],
    help_text: '预览模式不会发起真实付款',
    alipay_force_qrcode: true,
  }

  const subscriptionInfo: UpstreamSubscriptionInfo = {
    plans: [
      {
        id: 'pro-200',
        name: 'Pro 200 月卡',
        description: '每日 $200 限额，适合主力池并发调用',
        price: 199,
        currency: 'USD',
        validity: '30 天',
        group_name: 'claude-pro',
        daily_limit_usd: 200,
        monthly_limit_usd: 3000,
        features: ['高优先级上游通道', '支持多 Key 共享'],
        payment_methods: ['alipay', 'usdt_trc20'],
      },
      {
        id: 'max-500',
        name: 'Max 500 旗舰',
        description: '每日 $500 限额，峰值无节流',
        price: 449,
        currency: 'USD',
        validity: '30 天',
        group_name: 'claude-pro',
        daily_limit_usd: 500,
        monthly_limit_usd: 9000,
        features: ['独立线路保障', '7x24 自动故障转移'],
        payment_methods: ['alipay', 'usdt_trc20'],
      },
    ],
    methods: [
      { type: 'alipay', name: '支付宝扫码', min_amount: 10, max_amount: 5000 },
      { type: 'usdt_trc20', name: 'USDT (TRC20)', min_amount: 20, max_amount: 5000 },
    ],
  }

  const subscriptionUsage: UpstreamSubscriptionUsage[] = [
    {
      id: 701,
      group_name: 'Pro 200 · claude-pro',
      status: 'active',
      expires_at: iso(5 * DAY_MS),
      expires_in_days: 5,
      daily: { limit_usd: 200, used_usd: 171, remaining_usd: 29, percentage: 85.5, resets_at: iso(8 * HOUR_MS) },
      weekly: { limit_usd: 1000, used_usd: 490, remaining_usd: 510, percentage: 49.0 },
      monthly: { limit_usd: 3000, used_usd: 1120, remaining_usd: 1880, percentage: 37.3 },
    },
  ]

  function paginate<T>(items: T[], query: URLSearchParams): PageResult<T> {
    const page = Math.max(1, Number(query.get('page')) || 1)
    const pageSize = Math.max(1, Math.min(100, Number(query.get('page_size')) || 20))
    const total = items.length
    const pages = Math.max(1, Math.ceil(total / pageSize))
    const start = (page - 1) * pageSize
    return { items: clone(items.slice(start, start + pageSize)), total, page, page_size: pageSize, pages }
  }

  function buildOverview(): UpstreamMonitorOverview {
    const openAlerts = alerts.filter(a => !a.acked_at)
    const alertCounts: Record<string, number> = {}
    for (const a of openAlerts) {
      alertCounts[a.kind] = (alertCounts[a.kind] ?? 0) + 1
    }
    const healthy = accounts.filter(a => a.balance_status === 'ok').length
    const failed = accounts.filter(a => a.balance_status === 'failed').length
    const stale = accounts.filter(a => a.balance_status === 'stale').length
    const pending = accounts.filter(a => a.balance_status === 'pending').length
    const unsupported = accounts.filter(a => a.balance_status === 'unsupported').length
    const unknown = accounts.filter(a => a.balance_status === 'unknown').length
    return {
      generated_at: iso(0),
      total_accounts: accounts.length,
      with_balance: 7,
      healthy,
      pending,
      stale,
      failed,
      unsupported,
      unknown,
      rate_known: accounts.filter(a => a.rate !== null).length,
      rate_changes_24h: 1,
      unique_wallets: 4,
      dedup_mode: 'exact',
      alert_window_days: 90,
      open_alerts_by_kind: alertCounts,
      retryable_ids: accounts.filter(a => ['failed', 'stale', 'pending'].includes(a.balance_status)).map(a => a.account_id),
      currencies: [
        { unit: 'USD', total: 2511.1, accounts: 5, unique_wallets: 3, dedup_mode: 'exact' },
        { unit: 'CNY', total: 2480.0, accounts: 1, unique_wallets: 1, dedup_mode: 'exact' },
      ],
      attention: clone(accounts.filter(a => ['failed', 'stale', 'pending', 'unknown'].includes(a.balance_status))),
      last_sample_at: iso(-2 * MIN_MS),
      spend: [
        { unit: 'USD', today: 74.2, last_7_days: 492.6, last_30_days: 2048.5 },
        { unit: 'CNY', today: 132.5, last_7_days: 880.0, last_30_days: 3690.0 },
      ],
      open_alerts: openAlerts.length,
    }
  }

  function handle(method: string, path: string, query: URLSearchParams, body: Record<string, unknown>): unknown {
    if (path === '/api/v1/admin/upstream-monitor/overview' && method === 'GET') {
      return buildOverview()
    }
    if (path === '/api/v1/admin/upstream-monitor/accounts' && method === 'GET') {
      const accountIdParam = Number(query.get('account_id')) || 0
      const q = (query.get('search') || '').trim().toLowerCase()
      const status = (query.get('balance_status') || '').trim()
      const platform = (query.get('platform') || '').trim()
      const hasBalance = query.get('has_balance') === 'true'
      const sort = query.get('sort') || 'name'
      const filtered = accounts.filter(a => {
        if (accountIdParam && a.account_id !== accountIdParam) return false
        if (status && a.balance_status !== status) return false
        if (platform && a.platform !== platform) return false
        if (hasBalance && a.balance === null && a.wallet_balance == null) return false
        if (q) {
          const hay = `${a.name} ${a.notes || ''} ${a.account_id} ${a.platform}`.toLowerCase()
          if (!hay.includes(q)) return false
        }
        return true
      })
      filtered.sort((a, b) => {
        if (sort === 'balance_asc') return (a.balance ?? a.wallet_balance ?? Infinity) - (b.balance ?? b.wallet_balance ?? Infinity)
        if (sort === 'balance_desc') return (b.balance ?? b.wallet_balance ?? -Infinity) - (a.balance ?? a.wallet_balance ?? -Infinity)
        return a.name.localeCompare(b.name)
      })
      return paginate(filtered, query)
    }
    const historyMatch = path.match(/^\/api\/v1\/admin\/upstream-monitor\/accounts\/(\d+)\/history$/)
    if (historyMatch && method === 'GET') {
      const accountId = Number(historyMatch[1])
      const days = Math.max(1, Math.min(90, Number(query.get('days')) || 7))
      const acct = accounts.find(a => a.account_id === accountId)
      const base = acct?.balance ?? acct?.wallet_balance ?? 120
      const unit = acct?.unit || 'USD'
      const count = Math.min(days * 2, 24)
      const pts = Array.from({ length: count }, (_, idx) => ({
        balance: Number((base + (count - 1 - idx) * (base * 0.015) + Math.sin(idx) * (base * 0.01)).toFixed(2)),
        unit,
        sampled_at: iso(-(count - 1 - idx) * (days <= 7 ? 8 * HOUR_MS : DAY_MS)),
      }))
      return { account_id: accountId, days, points: pts }
    }
    if (path === '/api/v1/admin/upstream-monitor/trend' && method === 'GET') {
      const days = Math.max(1, Math.min(90, Number(query.get('days')) || 7))
      const cutoff = new Date(nowMs - days * DAY_MS).toISOString().slice(0, 10)
      return { days, points: clone(trendAll.filter(p => p.day >= cutoff)) }
    }
    if (path === '/api/v1/admin/upstream-monitor/alerts' && method === 'GET') {
      const days = Math.max(1, Math.min(365, Number(query.get('days')) || 90))
      const status = (query.get('status') || '').trim()
      const kind = (query.get('kind') || '').trim()
      const kindSet = kind ? new Set(kind.split(',').map(s => s.trim()).filter(Boolean)) : null
      const cutoffMs = nowMs - days * DAY_MS
      const filtered = alerts.filter(a => {
        if (Date.parse(a.created_at) < cutoffMs) return false
        if (status === 'open' && a.acked_at) return false
        if (status === 'acked' && !a.acked_at) return false
        if (kindSet && !kindSet.has(a.kind)) return false
        return true
      })
      return paginate(filtered, query)
    }
    const ackMatch = path.match(/^\/api\/v1\/admin\/upstream-monitor\/alerts\/(\d+)\/ack$/)
    if (ackMatch && method === 'POST') {
      const id = Number(ackMatch[1])
      const found = alerts.find(a => a.id === id)
      if (!found) throw new PreviewError(404, 'Alert not found')
      found.acked_at = iso(0)
      return { id, acked: true }
    }
    if (path === '/api/v1/admin/upstream-monitor/alerts/ack-batch' && method === 'POST') {
      const kindRaw = typeof body.kind === 'string' ? body.kind : ''
      const kindSet = kindRaw ? new Set(kindRaw.split(',').map(s => s.trim()).filter(Boolean)) : null
      const ids = Array.isArray(body.ids) ? new Set(body.ids.map(Number)) : null
      let ackedCount = 0
      for (const a of alerts) {
        if (a.acked_at) continue
        if (ids && !ids.has(a.id)) continue
        if (kindSet && !kindSet.has(a.kind)) continue
        a.acked_at = iso(0)
        ackedCount += 1
      }
      return { acked_count: ackedCount }
    }
    if (path === '/api/v1/admin/upstream-monitor/probe-unhealthy' && method === 'POST') {
      let succeeded = 0
      for (const a of accounts) {
        if (a.balance_status === 'failed' || a.balance_status === 'stale' || a.balance_status === 'pending') {
          a.balance_status = 'ok'
          a.balance_error = undefined
          a.balance_read_at = iso(0)
          succeeded += 1
        }
      }
      return { probed: succeeded, succeeded, failed: 0, sampled: succeeded }
    }
    const singleProbeMatch = path.match(/^\/api\/v1\/admin\/accounts\/(\d+)\/upstream-billing-probe$/)
    if (singleProbeMatch && method === 'POST') {
      const accountId = Number(singleProbeMatch[1])
      const acct = accounts.find(a => a.account_id === accountId)
      if (acct) {
        acct.balance_status = 'ok'
        acct.balance_error = undefined
        acct.balance_read_at = iso(0)
      }
      return { account_id: accountId, snapshot: null }
    }
    if (path === '/api/v1/admin/upstream-monitor/rate-changes' && method === 'GET') {
      const accountId = Number(query.get('account_id')) || 0
      const minPct = Number(query.get('min_pct')) || 0
      const filtered = rateChanges.filter(r => (!accountId || r.account_id === accountId) && Math.abs(r.change_pct) >= minPct)
      return paginate(filtered, query)
    }
    if (path === '/api/v1/admin/upstream-monitor/alert-rules') {
      if (method === 'GET') return { items: clone(Object.values(rules)) }
      if (method === 'PUT') {
        const accountId = Number(body.account_id)
        const rule: UpstreamAlertRule = {
          account_id: accountId,
          threshold: Number(body.threshold) || 0,
          unit: String(body.unit || 'USD'),
          rate_min_pct: Number(body.rate_min_pct) || 0,
          usage_min_pct: Number(body.usage_min_pct) || 0,
          expire_days: Number(body.expire_days) || 0,
          enabled: Boolean(body.enabled),
          updated_at: iso(0),
        }
        rules[accountId] = rule
        const acct = accounts.find(a => a.account_id === accountId)
        if (acct) {
          acct.alert_enabled = rule.enabled
          acct.alert_threshold = rule.threshold
        }
        return clone(rule)
      }
    }
    const ruleDeleteMatch = path.match(/^\/api\/v1\/admin\/upstream-monitor\/alert-rules\/(\d+)$/)
    if (ruleDeleteMatch && method === 'DELETE') {
      const accountId = Number(ruleDeleteMatch[1])
      delete rules[accountId]
      const acct = accounts.find(a => a.account_id === accountId)
      if (acct) {
        acct.alert_enabled = false
        acct.alert_threshold = null
      }
      return { account_id: accountId, deleted: true }
    }
    if (path === '/api/v1/admin/upstream-monitor/sample' && method === 'POST') {
      return { scanned: accounts.length, sampled: accounts.length, rate_changes: 0, alerts: 0 }
    }

    // Subpanel routes: Channels
    if (path === '/api/v1/admin/upstream-monitor/channels') {
      if (method === 'GET') {
        const q = (query.get('search') || '').trim().toLowerCase()
        const status = (query.get('status') || '').trim()
        const kind = (query.get('site_kind') || '').trim()
        const filtered = channels.filter(c => {
          if (status && c.status !== status) return false
          if (kind && c.site_kind !== kind) return false
          if (q && !`${c.name} ${c.site_url} ${c.username}`.toLowerCase().includes(q)) return false
          return true
        })
        return paginate(filtered, query)
      }
      if (method === 'POST') {
        const ch: UpstreamChannel = {
          id: nextChannelId++,
          name: String(body.name || 'New Site'),
          site_kind: body.site_kind === 'newapi' ? 'newapi' : 'sub2api',
          site_url: String(body.site_url || 'https://example.test'),
          username: String(body.username || ''),
          auth_user_id: typeof body.auth_user_id === 'number' ? body.auth_user_id : null,
          has_password: Boolean(body.password),
          has_access_token: Boolean(body.access_token),
          has_session: true,
          turnstile_enabled: Boolean(body.turnstile_enabled),
          captcha_provider: String(body.captcha_provider || ''),
          has_captcha_key: Boolean(body.captcha_api_key),
          proxy_url: String(body.proxy_url || ''),
          sync_announcements: body.sync_announcements !== false,
          status: body.status === 'disabled' ? 'disabled' : 'active',
          tags: Array.isArray(body.tags) ? body.tags.map(String) : [],
          notes: String(body.notes || ''),
          created_at: iso(0),
          updated_at: iso(0),
        }
        channels.unshift(ch)
        keysByChannel[ch.id] = []
        keyGroupsByChannel[ch.id] = []
        return clone(ch)
      }
    }
    const chMatch = path.match(/^\/api\/v1\/admin\/upstream-monitor\/channels\/(\d+)$/)
    if (chMatch) {
      const id = Number(chMatch[1])
      const idx = channels.findIndex(c => c.id === id)
      if (idx < 0) throw new PreviewError(404, 'Channel not found')
      if (method === 'GET') return clone(channels[idx])
      if (method === 'PUT') {
        const cur = channels[idx]
        channels[idx] = {
          ...cur,
          name: String(body.name ?? cur.name),
          site_kind: body.site_kind === 'newapi' ? 'newapi' : body.site_kind === 'sub2api' ? 'sub2api' : cur.site_kind,
          site_url: String(body.site_url ?? cur.site_url),
          username: String(body.username ?? cur.username),
          has_password: body.clear_password ? false : Boolean(body.password || cur.has_password),
          has_access_token: body.clear_access_token ? false : Boolean(body.access_token || cur.has_access_token),
          auth_user_id: body.clear_auth_user_id ? null : (typeof body.auth_user_id === 'number' ? body.auth_user_id : cur.auth_user_id),
          status: body.status === 'disabled' ? 'disabled' : 'active',
          updated_at: iso(0),
        }
        return clone(channels[idx])
      }
      if (method === 'DELETE') {
        channels.splice(idx, 1)
        return { deleted: id }
      }
    }
    const chLoginMatch = path.match(/^\/api\/v1\/admin\/upstream-monitor\/channels\/(\d+)\/login$/)
    if (chLoginMatch && method === 'POST') {
      const ch = channels.find(c => c.id === Number(chLoginMatch[1]))
      if (!ch) throw new PreviewError(404, 'Channel not found')
      ch.has_session = true
      ch.session_error = ''
      ch.last_login_error = ''
      ch.last_login_at = iso(0)
      return clone(ch)
    }
    const chBalanceMatch = path.match(/^\/api\/v1\/admin\/upstream-monitor\/channels\/(\d+)\/balance$/)
    if (chBalanceMatch && method === 'GET') {
      const id = Number(chBalanceMatch[1])
      return clone(channelBalances[id] ?? { channel_id: id, site_kind: 'sub2api', balance: 100, unit: 'USD', fetched_at: iso(0) })
    }
    if (path === '/api/v1/admin/upstream-monitor/announcements' && method === 'GET') {
      const cid = Number(query.get('channel_id')) || 0
      const filtered = announcements.filter(a => !cid || a.channel_id === cid)
      return paginate(filtered, query)
    }
    const chSyncMatch = path.match(/^\/api\/v1\/admin\/upstream-monitor\/channels\/(\d+)\/announcements\/sync$/)
    if (chSyncMatch && method === 'POST') {
      const cid = Number(chSyncMatch[1])
      const ch = channels.find(c => c.id === cid)
      if (!ch) throw new PreviewError(404, 'Channel not found')
      ch.last_sync_at = iso(0)
      announcements.unshift({
        id: nextAnnId++,
        channel_id: cid,
        channel_name: ch.name,
        source_key: `sync-${Date.now()}`,
        title: `${ch.name} · 最新路由状态通知`,
        content: '本地预览模拟同步新增的一条公告记录，所有通道运行正常。',
        notify_mode: 'notice',
        published_at: iso(0),
        first_seen_at: iso(0),
        pushed_at: iso(0),
      })
      return { channel_id: cid, fetched: 3, added: 1, updated: 0, seeded: 0, pushed: 1, unread: 1 }
    }
    const keyGroupsMatch = path.match(/^\/api\/v1\/admin\/upstream-monitor\/channels\/(\d+)\/api-key-groups$/)
    if (keyGroupsMatch && method === 'GET') {
      return { items: clone(keyGroupsByChannel[Number(keyGroupsMatch[1])] ?? []) }
    }
    const keysMatch = path.match(/^\/api\/v1\/admin\/upstream-monitor\/channels\/(\d+)\/api-keys$/)
    if (keysMatch) {
      const cid = Number(keysMatch[1])
      const list = keysByChannel[cid] ?? (keysByChannel[cid] = [])
      if (method === 'GET') {
        const q = (query.get('search') || '').trim().toLowerCase()
        const status = (query.get('status') || '').trim()
        const groupId = Number(query.get('group_id')) || 0
        const filtered = list.filter(k => {
          if (status && k.status !== status) return false
          if (groupId && k.group_id !== groupId) return false
          if (q && !`${k.name} ${k.group_name || ''} ${k.key_masked || ''}`.toLowerCase().includes(q)) return false
          return true
        })
        return paginate(filtered, query)
      }
      if (method === 'POST') {
        const created: UpstreamAPIKey = {
          id: nextKeyId++,
          name: String(body.name || 'new-key'),
          key_masked: 'demo-new-...9999',
          status: 'active',
          group_id: typeof body.group_id === 'number' ? body.group_id : null,
          group_name: typeof body.group_name === 'string' ? body.group_name : '',
          quota: Number(body.quota) || 0,
          quota_used: 0,
          remain_quota: Number(body.quota) || 0,
          unlimited_quota: Boolean(body.unlimited_quota),
          ip_whitelist: Array.isArray(body.ip_whitelist) ? body.ip_whitelist.map(String) : [],
          ip_blacklist: Array.isArray(body.ip_blacklist) ? body.ip_blacklist.map(String) : [],
          rate_limit_5h: Number(body.rate_limit_5h) || 0,
          rate_limit_1d: Number(body.rate_limit_1d) || 0,
          rate_limit_7d: Number(body.rate_limit_7d) || 0,
          usage_5h: 0,
          usage_1d: 0,
          usage_7d: 0,
        }
        list.unshift(created)
        return clone(created)
      }
    }
    const keyItemMatch = path.match(/^\/api\/v1\/admin\/upstream-monitor\/channels\/(\d+)\/api-keys\/(\d+)$/)
    if (keyItemMatch) {
      const cid = Number(keyItemMatch[1])
      const keyId = Number(keyItemMatch[2])
      const list = keysByChannel[cid] ?? []
      const idx = list.findIndex(k => k.id === keyId)
      if (idx < 0) throw new PreviewError(404, 'Key not found')
      if (method === 'PUT') {
        list[idx] = { ...list[idx], ...(body as Partial<UpstreamAPIKey>) }
        return clone(list[idx])
      }
      if (method === 'DELETE') {
        list.splice(idx, 1)
        return { deleted: keyId }
      }
    }
    const revealMatch = path.match(/^\/api\/v1\/admin\/upstream-monitor\/channels\/(\d+)\/api-keys\/(\d+)\/reveal$/)
    if (revealMatch && method === 'POST') {
      return { key: `demo-preview-placeholder-key-${revealMatch[2]}` }
    }
    const rechargeMatch = path.match(/^\/api\/v1\/admin\/upstream-monitor\/channels\/(\d+)\/recharge$/)
    if (rechargeMatch) {
      if (method === 'GET') return clone(rechargeInfo)
      if (method === 'POST') {
        return {
          pay_url: 'https://pay.example.test/checkout/demo-order-123',
          qr_code: 'https://pay.example.test/qr/demo-order-123',
          expires_at: iso(15 * MIN_MS),
          result_type: 'qrcode',
          payment_mode: String(body.payment_method || 'alipay'),
        }
      }
    }
    const redeemMatch = path.match(/^\/api\/v1\/admin\/upstream-monitor\/channels\/(\d+)\/redeem$/)
    if (redeemMatch && method === 'POST') {
      const cid = Number(redeemMatch[1])
      const cur = channelBalances[cid]?.balance ?? 100
      const added = 50
      channelBalances[cid] = { ...(channelBalances[cid] ?? { channel_id: cid, unit: 'USD' }), balance: cur + added, fetched_at: iso(0) }
      return { message: '兑换成功（本地预览模拟）', type: 'balance', value: added, new_balance: cur + added }
    }
    const subMatch = path.match(/^\/api\/v1\/admin\/upstream-monitor\/channels\/(\d+)\/subscriptions$/)
    if (subMatch) {
      if (method === 'GET') return clone(subscriptionInfo)
      if (method === 'POST') {
        return {
          pay_url: 'https://pay.example.test/checkout/demo-sub-456',
          qr_code: 'https://pay.example.test/qr/demo-sub-456',
          expires_at: iso(15 * MIN_MS),
          result_type: 'qrcode',
          payment_mode: String(body.payment_method || 'alipay'),
        }
      }
    }
    const subUsageMatch = path.match(/^\/api\/v1\/admin\/upstream-monitor\/channels\/(\d+)\/subscriptions\/usage$/)
    if (subUsageMatch && method === 'GET') {
      return { items: clone(subscriptionUsage), fetched_at: iso(0) }
    }
    return undefined
  }

  return { handle }
}
