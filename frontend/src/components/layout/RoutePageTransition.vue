<template>
  <!-- vue-router 5 requires wrapping the slot's resolved component (not <RouterView>)
       inside <Transition> (VUE_ROUTER_R0060). We omit out-in mode so route switches
       never stall on a blank exit gap: leaving views unmount synchronously in
       `onInstantLeave` (zero stacked roots), while the incoming view mounts immediately
       with a crisp micro-settle arrival. Keying on `consolePageKey` keeps query/filter
       changes from remounting the active page. -->
  <RouterView v-slot="{ Component, route: current }">
    <Transition
      name="page"
      :duration="PAGE_TRANSITION_MS"
      @leave="onInstantLeave"
    >
      <component :is="Component" :key="consolePageKey(current)" />
    </Transition>
  </RouterView>
</template>

<script setup lang="ts">
import { RouterView } from 'vue-router'
import { consolePageKey } from './consoleShell'

/**
 * Instant handoff with a crisp micro-settle arrival: the outgoing view unmounts
 * synchronously (0ms leave) so there is never a blank exit gap or stacked roots,
 * and the incoming view settles in 105ms (60ms pure opacity for reduced motion).
 * Explicit enter duration guarantees Vue completes even if transitionend is dropped
 * (hidden tab, mid-flight route switch).
 */
const PREFERS_REDUCED_MOTION =
  typeof window !== 'undefined' && typeof window.matchMedia === 'function'
    ? window.matchMedia('(prefers-reduced-motion: reduce)').matches
    : false
const PAGE_TRANSITION_MS = PREFERS_REDUCED_MOTION ? { enter: 60, leave: 0 } : { enter: 105, leave: 0 }

function onInstantLeave(_el: Element, done: () => void): void {
  done()
}
</script>
