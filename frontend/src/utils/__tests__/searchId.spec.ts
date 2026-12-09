import { describe, expect, it } from 'vitest'
import { parsePositiveSearchId } from '../searchId'

describe('parsePositiveSearchId', () => {
  it('parses bare digits, hash prefixes, full-width IME inputs, invisible characters, and id prefixes', () => {
    const validCases: Array<[string, number]> = [
      ['1', 1],
      ['#1', 1],
      ['42001', 42001],
      ['#42001', 42001],
      ['  #42  ', 42],
      ['# 42001', 42001],
      ['#\u00A042001', 42001],
      ['007', 7],
      ['#007', 7],
      ['＃42001', 42001],
      ['＃ ４２００１', 42001],
      ['４２００１', 42001],
      ['\u200B#42001\uFEFF', 42001],
      ['\u200E42001\u200F', 42001],
      ['id:42001', 42001],
      ['ID:42001', 42001],
      ['id：42001', 42001],
      ['ID： ４２００１', 42001],
      ['id 42001', 42001],
      ['ID   42001', 42001],
      ['id : 42001', 42001],
    ]
    for (const [raw, expected] of validCases) {
      expect(parsePositiveSearchId(raw), `raw=${JSON.stringify(raw)}`).toBe(expected)
    }
  })

  it('rejects empty, zero, signed, double-hashed, non-numeric, and unsafe-integer strings', () => {
    const invalidCases = [
      '',
      '   ',
      '#',
      '＃',
      '0',
      '#0',
      '000',
      '-1',
      '#-1',
      '+12',
      '#+12',
      '##12',
      '＃＃12',
      'id',
      'id:',
      'id：',
      'id123',
      'idea',
      'id:0',
      'id:-1',
      'id:+12',
      'id:12a',
      '12 34',
      '12a',
      '12.3',
      '999999999999999999999999',
      'user@example.com',
    ]
    for (const raw of invalidCases) {
      expect(parsePositiveSearchId(raw), `raw=${JSON.stringify(raw)}`).toBeNull()
    }
    expect(parsePositiveSearchId(null)).toBeNull()
    expect(parsePositiveSearchId(undefined)).toBeNull()
  })
})
