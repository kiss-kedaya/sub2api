import { describe, expect, it, vi } from 'vitest'
import type { CustomUsageConfig, CustomUsageResult, CustomUsageBatch } from '../src/api/admin/customUsage'
import { createUsageDraft, usageTemplate } from '../src/utils/customUsage'
import { createMockApi, PreviewError } from './mock-api'
import type { AccountListItem, AdminGroup, AdminUsageLog, AdminUser, ApiKey, DashboardStats, PaginatedResponse, UsageLog } from '../src/types'
import type { UserDashboardStats } from '../src/api/usage'
import type { MonitorMatrixResponse } from '../src/api/channelMonitorV2'
import type { UserAvailableChannel } from '../src/api/channels'
import type { CheckoutInfoResponse, CreateOrderResult, PaymentOrder } from '../src/types/payment'
import type { KeyRotationGateStatus } from '../src/api/keyRotationGate'
import type { KeyQueueSnapshot } from '../src/api/keys'
import type { DepositNetworkStatus } from '../src/api/crypto'
import type {
  ChainStatusReport,
  CryptoConfig,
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

const date = new Date('2026-09-17T13:00:00Z')
const query = (value = '') => new URLSearchParams(value)

describe('local demo API contracts', () => {
  it('previews operations reads with separate currencies and no business writes', () => {
    const api = createMockApi(date)
    const accounts = api.handle('GET', '/api/v1/admin/account-ops/threshold-accounts', query()) as { items: Array<{ unit: string }> }
    expect(accounts.items.map(account => account.unit)).toContain('CNY')
    expect(accounts.items.map(account => account.unit)).toContain('USD')
    expect(api.handle('GET', '/api/v1/admin/ops-automation', query())).toMatchObject({ ramp: { enabled: false }, oauth: expect.any(Array) })
    expect(api.handle('GET', '/api/v1/admin/channels/operations/snapshot', query())).toMatchObject({ usage: { status: 'ready' }, quality: { data: { rows: expect.any(Array) } } })
    expect(api.handle('GET', '/api/v1/admin/request-captures', query())).toMatchObject({ items: [], stats: { instance_id: 'local-demo' } })
    expect(api.handle('GET', '/api/v1/admin/serverless', query())).toMatchObject({ config: { enabled: false } })
    expect(() => api.handle('PUT', '/api/v1/admin/ops-automation', query(), {})).toThrow()
  })
  it('previews channel drilldown, searched catalogs and empty scopes without allowing channel writes', () => {
    const api = createMockApi(date)
    const list = api.handle('GET', '/api/v1/admin/channels', query()) as PaginatedResponse<{ id: number }>
    expect(list.items).toHaveLength(3)
    expect(api.handle('GET', '/api/v1/admin/channels/1', query())).toMatchObject({ id: 1, status: 'active' })
    expect(api.handle('GET', '/api/v1/admin/channels/1/operations', query('membership=unassigned'))).toMatchObject({ accounts: [expect.objectContaining({ upstream_id: 0 })] })
    expect(api.handle('GET', '/api/v1/admin/channels/1/operations', query('upstream_search=北区'))).toMatchObject({ upstreams: [expect.objectContaining({ id: 101 })], upstream_total: 1 })
    expect(api.handle('GET', '/api/v1/admin/channels/operations/snapshot', query('channel_id=1&upstream_id=101&dimension=account'))).toMatchObject({ scope: { channel_id: 1, upstream_id: 101, dimension: 'account' }, usage: { data: { total: 4 } }, capacity: { data: { accounts: 4 } } })
    expect(api.handle('GET', '/api/v1/admin/channels/operations/snapshot', query('channel_id=3'))).toMatchObject({ usage: { data: { rows: [] } }, quality: { data: { rows: [] } }, errors: { data: { rows: [] } }, capacity: { data: { accounts: 0 } } })
    for (const [method, path] of [['POST', '/api/v1/admin/channels'], ['PUT', '/api/v1/admin/channels/1'], ['DELETE', '/api/v1/admin/channels/1'], ['POST', '/api/v1/admin/channels/1/operations']]) expect(() => api.handle(method, path, query(), {})).toThrow('演示不支持')
  })
  it('filters admin usage down to one exact second without including its neighbor', () => {
    const api = createMockApi(date)
    const all = api.handle('GET', '/api/v1/admin/usage', query('page_size=100&timezone=UTC')) as PaginatedResponse<AdminUsageLog>
    const target = all.items[0]
    const second = target.created_at.slice(0, 19)
    const params = new URLSearchParams({ start_date: second, end_date: second, timezone: 'UTC' })
    const result = api.handle('GET', '/api/v1/admin/usage', params) as PaginatedResponse<AdminUsageLog>
    expect(result.items.map(row => row.id)).toContain(target.id)
    expect(result.items.every(row => row.created_at.slice(0, 19) === second)).toBe(true)
    expect(api.handle('GET', '/api/v1/admin/usage/stats', params)).toMatchObject({ total_requests: result.total })
  })
  it('serves paginated redemption history while keeping legacy array reads', () => {
    const api = createMockApi(date)
    const legacy = api.handle('GET', '/api/v1/redeem/history', query()) as unknown[]
    expect(Array.isArray(legacy)).toBe(true)
    const result = api.handle('GET', '/api/v1/redeem/history', query('page=2&page_size=1')) as PaginatedResponse<unknown>
    expect(result).toMatchObject({ page: 2, page_size: 1, total: legacy.length, items: legacy.slice(1, 2) })
  })
  it('serves admin shell reads and large group selectors without enabling writes', () => {
    const api = createMockApi(date)
    expect(api.handle('GET', '/api/v1/admin/compliance', query())).toMatchObject({ required: false })
    expect(api.handle('GET', '/api/v1/admin/settings', query())).toMatchObject({ custom_menu_items: [] })
    expect(api.handle('GET', '/api/v1/admin/settings/web-search-emulation', query())).toEqual({ enabled: false, providers: [] })
    expect(api.handle('GET', '/api/v1/admin/system/check-updates', query())).toMatchObject({ has_update: false })
    expect(api.handle('GET', '/api/v1/admin/groups', query('page_size=1000'))).toMatchObject({ page_size: 1000 })
    expect(() => api.handle('PUT', '/api/v1/admin/settings', query(), {})).toThrow()
  })
  it('supplies consistent platform totals and recent activity even immediately after midnight', () => {
    const api = createMockApi(new Date('2026-09-17T16:01:00Z'))
    const stats = api.handle('GET', '/api/v1/usage/dashboard/stats', query('timezone=Asia%2FShanghai')) as UserDashboardStats
    expect(stats.today_requests).toBeGreaterThan(0)
    expect(stats.rpm).toBeGreaterThan(0)
    expect(stats.by_platform).toHaveLength(6)
    expect(stats.by_platform!.reduce((sum, item) => sum + item.total_requests, 0)).toBe(stats.total_requests)
    expect(stats.by_platform!.reduce((sum, item) => sum + item.total_actual_cost, 0)).toBeCloseTo(stats.total_actual_cost, 8)
  })

  it('provides fake identities, real pagination, filtering and sorting', () => {
    const api = createMockApi(date)
    expect(api.user.email).toMatch(/\.test$/)
    const page = api.handle('GET', '/api/v1/keys', query('page=2&page_size=10&sort_by=id&sort_order=asc')) as PaginatedResponse<ApiKey>
    expect(page).toMatchObject({ total: 26, page: 2, pages: 3, page_size: 10 })
    expect(page.items.map(key => key.id)).toEqual([11, 12, 13, 14, 15, 16, 17, 18, 19, 20])
    expect(page.items.every(key => key.key_masked.startsWith('sk-demo-'))).toBe(true)
    const filtered = api.handle('GET', '/api/v1/keys', query('group_id=1&status=active&search=0001')) as PaginatedResponse<ApiKey>
    expect(filtered.items.map(key => key.id)).toEqual([1])
    expect(() => api.handle('GET', '/api/v1/keys', query('page_size=999999'))).toThrow(PreviewError)
  })

  it('switches preview role explicitly while keeping user as the default', () => {
    const api = createMockApi(date)
    expect(api.user.role).toBe('user')
    expect(api.handle('POST', '/api/v1/__preview/role', query(), { role: 'admin' })).toMatchObject({
      role: 'admin', email: 'admin-preview@example.test', run_mode: 'standard',
    })
    expect(api.user.role).toBe('admin')
    expect(api.handle('GET', '/api/v1/auth/me', query())).toMatchObject({ role: 'admin', email: 'admin-preview@example.test' })
    expect(api.handle('POST', '/api/v1/__preview/role', query(), { role: 'user' })).toMatchObject({ role: 'user' })
    expect(() => api.handle('POST', '/api/v1/__preview/role', query(), { role: 'owner' })).toThrow('admin 或 user')
  })

  it('serves typed admin dashboard trends and rankings from consistent demo usage', () => {
    const api = createMockApi(date)
    const snapshot = api.handle('GET', '/api/v1/admin/dashboard/snapshot-v2', query('start_date=2026-09-11&end_date=2026-09-17&granularity=day')) as {
      stats: DashboardStats; trend: Array<{ requests: number }>; models: Array<{ model: string }>
    }
    expect(snapshot.stats.total_users).toBe(34)
    expect(snapshot.stats.total_accounts).toBe(24)
    expect(snapshot.trend.reduce((sum, item) => sum + item.requests, 0)).toBeGreaterThan(0)
    expect(snapshot.models).toEqual(expect.arrayContaining([expect.objectContaining({ model: 'gpt-5' })]))
    expect(api.handle('GET', '/api/v1/admin/dashboard/users-trend', query('limit=4'))).toMatchObject({ trend: expect.any(Array) })
    expect(api.handle('GET', '/api/v1/admin/dashboard/users-ranking', query('limit=5'))).toMatchObject({ ranking: expect.any(Array) })

    const refreshed = api.handle('GET', '/api/v1/admin/dashboard/snapshot-v2', query('include_stats=true&include_trend=false&refresh=true')) as {
      stats: DashboardStats; generated_at: string
    }
    expect(refreshed.stats.today_requests).toBe(snapshot.stats.today_requests + 1)
    expect(refreshed.stats.stats_updated_at).not.toBe(snapshot.stats.stats_updated_at)
  })

  it('paginates and filters admin accounts, groups, users, keys and usage', () => {
    const api = createMockApi(date)
    const accounts = api.handle('GET', '/api/v1/admin/accounts', query('page=2&page_size=5&platform=openai&sort_by=id&sort_order=asc')) as PaginatedResponse<AccountListItem>
    expect(accounts.page).toBe(2)
    expect(accounts.items.every(item => item.platform === 'openai' && item.credentials_status?.has_api_key === false)).toBe(true)

    const groups = api.handle('GET', '/api/v1/admin/groups', query('platform=gemini&page_size=10')) as PaginatedResponse<AdminGroup>
    expect(groups.items).toHaveLength(1)
    expect(groups.items[0]).toMatchObject({ platform: 'gemini', model_pricing: [], description: expect.stringContaining('演示数据') })

    const users = api.handle('GET', '/api/v1/admin/users', query('role=user&status=active&page_size=10')) as PaginatedResponse<AdminUser>
    expect(users.items.every(item => item.role === 'user' && item.status === 'active' && item.email.endsWith('.test'))).toBe(true)
    expect(api.handle('POST', '/api/v1/admin/dashboard/users-usage', query(), { user_ids: users.items.map(item => item.id) })).toMatchObject({ stats: expect.any(Object) })

    const keys = api.handle('GET', '/api/v1/admin/keys', query(`user_id=${users.items[0].id}&page_size=100`)) as PaginatedResponse<ApiKey>
    expect(keys.items.every(item => item.user_id === users.items[0].id && item.key_masked.includes('****'))).toBe(true)

    const usage = api.handle('GET', '/api/v1/admin/usage', query('model=claude&page=1&page_size=8')) as PaginatedResponse<AdminUsageLog>
    expect(usage.items).toHaveLength(8)
    expect(usage.items.every(item => item.model.includes('claude') && item.account?.name.includes('演示账号'))).toBe(true)
    expect(api.handle('GET', '/api/v1/admin/usage/stats', query('model=claude'))).toMatchObject({ total_requests: usage.total, total_account_cost: expect.any(Number) })
  })

  it('supports admin modal reads but rejects every admin write', () => {
    const api = createMockApi(date)
    expect(api.handle('GET', '/api/v1/admin/users/910002', query())).toMatchObject({ id: 910002, notes: expect.stringContaining('本地预览') })
    expect(api.handle('GET', '/api/v1/admin/users/910002/api-keys', query())).toMatchObject({ items: expect.any(Array) })
    expect(api.handle('GET', '/api/v1/admin/accounts/920001', query())).toMatchObject({ id: 920001, groups: expect.any(Array) })
    const adminOrderDetail = api.handle('GET', '/api/v1/admin/payment/orders/51000', query()) as {
      order: PaymentOrder
      auditLogs: Array<{ action: string; detail: string; operator: string }>
    }
    expect(adminOrderDetail).toMatchObject({
      order: { id: 51000, status: 'REFUND_REQUESTED', refund_amount: 10 },
      auditLogs: expect.arrayContaining([
        expect.objectContaining({
          action: 'REFUND_REQUESTED',
          operator: 'subsite_owner:101',
        }),
      ]),
    })
    const refundRequestedAudit = adminOrderDetail.auditLogs.find(log => log.action === 'REFUND_REQUESTED')
    expect(refundRequestedAudit).toBeDefined()
    expect(JSON.parse(refundRequestedAudit!.detail)).toMatchObject({
      requestedAmount: 10,
    })
    expect(() => api.handle('GET', '/api/v1/payment/orders/51000', query())).toThrow(
      expect.objectContaining({ status: 404 }),
    )
    expect(api.handle('GET', '/api/v1/payment/orders/51005', query())).toMatchObject({
      id: 51005,
      user_id: api.user.id,
    })
    for (const [method, path] of [
      ['POST', '/api/v1/admin/users/910002/balance'],
      ['DELETE', '/api/v1/admin/users/910002'],
      ['PUT', '/api/v1/admin/groups/1'],
      ['POST', '/api/v1/admin/accounts/batch-delete'],
      ['POST', '/api/v1/admin/payment/orders/1/refund'],
      ['POST', '/api/v1/admin/payment/orders/1/refund/reject'],
    ]) expect(() => api.handle(method, path, query(), {})).toThrow('演示不支持')
  })

  it('keeps CRUD across reads, uses monotonic IDs and resets on a new process', () => {
    const api = createMockApi(date)
    const created = api.handle('POST', '/api/v1/keys', query(), { name: '浏览器演示', group_ids: [1, 2], quota: 8, expires_in_days: 7 }) as ApiKey
    expect(created).toMatchObject({ id: 27, group_id: 1, group_ids: [1, 2], quota: 8, status: 'active' })
    expect(created.expires_at).toBe('2026-09-24T13:00:00.000Z')
    api.handle('PUT', '/api/v1/keys/27', query(), { expires_at: '' })
    expect(api.handle('GET', '/api/v1/keys/27', query())).toMatchObject({ expires_at: null })
    api.handle('PUT', '/api/v1/keys/27', query(), { name: '已修改', status: 'inactive', group_id: 3 })
    expect(api.handle('GET', '/api/v1/keys/27', query())).toMatchObject({ name: '已修改', status: 'inactive', group_id: 3, group_ids: [3] })
    expect(() => api.handle('PUT', '/api/v1/keys/27', query(), { name: '', group_id: 999 })).toThrow()
    expect(api.handle('GET', '/api/v1/keys/27', query())).toMatchObject({ name: '已修改' })
    api.handle('DELETE', '/api/v1/keys/27', query())
    expect(() => api.handle('GET', '/api/v1/keys/27', query())).toThrow('不存在')
    expect(api.handle('POST', '/api/v1/keys', query(), { name: '新的演示' })).toMatchObject({ id: 28 })
    expect(() => createMockApi(date).handle('GET', '/api/v1/keys/28', query())).toThrow('不存在')
  })

  it('keeps usage filters, totals, model/group/trend charts consistent', () => {
    const api = createMockApi(date)
    const filter = query('group_id=1&model=claude&request_type=stream&start_date=2026-09-11&end_date=2026-09-17&timezone=Asia%2FShanghai')
    const list = api.handle('GET', '/api/v1/usage', filter) as PaginatedResponse<UsageLog>
    expect(list.total).toBeGreaterThan(20)
    expect(list.items.every(row => row.group_id === 1 && row.stream && row.model.includes('claude'))).toBe(true)
    const stats = api.handle('GET', '/api/v1/usage/stats', filter) as { total_requests: number; total_actual_cost: number }
    const snapshot = api.handle('GET', '/api/v1/usage/dashboard/snapshot-v2', filter) as { trend: { requests: number; actual_cost: number }[]; models: { model: string }[]; groups: { group_id: number }[] }
    expect(stats.total_requests).toBe(list.total)
    expect(snapshot.trend).toHaveLength(7)
    expect(snapshot.trend.reduce((sum, point) => sum + point.requests, 0)).toBe(stats.total_requests)
    expect(snapshot.trend.reduce((sum, point) => sum + point.actual_cost, 0)).toBeCloseTo(stats.total_actual_cost, 8)
    expect(snapshot.models.map(model => model.model)).toEqual(['claude-sonnet-4-5'])
    expect(snapshot.groups.map(group => group.group_id)).toEqual([1])
    filter.set('granularity', 'hour')
    const hourly = api.handle('GET', '/api/v1/usage/dashboard/trend', filter) as { trend: unknown[] }
    expect(hourly.trend.length).toBeGreaterThan(7)
  })

  it('supports empty states and key usage statistics without invented rows', () => {
    const api = createMockApi(date)
    expect(api.handle('GET', '/api/v1/usage', query('model=not-a-demo-model'))).toMatchObject({ items: [], total: 0, pages: 0 })
    expect(api.handle('GET', '/api/v1/usage/stats', query('api_key_id=999'))).toMatchObject({ total_requests: 0, total_tokens: 0, total_actual_cost: 0 })
    expect(api.handle('POST', '/api/v1/usage/dashboard/api-keys-usage', query(), { api_key_ids: [1, 999] })).toMatchObject({ stats: { '1': { api_key_id: 1 }, '999': { total_actual_cost: 0 } } })
    expect(api.handle('GET', '/api/v1/user/api-keys/1/usage/daily', query('days=7'))).toMatchObject({ days: 7 })
  })

  it('supports cursor_mode traversal on /api/v1/usage without duplicating rows', () => {
    const api = createMockApi(date)
    const full = api.handle('GET', '/api/v1/usage', query('page=1&page_size=100')) as PaginatedResponse<UsageLog>
    expect(full.items.length).toBeGreaterThan(2)

    const seen: number[] = []
    let cursor: string | undefined
    for (let step = 0; step < 50; step++) {
      const qs = cursor ? `cursor_mode=true&page_size=2&cursor=${encodeURIComponent(cursor)}` : 'cursor_mode=true&page=1&page_size=2'
      const res = api.handle('GET', '/api/v1/usage', query(qs)) as { items: UsageLog[]; has_more: boolean; next_cursor?: string }
      seen.push(...res.items.map(row => row.id))
      if (!res.has_more) break
      cursor = res.next_cursor
      expect(cursor).toBeTruthy()
    }
    expect(seen).toEqual(full.items.map(row => row.id))
    expect(() => api.handle('GET', '/api/v1/usage', query('cursor_mode=true&cursor=missing-id'))).toThrow('Invalid cursor')
    expect(() => api.handle('GET', '/api/v1/usage', query('cursor_mode=banana'))).toThrow('Invalid cursor_mode')
    expect(() => api.handle('GET', '/api/v1/usage', query('cursor_mode=false&cursor=1'))).toThrow('cursor cannot be combined with cursor_mode=false')
    expect(() => api.handle('GET', '/api/v1/usage', query('cursor_mode=true&page=2'))).toThrow('cursor cannot be combined with page')
    expect(() => api.handle('GET', '/api/v1/usage', query('cursor_mode=true&inflight_only=true'))).toThrow('cursor cannot be combined with inflight_only')
  })

  it('enables preview navigation with V2/V3 monitor enabled', () => {
    const api = createMockApi(date)
    expect(api.handle('GET', '/api/v1/settings/public', query())).toMatchObject({
      channel_monitor_enabled: true,
      available_channels_enabled: true,
      payment_enabled: true,
      affiliate_enabled: true,
    })
  })

  it('supplies realistic V2/V3 monitor states with filterable matrix data', () => {
    const api = createMockApi(date)
    const matrix = api.handle('GET', '/api/v1/channel-monitor-v2/matrix', query('range=90m&group_by=platform_group')) as MonitorMatrixResponse
    expect(matrix.items).toHaveLength(5)
    expect(matrix.items.map(item => item.health.overall)).toEqual(['healthy', 'healthy', 'warning', 'critical', 'unknown'])
    expect(matrix.items.every(item => item.buckets.length === 30)).toBe(true)
    const filtered = api.handle('GET', '/api/v1/channel-monitor-v2/matrix', query('range=24h&group_by=platform_group_model&platform=gemini&model=gemini-2.5-pro')) as MonitorMatrixResponse
    expect(filtered.items).toHaveLength(1)
    expect(filtered.items[0]).toMatchObject({ platform: 'gemini', model: 'gemini-2.5-pro', health: { overall: 'warning' } })
    expect(api.handle('GET', '/api/v1/channel-monitor-v2/errors', query())).toMatchObject({
      items: expect.arrayContaining([expect.objectContaining({ category: 'rate_or_capacity' })]),
    })
  })

  it('returns channel pricing and subscription quota structures from source contracts', () => {
    const api = createMockApi(date)
    const channels = api.handle('GET', '/api/v1/channels/available', query()) as UserAvailableChannel[]
    expect(channels).toHaveLength(2)
    expect(channels.flatMap(channel => channel.platforms).flatMap(section => section.supported_models)).toEqual(expect.arrayContaining([
      expect.objectContaining({ name: 'gpt-5', pricing: expect.objectContaining({ billing_mode: 'token', input_price: 1.25 }) }),
      expect.objectContaining({ name: 'deepseek-chat', pricing: expect.objectContaining({ output_price: 1.1 }) }),
    ]))
    const subscriptions = api.handle('GET', '/api/v1/subscriptions', query()) as Array<{ status: string; group?: { daily_limit_usd: number | null } }>
    expect(subscriptions.map(item => item.status)).toEqual(['active', 'active', 'expired'])
    expect(subscriptions[0].group?.daily_limit_usd).toBe(12)
    expect(api.handle('GET', '/api/v1/subscriptions/summary', query())).toMatchObject({ active_count: 2 })
    const plaza = api.handle('GET', '/api/v1/model-plaza', query()) as { groups: Array<{ id: number; platform: string; rate_multiplier: number; models: unknown[] }> }
    expect(plaza.groups.length).toBe(6)
    expect(plaza.groups.every(group => group.models.length > 0)).toBe(true)
    expect(plaza.groups.map(group => group.rate_multiplier)).toEqual([1, 0.07, 1, 1, 0.5, 1])
  })

  it('keeps payment orders local, currency-aware and free of outbound payment URLs', () => {
    const api = createMockApi(date)
    const checkout = api.handle('GET', '/api/v1/payment/checkout-info', query()) as CheckoutInfoResponse
    expect(Object.keys(checkout.methods)).toEqual(['epusdt'])
    expect(checkout.recharge_center_enabled).toBe(false)
    expect(checkout.methods.epusdt.currency).toBe('CNY')
    expect(checkout.plans[0]).toMatchObject({ price: 29, currency: 'USD' })
    const created = api.handle('POST', '/api/v1/payment/orders', query(), { amount: 20, payment_type: 'epusdt', order_type: 'balance' }) as CreateOrderResult
    expect(created).toMatchObject({ order_id: 51007, amount: 20, pay_amount: 20, currency: 'CNY', payment_mode: 'qrcode' })
    expect(created.qr_code).toBe('LOCAL-DEMO-PAYMENT:LOCAL-DEMO-20260917-51007')
    expect(created.pay_url).toBeUndefined()
    expect(created.client_secret).toBeUndefined()
    expect(api.handle('GET', '/api/v1/payment/orders/51007', query())).toMatchObject({ status: 'PENDING', currency: 'CNY' })
    api.handle('POST', '/api/v1/payment/orders/51007/cancel', query())
    expect(api.handle('GET', '/api/v1/payment/orders/51007', query())).toMatchObject({ status: 'CANCELLED' })

    const usdt = api.handle('POST', '/api/v1/payment/orders', query(), { amount: 12, payment_type: 'epusdt', order_type: 'balance' }) as CreateOrderResult
    expect(usdt).toMatchObject({ currency: 'CNY', pay_amount: 12 })
    const orders = api.handle('GET', '/api/v1/payment/orders/my', query('page=1&page_size=20')) as PaginatedResponse<PaymentOrder>
    expect(orders.total).toBe(8)
    expect(orders.items.some(order => order.currency === 'USDT')).toBe(true)
    api.handle('POST', '/api/v1/payment/orders/51005/refund-request', query(), { reason: '仅测试页面交互' })
    expect(api.handle('GET', '/api/v1/payment/orders/51005', query())).toMatchObject({ status: 'REFUND_REQUESTED', refund_request_reason: '仅测试页面交互' })
  })

  it('persists the recharge entry switch in preview settings and checkout without changing providers', () => {
    const api = createMockApi(date)
    for (const enabled of [true, false]) {
      expect(api.handle('PUT', '/api/v1/admin/settings', query(), { payment_recharge_center_enabled: enabled })).toMatchObject({ payment_recharge_center_enabled: enabled })
      expect(api.handle('GET', '/api/v1/admin/settings', query())).toMatchObject({ payment_recharge_center_enabled: enabled })
      const checkout = api.handle('GET', '/api/v1/payment/checkout-info', query()) as CheckoutInfoResponse
      expect(checkout.recharge_center_enabled).toBe(enabled)
      expect(Object.keys(checkout.methods)).toEqual(['epusdt'])
    }
  })

  it('simulates redeem, affiliate and profile actions only in memory', () => {
    const api = createMockApi(date)
    expect(api.handle('POST', '/api/v1/redeem', query(), { code: 'DEMO-BALANCE-10' })).toMatchObject({ type: 'balance', new_balance: 138.64 })
    expect(api.handle('GET', '/api/v1/auth/me', query())).toMatchObject({ balance: 138.64 })
    expect(() => api.handle('POST', '/api/v1/redeem', query(), { code: 'DEMO-BALANCE-10' })).toThrow('已在当前进程使用')
    expect(api.handle('POST', '/api/v1/user/aff/transfer', query())).toMatchObject({ transferred_quota: 18.64, balance: 157.28 })
    expect(api.handle('GET', '/api/v1/user/aff', query())).toMatchObject({ aff_quota: 0 })
    expect(api.handle('PUT', '/api/v1/user', query(), { username: '预览资料已修改' })).toMatchObject({ username: '预览资料已修改' })

    expect(createMockApi(date).handle('GET', '/api/v1/auth/me', query())).toMatchObject({ balance: 128.64, username: '演示用户' })
  })

  it('rejects unsupported operations and malformed input explicitly', () => {
    const api = createMockApi(date)
    for (const path of ['/api/v1/user/password', '/api/v1/admin/users', '/v1/responses', '/setup/install']) {
      expect(() => api.handle('POST', path, query())).toThrow('演示不支持')
    }
    expect(() => api.handle('GET', '/api/new-endpoint', query())).toThrow('不会连接真实后端')
    expect(() => api.handle('POST', '/api/v1/keys', query(), { name: 'demo', custom_key: 'supplied' })).toThrow('自定义密钥')
    expect(() => api.handle('POST', '/api/v1/keys', query(), { name: 'demo', quota: -1 })).toThrow('额度')
    expect(() => api.handle('GET', '/api/v1/usage', query('timezone=invalid'))).toThrow('时区')
    expect(() => api.handle('GET', '/api/v1/usage', query('start_date=2026-10-01&end_date=2026-09-01'))).toThrow('开始日期')
    expect(() => api.handle('GET', '/api/v1/usage', query('start_date=2026-10-01T12:00:00&end_date=2026-10-01T11:59:59'))).toThrow('开始日期')
    const rolling24h = api.handle('GET', '/api/v1/usage', query('start_date=2026-09-14T12:00:00&end_date=2026-09-15T12:00:00&timezone=UTC')) as PaginatedResponse<UsageLog>
    expect(Array.isArray(rolling24h.items)).toBe(true)
  })

  it('serves read-only mount contracts for key-rotation gate, deposit network status, crypto, risk control, upstream monitor and admin tables without fetch', () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(() => { throw new Error('External request forbidden') })
    try {
      const api = createMockApi(date)

      // Standard envelope endpoints (direct payload)
      const activeKeys = api.handle('GET', '/api/v1/keys', query('status=active&page_size=1')) as PaginatedResponse<ApiKey>
      const gate = api.handle('GET', '/api/v1/user/key-rotation-gate', query()) as KeyRotationGateStatus
      expect(gate).toMatchObject({
        enabled: false,
        required: false,
        active_key_count: activeKeys.total,
        compliant_key_count: activeKeys.total,
        pending_key_count: 0,
        remediation_path: '/keys',
      })
      expect(gate.active_key_count).toBe(23)

      const concurrency = api.handle('GET', '/api/v1/keys/concurrency', query('ids=1,2')) as KeyQueueSnapshot
      expect(concurrency).toEqual({ queue_policy: { max_waiting: 8, timeout_seconds: 30 }, items: [] })

      // Legacy crypto { data: ... } envelope endpoints
      const depositInfo = api.handle('GET', '/api/v1/crypto/deposit-info', query()) as {
        data: { chains: Array<{ chain: string; address: string }>; rate_source?: string; rate_updated_at?: string }
      }
      expect(depositInfo.data.chains.map(c => c.chain)).toEqual(['bsc', 'ethereum', 'polygon', 'plasma', 'solana'])
      expect(new Set(depositInfo.data.chains.slice(0, 4).map(c => c.address)).size).toBe(1)
      expect(depositInfo.data.chains[4].address).not.toBe(depositInfo.data.chains[0].address)
      expect(depositInfo.data.rate_source).toBe('okx_c2c')
      expect(depositInfo.data.rate_updated_at).toBeTypeOf('string')

      const userCreditRate = api.handle('GET', '/api/v1/crypto/credit-rate', query()) as {
        data: { enabled: boolean; mode?: string; base_rate?: number; effective_rate?: number; observed_at?: string }
      }
      expect(userCreditRate.data.enabled).toBe(true)
      expect(userCreditRate.data.mode).toBe('okx_c2c')
      expect(userCreditRate.data.effective_rate).toBeGreaterThan(0)
      expect(userCreditRate.data.observed_at).toBeTypeOf('string')

      const adminCreditRate = api.handle('GET', '/api/v1/admin/crypto/rate', query('refresh=1')) as {
        data: { mode: string; effective_rate?: number; cached: boolean }
      }
      expect(adminCreditRate.data.mode).toBe('okx_c2c')
      expect(adminCreditRate.data.effective_rate).toBeGreaterThan(0)
      expect(adminCreditRate.data.cached).toBe(false)

      const networkStatus = api.handle('GET', '/api/v1/crypto/deposit-network-status', query()) as { data: { networks: DepositNetworkStatus[] } }
      expect(networkStatus.data.networks.map(n => n.chain)).toEqual(['bsc', 'ethereum', 'polygon', 'plasma', 'solana'])
      for (const row of networkStatus.data.networks) {
        expect(row.expires_at).toBeTypeOf('string')
        expect(Date.parse(row.expires_at!)).toBeGreaterThan(Date.now())
      }

      const chainReport = api.handle('GET', '/api/v1/admin/crypto/chains/status', query()) as { data: ChainStatusReport }
      expect(chainReport.data.summary).toEqual({ enabled: 5, lagging: 0, stalled: 0, error: 0 })
      expect(chainReport.data.chains.map(c => c.chain)).toEqual(['bsc', 'ethereum', 'polygon', 'plasma', 'solana'])
      expect(chainReport.data.chains.every(c => c.nodes.every(n => n.host.endsWith('.example.test')))).toBe(true)

      const cryptoCfg = api.handle('GET', '/api/v1/admin/crypto/config', query()) as { data: CryptoConfig }
      expect(cryptoCfg.data).toMatchObject({ enabled: true, chains: ['bsc', 'ethereum', 'polygon', 'plasma', 'solana'], hot_index: 0 })
      expect(api.handle('GET', '/api/v1/admin/crypto/addresses', query('page=1&page_size=50'))).toEqual({
        data: { items: [], total: 0, summary: { address_count: 0, deposit_count: 0, credited_total: 0, swept_total: 0 } },
      })
      expect(api.handle('GET', '/api/v1/admin/crypto/addresses', query('user_id=1'))).toEqual({ data: [] })
      expect((api.handle('GET', '/api/v1/admin/crypto/wallet/status', query()) as { data: WalletStatus }).data).toMatchObject({
        ok: true, configured: true, ready: true, enabled: true, signer_locked: false,
      })
      expect((api.handle('GET', '/api/v1/admin/crypto/sweep/readiness', query()) as { data: SweepGate }).data).toMatchObject({
        ready: true, channel_enabled: true, wallet_ok: true, wallet_ready: true,
      })
      expect(api.handle('GET', '/api/v1/admin/crypto/sweep/records', query())).toEqual({ data: [] })
      expect(api.handle('GET', '/api/v1/admin/crypto/sweep/blocked', query())).toEqual({ data: [] })
      expect(api.handle('GET', '/api/v1/admin/crypto/sweep/runs', query())).toEqual({ data: [] })
      expect(api.handle('GET', '/api/v1/admin/crypto/deposits', query('page=1&page_size=50'))).toEqual({
        data: { items: [], summary: { total: 0, credited: 0, pending: 0, ignored: 0, amount: 0, provisional: 0, revoked: 0 } },
      })
      expect(api.handle('GET', '/api/v1/admin/crypto/scan/runs', query())).toEqual({ data: [] })
      expect((api.handle('GET', '/api/v1/admin/crypto/pool', query()) as { data: PoolStatus }).data).toEqual({
        free: { evm: 20, solana: 20 }, low_watermark: 5,
      })
      expect(api.handle('GET', '/api/v1/admin/crypto/hot-wallet/address', query())).toMatchObject({
        data: { index: 0, evm: expect.stringMatching(/^0x[0-9a-f]{40}$/), solana: expect.stringMatching(/^[1-9A-HJ-NP-Za-km-z]{32,44}$/) },
      })
      expect(api.handle('GET', '/api/v1/admin/crypto/hot-wallet', query())).toEqual({ data: [] })

      // Standard-envelope crypto security & signer endpoints
      expect(api.handle('GET', '/api/v1/admin/crypto/wallet/security', query()) as WalletSecurityStatus).toEqual({
        enabled: true, initialized: true, locked: false, deposits_paused: false, alert_pending: false,
      })
      expect(api.handle('GET', '/api/v1/admin/crypto/signer/status', query()) as SignerShardStatus).toEqual({
        configured: false, vault_version: 2, locked: false, auto_enabled: false,
      })
      expect(api.handle('GET', '/api/v1/admin/crypto/signer/risk-notice', query()) as SignerRiskNotice).toEqual({
        points: { zh: [], en: [] }, phrases: { zh: '', en: '' }, display_once: false, schemes: [],
      })

      // Risk control (standard envelope)
      expect(api.handle('GET', '/api/v1/admin/risk-control/config', query()) as ContentModerationConfig).toMatchObject({
        engine: 'openai', enabled: false, mode: 'off', worker_count: 4,
      })
      expect(api.handle('GET', '/api/v1/admin/risk-control/status', query()) as ContentModerationRuntimeStatus).toMatchObject({
        engine: 'openai', enabled: false, risk_control_enabled: true, mode: 'off', worker_count: 4,
      })
      expect(api.handle('GET', '/api/v1/admin/risk-control/logs', query('page=1&page_size=20'))).toEqual({
        items: [], total: 0, page: 1, page_size: 20, pages: 0,
      })

      // Upstream monitor (stateful demo fixtures covering overview + all 4 managed site subpanels)
      const umOverview = api.handle('GET', '/api/v1/admin/upstream-monitor/overview', query()) as UpstreamMonitorOverview
      expect(umOverview.total_accounts).toBe(10)
      expect(umOverview.unique_wallets).toBe(4)
      expect(umOverview.dedup_mode).toBe('exact')
      expect(umOverview.healthy + (umOverview.pending ?? 0) + umOverview.stale + umOverview.failed + umOverview.unsupported + (umOverview.unknown ?? 0)).toBe(umOverview.total_accounts)
      expect(umOverview.open_alerts).toBe(5)
      expect(api.handle('GET', '/api/v1/admin/upstream-monitor/accounts', query())).toMatchObject({ total: 10 })
      expect(api.handle('GET', '/api/v1/admin/upstream-monitor/rate-changes', query())).toMatchObject({ total: 3 })
      const umTrend = api.handle('GET', '/api/v1/admin/upstream-monitor/trend', query('days=14')) as { days: number; points: unknown[] }
      expect(umTrend.days).toBe(14)
      expect(umTrend.points.length).toBeGreaterThan(10)
      expect(api.handle('GET', '/api/v1/admin/upstream-monitor/alerts', query('days=90&status=open'))).toMatchObject({ total: 5 })
      expect(api.handle('GET', '/api/v1/admin/upstream-monitor/alert-rules', query())).toMatchObject({ items: expect.arrayContaining([expect.objectContaining({ account_id: 101 })]) })
      expect(api.handle('GET', '/api/v1/admin/upstream-monitor/channels', query())).toMatchObject({ total: 3 })
      expect(api.handle('GET', '/api/v1/admin/upstream-monitor/announcements', query())).toMatchObject({ total: 3 })
      expect(api.handle('GET', '/api/v1/admin/upstream-monitor/channels/1/api-keys', query())).toMatchObject({ total: 2 })
      expect(api.handle('GET', '/api/v1/admin/upstream-monitor/channels/2/api-key-groups', query())).toMatchObject({ items: expect.arrayContaining([expect.objectContaining({ name: 'vip' })]) })
      expect(api.handle('GET', '/api/v1/admin/upstream-monitor/channels/1/recharge', query())).toMatchObject({ min_amount: 10 })
      expect(api.handle('GET', '/api/v1/admin/upstream-monitor/channels/1/subscriptions', query())).toMatchObject({ plans: expect.arrayContaining([expect.objectContaining({ id: 'pro-200' })]) })
      expect(api.handle('POST', '/api/v1/admin/upstream-monitor/alerts/ack-batch', query(), { kind: 'rate_jump' })).toEqual({ acked_count: 2 })
      expect(api.handle('POST', '/api/v1/admin/upstream-monitor/probe-unhealthy', query(), {})).toMatchObject({ failed: 0 })

      // Remaining admin mount reads
      expect(api.handle('GET', '/api/v1/admin/excel-grants', query())).toEqual({ items: [] })
      expect(api.handle('GET', '/api/v1/admin/usage/connections', query('page=2&page_size=20'))).toEqual({
        items: [], has_more: false, page: 2, page_size: 20, retention_days: 7,
      })
      expect(api.handle('GET', '/api/v1/admin/affiliates/invites', query())).toMatchObject({ items: [], total: 0 })
      const adminRebates = api.handle('GET', '/api/v1/admin/affiliates/rebates', query()) as {
        items: Array<{ action: string; source_type: string; order_id: number }>
        total: number
      }
      expect(adminRebates.total).toBeGreaterThanOrEqual(4)
      expect(adminRebates.items.some((item) => item.order_id === 0 && item.source_type === 'redeem_code')).toBe(true)
      expect(
        (api.handle('GET', '/api/v1/admin/affiliates/rebates', query('action=refund_reversal')) as { items: Array<{ action: string }> }).items.every(
          (item) => item.action === 'refund_reversal',
        ),
      ).toBe(true)
      for (const alias of ['order', 'inviter', 'invitee', 'order_id', 'inviter_id', 'invitee_id']) {
        const sortedRebates = api.handle('GET', '/api/v1/admin/affiliates/rebates', query(`sort_by=${alias}&sort_order=asc`)) as {
          items: Array<{ order_id: number }>
        }
        expect(sortedRebates.items.length).toBeGreaterThanOrEqual(4)
      }
      expect(api.handle('GET', '/api/v1/admin/affiliates/transfers', query())).toMatchObject({ items: [], total: 0 })

      expect(fetchSpy).not.toHaveBeenCalled()
    } finally {
      fetchSpy.mockRestore()
    }
  })
})


