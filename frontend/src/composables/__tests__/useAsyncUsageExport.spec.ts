import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { defineComponent } from 'vue'
import { useAsyncUsageExport } from '../useAsyncUsageExport'
import type { UsageExportJob } from '@/api/usage'

function makeJob(overrides: Partial<UsageExportJob> = {}): UsageExportJob {
  return {
    id: 1,
    scope: 'user',
    actor_user_id: 42,
    format: 'csv',
    locale: 'zh',
    status: 'pending',
    total_rows: 0,
    processed_rows: 0,
    truncated: false,
    file_name: 'usage_export_1.csv',
    content_type: 'text/csv; charset=utf-8',
    file_size_bytes: 0,
    created_at: '2026-12-11T09:00:00Z',
    updated_at: '2026-12-11T09:00:00Z',
    ...overrides
  }
}

function mountComposable(adapterOverrides: Partial<Parameters<typeof useAsyncUsageExport>[0]> = {}) {
  const createJob = vi.fn()
  const listJobs = vi.fn().mockResolvedValue([])
  const cancelJob = vi.fn()
  const downloadJob = vi.fn()
  const onNotify = {
    info: vi.fn(),
    success: vi.fn(),
    warning: vi.fn(),
    error: vi.fn()
  }

  let api!: ReturnType<typeof useAsyncUsageExport>
  const Host = defineComponent({
    setup() {
      api = useAsyncUsageExport({
        scopeKey: 'user',
        createJob,
        listJobs,
        cancelJob,
        downloadJob,
        onNotify,
        t: (k) => k,
        ...adapterOverrides
      })
      return () => null
    }
  })

  const wrapper = mount(Host)
  return { wrapper, api, createJob, listJobs, cancelJob, downloadJob, onNotify }
}

