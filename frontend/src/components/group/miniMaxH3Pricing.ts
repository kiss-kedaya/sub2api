export type MiniMaxH3Pricing = Record<string, Record<string, number | string | null>>
export type MiniMaxH3PricingMode = 'per_second' | 'flat_per_request' | 'per_request'

const FIXED_REQUEST_KEY_RE = /^request_([1-9]|[12][0-9]|30)s$/
const MINIMAX_H3_RESOLUTION_KEYS = new Set(['480p', '768p', '1080p'])

function isMiniMaxH3ScalarKey(key: string): boolean {
  return key === 'per_second' || key === 'per_request' || FIXED_REQUEST_KEY_RE.test(key)
}

function extractMiniMaxH3ResolutionTiers(
  tariff?: Record<string, number | string | null>
): Record<string, number | string | null> {
  const preserved: Record<string, number | string | null> = {}
  if (!tariff) return preserved
  for (const [rawKey, value] of Object.entries(tariff)) {
    const key = rawKey.trim().toLowerCase()
    if (MINIMAX_H3_RESOLUTION_KEYS.has(key) && value !== null && value !== undefined && value !== '') {
      preserved[key] = value
    }
  }
  return preserved
}

function selectPrimaryMiniMaxH3ScalarEntry(
  entries: Array<[string, number | string | null]>
): [string, number | string | null] | null {
  if (entries.length === 0) return null
  const perSecond = entries.find(([key]) => key === 'per_second')
  if (perSecond) return perSecond
  const perRequest = entries.find(([key]) => key === 'per_request')
  if (perRequest) return perRequest
  const fixed = [...entries]
    .filter(([key]) => FIXED_REQUEST_KEY_RE.test(key))
    .sort(([a], [b]) => Number(a.slice(8, -1)) - Number(b.slice(8, -1)))
  return fixed[0] ?? entries[0] ?? null
}

function extractPreservedSiblingScalars(
  tariff: Record<string, number | string | null> | undefined,
  excludeKey: string | null
): Record<string, number | string | null> {
  const preserved: Record<string, number | string | null> = {}
  if (!tariff) return preserved
  for (const [rawKey, value] of Object.entries(tariff)) {
    const key = rawKey.trim().toLowerCase()
    if (!isMiniMaxH3ScalarKey(key) || key === excludeKey) continue
    if (value !== null && value !== undefined && value !== '') {
      preserved[key] = value
    }
  }
  return preserved
}

export function readMiniMaxH3Price(prices: MiniMaxH3Pricing) {
  const tariff = prices['minimax-h3'] ?? {}
  const entries = Object.entries(tariff)
    .map(([rawKey, value]): [string, number | string | null] => [rawKey.trim().toLowerCase(), value])
    .filter(([key]) => isMiniMaxH3ScalarKey(key))
  const selected = selectPrimaryMiniMaxH3ScalarEntry(entries)
  const [key, value] = selected ?? ['per_second', null]
  const mode: MiniMaxH3PricingMode =
    key === 'per_second' ? 'per_second' : key === 'per_request' ? 'flat_per_request' : 'per_request'
  return {
    enabled: entries.length > 0,
    mode,
    seconds: mode === 'per_request' ? Number(key.slice(8, -1)) : 5,
    price: value,
    sourceKey: selected ? selected[0] : null
  }
}

export function writeMiniMaxH3Price(
  prices: MiniMaxH3Pricing,
  settings: Omit<ReturnType<typeof readMiniMaxH3Price>, 'sourceKey'> & { sourceKey?: string | null }
): MiniMaxH3Pricing {
  const next = { ...prices }
  const currentTariff = prices['minimax-h3']
  const activeSourceKey =
    settings.sourceKey !== undefined ? settings.sourceKey : readMiniMaxH3Price(prices).sourceKey
  const preservedResolutions = extractMiniMaxH3ResolutionTiers(currentTariff)
  const preservedScalars = extractPreservedSiblingScalars(currentTariff, activeSourceKey)
  delete next['minimax-h3']
  if (!settings.enabled) {
    // Preserve API-configured resolution tiers (480p/768p/1080p) and untouched
    // sibling scalar tariffs (e.g. request_5s/request_10s) so toggling never wipes them.
    const remaining = { ...preservedResolutions, ...preservedScalars }
    if (Object.keys(remaining).length > 0) {
      next['minimax-h3'] = remaining
    }
    return next
  }
  const key =
    settings.mode === 'per_second'
      ? 'per_second'
      : settings.mode === 'flat_per_request'
        ? 'per_request'
        : `request_${settings.seconds}s`
  // Preserve the editable empty value for normal form validation. Saving an
  // incomplete price never creates a free tariff silently.
  next['minimax-h3'] = { ...preservedResolutions, ...preservedScalars, [key]: settings.price }
  return next
}
