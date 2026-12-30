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
