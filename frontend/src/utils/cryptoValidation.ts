// Shared chain-aware validation and normalization for crypto deposit addresses
// and transaction hashes/signatures. Solana Base58 values are case-sensitive
// and must NEVER be lowercased.

export const EVM_TX_HASH_RE = /^0x[0-9a-fA-F]{64}$/
export const EVM_ZERO_TX_HASH_RE = /^0x0{64}$/i
export const SOLANA_TX_SIG_RE = /^[1-9A-HJ-NP-Za-km-z]{80,96}$/
export const SOLANA_ADDRESS_RE = /^[1-9A-HJ-NP-Za-km-z]{32,44}$/
export const EVM_ADDRESS_RE = /^0x[0-9a-fA-F]{40}$/
export const EVM_ZERO_ADDRESS_RE = /^0x0{40}$/i

const ALL_SOLANA_ZERO_RE = /^1+$/

export function isSolanaChain(chain: string | null | undefined): boolean {
  return String(chain ?? '').trim().toLowerCase() === 'solana'
}

export function isValidSolanaTxSignature(raw: string): boolean {
  const trimmed = raw.trim()
  return SOLANA_TX_SIG_RE.test(trimmed) && !ALL_SOLANA_ZERO_RE.test(trimmed)
}

export function isValidEvmTxHash(raw: string): boolean {
  const trimmed = raw.trim()
  return EVM_TX_HASH_RE.test(trimmed) && !EVM_ZERO_TX_HASH_RE.test(trimmed)
}

/** Validates a user-submitted deposit tx hash/signature according to its chain. */
export function isValidDepositTxHash(chain: string, raw: string): boolean {
  return isSolanaChain(chain) ? isValidSolanaTxSignature(raw) : isValidEvmTxHash(raw)
}

/**
 * Normalizes a deposit tx hash/signature for submission or deduplication:
 * - EVM chains: trimmed and lowercased.
 * - Solana: trimmed ONLY — preserves original Base58 case.
 */
export function normalizeDepositTxHash(chain: string, raw: string): string {
  const trimmed = raw.trim()
  return isSolanaChain(chain) ? trimmed : trimmed.toLowerCase()
}

/** Canonical dedupe key combining normalized chain name and tx hash/signature. */
export function depositTxDedupeKey(chain: string, txHash: string): string {
  const normalizedChain = chain.trim().toLowerCase()
  return `${normalizedChain}:${normalizeDepositTxHash(normalizedChain, txHash)}`
}

export function isValidSolanaAddress(raw: unknown): raw is string {
  if (typeof raw !== 'string') return false
  const trimmed = raw.trim()
  return SOLANA_ADDRESS_RE.test(trimmed) && !ALL_SOLANA_ZERO_RE.test(trimmed)
}

export function isValidEvmAddress(raw: unknown): raw is string {
  if (typeof raw !== 'string') return false
  const trimmed = raw.trim()
  return EVM_ADDRESS_RE.test(trimmed) && !EVM_ZERO_ADDRESS_RE.test(trimmed)
}
