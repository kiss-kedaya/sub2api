import { adminAPI } from '@/api/admin'
import { fetchAntigravityDefaultMappings } from '@/composables/useModelWhitelist'
import {
  DEFAULT_ADMIN_FORM_CAPABILITIES,
  DEFAULT_ADMIN_TABLE_CAPABILITIES,
  type AccountFormAdapter,
  type AccountsAdapter,
} from './accountCapabilities'

export * from './accountCapabilities'

const ADMIN_GLOBAL_FEATURE_CACHE_TTL_MS = 30_000

interface TimedCacheEntry<T> {
  value: T
  expiresAt: number
}

let webSearchCache: TimedCacheEntry<boolean> | null = null
let webSearchInflight: Promise<boolean> | null = null
let quotaNotifyCache: TimedCacheEntry<boolean> | null = null
let quotaNotifyInflight: Promise<boolean> | null = null

export function clearAccountAdminGlobalCache(): void {
  webSearchCache = null
  webSearchInflight = null
  quotaNotifyCache = null
  quotaNotifyInflight = null
}

export function getCachedWebSearchEmulationEnabled(): Promise<boolean> {
  const now = Date.now()
  if (webSearchCache && now < webSearchCache.expiresAt) {
    return Promise.resolve(webSearchCache.value)
  }
  if (webSearchInflight) return webSearchInflight

  const getter = adminAPI.settings?.getWebSearchEmulationConfig
  if (typeof getter !== 'function') {
    return Promise.resolve(false)
  }

  const req = Promise.resolve()
    .then(() => getter())
    .then((cfg) => {
      const enabled = cfg?.enabled === true && (cfg?.providers?.length ?? 0) > 0
      webSearchCache = { value: enabled, expiresAt: Date.now() + ADMIN_GLOBAL_FEATURE_CACHE_TTL_MS }
      return enabled
    })
    .catch(() => false)
    .finally(() => {
      if (webSearchInflight === req) {
        webSearchInflight = null
      }
    })

  webSearchInflight = req
  return req
}

export function getCachedQuotaNotifyGlobalEnabled(): Promise<boolean> {
  const now = Date.now()
  if (quotaNotifyCache && now < quotaNotifyCache.expiresAt) {
    return Promise.resolve(quotaNotifyCache.value)
  }
  if (quotaNotifyInflight) return quotaNotifyInflight

  const getter = adminAPI.settings?.getSettings
  if (typeof getter !== 'function') {
    return Promise.resolve(false)
  }

  const req = Promise.resolve()
    .then(() => getter())
    .then((settings) => {
      const enabled = settings?.account_quota_notify_enabled === true
      quotaNotifyCache = {
        value: enabled,
        expiresAt: Date.now() + ADMIN_GLOBAL_FEATURE_CACHE_TTL_MS,
      }
      return enabled
    })
    .catch(() => false)
    .finally(() => {
      if (quotaNotifyInflight === req) {
        quotaNotifyInflight = null
      }
    })

  quotaNotifyInflight = req
  return req
}

export function createAdminAccountFormAdapter(): AccountFormAdapter {
  return {
    mode: 'admin',
    capabilities: { ...DEFAULT_ADMIN_FORM_CAPABILITIES },
    createAccount: (payload) => adminAPI.accounts.create(payload),
    updateAccount: (id, payload) => adminAPI.accounts.update(id, payload),
    syncUpstreamModels: (accountId) => adminAPI.accounts.syncUpstreamModels(accountId),
    syncUpstreamModelsPreview: (params) => adminAPI.accounts.syncUpstreamModelsPreview(params),
    detectUpstreamRequestIdHeader: (accountId) => adminAPI.accounts.detectUpstreamRequestIdHeader(accountId),
    detectUpstreamRequestIdHeaderPreview: (params) => adminAPI.accounts.detectUpstreamRequestIdHeaderPreview(params),
    getZeroOutputProfile: (accountId, hours) => adminAPI.accounts.getZeroOutputProfile(accountId, hours),
    probeUpstreamBilling: (accountId) => adminAPI.accounts.probeUpstreamBilling(accountId),
    probeOpenAIMultimodal: (accountId) => adminAPI.accounts.probeOpenAIMultimodal(accountId),
    checkMixedChannelRisk: (req) => adminAPI.accounts.checkMixedChannelRisk(req),
    getAntigravityDefaultMappings: () => fetchAntigravityDefaultMappings(),
    listTlsFingerprintProfiles: async () => {
      const profiles = await adminAPI.tlsFingerprintProfiles.list()
      return profiles.map((p) => ({ id: p.id, name: p.name }))
    },
    getWebSearchEmulationEnabled: () => getCachedWebSearchEmulationEnabled(),
    getQuotaNotifyGlobalEnabled: () => getCachedQuotaNotifyGlobalEnabled(),
    revealApiKey: (accountId) => adminAPI.accounts.revealAPIKey(accountId),
    getGrokMediaEligibility: (accountId) => adminAPI.accounts.getGrokMediaEligibility(accountId),
    updateGrokMediaEligibility: (accountId, mode) =>
      adminAPI.accounts.updateGrokMediaEligibility(accountId, mode),
  }
}

export function createAdminAccountsAdapter(): AccountsAdapter {
  return {
    ...createAdminAccountFormAdapter(),
    tableCapabilities: { ...DEFAULT_ADMIN_TABLE_CAPABILITIES },
    listAccounts: (page, pageSize, filters, options) =>
      adminAPI.accounts.list(page, pageSize, filters, options),
    getAccountById: (id) => adminAPI.accounts.getById(id),
    deleteAccount: (id) => adminAPI.accounts.delete(id).then(() => undefined),
    duplicateAccount: (id) => adminAPI.accounts.duplicate(id),
    hiddenColumnsStorageKey: 'account-hidden-columns',
    sortStorageKey: 'account-table-sort',
    upstreamGroupingStorageKey: 'account-group-by-upstream',
  }
}
