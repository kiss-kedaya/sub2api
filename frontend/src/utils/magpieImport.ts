import { apiSiteRoot } from '@/utils/apiBaseUrl'
import { extractHostname, resolveSiteProviderSlug } from '@/utils/siteBrand'
import { hasUnsafeControlOrBackslash } from '@/utils/url'

export const MAGPIE_HOME_URL = 'https://usemagpie.ai/'
export const MAGPIE_DOWNLOAD_URL = 'https://usemagpie.ai/#get'
export const MAGPIE_DOCS_URL = 'https://usemagpie.ai/docs'
export const MAGPIE_IMPORT_DOCS_URL = 'https://usemagpie.ai/docs/import'
export const MAGPIE_WEB_IMPORT_BASE = 'https://usemagpie.ai/import'

const MAX_PROVIDER_NAME_LENGTH = 80

export interface MagpieImportDeeplinkInput {
  /** Site origin or configured API base URL (any trailing /v1 or /v1beta is stripped first). */
  baseUrl: string
  /** Display name shown in Magpie (truncated to 80 chars per Magpie import spec). */
  providerName: string
  /** Optional API key. When omitted, Magpie prompts the user to paste one in the import dialog. */
  apiKey?: string
  /** Optional explicit model IDs to pre-seed. When omitted, Magpie queries /v1/models automatically. */
  models?: string[]
  /** Optional provider slug used in `id/model`. Defaults to a normalized slug from providerName/origin. */
  providerId?: string
  /** Optional logo URL (attached only when HTTPS and non-local, per Magpie icon proxy rules). */
  iconUrl?: string
  /** Whether the active origin is a subsite (ensures white-label slug fallback). */
  isSubsite?: boolean
}

export function stripControlChars(value: string): string {
  let out = ''
  for (let i = 0; i < value.length; i += 1) {
    const code = value.charCodeAt(i)
    if (code >= 0x20 && code !== 0x7f) {
      out += value[i]
    }
  }
  return out
}

export function hasControlChars(value: string): boolean {
  for (let i = 0; i < value.length; i += 1) {
    const code = value.charCodeAt(i)
    if (code < 0x20 || code === 0x7f) {
      return true
    }
  }
  return false
}

function parseIPv4Literal(host: string): number | null {
  const parts = host.split('.')
  if (parts.length < 1 || parts.length > 4 || parts.some((p) => !p)) return null
  const nums: number[] = []
  for (const part of parts) {
    let parsed: number
    if (/^0x[0-9a-f]+$/i.test(part)) {
      parsed = Number.parseInt(part.slice(2), 16)
    } else if (/^0[0-7]+$/.test(part)) {
      parsed = Number.parseInt(part.slice(1), 8)
    } else if (/^(?:0|[1-9][0-9]*)$/.test(part)) {
      parsed = Number.parseInt(part, 10)
    } else {
      return null
    }
    if (!Number.isFinite(parsed) || parsed < 0) return null
    nums.push(parsed)
  }
  if (nums.length === 1) {
    return nums[0] <= 0xffffffff ? nums[0] >>> 0 : -1
  }
  if (nums.length === 2) {
    return nums[0] <= 0xff && nums[1] <= 0xffffff ? ((nums[0] << 24) | nums[1]) >>> 0 : -1
  }
  if (nums.length === 3) {
    return nums[0] <= 0xff && nums[1] <= 0xff && nums[2] <= 0xffff
      ? ((nums[0] << 24) | (nums[1] << 16) | nums[2]) >>> 0
      : -1
  }
  return nums.every((n) => n <= 0xff)
    ? ((nums[0] << 24) | (nums[1] << 16) | (nums[2] << 8) | nums[3]) >>> 0
    : -1
}

function isCanonicalDottedIpv4(host: string): boolean {
  const parts = host.split('.')
  if (parts.length !== 4) return false
  return parts.every((p) => /^(?:0|[1-9]\d{0,2})$/.test(p) && Number(p) <= 255)
}

function isDisallowedIPv4Int(ip: number): boolean {
  if (ip < 0) return true
  const a = (ip >>> 24) & 0xff
  const b = (ip >>> 16) & 0xff
  if (a === 0 || a === 10 || a === 127) return true
  if (a === 100 && b >= 64 && b <= 127) return true
  if (a === 169 && b === 254) return true
  if (a === 172 && b >= 16 && b <= 31) return true
  if (a === 192 && b === 168) return true
  if (a === 192 && b === 0) return true
  if (a === 198 && (b === 18 || b === 19)) return true
  if (a >= 224) return true
  return false
}

