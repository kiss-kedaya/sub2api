export type BrandWordmarkSize = 'xl' | 'lg' | 'md' | 'sm'

export interface ParsedBrandWordmark {
  /** Normalized display name (single-line, trimmed). */
  fullText: string
  /** Leading text segment (full name when not domain-shaped, or domain stem before `.tld`). */
  stem: string
  /** Optional `.tld` suffix (e.g. `.ai`, `.dev`, `.app`) when domain-shaped. */
  suffix: string
  /** True when the brand name is shaped like a domain (`Stem.tld`). */
  isDomain: boolean
  /** True when the brand name contains CJK ideographs. */
  hasCjk: boolean
  /** True when CJK ideographs make up the dominant visual weight of the name. */
  isCjkPrimary: boolean
  /** Responsive typographic scale tier tuned for the 16rem sidebar rail. */
  size: BrandWordmarkSize
  /** Single-character sculptural initial for the collapsed 4rem rail monogram tile. */
  monogram: string
  /** True when the monogram glyph is a CJK ideograph. */
  isCjkMonogram: boolean
}

const FALLBACK_BRAND_NAME = 'API'
const CJK_CHAR_RE = /[\u3400-\u4dbf\u4e00-\u9fff\uf900-\ufaff\u3040-\u30ff\uac00-\ud7af]/
const DOMAIN_BRAND_RE = /^([A-Za-z0-9](?:[A-Za-z0-9._-]{0,28}[A-Za-z0-9])?)(\.[A-Za-z]{2,10})$/
const WIDE_LATIN_RE = /^[A-ZMW@]$/
const NARROW_GLYPH_RE = /^[.\-_\s|ilIj1!'`.,:;]$/

function normalizeBrandName(raw: string | null | undefined): string {
  const cleaned = (raw ?? '').replace(/\s+/g, ' ').trim()
  return cleaned || FALLBACK_BRAND_NAME
}

/**
 * Estimates horizontal visual width in normalized character units so short names
 * render boldly (~28-29px) while medium/long names step down smoothly without clipping.
 */
export function estimateBrandVisualUnits(text: string): number {
  let units = 0
  for (const ch of Array.from(text)) {
    if (CJK_CHAR_RE.test(ch)) {
      units += 1.75
    } else if (NARROW_GLYPH_RE.test(ch)) {
      units += 0.52
    } else if (WIDE_LATIN_RE.test(ch)) {
      units += 1.16
    } else {
      units += 0.95
    }
  }
  return units
}

export function resolveBrandWordmarkSize(text: string): BrandWordmarkSize {
  const units = estimateBrandVisualUnits(text)
  if (units <= 9.5) return 'xl'
  if (units <= 13.5) return 'lg'
  if (units <= 18) return 'md'
  return 'sm'
}

export function extractBrandMonogram(raw: string | null | undefined): string {
  const normalized = normalizeBrandName(raw)
  const chars = Array.from(normalized)
  const meaningful = chars.find((ch) => /[\p{L}\p{N}]/u.test(ch)) ?? chars[0] ?? 'A'
  return /^[a-z]$/.test(meaningful) ? meaningful.toUpperCase() : meaningful
}

export function parseBrandWordmark(raw: string | null | undefined): ParsedBrandWordmark {
  const fullText = normalizeBrandName(raw)
  const chars = Array.from(fullText)
  let cjkCount = 0
  let nonSpaceCount = 0
  for (const ch of chars) {
    if (ch === ' ') continue
    nonSpaceCount += 1
    if (CJK_CHAR_RE.test(ch)) cjkCount += 1
  }

  const hasCjk = cjkCount > 0
  const isCjkPrimary = hasCjk && cjkCount * 2 >= Math.max(1, nonSpaceCount)
  const domainMatch = !hasCjk ? fullText.match(DOMAIN_BRAND_RE) : null
  const isDomain = Boolean(domainMatch)
  const stem = domainMatch ? domainMatch[1] : fullText
  const suffix = domainMatch ? domainMatch[2] : ''
  const monogram = extractBrandMonogram(fullText)

  return {
    fullText,
    stem,
    suffix,
    isDomain,
    hasCjk,
    isCjkPrimary,
    size: resolveBrandWordmarkSize(fullText),
    monogram,
    isCjkMonogram: CJK_CHAR_RE.test(monogram),
  }
}
