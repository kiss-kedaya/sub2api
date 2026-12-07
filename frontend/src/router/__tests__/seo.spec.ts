import { beforeEach, describe, expect, it } from 'vitest'
import { applyRouteSeoMeta, expandSeoDescription, syncRouteSeo } from '../seo'

describe('router/seo', () => {
  beforeEach(() => {
    document.head.innerHTML = ''
    document.title = ''
  })

  it('expands short endpoint descriptions to substantive >=55-char summaries', () => {
    const expanded = expandSeoDescription('POST /v1/messages', 'Anthropic Messages', 'Acme Gateway')
    expect(expanded.length).toBeGreaterThanOrEqual(55)
    expect(expanded).toContain('POST /v1/messages')
    expect(expanded).toContain('Anthropic Messages')
    expect(expanded).toContain('Acme Gateway')
  })

  it('keeps already-long descriptions intact', () => {
    const longDesc = '提供多模型统一 AI API 网关服务，原生兼容 OpenAI Chat/Responses、Anthropic Messages 与 Gemini 协议，配备完整开发文档与透明计费。'
    expect(expandSeoDescription(longDesc, 'Home', 'Acme Gateway')).toBe(longDesc)
  })

  it('writes canonical, robots, OG, and Twitter tags for public indexable routes', () => {
    syncRouteSeo({ path: '/home', meta: { requiresAuth: false } }, 'Acme Gateway', '', 'Acme Gateway')

    expect(document.head.querySelector('meta[name="robots"]')?.getAttribute('content')).toBe('index, follow')
    expect(document.head.querySelector('link[rel="canonical"]')?.getAttribute('href')).toBe(`${window.location.origin}/`)
    expect(document.head.querySelector('meta[property="og:title"]')?.getAttribute('content')).toBe('Acme Gateway')
    const desc = document.head.querySelector('meta[name="description"]')?.getAttribute('content') ?? ''
    expect(desc.length).toBeGreaterThanOrEqual(55)
  })

  it('sets noindex and clears canonical/OG tags on auth and private routes', () => {
    applyRouteSeoMeta({
      title: 'Public Page',
      description: 'A long enough public page description covering API gateway documentation and multi-model capabilities.',
      canonicalPath: '/model-plaza',
      indexable: true,
      siteName: 'Acme Gateway',
    })
    expect(document.head.querySelector('link[rel="canonical"]')).not.toBeNull()

    syncRouteSeo({ path: '/login', meta: { requiresAuth: false } }, 'Acme Gateway', '', 'Login - Acme Gateway')
    expect(document.head.querySelector('meta[name="robots"]')?.getAttribute('content')).toBe('noindex, nofollow')
    expect(document.head.querySelector('link[rel="canonical"]')).toBeNull()
    expect(document.head.querySelector('meta[property="og:title"]')).toBeNull()
  })
})
