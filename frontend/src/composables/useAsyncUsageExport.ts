import { ref, computed, onUnmounted } from 'vue'
import type { UsageExportFormat, UsageExportJob } from '@/api/usage'

export interface AsyncUsageExportAdapter<TCreatePayload> {
  scopeKey: 'user' | 'admin'
  createJob: (payload: TCreatePayload) => Promise<UsageExportJob>
  listJobs: (limit?: number) => Promise<UsageExportJob[]>
  cancelJob: (jobId: number) => Promise<UsageExportJob>
  downloadJob: (jobId: number) => Promise<Blob>
  onNotify?: {
    info: (msg: string) => void
    success: (msg: string) => void
    warning: (msg: string) => void
    error: (msg: string) => void
  }
  t: (key: string, params?: Record<string, unknown>) => string
}

const POLL_INTERVAL_MS = 2500

function storageKey(scopeKey: string): string {
  return `usage_export_pending_autodl_${scopeKey}`
}

function readPendingAutoDownloadIDs(scopeKey: string): Set<number> {
  try {
    const raw = window.sessionStorage.getItem(storageKey(scopeKey))
    if (!raw) return new Set()
    const parsed = JSON.parse(raw)
    if (!Array.isArray(parsed)) return new Set()
    return new Set(parsed.filter((v): v is number => typeof v === 'number' && v > 0))
  } catch {
    return new Set()
  }
}

function writePendingAutoDownloadIDs(scopeKey: string, ids: Set<number>): void {
  try {
    if (ids.size === 0) {
      window.sessionStorage.removeItem(storageKey(scopeKey))
    } else {
      window.sessionStorage.setItem(storageKey(scopeKey), JSON.stringify([...ids]))
    }
  } catch {
    // Ignore storage quota / private mode restrictions.
  }
}

function triggerBlobDownload(blob: Blob, filename: string): void {
  const url = window.URL.createObjectURL(blob)
  const link = document.createElement('a')
  link.href = url
  link.download = filename
  link.style.display = 'none'
  document.body.appendChild(link)
  link.click()
  document.body.removeChild(link)
  window.setTimeout(() => window.URL?.revokeObjectURL?.(url), 1000)
}

