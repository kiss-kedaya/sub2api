import type {
  SubsiteCertStatus,
  SubsiteCommissionStatus,
  SubsiteDomain,
  SubsiteDomainErrorCode,
  SubsiteDomainStatus,
  SubsiteStatus,
} from '@/api/subsiteAdmin'
import type { GroupPlatform } from '@/types'
import { extractApiErrorMessage, extractI18nErrorMessage } from './apiError'
import type { UiBadgeColor } from './payoutFormat'
import { hasUnsafeControlOrBackslash, isForbiddenSvgUrl, sanitizeHttpsUrl } from './url'

export { isForbiddenSvgUrl }
export type { UiBadgeColor }

export type SubsiteTranslateFn = (key: string, params?: Record<string, unknown>) => string

export type SubsiteDnsProvider = 'cloudflare' | 'aliyun' | 'dnspod' | 'other'
export type SubsiteDnsHostMode = 'prefix' | 'full'

const COMMON_CCTLD_SECOND_LEVEL_PUBLIC_SUFFIXES: Record<string, ReadonlySet<string>> = {
  au: new Set(['com', 'net', 'org', 'edu', 'gov', 'asn', 'id', 'info', 'conf', 'oz', 'csiro']),
  uk: new Set(['co', 'org', 'me', 'ltd', 'plc', 'net', 'sch', 'nhs', 'police', 'gov', 'ac', 'mod']),
  cn: new Set(['com', 'net', 'org', 'gov', 'edu', 'ac', 'mil', 'bj', 'sh', 'gd', 'zj', 'js', 'hk', 'tw', 'mo']),
  jp: new Set(['co', 'ne', 'or', 'go', 'ac', 'ad', 'ed', 'gr', 'lg']),
  hk: new Set(['com', 'edu', 'gov', 'idv', 'net', 'org']),
  tw: new Set(['com', 'edu', 'gov', 'idv', 'net', 'org', 'ebiz', 'game', 'club']),
  sg: new Set(['com', 'net', 'org', 'gov', 'edu', 'per']),
  nz: new Set(['co', 'net', 'org', 'govt', 'ac', 'school', 'geek', 'gen', 'kiwi', 'maori', 'mil', 'iwi']),
  za: new Set(['co', 'org', 'net', 'gov', 'ac', 'edu', 'law', 'mil', 'nom', 'web']),
  in: new Set(['co', 'net', 'org', 'gen', 'firm', 'ind', 'nic', 'ac', 'edu', 'res', 'gov', 'mil']),
  br: new Set(['com', 'net', 'org', 'gov', 'edu', 'art', 'blog', 'dev', 'eco', 'emp', 'ind', 'inf', 'mil', 'rec', 'srv', 'tmp', 'tv']),
  kr: new Set(['co', 'ne', 'or', 're', 'pe', 'go', 'mil', 'ac', 'hs', 'ms', 'es', 'sc', 'kg']),
  id: new Set(['co', 'or', 'ac', 'sch', 'go', 'mil', 'net', 'web', 'my', 'biz', 'ponpes']),
  my: new Set(['com', 'net', 'org', 'gov', 'edu', 'mil', 'name']),
  th: new Set(['co', 'in', 'ac', 'go', 'mi', 'or', 'net']),
  vn: new Set(['com', 'biz', 'edu', 'gov', 'net', 'org', 'int', 'ac', 'pro', 'info', 'health', 'name']),
  ph: new Set(['com', 'net', 'org', 'gov', 'edu', 'mil', 'ngo', 'i']),
  il: new Set(['co', 'org', 'net', 'ac', 'gov', 'muni', 'idf', 'k12']),
  tr: new Set(['com', 'net', 'org', 'gov', 'edu', 'gen', 'biz', 'info', 'web', 'av', 'dr', 'pol', 'bel', 'tsk', 'k12', 'name', 'bbs', 'tel']),
  mx: new Set(['com', 'org', 'gob', 'edu', 'net']),
  ar: new Set(['com', 'net', 'org', 'gob', 'gov', 'edu', 'int', 'mil', 'tur', 'musica', 'senasa', 'coop', 'mutual']),
  co: new Set(['com', 'net', 'org', 'edu', 'gov', 'mil', 'nom']),
  pe: new Set(['com', 'net', 'org', 'edu', 'gob', 'mil', 'nom']),
  ua: new Set(['com', 'net', 'org', 'gov', 'edu', 'in', 'kiev', 'kyiv']),
  pl: new Set(['com', 'net', 'org', 'gov', 'edu', 'info', 'biz', 'waw', 'krakow']),
  ru: new Set(['com', 'net', 'org', 'pp', 'spb', 'msk']),
  fr: new Set(['asso', 'com', 'gouv', 'nom', 'prd', 'presse', 'tm']),
  at: new Set(['co', 'or', 'gv', 'ac', 'priv']),
  es: new Set(['com', 'nom', 'org', 'gob', 'edu']),
  ng: new Set(['com', 'org', 'gov', 'edu', 'net', 'sch', 'name', 'mobi', 'mil', 'i']),
  ke: new Set(['co', 'or', 'ne', 'go', 'ac', 'sc', 'me', 'mobi', 'info']),
  eg: new Set(['com', 'edu', 'eun', 'gov', 'mil', 'name', 'net', 'org', 'sci']),
  pk: new Set(['com', 'net', 'edu', 'org', 'fam', 'biz', 'web', 'gov', 'gob', 'gok', 'gon', 'gop', 'gos']),
  bd: new Set(['com', 'edu', 'ac', 'net', 'gov', 'org', 'mil', 'info', 'tv', 'sch']),
}

