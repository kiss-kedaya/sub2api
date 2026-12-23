<template>
  <component
    :is="animatedComponent"
    v-if="useAnimatedTrack && animatedComponent"
    :class="sizeClass"
    :size="animatedSize"
    :stroke-width="strokeWidth"
    :trigger="trigger"
    :data-icon="resolved.iconifyName"
    color="currentColor"
    variant="outline"
    aria-hidden="true"
  />
  <IconifyIcon
    v-else
    :icon="resolved.iconifyName"
    :class="sizeClass"
    :style="numericStyle"
    :width="numericWidth"
    :height="numericWidth"
    :customise="strokeCustomiser"
    :ssr="isLoaded"
    :data-icon="resolved.iconifyName"
    aria-hidden="true"
  />
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, shallowRef, watch, type Component } from 'vue'
import { Icon as IconifyIcon, iconLoaded } from '@iconify/vue'
import { ANIMATED_ICON_LOADERS } from './animatedIconLoaders'
import { resolveIcon, type IconName } from './iconAliases'
import { ensureKubaiCollectionRegistered, KUBAI_COLLECTION_META } from './kubaiCollection'

ensureKubaiCollectionRegistered()

const animatedComponentCache = new Map<string, Component>()

const NAMED_SIZE_CLASSES = {
  xs: 'h-3 w-3',
  sm: 'h-4 w-4',
  md: 'h-5 w-5',
  lg: 'h-6 w-6',
  xl: 'h-8 w-8',
} as const

const NAMED_SIZE_PX = {
  xs: 12,
  sm: 16,
  md: 20,
  lg: 24,
  xl: 32,
} as const

const props = withDefaults(defineProps<{
  name: IconName
  size?: 'xs' | 'sm' | 'md' | 'lg' | 'xl' | number
  strokeWidth?: number
  animated?: boolean
  trigger?: 'hover' | 'parent' | 'auto' | 'none'
}>(), {
  size: 'md',
  strokeWidth: KUBAI_COLLECTION_META.strokeWidth,
  animated: false,
  trigger: 'auto',
})

const resolved = computed(() => resolveIcon(props.name))
const isLoaded = computed(() => iconLoaded(resolved.value.iconifyName))

const sizeClass = computed(() => {
  if (typeof props.size === 'number') return 'inline-block shrink-0'
  return NAMED_SIZE_CLASSES[props.size] ?? NAMED_SIZE_CLASSES.md
})

const numericWidth = computed(() => (typeof props.size === 'number' ? props.size : undefined))
const numericStyle = computed(() =>
  typeof props.size === 'number'
    ? { width: `${props.size}px`, height: `${props.size}px` }
    : undefined,
)

const animatedSize = computed(() => {
  if (typeof props.size === 'number') return props.size
  return NAMED_SIZE_PX[props.size] ?? NAMED_SIZE_PX.md
})

const strokeCustomiser = computed(() => {
  if (props.strokeWidth === KUBAI_COLLECTION_META.strokeWidth) return undefined
  const width = String(props.strokeWidth)
  return (content: string) => content.replace(/stroke-width="[^"]+"/g, `stroke-width="${width}"`)
})

function readReducedMotion(): boolean {
  if (typeof document !== 'undefined' && document.documentElement.classList.contains('motion-reduce')) {
    return true
  }
  if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') {
    return false
  }
  return window.matchMedia('(prefers-reduced-motion: reduce)').matches
}

const prefersReducedMotion = ref(readReducedMotion())
let mediaQuery: MediaQueryList | null = null
const onMotionPreferenceChange = () => {
  prefersReducedMotion.value = readReducedMotion()
}

onMounted(() => {
  if (typeof window !== 'undefined' && typeof window.matchMedia === 'function') {
    mediaQuery = window.matchMedia('(prefers-reduced-motion: reduce)')
    prefersReducedMotion.value = readReducedMotion()
    mediaQuery.addEventListener?.('change', onMotionPreferenceChange)
  }
})

onBeforeUnmount(() => {
  mediaQuery?.removeEventListener?.('change', onMotionPreferenceChange)
  mediaQuery = null
})

const useAnimatedTrack = computed(() => {
  if (!props.animated || prefersReducedMotion.value) return false
  const kubaiName = resolved.value.kubaiName
  return Boolean(kubaiName && Object.prototype.hasOwnProperty.call(ANIMATED_ICON_LOADERS, kubaiName))
})

const animatedComponent = shallowRef<Component | null>(null)

watch(
  [useAnimatedTrack, () => resolved.value.kubaiName],
  ([shouldAnimate, kubaiName], _prev, onCleanup) => {
    if (!shouldAnimate || !kubaiName) {
      animatedComponent.value = null
      return
    }
    const cached = animatedComponentCache.get(kubaiName)
    if (cached) {
      animatedComponent.value = cached
      return
    }
    const loader = ANIMATED_ICON_LOADERS[kubaiName]
    if (!loader) {
      animatedComponent.value = null
      return
    }
    let active = true
    onCleanup(() => {
      active = false
    })
    animatedComponent.value = null
    loader()
      .then((mod) => {
        if (!active) return
        animatedComponentCache.set(kubaiName, mod.default)
        animatedComponent.value = mod.default
      })
      .catch(() => {
        if (active) animatedComponent.value = null
      })
  },
  { immediate: true },
)

watch(
  () => resolved.value,
  (next) => {
    if (import.meta.env.DEV && !next.isFallback && !iconLoaded(next.iconifyName)) {
      console.warn(
        `[icons] Unbundled icon "${props.name}" resolved to "${next.iconifyName}". Run "pnpm run icons:build" to include it offline.`,
      )
    }
  },
  { immediate: true },
)
</script>
