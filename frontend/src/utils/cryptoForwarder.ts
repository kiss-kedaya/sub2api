import type { EVMForwarderChainStatus } from '@/api/admin/crypto'
import { isValidEvmAddress } from '@/utils/cryptoValidation'

/** Truncates a 42-char EVM address to `0x123456…abcdef` for dense cards/tables. */
export function shortEvmAddress(address: string | null | undefined): string {
  const trimmed = typeof address === 'string' ? address.trim() : ''
  if (!trimmed) return ''
  return trimmed.length > 16 ? `${trimmed.slice(0, 8)}…${trimmed.slice(-6)}` : trimmed
}

/** Returns a trimmed non-zero 42-char EVM address, or undefined when empty/zero/invalid. */
export function normalizeNonZeroEvmAddress(raw: unknown): string | undefined {
  if (typeof raw !== 'string') return undefined
  const trimmed = raw.trim()
  return isValidEvmAddress(trimmed) ? trimmed : undefined
}

/**
 * Resolves the displayable Hub version for a chain row:
 * - Explicit `hub_version >= 1` from v2-aware backends always wins.
 * - Pre-v2 backends omit `hub_version`; fall back to `1` only when the chain
 *   has a configured Hub that was inspected on-chain (`verified` or `paused`).
 * - Unconfigured or RPC-errored chains without `hub_version` return `null`.
 */
export function effectiveHubVersion(
  item: Pick<EVMForwarderChainStatus, 'hub_version' | 'hub_address' | 'status'>
): number | null {
  if (typeof item.hub_version === 'number' && Number.isFinite(item.hub_version) && item.hub_version >= 1) {
    return Math.trunc(item.hub_version)
  }
  if (item.hub_address && (item.status === 'verified' || item.status === 'paused')) {
    return 1
  }
  return null
}

/** True when the backend provided a non-empty free-text timelock warning string. */
export function hasNonEmptyTimelockWarning(raw: unknown): boolean {
  return typeof raw === 'string' && raw.trim().length > 0
}

/** True when any of the 4 structured Mode 3 v2 timelock governance queues is queued on-chain. */
export function hasStructuredPendingTimelock(
  item: Pick<
    EVMForwarderChainStatus,
    'pending_treasury' | 'pending_implementation' | 'governance_delay_pending' | 'pending_owner'
  >
): boolean {
  return Boolean(
    normalizeNonZeroEvmAddress(item.pending_treasury) ||
      normalizeNonZeroEvmAddress(item.pending_implementation) ||
      item.governance_delay_pending === true ||
      normalizeNonZeroEvmAddress(item.pending_owner)
  )
}

/**
 * True when any of the 4 Mode 3 v2 timelock queues (treasury rotation, UUPS upgrade,
 * governance-delay reduction, or ownership transfer) is queued on-chain OR when the
 * backend emitted a non-empty `timelock_warning` fallback.
 */
export function hasPendingTimelock(
  item: Pick<
    EVMForwarderChainStatus,
    | 'pending_treasury'
    | 'pending_implementation'
    | 'governance_delay_pending'
    | 'pending_owner'
    | 'timelock_warning'
  >
): boolean {
  return hasStructuredPendingTimelock(item) || hasNonEmptyTimelockWarning(item.timelock_warning)
}

/**
 * True when a queued governance-delay change drops the on-chain timelock to 0s
 * (critical escalation: allows instant treasury/upgrade execution once applied).
 */
export function isPendingGovernanceDelayZero(
  item: Pick<EVMForwarderChainStatus, 'governance_delay_pending' | 'pending_governance_delay_seconds'>
): boolean {
  if (item.governance_delay_pending !== true) return false
  return item.pending_governance_delay_seconds === 0 || item.pending_governance_delay_seconds === undefined
}

/** Collects positive effective-at epoch timestamps for all active structured timelock queues on a chain. */
export function activeTimelockTimestamps(
  item: Pick<
    EVMForwarderChainStatus,
    | 'pending_treasury'
    | 'treasury_effective_at'
    | 'pending_implementation'
    | 'upgrade_effective_at'
    | 'governance_delay_pending'
    | 'governance_delay_effective_at'
    | 'pending_owner'
    | 'ownership_effective_at'
  >
): number[] {
  const timestamps: number[] = []
  if (normalizeNonZeroEvmAddress(item.pending_treasury) && typeof item.treasury_effective_at === 'number' && item.treasury_effective_at > 0) {
    timestamps.push(item.treasury_effective_at)
  }
  if (normalizeNonZeroEvmAddress(item.pending_implementation) && typeof item.upgrade_effective_at === 'number' && item.upgrade_effective_at > 0) {
    timestamps.push(item.upgrade_effective_at)
  }
  if (item.governance_delay_pending === true && typeof item.governance_delay_effective_at === 'number' && item.governance_delay_effective_at > 0) {
    timestamps.push(item.governance_delay_effective_at)
  }
  if (normalizeNonZeroEvmAddress(item.pending_owner) && typeof item.ownership_effective_at === 'number' && item.ownership_effective_at > 0) {
    timestamps.push(item.ownership_effective_at)
  }
  return timestamps
}

