import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  SAFE_MODEL_ID_RE,
  detectDefaultDeviceMode,
  extractPlazaModelsForAgent,
  extractPlazaModelsForMobileProtocol,
  getAgentSetupCatalog,
  getHomeAgentHighlights,
  normalizeDeviceMode,
  resolveAgentDeviceForId,
  resolveAgentGatewayOrigin,
  resolveAgentGuide,
  resolveMobileAgentGuide,
  resolveSiteDefaultModelsFromPlaza,
} from '../agentSetupGuides'
import { CC_SWITCH_APPS } from '@/utils/ccswitchImport'

describe('agentSetupGuides data', () => {
  it('resolves gateway origin safely without duplicating /v1 or accepting invalid schemes', () => {
    expect(resolveAgentGatewayOrigin('https://api.example.test/v1/', 'https://web.example.test')).toBe('https://api.example.test')
    expect(resolveAgentGatewayOrigin('https://api.example.test/v1/v1', 'https://web.example.test')).toBe('https://api.example.test')
    expect(resolveAgentGatewayOrigin('', 'http://127.0.0.1:17777/docs')).toBe('http://127.0.0.1:17777')
    expect(resolveAgentGatewayOrigin('javascript:alert(1)', 'https://web.example.test')).toBe('https://web.example.test')
  })

  it.each(['zh', 'en'])('provides unique agents, covers all 14 CC Switch apps, and avoids private hosts or real keys in %s', (locale) => {
    const origin = 'http://127.0.0.1:18888'
    const catalog = getAgentSetupCatalog(locale, origin)

    expect(catalog.origin).toBe(origin)
    expect(catalog.v1BaseUrl).toBe(`${origin}/v1`)
    expect(catalog.siteWorkflowSteps).toHaveLength(4)
    expect(new Set(catalog.agents.map((agent) => agent.id)).size).toBe(catalog.agents.length)

    // Every app in CC_SWITCH_APPS (farion1231/cc-switch v4) must be represented by at least one guide.
    const coveredApps = new Set(catalog.agents.flatMap((agent) => agent.ccSwitch.appIds))
    for (const app of CC_SWITCH_APPS) {
      expect(coveredApps.has(app), `${locale} missing CC Switch app ${app}`).toBe(true)
    }

    const serialized = JSON.stringify(catalog)
    expect(serialized).not.toMatch(/kedaya\.(ai|xyz)/i)
    expect(serialized).not.toMatch(/sk-[A-Za-z0-9]{8,}/)
    for (const agent of catalog.agents) {
      expect(agent.baseUrl).not.toContain('/v1/v1')
      expect(agent.ccSwitch.endpoint).not.toContain('/v1/v1')
      for (const step of agent.manualSteps) {
        const snippets = [
          ...(step.genericSnippets ?? []),
          ...Object.values(step.snippets ?? {}).flat(),
        ]
        for (const snippet of snippets) {
          expect(snippet.code, `${agent.id}:${snippet.label}`).not.toContain('/v1/v1')
        }
      }
      for (const cmd of Object.values(agent.verifyCommands)) {
        expect(cmd).not.toContain('/v1/v1')
      }
    }
  })

  it('keeps Base URL rules accurate per protocol (bare origin for Claude & Gemini, /v1 for Codex & Grok)', () => {
    const origin = 'https://gateway.example.test'
    const catalog = getAgentSetupCatalog('zh', origin)

    const claude = resolveAgentGuide(catalog.agents, 'claude-code')!
    const codex = resolveAgentGuide(catalog.agents, 'codex')!
    const gemini = resolveAgentGuide(catalog.agents, 'gemini-cli')!
    const grok = resolveAgentGuide(catalog.agents, 'grok-build')!

    expect(claude.baseUrl).toBe(origin)
    expect(claude.ccSwitch.endpoint).toBe(origin)
    expect(codex.baseUrl).toBe(`${origin}/v1`)
    expect(gemini.baseUrl).toBe(origin)
    expect(gemini.baseUrlRule).toContain('/v1beta')
    expect(grok.baseUrl).toBe(`${origin}/v1`)
    expect(grok.ccSwitch.endpoint).toBe(`${origin}/v1`)
  })

  it('interpolates a custom model override cleanly into manual snippets without leaving stale defaults', () => {
    const catalog = getAgentSetupCatalog('en', 'https://gateway.example.test', 'claude-opus-5-5')
    const claude = resolveAgentGuide(catalog.agents, 'claude-code')!
    const unixSnippets = claude.manualSteps[0].snippets!.unix!
    expect(unixSnippets.some((snippet) => snippet.code.includes('ANTHROPIC_MODEL="claude-opus-5-5"'))).toBe(true)
    expect(unixSnippets.some((snippet) => snippet.code.includes('"ANTHROPIC_MODEL": "claude-opus-5-5"'))).toBe(true)
  })

  it.each(['zh', 'en'])('replaces every YOUR_API_KEY across all agents, paramCards, snippets and verifyCommands when apiKeyOverride is provided (%s)', (locale) => {
    const token = 'demo-live-key-999'
    const catalog = getAgentSetupCatalog(locale, 'https://gateway.example.test', '', token)
    const serialized = JSON.stringify(catalog)

    expect(serialized).not.toContain('YOUR_API_KEY')
    expect(serialized).not.toContain('YOUR_MODEL_ID')
    expect(serialized).toContain(token)
  })

  it('uses structured per-field paramCards for GUI agents and wraps PowerShell verify commands cleanly', () => {
    const catalog = getAgentSetupCatalog('zh', 'https://gateway.example.test')

    for (const id of ['vscode', 'cursor', 'claude-desktop', 'ccswitch-ecosystem']) {
      const agent = resolveAgentGuide(catalog.agents, id)!
      const cards = agent.manualSteps.flatMap((step) => step.paramCards ?? [])
      expect(cards.length, `${id} should define structured paramCards`).toBeGreaterThanOrEqual(1)
      expect(cards.some((card) => card.rows.some((row) => row.kind === 'apiKey')), `${id} should include an apiKey param row`).toBe(true)
      expect(cards.some((card) => card.rows.some((row) => row.copyable)), `${id} should include copyable rows`).toBe(true)
    }

    const vscode = resolveAgentGuide(catalog.agents, 'vscode')!
    expect(vscode.manualSteps[0].genericSnippets ?? []).toHaveLength(0)
    expect(vscode.manualSteps[0].paramCards).toHaveLength(2)

    for (const agent of catalog.agents) {
      if (agent.verifyCommands.powershell) {
        expect(agent.verifyCommands.powershell, `${agent.id} powershell verify should be multi-line`).toContain('\n')
      }
      expect(agent.defaultModel).not.toContain('YOUR_MODEL_ID')
      expect(agent.modelPresets.every((m) => !m.includes('YOUR_MODEL_ID'))).toBe(true)
    }
  })

  it('returns null for unknown agent IDs and builds 6 home highlights', () => {
    const catalog = getAgentSetupCatalog('en', 'https://gateway.example.test')
    expect(resolveAgentGuide(catalog.agents, 'unknown-agent')).toBeNull()
    expect(resolveAgentGuide(catalog.agents, undefined)).toBeNull()
    expect(resolveAgentGuide(catalog.agents, '  CLAUDE-CODE ')).toMatchObject({ id: 'claude-code' })

    const highlights = getHomeAgentHighlights('zh', 'https://gateway.example.test')
    expect(highlights).toHaveLength(6)
    expect(highlights[0].id).toBe('claude-code')
    expect(highlights[1].id).toBe('codex')

    // Keep lightweight homeAgentHighlights metadata strictly aligned with the full catalog
    for (const loc of ['zh', 'en'] as const) {
      const fullCatalog = getAgentSetupCatalog(loc, 'https://gateway.example.test')
      const byId = new Map(fullCatalog.agents.map((a) => [a.id, a]))
      for (const item of getHomeAgentHighlights(loc, 'https://gateway.example.test')) {
        const full = byId.get(item.id)!
        expect(full, `${loc}:${item.id}`).toBeDefined()
        expect(item.vendor).toBe(full.vendor)
        expect(item.iconKey).toBe(full.iconKey)
        expect(item.platform).toBe(full.platform)
        expect(item.summary).toBe(full.summary)
        expect(item.siteGroupAdvice).toBe(full.siteGroupAdvice)
        expect(item.supportsCcSwitch).toBe(full.ccSwitch.supported)
      }
    }
  })

  it('derives OpenClaw provider ID, Codex env_key note, and neutral self-check paths dynamically on subsites without leaking sub2api', () => {
    const catalog = getAgentSetupCatalog('en', 'https://partner.example.test', '', '', {
      siteName: 'Partner Cloud',
      isSubsite: true,
    })
    const codex = resolveAgentGuide(catalog.agents, 'codex')!
    const openclaw = resolveAgentGuide(catalog.agents, 'openclaw')!
    const ccsEcosystem = resolveAgentGuide(catalog.agents, 'ccswitch-ecosystem')!

    const authNote = codex.manualSteps[0].snippets!.unix!.find((s) => s.path?.includes('auth.json'))?.note || ''
    expect(authNote).toContain('env_key = "PARTNER_CLOUD_API_KEY"')
    expect(authNote).not.toContain('SUB2API_API_KEY')

    const openclawSnippet = openclaw.manualSteps[0].genericSnippets![0].code
    expect(JSON.parse(openclawSnippet).provider).toBe('partner_cloud')
    expect(openclawSnippet).not.toMatch(/sub2api/i)

    // Subsite guides must use neutral /v1/account/* self-service aliases everywhere.
    expect(openclaw.troubleshooting[0].answer).toContain('/v1/account/key')
    expect(openclaw.troubleshooting[0].answer).not.toContain('/v1/sub2api/key')
    expect(ccsEcosystem.verifyCommands.unix).toContain('/v1/account/summary')
    expect(ccsEcosystem.verifyCommands.powershell).toContain('/v1/account/summary')
    expect(ccsEcosystem.verifyCommands.cmd).toContain('/v1/account/summary')
    expect(JSON.stringify(catalog)).not.toMatch(/sub2api/i)

    // Both main-site and subsite guides use neutral /v1/account/* self-service endpoints so no /v1/sub2api/* literal ships in frontend chunks.
    const mainCatalog = getAgentSetupCatalog('en', 'https://gateway.example.test')
    const mainOpenclaw = resolveAgentGuide(mainCatalog.agents, 'openclaw')!
    const mainCcsEcosystem = resolveAgentGuide(mainCatalog.agents, 'ccswitch-ecosystem')!
    expect(mainOpenclaw.troubleshooting[0].answer).toContain('/v1/account/key')
    expect(mainCcsEcosystem.verifyCommands.unix).toContain('/v1/account/summary')
    expect(mainCcsEcosystem.verifyCommands.powershell).toContain('/v1/account/summary')
    expect(mainCcsEcosystem.verifyCommands.cmd).toContain('/v1/account/summary')
  })

  describe('mobile chat app guides & device detection', () => {
    afterEach(() => {
      vi.restoreAllMocks()
    })

    it.each(['zh', 'en'])('keeps 10 desktop agents isolated from 4 verified mobile clients with exact protocol URLs in %s', (locale) => {
      const origin = 'https://gateway.example.test'
      const catalog = getAgentSetupCatalog(locale, origin)

      expect(catalog.agents).toHaveLength(10)
      expect(catalog.mobileAgents.map((app) => app.id)).toEqual([
        'chatbox',
        'kelivo',
        'rikkahub',
        'cherry-studio-mobile',
      ])
      expect(catalog.mobileWorkflowSteps).toHaveLength(3)
      expect(catalog.mobileProtocolMatrix).toHaveLength(4)
      expect(catalog.mobileGlobalFaq.length).toBeGreaterThanOrEqual(5)

      // No ID collisions between desktop & mobile catalogs
      const desktopIds = new Set(catalog.agents.map((a) => a.id))
      for (const mobile of catalog.mobileAgents) {
        expect(desktopIds.has(mobile.id)).toBe(false)
        expect(resolveAgentDeviceForId(catalog, mobile.id)).toBe('mobile')
        expect(mobile.downloads.length).toBeGreaterThanOrEqual(3)
      }
      expect(resolveAgentDeviceForId(catalog, 'claude-code')).toBe('desktop')
      expect(resolveAgentDeviceForId(catalog, 'unknown-app')).toBeNull()

      // Exact protocol URLs: Chatbox Gemini MUST be bare origin; others MUST be /v1beta
      const chatbox = resolveMobileAgentGuide(catalog.mobileAgents, 'chatbox')!
      const kelivo = resolveMobileAgentGuide(catalog.mobileAgents, 'kelivo')!
      const rikkahub = resolveMobileAgentGuide(catalog.mobileAgents, 'rikkahub')!
      const cherry = resolveMobileAgentGuide(catalog.mobileAgents, 'cherry-studio-mobile')!

      expect(chatbox.protocols.find((p) => p.id === 'openai')?.baseUrl).toBe(`${origin}/v1`)
      expect(chatbox.protocols.find((p) => p.id === 'claude')?.baseUrl).toBe(`${origin}/v1`)
      expect(chatbox.protocols.find((p) => p.id === 'gemini')?.baseUrl).toBe(origin)
      expect(chatbox.downloads.some((d) => d.href === 'https://apps.apple.com/app/chatbox-ai/id6471368056')).toBe(true)
      expect(chatbox.downloads.some((d) => d.href.includes('install?download=android_apk'))).toBe(true)

      for (const app of [kelivo, rikkahub, cherry]) {
        expect(app.protocols.find((p) => p.id === 'openai')?.baseUrl).toBe(`${origin}/v1`)
        expect(app.protocols.find((p) => p.id === 'claude')?.baseUrl).toBe(`${origin}/v1`)
        expect(app.protocols.find((p) => p.id === 'gemini')?.baseUrl).toBe(`${origin}/v1beta`)
        for (const proto of app.protocols) {
          expect(proto.baseUrl.endsWith('/')).toBe(false)
        }
      }

      for (const app of catalog.mobileAgents) {
        for (const proto of app.protocols) {
          expect(proto.baseUrl).not.toContain('/v1/v1')
        }
      }
      for (const row of catalog.mobileProtocolMatrix) {
        expect(row.openaiBaseUrl).not.toContain('/v1/v1')
        expect(row.claudeBaseUrl).not.toContain('/v1/v1')
        expect(row.geminiBaseUrl).not.toContain('/v1/v1')
      }

      const serializedMobile = JSON.stringify({
        mobileWorkflowSteps: catalog.mobileWorkflowSteps,
        mobileProtocolMatrix: catalog.mobileProtocolMatrix,
        mobileAgents: catalog.mobileAgents,
        mobileGlobalFaq: catalog.mobileGlobalFaq,
      })
      expect(serializedMobile).not.toContain('<origin>')
      expect(serializedMobile).not.toMatch(/kedaya|sub2api|分站|主站|站长|自营|subsite|main-site/i)
      expect(serializedMobile).not.toMatch(/sk-[A-Za-z0-9]{8,}/)
    })

    it('normalizes device query modes and detects mobile vs desktop safely under both real and stubbed matchMedia', () => {
      expect(normalizeDeviceMode('mobile')).toBe('mobile')
      expect(normalizeDeviceMode(' DESKTOP ')).toBe('desktop')
      expect(normalizeDeviceMode('tablet')).toBeNull()
      expect(normalizeDeviceMode(undefined)).toBeNull()

      // Naive always-true matchMedia stub (from setup.ts) with default desktop innerWidth -> desktop
      vi.spyOn(window, 'matchMedia').mockReturnValue({ matches: true } as MediaQueryList)
      expect(detectDefaultDeviceMode()).toBe('desktop')

      // Naive always-false matchMedia stub with default desktop innerWidth -> desktop
      vi.spyOn(window, 'matchMedia').mockReturnValue({ matches: false } as MediaQueryList)
      expect(detectDefaultDeviceMode()).toBe('desktop')

      // Complementary narrow matchMedia -> mobile
      vi.spyOn(window, 'matchMedia').mockImplementation(
        (query: string) => ({ matches: query.includes('max-width') }) as MediaQueryList,
      )
      expect(detectDefaultDeviceMode()).toBe('mobile')

      // Complementary wide matchMedia -> desktop
      vi.spyOn(window, 'matchMedia').mockImplementation(
        (query: string) => ({ matches: query.includes('min-width') }) as MediaQueryList,
      )
      expect(detectDefaultDeviceMode()).toBe('desktop')

      // Mobile UA -> mobile regardless of matchMedia
      const uaSpy = vi.spyOn(window.navigator, 'userAgent', 'get').mockReturnValue('Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X)')
      expect(detectDefaultDeviceMode()).toBe('mobile')
      uaSpy.mockRestore()
    })
  })

  describe('live Model Plaza discovery & Gemini CLI command accuracy', () => {
    const sampleGroups = [
      {
        platform: 'gemini',
        models: [
          { name: 'gemini-3.8-flash-high' },
          { name: 'gemini-3.8-flash' },
          { name: 'gemini-4-carbon-low' },
          { name: 'gemini-4-carbon' },
          { name: 'gemini-4-hydrogen-xhigh' },
          { name: 'gemini-4-hydrogen' },
          { name: 'gemini-4-neon-high' },
          { name: 'gemini-4-neon' },
        ],
      },
      {
        platform: 'openai',
        models: [
          { name: 'codex-auto-review' },
          { name: 'gpt-5.6-sol' },
          { name: 'gpt-6.2-sol' },
          { name: 'gpt-6.1-sol' },
          { name: 'gpt-image-2.6-sunburst' },
        ],
      },
      {
        platform: 'anthropic',
        models: [
          { name: 'Qwen/Qwen3.8-27B' },
          { name: 'claude-sonnet-4-6' },
          { name: 'claude-sonnet-5-5' },
          { name: 'claude-opus-5-5' },
        ],
      },
      {
        platform: 'deepseek',
        models: [
          { name: 'deepseek-tools-search' },
          { name: 'deepseek-v4.1-flash' },
          { name: 'deepseek-v4-pro' },
        ],
      },
    ]

    it('ranks base live Model Plaza models ahead of effort variants and excludes non-chat tool/image pseudo-models', () => {
      expect(extractPlazaModelsForAgent(sampleGroups, { id: 'gemini-cli', platform: 'gemini' }).slice(0, 4)).toEqual([
        'gemini-4-carbon',
        'gemini-4-hydrogen',
        'gemini-4-neon',
        'gemini-3.8-flash',
      ])
      expect(extractPlazaModelsForAgent(sampleGroups, { id: 'codex', platform: 'openai' })).toEqual([
        'gpt-6.2-sol',
        'gpt-6.1-sol',
        'gpt-5.6-sol',
      ])
      expect(extractPlazaModelsForAgent(sampleGroups, { id: 'claude-code', platform: 'anthropic' }).slice(0, 3)).toEqual([
        'claude-opus-5-5',
        'claude-sonnet-5-5',
        'claude-sonnet-4-6',
      ])
      expect(extractPlazaModelsForMobileProtocol(sampleGroups, 'gemini').slice(0, 4)).toEqual([
        'gemini-4-carbon',
        'gemini-4-hydrogen',
        'gemini-4-neon',
        'gemini-3.8-flash',
      ])
      expect(resolveSiteDefaultModelsFromPlaza(sampleGroups)).toMatchObject({
        claude: 'claude-opus-5-5',
        codex: 'gpt-6.2-sol',
        gemini: 'gemini-4-carbon',
      })
    })

    it('generates accurate Gemini CLI install, env-cleanup, persistent settings.json, and explicit -m launch commands without legacy 2.5 defaults', () => {
      const origin = 'https://gateway.example.test'
      const catalog = getAgentSetupCatalog('zh', origin, '', 'demo-token', {
        siteDefaultModels: { gemini: 'gemini-4-hydrogen' },
      })
      const gemini = resolveAgentGuide(catalog.agents, 'gemini-cli')!

      expect(gemini.defaultModel).toBe('gemini-4-hydrogen')
      expect(gemini.modelPresets.every((m) => !/^gemini-(2\.|3\.1|3-pro)/.test(m))).toBe(true)
      expect(gemini.launchCommand).toBe('gemini -m gemini-4-hydrogen')

      const psSnippets = gemini.manualSteps.flatMap((s) => s.snippets?.powershell ?? [])
      const psAll = psSnippets.map((s) => s.code).join('\n')
      expect(psAll).toContain('npm install -g @google/gemini-cli')
      expect(psAll).toContain('Remove-Item Env:GOOGLE_API_KEY, Env:GOOGLE_GENAI_USE_VERTEXAI')
      expect(psAll).toContain(`$env:GOOGLE_GEMINI_BASE_URL="${origin}"`)
      expect(psAll).toContain('$env:GEMINI_MODEL="gemini-4-hydrogen"')
      expect(psAll).toContain('"selectedType": "gemini-api-key"')
      expect(psAll).toContain('"name": "gemini-4-hydrogen"')

      const launchCode = gemini.manualSteps[gemini.manualSteps.length - 1].genericSnippets?.[0]?.code ?? ''
      expect(launchCode).toContain('gemini -m gemini-4-hydrogen')
      expect(gemini.verifyCommands.powershell).toContain(`${origin}/v1beta/models`)
      expect(gemini.verifyCommands.powershell).toContain('.models.name')
      expect(gemini.verifyCommands.cmd).toContain('curl.exe')

      // Project .env precedence caveat documented for both Unix and PowerShell
      const unixNotes = gemini.manualSteps.flatMap((s) => s.snippets?.unix ?? []).map((s) => s.note ?? '').join('\n')
      const psNotes = psSnippets.map((s) => s.note ?? '').join('\n')
      expect(unixNotes).toContain('.gemini/.env')
      expect(psNotes).toContain('.gemini\\.env')
    })

    it('excludes -image-preview models, preserves per-model platforms in composite groups, and keeps platform-bound agents isolated', () => {
      const compositeAndImageGroups = [
        {
          platform: 'composite',
          models: [
            { name: 'gemini-3-pro-image-preview', platform: 'gemini' },
            { name: 'gemini-4-neon', platform: 'gemini' },
            { name: 'claude-sonnet-5-5', platform: 'anthropic' },
            { name: 'gpt-6.2-sol', platform: 'openai' },
          ],
        },
      ]

      expect(extractPlazaModelsForAgent(compositeAndImageGroups, { id: 'gemini-cli', platform: 'gemini' })).toEqual([
        'gemini-4-neon',
      ])
      expect(extractPlazaModelsForMobileProtocol(compositeAndImageGroups, 'gemini')).toEqual(['gemini-4-neon'])
      expect(extractPlazaModelsForMobileProtocol(compositeAndImageGroups, 'claude')).toEqual(['claude-sonnet-5-5'])
      expect(resolveSiteDefaultModelsFromPlaza(compositeAndImageGroups)).toMatchObject({
        gemini: 'gemini-4-neon',
        claude: 'claude-sonnet-5-5',
        codex: 'gpt-6.2-sol',
      })

      // Platform-bound agent must NOT fall back to Anthropic models when Gemini is absent from Plaza
      const anthropicOnly = [
        {
          platform: 'anthropic',
          models: [{ name: 'claude-opus-5-5' }, { name: 'claude-sonnet-5-5' }],
        },
      ]
      expect(extractPlazaModelsForAgent(anthropicOnly, { id: 'gemini-cli', platform: 'gemini' })).toEqual([])
      // Multi-protocol agent without a fixed platform still collects across available platforms
      expect(extractPlazaModelsForAgent(anthropicOnly, { id: 'opencode', platform: undefined })).toContain('claude-opus-5-5')
    })

    it('rejects shell/TOML-unsafe model IDs, excludes embedding and non-text modality models, scopes Antigravity base URL, and keeps OpenCode Anthropic on Claude', () => {
      const hostileAndMixedGroups = [
        {
          platform: 'openai',
          models: [
            { name: 'gpt-6.2-sol"; touch /tmp/pwn #' },
            { name: 'gpt-6.2-sol$(whoami)' },
            { name: 'gpt-6.2-sol' },
          ],
        },
        {
          platform: 'antigravity',
          models: [
            { name: 'gemini-embedding-001' },
            { name: 'custom-image-only', output_modalities: ['image'] },
            { name: 'gemini-4-carbon', output_modalities: ['text'] },
          ],
        },
      ]

      expect(extractPlazaModelsForAgent(hostileAndMixedGroups, { id: 'codex', platform: 'openai' })).toEqual(['gpt-6.2-sol'])
      expect(extractPlazaModelsForAgent(hostileAndMixedGroups, { id: 'gemini-cli', platform: 'gemini' })).toEqual(['gemini-4-carbon'])

      const defaults = resolveSiteDefaultModelsFromPlaza(hostileAndMixedGroups)
      expect(defaults).toMatchObject({
        codex: 'gpt-6.2-sol',
        gemini: 'gemini-4-carbon',
        geminiUsesAntigravity: true,
      })

      const origin = 'https://gateway.example.test'
      const catalog = getAgentSetupCatalog('en', origin, 'bad";rm -rf /', 'demo-token', {
        siteDefaultModels: {
          codex: 'evil"\n[inject]',
          gemini: defaults.gemini,
          geminiUsesAntigravity: defaults.geminiUsesAntigravity,
          opencode: 'gpt-6.2-sol',
        },
      })

      const codex = resolveAgentGuide(catalog.agents, 'codex')!
      expect(codex.defaultModel).toBe('gpt-6.2-sol')
      const codexToml = codex.manualSteps[0].snippets!.unix[0].code
      expect(codexToml).toContain('model = "gpt-6.2-sol"')
      expect(codexToml).not.toContain('evil')
      expect(codexToml).not.toContain('rm -rf')
      expect(codex.verifyCommands.unix).not.toContain('evil')

      const gemini = resolveAgentGuide(catalog.agents, 'gemini-cli')!
      expect(gemini.baseUrl).toBe(`${origin}/antigravity`)
      expect(gemini.verifyCommands.unix).toContain(`${origin}/antigravity/v1beta/models`)

      // Custom model alias (e.g. composite key route) must keep the bare origin rather than forcing /antigravity
      const customAliasCatalog = getAgentSetupCatalog('en', origin, 'gemini-team', 'demo-token', {
        siteDefaultModels: { gemini: defaults.gemini, geminiUsesAntigravity: true },
      })
      const customGemini = resolveAgentGuide(customAliasCatalog.agents, 'gemini-cli')!
      expect(customGemini.baseUrl).toBe(origin)
      expect(customGemini.verifyCommands.unix).toContain(`${origin}/v1beta/models`)

      const opencode = resolveAgentGuide(catalog.agents, 'opencode')!
      const openCodeJson = JSON.parse(opencode.manualSteps[0].genericSnippets![0].code)
      expect(Object.keys(openCodeJson.provider.anthropic.models)).toEqual(['claude-sonnet-5-5'])
      expect(Object.keys(openCodeJson.provider.openai.models)).toEqual(['gpt-6.2-sol'])
    })

    it('allows only strict trailing [1m]/[1M] in SAFE_MODEL_ID_RE and provides DeepSeek Claude Code & Codex 1.7.0 templates', () => {
      expect(SAFE_MODEL_ID_RE.test('deepseek-flash[1m]')).toBe(true)
      expect(SAFE_MODEL_ID_RE.test('deepseek-flash[1M]')).toBe(true)
      expect(SAFE_MODEL_ID_RE.test('claude-opus-5-5[1m]')).toBe(true)
      expect(SAFE_MODEL_ID_RE.test('deepseek-flash[2m]')).toBe(false)
      expect(SAFE_MODEL_ID_RE.test('deepseek-flash[a-z]')).toBe(false)
      expect(SAFE_MODEL_ID_RE.test('deepseek-flash[1m]extra')).toBe(false)
      expect(SAFE_MODEL_ID_RE.test('[1m]')).toBe(false)
      expect(SAFE_MODEL_ID_RE.test('model[1m];id')).toBe(false)

      const origin = 'https://gateway.example.test'
      const catalog = getAgentSetupCatalog('en', origin, 'deepseek-flash[1m]', 'demo-ds-key')
      const claude = resolveAgentGuide(catalog.agents, 'claude-code')!
      const claudeUnix = claude.manualSteps.flatMap((s) => s.snippets?.unix ?? []).map((s) => s.code).join('\n')
      expect(claudeUnix).toContain(`export ANTHROPIC_BASE_URL="${origin}/anthropic"`)
      expect(claudeUnix).toContain('export ANTHROPIC_MODEL="deepseek-flash[1m]"')
      expect(claudeUnix).toContain('export ANTHROPIC_DEFAULT_OPUS_MODEL="deepseek-flash[1m]"')
      expect(claudeUnix).toContain('export CLAUDE_CODE_EFFORT_LEVEL="max"')
      expect(claudeUnix).toContain('export CLAUDE_CODE_AUTO_COMPACT_WINDOW="786432"')

      const codex = resolveAgentGuide(catalog.agents, 'codex')!
      const codexDeepSeekToml = codex.manualSteps
        .flatMap((s) => s.snippets?.unix ?? [])
        .find((s) => s.label.includes('DeepSeek') && s.path?.includes('config.toml'))?.code ?? ''
      expect(codexDeepSeekToml).toContain('model = "deepseek-flash"')
      expect(codexDeepSeekToml).toContain('preferred_auth_method = "apikey"')
      expect(codexDeepSeekToml).toContain('forced_login_method = "api"')
      expect(codexDeepSeekToml).toContain('model_reasoning_effort = "high"')
      expect(codexDeepSeekToml).toContain('show_raw_agent_reasoning = true')
      expect(codexDeepSeekToml).toContain('suppress_unstable_features_warning = true')
      expect(codexDeepSeekToml).not.toContain('standalone_web_search')
    })
  })
})
