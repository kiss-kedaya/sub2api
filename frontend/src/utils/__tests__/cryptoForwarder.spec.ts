import { describe, expect, it } from 'vitest'
import {
  TIMELOCK_TICK_FAST_MS,
  TIMELOCK_TICK_NORMAL_MS,
  activeTimelockTimestamps,
  effectiveHubVersion,
  formatGovernanceDelay,
  formatTimelockCountdown,
  formatTimelockTimestamp,
  hasPendingTimelock,
  hasStructuredPendingTimelock,
  isPendingGovernanceDelayZero,
  normalizeNonZeroEvmAddress,
  resolveTimelockTickIntervalMs,
  shortEvmAddress
} from '../cryptoForwarder'
import type { EVMForwarderChainStatus } from '@/api/admin/crypto'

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

  it('detects all 4 pending timelock queues and raw timelock_warning fallback while ignoring zero addresses', () => {
    expect(hasPendingTimelock({})).toBe(false)
    expect(
      hasPendingTimelock({
        pending_treasury: ZERO_ADDR,
        pending_implementation: ZERO_ADDR,
        governance_delay_pending: false,
        pending_owner: ZERO_ADDR,
        timelock_warning: '   '
      })
    ).toBe(false)
    expect(hasPendingTimelock({ pending_treasury: VALID_ADDR })).toBe(true)
    expect(hasPendingTimelock({ pending_implementation: VALID_ADDR })).toBe(true)
    expect(hasPendingTimelock({ governance_delay_pending: true })).toBe(true)
    expect(hasPendingTimelock({ pending_owner: VALID_ADDR })).toBe(true)
    expect(hasPendingTimelock({ timelock_warning: 'unknown future queue active' })).toBe(true)

    expect(hasStructuredPendingTimelock({ timelock_warning: 'fallback only' })).toBe(false)
    expect(hasStructuredPendingTimelock({ pending_owner: VALID_ADDR })).toBe(true)
    expect(hasStructuredPendingTimelock({ governance_delay_pending: true })).toBe(true)
  })

  it('flags critical governance-delay reduction to 0s accurately', () => {
    expect(isPendingGovernanceDelayZero({ governance_delay_pending: false, pending_governance_delay_seconds: 0 })).toBe(false)
    expect(isPendingGovernanceDelayZero({ governance_delay_pending: true, pending_governance_delay_seconds: 0 })).toBe(true)
    expect(isPendingGovernanceDelayZero({ governance_delay_pending: true })).toBe(true)
    expect(isPendingGovernanceDelayZero({ governance_delay_pending: true, pending_governance_delay_seconds: 86400 })).toBe(false)
  })

  it('collects active timelock timestamps across all 4 queues and selects 1s vs 30s tick cadence', () => {
    const now = 1_800_000_000
    const baseChain = (over: Partial<EVMForwarderChainStatus> = {}): EVMForwarderChainStatus => ({
      chain: 'bsc',
      hub_address: VALID_ADDR,
      status: 'verified',
      verified: true,
      paused: false,
      operator_authorized: true,
      hub_version: 2,
      ...over
    })

    expect(
      activeTimelockTimestamps({
        pending_treasury: VALID_ADDR,
        treasury_effective_at: now + 100,
        pending_implementation: ZERO_ADDR,
        upgrade_effective_at: now + 200,
        governance_delay_pending: true,
        governance_delay_effective_at: now + 300,
        pending_owner: VALID_ADDR,
        ownership_effective_at: now + 400
      })
    ).toEqual([now + 100, now + 300, now + 400])

    // No pending timelocks -> null (timer stopped)
    expect(resolveTimelockTickIntervalMs([baseChain()], now)).toBeNull()
    // >= 1h remaining -> 30s tick
    expect(
      resolveTimelockTickIntervalMs(
        [baseChain({ pending_treasury: VALID_ADDR, treasury_effective_at: now + 3600 })],
        now
      )
    ).toBe(TIMELOCK_TICK_NORMAL_MS)
    // < 1h remaining -> 1s tick
    expect(
      resolveTimelockTickIntervalMs(
        [baseChain({ governance_delay_pending: true, governance_delay_effective_at: now + 3599 })],
        now
      )
    ).toBe(TIMELOCK_TICK_FAST_MS)
    expect(
      resolveTimelockTickIntervalMs(
        [
          baseChain({ pending_treasury: VALID_ADDR, treasury_effective_at: now + 172800 }),
          baseChain({ chain: 'ethereum', pending_owner: VALID_ADDR, ownership_effective_at: now + 45 })
        ],
        now
      )
    ).toBe(TIMELOCK_TICK_FAST_MS)
    // Already elapsed (executable now) or fallback warning only -> 30s tick
    expect(
      resolveTimelockTickIntervalMs(
        [baseChain({ pending_owner: VALID_ADDR, ownership_effective_at: now - 10 })],
        now
      )
    ).toBe(TIMELOCK_TICK_NORMAL_MS)
    expect(
      resolveTimelockTickIntervalMs([baseChain({ timelock_warning: 'fallback warning' })], now)
    ).toBe(TIMELOCK_TICK_NORMAL_MS)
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