describe('local custom usage fixtures', () => {
  const configPath = (id = 920023) => '/api/v1/admin/accounts/' + id + '/custom-usage-config'
  const queryPath = (id = 920023) => '/api/v1/admin/accounts/' + id + '/custom-usage-query'
  const batchPath = '/api/v1/admin/accounts/custom-usage-batch'
  const body = (config: CustomUsageConfig) => config as unknown as Record<string, unknown>
  it('provides eligible accounts and all three built-in fixture results without external fetch', () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(() => { throw new Error('External request forbidden') })
    try {
      const api = createMockApi(date)
      const accounts = api.handle('GET', '/api/v1/admin/accounts', query('page_size=50')) as PaginatedResponse<AccountListItem>
      const account = accounts.items.find(item => item.id === 920023)!
      expect(account).toMatchObject({ type: 'apikey', credentials: { base_url: 'https://upstream.example.com' } })
      const templates = ['general', 'newapi', 'sub2api'] as const
      for (const [index, id] of [920023, 920020, 920017].entries()) {
        const config = api.handle('GET', configPath(id), query()) as CustomUsageConfig
        expect(config.template).toBe(templates[index])
        const result = api.handle('POST', queryPath(id), query(), { force: true }) as CustomUsageResult
        expect(result).toMatchObject({ enabled: true, configured: true, remaining: expect.any(Number), used: expect.any(Number), unit: 'USD', interval_minutes: config.interval_minutes })
      }
      api.handle('POST', batchPath, query(), { account_ids: [920023, 920020, 920017] })
      expect(fetchSpy).not.toHaveBeenCalled()
    } finally { fetchSpy.mockRestore() }
  })
  it('saves and reopens secret presence only, preserves blanks and supports explicit clearing', () => {
    const api = createMockApi(date)
    const config = api.handle('GET', configPath(), query()) as CustomUsageConfig
    const updated = { ...config, api_key: 'test-secret-only-in-draft', access_token: 'test-access-only-in-draft', interval_minutes: 5 }
    api.handle('PUT', configPath(), query(), body(updated))
    const reopen = api.handle('GET', configPath(), query()) as CustomUsageConfig
    expect(reopen).toMatchObject({ has_api_key: true, has_access_token: true, interval_minutes: 5 })
    expect(reopen).not.toHaveProperty('api_key'); expect(reopen).not.toHaveProperty('access_token')
    expect(JSON.stringify(reopen)).not.toContain('only-in-draft')
    api.handle('PUT', configPath(), query(), body({ ...reopen, api_key: '', access_token: '' }))
    expect(api.handle('GET', configPath(), query())).toMatchObject({ has_api_key: true, has_access_token: true })
    api.handle('PUT', configPath(), query(), body({ ...reopen, clear_api_key: true, clear_access_token: true }))
    expect(api.handle('GET', configPath(), query())).toMatchObject({ has_api_key: false, has_access_token: false })
  })
  it('tests a draft without mutating stored configuration or the saved cache', () => {
    const api = createMockApi(date)
    const saved = api.handle('GET', configPath(), query())
    const cached = api.handle('POST', batchPath, query(), { account_ids: [920023] })
    const config: CustomUsageConfig = { ...createUsageDraft('https://never-contact.example.com'), ...usageTemplate('newapi'), template: 'newapi', enabled: true, access_token: 'draft-only', user_id: '3' }
    expect(api.handle('POST', queryPath(), query(), { config, force: true })).toMatchObject({ remaining: 42.5, used: 7.5, unit: 'USD' })
    expect(api.handle('GET', configPath(), query())).toEqual(saved)
    expect(api.handle('POST', batchPath, query(), { account_ids: [920023] })).toEqual(cached)
  })
  it('returns metadata for cache misses without querying and caps batches at 50', () => {
    const api = createMockApi(date)
    const config = api.handle('GET', configPath(), query()) as CustomUsageConfig
    api.handle('PUT', configPath(), query(), body(config))
    const batch = api.handle('POST', batchPath, query(), { account_ids: [920023] }) as CustomUsageBatch
    expect(batch.items['920023']).toMatchObject({ enabled: true, configured: true })
    expect(batch.items['920023']).not.toHaveProperty('remaining')
    expect(batch.items['920023']).not.toHaveProperty('updated_at')
    api.handle('POST', queryPath(), query(), {})
    expect((api.handle('POST', batchPath, query(), { account_ids: [920023] }) as CustomUsageBatch).items['920023'].remaining).toBe(128.64)
    expect(() => api.handle('POST', batchPath, query(), { account_ids: Array(51).fill(920023) })).toThrow(PreviewError)
    expect(() => api.handle('POST', batchPath, query(), { account_ids: [0] })).toThrow(PreviewError)
    expect(() => api.handle('POST', batchPath, query(), { account_ids: [] })).toThrow(PreviewError)
  })
  it('rejects ineligible accounts and invalid configs while keeping new fixtures independent', () => {
    const api = createMockApi(date)
    expect(() => api.handle('GET', configPath(920022), query())).toThrow(PreviewError)
    expect(() => api.handle('GET', configPath(99), query())).toThrow(PreviewError)
    const config = api.handle('GET', configPath(), query()) as CustomUsageConfig
    expect(() => api.handle('PUT', configPath(), query(), body({ ...config, interval_minutes: 1 }))).toThrow(PreviewError)
    api.handle('PUT', configPath(), query(), body({ ...config, enabled: false }))
    expect(api.handle('POST', queryPath(), query(), {})).toMatchObject({ enabled: false })
    expect(api.handle('POST', queryPath(), query(), {})).not.toHaveProperty('remaining')
    expect(createMockApi(date).handle('GET', configPath(), query())).toMatchObject({ enabled: true })
  })
  it('redacts literal request credentials in both saved and read-back fixture data', () => {
    const api = createMockApi(date)
    const config = api.handle('GET', configPath(), query()) as CustomUsageConfig
    const payload = { ...config, request: { ...config.request, url: '{{baseUrl}}/usage?secret=do-not-echo', headers: { Authorization: 'Bearer do-not-echo' } } }
    const saved = api.handle('PUT', configPath(), query(), body(payload))
    expect(JSON.stringify(saved)).not.toContain('do-not-echo')
    expect(JSON.stringify(api.handle('GET', configPath(), query()))).not.toContain('do-not-echo')
  })
  it('supports profile API key creation verification switch, Bark settings and passkeys in preview', () => {
    const api = createMockApi(date)
    expect(api.handle('GET', '/api/v1/user/security/verification-factors', query())).toMatchObject({
      password_available: true,
      create_verification_required: false,
      create_verification_mode: 'auto',
      create_verification_configurable: true,
      create_verification_default_required: false,
    })

    // Raising protection to "on" succeeds without verification.
    expect(api.handle('PUT', '/api/v1/user/security/api-key-create-verification', query(), { mode: 'on' })).toMatchObject({
      create_verification_required: true,
      create_verification_mode: 'on',
      create_verification_configurable: true,
    })

    // Stepping down without verification is rejected; providing verification succeeds.
    expect(() => api.handle('PUT', '/api/v1/user/security/api-key-create-verification', query(), { mode: 'auto' })).toThrow(PreviewError)
    expect(api.handle('PUT', '/api/v1/user/security/api-key-create-verification', query(), {
      mode: 'auto',
      verification: { method: 'password', password: 'demo' },
    })).toMatchObject({
      create_verification_required: false,
      create_verification_mode: 'auto',
    })
    expect(() => api.handle('PUT', '/api/v1/user/security/api-key-create-verification', query(), { mode: 'invalid' })).toThrow(PreviewError)

    // Bark settings and passkeys load cleanly for the Profile tabs.
    expect(api.handle('GET', '/api/v1/user/bark', query())).toEqual({ data: { configured: false, enabled: false } })
    expect(api.handle('PUT', '/api/v1/user/bark', query(), { device_key: 'demo-key', enabled: true })).toEqual({ data: { configured: true, enabled: true } })
    expect(api.handle('GET', '/api/v1/user/bark', query())).toEqual({ data: { configured: true, enabled: true } })
    expect(api.handle('PUT', '/api/v1/user/bark', query(), { device_key: '', enabled: false })).toEqual({ data: { configured: false, enabled: false } })
    expect(api.handle('GET', '/api/v1/user/notify-channels', query())).toEqual({
      data: {
        channels: [
          { channel_type: 'feishu', configured: false, secret_configured: false, enabled: false },
          { channel_type: 'wecom', configured: false, secret_configured: false, enabled: false },
        ],
      },
    })
    expect(api.handle('PUT', '/api/v1/user/notify-channels/feishu', query(), {
      webhook_url: 'https://open.feishu.cn/open-apis/bot/v2/hook/demo-token',
      secret: 'demo-secret',
      enabled: true,
    })).toEqual({ data: { channel_type: 'feishu', configured: true, secret_configured: true, enabled: true } })
    expect(api.handle('POST', '/api/v1/user/notify-channels/feishu/test', query(), {})).toEqual({ data: { sent: true } })
    expect(api.handle('DELETE', '/api/v1/user/notify-channels/feishu', query())).toEqual({
      data: { channel_type: 'feishu', configured: false, secret_configured: false, enabled: false },
    })
    expect(api.handle('GET', '/api/v1/user/passkeys', query())).toEqual([])
  })

  it('serves /v1beta/models for gemini-cli connectivity check using x-goog-api-key', () => {
    const api = createMockApi(date)
    const created = api.handle('POST', '/api/v1/keys', query(), { name: 'Gemini Key', group_id: 3 }) as ApiKey & { key: string }
    const models = api.handle('GET', '/v1beta/models', query(), {}, { 'x-goog-api-key': created.key }) as {
      models: Array<{ name: string }>
      data: Array<{ id: string }>
    }
    expect(models.data.map(m => m.id)).toEqual(['gemini-4-neon', 'gemini-4-hydrogen', 'gemini-4-carbon', 'gemini-3.8-flash'])
    expect(models.models.map(m => m.name)).toEqual([
      'models/gemini-4-neon',
      'models/gemini-4-hydrogen',
      'models/gemini-4-carbon',
      'models/gemini-3.8-flash',
    ])
  })

  it('serves payment dashboard, traffic, security, prompt-audit, ip-risk, ip-audit and pending oauth exchange fixtures', () => {
    const api = createMockApi(date)

    expect(api.handle('GET', '/api/v1/admin/payment/dashboard', query('days=7'))).toMatchObject({
      today_amount: expect.any(Object),
      total_amount: expect.any(Object),
      avg_amount: expect.any(Object),
      daily_series: expect.any(Array),
      payment_methods: expect.any(Array),
      top_users: expect.any(Object),
    })

    expect(api.handle('GET', '/api/v1/usage/traffic', query('period=month'))).toMatchObject({
      requests: expect.any(Number),
      trend: expect.any(Array),
      items: expect.any(Array),
    })
    expect(api.handle('GET', '/api/v1/admin/usage/traffic', query('period=day'))).toMatchObject({
      period: 'day',
      trend: expect.any(Array),
      items: expect.any(Array),
    })
    expect(Array.isArray(api.handle('GET', '/api/v1/usage/traffic/keys', query()))).toBe(true)
    expect(Array.isArray(api.handle('GET', '/api/v1/admin/usage/traffic/keys', query()))).toBe(true)
    expect(api.handle('GET', '/api/v1/admin/usage/traffic/health', query())).toMatchObject({
      status: 'ok',
      storage_available: true,
    })

    expect(api.handle('GET', '/api/v1/admin/security-penalties/config', query())).toMatchObject({
      group_ids: expect.any(Array),
      exempt_user_ids: expect.any(Array),
    })
    expect(api.handle('GET', '/api/v1/admin/security-penalties/events', query())).toMatchObject({ items: expect.any(Array), total: 0 })
    expect(api.handle('GET', '/api/v1/user/security/summary', query())).toMatchObject({ restricted: false, states: [] })
    expect(api.handle('GET', '/api/v1/user/security/events', query())).toMatchObject({ items: expect.any(Array), total: 0 })

    expect(api.handle('GET', '/api/v1/admin/prompt-audit/config', query())).toMatchObject({ effective_mode: 'off', endpoints: [] })
    expect(api.handle('GET', '/api/v1/admin/prompt-audit/runtime', query())).toMatchObject({
      queue: expect.objectContaining({ active: 0, queued: 0 }),
      endpoints: {},
    })
    expect(api.handle('GET', '/api/v1/admin/prompt-audit/events', query())).toMatchObject({ items: [], total: 0 })

    expect(api.handle('GET', '/api/v1/admin/settings/ip-risk', query())).toMatchObject({
      health: { redis_available: true, emergency_disabled: false, config_error: '' },
      config: expect.objectContaining({ whitelist: expect.any(Array) }),
    })
    expect(api.handle('GET', '/api/v1/admin/settings/ip-risk/events', query())).toMatchObject({ items: [] })
    expect(api.handle('GET', '/api/v1/admin/settings/ip-risk/bans', query())).toEqual({ items: [] })
    expect(api.handle('GET', '/api/v1/admin/settings/ip-risk/anonymous-bans', query())).toEqual({ items: [] })
    expect(api.handle('GET', '/api/v1/admin/settings/ip-audit', query())).toMatchObject({
      items: [],
      sources: expect.arrayContaining([expect.objectContaining({ id: 'anonymous_api' })]),
    })

    expect(api.handle('POST', '/api/v1/auth/oauth/pending/exchange', query(), {})).toEqual({
      error: 'invitation_required',
      resolved_email: 'preview@example.test',
    })
  })

  it('serves subsite auth ticket/exchange, owner console APIs, and super-admin subsite APIs', () => {
    const api = createMockApi(date)

    expect(
      api.handle('POST', '/api/v1/auth/subsite-ticket', query(), {
        subsite_domain: 'partner.example.test',
        redirect: '/keys',
      }),
    ).toMatchObject({
      ticket: expect.any(String),
      subsite_domain: 'partner.example.test',
      callback_url: expect.stringContaining('https://partner.example.test/auth/subsite-callback#ticket='),
    })
    expect(() =>
      api.handle('POST', '/api/v1/auth/subsite-ticket', query(), { subsite_domain: 'unknown.example.test' }),
    ).toThrow(PreviewError)

    expect(api.handle('POST', '/api/v1/auth/subsite-exchange', query(), { ticket: 'demo-ticket' })).toMatchObject({
      access_token: expect.any(String),
      user: expect.objectContaining({ owns_subsite: true }),
    })
    expect(() => api.handle('POST', '/api/v1/auth/subsite-exchange', query(), { ticket: 'expired' })).toThrow(PreviewError)

    expect(api.handle('GET', '/api/v1/subsite-admin/overview', query())).toMatchObject({
      subsite: expect.objectContaining({ id: 101, status: 'active' }),
      wallet: expect.objectContaining({ available_commission: expect.any(Number) }),
    })
    expect(api.handle('GET', '/api/v1/subsite-admin/domains', query())).toMatchObject({
      items: expect.any(Array),
      cname_target: 'cname.example.test',
    })
    const addedDomain = api.handle('POST', '/api/v1/subsite-admin/domains', query(), { domain: 'extra.example.test' }) as { id: number }
    expect(api.handle('POST', `/api/v1/subsite-admin/domains/${addedDomain.id}/verify-dns`, query(), {})).toMatchObject({
      verified: true,
      domain: { status: 'active', cert_status: 'pending_cert' },
    })
    expect(api.handle('POST', `/api/v1/subsite-admin/domains/${addedDomain.id}/check-cname`, query(), {})).toMatchObject({
      matched: true,
      target_configured: true,
      cname_target: 'cname.example.test',
    })
    expect(api.handle('POST', '/api/v1/subsite-admin/domains/205/check-https', query(), {})).toMatchObject({
      reachable: true,
      cert_status: 'active',
    })
    expect(api.handle('GET', '/api/v1/admin/subsites/config', query())).toMatchObject({
      cname_target: 'cname.example.test',
      db_cname_target: 'cname.example.test',
    })
    expect(api.handle('PUT', '/api/v1/admin/subsites/config', query(), { cname_target: 'edge.example.test' })).toMatchObject({
      cname_target: 'edge.example.test',
      db_cname_target: 'edge.example.test',
    })
    expect(() => api.handle('PUT', '/api/v1/admin/subsites/config', query(), { cname_target: '127.0.0.1' })).toThrow(PreviewError)
    expect(api.handle('GET', '/api/v1/subsite-admin/groups', query())).toMatchObject({ items: expect.any(Array) })
    expect(api.handle('GET', '/api/v1/subsite-admin/users', query())).toMatchObject({ total: 4 })
    expect(api.handle('GET', '/api/v1/subsite-admin/users', query('balance_disabled=true'))).toMatchObject({ total: 1 })
    expect(api.handle('GET', '/api/v1/subsite-admin/tickets', query())).toMatchObject({ total: 1 })
    expect(
      api.handle('POST', '/api/v1/subsite-admin/tickets', query(), {
        subject: '申请调整分站额度',
        content: '请协助核验新域名证书状态',
      }),
    ).toMatchObject({
      subject: '申请调整分站额度',
      status: 'open',
    })
    expect(api.handle('GET', '/api/v1/subsite-admin/tickets', query('search=申请调整'))).toMatchObject({ total: 1 })
    expect(api.handle('GET', '/api/v1/subsite-admin/tickets', query('search=no-match-xyz'))).toMatchObject({ total: 0 })
    expect(api.handle('GET', '/api/v1/subsite-admin/commission-ledger', query('search=demo-req-801'))).toMatchObject({ total: 1 })
    expect(api.handle('POST', '/api/v1/subsite-admin/redeem-codes', query(), { value: 5, count: 2, funding_source: 'balance' })).toMatchObject({
      total_deducted: 10,
      codes: expect.any(Array),
    })

    expect(api.handle('GET', '/api/v1/admin/subsites', query())).toMatchObject({
      total: 2,
      items: expect.arrayContaining([
        expect.objectContaining({ id: 101, dns_verified_domains_count: 1 }),
        expect.objectContaining({ id: 102, dns_verified_domains_count: 1 }),
      ]),
    })
    expect(api.handle('GET', '/api/v1/admin/subsites/config', query())).toMatchObject({
      awaiting_domains_count: 2,
    })
    expect(api.handle('GET', '/api/v1/admin/subsites', query('awaiting_domains=true'))).toMatchObject({
      total: 2,
    })
    // Re-verifying an already active domain preserves active status and active cert_status even with auto_approve_domains=false
    expect(api.handle('POST', '/api/v1/subsite-admin/domains/201/verify-dns', query(), {})).toMatchObject({
      verified: true,
      domain: { id: 201, status: 'active', cert_status: 'active' },
    })
    api.handle('PUT', '/api/v1/admin/subsites/101/policy', query(), {
      rebate_mode: 'spread_only',
      max_markup_ratio: 3,
      commission_freeze_days: 7,
      auto_approve_domains: true,
    })
    const autoDomain = api.handle('POST', '/api/v1/subsite-admin/domains', query(), { domain: 'auto.example.test' }) as { id: number }
    expect(api.handle('POST', `/api/v1/subsite-admin/domains/${autoDomain.id}/verify-dns`, query(), {})).toMatchObject({
      verified: true,
      domain: { status: 'active', cert_status: 'pending_cert' },
    })
    expect(api.handle('POST', '/api/v1/admin/subsites/102/approve', query(), {})).toMatchObject({ status: 'active' })
    expect(api.handle('GET', '/api/v1/admin/subsites/distributable-groups', query())).toMatchObject({ items: expect.any(Array) })
    const adminGroups = (api.handle('GET', '/api/v1/admin/subsites/distributable-groups', query()) as { items: Array<{ group_id: number }> }).items
    expect(
      api.handle('PUT', '/api/v1/admin/subsites/distributable-groups/batch', query(), {
        items: adminGroups.slice(0, 2).map((g) => ({
          group_id: g.group_id,
          subsite_distributable: true,
          subsite_min_rate_multiplier: null,
        })),
      }),
    ).toMatchObject({ updated_count: Math.min(2, adminGroups.length) })
    const ownerGroups = (api.handle('GET', '/api/v1/subsite-admin/groups', query()) as { items: Array<{ group_id: number; group_name: string; floor_rate_multiplier: number }> }).items
    expect(
      api.handle('PUT', '/api/v1/subsite-admin/groups/batch', query(), {
        items: ownerGroups.slice(0, 2).map((g, idx) => ({
          group_id: g.group_id,
          enabled: true,
          display_name: g.group_name,
          description: '',
          rate_multiplier: g.floor_rate_multiplier,
          sort_order: idx === 0 ? 7 : 0,
        })),
      }),
    ).toMatchObject({ updated_count: Math.min(2, ownerGroups.length) })
    const refreshedOwnerGroups = (api.handle('GET', '/api/v1/subsite-admin/groups', query()) as { items: Array<{ group_id: number; sort_order: number }> }).items
    expect(refreshedOwnerGroups.find((g) => g.group_id === ownerGroups[0].group_id)?.sort_order).toBe(7)
    expect(api.handle('GET', '/api/v1/admin/subsites/ledger', query('search=demo-req-802'))).toMatchObject({ total: 1 })
    expect(api.handle('GET', '/api/v1/admin/subsites/audit-logs', query('search=subsite.ticket.create'))).toMatchObject({ total: 1 })

    // Self-service subsite applications & config
    expect(api.handle('GET', '/api/v1/auth/me', query())).toMatchObject({ is_subsite_user: false })
    expect(api.handle('GET', '/api/v1/settings/public', query())).toMatchObject({
      subsite_enabled: true,
      subsite_self_apply_enabled: true,
    })
    expect(api.handle('PUT', '/api/v1/admin/settings', query(), { subsite_enabled: false })).toMatchObject({
      subsite_enabled: false,
    })
    expect(api.handle('GET', '/api/v1/settings/public', query())).toMatchObject({ subsite_enabled: false })
    expect(api.handle('PUT', '/api/v1/admin/settings', query(), { subsite_enabled: true })).toMatchObject({
      subsite_enabled: true,
    })
    expect(api.handle('GET', '/api/v1/settings/public', query())).toMatchObject({ subsite_enabled: true })
    expect(
      api.handle('PUT', '/api/v1/admin/subsites/config', query(), {
        self_apply_enabled: false,
        min_total_recharged: 1200,
        balance_fee: 150,
      }),
    ).toMatchObject({
      cname_target: 'edge.example.test',
      self_apply_enabled: false,
      min_total_recharged: 1200,
      balance_fee: 150,
    })
    expect(api.handle('GET', '/api/v1/settings/public', query())).toMatchObject({ subsite_self_apply_enabled: false })
    expect(
      api.handle('PUT', '/api/v1/admin/subsites/config', query(), {
        self_apply_enabled: true,
      }),
    ).toMatchObject({ self_apply_enabled: true })
    expect(api.handle('GET', '/api/v1/settings/public', query())).toMatchObject({ subsite_self_apply_enabled: true })
    expect(() =>
      api.handle('PUT', '/api/v1/admin/subsites/config', query(), {
        self_apply_enabled: false,
        default_rebate_mode: 'spread_only',
        default_commission_freeze_days: 366,
      }),
    ).toThrow()
    expect(api.handle('GET', '/api/v1/admin/subsites/config', query())).toMatchObject({
      self_apply_enabled: true,
      default_rebate_mode: 'hybrid',
      default_commission_freeze_days: 7,
    })
    expect(api.handle('GET', '/api/v1/admin/subsites/applications', query('status=pending'))).toMatchObject({
      total: 1,
    })
    expect(
      api.handle('POST', '/api/v1/admin/subsites/applications/3003/reject', query(), {
        reason: 'Need domain plan',
      }),
    ).toMatchObject({
      id: 3003,
      status: 'rejected',
      review_note: 'Need domain plan',
    })
    expect(api.handle('GET', '/api/v1/user/subsite-application', query())).toMatchObject({
      owns_subsite: true,
      can_apply: false,
      block_reason: 'already_owns_subsite',
    })
  })

  it('exposes ticket minimum balance gate in stats and enforces 403 TICKET_MIN_BALANCE_REQUIRED on low-balance user create', () => {
    const api = createMockApi(date)
    expect(api.handle('GET', '/api/v1/tickets/stats', query())).toMatchObject({
      can_create: true,
      min_create_balance: 20,
      current_balance: api.user.balance,
      balance_insufficient: false,
    })

    api.user.balance = 12.5
    expect(api.handle('GET', '/api/v1/tickets/stats', query())).toMatchObject({
      can_create: false,
      min_create_balance: 20,
      current_balance: 12.5,
      balance_insufficient: true,
    })
    expect(api.handle('GET', '/api/v1/admin/tickets/stats', query())).toMatchObject({
      can_create: true,
    })

    let caught: unknown
    try {
      api.handle('POST', '/api/v1/tickets', query(), { subject: 'Help', content: 'Blocked' })
    } catch (error) {
      caught = error
    }
    expect(caught).toBeInstanceOf(PreviewError)
    expect(caught).toMatchObject({
      status: 403,
      reason: 'TICKET_MIN_BALANCE_REQUIRED',
      metadata: { min_balance: '20', current_balance: '12.50' },
    })

    // Admin proactive ticket creation stays allowed.
    expect(
      api.handle('POST', '/api/v1/admin/tickets', query(), {
        user_id: api.user.id,
        subject: 'Admin message',
        content: 'Proactive outreach',
      }),
    ).toMatchObject({ ticket: { subject: 'Admin message' } })

    // Existing-ticket user with low balance can still upload reply attachments.
    expect(() => api.assertCanUploadTicketAttachment(false)).not.toThrow()

    // 0-ticket low-balance non-admin user is blocked on attachment upload; admin route remains allowed.
    api.user.id = 999999
    let uploadCaught: unknown
    try {
      api.assertCanUploadTicketAttachment(false)
    } catch (error) {
      uploadCaught = error
    }
    expect(uploadCaught).toBeInstanceOf(PreviewError)
    expect(uploadCaught).toMatchObject({
      status: 403,
      reason: 'TICKET_MIN_BALANCE_REQUIRED',
      metadata: { min_balance: '20', current_balance: '12.50' },
    })
    expect(() => api.assertCanUploadTicketAttachment(true)).not.toThrow()
  })

  it('handles subsite security isolation endpoints, origin-change secret wipe, SSRF/CRLF guards, and admin reset/disable', () => {
    const api = createMockApi(date)

    const initial = api.handle('GET', '/api/v1/subsite-admin/security', query()) as Record<string, unknown>
    expect(initial).toMatchObject({
      subsite_id: 101,
      captcha_provider: 'turnstile',
      turnstile_secret_key_configured: true,
      smtp_mode: 'custom',
      smtp_password_configured: true,
    })
    // Never leaks raw secrets
    expect(JSON.stringify(initial)).not.toContain('demo-turnstile-sealed')
    expect(JSON.stringify(initial)).not.toContain('demo-smtp-password')

    // Changing Turnstile site_key without new secret clears old secret -> fails closed
    expect(() =>
      api.handle('PUT', '/api/v1/subsite-admin/security/captcha', query(), {
        captcha_provider: 'turnstile',
        turnstile_site_key: '0x4AAAAAAANewSiteKey',
      }),
    ).toThrow(PreviewError)

    // Saving Aliyun captcha with new credentials works and keeps secrets redacted
    const aliyunUpdated = api.handle('PUT', '/api/v1/subsite-admin/security/captcha', query(), {
      captcha_provider: 'aliyun',
      aliyun_scene_id: 'scene-demo',
      aliyun_prefix: 'prefix-demo',
      aliyun_region: 'cn',
      aliyun_access_key_id: 'ak-demo',
      aliyun_access_key_secret: 'sk-demo',
    }) as Record<string, unknown>
    expect(aliyunUpdated).toMatchObject({
      captcha_provider: 'aliyun',
      aliyun_access_key_id_configured: true,
      aliyun_access_key_secret_configured: true,
    })

    // SMTP SSRF & CRLF guards + test send password reuse check
    expect(() =>
      api.handle('POST', '/api/v1/subsite-admin/security/smtp/test', query(), {
        smtp_host: '127.0.0.1',
        smtp_port: 25,
        smtp_from_email: 'a@example.test',
        smtp_use_tls: false,
      }),
    ).toThrow(PreviewError)
    expect(() =>
      api.handle('POST', '/api/v1/subsite-admin/security/smtp/test', query(), {
        smtp_host: 'smtp.evil.example.test',
        smtp_port: 587,
        smtp_from_email: 'a@example.test\r\nBcc: victim@example.test',
        smtp_use_tls: true,
      }),
    ).toThrow(PreviewError)
    expect(() =>
      api.handle('POST', '/api/v1/subsite-admin/security/smtp/test', query(), {
        smtp_host: 'smtp.other.example.test',
        smtp_port: 587,
        smtp_username: 'mailer@partner.example.test',
        smtp_from_email: 'noreply@partner.example.test',
        smtp_use_tls: true,
      }),
    ).toThrow(PreviewError)
    expect(
      api.handle('POST', '/api/v1/subsite-admin/security/smtp/test', query(), {
        smtp_host: 'smtp.partner.example.test',
        smtp_port: 587,
        smtp_username: 'mailer@partner.example.test',
        smtp_from_email: 'noreply@partner.example.test',
        smtp_use_tls: true,
        to_email: 'qa@example.test',
      }),
    ).toEqual({ ok: true })

    // Super-admin GET + force disable locks owner updates
    expect(api.handle('GET', '/api/v1/admin/subsites/101/security', query())).toMatchObject({
      subsite_id: 101,
      captcha_provider: 'aliyun',
    })
    const disabled = api.handle('POST', '/api/v1/admin/subsites/101/security/reset', query(), {
      scope: 'smtp',
      mode: 'disable',
      reason: 'Abuse prevention',
    }) as Record<string, unknown>
    expect(disabled).toMatchObject({
      smtp_mode: 'inherit_platform',
      smtp_password_configured: false,
      admin_disabled_smtp: true,
      admin_reset_reason: 'Abuse prevention',
    })
    expect(() =>
      api.handle('PUT', '/api/v1/subsite-admin/security/smtp', query(), {
        smtp_mode: 'custom',
        smtp_host: 'smtp.partner.example.test',
        smtp_port: 587,
        smtp_from_email: 'noreply@partner.example.test',
        smtp_use_tls: true,
        smtp_password: 'new-pw',
      }),
    ).toThrow(PreviewError)
  })

  it('keeps strictly one primary domain across verify-dns promotions', () => {
    const api = createMockApi(date)
    const firstPending = api.handle('POST', '/api/v1/subsite-admin/domains', query(), {
      domain: 'alpha-pending.example.test',
      is_primary: false,
    }) as { id: number }
    const secondPrimaryPending = api.handle('POST', '/api/v1/subsite-admin/domains', query(), {
      domain: 'beta-primary.example.test',
      is_primary: true,
    }) as { id: number }

    // Verifying firstPending while secondPrimaryPending is still pending promotes firstPending
    // and clears stale is_primary flags on other domains.
    const verifiedFirst = api.handle(
      'POST',
      `/api/v1/subsite-admin/domains/${firstPending.id}/verify-dns`,
      query(),
    ) as { domain: { id: number; status: string; is_primary: boolean } }
    expect(verifiedFirst.domain).toMatchObject({
      id: firstPending.id,
      status: 'active',
      is_primary: true,
    })

    // Verifying secondPrimaryPending afterwards must not create a second active primary domain.
    const verifiedSecond = api.handle(
      'POST',
      `/api/v1/subsite-admin/domains/${secondPrimaryPending.id}/verify-dns`,
      query(),
    ) as { domain: { id: number; status: string; is_primary: boolean } }
    expect(verifiedSecond.domain).toMatchObject({
      id: secondPrimaryPending.id,
      status: 'active',
      is_primary: false,
    })

    const listed = api.handle('GET', '/api/v1/subsite-admin/domains', query()) as {
      items: Array<{ id: number; status: string; is_primary: boolean }>
    }
    const primaryDomains = listed.items.filter((d) => d.is_primary)
    expect(primaryDomains).toHaveLength(1)
    expect(primaryDomains[0]?.id).toBe(firstPending.id)
  })

  it('serves stateful user/admin teams APIs, usage ?team_id= filtering, and teams_enabled flag', () => {
    const api = createMockApi(date)
    expect(api.handle('GET', '/api/v1/settings/public', query())).toMatchObject({ teams_enabled: true })

    const myTeams = api.handle('GET', '/api/v1/teams', query()) as Array<{ id: number; name: string }>
    expect(myTeams.length).toBeGreaterThanOrEqual(1)
    expect(api.handle('GET', `/api/v1/teams/${myTeams[0].id}`, query())).toMatchObject({ id: myTeams[0].id })

    const pending = api.handle('GET', '/api/v1/teams/invitations/mine', query()) as Array<{ id: number }>
    expect(pending.length).toBeGreaterThanOrEqual(1)

    const preview = api.handle('GET', '/api/v1/teams/invitations/preview', query('token=demo-invite-token-1')) as { valid: boolean }
    expect(preview.valid).toBe(true)

    const createdTeam = api.handle('POST', '/api/v1/teams', query(), { name: 'Preview QA Team' }) as { id: number; name: string }
    expect(createdTeam.name).toBe('Preview QA Team')

    const deposit = api.handle('POST', `/api/v1/teams/${createdTeam.id}/wallet/deposit`, query(), { amount: 10 }) as { team_balance: number }
    expect(deposit.team_balance).toBe(10)

    const createdKey = api.handle('POST', `/api/v1/teams/${createdTeam.id}/api-keys`, query(), {
      name: 'Fresh Team Key',
      quota: 1,
    }) as { id: number; quota_used: number; usage_1d: number; usage_7d: number; last_used_at: string | null }
    expect(createdKey.id).toBeGreaterThan(403)
    expect(createdKey.quota_used).toBe(0)
    expect(createdKey.usage_1d).toBe(0)
    expect(createdKey.usage_7d).toBe(0)
    expect(createdKey.last_used_at).toBeNull()

    const createdInvite = api.handle('POST', `/api/v1/teams/${createdTeam.id}/invitations`, query(), {
      invite_type: 'link',
      role: 'member',
    }) as { invitation: { id: number } }
    expect(createdInvite.invitation.id).toBeGreaterThan(302)

    const teamUsage = api.handle('GET', '/api/v1/usage', query('team_id=1')) as PaginatedResponse<UsageLog & { team_id?: number }>
    expect(teamUsage.total).toBeGreaterThan(0)
    expect(teamUsage.items.every(row => row.team_id === 1)).toBe(true)

    const adminTeams = api.handle('GET', '/api/v1/admin/teams', query()) as PaginatedResponse<{ id: number }>
    expect(adminTeams.total).toBeGreaterThanOrEqual(2)
    expect(api.handle('GET', `/api/v1/admin/users/${api.user.id}/teams`, query())).toEqual(
      expect.arrayContaining([expect.objectContaining({ team_id: 1 })]),
    )
  })

  it('serves R1 affiliate, R2 self-operated, R3 bonus codes, and super-admin supervision mocks', () => {
    const api = createMockApi(date)

    const affCfg = api.handle('GET', '/api/v1/subsite-admin/affiliate-config', query()) as { enabled: boolean; rate_percent: number }
    expect(affCfg.enabled).toBe(true)
    expect(api.handle('PUT', '/api/v1/subsite-admin/affiliate-config', query(), { enabled: true, rate_percent: 6.5 })).toMatchObject({ rate_percent: 6.5 })
    expect(api.handle('PUT', '/api/v1/subsite-admin/users/910001/affiliate-rate', query(), { rate_percent: 9 })).toMatchObject({ rate_percent: 9 })
    const subsiteRecords = api.handle('GET', '/api/v1/subsite-admin/affiliate-records', query()) as {
      items: Array<{ id: number; action: string; platform_amount: number; subsite_owner_excess_amount: number; rebate_amount: number }>
      total: number
      summary: { total_accrued: number; total_reversed: number; platform_amount: number; subsite_owner_excess_amount: number }
    }
    expect(subsiteRecords.total).toBeGreaterThanOrEqual(5)
    expect(JSON.stringify(subsiteRecords)).not.toMatch(/kedaya|sub2api/i)
    for (const item of subsiteRecords.items) {
      expect(Number((item.platform_amount + item.subsite_owner_excess_amount).toFixed(2))).toBe(
        Number(item.rebate_amount.toFixed(2)),
      )
    }
    expect(subsiteRecords.summary.total_accrued).toBeGreaterThan(0)
    expect(subsiteRecords.summary.total_reversed).toBeGreaterThan(0)

    const userRecords = api.handle('GET', '/api/v1/user/aff/records', query()) as {
      items: Array<{ id: number; action: string; source_type: string; status: string; amount: number; source_user_id?: number | null }>
      total: number
      summary: { total_accrued: number; total_transferred: number; total_reversed: number }
    }
    expect(userRecords.total).toBeGreaterThanOrEqual(6)
    expect(JSON.stringify(userRecords)).not.toMatch(/kedaya|sub2api|out_trade_no|pay_amount|platform_amount/i)
    const filteredByInvitee = api.handle('GET', '/api/v1/user/aff/records', query('source_user_id=900101')) as {
      items: Array<{ source_user_id?: number | null }>
    }
    expect(filteredByInvitee.items.length).toBeGreaterThan(0)
    expect(filteredByInvitee.items.every((item) => item.source_user_id === 900101)).toBe(true)
    expect(() => api.handle('GET', '/api/v1/user/aff/records', query('action=invalid_enum'))).toThrow()
    const beforeTransferTotal = userRecords.total
    api.handle('POST', '/api/v1/user/aff/transfer', query(), {})
    const afterTransfer = api.handle('GET', '/api/v1/user/aff/records', query()) as {
      items: Array<{ action: string; amount: number; snapshot_available: boolean }>
      total: number
    }
    expect(afterTransfer.total).toBe(beforeTransferTotal + 1)
    expect(afterTransfer.items[0]).toMatchObject({ action: 'transfer', snapshot_available: true })
    expect(afterTransfer.items[0].amount).toBeLessThan(0)

    const createdAcc = api.handle('POST', '/api/v1/subsite-admin/self-operated/accounts', query(), {
      name: 'Mock Anthropic',
      platform: 'anthropic',
      type: 'apikey',
      credentials: { api_key: 'test-key-must-not-leak' },
    }) as { id: number }
    const createdGrp = api.handle('POST', '/api/v1/subsite-admin/self-operated/groups', query(), {
      name: 'Mock Bonus Group',
      platform: 'anthropic',
      rate_multiplier: 1,
      self_operated_funding_mode: 'bonus_only',
      search_price_per_1k: 7.5,
    }) as { id: number; search_price_per_1k?: number | null }
    expect(createdGrp.search_price_per_1k).toBe(7.5)
    expect(api.handle('PUT', `/api/v1/subsite-admin/self-operated/groups/${createdGrp.id}`, query(), {
      search_price_per_1k: 0,
    })).toMatchObject({ search_price_per_1k: 0 })
    expect(api.handle('PUT', `/api/v1/subsite-admin/self-operated/groups/${createdGrp.id}`, query(), {
      search_price_per_1k: null,
    })).toMatchObject({ search_price_per_1k: null })
    expect(api.handle('PUT', `/api/v1/subsite-admin/self-operated/groups/${createdGrp.id}/accounts`, query(), {
      account_ids: [createdAcc.id],
    })).toMatchObject({ group_id: createdGrp.id, account_ids: [createdAcc.id] })
    expect(api.handle('PATCH', `/api/v1/subsite-admin/self-operated/groups/${createdGrp.id}/funding-mode`, query(), {
      self_operated_funding_mode: 'balance_only',
    })).toMatchObject({ self_operated_funding_mode: 'balance_only' })

    const issuedBonus = api.handle('POST', '/api/v1/subsite-admin/bonus-redeem-codes', query(), {
      value: 12,
      count: 1,
    }) as { codes: string[]; count: number }
    expect(issuedBonus.count).toBe(1)
    expect(api.handle('POST', '/api/v1/redeem', query(), { code: issuedBonus.codes[0] })).toMatchObject({
      type: 'subsite_bonus',
      value: 12,
      new_subsite_bonus_balance: 27,
    })
    expect(api.handle('GET', '/api/v1/user/subsite-bonus', query())).toMatchObject({
      balance: 27,
      ledger: { items: expect.any(Array) },
    })

    expect(api.handle('GET', '/api/v1/admin/subsites/self-operated/groups', query())).toMatchObject({
      items: expect.arrayContaining([expect.objectContaining({ id: createdGrp.id })]),
    })
    expect(api.handle('PATCH', `/api/v1/admin/subsites/self-operated/groups/${createdGrp.id}/status`, query(), {
      status: 'disabled',
      reason: 'QA audit',
    })).toMatchObject({ status: 'disabled' })

    const grpDetail = api.handle('GET', `/api/v1/subsite-admin/self-operated/groups/${createdGrp.id}`, query()) as {
      bound_accounts: Array<{ account_id: number; rate_multiplier: number }>
    }
    expect(grpDetail.bound_accounts).toEqual(
      expect.arrayContaining([expect.objectContaining({ account_id: createdAcc.id, rate_multiplier: 1 })]),
    )

    const dupAcc = api.handle('POST', `/api/v1/subsite-admin/self-operated/accounts/${createdAcc.id}/duplicate`, query()) as {
      id: number
      status: string
      schedulable: boolean
      group_ids: number[]
    }
    expect(dupAcc.id).toBeGreaterThan(createdAcc.id)
    expect(dupAcc.status).toBe('active')
    expect(dupAcc.schedulable).toBe(false)
    expect(dupAcc.group_ids).toEqual([createdGrp.id])

    const idempotentAccFirst = api.handle(
      'POST',
      `/api/v1/subsite-admin/self-operated/accounts/${createdAcc.id}/duplicate`,
      query(),
      {},
      { 'idempotency-key': 'idem-acc-copy-1' },
    ) as { id: number }
    const idempotentAccSecond = api.handle(
      'POST',
      `/api/v1/subsite-admin/self-operated/accounts/${createdAcc.id}/duplicate`,
      query(),
      {},
      { 'idempotency-key': 'idem-acc-copy-1' },
    ) as { id: number }
    expect(idempotentAccSecond.id).toBe(idempotentAccFirst.id)

    const idempotentGrpFirst = api.handle(
      'POST',
      `/api/v1/subsite-admin/self-operated/groups/${createdGrp.id}/duplicate`,
      query(),
      {},
      { 'idempotency-key': 'idem-grp-copy-1' },
    ) as { id: number; status: string }
    const idempotentGrpSecond = api.handle(
      'POST',
      `/api/v1/subsite-admin/self-operated/groups/${createdGrp.id}/duplicate`,
      query(),
      {},
      { 'idempotency-key': 'idem-grp-copy-1' },
    ) as { id: number }
    expect(idempotentGrpFirst.status).toBe('disabled')
    expect(idempotentGrpSecond.id).toBe(idempotentGrpFirst.id)

    const seededAccounts = api.handle('GET', '/api/v1/subsite-admin/self-operated/accounts', query()) as {
      items: Array<{ id: number; extra?: { upstream_billing_rate_sync_enabled?: boolean } }>
    }
    expect(seededAccounts.items.find((a) => a.id === 9101)?.extra?.upstream_billing_rate_sync_enabled).toBe(true)

    expect(api.handle('POST', '/api/v1/subsite-admin/self-operated/accounts/batch', query(), {
      ids: [dupAcc.id],
      action: 'enable',
    })).toMatchObject({ success_count: 1, failed_count: 0, success_ids: [dupAcc.id] })

    const usagePage = api.handle('GET', '/api/v1/subsite-admin/usage', query()) as { items: unknown[]; total: number }
    expect(usagePage.total).toBeGreaterThan(0)
    const compactionUsage = api.handle('GET', '/api/v1/subsite-admin/usage', query('native_compaction_v2=true&billing_type=1')) as {
      items: Array<{ id: number; native_compaction_v2?: boolean; billing_type?: number }>
      total: number
    }
    expect(compactionUsage.total).toBe(1)
    expect(compactionUsage.items[0]).toMatchObject({ native_compaction_v2: true, billing_type: 1 })
    expect(api.handle('GET', '/api/v1/subsite-admin/usage/users', query('q=sub-user-2'))).toEqual([
      expect.objectContaining({ id: 910002, email: 'sub-user-2@example.test', deleted: false }),
    ])
    expect(api.handle('GET', '/api/v1/subsite-admin/usage/api-keys', query('q=开发'))).toEqual([
      expect.objectContaining({ id: 402, user_id: 910002 }),
    ])
    expect(api.handle('POST', '/api/v1/subsite-admin/announcements/batch', query(), {
      ids: [301],
      action: 'status',
      status: 'archived',
    })).toMatchObject({ success_count: 1, failed_count: 0, success_ids: [301] })
    expect(() =>
      api.handle('POST', '/api/v1/subsite-admin/announcements/batch', query(), {
        ids: [301],
        action: 'status',
        status: 'disabled',
      }),
    ).toThrow('announcement status is invalid')
    expect(api.handle('GET', '/api/v1/subsite-admin/usage/stats', query())).toMatchObject({
      total_requests: usagePage.total,
      total_account_cost: 0,
    })
    expect(api.handle('GET', '/api/v1/subsite-admin/usage/groups', query())).toEqual(
      expect.arrayContaining([expect.objectContaining({ id: createdGrp.id })]),
    )
    const csv = api.exportSubsiteUsageCsv(query())
    expect(csv.startsWith('\ufeffid,created_at,user_email')).toBe(true)

    // R4 self-operated models, billing probe & anomaly override mocks
    expect(api.handle('GET', `/api/v1/subsite-admin/self-operated/accounts/${createdAcc.id}/models`, query())).toEqual(
      expect.arrayContaining([expect.objectContaining({ id: 'claude-sonnet-4-6' })]),
    )
    expect(api.handle('POST', `/api/v1/subsite-admin/self-operated/accounts/${createdAcc.id}/models/sync-upstream`, query())).toEqual({
      models: expect.arrayContaining(['claude-sonnet-4-6']),
    })
    expect(api.handle('POST', '/api/v1/subsite-admin/self-operated/accounts/models/sync-upstream-preview', query(), {
      platform: 'openai',
      type: 'apikey',
      api_key: 'test-key-must-not-leak',
    })).toEqual({
      models: expect.arrayContaining(['gpt-5']),
    })
    expect(() =>
      api.handle('POST', '/api/v1/subsite-admin/self-operated/accounts/models/sync-upstream-preview', query(), {
        platform: 'openai',
        type: 'apikey',
        api_key: 'test-key-must-not-leak',
        base_url: 'http://127.0.0.1:8080',
      }),
    ).toThrow('安全策略拦截')
    const pagedRates = api.handle('GET', '/api/v1/subsite-admin/self-operated/accounts/upstream-billing-rates', query('platform=anthropic&page=1&page_size=1')) as {
      items: unknown[]
      total: number
      page: number
      page_size: number
    }
    expect(pagedRates.items).toHaveLength(1)
    expect(pagedRates.page).toBe(1)
    expect(pagedRates.page_size).toBe(1)
    expect(pagedRates.total).toBeGreaterThanOrEqual(2)
    expect(api.handle('GET', '/api/v1/subsite-admin/self-operated/accounts/upstream-billing-rates', query('platform=anthropic&search=异常倍率&page=1&page_size=10'))).toMatchObject({
      items: expect.arrayContaining([expect.objectContaining({ account_id: 9103 })]),
      total: 1,
      page: 1,
      page_size: 10,
    })
    expect(api.handle('PUT', '/api/v1/subsite-admin/self-operated/accounts/9101/upstream-billing-probe', query(), {
      enabled: true,
      rate_sync_enabled: true,
    })).toEqual({
      account_id: 9101,
      enabled: true,
      rate_sync_enabled: true,
    })
    expect(() =>
      api.handle('PUT', '/api/v1/subsite-admin/self-operated/accounts/9101', query(), {
        rate_multiplier: 2.5,
      }),
    ).toThrow('请先关闭后再手动修改倍率')
    expect(
      api.handle('PUT', '/api/v1/subsite-admin/self-operated/accounts/9101', query(), {
        probe_enabled: true,
        rate_sync_enabled: false,
        rate_multiplier: 2.5,
      }),
    ).toMatchObject({
      id: 9101,
      rate_multiplier: 2.5,
      extra: expect.objectContaining({
        upstream_billing_probe_enabled: true,
        upstream_billing_rate_sync_enabled: false,
      }),
    })
    expect(api.handle('POST', '/api/v1/subsite-admin/self-operated/accounts/9103/upstream-billing-probe', query(), {
      confirm_override: true,
    })).toMatchObject({
      account_id: 9103,
      snapshot: expect.objectContaining({
        rate_sync_rejected_reason: expect.any(String),
        synced_rate_multiplier: 1,
      }),
    })
    expect(() =>
      api.handle('POST', '/api/v1/subsite-admin/self-operated/accounts/9103/upstream-billing-probe', query(), {
        confirm_rate_anomaly: true,
      }),
    ).toThrow('预期倍率')
    expect(api.handle('POST', '/api/v1/subsite-admin/self-operated/accounts/9103/upstream-billing-probe', query(), {
      confirm_rate_anomaly: true,
      expected_rate_multiplier: 6.0,
    })).toMatchObject({
      account_id: 9103,
      snapshot: expect.objectContaining({
        rate_sync_rejected_reason: 'confirmed_rate_changed',
        rate_sync_rejected_value: 8.5,
        synced_rate_multiplier: 1,
      }),
    })
    expect(api.handle('POST', '/api/v1/subsite-admin/self-operated/accounts/9103/upstream-billing-probe', query(), {
      confirm_rate_anomaly: true,
      expected_rate_multiplier: 8.5,
    })).toMatchObject({
      account_id: 9103,
      snapshot: expect.objectContaining({ synced_rate_multiplier: 8.5 }),
    })

    // Non-canonical IPv4 / IPv6 / api_base_urls / custom_base_url SSRF rejection
    for (const ssrfUrl of [
      'http://127.1/v1',
      'http://2130706433/v1',
      'http://0xa9fea9fe/latest/meta-data/',
      'http://0177.0.0.1/v1',
      'http://[::1]:8080/v1',
      'http://[::ffff:127.0.0.1]/v1',
      'https://user:pass@api.anthropic.com',
      'https://svc.internal/v1',
      'http://127.0.0.1../v1',
    ]) {
      expect(() =>
        api.handle('POST', '/api/v1/subsite-admin/self-operated/accounts', query(), {
          name: 'SSRF Test',
          platform: 'openai',
          type: 'apikey',
          credentials: { api_base_urls: { default: ssrfUrl } },
        }),
      ).toThrow('安全策略拦截')
    }
    expect(() =>
      api.handle('POST', '/api/v1/subsite-admin/self-operated/accounts/models/sync-upstream-preview', query(), {
        platform: 'openai',
        type: 'apikey',
        api_base_urls: { default: 'http://10.0.0.5:8080' },
      }),
    ).toThrow('安全策略拦截')

    // R5 self-operated channels & scoped monitor-v2 mocks
    const selfChannels = api.handle('GET', '/api/v1/subsite-admin/self-operated/channels', query()) as {
      items: Array<{ id: number; features_config?: unknown; model_pricing: Array<{ time_pricing: unknown }> }>
    }
    expect(selfChannels.items).toHaveLength(1)
    expect(selfChannels.items[0].features_config).toBeUndefined()
    expect(selfChannels.items[0].model_pricing[0].time_pricing).toBeTruthy()
    expect(api.handle('GET', '/api/v1/subsite-admin/self-operated/channels/model-pricing', query('model=claude-sonnet-4-6'))).toMatchObject({
      found: true,
    })
    expect(api.handle('GET', '/api/v1/subsite-admin/self-operated/channels/pricing/sync-models', query('platform=anthropic'))).toMatchObject({
      models: expect.arrayContaining(['claude-sonnet-4-6']),
    })
    const createdChannel = api.handle('POST', '/api/v1/subsite-admin/self-operated/channels', query(), {
      name: 'Self Channel #2',
      group_ids: [createdGrp.id],
      features_config: { expose_response_model: true },
    }) as { id: number; features_config?: unknown }
    expect(createdChannel.id).toBeGreaterThan(0)
    expect(createdChannel.id).not.toBe(8501)
    expect(createdChannel.features_config).toBeUndefined()
    expect(() =>
      api.handle('POST', '/api/v1/subsite-admin/self-operated/channels', query(), {
        name: 'Conflict Channel',
        group_ids: [createdGrp.id],
      }),
    ).toThrow('已绑定')
    expect(() =>
      api.handle('POST', '/api/v1/subsite-admin/self-operated/channels', query(), {
        name: 'Foreign Channel',
        group_ids: [99999],
      }),
    ).toThrow('仅允许绑定本分站自营分组')

    const subsiteMonitorMatrix = api.handle('GET', '/api/v1/subsite-admin/self-operated/channel-monitor-v2/matrix', query('range=90m&group_by=platform_group')) as MonitorMatrixResponse
    expect(subsiteMonitorMatrix.items.length).toBeGreaterThan(0)
    expect(api.handle('GET', '/api/v1/subsite-admin/self-operated/channel-monitor-v2/matrix', query('range=90m&group_id=999999'))).toMatchObject({
      items: [],
    })
    expect(api.handle('GET', '/api/v1/subsite-admin/self-operated/channel-monitor-v2/snapshot', query('range=90m&group_id=999999'))).toMatchObject({
      metrics: { request_count: 0 },
      trend: [],
    })
    expect(api.handle('GET', '/api/v1/subsite-admin/self-operated/channel-monitor-v2/quality-events', query('group_id=8101'))).toMatchObject({
      group_id: 8101,
      events: expect.arrayContaining([expect.objectContaining({ id: 7001 })]),
    })
    expect(api.handle('GET', '/api/v1/subsite-admin/self-operated/channel-monitor-v2/quality-events/7001/artwork', query('group_id=8101'))).toMatchObject({
      id: 7001,
      group_id: 8101,
      response_text: expect.stringContaining('<svg'),
    })
    expect(api.handle('GET', '/api/v1/subsite-admin/self-operated/channel-monitor-v2/users', query())).toMatchObject({
      items: expect.arrayContaining([expect.objectContaining({ user_id: 910001 })]),
    })

    // R6 Channel C (request-only + 404 on legacy direct refund) & Channels A/B offline clawbacks
    const allOrders = api.handle('GET', '/api/v1/subsite-admin/orders', query()) as {
      items: Array<{ id: number; status: string }>
    }
    expect(allOrders.items.length).toBeGreaterThanOrEqual(5)
    const filteredOrders = api.handle(
      'GET',
      '/api/v1/subsite-admin/orders',
      query('status=REFUND_REQUESTED&payment_type=stripe&search=002'),
    ) as { items: Array<{ id: number; status: string }> }
    expect(filteredOrders.items).toHaveLength(1)
    expect(filteredOrders.items[0].id).toBe(702)

    const firstOrder = allOrders.items[0] as { id: number; created_at?: string }
    if (firstOrder?.created_at) {
      const nextCursorOrders = api.handle(
        'GET',
        '/api/v1/subsite-admin/orders',
        query(`before_created_at=${encodeURIComponent(firstOrder.created_at)}&before_id=${firstOrder.id}&page_size=2`),
      ) as { items: Array<{ id: number }>; total: number }
      expect(nextCursorOrders.total).toBeGreaterThanOrEqual(5)
      expect(nextCursorOrders.items.every((row) => row.id !== firstOrder.id)).toBe(true)
    }

    const usageTrend = api.handle(
      'GET',
      '/api/v1/subsite-admin/usage/dashboard/trend',
      query('granularity=day'),
    ) as { trend: Array<{ date: string; requests: number }> }
    expect(Array.isArray(usageTrend.trend)).toBe(true)
    const usageModels = api.handle(
      'GET',
      '/api/v1/subsite-admin/usage/dashboard/models',
      query(),
    ) as { models: Array<{ model: string; total_tokens: number }> }
    expect(Array.isArray(usageModels.models)).toBe(true)

    const order703Detail = api.handle('GET', '/api/v1/subsite-admin/orders/703', query()) as {
      order: { id: number; status: string; settled_refund_amount?: number; refund_decision?: string }
      user_balance: number
      auditLogs: Array<{ action: string }>
    }
    expect(order703Detail.order.status).toBe('PARTIALLY_REFUNDED')
    expect(order703Detail.order.settled_refund_amount).toBe(8)
    expect(order703Detail.order.refund_decision).toBe('rejected')
    expect(order703Detail.auditLogs.some((l) => l.action === 'REFUND_REJECTED')).toBe(true)

    expect(() =>
      api.handle('POST', '/api/v1/subsite-admin/orders/701/refund', query(), {
        amount: 10,
        reason: 'Legacy direct refund removed',
      }),
    ).toThrow('不支持直接发起支付网关退款')

    expect(() =>
      api.handle('POST', '/api/v1/subsite-admin/orders/704/refund/query', query(), {}),
    ).toThrow('不支持直接发起支付网关退款')

    expect(() =>
      api.handle('POST', '/api/v1/subsite-admin/orders/703/refund-request', query(), {
        amount: 25,
        reason: 'Exceeds remaining 20',
        idempotency_key: 'req-over-703',
      }),
    ).toThrow('超出剩余可退额度')

    const reqRes = api.handle('POST', '/api/v1/subsite-admin/orders/701/refund-request', query(), {
      amount: 14,
      reason: 'Customer requested full refund',
      idempotency_key: 'req-701-key-1',
    }) as { order: { status: string; refund_amount: number }; idempotent_replay?: boolean }
    expect(reqRes.order).toMatchObject({ status: 'REFUND_REQUESTED', refund_amount: 14 })
    expect(reqRes.idempotent_replay).toBe(false)

    // Replay with same idempotency_key succeeds idempotently
    expect(
      api.handle('POST', '/api/v1/subsite-admin/orders/701/refund-request', query(), {
        amount: 14,
        reason: 'Customer requested full refund',
        idempotency_key: 'req-701-key-1',
      }),
    ).toMatchObject({ idempotent_replay: true })

    // Conflict on different parameters with same idempotency_key
    expect(() =>
      api.handle('POST', '/api/v1/subsite-admin/orders/701/refund-request', query(), {
        amount: 10,
        reason: 'Tampered',
        idempotency_key: 'req-701-key-1',
      }),
    ).toThrow('幂等')

    // Channels A & B: two-tier clawback-preview, bonus-clawback, balance-clawback, balance-disabled & disable-and-reclaim
    const preview910002 = api.handle('GET', '/api/v1/subsite-admin/users/910002/clawback-preview', query()) as {
      bonus_balance: number
      available_balance: number
      owner_net_funded: number
      max_refundable_clawback: number
      forfeitable_balance: number
      max_balance_clawback: number
    }
    expect(preview910002).toMatchObject({
      bonus_balance: 12.5,
      available_balance: 16.2,
      owner_net_funded: 10,
      max_refundable_clawback: 10,
      forfeitable_balance: 6.2,
      max_balance_clawback: 16.2,
    })

    const bonusCb = api.handle('POST', '/api/v1/subsite-admin/users/910002/bonus-clawback', query(), {
      zero_out: true,
      reason: 'Reclaim promo bonus',
      idempotency_key: 'cb-bonus-1',
    }) as { deducted_amount: number; after_balance: number; zero_out: boolean }
    expect(bonusCb).toMatchObject({ deducted_amount: 12.5, after_balance: 0, zero_out: true })

    expect(() =>
      api.handle('POST', '/api/v1/subsite-admin/users/910002/balance-clawback', query(), {
        amount: 20,
        reason: 'Exceeds available balance 16.2',
        idempotency_key: 'cb-bal-over',
      }),
    ).toThrow('可用主余额')

    const balCb = api.handle('POST', '/api/v1/subsite-admin/users/910002/balance-clawback', query(), {
      amount: 12,
      reason: 'Two-tier refund settlement',
      idempotency_key: 'cb-bal-1',
    }) as { deducted_amount: number; after_balance: number; owner_net_funded_remaining: number; forfeited_amount: number }
    expect(balCb).toMatchObject({
      deducted_amount: 12,
      after_balance: 6.2,
      owner_net_funded_remaining: 0,
      forfeited_amount: 2,
    })

    expect(
      api.handle('PUT', '/api/v1/subsite-admin/users/910002/balance-disabled', query(), {
        balance_disabled: true,
        reason: 'Risk freeze',
      }),
    ).toMatchObject({ id: 910002, balance_disabled: true })

    expect(
      api.handle('POST', '/api/v1/subsite-admin/users/910003/disable-and-reclaim', query(), {
        reclaim_mode: 'owner_funded',
        reason: 'Redeem code refund',
        idempotency_key: 'dr-910003',
      }),
    ).toMatchObject({
      user_id: 910003,
      status: 'disabled',
      balance_deducted: 1,
      forfeited_amount: 0,
    })
  })

  it('serves demo admin ops error list, detail and correlated upstream errors with request/upstream IDs', () => {
    const api = createMockApi(date)
    const list = api.handle('GET', '/api/v1/admin/ops/errors', query('page=1&page_size=20')) as PaginatedResponse<{
      id: number
      request_id: string
      upstream_request_id: string
    }>
    expect(list.items.length).toBeGreaterThanOrEqual(3)
    expect(list.items[0]).toMatchObject({
      id: 8801,
      request_id: 'req_550e8400e29b41d4a716446655448801',
      upstream_request_id: '202612040343110636313488268d9d6hBPJEqUy',
    })
    const detail = api.handle('GET', '/api/v1/admin/ops/request-errors/8801', query()) as {
      id: number
      upstream_request_id: string
    }
    expect(detail).toMatchObject({
      id: 8801,
      upstream_request_id: '202612040343110636313488268d9d6hBPJEqUy',
    })
    const correlated = api.handle('GET', '/api/v1/admin/ops/request-errors/8801/upstream-errors', query()) as PaginatedResponse<{
      upstream_request_id: string
    }>
    expect(correlated.items).toHaveLength(1)
    expect(correlated.items[0].upstream_request_id).toBe('202612040343110636313488268d9d6hBPJEqUy')
  })

  it('serves invoice download, reject/cancel order release, sync progression, and clear API key parity', () => {
    const api = createMockApi(date)

    // 1. downloadInvoice: valid PDF for completed, 409 for non-downloadable, 404 for missing
    const pdf = api.downloadInvoice(7101, false, 'pdf')
    expect(pdf.contentType).toBe('application/pdf')
    expect(pdf.filename).toBe('invoice-7101.pdf')
    const pdfText = pdf.data.toString('utf8')
    expect(pdfText.startsWith('%PDF-1.4')).toBe(true)
    expect(pdfText).toContain('INV202612010001DEMO')

    expect(() => api.downloadInvoice(7102, true, 'pdf')).toThrow(
      expect.objectContaining({ status: 409, reason: 'INVOICE_NOT_DOWNLOADABLE' }),
    )
    expect(() => api.downloadInvoice(999999, false, 'pdf')).toThrow(
      expect.objectContaining({ status: 404 }),
    )

    // 2. Submit invoice on eligible order 51005 -> reject releases order.invoice and refunds balance
    const initialBalance = api.user.balance
    const createdForReject = api.handle('POST', '/api/v1/payment/invoices', query(), {
      payment_order_ids: [51005],
      buyer_name: '测试退回释放有限公司',
      category: 'normal',
      seller: 'default',
      tax_rate: 'EXEMPT',
      item_name: '技术服务费',
    }) as { invoice: { id: number; status: string; fee_balance_amount: number } }
    expect(createdForReject.invoice.status).toBe('PENDING_REVIEW')
    expect(api.user.balance).toBeLessThan(initialBalance)
    expect((api.handle('GET', '/api/v1/payment/orders/51005', query()) as PaymentOrder & { invoice?: unknown }).invoice).toBeDefined()

    const rejected = api.handle('POST', `/api/v1/admin/payment/invoices/${createdForReject.invoice.id}/reject`, query(), {
      reason: '抬头不一致',
    }) as { status: string; fee_refunded: boolean }
    expect(rejected).toMatchObject({ status: 'REJECTED', fee_refunded: true })
    expect(api.user.balance).toBeCloseTo(initialBalance, 4)
    expect((api.handle('GET', '/api/v1/payment/orders/51005', query()) as PaymentOrder & { invoice?: unknown }).invoice).toBeUndefined()

    // 3. Submit -> approve (QUEUED) -> cancel while QUEUED releases linked orders & refunds fee
    const createdForCancel = api.handle('POST', '/api/v1/payment/invoices', query(), {
      payment_order_ids: [51005, 51003],
      buyer_name: '测试取消开票有限公司',
      category: 'normal',
      seller: 'default',
      tax_rate: 'EXEMPT',
      item_name: '技术服务费',
    }) as { invoice: { id: number } }

    // Repeating reject on previously rejected invoice A must NOT clear order 51005's association with invoice B
    api.handle('POST', `/api/v1/admin/payment/invoices/${createdForReject.invoice.id}/reject`, query(), {
      reason: '重复点击拒绝',
    })
    expect((api.handle('GET', '/api/v1/payment/orders/51005', query()) as PaymentOrder & { invoice?: { invoice_request_id: number } }).invoice?.invoice_request_id).toBe(createdForCancel.invoice.id)

    const approvedForCancel = api.handle('POST', `/api/v1/admin/payment/invoices/${createdForCancel.invoice.id}/approve`, query(), {}) as {
      status: string
      upstream_invoice_id: string
    }
    expect(approvedForCancel.status).toBe('QUEUED')
    expect(approvedForCancel.upstream_invoice_id).toBe(`inv_demo_${createdForCancel.invoice.id}`)

    const cancelled = api.handle('POST', `/api/v1/admin/payment/invoices/${createdForCancel.invoice.id}/cancel`, query(), {
      reason: '测试取消释放',
    }) as { status: string; fee_refunded: boolean }
    expect(cancelled).toMatchObject({ status: 'CANCELLED', fee_refunded: true })
    expect(api.user.balance).toBeCloseTo(initialBalance, 4)
    expect((api.handle('GET', '/api/v1/payment/orders/51005', query()) as PaymentOrder & { invoice?: unknown }).invoice).toBeUndefined()
    expect((api.handle('GET', '/api/v1/payment/orders/51003', query()) as PaymentOrder & { invoice?: unknown }).invoice).toBeUndefined()

    // 4. Submit -> approve (QUEUED) -> sync advances QUEUED -> COMPLETED (downloadable); cancelling COMPLETED rejects 409
    const createdForSync = api.handle('POST', '/api/v1/payment/invoices', query(), {
      payment_order_ids: [51005, 51003],
      buyer_name: '测试同步开票有限公司',
      category: 'normal',
      seller: 'default',
      tax_rate: 'EXEMPT',
      item_name: '技术服务费',
    }) as { invoice: { id: number } }
    const approved = api.handle('POST', `/api/v1/admin/payment/invoices/${createdForSync.invoice.id}/approve`, query(), {}) as {
      status: string
      upstream_invoice_id: string
    }
    expect(approved.status).toBe('QUEUED')
    expect(approved.upstream_invoice_id).toBe(`inv_demo_${createdForSync.invoice.id}`)

    const synced = api.handle('POST', `/api/v1/payment/invoices/${createdForSync.invoice.id}/sync`, query(), {}) as {
      status: string
      downloadable: boolean
      upstream_invoice_id: string
    }
    expect(synced).toMatchObject({
      status: 'COMPLETED',
      downloadable: true,
      upstream_invoice_id: `inv_demo_${createdForSync.invoice.id}`,
    })
    expect(api.downloadInvoice(createdForSync.invoice.id, false, 'pdf').data.toString('utf8')).toContain('%PDF-1.4')

    expect(() =>
      api.handle('POST', `/api/v1/admin/payment/invoices/${createdForSync.invoice.id}/cancel`, query(), {
        reason: '已完成不可取消',
      })
    ).toThrow(/cannot be cancelled/i)
    expect((api.handle('GET', '/api/v1/payment/orders/51005', query()) as PaymentOrder & { invoice?: { invoice_request_id: number } }).invoice?.invoice_request_id).toBe(createdForSync.invoice.id)

    // 5. invoice_clear_api_key clears configured status
    const clearedSettings = api.handle('PUT', '/api/v1/admin/settings', query(), {
      invoice_clear_api_key: true,
    }) as { invoice_api_key_configured: boolean }
    expect(clearedSettings.invoice_api_key_configured).toBe(false)
    expect(api.handle('GET', '/api/v1/admin/settings', query())).toMatchObject({
      invoice_api_key_configured: false,
    })
    expect(api.handle('GET', '/api/v1/admin/payment/invoices/upstream/status', query())).toMatchObject({
      configured: false,
      connected: false,
    })
  })

  it('enriches /redeem/history with invoice eligibility, supports ?type=, enforces subsite/disabled gate, and invoices redeem_code_ids end-to-end', () => {
    const api = createMockApi(date)

    // 1. Non-paginated & paginated /redeem/history parity + ?type= filter
    const allLegacy = api.handle('GET', '/api/v1/redeem/history', query()) as Array<{
      id: number
      type: string
      value: number
      invoice_eligible?: boolean
      invoice_amount_cny?: number | null
      invoice?: unknown
    }>
    const adminCredit = allLegacy.find(i => i.id === 9106)!
    const positiveBalance = allLegacy.find(i => i.id === 9105)!
    const legacyPayShadow = allLegacy.find(i => i.id === 9108)!
    const legacyCryptoShadow = allLegacy.find(i => i.id === 9109)!
    const paymentShadow = allLegacy.find(i => i.id === 9104)!
    const subscriptionRow = allLegacy.find(i => i.id === 9103)!
    const concurrencyRow = allLegacy.find(i => i.id === 9107)!
    const negativeAdj = allLegacy.find(i => i.id === 9101)!

    expect(adminCredit).toMatchObject({ type: 'admin_balance', value: 60 })
    expect(adminCredit.invoice_eligible).toBeUndefined()
    expect(adminCredit.invoice_amount_cny).toBeUndefined()
    expect(positiveBalance).toMatchObject({ type: 'balance', value: 40, invoice_eligible: true, invoice_amount_cny: 40 })
    expect(legacyPayShadow.invoice_eligible).toBeUndefined()
    expect(legacyPayShadow.invoice_amount_cny).toBeUndefined()
    expect(legacyCryptoShadow.invoice_eligible).toBeUndefined()
    expect(legacyCryptoShadow.invoice_amount_cny).toBeUndefined()
    expect(paymentShadow.invoice_eligible).toBeUndefined()
    expect(subscriptionRow.invoice_eligible).toBeUndefined()
    expect(concurrencyRow.invoice_eligible).toBeUndefined()
    expect(negativeAdj.invoice_eligible).toBeUndefined()

    const filteredBalance = api.handle('GET', '/api/v1/redeem/history', query('type=balance&page=1&page_size=10')) as PaginatedResponse<{ id: number; type: string; invoice_eligible?: boolean }>
    expect(filteredBalance.items.every(i => i.type === 'balance')).toBe(true)
    expect(filteredBalance.items.map(i => i.id)).toEqual([9105, 9108, 9109, 9102])
    expect(filteredBalance.items.filter(i => i.invoice_eligible === true).map(i => i.id)).toEqual([9105, 9102])

    expect(() => api.handle('GET', '/api/v1/redeem/history', query('type=invalid_unknown_type'))).toThrow(
      expect.objectContaining({ status: 400 }),
    )

    // 2. Reject ineligible redeem types (including positive admin_balance), legacy PAY-/crypto- shadow codes & negative adjustments on preview/submit
    expect(() => api.handle('POST', '/api/v1/payment/invoices/preview', query(), {
      redeem_code_ids: [9106], category: 'normal', seller: 'default', tax_rate: 'EXEMPT',
    })).toThrow(expect.objectContaining({ reason: 'REDEEM_TYPE_UNSUPPORTED' }))
    expect(() => api.handle('POST', '/api/v1/payment/invoices', query(), {
      redeem_code_ids: [9106],
      buyer_name: '测试拦截管理员加款',
      category: 'normal',
      seller: 'default',
      tax_rate: 'EXEMPT',
      item_name: '技术服务费',
    })).toThrow(expect.objectContaining({ reason: 'REDEEM_TYPE_UNSUPPORTED' }))
    expect(() => api.handle('POST', '/api/v1/payment/invoices/preview', query(), {
      redeem_code_ids: [9104], category: 'normal', seller: 'default', tax_rate: 'EXEMPT',
    })).toThrow(expect.objectContaining({ reason: 'REDEEM_TYPE_UNSUPPORTED' }))
    expect(() => api.handle('POST', '/api/v1/payment/invoices/preview', query(), {
      redeem_code_ids: [9108], category: 'normal', seller: 'default', tax_rate: 'EXEMPT',
    })).toThrow(expect.objectContaining({ reason: 'REDEEM_TYPE_UNSUPPORTED' }))
    expect(() => api.handle('POST', '/api/v1/payment/invoices/preview', query(), {
      redeem_code_ids: [9109], category: 'normal', seller: 'default', tax_rate: 'EXEMPT',
    })).toThrow(expect.objectContaining({ reason: 'REDEEM_TYPE_UNSUPPORTED' }))
    expect(() => api.handle('POST', '/api/v1/payment/invoices', query(), {
      redeem_code_ids: [9108],
      buyer_name: '测试拦截历史影子',
      category: 'normal',
      seller: 'default',
      tax_rate: 'EXEMPT',
      item_name: '技术服务费',
    })).toThrow(expect.objectContaining({ reason: 'REDEEM_TYPE_UNSUPPORTED' }))
    expect(() => api.handle('POST', '/api/v1/payment/invoices/preview', query(), {
      redeem_code_ids: [9103], category: 'normal', seller: 'default', tax_rate: 'EXEMPT',
    })).toThrow(expect.objectContaining({ reason: 'REDEEM_TYPE_UNSUPPORTED' }))
    expect(() => api.handle('POST', '/api/v1/payment/invoices/preview', query(), {
      redeem_code_ids: [9107], category: 'normal', seller: 'default', tax_rate: 'EXEMPT',
    })).toThrow(expect.objectContaining({ reason: 'REDEEM_TYPE_UNSUPPORTED' }))
    expect(() => api.handle('POST', '/api/v1/payment/invoices/preview', query(), {
      redeem_code_ids: [9101], category: 'normal', seller: 'default', tax_rate: 'EXEMPT',
    })).toThrow(expect.objectContaining({ reason: 'REDEEM_TYPE_UNSUPPORTED' }))

    // 3. Pure redeem_code_ids preview + mixed order + redeem_code_ids submit -> reject -> release
    const pureRedeemPreview = api.handle('POST', '/api/v1/payment/invoices/preview', query(), {
      payment_order_ids: [],
      redeem_code_ids: [9105],
      category: 'normal',
      seller: 'default',
      tax_rate: 'EXEMPT',
    }) as { order_count: number; invoice_amount_cny: number; user_fee_rate: number; fee_amount_cny: number; fee_balance_amount: number }
    expect(pureRedeemPreview).toMatchObject({
      order_count: 1,
      invoice_amount_cny: 40,
      user_fee_rate: 4,
      fee_amount_cny: 1.6,
      fee_balance_amount: 1.6,
    })

    const initialBalance = api.user.balance
    const mixedCreated = api.handle('POST', '/api/v1/payment/invoices', query(), {
      payment_order_ids: [51005],
      redeem_code_ids: [9105, 9102],
      buyer_name: '混合开票示例有限公司',
      category: 'normal',
      seller: 'default',
      tax_rate: 'EXEMPT',
      item_name: '技术服务费',
    }) as {
      invoice: {
        id: number
        order_count: number
        invoice_amount_cny: number
        orders?: Array<{ payment_order_id: number }>
        redeem_items?: Array<{ redeem_code_id: number; redeem_type: string; item_pay_amount_cny: number }>
      }
    }
    expect(mixedCreated.invoice.order_count).toBe(3)
    expect(mixedCreated.invoice.invoice_amount_cny).toBeCloseTo(165.6, 2)
    expect(mixedCreated.invoice.orders?.map(o => o.payment_order_id)).toEqual([51005])
    expect(mixedCreated.invoice.redeem_items?.map(r => r.redeem_code_id)).toEqual([9105, 9102])

    const afterSubmitHistory = api.handle('GET', '/api/v1/redeem/history', query('type=balance')) as Array<{ id: number; invoice_eligible?: boolean; invoice?: { invoice_request_id: number } }>
    const locked9105 = afterSubmitHistory.find(i => i.id === 9105)!
    expect(locked9105.invoice_eligible).toBe(false)
    expect(locked9105.invoice?.invoice_request_id).toBe(mixedCreated.invoice.id)

    // Reject releases both orders and redeem items and refunds fee
    api.handle('POST', `/api/v1/admin/payment/invoices/${mixedCreated.invoice.id}/reject`, query(), { reason: '测试退回释放兑换记录' })
    expect(api.user.balance).toBeCloseTo(initialBalance, 4)
    const afterRejectHistory = api.handle('GET', '/api/v1/redeem/history', query('type=balance')) as Array<{ id: number; invoice_eligible?: boolean; invoice?: unknown }>
    expect(afterRejectHistory.find(i => i.id === 9105)).toMatchObject({ invoice_eligible: true })
    expect(afterRejectHistory.find(i => i.id === 9105)?.invoice).toBeUndefined()

    // 4. Override rate precedence (invoice_cny_to_balance_rate = 2 => $40 = ¥20.00)
    api.handle('PUT', '/api/v1/admin/settings', query(), { invoice_cny_to_balance_rate: 2 })
    const overrideHistory = api.handle('GET', '/api/v1/redeem/history', query('type=balance')) as Array<{ id: number; invoice_amount_cny?: number }>
    expect(overrideHistory.find(i => i.id === 9105)?.invoice_amount_cny).toBe(20)
    api.handle('PUT', '/api/v1/admin/settings', query(), { invoice_cny_to_balance_rate: 0 })

    // 5. Disabled invoice gate & subsite user gate omit all invoice metadata from /redeem/history
    api.handle('PUT', '/api/v1/admin/settings', query(), { invoice_enabled: false })
    const disabledHistory = api.handle('GET', '/api/v1/redeem/history', query()) as Array<Record<string, unknown>>
    expect(disabledHistory.every(i => !('invoice_eligible' in i) && !('invoice_amount_cny' in i) && !('invoice' in i))).toBe(true)
    api.handle('PUT', '/api/v1/admin/settings', query(), { invoice_enabled: true })

    api.user.subsite_id = 101
    const subsiteHistory = api.handle('GET', '/api/v1/redeem/history', query()) as Array<Record<string, unknown>>
    expect(subsiteHistory.every(i => !('invoice_eligible' in i) && !('invoice_amount_cny' in i) && !('invoice' in i))).toBe(true)
    expect(() => api.handle('POST', '/api/v1/payment/invoices/preview', query(), {
      redeem_code_ids: [9105], category: 'normal', seller: 'default', tax_rate: 'EXEMPT',
    })).toThrow(expect.objectContaining({ reason: 'INVOICE_DISABLED' }))

    // 6. Admin invoice list supports source=main|subsite and search by subsite name/domain
    const subsiteAdminList = api.handle('GET', '/api/v1/admin/payment/invoices', query('source=subsite')) as PaginatedResponse<{ id: number; subsite_id?: number; subsite_name?: string; subsite_domain?: string }>
    expect(subsiteAdminList.items.length).toBeGreaterThan(0)
    expect(subsiteAdminList.items.every(i => Number(i.subsite_id || 0) > 0)).toBe(true)

    const mainAdminList = api.handle('GET', '/api/v1/admin/payment/invoices', query('source=main')) as PaginatedResponse<{ id: number; subsite_id?: number }>
    expect(mainAdminList.items.length).toBeGreaterThan(0)
    expect(mainAdminList.items.every(i => !i.subsite_id)).toBe(true)
  })

  it('supports bare ID and #ID search with exact-ID-first ordering across admin users, usage search-users, and accounts', () => {
    const api = createMockApi(date)
    const allUsers = api.handle('GET', '/api/v1/admin/users', query('page=1&page_size=50')) as PaginatedResponse<{ id: number; email: string }>
    expect(allUsers.items.length).toBeGreaterThan(1)
    const targetUser = allUsers.items[allUsers.items.length - 1]

    for (const search of [String(targetUser.id), `#${targetUser.id}`, `  #${targetUser.id}  `]) {
      const usersPage = api.handle('GET', '/api/v1/admin/users', query(`search=${encodeURIComponent(search)}&sort_by=email&sort_order=asc`)) as PaginatedResponse<{ id: number }>
      expect(usersPage.items.length).toBeGreaterThan(0)
      expect(usersPage.items[0].id).toBe(targetUser.id)

      const autocomplete = api.handle('GET', '/api/v1/admin/usage/search-users', query(`q=${encodeURIComponent(search)}`)) as Array<{ id: number }>
      expect(autocomplete.length).toBeGreaterThan(0)
      expect(autocomplete[0].id).toBe(targetUser.id)
    }

    const allAccounts = api.handle('GET', '/api/v1/admin/accounts', query('page=1&page_size=50')) as PaginatedResponse<{ id: number; name: string }>
    expect(allAccounts.items.length).toBeGreaterThan(1)
    const targetAccount = allAccounts.items[allAccounts.items.length - 1]

    for (const search of [String(targetAccount.id), `#${targetAccount.id}`]) {
      const accountsPage = api.handle('GET', '/api/v1/admin/accounts', query(`search=${encodeURIComponent(search)}&sort_by=name&sort_order=asc`)) as PaginatedResponse<{ id: number }>
      expect(accountsPage.items.length).toBeGreaterThan(0)
      expect(accountsPage.items[0].id).toBe(targetAccount.id)
    }

    const byUrl = api.handle('GET', '/api/v1/admin/accounts', query('search=UPSTREAM.EXAMPLE.COM&page_size=50')) as PaginatedResponse<{ id: number; type: string }>
    expect(byUrl.items.length).toBeGreaterThan(0)
    expect(byUrl.items.length).toBeLessThan(allAccounts.items.length)
    expect(byUrl.items.every(item => item.type === 'apikey')).toBe(true)

    const noUrlMatch = api.handle('GET', '/api/v1/admin/accounts', query('search=nonexistent-relay.invalid')) as PaginatedResponse<{ id: number }>
    expect(noUrlMatch.items).toHaveLength(0)

    const upstreamHosts = api.handle('GET', '/api/v1/admin/accounts/upstream-hosts', query()) as {
      items: Array<{ key: string; host: string; is_default: boolean; account_count: number }>
      total: number
    }
    expect(upstreamHosts.total).toBe(allAccounts.total)
    expect(upstreamHosts.items.length).toBeGreaterThan(0)
    const customUpstream = upstreamHosts.items.find(item => !item.is_default)
    expect(customUpstream).toBeTruthy()
    const filteredByHost = api.handle(
      'GET',
      '/api/v1/admin/accounts',
      query(`upstream_host=${encodeURIComponent(customUpstream!.key)}&page_size=50`)
    ) as PaginatedResponse<{ id: number }>
    expect(filteredByHost.total).toBe(customUpstream!.account_count)
    // Listing upstream hosts ignores upstream_host so admins can switch directly between upstreams.
    const hostsWhileFiltered = api.handle(
      'GET',
      '/api/v1/admin/accounts/upstream-hosts',
      query(`upstream_host=${encodeURIComponent(customUpstream!.key)}`)
    ) as { items: Array<{ key: string }>; total: number }
    expect(hostsWhileFiltered.items.length).toBe(upstreamHosts.items.length)
  })

  it('serves zero-output profile, enriched diagnostic, ops correlation filters, and zero-output settings updates', () => {
    const api = createMockApi(date)

    const profile = api.handle('GET', '/api/v1/admin/accounts/920001/zero-output-profile', query('hours=24')) as {
      account_id: number
      effective_policy: string
      vendor_fingerprint: string
      buckets: Array<{ progress: string; sample_upstream_request_ids: string[] }>
      recommendation: string
    }
    expect(profile.account_id).toBe(920001)
    expect(profile.effective_policy).toBe('bill_after_accepted')
    expect(profile.buckets.length).toBeGreaterThanOrEqual(2)
    expect(profile.buckets[0].sample_upstream_request_ids[0]).toContain('demo-upstream-')

    const diag = api.handle('GET', '/api/v1/admin/usage/950002/zero-output-diagnostic', query()) as {
      found: boolean
      diagnostic: {
        upstream_progress: string
        waive_reason: string
        pre_waive_cost: number
        raw_usage_json: Record<string, unknown>
      }
    }
    expect(diag.found).toBe(true)
    expect(diag.diagnostic.upstream_progress).toBe('none')
    expect(diag.diagnostic.waive_reason).toBe('client_cancel_before_accepted')
    expect(diag.diagnostic.pre_waive_cost).toBeGreaterThan(0)
    expect(diag.diagnostic.raw_usage_json).toBeTruthy()

    const filteredOps = api.handle('GET', '/api/v1/admin/ops/errors', query('client_request_id=cli_20261204_session_8801_alpha')) as PaginatedResponse<{
      id: number
      duration_ms?: number | null
      provider_error_code?: string | null
    }>
    expect(filteredOps.items).toHaveLength(1)
    expect(filteredOps.items[0]).toMatchObject({
      id: 8801,
      duration_ms: 1840,
      provider_error_code: 'overloaded_error',
    })

    const updated = api.handle('PUT', '/api/v1/admin/settings', query(), {
      zero_output_client_cancel_default_policy: 'waive_always',
      zero_output_cancel_guard_enabled: false,
      zero_output_cancel_guard_hourly_threshold: 150,
      zero_output_cancel_guard_ratio_threshold: 0.75,
    }) as Record<string, unknown>
    expect(updated).toMatchObject({
      zero_output_client_cancel_default_policy: 'waive_always',
      zero_output_cancel_guard_enabled: false,
      zero_output_cancel_guard_hourly_threshold: 150,
      zero_output_cancel_guard_ratio_threshold: 0.75,
    })
  })

  it('supports self-service crypto deposit tx verification and syncs history and balance', () => {
    const api = createMockApi(date)
    const beforeBalance = (api.handle('GET', '/api/v1/auth/me', query()) as { balance: number }).balance
    const validHash = '0x' + 'a9'.repeat(32)

    expect(() => api.handle('POST', '/api/v1/crypto/deposits/verify-tx', query(), { chain: 'bsc', tx_hash: 'bad-hash' }))
      .toThrow(expect.objectContaining({ status: 400 }))
    expect(() => api.handle('POST', '/api/v1/crypto/deposits/verify-tx', query(), { chain: 'solana', tx_hash: validHash }))
      .toThrow(expect.objectContaining({ status: 400 }))

    expect(api.handle('POST', '/api/v1/crypto/deposits/verify-tx', query(), { chain: 'bsc', tx_hash: '0x' + 'ab'.repeat(30) + '0000' }))
      .toMatchObject({ status: 'not_found_yet', chain: 'bsc' })
    expect(api.handle('POST', '/api/v1/crypto/deposits/verify-tx', query(), { chain: 'bsc', tx_hash: '0x' + 'ab'.repeat(30) + '1111' }))
      .toMatchObject({ status: 'below_min', chain: 'bsc', reason: 'below_min' })
    expect(api.handle('POST', '/api/v1/crypto/deposits/verify-tx', query(), { chain: 'bsc', tx_hash: '0x' + 'ab'.repeat(30) + '2222' }))
      .toMatchObject({ status: 'pending', chain: 'bsc', confirmations: 1, required_confirmations: 3 })
    // Plasma shares the same 2222 fixture but advertises 5 confirmations in the preview config.
    expect(api.handle('POST', '/api/v1/crypto/deposits/verify-tx', query(), { chain: 'plasma', tx_hash: '0x' + 'ab'.repeat(30) + '2222' }))
      .toMatchObject({ status: 'pending', chain: 'plasma', confirmations: 1, required_confirmations: 5 })

    const provisional = api.handle('POST', '/api/v1/crypto/deposits/verify-tx', query(), { chain: 'bsc', tx_hash: validHash }) as {
      status: string
      credited: number
      provisional: boolean
    }
    expect(provisional).toMatchObject({ status: 'provisional', provisional: true })
    expect(provisional.credited).toBeGreaterThan(0)

    const afterBalance = (api.handle('GET', '/api/v1/auth/me', query()) as { balance: number }).balance
    expect(afterBalance).toBeCloseTo(beforeBalance + provisional.credited, 3)

    const history = (api.handle('GET', '/api/v1/crypto/deposit-history', query()) as { data: Array<{ tx_hash: string; status: string }> }).data
    expect(history[0]).toMatchObject({ tx_hash: validHash, status: 'provisional' })

    const duplicate = api.handle('POST', '/api/v1/crypto/deposits/verify-tx', query(), { chain: 'bsc', tx_hash: validHash })
    expect(duplicate).toMatchObject({ status: 'already_credited', tx_hash: validHash })

    // Seeded history entries are also deduplicated (no duplicate credit on already-seeded hashes).
    const seededCreditedHash = '0x' + 'c3'.repeat(32)
    expect(api.handle('POST', '/api/v1/crypto/deposits/verify-tx', query(), { chain: 'ethereum', tx_hash: seededCreditedHash }))
      .toMatchObject({ status: 'already_credited', chain: 'ethereum', tx_hash: seededCreditedHash, credited: 670 })
    const seededPendingHash = '0x' + 'b2'.repeat(32)
    expect(api.handle('POST', '/api/v1/crypto/deposits/verify-tx', query(), { chain: 'bsc', tx_hash: seededPendingHash }))
      .toMatchObject({ status: 'pending', chain: 'bsc', tx_hash: seededPendingHash, confirmations: 1, required_confirmations: 3 })
    expect((api.handle('GET', '/api/v1/auth/me', query()) as { balance: number }).balance).toBeCloseTo(afterBalance, 3)

    // Solana Base58 self-service verification preserves exact case and rejects EVM 0x hashes.
    const solanaSig = '4ySo1anaMockSigAbCdEfGhJkMnPqRsTuVwXyZ123456789aBcDeFgHjKmNpQrStUvWxYz23456789AbCdEfGhJK'
    expect(() => api.handle('POST', '/api/v1/crypto/deposits/verify-tx', query(), { chain: 'bsc', tx_hash: solanaSig }))
      .toThrow(expect.objectContaining({ status: 400 }))
    const solanaCredited = api.handle('POST', '/api/v1/crypto/deposits/verify-tx', query(), { chain: 'solana', tx_hash: `  ${solanaSig}  ` }) as {
      status: string
      chain: string
      tx_hash: string
      credited: number
    }
    expect(solanaCredited).toMatchObject({ status: 'credited', chain: 'solana', tx_hash: solanaSig })
    expect(solanaCredited.tx_hash).not.toBe(solanaSig.toLowerCase())
    expect(api.handle('POST', '/api/v1/crypto/deposits/verify-tx', query(), { chain: 'solana', tx_hash: solanaSig }))
      .toMatchObject({ status: 'already_credited', chain: 'solana', tx_hash: solanaSig })
  })

  it('supports affiliate payout/withdrawals, unified admin withdrawals, ledger source_type filter, and affiliate withdrawal settings', () => {
    const api = createMockApi(date)

    // 1. Settings & public reflection
    expect(api.handle('GET', '/api/v1/settings/public', query())).toMatchObject({
      affiliate_withdrawal_enabled: true,
    })
    expect(api.handle('GET', '/api/v1/admin/settings', query())).toMatchObject({
      affiliate_withdrawal_enabled: true,
      affiliate_min_withdrawal_amount: 10,
    })
    expect(api.handle('PUT', '/api/v1/admin/settings', query(), {
      affiliate_withdrawal_enabled: false,
      affiliate_min_withdrawal_amount: 25,
    })).toMatchObject({
      affiliate_withdrawal_enabled: false,
      affiliate_min_withdrawal_amount: 25,
    })
    expect(api.handle('GET', '/api/v1/user/aff', query())).toMatchObject({
      withdrawal_enabled: false,
      min_withdrawal_amount: 25,
    })
    expect(() =>
      api.handle('POST', '/api/v1/user/aff/withdrawals', query(), {
        amount: 10,
        payout_method: 'usdt',
        email_code: '123456',
      }),
    ).toThrow(expect.objectContaining({ status: 403, reason: 'AFFILIATE_WITHDRAWAL_DISABLED' }))

    // Re-enable via unified withdrawals config endpoint
    expect(api.handle('PUT', '/api/v1/admin/withdrawals/config', query(), {
      affiliate_withdrawal_enabled: true,
      affiliate_min_withdrawal_amount: 10,
    })).toMatchObject({
      affiliate_withdrawal_enabled: true,
      affiliate_min_withdrawal_amount: 10,
    })

    // 2. Affiliate payout account & non-2FA email code withdrawal flow
    const account = api.handle('GET', '/api/v1/user/aff/payout-account', query()) as {
      usdt_configured: boolean
      usdt_version: string
      verification: { email_available: boolean; totp_enabled: boolean }
    }
    expect(account.usdt_configured).toBe(true)
    expect(account.verification.email_available).toBe(true)
    expect(api.handle('POST', '/api/v1/user/aff/payout-account/send-verify-code', query(), {
      purpose: 'payout_withdraw',
    })).toMatchObject({ cooldown_seconds: 60 })

    // Missing email code rejected
    expect(() =>
      api.handle('POST', '/api/v1/user/aff/withdrawals', query(), {
        amount: 10,
        payout_method: 'usdt',
        expected_payout_version: account.usdt_version,
      }),
    ).toThrow(expect.objectContaining({ status: 400, reason: 'PAYOUT_VERIFICATION_REQUIRED' }))

    const createdRes = api.handle('POST', '/api/v1/user/aff/withdrawals', query(), {
      amount: 10,
      payout_method: 'usdt',
      expected_payout_version: account.usdt_version,
      email_code: '654321',
      owner_note: '测试邀请返利提现',
      idempotency_key: 'aff-idem-001',
    }) as { withdrawal: { id: number; status: string; request_no: string }; wallet: { available_commission: number } }
    expect(createdRes.withdrawal.status).toBe('pending')
    expect(createdRes.withdrawal.request_no).toMatch(/^AW/)
    expect(createdRes.wallet.available_commission).toBeCloseTo(8.64, 2)

    // Cancel refunds back to affiliate quota
    const cancelled = api.handle(
      'POST',
      `/api/v1/user/aff/withdrawals/${createdRes.withdrawal.id}/cancel`,
      query(),
      {},
    ) as { withdrawal: { status: string }; wallet: { available_commission: number } }
    expect(cancelled.withdrawal.status).toBe('cancelled')
    expect(cancelled.wallet.available_commission).toBeCloseTo(18.64, 2)

    // 3. Unified admin withdrawals mixed source filtering & debt block
    const allAdmin = api.handle('GET', '/api/v1/admin/withdrawals', query()) as {
      items: Array<{ id: number; source_type: string }>
      summary: { subsite_pending_count: number; affiliate_pending_count: number }
    }
    expect(allAdmin.items.some(i => i.source_type === 'subsite')).toBe(true)
    expect(allAdmin.items.some(i => i.source_type === 'affiliate')).toBe(true)
    expect(allAdmin.summary.subsite_pending_count).toBeGreaterThanOrEqual(2)
    expect(allAdmin.summary.affiliate_pending_count).toBeGreaterThanOrEqual(2)

    const affOnly = api.handle('GET', '/api/v1/admin/withdrawals', query('source_type=affiliate')) as {
      items: Array<{ id: number; source_type: string }>
    }
    expect(affOnly.items.length).toBeGreaterThan(0)
    expect(affOnly.items.every(i => i.source_type === 'affiliate')).toBe(true)

    // Live debt blocks approval on 7202
    expect(() => api.handle('POST', '/api/v1/admin/withdrawals/7202/approve', query(), {})).toThrow(
      expect.objectContaining({ status: 409, reason: 'WITHDRAWAL_DEBT_EXISTS' }),
    )
    // Approve -> mark-paid on 7201
    expect(api.handle('POST', '/api/v1/admin/withdrawals/7201/approve', query(), { admin_note: '核对无误' }))
      .toMatchObject({ id: 7201, status: 'approved' })
    expect(api.handle('POST', '/api/v1/admin/withdrawals/7201/mark-paid', query(), { payout_reference: 'tx-aff-7201' }))
      .toMatchObject({ id: 7201, status: 'paid', payout_reference: 'tx-aff-7201' })

    // 4. Ledger source_type filtering on both subsite-admin and super-admin ledger routes
    for (const src of ['main_site_invite_rebate', 'affiliate_wallet_merge', 'affiliate_rebate_reversal']) {
      const subRes = api.handle('GET', '/api/v1/subsite-admin/commission-ledger', query(`source_type=${src}`)) as {
        items: Array<{ source_type: string }>
        total: number
      }
      expect(subRes.total).toBe(1)
      expect(subRes.items[0].source_type).toBe(src)

      const admRes = api.handle('GET', '/api/v1/admin/subsites/ledger', query(`source_type=${src}`)) as {
        items: Array<{ source_type: string }>
        total: number
      }
      expect(admRes.total).toBe(1)
      expect(admRes.items[0].source_type).toBe(src)
    }
  })

  it('expands user error retry attempts sharing request_id and serves ?attempt= details', () => {
    const api = createMockApi(date)
    const list = api.handle('GET', '/api/v1/usage/errors', query()) as {
      items: Array<{
        id: number
        row_key: string
        request_id: string
        status_code: number
        attempt_index?: number
        attempt_total?: number
      }>
      total: number
    }
    const retryRows = list.items.filter(item => item.id === 9001)
    expect(retryRows).toHaveLength(2)
    expect(retryRows[0].request_id).toBe(retryRows[1].request_id)
    expect(retryRows[0].row_key).toBe('9001:2')
    expect(retryRows[0].status_code).toBe(400)
    expect(retryRows[1].row_key).toBe('9001:1')
    expect(retryRows[1].status_code).toBe(429)

    const d1 = api.handle('GET', '/api/v1/usage/errors/9001', query('attempt=1')) as {
      status_code: number
      attempt_index: number
      error_body: string
    }
    expect(d1.status_code).toBe(429)
    expect(d1.attempt_index).toBe(1)
    expect(d1.error_body).toContain('rate limit')

    const d2 = api.handle('GET', '/api/v1/usage/errors/9001', query('attempt=2')) as {
      status_code: number
      attempt_index: number
      error_body: string
    }
    expect(d2.status_code).toBe(400)
    expect(d2.attempt_index).toBe(2)
    expect(d2.error_body).toContain('invalid request')

    expect(() => api.handle('GET', '/api/v1/usage/errors/9001', query('attempt=101'))).toThrow(
      expect.objectContaining({ status: 404 }),
    )
    expect(() => api.handle('GET', '/api/v1/usage/errors/9001', query('attempt=999'))).toThrow(
      expect.objectContaining({ status: 404 }),
    )
    expect(() => api.handle('GET', '/api/v1/usage/errors/9001', query('attempt=0'))).toThrow(
      expect.objectContaining({ status: 400 }),
    )
  })

  it('supports subsite 7-feature upgrades in local preview (profit trend, key restore, display prefs, channel order, last_login_at & zombie soft-delete)', () => {
    const api = createMockApi(date)

    // Item 1: Overview includes estimated net profit & self-op upstream cost
    const overview = api.handle('GET', '/api/v1/subsite-admin/overview', query()) as {
      stats: { d7_self_operated_upstream_cost: number; d7_estimated_net_profit: number }
      daily_trend: Array<{ self_operated_upstream_cost: number; estimated_net_profit: number }>
    }
    expect(overview.stats.d7_self_operated_upstream_cost).toBeGreaterThan(0)
    expect(overview.daily_trend.some((p) => p.estimated_net_profit < 0)).toBe(true)

    // Item 2: Restore subsite-disabled key succeeds; platform-locked key rejects 403
    expect(api.handle('POST', '/api/v1/subsite-admin/users/910001/api-keys/411/restore', query(), {})).toEqual({
      id: 411,
      status: 'active',
    })
    expect(() =>
      api.handle('POST', '/api/v1/subsite-admin/users/910001/api-keys/412/restore', query(), {}),
    ).toThrow(expect.objectContaining({ status: 403, reason: 'API_KEY_RESTORE_FORBIDDEN' }))

    // Items 3, 4, 5: Display preferences persist and project into /settings/public & /channel-monitor-v2/matrix
    const updatedPrefs = api.handle('PUT', '/api/v1/subsite-admin/display-preferences', query(), {
      api_key_platform_order: ['cn', 'openai'],
      channel_status_group_order: [2, 1],
      default_smart_routing_enabled: true,
    })
    expect(updatedPrefs).toEqual({
      api_key_platform_order: ['cn', 'openai'],
      channel_status_group_order: [2, 1],
      default_smart_routing_enabled: true,
    })
    expect(api.handle('GET', '/api/v1/settings/public', query())).toMatchObject({
      api_key_platform_order: ['cn', 'openai'],
      default_smart_routing_enabled: true,
    })
    const matrix = api.handle('GET', '/api/v1/channel-monitor-v2/matrix', query('group_by=platform_group')) as MonitorMatrixResponse
    expect(matrix.items[0].group_id).toBe(2)
    expect(matrix.items[0].display_order).toBe(0)
    expect(matrix.items[1].group_id).toBe(1)
    expect(matrix.items[1].display_order).toBe(1)

    // Items 6 & 7: last_login_at sorting and safe soft-delete of 0-balance/0-usage zombie user
    expect(() => api.handle('DELETE', '/api/v1/subsite-admin/users/910001', query())).toThrow(
      expect.objectContaining({ status: 409, reason: 'SUBSITE_USER_NOT_DELETABLE' }),
    )
    expect(api.handle('DELETE', '/api/v1/subsite-admin/users/910004', query())).toEqual({
      id: 910004,
      deleted: true,
    })
  })
})
