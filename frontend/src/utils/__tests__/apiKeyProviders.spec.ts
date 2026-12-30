import { describe, expect, it } from 'vitest'
import {
  DEFAULT_KEY_PROVIDER_ORDER,
  isDefaultKeyProviderOrder,
  keyProviderForGroup,
  keyProviderForPlatform,
  normalizeKeyProviderOrder,
  orderKeyProviders,
  pickDefaultGroupForOrderedProviders,
} from '@/utils/apiKeyProviders'

describe('apiKeyProviders', () => {
  it('routes explicit CN platforms and CN/Qwen-named OpenAI/composite groups to cn without misclassifying Western vendors', () => {
    expect(keyProviderForPlatform('deepseek')).toBe('cn')
    expect(keyProviderForPlatform('kimi')).toBe('cn')
    expect(keyProviderForPlatform('zhipu')).toBe('cn')
    expect(keyProviderForPlatform('minimax')).toBe('cn')
    expect(keyProviderForPlatform('qwen')).toBe('cn')

    // Screenshot cases: 「国模全家桶低缓存」, 「Qwen 官key」, and versioned Qwen suffixes
    expect(keyProviderForGroup({ platform: 'composite', name: '国模全家桶低缓存' })).toBe('cn')
    expect(keyProviderForGroup({ platform: 'openai', name: 'Qwen 官key' })).toBe('cn')
    expect(keyProviderForGroup({ platform: 'openai', name: 'Qwen3 官key' })).toBe('cn')
    expect(keyProviderForGroup({ platform: 'openai', name: 'Qwen2.5-Max 专线' })).toBe('cn')
    expect(keyProviderForGroup({ platform: 'composite', name: 'Qwen-2.5 极速组' })).toBe('cn')
    expect(keyProviderForGroup({ platform: 'openai', name: '通义千问专线' })).toBe('cn')
    expect(keyProviderForGroup({ platform: 'composite', name: 'DeepSeek + GLM 低价组' })).toBe('cn')

    // Keep Western or mixed Western+CN groups under their primary tab
    expect(keyProviderForGroup({ platform: 'openai', name: 'GPT-5 Codex' })).toBe('openai')
    expect(keyProviderForGroup({ platform: 'openai', name: 'OpenAI + Qwen Hybrid' })).toBe('openai')
    expect(keyProviderForGroup({ platform: 'openai', name: 'GPT + Qwen3 Mix' })).toBe('openai')
    expect(keyProviderForGroup({ platform: 'composite', name: 'Combined' })).toBe('other')
    expect(keyProviderForGroup({ platform: 'composite', name: 'Claude + DeepSeek Mix' })).toBe('other')
    expect(keyProviderForGroup({ platform: 'anthropic', name: 'Claude Pro' })).toBe('anthropic')
    expect(keyProviderForGroup({ platform: 'gemini', name: 'Gemini 2.5' })).toBe('other')
  })

  it('normalizes and orders provider tabs while always appending omitted defaults', () => {
    expect(normalizeKeyProviderOrder([])).toEqual([...DEFAULT_KEY_PROVIDER_ORDER])
    expect(normalizeKeyProviderOrder(undefined)).toEqual([...DEFAULT_KEY_PROVIDER_ORDER])
    expect(normalizeKeyProviderOrder(['cn', 'openai', 'cn', 'unknown', ''])).toEqual([
      'cn',
      'openai',
      'anthropic',
      'other',
    ])

    expect(isDefaultKeyProviderOrder([])).toBe(true)
    expect(isDefaultKeyProviderOrder(['anthropic', 'openai', 'cn', 'other'])).toBe(true)
    expect(isDefaultKeyProviderOrder(['cn', 'anthropic', 'openai', 'other'])).toBe(false)

    const base = [
      { value: 'anthropic' as const, label: 'Anthropic' },
      { value: 'openai' as const, label: 'OpenAI' },
      { value: 'cn' as const, label: 'CN' },
      { value: 'other' as const, label: 'Other' },
    ]
    expect(orderKeyProviders(base, ['other', 'cn']).map((item) => item.value)).toEqual([
      'other',
      'cn',
      'anthropic',
      'openai',
    ])
  })

  it('picks the first available group from the highest-priority ordered provider tab', () => {
    const groups = [
      { id: 1, platform: 'anthropic', name: 'Claude Pro' },
      { id: 2, platform: 'openai', name: 'Qwen 官key' },
      { id: 3, platform: 'openai', name: 'GPT-5' },
    ]
    const orderedCnFirst = [
      { value: 'cn' as const },
      { value: 'openai' as const },
      { value: 'anthropic' as const },
      { value: 'other' as const },
    ]
    expect(pickDefaultGroupForOrderedProviders(groups, orderedCnFirst)?.id).toBe(2)

    const orderedOtherFirst = [
      { value: 'other' as const },
      { value: 'openai' as const },
      { value: 'anthropic' as const },
      { value: 'cn' as const },
    ]
    // No 'other' groups exist -> falls through to 'openai' (id 3, skipping id 2 which is classified as 'cn')
    expect(pickDefaultGroupForOrderedProviders(groups, orderedOtherFirst)?.id).toBe(3)
  })
})
