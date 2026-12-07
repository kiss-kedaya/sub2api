import type { ApiKey, Group } from '@/types'

export const INFINITE_CANVAS_KEY_NAME = 'Infinite Canvas'
export const INFINITE_CANVAS_PATH = '/canvas/'

export function selectSmartRoutingGroupIds(groups: Array<Pick<Group, 'id'>>): number[] {
  const seen = new Set<number>()
  const ids: number[] = []
  for (const group of groups) {
    if (!Number.isInteger(group.id) || group.id <= 0 || seen.has(group.id)) continue
    seen.add(group.id)
    ids.push(group.id)
  }
  return ids
}

export function groupIdsEqual(left: number[] | undefined, right: number[]): boolean {
  const a = left ?? []
  if (a.length !== right.length) return false
  return a.every((id, index) => id === right[index])
}

export function resolveHttpBaseUrl(pageOrigin: string): string {
  return String(pageOrigin || '').trim().replace(/\/+$/, '')
}

export function resolveInfiniteCanvasBaseUrl(pageOrigin: string): string {
  const origin = resolveHttpBaseUrl(pageOrigin)
  if (!origin) return INFINITE_CANVAS_PATH
  return `${origin}${INFINITE_CANVAS_PATH}`
}

export function buildInfiniteCanvasImportUrl(options: {
  canvasBaseUrl: string
  apiKey: string
  openaiBaseUrl: string
  pageOrigin: string
  theme?: 'light' | 'dark'
  lang?: string
}): string {
  const url = new URL(options.canvasBaseUrl, `${options.pageOrigin || 'http://localhost'}/`)
  // Invalidate old iframe HTML whose inline bootstrap is incompatible with CSP.
  url.searchParams.set('bootstrap', 'external-v1')
  url.searchParams.set('apiKey', options.apiKey)
  url.searchParams.set('baseUrl', options.openaiBaseUrl)
  if (options.theme) {
    url.searchParams.set('theme', options.theme)
  }
  if (options.lang) {
    url.searchParams.set('lang', options.lang)
  }
  return url.toString()
}

export function findReusableCanvasKey(keys: ApiKey[], name = INFINITE_CANVAS_KEY_NAME): ApiKey | undefined {
  const matches = keys.filter((key) => key.name === name)
  return matches.find(isUsableCanvasKey) ?? matches[0]
}

export function isUsableCanvasKey(key: ApiKey): boolean {
  return key.status === 'active'
    && (!key.expires_at || new Date(key.expires_at).getTime() > Date.now())
    && !(key.quota > 0 && key.quota_used >= key.quota)
}

export type InfiniteCanvasAvailability = 'available' | 'not-installed'

const DEFAULT_CANVAS_PROBE_TIMEOUT_MS = 3000

/**
 * Probe same-origin /canvas/ availability before creating or rotating an API key
 * or mounting the iframe.
 * - Uses a bounded timeout (AbortController) so a slow/hanging proxy never stalls
 *   the loading screen (fail-open to 'available' on timeout or network error).
 * - Immediately treats HTTP 404 with `X-Infinite-Canvas-Status: not-installed` as
 *   not-installed; for an unmarked 404 on HEAD, corroborates with a credential-free
 *   GET so a proxy that rejects HEAD with 404 while serving GET still works.
 */
export async function probeInfiniteCanvasAvailability(
  canvasBaseUrl: string,
  fetchImpl: typeof fetch | undefined = typeof globalThis.fetch === 'function' ? globalThis.fetch : undefined,
  timeoutMs = DEFAULT_CANVAS_PROBE_TIMEOUT_MS,
): Promise<InfiniteCanvasAvailability> {
  if (!fetchImpl || !canvasBaseUrl) return 'available'
  const controller = typeof AbortController === 'function' ? new AbortController() : undefined
  const timer = controller && timeoutMs > 0
    ? setTimeout(() => controller.abort(), timeoutMs)
    : undefined
  const reqInit = (method: 'HEAD' | 'GET'): RequestInit => ({
    method,
    credentials: 'same-origin',
    cache: 'no-store',
    ...(controller ? { signal: controller.signal } : {}),
  })
  try {
    const headResponse = await fetchImpl(canvasBaseUrl, reqInit('HEAD'))
    if (headResponse.status !== 404) {
      return 'available'
    }
    const statusMarker = headResponse.headers?.get?.('x-infinite-canvas-status')?.toLowerCase()
    if (statusMarker === 'not-installed') {
      return 'not-installed'
    }
    const getResponse = await fetchImpl(canvasBaseUrl, reqInit('GET'))
    return getResponse.status === 404 ? 'not-installed' : 'available'
  } catch {
    // Fail open when probing times out, is blocked, or is unavailable in test environments.
    return 'available'
  } finally {
    if (timer !== undefined) {
      clearTimeout(timer)
    }
  }
}
