/**
 * Sidebar links the tours point at, by route path. AppSidebar puts the value on the link
 * as data-tour (UNavigationMenu forwards data-* attributes, not id).
 */
export const SIDEBAR_TOUR_ANCHORS: Readonly<Record<string, string>> = {
  '/admin/groups': 'sidebar-group-manage',
  '/admin/accounts': 'sidebar-channel-manage',
  '/admin/redeem': 'sidebar-wallet',
  '/keys': 'sidebar-my-keys'
}

export const sidebarAnchor = (path: string) => `[data-tour="${SIDEBAR_TOUR_ANCHORS[path]}"]`

/** The tour selector for each sidebar path, e.g. '[data-tour="sidebar-my-keys"]'. */
export const SIDEBAR_TOUR_SELECTORS: Readonly<Record<string, string>> = Object.fromEntries(
  Object.keys(SIDEBAR_TOUR_ANCHORS).map((path) => [path, sidebarAnchor(path)])
)
