/**
 * Lightweight registry mapping normalized route paths to read-only data prefetchers.
 *
 * Used by `useRouteIntentPrefetch` on pointerdown and debounced hover intent so route
 * data is already warm in `viewCache` by the time click navigation resolves.
 */

export type RouteDataPrefetcher = () => Promise<void> | void

const PREFETCH_COOLDOWN_MS = 5_000

const prefetchers = new Map<string, RouteDataPrefetcher>()
const lastTriggeredAt = new Map<string, number>()
const inflightPaths = new Set<string>()

export function normalizeRoutePrefetchPath(rawPath: string): string {
  const trimmed = rawPath.trim()
  if (!trimmed) return '/'

  const withoutQueryOrHash = trimmed.split(/[?#]/, 1)[0] || '/'
  const withLeadingSlash = withoutQueryOrHash.startsWith('/')
    ? withoutQueryOrHash
    : `/${withoutQueryOrHash}`

  const withoutTrailingSlashes = withLeadingSlash.replace(/\/+$/, '')
  return withoutTrailingSlashes || '/'
}

export function registerRouteDataPrefetcher(
  path: string,
  prefetcher: RouteDataPrefetcher
): void {
  const normalized = normalizeRoutePrefetchPath(path)
  prefetchers.set(normalized, prefetcher)
}

export function triggerRouteDataPrefetch(path: string): void {
  const normalized = normalizeRoutePrefetchPath(path)
  const prefetcher = prefetchers.get(normalized)
  if (!prefetcher) return

  if (inflightPaths.has(normalized)) return

  const now = Date.now()
  const lastRun = lastTriggeredAt.get(normalized)
  if (lastRun !== undefined && now - lastRun < PREFETCH_COOLDOWN_MS) {
    return
  }

  lastTriggeredAt.set(normalized, now)
  inflightPaths.add(normalized)

  try {
    void Promise.resolve(prefetcher())
      .catch(() => undefined)
      .finally(() => {
        inflightPaths.delete(normalized)
      })
  } catch {
    inflightPaths.delete(normalized)
  }
}

export function resetRouteDataPrefetchCooldowns(): void {
  lastTriggeredAt.clear()
  inflightPaths.clear()
}

export function _resetRoutePrefetchRegistryForTests(): void {
  prefetchers.clear()
  lastTriggeredAt.clear()
  inflightPaths.clear()
}
