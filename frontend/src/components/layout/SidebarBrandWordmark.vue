<template>
  <div
    v-if="variant === 'sidebar'"
    class="sidebar-brand sidebar-brand--sidebar"
    :class="{ 'sidebar-brand--collapsed': collapsed }"
    data-brand-variant="sidebar"
  >
    <div v-if="!collapsed" class="sidebar-brand-meta">
      <router-link
        :to="to || '/'"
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
      <span
        v-if="displayVersion"
        data-testid="sidebar-version-badge"
        class="sidebar-version-pill rounded-md"
        :title="displayVersion"
      >
        <span class="truncate">{{ displayVersion }}</span>
      </span>
    </div>
    <router-link
      v-else
      :to="to || '/'"
      class="sidebar-brand-link sidebar-brand-home-link rounded-xl"
      :title="collapsedTitle"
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

  <span
    v-else
    class="sidebar-brand"
    :class="`sidebar-brand--${variant}`"
    :data-brand-variant="variant"
  >
    <router-link
      v-if="to"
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
    <span
      v-else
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
  </span>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { parseBrandWordmark } from '@/utils/brandWordmark'

export type BrandWordmarkVariant = 'sidebar' | 'header' | 'hero'

const props = withDefaults(defineProps<{
  name: string
  to?: string
  collapsed?: boolean
  variant?: BrandWordmarkVariant
  /** Optional version pill shown exclusively in expanded sidebar mode (passed only for main-site admins). */
  version?: string
}>(), {
  to: '',
  collapsed: false,
  variant: 'sidebar',
  version: '',
})

defineEmits<{
  navigate: []
}>()

function formatBrandVersion(raw?: string): string {
  const normalized = (raw || '').trim()
  if (!normalized) return ''
  if (normalized.startsWith('v')) return normalized
  return /^\d/.test(normalized) ? `v${normalized}` : normalized
}

const parsed = computed(() => parseBrandWordmark(props.name))
const displayVersion = computed(() =>
  props.variant === 'sidebar' ? formatBrandVersion(props.version) : ''
)
const collapsedTitle = computed(() =>
  displayVersion.value ? `${parsed.value.fullText} (${displayVersion.value})` : parsed.value.fullText
)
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

.sidebar-brand--header {
  display: inline-flex;
  flex: 0 1 auto;
  max-width: 100%;
  align-items: baseline;
}

.sidebar-brand--hero {
  display: inline-flex;
  flex: 0 1 auto;
  max-width: 100%;
  justify-content: center;
  text-align: center;
}

.sidebar-brand-meta {
  display: flex;
  min-width: 0;
  flex: 1 1 auto;
  align-items: center;
  gap: 0.5rem;
}

