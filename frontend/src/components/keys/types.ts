import type { GroupPlatform, SubscriptionType } from '@/types'
import type { GroupSignalSource } from '@/utils/groupRateSignals'

export interface GroupOption {
  value: number
  label: string
  description: string | null
  rate: number
  userRate: number | null
  peakRateEnabled: boolean
  peakStart: string
  peakEnd: string
  peakRateMultiplier: number
  subscriptionType: SubscriptionType
  platform: GroupPlatform
  signals: GroupSignalSource
  showRateChange: boolean
  isSelfOperated?: boolean
  selfOperatedFundingMode?: 'bonus_only' | 'balance_only' | null
  [key: string]: unknown
}

export type KeyProvider = 'anthropic' | 'openai' | 'cn' | 'other'

export interface KeyProviderOption {
  value: KeyProvider
  label: string
  icons: GroupPlatform[]
}

export interface KeyFormData {
  name: string
  group_id: number | null
  group_ids: number[]
  smart_routing: boolean
  status: 'active' | 'inactive'
  use_custom_key: boolean
  custom_key: string
  enable_ip_restriction: boolean
  ip_whitelist: string
  ip_blacklist: string
  enable_quota: boolean
  quota: number | null
  enable_rate_limit: boolean
  rate_limit_5h: number | null
  rate_limit_1d: number | null
  rate_limit_7d: number | null
  enable_expiration: boolean
  expiration_preset: '7' | '30' | '90' | 'custom'
  expiration_date: string
  anthropic_cache_ttl_mode: 'inherit' | 'off' | '1h' | '5m'
  concurrency_limit: number
  deepseek_tool_injection_enabled: boolean
  auto_block_datacenter_ips: boolean
}

export interface SmartRouteBadgeProps {
  name: string
  platform: GroupPlatform
  subscriptionType: SubscriptionType
  rateMultiplier: number
  userRateMultiplier: number | null
  peakRateEnabled: boolean
  peakStart: string
  peakEnd: string
  peakRateMultiplier: number
}

export interface GroupOptionRowProps extends SmartRouteBadgeProps {
  description: string | null
  signals: GroupSignalSource
  showRateChange: boolean
  statusClass: string | null
  selected: boolean
  isSelfOperated?: boolean
  selfOperatedFundingMode?: 'bonus_only' | 'balance_only' | null
  [key: string]: unknown
}

export interface GroupSelectorDropdownPosition {
  top?: number
  bottom?: number
  left: number
  maxHeight: number
}
