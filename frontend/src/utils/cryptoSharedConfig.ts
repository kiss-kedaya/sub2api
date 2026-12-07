import { onUnmounted, ref } from 'vue'
import type {
  CryptoSharedAddressConfig,
  CryptoSharedAmountStep,
  CryptoSharedChainConfig,
  SharedOrderStatus
} from '@/api/admin/crypto'
import { useClipboard } from '@/composables/useClipboard'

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
export const TX_HASH_RE = /^0x[0-9a-fA-F]{64}$/

const SHARED_CHAIN_MAP = new Map<string, SharedChainMeta>(SHARED_SUPPORTED_CHAINS.map(item => [item.id, item]))
const EVM_ADDRESS_RE = /^0x[0-9a-fA-F]{40}$/
const EVM_ZERO_ADDRESS_RE = /^0x0{40}$/i

export const CRYPTO_TABLE_UI = {
  base: 'border-separate border-spacing-0',
  thead: '[&>tr]:bg-elevated/50 [&>tr]:after:content-none',
  tbody: '[&>tr]:last:[&>td]:border-b-0',
  th: 'py-2 first:rounded-l-lg last:rounded-r-lg border-y border-default first:border-l last:border-r',
  td: 'border-b border-default',
  separator: 'h-0'
} as const

export const CRYPTO_STAT_CARD_UI = {
  container: 'min-w-0 gap-y-1.5',
  wrapper: 'min-w-0 items-start',
  body: 'min-w-0 w-full',
  leading: 'icon-orb-primary',
  title: 'font-normal text-muted text-xs uppercase'
} as const

export type SharedStatusBadgeColor = 'success' | 'warning' | 'error' | 'info' | 'neutral'

export interface SharedOrderStatusMeta {
  color: SharedStatusBadgeColor
  adminLabelKey: string
  userLabelKey: string
  userHintKey: string
}

export const SHARED_ORDER_STATUS_META: Record<SharedOrderStatus, SharedOrderStatusMeta> = {
  pending: {
    color: 'warning',
    adminLabelKey: 'admin.crypto.sharedOrders.statusPending',
    userLabelKey: 'deposit.shared.statusPending',
    userHintKey: 'deposit.shared.statusPendingHint'
  },
  confirming: {
    color: 'info',
    adminLabelKey: 'admin.crypto.sharedOrders.statusConfirming',
    userLabelKey: 'deposit.shared.statusConfirming',
    userHintKey: 'deposit.shared.statusConfirmingHint'
  },
  paid: {
    color: 'success',
    adminLabelKey: 'admin.crypto.sharedOrders.statusPaid',
    userLabelKey: 'deposit.shared.statusPaid',
    userHintKey: 'deposit.shared.statusPaidHint'
  },
  expired: {
    color: 'neutral',
    adminLabelKey: 'admin.crypto.sharedOrders.statusExpired',
    userLabelKey: 'deposit.shared.statusExpired',
    userHintKey: 'deposit.shared.statusExpiredHint'
  },
  cancelled: {
    color: 'error',
    adminLabelKey: 'admin.crypto.sharedOrders.statusCancelled',
    userLabelKey: 'deposit.shared.statusCancelled',
    userHintKey: 'deposit.shared.statusCancelledHint'
  }
}

export function sharedOrderStatusMeta(status: string): SharedOrderStatusMeta {
  return (SHARED_ORDER_STATUS_META as Record<string, SharedOrderStatusMeta>)[status] ?? SHARED_ORDER_STATUS_META.expired
}

export function shortHex(value: string, head = 8, tail = 6): string {
  if (!value) return '—'
  return value.length > head + tail + 2 ? `${value.slice(0, head)}…${value.slice(-tail)}` : value
}

const DECIMAL_BALANCE_RE = /^([+-]?)(\d+)(?:\.(\d+))?$/

/**
 * Formats high-precision on-chain balances (e.g. 18-decimal native gas) for
 * compact UI cards using pure string truncation (never rounds up gas readiness
 * and never loses precision via parseFloat):
 *   - |value| >= 1: up to 4 fractional digits, trailing zeros trimmed
 *   - 0 < |value| < 1: up to 6 fractional digits, trailing zeros trimmed
 *   - 0 < |value| < 1e-6: '<0.000001' so non-zero dust never reads as 0
 */
export function formatCryptoBalance(raw?: string | null): string {
  const trimmed = (raw ?? '').trim()
  if (!trimmed) return '—'
  const match = DECIMAL_BALANCE_RE.exec(trimmed)
  if (!match) return trimmed
  const sign = match[1] === '-' ? '-' : ''
  const intPart = match[2].replace(/^0+(?=\d)/, '')
  const fracRaw = (match[3] ?? '').replace(/0+$/, '')
  if (intPart === '0' && !fracRaw) return '0'
  const maxDecimals = intPart === '0' ? 6 : 4
  const truncated = fracRaw.slice(0, maxDecimals).replace(/0+$/, '')
  if (intPart === '0' && !truncated) {
    return sign ? '-<0.000001' : '<0.000001'
  }
  return truncated ? `${sign}${intPart}.${truncated}` : `${sign}${intPart}`
}

export function fmtCryptoTime(value?: string | null): string {
  if (!value) return '—'
  const d = new Date(value)
  return Number.isNaN(d.getTime()) ? '—' : d.toLocaleString()
}

