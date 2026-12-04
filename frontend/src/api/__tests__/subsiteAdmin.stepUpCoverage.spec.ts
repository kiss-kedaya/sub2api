/**
 * Subsite Owner Console step-up coverage contract.
 *
 * Companion guardrail to `admin.stepUpCoverage.spec.ts` for `/api/v1/subsite-admin/*`:
 *
 *  1. Freezes every write (POST/PUT/PATCH/DELETE) and sensitive read call site in
 *     `src/api/subsiteAdmin.ts` against a checked-in baseline. Refresh with:
 *       UPDATE_SUBSITE_STEP_UP_BASELINE=1 pnpm exec vitest run src/api/__tests__/subsiteAdmin.stepUpCoverage.spec.ts
 *  2. Enforces that `src/api/subsiteAdmin.ts` routes every request through the shared
 *     `apiClient` (zero raw `fetch` or `axios.create` bypasses) and never attaches
 *     `SILENT_STEP_UP` to mutating or export endpoints.
 *  3. Cross-checks every backend `SubsiteOwnerStepUpMiddleware` (`stepUp`) route in
 *     `backend/internal/server/routes/subsite_admin.go` against `src/api/subsiteAdmin.ts`
 *     so privileged endpoints remain wired through the guarded client.
 *  4. Verifies zero raw `fetch('/api/v1/subsite-admin/...')` or `axios.create(` bypasses
 *     exist in `SubsiteAdminView.vue` or `src/components/user/subsite/`.
 *  5. Confirms global `<StepUpGate />` wiring in `App.vue` and `src/api/client.ts`.
 */
