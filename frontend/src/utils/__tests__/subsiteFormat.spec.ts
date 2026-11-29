import { describe, expect, it } from 'vitest'
import type { SubsiteDomain } from '@/api/subsiteAdmin'
import {
  domainWizardStepForState,
  extractSubsiteErrorMessage,
  formatSubsiteDomainCertError,
  localizeSubsiteDomainError,
  normalizeAndValidateSubsiteDomain,
  sanitizeSubsiteLogoUrl,
} from '../subsiteFormat'

const fakeT = (key: string, params?: Record<string, unknown>) =>
  params ? `${key}:${JSON.stringify(params)}` : key

const baseDomain = (overrides: Partial<SubsiteDomain> = {}): SubsiteDomain => ({
  id: 1,
  subsite_id: 101,
  domain: 'partner.example.test',
  verify_token: 'tok-1',
  cert_status: 'pending_dns',
  is_primary: false,
  status: 'pending',
  created_at: '2026-10-01T00:00:00Z',
  updated_at: '2026-10-01T00:00:00Z',
  ...overrides,
})

describe('subsiteFormat helpers', () => {
  describe('localizeSubsiteDomainError & formatSubsiteDomainCertError', () => {
    it.each([
      'dns_not_resolved',
      'disallowed_address',
      'unsafe_redirect',
      'timeout',
      'tls_cert_not_ready',
      'no_tls_cert',
      'connection_failed',
      'probe_failed',
    ])('maps structured cert_error_code %s to i18n key', (code) => {
      expect(localizeSubsiteDomainError(code, undefined, fakeT)).toBe(
        `subsiteAdmin.domains.errors.${code}`,
      )
    })

    it('maps http_status_error with and without status code', () => {
      expect(localizeSubsiteDomainError('http_status_error', 502, fakeT)).toBe(
        'subsiteAdmin.domains.errors.http_status_error_with_code:{"status":502}',
      )
      expect(localizeSubsiteDomainError('http_status_error', undefined, fakeT)).toBe(
        'subsiteAdmin.domains.errors.http_status_error',
      )
    })

    it.each([
      ['Domain does not resolve to any IP address', 'subsiteAdmin.domains.errors.dns_not_resolved'],
      ['Domain DNS is not resolved yet; verify CNAME record propagation and retry', 'subsiteAdmin.domains.errors.dns_not_resolved'],
      ['Domain resolved to a disallowed address or unsafe network', 'subsiteAdmin.domains.errors.disallowed_address'],
      ['Domain resolved to a disallowed address or unsafe redirect', 'subsiteAdmin.domains.errors.disallowed_address'],
      ['HTTPS endpoint returned an unsafe redirect', 'subsiteAdmin.domains.errors.unsafe_redirect'],
      ['HTTPS endpoint returned a disallowed unsafe redirect', 'subsiteAdmin.domains.errors.unsafe_redirect'],
      ['HTTPS probe timed out before response', 'subsiteAdmin.domains.errors.timeout'],
      ['HTTPS request timed out; verify CNAME propagation and edge TLS readiness', 'subsiteAdmin.domains.errors.timeout'],
      ['TLS certificate is not ready yet: x509: certificate signed by unknown authority', 'subsiteAdmin.domains.errors.tls_cert_not_ready'],
      ['HTTPS certificate is not ready or invalid; wait briefly and retry', 'subsiteAdmin.domains.errors.tls_cert_not_ready'],
      ['Server did not present a TLS certificate', 'subsiteAdmin.domains.errors.no_tls_cert'],
      ['HTTPS connection did not present a valid TLS certificate', 'subsiteAdmin.domains.errors.no_tls_cert'],
      ['dial tcp 198.51.100.1:443: connect: connection refused', 'subsiteAdmin.domains.errors.connection_failed'],
      ['HTTPS connection failed; verify CNAME propagation and wait briefly for certificate issuance', 'subsiteAdmin.domains.errors.connection_failed'],
      ['HTTPS endpoint returned status 502', 'subsiteAdmin.domains.errors.http_status_error_with_code:{"status":502}'],
      ['Some unexpected raw English error', 'subsiteAdmin.domains.errors.probe_failed'],
    ])('localizes legacy persisted English DB cert_error %s without leaking raw English', (raw, expected) => {
      expect(localizeSubsiteDomainError(raw, undefined, fakeT)).toBe(expected)
    })

    it('prefers cert_error_code over raw cert_error in formatSubsiteDomainCertError', () => {
      expect(
        formatSubsiteDomainCertError(
          {
            cert_error: 'Raw English fallback text',
            cert_error_code: 'http_status_error',
            cert_error_status: 503,
          },
          fakeT,
        ),
      ).toBe('subsiteAdmin.domains.errors.http_status_error_with_code:{"status":503}')
      expect(formatSubsiteDomainCertError({ cert_error: '' }, fakeT)).toBe('')
    })
  })

  describe('domainWizardStepForState', () => {
    it('maps every domain lifecycle state deterministically', () => {
      expect(domainWizardStepForState(baseDomain({ status: 'disabled', cert_status: 'error' }))).toBe(1)
      expect(domainWizardStepForState(baseDomain({ status: 'pending', cert_status: 'pending_dns' }))).toBe(2)
      expect(domainWizardStepForState(baseDomain({ status: 'dns_verified', cert_status: 'pending_dns' }))).toBe(3)
      // Active + pending_cert without cert_checked_at stays on Step 3 unless CNAME confirmed
      expect(domainWizardStepForState(baseDomain({ status: 'active', cert_status: 'pending_cert', cert_checked_at: null }), false)).toBe(3)
      expect(domainWizardStepForState(baseDomain({ status: 'active', cert_status: 'pending_cert', cert_checked_at: null }), true)).toBe(4)
      // Active + cert error or previously checked advances directly to Step 4
      expect(domainWizardStepForState(baseDomain({ status: 'active', cert_status: 'error', cert_checked_at: null }))).toBe(4)
      expect(domainWizardStepForState(baseDomain({ status: 'active', cert_status: 'pending_cert', cert_checked_at: '2026-10-01T00:00:00Z' }))).toBe(4)
      expect(domainWizardStepForState(baseDomain({ status: 'active', cert_status: 'active' }))).toBe(4)
    })
  })

  describe('sanitizeSubsiteLogoUrl & normalizeAndValidateSubsiteDomain', () => {
    it('allows only strict https:// non-SVG logo URLs and rejects relative paths, double-encoded SVG, and query-param SVG', () => {
      expect(sanitizeSubsiteLogoUrl('https://cdn.example.test/brand/logo.png')).toBe(
        'https://cdn.example.test/brand/logo.png',
      )
      expect(sanitizeSubsiteLogoUrl('/assets/brand.webp')).toBe('')
      expect(sanitizeSubsiteLogoUrl('http://cdn.example.test/logo.png')).toBe('')
      expect(sanitizeSubsiteLogoUrl('https://cdn.example.test/logo.svg')).toBe('')
      expect(sanitizeSubsiteLogoUrl('https://cdn.example.test/logo.svgz')).toBe('')
      expect(sanitizeSubsiteLogoUrl('https://cdn.example.test/logo.%73vg')).toBe('')
      expect(sanitizeSubsiteLogoUrl('https://cdn.example.test/logo.%2573vg')).toBe('')
      expect(sanitizeSubsiteLogoUrl('https://cdn.example.test/image?format=svg')).toBe('')
      expect(sanitizeSubsiteLogoUrl('https://cdn.example.test/image?ext=svg')).toBe('')
      expect(sanitizeSubsiteLogoUrl('https://cdn.example.test/image?type=image/svg+xml')).toBe('')
      expect(sanitizeSubsiteLogoUrl('data:image/svg+xml;base64,PHN2Zz4=')).toBe('')
      expect(sanitizeSubsiteLogoUrl('https://cdn.example.test/logo.png\r\n')).toBe('')
    })

    it('rejects non-canonical IP literals and control characters in domain validation', () => {
      expect(normalizeAndValidateSubsiteDomain('127.1')).toBeNull()
      expect(normalizeAndValidateSubsiteDomain('0177.0.0.1')).toBeNull()
      expect(normalizeAndValidateSubsiteDomain('0x7f.0.0.1')).toBeNull()
      expect(normalizeAndValidateSubsiteDomain('partner.example.test\\evil')).toBeNull()
      expect(normalizeAndValidateSubsiteDomain('Partner.Example.Test.')).toBe('partner.example.test')
    })
  })

  describe('extractSubsiteErrorMessage', () => {
    it('resolves known backend error codes through subsiteAdmin.errors namespace when translator is provided', () => {
      const t = (key: string) =>
        key === 'subsiteAdmin.errors.SUBSITE_DOMAIN_EXISTS' ? '域名已存在（中文）' : key
      expect(
        extractSubsiteErrorMessage(
          { status: 409, reason: 'SUBSITE_DOMAIN_EXISTS', message: 'Domain already exists' },
          'Fallback',
          t,
        ),
      ).toBe('域名已存在（中文）')
    })

    it.each([
      'SUBSITE_DOMAIN_DISABLED_CANNOT_DELETE',
      'SUBSITE_TICKET_CLOSED',
      'SUBSITE_PASSWORD_RESET_COOLDOWN',
      'SUBSITE_SUBSCRIPTION_GROUP_NOT_DISTRIBUTABLE',
    ])('maps new backend security/validation error code %s to subsiteAdmin.errors', (code) => {
      const t = (key: string) => (key === `subsiteAdmin.errors.${code}` ? `localized:${code}` : key)
      expect(
        extractSubsiteErrorMessage({ status: 400, reason: code, message: 'Raw English error' }, 'Fallback', t),
      ).toBe(`localized:${code}`)
    })
  })
})
