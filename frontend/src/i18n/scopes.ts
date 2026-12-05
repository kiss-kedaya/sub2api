export type LocaleScope = 'console' | 'docs' | 'monitor' | 'partnerNav' | 'admin' | 'subsiteAdmin'

type LocaleScopeLoader = (scopes: LocaleScope[]) => Promise<void>

let registeredLoader: LocaleScopeLoader | null = null

export function registerLocaleScopeLoader(loader: LocaleScopeLoader): void {
  registeredLoader = loader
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

  if (isAuthenticated && isAdmin && !isSubsite) {
    scopes.push('admin')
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
  await registeredLoader(scopes)
}
