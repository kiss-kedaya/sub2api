import { buildApiUrl } from '@/api/url'
import { getAppRuntimeContext } from '@runtime/context'

export type ReleaseChangelogCategory = 'feature' | 'improvement' | 'fix' | 'security'

export interface ReleaseChangelogItem {
  category: ReleaseChangelogCategory
  title_zh?: string
  title_en?: string
  detail_zh?: string
  detail_en?: string
}

export interface ReleaseChangelog {
  version?: string
  published_at?: string
  summary_zh?: string
  summary_en?: string
  items: ReleaseChangelogItem[]
}

const VALID_CATEGORIES = new Set<ReleaseChangelogCategory>(['feature', 'improvement', 'fix', 'security'])
const CHANGELOG_TIMEOUT_MS = 10_000

class ChangelogHttpError extends Error {
  status: number

  constructor(status: number, message?: string) {
    super(message || `HTTP ${status}`)
    this.name = 'ChangelogHttpError'
    this.status = status
  }
}

function normalizeCategory(raw: unknown): ReleaseChangelogCategory {
  const value = String(raw ?? '').trim().toLowerCase() as ReleaseChangelogCategory
  return VALID_CATEGORIES.has(value) ? value : 'improvement'
}

function normalizeChangelogPayload(raw: unknown): ReleaseChangelog {
  const source = (raw && typeof raw === 'object' ? raw : {}) as Record<string, unknown>
  const rawItems = Array.isArray(source.items) ? source.items : []
  const items: ReleaseChangelogItem[] = rawItems
    .filter((entry): entry is Record<string, unknown> => Boolean(entry && typeof entry === 'object'))
    .map((entry) => ({
      category: normalizeCategory(entry.category),
      title_zh: typeof entry.title_zh === 'string' ? entry.title_zh.trim() : '',
      title_en: typeof entry.title_en === 'string' ? entry.title_en.trim() : '',
      detail_zh: typeof entry.detail_zh === 'string' ? entry.detail_zh.trim() : '',
      detail_en: typeof entry.detail_en === 'string' ? entry.detail_en.trim() : '',
    }))
    .filter((entry) => Boolean(entry.title_zh || entry.title_en))

  return {
    version: typeof source.version === 'string' ? source.version.trim() : '',
    published_at: typeof source.published_at === 'string' ? source.published_at.trim() : '',
    summary_zh: typeof source.summary_zh === 'string' ? source.summary_zh.trim() : '',
    summary_en: typeof source.summary_en === 'string' ? source.summary_en.trim() : '',
    items,
  }
}

function isSameOriginUrl(url: string): boolean {
  if (!url.startsWith('http://') && !url.startsWith('https://') && !url.startsWith('//')) {
    return true
  }
  if (typeof window === 'undefined') return false
  try {
    return new URL(url, window.location.origin).origin === window.location.origin
  } catch {
    return false
  }
}

function readSameOriginAuthToken(url: string): string {
  if (!isSameOriginUrl(url)) return ''
  const runtime = getAppRuntimeContext()
  if (runtime?.cookieSession) return ''
  try {
    if (typeof localStorage === 'undefined') return ''
    return (localStorage.getItem('auth_token') || '').trim()
  } catch {
    return ''
  }
}

async function requestChangelogUrl(
  url: string,
  options: { bustCache?: boolean; forceNoStore?: boolean },
): Promise<ReleaseChangelog> {
  const headers: Record<string, string> = { Accept: 'application/json' }
  const token = readSameOriginAuthToken(url)
  if (token) {
    headers.Authorization = `Bearer ${token}`
  }

  const controller = typeof AbortController !== 'undefined' ? new AbortController() : null
  const timer = controller
    ? setTimeout(() => {
        controller.abort()
      }, CHANGELOG_TIMEOUT_MS)
    : null

  try {
    const res = await fetch(url, {
      cache: options.forceNoStore || options.bustCache ? 'no-store' : 'default',
      credentials: 'same-origin',
      headers,
      ...(controller ? { signal: controller.signal } : {}),
    })
    if (!res.ok) {
      throw new ChangelogHttpError(res.status)
    }
    const body = (await res.json()) as { code?: unknown; message?: unknown; data?: unknown } & Record<string, unknown>
    if (body && typeof body === 'object' && typeof body.code === 'number' && body.code !== 0) {
      throw new ChangelogHttpError(
        body.code >= 400 && body.code <= 599 ? body.code : 500,
        typeof body.message === 'string' ? body.message : `API ${body.code}`,
      )
    }
    const payload = body && typeof body === 'object' && 'data' in body ? body.data : body
    if (!payload || typeof payload !== 'object' || !('items' in (payload as Record<string, unknown>))) {
      throw new Error('Invalid changelog payload')
    }
    return normalizeChangelogPayload(payload)
  } finally {
    if (timer !== null) {
      clearTimeout(timer)
    }
  }
}

export async function fetchReleaseChangelog(options?: { bustCache?: boolean }): Promise<ReleaseChangelog> {
  const primaryBase = buildApiUrl('/settings/release-changelog')
  const primaryUrl = options?.bustCache ? `${primaryBase}?_=${Date.now()}` : primaryBase

  try {
    return await requestChangelogUrl(primaryUrl, { bustCache: options?.bustCache })
  } catch (err) {
    // Edge pre-auth gates on anonymous sessions may only allow /settings/public before
    // /settings/release-changelog is added to the edge allowlist.
    if (err instanceof ChangelogHttpError && (err.status === 401 || err.status === 403 || err.status === 404)) {
      const fallbackBase = buildApiUrl('/settings/public')
      const fallbackQuery = options?.bustCache ? `changelog=1&_=${Date.now()}` : 'changelog=1'
      return requestChangelogUrl(`${fallbackBase}?${fallbackQuery}`, {
        bustCache: options?.bustCache,
        forceNoStore: true,
      })
    }
    throw err
  }
}
