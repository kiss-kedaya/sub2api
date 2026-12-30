<template>
  <Transition
    enter-active-class="transition-[transform,opacity] duration-200 ease-out"
    enter-from-class="translate-y-2 opacity-0 motion-reduce:translate-y-0"
    enter-to-class="translate-y-0 opacity-100"
    leave-active-class="transition-[transform,opacity] duration-150 ease-out"
    leave-from-class="translate-y-0 opacity-100"
    leave-to-class="translate-y-2 opacity-0 motion-reduce:translate-y-0"
  >
    <div
      v-if="visible"
      class="pointer-events-none fixed bottom-[calc(1rem+env(safe-area-inset-bottom,0px))] right-4 z-[60] max-w-[calc(100vw-2rem)]"
      role="status"
      aria-live="polite"
      data-testid="step-up-skip-notice"
    >
      <!-- Collapsed micro icon pill: stays out of the way of chart axes & table pagination -->
      <button
        v-if="collapsed"
        ref="collapsedToggle"
        type="button"
        data-testid="step-up-skip-notice-toggle"
        class="step-up-skip-pill pointer-events-auto relative z-10 inline-flex size-8 items-center justify-center rounded-full border border-default/80 bg-default/82 text-toned shadow-[0_4px_14px_-4px_rgb(15_23_42/0.14),0_1px_2px_rgb(15_23_42/0.06)] backdrop-blur-md backdrop-saturate-150 transition-[background-color,border-color,color,transform] duration-150 active:scale-95 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary motion-reduce:active:scale-100 dark:border-white/12 dark:bg-elevated/84 dark:text-default dark:shadow-[0_6px_18px_-4px_rgb(0_0_0/0.48),inset_0_1px_0_rgb(255_255_255/0.06)]"
        :title="noticeText"
        :aria-label="`${t('common.expand')} · ${noticeText}`"
        :aria-expanded="false"
        @click="setCollapsed(false)"
      >
        <UIcon name="i-kubai-shield-check" class="size-3.5 shrink-0" aria-hidden="true" />
        <span
          class="absolute right-1.5 top-1.5 size-1.5 rounded-full ring-2 ring-default dark:ring-elevated"
          :class="dotToneClass"
          aria-hidden="true"
        />
        <span class="sr-only" data-testid="step-up-skip-notice-text">
          {{ noticeText }}
        </span>
      </button>

      <!-- Expanded translucent hairline status pill with 1-click collapse toggle -->
      <div
        v-else
        class="step-up-skip-pill pointer-events-auto relative z-10 inline-flex max-w-full items-center gap-2 rounded-full border border-default/80 bg-default/82 py-1 pl-2.5 pr-1 text-[11.5px] leading-none font-medium text-toned shadow-[0_4px_16px_-4px_rgb(15_23_42/0.12),0_1px_2px_rgb(15_23_42/0.06)] backdrop-blur-md backdrop-saturate-150 dark:border-white/12 dark:bg-elevated/84 dark:text-default dark:shadow-[0_6px_20px_-4px_rgb(0_0_0/0.48),inset_0_1px_0_rgb(255_255_255/0.06)]"
      >
        <span
          class="size-1.5 shrink-0 rounded-full ring-2"
          :class="expandedDotToneClass"
          aria-hidden="true"
        />
        <UIcon name="i-kubai-shield-check" class="size-3.5 shrink-0 text-muted" aria-hidden="true" />
        <span class="min-w-0 truncate tabular-nums" data-testid="step-up-skip-notice-text">
          {{ noticeText }}
        </span>
        <button
          ref="expandedToggle"
          type="button"
          data-testid="step-up-skip-notice-toggle"
          class="step-up-skip-collapse-btn inline-flex size-5 shrink-0 items-center justify-center rounded-full text-dimmed transition-[background-color,color,transform] duration-150 active:scale-95 focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-primary motion-reduce:active:scale-100"
          :title="t('common.collapse')"
          :aria-label="t('common.collapse')"
          :aria-expanded="true"
          @click="setCollapsed(true)"
        >
          <UIcon name="i-kubai-chevron-right" class="size-3.5" aria-hidden="true" />
        </button>
      </div>
    </div>
  </Transition>
</template>

<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useStepUpSkip } from '@/composables/useStepUpSkip'

const { t } = useI18n()
const { visible, remainingSeconds, formattedRemaining } = useStepUpSkip()

const collapsed = ref(false)
const collapsedToggle = ref<HTMLButtonElement | null>(null)
const expandedToggle = ref<HTMLButtonElement | null>(null)

async function setCollapsed(next: boolean) {
  const active = typeof document !== 'undefined' ? document.activeElement : null
  const fromToggle = active === (next ? expandedToggle.value : collapsedToggle.value)
  collapsed.value = next
  await nextTick()
  // Both states mount distinct buttons; keep keyboard focus on the replacement toggle.
  if (fromToggle) (next ? collapsedToggle.value : expandedToggle.value)?.focus()
}

const noticeText = computed(() => t('stepUp.skipNotice', { time: formattedRemaining.value }))
const isExpiringSoon = computed(() => remainingSeconds.value > 0 && remainingSeconds.value <= 60)

const dotToneClass = computed(() =>
  isExpiringSoon.value
    ? 'bg-amber-500 dark:bg-amber-400'
    : 'bg-emerald-500 dark:bg-emerald-400',
)

const expandedDotToneClass = computed(() =>
  isExpiringSoon.value
    ? 'bg-amber-500 ring-amber-500/20 dark:bg-amber-400 dark:ring-amber-400/25'
    : 'bg-emerald-500 ring-emerald-500/20 dark:bg-emerald-400 dark:ring-emerald-400/25',
)

watch(visible, (nextVisible) => {
  if (!nextVisible) {
    collapsed.value = false
  }
})
</script>

<style scoped>
@media (hover: hover) and (pointer: fine) {
  button.step-up-skip-pill:hover {
    border-color: var(--ui-border-accented);
    color: var(--ui-text-highlighted);
  }

  .step-up-skip-collapse-btn:hover {
    background-color: var(--ui-bg-muted);
    color: var(--ui-text-highlighted);
  }
}

@media (prefers-reduced-transparency: reduce) {
  .step-up-skip-pill {
    background-color: var(--ui-bg);
    backdrop-filter: none;
  }

  html.dark .step-up-skip-pill {
    background-color: var(--ui-bg-elevated);
  }
}
</style>
