import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useAdminComplianceStore } from '../adminCompliance'
import type { AdminComplianceStatus } from '@/api/admin/compliance'

const api = vi.hoisted(() => ({
  getStatus: vi.fn(),
  accept: vi.fn(),
}))

vi.mock('@/api/admin/compliance', () => ({
  default: api,
  adminComplianceAPI: api,
}))

vi.mock('@/i18n', () => ({
  getLocale: () => 'en',
}))

function pending<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

const makeStatus = (required: boolean): AdminComplianceStatus => ({
  required,
  version: 'v2026.06.10',
  document_path_zh: 'docs/legal/admin-compliance.zh.md',
  document_path_en: 'docs/legal/admin-compliance.en.md',
  document_url_zh: 'https://example.test/zh',
  document_url_en: 'https://example.test/en',
  ack_phrase_zh: 'zh',
  ack_phrase_en: 'en',
})

describe('useAdminComplianceStore', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.resetAllMocks()
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('aborts and ignores in-flight fetchStatus responses after reset()', async () => {
    const store = useAdminComplianceStore()
    const stale = pending<AdminComplianceStatus>()
    let capturedSignal: AbortSignal | undefined
    api.getStatus.mockImplementationOnce((opts?: { signal?: AbortSignal }) => {
      capturedSignal = opts?.signal
      return stale.promise
    })

    const req = store.fetchStatus()
    expect(store.loading).toBe(true)

    store.reset()
    expect(capturedSignal?.aborted).toBe(true)
    expect(store.loading).toBe(false)

    stale.resolve(makeStatus(true))
    expect(await req).toBeNull()
    expect(store.status).toBeNull()
    expect(store.initialized).toBe(false)
    expect(store.shouldShow).toBe(false)
  })

  it('aborts superseded fetchStatus calls and keeps only the latest generation', async () => {
    const store = useAdminComplianceStore()
    const first = pending<AdminComplianceStatus>()
    const second = pending<AdminComplianceStatus>()
    let firstSignal: AbortSignal | undefined
    api.getStatus
      .mockImplementationOnce((opts?: { signal?: AbortSignal }) => {
        firstSignal = opts?.signal
        return first.promise
      })
      .mockReturnValueOnce(second.promise)

    const req1 = store.fetchStatus()
    const req2 = store.fetchStatus()
    expect(firstSignal?.aborted).toBe(true)

    first.resolve(makeStatus(true))
    expect(await req1).toBeNull()
    expect(store.loading).toBe(true)
    expect(store.shouldShow).toBe(false)

    second.resolve(makeStatus(false))
    expect(await req2).toEqual(makeStatus(false))
    expect(store.loading).toBe(false)
    expect(store.initialized).toBe(true)
    expect(store.shouldShow).toBe(false)
  })

  it('swallows AbortError rejections cleanly without throwing', async () => {
    const store = useAdminComplianceStore()
    const abortErr = new DOMException('Aborted', 'AbortError')
    api.getStatus.mockRejectedValueOnce(abortErr)

    expect(await store.fetchStatus()).toBeNull()
    expect(store.loading).toBe(false)
  })
})
