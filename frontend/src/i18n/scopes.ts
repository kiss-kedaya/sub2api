export type LocaleScope = 'admin' | 'subsiteAdmin'

type LocaleScopeLoader = (scopes: LocaleScope[]) => Promise<void>

let registeredLoader: LocaleScopeLoader | null = null

export function registerLocaleScopeLoader(loader: LocaleScopeLoader): void {
  registeredLoader = loader
}

export function resolveRouteLocaleScopes(
  path: string,
  isAuthenticated: boolean,
  isAdmin: boolean,
  isSubsite = false
): LocaleScope[] {
  const scopes: LocaleScope[] = []
  if (isAuthenticated && isAdmin && !isSubsite) {
    scopes.push('admin')
  }
  if (
    !isSubsite &&
    isAuthenticated &&
    (path === '/subsite-admin' ||
      path.startsWith('/subsite-admin/') ||
      path === '/subsite-apply' ||
      path.startsWith('/subsite-apply/') ||
      (isAdmin && (path === '/admin/subsites' || path.startsWith('/admin/subsites/'))))
  ) {
    scopes.push('subsiteAdmin')
  }
  return scopes
}

export async function ensureLocaleScopes(scopes: LocaleScope[]): Promise<void> {
  if (scopes.length === 0 || !registeredLoader) return
  await registeredLoader(scopes)
}
