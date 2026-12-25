/**
 * Extract previewable HTML from a scheduled test response.
 *
 * Responses may wrap a complete HTML document in prose or Markdown code fences.
 * Returns the extracted HTML, or null when the response has no previewable HTML.
 */
const HTML_START = /<(?:!doctype\s+html|html)(?=[\s>])/i
const FENCE_BLOCK = /(^|\r?\n)[ \t]*(`{3,}|~{3,})[^\r\n]*\r?\n([\s\S]*?)(?:\r?\n)?[ \t]*\2[ \t]*(?=\r?\n|$)/g

function extractHtmlRange(content: string): string | null {
  const start = HTML_START.exec(content)
  if (!start) return null
  let end = content.length
  const closing = /<\/html\s*>/gi
  let match: RegExpExecArray | null
  while ((match = closing.exec(content)) !== null) {
    end = match.index + match[0].length
  }
  return content.slice(start.index, end).trim()
}

function isJsonDocument(content: string): boolean {
  const first = content[0]
  if (first !== '{' && first !== '[') return false
  try {
    JSON.parse(content)
    return true
  } catch {
    return false
  }
}

export function extractPreviewableHtml(response: string | null | undefined): string | null {
  const content = (response ?? '').replace(/^\uFEFF/, '').trim()
  if (!content || isJsonDocument(content)) return null
  const blocks: string[] = []
  const withoutFences = content.replace(FENCE_BLOCK, '')
  FENCE_BLOCK.lastIndex = 0
  let match: RegExpExecArray | null
  while ((match = FENCE_BLOCK.exec(content)) !== null) blocks.push(match[3])
  for (const block of blocks) {
    const trimmed = block.trim()
    if (!/^(?:<!doctype\s+html|<html)(?=[\s>])/i.test(trimmed) || isJsonDocument(trimmed)) continue
    const html = extractHtmlRange(trimmed)
    if (html) return html
  }
  return extractHtmlRange(withoutFences)
}
