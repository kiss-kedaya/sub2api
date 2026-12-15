<template>
  <Teleport to="body">
    <div
      v-if="open"
      data-testid="docs-search-modal"
      class="docs-search-enter fixed inset-0 z-50 flex items-start justify-center bg-[rgb(9_9_11/0.52)] px-4 pt-[10vh] backdrop-blur-xs"
      role="dialog"
      aria-modal="true"
      :aria-label="t('docs.searchModalTitle')"
      @click.self="emit('close')"
    >
        <div
          class="flex max-h-[74vh] w-full max-w-2xl flex-col overflow-hidden rounded-2xl border border-default bg-default shadow-(--app-shadow-dialog) dark:border-accented/85"
          @keydown.down.prevent="moveSelection(1)"
          @keydown.up.prevent="moveSelection(-1)"
          @keydown.enter.prevent="openSelected"
          @keydown.escape.prevent="emit('close')"
        >
          <!-- Search input bar -->
          <div class="flex items-center gap-3 border-b border-default px-4 py-3.5">
            <UIcon name="i-lucide-search" class="size-4 shrink-0 text-primary" aria-hidden="true" />
            <input
              ref="inputRef"
              v-model="query"
              data-testid="docs-search-modal-input"
              type="search"
              name="docs-modal-search"
              autocomplete="off"
              autocorrect="off"
              autocapitalize="off"
              spellcheck="false"
              data-lpignore="true"
              data-1p-ignore="true"
              data-bwignore="true"
              data-form-type="other"
              :placeholder="t('docs.searchModalPlaceholder')"
              :aria-label="t('docs.searchModalPlaceholder')"
              class="min-w-0 flex-1 bg-transparent text-[15px] text-highlighted outline-hidden placeholder:text-dimmed"
            />
            <UButton
              v-if="query"
              type="button"
              color="neutral"
              variant="ghost"
              size="xs"
              icon="i-lucide-x"
              data-testid="docs-search-modal-clear"
              :aria-label="t('docs.searchClear')"
              :title="t('docs.searchClear')"
              class="shrink-0 rounded-lg"
              @mousedown.prevent
              @click="clearQuery"
            >
              {{ t('docs.searchClear') }}
            </UButton>
            <UButton
              type="button"
              color="neutral"
              variant="ghost"
              size="xs"
              data-testid="docs-search-modal-close"
              :aria-label="t('docs.searchKeyClose')"
              class="shrink-0 p-0 hover:bg-transparent"
              @click="emit('close')"
            >
              <UKbd value="ESC" size="sm" variant="outline" />
            </UButton>
          </div>

          <!-- Results list -->
          <div ref="listRef" class="min-h-0 flex-1 overflow-y-auto p-2.5">
            <div v-if="!query.trim()" class="px-2 pb-1.5 pt-1 text-[11.5px] font-semibold uppercase tracking-wide text-dimmed">
              {{ t('docs.searchQuickLinks') }}
            </div>
            <div v-else-if="results.length" class="px-2 pb-1.5 pt-1 text-[11.5px] font-medium text-dimmed">
              {{ t('docs.searchMatchCount', { count: results.length }) }}
            </div>

            <ul v-if="results.length" role="listbox" class="space-y-1">
              <li v-for="(item, idx) in results" :key="item.key" role="option" :aria-selected="idx === selectedIndex">
                <button
                  type="button"
                  :data-search-result-index="idx"
                  :data-testid="`docs-search-result-${idx}`"
                  class="flex w-full items-start gap-3 rounded-xl px-3.5 py-2.5 text-left transition-colors focus-visible:outline-2 focus-visible:outline-primary"
                  :class="idx === selectedIndex
                    ? 'bg-primary/10 text-highlighted ring-1 ring-inset ring-primary/25'
                    : 'text-default hover:bg-muted'"
                  @mouseenter="selectedIndex = idx"
                  @click="selectItem(item)"
                >
                  <span
                    class="mt-0.5 flex h-7 w-7 shrink-0 items-center justify-center rounded-lg border text-xs"
                    :class="idx === selectedIndex
                      ? 'border-primary/25 bg-default text-primary'
                      : 'border-default bg-muted text-dimmed'"
                  >
                    <UIcon :name="item.sectionId ? 'i-lucide-link' : 'i-lucide-file-text'" class="size-3.5" aria-hidden="true" />
                  </span>
                  <div class="min-w-0 flex-1">
                    <div class="flex flex-wrap items-center gap-1.5 text-[11.5px] text-dimmed">
                      <span>{{ t(`docs.category.${item.category}`) }}</span>
                      <span aria-hidden="true">›</span>
                      <span class="truncate">{{ item.pageTitle }}</span>
                      <span
                        v-if="item.endpoint"
                        class="ml-auto shrink-0 rounded bg-elevated px-1.5 py-0.5 font-mono text-[10.5px] text-toned"
                      >
                        {{ item.endpoint }}
                      </span>
                    </div>
                    <p class="mt-0.5 truncate text-[14px] font-semibold text-highlighted">
                      <template v-for="(seg, sIdx) in splitHighlightSegments(item.heading, query)" :key="sIdx">
                        <mark v-if="seg.match" class="rounded bg-primary/15 px-0.5 text-primary">{{ seg.text }}</mark>
                        <template v-else>{{ seg.text }}</template>
                      </template>
                    </p>
                    <p v-if="item.excerpt" class="mt-0.5 line-clamp-2 text-[12.5px] leading-5 text-muted">
                      <template v-for="(seg, sIdx) in splitHighlightSegments(item.excerpt, query)" :key="sIdx">
                        <mark v-if="seg.match" class="rounded bg-primary/15 px-0.5 text-primary">{{ seg.text }}</mark>
                        <template v-else>{{ seg.text }}</template>
                      </template>
                    </p>
                  </div>
                  <UIcon
                    name="i-lucide-arrow-right"
                    class="mt-2 size-3.5 shrink-0 transition-opacity"
                    :class="idx === selectedIndex ? 'text-primary opacity-100' : 'opacity-0'"
                    aria-hidden="true"
                  />
                </button>
              </li>
            </ul>

            <div v-else class="flex flex-col items-center justify-center py-12 text-center">
              <UIcon name="i-lucide-search" class="size-7 text-dimmed/60" aria-hidden="true" />
              <p class="mt-3 text-sm font-medium text-toned">{{ t('docs.noResults') }}</p>
              <p class="mt-1 text-xs text-dimmed">{{ t('docs.searchEmptyHint') }}</p>
            </div>
          </div>

          <!-- Footer keyboard legend (VitePress / DocSearch style) -->
          <div class="flex flex-wrap items-center justify-between gap-3 border-t border-default bg-muted/75 px-4 py-2.5 text-[11.5px] text-muted">
            <div class="flex items-center gap-3.5">
              <span class="inline-flex items-center gap-1">
                <UKbd value="↑" size="sm" variant="outline" />
                <UKbd value="↓" size="sm" variant="outline" />
                <span>{{ t('docs.searchKeyNavigate') }}</span>
              </span>
              <span class="inline-flex items-center gap-1">
                <UKbd value="↵" size="sm" variant="outline" />
                <span>{{ t('docs.searchKeyOpen') }}</span>
              </span>
              <span class="inline-flex items-center gap-1">
                <UKbd value="ESC" size="sm" variant="outline" />
                <span>{{ t('docs.searchKeyClose') }}</span>
              </span>
            </div>
          </div>
        </div>
      </div>
  </Teleport>
