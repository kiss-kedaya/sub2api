/**
 * Super-Admin Team Oversight API endpoints (`/api/v1/admin/teams*` & `/api/v1/admin/users/:id/teams`).
 * Every call routes through the shared `apiClient` for unified Step-Up 2FA handling.
 */

import { apiClient } from '../client'
import type { PaginatedResponse } from '@/types'
import type {
  AdminAdjustTeamBalanceRequest,
  AdminTeamUsageLog,
  Team,
  TeamAdminDetail,
  TeamAdminListFilters,
  TeamAdminListItem,
  TeamDissolveResult,
  TeamMember,
  TeamStatus,
  TeamUsageDateRangeParams,
  TeamUsageQueryParams,
  TeamUsageSummary,
  TeamWalletLedgerEntry,
  TeamWalletTransferResult,
  UpdateTeamRequest,
  UserTeamMembershipItem,
} from '@/types/teams'

export async function listTeams(
  params?: TeamAdminListFilters,
): Promise<PaginatedResponse<TeamAdminListItem>> {
  const { data } = await apiClient.get<PaginatedResponse<TeamAdminListItem>>('/admin/teams', { params })
  return data
}

export async function getTeamDetail(teamId: number): Promise<TeamAdminDetail> {
  const { data } = await apiClient.get<TeamAdminDetail>(`/admin/teams/${teamId}`)
  return data
}

export async function updateTeam(teamId: number, payload: UpdateTeamRequest): Promise<Team> {
  const { data } = await apiClient.put<Team>(`/admin/teams/${teamId}`, payload)
  return data
}

export async function setTeamStatus(teamId: number, status: TeamStatus): Promise<Team> {
  const { data } = await apiClient.post<Team>(`/admin/teams/${teamId}/status`, { status })
  return data
}

export async function adjustTeamBalance(
  teamId: number,
  payload: AdminAdjustTeamBalanceRequest,
): Promise<TeamWalletTransferResult> {
  const { data } = await apiClient.post<TeamWalletTransferResult>(`/admin/teams/${teamId}/balance`, payload)
  return data
}

export async function listMembers(teamId: number): Promise<TeamMember[]> {
  const { data } = await apiClient.get<{ items?: TeamMember[] } | TeamMember[]>(`/admin/teams/${teamId}/members`)
  if (Array.isArray(data)) return data
  return Array.isArray(data?.items) ? data.items : []
}

export async function removeMember(teamId: number, userId: number): Promise<{ removed: boolean }> {
  const { data } = await apiClient.delete<{ removed: boolean }>(`/admin/teams/${teamId}/members/${userId}`)
  return data
}

export async function listUsage(
  teamId: number,
  params?: TeamUsageQueryParams,
): Promise<PaginatedResponse<AdminTeamUsageLog>> {
  const { data } = await apiClient.get<PaginatedResponse<AdminTeamUsageLog>>(`/admin/teams/${teamId}/usage`, {
    params,
  })
  return data
}

export async function getUsageSummary(
  teamId: number,
  params?: TeamUsageDateRangeParams,
): Promise<TeamUsageSummary> {
  const { data } = await apiClient.get<TeamUsageSummary>(`/admin/teams/${teamId}/usage/summary`, {
    params,
  })
  return data
}

export async function listLedger(
  teamId: number,
  params?: { page?: number; page_size?: number },
): Promise<PaginatedResponse<TeamWalletLedgerEntry>> {
  const { data } = await apiClient.get<PaginatedResponse<TeamWalletLedgerEntry>>(`/admin/teams/${teamId}/ledger`, {
    params,
  })
  return data
}

export async function dissolveTeam(teamId: number): Promise<TeamDissolveResult> {
  const { data } = await apiClient.delete<TeamDissolveResult>(`/admin/teams/${teamId}`)
  return data
}

export async function listUserTeams(userId: number): Promise<UserTeamMembershipItem[]> {
  const { data } = await apiClient.get<{ items?: UserTeamMembershipItem[] } | UserTeamMembershipItem[]>(
    `/admin/users/${userId}/teams`,
  )
  if (Array.isArray(data)) return data
  return Array.isArray(data?.items) ? data.items : []
}

export const adminTeamsAPI = {
  list: listTeams,
  getById: getTeamDetail,
  update: updateTeam,
  setStatus: setTeamStatus,
  adjustBalance: adjustTeamBalance,
  listMembers,
  removeMember,
  listUsage,
  getUsageSummary,
  listLedger,
  dissolve: dissolveTeam,
  listUserTeams,
}

export default adminTeamsAPI
