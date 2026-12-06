import { describe, expect, it } from 'vitest'
import type { AccountListItem } from '@/types'
import {
  UPSTREAM_DEFAULT_GROUP_KEY,
  groupAccountsByUpstream,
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
})
