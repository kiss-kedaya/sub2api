import DOMPurify from 'dompurify'
import { hasUnsafeControlOrBackslash, isForbiddenSvgUrl, sanitizeUrl } from './url'

const SVG_FORBID_TAGS = ['style', 'a', 'image', 'feImage', 'foreignObject', 'script']
const SVG_FORBID_ATTR = ['href', 'xlink:href', 'style']

export function sanitizeSvg(svg: string): string {
  if (!svg) return ''
  return DOMPurify.sanitize(svg, {
    USE_PROFILES: { svg: true, svgFilters: true },
    FORBID_TAGS: SVG_FORBID_TAGS,
    FORBID_ATTR: SVG_FORBID_ATTR,
    ALLOW_DATA_ATTR: false,
  })
}

// sanitizeHtml is used for admin-authored page content (home_content). It keeps
// formatting but removes executable/embeddable vectors so a stored payload
// cannot run in every visitor's session.
export function sanitizeHtml(html: string): string {
  if (!html) return ''
  return DOMPurify.sanitize(html, {
    FORBID_TAGS: [
      'script',
      'iframe',
      'object',
      'embed',
      'form',
      'input',
      'textarea',
      'select',
      'option',
      'button',
      'style',
      'link',
      'meta',
      'base',
    ],
    FORBID_ATTR: ['onerror', 'onload', 'onclick', 'onmouseover', 'onfocus', 'onbegin', 'formaction'],
    ALLOW_DATA_ATTR: false,
  })
}

export interface SanitizeMarkdownHtmlOptions {
  /**
   * When true (e.g. subsite-owner authored announcements), strips external/data/blob
   * `<img>` elements so untrusted authors cannot inject IP-tracking beacons or third-party
   * phishing banners. Safe non-SVG same-origin relative paths (`/assets/...`) remain allowed.
   */
  forbidExternalImages?: boolean
  /**
   * When false, removes all `<img>` elements regardless of source.
   */
  allowImages?: boolean
  /**
   * When true, preserves safe site-relative links (`/dashboard`) and in-page fragment
   * links (`#guide-0`) in addition to `https:`, `http:`, and `mailto:` links, while still
   * rejecting protocol-relative URLs (`//evil.example`) and unsafe schemes.
   */
  allowRelativeLinks?: boolean
}

const MARKDOWN_FORBID_TAGS = [
  'script',
  'form',
  'input',
  'textarea',
  'select',
  'option',
  'button',
  'fieldset',
  'legend',
  'label',
  'iframe',
  'object',
  'embed',
  'style',
  'link',
  'meta',
  'base',
  'svg',
  'math',
  'picture',
  'source',
  'audio',
  'video',
]

const MARKDOWN_FORBID_ATTR = [
  'style',
  'onerror',
  'onload',
  'onclick',
  'onmouseover',
  'onfocus',
  'onbegin',
  'formaction',
  'action',
  'srcdoc',
  'srcset',
  'ping',
  'background',
  'poster',
  'xlink:href',
]

function sanitizeAllowedMarkdownHref(
  rawHref: string,
  allowRelativeLinks = false,
): { href: string; external: boolean } | null {
  if (!rawHref || hasUnsafeControlOrBackslash(rawHref)) return null
  const trimmed = rawHref.trim()
  if (!trimmed) return null
  if (allowRelativeLinks) {
    if (trimmed.startsWith('#')) {
      return { href: trimmed, external: false }
    }
    if (trimmed.startsWith('/') && !trimmed.startsWith('//') && !trimmed.includes('://')) {
      return { href: trimmed, external: false }
    }
  }
  try {
    const parsed = new URL(trimmed)
    const protocol = parsed.protocol.toLowerCase()
    if (protocol === 'https:' || protocol === 'http:') {
      if (parsed.username || parsed.password) return null
      return { href: parsed.toString(), external: true }
    }
    if (protocol === 'mailto:') {
      return { href: trimmed, external: true }
    }
    return null
  } catch {
    return null
  }
}

/**
 * Hardened DOMPurify sanitizer for Markdown-rendered HTML (announcements, legal docs,
 * payment help text, model plaza description):
 * - Forbids interactive/phishing/embedding tags (`form`, `input`, `button`, `iframe`, `style`, etc.)
 * - Restricts `<a href>` strictly to `https:`, `http:`, `mailto:` and forces `target="_blank" rel="noopener noreferrer"`
 * - Blocks SVG / unsafe `<img>` sources and strips untrusted external `<img>` when `forbidExternalImages` is enabled.
 */
export function sanitizeMarkdownHtml(
  html: string,
  options: SanitizeMarkdownHtmlOptions = {},
): string {
  if (!html) return ''

  const forbidExternalImages = options.forbidExternalImages === true
  const allowImages = options.allowImages !== false
  const allowRelativeLinks = options.allowRelativeLinks === true

  const hook = (node: Element) => {
    const tag = (node.tagName || '').toUpperCase()
    if (tag === 'A') {
      const rawHref = node.getAttribute('href')
      if (rawHref !== null) {
        const safe = sanitizeAllowedMarkdownHref(rawHref, allowRelativeLinks)
        if (!safe) {
          node.removeAttribute('href')
          node.removeAttribute('target')
          node.removeAttribute('rel')
        } else {
          node.setAttribute('href', safe.href)
          if (safe.external) {
            node.setAttribute('target', '_blank')
            node.setAttribute('rel', 'noopener noreferrer')
          } else {
            node.removeAttribute('target')
            node.removeAttribute('rel')
          }
        }
      } else {
        node.removeAttribute('target')
        node.removeAttribute('rel')
      }
      return
    }

    if (tag === 'IMG') {
      node.removeAttribute('srcset')
      node.removeAttribute('lowsrc')
      node.removeAttribute('dynsrc')
      if (!allowImages) {
        node.remove()
        return
      }
      const rawSrc = (node.getAttribute('src') || '').trim()
      if (!rawSrc || hasUnsafeControlOrBackslash(rawSrc) || isForbiddenSvgUrl(rawSrc)) {
        node.remove()
        return
      }
      if (forbidExternalImages) {
        const isSafeSameOriginRelative =
          rawSrc.startsWith('/') &&
          !rawSrc.startsWith('//') &&
          !rawSrc.includes('://') &&
          sanitizeUrl(rawSrc, { allowRelative: true, allowDataUrl: false, forbidSvg: true }) !== ''
        if (!isSafeSameOriginRelative) {
          node.remove()
          return
        }
      } else {
        const safeSrc = sanitizeUrl(rawSrc, {
          allowRelative: true,
          allowDataUrl: false,
          forbidSvg: true,
        })
        if (!safeSrc) {
          node.remove()
          return
        }
        node.setAttribute('src', safeSrc)
      }
      node.setAttribute('loading', 'lazy')
      node.setAttribute('referrerpolicy', 'no-referrer')
    }
  }

  DOMPurify.addHook('afterSanitizeAttributes', hook)
  try {
    return DOMPurify.sanitize(html, {
      FORBID_TAGS: MARKDOWN_FORBID_TAGS,
      FORBID_ATTR: MARKDOWN_FORBID_ATTR,
      ALLOW_DATA_ATTR: false,
    })
  } finally {
    DOMPurify.removeHook('afterSanitizeAttributes')
  }
}
