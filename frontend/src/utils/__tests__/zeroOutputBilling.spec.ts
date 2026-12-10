import { describe, expect, it } from 'vitest'
import {
  DIAG_FLAG,
  MAX_RELAY_KEEPALIVE_EVENTS,
  decodeUsageDiagFlags,
  formatDiagnosticBytes,
  normalizeRelayKeepaliveEvents,
  normalizeUpstreamProgress,
  normalizeVendorFingerprint,
  normalizeZeroOutputClientCancelPolicy,
  normalizeZeroOutputEffectivePolicy,
  parseRelayKeepaliveEventInput,
} from '../zeroOutputBilling'

describe('zeroOutputBilling utilities', () => {
  it('decodes all 9 diag_flags bits accurately', () => {
    const allMask =
      DIAG_FLAG.CLIENT_DISCONNECT |
      DIAG_FLAG.ZERO_OUTPUT_WAIVED |
      DIAG_FLAG.TOKENS_ESTIMATED |
      DIAG_FLAG.HAD_FAILOVER |
      DIAG_FLAG.STREAM_TRUNCATED |
      DIAG_FLAG.CACHE_WARM_GUARDED |
      DIAG_FLAG.UPSTREAM_ACCEPTED |
      DIAG_FLAG.POLICY_REFUSAL |
      DIAG_FLAG.CANCEL_GUARD_TRIGGERED

    const decoded = decodeUsageDiagFlags(allMask)
    expect(decoded.map((item) => item.key)).toEqual([
      'zero_output_waived',
      'client_disconnect',
      'upstream_accepted',
      'cancel_guard_triggered',
      'cache_warm_guarded',
      'policy_refusal',
      'stream_truncated',
      'had_failover',
      'tokens_estimated',
    ])
    expect(decodeUsageDiagFlags(0)).toEqual([])
    expect(decodeUsageDiagFlags(undefined)).toEqual([])
  })

  it('normalizes client cancel policies safely', () => {
    expect(normalizeZeroOutputClientCancelPolicy('')).toBe('')
    expect(normalizeZeroOutputClientCancelPolicy('  WAIVE_ALWAYS ')).toBe('waive_always')
    expect(normalizeZeroOutputClientCancelPolicy('bill_after_accepted')).toBe('bill_after_accepted')
    expect(normalizeZeroOutputClientCancelPolicy('bill_always')).toBe('bill_always')
    expect(normalizeZeroOutputClientCancelPolicy('unknown')).toBe('')

    expect(normalizeZeroOutputEffectivePolicy('unknown')).toBe('bill_after_accepted')
    expect(normalizeZeroOutputEffectivePolicy('waive_always')).toBe('waive_always')
  })

  it('normalizes, deduplicates, and caps relay keepalive events at 20', () => {
    const raw = [
      ' Response.Relay_Ready ',
      'response.relay_ready',
      'CODEX.CLIENT.KEEPALIVE',
      '',
      'a'.repeat(65),
      ...Array.from({ length: 25 }, (_, i) => `custom.event.${i}`),
    ]
    const normalized = normalizeRelayKeepaliveEvents(raw)
    expect(normalized).toHaveLength(MAX_RELAY_KEEPALIVE_EVENTS)
    expect(normalized[0]).toBe('response.relay_ready')
    expect(normalized[1]).toBe('codex.client.keepalive')
    expect(normalized.every((item) => item.length <= 64)).toBe(true)

    expect(parseRelayKeepaliveEventInput('Response.Relay_Ready, codex.client.keepalive；custom.ping')).toEqual([
      'response.relay_ready',
      'codex.client.keepalive',
      'custom.ping',
    ])
  })

  it('normalizes vendor fingerprints, progress enums, and byte formatting', () => {
    expect(normalizeVendorFingerprint('  New-API  ')).toBe('new-api')
    expect(normalizeVendorFingerprint('x'.repeat(40))).toHaveLength(32)
    expect(normalizeUpstreamProgress('ACCEPTED')).toBe('accepted')
    expect(normalizeUpstreamProgress('invalid')).toBe('')
    expect(formatDiagnosticBytes(0)).toBe('0 B')
    expect(formatDiagnosticBytes(512)).toBe('512 B')
    expect(formatDiagnosticBytes(2048)).toBe('2.0 KB')
    expect(formatDiagnosticBytes(1024 * 1024 * 1.5)).toBe('1.50 MB')
  })
})
