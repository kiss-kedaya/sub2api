import { describe, expect, it, vi } from 'vitest'
import type { UsageLog } from '@/types'
import { collectUsageForExport } from '@/utils/usageExport'

const row = (id: number) => ({ id } as UsageLog)
const signal = () => new AbortController().signal
const limited = { status: 429, retryAfter: '2' }
const noop = () => {}

describe('collectUsageForExport', () => {
  it('waits for Retry-After and resumes the clamped page without losing earlier rows', async () => {
    vi.useFakeTimers()
    const fetchPage = vi.fn()
      .mockResolvedValueOnce({ items: [row(1), row(2)], total: 3, page: 1, page_size: 2 })
      .mockRejectedValueOnce(limited)
      .mockResolvedValueOnce({ items: [row(3)], total: 3, page: 2, page_size: 2 })
    const waiting = vi.fn()
    try {
      const pending = collectUsageForExport(fetchPage, signal(), waiting)
      await vi.advanceTimersByTimeAsync(1999)
      expect(fetchPage.mock.calls).toEqual([[1, 100], [2, 2]])
      expect(waiting.mock.calls).toEqual([[true]])
      await vi.advanceTimersByTimeAsync(1)
      await expect(pending).resolves.toEqual([row(1), row(2), row(3)])
      expect(fetchPage.mock.calls).toEqual([[1, 100], [2, 2], [2, 2]])
      expect(waiting.mock.calls).toEqual([[true], [false]])
    } finally {
      vi.useRealTimers()
    }
  })

  it('cancels the wait without sending another request', async () => {
    vi.useFakeTimers()
    const controller = new AbortController()
    const fetchPage = vi.fn().mockRejectedValue(limited)
    const waiting = vi.fn()
    try {
      const pending = collectUsageForExport(fetchPage, controller.signal, waiting)
      const cancelled = expect(pending).rejects.toMatchObject({ name: 'AbortError' })
      await vi.advanceTimersByTimeAsync(0)
      expect(waiting).toHaveBeenCalledWith(true)
      controller.abort()
      await cancelled
      await vi.runAllTimersAsync()
      expect(fetchPage).toHaveBeenCalledTimes(1)
      expect(waiting.mock.calls).toEqual([[true], [false]])
    } finally {
      vi.useRealTimers()
    }
  })

  it('stops after two rate-limit retries of the same page', async () => {
    vi.useFakeTimers()
    const fetchPage = vi.fn().mockRejectedValue(limited)
    try {
      const failure = expect(collectUsageForExport(fetchPage, signal(), noop)).rejects.toEqual(limited)
      await vi.runAllTimersAsync()
      await failure
      expect(fetchPage.mock.calls).toEqual([[1, 100], [1, 100], [1, 100]])
    } finally {
      vi.useRealTimers()
    }
  })

  it('does not retry earlier than a server delay beyond the export wait budget', async () => {
    const tooLong = { status: 429, retryAfter: '901' }
    const fetchPage = vi.fn().mockRejectedValue(tooLong)
    await expect(collectUsageForExport(fetchPage, signal(), noop)).rejects.toEqual(tooLong)
    expect(fetchPage).toHaveBeenCalledTimes(1)
  })

  it('restarts once after a deletion changes the total and empties the next page', async () => {
    const all = [row(1), row(2)]
    const fetchPage = vi.fn()
      .mockResolvedValueOnce({ items: all, total: 3, page: 1, page_size: 2 })
      .mockResolvedValueOnce({ items: [], total: 2, page: 2, page_size: 2 })
      .mockResolvedValueOnce({ items: all, total: 2, page: 1, page_size: 2 })
    await expect(collectUsageForExport(fetchPage, signal(), noop)).resolves.toEqual(all)
    expect(fetchPage.mock.calls).toEqual([[1, 100], [2, 2], [1, 100]])
  })

  it('restarts once when pages overlap even if the reported total stayed the same', async () => {
    const page = (items: UsageLog[], number: number) => ({ items, total: 4, page: number, page_size: 2 })
    const fetchPage = vi.fn()
      .mockResolvedValueOnce(page([row(1), row(2)], 1))
      .mockResolvedValueOnce(page([row(2), row(3)], 2))
      .mockResolvedValueOnce(page([row(3), row(4)], 1))
      .mockResolvedValueOnce(page([row(5), row(6)], 2))
    await expect(collectUsageForExport(fetchPage, signal(), noop)).resolves.toEqual([row(3), row(4), row(5), row(6)])
    expect(fetchPage.mock.calls).toEqual([[1, 100], [2, 2], [1, 100], [2, 2]])
  })

  it('refuses persistent drift rather than returning partial rows', async () => {
    const fetchPage = vi.fn(async (page: number) => ({ items: [row(page)], total: 5, page, page_size: 2 }))
    await expect(collectUsageForExport(fetchPage, signal(), noop)).rejects.toThrow('Usage records changed')
    expect(fetchPage.mock.calls).toEqual([[1, 100], [1, 100]])
  })

  it('excludes in-flight rows appended by a request-ID search without reducing the completed total', async () => {
    const items = [{ ...row(1), inflight: true }, row(1), row(2)]
    const fetchPage = vi.fn().mockResolvedValue({ items, total: 2, page: 1, page_size: 2 })
    await expect(collectUsageForExport(fetchPage, signal(), noop)).resolves.toEqual([row(1), row(2)])
  })

  it('uses cursor pagination when has_more is returned and omits total/offset drift checks', async () => {
    const fetchPage = vi.fn()
      .mockResolvedValueOnce({ items: [row(5), row(4)], page_size: 2, has_more: true, next_cursor: 'c1' })
      .mockResolvedValueOnce({ items: [row(3), row(2)], page_size: 2, has_more: true, next_cursor: 'c2' })
      .mockResolvedValueOnce({ items: [row(1)], page_size: 2, has_more: false })

    await expect(collectUsageForExport(fetchPage, signal(), noop)).resolves.toEqual([
      row(5), row(4), row(3), row(2), row(1),
    ])
    expect(fetchPage.mock.calls).toEqual([
      [1, 100],
      [2, 2, 'c1'],
      [3, 2, 'c2'],
    ])
  })

  it('allows server page_size to shrink mid-export in cursor mode', async () => {
    const fetchPage = vi.fn()
      .mockResolvedValueOnce({ items: [row(5), row(4), row(3)], page_size: 3, has_more: true, next_cursor: 'c1' })
      .mockResolvedValueOnce({ items: [row(2)], page_size: 1, has_more: true, next_cursor: 'c2' })
      .mockResolvedValueOnce({ items: [row(1)], page_size: 1, has_more: false })

    await expect(collectUsageForExport(fetchPage, signal(), noop)).resolves.toEqual([
      row(5), row(4), row(3), row(2), row(1),
    ])
    expect(fetchPage.mock.calls).toEqual([
      [1, 100],
      [2, 3, 'c1'],
      [3, 1, 'c2'],
    ])
  })

  it('waits for Retry-After and resumes the same cursor without restarting from page 1', async () => {
    vi.useFakeTimers()
    const fetchPage = vi.fn()
      .mockResolvedValueOnce({ items: [row(3), row(2)], page_size: 2, has_more: true, next_cursor: 'c1' })
      .mockRejectedValueOnce(limited)
      .mockResolvedValueOnce({ items: [row(1)], page_size: 2, has_more: false })
    const waiting = vi.fn()
    try {
      const pending = collectUsageForExport(fetchPage, signal(), waiting)
      await vi.advanceTimersByTimeAsync(1999)
      expect(fetchPage.mock.calls).toEqual([[1, 100], [2, 2, 'c1']])
      expect(waiting.mock.calls).toEqual([[true]])
      await vi.advanceTimersByTimeAsync(1)
      await expect(pending).resolves.toEqual([row(3), row(2), row(1)])
      expect(fetchPage.mock.calls).toEqual([[1, 100], [2, 2, 'c1'], [2, 2, 'c1']])
      expect(waiting.mock.calls).toEqual([[true], [false]])
    } finally {
      vi.useRealTimers()
    }
  })

  it('handles empty cursor first page and empty final page after concurrent cleanup', async () => {
    const emptyFirst = vi.fn().mockResolvedValueOnce({ items: [], page_size: 100, has_more: false })
    await expect(collectUsageForExport(emptyFirst, signal(), noop)).resolves.toEqual([])

    const deletedTail = vi.fn()
      .mockResolvedValueOnce({ items: [row(2), row(1)], page_size: 2, has_more: true, next_cursor: 'c1' })
      .mockResolvedValueOnce({ items: [], page_size: 2, has_more: false })
    await expect(collectUsageForExport(deletedTail, signal(), noop)).resolves.toEqual([row(2), row(1)])
  })

  it('rejects malformed, non-advancing, duplicate, or mixed-canary cursor responses', async () => {
    const missingCursor = vi.fn().mockResolvedValueOnce({ items: [row(1)], page_size: 1, has_more: true })
    await expect(collectUsageForExport(missingCursor, signal(), noop)).rejects.toThrow('Invalid usage export cursor')

    const stuckCursor = vi.fn()
      .mockResolvedValueOnce({ items: [row(2)], page_size: 1, has_more: true, next_cursor: 'same' })
      .mockResolvedValueOnce({ items: [row(1)], page_size: 1, has_more: true, next_cursor: 'same' })
    await expect(collectUsageForExport(stuckCursor, signal(), noop)).rejects.toThrow('Usage export cursor did not advance')

    const emptyHasMore = vi.fn().mockResolvedValueOnce({ items: [], page_size: 1, has_more: true, next_cursor: 'c1' })
    await expect(collectUsageForExport(emptyHasMore, signal(), noop)).rejects.toThrow('Invalid usage export page')

    const dupRow = vi.fn()
      .mockResolvedValueOnce({ items: [row(2)], page_size: 1, has_more: true, next_cursor: 'c1' })
      .mockResolvedValueOnce({ items: [row(2)], page_size: 1, has_more: false })
    await expect(collectUsageForExport(dupRow, signal(), noop)).rejects.toThrow('Usage records changed')

    // Mixed canary: page 1 answered in cursor mode, page 2 routed to legacy node without has_more.
    // Downgrades cleanly once to pure OFFSET mode when subsequent pages return valid offset pages.
    const mixedCanaryDowngrade = vi.fn()
      .mockResolvedValueOnce({ items: [row(3), row(2)], page_size: 2, has_more: true, next_cursor: 'c1' })
      .mockResolvedValueOnce({ items: [row(3), row(2)], total: 3, page: 1, page_size: 2 })
      .mockResolvedValueOnce({ items: [row(3), row(2)], total: 3, page: 1, page_size: 2 })
      .mockResolvedValueOnce({ items: [row(1)], total: 3, page: 2, page_size: 2 })
    await expect(collectUsageForExport(mixedCanaryDowngrade, signal(), noop)).resolves.toEqual([row(3), row(2), row(1)])
    expect(mixedCanaryDowngrade.mock.calls).toEqual([
      [1, 100],
      [2, 2, 'c1'],
      [1, 100],
      [2, 2],
    ])

    // Mixed canary that never downgrades (fallback page 1 still returns has_more) must fail closed without looping.
    const mixedCanaryStuck = vi.fn()
      .mockResolvedValueOnce({ items: [row(2)], page_size: 1, has_more: true, next_cursor: 'c1' })
      .mockResolvedValueOnce({ items: [row(1)], total: 2, page: 1, page_size: 1 })
      .mockResolvedValueOnce({ items: [row(2)], page_size: 1, has_more: true, next_cursor: 'c1' })
    await expect(collectUsageForExport(mixedCanaryStuck, signal(), noop)).rejects.toThrow('Invalid usage export page')

    // Genuinely malformed page 2 (neither has_more nor valid total) fails closed immediately.
    const malformedPage2 = vi.fn()
      .mockResolvedValueOnce({ items: [row(2)], page_size: 1, has_more: true, next_cursor: 'c1' })
      .mockResolvedValueOnce({ items: [row(1)] })
    await expect(collectUsageForExport(malformedPage2, signal(), noop)).rejects.toThrow('Invalid usage export page')
  })
})
