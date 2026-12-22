import { describe, expect, it } from 'vitest'
import type { AccountListItem } from '@/types'
import {
  UPSTREAM_DEFAULT_GROUP_KEY,
  accountMatchesUpstreamUrlSearch,
  buildUpstreamHostSummariesFromAccounts,
  groupAccountsByUpstream,
  matchesUpstreamHostOptionQuery,
  normalizeUpstreamHostFilterInput,
  normalizeUpstreamHostFromUrl,
  resolveAccountUpstreamGroup
} from '../accountUpstreamGroup'

const makeAccount = (overrides: Partial<AccountListItem>): AccountListItem => ({
  id: 1,
  name: 'acc',
  platform: 'openai',
  type: 'apikey',
  status: 'active',
  schedulable: true,
  concurrency: 1,
  priority: 1,
  created_at: '2026-12-01T00:00:00Z',
  updated_at: '2026-12-01T00:00:00Z',
  ...overrides
} as AccountListItem)

describe('accountUpstreamGroup', () => {
  it('normalizes URLs to canonical host and strips default ports and trailing dots', () => {
    expect(normalizeUpstreamHostFromUrl('https://API.Relay.Example.COM:443/v1/chat/completions')).toEqual({
      host: 'api.relay.example.com',
      origin: 'https://api.relay.example.com'
    })
    expect(normalizeUpstreamHostFromUrl('http://relay.example.com:80/v1')).toEqual({
      host: 'relay.example.com',
      origin: 'http://relay.example.com'
    })
    expect(normalizeUpstreamHostFromUrl('https://relay.example.com.:8443/openai/v1')).toEqual({
      host: 'relay.example.com:8443',
      origin: 'https://relay.example.com:8443'
    })
    expect(normalizeUpstreamHostFromUrl('javascript:alert(1)')).toBeNull()
    expect(normalizeUpstreamHostFromUrl('')).toBeNull()
  })

  it('resolves base_url, api_base_urls, upstream_billing_site, and default bucket in order', () => {
    expect(resolveAccountUpstreamGroup(makeAccount({
      credentials: { base_url: 'https://relay-a.example.com/v1' }
    }))).toEqual({
      key: 'relay-a.example.com',
      host: 'relay-a.example.com',
      origin: 'https://relay-a.example.com',
      isDefault: false
    })

    expect(resolveAccountUpstreamGroup(makeAccount({
      credentials: { api_base_urls: { chat_completions: 'https://cn.relay.example.com/v1' } }
    }))).toEqual({
      key: 'cn.relay.example.com',
      host: 'cn.relay.example.com',
      origin: 'https://cn.relay.example.com',
      isDefault: false
    })

    expect(resolveAccountUpstreamGroup(makeAccount({
      extra: { upstream_billing_site: 'https://site-extra.example.com' }
    }))).toEqual({
      key: 'site-extra.example.com',
      host: 'site-extra.example.com',
      origin: 'https://site-extra.example.com',
      isDefault: false
    })

    expect(resolveAccountUpstreamGroup(makeAccount({
      type: 'oauth',
      credentials: {}
    }))).toEqual({
      key: UPSTREAM_DEFAULT_GROUP_KEY,
      host: '',
      origin: '',
      isDefault: true
    })
  })

  it('groups accounts by host, counts health/issues, and places default bucket last', () => {
    const nowMs = Date.parse('2026-12-06T12:00:00Z')
    const groups = groupAccountsByUpstream([
      makeAccount({ id: 1, type: 'oauth', status: 'active', schedulable: true }),
      makeAccount({
        id: 2,
        platform: 'openai',
        credentials: { base_url: 'https://beta.example.com/v1' },
        extra: { upstream_billing_probe: { upstream_kind: 'newapi' } }
      }),
      makeAccount({
        id: 3,
        platform: 'openai',
        credentials: { base_url: 'https://ALPHA.example.com:443/v1' },
        extra: { upstream_billing_probe: { upstream_kind: 'sub2api' } }
      }),
      makeAccount({
        id: 4,
        platform: 'anthropic',
        status: 'error',
        credentials: { base_url: 'https://alpha.example.com/anthropic' },
        extra: { upstream_billing_probe: { upstream_kind: 'sub2api' } }
      }),
      makeAccount({
        id: 5,
        platform: 'gemini',
        rate_limit_reset_at: '2026-12-06T13:00:00Z',
        credentials: { base_url: 'https://alpha.example.com' },
        extra: { upstream_billing_probe: { upstream_kind: 'sub2api' } }
      })
    ], nowMs)

    expect(groups.map(g => g.key)).toEqual([
      'alpha.example.com',
      'beta.example.com',
      UPSTREAM_DEFAULT_GROUP_KEY
    ])

    expect(groups[0]).toMatchObject({
      host: 'alpha.example.com',
      activeCount: 1,
      issueCount: 2,
      platforms: ['openai', 'anthropic', 'gemini'],
      upstreamKind: 'sub2api'
    })
    expect(groups[0].accounts.map(a => a.id)).toEqual([3, 4, 5])
    expect(groups[1]).toMatchObject({
      host: 'beta.example.com',
      activeCount: 1,
      issueCount: 0,
      upstreamKind: 'newapi'
    })
    expect(groups[2]).toMatchObject({
      isDefault: true,
      activeCount: 1,
      issueCount: 0
    })
  })

  it('matches allowlisted upstream URL fields case-insensitively and ignores secrets', () => {
    const cases: Array<[Partial<AccountListItem>, string]> = [
      [{ credentials: { base_url: 'https://Relay-Base.Example.com/v1' } }, 'relay-base.example'],
      [{ credentials: { custom_base_url: 'https://Cred-Custom.Example.com/v1' } }, 'cred-custom.example'],
      [{ credentials: { api_base_urls: { chat_completions: 'https://CC.Example.com/v1' } } }, 'cc.example.com'],
      [{ credentials: { api_base_urls: { responses: 'https://Resp.Example.com/v1' } } }, 'resp.example.com'],
      [{ credentials: { api_base_urls: { anthropic: 'https://Anth.Example.com/v1' } } }, 'anth.example.com'],
      [{ credentials: { api_base_urls: { gemini: 'https://Gem.Example.com/v1beta' } } }, 'gem.example.com'],
      [{ extra: { custom_base_url: 'https://Extra-Custom.Example.com/v1' } }, 'extra-custom.example'],
      [{ extra: { upstream_billing_site: 'https://Billing-Site.Example.com' } }, 'billing-site.example']
    ]

    for (const [overrides, query] of cases) {
      expect(accountMatchesUpstreamUrlSearch(makeAccount(overrides), `  ${query.toUpperCase()}  `)).toBe(true)
    }

    const secretAccount = makeAccount({
      notes: 'secret-note-token',
      credentials: {
        base_url: 'https://public-relay.example.com/v1',
        api_key: 'fake-key-value-12345',
        access_token: 'fake-access-value',
        refresh_token: 'fake-refresh-value',
        session_key: 'fake-session-value',
        secret: 'fake-secret-value',
        password: 'fake-password-value'
      }
    })
    for (const needle of [
      'fake-key-value',
      'fake-access-value',
      'fake-refresh-value',
      'fake-session-value',
      'fake-secret-value',
      'fake-password-value',
      'secret-note-token',
      '   '
    ]) {
      expect(accountMatchesUpstreamUrlSearch(secretAccount, needle)).toBe(false)
    }
  })

  it('builds sorted upstream host summaries and normalizes filter input / URL queries', () => {
    const summaries = buildUpstreamHostSummariesFromAccounts([
      makeAccount({ id: 1, type: 'oauth', credentials: {} }),
      makeAccount({ id: 2, credentials: { base_url: 'https://relay-b.example.com:8443/v1' } }),
      makeAccount({ id: 3, credentials: { base_url: 'https://RELAY-A.example.com:443/v1' } }),
      makeAccount({ id: 4, credentials: { base_url: 'https://relay-a.example.com/anthropic' } })
    ])
    expect(summaries).toEqual([
      { key: 'relay-a.example.com', host: 'relay-a.example.com', is_default: false, account_count: 2 },
      { key: 'relay-b.example.com:8443', host: 'relay-b.example.com:8443', is_default: false, account_count: 1 },
      { key: UPSTREAM_DEFAULT_GROUP_KEY, host: '', is_default: true, account_count: 1 }
    ])

    expect(normalizeUpstreamHostFilterInput(' https://RELAY-A.example.com:443/v1 ')).toBe('relay-a.example.com')
    expect(normalizeUpstreamHostFilterInput('relay-b.example.com:8443')).toBe('relay-b.example.com:8443')
    expect(normalizeUpstreamHostFilterInput('__DEFAULT__')).toBe(UPSTREAM_DEFAULT_GROUP_KEY)
    expect(normalizeUpstreamHostFilterInput('invalid host')).toBe('')

    const relayOption = {
      value: 'relay-a.example.com',
      label: 'relay-a.example.com',
      host: 'relay-a.example.com',
      description: 'relay-a.example.com'
    }
    expect(matchesUpstreamHostOptionQuery(relayOption, '')).toBe(true)
    expect(matchesUpstreamHostOptionQuery(relayOption, 'relay-a')).toBe(true)
    expect(matchesUpstreamHostOptionQuery(relayOption, 'https://RELAY-A.example.com:443/v1/chat/completions')).toBe(true)
    expect(matchesUpstreamHostOptionQuery(relayOption, 'https://relay-a')).toBe(true)
    expect(matchesUpstreamHostOptionQuery(relayOption, 'relay-b')).toBe(false)

    const defaultOption = {
      value: UPSTREAM_DEFAULT_GROUP_KEY,
      label: '默认 / 官方上游',
      host: '',
      description: UPSTREAM_DEFAULT_GROUP_KEY
    }
    expect(matchesUpstreamHostOptionQuery(defaultOption, '官方')).toBe(true)
    expect(matchesUpstreamHostOptionQuery(defaultOption, '__default__')).toBe(true)
    expect(matchesUpstreamHostOptionQuery(defaultOption, 'relay-a')).toBe(false)
  })
})
