import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  CC_SWITCH_APPS,
  CC_SWITCH_MODEL_SUGGESTIONS,
  CLAUDE_CC_SWITCH_MODEL,
  DEEPSEEK_CC_SWITCH_MODEL,
  GEMINI_CC_SWITCH_MODEL,
  GROK_CC_SWITCH_MODEL,
  KIMI_CC_SWITCH_MODEL,
  MINIMAX_CC_SWITCH_MODEL,
  OPENAI_CC_SWITCH_CODEX_MODEL,
  buildCcSwitchImportDeeplink,
  buildCcSwitchModelSuggestions,
  ccSwitchProviderDeeplinkSupported,
  defaultCcSwitchApp,
  defaultCcSwitchModel,
  fetchCcSwitchModels,
  normalizeCcSwitchBaseUrl,
  parseCcSwitchModelsList,
  pickCcSwitchModel,
  resolveCcSwitchEndpoint
} from '@/utils/ccswitchImport'
import type { GroupPlatform } from '@/types'

function paramsFromDeeplink(deeplink: string): URLSearchParams {
  const query = deeplink.split('?')[1] || ''
  return new URLSearchParams(query)
}

describe('ccswitchImport utils', () => {
  afterEach(() => vi.unstubAllGlobals())

  it.each([
    'https://api.example.com',
    'https://api.example.com/v1',
    'https://api.example.com/',
    'https://api.example.com/v1/'
  ])('fetches models with one /v1 suffix for base URL %s', async (baseUrl) => {
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      json: async () => ({ data: [{ id: 'catalog-model' }] })
    })
    vi.stubGlobal('fetch', fetchMock)
    const signal = new AbortController().signal

    await expect(fetchCcSwitchModels(baseUrl, '', signal)).resolves.toEqual(['catalog-model'])
    expect(fetchMock).toHaveBeenCalledOnce()
    expect(fetchMock).toHaveBeenCalledWith(
      'https://api.example.com/v1/models',
      { headers: { Authorization: 'Bearer ' }, signal }
    )
  })

  it.each([
    ['https://api.example.com/prefix', 'https://api.example.com/prefix/v1/models'],
    ['https://api.example.com/prefix/v1///', 'https://api.example.com/prefix/v1/models'],
    ['https://api.example.com/prefix/v1?tenant=one', 'https://api.example.com/prefix/v1/models?tenant=one'],
    ['https://api.example.com/prefix///?tenant=one#section', 'https://api.example.com/prefix/v1/models?tenant=one'],
    ['https://api.example.com/prefix/v1#section', 'https://api.example.com/prefix/v1/models']
  ])('appends the models path without moving the query or fragment for %s', async (baseUrl, expected) => {
    const fetchMock = vi.fn().mockResolvedValue({ ok: true, json: async () => ({ data: [] }) })
    vi.stubGlobal('fetch', fetchMock)
    await fetchCcSwitchModels(baseUrl, '')
    expect(fetchMock).toHaveBeenCalledWith(expected, expect.any(Object))
  })

  it('uses the same query-safe /v1 endpoint for Grok imports', () => {
    const params = paramsFromDeeplink(buildCcSwitchImportDeeplink({
      baseUrl: 'https://api.example.com/prefix///?tenant=one#section',
      providerName: 'Sub2API', apiKey: '', usageScript: '', platform: 'grok'
    }))
    expect(params.get('endpoint')).toBe('https://api.example.com/prefix/v1?tenant=one')
  })

  it('preserves the /v1 endpoint and homepage in provider deeplinks', () => {
    const baseUrl = 'https://api.example.com/v1'
    const params = paramsFromDeeplink(buildCcSwitchImportDeeplink({
      baseUrl, providerName: 'Sub2API', apiKey: '', usageScript: '', platform: 'openai'
    }))

    expect(params.get('endpoint')).toBe(baseUrl)
    expect(params.get('homepage')).toBe(baseUrl)
  })

  it('defaults OpenAI CC Switch imports to the current Codex model', () => {
    expect(OPENAI_CC_SWITCH_CODEX_MODEL).toBe('gpt-6.2-sol')
    expect(OPENAI_CC_SWITCH_CODEX_MODEL).toBe(CC_SWITCH_MODEL_SUGGESTIONS.codex[0])
  })

  it('defaults Grok Build imports to the current Grok model', () => {
    expect(GROK_CC_SWITCH_MODEL).toBe('grok-4.7')
    expect(GROK_CC_SWITCH_MODEL).toBe(CC_SWITCH_MODEL_SUGGESTIONS.grokbuild[0])
  })

  it('defaults Claude Code imports to the current Claude model', () => {
    expect(CLAUDE_CC_SWITCH_MODEL).toBe('claude-sonnet-5-5')
    expect(CLAUDE_CC_SWITCH_MODEL).toBe(CC_SWITCH_MODEL_SUGGESTIONS.claude[0])
  })

  it.each([
    ['kimi', 'kimi', KIMI_CC_SWITCH_MODEL],
    ['deepseek', 'dsh', DEEPSEEK_CC_SWITCH_MODEL],
    ['minimax', 'mcode', MINIMAX_CC_SWITCH_MODEL]
  ] as const)('maps platform %s to default app %s and its platform-specific model', (platform, expectedApp, expectedModel) => {
    expect(defaultCcSwitchApp(platform)).toBe(expectedApp)
    expect(defaultCcSwitchModel(expectedApp)).toBe(expectedModel)
    expect(expectedModel).toBe(CC_SWITCH_MODEL_SUGGESTIONS[expectedApp][0])
  })

  const baseInput = {
    baseUrl: 'https://api.example.com',
    providerName: 'Sub2API',
    apiKey: 'sk-test',
    usageScript: 'return true'
  }

  it('adds the Codex model parameter for OpenAI imports', () => {
    const params = paramsFromDeeplink(
      buildCcSwitchImportDeeplink({
        ...baseInput,
        platform: 'openai',
        clientType: 'claude'
      })
    )

    expect(params.get('resource')).toBe('provider')
    expect(params.get('app')).toBe('codex')
    expect(params.get('endpoint')).toBe(baseInput.baseUrl)
    expect(params.get('model')).toBe(OPENAI_CC_SWITCH_CODEX_MODEL)
    expect(atob(params.get('usageScript') || '')).toBe(baseInput.usageScript)
  })

  it.each([
    'https://api.example.com',
    'https://api.example.com/',
    'https://api.example.com/v1',
    'https://api.example.com/v1/'
  ])('imports Grok Build with one /v1 suffix for base URL %s', (baseUrl) => {
    const params = paramsFromDeeplink(
      buildCcSwitchImportDeeplink({
        ...baseInput,
        baseUrl,
        platform: 'grok',
        clientType: 'claude'
      })
    )

    expect(params.get('app')).toBe('grokbuild')
    expect(params.get('endpoint')).toBe('https://api.example.com/v1')
    expect(params.get('model')).toBe(GROK_CC_SWITCH_MODEL)
  })

  it.each([
    {
      platform: 'anthropic' as GroupPlatform,
      clientType: 'claude' as const,
      app: 'claude',
      model: CLAUDE_CC_SWITCH_MODEL
    },
    {
      platform: 'gemini' as GroupPlatform,
      clientType: 'gemini' as const,
      app: 'gemini',
      model: GEMINI_CC_SWITCH_MODEL
    }
  ])('adds the default model for $platform imports', ({ platform, clientType, app, model }) => {
    const params = paramsFromDeeplink(
      buildCcSwitchImportDeeplink({
        ...baseInput,
        platform,
        clientType
      })
    )

    expect(params.get('app')).toBe(app)
    expect(params.get('endpoint')).toBe(baseInput.baseUrl)
    expect(params.get('model')).toBe(model)
  })

  it('keeps Antigravity imports on the selected client endpoint with the Gemini default model', () => {
    const params = paramsFromDeeplink(
      buildCcSwitchImportDeeplink({
        ...baseInput,
        platform: 'antigravity',
        clientType: 'gemini'
      })
    )

    expect(params.get('app')).toBe('gemini')
    expect(params.get('endpoint')).toBe(`${baseInput.baseUrl}/antigravity`)
    expect(params.get('model')).toBe(GEMINI_CC_SWITCH_MODEL)
  })

  it('lets the user override a Codex group import onto Claude Code', () => {
    const params = paramsFromDeeplink(
      buildCcSwitchImportDeeplink({
        ...baseInput,
        platform: 'openai',
        clientType: 'claude',
        app: 'claude',
        model: ''
      })
    )

    expect(params.get('app')).toBe('claude')
    expect(params.get('endpoint')).toBe(baseInput.baseUrl)
    expect(params.has('model')).toBe(false)
  })

  it('lets the user override the Codex model while keeping the Codex app', () => {
    const params = paramsFromDeeplink(
      buildCcSwitchImportDeeplink({
        ...baseInput,
        platform: 'openai',
        app: 'codex',
        model: 'gpt-5.4'
      })
    )

    expect(params.get('app')).toBe('codex')
    expect(params.get('model')).toBe('gpt-5.4')
    expect(params.get('endpoint')).toBe(baseInput.baseUrl)
  })

  it('imports a Codex group into Grok with the Grok endpoint and default model', () => {
    const params = paramsFromDeeplink(
      buildCcSwitchImportDeeplink({
        ...baseInput,
        platform: 'openai',
        app: 'grokbuild'
      })
    )

    expect(params.get('app')).toBe('grokbuild')
    expect(params.get('endpoint')).toBe('https://api.example.com/v1')
    expect(params.get('model')).toBe(GROK_CC_SWITCH_MODEL)
  })

  it('keeps the Antigravity endpoint when the user picks Codex', () => {
    const params = paramsFromDeeplink(
      buildCcSwitchImportDeeplink({
        ...baseInput,
        platform: 'antigravity',
        app: 'codex',
        model: 'gpt-5.5'
      })
    )

    expect(params.get('app')).toBe('codex')
    expect(params.get('endpoint')).toBe(`${baseInput.baseUrl}/antigravity`)
    expect(params.get('model')).toBe('gpt-5.5')
  })

  it('covers every CC Switch APP_IDS value', () => {
    expect(CC_SWITCH_APPS).toEqual([
      'claude',
      'claude-desktop',
      'codex',
      'gemini',
      'grokbuild',
      'opencode',
      'openclaw',
      'hermes',
      'pi',
      'mcode',
      'kimi',
      'dsh',
      'agy',
      'omp'
    ])
  })

  it.each(['opencode', 'openclaw', 'hermes'] as const)(
    'writes app=%s for the extra CC Switch provider apps',
    (app) => {
      const params = paramsFromDeeplink(
        buildCcSwitchImportDeeplink({
          ...baseInput,
          platform: 'openai',
          app,
          model: ''
        })
      )

      expect(params.get('app')).toBe(app)
      expect(params.get('endpoint')).toBe(baseInput.baseUrl)
      expect(params.has('model')).toBe(false)
      expect(ccSwitchProviderDeeplinkSupported(app)).toBe(true)
    }
  )

  it('emits app=pi and marks it as a supported provider deeplink', () => {
    const params = paramsFromDeeplink(
      buildCcSwitchImportDeeplink({
        ...baseInput,
        platform: 'grok',
        app: 'pi',
        model: 'grok-4.5'
      })
    )

    expect(params.get('app')).toBe('pi')
    expect(params.get('model')).toBe('grok-4.5')
    expect(ccSwitchProviderDeeplinkSupported('pi')).toBe(true)
  })

  it('emits app=claude-desktop for Claude Desktop imports', () => {
    const params = paramsFromDeeplink(
      buildCcSwitchImportDeeplink({
        ...baseInput,
        platform: 'anthropic',
        app: 'claude-desktop',
        model: ''
      })
    )

    expect(params.get('app')).toBe('claude-desktop')
    expect(ccSwitchProviderDeeplinkSupported('claude-desktop')).toBe(true)
  })

  it.each([
    ['mcode', MINIMAX_CC_SWITCH_MODEL],
    ['kimi', KIMI_CC_SWITCH_MODEL],
    ['dsh', DEEPSEEK_CC_SWITCH_MODEL],
    ['agy', GEMINI_CC_SWITCH_MODEL],
    ['omp', OPENAI_CC_SWITCH_CODEX_MODEL]
  ] as const)('imports the v4 app=%s with its default model', (app, model) => {
    const params = paramsFromDeeplink(
      buildCcSwitchImportDeeplink({
        ...baseInput,
        platform: 'openai',
        app,
        model: undefined
      })
    )

    expect(params.get('app')).toBe(app)
    expect(params.get('model')).toBe(model)
    expect(ccSwitchProviderDeeplinkSupported(app)).toBe(true)
  })

  it('parses OpenAI-style /v1/models payloads and drops duplicates', () => {
    expect(
      parseCcSwitchModelsList({
        object: 'list',
        data: [
          { id: 'gpt-5.6-sol' },
          { id: 'grok-4.6' },
          { id: 'gpt-5.6-sol' },
          { name: 'gemini-2.5-pro' },
          'claude-sonnet-4-6',
          { id: '  ' },
          null
        ]
      })
    ).toEqual(['gpt-5.6-sol', 'grok-4.6', 'gemini-2.5-pro', 'claude-sonnet-4-6'])
  })

  it('prefers the platform default when it is in the key model list', () => {
    expect(pickCcSwitchModel('gpt-5.6-sol', ['gpt-5.5', 'gpt-5.6-sol', 'gpt-5.6'])).toBe(
      'gpt-5.6-sol'
    )
  })

  it('falls back to the first key model when the platform default is missing', () => {
    expect(pickCcSwitchModel('claude-sonnet-4-6', ['grok-4.6', 'grok-4.5'])).toBe('grok-4.6')
  })

  it('prefers a real model matching the chosen app family when the hardcoded default is absent', () => {
    const realKeyModels = ['claude-sonnet-4-5', 'gpt-5.4-mini', 'gemini-2.5-flash', 'grok-4']
    expect(pickCcSwitchModel('gpt-5.6-sol', realKeyModels, 'codex')).toBe('gpt-5.4-mini')
    expect(pickCcSwitchModel('gemini-2.5-pro', realKeyModels, 'gemini')).toBe('gemini-2.5-flash')
    expect(pickCcSwitchModel('grok-4.6', realKeyModels, 'grokbuild')).toBe('grok-4')
    expect(pickCcSwitchModel('claude-sonnet-4-6', realKeyModels, 'claude')).toBe('claude-sonnet-4-5')
  })

  it('falls back to baseUrl hostname when providerName is blank', () => {
    const params = paramsFromDeeplink(
      buildCcSwitchImportDeeplink({
        baseUrl: 'https://partner.example.test',
        providerName: '   ',
        apiKey: 'demo-key-1',
        usageScript: 'return true',
        platform: 'anthropic',
      }),
    )
    expect(params.get('name')).toBe('partner.example.test')
    expect(params.get('homepage')).toBe('https://partner.example.test')
    expect(params.get('endpoint')).toBe('https://partner.example.test')
  })

  describe('security hardening (SEC-1)', () => {
    it('rejects non-http(s) schemes, control chars, backslashes, non-canonical IPv4, and public plain http in normalizeCcSwitchBaseUrl and deeplinks', () => {
      for (const bad of [
        'javascript:alert(1)',
        'file:///etc/passwd',
        'data:text/html,<script>alert(1)</script>',
        'http://public.example.com/v1',
        'http://169.254.169.254/latest/meta-data',
        'https://169.254.169.254/v1',
        'http://0.0.0.0:8080/v1',
        'http://[::]:8080/v1',
        'http://[fe80::1]:8080/v1',
        'http://2130706433/v1',
        'http://0x7f000001/v1',
        'http://0177.0.0.1/v1',
        'http://127.1/v1',
        'https://api.example.com/v1\r\nInjected: 1',
        'https://api.example.com\\evil',
      ]) {
        expect(normalizeCcSwitchBaseUrl(bad), bad).toBe('')
        expect(
          buildCcSwitchImportDeeplink({
            ...baseInput,
            baseUrl: bad,
          }),
          bad
        ).toBe('')
        expect(resolveCcSwitchEndpoint('anthropic', 'claude', bad), bad).toBe('')
      }
    })

    it('allows localhost and private LAN http endpoints while stripping credentials and hash fragments', () => {
      expect(normalizeCcSwitchBaseUrl('http://127.0.0.1:4317/')).toBe('http://127.0.0.1:4317')
      expect(normalizeCcSwitchBaseUrl('http://localhost:8080/v1')).toBe('http://localhost:8080/v1')
      expect(normalizeCcSwitchBaseUrl('http://[::1]:8080/')).toBe('http://[::1]:8080')
      expect(normalizeCcSwitchBaseUrl('http://192.168.1.50:3000/v1')).toBe(
        'http://192.168.1.50:3000/v1'
      )
      expect(
        normalizeCcSwitchBaseUrl('https://user:secret@api.example.com/prefix///?tenant=one#frag')
      ).toBe('https://api.example.com/prefix?tenant=one')

      const params = paramsFromDeeplink(
        buildCcSwitchImportDeeplink({
          ...baseInput,
          baseUrl: 'https://user:secret@api.example.com/prefix///?tenant=one#frag',
          platform: 'antigravity',
          clientType: 'gemini',
        })
      )
      expect(params.get('homepage')).toBe('https://api.example.com/prefix?tenant=one')
      expect(params.get('endpoint')).toBe('https://api.example.com/prefix/antigravity?tenant=one')
    })

    it('blocks fetchCcSwitchModels over non-local http or control-char keys without calling fetch', async () => {
      const fetchMock = vi.fn()
      vi.stubGlobal('fetch', fetchMock)

      await expect(
        fetchCcSwitchModels('http://public.example.com', 'test-key-must-not-leak')
      ).rejects.toThrow()
      await expect(
        fetchCcSwitchModels('javascript:alert(1)', 'test-key-must-not-leak')
      ).rejects.toThrow()
      await expect(
        fetchCcSwitchModels('https://api.example.com', 'bad\r\nkey')
      ).rejects.toThrow()
      expect(fetchMock).not.toHaveBeenCalled()
    })

    it('strips control chars and caps providerName, rejects unsafe apiKey, and UTF-8-encodes usageScript', () => {
      const deeplink = buildCcSwitchImportDeeplink({
        baseUrl: 'https://api.example.com',
        providerName: `Gateway\r\n\t${'X'.repeat(100)}`,
        apiKey: 'test-key-must-not-leak',
        usageScript: 'const label = "余额 ¥100 🚀"; return { unit: label };',
        platform: 'anthropic',
      })
      const params = paramsFromDeeplink(deeplink)
      const name = params.get('name') || ''
      expect(name).toHaveLength(80)
      expect(name).not.toMatch(/[\r\n\t]/)
      const encoded = params.get('usageScript') || ''
      const decoded = new TextDecoder().decode(
        Uint8Array.from(atob(encoded), (ch) => ch.charCodeAt(0))
      )
      expect(decoded).toBe('const label = "余额 ¥100 🚀"; return { unit: label };')

      expect(
        buildCcSwitchImportDeeplink({
          ...baseInput,
          apiKey: 'bad\r\nkey',
        })
      ).toBe('')
      expect(
        buildCcSwitchImportDeeplink({
          ...baseInput,
          apiKey: 'bad\\key',
        })
      ).toBe('')
    })
  })

  describe('group ccs_preferred_model preset helpers', () => {
    it('pins sanitized preferred model first and deduplicates suggestions', () => {
      expect(
        buildCcSwitchModelSuggestions(
          ['claude-opus-4-6', 'claude-sonnet-5-5', 'claude-haiku-4-5'],
          '  claude-sonnet-5-5  '
        )
      ).toEqual(['claude-sonnet-5-5', 'claude-opus-4-6', 'claude-haiku-4-5'])

      expect(
        buildCcSwitchModelSuggestions(['claude-opus-4-6'], 'custom-alias\r\n')
      ).toEqual(['custom-alias', 'claude-opus-4-6'])

      expect(buildCcSwitchModelSuggestions(['claude-opus-4-6'], '')).toEqual(['claude-opus-4-6'])
    })

    it('prefers groupPreferredModel over app default when non-empty and falls back when empty', () => {
      expect(
        pickCcSwitchModel('claude-sonnet-5-5', ['claude-sonnet-5-5', 'claude-opus-5-5'], 'claude', 'claude-opus-5-5')
      ).toBe('claude-opus-5-5')
      expect(
        pickCcSwitchModel('claude-sonnet-5-5', ['claude-sonnet-5-5', 'claude-opus-5-5'], 'claude', '')
      ).toBe('claude-sonnet-5-5')
    })
  })
})
