import { hasUnsafeControlOrBackslash } from '@/utils/url'

export interface SiteDisplayNameOptions {
  isSubsite?: boolean
  subsiteDomain?: string | null
  fallbackOrigin?: string | null
  defaultMainName?: string
}

export interface SiteProviderSlugOptions {
  isSubsite?: boolean
  fallbackOrigin?: string | null
  defaultSlug?: string
}

export interface EffectiveApiBaseUrlOptions {
  isSubsite?: boolean
  /** Explicit host-level subsite flag; when provided, only host-level isolation rewrites cross-host URLs. */
  isHostSubsite?: boolean
  subsiteDomain?: string | null
}

const GENERIC_DEFAULT_BRAND = 'sub2api'
const DEFAULT_MAIN_SITE_NAME = 'AI API Gateway'
const DEFAULT_SUBSITE_DISPLAY_NAME = 'API Gateway'
const DEFAULT_SUBSITE_SLUG = 'gateway'

function isGenericDefaultBrand(value: string): boolean {
  return value.trim().toLowerCase() === GENERIC_DEFAULT_BRAND
}

function isLocalOrIpHost(host: string): boolean {
  const normalized = host.trim().toLowerCase()
  if (!normalized || normalized === 'localhost' || normalized === '127.0.0.1' || normalized === '::1' || normalized === '[::1]') {
    return true
  }
  if (/^\d{1,3}(?:\.\d{1,3}){3}$/.test(normalized)) {
    return true
  }
  return normalized.includes(':')
}

function getBrowserOrigin(): string {
  if (typeof window === 'undefined' || !window.location) return ''
  if (!/^https?:$/i.test(window.location.protocol)) return ''
  return window.location.origin.replace(/\/+$/, '')
}

function getBrowserHostname(): string {
  if (typeof window === 'undefined' || !window.location) return ''
  return (window.location.hostname || '').trim().toLowerCase()
}

export function extractHostname(value: string | null | undefined): string {
  const trimmed = (value ?? '').trim()
  if (!trimmed || /\s/.test(trimmed) || hasUnsafeControlOrBackslash(trimmed)) return ''
  try {
    const candidate = /^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//.test(trimmed)
      ? trimmed
      : `https://${trimmed}`
    const parsed = new URL(candidate)
    if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') return ''
    return parsed.hostname.trim().toLowerCase()
  } catch {
    return ''
  }
}

/**
 * Resolve the user-visible site brand name.
 * On subsites, never fall back to the upstream/platform default "Sub2API" —
 * fall back to the subsite domain or current browser hostname instead.
 */
export function resolveSiteDisplayName(
  rawSiteName: string | null | undefined,
  options: SiteDisplayNameOptions = {},
): string {
  const trimmed = (rawSiteName ?? '').trim()
  if (options.isSubsite) {
    if (trimmed && !isGenericDefaultBrand(trimmed)) {
      return trimmed
    }
    return (
      extractHostname(options.subsiteDomain) ||
      extractHostname(options.fallbackOrigin) ||
      getBrowserHostname() ||
      DEFAULT_SUBSITE_DISPLAY_NAME
    )
  }
  if (trimmed) return trimmed
  return options.defaultMainName ?? DEFAULT_MAIN_SITE_NAME
}

function normalizeIdentifierSlug(raw: string): string {
  let slug = raw
    .trim()
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '_')
    .replace(/^_+|_+$/g, '')
  if (!slug) return ''
  if (/^[0-9]/.test(slug)) {
    slug = `p_${slug}`
  }
  return slug.slice(0, 24).replace(/_+$/g, '')
}

/**
 * Derive an ASCII identifier suitable for TOML table keys (`[model_providers.<slug>]`),
 * OpenClaw provider IDs, and skill names without leaking `sub2api` on subsites or custom brands.
 */
export function resolveSiteProviderSlug(
  siteName: string | null | undefined,
  options: SiteProviderSlugOptions = {},
): string {
  const isSubsite = Boolean(options.isSubsite)
  const trimmedName = (siteName ?? '').trim()
  const isDefaultMainName = trimmedName.toLowerCase() === DEFAULT_MAIN_SITE_NAME.toLowerCase()
  if (!isSubsite && isDefaultMainName) {
    return options.defaultSlug || DEFAULT_SUBSITE_SLUG
  }
  const nameSlug = isDefaultMainName ? '' : normalizeIdentifierSlug(trimmedName)
  if (nameSlug && (!isSubsite || !nameSlug.includes(GENERIC_DEFAULT_BRAND))) {
    return nameSlug
  }

  const host = extractHostname(options.fallbackOrigin)
  if (host && !isLocalOrIpHost(host)) {
    const hostSlug = normalizeIdentifierSlug(host)
    if (hostSlug && (!isSubsite || !hostSlug.includes(GENERIC_DEFAULT_BRAND))) {
      return hostSlug
    }
  }

  if (isSubsite) {
    return DEFAULT_SUBSITE_SLUG
  }
  if (options.defaultSlug) {
    return options.defaultSlug
  }
  return DEFAULT_SUBSITE_SLUG
}

/**
 * Derive a shell/TOML-safe environment variable name (`*_API_KEY`) from a provider slug.
 */
export function resolveSiteEnvKeyName(providerSlug: string): string {
  let normalized = providerSlug
    .trim()
    .replace(/[^a-zA-Z0-9]+/g, '_')
    .replace(/^_+|_+$/g, '')
    .toUpperCase()
  if (!normalized) {
    normalized = 'GATEWAY'
  } else if (/^[0-9]/.test(normalized)) {
    normalized = `P_${normalized}`
  }
  return `${normalized}_API_KEY`
}

/**
 * Resolve the API base URL for snippets, deeplinks, and popovers.
 * On subsites, guard against empty or cross-host (main-site) configured URLs by
 * anchoring to the subsite's own domain or current browser origin.
 */
export function resolveEffectiveApiBaseUrl(
  configuredBaseUrl: string | null | undefined,
  options: EffectiveApiBaseUrlOptions = {},
): string {
  const trimmed = (configuredBaseUrl ?? '').trim()
  const hostSubsite =
    options.isHostSubsite !== undefined ? Boolean(options.isHostSubsite) : Boolean(options.isSubsite)
  if (!hostSubsite) {
    return trimmed
  }

  const subsiteHost = extractHostname(options.subsiteDomain)
  const browserOrigin = getBrowserOrigin()
  const browserHost = extractHostname(browserOrigin)
  const localBrowser = isLocalOrIpHost(browserHost)
  const subsiteFallback = (subsiteHost ? `https://${subsiteHost}` : '') || browserOrigin

  if (trimmed) {
    const configuredHost = extractHostname(trimmed)
    if (configuredHost) {
      if (subsiteHost) {
        if (configuredHost === subsiteHost || (!localBrowser && configuredHost === browserHost)) {
          return trimmed
        }
        return subsiteFallback
      }
      if (localBrowser || configuredHost === browserHost) {
        return trimmed
      }
      return browserOrigin
    }
  }

  return subsiteFallback
}

export function sanitizeSingleLineComment(value: string): string {
  return value.replace(/[\r\n]+/g, ' ').trim()
}