export function useAsyncUsageExport<TCreatePayload>(adapter: AsyncUsageExportAdapter<TCreatePayload>) {
  const jobs = ref<UsageExportJob[]>([])
  const modalOpen = ref(false)
  const creating = ref(false)
  const loadingJobs = ref(false)
  const downloadingIds = ref<number[]>([])
  const downloadingId = computed<number | null>(() => downloadingIds.value[0] ?? null)
  const cancelingId = ref<number | null>(null)

  const activeJobs = computed(() =>
    jobs.value.filter((j) => j.status === 'pending' || j.status === 'running')
  )
  const activeCount = computed(() => activeJobs.value.length)
  const hasJobs = computed(() => jobs.value.length > 0)

  let pollTimer: ReturnType<typeof setTimeout> | null = null
  let unmounted = false
  let stateVersion = 0
  let inFlightListCount = 0

  const stopPolling = () => {
    if (pollTimer !== null) {
      clearTimeout(pollTimer)
      pollTimer = null
    }
  }

  const schedulePoll = () => {
    stopPolling()
    if (unmounted || activeCount.value === 0) return
    pollTimer = setTimeout(() => {
      pollTimer = null
      void refreshJobs(true)
    }, POLL_INTERVAL_MS)
  }

  const triggerDownload = async (job: UsageExportJob): Promise<boolean> => {
    if (downloadingIds.value.includes(job.id)) return false
    downloadingIds.value = [...downloadingIds.value, job.id]
    try {
      const blob = await adapter.downloadJob(job.id)
      const fallbackName = `usage_export_${job.id}.${job.format}`
      triggerBlobDownload(blob, job.file_name || fallbackName)
      return true
    } catch (err) {
      console.error('Failed to download usage export:', err)
      adapter.onNotify?.error(adapter.t('usage.exportTasks.downloadFailed'))
      return false
    } finally {
      downloadingIds.value = downloadingIds.value.filter((id) => id !== job.id)
    }
  }

  const reconcileCompletedAutoDownloads = (nextJobs: UsageExportJob[]) => {
    const pending = readPendingAutoDownloadIDs(adapter.scopeKey)
    if (pending.size === 0) return

    let changed = false
    for (const job of nextJobs) {
      if (!pending.has(job.id)) continue
      if (job.status === 'completed') {
        pending.delete(job.id)
        changed = true
        void triggerDownload(job).then((ok) => {
          if (!ok || unmounted) return
          adapter.onNotify?.success(
            job.truncated
              ? adapter.t('usage.exportTasks.completedTruncated', { count: job.processed_rows })
              : adapter.t('usage.exportTasks.completedReady', { count: job.processed_rows })
          )
        })
      } else if (job.status === 'failed' || job.status === 'canceled' || job.status === 'expired') {
        pending.delete(job.id)
        changed = true
        if (job.status === 'failed') {
          adapter.onNotify?.error(job.error_message || adapter.t('usage.exportFailed'))
        }
      }
    }
    if (changed) {
      writePendingAutoDownloadIDs(adapter.scopeKey, pending)
    }
  }

  const refreshJobs = async (silent = false): Promise<void> => {
    if (!silent) {
      loadingJobs.value = true
    }
    const reqVersion = ++stateVersion
    inFlightListCount++
    try {
      const list = await adapter.listJobs(20)
      if (unmounted || reqVersion !== stateVersion) return
      const normalized = Array.isArray(list) ? list : []
      jobs.value = normalized
      reconcileCompletedAutoDownloads(normalized)
      schedulePoll()
    } catch (err) {
      if (!silent) {
        console.error('Failed to list usage export jobs:', err)
      }
      if (!unmounted && activeCount.value > 0) {
        schedulePoll()
      }
    } finally {
      inFlightListCount = Math.max(0, inFlightListCount - 1)
      if (!silent) {
        loadingJobs.value = false
      }
    }
  }

  const startExport = async (_format: UsageExportFormat, payload: TCreatePayload): Promise<UsageExportJob | null> => {
    if (creating.value) return null
    creating.value = true
    try {
      const created = await adapter.createJob(payload)
      // Persist pending auto-download ID even if the view unmounts while the
      // create request is in flight, so the next mounted view auto-downloads it.
      const pending = readPendingAutoDownloadIDs(adapter.scopeKey)
      pending.add(created.id)
      writePendingAutoDownloadIDs(adapter.scopeKey, pending)

      if (unmounted) return created

      // Invalidate any earlier in-flight listJobs so a stale empty response
      // cannot overwrite the newly created job and stop polling.
      const hadInFlightList = inFlightListCount > 0
      stateVersion++
      jobs.value = [created, ...jobs.value.filter((j) => j.id !== created.id)].slice(0, 20)
      modalOpen.value = true
      adapter.onNotify?.info(adapter.t('usage.exportTasks.submittedHint'))
      if (hadInFlightList) {
        void refreshJobs(true)
      } else {
        schedulePoll()
      }
      return created
    } catch (err: unknown) {
      if (unmounted) return null
      const message =
        typeof (err as { message?: unknown })?.message === 'string' &&
        (err as { message: string }).message.trim() !== ''
          ? (err as { message: string }).message
          : adapter.t('usage.exportFailed')
      adapter.onNotify?.error(message)
      return null
    } finally {
      creating.value = false
    }
  }

  const cancelJob = async (job: UsageExportJob): Promise<void> => {
    if (cancelingId.value === job.id) return
    cancelingId.value = job.id
    try {
      const updated = await adapter.cancelJob(job.id)
      const pending = readPendingAutoDownloadIDs(adapter.scopeKey)
      if (pending.delete(updated.id)) {
        writePendingAutoDownloadIDs(adapter.scopeKey, pending)
      }
      if (unmounted) return
      const hadInFlightList = inFlightListCount > 0
      stateVersion++
      jobs.value = jobs.value.map((j) => (j.id === updated.id ? updated : j))
      adapter.onNotify?.info(adapter.t('usage.exportCancelled'))
      if (hadInFlightList) {
        void refreshJobs(true)
      } else {
        schedulePoll()
      }
    } catch (err) {
      console.error('Failed to cancel usage export job:', err)
      if (!unmounted) {
        adapter.onNotify?.error(adapter.t('usage.exportTasks.cancelFailed'))
      }
    } finally {
      if (cancelingId.value === job.id) {
        cancelingId.value = null
      }
    }
  }

  const openModal = () => {
    modalOpen.value = true
    void refreshJobs(jobs.value.length > 0)
  }

  const closeModal = () => {
    modalOpen.value = false
  }

  onUnmounted(() => {
    unmounted = true
    stopPolling()
  })

  return {
    jobs,
    modalOpen,
    creating,
    loadingJobs,
    downloadingId,
    downloadingIds,
    cancelingId,
    activeCount,
    hasJobs,
    refreshJobs,
    startExport,
    cancelJob,
    triggerDownload,
    openModal,
    closeModal
  }
}
