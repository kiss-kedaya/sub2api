<template>
  <div
    v-if="sections.length > 1"
    data-testid="docs-mobile-toc"
    class="sticky top-[105px] z-20 border-b border-default bg-default/92 backdrop-blur-md xl:hidden"
  >
    <div class="mx-auto max-w-[1720px] px-4 sm:px-6 lg:px-10">
      <UButton
        type="button"
        color="neutral"
        variant="ghost"
        block
        data-testid="docs-mobile-toc-toggle"
        :aria-expanded="expanded"
        aria-controls="docs-mobile-toc-list"
        class="min-h-11 justify-between gap-3 rounded-none px-0 py-2 text-left text-[13px] hover:bg-transparent"
        @click="expanded = !expanded"
      >
        <span class="flex min-w-0 items-center gap-2">
          <span class="shrink-0 font-semibold text-default">{{ t('docs.onThisPage') }}</span>
          <span v-if="activeTitle" class="text-dimmed" aria-hidden="true">/</span>
          <span v-if="activeTitle" class="truncate text-primary">{{ activeTitle }}</span>
        </span>
        <UIcon
          name="i-lucide-chevron-down"
          class="size-3.5 shrink-0 text-dimmed transition-transform duration-150 motion-reduce:transition-none"
          :class="{ 'rotate-180': expanded }"
          aria-hidden="true"
        />
      </UButton>

      <nav
        v-show="expanded"
        id="docs-mobile-toc-list"
        :aria-label="t('docs.mobileOnThisPage')"
        class="max-h-[52vh] overflow-y-auto border-t border-default pb-3 pt-2"
      >
        <ul class="space-y-0.5">
          <li v-for="item in sections" :key="item.id">
            <a
              :href="`#${item.id}`"
              class="block rounded-lg px-3 py-2 text-[13.5px] transition-colors"
              :class="activeId === item.id
                ? 'bg-primary/10 font-medium text-primary'
                : 'text-muted hover:bg-muted hover:text-highlighted'"
              :aria-current="activeId === item.id ? 'location' : undefined"
              @click.prevent="onSelect(item.id)"
            >
              {{ item.title }}
            </a>
          </li>
        </ul>
      </nav>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

export interface MobileTocSection {
  id: string
  title: string
}

const props = defineProps<{
  sections: MobileTocSection[]
  activeId: string
}>()

const emit = defineEmits<{
  select: [id: string]
}>()

const { t } = useI18n()
const expanded = ref(false)

const activeTitle = computed(() => {
  const hit = props.sections.find((s) => s.id === props.activeId)
  return hit?.title ?? props.sections[0]?.title ?? ''
})

function onSelect(id: string) {
  expanded.value = false
  emit('select', id)
}

watch(
  () => props.sections,
  () => {
    expanded.value = false
  },
)
</script>
