import { describe, expect, it, vi } from 'vitest'

import type { ApiKey } from '@/types'
import {
  INFINITE_CANVAS_KEY_NAME,
  buildInfiniteCanvasImportUrl,
  findReusableCanvasKey,
  groupIdsEqual,
  probeInfiniteCanvasAvailability,
  resolveHttpBaseUrl,
  resolveInfiniteCanvasBaseUrl,
  selectSmartRoutingGroupIds,
} from '../infiniteCanvas'

describe('selectSmartRoutingGroupIds', () => {
  it('keeps available-group order and drops invalid ids', () => {
    const extra = Array.from({ length: 12 }, (_, index) => ({ id: 10 + index }))
    const groups = [{ id: 3 }, { id: 3 }, { id: 0 }, { id: 8 }, ...extra]
    const ids = selectSmartRoutingGroupIds(groups)
    expect(ids[0]).toBe(3)
    expect(ids[1]).toBe(8)
    expect(ids).toHaveLength(2 + extra.length)
    expect(new Set(ids).size).toBe(ids.length)
  })

  // issue #494：旧后端 position 约束上限是 10，前端不能为了绕过它而截断，
  // 否则画布密钥只绑前 10 个分组，后面的分组永远选不到。
  it('does not truncate when a user can bind more than ten groups', () => {
    const groups = Array.from({ length: 36 }, (_, index) => ({ id: 100 + index }))
    const ids = selectSmartRoutingGroupIds(groups)
    expect(ids).toHaveLength(36)
    expect(ids[0]).toBe(100)
    expect(ids[35]).toBe(135)
  })
})

describe('groupIdsEqual', () => {
  it('compares ordered group lists', () => {
    expect(groupIdsEqual([1, 2], [1, 2])).toBe(true)
    expect(groupIdsEqual([1, 2], [2, 1])).toBe(false)
    expect(groupIdsEqual(undefined, [])).toBe(true)
  })
})

describe('resolveHttpBaseUrl', () => {
  it('always uses the page origin so canvas API calls stay same-origin', () => {
    expect(resolveHttpBaseUrl('https://kedaya.ai/')).toBe('https://kedaya.ai')
    expect(resolveHttpBaseUrl('http://localhost:5173')).toBe('http://localhost:5173')
  })
})

describe('resolveInfiniteCanvasBaseUrl', () => {
  it('stays on the current origin /canvas/ path', () => {
    expect(resolveInfiniteCanvasBaseUrl('https://kedaya.ai')).toBe('https://kedaya.ai/canvas/')
    expect(resolveInfiniteCanvasBaseUrl('https://kedaya.ai/')).toBe('https://kedaya.ai/canvas/')
  })
})

describe('buildInfiniteCanvasImportUrl', () => {
  it('imports credentials against the same origin the sidebar is on', () => {
    const href = buildInfiniteCanvasImportUrl({
      canvasBaseUrl: '/canvas/',
      apiKey: 'sk-test',
      openaiBaseUrl: 'https://kedaya.ai',
      pageOrigin: 'https://kedaya.ai',
      theme: 'dark',
      lang: 'zh-CN',
    })
    const url = new URL(href)
    expect(url.origin).toBe('https://kedaya.ai')
    expect(url.pathname).toBe('/canvas/')
    expect(url.searchParams.get('bootstrap')).toBe('external-v1')
    expect(url.searchParams.get('apiKey')).toBe('sk-test')
    expect(url.searchParams.get('baseUrl')).toBe('https://kedaya.ai')
    expect(url.searchParams.get('theme')).toBe('dark')
    expect(url.searchParams.get('lang')).toBe('zh-CN')
  })
})

describe('findReusableCanvasKey', () => {
  it('prefers an active key with the reserved canvas name', () => {
    const keys = [
      { id: 1, name: INFINITE_CANVAS_KEY_NAME, status: 'inactive', key: 'old' },
      { id: 2, name: INFINITE_CANVAS_KEY_NAME, status: 'active', key: 'live' },
      { id: 3, name: 'other', status: 'active', key: 'nope' },
    ] as ApiKey[]
    expect(findReusableCanvasKey(keys)?.id).toBe(2)
  })
})

describe('probeInfiniteCanvasAvailability', () => {
  it('returns not-installed immediately when HEAD /canvas/ responds with 404 and status header', async () => {
    const fetchMock = vi.fn().mockResolvedValue({
      status: 404,
      headers: { get: (name: string) => (name.toLowerCase() === 'x-infinite-canvas-status' ? 'not-installed' : null) },
    })
    await expect(probeInfiniteCanvasAvailability('https://example.test/canvas/', fetchMock as unknown as typeof fetch))
      .resolves.toBe('not-installed')
    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(fetchMock).toHaveBeenCalledWith('https://example.test/canvas/', expect.objectContaining({
      method: 'HEAD',
      credentials: 'same-origin',
      cache: 'no-store',
    }))
  })

  it('corroborates an unmarked 404 on HEAD with a credential-free GET', async () => {
    const bothNotFound = vi.fn()
      .mockResolvedValueOnce({ status: 404 })
      .mockResolvedValueOnce({ status: 404 })
    await expect(probeInfiniteCanvasAvailability('/canvas/', bothNotFound as unknown as typeof fetch))
      .resolves.toBe('not-installed')
    expect(bothNotFound).toHaveBeenCalledTimes(2)
    expect(bothNotFound).toHaveBeenNthCalledWith(2, '/canvas/', expect.objectContaining({ method: 'GET' }))

    const headRejectedGetOk = vi.fn()
      .mockResolvedValueOnce({ status: 404 })
      .mockResolvedValueOnce({ status: 200 })
    await expect(probeInfiniteCanvasAvailability('/canvas/', headRejectedGetOk as unknown as typeof fetch))
      .resolves.toBe('available')
  })

  it('aborts and fails open when the probe exceeds the timeout', async () => {
    const hangingFetch = vi.fn((_url: string, init?: RequestInit) => new Promise((_resolve, reject) => {
      init?.signal?.addEventListener('abort', () => reject(new Error('aborted')))
    }))
    await expect(probeInfiniteCanvasAvailability('/canvas/', hangingFetch as unknown as typeof fetch, 20))
      .resolves.toBe('available')
  })

  it('treats 200, 405, and network errors as available (fail-open)', async () => {
    const okFetch = vi.fn().mockResolvedValue({ status: 200 })
    const disallowHeadFetch = vi.fn().mockResolvedValue({ status: 405 })
    const errorFetch = vi.fn().mockRejectedValue(new Error('network'))

    await expect(probeInfiniteCanvasAvailability('/canvas/', okFetch as unknown as typeof fetch)).resolves.toBe('available')
    await expect(probeInfiniteCanvasAvailability('/canvas/', disallowHeadFetch as unknown as typeof fetch)).resolves.toBe('available')
    await expect(probeInfiniteCanvasAvailability('/canvas/', errorFetch as unknown as typeof fetch)).resolves.toBe('available')
  })
})
