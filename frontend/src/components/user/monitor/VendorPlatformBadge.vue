<template>
  <span
    v-if="matchedVendors.length > 0"
    class="ml-auto inline-flex flex-wrap items-center gap-1.5 normal-case tracking-normal"
    :data-testid="`vendor-platform-badge-${platform}`"
  >
    <a
      v-for="item in matchedVendors"
      :key="item.id"
      :href="item.url"
      target="_blank"
      rel="noopener noreferrer"
      :title="badgeTitle(item)"
      :aria-label="t('vendorStatus.platformBadge.openAria', { name: localizedName(item) })"
      :data-testid="`vendor-platform-link-${item.id}`"
      class="inline-flex items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-[11px] font-medium leading-4 transition-colors focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-primary"
      :class="pillClass(item.status)"
    >
      <span
        v-if="item.status === 'outage' || item.status === 'degraded'"
        class="relative flex size-1.5 shrink-0"
        aria-hidden="true"
      >
        <span
          class="absolute inline-flex size-full animate-ping rounded-full opacity-60 motion-reduce:animate-none"
          :class="dotClass(item.status)"
        />
        <span
          class="relative inline-flex size-1.5 rounded-full"
          :class="dotClass(item.status)"
        />
      </span>
      <span
        v-else-if="item.status !== 'unknown'"
        class="size-1.5 shrink-0 rounded-full"
        :class="dotClass(item.status)"
        aria-hidden="true"
      />
      <span>{{ pillLabel(item, matchedVendors.length) }}</span>
      <svg
        class="size-3 shrink-0 opacity-70"
        viewBox="0 0 24 24"
        fill="none"
        stroke="currentColor"
        stroke-width="2"
        stroke-linecap="round"
        stroke-linejoin="round"
        aria-hidden="true"
      >
        <path d="M7 7h10v10" />
        <path d="M7 17 17 7" />
      </svg>
    </a>
  </span>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { isSafeExternalStatusUrl, type VendorHealthStatus, type VendorStatusItem } from '@/api/vendorStatus'
import { useVendorStatus } from '@/composables/useVendorStatus'

const props = defineProps<{
  platform: string
}>()

const { t, locale } = useI18n()
const { vendorsForPlatform } = useVendorStatus()

const isZh = computed(() => (locale.value || 'zh').toLowerCase().startsWith('zh'))
const matchedVendors = computed(() =>
  vendorsForPlatform(props.platform).filter((item) => isSafeExternalStatusUrl(item.url)),
)

const SHORT_NAMES: Record<string, { zh: string; en: string }> = {
  openai: { zh: 'OpenAI', en: 'OpenAI' },
  anthropic: { zh: 'Anthropic', en: 'Anthropic' },
  google_ai_studio: { zh: 'AI Studio', en: 'AI Studio' },
  google_vertex_ai: { zh: 'Vertex AI', en: 'Vertex AI' },
  google_gemini_app: { zh: 'Gemini App', en: 'Gemini App' },
  xai: { zh: 'xAI', en: 'xAI' },
  mistral: { zh: 'Mistral', en: 'Mistral' },
  cohere: { zh: 'Cohere', en: 'Cohere' },
  perplexity: { zh: 'Perplexity', en: 'Perplexity' },
  deepseek: { zh: 'DeepSeek', en: 'DeepSeek' },
  moonshot: { zh: 'Kimi', en: 'Kimi' },
  zhipu: { zh: '智谱 BigModel', en: 'BigModel' },
  aliyun: { zh: '阿里云百炼', en: 'Alibaba Cloud' },
  baidu: { zh: '百度千帆', en: 'Baidu Qianfan' },
  openrouter: { zh: 'OpenRouter', en: 'OpenRouter' },
}

function localizedName(item: VendorStatusItem): string {
  return isZh.value ? item.name_zh : item.name_en
}

function shortName(item: VendorStatusItem): string {
  const mapped = SHORT_NAMES[item.id]
  if (mapped) return isZh.value ? mapped.zh : mapped.en
  return localizedName(item)
}

function pillLabel(item: VendorStatusItem, total: number): string {
  if (total > 1) return shortName(item)
  return t('vendorStatus.platformBadge.singleLabel', { name: shortName(item) })
}

function badgeTitle(item: VendorStatusItem): string {
  const base = localizedName(item)
  if (item.incident_title && (item.status === 'degraded' || item.status === 'outage')) {
    return `${base} · ${item.incident_title}`
  }
  return `${base} · ${t(`vendorStatus.status.${item.status}`)}`
}

function dotClass(status: VendorHealthStatus): string {
  switch (status) {
    case 'operational':
      return 'bg-emerald-500'
    case 'degraded':
      return 'bg-amber-500'
    case 'outage':
      return 'bg-rose-500'
    case 'maintenance':
      return 'bg-sky-500'
    default:
      return 'bg-zinc-400'
  }
}

function pillClass(status: VendorHealthStatus): string {
  switch (status) {
    case 'outage':
      return 'border-rose-500/40 bg-rose-500/[0.09] text-rose-700 hover:bg-rose-500/15 dark:border-rose-400/35 dark:bg-rose-500/12 dark:text-rose-200 dark:hover:bg-rose-500/20'
    case 'degraded':
      return 'border-amber-500/40 bg-amber-500/[0.09] text-amber-800 hover:bg-amber-500/15 dark:border-amber-400/30 dark:bg-amber-400/10 dark:text-amber-200 dark:hover:bg-amber-400/18'
    case 'maintenance':
      return 'border-sky-500/35 bg-sky-500/[0.08] text-sky-700 hover:bg-sky-500/14 dark:border-sky-400/30 dark:bg-sky-500/12 dark:text-sky-200'
    default:
      return 'border-default bg-default text-muted hover:border-accented hover:text-highlighted'
  }
}
</script>
