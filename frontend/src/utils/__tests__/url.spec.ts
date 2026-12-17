import { describe, expect, it } from 'vitest'
import {
  isForbiddenSvgUrl,
  sanitizeInternalRedirectPath,
  sanitizeOAuthAuthorizeUrl,
  sanitizeRedirectPath,
  sanitizeSubsiteHandoffUrl,
  sanitizeUrl,
  validateSupportContactInput,
} from '../url'

describe('sanitizeRedirectPath', () => {
  it('preserves safe internal relative paths with query parameters', () => {
    expect(sanitizeRedirectPath('/docs?page=agent-setup&agent=opencode')).toBe(
      '/docs?page=agent-setup&agent=opencode',
    )
    expect(sanitizeRedirectPath('/keys')).toBe('/keys')
  })

  it('rejects external URLs, protocol-relative paths, backslashes, and control characters', () => {
    expect(sanitizeRedirectPath('https://evil.example/phish')).toBe('/dashboard')
    expect(sanitizeRedirectPath('//evil.example/phish')).toBe('/dashboard')
    expect(sanitizeRedirectPath('/\\evil.example/phish')).toBe('/dashboard')
    expect(sanitizeRedirectPath('/docs\tevil')).toBe('/dashboard')
    expect(sanitizeRedirectPath('/docs\x00evil')).toBe('/dashboard')
    expect(sanitizeRedirectPath('/docs\revil')).toBe('/dashboard')
    expect(sanitizeRedirectPath('/docs\nevil')).toBe('/dashboard')
    expect(sanitizeRedirectPath('/docs\x7fevil')).toBe('/dashboard')
  })
})

