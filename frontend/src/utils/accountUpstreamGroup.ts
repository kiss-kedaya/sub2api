import type { Account, AccountListItem, UpstreamKind } from '@/types'
import { sanitizeUrl } from './url'

const DISPLAYABLE_UPSTREAM_KINDS = new Set<UpstreamKind>(['sub2api', 'standard_relay', 'newapi', 'openai_compatible'])

export const UPSTREAM_DEFAULT_GROUP_KEY = '__default__'

export interface ResolvedAccountUpstream {
  key: string
  host: string
  origin: string
  isDefault: boolean
}

export interface UpstreamAccountGroup<T extends AccountListItem = AccountListItem> {
  key: string
  host: string
  origin: string
  isDefault: boolean
  accounts: T[]
  activeCount: number
  issueCount: number
  platforms: string[]
  upstreamKind: UpstreamKind | null
}

/**
 * Normalizes an HTTP(S) URL to a canonical lowercase host (preserving
 * non-default ports, stripping trailing DNS dots and default :80 / :443).
 */
export function normalizeUpstreamHostFromUrl(raw?: string | null): { host: string; origin: string } | null {
  if (typeof raw !== 'string') return null
  const trimmed = raw.trim()
  if (!trimmed) return null
  const safe = sanitizeUrl(trimmed)
  if (!safe) return null
  try {
    const parsed = new URL(safe)
    if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') return null
    const rawHostname = parsed.hostname.toLowerCase().replace(/\.+$/, '')
    if (!rawHostname) return null
    let port = parsed.port
    if ((parsed.protocol === 'https:' && port === '443') || (parsed.protocol === 'http:' && port === '80')) {
      port = ''
    }
    const hostPart = rawHostname.includes(':') && !rawHostname.startsWith('[')
      ? `[${rawHostname}]`
      : rawHostname
    const host = port ? `${hostPart}:${port}` : hostPart
    return {
      host,
      origin: `${parsed.protocol}//${host}`
    }
  } catch {
    return null
  }
}

/**
 * Returns the strictly allowlisted non-secret upstream URL strings for an
 * account, matching the backend's account search fields (never api_key or
 * other credential secrets).
 */
export function getAccountSearchableUpstreamUrls(account: Account | AccountListItem): string[] {
  const credentials = account.credentials as Record<string, unknown> | undefined
  const extra = account.extra as Record<string, unknown> | undefined
  const apiBaseUrls = credentials?.api_base_urls as Record<string, unknown> | undefined

  const candidates = [
    credentials?.base_url,
    credentials?.custom_base_url,
    apiBaseUrls?.chat_completions,
    apiBaseUrls?.responses,
    apiBaseUrls?.anthropic,
    apiBaseUrls?.gemini,
    extra?.custom_base_url,
    extra?.upstream_billing_site
  ]

  return candidates.filter((value): value is string => typeof value === 'string' && value.length > 0)
}

/**
 * Case-insensitive substring match against an account's allowlisted non-secret
 * upstream URL fields.
 */
export function accountMatchesUpstreamUrlSearch(account: Account | AccountListItem, rawSearch: string): boolean {
  const needle = rawSearch.trim().toLowerCase()
  if (!needle) return false
  return getAccountSearchableUpstreamUrls(account).some((url) => url.toLowerCase().includes(needle))
}

/**
 * Resolves the canonical upstream host bucket for an account, matching the
 * backend's `upstream_host` filter precedence.
 */
export function resolveAccountUpstreamGroup(account: Account | AccountListItem): ResolvedAccountUpstream {
  const credentials = account.credentials as Record<string, unknown> | undefined
  const extra = account.extra as Record<string, unknown> | undefined
  const apiBaseUrls = credentials?.api_base_urls as Record<string, unknown> | undefined

  const candidates = [
    credentials?.base_url,
    apiBaseUrls?.chat_completions,
    apiBaseUrls?.responses,
    extra?.upstream_billing_site
  ]

  for (const candidate of candidates) {
    if (typeof candidate !== 'string') continue
    const normalized = normalizeUpstreamHostFromUrl(candidate)
    if (normalized) {
      return {
        key: normalized.host,
        host: normalized.host,
        origin: normalized.origin,
        isDefault: false
      }
    }
  }

  return {
    key: UPSTREAM_DEFAULT_GROUP_KEY,
    host: '',
    origin: '',
    isDefault: true
  }
}

function isAccountHealthyForSummary(account: AccountListItem, nowMs: number): boolean {
  if (account.status !== 'active' || !account.schedulable) return false
  if (account.rate_limit_reset_at && Date.parse(account.rate_limit_reset_at) > nowMs) return false
  if (account.temp_unschedulable_until && Date.parse(account.temp_unschedulable_until) > nowMs) return false
  return true
}

function hasAccountIssueForSummary(account: AccountListItem, nowMs: number): boolean {
  if (account.status === 'error') return true
  if (account.rate_limit_reset_at && Date.parse(account.rate_limit_reset_at) > nowMs) return true
  if (account.temp_unschedulable_until && Date.parse(account.temp_unschedulable_until) > nowMs) return true
  return false
}

/**
 * Groups the current account list by normalized upstream host.
 * Custom upstream hosts appear first (sorted by account count desc, then host
 * asc); accounts without a custom base URL appear last under the default bucket.
 */
export function groupAccountsByUpstream<T extends AccountListItem>(
  accounts: readonly T[],
  nowMs: number = Date.now()
): UpstreamAccountGroup<T>[] {
  const map = new Map<string, UpstreamAccountGroup<T>>()

  for (const account of accounts) {
    const resolved = resolveAccountUpstreamGroup(account)
    let bucket = map.get(resolved.key)
    if (!bucket) {
      bucket = {
        key: resolved.key,
        host: resolved.host,
        origin: resolved.origin,
        isDefault: resolved.isDefault,
        accounts: [],
        activeCount: 0,
        issueCount: 0,
        platforms: [],
        upstreamKind: null
      }
      map.set(resolved.key, bucket)
    }

    bucket.accounts.push(account)
    if (isAccountHealthyForSummary(account, nowMs)) {
      bucket.activeCount += 1
    } else if (hasAccountIssueForSummary(account, nowMs)) {
      bucket.issueCount += 1
    }
    if (account.platform && !bucket.platforms.includes(account.platform)) {
      bucket.platforms.push(account.platform)
    }

    const probe = account.extra?.upstream_billing_probe as { upstream_kind?: unknown } | undefined
    const rawKind = typeof probe?.upstream_kind === 'string' ? probe.upstream_kind.trim() : ''
    if (DISPLAYABLE_UPSTREAM_KINDS.has(rawKind as UpstreamKind)) {
      const kind = rawKind as UpstreamKind
      if (bucket.upstreamKind === null) {
        bucket.upstreamKind = kind
      } else if (bucket.upstreamKind !== kind) {
        bucket.upstreamKind = '' as unknown as UpstreamKind
      }
    }
  }

  return Array.from(map.values())
    .map(group => ({
      ...group,
      upstreamKind: (group.upstreamKind && DISPLAYABLE_UPSTREAM_KINDS.has(group.upstreamKind)) ? group.upstreamKind : null
    }))
    .sort((left, right) => {
      if (left.isDefault !== right.isDefault) {
        return left.isDefault ? 1 : -1
      }
      if (right.accounts.length !== left.accounts.length) {
        return right.accounts.length - left.accounts.length
      }
      return left.host.localeCompare(right.host)
    })
}
