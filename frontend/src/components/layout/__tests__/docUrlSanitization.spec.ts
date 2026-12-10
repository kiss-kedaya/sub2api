import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

import { describe, expect, it } from 'vitest'

const dir = dirname(fileURLToPath(import.meta.url))
// Docs moved from the navbar to the sidebar's bottom group.
const sidebarSource = readFileSync(resolve(dir, '../AppSidebar.vue'), 'utf8')
const homeViewSource = readFileSync(resolve(dir, '../../../views/HomeView.vue'), 'utf8')
const keyUsageViewSource = readFileSync(resolve(dir, '../../../views/KeyUsageView.vue'), 'utf8')

describe('doc_url sanitization', () => {
  it('AppSidebar imports the sanitized internal docs fallback', () => {
    expect(sidebarSource).toMatch(/import\s*\{[^}]*\bresolveDocsUrl\b[^}]*\}\s*from\s*'@\/utils\/docsUrl'/)
  })

  it('AppSidebar resolves its configured docs URL via effectiveDocUrl', () => {
    expect(sidebarSource).toContain('resolveDocsUrl(appStore.effectiveDocUrl ?? appStore.docUrl)')
  })

  it('HomeView imports sanitizeUrl', () => {
    expect(homeViewSource).toMatch(/import\s*\{[^}]*\bsanitizeUrl\b[^}]*\}\s*from\s*'@\/utils\/url'/)
  })

  it('HomeView resolves configured docs without hiding the internal fallback', () => {
    expect(homeViewSource).toContain('resolveDocsUrl(appStore.effectiveDocUrl || appStore.cachedPublicSettings?.doc_url || appStore.docUrl')
  })

  it('KeyUsageView imports sanitizeUrl', () => {
    expect(keyUsageViewSource).toMatch(/import\s*\{[^}]*\bsanitizeUrl\b[^}]*\}\s*from\s*'@\/utils\/url'/)
  })

  it('KeyUsageView resolves configured docs without hiding the internal fallback', () => {
    expect(keyUsageViewSource).toContain('resolveDocsUrl(appStore.effectiveDocUrl || appStore.cachedPublicSettings?.doc_url || appStore.docUrl')
  })
})
