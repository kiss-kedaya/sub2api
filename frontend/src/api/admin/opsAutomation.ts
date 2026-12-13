import { apiClient } from '../client'
export interface OAuthDefaults { enabled: boolean; platform: string; concurrency: number; priority: number; load_factor: number; group_ids: number[] }
export interface OpsAutomationConfig {
  revision: string; updated_at: string; oauth: OAuthDefaults[]; ramp_suspended?: boolean
  oauth_fallback: { enabled: boolean; group_ids: number[]; minimum_quality: number; minimum_quota_percent: number; maximum_load_percent: number }
  admission: { enabled: boolean; platforms: string[]; model: string }
  ramp: { enabled: boolean; group_ids: number[]; successes_per_step: number; step: number; maximum: number; cooldown_seconds: number }
  ranking: { enabled: boolean; group_ids: number[]; mode: string; window_minutes: number; minimum_samples: number; quality_weight: number; latency_weight: number; cost_weight: number }
}
export const getAutomation = async () => (await apiClient.get<OpsAutomationConfig>('/admin/ops-automation')).data
export const saveAutomation = async (config: OpsAutomationConfig) => (await apiClient.put<OpsAutomationConfig>('/admin/ops-automation', config)).data
