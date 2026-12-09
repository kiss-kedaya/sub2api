import { describe, expect, it } from 'vitest'
import { calculateCacheHitRate, formatCacheHitRateValue } from '../formatters'

describe('calculateCacheHitRate', () => {
  it('computes hit rate against input + cache_creation + cache_read tokens', () => {
    // 133000 / (6140 + 0 + 133000) * 100 = 95.58717...
    expect(calculateCacheHitRate({
      input_tokens: 6140,
      cache_creation_tokens: 0,
      cache_read_tokens: 133000,
    })).toBeCloseTo(95.5872, 3)

    // Includes cache_creation_tokens in denominator (Anthropic)
    expect(calculateCacheHitRate({
      input_tokens: 200,
      cache_creation_tokens: 300,
      cache_read_tokens: 500,
    })).toBe(50)

    // 100% cache hit
    expect(calculateCacheHitRate({
      input_tokens: 0,
      cache_creation_tokens: 0,
      cache_read_tokens: 4200,
    })).toBe(100)
  })

  it('returns null when cache_read_tokens is zero, missing, or invalid', () => {
    expect(calculateCacheHitRate(null)).toBeNull()
    expect(calculateCacheHitRate(undefined)).toBeNull()
    expect(calculateCacheHitRate({
      input_tokens: 1000,
      cache_creation_tokens: 500,
      cache_read_tokens: 0,
    })).toBeNull()
    expect(calculateCacheHitRate({
      input_tokens: 0,
      cache_creation_tokens: 0,
      cache_read_tokens: 0,
    })).toBeNull()
    expect(calculateCacheHitRate({
      input_tokens: 100,
      cache_creation_tokens: 0,
      cache_read_tokens: -50,
    })).toBeNull()
    expect(calculateCacheHitRate({
      input_tokens: Number.NaN,
      cache_creation_tokens: undefined,
      cache_read_tokens: Number.NaN,
    })).toBeNull()
  })

  it('clamps negative inputs safely to [0, 100]', () => {
    expect(calculateCacheHitRate({
      input_tokens: -100,
      cache_creation_tokens: -50,
      cache_read_tokens: 500,
    })).toBe(100)
  })
})

describe('formatCacheHitRateValue', () => {
  it('formats to 2 decimal places and returns null when unavailable', () => {
    expect(formatCacheHitRateValue({
      input_tokens: 6140,
      cache_creation_tokens: 0,
      cache_read_tokens: 133000,
    })).toBe('95.59')
    expect(formatCacheHitRateValue({
      input_tokens: 200,
      cache_creation_tokens: 300,
      cache_read_tokens: 500,
    })).toBe('50.00')
    expect(formatCacheHitRateValue({
      input_tokens: 1000,
      cache_creation_tokens: 200,
      cache_read_tokens: 0,
    })).toBeNull()
  })
})
