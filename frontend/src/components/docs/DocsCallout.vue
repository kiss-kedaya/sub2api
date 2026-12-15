<template>
  <aside
    :data-testid="testId"
    class="docs-callout my-6 overflow-hidden rounded-xl border border-l-[3px] px-4.5 py-3.5 text-[14.5px] leading-7"
    :class="toneClasses.container"
    :role="tone === 'warning' || tone === 'danger' ? 'alert' : 'note'"
  >
    <div class="mb-1 flex items-center gap-2 text-[12.5px] font-semibold uppercase tracking-[0.04em]" :class="toneClasses.heading">
      <UIcon :name="toneClasses.icon" class="size-3.5 shrink-0" aria-hidden="true" />
      <span>{{ resolvedTitle }}</span>
    </div>
    <div class="text-[14.5px] leading-7" :class="toneClasses.body">
      <slot />
    </div>
  </aside>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

export type DocsCalloutTone = 'info' | 'tip' | 'warning' | 'danger'

const props = withDefaults(
  defineProps<{
    tone?: DocsCalloutTone
    title?: string
    testId?: string
  }>(),
  {
    tone: 'info',
    title: '',
    testId: undefined,
  },
)

const { t } = useI18n()

const toneClasses = computed(() => {
  switch (props.tone) {
    case 'tip':
      return {
        icon: 'i-lucide-lightbulb',
        container: 'border-success/25 border-l-success bg-success/10',
        heading: 'text-success',
        body: 'text-default',
        defaultKey: 'docs.calloutTip',
      }
    case 'warning':
      return {
        icon: 'i-lucide-triangle-alert',
        container: 'border-warning/30 border-l-warning bg-warning/10',
        heading: 'text-warning',
        body: 'text-default',
        defaultKey: 'docs.calloutWarning',
      }
    case 'danger':
      return {
        icon: 'i-lucide-circle-alert',
        container: 'border-error/30 border-l-error bg-error/10',
        heading: 'text-error',
        body: 'text-default',
        defaultKey: 'docs.calloutDanger',
      }
    case 'info':
    default:
      return {
        icon: 'i-lucide-info',
        container: 'border-primary/25 border-l-primary bg-primary/10',
        heading: 'text-primary',
        body: 'text-default',
        defaultKey: 'docs.calloutNote',
      }
  }
})

const resolvedTitle = computed(() => props.title || t(toneClasses.value.defaultKey))
</script>
