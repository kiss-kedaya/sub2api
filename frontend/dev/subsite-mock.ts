import type { AdminUsageLog, Group, UpstreamBillingProbeResult, User, UserAffiliateDetail } from '../src/types'
import type { AdminWithdrawalSummary } from '../src/api/admin/withdrawals'
import type { Channel, ModelDefaultPricing } from '../src/api/admin/channels'
import type {
  SubsiteAffiliateConfig,
  SubsiteAffiliateRecord,
  SubsiteAffiliateUserRate,
  SubsiteAnnouncement,
  SubsiteAuditLogItem,
  SubsiteBatchResult,
  SubsiteBonusRedeemCode,
  SubsiteCommissionLedgerItem,
  SubsiteDisplayPreferences,
  SubsiteDomain,
  SubsiteDownstreamUser,
  SubsiteDownstreamUserApiKey,
  SubsiteGroupConfig,
  SubsiteOrderAuditLog,
  SubsiteOrderItem,
  SubsiteOrderRefundRequestResult,
  SubsiteOverview,
  SubsiteRebateMode,
  SubsiteRedeemCode,
  SubsiteSecurityConfigDTO,
  SubsiteSelfOperatedAccount,
  SubsiteSelfOperatedFundingMode,
  SubsiteSelfOperatedGroup,
  SubsiteSelfOperatedGroupBoundAccount,
  SubsiteTicketDetail,
  SubsiteUserBalanceClawbackResult,
  SubsiteUserBonusClawbackResult,
  SubsiteUserClawbackPreview,
} from '../src/api/subsiteAdmin'
import type {
  AdminDistributableGroup,
  AdminSelfOperatedAccount,
  AdminSelfOperatedGroup,
  AdminSubsiteConfig,
  AdminSubsiteItem,
  AdminSubsitePayoutMethod,
  AdminSubsiteUsdtNetwork,
  AdminSubsiteWithdrawalItem,
  SubsiteUserMigrationBatch,
  SubsiteUserMigrationBatchDetail,
  SubsiteUserMigrationCandidate,
  SubsiteUserMigrationItem,
  SubsiteUserMigrationPreviewResponse,
} from '../src/api/admin/subsites'
import type { SubsiteBonusLedgerItem, SubsiteBonusWalletSummary } from '../src/api/user'
import type { SubsiteApplication, SubsiteApplicationStatusView } from '../src/api/subsiteApplication'
import { normalizeAndValidateSubsiteDomain } from '../src/utils/subsiteFormat'
import {
  DAY_MS as DAY,
  HOUR_MS,
  MIN_MS,
  PreviewError,
  assertPublicOutboundTarget,
  bodyTrim,
  chartSummary,
  clone,
  dateLabel,
  filterList,
  findIndexOr404,
  findOr404,
  groupBuckets,
  paginateClamped as paginate,
  queryLower,
  queryPositiveInt,
  queryTrim,
  roundNum,
  summarizeUsage,
} from './mock-kit'

export function assertSubsitePublicOutboundTarget(rawUrl: string): string {
  return assertPublicOutboundTarget(rawUrl)
}

function validateSubsiteAccountUrlsOutbound(
  creds?: Record<string, unknown>,
  extra?: Record<string, unknown>,
): void {
  const candidates: unknown[] = [creds?.base_url, creds?.custom_base_url, extra?.custom_base_url]
  if (creds?.api_base_urls && typeof creds.api_base_urls === 'object' && !Array.isArray(creds.api_base_urls)) {
    candidates.push(...Object.values(creds.api_base_urls as Record<string, unknown>))
  }
  for (const val of candidates) {
    if (val === undefined || val === null) continue
    if (typeof val !== 'string') {
      throw new PreviewError(400, '上游地址被安全策略拦截', 'SUBSITE_ACCOUNT_SSRF_REJECTED')
    }
    if (val.trim()) assertSubsitePublicOutboundTarget(val)
  }
}