function isUnsafeMetadataOrUnspecifiedIPv4Int(ip: number): boolean {
  if (ip < 0) return true
  const a = (ip >>> 24) & 0xff
  const b = (ip >>> 16) & 0xff
  if (a === 0) return true
  if (a === 169 && b === 254) return true
  if (a >= 224) return true
  return false
}

function parseIPv6Words(rawHost: string): number[] | null {
  const host = rawHost.replace(/^\[|\]$/g, '').split('%')[0].toLowerCase()
  if (!host || !host.includes(':')) return null
  const halves = host.split('::')
  if (halves.length > 2) return null

  const parsePart = (part: string): number[] | null => {
    if (!part) return []
    const segs = part.split(':')
    const words: number[] = []
    for (let i = 0; i < segs.length; i += 1) {
      const seg = segs[i]
      if (seg.includes('.')) {
        if (i !== segs.length - 1) return null
        const v4 = parseIPv4Literal(seg)
        if (v4 === null || v4 < 0) return null
        words.push((v4 >>> 16) & 0xffff, v4 & 0xffff)
      } else {
        if (!/^[0-9a-f]{1,4}$/i.test(seg)) return null
        words.push(Number.parseInt(seg, 16))
      }
    }
    return words
  }

  const left = parsePart(halves[0])
  if (!left) return null
  if (halves.length === 1) {
    return left.length === 8 ? left : null
  }
  const right = parsePart(halves[1])
  if (!right) return null
  const missing = 8 - (left.length + right.length)
  if (missing < 1) return null
  return [...left, ...Array.from({ length: missing }, () => 0), ...right]
}

function isDisallowedIPv6(rawHost: string): boolean {
  const words = parseIPv6Words(rawHost)
  if (!words) return true
  const allZeroExceptLast = words.slice(0, 7).every((w) => w === 0)
  if (allZeroExceptLast && (words[7] === 0 || words[7] === 1)) return true
  if ((words[0] & 0xfe00) === 0xfc00) return true
  if ((words[0] & 0xffc0) === 0xfe80) return true
  if ((words[0] & 0xff00) === 0xff00) return true
  if (words.slice(0, 5).every((w) => w === 0) && (words[5] === 0xffff || words[5] === 0)) {
    const v4 = ((words[6] << 16) | words[7]) >>> 0
    return isDisallowedIPv4Int(v4)
  }
  // IPv4-translated (::ffff:0:0:0/96)
  if (words.slice(0, 4).every((w) => w === 0) && words[4] === 0xffff && words[5] === 0) {
    const v4 = ((words[6] << 16) | words[7]) >>> 0
    return isDisallowedIPv4Int(v4)
  }
  // NAT64 well-known (64:ff9b::/96) and local-use (64:ff9b:1::/48)
  if (words[0] === 0x0064 && words[1] === 0xff9b) {
    if (words[2] === 0x0001) return true
    if (words.slice(2, 6).every((w) => w === 0)) {
      const v4 = ((words[6] << 16) | words[7]) >>> 0
      return isDisallowedIPv4Int(v4)
    }
  }
  return false
}

