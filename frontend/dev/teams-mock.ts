import type { AdminUser, Group, User } from '../src/types'
import type {
  AdminTeamUsageLog, Team, TeamAPIKey, TeamAPIKeySecret, TeamAPIKeyUpdateResult,
  TeamAdminDetail, TeamAdminListItem, TeamDetail, TeamDissolveResult, TeamInvitation,
  TeamInvitationCreated, TeamInvitationPreview, TeamMember, TeamMemberStatus,
  TeamMemberUsageItem, TeamRole, TeamSummary, TeamUsageLog, TeamUsageSummary,
  TeamWalletLedgerEntry, TeamWalletTransferResult, UserTeamMembershipItem,
} from '../src/types/teams'
import {
  DAY_MS, HOUR_MS, MIN_MS, PreviewError, bodyTrim, clone, createClock, dateLabel, filterList,
  findIndexOr404, findOr404, matchesSearch, paginateClamped, queryLower, queryPositiveInt,
  queryTrim, roundNum,
} from './mock-kit'

interface TeamState {
  team: Team
  members: TeamMember[]
  invitations: TeamInvitation[]
  keys: TeamAPIKey[]
  ledger: TeamWalletLedgerEntry[]
  usage: TeamUsageLog[]
}

interface ActorLike {
  id: number
  username: string
  email: string
}

