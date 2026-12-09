const INVISIBLE_SEARCH_CHARS_RE = /[\u200B-\u200F\u2060\uFEFF]/g

function normalizeSearchIdInput(raw: string): string {
  const cleaned = raw.replace(INVISIBLE_SEARCH_CHARS_RE, '')
  let out = ''
  for (const ch of cleaned) {
    const code = ch.charCodeAt(0)
    // Normalize full-width ASCII characters produced by mobile/CJK IMEs
    // (e.g. '＃' -> '#', '０'-'９' -> '0'-'9', '：' -> ':', 'ＩＤ' -> 'ID').
    if (code >= 0xff01 && code <= 0xff5e) {
      out += String.fromCharCode(code - 0xfee0)
    } else {
      out += ch
    }
  }
  return out.trim()
}

/**
 * Parses a positive safe-integer entity ID from a search keyword.
 * Mirrors backend `parsePositiveSearchID`: supports bare digits ("12345"),
 * hash-prefixed IDs ("#12345", "# 12345", "＃１２３４５"), case-insensitive
 * ID prefixes ("id:12345", "id：12345", "id 12345"), and strips zero-width /
 * directional copy-paste characters.
 */
export function parsePositiveSearchId(raw: string | null | undefined): number | null {
  if (!raw) return null
  let s = normalizeSearchIdInput(raw)
  if (!s) return null

  if (s.startsWith('#')) {
    s = s.slice(1).trim()
  } else if (/^id(?::|\s)/i.test(s)) {
    s = s.slice(2).trim()
    if (s.startsWith(':')) {
      s = s.slice(1).trim()
    }
  }

  if (!/^\d+$/.test(s)) return null
  const parsed = Number(s)
  return Number.isSafeInteger(parsed) && parsed > 0 ? parsed : null
}
