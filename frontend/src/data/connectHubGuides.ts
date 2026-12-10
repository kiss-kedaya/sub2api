import type { CcSwitchApp } from '@/utils/ccswitchImport'
import type { GroupPlatform } from '@/types'
import { resolveMagpieProviderId } from '@/utils/magpieImport'
import { resolveSiteProviderSlug } from '@/utils/siteBrand'

export type ConnectToolId = 'cc-switch' | 'magpie'

export interface ConnectInstallTab {
  id: string
  label: string
  command: string
}

export interface ConnectManualTab {
  id: string
  label: string
  code: string
  note?: string
}

export interface ConnectAgentVariant {
  id: string
  label: string
  ccSwitchApp: CcSwitchApp
  requiresModelInCcs?: boolean
  installTabs: ConnectInstallTab[]
  installHint?: string
  manualTitle?: string
  manualDescription: string
  manualTabs: ConnectManualTab[]
  manualNotes: string[]
  launchTitle: string
  launchDescription: string
  launchLabel: string
  launchCommand: string
}

export interface ConnectHubAgent {
  id: string
  name: string
  cardName: string
  vendor: string
  iconKey: string
  platform?: GroupPlatform
  ccSwitchApp: CcSwitchApp
  requiresModelInCcs?: boolean
  summary: string
  description: string
  officialDocsUrl: string
  recommendedPlatform?: GroupPlatform | null
  variants?: ConnectAgentVariant[]
  installTabs: ConnectInstallTab[]
  installHint?: string
  manualDescription: string
  manualTabs: ConnectManualTab[]
  manualNotes: string[]
  launchTitle: string
  launchDescription: string
  launchLabel: string
  launchCommand: string
}

export interface ConnectHubCardItem {
  id: string
  agentId: string
  variantId?: string
  name: string
  iconKey: string
  platform?: GroupPlatform
  summary: string
}

export interface ConnectHubCatalogOptions {
  siteName: string
  origin: string
  apiKey?: string
  isSubsite?: boolean
}

export const CONNECT_SIDEBAR_AGENT_IDS = [
  'claude-code',
  'codex',
  'deepseek-harness',
  'pi',
] as const

