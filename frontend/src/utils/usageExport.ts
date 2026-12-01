import type { PaginatedResponse, UsageLog } from '@/types'
import { fetchPaginatedItems } from './paginatedItems'

const PAGE_SIZE = 100
const DEFAULT_RETRY_MS = 60_000
const RETRY_BUDGET_MS = 15 * 60_000
const MAX_RETRIES_PER_PAGE = 2

export type UsageExportPage = Partial<PaginatedResponse<UsageLog>> & {
  items: UsageLog[]
  has_more?: boolean
  next_cursor?: string
}

export class UsageExportChangedError extends Error {
  constructor() {
    super('Usage records changed during export')
    this.name = 'UsageExportChangedError'
  }
}

class MixedCanaryOffsetFallbackError extends Error {
  constructor() {
    super('Mixed-version canary returned legacy offset page during cursor export')
    this.name = 'MixedCanaryOffsetFallbackError'
  }
}

export function isUsageExportRateLimited(error: unknown): error is { status: 429; retryAfter?: string } {
  return typeof error === 'object' && error !== null && 'status' in error && error.status === 429
}

function getRetryDelay(retryAfter: unknown): number {
  if (typeof retryAfter !== 'string' || !retryAfter.trim()) return DEFAULT_RETRY_MS
  const raw = retryAfter.trim()
  const delay = /^\d+$/.test(raw) ? Number(raw) * 1000 : Date.parse(raw) - Date.now()
  // Never retry earlier than the advertised delay. A long delay exhausts the budget instead.
  return Number.isNaN(delay) ? DEFAULT_RETRY_MS : Math.max(1000, delay)
}

function waitForRetry(ms: number, signal: AbortSignal): Promise<void> {
  signal.throwIfAborted()
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => {
      signal.removeEventListener('abort', abort)
      resolve()
    }, ms)
    function abort() {
      clearTimeout(timer)
      reject(signal.reason)
    }
    signal.addEventListener('abort', abort, { once: true })
  })
}

export async function collectUsageForExport(
  fetchPage: (page: number, pageSize: number, cursor?: string) => Promise<UsageExportPage>,
  signal: AbortSignal,
  onWaiting: (waiting: boolean) => void,
): Promise<UsageLog[]> {
  let waitBudget = RETRY_BUDGET_MS
  async function fetchWithRetry(page: number, pageSize: number, cursor?: string) {
    for (let attempt = 0; ; attempt++) {
      signal.throwIfAborted()
      try {
        const result = cursor !== undefined
          ? await fetchPage(page, pageSize, cursor)
          : await fetchPage(page, pageSize)
        signal.throwIfAborted()
        return result
      } catch (error) {
        signal.throwIfAborted()
        if (!isUsageExportRateLimited(error) || attempt >= MAX_RETRIES_PER_PAGE) throw error
        const delay = getRetryDelay(error.retryAfter)
        if (delay > waitBudget) throw error
        waitBudget -= delay
        onWaiting(true)
        try {
          await waitForRetry(delay, signal)
        } finally {
          onWaiting(false)
        }
      }
    }
  }

  async function collectByCursor(firstResult: UsageExportPage): Promise<UsageLog[]> {
    const collected: UsageLog[] = []
    const ids = new Set<number>()
    const seenCursors = new Set<string>()
    let page = 1
    let currentPageSize = PAGE_SIZE
    let result: UsageExportPage = firstResult

    while (true) {
      if (typeof result?.has_more !== 'boolean') {
        // Mixed-version rolling canary: page 1 hit a cursor-capable node, while a later page
        // routed to an older node that ignores cursor params and returns a classic offset page.
        if (page > 1 && Array.isArray(result?.items) && Number.isSafeInteger(result.total) && result.total! >= 0) {
          throw new MixedCanaryOffsetFallbackError()
        }
        throw new Error('Invalid usage export page')
      }
      if (!Array.isArray(result?.items) ||
          (result.page_size != null && (!Number.isSafeInteger(result.page_size) || result.page_size < 1 || result.page_size > currentPageSize))) {
        throw new Error('Invalid usage export page')
      }
      const items = result.items.filter(item => !item?.inflight)
      for (const row of items) {
        if (!Number.isSafeInteger(row?.id) || row.id <= 0) throw new Error('Invalid usage export row')
        if (ids.has(row.id)) throw new UsageExportChangedError()
        ids.add(row.id)
        collected.push(row)
      }
      if (!result.has_more) {
        return collected
      }
      if (items.length === 0) {
        throw new Error('Invalid usage export page')
      }
      if (typeof result.next_cursor !== 'string' || !result.next_cursor.trim()) {
        throw new Error('Invalid usage export cursor')
      }
      if (seenCursors.has(result.next_cursor)) {
        throw new Error('Usage export cursor did not advance')
      }
      seenCursors.add(result.next_cursor)
      currentPageSize = result.page_size ?? currentPageSize
      page += 1
      result = await fetchWithRetry(page, currentPageSize, result.next_cursor)
    }
  }

  // Prefer keyset cursor pagination when the backend returns has_more/next_cursor so live inserts,
  // cached totals, and >10k ranges never drift. Fall back to OFFSET with one restart for older backends
  // or mixed-version rolling canaries where a later cursor page lands on a legacy node.
  let downgradedFromCursor = false
  for (let run = 0; ; run++) {
    const first = await fetchWithRetry(1, PAGE_SIZE)
    if (typeof first?.has_more === 'boolean') {
      if (downgradedFromCursor) {
        throw new Error('Invalid usage export page')
      }
      try {
        return await collectByCursor(first)
      } catch (error) {
        if (error instanceof MixedCanaryOffsetFallbackError) {
          downgradedFromCursor = true
          run = -1
          continue
        }
        throw error
      }
    }
    let total = 0
    const ids = new Set<number>()
    try {
      return await fetchPaginatedItems(async (page, pageSize) => {
        const result = page === 1 ? first : await fetchWithRetry(page, pageSize)
        if (!Array.isArray(result?.items) || !Number.isSafeInteger(result.total) || result.total! < 0 ||
            (result.page != null && result.page !== page) ||
            (result.page_size != null && (!Number.isSafeInteger(result.page_size) || result.page_size < 1 || result.page_size > pageSize))) {
          throw new Error('Invalid usage export page')
        }
        if (page === 1) total = result.total!
        const size = result.page_size ?? pageSize
        const expected = Math.max(0, Math.min(size, total - (page - 1) * size))
        // In-flight rows can be appended to page one for a request-ID search; CSV exports only completed records.
        const items = result.items.filter(item => !item?.inflight)
        if (result.total !== total || (page > 1 && size !== pageSize) || items.length !== expected) {
          throw new UsageExportChangedError()
        }
        for (const row of items) {
          if (!Number.isSafeInteger(row?.id) || row.id <= 0) throw new Error('Invalid usage export row')
          if (ids.has(row.id)) throw new UsageExportChangedError()
          ids.add(row.id)
        }
        return { ...result, items, total: result.total!, page_size: size }
      }, PAGE_SIZE)
    } catch (error) {
      if (!(error instanceof UsageExportChangedError) || run !== 0) throw error
    }
  }
}
