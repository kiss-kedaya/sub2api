<template>
  <!-- Icon + short label: the kind is readable without relying on colour, and the
       label never wraps so a column of these scans as one list. The glyph is drawn from
       local path data; resolving an icon by name at runtime made a renamed icon render
       an empty <svg> instead of failing loudly. -->
  <UBadge
    :color="UPSTREAM_KIND_COLOR[kind]"
    :variant="kind === 'unknown' ? 'outline' : 'subtle'"
    size="sm"
    class="h-[22px] shrink-0 whitespace-nowrap rounded-md px-1.5 py-0.5 text-[11px] font-medium leading-4 ring-1 ring-inset ring-black/[0.06] dark:ring-white/[0.08]"
    :class="kind === 'unknown' ? 'text-dimmed' : ''"
    :title="hintText"
    :data-upstream-kind="kind"
    data-testid="upstream-kind-badge"
  >
    <svg
      class="size-3 shrink-0"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      stroke-width="2"
      stroke-linecap="round"
      stroke-linejoin="round"
      aria-hidden="true"
      data-testid="upstream-kind-icon"
    >
      <template v-for="(shape, index) in UPSTREAM_KIND_SHAPES[kind]" :key="index">
        <circle v-if="'r' in shape" :cx="shape.cx" :cy="shape.cy" :r="shape.r" />
        <path v-else :d="shape.d" />
      </template>
    </svg>
    {{ labelText }}
  </UBadge>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { UPSTREAM_KIND_COLOR, type UpstreamKindKey } from './upstreamBalance'
import { UPSTREAM_KIND_SHAPES } from './upstreamKindIcon'

const props = withDefaults(defineProps<{
  kind: UpstreamKindKey
  whiteLabel?: boolean
}>(), {
  whiteLabel: false
})

const { t } = useI18n()

const labelText = computed(() =>
  props.kind === 'standard_relay' || (props.whiteLabel && props.kind === 'sub2api')
    ? t('admin.accounts.upstreamBalance.kindStandardRelay')
    : t(`admin.accounts.upstreamKind.label.${props.kind}`)
)

const hintText = computed(() =>
  props.kind === 'standard_relay' || (props.whiteLabel && props.kind === 'sub2api')
    ? t('admin.accounts.upstreamKind.hint.standardRelay')
    : t(`admin.accounts.upstreamKind.hint.${props.kind}`)
)
</script>
