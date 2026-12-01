import type { AccountPlatform, GroupPlatform } from '@/types'

export interface PlatformOption<T extends string = string> {
  value: T
  label: string
  platformIcon: GroupPlatform
}

/**
 * Concrete upstream platforms supported by accounts and request routing.
 * Keep platform selectors derived from this catalog so newly added providers
 * do not silently disappear from list filters.
 */
export const CONCRETE_PLATFORM_OPTIONS = [
  { value: 'anthropic', label: 'Anthropic', platformIcon: 'anthropic' },
  { value: 'openai', label: 'OpenAI', platformIcon: 'openai' },
  { value: 'gemini', label: 'Gemini', platformIcon: 'gemini' },
  { value: 'antigravity', label: 'Antigravity', platformIcon: 'antigravity' },
  { value: 'grok', label: 'Grok', platformIcon: 'grok' },
  { value: 'kimi', label: 'Kimi', platformIcon: 'kimi' },
  { value: 'zhipu', label: 'Zhipu GLM', platformIcon: 'zhipu' },
  { value: 'deepseek', label: 'DeepSeek', platformIcon: 'deepseek' },
  { value: 'minimax', label: 'MiniMax', platformIcon: 'minimax' },
  { value: 'cline', label: 'Cline', platformIcon: 'cline' },
  { value: 'command_code', label: 'Command Code', platformIcon: 'command_code' },
  { value: 'typesafe', label: 'TypeSafe', platformIcon: 'typesafe' }
] as const satisfies readonly PlatformOption<AccountPlatform>[]

/** Platforms that can own a group. */
export const GROUP_PLATFORM_OPTIONS = [
  ...CONCRETE_PLATFORM_OPTIONS,
  { value: 'composite', label: 'Composite', platformIcon: 'composite' }
] as const satisfies readonly PlatformOption<GroupPlatform>[]
