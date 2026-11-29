import { getActivePinia } from 'pinia'
import { apiClient } from '@/api/client'
import { sanitizeInternalRedirectPath, sanitizeSubsiteHandoffUrl } from './url'

/** Reads OAuth fragment parameters once, then immediately removes secrets from the URL. */
export function consumeOAuthFragment(): URLSearchParams {
  if (typeof window === 'undefined') return new URLSearchParams()
  const raw = window.location.hash
  const params = new URLSearchParams(raw.startsWith('#') ? raw.slice(1) : raw)
  if (raw) {
    const current = new URL(window.location.href)
    const pathname = window.location.pathname || current.pathname
    const search = window.location.search || current.search
    window.history.replaceState(window.history.state, '', `${pathname}${search}`)
  }
  return params
}

/**
 * Removes main-site browser auth storage keys AND resets the active Pinia auth store
 * before redirecting the browser back to a subsite custom domain so no stray main-site
 * session persists in memory or localStorage.
 */
export function clearLocalAuthTokensForHandoff(): void {
  const activePinia = getActivePinia() as
    | {
        _s?: Map<
          string,
          {
            clearAuth?: (options?: { preservePendingAuthSession?: boolean }) => void
          }
        >
      }
    | undefined
  const authStoreInstance = activePinia?._s?.get('auth')
  if (typeof authStoreInstance?.clearAuth === 'function') {
    authStoreInstance.clearAuth({ preservePendingAuthSession: true })
  }
  if (typeof localStorage === 'undefined') return
  localStorage.removeItem('auth_token')
  localStorage.removeItem('refresh_token')
  localStorage.removeItem('auth_user')
  localStorage.removeItem('token_expires_at')
}

export interface SubsiteHandoffPayload {
  subsite_handoff_url?: string | null
  subsite_callback_url?: string | null
  callback_url?: string | null
  subsite_domain?: string | null
  access_token?: string | null
  redirect?: string | null
}

/** Returns true when an auth payload carries any subsite handoff signal. */
export function hasSubsiteHandoffTarget(payload: SubsiteHandoffPayload | null | undefined): boolean {
  if (!payload || typeof payload !== 'object') return false
  return Boolean(
    payload.subsite_domain?.trim() ||
      payload.subsite_handoff_url?.trim() ||
      payload.subsite_callback_url?.trim() ||
      payload.callback_url?.trim(),
  )
}

/**
 * When main-site OAuth completion returns a verified subsite handoff URL
 * (`subsite_handoff_url`, `subsite_callback_url`, or `callback_url`),
 * navigate cleanly via `window.location.replace` so the main-site callback is
 * replaced by the subsite ticket-exchange URL.
 */
export function maybePerformSubsiteHandoff(
  payload: SubsiteHandoffPayload | null | undefined,
  options?: { expectedDomain?: string | null },
): boolean {
  const rawUrl =
    payload?.subsite_handoff_url ||
    payload?.subsite_callback_url ||
    payload?.callback_url
  const expectedDomain = options?.expectedDomain ?? payload?.subsite_domain ?? undefined
  const handoffUrl = sanitizeSubsiteHandoffUrl(rawUrl, expectedDomain)
  if (!handoffUrl) return false
  clearLocalAuthTokensForHandoff()
  if (typeof window !== 'undefined') {
    window.location.replace(handoffUrl)
  }
  return true
}

/**
 * Completes a cross-domain subsite handoff after main-site OAuth or 2FA finishes:
 * 1. If the payload already carries a valid handoff URL (`subsite_callback_url` /
 *    `subsite_handoff_url` / `callback_url`), redirects immediately.
 * 2. Otherwise, if the flow originated from a subsite (`payload.subsite_domain` or
 *    `options.fallbackSubsiteDomain` captured before 2FA), exchanges the main-site
 *    authenticated session for a 30s single-use ticket via `POST /api/v1/auth/subsite-ticket`
 *    and redirects back to `https://<subsite_domain>/auth/subsite-callback#ticket=...`.
 *
 * Fails closed (clears local main-site tokens and throws) if ticket issuance fails
 * so a subsite user is never silently stranded logged into the main site.
 */
export async function completeSubsiteHandoffIfNeeded(
  payload: SubsiteHandoffPayload | null | undefined,
  options?: { fallbackSubsiteDomain?: string | null; redirect?: string | null },
): Promise<boolean> {
  const targetDomain = (payload?.subsite_domain || options?.fallbackSubsiteDomain || '')
    .trim()
    .toLowerCase()
    .replace(/\.$/, '')

  if (maybePerformSubsiteHandoff(payload, { expectedDomain: targetDomain || undefined })) {
    return true
  }

  if (!targetDomain) {
    return false
  }

  const safeRedirect = sanitizeInternalRedirectPath(
    options?.redirect || payload?.redirect,
    '/dashboard',
  )
  const accessToken = typeof payload?.access_token === 'string' ? payload.access_token.trim() : ''

  try {
    const { data } = await apiClient.post<{ callback_url?: string }>(
      '/auth/subsite-ticket',
      {
        subsite_domain: targetDomain,
        redirect: safeRedirect,
      },
      accessToken ? { headers: { Authorization: `Bearer ${accessToken}` } } : undefined,
    )
    const handoffUrl = sanitizeSubsiteHandoffUrl(data?.callback_url, targetDomain)
    if (!handoffUrl) {
      throw new Error('Failed to obtain valid subsite handoff callback URL')
    }
    clearLocalAuthTokensForHandoff()
    if (typeof window !== 'undefined') {
      window.location.replace(handoffUrl)
    }
    return true
  } catch (error) {
    clearLocalAuthTokensForHandoff()
    throw error
  }
}