export function getConnectHubAgents(
  locale: string,
  options: ConnectHubCatalogOptions,
): ConnectHubAgent[] {
  const zh = locale.toLowerCase().startsWith('zh')
  const l = (cn: string, en: string) => (zh ? cn : en)
  const origin = options.origin.replace(/\/+$/, '') || 'https://api.example.com'
  const v1Base = `${origin}/v1`
  const v1BetaBase = `${origin}/v1beta`
  const key = options.apiKey?.trim() || 'sk-••••••••••••'
  const siteName = options.siteName.trim() || 'API Gateway'
  const providerSlug = resolveSiteProviderSlug(siteName, {
    isSubsite: options.isSubsite,
    fallbackOrigin: origin,
    defaultSlug: 'gateway',
  })
  const magpieProviderId = resolveMagpieProviderId({
    providerName: siteName,
    baseUrl: origin,
    isSubsite: options.isSubsite,
  })

  const claudeCodeVariant: ConnectAgentVariant = {
    id: 'claude-code',
    label: 'Claude Code',
    ccSwitchApp: 'claude',
    installTabs: [
      { id: 'homebrew', label: 'Homebrew', command: 'brew install --cask claude-code' },
      { id: 'scoop', label: 'Scoop', command: 'scoop install claude-code' },
      { id: 'winget', label: 'WinGet', command: 'winget install Anthropic.ClaudeCode' },
      { id: 'unix', label: 'macOS / Linux', command: 'curl -fsSL https://claude.ai/install.sh | bash' },
      { id: 'windows', label: 'Windows', command: 'irm https://claude.ai/install.ps1 | iex' },
    ],
    manualDescription: l(
      '把这几行加入 Shell 配置文件（如 ~/.zshrc 或 ~/.bashrc），或直接写入 ~/.claude/settings.json。',
      'Add these lines to your shell profile (~/.zshrc or ~/.bashrc), or write ~/.claude/settings.json directly.',
    ),
    manualTabs: [
      {
        id: 'shell',
        label: l('Shell 配置文件', 'Shell profile'),
        code: [
          `export ANTHROPIC_BASE_URL="${origin}"`,
          `export ANTHROPIC_AUTH_TOKEN="${key}"`,
          'export CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1',
        ].join('\n'),
      },
      {
        id: 'settings',
        label: '~/.claude/settings.json',
        code: JSON.stringify(
          {
            $schema: 'https://json.schemastore.org/claude-code-settings.json',
            env: {
              ANTHROPIC_BASE_URL: origin,
              ANTHROPIC_AUTH_TOKEN: key,
              CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC: '1',
            },
          },
          null,
          2,
        ),
      },
      {
        id: 'powershell',
        label: 'PowerShell',
        code: [
          `$env:ANTHROPIC_BASE_URL="${origin}"`,
          `$env:ANTHROPIC_AUTH_TOKEN="${key}"`,
          '$env:CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1',
        ].join('\n'),
      },
    ],
    manualNotes: [
      l(
        `Claude Code 调用的是 ${origin}/v1/messages 上的 Anthropic Messages API。`,
        `Claude Code calls the Anthropic Messages API at ${origin}/v1/messages.`,
      ),
      l(
        '在 Claude Code 里用 /model 可随时切换当前密钥可用的模型。',
        'Run /model inside Claude Code to switch between models available to your key.',
      ),
    ],
    launchTitle: l('启动 Claude Code', 'Launch Claude Code'),
    launchDescription: l(
      '在项目文件夹中运行。如果刚修改了 Shell 配置文件，请先打开一个新终端。',
      'Run inside your project directory. Open a new terminal first if you just edited your shell profile.',
    ),
    launchLabel: l('终端', 'Terminal'),
    launchCommand: 'claude',
  }

  const claudeDesktopVariant: ConnectAgentVariant = {
    id: 'claude-desktop',
    label: 'Claude Desktop',
    ccSwitchApp: 'claude-desktop',
    installTabs: [
      { id: 'homebrew', label: 'Homebrew', command: 'brew install --cask claude' },
      { id: 'winget', label: 'WinGet', command: 'winget install Anthropic.Claude' },
    ],
    installHint: l(
      '也可前往 claude.ai/download 下载 macOS / Windows 官方安装包。',
      'Or download the official macOS / Windows installer from claude.ai/download.',
    ),
    manualDescription: l(
      'Claude Desktop 通过 CC Switch 或 magpie 本地路由接入；如需手动填写供应商，填入以下端点与密钥即可。',
      'Claude Desktop routes through CC Switch or magpie locally. If configuring manually, use the endpoint and key below.',
    ),
    manualTabs: [
      {
        id: 'provider',
        label: l('供应商参数', 'Provider settings'),
        code: [
          `Provider: ${siteName}`,
          `Base URL: ${origin}`,
          `API Key:  ${key}`,
        ].join('\n'),
      },
    ],
    manualNotes: [
      l(
        '启用后请完全退出 Claude Desktop（macOS 按 Cmd+Q，Windows 从系统托盘退出）再重新打开。',
        'Fully quit Claude Desktop (Cmd+Q on macOS or tray exit on Windows) and relaunch after activating.',
      ),
      l(
        `桌面端请求经本地路由转发至 ${origin}/v1/messages。`,
        `Desktop requests forward through your local router to ${origin}/v1/messages.`,
      ),
    ],
    launchTitle: l('重启 Claude Desktop', 'Relaunch Claude Desktop'),
    launchDescription: l(
      '确认 CC Switch 或 magpie 已启用该配置后，重新打开 Claude Desktop 即可开始对话。',
      'Make sure the provider is active in CC Switch or magpie, then reopen Claude Desktop.',
    ),
    launchLabel: l('操作步骤', 'Next step'),
    launchCommand: l('完全退出并重新打开 Claude Desktop', 'Quit and reopen Claude Desktop'),
  }

  return [
    {
      id: 'claude-code',
      name: 'Claude Code / Desktop',
      cardName: 'Claude Code',
      vendor: 'Anthropic',
      iconKey: 'anthropic',
      platform: 'anthropic',
      ccSwitchApp: 'claude',
      summary: l(
        'Anthropic 推出的编程智能体，可在终端和 IDE 中使用。',
        'Anthropic coding agent for terminal and IDE workflows.',
      ),
      description: l(
        'Anthropic 推出的编程智能体，可在终端、IDE 与桌面客户端中使用。',
        'Anthropic coding agent for terminal, IDE, and desktop workflows.',
      ),
      officialDocsUrl: 'https://docs.anthropic.com/en/docs/claude-code',
      recommendedPlatform: 'anthropic',
      variants: [claudeCodeVariant, claudeDesktopVariant],
      installTabs: claudeCodeVariant.installTabs,
      manualDescription: claudeCodeVariant.manualDescription,
      manualTabs: claudeCodeVariant.manualTabs,
      manualNotes: claudeCodeVariant.manualNotes,
      launchTitle: claudeCodeVariant.launchTitle,
      launchDescription: claudeCodeVariant.launchDescription,
      launchLabel: claudeCodeVariant.launchLabel,
      launchCommand: claudeCodeVariant.launchCommand,
    },
    {
      id: 'codex',
      name: 'Codex',
      cardName: 'Codex',
      vendor: 'OpenAI',
      iconKey: 'openai',
      platform: 'openai',
      ccSwitchApp: 'codex',
      summary: l(
        'OpenAI 开源的终端编程智能体，原生使用 Responses 协议。',
        'OpenAI open-source terminal coding agent using the native Responses API.',
      ),
      description: l(
        'OpenAI 开源的终端与桌面编程智能体，通过 OpenAI Responses 协议直连本站。',
        'OpenAI open-source terminal and desktop coding agent connected via OpenAI Responses.',
      ),
      officialDocsUrl: 'https://developers.openai.com/codex/',
      recommendedPlatform: 'openai',
      installTabs: [
        { id: 'npm', label: 'npm', command: 'npm install -g @openai/codex' },
        { id: 'homebrew', label: 'Homebrew', command: 'brew install --cask codex' },
      ],
      manualDescription: l(
        '将以下内容分别写入 ~/.codex/config.toml 和 ~/.codex/auth.json（Windows 位于 %USERPROFILE%\\.codex\\）。',
        'Write the snippets below to ~/.codex/config.toml and ~/.codex/auth.json (%USERPROFILE%\\.codex\\ on Windows).',
      ),
      manualTabs: [
        {
          id: 'config-toml',
          label: '~/.codex/config.toml',
          code: [
            'model_provider = "OpenAI"',
            'model = "gpt-6.2-sol"',
            'review_model = "gpt-6.2-sol"',
            'disable_response_storage = true',
            'network_access = "enabled"',
            '',
            '[model_providers.OpenAI]',
            'name = "OpenAI"',
            `base_url = "${v1Base}"`,
            `model_catalog_url = "${v1Base}/models"`,
            'wire_api = "responses"',
            'requires_openai_auth = true',
          ].join('\n'),
        },
        {
          id: 'auth-json',
          label: '~/.codex/auth.json',
          code: JSON.stringify({ OPENAI_API_KEY: key }, null, 2),
        },
      ],
      manualNotes: [
        l(
          `Codex 调用的是 ${v1Base}/responses 上的 OpenAI Responses API。`,
          `Codex calls the OpenAI Responses API at ${v1Base}/responses.`,
        ),
        l(
          '在 Codex 中输入 /model 可切换模型与推理强度。',
          'Run /model inside Codex to switch models and reasoning effort.',
        ),
      ],
      launchTitle: l('启动 Codex', 'Launch Codex'),
      launchDescription: l(
        '在项目目录运行 codex；如果修改了配置，请重启现有会话。',
        'Run codex in your project folder; restart active sessions after updating config.',
      ),
      launchLabel: l('终端', 'Terminal'),
      launchCommand: 'codex',
    },
    {
      id: 'deepseek-harness',
      name: 'DeepSeek Harness',
      cardName: 'DeepSeek Harness',
      vendor: 'DeepSeek',
      iconKey: 'deepseek-harness',
      ccSwitchApp: 'dsh',
      requiresModelInCcs: true,
      summary: l(
        '轻量终端编程智能体（dsh），支持 CC Switch 与 magpie 一键导入。',
        'Lightweight terminal coding agent (dsh) with CC Switch & magpie import.',
      ),
      description: l(
        '终端编程智能体（dsh），可通过 CC Switch「应用」一键安装，或导入到 magpie 统一托管模型。',
        'Terminal coding agent (dsh). Install via CC Switch → Apps or route models through magpie.',
      ),
      officialDocsUrl: 'https://ccswitch.io/zh/',
      recommendedPlatform: null,
      installTabs: [
        {
          id: 'ccswitch',
          label: 'CC Switch',
          command: l('CC Switch → 左下角「应用」→ 找到 DeepSeek Harness 点击安装', 'CC Switch → Apps → Install DeepSeek Harness'),
        },
        {
          id: 'magpie',
          label: 'magpie CLI',
          command: `magpie dsh ${providerSlug}/deepseek-v4.1-flash`,
        },
      ],
      manualDescription: l(
        '导入到 CC Switch 时需从密钥模型列表中选定默认模型；若使用 magpie，导入本站服务商后直接为 dsh 选择模型即可。',
        'Select a default model when importing via CC Switch, or pick any model for dsh inside magpie.',
      ),
      manualTabs: [
        {
          id: 'env',
          label: l('Shell 环境变量', 'Shell env vars'),
          code: [
            `export OPENAI_BASE_URL="${v1Base}"`,
            `export OPENAI_API_KEY="${key}"`,
            'export MODEL="deepseek-v4.1-flash"',
          ].join('\n'),
        },
        {
          id: 'powershell',
          label: 'PowerShell',
          code: [
            `$env:OPENAI_BASE_URL="${v1Base}"`,
            `$env:OPENAI_API_KEY="${key}"`,
            '$env:MODEL="deepseek-v4.1-flash"',
          ].join('\n'),
        },
      ],
      manualNotes: [
        l(
          `OpenAI 兼容接口地址为 ${v1Base}；如使用智能路由密钥，可随时在工具内切换多种模型。`,
          `OpenAI-compatible endpoint is ${v1Base}; a Smart Routing key unlocks multiple providers under one key.`,
        ),
      ],
      launchTitle: l('启动 DeepSeek Harness', 'Launch DeepSeek Harness'),
      launchDescription: l(
        '使用 CC Switch 或持久化配置时请新开终端窗口；若通过上方临时环境变量配置，请在同一个终端窗口中直接执行启动命令。',
        'Open a fresh terminal after CC Switch or persistent setup; if you exported the temporary session env vars above, run dsh in that same terminal.',
      ),
      launchLabel: l('终端', 'Terminal'),
      launchCommand: 'dsh',
    },
    {
      id: 'pi',
      name: 'pi',
      cardName: 'pi',
      vendor: 'Pi',
      iconKey: 'pi',
      ccSwitchApp: 'pi',
      requiresModelInCcs: true,
      summary: l(
        '一个极简、可扩展的终端编程智能体。',
        'A minimal, extensible terminal coding agent.',
      ),
      description: l(
        '极简、可扩展的终端编程智能体，支持 CC Switch 一键导入或由 magpie 统一切换模型。',
        'Minimal, extensible terminal coding agent supporting CC Switch and magpie routing.',
      ),
      officialDocsUrl: 'https://github.com/badlogic/pi-mono',
      recommendedPlatform: null,
      installTabs: [
        { id: 'npm', label: 'npm', command: 'npm install -g @mariozechner/pi-coding-agent' },
        { id: 'magpie', label: 'magpie CLI', command: `magpie pi ${magpieProviderId}/claude-sonnet-5-5` },
      ],
      manualDescription: l(
        '推荐使用上方 CC Switch 或 magpie 自动写入配置；若手动配置自定义模型，填写以下接口与密钥。',
        'Use CC Switch or magpie above to write config automatically, or configure the custom provider manually below.',
      ),
      manualTabs: [
        {
          id: 'models-json',
          label: '~/.pi/agent/models.json',
          code: JSON.stringify(
            {
              providers: {
                [providerSlug]: {
                  baseUrl: v1Base,
                  apiKey: key,
                  api: 'openai-completions',
                  models: [
                    {
                      id: 'YOUR_MODEL_ID',
                      name: 'YOUR_MODEL_ID',
                    },
                  ],
                },
              },
            },
            null,
            2,
          ),
        },
      ],
      manualNotes: [
        l(
          '请将配置中的 YOUR_MODEL_ID 替换为当前 API 密钥可用分组下的真实模型 ID（可在模型广场查看）。',
          'Replace YOUR_MODEL_ID with a model ID available to your API key (check the Model Plaza for exact IDs).',
        ),
        l(
          '通过 CC Switch 导入 Pi 系列应用时，弹窗会自动拉取当前密钥可用模型供您点选。',
          'When importing into Pi via CC Switch, the dialog loads models permitted by your key automatically.',
        ),
        l(
          `使用 magpie 时，导入一次 ${siteName} 即可在 pi 里自由切换全部模型。`,
          `With magpie, import ${siteName} once and pick any model directly on the pi row.`,
        ),
      ],
      launchTitle: l('启动 pi', 'Launch pi'),
      launchDescription: l(
        '在项目目录运行 pi，使用 /model 可切换当前会话的模型。',
        'Run pi inside your repository and use /model to switch models anytime.',
      ),
      launchLabel: l('终端', 'Terminal'),
      launchCommand: 'pi',
    },
    {
      id: 'gemini-cli',
      name: 'Gemini CLI',
      cardName: 'Gemini CLI',
      vendor: 'Google',
      iconKey: 'gemini',
      platform: 'gemini',
      ccSwitchApp: 'gemini',
      summary: l(
        'Google 官方开源终端智能体，原生使用 Gemini v1beta 接口。',
        'Google open-source terminal agent speaking the native Gemini v1beta API.',
      ),
      description: l(
        'Google 官方开源终端智能体，通过原生 Gemini 协议直连本站。',
        'Google open-source terminal agent connected via the native Gemini API.',
      ),
      officialDocsUrl: 'https://github.com/google-gemini/gemini-cli',
      recommendedPlatform: 'gemini',
      installTabs: [
        { id: 'npm', label: 'npm', command: 'npm install -g @google/gemini-cli' },
        { id: 'homebrew', label: 'Homebrew', command: 'brew install gemini-cli' },
      ],
      manualDescription: l(
        '推荐使用 ~/.gemini/.env 与 ~/.gemini/settings.json 持久配置并锁定 API Key 认证，也可在当前终端直接导出环境变量或通过 CC Switch / magpie 自动写入。',
        'Write ~/.gemini/.env and ~/.gemini/settings.json for persistent API Key auth, export session env vars, or let CC Switch / magpie configure it.',
      ),
      manualTabs: [
        {
          id: 'dot-env',
          label: '~/.gemini/.env',
          code: [
            `GOOGLE_GEMINI_BASE_URL=${origin}`,
            `GEMINI_API_KEY=${key}`,
            'GEMINI_MODEL=gemini-4-neon',
          ].join('\n'),
        },
        {
          id: 'settings-json',
          label: '~/.gemini/settings.json',
          code: JSON.stringify(
            {
              security: {
                auth: {
                  selectedType: 'gemini-api-key',
                },
              },
              model: {
                name: 'gemini-4-neon',
              },
            },
            null,
            2,
          ),
        },
        {
          id: 'shell',
          label: l('macOS / Linux（当前终端临时）', 'macOS / Linux (session)'),
          code: [
            'unset GOOGLE_API_KEY GOOGLE_GENAI_USE_VERTEXAI',
            `export GOOGLE_GEMINI_BASE_URL="${origin}"`,
            `export GEMINI_API_KEY="${key}"`,
            'export GEMINI_MODEL="gemini-4-neon"',
          ].join('\n'),
        },
        {
          id: 'powershell',
          label: l('PowerShell（当前终端临时）', 'PowerShell (session)'),
          code: [
            'Remove-Item Env:GOOGLE_API_KEY, Env:GOOGLE_GENAI_USE_VERTEXAI -ErrorAction SilentlyContinue',
            `$env:GOOGLE_GEMINI_BASE_URL="${origin}"`,
            `$env:GEMINI_API_KEY="${key}"`,
            '$env:GEMINI_MODEL="gemini-4-neon"',
          ].join('\n'),
        },
      ],
      manualNotes: [
        l(
          `Gemini CLI 会自动拼接 /v1beta 路径，实际请求发往 ${v1BetaBase}；请勿在 GOOGLE_GEMINI_BASE_URL 末尾加 /v1 或 /v1beta。`,
          `Gemini CLI appends /v1beta automatically, sending requests to ${v1BetaBase}; never append /v1 or /v1beta to GOOGLE_GEMINI_BASE_URL.`,
        ),
        l(
          '请将 GEMINI_MODEL 与 settings.json 中的 model.name 替换为本站模型广场或 GET /v1beta/models 返回的真实在线模型 ID，避免 auto 路由命中未上架模型报 404。若项目目录已有无关 .env，请把变量写入项目 .gemini/.env 或在终端直接导出。',
          'Set GEMINI_MODEL and settings.json model.name to an active model ID from Model Plaza or GET /v1beta/models so auto-routing does not 404. If your project has an unrelated .env, put these variables in project .gemini/.env or export them in your shell.',
        ),
      ],
      launchTitle: l('启动 Gemini CLI', 'Launch Gemini CLI'),
      launchDescription: l(
        '在项目目录直接运行 gemini（自动读取你配置的 GEMINI_MODEL 或 settings.json model.name）；如需临时切换其他模型可加 -m <模型ID>。',
        'Run gemini in your project folder to use your configured GEMINI_MODEL or settings.json model.name, or pass -m <model-id> for a one-off override.',
      ),
      launchLabel: l('终端', 'Terminal'),
      launchCommand: 'gemini',
    },
    {
      id: 'opencode',
      name: 'OpenCode',
      cardName: 'OpenCode',
      vendor: 'OpenCode',
      iconKey: 'opencode',
      ccSwitchApp: 'opencode',
      summary: l(
        '开源多模型终端编程工具，同时支持 OpenAI 与 Anthropic 协议。',
        'Open-source multi-model terminal coder supporting OpenAI & Anthropic APIs.',
      ),
      description: l(
        '开源多模型终端编程智能体，支持通过 CC Switch 或 magpie 一键导入并自由切换各厂商模型。',
        'Open-source multi-model terminal agent supporting one-click CC Switch and magpie imports.',
      ),
      officialDocsUrl: 'https://opencode.ai/docs',
      recommendedPlatform: null,
      installTabs: [
        { id: 'unix', label: 'macOS / Linux', command: 'curl -fsSL https://opencode.ai/install | bash' },
        { id: 'homebrew', label: 'Homebrew', command: 'brew install anomalyco/tap/opencode' },
        { id: 'npm', label: 'npm', command: 'npm install -g opencode-ai' },
      ],
      manualDescription: l(
        '在 ~/.config/opencode/opencode.json 中添加自定义服务商，或直接通过上方工具一键导入。',
        'Add a custom provider in ~/.config/opencode/opencode.json, or import automatically above.',
      ),
      manualTabs: [
        {
          id: 'opencode-json',
          label: '~/.config/opencode/opencode.json',
          code: JSON.stringify(
            {
              provider: {
                [providerSlug]: {
                  npm: '@ai-sdk/openai-compatible',
                  options: {
                    baseURL: v1Base,
                    apiKey: key,
                  },
                  models: {
                    YOUR_MODEL_ID: {
                      name: 'YOUR_MODEL_ID',
                    },
                  },
                },
              },
            },
            null,
            2,
          ),
        },
      ],
      manualNotes: [
        l(
          '请将 YOUR_MODEL_ID 替换为当前 API 密钥可用分组下的模型 ID（OpenCode 要求自定义服务商至少声明一个模型映射）。',
          'Replace YOUR_MODEL_ID with a model ID permitted by your key (OpenCode requires at least one entry in models for custom providers).',
        ),
        l(
          `支持将 ${v1Base}（OpenAI 兼容）或 ${origin}（Anthropic）接入 OpenCode。`,
          `Works with both ${v1Base} (OpenAI-compatible) and ${origin} (Anthropic).`,
        ),
      ],
      launchTitle: l('启动 OpenCode', 'Launch OpenCode'),
      launchDescription: l(
        '在项目目录中运行 opencode 启动终端界面。',
        'Run opencode inside your repository to open the TUI.',
      ),
      launchLabel: l('终端', 'Terminal'),
      launchCommand: 'opencode',
    },
  ]
}

