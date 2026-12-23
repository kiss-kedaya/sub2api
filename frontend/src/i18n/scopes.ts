export type LocaleScope = 'console' | 'docs' | 'monitor' | 'partnerNav' | 'payout' | 'admin' | 'subsiteAdmin' | 'setup'

type LocaleScopeLoader = (scopes: LocaleScope[]) => Promise<void>
type LocaleScopeLoadedChecker = (scopes: LocaleScope[]) => boolean

let registeredLoader: LocaleScopeLoader | null = null
let registeredLoadedChecker: LocaleScopeLoadedChecker | null = null

export function registerLocaleScopeLoader(loader: LocaleScopeLoader): void {
  registeredLoader = loader
}

export function registerLocaleScopeLoadedChecker(checker: LocaleScopeLoadedChecker): void {
  registeredLoadedChecker = checker
}

export function areLocaleScopesLoaded(scopes: LocaleScope[]): boolean {
  if (scopes.length === 0) return true
  if (!registeredLoadedChecker) return false
  return registeredLoadedChecker(scopes)
}

function matchesRoutePrefix(path: string, prefixes: readonly string[]): boolean {
  return prefixes.some((prefix) => path === prefix || path.startsWith(`${prefix}/`))
}

const PUBLIC_CONSOLE_SCOPE_PREFIXES = ['/payment', '/teams/invite', '/model-plaza', '/key-usage'] as const
const DOCS_SCOPE_PREFIXES = ['/docs', '/agent-setup', '/connect', '/custom'] as const
const MONITOR_SCOPE_PREFIXES = [
  '/channels',
  '/available-channels',
  '/monitor',
  '/vendor-status',
  '/signals',
  '/status',
  '/admin',
  '/subsite-admin',
  '/dashboard',
  '/keys',
  '/connect',
  '/docs',
  '/agent-setup',
  '/tickets',
] as const

export function resolveRouteLocaleScopes(
  path: string,
  isAuthenticated: boolean,
  isAdmin: boolean,
  isSubsite = false
): LocaleScope[] {
  const scopes: LocaleScope[] = []

  if (isAuthenticated || matchesRoutePrefix(path, PUBLIC_CONSOLE_SCOPE_PREFIXES)) {
    scopes.push('console')
  }

  if (isAuthenticated || matchesRoutePrefix(path, DOCS_SCOPE_PREFIXES)) {
    scopes.push('docs')
  }

  if (isAuthenticated && matchesRoutePrefix(path, MONITOR_SCOPE_PREFIXES)) {
    scopes.push('monitor')
  }

  if (isAuthenticated && !isSubsite) {
    scopes.push('partnerNav')
  }

  if (!isSubsite && matchesRoutePrefix(path, ['/setup'])) {
    scopes.push('setup')
  }

  if (
    !isSubsite &&
    ((isAuthenticated && isAdmin) || path === '/legal/admin-compliance')
  ) {
    scopes.push('admin')
  }

  if (
    !isSubsite &&
    isAuthenticated &&
    (matchesRoutePrefix(path, ['/subsite-admin', '/affiliate']) ||
      (isAdmin && matchesRoutePrefix(path, ['/admin/subsites', '/admin/affiliates'])))
  ) {
    scopes.push('payout')
  }

  if (
    !isSubsite &&
    isAuthenticated &&
    (matchesRoutePrefix(path, ['/subsite-admin', '/subsite-apply']) ||
      (isAdmin && matchesRoutePrefix(path, ['/admin/subsites'])))
  ) {
    scopes.push('subsiteAdmin')
  }

  return scopes
}

export async function ensureLocaleScopes(scopes: LocaleScope[]): Promise<void> {
  if (scopes.length === 0 || !registeredLoader) return
  if (registeredLoadedChecker?.(scopes)) return
  await registeredLoader(scopes)
}
