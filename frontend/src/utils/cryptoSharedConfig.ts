import type {
  CryptoSharedAddressConfig,
  CryptoSharedAmountStep,
  CryptoSharedChainConfig
} from '@/api/admin/crypto'

export interface SharedChainMeta {
  id: string
  label: string
  tokens: readonly string[]
}

// Mirrors backend watchedTokens non-native ERC-20 allowlist (Base only supports USDC).
export const SHARED_SUPPORTED_CHAINS: readonly SharedChainMeta[] = [
  { id: 'bsc', label: 'BSC (BEP20)', tokens: ['USDT', 'USDC'] },
  { id: 'ethereum', label: 'Ethereum (ERC20)', tokens: ['USDT', 'USDC'] },
  { id: 'polygon', label: 'Polygon (PoS)', tokens: ['USDT', 'USDC', 'USDC.e'] },
  { id: 'plasma', label: 'Plasma', tokens: ['USDT', 'USDC'] },
  { id: 'arbitrum', label: 'Arbitrum One', tokens: ['USDT', 'USDC'] },
  { id: 'base', label: 'Base', tokens: ['USDC'] },
  { id: 'xlayer', label: 'X Layer', tokens: ['USDT', 'USDC', 'USDC.e'] }
] as const

export const SHARED_AMOUNT_STEPS: readonly CryptoSharedAmountStep[] = ['0.01', '0.001', '0.0001'] as const

const SHARED_CHAIN_MAP = new Map<string, SharedChainMeta>(
  SHARED_SUPPORTED_CHAINS.map(item => [item.id, item])
)

const EVM_ADDRESS_RE = /^0x[0-9a-fA-F]{40}$/
const EVM_ZERO_ADDRESS_RE = /^0x0{40}$/i

export function isValidNonZeroEvmAddress(address: string): boolean {
  const trimmed = address.trim()
  return EVM_ADDRESS_RE.test(trimmed) && !EVM_ZERO_ADDRESS_RE.test(trimmed)
}

export function sharedChainLabel(chain: string): string {
  return SHARED_CHAIN_MAP.get(chain)?.label ?? chain
}

export function allowedTokensForSharedChain(chain: string): readonly string[] {
  return SHARED_CHAIN_MAP.get(chain)?.tokens ?? ['USDT', 'USDC']
}

export function defaultSharedAddressConfig(): CryptoSharedAddressConfig {
  return {
    enabled: false,
    chains: {},
    min_amount: 10,
    max_amount: 5000,
    order_ttl_minutes: 15,
    amount_step: '0.01',
    max_active_orders_per_user: 1,
    user_cooldown_seconds: 60,
    slot_reuse_cooldown_minutes: 15
  }
}

function clampNumber(raw: unknown, fallback: number, min: number, max: number): number {
  const n = typeof raw === 'number' ? raw : Number(raw)
  if (!Number.isFinite(n)) return fallback
  return Math.min(max, Math.max(min, n))
}

function clampInt(raw: unknown, fallback: number, min: number, max: number): number {
  const n = typeof raw === 'number' ? raw : Number(raw)
  if (!Number.isFinite(n)) return fallback
  return Math.min(max, Math.max(min, Math.trunc(n)))
}

function normalizeAmountStep(raw: unknown): CryptoSharedAmountStep {
  if (raw === '0.001' || raw === '0.0001') return raw
  return '0.01'
}

/**
 * Produces a deterministic canonical representation of CryptoSharedAddressConfig
 * so diffing loadedSnapshot vs form state produces zero spurious diffs on legacy
 * backends that omit `shared_address`.
 */
