<template>
  <ul class="grid grid-cols-1 gap-3.5 sm:grid-cols-2" data-testid="connect-agent-grid">
    <li v-for="item in items" :key="item.id" class="min-w-0">
      <router-link
        :to="agentLocation(item)"
        :data-testid="`connect-agent-card-${item.id}`"
        class="connect-agent-card group flex h-full flex-col justify-between rounded-2xl border border-default bg-default p-5 shadow-(--app-shadow-card) focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
      >
        <div>
          <span class="flex h-10 w-10 items-center justify-center rounded-xl border border-default bg-elevated/80">
            <AgentBrandIcon :icon-key="item.iconKey" :platform="item.platform" size="md" />
          </span>
          <h3 class="mt-4 text-[16px] font-semibold tracking-[-0.015em] text-highlighted">
            {{ item.name }}
          </h3>
          <p class="mt-1.5 line-clamp-2 text-[13.5px] leading-6 text-muted">
            {{ item.summary }}
          </p>
        </div>
        <span class="mt-5 inline-flex items-center gap-1.5 text-[13.5px] font-medium text-highlighted transition-colors group-hover:text-primary">
          <span>{{ t('connectHub.agent.setupCta', { name: item.name }) }}</span>
          <UIcon
            name="i-lucide-arrow-right"
            class="size-3.5 transition-transform duration-150 group-hover:translate-x-0.5 motion-reduce:transition-none motion-reduce:group-hover:translate-x-0"
            aria-hidden="true"
          />
        </span>
      </router-link>
    </li>
  </ul>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import AgentBrandIcon from '@/components/docs/AgentBrandIcon.vue'
import type { ConnectHubCardItem, ConnectToolId } from '@/data/connectHubGuides'

const props = defineProps<{
  items: ConnectHubCardItem[]
  preferredTool?: ConnectToolId
}>()

const { t } = useI18n()

function agentLocation(item: ConnectHubCardItem) {
  const query: Record<string, string> = {}
  if (props.preferredTool) query.tool = props.preferredTool
  if (item.variantId && item.variantId !== item.agentId) query.variant = item.variantId
  return {
    path: `/connect/${item.agentId}`,
    query,
  }
}
</script>

<style scoped>
.connect-agent-card {
  transition:
    transform 160ms var(--ease-out, cubic-bezier(0.23, 1, 0.32, 1)),
    border-color 150ms ease,
    background-color 150ms ease;
}

.connect-agent-card:active {
  transform: scale(0.985);
}

@media (hover: hover) and (pointer: fine) {
  .connect-agent-card:hover {
    transform: translateY(-2px);
    border-color: var(--ui-border-accented);
    background-color: color-mix(in oklab, var(--ui-bg-elevated) 55%, var(--ui-bg));
  }
}

@media (prefers-reduced-motion: reduce) {
  .connect-agent-card {
    transition: border-color 150ms ease, background-color 150ms ease;
  }
  .connect-agent-card:hover,
  .connect-agent-card:active {
    transform: none;
  }
}
</style>
