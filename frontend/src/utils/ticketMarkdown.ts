import { Marked, type TokenizerAndRendererExtension } from 'marked'
import { sanitizeMarkdownHtml } from '@/utils/sanitize'

const HTML_ESCAPE_MAP: Record<string, string> = {
  '&': '&amp;',
  '<': '&lt;',
  '>': '&gt;',
  '"': '&quot;',
  "'": '&#39;',
}

function escapeHtml(text: string): string {
  return text.replace(/[&<>"']/g, (ch) => HTML_ESCAPE_MAP[ch] || ch)
}

function findClosingBoldOutsideCode(src: string): number {
  let i = 2
  while (i < src.length) {
    const ch = src[i]
    if (ch === '\n') return -1
    if (ch === '`') {
      let ticks = 0
      while (i + ticks < src.length && src[i + ticks] === '`') ticks++
      const closeIdx = src.indexOf('`'.repeat(ticks), i + ticks)
      if (closeIdx === -1) return -1
      i = closeIdx + ticks
      continue
    }
    if (ch === '*' && src[i + 1] === '*') {
      if (i > 2 && !/\s/.test(src[i - 1])) {
        return i
      }
      i += 2
      continue
    }
    i++
  }
  return -1
}

// CommonMark flanking rules reject `**「中文」**` when adjacent to CJK letters
// without intervening ASCII spaces (e.g. `绑定在**「混合号池」**分组`).
// Adding a fallback inline extension handles those CJK-punctuation-bounded bold
// spans cleanly while leaving code spans/fences untouched (tokenized earlier).
const cjkPunctuationBoldExtension: TokenizerAndRendererExtension = {
  name: 'cjkBold',
  level: 'inline',
  start(src: string) {
    return src.indexOf('**')
  },
  tokenizer(src: string) {
    if (!src.startsWith('**') || src.length < 5 || /\s|\*/.test(src[2])) {
      return undefined
    }
    const closeIdx = findClosingBoldOutsideCode(src)
    if (closeIdx === -1) return undefined
    const inner = src.slice(2, closeIdx)
    if (!inner || /\s/.test(inner[0]) || /\s/.test(inner[inner.length - 1])) {
      return undefined
    }
    // Only take over when inner starts or ends with CJK/fullwidth punctuation
    // where CommonMark's flanking rule would otherwise leave literal `**`.
    if (!/^[「『（【《“‘《〈〔]|[\u3000-\u303f\uff00-\uffef」』）】》”’〉〕]$/.test(inner)) {
      return undefined
    }
    return {
      type: 'cjkBold',
      raw: src.slice(0, closeIdx + 2),
      text: inner,
      tokens: this.lexer.inlineTokens(inner),
    }
  },
  renderer(token) {
    return `<strong>${this.parser.parseInline(token.tokens || [])}</strong>`
  },
}

const ticketMarked = new Marked({
  gfm: true,
  breaks: true,
})

ticketMarked.use({
  extensions: [cjkPunctuationBoldExtension],
  renderer: {
    // Preserve pasted HTML/XML snippets as literal visible text instead of
    // executing or silently stripping them.
    html({ text }) {
      return escapeHtml(text)
    },
    // Ticket images must only arrive through authenticated TicketMessageImage
    // attachments; render Markdown image syntax as safe plain text.
    image({ text, href }) {
      const label = (text || href || '').trim()
      return label ? escapeHtml(label) : ''
    },
  },
})

const MAX_CACHE_ENTRIES = 256
const renderCache = new Map<string, string>()

/**
 * Renders ticket message content as XSS-safe Markdown HTML.
 * - Raw HTML is escaped as literal text (never executed or dropped).
 * - External Markdown images are disabled (authenticated attachments only).
 * - Output is passed through hardened DOMPurify (`sanitizeMarkdownHtml`) as
 *   defense-in-depth (`https:`/`http:`/`mailto:` links only, `noopener noreferrer`).
 */
export function renderTicketMarkdown(content: string): string {
  if (!content) return ''
  const cached = renderCache.get(content)
  if (cached !== undefined) return cached

  const parsed = ticketMarked.parse(content, { async: false })
  const rawHtml = typeof parsed === 'string' ? parsed : ''
  const safeHtml = sanitizeMarkdownHtml(rawHtml, {
    allowImages: false,
    allowRelativeLinks: false,
  }).trim()

  if (renderCache.size >= MAX_CACHE_ENTRIES) {
    const oldestKey = renderCache.keys().next().value
    if (oldestKey !== undefined) renderCache.delete(oldestKey)
  }
  renderCache.set(content, safeHtml)
  return safeHtml
}

/**
 * Strips common Markdown punctuation for single-line inbox message previews so
 * raw `**`, `` ` ``, headings, and list markers do not clutter the ticket list.
 */
export function stripTicketMarkdownPreview(content: string): string {
  if (!content) return ''
  return content
    .replace(/```([^`\r\n]+)```/g, '$1')
    .replace(/(^|\r?\n)\s*```[\w-]*\r?\n/g, '$1 ')
    .replace(/```/g, ' ')
    .replace(/!\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/\[([^\]]+)\]\([^)]*\)/g, '$1')
    .replace(/^\s{0,3}#{1,6}\s+/gm, '')
    .replace(/^\s*>\s?/gm, '')
    .replace(/^\s*[-*+]\s+/gm, '')
    .replace(/(\*\*|__|~~)(.*?)\1/g, '$2')
    .replace(/`([^`]+)`/g, '$1')
    .replace(/(^|[\s\u4e00-\u9fff])(?:\*\*|~~)(?=[^\s*])/g, '$1')
    .replace(/(?<=[^\s*])(?:\*\*|~~)(?=$|[\s\u3000-\u303f\uff00-\uffef])/g, '')
    .replace(/\s+/g, ' ')
    .trim()
}
