import { buildApiUrl } from '@/api/url'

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

export async function fetchReleaseChangelog(options?: { bustCache?: boolean }): Promise<ReleaseChangelog> {
  const baseUrl = buildApiUrl('/settings/release-changelog')
  const url = options?.bustCache ? `${baseUrl}?_=${Date.now()}` : baseUrl
  const res = await fetch(url, {
    cache: options?.bustCache ? 'no-store' : 'default',
    credentials: 'same-origin',
    headers: { Accept: 'application/json' },
  })
  if (!res.ok) {
    throw new Error(`HTTP ${res.status}`)
  }
  const body = (await res.json()) as { data?: unknown } & Record<string, unknown>
  const payload = body && typeof body === 'object' && 'data' in body ? body.data : body
  return normalizeChangelogPayload(payload)
}
