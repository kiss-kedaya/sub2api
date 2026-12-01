import type { Group, PaginatedResponse, User } from '../src/types'
import type {
  SubsiteAffiliateConfig,
  SubsiteAffiliateUserRate,
  SubsiteAnnouncement,
  SubsiteAuditLogItem,
  SubsiteBonusRedeemCode,
  SubsiteCommissionLedgerItem,
  SubsiteDomain,
  SubsiteDownstreamUser,
  SubsiteDownstreamUserApiKey,
  SubsiteGroupConfig,
  SubsiteOrderItem,
  SubsiteOverview,
  SubsiteRedeemCode,
  SubsiteSecurityConfigDTO,
  SubsiteSelfOperatedAccount,
  SubsiteSelfOperatedFundingMode,
  SubsiteSelfOperatedGroup,
  SubsiteTicketDetail,
} from '../src/api/subsiteAdmin'
import type {
  AdminDistributableGroup,
  AdminSelfOperatedAccount,
  AdminSelfOperatedGroup,
  AdminSubsiteConfig,
  AdminSubsiteItem,
} from '../src/api/admin/subsites'
import type { SubsiteBonusLedgerItem, SubsiteBonusWalletSummary } from '../src/api/user'
import type { SubsiteApplication, SubsiteApplicationStatusView } from '../src/api/subsiteApplication'
import { normalizeAndValidateSubsiteDomain } from '../src/utils/subsiteFormat'
import { PreviewError } from './mock-api'

const DAY = 86_400_000

function paginate<T>(items: T[], query: URLSearchParams): PaginatedResponse<T> {
  const page = Math.max(1, Number(query.get('page') || 1) || 1)
  const pageSize = Math.min(100, Math.max(1, Number(query.get('page_size') || 20) || 20))
  return {
    items: items.slice((page - 1) * pageSize, page * pageSize),
    total: items.length,
    page,
    page_size: pageSize,
    pages: Math.max(1, Math.ceil(items.length / pageSize)),
  }
}

function clone<T>(value: T): T {
  return JSON.parse(JSON.stringify(value)) as T
}

