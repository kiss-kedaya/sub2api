import { describe, expect, it } from 'vitest'
import {
  depositTxDedupeKey,
  isSolanaChain,
  isValidDepositTxHash,
  isValidEvmAddress,
  isValidSolanaAddress,
  normalizeDepositTxHash,
} from '../cryptoValidation'

const VALID_EVM_HASH_UPPER = '0x' + 'AB'.repeat(32)
const VALID_EVM_HASH_LOWER = '0x' + 'ab'.repeat(32)
const VALID_SOLANA_SIG = '5xDemoSo1anaTxSigAbCdEfGhJkMnPqRsTuVwXyZ123456789aBcDeFgHjKmNpQrStUvWxYz23456789AbCdEfGh'
const VALID_SOLANA_ADDR = 'So1anaDemoHotWa11etAddr111111111111111111111'
const VALID_EVM_ADDR = '0x1234567890abcdef1234567890ABCDEF12345678'

describe('cryptoValidation', () => {
  it('detects solana chain names case-insensitively', () => {
    expect(isSolanaChain('solana')).toBe(true)
    expect(isSolanaChain('  Solana ')).toBe(true)
    expect(isSolanaChain('bsc')).toBe(false)
    expect(isSolanaChain('')).toBe(false)
    expect(isSolanaChain(undefined)).toBe(false)
  })

  it('validates and lowercases EVM tx hashes while rejecting zero and malformed hashes', () => {
    expect(isValidDepositTxHash('bsc', VALID_EVM_HASH_UPPER)).toBe(true)
    expect(isValidDepositTxHash('ethereum', `  ${VALID_EVM_HASH_UPPER}  `)).toBe(true)
    expect(normalizeDepositTxHash('bsc', `  ${VALID_EVM_HASH_UPPER}  `)).toBe(VALID_EVM_HASH_LOWER)
    expect(depositTxDedupeKey('BSC', VALID_EVM_HASH_UPPER)).toBe(`bsc:${VALID_EVM_HASH_LOWER}`)

    expect(isValidDepositTxHash('bsc', '0x' + '0'.repeat(64))).toBe(false)
    expect(isValidDepositTxHash('bsc', VALID_SOLANA_SIG)).toBe(false)
    expect(isValidDepositTxHash('bsc', '0x1234')).toBe(false)
  })

  it('validates Solana Base58 signatures (80-96 chars) and strictly preserves original case', () => {
    expect(VALID_SOLANA_SIG.length).toBe(88)
    expect(isValidDepositTxHash('solana', VALID_SOLANA_SIG)).toBe(true)
    expect(isValidDepositTxHash('solana', `  ${VALID_SOLANA_SIG}  `)).toBe(true)
    expect(isValidDepositTxHash('solana', 'A'.repeat(80))).toBe(true)
    expect(isValidDepositTxHash('solana', 'B'.repeat(96))).toBe(true)

    // Case MUST be preserved — never lowercased.
    const normalized = normalizeDepositTxHash('solana', `  ${VALID_SOLANA_SIG}  `)
    expect(normalized).toBe(VALID_SOLANA_SIG)
    expect(normalized).not.toBe(VALID_SOLANA_SIG.toLowerCase())
    expect(depositTxDedupeKey('solana', VALID_SOLANA_SIG)).toBe(`solana:${VALID_SOLANA_SIG}`)

    // Reject EVM hashes, short/long lengths, all-1 zero signatures, and forbidden Base58 chars (0, O, I, l).
    expect(isValidDepositTxHash('solana', VALID_EVM_HASH_LOWER)).toBe(false)
    expect(isValidDepositTxHash('solana', 'A'.repeat(79))).toBe(false)
    expect(isValidDepositTxHash('solana', 'A'.repeat(97))).toBe(false)
    expect(isValidDepositTxHash('solana', '1'.repeat(88))).toBe(false)
    for (const forbidden of ['0', 'O', 'I', 'l']) {
      expect(isValidDepositTxHash('solana', forbidden + VALID_SOLANA_SIG.slice(1))).toBe(false)
    }
  })

  it('validates Solana Base58 (32-44 chars) and EVM (0x40 hex) addresses', () => {
    expect(isValidSolanaAddress(VALID_SOLANA_ADDR)).toBe(true)
    expect(isValidSolanaAddress(` ${VALID_SOLANA_ADDR} `)).toBe(true)
    expect(isValidSolanaAddress('A'.repeat(32))).toBe(true)
    expect(isValidSolanaAddress('A'.repeat(44))).toBe(true)
    expect(isValidSolanaAddress('A'.repeat(31))).toBe(false)
    expect(isValidSolanaAddress('A'.repeat(45))).toBe(false)
    expect(isValidSolanaAddress('1'.repeat(44))).toBe(false)
    expect(isValidSolanaAddress(VALID_EVM_ADDR)).toBe(false)
    for (const forbidden of ['0', 'O', 'I', 'l']) {
      expect(isValidSolanaAddress(forbidden + VALID_SOLANA_ADDR.slice(1))).toBe(false)
    }

    expect(isValidEvmAddress(VALID_EVM_ADDR)).toBe(true)
    expect(isValidEvmAddress('0x' + '0'.repeat(40))).toBe(false)
    expect(isValidEvmAddress(VALID_SOLANA_ADDR)).toBe(false)
  })
})
