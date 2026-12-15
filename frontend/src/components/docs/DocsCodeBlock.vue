<template>
  <div class="docs-code my-6 overflow-hidden rounded-2xl border border-default bg-muted/65 shadow-2xs dark:border-accented/85 dark:bg-muted">
    <!-- Code Group Header (VitePress / Rspress / Starlight style) -->
    <div class="flex min-h-11 items-center justify-between gap-2 border-b border-default bg-elevated/75 px-3">
      <div class="flex min-w-0 items-center gap-0.5 overflow-x-auto" role="tablist" :aria-label="title">
        <template v-if="languages.length > 1">
          <UButton
            v-for="lang in languages"
            :key="lang"
            type="button"
            role="tab"
            color="neutral"
            variant="ghost"
            size="sm"
            :aria-selected="activeLanguage === lang"
            :aria-pressed="activeLanguage === lang"
            class="relative min-h-11 shrink-0 rounded-none px-3 font-mono text-[12.5px] hover:bg-transparent"
            :class="activeLanguage === lang
              ? 'font-semibold text-primary hover:text-primary'
              : 'text-muted hover:text-highlighted'"
            @click="emit('select-language', lang)"
          >{{ languageLabels[lang] }}<span
            v-if="activeLanguage === lang"
            class="absolute inset-x-2 bottom-0 h-[2px] rounded-full bg-primary"
            aria-hidden="true"
          /></UButton>
        </template>
        <div v-else class="flex items-center gap-2 px-1.5 py-2">
          <span class="h-2 w-2 rounded-full bg-accented" aria-hidden="true" />
          <span class="font-mono text-[12px] font-medium text-toned">
            {{ filename || languageLabels[activeLanguage] }}
          </span>
        </div>
      </div>

      <div class="flex shrink-0 items-center gap-1">
        <span
          v-if="synced && languages.length > 1"
          class="hidden items-center gap-1 rounded-full bg-primary/10 px-2 py-0.5 text-[10.5px] font-medium text-primary md:inline-flex"
          :title="t('docs.codeTabsSyncedHint')"
        >
          <UIcon name="i-lucide-refresh-cw" class="size-3" aria-hidden="true" />
          <span>{{ t('docs.codeTabsSynced') }}</span>
        </span>

        <UButton
          type="button"
          :color="wrapLines ? 'primary' : 'neutral'"
          :variant="wrapLines ? 'soft' : 'ghost'"
          size="xs"
          square
          icon="i-lucide-wrap-text"
          class="h-8 w-8 justify-center rounded-lg"
          :title="t('docs.toggleWrap')"
          :aria-label="t('docs.toggleWrap')"
          :aria-pressed="wrapLines"
          @click="wrapLines = !wrapLines"
        />

        <UButton
          type="button"
          :color="copied ? 'success' : 'neutral'"
          :variant="copied ? 'soft' : 'ghost'"
          size="xs"
          :icon="copied ? 'i-lucide-check' : 'i-lucide-copy'"
          :data-testid="`docs-copy-${sectionId}`"
          class="min-h-8 rounded-lg px-2.5 text-xs font-medium"
          :title="t('docs.copy')"
          :aria-label="t('docs.copy')"
          @click="emit('copy')"
        >
          <span class="hidden sm:inline">{{ copied ? t('docs.copied') : t('docs.copy') }}</span>
        </UButton>
      </div>
    </div>

    <!-- Tokenized Syntax-Highlighted Code Area (zero v-html, optional line numbers) -->
    <div class="overflow-x-auto">
      <pre
        class="docs-code-pre m-0 p-4.5 font-mono text-[13px] leading-[1.72] text-default"
        :class="wrapLines ? 'whitespace-pre-wrap break-all' : 'whitespace-pre'"
      ><code><span
        v-for="(lineTokens, lineIdx) in tokenizedLines"
        :key="lineIdx"
        class="docs-code-line block"
      ><span
        v-if="showLineNumbers"
        class="mr-4 inline-block w-6 select-none text-right text-[11.5px] tabular-nums text-dimmed/75"
        aria-hidden="true"
      >{{ lineIdx + 1 }}</span><span
        v-for="(tok, tokIdx) in lineTokens"
        :key="tokIdx"
        :class="tokenClass(tok.kind)"
      >{{ tok.text }}</span>{{ lineIdx < tokenizedLines.length - 1 ? '\n' : '' }}</span></code></pre>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import type { DocsLanguage } from '@/data/apiDocs'
import { tokenizeDocsCode, type DocsCodeTokenKind } from '@/utils/docsHighlight'

const props = withDefaults(
  defineProps<{
    sectionId: string
    title: string
    languages: DocsLanguage[]
    activeLanguage: DocsLanguage
    code: string
    copied?: boolean
    synced?: boolean
    filename?: string
  }>(),
  {
    copied: false,
    synced: false,
    filename: '',
  },
)

const emit = defineEmits<{
  'select-language': [language: DocsLanguage]
  copy: []
}>()

const { t } = useI18n()
const wrapLines = ref(false)

const languageLabels: Record<DocsLanguage, string> = {
  curl: 'cURL',
  python: 'Python',
  node: 'Node.js',
  json: 'JSON',
  toml: 'TOML',
  shell: 'Shell',
}

const tokenizedLines = computed(() => tokenizeDocsCode(props.code, props.activeLanguage))
const showLineNumbers = computed(() => tokenizedLines.value.length >= 4)

function tokenClass(kind: DocsCodeTokenKind): string {
  switch (kind) {
    case 'comment':
      return 'italic text-dimmed'
    case 'keyword':
      return 'font-medium text-violet-700 dark:text-violet-400'
    case 'string':
      return 'text-success'
    case 'url':
      return 'text-primary'
    case 'number':
      return 'text-warning'
    case 'key':
      return 'text-info'
    case 'flag':
      return 'text-violet-600 dark:text-violet-300'
    case 'var':
      return 'text-error'
    case 'plain':
    default:
      return ''
  }
}
</script>
