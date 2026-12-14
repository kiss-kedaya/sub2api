import { adminAPI } from '@/api/admin'
import type {
  BillingPreviewRequest,
  BillingPreviewResult,
  Channel,
  CreateChannelRequest,
  DomesticPricingBatchRequest,
  DomesticPricingBatchResult,
  ModelDefaultPricing,
  PricingIntegrityFilter,
  PricingIntegrityReport,
  SyncPricingModelsResult,
  SyncUpstreamTimePricingRequest,
  SyncUpstreamTimePricingResult,
  UpdateChannelRequest,
} from '@/api/admin/channels'
import type { SubsiteBatchResult } from '@/api/subsiteAdmin'
import type { GroupPlatform } from '@/types'

export type ChannelBatchAction = 'enable' | 'disable' | 'delete'

export interface ChannelGroupOption {
  id: number
  name: string
  platform: GroupPlatform
  rate_multiplier: number
  account_count?: number
}

export interface ChannelAccountOption {
  id: number
  name: string
  platform: string
}

export interface ChannelsAdapter {
  listChannels: (
    page: number,
    pageSize: number,
    filters?: {
      status?: string
      search?: string
      sort_by?: string
      sort_order?: 'asc' | 'desc'
    },
    options?: { signal?: AbortSignal },
  ) => Promise<{ items: Channel[]; total: number }>
  getChannelById: (id: number) => Promise<Channel>
  createChannel: (req: CreateChannelRequest) => Promise<Channel>
  updateChannel: (id: number, req: UpdateChannelRequest) => Promise<Channel>
  duplicateChannel?: (id: number, req?: { name?: string }) => Promise<Channel>
  batchChannels?: (ids: number[], action: ChannelBatchAction) => Promise<SubsiteBatchResult>
  deleteChannel: (id: number) => Promise<void>
  getModelDefaultPricing: (model: string) => Promise<ModelDefaultPricing>
  syncPricingModels: (platform: string) => Promise<SyncPricingModelsResult>
  syncUpstreamTimePricing?: (req: SyncUpstreamTimePricingRequest) => Promise<SyncUpstreamTimePricingResult>
  getDomesticPricingBatch?: (req: DomesticPricingBatchRequest) => Promise<DomesticPricingBatchResult>
  previewBillingResolution?: (req: BillingPreviewRequest) => Promise<BillingPreviewResult>
  getPricingIntegrity?: (filters?: PricingIntegrityFilter) => Promise<PricingIntegrityReport>
  listGroups: () => Promise<ChannelGroupOption[]>
  searchAccounts?: (
    platform: string,
    keyword: string,
    options?: { signal?: AbortSignal },
  ) => Promise<ChannelAccountOption[]>
  getAccountLabel?: (accountId: number) => Promise<{ id: number; name: string } | null>
  getWebSearchGlobalEnabled?: () => Promise<boolean>
  extractError?: (error: unknown, fallback: string) => string
  hiddenColumnsStorageKey?: string
  allowCompositeGroups?: boolean
  allowPlatformFeatureToggles?: boolean
  allowAccountStatsRules?: boolean
  handleRouteDeepLink?: boolean
  capabilities?: {
    billingDiagnostics?: boolean
  }
}

export function createAdminChannelsAdapter(): ChannelsAdapter {
  return {
    listChannels: (page, pageSize, filters, options) =>
      adminAPI.channels.list(page, pageSize, filters, options),
    getChannelById: (id) => adminAPI.channels.getById(id),
    createChannel: (req) => adminAPI.channels.create(req),
    updateChannel: (id, req) => adminAPI.channels.update(id, req),
    duplicateChannel: (id, req) => adminAPI.channels.duplicate(id, req),
    deleteChannel: (id) => adminAPI.channels.remove(id),
    getModelDefaultPricing: (model) => adminAPI.channels.getModelDefaultPricing(model),
    syncPricingModels: (platform) => adminAPI.channels.syncPricingModels(platform),
    syncUpstreamTimePricing: (req) => adminAPI.channels.syncUpstreamTimePricing(req),
    getDomesticPricingBatch: (req) => adminAPI.channels.getDomesticPricingBatch(req),
    previewBillingResolution: (req) => adminAPI.channels.previewBillingResolution(req),
    getPricingIntegrity: (filters) => adminAPI.channels.getPricingIntegrity(filters),
    listGroups: async () => {
      const groups = await adminAPI.groups.getAll()
      return groups.map(g => ({
        id: g.id,
        name: g.name,
        platform: g.platform,
        rate_multiplier: g.rate_multiplier,
        account_count: g.account_count ?? 0,
      }))
    },
    searchAccounts: async (platform, keyword, options) => {
      const res = await adminAPI.accounts.list(1, 20, { platform, search: keyword }, options)
      return res.items.map(a => ({ id: a.id, name: a.name, platform: a.platform }))
    },
    getAccountLabel: async (accountId) => {
      const acc = await adminAPI.accounts.getById(accountId)
      return acc ? { id: acc.id, name: acc.name } : null
    },
    getWebSearchGlobalEnabled: async () => {
      const cfg = await adminAPI.settings.getWebSearchEmulationConfig()
      return cfg?.enabled === true && (cfg?.providers?.length ?? 0) > 0
    },
    hiddenColumnsStorageKey: 'channel-hidden-columns',
    allowCompositeGroups: true,
    allowPlatformFeatureToggles: true,
    allowAccountStatsRules: true,
    handleRouteDeepLink: true,
    capabilities: {
      billingDiagnostics: true,
    },
  }
}
