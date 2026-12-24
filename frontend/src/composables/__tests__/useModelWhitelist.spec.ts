import { describe, expect, it, vi } from 'vitest'

vi.mock('@/api/admin/accounts', () => ({
  getAntigravityDefaultModelMapping: vi.fn()
}))

import {
  buildModelMappingObject,
  dropMappingsShadowedByWhitelist,
  getModelsByPlatform,
  getPresetMappingsByPlatform,
  mergeUpstreamIdentityMappings,
  reconcileCombinedModelRestrictions,
  splitModelMappingObject,
  type ModelRestrictionConflictWinner
} from '../useModelWhitelist'

describe('useModelWhitelist', () => {
  it('Kimi Coding Plan model options include exact K3.1 IDs', () => {
    for (const platform of ['kimi', 'moonshot']) {
      const models = getModelsByPlatform(platform)
      expect(models).toContain('k3.1-pro')
      expect(models).toContain('k3.1-pro-highspeed')
      expect(models).not.toContain('k3.1')
    }
  })

  it('openai 模型列表包含 GPT-5.4 官方快照', () => {
    const models = getModelsByPlatform('openai')

    expect(models).toContain('gpt-5.4')
    expect(models).toContain('gpt-5.4-mini')
    expect(models).toContain('gpt-5.4-2026-03-05')
    expect(models).toContain('codex-auto-review')
    expect(models).toContain('gpt-5.6')
    expect(models).toContain('gpt-6')
    expect(models).toContain('gpt-6-astra')
    expect(models).toContain('gpt-6.3-astra')
    expect(models).toContain('gpt-6.2-sol')
    expect(models).toContain('gpt-6.2-astra')
    expect(models).toContain('gpt-6.1-sol')
    expect(models).toContain('gpt-6.1-terra')
    expect(models).toContain('gpt-6-sol')
    expect(models).toContain('gpt-6-luna')
  })

  it('openai preset mappings include GPT-6 aliases and Astra', () => {
    expect(getPresetMappingsByPlatform('openai')).toEqual(expect.arrayContaining([
      expect.objectContaining({ label: 'GPT-6.3 Astra', from: 'gpt-6.3-astra', to: 'gpt-6.3-astra' }),
      expect.objectContaining({ label: 'GPT-6.2 Sol', from: 'gpt-6.2-sol', to: 'gpt-6.2-sol' }),
      expect.objectContaining({ label: 'GPT-6.2 Astra', from: 'gpt-6.2-astra', to: 'gpt-6.2-astra' }),
      expect.objectContaining({ label: 'GPT-6.1 Sol', from: 'gpt-6.1-sol', to: 'gpt-6.1-sol' }),
      expect.objectContaining({ label: 'GPT-6.1 Terra', from: 'gpt-6.1-terra', to: 'gpt-6.1-terra' }),
      expect.objectContaining({ label: 'GPT-6', from: 'gpt-6', to: 'gpt-6' }),
      expect.objectContaining({ label: 'GPT-6 Astra', from: 'gpt-6-astra', to: 'gpt-6-astra' })
    ]))
  })

  it('openai 模型列表不再暴露已下线的 ChatGPT 登录 Codex 模型', () => {
    const models = getModelsByPlatform('openai')

    expect(models).not.toContain('gpt-5')
    expect(models).not.toContain('gpt-5.1')
    expect(models).not.toContain('gpt-5.1-codex')
    expect(models).not.toContain('gpt-5.1-codex-max')
    expect(models).not.toContain('gpt-5.1-codex-mini')
    expect(models).not.toContain('gpt-5.2-codex')
  })

  it('antigravity 模型列表包含图片模型兼容项', () => {
    const models = getModelsByPlatform('antigravity')

    expect(models).toContain('gemini-2.5-flash-image')
    expect(models).toContain('gemini-3.1-flash-image')
    expect(models).toContain('gemini-3-pro-image')
  })

  it('Claude 模型列表包含新发布的 Claude 模型', () => {
    expect(getModelsByPlatform('claude')).toContain('claude-fable-5-1')
    expect(getModelsByPlatform('antigravity')).toContain('claude-fable-5-1')
    expect(getModelsByPlatform('claude')).toContain('claude-fable-5')
    expect(getModelsByPlatform('antigravity')).toContain('claude-fable-5')
    expect(getModelsByPlatform('claude')).toContain('claude-opus-4-8')
    expect(getModelsByPlatform('antigravity')).toContain('claude-opus-4-8')
  })

  it('xAI 模型列表包含 Grok 4.5 官方模型和别名', () => {
    const models = getModelsByPlatform('grok')

    expect(models).toContain('grok-4.7')
    expect(models).toContain('grok-4.7-build-fast')
    expect(models).toContain('grok-4.7-latest')
    expect(models).toContain('grok-4.7-build')
    expect(models).toContain('grok-4.6')
    expect(models).toContain('grok-4.6-latest')
    expect(models).toContain('grok-4.5')
    expect(models).toContain('grok-4.5-latest')
    expect(models).toContain('grok-build-latest')
    expect(models).toContain('grok-imagine-image-2.0')
    expect(models).toContain('grok-imagine-video-1.5')

    expect(getPresetMappingsByPlatform('grok')).toEqual(expect.arrayContaining([
      expect.objectContaining({ label: 'Grok 4.7', from: 'grok-4.7', to: 'grok-4.7' }),
      expect.objectContaining({ label: 'Grok Latest', from: 'grok-latest', to: 'grok-4.6' }),
    ]))
  })

  it('combined 模式支持 Grok 4.5 官方别名映射', () => {
    const mapping = buildModelMappingObject(
      'combined',
      ['grok-4.5'],
      [
        { from: 'grok-latest', to: 'grok-4.5' },
        { from: 'grok-4.5-latest', to: 'grok-4.5' },
        { from: 'grok-build-latest', to: 'grok-4.5' }
      ]
    )

    expect(mapping).toEqual({
      'grok-4.5': 'grok-4.5',
      'grok-latest': 'grok-4.5',
      'grok-4.5-latest': 'grok-4.5',
      'grok-build-latest': 'grok-4.5'
    })
  })

  it('grok 模型列表包含 Composer 默认项和兼容别名', () => {
    const models = getModelsByPlatform('grok')

    expect(models).toContain('grok-composer-2.5-fast')
    expect(models).not.toContain('grok-composer')
    expect(models).toContain('composer-2.5')
  })

  it('gemini 模型列表包含原生生图模型', () => {
    const models = getModelsByPlatform('gemini')

    expect(models).toContain('gemini-2.5-flash-image')
    expect(models).toContain('gemini-3.1-flash-image')
    expect(models.indexOf('gemini-3.1-flash-image')).toBeLessThan(models.indexOf('gemini-2.0-flash'))
    expect(models.indexOf('gemini-2.5-flash-image')).toBeLessThan(models.indexOf('gemini-2.5-flash'))
  })

  it('antigravity 模型列表会把新的 Gemini 图片模型排在前面', () => {
    const models = getModelsByPlatform('antigravity')

    expect(models.indexOf('gemini-3.1-flash-image')).toBeLessThan(models.indexOf('gemini-2.5-flash'))
    expect(models.indexOf('gemini-2.5-flash-image')).toBeLessThan(models.indexOf('gemini-2.5-flash-lite'))
  })

  it('antigravity 模型列表包含 Gemini 3.1 Pro 通用别名', () => {
    const models = getModelsByPlatform('antigravity')

    expect(models).toContain('gemini-3.1-pro')
  })

  it('whitelist 模式会忽略通配符条目', () => {
    const mapping = buildModelMappingObject('whitelist', ['claude-*', 'gemini-3.1-flash-image'], [])
    expect(mapping).toEqual({
      'gemini-3.1-flash-image': 'gemini-3.1-flash-image'
    })
  })

  it('whitelist 模式会保留 GPT-5.4 官方快照的精确映射', () => {
    const mapping = buildModelMappingObject('whitelist', ['gpt-5.4-2026-03-05'], [])

    expect(mapping).toEqual({
      'gpt-5.4-2026-03-05': 'gpt-5.4-2026-03-05'
    })
  })

  it('whitelist keeps GPT-5.4 mini exact mappings', () => {
    const mapping = buildModelMappingObject('whitelist', ['gpt-5.4-mini'], [])

    expect(mapping).toEqual({
      'gpt-5.4-mini': 'gpt-5.4-mini'
    })
  })

  it('combined 模式会同时保留白名单身份映射和模型映射', () => {
    const mapping = buildModelMappingObject(
      'combined',
      ['gpt-5.4', 'claude-*'],
      [
        { from: 'gpt-latest', to: 'gpt-5.4' },
        { from: 'gpt-5.4', to: 'gpt-5.4-mini' }
      ]
    )

    expect(mapping).toEqual({
      'gpt-5.4': 'gpt-5.4-mini',
      'gpt-latest': 'gpt-5.4'
    })
  })

  it('splitModelMappingObject 会把身份映射还原成白名单，其余保留为映射', () => {
    const parsed = splitModelMappingObject({
      'gpt-5.4': 'gpt-5.4',
      'gpt-latest': 'gpt-5.4',
      ' ': 'gpt-empty',
      broken: 123
    })

    expect(parsed).toEqual({
      allowedModels: ['gpt-5.4'],
      modelMappings: [{ from: 'gpt-latest', to: 'gpt-5.4' }]
    })
  })

  it('mergeUpstreamIdentityMappings 只补缺失的 from，不覆盖已有映射', () => {
    const result = mergeUpstreamIdentityMappings(
      [{ from: 'gpt-latest', to: 'gpt-5.4' }, { from: '  ', to: 'ignored' }],
      [' gpt-5.4 ', 'gpt-latest', 'gemini-3.8-flash', '']
    )

    expect(result.added).toBe(2)
    expect(result.mappings).toEqual([
      { from: 'gpt-latest', to: 'gpt-5.4' },
      { from: '  ', to: 'ignored' },
      { from: 'gpt-5.4', to: 'gpt-5.4' },
      { from: 'gemini-3.8-flash', to: 'gemini-3.8-flash' }
    ])
  })
})

