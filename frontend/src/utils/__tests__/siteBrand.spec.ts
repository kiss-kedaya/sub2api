import { describe, expect, it } from 'vitest'
import {
  extractHostname,
  resolveEffectiveApiBaseUrl,
  resolveSiteDisplayName,
  resolveSiteEnvKeyName,
  resolveSiteProviderSlug,
  sanitizeSingleLineComment,
} from '@/utils/siteBrand'

describe('siteBrand helpers', () => {
  it('extracts hostnames cleanly and rejects malformed or control-char inputs', () => {
    expect(extractHostname('https://ai.partner.test/v1')).toBe('ai.partner.test')
    expect(extractHostname('http://sub.partner.test:8443/path')).toBe('sub.partner.test')
    expect(extractHostname('partner.test')).toBe('partner.test')
    expect(extractHostname('  Partner.Test  ')).toBe('partner.test')
    expect(extractHostname('')).toBe('')
    expect(extractHostname('javascript:alert(1)')).toBe('')
    expect(extractHostname('bad\nhost.test')).toBe('')
    expect(extractHostname('bad\\host.test')).toBe('')
  })

  it('never falls back to Sub2API on subsites and uses neutral defaults', () => {
    expect(resolveSiteDisplayName('')).toBe('AI API Gateway')
    expect(resolveSiteDisplayName('Main Relay')).toBe('Main Relay')

    expect(
      resolveSiteDisplayName('Partner AI', {
        isSubsite: true,
        subsiteDomain: 'ai.partner.test',
      }),
    ).toBe('Partner AI')

    expect(
      resolveSiteDisplayName('', {
        isSubsite: true,
        subsiteDomain: 'ai.partner.test',
      }),
    ).toBe('ai.partner.test')

    // Even if a stale or fallback "Sub2API" / "sub2api" arrives on a subsite, use the subsite host.
    expect(
      resolveSiteDisplayName('Sub2API', {
        isSubsite: true,
        subsiteDomain: 'ai.partner.test',
      }),
    ).toBe('ai.partner.test')

    expect(
      resolveSiteDisplayName('sub2api', {
        isSubsite: true,
        fallbackOrigin: 'https://relay.partner.test/v1',
      }),
    ).toBe('relay.partner.test')
  })

  it('derives TOML/env-safe provider slugs without leaking sub2api on subsites', () => {
    expect(resolveSiteProviderSlug('Sub2API')).toBe('sub2api')
    expect(resolveSiteProviderSlug('AI API Gateway')).toBe('gateway')
    expect(resolveSiteProviderSlug('')).toBe('gateway')
    expect(resolveSiteProviderSlug('Partner AI', { isSubsite: true })).toBe('partner_ai')
    expect(resolveSiteProviderSlug('123 Cloud', { isSubsite: true })).toBe('p_123_cloud')
    expect(
      resolveSiteProviderSlug('星云智算', {
        isSubsite: true,
        fallbackOrigin: 'https://cloud.xingyun.test',
      }),
    ).toBe('cloud_xingyun_test')
    expect(
      resolveSiteProviderSlug('星云智算', {
        isSubsite: true,
        fallbackOrigin: 'http://127.0.0.1:4317',
      }),
    ).toBe('gateway')
    expect(resolveSiteProviderSlug('Sub2API Mirror', { isSubsite: true })).toBe('gateway')
    expect(
      resolveSiteProviderSlug('', {
        fallbackOrigin: 'https://api.partner.test',
        defaultSlug: 'gateway',
      }),
    ).toBe('api_partner_test')
  })

  it('derives valid uppercase environment variable keys', () => {
    expect(resolveSiteEnvKeyName('sub2api')).toBe('SUB2API_API_KEY')
    expect(resolveSiteEnvKeyName('partner_ai')).toBe('PARTNER_AI_API_KEY')
    expect(resolveSiteEnvKeyName('123foo')).toBe('P_123FOO_API_KEY')
    expect(resolveSiteEnvKeyName('')).toBe('GATEWAY_API_KEY')
  })

  it('anchors subsite API base URLs to the subsite domain and blocks cross-host main-site URLs', () => {
    expect(resolveEffectiveApiBaseUrl('https://api.main.test/v1', { isSubsite: false })).toBe(
      'https://api.main.test/v1',
    )
    expect(
      resolveEffectiveApiBaseUrl('https://partner.example.test', {
        isSubsite: true,
        subsiteDomain: 'partner.example.test',
      }),
    ).toBe('https://partner.example.test')
    expect(
      resolveEffectiveApiBaseUrl('', {
        isSubsite: true,
        subsiteDomain: 'partner.example.test',
      }),
    ).toBe('https://partner.example.test')
    // Cross-host main-site URL must be blocked when on a subsite
    expect(
      resolveEffectiveApiBaseUrl('https://api.main-platform.test/v1', {
        isSubsite: true,
        subsiteDomain: 'partner.example.test',
      }),
    ).toBe('https://partner.example.test')
    // Dual-axis: on main host (isHostSubsite: false), configured API subdomain must be preserved
    // even when a tenant-isolated user logs in (never silently truncated to window.location.origin).
    expect(
      resolveEffectiveApiBaseUrl('https://api.main-platform.test', {
        isHostSubsite: false,
        isSubsite: true,
        subsiteDomain: '',
      }),
    ).toBe('https://api.main-platform.test')
    // Dedicated subsite host (isHostSubsite: true) remains strictly locked to subsite domain.
    expect(
      resolveEffectiveApiBaseUrl('https://api.main-platform.test', {
        isHostSubsite: true,
        subsiteDomain: 'partner.example.test',
      }),
    ).toBe('https://partner.example.test')
  })

  it('sanitizes multiline comments to a single line', () => {
    expect(sanitizeSingleLineComment('Partner\nmodel_provider = "evil"\r\nAI')).toBe(
      'Partner model_provider = "evil" AI',
    )
  })
})
