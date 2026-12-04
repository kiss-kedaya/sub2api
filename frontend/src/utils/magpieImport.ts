import { apiSiteRoot } from '@/utils/apiBaseUrl'
import { extractHostname, resolveSiteProviderSlug } from '@/utils/siteBrand'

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

function isLocalOrPrivateHost(hostname: string): boolean {
  const lower = hostname.trim().toLowerCase().replace(/^\[|\]$/g, '')
  if (!lower) return true
  if (lower === 'localhost' || lower === '::1' || lower.endsWith('.local')) return true
  if (/^127\./.test(lower) || /^10\./.test(lower) || /^192\.168\./.test(lower)) return true
  const m172 = lower.match(/^172\.(\d+)\./)
  if (m172) {
    const second = Number(m172[1])
    if (second >= 16 && second <= 31) return true
  }
  return false
}

function resolveHttpsPublicAssetUrl(raw: string | undefined, siteRoot: string): string {
  const candidate = (raw ?? '').trim()
  if (!candidate) return ''
  try {
    const resolved = new URL(candidate, siteRoot)
    if (resolved.protocol !== 'https:') return ''
    if (isLocalOrPrivateHost(resolved.hostname)) return ''
    return resolved.toString()
  } catch {
    return ''
  }
}

export function normalizeMagpieSiteRoot(baseUrl: string): string {
  const stripped = apiSiteRoot(baseUrl)
  if (!stripped) return ''
  try {
    const parsed = new URL(stripped)
    if (parsed.protocol !== 'https:' && parsed.protocol !== 'http:') return ''
    // Magpie permits plain HTTP only for localhost / loopback / private / *.local endpoints.
    if (parsed.protocol === 'http:' && !isLocalOrPrivateHost(parsed.hostname)) return ''
    parsed.search = ''
    parsed.hash = ''
    parsed.username = ''
    parsed.password = ''
    parsed.pathname = parsed.pathname.replace(/(?:\/(?:v1beta|v1))+\/?$/i, '')
    return parsed.toString().replace(/\/+$/, '')
  } catch {
    return ''
  }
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

  const rawName = input.providerName.trim() || extractHostname(root) || 'AI API Gateway'
  const providerName = rawName.slice(0, MAX_PROVIDER_NAME_LENGTH)
  const providerId = (
    input.providerId?.trim() ||
    resolveSiteProviderSlug(providerName, {
      isSubsite: input.isSubsite,
      fallbackOrigin: root,
      defaultSlug: 'gateway',
    })
  )
    .toLowerCase()
    .replace(/_/g, '-')

  const entries: [string, string][] = [
    ['name', providerName],
    ['id', providerId],
    ['chat', `${root}/v1`],
    ['responses', `${root}/v1`],
    ['anthropic', root],
    ['gemini', `${root}/v1beta`],
  ]

  const key = (input.apiKey ?? '').trim()
  if (key) {
    entries.push(['key', key])
  }

  const models = (input.models ?? [])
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
