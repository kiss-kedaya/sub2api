/**
 * 验证并规范化 URL
 * 默认只接受绝对 URL（以 http:// 或 https:// 开头），可按需允许相对路径
 * @param value 用户输入的 URL
 * @returns 规范化后的 URL，如果无效则返回空字符串
 */
type SanitizeOptions = {
  allowRelative?: boolean
  allowDataUrl?: boolean
  forbidSvg?: boolean
}

const SAFE_RASTER_DATA_URL_RE =
  /^data:image\/(?:png|jpeg|jpg|gif|webp|avif|bmp|x-icon|vnd\.microsoft\.icon)(?:;[a-z0-9.+-]+=[^;,]+)*(?:;base64)?,/i

const SVG_QUERY_PARAM_KEYS = new Set([
  'format',
  'ext',
  'extension',
  'type',
  'mime',
  'mimetype',
  'content_type',
  'content-type',
  'file',
  'filename',
  'image',
  'img',
  'src',
  'url',
])

export function hasUnsafeControlOrBackslash(value: string): boolean {
  for (let i = 0; i < value.length; i += 1) {
    const code = value.charCodeAt(i)
    if (code < 0x20 || code === 0x7f || code === 0x5c) {
      return true
    }
  }
  return false
}

const ENCODED_CONTROL_OR_BACKSLASH_RE = /%(?:0[0-9a-f]|1[0-9a-f]|5c|7f)/i

function decodeURIComponentSafe(value: string, maxPasses = 4): string {
  let current = value
  for (let pass = 0; pass < maxPasses; pass += 1) {
    try {
      const next = decodeURIComponent(current)
      if (next === current) break
      current = next
    } catch {
      break
    }
  }
  return current
}

/**
 * 识别所有 SVG 图片 URL 形态（data:image/svg+xml、.svg/.svgz 路径含多层编码或矩阵参数，
 * 以及 ?format=svg / ?ext=svg / ?type=image/svg+xml 等查询参数变形）。
 */
