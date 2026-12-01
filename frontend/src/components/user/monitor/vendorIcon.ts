import type { GroupPlatform } from '@/types'

export interface VendorBrandVisual {
  platform?: GroupPlatform
  icon?: string
  accentClass?: string
}

const VENDOR_BRAND_MAP: Record<string, VendorBrandVisual> = {
  openai: { platform: 'openai' },
  anthropic: { platform: 'anthropic' },
  google_ai_studio: { platform: 'gemini' },
  google_vertex_ai: { platform: 'gemini' },
  google_gemini_app: { platform: 'gemini' },
  xai: { platform: 'grok' },
  deepseek: { platform: 'deepseek' },
  moonshot: { platform: 'kimi' },
  zhipu: { platform: 'zhipu' },
  mistral: { icon: 'i-lucide-zap', accentClass: 'text-orange-500 dark:text-orange-400' },
  cohere: { icon: 'i-lucide-layers', accentClass: 'text-emerald-600 dark:text-emerald-400' },
  perplexity: { icon: 'i-lucide-sparkles', accentClass: 'text-cyan-600 dark:text-cyan-400' },
  aliyun: { icon: 'i-lucide-cloud', accentClass: 'text-orange-500 dark:text-orange-400' },
  baidu: { icon: 'i-lucide-cloud', accentClass: 'text-blue-600 dark:text-blue-400' },
  openrouter: { icon: 'i-lucide-network', accentClass: 'text-indigo-500 dark:text-indigo-400' },
}

export function resolveVendorBrandVisual(vendorId: string): VendorBrandVisual {
  return VENDOR_BRAND_MAP[vendorId] ?? { icon: 'i-lucide-globe', accentClass: 'text-muted' }
}
