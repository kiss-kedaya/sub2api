import { describe, expect, it } from 'vitest'
import type { ModelPlazaGroup } from '@/api/modelPlaza'
import { buildModelOffers, compareModels, filterComparisons, sortComparisons } from '../modelComparison'

function group(overrides: Partial<ModelPlazaGroup>): ModelPlazaGroup {
  return {
    id: 1,
    name: 'group',
    description: '',
    platform: 'openai',
    subscription_type: 'standard',
    rate_multiplier: 1,
    peak_rate_enabled: false,
    peak_start: '',
    peak_end: '',
    peak_rate_multiplier: 1,
    is_exclusive: false,
    image_rate_independent: false,
    image_rate_multiplier: 1,
    long_context_pricing_enabled: false,
    models: [],
    ...overrides,
  }
}

function tokenPricing(input: number, output: number) {
  return {
    billing_mode: 'token' as const,
    input_price: input,
    output_price: output,
    cache_write_price: input / 2,
    cache_read_price: input / 10,
    image_input_price: null,
    image_output_price: null,
    per_request_price: null,
    intervals: [],
  }
}

describe('buildModelOffers', () => {
  it('applies the group rate to token prices and converts to per million', () => {
    const offers = buildModelOffers([
      group({
        id: 2,
        name: 'cheap',
        rate_multiplier: 0.5,
        models: [{ name: 'gpt-6-sol', platform: 'openai', pricing: tokenPricing(0.000001, 0.000002), official_pricing: null }],
      }),
    ])
    expect(offers).toHaveLength(1)
    expect(offers[0].inputPerMillion).toBeCloseTo(0.5)
    expect(offers[0].outputPerMillion).toBeCloseTo(1)
    expect(offers[0].blendedPerMillion).toBeCloseTo(0.625)
  })

  it('uses the independent image rate for image billing', () => {
    const offers = buildModelOffers([
      group({
        rate_multiplier: 2,
        image_rate_independent: true,
        image_rate_multiplier: 0.1,
        models: [{
          name: 'gpt-image-2',
          platform: 'openai',
          pricing: {
            ...tokenPricing(0, 0),
            billing_mode: 'image',
            per_request_price: 0.02,
          },
          official_pricing: null,
        }],
      }),
    ])
    expect(offers[0].requestPrice).toBeCloseTo(0.002)
  })

  it('uses the independent video rate and lowest tier for tiered video billing', () => {
    const offers = buildModelOffers([
      group({
        rate_multiplier: 2,
        video_rate_independent: true,
        video_rate_multiplier: 0.5,
        models: [{
          name: 'grok-imagine-video-1.5',
          platform: 'grok',
          pricing: {
            ...tokenPricing(0, 0),
            billing_mode: 'video',
            per_request_price: null,
            intervals: [
              { min_tokens: 0, max_tokens: null, tier_label: '720p', input_price: null, output_price: null, cache_write_price: null, cache_read_price: null, per_request_price: 0.14 },
              { min_tokens: 0, max_tokens: null, tier_label: '480p', input_price: null, output_price: null, cache_write_price: null, cache_read_price: null, per_request_price: 0.08 },
            ],
          },
          official_pricing: null,
        }],
      }),
    ])
    expect(offers[0].billingMode).toBe('video')
    expect(offers[0].requestPrice).toBeCloseTo(0.04)
    expect(offers[0].multiTier).toBe(true)
  })

  it('applies group rate or independent tool rate to DeepSeek tool models', () => {
    const offers = buildModelOffers([
      group({
        id: 10,
        name: 'ds-follow',
        platform: 'deepseek',
        rate_multiplier: 0.05,
        tool_rate_independent: false,
        tool_rate_multiplier: 1,
        models: [{
          name: 'deepseek-tools-ocr',
          platform: 'deepseek',
          pricing: {
            ...tokenPricing(0, 0),
            billing_mode: 'per_request',
            per_request_price: 0.0015,
          },
          official_pricing: null,
        }],
      }),
      group({
        id: 20,
        name: 'ds-independent',
        platform: 'deepseek',
        rate_multiplier: 0.3,
        tool_rate_independent: true,
        tool_rate_multiplier: 1,
        models: [{
          name: 'deepseek-tools-ocr',
          platform: 'deepseek',
          pricing: {
            ...tokenPricing(0, 0),
            billing_mode: 'per_request',
            per_request_price: 0.00045,
          },
          official_pricing: null,
        }],
      }),
    ])
    expect(offers).toHaveLength(2)
    expect(offers[0].groupRate).toBeCloseTo(0.05)
    expect(offers[0].requestPrice).toBeCloseTo(0.000075)
    expect(offers[1].groupRate).toBeCloseTo(1)
    expect(offers[1].requestPrice).toBeCloseTo(0.00045)
  })

  it('preserves pricingCurrency (CNY vs USD) on built model offers', () => {
    const offers = buildModelOffers([
      group({
        id: 30,
        name: 'ds-cny',
        platform: 'deepseek',
        pricing_currency: 'CNY',
        models: [{
          name: 'deepseek-v4.1-flash',
          platform: 'deepseek',
          pricing_currency: 'CNY',
          pricing: { ...tokenPricing(2e-6, 8e-6), pricing_currency: 'CNY' },
          official_pricing: null,
        }],
      }),
      group({
        id: 31,
        name: 'openai-usd',
        platform: 'openai',
        models: [{
          name: 'gpt-5.4',
          platform: 'openai',
          pricing: tokenPricing(2.5e-6, 15e-6),
          official_pricing: null,
        }],
      }),
    ])
    expect(offers).toHaveLength(2)
    expect(offers[0].pricingCurrency).toBe('CNY')
    expect(offers[1].pricingCurrency).toBe('USD')
  })
})

