export type ChannelStatusPlatformSection<T> = {
  platform: string
  rows: T[]
}

export type ChannelStatusLayoutBlock<T> =
  | { kind: 'cluster'; platform: string; rows: T[] }
  | { kind: 'compact'; items: Array<{ platform: string; row: T }> }

// Platforms with 2+ groups keep a labeled full-width cluster. All single-group
// platforms are consolidated into one shared compact grid (preserving their
// relative order) so solitary cards are never orphaned on separate rows between
// multi-group clusters.
export function buildChannelStatusLayout<T>(
  sections: ChannelStatusPlatformSection<T>[],
): ChannelStatusLayoutBlock<T>[] {
  const blocks: ChannelStatusLayoutBlock<T>[] = []
  const compact: Array<{ platform: string; row: T }> = []

  for (const section of sections) {
    if (section.rows.length >= 2) {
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
  if (block.kind === 'cluster') return `cluster:${block.platform}`
  return `compact:${index}:${block.items.map(item => item.platform).join('|')}`
}
