import { readdirSync, readFileSync, statSync } from 'node:fs'
import { extname, join, relative, resolve } from 'node:path'
import { describe, expect, it } from 'vitest'
import zhCommon from '@/i18n/locales/zh/common'
import enCommon from '@/i18n/locales/en/common'
import zhDashboard from '@/i18n/locales/zh/dashboard'
import enDashboard from '@/i18n/locales/en/dashboard'
import zhLanding from '@/i18n/locales/zh/landing'
import enLanding from '@/i18n/locales/en/landing'
import zhDocs from '@/i18n/locales/zh/docs'
import enDocs from '@/i18n/locales/en/docs'
import zhConnectHub from '@/i18n/locales/zh/connectHub'
import enConnectHub from '@/i18n/locales/en/connectHub'
import zhBilling from '@/i18n/locales/zh/billing'
import enBilling from '@/i18n/locales/en/billing'
import { ccswitchDemoZh } from '@/i18n/locales/zh/ccswitchDemo'
import { ccswitchDemoEn } from '@/i18n/locales/en/ccswitchDemo'
import zhDeposit from '@/i18n/locales/zh/deposit'
import enDeposit from '@/i18n/locales/en/deposit'
import zhTickets from '@/i18n/locales/zh/tickets'
import enTickets from '@/i18n/locales/en/tickets'
import zhTeams from '@/i18n/locales/zh/teams'
import enTeams from '@/i18n/locales/en/teams'
import zhBatchImage from '@/i18n/locales/zh/batchImage'
import enBatchImage from '@/i18n/locales/en/batchImage'
import zhChannelMonitorV2 from '@/i18n/locales/zh/channelMonitorV2'
import enChannelMonitorV2 from '@/i18n/locales/en/channelMonitorV2'
import zhChannelMonitorV3 from '@/i18n/locales/zh/channelMonitorV3'
import enChannelMonitorV3 from '@/i18n/locales/en/channelMonitorV3'
import zhVendorStatus from '@/i18n/locales/zh/vendorStatus'
import enVendorStatus from '@/i18n/locales/en/vendorStatus'
import zhGroupSignals from '@/i18n/locales/zh/groupSignals'
import enGroupSignals from '@/i18n/locales/en/groupSignals'
import zhMisc from '@/i18n/locales/zh/misc'
import enMisc from '@/i18n/locales/en/misc'
import zhRequestTiming from '@/i18n/locales/zh/requestTiming'
import enRequestTiming from '@/i18n/locales/en/requestTiming'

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

function omitKeys<T extends Record<string, unknown>>(obj: T, keys: readonly string[]): Record<string, unknown> {
  const skip = new Set(keys)
  return Object.fromEntries(Object.entries(obj).filter(([k]) => !skip.has(k)))
}

// Keep admin-only / subsite-owner console navigation & onboarding sections excluded;
// everything else in end-user locales must remain white-label clean.
function buildEndUserLocaleTree(
  common: typeof zhCommon | typeof enCommon,
  dashboard: typeof zhDashboard | typeof enDashboard,
  landing: typeof zhLanding | typeof enLanding,
  docs: typeof zhDocs | typeof enDocs,
  connectHub: typeof zhConnectHub | typeof enConnectHub,
  billing: typeof zhBilling | typeof enBilling,
  ccswitchDemo: typeof ccswitchDemoZh | typeof ccswitchDemoEn,
  deposit: typeof zhDeposit | typeof enDeposit,
  tickets: typeof zhTickets | typeof enTickets,
  teams: typeof zhTeams | typeof enTeams,
  batchImage: typeof zhBatchImage | typeof enBatchImage,
  channelMonitorV2: typeof zhChannelMonitorV2 | typeof enChannelMonitorV2,
  channelMonitorV3: typeof zhChannelMonitorV3 | typeof enChannelMonitorV3,
  vendorStatus: typeof zhVendorStatus | typeof enVendorStatus,
  groupSignals: typeof zhGroupSignals | typeof enGroupSignals,
  misc: typeof zhMisc | typeof enMisc,
  requestTiming: typeof zhRequestTiming | typeof enRequestTiming,
): Array<[string, unknown]> {
  return [
    [
      'common',
      {
        ...omitKeys(common as Record<string, unknown>, ['adminCompliance', 'nav']),
        nav: omitKeys(common.nav as Record<string, unknown>, [
          'subsiteAdmin',
          'openSubsite',
          'subsitePendingBadge',
          'subsiteManagement',
        ]),
      },
    ],
    ['dashboard', dashboard],
    ['landing', omitKeys(landing as Record<string, unknown>, ['setup'])],
    ['docs', docs],
    ['connectHub', connectHub],
    ['billing', billing],
    ['ccswitchDemo', ccswitchDemo],
    ['deposit', deposit],
    ['tickets', tickets],
    ['teams', teams],
    ['batchImage', batchImage],
    ['channelMonitorV2', channelMonitorV2],
    ['channelMonitorV3', channelMonitorV3],
    ['vendorStatus', vendorStatus],
    ['groupSignals', groupSignals],
    [
      'misc',
      {
        ...omitKeys(misc as Record<string, unknown>, ['version', 'onboarding', 'payment']),
        onboarding: omitKeys(misc.onboarding as Record<string, unknown>, ['admin']),
        payment: omitKeys(misc.payment as Record<string, unknown>, ['admin']),
      },
    ],
    ['requestTiming', requestTiming],
  ]
}