export function normalizeSharedAddressConfig(
  raw?: Partial<CryptoSharedAddressConfig> | null
): CryptoSharedAddressConfig {
  const defaults = defaultSharedAddressConfig()
  if (!raw || typeof raw !== 'object') {
    return defaults
  }

  const normalizedChains: Record<string, CryptoSharedChainConfig> = {}
  const rawChains = raw.chains && typeof raw.chains === 'object' ? raw.chains : {}
  for (const chain of SHARED_SUPPORTED_CHAINS) {
    const entry = rawChains[chain.id]
    if (!entry || typeof entry !== 'object') continue
    const address = typeof entry.receive_address === 'string' ? entry.receive_address.trim().toLowerCase() : ''
    const allowed = new Set(chain.tokens)
    const tokens = Array.isArray(entry.tokens)
      ? [...new Set(entry.tokens.map(String).filter(tk => allowed.has(tk)))]
      : []
    const enabled = entry.enabled === true
    if (!enabled && !address && tokens.length === 0) continue
    normalizedChains[chain.id] = {
      enabled,
      receive_address: address,
      tokens
    }
  }

  const minAmount = clampNumber(raw.min_amount, defaults.min_amount, 0.1, 100000)
  const maxAmount = Math.max(minAmount, clampNumber(raw.max_amount, defaults.max_amount, 0.1, 1000000))

  return {
    enabled: raw.enabled === true,
    chains: normalizedChains,
    min_amount: minAmount,
    max_amount: maxAmount,
    order_ttl_minutes: clampInt(raw.order_ttl_minutes, defaults.order_ttl_minutes, 5, 120),
    amount_step: normalizeAmountStep(raw.amount_step),
    max_active_orders_per_user: clampInt(raw.max_active_orders_per_user, defaults.max_active_orders_per_user, 1, 5),
    user_cooldown_seconds: clampInt(raw.user_cooldown_seconds, defaults.user_cooldown_seconds, 0, 3600),
    slot_reuse_cooldown_minutes: clampInt(raw.slot_reuse_cooldown_minutes, defaults.slot_reuse_cooldown_minutes, 5, 120)
  }
}

export function enabledSharedChains(cfg?: CryptoSharedAddressConfig | null): string[] {
  if (!cfg?.chains) return []
  return SHARED_SUPPORTED_CHAINS
    .map(c => c.id)
    .filter(id => cfg.chains[id]?.enabled === true)
}

export interface SharedConfigValidationIssue {
  key: string
  params?: Record<string, unknown>
}

/**
 * Validates shared-address config before saving. Returns null when valid.
 */
export function validateSharedAddressConfig(
  cfg?: CryptoSharedAddressConfig | null
): SharedConfigValidationIssue | null {
  if (!cfg) return null

  const minAmt = Number(cfg.min_amount)
  const maxAmt = Number(cfg.max_amount)
  if (!Number.isFinite(minAmt) || minAmt < 0.1 || minAmt > 100000) {
    return { key: 'admin.crypto.sharedAddress.validationMinAmount' }
  }
  if (!Number.isFinite(maxAmt) || maxAmt < minAmt || maxAmt > 1000000) {
    return { key: 'admin.crypto.sharedAddress.validationMaxAmount' }
  }

  const ttl = Number(cfg.order_ttl_minutes)
  if (!Number.isFinite(ttl) || ttl < 5 || ttl > 120) {
    return { key: 'admin.crypto.sharedAddress.validationTtl' }
  }

  const maxActive = Number(cfg.max_active_orders_per_user)
  if (!Number.isFinite(maxActive) || maxActive < 1 || maxActive > 5) {
    return { key: 'admin.crypto.sharedAddress.validationMaxActive' }
  }

  const userCooldown = Number(cfg.user_cooldown_seconds)
  if (!Number.isFinite(userCooldown) || userCooldown < 0 || userCooldown > 3600) {
    return { key: 'admin.crypto.sharedAddress.validationUserCooldown' }
  }

  const slotCooldown = Number(cfg.slot_reuse_cooldown_minutes)
  if (!Number.isFinite(slotCooldown) || slotCooldown < 5 || slotCooldown > 120) {
    return { key: 'admin.crypto.sharedAddress.validationSlotCooldown' }
  }

  const activeChains: string[] = []
  for (const chain of SHARED_SUPPORTED_CHAINS) {
    const entry = cfg.chains?.[chain.id]
    if (!entry) continue
    const addr = (entry.receive_address ?? '').trim()
    if (addr && !isValidNonZeroEvmAddress(addr)) {
      return { key: 'admin.crypto.sharedAddress.validationAddressInvalid', params: { chain: chain.label } }
    }
    if (entry.enabled) {
      activeChains.push(chain.id)
      if (!isValidNonZeroEvmAddress(addr)) {
        return { key: 'admin.crypto.sharedAddress.validationAddressRequired', params: { chain: chain.label } }
      }
      const allowed = new Set(chain.tokens)
      const validTokens = (entry.tokens ?? []).filter(tk => allowed.has(tk))
      if (validTokens.length === 0) {
        return { key: 'admin.crypto.sharedAddress.validationTokensRequired', params: { chain: chain.label } }
      }
    }
  }

  if (cfg.enabled && activeChains.length === 0) {
    return { key: 'admin.crypto.sharedAddress.validationNoEnabledChain' }
  }

  return null
}