</template>

<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { DocsCategory, DocsPage } from '@/data/apiDocs'
import { splitHighlightSegments } from '@/utils/docsHighlight'

export interface DocsSearchHit {
  key: string
  pageId: string
  sectionId?: string
  category: DocsCategory
  pageTitle: string
  heading: string
  excerpt: string
  endpoint?: string
  score: number
}

const props = defineProps<{
  open: boolean
  pages: DocsPage[]
}>()

const emit = defineEmits<{
  close: []
  select: [payload: { pageId: string; sectionId?: string }]
}>()

const { t } = useI18n()
const inputRef = ref<HTMLInputElement | null>(null)
const listRef = ref<HTMLElement | null>(null)
const query = ref('')
const selectedIndex = ref(0)

const QUICK_LINK_IDS = ['quick-start', 'agent-setup', 'authentication', 'streaming', 'image-generation', 'key-self-service']

function buildExcerpt(haystack: string, terms: string[]): string {
  const clean = haystack.replace(/\s+/g, ' ').trim()
  if (!clean) return ''
  const lower = clean.toLowerCase()
  const idx = terms.map((term) => lower.indexOf(term)).filter((i) => i >= 0).sort((a, b) => a - b)[0] ?? -1
  if (idx < 0 || clean.length <= 130) return clean.slice(0, 140)
  const start = Math.max(0, idx - 36)
  const end = Math.min(clean.length, start + 132)
  return `${start > 0 ? '…' : ''}${clean.slice(start, end)}${end < clean.length ? '…' : ''}`
}

