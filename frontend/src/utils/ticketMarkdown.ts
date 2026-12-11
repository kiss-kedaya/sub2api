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
    const match = /^\*\*([^\s*](?:[^*\n]*?[^\s*])?)\*\*/.exec(src)
    if (!match) return undefined
    const inner = match[1]
    // Only take over when inner starts or ends with CJK/fullwidth punctuation
    // where CommonMark's flanking rule would otherwise leave literal `**`.
    if (!/^[「『（【《“‘《〈〔]|[\u3000-\u303f\uff00-\uffef」』）】》”’〉〕]$/.test(inner)) {
      return undefined
    }
    return {
      type: 'cjkBold',
      raw: match[0],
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
    .replace(/```[\w-]*\s*/g, ' ')
    .replace(/```/g, ' ')
    .replace(/!\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/\[([^\]]+)\]\([^)]*\)/g, '$1')
    .replace(/^\s{0,3}#{1,6}\s+/gm, '')
    .replace(/^\s*>\s?/gm, '')
    .replace(/^\s*[-*+]\s+/gm, '')
    .replace(/(\*\*|__|~~)(.*?)\1/g, '$2')
    .replace(/`([^`]+)`/g, '$1')
    .replace(/\s+/g, ' ')
    .trim()
}
