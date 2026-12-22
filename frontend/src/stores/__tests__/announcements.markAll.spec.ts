import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { flushPromises } from '@vue/test-utils'
import { useAnnouncementStore } from '../announcements'
import type { UserAnnouncement } from '@/types'

const api = vi.hoisted(() => ({
  list: vi.fn(),
  summary: vi.fn(),
  popups: vi.fn(),
  getById: vi.fn(),
  markRead: vi.fn(),
  markAllRead: vi.fn(),
}))
vi.mock('@/api', () => ({ announcementsAPI: api, groupWatchAPI: undefined }))

const announcement = (id: number, readAt: string | null = null): UserAnnouncement => ({
  id,
  title: `Notice ${id}`,
  content: 'Content',
  notify_mode: 'silent',
  read_at: readAt,
  created_at: '2026-09-15T00:00:00Z',
  updated_at: '2026-09-15T00:00:00Z',
})

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason?: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

beforeEach(() => {
  setActivePinia(createPinia())
  vi.resetAllMocks()
  vi.spyOn(console, 'error').mockImplementation(() => {})
  api.markAllRead.mockResolvedValue({ message: 'ok' })
  api.markRead.mockResolvedValue({ message: 'ok' })
})
afterEach(() => {
  vi.restoreAllMocks()
})