.sidebar-version-pill {
  display: inline-flex;
  flex: 0 0 auto;
  align-items: center;
  max-width: 7.5rem;
  white-space: nowrap;
  margin-top: 2px;
  border-radius: 6px;
  border: 1px solid color-mix(in oklab, var(--ui-border-accented) 78%, transparent);
  background: color-mix(in oklab, var(--ui-bg-elevated) 72%, #ffffff);
  box-shadow: 0 1px 1px rgb(15 23 42 / 0.03);
  padding: 3px 6px;
  font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
  font-size: 10.5px;
  font-weight: 500;
  line-height: 1;
  letter-spacing: -0.015em;
  font-variant-numeric: tabular-nums;
  color: var(--ui-text-muted);
  user-select: none;
}

.dark .sidebar-version-pill {
  border-color: rgb(255 255 255 / 0.1);
  background: color-mix(in oklab, var(--ui-bg-elevated) 82%, transparent);
  box-shadow: inset 0 1px 0 rgb(255 255 255 / 0.05);
  color: var(--ui-text-muted);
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

/* Header variant: refined 20-22px editorial navbar wordmark balanced beside optional mark */
.sidebar-brand--header .sidebar-brand-title {
  padding-block: 1px;
  padding-inline-end: 2px;
}

.sidebar-brand--header .sidebar-brand-title--xl {
  font-size: 1.3125rem;
  line-height: 1.15;
  letter-spacing: -0.024em;
}

.sidebar-brand--header .sidebar-brand-title--lg {
  font-size: 1.25rem;
  line-height: 1.18;
  letter-spacing: -0.02em;
}

.sidebar-brand--header .sidebar-brand-title--md {
  font-size: 1.125rem;
  line-height: 1.2;
  letter-spacing: -0.016em;
}

.sidebar-brand--header .sidebar-brand-title--sm {
  font-size: 1.03125rem;
  line-height: 1.22;
  letter-spacing: -0.014em;
}

.sidebar-brand--header .sidebar-brand-title--cjk.sidebar-brand-title--xl {
  font-size: 1.25rem;
  line-height: 1.18;
  letter-spacing: 0.055em;
}

.sidebar-brand--header .sidebar-brand-title--cjk.sidebar-brand-title--lg {
  font-size: 1.1875rem;
  line-height: 1.2;
  letter-spacing: 0.04em;
}

.sidebar-brand--header .sidebar-brand-title--cjk.sidebar-brand-title--md {
  font-size: 1.09375rem;
  line-height: 1.22;
  letter-spacing: 0.025em;
}

.sidebar-brand--header .sidebar-brand-title--cjk.sidebar-brand-title--sm {
  font-size: 1rem;
  line-height: 1.24;
  letter-spacing: 0.015em;
}

@media (max-width: 639px) {
  .sidebar-brand--header .sidebar-brand-title--xl {
    font-size: 1.25rem;
  }

  .sidebar-brand--header .sidebar-brand-title--lg {
    font-size: 1.125rem;
  }

  .sidebar-brand--header .sidebar-brand-title--md {
    font-size: 1.03125rem;
  }

  .sidebar-brand--header .sidebar-brand-title--sm {
    font-size: 0.9375rem;
  }

  .sidebar-brand--header .sidebar-brand-title--cjk.sidebar-brand-title--xl {
    font-size: 1.1875rem;
    letter-spacing: 0.04em;
  }

  .sidebar-brand--header .sidebar-brand-title--cjk.sidebar-brand-title--lg {
    font-size: 1.09375rem;
    letter-spacing: 0.03em;
  }

  .sidebar-brand--header .sidebar-brand-title--cjk.sidebar-brand-title--md {
    font-size: 1rem;
    letter-spacing: 0.02em;
  }

  .sidebar-brand--header .sidebar-brand-title--cjk.sidebar-brand-title--sm {
    font-size: 0.9375rem;
    letter-spacing: 0.01em;
  }
}

/* Hero variant: centered 30-36px sculptural display lockup for Auth & compact subsite hero */
.sidebar-brand--hero .sidebar-brand-title {
  overflow: visible;
  text-overflow: clip;
  white-space: normal;
  overflow-wrap: anywhere;
  text-wrap: balance;
  padding-block: 2px;
  padding-inline: 2px;
}

.sidebar-brand--hero .sidebar-brand-title--xl {
  font-size: clamp(1.875rem, 6vw, 2.25rem);
  line-height: 1.12;
  letter-spacing: -0.03em;
}

.sidebar-brand--hero .sidebar-brand-title--lg {
  font-size: clamp(1.6875rem, 5.2vw, 2.0625rem);
  line-height: 1.14;
  letter-spacing: -0.026em;
}

.sidebar-brand--hero .sidebar-brand-title--md {
  font-size: clamp(1.5rem, 4.6vw, 1.875rem);
  line-height: 1.18;
  letter-spacing: -0.022em;
}

.sidebar-brand--hero .sidebar-brand-title--sm {
  font-size: clamp(1.3125rem, 4vw, 1.625rem);
  line-height: 1.22;
  letter-spacing: -0.018em;
}

.sidebar-brand--hero .sidebar-brand-title--cjk.sidebar-brand-title--xl {
  font-size: clamp(1.75rem, 5.6vw, 2.125rem);
  line-height: 1.18;
  letter-spacing: 0.08em;
}

.sidebar-brand--hero .sidebar-brand-title--cjk.sidebar-brand-title--lg {
  font-size: clamp(1.5625rem, 5vw, 1.9375rem);
  line-height: 1.2;
  letter-spacing: 0.06em;
}

.sidebar-brand--hero .sidebar-brand-title--cjk.sidebar-brand-title--md {
  font-size: clamp(1.4375rem, 4.4vw, 1.75rem);
  line-height: 1.22;
  letter-spacing: 0.04em;
}

.sidebar-brand--hero .sidebar-brand-title--cjk.sidebar-brand-title--sm {
  font-size: clamp(1.25rem, 3.8vw, 1.5rem);
  line-height: 1.24;
  letter-spacing: 0.025em;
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
  .sidebar-brand-title-link:hover .sidebar-brand-title,
  a:hover > .sidebar-brand--header .sidebar-brand-title {
    opacity: 0.88;
  }

  .sidebar-brand-title-link:hover .sidebar-brand-tld,
  a:hover > .sidebar-brand--header .sidebar-brand-tld {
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