describe('compareModels', () => {
  it('finds the cheapest offer and input spread', () => {
    const offers = buildModelOffers([
      group({ id: 1, name: 'a', rate_multiplier: 1, models: [{ name: 'm', platform: 'openai', pricing: tokenPricing(0.000001, 0.000001), official_pricing: null }] }),
      group({ id: 2, name: 'b', rate_multiplier: 2, models: [{ name: 'm', platform: 'openai', pricing: tokenPricing(0.000001, 0.000001), official_pricing: null }] }),
    ])
    const [model] = compareModels(offers)
    expect(model.offers).toHaveLength(2)
    expect(model.cheapestInput?.groupName).toBe('a')
    expect(model.mostExpensiveInput?.groupName).toBe('b')
    expect(model.spread).toBeCloseTo(1)
  })

  it('picks the cheapest healthy group as best stable', () => {
    const offers = buildModelOffers([
      group({ id: 1, name: 'cheap-suspect', rate_multiplier: 1, quality_status: 'suspect', models: [{ name: 'm', platform: 'openai', pricing: tokenPricing(0.000001, 0.000001), official_pricing: null }] }),
      group({ id: 2, name: 'stable', rate_multiplier: 2, quality_status: 'healthy', models: [{ name: 'm', platform: 'openai', pricing: tokenPricing(0.000001, 0.000001), official_pricing: null }] }),
    ])
    const [model] = compareModels(offers)
    expect(model.cheapestInput?.groupName).toBe('cheap-suspect')
    expect(model.bestStable?.groupName).toBe('stable')
  })
})

describe('filter and sort', () => {
  const offers = buildModelOffers([
    group({ id: 1, name: 'a', platform: 'openai', models: [{ name: 'gpt-6-sol', platform: 'openai', pricing: tokenPricing(0.000001, 0.000001), official_pricing: null }] }),
    group({ id: 2, name: 'b', platform: 'openai', models: [{ name: 'gpt-6-sol', platform: 'openai', pricing: tokenPricing(0.000002, 0.000002), official_pricing: null }] }),
    group({ id: 3, name: 'c', platform: 'gemini', models: [{ name: 'gemini-3-pro', platform: 'gemini', pricing: tokenPricing(0.000003, 0.000003), official_pricing: null }] }),
  ])
  const models = compareModels(offers)

  it('filters by platform, group, comparable state and DeepSeek tool endpoint/title', () => {
    expect(filterComparisons(models, { platform: 'openai' })).toHaveLength(1)
    expect(filterComparisons(models, { groupId: 3 })).toHaveLength(1)
    expect(filterComparisons(models, { onlyComparable: true })).toHaveLength(1)
    expect(filterComparisons(models, { search: 'gemini' })).toHaveLength(1)

    const toolModels = compareModels(buildModelOffers([
      group({
        id: 9,
        name: 'ds',
        platform: 'deepseek',
        models: [{
          name: 'deepseek-tools-tts',
          platform: 'deepseek',
          pricing: { ...tokenPricing(0, 0), billing_mode: 'per_request', per_request_price: 300 },
          official_pricing: { input_price: null, output_price: null, cache_write_price: null, cache_read_price: null, per_request_price: 300 },
        }],
      }),
    ]))
    expect(filterComparisons(toolModels, { search: '/v1/tools/tts' })).toHaveLength(1)
    expect(filterComparisons(toolModels, { search: 'deepseek-tts' })).toHaveLength(1)
    expect(filterComparisons(toolModels, { search: '语音合成' })).toHaveLength(1)
  })

  it('sorts by spread desc and name', () => {
    expect(sortComparisons(models, 'spread')[0].name).toBe('gpt-6-sol')
    expect(sortComparisons(models, 'name')[0].name).toBe('gemini-3-pro')
  })
})