export function getConnectHubCardItems(
  locale: string,
  options: ConnectHubCatalogOptions,
): ConnectHubCardItem[] {
  const zh = locale.toLowerCase().startsWith('zh')
  const l = (cn: string, en: string) => (zh ? cn : en)
  const agents = getConnectHubAgents(locale, options)
  const byId = new Map(agents.map((a) => [a.id, a]))
  const claude = byId.get('claude-code')
  const codex = byId.get('codex')
  const dsh = byId.get('deepseek-harness')
  const pi = byId.get('pi')
  const gemini = byId.get('gemini-cli')
  const opencode = byId.get('opencode')

  return [
    ...(claude
      ? [
          {
            id: 'claude-code',
            agentId: 'claude-code',
            variantId: 'claude-code',
            name: 'Claude Code',
            iconKey: claude.iconKey,
            platform: claude.platform,
            summary: claude.summary,
          },
          {
            id: 'claude-desktop',
            agentId: 'claude-code',
            variantId: 'claude-desktop',
            name: 'Claude Desktop',
            iconKey: claude.iconKey,
            platform: claude.platform,
            summary: l(
              'Anthropic 推出的 Claude 桌面应用，支持 macOS 和 Windows。',
              'Anthropic desktop app for macOS and Windows.',
            ),
          },
        ]
      : []),
    ...(codex
      ? [
          {
            id: 'codex',
            agentId: 'codex',
            name: codex.cardName,
            iconKey: codex.iconKey,
            platform: codex.platform,
            summary: codex.summary,
          },
        ]
      : []),
    ...(pi
      ? [
          {
            id: 'pi',
            agentId: 'pi',
            name: pi.cardName,
            iconKey: pi.iconKey,
            platform: pi.platform,
            summary: pi.summary,
          },
        ]
      : []),
    ...(dsh
      ? [
          {
            id: 'deepseek-harness',
            agentId: 'deepseek-harness',
            name: dsh.cardName,
            iconKey: dsh.iconKey,
            platform: dsh.platform,
            summary: dsh.summary,
          },
        ]
      : []),
    ...(gemini
      ? [
          {
            id: 'gemini-cli',
            agentId: 'gemini-cli',
            name: gemini.cardName,
            iconKey: gemini.iconKey,
            platform: gemini.platform,
            summary: gemini.summary,
          },
        ]
      : []),
    ...(opencode
      ? [
          {
            id: 'opencode',
            agentId: 'opencode',
            name: opencode.cardName,
            iconKey: opencode.iconKey,
            platform: opencode.platform,
            summary: opencode.summary,
          },
        ]
      : []),
  ]
}
