import { existsSync, readdirSync, readFileSync, statSync } from 'node:fs'
import { dirname, extname, join, relative, resolve } from 'node:path'
import { describe, expect, it } from 'vitest'
import zhCore from '@/i18n/locales/zh/core'
import enCore from '@/i18n/locales/en/core'
import zhConsoleLazy from '@/i18n/locales/zh/consoleLazy'
import enConsoleLazy from '@/i18n/locales/en/consoleLazy'
import zhDocsLazy from '@/i18n/locales/zh/docsLazy'
import enDocsLazy from '@/i18n/locales/en/docsLazy'
import zhMonitorLazy from '@/i18n/locales/zh/monitorLazy'
import enMonitorLazy from '@/i18n/locales/en/monitorLazy'
import zhPayoutWithdrawals from '@/i18n/locales/zh/payoutWithdrawals'
import enPayoutWithdrawals from '@/i18n/locales/en/payoutWithdrawals'

function flattenStrings(obj: unknown, prefix = ''): Array<[string, string]> {
  if (typeof obj === 'string') return [[prefix, obj]]
  if (Array.isArray(obj)) {
    return obj.flatMap((item, idx) => flattenStrings(item, `${prefix}[${idx}]`))
  }
  if (!obj || typeof obj !== 'object') return []
  return Object.entries(obj as Record<string, unknown>).flatMap(([k, v]) =>
    flattenStrings(v, prefix ? `${prefix}.${k}` : k),
  )
}

// Standalone brand mentions, sister-site names, referral domains, and legacy SUB2API_API_KEY
// examples are strictly forbidden across ALL end-user locale bundles (zero key omissions).
const ZH_FORBIDDEN =
  /分站|主站|站长|自营|可达鸭|kedaya|平台管理员|sub2api|chanshui|掺水|kiss-kedaya|Wei-Shaw|mitnpkwxvfr|bsmkweb/i
const EN_FORBIDDEN =
  /\bsubsite\b|\bmain[- ]site\b|\bself[- ]operated\b|owner transfers?|kedaya|platform administrator|sub2api|chanshui|kiss-kedaya|Wei-Shaw|mitnpkwxvfr|bsmkweb/i
const KEY_PATH_FORBIDDEN =
  /subsite|main[-_]?site|self[-_]?operated|kedaya|sub2api|chanshui/i
