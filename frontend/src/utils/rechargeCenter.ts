import type { CustomMenuItem } from '@/types'

// Legacy custom menu item ID historically used as the embedded recharge center slot.
export const LEGACY_RECHARGE_CENTER_MENU_ID = '322273f5aaa4d036'

const RECHARGE_CENTER_LABEL_PATTERN =
  /充值|发卡|收银|支付|微信|购卡|买卡|卡密|recharge|top[- ]?up|checkout|alipay|wechat|pay/i

function hasUnsafeUrlChars(value: string): boolean {
  for (let i = 0; i < value.length; i += 1) {
    const code = value.charCodeAt(i)
    if (code < 0x20 || code === 0x7f || code === 0x5c) {
      return true
    }
  }
  return false
}

export type RechargeCenterMenuCandidate = Partial<CustomMenuItem> & {
  url?: string
}

export function isEmbeddableRechargeCenterUrl(
  rawUrl: string | undefined,
  baseHref?: string,
): boolean {
  const baseUrl = rawUrl?.trim() || ''
  if (!baseUrl || hasUnsafeUrlChars(baseUrl)) {
    return false
  }
  const resolvedBase = baseHref ?? (typeof window !== 'undefined' ? window.location.href : 'https://localhost/')
  try {
    const protocol = new URL(baseUrl, resolvedBase).protocol
    return protocol === 'https:' || protocol === 'http:'
  } catch {
    return false
  }
}

/**
 * Resolves the custom menu item(s) eligible to render inside the /purchase
 * Recharge Center tab:
 * 1. Exact legacy ID match (`322273f5aaa4d036`) stays authoritative for full
 *    backward compatibility (and preserves strict rejection when its URL is invalid).
 * 2. Otherwise, pick all user-visible custom menu items with valid http(s) URLs
 *    whose label matches recharge/payment/card-shop keywords (sorted by sort_order).
 * 3. If no label matches those keywords, fall back to the first user-visible
 *    custom menu item with a valid http(s) URL.
 */
export function resolveRechargeCenterItems<T extends RechargeCenterMenuCandidate>(
  items: ReadonlyArray<T> | null | undefined,
  baseHref?: string,
): T[] {
  if (!Array.isArray(items) || items.length === 0) {
    return []
  }

  const legacy = items.find(candidate => candidate?.id === LEGACY_RECHARGE_CENTER_MENU_ID)
  if (legacy) {
    return [legacy]
  }

  const embeddableUserItems = items
    .map((item, index) => ({ item, index }))
    .filter(({ item }) =>
      Boolean(item)
      && item.visibility !== 'admin'
      && isEmbeddableRechargeCenterUrl(item.url, baseHref),
    )
    .sort((a, b) => ((a.item.sort_order ?? 0) - (b.item.sort_order ?? 0)) || (a.index - b.index))
    .map(({ item }) => item)

  if (embeddableUserItems.length === 0) {
    return []
  }

  const keywordMatches = embeddableUserItems.filter(item =>
    RECHARGE_CENTER_LABEL_PATTERN.test(item.label?.trim() || ''),
  )
  if (keywordMatches.length > 0) {
    return keywordMatches
  }

  return embeddableUserItems.slice(0, 1)
}