export function useCopyFeedback(durationMs = 1600) {
  const { copyToClipboard } = useClipboard()
  const copiedKey = ref('')
  const copyFailed = ref(false)
  let timer: ReturnType<typeof setTimeout> | null = null

  async function copy(key: string, value: string): Promise<boolean> {
    if (!value) return false
    copyFailed.value = false
    const ok = await copyToClipboard(value)
    if (!ok) {
      copyFailed.value = true
      return false
    }
    copiedKey.value = key
    if (timer) clearTimeout(timer)
    timer = setTimeout(() => {
      if (copiedKey.value === key) copiedKey.value = ''
    }, durationMs)
    return true
  }

  onUnmounted(() => {
    if (timer) clearTimeout(timer)
    timer = null
  })

  return { copiedKey, copyFailed, copy }
}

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

const clampNum = (raw: unknown, fb: number, min: number, max: number) => {
  const n = typeof raw === 'number' ? raw : Number(raw)
  return Number.isFinite(n) ? Math.min(max, Math.max(min, n)) : fb
}

const clampInt = (raw: unknown, fb: number, min: number, max: number) => {
  const n = typeof raw === 'number' ? raw : Number(raw)
  return Number.isFinite(n) ? Math.min(max, Math.max(min, Math.trunc(n))) : fb
}

/** Deterministic canonical representation so untouched legacy configs yield zero diff. */
export function normalizeSharedAddressConfig(
  raw?: Partial<CryptoSharedAddressConfig> | null
): CryptoSharedAddressConfig {
  const d = defaultSharedAddressConfig()
  if (!raw || typeof raw !== 'object') return d

  const chains: Record<string, CryptoSharedChainConfig> = {}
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
    chains[chain.id] = { enabled, receive_address: address, tokens }
  }

  const minAmount = clampNum(raw.min_amount, d.min_amount, 0.1, 100000)
  return {
    enabled: raw.enabled === true,
    chains,
    min_amount: minAmount,
    max_amount: Math.max(minAmount, clampNum(raw.max_amount, d.max_amount, 0.1, 1000000)),
    order_ttl_minutes: clampInt(raw.order_ttl_minutes, d.order_ttl_minutes, 5, 120),
    amount_step: raw.amount_step === '0.001' || raw.amount_step === '0.0001' ? raw.amount_step : '0.01',
    max_active_orders_per_user: clampInt(raw.max_active_orders_per_user, d.max_active_orders_per_user, 1, 5),
    user_cooldown_seconds: clampInt(raw.user_cooldown_seconds, d.user_cooldown_seconds, 0, 3600),
    slot_reuse_cooldown_minutes: clampInt(raw.slot_reuse_cooldown_minutes, d.slot_reuse_cooldown_minutes, 5, 120)
  }
}

export function enabledSharedChains(cfg?: CryptoSharedAddressConfig | null): string[] {
  return cfg?.chains ? SHARED_SUPPORTED_CHAINS.map(c => c.id).filter(id => cfg.chains[id]?.enabled === true) : []
}

export interface SharedConfigValidationIssue {
  key: string
  params?: Record<string, unknown>
}

export function validateSharedAddressConfig(
  cfg?: CryptoSharedAddressConfig | null
): SharedConfigValidationIssue | null {
  if (!cfg) return null
  const checks: Array<[boolean, string]> = [
    [!Number.isFinite(Number(cfg.min_amount)) || Number(cfg.min_amount) < 0.1 || Number(cfg.min_amount) > 100000, 'admin.crypto.sharedAddress.validationMinAmount'],
    [!Number.isFinite(Number(cfg.max_amount)) || Number(cfg.max_amount) < Number(cfg.min_amount) || Number(cfg.max_amount) > 1000000, 'admin.crypto.sharedAddress.validationMaxAmount'],
    [!Number.isFinite(Number(cfg.order_ttl_minutes)) || Number(cfg.order_ttl_minutes) < 5 || Number(cfg.order_ttl_minutes) > 120, 'admin.crypto.sharedAddress.validationTtl'],
    [!Number.isFinite(Number(cfg.max_active_orders_per_user)) || Number(cfg.max_active_orders_per_user) < 1 || Number(cfg.max_active_orders_per_user) > 5, 'admin.crypto.sharedAddress.validationMaxActive'],
    [!Number.isFinite(Number(cfg.user_cooldown_seconds)) || Number(cfg.user_cooldown_seconds) < 0 || Number(cfg.user_cooldown_seconds) > 3600, 'admin.crypto.sharedAddress.validationUserCooldown'],
    [!Number.isFinite(Number(cfg.slot_reuse_cooldown_minutes)) || Number(cfg.slot_reuse_cooldown_minutes) < 5 || Number(cfg.slot_reuse_cooldown_minutes) > 120, 'admin.crypto.sharedAddress.validationSlotCooldown']
  ]
  for (const [invalid, key] of checks) {
    if (invalid) return { key }
  }

  let activeCount = 0
  for (const chain of SHARED_SUPPORTED_CHAINS) {
    const entry = cfg.chains?.[chain.id]
    if (!entry) continue
    const addr = (entry.receive_address ?? '').trim()
    if (addr && !isValidNonZeroEvmAddress(addr)) {
      return { key: 'admin.crypto.sharedAddress.validationAddressInvalid', params: { chain: chain.label } }
    }
    if (entry.enabled) {
      activeCount++
      if (!isValidNonZeroEvmAddress(addr)) {
        return { key: 'admin.crypto.sharedAddress.validationAddressRequired', params: { chain: chain.label } }
      }
      const allowed = new Set(chain.tokens)
      if (!(entry.tokens ?? []).some(tk => allowed.has(tk))) {
        return { key: 'admin.crypto.sharedAddress.validationTokensRequired', params: { chain: chain.label } }
      }
    }
  }
  return cfg.enabled && activeCount === 0
    ? { key: 'admin.crypto.sharedAddress.validationNoEnabledChain' }
    : null
}