/**
 * Humanizes a governance delay / remaining countdown in seconds into a compact
 * unit string (`0s`, `45s`, `30m`, `48h`, `48h 30m`, `7d`, `7d 12h`).
 * Keeps durations up to 72 hours expressed in hours so standard 24h / 48h / 72h
 * timelocks read naturally as `24h` / `48h` / `72h`.
 */
export function formatGovernanceDelay(seconds: number | null | undefined): string {
  if (seconds === null || seconds === undefined || !Number.isFinite(seconds) || seconds < 0) {
    return ''
  }
  const total = Math.trunc(seconds)
  if (total === 0) return '0s'
  if (total < 60) return `${total}s`
  if (total < 3600) {
    const minutes = Math.floor(total / 60)
    const secs = total % 60
    return secs === 0 ? `${minutes}m` : `${minutes}m ${secs}s`
  }
  if (total <= 72 * 3600) {
    const hours = Math.floor(total / 3600)
    const minutes = Math.floor((total % 3600) / 60)
    return minutes === 0 ? `${hours}h` : `${hours}h ${minutes}m`
  }
  const days = Math.floor(total / 86400)
  const hours = Math.floor((total % 86400) / 3600)
  return hours === 0 ? `${days}d` : `${days}d ${hours}h`
}

export interface FormattedTimelockTimestamp {
  utc: string
  local: string
  sameWallClock: boolean
}

function pad2(value: number): string {
  return String(value).padStart(2, '0')
}

function formatUtcOffset(offsetMinutesEast: number): string {
  if (offsetMinutesEast === 0) return 'UTC'
  const sign = offsetMinutesEast > 0 ? '+' : '-'
  const abs = Math.abs(offsetMinutesEast)
  const h = Math.floor(abs / 60)
  const m = abs % 60
  return m === 0 ? `UTC${sign}${h}` : `UTC${sign}${h}:${pad2(m)}`
}

/** Formats a Unix epoch-seconds timelock ETA into deterministic UTC and local wall-clock strings. */
export function formatTimelockTimestamp(
  epochSeconds: number | null | undefined
): FormattedTimelockTimestamp | null {
  if (epochSeconds === null || epochSeconds === undefined || !Number.isFinite(epochSeconds) || epochSeconds <= 0) {
    return null
  }
  const date = new Date(Math.trunc(epochSeconds) * 1000)
  if (Number.isNaN(date.getTime())) return null

  const utcWall = `${date.getUTCFullYear()}-${pad2(date.getUTCMonth() + 1)}-${pad2(date.getUTCDate())} ${pad2(date.getUTCHours())}:${pad2(date.getUTCMinutes())}`
  const localWall = `${date.getFullYear()}-${pad2(date.getMonth() + 1)}-${pad2(date.getDate())} ${pad2(date.getHours())}:${pad2(date.getMinutes())}`
  const offsetEast = -date.getTimezoneOffset()
  const sameWallClock = offsetEast === 0 && utcWall === localWall

  return {
    utc: `${utcWall} UTC`,
    local: `${localWall} ${formatUtcOffset(offsetEast)}`,
    sameWallClock
  }
}

export interface TimelockCountdown {
  ready: boolean
  remainingSeconds: number
  text: string
}

/** Computes remaining time until `effectiveAtSec` against `nowSec` (both Unix epoch seconds). */
export function formatTimelockCountdown(
  effectiveAtSec: number | null | undefined,
  nowSec: number
): TimelockCountdown | null {
  if (
    effectiveAtSec === null ||
    effectiveAtSec === undefined ||
    !Number.isFinite(effectiveAtSec) ||
    effectiveAtSec <= 0
  ) {
    return null
  }
  const remaining = Math.trunc(effectiveAtSec) - Math.trunc(nowSec)
  if (remaining <= 0) {
    return { ready: true, remainingSeconds: 0, text: '0s' }
  }
  return {
    ready: false,
    remainingSeconds: remaining,
    text: formatGovernanceDelay(remaining)
  }
}

export const TIMELOCK_TICK_FAST_MS = 1_000
export const TIMELOCK_TICK_NORMAL_MS = 30_000
export const TIMELOCK_FAST_THRESHOLD_SEC = 3_600

/**
 * Resolves the UI countdown tick cadence across chains:
 * - `null` when no timelock or warning is active
 * - `1000ms` when any active timelock has `< 1h` remaining (`0 < remaining < 3600s`)
 * - `30000ms` otherwise
 */
export function resolveTimelockTickIntervalMs(
  chains: readonly EVMForwarderChainStatus[],
  nowSec: number
): number | null {
  let hasAny = false
  for (const item of chains) {
    if (!hasPendingTimelock(item)) continue
    hasAny = true
    for (const effectiveAt of activeTimelockTimestamps(item)) {
      const countdown = formatTimelockCountdown(effectiveAt, nowSec)
      if (countdown && !countdown.ready && countdown.remainingSeconds < TIMELOCK_FAST_THRESHOLD_SEC) {
        return TIMELOCK_TICK_FAST_MS
      }
    }
  }
  return hasAny ? TIMELOCK_TICK_NORMAL_MS : null
}
