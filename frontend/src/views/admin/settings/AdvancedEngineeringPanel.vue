<template>
  <section
    :id="id"
    class="settings-advanced-engineering rounded-xl border border-warning/40 bg-warning/[0.03] dark:border-warning/35 dark:bg-warning/[0.04]"
  >
    <button
      type="button"
      :data-testid="toggleTestId"
      :aria-expanded="open"
      class="flex w-full cursor-pointer items-start justify-between gap-4 rounded-xl px-5 py-4 text-left transition-colors hover:bg-warning/[0.06] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-warning"
      @click="emit('update:open', !open)"
    >
      <div class="flex min-w-0 items-start gap-3">
        <span
          class="mt-0.5 inline-flex size-8 shrink-0 items-center justify-center rounded-lg bg-warning/15 text-warning"
          aria-hidden="true"
        >
          <UIcon name="i-lucide-triangle-alert" class="size-4" />
        </span>
        <div class="min-w-0">
          <div class="flex flex-wrap items-center gap-2">
            <span class="text-sm font-semibold text-highlighted">{{ title }}</span>
            <UBadge v-if="badge" color="warning" variant="subtle" size="xs">
              {{ badge }}
            </UBadge>
          </div>
          <p class="mt-0.5 text-xs leading-5 text-muted">
            {{ description }}
          </p>
        </div>
      </div>

      <span
        class="inline-flex shrink-0 items-center gap-1.5 rounded-md border border-default bg-default/80 px-2.5 py-1 text-xs font-medium text-toned"
      >
        <span>
          {{
            open
              ? t("admin.settings.advancedEngineering.collapse")
              : t("admin.settings.advancedEngineering.expand")
          }}
        </span>
        <UIcon
          name="i-lucide-chevron-down"
          :class="['size-3.5 transition-transform duration-200', open && 'rotate-180']"
        />
      </span>
    </button>

    <div
      v-show="open"
      :data-testid="contentTestId"
      class="space-y-6 border-t border-warning/25 px-5 pb-6 pt-5"
    >
      <UAlert
        color="warning"
        variant="subtle"
        icon="i-lucide-shield-alert"
        :description="warning"
      />
      <div class="flex flex-col gap-4 sm:gap-6 lg:gap-10">
        <slot />
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { useI18n } from "vue-i18n";

defineProps<{
  open: boolean;
  id?: string;
  title: string;
  description: string;
  warning: string;
  badge?: string;
  toggleTestId?: string;
  contentTestId?: string;
}>();

const emit = defineEmits<{
  (e: "update:open", value: boolean): void;
}>();

const { t } = useI18n();
</script>
