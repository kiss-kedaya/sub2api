<template>
  <nav class="grid" :class="gridClass" :aria-label="label">
    <!-- data-no-lift lands on UPageCard's stretched <a>: the console's press-feedback
         transform (style.css) would otherwise make that zero-width anchor the containing
         block of its `absolute inset-0` overlay, collapsing the click target to nothing
         and leaving the card itself unclickable. -->
    <UPageCard
      v-for="item in items"
      :key="item.to"
      :to="item.to"
      :icon="item.icon"
      :title="item.label"
      :description="item.description"
      variant="outline"
      :ui="resolveLinkUi(item)"
      :data-primary="item.primary ? 'true' : undefined"
      data-no-lift
    >
      <UBadge
        v-if="hasBadge(item)"
        :color="item.badgeColor || 'primary'"
        variant="subtle"
        size="xs"
        class="ml-auto shrink-0 rounded-sm tabular-nums"
      >
        {{ item.badge }}
      </UBadge>
    </UPageCard>
  </nav>
</template>

<script setup lang="ts">
// Quick actions as quiet matte-carbon command cards: squircle icon plate, title (+ optional
// badge and muted hint), clean hover elevation, and full-card stretched anchor target.
import { computed } from 'vue'
import type { DashboardQuickLink } from './dashboardUi'

const props = defineProps<{
  items: DashboardQuickLink[]
  label: string
}>()

const hasBadge = (item: DashboardQuickLink) =>
  item.badge !== undefined && item.badge !== null && item.badge !== ''

const hasDetails = computed(() =>
  props.items.some((item) => Boolean(item.description) || hasBadge(item))
)

const gridClass = computed(() => {
  if (hasDetails.value) {
    if (props.items.length <= 3 || props.items.length === 6) return 'grid-cols-1 gap-2 sm:grid-cols-2 sm:gap-3 lg:grid-cols-3'
    return 'grid-cols-2 gap-2 sm:gap-3 lg:grid-cols-4'
  }
  if (props.items.length === 6) return 'grid-cols-2 gap-2 sm:gap-3 lg:grid-cols-3 xl:grid-cols-6'
  return props.items.length > 4 ? 'grid-cols-2 gap-2 sm:gap-3 lg:grid-cols-5' : 'grid-cols-2 gap-2 sm:gap-3 lg:grid-cols-4'
})

const baseRoot =
  'group min-w-0 bg-default ring-default transition-colors duration-150 hover:bg-elevated/65 hover:ring-accented dark:shadow-[inset_0_1px_0_rgb(255_255_255/0.035)] has-[:focus-visible]:outline-2 has-[:focus-visible]:outline-offset-2 has-[:focus-visible]:outline-primary'

const linkUi = {
  // UPageCard's only focusable node is the zero-size stretched <a>, so keyboard focus
  // has to be painted on the card itself; Tab must land somewhere visible (#400).
  root: baseRoot,
  container: 'flex-row lg:flex items-center gap-2 sm:gap-3 p-3 sm:p-4 min-w-0 w-full',
  wrapper: 'flex-row items-center gap-2 sm:gap-3 min-w-0 flex-1 overflow-hidden',
  leading: 'mb-0 inline-flex size-8 shrink-0 items-center justify-center rounded-lg bg-elevated/70 text-toned transition-colors group-hover:bg-accented/75 group-hover:text-highlighted',
  leadingIcon: 'size-4 text-current',
  body: 'min-w-0 flex-1 overflow-hidden',
  title: 'truncate text-sm font-medium text-highlighted',
  description: 'mt-0.5 hidden truncate text-nowrap text-xs text-muted sm:line-clamp-1',
}

const primaryLinkUi = {
  ...linkUi,
  root: `${baseRoot} ring-primary/35 bg-primary/[0.06] hover:bg-primary/[0.1] hover:ring-primary/50`,
  leading: 'mb-0 inline-flex size-8 shrink-0 items-center justify-center rounded-lg bg-primary/12 text-primary',
  leadingIcon: 'size-4 text-primary',
}

const resolveLinkUi = (item: DashboardQuickLink) => (item.primary ? primaryLinkUi : linkUi)
</script>
