import type {
  SubsiteCertStatus,
  SubsiteCommissionStatus,
  SubsiteDomain,
  SubsiteDomainStatus,
  SubsiteStatus,
} from '@/api/subsiteAdmin'
import type { GroupPlatform } from '@/types'
import { hasUnsafeControlOrBackslash, sanitizeHttpsUrl } from './url'

export type UiBadgeColor = 'primary' | 'secondary' | 'success' | 'info' | 'warning' | 'error' | 'neutral'
export type SubsiteDnsProvider = 'cloudflare' | 'aliyun' | 'dnspod' | 'other'
export type SubsiteDnsHostMode = 'prefix' | 'full'

const MULTI_LEVEL_PUBLIC_SUFFIX_SLDS = new Set([
  'co',
  'com',
  'net',
  'org',
  'edu',
  'gov',
  'ac',
  'mil',
  'or',
  'ne',
  'gr',
])

export function extractSubsiteDnsHostPrefix(fqdn: string): string {
  const clean = (fqdn || '').trim().toLowerCase().replace(/\.$/, '')
  if (!clean) return '@'
  const labels = clean.split('.').filter(Boolean)
  if (labels.length <= 2) return '@'
  const last = labels[labels.length - 1]
  const secondLast = labels[labels.length - 2]
  const rootLabelCount =
    last.length === 2 && MULTI_LEVEL_PUBLIC_SUFFIX_SLDS.has(secondLast) && labels.length >= 3 ? 3 : 2
  if (labels.length <= rootLabelCount) return '@'
  return labels.slice(0, labels.length - rootLabelCount).join('.')
}

export function formatSubsiteDnsHost(fqdn: string, mode: SubsiteDnsHostMode): string {
  const clean = (fqdn || '').trim().toLowerCase().replace(/\.$/, '')
  if (!clean) return ''
  return mode === 'prefix' ? extractSubsiteDnsHostPrefix(clean) : clean
}

export function defaultDnsHostModeForProvider(provider: SubsiteDnsProvider): SubsiteDnsHostMode {
  return provider === 'cloudflare' ? 'full' : 'prefix'
}

export function domainWizardStepForState(dom: SubsiteDomain): 2 | 3 | 4 {
  if (dom.status === 'pending') return 2
  if (dom.status === 'dns_verified') return 3
  return 4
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

export function formatSubsiteUsd(value: number | null | undefined, digits = 2): string {
  const num = Number(value ?? 0)
  if (!Number.isFinite(num)) return '$0.00'
  return `$${num.toFixed(digits)}`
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
 * Validates a subsite logo URL: allows relative `/...` or https:// bitmap URLs and strictly blocks SVG.
 */
export function isForbiddenSvgUrl(raw: string): boolean {
  if (typeof raw !== 'string') return false
  const lower = raw.trim().toLowerCase()
  if (!lower) return false
  if (lower.startsWith('data:image/svg') || lower.includes('image/svg+xml')) return true
  try {
    const parsed = new URL(lower, 'https://placeholder.invalid')
    let decodedPath = parsed.pathname
    try {
      decodedPath = decodeURIComponent(parsed.pathname).toLowerCase()
    } catch {
      decodedPath = parsed.pathname.toLowerCase()
    }
    const cleanPath = decodedPath.split('\0')[0]
    if (cleanPath.endsWith('.svg') || cleanPath.endsWith('.svgz')) return true
    return /\.svgz?(?:$|[/?#\0])/i.test(decodedPath)
  } catch {
    return /\.svgz?(?:[?#\0]|$)/i.test(lower)
  }
}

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
  if (trimmed.startsWith('/') && !trimmed.startsWith('//')) {
    return trimmed
  }
  return sanitizeHttpsUrl(trimmed)
}

export function sanitizeSubsiteContactUrl(raw: string): string {
  return sanitizeHttpsUrl(raw)
}

export function extractSubsiteErrorMessage(error: unknown, fallback: string): string {
  const err = error as {
    message?: string
    response?: { data?: { message?: string; detail?: string } }
  } | null
  return err?.response?.data?.message || err?.response?.data?.detail || err?.message || fallback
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
