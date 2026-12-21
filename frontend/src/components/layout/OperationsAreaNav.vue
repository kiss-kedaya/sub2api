<template>
  <nav v-if="area && area.id !== 'overview'" class="operations-area-nav w-full px-4 pt-4 sm:px-6" :aria-label="t(area.labelKey)">
    <div class="mx-auto w-full max-w-[1440px] min-w-0">
    <div class="mb-2 flex min-w-0 items-center gap-1.5 text-xs text-muted">
      <RouterLink
        to="/admin/ops-center"
        class="inline-flex shrink-0 items-center gap-1 rounded-md px-1 py-0.5 transition-colors hover:text-highlighted"
      >
        <UIcon name="i-lucide-gauge" class="size-3.5 shrink-0 text-dimmed" aria-hidden="true" />
        <span>{{ t('opsCenter.title') }}</span>
      </RouterLink>
      <UIcon name="i-lucide-chevron-right" class="size-3 shrink-0 text-dimmed" aria-hidden="true" />
      <span class="truncate font-medium text-default">{{ t(area.labelKey) }}</span>
    </div>
    <div
      ref="tabs"
      class="operations-area-tabs flex w-fit max-w-full items-center gap-1 overflow-x-auto scrollbar-hide rounded-xl border border-default bg-muted/85 p-1 dark:bg-default"
    >
      <RouterLink
        v-for="item in area.items"
        :key="item.path"
        :to="item.path"
        :aria-current="isOperationsPageActive(item.path, route.path) ? 'page' : undefined"
        class="operations-area-tab inline-flex h-8 shrink-0 items-center whitespace-nowrap rounded-lg px-3 text-[13px] font-medium transition-colors focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
        :class="isOperationsPageActive(item.path, route.path)
          ? 'bg-default text-highlighted shadow-xs ring-1 ring-inset ring-default dark:bg-elevated dark:ring-white/[0.06]'
          : 'text-muted hover:bg-elevated/60 hover:text-highlighted'"
      >
        {{ t(item.labelKey) }}
      </RouterLink>
    </div>
    </div>
  </nav>
</template>

<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { RouterLink, useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { isOperationsPageActive, useOperationsNavigation } from '@/components/admin/operations/opsNavigation'

const { t } = useI18n()
const route = useRoute()
const areas = useOperationsNavigation()
const tabs = ref<HTMLElement | null>(null)
const area = computed(() => areas.value.find(candidate => candidate.items.some(item => isOperationsPageActive(item.path, route.path))))
watch([() => route.path, area], async () => {
  await nextTick()
  tabs.value?.querySelector<HTMLElement>('[aria-current="page"]')?.scrollIntoView({ block: 'nearest', inline: 'nearest' })
}, { immediate: true, flush: 'post' })
</script>

<style scoped>
@media (pointer: coarse) {
  .operations-area-tab {
    min-height: 2.5rem;
  }
}
</style>
