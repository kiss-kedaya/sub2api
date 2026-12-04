import { describe, expect, it } from 'vitest'
import {
  buildMagpieAppDeeplink,
  buildMagpieImportParams,
  buildMagpieWebFallbackUrl,
  isLocalOrPrivateHost,
  MAGPIE_DOWNLOAD_URL,
  MAGPIE_WEB_IMPORT_BASE,
  normalizeMagpieSiteRoot,
} from '../magpieImport'

describe('magpieImport', () => {
  it('normalizes trailing /v1 and /v1beta suffixes and strips query/hash/credentials', () => {
    expect(normalizeMagpieSiteRoot('https://relay.example.com/v1/')).toBe('https://relay.example.com')
    expect(normalizeMagpieSiteRoot('https://relay.example.com/v1beta')).toBe('https://relay.example.com')
    expect(normalizeMagpieSiteRoot('https://relay.example.com/prefix/v1beta///?tenant=one')).toBe(
      'https://relay.example.com/prefix',
    )
    expect(normalizeMagpieSiteRoot('https://relay.example.com/prefix/')).toBe('https://relay.example.com/prefix')
    expect(normalizeMagpieSiteRoot('https://user:pass@relay.example.com/v1?foo=1#bar')).toBe(
      'https://relay.example.com',
    )
    expect(normalizeMagpieSiteRoot('http://127.0.0.1:4317/v1')).toBe('http://127.0.0.1:4317')
    expect(normalizeMagpieSiteRoot('http://[::1]:4317/v1')).toBe('http://[::1]:4317')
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

  describe('security hardening (SEC-2)', () => {
    it('classifies CGNAT, 0.0.0.0, link-local, IPv6 private/mapped, and non-canonical IPv4 literals as local/private', () => {
      for (const host of [
        '0.0.0.0',
        '100.64.0.1',
        '100.127.255.254',
        '169.254.169.254',
        '::',
        '::1',
        '[::1]',
        'fc00::1',
        'fd12:3456::1',
        'fe80::1',
        '::ffff:127.0.0.1',
        '::ffff:7f00:1',
        '::ffff:169.254.169.254',
        '::ffff:0:127.0.0.1',
        '::ffff:0:169.254.169.254',
        '64:ff9b::127.0.0.1',
        '64:ff9b::169.254.169.254',
        '64:ff9b:1::1',
        '2130706433',
        '0x7f000001',
        '0177.0.0.1',
        '127.1',
      ]) {
        expect(isLocalOrPrivateHost(host), host).toBe(true)
      }
      expect(isLocalOrPrivateHost('api.example.com')).toBe(false)
      expect(isLocalOrPrivateHost('8.8.8.8')).toBe(false)
    })

    it('rejects control chars, backslashes, non-canonical IPv4, and metadata/unspecified hosts in normalizeMagpieSiteRoot', () => {
      for (const bad of [
        'https://relay.example.com/v1\r\n',
        'https://relay.example.com\\evil',
        'http://2130706433/v1',
        'https://0x7f000001/v1',
        'http://0177.0.0.1/v1',
        'http://127.1/v1',
        'http://169.254.169.254/v1',
        'https://169.254.169.254/v1',
        'http://0.0.0.0:4317/v1',
        'http://[::]:4317/v1',
        'http://[fe80::1]/v1',
        'https:///2130706433/v1',
        'https:///0x08080808/v1',
        'http:///127.0.0.1/v1',
      ]) {
        expect(normalizeMagpieSiteRoot(bad), bad).toBe('')
        expect(
          buildMagpieImportParams({
            baseUrl: bad,
            providerName: 'Demo',
          }),
          bad,
        ).toBeNull()
      }
    })

    it('omits website/keys/icon for CGNAT and IPv6 ULA origins and drops unsafe iconUrl credentials/control-chars/private hosts', () => {
      const cgnat = buildMagpieImportParams({
        baseUrl: 'https://100.64.0.10',
        providerName: 'CGNAT Relay',
        iconUrl: '/logo.svg',
      })
      expect(cgnat).not.toBeNull()
      expect(cgnat!.has('website')).toBe(false)
      expect(cgnat!.has('keys')).toBe(false)
      expect(cgnat!.has('icon')).toBe(false)

      const ula = buildMagpieImportParams({
        baseUrl: 'https://[fd00::1]',
        providerName: 'ULA Relay',
        iconUrl: '/logo.svg',
      })
      expect(ula).not.toBeNull()
      expect(ula!.has('website')).toBe(false)
      expect(ula!.has('icon')).toBe(false)

      for (const badIcon of [
        '//evil.example.com/logo.png',
        'https://user:pass@cdn.example.com/logo.png',
        'https://cdn.example.com/logo.png\r\n',
        'https://cdn.example.com\\logo.png',
        'https://169.254.169.254/logo.png',
        'https://100.64.0.1/logo.png',
        'https://2130706433/logo.png',
        'https://0xa9fea9fe/logo.png',
        'https://[::ffff:127.0.0.1]/logo.png',
        'https://[::ffff:0:127.0.0.1]/logo.png',
        'https://[64:ff9b::169.254.169.254]/logo.png',
        'https://[64:ff9b:1::1]/logo.png',
        'https://[fe80::1]/logo.png',
        'https://[fc00::1]/logo.png',
        'https:///0x08080808/logo.png',
      ]) {
        const params = buildMagpieImportParams({
          baseUrl: 'https://api.partner.test',
          providerName: 'Partner',
          iconUrl: badIcon,
        })
        expect(params!.has('icon'), badIcon).toBe(false)
      }
    })

    it('rejects control chars or backslashes in apiKey and strips control chars from providerName/providerId', () => {
      expect(
        buildMagpieImportParams({
          baseUrl: 'https://api.partner.test',
          providerName: 'Partner',
          apiKey: 'bad\r\nkey',
        }),
      ).toBeNull()
      expect(
        buildMagpieImportParams({
          baseUrl: 'https://api.partner.test',
          providerName: 'Partner',
          apiKey: 'bad\\key',
        }),
      ).toBeNull()

      const params = buildMagpieImportParams({
        baseUrl: 'https://api.partner.test',
        providerName: 'Partner\r\n\tGateway',
        providerId: 'partner\r\n_slug\\1',
        apiKey: 'test-key-must-not-leak',
      })
      expect(params!.get('name')).toBe('PartnerGateway')
      expect(params!.get('id')).toBe('partner-slug-1')
    })
  })
})
