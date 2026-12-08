export const SUBSITE_MONITOR_V2_BASE = '/subsite-admin/self-operated/channel-monitor-v2'

export function resolveScopedMonitorV2Base(scope: string): string {
  if (scope === 'subsite') return SUBSITE_MONITOR_V2_BASE
  return '/channel-monitor-v2'
}
