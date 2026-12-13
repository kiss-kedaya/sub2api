import { computed, onBeforeUnmount, reactive, ref } from 'vue'
import type { TicketAttachment } from '@/api/tickets'
import {
  TICKET_IMAGE_MAX_COUNT,
  clearPendingImages,
  createObjectURLSafe,
  extractClipboardImages,
  hasDraggedFiles,
  hasErroredImages,
  hasUploadingImages,
  isTicketAbortError,
  readyAttachmentIDs,
  revokeObjectURLSafe,
  validateTicketImageFile,
  type PendingTicketImage,
} from '@/components/tickets/ticketImages'

export interface TicketImageDropZoneOptions {
  isDisabled?: () => boolean
  onFiles: (files: File[]) => void | Promise<void>
}

export function useTicketImageDropZone(options: TicketImageDropZoneOptions) {
  const dragging = ref(false)
  let dragDepth = 0

  function resetDrag() {
    dragDepth = 0
    dragging.value = false
  }

  function onPaste(event: ClipboardEvent) {
    if (options.isDisabled?.()) return
    const files = extractClipboardImages(event)
    if (!files.length) return
    event.preventDefault()
    void options.onFiles(files)
  }

  function onDragEnter(event: DragEvent) {
    if (options.isDisabled?.() || !hasDraggedFiles(event)) return
    event.preventDefault()
    dragDepth += 1
    dragging.value = true
  }

  function onDragOver(event: DragEvent) {
    if (options.isDisabled?.() || !hasDraggedFiles(event)) return
    event.preventDefault()
  }

  function onDragLeave(event: DragEvent) {
    if (!hasDraggedFiles(event)) return
    dragDepth = Math.max(0, dragDepth - 1)
    if (dragDepth === 0) dragging.value = false
  }

  function onDrop(event: DragEvent) {
    const hasFiles = hasDraggedFiles(event)
    resetDrag()
    if (options.isDisabled?.()) return
    const files = event.dataTransfer?.files ? Array.from(event.dataTransfer.files) : []
    if (!files.length && !hasFiles) return
    event.preventDefault()
    if (files.length) {
      void options.onFiles(files)
    }
  }

  return {
    dragging,
    resetDrag,
    onPaste,
    onDragEnter,
    onDragOver,
    onDragLeave,
    onDrop,
  }
}

export interface TicketImageUploadAdapter {
  upload: (file: File, signal: AbortSignal) => Promise<TicketAttachment>
  deletePending?: (attachmentId: number) => Promise<void>
  isDisabled?: () => boolean
  beforeUpload?: () => boolean
  t: (key: string, params?: Record<string, unknown>) => string
  onError: (message: string) => void
  formatError: (error: unknown, fallback: string) => string
  onUploadError?: (error: unknown, pending: PendingTicketImage, batchState: { notified: boolean }) => boolean | void
  deleteOnUnmount?: boolean
  idPrefix?: string
}

let sharedImageSeq = 0

export function useTicketImageUpload(adapter: TicketImageUploadAdapter) {
  const images = reactive<PendingTicketImage[]>([])
  const controllers = new Map<string, AbortController>()
  let active = true

  const hasUploading = computed(() => hasUploadingImages(images))
  const hasErrored = computed(() => hasErroredImages(images))
  const readyIds = computed(() => readyAttachmentIDs(images))

  async function uploadFiles(files: File[]) {
    if (adapter.beforeUpload && !adapter.beforeUpload()) return
    const remaining = TICKET_IMAGE_MAX_COUNT - images.length
    if (remaining <= 0) {
      adapter.onError(adapter.t('tickets.imageMaxCount', { max: TICKET_IMAGE_MAX_COUNT }))
      return
    }
    const validFiles: File[] = []
    for (const file of files) {
      const invalid = validateTicketImageFile(file)
      if (invalid === 'type') {
        adapter.onError(adapter.t('tickets.imageUnsupportedType'))
        continue
      }
      if (invalid === 'size') {
        adapter.onError(adapter.t('tickets.imageTooLarge'))
        continue
      }
      validFiles.push(file)
    }
    if (validFiles.length === 0) return
    if (validFiles.length > remaining) {
      adapter.onError(adapter.t('tickets.imageMaxCount', { max: TICKET_IMAGE_MAX_COUNT }))
    }
    const candidates = validFiles.slice(0, remaining)
    const batchState = { notified: false }

    await Promise.all(
      candidates.map(async (file) => {
        const localID = `${adapter.idPrefix || 'ticket-img'}-${++sharedImageSeq}`
        const controller = new AbortController()
        controllers.set(localID, controller)
        const pending: PendingTicketImage = reactive({
          localID,
          fileName: file.name || 'image.png',
          previewURL: createObjectURLSafe(file),
          status: 'uploading',
        })
        images.push(pending)
        try {
          const uploaded = await adapter.upload(file, controller.signal)
          if (!active || controller.signal.aborted || !images.includes(pending)) {
            if (uploaded?.id) void adapter.deletePending?.(uploaded.id)?.catch(() => {})
            return
          }
          pending.attachment = uploaded
          pending.status = 'ready'
        } catch (error) {
          if (!active || controller.signal.aborted || !images.includes(pending) || isTicketAbortError(error)) {
            return
          }
          pending.status = 'error'
          pending.error = adapter.formatError(error, adapter.t('tickets.imageUploadFailed'))
          const handled = adapter.onUploadError?.(error, pending, batchState)
          if (handled === false) {
            adapter.onError(pending.error)
          }
        } finally {
          if (controllers.get(localID) === controller) {
            controllers.delete(localID)
          }
        }
      }),
    )
  }

  function removeImage(localID: string) {
    controllers.get(localID)?.abort()
    controllers.delete(localID)
    const idx = images.findIndex((item) => item.localID === localID)
    if (idx === -1) return
    const [removed] = images.splice(idx, 1)
    revokeObjectURLSafe(removed.previewURL)
    if (removed.attachment?.id) {
      void adapter.deletePending?.(removed.attachment.id)?.catch(() => {})
    }
  }

  function discardAll(deleteRemote = false) {
    for (const controller of controllers.values()) controller.abort()
    controllers.clear()
    if (deleteRemote) {
      for (const item of images) {
        if (item.attachment?.id) {
          void adapter.deletePending?.(item.attachment.id)?.catch(() => {})
        }
      }
    }
    clearPendingImages(images)
  }

  const dropZone = useTicketImageDropZone({
    isDisabled: adapter.isDisabled,
    onFiles: uploadFiles,
  })

  onBeforeUnmount(() => {
    active = false
    discardAll(Boolean(adapter.deleteOnUnmount))
  })

  return {
    images,
    dragging: dropZone.dragging,
    hasUploading,
    hasErrored,
    readyIds,
    uploadFiles,
    removeImage,
    discardAll,
    resetDrag: dropZone.resetDrag,
    onPaste: dropZone.onPaste,
    onDragEnter: dropZone.onDragEnter,
    onDragOver: dropZone.onDragOver,
    onDragLeave: dropZone.onDragLeave,
    onDrop: dropZone.onDrop,
  }
}
