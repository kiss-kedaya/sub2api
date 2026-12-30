<template>
  <div class="sidebar-brand" :class="{ 'sidebar-brand--collapsed': collapsed }">
    <div v-if="!collapsed" class="sidebar-brand-meta">
      <router-link
        :to="to"
        class="sidebar-brand-link sidebar-brand-title-link"
        :title="parsed.fullText"
        :aria-label="parsed.fullText"
        @click="$emit('navigate')"
      >
        <span
          class="sidebar-brand-title"
          :class="[
            `sidebar-brand-title--${parsed.size}`,
            {
              'sidebar-brand-title--domain': parsed.isDomain,
              'sidebar-brand-title--cjk': parsed.isCjkPrimary,
            },
          ]"
          :data-brand-size="parsed.size"
          :data-brand-script="parsed.isCjkPrimary ? 'cjk' : 'latin'"
        >
          <span class="sidebar-brand-stem">{{ parsed.stem }}</span>
          <span v-if="parsed.isDomain" class="sidebar-brand-tld">{{ parsed.suffix }}</span>
        </span>
      </router-link>
    </div>
    <router-link
      v-else
      :to="to"
      class="sidebar-brand-link sidebar-brand-home-link rounded-xl"
      :title="parsed.fullText"
      :aria-label="parsed.fullText"
      @click="$emit('navigate')"
    >
      <span
        class="sidebar-brand-monogram"
        :class="{ 'sidebar-brand-monogram--cjk': parsed.isCjkMonogram }"
        aria-hidden="true"
      >
        {{ parsed.monogram }}
      </span>
    </router-link>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { parseBrandWordmark } from '@/utils/brandWordmark'

const props = defineProps<{
  name: string
  to: string
  collapsed?: boolean
}>()

defineEmits<{
  navigate: []
}>()

const parsed = computed(() => parseBrandWordmark(props.name))
</script>

<style>
.sidebar-brand {
  display: flex;
  min-width: 0;
  flex: 1 1 auto;
  align-items: center;
}

.sidebar-brand--collapsed {
  justify-content: center;
}

.sidebar-brand-meta {
  display: flex;
  min-width: 0;
  flex: 1 1 auto;
  align-items: center;
}

.sidebar-brand-link {
  display: inline-flex;
  min-width: 0;
  max-width: 100%;
  align-items: center;
  color: var(--ui-text-highlighted);
  text-decoration: none;
  transition:
    transform var(--motion-dur-fast, 140ms) var(--motion-ease-press, cubic-bezier(0.3, 0, 0.2, 1)),
    background-color 150ms ease,
    border-color 150ms ease,
    box-shadow 150ms ease,
    color 150ms ease,
    opacity 150ms ease;
}

.sidebar-brand-link:active {
  transform: scale(0.97);
}

.sidebar-brand-link:focus-visible {
  outline: 2px solid var(--ui-primary);
  outline-offset: 3px;
}

/* Expanded artistic display wordmark */
.sidebar-brand-title-link {
  border-radius: 8px;
  padding-block: 2px;
}

.sidebar-brand-title {
  display: block;
  min-width: 0;
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-family: var(--font-brand-display);
  font-weight: 700;
  font-optical-sizing: auto;
  font-feature-settings: 'liga' 1, 'kern' 1;
  color: var(--ui-text-highlighted);
  padding-block: 2px;
  padding-inline-end: 2px;
  text-rendering: optimizeLegibility;
}

.dark .sidebar-brand-title {
  color: #f4f4f7;
  text-shadow: 0 1px 14px color-mix(in oklab, var(--ui-primary) 16%, transparent);
}

.sidebar-brand-title--xl {
  font-size: 1.8125rem;
  line-height: 1.12;
  letter-spacing: -0.028em;
}

.sidebar-brand-title--lg {
  font-size: 1.5rem;
  line-height: 1.16;
  letter-spacing: -0.022em;
}

.sidebar-brand-title--md {
  font-size: 1.28125rem;
  line-height: 1.2;
  letter-spacing: -0.018em;
}

