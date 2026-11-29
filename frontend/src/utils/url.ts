/**
 * 验证并规范化 URL
 * 默认只接受绝对 URL（以 http:// 或 https:// 开头），可按需允许相对路径
 * @param value 用户输入的 URL
 * @returns 规范化后的 URL，如果无效则返回空字符串
 */
type SanitizeOptions = {
  allowRelative?: boolean
  allowDataUrl?: boolean
}

export function hasUnsafeControlOrBackslash(value: string): boolean {
  for (let i = 0; i < value.length; i += 1) {
    const code = value.charCodeAt(i)
    if (code < 0x20 || code === 0x7f || code === 0x5c) {
      return true
    }
  }
  return false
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
  const trimmed = value.trim()
  if (!trimmed) {
    return ''
  }

  if (options.allowRelative && trimmed.startsWith('/') && !trimmed.startsWith('//') && !hasUnsafeControlOrBackslash(trimmed)) {
    return trimmed
  }

  // 允许 data:image/ 开头的 data URL（仅限图片类型）
  if (options.allowDataUrl && trimmed.startsWith('data:image/')) {
    return trimmed
  }

  // 只接受绝对 URL，不使用 base URL 来避免相对路径被解析为当前域名
  // 检查是否以 http:// 或 https:// 开头
  if (!trimmed.match(/^https?:\/\//i)) {
    return ''
  }

  try {
    const parsed = new URL(trimmed)
    const protocol = parsed.protocol.toLowerCase()
    if (protocol !== 'http:' && protocol !== 'https:') {
      return ''
    }
    return parsed.toString()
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
 * 校验后端下发的分站 OAuth 回跳地址（必须指向 https://<subsite>/auth/subsite-callback#ticket=...，
 * 拦截控制字符、反斜杠、凭证、空票据、域名不匹配与任意开放重定向路径）。
 */
export function sanitizeSubsiteHandoffUrl(value: unknown, expectedDomain?: string | null): string {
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
    if (parsed.pathname !== '/auth/subsite-callback') {
      return ''
    }
    if (expectedDomain && expectedDomain.trim()) {
      const normalizedExpected = expectedDomain.trim().toLowerCase().replace(/\.$/, '')
      if (parsed.hostname.toLowerCase() !== normalizedExpected) {
        return ''
      }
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
