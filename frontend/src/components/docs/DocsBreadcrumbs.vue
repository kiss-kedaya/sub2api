<template>
  <div
    data-testid="docs-breadcrumbs"
    class="mb-4 flex flex-wrap items-center justify-between gap-2 text-[13px] text-muted"
  >
    <UBreadcrumb
      :items="breadcrumbItems"
      :aria-label="t('docs.breadcrumbsLabel')"
      separator-icon="i-lucide-chevron-right"
      class="min-w-0"
      :ui="{
        list: 'flex flex-wrap items-center gap-1.5',
        item: 'min-w-0',
        link: 'text-[13px] transition-colors',
        linkLeadingIcon: 'size-3.5 shrink-0',
        separatorIcon: 'size-3.5 shrink-0 text-dimmed',
      }"
    />

    <UBadge
      v-if="readingMinutes > 0"
      color="neutral"
      variant="subtle"
      size="sm"
      icon="i-lucide-clock"
      class="shrink-0 rounded-full font-normal tabular-nums text-muted"
      data-testid="docs-reading-time"
    >
      {{ t('docs.readingTime', { minutes: readingMinutes }) }}
    </UBadge>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { RouteLocationRaw } from 'vue-router'
import type { BreadcrumbItem } from '@nuxt/ui'

const props = withDefaults(
  defineProps<{
    homeLocation: RouteLocationRaw
    categoryLocation: RouteLocationRaw
    categoryLabel: string
    pageTitle: string
    pageLocation?: RouteLocationRaw
    subPageLabel?: string
    readingMinutes?: number
  }>(),
  {
    pageLocation: undefined,
    subPageLabel: '',
    readingMinutes: 0,
  },
)

const { t } = useI18n()

const breadcrumbItems = computed<BreadcrumbItem[]>(() => {
  const items: BreadcrumbItem[] = [
    {
      icon: 'i-lucide-house',
      to: props.homeLocation,
      'aria-label': t('docs.title'),
      class: 'rounded-md px-1 py-0.5 text-muted hover:text-highlighted',
    },
    {
      label: props.categoryLabel,
      to: props.categoryLocation,
      'data-testid': 'docs-breadcrumb-category',
      class: 'rounded-md px-1 py-0.5 font-medium text-primary hover:bg-primary/10',
    },
  ]

  if (props.pageTitle) {
    if (props.subPageLabel && props.pageLocation) {
      items.push({
        label: props.pageTitle,
        to: props.pageLocation,
        class: 'max-w-[14rem] truncate rounded-md px-1 py-0.5 text-toned hover:text-highlighted sm:max-w-xs',
      })
    } else {
      items.push({
        label: props.pageTitle,
        active: true,
        class: 'max-w-[14rem] truncate font-medium text-highlighted sm:max-w-xs',
      })
    }
  }

  if (props.subPageLabel) {
    items.push({
      label: props.subPageLabel,
      active: true,
      class: 'max-w-[14rem] truncate font-medium text-highlighted sm:max-w-xs',
    })
  }

  return items
})
</script>