describe('useAsyncUsageExport', () => {
  beforeEach(() => {
    window.sessionStorage.removeItem('usage_export_pending_autodl_user')
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('discards stale list responses started before startExport succeeds', async () => {
    let resolveInitialList!: (jobs: UsageExportJob[]) => void
    const initialListPromise = new Promise<UsageExportJob[]>((resolve) => {
      resolveInitialList = resolve
    })
    const createdJob = makeJob({ id: 901, status: 'pending' })
    const listJobs = vi
      .fn()
      .mockReturnValueOnce(initialListPromise)
      .mockResolvedValueOnce([createdJob])
    const createJob = vi.fn().mockResolvedValue(createdJob)

    const { wrapper, api } = mountComposable({ listJobs, createJob })

    const initialLoad = api.refreshJobs(true)
    await api.startExport('csv', { format: 'csv' })

    // Resolve the stale empty list after startExport already succeeded.
    resolveInitialList([])
    await initialLoad
    await flushPromises()

    expect(api.jobs.value.map((j) => j.id)).toEqual([901])
    expect(api.activeCount.value).toBe(1)
    wrapper.unmount()
  })

  it('reschedules polling after a transient listJobs failure while active jobs remain', async () => {
    vi.useFakeTimers()
    const pendingJob = makeJob({ id: 902, status: 'running' })
    const completedJob = makeJob({ id: 902, status: 'completed', processed_rows: 10 })
    const createJob = vi.fn().mockResolvedValue(pendingJob)
    const listJobs = vi
      .fn()
      .mockRejectedValueOnce(new Error('network blip'))
      .mockResolvedValueOnce([completedJob])
    const downloadJob = vi.fn().mockResolvedValue(new Blob(['a,b\n'], { type: 'text/csv' }))
    const originalCreateObjectURL = window.URL.createObjectURL
    const originalRevokeObjectURL = window.URL.revokeObjectURL
    window.URL.createObjectURL = vi.fn(() => 'blob:ok') as typeof window.URL.createObjectURL
    window.URL.revokeObjectURL = vi.fn(() => {}) as typeof window.URL.revokeObjectURL
    vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})

    const { wrapper, api } = mountComposable({ createJob, listJobs, downloadJob })
    try {
      await api.startExport('csv', { format: 'csv' })
      expect(api.activeCount.value).toBe(1)

      // First poll fails transiently.
      await vi.advanceTimersByTimeAsync(2500)
      await flushPromises()
      expect(listJobs).toHaveBeenCalledTimes(1)

      // Second poll still fires automatically and completes.
      await vi.advanceTimersByTimeAsync(2500)
      await flushPromises()
      expect(listJobs).toHaveBeenCalledTimes(2)
      expect(downloadJob).toHaveBeenCalledWith(902)
    } finally {
      window.URL.createObjectURL = originalCreateObjectURL
      window.URL.revokeObjectURL = originalRevokeObjectURL
      wrapper.unmount()
    }
  })

  it('tracks concurrent in-flight downloads independently per job ID', async () => {
    let resolveA!: (b: Blob) => void
    let resolveB!: (b: Blob) => void
    const downloadJob = vi
      .fn()
      .mockReturnValueOnce(new Promise<Blob>((r) => { resolveA = r }))
      .mockReturnValueOnce(new Promise<Blob>((r) => { resolveB = r }))
    const originalCreateObjectURL = window.URL.createObjectURL
    const originalRevokeObjectURL = window.URL.revokeObjectURL
    window.URL.createObjectURL = vi.fn(() => 'blob:ok') as typeof window.URL.createObjectURL
    window.URL.revokeObjectURL = vi.fn(() => {}) as typeof window.URL.revokeObjectURL
    vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})

    const { wrapper, api } = mountComposable({ downloadJob })
    try {
      const jobA = makeJob({ id: 10, status: 'completed' })
      const jobB = makeJob({ id: 20, status: 'completed' })

      const pA = api.triggerDownload(jobA)
      const pB = api.triggerDownload(jobB)
      // Second click on A while A & B are both in flight must be ignored.
      const dupA = await api.triggerDownload(jobA)
      expect(dupA).toBe(false)
      expect(api.downloadingIds.value).toEqual([10, 20])
      expect(downloadJob).toHaveBeenCalledTimes(2)

      resolveB(new Blob(['b']))
      await pB
      expect(api.downloadingIds.value).toEqual([10])

      resolveA(new Blob(['a']))
      await pA
      expect(api.downloadingIds.value).toEqual([])
    } finally {
      window.URL.createObjectURL = originalCreateObjectURL
      window.URL.revokeObjectURL = originalRevokeObjectURL
      wrapper.unmount()
    }
  })

  it('persists pending auto-download ID even if the view unmounts while submission is in flight', async () => {
    let resolveCreate!: (job: UsageExportJob) => void
    const createJob = vi.fn().mockReturnValue(new Promise<UsageExportJob>((r) => { resolveCreate = r }))

    const { wrapper, api } = mountComposable({ createJob })
    const startPromise = api.startExport('xlsx', { format: 'xlsx' })
    wrapper.unmount()

    resolveCreate(makeJob({ id: 777, format: 'xlsx', status: 'pending' }))
    await startPromise

    expect(window.sessionStorage.getItem('usage_export_pending_autodl_user')).toBe('[777]')
  })

  it('does not show download-started success toast when auto-download request fails', async () => {
    const completedJob = makeJob({ id: 888, status: 'completed', processed_rows: 5 })
    window.sessionStorage.setItem('usage_export_pending_autodl_user', '[888]')
    const listJobs = vi.fn().mockResolvedValue([completedJob])
    const downloadJob = vi.fn().mockRejectedValue(new Error('500'))
    vi.spyOn(console, 'error').mockImplementation(() => {})

    const { wrapper, api, onNotify } = mountComposable({ listJobs, downloadJob })
    await api.refreshJobs(true)
    await flushPromises()

    expect(downloadJob).toHaveBeenCalledWith(888)
    expect(onNotify.success).not.toHaveBeenCalled()
    expect(onNotify.error).toHaveBeenCalledWith('usage.exportTasks.downloadFailed')
    wrapper.unmount()
  })
})
