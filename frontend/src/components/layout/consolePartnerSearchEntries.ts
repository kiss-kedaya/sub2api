export interface PartnerSearchDestination {
  path: string
  label: string
  icon?: string
  brandIcon?: string
  group: 'admin' | 'personal' | 'settings'
  keywords?: string[]
}

export function buildPersonalPartnerSearchEntries(params: {
  t: (key: string) => string
  showOwnerEntry: boolean
  showApplyEntry: boolean
}): PartnerSearchDestination[] {
  const entries: PartnerSearchDestination[] = []
  if (params.showOwnerEntry) {
    entries.push({
      path: '/subsite-admin',
      label: params.t('nav.subsiteAdmin'),
      icon: 'i-lucide-store',
      group: 'personal',
      keywords: ['subsite', '分站', '分站后台'],
    })
  }
  if (params.showApplyEntry) {
    entries.push({
      path: '/subsite-apply',
      label: params.t('nav.openSubsite'),
      icon: 'i-lucide-store',
      group: 'personal',
      keywords: ['subsite', 'apply', '开通分站'],
    })
  }
  return entries
}

export function buildAdminPartnerSearchEntries(params: {
  t: (key: string) => string
  enabled: boolean
}): PartnerSearchDestination[] {
  if (!params.enabled) return []
  return [
    {
      path: '/admin/subsites',
      label: params.t('nav.subsiteManagement'),
      icon: 'i-lucide-network',
      group: 'admin',
      keywords: ['subsite', '分站', '分销', '域名'],
    },
  ]
}
