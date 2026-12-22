import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { announcementsAPI, groupWatchAPI } from '@/api'
import type { AnnouncementListItem } from '@/api/announcements'
import type { GroupWatchNotification } from '@/api/groupWatch'
import type { UserAnnouncement } from '@/types'

// The summary is a couple of counts, so it can be refreshed often; the timeline
// carries titles and excerpts and stays lazy until the bell is opened.
const SUMMARY_THROTTLE_MS = 60 * 1000
const LIST_THROTTLE_MS = 60 * 1000
const POPUP_THROTTLE_MS = 5 * 60 * 1000

const isAbortError = (error: unknown) => {
  if (!error || typeof error !== 'object') return false
  const { name, code } = error as { name?: string; code?: string }
  return name === 'AbortError' || code === 'ERR_CANCELED'
}

export const useAnnouncementStore = defineStore('announcements', () => {
  // Badge state (first paint)
  const unreadCount = ref(0)
  const totalCount = ref(0)
  const summaryLoaded = ref(false)
  const summaryLoading = ref(false)
  const summaryError = ref<string | null>(null)

  // Group-watch subscription notifications (merged into top-right header bell)
  const groupWatchUnreadCount = ref(0)
  const groupWatchTotalCount = ref(0)
  const groupWatchNotifications = ref<GroupWatchNotification[]>([])
  const groupWatchLoaded = ref(false)
  const groupWatchLoading = ref(false)
  const groupWatchError = ref<string | null>(null)
  const totalUnreadCount = computed(() => unreadCount.value + groupWatchUnreadCount.value)

  // Timeline (only fetched when the bell opens)
  const announcements = ref<AnnouncementListItem[]>([])
  const listLoaded = ref(false)
  const loading = ref(false)
  const listError = ref<string | null>(null)

  // Detail bodies, fetched per announcement and cached for the session
  const detailCache = ref<Record<number, UserAnnouncement>>({})
  const detailLoading = ref<Record<number, boolean>>({})
  const detailError = ref<Record<number, string | null>>({})

  // Popups
  const popupQueue = ref<UserAnnouncement[]>([])
  const currentPopup = ref<UserAnnouncement | null>(null)

  // Session-scoped dedup set — not reactive, used as a plain lookup only
  let shownPopupIds = new Set<number>()

  let storeGeneration = 0
  let summaryGeneration = 0
  let listGeneration = 0
  let detailGeneration = 0
  let popupsGeneration = 0
  let markAllGeneration = 0
  let listInflightCount = 0
  let markAllInflightCount = 0
  let activeMarkAllSubmissions: Array<{ sessionGen: number; listGenAtStart: number; ids: Set<number> }> = []
  let announcementMutationVersion = 0
  let announcementMarkAllVersion = 0
  let locallyReadAnnouncementIds = new Set<number>()
  let locallyMarkedAllAnnouncementsReadAt: string | null = null
  let groupWatchListGeneration = 0
  let groupWatchMutationVersion = 0
  let locallyReadGroupWatchIds = new Set<number>()
  let locallyMarkedAllReadAt: string | null = null
  let summaryLastFetch = 0
  let listLastFetch = 0
  let groupWatchLastFetch = 0
  let popupLastFetch = 0

  let summaryAbort: AbortController | null = null
  let listAbort: AbortController | null = null
  const detailAborts = new Map<number, AbortController>()
  const detailRequestGenerations = new Map<number, number>()
  let popupsAbort: AbortController | null = null
  let groupWatchAbort: AbortController | null = null
  let summaryInflight: Promise<void> | null = null
  let listInflight: Promise<void> | null = null
  let groupWatchInflight: Promise<void> | null = null
  let popupsInflight: Promise<void> | null = null

  /**
   * Counts only. Cheap enough to run on login, route changes and tab focus.
   * A failure keeps the previous count and surfaces `summaryError`; it never
   * writes a fake 0.
   */
  async function fetchSummary(force = false): Promise<void> {
    if (!force) {
      if (summaryInflight) return summaryInflight
      if (summaryLastFetch > 0 && Date.now() - summaryLastFetch < SUMMARY_THROTTLE_MS) return
    }

    const generation = ++summaryGeneration
    summaryLastFetch = Date.now()
    summaryAbort?.abort()
    const controller = new AbortController()
    summaryAbort = controller
    summaryLoading.value = true

    const request = (async () => {
      try {
        const [annResult, gwResult] = await Promise.allSettled([
          announcementsAPI.summary({ signal: controller.signal }),
          groupWatchAPI?.getNotificationSummary
            ? groupWatchAPI.getNotificationSummary({ signal: controller.signal })
            : Promise.resolve({ total: 0, unread: 0 }),
        ])
        if (generation !== summaryGeneration) return
        if (gwResult.status === 'fulfilled') {
          groupWatchTotalCount.value = gwResult.value.total
          groupWatchUnreadCount.value = gwResult.value.unread
        }
        if (annResult.status === 'rejected') {
          throw annResult.reason
        }
        totalCount.value = annResult.value.total
        unreadCount.value = annResult.value.unread
        summaryLoaded.value = true
        summaryError.value = null
      } catch (err: unknown) {
        if (generation !== summaryGeneration || isAbortError(err)) return
        // Allow an immediate retry, keep the last good count, and report the failure.
        summaryLastFetch = 0
        summaryError.value = err instanceof Error ? err.message : String(err)
        console.error('Failed to fetch announcement summary:', err)
      } finally {
        if (generation === summaryGeneration) summaryLoading.value = false
      }
    })()

    summaryInflight = request
    try {
      await request
    } finally {
      if (summaryInflight === request) summaryInflight = null
    }
  }

  /** Timeline for the bell. Called on open only (and throttled afterwards). */
  async function ensureList(force = false): Promise<void> {
    if (!force) {
      if (listInflight) return listInflight
      if (listLastFetch > 0 && Date.now() - listLastFetch < LIST_THROTTLE_MS) return
    }

    const sessionGen = storeGeneration
    const generation = ++listGeneration
    const mutationAtStart = announcementMutationVersion
    const markAllAtStart = announcementMarkAllVersion
    listLastFetch = Date.now()
    listAbort?.abort()
    const controller = new AbortController()
    listAbort = controller
    listInflightCount++
    loading.value = true

    const request = (async () => {
      try {
        const items = await announcementsAPI.list(false, { signal: controller.signal })
        if (generation !== listGeneration) return
        const reconciled = announcementMutationVersion === mutationAtStart
          ? items
          : items.map((item) => {
              if (item.read_at) return item
              if (announcementMarkAllVersion !== markAllAtStart && locallyMarkedAllAnnouncementsReadAt) {
                return { ...item, read_at: locallyMarkedAllAnnouncementsReadAt }
              }
              if (locallyReadAnnouncementIds.has(item.id)) {
                return { ...item, read_at: new Date().toISOString() }
              }
              return item
            })
        const sliced = reconciled.slice(0, 20)
        announcements.value = sliced
        // If a cold-start ensureList() that started BEFORE an in-flight markAllAsRead()
        // resolves right before markAllAsRead() completes, include those items in the
        // in-flight markAll submission so they are marked read instead of treated as new.
        for (const sub of activeMarkAllSubmissions) {
          if (sub.sessionGen === sessionGen && generation <= sub.listGenAtStart) {
            for (const item of sliced) {
              sub.ids.add(item.id)
            }
          }
        }
        listLoaded.value = true
        listError.value = null
      } catch (err: unknown) {
        if (generation !== listGeneration || isAbortError(err)) return
        listLastFetch = 0
        listError.value = err instanceof Error ? err.message : String(err)
        console.error('Failed to fetch announcements:', err)
      } finally {
        if (sessionGen === storeGeneration) {
          listInflightCount = Math.max(0, listInflightCount - 1)
          if (generation === listGeneration && listInflightCount === 0 && markAllInflightCount === 0) {
            loading.value = false
          }
        }
      }
    })()

    listInflight = request
    try {
      await request
    } finally {
      if (listInflight === request) listInflight = null
    }
  }

  /** Kept for callers that predate the split; behaves like ensureList. */
  const fetchAnnouncements = (force = false) => ensureList(force)

  /** Body for one announcement. Cached per session; errors surface, never blank. */
  async function fetchDetail(id: number, force = false): Promise<UserAnnouncement | null> {
    if (!id) return null
    const cached = detailCache.value[id]
    if (cached?.content && !force) return cached

    const generation = ++detailGeneration
    detailRequestGenerations.set(id, generation)
    detailAborts.get(id)?.abort()
    const controller = new AbortController()
    detailAborts.set(id, controller)
    detailLoading.value = { ...detailLoading.value, [id]: true }
    try {
      const data = await announcementsAPI.getById(id, { signal: controller.signal })
      if (detailRequestGenerations.get(id) !== generation) return null
      detailCache.value = { ...detailCache.value, [id]: data }
      detailError.value = { ...detailError.value, [id]: null }
      const row = announcements.value.find((item) => item.id === id)
      if (row) row.read_at = data.read_at
      return data
    } catch (err: unknown) {
      if (detailRequestGenerations.get(id) !== generation || isAbortError(err)) return null
      detailError.value = {
        ...detailError.value,
        [id]: err instanceof Error ? err.message : String(err)
      }
      console.error('Failed to fetch announcement detail:', err)
      return null
    } finally {
      if (detailAborts.get(id) === controller) detailAborts.delete(id)
      if (detailRequestGenerations.get(id) === generation) {
        detailLoading.value = { ...detailLoading.value, [id]: false }
      }
    }
  }

  function detailFor(id: number | null | undefined): UserAnnouncement | null {
    if (!id) return null
    return detailCache.value[id] ?? null
  }

  function isDetailLoading(id: number): boolean {
    return !!detailLoading.value[id]
  }

  function detailErrorFor(id: number | null | undefined): string | null {
    if (!id) return null
    return detailError.value[id] ?? null
  }

  /** Unread popup bootstrap. Bounded on the server and deduped per session. */
  async function fetchPopups(force = false): Promise<void> {
    if (!force) {
      if (popupsInflight) return popupsInflight
      if (popupLastFetch > 0 && Date.now() - popupLastFetch < POPUP_THROTTLE_MS) return
    }
    const generation = ++popupsGeneration
    popupLastFetch = Date.now()
    popupsAbort?.abort()
    const controller = new AbortController()
    popupsAbort = controller

    const request = (async () => {
      try {
        const items = await announcementsAPI.popups({ signal: controller.signal })
        if (generation !== popupsGeneration) return
        enqueueNewPopups(items)
      } catch (err: unknown) {
        if (generation !== popupsGeneration || isAbortError(err)) return
        popupLastFetch = 0
        console.error('Failed to fetch announcement popups:', err)
      } finally {
        if (popupsAbort === controller) popupsAbort = null
      }
    })()

    popupsInflight = request
    try {
      await request
    } finally {
      if (popupsInflight === request) popupsInflight = null
    }
  }

  function enqueueNewPopups(items: UserAnnouncement[]) {
    const next = items.filter((a) => !a.read_at && !shownPopupIds.has(a.id))
    if (next.length === 0) return

    for (const popup of next) {
      if (!popupQueue.value.some((queued) => queued.id === popup.id)) {
        popupQueue.value.push(popup)
      }
    }

    if (!currentPopup.value) {
      showNextPopup()
    }
  }

  function showNextPopup() {
    if (popupQueue.value.length === 0) {
      currentPopup.value = null
      return
    }
    currentPopup.value = popupQueue.value.shift()!
    shownPopupIds.add(currentPopup.value.id)
  }

  async function dismissPopup() {
    if (!currentPopup.value) return
    const id = currentPopup.value.id
    currentPopup.value = null

    // Mark as read (fire-and-forget, UI already updated)
    void markAsRead(id)

    if (popupQueue.value.length > 0) {
      setTimeout(() => showNextPopup(), 300)
    }
  }

  function applyReadLocally(id: number, readAt: string) {
    const row = announcements.value.find((item) => item.id === id)
    if (row && !row.read_at) {
      row.read_at = readAt
      unreadCount.value = Math.max(0, unreadCount.value - 1)
    }
    const cached = detailCache.value[id]
    if (cached && !cached.read_at) {
      detailCache.value = { ...detailCache.value, [id]: { ...cached, read_at: readAt } }
    }
  }

  async function markAsRead(id: number) {
    const sessionGen = storeGeneration
    try {
      await announcementsAPI.markRead(id)
      if (sessionGen !== storeGeneration) return
      announcementMutationVersion++
      locallyReadAnnouncementIds.add(id)
      applyReadLocally(id, new Date().toISOString())
    } catch (err: unknown) {
      if (sessionGen !== storeGeneration) return
      console.error('Failed to mark announcement as read:', err)
      throw err
    }
  }

  async function markAllAsRead() {
    const hasUnreadLoaded = announcements.value.some((a) => !a.read_at)
    if (unreadCount.value === 0 && !hasUnreadLoaded) {
      return
    }

    const sessionGen = storeGeneration
    const markGen = ++markAllGeneration
    const submittedIds = new Set(announcements.value.map((a) => a.id))
    const submittedDetailIds = new Set(Object.keys(detailCache.value).map(Number))
    const submission = {
      sessionGen,
      listGenAtStart: listGeneration,
      ids: submittedIds,
    }
    activeMarkAllSubmissions.push(submission)
    markAllInflightCount++

    try {
      loading.value = true
      await announcementsAPI.markAllRead()
      if (sessionGen !== storeGeneration) return

      const nowISO = new Date().toISOString()
      announcementMutationVersion++
      announcementMarkAllVersion++
      locallyMarkedAllAnnouncementsReadAt = nowISO

      // Invalidate any in-flight summary poll started before markAllRead finished
      // so a stale unread count cannot overwrite the freshly cleared badge.
      summaryGeneration++
      summaryAbort?.abort()
      summaryAbort = null
      summaryLoading.value = false
      summaryLastFetch = 0

      for (const item of announcements.value) {
        if (submittedIds.has(item.id) && !item.read_at) {
          item.read_at = nowISO
        }
      }
      const nextDetailCache = { ...detailCache.value }
      let detailChanged = false
      for (const id of submittedDetailIds) {
        const cached = nextDetailCache[id]
        if (cached && !cached.read_at) {
          nextDetailCache[id] = { ...cached, read_at: nowISO }
          detailChanged = true
        }
      }
      if (detailChanged) {
        detailCache.value = nextDetailCache
      }

      const newlyArrivedUnread = announcements.value.filter(
        (item) => !item.read_at && !submittedIds.has(item.id)
      ).length
      unreadCount.value = newlyArrivedUnread
    } catch (err: unknown) {
      if (sessionGen !== storeGeneration) return
      console.error('Failed to mark all as read:', err)
      throw err
    } finally {
      const subIdx = activeMarkAllSubmissions.indexOf(submission)
      if (subIdx !== -1) activeMarkAllSubmissions.splice(subIdx, 1)
      if (sessionGen === storeGeneration) {
        markAllInflightCount = Math.max(0, markAllInflightCount - 1)
        if (markGen === markAllGeneration && markAllInflightCount === 0 && listInflightCount === 0) {
          loading.value = false
        }
      }
    }
  }

  async function ensureGroupWatchList(force = false): Promise<void> {
    if (!force) {
      if (groupWatchInflight) return groupWatchInflight
      if (groupWatchLastFetch > 0 && Date.now() - groupWatchLastFetch < LIST_THROTTLE_MS) return
    }

    const generation = ++groupWatchListGeneration
    const mutationAtStart = groupWatchMutationVersion
    groupWatchLastFetch = Date.now()
    groupWatchAbort?.abort()
    const controller = new AbortController()
    groupWatchAbort = controller
    groupWatchLoading.value = true

    const request = (async () => {
      try {
        const items = groupWatchAPI?.listNotifications
          ? await groupWatchAPI.listNotifications(false, 30, { signal: controller.signal })
          : []
        if (generation !== groupWatchListGeneration) return
        // Reapply any local read mutations that completed while this fetch was in flight
        // so an older snapshot never reverts read rows back to unread.
        const reconciled = groupWatchMutationVersion === mutationAtStart
          ? items
          : items.map((item) => {
              if (item.read_at) return item
              if (locallyMarkedAllReadAt) return { ...item, read_at: locallyMarkedAllReadAt }
              if (locallyReadGroupWatchIds.has(item.id)) return { ...item, read_at: new Date().toISOString() }
              return item
            })
        groupWatchNotifications.value = reconciled
        // Keep global summary counts sourced from getNotificationSummary instead of
        // overwriting them with the 30-item capped list length.
        if (!summaryLoaded.value) {
          groupWatchTotalCount.value = Math.max(groupWatchTotalCount.value, reconciled.length)
          if (groupWatchUnreadCount.value === 0) {
            groupWatchUnreadCount.value = reconciled.filter((item) => !item.read_at).length
          }
        }
        groupWatchLoaded.value = true
        groupWatchError.value = null
      } catch (err: unknown) {
        if (generation !== groupWatchListGeneration || isAbortError(err)) return
        groupWatchLastFetch = 0
        groupWatchError.value = err instanceof Error ? err.message : String(err)
        console.error('Failed to fetch group watch notifications:', err)
      } finally {
        if (generation === groupWatchListGeneration) groupWatchLoading.value = false
      }
    })()

    groupWatchInflight = request
    try {
      await request
    } finally {
      if (groupWatchInflight === request) groupWatchInflight = null
    }
  }

  async function markGroupWatchRead(id: number): Promise<void> {
    await groupWatchAPI.markNotificationRead(id)
    groupWatchMutationVersion++
    locallyReadGroupWatchIds.add(id)
    const row = groupWatchNotifications.value.find((item) => item.id === id)
    if (row) {
      if (!row.read_at) {
        row.read_at = new Date().toISOString()
        groupWatchUnreadCount.value = Math.max(0, groupWatchUnreadCount.value - 1)
      }
    } else if (groupWatchUnreadCount.value > 0) {
      groupWatchUnreadCount.value = Math.max(0, groupWatchUnreadCount.value - 1)
    }
  }

  async function markAllGroupWatchRead(): Promise<void> {
    if (groupWatchUnreadCount.value === 0 && !groupWatchNotifications.value.some((n) => !n.read_at)) {
      return
    }
    try {
      groupWatchLoading.value = true
      await groupWatchAPI.markAllNotificationsRead()
      const nowISO = new Date().toISOString()
      groupWatchMutationVersion++
      locallyMarkedAllReadAt = nowISO
      for (const item of groupWatchNotifications.value) {
        if (!item.read_at) item.read_at = nowISO
      }
      groupWatchUnreadCount.value = 0
    } finally {
      groupWatchLoading.value = false
    }
  }

  function reset() {
    storeGeneration++
    summaryGeneration++
    listGeneration++
    detailGeneration++
    popupsGeneration++
    markAllGeneration++
    listInflightCount = 0
    markAllInflightCount = 0
    activeMarkAllSubmissions = []
    announcementMutationVersion++
    announcementMarkAllVersion = 0
    locallyReadAnnouncementIds = new Set<number>()
    locallyMarkedAllAnnouncementsReadAt = null
    groupWatchListGeneration++
    groupWatchMutationVersion++
    locallyReadGroupWatchIds = new Set<number>()
    locallyMarkedAllReadAt = null
    summaryAbort?.abort()
    listAbort?.abort()
    for (const controller of detailAborts.values()) controller.abort()
    detailAborts.clear()
    detailRequestGenerations.clear()
    popupsAbort?.abort()
    groupWatchAbort?.abort()
    summaryAbort = null
    listAbort = null
    popupsAbort = null
    groupWatchAbort = null
    summaryInflight = null
    listInflight = null
    groupWatchInflight = null
    popupsInflight = null

    unreadCount.value = 0
    totalCount.value = 0
    summaryLoaded.value = false
    summaryLoading.value = false
    summaryError.value = null
    summaryLastFetch = 0

    groupWatchUnreadCount.value = 0
    groupWatchTotalCount.value = 0
    groupWatchNotifications.value = []
    groupWatchLoaded.value = false
    groupWatchLoading.value = false
    groupWatchError.value = null
    groupWatchLastFetch = 0

    announcements.value = []
    listLoaded.value = false
    loading.value = false
    listError.value = null
    listLastFetch = 0

    detailCache.value = {}
    detailLoading.value = {}
    detailError.value = {}

    shownPopupIds = new Set()
    popupQueue.value = []
    currentPopup.value = null
    popupLastFetch = 0
  }

  return {
    // Badge state
    unreadCount,
    totalCount,
    totalUnreadCount,
    summaryLoaded,
    summaryLoading,
    summaryError,
    // Group watch notifications
    groupWatchUnreadCount,
    groupWatchTotalCount,
    groupWatchNotifications,
    groupWatchLoaded,
    groupWatchLoading,
    groupWatchError,
    // Timeline
    announcements,
    listLoaded,
    loading,
    listError,
    // Detail
    detailCache,
    detailFor,
    isDetailLoading,
    detailErrorFor,
    // Popups
    currentPopup,
    // Actions
    fetchSummary,
    ensureList,
    ensureGroupWatchList,
    fetchAnnouncements,
    fetchDetail,
    fetchPopups,
    dismissPopup,
    markAsRead,
    markAllAsRead,
    markAllRead: markAllAsRead,
    markGroupWatchRead,
    markAllGroupWatchRead,
    reset,
  }
})
