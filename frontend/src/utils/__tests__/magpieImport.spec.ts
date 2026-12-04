import { describe, expect, it } from 'vitest'
import {
  buildMagpieAppDeeplink,
  buildMagpieImportParams,
  buildMagpieWebFallbackUrl,
  MAGPIE_DOWNLOAD_URL,
  MAGPIE_WEB_IMPORT_BASE,
  normalizeMagpieSiteRoot,
} from '../magpieImport'

describe('magpieImport', () => {
  it('normalizes trailing /v1 and /v1beta suffixes and strips query/hash/credentials', () => {
    expect(normalizeMagpieSiteRoot('https://relay.example.com/v1/')).toBe('https://relay.example.com')
    expect(normalizeMagpieSiteRoot('https://relay.example.com/v1beta')).toBe('https://relay.example.com')
    expect(normalizeMagpieSiteRoot('https://user:pass@relay.example.com/v1?foo=1#bar')).toBe(
      'https://relay.example.com',
    )
    expect(normalizeMagpieSiteRoot('http://127.0.0.1:4317/v1')).toBe('http://127.0.0.1:4317')
    // Non-local plain HTTP is rejected per Magpie spec.
    expect(normalizeMagpieSiteRoot('http://public.example.com/v1')).toBe('')
  })

  it('builds official magpie://import? and https://usemagpie.ai/import# links with all native protocol endpoints', () => {
    const appLink = buildMagpieAppDeeplink({
      baseUrl: 'https://api.partner.test/v1',
      providerName: 'Partner Gateway',
      apiKey: 'test-key-must-not-leak',
      models: ['claude-sonnet-4-6', 'gpt-5.6-sol', 'claude-sonnet-4-6'],
      iconUrl: '/logo.svg',
      isSubsite: true,
    })

    expect(appLink.startsWith('magpie://import?')).toBe(true)
    const parsed = new URLSearchParams(appLink.slice('magpie://import?'.length))
    expect(parsed.get('name')).toBe('Partner Gateway')
    expect(parsed.get('id')).toBe('partner-gateway')
    expect(parsed.get('chat')).toBe('https://api.partner.test/v1')
    expect(parsed.get('responses')).toBe('https://api.partner.test/v1')
    expect(parsed.get('anthropic')).toBe('https://api.partner.test')
    expect(parsed.get('gemini')).toBe('https://api.partner.test/v1beta')
    expect(parsed.get('key')).toBe('test-key-must-not-leak')
    expect(parsed.get('models')).toBe('claude-sonnet-4-6,gpt-5.6-sol')
    expect(parsed.get('website')).toBe('https://api.partner.test')
    expect(parsed.get('keys')).toBe('https://api.partner.test/keys')
    expect(parsed.get('icon')).toBe('https://api.partner.test/logo.svg')

    const webLink = buildMagpieWebFallbackUrl({
      baseUrl: 'https://api.partner.test/v1',
      providerName: 'Partner Gateway',
      apiKey: 'test-key-must-not-leak',
    })
    expect(webLink.startsWith(`${MAGPIE_WEB_IMPORT_BASE}#`)).toBe(true)
    expect(webLink).not.toContain('?')
    expect(MAGPIE_DOWNLOAD_URL).toBe('https://usemagpie.ai/#get')
  })

  it('omits key, models, website, keys and icon cleanly on loopback preview origins', () => {
    const params = buildMagpieImportParams({
      baseUrl: 'http://127.0.0.1:4317',
      providerName: 'Local Preview',
      iconUrl: '/logo.svg',
    })
    expect(params).not.toBeNull()
    expect(params!.get('chat')).toBe('http://127.0.0.1:4317/v1')
    expect(params!.get('responses')).toBe('http://127.0.0.1:4317/v1')
    expect(params!.get('anthropic')).toBe('http://127.0.0.1:4317')
    expect(params!.get('gemini')).toBe('http://127.0.0.1:4317/v1beta')
    expect(params!.has('key')).toBe(false)
    expect(params!.has('models')).toBe(false)
    expect(params!.has('website')).toBe(false)
    expect(params!.has('keys')).toBe(false)
    expect(params!.has('icon')).toBe(false)
  })

  it('caps provider name at 80 characters and falls back to hostname when name is blank', () => {
    const longName = 'A'.repeat(120)
    const params = buildMagpieImportParams({
      baseUrl: 'https://relay.example.test',
      providerName: longName,
    })
    expect(params!.get('name')).toHaveLength(80)

    const fallback = buildMagpieImportParams({
      baseUrl: 'https://relay.example.test',
      providerName: '   ',
      isSubsite: true,
    })
    expect(fallback!.get('name')).toBe('relay.example.test')
    expect(fallback!.get('name')).not.toMatch(/sub2api|kedaya/i)
  })
})
