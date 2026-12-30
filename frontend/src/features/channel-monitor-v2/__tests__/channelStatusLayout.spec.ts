import { describe, expect, it } from 'vitest'
import { buildChannelStatusLayout } from '../channelStatusLayout'

describe('buildChannelStatusLayout', () => {
  it('keeps multi-group platforms as labeled clusters', () => {
    const blocks = buildChannelStatusLayout([
      { platform: 'openai', rows: [{ id: 1 }, { id: 2 }] },
      { platform: 'gemini', rows: [{ id: 3 }, { id: 4 }, { id: 5 }] },
    ])
    expect(blocks).toEqual([
      { kind: 'cluster', platform: 'openai', rows: [{ id: 1 }, { id: 2 }] },
      { kind: 'cluster', platform: 'gemini', rows: [{ id: 3 }, { id: 4 }, { id: 5 }] },
    ])
  })

  it('gathers all single-group platforms into one compact grid after multi-group clusters', () => {
    const blocks = buildChannelStatusLayout([
      { platform: 'openai', rows: [{ id: 1 }, { id: 2 }, { id: 3 }, { id: 4 }] },
      { platform: 'anthropic', rows: [{ id: 5 }] },
      { platform: 'grok', rows: [{ id: 6 }] },
      { platform: 'gemini', rows: [{ id: 7 }, { id: 8 }] },
    ])
    expect(blocks.map(block => block.kind)).toEqual(['cluster', 'cluster', 'compact'])
    expect(blocks[2]).toEqual({
      kind: 'compact',
      items: [
        { platform: 'anthropic', row: { id: 5 } },
        { platform: 'grok', row: { id: 6 } },
      ],
    })
  })

  it('merges non-consecutive single-group platforms across multi-group clusters while preserving order', () => {
    const blocks = buildChannelStatusLayout([
      { platform: 'anthropic', rows: [{ id: 1 }, { id: 2 }] },
      { platform: 'grok', rows: [{ id: 3 }] },
      { platform: 'kimi', rows: [{ id: 4 }] },
      { platform: 'openai', rows: [{ id: 5 }, { id: 6 }] },
      { platform: 'gemini', rows: [{ id: 7 }] },
      { platform: 'deepseek', rows: [{ id: 8 }, { id: 9 }] },
      { platform: 'zhipu', rows: [{ id: 10 }] },
      { platform: 'minimax', rows: [{ id: 11 }] },
    ])
    expect(blocks.map(block => block.kind)).toEqual(['cluster', 'cluster', 'cluster', 'compact'])
    expect(blocks.slice(0, 3).map(block => (block.kind === 'cluster' ? block.platform : ''))).toEqual([
      'anthropic',
      'openai',
      'deepseek',
    ])
    expect(blocks[3]).toEqual({
      kind: 'compact',
      items: [
        { platform: 'grok', row: { id: 3 } },
        { platform: 'kimi', row: { id: 4 } },
        { platform: 'gemini', row: { id: 7 } },
        { platform: 'zhipu', row: { id: 10 } },
        { platform: 'minimax', row: { id: 11 } },
      ],
    })
  })

  it('renders an all-singleton board as one compact grid', () => {
    const blocks = buildChannelStatusLayout([
      { platform: 'anthropic', rows: [{ id: 1 }] },
      { platform: 'grok', rows: [{ id: 2 }] },
      { platform: 'kimi', rows: [{ id: 3 }] },
    ])
    expect(blocks).toHaveLength(1)
    expect(blocks[0]?.kind).toBe('compact')
  })

  it('preserves singleton-first and interleaved section order when preserveSectionOrder is enabled', () => {
    const blocks = buildChannelStatusLayout(
      [
        { platform: 'gemini', rows: [{ id: 1 }] },
        { platform: 'deepseek', rows: [{ id: 2 }] },
        { platform: 'anthropic', rows: [{ id: 3 }, { id: 4 }] },
        { platform: 'openai', rows: [{ id: 5 }] },
        { platform: 'anthropic', rows: [{ id: 6 }, { id: 7 }] },
      ],
      { preserveSectionOrder: true },
    )
    expect(blocks).toEqual([
      {
        kind: 'compact',
        items: [
          { platform: 'gemini', row: { id: 1 } },
          { platform: 'deepseek', row: { id: 2 } },
        ],
      },
      { kind: 'cluster', platform: 'anthropic', rows: [{ id: 3 }, { id: 4 }] },
      {
        kind: 'compact',
        items: [{ platform: 'openai', row: { id: 5 } }],
      },
      { kind: 'cluster', platform: 'anthropic', rows: [{ id: 6 }, { id: 7 }] },
    ])
  })
})