export function createSubsiteMock(now: Date, ownerUser: User, groups: Group[]) {
  const at = (offsetMs: number) => new Date(now.getTime() + offsetMs).toISOString()
  let nextId = 5000

  let dbCnameTarget = 'cname.example.test'
  const envCnameTarget = ''
  let selfApplyEnabled = true
  let autoApprove = true
  let minTotalRecharged = 1000
  let balanceFee = 188
  const effectiveCnameTarget = () => dbCnameTarget || envCnameTarget
  const buildAdminConfig = (): AdminSubsiteConfig => ({
    cname_target: effectiveCnameTarget(),
    db_cname_target: dbCnameTarget,
    env_cname_target: envCnameTarget,
    edge_secret_configured: true,
    awaiting_domains_count: subsites.reduce(
      (sum, item) => sum + item.domains.filter((d) => d.status === 'dns_verified').length,
      0,
    ),
    self_apply_enabled: selfApplyEnabled,
    auto_approve: autoApprove,
    min_total_recharged: minTotalRecharged,
    balance_fee: balanceFee,
  })

  const subsites: AdminSubsiteItem[] = [
    {
      id: 101,
      owner_user_id: ownerUser.id,
      owner_email: ownerUser.email,
      owner_username: ownerUser.username,
      status: 'active',
      site_name: 'Partner Demo AI',
      site_subtitle: 'AI API 中转演示分站',
      logo_url: '',
      contact_url: 'https://support.example.test',
      footer_text: 'Powered by Partner Demo AI',
      model_plaza_description: '### 分站计费说明\n- **实时折算**：按官方目录价 × 本分站分组倍率扣费\n- **专属优惠**：查看分站公告获取最新活动与客服入口',
      rebate_mode: 'spread_only',
      max_markup_ratio: 3.0,
      commission_freeze_days: 7,
      auto_approve_domains: false,
      domains: [
        {
          id: 201,
          subsite_id: 101,
          domain: 'partner.example.test',
          verify_token: 'verify-demo-token-201',
          txt_record_host: '_kedaya-verify.partner.example.test',
          cname_target: effectiveCnameTarget(),
          dns_verified_at: at(-10 * DAY),
          cert_status: 'active',
          cert_checked_at: at(-3600_000),
          is_primary: true,
          status: 'active',
          created_at: at(-12 * DAY),
          updated_at: at(-3600_000),
        },
        {
          id: 202,
          subsite_id: 101,
          domain: 'staging.partner.example.test',
          verify_token: 'verify-demo-token-202',
          txt_record_host: '_kedaya-verify.staging.partner.example.test',
          cname_target: effectiveCnameTarget(),
          dns_verified_at: null,
          cert_status: 'pending_dns',
          cert_checked_at: null,
          is_primary: false,
          status: 'pending',
          created_at: at(-2 * DAY),
          updated_at: at(-2 * DAY),
        },
        {
          id: 204,
          subsite_id: 101,
          domain: 'api-eu.partner.example.test',
          verify_token: 'verify-demo-token-204',
          txt_record_host: '_kedaya-verify.api-eu.partner.example.test',
          cname_target: effectiveCnameTarget(),
          dns_verified_at: at(-7200_000),
          cert_status: 'pending_dns',
          cert_checked_at: null,
          is_primary: false,
          status: 'dns_verified',
          created_at: at(-3 * DAY),
          updated_at: at(-7200_000),
        },
        {
          id: 205,
          subsite_id: 101,
          domain: 'edge.partner.example.test',
          verify_token: 'verify-demo-token-205',
          txt_record_host: '_kedaya-verify.edge.partner.example.test',
          cname_target: effectiveCnameTarget(),
          dns_verified_at: at(-10800_000),
          cert_status: 'pending_cert',
          cert_checked_at: null,
          is_primary: false,
          status: 'active',
          created_at: at(-4 * DAY),
          updated_at: at(-3600_000),
        },
        {
          id: 206,
          subsite_id: 101,
          domain: 'demo-apex.example',
          verify_token: 'verify-demo-token-206',
          txt_record_host: '_kedaya-verify.demo-apex.example',
          cname_target: effectiveCnameTarget(),
          dns_verified_at: at(-5400_000),
          cert_status: 'error',
          cert_error_code: 'dns_not_resolved',
          cert_error: 'Domain DNS is not resolved yet; verify CNAME record propagation and retry',
          cert_checked_at: at(-1800_000),
          is_primary: false,
          status: 'active',
          created_at: at(-5 * DAY),
          updated_at: at(-1800_000),
        },
      ],
      downstream_users_count: 2,
      available_commission: 42.35,
      frozen_commission: 18.6,
      total_earned: 168.45,
      debt_balance: 0,
      created_at: at(-25 * DAY),
      updated_at: at(-1800_000),
    },
    {
      id: 102,
      owner_user_id: 900202,
      owner_email: 'pending-partner@example.test',
      owner_username: '待审分站长',
      status: 'pending',
      site_name: 'Beta Relay Demo',
      logo_url: '',
      contact_url: '',
      footer_text: '',
      rebate_mode: 'spread_only',
      max_markup_ratio: 2.5,
      commission_freeze_days: 7,
      auto_approve_domains: false,
      domains: [
        {
          id: 203,
          subsite_id: 102,
          domain: 'beta.example.test',
          verify_token: 'verify-demo-token-203',
          txt_record_host: '_kedaya-verify.beta.example.test',
          cname_target: effectiveCnameTarget(),
          dns_verified_at: at(-DAY),
          cert_status: 'pending_dns',
          cert_checked_at: null,
          is_primary: true,
          status: 'dns_verified',
          created_at: at(-3 * DAY),
          updated_at: at(-1800_000),
        },
      ],
      downstream_users_count: 0,
      available_commission: 0,
      frozen_commission: 0,
      total_earned: 0,
      debt_balance: 0,
      created_at: at(-3 * DAY),
      updated_at: at(-1800_000),
    },
  ]

  function serializeAdminSubsite(item: AdminSubsiteItem): AdminSubsiteItem {
    const target = effectiveCnameTarget()
    const domains = item.domains.map((dom) => ({
      ...clone(dom),
      cname_target: target,
    }))
    return {
      ...clone(item),
      domains,
      dns_verified_domains_count: domains.filter((d) => d.status === 'dns_verified').length,
    }
  }

  const distributableGroups: AdminDistributableGroup[] = groups.map((g, idx) => ({
    group_id: g.id,
    group_name: g.name,
    platform: g.platform,
    status: g.status,
    rate_multiplier: g.rate_multiplier,
    subsite_distributable: idx < 4,
    subsite_min_rate_multiplier: idx === 0 ? 1.1 : null,
    effective_floor_rate: idx === 0 ? 1.1 : g.rate_multiplier,
    active_subsites_count: idx < 4 ? 1 : 0,
  }))

  const subsiteGroups: SubsiteGroupConfig[] = distributableGroups
    .filter((g) => g.subsite_distributable)
    .map((g, idx) => {
      if (idx === 3) {
        // Newly opened platform distributable group: unconfigured and hidden by default.
        return {
          group_id: g.group_id,
          group_name: g.group_name,
          platform: g.platform,
          floor_rate_multiplier: g.effective_floor_rate,
          max_rate_multiplier: Number((g.effective_floor_rate * 3).toFixed(4)),
          rate_multiplier: g.effective_floor_rate,
          enabled: false,
          configured: false,
          display_name: g.group_name,
          description: '',
          sort_order: idx + 1,
        }
      }
      if (idx === 2) {
        // Configured earlier with markup, manually hidden by owner.
        return {
          group_id: g.group_id,
          group_name: g.group_name,
          platform: g.platform,
          floor_rate_multiplier: g.effective_floor_rate,
          max_rate_multiplier: Number((g.effective_floor_rate * 3).toFixed(4)),
          rate_multiplier: Number((g.effective_floor_rate * 1.2).toFixed(4)),
          enabled: false,
          configured: true,
          display_name: g.group_name.replace('演示', '分站通道'),
          description: '已配置加价并手动隐藏的演示分组',
          sort_order: idx + 1,
          updated_at: at(-2 * DAY),
        }
      }
      return {
        group_id: g.group_id,
        group_name: g.group_name,
        platform: g.platform,
        floor_rate_multiplier: g.effective_floor_rate,
        max_rate_multiplier: Number((g.effective_floor_rate * 3).toFixed(4)),
        rate_multiplier: Number((g.effective_floor_rate * 1.25).toFixed(4)),
        enabled: true,
        configured: true,
        display_name: g.group_name.replace('演示', '分站通道'),
        description: '本地演示分站分组定价',
        sort_order: idx + 1,
        updated_at: at(-DAY),
      }
    })

  const announcements: SubsiteAnnouncement[] = [
    {
      id: 301,
      subsite_id: 101,
      title: '欢迎使用演示分站服务',
      content: '所有分组均支持原生流式输出，如需协助请通过工单联系分站长。',
      status: 'active',
      notify_mode: 'silent',
      created_at: at(-5 * DAY),
      updated_at: at(-2 * DAY),
    },
  ]

  const downstreamUsers: SubsiteDownstreamUser[] = [
    {
      id: 910001,
      email: 'sub-user-1@example.test',
      username: '分站下级一',
      status: 'active',
      balance: 64.5,
      total_spent: 120.4,
      total_recharged: 185.0,
      total_requests: 842,
      allowed_groups: null,
      group_rates: { [subsiteGroups[0]?.group_id ?? 1]: 1.2 },
      api_keys_count: 1,
      last_active_at: at(-1800_000),
      created_at: at(-14 * DAY),
    },
    {
      id: 910002,
      email: 'sub-user-2@example.test',
      username: '分站下级二',
      status: 'active',
      balance: 18.2,
      total_spent: 45.8,
      total_recharged: 64.0,
      total_requests: 310,
      allowed_groups: [subsiteGroups[0]?.group_id ?? 1],
      group_rates: {},
      api_keys_count: 1,
      last_active_at: at(-7200_000),
      created_at: at(-6 * DAY),
    },
  ]

  const userApiKeys = new Map<number, SubsiteDownstreamUserApiKey[]>([
    [
      910001,
      [
        {
          id: 401,
          name: '生产应用密钥',
          key_prefix: 'demo-key-',
          key_masked: 'demo-key-****1001',
          status: 'active',
          group_id: subsiteGroups[0]?.group_id ?? 1,
          group_name: subsiteGroups[0]?.display_name ?? 'Claude',
          quota: 100,
          quota_used: 34.2,
          last_used_at: at(-900_000),
          created_at: at(-10 * DAY),
        },
      ],
    ],
    [
      910002,
      [
        {
          id: 402,
          name: '开发测试密钥',
          key_prefix: 'demo-key-',
          key_masked: 'demo-key-****2002',
          status: 'active',
          group_id: subsiteGroups[0]?.group_id ?? 1,
          group_name: subsiteGroups[0]?.display_name ?? 'Claude',
          quota: 50,
          quota_used: 12.6,
          last_used_at: at(-3600_000),
          created_at: at(-5 * DAY),
        },
      ],
    ],
  ])

  let affiliateEnabled = true
  let affiliateRatePercent: number | null = 5
  const affiliateBaselinePercent = 3
  const affiliateUserRateOverrides = new Map<number, { rate_percent: number; updated_at: string }>([
    [910001, { rate_percent: 8, updated_at: at(-2 * DAY) }],
  ])

  const selfOperatedGroups: SubsiteSelfOperatedGroup[] = [
    {
      id: 8101,
      name: '自营 Claude 赠金专线',
      description: '分站自营低延迟专线，仅扣减分站赠金余额',
      platform: 'anthropic',
      rate_multiplier: 1.0,
      is_exclusive: false,
      status: 'active',
      self_operated_funding_mode: 'bonus_only',
      account_count: 1,
      active_account_count: 1,
      subsite_id: 101,
      is_self_operated: true,
      created_at: at(-9 * DAY),
      updated_at: at(-2 * 3600_000),
    },
    {
      id: 8102,
      name: '自营 GPT 余额高速线',
      description: '分站自营 OpenAI 上游，扣减标准余额（4% 平台技术服务费）',
      platform: 'openai',
      rate_multiplier: 1.2,
      is_exclusive: true,
      status: 'active',
      self_operated_funding_mode: 'balance_only',
      account_count: 1,
      active_account_count: 1,
      subsite_id: 101,
      is_self_operated: true,
      created_at: at(-6 * DAY),
      updated_at: at(-3600_000),
    },
  ]

  const selfOperatedAccounts: SubsiteSelfOperatedAccount[] = [
    {
      id: 9101,
      name: 'Anthropic 自备直连密钥 #1',
      notes: '主力赠金通道使用',
      platform: 'anthropic',
      type: 'apikey',
      credentials: { base_url: 'https://api.anthropic.com' },
      credentials_status: { api_key: true },
      concurrency: 20,
      priority: 50,
      rate_multiplier: 1,
      status: 'active',
      schedulable: true,
      group_ids: [8101],
      created_at: at(-9 * DAY),
      updated_at: at(-2 * 3600_000),
    },
    {
      id: 9102,
      name: 'OpenAI 自营中转节点 #2',
      notes: '高并发平衡通道',
      platform: 'openai',
      type: 'upstream',
      credentials: { base_url: 'https://api.openai.com' },
      credentials_status: { api_key: true },
      concurrency: 40,
      priority: 60,
      rate_multiplier: 1,
      status: 'active',
      schedulable: true,
      group_ids: [8102],
      created_at: at(-6 * DAY),
      updated_at: at(-3600_000),
    },
  ]

  const syncSelfOperatedGroupCounts = () => {
    for (const grp of selfOperatedGroups) {
      const bound = selfOperatedAccounts.filter((acc) => Array.isArray(acc.group_ids) && acc.group_ids.includes(grp.id))
      grp.account_count = bound.length
      grp.active_account_count = bound.filter((acc) => acc.status === 'active' && acc.schedulable).length
    }
  }

  const bonusRedeemCodes: Array<SubsiteBonusRedeemCode & { full_code: string }> = [
    {
      id: 6201,
      code_prefix: 'BONUS-DEMO-15',
      full_code: 'DEMO-BONUS-15',
      code: 'DEMO-BONUS-15',
      value: 15,
      status: 'unused',
      notes: '新客体验赠金（零站长成本）',
      expires_at: at(30 * DAY),
      used_by: null,
      used_by_email: null,
      used_at: null,
      created_at: at(-3 * DAY),
    },
    {
      id: 6202,
      code_prefix: 'BONUS-8F1A',
      full_code: 'BONUS-8F1A-USED',
      code: 'BONUS-8F1A-USED',
      value: 20,
      status: 'used',
      notes: '社群活动发放',
      expires_at: at(15 * DAY),
      used_by: 910001,
      used_by_email: 'sub-user-1@example.test',
      used_at: at(-DAY),
      created_at: at(-5 * DAY),
    },
  ]

  const bonusLedger: SubsiteBonusLedgerItem[] = [
    {
      id: 7302,
      subsite_id: 101,
      user_id: ownerUser.id,
      action: 'consume',
      amount: -5.0,
      balance_before: 20.0,
      balance_after: 15.0,
      request_id: 'req-demo-bonus-consume-02',
      remark: '自营赠金组推理扣费',
      created_at: at(-4 * 3600_000),
    },
    {
      id: 7301,
      subsite_id: 101,
      user_id: ownerUser.id,
      action: 'grant',
      amount: 20.0,
      balance_before: 0,
      balance_after: 20.0,
      redeem_code_id: 6202,
      remark: '兑换分站赠金码 BONUS-8F1A-USED',
      created_at: at(-3 * DAY),
    },
  ]

  const buildAffiliateConfig = (subsiteItem: AdminSubsiteItem): SubsiteAffiliateConfig => {
    const frozen = Number(ownerUser.frozen_balance || 0)
    const spendable = Math.max(0, Number((ownerUser.balance - frozen).toFixed(4)))
    return {
      enabled: affiliateEnabled,
      rate_percent: affiliateRatePercent,
      platform_baseline_percent: affiliateBaselinePercent,
      platform_affiliate_enabled: true,
      rebate_freeze_hours: 72,
      available_commission: subsiteItem.available_commission,
      debt_balance: subsiteItem.debt_balance,
      owner_balance: ownerUser.balance,
      owner_frozen_balance: frozen,
      owner_spendable_balance: spendable,
    }
  }

  const orders: SubsiteOrderItem[] = [
    {
      id: 701,
      out_trade_no: 'SUB-DEMO-2026-001',
      user_id: 910001,
      user_email: 'sub-user-1@example.test',
      amount: 100,
      pay_amount: 100,
      currency: 'CNY',
      payment_type: 'alipay',
      status: 'COMPLETED',
      created_at: at(-3 * DAY),
      paid_at: at(-3 * DAY + 120_000),
    },
  ]

  const ledger: Array<SubsiteCommissionLedgerItem & { subsite_name?: string }> = [
    {
      id: 801,
      subsite_id: 101,
      subsite_name: 'Partner Demo AI',
      source_type: 'usage',
      source_ref_id: 'usage:demo-req-801',
      user_id: 910001,
      user_email: 'sub-user-1@example.test',
      group_id: subsiteGroups[0]?.group_id ?? 1,
      group_name: subsiteGroups[0]?.display_name ?? 'Claude',
      billed_amount: 1.375,
      platform_cost: 1.1,
      spread_amount: 0.275,
      status: 'frozen',
      thaw_at: at(6 * DAY),
      created_at: at(-DAY),
    },
    {
      id: 802,
      subsite_id: 101,
      subsite_name: 'Partner Demo AI',
      source_type: 'usage',
      source_ref_id: 'usage:demo-req-802',
      user_id: 910002,
      user_email: 'sub-user-2@example.test',
      group_id: subsiteGroups[0]?.group_id ?? 1,
      group_name: subsiteGroups[0]?.display_name ?? 'Claude',
      billed_amount: 2.5,
      platform_cost: 2.0,
      spread_amount: 0.5,
      status: 'thawed',
      thaw_at: at(-2 * DAY),
      created_at: at(-9 * DAY),
    },
  ]

  const redeemCodes: SubsiteRedeemCode[] = [
    {
      id: 901,
      code: 'SUB-DEMO-CODE-901',
      value: 10,
      status: 'unused',
      notes: '演示活动码',
      expires_at: at(20 * DAY),
      created_at: at(-2 * DAY),
    },
  ]

  const tickets: SubsiteTicketDetail[] = [
    {
      id: 1001,
      user_id: 910001,
      user_email: 'sub-user-1@example.test',
      subject: '咨询分站分组倍率与并发额度',
      status: 'open',
      priority: 'normal',
      unread_count: 1,
      last_reply_at: at(-3600_000),
      created_at: at(-4 * 3600_000),
      updated_at: at(-3600_000),
      messages: [
        {
          id: 1101,
          sender_id: 910001,
          sender_role: 'user',
          sender_name: '分站下级一',
          content: '您好，请问如何查看当前账号在不同分组下的专属倍率？',
          created_at: at(-4 * 3600_000),
        },
      ],
    },
  ]

  const auditLogs: Array<SubsiteAuditLogItem & { subsite_name?: string }> = [
    {
      id: 1201,
      subsite_id: 101,
      subsite_name: 'Partner Demo AI',
      actor_user_id: ownerUser.id,
      actor_email: ownerUser.email,
      action: 'subsite.group.update',
      target_type: 'group',
      target_id: String(subsiteGroups[0]?.group_id ?? 1),
      detail_json: { rate_multiplier: subsiteGroups[0]?.rate_multiplier ?? 1.375 },
      ip: '192.0.2.42',
      created_at: at(-5 * 3600_000),
    },
  ]

  const applications: SubsiteApplication[] = [
    {
      id: 3003,
      user_id: 900303,
      user_email: 'nebula-applicant@example.test',
      user_username: 'NebulaOwner',
      site_name: 'Nebula AI Relay',
      apply_reason: '计划面向前端与 AI 工具开发团队提供稳定的 Claude / GPT 接口分站，预计首月活跃用户 80+。',
      status: 'pending',
      qualification_type: 'balance_fee',
      threshold_snapshot: 1000,
      total_recharged_snapshot: 240,
      fee_amount: 188,
      fee_paid_at: at(-3 * 3600_000),
      fee_ref_id: 'subsite-app-fee:900303:demo01',
      fee_refunded_at: null,
      refund_ref_id: '',
      subsite_id: null,
      reviewed_by: null,
      reviewed_at: null,
      review_note: '',
      created_at: at(-3 * 3600_000),
      updated_at: at(-3 * 3600_000),
    },
    {
      id: 3002,
      user_id: 900302,
      user_email: 'rejected-applicant@example.test',
      user_username: 'StudioRetry',
      site_name: 'Orion Proxy Studio',
      apply_reason: '面向内部研发小组提供测试聚合网关。',
      status: 'rejected',
      qualification_type: 'balance_fee',
      threshold_snapshot: 1000,
      total_recharged_snapshot: 120,
      fee_amount: 188,
      fee_paid_at: at(-4 * DAY),
      fee_ref_id: 'subsite-app-fee:900302:demo02',
      fee_refunded_at: at(-3 * DAY),
      refund_ref_id: 'subsite-app-refund:3002',
      subsite_id: null,
      reviewed_by: 1,
      reviewed_at: at(-3 * DAY),
      review_note: '请补充具体域名规划与预期日调用量说明后再提交。',
      created_at: at(-4 * DAY),
      updated_at: at(-3 * DAY),
    },
    {
      id: 3001,
      user_id: ownerUser.id,
      user_email: ownerUser.email,
      user_username: ownerUser.username,
      site_name: 'Partner Demo AI',
      apply_reason: '主站历史累计充值已达标，申请开通品牌演示分站。',
      status: 'approved',
      qualification_type: 'cumulative_recharge',
      threshold_snapshot: 1000,
      total_recharged_snapshot: 1580,
      fee_amount: 0,
      fee_paid_at: null,
      fee_ref_id: '',
      fee_refunded_at: null,
      refund_ref_id: '',
      subsite_id: 101,
      reviewed_by: 1,
      reviewed_at: at(-25 * DAY),
      review_note: '累计充值已达标，自动免开通费通过',
      created_at: at(-25 * DAY),
      updated_at: at(-25 * DAY),
    },
  ]

  function buildUserApplicationStatus(): SubsiteApplicationStatusView {
    const owned = subsites.find((item) => item.owner_user_id === ownerUser.id)
    const latestApp = applications.find((item) => item.user_id === ownerUser.id) ?? null
    const totalRecharged = owned ? 1580 : 250
    const spendable = Math.max(0, Number((ownerUser.balance - (ownerUser.frozen_balance || 0)).toFixed(4)))
    const qualMode = totalRecharged >= minTotalRecharged ? 'cumulative_recharge' : 'balance_fee'
    let canApply = true
    let blockReason = ''
    if (ownerUser.subsite_id && ownerUser.subsite_id > 0) {
      canApply = false
      blockReason = 'subsite_downstream_user'
    } else if (owned || ownerUser.owns_subsite) {
      canApply = false
      blockReason = 'already_owns_subsite'
    } else if (latestApp?.status === 'pending') {
      canApply = false
      blockReason = 'pending_application'
    } else if (!selfApplyEnabled) {
      canApply = false
      blockReason = 'self_apply_disabled'
    } else if (qualMode === 'balance_fee' && balanceFee > 0 && spendable < balanceFee) {
      canApply = false
      blockReason = 'insufficient_balance'
    }
    return {
      self_apply_enabled: selfApplyEnabled,
      auto_approve: autoApprove,
      min_total_recharged: minTotalRecharged,
      balance_fee: balanceFee,
      total_recharged: totalRecharged,
      spendable_balance: spendable,
      qualification_mode: qualMode,
      can_apply: canApply,
      block_reason: blockReason,
      owns_subsite: Boolean(owned || ownerUser.owns_subsite),
      owned_subsite_status: owned?.status ?? (ownerUser.owns_subsite ? 'active' : ''),
      owned_subsite_id: owned?.id ?? ownerUser.owned_subsite_id ?? null,
      application: latestApp ? clone(latestApp) : null,
    }
  }

  const ownerSubsite = () => subsites.find((s) => s.owner_user_id === ownerUser.id) ?? subsites[0]

  function buildOverview(): SubsiteOverview {
    const s = ownerSubsite()
    const dailyTrend = Array.from({ length: 7 }, (_, i) => {
      const date = new Date(now.getTime() - (6 - i) * DAY).toISOString().slice(0, 10)
      const billed = Number((18 + i * 3.4).toFixed(2))
      const spread = Number((billed * 0.2).toFixed(4))
      return {
        date,
        requests: 120 + i * 24,
        tokens: (120 + i * 24) * 1450,
        billed_amount: billed,
        spread_amount: spread,
        recharge_amount: i % 2 === 0 ? 50 : 0,
      }
    })
    return {
      subsite: {
        id: s.id,
        owner_user_id: s.owner_user_id,
        status: s.status,
        site_name: s.site_name,
        site_subtitle: s.site_subtitle || '',
        logo_url: s.logo_url || '',
        contact_url: s.contact_url || '',
        footer_text: s.footer_text || '',
        model_plaza_description: s.model_plaza_description || '',
        show_main_announcements: true,
        rebate_mode: s.rebate_mode,
        max_markup_ratio: s.max_markup_ratio,
        commission_freeze_days: s.commission_freeze_days,
        created_at: s.created_at,
        updated_at: s.updated_at,
      },
      wallet: {
        frozen_commission: s.frozen_commission,
        available_commission: s.available_commission,
        total_earned: s.total_earned,
        debt_balance: s.debt_balance,
        owner_balance: ownerUser.balance,
      },
      stats: {
        total_users: downstreamUsers.length,
        active_users: downstreamUsers.filter((u) => u.status === 'active').length,
        today_requests: 264,
        today_tokens: 382800,
        today_billed: 38.4,
        today_spread: 7.68,
        today_recharge: 50,
        d7_requests: 1344,
        d7_billed: 197.4,
        d7_spread: 39.48,
        d7_recharge: 200,
        d30_requests: 5120,
        d30_billed: 782.5,
        d30_spread: 156.5,
        d30_recharge: 920,
      },
      daily_trend: dailyTrend,
      primary_domain: s.domains.find((d) => d.is_primary)?.domain || s.domains[0]?.domain,
      cname_target: effectiveCnameTarget(),
      domains_count: s.domains.length,
      errored_domains_count: s.domains.filter((d) => d.status === 'active' && d.cert_status === 'error').length,
      active_groups_count: subsiteGroups.filter((g) => g.enabled).length,
      open_tickets_count: tickets.filter((tk) => tk.status === 'open').length,
      two_factor_enabled: true,
    }
  }

  function recordAudit(subsiteId: number, action: string, targetType: string, targetId: string, detail?: Record<string, unknown>) {
    const sub = subsites.find((item) => item.id === subsiteId)
    auditLogs.unshift({
      id: nextId++,
      subsite_id: subsiteId,
      subsite_name: sub?.site_name,
      actor_user_id: ownerUser.id,
      actor_email: ownerUser.email,
      action,
      target_type: targetType,
      target_id: targetId,
      detail_json: detail ?? null,
      ip: '192.0.2.42',
      created_at: new Date().toISOString(),
    })
  }

  interface MockOAuthState {
    mode: 'disabled' | 'inherit_platform' | 'custom'
    client_id?: string
    client_secret?: string
    scopes?: string
    provider_name?: string
    issuer_url?: string
    discovery_url?: string
    authorize_url?: string
    token_url?: string
    userinfo_url?: string
    jwks_url?: string
    token_auth_method?: string
    use_pkce?: boolean
    validate_id_token?: boolean
    allowed_signing_algs?: string
    clock_skew_seconds?: number
    require_email_verified?: boolean
    open_enabled?: boolean
    open_app_id?: string
    open_app_secret?: string
    mp_enabled?: boolean
    mp_app_id?: string
    mp_app_secret?: string
    corp_restriction_policy?: string
    internal_corp_id?: string
  }

  interface MockSecurityRecord {
    captcha_provider: 'disabled' | 'turnstile' | 'tencent' | 'aliyun'
    turnstile_site_key: string
    turnstile_secret_key: string
    tencent_app_id: string
    tencent_region: string
    tencent_app_secret_key: string
    tencent_cloud_secret_id: string
    tencent_cloud_secret_key: string
    aliyun_scene_id: string
    aliyun_prefix: string
    aliyun_region: string
    aliyun_access_key_id: string
    aliyun_access_key_secret: string
    oauth: Record<string, MockOAuthState>
    smtp_mode: 'inherit_platform' | 'custom' | 'disabled'
    smtp_host: string
    smtp_port: number
    smtp_username: string
    smtp_from_email: string
    smtp_from_name: string
    smtp_use_tls: boolean
    smtp_password: string
    admin_disabled_captcha: boolean
    admin_disabled_oauth: boolean
    admin_disabled_smtp: boolean
    admin_reset_reason: string
    admin_updated_by: number | null
    updated_at: string
  }

  const defaultSecurityRecord = (): MockSecurityRecord => ({
    captcha_provider: 'disabled',
    turnstile_site_key: '',
    turnstile_secret_key: '',
    tencent_app_id: '',
    tencent_region: 'cn',
    tencent_app_secret_key: '',
    tencent_cloud_secret_id: '',
    tencent_cloud_secret_key: '',
    aliyun_scene_id: '',
    aliyun_prefix: '',
    aliyun_region: 'cn',
    aliyun_access_key_id: '',
    aliyun_access_key_secret: '',
    oauth: {
      github: { mode: 'inherit_platform' },
      google: { mode: 'inherit_platform' },
      linuxdo: { mode: 'inherit_platform' },
      oidc: { mode: 'disabled' },
      wechat: { mode: 'inherit_platform' },
      dingtalk: { mode: 'inherit_platform' },
    },
    smtp_mode: 'inherit_platform',
    smtp_host: '',
    smtp_port: 587,
    smtp_username: '',
    smtp_from_email: '',
    smtp_from_name: '',
    smtp_use_tls: true,
    smtp_password: '',
    admin_disabled_captcha: false,
    admin_disabled_oauth: false,
    admin_disabled_smtp: false,
    admin_reset_reason: '',
    admin_updated_by: null,
    updated_at: at(-3600_000),
  })

  const securityRecords = new Map<number, MockSecurityRecord>([
    [
      101,
      {
        ...defaultSecurityRecord(),
        captcha_provider: 'turnstile',
        turnstile_site_key: '0x4AAAAAAADemoTurnstileSiteKey',
        turnstile_secret_key: 'demo-turnstile-sealed',
        oauth: {
          github: {
            mode: 'custom',
            client_id: 'gh-demo-client-101',
            client_secret: 'demo-gh-secret',
            scopes: 'user:email',
          },
          google: { mode: 'inherit_platform' },
          linuxdo: { mode: 'inherit_platform' },
          oidc: { mode: 'disabled' },
          wechat: { mode: 'inherit_platform' },
          dingtalk: { mode: 'inherit_platform' },
        },
        smtp_mode: 'custom',
        smtp_host: 'smtp.partner.example.test',
        smtp_port: 587,
        smtp_username: 'mailer@partner.example.test',
        smtp_from_email: 'noreply@partner.example.test',
        smtp_from_name: 'Partner Demo AI',
        smtp_use_tls: true,
        smtp_password: 'demo-smtp-password',
      },
    ],
  ])

  function getSecurityRecord(subsiteId: number): MockSecurityRecord {
    let rec = securityRecords.get(subsiteId)
    if (!rec) {
      rec = defaultSecurityRecord()
      securityRecords.set(subsiteId, rec)
    }
    return rec
  }

  function toSecurityDTO(subsiteId: number): SubsiteSecurityConfigDTO {
    const rec = getSecurityRecord(subsiteId)
    const sub = subsites.find((item) => item.id === subsiteId)
    const primaryDomain =
      sub?.domains.find((d) => d.status === 'active' && d.is_primary)?.domain ||
      sub?.domains.find((d) => d.status === 'active')?.domain ||
      ''
    const oauthProviders: SubsiteSecurityConfigDTO['oauth_providers'] = {}
    for (const p of ['github', 'google', 'linuxdo', 'oidc', 'wechat', 'dingtalk']) {
      const entry = rec.oauth[p] ?? { mode: 'inherit_platform' as const }
      oauthProviders[p] = {
        provider: p,
        mode: entry.mode,
        client_id: entry.client_id || '',
        client_secret_configured: Boolean(entry.client_secret),
        scopes: entry.scopes || '',
        ...(primaryDomain ? { callback_url: `https://${primaryDomain}/api/v1/auth/oauth/${p}/callback` } : {}),
        ...(entry.provider_name ? { provider_name: entry.provider_name } : {}),
        ...(entry.issuer_url ? { issuer_url: entry.issuer_url } : {}),
        ...(entry.discovery_url ? { discovery_url: entry.discovery_url } : {}),
        ...(entry.authorize_url ? { authorize_url: entry.authorize_url } : {}),
        ...(entry.token_url ? { token_url: entry.token_url } : {}),
        ...(entry.userinfo_url ? { userinfo_url: entry.userinfo_url } : {}),
        ...(entry.jwks_url ? { jwks_url: entry.jwks_url } : {}),
        ...(entry.token_auth_method ? { token_auth_method: entry.token_auth_method } : {}),
        ...(entry.use_pkce !== undefined ? { use_pkce: entry.use_pkce } : {}),
        ...(entry.validate_id_token !== undefined ? { validate_id_token: entry.validate_id_token } : {}),
        ...(entry.allowed_signing_algs ? { allowed_signing_algs: entry.allowed_signing_algs } : {}),
        ...(entry.clock_skew_seconds !== undefined ? { clock_skew_seconds: entry.clock_skew_seconds } : {}),
        ...(entry.require_email_verified ? { require_email_verified: entry.require_email_verified } : {}),
        ...(entry.open_enabled !== undefined ? { open_enabled: entry.open_enabled } : {}),
        ...(entry.open_app_id ? { open_app_id: entry.open_app_id } : {}),
        open_app_secret_configured: Boolean(entry.open_app_secret),
        ...(entry.mp_enabled !== undefined ? { mp_enabled: entry.mp_enabled } : {}),
        ...(entry.mp_app_id ? { mp_app_id: entry.mp_app_id } : {}),
        mp_app_secret_configured: Boolean(entry.mp_app_secret),
        ...(entry.corp_restriction_policy ? { corp_restriction_policy: entry.corp_restriction_policy } : {}),
        ...(entry.internal_corp_id ? { internal_corp_id: entry.internal_corp_id } : {}),
      }
    }
    return clone({
      subsite_id: subsiteId,
      captcha_provider: rec.captcha_provider,
      turnstile_site_key: rec.turnstile_site_key,
      turnstile_secret_key_configured: Boolean(rec.turnstile_secret_key),
      tencent_app_id: rec.tencent_app_id,
      tencent_region: rec.tencent_region,
      tencent_app_secret_key_configured: Boolean(rec.tencent_app_secret_key),
      tencent_cloud_secret_id_configured: Boolean(rec.tencent_cloud_secret_id),
      tencent_cloud_secret_key_configured: Boolean(rec.tencent_cloud_secret_key),
      aliyun_scene_id: rec.aliyun_scene_id,
      aliyun_prefix: rec.aliyun_prefix,
      aliyun_region: rec.aliyun_region,
      aliyun_access_key_id_configured: Boolean(rec.aliyun_access_key_id),
      aliyun_access_key_secret_configured: Boolean(rec.aliyun_access_key_secret),
      oauth_providers: oauthProviders,
      smtp_mode: rec.smtp_mode,
      smtp_host: rec.smtp_host,
      smtp_port: rec.smtp_port,
      smtp_username: rec.smtp_username,
      smtp_from_email: rec.smtp_from_email,
      smtp_from_name: rec.smtp_from_name,
      smtp_use_tls: rec.smtp_use_tls,
      smtp_password_configured: Boolean(rec.smtp_password),
      admin_disabled_captcha: rec.admin_disabled_captcha,
      admin_disabled_oauth: rec.admin_disabled_oauth,
      admin_disabled_smtp: rec.admin_disabled_smtp,
      admin_reset_reason: rec.admin_reset_reason,
      admin_updated_by: rec.admin_updated_by,
      updated_at: rec.updated_at,
    })
  }

  function handle(
    method: string,
    path: string,
    query: URLSearchParams,
    body: Record<string, unknown>,
  ): unknown | undefined {
    // M2 Auth Subsite Ticket & Exchange
    if (method === 'POST' && path === '/api/v1/auth/subsite-ticket') {
      const domain = typeof body.subsite_domain === 'string' ? body.subsite_domain.trim().toLowerCase() : ''
      const redirect = typeof body.redirect === 'string' && body.redirect.startsWith('/') ? body.redirect : '/dashboard'
      const matched = subsites.find(
        (sub) => sub.status === 'active' && sub.domains.some((d) => d.domain === domain && d.status === 'active'),
      )
      if (!domain || !matched) {
        throw new PreviewError(400, '分站域名未启用或不存在')
      }
      const ticket = `sub-demo-ticket-${nextId++}`
      const hash = new URLSearchParams({ ticket, redirect }).toString()
      return {
        ticket,
        subsite_domain: domain,
        callback_url: `https://${domain}/auth/subsite-callback#${hash}`,
        redirect,
        expires_in: 60,
      }
    }
    if (method === 'POST' && path === '/api/v1/auth/subsite-exchange') {
      const ticket = typeof body.ticket === 'string' ? body.ticket.trim() : ''
      if (!ticket || ticket === 'expired') {
        throw new PreviewError(401, '无效或已过期的分站登录票据')
      }
      return {
        access_token: 'local-console-demo-not-a-real-token',
        refresh_token: 'local-console-demo-refresh',
        expires_in: 3600,
        token_type: 'Bearer',
        user: clone(ownerUser),
      }
    }

    // User Subsite Self-Application (`/api/v1/user/subsite-application`)
    if (path === '/api/v1/user/subsite-application') {
      if (method === 'GET') {
        return buildUserApplicationStatus()
      }
      if (method === 'POST') {
        const status = buildUserApplicationStatus()
        if (status.block_reason === 'subsite_downstream_user') {
          throw new PreviewError(403, '分站下级用户不可申请开通分站', 'SUBSITE_DOWNSTREAM_USER_FORBIDDEN')
        }
        if (status.block_reason === 'already_owns_subsite') {
          throw new PreviewError(409, '您已拥有分站', 'SUBSITE_ALREADY_EXISTS')
        }
        if (status.block_reason === 'pending_application') {
          throw new PreviewError(409, '已有待审核的分站申请', 'SUBSITE_APPLICATION_PENDING')
        }
        if (!selfApplyEnabled) {
          throw new PreviewError(403, '自助开通申请已关闭', 'SUBSITE_SELF_APPLY_DISABLED')
        }
        const siteName = typeof body.site_name === 'string' ? body.site_name.trim() : ''
        const applyReason = typeof body.apply_reason === 'string' ? body.apply_reason.trim() : ''
        if (!siteName) throw new PreviewError(400, '请输入分站名称', 'SUBSITE_NAME_REQUIRED')
        if (!applyReason) throw new PreviewError(400, '请填写申请理由', 'SUBSITE_APPLY_REASON_REQUIRED')
        const fee = status.qualification_mode === 'cumulative_recharge' ? 0 : balanceFee
        if (typeof body.max_fee_amount === 'number' && Number.isFinite(body.max_fee_amount) && fee > body.max_fee_amount) {
          throw new PreviewError(409, '开通门槛或费用配置已更新，请核对后重新提交', 'SUBSITE_APPLY_TERMS_CHANGED')
        }
        if (fee > 0 && status.spendable_balance < fee) {
          throw new PreviewError(400, '可用余额不足', 'SUBSITE_INSUFFICIENT_BALANCE')
        }
        const nowIso = new Date().toISOString()
        if (fee > 0) {
          ownerUser.balance = Number((ownerUser.balance - fee).toFixed(4))
        }
        const id = nextId++
        const newApp: SubsiteApplication = {
          id,
          user_id: ownerUser.id,
          user_email: ownerUser.email,
          user_username: ownerUser.username,
          site_name: siteName.slice(0, 120),
          apply_reason: applyReason.slice(0, 1000),
          status: autoApprove ? 'approved' : 'pending',
          qualification_type: status.qualification_mode,
          threshold_snapshot: minTotalRecharged,
          total_recharged_snapshot: status.total_recharged,
          fee_amount: fee,
          fee_paid_at: fee > 0 ? nowIso : null,
          fee_ref_id: fee > 0 ? `subsite-app-fee:${ownerUser.id}:${id}` : '',
          fee_refunded_at: null,
          refund_ref_id: '',
          subsite_id: null,
          reviewed_by: null,
          reviewed_at: autoApprove ? nowIso : null,
          review_note: autoApprove ? 'auto-approved' : '',
          created_at: nowIso,
          updated_at: nowIso,
        }
        if (autoApprove) {
          const subId = nextId++
          newApp.subsite_id = subId
          const createdSub: AdminSubsiteItem = {
            id: subId,
            owner_user_id: ownerUser.id,
            owner_email: ownerUser.email,
            owner_username: ownerUser.username,
            status: 'active',
            site_name: newApp.site_name,
            rebate_mode: 'hybrid',
            max_markup_ratio: 3,
            commission_freeze_days: 7,
            auto_approve_domains: true,
            domains: [],
            downstream_users_count: 0,
            available_commission: 0,
            frozen_commission: 0,
            total_earned: 0,
            debt_balance: 0,
            created_at: nowIso,
            updated_at: nowIso,
          }
          subsites.unshift(createdSub)
          ownerUser.owns_subsite = true
          ownerUser.owned_subsite_id = subId
          recordAudit(subId, 'subsite_application.auto_approve', 'subsite_application', String(id), {
            site_name: newApp.site_name,
            auto_approved: true,
          })
        }
        applications.unshift(newApp)
        return buildUserApplicationStatus()
      }
    }

    // ==================== Subsite Owner Console (`/api/v1/subsite-admin/*`) ====================
    if (path.startsWith('/api/v1/subsite-admin')) {
      const s = ownerSubsite()

      if (method === 'GET' && path === '/api/v1/subsite-admin/overview') {
        return clone(buildOverview())
      }
      if (path === '/api/v1/subsite-admin/brand') {
        if (method === 'GET') {
          return {
            site_name: s.site_name,
            site_subtitle: s.site_subtitle || '',
            logo_url: s.logo_url || '',
            contact_url: s.contact_url || '',
            footer_text: s.footer_text || '',
            model_plaza_description: s.model_plaza_description || '',
            show_main_announcements: true,
          }
        }
        if (method === 'PUT') {
          s.site_name = String(body.site_name || s.site_name).trim()
          s.site_subtitle = typeof body.site_subtitle === 'string' ? body.site_subtitle.trim() : (s.site_subtitle || '')
          s.logo_url = String(body.logo_url || '').trim()
          s.contact_url = String(body.contact_url || '').trim()
          s.footer_text = String(body.footer_text || '').trim()
          if (typeof body.model_plaza_description === 'string') {
            s.model_plaza_description = body.model_plaza_description.trim()
          }
          s.updated_at = new Date().toISOString()
          recordAudit(s.id, 'subsite.brand.update', 'subsite', String(s.id))
          return {
            site_name: s.site_name,
            site_subtitle: s.site_subtitle,
            logo_url: s.logo_url,
            contact_url: s.contact_url,
            footer_text: s.footer_text,
            model_plaza_description: s.model_plaza_description || '',
            show_main_announcements: body.show_main_announcements !== false,
          }
        }
      }
      if (path === '/api/v1/subsite-admin/domains') {
        if (method === 'GET') {
          const target = effectiveCnameTarget()
          return {
            items: s.domains.map((dom) => ({ ...clone(dom), cname_target: target })),
            cname_target: target,
          }
        }
        if (method === 'POST') {
          const domain = String(body.domain || '').trim().toLowerCase()
          if (!domain || s.domains.some((d) => d.domain === domain)) {
            throw new PreviewError(422, '域名无效或已存在')
          }
          const id = nextId++
          const isPrimary = body.is_primary === true
          if (isPrimary) s.domains.forEach((d) => { d.is_primary = false })
          const created: SubsiteDomain = {
            id,
            subsite_id: s.id,
            domain,
            verify_token: `verify-demo-${id}`,
            txt_record_host: `_kedaya-verify.${domain}`,
            cname_target: effectiveCnameTarget(),
            dns_verified_at: null,
            cert_status: 'pending_dns',
            cert_checked_at: null,
            is_primary: isPrimary,
            status: 'pending',
            created_at: new Date().toISOString(),
            updated_at: new Date().toISOString(),
          }
          s.domains.push(created)
          recordAudit(s.id, 'subsite.domain.add', 'domain', String(id), { domain })
          return clone(created)
        }
      }
      const verifyDom = path.match(/^\/api\/v1\/subsite-admin\/domains\/(\d+)\/verify-dns$/)
      if (method === 'POST' && verifyDom) {
        const dom = s.domains.find((d) => d.id === Number(verifyDom[1]))
        if (!dom) throw new PreviewError(404, '域名不存在')
        if (dom.status === 'disabled') {
          return {
            domain: clone(dom),
            verified: false,
            reason_code: 'domain_disabled',
            message: 'Domain is disabled',
          }
        }
        dom.dns_verified_at = new Date().toISOString()
        if (s.status === 'active') {
          dom.status = 'active'
          dom.cert_status = dom.cert_status === 'active' ? 'active' : 'pending_cert'
          const hasOtherActivePrimary = s.domains.some(
            (d) => d.id !== dom.id && d.status === 'active' && d.is_primary,
          )
          if (dom.is_primary) {
            if (hasOtherActivePrimary) {
              dom.is_primary = false
            } else {
              for (const d of s.domains) {
                if (d.id !== dom.id) d.is_primary = false
              }
            }
          } else if (!hasOtherActivePrimary) {
            for (const d of s.domains) {
              d.is_primary = d.id === dom.id
            }
          }
        } else {
          dom.status = 'dns_verified'
          dom.cert_status = 'pending_dns'
        }
        dom.cname_target = effectiveCnameTarget()
        dom.updated_at = new Date().toISOString()
        return {
          domain: clone(dom),
          verified: true,
          method: 'cname',
          reason_code: 'verified',
          message: 'DNS verification passed',
        }
      }
      const checkCnameDom = path.match(/^\/api\/v1\/subsite-admin\/domains\/(\d+)\/check-cname$/)
      if (method === 'POST' && checkCnameDom) {
        const dom = s.domains.find((d) => d.id === Number(checkCnameDom[1]))
        if (!dom) throw new PreviewError(404, '域名不存在')
        if (dom.status === 'disabled') throw new PreviewError(400, '域名已停用')
        const target = effectiveCnameTarget()
        dom.cname_target = target
        if (!target) {
          return {
            domain: clone(dom),
            matched: false,
            cname_target: '',
            resolved_cname: '',
            target_configured: false,
            reason_code: 'target_not_configured',
            message: 'Platform CNAME target is not configured yet',
          }
        }
        return {
          domain: clone(dom),
          matched: true,
          cname_target: target,
          resolved_cname: target,
          target_configured: true,
          reason_code: 'cname_matched',
          message: 'CNAME record matches platform target',
        }
      }
      const checkHttpsDom = path.match(/^\/api\/v1\/subsite-admin\/domains\/(\d+)\/check-https$/)
      if (method === 'POST' && checkHttpsDom) {
        const dom = s.domains.find((d) => d.id === Number(checkHttpsDom[1]))
        if (!dom) throw new PreviewError(404, '域名不存在')
        if (dom.status !== 'active' || s.status !== 'active') {
          throw new PreviewError(400, '域名尚未启用，请先等待管理员启用')
        }
        dom.cert_status = 'active'
        dom.cert_error = ''
        dom.cert_error_code = ''
        dom.cert_error_status = 0
        dom.cert_checked_at = new Date().toISOString()
        dom.updated_at = dom.cert_checked_at
        recordAudit(s.id, 'subsite.domain.check_https', 'domain', String(dom.id), { reachable: true })
        return {
          domain: clone(dom),
          reachable: true,
          status_code: 200,
          cert_status: 'active',
          reason_code: 'https_live',
          message: 'HTTPS endpoint is reachable',
        }
      }
      const delDom = path.match(/^\/api\/v1\/subsite-admin\/domains\/(\d+)$/)
      if (method === 'DELETE' && delDom) {
        const idx = s.domains.findIndex((d) => d.id === Number(delDom[1]))
        if (idx < 0) throw new PreviewError(404, '域名不存在')
        s.domains.splice(idx, 1)
        return { message: 'deleted' }
      }
      if (method === 'GET' && path === '/api/v1/subsite-admin/groups') {
        return { items: clone(subsiteGroups), max_markup_ratio: s.max_markup_ratio }
      }
      if (method === 'PUT' && path === '/api/v1/subsite-admin/groups/batch') {
        const items = Array.isArray(body.items) ? (body.items as Array<Record<string, unknown>>) : []
        if (!items.length) throw new PreviewError(400, '批量更新列表不能为空')
        const seen = new Set<number>()
        const validated: Array<{ target: SubsiteGroupConfig; row: Record<string, unknown>; rate: number }> = []
        for (const row of items) {
          const gid = Number(row.group_id)
          if (seen.has(gid)) throw new PreviewError(400, '存在重复分组 ID')
          seen.add(gid)
          const target = subsiteGroups.find((g) => g.group_id === gid)
          if (!target) throw new PreviewError(404, '分组不存在')
          const rate = Number(row.rate_multiplier)
          if (
            !Number.isFinite(rate) ||
            rate < target.floor_rate_multiplier - 1e-9 ||
            rate > target.max_rate_multiplier + 1e-9
          ) {
            throw new PreviewError(422, '倍率超出平台护栏范围')
          }
          validated.push({ target, row, rate })
        }
        const now = new Date().toISOString()
        for (const { target, row, rate } of validated) {
          target.enabled = row.enabled !== false
          target.configured = true
          target.display_name = String(row.display_name || target.group_name).trim()
          target.description = String(row.description || '').trim()
          target.rate_multiplier = rate
          if (row.sort_order !== undefined && Number.isFinite(Number(row.sort_order))) {
            target.sort_order = Number(row.sort_order)
          }
          target.updated_at = now
        }
        recordAudit(s.id, 'subsite.group.batch_update', 'group', 'batch', { updated_count: validated.length })
        return { items: clone(subsiteGroups), updated_count: validated.length, max_markup_ratio: s.max_markup_ratio }
      }
      const putGroup = path.match(/^\/api\/v1\/subsite-admin\/groups\/(\d+)$/)
      if (method === 'PUT' && putGroup) {
        const target = subsiteGroups.find((g) => g.group_id === Number(putGroup[1]))
        if (!target) throw new PreviewError(404, '分组不存在')
        const isNameOnly =
          body.display_name !== undefined &&
          body.rate_multiplier === undefined &&
          body.enabled === undefined &&
          body.description === undefined &&
          body.sort_order === undefined
        if (isNameOnly) {
          target.display_name = String(body.display_name || target.group_name).trim() || target.group_name
          target.configured = true
          target.updated_at = new Date().toISOString()
          recordAudit(s.id, 'subsite.group.update', 'group', String(target.group_id), {
            display_name: target.display_name,
            name_only: true,
          })
          return clone(target)
        }
        const rate = Number(body.rate_multiplier)
        if (!Number.isFinite(rate) || rate < target.floor_rate_multiplier || rate > target.max_rate_multiplier) {
          throw new PreviewError(422, '倍率超出平台护栏范围')
        }
        target.enabled = body.enabled !== false
        target.configured = true
        target.display_name = String(body.display_name || target.group_name).trim()
        target.description = String(body.description || '').trim()
        target.rate_multiplier = rate
        target.updated_at = new Date().toISOString()
        recordAudit(s.id, 'subsite.group.update', 'group', String(target.group_id), { rate_multiplier: rate })
        return clone(target)
      }
      if (path === '/api/v1/subsite-admin/announcements') {
        if (method === 'GET') return paginate(clone(announcements), query)
        if (method === 'POST') {
          const item: SubsiteAnnouncement = {
            id: nextId++,
            subsite_id: s.id,
            title: String(body.title || '').trim(),
            content: String(body.content || '').trim(),
            status: (body.status as SubsiteAnnouncement['status']) || 'active',
            notify_mode: (body.notify_mode as SubsiteAnnouncement['notify_mode']) || 'silent',
            created_at: new Date().toISOString(),
            updated_at: new Date().toISOString(),
          }
          announcements.unshift(item)
          return clone(item)
        }
      }
      const annItem = path.match(/^\/api\/v1\/subsite-admin\/announcements\/(\d+)$/)
      if (annItem) {
        const idx = announcements.findIndex((a) => a.id === Number(annItem[1]))
        if (idx < 0) throw new PreviewError(404, '公告不存在')
        if (method === 'PUT') {
          announcements[idx] = {
            ...announcements[idx],
            title: String(body.title || announcements[idx].title).trim(),
            content: String(body.content || announcements[idx].content).trim(),
            status: (body.status as SubsiteAnnouncement['status']) || announcements[idx].status,
            notify_mode: (body.notify_mode as SubsiteAnnouncement['notify_mode']) || announcements[idx].notify_mode,
            updated_at: new Date().toISOString(),
          }
          return clone(announcements[idx])
        }
        if (method === 'DELETE') {
          announcements.splice(idx, 1)
          return { message: 'deleted' }
        }
      }
      if (method === 'GET' && path === '/api/v1/subsite-admin/users') {
        const search = (query.get('search') || '').trim().toLowerCase()
        const status = query.get('status') || ''
        const filtered = downstreamUsers.filter((u) => {
          if (status && u.status !== status) return false
          if (search && !`${u.email} ${u.username} ${u.id}`.toLowerCase().includes(search)) return false
          return true
        })
        return paginate(clone(filtered), query)
      }
      const userDetail = path.match(/^\/api\/v1\/subsite-admin\/users\/(\d+)$/)
      if (method === 'GET' && userDetail) {
        const u = downstreamUsers.find((item) => item.id === Number(userDetail[1]))
        if (!u) throw new PreviewError(404, '下级用户不存在')
        return clone(u)
      }
      const userStatus = path.match(/^\/api\/v1\/subsite-admin\/users\/(\d+)\/status$/)
      if (method === 'PUT' && userStatus) {
        const u = downstreamUsers.find((item) => item.id === Number(userStatus[1]))
        if (!u) throw new PreviewError(404, '下级用户不存在')
        u.status = body.status === 'disabled' ? 'disabled' : 'active'
        recordAudit(s.id, 'subsite.user.status', 'user', String(u.id), { status: u.status })
        return clone(u)
      }
      const userAllowedGroups = path.match(/^\/api\/v1\/subsite-admin\/users\/(\d+)\/allowed-groups$/)
      if (method === 'PUT' && userAllowedGroups) {
        const u = downstreamUsers.find((item) => item.id === Number(userAllowedGroups[1]))
        if (!u) throw new PreviewError(404, '下级用户不存在')
        u.allowed_groups = Array.isArray(body.allowed_groups) ? body.allowed_groups.map(Number) : null
        return clone(u)
      }
      const userRate = path.match(/^\/api\/v1\/subsite-admin\/users\/(\d+)\/group-rates\/(\d+)$/)
      if (userRate) {
        const u = downstreamUsers.find((item) => item.id === Number(userRate[1]))
        if (!u) throw new PreviewError(404, '下级用户不存在')
        const groupId = Number(userRate[2])
        if (method === 'PUT') {
          const rate = Number(body.rate_multiplier)
          u.group_rates = { ...(u.group_rates || {}), [groupId]: rate }
          return { group_id: groupId, rate_multiplier: rate }
        }
        if (method === 'DELETE') {
          if (u.group_rates) delete u.group_rates[groupId]
          return { message: 'deleted' }
        }
      }
      const userResetPw = path.match(/^\/api\/v1\/subsite-admin\/users\/(\d+)\/reset-password$/)
      if (method === 'POST' && userResetPw) {
        const u = downstreamUsers.find((item) => item.id === Number(userResetPw[1]))
        if (!u) throw new PreviewError(404, '下级用户不存在')
        const mode = body.mode === 'temp_password' ? 'temp_password' : 'reset_link'
        recordAudit(s.id, 'subsite.user.reset_password', 'user', String(u.id), { mode })
        return {
          message: mode === 'temp_password' ? 'Temporary password issued' : 'Password reset email sent',
          ...(mode === 'temp_password' ? { temp_password: 'DemoTemp#2026' } : {}),
          email_sent: true,
          sessions_revoked: true,
        }
      }
      const userKeysPath = path.match(/^\/api\/v1\/subsite-admin\/users\/(\d+)\/api-keys$/)
      if (method === 'GET' && userKeysPath) {
        return { items: clone(userApiKeys.get(Number(userKeysPath[1])) || []) }
      }
      const disableKeyPath = path.match(/^\/api\/v1\/subsite-admin\/users\/(\d+)\/api-keys\/(\d+)\/disable$/)
      if (method === 'POST' && disableKeyPath) {
        const list = userApiKeys.get(Number(disableKeyPath[1])) || []
        const key = list.find((k) => k.id === Number(disableKeyPath[2]))
        if (!key) throw new PreviewError(404, 'API Key 不存在')
        key.status = 'disabled'
        recordAudit(s.id, 'subsite.user.disable_api_key', 'api_key', String(key.id))
        return { message: 'disabled' }
      }
      if (method === 'GET' && path === '/api/v1/subsite-admin/orders') {
        return paginate(clone(orders), query)
      }
      if (method === 'GET' && path === '/api/v1/subsite-admin/commission-ledger') {
        const status = query.get('status') || ''
        const search = (query.get('search') || '').trim().toLowerCase()
        const filtered = ledger.filter((row) => {
          if (row.subsite_id !== s.id) return false
          if (status && row.status !== status) return false
          if (search) {
            const haystack = `${row.source_ref_id} ${row.user_email || ''} ${row.user_id} ${row.group_name || ''}`.toLowerCase()
            if (!haystack.includes(search)) return false
          }
          return true
        })
        return paginate(clone(filtered), query)
      }
      if (method === 'POST' && path === '/api/v1/subsite-admin/commission/transfer-to-balance') {
        const amount = Number(body.amount ?? s.available_commission)
        if (!Number.isFinite(amount) || amount <= 0 || amount > s.available_commission) {
          throw new PreviewError(422, '可划转分润不足')
        }
        s.available_commission = Number((s.available_commission - amount).toFixed(4))
        ownerUser.balance = Number((ownerUser.balance + amount).toFixed(4))
        recordAudit(s.id, 'subsite.commission.transfer', 'wallet', String(s.id), { amount })
        return {
          transferred_amount: amount,
          available_commission: s.available_commission,
          owner_balance: ownerUser.balance,
        }
      }
      if (path === '/api/v1/subsite-admin/redeem-codes') {
        if (method === 'GET') return paginate(clone(redeemCodes), query)
        if (method === 'POST') {
          const value = Number(body.value)
          const count = Number(body.count)
          const totalCost = Number((value * count).toFixed(4))
          const funding = body.funding_source === 'commission' ? 'commission' : 'balance'
          if (funding === 'commission') {
            if (s.available_commission < totalCost) throw new PreviewError(422, '可划转分润不足')
            s.available_commission = Number((s.available_commission - totalCost).toFixed(4))
          } else {
            if (ownerUser.balance < totalCost) throw new PreviewError(422, '站长余额不足')
            ownerUser.balance = Number((ownerUser.balance - totalCost).toFixed(4))
          }
          const created: SubsiteRedeemCode[] = Array.from({ length: count }, () => {
            const id = nextId++
            return {
              id,
              code: `SUB-DEMO-${id}`,
              value,
              status: 'unused',
              notes: typeof body.notes === 'string' ? body.notes : '',
              created_at: new Date().toISOString(),
            }
          })
          redeemCodes.unshift(...created)
          recordAudit(s.id, 'subsite.redeem.create', 'redeem_batch', String(created[0]?.id ?? 0), { count, totalCost })
          return {
            codes: clone(created),
            total_deducted: totalCost,
            funding_source: funding,
            remaining_owner_balance: ownerUser.balance,
            remaining_available_commission: s.available_commission,
          }
        }
      }
      const revokeRedeem = path.match(/^\/api\/v1\/subsite-admin\/redeem-codes\/(\d+)\/revoke$/)
      if (method === 'POST' && revokeRedeem) {
        const code = redeemCodes.find((c) => c.id === Number(revokeRedeem[1]))
        if (!code || code.status !== 'unused') throw new PreviewError(404, '未找到可作废兑换码')
        code.status = 'revoked'
        ownerUser.balance = Number((ownerUser.balance + code.value).toFixed(4))
        return { message: 'revoked', refunded_amount: code.value }
      }
      if (method === 'POST' && path === '/api/v1/subsite-admin/balance-transfers') {
        const userId = Number(body.user_id)
        const amount = Number(body.amount)
        const target = downstreamUsers.find((u) => u.id === userId)
        if (!target) throw new PreviewError(404, '下级用户不存在')
        if (!Number.isFinite(amount) || amount <= 0) throw new PreviewError(422, '划转金额无效')
        if (body.funding_source === 'commission') {
          if (s.available_commission < amount) throw new PreviewError(422, '可划转分润不足')
          s.available_commission = Number((s.available_commission - amount).toFixed(4))
        } else {
          if (ownerUser.balance < amount) throw new PreviewError(422, '站长余额不足')
          ownerUser.balance = Number((ownerUser.balance - amount).toFixed(4))
        }
        target.balance = Number((target.balance + amount).toFixed(4))
        recordAudit(s.id, 'subsite.balance.transfer', 'user', String(userId), { amount })
        return {
          transfer_id: nextId++,
          user_id: userId,
          amount,
          user_balance_after: target.balance,
          owner_balance_after: ownerUser.balance,
          available_commission_after: s.available_commission,
        }
      }
      if (path === '/api/v1/subsite-admin/tickets') {
        if (method === 'GET') {
          const status = query.get('status') || ''
          const search = (query.get('search') || '').trim().toLowerCase()
          const filtered = tickets.filter((tk) => {
            if (status && tk.status !== status) return false
            if (search) {
              const haystack = `${tk.id} ${tk.subject} ${tk.user_email || ''}`.toLowerCase()
              if (!haystack.includes(search)) return false
            }
            return true
          })
          return paginate(clone(filtered), query)
        }
        if (method === 'POST') {
          const subject = String(body.subject || '').trim()
          const content = String(body.content || '').trim()
          if (!subject || !content) throw new PreviewError(422, '请填写工单主题与内容')
          const nowIso = new Date().toISOString()
          const id = nextId++
          const created: SubsiteTicketDetail = {
            id,
            user_id: ownerUser.id,
            user_email: ownerUser.email,
            subject,
            status: 'open',
            priority: 'normal',
            unread_count: 0,
            last_reply_at: nowIso,
            created_at: nowIso,
            updated_at: nowIso,
            messages: [
              {
                id: nextId++,
                sender_id: ownerUser.id,
                sender_role: 'subsite_owner',
                sender_name: s.site_name,
                content,
                created_at: nowIso,
              },
            ],
          }
          tickets.unshift(created)
          recordAudit(s.id, 'subsite.ticket.create', 'ticket', String(id), { subject })
          return clone(created)
        }
      }
      const ticketGet = path.match(/^\/api\/v1\/subsite-admin\/tickets\/(\d+)$/)
      if (method === 'GET' && ticketGet) {
        const tk = tickets.find((item) => item.id === Number(ticketGet[1]))
        if (!tk) throw new PreviewError(404, '工单不存在')
        return clone(tk)
      }
      const ticketReply = path.match(/^\/api\/v1\/subsite-admin\/tickets\/(\d+)\/reply$/)
      if (method === 'POST' && ticketReply) {
        const tk = tickets.find((item) => item.id === Number(ticketReply[1]))
        if (!tk) throw new PreviewError(404, '工单不存在')
        const msg = {
          id: nextId++,
          sender_id: ownerUser.id,
          sender_role: 'subsite_owner',
          sender_name: s.site_name,
          content: String(body.content || '').trim(),
          created_at: new Date().toISOString(),
        }
        tk.messages.push(msg)
        tk.updated_at = msg.created_at
        return clone(msg)
      }
      const ticketStatus = path.match(/^\/api\/v1\/subsite-admin\/tickets\/(\d+)\/status$/)
      if (method === 'PUT' && ticketStatus) {
        const tk = tickets.find((item) => item.id === Number(ticketStatus[1]))
        if (!tk) throw new PreviewError(404, '工单不存在')
        tk.status = String(body.status || tk.status)
        tk.updated_at = new Date().toISOString()
        return clone(tk)
      }
      if (method === 'GET' && path === '/api/v1/subsite-admin/audit-logs') {
        return paginate(clone(auditLogs.filter((l) => l.subsite_id === s.id)), query)
      }
      if (method === 'GET' && path === '/api/v1/subsite-admin/security') {
        return toSecurityDTO(s.id)
      }
      if (method === 'PUT' && path === '/api/v1/subsite-admin/security/captcha') {
        const rec = getSecurityRecord(s.id)
        if (rec.admin_disabled_captcha) {
          throw new PreviewError(403, '该安全配置已被平台管理员禁用', 'SUBSITE_SECURITY_ADMIN_DISABLED')
        }
        const nextProv = String(body.captcha_provider || 'disabled').trim().toLowerCase()
        if (!['disabled', 'turnstile', 'tencent', 'aliyun'].includes(nextProv)) {
          throw new PreviewError(400, '验证码配置无效', 'SUBSITE_CAPTCHA_CONFIG_INVALID')
        }
        const prevProv = rec.captcha_provider
        const provChanged = nextProv !== prevProv
        if (nextProv === 'disabled') {
          rec.captcha_provider = 'disabled'
          rec.turnstile_site_key = ''
          rec.turnstile_secret_key = ''
          rec.tencent_app_id = ''
          rec.tencent_app_secret_key = ''
          rec.tencent_cloud_secret_id = ''
          rec.tencent_cloud_secret_key = ''
          rec.aliyun_scene_id = ''
          rec.aliyun_prefix = ''
          rec.aliyun_access_key_id = ''
          rec.aliyun_access_key_secret = ''
        } else if (nextProv === 'turnstile') {
          const siteKey = String(body.turnstile_site_key || '').trim()
          const newSecret = String(body.turnstile_secret_key || '').trim()
          const prevSecret = !provChanged && siteKey === rec.turnstile_site_key ? rec.turnstile_secret_key : ''
          const secret = newSecret || prevSecret
          if (!siteKey || !secret) {
            throw new PreviewError(400, 'Turnstile Site Key 与 Secret Key 不能为空', 'SUBSITE_CAPTCHA_CONFIG_INVALID')
          }
          rec.captcha_provider = 'turnstile'
          rec.turnstile_site_key = siteKey
          rec.turnstile_secret_key = secret
        } else if (nextProv === 'tencent') {
          const appId = String(body.tencent_app_id || '').trim()
          const region = String(body.tencent_region || 'cn').trim() || 'cn'
          const originChanged = provChanged || appId !== rec.tencent_app_id || region !== rec.tencent_region
          const appSecret = String(body.tencent_app_secret_key || '').trim() || (!originChanged ? rec.tencent_app_secret_key : '')
          const cloudId = String(body.tencent_cloud_secret_id || '').trim() || (!originChanged ? rec.tencent_cloud_secret_id : '')
          const cloudKey = String(body.tencent_cloud_secret_key || '').trim() || (!originChanged && cloudId === rec.tencent_cloud_secret_id ? rec.tencent_cloud_secret_key : '')
          if (!appId || !appSecret || !cloudId || !cloudKey) {
            throw new PreviewError(400, '腾讯天御验证码参数不完整', 'SUBSITE_CAPTCHA_CONFIG_INVALID')
          }
          rec.captcha_provider = 'tencent'
          rec.tencent_app_id = appId
          rec.tencent_region = region
          rec.tencent_app_secret_key = appSecret
          rec.tencent_cloud_secret_id = cloudId
          rec.tencent_cloud_secret_key = cloudKey
        } else {
          const sceneId = String(body.aliyun_scene_id || '').trim()
          const prefix = String(body.aliyun_prefix || '').trim()
          const region = String(body.aliyun_region || 'cn').trim() || 'cn'
          const originChanged = provChanged || sceneId !== rec.aliyun_scene_id || region !== rec.aliyun_region
          const ak = String(body.aliyun_access_key_id || '').trim() || (!originChanged ? rec.aliyun_access_key_id : '')
          const sk = String(body.aliyun_access_key_secret || '').trim() || (!originChanged && prefix === rec.aliyun_prefix && ak === rec.aliyun_access_key_id ? rec.aliyun_access_key_secret : '')
          if (!sceneId || !prefix || !ak || !sk) {
            throw new PreviewError(400, '阿里云验证码参数不完整', 'SUBSITE_CAPTCHA_CONFIG_INVALID')
          }
          rec.captcha_provider = 'aliyun'
          rec.aliyun_scene_id = sceneId
          rec.aliyun_prefix = prefix
          rec.aliyun_region = region
          rec.aliyun_access_key_id = ak
          rec.aliyun_access_key_secret = sk
        }
        rec.updated_at = new Date().toISOString()
        recordAudit(s.id, 'subsite.security.captcha.update', 'security_config', String(s.id), {
          captcha_provider: rec.captcha_provider,
        })
        return toSecurityDTO(s.id)
      }
      if (method === 'PUT' && path === '/api/v1/subsite-admin/security/oauth') {
        const rec = getSecurityRecord(s.id)
        if (rec.admin_disabled_oauth) {
          throw new PreviewError(403, '该安全配置已被平台管理员禁用', 'SUBSITE_SECURITY_ADMIN_DISABLED')
        }
        const providersInput = (body.oauth_providers ?? body.providers) as Record<string, Record<string, unknown>> | undefined
        if (!providersInput || typeof providersInput !== 'object' || Object.keys(providersInput).length === 0) {
          throw new PreviewError(400, '第三方登录配置不能为空', 'SUBSITE_OAUTH_CONFIG_INVALID')
        }
        for (const [rawKey, rawVal] of Object.entries(providersInput)) {
          const key = rawKey.trim().toLowerCase()
          if (!['github', 'google', 'linuxdo', 'oidc', 'wechat', 'dingtalk'].includes(key)) {
            throw new PreviewError(400, '不支持的第三方登录类型', 'SUBSITE_OAUTH_CONFIG_INVALID')
          }
          const mode = String(rawVal?.mode || 'inherit_platform').trim().toLowerCase()
          if (!['disabled', 'inherit_platform', 'custom'].includes(mode)) {
            throw new PreviewError(400, '不支持的登录模式', 'SUBSITE_OAUTH_CONFIG_INVALID')
          }
          const prev = rec.oauth[key]
          if (mode !== 'custom') {
            rec.oauth[key] = { mode: mode as 'disabled' | 'inherit_platform' }
            continue
          }
          if (key === 'wechat') {
            const openEnabled = Boolean(rawVal.open_enabled)
            const mpEnabled = Boolean(rawVal.mp_enabled)
            if (!openEnabled && !mpEnabled) {
              throw new PreviewError(400, '微信登录需至少开启一种方式', 'SUBSITE_OAUTH_CONFIG_INVALID')
            }
            const openAppId = openEnabled ? String(rawVal.open_app_id || '').trim() : ''
            const openSecret = openEnabled
              ? (String(rawVal.open_app_secret || '').trim() || (prev?.mode === 'custom' && prev.open_enabled && openAppId === prev.open_app_id ? (prev.open_app_secret || '') : ''))
              : ''
            const mpAppId = mpEnabled ? String(rawVal.mp_app_id || '').trim() : ''
            const mpSecret = mpEnabled
              ? (String(rawVal.mp_app_secret || '').trim() || (prev?.mode === 'custom' && prev.mp_enabled && mpAppId === prev.mp_app_id ? (prev.mp_app_secret || '') : ''))
              : ''
            if ((openEnabled && (!openAppId || !openSecret)) || (mpEnabled && (!mpAppId || !mpSecret))) {
              throw new PreviewError(400, '微信 AppID 与 AppSecret 不能为空', 'SUBSITE_OAUTH_CONFIG_INVALID')
            }
            rec.oauth[key] = {
              mode: 'custom',
              open_enabled: openEnabled,
              open_app_id: openAppId,
              open_app_secret: openSecret,
              mp_enabled: mpEnabled,
              mp_app_id: mpAppId,
              mp_app_secret: mpSecret,
              scopes: String(rawVal.scopes || '').trim(),
            }
          } else {
            const clientId = String(rawVal.client_id || '').trim()
            if (!clientId) {
              throw new PreviewError(400, 'Client ID 不能为空', 'SUBSITE_OAUTH_CONFIG_INVALID')
            }
            const issuerUrl = key === 'oidc' ? String(rawVal.issuer_url || '').trim() : ''
            if (key === 'oidc' && !issuerUrl) {
              throw new PreviewError(400, 'OIDC Issuer URL 不能为空', 'SUBSITE_OAUTH_CONFIG_INVALID')
            }
            const originChanged =
              prev?.mode !== 'custom' ||
              clientId !== (prev?.client_id || '') ||
              (key === 'oidc' && (
                issuerUrl !== (prev?.issuer_url || '') ||
                String(rawVal.discovery_url || '').trim() !== (prev?.discovery_url || '') ||
                String(rawVal.authorize_url || '').trim() !== (prev?.authorize_url || '') ||
                String(rawVal.token_url || '').trim() !== (prev?.token_url || '') ||
                String(rawVal.userinfo_url || '').trim() !== (prev?.userinfo_url || '') ||
                String(rawVal.jwks_url || '').trim() !== (prev?.jwks_url || '')
              ))
            const tokenAuthMethod = String(rawVal.token_auth_method || (key === 'oidc' ? 'client_secret_post' : '')).trim()
            const newSecret = String(rawVal.client_secret || '').trim()
            const secret = newSecret || (!originChanged ? (prev?.client_secret || '') : '')
            if (tokenAuthMethod !== 'none' && !secret) {
              throw new PreviewError(400, 'Client Secret 不能为空', 'SUBSITE_OAUTH_CONFIG_INVALID')
            }
            rec.oauth[key] = {
              mode: 'custom',
              client_id: clientId,
              client_secret: secret,
              scopes: String(rawVal.scopes || (key === 'oidc' ? 'openid profile email' : '')).trim(),
              provider_name: key === 'oidc' ? (String(rawVal.provider_name || 'OIDC').trim() || 'OIDC') : undefined,
              issuer_url: issuerUrl || undefined,
              discovery_url: String(rawVal.discovery_url || '').trim() || undefined,
              authorize_url: String(rawVal.authorize_url || '').trim() || undefined,
              token_url: String(rawVal.token_url || '').trim() || undefined,
              userinfo_url: String(rawVal.userinfo_url || '').trim() || undefined,
              jwks_url: String(rawVal.jwks_url || '').trim() || undefined,
              token_auth_method: tokenAuthMethod || undefined,
              use_pkce: rawVal.use_pkce !== undefined ? Boolean(rawVal.use_pkce) : undefined,
              validate_id_token: rawVal.validate_id_token !== undefined ? Boolean(rawVal.validate_id_token) : undefined,
              allowed_signing_algs: String(rawVal.allowed_signing_algs || '').trim() || undefined,
              clock_skew_seconds: rawVal.clock_skew_seconds !== undefined ? Number(rawVal.clock_skew_seconds) : undefined,
              require_email_verified: Boolean(rawVal.require_email_verified),
              corp_restriction_policy: key === 'dingtalk' ? String(rawVal.corp_restriction_policy || 'none') : undefined,
              internal_corp_id: key === 'dingtalk' ? String(rawVal.internal_corp_id || '').trim() : undefined,
            }
          }
        }
        rec.updated_at = new Date().toISOString()
        recordAudit(s.id, 'subsite.security.oauth.update', 'security_config', String(s.id), {})
        return toSecurityDTO(s.id)
      }
      if (method === 'PUT' && path === '/api/v1/subsite-admin/security/smtp') {
        const rec = getSecurityRecord(s.id)
        if (rec.admin_disabled_smtp) {
          throw new PreviewError(403, '该安全配置已被平台管理员禁用', 'SUBSITE_SECURITY_ADMIN_DISABLED')
        }
        const mode = String(body.smtp_mode || 'inherit_platform').trim().toLowerCase()
        if (!['inherit_platform', 'custom', 'disabled'].includes(mode)) {
          throw new PreviewError(400, 'SMTP 模式无效', 'SUBSITE_SMTP_HOST_INVALID')
        }
        if (mode !== 'custom') {
          rec.smtp_mode = mode as 'inherit_platform' | 'disabled'
          rec.smtp_host = ''
          rec.smtp_port = 587
          rec.smtp_username = ''
          rec.smtp_from_email = ''
          rec.smtp_from_name = ''
          rec.smtp_use_tls = true
          rec.smtp_password = ''
        } else {
          const host = String(body.smtp_host || '').trim().toLowerCase()
          const port = Number(body.smtp_port || 0)
          const username = String(body.smtp_username || '').trim()
          const fromEmail = String(body.smtp_from_email || '').trim()
          const fromName = String(body.smtp_from_name || '').trim()
          const useTls = Boolean(body.smtp_use_tls)
          const newPw = String(body.smtp_password || '')
          for (const v of [host, username, fromEmail, fromName, newPw]) {
            if (/[\r\n\0]/.test(v)) {
              throw new PreviewError(400, 'SMTP 字段包含控制字符', 'SMTP_HEADER_INJECTION_REJECTED')
            }
          }
          if (!host || !Number.isInteger(port) || port < 1 || port > 65535 || !fromEmail.includes('@')) {
            throw new PreviewError(400, 'SMTP 主机或端口无效', 'SUBSITE_SMTP_HOST_INVALID')
          }
          if (/^(127\.|10\.|192\.168\.|169\.254\.|localhost$)/i.test(host)) {
            throw new PreviewError(400, 'SMTP 目标地址被安全策略拦截', 'SMTP_TARGET_BLOCKED')
          }
          const originChanged =
            rec.smtp_mode !== 'custom' ||
            host !== rec.smtp_host ||
            port !== rec.smtp_port ||
            username !== rec.smtp_username ||
            useTls !== rec.smtp_use_tls
          const password = newPw.trim() ? newPw : (!originChanged ? rec.smtp_password : '')
          if (!password.trim()) {
            throw new PreviewError(400, '请填写 SMTP 密码', 'SUBSITE_SMTP_PASSWORD_REQUIRED')
          }
          rec.smtp_mode = 'custom'
          rec.smtp_host = host
          rec.smtp_port = port
          rec.smtp_username = username
          rec.smtp_from_email = fromEmail
          rec.smtp_from_name = fromName
          rec.smtp_use_tls = useTls
          rec.smtp_password = password
        }
        rec.updated_at = new Date().toISOString()
        recordAudit(s.id, 'subsite.security.smtp.update', 'security_config', String(s.id), {
          smtp_mode: rec.smtp_mode,
          smtp_host: rec.smtp_host,
        })
        return toSecurityDTO(s.id)
      }
      if (method === 'POST' && path === '/api/v1/subsite-admin/security/smtp/test') {
        const rec = getSecurityRecord(s.id)
        if (rec.admin_disabled_smtp) {
          throw new PreviewError(403, '该安全配置已被平台管理员禁用', 'SUBSITE_SECURITY_ADMIN_DISABLED')
        }
        const host = String(body.smtp_host || '').trim().toLowerCase()
        const port = Number(body.smtp_port || 0)
        const username = String(body.smtp_username || '').trim()
        const fromEmail = String(body.smtp_from_email || '').trim()
        const fromName = String(body.smtp_from_name || '').trim()
        const toEmail = String(body.to_email || '').trim()
        const pw = String(body.smtp_password || '')
        for (const v of [host, username, fromEmail, fromName, toEmail, pw]) {
          if (/[\r\n\0]/.test(v)) {
            throw new PreviewError(400, 'SMTP 字段包含控制字符', 'SMTP_HEADER_INJECTION_REJECTED')
          }
        }
        if (!host || !Number.isInteger(port) || port < 1 || port > 65535 || !fromEmail.includes('@')) {
          throw new PreviewError(400, 'SMTP 主机或端口无效', 'SUBSITE_SMTP_HOST_INVALID')
        }
        if (/^(127\.|10\.|192\.168\.|169\.254\.|localhost$)/i.test(host)) {
          throw new PreviewError(400, 'SMTP 目标地址被安全策略拦截', 'SMTP_TARGET_BLOCKED')
        }
        if (!pw.trim()) {
          const canReuse =
            rec.smtp_mode === 'custom' &&
            host === rec.smtp_host &&
            port === rec.smtp_port &&
            username === rec.smtp_username &&
            rec.smtp_password.trim() !== ''
          if (!canReuse) {
            throw new PreviewError(400, '请填写 SMTP 密码', 'SUBSITE_SMTP_PASSWORD_REQUIRED')
          }
        }
        return { ok: true }
      }

      // ==================== R1: Custom Invite Rebate ====================
      if (method === 'GET' && path === '/api/v1/subsite-admin/affiliate-config') {
        return clone(buildAffiliateConfig(s))
      }
      if (method === 'PUT' && path === '/api/v1/subsite-admin/affiliate-config') {
        if (typeof body.enabled === 'boolean') {
          affiliateEnabled = body.enabled
        }
        if (body.clear_rate_percent) {
          affiliateRatePercent = null
        } else if (body.rate_percent !== undefined) {
          if (body.rate_percent === null) {
            affiliateRatePercent = null
          } else {
            const parsed = Number(body.rate_percent)
            if (!Number.isFinite(parsed) || parsed < 0 || parsed > 100) {
              throw new PreviewError(400, '邀请返利比例须在 0 至 100 之间', 'SUBSITE_INVITE_RATE_INVALID')
            }
            affiliateRatePercent = parsed
          }
        }
        recordAudit(s.id, 'subsite.affiliate_config.update', 'affiliate_config', String(s.id), {
          enabled: affiliateEnabled,
          rate_percent: affiliateRatePercent,
        })
        return clone(buildAffiliateConfig(s))
      }
      if (method === 'GET' && path === '/api/v1/subsite-admin/affiliate-user-rates') {
        const search = (query.get('search') || '').trim().toLowerCase()
        const statusFilter = (query.get('status') || '').trim().toLowerCase()
        const configuredOnly = query.get('configured_only') === 'true'
        const rows: SubsiteAffiliateUserRate[] = downstreamUsers
          .map((u) => {
            const ov = affiliateUserRateOverrides.get(u.id)
            return {
              subsite_id: s.id,
              user_id: u.id,
              email: u.email,
              username: u.username,
              status: u.status,
              rate_percent: ov ? ov.rate_percent : null,
              updated_at: ov ? ov.updated_at : null,
            }
          })
          .filter((item) => {
            if (configuredOnly && item.rate_percent === null) return false
            if (statusFilter && (item.status || '').toLowerCase() !== statusFilter) return false
            if (search) {
              return (
                item.email.toLowerCase().includes(search) ||
                item.username.toLowerCase().includes(search) ||
                String(item.user_id).includes(search)
              )
            }
            return true
          })
        return clone(paginate(rows, query))
      }
      const affUserRateMatch = path.match(/^\/api\/v1\/subsite-admin\/users\/(\d+)\/affiliate-rate$/)
      if (affUserRateMatch) {
        const targetUid = Number(affUserRateMatch[1])
        const targetUser = downstreamUsers.find((u) => u.id === targetUid)
        if (!targetUser) throw new PreviewError(404, '用户不属于本分站', 'SUBSITE_USER_NOT_MEMBER')
        if (method === 'PUT') {
          const parsed = Number(body.rate_percent)
          if (!Number.isFinite(parsed) || parsed < 0 || parsed > 100) {
            throw new PreviewError(400, '邀请返利比例须在 0 至 100 之间', 'SUBSITE_INVITE_RATE_INVALID')
          }
          const updatedAt = new Date().toISOString()
          affiliateUserRateOverrides.set(targetUid, { rate_percent: parsed, updated_at: updatedAt })
          recordAudit(s.id, 'subsite.user.affiliate_rate.set', 'user', String(targetUid), {
            rate_percent: parsed,
          })
          return clone({
            subsite_id: s.id,
            user_id: targetUid,
            email: targetUser.email,
            username: targetUser.username,
            status: targetUser.status,
            rate_percent: parsed,
            updated_at: updatedAt,
          })
        }
        if (method === 'DELETE') {
          affiliateUserRateOverrides.delete(targetUid)
          recordAudit(s.id, 'subsite.user.affiliate_rate.delete', 'user', String(targetUid))
          return { message: 'deleted' }
        }
      }

      // ==================== R2: Owner Self-Operated Accounts & Groups ====================
      if (path === '/api/v1/subsite-admin/self-operated/accounts') {
        if (method === 'GET') {
          const search = (query.get('search') || '').trim().toLowerCase()
          const platform = (query.get('platform') || '').trim().toLowerCase()
          const typeFilter = (query.get('type') || '').trim().toLowerCase()
          const statusFilter = (query.get('status') || '').trim().toLowerCase()
          const filtered = selfOperatedAccounts.filter((acc) => {
            if (platform && acc.platform.toLowerCase() !== platform) return false
            if (typeFilter && acc.type.toLowerCase() !== typeFilter) return false
            if (statusFilter && acc.status.toLowerCase() !== statusFilter) return false
            if (search && !acc.name.toLowerCase().includes(search)) return false
            return true
          })
          return clone(paginate(filtered, query))
        }
        if (method === 'POST') {
          const name = String(body.name || '').trim()
          const platform = String(body.platform || '').trim().toLowerCase()
          const accType = String(body.type || '').trim().toLowerCase()
          if (!name) throw new PreviewError(400, '请输入账号名称', 'SELF_OPERATED_ACCOUNT_NAME_REQUIRED')
          if (!platform || platform === 'composite') {
            throw new PreviewError(400, '不支持的自营平台', 'SELF_OPERATED_GROUP_PLATFORM_INVALID')
          }
          const rawBaseUrl = String((body.credentials as Record<string, unknown> | undefined)?.base_url || '')
          if (rawBaseUrl && /127\.0\.0\.1|localhost|169\.254\./i.test(rawBaseUrl)) {
            throw new PreviewError(400, '上游地址被安全策略拦截', 'SUBSITE_ACCOUNT_SSRF_REJECTED')
          }
          const createdAt = new Date().toISOString()
          const item: SubsiteSelfOperatedAccount = {
            id: nextId++,
            name,
            notes: typeof body.notes === 'string' ? body.notes : null,
            platform,
            type: accType || 'apikey',
            credentials: rawBaseUrl ? { base_url: rawBaseUrl } : {},
            credentials_status: { configured: true },
            concurrency: Number(body.concurrency || 10),
            priority: Number(body.priority ?? 50),
            rate_multiplier: body.rate_multiplier ? Number(body.rate_multiplier) : 1,
            status: 'active',
            schedulable: true,
            group_ids: Array.isArray(body.group_ids) ? body.group_ids.map(Number) : [],
            created_at: createdAt,
            updated_at: createdAt,
          }
          selfOperatedAccounts.unshift(item)
          syncSelfOperatedGroupCounts()
          recordAudit(s.id, 'subsite.self_operated_account.create', 'self_operated_account', String(item.id), {
            name: item.name,
            platform: item.platform,
          })
          return clone(item)
        }
      }
      const selfAccStatusMatch = path.match(/^\/api\/v1\/subsite-admin\/self-operated\/accounts\/(\d+)\/status$/)
      if (method === 'PATCH' && selfAccStatusMatch) {
        const acc = selfOperatedAccounts.find((a) => a.id === Number(selfAccStatusMatch[1]))
        if (!acc) throw new PreviewError(404, '自营账号不存在', 'SUBSITE_SELF_OPERATED_ISOLATION')
        if (body.status === 'active' || body.status === 'disabled') acc.status = body.status
        if (typeof body.schedulable === 'boolean') acc.schedulable = body.schedulable
        acc.updated_at = new Date().toISOString()
        syncSelfOperatedGroupCounts()
        recordAudit(s.id, 'subsite.self_operated_account.status.update', 'self_operated_account', String(acc.id), {
          status: acc.status,
          schedulable: acc.schedulable,
        })
        return clone(acc)
      }
      const selfAccMatch = path.match(/^\/api\/v1\/subsite-admin\/self-operated\/accounts\/(\d+)$/)
      if (selfAccMatch) {
        const accId = Number(selfAccMatch[1])
        const idx = selfOperatedAccounts.findIndex((a) => a.id === accId)
        if (idx < 0) throw new PreviewError(404, '自营账号不存在', 'SUBSITE_SELF_OPERATED_ISOLATION')
        if (method === 'GET') return clone(selfOperatedAccounts[idx])
        if (method === 'PUT') {
          const acc = selfOperatedAccounts[idx]
          if (typeof body.name === 'string' && body.name.trim()) acc.name = body.name.trim()
          if (typeof body.type === 'string' && body.type.trim()) acc.type = body.type.trim()
          if (typeof body.notes === 'string' || body.notes === null) acc.notes = body.notes
          if (typeof body.concurrency === 'number') acc.concurrency = body.concurrency
          if (typeof body.priority === 'number') acc.priority = body.priority
          if (typeof body.rate_multiplier === 'number') acc.rate_multiplier = body.rate_multiplier
          if (typeof body.schedulable === 'boolean') acc.schedulable = body.schedulable
          if (body.status === 'active' || body.status === 'disabled') acc.status = body.status
          const nextBaseUrl = (body.credentials as Record<string, unknown> | undefined)?.base_url
          if (typeof nextBaseUrl === 'string' && nextBaseUrl.trim()) {
            if (/127\.0\.0\.1|localhost|169\.254\./i.test(nextBaseUrl)) {
              throw new PreviewError(400, '上游地址被安全策略拦截', 'SUBSITE_ACCOUNT_SSRF_REJECTED')
            }
            acc.credentials = { ...(acc.credentials || {}), base_url: nextBaseUrl.trim() }
          }
          acc.updated_at = new Date().toISOString()
          syncSelfOperatedGroupCounts()
          recordAudit(s.id, 'subsite.self_operated_account.update', 'self_operated_account', String(acc.id))
          return clone(acc)
        }
        if (method === 'DELETE') {
          const [removed] = selfOperatedAccounts.splice(idx, 1)
          syncSelfOperatedGroupCounts()
          recordAudit(s.id, 'subsite.self_operated_account.delete', 'self_operated_account', String(removed.id))
          return { message: 'deleted' }
        }
      }

      if (path === '/api/v1/subsite-admin/self-operated/groups') {
        if (method === 'GET') {
          syncSelfOperatedGroupCounts()
          const search = (query.get('search') || '').trim().toLowerCase()
          const platform = (query.get('platform') || '').trim().toLowerCase()
          const statusFilter = (query.get('status') || '').trim().toLowerCase()
          const filtered = selfOperatedGroups.filter((grp) => {
            if (platform && grp.platform.toLowerCase() !== platform) return false
            if (statusFilter && grp.status.toLowerCase() !== statusFilter) return false
            if (search && !grp.name.toLowerCase().includes(search)) return false
            return true
          })
          return clone(paginate(filtered, query))
        }
        if (method === 'POST') {
          const name = String(body.name || '').trim()
          const platform = String(body.platform || '').trim().toLowerCase()
          const fundingMode: SubsiteSelfOperatedFundingMode =
            body.self_operated_funding_mode === 'balance_only' ? 'balance_only' : 'bonus_only'
          if (!name) throw new PreviewError(400, '请输入分组名称', 'SELF_OPERATED_GROUP_NAME_REQUIRED')
          if (!platform || platform === 'composite') {
            throw new PreviewError(400, '不支持的自营平台', 'SELF_OPERATED_GROUP_PLATFORM_INVALID')
          }
          const createdAt = new Date().toISOString()
          const grp: SubsiteSelfOperatedGroup = {
            id: nextId++,
            name,
            description: typeof body.description === 'string' ? body.description : null,
            platform,
            rate_multiplier: Number(body.rate_multiplier || 1),
            is_exclusive: Boolean(body.is_exclusive),
            status: 'active',
            self_operated_funding_mode: fundingMode,
            daily_limit_usd: typeof body.daily_limit_usd === 'number' ? body.daily_limit_usd : null,
            weekly_limit_usd: typeof body.weekly_limit_usd === 'number' ? body.weekly_limit_usd : null,
            monthly_limit_usd: typeof body.monthly_limit_usd === 'number' ? body.monthly_limit_usd : null,
            account_count: 0,
            active_account_count: 0,
            subsite_id: s.id,
            is_self_operated: true,
            created_at: createdAt,
            updated_at: createdAt,
          }
          selfOperatedGroups.unshift(grp)
          syncSelfOperatedGroupCounts()
          recordAudit(s.id, 'subsite.self_operated_group.create', 'self_operated_group', String(grp.id), {
            name: grp.name,
            funding_mode: grp.self_operated_funding_mode,
          })
          return clone(grp)
        }
      }
      const selfGrpStatusMatch = path.match(/^\/api\/v1\/subsite-admin\/self-operated\/groups\/(\d+)\/status$/)
      if (method === 'PATCH' && selfGrpStatusMatch) {
        const grp = selfOperatedGroups.find((g) => g.id === Number(selfGrpStatusMatch[1]))
        if (!grp) throw new PreviewError(404, '自营分组不存在', 'SUBSITE_SELF_OPERATED_ISOLATION')
        grp.status = body.status === 'disabled' ? 'disabled' : 'active'
        grp.updated_at = new Date().toISOString()
        recordAudit(s.id, 'subsite.self_operated_group.status.update', 'self_operated_group', String(grp.id), {
          status: grp.status,
        })
        return clone(grp)
      }
      const selfGrpModeMatch = path.match(/^\/api\/v1\/subsite-admin\/self-operated\/groups\/(\d+)\/funding-mode$/)
      if (method === 'PATCH' && selfGrpModeMatch) {
        const grp = selfOperatedGroups.find((g) => g.id === Number(selfGrpModeMatch[1]))
        if (!grp) throw new PreviewError(404, '自营分组不存在', 'SUBSITE_SELF_OPERATED_ISOLATION')
        if (body.self_operated_funding_mode !== 'bonus_only' && body.self_operated_funding_mode !== 'balance_only') {
          throw new PreviewError(400, '资金扣费模式无效', 'SUBSITE_FUNDING_MODE_INVALID')
        }
        grp.self_operated_funding_mode = body.self_operated_funding_mode
        grp.updated_at = new Date().toISOString()
        recordAudit(s.id, 'subsite.self_operated_group.funding_mode.update', 'self_operated_group', String(grp.id), {
          funding_mode: grp.self_operated_funding_mode,
        })
        return clone(grp)
      }
      const selfGrpBindMatch = path.match(/^\/api\/v1\/subsite-admin\/self-operated\/groups\/(\d+)\/accounts$/)
      if (method === 'PUT' && selfGrpBindMatch) {
        const grp = selfOperatedGroups.find((g) => g.id === Number(selfGrpBindMatch[1]))
        if (!grp) throw new PreviewError(404, '自营分组不存在', 'SUBSITE_SELF_OPERATED_ISOLATION')
        const accountIds = Array.isArray(body.account_ids) ? body.account_ids.map(Number) : []
        const selected = new Set(accountIds)
        for (const acc of selfOperatedAccounts) {
          const existing = new Set(acc.group_ids || [])
          if (selected.has(acc.id)) {
            if (acc.platform !== grp.platform) {
              throw new PreviewError(400, '仅可绑定同平台自营账号', 'SUBSITE_SELF_OPERATED_ISOLATION')
            }
            existing.add(grp.id)
          } else {
            existing.delete(grp.id)
          }
          acc.group_ids = [...existing]
        }
        syncSelfOperatedGroupCounts()
        recordAudit(s.id, 'subsite.self_operated_group.accounts.bind', 'self_operated_group', String(grp.id), {
          account_ids: accountIds,
        })
        return { group_id: grp.id, account_ids: accountIds }
      }
      const selfGrpMatch = path.match(/^\/api\/v1\/subsite-admin\/self-operated\/groups\/(\d+)$/)
      if (selfGrpMatch) {
        const grpId = Number(selfGrpMatch[1])
        const idx = selfOperatedGroups.findIndex((g) => g.id === grpId)
        if (idx < 0) throw new PreviewError(404, '自营分组不存在', 'SUBSITE_SELF_OPERATED_ISOLATION')
        if (method === 'GET') return clone(selfOperatedGroups[idx])
        if (method === 'PUT') {
          const grp = selfOperatedGroups[idx]
          if (typeof body.name === 'string' && body.name.trim()) grp.name = body.name.trim()
          if (typeof body.description === 'string' || body.description === null) grp.description = body.description
          if (typeof body.rate_multiplier === 'number' && body.rate_multiplier > 0) grp.rate_multiplier = body.rate_multiplier
          if (typeof body.is_exclusive === 'boolean') grp.is_exclusive = body.is_exclusive
          if (body.self_operated_funding_mode === 'bonus_only' || body.self_operated_funding_mode === 'balance_only') {
            grp.self_operated_funding_mode = body.self_operated_funding_mode
          }
          if (body.daily_limit_usd !== undefined) grp.daily_limit_usd = body.daily_limit_usd as number | null
          if (body.weekly_limit_usd !== undefined) grp.weekly_limit_usd = body.weekly_limit_usd as number | null
          if (body.monthly_limit_usd !== undefined) grp.monthly_limit_usd = body.monthly_limit_usd as number | null
          grp.updated_at = new Date().toISOString()
          recordAudit(s.id, 'subsite.self_operated_group.update', 'self_operated_group', String(grp.id))
          return clone(grp)
        }
        if (method === 'DELETE') {
          const [removed] = selfOperatedGroups.splice(idx, 1)
          for (const acc of selfOperatedAccounts) {
            acc.group_ids = (acc.group_ids || []).filter((id) => id !== removed.id)
          }
          recordAudit(s.id, 'subsite.self_operated_group.delete', 'self_operated_group', String(removed.id))
          return { message: 'deleted' }
        }
      }

      // ==================== R3: Owner Zero-Cost Bonus Redeem Codes ====================
      if (path === '/api/v1/subsite-admin/bonus-redeem-codes') {
        if (method === 'GET') {
          const search = (query.get('search') || '').trim().toLowerCase()
          const statusFilter = (query.get('status') || '').trim().toLowerCase()
          const filtered = bonusRedeemCodes
            .filter((item) => {
              if (statusFilter && item.status.toLowerCase() !== statusFilter) return false
              if (search) {
                return (
                  item.code_prefix.toLowerCase().includes(search) ||
                  item.full_code.toLowerCase().includes(search) ||
                  (item.notes || '').toLowerCase().includes(search)
                )
              }
              return true
            })
            .map(({ full_code: _hidden, ...pub }) => pub)
          return clone(paginate(filtered, query))
        }
        if (method === 'POST') {
          const value = Number(body.value)
          const count = Number(body.count)
          if (!Number.isFinite(value) || value <= 0 || !Number.isInteger(count) || count < 1 || count > 100) {
            throw new PreviewError(400, '请输入有效的赠金面额和数量')
          }
          const createdCodes: string[] = []
          const createdAt = new Date().toISOString()
          for (let i = 0; i < count; i++) {
            const id = nextId++
            const fullCode = `BONUS-DEMO-${id}`
            createdCodes.push(fullCode)
            bonusRedeemCodes.unshift({
              id,
              code_prefix: `BONUS-DEMO-${id}`,
              full_code: fullCode,
              code: fullCode,
              value,
              status: 'unused',
              notes: typeof body.notes === 'string' && body.notes.trim() ? body.notes.trim() : null,
              expires_at: typeof body.expires_at === 'string' ? body.expires_at : at(30 * DAY),
              used_by: null,
              used_by_email: null,
              used_at: null,
              created_at: createdAt,
            })
          }
          recordAudit(s.id, 'subsite.bonus_redeem_codes.create', 'bonus_redeem_code', String(count), {
            value,
            count,
          })
          return { codes: createdCodes, count, value }
        }
      }
      const bonusRevokeMatch = path.match(/^\/api\/v1\/subsite-admin\/bonus-redeem-codes\/(\d+)\/revoke$/)
      if (method === 'POST' && bonusRevokeMatch) {
        const item = bonusRedeemCodes.find((c) => c.id === Number(bonusRevokeMatch[1]))
        if (!item) throw new PreviewError(404, '赠金码不存在')
        if (item.status !== 'unused') throw new PreviewError(409, '仅可作废未核销的赠金码')
        item.status = 'revoked'
        recordAudit(s.id, 'subsite.bonus_redeem_code.revoke', 'bonus_redeem_code', String(item.id))
        return { message: 'revoked' }
      }
    }

    // ==================== User Subsite Bonus Summary ====================
    if (method === 'GET' && path === '/api/v1/user/subsite-bonus') {
      const summary: SubsiteBonusWalletSummary = {
        subsite_id: Number(ownerUser.subsite_id || ownerUser.owned_subsite_id || 101),
        balance: Number(ownerUser.subsite_bonus_balance || 0),
        total_redeemed: bonusLedger.filter((e) => e.amount > 0).reduce((sum, e) => sum + e.amount, 0),
        total_consumed: bonusLedger.filter((e) => e.amount < 0).reduce((sum, e) => sum + Math.abs(e.amount), 0),
        ledger: paginate(bonusLedger, query),
      }
      return clone(summary)
    }

    // ==================== Super-Admin Subsites (`/api/v1/admin/subsites*`) ====================
    if (path.startsWith('/api/v1/admin/subsites')) {
      if (path === '/api/v1/admin/subsites/config') {
        if (method === 'GET') {
          return buildAdminConfig()
        }
        if (method === 'PUT') {
          const hasCname = 'cname_target' in body
          const hasSelfApplyEnabled = 'self_apply_enabled' in body
          const hasAutoApprove = 'auto_approve' in body
          const hasMinRecharged = 'min_total_recharged' in body
          const hasBalanceFee = 'balance_fee' in body
          if (!hasCname && !hasSelfApplyEnabled && !hasAutoApprove && !hasMinRecharged && !hasBalanceFee) {
            throw new PreviewError(400, '至少需要提供一个配置字段', 'INVALID_REQUEST')
          }
          if (hasCname) {
            const raw = typeof body.cname_target === 'string' ? body.cname_target.trim() : ''
            if (!raw) {
              dbCnameTarget = ''
            } else {
              const normalized = normalizeAndValidateSubsiteDomain(raw)
              if (!normalized) {
                throw new PreviewError(400, '请输入合法的 CNAME 目标域名')
              }
              dbCnameTarget = normalized
            }
          }
          if (hasSelfApplyEnabled) {
            selfApplyEnabled = Boolean(body.self_apply_enabled)
          }
          if (hasAutoApprove) {
            autoApprove = Boolean(body.auto_approve)
          }
          if (hasMinRecharged) {
            const v = Number(body.min_total_recharged)
            if (!Number.isFinite(v) || v < 0 || v > 1e9) {
              throw new PreviewError(400, '累充门槛数值无效', 'INVALID_MIN_TOTAL_RECHARGED')
            }
            minTotalRecharged = v
          }
          if (hasBalanceFee) {
            const v = Number(body.balance_fee)
            if (!Number.isFinite(v) || v < 0 || v > 1e9) {
              throw new PreviewError(400, '余额开通费数值无效', 'INVALID_BALANCE_FEE')
            }
            balanceFee = v
          }
          return buildAdminConfig()
        }
      }
      if (method === 'GET' && path === '/api/v1/admin/subsites/applications') {
        const status = query.get('status') || ''
        const search = (query.get('search') || '').trim().toLowerCase()
        const filtered = applications.filter((app) => {
          if (status && app.status !== status) return false
          if (search) {
            const haystack = `${app.id} ${app.user_id} ${app.user_email || ''} ${app.user_username || ''} ${app.site_name} ${app.apply_reason}`.toLowerCase()
            if (!haystack.includes(search)) return false
          }
          return true
        })
        return paginate(clone(filtered), query)
      }
      const approveAppPath = path.match(/^\/api\/v1\/admin\/subsites\/applications\/(\d+)\/approve$/)
      if (method === 'POST' && approveAppPath) {
        const app = applications.find((item) => item.id === Number(approveAppPath[1]))
        if (!app) throw new PreviewError(404, '申请记录不存在', 'SUBSITE_APPLICATION_NOT_FOUND')
        if (app.status !== 'pending') throw new PreviewError(409, '该申请已处理', 'SUBSITE_APPLICATION_NOT_PENDING')
        if (subsites.some((s) => s.owner_user_id === app.user_id)) {
          throw new PreviewError(409, '用户已拥有分站', 'SUBSITE_ALREADY_EXISTS')
        }
        const nowIso = new Date().toISOString()
        const subId = nextId++
        const created: AdminSubsiteItem = {
          id: subId,
          owner_user_id: app.user_id,
          owner_email: app.user_email,
          owner_username: app.user_username,
          status: 'active',
          site_name: app.site_name,
          rebate_mode: 'hybrid',
          max_markup_ratio: 3,
          commission_freeze_days: 7,
          auto_approve_domains: true,
          domains: [],
          downstream_users_count: 0,
          available_commission: 0,
          frozen_commission: 0,
          total_earned: 0,
          debt_balance: 0,
          created_at: nowIso,
          updated_at: nowIso,
        }
        subsites.unshift(created)
        app.status = 'approved'
        app.subsite_id = subId
        app.reviewed_by = 1
        app.reviewed_at = nowIso
        app.review_note = typeof body.note === 'string' ? body.note.trim() : ''
        app.updated_at = nowIso
        recordAudit(subId, 'admin.subsite_application.approve', 'subsite_application', String(app.id), {
          site_name: app.site_name,
          user_id: app.user_id,
        })
        return {
          application: clone(app),
          subsite: serializeAdminSubsite(created),
        }
      }
      const rejectOrCloseAppPath = path.match(/^\/api\/v1\/admin\/subsites\/applications\/(\d+)\/(reject|close)$/)
      if (method === 'POST' && rejectOrCloseAppPath) {
        const app = applications.find((item) => item.id === Number(rejectOrCloseAppPath[1]))
        if (!app) throw new PreviewError(404, '申请记录不存在', 'SUBSITE_APPLICATION_NOT_FOUND')
        if (app.status !== 'pending') throw new PreviewError(409, '该申请已处理', 'SUBSITE_APPLICATION_NOT_PENDING')
        const reason = typeof body.reason === 'string' ? body.reason.trim() : ''
        if (!reason) throw new PreviewError(400, '请填写原因', 'REJECT_REASON_REQUIRED')
        const nowIso = new Date().toISOString()
        app.status = rejectOrCloseAppPath[2] === 'reject' ? 'rejected' : 'closed'
        app.reviewed_by = 1
        app.reviewed_at = nowIso
        app.review_note = reason
        app.updated_at = nowIso
        if (app.fee_amount > 0 && !app.fee_refunded_at) {
          app.fee_refunded_at = nowIso
          app.refund_ref_id = `subsite-app-refund:${app.id}`
          if (app.user_id === ownerUser.id) {
            ownerUser.balance = Number((ownerUser.balance + app.fee_amount).toFixed(4))
          }
        }
        return clone(app)
      }
      if (path === '/api/v1/admin/subsites') {
        if (method === 'GET') {
          const status = query.get('status') || ''
          const search = (query.get('search') || '').trim().toLowerCase()
          const awaitingOnly = query.get('awaiting_domains') === 'true' || query.get('awaiting_domains') === '1'
          const filtered = subsites.filter((item) => {
            if (status && item.status !== status) return false
            if (awaitingOnly && !item.domains.some((d) => d.status === 'dns_verified')) return false
            if (search) {
              const haystack = `${item.id} ${item.site_name} ${item.owner_email || ''} ${item.domains.map((d) => d.domain).join(' ')}`.toLowerCase()
              if (!haystack.includes(search)) return false
            }
            return true
          })
          return paginate(filtered.map(serializeAdminSubsite), query)
        }
        if (method === 'POST') {
          const id = nextId++
          const domainStr = typeof body.initial_domain === 'string' ? body.initial_domain.trim().toLowerCase() : ''
          const created: AdminSubsiteItem = {
            id,
            owner_user_id: Number(body.owner_user_id),
            owner_email: `owner-${body.owner_user_id}@example.test`,
            owner_username: `Partner #${body.owner_user_id}`,
            status: 'active',
            site_name: String(body.site_name || `Subsite ${id}`).trim(),
            rebate_mode: body.rebate_mode === 'spread_only' ? 'spread_only' : 'hybrid',
            max_markup_ratio: Number(body.max_markup_ratio || 3),
            commission_freeze_days: Number(body.commission_freeze_days ?? 7),
            auto_approve_domains: true,
            domains: domainStr
              ? [
                  {
                    id: nextId++,
                    subsite_id: id,
                    domain: domainStr,
                    verify_token: `verify-demo-${id}`,
                    txt_record_host: `_kedaya-verify.${domainStr}`,
                    cname_target: effectiveCnameTarget(),
                    dns_verified_at: null,
                    cert_status: 'pending_dns',
                    is_primary: true,
                    status: 'pending',
                    created_at: new Date().toISOString(),
                    updated_at: new Date().toISOString(),
                  },
                ]
              : [],
            downstream_users_count: 0,
            available_commission: 0,
            frozen_commission: 0,
            total_earned: 0,
            debt_balance: 0,
            created_at: new Date().toISOString(),
            updated_at: new Date().toISOString(),
          }
          subsites.unshift(created)
          return serializeAdminSubsite(created)
        }
      }
      if (method === 'GET' && path === '/api/v1/admin/subsites/distributable-groups') {
        return { items: clone(distributableGroups) }
      }
      if (method === 'PUT' && path === '/api/v1/admin/subsites/distributable-groups/batch') {
        const items = Array.isArray(body.items) ? (body.items as Array<Record<string, unknown>>) : []
        if (!items.length) throw new PreviewError(400, '批量更新列表不能为空')
        const seen = new Set<number>()
        const validated: Array<{ target: AdminDistributableGroup; dist: boolean; minRate: number | null }> = []
        for (const row of items) {
          const gid = Number(row.group_id)
          if (seen.has(gid)) throw new PreviewError(400, '存在重复分组 ID')
          seen.add(gid)
          const target = distributableGroups.find((g) => g.group_id === gid)
          if (!target) throw new PreviewError(404, '分组不存在')
          const minRate = row.subsite_min_rate_multiplier == null ? null : Number(row.subsite_min_rate_multiplier)
          if (minRate != null && (!Number.isFinite(minRate) || minRate <= 0)) {
            throw new PreviewError(400, '底价倍率须大于 0')
          }
          validated.push({ target, dist: Boolean(row.subsite_distributable), minRate })
        }
        for (const { target, dist, minRate } of validated) {
          target.subsite_distributable = dist
          target.subsite_min_rate_multiplier = minRate
          target.effective_floor_rate = minRate ?? target.rate_multiplier
        }
        return { items: clone(distributableGroups), updated_count: validated.length }
      }
      const distGroup = path.match(/^\/api\/v1\/admin\/subsites\/distributable-groups\/(\d+)$/)
      if (method === 'PUT' && distGroup) {
        const target = distributableGroups.find((g) => g.group_id === Number(distGroup[1]))
        if (!target) throw new PreviewError(404, '分组不存在')
        target.subsite_distributable = Boolean(body.subsite_distributable)
        target.subsite_min_rate_multiplier =
          body.subsite_min_rate_multiplier == null ? null : Number(body.subsite_min_rate_multiplier)
        target.effective_floor_rate = target.subsite_min_rate_multiplier ?? target.rate_multiplier
        return clone(target)
      }
      if (method === 'GET' && path === '/api/v1/admin/subsites/ledger') {
        const subsiteId = Number(query.get('subsite_id') || 0)
        const status = query.get('status') || ''
        const search = (query.get('search') || '').trim().toLowerCase()
        const filtered = ledger.filter((row) => {
          if (subsiteId && row.subsite_id !== subsiteId) return false
          if (status && row.status !== status) return false
          if (search) {
            const haystack = `${row.source_ref_id} ${row.subsite_name || ''} ${row.user_email || ''} ${row.user_id}`.toLowerCase()
            if (!haystack.includes(search)) return false
          }
          return true
        })
        return paginate(clone(filtered), query)
      }
      if (method === 'GET' && path === '/api/v1/admin/subsites/audit-logs') {
        const subsiteId = Number(query.get('subsite_id') || 0)
        const action = (query.get('action') || '').trim().toLowerCase()
        const search = (query.get('search') || '').trim().toLowerCase()
        const filtered = auditLogs.filter((row) => {
          if (subsiteId && row.subsite_id !== subsiteId) return false
          if (action && !row.action.toLowerCase().includes(action)) return false
          if (search) {
            const haystack = `${row.action} ${row.subsite_name || ''} ${row.actor_email || ''} ${row.target_type}#${row.target_id} ${row.ip || ''}`.toLowerCase()
            if (!haystack.includes(search)) return false
          }
          return true
        })
        return paginate(clone(filtered), query)
      }
      const getById = path.match(/^\/api\/v1\/admin\/subsites\/(\d+)$/)
      if (method === 'GET' && getById) {
        const item = subsites.find((s) => s.id === Number(getById[1]))
        if (!item) throw new PreviewError(404, '分站不存在')
        return serializeAdminSubsite(item)
      }
      const statusAction = path.match(/^\/api\/v1\/admin\/subsites\/(\d+)\/(approve|suspend|resume|close)$/)
      if (method === 'POST' && statusAction) {
        const item = subsites.find((s) => s.id === Number(statusAction[1]))
        if (!item) throw new PreviewError(404, '分站不存在')
        const op = statusAction[2]
        if (op === 'approve' || op === 'resume') item.status = 'active'
        else if (op === 'suspend') item.status = 'suspended'
        else if (op === 'close') item.status = 'closed'
        item.updated_at = new Date().toISOString()
        recordAudit(item.id, `admin.subsite.${op}`, 'subsite', String(item.id))
        return serializeAdminSubsite(item)
      }
      const policyPath = path.match(/^\/api\/v1\/admin\/subsites\/(\d+)\/policy$/)
      if (method === 'PUT' && policyPath) {
        const item = subsites.find((s) => s.id === Number(policyPath[1]))
        if (!item) throw new PreviewError(404, '分站不存在')
        if (typeof body.site_name === 'string') {
          const trimmed = body.site_name.trim()
          if (!trimmed) throw new PreviewError(400, '分站名称不能为空')
          item.site_name = trimmed
        }
        item.rebate_mode = body.rebate_mode === 'hybrid' ? 'hybrid' : 'spread_only'
        item.max_markup_ratio = Number(body.max_markup_ratio || item.max_markup_ratio)
        item.commission_freeze_days = Number(body.commission_freeze_days ?? item.commission_freeze_days)
        item.auto_approve_domains = Boolean(body.auto_approve_domains)
        item.updated_at = new Date().toISOString()
        return serializeAdminSubsite(item)
      }
      const domAction = path.match(/^\/api\/v1\/admin\/subsites\/(\d+)\/domains\/(\d+)\/(activate|disable)$/)
      if (method === 'POST' && domAction) {
        const item = subsites.find((s) => s.id === Number(domAction[1]))
        const dom = item?.domains.find((d) => d.id === Number(domAction[2]))
        if (!item || !dom) throw new PreviewError(404, '域名不存在')
        if (domAction[3] === 'activate') {
          if (!dom.dns_verified_at) {
            throw new PreviewError(400, '请先完成域名 TXT 归属核验后再启用')
          }
          dom.status = 'active'
          dom.cert_status = 'pending_cert'
          if (!item.domains.some((d) => d.id !== dom.id && d.is_primary && d.status === 'active')) {
            dom.is_primary = true
          }
        } else {
          dom.status = 'disabled'
        }
        dom.updated_at = new Date().toISOString()
        return clone(dom)
      }
      const domDelete = path.match(/^\/api\/v1\/admin\/subsites\/(\d+)\/domains\/(\d+)$/)
      if (method === 'DELETE' && domDelete) {
        const item = subsites.find((s) => s.id === Number(domDelete[1]))
        if (!item) throw new PreviewError(404, '分站不存在')
        const idx = item.domains.findIndex((d) => d.id === Number(domDelete[2]))
        if (idx < 0) throw new PreviewError(404, '域名不存在')
        item.domains.splice(idx, 1)
        return { message: 'deleted' }
      }
      const secGet = path.match(/^\/api\/v1\/admin\/subsites\/(\d+)\/security$/)
      if (method === 'GET' && secGet) {
        const item = subsites.find((s) => s.id === Number(secGet[1]))
        if (!item) throw new PreviewError(404, '分站不存在', 'SUBSITE_NOT_FOUND')
        return toSecurityDTO(item.id)
      }
      const secReset = path.match(/^\/api\/v1\/admin\/subsites\/(\d+)\/security\/reset$/)
      if (method === 'POST' && secReset) {
        const item = subsites.find((s) => s.id === Number(secReset[1]))
        if (!item) throw new PreviewError(404, '分站不存在', 'SUBSITE_NOT_FOUND')
        const scope = String(body.scope || '').trim().toLowerCase()
        const mode = String(body.mode || '').trim().toLowerCase()
        const reason = String(body.reason || '').trim()
        if (!['all', 'captcha', 'oauth', 'smtp'].includes(scope) || !['reset', 'disable'].includes(mode)) {
          throw new PreviewError(400, '安全操作范围或模式无效', 'SUBSITE_SECURITY_INVALID_SCOPE')
        }
        if (!reason) {
          throw new PreviewError(400, '请填写处置原因', 'SUBSITE_SECURITY_REASON_REQUIRED')
        }
        const rec = getSecurityRecord(item.id)
        const isDisable = mode === 'disable'
        if (scope === 'all' || scope === 'captcha') {
          rec.captcha_provider = 'disabled'
          rec.turnstile_site_key = ''
          rec.turnstile_secret_key = ''
          rec.tencent_app_id = ''
          rec.tencent_app_secret_key = ''
          rec.tencent_cloud_secret_id = ''
          rec.tencent_cloud_secret_key = ''
          rec.aliyun_scene_id = ''
          rec.aliyun_prefix = ''
          rec.aliyun_access_key_id = ''
          rec.aliyun_access_key_secret = ''
          rec.admin_disabled_captcha = isDisable
        }
        if (scope === 'all' || scope === 'oauth') {
          for (const k of ['github', 'google', 'linuxdo', 'oidc', 'wechat', 'dingtalk']) {
            rec.oauth[k] = { mode: isDisable ? 'disabled' : 'inherit_platform' }
          }
          rec.admin_disabled_oauth = isDisable
        }
        if (scope === 'all' || scope === 'smtp') {
          rec.smtp_mode = 'inherit_platform'
          rec.smtp_host = ''
          rec.smtp_port = 587
          rec.smtp_username = ''
          rec.smtp_from_email = ''
          rec.smtp_from_name = ''
          rec.smtp_use_tls = true
          rec.smtp_password = ''
          rec.admin_disabled_smtp = isDisable
        }
        rec.admin_reset_reason = reason
        rec.admin_updated_by = 1
        rec.updated_at = new Date().toISOString()
        recordAudit(item.id, `admin.subsite.security.${mode}`, 'security_config', String(item.id), {
          scope,
          mode,
          reason,
        })
        return toSecurityDTO(item.id)
      }

      // ==================== Super-Admin Self-Operated Supervision ====================
      if (method === 'GET' && path === '/api/v1/admin/subsites/self-operated/groups') {
        syncSelfOperatedGroupCounts()
        const subsiteIdFilter = Number(query.get('subsite_id') || 0)
        const platform = (query.get('platform') || '').trim().toLowerCase()
        const statusFilter = (query.get('status') || '').trim().toLowerCase()
        const search = (query.get('search') || '').trim().toLowerCase()
        const rows: AdminSelfOperatedGroup[] = selfOperatedGroups
          .map((grp) => {
            const sub = subsites.find((s) => s.id === (grp.subsite_id || 101))
            return {
              id: grp.id,
              subsite_id: grp.subsite_id || 101,
              subsite_name: sub?.site_name || 'Partner Demo AI',
              name: grp.name,
              description: grp.description ?? null,
              platform: grp.platform,
              rate_multiplier: grp.rate_multiplier,
              is_exclusive: grp.is_exclusive,
              status: grp.status,
              is_self_operated: true,
              self_operated_funding_mode: grp.self_operated_funding_mode,
              account_count: grp.account_count,
              active_account_count: grp.active_account_count,
              created_at: grp.created_at,
              updated_at: grp.updated_at,
            }
          })
          .filter((item) => {
            if (subsiteIdFilter > 0 && item.subsite_id !== subsiteIdFilter) return false
            if (platform && item.platform.toLowerCase() !== platform) return false
            if (statusFilter && item.status.toLowerCase() !== statusFilter) return false
            if (search && !item.name.toLowerCase().includes(search)) return false
            return true
          })
        return clone(paginate(rows, query))
      }
      const adminSelfGrpMatch = path.match(/^\/api\/v1\/admin\/subsites\/self-operated\/groups\/(\d+)\/status$/)
      if (method === 'PATCH' && adminSelfGrpMatch) {
        const grp = selfOperatedGroups.find((g) => g.id === Number(adminSelfGrpMatch[1]))
        if (!grp) throw new PreviewError(404, '自营分组不存在')
        grp.status = body.status === 'disabled' ? 'disabled' : 'active'
        grp.updated_at = new Date().toISOString()
        recordAudit(grp.subsite_id || 101, 'admin.subsite.self_operated_group.status.update', 'self_operated_group', String(grp.id), {
          status: grp.status,
          reason: typeof body.reason === 'string' ? body.reason : undefined,
        })
        return clone({
          ...grp,
          subsite_id: grp.subsite_id || 101,
          subsite_name: 'Partner Demo AI',
          is_self_operated: true,
        })
      }
      if (method === 'GET' && path === '/api/v1/admin/subsites/self-operated/accounts') {
        const subsiteIdFilter = Number(query.get('subsite_id') || 0)
        const platform = (query.get('platform') || '').trim().toLowerCase()
        const typeFilter = (query.get('type') || '').trim().toLowerCase()
        const statusFilter = (query.get('status') || '').trim().toLowerCase()
        const search = (query.get('search') || '').trim().toLowerCase()
        const rows: AdminSelfOperatedAccount[] = selfOperatedAccounts
          .map((acc) => ({
            id: acc.id,
            subsite_id: 101,
            subsite_name: 'Partner Demo AI',
            name: acc.name,
            platform: acc.platform,
            type: acc.type,
            status: acc.status,
            schedulable: acc.schedulable,
            concurrency: acc.concurrency,
            priority: acc.priority,
            rate_multiplier: acc.rate_multiplier ?? 1,
            group_ids: acc.group_ids ?? [],
            last_used_at: acc.last_used_at ?? null,
            expires_at: acc.expires_at ?? null,
            error_message: acc.error_message,
            created_at: acc.created_at,
            updated_at: acc.updated_at,
          }))
          .filter((item) => {
            if (subsiteIdFilter > 0 && item.subsite_id !== subsiteIdFilter) return false
            if (platform && item.platform.toLowerCase() !== platform) return false
            if (typeFilter && item.type.toLowerCase() !== typeFilter) return false
            if (statusFilter && item.status.toLowerCase() !== statusFilter) return false
            if (search && !item.name.toLowerCase().includes(search)) return false
            return true
          })
        return clone(paginate(rows, query))
      }
      const adminSelfAccMatch = path.match(/^\/api\/v1\/admin\/subsites\/self-operated\/accounts\/(\d+)\/status$/)
      if (method === 'PATCH' && adminSelfAccMatch) {
        const acc = selfOperatedAccounts.find((a) => a.id === Number(adminSelfAccMatch[1]))
        if (!acc) throw new PreviewError(404, '自营上游账号不存在')
        if (body.status === 'active' || body.status === 'disabled') acc.status = body.status
        if (typeof body.schedulable === 'boolean') acc.schedulable = body.schedulable
        acc.updated_at = new Date().toISOString()
        syncSelfOperatedGroupCounts()
        recordAudit(101, 'admin.subsite.self_operated_account.status.update', 'self_operated_account', String(acc.id), {
          status: acc.status,
          schedulable: acc.schedulable,
          reason: typeof body.reason === 'string' ? body.reason : undefined,
        })
        return clone({
          ...acc,
          subsite_id: 101,
          subsite_name: 'Partner Demo AI',
        })
      }
    }

    return undefined
  }

  function tryRedeemBonusCode(code: string): { value: number; new_subsite_bonus_balance: number; subsite_id: number } | null {
    const normalized = code.trim().toUpperCase()
    const match = bonusRedeemCodes.find((c) => c.full_code.toUpperCase() === normalized)
    if (!match) return null
    if (match.status !== 'unused') {
      throw new PreviewError(409, '该本地演示赠金码已在当前进程使用或已作废')
    }
    match.status = 'used'
    match.used_by = ownerUser.id
    match.used_by_email = ownerUser.email
    match.used_at = new Date().toISOString()
    const before = Number(ownerUser.subsite_bonus_balance || 0)
    const after = Math.round((before + match.value) * 100) / 100
    ownerUser.subsite_bonus_balance = after
    bonusLedger.unshift({
      id: nextId++,
      subsite_id: 101,
      user_id: ownerUser.id,
      action: 'grant',
      amount: match.value,
      balance_before: before,
      balance_after: after,
      redeem_code_id: match.id,
      remark: `兑换分站赠金码 ${match.full_code}`,
      created_at: match.used_at,
    })
    return {
      value: match.value,
      new_subsite_bonus_balance: after,
      subsite_id: 101,
    }
  }

  return {
    handle,
    getSelfApplyEnabled: () => selfApplyEnabled,
    getAffiliateEnabled: () => affiliateEnabled,
    getEffectiveAffiliateRate: () => (affiliateEnabled ? (affiliateRatePercent ?? affiliateBaselinePercent) : 0),
    tryRedeemBonusCode,
  }
}