const GENERIC_CCTLD_SECOND_LEVEL_SUFFIXES = new Set([
  'co',
  'com',
  'net',
  'org',
  'edu',
  'gov',
  'gob',
  'ac',
  'mil',
])

function isTwoLevelPublicSuffix(secondLast: string, last: string): boolean {
  if (last.length !== 2) return false
  const exact = COMMON_CCTLD_SECOND_LEVEL_PUBLIC_SUFFIXES[last]
  if (exact) {
    return exact.has(secondLast)
  }
  return GENERIC_CCTLD_SECOND_LEVEL_SUFFIXES.has(secondLast)
}

export function extractSubsiteDnsHostPrefix(fqdn: string): string {
  const clean = (fqdn || '').trim().toLowerCase().replace(/\.$/, '')
  if (!clean) return '@'
  const labels = clean.split('.').filter(Boolean)
  if (labels.length <= 2) return '@'
  const last = labels[labels.length - 1]
  const secondLast = labels[labels.length - 2]
  const rootLabelCount = isTwoLevelPublicSuffix(secondLast, last) && labels.length >= 3 ? 3 : 2
  if (labels.length <= rootLabelCount) return '@'
  return labels.slice(0, labels.length - rootLabelCount).join('.')
}

export function formatSubsiteDnsHost(fqdn: string, mode: SubsiteDnsHostMode): string {
  const clean = (fqdn || '').trim().toLowerCase().replace(/\.$/, '')
  if (!clean) return ''
  return mode === 'prefix' ? extractSubsiteDnsHostPrefix(clean) : clean
}

export function isSubsiteApexDomain(fqdn: string): boolean {
  const normalized = normalizeAndValidateSubsiteDomain(fqdn)
  if (!normalized) return false
  return extractSubsiteDnsHostPrefix(normalized) === '@'
}

export function suggestSubsiteSubdomain(fqdn: string, prefix = 'api'): string {
  const normalized = normalizeAndValidateSubsiteDomain(fqdn)
  if (!normalized) return ''
  if (!isSubsiteApexDomain(normalized)) return normalized
  const safePrefix = (prefix || 'api').trim().toLowerCase().replace(/[^a-z0-9-]/g, '') || 'api'
  return `${safePrefix}.${normalized}`
}

/**
 * Extracts a clean valid domain candidate when a user accidentally pastes a full URL
 * (e.g. `https://api.example.com/dashboard` or `example.com/login`) or types full-width
 * punctuation / stray spaces on mobile keyboards (e.g. `api。example。com`). Returns `null`
 * if the input is already a valid bare domain or cannot be safely cleaned to a valid FQDN.
 */
