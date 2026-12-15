<template>
  <div class="space-y-4" data-testid="mobile-protocol-matrix">
    <!-- Mobile (< md): stacked cards with zero horizontal overflow and full break-all URLs -->
    <div class="space-y-3 md:hidden">
      <div
        v-for="row in rows"
        :key="row.appId"
        :data-testid="`mobile-matrix-card-${row.appId}`"
        class="rounded-2xl border border-default bg-default p-4 shadow-2xs dark:border-accented/85"
      >
        <div class="flex items-center justify-between gap-2 border-b border-default pb-3">
          <router-link
            :to="appLocation(row.appId)"
            class="inline-flex min-w-0 items-center gap-2.5 text-[15px] font-semibold text-primary hover:underline"
          >
            <AgentBrandIcon :icon-key="iconKeyOf(row.appId)" size="sm" />
            <span class="truncate">{{ row.appName }}</span>
          </router-link>
          <span class="shrink-0 rounded-md bg-elevated px-2 py-0.5 text-[11px] font-medium text-toned">
            {{ row.platformsLabel }}
          </span>
        </div>

        <div class="mt-3 space-y-2.5">
          <div
            v-for="entry in protocolEntries(row)"
            :key="entry.key"
            class="rounded-xl border px-3 py-2.5"
            :class="entry.highlightBare
              ? 'border-warning/30 bg-warning/10'
              : 'border-default bg-muted/75'"
          >
            <div class="flex items-center justify-between gap-2">
              <div class="flex min-w-0 flex-wrap items-center gap-1.5">
                <span class="text-xs font-semibold text-default">{{ entry.label }}</span>
                <span
                  v-if="entry.highlightBare"
                  class="rounded-md bg-warning/15 px-1.5 py-0.5 text-[10.5px] font-medium text-warning"
                >
                  {{ t('docs.agentSetup.mobileMatrixBareOriginTag') }}
                </span>
              </div>
              <UButton
                type="button"
                color="neutral"
                variant="outline"
                size="xs"
                :icon="copiedId === `matrix-${row.appId}-${entry.key}` ? 'i-lucide-check' : 'i-lucide-copy'"
                :data-testid="`mobile-matrix-copy-card-${row.appId}-${entry.key}`"
                class="min-h-10 shrink-0 rounded-lg px-3 text-xs font-medium"
                @click="emit('copy', `matrix-${row.appId}-${entry.key}`, entry.url)"
              >
                {{ copiedId === `matrix-${row.appId}-${entry.key}` ? t('docs.copied') : t('docs.agentSetup.copyValue') }}
              </UButton>
            </div>
            <code class="mt-1.5 block break-all font-mono text-[13px] font-medium text-highlighted">{{ entry.url }}</code>
            <p v-if="entry.note" class="mt-1 text-[11.5px] leading-5 text-warning">
              {{ entry.note }}
            </p>
          </div>
        </div>
      </div>
    </div>

    <!-- Tablet / Desktop (>= md): clean 4x3 comparison matrix -->
    <div class="hidden overflow-x-auto rounded-2xl border border-default bg-default shadow-2xs dark:border-accented/85 md:block">
      <table class="w-full min-w-[760px] table-fixed border-collapse text-left text-[13.5px]">
        <thead class="bg-muted text-xs text-muted">
          <tr>
            <th class="w-[15%] px-3.5 py-3.5 font-semibold">{{ t('docs.agentSetup.mobileColApp') }}</th>
            <th class="w-[26%] px-3.5 py-3.5 font-semibold">{{ t('docs.agentSetup.mobileColOpenai') }}</th>
            <th class="w-[26%] px-3.5 py-3.5 font-semibold">{{ t('docs.agentSetup.mobileColClaude') }}</th>
            <th class="w-[33%] px-3.5 py-3.5 font-semibold">{{ t('docs.agentSetup.mobileColGemini') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr
            v-for="row in rows"
            :key="row.appId"
            :data-testid="`mobile-matrix-row-${row.appId}`"
            class="border-t border-default align-top transition-colors hover:bg-muted/60"
          >
            <td class="px-3.5 py-4">
              <router-link
                :to="appLocation(row.appId)"
                class="inline-flex items-center gap-2 font-semibold text-primary hover:underline"
              >
                <AgentBrandIcon :icon-key="iconKeyOf(row.appId)" size="sm" />
                <span>{{ row.appName }}</span>
              </router-link>
              <div class="mt-1 text-xs text-muted">{{ row.platformsLabel }}</div>
            </td>

            <td class="px-3.5 py-4">
              <div class="flex items-center justify-between gap-1.5">
                <code class="min-w-0 [overflow-wrap:anywhere] font-mono text-[12px] font-medium text-highlighted">{{ row.openaiBaseUrl }}</code>
                <UButton
                  type="button"
                  color="neutral"
                  variant="outline"
                  size="xs"
                  square
                  :icon="copiedId === `matrix-${row.appId}-openai` ? 'i-lucide-check' : 'i-lucide-copy'"
                  :data-testid="`mobile-matrix-copy-${row.appId}-openai`"
                  class="h-7 w-7 shrink-0 justify-center rounded-lg"
                  :aria-label="t('docs.agentSetup.copyValue')"
                  @click="emit('copy', `matrix-${row.appId}-openai`, row.openaiBaseUrl)"
                />
              </div>
            </td>

            <td class="px-3.5 py-4">
              <div class="flex items-center justify-between gap-1.5">
                <code class="min-w-0 [overflow-wrap:anywhere] font-mono text-[12px] font-medium text-highlighted">{{ row.claudeBaseUrl }}</code>
                <UButton
                  type="button"
                  color="neutral"
                  variant="outline"
                  size="xs"
                  square
                  :icon="copiedId === `matrix-${row.appId}-claude` ? 'i-lucide-check' : 'i-lucide-copy'"
                  :data-testid="`mobile-matrix-copy-${row.appId}-claude`"
                  class="h-7 w-7 shrink-0 justify-center rounded-lg"
                  :aria-label="t('docs.agentSetup.copyValue')"
                  @click="emit('copy', `matrix-${row.appId}-claude`, row.claudeBaseUrl)"
                />
              </div>
            </td>

            <td class="px-3.5 py-4">
              <div class="space-y-1">
                <div class="flex items-center justify-between gap-1.5">
                  <code class="min-w-0 [overflow-wrap:anywhere] font-mono text-[12px] font-medium text-highlighted">{{ row.geminiBaseUrl }}</code>
                  <UButton
                    type="button"
                    color="neutral"
                    variant="outline"
                    size="xs"
                    square
                    :icon="copiedId === `matrix-${row.appId}-gemini` ? 'i-lucide-check' : 'i-lucide-copy'"
                    :data-testid="`mobile-matrix-copy-${row.appId}-gemini`"
                    class="h-7 w-7 shrink-0 justify-center rounded-lg"
                    :aria-label="t('docs.agentSetup.copyValue')"
                    @click="emit('copy', `matrix-${row.appId}-gemini`, row.geminiBaseUrl)"
                  />
                </div>
                <span
                  v-if="row.geminiBareOrigin"
                  class="inline-block rounded-md bg-warning/15 px-2 py-0.5 text-[11px] font-medium text-warning"
                >
                  {{ t('docs.agentSetup.mobileMatrixBareOriginTag') }}
                </span>
                <p class="text-xs leading-5 text-muted">
                  {{ row.geminiRuleNote }}
                </p>
              </div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <!-- High-contrast pitfall callout -->
    <div class="rounded-2xl border border-warning/30 bg-warning/10 p-4.5 sm:p-5">
      <div class="flex items-start gap-3">
        <UIcon name="i-lucide-triangle-alert" class="mt-0.5 size-4 shrink-0 text-warning" aria-hidden="true" />
        <div class="min-w-0 space-y-1.5 text-[13.5px] leading-6 text-default">
          <p class="font-semibold text-highlighted">{{ t('docs.agentSetup.mobileMatrixPitfallTitle') }}</p>
          <p class="text-toned">{{ t('docs.agentSetup.mobileMatrixPitfallGemini') }}</p>
          <p class="text-toned">{{ t('docs.agentSetup.mobileMatrixPitfallGroup') }}</p>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import type { RouteLocationRaw } from 'vue-router'
import AgentBrandIcon from '@/components/docs/AgentBrandIcon.vue'
import type { MobileProtocolMatrixRow } from '@/data/agentSetupGuides'

defineProps<{
  rows: MobileProtocolMatrixRow[]
  copiedId: string
  appLocation: (appId: string) => RouteLocationRaw
}>()

const emit = defineEmits<{
  copy: [id: string, text: string]
}>()

const { t } = useI18n()

function iconKeyOf(appId: string): string {
  if (appId === 'cherry-studio-mobile') return 'cherry-studio'
  return appId
}

function protocolEntries(row: MobileProtocolMatrixRow) {
  return [
    {
      key: 'openai',
      label: t('docs.agentSetup.mobileColOpenai'),
      url: row.openaiBaseUrl,
      highlightBare: false,
      note: '',
    },
    {
      key: 'claude',
      label: t('docs.agentSetup.mobileColClaude'),
      url: row.claudeBaseUrl,
      highlightBare: false,
      note: '',
    },
    {
      key: 'gemini',
      label: t('docs.agentSetup.mobileColGemini'),
      url: row.geminiBaseUrl,
      highlightBare: Boolean(row.geminiBareOrigin),
      note: row.geminiRuleNote,
    },
  ]
}
</script>