export function hasExplicitHttpAuthority(rawUrl: string): boolean {
  return /^https?:\/\/[^/?#]/i.test(rawUrl)
}

export function hasNonCanonicalIPv4Authority(rawUrl: string): boolean {
  const match = rawUrl.match(/^[a-z][a-z0-9+.-]*:\/\/([^/?#]+)/i)
  if (!match) return false
  const authority = match[1]
  const hostPart = authority.includes('@') ? authority.slice(authority.lastIndexOf('@') + 1) : authority
  if (hostPart.startsWith('[')) return false
  const host = hostPart.replace(/:\d*$/, '').toLowerCase()
  if (!host) return false
  if (host.endsWith('..')) return true
  const cleanHost = host.replace(/\.$/, '')
  const v4 = parseIPv4Literal(cleanHost)
  if (v4 !== null) {
    return !isCanonicalDottedIpv4(cleanHost)
  }
  const labels = cleanHost.split('.')
  return labels.length >= 1 && labels.every((l) => /^(?:0x[0-9a-f]+|0[0-7]*|\d+)$/i.test(l))
}

export function isUnsafeNonRoutableHost(hostname: string): boolean {
  const lower = hostname.trim().toLowerCase().replace(/^\[|\]$/g, '').replace(/\.+$/, '')
  if (!lower) return true
  if (lower.includes(':')) {
    const words = parseIPv6Words(lower)
    if (!words) return true
    if (words.every((w) => w === 0)) return true
    if (words.slice(0, 7).every((w) => w === 0) && words[7] === 1) return false
    if ((words[0] & 0xffc0) === 0xfe80) return true
    if ((words[0] & 0xff00) === 0xff00) return true
    if (words.slice(0, 5).every((w) => w === 0) && (words[5] === 0xffff || words[5] === 0)) {
      const v4 = ((words[6] << 16) | words[7]) >>> 0
      return isUnsafeMetadataOrUnspecifiedIPv4Int(v4)
    }
    if (words.slice(0, 4).every((w) => w === 0) && words[4] === 0xffff && words[5] === 0) {
      const v4 = ((words[6] << 16) | words[7]) >>> 0
      return isUnsafeMetadataOrUnspecifiedIPv4Int(v4)
    }
    if (words[0] === 0x0064 && words[1] === 0xff9b && words.slice(2, 6).every((w) => w === 0)) {
      const v4 = ((words[6] << 16) | words[7]) >>> 0
      return isUnsafeMetadataOrUnspecifiedIPv4Int(v4)
    }
    return false
  }
  const v4 = parseIPv4Literal(lower)
  if (v4 !== null) {
    if (!isCanonicalDottedIpv4(lower)) return true
    return isUnsafeMetadataOrUnspecifiedIPv4Int(v4)
  }
  return false
}

export function isLocalOrPrivateHost(hostname: string): boolean {
  const lower = hostname.trim().toLowerCase().replace(/^\[|\]$/g, '').replace(/\.+$/, '')
  if (!lower) return true
  if (
    lower === 'localhost' ||
    lower.endsWith('.localhost') ||
    lower.endsWith('.local') ||
    lower.endsWith('.internal')
  ) {
    return true
  }
  if (lower.includes(':')) {
    return isDisallowedIPv6(lower)
  }
  const v4 = parseIPv4Literal(lower)
  if (v4 !== null) {
    if (!isCanonicalDottedIpv4(lower)) return true
    return isDisallowedIPv4Int(v4)
  }
  const labels = lower.split('.')
  if (labels.length >= 1 && labels.every((l) => /^(?:0x[0-9a-f]+|0[0-7]*|\d+)$/i.test(l))) {
    return true
  }
  return false
}

function resolveHttpsPublicAssetUrl(raw: string | undefined, siteRoot: string): string {
  const rawValue = raw ?? ''
  if (hasUnsafeControlOrBackslash(rawValue)) return ''
  const candidate = rawValue.trim()
  if (!candidate || candidate.startsWith('//')) return ''
  if (/^https?:/i.test(candidate) && !hasExplicitHttpAuthority(candidate)) return ''
  if (hasNonCanonicalIPv4Authority(candidate)) return ''
  try {
    const resolved = new URL(candidate, siteRoot)
    if (resolved.protocol !== 'https:') return ''
    if (resolved.username || resolved.password) return ''
    if (isLocalOrPrivateHost(resolved.hostname)) return ''
    return resolved.toString()
  } catch {
    return ''
  }
}

export function normalizeMagpieSiteRoot(baseUrl: string): string {
  if (typeof baseUrl !== 'string' || hasUnsafeControlOrBackslash(baseUrl)) return ''
  const stripped = apiSiteRoot(baseUrl)
  if (!stripped || hasUnsafeControlOrBackslash(stripped)) return ''
  if (!hasExplicitHttpAuthority(stripped)) return ''
  if (hasNonCanonicalIPv4Authority(stripped)) return ''
  try {
    const parsed = new URL(stripped)
    if (parsed.protocol !== 'https:' && parsed.protocol !== 'http:') return ''
    if (isUnsafeNonRoutableHost(parsed.hostname)) return ''
    // Magpie permits plain HTTP only for localhost / loopback / private / *.local endpoints.
    if (parsed.protocol === 'http:' && !isLocalOrPrivateHost(parsed.hostname)) return ''
    parsed.search = ''
    parsed.hash = ''
    parsed.username = ''
    parsed.password = ''
    const trimmedPath = parsed.pathname.replace(/\/+$/, '')
    parsed.pathname = trimmedPath.replace(/(?:\/(?:v1beta|v1))+$/i, '')
    return parsed.toString().replace(/\/+$/, '')
  } catch {
    return ''
  }
}

export function resolveMagpieProviderId(input: {
  providerId?: string
  providerName?: string
  baseUrl?: string
  isSubsite?: boolean
}): string {
  const root = input.baseUrl ? normalizeMagpieSiteRoot(input.baseUrl) : ''
  const rawName = stripControlChars(input.providerName ?? '').trim() || extractHostname(root) || 'AI API Gateway'
  const providerName = rawName.slice(0, MAX_PROVIDER_NAME_LENGTH)
  const rawProviderId = stripControlChars(input.providerId ?? '').trim()
  return (
    (
      rawProviderId ||
      resolveSiteProviderSlug(providerName, {
        isSubsite: input.isSubsite,
        fallbackOrigin: root,
        defaultSlug: 'gateway',
      })
    )
      .toLowerCase()
      .replace(/_/g, '-')
      .replace(/[^a-z0-9.-]+/g, '-')
      .replace(/^-+|-+$/g, '') || 'gateway'
  )
}

/**
 * Builds the official URLSearchParams payload documented at https://usemagpie.ai/docs/import.
 *
 * Endpoints are populated for every protocol this gateway speaks natively so each
 * Magpie-managed agent (Claude Code, Codex, Gemini CLI, OpenCode, Pi, etc.) hits its
 * native wire format without unnecessary translation.
 */
export function buildMagpieImportParams(input: MagpieImportDeeplinkInput): URLSearchParams | null {
  const root = normalizeMagpieSiteRoot(input.baseUrl)
  if (!root) return null

  const rawKey = input.apiKey ?? ''
  if (hasUnsafeControlOrBackslash(rawKey)) return null
  const key = rawKey.trim()

  const rawName = stripControlChars(input.providerName ?? '').trim() || extractHostname(root) || 'AI API Gateway'
  const providerName = rawName.slice(0, MAX_PROVIDER_NAME_LENGTH)
  const providerId = resolveMagpieProviderId({
    providerId: input.providerId,
    providerName,
    baseUrl: root,
    isSubsite: input.isSubsite,
  })

  const entries: [string, string][] = [
    ['name', providerName],
    ['id', providerId],
    ['chat', `${root}/v1`],
    ['responses', `${root}/v1`],
    ['anthropic', root],
    ['gemini', `${root}/v1beta`],
  ]

  if (key) {
    entries.push(['key', key])
  }

  const models = (input.models ?? [])
    .filter((m) => typeof m === 'string' && !hasUnsafeControlOrBackslash(m))
    .map((m) => m.trim())
    .filter((m, idx, arr) => Boolean(m) && arr.indexOf(m) === idx)
  if (models.length > 0) {
    entries.push(['models', models.join(',')])
  }

  let parsedRoot: URL | null = null
  try {
    parsedRoot = new URL(root)
  } catch {
    parsedRoot = null
  }
  if (parsedRoot && parsedRoot.protocol === 'https:' && !isLocalOrPrivateHost(parsedRoot.hostname)) {
    entries.push(['website', root])
    entries.push(['keys', `${root}/keys`])
    const icon = resolveHttpsPublicAssetUrl(input.iconUrl, `${root}/`)
    if (icon) {
      entries.push(['icon', icon])
    }
  }

  return new URLSearchParams(entries)
}

/** Native custom-scheme deeplink (`magpie://import?...`) for desktop Magpie >= 0.1.8. */
export function buildMagpieAppDeeplink(input: MagpieImportDeeplinkInput): string {
  const params = buildMagpieImportParams(input)
  if (!params) return ''
  return `magpie://import?${params.toString()}`
}

/**
 * Web fallback import link (`https://usemagpie.ai/import#...`).
 * Parameters live strictly in the URL fragment so browsers never send the API key to usemagpie.ai.
 */
export function buildMagpieWebFallbackUrl(input: MagpieImportDeeplinkInput): string {
  const params = buildMagpieImportParams(input)
  if (!params) return ''
  return `${MAGPIE_WEB_IMPORT_BASE}#${params.toString()}`
}