describe('dropMappingsShadowedByWhitelist', () => {
  it('keeps the visible whitelist authoritative when a stale mapping shares its key', () => {
    const mappings = [
      { from: 'claude-opus-4-5', to: 'claude-opus-4-5-20251101' },
      { from: 'claude-sonnet-4-6', to: 'claude-sonnet-5' }
    ]
    expect(dropMappingsShadowedByWhitelist(['claude-opus-4-5'], mappings)).toEqual([
      { from: 'claude-sonnet-4-6', to: 'claude-sonnet-5' }
    ])
  })

  it('returns the mappings untouched when the whitelist is empty', () => {
    const mappings = [{ from: 'claude-opus-4-5', to: 'claude-opus-4-5-20251101' }]
    expect(dropMappingsShadowedByWhitelist([], mappings)).toBe(mappings)
  })
})

describe('reconcileCombinedModelRestrictions', () => {
  it('lets a newly added mapping override a same-name whitelist entry (Issue #1417)', () => {
    const winners = new Map<string, ModelRestrictionConflictWinner>([
      ['deepseek-flash', 'mapping']
    ])
    const reconciled = reconcileCombinedModelRestrictions(
      ['DeepSeek-v4.1-flash1214', 'deepseek-flash'],
      [{ from: 'deepseek-flash', to: 'DeepSeek-v4.1-flash1214' }],
      winners,
      'whitelist'
    )
    expect(reconciled).toEqual({
      allowedModels: ['DeepSeek-v4.1-flash1214'],
      mappings: [{ from: 'deepseek-flash', to: 'DeepSeek-v4.1-flash1214' }]
    })
    expect(
      buildModelMappingObject('combined', reconciled.allowedModels, reconciled.mappings)
    ).toEqual({
      'DeepSeek-v4.1-flash1214': 'DeepSeek-v4.1-flash1214',
      'deepseek-flash': 'DeepSeek-v4.1-flash1214'
    })
  })

  it('keeps a freshly whitelisted model authoritative over a stale mapping while preserving other mappings', () => {
    const winners = new Map<string, ModelRestrictionConflictWinner>([
      ['claude-opus-4-5', 'whitelist']
    ])
    const reconciled = reconcileCombinedModelRestrictions(
      ['claude-opus-4-5'],
      [
        { from: 'claude-opus-4-5', to: 'claude-opus-4-5-20251101' },
        { from: 'claude-sonnet-4-6', to: 'claude-sonnet-5' }
      ],
      winners,
      'mapping'
    )
    expect(reconciled).toEqual({
      allowedModels: ['claude-opus-4-5'],
      mappings: [{ from: 'claude-sonnet-4-6', to: 'claude-sonnet-5' }]
    })
  })

  it('ignores invalid mappings so an incomplete/wildcard target never drops a valid whitelist entry', () => {
    const winners = new Map<string, ModelRestrictionConflictWinner>([
      ['deepseek-flash', 'mapping']
    ])
    const reconciled = reconcileCombinedModelRestrictions(
      ['deepseek-flash'],
      [{ from: 'deepseek-flash', to: 'bad-*' }],
      winners,
      'mapping'
    )
    expect(reconciled.allowedModels).toEqual(['deepseek-flash'])
  })
})
