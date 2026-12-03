/**
 * Spreadsheet-safe CSV formatting helpers.
 * Neutralizes Excel / WPS / LibreOffice formula injection (=, +, -, @, \t, \r, \n)
 * and prepends UTF-8 BOM for clean multi-byte spreadsheet imports.
 */

const FORMULA_TRIGGER_RE = /^[\t\r\n=+\-@]/
const LEADING_WS_FORMULA_RE = /^[ \t\r\n]+[=+\-@]/

export function sanitizeCsvCell(value: unknown): string {
  if (value === null || value === undefined) return ''
  const str = String(value)
  if (!str) return ''
  if (FORMULA_TRIGGER_RE.test(str) || LEADING_WS_FORMULA_RE.test(str)) {
    return `'${str}`
  }
  return str
}

export function escapeCsvField(value: unknown): string {
  const safe = sanitizeCsvCell(value)
  if (/[",\r\n]/.test(safe)) {
    return `"${safe.replace(/"/g, '""')}"`
  }
  return safe
}

export function buildCsvContent(headers: string[], rows: unknown[][]): string {
  const lines = [
    headers.map(escapeCsvField).join(','),
    ...rows.map((row) => row.map(escapeCsvField).join(',')),
  ]
  return `\uFEFF${lines.join('\r\n')}\r\n`
}