import { existsSync, mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { describe, expect, it } from 'vitest'
import {
  loadSubsiteBaseline,
  scanAllSubsiteAdminCalls,
  scanBackendSubsiteStepUpRoutes,
  scanSubsiteAdminCallSites,
  serializeSubsiteCallSites,
  subsiteBaselinePath,
} from '../../../scripts/subsite-stepup-call-sites.mjs'

const ROOT = existsSync(join(process.cwd(), 'src', 'App.vue'))
  ? process.cwd()
  : join(process.cwd(), 'frontend')
const read = (relativePath: string) => readFileSync(join(ROOT, relativePath), 'utf8')

/**
 * Backend registers both PATCH and PUT aliases on three status/funding-mode routes for
 * reverse-proxy compatibility; the frontend calls the canonical PATCH route.
 */
const BACKEND_PUT_COMPAT_ALIASES = new Set([
  'PUT /subsite-admin/self-operated/accounts/:param/status',
  'PUT /subsite-admin/self-operated/groups/:param/status',
  'PUT /subsite-admin/self-operated/groups/:param/funding-mode',
])

describe('subsiteAdmin step-up call-site coverage', () => {
  it('keeps the reviewed subsiteAdmin step-up call-site baseline in sync', () => {
    const actual = serializeSubsiteCallSites(scanSubsiteAdminCallSites())
    expect(actual.length).toBeGreaterThan(40)
    if (process.env.UPDATE_SUBSITE_STEP_UP_BASELINE === '1') {
      writeFileSync(
        subsiteBaselinePath(),
        JSON.stringify({ version: 1, sites: actual }, null, 2) + '\n',
      )
      return
    }
    const baseline = loadSubsiteBaseline() as { version: number; sites: string[] }
    const expected = baseline.sites
    const added = actual.filter((site) => !expected.includes(site))
    const removed = expected.filter((site) => !actual.includes(site))
    const report = [
      added.length ? `新增子站管理调用点（请确认 step-up 覆盖并刷新基线）:\n  ${added.join('\n  ')}` : '',
      removed.length ? `删除/改写的调用点（同步刷新基线）:\n  ${removed.join('\n  ')}` : '',
    ]
      .filter(Boolean)
      .join('\n')
    expect(
      { added, removed },
      `子站后台 step-up 调用点清单发生变化。\n${report}\n\n` +
        '刷新基线：UPDATE_SUBSITE_STEP_UP_BASELINE=1 pnpm exec vitest run src/api/__tests__/subsiteAdmin.stepUpCoverage.spec.ts',
    ).toEqual({ added: [], removed: [] })
  })

  it('routes every subsiteAdmin API call through shared apiClient with zero fetch/axios bypasses', () => {
    const source = read('src/api/subsiteAdmin.ts')
    expect(source).toMatch(/from\s+['"]\.\/client['"]/)
    expect(source).not.toMatch(/axios\.create\s*\(/)
    expect(source).not.toMatch(/\bfetch\s*\(/)

    const allCalls = scanAllSubsiteAdminCalls()
    const writeOrExportWithSilent = allCalls.filter(
      (call) =>
        call.usesSilentStepUp &&
        (call.method !== 'GET' || /\/export(?:\/|$|\?)/.test(call.path)),
    )
    expect(
      writeOrExportWithSilent,
      '写操作与导出接口不得配置 SILENT_STEP_UP，否则 403 STEP_UP_REQUIRED 会被静默吞掉',
    ).toEqual([])
  })

  it('covers every backend SubsiteOwnerStepUpMiddleware route via apiClient', () => {
    const backendRouteFile = resolve(
      ROOT,
      '..',
      'backend',
      'internal',
      'server',
      'routes',
      'subsite_admin.go',
    )
    if (!existsSync(backendRouteFile)) return

    const backendStepUpRoutes = scanBackendSubsiteStepUpRoutes(backendRouteFile)
    expect(backendStepUpRoutes.length).toBeGreaterThan(30)

    const frontendStepUpSites = new Set(
      scanSubsiteAdminCallSites().map((site) => `${site.method} ${site.normalizedPath}`),
    )

    const uncovered = backendStepUpRoutes
      .map((route) => `${route.method} ${route.normalizedPath}`)
      .filter((key) => !BACKEND_PUT_COMPAT_ALIASES.has(key) && !frontendStepUpSites.has(key))

    expect(
      uncovered,
      '后端带 stepUp 中间件的子站接口必须在 src/api/subsiteAdmin.ts 中经由 apiClient 调用并纳入基线',
    ).toEqual([])
  })

  it('keeps the global TOTP step-up gate wired into App.vue and apiClient', () => {
    const app = read('src/App.vue')
    expect(app).toContain('StepUpGate')
    const client = read('src/api/client.ts')
    expect(client).toContain('retryWithGlobalStepUp')
    expect(client).toContain('stepUpMarkerOf')
  })

  it('has no subsite admin view or component bypassing apiClient with raw fetch/axios', () => {
    const offenders: string[] = []
    const checkFile = (relativeFile: string) => {
      const source = read(relativeFile)
      const rawSubsiteFetch = /\bfetch\s*\(\s*[`'"]\/?api\/v\d+\/subsite-admin/.test(source)
      if (rawSubsiteFetch || /axios\.create\s*\(/.test(source)) {
        offenders.push(relativeFile)
      }
    }

    checkFile('src/views/user/SubsiteAdminView.vue')

    const walk = (relativeDir: string) => {
      for (const entry of readdirSync(join(ROOT, relativeDir), { withFileTypes: true })) {
        const child = `${relativeDir}/${entry.name}`
        if (entry.isDirectory()) {
          if (entry.name !== '__tests__') walk(child)
        } else if (/\.(vue|ts)$/.test(entry.name)) {
          checkFile(child)
        }
      }
    }
    walk('src/components/user/subsite')

    expect(
      offenders,
      '子站后台视图与组件不得绕过统一 apiClient 直接发起 subsite-admin fetch/axios 请求',
    ).toEqual([])
  })

  it('extracts commented first URL args and recognizes withSilentStepUp helper calls in scanner', () => {
    const tempDir = mkdtempSync(join(tmpdir(), 'subsite-stepup-scanner-'))
    const fixtureFile = join(tempDir, 'fixture.ts')
    try {
      writeFileSync(
        fixtureFile,
        `import { withSilentStepUp, withSilentStepUp as silentCfg } from './silentStepUp'

export async function blockCommentedWrite() {
  return apiClient.post(
    /* leading block comment with ) paren */
    '/subsite-admin/orders/1/refund',
    { amount: 1 },
    withSilentStepUp({ timeout: 5000 }),
  )
}

export async function lineCommentedTemplate(id: number) {
  return apiClient.patch<void>(
    // line comment with ) paren
    /* second block comment */
    \`/subsite-admin/tickets/\${id}/status\`,
    { status: 'closed' },
    silentCfg({ headers: {} }),
  )
}

export async function ordinaryWithCommentedSilentHint() {
  return apiClient.post(
    '/subsite-admin/domains',
    { domain: 'example.test' },
    // withSilentStepUp({ ignored: true })
  )
}
`,
      )

      const calls = scanAllSubsiteAdminCalls(fixtureFile)
      expect(calls).toHaveLength(3)

      const byOwner = new Map(calls.map((c) => [c.owner, c]))
      expect(byOwner.get('blockCommentedWrite')).toMatchObject({
        method: 'POST',
        path: '/subsite-admin/orders/1/refund',
        normalizedPath: '/subsite-admin/orders/1/refund',
        usesSilentStepUp: true,
      })
      expect(byOwner.get('lineCommentedTemplate')).toMatchObject({
        method: 'PATCH',
        path: '/subsite-admin/tickets/${id}/status',
        normalizedPath: '/subsite-admin/tickets/:param/status',
        usesSilentStepUp: true,
      })
      expect(byOwner.get('ordinaryWithCommentedSilentHint')).toMatchObject({
        method: 'POST',
        path: '/subsite-admin/domains',
        normalizedPath: '/subsite-admin/domains',
        usesSilentStepUp: false,
      })
    } finally {
      rmSync(tempDir, { recursive: true, force: true })
    }
  })
})