describe('mark all announcements read (FECORE-04)', () => {
  it('calls backend POST /announcements/read-all once even when >20 unread announcements exist beyond the 20-item slice', async () => {
    const store = useAnnouncementStore()
    const items = Array.from({ length: 25 }, (_, i) => announcement(i + 1))
    api.list.mockResolvedValueOnce(items)
    api.summary.mockResolvedValueOnce({ total: 25, unread: 25 })

    await store.fetchSummary(true)
    await store.ensureList(true)
    expect(store.announcements).toHaveLength(20)
    expect(store.unreadCount).toBe(25)

    // Pre-populate a cached detail to ensure detailCache read_at stays in sync too
    store.detailCache[1] = announcement(1)

    await store.markAllAsRead()

    expect(api.markAllRead).toHaveBeenCalledTimes(1)
    expect(api.markRead).not.toHaveBeenCalled()
    expect(store.unreadCount).toBe(0)
    expect(store.announcements.every((item) => Boolean(item.read_at))).toBe(true)
    expect(store.detailCache[1].read_at).toBeTruthy()
    expect(store.loading).toBe(false)
  })

  it('still calls server markAllRead when unreadCount > 0 even if the 20 visible items are already read or list is unloaded', async () => {
    const store = useAnnouncementStore()
    store.announcements = [announcement(1, '2026-09-15T01:00:00Z')]
    store.unreadCount = 5 // e.g., older items #21..#25 are unread on server

    await store.markAllRead()

    expect(api.markAllRead).toHaveBeenCalledTimes(1)
    expect(store.unreadCount).toBe(0)

    // Calling again when unreadCount === 0 and no unread rows exist is a no-op
    await store.markAllRead()
    expect(api.markAllRead).toHaveBeenCalledTimes(1)
  })

  it('does NOT falsely zero unreadCount or mark rows read when server markAllRead fails', async () => {
    const store = useAnnouncementStore()
    store.announcements = [announcement(1), announcement(2)]
    store.unreadCount = 25
    const error = new Error('server unavailable')
    api.markAllRead.mockRejectedValueOnce(error)

    await expect(store.markAllAsRead()).rejects.toBe(error)

    expect(store.unreadCount).toBe(25)
    expect(store.announcements[0].read_at).toBeFalsy()
    expect(store.announcements[1].read_at).toBeFalsy()
    expect(store.loading).toBe(false)

    // Subsequent retry succeeds and clears unreadCount
    api.markAllRead.mockResolvedValueOnce({ message: 'ok' })
    await store.markAllAsRead()
    expect(store.unreadCount).toBe(0)
    expect(store.announcements[0].read_at).toBeTruthy()
    expect(store.announcements[1].read_at).toBeTruthy()
  })

  it('guards against reset() / tenant switch while markAllAsRead is in flight', async () => {
    const store = useAnnouncementStore()
    store.announcements = [announcement(1)]
    store.unreadCount = 10
    const pendingMarkAll = deferred<{ message: string }>()
    api.markAllRead.mockReturnValueOnce(pendingMarkAll.promise)

    const markAllPromise = store.markAllAsRead()
    expect(store.loading).toBe(true)

    // Simulate logout or tenant switch resetting the store and loading Tenant B's unread items
    store.reset()
    store.announcements = [announcement(901)]
    store.unreadCount = 3

    // Tenant A's in-flight markAllRead resolves late -> MUST NOT clear Tenant B's unreadCount
    pendingMarkAll.resolve({ message: 'ok' })
    await markAllPromise

    expect(store.unreadCount).toBe(3)
    expect(store.announcements[0].id).toBe(901)
    expect(store.announcements[0].read_at).toBeFalsy()
    expect(store.loading).toBe(false)
  })

  it('reconciles concurrent in-flight ensureList and invalidates stale in-flight fetchSummary', async () => {
    const store = useAnnouncementStore()
    store.unreadCount = 12

    const slowList = deferred<UserAnnouncement[]>()
    const slowSummary = deferred<{ total: number; unread: number }>()
    api.list.mockReturnValueOnce(slowList.promise)
    api.summary.mockReturnValueOnce(slowSummary.promise)

    const listPromise = store.ensureList(true)
    const summaryPromise = store.fetchSummary(true)

    await store.markAllAsRead()
    expect(store.unreadCount).toBe(0)

    // Stale summary & list responses from before markAllRead settle afterwards
    slowSummary.resolve({ total: 12, unread: 12 })
    slowList.resolve([announcement(1), announcement(2)])
    await Promise.all([listPromise, summaryPromise])

    expect(store.unreadCount).toBe(0)
    expect(store.announcements.every((item) => Boolean(item.read_at))).toBe(true)
  })

  it('keeps loading until markAllRead finishes and does not mark a newly arrived announcement', async () => {
    const store = useAnnouncementStore()
    store.announcements = [announcement(1)]
    store.unreadCount = 1
    const pendingMarkAll = deferred<{ message: string }>()
    api.markAllRead.mockReturnValueOnce(pendingMarkAll.promise)

    const result = store.markAllAsRead()
    await flushPromises()
    expect(store.loading).toBe(true)

    // A brand-new unread announcement arrives locally while markAllRead is in flight
    store.announcements.push(announcement(2))
    pendingMarkAll.resolve({ message: 'ok' })
    await result

    expect(store.loading).toBe(false)
    expect(store.announcements[0].read_at).toBeTruthy()
    expect(store.announcements[1].read_at).toBeFalsy()
    expect(store.unreadCount).toBe(1)
  })

  it('does not let an earlier markAllAsRead timestamp falsely mark future unread announcements during a later ensureList + markAsRead overlap', async () => {
    const store = useAnnouncementStore()
    store.announcements = [announcement(1)]
    store.unreadCount = 1

    // Earlier in the session, user marked all read
    await store.markAllAsRead()
    expect(store.unreadCount).toBe(0)

    // Later, a new list fetch starts while brand-new announcements #998 and #999 exist
    const laterList = deferred<UserAnnouncement[]>()
    api.list.mockReturnValueOnce(laterList.promise)
    const listPromise = store.ensureList(true)

    // User marks only #998 read while the later ensureList is in flight
    await store.markAsRead(998)

    laterList.resolve([
      announcement(1, '2026-09-15T01:00:00Z'),
      announcement(998, null),
      announcement(999, null),
    ])
    await listPromise

    const row1 = store.announcements.find((a) => a.id === 1)
    const row998 = store.announcements.find((a) => a.id === 998)
    const row999 = store.announcements.find((a) => a.id === 999)
    expect(row1?.read_at).toBeTruthy()
    expect(row998?.read_at).toBeTruthy()
    expect(row999?.read_at).toBeFalsy()
  })

  it('keeps loading true until markAllAsRead completes when a cold-start ensureList resolves first, and marks those cold-start items read with unreadCount 0', async () => {
    const store = useAnnouncementStore()
    store.unreadCount = 3
    store.announcements = []

    const coldList = deferred<UserAnnouncement[]>()
    const pendingMarkAll = deferred<{ message: string }>()
    api.list.mockReturnValueOnce(coldList.promise)
    api.markAllRead.mockReturnValueOnce(pendingMarkAll.promise)

    // Cold-start bell open starts ensureList(), user immediately clicks "Mark all read"
    const listPromise = store.ensureList(true)
    const markAllPromise = store.markAllAsRead()
    expect(store.loading).toBe(true)

    // Cold-start ensureList resolves BEFORE markAllRead completes
    coldList.resolve([announcement(1), announcement(2), announcement(3)])
    await listPromise

    // loading must stay true while markAllAsRead is still in flight
    expect(store.loading).toBe(true)
    expect(store.announcements).toHaveLength(3)

    // markAllAsRead finishes: all cold-start items must be marked read and unreadCount becomes 0
    pendingMarkAll.resolve({ message: 'ok' })
    await markAllPromise

    expect(store.loading).toBe(false)
    expect(store.unreadCount).toBe(0)
    expect(store.announcements.every((item) => Boolean(item.read_at))).toBe(true)
  })
})
