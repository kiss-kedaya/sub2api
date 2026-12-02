import { describe, expect, it } from 'vitest'
import {
  applyBonusToRate,
  formatBonusPercent,
  formatCreditRate,
  normalizeCreditBonusPercent,
  reverseBonusFromRate
} from '../cryptoRate'

describe('cryptoRate exact decimal arithmetic', () => {
  it('matches backend shopspring/decimal half-away-from-zero rounding on IEEE-754 drift midpoints', () => {
    // 6.625 * 1.005 = 6.658125 (binary float yields 6.658124999999999 -> toFixed(5) would wrongly drop to 6.65812)
    expect(applyBonusToRate(6.625, 0.5, 5)).toBe(6.65813)
    expect(applyBonusToRate(6.625, 0.5, 6)).toBe(6.658125)
    // 6.625 * 1.0005 = 6.6283125 -> scale 6 rounds half-away-from-zero to 6.628313
    expect(applyBonusToRate(6.625, 0.05, 6)).toBe(6.628313)
    expect(applyBonusToRate(6.615, 0.5, 5)).toBe(6.64808)
    expect(applyBonusToRate(6.635, 0.5, 5)).toBe(6.66818)
    expect(applyBonusToRate(6.675, 1.5, 5)).toBe(6.77513)
    expect(applyBonusToRate(6.725, 0.5, 5)).toBe(6.75863)
    expect(applyBonusToRate(6.606, 1)).toBe(6.67206)
    expect(applyBonusToRate(6.7, 1)).toBe(6.767)
  })

  it('normalizes sub-display tiny bonuses to 0 and avoids scientific notation', () => {
    expect(normalizeCreditBonusPercent(0.00004)).toBe(0)
    expect(formatBonusPercent(0.00004)).toBe('0')
    expect(normalizeCreditBonusPercent(0.00005)).toBe(0.0001)
    expect(formatBonusPercent(0.0001)).toBe('0.0001')
    expect(formatBonusPercent(1.5)).toBe('1.5')
    expect(normalizeCreditBonusPercent(-1)).toBe(0)
    expect(normalizeCreditBonusPercent(100.1)).toBe(0)
    expect(normalizeCreditBonusPercent(Number.NaN)).toBe(0)
  })

  it('preserves 6-decimal credit rates without premature 5-decimal truncation', () => {
    expect(formatCreditRate(6.123456)).toBe('6.123456')
    expect(formatCreditRate(6.67206)).toBe('6.67206')
    expect(formatCreditRate(6.7)).toBe('6.7')
    expect(formatCreditRate(0.000002)).toBe('0.000002')
    expect(formatCreditRate(0.0000002)).toBe('0.0000002')
    expect(applyBonusToRate(0.0000002, 1)).toBeCloseTo(0.000000202, 12)
    expect(formatCreditRate(null)).toBe('—')
    expect(formatCreditRate(0)).toBe('—')
  })

  it('reconstructs base rate cleanly from a boosted effective rate without double-applying bonus', () => {
    expect(reverseBonusFromRate(6.67206, 1)).toBe(6.606)
    expect(reverseBonusFromRate(6.767, 1)).toBe(6.7)
    expect(reverseBonusFromRate(6.617, 0)).toBe(6.617)
  })
})