export function createTeamsMock(
  now: Date,
  currentUser: User,
  groups: Group[],
  adminUsers: AdminUser[],
) {
  const { at } = createClock(now)
  let nextTeamId = 3
  let nextMemberId = 204
  let nextInviteId = 302
  let nextKeyId = 403
  let nextLedgerId = 503
  let nextUsageId = 80000

  const standardGroups = groups.filter((g) => g.subscription_type !== 'subscription')
  const primaryGroup = standardGroups[0] ?? groups[0]
  const secondaryGroup = standardGroups[1] ?? groups[1] ?? primaryGroup

  const demoMemberTwo: ActorLike = adminUsers[1] ?? {
    id: 910002, username: '演示协作者', email: 'teammate-demo@example.test',
  }
  const demoMemberThree: ActorLike = adminUsers[2] ?? {
    id: 910003, username: '研发测试员', email: 'qa-demo@example.test',
  }
  const adminActor: ActorLike = { id: 1, username: '本地预览管理员', email: 'admin-preview@example.test' }

  const makeMember = (
    id: number, teamId: number, actor: ActorLike, role: TeamRole,
    joinedAt: string, updatedAt: string, overrides: Partial<TeamMember> = {},
  ): TeamMember => ({
    id, team_id: teamId, user_id: actor.id, email: actor.email, username: actor.username,
    role, status: 'active', quota_limit: 0, quota_used: 0, invited_by: null,
    joined_at: joinedAt, created_at: joinedAt, updated_at: updatedAt, ...overrides,
  })

  const makeLedger = (
    id: number, teamId: number, actor: ActorLike, action: TeamWalletLedgerEntry['action'],
    amount: number, teamAfter: number, userAfter: number | null, refId: string, note: string, createdAt: string,
  ): TeamWalletLedgerEntry => ({
    id, team_id: teamId, actor_user_id: actor.id, actor_username: actor.username,
    actor_email: actor.email, action, amount, team_balance_after: teamAfter,
    user_balance_after: userAfter, ref_id: refId, note, created_at: createdAt,
  })

  const makeInvite = (
    id: number, teamId: number, teamName: string, inviter: ActorLike,
    overrides: Partial<TeamInvitation>,
  ): TeamInvitation => ({
    id, team_id: teamId, team_name: teamName, inviter_user_id: inviter.id,
    inviter_name: inviter.username, invitee_user_id: null, invitee_email: '',
    invite_type: 'link', role: 'member', token_prefix: 'demo-inv', max_uses: 10,
    used_count: 0, status: 'pending', expires_at: at(5 * DAY_MS), accepted_by: null,
    accepted_at: null, created_at: at(-DAY_MS), updated_at: at(-DAY_MS), ...overrides,
  })

  const makeMockTeamKey = (
    id: number, teamId: number, userId: number, name: string, group: Group, offsetMs: number, fresh = false,
  ): TeamAPIKey => ({
    id, user_id: userId, team_id: teamId, key_prefix: 'sub2_mock_',
    key_masked: `sub2_mock_****${String(id).padStart(4, '0')}`, name,
    group_id: group.id, group_ids: [group.id], group, status: 'active',
    ip_whitelist: [], ip_blacklist: [], last_used_at: fresh ? null : at(offsetMs),
    last_used_ip: fresh ? null : '192.0.2.25', quota: fresh ? 0 : 50,
    quota_used: fresh ? 0 : 6.42, expires_at: null, created_at: fresh ? at(offsetMs) : at(-10 * DAY_MS),
    updated_at: at(offsetMs), current_concurrency: 0, rate_limit_5h: 0,
    rate_limit_1d: fresh ? 0 : 25, rate_limit_7d: 0, usage_5h: 0,
    usage_1d: fresh ? 0 : 2.15, usage_7d: fresh ? 0 : 6.42, window_5h_start: null,
    window_1d_start: fresh ? null : at(-4 * HOUR_MS), window_7d_start: fresh ? null : at(-3 * DAY_MS),
    reset_5h_at: null, reset_1d_at: fresh ? null : at(20 * HOUR_MS), reset_7d_at: fresh ? null : at(4 * DAY_MS),
  })

  const makeUsageRow = (
    teamId: number, userId: number, key: TeamAPIKey, model: string, offsetMs: number, cost: number,
  ): TeamUsageLog => {
    const id = nextUsageId++
    const seqHex = String(id).padStart(12, '0')
    return {
      id, user_id: userId, team_id: teamId, api_key_id: key.id, account_id: null,
      request_id: `client:team-${seqHex}`, response_request_id: `4276cee5-team-497a-9318-${seqHex}`,
      client_request_id: `564966d3-team-44d3-bc78-${seqHex}`, response_msg_id: null,
      model, inbound_endpoint: '/v1/responses', upstream_endpoint: null, group_id: key.group_id ?? 1,
      subscription_id: null, input_tokens: 3200, output_tokens: 640, cache_creation_tokens: 200,
      cache_read_tokens: 1200, cache_creation_5m_tokens: 200, cache_creation_1h_tokens: 0,
      input_cost: cost * 0.45, output_cost: cost * 0.45, cache_creation_cost: cost * 0.05,
      cache_read_cost: cost * 0.05, total_cost: cost, actual_cost: cost, rate_multiplier: 1,
      long_context_billing_applied: false, billing_type: 0, request_type: 'stream', stream: true,
      native_compaction_v2: false, duration_ms: 820, first_token_ms: 190, image_count: 0,
      image_size: null, image_input_size: null, image_output_size: null, image_size_source: null,
      image_size_breakdown: null, image_input_tokens: 0, image_input_cost: 0, image_output_tokens: 0,
      image_output_cost: 0, user_agent: 'ConsolePreview/TeamsDemo', ip_address: '192.0.2.25',
      cache_ttl_overridden: false, billing_mode: 'token', created_at: at(offsetMs),
      api_key: key, group: key.group,
    }
  }

  const team1Key1 = makeMockTeamKey(401, 1, currentUser.id, '核心网关生产密钥', primaryGroup, -20 * MIN_MS)
  const team1Key2 = makeMockTeamKey(402, 1, demoMemberTwo.id, '研发联调密钥', secondaryGroup, -3 * HOUR_MS)
  const team2Key1 = makeMockTeamKey(403, 2, demoMemberTwo.id, '评测集专用密钥', primaryGroup, -2 * HOUR_MS)

  const inviteTokens = new Map<string, { teamId: number; inviteId: number }>([
    ['demo-invite-token-1', { teamId: 1, inviteId: 301 }],
    ['demo-invite-token-2', { teamId: 2, inviteId: 302 }],
  ])

  const seededLinkInvite = makeInvite(301, 1, 'Core Platform Team', currentUser, { used_count: 1 })
  const seededPendingDirectInvite = makeInvite(302, 2, 'Model Evaluation Lab', demoMemberTwo, {
    invitee_user_id: currentUser.id, invitee_email: currentUser.email, invite_type: 'direct',
    role: 'admin', token_prefix: 'lab-inv', max_uses: 1, expires_at: at(3 * DAY_MS),
    created_at: at(-6 * HOUR_MS), updated_at: at(-6 * HOUR_MS),
  })

  const states: TeamState[] = [
    {
      team: {
        id: 1, name: 'Core Platform Team', description: '核心研发与生产网关协作团队（本地演示数据）',
        owner_user_id: currentUser.id, subsite_id: null, status: 'active', balance: 245.5,
        frozen_balance: 12.0, max_members: 20, max_api_keys: 50, allow_member_key_creation: true,
        daily_limit_usd: 150, daily_usage_usd: 18.4, daily_window_start: at(-6 * HOUR_MS),
        monthly_limit_usd: 2000, monthly_usage_usd: 312.8, monthly_window_start: at(-14 * DAY_MS),
        created_at: at(-28 * DAY_MS), updated_at: at(-1800_000), deleted_at: null,
      },
      members: [
        makeMember(201, 1, currentUser, 'owner', at(-28 * DAY_MS), at(-1800_000), { quota_used: 14.2 }),
        makeMember(202, 1, demoMemberTwo, 'admin', at(-20 * DAY_MS), at(-HOUR_MS), { quota_limit: 120, quota_used: 42.6, invited_by: currentUser.id }),
        makeMember(203, 1, demoMemberThree, 'member', at(-10 * DAY_MS), at(-2 * HOUR_MS), { quota_limit: 40, quota_used: 8.75, invited_by: currentUser.id }),
      ],
      invitations: [seededLinkInvite],
      keys: [team1Key1, team1Key2],
      ledger: [
        makeLedger(501, 1, currentUser, 'deposit', 250.0, 250.0, 128.64, 'demo-dep-501', '初始化团队共享预算', at(-27 * DAY_MS)),
        makeLedger(502, 1, adminActor, 'admin_adjust', 50.0, 300.0, null, 'demo-adj-502', '演示活动赠送额度', at(-12 * DAY_MS)),
      ],
      usage: [
        makeUsageRow(1, currentUser.id, team1Key1, 'deepseek-chat', -30 * MIN_MS, 0.0425),
        makeUsageRow(1, demoMemberTwo.id, team1Key2, 'kimi-k2', -2 * HOUR_MS, 0.0312),
        makeUsageRow(1, currentUser.id, team1Key1, 'deepseek-reasoner', -26 * HOUR_MS, 0.0684),
        makeUsageRow(1, demoMemberThree.id, team1Key2, 'deepseek-chat', -3 * DAY_MS, 0.0291),
      ],
    },
    {
      team: {
        id: 2, name: 'Model Evaluation Lab', description: '模型质量基准对比与多渠道评测组（本地演示数据）',
        owner_user_id: demoMemberTwo.id, subsite_id: null, status: 'active', balance: 88.0,
        frozen_balance: 0, max_members: 10, max_api_keys: 20, allow_member_key_creation: false,
        daily_limit_usd: 50, daily_usage_usd: 6.1, daily_window_start: at(-4 * HOUR_MS),
        monthly_limit_usd: 500, monthly_usage_usd: 84.3, monthly_window_start: at(-12 * DAY_MS),
        created_at: at(-15 * DAY_MS), updated_at: at(-HOUR_MS), deleted_at: null,
      },
      members: [
        makeMember(204, 2, demoMemberTwo, 'owner', at(-15 * DAY_MS), at(-HOUR_MS), { quota_used: 24.5 }),
      ],
      invitations: [seededPendingDirectInvite],
      keys: [team2Key1],
      ledger: [
        makeLedger(503, 2, demoMemberTwo, 'deposit', 100.0, 100.0, 64.0, 'demo-dep-503', '评测月度预算', at(-15 * DAY_MS)),
      ],
      usage: [
        makeUsageRow(2, demoMemberTwo.id, team2Key1, 'deepseek-chat', -90 * MIN_MS, 0.0218),
      ],
    },
  ]

  const findState = (teamId: number, includeDeleted = false): TeamState =>
    findOr404(states, (s) => s.team.id === teamId && (includeDeleted || !s.team.deleted_at), '本地演示团队不存在')

  const activeMembers = (state: TeamState) => state.members.filter((m) => m.status !== 'removed')

  const myMember = (state: TeamState) =>
    state.members.find((m) => m.user_id === currentUser.id && m.status !== 'removed')

  function requireMyMember(state: TeamState): TeamMember {
    const m = myMember(state)
    if (!m) throw new PreviewError(403, '当前用户不是该团队成员')
    return m
  }

  function requireAdminOrOwner(state: TeamState): TeamMember {
    const m = requireMyMember(state)
    if (m.role !== 'owner' && m.role !== 'admin') throw new PreviewError(403, '需要团队管理员或拥有者权限')
    return m
  }

  function toSummary(state: TeamState, member: TeamMember): TeamSummary {
    const { id, name, description, owner_user_id, subsite_id, status, allow_member_key_creation, balance, created_at, updated_at } = state.team
    return {
      id, name, description, owner_user_id, subsite_id, status, allow_member_key_creation, balance,
      created_at, updated_at, my_role: member.role, my_status: member.status,
      my_quota_limit: member.quota_limit ?? 0, my_quota_used: member.quota_used ?? 0,
      member_count: activeMembers(state).length,
    }
  }

  function toDetail(state: TeamState, member: TeamMember): TeamDetail {
    const { max_members, max_api_keys, frozen_balance, daily_limit_usd, daily_usage_usd, daily_window_start, monthly_limit_usd, monthly_usage_usd, monthly_window_start } = state.team
    return {
      ...toSummary(state, member),
      max_members, max_api_keys, frozen_balance, daily_limit_usd, daily_usage_usd,
      daily_window_start, monthly_limit_usd, monthly_usage_usd, monthly_window_start,
    }
  }

  function toAdminListItem(state: TeamState): TeamAdminListItem {
    const owner = state.members.find((m) => m.user_id === state.team.owner_user_id)
    return {
      ...clone(state.team),
      owner_username: owner?.username || currentUser.username,
      owner_email: owner?.email || currentUser.email,
      member_count: activeMembers(state).length,
      api_key_count: state.keys.length,
    }
  }

  function sumUsageMetrics(rows: TeamUsageLog[]) {
    return {
      requests: rows.length,
      input_tokens: rows.reduce((s, r) => s + r.input_tokens, 0),
      output_tokens: rows.reduce((s, r) => s + r.output_tokens, 0),
      cache_tokens: rows.reduce((s, r) => s + r.cache_creation_tokens + r.cache_read_tokens, 0),
      total_cost: rows.reduce((s, r) => s + r.total_cost, 0),
      actual_cost: rows.reduce((s, r) => s + r.actual_cost, 0),
    }
  }

  function timezoneOf(query: URLSearchParams): string {
    const timezone = query.get('timezone') || 'UTC'
    try { new Intl.DateTimeFormat('en', { timeZone: timezone }) } catch { throw new PreviewError(400, '无效的时区') }
    return timezone
  }

  function buildUsageSummary(state: TeamState, query: URLSearchParams): TeamUsageSummary {
    const timezone = timezoneOf(query)
    const startDate = query.get('start_date') || at(-30 * DAY_MS).slice(0, 10)
    const endDate = query.get('end_date') || at(0).slice(0, 10)
    const startBound = startDate.includes('T') ? startDate : `${startDate}T00:00:00`
    const endBound = endDate.includes('T') ? endDate : `${endDate}T23:59:59`
    const rows = state.usage.filter((r) => {
      const ts = dateLabel(r.created_at, timezone, false, true)
      return ts >= startBound && ts <= endBound
    })
    const members: TeamMemberUsageItem[] = state.members.map((m) => ({
      user_id: m.user_id, username: m.username, email: m.email, role: m.role, status: m.status,
      ...sumUsageMetrics(rows.filter((r) => r.user_id === m.user_id)),
    }))
    return { team_id: state.team.id, start_date: startDate, end_date: endDate, ...sumUsageMetrics(rows), members }
  }

  function filterTeamUsageRows(state: TeamState, query: URLSearchParams): TeamUsageLog[] {
    const timezone = timezoneOf(query)
    const userId = queryPositiveInt(query, 'user_id')
    const model = queryLower(query, 'model')
    const start = query.get('start_date') || ''
    const end = query.get('end_date') || ''
    const startBound = start ? (start.includes('T') ? start : `${start}T00:00:00`) : ''
    const endBound = end ? (end.includes('T') ? end : `${end}T23:59:59`) : ''
    return state.usage.filter((r) => {
      if (userId && r.user_id !== userId) return false
      if (model && !r.model.toLowerCase().includes(model)) return false
      const ts = dateLabel(r.created_at, timezone, false, true)
      return (!startBound || ts >= startBound) && (!endBound || ts <= endBound)
    })
  }

  function patchTeamFields(team: Team, body: Record<string, unknown>, opts: { strictName?: boolean; allowStatus?: boolean } = {}) {
    if (typeof body.name === 'string') {
      const trimmed = body.name.trim()
      if (opts.strictName && !trimmed) throw new PreviewError(400, '团队名称不能为空')
      if (trimmed) team.name = trimmed
    }
    if (typeof body.description === 'string') team.description = body.description.trim()
    if (body.max_members !== undefined) team.max_members = Number(body.max_members) || team.max_members
    if (body.max_api_keys !== undefined) team.max_api_keys = Number(body.max_api_keys) || team.max_api_keys
    if (body.allow_member_key_creation !== undefined) team.allow_member_key_creation = Boolean(body.allow_member_key_creation)
    if (body.clear_daily_limit) team.daily_limit_usd = null
    else if (body.daily_limit_usd !== undefined) team.daily_limit_usd = body.daily_limit_usd === null ? null : Number(body.daily_limit_usd)
    if (body.clear_monthly_limit) team.monthly_limit_usd = null
    else if (body.monthly_limit_usd !== undefined) team.monthly_limit_usd = body.monthly_limit_usd === null ? null : Number(body.monthly_limit_usd)
    if (opts.allowStatus && (body.status === 'active' || body.status === 'disabled')) team.status = body.status
    team.updated_at = new Date().toISOString()
  }

  function dissolveTeam(state: TeamState, creditCurrentUser: boolean): TeamDissolveResult {
    const refunded = state.team.balance
    if (creditCurrentUser) currentUser.balance = roundNum(currentUser.balance + refunded)
    state.team.balance = 0
    state.team.deleted_at = new Date().toISOString()
    return {
      team_id: state.team.id, owner_user_id: state.team.owner_user_id,
      refunded_amount: refunded, owner_balance: creditCurrentUser ? currentUser.balance : refunded,
    }
  }

  function applyKeyLimits(key: TeamAPIKey, body: Record<string, unknown>) {
    for (const field of ['quota', 'concurrency_limit', 'rate_limit_5h', 'rate_limit_1d', 'rate_limit_7d'] as const) {
      if (body[field] !== undefined) key[field] = Math.max(0, Number(body[field]) || 0)
    }
    if (Array.isArray(body.ip_whitelist)) key.ip_whitelist = body.ip_whitelist.map(String)
  }

  function acceptInvitation(state: TeamState, invite: TeamInvitation): TeamMember {
    if (invite.status !== 'pending') throw new PreviewError(400, '邀请已失效或已处理')
    const existing = state.members.find((m) => m.user_id === currentUser.id)
    if (existing && existing.status !== 'removed') throw new PreviewError(409, '您已是该团队成员')
    const nowIso = new Date().toISOString()
    invite.used_count += 1
    if (invite.invite_type === 'direct' || invite.used_count >= invite.max_uses) {
      invite.status = 'accepted'
      invite.accepted_by = currentUser.id
      invite.accepted_at = nowIso
    }
    invite.updated_at = nowIso
    const member = existing
      ? Object.assign(existing, { role: invite.role, status: 'active' as TeamMemberStatus, joined_at: nowIso, updated_at: nowIso })
      : makeMember(++nextMemberId, state.team.id, currentUser, invite.role, nowIso, nowIso, { invited_by: invite.inviter_user_id })
    if (!existing) state.members.push(member)
    return clone(member)
  }

  function handle(method: string, path: string, query: URLSearchParams, body: Record<string, unknown>): unknown | undefined {
    // ==================== User Teams API ====================
    if (path === '/api/v1/teams' && method === 'GET') {
      return clone(states.filter((s) => !s.team.deleted_at).flatMap((s) => {
        const m = myMember(s)
        return m ? [toSummary(s, m)] : []
      }))
    }

    if (path === '/api/v1/teams' && method === 'POST') {
      const name = bodyTrim(body, 'name')
      if (!name) throw new PreviewError(400, '请输入团队名称')
      const nowIso = new Date().toISOString()
      const id = nextTeamId++
      const team: Team = {
        id, name, description: bodyTrim(body, 'description'), owner_user_id: currentUser.id,
        subsite_id: null, status: 'active', balance: 0, frozen_balance: 0,
        max_members: Number(body.max_members) > 0 ? Number(body.max_members) : 20,
        max_api_keys: Number(body.max_api_keys) > 0 ? Number(body.max_api_keys) : 50,
        allow_member_key_creation: body.allow_member_key_creation !== false,
        daily_limit_usd: body.daily_limit_usd != null ? Number(body.daily_limit_usd) : null,
        daily_usage_usd: 0, daily_window_start: nowIso,
        monthly_limit_usd: body.monthly_limit_usd != null ? Number(body.monthly_limit_usd) : null,
        monthly_usage_usd: 0, monthly_window_start: nowIso, created_at: nowIso, updated_at: nowIso, deleted_at: null,
      }
      const ownerMember = makeMember(++nextMemberId, id, currentUser, 'owner', nowIso, nowIso)
      const createdState: TeamState = { team, members: [ownerMember], invitations: [], keys: [], ledger: [], usage: [] }
      states.unshift(createdState)
      return clone(toDetail(createdState, ownerMember))
    }

    if (path === '/api/v1/teams/invitations/mine' && method === 'GET') {
      const mine = states.filter((s) => !s.team.deleted_at).flatMap((s) => s.invitations).filter(
        (inv) => inv.status === 'pending' && (
          inv.invitee_user_id === currentUser.id ||
          (inv.invitee_email && inv.invitee_email.toLowerCase() === currentUser.email.toLowerCase())
        ),
      )
      return clone(mine)
    }

    if (path === '/api/v1/teams/invitations/preview' && method === 'GET') {
      const ref = inviteTokens.get(queryTrim(query, 'token'))
      if (!ref) {
        return {
          team_id: 0, team_name: '', team_description: '', team_status: 'disabled', role: 'member',
          invite_type: 'link', inviter_name: '', expires_at: at(0), valid: false, invalid_reason: 'not_found',
        } satisfies TeamInvitationPreview
      }
      const state = findState(ref.teamId)
      const invite = state.invitations.find((i) => i.id === ref.inviteId)
      const valid = Boolean(invite && invite.status === 'pending' && state.team.status === 'active')
      return {
        team_id: state.team.id, team_name: state.team.name, team_description: state.team.description,
        team_status: state.team.status, role: invite?.role ?? 'member', invite_type: invite?.invite_type ?? 'link',
        inviter_name: invite?.inviter_name || currentUser.username, expires_at: invite?.expires_at || at(DAY_MS),
        valid, invalid_reason: valid ? undefined : invite?.status || 'expired', already_member: Boolean(myMember(state)),
      } satisfies TeamInvitationPreview
    }

    if (path === '/api/v1/teams/invitations/accept' && method === 'POST') {
      const ref = inviteTokens.get(bodyTrim(body, 'token'))
      if (!ref) throw new PreviewError(404, '邀请令牌无效或已过期')
      const state = findState(ref.teamId)
      const invite = findOr404(state.invitations, (i) => i.id === ref.inviteId, '邀请不存在')
      return acceptInvitation(state, invite)
    }

    const inviteAction = path.match(/^\/api\/v1\/teams\/invitations\/(\d+)\/(accept|decline)$/)
    if (inviteAction && method === 'POST') {
      const inviteId = Number(inviteAction[1])
      for (const state of states) {
        const invite = state.invitations.find((i) => i.id === inviteId)
        if (!invite) continue
        if (inviteAction[2] === 'accept') return acceptInvitation(state, invite)
        invite.status = 'declined'
        invite.updated_at = new Date().toISOString()
        return { message: 'declined' }
      }
      throw new PreviewError(404, '邀请不存在')
    }

    const teamRoot = path.match(/^\/api\/v1\/teams\/(\d+)$/)
    if (teamRoot) {
      const state = findState(Number(teamRoot[1]))
      if (method === 'GET') return clone(toDetail(state, requireMyMember(state)))
      if (method === 'PATCH') {
        requireAdminOrOwner(state)
        patchTeamFields(state.team, body, { strictName: true })
        return clone(state.team)
      }
      if (method === 'DELETE') {
        if (requireMyMember(state).role !== 'owner') throw new PreviewError(403, '仅团队拥有者可解散团队')
        return dissolveTeam(state, true)
      }
    }

    const walletAction = path.match(/^\/api\/v1\/teams\/(\d+)\/wallet\/(deposit|withdraw|ledger)$/)
    if (walletAction) {
      const state = findState(Number(walletAction[1]))
      const op = walletAction[2]
      if (op === 'ledger' && method === 'GET') {
        requireMyMember(state)
        return paginateClamped(state.ledger, query, true)
      }
      if ((op === 'deposit' || op === 'withdraw') && method === 'POST') {
        const m = requireMyMember(state)
        if (op === 'withdraw' && m.role !== 'owner') throw new PreviewError(403, '仅团队拥有者可从团队钱包转出')
        const amount = Number(body.amount)
        if (!Number.isFinite(amount) || amount <= 0) throw new PreviewError(400, '请输入大于 0 的有效金额')
        if (op === 'deposit') {
          if (currentUser.balance < amount) throw new PreviewError(400, '个人可用余额不足')
          currentUser.balance = roundNum(currentUser.balance - amount)
          state.team.balance = roundNum(state.team.balance + amount)
        } else {
          if (state.team.balance < amount) throw new PreviewError(400, '团队可用余额不足')
          state.team.balance = roundNum(state.team.balance - amount)
          currentUser.balance = roundNum(currentUser.balance + amount)
        }
        const entry = makeLedger(
          ++nextLedgerId, state.team.id, currentUser, op, op === 'deposit' ? amount : -amount,
          state.team.balance, currentUser.balance,
          typeof body.ref_id === 'string' && body.ref_id ? body.ref_id : `demo-${op}-${nextLedgerId}`,
          typeof body.note === 'string' ? body.note : '', new Date().toISOString(),
        )
        state.ledger.unshift(entry)
        return { ledger: clone(entry), team_balance: state.team.balance, user_balance: currentUser.balance } satisfies TeamWalletTransferResult
      }
    }

    const membersPath = path.match(/^\/api\/v1\/teams\/(\d+)\/members$/)
    if (membersPath && method === 'GET') {
      const state = findState(Number(membersPath[1]))
      requireMyMember(state)
      return clone(activeMembers(state))
    }

    const memberItemPath = path.match(/^\/api\/v1\/teams\/(\d+)\/members\/(\d+)$/)
    if (memberItemPath) {
      const state = findState(Number(memberItemPath[1]))
      requireAdminOrOwner(state)
      const target = findOr404(state.members, (m) => m.user_id === Number(memberItemPath[2]) && m.status !== 'removed', '团队成员不存在')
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
      const target = findOr404(state.members, (m) => m.user_id === Number(memberResetQuota[2]) && m.status !== 'removed', '团队成员不存在')
      target.quota_used = 0
      target.updated_at = new Date().toISOString()
      return clone(target)
    }

    const leavePath = path.match(/^\/api\/v1\/teams\/(\d+)\/leave$/)
    if (leavePath && method === 'POST') {
      const m = requireMyMember(findState(Number(leavePath[1])))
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
      const target = findOr404(state.members, (item) => item.user_id === Number(body.target_user_id) && item.status === 'active', '目标成员不存在或未激活')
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
      if (method === 'GET') return paginateClamped(state.invitations, query, true)
      if (method === 'POST') {
        const inviteType = body.invite_type === 'direct' ? 'direct' : 'link'
        const email = bodyTrim(body, 'invitee_email')
        if (inviteType === 'direct' && !email) throw new PreviewError(400, '定向邀请需填写邮箱')
        const id = ++nextInviteId
        const token = `demo-team-inv-${id}`
        const hours = Math.max(1, Number(body.expires_in_hours) || 72)
        const nowIso = new Date().toISOString()
        const invitation = makeInvite(id, state.team.id, state.team.name, currentUser, {
          invitee_email: inviteType === 'direct' ? email : '', invite_type: inviteType,
          role: body.role === 'admin' ? 'admin' : 'member', token_prefix: token.slice(0, 12),
          max_uses: inviteType === 'direct' ? 1 : Math.max(1, Number(body.max_uses) || 5),
          expires_at: new Date(Date.now() + hours * HOUR_MS).toISOString(),
          created_at: nowIso, updated_at: nowIso,
        })
        state.invitations.unshift(invitation)
        inviteTokens.set(token, { teamId: state.team.id, inviteId: id })
        return { invitation: clone(invitation), token } satisfies TeamInvitationCreated
      }
    }

    const revokeInvitePath = path.match(/^\/api\/v1\/teams\/(\d+)\/invitations\/(\d+)$/)
    if (revokeInvitePath && method === 'DELETE') {
      const state = findState(Number(revokeInvitePath[1]))
      requireAdminOrOwner(state)
      const inv = findOr404(state.invitations, (i) => i.id === Number(revokeInvitePath[2]), '邀请不存在')
      inv.status = 'revoked'
      inv.updated_at = new Date().toISOString()
      return { message: 'revoked' }
    }

    const teamUsageSub = path.match(/^\/api\/v1\/teams\/(\d+)\/usage(?:\/(summary|members))?$/)
    if (teamUsageSub && method === 'GET') {
      const state = findState(Number(teamUsageSub[1]))
      requireMyMember(state)
      if (teamUsageSub[2] === 'summary') return buildUsageSummary(state, query)
      if (teamUsageSub[2] === 'members') return buildUsageSummary(state, query).members
      return paginateClamped(filterTeamUsageRows(state, query), query, true)
    }

    const teamKeysPath = path.match(/^\/api\/v1\/teams\/(\d+)\/api-keys$/)
    if (teamKeysPath) {
      const state = findState(Number(teamKeysPath[1]))
      const member = requireMyMember(state)
      if (method === 'GET') {
        const groupId = queryPositiveInt(query, 'group_id')
        const filtered = filterList(state.keys, query, {
          searchFields: (k) => [k.name, k.key_masked],
          exact: { status: (k) => k.status },
          extra: (k) => !groupId || (k.group_ids ?? [k.group_id]).includes(groupId),
        })
        return paginateClamped(filtered, query, true)
      }
      if (method === 'POST') {
        if (member.role === 'member' && !state.team.allow_member_key_creation) {
          throw new PreviewError(403, '该团队仅允许管理员创建密钥')
        }
        const name = bodyTrim(body, 'name')
        if (!name) throw new PreviewError(400, '请输入密钥名称')
        const group = groups.find((g) => g.id === (Number(body.group_id) || primaryGroup.id)) ?? primaryGroup
        if (group.subscription_type === 'subscription') throw new PreviewError(400, 'TEAM_SUBSCRIPTION_NOT_SUPPORTED')
        const id = ++nextKeyId
        const created = makeMockTeamKey(id, state.team.id, currentUser.id, name, group, 0, true)
        applyKeyLimits(created, body)
        state.keys.unshift(created)
        return { ...clone(created), key: `sub2_mock_team_key_${state.team.id}_${id}` } satisfies TeamAPIKeySecret
      }
    }

    const teamKeyItemPath = path.match(/^\/api\/v1\/teams\/(\d+)\/api-keys\/(\d+)$/)
    if (teamKeyItemPath) {
      const state = findState(Number(teamKeyItemPath[1]))
      requireMyMember(state)
      const idx = findIndexOr404(state.keys, (k) => k.id === Number(teamKeyItemPath[2]), '团队密钥不存在')
      const key = state.keys[idx]
      if (method === 'PUT') {
        const trimmedName = bodyTrim(body, 'name')
        if (trimmedName) key.name = trimmedName
        if (body.status === 'active' || body.status === 'inactive') key.status = body.status
        if (body.group_id !== undefined) {
          const group = groups.find((g) => g.id === Number(body.group_id))
          if (group) {
            if (group.subscription_type === 'subscription') throw new PreviewError(400, 'TEAM_SUBSCRIPTION_NOT_SUPPORTED')
            key.group_id = group.id
            key.group_ids = [group.id]
            key.group = group
          }
        }
        applyKeyLimits(key, body)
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
      const items: UserTeamMembershipItem[] = states.filter((s) => !s.team.deleted_at).flatMap((s) => {
        const m = s.members.find((member) => member.user_id === targetUserId && member.status !== 'removed')
        if (!m) return []
        return [{
          team_id: s.team.id, team_name: s.team.name, team_status: s.team.status,
          owner_user_id: s.team.owner_user_id, subsite_id: s.team.subsite_id, role: m.role,
          status: m.status, quota_limit: m.quota_limit ?? 0, quota_used: m.quota_used ?? 0,
          balance: s.team.balance, joined_at: m.joined_at, created_at: s.team.created_at,
        }]
      })
      return clone(items)
    }

    if (path === '/api/v1/admin/teams' && method === 'GET') {
      const search = queryLower(query, 'search')
      const status = query.get('status') || ''
      const includeDeleted = query.get('include_deleted') === 'true'
      const subsiteId = queryPositiveInt(query, 'subsite_id')
      const ownerUserId = queryPositiveInt(query, 'owner_user_id')
      const items = states
        .filter((s) => {
          if (!includeDeleted && s.team.deleted_at) return false
          if (status && s.team.status !== status) return false
          if (subsiteId && s.team.subsite_id !== subsiteId) return false
          if (ownerUserId && s.team.owner_user_id !== ownerUserId) return false
          if (search) {
            const owner = s.members.find((m) => m.user_id === s.team.owner_user_id)
            if (!matchesSearch(search, s.team.id, s.team.name, s.team.description, owner?.username, owner?.email)) return false
          }
          return true
        })
        .map(toAdminListItem)
      return paginateClamped(items, query)
    }

    const adminTeamRoot = path.match(/^\/api\/v1\/admin\/teams\/(\d+)$/)
    if (adminTeamRoot) {
      const state = findState(Number(adminTeamRoot[1]), true)
      if (method === 'GET') {
        const summary = toAdminListItem(state)
        return {
          team: clone(state.team), owner_username: summary.owner_username, owner_email: summary.owner_email,
          member_count: summary.member_count, api_key_count: summary.api_key_count,
          members: clone(activeMembers(state)),
        } satisfies TeamAdminDetail
      }
      if (method === 'PUT') {
        patchTeamFields(state.team, body, { allowStatus: true })
        return clone(state.team)
      }
      if (method === 'DELETE') {
        const owner = state.members.find((m) => m.user_id === state.team.owner_user_id)
        return dissolveTeam(state, owner?.user_id === currentUser.id)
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
      if (!Number.isFinite(amount) || amount === 0) throw new PreviewError(400, '调整金额不能为 0')
      if (state.team.balance + amount < 0) throw new PreviewError(400, '扣减后团队余额不能小于 0')
      state.team.balance = roundNum(state.team.balance + amount)
      const entry = makeLedger(
        ++nextLedgerId, state.team.id, adminActor, 'admin_adjust', amount, state.team.balance, null,
        typeof body.ref_id === 'string' && body.ref_id ? body.ref_id : `admin-adj-${nextLedgerId}`,
        typeof body.note === 'string' ? body.note : '', new Date().toISOString(),
      )
      state.ledger.unshift(entry)
      return { ledger: clone(entry), team_balance: state.team.balance, user_balance: currentUser.balance } satisfies TeamWalletTransferResult
    }

    const adminTeamSub = path.match(/^\/api\/v1\/admin\/teams\/(\d+)\/(members|usage\/summary|usage|ledger)$/)
    if (adminTeamSub && method === 'GET') {
      const state = findState(Number(adminTeamSub[1]), true)
      const sub = adminTeamSub[2]
      if (sub === 'members') return clone(activeMembers(state))
      if (sub === 'usage/summary') return buildUsageSummary(state, query)
      if (sub === 'ledger') return paginateClamped(state.ledger, query, true)
      const rows: AdminTeamUsageLog[] = filterTeamUsageRows(state, query).map((r) => ({
        ...r, account_stats_cost: r.total_cost, account_rate_multiplier: 1,
      }))
      return paginateClamped(rows, query, true)
    }

    const adminTeamMemberDel = path.match(/^\/api\/v1\/admin\/teams\/(\d+)\/members\/(\d+)$/)
    if (adminTeamMemberDel && method === 'DELETE') {
      const state = findState(Number(adminTeamMemberDel[1]), true)
      const target = findOr404(state.members, (m) => m.user_id === Number(adminTeamMemberDel[2]) && m.status !== 'removed', '成员不存在')
      if (target.role === 'owner') throw new PreviewError(400, '不能移除团队拥有者')
      target.status = 'removed'
      target.updated_at = new Date().toISOString()
      return { removed: true }
    }

    return undefined
  }

  function getTeamUsageLogs(teamId: number): TeamUsageLog[] {
    const found = states.find((s) => s.team.id === teamId && !s.team.deleted_at)
    return found ? clone(found.usage) : []
  }

  return { handle, getTeamUsageLogs }
}