export function cleanSubsiteDomainCandidate(raw: string): string | null {
  if (typeof raw !== 'string') return null
  const trimmed = raw.trim()
  if (!trimmed || normalizeAndValidateSubsiteDomain(trimmed)) return null
  let candidate = trimmed
    .replace(/[\u3002\uFF0E\uFF61]/g, '.')
    .replace(/\s+/g, '')
    .replace(/^[a-z][a-z0-9+.-]*:\/\//i, '')
    .replace(/^\/\//, '')
  const cutIdx = candidate.search(/[/?#]/)
  if (cutIdx !== -1) {
    candidate = candidate.slice(0, cutIdx)
  }
  // Strip optional :port suffix if user pasted host:443
  candidate = candidate.replace(/:\d+$/, '').trim()
  if (!candidate || candidate.toLowerCase() === trimmed.toLowerCase()) return null
  return normalizeAndValidateSubsiteDomain(candidate)
}

export function defaultDnsHostModeForProvider(provider: SubsiteDnsProvider): SubsiteDnsHostMode {
  return provider === 'cloudflare' ? 'full' : 'prefix'
}

export function domainWizardStepForState(dom: SubsiteDomain, _cnameConfirmed = false): 1 | 2 | 3 {
  if (dom.status === 'disabled') return 1
  if (dom.status === 'pending' || dom.status === 'dns_verified') return 2
  return 3
}

export function domainNeedsOnboardingWizard(dom: SubsiteDomain): boolean {
  if (dom.status === 'pending' || dom.status === 'dns_verified') return true
  return dom.status === 'active' && dom.cert_status !== 'active'
}

export function toGroupPlatform(platform: string | null | undefined): GroupPlatform {
  return ((platform || '').trim().toLowerCase() || 'anthropic') as GroupPlatform
}

export function subsiteLedgerAmountTone(
  status: SubsiteCommissionStatus | string,
  amount?: number | null,
): string {
  if (status === 'reversed' || Number(amount ?? 0) < 0) return 'amount-reversal'
  if (status === 'frozen') return 'amount-pending'
  return 'amount-positive'
}

export const SUBSITE_COMMISSION_LEDGER_SOURCE_TYPES = [
  'usage',
  'media',
  'batch_image',
  'video',
  'ws',
  'tool',
  'main_site_invite_rebate',
  'subsite_invite_rebate',
  'affiliate_wallet_merge',
  'affiliate_rebate_reversal',
  'invite_rebate_excess',
  'invite_rebate_reversal',
  'refund_reversal',
  'thaw',
  'transfer_to_balance',
  'withdrawal_request',
  'withdrawal_refund',
  'redeem_code_issue',
  'redeem_code_revoke',
  'sub_user_transfer',
  'admin_adjust',
] as const

export type SubsiteCommissionLedgerSourceType = (typeof SUBSITE_COMMISSION_LEDGER_SOURCE_TYPES)[number]

export function subsiteCommissionSourceTypeColor(sourceType: string | null | undefined): UiBadgeColor {
  switch ((sourceType || '').trim()) {
    case 'usage':
    case 'media':
    case 'batch_image':
    case 'video':
    case 'ws':
    case 'tool':
      return 'success'
    case 'main_site_invite_rebate':
    case 'subsite_invite_rebate':
    case 'affiliate_wallet_merge':
      return 'primary'
    case 'thaw':
    case 'withdrawal_refund':
    case 'redeem_code_revoke':
      return 'info'
    case 'transfer_to_balance':
    case 'withdrawal_request':
    case 'redeem_code_issue':
    case 'sub_user_transfer':
      return 'warning'
    case 'affiliate_rebate_reversal':
    case 'invite_rebate_excess':
    case 'invite_rebate_reversal':
    case 'refund_reversal':
      return 'error'
    case 'admin_adjust':
    default:
      return 'neutral'
  }
}

export function formatSubsiteUsd(value: number | null | undefined, digits = 2): string {
  const num = Number(value ?? 0)
  if (!Number.isFinite(num)) return '$0.00'
  return num < 0 ? `-$${Math.abs(num).toFixed(digits)}` : `$${num.toFixed(digits)}`
}

/**
 * Formats a USD amount showing at least 2 decimal places while preserving
 * up to 8 significant fractional digits so manual payout amounts never hide
 * sub-cent precision.
 */
export function formatSubsiteExactUsd(value: number | string | null | undefined): string {
  if (typeof value === 'string') {
    const trimmed = value.trim()
    if (/^-?\d+(?:\.\d+)?$/.test(trimmed)) {
      const [intPart, fracPart = ''] = trimmed.split('.')
      const clipped = fracPart.slice(0, 8).replace(/0+$/, '')
      const padded = clipped.length >= 2 ? clipped : clipped.padEnd(2, '0')
      return `$${intPart}.${padded}`
    }
  }
  const num = Number(value ?? 0)
  if (!Number.isFinite(num)) return '$0.00'
  const canonical = Number(num.toPrecision(12))
  const fixed8 = canonical.toFixed(8)
  const trimmed = fixed8.replace(/(\.\d{2,}?)0+$/, '$1')
  return `$${trimmed}`
}

export function formatSubsiteRate(value: number | null | undefined): string {
  const num = Number(value ?? 0)
  if (!Number.isFinite(num)) return '0.00x'
  const rounded = Number(num.toFixed(4))
  return `${rounded}x`
}

export function formatSubsiteDateTime(value: string | null | undefined): string {
  if (!value) return '—'
  const parsed = new Date(value)
  if (Number.isNaN(parsed.getTime())) return '—'
  return parsed.toLocaleString()
}

export function formatSubsiteRelativeTime(
  value: string | null | undefined,
  t: SubsiteTranslateFn,
  nowMs = Date.now(),
): string {
  if (!value) return t('subsiteAdmin.users.neverLoggedIn')
  const parsed = new Date(value)
  const ts = parsed.getTime()
  if (Number.isNaN(ts)) return t('subsiteAdmin.users.neverLoggedIn')

  const diffSec = Math.floor((nowMs - ts) / 1000)
  if (diffSec < 60) return t('subsiteAdmin.users.relativeTime.justNow')
  const diffMin = Math.floor(diffSec / 60)
  if (diffMin < 60) return t('subsiteAdmin.users.relativeTime.minutesAgo', { count: diffMin })
  const diffHour = Math.floor(diffMin / 60)
  if (diffHour < 24) return t('subsiteAdmin.users.relativeTime.hoursAgo', { count: diffHour })
  const diffDay = Math.floor(diffHour / 24)
  if (diffDay < 30) return t('subsiteAdmin.users.relativeTime.daysAgo', { count: diffDay })
  return parsed.toLocaleDateString()
}

export function formatSubsiteSoftDeleteBlockReasons(
  reasons: readonly string[] | null | undefined,
  t: SubsiteTranslateFn,
  te?: (key: string) => boolean,
): string {
  if (!Array.isArray(reasons) || reasons.length === 0) {
    return t('subsiteAdmin.users.softDelete.ineligibleFallback')
  }
  const labels = reasons
    .map((raw) => {
      const code = (raw || '').trim()
      if (!code) return ''
      const i18nKey = `subsiteAdmin.users.softDelete.reasons.${code}`
      if (te) {
        return te(i18nKey) ? t(i18nKey) : code
      }
      const translated = t(i18nKey)
      return translated === i18nKey ? code : translated
    })
    .filter(Boolean)
  if (labels.length === 0) {
    return t('subsiteAdmin.users.softDelete.ineligibleFallback')
  }
  return t('subsiteAdmin.users.softDelete.blockedTooltip', { reasons: labels.join('、') })
}

export function subsiteApplicationStatusColor(status: string): UiBadgeColor {
  switch (status) {
    case 'approved':
      return 'success'
    case 'pending':
      return 'warning'
    case 'rejected':
      return 'error'
    case 'closed':
      return 'neutral'
    default:
      return 'neutral'
  }
}

export function subsiteStatusColor(status: SubsiteStatus | string): UiBadgeColor {
  switch (status) {
    case 'active':
      return 'success'
    case 'pending':
      return 'warning'
    case 'suspended':
      return 'error'
    case 'closed':
      return 'neutral'
    default:
      return 'neutral'
  }
}

export function subsiteDomainStatusColor(status: SubsiteDomainStatus | string): UiBadgeColor {
  switch (status) {
    case 'active':
      return 'success'
    case 'dns_verified':
      return 'primary'
    case 'pending':
      return 'warning'
    case 'disabled':
      return 'error'
    default:
      return 'neutral'
  }
}

export function subsiteCertStatusColor(status: SubsiteCertStatus | string): UiBadgeColor {
  switch (status) {
    case 'active':
      return 'success'
    case 'pending_cert':
      return 'primary'
    case 'pending_dns':
      return 'warning'
    case 'error':
      return 'error'
    default:
      return 'neutral'
  }
}

export function subsiteCommissionStatusColor(status: SubsiteCommissionStatus | string): UiBadgeColor {
  switch (status) {
    case 'thawed':
      return 'success'
    case 'settled':
      return 'primary'
    case 'frozen':
      return 'warning'
    case 'reversed':
      return 'error'
    default:
      return 'neutral'
  }
}

const IPV4_RE = /^\d{1,3}(?:\.\d{1,3}){3}$/
const DOMAIN_LABEL_RE = /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/
const NUMERIC_OR_HEX_IPV4_LABEL_RE = /^(?:\d+|0x[0-9a-f]+)$/

/**
 * Validates a custom subsite domain FQDN client-side (mirrors backend tls-ask checks):
 * lowercase ASCII/punycode labels, at least one dot, valid non-numeric TLD,
 * no canonical/non-canonical IP literals (e.g. 127.1, 0177.0.0.1, 0x7f.0.0.1),
 * no wildcards, no localhost/reserved local suffixes, no control chars or backslashes.
 */
export function normalizeAndValidateSubsiteDomain(raw: string): string | null {
  if (typeof raw !== 'string' || hasUnsafeControlOrBackslash(raw)) return null
  const value = raw.trim().toLowerCase().replace(/\.$/, '')
  if (!value || value.length > 253) return null
  if (value.includes('://') || value.includes('/') || value.includes('*') || value.includes(':')) {
    return null
  }
  if (
    value === 'localhost' ||
    value.endsWith('.localhost') ||
    value.endsWith('.local') ||
    value.endsWith('.internal') ||
    IPV4_RE.test(value)
  ) {
    return null
  }
  const labels = value.split('.')
  if (labels.length < 2) return null
  if (labels.some((label) => !DOMAIN_LABEL_RE.test(label))) return null
  // Reject non-canonical IPv4 literals (e.g. 127.1, 0177.0.0.1, 0x7f.1) and all-numeric TLDs.
  if (labels.every((label) => NUMERIC_OR_HEX_IPV4_LABEL_RE.test(label))) return null
  const tld = labels[labels.length - 1]
  if (tld.length < 2 || !/[a-z]/.test(tld)) return null
  return value
}

/**
 * Validates a subsite logo URL: requires strict https:// bitmap URLs and blocks SVG,
 * control characters, backslashes, and malformed percent-encodings (mirrors backend subsite_context.go).
 */
export function sanitizeSubsiteLogoUrl(raw: string): string {
  if (typeof raw !== 'string' || hasUnsafeControlOrBackslash(raw)) return ''
  const trimmed = raw.trim()
  if (!trimmed) return ''
  try {
    if (hasUnsafeControlOrBackslash(decodeURIComponent(trimmed))) return ''
  } catch {
    return ''
  }
  if (isForbiddenSvgUrl(trimmed)) return ''
  return sanitizeHttpsUrl(trimmed)
}

export function sanitizeSubsiteContactUrl(raw: string): string {
  return sanitizeHttpsUrl(raw)
}

export {
  validateSupportContactInput as validateSubsiteContactInput,
  sanitizeSupportContactText as sanitizeSubsiteContactText,
} from './url'

const KNOWN_DOMAIN_ERROR_CODES = new Set<SubsiteDomainErrorCode>([
  'dns_not_resolved',
  'disallowed_address',
  'unsafe_redirect',
  'timeout',
  'tls_cert_not_ready',
  'no_tls_cert',
  'http_status_error',
  'connection_failed',
  'probe_failed',
])

const LEGACY_HTTP_STATUS_RE = /^HTTPS endpoint returned status (\d{3})\b/i

function resolveDomainErrorCodeAndStatus(
  codeOrRaw: string | null | undefined,
  explicitStatusCode?: number | null,
): { code: SubsiteDomainErrorCode | null; statusCode: number | null } {
  const normalizedStatus =
    typeof explicitStatusCode === 'number' && Number.isFinite(explicitStatusCode) && explicitStatusCode > 0
      ? Math.trunc(explicitStatusCode)
      : null
  const raw = (codeOrRaw || '').trim()
  if (!raw) {
    return { code: null, statusCode: normalizedStatus }
  }
  const lower = raw.toLowerCase()
  if (KNOWN_DOMAIN_ERROR_CODES.has(lower as SubsiteDomainErrorCode)) {
    return { code: lower as SubsiteDomainErrorCode, statusCode: normalizedStatus }
  }
  const statusMatch = LEGACY_HTTP_STATUS_RE.exec(raw)
  if (statusMatch) {
    const parsedStatus = Number.parseInt(statusMatch[1], 10)
    return {
      code: 'http_status_error',
      statusCode: Number.isFinite(parsedStatus) ? parsedStatus : normalizedStatus,
    }
  }
  if (/dns.*(?:not resolved|unresolved|not resolvable|lookup failed|nxdomain)|does not resolve to any ip|no such host|failed to resolve/i.test(raw)) {
    return { code: 'dns_not_resolved', statusCode: normalizedStatus }
  }
  if (/disallowed address|unsafe network|private.*address|loopback/i.test(raw)) {
    return { code: 'disallowed_address', statusCode: normalizedStatus }
  }
  if (/unsafe redirect|disallowed redirect|redirect.*disallowed/i.test(raw)) {
    return { code: 'unsafe_redirect', statusCode: normalizedStatus }
  }
  if (/timed out|timeout|deadline exceeded/i.test(raw)) {
    return { code: 'timeout', statusCode: normalizedStatus }
  }
  if (/no tls cert|did not present a (?:valid )?tls certificate|missing tls/i.test(raw)) {
    return { code: 'no_tls_cert', statusCode: normalizedStatus }
  }
  // Check connection failures BEFORE generic certificate keywords because backend's
  // "HTTPS connection failed; verify CNAME propagation and wait briefly for certificate issuance"
  // mentions "certificate" in its remediation hint.
  if (/connection failed|connection refused|connection reset|failed to connect|dial tcp|\beof\b/i.test(raw)) {
    return { code: 'connection_failed', statusCode: normalizedStatus }
  }
  if (/certificate is not ready|tls certificate|x509:|certificate|tls handshake/i.test(raw)) {
    return { code: 'tls_cert_not_ready', statusCode: normalizedStatus }
  }
  if (/https probe failed|probe failed/i.test(raw)) {
    return { code: 'probe_failed', statusCode: normalizedStatus }
  }
  return { code: null, statusCode: normalizedStatus }
}

/**
 * Localizes subsite domain HTTPS/TLS probe error codes AND all legacy persisted English
 * `cert_error` strings from DB into user-facing i18n copy.
 */
export function localizeSubsiteDomainError(
  codeOrRaw: string | null | undefined,
  statusCode: number | null | undefined,
  t: SubsiteTranslateFn,
): string {
  const raw = (codeOrRaw || '').trim()
  if (!raw) return ''
  const resolved = resolveDomainErrorCodeAndStatus(raw, statusCode)
  if (resolved.code === 'http_status_error') {
    if (resolved.statusCode && resolved.statusCode >= 100) {
      return t('subsiteAdmin.domains.errors.http_status_error_with_code', {
        status: resolved.statusCode,
      })
    }
    return t('subsiteAdmin.domains.errors.http_status_error')
  }
  if (resolved.code) {
    return t(`subsiteAdmin.domains.errors.${resolved.code}`)
  }
  return t('subsiteAdmin.domains.errors.probe_failed')
}

export function resolveSubsiteDomainErrorCode(
  dom: Pick<SubsiteDomain, 'cert_error' | 'cert_error_code' | 'cert_error_status'> | null | undefined,
): SubsiteDomainErrorCode | null {
  if (!dom) return null
  const candidate = dom.cert_error_code?.trim() || dom.cert_error?.trim() || ''
  if (!candidate) return null
  return resolveDomainErrorCodeAndStatus(candidate, dom.cert_error_status).code || 'probe_failed'
}

export function formatSubsiteDomainCertError(
  dom: Pick<SubsiteDomain, 'cert_error' | 'cert_error_code' | 'cert_error_status'> | null | undefined,
  t: SubsiteTranslateFn,
): string {
  if (!dom) return ''
  const candidate = dom.cert_error_code?.trim() || dom.cert_error?.trim() || ''
  if (!candidate) return ''
  return localizeSubsiteDomainError(candidate, dom.cert_error_status, t)
}

export function extractSubsiteErrorMessage(
  error: unknown,
  fallback: string,
  t?: SubsiteTranslateFn,
): string {
  if (t) {
    return extractI18nErrorMessage(error, t, 'subsiteAdmin.errors', fallback)
  }
  return extractApiErrorMessage(error, fallback)
}

export function summarizeAuditDetail(detail: Record<string, unknown> | string | null | undefined): string {
  if (!detail) return '—'
  if (typeof detail === 'string') return detail
  try {
    const entries = Object.entries(detail).filter(([, v]) => v !== undefined && v !== null && v !== '')
    if (entries.length === 0) return '—'
    return entries.map(([k, v]) => `${k}: ${typeof v === 'object' ? JSON.stringify(v) : String(v)}`).join(' · ')
  } catch {
    return '—'
  }
}

const SUBSITE_WILDCARD_PREFIX_RE = /^[a-z0-9](?:[a-z0-9-]{1,30}[a-z0-9])$/

const SUBSITE_WILDCARD_RESERVED_PREFIXES = new Set([
  'www', 'api', 'admin', 'mail', 'email', 'smtp', 'imap', 'pop', 'pop3', 'mx',
  'ns', 'ns1', 'ns2', 'dns', 'edge', 'cf', 'cdn', 'cdn1', 'cdn2', 'static',
  'assets', 'img', 'image', 'images', 'media', 'files', 'file', 'upload', 'uploads', 'download',
  'us', 'eu', 'uk', 'cn', 'hk', 'jp', 'sg', 'kr', 'au',
  'app', 'apps', 'web', 'site', 'portal', 'panel', 'console', 'dashboard', 'manage', 'manager', 'control',
  'pay', 'payment', 'payments', 'billing', 'checkout', 'invoice', 'order', 'orders',
  'auth', 'oauth', 'sso', 'login', 'signin', 'signup', 'register', 'account', 'accounts',
  'status', 'health', 'metrics', 'monitor', 'monitoring', 'ops',
  'docs', 'doc', 'help', 'support', 'ticket', 'tickets', 'faq',
  'blog', 'news', 'about', 'legal', 'privacy', 'terms', 'security', 'abuse',
  'postmaster', 'hostmaster', 'webmaster', 'administrator', 'root',
  'system', 'sys', 'internal', 'intranet', 'private', 'public',
  'vpn', 'proxy', 'gateway', 'gw', 'relay', 'node', 'nodes', 'cluster',
  'staging', 'stage', 'dev', 'devel', 'test', 'testing', 'qa',
  'beta', 'alpha', 'demo', 'sandbox', 'preview', 'canary',
  'local', 'localhost', 'ftp', 'sftp', 'ssh', 'git', 'repo',
  'webhook', 'webhooks', 'callback', 'callbacks', 'ws', 'wss', 'mcp',
  'subsite', 'subsites', 'platform', 'official', 'main', 'master', 'primary',
  'verify', 'acme', 'letsencrypt', 'caddy', 'nginx', 'cloudflare', 'safeline',
])

export interface WildcardPrefixValidationResult {
  valid: boolean
  normalized: string
  reason?: 'invalid' | 'reserved'
}

export function validateSubsiteWildcardPrefix(raw: string): WildcardPrefixValidationResult {
  if (typeof raw !== 'string' || hasUnsafeControlOrBackslash(raw)) {
    return { valid: false, normalized: '', reason: 'invalid' }
  }
  const normalized = raw.trim().toLowerCase()
  if (!normalized) {
    return { valid: false, normalized: '', reason: 'invalid' }
  }
  if (SUBSITE_WILDCARD_RESERVED_PREFIXES.has(normalized) || normalized.startsWith('xn--')) {
    return { valid: false, normalized, reason: 'reserved' }
  }
  if (normalized.length < 3 || normalized.length > 32 || !SUBSITE_WILDCARD_PREFIX_RE.test(normalized)) {
    return { valid: false, normalized, reason: 'invalid' }
  }
  return { valid: true, normalized }
}
