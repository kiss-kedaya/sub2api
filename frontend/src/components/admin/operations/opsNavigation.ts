import { computed } from 'vue'
import { useAuthStore } from '@/stores/auth'
import { useAdminSettingsStore } from '@/stores/adminSettings'
import { FeatureFlags, makeSidebarFlag } from '@/utils/featureFlags'
import {
  applyFeatureFlags,
  getOperationsPages,
  isOperationsPageActive,
  operationsAreas,
  type OperationsArea,
  type OperationsItem,
  type OperationsPage,
} from './opsNavigationData'

export {
  applyFeatureFlags,
  getOperationsPages,
  isOperationsPageActive,
  operationsAreas,
  type OperationsArea,
  type OperationsPage,
}

export function useOperationsNavigation() {
  const auth = useAuthStore()
  const settings = useAdminSettingsStore()
  const flags = {
    channelMonitor: makeSidebarFlag(FeatureFlags.channelMonitor),
    opsMonitoring: () => settings.opsMonitoringEnabled,
  }
  return computed(() => {
    if (!auth.isAdmin || auth.isAdminObserver) return []
    return operationsAreas.map(area => ({
      ...area,
      items: applyFeatureFlags<OperationsItem>(area.items.map(item => ({ ...item, featureFlag: item.feature ? flags[item.feature] : undefined })))
        .filter(item => !auth.isSimpleMode || !item.hideInSimpleMode),
    })).filter(area => area.items.length)
  })
}
