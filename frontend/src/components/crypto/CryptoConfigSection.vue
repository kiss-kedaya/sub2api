<template>
  <section
    :id="sectionId"
    :data-testid="testId"
    class="crypto-config-section scroll-mt-24 min-w-0 max-w-full rounded-xl border border-default bg-default/95 shadow-xs transition-colors"
  >
    <UCollapsible v-model:open="isOpen" :unmount-on-hide="false">
      <button
        type="button"
        :data-testid="toggleTestId"
        :aria-expanded="isOpen"
        class="crypto-config-section__trigger group flex w-full min-w-0 items-center justify-between gap-3 rounded-xl px-4 py-3.5 text-left transition-colors hover:bg-elevated/45 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary/50 sm:px-5 sm:py-4"
      >
        <span class="flex min-w-0 flex-1 items-start gap-3">
          <span
            v-if="icon"
            class="mt-0.5 flex size-9 shrink-0 items-center justify-center rounded-lg border border-default/80 bg-primary/10 text-primary"
            aria-hidden="true"
          >
            <UIcon :name="icon" class="size-4.5" />
          </span>
          <span class="min-w-0 flex-1">
            <span class="flex flex-wrap items-center gap-x-2 gap-y-1">
              <span class="text-sm font-semibold text-highlighted">{{ title }}</span>
              <UBadge
                v-for="(badge, idx) in badges"
                :key="`${idx}-${badge.label}`"
                :color="badge.color ?? 'neutral'"
                variant="subtle"
                size="xs"
                class="tabular-nums"
              >
                {{ badge.label }}
              </UBadge>
              <slot name="badges" />
            </span>
            <span v-if="description" class="mt-0.5 block text-xs leading-relaxed text-muted">
              {{ description }}
            </span>
          </span>
        </span>
        <UIcon
          name="i-lucide-chevron-down"
          class="size-4 shrink-0 text-muted transition-transform duration-200"
          :class="{ 'rotate-180': isOpen }"
          aria-hidden="true"
        />
      </button>

      <template #content>
        <div class="crypto-config-section__body min-w-0 max-w-full border-t border-default/80 px-4 py-4 sm:px-5 sm:py-5">
          <slot />
        </div>
      </template>
    </UCollapsible>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'

export interface ConfigSectionBadge {
  label: string
  color?: 'primary' | 'success' | 'warning' | 'error' | 'neutral' | 'info'
}

const props = withDefaults(
  defineProps<{
    open: boolean
    title: string
    description?: string
    icon?: string
    badges?: ConfigSectionBadge[]
    sectionId?: string
    testId?: string
    toggleTestId?: string
  }>(),
  {
    description: '',
    icon: '',
    badges: () => [],
    sectionId: undefined,
    testId: undefined,
    toggleTestId: undefined
  }
)

const emit = defineEmits<{
  'update:open': [value: boolean]
}>()

const isOpen = computed({
  get: () => props.open,
  set: (value: boolean) => emit('update:open', value)
})
</script>