const results = computed<DocsSearchHit[]>(() => {
  const trimmed = query.value.trim().toLowerCase()
  if (!trimmed) {
    const picked: DocsSearchHit[] = []
    for (const id of QUICK_LINK_IDS) {
      const p = props.pages.find((entry) => entry.id === id)
      if (!p) continue
      picked.push({
        key: `quick-${p.id}`,
        pageId: p.id,
        category: p.category,
        pageTitle: p.title,
        heading: p.title,
        excerpt: p.description,
        score: 100,
      })
    }
    return picked.length ? picked : props.pages.slice(0, 6).map((p) => ({
      key: `quick-${p.id}`,
      pageId: p.id,
      category: p.category,
      pageTitle: p.title,
      heading: p.title,
      excerpt: p.description,
      score: 100,
    }))
  }

  const terms = trimmed.split(/\s+/).filter(Boolean)
  const hits: DocsSearchHit[] = []

  for (const p of props.pages) {
    const pageText = `${p.title} ${p.description} ${(p.summaryCards || []).map((c) => `${c.title} ${c.subtitle} ${c.path || ''}`).join(' ')}`.toLowerCase()
    if (terms.every((term) => pageText.includes(term))) {
      const titleLower = p.title.toLowerCase()
      const titleHit = terms.every((term) => titleLower.includes(term))
      hits.push({
        key: `page-${p.id}`,
        pageId: p.id,
        category: p.category,
        pageTitle: p.title,
        heading: p.title,
        excerpt: buildExcerpt(p.description, terms),
        score: titleHit ? 120 : 80,
      })
    }

    for (const s of p.sections) {
      const endpointText = s.endpoint ? `${s.endpoint.method} ${s.endpoint.path}` : ''
      const fieldsText = (s.fields || []).map((f) => `${f.name} ${f.type} ${f.description}`).join(' ')
      const bodyText = [
        ...(s.paragraphs || []),
        s.note || '',
        fieldsText,
        ...(s.links || []).map((l) => l.label),
      ].join(' ')
      const fullLower = `${p.title} ${s.title} ${endpointText} ${bodyText}`.toLowerCase()
      if (!terms.every((term) => fullLower.includes(term))) continue

      const sectionTitleLower = s.title.toLowerCase()
      const endpointLower = endpointText.toLowerCase()
      let score = 40
      if (terms.every((term) => endpointLower.includes(term)) && endpointText) score = 115
      else if (terms.every((term) => sectionTitleLower.includes(term))) score = 100
      else if (terms.some((term) => fieldsText.toLowerCase().includes(term))) score = 70

      hits.push({
        key: `sec-${p.id}-${s.id}`,
        pageId: p.id,
        sectionId: s.id,
        category: p.category,
        pageTitle: p.title,
        heading: s.title,
        excerpt: buildExcerpt(bodyText || p.description, terms),
        endpoint: endpointText || undefined,
        score,
      })
    }
  }

  return hits.sort((a, b) => b.score - a.score).slice(0, 14)
})

watch(query, () => {
  selectedIndex.value = 0
})

watch(
  () => props.open,
  async (isOpen) => {
    if (isOpen) {
      selectedIndex.value = 0
      await nextTick()
      inputRef.value?.focus()
      inputRef.value?.select()
    }
  },
)

function moveSelection(delta: number) {
  if (!results.value.length) return
  selectedIndex.value = (selectedIndex.value + delta + results.value.length) % results.value.length
  void nextTick(() => {
    const el = listRef.value?.querySelector(`[data-search-result-index="${selectedIndex.value}"]`)
    if (el instanceof HTMLElement && typeof el.scrollIntoView === 'function') {
      el.scrollIntoView({ block: 'nearest' })
    }
  })
}

function clearQuery() {
  query.value = ''
  inputRef.value?.focus()
}

function selectItem(item: DocsSearchHit) {
  emit('select', { pageId: item.pageId, sectionId: item.sectionId })
  emit('close')
}

function openSelected() {
  const item = results.value[selectedIndex.value]
  if (item) selectItem(item)
}
</script>

<style scoped>
.docs-search-enter {
  animation: docs-search-in 130ms ease-out both;
}
@keyframes docs-search-in {
  from {
    opacity: 0;
  }
  to {
    opacity: 1;
  }
}
@media (prefers-reduced-motion: reduce) {
  .docs-search-enter {
    animation: none;
  }
}
</style>
