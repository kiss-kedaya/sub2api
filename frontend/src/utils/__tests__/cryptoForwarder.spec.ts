import { describe, expect, it } from 'vitest'
import {
  effectiveHubVersion,
  formatGovernanceDelay,
  formatTimelockCountdown,
  formatTimelockTimestamp,
  hasPendingTimelock,
  normalizeNonZeroEvmAddress,
  shortEvmAddress
} from '../cryptoForwarder'

const ZERO_ADDR = `0x${'0'.repeat(40)}`
const VALID_ADDR = '0x1234567890abcdef1234567890abcdef12345678'

describe('cryptoForwarder helpers', () => {
  it('truncates long EVM addresses and ignores empty strings', () => {
    expect(shortEvmAddress(VALID_ADDR)).toBe('0x123456…345678')
    expect(shortEvmAddress('0x1234')).toBe('0x1234')
    expect(shortEvmAddress('')).toBe('')
    expect(shortEvmAddress(null)).toBe('')
  })

  it('normalizes valid non-zero EVM addresses and drops zero/malformed addresses', () => {
    expect(normalizeNonZeroEvmAddress(`  ${VALID_ADDR}  `)).toBe(VALID_ADDR)
    expect(normalizeNonZeroEvmAddress(ZERO_ADDR)).toBeUndefined()
    expect(normalizeNonZeroEvmAddress('0x1234')).toBeUndefined()
    expect(normalizeNonZeroEvmAddress('')).toBeUndefined()
    expect(normalizeNonZeroEvmAddress(null)).toBeUndefined()
  })

  it('resolves effective Hub version across v1, v2+, and pre-v2 legacy backends', () => {
    expect(effectiveHubVersion({ hub_version: 2, hub_address: VALID_ADDR, status: 'verified' })).toBe(2)
    expect(effectiveHubVersion({ hub_version: 3, hub_address: VALID_ADDR, status: 'paused' })).toBe(3)
    expect(effectiveHubVersion({ hub_version: 1, hub_address: VALID_ADDR, status: 'verified' })).toBe(1)
    // Pre-v2 backend omits hub_version on verified/paused chains -> falls back cleanly to v1
    expect(effectiveHubVersion({ hub_address: VALID_ADDR, status: 'verified' })).toBe(1)
    expect(effectiveHubVersion({ hub_address: VALID_ADDR, status: 'paused' })).toBe(1)
    // Never guesses version on unconfigured or rpc_error rows without explicit hub_version
    expect(effectiveHubVersion({ hub_address: '', status: 'unconfigured' })).toBeNull()
    expect(effectiveHubVersion({ hub_address: VALID_ADDR, status: 'rpc_error' })).toBeNull()
  })

  it('detects pending timelock proposals while ignoring zero addresses', () => {
    expect(hasPendingTimelock({})).toBe(false)
    expect(hasPendingTimelock({ pending_treasury: ZERO_ADDR, pending_implementation: ZERO_ADDR })).toBe(false)
    expect(hasPendingTimelock({ pending_treasury: VALID_ADDR })).toBe(true)
    expect(hasPendingTimelock({ pending_implementation: VALID_ADDR })).toBe(true)
  })

  it('humanizes governance delays cleanly including 48h timelock convention', () => {
    expect(formatGovernanceDelay(0)).toBe('0s')
    expect(formatGovernanceDelay(45)).toBe('45s')
    expect(formatGovernanceDelay(1800)).toBe('30m')
    expect(formatGovernanceDelay(1830)).toBe('30m 30s')
    expect(formatGovernanceDelay(3600)).toBe('1h')
    expect(formatGovernanceDelay(86400)).toBe('24h')
    expect(formatGovernanceDelay(172800)).toBe('48h')
    expect(formatGovernanceDelay(174600)).toBe('48h 30m')
    expect(formatGovernanceDelay(259200)).toBe('72h')
    expect(formatGovernanceDelay(604800)).toBe('7d')
    expect(formatGovernanceDelay(648000)).toBe('7d 12h')
    expect(formatGovernanceDelay(-1)).toBe('')
    expect(formatGovernanceDelay(undefined)).toBe('')
  })

  it('formats UTC and local timelock timestamps and rejects zero/invalid inputs', () => {
    const epoch = Math.floor(Date.parse('2026-12-26T20:05:00Z') / 1000)
    const formatted = formatTimelockTimestamp(epoch)
    expect(formatted).not.toBeNull()
    expect(formatted!.utc).toBe('2026-12-26 20:05 UTC')
    expect(formatted!.local).toContain('UTC')

    expect(formatTimelockTimestamp(0)).toBeNull()
    expect(formatTimelockTimestamp(-100)).toBeNull()
    expect(formatTimelockTimestamp(undefined)).toBeNull()
  })

  it('computes timelock countdown remaining vs executable-now boundary', () => {
    const base = 1_800_000_000
    expect(formatTimelockCountdown(base + 172800, base)).toEqual({
      ready: false,
      remainingSeconds: 172800,
      text: '48h'
    })
    expect(formatTimelockCountdown(base + 3660, base)).toEqual({
      ready: false,
      remainingSeconds: 3660,
      text: '1h 1m'
    })
    expect(formatTimelockCountdown(base, base)).toEqual({
      ready: true,
      remainingSeconds: 0,
      text: '0s'
    })
    expect(formatTimelockCountdown(base - 10, base)).toEqual({
      ready: true,
      remainingSeconds: 0,
      text: '0s'
    })
    expect(formatTimelockCountdown(0, base)).toBeNull()
  })
})
