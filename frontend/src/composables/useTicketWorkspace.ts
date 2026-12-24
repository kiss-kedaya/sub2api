import { computed, onBeforeUnmount, onMounted, reactive, ref, watch, type Ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import { newClientID, ticketsAPI, type Ticket, type TicketDetail, type TicketFilters, type TicketStats, type TicketReply, type TicketUpdate, type CreateTicket } from '@/api/tickets'
import {
  TICKET_MIN_BALANCE_REQUIRED,
  extractApiErrorCode,
  extractApiErrorMetadata,
  extractI18nErrorMessage,
  parseTicketBalanceNumber
} from '@/utils/apiError'
import {
  TICKET_IMAGE_MAX_COUNT,
  clearPendingImages,
  createObjectURLSafe,
  hasErroredImages,
  hasUploadingImages,
  isTicketAbortError,
  readyAttachmentIDs,
  revokeObjectURLSafe,
  validateTicketImageFile,
  type PendingTicketImage
} from '@/components/tickets/ticketImages'

import {
  getViewCacheGeneration,
  isViewCacheGenerationCurrent,
} from '@/utils/viewCache'

export interface TicketListLoadedMeta {
  admin: boolean
  page: number
  page_size: number
  search: string
  status: string
  category: string
  priority: string
  cacheGen: number
  seq: number
}

export interface TicketWorkspaceOptions {
  getExtraListParams?: () => Record<string, string | number | undefined> | undefined
  getExtraStatsParams?: () => Record<string, string | number | undefined> | undefined
  matchesActiveScope?: (ticket: Ticket) => boolean
  isReadOnly?: () => boolean
}

export function useTicketWorkspace(admin: Ref<boolean>, options?: TicketWorkspaceOptions) {
  const route = useRoute()
  const router = useRouter()
  const { t } = useI18n()
  const app = useAppStore()
  const api = computed(() => ticketsAPI(admin.value))
  const base = computed(() => admin.value ? '/admin/tickets' : '/tickets')
  const selectedID = computed(() => {
    const id = Number(route.params.id)
    return Number.isSafeInteger(id) && id > 0 ? id : 0
  })
  const filters = reactive<TicketFilters>({
    page: 1,
    page_size: 20,
    search: '',
    status: '',
    category: '',
    priority: '',
    assigned_to: 'all',
  })
  const items = ref<Ticket[]>([])
  const total = ref(0)
  const pages = computed(() => Math.max(1, Math.ceil(total.value / filters.page_size)))
  const stats = ref<TicketStats>({ total: 0, open: 0, in_progress: 0, waiting_user: 0, resolved: 0, closed: 0, unread: 0 })
  const detail = ref<TicketDetail | null>(null)
  const loading = ref(true)
  const detailLoading = ref(false)
  const loadingOlder = ref(false)
  const refreshing = ref(false)
  const mutating = ref(false)
  const listError = ref('')
  const lastLoadedListMeta = ref<TicketListLoadedMeta | null>(null)
  const detailError = ref('')
  const syncFailed = ref(false)
  const revision = ref(0)
  const drafts = reactive<Record<string, string>>({})
  const draftImages = reactive<Record<string, PendingTicketImage[]>>({})
  const draftKey = computed(() => `${admin.value}:${selectedID.value}`)
  const draft = computed({ get: () => drafts[draftKey.value] || '', set: (value: string) => { drafts[draftKey.value] = value } })
  const draftAttachments = computed(() => draftImages[draftKey.value] || [])
  const uploadingImages = computed(() => hasUploadingImages(draftAttachments.value))
  const hasFailedImages = computed(() => hasErroredImages(draftAttachments.value))
  const canSend = computed(() => {
    if (mutating.value || uploadingImages.value || hasFailedImages.value) return false
    return draft.value.trim().length > 0 || readyAttachmentIDs(draftAttachments.value).length > 0
  })
  let active = true
  let listController: AbortController | null = null
  let detailController: AbortController | null = null
  let olderController: AbortController | null = null
  let listSequence = 0
  let detailSequence = 0
  let timelineVersion = 0
  let refreshSequence = 0
  let statsVersion = 0
  let pollTimer: ReturnType<typeof setTimeout> | undefined
  let searchTimer: ReturnType<typeof setTimeout> | undefined
  const replyAttempts = new Map<string, { content: string; status: TicketReply['status']; attachmentsKey: string; client_id: string }>()
  const uploadControllers = new Map<string, AbortController>()
  let readBusy = false
  const readCursors = new Map<string, number>()

  const errorMessage = (error: unknown) =>
    extractI18nErrorMessage(error, t, 'tickets.errors', t('tickets.failed'))

  function syncBalanceGateFromError(error: unknown, options?: { refresh?: boolean }): boolean {
    if (admin.value || extractApiErrorCode(error) !== TICKET_MIN_BALANCE_REQUIRED) return false
    const meta = extractApiErrorMetadata(error)
    const minBalance = parseTicketBalanceNumber(meta?.min_balance)
    const currentBalance = parseTicketBalanceNumber(meta?.current_balance)
    stats.value = {
      ...stats.value,
      can_create: false,
      balance_insufficient: true,
      ...(minBalance !== null && minBalance > 0 ? { min_create_balance: minBalance } : {}),
      ...(currentBalance !== null ? { current_balance: currentBalance } : {}),
    }
    if (options?.refresh !== false) {
      void loadList(true).catch(() => {})
    }
    return true
  }

  async function loadList(quiet = false) {
    const sequence = ++listSequence
    const requestAdmin = admin.value
    const requestCacheGen = getViewCacheGeneration()
    const extraListParams = requestAdmin ? options?.getExtraListParams?.() : undefined
    const extraStatsParams = requestAdmin ? options?.getExtraStatsParams?.() : undefined
    const requestFilters: TicketFilters = {
      ...filters,
      assigned_to: requestAdmin ? filters.assigned_to : undefined,
      ...(extraListParams || {}),
    }
    listController?.abort()
    const controller = new AbortController()
    listController = controller
    if (!quiet) loading.value = true
    try {
      const [list, counts] = await Promise.all([
        api.value.list(requestFilters, controller.signal),
        extraStatsParams ? api.value.stats(controller.signal, extraStatsParams) : api.value.stats(controller.signal),
      ])
      if (!active || sequence !== listSequence || !isViewCacheGenerationCurrent(requestCacheGen)) return
      const effectivePageSize = list.page_size > 0 ? list.page_size : requestFilters.page_size
      items.value = list.items
      total.value = list.total
      if (list.page_size > 0 && list.page_size !== filters.page_size) filters.page_size = list.page_size
      stats.value = counts
      statsVersion++
      listError.value = ''
      lastLoadedListMeta.value = {
        admin: requestAdmin,
        page: requestFilters.page,
        page_size: effectivePageSize,
        search: requestFilters.search ?? '',
        status: requestFilters.status ?? '',
        category: requestFilters.category ?? '',
        priority: requestFilters.priority ?? '',
        cacheGen: requestCacheGen,
        seq: sequence,
      }
      if (filters.page > pages.value) { filters.page = pages.value; void loadList(quiet) }
    } catch (error) {
      if (active && !controller.signal.aborted && sequence === listSequence && isViewCacheGenerationCurrent(requestCacheGen)) {
        listError.value = errorMessage(error)
        throw error
      }
    } finally {
      if (sequence === listSequence) loading.value = false
    }
  }

  function acceptDetail(next: TicketDetail, merge: boolean) {
    const current = detail.value
    if (
      merge &&
      current?.ticket.id === next.ticket.id &&
      next.has_more &&
      next.messages.length > 0 &&
      next.messages.some(m => current.messages.some(old => old.id === m.id))
    ) {
      const minNextId = Math.min(...next.messages.map(m => m.id))
      const messages = new Map<number, TicketDetail['messages'][number]>()
      for (const old of current.messages) {
        if (old.id < minNextId) messages.set(old.id, old)
      }
      next.messages.forEach(m => messages.set(m.id, m))
      detail.value = {
        ...next,
        messages: [...messages.values()].sort((a, b) => a.id - b.id),
        has_more: current.has_more && next.has_more,
      }
    } else {
      detail.value = next
      timelineVersion++
    }
    revision.value++
  }

  async function loadDetail(quiet = false) {
    const id = selectedID.value
    const scope = admin.value
    const sequence = ++detailSequence
    detailController?.abort()
    if (!id) { detail.value = null; detailLoading.value = false; return }
    const controller = new AbortController()
    detailController = controller
    if (!quiet) detailLoading.value = true
    try {
      const next = await api.value.detail(id, controller.signal)
      if (!active || sequence !== detailSequence || id !== selectedID.value || scope !== admin.value) return
      acceptDetail(next, quiet)
      detailError.value = ''
    } catch (error) {
      if (active && !controller.signal.aborted && sequence === detailSequence) { detailError.value = errorMessage(error); throw error }
    } finally {
      if (sequence === detailSequence) detailLoading.value = false
    }
  }

  async function refresh(quiet = false) {
    const sequence = ++refreshSequence
    refreshing.value = true
    const results = await Promise.allSettled([loadList(quiet), mutating.value ? Promise.resolve() : loadDetail(quiet)])
    if (active && sequence === refreshSequence) {
      syncFailed.value = results.some(result => result.status === 'rejected')
      refreshing.value = false
    }
  }

  async function older() {
    if (!detail.value?.has_more || loadingOlder.value) return
    const id = selectedID.value
    const scope = admin.value
    const first = detail.value.messages[0]?.id
    const version = timelineVersion
    if (!first) return
    loadingOlder.value = true
    const controller = new AbortController()
    olderController = controller
    try {
      const olderPage = await api.value.detail(id, controller.signal, first)
      if (active && !controller.signal.aborted && selectedID.value === id && admin.value === scope &&
          version === timelineVersion && detail.value?.messages[0]?.id === first) {
        const messages = new Map(olderPage.messages.map(m => [m.id, m]))
        detail.value.messages.forEach(m => messages.set(m.id, m))
        detail.value = { ...detail.value, messages: [...messages.values()].sort((a, b) => a.id - b.id), has_more: olderPage.has_more }
      }
    } catch (error) { if (!controller.signal.aborted) app.showError(errorMessage(error)) }
    finally { if (olderController === controller) loadingOlder.value = false }
  }

  async function markRead() {
    if (options?.isReadOnly?.()) return
    const last = detail.value?.messages.at(-1)?.id
    const key = draftKey.value
    const id = selectedID.value
    const scope = admin.value
    if (!last || readBusy || document.hidden || last <= (readCursors.get(key) || 0)) return
    const detailHadUnread = (detail.value?.ticket.unread_count ?? 0) > 0
    const beforeStatsVersion = statsVersion
    readBusy = true
    try {
      await api.value.read(id, last)
      readCursors.set(key, last)
      if (!active || admin.value !== scope) return
      const item = items.value.find(item => item.id === id)
      const itemMatchesCursor = !!item && item.last_message_id === last
      const itemHadUnread = itemMatchesCursor && item.unread_count > 0
      const detailMatchesCursor = detail.value?.ticket.id === id && detail.value.ticket.last_message_id === last
      const detailMatchesScope = !options?.matchesActiveScope || !detail.value
        ? true
        : options.matchesActiveScope(detail.value.ticket)
      if (detailMatchesCursor && detail.value) detail.value.ticket.unread_count = 0
      if (itemMatchesCursor && item) item.unread_count = 0
      if (
        ((detailHadUnread && detailMatchesCursor && detailMatchesScope) || (itemHadUnread && itemMatchesCursor)) &&
        statsVersion === beforeStatsVersion &&
        stats.value.unread > 0
      ) {
        stats.value.unread -= 1
      }
    } catch { /* The next visible refresh retries this cursor. */ }
    finally { readBusy = false }
  }

  function ensureDraftImages(key: string): PendingTicketImage[] {
    if (!draftImages[key]) draftImages[key] = []
    return draftImages[key]
  }

  async function addDraftImages(files: File[]) {
    const key = draftKey.value
    const currentAPI = api.value
    const list = ensureDraftImages(key)
    const remaining = TICKET_IMAGE_MAX_COUNT - list.length
    if (remaining <= 0) {
      app.showError(t('tickets.imageMaxCount', { max: TICKET_IMAGE_MAX_COUNT }))
      return
    }
    const validFiles: File[] = []
    for (const file of files) {
      const invalid = validateTicketImageFile(file)
      if (invalid === 'type') {
        app.showError(t('tickets.imageUnsupportedType'))
        continue
      }
      if (invalid === 'size') {
        app.showError(t('tickets.imageTooLarge'))
        continue
      }
      validFiles.push(file)
    }
    if (validFiles.length === 0) return
    if (validFiles.length > remaining) {
      app.showError(t('tickets.imageMaxCount', { max: TICKET_IMAGE_MAX_COUNT }))
    }
    const candidates = validFiles.slice(0, remaining)
    await Promise.all(candidates.map(async (file) => {
      const localID = newClientID()
      const controller = new AbortController()
      uploadControllers.set(localID, controller)
      const pending: PendingTicketImage = reactive({
        localID,
        fileName: file.name || 'image.png',
        previewURL: createObjectURLSafe(file),
        status: 'uploading'
      })
      list.push(pending)
      try {
        const uploaded = await currentAPI.uploadAttachment(file, controller.signal)
        if (!active || controller.signal.aborted || !list.includes(pending)) {
          if (uploaded?.id) void currentAPI.deletePendingAttachment?.(uploaded.id)?.catch(() => {})
          return
        }
        pending.attachment = uploaded
        pending.status = 'ready'
      } catch (error) {
        if (!active || controller.signal.aborted || !list.includes(pending) || isTicketAbortError(error)) return
        pending.status = 'error'
        pending.error = errorMessage(error)
        app.showError(pending.error)
      } finally {
        if (uploadControllers.get(localID) === controller) uploadControllers.delete(localID)
      }
    }))
  }

  function removeDraftImage(localID: string) {
    uploadControllers.get(localID)?.abort()
    uploadControllers.delete(localID)
    const list = draftImages[draftKey.value]
    if (!list) return
    const index = list.findIndex((item) => item.localID === localID)
    if (index === -1) return
    const [removed] = list.splice(index, 1)
    revokeObjectURLSafe(removed.previewURL)
    if (removed.status === 'ready' && removed.attachment?.id) {
      void api.value.deletePendingAttachment?.(removed.attachment.id)?.catch(() => {})
    }
  }

  async function mutate(action: () => Promise<TicketDetail>, success: string, key: string) {
    if (mutating.value) return false
    mutating.value = true
    detailController?.abort()
    ++detailSequence
    try {
      const result = await action()
      if (active && draftKey.value === key) { acceptDetail(result, true); detailError.value = '' }
      if (active) { app.showSuccess(success); void loadList(true).catch(() => {}) }
      return true
    } catch (error) { if (active) app.showError(errorMessage(error)); return false }
    finally { mutating.value = false }
  }

  async function send(status?: TicketReply['status']) {
    const key = draftKey.value
    const id = selectedID.value
    const content = draft.value.trim()
    const currentImages = draftImages[key] || []
    if (hasUploadingImages(currentImages)) {
      app.showError(t('tickets.imageUploadingWait'))
      return false
    }
    if (hasErroredImages(currentImages)) {
      app.showError(t('tickets.imageRemoveFailedFirst'))
      return false
    }
    const attachmentIDs = readyAttachmentIDs(currentImages)
    if (!content && attachmentIDs.length === 0) return false
    const attachmentsKey = attachmentIDs.join(',')
    const sentLocalIDs = new Set(currentImages.filter((item) => item.status === 'ready' && item.attachment).map((item) => item.localID))
    let attempt = replyAttempts.get(key)
    if (!attempt || attempt.content !== content || attempt.status !== status || attempt.attachmentsKey !== attachmentsKey) {
      attempt = { content, status, attachmentsKey, client_id: newClientID() }
      replyAttempts.set(key, attempt)
    }
    const request: TicketReply = attachmentIDs.length
      ? { content, status, client_id: attempt.client_id, attachment_ids: attachmentIDs }
      : { content, status, client_id: attempt.client_id }
    const success = await mutate(() => api.value.reply(id, request), t('tickets.sent'), key)
    if (success) {
      if ((drafts[key] || '').trim() === content) drafts[key] = ''
      const list = draftImages[key]
      if (list && sentLocalIDs.size > 0) {
        for (let i = list.length - 1; i >= 0; i -= 1) {
          if (sentLocalIDs.has(list[i].localID)) {
            revokeObjectURLSafe(list[i].previewURL)
            list.splice(i, 1)
          }
        }
      }
      if (replyAttempts.get(key) === attempt) replyAttempts.delete(key)
    }
    return success
  }

  async function update(input: TicketUpdate) {
    const id = selectedID.value
    return mutate(() => api.value.update(id, input), t('tickets.updated'), draftKey.value)
  }

  async function create(input: CreateTicket) {
    if (mutating.value) return false
    mutating.value = true
    try {
      const result = await api.value.create(input)
      if (active) {
        stats.value.can_create = false
        stats.value.balance_insufficient = false
        resetFilters()
        app.showSuccess(t('tickets.created'))
        await router.push(`${base.value}/${result.ticket.id}`)
        void loadList(true).catch(() => {})
      }
      return true
    } catch (error) {
      if (active) {
        syncBalanceGateFromError(error)
        app.showError(errorMessage(error))
      }
      return false
    } finally { mutating.value = false }
  }

  function resetFilters() {
    Object.assign(filters, {
      page: 1,
      search: '',
      status: '',
      category: '',
      priority: '',
      assigned_to: 'all',
    })
  }
  function reloadList(quiet = false) {
    filters.page = 1
    return loadList(quiet).catch(() => {})
  }
  function select(id: number) { return router.push(`${base.value}/${id}`) }
  function back() { return router.push(base.value) }
  function changePage(page: number) {
    if (page < 1 || page > pages.value || loading.value) return
    filters.page = page
    void loadList().catch(() => {})
  }
  watch(
    [
      () => filters.status,
      () => filters.category,
      () => filters.priority,
      () => filters.assigned_to,
    ],
    () => {
      filters.page = 1
      void loadList().catch(() => {})
    },
  )
  watch(() => filters.search, () => {
    clearTimeout(searchTimer)
    searchTimer = setTimeout(() => { filters.page = 1; void loadList().catch(() => {}) }, 300)
  })
  watch([selectedID, admin], () => {
    detail.value = null
    timelineVersion++
    detailError.value = ''
    olderController?.abort()
    loadingOlder.value = false
    void loadDetail().catch(() => {})
  })
  watch(admin, () => {
    resetFilters()
    void refresh()
  })

  function schedulePoll() {
    pollTimer = setTimeout(async () => {
      if (!active) return
      if (!document.hidden && !mutating.value && !refreshing.value) await refresh(true)
      if (active) schedulePoll()
    }, 15000)
  }
  const onVisibility = () => { if (!document.hidden && !mutating.value && !refreshing.value) void refresh(true) }
  onMounted(() => { void refresh(); schedulePoll(); document.addEventListener('visibilitychange', onVisibility) })
  onBeforeUnmount(() => {
    active = false
    clearTimeout(pollTimer)
    clearTimeout(searchTimer)
    listController?.abort()
    detailController?.abort()
    olderController?.abort()
    uploadControllers.forEach((controller) => controller.abort())
    uploadControllers.clear()
    Object.values(draftImages).forEach((list) => clearPendingImages(list))
    document.removeEventListener('visibilitychange', onVisibility)
  })

  return { filters, items, total, pages, stats, detail, selectedID, loading, detailLoading, loadingOlder, refreshing, mutating,
    listError, lastLoadedListMeta, detailError, syncFailed, revision, draft, draftAttachments, uploadingImages, hasFailedImages, canSend,
    refresh, reloadList, older, markRead, addDraftImages, removeDraftImage, send, update, create, resetFilters, select, back, changePage,
    syncBalanceGateFromError }
}
