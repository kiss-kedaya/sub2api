<template>
  <nav class="grid grid-cols-2 gap-3" :class="items.length > 4 ? 'lg:grid-cols-5' : 'lg:grid-cols-4'" :aria-label="label">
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
      variant="outline"
      :ui="item.primary ? primaryLinkUi : linkUi"
      :data-primary="item.primary ? 'true' : undefined"
      data-no-lift
    />
  </nav>
</template>

<script setup lang="ts">
// Quick actions as quiet link cards: icon and label on one line, hover tint, no box art.
import type { DashboardQuickLink } from './dashboardUi'

defineProps<{
  items: DashboardQuickLink[]
  label: string
}>()

const linkUi = {
  // UPageCard's only focusable node is the zero-size stretched <a>, so keyboard focus
  // has to be painted on the card itself; Tab must land somewhere visible (#400).
  root: 'has-[:focus-visible]:outline-2 has-[:focus-visible]:outline-offset-2 has-[:focus-visible]:outline-primary',
  container: 'flex-row lg:flex items-center gap-3 p-3 sm:p-3',
  wrapper: 'flex-row items-center gap-3 min-w-0',
  leading: 'mb-0',
  leadingIcon: 'size-4 text-muted',
  body: 'min-w-0',
  title: 'truncate text-sm font-medium text-highlighted',
}

const primaryLinkUi = {
  ...linkUi,
  root: `${linkUi.root} ring-primary/35 bg-primary/5`,
  leadingIcon: 'size-4 text-primary',
}
</script>