export function createSubsiteMock(now: Date, ownerUser: User, groups: Group[], affiliateDetail?: UserAffiliateDetail) {
  const at = (offsetMs: number) => new Date(now.getTime() + offsetMs).toISOString()
  let nextId = 5000

  let dbCnameTarget = 'cname.example.test'
  const envCnameTarget = ''
  let selfApplyEnabled = true
  let autoApprove = true
  let minTotalRecharged = 1000
  let balanceFee = 188
  let minWithdrawalAmount = 10
  let subsiteWithdrawalAutoApprove = false
  let defaultRebateMode: SubsiteRebateMode = 'hybrid'
  let defaultCommissionFreezeDays = 7
  let affiliateWithdrawalEnabled = true
  let affiliateWithdrawalAutoApprove = false
  let affiliateMinWithdrawalAmount = 10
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
    min_withdrawal_amount: minWithdrawalAmount,
    withdrawal_auto_approve: subsiteWithdrawalAutoApprove,
    default_rebate_mode: defaultRebateMode,
    default_commission_freeze_days: defaultCommissionFreezeDays,
  })

  const makeDomain = (
    id: number,
    subsiteId: number,
    domain: string,
    overrides: Partial<SubsiteDomain> & Pick<SubsiteDomain, 'status' | 'cert_status' | 'created_at' | 'updated_at'>,
  ): SubsiteDomain => ({
    id, subsite_id: subsiteId, domain, verify_token: `verify-demo-token-${id}`,
    txt_record_host: `_kedaya-verify.${domain}`, cname_target: effectiveCnameTarget(),
    dns_verified_at: null, cert_checked_at: null, is_primary: false, ...overrides,
  })
  const showRateChangeHintsBySubsite = new Map<number, boolean>()
  const displayPreferencesBySubsite = new Map<number, SubsiteDisplayPreferences>()
  const ALLOWED_PLATFORM_ORDER_KEYS = new Set(['anthropic', 'openai', 'cn', 'other'])
  const getSubsiteDisplayPrefs = (subsiteId: number): SubsiteDisplayPreferences => {
    const existing = displayPreferencesBySubsite.get(subsiteId)
    if (existing) return clone(existing)
    return {
      api_key_platform_order: [],
      channel_status_group_order: [],
      default_smart_routing_enabled: false,
    }
  }
  const subsites: AdminSubsiteItem[] = [
    {
      id: 101, owner_user_id: ownerUser.id, owner_email: ownerUser.email, owner_username: ownerUser.username,
      status: 'active', site_name: 'Partner Demo AI', site_subtitle: 'AI API 中转演示分站',
      logo_url: '', contact_url: 'https://support.example.test', footer_text: 'Powered by Partner Demo AI',
      model_plaza_description: '### 分站计费说明\n- **实时折算**：按官方目录价 × 本分站分组倍率扣费\n- **专属优惠**：查看分站公告获取最新活动与客服入口',
      rebate_mode: 'spread_only', main_site_aff_policy: 'auto_bind_subsite', max_markup_ratio: 3.0,
      commission_freeze_days: 7, auto_approve_domains: false,
      domains: [
        makeDomain(201, 101, 'partner.example.test', { dns_verified_at: at(-10 * DAY), cert_status: 'active', cert_checked_at: at(-HOUR_MS), is_primary: true, status: 'active', created_at: at(-12 * DAY), updated_at: at(-HOUR_MS) }),
        makeDomain(202, 101, 'staging.partner.example.test', { cert_status: 'pending_dns', status: 'pending', created_at: at(-2 * DAY), updated_at: at(-2 * DAY) }),
        makeDomain(204, 101, 'api-eu.partner.example.test', { dns_verified_at: at(-2 * HOUR_MS), cert_status: 'pending_dns', status: 'dns_verified', created_at: at(-3 * DAY), updated_at: at(-2 * HOUR_MS) }),
        makeDomain(205, 101, 'edge.partner.example.test', { dns_verified_at: at(-3 * HOUR_MS), cert_status: 'pending_cert', status: 'active', created_at: at(-4 * DAY), updated_at: at(-HOUR_MS) }),
        makeDomain(206, 101, 'demo-apex.example', { dns_verified_at: at(-90 * MIN_MS), cert_status: 'error', cert_error_code: 'dns_not_resolved', cert_error: 'Domain DNS is not resolved yet; verify CNAME record propagation and retry', cert_checked_at: at(-30 * MIN_MS), status: 'active', created_at: at(-5 * DAY), updated_at: at(-30 * MIN_MS) }),
      ],
      downstream_users_count: 2, available_commission: 185.5, frozen_commission: 18.6,
      pending_withdrawal: 483.5, total_withdrawn: 420.0, total_earned: 1107.6, debt_balance: 0,
      created_at: at(-25 * DAY), updated_at: at(-30 * MIN_MS),
    },
    {
      id: 102, owner_user_id: 900202, owner_email: 'pending-partner@example.test', owner_username: '待审分站长',
      status: 'pending', site_name: 'Beta Relay Demo', logo_url: '', contact_url: '', footer_text: '',
      rebate_mode: 'spread_only', main_site_aff_policy: 'keep_main_site', max_markup_ratio: 2.5,
      commission_freeze_days: 7, auto_approve_domains: false,
      domains: [
        makeDomain(203, 102, 'beta.example.test', { dns_verified_at: at(-DAY), cert_status: 'pending_dns', is_primary: true, status: 'dns_verified', created_at: at(-3 * DAY), updated_at: at(-30 * MIN_MS) }),
      ],
      downstream_users_count: 0, available_commission: 0, frozen_commission: 0,
      pending_withdrawal: 0, total_withdrawn: 0, total_earned: 0, debt_balance: 0,
      created_at: at(-3 * DAY), updated_at: at(-30 * MIN_MS),
    },
  ]

  const migrationBatchesBySubsite = new Map<number, SubsiteUserMigrationBatchDetail[]>()
  let nextMigrationBatchId = 9001
  const migrationSeedCandidates: Record<number, Array<{
    user_id: number
    email: string
    username: string
    balance: number
    total_recharged: number
    created_at: string
    migrated: boolean
    hard_reason?: string
    has_downstream?: boolean
    passkey_only?: boolean
    custom_rate?: number
    uninvoiced_amount?: number
    incompatible_key?: boolean
    rollback_blocked_reason?: string
  }>> = {
    101: [
      {
        user_id: 80101,
        email: 'alice.invited@example.test',
        username: 'alice_demo',
        balance: 68.5,
        total_recharged: 200,
        created_at: at(-20 * DAY),
        migrated: false,
        passkey_only: true,
        custom_rate: 1.2,
        uninvoiced_amount: 120,
        incompatible_key: true,
      },
      {
        user_id: 80102,
        email: 'bob.invited@example.test',
        username: 'bob_demo',
        balance: 25,
        total_recharged: 50,
        created_at: at(-14 * DAY),
        migrated: false,
        rollback_blocked_reason: 'has_subsite_bonus_balance',
      },
      {
        user_id: 80103,
        email: 'frozen.invited@example.test',
        username: 'frozen_demo',
        balance: 10,
        total_recharged: 30,
        created_at: at(-8 * DAY),
        migrated: false,
        hard_reason: 'has_frozen_balance',
      },
      {
        user_id: 80104,
        email: 'neg.invited@example.test',
        username: 'neg_demo',
        balance: -4.25,
        total_recharged: 15,
        created_at: at(-5 * DAY),
        migrated: false,
      },
    ],
  }

  function buildMigrationPreview(subsite: AdminSubsiteItem, req: Record<string, unknown>): SubsiteUserMigrationPreviewResponse {
    const sourceType = req.source_type === 'explicit_user_ids' ? 'explicit_user_ids' : 'inviter_direct'
    const ratePolicy = req.custom_rate_policy === 'carry_over_clamped_to_floor'
      ? 'carry_over_clamped_to_floor'
      : 'drop_to_subsite_l1'
    const includeNeg = Boolean(req.include_negative_balance)
    const includeDownstream = Boolean(req.include_downstream_inviters)
    const skipIncompat = Boolean(req.skip_incompatible_key_users)
    const afterMs = typeof req.registered_after === 'string' && req.registered_after.trim()
      ? Date.parse(req.registered_after.trim())
      : Number.NaN
    const beforeMs = typeof req.registered_before === 'string' && req.registered_before.trim()
      ? Date.parse(req.registered_before.trim())
      : Number.NaN
    const rawUserIDs = Array.isArray(req.user_ids) ? (req.user_ids as unknown[]) : []
    const filterUserIDs = new Set<number>()
    for (const v of rawUserIDs) {
      const n = Number(v)
      if (!Number.isInteger(n) || n <= 0) {
        throw new PreviewError(400, 'user_ids 必须全部为正整数', 'INVALID_USER_IDS')
      }
      filterUserIDs.add(n)
    }
    if (sourceType === 'explicit_user_ids' && filterUserIDs.size === 0) {
      throw new PreviewError(400, 'explicit_user_ids 模式必须提供 user_ids', 'MIGRATION_USER_IDS_REQUIRED')
    }
    const pool = (migrationSeedCandidates[subsite.id] || []).filter((c) => {
      if (sourceType !== 'explicit_user_ids' && c.migrated) return false
      if (filterUserIDs.size > 0 && !filterUserIDs.has(c.user_id)) return false
      const createdMs = Date.parse(c.created_at)
      if (Number.isFinite(afterMs) && createdMs < afterMs) return false
      if (Number.isFinite(beforeMs) && createdMs > beforeMs) return false
      return true
    })
    const buckets: Record<string, number> = {}
    const incompatDetails: SubsiteUserMigrationPreviewResponse['incompatible_keys'] = []
    const candidates: SubsiteUserMigrationCandidate[] = []
    let eligibleCount = 0
    let excludedCount = 0
    let hardExcludedCount = 0
    let softSkippedCount = 0
    let warningUsers = 0
    let passkeyOnlyCount = 0
    let customRateUsers = 0
    let uninvoicedTotal = 0
    let preBalanceTotal = 0

    for (const c of pool) {
      const incompatKeys = c.incompatible_key
        ? [{
            api_key_id: 7001,
            api_key_name: 'demo-main-key',
            group_id: 99,
            group_name: 'Internal Exclusive',
            platform: 'openai',
            reason: 'group_not_distributable',
          }]
        : []
      let exclusionReason = ''
      let isHard = false
      if (c.migrated) {
        exclusionReason = 'already_in_subsite'
        isHard = true
      } else if (c.hard_reason) {
        exclusionReason = c.hard_reason
        isHard = true
      } else if (c.balance < 0 && !includeNeg) {
        exclusionReason = 'negative_balance'
      } else if (c.has_downstream && !includeDownstream) {
        exclusionReason = 'has_downstream_invitees'
      } else if (skipIncompat && incompatKeys.length > 0) {
        exclusionReason = 'has_incompatible_api_keys'
      }
      const eligible = !exclusionReason
      const warnings: string[] = []
      if (incompatKeys.length > 0) warnings.push('incompatible_api_keys')
      if (c.passkey_only) warnings.push('passkey_only_no_totp')
      if (c.custom_rate) warnings.push('has_custom_main_rates')
      if ((c.uninvoiced_amount || 0) > 0) warnings.push('uninvoiced_main_orders')

      const preRates = c.custom_rate ? { '1': c.custom_rate } : undefined
      const plannedRates =
        ratePolicy === 'carry_over_clamped_to_floor' && c.custom_rate
          ? { '1': Math.max(c.custom_rate, 1.5) }
          : undefined

      if (eligible) {
        eligibleCount++
        if (c.balance > 0) preBalanceTotal += c.balance
        if (warnings.length > 0) warningUsers++
        if (c.passkey_only) passkeyOnlyCount++
        if (c.custom_rate) customRateUsers++
        uninvoicedTotal += c.uninvoiced_amount || 0
        for (const ik of incompatKeys) {
          incompatDetails.push({ user_id: c.user_id, user_email: c.email, ...ik })
        }
      } else {
        excludedCount++
        if (isHard) hardExcludedCount++
        else softSkippedCount++
        buckets[exclusionReason] = (buckets[exclusionReason] || 0) + 1
      }

      candidates.push({
        user_id: c.user_id,
        email: c.email,
        username: c.username,
        status: 'active',
        balance: c.balance,
        total_recharged: c.total_recharged,
        created_at: c.created_at,
        eligible,
        ...(exclusionReason ? { exclusion_reason: exclusionReason, is_hard_exclusion: isHard } : {}),
        warnings,
        passkey_only_no_totp: Boolean(c.passkey_only),
        has_custom_main_rates: Boolean(c.custom_rate),
        uninvoiced_main_orders_amount: c.uninvoiced_amount || 0,
        incompatible_keys: incompatKeys,
        pre_user_group_rates: preRates,
        planned_subsite_group_rates: plannedRates,
      })
    }

    return {
      subsite_id: subsite.id,
      subsite_name: subsite.site_name,
      subsite_status: subsite.status,
      owner_user_id: subsite.owner_user_id,
      owner_email: subsite.owner_email,
      source_type: String(req.source_type || 'inviter_direct'),
      custom_rate_policy: ratePolicy,
      summary: {
        total_matched: candidates.length,
        eligible_count: eligibleCount,
        excluded_count: excludedCount,
        hard_excluded_count: hardExcludedCount,
        soft_skipped_count: softSkippedCount,
        warning_user_count: warningUsers,
        incompatible_key_count: incompatDetails.length,
        incompatible_key_user_count: incompatDetails.length > 0 ? 1 : 0,
        passkey_only_count: passkeyOnlyCount,
        custom_main_rate_user_count: customRateUsers,
        uninvoiced_main_orders_total: uninvoicedTotal,
        total_pre_migration_balance: preBalanceTotal,
        truncated: false,
        returned_count: candidates.length,
      },
      exclusion_buckets: buckets,
      incompatible_keys: incompatDetails,
      group_rate_comparisons: [
        {
          group_id: 1,
          group_name: 'Claude Pro',
          platform: 'anthropic',
          main_rate: 1.0,
          subsite_rate: 1.8,
          floor_rate: 1.5,
          enabled_on_subsite: true,
          affected_key_count: 2,
          affected_user_count: 2,
        },
      ],
      candidates,
    }
  }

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

  let autoSyncRule: {
    enabled: boolean
    visibility: 'show' | 'hide'
    pricing_mode: 'percent' | 'fixed_delta' | 'floor'
    pricing_value: number
  } = {
    enabled: false,
    visibility: 'show',
    pricing_mode: 'percent',
    pricing_value: 0,
  }

  const subsiteGroups: SubsiteGroupConfig[] = distributableGroups
    .filter((g) => g.subsite_distributable)
    .map((g, idx) => {
      const isImagePlatform = ['openai', 'gemini', 'antigravity', 'grok', 'composite'].includes(g.platform)
      const baseFloor = g.effective_floor_rate
      const ownerDiscount = idx === 0 ? Number((baseFloor * 0.9).toFixed(4)) : null
      const effectiveFloor = ownerDiscount ?? baseFloor
      const baseImageFields = {
        group_allow_image_generation: isImagePlatform,
        group_allow_batch_image_generation: g.platform === 'gemini',
        group_image_rate_independent: false,
        group_image_rate_multiplier: 1,
        image_floor_rate_multiplier: effectiveFloor,
        group_image_price_1k: isImagePlatform ? 0.134 : null,
        group_image_price_2k: isImagePlatform ? 0.201 : null,
        group_image_price_4k: isImagePlatform ? 0.268 : null,
        allow_image_generation: null as boolean | null,
        effective_allow_image_generation: isImagePlatform,
        image_rate_multiplier: null as number | null,
      }
      const platformDesc = `平台默认 ${g.group_name} 通道说明`
      if (idx === 3) {
        // Newly opened platform distributable group: unconfigured and hidden by default.
        return {
          ...baseImageFields,
          group_id: g.group_id,
          group_name: g.group_name,
          group_description: platformDesc,
          platform: g.platform,
          floor_rate_multiplier: effectiveFloor,
          base_floor_rate_multiplier: baseFloor,
          owner_discount_rate_multiplier: ownerDiscount,
          max_rate_multiplier: 0,
          rate_multiplier: effectiveFloor,
          effective_image_rate_multiplier: effectiveFloor,
          enabled: false,
          configured: false,
          display_name: g.group_name,
          description: '',
          hide_description: false,
          sort_order: idx + 1,
        }
      }
      if (idx === 2) {
        // Configured earlier with markup, manually hidden by owner.
        const rate = Number((effectiveFloor * 1.2).toFixed(4))
        return {
          ...baseImageFields,
          group_id: g.group_id,
          group_name: g.group_name,
          group_description: platformDesc,
          platform: g.platform,
          floor_rate_multiplier: effectiveFloor,
          base_floor_rate_multiplier: baseFloor,
          owner_discount_rate_multiplier: ownerDiscount,
          max_rate_multiplier: 0,
          rate_multiplier: rate,
          effective_image_rate_multiplier: rate,
          enabled: false,
          configured: true,
          display_name: g.group_name.replace('演示', '分站通道'),
          description: '已配置加价并手动隐藏的演示分组',
          hide_description: false,
          sort_order: idx + 1,
          updated_at: at(-2 * DAY),
        }
      }
      const rate = idx === 0 ? baseFloor : Number((effectiveFloor * 1.25).toFixed(4))
      return {
        ...baseImageFields,
        group_id: g.group_id,
        group_name: g.group_name,
        group_description: platformDesc,
        platform: g.platform,
        floor_rate_multiplier: effectiveFloor,
        base_floor_rate_multiplier: baseFloor,
        owner_discount_rate_multiplier: ownerDiscount,
        max_rate_multiplier: 0,
        rate_multiplier: rate,
        effective_image_rate_multiplier: rate,
        enabled: true,
        configured: true,
        display_name: g.group_name.replace('演示', '分站通道'),
        description: idx === 0 ? '本地演示分站分组定价（站长专属进货价）' : '',
        hide_description: false,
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
    { id: 910001, email: 'sub-user-1@example.test', username: '分站下级一', status: 'active', balance_disabled: false, balance: 106.0, total_spent: 120.4, total_recharged: 146.4, total_requests: 842, allowed_groups: null, group_rates: { [subsiteGroups[0]?.group_id ?? 1]: 1.2 }, api_keys_count: 3, last_login_at: at(-25 * MIN_MS), last_active_at: at(-30 * MIN_MS), created_at: at(-14 * DAY) },
    { id: 910002, email: 'sub-user-2@example.test', username: '分站下级二', status: 'active', balance_disabled: false, balance: 18.2, total_spent: 45.8, total_recharged: 54.0, total_requests: 310, allowed_groups: [subsiteGroups[0]?.group_id ?? 1], group_rates: {}, api_keys_count: 1, last_login_at: at(-3 * HOUR_MS), last_active_at: at(-2 * HOUR_MS), created_at: at(-6 * DAY) },
    { id: 910003, email: 'sub-card-user@example.test', username: '卡密用户三', status: 'active', balance_disabled: true, balance: 1.0, total_spent: 0, total_recharged: 1.0, total_requests: 0, allowed_groups: null, group_rates: {}, api_keys_count: 1, last_login_at: at(-2 * DAY), last_active_at: at(-HOUR_MS), created_at: at(-2 * DAY) },
    { id: 910004, email: 'zombie-test@example.test', username: '测试空号', status: 'active', balance_disabled: false, balance: 0, total_spent: 0, total_recharged: 0, total_requests: 0, allowed_groups: null, group_rates: {}, api_keys_count: 0, last_login_at: null, last_active_at: null, created_at: at(-1 * DAY) },
  ]

  const subsiteAffiliateRecords: SubsiteAffiliateRecord[] = [
    {
      id: 960106,
      action: 'accrue',
      source_type: 'payment_order',
      status: 'frozen',
      inviter_id: 910001,
      inviter_email: 'sub-user-1@example.test',
      inviter_username: '分站下级一',
      invitee_id: 910002,
      invitee_email: 'sub-user-2@example.test',
      invitee_username: '分站下级二',
      principal_amount: 100,
      rebate_amount: 8,
      platform_amount: 3,
      subsite_owner_excess_amount: 5,
      owner_commission_deducted: 5,
      owner_balance_deducted: 0,
      frozen_until: at(5 * DAY),
      created_at: at(-1 * DAY),
    },
    {
      id: 960105,
      action: 'accrue',
      source_type: 'payment_order',
      status: 'available',
      inviter_id: 910001,
      inviter_email: 'sub-user-1@example.test',
      inviter_username: '分站下级一',
      invitee_id: 910002,
      invitee_email: 'sub-user-2@example.test',
      invitee_username: '分站下级二',
      principal_amount: 60,
      rebate_amount: 9,
      platform_amount: 1.8,
      subsite_owner_excess_amount: 7.2,
      owner_commission_deducted: 4,
      owner_balance_deducted: 3.2,
      frozen_until: null,
      created_at: at(-4 * DAY),
    },
    {
      id: 960104,
      action: 'accrue',
      source_type: 'redeem_code',
      status: 'available',
      inviter_id: 910002,
      inviter_email: 'sub-user-2@example.test',
      inviter_username: '分站下级二',
      invitee_id: 910003,
      invitee_email: 'sub-card-user@example.test',
      invitee_username: '卡密用户三',
      principal_amount: 40,
      rebate_amount: 3.2,
      platform_amount: 1.2,
      subsite_owner_excess_amount: 2,
      owner_commission_deducted: 2,
      owner_balance_deducted: 0,
      frozen_until: null,
      created_at: at(-7 * DAY),
    },
    {
      id: 960103,
      action: 'accrue',
      source_type: 'sub_user_transfer',
      status: 'available',
      inviter_id: 910001,
      inviter_email: 'sub-user-1@example.test',
      inviter_username: '分站下级一',
      invitee_id: 910003,
      invitee_email: 'sub-card-user@example.test',
      invitee_username: '卡密用户三',
      principal_amount: 80,
      rebate_amount: 6.4,
      platform_amount: 2.4,
      subsite_owner_excess_amount: 4,
      owner_commission_deducted: 4,
      owner_balance_deducted: 0,
      frozen_until: null,
      created_at: at(-10 * DAY),
    },
    {
      id: 960102,
      action: 'refund_reversal',
      source_type: 'payment_order',
      status: 'reversed',
      inviter_id: 910001,
      inviter_email: 'sub-user-1@example.test',
      inviter_username: '分站下级一',
      invitee_id: 910002,
      invitee_email: 'sub-user-2@example.test',
      invitee_username: '分站下级二',
      principal_amount: 30,
      rebate_amount: -2.4,
      platform_amount: -0.9,
      subsite_owner_excess_amount: -1.5,
      owner_commission_deducted: -1.5,
      owner_balance_deducted: 0,
      frozen_until: null,
      created_at: at(-12 * DAY),
    },
    {
      id: 960101,
      action: 'refund_reversal',
      source_type: 'adjustment',
      status: 'reversed',
      inviter_id: 910002,
      inviter_email: 'sub-user-2@example.test',
      inviter_username: '分站下级二',
      invitee_id: 910003,
      invitee_email: 'sub-card-user@example.test',
      invitee_username: '卡密用户三',
      principal_amount: null,
      rebate_amount: -1.2,
      platform_amount: -0.45,
      subsite_owner_excess_amount: -0.75,
      owner_commission_deducted: -0.75,
      owner_balance_deducted: 0,
      frozen_until: null,
      created_at: at(-15 * DAY),
    },
  ]

  const userBonusBalances = new Map<number, number>([[910001, 0], [910002, 12.5], [910003, 0]])
  const userOwnerTransferIn = new Map<number, number>([[910001, 80.0], [910002, 10.0], [910003, 0]])
  const userOwnerRedeemIn = new Map<number, number>([[910001, 20.0], [910002, 0], [910003, 1.0]])
  const userOwnerClawbackOut = new Map<number, number>([[910001, 0], [910002, 0], [910003, 0]])
  const userOwnerNetFunded = new Map<number, number>([[910001, 100.0], [910002, 10.0], [910003, 1.0]])
  const userUnsettledBalance = new Map<number, number>([[910001, 0], [910002, 2.0], [910003, 0]])

  function computeSoftDeleteBlockReasons(u: SubsiteDownstreamUser): string[] {
    const reasons: string[] = []
    const bonusBalance = roundNum(userBonusBalances.get(u.id) ?? 0)
    const unsettled = roundNum(userUnsettledBalance.get(u.id) ?? 0)
    if (Math.abs(u.balance) > 1e-8) reasons.push('non_zero_balance')
    if (unsettled > 1e-8) reasons.push('non_zero_frozen_balance')
    if (bonusBalance > 1e-8) reasons.push('has_bonus_wallet')
    if ((u.total_recharged ?? 0) > 1e-8) reasons.push('has_recharged')
    if ((u.total_spent ?? 0) > 1e-8 || (u.total_requests ?? 0) > 0) reasons.push('has_usage_logs')
    return reasons
  }

  function enrichDownstreamUser(u: SubsiteDownstreamUser): SubsiteDownstreamUser {
    const bonusBalance = roundNum(userBonusBalances.get(u.id) ?? 0)
    const unsettled = roundNum(userUnsettledBalance.get(u.id) ?? 0)
    const available = Math.max(0, roundNum(u.balance - unsettled))
    const ownerTransferIn = roundNum(userOwnerTransferIn.get(u.id) ?? 0)
    const ownerRedeemIn = roundNum(userOwnerRedeemIn.get(u.id) ?? 0)
    const ownerClawbackOut = roundNum(userOwnerClawbackOut.get(u.id) ?? 0)
    const ownerNetFunded = roundNum(userOwnerNetFunded.get(u.id) ?? 0)
    const userRecharged = Math.max(0, roundNum(u.total_recharged - ownerRedeemIn))
    const totalFunded = roundNum(userRecharged + ownerTransferIn + ownerRedeemIn)
    const blockReasons = computeSoftDeleteBlockReasons(u)
    return {
      ...clone(u),
      balance_disabled: Boolean(u.balance_disabled),
      bonus_balance: bonusBalance,
      owner_net_funded: ownerNetFunded,
      max_refundable_clawback: roundNum(Math.min(available, ownerNetFunded)),
      max_balance_clawback: available,
      can_soft_delete: blockReasons.length === 0,
      ...(blockReasons.length > 0 ? { soft_delete_block_reasons: blockReasons } : {}),
      funding_breakdown: {
        owner_transfer_in: ownerTransferIn, owner_redeem_in: ownerRedeemIn,
        owner_clawback_out: ownerClawbackOut, owner_net_funded: ownerNetFunded,
        user_recharged: userRecharged, total_funded: totalFunded,
      },
    }
  }

  const defaultGrpId = subsiteGroups[0]?.group_id ?? 1
  const defaultGrpName = subsiteGroups[0]?.display_name ?? 'Claude'
  const userApiKeys = new Map<number, SubsiteDownstreamUserApiKey[]>([
    [
      910001,
      [
        { id: 401, name: '生产应用密钥', key_prefix: 'demo-key-', key_masked: 'demo-key-****1001', status: 'active', can_restore: false, group_id: defaultGrpId, group_name: defaultGrpName, quota: 100, quota_used: 34.2, last_used_at: at(-15 * MIN_MS), created_at: at(-10 * DAY) },
        { id: 411, name: '临时停用测试密钥', key_prefix: 'demo-key-', key_masked: 'demo-key-****1011', status: 'disabled', disable_reason: '疑似泄露，已临时停用核查', disabled_at: at(-3 * HOUR_MS), can_restore: true, group_id: defaultGrpId, group_name: defaultGrpName, quota: 20, quota_used: 4.5, last_used_at: at(-5 * HOUR_MS), created_at: at(-8 * DAY) },
        { id: 412, name: '风控锁定密钥', key_prefix: 'demo-key-', key_masked: 'demo-key-****1012', status: 'disabled', disable_reason: '触发异常流量保护', disabled_at: at(-1 * DAY), can_restore: false, restore_blocked_reason: 'platform_locked', group_id: defaultGrpId, group_name: defaultGrpName, quota: 50, quota_used: 18.0, last_used_at: at(-1 * DAY), created_at: at(-12 * DAY) },
      ],
    ],
    [910002, [{ id: 402, name: '开发测试密钥', key_prefix: 'demo-key-', key_masked: 'demo-key-****2002', status: 'active', can_restore: false, group_id: defaultGrpId, group_name: defaultGrpName, quota: 50, quota_used: 12.6, last_used_at: at(-HOUR_MS), created_at: at(-5 * DAY) }]],
  ])

  let affiliateEnabled = true
  let affiliateRatePercent: number | null = 5
  const affiliateBaselinePercent = 3
  const affiliateUserRateOverrides = new Map<number, { rate_percent: number; updated_at: string }>([
    [910001, { rate_percent: 8, updated_at: at(-2 * DAY) }],
  ])

  const selfOperatedGroups: SubsiteSelfOperatedGroup[] = [
    { id: 8101, name: '自营 Claude 赠金专线', description: '分站自营低延迟专线，仅扣减分站赠金余额', platform: 'anthropic', rate_multiplier: 1.0, is_exclusive: false, status: 'active', self_operated_funding_mode: 'bonus_only', search_price_per_1k: null, account_count: 1, active_account_count: 1, current_concurrency: 3, max_concurrency: 10, subsite_id: 101, is_self_operated: true, created_at: at(-9 * DAY), updated_at: at(-2 * HOUR_MS) },
    { id: 8102, name: '自营 GPT 余额高速线', description: '分站自营 OpenAI 上游，扣减标准余额（4% 平台技术服务费）', platform: 'openai', rate_multiplier: 1.2, is_exclusive: true, status: 'active', self_operated_funding_mode: 'balance_only', search_price_per_1k: null, account_count: 1, active_account_count: 1, current_concurrency: 1, max_concurrency: 5, subsite_id: 101, is_self_operated: true, created_at: at(-6 * DAY), updated_at: at(-HOUR_MS) },
  ]

  const makeProbeData = (rate: number, observedAt: string) => ({
    schema_version: 1 as const, billing_scope: 'token' as const,
    group_rate_multiplier: rate, resolved_rate_multiplier: rate, peak_rate_enabled: false,
    effective_rate_multiplier: rate, observed_at: observedAt,
  })
  const selfOperatedAccounts: SubsiteSelfOperatedAccount[] = [
    {
      id: 9101, name: 'Anthropic 自备直连密钥 #1', notes: '主力赠金通道使用', platform: 'anthropic', type: 'apikey',
      credentials: { base_url: 'https://api.anthropic.com' }, credentials_status: { api_key: true },
      extra: {
        upstream_billing_probe_enabled: true, upstream_billing_rate_sync_enabled: true,
        upstream_balance_alert: { enabled: true, threshold: 50, cooldown_minutes: 60, notify_email: true, notify_bark: true },
        upstream_billing_probe: {
          status: 'ok', received_at: at(-5 * MIN_MS), fresh_until: at(10 * MIN_MS), last_attempt_at: at(-5 * MIN_MS),
          next_probe_at: at(5 * MIN_MS), synced_rate_multiplier: 1, upstream_kind: 'standard_relay',
          balance: { status: 'ok', source: 'standard_usage', received_at: at(-5 * MIN_MS), fresh_until: at(10 * MIN_MS), last_attempt_at: at(-5 * MIN_MS), data: { is_valid: true, remaining: 128.42, unit: 'USD' } },
          data: makeProbeData(1, at(-5 * MIN_MS)),
        },
      },
      concurrency: 20, priority: 50, rate_multiplier: 1, status: 'active', schedulable: true, group_ids: [8101],
      created_at: at(-9 * DAY), updated_at: at(-2 * HOUR_MS),
    },
    {
      id: 9102, name: 'OpenAI 自营中转节点 #2', notes: '高并发平衡通道（池模式）', platform: 'openai', type: 'apikey',
      credentials: { base_url: 'https://api.openai.com', pool_mode: true, pool_mode_retry_count: 2 }, credentials_status: { api_key: true },
      pool_mode: true,
      extra: {
        upstream_billing_probe_enabled: true, upstream_billing_rate_sync_enabled: false,
        upstream_rate_guard: { enabled: true, mode: 'selling_price', auto_resume: true },
      },
      concurrency: 40, priority: 60, rate_multiplier: 1, status: 'active', schedulable: true, group_ids: [8102],
      created_at: at(-6 * DAY), updated_at: at(-HOUR_MS),
    },
    {
      id: 9103, name: 'Anthropic 异常倍率演示 #3', notes: '用于演示上游倍率突变保护与确认覆盖流程', platform: 'anthropic', type: 'apikey',
      credentials: { base_url: 'https://relay.example.test' }, credentials_status: { api_key: true },
      extra: {
        upstream_billing_probe_enabled: true, upstream_billing_rate_sync_enabled: true,
        upstream_balance_alert: { enabled: true, threshold: 20, cooldown_minutes: 30, notify_email: true, notify_bark: true, custom_emails: ['alerts@partner.example.test'] },
        upstream_balance_alert_state: { alerting: true, last_notified_at: at(-10 * MIN_MS), last_balance: 8.5, unit: 'USD' },
        upstream_billing_probe: {
          status: 'ok', received_at: at(-30 * MIN_MS), fresh_until: at(10 * MIN_MS), last_attempt_at: at(-30 * MIN_MS),
          next_probe_at: at(5 * MIN_MS), synced_rate_multiplier: 1,
          rate_sync_rejected_reason: 'multiplier spike 8.5x exceeds safety threshold', rate_sync_rejected_value: 8.5,
          rate_sync_rejected_at: at(-30 * MIN_MS), upstream_kind: 'standard_relay',
          data: makeProbeData(8.5, at(-30 * MIN_MS)),
        },
      },
      concurrency: 15, priority: 40, rate_multiplier: 1, status: 'active', schedulable: true, group_ids: [],
      created_at: at(-3 * DAY), updated_at: at(-30 * MIN_MS),
    },
  ]

  const selfOperatedChannels: Channel[] = [
    {
      id: 8501,
      name: '自营 Claude 峰谷定价通道',
      description: '工作日/全天候峰谷倍率示范配置',
      status: 'active',
      billing_model_source: 'channel_mapped',
      restrict_models: false,
      group_ids: [8101],
      model_pricing: [
        {
          id: 1,
          platform: 'anthropic',
          models: ['claude-sonnet-4-6'],
          billing_mode: 'token',
          input_price: 0.000003,
          output_price: 0.000015,
          cache_write_price: 0.00000375,
          cache_read_price: 0.0000003,
          image_input_price: null,
          image_output_price: null,
          per_request_price: null,
          intervals: [],
          time_pricing: {
            timezone: 'Asia/Shanghai',
            weekdays_only: false,
            periods: [
              { start_time: '09:00', end_time: '23:00', multiplier: 1.2 },
              { start_time: '23:00', end_time: '09:00', multiplier: 0.7 },
            ],
          },
        },
      ],
      model_mapping: {},
      apply_pricing_to_account_stats: false,
      account_stats_pricing_rules: [],
      created_at: at(-5 * DAY),
      updated_at: at(-3600_000),
    },
  ]

  const platformPreviewModels: Record<string, string[]> = {
    anthropic: ['claude-sonnet-4-6', 'claude-opus-4-6', 'claude-haiku-4-5'],
    openai: ['gpt-5', 'gpt-5-mini', 'o4-mini'],
    gemini: ['gemini-2.5-pro', 'gemini-2.5-flash'],
    deepseek: ['deepseek-chat', 'deepseek-reasoner'],
  }

  const defaultModelPricingMap: Record<string, ModelDefaultPricing> = {
    'claude-sonnet-4-6': {
      found: true,
      input_price: 0.000003,
      output_price: 0.000015,
      cache_write_price: 0.00000375,
      cache_read_price: 0.0000003,
    },
    'gpt-5': {
      found: true,
      input_price: 0.00000125,
      output_price: 0.00001,
      cache_read_price: 0.000000125,
    },
  }

  const duplicateAccountIdempotency = new Map<string, SubsiteSelfOperatedAccount>()
  const duplicateGroupIdempotency = new Map<string, SubsiteSelfOperatedGroup>()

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

  const orderUsers: Record<number, { user_email: string; user_name: string }> = {
    910001: { user_email: 'sub-user-1@example.test', user_name: '分站下级一' },
    910002: { user_email: 'sub-user-2@example.test', user_name: '分站下级二' },
  }
  const makeOrder = (
    id: number,
    userId: 910001 | 910002,
    createdOffsetMs: number,
    paidOffsetDeltaMs: number | null,
    overrides: Partial<SubsiteOrderItem> & Pick<SubsiteOrderItem, 'amount' | 'pay_amount' | 'currency' | 'payment_type' | 'status'>,
  ): SubsiteOrderItem => ({
    id, out_trade_no: `SUB-DEMO-2026-00${id - 700}`, user_id: userId, ...orderUsers[userId],
    order_type: 'balance', fee_rate: 0, refund_amount: 0, subsite_commission_reversed: 0,
    created_at: at(createdOffsetMs), expires_at: at(createdOffsetMs + 30 * MIN_MS),
    ...(paidOffsetDeltaMs !== null ? { paid_at: at(createdOffsetMs + paidOffsetDeltaMs), completed_at: at(createdOffsetMs + paidOffsetDeltaMs + 5_000) } : {}),
    ...overrides,
  })
  const orders: SubsiteOrderItem[] = [
    makeOrder(701, 910001, -3 * DAY, 120_000, { amount: 14, pay_amount: 100, currency: 'CNY', payment_type: 'alipay', status: 'COMPLETED' }),
    makeOrder(702, 910002, -2 * DAY, 90_000, { amount: 25, pay_amount: 25, fee_rate: 2.5, currency: 'USD', payment_type: 'stripe', status: 'REFUND_REQUESTED', refund_amount: 10, settled_refund_amount: 0, refund_decision: 'pending', refund_requested_at: at(-HOUR_MS), refund_requested_by: 'subsite_owner', refund_request_reason: 'Duplicate top-up' }),
    makeOrder(703, 910001, -5 * DAY, 60_000, { amount: 28, pay_amount: 200, currency: 'CNY', payment_type: 'wxpay', status: 'PARTIALLY_REFUNDED', refund_amount: 8, settled_refund_amount: 8, refund_decision: 'rejected', refund_rejected_at: at(-12 * HOUR_MS), refund_reject_reason: '补充退款申请超出客户当前可用余额，请先线下核对后再提交', refund_reason: 'Partial adjustment', refund_at: at(-DAY), subsite_commission_reversed: 1.6 }),
    makeOrder(704, 910001, -4 * DAY, 80_000, { amount: 15, pay_amount: 15, currency: 'USD', payment_type: 'stripe', status: 'REFUND_PENDING', refund_amount: 15, refund_reason: 'Gateway async refund' }),
    makeOrder(705, 910002, -6 * DAY, 110_000, { amount: 7, pay_amount: 50, currency: 'CNY', payment_type: 'epusdt', status: 'REFUND_FAILED', failed_reason: 'Upstream gateway timeout' }),
    makeOrder(706, 910002, -10 * MIN_MS, null, { order_type: 'subscription', amount: 10, pay_amount: 68, currency: 'CNY', payment_type: 'alipay', status: 'PENDING' }),
  ]

  const mkOrderAudit = (id: number, action: string, detail: Record<string, unknown>, operator: string, created_at: string): SubsiteOrderAuditLog => ({
    id, action, detail: JSON.stringify(detail), operator, created_at,
  })
  const orderAuditLogs = new Map<number, SubsiteOrderAuditLog[]>([
    [701, [mkOrderAudit(9701, 'PAYMENT_SUCCEEDED', { paymentType: 'alipay', creditedAmount: 14 }, 'provider', at(-3 * DAY + 125_000))]],
    [702, [mkOrderAudit(9702, 'REFUND_REQUESTED', { refundAmount: 10, reason: 'Duplicate top-up' }, 'user:910002', at(-HOUR_MS))]],
    [703, [
      mkOrderAudit(9706, 'REFUND_REJECTED', { requestedAmount: 20, priorRefundedAmount: 8, restoredStatus: 'PARTIALLY_REFUNDED', reason: '补充退款申请超出客户当前可用余额，请先线下核对后再提交' }, 'platform_admin', at(-12 * HOUR_MS)),
      mkOrderAudit(9703, 'REFUND_SUCCESS', { refundAmount: 8, balanceDeducted: 8, reason: 'Partial adjustment' }, 'platform_admin', at(-DAY)),
    ]],
    [704, [mkOrderAudit(9704, 'REFUND_PENDING', { refundAmount: 15, balanceDeducted: 15, reason: 'Gateway async refund' }, 'provider', at(-30 * MIN_MS))]],
    [705, [mkOrderAudit(9705, 'REFUND_FAILED', { amount: 7, error: 'Upstream gateway timeout' }, 'provider', at(-20 * MIN_MS))]],
  ])
  const refundRequestIdemp = new Map<
    string,
    { orderId: number; amount: number; reason: string; result: SubsiteOrderRefundRequestResult }
  >()
  const clawbackIdemp = new Map<
    string,
    {
      channel: 'bonus' | 'balance'
      userId: number
      zeroOut: boolean
      requestedAmount: number
      reason: string
      result: SubsiteUserBonusClawbackResult | SubsiteUserBalanceClawbackResult
    }
  >()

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
    {
      id: 803,
      subsite_id: 101,
      subsite_name: 'Partner Demo AI',
      source_type: 'main_site_invite_rebate',
      source_ref_id: 'aff:demo-order-803',
      user_id: 900101,
      user_email: 'invitee-one@example.test',
      group_id: 0,
      group_name: '',
      billed_amount: 18.0,
      platform_cost: 0,
      spread_amount: 3.6,
      status: 'thawed',
      thaw_at: at(-DAY),
      created_at: at(-5 * DAY),
    },
    {
      id: 804,
      subsite_id: 101,
      subsite_name: 'Partner Demo AI',
      source_type: 'affiliate_wallet_merge',
      source_ref_id: 'aff:wallet-merge-101',
      user_id: ownerUser.id,
      user_email: ownerUser.email,
      group_id: 0,
      group_name: '',
      billed_amount: 0,
      platform_cost: 0,
      spread_amount: 18.64,
      status: 'settled',
      thaw_at: at(-10 * DAY),
      created_at: at(-10 * DAY),
    },
    {
      id: 805,
      subsite_id: 101,
      subsite_name: 'Partner Demo AI',
      source_type: 'affiliate_rebate_reversal',
      source_ref_id: 'aff:reversal-805',
      user_id: 900102,
      user_email: 'invitee-two@example.test',
      group_id: 0,
      group_name: '',
      billed_amount: 0,
      platform_cost: 0,
      spread_amount: -1.2,
      status: 'settled',
      thaw_at: at(-3 * DAY),
      created_at: at(-3 * DAY),
    },
  ]

  const redeemCodes: Array<SubsiteRedeemCode & { full_code?: string; used_by_username?: string | null }> = [
    {
      id: 901,
      code: 'SUB-DEMO****',
      full_code: 'SUB-DEMO-CODE-901',
      value: 10,
      status: 'unused',
      notes: '演示活动码',
      expires_at: at(20 * DAY),
      created_at: at(-2 * DAY),
    },
    {
      id: 902,
      code: 'SUB-USED****',
      full_code: 'SUB-USED-CODE-902',
      value: 25,
      status: 'used',
      used_by_user_id: 910001,
      used_by_username: '分站下级一',
      used_by_email: 'sub-user-1@example.test',
      used_at: at(-6 * 3600_000),
      notes: '老客户专属充值码',
      expires_at: at(15 * DAY),
      created_at: at(-4 * DAY),
    },
    {
      id: 903,
      code: 'SUB-EXP9****',
      full_code: 'SUB-EXP9-CODE-903',
      value: 5,
      status: 'expired',
      notes: '过期测试码',
      expires_at: at(-DAY),
      created_at: at(-31 * DAY),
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

  const makeUsageRow = (
    id: number,
    overrides: Partial<AdminUsageLog> & Pick<AdminUsageLog, 'user_id' | 'api_key_id' | 'model' | 'group_id' | 'input_tokens' | 'output_tokens' | 'input_cost' | 'output_cost' | 'total_cost' | 'actual_cost' | 'owner_cost' | 'rate_multiplier' | 'duration_ms' | 'first_token_ms' | 'inbound_endpoint' | 'user_agent' | 'ip_address' | 'created_at' | 'user_summary' | 'api_key_summary' | 'group_summary'>,
  ): AdminUsageLog => ({
    id, account_id: null, subscription_id: null,
    request_id: `req_subsite_demo_${id}`, response_request_id: `req_subsite_demo_${id}`,
    client_request_id: `req_subsite_demo_${id}`, response_msg_id: `msg_subsite_demo_${id}`,
    cache_creation_tokens: 0, cache_read_tokens: 0, cache_creation_5m_tokens: 0, cache_creation_1h_tokens: 0,
    cache_creation_cost: 0, cache_read_cost: 0, long_context_billing_applied: false, billing_type: 0,
    billing_mode: 'token', request_type: 'stream', stream: true, native_compaction_v2: false,
    image_count: 0, image_size: null, image_input_size: null, image_output_size: null,
    image_size_source: null, image_size_breakdown: null, image_input_tokens: 0, image_input_cost: 0,
    image_output_tokens: 0, image_output_cost: 0, cache_ttl_overridden: false, upstream_endpoint: null,
    ...overrides,
  })
  const subsiteUsageLogs: AdminUsageLog[] = [
    makeUsageRow(7001, {
      user_id: 910001, api_key_id: 401, model: 'claude-sonnet-4-6', group_id: defaultGrpId,
      input_tokens: 1850, output_tokens: 640, cache_read_tokens: 420, input_cost: 0.00555, output_cost: 0.0096,
      cache_read_cost: 0.00045, total_cost: 0.0156, actual_cost: 0.0195, owner_cost: 0.0156,
      rate_multiplier: subsiteGroups[0]?.rate_multiplier ?? 1.25, duration_ms: 1420, first_token_ms: 310,
      inbound_endpoint: '/v1/messages', user_agent: 'ClaudeCode/2.1.0', ip_address: '198.51.100.12', created_at: at(-20 * MIN_MS),
      user_summary: { id: 910001, email: 'sub-user-1@example.test', username: '分站下级一' },
      api_key_summary: { id: 401, name: '生产应用密钥' }, group_summary: { id: defaultGrpId, name: defaultGrpName },
    }),
    makeUsageRow(7002, {
      user_id: 910002, api_key_id: 402, response_msg_id: null, model: 'gpt-5', group_id: 8102,
      input_tokens: 920, output_tokens: 310, input_cost: 0.0046, output_cost: 0.0046, total_cost: 0.0092,
      actual_cost: 0.01104, owner_cost: 0.0092, rate_multiplier: 1.2, request_type: 'sync', stream: false,
      duration_ms: 890, first_token_ms: 480, inbound_endpoint: '/v1/responses', user_agent: 'CodexCLI/1.0',
      ip_address: '198.51.100.24', created_at: at(-2 * HOUR_MS),
      user_summary: { id: 910002, email: 'sub-user-2@example.test', username: '分站下级二' },
      api_key_summary: { id: 402, name: '开发测试密钥' }, group_summary: { id: 8102, name: '自营 GPT 余额高速线' },
    }),
    makeUsageRow(7003, {
      user_id: 910001, api_key_id: 401, subscription_id: 1, model: 'claude-opus-4-6', group_id: defaultGrpId,
      input_tokens: 1400, output_tokens: 480, cache_read_tokens: 120, input_cost: 0.021, output_cost: 0.036,
      cache_read_cost: 0.00018, total_cost: 0.05718, actual_cost: 0.071475, owner_cost: 0.04765,
      rate_multiplier: subsiteGroups[0]?.rate_multiplier ?? 1.25, billing_type: 1, native_compaction_v2: true,
      duration_ms: 1180, first_token_ms: 290, inbound_endpoint: '/v1/messages', user_agent: 'ClaudeCode/2.1.0',
      ip_address: '198.51.100.12', created_at: at(-40 * MIN_MS),
      user_summary: { id: 910001, email: 'sub-user-1@example.test', username: '分站下级一' },
      api_key_summary: { id: 401, name: '生产应用密钥' }, group_summary: { id: defaultGrpId, name: defaultGrpName },
    }),
  ]

  function filterSubsiteUsage(query: URLSearchParams): AdminUsageLog[] {
    const startRaw = query.get('start_date')
    const endRaw = query.get('end_date')
    const startMs = startRaw ? Date.parse(startRaw.includes('T') ? startRaw : `${startRaw}T00:00:00`) : Number.NEGATIVE_INFINITY
    const endMs = endRaw ? Date.parse(endRaw.includes('T') ? endRaw : `${endRaw}T23:59:59.999`) : Number.POSITIVE_INFINITY
    const userId = Number(query.get('user_id') || 0)
    const apiKeyId = Number(query.get('api_key_id') || 0)
    const groupId = Number(query.get('group_id') || 0)
    const model = (query.get('model') || '').trim().toLowerCase()
    const requestId = (query.get('request_id') || '').trim().toLowerCase()
    const streamRaw = query.get('stream')
    const compactionRaw = (query.get('native_compaction_v2') || '').trim().toLowerCase()
    const billingTypeRaw = query.get('billing_type')
    return subsiteUsageLogs.filter((row) => {
      const ts = Date.parse(row.created_at)
      if (!Number.isNaN(startMs) && ts < startMs) return false
      if (!Number.isNaN(endMs) && ts > endMs) return false
      if (userId > 0 && row.user_id !== userId) return false
      if (apiKeyId > 0 && row.api_key_id !== apiKeyId) return false
      if (groupId > 0 && row.group_id !== groupId) return false
      if (model && !row.model.toLowerCase().includes(model)) return false
      if (requestId && !String(row.request_id || '').toLowerCase().includes(requestId)) return false
      if (streamRaw === 'true' && !row.stream) return false
      if (streamRaw === 'false' && row.stream) return false
      if ((compactionRaw === 'true' || compactionRaw === '1') && !row.native_compaction_v2) return false
      if ((compactionRaw === 'false' || compactionRaw === '0') && Boolean(row.native_compaction_v2)) return false
      if (billingTypeRaw !== null && billingTypeRaw !== '') {
        const billingType = Number(billingTypeRaw)
        if (!Number.isNaN(billingType) && row.billing_type !== billingType) return false
      }
      return true
    })
  }

  function safeCsvCell(value: unknown): string {
    const raw = String(value ?? '')
    const neutralized = /^[=+\-@\t\r]/.test(raw) ? `'${raw}` : raw
    return `"${neutralized.replace(/"/g, '""')}"`
  }

  function exportUsageCsv(query: URLSearchParams): string {
    const rows = filterSubsiteUsage(query)
    const header = [
      'id',
      'created_at',
      'user_email',
      'api_key_name',
      'model',
      'group_name',
      'inbound_endpoint',
      'stream',
      'input_tokens',
      'output_tokens',
      'cache_read_tokens',
      'cache_creation_tokens',
      'rate_multiplier',
      'total_cost',
      'actual_cost',
      'duration_ms',
      'request_id',
      'ip_address',
    ]
    const lines = [
      header.join(','),
      ...rows.map((r) =>
        [
          r.id,
          safeCsvCell(r.created_at),
          safeCsvCell(r.user_summary?.email || ''),
          safeCsvCell(r.api_key_summary?.name || ''),
          safeCsvCell(r.model),
          safeCsvCell(r.group_summary?.name || ''),
          safeCsvCell(r.inbound_endpoint || ''),
          r.stream ? 'stream' : 'sync',
          r.input_tokens,
          r.output_tokens,
          r.cache_read_tokens,
          r.cache_creation_tokens,
          r.rate_multiplier ?? 1,
          r.total_cost.toFixed(6),
          r.actual_cost.toFixed(6),
          r.duration_ms ?? 0,
          safeCsvCell(r.request_id || ''),
          safeCsvCell(r.ip_address || ''),
        ].join(','),
      ),
    ]
    return `\ufeff${lines.join('\r\n')}\r\n`
  }

  const makeApplication = (
    overrides: Partial<SubsiteApplication> & Pick<SubsiteApplication, 'id' | 'user_id' | 'user_email' | 'user_username' | 'site_name' | 'apply_reason' | 'status' | 'qualification_type' | 'total_recharged_snapshot' | 'fee_amount' | 'created_at' | 'updated_at'>,
  ): SubsiteApplication => ({
    threshold_snapshot: 1000, fee_paid_at: null, fee_ref_id: '', fee_refunded_at: null,
    refund_ref_id: '', subsite_id: null, reviewed_by: null, reviewed_at: null, review_note: '',
    ...overrides,
  })
  const applications: SubsiteApplication[] = [
    makeApplication({
      id: 3003, user_id: 900303, user_email: 'nebula-applicant@example.test', user_username: 'NebulaOwner',
      site_name: 'Nebula AI Relay', apply_reason: '计划面向前端与 AI 工具开发团队提供稳定的 Claude / GPT 接口分站，预计首月活跃用户 80+。',
      status: 'pending', qualification_type: 'balance_fee', total_recharged_snapshot: 240, fee_amount: 188,
      fee_paid_at: at(-3 * HOUR_MS), fee_ref_id: 'subsite-app-fee:900303:demo01', created_at: at(-3 * HOUR_MS), updated_at: at(-3 * HOUR_MS),
    }),
    makeApplication({
      id: 3002, user_id: 900302, user_email: 'rejected-applicant@example.test', user_username: 'StudioRetry',
      site_name: 'Orion Proxy Studio', apply_reason: '面向内部研发小组提供测试聚合网关。',
      status: 'rejected', qualification_type: 'balance_fee', total_recharged_snapshot: 120, fee_amount: 188,
      fee_paid_at: at(-4 * DAY), fee_ref_id: 'subsite-app-fee:900302:demo02', fee_refunded_at: at(-3 * DAY),
      refund_ref_id: 'subsite-app-refund:3002', reviewed_by: 1, reviewed_at: at(-3 * DAY),
      review_note: '请补充具体域名规划与预期日调用量说明后再提交。', created_at: at(-4 * DAY), updated_at: at(-3 * DAY),
    }),
    makeApplication({
      id: 3001, user_id: ownerUser.id, user_email: ownerUser.email, user_username: ownerUser.username,
      site_name: 'Partner Demo AI', apply_reason: '主站历史累计充值已达标，申请开通品牌演示分站。',
      status: 'approved', qualification_type: 'cumulative_recharge', total_recharged_snapshot: 1580, fee_amount: 0,
      subsite_id: 101, reviewed_by: 1, reviewed_at: at(-25 * DAY),
      review_note: '累计充值已达标，自动免开通费通过', created_at: at(-25 * DAY), updated_at: at(-25 * DAY),
    }),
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
      // Include one day where self-operated upstream cost exceeds wallet credited spread
      // so the negative diverging bar state is visually testable in local preview.
      const selfOpCost = i === 2 ? Number((spread + 1.45).toFixed(4)) : Number((spread * 0.35).toFixed(4))
      const estimatedNet = Number((spread - selfOpCost).toFixed(4))
      return {
        date,
        requests: 120 + i * 24,
        tokens: (120 + i * 24) * 1450,
        billed_amount: billed,
        spread_amount: spread,
        self_operated_upstream_cost: selfOpCost,
        estimated_net_profit: estimatedNet,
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
        show_rate_change_hints: showRateChangeHintsBySubsite.get(s.id) ?? true,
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
        ...({
          pending_withdrawal: s.pending_withdrawal ?? 0,
          total_withdrawn: s.total_withdrawn ?? 0,
        } as Record<string, number>),
      },
      stats: {
        total_users: downstreamUsers.length,
        active_users: downstreamUsers.filter((u) => u.status === 'active').length,
        today_new_users: 2,
        today_requests: 264,
        today_tokens: 382800,
        today_billed: 38.4,
        today_spread: 7.68,
        today_self_operated_upstream_cost: 2.688,
        today_estimated_net_profit: 4.992,
        today_recharge: 50,
        d7_requests: 1344,
        d7_billed: 197.4,
        d7_spread: 39.48,
        d7_self_operated_upstream_cost: 16.912,
        d7_estimated_net_profit: 22.568,
        d7_recharge: 200,
        d30_requests: 5120,
        d30_billed: 782.5,
        d30_spread: 156.5,
        d30_self_operated_upstream_cost: 54.775,
        d30_estimated_net_profit: 101.725,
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

  // ==================== Payout Accounts & Commission Withdrawals Mock State ====================
  const DEMO_TRC20_ADDRESS = 'TBXoTbWzjcYRJctYNGakstXYqrgjMP9gpR'
  const DEMO_ERC20_ADDRESS = '0x11223344556677889900aabbccddeeff00112233'
  const VALID_USDT_NETWORKS = new Set<AdminSubsiteUsdtNetwork>(['trc20', 'erc20', 'bep20', 'polygon', 'solana'])

  interface MockPayoutAccountState {
    usdt_network: AdminSubsiteUsdtNetwork | ''
    usdt_address: string
    usdt_label: string
    alipay_account_name: string
    alipay_qr_blob_key: string
    alipay_qr_mime: string
    alipay_qr_sha256: string
    alipay_qr_width: number
    alipay_qr_height: number
    alipay_qr_updated_at: string | null
    last_verified_method: string
    last_verified_at: string | null
    updated_at: string | null
  }

  interface MockWithdrawalRecord extends AdminSubsiteWithdrawalItem {
    source_type: 'subsite' | 'affiliate'
    owner_debt_balance?: number
    idempotency_key?: string
    snapshot_alipay_qr_blob_key?: string
  }

  function maskDemoEmail(email: string): string {
    const trimmed = (email || '').trim()
    const atIdx = trimmed.indexOf('@')
    if (atIdx <= 0) return 'd***@example.test'
    const local = trimmed.slice(0, atIdx)
    const domain = trimmed.slice(atIdx)
    const prefix = local.slice(0, Math.min(2, local.length))
    return `${prefix}***${domain}`
  }

  function validateDemoUsdtAddress(network: string, address: string): AdminSubsiteUsdtNetwork {
    const normNet = network.trim().toLowerCase() as AdminSubsiteUsdtNetwork
    if (!VALID_USDT_NETWORKS.has(normNet)) {
      throw new PreviewError(400, '不支持的 USDT 链网络', 'INVALID_USDT_NETWORK')
    }
    const cleanAddr = address.trim()
    const hasUnsafeChar = Array.from(cleanAddr).some((ch) => {
      const code = ch.charCodeAt(0)
      return code < 0x20 || code === 0x7f || ch === '\\'
    })
    if (!cleanAddr || hasUnsafeChar) {
      throw new PreviewError(400, '请输入有效的 USDT 收款地址', 'INVALID_USDT_ADDRESS')
    }
    if (normNet === 'trc20') {
      if (!/^T[1-9A-HJ-NP-Za-km-z]{33}$/.test(cleanAddr)) {
        throw new PreviewError(400, 'TRC20 地址须以 T 开头且为 34 位 Base58 字符串', 'INVALID_USDT_ADDRESS')
      }
    } else if (normNet === 'erc20' || normNet === 'bep20' || normNet === 'polygon') {
      if (!/^0x[0-9a-fA-F]{40}$/.test(cleanAddr) || /^0x0{40}$/.test(cleanAddr)) {
        throw new PreviewError(400, 'EVM 链地址须为 0x 开头的 42 位非零十六进制地址', 'INVALID_USDT_ADDRESS')
      }
    } else if (normNet === 'solana') {
      if (!/^[1-9A-HJ-NP-Za-km-z]{32,44}$/.test(cleanAddr)) {
        throw new PreviewError(400, 'Solana 地址格式无效', 'INVALID_USDT_ADDRESS')
      }
    }
    return normNet
  }

  function assertPayoutVerification(verifyMethodRaw: unknown, verifyCodeRaw: unknown): 'email_code' | 'totp' | 'passkey' {
    const method = typeof verifyMethodRaw === 'string' ? verifyMethodRaw.trim().toLowerCase() : ''
    if (method !== 'email_code' && method !== 'totp' && method !== 'passkey') {
      throw new PreviewError(400, '请先通过邮箱验证码或 2FA 完成安全验证', 'PAYOUT_VERIFICATION_REQUIRED')
    }
    if (method === 'email_code' || method === 'totp') {
      const code = typeof verifyCodeRaw === 'string' ? verifyCodeRaw.trim() : ''
      if (!/^\d{6}$/.test(code)) {
        throw new PreviewError(400, '请输入 6 位数字验证码', 'INVALID_VERIFY_CODE')
      }
    }
    return method
  }

  const payoutAccounts = new Map<number, MockPayoutAccountState>([
    [
      101,
      {
        usdt_network: 'trc20',
        usdt_address: DEMO_TRC20_ADDRESS,
        usdt_label: '主结算钱包 · 演示 TRC20',
        alipay_account_name: '陈演示（演示收款号）',
        alipay_qr_blob_key: 'seed-alipay-qr-current',
        alipay_qr_mime: 'image/png',
        alipay_qr_sha256: '4d9f1a8c2b7e6d5c3a1f0e8b9c7d6a5f4e3d2c1b0a9f8e7d6c5b4a3f2e1d0c9b',
        alipay_qr_width: 240,
        alipay_qr_height: 240,
        alipay_qr_updated_at: at(-3 * DAY),
        last_verified_method: 'totp',
        last_verified_at: at(-3 * DAY),
        updated_at: at(-3 * DAY),
      },
    ],
  ])

  function getOrCreatePayoutAccount(subsiteId: number): MockPayoutAccountState {
    let state = payoutAccounts.get(subsiteId)
    if (!state) {
      state = {
        usdt_network: '',
        usdt_address: '',
        usdt_label: '',
        alipay_account_name: '',
        alipay_qr_blob_key: '',
        alipay_qr_mime: '',
        alipay_qr_sha256: '',
        alipay_qr_width: 0,
        alipay_qr_height: 0,
        alipay_qr_updated_at: null,
        last_verified_method: '',
        last_verified_at: null,
        updated_at: null,
      }
      payoutAccounts.set(subsiteId, state)
    }
    return state
  }

  function hashMockPayoutVersion(payload: string): string {
    let h1 = 0x811c9dc5
    let h2 = 0x01000193
    for (let i = 0; i < payload.length; i++) {
      const ch = payload.charCodeAt(i)
      h1 ^= ch
      h1 = Math.imul(h1, 0x01000193)
      h2 ^= ch + i
      h2 = Math.imul(h2, 0x85ebca6b)
    }
    return `${(h1 >>> 0).toString(16).padStart(8, '0')}${(h2 >>> 0).toString(16).padStart(8, '0')}`
  }

  function computeMockPayoutVersion(method: 'usdt' | 'alipay', state: MockPayoutAccountState): string {
    if (method === 'usdt') {
      if (!state.usdt_network || !state.usdt_address) return ''
      return `usdt-${hashMockPayoutVersion(`${state.usdt_network}\0${state.usdt_address}\0${state.usdt_label}`)}`
    }
    if (!state.alipay_qr_blob_key || !state.alipay_qr_sha256) return ''
    return `alipay-${hashMockPayoutVersion(`${state.alipay_qr_blob_key}\0${state.alipay_qr_sha256}\0${state.alipay_account_name}`)}`
  }

  function serializePayoutAccount(subsiteId: number) {
    const state = getOrCreatePayoutAccount(subsiteId)
    return clone({
      usdt_configured: Boolean(state.usdt_network && state.usdt_address),
      usdt_network: state.usdt_network,
      usdt_address: state.usdt_address,
      usdt_label: state.usdt_label,
      usdt_version: computeMockPayoutVersion('usdt', state) || undefined,
      alipay_configured: Boolean(state.alipay_qr_blob_key),
      alipay_account_name: state.alipay_account_name,
      alipay_qr_mime: state.alipay_qr_mime || undefined,
      alipay_qr_sha256: state.alipay_qr_sha256 || undefined,
      alipay_qr_width: state.alipay_qr_width || undefined,
      alipay_qr_height: state.alipay_qr_height || undefined,
      alipay_qr_updated_at: state.alipay_qr_updated_at,
      alipay_version: computeMockPayoutVersion('alipay', state) || undefined,
      last_verified_method: state.last_verified_method || undefined,
      last_verified_at: state.last_verified_at,
      updated_at: state.updated_at,
      verification: {
        owner_email_masked: maskDemoEmail(ownerUser.email),
        email_available: false,
        totp_enabled: true,
        passkey_enabled: false,
      },
    })
  }

  const affiliatePayoutAccount: MockPayoutAccountState = {
    usdt_network: 'trc20',
    usdt_address: DEMO_TRC20_ADDRESS,
    usdt_label: '返利结算钱包 · 演示 TRC20',
    alipay_account_name: '林演示（返利收款）',
    alipay_qr_blob_key: 'seed-alipay-qr-aff-current',
    alipay_qr_mime: 'image/png',
    alipay_qr_sha256: '1a2b3c4d5e6f7a8b9c0d1e2f3a4b5c6d7e8f9a0b1c2d3e4f5a6b7c8d9e0f1a2b',
    alipay_qr_width: 240,
    alipay_qr_height: 240,
    alipay_qr_updated_at: at(-4 * DAY),
    last_verified_method: 'email_code',
    last_verified_at: at(-4 * DAY),
    updated_at: at(-4 * DAY),
  }

  function serializeAffiliatePayoutAccount() {
    const state = affiliatePayoutAccount
    return clone({
      usdt_configured: Boolean(state.usdt_network && state.usdt_address),
      usdt_network: state.usdt_network,
      usdt_address: state.usdt_address,
      usdt_label: state.usdt_label,
      usdt_version: computeMockPayoutVersion('usdt', state) || undefined,
      alipay_configured: Boolean(state.alipay_qr_blob_key),
      alipay_account_name: state.alipay_account_name,
      alipay_qr_mime: state.alipay_qr_mime || undefined,
      alipay_qr_sha256: state.alipay_qr_sha256 || undefined,
      alipay_qr_width: state.alipay_qr_width || undefined,
      alipay_qr_height: state.alipay_qr_height || undefined,
      alipay_qr_updated_at: state.alipay_qr_updated_at,
      alipay_version: computeMockPayoutVersion('alipay', state) || undefined,
      last_verified_method: state.last_verified_method || undefined,
      last_verified_at: state.last_verified_at,
      updated_at: state.updated_at,
      verification: {
        owner_email_masked: maskDemoEmail(ownerUser.email),
        email_available: true,
        totp_enabled: false,
        passkey_enabled: false,
      },
    })
  }

  let nextWithdrawalId = 7204
  const makeWithdrawal = (
    overrides: Partial<MockWithdrawalRecord> & Pick<MockWithdrawalRecord, 'id' | 'request_no' | 'amount' | 'payout_method' | 'owner_note' | 'status' | 'created_at' | 'updated_at'>,
  ): MockWithdrawalRecord => ({
    source_type: 'subsite',
    subsite_id: 101, subsite_name: 'Partner Demo AI', owner_user_id: ownerUser.id,
    owner_email: ownerUser.email, owner_username: ownerUser.username, owner_debt_balance: 0,
    snapshot_usdt_network: '', snapshot_usdt_address: '', snapshot_usdt_label: '',
    snapshot_alipay_account_name: '', has_snapshot_alipay_qr: false,
    reviewed_by: null, reviewed_at: null, paid_by: null, paid_at: null,
    payout_reference: '', admin_note: '', reject_reason: '',
    ...overrides,
  })
  const withdrawals: MockWithdrawalRecord[] = [
    makeWithdrawal({
      id: 7101, request_no: 'WD202612080001', amount: 128.5, payout_method: 'alipay',
      snapshot_alipay_account_name: '陈演示（演示收款号）', has_snapshot_alipay_qr: true,
      snapshot_alipay_qr_mime: 'image/png', snapshot_alipay_qr_sha256: '4d9f1a8c2b7e6d5c3a1f0e8b9c7d6a5f4e3d2c1b0a9f8e7d6c5b4a3f2e1d0c9b',
      snapshot_alipay_qr_blob_key: 'seed-alipay-qr-7101', owner_note: '12 月第一周分润结算，请扫描支付宝收款码打款',
      status: 'pending', created_at: at(-2 * HOUR_MS), updated_at: at(-2 * HOUR_MS),
    }),
    makeWithdrawal({
      id: 7102, request_no: 'WD202612080002', amount: 260.0, payout_method: 'usdt',
      snapshot_usdt_network: 'trc20', snapshot_usdt_address: DEMO_TRC20_ADDRESS, snapshot_usdt_label: '主结算钱包 · 演示 TRC20',
      owner_note: '请核对 TRC20 链后打款，谢谢', status: 'pending', created_at: at(-5 * HOUR_MS), updated_at: at(-5 * HOUR_MS),
    }),
    makeWithdrawal({
      id: 7103, request_no: 'WD202612070003', amount: 95.0, payout_method: 'usdt',
      snapshot_usdt_network: 'erc20', snapshot_usdt_address: DEMO_ERC20_ADDRESS, snapshot_usdt_label: '以太坊结算钱包 · 演示',
      owner_note: 'ERC20 通道提现测试', status: 'approved', reviewed_by: 1, reviewed_by_email: 'admin-preview@example.test',
      reviewed_at: at(-18 * HOUR_MS), admin_note: '账目核对无误，等待财务批复打款', created_at: at(-DAY), updated_at: at(-18 * HOUR_MS),
    }),
    makeWithdrawal({
      id: 7104, request_no: 'WD202612040004', amount: 420.0, payout_method: 'usdt',
      snapshot_usdt_network: 'trc20', snapshot_usdt_address: DEMO_TRC20_ADDRESS, snapshot_usdt_label: '主结算钱包 · 演示 TRC20',
      owner_note: '11 月下旬佣金结算', status: 'paid', reviewed_by: 1, reviewed_by_email: 'admin-preview@example.test',
      reviewed_at: at(-4 * DAY + HOUR_MS), paid_by: 1, paid_by_email: 'admin-preview@example.test',
      paid_at: at(-4 * DAY + 2 * HOUR_MS), payout_reference: 'demo-tx-trc20-9a8b7c6d5e4f3a2b1c0d9e8f7a6b5c4d',
      admin_note: 'TRC20 已人工转账完成', created_at: at(-4 * DAY), updated_at: at(-4 * DAY + 2 * HOUR_MS),
    }),
    makeWithdrawal({
      id: 7105, request_no: 'WD202612010005', amount: 50.0, payout_method: 'alipay',
      snapshot_alipay_account_name: '陈演示（旧收款码）', has_snapshot_alipay_qr: true,
      snapshot_alipay_qr_mime: 'image/png', snapshot_alipay_qr_sha256: '7e6d5c4b3a291817161514131211100f0e0d0c0b0a09080706050403020100ff',
      snapshot_alipay_qr_blob_key: 'seed-alipay-qr-7105', owner_note: '首次支付宝提现试单',
      status: 'rejected', reviewed_by: 1, reviewed_by_email: 'admin-preview@example.test',
      reviewed_at: at(-7 * DAY + 90 * MIN_MS), admin_note: '图片边缘被裁切',
      reject_reason: '收款码图片裁剪不完整无法识别，请重新上传高清完整原图后再提交申请',
      created_at: at(-7 * DAY), updated_at: at(-7 * DAY + 90 * MIN_MS),
    }),
    makeWithdrawal({
      id: 7201, request_no: 'AW202612180001', source_type: 'affiliate', subsite_id: 0, subsite_name: '',
      owner_user_id: ownerUser.id, owner_email: ownerUser.email, owner_username: ownerUser.username,
      owner_debt_balance: 0, amount: 12.5, payout_method: 'usdt',
      snapshot_usdt_network: 'trc20', snapshot_usdt_address: DEMO_TRC20_ADDRESS, snapshot_usdt_label: '返利结算钱包 · 演示 TRC20',
      owner_note: '12 月邀请返利提现申请', status: 'pending', created_at: at(-3 * HOUR_MS), updated_at: at(-3 * HOUR_MS),
    }),
    makeWithdrawal({
      id: 7202, request_no: 'AW202612140002', source_type: 'affiliate', subsite_id: 0, subsite_name: '',
      owner_user_id: 900105, owner_email: 'aff-debt-user@example.test', owner_username: '存在欠款返利用户',
      owner_debt_balance: 15.0, amount: 35.0, payout_method: 'alipay',
      snapshot_alipay_account_name: '林演示（返利收款）', has_snapshot_alipay_qr: true,
      snapshot_alipay_qr_mime: 'image/png', snapshot_alipay_qr_sha256: '9c8b7a6f5e4d3c2b1a0f9e8d7c6b5a4f3e2d1c0b9a8f7e6d5c4b3a2f1e0d9c8b',
      snapshot_alipay_qr_blob_key: 'seed-alipay-qr-7202',
      owner_note: '邀请返利支付宝提现（存在欠款示例）', status: 'pending', created_at: at(-6 * HOUR_MS), updated_at: at(-6 * HOUR_MS),
    }),
    makeWithdrawal({
      id: 7203, request_no: 'AW202612060003', source_type: 'affiliate', subsite_id: 0, subsite_name: '',
      owner_user_id: ownerUser.id, owner_email: ownerUser.email, owner_username: ownerUser.username,
      owner_debt_balance: 0, amount: 42.0, payout_method: 'usdt',
      snapshot_usdt_network: 'trc20', snapshot_usdt_address: DEMO_TRC20_ADDRESS, snapshot_usdt_label: '返利结算钱包 · 演示 TRC20',
      owner_note: '上月邀请返利提现', status: 'paid',
      reviewed_by: 1, reviewed_by_email: 'admin-preview@example.test', reviewed_at: at(-6 * DAY + HOUR_MS),
      paid_by: 1, paid_by_email: 'admin-preview@example.test', paid_at: at(-6 * DAY + 2 * HOUR_MS),
      payout_reference: 'demo-tx-aff-trc20-001', admin_note: '返利提现已人工打款',
      created_at: at(-6 * DAY), updated_at: at(-6 * DAY + 2 * HOUR_MS),
    }),
  ]

  function resolveLiveWithdrawalDebt(rec: MockWithdrawalRecord): number {
    if (rec.source_type === 'subsite') {
      const sub = subsites.find((item) => item.id === rec.subsite_id)
      return sub ? sub.debt_balance : (rec.owner_debt_balance ?? 0)
    }
    if (rec.owner_user_id === ownerUser.id && affiliateDetail) {
      return affiliateDetail.debt_balance ?? 0
    }
    return rec.owner_debt_balance ?? 0
  }

  function serializeWithdrawal(rec: MockWithdrawalRecord): AdminSubsiteWithdrawalItem & { source_type: 'subsite' | 'affiliate'; owner_debt_balance: number } {
    const { idempotency_key: _ik, snapshot_alipay_qr_blob_key: _bk, ...dto } = rec
    return clone({
      ...dto,
      source_type: rec.source_type,
      owner_debt_balance: resolveLiveWithdrawalDebt(rec),
    })
  }

  function serializeOwnerWithdrawal(rec: MockWithdrawalRecord) {
    const { idempotency_key: _ik, snapshot_alipay_qr_blob_key: _bk, admin_note: _an, ...dto } = rec
    return clone(dto)
  }

  function buildAdminWithdrawalsSummary(sourceFilter = ''): AdminWithdrawalSummary {
    const normalizedFilter = sourceFilter === 'subsite' || sourceFilter === 'affiliate' ? sourceFilter : ''
    let pendingCount = 0
    let approvedCount = 0
    let pendingAmount = 0
    let approvedAmount = 0
    let paidTotalAmount = 0
    let subsitePendingCount = 0
    let affiliatePendingCount = 0
    for (const item of withdrawals) {
      if (item.status === 'pending') {
        if (item.source_type === 'affiliate') affiliatePendingCount += 1
        else subsitePendingCount += 1
      }
      if (normalizedFilter && item.source_type !== normalizedFilter) continue
      if (item.status === 'pending') {
        pendingCount += 1
        pendingAmount += item.amount
      } else if (item.status === 'approved') {
        approvedCount += 1
        approvedAmount += item.amount
      } else if (item.status === 'paid') {
        paidTotalAmount += item.amount
      }
    }
    return {
      pending_count: pendingCount,
      approved_count: approvedCount,
      pending_amount: Number(pendingAmount.toFixed(4)),
      approved_amount: Number(approvedAmount.toFixed(4)),
      paid_total_amount: Number(paidTotalAmount.toFixed(4)),
      subsite_pending_count: subsitePendingCount,
      affiliate_pending_count: affiliatePendingCount,
    }
  }

  function refundWithdrawalToWallet(sub: AdminSubsiteItem, amount: number, requestNo: string, suffix: 'cancel' | 'reject') {
    sub.pending_withdrawal = Math.max(0, Number(((sub.pending_withdrawal ?? 0) - amount).toFixed(4)))
    let remaining = amount
    if (sub.debt_balance > 0) {
      const offset = Math.min(sub.debt_balance, remaining)
      sub.debt_balance = Number((sub.debt_balance - offset).toFixed(4))
      remaining = Number((remaining - offset).toFixed(4))
    }
    if (remaining > 0) {
      sub.available_commission = Number((sub.available_commission + remaining).toFixed(4))
    }
    ledger.unshift({
      id: nextId++,
      subsite_id: sub.id,
      subsite_name: sub.site_name,
      source_type: 'withdrawal_refund' as SubsiteCommissionLedgerItem['source_type'],
      source_ref_id: `${requestNo}:${suffix}`,
      user_id: sub.owner_user_id,
      user_email: sub.owner_email,
      group_id: 0,
      group_name: '',
      billed_amount: 0,
      platform_cost: 0,
      spread_amount: amount,
      status: 'settled',
      thaw_at: new Date().toISOString(),
      created_at: new Date().toISOString(),
    })
  }

  function buildOwnerWalletSnapshot(sub: AdminSubsiteItem) {
    return {
      frozen_commission: sub.frozen_commission,
      available_commission: sub.available_commission,
      pending_withdrawal: sub.pending_withdrawal ?? 0,
      total_withdrawn: sub.total_withdrawn ?? 0,
      total_earned: sub.total_earned,
      debt_balance: sub.debt_balance,
      owner_balance: ownerUser.balance,
    }
  }

  function uploadPayoutAlipayQR(input: {
    mime: string
    sha256: string
    width: number
    height: number
    alipay_account_name?: string
    verify_method: string
    verify_code?: string
    blobKey: string
  }) {
    const s = ownerSubsite()
    if (s.status !== 'active') {
      throw new PreviewError(403, '分站状态异常，无法修改收款配置')
    }
    const verifyMethod = assertPayoutVerification(input.verify_method, input.verify_code)
    const state = getOrCreatePayoutAccount(s.id)
    const nowIso = new Date().toISOString()
    if (typeof input.alipay_account_name === 'string') {
      state.alipay_account_name = input.alipay_account_name.trim().slice(0, 80)
    }
    state.alipay_qr_blob_key = input.blobKey
    state.alipay_qr_mime = input.mime
    state.alipay_qr_sha256 = input.sha256
    state.alipay_qr_width = input.width
    state.alipay_qr_height = input.height
    state.alipay_qr_updated_at = nowIso
    state.last_verified_method = verifyMethod
    state.last_verified_at = nowIso
    state.updated_at = nowIso
    recordAudit(s.id, 'subsite.payout_account.alipay_qr.upload', 'payout_account', String(s.id), {
      verify_method: verifyMethod,
      mime: input.mime,
      sha256: input.sha256.slice(0, 12),
    })
    return serializePayoutAccount(s.id)
  }

  function getOwnerPayoutAlipayQRKey(): { blobKey: string; mime: string; sha256: string } | null {
    const state = getOrCreatePayoutAccount(ownerSubsite().id)
    if (!state.alipay_qr_blob_key) return null
    return {
      blobKey: state.alipay_qr_blob_key,
      mime: state.alipay_qr_mime || 'image/png',
      sha256: state.alipay_qr_sha256 || '',
    }
  }

  function uploadAffiliatePayoutAlipayQR(input: {
    mime: string
    sha256: string
    width: number
    height: number
    alipay_account_name?: string
    verify_method: string
    verify_code?: string
    blobKey: string
  }) {
    const verifyMethod = assertPayoutVerification(input.verify_method, input.verify_code)
    const nowIso = new Date().toISOString()
    if (typeof input.alipay_account_name === 'string') {
      affiliatePayoutAccount.alipay_account_name = input.alipay_account_name.trim().slice(0, 80)
    }
    affiliatePayoutAccount.alipay_qr_blob_key = input.blobKey
    affiliatePayoutAccount.alipay_qr_mime = input.mime
    affiliatePayoutAccount.alipay_qr_sha256 = input.sha256
    affiliatePayoutAccount.alipay_qr_width = input.width
    affiliatePayoutAccount.alipay_qr_height = input.height
    affiliatePayoutAccount.alipay_qr_updated_at = nowIso
    affiliatePayoutAccount.last_verified_method = verifyMethod
    affiliatePayoutAccount.last_verified_at = nowIso
    affiliatePayoutAccount.updated_at = nowIso
    return serializeAffiliatePayoutAccount()
  }

  function getAffiliatePayoutAlipayQRKey(): { blobKey: string; mime: string; sha256: string } | null {
    if (!affiliatePayoutAccount.alipay_qr_blob_key) return null
    return {
      blobKey: affiliatePayoutAccount.alipay_qr_blob_key,
      mime: affiliatePayoutAccount.alipay_qr_mime || 'image/png',
      sha256: affiliatePayoutAccount.alipay_qr_sha256 || '',
    }
  }

  function getWithdrawalAlipayQRKey(
    id: number,
    scope: boolean | 'admin' | 'subsite' | 'affiliate',
  ): { blobKey: string; mime: string } | null {
    const resolvedScope = scope === true ? 'admin' : scope === false ? 'subsite' : scope
    const s = ownerSubsite()
    const item = withdrawals.find((w) => {
      if (w.id !== id) return false
      if (resolvedScope === 'admin') return true
      if (resolvedScope === 'affiliate') return w.source_type === 'affiliate' && w.owner_user_id === ownerUser.id
      return w.source_type === 'subsite' && w.subsite_id === s.id
    })
    if (!item || !item.has_snapshot_alipay_qr || !item.snapshot_alipay_qr_blob_key) return null
    return {
      blobKey: item.snapshot_alipay_qr_blob_key,
      mime: item.snapshot_alipay_qr_mime || 'image/png',
    }
  }

  function runIdBatch(rawIds: unknown, handler: (id: number) => boolean | void): SubsiteBatchResult {
    const ids = Array.isArray(rawIds) ? rawIds.map(Number) : []
    const successIds: number[] = []
    const failedIds: number[] = []
    for (const id of ids) {
      if (handler(id) === false) failedIds.push(id)
      else successIds.push(id)
    }
    return {
      total: ids.length,
      success_count: successIds.length,
      failed_count: failedIds.length,
      success_ids: successIds,
      failed_ids: failedIds,
    }
  }

  const findSelfAccount = (id: number) =>
    findOr404(selfOperatedAccounts, (a) => a.id === id, '自营账号不存在', 'SUBSITE_SELF_OPERATED_ISOLATION')
  const findSelfGroup = (id: number) =>
    findOr404(selfOperatedGroups, (g) => g.id === id, '自营分组不存在', 'SUBSITE_SELF_OPERATED_ISOLATION')
  const findDownstreamUser = (id: number, reason?: string, msg = '下级用户不存在') =>
    findOr404(downstreamUsers, (u) => u.id === id, msg, reason)
  const findSubsite = (id: number, reason?: string) =>
    findOr404(subsites, (item) => item.id === id, '分站不存在', reason)
  const findWithdrawal = (id: number) =>
    findOr404(withdrawals, (w) => w.id === id, '提现申请不存在', 'WITHDRAWAL_NOT_FOUND')
  const resetCaptchaFields = (rec: MockSecurityRecord) => {
    Object.assign(rec, {
      captcha_provider: 'disabled' as const,
      turnstile_site_key: '', turnstile_secret_key: '',
      tencent_app_id: '', tencent_app_secret_key: '', tencent_cloud_secret_id: '', tencent_cloud_secret_key: '',
      aliyun_scene_id: '', aliyun_prefix: '', aliyun_access_key_id: '', aliyun_access_key_secret: '',
    })
  }
  const resetSmtpFields = (rec: MockSecurityRecord, mode: 'inherit_platform' | 'disabled' = 'inherit_platform') => {
    Object.assign(rec, {
      smtp_mode: mode, smtp_host: '', smtp_port: 587, smtp_username: '',
      smtp_from_email: '', smtp_from_name: '', smtp_use_tls: true, smtp_password: '',
    })
  }

  function settleBalanceClawback(sub: AdminSubsiteItem, u: SubsiteDownstreamUser, deduct: number) {
    const beforeBal = roundNum(u.balance, 8)
    const ownerNetFunded = roundNum(userOwnerNetFunded.get(u.id) ?? 0, 8)
    const afterBal = roundNum(Math.max(0, beforeBal - deduct), 8)
    const refundable = roundNum(Math.min(deduct, ownerNetFunded), 8)
    const forfeited = roundNum(Math.max(0, deduct - refundable), 8)
    const debtOffset = roundNum(Math.min(refundable, sub.debt_balance), 8)
    const ownerRefunded = roundNum(Math.max(0, refundable - debtOffset), 8)
    const nextNetFunded = roundNum(Math.max(0, ownerNetFunded - refundable), 8)
    u.balance = afterBal
    sub.debt_balance = roundNum(Math.max(0, sub.debt_balance - debtOffset), 8)
    ownerUser.balance = roundNum(ownerUser.balance + ownerRefunded, 8)
    userOwnerClawbackOut.set(u.id, roundNum((userOwnerClawbackOut.get(u.id) ?? 0) + refundable, 8))
    userOwnerNetFunded.set(u.id, nextNetFunded)
    return { beforeBal, afterBal, refundable, forfeited, debtOffset, ownerRefunded, nextNetFunded }
  }

  function validateSmtpPayload(body: Record<string, unknown>, includeToEmail = false) {
    const host = bodyTrim(body, 'smtp_host').toLowerCase()
    const port = Number(body.smtp_port || 0)
    const username = bodyTrim(body, 'smtp_username')
    const fromEmail = bodyTrim(body, 'smtp_from_email')
    const fromName = bodyTrim(body, 'smtp_from_name')
    const toEmail = includeToEmail ? bodyTrim(body, 'to_email') : ''
    const password = typeof body.smtp_password === 'string' ? body.smtp_password : ''
    const fields = includeToEmail ? [host, username, fromEmail, fromName, toEmail, password] : [host, username, fromEmail, fromName, password]
    if (fields.some((v) => /[\r\n\0]/.test(v))) {
      throw new PreviewError(400, 'SMTP 字段包含控制字符', 'SMTP_HEADER_INJECTION_REJECTED')
    }
    if (!host || !Number.isInteger(port) || port < 1 || port > 65535 || !fromEmail.includes('@')) {
      throw new PreviewError(400, 'SMTP 主机或端口无效', 'SUBSITE_SMTP_HOST_INVALID')
    }
    if (/^(127\.|10\.|192\.168\.|169\.254\.|localhost$)/i.test(host)) {
      throw new PreviewError(400, 'SMTP 目标地址被安全策略拦截', 'SMTP_TARGET_BLOCKED')
    }
    return { host, port, username, fromEmail, fromName, password, useTls: Boolean(body.smtp_use_tls) }
  }

  function parseProbeFlags(body: Record<string, unknown>, accType: string) {
    let probeEnabled = typeof body.probe_enabled === 'boolean' ? body.probe_enabled : undefined
    let rateSyncEnabled = typeof body.rate_sync_enabled === 'boolean' ? body.rate_sync_enabled : undefined
    if (rateSyncEnabled === true) {
      if (probeEnabled === false) {
        throw new PreviewError(400, '开启倍率自动同步需要先开启上游账单探针', 'UPSTREAM_BILLING_RATE_SYNC_REQUIRES_PROBE')
      }
      probeEnabled = true
    }
    if (probeEnabled === false) rateSyncEnabled = false
    if ((probeEnabled === true || rateSyncEnabled === true) && accType !== 'apikey') {
      throw new PreviewError(400, '仅 API Key 账号支持上游账单探针', 'UPSTREAM_BILLING_PROBE_ACCOUNT_INVALID')
    }
    return { probeEnabled, rateSyncEnabled }
  }

  function mergeAccountCreds(base: Record<string, unknown>, raw?: Record<string, unknown>) {
    const out = { ...base }
    if (!raw) return out
    if (typeof raw.base_url === 'string' && raw.base_url.trim()) out.base_url = raw.base_url.trim()
    if (typeof raw.custom_base_url === 'string' && raw.custom_base_url.trim()) out.custom_base_url = raw.custom_base_url.trim()
    if (raw.api_base_urls && typeof raw.api_base_urls === 'object' && !Array.isArray(raw.api_base_urls)) {
      out.api_base_urls = clone(raw.api_base_urls)
    }
    return out
  }

  function buildDefaultProbeSnapshot(rate: number, nowIso: string, nextIso: string) {
    return {
      status: 'ok' as const,
      received_at: nowIso,
      fresh_until: nextIso,
      last_attempt_at: nowIso,
      next_probe_at: nextIso,
      synced_rate_multiplier: rate,
      upstream_kind: 'standard_relay' as const,
      data: makeProbeData(rate, nowIso),
    }
  }

  function filterSelfAccounts(query: URLSearchParams, capSearch = false) {
    const rawSearch = queryLower(query, 'search')
    const search = capSearch ? rawSearch.slice(0, 100) : rawSearch
    const statusFilter = queryLower(query, 'status')
    const hasUpstreamBalance = ['1', 'true', 'yes', 'on'].includes(queryLower(query, 'has_upstream_balance'))
    const nowMs = Date.now()
    const isFuture = (iso?: string | null) => {
      if (!iso) return false
      const parsed = Date.parse(iso)
      return Number.isFinite(parsed) && parsed > nowMs
    }
    const matchesStatus = (a: SubsiteSelfOperatedAccount) => {
      if (!statusFilter) return true
      switch (statusFilter) {
        case 'active':
          return a.status === 'active' && a.schedulable && !isFuture(a.rate_limit_reset_at) && !isFuture(a.temp_unschedulable_until)
        case 'rate_limited':
          return a.status === 'active' && isFuture(a.rate_limit_reset_at) && !isFuture(a.temp_unschedulable_until)
        case 'overloaded':
          return a.status === 'active' && isFuture(a.overload_until)
        case 'temp_unschedulable':
          return a.status === 'active' && isFuture(a.temp_unschedulable_until)
        case 'unschedulable':
          return a.status === 'active' && !a.schedulable && !isFuture(a.rate_limit_reset_at) && !isFuture(a.temp_unschedulable_until)
        case 'expired':
          return typeof a.expires_at === 'number' && a.expires_at * 1000 <= nowMs
        case 'rate_sync_enabled':
          return a.type === 'apikey' && a.extra?.upstream_billing_rate_sync_enabled === true
        case 'probe_enabled':
          return a.type === 'apikey' && a.extra?.upstream_billing_probe_enabled === true
        case 'rate_sync_anomaly':
          return a.type === 'apikey' && Boolean(a.extra?.upstream_billing_probe?.rate_sync_rejected_reason)
        case 'rate_guard_paused':
          return !a.schedulable && Boolean(a.extra?.upstream_rate_guard_pause)
        case 'balance_paused':
          return !a.schedulable && Boolean(a.extra?.upstream_balance_pause)
        case 'balance_alerting':
          return a.type === 'apikey' && a.extra?.upstream_balance_alert_state?.alerting === true
        case 'quality_paused':
          return !a.schedulable && Boolean(a.extra?.quality_pauses && Object.keys(a.extra.quality_pauses).length > 0)
        case 'pool_mode':
          return a.pool_mode === true || (a.credentials as Record<string, unknown> | undefined)?.pool_mode === true
        default:
          return a.status.toLowerCase() === statusFilter
      }
    }
    return filterList(selfOperatedAccounts, query, {
      exact: {
        platform: (a) => a.platform.toLowerCase(),
        type: (a) => a.type.toLowerCase(),
      },
      extra: (a) =>
        matchesStatus(a) &&
        (!hasUpstreamBalance || (a.type === 'apikey' && typeof a.extra?.upstream_billing_probe?.balance?.data?.remaining === 'number')) &&
        (!search || a.name.toLowerCase().includes(search) || String(a.id) === search),
    })
  }

  function assertChannelGroupsOwned(reqGroupIds: number[], excludeChannelId?: number) {
    const ownedGroupIds = new Set(selfOperatedGroups.map((g) => g.id))
    if (reqGroupIds.some((gid) => !ownedGroupIds.has(gid))) {
      throw new PreviewError(403, '仅允许绑定本分站自营分组', 'SELF_OPERATED_CHANNEL_GROUP_NOT_OWNED')
    }
    const usedGroupIds = new Set(
      selfOperatedChannels.filter((c) => c.id !== excludeChannelId).flatMap((c) => c.group_ids || []),
    )
    if (reqGroupIds.some((gid) => usedGroupIds.has(gid))) {
      throw new PreviewError(409, '分组已绑定到其他自营通道', 'SELF_OPERATED_CHANNEL_GROUP_CONFLICT')
    }
  }

  function handle(
    method: string,
    path: string,
    query: URLSearchParams,
    body: Record<string, unknown>,
    headers: Record<string, string | undefined> = {},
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
    if (method === 'POST' && (path === '/api/v1/auth/handoff-exchange' || path === '/api/v1/auth/subsite-exchange')) {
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
            rebate_mode: defaultRebateMode,
            max_markup_ratio: 3,
            commission_freeze_days: defaultCommissionFreezeDays,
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

      // ==================== Owner Payout Account & Commission Withdrawals ====================
      if (path === '/api/v1/subsite-admin/payout-account') {
        if (method === 'GET') {
          return serializePayoutAccount(s.id)
        }
        if (method === 'PUT') {
          if (s.status !== 'active') {
            throw new PreviewError(403, '分站状态异常，无法修改收款配置')
          }
          const clearUsdt = body.clear_usdt === true
          const clearAlipay = body.clear_alipay_qr === true
          const hasUsdtUpdate =
            !clearUsdt &&
            (body.usdt_network !== undefined || body.usdt_address !== undefined || body.usdt_label !== undefined)
          let nextNetwork: AdminSubsiteUsdtNetwork | '' = ''
          let nextAddress = ''
          let nextLabel = ''
          if (hasUsdtUpdate) {
            const rawNet = typeof body.usdt_network === 'string' ? body.usdt_network : ''
            const rawAddr = typeof body.usdt_address === 'string' ? body.usdt_address : ''
            nextNetwork = validateDemoUsdtAddress(rawNet, rawAddr)
            nextAddress = rawAddr.trim()
            nextLabel = typeof body.usdt_label === 'string' ? body.usdt_label.trim().slice(0, 80) : ''
          }
          const verifyMethod = assertPayoutVerification(body.verify_method, body.verify_code)
          const state = getOrCreatePayoutAccount(s.id)
          const nowIso = new Date().toISOString()
          if (clearUsdt) {
            state.usdt_network = ''
            state.usdt_address = ''
            state.usdt_label = ''
          } else if (hasUsdtUpdate) {
            state.usdt_network = nextNetwork
            state.usdt_address = nextAddress
            state.usdt_label = nextLabel
          }
          if (clearAlipay) {
            state.alipay_qr_blob_key = ''
            state.alipay_qr_mime = ''
            state.alipay_qr_sha256 = ''
            state.alipay_qr_width = 0
            state.alipay_qr_height = 0
            state.alipay_qr_updated_at = null
            state.alipay_account_name = ''
          } else if (typeof body.alipay_account_name === 'string') {
            state.alipay_account_name = body.alipay_account_name.trim().slice(0, 80)
          }
          state.last_verified_method = verifyMethod
          state.last_verified_at = nowIso
          state.updated_at = nowIso
          recordAudit(s.id, 'subsite.payout_account.update', 'payout_account', String(s.id), {
            verify_method: verifyMethod,
            clear_usdt: clearUsdt || undefined,
            clear_alipay_qr: clearAlipay || undefined,
            usdt_network: hasUsdtUpdate ? nextNetwork : undefined,
          })
          return serializePayoutAccount(s.id)
        }
      }
      if (method === 'POST' && path === '/api/v1/subsite-admin/payout-account/send-verify-code') {
        return {
          cooldown_seconds: 60,
          expires_in_seconds: 600,
          masked_email: maskDemoEmail(ownerUser.email),
        }
      }
      if (path === '/api/v1/subsite-admin/withdrawals') {
        if (method === 'GET') {
          const statusFilter = (query.get('status') || '').trim().toLowerCase()
          const methodFilter = (query.get('payout_method') || '').trim().toLowerCase()
          const search = (query.get('search') || '').trim().toLowerCase()
          const owned = withdrawals.filter((w) => w.subsite_id === s.id)
          const filtered = owned.filter((w) => {
            if (statusFilter && w.status !== statusFilter) return false
            if (methodFilter && w.payout_method !== methodFilter) return false
            if (search) {
              const hay = `${w.request_no} ${w.snapshot_usdt_address || ''} ${w.snapshot_alipay_account_name || ''} ${w.payout_reference || ''} ${w.owner_note || ''}`.toLowerCase()
              if (!hay.includes(search)) return false
            }
            return true
          })
          return {
            ...paginate(filtered.map(serializeOwnerWithdrawal), query),
            summary: {
              available_commission: s.available_commission,
              frozen_commission: s.frozen_commission,
              pending_withdrawal: s.pending_withdrawal ?? 0,
              total_withdrawn: s.total_withdrawn ?? 0,
              debt_balance: s.debt_balance,
              min_withdrawal_amount: minWithdrawalAmount,
              pending_count: owned.filter((w) => w.status === 'pending' || w.status === 'approved').length,
            },
          }
        }
        if (method === 'POST') {
          if (s.status !== 'active') {
            throw new PreviewError(403, '分站状态异常，无法发起提现')
          }
          const rawIdem =
            (typeof headers['idempotency-key'] === 'string' && headers['idempotency-key'].trim()) ||
            (typeof body.idempotency_key === 'string' && body.idempotency_key.trim()) ||
            ''
          if (rawIdem) {
            const existing = withdrawals.find((w) => w.subsite_id === s.id && w.idempotency_key === rawIdem)
            if (existing) {
              return {
                withdrawal: serializeOwnerWithdrawal(existing),
                wallet: buildOwnerWalletSnapshot(s),
              }
            }
          }
          if (s.debt_balance > 0) {
            throw new PreviewError(409, '分站存在未结清欠款，暂无法提现', 'SUBSITE_DEBT_OUTSTANDING')
          }
          const rawAmt = Number(body.amount)
          if (!Number.isFinite(rawAmt) || rawAmt <= 0) {
            throw new PreviewError(400, '请输入有效的正整数提现金额', 'SUBSITE_WITHDRAWAL_AMOUNT_INVALID')
          }
          if (!Number.isInteger(rawAmt)) {
            throw new PreviewError(400, '提现金额仅支持正整数，不支持小数', 'SUBSITE_WITHDRAWAL_AMOUNT_PRECISION')
          }
          const amount = rawAmt
          const effectiveMin = Math.max(1, Math.ceil(minWithdrawalAmount - 1e-9))
          if (amount < effectiveMin) {
            throw new PreviewError(
              400,
              `提现金额不能低于 $${effectiveMin.toFixed(2)}`,
              'SUBSITE_WITHDRAWAL_AMOUNT_TOO_LOW',
            )
          }
          if (amount > s.available_commission) {
            throw new PreviewError(422, '可提现佣金不足', 'INSUFFICIENT_AVAILABLE_COMMISSION')
          }
          const payoutMethod = (
            typeof body.payout_method === 'string' ? body.payout_method.trim().toLowerCase() : ''
          ) as AdminSubsitePayoutMethod
          if (payoutMethod !== 'usdt' && payoutMethod !== 'alipay') {
            throw new PreviewError(400, '请选择有效的收款方式', 'INVALID_PAYOUT_METHOD')
          }
          const account = getOrCreatePayoutAccount(s.id)
          if (payoutMethod === 'usdt' && (!account.usdt_network || !account.usdt_address)) {
            throw new PreviewError(400, '请先配置 USDT 收款地址', 'PAYOUT_METHOD_NOT_CONFIGURED')
          }
          if (payoutMethod === 'alipay' && !account.alipay_qr_blob_key) {
            throw new PreviewError(400, '请先上传支付宝收款码', 'PAYOUT_METHOD_NOT_CONFIGURED')
          }
          const expectedVer =
            typeof body.expected_payout_version === 'string' ? body.expected_payout_version.trim() : ''
          if (expectedVer && expectedVer !== computeMockPayoutVersion(payoutMethod, account)) {
            throw new PreviewError(409, '收款信息已变更，请刷新后重新确认', 'SUBSITE_PAYOUT_ACCOUNT_CHANGED')
          }
          const nowIso = new Date().toISOString()
          const id = nextWithdrawalId++
          const requestNo = `WD${nowIso.slice(0, 10).replace(/-/g, '')}${String(id).slice(-4)}`
          const ownerNote = typeof body.owner_note === 'string' ? body.owner_note.trim().slice(0, 300) : ''

          s.available_commission = Number((s.available_commission - amount).toFixed(4))
          s.pending_withdrawal = Number(((s.pending_withdrawal ?? 0) + amount).toFixed(4))

          const created: MockWithdrawalRecord = makeWithdrawal({
            id, request_no: requestNo, subsite_id: s.id, subsite_name: s.site_name, amount, payout_method: payoutMethod,
            snapshot_usdt_network: payoutMethod === 'usdt' ? account.usdt_network : '',
            snapshot_usdt_address: payoutMethod === 'usdt' ? account.usdt_address : '',
            snapshot_usdt_label: payoutMethod === 'usdt' ? account.usdt_label : '',
            snapshot_alipay_account_name: payoutMethod === 'alipay' ? account.alipay_account_name : '',
            has_snapshot_alipay_qr: payoutMethod === 'alipay',
            snapshot_alipay_qr_mime: payoutMethod === 'alipay' ? account.alipay_qr_mime : undefined,
            snapshot_alipay_qr_sha256: payoutMethod === 'alipay' ? account.alipay_qr_sha256 : undefined,
            snapshot_alipay_qr_blob_key: payoutMethod === 'alipay' ? account.alipay_qr_blob_key : undefined,
            owner_note: ownerNote,
            status: subsiteWithdrawalAutoApprove ? 'approved' : 'pending',
            reviewed_by: null,
            reviewed_at: subsiteWithdrawalAutoApprove ? nowIso : null,
            idempotency_key: rawIdem || undefined,
            created_at: nowIso, updated_at: nowIso,
          })
          withdrawals.unshift(created)
          ledger.unshift({
            id: nextId++,
            subsite_id: s.id,
            subsite_name: s.site_name,
            source_type: 'withdrawal_request' as SubsiteCommissionLedgerItem['source_type'],
            source_ref_id: requestNo,
            user_id: ownerUser.id,
            user_email: ownerUser.email,
            group_id: 0,
            group_name: '',
            billed_amount: 0,
            platform_cost: 0,
            spread_amount: -amount,
            status: 'settled',
            thaw_at: nowIso,
            created_at: nowIso,
          })
          recordAudit(s.id, 'subsite.withdrawal.create', 'withdrawal_request', requestNo, {
            amount,
            payout_method: payoutMethod,
          })
          return {
            withdrawal: serializeOwnerWithdrawal(created),
            wallet: buildOwnerWalletSnapshot(s),
          }
        }
      }
      const ownerCancelWithdrawal = path.match(/^\/api\/v1\/subsite-admin\/withdrawals\/(\d+)\/cancel$/)
      if (method === 'POST' && ownerCancelWithdrawal) {
        const id = Number(ownerCancelWithdrawal[1])
        const target = withdrawals.find((w) => w.id === id && w.subsite_id === s.id)
        if (!target) throw new PreviewError(404, '提现申请不存在', 'WITHDRAWAL_NOT_FOUND')
        if (target.status !== 'pending') {
          throw new PreviewError(409, '仅待审核状态的提现申请可撤销', 'WITHDRAWAL_NOT_CANCELLABLE')
        }
        target.status = 'cancelled'
        target.updated_at = new Date().toISOString()
        refundWithdrawalToWallet(s, target.amount, target.request_no, 'cancel')
        recordAudit(s.id, 'subsite.withdrawal.cancel', 'withdrawal_request', target.request_no, {
          amount: target.amount,
        })
        return {
          withdrawal: serializeOwnerWithdrawal(target),
          wallet: buildOwnerWalletSnapshot(s),
        }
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
            show_rate_change_hints: showRateChangeHintsBySubsite.get(s.id) ?? true,
          }
        }
        if (method === 'PUT') {
          if (typeof body.site_name === 'string' && body.site_name.trim()) {
            s.site_name = body.site_name.trim()
          }
          if (typeof body.site_subtitle === 'string') {
            s.site_subtitle = body.site_subtitle.trim()
          }
          if (typeof body.logo_url === 'string') {
            s.logo_url = body.logo_url.trim()
          }
          if (typeof body.contact_url === 'string') {
            s.contact_url = body.contact_url.trim()
          }
          if (typeof body.footer_text === 'string') {
            s.footer_text = body.footer_text.trim()
          }
          if (typeof body.model_plaza_description === 'string') {
            s.model_plaza_description = body.model_plaza_description.trim()
          }
          if (typeof body.show_rate_change_hints === 'boolean') {
            showRateChangeHintsBySubsite.set(s.id, body.show_rate_change_hints)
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
            show_rate_change_hints: showRateChangeHintsBySubsite.get(s.id) ?? true,
          }
        }
      }
      if (path === '/api/v1/subsite-admin/display-preferences') {
        if (method === 'GET') {
          return getSubsiteDisplayPrefs(s.id)
        }
        if (method === 'PUT') {
          const current = getSubsiteDisplayPrefs(s.id)
          if (body.api_key_platform_order !== undefined) {
            if (!Array.isArray(body.api_key_platform_order)) {
              throw new PreviewError(400, 'api_key_platform_order 必须为数组', 'INVALID_API_KEY_PLATFORM_ORDER')
            }
            const nextOrder: string[] = []
            const seen = new Set<string>()
            for (const raw of body.api_key_platform_order) {
              const key = typeof raw === 'string' ? raw.trim().toLowerCase() : ''
              if (!ALLOWED_PLATFORM_ORDER_KEYS.has(key)) {
                throw new PreviewError(400, `不支持的厂商标签: ${String(raw)}`, 'INVALID_API_KEY_PLATFORM_ORDER')
              }
              if (!seen.has(key)) {
                seen.add(key)
                nextOrder.push(key)
              }
            }
            current.api_key_platform_order = nextOrder
          }
          if (body.channel_status_group_order !== undefined) {
            if (!Array.isArray(body.channel_status_group_order) || body.channel_status_group_order.length > 200) {
              throw new PreviewError(400, 'channel_status_group_order 无效', 'INVALID_CHANNEL_STATUS_GROUP_ORDER')
            }
            const allowedIds = new Set<number>([
              ...subsiteGroups.map((g) => g.group_id),
              ...selfOperatedGroups.map((g) => g.id),
            ])
            const nextGroupOrder: number[] = []
            const seenIds = new Set<number>()
            for (const raw of body.channel_status_group_order) {
              const gid = Number(raw)
              if (!Number.isInteger(gid) || gid <= 0 || !allowedIds.has(gid)) {
                throw new PreviewError(400, `无权排序分组 #${String(raw)}`, 'INVALID_CHANNEL_STATUS_GROUP_ORDER')
              }
              if (!seenIds.has(gid)) {
                seenIds.add(gid)
                nextGroupOrder.push(gid)
              }
            }
            current.channel_status_group_order = nextGroupOrder
          }
          if (typeof body.default_smart_routing_enabled === 'boolean') {
            current.default_smart_routing_enabled = body.default_smart_routing_enabled
          }
          displayPreferencesBySubsite.set(s.id, current)
          recordAudit(s.id, 'subsite.display_preferences.update', 'subsite', String(s.id), {
            api_key_platform_order: current.api_key_platform_order,
            channel_status_group_order_count: current.channel_status_group_order.length,
            default_smart_routing_enabled: current.default_smart_routing_enabled,
          })
          return clone(current)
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
        const sorted = [...subsiteGroups].sort((a, b) => (a.sort_order ?? 0) - (b.sort_order ?? 0) || a.group_id - b.group_id)
        return {
          items: clone(sorted),
          max_markup_ratio: s.max_markup_ratio,
          auto_sync_rule: clone(autoSyncRule),
        }
      }
      if (method === 'GET' && path === '/api/v1/subsite-admin/groups/auto-sync-rule') {
        return clone(autoSyncRule)
      }
      if (method === 'PUT' && path === '/api/v1/subsite-admin/groups/auto-sync-rule') {
        const visibility = body.visibility === 'hide' ? 'hide' : 'show'
        const pricingMode =
          body.pricing_mode === 'fixed_delta' || body.pricing_mode === 'floor'
            ? body.pricing_mode
            : 'percent'
        const rawVal = Number(body.pricing_value ?? 0)
        if (!Number.isFinite(rawVal) || rawVal < 0 || (pricingMode === 'fixed_delta' && rawVal > 999999)) {
          throw new PreviewError(400, '自动同步规则参数无效')
        }
        autoSyncRule = {
          enabled: Boolean(body.enabled),
          visibility,
          pricing_mode: pricingMode,
          pricing_value: pricingMode === 'floor' ? 0 : rawVal,
        }
        let syncedCount = 0
        if (autoSyncRule.enabled && Boolean(body.apply_existing)) {
          const now = new Date().toISOString()
          for (const g of subsiteGroups) {
            if (g.configured) continue
            const floor = g.floor_rate_multiplier
            let rate = floor
            if (autoSyncRule.pricing_mode === 'percent') {
              rate = Math.round(Math.max(floor, floor * (1 + autoSyncRule.pricing_value / 100)) * 10000) / 10000
            } else if (autoSyncRule.pricing_mode === 'fixed_delta') {
              rate = Math.round(Math.max(floor, floor + autoSyncRule.pricing_value) * 10000) / 10000
            }
            g.enabled = autoSyncRule.visibility === 'show'
            g.configured = true
            g.rate_multiplier = Math.min(999999, Math.max(floor, rate))
            g.updated_at = now
            syncedCount++
          }
        }
        recordAudit(s.id, 'group_auto_sync_rule.update', 'subsite', String(s.id), {
          ...autoSyncRule,
          apply_existing: Boolean(body.apply_existing),
          synced_count: syncedCount,
        })
        return { rule: clone(autoSyncRule), synced_count: syncedCount }
      }
      if (method === 'PUT' && path === '/api/v1/subsite-admin/groups/sort-order') {
        const updates = Array.isArray(body.updates) ? (body.updates as Array<Record<string, unknown>>) : []
        if (!updates.length) throw new PreviewError(400, '排序更新列表不能为空')
        const seen = new Set<number>()
        for (const row of updates) {
          const gid = Number(row.group_id)
          const so = Number(row.sort_order)
          if (!Number.isInteger(gid) || gid <= 0) throw new PreviewError(400, '分组 ID 无效')
          if (!Number.isInteger(so) || so < 0 || so > 1000000) throw new PreviewError(400, '排序权重无效')
          if (seen.has(gid)) throw new PreviewError(400, '存在重复分组 ID')
          seen.add(gid)
          const hosted = subsiteGroups.find((g) => g.group_id === gid)
          const selfOp = selfOperatedGroups.find((g) => g.id === gid)
          if (!hosted && !selfOp) throw new PreviewError(403, '分组无权排序')
        }
        const now = new Date().toISOString()
        for (const row of updates) {
          const gid = Number(row.group_id)
          const so = Number(row.sort_order)
          const hosted = subsiteGroups.find((g) => g.group_id === gid)
          if (hosted) {
            hosted.sort_order = so
            hosted.updated_at = now
          }
          const selfOp = selfOperatedGroups.find((g) => g.id === gid)
          if (selfOp) {
            selfOp.sort_order = so
            selfOp.updated_at = now
          }
        }
        recordAudit(s.id, 'subsite.group.sort_order.update', 'group', 'sort_order', { updated_count: updates.length })
        return { updated_count: updates.length }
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
            rate <= 0 ||
            rate < target.floor_rate_multiplier - 1e-9
          ) {
            throw new PreviewError(422, '倍率不能低于平台底价')
          }
          validated.push({ target, row, rate })
        }
        const now = new Date().toISOString()
        for (const { target, row, rate } of validated) {
          target.enabled = row.enabled !== false
          target.configured = true
          target.display_name = String(row.display_name || target.group_name).trim()
          if (row.description !== undefined) {
            target.description = String(row.description || '').trim()
          }
          if (row.hide_description !== undefined) {
            target.hide_description = Boolean(row.hide_description)
          } else if (row.description !== undefined && target.description !== '') {
            target.hide_description = false
          }
          target.rate_multiplier = rate
          if (row.disabled_models !== undefined) {
            target.disabled_models = Array.isArray(row.disabled_models)
              ? Array.from(
                  new Set(
                    row.disabled_models
                      .map((m) => String(m || '').trim())
                      .filter(Boolean),
                  ),
                )
              : []
          }
          if (row.sort_order !== undefined && Number.isFinite(Number(row.sort_order))) {
            target.sort_order = Number(row.sort_order)
          }
          target.updated_at = now
        }
        recordAudit(s.id, 'subsite.group.batch_update', 'group', 'batch', { updated_count: validated.length })
        return { items: clone(subsiteGroups), updated_count: validated.length, max_markup_ratio: s.max_markup_ratio }
      }
      const getGroupModels = path.match(/^\/api\/v1\/subsite-admin\/groups\/(\d+)\/models$/)
      if (method === 'GET' && getGroupModels) {
        const target = subsiteGroups.find((g) => g.group_id === Number(getGroupModels[1]))
        if (!target) throw new PreviewError(404, '分组不存在')
        const byPlatform: Record<string, string[]> = {
          anthropic: ['claude-opus-4-6', 'claude-sonnet-4-6', 'claude-sonnet-4-5', 'claude-haiku-4-5'],
          openai: ['gpt-5.4', 'gpt-5.4-mini', 'gpt-4o', 'gpt-4o-mini'],
          gemini: ['gemini-2.5-pro', 'gemini-2.5-flash', 'gemini-2.5-flash-image'],
          antigravity: ['claude-sonnet-4-6', 'gemini-2.5-pro', 'gemini-2.5-flash'],
          grok: ['grok-4', 'grok-4-fast', 'grok-imagine-image'],
          deepseek: ['deepseek-chat', 'deepseek-reasoner'],
        }
        return { models: clone(byPlatform[target.platform] ?? ['gpt-4o', 'claude-sonnet-4-6']) }
      }
      const putGroup = path.match(/^\/api\/v1\/subsite-admin\/groups\/(\d+)$/)
      if (method === 'PUT' && putGroup) {
        const target = subsiteGroups.find((g) => g.group_id === Number(putGroup[1]))
        if (!target) throw new PreviewError(404, '分组不存在')
        const isDisplayOnly =
          (body.display_name !== undefined || body.description !== undefined || body.hide_description !== undefined || body.ccs_preferred_model !== undefined) &&
          body.rate_multiplier === undefined &&
          body.enabled === undefined &&
          body.sort_order === undefined &&
          body.allow_image_generation === undefined &&
          body.image_rate_multiplier === undefined &&
          body.disabled_models === undefined
        if (isDisplayOnly) {
          if (body.display_name !== undefined) {
            target.display_name = String(body.display_name || target.group_name).trim() || target.group_name
          }
          if (body.description !== undefined) {
            target.description = String(body.description || '').trim()
          }
          if (body.hide_description !== undefined) {
            target.hide_description = Boolean(body.hide_description)
          } else if (body.description !== undefined && target.description !== '') {
            target.hide_description = false
          }
          if (body.ccs_preferred_model !== undefined) {
            target.ccs_preferred_model = String(body.ccs_preferred_model || '').trim()
          }
          target.configured = true
          target.updated_at = new Date().toISOString()
          recordAudit(s.id, 'subsite.group.update', 'group', String(target.group_id), {
            display_name: target.display_name,
            display_only: true,
            description_updated: body.description !== undefined,
            hide_description: Boolean(target.hide_description),
          })
          return clone(target)
        }
        const rate = Number(body.rate_multiplier)
        if (!Number.isFinite(rate) || rate <= 0 || rate < target.floor_rate_multiplier - 1e-9) {
          throw new PreviewError(422, '倍率不能低于平台底价')
        }
        target.enabled = body.enabled !== false
        target.configured = true
        target.display_name = String(body.display_name || target.group_name).trim()
        if (body.description !== undefined) {
          target.description = String(body.description || '').trim()
        }
        if (body.hide_description !== undefined) {
          target.hide_description = Boolean(body.hide_description)
        } else if (body.description !== undefined && target.description !== '') {
          target.hide_description = false
        }
        if (body.ccs_preferred_model !== undefined) {
          target.ccs_preferred_model = String(body.ccs_preferred_model || '').trim()
        }
        target.rate_multiplier = rate
        if (body.allow_image_generation !== undefined) {
          if (body.allow_image_generation === true && !target.group_allow_image_generation) {
            throw new PreviewError(400, '主站分组未开启图片生成')
          }
          target.allow_image_generation = body.allow_image_generation as boolean | null
        }
        if (body.image_rate_multiplier !== undefined) {
          if (body.image_rate_multiplier === null) {
            target.image_rate_multiplier = null
          } else {
            const imgRate = Number(body.image_rate_multiplier)
            const imgFloor = target.image_floor_rate_multiplier ?? target.floor_rate_multiplier
            if (!Number.isFinite(imgRate) || imgRate <= 0 || imgRate < imgFloor - 1e-9) {
              throw new PreviewError(422, '生图倍率不能低于生图底价')
            }
            target.image_rate_multiplier = imgRate
          }
        }
        target.effective_allow_image_generation =
          Boolean(target.group_allow_image_generation) && target.allow_image_generation !== false
        target.effective_image_rate_multiplier =
          target.image_rate_multiplier != null
            ? target.image_rate_multiplier
            : target.group_image_rate_independent
              ? (target.group_image_rate_multiplier ?? 1)
              : target.rate_multiplier
        if (body.disabled_models !== undefined) {
          target.disabled_models = Array.isArray(body.disabled_models)
            ? Array.from(
                new Set(
                  body.disabled_models
                    .map((m) => String(m || '').trim())
                    .filter(Boolean),
                ),
              )
            : []
        }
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
        const excludeDisabled = query.get('exclude_disabled') === 'true' || query.get('exclude_disabled') === '1'
        const excludeUnrecharged = query.get('exclude_unrecharged') === 'true' || query.get('exclude_unrecharged') === '1'
        const bd = query.get('balance_disabled') || ''
        const sortBy = (query.get('sort_by') || 'id').trim().toLowerCase()
        const sortDir = (query.get('sort_order') || 'desc').trim().toLowerCase() === 'asc' ? 1 : -1
        const filtered = downstreamUsers
          .filter((u) => {
            if (status && u.status !== status) return false
            if (excludeDisabled && u.status === 'disabled') return false
            if (bd === 'true' && !u.balance_disabled) return false
            if (bd === 'false' && u.balance_disabled) return false
            if (search && !`${u.email} ${u.username} ${u.id}`.toLowerCase().includes(search)) return false
            return true
          })
          .map(enrichDownstreamUser)
          .filter((u) => {
            if (excludeUnrecharged && (u.funding_breakdown?.total_funded ?? u.total_recharged ?? 0) <= 0) return false
            return true
          })
        filtered.sort((a, b) => {
          let cmp = 0
          switch (sortBy) {
            case 'id':
              cmp = a.id - b.id
              break
            case 'email':
            case 'user':
              cmp = a.email.localeCompare(b.email)
              break
            case 'username':
              cmp = (a.username || '').localeCompare(b.username || '')
              break
            case 'status':
              cmp = a.status.localeCompare(b.status)
              break
            case 'balance':
              cmp = a.balance - b.balance
              break
            case 'total_recharged':
              cmp = a.total_recharged - b.total_recharged
              break
            case 'total_funded':
            case 'funding_breakdown':
              cmp = (a.funding_breakdown?.total_funded ?? a.total_recharged) - (b.funding_breakdown?.total_funded ?? b.total_recharged)
              break
            case 'total_spent':
            case 'usage':
              cmp = a.total_spent - b.total_spent
              break
            case 'last_login_at': {
              const tsA = a.last_login_at ? new Date(a.last_login_at).getTime() : Number.NaN
              const tsB = b.last_login_at ? new Date(b.last_login_at).getTime() : Number.NaN
              const validA = Number.isFinite(tsA)
              const validB = Number.isFinite(tsB)
              if (validA && !validB) return -1
              if (!validA && validB) return 1
              if (!validA && !validB) return b.id - a.id
              cmp = tsA - tsB
              break
            }
            case 'created_at':
              cmp = new Date(a.created_at).getTime() - new Date(b.created_at).getTime()
              break
            default:
              cmp = a.id - b.id
              break
          }
          if (cmp !== 0) return cmp * sortDir
          return (a.id - b.id) * sortDir
        })
        return paginate(filtered, query)
      }
      const userDetail = path.match(/^\/api\/v1\/subsite-admin\/users\/(\d+)$/)
      if (method === 'GET' && userDetail) {
        const u = downstreamUsers.find((item) => item.id === Number(userDetail[1]))
        if (!u) throw new PreviewError(404, '下级用户不存在')
        return enrichDownstreamUser(u)
      }
      if (method === 'DELETE' && userDetail) {
        const targetId = Number(userDetail[1])
        const idx = downstreamUsers.findIndex((item) => item.id === targetId)
        if (idx < 0) throw new PreviewError(404, '下级用户不存在', 'SUBSITE_USER_NOT_MEMBER')
        const target = downstreamUsers[idx]
        const reasons = computeSoftDeleteBlockReasons(target)
        if (reasons.length > 0) {
          throw new PreviewError(409, '该用户不满足测试号删除条件', 'SUBSITE_USER_NOT_DELETABLE', {
            reasons: reasons.join(','),
          })
        }
        downstreamUsers.splice(idx, 1)
        userApiKeys.delete(targetId)
        recordAudit(s.id, 'subsite.user.soft_delete', 'user', String(targetId), { email: target.email })
        return { id: targetId, deleted: true }
      }
      const userClawbackPreviewMatch = path.match(/^\/api\/v1\/subsite-admin\/users\/(\d+)\/clawback-preview$/)
      if (method === 'GET' && userClawbackPreviewMatch) {
        const u = downstreamUsers.find((item) => item.id === Number(userClawbackPreviewMatch[1]))
        if (!u) throw new PreviewError(404, '下级用户不存在', 'SUBSITE_USER_NOT_MEMBER')
        const bonusBalance = Number((userBonusBalances.get(u.id) ?? 0).toFixed(4))
        const unsettled = Number((userUnsettledBalance.get(u.id) ?? 0).toFixed(4))
        const available = Math.max(0, Number((u.balance - unsettled).toFixed(4)))
        const ownerNetFunded = Number((userOwnerNetFunded.get(u.id) ?? 0).toFixed(4))
        const maxRefundable = Number(Math.min(available, ownerNetFunded).toFixed(4))
        const forfeitable = Number(Math.max(0, available - maxRefundable).toFixed(4))
        const preview: SubsiteUserClawbackPreview = {
          user_id: u.id,
          user_email: u.email,
          username: u.username,
          status: u.status,
          balance_disabled: Boolean(u.balance_disabled),
          bonus_balance: bonusBalance,
          user_balance: Number(u.balance.toFixed(4)),
          unsettled_balance: unsettled,
          available_balance: available,
          owner_net_funded: ownerNetFunded,
          max_refundable_clawback: maxRefundable,
          forfeitable_balance: forfeitable,
          max_balance_clawback: available,
          owner_debt_balance: Number(s.debt_balance.toFixed(4)),
        }
        return preview
      }
      const userClawbackMatch = path.match(/^\/api\/v1\/subsite-admin\/users\/(\d+)\/(bonus|balance)-clawback$/)
      if (method === 'POST' && userClawbackMatch) {
        if (s.status !== 'active') throw new PreviewError(403, '分站未启用或已暂停', 'SUBSITE_INACTIVE')
        const userId = Number(userClawbackMatch[1])
        const channel = userClawbackMatch[2] as 'bonus' | 'balance'
        const u = findDownstreamUser(userId, 'SUBSITE_USER_NOT_MEMBER')
        const idempKey = bodyTrim(body, 'idempotency_key')
        if (!idempKey) throw new PreviewError(400, '缺少幂等请求标识', 'IDEMPOTENCY_KEY_REQUIRED')
        const reason = bodyTrim(body, 'reason')
        if (!reason) throw new PreviewError(400, '请填写操作原因', 'REASON_REQUIRED')
        const zeroOut = Boolean(body.zero_out)
        const rawAmount = zeroOut ? 0 : Number(body.amount)
        if (!zeroOut && (!Number.isFinite(rawAmount) || rawAmount <= 0)) {
          throw new PreviewError(400, '金额无效', 'INVALID_AMOUNT')
        }
        const normalizedReqAmt = zeroOut ? 0 : roundNum(rawAmount, 8)
        const cacheKey = `${s.id}:${idempKey}`
        const existing = clawbackIdemp.get(cacheKey)
        if (existing) {
          if (
            existing.channel === channel && existing.userId === userId && existing.zeroOut === zeroOut &&
            Math.abs(existing.requestedAmount - normalizedReqAmt) < 1e-8 && existing.reason === reason
          ) {
            return { ...existing.result, idempotent_replay: true }
          }
          throw new PreviewError(409, '幂等请求标识冲突', 'CLAWBACK_IDEMPOTENCY_CONFLICT')
        }
        if (channel === 'bonus') {
          const before = roundNum(userBonusBalances.get(userId) ?? 0, 8)
          if (before <= 0 || (!zeroOut && normalizedReqAmt > before + 1e-8)) {
            throw new PreviewError(400, '客户分站赠金余额不足', 'INSUFFICIENT_BONUS_BALANCE')
          }
          const deduct = zeroOut ? before : normalizedReqAmt
          const after = roundNum(Math.max(0, before - deduct), 8)
          userBonusBalances.set(userId, after)
          recordAudit(s.id, 'user_bonus_clawback', 'user', String(userId), { deducted_amount: deduct, before_balance: before, after_balance: after, zero_out: zeroOut, reason })
          const result: SubsiteUserBonusClawbackResult = { user_id: userId, deducted_amount: deduct, before_balance: before, after_balance: after, zero_out: zeroOut, idempotent_replay: false }
          clawbackIdemp.set(cacheKey, { channel, userId, zeroOut, requestedAmount: normalizedReqAmt, reason, result })
          return clone(result)
        }
        const unsettled = roundNum(userUnsettledBalance.get(userId) ?? 0, 8)
        const available = Math.max(0, roundNum(u.balance - unsettled, 8))
        const deduct = zeroOut ? available : normalizedReqAmt
        if (deduct <= 0 || deduct > available + 1e-8) {
          throw new PreviewError(400, '划扣金额超出客户可用主余额', 'CLAWBACK_EXCEEDS_MAX_DEDUCTIBLE')
        }
        const settled = settleBalanceClawback(s, u, deduct)
        const nextAvailable = Math.max(0, roundNum(settled.afterBal - unsettled, 8))
        recordAudit(s.id, 'user_balance_clawback', 'user', String(userId), { deducted_amount: deduct, debt_offset: settled.debtOffset, owner_refunded: settled.ownerRefunded, forfeited_amount: settled.forfeited, reason })
        const result: SubsiteUserBalanceClawbackResult = {
          user_id: userId, deducted_amount: deduct, before_balance: settled.beforeBal, after_balance: settled.afterBal,
          zero_out: zeroOut, debt_offset: settled.debtOffset, owner_refunded: settled.ownerRefunded, forfeited_amount: settled.forfeited,
          owner_net_funded_remaining: settled.nextNetFunded, max_refundable_remaining: roundNum(Math.min(nextAvailable, settled.nextNetFunded), 8),
          max_deductible_remaining: nextAvailable, idempotent_replay: false,
        }
        clawbackIdemp.set(cacheKey, { channel, userId, zeroOut, requestedAmount: normalizedReqAmt, reason, result })
        return clone(result)
      }
      const userBalanceDisabledMatch = path.match(/^\/api\/v1\/subsite-admin\/users\/(\d+)\/balance-disabled$/)
      if (method === 'PUT' && userBalanceDisabledMatch) {
        const u = findDownstreamUser(Number(userBalanceDisabledMatch[1]))
        u.balance_disabled = Boolean(body.balance_disabled)
        recordAudit(s.id, 'subsite.user.balance_disabled.update', 'user', String(u.id), {
          balance_disabled: u.balance_disabled,
          reason: typeof body.reason === 'string' ? body.reason : '',
        })
        return enrichDownstreamUser(u)
      }
      const userDisableReclaimMatch = path.match(/^\/api\/v1\/subsite-admin\/users\/(\d+)\/disable-and-reclaim$/)
      if (method === 'POST' && userDisableReclaimMatch) {
        const u = findDownstreamUser(Number(userDisableReclaimMatch[1]))
        const mode = String(body.reclaim_mode || 'none') as 'none' | 'owner_funded' | 'all_available'
        const reason = bodyTrim(body, 'reason')
        const idempKey = bodyTrim(body, 'idempotency_key')
        if (mode !== 'none' && !idempKey) throw new PreviewError(400, '缺少幂等请求标识', 'IDEMPOTENCY_KEY_REQUIRED')
        const cacheKey = `${s.id}:dr:${idempKey}`
        const existing = clawbackIdemp.get(cacheKey)
        if (mode !== 'none' && existing) {
          if (existing.channel === (`dr:${mode}` as string) && existing.userId === u.id && existing.reason === reason) {
            return { ...(existing.result as unknown as Record<string, unknown>), status: u.status, idempotent_replay: true, user: enrichDownstreamUser(u) }
          }
          throw new PreviewError(409, '幂等请求标识冲突', 'CLAWBACK_IDEMPOTENCY_CONFLICT')
        }
        const beforeBonus = roundNum(userBonusBalances.get(u.id) ?? 0, 8)
        const avail = Math.max(0, roundNum(u.balance - roundNum(userUnsettledBalance.get(u.id) ?? 0, 8), 8))
        const ownerNetFunded = roundNum(userOwnerNetFunded.get(u.id) ?? 0, 8)
        const balDed = mode === 'owner_funded' ? roundNum(Math.min(avail, ownerNetFunded), 8) : mode === 'all_available' ? avail : 0
        const bonusDed = mode === 'all_available' ? beforeBonus : 0
        u.status = 'disabled'
        const settled = settleBalanceClawback(s, u, balDed)
        if (bonusDed > 0) userBonusBalances.set(u.id, 0)
        recordAudit(s.id, 'subsite.user.disable_and_reclaim', 'user', String(u.id), { reclaim_mode: mode, balance_deducted: balDed, bonus_deducted: bonusDed, owner_refunded: settled.ownerRefunded, forfeited_amount: settled.forfeited })
        const resPayload = {
          user_id: u.id, status: 'disabled' as const, reclaim_mode: mode,
          balance_deducted: balDed, before_balance: settled.beforeBal, after_balance: settled.afterBal,
          bonus_deducted: bonusDed, before_bonus_balance: beforeBonus, after_bonus_balance: roundNum(userBonusBalances.get(u.id) ?? 0, 8),
          debt_offset: settled.debtOffset, owner_refunded: settled.ownerRefunded, forfeited_amount: settled.forfeited,
          idempotent_replay: false, user: enrichDownstreamUser(u),
        }
        if (mode !== 'none') {
          clawbackIdemp.set(cacheKey, { channel: `dr:${mode}` as 'bonus' | 'balance', userId: u.id, zeroOut: mode === 'all_available', requestedAmount: 0, reason, result: clone(resPayload) as never })
        }
        return resPayload
      }
      const userStatus = path.match(/^\/api\/v1\/subsite-admin\/users\/(\d+)\/status$/)
      if (method === 'PUT' && userStatus) {
        const u = findDownstreamUser(Number(userStatus[1]))
        u.status = body.status === 'disabled' ? 'disabled' : 'active'
        recordAudit(s.id, 'subsite.user.status', 'user', String(u.id), { status: u.status })
        return clone(u)
      }
      const userAllowedGroups = path.match(/^\/api\/v1\/subsite-admin\/users\/(\d+)\/allowed-groups$/)
      if (method === 'PUT' && userAllowedGroups) {
        const u = findDownstreamUser(Number(userAllowedGroups[1]))
        u.allowed_groups = Array.isArray(body.allowed_groups) ? body.allowed_groups.map(Number) : null
        return clone(u)
      }
      const userRate = path.match(/^\/api\/v1\/subsite-admin\/users\/(\d+)\/group-rates\/(\d+)$/)
      if (userRate) {
        const u = findDownstreamUser(Number(userRate[1]))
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
        const u = findDownstreamUser(Number(userResetPw[1]))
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
        if (key.status === 'disabled' && !key.can_restore) {
          throw new PreviewError(403, '该密钥由平台风控或超级管理员锁定，无权覆盖', 'API_KEY_LOCKED_BY_PLATFORM')
        }
        const reason = typeof body.reason === 'string' ? body.reason.trim().slice(0, 200) : ''
        key.status = 'disabled'
        key.disable_reason = reason
        key.disabled_at = new Date().toISOString()
        key.can_restore = true
        key.restore_blocked_reason = ''
        recordAudit(s.id, 'subsite.user.disable_api_key', 'api_key', String(key.id), reason ? { reason } : undefined)
        return { message: 'disabled' }
      }
      const restoreKeyPath = path.match(/^\/api\/v1\/subsite-admin\/users\/(\d+)\/api-keys\/(\d+)\/restore$/)
      if (method === 'POST' && restoreKeyPath) {
        const list = userApiKeys.get(Number(restoreKeyPath[1])) || []
        const key = list.find((k) => k.id === Number(restoreKeyPath[2]))
        if (!key) throw new PreviewError(404, 'API Key 不存在')
        if (key.status !== 'disabled' || !key.can_restore) {
          throw new PreviewError(403, '无权恢复该密钥', 'API_KEY_RESTORE_FORBIDDEN')
        }
        key.status = 'active'
        key.disable_reason = ''
        key.disabled_at = null
        key.can_restore = false
        key.restore_blocked_reason = ''
        recordAudit(s.id, 'subsite.user.api_key.restore', 'api_key', String(key.id))
        return { id: key.id, status: key.status }
      }
      if (method === 'GET' && path === '/api/v1/subsite-admin/orders') {
        const statusFilter = (query.get('status') || '').trim().toUpperCase()
        const paymentTypeFilter = (query.get('payment_type') || '').trim().toLowerCase()
        const orderTypeFilter = (query.get('order_type') || '').trim().toLowerCase()
        const searchFilter = (query.get('search') || query.get('keyword') || '').trim().toLowerCase()
        const rawBeforeAt = (query.get('before_created_at') || '').trim()
        const rawBeforeId = (query.get('before_id') || '').trim()
        if ((rawBeforeAt && !rawBeforeId) || (!rawBeforeAt && rawBeforeId)) {
          throw new PreviewError(400, 'before_created_at and before_id must be provided together', 'INVALID_REQUEST')
        }
        let cursorMs: number | null = null
        let cursorId: number | null = null
        if (rawBeforeAt && rawBeforeId) {
          const parsedMs = Date.parse(rawBeforeAt)
          const parsedId = Number(rawBeforeId)
          if (Number.isNaN(parsedMs)) {
            throw new PreviewError(400, 'Invalid before_created_at format', 'INVALID_REQUEST')
          }
          if (!Number.isInteger(parsedId) || parsedId <= 0) {
            throw new PreviewError(400, 'Invalid before_id', 'INVALID_REQUEST')
          }
          cursorMs = parsedMs
          cursorId = parsedId
        }
        const filtered = orders
          .filter((row) => {
            if (statusFilter && row.status.toUpperCase() !== statusFilter) return false
            if (paymentTypeFilter && row.payment_type.toLowerCase() !== paymentTypeFilter) return false
            if (orderTypeFilter && (row.order_type || 'balance').toLowerCase() !== orderTypeFilter) return false
            if (searchFilter) {
              const haystack = `${row.id} ${row.out_trade_no} ${row.user_email} ${row.user_name || ''} ${row.user_id}`.toLowerCase()
              if (!haystack.includes(searchFilter)) return false
            }
            return true
          })
          .sort((a, b) => Date.parse(b.created_at) - Date.parse(a.created_at) || b.id - a.id)
        if (cursorMs !== null && cursorId !== null) {
          const parsedPageSize = Number(query.get('page_size'))
          const pageSize = Math.max(
            1,
            Math.min(200, Number.isFinite(parsedPageSize) && parsedPageSize > 0 ? Math.floor(parsedPageSize) : 20),
          )
          const afterCursor = filtered.filter((row) => {
            const rowMs = Date.parse(row.created_at)
            return rowMs < cursorMs || (rowMs === cursorMs && row.id < cursorId)
          })
          return {
            items: clone(afterCursor.slice(0, pageSize)),
            total: filtered.length,
            page: 1,
            page_size: pageSize,
            pages: Math.max(1, Math.ceil(filtered.length / pageSize)),
          }
        }
        return paginate(clone(filtered), query)
      }
      const orderDetailMatch = path.match(/^\/api\/v1\/subsite-admin\/orders\/(\d+)$/)
      if (method === 'GET' && orderDetailMatch) {
        const orderId = Number(orderDetailMatch[1])
        const order = orders.find((row) => row.id === orderId)
        if (!order) throw new PreviewError(404, '未找到对应的本分站客户订单', 'ORDER_NOT_FOUND')
        const customer = downstreamUsers.find((u) => u.id === order.user_id)
        return {
          order: clone(order),
          user_balance: customer ? customer.balance : null,
          auditLogs: clone(orderAuditLogs.get(orderId) || []),
        }
      }
      const orderRefundRequestMatch = path.match(/^\/api\/v1\/subsite-admin\/orders\/(\d+)\/refund-request$/)
      if (method === 'POST' && orderRefundRequestMatch) {
        if (s.status !== 'active') throw new PreviewError(403, '分站未启用或已暂停', 'SUBSITE_INACTIVE')
        const orderId = Number(orderRefundRequestMatch[1])
        const order = orders.find((row) => row.id === orderId)
        if (!order) throw new PreviewError(404, '未找到对应的本分站客户订单', 'ORDER_NOT_FOUND')
        const idempKey = typeof body.idempotency_key === 'string' ? body.idempotency_key.trim() : ''
        if (!idempKey) throw new PreviewError(400, '缺少幂等请求标识', 'IDEMPOTENCY_KEY_REQUIRED')
        const reason = typeof body.reason === 'string' ? body.reason.trim() : ''
        if (!reason) throw new PreviewError(400, '请填写退款申请原因', 'REASON_REQUIRED')
        const rawAmount = Number(body.amount)
        if (!Number.isFinite(rawAmount) || rawAmount <= 0) {
          throw new PreviewError(400, '退款金额必须大于 0', 'INVALID_AMOUNT')
        }
        const normalizedAmt = Number(rawAmount.toFixed(2))
        const cacheKey = `${s.id}:${idempKey}`
        const existing = refundRequestIdemp.get(cacheKey)
        if (existing) {
          if (
            existing.orderId === orderId &&
            Math.abs(existing.amount - normalizedAmt) < 1e-6 &&
            existing.reason === reason &&
            order.status === 'REFUND_REQUESTED'
          ) {
            return { order: clone(order), idempotent_replay: true }
          }
          throw new PreviewError(409, '幂等标识冲突', 'REFUND_REQUEST_IDEMPOTENCY_CONFLICT')
        }
        if (order.status === 'REFUND_REQUESTED') {
          throw new PreviewError(409, '该订单已存在待审批的退款申请', 'REFUND_ALREADY_REQUESTED')
        }
        if (order.status !== 'COMPLETED' && order.status !== 'PARTIALLY_REFUNDED') {
          throw new PreviewError(409, '当前订单状态不允许提交退款申请', 'REFUND_STATUS_NOT_ELIGIBLE')
        }
        const priorRefunded = Number(
          (
            order.settled_refund_amount ??
            (order.status === 'PARTIALLY_REFUNDED' ? order.refund_amount || 0 : 0)
          ).toFixed(2),
        )
        const remaining = Number((order.amount - priorRefunded).toFixed(2))
        if (normalizedAmt > remaining + 1e-6) {
          throw new PreviewError(400, '申请退款金额超出剩余可退额度', 'REFUND_AMOUNT_EXCEEDS_REMAINING')
        }
        const nowIso = new Date().toISOString()
        order.settled_refund_amount = priorRefunded
        order.status = 'REFUND_REQUESTED'
        order.refund_amount = normalizedAmt
        order.refund_decision = 'pending'
        order.refund_requested_at = nowIso
        order.refund_request_reason = reason
        order.refund_requested_by = 'subsite_owner'
        const logs = orderAuditLogs.get(orderId) || []
        logs.unshift({
          id: nextId++,
          action: 'REFUND_REQUESTED',
          detail: JSON.stringify({
            requestedAmount: normalizedAmt,
            priorRefundedAmount: priorRefunded,
            reason,
            idempotencyKey: idempKey,
          }),
          operator: 'subsite_owner',
          created_at: nowIso,
        })
        orderAuditLogs.set(orderId, logs)
        recordAudit(s.id, 'order_refund_request', 'payment_order', String(order.id), {
          order_id: order.id,
          amount: normalizedAmt,
          reason,
        })
        const res: SubsiteOrderRefundRequestResult = {
          order: clone(order),
          idempotent_replay: false,
        }
        refundRequestIdemp.set(cacheKey, {
          orderId,
          amount: normalizedAmt,
          reason,
          result: res,
        })
        return clone(res)
      }
      if (/^\/api\/v1\/subsite-admin\/orders\/\d+\/refund(?:\/query)?$/.test(path)) {
        throw new PreviewError(404, '分站不支持直接发起支付网关退款，请提交退款申请由平台审核', 'NOT_FOUND')
      }
      if (method === 'GET' && path === '/api/v1/subsite-admin/commission-ledger') {
        const status = query.get('status') || ''
        const sourceType = (query.get('source_type') || '').trim()
        const search = (query.get('search') || '').trim().toLowerCase()
        const filtered = ledger.filter((row) => {
          if (row.subsite_id !== s.id) return false
          if (status && row.status !== status) return false
          if (sourceType && row.source_type !== sourceType) return false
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
      if (method === 'POST' && path === '/api/v1/subsite-admin/redeem-codes/lookup') {
        const rawCode = typeof body.code === 'string' ? body.code.trim() : ''
        if (!rawCode || rawCode.length > 128) {
          throw new PreviewError(400, '请输入有效的兑换码', 'INVALID_REDEEM_CODE')
        }
        const maskPrefix = (val: string) => {
          const prefix = val.trim().slice(0, 8)
          return prefix ? `${prefix}****` : '****'
        }
        const matchedBalance = redeemCodes.find((c) => (c.full_code || c.code) === rawCode)
        if (matchedBalance) {
          const effectiveStatus =
            matchedBalance.status === 'unused' &&
            matchedBalance.expires_at &&
            new Date(matchedBalance.expires_at).getTime() <= Date.now()
              ? 'expired'
              : matchedBalance.status
          const userMatch = matchedBalance.used_by_user_id
            ? downstreamUsers.find((u) => u.id === matchedBalance.used_by_user_id)
            : undefined
          return {
            found: true,
            redeem_code: {
              id: matchedBalance.id,
              code: matchedBalance.code.includes('*')
                ? matchedBalance.code
                : maskPrefix(matchedBalance.full_code || matchedBalance.code),
              type: 'balance',
              value: matchedBalance.value,
              status: effectiveStatus,
              ...(matchedBalance.used_by_user_id
                ? {
                    used_by: matchedBalance.used_by_user_id,
                    used_by_username: matchedBalance.used_by_username ?? userMatch?.username ?? undefined,
                    used_by_email: matchedBalance.used_by_email ?? userMatch?.email ?? undefined,
                    used_at: matchedBalance.used_at ?? undefined,
                  }
                : {}),
              ...(matchedBalance.expires_at ? { expires_at: matchedBalance.expires_at } : {}),
              ...(matchedBalance.notes ? { notes: matchedBalance.notes } : {}),
              created_at: matchedBalance.created_at,
            },
          }
        }
        const matchedBonus = bonusRedeemCodes.find((c) => c.full_code === rawCode)
        if (matchedBonus) {
          const effectiveStatus =
            matchedBonus.status === 'unused' &&
            matchedBonus.expires_at &&
            new Date(matchedBonus.expires_at).getTime() <= Date.now()
              ? 'expired'
              : matchedBonus.status
          const userMatch = matchedBonus.used_by
            ? downstreamUsers.find((u) => u.id === matchedBonus.used_by)
            : undefined
          return {
            found: true,
            redeem_code: {
              id: matchedBonus.id,
              code: maskPrefix(matchedBonus.code_prefix || matchedBonus.full_code),
              type: 'subsite_bonus',
              value: matchedBonus.value,
              status: effectiveStatus,
              ...(matchedBonus.used_by
                ? {
                    used_by: matchedBonus.used_by,
                    used_by_username: userMatch?.username ?? undefined,
                    used_by_email: matchedBonus.used_by_email ?? userMatch?.email ?? undefined,
                    used_at: matchedBonus.used_at ?? undefined,
                  }
                : {}),
              ...(matchedBonus.expires_at ? { expires_at: matchedBonus.expires_at } : {}),
              ...(matchedBonus.notes ? { notes: matchedBonus.notes } : {}),
              created_at: matchedBonus.created_at,
            },
          }
        }
        return { found: false, redeem_code: null }
      }
      if (path === '/api/v1/subsite-admin/redeem-codes') {
        if (method === 'GET') {
          return paginate(
            redeemCodes.map(({ full_code: _hidden, used_by_username: _u, ...pub }) => clone(pub)),
            query,
          )
        }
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
          redeemCodes.unshift(
            ...created.map((c) => ({
              ...c,
              full_code: c.code,
              code: `${c.code.slice(0, 8)}****`,
            })),
          )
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
        const hasPositiveUserId = Number.isInteger(Number(body.user_id)) && Number(body.user_id) > 0
        const userId = Number(body.user_id)
        const rawEmail = String(body.email || '').trim().toLowerCase()
        const amount = Number(body.amount)
        let target: (typeof downstreamUsers)[number] | undefined
        if (hasPositiveUserId) {
          target = downstreamUsers.find((u) => u.id === userId)
          if (!target) throw new PreviewError(404, '下级用户不存在')
          if (rawEmail && target.email.toLowerCase() !== rawEmail) {
            throw new PreviewError(400, '用户 ID 与邮箱不匹配')
          }
        } else if (rawEmail) {
          target = downstreamUsers.find((u) => u.email.toLowerCase() === rawEmail)
        }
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
        userOwnerTransferIn.set(target.id, Number(((userOwnerTransferIn.get(target.id) ?? 0) + amount).toFixed(4)))
        userOwnerNetFunded.set(target.id, Number(((userOwnerNetFunded.get(target.id) ?? 0) + amount).toFixed(4)))
        recordAudit(s.id, 'subsite.balance.transfer', 'user', String(target.id), {
          amount,
          user_email: target.email,
        })
        return {
          transfer_id: nextId++,
          user_id: target.id,
          user_email: target.email,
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
          resetCaptchaFields(rec)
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
        if (rec.admin_disabled_smtp) throw new PreviewError(403, '该安全配置已被平台管理员禁用', 'SUBSITE_SECURITY_ADMIN_DISABLED')
        const mode = String(body.smtp_mode || 'inherit_platform').trim().toLowerCase()
        if (!['inherit_platform', 'custom', 'disabled'].includes(mode)) throw new PreviewError(400, 'SMTP 模式无效', 'SUBSITE_SMTP_HOST_INVALID')
        if (mode !== 'custom') {
          resetSmtpFields(rec, mode as 'inherit_platform' | 'disabled')
        } else {
          const v = validateSmtpPayload(body)
          const originChanged = rec.smtp_mode !== 'custom' || v.host !== rec.smtp_host || v.port !== rec.smtp_port || v.username !== rec.smtp_username || v.useTls !== rec.smtp_use_tls
          const password = v.password.trim() ? v.password : (!originChanged ? rec.smtp_password : '')
          if (!password.trim()) throw new PreviewError(400, '请填写 SMTP 密码', 'SUBSITE_SMTP_PASSWORD_REQUIRED')
          Object.assign(rec, { smtp_mode: 'custom' as const, smtp_host: v.host, smtp_port: v.port, smtp_username: v.username, smtp_from_email: v.fromEmail, smtp_from_name: v.fromName, smtp_use_tls: v.useTls, smtp_password: password })
        }
        rec.updated_at = new Date().toISOString()
        recordAudit(s.id, 'subsite.security.smtp.update', 'security_config', String(s.id), { smtp_mode: rec.smtp_mode, smtp_host: rec.smtp_host })
        return toSecurityDTO(s.id)
      }
      if (method === 'POST' && path === '/api/v1/subsite-admin/security/smtp/test') {
        const rec = getSecurityRecord(s.id)
        if (rec.admin_disabled_smtp) throw new PreviewError(403, '该安全配置已被平台管理员禁用', 'SUBSITE_SECURITY_ADMIN_DISABLED')
        const v = validateSmtpPayload(body, true)
        if (!v.password.trim()) {
          const canReuse = rec.smtp_mode === 'custom' && v.host === rec.smtp_host && v.port === rec.smtp_port && v.username === rec.smtp_username && rec.smtp_password.trim() !== ''
          if (!canReuse) throw new PreviewError(400, '请填写 SMTP 密码', 'SUBSITE_SMTP_PASSWORD_REQUIRED')
        }
        return { ok: true }
      }

      // ==================== R1 Usage Logs & R3 Batch Ops ====================
      if (method === 'GET' && path === '/api/v1/subsite-admin/usage') {
        const rows = [...filterSubsiteUsage(query)].sort((a, b) => Date.parse(b.created_at) - Date.parse(a.created_at))
        return clone(paginate(rows, query))
      }
      if (method === 'GET' && path === '/api/v1/subsite-admin/usage/stats') {
        const rows = filterSubsiteUsage(query)
        return {
          ...summarizeUsage(rows),
          total_account_cost: 0,
          total_owner_cost: rows.reduce((sum, r) => sum + (typeof r.owner_cost === 'number' ? r.owner_cost : 0), 0),
        }
      }
      if (method === 'GET' && path === '/api/v1/subsite-admin/usage/dashboard/trend') {
        if (queryTrim(query, 'request_id')) {
          throw new PreviewError(400, 'request_id filter is not supported on usage chart endpoints', 'INVALID_REQUEST')
        }
        const granularity = queryTrim(query, 'granularity') || 'day'
        if (granularity !== 'day' && granularity !== 'hour') {
          throw new PreviewError(400, 'Invalid granularity, use day or hour', 'INVALID_REQUEST')
        }
        const trend = groupBuckets(filterSubsiteUsage(query), (r) => dateLabel(r.created_at, 'UTC', granularity === 'hour'))
          .map(([date, items]) => ({ date, ...chartSummary(items) }))
          .sort((a, b) => a.date.localeCompare(b.date))
        return { trend, start_date: (query.get('start_date') || '').slice(0, 10), end_date: (query.get('end_date') || '').slice(0, 10), granularity }
      }
      if (method === 'GET' && path === '/api/v1/subsite-admin/usage/dashboard/models') {
        if (queryTrim(query, 'request_id')) {
          throw new PreviewError(400, 'request_id filter is not supported on usage chart endpoints', 'INVALID_REQUEST')
        }
        const models = groupBuckets(filterSubsiteUsage(query), (r) => r.model || 'unknown')
          .map(([model, items]) => ({ model, ...chartSummary(items) }))
          .sort((a, b) => b.total_tokens - a.total_tokens)
        return { models, start_date: (query.get('start_date') || '').slice(0, 10), end_date: (query.get('end_date') || '').slice(0, 10) }
      }
      if (method === 'GET' && path === '/api/v1/subsite-admin/usage/users') {
        const keyword = (query.get('q') ?? query.get('search') ?? '').trim().toLowerCase()
        return clone(
          downstreamUsers
            .filter((u) => !keyword || `${u.email} ${u.username} ${u.id}`.toLowerCase().includes(keyword))
            .map((u) => {
              const deletedAt = (u as { deleted_at?: string | null }).deleted_at ?? undefined
              return { id: u.id, email: u.email, username: u.username, deleted: Boolean(deletedAt), ...(deletedAt ? { deleted_at: deletedAt } : {}) }
            }),
        )
      }
      if (method === 'GET' && path === '/api/v1/subsite-admin/usage/api-keys') {
        const userId = queryPositiveInt(query, 'user_id')
        const keyword = (query.get('q') ?? query.get('search') ?? '').trim().toLowerCase()
        const allKeys: Array<{ id: number; name: string; user_id: number }> = []
        for (const [uid, keys] of userApiKeys.entries()) {
          if (userId > 0 && uid !== userId) continue
          for (const k of keys) {
            if (!keyword || k.name.toLowerCase().includes(keyword)) allKeys.push({ id: k.id, name: k.name, user_id: uid })
          }
        }
        return allKeys
      }
      if (method === 'GET' && path === '/api/v1/subsite-admin/usage/groups') {
        return [
          ...subsiteGroups.map((g) => ({ id: g.group_id, name: g.display_name || g.group_name, platform: g.platform })),
          ...selfOperatedGroups.map((g) => ({ id: g.id, name: g.name, platform: g.platform })),
        ]
      }
      if (method === 'POST' && path === '/api/v1/subsite-admin/announcements/batch') {
        const action = bodyTrim(body, 'action')
        const res = runIdBatch(body.ids, (id) => {
          const idx = announcements.findIndex((a) => a.id === id)
          if (idx < 0) return false
          if (action === 'delete') announcements.splice(idx, 1)
          else if (action === 'enable') announcements[idx].status = 'active'
          else if (action === 'disable') announcements[idx].status = 'draft'
          else if (action === 'status') {
            const targetStatus = bodyTrim(body, 'status')
            if (!['draft', 'active', 'archived'].includes(targetStatus)) {
              throw new PreviewError(400, 'announcement status is invalid', 'ANNOUNCEMENT_STATUS_INVALID')
            }
            announcements[idx].status = targetStatus as SubsiteAnnouncement['status']
          }
        })
        recordAudit(s.id, 'subsite.announcements.batch', 'announcement', String(res.success_ids[0] ?? 0), { action, count: res.success_count })
        return res
      }
      if (method === 'POST' && path === '/api/v1/subsite-admin/users/batch') {
        const action = bodyTrim(body, 'action')
        const reclaimMode = String(body.reclaim_mode || 'none')
        const batchReason = bodyTrim(body, 'reason')
        const batchIdempKey = bodyTrim(body, 'idempotency_key')
        let reclaimedBalance = 0, reclaimedBonus = 0, ownerRefundedTotal = 0, forfeitedTotal = 0
        const res = runIdBatch(body.ids, (id) => {
          const u = downstreamUsers.find((item) => item.id === id)
          if (!u) return false
          if (action === 'enable') u.status = 'active'
          else if (action === 'disable') {
            if (reclaimMode === 'owner_funded' || reclaimMode === 'all_available') {
              const itemKey = batchIdempKey ? `${s.id}:bdr:${batchIdempKey}:u:${id}` : ''
              const prev = itemKey ? clawbackIdemp.get(itemKey) : undefined
              if (prev) {
                if (String(prev.channel) !== `dr:${reclaimMode}` || prev.userId !== id || prev.reason !== batchReason) return false
                const st = prev.result as unknown as { balance_deducted: number; bonus_deducted: number; owner_refunded: number; forfeited_amount: number }
                reclaimedBalance = roundNum(reclaimedBalance + st.balance_deducted, 8)
                reclaimedBonus = roundNum(reclaimedBonus + st.bonus_deducted, 8)
                ownerRefundedTotal = roundNum(ownerRefundedTotal + st.owner_refunded, 8)
                forfeitedTotal = roundNum(forfeitedTotal + st.forfeited_amount, 8)
                return true
              }
              u.status = 'disabled'
              const avail = Math.max(0, roundNum(u.balance - roundNum(userUnsettledBalance.get(id) ?? 0, 8), 8))
              const net = roundNum(userOwnerNetFunded.get(id) ?? 0, 8)
              const balDed = reclaimMode === 'owner_funded' ? Math.min(avail, net) : avail
              const ref = Math.min(balDed, net)
              const forf = Math.max(0, balDed - ref)
              u.balance = roundNum(Math.max(0, u.balance - balDed), 8)
              ownerUser.balance = roundNum(ownerUser.balance + ref, 8)
              userOwnerClawbackOut.set(id, roundNum((userOwnerClawbackOut.get(id) ?? 0) + ref, 8))
              userOwnerNetFunded.set(id, roundNum(Math.max(0, net - ref), 8))
              const bonusDed = reclaimMode === 'all_available' ? roundNum(userBonusBalances.get(id) ?? 0, 8) : 0
              if (reclaimMode === 'all_available') userBonusBalances.set(id, 0)
              reclaimedBalance = roundNum(reclaimedBalance + balDed, 8)
              reclaimedBonus = roundNum(reclaimedBonus + bonusDed, 8)
              ownerRefundedTotal = roundNum(ownerRefundedTotal + ref, 8)
              forfeitedTotal = roundNum(forfeitedTotal + forf, 8)
              if (itemKey) {
                clawbackIdemp.set(itemKey, {
                  channel: `dr:${reclaimMode}` as 'bonus' | 'balance', userId: id, zeroOut: reclaimMode === 'all_available',
                  requestedAmount: 0, reason: batchReason,
                  result: { balance_deducted: balDed, bonus_deducted: bonusDed, owner_refunded: ref, forfeited_amount: forf } as never,
                })
              }
            } else u.status = 'disabled'
          } else if (action === 'disable_balance') u.balance_disabled = true
          else if (action === 'enable_balance') u.balance_disabled = false
          else if (action === 'set_allowed_groups') u.allowed_groups = Array.isArray(body.allowed_groups) ? body.allowed_groups.map(Number) : []
        })
        recordAudit(s.id, 'subsite.users.batch', 'user', String(res.success_ids[0] ?? 0), { action, reclaim_mode: reclaimMode, count: res.success_count })
        return {
          ...res,
          ...(action === 'disable' && reclaimMode !== 'none'
            ? { reclaimed_balance: reclaimedBalance, reclaimed_bonus: reclaimedBonus, owner_refunded: ownerRefundedTotal, forfeited_amount: forfeitedTotal }
            : {}),
        } satisfies SubsiteBatchResult
      }
      if (method === 'POST' && path === '/api/v1/subsite-admin/redeem-codes/batch-revoke') {
        let refundedAmount = 0
        const res = runIdBatch(body.ids, (id) => {
          const code = redeemCodes.find((c) => c.id === id)
          if (!code || code.status !== 'unused') return false
          code.status = 'revoked'
          refundedAmount = roundNum(refundedAmount + code.value)
          ownerUser.balance = roundNum(ownerUser.balance + code.value)
        })
        recordAudit(s.id, 'subsite.redeem_codes.batch_revoke', 'redeem_code', String(res.success_ids[0] ?? 0), { count: res.success_count, refundedAmount })
        return { ...res, refunded_amount: refundedAmount } satisfies SubsiteBatchResult
      }
      if (method === 'POST' && path === '/api/v1/subsite-admin/tickets/batch') {
        const action = bodyTrim(body, 'action')
        const targetStatus = action === 'resolve' ? 'resolved' : action === 'close' ? 'closed' : String(body.status || 'resolved')
        const res = runIdBatch(body.ids, (id) => {
          const tk = tickets.find((item) => item.id === id)
          if (!tk) return false
          tk.status = targetStatus
          tk.updated_at = new Date().toISOString()
        })
        recordAudit(s.id, 'subsite.tickets.batch', 'ticket', String(res.success_ids[0] ?? 0), { action, count: res.success_count })
        return res
      }
      if (method === 'POST' && path === '/api/v1/subsite-admin/affiliate-user-rates/batch') {
        const action = bodyTrim(body, 'action')
        const res = runIdBatch(body.user_ids, (uid) => {
          if (!downstreamUsers.some((item) => item.id === uid)) return false
          if (action === 'clear') affiliateUserRateOverrides.delete(uid)
          else {
            const parsed = Number(body.rate_percent)
            if (!Number.isFinite(parsed) || parsed < 0 || parsed > 100) {
              throw new PreviewError(400, '邀请返利比例须在 0 至 100 之间', 'SUBSITE_INVITE_RATE_INVALID')
            }
            affiliateUserRateOverrides.set(uid, { rate_percent: parsed, updated_at: new Date().toISOString() })
          }
        })
        recordAudit(s.id, 'subsite.affiliate_user_rates.batch', 'affiliate_config', String(s.id), { action, count: res.success_count })
        return res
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
      if (method === 'GET' && path === '/api/v1/subsite-admin/affiliate-records') {
        const rawAction = (query.get('action') || '').trim()
        const rawSource = (query.get('source_type') || '').trim()
        const rawStatus = (query.get('status') || '').trim()
        const action = rawAction === 'all' ? '' : rawAction
        const sourceType = rawSource === 'all' ? '' : rawSource
        const status = rawStatus === 'all' ? '' : rawStatus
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
        const filtered = subsiteAffiliateRecords.filter((item) => {
          if (action && item.action !== action) return false
          if (sourceType && item.source_type !== sourceType) return false
          if (status && item.status !== status) return false
          if (search) {
            const hay = `${item.inviter_email} ${item.inviter_username} ${item.inviter_id} ${item.invitee_email} ${item.invitee_username} ${item.invitee_id}`.toLowerCase()
            if (!hay.includes(search)) return false
          }
          const ts = Date.parse(item.created_at)
          if (Number.isFinite(startMs) && ts < startMs) return false
          if (Number.isFinite(endMs) && ts > endMs) return false
          return true
        })
        const sortBy = (query.get('sort_by') || 'created_at').trim()
        const sortOrder = (query.get('sort_order') || 'desc').trim().toLowerCase() === 'asc' ? 1 : -1
        const sorted = [...filtered].sort((a, b) => {
          const val = (r: SubsiteAffiliateRecord): number => {
            if (sortBy === 'rebate_amount') return r.rebate_amount
            if (sortBy === 'principal_amount') return r.principal_amount ?? 0
            if (sortBy === 'platform_amount') return r.platform_amount
            if (sortBy === 'subsite_owner_excess_amount') return r.subsite_owner_excess_amount
            if (sortBy === 'frozen_until') return r.frozen_until ? Date.parse(r.frozen_until) : 0
            return Date.parse(r.created_at)
          }
          return (val(a) - val(b)) * sortOrder
        })
        const summary = filtered.reduce(
          (acc, r) => {
            if (r.action === 'accrue') acc.total_accrued += Math.abs(r.rebate_amount)
            else acc.total_reversed += Math.abs(r.rebate_amount)
            acc.platform_amount += r.platform_amount
            acc.subsite_owner_excess_amount += r.subsite_owner_excess_amount
            acc.owner_commission_deducted += r.owner_commission_deducted
            acc.owner_balance_deducted += r.owner_balance_deducted
            return acc
          },
          {
            total_accrued: 0,
            total_reversed: 0,
            platform_amount: 0,
            subsite_owner_excess_amount: 0,
            owner_commission_deducted: 0,
            owner_balance_deducted: 0,
          },
        )
        return clone({
          ...paginate(sorted, query),
          summary: {
            total_accrued: roundNum(summary.total_accrued, 2),
            total_reversed: roundNum(summary.total_reversed, 2),
            platform_amount: roundNum(summary.platform_amount, 2),
            subsite_owner_excess_amount: roundNum(summary.subsite_owner_excess_amount, 2),
            owner_commission_deducted: roundNum(summary.owner_commission_deducted, 2),
            owner_balance_deducted: roundNum(summary.owner_balance_deducted, 2),
          },
        })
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
        if (method === 'GET') return clone(paginate(filterSelfAccounts(query), query))
        if (method === 'POST') {
          const name = bodyTrim(body, 'name')
          const platform = bodyTrim(body, 'platform').toLowerCase()
          const accType = bodyTrim(body, 'type').toLowerCase() || 'apikey'
          if (!name) throw new PreviewError(400, '请输入账号名称', 'SELF_OPERATED_ACCOUNT_NAME_REQUIRED')
          if (!platform || platform === 'composite') {
            throw new PreviewError(400, '不支持的自营平台', 'SELF_OPERATED_GROUP_PLATFORM_INVALID')
          }
          const rawCreds = body.credentials && typeof body.credentials === 'object' && !Array.isArray(body.credentials)
            ? (body.credentials as Record<string, unknown>) : undefined
          const rawExtra = body.extra && typeof body.extra === 'object' && !Array.isArray(body.extra)
            ? (body.extra as Record<string, unknown>) : undefined
          validateSubsiteAccountUrlsOutbound(rawCreds, rawExtra)
          const { probeEnabled, rateSyncEnabled } = parseProbeFlags(body, accType)
          const persistedCreds = mergeAccountCreds({}, rawCreds)
          const persistedExtra: NonNullable<SubsiteSelfOperatedAccount['extra']> = {}
          if (typeof rawExtra?.custom_base_url === 'string' && rawExtra.custom_base_url.trim()) persistedExtra.custom_base_url = rawExtra.custom_base_url.trim()
          if (probeEnabled !== undefined) persistedExtra.upstream_billing_probe_enabled = probeEnabled
          if (rateSyncEnabled !== undefined) persistedExtra.upstream_billing_rate_sync_enabled = rateSyncEnabled
          if (rawExtra?.upstream_balance_alert && typeof rawExtra.upstream_balance_alert === 'object' && !Array.isArray(rawExtra.upstream_balance_alert)) {
            persistedExtra.upstream_balance_alert = clone(rawExtra.upstream_balance_alert) as NonNullable<SubsiteSelfOperatedAccount['extra']>['upstream_balance_alert']
          }
          const createdAt = new Date().toISOString()
          const item: SubsiteSelfOperatedAccount = {
            id: nextId++, name, notes: typeof body.notes === 'string' ? body.notes : null, platform, type: accType,
            credentials: persistedCreds, credentials_status: { configured: true },
            ...(Object.keys(persistedExtra).length > 0 ? { extra: persistedExtra } : {}),
            concurrency: Number(body.concurrency || 10), priority: Number(body.priority ?? 50),
            rate_multiplier: body.rate_multiplier ? Number(body.rate_multiplier) : 1,
            status: 'active', schedulable: true,
            group_ids: Array.isArray(body.group_ids) ? body.group_ids.map(Number) : [],
            created_at: createdAt, updated_at: createdAt,
          }
          selfOperatedAccounts.unshift(item)
          syncSelfOperatedGroupCounts()
          recordAudit(s.id, 'subsite.self_operated_account.create', 'self_operated_account', String(item.id), { name: item.name, platform: item.platform })
          return clone(item)
        }
      }
      if (method === 'POST' && path === '/api/v1/subsite-admin/self-operated/accounts/batch') {
        const action = bodyTrim(body, 'action')
        const updates =
          body.updates && typeof body.updates === 'object' && !Array.isArray(body.updates)
            ? (body.updates as Record<string, unknown>)
            : {}
        const res = runIdBatch(body.ids, (id) => {
          const idx = selfOperatedAccounts.findIndex((a) => a.id === id)
          if (idx < 0) return false
          if (action === 'delete') selfOperatedAccounts.splice(idx, 1)
          else {
            const acc = selfOperatedAccounts[idx]
            if (action === 'enable') acc.status = 'active'
            else if (action === 'disable') acc.status = 'disabled'
            else if (action === 'set_schedulable') acc.schedulable = Boolean(body.schedulable)
            else if (action === 'clear_error') {
              acc.status = 'active'
              acc.error_message = undefined
              acc.rate_limited_at = null
              acc.rate_limit_reset_at = null
              acc.overload_until = null
              acc.temp_unschedulable_until = null
              acc.temp_unschedulable_reason = null
              acc.schedulable = true
            } else if (action === 'batch_update') {
              const reqProbe =
                typeof updates.probe_enabled === 'boolean'
                  ? updates.probe_enabled
                  : typeof body.probe_enabled === 'boolean'
                    ? body.probe_enabled
                    : undefined
              const reqRateSync =
                typeof updates.rate_sync_enabled === 'boolean'
                  ? updates.rate_sync_enabled
                  : typeof body.rate_sync_enabled === 'boolean'
                    ? body.rate_sync_enabled
                    : undefined
              if ((reqProbe === true || reqRateSync === true) && acc.type !== 'apikey') return false
              if (reqProbe !== undefined || reqRateSync !== undefined) {
                const nextExtra = { ...(acc.extra ?? {}) }
                const effProbe = reqRateSync === true ? true : reqProbe
                const effSync = effProbe === false ? false : reqRateSync
                if (effProbe !== undefined) nextExtra.upstream_billing_probe_enabled = effProbe
                if (effSync !== undefined) nextExtra.upstream_billing_rate_sync_enabled = effSync
                acc.extra = nextExtra
              }
              if (typeof updates.rate_multiplier === 'number') {
                if (acc.extra?.upstream_billing_rate_sync_enabled === true) return false
                acc.rate_multiplier = updates.rate_multiplier
              }
              if (typeof updates.concurrency === 'number') acc.concurrency = updates.concurrency
              if (typeof updates.priority === 'number') acc.priority = updates.priority
              if (typeof updates.schedulable === 'boolean') acc.schedulable = updates.schedulable
              if (Array.isArray(updates.group_ids)) acc.group_ids = updates.group_ids.map(Number)
            }
            acc.updated_at = new Date().toISOString()
          }
        })
        syncSelfOperatedGroupCounts()
        recordAudit(s.id, 'subsite.self_operated_account.batch', 'self_operated_account', String(res.success_ids[0] ?? 0), { action, count: res.success_count })
        return res
      }
      const selfAccDupMatch = path.match(/^\/api\/v1\/subsite-admin\/self-operated\/accounts\/(\d+)\/duplicate$/)
      if (method === 'POST' && selfAccDupMatch) {
        const source = findSelfAccount(Number(selfAccDupMatch[1]))
        const idempotencyKey = (headers['idempotency-key'] ?? headers['Idempotency-Key'] ?? '').trim()
        const cacheKey = idempotencyKey ? `${source.id}:${idempotencyKey}` : ''
        const cached = cacheKey ? duplicateAccountIdempotency.get(cacheKey) : undefined
        if (cached) return clone(cached)
        const nowIso = new Date().toISOString()
        const copyItem: SubsiteSelfOperatedAccount = {
          ...clone(source), id: nextId++, name: bodyTrim(body, 'name') || `${source.name} (Copy)`,
          status: 'active', schedulable: false, group_ids: [...(source.group_ids || [])],
          created_at: nowIso, updated_at: nowIso,
        }
        if (copyItem.extra) delete copyItem.extra.upstream_balance_alert_state
        selfOperatedAccounts.unshift(copyItem)
        syncSelfOperatedGroupCounts()
        if (cacheKey) duplicateAccountIdempotency.set(cacheKey, clone(copyItem))
        recordAudit(s.id, 'subsite.self_operated_account.duplicate', 'self_operated_account', String(copyItem.id), { source_id: source.id })
        return clone(copyItem)
      }
      const selfAccStatusMatch = path.match(/^\/api\/v1\/subsite-admin\/self-operated\/accounts\/(\d+)\/status$/)
      if (method === 'PATCH' && selfAccStatusMatch) {
        const acc = findSelfAccount(Number(selfAccStatusMatch[1]))
        if (body.status === 'active' || body.status === 'disabled') acc.status = body.status
        if (typeof body.schedulable === 'boolean') acc.schedulable = body.schedulable
        acc.updated_at = new Date().toISOString()
        syncSelfOperatedGroupCounts()
        recordAudit(s.id, 'subsite.self_operated_account.status.update', 'self_operated_account', String(acc.id), { status: acc.status, schedulable: acc.schedulable })
        return clone(acc)
      }
      const selfAccMatch = path.match(/^\/api\/v1\/subsite-admin\/self-operated\/accounts\/(\d+)$/)
      if (selfAccMatch) {
        const idx = findIndexOr404(selfOperatedAccounts, (a) => a.id === Number(selfAccMatch[1]), '自营账号不存在', 'SUBSITE_SELF_OPERATED_ISOLATION')
        if (method === 'GET') return clone(selfOperatedAccounts[idx])
        if (method === 'PUT') {
          const acc = selfOperatedAccounts[idx]
          const nextCreds = body.credentials && typeof body.credentials === 'object' && !Array.isArray(body.credentials)
            ? (body.credentials as Record<string, unknown>) : undefined
          const nextExtraInput = body.extra && typeof body.extra === 'object' && !Array.isArray(body.extra)
            ? (body.extra as Record<string, unknown>) : undefined
          validateSubsiteAccountUrlsOutbound(nextCreds, nextExtraInput)
          const nextType = bodyTrim(body, 'type').toLowerCase() || acc.type
          const { probeEnabled: requestedProbeEnabled, rateSyncEnabled: requestedRateSyncEnabled } = parseProbeFlags(body, nextType)
          if (requestedProbeEnabled !== undefined || requestedRateSyncEnabled !== undefined || nextExtraInput) {
            const mergedExtra: NonNullable<SubsiteSelfOperatedAccount['extra']> = { ...(acc.extra ?? {}) }
            if (typeof nextExtraInput?.custom_base_url === 'string' && nextExtraInput.custom_base_url.trim()) mergedExtra.custom_base_url = nextExtraInput.custom_base_url.trim()
            if (requestedProbeEnabled !== undefined) mergedExtra.upstream_billing_probe_enabled = requestedProbeEnabled
            if (requestedRateSyncEnabled !== undefined) mergedExtra.upstream_billing_rate_sync_enabled = requestedRateSyncEnabled
            if (nextExtraInput && 'upstream_balance_alert' in nextExtraInput) {
              const incomingAlert = nextExtraInput.upstream_balance_alert
              if (incomingAlert === null) {
                mergedExtra.upstream_balance_alert = { enabled: false, cooldown_minutes: 60, notify_email: true, notify_bark: true }
                delete mergedExtra.upstream_balance_alert_state
              } else if (incomingAlert && typeof incomingAlert === 'object' && !Array.isArray(incomingAlert)) {
                const clonedAlert = clone(incomingAlert) as NonNullable<SubsiteSelfOperatedAccount['extra']>['upstream_balance_alert']
                mergedExtra.upstream_balance_alert = clonedAlert
                if (!clonedAlert?.enabled) delete mergedExtra.upstream_balance_alert_state
              }
            }
            if (requestedProbeEnabled === false || nextType !== 'apikey') delete mergedExtra.upstream_balance_alert_state
            acc.extra = mergedExtra
          }
          if (typeof body.rate_multiplier === 'number') {
            if (acc.extra?.upstream_billing_rate_sync_enabled === true) {
              throw new PreviewError(409, '已开启上游倍率自动同步，请先关闭后再手动修改倍率', 'UPSTREAM_BILLING_RATE_SYNC_CONFLICT')
            }
            acc.rate_multiplier = body.rate_multiplier
          }
          if (bodyTrim(body, 'name')) acc.name = bodyTrim(body, 'name')
          if (bodyTrim(body, 'type')) acc.type = nextType
          if (typeof body.notes === 'string' || body.notes === null) acc.notes = body.notes
          if (typeof body.concurrency === 'number') acc.concurrency = body.concurrency
          if (typeof body.priority === 'number') acc.priority = body.priority
          if (typeof body.schedulable === 'boolean') acc.schedulable = body.schedulable
          if (body.status === 'active' || body.status === 'disabled') acc.status = body.status
          if (nextCreds) acc.credentials = mergeAccountCreds(acc.credentials || {}, nextCreds)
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

      // ==================== R4: Self-Operated Models, Upstream Billing Probe & Rate Sync ====================
      const selfAccTestMatch = path.match(/^\/api\/v1\/subsite-admin\/self-operated\/accounts\/(\d+)\/test$/)
      if (method === 'POST' && selfAccTestMatch) {
        if (s.status !== 'active') throw new PreviewError(403, '分站状态异常，无法执行操作', 'SUBSITE_INACTIVE')
        const acc = findSelfAccount(Number(selfAccTestMatch[1]))
        validateSubsiteAccountUrlsOutbound(acc.credentials as Record<string, unknown> | undefined, acc.extra as Record<string, unknown> | undefined)
        return clone(acc)
      }
      const selfAccModelsMatch = path.match(/^\/api\/v1\/subsite-admin\/self-operated\/accounts\/(\d+)\/models$/)
      if (method === 'GET' && selfAccModelsMatch) {
        const acc = findSelfAccount(Number(selfAccModelsMatch[1]))
        const ids = platformPreviewModels[acc.platform] ?? [`${acc.platform}-default`]
        return ids.map((id) => ({ id, display_name: id, created_at: acc.created_at, type: 'model' }))
      }
      const selfAccSyncModelsMatch = path.match(/^\/api\/v1\/subsite-admin\/self-operated\/accounts\/(\d+)\/models\/sync-upstream$/)
      if (method === 'POST' && selfAccSyncModelsMatch) {
        const acc = findSelfAccount(Number(selfAccSyncModelsMatch[1]))
        return { models: clone(platformPreviewModels[acc.platform] ?? [`${acc.platform}-default`]) }
      }
      if (method === 'POST' && path === '/api/v1/subsite-admin/self-operated/accounts/models/sync-upstream-preview') {
        validateSubsiteAccountUrlsOutbound(body)
        const platform = bodyTrim(body, 'platform').toLowerCase() || 'anthropic'
        return { models: clone(platformPreviewModels[platform] ?? [`${platform}-preview`]) }
      }
      const selfAccDetectReqIdMatch = path.match(/^\/api\/v1\/subsite-admin\/self-operated\/accounts\/(\d+)\/upstream-request-id-header\/detect$/)
      if (method === 'POST' && selfAccDetectReqIdMatch) {
        findSelfAccount(Number(selfAccDetectReqIdMatch[1]))
        return { detected_header: 'X-Client-Request-ID', candidates: [{ header: 'X-Client-Request-ID', source: 'known' }, { header: 'x-request-id', source: 'known' }], status_code: 200, found: true }
      }
      if (method === 'POST' && path === '/api/v1/subsite-admin/self-operated/accounts/upstream-request-id-header/detect-preview') {
        validateSubsiteAccountUrlsOutbound(body)
        return { detected_header: 'X-Oneapi-Request-Id', candidates: [{ header: 'X-Oneapi-Request-Id', source: 'known' }, { header: 'x-request-id', source: 'known' }], status_code: 200, found: true }
      }
      if (method === 'GET' && path === '/api/v1/subsite-admin/self-operated/accounts/upstream-billing-rates') {
        const paged = paginate(filterSelfAccounts(query, true), query)
        return {
          items: paged.items.map((acc) => ({
            account_id: acc.id,
            snapshot: acc.extra?.upstream_billing_probe ? clone(acc.extra.upstream_billing_probe) : null,
            ...(acc.extra?.upstream_balance_alert_state ? { balance_alert_state: clone(acc.extra.upstream_balance_alert_state) } : {}),
          })),
          total: paged.total, page: paged.page, page_size: paged.page_size,
        }
      }
      if (method === 'POST' && path === '/api/v1/subsite-admin/self-operated/accounts/upstream-billing-probe/batch') {
        const ids = Array.isArray(body.account_ids) ? body.account_ids.map(Number) : []
        const results: UpstreamBillingProbeResult[] = []
        for (const id of ids) {
          const acc = selfOperatedAccounts.find((a) => a.id === id)
          if (!acc) continue
          const nowIso = new Date().toISOString()
          const nextIso = new Date(Date.now() + 10 * MIN_MS).toISOString()
          const prev = acc.extra?.upstream_billing_probe
          const snap = prev
            ? { ...clone(prev), last_attempt_at: nowIso, next_probe_at: nextIso, received_at: nowIso }
            : buildDefaultProbeSnapshot(acc.rate_multiplier ?? 1, nowIso, nextIso)
          acc.extra = { ...(acc.extra ?? {}), upstream_billing_probe: snap }
          results.push({ account_id: acc.id, snapshot: clone(snap) })
        }
        return { results }
      }
      const selfAccProbeMatch = path.match(/^\/api\/v1\/subsite-admin\/self-operated\/accounts\/(\d+)\/upstream-billing-probe$/)
      if (selfAccProbeMatch) {
        const acc = findSelfAccount(Number(selfAccProbeMatch[1]))
        if (method === 'PUT') {
          if (typeof body.enabled !== 'boolean') throw new PreviewError(400, 'Invalid request parameters', 'INVALID_REQUEST')
          if (acc.type !== 'apikey') throw new PreviewError(400, '仅 API Key 账号支持上游账单探针', 'UPSTREAM_BILLING_PROBE_ACCOUNT_INVALID')
          if (body.rate_sync_enabled === true && !body.enabled) {
            throw new PreviewError(400, '开启倍率自动同步需要先开启上游账单探针', 'UPSTREAM_BILLING_RATE_SYNC_REQUIRES_PROBE')
          }
          const nextExtra = { ...(acc.extra ?? {}), upstream_billing_probe_enabled: body.enabled }
          if (!body.enabled) nextExtra.upstream_billing_rate_sync_enabled = false
          else if (typeof body.rate_sync_enabled === 'boolean') nextExtra.upstream_billing_rate_sync_enabled = body.rate_sync_enabled
          acc.extra = nextExtra
          acc.updated_at = new Date().toISOString()
          return { account_id: acc.id, enabled: body.enabled, ...(typeof body.rate_sync_enabled === 'boolean' ? { rate_sync_enabled: body.rate_sync_enabled } : {}) }
        }
        if (method === 'POST') {
          const nowIso = new Date().toISOString()
          const nextIso = new Date(Date.now() + 10 * MIN_MS).toISOString()
          const prev = acc.extra?.upstream_billing_probe
          if (body.confirm_rate_anomaly === true) {
            const expectedRate = typeof body.expected_rate_multiplier === 'number' ? body.expected_rate_multiplier : Number.NaN
            if (!Number.isFinite(expectedRate) || expectedRate <= 0) {
              throw new PreviewError(400, '确认覆盖异常倍率时必须提供预期倍率', 'INVALID_REQUEST')
            }
            if (prev?.rate_sync_rejected_reason && acc.extra?.upstream_billing_probe_enabled !== false && acc.extra?.upstream_billing_rate_sync_enabled === true) {
              const overrideVal = prev.rate_sync_rejected_value ?? 1
              if (Math.abs(expectedRate - overrideVal) <= 1e-6) {
                acc.rate_multiplier = overrideVal
                const snap = buildDefaultProbeSnapshot(overrideVal, nowIso, nextIso)
                acc.extra = { ...(acc.extra ?? {}), upstream_billing_probe: snap }
                acc.updated_at = nowIso
                return { account_id: acc.id, snapshot: clone(snap) } satisfies UpstreamBillingProbeResult
              }
              const rejectedSnap = {
                ...clone(prev), last_attempt_at: nowIso, next_probe_at: nextIso, received_at: nowIso,
                rate_sync_rejected_reason: 'confirmed_rate_changed', rate_sync_rejected_value: overrideVal, rate_sync_rejected_at: nowIso,
              }
              acc.extra = { ...(acc.extra ?? {}), upstream_billing_probe: rejectedSnap }
              return { account_id: acc.id, snapshot: clone(rejectedSnap) } satisfies UpstreamBillingProbeResult
            }
          }
          const snap = prev
            ? { ...clone(prev), last_attempt_at: nowIso, next_probe_at: nextIso, received_at: nowIso }
            : buildDefaultProbeSnapshot(acc.rate_multiplier ?? 1, nowIso, nextIso)
          acc.extra = { ...(acc.extra ?? {}), upstream_billing_probe: snap }
          return { account_id: acc.id, snapshot: clone(snap) } satisfies UpstreamBillingProbeResult
        }
      }

      // ==================== R5: Self-Operated Channel Pricing & Monitor V2 ====================
      if (method === 'GET' && path === '/api/v1/subsite-admin/self-operated/channels/model-pricing') {
        return clone(defaultModelPricingMap[queryTrim(query, 'model')] ?? { found: false })
      }
      if (method === 'GET' && path === '/api/v1/subsite-admin/self-operated/channels/pricing/sync-models') {
        return { models: clone(platformPreviewModels[queryLower(query, 'platform') || 'anthropic'] ?? []) }
      }
      if (path === '/api/v1/subsite-admin/self-operated/channels') {
        if (method === 'GET') {
          const filtered = filterList(selfOperatedChannels, query, {
            exact: { status: (c) => c.status },
            searchFields: (c) => [c.name],
          })
          return clone({ items: filtered, total: filtered.length })
        }
        if (method === 'POST') {
          const reqGroupIds = Array.isArray(body.group_ids) ? body.group_ids.map(Number) : []
          assertChannelGroupsOwned(reqGroupIds)
          const nowIso = new Date().toISOString()
          const domesticDefaultEnabled = Boolean(body.domestic_default_pricing_enabled)
          const domesticPeakEnabled = Boolean(body.domestic_official_peak_enabled)
          const reqModelPricing = Array.isArray(body.model_pricing) ? (clone(body.model_pricing) as Channel['model_pricing']) : []
          const hasDomesticPricing = reqModelPricing.some(p => p?.pricing_currency === 'CNY')
          const defaultDomesticRate = domesticDefaultEnabled || domesticPeakEnabled || hasDomesticPricing ? 1 : null
          const ch: Channel = {
            id: nextId++, name: bodyTrim(body, 'name') || `Self Channel #${nextId}`,
            description: String(body.description || ''), status: 'active',
            billing_model_source: String(body.billing_model_source || 'channel_mapped') as Channel['billing_model_source'],
            restrict_models: Boolean(body.restrict_models), group_ids: reqGroupIds,
            model_pricing: reqModelPricing,
            model_mapping: (body.model_mapping as Channel['model_mapping']) || {},
            apply_pricing_to_account_stats: Boolean(body.apply_pricing_to_account_stats),
            account_stats_pricing_rules: Array.isArray(body.account_stats_pricing_rules) ? (clone(body.account_stats_pricing_rules) as Channel['account_stats_pricing_rules']) : [],
            domestic_default_pricing_enabled: domesticDefaultEnabled,
            domestic_cny_exchange_rate: typeof body.domestic_cny_exchange_rate === 'number' ? body.domestic_cny_exchange_rate : defaultDomesticRate,
            domestic_official_peak_enabled: domesticPeakEnabled,
            created_at: nowIso, updated_at: nowIso,
          }
          selfOperatedChannels.unshift(ch)
          return clone(ch)
        }
      }
      const selfChMatch = path.match(/^\/api\/v1\/subsite-admin\/self-operated\/channels\/(\d+)$/)
      if (selfChMatch) {
        const chId = Number(selfChMatch[1])
        const idx = findIndexOr404(selfOperatedChannels, (c) => c.id === chId, '自营通道不存在', 'SELF_OPERATED_CHANNEL_NOT_FOUND')
        if (method === 'GET') return clone(selfOperatedChannels[idx])
        if (method === 'PUT') {
          const ch = selfOperatedChannels[idx]
          if (Array.isArray(body.group_ids)) {
            const reqGroupIds = body.group_ids.map(Number)
            assertChannelGroupsOwned(reqGroupIds, chId)
            ch.group_ids = reqGroupIds
          }
          if (bodyTrim(body, 'name')) ch.name = bodyTrim(body, 'name')
          if (typeof body.description === 'string') ch.description = body.description
          if (body.status === 'active' || body.status === 'disabled') ch.status = body.status
          if (typeof body.billing_model_source === 'string') ch.billing_model_source = body.billing_model_source as Channel['billing_model_source']
          if (typeof body.restrict_models === 'boolean') ch.restrict_models = body.restrict_models
          delete ch.features_config
          if (Array.isArray(body.model_pricing)) ch.model_pricing = clone(body.model_pricing) as Channel['model_pricing']
          if (body.model_mapping && typeof body.model_mapping === 'object') ch.model_mapping = clone(body.model_mapping) as Channel['model_mapping']
          if (typeof body.apply_pricing_to_account_stats === 'boolean') ch.apply_pricing_to_account_stats = body.apply_pricing_to_account_stats
          if (Array.isArray(body.account_stats_pricing_rules)) ch.account_stats_pricing_rules = clone(body.account_stats_pricing_rules) as Channel['account_stats_pricing_rules']
          if (typeof body.domestic_default_pricing_enabled === 'boolean') ch.domestic_default_pricing_enabled = body.domestic_default_pricing_enabled
          if (body.domestic_cny_exchange_rate !== undefined) ch.domestic_cny_exchange_rate = typeof body.domestic_cny_exchange_rate === 'number' ? body.domestic_cny_exchange_rate : null
          if (typeof body.domestic_official_peak_enabled === 'boolean') ch.domestic_official_peak_enabled = body.domestic_official_peak_enabled
          ch.updated_at = new Date().toISOString()
          return clone(ch)
        }
        if (method === 'DELETE') {
          selfOperatedChannels.splice(idx, 1)
          return { message: 'deleted' }
        }
      }

      if (path.startsWith('/api/v1/subsite-admin/self-operated/channel-monitor-v2/') && method === 'GET') {
        const range = query.get('range') || '90m'
        const rangeWindowMs = range === '24h' ? DAY : range === '7d' ? 7 * DAY : range === '30d' ? 30 * DAY : 90 * MIN_MS
        const bucketSeconds = range === '30d' ? 86400 : range === '7d' ? 3600 : range === '24h' ? 1800 : 300
        const monitorCoverage = {
          range, requested_start: at(-rangeWindowMs), requested_end: now.toISOString(),
          coverage_start: at(-30 * DAY), data_through: at(-45_000), computed_at: now.toISOString(),
          aggregation_lag_seconds: 45, coverage_complete: true, bucket_seconds: bucketSeconds, bootstrap: null,
        }
        const emptyMetrics = {
          request_count: 0, success_requests: 0, error_requests: 0, token_count: 0, error_rate: 0,
          cache_rate: 0, cache_rate_numerator: 0, cache_rate_denominator: 0, rpm: 0, tpm: 0,
          ttft: { sample_count: 0, p50_ms: null, p95_ms: null, p90_ms: null, avg_ms: null },
          duration: { sample_count: 0, p50_ms: null, p95_ms: null, p90_ms: null, avg_ms: null },
        }
        const okMetrics = {
          request_count: 420, success_requests: 412, error_requests: 8, token_count: 1_604_400, error_rate: 0.019,
          cache_rate: 0.64, cache_rate_numerator: 269, cache_rate_denominator: 420, rpm: 4.6, tpm: 18400,
          ttft: { sample_count: 420, p50_ms: 280, p95_ms: 610, p90_ms: 490, avg_ms: 315 },
          duration: { sample_count: 420, p50_ms: 1420, p95_ms: 2840, p90_ms: 2150, avg_ms: 1610 },
        }
        const okHealth = { overall: 'healthy' as const, error_rate: 'healthy' as const, ttft: 'healthy' as const, cache: 'healthy' as const, score: 96, minimum_sample: 20 }
        const emptySnapshot = { coverage: monitorCoverage, config: { refresh_interval_seconds: 60 }, metrics: emptyMetrics, health: { overall: 'unknown', error_rate: 'unknown', ttft: 'unknown' }, trend: [] }
        const stepMs = bucketSeconds * 1000
        const alignedEnd = Math.floor(now.getTime() / stepMs) * stepMs
        const bucketTimes = Array.from({ length: 12 }, (_, idx) => ({
          bucket_start: new Date(alignedEnd - (11 - idx) * stepMs).toISOString(),
          metrics: { ...okMetrics, request_count: 35, success_requests: 34, error_requests: 1, token_count: 133_700, cache_rate_numerator: 22, cache_rate_denominator: 35 },
          health: okHealth,
        }))

        const subsiteQualityArtworkMatch = path.match(/^\/api\/v1\/subsite-admin\/self-operated\/channel-monitor-v2\/quality-events\/(\d+)\/artwork$/)
        if (path.endsWith('/quality-events') || subsiteQualityArtworkMatch) {
          const rawGroupId = queryTrim(query, 'group_id')
          const groupId = Number(rawGroupId)
          if (!rawGroupId || !Number.isSafeInteger(groupId) || groupId <= 0) throw new PreviewError(400, 'invalid group_id')
          const ownedGroup = findSelfGroup(groupId)
          const modelId = ownedGroup.platform === 'openai' ? 'gpt-5' : 'claude-sonnet-4-6'
          const sampleEvents = [
            { id: 7001, group_id: groupId, model_id: modelId, status: 'success' as const, error_message: '', created_at: at(-15 * MIN_MS) },
            { id: 7002, group_id: groupId, model_id: modelId, status: 'degraded' as const, error_message: 'self-operated preview probe degraded', created_at: at(-45 * MIN_MS) },
          ]
          if (subsiteQualityArtworkMatch) {
            const resultId = Number(subsiteQualityArtworkMatch[1])
            if (!Number.isSafeInteger(resultId) || resultId <= 0) throw new PreviewError(400, 'invalid result id')
            const found = findOr404(sampleEvents, (ev) => ev.id === resultId, 'quality event not found')
            return { id: resultId, group_id: groupId, response_text: `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 120 40"><text x="8" y="24">${found.model_id}</text></svg>` }
          }
          const rawLimit = Number(query.get('limit') || 30)
          const limit = Number.isFinite(rawLimit) && rawLimit > 0 && rawLimit <= 100 ? Math.trunc(rawLimit) : 30
          return { group_id: groupId, events: sampleEvents.slice(0, limit) }
        }

        const reqPlatforms = query.getAll('platform').map((v) => v.trim().toLowerCase()).filter(Boolean)
        const reqGroupIds = query.getAll('group_id').map((v) => v.trim()).filter(Boolean).map((raw) => {
          const parsed = Number(raw)
          if (!Number.isSafeInteger(parsed) || parsed <= 0) throw new PreviewError(400, 'invalid group_id')
          return parsed
        })
        const reqModels = query.getAll('model').map((v) => v.trim()).filter(Boolean)
        const filteredGroups = selfOperatedGroups.filter((g) => (reqPlatforms.length === 0 || reqPlatforms.includes(g.platform.toLowerCase())) && (reqGroupIds.length === 0 || reqGroupIds.includes(g.id)))
        const groupModels = [{ platform: 'anthropic', model: 'claude-sonnet-4-6' }, { platform: 'openai', model: 'gpt-5' }]
        const filteredModelEntries = groupModels.filter((e) => filteredGroups.some((g) => g.platform.toLowerCase() === e.platform) && (reqModels.length === 0 || reqModels.includes(e.model)))
        const effectiveGroups = reqModels.length === 0 ? filteredGroups : filteredGroups.filter((g) => filteredModelEntries.some((m) => m.platform === g.platform.toLowerCase()))

        if (selfOperatedGroups.length === 0) {
          if (path.endsWith('/dimensions')) return { platforms: [], groups: [], models: [] }
          if (path.endsWith('/snapshot')) return emptySnapshot
          if (path.endsWith('/matrix')) return { coverage: monitorCoverage, group_by: query.get('group_by') || 'platform_group', items: [] }
          return { coverage: monitorCoverage, items: [] }
        }
        if (path.endsWith('/dimensions')) {
          const platforms = [...new Set(selfOperatedGroups.map((g) => g.platform))].map((p) => ({ value: p, label: p }))
          return {
            platforms,
            groups: selfOperatedGroups.map((g) => ({ id: g.id, name: g.name, platform: g.platform })),
            models: groupModels.filter((m) => platforms.some((p) => p.value === m.platform)).map((m) => ({ value: m.model, label: m.model, platform: m.platform })),
          }
        }
        if (path.endsWith('/snapshot')) return effectiveGroups.length === 0 ? emptySnapshot : { coverage: monitorCoverage, config: { refresh_interval_seconds: 60 }, metrics: okMetrics, health: okHealth, trend: bucketTimes }
        if (path.endsWith('/matrix')) {
          return {
            coverage: monitorCoverage, group_by: query.get('group_by') || 'platform_group',
            items: effectiveGroups.map((g) => ({ key: `${g.platform}:${g.id}`, platform: g.platform, group_id: g.id, group_name: g.name, metrics: okMetrics, health: okHealth, buckets: bucketTimes })),
          }
        }
        if (path.endsWith('/models')) return { coverage: monitorCoverage, items: filteredModelEntries.map((e) => ({ platform: e.platform, model: e.model, metrics: okMetrics, health: okHealth })) }
        if (path.endsWith('/errors')) {
          if (effectiveGroups.length === 0) return { coverage: monitorCoverage, items: [] }
          const details = [{ platform: 'anthropic', model: 'claude-sonnet-4-6', status_code: 429, upstream_status_code: 429, message: 'self-operated preview rate limit', count: 5 }]
            .filter((d) => effectiveGroups.some((g) => g.platform.toLowerCase() === d.platform) && (reqModels.length === 0 || reqModels.includes(d.model)))
          return { coverage: monitorCoverage, items: details.length ? [{ category: 'rate_or_capacity', count: 5, rate: 0.012, details }] : [] }
        }
        if (path.endsWith('/users')) {
          return {
            coverage: monitorCoverage,
            items: effectiveGroups.length === 0 ? [] : [{ user_id: 910001, rank: 1, display_label: 'sub-user-1@example.test', is_self: false, can_drilldown: false, metrics: okMetrics }],
          }
        }
      }

      if (path === '/api/v1/subsite-admin/self-operated/groups') {
        if (method === 'GET') {
          syncSelfOperatedGroupCounts()
          const filtered = filterList(selfOperatedGroups, query, {
            exact: { platform: (g) => g.platform.toLowerCase(), status: (g) => g.status.toLowerCase() },
            searchFields: (g) => [g.name],
          }).sort((a, b) => (a.sort_order ?? 0) - (b.sort_order ?? 0) || a.id - b.id)
          return clone(paginate(filtered, query))
        }
        if (method === 'POST') {
          const name = bodyTrim(body, 'name')
          const platform = bodyTrim(body, 'platform').toLowerCase()
          const fundingMode: SubsiteSelfOperatedFundingMode = body.self_operated_funding_mode === 'balance_only' ? 'balance_only' : 'bonus_only'
          if (!name) throw new PreviewError(400, '请输入分组名称', 'SELF_OPERATED_GROUP_NAME_REQUIRED')
          if (!platform || platform === 'composite') throw new PreviewError(400, '不支持的自营平台', 'SELF_OPERATED_GROUP_PLATFORM_INVALID')
          const numOrNull = (k: string) => (typeof body[k] === 'number' ? (body[k] as number) : null)
          const createdAt = new Date().toISOString()
          const grp: SubsiteSelfOperatedGroup = {
            id: nextId++, name, description: typeof body.description === 'string' ? body.description : null,
            ccs_preferred_model: typeof body.ccs_preferred_model === 'string' ? body.ccs_preferred_model.trim() : '',
            platform, rate_multiplier: Number(body.rate_multiplier || 1),
            sort_order: typeof body.sort_order === 'number' && Number.isInteger(body.sort_order) && body.sort_order >= 0 ? body.sort_order : 0,
            is_exclusive: Boolean(body.is_exclusive),
            status: 'active', self_operated_funding_mode: fundingMode,
            daily_limit_usd: numOrNull('daily_limit_usd'), weekly_limit_usd: numOrNull('weekly_limit_usd'), monthly_limit_usd: numOrNull('monthly_limit_usd'),
            allow_image_generation: typeof body.allow_image_generation === 'boolean' ? body.allow_image_generation : platform === 'grok',
            allow_batch_image_generation: platform === 'gemini' && Boolean(body.allow_image_generation) && Boolean(body.allow_batch_image_generation),
            image_rate_independent: Boolean(body.image_rate_independent),
            image_rate_multiplier: typeof body.image_rate_multiplier === 'number' ? body.image_rate_multiplier : 1,
            image_price_1k: numOrNull('image_price_1k'), image_price_2k: numOrNull('image_price_2k'), image_price_4k: numOrNull('image_price_4k'),
            video_price_480p: numOrNull('video_price_480p'), video_price_720p: numOrNull('video_price_720p'), video_price_1080p: numOrNull('video_price_1080p'),
            video_model_prices: body.video_model_prices && typeof body.video_model_prices === 'object' ? (clone(body.video_model_prices) as Record<string, Record<string, number>>) : null,
            search_price_per_1k: numOrNull('search_price_per_1k'),
            account_count: 0, active_account_count: 0, subsite_id: s.id, is_self_operated: true,
            created_at: createdAt, updated_at: createdAt,
          }
          selfOperatedGroups.unshift(grp)
          syncSelfOperatedGroupCounts()
          recordAudit(s.id, 'subsite.self_operated_group.create', 'self_operated_group', String(grp.id), { name: grp.name, funding_mode: grp.self_operated_funding_mode })
          return clone(grp)
        }
      }
      if (method === 'POST' && path === '/api/v1/subsite-admin/self-operated/groups/batch') {
        const action = bodyTrim(body, 'action')
        const res = runIdBatch(body.ids, (id) => {
          const idx = selfOperatedGroups.findIndex((g) => g.id === id)
          if (idx < 0) return false
          if (action === 'delete') {
            const [removed] = selfOperatedGroups.splice(idx, 1)
            for (const acc of selfOperatedAccounts) acc.group_ids = (acc.group_ids || []).filter((gid) => gid !== removed.id)
          } else {
            const grp = selfOperatedGroups[idx]
            if (action === 'enable') grp.status = 'active'
            else if (action === 'disable') grp.status = 'disabled'
            else if (action === 'funding_mode') grp.self_operated_funding_mode = body.self_operated_funding_mode === 'balance_only' ? 'balance_only' : 'bonus_only'
            grp.updated_at = new Date().toISOString()
          }
        })
        syncSelfOperatedGroupCounts()
        recordAudit(s.id, 'subsite.self_operated_group.batch', 'self_operated_group', String(res.success_ids[0] ?? 0), { action, count: res.success_count })
        return res
      }
      const selfGrpDupMatch = path.match(/^\/api\/v1\/subsite-admin\/self-operated\/groups\/(\d+)\/duplicate$/)
      if (method === 'POST' && selfGrpDupMatch) {
        const source = findSelfGroup(Number(selfGrpDupMatch[1]))
        const idempotencyKey = (headers['idempotency-key'] ?? headers['Idempotency-Key'] ?? '').trim()
        const cacheKey = idempotencyKey ? `${source.id}:${idempotencyKey}` : ''
        const cached = cacheKey ? duplicateGroupIdempotency.get(cacheKey) : undefined
        if (cached) return clone(cached)
        const nowIso = new Date().toISOString()
        const copyItem: SubsiteSelfOperatedGroup = {
          ...clone(source), id: nextId++, name: bodyTrim(body, 'name') || `${source.name} (Copy)`,
          is_exclusive: false, status: 'disabled', account_count: 0, active_account_count: 0,
          created_at: nowIso, updated_at: nowIso,
        }
        selfOperatedGroups.unshift(copyItem)
        for (const acc of selfOperatedAccounts) {
          if (Array.isArray(acc.group_ids) && acc.group_ids.includes(source.id)) acc.group_ids = [...acc.group_ids, copyItem.id]
        }
        syncSelfOperatedGroupCounts()
        if (cacheKey) duplicateGroupIdempotency.set(cacheKey, clone(copyItem))
        recordAudit(s.id, 'subsite.self_operated_group.duplicate', 'self_operated_group', String(copyItem.id), { source_id: source.id })
        return clone(copyItem)
      }
      const selfGrpStatusMatch = path.match(/^\/api\/v1\/subsite-admin\/self-operated\/groups\/(\d+)\/status$/)
      if (method === 'PATCH' && selfGrpStatusMatch) {
        const grp = findSelfGroup(Number(selfGrpStatusMatch[1]))
        grp.status = body.status === 'disabled' ? 'disabled' : 'active'
        grp.updated_at = new Date().toISOString()
        recordAudit(s.id, 'subsite.self_operated_group.status.update', 'self_operated_group', String(grp.id), { status: grp.status })
        return clone(grp)
      }
      const selfGrpModeMatch = path.match(/^\/api\/v1\/subsite-admin\/self-operated\/groups\/(\d+)\/funding-mode$/)
      if (method === 'PATCH' && selfGrpModeMatch) {
        const grp = findSelfGroup(Number(selfGrpModeMatch[1]))
        if (body.self_operated_funding_mode !== 'bonus_only' && body.self_operated_funding_mode !== 'balance_only') {
          throw new PreviewError(400, '资金扣费模式无效', 'SUBSITE_FUNDING_MODE_INVALID')
        }
        grp.self_operated_funding_mode = body.self_operated_funding_mode
        grp.updated_at = new Date().toISOString()
        recordAudit(s.id, 'subsite.self_operated_group.funding_mode.update', 'self_operated_group', String(grp.id), { funding_mode: grp.self_operated_funding_mode })
        return clone(grp)
      }
      const selfGrpBindMatch = path.match(/^\/api\/v1\/subsite-admin\/self-operated\/groups\/(\d+)\/accounts$/)
      if (method === 'PUT' && selfGrpBindMatch) {
        const grp = findSelfGroup(Number(selfGrpBindMatch[1]))
        const accountIds = Array.isArray(body.account_ids) ? body.account_ids.map(Number) : []
        const selected = new Set(accountIds)
        for (const acc of selfOperatedAccounts) {
          const existing = new Set(acc.group_ids || [])
          if (selected.has(acc.id)) {
            if (acc.platform !== grp.platform) throw new PreviewError(400, '仅可绑定同平台自营账号', 'SUBSITE_SELF_OPERATED_ISOLATION')
            existing.add(grp.id)
          } else existing.delete(grp.id)
          acc.group_ids = [...existing]
        }
        syncSelfOperatedGroupCounts()
        recordAudit(s.id, 'subsite.self_operated_group.accounts.bind', 'self_operated_group', String(grp.id), { account_ids: accountIds })
        return { group_id: grp.id, account_ids: accountIds }
      }
      const selfGrpMatch = path.match(/^\/api\/v1\/subsite-admin\/self-operated\/groups\/(\d+)$/)
      if (selfGrpMatch) {
        const idx = findIndexOr404(selfOperatedGroups, (g) => g.id === Number(selfGrpMatch[1]), '自营分组不存在', 'SUBSITE_SELF_OPERATED_ISOLATION')
        if (method === 'GET') {
          const grp = selfOperatedGroups[idx]
          const boundAccounts: SubsiteSelfOperatedGroupBoundAccount[] = selfOperatedAccounts
            .filter((acc) => Array.isArray(acc.group_ids) && acc.group_ids.includes(grp.id))
            .map((acc) => ({ account_id: acc.id, name: acc.name, platform: acc.platform, type: acc.type, status: acc.status, schedulable: acc.schedulable, priority: acc.priority, rate_multiplier: acc.rate_multiplier ?? 1 }))
          return clone({ ...grp, bound_accounts: boundAccounts, account_groups: boundAccounts })
        }
        if (method === 'PUT') {
          const grp = selfOperatedGroups[idx]
          if (bodyTrim(body, 'name')) grp.name = bodyTrim(body, 'name')
          if (typeof body.description === 'string' || body.description === null) grp.description = body.description
          if (typeof body.ccs_preferred_model === 'string' || body.ccs_preferred_model === null) {
            grp.ccs_preferred_model = typeof body.ccs_preferred_model === 'string' ? body.ccs_preferred_model.trim() : ''
          }
          if (typeof body.rate_multiplier === 'number' && body.rate_multiplier > 0) grp.rate_multiplier = body.rate_multiplier
          if (typeof body.sort_order === 'number' && Number.isInteger(body.sort_order) && body.sort_order >= 0) grp.sort_order = body.sort_order
          if (typeof body.is_exclusive === 'boolean') grp.is_exclusive = body.is_exclusive
          if (body.self_operated_funding_mode === 'bonus_only' || body.self_operated_funding_mode === 'balance_only') grp.self_operated_funding_mode = body.self_operated_funding_mode
          for (const k of ['daily_limit_usd', 'weekly_limit_usd', 'monthly_limit_usd', 'image_price_1k', 'image_price_2k', 'image_price_4k', 'video_price_480p', 'video_price_720p', 'video_price_1080p', 'search_price_per_1k'] as const) {
            if (body[k] !== undefined) grp[k] = body[k] as number | null
          }
          if (typeof body.allow_image_generation === 'boolean') grp.allow_image_generation = body.allow_image_generation
          if (typeof body.allow_batch_image_generation === 'boolean') grp.allow_batch_image_generation = body.allow_batch_image_generation
          if (!grp.allow_image_generation || grp.platform !== 'gemini') grp.allow_batch_image_generation = false
          if (typeof body.image_rate_independent === 'boolean') grp.image_rate_independent = body.image_rate_independent
          if (typeof body.image_rate_multiplier === 'number' && body.image_rate_multiplier >= 0) grp.image_rate_multiplier = body.image_rate_multiplier
          if (body.video_model_prices !== undefined) {
            grp.video_model_prices = body.video_model_prices && typeof body.video_model_prices === 'object' ? (clone(body.video_model_prices) as Record<string, Record<string, number>>) : null
          }
          grp.updated_at = new Date().toISOString()
          recordAudit(s.id, 'subsite.self_operated_group.update', 'self_operated_group', String(grp.id))
          return clone(grp)
        }
        if (method === 'DELETE') {
          const [removed] = selfOperatedGroups.splice(idx, 1)
          for (const acc of selfOperatedAccounts) acc.group_ids = (acc.group_ids || []).filter((id) => id !== removed.id)
          recordAudit(s.id, 'subsite.self_operated_group.delete', 'self_operated_group', String(removed.id))
          return { message: 'deleted' }
        }
      }

      // ==================== R3: Owner Zero-Cost Bonus Redeem Codes ====================
      if (path === '/api/v1/subsite-admin/bonus-redeem-codes') {
        if (method === 'GET') {
          const filtered = filterList(bonusRedeemCodes, query, {
            exact: { status: (i) => i.status.toLowerCase() },
            searchFields: (i) => [i.code_prefix, i.full_code, i.notes],
          }).map(({ full_code: _hidden, ...pub }) => pub)
          return clone(paginate(filtered, query))
        }
        if (method === 'POST') {
          const value = Number(body.value), count = Number(body.count)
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
              id, code_prefix: fullCode, full_code: fullCode, code: fullCode, value, status: 'unused',
              notes: bodyTrim(body, 'notes') || null,
              expires_at: typeof body.expires_at === 'string' ? body.expires_at : at(30 * DAY),
              used_by: null, used_by_email: null, used_at: null, created_at: createdAt,
            })
          }
          recordAudit(s.id, 'subsite.bonus_redeem_codes.create', 'bonus_redeem_code', String(count), { value, count })
          return { codes: createdCodes, count, value }
        }
      }
      if (method === 'POST' && path === '/api/v1/subsite-admin/bonus-redeem-codes/batch-revoke') {
        const res = runIdBatch(body.ids, (id) => {
          const item = bonusRedeemCodes.find((c) => c.id === id)
          if (!item || item.status !== 'unused') return false
          item.status = 'revoked'
        })
        recordAudit(s.id, 'subsite.bonus_redeem_codes.batch_revoke', 'bonus_redeem_code', String(res.success_ids[0] ?? 0), { count: res.success_count })
        return res
      }
      const bonusRevokeMatch = path.match(/^\/api\/v1\/subsite-admin\/bonus-redeem-codes\/(\d+)\/revoke$/)
      if (method === 'POST' && bonusRevokeMatch) {
        const item = findOr404(bonusRedeemCodes, (c) => c.id === Number(bonusRevokeMatch[1]), '赠金码不存在')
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
          const hasMinWithdrawal = 'min_withdrawal_amount' in body
          const hasWithdrawalAutoApprove = 'withdrawal_auto_approve' in body
          const hasDefaultRebateMode = 'default_rebate_mode' in body
          const hasDefaultFreezeDays = 'default_commission_freeze_days' in body
          if (
            !hasCname &&
            !hasSelfApplyEnabled &&
            !hasAutoApprove &&
            !hasMinRecharged &&
            !hasBalanceFee &&
            !hasMinWithdrawal &&
            !hasWithdrawalAutoApprove &&
            !hasDefaultRebateMode &&
            !hasDefaultFreezeDays
          ) {
            throw new PreviewError(400, '至少需要提供一个配置字段', 'INVALID_REQUEST')
          }
          let nextDbCnameTarget = dbCnameTarget
          let nextSelfApplyEnabled = selfApplyEnabled
          let nextAutoApprove = autoApprove
          let nextMinTotalRecharged = minTotalRecharged
          let nextBalanceFee = balanceFee
          let nextMinWithdrawalAmount = minWithdrawalAmount
          let nextWithdrawalAutoApprove = subsiteWithdrawalAutoApprove
          let nextDefaultRebateMode = defaultRebateMode
          let nextDefaultCommissionFreezeDays = defaultCommissionFreezeDays
          if (hasCname) {
            const raw = typeof body.cname_target === 'string' ? body.cname_target.trim() : ''
            if (!raw) {
              nextDbCnameTarget = ''
            } else {
              const normalized = normalizeAndValidateSubsiteDomain(raw)
              if (!normalized) {
                throw new PreviewError(400, '请输入合法的 CNAME 目标域名')
              }
              nextDbCnameTarget = normalized
            }
          }
          if (hasSelfApplyEnabled) {
            nextSelfApplyEnabled = Boolean(body.self_apply_enabled)
          }
          if (hasAutoApprove) {
            nextAutoApprove = Boolean(body.auto_approve)
          }
          if (hasMinRecharged) {
            const v = Number(body.min_total_recharged)
            if (!Number.isFinite(v) || v < 0 || v > 1e9) {
              throw new PreviewError(400, '累充门槛数值无效', 'INVALID_MIN_TOTAL_RECHARGED')
            }
            nextMinTotalRecharged = v
          }
          if (hasBalanceFee) {
            const v = Number(body.balance_fee)
            if (!Number.isFinite(v) || v < 0 || v > 1e9) {
              throw new PreviewError(400, '余额开通费数值无效', 'INVALID_BALANCE_FEE')
            }
            nextBalanceFee = v
          }
          if (hasMinWithdrawal) {
            const v = Number(body.min_withdrawal_amount)
            if (!Number.isFinite(v) || v < 1 || v > 100000) {
              throw new PreviewError(400, '最低提现门槛须为 1 至 100000 之间的数字', 'INVALID_MIN_WITHDRAWAL_AMOUNT')
            }
            nextMinWithdrawalAmount = v
          }
          if (hasWithdrawalAutoApprove) {
            nextWithdrawalAutoApprove = Boolean(body.withdrawal_auto_approve)
          }
          if (hasDefaultRebateMode) {
            const mode = typeof body.default_rebate_mode === 'string' ? body.default_rebate_mode.trim() : ''
            if (mode !== 'spread_only' && mode !== 'hybrid') {
              throw new PreviewError(400, '默认分润模式无效', 'INVALID_DEFAULT_REBATE_MODE')
            }
            nextDefaultRebateMode = mode
          }
          if (hasDefaultFreezeDays) {
            const rawFreezeDays = body.default_commission_freeze_days
            if (
              typeof rawFreezeDays !== 'number' ||
              !Number.isInteger(rawFreezeDays) ||
              rawFreezeDays < 0 ||
              rawFreezeDays > 365
            ) {
              throw new PreviewError(400, '默认冻结天数须为 0 至 365 之间的整数', 'INVALID_DEFAULT_FREEZE_DAYS')
            }
            nextDefaultCommissionFreezeDays = rawFreezeDays
          }
          dbCnameTarget = nextDbCnameTarget
          selfApplyEnabled = nextSelfApplyEnabled
          autoApprove = nextAutoApprove
          minTotalRecharged = nextMinTotalRecharged
          balanceFee = nextBalanceFee
          minWithdrawalAmount = nextMinWithdrawalAmount
          subsiteWithdrawalAutoApprove = nextWithdrawalAutoApprove
          defaultRebateMode = nextDefaultRebateMode
          defaultCommissionFreezeDays = nextDefaultCommissionFreezeDays
          return buildAdminConfig()
        }
      }

      // ==================== Super-Admin Withdrawals Review & Manual Payout ====================
      if (method === 'GET' && path === '/api/v1/admin/subsites/withdrawals') {
        const rawSource = (query.get('source_type') || '').trim().toLowerCase()
        const sourceFilter = rawSource === 'affiliate' || rawSource === 'subsite' ? rawSource : ''
        const filtered = filterList(withdrawals, query, {
          exact: { status: (w) => w.status, payout_method: (w) => w.payout_method },
          exactInt: { subsite_id: (w) => w.subsite_id, user_id: (w) => w.owner_user_id },
          searchFields: (w) => [w.id, w.request_no, w.subsite_id, w.subsite_name, w.owner_email, w.owner_username, w.snapshot_usdt_address, w.snapshot_alipay_account_name, w.payout_reference],
          extra: (w) => (!sourceFilter || w.source_type === sourceFilter),
        })
        return { ...paginate(filtered.map(serializeWithdrawal), query), summary: buildAdminWithdrawalsSummary(sourceFilter) }
      }
      const adminApproveWithdrawal = path.match(/^\/api\/v1\/admin\/subsites\/withdrawals\/(\d+)\/approve$/)
      if (method === 'POST' && adminApproveWithdrawal) {
        const target = findWithdrawal(Number(adminApproveWithdrawal[1]))
        if (target.status !== 'pending') throw new PreviewError(409, '仅待审核状态的提现申请可执行审核通过', 'WITHDRAWAL_INVALID_TRANSITION')
        if (body.mark_paid === true) throw new PreviewError(409, '请先审核通过并锁定待打款，再标记已打款', 'SUBSITE_WITHDRAWAL_APPROVE_FIRST')
        if (resolveLiveWithdrawalDebt(target) > 0) throw new PreviewError(409, '申请人存在未结清欠款，暂不可审核通过', 'WITHDRAWAL_DEBT_EXISTS')
        const nowIso = new Date().toISOString()
        const adminNote = bodyTrim(body, 'admin_note').slice(0, 500)
        Object.assign(target, { reviewed_by: 1, reviewed_by_email: 'admin-preview@example.test', reviewed_at: nowIso, status: 'approved' as const, updated_at: nowIso, ...(adminNote ? { admin_note: adminNote } : {}) })
        if (target.subsite_id > 0) recordAudit(target.subsite_id, 'admin.subsite.withdrawal.approve', 'withdrawal_request', target.request_no, { status: target.status })
        return serializeWithdrawal(target)
      }
      const adminMarkPaidWithdrawal = path.match(/^\/api\/v1\/admin\/subsites\/withdrawals\/(\d+)\/mark-paid$/)
      if (method === 'POST' && adminMarkPaidWithdrawal) {
        const target = findWithdrawal(Number(adminMarkPaidWithdrawal[1]))
        if (target.status === 'pending') throw new PreviewError(409, '请先审核通过并锁定待打款，再标记已打款', 'SUBSITE_WITHDRAWAL_APPROVE_FIRST')
        if (target.status !== 'approved') throw new PreviewError(409, '当前状态不可标记为已打款', 'WITHDRAWAL_INVALID_TRANSITION')
        if (target.reviewed_by != null && target.reviewed_by !== 1) throw new PreviewError(409, '该笔申请已由其他管理员锁定处理中', 'SUBSITE_WITHDRAWAL_CLAIMED_BY_OTHER')
        if (resolveLiveWithdrawalDebt(target) > 0) throw new PreviewError(409, '申请人存在未结清欠款，暂不可确认打款', 'WITHDRAWAL_DEBT_EXISTS')
        const nowIso = new Date().toISOString()
        const adminNote = bodyTrim(body, 'admin_note').slice(0, 500)
        const payoutRef = bodyTrim(body, 'payout_reference').slice(0, 200)
        if (target.reviewed_by == null) Object.assign(target, { reviewed_by: 1, reviewed_by_email: 'admin-preview@example.test', reviewed_at: target.reviewed_at || nowIso })
        Object.assign(target, { status: 'paid' as const, paid_by: 1, paid_by_email: 'admin-preview@example.test', paid_at: nowIso, updated_at: nowIso, ...(payoutRef ? { payout_reference: payoutRef } : {}), ...(adminNote ? { admin_note: adminNote } : {}) })
        if (target.source_type === 'affiliate') {
          if (affiliateDetail && target.owner_user_id === ownerUser.id) {
            affiliateDetail.aff_pending_withdrawal = Math.max(0, roundNum((affiliateDetail.aff_pending_withdrawal ?? 0) - target.amount))
            affiliateDetail.aff_total_withdrawn = roundNum((affiliateDetail.aff_total_withdrawn ?? 0) + target.amount)
          }
        } else {
          const sub = subsites.find((item) => item.id === target.subsite_id)
          if (sub) {
            sub.pending_withdrawal = Math.max(0, roundNum((sub.pending_withdrawal ?? 0) - target.amount))
            sub.total_withdrawn = roundNum((sub.total_withdrawn ?? 0) + target.amount)
          }
          recordAudit(target.subsite_id, 'admin.subsite.withdrawal.mark_paid', 'withdrawal_request', target.request_no, { payout_reference: payoutRef || undefined })
        }
        return serializeWithdrawal(target)
      }
      const adminRejectWithdrawal = path.match(/^\/api\/v1\/admin\/subsites\/withdrawals\/(\d+)\/reject$/)
      if (method === 'POST' && adminRejectWithdrawal) {
        const target = findWithdrawal(Number(adminRejectWithdrawal[1]))
        if (target.status === 'approved') {
          if (target.reviewed_by != null && target.reviewed_by !== 1) throw new PreviewError(409, '该笔申请已由其他管理员锁定处理中', 'SUBSITE_WITHDRAWAL_CLAIMED_BY_OTHER')
        } else if (target.status !== 'pending') {
          throw new PreviewError(409, '仅待审核或本人已锁定的提现申请可拒绝并退回', 'WITHDRAWAL_INVALID_TRANSITION')
        }
        const rejectReason = bodyTrim(body, 'reject_reason').slice(0, 500)
        if (!rejectReason) throw new PreviewError(400, '请填写拒绝原因', 'REJECT_REASON_REQUIRED')
        const nowIso = new Date().toISOString()
        const adminNote = bodyTrim(body, 'admin_note').slice(0, 500)
        Object.assign(target, { reviewed_by: 1, reviewed_by_email: 'admin-preview@example.test', reviewed_at: nowIso })
        Object.assign(target, { status: 'rejected' as const, reject_reason: rejectReason, updated_at: nowIso, ...(adminNote ? { admin_note: adminNote } : {}) })
        if (target.source_type === 'affiliate') {
          if (affiliateDetail && target.owner_user_id === ownerUser.id) {
            affiliateDetail.aff_pending_withdrawal = Math.max(0, roundNum((affiliateDetail.aff_pending_withdrawal ?? 0) - target.amount))
            affiliateDetail.aff_quota = roundNum((affiliateDetail.aff_quota ?? 0) + target.amount)
          }
        } else {
          const sub = subsites.find((item) => item.id === target.subsite_id)
          if (sub) refundWithdrawalToWallet(sub, target.amount, target.request_no, 'reject')
          recordAudit(target.subsite_id, 'admin.subsite.withdrawal.reject', 'withdrawal_request', target.request_no, { reject_reason: rejectReason })
        }
        return serializeWithdrawal(target)
      }
      if (method === 'GET' && path === '/api/v1/admin/subsites/applications') {
        const filtered = filterList(applications, query, {
          exact: { status: (a) => a.status },
          searchFields: (a) => [a.id, a.user_id, a.user_email, a.user_username, a.site_name, a.apply_reason],
        })
        return paginate(clone(filtered), query)
      }
      const approveAppPath = path.match(/^\/api\/v1\/admin\/subsites\/applications\/(\d+)\/approve$/)
      if (method === 'POST' && approveAppPath) {
        const app = findOr404(applications, (item) => item.id === Number(approveAppPath[1]), '申请记录不存在', 'SUBSITE_APPLICATION_NOT_FOUND')
        if (app.status !== 'pending') throw new PreviewError(409, '该申请已处理', 'SUBSITE_APPLICATION_NOT_PENDING')
        if (subsites.some((s) => s.owner_user_id === app.user_id)) throw new PreviewError(409, '用户已拥有分站', 'SUBSITE_ALREADY_EXISTS')
        const nowIso = new Date().toISOString()
        const subId = nextId++
        const created: AdminSubsiteItem = {
          id: subId, owner_user_id: app.user_id, owner_email: app.user_email, owner_username: app.user_username,
          status: 'active', site_name: app.site_name, rebate_mode: defaultRebateMode, max_markup_ratio: 3,
          commission_freeze_days: defaultCommissionFreezeDays, auto_approve_domains: true, domains: [], downstream_users_count: 0,
          available_commission: 0, frozen_commission: 0, total_earned: 0, debt_balance: 0, created_at: nowIso, updated_at: nowIso,
        }
        subsites.unshift(created)
        Object.assign(app, { status: 'approved', subsite_id: subId, reviewed_by: 1, reviewed_at: nowIso, review_note: bodyTrim(body, 'note'), updated_at: nowIso })
        recordAudit(subId, 'admin.subsite_application.approve', 'subsite_application', String(app.id), { site_name: app.site_name, user_id: app.user_id })
        return { application: clone(app), subsite: serializeAdminSubsite(created) }
      }
      const rejectOrCloseAppPath = path.match(/^\/api\/v1\/admin\/subsites\/applications\/(\d+)\/(reject|close)$/)
      if (method === 'POST' && rejectOrCloseAppPath) {
        const app = findOr404(applications, (item) => item.id === Number(rejectOrCloseAppPath[1]), '申请记录不存在', 'SUBSITE_APPLICATION_NOT_FOUND')
        if (app.status !== 'pending') throw new PreviewError(409, '该申请已处理', 'SUBSITE_APPLICATION_NOT_PENDING')
        const reason = bodyTrim(body, 'reason')
        if (!reason) throw new PreviewError(400, '请填写原因', 'REJECT_REASON_REQUIRED')
        const nowIso = new Date().toISOString()
        Object.assign(app, { status: rejectOrCloseAppPath[2] === 'reject' ? 'rejected' : 'closed', reviewed_by: 1, reviewed_at: nowIso, review_note: reason, updated_at: nowIso })
        if (app.fee_amount > 0 && !app.fee_refunded_at) {
          app.fee_refunded_at = nowIso
          app.refund_ref_id = `subsite-app-refund:${app.id}`
          if (app.user_id === ownerUser.id) ownerUser.balance = roundNum(ownerUser.balance + app.fee_amount)
        }
        return clone(app)
      }
      if (path === '/api/v1/admin/subsites') {
        if (method === 'GET') {
          const awaitingOnly = query.get('awaiting_domains') === 'true' || query.get('awaiting_domains') === '1'
          const filtered = filterList(subsites, query, {
            exact: { status: (i) => i.status },
            searchFields: (i) => [i.id, i.site_name, i.owner_email, i.domains.map((d) => d.domain).join(' ')],
            extra: (i) => !awaitingOnly || i.domains.some((d) => d.status === 'dns_verified'),
          })
          return paginate(filtered.map(serializeAdminSubsite), query)
        }
        if (method === 'POST') {
          const id = nextId++
          const nowIso = new Date().toISOString()
          const domainStr = bodyTrim(body, 'initial_domain').toLowerCase()
          const created: AdminSubsiteItem = {
            id, owner_user_id: Number(body.owner_user_id), owner_email: `owner-${body.owner_user_id}@example.test`,
            owner_username: `Partner #${body.owner_user_id}`, status: 'active', site_name: bodyTrim(body, 'site_name') || `Subsite ${id}`,
            rebate_mode: body.rebate_mode === 'spread_only' || body.rebate_mode === 'hybrid' ? body.rebate_mode : defaultRebateMode,
            max_markup_ratio: Number(body.max_markup_ratio || 3),
            commission_freeze_days: Number(body.commission_freeze_days ?? defaultCommissionFreezeDays), auto_approve_domains: true,
            domains: domainStr ? [makeDomain(nextId++, id, domainStr, { verify_token: `verify-demo-${id}`, cert_status: 'pending_dns', is_primary: true, status: 'pending', created_at: nowIso, updated_at: nowIso })] : [],
            downstream_users_count: 0, available_commission: 0, frozen_commission: 0, total_earned: 0, debt_balance: 0,
            created_at: nowIso, updated_at: nowIso,
          }
          subsites.unshift(created)
          return serializeAdminSubsite(created)
        }
      }
      if (method === 'GET' && path === '/api/v1/admin/subsites/distributable-groups') return { items: clone(distributableGroups) }
      if (method === 'PUT' && path === '/api/v1/admin/subsites/distributable-groups/batch') {
        const items = Array.isArray(body.items) ? (body.items as Array<Record<string, unknown>>) : []
        if (!items.length) throw new PreviewError(400, '批量更新列表不能为空')
        const seen = new Set<number>()
        const validated: Array<{ target: AdminDistributableGroup; dist: boolean; minRate: number | null }> = []
        for (const row of items) {
          const gid = Number(row.group_id)
          if (seen.has(gid)) throw new PreviewError(400, '存在重复分组 ID')
          seen.add(gid)
          const target = findOr404(distributableGroups, (g) => g.group_id === gid, '分组不存在')
          const minRate = row.subsite_min_rate_multiplier == null ? null : Number(row.subsite_min_rate_multiplier)
          if (minRate != null && (!Number.isFinite(minRate) || minRate <= 0)) throw new PreviewError(400, '底价倍率须大于 0')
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
        const target = findOr404(distributableGroups, (g) => g.group_id === Number(distGroup[1]), '分组不存在')
        target.subsite_distributable = Boolean(body.subsite_distributable)
        target.subsite_min_rate_multiplier = body.subsite_min_rate_multiplier == null ? null : Number(body.subsite_min_rate_multiplier)
        target.effective_floor_rate = target.subsite_min_rate_multiplier ?? target.rate_multiplier
        return clone(target)
      }
      if (method === 'GET' && path === '/api/v1/admin/subsites/ledger') {
        const filtered = filterList(ledger, query, {
          exact: { status: (r) => r.status, source_type: (r) => r.source_type },
          exactInt: { subsite_id: (r) => r.subsite_id },
          searchFields: (r) => [r.source_ref_id, r.subsite_name, r.user_email, r.user_id],
        })
        return paginate(clone(filtered), query)
      }
      if (method === 'GET' && path === '/api/v1/admin/subsites/audit-logs') {
        const actionFilter = queryLower(query, 'action')
        const filtered = filterList(auditLogs, query, {
          exactInt: { subsite_id: (r) => r.subsite_id },
          searchFields: (r) => [r.action, r.subsite_name, r.actor_email, `${r.target_type}#${r.target_id}`, r.ip],
          extra: (r) => !actionFilter || r.action.toLowerCase().includes(actionFilter),
        })
        return paginate(clone(filtered), query)
      }
      const getById = path.match(/^\/api\/v1\/admin\/subsites\/(\d+)$/)
      if (method === 'GET' && getById) return serializeAdminSubsite(findSubsite(Number(getById[1])))
      const statusAction = path.match(/^\/api\/v1\/admin\/subsites\/(\d+)\/(approve|suspend|resume|close)$/)
      if (method === 'POST' && statusAction) {
        const item = findSubsite(Number(statusAction[1]))
        const op = statusAction[2]
        item.status = op === 'suspend' ? 'suspended' : op === 'close' ? 'closed' : 'active'
        item.updated_at = new Date().toISOString()
        recordAudit(item.id, `admin.subsite.${op}`, 'subsite', String(item.id))
        return serializeAdminSubsite(item)
      }
      const policyPath = path.match(/^\/api\/v1\/admin\/subsites\/(\d+)\/policy$/)
      if (method === 'PUT' && policyPath) {
        const item = findSubsite(Number(policyPath[1]))
        if (typeof body.site_name === 'string') {
          const trimmed = body.site_name.trim()
          if (!trimmed) throw new PreviewError(400, '分站名称不能为空')
          item.site_name = trimmed
        }
        item.rebate_mode = body.rebate_mode === 'hybrid' ? 'hybrid' : 'spread_only'
        if (body.main_site_aff_policy === 'auto_bind_subsite' || body.main_site_aff_policy === 'keep_main_site') {
          item.main_site_aff_policy = body.main_site_aff_policy
        }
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
          if (!dom.dns_verified_at) throw new PreviewError(400, '请先完成域名 TXT 归属核验后再启用')
          dom.status = 'active'
          dom.cert_status = 'pending_cert'
          if (!item.domains.some((d) => d.id !== dom.id && d.is_primary && d.status === 'active')) dom.is_primary = true
        } else dom.status = 'disabled'
        dom.updated_at = new Date().toISOString()
        return clone(dom)
      }
      const domDelete = path.match(/^\/api\/v1\/admin\/subsites\/(\d+)\/domains\/(\d+)$/)
      if (method === 'DELETE' && domDelete) {
        const item = findSubsite(Number(domDelete[1]))
        const idx = findIndexOr404(item.domains, (d) => d.id === Number(domDelete[2]), '域名不存在')
        item.domains.splice(idx, 1)
        return { message: 'deleted' }
      }
      const secGet = path.match(/^\/api\/v1\/admin\/subsites\/(\d+)\/security$/)
      if (method === 'GET' && secGet) return toSecurityDTO(findSubsite(Number(secGet[1]), 'SUBSITE_NOT_FOUND').id)
      const secReset = path.match(/^\/api\/v1\/admin\/subsites\/(\d+)\/security\/reset$/)
      if (method === 'POST' && secReset) {
        const item = findSubsite(Number(secReset[1]), 'SUBSITE_NOT_FOUND')
        const scope = bodyTrim(body, 'scope').toLowerCase()
        const mode = bodyTrim(body, 'mode').toLowerCase()
        const reason = bodyTrim(body, 'reason')
        if (!['all', 'captcha', 'oauth', 'smtp'].includes(scope) || !['reset', 'disable'].includes(mode)) {
          throw new PreviewError(400, '安全操作范围或模式无效', 'SUBSITE_SECURITY_INVALID_SCOPE')
        }
        if (!reason) throw new PreviewError(400, '请填写处置原因', 'SUBSITE_SECURITY_REASON_REQUIRED')
        const rec = getSecurityRecord(item.id)
        const isDisable = mode === 'disable'
        if (scope === 'all' || scope === 'captcha') {
          resetCaptchaFields(rec)
          rec.admin_disabled_captcha = isDisable
        }
        if (scope === 'all' || scope === 'oauth') {
          for (const k of ['github', 'google', 'linuxdo', 'oidc', 'wechat', 'dingtalk']) rec.oauth[k] = { mode: isDisable ? 'disabled' : 'inherit_platform' }
          rec.admin_disabled_oauth = isDisable
        }
        if (scope === 'all' || scope === 'smtp') {
          resetSmtpFields(rec)
          rec.admin_disabled_smtp = isDisable
        }
        Object.assign(rec, { admin_reset_reason: reason, admin_updated_by: 1, updated_at: new Date().toISOString() })
        recordAudit(item.id, `admin.subsite.security.${mode}`, 'security_config', String(item.id), { scope, mode, reason })
        return toSecurityDTO(item.id)
      }

      // ==================== Super-Admin Batch User Migrations ====================
      const migPreview = path.match(/^\/api\/v1\/admin\/subsites\/(\d+)\/user-migrations\/preview$/)
      if (method === 'POST' && migPreview) {
        const sub = subsites.find((s) => s.id === Number(migPreview[1]))
        if (!sub) throw new PreviewError(404, '分站不存在', 'SUBSITE_NOT_FOUND')
        return buildMigrationPreview(sub, body)
      }
      const migBase = path.match(/^\/api\/v1\/admin\/subsites\/(\d+)\/user-migrations$/)
      if (migBase) {
        const sub = subsites.find((s) => s.id === Number(migBase[1]))
        if (!sub) throw new PreviewError(404, '分站不存在', 'SUBSITE_NOT_FOUND')
        const list = migrationBatchesBySubsite.get(sub.id) || []
        if (method === 'GET') {
          return paginate(clone(list.map((d) => d.batch)), query)
        }
        if (method === 'POST') {
          if (sub.status !== 'active') {
            throw new PreviewError(400, '目标分站非运行中状态', 'SUBSITE_NOT_ACTIVE')
          }
          const idemKey = String(body.idempotency_key || '').trim()
          if (!idemKey) {
            throw new PreviewError(400, 'idempotency_key 不能为空', 'IDEMPOTENCY_KEY_REQUIRED')
          }
          const existing = list.find((d) => d.batch.idempotency_key === idemKey)
          const reqFingerprint = JSON.stringify({
            source_type: body.source_type === 'explicit_user_ids' ? 'explicit_user_ids' : 'inviter_direct',
            user_ids: Array.isArray(body.user_ids) ? [...body.user_ids].map(Number).sort((a, b) => a - b) : [],
            registered_after: String(body.registered_after || '').trim(),
            registered_before: String(body.registered_before || '').trim(),
            include_negative_balance: Boolean(body.include_negative_balance),
            include_downstream_inviters: Boolean(body.include_downstream_inviters),
            skip_incompatible_key_users: Boolean(body.skip_incompatible_key_users),
            custom_rate_policy: body.custom_rate_policy === 'carry_over_clamped_to_floor' ? 'carry_over_clamped_to_floor' : 'drop_to_subsite_l1',
            limit: Math.min(100, Math.max(1, Number(body.limit || 100) || 100)),
            note: String(body.note || '').trim(),
          })
          if (existing) {
            if (existing.batch.options?.request_fingerprint && existing.batch.options.request_fingerprint !== reqFingerprint) {
              throw new PreviewError(409, 'idempotency_key was already used with different migration parameters', 'IDEMPOTENCY_KEY_CONFLICT')
            }
            return { ...clone(existing), idempotent_replay: true }
          }
          const preview = buildMigrationPreview(sub, body)
          const maxLimit = Math.min(100, Math.max(1, Number(body.limit || 100) || 100))
          const batchId = nextMigrationBatchId++
          const ts = new Date().toISOString()
          const items: SubsiteUserMigrationItem[] = []
          let migratedCount = 0
          let skippedCount = 0
          const pool = migrationSeedCandidates[sub.id] || []
          for (const cand of preview.candidates) {
            if (!cand.eligible) {
              items.push({
                id: batchId * 100 + items.length + 1,
                batch_id: batchId,
                subsite_id: sub.id,
                user_id: cand.user_id,
                user_email: cand.email,
                username: cand.username,
                status: 'skipped',
                skip_reason: cand.exclusion_reason || '',
                pre_balance_snapshot: cand.balance,
                pre_total_recharged_snapshot: cand.total_recharged,
                pre_user_group_rates: cand.pre_user_group_rates || {},
                applied_subsite_group_rates: {},
                incompatible_keys: cand.incompatible_keys || [],
                created_at: ts,
              })
              skippedCount++
              continue
            }
            if (migratedCount >= maxLimit) continue
            const seed = pool.find((p) => p.user_id === cand.user_id)
            if (seed) seed.migrated = true
            if (sub.id === 101 && !downstreamUsers.some((du) => du.id === cand.user_id)) {
              downstreamUsers.push({
                id: cand.user_id,
                email: cand.email,
                username: cand.username,
                status: 'active',
                balance_disabled: false,
                balance: cand.balance,
                total_spent: 0,
                total_recharged: cand.total_recharged,
                total_requests: 0,
                allowed_groups: null,
                group_rates: cand.planned_subsite_group_rates || {},
                api_keys_count: cand.incompatible_keys?.length || 0,
                last_active_at: ts,
                created_at: cand.created_at,
              })
            }
            const appliedStructured: Record<string, { rate_multiplier: number; updated_at: string }> = {}
            for (const [gid, rate] of Object.entries(cand.planned_subsite_group_rates || {})) {
              appliedStructured[gid] = { rate_multiplier: rate, updated_at: ts }
            }
            items.push({
              id: batchId * 100 + items.length + 1,
              batch_id: batchId,
              subsite_id: sub.id,
              user_id: cand.user_id,
              user_email: cand.email,
              username: cand.username,
              status: 'migrated',
              pre_balance_snapshot: cand.balance,
              pre_total_recharged_snapshot: cand.total_recharged,
              pre_user_group_rates: cand.pre_user_group_rates || {},
              applied_subsite_group_rates: appliedStructured,
              incompatible_keys: cand.incompatible_keys || [],
              created_at: ts,
              migrated_at: ts,
            })
            migratedCount++
          }
          sub.downstream_users_count += migratedCount
          const batch: SubsiteUserMigrationBatch = {
            id: batchId,
            subsite_id: sub.id,
            owner_user_id: sub.owner_user_id,
            actor_user_id: 1,
            actor_email: 'admin@example.test',
            source_type: preview.source_type,
            status: 'completed',
            options: { ...clone(body), request_fingerprint: reqFingerprint },
            matched_count: migratedCount + skippedCount,
            migrated_count: migratedCount,
            skipped_count: skippedCount,
            rolled_back_count: 0,
            idempotency_key: idemKey,
            note: String(body.note || '').trim(),
            created_at: ts,
          }
          const detail: SubsiteUserMigrationBatchDetail = { batch, items }
          migrationBatchesBySubsite.set(sub.id, [detail, ...list])
          recordAudit(sub.id, 'admin.subsite.user_migration.execute', 'migration_batch', String(batchId), {
            migrated_count: migratedCount,
            skipped_count: skippedCount,
          })
          return clone(detail)
        }
      }
      const migDetail = path.match(/^\/api\/v1\/admin\/subsites\/(\d+)\/user-migrations\/(\d+)$/)
      if (method === 'GET' && migDetail) {
        const subId = Number(migDetail[1])
        const batchId = Number(migDetail[2])
        const found = (migrationBatchesBySubsite.get(subId) || []).find((d) => d.batch.id === batchId)
        if (!found) throw new PreviewError(404, '迁移批次不存在', 'MIGRATION_BATCH_NOT_FOUND')
        return clone(found)
      }
      const migRollback = path.match(/^\/api\/v1\/admin\/subsites\/(\d+)\/user-migrations\/(\d+)\/rollback$/)
      if (method === 'POST' && migRollback) {
        const subId = Number(migRollback[1])
        const batchId = Number(migRollback[2])
        const sub = subsites.find((s) => s.id === subId)
        if (!sub) throw new PreviewError(404, '分站不存在', 'SUBSITE_NOT_FOUND')
        if (sub.status !== 'active' && sub.status !== 'suspended') {
          throw new PreviewError(400, '仅运行中或已暂停分站允许回滚', 'SUBSITE_ROLLBACK_STATUS_INVALID')
        }
        const found = (migrationBatchesBySubsite.get(subId) || []).find((d) => d.batch.id === batchId)
        if (!found) throw new PreviewError(404, '迁移批次不存在', 'MIGRATION_BATCH_NOT_FOUND')
        const reason = String(body.reason || '').trim()
        if (!reason) throw new PreviewError(400, '回滚原因不能为空', 'ROLLBACK_REASON_REQUIRED')
        const requestedIds: number[] = []
        if (Array.isArray(body.user_ids) && body.user_ids.length > 0) {
          for (const v of body.user_ids as unknown[]) {
            const n = Number(v)
            if (!Number.isInteger(n) || n <= 0) {
              throw new PreviewError(400, 'user_ids 必须全部为正整数', 'INVALID_USER_IDS')
            }
            requestedIds.push(n)
          }
        }
        const skipBlocked = Boolean(body.skip_blocked)
        const targets = found.items.filter(
          (i) => i.status === 'migrated' && (requestedIds.length === 0 || requestedIds.includes(i.user_id)),
        )
        if (targets.length === 0) {
          throw new PreviewError(400, '没有可回滚的已迁入用户', 'NO_ROLLBACK_CANDIDATES')
        }
        const pool = migrationSeedCandidates[subId] || []
        const blockedUsers: Array<{ user_id: number; user_email?: string; reasons: string[] }> = []
        const toRollback: SubsiteUserMigrationItem[] = []
        for (const item of targets) {
          const seed = pool.find((p) => p.user_id === item.user_id)
          const reasons: string[] = []
          if (seed?.rollback_blocked_reason) {
            reasons.push(seed.rollback_blocked_reason)
          }
          if ((userOwnerNetFunded.get(item.user_id) ?? 0) > 0 && !reasons.includes('has_owner_net_funded')) {
            reasons.push('has_owner_net_funded')
          }
          if (reasons.length > 0) {
            blockedUsers.push({
              user_id: item.user_id,
              user_email: item.user_email,
              reasons,
            })
          } else {
            toRollback.push(item)
          }
        }
        if (blockedUsers.length > 0 && !skipBlocked) {
          throw new PreviewError(
            409,
            `migration rollback blocked for ${blockedUsers.length} user(s)`,
            'SUBSITE_MIGRATION_ROLLBACK_BLOCKED',
            { blocked_users: blockedUsers },
          )
        }
        const ts = new Date().toISOString()
        const rolledBackIds: number[] = []
        for (const item of toRollback) {
          item.status = 'rolled_back'
          item.rolled_back_at = ts
          const seed = pool.find((p) => p.user_id === item.user_id)
          if (seed) seed.migrated = false
          if (sub.id === 101) {
            const idx = downstreamUsers.findIndex((du) => du.id === item.user_id)
            if (idx >= 0) downstreamUsers.splice(idx, 1)
          }
          rolledBackIds.push(item.user_id)
        }
        if (rolledBackIds.length > 0) {
          sub.downstream_users_count = Math.max(0, sub.downstream_users_count - rolledBackIds.length)
          const remaining = found.items.filter((i) => i.status === 'migrated').length
          const totalRb = found.items.filter((i) => i.status === 'rolled_back').length
          found.batch.rolled_back_count = totalRb
          found.batch.rolled_back_at = ts
          found.batch.rolled_back_by = 1
          found.batch.status = remaining === 0 ? 'rolled_back' : 'partially_rolled_back'
          recordAudit(sub.id, 'admin.subsite.user_migration.rollback', 'migration_batch', String(batchId), {
            rolled_back_count: rolledBackIds.length,
            reason,
          })
        }
        return clone({
          batch: found.batch,
          rolled_back_user_ids: rolledBackIds,
          blocked_users: blockedUsers,
        })
      }

      // ==================== Super-Admin Self-Operated Supervision ====================
      if (method === 'GET' && path === '/api/v1/admin/subsites/self-operated/groups') {
        syncSelfOperatedGroupCounts()
        const rows: AdminSelfOperatedGroup[] = filterList(
          selfOperatedGroups.map((grp) => ({
            id: grp.id, subsite_id: grp.subsite_id || 101,
            subsite_name: subsites.find((s) => s.id === (grp.subsite_id || 101))?.site_name || 'Partner Demo AI',
            name: grp.name, description: grp.description ?? null, platform: grp.platform,
            rate_multiplier: grp.rate_multiplier, is_exclusive: grp.is_exclusive, status: grp.status,
            is_self_operated: true, self_operated_funding_mode: grp.self_operated_funding_mode,
            account_count: grp.account_count, active_account_count: grp.active_account_count,
            created_at: grp.created_at, updated_at: grp.updated_at,
          })),
          query,
          {
            exactInt: { subsite_id: (i) => i.subsite_id },
            exact: { platform: (i) => i.platform.toLowerCase(), status: (i) => i.status.toLowerCase() },
            searchFields: (i) => [i.name],
          },
        )
        return clone(paginate(rows, query))
      }
      const adminSelfGrpMatch = path.match(/^\/api\/v1\/admin\/subsites\/self-operated\/groups\/(\d+)\/status$/)
      if (method === 'PATCH' && adminSelfGrpMatch) {
        const grp = findOr404(selfOperatedGroups, (g) => g.id === Number(adminSelfGrpMatch[1]), '自营分组不存在')
        grp.status = body.status === 'disabled' ? 'disabled' : 'active'
        grp.updated_at = new Date().toISOString()
        recordAudit(grp.subsite_id || 101, 'admin.subsite.self_operated_group.status.update', 'self_operated_group', String(grp.id), {
          status: grp.status, reason: typeof body.reason === 'string' ? body.reason : undefined,
        })
        return clone({ ...grp, subsite_id: grp.subsite_id || 101, subsite_name: 'Partner Demo AI', is_self_operated: true })
      }
      if (method === 'GET' && path === '/api/v1/admin/subsites/self-operated/accounts') {
        const rows: AdminSelfOperatedAccount[] = filterList(
          selfOperatedAccounts.map((acc) => ({
            id: acc.id, subsite_id: 101, subsite_name: 'Partner Demo AI', name: acc.name, platform: acc.platform,
            type: acc.type, status: acc.status, schedulable: acc.schedulable, concurrency: acc.concurrency,
            priority: acc.priority, rate_multiplier: acc.rate_multiplier ?? 1, group_ids: acc.group_ids ?? [],
            last_used_at: acc.last_used_at ?? null, expires_at: acc.expires_at ?? null, error_message: acc.error_message,
            created_at: acc.created_at, updated_at: acc.updated_at,
          })),
          query,
          {
            exactInt: { subsite_id: (i) => i.subsite_id },
            exact: { platform: (i) => i.platform.toLowerCase(), type: (i) => i.type.toLowerCase(), status: (i) => i.status.toLowerCase() },
            searchFields: (i) => [i.name],
          },
        )
        return clone(paginate(rows, query))
      }
      const adminSelfAccMatch = path.match(/^\/api\/v1\/admin\/subsites\/self-operated\/accounts\/(\d+)\/status$/)
      if (method === 'PATCH' && adminSelfAccMatch) {
        const acc = findOr404(selfOperatedAccounts, (a) => a.id === Number(adminSelfAccMatch[1]), '自营上游账号不存在')
        if (body.status === 'active' || body.status === 'disabled') acc.status = body.status
        if (typeof body.schedulable === 'boolean') acc.schedulable = body.schedulable
        acc.updated_at = new Date().toISOString()
        syncSelfOperatedGroupCounts()
        recordAudit(101, 'admin.subsite.self_operated_account.status.update', 'self_operated_account', String(acc.id), {
          status: acc.status, schedulable: acc.schedulable, reason: typeof body.reason === 'string' ? body.reason : undefined,
        })
        return clone({ ...acc, subsite_id: 101, subsite_name: 'Partner Demo AI' })
      }
    }

    // ==================== Unified Super-Admin Withdrawals (`/api/v1/admin/withdrawals*`) ====================
    if (path.startsWith('/api/v1/admin/withdrawals')) {
      if (path === '/api/v1/admin/withdrawals/config') {
        if (method === 'GET') {
          return {
            affiliate_withdrawal_enabled: affiliateWithdrawalEnabled,
            affiliate_withdrawal_auto_approve: affiliateWithdrawalAutoApprove,
            affiliate_min_withdrawal_amount: affiliateMinWithdrawalAmount,
            subsite_withdrawal_auto_approve: subsiteWithdrawalAutoApprove,
            subsite_min_withdrawal_amount: minWithdrawalAmount,
          }
        }
        if (method === 'PUT') {
          if (typeof body.affiliate_withdrawal_enabled === 'boolean') {
            affiliateWithdrawalEnabled = body.affiliate_withdrawal_enabled
          }
          if (typeof body.affiliate_withdrawal_auto_approve === 'boolean') {
            affiliateWithdrawalAutoApprove = body.affiliate_withdrawal_auto_approve
          }
          if (body.affiliate_min_withdrawal_amount !== undefined) {
            const v = Number(body.affiliate_min_withdrawal_amount)
            if (!Number.isFinite(v) || v < 1 || v > 100000) {
              throw new PreviewError(400, '最低提现门槛须为 1 至 100000 之间的数字', 'INVALID_MIN_WITHDRAWAL_AMOUNT')
            }
            affiliateMinWithdrawalAmount = v
          }
          if (typeof body.subsite_withdrawal_auto_approve === 'boolean') {
            subsiteWithdrawalAutoApprove = body.subsite_withdrawal_auto_approve
          }
          if (body.subsite_min_withdrawal_amount !== undefined) {
            const v = Number(body.subsite_min_withdrawal_amount)
            if (!Number.isFinite(v) || v < 1 || v > 100000) {
              throw new PreviewError(400, '最低提现门槛须为 1 至 100000 之间的数字', 'INVALID_MIN_WITHDRAWAL_AMOUNT')
            }
            minWithdrawalAmount = v
          }
          return {
            affiliate_withdrawal_enabled: affiliateWithdrawalEnabled,
            affiliate_withdrawal_auto_approve: affiliateWithdrawalAutoApprove,
            affiliate_min_withdrawal_amount: affiliateMinWithdrawalAmount,
            subsite_withdrawal_auto_approve: subsiteWithdrawalAutoApprove,
            subsite_min_withdrawal_amount: minWithdrawalAmount,
          }
        }
      }
      if (method === 'GET' && path === '/api/v1/admin/withdrawals') {
        return handle('GET', '/api/v1/admin/subsites/withdrawals', query, body, headers)
      }
      const unifiedAction = path.match(/^\/api\/v1\/admin\/withdrawals\/(\d+)\/(approve|mark-paid|reject)$/)
      if (method === 'POST' && unifiedAction) {
        return handle(
          'POST',
          `/api/v1/admin/subsites/withdrawals/${unifiedAction[1]}/${unifiedAction[2]}`,
          query,
          body,
          headers,
        )
      }
    }

    // ==================== Main-Site Affiliate Payout & Withdrawals (`/api/v1/user/aff/*`) ====================
    if (path.startsWith('/api/v1/user/aff/payout-account') || path.startsWith('/api/v1/user/aff/withdrawals')) {
      const affAvailable = () => Number(affiliateDetail?.aff_quota ?? 0)
      const affFrozen = () => Number(affiliateDetail?.aff_frozen_quota ?? 0)
      const affPending = () => Number(affiliateDetail?.aff_pending_withdrawal ?? 0)
      const affWithdrawn = () => Number(affiliateDetail?.aff_total_withdrawn ?? 0)
      const affDebt = () => Number(affiliateDetail?.debt_balance ?? 0)
      const buildAffWalletSnapshot = () => ({
        frozen_commission: affFrozen(),
        available_commission: affAvailable(),
        pending_withdrawal: affPending(),
        total_withdrawn: affWithdrawn(),
        total_earned: Number(affiliateDetail?.aff_history_quota ?? 0),
        debt_balance: affDebt(),
        owner_balance: ownerUser.balance,
      })

      if (path === '/api/v1/user/aff/payout-account') {
        if (method === 'GET') return serializeAffiliatePayoutAccount()
        if (method === 'PUT') {
          const clearUsdt = body.clear_usdt === true
          const clearAlipay = body.clear_alipay_qr === true
          const hasUsdtUpdate =
            !clearUsdt &&
            (body.usdt_network !== undefined || body.usdt_address !== undefined || body.usdt_label !== undefined)
          let nextNetwork: AdminSubsiteUsdtNetwork | '' = ''
          let nextAddress = ''
          let nextLabel = ''
          if (hasUsdtUpdate) {
            const rawNet = typeof body.usdt_network === 'string' ? body.usdt_network : ''
            const rawAddr = typeof body.usdt_address === 'string' ? body.usdt_address : ''
            nextNetwork = validateDemoUsdtAddress(rawNet, rawAddr)
            nextAddress = rawAddr.trim()
            nextLabel = typeof body.usdt_label === 'string' ? body.usdt_label.trim().slice(0, 80) : ''
          }
          const verifyMethod = assertPayoutVerification(body.verify_method, body.verify_code)
          const nowIso = new Date().toISOString()
          if (clearUsdt) {
            affiliatePayoutAccount.usdt_network = ''
            affiliatePayoutAccount.usdt_address = ''
            affiliatePayoutAccount.usdt_label = ''
          } else if (hasUsdtUpdate) {
            affiliatePayoutAccount.usdt_network = nextNetwork
            affiliatePayoutAccount.usdt_address = nextAddress
            affiliatePayoutAccount.usdt_label = nextLabel
          }
          if (clearAlipay) {
            affiliatePayoutAccount.alipay_qr_blob_key = ''
            affiliatePayoutAccount.alipay_qr_mime = ''
            affiliatePayoutAccount.alipay_qr_sha256 = ''
            affiliatePayoutAccount.alipay_qr_width = 0
            affiliatePayoutAccount.alipay_qr_height = 0
            affiliatePayoutAccount.alipay_qr_updated_at = null
            affiliatePayoutAccount.alipay_account_name = ''
          } else if (typeof body.alipay_account_name === 'string') {
            affiliatePayoutAccount.alipay_account_name = body.alipay_account_name.trim().slice(0, 80)
          }
          affiliatePayoutAccount.last_verified_method = verifyMethod
          affiliatePayoutAccount.last_verified_at = nowIso
          affiliatePayoutAccount.updated_at = nowIso
          return serializeAffiliatePayoutAccount()
        }
      }
      if (method === 'POST' && path === '/api/v1/user/aff/payout-account/send-verify-code') {
        return {
          cooldown_seconds: 60,
          expires_in_seconds: 600,
          masked_email: maskDemoEmail(ownerUser.email),
        }
      }
      if (path === '/api/v1/user/aff/withdrawals') {
        if (method === 'GET') {
          const statusFilter = (query.get('status') || '').trim().toLowerCase()
          const methodFilter = (query.get('payout_method') || '').trim().toLowerCase()
          const search = (query.get('search') || '').trim().toLowerCase()
          const owned = withdrawals.filter((w) => w.source_type === 'affiliate' && w.owner_user_id === ownerUser.id)
          const filtered = owned.filter((w) => {
            if (statusFilter && w.status !== statusFilter) return false
            if (methodFilter && w.payout_method !== methodFilter) return false
            if (search) {
              const hay = `${w.request_no} ${w.snapshot_usdt_address || ''} ${w.snapshot_alipay_account_name || ''} ${w.payout_reference || ''} ${w.owner_note || ''}`.toLowerCase()
              if (!hay.includes(search)) return false
            }
            return true
          })
          return {
            ...paginate(filtered.map(serializeOwnerWithdrawal), query),
            summary: {
              available_commission: affAvailable(),
              frozen_commission: affFrozen(),
              pending_withdrawal: affPending(),
              total_withdrawn: affWithdrawn(),
              debt_balance: affDebt(),
              min_withdrawal_amount: affiliateMinWithdrawalAmount,
              pending_count: owned.filter((w) => w.status === 'pending' || w.status === 'approved').length,
            },
          }
        }
        if (method === 'POST') {
          if (!affiliateWithdrawalEnabled) {
            throw new PreviewError(403, '提现通道当前已关闭', 'AFFILIATE_WITHDRAWAL_DISABLED')
          }
          const rawIdem =
            (typeof headers['idempotency-key'] === 'string' && headers['idempotency-key'].trim()) ||
            (typeof body.idempotency_key === 'string' && body.idempotency_key.trim()) ||
            ''
          if (rawIdem) {
            const existing = withdrawals.find(
              (w) => w.source_type === 'affiliate' && w.owner_user_id === ownerUser.id && w.idempotency_key === rawIdem,
            )
            if (existing) {
              return { withdrawal: serializeOwnerWithdrawal(existing), wallet: buildAffWalletSnapshot() }
            }
          }
          if (affDebt() > 0) {
            throw new PreviewError(400, '账户存在待抵扣返利欠款，结清后方可申请提现', 'WITHDRAWAL_DEBT_EXISTS')
          }
          const emailCode = typeof body.email_code === 'string' ? body.email_code.trim() : ''
          const verifyCode = typeof body.verify_code === 'string' ? body.verify_code.trim() : ''
          if (emailCode && verifyCode && emailCode !== verifyCode) {
            throw new PreviewError(400, '验证码参数不一致', 'INVALID_REQUEST')
          }
          const resolvedCode = emailCode || verifyCode
          if (!/^\d{6}$/.test(resolvedCode)) {
            throw new PreviewError(400, '请先输入 6 位邮箱验证码', 'PAYOUT_VERIFICATION_REQUIRED')
          }
          const rawAmt = Number(body.amount)
          if (!Number.isFinite(rawAmt) || rawAmt <= 0) {
            throw new PreviewError(400, '请输入有效的正整数提现金额', 'WITHDRAWAL_AMOUNT_INVALID')
          }
          if (!Number.isInteger(rawAmt)) {
            throw new PreviewError(400, '提现金额仅支持正整数，不支持小数', 'WITHDRAWAL_AMOUNT_PRECISION')
          }
          const amount = rawAmt
          const effectiveMin = Math.max(1, Math.ceil(affiliateMinWithdrawalAmount - 1e-9))
          if (amount < effectiveMin) {
            throw new PreviewError(
              400,
              `提现金额不能低于 $${effectiveMin.toFixed(2)}`,
              'WITHDRAWAL_AMOUNT_TOO_LOW',
            )
          }
          if (amount > affAvailable()) {
            throw new PreviewError(422, '可提现余额不足', 'INSUFFICIENT_AVAILABLE_COMMISSION')
          }
          const payoutMethod = (
            typeof body.payout_method === 'string' ? body.payout_method.trim().toLowerCase() : ''
          ) as AdminSubsitePayoutMethod
          if (payoutMethod !== 'usdt' && payoutMethod !== 'alipay') {
            throw new PreviewError(400, '请选择有效的收款方式', 'INVALID_PAYOUT_METHOD')
          }
          if (payoutMethod === 'usdt' && (!affiliatePayoutAccount.usdt_network || !affiliatePayoutAccount.usdt_address)) {
            throw new PreviewError(400, '请先配置 USDT 收款地址', 'PAYOUT_METHOD_NOT_CONFIGURED')
          }
          if (payoutMethod === 'alipay' && !affiliatePayoutAccount.alipay_qr_blob_key) {
            throw new PreviewError(400, '请先上传支付宝收款码', 'PAYOUT_METHOD_NOT_CONFIGURED')
          }
          const expectedVer =
            typeof body.expected_payout_version === 'string' ? body.expected_payout_version.trim() : ''
          if (expectedVer && expectedVer !== computeMockPayoutVersion(payoutMethod, affiliatePayoutAccount)) {
            throw new PreviewError(409, '收款信息已变更，请刷新后重新确认', 'PAYOUT_ACCOUNT_CHANGED')
          }
          const nowIso = new Date().toISOString()
          const id = nextWithdrawalId++
          const requestNo = `AW${nowIso.slice(0, 10).replace(/-/g, '')}${String(id).slice(-4)}`
          const ownerNote = typeof body.owner_note === 'string' ? body.owner_note.trim().slice(0, 300) : ''
          if (affiliateDetail) {
            affiliateDetail.aff_quota = roundNum(affiliateDetail.aff_quota - amount)
            affiliateDetail.aff_pending_withdrawal = roundNum((affiliateDetail.aff_pending_withdrawal ?? 0) + amount)
            affiliateDetail.has_withdrawal_history = true
          }
          const created: MockWithdrawalRecord = makeWithdrawal({
            id,
            request_no: requestNo,
            source_type: 'affiliate',
            subsite_id: 0,
            subsite_name: '',
            owner_user_id: ownerUser.id,
            owner_email: ownerUser.email,
            owner_username: ownerUser.username,
            owner_debt_balance: affDebt(),
            amount,
            payout_method: payoutMethod,
            snapshot_usdt_network: payoutMethod === 'usdt' ? affiliatePayoutAccount.usdt_network : '',
            snapshot_usdt_address: payoutMethod === 'usdt' ? affiliatePayoutAccount.usdt_address : '',
            snapshot_usdt_label: payoutMethod === 'usdt' ? affiliatePayoutAccount.usdt_label : '',
            snapshot_alipay_account_name: payoutMethod === 'alipay' ? affiliatePayoutAccount.alipay_account_name : '',
            has_snapshot_alipay_qr: payoutMethod === 'alipay',
            snapshot_alipay_qr_mime: payoutMethod === 'alipay' ? affiliatePayoutAccount.alipay_qr_mime : undefined,
            snapshot_alipay_qr_sha256: payoutMethod === 'alipay' ? affiliatePayoutAccount.alipay_qr_sha256 : undefined,
            snapshot_alipay_qr_blob_key: payoutMethod === 'alipay' ? affiliatePayoutAccount.alipay_qr_blob_key : undefined,
            owner_note: ownerNote,
            status: affiliateWithdrawalAutoApprove ? 'approved' : 'pending',
            reviewed_by: null,
            reviewed_at: affiliateWithdrawalAutoApprove ? nowIso : null,
            idempotency_key: rawIdem || undefined,
            created_at: nowIso,
            updated_at: nowIso,
          })
          withdrawals.unshift(created)
          return {
            withdrawal: serializeOwnerWithdrawal(created),
            wallet: buildAffWalletSnapshot(),
          }
        }
      }
      const affCancelMatch = path.match(/^\/api\/v1\/user\/aff\/withdrawals\/(\d+)\/cancel$/)
      if (method === 'POST' && affCancelMatch) {
        const id = Number(affCancelMatch[1])
        const target = withdrawals.find(
          (w) => w.id === id && w.source_type === 'affiliate' && w.owner_user_id === ownerUser.id,
        )
        if (!target) throw new PreviewError(404, '提现申请不存在', 'WITHDRAWAL_NOT_FOUND')
        if (target.status !== 'pending') {
          throw new PreviewError(409, '仅待审核状态的提现申请可撤销', 'WITHDRAWAL_NOT_CANCELLABLE')
        }
        target.status = 'cancelled'
        target.updated_at = new Date().toISOString()
        if (affiliateDetail) {
          affiliateDetail.aff_pending_withdrawal = Math.max(
            0,
            roundNum((affiliateDetail.aff_pending_withdrawal ?? 0) - target.amount),
          )
          affiliateDetail.aff_quota = roundNum(affiliateDetail.aff_quota + target.amount)
        }
        return {
          withdrawal: serializeOwnerWithdrawal(target),
          wallet: buildAffWalletSnapshot(),
        }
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
    exportUsageCsv,
    getSelfApplyEnabled: () => selfApplyEnabled,
    getDisplayPreferences: () => getSubsiteDisplayPrefs(ownerSubsite().id),
    getAffiliateEnabled: () => affiliateEnabled,
    getAffiliateWithdrawalEnabled: () => affiliateWithdrawalEnabled,
    getAffiliateWithdrawalAutoApprove: () => affiliateWithdrawalAutoApprove,
    getAffiliateMinWithdrawalAmount: () => affiliateMinWithdrawalAmount,
    setAffiliateWithdrawalSettings(patch: { enabled?: boolean; autoApprove?: boolean; minAmount?: number }) {
      if (typeof patch.enabled === 'boolean') affiliateWithdrawalEnabled = patch.enabled
      if (typeof patch.autoApprove === 'boolean') affiliateWithdrawalAutoApprove = patch.autoApprove
      if (typeof patch.minAmount === 'number' && Number.isFinite(patch.minAmount)) {
        affiliateMinWithdrawalAmount = Math.min(100000, Math.max(1, patch.minAmount))
      }
    },
    getEffectiveAffiliateRate: () => (affiliateEnabled ? (affiliateRatePercent ?? affiliateBaselinePercent) : 0),
    tryRedeemBonusCode,
    uploadPayoutAlipayQR,
    getOwnerPayoutAlipayQRKey,
    uploadAffiliatePayoutAlipayQR,
    getAffiliatePayoutAlipayQRKey,
    getWithdrawalAlipayQRKey,
  }
}