.sidebar-brand-title--sm {
  font-size: 1.125rem;
  line-height: 1.24;
  letter-spacing: -0.015em;
}

/* Sculpted calligraphic CJK wordmarks: generous tracking & stately balance */
.sidebar-brand-title--cjk {
  font-weight: 700;
}

.sidebar-brand-title--cjk.sidebar-brand-title--xl {
  font-size: 1.6875rem;
  line-height: 1.16;
  letter-spacing: 0.075em;
}

.sidebar-brand-title--cjk.sidebar-brand-title--lg {
  font-size: 1.4375rem;
  line-height: 1.18;
  letter-spacing: 0.05em;
}

.sidebar-brand-title--cjk.sidebar-brand-title--md {
  font-size: 1.25rem;
  line-height: 1.22;
  letter-spacing: 0.03em;
}

.sidebar-brand-title--cjk.sidebar-brand-title--sm {
  font-size: 1.125rem;
  line-height: 1.24;
  letter-spacing: 0.015em;
}

/* Domain suffix: refined editorial italic accented in site primary tone */
.sidebar-brand-tld {
  font-style: italic;
  font-weight: 600;
  font-size: 0.88em;
  letter-spacing: -0.01em;
  margin-inline-start: 0.015em;
  color: var(--ui-primary);
  transition: color 150ms ease, opacity 150ms ease;
}

.dark .sidebar-brand-tld {
  color: var(--ui-primary);
}

@media (hover: hover) and (pointer: fine) {
  .sidebar-brand-title-link:hover .sidebar-brand-title {
    opacity: 0.9;
  }

  .sidebar-brand-title-link:hover .sidebar-brand-tld {
    color: color-mix(in oklab, var(--ui-primary) 86%, var(--ui-text-highlighted));
  }
}

/* Collapsed 4rem rail: sculptural artistic initial monogram tile (36x36 aligned with rail controls) */
.sidebar-brand-home-link {
  justify-content: center;
  width: 36px;
  height: 36px;
  flex: 0 0 36px;
  border: 1px solid color-mix(in oklab, var(--ui-border-accented) 85%, transparent);
  background: #ffffff;
  color: var(--ui-text-highlighted);
  box-shadow:
    0 1px 2px rgb(15 23 42 / 0.06),
    0 2px 6px -3px rgb(15 23 42 / 0.08);
}

.dark .sidebar-brand-home-link {
  border-color: rgb(255 255 255 / 0.11);
  background: var(--ui-bg-elevated);
  color: #f4f4f7;
  box-shadow:
    inset 0 1px 0 rgb(255 255 255 / 0.09),
    0 1px 3px rgb(0 0 0 / 0.45);
}

.sidebar-brand-monogram {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  font-family: var(--font-brand-display);
  font-size: 1.25rem;
  font-weight: 700;
  line-height: 1;
  letter-spacing: -0.02em;
  transform: translateY(-0.5px);
}

.sidebar-brand-monogram--cjk {
  font-size: 1.125rem;
  letter-spacing: 0;
  transform: none;
}

@media (hover: hover) and (pointer: fine) {
  .sidebar-brand-home-link:hover {
    border-color: color-mix(in oklab, var(--ui-primary) 45%, var(--ui-border-accented));
    color: var(--ui-primary);
    box-shadow:
      0 1px 3px rgb(15 23 42 / 0.08),
      0 0 0 2px color-mix(in oklab, var(--ui-primary) 12%, transparent);
  }

  .dark .sidebar-brand-home-link:hover {
    border-color: color-mix(in oklab, var(--ui-primary) 55%, rgb(255 255 255 / 0.15));
    background: color-mix(in oklab, var(--ui-bg-accented) 78%, var(--ui-bg-elevated));
    color: var(--ui-primary);
    box-shadow:
      inset 0 1px 0 rgb(255 255 255 / 0.12),
      0 0 0 2px color-mix(in oklab, var(--ui-primary) 18%, transparent);
  }
}

@media (prefers-reduced-motion: reduce) {
  .sidebar-brand-link:active {
    transform: none;
  }
}
</style>