const LEGAL_DOC_FORBIDDEN = /kedaya(?:\.ai)?|sub2api|kiss-kedaya|Wei-Shaw|chanshui/i
const STORAGE_WRITE_FORBIDDEN =
  /(?:localStorage|sessionStorage)\.setItem\s*\(\s*['"`][^'"`]*sub2api|storage-key\s*=\s*['"`][^'"`]*sub2api/i

function walkSourceFiles(dir: string): string[] {
  const results: string[] = []
  for (const entry of readdirSync(dir)) {
    if (entry === '__tests__' || entry === 'node_modules') continue
    const fullPath = join(dir, entry)
    const stat = statSync(fullPath)
    if (stat.isDirectory()) {
      results.push(...walkSourceFiles(fullPath))
    } else if (['.ts', '.vue', '.js'].includes(extname(fullPath))) {
      results.push(fullPath)
    }
  }
  return results
}

function resolveStaticImport(srcDir: string, fromFile: string, specifier: string): string | null {
  let target: string
  if (specifier.startsWith('@/')) {
    target = join(srcDir, specifier.slice(2))
  } else if (specifier.startsWith('.')) {
    target = resolve(dirname(fromFile), specifier)
  } else {
    return null
  }
  const clean = target.split('?')[0]
  const candidates = [
    clean,
    `${clean}.ts`,
    `${clean}.tsx`,
    `${clean}.js`,
    `${clean}.vue`,
    join(clean, 'index.ts'),
    join(clean, 'index.js'),
  ]
  for (const candidate of candidates) {
    if (existsSync(candidate) && statSync(candidate).isFile()) {
      return candidate
    }
  }
  return clean
}

function extractStaticImports(file: string): string[] {
  let code = readFileSync(file, 'utf8')
  if (file.endsWith('.vue')) {
    const scripts = [...code.matchAll(/<script\b[^>]*>([\s\S]*?)<\/script>/gi)].map((match) => match[1])
    code = scripts.join('\n')
  }
  // Strip comments so commented-out imports never create false positives.
  code = code.replace(/\/\*[\s\S]*?\*\//g, '').replace(/(^|[^:\\])\/\/[^\n]*/g, '$1')
  const specifiers: string[] = []
  const staticImportRe =
    /\bimport\s+['"]([^'"]+)['"]|\b(?:import|export)\s+(?!type\b)[^;'"`]*?\bfrom\s*['"]([^'"]+)['"]/g
  let match: RegExpExecArray | null
  while ((match = staticImportRe.exec(code)) !== null) {
    const spec = match[1] || match[2]
    if (spec) specifiers.push(spec)
  }
  return specifiers
}

describe('end-user subsite white-label i18n & bundle isolation guard', () => {
  it('never leaks reseller/subsite/main-site/brand terminology across zh core/consoleLazy/docsLazy/monitorLazy (zero omissions)', () => {
    const bundles: Array<[string, unknown]> = [
      ['zh/core', zhCore],
      ['zh/consoleLazy', zhConsoleLazy],
      ['zh/docsLazy', zhDocsLazy],
      ['zh/monitorLazy', zhMonitorLazy],
    ]
    for (const [bundleName, messages] of bundles) {
      for (const [path, text] of flattenStrings(messages, bundleName)) {
        expect(path, `zh key path "${path}" leaked forbidden term`).not.toMatch(KEY_PATH_FORBIDDEN)
        expect(text, `zh key "${path}" leaked forbidden term`).not.toMatch(ZH_FORBIDDEN)
      }
    }
  })

  it('never leaks reseller/subsite/main-site/brand terminology across en core/consoleLazy/docsLazy/monitorLazy (zero omissions)', () => {
    const bundles: Array<[string, unknown]> = [
      ['en/core', enCore],
      ['en/consoleLazy', enConsoleLazy],
      ['en/docsLazy', enDocsLazy],
      ['en/monitorLazy', enMonitorLazy],
    ]
    for (const [bundleName, messages] of bundles) {
      for (const [path, text] of flattenStrings(messages, bundleName)) {
        expect(path, `en key path "${path}" leaked forbidden term`).not.toMatch(KEY_PATH_FORBIDDEN)
        expect(text, `en key "${path}" leaked forbidden term`).not.toMatch(EN_FORBIDDEN)
      }
    }
  })

  it('never hardcodes kedaya.ai or sub2api inside public built-in legal docs, logo.svg, or build-manifest.mjs', () => {
    const legalDir = resolve(__dirname, '../../../../docs/legal')
    const publicLegalFiles = readdirSync(legalDir).filter(
      (name) => name.endsWith('.md') && !name.startsWith('admin-'),
    )
    expect(publicLegalFiles.length).toBeGreaterThan(0)
    for (const file of publicLegalFiles) {
      const content = readFileSync(join(legalDir, file), 'utf8')
      expect(content, `docs/legal/${file} leaked forbidden brand`).not.toMatch(LEGAL_DOC_FORBIDDEN)
    }

    const logoSvg = readFileSync(resolve(__dirname, '../../../public/logo.svg'), 'utf8')
    expect(logoSvg).not.toMatch(/sub2api|s2a-|kedaya/i)

    const buildManifest = readFileSync(resolve(__dirname, '../../../scripts/build-manifest.mjs'), 'utf8')
    expect(buildManifest).not.toMatch(/sub2api|kedaya/i)
  })

  it('never embeds personal exchange referral links or static admin APIs in PaymentView', () => {
    const paymentView = readFileSync(resolve(__dirname, '../../views/user/PaymentView.vue'), 'utf8')
    expect(paymentView).not.toMatch(/mitnpkwxvfr|bsmkweb|kiss-kedaya/i)
    expect(paymentView).not.toMatch(/^\s*import\s+.*from\s+['"]@\/api\/admin\/payment['"]/m)
  })

  it('keeps public and end-user entry modules statically isolated from admin, subsite, VersionBadge, project GitHub, and admin-compliance modules', () => {
    const srcDir = resolve(__dirname, '../..')
    const entryModules = [
      'main.ts',
      'App.vue',
      'api/index.ts',
      'stores/index.ts',
      'stores/auth.ts',
      'stores/app.ts',
      'components/layout/AppLayout.vue',
      'components/layout/AppSidebar.vue',
      'components/layout/ConsoleNavigationSearch.vue',
      'components/layout/UserMenu.vue',
      'router/prefetchUserRoutes.ts',
      'views/HomeView.vue',
      'views/KeyUsageView.vue',
      'views/public/LegalDocumentView.vue',
      'views/user/PaymentView.vue',
      'views/user/UsageView.vue',
      'views/user/ChannelStatusV3View.vue',
      'views/TicketsView.vue',
    ]

    const forbiddenTargets: Array<{ label: string; pattern: RegExp }> = [
      { label: 'adminAPI', pattern: /api\/admin(?:\/|$)/ },
      { label: 'subsiteAdminAPI', pattern: /api\/subsiteAdmin(?:\.ts)?$/ },
      { label: 'subsiteApplicationAPI', pattern: /api\/subsiteApplication(?:\.ts)?$/ },
      { label: 'subsiteMonitorV2Scope', pattern: /api\/subsiteMonitorV2Scope(?:\.ts)?$/ },
      { label: 'subsiteSecurityErrors', pattern: /utils\/subsiteSecurityErrors(?:\.ts)?$/ },
      { label: 'adminComplianceStore', pattern: /stores\/adminCompliance(?:\.ts)?$/ },
      { label: 'VersionBadge', pattern: /components\/common\/VersionBadge\.vue$/ },
      { label: 'PROJECT_GITHUB_URL', pattern: /constants\/project(?:\.ts)?$/ },
      { label: 'adminRelease', pattern: /constants\/adminRelease(?:\.ts)?$/ },
      { label: 'consolePartnerSearchEntries', pattern: /consolePartnerSearchEntries(?:\.ts)?$/ },
      { label: 'admin-compliance markdown', pattern: /docs\/legal\/admin-compliance/ },
    ]

    const visited = new Set<string>()
    const parentOf = new Map<string, string>()
    const queue = entryModules.map((entry) => join(srcDir, entry))
    for (const file of queue) visited.add(file)

    const violations: string[] = []
    while (queue.length > 0) {
      const current = queue.shift()!
      if (!existsSync(current)) continue
      for (const specifier of extractStaticImports(current)) {
        const resolved = resolveStaticImport(srcDir, current, specifier)
        if (!resolved) continue
        const normalized = resolved.replace(/\\/g, '/')
        for (const rule of forbiddenTargets) {
          if (rule.pattern.test(normalized)) {
            const chain = [relative(srcDir, current).replace(/\\/g, '/'), '->', `${rule.label} (${specifier})`]
            let cursor = parentOf.get(current)
            while (cursor) {
              chain.unshift(relative(srcDir, cursor).replace(/\\/g, '/'), '->')
              cursor = parentOf.get(cursor)
            }
            violations.push(chain.join(' '))
          }
        }
        if (!visited.has(resolved) && resolved.startsWith(srcDir)) {
          visited.add(resolved)
          parentOf.set(resolved, current)
          queue.push(resolved)
        }
      }
    }

    expect(visited.size).toBeGreaterThan(20)
    expect(violations).toEqual([])
  })

  it('keeps public boot entry (main.ts & router/records.ts) statically isolated from opsNavigationData', () => {
    const srcDir = resolve(__dirname, '../..')
    const visited = new Set<string>()
    const queue = [join(srcDir, 'main.ts'), join(srcDir, 'router/records.ts')]
    for (const file of queue) visited.add(file)
    while (queue.length > 0) {
      const current = queue.shift()!
      if (!existsSync(current)) continue
      for (const specifier of extractStaticImports(current)) {
        const resolved = resolveStaticImport(srcDir, current, specifier)
        if (!resolved) continue
        const normalized = resolved.replace(/\\/g, '/')
        expect(normalized).not.toMatch(/components\/admin\/operations\/opsNavigationData(?:\.ts)?$/)
        expect(normalized).not.toMatch(/utils\/subsiteSecurityErrors(?:\.ts)?$/)
        if (!visited.has(resolved) && resolved.startsWith(srcDir)) {
          visited.add(resolved)
          queue.push(resolved)
        }
      }
    }
    expect(visited.size).toBeGreaterThan(10)
  })

  it('keeps end-user TicketsView, useTicketWorkspace, and tickets.css free of subsite/admin-scope strings', () => {
    const srcDir = resolve(__dirname, '../..')
    const userTicketFiles = [
      'views/TicketsView.vue',
      'composables/useTicketWorkspace.ts',
      'styles/tickets.css',
    ]
    for (const rel of userTicketFiles) {
      const content = readFileSync(join(srcDir, rel), 'utf8')
      expect(content, `${rel} must not contain subsite or admin.tickets terms`).not.toMatch(
        /subsite|admin\.tickets|分站|主站/i,
      )
    }
  })

  it('keeps payoutWithdrawals neutral (zero subsite/main-site/owner/platform-admin terms)', () => {
    const PAYOUT_EN_FORBIDDEN =
      /\bsubsite\b|\bmain[- ]site\b|\bself[- ]operated\b|\bowner\b|kedaya|platform administrator|sub2api|chanshui/i
    for (const [path, text] of flattenStrings(zhPayoutWithdrawals, 'zh/payoutWithdrawals')) {
      expect(path, `zh key path "${path}" leaked forbidden term`).not.toMatch(KEY_PATH_FORBIDDEN)
      expect(text, `zh key "${path}" leaked forbidden term`).not.toMatch(ZH_FORBIDDEN)
    }
    for (const [path, text] of flattenStrings(enPayoutWithdrawals, 'en/payoutWithdrawals')) {
      expect(path, `en key path "${path}" leaked forbidden term`).not.toMatch(KEY_PATH_FORBIDDEN)
      expect(text, `en key "${path}" leaked forbidden term`).not.toMatch(PAYOUT_EN_FORBIDDEN)
    }
  })

  it('keeps AffiliateView.vue free of subsite literals and statically isolated from payout/subsite modules', () => {
    const srcDir = resolve(__dirname, '../..')
    const affiliateViewPath = join(srcDir, 'views/user/AffiliateView.vue')
    const content = readFileSync(affiliateViewPath, 'utf8')
    expect(content, 'AffiliateView.vue must not contain subsite/main-site/owner literals').not.toMatch(
      /subsite|分站|主站|站长/i,
    )

    const forbiddenTargets: Array<{ label: string; pattern: RegExp }> = [
      { label: 'subsiteAdminAPI', pattern: /api\/subsiteAdmin(?:\.ts)?$/ },
      { label: 'affiliatePayoutAPI', pattern: /api\/affiliatePayout(?:\.ts)?$/ },
      { label: 'PayoutWithdrawalsPanel', pattern: /components\/payout\/PayoutWithdrawalsPanel\.vue$/ },
      { label: 'AffiliateSubsiteOwnerBanner', pattern: /AffiliateSubsiteOwnerBanner\.vue$/ },
    ]
    const visited = new Set<string>([affiliateViewPath])
    const queue = [affiliateViewPath]
    const violations: string[] = []
    while (queue.length > 0) {
      const current = queue.shift()!
      if (!existsSync(current)) continue
      for (const specifier of extractStaticImports(current)) {
        const resolved = resolveStaticImport(srcDir, current, specifier)
        if (!resolved) continue
        const normalized = resolved.replace(/\\/g, '/')
        for (const rule of forbiddenTargets) {
          if (rule.pattern.test(normalized)) {
            violations.push(`${relative(srcDir, current).replace(/\\/g, '/')} -> ${rule.label} (${specifier})`)
          }
        }
        if (!visited.has(resolved) && resolved.startsWith(srcDir)) {
          visited.add(resolved)
          queue.push(resolved)
        }
      }
    }
    expect(violations).toEqual([])
  })

  it('keeps Tier A shared payout modules statically isolated from subsite* modules', () => {
    const srcDir = resolve(__dirname, '../..')
    const tierAEntries = [
      'types/payout.ts',
      'utils/payoutFormat.ts',
      'composables/usePayoutVerification.ts',
      'api/affiliatePayout.ts',
      'components/payout/PayoutVerifyCard.vue',
      'components/payout/PayoutMethodCell.vue',
      'components/payout/PayoutWithdrawalsPanel.vue',
    ].map((rel) => join(srcDir, rel))

    const visited = new Set<string>(tierAEntries)
    const queue = [...tierAEntries]
    const violations: string[] = []
    while (queue.length > 0) {
      const current = queue.shift()!
      if (!existsSync(current)) continue
      for (const specifier of extractStaticImports(current)) {
        const resolved = resolveStaticImport(srcDir, current, specifier)
        if (!resolved) continue
        const normalized = relative(srcDir, resolved).replace(/\\/g, '/')
        if (/subsite/i.test(normalized)) {
          violations.push(`${relative(srcDir, current).replace(/\\/g, '/')} -> ${specifier}`)
        }
        if (!visited.has(resolved) && resolved.startsWith(srcDir)) {
          visited.add(resolved)
          queue.push(resolved)
        }
      }
    }
    expect(violations).toEqual([])
  })

  it('never writes sub2api* browser storage keys anywhere in frontend/src', () => {
    const srcDir = resolve(__dirname, '../..')
    const files = walkSourceFiles(srcDir)
    expect(files.length).toBeGreaterThan(20)
    for (const file of files) {
      const content = readFileSync(file, 'utf8')
      expect(
        content,
        `${relative(srcDir, file)} must not write sub2api* localStorage/sessionStorage keys`,
      ).not.toMatch(STORAGE_WRITE_FORBIDDEN)
    }
  })
})
