import type { GroupPlatform } from '@/types'

export const DEFAULT_KEY_PROVIDER_ORDER = ['anthropic', 'openai', 'cn', 'other'] as const

export type KeyProvider = (typeof DEFAULT_KEY_PROVIDER_ORDER)[number]

export interface KeyProviderMeta {
  value: KeyProvider
  icons: GroupPlatform[]
}

const KEY_PROVIDER_SET: ReadonlySet<string> = new Set(DEFAULT_KEY_PROVIDER_ORDER)

const CN_KEYWORD_RE = /(\bqwen(?:[-_.]?\d+(?:\.\d+)*)?\b|千问|通义|国模|国产|deepseek|kimi|智谱|\bglm\b|glm[-_\d]|minimax|豆包|doubao)/i
const WESTERN_VENDOR_KEYWORD_RE = /(openai|\bgpt\b|codex|claude|anthropic|gemini|grok)/i

/**
 * Classifies a group's platform (and optional display name) into one of the four
 * Create API Key provider tabs.
 *
 * Explicit Chinese-model platforms (`kimi`, `zhipu`, `deepseek`, `minimax`, `qwen`)
 * always route to `'cn'`. For OpenAI-compatible or composite groups whose name
 * clearly targets Chinese models / Qwen (e.g. "国模全家桶低缓存", "Qwen 官key")
 * without mentioning Western vendors, also classify under `'cn'` so users find
 * them cleanly alongside other domestic model groups.
 */
export function keyProviderForPlatform(
  platform: GroupPlatform | string | null | undefined,
  groupName?: string | null,
): KeyProvider {
  const normalized = (platform || '').trim().toLowerCase()
  switch (normalized) {
    case 'kimi':
    case 'zhipu':
    case 'deepseek':
    case 'minimax':
    case 'qwen':
      return 'cn'
    case 'anthropic':
      return 'anthropic'
    case 'openai': {
      const name = (groupName || '').trim()
      if (name && CN_KEYWORD_RE.test(name) && !WESTERN_VENDOR_KEYWORD_RE.test(name)) {
        return 'cn'
      }
      return 'openai'
    }
    case 'composite': {
      const name = (groupName || '').trim()
      if (name && CN_KEYWORD_RE.test(name) && !WESTERN_VENDOR_KEYWORD_RE.test(name)) {
        return 'cn'
      }
      return 'other'
    }
    default:
      return 'other'
  }
}

export function keyProviderForGroup(group: {
  platform: GroupPlatform | string | null | undefined
  name?: string | null
}): KeyProvider {
  return keyProviderForPlatform(group.platform, group.name)
}

/**
 * Normalizes a persisted provider tab order against the allowlist, deduplicating
 * entries and appending any omitted default tabs so no provider tab can disappear.
 */
export function normalizeKeyProviderOrder(order?: readonly string[] | null): KeyProvider[] {
  const result: KeyProvider[] = []
  const seen = new Set<KeyProvider>()

  if (Array.isArray(order)) {
    for (const raw of order) {
      const normalized = typeof raw === 'string' ? raw.trim().toLowerCase() : ''
      if (KEY_PROVIDER_SET.has(normalized)) {
        const key = normalized as KeyProvider
        if (!seen.has(key)) {
          seen.add(key)
          result.push(key)
        }
      }
    }
  }

  for (const fallback of DEFAULT_KEY_PROVIDER_ORDER) {
    if (!seen.has(fallback)) {
      seen.add(fallback)
      result.push(fallback)
    }
  }

  return result
}

export function orderKeyProviders<T extends { value: KeyProvider }>(
  providers: readonly T[],
  order?: readonly string[] | null,
): T[] {
  const byKey = new Map<KeyProvider, T>()
  for (const item of providers) {
    byKey.set(item.value, item)
  }
  const normalizedOrder = normalizeKeyProviderOrder(order)
  const ordered: T[] = []
  for (const key of normalizedOrder) {
    const item = byKey.get(key)
    if (item) ordered.push(item)
  }
  return ordered
}

export function isDefaultKeyProviderOrder(order?: readonly string[] | null): boolean {
  const normalized = normalizeKeyProviderOrder(order)
  return DEFAULT_KEY_PROVIDER_ORDER.every((key, idx) => normalized[idx] === key)
}

/**
 * Picks the first available group belonging to the highest-priority available
 * provider tab in `orderedProviders`. Falls back to the first group overall.
 */
export function pickDefaultGroupForOrderedProviders<
  T extends { id: number; platform: GroupPlatform | string; name?: string | null },
>(groups: readonly T[], orderedProviders: readonly { value: KeyProvider }[]): T | null {
  if (groups.length === 0) return null
  for (const provider of orderedProviders) {
    const match = groups.find((group) => keyProviderForGroup(group) === provider.value)
    if (match) return match
  }
  return groups[0] ?? null
}
