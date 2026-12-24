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

/** True when either a timelocked treasury rotation or UUPS upgrade is queued on-chain. */
export function hasPendingTimelock(
  item: Pick<EVMForwarderChainStatus, 'pending_treasury' | 'pending_implementation'>
): boolean {
  return Boolean(
    normalizeNonZeroEvmAddress(item.pending_treasury) ||
      normalizeNonZeroEvmAddress(item.pending_implementation)
  )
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
