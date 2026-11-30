import type { AdminUser, Group, PaginatedResponse, User } from '../src/types'
import type {
  AdminTeamUsageLog,
  Team,
  TeamAPIKey,
  TeamAPIKeySecret,
  TeamAPIKeyUpdateResult,
  TeamAdminDetail,
  TeamAdminListItem,
  TeamDetail,
  TeamDissolveResult,
  TeamInvitation,
  TeamInvitationCreated,
  TeamInvitationPreview,
  TeamMember,
  TeamMemberStatus,
  TeamMemberUsageItem,
  TeamRole,
  TeamSummary,
  TeamUsageLog,
  TeamUsageSummary,
  TeamWalletLedgerEntry,
  TeamWalletTransferResult,
  UserTeamMembershipItem,
} from '../src/types/teams'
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

interface TeamState {
  team: Team
  members: TeamMember[]
  invitations: TeamInvitation[]
  keys: TeamAPIKey[]
  ledger: TeamWalletLedgerEntry[]
  usage: TeamUsageLog[]
}

export function createTeamsMock(
  now: Date,
  currentUser: User,
  groups: Group[],
  adminUsers: AdminUser[],
) {
  const at = (offsetMs: number) => new Date(now.getTime() + offsetMs).toISOString()
  let nextTeamId = 3
  let nextMemberId = 204
  let nextInviteId = 302
  let nextKeyId = 403
  let nextLedgerId = 503
  let nextUsageId = 80000

  const standardGroups = groups.filter((g) => g.subscription_type !== 'subscription')
  const primaryGroup = standardGroups[0] ?? groups[0]
  const secondaryGroup = standardGroups[1] ?? groups[1] ?? primaryGroup

  const makeMockTeamKey = (
    id: number,
    teamId: number,
    userId: number,
    name: string,
    group: Group,
    offsetMs: number,
    fresh = false,
  ): TeamAPIKey => {
    const code = String(id).padStart(4, '0')
    return {
      id,
      user_id: userId,
      team_id: teamId,
      key_prefix: 'sub2_mock_',
      key_masked: `sub2_mock_****${code}`,
      name,
      group_id: group.id,
      group_ids: [group.id],
      group,
      status: 'active',
      ip_whitelist: [],
      ip_blacklist: [],
      last_used_at: fresh ? null : at(offsetMs),
      last_used_ip: fresh ? null : '192.0.2.25',
      quota: fresh ? 0 : 50,
      quota_used: fresh ? 0 : 6.42,
      expires_at: null,
      created_at: fresh ? at(offsetMs) : at(-10 * DAY),
      updated_at: at(offsetMs),
      current_concurrency: 0,
      rate_limit_5h: 0,
      rate_limit_1d: fresh ? 0 : 25,
      rate_limit_7d: 0,
      usage_5h: 0,
      usage_1d: fresh ? 0 : 2.15,
      usage_7d: fresh ? 0 : 6.42,
      window_5h_start: null,
      window_1d_start: fresh ? null : at(-4 * 3600_000),
      window_7d_start: fresh ? null : at(-3 * DAY),
      reset_5h_at: null,
      reset_1d_at: fresh ? null : at(20 * 3600_000),
      reset_7d_at: fresh ? null : at(4 * DAY),
    }
  }

  const demoMemberTwo = adminUsers[1] ?? {
    id: 910002,
    username: '演示协作者',
    email: 'teammate-demo@example.test',
  }
  const demoMemberThree = adminUsers[2] ?? {
    id: 910003,
    username: '研发测试员',
    email: 'qa-demo@example.test',
  }

  const makeUsageRow = (
    teamId: number,
    userId: number,
    key: TeamAPIKey,
    model: string,
    offsetMs: number,
    cost: number,
  ): TeamUsageLog => {
    const id = nextUsageId++
    const seqHex = String(id).padStart(12, '0')
    const input = 3200
    const output = 640
    const cacheRead = 1200
    const cacheCreation = 200
    return {
      id,
      user_id: userId,
      team_id: teamId,
      api_key_id: key.id,
      account_id: null,
      request_id: `client:team-${seqHex}`,
      response_request_id: `4276cee5-team-497a-9318-${seqHex}`,
      client_request_id: `564966d3-team-44d3-bc78-${seqHex}`,
      response_msg_id: null,
      model,
      inbound_endpoint: '/v1/responses',
      upstream_endpoint: null,
      group_id: key.group_id ?? 1,
      subscription_id: null,
      input_tokens: input,
      output_tokens: output,
      cache_creation_tokens: cacheCreation,
      cache_read_tokens: cacheRead,
      cache_creation_5m_tokens: cacheCreation,
      cache_creation_1h_tokens: 0,
      input_cost: cost * 0.45,
      output_cost: cost * 0.45,
      cache_creation_cost: cost * 0.05,
      cache_read_cost: cost * 0.05,
      total_cost: cost,
      actual_cost: cost,
      rate_multiplier: 1,
      long_context_billing_applied: false,
      billing_type: 0,
      request_type: 'stream',
      stream: true,
      native_compaction_v2: false,
      duration_ms: 820,
      first_token_ms: 190,
      image_count: 0,
      image_size: null,
      image_input_size: null,
      image_output_size: null,
      image_size_source: null,
      image_size_breakdown: null,
      image_input_tokens: 0,
      image_input_cost: 0,
      image_output_tokens: 0,
      image_output_cost: 0,
      user_agent: 'ConsolePreview/TeamsDemo',
      ip_address: '192.0.2.25',
      cache_ttl_overridden: false,
      billing_mode: 'token',
      created_at: at(offsetMs),
      api_key: key,
      group: key.group,
    }
  }

  const team1Key1 = makeMockTeamKey(401, 1, currentUser.id, '核心网关生产密钥', primaryGroup, -20 * 60_000)
  const team1Key2 = makeMockTeamKey(402, 1, demoMemberTwo.id, '研发联调密钥', secondaryGroup, -3 * 3600_000)
  const team2Key1 = makeMockTeamKey(403, 2, demoMemberTwo.id, '评测集专用密钥', primaryGroup, -2 * 3600_000)

  const inviteTokens = new Map<string, { teamId: number; inviteId: number }>()

  const seededLinkInvite: TeamInvitation = {
    id: 301,
    team_id: 1,
    team_name: 'Core Platform Team',
    inviter_user_id: currentUser.id,
    inviter_name: currentUser.username,
    invitee_user_id: null,
    invitee_email: '',
    invite_type: 'link',
    role: 'member',
    token_prefix: 'demo-inv',
    max_uses: 10,
    used_count: 1,
    status: 'pending',
    expires_at: at(5 * DAY),
    accepted_by: null,
    accepted_at: null,
    created_at: at(-DAY),
    updated_at: at(-DAY),
  }
  inviteTokens.set('demo-invite-token-1', { teamId: 1, inviteId: 301 })

  const seededPendingDirectInvite: TeamInvitation = {
    id: 302,
    team_id: 2,
    team_name: 'Model Evaluation Lab',
    inviter_user_id: demoMemberTwo.id,
    inviter_name: demoMemberTwo.username,
    invitee_user_id: currentUser.id,
    invitee_email: currentUser.email,
    invite_type: 'direct',
    role: 'admin',
    token_prefix: 'lab-inv',
    max_uses: 1,
    used_count: 0,
    status: 'pending',
    expires_at: at(3 * DAY),
    accepted_by: null,
    accepted_at: null,
    created_at: at(-6 * 3600_000),
    updated_at: at(-6 * 3600_000),
  }
  inviteTokens.set('demo-invite-token-2', { teamId: 2, inviteId: 302 })

  const states: TeamState[] = [
    {
      team: {
        id: 1,
        name: 'Core Platform Team',
        description: '核心研发与生产网关协作团队（本地演示数据）',
        owner_user_id: currentUser.id,
        subsite_id: null,
        status: 'active',
        balance: 245.5,
        frozen_balance: 12.0,
        max_members: 20,
        max_api_keys: 50,
        allow_member_key_creation: true,
        daily_limit_usd: 150,
        daily_usage_usd: 18.4,
        daily_window_start: at(-6 * 3600_000),
        monthly_limit_usd: 2000,
        monthly_usage_usd: 312.8,
        monthly_window_start: at(-14 * DAY),
        created_at: at(-28 * DAY),
        updated_at: at(-1800_000),
        deleted_at: null,
      },
      members: [
        {
          id: 201,
          team_id: 1,
          user_id: currentUser.id,
          email: currentUser.email,
          username: currentUser.username,
          role: 'owner',
          status: 'active',
          quota_limit: 0,
          quota_used: 14.2,
          invited_by: null,
          joined_at: at(-28 * DAY),
          created_at: at(-28 * DAY),
          updated_at: at(-1800_000),
        },
        {
          id: 202,
          team_id: 1,
          user_id: demoMemberTwo.id,
          email: demoMemberTwo.email,
          username: demoMemberTwo.username,
          role: 'admin',
          status: 'active',
          quota_limit: 120,
          quota_used: 42.6,
          invited_by: currentUser.id,
          joined_at: at(-20 * DAY),
          created_at: at(-20 * DAY),
          updated_at: at(-3600_000),
        },
        {
          id: 203,
          team_id: 1,
          user_id: demoMemberThree.id,
          email: demoMemberThree.email,
          username: demoMemberThree.username,
          role: 'member',
          status: 'active',
          quota_limit: 40,
          quota_used: 8.75,
          invited_by: currentUser.id,
          joined_at: at(-10 * DAY),
          created_at: at(-10 * DAY),
          updated_at: at(-7200_000),
        },
      ],
      invitations: [seededLinkInvite],
      keys: [team1Key1, team1Key2],
      ledger: [
        {
          id: 501,
          team_id: 1,
          actor_user_id: currentUser.id,
          actor_username: currentUser.username,
          actor_email: currentUser.email,
          action: 'deposit',
          amount: 250.0,
          team_balance_after: 250.0,
          user_balance_after: 128.64,
          ref_id: 'demo-dep-501',
          note: '初始化团队共享预算',
          created_at: at(-27 * DAY),
        },
        {
          id: 502,
          team_id: 1,
          actor_user_id: 1,
          actor_username: '本地预览管理员',
          actor_email: 'admin-preview@example.test',
          action: 'admin_adjust',
          amount: 50.0,
          team_balance_after: 300.0,
          user_balance_after: null,
          ref_id: 'demo-adj-502',
          note: '演示活动赠送额度',
          created_at: at(-12 * DAY),
        },
      ],
      usage: [
        makeUsageRow(1, currentUser.id, team1Key1, 'deepseek-chat', -30 * 60_000, 0.0425),
        makeUsageRow(1, demoMemberTwo.id, team1Key2, 'kimi-k2', -2 * 3600_000, 0.0312),
        makeUsageRow(1, currentUser.id, team1Key1, 'deepseek-reasoner', -26 * 3600_000, 0.0684),
        makeUsageRow(1, demoMemberThree.id, team1Key2, 'deepseek-chat', -3 * DAY, 0.0291),
      ],
    },
    {
      team: {
        id: 2,
        name: 'Model Evaluation Lab',
        description: '模型质量基准对比与多渠道评测组（本地演示数据）',
        owner_user_id: demoMemberTwo.id,
        subsite_id: null,
        status: 'active',
        balance: 88.0,
        frozen_balance: 0,
        max_members: 10,
        max_api_keys: 20,
        allow_member_key_creation: false,
        daily_limit_usd: 50,
        daily_usage_usd: 6.1,
        daily_window_start: at(-4 * 3600_000),
        monthly_limit_usd: 500,
        monthly_usage_usd: 84.3,
        monthly_window_start: at(-12 * DAY),
        created_at: at(-15 * DAY),
        updated_at: at(-3600_000),
        deleted_at: null,
      },
      members: [
        {
          id: 204,
          team_id: 2,
          user_id: demoMemberTwo.id,
          email: demoMemberTwo.email,
          username: demoMemberTwo.username,
          role: 'owner',
          status: 'active',
          quota_limit: 0,
          quota_used: 24.5,
          invited_by: null,
          joined_at: at(-15 * DAY),
          created_at: at(-15 * DAY),
          updated_at: at(-3600_000),
        },
      ],
      invitations: [seededPendingDirectInvite],
      keys: [team2Key1],
      ledger: [
        {
          id: 503,
          team_id: 2,
          actor_user_id: demoMemberTwo.id,
          actor_username: demoMemberTwo.username,
          actor_email: demoMemberTwo.email,
          action: 'deposit',
          amount: 100.0,
          team_balance_after: 100.0,
          user_balance_after: 64.0,
          ref_id: 'demo-dep-503',
          note: '评测月度预算',
          created_at: at(-15 * DAY),
        },
      ],
      usage: [
        makeUsageRow(2, demoMemberTwo.id, team2Key1, 'deepseek-chat', -90 * 60_000, 0.0218),
      ],
    },
  ]

  function findState(teamId: number, includeDeleted = false): TeamState {
    const found = states.find(
      (s) => s.team.id === teamId && (includeDeleted || !s.team.deleted_at),
    )
    if (!found) throw new PreviewError(404, '本地演示团队不存在')
    return found
  }

  function myMember(state: TeamState): TeamMember | undefined {
    return state.members.find((m) => m.user_id === currentUser.id && m.status !== 'removed')
  }

  function requireMyMember(state: TeamState): TeamMember {
    const m = myMember(state)
    if (!m) throw new PreviewError(403, '当前用户不是该团队成员')
    return m
  }

  function requireAdminOrOwner(state: TeamState): TeamMember {
    const m = requireMyMember(state)
    if (m.role !== 'owner' && m.role !== 'admin') {
      throw new PreviewError(403, '需要团队管理员或拥有者权限')
    }
    return m
  }

  function toSummary(state: TeamState, member: TeamMember): TeamSummary {
    return {
      id: state.team.id,
      name: state.team.name,
      description: state.team.description,
      owner_user_id: state.team.owner_user_id,
      subsite_id: state.team.subsite_id,
      status: state.team.status,
      my_role: member.role,
      my_status: member.status,
      my_quota_limit: member.quota_limit ?? 0,
      my_quota_used: member.quota_used ?? 0,
      member_count: state.members.filter((m) => m.status !== 'removed').length,
      allow_member_key_creation: state.team.allow_member_key_creation,
      balance: state.team.balance,
      created_at: state.team.created_at,
      updated_at: state.team.updated_at,
    }
  }

  function toDetail(state: TeamState, member: TeamMember): TeamDetail {
    return {
      ...toSummary(state, member),
      max_members: state.team.max_members,
      max_api_keys: state.team.max_api_keys,
      frozen_balance: state.team.frozen_balance,
      daily_limit_usd: state.team.daily_limit_usd,
      daily_usage_usd: state.team.daily_usage_usd,
      daily_window_start: state.team.daily_window_start,
      monthly_limit_usd: state.team.monthly_limit_usd,
      monthly_usage_usd: state.team.monthly_usage_usd,
      monthly_window_start: state.team.monthly_window_start,
    }
  }

  function toAdminListItem(state: TeamState): TeamAdminListItem {
    const owner = state.members.find((m) => m.user_id === state.team.owner_user_id)
    return {
      ...clone(state.team),
      owner_username: owner?.username || currentUser.username,
      owner_email: owner?.email || currentUser.email,
      member_count: state.members.filter((m) => m.status !== 'removed').length,
      api_key_count: state.keys.length,
    }
  }

  function buildUsageSummary(state: TeamState, query: URLSearchParams): TeamUsageSummary {
    const startDate = query.get('start_date') || at(-30 * DAY).slice(0, 10)
    const endDate = query.get('end_date') || at(0).slice(0, 10)
    const rows = state.usage.filter((r) => {
      const day = r.created_at.slice(0, 10)
      return day >= startDate && day <= endDate
    })
    const members: TeamMemberUsageItem[] = state.members.map((m) => {
      const userRows = rows.filter((r) => r.user_id === m.user_id)
      return {
        user_id: m.user_id,
        username: m.username,
        email: m.email,
        role: m.role,
        status: m.status,
        requests: userRows.length,
        input_tokens: userRows.reduce((s, r) => s + r.input_tokens, 0),
        output_tokens: userRows.reduce((s, r) => s + r.output_tokens, 0),
        cache_tokens: userRows.reduce((s, r) => s + r.cache_creation_tokens + r.cache_read_tokens, 0),
        total_cost: userRows.reduce((s, r) => s + r.total_cost, 0),
        actual_cost: userRows.reduce((s, r) => s + r.actual_cost, 0),
      }
    })
    return {
      team_id: state.team.id,
      start_date: startDate,
      end_date: endDate,
      requests: rows.length,
      input_tokens: rows.reduce((s, r) => s + r.input_tokens, 0),
      output_tokens: rows.reduce((s, r) => s + r.output_tokens, 0),
      cache_tokens: rows.reduce((s, r) => s + r.cache_creation_tokens + r.cache_read_tokens, 0),
      total_cost: rows.reduce((s, r) => s + r.total_cost, 0),
      actual_cost: rows.reduce((s, r) => s + r.actual_cost, 0),
      members,
    }
  }

  function filterTeamUsageRows(state: TeamState, query: URLSearchParams): TeamUsageLog[] {
    const userId = Number(query.get('user_id') || 0)
    const model = (query.get('model') || '').trim().toLowerCase()
    const start = query.get('start_date') || ''
    const end = query.get('end_date') || ''
    return state.usage.filter((r) => {
      if (userId && r.user_id !== userId) return false
      if (model && !r.model.toLowerCase().includes(model)) return false
      const day = r.created_at.slice(0, 10)
      if (start && day < start) return false
      if (end && day > end) return false
      return true
    })
  }

  function acceptInvitation(state: TeamState, invite: TeamInvitation): TeamMember {
    if (invite.status !== 'pending') {
      throw new PreviewError(400, '邀请已失效或已处理')
    }
    const existing = state.members.find((m) => m.user_id === currentUser.id)
    if (existing && existing.status !== 'removed') {
      throw new PreviewError(409, '您已是该团队成员')
    }
    const nowIso = new Date().toISOString()
    invite.used_count += 1
    if (invite.invite_type === 'direct' || invite.used_count >= invite.max_uses) {
      invite.status = 'accepted'
      invite.accepted_by = currentUser.id
      invite.accepted_at = nowIso
    }
    invite.updated_at = nowIso
    const member: TeamMember = existing
      ? Object.assign(existing, {
          role: invite.role,
          status: 'active' as TeamMemberStatus,
          joined_at: nowIso,
          updated_at: nowIso,
        })
      : {
          id: ++nextMemberId,
          team_id: state.team.id,
          user_id: currentUser.id,
          email: currentUser.email,
          username: currentUser.username,
          role: invite.role,
          status: 'active',
          quota_limit: 0,
          quota_used: 0,
          invited_by: invite.inviter_user_id,
          joined_at: nowIso,
          created_at: nowIso,
          updated_at: nowIso,
        }
    if (!existing) state.members.push(member)
    return clone(member)
  }

  function handle(
    method: string,
    path: string,
    query: URLSearchParams,
    body: Record<string, unknown>,
  ): unknown | undefined {
    // ==================== User Teams API ====================
    if (path === '/api/v1/teams' && method === 'GET') {
      const items = states
        .filter((s) => !s.team.deleted_at)
        .map((s) => {
          const m = myMember(s)
          return m ? toSummary(s, m) : null
        })
        .filter((item): item is TeamSummary => item !== null)
      return clone(items)
    }

    if (path === '/api/v1/teams' && method === 'POST') {
      const name = typeof body.name === 'string' ? body.name.trim() : ''
      if (!name) throw new PreviewError(400, '请输入团队名称')
      const nowIso = new Date().toISOString()
      const id = nextTeamId++
      const team: Team = {
        id,
        name,
        description: typeof body.description === 'string' ? body.description.trim() : '',
        owner_user_id: currentUser.id,
        subsite_id: null,
        status: 'active',
        balance: 0,
        frozen_balance: 0,
        max_members: Number(body.max_members) > 0 ? Number(body.max_members) : 20,
        max_api_keys: Number(body.max_api_keys) > 0 ? Number(body.max_api_keys) : 50,
        allow_member_key_creation: body.allow_member_key_creation !== false,
        daily_limit_usd: body.daily_limit_usd != null ? Number(body.daily_limit_usd) : null,
        daily_usage_usd: 0,
        daily_window_start: nowIso,
        monthly_limit_usd: body.monthly_limit_usd != null ? Number(body.monthly_limit_usd) : null,
        monthly_usage_usd: 0,
        monthly_window_start: nowIso,
        created_at: nowIso,
        updated_at: nowIso,
        deleted_at: null,
      }
      const ownerMember: TeamMember = {
        id: ++nextMemberId,
        team_id: id,
        user_id: currentUser.id,
        email: currentUser.email,
        username: currentUser.username,
        role: 'owner',
        status: 'active',
        quota_limit: 0,
        quota_used: 0,
        invited_by: null,
        joined_at: nowIso,
        created_at: nowIso,
        updated_at: nowIso,
      }
      const createdState: TeamState = {
        team,
        members: [ownerMember],
        invitations: [],
        keys: [],
        ledger: [],
        usage: [],
      }
      states.unshift(createdState)
      return clone(toDetail(createdState, ownerMember))
    }

    if (path === '/api/v1/teams/invitations/mine' && method === 'GET') {
      const mine = states
        .filter((s) => !s.team.deleted_at)
        .flatMap((s) => s.invitations)
        .filter(
          (inv) =>
            inv.status === 'pending' &&
            (inv.invitee_user_id === currentUser.id ||
              (inv.invitee_email && inv.invitee_email.toLowerCase() === currentUser.email.toLowerCase())),
        )
      return clone(mine)
    }

    if (path === '/api/v1/teams/invitations/preview' && method === 'GET') {
      const token = (query.get('token') || '').trim()
      const ref = inviteTokens.get(token)
      if (!ref) {
        const invalid: TeamInvitationPreview = {
          team_id: 0,
          team_name: '',
          team_description: '',
          team_status: 'disabled',
          role: 'member',
          invite_type: 'link',
          inviter_name: '',
          expires_at: at(0),
          valid: false,
          invalid_reason: 'not_found',
        }
        return invalid
      }
      const state = findState(ref.teamId)
      const invite = state.invitations.find((i) => i.id === ref.inviteId)
      const alreadyMember = Boolean(myMember(state))
      const valid = Boolean(invite && invite.status === 'pending' && state.team.status === 'active')
      const preview: TeamInvitationPreview = {
        team_id: state.team.id,
        team_name: state.team.name,
        team_description: state.team.description,
        team_status: state.team.status,
        role: invite?.role ?? 'member',
        invite_type: invite?.invite_type ?? 'link',
        inviter_name: invite?.inviter_name || currentUser.username,
        expires_at: invite?.expires_at || at(DAY),
        valid,
        invalid_reason: valid ? undefined : invite?.status || 'expired',
        already_member: alreadyMember,
      }
      return preview
    }

    if (path === '/api/v1/teams/invitations/accept' && method === 'POST') {
      const token = typeof body.token === 'string' ? body.token.trim() : ''
      const ref = inviteTokens.get(token)
      if (!ref) throw new PreviewError(404, '邀请令牌无效或已过期')
      const state = findState(ref.teamId)
      const invite = state.invitations.find((i) => i.id === ref.inviteId)
      if (!invite) throw new PreviewError(404, '邀请不存在')
      return acceptInvitation(state, invite)
    }

    const inviteAction = path.match(/^\/api\/v1\/teams\/invitations\/(\d+)\/(accept|decline)$/)
    if (inviteAction && method === 'POST') {
      const inviteId = Number(inviteAction[1])
      for (const state of states) {
        const invite = state.invitations.find((i) => i.id === inviteId)
        if (!invite) continue
        if (inviteAction[2] === 'accept') {
          return acceptInvitation(state, invite)
        }
        invite.status = 'declined'
        invite.updated_at = new Date().toISOString()
        return { message: 'declined' }
      }
      throw new PreviewError(404, '邀请不存在')
    }

    const teamRoot = path.match(/^\/api\/v1\/teams\/(\d+)$/)
    if (teamRoot) {
      const state = findState(Number(teamRoot[1]))
      if (method === 'GET') {
        const m = requireMyMember(state)
        return clone(toDetail(state, m))
      }
      if (method === 'PATCH') {
        const m = requireAdminOrOwner(state)
        if (typeof body.name === 'string') {
          const trimmed = body.name.trim()
          if (!trimmed) throw new PreviewError(400, '团队名称不能为空')
          state.team.name = trimmed
        }
        if (typeof body.description === 'string') state.team.description = body.description.trim()
        if (body.max_members !== undefined) state.team.max_members = Number(body.max_members) || state.team.max_members
        if (body.max_api_keys !== undefined) state.team.max_api_keys = Number(body.max_api_keys) || state.team.max_api_keys
        if (body.allow_member_key_creation !== undefined) {
          state.team.allow_member_key_creation = Boolean(body.allow_member_key_creation)
        }
        if (body.clear_daily_limit) state.team.daily_limit_usd = null
        else if (body.daily_limit_usd !== undefined) {
          state.team.daily_limit_usd = body.daily_limit_usd === null ? null : Number(body.daily_limit_usd)
        }
        if (body.clear_monthly_limit) state.team.monthly_limit_usd = null
        else if (body.monthly_limit_usd !== undefined) {
          state.team.monthly_limit_usd = body.monthly_limit_usd === null ? null : Number(body.monthly_limit_usd)
        }
        state.team.updated_at = new Date().toISOString()
        void m
        return clone(state.team)
      }
      if (method === 'DELETE') {
        const m = requireMyMember(state)
        if (m.role !== 'owner') throw new PreviewError(403, '仅团队拥有者可解散团队')
        const refunded = state.team.balance
        currentUser.balance = Number((currentUser.balance + refunded).toFixed(4))
        state.team.balance = 0
        state.team.deleted_at = new Date().toISOString()
        const result: TeamDissolveResult = {
          team_id: state.team.id,
          owner_user_id: currentUser.id,
          refunded_amount: refunded,
          owner_balance: currentUser.balance,
        }
        return result
      }
    }

    const walletAction = path.match(/^\/api\/v1\/teams\/(\d+)\/wallet\/(deposit|withdraw|ledger)$/)
    if (walletAction) {
      const state = findState(Number(walletAction[1]))
      const op = walletAction[2]
      if (op === 'ledger' && method === 'GET') {
        requireMyMember(state)
        return paginate(clone(state.ledger), query)
      }
      if ((op === 'deposit' || op === 'withdraw') && method === 'POST') {
        const m = requireMyMember(state)
        if (op === 'withdraw' && m.role !== 'owner') {
          throw new PreviewError(403, '仅团队拥有者可从团队钱包转出')
        }
        const amount = Number(body.amount)
        if (!Number.isFinite(amount) || amount <= 0) {
          throw new PreviewError(400, '请输入大于 0 的有效金额')
        }
        if (op === 'deposit') {
          if (currentUser.balance < amount) throw new PreviewError(400, '个人可用余额不足')
          currentUser.balance = Number((currentUser.balance - amount).toFixed(4))
          state.team.balance = Number((state.team.balance + amount).toFixed(4))
        } else {
          if (state.team.balance < amount) throw new PreviewError(400, '团队可用余额不足')
          state.team.balance = Number((state.team.balance - amount).toFixed(4))
          currentUser.balance = Number((currentUser.balance + amount).toFixed(4))
        }
        const entry: TeamWalletLedgerEntry = {
          id: ++nextLedgerId,
          team_id: state.team.id,
          actor_user_id: currentUser.id,
          actor_username: currentUser.username,
          actor_email: currentUser.email,
          action: op,
          amount: op === 'deposit' ? amount : -amount,
          team_balance_after: state.team.balance,
          user_balance_after: currentUser.balance,
          ref_id: typeof body.ref_id === 'string' && body.ref_id ? body.ref_id : `demo-${op}-${nextLedgerId}`,
          note: typeof body.note === 'string' ? body.note : '',
          created_at: new Date().toISOString(),
        }
        state.ledger.unshift(entry)
        const transferResult: TeamWalletTransferResult = {
          ledger: clone(entry),
          team_balance: state.team.balance,
          user_balance: currentUser.balance,
        }
        return transferResult
      }
    }

    const membersPath = path.match(/^\/api\/v1\/teams\/(\d+)\/members$/)
    if (membersPath && method === 'GET') {
      const state = findState(Number(membersPath[1]))
      requireMyMember(state)
      return clone(state.members.filter((m) => m.status !== 'removed'))
    }

    const memberItemPath = path.match(/^\/api\/v1\/teams\/(\d+)\/members\/(\d+)$/)
    if (memberItemPath) {
      const state = findState(Number(memberItemPath[1]))
      requireAdminOrOwner(state)
      const target = state.members.find((m) => m.user_id === Number(memberItemPath[2]) && m.status !== 'removed')
      if (!target) throw new PreviewError(404, '团队成员不存在')
      if (method === 'PATCH') {
        if (target.role === 'owner') throw new PreviewError(400, '不能修改拥有者角色或状态')
        if (body.role === 'admin' || body.role === 'member') target.role = body.role as TeamRole
        if (body.status === 'active' || body.status === 'suspended') target.status = body.status as TeamMemberStatus
        if (body.quota_limit !== undefined) target.quota_limit = Math.max(0, Number(body.quota_limit) || 0)
        target.updated_at = new Date().toISOString()
        return clone(target)
      }
      if (method === 'DELETE') {
        if (target.role === 'owner') throw new PreviewError(400, '不能移除团队拥有者')
        target.status = 'removed'
        target.updated_at = new Date().toISOString()
        return { message: 'removed' }
      }
    }

    const memberResetQuota = path.match(/^\/api\/v1\/teams\/(\d+)\/members\/(\d+)\/reset-quota$/)
    if (memberResetQuota && method === 'POST') {
      const state = findState(Number(memberResetQuota[1]))
      requireAdminOrOwner(state)
      const target = state.members.find((m) => m.user_id === Number(memberResetQuota[2]) && m.status !== 'removed')
      if (!target) throw new PreviewError(404, '团队成员不存在')
      target.quota_used = 0
      target.updated_at = new Date().toISOString()
      return clone(target)
    }

    const leavePath = path.match(/^\/api\/v1\/teams\/(\d+)\/leave$/)
    if (leavePath && method === 'POST') {
      const state = findState(Number(leavePath[1]))
      const m = requireMyMember(state)
      if (m.role === 'owner') throw new PreviewError(400, '拥有者需先转让所有权或解散团队')
      m.status = 'removed'
      m.updated_at = new Date().toISOString()
      return { message: 'left' }
    }

    const transferPath = path.match(/^\/api\/v1\/teams\/(\d+)\/transfer-ownership$/)
    if (transferPath && method === 'POST') {
      const state = findState(Number(transferPath[1]))
      const m = requireMyMember(state)
      if (m.role !== 'owner') throw new PreviewError(403, '仅拥有者可转让所有权')
      const targetUserId = Number(body.target_user_id)
      const target = state.members.find((item) => item.user_id === targetUserId && item.status === 'active')
      if (!target) throw new PreviewError(404, '目标成员不存在或未激活')
      m.role = 'admin'
      target.role = 'owner'
      state.team.owner_user_id = target.user_id
      state.team.updated_at = new Date().toISOString()
      return clone(state.team)
    }

    const teamInvitesPath = path.match(/^\/api\/v1\/teams\/(\d+)\/invitations$/)
    if (teamInvitesPath) {
      const state = findState(Number(teamInvitesPath[1]))
      requireAdminOrOwner(state)
      if (method === 'GET') {
        return paginate(clone(state.invitations), query)
      }
      if (method === 'POST') {
        const inviteType = body.invite_type === 'direct' ? 'direct' : 'link'
        const email = typeof body.invitee_email === 'string' ? body.invitee_email.trim() : ''
        if (inviteType === 'direct' && !email) throw new PreviewError(400, '定向邀请需填写邮箱')
        const id = ++nextInviteId
        const token = `demo-team-inv-${id}`
        const hours = Math.max(1, Number(body.expires_in_hours) || 72)
        const invitation: TeamInvitation = {
          id,
          team_id: state.team.id,
          team_name: state.team.name,
          inviter_user_id: currentUser.id,
          inviter_name: currentUser.username,
          invitee_email: inviteType === 'direct' ? email : '',
          invite_type: inviteType,
          role: body.role === 'admin' ? 'admin' : 'member',
          token_prefix: token.slice(0, 12),
          max_uses: inviteType === 'direct' ? 1 : Math.max(1, Number(body.max_uses) || 5),
          used_count: 0,
          status: 'pending',
          expires_at: new Date(Date.now() + hours * 3600_000).toISOString(),
          created_at: new Date().toISOString(),
          updated_at: new Date().toISOString(),
        }
        state.invitations.unshift(invitation)
        inviteTokens.set(token, { teamId: state.team.id, inviteId: id })
        const created: TeamInvitationCreated = {
          invitation: clone(invitation),
          token,
        }
        return created
      }
    }

    const revokeInvitePath = path.match(/^\/api\/v1\/teams\/(\d+)\/invitations\/(\d+)$/)
    if (revokeInvitePath && method === 'DELETE') {
      const state = findState(Number(revokeInvitePath[1]))
      requireAdminOrOwner(state)
      const inv = state.invitations.find((i) => i.id === Number(revokeInvitePath[2]))
      if (!inv) throw new PreviewError(404, '邀请不存在')
      inv.status = 'revoked'
      inv.updated_at = new Date().toISOString()
      return { message: 'revoked' }
    }

    const teamUsageSummaryPath = path.match(/^\/api\/v1\/teams\/(\d+)\/usage\/summary$/)
    if (teamUsageSummaryPath && method === 'GET') {
      const state = findState(Number(teamUsageSummaryPath[1]))
      requireMyMember(state)
      return buildUsageSummary(state, query)
    }

    const teamUsageMembersPath = path.match(/^\/api\/v1\/teams\/(\d+)\/usage\/members$/)
    if (teamUsageMembersPath && method === 'GET') {
      const state = findState(Number(teamUsageMembersPath[1]))
      requireMyMember(state)
      return buildUsageSummary(state, query).members
    }

    const teamUsagePath = path.match(/^\/api\/v1\/teams\/(\d+)\/usage$/)
    if (teamUsagePath && method === 'GET') {
      const state = findState(Number(teamUsagePath[1]))
      requireMyMember(state)
      return paginate(clone(filterTeamUsageRows(state, query)), query)
    }

    const teamKeysPath = path.match(/^\/api\/v1\/teams\/(\d+)\/api-keys$/)
    if (teamKeysPath) {
      const state = findState(Number(teamKeysPath[1]))
      const member = requireMyMember(state)
      if (method === 'GET') {
        const search = (query.get('search') || '').trim().toLowerCase()
        const status = query.get('status') || ''
        const groupId = Number(query.get('group_id') || 0)
        const filtered = state.keys.filter((k) => {
          if (search && !`${k.name} ${k.key_masked}`.toLowerCase().includes(search)) return false
          if (status && k.status !== status) return false
          if (groupId && !(k.group_ids ?? [k.group_id]).includes(groupId)) return false
          return true
        })
        return paginate(clone(filtered), query)
      }
      if (method === 'POST') {
        if (member.role === 'member' && !state.team.allow_member_key_creation) {
          throw new PreviewError(403, '该团队仅允许管理员创建密钥')
        }
        const name = typeof body.name === 'string' ? body.name.trim() : ''
        if (!name) throw new PreviewError(400, '请输入密钥名称')
        const groupId = Number(body.group_id) || primaryGroup.id
        const group = groups.find((g) => g.id === groupId) ?? primaryGroup
        if (group.subscription_type === 'subscription') {
          throw new PreviewError(400, 'TEAM_SUBSCRIPTION_NOT_SUPPORTED')
        }
        const id = ++nextKeyId
        const created = makeMockTeamKey(id, state.team.id, currentUser.id, name, group, 0, true)
        if (body.quota !== undefined) created.quota = Math.max(0, Number(body.quota) || 0)
        if (body.concurrency_limit !== undefined) created.concurrency_limit = Math.max(0, Number(body.concurrency_limit) || 0)
        if (body.rate_limit_5h !== undefined) created.rate_limit_5h = Math.max(0, Number(body.rate_limit_5h) || 0)
        if (body.rate_limit_1d !== undefined) created.rate_limit_1d = Math.max(0, Number(body.rate_limit_1d) || 0)
        if (body.rate_limit_7d !== undefined) created.rate_limit_7d = Math.max(0, Number(body.rate_limit_7d) || 0)
        if (Array.isArray(body.ip_whitelist)) created.ip_whitelist = body.ip_whitelist.map(String)
        state.keys.unshift(created)
        const secret: TeamAPIKeySecret = {
          ...clone(created),
          key: `sub2_mock_team_key_${state.team.id}_${id}`,
        }
        return secret
      }
    }

    const teamKeyItemPath = path.match(/^\/api\/v1\/teams\/(\d+)\/api-keys\/(\d+)$/)
    if (teamKeyItemPath) {
      const state = findState(Number(teamKeyItemPath[1]))
      requireMyMember(state)
      const idx = state.keys.findIndex((k) => k.id === Number(teamKeyItemPath[2]))
      if (idx < 0) throw new PreviewError(404, '团队密钥不存在')
      const key = state.keys[idx]
      if (method === 'PUT') {
        if (typeof body.name === 'string' && body.name.trim()) key.name = body.name.trim()
        if (body.status === 'active' || body.status === 'inactive') key.status = body.status
        if (body.group_id !== undefined) {
          const group = groups.find((g) => g.id === Number(body.group_id))
          if (group) {
            if (group.subscription_type === 'subscription') {
              throw new PreviewError(400, 'TEAM_SUBSCRIPTION_NOT_SUPPORTED')
            }
            key.group_id = group.id
            key.group_ids = [group.id]
            key.group = group
          }
        }
        if (body.quota !== undefined) key.quota = Math.max(0, Number(body.quota) || 0)
        if (body.concurrency_limit !== undefined) key.concurrency_limit = Math.max(0, Number(body.concurrency_limit) || 0)
        if (body.rate_limit_5h !== undefined) key.rate_limit_5h = Math.max(0, Number(body.rate_limit_5h) || 0)
        if (body.rate_limit_1d !== undefined) key.rate_limit_1d = Math.max(0, Number(body.rate_limit_1d) || 0)
        if (body.rate_limit_7d !== undefined) key.rate_limit_7d = Math.max(0, Number(body.rate_limit_7d) || 0)
        if (Array.isArray(body.ip_whitelist)) key.ip_whitelist = body.ip_whitelist.map(String)
        key.updated_at = new Date().toISOString()
        const result: TeamAPIKeyUpdateResult = clone(key)
        if (body.regenerate_key) {
          const suffix = String(Math.floor(1000 + Math.random() * 8999))
          key.key_masked = `sub2_mock_****${suffix}`
          result.key_masked = key.key_masked
          result.key = `sub2_mock_team_key_rot_${key.id}_${suffix}`
        }
        return result
      }
      if (method === 'DELETE') {
        state.keys.splice(idx, 1)
        return { message: 'deleted' }
      }
    }

    // ==================== Admin Teams API ====================
    const adminUserTeamsPath = path.match(/^\/api\/v1\/admin\/users\/(\d+)\/teams$/)
    if (adminUserTeamsPath && method === 'GET') {
      const targetUserId = Number(adminUserTeamsPath[1])
      const items: UserTeamMembershipItem[] = states
        .filter((s) => !s.team.deleted_at)
        .flatMap((s) => {
          const m = s.members.find((member) => member.user_id === targetUserId && member.status !== 'removed')
          if (!m) return []
          return [{
            team_id: s.team.id,
            team_name: s.team.name,
            team_status: s.team.status,
            owner_user_id: s.team.owner_user_id,
            subsite_id: s.team.subsite_id,
            role: m.role,
            status: m.status,
            quota_limit: m.quota_limit ?? 0,
            quota_used: m.quota_used ?? 0,
            balance: s.team.balance,
            joined_at: m.joined_at,
            created_at: s.team.created_at,
          }]
        })
      return clone(items)
    }

    if (path === '/api/v1/admin/teams' && method === 'GET') {
      const search = (query.get('search') || '').trim().toLowerCase()
      const status = query.get('status') || ''
      const includeDeleted = query.get('include_deleted') === 'true'
      const subsiteId = Number(query.get('subsite_id') || 0)
      const ownerUserId = Number(query.get('owner_user_id') || 0)
      const items = states
        .filter((s) => {
          if (!includeDeleted && s.team.deleted_at) return false
          if (status && s.team.status !== status) return false
          if (subsiteId && s.team.subsite_id !== subsiteId) return false
          if (ownerUserId && s.team.owner_user_id !== ownerUserId) return false
          if (search) {
            const owner = s.members.find((m) => m.user_id === s.team.owner_user_id)
            const hay = `${s.team.id} ${s.team.name} ${s.team.description} ${owner?.username || ''} ${owner?.email || ''}`.toLowerCase()
            if (!hay.includes(search)) return false
          }
          return true
        })
        .map(toAdminListItem)
      return paginate(items, query)
    }

    const adminTeamRoot = path.match(/^\/api\/v1\/admin\/teams\/(\d+)$/)
    if (adminTeamRoot) {
      const state = findState(Number(adminTeamRoot[1]), true)
      if (method === 'GET') {
        const summary = toAdminListItem(state)
        const detail: TeamAdminDetail = {
          team: clone(state.team),
          owner_username: summary.owner_username,
          owner_email: summary.owner_email,
          member_count: summary.member_count,
          api_key_count: summary.api_key_count,
          members: clone(state.members.filter((m) => m.status !== 'removed')),
        }
        return detail
      }
      if (method === 'PUT') {
        if (typeof body.name === 'string' && body.name.trim()) state.team.name = body.name.trim()
        if (typeof body.description === 'string') state.team.description = body.description.trim()
        if (body.max_members !== undefined) state.team.max_members = Number(body.max_members) || state.team.max_members
        if (body.max_api_keys !== undefined) state.team.max_api_keys = Number(body.max_api_keys) || state.team.max_api_keys
        if (body.allow_member_key_creation !== undefined) {
          state.team.allow_member_key_creation = Boolean(body.allow_member_key_creation)
        }
        if (body.clear_daily_limit) state.team.daily_limit_usd = null
        else if (body.daily_limit_usd !== undefined) {
          state.team.daily_limit_usd = body.daily_limit_usd === null ? null : Number(body.daily_limit_usd)
        }
        if (body.clear_monthly_limit) state.team.monthly_limit_usd = null
        else if (body.monthly_limit_usd !== undefined) {
          state.team.monthly_limit_usd = body.monthly_limit_usd === null ? null : Number(body.monthly_limit_usd)
        }
        if (body.status === 'active' || body.status === 'disabled') state.team.status = body.status
        state.team.updated_at = new Date().toISOString()
        return clone(state.team)
      }
      if (method === 'DELETE') {
        const refunded = state.team.balance
        const owner = state.members.find((m) => m.user_id === state.team.owner_user_id)
        if (owner?.user_id === currentUser.id) {
          currentUser.balance = Number((currentUser.balance + refunded).toFixed(4))
        }
        state.team.balance = 0
        state.team.deleted_at = new Date().toISOString()
        const result: TeamDissolveResult = {
          team_id: state.team.id,
          owner_user_id: state.team.owner_user_id,
          refunded_amount: refunded,
          owner_balance: owner?.user_id === currentUser.id ? currentUser.balance : refunded,
        }
        return result
      }
    }

    const adminTeamStatus = path.match(/^\/api\/v1\/admin\/teams\/(\d+)\/status$/)
    if (adminTeamStatus && method === 'POST') {
      const state = findState(Number(adminTeamStatus[1]), true)
      state.team.status = body.status === 'disabled' ? 'disabled' : 'active'
      state.team.updated_at = new Date().toISOString()
      return clone(state.team)
    }

    const adminTeamBalance = path.match(/^\/api\/v1\/admin\/teams\/(\d+)\/balance$/)
    if (adminTeamBalance && method === 'POST') {
      const state = findState(Number(adminTeamBalance[1]))
      const amount = Number(body.amount)
      if (!Number.isFinite(amount) || amount === 0) {
        throw new PreviewError(400, '调整金额不能为 0')
      }
      if (state.team.balance + amount < 0) {
        throw new PreviewError(400, '扣减后团队余额不能小于 0')
      }
      state.team.balance = Number((state.team.balance + amount).toFixed(4))
      const entry: TeamWalletLedgerEntry = {
        id: ++nextLedgerId,
        team_id: state.team.id,
        actor_user_id: 1,
        actor_username: '本地预览管理员',
        actor_email: 'admin-preview@example.test',
        action: 'admin_adjust',
        amount,
        team_balance_after: state.team.balance,
        user_balance_after: null,
        ref_id: typeof body.ref_id === 'string' && body.ref_id ? body.ref_id : `admin-adj-${nextLedgerId}`,
        note: typeof body.note === 'string' ? body.note : '',
        created_at: new Date().toISOString(),
      }
      state.ledger.unshift(entry)
      const result: TeamWalletTransferResult = {
        ledger: clone(entry),
        team_balance: state.team.balance,
        user_balance: currentUser.balance,
      }
      return result
    }

    const adminTeamMembers = path.match(/^\/api\/v1\/admin\/teams\/(\d+)\/members$/)
    if (adminTeamMembers && method === 'GET') {
      const state = findState(Number(adminTeamMembers[1]), true)
      return clone(state.members.filter((m) => m.status !== 'removed'))
    }

    const adminTeamMemberDel = path.match(/^\/api\/v1\/admin\/teams\/(\d+)\/members\/(\d+)$/)
    if (adminTeamMemberDel && method === 'DELETE') {
      const state = findState(Number(adminTeamMemberDel[1]), true)
      const target = state.members.find((m) => m.user_id === Number(adminTeamMemberDel[2]) && m.status !== 'removed')
      if (!target) throw new PreviewError(404, '成员不存在')
      if (target.role === 'owner') throw new PreviewError(400, '不能移除团队拥有者')
      target.status = 'removed'
      target.updated_at = new Date().toISOString()
      return { removed: true }
    }

    const adminTeamUsageSummary = path.match(/^\/api\/v1\/admin\/teams\/(\d+)\/usage\/summary$/)
    if (adminTeamUsageSummary && method === 'GET') {
      const state = findState(Number(adminTeamUsageSummary[1]), true)
      return buildUsageSummary(state, query)
    }

    const adminTeamUsage = path.match(/^\/api\/v1\/admin\/teams\/(\d+)\/usage$/)
    if (adminTeamUsage && method === 'GET') {
      const state = findState(Number(adminTeamUsage[1]), true)
      const rows: AdminTeamUsageLog[] = filterTeamUsageRows(state, query).map((r) => ({
        ...r,
        account_stats_cost: r.total_cost,
        account_rate_multiplier: 1,
      }))
      return paginate(clone(rows), query)
    }

    const adminTeamLedger = path.match(/^\/api\/v1\/admin\/teams\/(\d+)\/ledger$/)
    if (adminTeamLedger && method === 'GET') {
      const state = findState(Number(adminTeamLedger[1]), true)
      return paginate(clone(state.ledger), query)
    }

    return undefined
  }

  function getTeamUsageLogs(teamId: number): TeamUsageLog[] {
    const found = states.find((s) => s.team.id === teamId && !s.team.deleted_at)
    return found ? clone(found.usage) : []
  }

  return {
    handle,
    getTeamUsageLogs,
  }
}
