import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  batchUpdateAnnouncements,
  duplicateSelfOperatedAccount,
  duplicateSelfOperatedGroup,
  getOverview,
  searchUsageApiKeys,
  searchUsageUsers,
  type BatchSubsiteAnnouncementsRequest,
  type SubsiteBatchItemResult,
} from '../subsiteAdmin'

const { getMock, postMock } = vi.hoisted(() => ({
  getMock: vi.fn(),
  postMock: vi.fn(),
}))

vi.mock('../client', () => ({
  apiClient: {
    get: getMock,
    post: postMock,
  },
}))

describe('subsiteAdmin M1 API contracts', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    sessionStorage.clear()
  })

  it('sends q param on searchUsageUsers and searchUsageApiKeys', async () => {
    getMock.mockResolvedValueOnce({
      data: [{ id: 101, email: 'alice@example.test', deleted: false }],
    })
    const users = await searchUsageUsers('alice')
    expect(getMock).toHaveBeenCalledWith('/subsite-admin/usage/users', {
      params: { q: 'alice' },
    })
    expect(users).toHaveLength(1)

    getMock.mockResolvedValueOnce({
      data: [{ id: 401, name: 'prod-key', user_id: 101 }],
    })
    const keys = await searchUsageApiKeys(101, 'prod')
    expect(getMock).toHaveBeenCalledWith('/subsite-admin/usage/api-keys', {
      params: { user_id: 101, q: 'prod' },
    })
    expect(keys).toHaveLength(1)

    getMock.mockResolvedValueOnce({ data: [] })
    await searchUsageUsers('')
    expect(getMock).toHaveBeenLastCalledWith('/subsite-admin/usage/users', {
      params: undefined,
    })
  })

  it('aligns SubsiteBatchItemResult.success and BatchSubsiteAnnouncementsRequest.status contracts', async () => {
    const itemResult: SubsiteBatchItemResult = { id: 1, success: true }
    const payload: BatchSubsiteAnnouncementsRequest = {
      ids: [1],
      action: 'status',
      status: 'archived',
    }
    postMock.mockResolvedValueOnce({
      data: {
        total: 1,
        success_count: 1,
        failed_count: 0,
        success_ids: [1],
        failed_ids: [],
        results: [itemResult],
      },
    })

    const res = await batchUpdateAnnouncements(payload)
    expect(postMock).toHaveBeenCalledWith('/subsite-admin/announcements/batch', payload)
    expect(res.results?.[0]?.success).toBe(true)
  })

  it('transmits and deduplicates Idempotency-Key on duplicate endpoints across retries', async () => {
    postMock.mockRejectedValueOnce(new Error('timeout'))
    await expect(duplicateSelfOperatedAccount(91)).rejects.toThrow('timeout')
    const firstKey = (postMock.mock.calls[0]?.[2] as { headers?: Record<string, string> })?.headers?.[
      'Idempotency-Key'
    ]
    expect(firstKey).toBeTruthy()

    postMock.mockResolvedValueOnce({ data: { id: 92, name: 'Copy' } })
    await duplicateSelfOperatedAccount(91)
    const retryKey = (postMock.mock.calls[1]?.[2] as { headers?: Record<string, string> })?.headers?.[
      'Idempotency-Key'
    ]
    expect(retryKey).toBe(firstKey)

    postMock.mockResolvedValueOnce({ data: { id: 82, name: 'Group Copy' } })
    await duplicateSelfOperatedGroup(81)
    const groupKey = (postMock.mock.calls[2]?.[2] as { headers?: Record<string, string> })?.headers?.[
      'Idempotency-Key'
    ]
    expect(groupKey).toContain('self-operated-group-duplicate-81-')
  })

  it('defaults getOverview timezone to browser IANA timezone, supports override, and omits blank timezone', async () => {
    const resolvedTz = Intl.DateTimeFormat().resolvedOptions().timeZone?.trim()
    getMock.mockResolvedValueOnce({ data: { subsite: { id: 1 } } })
    await getOverview()
    expect(getMock).toHaveBeenLastCalledWith('/subsite-admin/overview', {
      params: resolvedTz ? { timezone: resolvedTz } : undefined,
      silentStepUp: undefined,
    })

    getMock.mockResolvedValueOnce({ data: { subsite: { id: 1 } } })
    await getOverview({ silentStepUp: true, timezone: 'America/New_York' })
    expect(getMock).toHaveBeenLastCalledWith('/subsite-admin/overview', {
      params: { timezone: 'America/New_York' },
      silentStepUp: true,
    })

    getMock.mockResolvedValueOnce({ data: { subsite: { id: 1 } } })
    await getOverview({ timezone: '   ' })
    expect(getMock).toHaveBeenLastCalledWith('/subsite-admin/overview', {
      params: undefined,
      silentStepUp: undefined,
    })
  })
})