export function isForbiddenSvgUrl(raw: unknown): boolean {
  if (typeof raw !== 'string') return false
  const lower = raw.trim().toLowerCase()
  if (!lower) return false
  if (lower.startsWith('data:image/svg') || lower.includes('image/svg+xml')) return true
  const decodedRaw = decodeURIComponentSafe(lower)
  if (decodedRaw.startsWith('data:image/svg') || decodedRaw.includes('image/svg+xml')) return true

  try {
    const parsed = new URL(lower, 'https://placeholder.invalid')
    const decodedPath = decodeURIComponentSafe(parsed.pathname).toLowerCase()
    const cleanPath = decodedPath.split('\0')[0]
    if (cleanPath.endsWith('.svg') || cleanPath.endsWith('.svgz')) return true
    if (/\.svgz?(?:$|[/?#;\0])/i.test(decodedPath)) return true

    for (const [key, val] of parsed.searchParams.entries()) {
      const k = key.trim().toLowerCase()
      const v = decodeURIComponentSafe(val).trim().toLowerCase()
      if (v.includes('image/svg')) return true
      if (/\.svgz?(?:$|[/?#;\0])/i.test(v)) return true
      if (SVG_QUERY_PARAM_KEYS.has(k) && (v === 'svg' || v === 'svgz')) return true
    }
    return false
  } catch {
    return /\.svgz?(?:[?#;\0]|$)/i.test(decodedRaw) || /(?:^|[?&])(?:format|ext|type|mime)=svgz?(?:&|$)/i.test(decodedRaw)
  }
}

function extractRawRedirectPathCandidate(path: unknown): string {
  if (typeof path === 'string') {
    return path
  }
  if (Array.isArray(path)) {
    for (const item of path) {
      if (typeof item === 'string') {
        if (hasUnsafeControlOrBackslash(item)) {
          return item
        }
        if (item.trim()) {
          return item
        }
      }
    }
  }
  return ''
}

/**
 * 规范化站内相对跳转路径，拦截协议相对路径、反斜杠、控制字符（含 \t/\r/\n）与跨源解析绕过。
 * 兼容 Vue Router 重复 query 参数产生的数组与非字符串输入。
 */
export function sanitizeInternalRedirectPath(
  path: unknown,
  fallback = '/dashboard',
): string {
  const raw = extractRawRedirectPathCandidate(path)
  if (hasUnsafeControlOrBackslash(raw)) {
    return fallback
  }
  const value = raw.trim()
  if (!value) {
    return fallback
  }
  if (!value.startsWith('/') || value.startsWith('//') || value.includes('://')) {
    return fallback
  }
  if (
    ENCODED_CONTROL_OR_BACKSLASH_RE.test(value) ||
    hasUnsafeControlOrBackslash(decodeURIComponentSafe(value))
  ) {
    return fallback
  }
  if (typeof window !== 'undefined' && window.location?.origin) {
    try {
      const resolved = new URL(value, window.location.origin)
      if (resolved.origin !== window.location.origin) {
        return fallback
      }
    } catch {
      return fallback
    }
  }
  return value
}

export function sanitizeUrl(value: string, options: SanitizeOptions = {}): string {
  if (typeof value !== 'string' || hasUnsafeControlOrBackslash(value)) {
    return ''
  }
  const trimmed = value.trim()
  if (!trimmed) {
    return ''
  }

  const blockSvg = Boolean(options.forbidSvg || options.allowDataUrl)

  if (
    options.allowRelative &&
    trimmed.startsWith('/') &&
    !trimmed.startsWith('//') &&
    !trimmed.includes('://')
  ) {
    try {
      if (hasUnsafeControlOrBackslash(decodeURIComponent(trimmed))) {
        return ''
      }
    } catch {
      return ''
    }
    if (blockSvg && isForbiddenSvgUrl(trimmed)) {
      return ''
    }
    return trimmed
  }

  // 允许安全位图 data:image/ URL（严禁 SVG）
  if (options.allowDataUrl && trimmed.toLowerCase().startsWith('data:image/')) {
    if (isForbiddenSvgUrl(trimmed) || !SAFE_RASTER_DATA_URL_RE.test(trimmed)) {
      return ''
    }
    return trimmed
  }

  // 只接受绝对 URL，不使用 base URL 来避免相对路径被解析为当前域名
  // 检查是否以 http:// 或 https:// 开头
  if (!trimmed.match(/^https?:\/\//i)) {
    return ''
  }

  if (blockSvg && isForbiddenSvgUrl(trimmed)) {
    return ''
  }

  try {
    const parsed = new URL(trimmed)
    const protocol = parsed.protocol.toLowerCase()
    if (protocol !== 'http:' && protocol !== 'https:') {
      return ''
    }
    const normalized = parsed.toString()
    if (blockSvg && isForbiddenSvgUrl(normalized)) {
      return ''
    }
    return normalized
  } catch {
    return ''
  }
}

/**
 * 校验并规范化站内重定向路径，统一委托给 sanitizeInternalRedirectPath。
 */
export function sanitizeRedirectPath(
  path: unknown,
  fallback = '/dashboard',
): string {
  return sanitizeInternalRedirectPath(path, fallback)
}

function isLocalDevHostname(hostname: string): boolean {
  const lower = hostname.toLowerCase()
  return lower === 'localhost' || lower === '127.0.0.1' || lower === '[::1]'
}

/**
 * 严格校验仅限 https:// 的外链（如分站客服链接），拒绝控制字符、反斜杠、内嵌凭证及非 https 协议。
 */
export function sanitizeHttpsUrl(value: unknown, options: { allowLocalHttp?: boolean } = {}): string {
  if (typeof value !== 'string') return ''
  if (hasUnsafeControlOrBackslash(value)) return ''
  const trimmed = value.trim()
  if (!trimmed) return ''
  try {
    const parsed = new URL(trimmed)
    const protocol = parsed.protocol.toLowerCase()
    if (parsed.username || parsed.password) return ''
    if (protocol === 'https:') return parsed.toString()
    if (options.allowLocalHttp && protocol === 'http:' && isLocalDevHostname(parsed.hostname)) {
      return parsed.toString()
    }
    return ''
  } catch {
    return ''
  }
}

const FORBIDDEN_SUPPORT_CONTACT_PREFIX_RE =
  /^(?:http:\/\/|ftp:\/\/|file:\/\/|ws:\/\/|wss:\/\/|\/\/|javascript:|vbscript:|data:|blob:|about:)/i
const FORBIDDEN_SUPPORT_CONTACT_SUBSTR_RE = /(?:javascript:|vbscript:|data:text\/)/i

/**
 * 校验客服联系方式：支持空字符串、合法 https:// 链接，或不超过 300 字符的普通文本（微信号、QQ 群、邮箱等）；
 * 明确拒绝不安全/可执行协议、HTML 标签、反斜杠与控制字符。
 */
export function validateSupportContactInput(value: unknown): boolean {
  if (typeof value !== 'string' || hasUnsafeControlOrBackslash(value)) return false
  const trimmed = value.trim()
  if (!trimmed) return true
  if (/[<>]/.test(trimmed)) return false
  if (/^https:\/\//i.test(trimmed)) {
    return trimmed.length <= 512 && Boolean(sanitizeHttpsUrl(trimmed))
  }
  if ([...trimmed].length > 300) return false
  const compact = trimmed.replace(/\s+/g, '')
  if (FORBIDDEN_SUPPORT_CONTACT_PREFIX_RE.test(compact) || FORBIDDEN_SUPPORT_CONTACT_SUBSTR_RE.test(compact)) {
    return false
  }
  return true
}

/**
 * 提取非 https:// 链接的纯文本客服联系方式；若为合法 https:// 链接或不安全内容则返回空字符串。
 */
export function sanitizeSupportContactText(value: unknown): string {
  if (typeof value !== 'string') return ''
  const trimmed = value.trim()
  if (!trimmed || sanitizeHttpsUrl(trimmed)) return ''
  return validateSupportContactInput(trimmed) ? trimmed : ''
}

/**
 * 校验后端下发的 OAuth authorize_url（允许安全 https://、本地开发 http://localhost，
 * 或站内相对路径 /...；拒绝 javascript:、data:、协议相对路径、控制字符、反斜杠与内嵌凭证）。
 */
export function sanitizeOAuthAuthorizeUrl(value: unknown): string {
  if (typeof value !== 'string') return ''
  if (hasUnsafeControlOrBackslash(value)) return ''
  const trimmed = value.trim()
  if (!trimmed) return ''
  if (trimmed.startsWith('/')) {
    return sanitizeInternalRedirectPath(trimmed, '')
  }
  return sanitizeHttpsUrl(trimmed, { allowLocalHttp: true })
}

/**
 * 校验主站 OAuth Broker Origin（只保留规范化 scheme://host[:port]，防止路径注入或开放重定向）。
 */
export function sanitizeOAuthBrokerOrigin(value: unknown): string {
  if (typeof value !== 'string') return ''
  if (hasUnsafeControlOrBackslash(value)) return ''
  const trimmed = value.trim()
  if (!trimmed) return ''
  try {
    const parsed = new URL(trimmed)
    const protocol = parsed.protocol.toLowerCase()
    if (parsed.username || parsed.password) return ''
    if (protocol !== 'https:' && !(protocol === 'http:' && isLocalDevHostname(parsed.hostname))) {
      return ''
    }
    return parsed.origin
  } catch {
    return ''
  }
}

/**
 * 校验后端下发的分站 OAuth 回跳地址（必须显式匹配 expectedDomain 且指向
 * https://<expectedDomain>/auth/subsite-callback#ticket=...，
 * 拦截空 expectedDomain、控制字符、反斜杠、凭证、空票据、域名不匹配与任意开放重定向路径）。
 */
export function sanitizeSubsiteHandoffUrl(value: unknown, expectedDomain?: string | null): string {
  if (typeof value !== 'string') return ''
  if (hasUnsafeControlOrBackslash(value)) return ''
  const trimmed = value.trim()
  if (!trimmed) return ''
  const normalizedExpected =
    typeof expectedDomain === 'string'
      ? expectedDomain.trim().toLowerCase().replace(/\.$/, '')
      : ''
  if (!normalizedExpected || hasUnsafeControlOrBackslash(normalizedExpected)) {
    return ''
  }
  try {
    const parsed = new URL(trimmed)
    const protocol = parsed.protocol.toLowerCase()
    if (parsed.username || parsed.password) return ''
    if (protocol !== 'https:' && !(protocol === 'http:' && isLocalDevHostname(parsed.hostname))) {
      return ''
    }
    if (parsed.pathname !== '/auth/handoff-callback' && parsed.pathname !== '/auth/subsite-callback') {
      return ''
    }
    if (parsed.hostname.toLowerCase() !== normalizedExpected) {
      return ''
    }
    const rawHash = parsed.hash.startsWith('#') ? parsed.hash.slice(1) : parsed.hash
    const hashParams = new URLSearchParams(rawHash)
    if (!(hashParams.get('ticket') || '').trim()) {
      return ''
    }
    return parsed.toString()
  } catch {
    return ''
  }
}
