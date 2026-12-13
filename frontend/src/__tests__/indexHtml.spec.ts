import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'

const html = readFileSync(resolve(__dirname, '../../index.html'), 'utf8')

// index.html is served by the Go server with a Content-Security-Policy of `script-src 'self' 'nonce-…'`. The server puts that
// nonce on the one inline script it injects itself (window.__APP_CONFIG__); an inline script written here would be blocked
// in production without any error in development.
describe('index.html', () => {
  it('has no inline classic <script> (the production CSP would block it)', () => {
    const scripts = [...html.matchAll(/<script\b([^>]*)>/gi)].map((m) => m[1])
    expect(scripts.length).toBeGreaterThan(0)
    for (const attrs of scripts) {
      const external = /\bsrc\s*=/.test(attrs)
      const module = /\btype\s*=\s*["']module["']/.test(attrs)
      // a module script with a src is bundled into an external file by Vite; anything else is an inline script
      expect(external && module, `unexpected inline script: <script${attrs}>`).toBe(true)
    }
  })

  it('keeps #app empty and ships no entry boot loading animation', () => {
    const style = /<style>([\s\S]*?)<\/style>/.exec(html)?.[1] ?? ''
    expect(html).toMatch(/<div id="app"[^>]*><\/div>/)
    expect(style).not.toContain('#app:empty::before')
    expect(style).not.toContain('#app:empty::after')
    expect(style).not.toContain('@keyframes boot-in')
    expect(style).not.toContain('@keyframes boot-run')
    expect(style).not.toMatch(/\banimation\s*:/)
  })

  it('keeps the SSR SEO fallback shell hidden for JS clients and readable inside <noscript>', () => {
    const headStyle = /<style>([\s\S]*?)<\/style>/.exec(html)?.[1] ?? ''
    const noscriptBlock = /<noscript>([\s\S]*?)<\/noscript>/.exec(html)?.[1] ?? ''
    expect(headStyle).toContain('.seo-boot-shell')
    expect(headStyle).toContain('clip-path: inset(50%)')
    expect(noscriptBlock).toContain('.seo-boot-shell')
    expect(noscriptBlock).toContain('position: static')
  })

  it('does not hard-code a page background that would fight the theme', () => {
    const style = /<style>([\s\S]*?)<\/style>/.exec(html)?.[1] ?? ''
    // light/dark and the site's default mode are decided by JS after mount; a colour written here would flash the wrong one
    expect(style).not.toMatch(/\b(html|body)\b\s*\{[^}]*background/)
  })
})