// Standalone brand mentions and legacy SUB2API_API_KEY examples are forbidden in end-user copy.
const ZH_FORBIDDEN = /分站|主站|站长|自营|可达鸭|kedaya|平台管理员|sub2api/i
const EN_FORBIDDEN = /\bsubsite\b|\bmain[- ]site\b|\bself[- ]operated\b|owner transfers?|kedaya|platform administrator|sub2api/i
const LEGAL_DOC_FORBIDDEN = /kedaya(?:\.ai)?|sub2api/i
const STORAGE_WRITE_FORBIDDEN = /(?:localStorage|sessionStorage)\.setItem\s*\(\s*['"`][^'"`]*sub2api|storage-key\s*=\s*['"`][^'"`]*sub2api/i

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

describe('end-user subsite white-label i18n guard', () => {
  it('never leaks reseller/subsite/main-site/brand terminology across all zh end-user locales', () => {
    const endUserSections = buildEndUserLocaleTree(
      zhCommon,
      zhDashboard,
      zhLanding,
      zhDocs,
      zhConnectHub,
      zhBilling,
      ccswitchDemoZh,
      zhDeposit,
      zhTickets,
      zhTeams,
      zhBatchImage,
      zhChannelMonitorV2,
      zhChannelMonitorV3,
      zhVendorStatus,
      zhGroupSignals,
      zhMisc,
      zhRequestTiming,
    )

    for (const [section, value] of endUserSections) {
      for (const [path, text] of flattenStrings(value, section)) {
        expect(text, `zh key "${path}" leaked forbidden term`).not.toMatch(ZH_FORBIDDEN)
      }
    }
  })

  it('never leaks reseller/subsite/main-site/brand terminology across all en end-user locales', () => {
    const endUserSections = buildEndUserLocaleTree(
      enCommon,
      enDashboard,
      enLanding,
      enDocs,
      enConnectHub,
      enBilling,
      ccswitchDemoEn,
      enDeposit,
      enTickets,
      enTeams,
      enBatchImage,
      enChannelMonitorV2,
      enChannelMonitorV3,
      enVendorStatus,
      enGroupSignals,
      enMisc,
      enRequestTiming,
    )

    for (const [section, value] of endUserSections) {
      for (const [path, text] of flattenStrings(value, section)) {
        expect(text, `en key "${path}" leaked forbidden term`).not.toMatch(EN_FORBIDDEN)
      }
    }
  })

  it('never hardcodes kedaya.ai or sub2api inside public built-in legal docs', () => {
    const legalDir = resolve(__dirname, '../../../../docs/legal')
    const publicLegalFiles = readdirSync(legalDir).filter(
      (name) => name.endsWith('.md') && !name.startsWith('admin-'),
    )
    expect(publicLegalFiles.length).toBeGreaterThan(0)
    for (const file of publicLegalFiles) {
      const content = readFileSync(join(legalDir, file), 'utf8')
      expect(content, `docs/legal/${file} leaked forbidden brand`).not.toMatch(LEGAL_DOC_FORBIDDEN)
    }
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
