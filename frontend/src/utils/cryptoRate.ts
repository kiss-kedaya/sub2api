export const CREDIT_RATE_DISPLAY_SCALE = 6
export const CREDIT_BONUS_PRECISION_SCALE = 4
export const MAX_CREDIT_BONUS_PERCENT = 100

interface UnsignedDecimal {
  digits: bigint
  scale: number
}

function pow10(exp: number): bigint {
  return exp > 0 ? 10n ** BigInt(exp) : 1n
}

function parseUnsignedDecimal(value: number): UnsignedDecimal | null {
  if (typeof value !== 'number' || !Number.isFinite(value) || value < 0) return null
  if (value === 0) return { digits: 0n, scale: 0 }
  const raw = value.toString().toLowerCase()
  const [mantissa, expPart] = raw.split('e')
  const exp = expPart ? parseInt(expPart, 10) : 0
  if (!Number.isFinite(exp)) return null
  const dotIdx = mantissa.indexOf('.')
  const fracLen = dotIdx >= 0 ? mantissa.length - dotIdx - 1 : 0
  const rawDigits = dotIdx >= 0 ? mantissa.slice(0, dotIdx) + mantissa.slice(dotIdx + 1) : mantissa
  const digits = BigInt(rawDigits.replace(/^0+/, '') || '0')
  if (digits === 0n) return { digits: 0n, scale: 0 }
  const scale = fracLen - exp
  if (scale >= 0) {
    return { digits, scale }
  }
  return { digits: digits * pow10(-scale), scale: 0 }
}

function roundBigIntHalfAwayFromZero(numerator: bigint, currentScale: number, targetScale: number): bigint {
  if (currentScale <= targetScale) {
    return numerator * pow10(targetScale - currentScale)
  }
  const divisor = pow10(currentScale - targetScale)
  const quotient = numerator / divisor
  const remainder = numerator % divisor
  return remainder * 2n >= divisor ? quotient + 1n : quotient
}

function formatScaledBigInt(scaled: bigint, scale: number): string {
  if (scale <= 0) return scaled.toString()
  const str = scaled.toString().padStart(scale + 1, '0')
  const intPart = str.slice(0, str.length - scale)
  const fracPart = str.slice(str.length - scale).replace(/0+$/, '')
  return fracPart ? `${intPart}.${fracPart}` : intPart
}

/**
 * Normalizes a deposit bonus percentage to [0, 100] rounded half-away-from-zero
 * to 4 decimal places (0.0001% granularity), matching backend NormalizeConfig /
 * EffectiveCreditBonusPercent so sub-display tiny positives never render "+0%".
 */
export function normalizeCreditBonusPercent(value: number | null | undefined): number {
  if (typeof value !== 'number' || !Number.isFinite(value) || value <= 0 || value > MAX_CREDIT_BONUS_PERCENT) {
    return 0
  }
  const parsed = parseUnsignedDecimal(value)
  if (!parsed || parsed.digits === 0n) return 0
  const scaled = roundBigIntHalfAwayFromZero(parsed.digits, parsed.scale, CREDIT_BONUS_PRECISION_SCALE)
  if (scaled <= 0n) return 0
  return Number(formatScaledBigInt(scaled, CREDIT_BONUS_PRECISION_SCALE))
}

/**
 * Formats a bonus percentage up to 4 decimal places without trailing zeros or
 * scientific notation (e.g. 0.0001 -> "0.0001", 1.5 -> "1.5", 0.00004 -> "0").
 */
export function formatBonusPercent(value: number | null | undefined): string {
  const normalized = normalizeCreditBonusPercent(value)
  if (normalized <= 0) return '0'
  const parsed = parseUnsignedDecimal(normalized)
  if (!parsed || parsed.digits === 0n) return '0'
  const scaled = roundBigIntHalfAwayFromZero(parsed.digits, parsed.scale, CREDIT_BONUS_PRECISION_SCALE)
  return formatScaledBigInt(scaled, CREDIT_BONUS_PRECISION_SCALE)
}

/**
 * Formats a positive credit rate rounded half-away-from-zero to 6 decimal places
 * without trailing zeros, matching backend shopspring/decimal Round(6).
 */
export function formatCreditRate(value: number | null | undefined, scale = CREDIT_RATE_DISPLAY_SCALE): string {
  if (typeof value !== 'number' || !Number.isFinite(value) || value <= 0) return '—'
  const parsed = parseUnsignedDecimal(value)
  if (!parsed || parsed.digits === 0n) return '—'
  const scaled = roundBigIntHalfAwayFromZero(parsed.digits, parsed.scale, scale)
  if (scaled <= 0n) {
    return formatScaledBigInt(parsed.digits, parsed.scale)
  }
  return formatScaledBigInt(scaled, scale)
}

/**
 * Computes base * (1 + bonusPercent/100) using exact base-10 BigInt arithmetic
 * and half-away-from-zero rounding to match Go shopspring/decimal.
 */
export function applyBonusToRate(
  base: number,
  bonusPercent: number,
  scale = CREDIT_RATE_DISPLAY_SCALE
): number {
  if (!Number.isFinite(base) || base <= 0) return base
  const cleanBonus = normalizeCreditBonusPercent(bonusPercent)
  if (cleanBonus <= 0) return base
  const baseDec = parseUnsignedDecimal(base)
  const bonusDec = parseUnsignedDecimal(cleanBonus)
  if (!baseDec || !bonusDec || baseDec.digits === 0n || bonusDec.digits === 0n) return base
  // factor = 1 + bonus/100 = (10^(bonusDec.scale + 2) + bonusDec.digits) * 10^(-(bonusDec.scale + 2))
  const factorScale = bonusDec.scale + 2
  const factorDigits = pow10(factorScale) + bonusDec.digits
  const productDigits = baseDec.digits * factorDigits
  const productScale = baseDec.scale + factorScale
  const scaled = roundBigIntHalfAwayFromZero(productDigits, productScale, scale)
  if (scaled <= 0n) {
    return Number(formatScaledBigInt(productDigits, productScale))
  }
  return Number(formatScaledBigInt(scaled, scale))
}

/**
 * Reconstructs base rate from an already-boosted effective rate when a legacy
 * or partial preview payload omits base_rate while reporting bonus_percent > 0.
 */
export function reverseBonusFromRate(
  effectiveRate: number,
  bonusPercent: number,
  scale = CREDIT_RATE_DISPLAY_SCALE
): number | null {
  if (!Number.isFinite(effectiveRate) || effectiveRate <= 0) return null
  const cleanBonus = normalizeCreditBonusPercent(bonusPercent)
  if (cleanBonus <= 0) return effectiveRate
  const effDec = parseUnsignedDecimal(effectiveRate)
  const bonusDec = parseUnsignedDecimal(cleanBonus)
  if (!effDec || !bonusDec || effDec.digits === 0n) return null
  const factorScale = bonusDec.scale + 2
  const factorDigits = pow10(factorScale) + bonusDec.digits
  const expShift = factorScale + scale - effDec.scale
  let num = effDec.digits
  let den = factorDigits
  if (expShift >= 0) {
    num *= pow10(expShift)
  } else {
    den *= pow10(-expShift)
  }
  const quotient = num / den
  const remainder = num % den
  const rounded = remainder * 2n >= den ? quotient + 1n : quotient
  if (rounded <= 0n) return null
  return Number(formatScaledBigInt(rounded, scale))
}
