import type { MonitorMatrixRow, MonitorMetric, MonitorRange } from '@/api/channelMonitorV2'
import { metricHasCacheSamples } from './monitorFormat'

export type MonitorCardSortMode = 'default' | 'availability_desc' | 'ttft_asc' | 'cache_desc'

export const MONITOR_CARD_SORT_MODES: readonly MonitorCardSortMode[] = [
  'default',
  'availability_desc',
  'ttft_asc',
  'cache_desc',
]

export const MONITOR_RANGES: readonly MonitorRange[] = ['90m', '24h', '7d', '30d']

export function isMonitorCardSortMode(value: unknown): value is MonitorCardSortMode {
  return typeof value === 'string' && (MONITOR_CARD_SORT_MODES as readonly string[]).includes(value)
}

export function isMonitorRange(value: unknown): value is MonitorRange {
  return typeof value === 'string' && (MONITOR_RANGES as readonly string[]).includes(value)
}

// Mirrors ChannelMonitorV3Card's displayed metric selection so sorted card order
// matches the exact numbers rendered on each card.
export function resolveMonitorRowLatestMetrics(row: MonitorMatrixRow): MonitorMetric {
  let latestStart = Number.NEGATIVE_INFINITY
  let latestMetric: MonitorMetric | null = null
  for (const bucket of row.buckets ?? []) {
    if (!bucket.bucket_start || !bucket.metrics) continue
    const parsed = Date.parse(bucket.bucket_start)
    if (Number.isFinite(parsed) && parsed >= latestStart) {
      latestStart = parsed
      latestMetric = bucket.metrics
    }
  }
  return latestMetric ?? row.metrics
}

export function sortPlatformSectionRows(
  rows: MonitorMatrixRow[],
  sortMode: MonitorCardSortMode,
  fallbackCompare: (a: MonitorMatrixRow, b: MonitorMatrixRow) => number,
): MonitorMatrixRow[] {
  if (sortMode === 'default' || rows.length <= 1) return rows

  const availabilityScore = (row: MonitorMatrixRow): number => {
    const m = resolveMonitorRowLatestMetrics(row)
    if (!m || m.has_samples === false || !Number.isFinite(m.error_rate)) return -1
    return 1 - m.error_rate
  }

  const ttftScore = (row: MonitorMatrixRow): number => {
    const m = resolveMonitorRowLatestMetrics(row)
    const p50 = m?.ttft?.p50_ms
    if (!m || m.has_samples === false || typeof p50 !== 'number' || !Number.isFinite(p50) || p50 <= 0) {
      return Number.POSITIVE_INFINITY
    }
    return p50
  }

  const cacheScore = (row: MonitorMatrixRow): number => {
    const m = resolveMonitorRowLatestMetrics(row)
    if (!m || m.has_samples === false || !metricHasCacheSamples(m) || !Number.isFinite(m.cache_rate)) return -1
    return m.cache_rate
  }

  return [...rows].sort((a, b) => {
    if (sortMode === 'availability_desc') {
      const sa = availabilityScore(a)
      const sb = availabilityScore(b)
      if (sa !== sb) return sb - sa
    } else if (sortMode === 'ttft_asc') {
      const sa = ttftScore(a)
      const sb = ttftScore(b)
      if (sa !== sb) return sa < sb ? -1 : 1
    } else if (sortMode === 'cache_desc') {
      const sa = cacheScore(a)
      const sb = cacheScore(b)
      if (sa !== sb) return sb - sa
    }
    return fallbackCompare(a, b)
  })
}

export type ChannelStatusPlatformSection<T> = {
  platform: string
  rows: T[]
}

export type ChannelStatusLayoutBlock<T> =
  | { kind: 'cluster'; platform: string; rows: T[] }
  | { kind: 'compact'; items: Array<{ platform: string; row: T }> }

export interface BuildChannelStatusLayoutOptions {
  /**
   * When true, preserve the exact relative order of sections instead of deferring
   * all single-group platforms after multi-group clusters. Consecutive single-group
   * sections still share a compact grid in place without crossing cluster boundaries.
   */
  preserveSectionOrder?: boolean
}

// Platforms with 2+ groups keep a labeled full-width cluster. By default, all
// single-group platforms are consolidated into one shared compact grid after
// clusters so solitary cards are never orphaned on separate rows. When
// `preserveSectionOrder` is enabled (explicit tenant display_order), single-group
// runs flush in place to strictly honor custom ranking.
export function buildChannelStatusLayout<T>(
  sections: ChannelStatusPlatformSection<T>[],
  options: BuildChannelStatusLayoutOptions = {},
): ChannelStatusLayoutBlock<T>[] {
  const blocks: ChannelStatusLayoutBlock<T>[] = []
  let compact: Array<{ platform: string; row: T }> = []
  const preserveOrder = Boolean(options.preserveSectionOrder)

  for (const section of sections) {
    if (section.rows.length >= 2) {
      if (preserveOrder && compact.length > 0) {
        blocks.push({ kind: 'compact', items: compact })
        compact = []
      }
      blocks.push({ kind: 'cluster', platform: section.platform, rows: section.rows })
    } else if (section.rows.length === 1) {
      compact.push({ platform: section.platform, row: section.rows[0] })
    }
  }

  if (compact.length > 0) {
    blocks.push({ kind: 'compact', items: compact })
  }
  return blocks
}

export function channelStatusLayoutBlockKey<T>(block: ChannelStatusLayoutBlock<T>, index: number): string {
  if (block.kind === 'cluster') return `cluster:${index}:${block.platform}`
  return `compact:${index}:${block.items.map(item => item.platform).join('|')}`
}