describe('url sanitization helpers', () => {
  it.each([
    '//evil.example/phish',
    '/\\evil.example/phish',
    '/%5c/evil.example/phish',
    '/%255c/evil.example/phish',
    '/dashboard%0d%0aSet-Cookie:a=1',
    '/dashboard%00',
    '/\t/evil.example/phish',
    '/\n/evil.example/phish',
    '/\r/evil.example/phish',
    '/\x00/evil.example/phish',
    'https://evil.example/phish',
    'javascript:alert(1)',
    '/dashboard?next=https://evil.example',
    'dashboard',
  ])('sanitizeInternalRedirectPath rejects unsafe redirect (%s)', (bad) => {
    expect(sanitizeInternalRedirectPath(bad, '/dashboard')).toBe('/dashboard')
  })

  it('validateSupportContactInput applies the 300-char limit to plain text only', () => {
    expect(validateSupportContactInput(`https://support.example.test/${'a'.repeat(320)}`)).toBe(true)
    expect(validateSupportContactInput('a'.repeat(300))).toBe(true)
    expect(validateSupportContactInput('a'.repeat(301))).toBe(false)
    expect(validateSupportContactInput('http://support.example.test')).toBe(false)
    expect(validateSupportContactInput('support@partner.example.test')).toBe(true)
  })

  it('sanitizeInternalRedirectPath preserves valid relative paths', () => {
    expect(sanitizeInternalRedirectPath('/dashboard?tab=keys')).toBe('/dashboard?tab=keys')
    expect(sanitizeInternalRedirectPath(' /purchase?plan_id=7 ', '/purchase')).toBe('/purchase?plan_id=7')
  })

  it('sanitizeInternalRedirectPath handles array and non-string query values without throwing', () => {
    expect(sanitizeInternalRedirectPath(['/settings', '/orders'])).toBe('/settings')
    expect(sanitizeInternalRedirectPath(['', '   ', '/purchase?plan_id=9'])).toBe('/purchase?plan_id=9')
    expect(sanitizeInternalRedirectPath([null, undefined, '/orders'])).toBe('/orders')
    expect(sanitizeInternalRedirectPath(['//evil.example/phish', '/settings'], '/dashboard')).toBe('/dashboard')
    expect(sanitizeInternalRedirectPath(['', '   ', null], '/dashboard')).toBe('/dashboard')
    expect(sanitizeInternalRedirectPath([], '/dashboard')).toBe('/dashboard')
    expect(sanitizeInternalRedirectPath(null, '/dashboard')).toBe('/dashboard')
    expect(sanitizeInternalRedirectPath(undefined, '/dashboard')).toBe('/dashboard')
    expect(sanitizeInternalRedirectPath(123, '/dashboard')).toBe('/dashboard')
    expect(sanitizeInternalRedirectPath(true, '/dashboard')).toBe('/dashboard')
    expect(sanitizeInternalRedirectPath({ path: '/settings' }, '/dashboard')).toBe('/dashboard')
  })

  it.each([
    '//evil.example/logo.png',
    '/\\evil.example/logo.png',
    '/\t/evil.example/logo.png',
    '/\n/evil.example/logo.png',
    '/\r/evil.example/logo.png',
    'javascript:alert(1)',
  ])('sanitizeUrl rejects unsafe relative/scheme URL (%s)', (bad) => {
    expect(sanitizeUrl(bad, { allowRelative: true })).toBe('')
  })

  it('sanitizeUrl accepts safe relative and absolute URLs', () => {
    expect(sanitizeUrl('/assets/logo.png', { allowRelative: true })).toBe('/assets/logo.png')
    expect(sanitizeUrl('https://app.example.com/docs')).toBe('https://app.example.com/docs')
  })

  it('blocks SVG in all encodings/query parameters and rejects non-raster data URLs', () => {
    for (const evil of [
      'data:image/svg+xml;base64,PHN2Zz4=',
      'https://cdn.example.test/icon.svg',
      'https://cdn.example.test/icon.svgz',
      'https://cdn.example.test/icon.svg;v=1',
      'https://cdn.example.test/icon.%73vg',
      'https://cdn.example.test/icon.%2573vg',
      'https://cdn.example.test/icon.%252573vg',
      'https://cdn.example.test/img?format=svg',
      'https://cdn.example.test/img?ext=svg',
      'https://cdn.example.test/img?type=image/svg+xml',
    ]) {
      expect(isForbiddenSvgUrl(evil), evil).toBe(true)
      expect(sanitizeUrl(evil, { allowRelative: true, allowDataUrl: true }), evil).toBe('')
    }

    expect(sanitizeUrl('data:image/png;base64,iVBORw0KGgo=', { allowDataUrl: true })).toBe(
      'data:image/png;base64,iVBORw0KGgo=',
    )
    expect(sanitizeUrl('data:text/html,<script>alert(1)</script>', { allowDataUrl: true })).toBe('')
    expect(sanitizeUrl('\nhttps://cdn.example.test/logo.png', { allowRelative: true })).toBe('')
    expect(sanitizeUrl('https://cdn.example.test/a\\b.png')).toBe('')
  })

  it('requires non-empty expectedDomain in sanitizeSubsiteHandoffUrl and validates OAuth authorize URLs', () => {
    const validHandoff =
      'https://partner.example.test/auth/subsite-callback#ticket=once-123&redirect=%2Fkeys'
    expect(sanitizeSubsiteHandoffUrl(validHandoff)).toBe('')
    expect(sanitizeSubsiteHandoffUrl(validHandoff, '')).toBe('')
    expect(sanitizeSubsiteHandoffUrl(validHandoff, 'partner.example.test')).toBe(validHandoff)
    expect(sanitizeSubsiteHandoffUrl(validHandoff, 'other.example.test')).toBe('')

    expect(sanitizeOAuthAuthorizeUrl('https://accounts.google.com/o/oauth2/v2/auth?state=1')).toBe(
      'https://accounts.google.com/o/oauth2/v2/auth?state=1',
    )
    expect(sanitizeOAuthAuthorizeUrl('javascript:alert(1)')).toBe('')
    expect(sanitizeOAuthAuthorizeUrl('http://evil.example/oauth')).toBe('')
    expect(sanitizeOAuthAuthorizeUrl('https://user:pass@accounts.google.com/auth')).toBe('')
    expect(sanitizeOAuthAuthorizeUrl('http://127.0.0.1:8080/oauth/authorize')).toBe(
      'http://127.0.0.1:8080/oauth/authorize',
    )
  })
})
